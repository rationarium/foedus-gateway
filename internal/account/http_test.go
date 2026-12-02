package account

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
		w.Write([]byte(`{"error":"unsupported_grant_type"}`))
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
		PublicURL:      "https://node.example",
		GitHubClientID: "cid",
		GitHubURL:      gh.srv.URL,
		GitHubAPIURL:   gh.srv.URL,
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

func TestLogoutWithoutTokenRevokesNothing(t *testing.T) {
	e := newEnv(t)
	var got api.DeviceTokenResponse
	json.Unmarshal(e.pollDevice(t).Body.Bytes(), &got)
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+got.Token) }
	if rec := e.do(httptest.NewRequest(http.MethodPost, "/auth/logout", nil)); rec.Code != http.StatusNoContent {
		t.Fatalf("logout without a token: %d", rec.Code)
	}
	if code := e.probe(bearer); code != http.StatusOK {
		t.Errorf("token after an anonymous logout: %d, want 200", code)
	}
}

func TestBrowserSignInRoutesAreGone(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/auth/login", "/auth/callback?code=x&state=y"} {
		if rec := e.do(httptest.NewRequest(http.MethodGet, p, nil)); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", p, rec.Code)
		}
	}
}

func TestSessionCookieResolvesNoUser(t *testing.T) {
	e := newEnv(t)
	u, err := UpsertUser(e.d.Store, 7, "someone")
	if err != nil {
		t.Fatal(err)
	}
	cookies := []*http.Cookie{
		{Name: "foedus_session", Value: "1"},
		{Name: "foedus_session", Value: fmt.Sprintf("%d", u.ID)},
	}
	for _, c := range cookies {
		if code := e.probe(func(r *http.Request) { r.AddCookie(c) }); code != http.StatusUnauthorized {
			t.Errorf("cookie %q: %d, want 401", c.Value, code)
		}
	}
	var got api.DeviceTokenResponse
	json.Unmarshal(e.pollDevice(t).Body.Bytes(), &got)
	both := func(r *http.Request) {
		r.AddCookie(cookies[0])
		r.Header.Set("Authorization", "Bearer "+got.Token)
	}
	if code := e.probe(both); code != http.StatusOK {
		t.Errorf("bearer beside a cookie: %d, want 200", code)
	}
}
