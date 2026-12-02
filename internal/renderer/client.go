// Package renderer forwards requests to the renderer behind the gateway and
// limits how many are in flight.
package renderer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"github.com/rationarium/foedus-gateway/internal/api"
)

// Client forwards to one renderer. The renderer forks a PG process per request
// and limits nothing itself, so Client holds at most MaxInFlight requests open
// and makes the rest wait up to Wait.
type Client struct {
	base  *url.URL
	slots chan struct{}
	wait  time.Duration
	proxy *httputil.ReverseProxy
	http  *http.Client
}

// Defaults for New.
const (
	DefaultMaxInFlight = 2
	DefaultWait        = 10 * time.Second
	RetryAfterSeconds  = 5
)

// New returns a Client for the renderer at base.
func New(base string, maxInFlight int, wait time.Duration) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	c := &Client{
		base:  u,
		slots: make(chan struct{}, maxInFlight),
		wait:  wait,
		http:  &http.Client{Timeout: 30 * time.Second},
	}
	c.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(u)
			pr.Out.Host = u.Host
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			api.WriteError(w, http.StatusBadGateway, api.ErrRendererUnreachable, "the renderer did not answer")
		},
	}
	return c, nil
}

// errBusy is returned by acquire when no slot frees within the wait.
var errBusy = errors.New("renderer busy")

func (c *Client) acquire(ctx context.Context) error {
	t := time.NewTimer(c.wait)
	defer t.Stop()
	select {
	case c.slots <- struct{}{}:
		return nil
	case <-t.C:
		return errBusy
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) release() { <-c.slots }

// Forward sends r to the renderer, path and query unchanged, and streams the
// answer back: 503 with Retry-After when no slot frees in time, 502 when the
// renderer does not answer.
func (c *Client) Forward(w http.ResponseWriter, r *http.Request) {
	if err := c.acquire(r.Context()); err != nil {
		w.Header().Set("Retry-After", fmt.Sprint(RetryAfterSeconds))
		api.WriteError(w, http.StatusServiceUnavailable, api.ErrBusy, "the renderer is busy; try again shortly")
		return
	}
	defer c.release()
	c.proxy.ServeHTTP(w, r)
}

// Health reads the renderer's /health.
func (c *Client) Health(ctx context.Context) (api.RendererHealth, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base.JoinPath("/health").String(), nil)
	if err != nil {
		return api.RendererHealth{}, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return api.RendererHealth{Status: "unreachable"}, err
	}
	defer resp.Body.Close()
	var h struct {
		Status     string `json:"status"`
		Sha        string `json:"sha"`
		PGDescribe string `json:"pg_describe"`
		PGSha      string `json:"pg_sha"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil || resp.StatusCode != http.StatusOK {
		return api.RendererHealth{Status: "unreachable"}, fmt.Errorf("renderer /health: status %d: %v", resp.StatusCode, err)
	}
	return api.RendererHealth{Status: h.Status, Sha: h.Sha, PGDescribe: h.PGDescribe, PGSha: h.PGSha}, nil
}
