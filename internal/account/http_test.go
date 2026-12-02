package account

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rationarium/foedus-gateway/internal/api"
	"github.com/rationarium/foedus-gateway/internal/config"
	"github.com/rationarium/foedus-gateway/internal/store"
)

// fakeGitHub stands in for github.com and api.github.com.
type fakeGitHub struct {
	deviceError string // error code the device token endpoint answers with, if any
	user        string // JSON body of GET /user
	srv         *httptest.Server
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{user: `{"id": 4242, "login": "octocat"}`}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/device/code", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Header.Get("Accept") != "application/json" || r.Form.Get("client_id") != "cid" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"device_code":"dev123","user_code":"ABCD-1234","verification_uri":"https://github.com/login/device","expires_in":900,"interval":5}`))
	})
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		if r.Form.Get("grant_type") != "" {
			if r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:device_code" || r.Form.Get("device_code") != "dev123" {
				w.Write([]byte(`{"error":"incorrect_device_code"}`))
				return
			}
			if f.deviceError != "" {
				w.Write([]byte(`{"error":"` + f.deviceError + `"}`))
				return
			}
			w.Write([]byte(`{"access_token":"gho_device","token_type":"bearer"}`))
			return
		}
		if r.Form.Get("code") != "goodcode" || r.Form.Get("client_secret") != "csecret" {
			w.Write([]byte(`{"error":"bad_verification_code"}`))
			return
		}
		w.Write([]byte(`{"access_token":"gho_web","token_type":"bearer"}`))
	})
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer gho_") {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Write([]byte(f.user))
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

type env struct {
	d    Deps
	gh   *fakeGitHub
	http http.Handler
}

func newEnv(t *testing.T) *env {
	st, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	gh := newFakeGitHub(t)
	d := Deps{Store: st, Config: config.Config{
		PublicURL:          "https://node.example",
		GitHubClientID:     "cid",
		GitHubClientSecret: "csecret",
		SessionKey:         "session-key-for-tests",
		GitHubURL:          gh.srv.URL,
		GitHubAPIURL:       gh.srv.URL,
	}}
	mux := http.NewServeMux()
	RegisterRoutes(mux, d)
	mux.Handle("GET /probe", Require(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := UserFromContext(r.Context())
		w.Write([]byte(u.Login))
	})))
	return &env{d: d, gh: gh, http: Middleware(d, mux)}
}

func (e *env) do(r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.http.ServeHTTP(rec, r)
	return rec
}

func (e *env) probe(mod func(*http.Request)) int {
	r := httptest.NewRequest(http.MethodGet, "/probe", nil)
	mod(r)
	return e.do(r).Code
}

func (e *env) pollDevice(t *testing.T) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/auth/device/token", strings.NewReader(`{"device_code":"dev123"}`))
	return e.do(r)
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	var er api.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &er); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return er.Error
}

func cookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestDeviceStart(t *testing.T) {
	e := newEnv(t)
	rec := e.do(httptest.NewRequest(http.MethodPost, "/auth/device", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var got api.DeviceStartResponse
	json.Unmarshal(rec.Body.Bytes(), &got)
	if got.DeviceCode != "dev123" || got.UserCode != "ABCD-1234" || got.Interval != 5 || got.ExpiresIn != 900 {
		t.Errorf("response %+v", got)
	}
	e.gh.srv.Close()
	if rec := e.do(httptest.NewRequest(http.MethodPost, "/auth/device", nil)); rec.Code != http.StatusBadGateway {
		t.Errorf("unreachable GitHub: %d, want 502", rec.Code)
	}
}

func TestDeviceFlowPendingCodes(t *testing.T) {
	e := newEnv(t)
	for _, code := range []string{"authorization_pending", "slow_down", "expired_token", "access_denied"} {
		e.gh.deviceError = code
		rec := e.pollDevice(t)
		if rec.Code != http.StatusBadRequest || errCode(t, rec) != code {
			t.Errorf("%s: %d %s", code, rec.Code, rec.Body)
		}
	}
	e.gh.deviceError = "incorrect_device_code"
	if rec := e.pollDevice(t); rec.Code != http.StatusBadRequest || errCode(t, rec) != api.ErrBadRequest {
		t.Errorf("unknown code: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do(httptest.NewRequest(http.MethodPost, "/auth/device/token", strings.NewReader(`{}`))); rec.Code != http.StatusBadRequest {
		t.Errorf("no device_code: %d", rec.Code)
	}
}

func TestDeviceFlowSuccess(t *testing.T) {
	e := newEnv(t)
	rec := e.pollDevice(t)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var got api.DeviceTokenResponse
	json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Token == "" || got.Login != "octocat" {
		t.Fatalf("response %+v", got)
	}
	if d := time.Until(got.ExpiresAt); d < 29*24*time.Hour || d > 31*24*time.Hour {
		t.Errorf("expires in %v, want about 30 days", d)
	}
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+got.Token) }
	if code := e.probe(bearer); code != http.StatusOK {
		t.Errorf("token on Require: %d", code)
	}
	if code := e.probe(func(r *http.Request) { r.Header.Set("Authorization", "Bearer wrong") }); code != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", code)
	}

	sum := sha256.Sum256([]byte(got.Token))
	var hash string
	var rows int
	e.d.Store.DB.QueryRow(`SELECT count(*) FROM tokens`).Scan(&rows)
	e.d.Store.DB.QueryRow(`SELECT hash FROM tokens`).Scan(&hash)
	if rows != 1 || hash != hex.EncodeToString(sum[:]) || hash == got.Token {
		t.Errorf("stored %d rows, hash %q", rows, hash)
	}
	var dump string
	e.d.Store.DB.QueryRow(`SELECT group_concat(hash || user_id || created_at || expires_at, '|') FROM tokens`).Scan(&dump)
	if strings.Contains(dump, got.Token) || strings.Contains(dump, "gho_") {
		t.Error("a raw token reached the database")
	}
	var used *string
	e.d.Store.DB.QueryRow(`SELECT last_used_at FROM tokens`).Scan(&used)
	if used == nil {
		t.Error("last_used_at not stamped")
	}
}

