package renderer

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestForwardKeepsPathAndQuery(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Method+" "+r.URL.RequestURI())
	}))
	defer stub.Close()
	c, _ := New(stub.URL, 2, time.Second)

	rec := httptest.NewRecorder()
	c.Forward(rec, httptest.NewRequest(http.MethodGet, "/pg_files/tmp/x.png?v=1", nil))
	if got := rec.Body.String(); got != "GET /pg_files/tmp/x.png?v=1" {
		t.Fatalf("forwarded as %q", got)
	}
}

func TestThirdRequestWaitsThenGets503(t *testing.T) {
	release := make(chan struct{})
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		io.WriteString(w, "done")
	}))
	defer stub.Close()
	c, _ := New(stub.URL, 2, 200*time.Millisecond)

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.Forward(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/render-api", nil))
		}()
	}
	time.Sleep(50 * time.Millisecond) // both holders are in flight

	start := time.Now()
	rec := httptest.NewRecorder()
	c.Forward(rec, httptest.NewRequest(http.MethodPost, "/render-api", nil))
	waited := time.Since(start)
	close(release)
	wg.Wait()

	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "5" {
		t.Fatalf("third request: %d Retry-After=%q, want 503 and 5", rec.Code, rec.Header().Get("Retry-After"))
	}
	if !strings.Contains(rec.Body.String(), `"busy"`) || waited < 200*time.Millisecond {
		t.Fatalf("third request: body %q after %v", rec.Body.String(), waited)
	}
}

func TestUnreachableRendererIs502(t *testing.T) {
	stub := httptest.NewServer(http.NotFoundHandler())
	url := stub.URL
	stub.Close()
	c, _ := New(url, 2, time.Second)
	rec := httptest.NewRecorder()
	c.Forward(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "renderer_unreachable") {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}
