package preview

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/rationarium/foedus-gateway/internal/account"
	"github.com/rationarium/foedus-gateway/internal/api"
)

// CreateHandler answers POST /api/previews for the signed-in user in the request
// context.
func (s *Service) CreateHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := account.UserFromContext(r.Context())
		if !ok {
			api.WriteError(w, http.StatusUnauthorized, api.ErrUnauthenticated, "sign in first")
			return
		}
		body, ok := readBody(w, r)
		if !ok {
			return
		}
		var req api.PreviewRequest
		if err := json.Unmarshal(body, &req); err != nil {
			api.WriteError(w, http.StatusBadRequest, api.ErrBadRequest, "the body is not a JSON preview request")
			return
		}
		if req.Source == "" {
			api.WriteError(w, http.StatusBadRequest, api.ErrBadRequest, "source is empty")
			return
		}
		c, err := s.Create(r.Context(), u, req.Source, req.Seed)
		if errors.Is(err, ErrQuota) {
			api.WriteError(w, http.StatusTooManyRequests, api.ErrQuotaExhausted,
				fmt.Sprintf("%d previews a day; the quota resets at 00:00 UTC", LimitFor(u)))
			return
		}
		if err != nil {
			api.WriteError(w, http.StatusInternalServerError, api.ErrInternal, "could not store the preview")
			return
		}
		api.WriteJSON(w, http.StatusCreated, api.PreviewResponse{
			URL:            strings.TrimRight(s.PublicURL, "/") + "/p/" + c.ID,
			ExpiresAt:      c.ExpiresAt,
			RemainingToday: c.Remaining,
		})
	})
}

// ViewHandler answers GET /p/{id}: it signs the preview's token and sends the
// renderer a form POST /render-api carrying it.
func (s *Service) ViewHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := s.Lookup(r.Context(), r.PathValue("id"))
		if !s.lookupOK(w, r, err) {
			return
		}
		tok, err := s.Sign(p)
		if err != nil {
			api.WriteError(w, http.StatusInternalServerError, api.ErrInternal, "could not sign the preview")
			return
		}
		form := url.Values{problemJWTField: {tok}}.Encode()
		req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "/render-api", strings.NewReader(form))
		if err != nil {
			api.WriteError(w, http.StatusInternalServerError, api.ErrInternal, "could not build the render request")
			return
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		s.Renderer.Forward(w, req)
	})
}

// Guard wraps the forwarded POST /render-api: the form's problemJWT must be one
// the gateway signed (400 absent, 403 otherwise) for a preview that exists
// (404) and is live (410), within 60 forwards a minute (429). Only then does
// next see the request, with its body intact.
func (s *Service) Guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := readBody(w, r)
		if !ok {
			return
		}
		probe := r.Clone(r.Context())
		probe.Body = io.NopCloser(bytes.NewReader(body))
		if err := probe.ParseMultipartForm(1 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			api.WriteError(w, http.StatusBadRequest, api.ErrBadRequest, "the form could not be read")
			return
		}
		tok := probe.PostForm.Get(problemJWTField)
		if tok == "" {
			api.WriteError(w, http.StatusBadRequest, api.ErrBadRequest, "the form has no problemJWT")
			return
		}
		claims, err := s.Verify(tok)
		if err != nil || claims.Preview == "" {
			api.WriteError(w, http.StatusForbidden, api.ErrForbidden, "the problemJWT is not one this gateway signed")
			return
		}
		if _, err := s.Lookup(r.Context(), claims.Preview); !s.lookupOK(w, r, err) {
			return
		}
		if allowed, wait := s.limiter.allow(claims.Preview, s.Now()); !allowed {
			w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
			api.WriteError(w, http.StatusTooManyRequests, api.ErrRateLimited,
				fmt.Sprintf("%d requests a minute per preview", RatePerMinute))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		next.ServeHTTP(w, r)
	})
}

// lookupOK writes the answer for a failed Lookup and reports whether the
// preview is live. A browser (Accept names text/html) gets a page for a missing
// or expired preview; every other caller gets the JSON error.
func (s *Service) lookupOK(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, ErrNotFound):
		if wantsHTML(r) {
			writePage(w, http.StatusNotFound, "No preview here",
				"The link may be mistyped, or the preview expired more than a day ago; preview the problem again from the pg-author plugin.")
			return false
		}
		api.WriteError(w, http.StatusNotFound, api.ErrNotFound, "no such preview")
	case errors.Is(err, ErrExpired):
		if wantsHTML(r) {
			writePage(w, http.StatusGone, "This preview has expired",
				"Previews last an hour; preview the problem again from the pg-author plugin, and the sign-in carries over.")
			return false
		}
		api.WriteError(w, http.StatusGone, api.ErrExpired, "this preview has expired")
	default:
		api.WriteError(w, http.StatusInternalServerError, api.ErrInternal, "could not read the preview")
	}
	return false
}

// readBody reads r's body up to MaxBody, answering 413 past it.
func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			api.WriteError(w, http.StatusRequestEntityTooLarge, api.ErrTooLarge, "the body is over 256 KiB")
		} else {
			api.WriteError(w, http.StatusBadRequest, api.ErrBadRequest, "the body could not be read")
		}
		return nil, false
	}
	return body, true
}