func TestExpiredTokenIs401(t *testing.T) {
	e := newEnv(t)
	var got api.DeviceTokenResponse
	json.Unmarshal(e.pollDevice(t).Body.Bytes(), &got)
	past := time.Now().UTC().Add(-time.Minute).Format(store.TimeFormat)
	if _, err := e.d.Store.DB.Exec(`UPDATE tokens SET expires_at = ?`, past); err != nil {
		t.Fatal(err)
	}
	if code := e.probe(func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+got.Token) }); code != http.StatusUnauthorized {
		t.Errorf("expired token: %d, want 401", code)
	}
}

func TestBlockedUser(t *testing.T) {
	e := newEnv(t)
	var got api.DeviceTokenResponse
	json.Unmarshal(e.pollDevice(t).Body.Bytes(), &got)
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+got.Token) }

	if err := SetBlocked(e.d.Store, "OctoCat", true); err != nil {
		t.Fatal(err)
	}
	if code := e.probe(bearer); code != http.StatusForbidden {
		t.Errorf("blocked on Require: %d, want 403", code)
	}
	rec := e.pollDevice(t)
	if rec.Code != http.StatusForbidden || errCode(t, rec) != api.ErrBlocked {
		t.Errorf("blocked on device token: %d %s", rec.Code, rec.Body)
	}

	if err := SetBlocked(e.d.Store, "octocat", false); err != nil {
		t.Fatal(err)
	}
	if code := e.probe(bearer); code != http.StatusOK {
		t.Errorf("after unblock: %d, want 200", code)
	}
	if rec := e.pollDevice(t); rec.Code != http.StatusOK {
		t.Errorf("device token after unblock: %d", rec.Code)
	}
	if err := SetBlocked(e.d.Store, "nobody", true); err != ErrNoUser {
		t.Errorf("unknown login: %v", err)
	}
}

func TestLogoutRevokesToken(t *testing.T) {
	e := newEnv(t)
	var got api.DeviceTokenResponse
	json.Unmarshal(e.pollDevice(t).Body.Bytes(), &got)
	r := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	r.Header.Set("Authorization", "Bearer "+got.Token)
	if rec := e.do(r); rec.Code != http.StatusNoContent {
		t.Fatalf("logout: %d", rec.Code)
	}
	if code := e.probe(func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+got.Token) }); code != http.StatusUnauthorized {
		t.Errorf("revoked token: %d, want 401", code)
	}
}

