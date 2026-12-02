// Package account carries the signed-in user through a request.
package account

import (
	"context"
	"net/http"

	"github.com/rationarium/foedus-gateway/internal/api"
)

// User is a gateway user: a GitHub account the gateway issues as
// {issuer: gateway, subject: github:<GitHubID>}.
type User struct {
	ID       int64
	GitHubID int64
	Login    string
	Blocked  bool

	// DailyLimit is the account's own daily preview limit; 0 means the default.
	DailyLimit int
}

type ctxKey struct{}

// WithUser returns ctx carrying u.
func WithUser(ctx context.Context, u User) context.Context {
	return context.WithValue(ctx, ctxKey{}, u)
}

// UserFromContext returns the user ctx carries.
func UserFromContext(ctx context.Context) (User, bool) {
	u, ok := ctx.Value(ctxKey{}).(User)
	return u, ok
}

// Require answers 401 when the request carries no user and 403 when the user
// is blocked; otherwise it calls next.
func Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := UserFromContext(r.Context())
		if !ok {
			api.WriteError(w, http.StatusUnauthorized, api.ErrUnauthenticated, "sign in first")
			return
		}
		if u.Blocked {
			api.WriteError(w, http.StatusForbidden, api.ErrBlocked, "this account is blocked")
			return
		}
		next.ServeHTTP(w, r)
	})
}
