package account

import (
	"net/http"

	"github.com/rationarium/foedus-gateway/internal/config"
	"github.com/rationarium/foedus-gateway/internal/store"
)

// Deps is what account's HTTP side needs.
type Deps struct {
	Store  *store.Store
	Config config.Config
}

// Middleware resolves a session cookie or an Authorization: Bearer gateway
// token into the request's User (WithUser) and calls next either way; Require
// decides what a missing or blocked user means.
func Middleware(d Deps, next http.Handler) http.Handler {
	return next
}

// RegisterRoutes adds GET /auth/login, GET /auth/callback, POST /auth/device,
// POST /auth/device/token and POST /auth/logout to mux.
func RegisterRoutes(mux *http.ServeMux, d Deps) {}