// startLogin runs GET /auth/login and returns the state GitHub would echo
// back and the cookie that holds it.
func startLogin(t *testing.T, e *env) (string, *http.Cookie) {
	rec := e.do(httptest.NewRequest(http.MethodGet, "/auth/login", nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("login: %d", rec.Code)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Scheme+"://"+loc.Host != e.gh.srv.URL || loc.Path != "/login/oauth/authorize" {
		t.Errorf("redirect to %s", loc)
	}
	q := loc.Query()
	if q.Get("client_id") != "cid" || q.Get("redirect_uri") != "https://node.example/auth/callback" || q.Get("scope") != "" {
		t.Errorf("authorize query %v", q)
	}
	c := cookie(rec, stateCookie)
	if c == nil || c.Value != q.Get("state") || len(c.Value) < 32 {
		t.Fatalf("state cookie %+v, state %q", c, q.Get("state"))
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.MaxAge <= 0 || c.MaxAge > 900 {
		t.Errorf("state cookie attributes %+v", c)
	}
	return q.Get("state"), c
}

func callback(e *env, state, code string, c *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/auth/callback?code="+code+"&state="+url.QueryEscape(state), nil)
	if c != nil {
		r.AddCookie(c)
	}
	return e.do(r)
}

func TestWebFlowWrongState(t *testing.T) {
	e := newEnv(t)
	_, c := startLogin(t, e)
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"wrong state":     callback(e, "forged", "goodcode", c),
		"no cookie":       callback(e, c.Value, "goodcode", nil),
		"empty state":     callback(e, "", "goodcode", c),
		"state not match": callback(e, c.Value+"x", "goodcode", c),
	} {
		if rec.Code != http.StatusBadRequest || errCode(t, rec) != api.ErrBadRequest {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
		if cookie(rec, sessionCookie) != nil {
			t.Errorf("%s: session cookie set", name)
		}
	}
	var n int
	e.d.Store.DB.QueryRow(`SELECT count(*) FROM users`).Scan(&n)
	if n != 0 {
		t.Errorf("%d users created by failed callbacks", n)
	}
}

func TestWebFlowSuccess(t *testing.T) {
	e := newEnv(t)
	state, c := startLogin(t, e)
	rec := callback(e, state, "goodcode", c)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Fatalf("callback: %d %s", rec.Code, rec.Body)
	}
	if sc := cookie(rec, stateCookie); sc == nil || sc.MaxAge >= 0 {
		t.Error("state cookie not cleared")
	}
	s := cookie(rec, sessionCookie)
	if s == nil {
		t.Fatal("no session cookie")
	}
	if !s.HttpOnly || !s.Secure || s.SameSite != http.SameSiteLaxMode || s.MaxAge != 30*24*3600 {
		t.Errorf("session cookie attributes %+v", s)
	}
	if code := e.probe(func(r *http.Request) { r.AddCookie(s) }); code != http.StatusOK {
		t.Errorf("session on Require: %d", code)
	}

	var login string
	var n int
	e.d.Store.DB.QueryRow(`SELECT count(*), max(login) FROM users`).Scan(&n, &login)
	if n != 1 || login != "octocat" {
		t.Errorf("users: %d %q", n, login)
	}
	// A second sign-in refreshes the login on the same row.
	e.gh.user = `{"id": 4242, "login": "renamed"}`
	state, c = startLogin(t, e)
	callback(e, state, "goodcode", c)
	e.d.Store.DB.QueryRow(`SELECT count(*), max(login) FROM users`).Scan(&n, &login)
	if n != 1 || login != "renamed" {
		t.Errorf("after rename: %d %q", n, login)
	}
}

func TestWebFlowBadCodeClearsState(t *testing.T) {
	e := newEnv(t)
	state, c := startLogin(t, e)
	rec := callback(e, state, "badcode", c)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bad code: %d", rec.Code)
	}
	if sc := cookie(rec, stateCookie); sc == nil || sc.MaxAge >= 0 {
		t.Error("state cookie not cleared after a failed callback")
	}
	if rec := callback(e, state, "", c); rec.Code != http.StatusBadRequest {
		t.Errorf("no code: %d", rec.Code)
	}
}

func TestWebFlowBlockedUser(t *testing.T) {
	e := newEnv(t)
	state, c := startLogin(t, e)
	callback(e, state, "goodcode", c)
	SetBlocked(e.d.Store, "octocat", true)
	state, c = startLogin(t, e)
	rec := callback(e, state, "goodcode", c)
	if rec.Code != http.StatusForbidden || cookie(rec, sessionCookie) != nil {
		t.Errorf("blocked callback: %d, session %v", rec.Code, cookie(rec, sessionCookie))
	}
}

func TestSessionCookieIntegrity(t *testing.T) {
	e := newEnv(t)
	u, _ := UpsertUser(e.d.Store, 7, "someone")
	now := time.Now()
	key := e.d.Config.SessionKey
	with := func(v string) func(*http.Request) {
		return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: sessionCookie, Value: v}) }
	}
	if code := e.probe(with(signSession(key, u.ID, now.Add(time.Hour), now))); code != http.StatusOK {
		t.Errorf("valid: %d", code)
	}
	if code := e.probe(with(signSession(key, u.ID, now.Add(-time.Second), now))); code != http.StatusUnauthorized {
		t.Errorf("expired: %d", code)
	}
	if code := e.probe(with(signSession("another-key", u.ID, now.Add(time.Hour), now))); code != http.StatusUnauthorized {
		t.Errorf("wrong key: %d", code)
	}
	good := signSession(key, u.ID, now.Add(time.Hour), now)
	_, sig, _ := strings.Cut(good, ".")
	forged := signSession(key, u.ID+1, now.Add(time.Hour), now)
	forgedPayload, _, _ := strings.Cut(forged, ".")
	if code := e.probe(with(forgedPayload + "." + sig)); code != http.StatusUnauthorized {
		t.Errorf("payload swapped under another signature: %d", code)
	}
	for _, junk := range []string{"", "x", "a.b", "...", good + "x"} {
		if code := e.probe(with(junk)); code != http.StatusUnauthorized {
			t.Errorf("junk %q: %d", junk, code)
		}
	}
	SetBlocked(e.d.Store, "someone", true)
	if code := e.probe(with(signSession(key, u.ID, now.Add(time.Hour), now))); code != http.StatusForbidden {
		t.Errorf("blocked session: %d, want 403", code)
	}
}

