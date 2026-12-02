// Package api holds the JSON bodies the gateway sends and receives.
package api

import (
	"encoding/json"
	"net/http"
	"time"
)

// Error codes carried in ErrorResponse.Error.
const (
	ErrUnauthenticated     = "unauthenticated"
	ErrBlocked             = "blocked"
	ErrQuotaExhausted      = "quota_exhausted"
	ErrNotFound            = "not_found"
	ErrExpired             = "expired"
	ErrTooLarge            = "too_large"
	ErrBusy                = "busy"
	ErrRendererUnreachable = "renderer_unreachable"
	ErrBadRequest          = "bad_request"
	ErrForbidden           = "forbidden"
	ErrRateLimited         = "rate_limited"
	ErrInternal            = "internal"
)

// ErrorResponse is the body of every error.
type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

// RendererHealth is what the gateway reports about the renderer behind it.
type RendererHealth struct {
	Status     string `json:"status"`
	Sha        string `json:"sha"`
	PGDescribe string `json:"pg_describe"`
	PGSha      string `json:"pg_sha"`
}

// HealthResponse is GET /health. PGDescribe and PGSha repeat the renderer's, at
// the top level where the pg-author plugin reads them.
type HealthResponse struct {
	Status     string         `json:"status"`
	Renderer   RendererHealth `json:"renderer"`
	PGDescribe string         `json:"pg_describe"`
	PGSha      string         `json:"pg_sha"`
}

// PreviewRequest is the body of POST /api/previews.
type PreviewRequest struct {
	Source string `json:"source"`
	Seed   *int   `json:"seed,omitempty"`
}

// PreviewResponse answers POST /api/previews.
type PreviewResponse struct {
	URL            string    `json:"url"`
	ExpiresAt      time.Time `json:"expires_at"`
	RemainingToday int       `json:"remaining_today"`
}

// DeviceStartResponse answers POST /auth/device.
type DeviceStartResponse struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
}

// DeviceTokenRequest is the body of POST /auth/device/token.
type DeviceTokenRequest struct {
	DeviceCode string `json:"device_code"`
}

// DeviceTokenResponse answers POST /auth/device/token once GitHub has
// authorized the device.
type DeviceTokenResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	Login     string    `json:"login"`
}

// WriteJSON writes v as JSON with the given status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteError writes an ErrorResponse.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	WriteJSON(w, status, ErrorResponse{Error: code, Message: message})
}
