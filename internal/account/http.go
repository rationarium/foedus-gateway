package account

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/rationarium/foedus-gateway/internal/api"
	"github.com/rationarium/foedus-gateway/internal/config"
	"github.com/rationarium/foedus-gateway/internal/github"
	"github.com/rationarium/foedus-gateway/internal/store"
)

const (
	stateCookie   = "foedus_oauth_state"
	stateLifetime = 10 * time.Minute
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
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, ok := resolve(d, r); ok {
			r = r.WithContext(WithUser(r.Context(), u))
		}
		next.ServeHTTP(w, r)
	})
}

// resolve reads the bearer token when the request carries one and the session
// cookie otherwise.
func resolve(d Deps, r *http.Request) (User, bool) {
	if token, ok := bearer(r); ok {
		u, ok, err := UserForToken(d.Store, token)
		if err != nil {
			log.Printf("account: token lookup: %v", err)
			return User{}, false
		}
		return u, ok
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return User{}, false
	}
	id, issued, ok := verifySession(d.Config.SessionKey, c.Value, time.Now())
	if !ok {
		return User{}, false
	}
	u, validAfter, err := sessionUser(d.Store, id)
	if err != nil || issued.Before(validAfter) {
		return User{}, false
	}
	return u, true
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

// RegisterRoutes adds GET /auth/login, GET /auth/callback, POST /auth/device,
// POST /auth/device/token and POST /auth/logout to mux.
func RegisterRoutes(mux *http.ServeMux, d Deps) {
	h := &handlers{d: d, gh: github.New(d.Config.GitHubURL, d.Config.GitHubAPIURL, d.Config.GitHubClientID, d.Config.GitHubClientSecret)}
	mux.HandleFunc("GET /auth/login", h.login)
	mux.HandleFunc("GET /auth/callback", h.callback)
	mux.HandleFunc("POST /auth/device", h.deviceStart)
	mux.HandleFunc("POST /auth/device/token", h.deviceToken)
	mux.HandleFunc("POST /auth/logout", h.logout)
}

func (h *handlers) redirectURI() string {
	return strings.TrimRight(h.d.Config.PublicURL, "/") + "/auth/callback"
}

// login sends the browser to GitHub with a random single-use state held in a
// short-lived cookie.
func (h *handlers) login(w http.ResponseWriter, r *http.Request) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		api.WriteError(w, http.StatusInternalServerError, api.ErrBadRequest, "cannot start sign-in")
		return
	}
	state := base64.RawURLEncoding.EncodeToString(raw)
	http.SetCookie(w, &http.Cookie{
		Name:     stateCookie,
		Value:    state,
		Path:     "/auth",
		MaxAge:   int(stateLifetime.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, h.gh.AuthorizeURL(state, h.redirectURI()), http.StatusFound)
}

// callback checks the state against its cookie (which it spends either way),
// exchanges the code, and starts a session.
func (h *handlers) callback(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(stateCookie)
	http.SetCookie(w, clearCookie(stateCookie, "/auth"))
	got := r.URL.Query().Get("state")
	if err != nil || c.Value == "" || got == "" || subtle.ConstantTimeCompare([]byte(c.Value), []byte(got)) != 1 {
		api.WriteError(w, http.StatusBadRequest, api.ErrBadRequest, "sign-in state does not match; start again")
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" || r.URL.Query().Get("error") != "" {
		api.WriteError(w, http.StatusBadRequest, api.ErrBadRequest, "GitHub did not authorize the sign-in")
		return
	}
	token, err := h.gh.ExchangeCode(r.Context(), code, h.redirectURI())
	if err != nil {
		var oe *github.OAuthError
		if errors.As(err, &oe) {
			api.WriteError(w, http.StatusBadRequest, api.ErrBadRequest, "GitHub rejected the sign-in code")
			return
		}
		log.Printf("account: code exchange: %v", err)
		api.WriteError(w, http.StatusBadGateway, api.ErrBadRequest, "GitHub is unreachable")
		return
	}
	u, ok := h.signedIn(w, r, token)
	if !ok {
		return
	}
	http.SetCookie(w, sessionCookieFor(h.d.Config.SessionKey, u.ID, time.Now()))
	http.Redirect(w, r, "/", http.StatusFound)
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
		api.WriteError(w, http.StatusInternalServerError, api.ErrBadRequest, "cannot record the sign-in")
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
		api.WriteError(w, http.StatusInternalServerError, api.ErrBadRequest, "cannot issue a token")
		return
	}
	api.WriteJSON(w, http.StatusOK, api.DeviceTokenResponse{Token: gt, ExpiresAt: expires, Login: u.Login})
}

// logout revokes the bearer token when the request carries one, refuses every
// session cookie issued so far to the user of a valid session cookie, and
// clears the cookie.
func (h *handlers) logout(w http.ResponseWriter, r *http.Request) {
	if token, ok := bearer(r); ok {
		if err := RevokeToken(h.d.Store, token); err != nil {
			log.Printf("account: revoke token: %v", err)
		}
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		if id, _, ok := verifySession(h.d.Config.SessionKey, c.Value, time.Now()); ok {
			if err := RevokeSessions(h.d.Store, id); err != nil {
				log.Printf("account: revoke sessions: %v", err)
			}
		}
	}
	http.SetCookie(w, clearCookie(sessionCookie, "/"))
	w.WriteHeader(http.StatusNoContent)
}
