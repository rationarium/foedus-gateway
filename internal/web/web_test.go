package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/rationarium/foedus-gateway/internal/account"
	"github.com/rationarium/foedus-gateway/internal/api"
	"github.com/rationarium/foedus-gateway/internal/preview"
	"github.com/rationarium/foedus-gateway/internal/renderer"
	"github.com/rationarium/foedus-gateway/internal/store"
)

const (
	publicURL = "https://foedus.test"
	secret    = "test-secret"
)

// seen is one request the stub renderer received.
type seen struct {
	Method, Path, ContentType, Cookie string
	Form                              url.Values
}

type rig struct {
	t       *testing.T
	st      *store.Store
	svc     *preview.Service
	handler http.Handler
	now     time.Time
	mu      sync.Mutex
	reqs    []seen
	user    account.User
}

func (g *rig) clock() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now
}

func (g *rig) advance(d time.Duration) {
	g.mu.Lock()
	g.now = g.now.Add(d)
	g.mu.Unlock()
}

func (g *rig) received() []seen {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]seen(nil), g.reqs...)
}

func newRig(t *testing.T) *rig {
	t.Helper()
	g := &rig{t: t, now: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		g.mu.Lock()
		g.reqs = append(g.reqs, seen{r.Method, r.URL.RequestURI(), r.Header.Get("Content-Type"), r.Header.Get("Cookie"), r.PostForm})
		g.mu.Unlock()
		io.WriteString(w, "rendered "+r.Method+" "+r.URL.RequestURI())
	}))
	t.Cleanup(stub.Close)
	rc, err := renderer.New(stub.URL, 2, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g.st = st
	g.svc = preview.New(st, rc, secret, publicURL, g.clock)
	g.user = g.addUser(42, "octo")

	mux := http.NewServeMux()
	Register(mux, Deps{Preview: g.svc, Renderer: rc})
	// Stands in for account.Middleware: the user comes from the test.
	g.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-Anonymous") == "" {
			g.mu.Lock()
			u := g.user
			g.mu.Unlock()
			r = r.WithContext(account.WithUser(r.Context(), u))
		}
		mux.ServeHTTP(w, r)
	})
	return g
}

func (g *rig) addUser(githubID int64, login string) account.User {
	g.t.Helper()
	now := g.now.Format(store.TimeFormat)
	res, err := g.st.DB.Exec(`INSERT INTO users (github_id, login, created_at, last_seen_at) VALUES (?, ?, ?, ?)`, githubID, login, now, now)
	if err != nil {
		g.t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return account.User{ID: id, GitHubID: githubID, Login: login}
}

func (g *rig) do(method, path, body string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	g.handler.ServeHTTP(rec, r)
	return rec
}

func (g *rig) create(source string) *httptest.ResponseRecorder {
	return g.do("POST", "/api/previews", `{"source":`+quote(source)+`}`, "Content-Type", "application/json")
}

func quote(s string) string { b, _ := json.Marshal(s); return string(b) }

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var e api.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("not an ErrorResponse: %q", rec.Body.String())
	}
	return e.Error
}

