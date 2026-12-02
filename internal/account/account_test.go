package account

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequire(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	for _, tc := range []struct {
		name string
		user *User
		want int
	}{
		{"no user", nil, http.StatusUnauthorized},
		{"blocked", &User{ID: 1, Login: "x", Blocked: true}, http.StatusForbidden},
		{"signed in", &User{ID: 1, Login: "x"}, http.StatusNoContent},
	} {
		r := httptest.NewRequest(http.MethodPost, "/api/previews", nil)
		if tc.user != nil {
			r = r.WithContext(WithUser(r.Context(), *tc.user))
		}
		rec := httptest.NewRecorder()
		Require(ok).ServeHTTP(rec, r)
		if rec.Code != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, rec.Code, tc.want)
		}
	}
}
