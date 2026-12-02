package preview_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rationarium/foedus-gateway/internal/account"
	"github.com/rationarium/foedus-gateway/internal/api"
	"github.com/rationarium/foedus-gateway/internal/preview"
)

func TestDefaultDailyLimit(t *testing.T) {
	g := newTombRig(t)
	for i := 0; i < preview.DailyLimit; i++ {
		c, err := g.svc.Create(context.Background(), g.u, "x", nil)
		if err != nil {
			t.Fatalf("preview %d: %v", i+1, err)
		}
		if want := preview.DailyLimit - i - 1; c.Remaining != want {
			t.Fatalf("preview %d: remaining %d, want %d", i+1, c.Remaining, want)
		}
	}
	if _, err := g.svc.Create(context.Background(), g.u, "x", nil); !errors.Is(err, preview.ErrQuota) {
		t.Fatalf("11th preview: %v, want ErrQuota", err)
	}
}

func TestAccountDailyLimit(t *testing.T) {
	g := newTombRig(t)
	three := 3
	if err := account.SetDailyLimit(g.st, g.u.Login, &three); err != nil {
		t.Fatal(err)
	}
	u, err := account.UserByID(g.st, g.u.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		c, err := g.svc.Create(context.Background(), u, "x", nil)
		if err != nil {
			t.Fatalf("preview %d: %v", i+1, err)
		}
		if want := 3 - i - 1; c.Remaining != want {
			t.Fatalf("preview %d: remaining %d, want %d", i+1, c.Remaining, want)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/previews", strings.NewReader(`{"source":"x"}`))
	req = req.WithContext(account.WithUser(req.Context(), u))
	rec := httptest.NewRecorder()
	g.svc.CreateHandler().ServeHTTP(rec, req)
	assertJSONError(t, rec, http.StatusTooManyRequests, api.ErrQuotaExhausted)
	if !strings.Contains(rec.Body.String(), "3 previews a day") {
		t.Errorf("message does not name the limit: %s", rec.Body.String())
	}
}