// legacySession signs a cookie value in the format issued before issue times.
func legacySession(key string, userID int64, expires time.Time) string {
	payload := fmt.Sprintf("%d.%d", userID, expires.Unix())
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." +
		base64.RawURLEncoding.EncodeToString(mac(key, "session", payload))
}

func signIn(t *testing.T, e *env) *http.Cookie {
	state, c := startLogin(t, e)
	rec := callback(e, state, "goodcode", c)
	s := cookie(rec, sessionCookie)
	if rec.Code != http.StatusFound || s == nil {
		t.Fatalf("sign-in: %d %v", rec.Code, s)
	}
	return s
}

func withCookie(c *http.Cookie) func(*http.Request) {
	return func(r *http.Request) { r.AddCookie(c) }
}

func TestLogoutRevokesIssuedSessions(t *testing.T) {
	e := newEnv(t)
	first := signIn(t, e)
	if code := e.probe(withCookie(first)); code != http.StatusOK {
		t.Fatalf("before logout: %d", code)
	}
	r := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	r.AddCookie(first)
	if rec := e.do(r); rec.Code != http.StatusNoContent {
		t.Fatalf("logout: %d", rec.Code)
	}
	if code := e.probe(withCookie(first)); code != http.StatusUnauthorized {
		t.Errorf("captured cookie after logout: %d, want 401", code)
	}
	second := signIn(t, e)
	if code := e.probe(withCookie(second)); code != http.StatusOK {
		t.Errorf("sign-in after logout: %d, want 200", code)
	}
	if code := e.probe(withCookie(first)); code != http.StatusUnauthorized {
		t.Errorf("old cookie after new sign-in: %d, want 401", code)
	}
}

func TestLegacyCookieSurvivesUntilLogout(t *testing.T) {
	e := newEnv(t)
	u, _ := UpsertUser(e.d.Store, 7, "someone")
	old := &http.Cookie{Name: sessionCookie, Value: legacySession(e.d.Config.SessionKey, u.ID, time.Now().Add(time.Hour))}
	if code := e.probe(withCookie(old)); code != http.StatusOK {
		t.Fatalf("legacy cookie: %d, want 200", code)
	}
	r := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	r.AddCookie(old)
	e.do(r)
	if code := e.probe(withCookie(old)); code != http.StatusUnauthorized {
		t.Errorf("legacy cookie after logout: %d, want 401", code)
	}
}

func TestLogoutWithoutValidSessionRevokesNothing(t *testing.T) {
	e := newEnv(t)
	c := signIn(t, e)
	r := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: "forged.value"})
	e.do(r)
	if code := e.probe(withCookie(c)); code != http.StatusOK {
		t.Errorf("session after unauthenticated logout: %d, want 200", code)
	}
}

func TestLogoutClearsSessionCookie(t *testing.T) {
	e := newEnv(t)
	rec := e.do(httptest.NewRequest(http.MethodPost, "/auth/logout", nil))
	if c := cookie(rec, sessionCookie); rec.Code != http.StatusNoContent || c == nil || c.MaxAge >= 0 {
		t.Errorf("logout: %d %+v", rec.Code, c)
	}
}
