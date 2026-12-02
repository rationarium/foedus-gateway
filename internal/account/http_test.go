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

// fakeGitHub stands in for api.github.com.
type fakeGitHub struct {
	user     string // JSON body of GET /user
	clientID string // x-oauth-client-id header GET /user answers with; empty omits it
	status   int    // status GET /user answers with when not 200
	srv      *httptest.Server
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{user: `{"id": 4242, "login": "octocat"}`, clientID: "cid"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer gho_") {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if f.status != 0 {
			http.Error(w, "refused", f.status)
			return
		}
		if f.clientID != "" {
			w.Header().Set("X-OAuth-Client-Id", f.clientID)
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

func (e *env) signIn(t *testing.T) *httptest.ResponseRecorder {
	return e.signInWith(`{"github_token":"gho_abc"}`)
}

func (e *env) signInWith(body string) *httptest.ResponseRecorder {
	return e.do(httptest.NewRequest(http.MethodPost, "/auth/github", strings.NewReader(body)))
}

func (e *env) userCount(t *testing.T) int {
	var n int
	if err := e.d.Store.DB.QueryRow(`SELECT count(*) FROM users`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	var er api.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &er); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return er.Error
}

func TestGitHubConfig(t *testing.T) {
	e := newEnv(t)
	rec := e.do(httptest.NewRequest(http.MethodGet, "/auth/github", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var got api.GitHubConfigResponse
	json.Unmarshal(rec.Body.Bytes(), &got)
	want := api.GitHubConfigResponse{
		ClientID:      "cid",
		DeviceCodeURL: e.gh.srv.URL + "/login/device/code",
		TokenURL:      e.gh.srv.URL + "/login/oauth/access_token",
	}
	if got != want {
		t.Errorf("config %+v, want %+v", got, want)
	}
}

func TestDeviceRoutesAreGone(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/auth/device", "/auth/device/token"} {
		if rec := e.do(httptest.NewRequest(http.MethodPost, p, strings.NewReader(`{}`))); rec.Code != http.StatusNotFound {
			t.Errorf("POST %s: %d, want 404", p, rec.Code)
		}
	}
}

func TestSignInRefusals(t *testing.T) {
	e := newEnv(t)
	cases := []struct {
		name     string
		body     string
		clientID string
		status   int
		want     int
		code     string
	}{
		{"another app's client id", `{"github_token":"gho_abc"}`, "Iv23other", 0, http.StatusForbidden, api.ErrWrongApp},
		{"no x-oauth-client-id header", `{"github_token":"gho_abc"}`, "", 0, http.StatusForbidden, api.ErrWrongApp},
		{"GitHub refuses the token", `{"github_token":"gho_abc"}`, "cid", http.StatusUnauthorized, http.StatusUnauthorized, api.ErrUnauthenticated},
		{"GitHub answers 500", `{"github_token":"gho_abc"}`, "cid", http.StatusInternalServerError, http.StatusBadGateway, ""},
		{"empty body", ``, "cid", 0, http.StatusBadRequest, api.ErrBadRequest},
		{"no token", `{}`, "cid", 0, http.StatusBadRequest, api.ErrBadRequest},
		{"oversized body", `{"github_token":"` + strings.Repeat("a", 5000) + `"}`, "cid", 0, http.StatusBadRequest, api.ErrBadRequest},
	}
	for _, c := range cases {
		e.gh.clientID, e.gh.status = c.clientID, c.status
		rec := e.signInWith(c.body)
		if rec.Code != c.want || (c.code != "" && errCode(t, rec) != c.code) {
			t.Errorf("%s: %d %s, want %d %s", c.name, rec.Code, rec.Body, c.want, c.code)
		}
		if n := e.userCount(t); n != 0 {
			t.Errorf("%s: %d users created, want none", c.name, n)
		}
	}
}

func TestSignInUnreachableGitHub(t *testing.T) {
	e := newEnv(t)
	e.gh.srv.Close()
	if rec := e.signIn(t); rec.Code != http.StatusBadGateway {
		t.Errorf("unreachable GitHub: %d, want 502", rec.Code)
	}
	if n := e.userCount(t); n != 0 {
		t.Errorf("%d users created, want none", n)
	}
}

func TestSignInSuccess(t *testing.T) {
	e := newEnv(t)
	rec := e.signIn(t)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var got api.SignInResponse
	json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Token == "" || got.Login != "octocat" {
		t.Fatalf("response %+v", got)
	}
	if n := e.userCount(t); n != 1 {
		t.Errorf("%d users, want 1", n)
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
	var got api.SignInResponse
	json.Unmarshal(e.signIn(t).Body.Bytes(), &got)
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
	var got api.SignInResponse
	json.Unmarshal(e.signIn(t).Body.Bytes(), &got)
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+got.Token) }

	if err := SetBlocked(e.d.Store, "OctoCat", true); err != nil {
		t.Fatal(err)
	}
	if code := e.probe(bearer); code != http.StatusForbidden {
		t.Errorf("blocked on Require: %d, want 403", code)
	}
	rec := e.signIn(t)
	if rec.Code != http.StatusForbidden || errCode(t, rec) != api.ErrBlocked {
		t.Errorf("blocked on sign-in: %d %s", rec.Code, rec.Body)
	}

	if err := SetBlocked(e.d.Store, "octocat", false); err != nil {
		t.Fatal(err)
	}
	if code := e.probe(bearer); code != http.StatusOK {
		t.Errorf("after unblock: %d, want 200", code)
	}
	if rec := e.signIn(t); rec.Code != http.StatusOK {
		t.Errorf("sign-in after unblock: %d", rec.Code)
	}
	if err := SetBlocked(e.d.Store, "nobody", true); err != ErrNoUser {
		t.Errorf("unknown login: %v", err)
	}
}

func TestLogoutRevokesToken(t *testing.T) {
	e := newEnv(t)
	var got api.SignInResponse
	json.Unmarshal(e.signIn(t).Body.Bytes(), &got)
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
	var got api.SignInResponse
	json.Unmarshal(e.signIn(t).Body.Bytes(), &got)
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
	var got api.SignInResponse
	json.Unmarshal(e.signIn(t).Body.Bytes(), &got)
	both := func(r *http.Request) {
		r.AddCookie(cookies[0])
		r.Header.Set("Authorization", "Bearer "+got.Token)
	}
	if code := e.probe(both); code != http.StatusOK {
		t.Errorf("bearer beside a cookie: %d, want 200", code)
	}
}