func (g *rig) created(source string) (id string, resp api.PreviewResponse) {
	g.t.Helper()
	rec := g.create(source)
	if rec.Code != http.StatusCreated {
		g.t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	json.Unmarshal(rec.Body.Bytes(), &resp)
	return strings.TrimPrefix(resp.URL, publicURL+"/p/"), resp
}

func signWith(t *testing.T, method jwt.SigningMethod, key any, claims jwt.MapClaims) string {
	t.Helper()
	s, err := jwt.NewWithClaims(method, claims).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func renderForm(tok string) string { return url.Values{"problemJWT": {tok}}.Encode() }

const formType = "application/x-www-form-urlencoded"

func TestQuotaIs10PerUTCDayThenResets(t *testing.T) {
	g := newRig(t)
	g.now = time.Date(2026, 12, 1, 23, 0, 0, 0, time.UTC)
	for i := 1; i <= 10; i++ {
		_, resp := g.created("x")
		if resp.RemainingToday != 10-i {
			t.Fatalf("preview %d: remaining %d, want %d", i, resp.RemainingToday, 10-i)
		}
	}
	rec := g.create("x")
	if rec.Code != 429 || errCode(t, rec) != "quota_exhausted" {
		t.Fatalf("11th: %d %s", rec.Code, rec.Body)
	}
	g.advance(time.Hour) // 00:00 UTC the next day
	if rec := g.create("x"); rec.Code != 201 {
		t.Fatalf("next UTC day: %d %s", rec.Code, rec.Body)
	}
}

func TestCreateResponseAndDefaults(t *testing.T) {
	g := newRig(t)
	id, resp := g.created("DOCUMENT();")
	if len(id) != 26 || strings.Trim(id, "abcdefghijklmnopqrstuvwxyz234567") != "" {
		t.Fatalf("id %q is not 26 lowercase base32 characters", id)
	}
	if want := g.now.Add(time.Hour); !resp.ExpiresAt.Equal(want) {
		t.Fatalf("expires_at %v, want %v", resp.ExpiresAt, want)
	}
	p, err := g.svc.Lookup(context.Background(), id)
	if err != nil || p.Seed != 1234 || p.Source != "DOCUMENT();" {
		t.Fatalf("stored %+v, %v: want seed 1234", p, err)
	}
	rec := g.do("POST", "/api/previews", `{"source":"s","seed":7}`)
	var r2 api.PreviewResponse
	json.Unmarshal(rec.Body.Bytes(), &r2)
	p, _ = g.svc.Lookup(context.Background(), strings.TrimPrefix(r2.URL, publicURL+"/p/"))
	if p.Seed != 7 {
		t.Fatalf("seed %d, want 7", p.Seed)
	}
}

func TestCreateRefusals(t *testing.T) {
	g := newRig(t)
	if rec := g.do("POST", "/api/previews", `{"source":"x"}`, "X-Test-Anonymous", "1"); rec.Code != 401 {
		t.Fatalf("anonymous: %d", rec.Code)
	}
	g.user.Blocked = true
	if rec := g.create("x"); rec.Code != 403 || errCode(t, rec) != "blocked" {
		t.Fatalf("blocked: %d %s", rec.Code, rec.Body)
	}
	g.user.Blocked = false
	if rec := g.do("POST", "/api/previews", `not json`); rec.Code != 400 {
		t.Fatalf("bad json: %d", rec.Code)
	}
	if rec := g.do("POST", "/api/previews", `{"source":""}`); rec.Code != 400 {
		t.Fatalf("empty source: %d", rec.Code)
	}
	big := strings.Repeat("a", 256<<10)
	if rec := g.create(big); rec.Code != 413 || errCode(t, rec) != "too_large" {
		t.Fatalf("256 KiB source: %d %s", rec.Code, rec.Body.String()[:40])
	}
	var n int
	g.st.DB.QueryRow(`SELECT count(*) FROM previews`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d previews stored by refused requests", n)
	}
}

func TestViewSendsExactlyTheContractClaims(t *testing.T) {
	g := newRig(t)
	id, _ := g.created("DOCUMENT(); # src")
	rec := g.do("GET", "/p/"+id, "", "Cookie", "session=secret", "Authorization", "Bearer abc")
	if rec.Code != 200 || rec.Body.String() != "rendered POST /render-api" {
		t.Fatalf("view: %d %q", rec.Code, rec.Body)
	}
	got := g.received()
	if len(got) != 1 || got[0].Method != "POST" || got[0].ContentType != formType {
		t.Fatalf("renderer saw %+v", got)
	}
	tok := got[0].Form.Get("problemJWT")
	claims := jwt.MapClaims{}
	if _, err := jwt.NewParser(jwt.WithValidMethods([]string{"HS256"}), jwt.WithAudience(publicURL)).ParseWithClaims(tok, claims, func(*jwt.Token) (any, error) { return []byte(secret), nil }); err != nil {
		t.Fatalf("token does not verify: %v", err)
	}
	var keys []string
	for k := range claims {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := []string{"aud", "iat", "isInstructor", "outputFormat", "preview", "problemSeed", "problemSource", "sub"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("claims %v, want exactly %v", keys, want)
	}
	if claims["aud"] != publicURL || claims["problemSource"] != "DOCUMENT(); # src" || claims["problemSeed"] != float64(1234) ||
		claims["isInstructor"] != float64(1) || claims["outputFormat"] != "default" || claims["preview"] != id || claims["sub"] != "github:42" ||
		claims["iat"] != float64(g.now.Unix()) {
		t.Fatalf("claim values %v", claims)
	}
}

func TestExpiryAndUnknownIDs(t *testing.T) {
	g := newRig(t)
	id, _ := g.created("x")
	g.advance(time.Hour - time.Second)
	if rec := g.do("GET", "/p/"+id, ""); rec.Code != 200 {
		t.Fatalf("just before expiry: %d", rec.Code)
	}
	g.advance(time.Second)
	rec := g.do("GET", "/p/"+id, "")
	if rec.Code != 410 || errCode(t, rec) != "expired" {
		t.Fatalf("at expiry: %d %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{"aaaaaaaaaaaaaaaaaaaaaaaaaa", "short", "a%2Fb"} {
		rec := g.do("GET", "/p/"+bad, "")
		if rec.Code != 404 || errCode(t, rec) != "not_found" {
			t.Fatalf("unknown %q: %d %s", bad, rec.Code, rec.Body)
		}
	}
	if n := len(g.received()); n != 1 {
		t.Fatalf("renderer saw %d requests, want only the one before expiry", n)
	}
}

func TestRenderAPIGuard(t *testing.T) {
	g := newRig(t)
	id, _ := g.created("x")
	live := func() jwt.MapClaims {
		return jwt.MapClaims{"aud": publicURL, "preview": id, "problemSource": "x", "sub": "github:42"}
	}
	post := func(tok string) *httptest.ResponseRecorder {
		return g.do("POST", "/render-api", renderForm(tok), "Content-Type", formType)
	}
	check := func(name string, rec *httptest.ResponseRecorder, code int, errName string) {
		t.Helper()
		if rec.Code != code || (errName != "" && errCode(t, rec) != errName) {
			t.Errorf("%s: %d %s, want %d %s", name, rec.Code, rec.Body, code, errName)
		}
	}

	check("no token", g.do("POST", "/render-api", "other=1", "Content-Type", formType), 400, "bad_request")
	check("other key", post(signWith(t, jwt.SigningMethodHS256, []byte("not-the-secret"), live())), 403, "forbidden")
	check("alg none", post(signWith(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, live())), 403, "forbidden")
	check("HS512", post(signWith(t, jwt.SigningMethodHS512, []byte(secret), live())), 403, "forbidden")
	wrongAud := live()
	wrongAud["aud"] = "https://elsewhere.test"
	check("wrong aud", post(signWith(t, jwt.SigningMethodHS256, []byte(secret), wrongAud)), 403, "forbidden")
	noPreview := live()
	delete(noPreview, "preview")
	check("no preview claim", post(signWith(t, jwt.SigningMethodHS256, []byte(secret), noPreview)), 403, "forbidden")
	unknown := live()
	unknown["preview"] = "aaaaaaaaaaaaaaaaaaaaaaaaaa"
	check("unknown preview", post(signWith(t, jwt.SigningMethodHS256, []byte(secret), unknown)), 404, "not_found")
	if n := len(g.received()); n != 0 {
		t.Fatalf("renderer saw %d requests from refused forms", n)
	}

	good := signWith(t, jwt.SigningMethodHS256, []byte(secret), live())
	rec := g.do("POST", "/render-api", renderForm(good)+"&answer=42", "Content-Type", formType, "Cookie", "session=secret")
	check("live", rec, 200, "")
	got := g.received()
	if len(got) != 1 || got[0].Path != "/render-api" || got[0].Form.Get("problemJWT") != good || got[0].Form.Get("answer") != "42" || got[0].Cookie != "" {
		t.Fatalf("renderer saw %+v, want the form intact and no cookie", got)
	}

	g.advance(time.Hour)
	check("expired", post(good), 410, "expired")
	if n := len(g.received()); n != 1 {
		t.Fatalf("renderer saw %d requests, want 1", n)
	}
}

func TestRenderAPIRateLimitPerPreview(t *testing.T) {
	g := newRig(t)
	id, _ := g.created("x")
	other, _ := g.created("y")
	form := func(id string) string {
		return renderForm(signWith(t, jwt.SigningMethodHS256, []byte(secret), jwt.MapClaims{"aud": publicURL, "preview": id}))
	}
	for i := 0; i < 60; i++ {
		if rec := g.do("POST", "/render-api", form(id), "Content-Type", formType); rec.Code != 200 {
			t.Fatalf("request %d: %d", i+1, rec.Code)
		}
	}
	rec := g.do("POST", "/render-api", form(id), "Content-Type", formType)
	if rec.Code != 429 || errCode(t, rec) != "rate_limited" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("61st: %d %s", rec.Code, rec.Body)
	}
	if rec := g.do("POST", "/render-api", form(other), "Content-Type", formType); rec.Code != 200 {
		t.Fatalf("another preview: %d", rec.Code)
	}
	g.advance(time.Minute)
	if rec := g.do("POST", "/render-api", form(id), "Content-Type", formType); rec.Code != 200 {
		t.Fatalf("after the window: %d", rec.Code)
	}
}

func TestRenderAPIBodyCap(t *testing.T) {
	g := newRig(t)
	rec := g.do("POST", "/render-api", "problemJWT=x&pad="+strings.Repeat("a", 256<<10), "Content-Type", formType)
	if rec.Code != 413 || errCode(t, rec) != "too_large" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestOnlyRenderAPIAndGetsReachTheRenderer(t *testing.T) {
	g := newRig(t)
	for _, c := range []struct{ method, path string }{
		{"POST", "/render-api/hint"},
		{"POST", "/render-api/callback"},
		{"POST", "/render-api/admin/x"},
		{"POST", "/render-api/"},
		{"PUT", "/p/x"},
		{"DELETE", "/render-api"},
		{"POST", "/render-ptx"},
		{"POST", "/anything"},
		{"HEAD", "/pg_files/tmp/x.png"},
		{"GET", "/die"},
		{"GET", "/timeout"},
		{"GET", "/render-ptx"},
	} {
		rec := g.do(c.method, c.path, "")
		if rec.Code != 403 || errCode(t, rec) != "forbidden" {
			t.Errorf("%s %s: %d %s, want 403 forbidden", c.method, c.path, rec.Code, rec.Body)
		}
	}
	if n := len(g.received()); n != 0 {
		t.Fatalf("renderer saw %d requests", n)
	}

	rec := g.do("GET", "/pg_files/tmp/x.png?v=1", "", "Cookie", "session=secret")
	if rec.Code != 200 || rec.Body.String() != "rendered GET /pg_files/tmp/x.png?v=1" {
		t.Fatalf("GET asset: %d %q", rec.Code, rec.Body)
	}
	if got := g.received(); len(got) != 1 || got[0].Cookie != "" {
		t.Fatalf("renderer saw %+v, want one cookieless GET", got)
	}
	for _, p := range []string{"/api/previews", "/auth/nope", "/p/"} {
		if rec := g.do("GET", p, ""); rec.Code != 404 {
			t.Errorf("GET %s: %d, want 404 (gateway-owned)", p, rec.Code)
		}
	}
}

func TestLanding(t *testing.T) {
	g := newRig(t)
	rec := g.do("GET", "/", "", "X-Test-Anonymous", "1")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") ||
		!strings.Contains(body, `href="`+PrivacyURL+`"`) || !strings.Contains(body, `href="/auth/login"`) {
		t.Fatalf("landing: %d %s", rec.Code, body)
	}
	if PrivacyURL != "https://rationarium.org/policies/privacy-policy#foedus-public-renderer" {
		t.Fatalf("privacy URL %s", PrivacyURL)
	}
	if n := len(g.received()); n != 0 {
		t.Fatalf("landing reached the renderer")
	}

	g.user.Login = `<script>alert(1)</script>`
	body = g.do("GET", "/", "").Body.String()
	if strings.Contains(body, "<script>") || !strings.Contains(body, "&lt;script&gt;") {
		t.Fatalf("login not escaped: %s", body)
	}
}

func TestSweeperDeletesExpiredPreviewsAndOldUsage(t *testing.T) {
	g := newRig(t)
	id, _ := g.created("x")
	g.advance(30 * time.Minute)
	later, _ := g.created("y")
	count := func(table string) (n int) {
		g.st.DB.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n)
		return
	}

	g.svc.Sweep(context.Background())
	if count("previews") != 2 {
		t.Fatal("sweep removed live previews")
	}
	g.advance(30 * time.Minute) // the first is now at its expiry
	g.svc.Sweep(context.Background())
	if _, err := g.svc.Lookup(context.Background(), id); err != preview.ErrExpired {
		t.Fatalf("expired preview after sweep: %v, want a tombstone (ErrExpired)", err)
	}
	if _, err := g.svc.Lookup(context.Background(), later); err != nil {
		t.Fatalf("live preview after sweep: %v", err)
	}
	if count("usage") != 1 {
		t.Fatal("today's usage row removed")
	}

	g.advance(preview.TombstoneRetention)
	g.svc.Sweep(context.Background())
	if _, err := g.svc.Lookup(context.Background(), id); err != preview.ErrNotFound {
		t.Fatalf("expired preview 24 h on: %v, want its row gone", err)
	}
	g.advance(14*24*time.Hour + 24*time.Hour - preview.TombstoneRetention)
	g.svc.Sweep(context.Background())
	if count("usage") != 0 || count("previews") != 0 {
		t.Fatalf("usage %d, previews %d after 15 days, want both empty", count("usage"), count("previews"))
	}
}

func TestAccessLogDailyFilesKeep14AndNoBodies(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	l := NewAccessLog(dir, func() time.Time { return now })
	h := l.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusTeapot)
	}))
	for day := 0; day < 16; day++ {
		r := httptest.NewRequest("POST", "/api/previews?code=oauth", strings.NewReader("SECRET-SOURCE"))
		r = r.WithContext(account.WithUser(r.Context(), account.User{ID: 5}))
		h.ServeHTTP(httptest.NewRecorder(), r)
		now = now.Add(24 * time.Hour)
	}
	names, _ := filepath.Glob(filepath.Join(dir, "access-*.log"))
	if len(names) != 14 {
		t.Fatalf("%d files kept, want 14", len(names))
	}
	sort.Strings(names)
	if filepath.Base(names[0]) != "access-2026-12-03.log" {
		t.Fatalf("oldest kept %s", names[0])
	}
	b, _ := os.ReadFile(names[13])
	line := string(b)
	if !strings.Contains(line, " POST /api/previews 418 ") || !strings.HasSuffix(strings.TrimSpace(line), "user=5") ||
		strings.Contains(line, "SECRET") || strings.Contains(line, "oauth") {
		t.Fatalf("log line %q", line)
	}
}
