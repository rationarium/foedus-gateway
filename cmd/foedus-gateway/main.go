// Command foedus-gateway is the front door of a Foedus node: GitHub device-flow sign-in,
// the daily preview quota, and the only path to the renderer.
//
//	foedus-gateway serve
//	foedus-gateway block <login> | unblock <login> | token <login> | quota <login> <n|default> | users
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rationarium/foedus-gateway/internal/config"
	"github.com/rationarium/foedus-gateway/internal/renderer"
	"github.com/rationarium/foedus-gateway/internal/store"
)

// app is what the routes and commands share.
type app struct {
	cfg      config.Config
	store    *store.Store
	renderer *renderer.Client
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: foedus-gateway serve | block <login> | unblock <login> | token <login> | quota <login> <n|default> | users")
		os.Exit(2)
	}
	cfg, err := config.FromEnv()
	if err != nil {
		log.Fatal(err)
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("open %s: %v", cfg.DBPath, err)
	}
	defer st.Close()
	rc, err := renderer.New(cfg.RendererInternalURL, renderer.DefaultMaxInFlight, renderer.DefaultWait)
	if err != nil {
		log.Fatal(err)
	}
	a := &app{cfg: cfg, store: st, renderer: rc}

	cmd, args := os.Args[1], os.Args[2:]
	if cmd == "serve" {
		if err := a.serve(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := a.command(cmd, args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func (a *app) serve() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{
		Addr:              a.cfg.Listen,
		Handler:           a.routes(ctx),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Printf("foedus-gateway listening on %s, renderer %s", a.cfg.Listen, a.cfg.RendererInternalURL)
	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}
