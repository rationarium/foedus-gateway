package main

import (
	"net/http"

	"github.com/rationarium/foedus-gateway/internal/health"
)

// routes is the gateway's route table.
func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /health", health.Handler(a.renderer))
	return mux
}
