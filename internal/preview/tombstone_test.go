package preview_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rationarium/foedus-gateway/internal/account"
	"github.com/rationarium/foedus-gateway/internal/preview"
	"github.com/rationarium/foedus-gateway/internal/store"
)

type nopForwarder struct{}

func (nopForwarder) Forward(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
}

type tombRig struct {
	t   *testing.T
	st  *store.Store
	svc *preview.Service
	now time.Time
	u   account.User
	mux *http.ServeMux
}

func newTombRig(t *testing.T) *tombRig {
	t.Helper()
	g := &tombRig{t: t, now: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	st, err := store.Open(filepath.Join(t.TempDir(), "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g.st = st
	g.svc = preview.New(st, nopForwarder{}, "tomb-secret", "https://rationarium.example", func() time.Time { return g.now })
	stamp := g.now.Format(store.TimeFormat)
	res, err := st.DB.Exec(`INSERT INTO users (github_id, login, created_at, last_seen_at) VALUES (?, ?, ?, ?)`, 7, "tomb", stamp, stamp)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	g.u = account.User{ID: id, GitHubID: 7, Login: "tomb"}
	g.mux = http.NewServeMux()
	g.mux.Handle("GET /p/{id}", g.svc.ViewHandler())
	g.mux.Handle("POST /render-api", g.svc.Guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	return g
}

func (g *tombRig) advance(d time.Duration) { g.now = g.now.Add(d) }

func (g *tombRig) create(source string) string {
	g.t.Helper()
	c, err := g.svc.Create(context.Background(), g.u, source, nil)
	if err != nil {
		g.t.Fatal(err)
	}
	return c.ID
}

func (g *tombRig) sourceOf(id string) (string, bool) {
	var src string
	err := g.st.DB.QueryRow(`SELECT source FROM previews WHERE id = ?`, id).Scan(&src)
	return src, err == nil
}

// viewStatus is GET /p/{id}'s status.
func (g *tombRig) viewStatus(id string) int {
	rec := httptest.NewRecorder()
	g.mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/p/"+id, nil))
	return rec.Code
}

// guardStatus is POST /render-api's status for a form carrying a token signed
// for id, as the gateway itself would sign it.
func (g *tombRig) guardStatus(id string) int {
	g.t.Helper()
	p := preview.Preview{ID: id, GitHubID: g.u.GitHubID, Source: "x", Seed: 1}
	tok, err := g.svc.Sign(p)
	if err != nil {
		g.t.Fatal(err)
	}
	form := url.Values{"problemJWT": {tok}}.Encode()
	req := httptest.NewRequest(http.MethodPost, "/render-api", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	g.mux.ServeHTTP(rec, req)
	return rec.Code
}

func TestExpiredPreviewIsTombstonedBySweep(t *testing.T) {
	g := newTombRig(t)
	id := g.create("secret source")
	g.advance(preview.TTL) // at its expiry

	if g.viewStatus(id) != http.StatusGone || g.guardStatus(id) != http.StatusGone {
		t.Fatal("expired, unswept preview did not answer 410")
	}
	if err := g.svc.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	src, ok := g.sourceOf(id)
	if !ok {
		t.Fatal("swept preview row gone before 24 h past expiry")
	}
	if src != "" {
		t.Fatalf("source after sweep = %q, want empty", src)
	}
	if got := g.viewStatus(id); got != http.StatusGone {
		t.Fatalf("GET /p/{id} after sweep = %d, want 410", got)
	}
	if got := g.guardStatus(id); got != http.StatusGone {
		t.Fatalf("POST /render-api after sweep = %d, want 410", got)
	}
	if _, err := g.svc.Lookup(context.Background(), id); err != preview.ErrExpired {
		t.Fatalf("Lookup after sweep: %v, want ErrExpired", err)
	}
}

func TestTombstoneDeletedAfterRetention(t *testing.T) {
	g := newTombRig(t)
	id := g.create("secret source")
	g.advance(preview.TTL)
	if err := g.svc.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}

	g.advance(preview.TombstoneRetention - time.Minute) // 23 h 59 m past expiry
	if err := g.svc.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := g.sourceOf(id); !ok {
		t.Fatal("tombstone deleted before 24 h past expiry")
	}
	if got := g.viewStatus(id); got != http.StatusGone {
		t.Fatalf("GET /p/{id} before 24 h = %d, want 410", got)
	}

	g.advance(time.Minute) // exactly 24 h past expiry
	if err := g.svc.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := g.sourceOf(id); ok {
		t.Fatal("tombstone kept at 24 h past expiry")
	}
	if _, err := g.svc.Lookup(context.Background(), id); err != preview.ErrNotFound {
		t.Fatalf("Lookup at 24 h: %v, want ErrNotFound", err)
	}
	if got := g.viewStatus(id); got != http.StatusNotFound {
		t.Fatalf("GET /p/{id} at 24 h = %d, want 404", got)
	}
	if got := g.guardStatus(id); got != http.StatusNotFound {
		t.Fatalf("POST /render-api at 24 h = %d, want 404", got)
	}
}

func TestTombstoneDeletedWithoutPriorSweep(t *testing.T) {
	g := newTombRig(t)
	id := g.create("secret source")
	g.advance(preview.TombstoneRetention + preview.TTL) // swept only once, long after expiry
	if err := g.svc.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := g.sourceOf(id); ok {
		t.Fatal("row kept past 24 h when the first sweep came late")
	}
	if got := g.viewStatus(id); got != http.StatusNotFound {
		t.Fatalf("GET /p/{id} = %d, want 404", got)
	}
}

func TestLivePreviewKeepsSource(t *testing.T) {
	g := newTombRig(t)
	id := g.create("live source")
	g.advance(preview.TTL - time.Minute)
	if err := g.svc.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if src, _ := g.sourceOf(id); src != "live source" {
		t.Fatalf("live preview source = %q, want it kept", src)
	}
}
