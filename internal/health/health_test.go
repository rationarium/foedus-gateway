package health

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rationarium/foedus-gateway/internal/api"
	"github.com/rationarium/foedus-gateway/internal/renderer"
)

func TestHealthRepeatsRendererPG(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"status":"ok","sha":"1d766578","pg_describe":"PG-2.21-28-gb56a323d","pg_sha":"b56a323d8d6675bd73368e9114cea4c8e67091d0"}`)
	}))
	defer stub.Close()
	c, _ := renderer.New(stub.URL, 2, time.Second)

	rec := httptest.NewRecorder()
	Handler(c).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	var h api.HealthResponse
	json.Unmarshal(rec.Body.Bytes(), &h)
	if rec.Code != 200 || h.PGSha != "b56a323d8d6675bd73368e9114cea4c8e67091d0" || h.PGDescribe != "PG-2.21-28-gb56a323d" || h.Renderer.Sha != "1d766578" {
		t.Fatalf("got %d %+v", rec.Code, h)
	}
}

func TestHealthIs503WhenRendererIsDown(t *testing.T) {
	stub := httptest.NewServer(http.NotFoundHandler())
	url := stub.URL
	stub.Close()
	c, _ := renderer.New(url, 2, time.Second)

	rec := httptest.NewRecorder()
	Handler(c).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	var h api.HealthResponse
	json.Unmarshal(rec.Body.Bytes(), &h)
	if rec.Code != http.StatusServiceUnavailable || h.Renderer.Status != "unreachable" {
		t.Fatalf("got %d %+v", rec.Code, h)
	}
}
