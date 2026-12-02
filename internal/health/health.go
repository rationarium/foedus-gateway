// Package health answers GET /health: the gateway's status and the renderer's.
package health

import (
	"context"
	"net/http"
	"time"

	"github.com/rationarium/foedus-gateway/internal/api"
)

// RendererHealth reads the renderer's health.
type RendererHealth interface {
	Health(ctx context.Context) (api.RendererHealth, error)
}

// Handler answers GET /health: 200 when the renderer answers, 503 otherwise.
func Handler(r RendererHealth) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ctx, cancel := context.WithTimeout(req.Context(), 5*time.Second)
		defer cancel()
		rh, err := r.Health(ctx)
		resp := api.HealthResponse{Status: "ok", Renderer: rh, PGDescribe: rh.PGDescribe, PGSha: rh.PGSha}
		status := http.StatusOK
		if err != nil {
			resp.Status = "degraded"
			resp.Renderer.Status = "unreachable"
			status = http.StatusServiceUnavailable
		}
		api.WriteJSON(w, status, resp)
	})
}
