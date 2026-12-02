package main

import (
	"context"
	"net/http"

	"github.com/rationarium/foedus-gateway/internal/account"
	"github.com/rationarium/foedus-gateway/internal/preview"
	"github.com/rationarium/foedus-gateway/internal/web"
)

// routes is the gateway's route table. It also starts the preview sweeper,
// which runs for the life of the process.
func (a *app) routes() http.Handler {
	previews := preview.New(a.store, a.renderer, a.cfg.ProblemJWTSecret, a.cfg.PublicURL, nil)
	go previews.RunSweeper(context.Background(), preview.SweepInterval)

	deps := account.Deps{Store: a.store, Config: a.cfg}
	mux := http.NewServeMux()
	account.RegisterRoutes(mux, deps)
	web.Register(mux, web.Deps{Preview: previews, Renderer: a.renderer})
	return account.Middleware(deps, web.NewAccessLog(a.cfg.LogDir, nil).Handler(mux))
}
