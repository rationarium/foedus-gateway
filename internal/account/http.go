package account

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/rationarium/foedus-gateway/internal/api"
	"github.com/rationarium/foedus-gateway/internal/config"
	"github.com/rationarium/foedus-gateway/internal/github"
	"github.com/rationarium/foedus-gateway/internal/store"
)

// Deps is what account's HTTP side needs.
type Deps struct {
	Store  *store.Store
	Config config.Config
}

// Middleware resolves an Authorization: Bearer gateway token into the request's User (WithUser) and calls next either way; Require
// decides what a missing or blocked user means.
func Middleware(d Deps, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, ok := resolve(d, r); ok {
			r = r.WithContext(WithUser(r.Context(), u))
		}
		next.ServeHTTP(w, r)
	})
}

// resolve reads the bearer token the request carries.
func resolve(d Deps, r *http.Request) (User, bool) {
	token, ok := bearer(r)
	if !ok {
		return User{}, false
	}
	u, ok, err := UserForToken(d.Store, token)
	if err != nil {
		log.Printf("account: token lookup: %v", err)
		return User{}, false
	}
	return u, ok
}

func bearer(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if len(h) < 8 || !strings.EqualFold(h[:7], "Bearer ") {
		return "", false
	}
	t := strings.TrimSpace(h[7:])
	return t, t != ""
}

type handlers struct {
	d  Deps
	gh *github.Client
}

// RegisterRoutes adds GET /auth/github, POST /auth/github and
// POST /auth/logout to mux.
func RegisterRoutes(mux *http.ServeMux, d Deps) {
	h := &handlers{d: d, gh: github.New(d.Config.GitHubURL, d.Config.GitHubAPIURL, d.Config.GitHubClientID)}
	mux.HandleFunc("GET /auth/github", h.githubConfig)
	mux.HandleFunc("POST /auth/github", h.githubSignIn)
	mux.HandleFunc("POST /auth/logout", h.logout)
}

// githubConfig tells a client where to run GitHub's device flow.
func (h *handlers) githubConfig(w http.ResponseWriter, r *http.Request) {
	base := strings.TrimRight(h.d.Config.GitHubURL, "/")
	api.WriteJSON(w, http.StatusOK, api.GitHubConfigResponse{
		ClientID:      h.d.Config.GitHubClientID,
		DeviceCodeURL: base + "/login/device/code",
		TokenURL:      base + "/login/oauth/access_token",
	})
}

// githubSignIn exchanges a GitHub token for a gateway token. The token is
// accepted only when GitHub reports it was issued to the gateway's own app. The
// GitHub token goes no further than the GET /user call.
func (h *handlers) githubSignIn(w http.ResponseWriter, r *http.Request) {
	var req api.GitHubTokenRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil || req.GitHubToken == "" {
		api.WriteError(w, http.StatusBadRequest, api.ErrBadRequest, "github_token is required")
		return
	}
	gu, err := h.gh.User(r.Context(), req.GitHubToken)
	switch {
	case errors.Is(err, github.ErrTokenRefused):
		api.WriteError(w, http.StatusUnauthorized, api.ErrUnauthenticated, "GitHub refused the token")
		return
	case err != nil:
		log.Printf("account: github user: %v", err)
		api.WriteError(w, http.StatusBadGateway, api.ErrBadRequest, "GitHub did not return a profile")
		return
	}
	want := h.d.Config.GitHubClientID
	if want == "" || subtle.ConstantTimeCompare([]byte(gu.ClientID), []byte(want)) != 1 {
		api.WriteError(w, http.StatusForbidden, api.ErrWrongApp, "the token was not issued to this node's GitHub app")
		return
	}
	u, err := UpsertUser(h.d.Store, gu.ID, gu.Login)
	if err != nil {
		log.Printf("account: upsert user: %v", err)
		api.WriteError(w, http.StatusInternalServerError, api.ErrInternal, "cannot record the sign-in")
		return
	}
	if u.Blocked {
		api.WriteError(w, http.StatusForbidden, api.ErrBlocked, "this account is blocked")
		return
	}
	gt, expires, err := MintToken(h.d.Store, u.ID)
	if err != nil {
		log.Printf("account: mint token: %v", err)
		api.WriteError(w, http.StatusInternalServerError, api.ErrInternal, "cannot issue a token")
		return
	}
	api.WriteJSON(w, http.StatusOK, api.SignInResponse{Token: gt, ExpiresAt: expires, Login: u.Login})
}

// logout revokes the bearer token when the request carries one.
func (h *handlers) logout(w http.ResponseWriter, r *http.Request) {
	if token, ok := bearer(r); ok {
		if err := RevokeToken(h.d.Store, token); err != nil {
			log.Printf("account: revoke token: %v", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
