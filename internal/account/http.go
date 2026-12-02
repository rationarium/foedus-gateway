package account

import (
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

// RegisterRoutes adds POST /auth/device, POST /auth/device/token and
// POST /auth/logout to mux.
func RegisterRoutes(mux *http.ServeMux, d Deps) {
	h := &handlers{d: d, gh: github.New(d.Config.GitHubURL, d.Config.GitHubAPIURL, d.Config.GitHubClientID)}
	mux.HandleFunc("POST /auth/device", h.deviceStart)
	mux.HandleFunc("POST /auth/device/token", h.deviceToken)
	mux.HandleFunc("POST /auth/logout", h.logout)
}

// signedIn reads the GitHub profile token belongs to and upserts the user. The
// GitHub token goes no further. It answers the error itself and reports false
// when the sign-in cannot go on, including for a blocked user.
func (h *handlers) signedIn(w http.ResponseWriter, r *http.Request, token string) (User, bool) {
	gu, err := h.gh.User(r.Context(), token)
	if err != nil {
		log.Printf("account: github user: %v", err)
		api.WriteError(w, http.StatusBadGateway, api.ErrBadRequest, "GitHub did not return a profile")
		return User{}, false
	}
	u, err := UpsertUser(h.d.Store, gu.ID, gu.Login)
	if err != nil {
		log.Printf("account: upsert user: %v", err)
		api.WriteError(w, http.StatusInternalServerError, api.ErrInternal, "cannot record the sign-in")
		return User{}, false
	}
	if u.Blocked {
		api.WriteError(w, http.StatusForbidden, api.ErrBlocked, "this account is blocked")
		return User{}, false
	}
	return u, true
}

func (h *handlers) deviceStart(w http.ResponseWriter, r *http.Request) {
	dc, err := h.gh.StartDevice(r.Context())
	if err != nil {
		log.Printf("account: device start: %v", err)
		api.WriteError(w, http.StatusBadGateway, api.ErrBadRequest, "GitHub could not start the device flow")
		return
	}
	api.WriteJSON(w, http.StatusOK, api.DeviceStartResponse{
		DeviceCode:      dc.DeviceCode,
		UserCode:        dc.UserCode,
		VerificationURI: dc.VerificationURI,
		ExpiresIn:       dc.ExpiresIn,
		Interval:        dc.Interval,
	})
}

// devicePending are the codes GitHub's token endpoint answers 200 with while
// the device is not yet authorized; they pass through as a 400 with that code.
var devicePending = map[string]bool{
	"authorization_pending": true,
	"slow_down":             true,
	"expired_token":         true,
	"access_denied":         true,
}

func (h *handlers) deviceToken(w http.ResponseWriter, r *http.Request) {
	var req api.DeviceTokenRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil || req.DeviceCode == "" {
		api.WriteError(w, http.StatusBadRequest, api.ErrBadRequest, "device_code is required")
		return
	}
	token, err := h.gh.PollDevice(r.Context(), req.DeviceCode)
	if err != nil {
		var oe *github.OAuthError
		switch {
		case errors.As(err, &oe) && devicePending[oe.Code]:
			api.WriteError(w, http.StatusBadRequest, oe.Code, "device flow: "+oe.Code)
		case errors.As(err, &oe):
			api.WriteError(w, http.StatusBadRequest, api.ErrBadRequest, "GitHub rejected the device code")
		default:
			log.Printf("account: device poll: %v", err)
			api.WriteError(w, http.StatusBadGateway, api.ErrBadRequest, "GitHub is unreachable")
		}
		return
	}
	u, ok := h.signedIn(w, r, token)
	if !ok {
		return
	}
	gt, expires, err := MintToken(h.d.Store, u.ID)
	if err != nil {
		log.Printf("account: mint token: %v", err)
		api.WriteError(w, http.StatusInternalServerError, api.ErrInternal, "cannot issue a token")
		return
	}
	api.WriteJSON(w, http.StatusOK, api.DeviceTokenResponse{Token: gt, ExpiresAt: expires, Login: u.Login})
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
