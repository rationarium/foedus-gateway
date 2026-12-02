package preview_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/rationarium/foedus-gateway/internal/api"
	"github.com/rationarium/foedus-gateway/internal/preview"
)

const browserAccept = "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8"

// answer is one response from the rig's mux.
func (g *tombRig) answer(method, path, accept string, form url.Values) *httptest.ResponseRecorder {
	g.t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	rec := httptest.NewRecorder()
	g.mux.ServeHTTP(rec, req)
	return rec
}

func assertHTMLPage(t *testing.T, rec *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d", rec.Code, status)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != "default-src 'none'; style-src 'unsafe-inline'" {
		t.Errorf("Content-Security-Policy = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
	if !strings.Contains(rec.Body.String(), want) {
		t.Errorf("body does not contain %q:\n%s", want, rec.Body.String())
	}
}

func assertJSONError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d", rec.Code, status)
	}
	var e api.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("body is not ErrorResponse JSON: %v\n%s", err, rec.Body.String())
	}
	if e.Error != code {
		t.Fatalf("error = %q, want %q", e.Error, code)
	}
}

func TestExpiredPreviewPageForBrowser(t *testing.T) {
	g := newTombRig(t)
	id := g.create("stale source")
	g.advance(preview.TTL)

	assertHTMLPage(t, g.answer(http.MethodGet, "/p/"+id, browserAccept, nil),
		http.StatusGone, "This preview has expired")
}

func TestExpiredPreviewJSONWithoutHTMLAccept(t *testing.T) {
	g := newTombRig(t)
	id := g.create("stale source")
	g.advance(preview.TTL)

	assertJSONError(t, g.answer(http.MethodGet, "/p/"+id, "", nil), http.StatusGone, api.ErrExpired)
	assertJSONError(t, g.answer(http.MethodGet, "/p/"+id, "application/json", nil), http.StatusGone, api.ErrExpired)
}

func TestUnknownPreviewPageForBrowser(t *testing.T) {
	g := newTombRig(t)
	unknown := strings.Repeat("a", 26)

	assertHTMLPage(t, g.answer(http.MethodGet, "/p/"+unknown, browserAccept, nil),
		http.StatusNotFound, "No preview here")
}

func TestUnknownPreviewJSONWithoutHTMLAccept(t *testing.T) {
	g := newTombRig(t)
	unknown := strings.Repeat("a", 26)

	assertJSONError(t, g.answer(http.MethodGet, "/p/"+unknown, "", nil), http.StatusNotFound, api.ErrNotFound)
	assertJSONError(t, g.answer(http.MethodGet, "/p/"+unknown, "application/json", nil), http.StatusNotFound, api.ErrNotFound)
}

func TestStaleRenderPostPageForBrowser(t *testing.T) {
	g := newTombRig(t)
	id := g.create("stale source")
	g.advance(preview.TTL)

	tok, err := g.svc.Sign(preview.Preview{ID: id, GitHubID: g.u.GitHubID, Source: "x", Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"problemJWT": {tok}}
	assertHTMLPage(t, g.answer(http.MethodPost, "/render-api", browserAccept, form),
		http.StatusGone, "This preview has expired")
	assertJSONError(t, g.answer(http.MethodPost, "/render-api", "", form), http.StatusGone, api.ErrExpired)
}
