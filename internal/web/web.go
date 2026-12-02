// Package web is the gateway's route table, landing page and access log.
package web

import (
	"html/template"
	"net/http"
	"strings"

	"github.com/rationarium/foedus-gateway/internal/account"
	"github.com/rationarium/foedus-gateway/internal/api"
	"github.com/rationarium/foedus-gateway/internal/health"
	"github.com/rationarium/foedus-gateway/internal/preview"
)

// PrivacyURL is the privacy statement the landing page links.
const PrivacyURL = "https://rationarium.org/policies/privacy-policy#foedus-public-renderer"

// Renderer is the renderer behind the gateway.
type Renderer interface {
	preview.Forwarder
	health.RendererHealth
}

// Deps is what the route table needs.
type Deps struct {
	Preview  *preview.Service
	Renderer Renderer
}

// Register adds the gateway's routes to mux. Of the renderer's routes only
// POST /render-api (through the preview guard) and GETs are forwarded; every
// other method and path is 403.
func Register(mux *http.ServeMux, d Deps) {
	forward := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del("Cookie")
		r.Header.Del("Authorization")
		d.Renderer.Forward(w, r)
	})

	mux.Handle("GET /{$}", http.HandlerFunc(landing))
	mux.Handle("GET /health", health.Handler(d.Renderer))
	mux.Handle("POST /api/previews", account.Require(d.Preview.CreateHandler()))
	mux.Handle("GET /p/{id}", d.Preview.ViewHandler())
	mux.Handle("POST /render-api", d.Preview.Guard(forward))
	mux.Handle("GET /", forwardGets(forward))
	mux.Handle("/", http.HandlerFunc(refuse))
}

// gatewayPrefixes are the paths the gateway owns; a GET under one that no
// route took is not the renderer's.
var gatewayPrefixes = []string{"/api/", "/auth/", "/p/"}

// refusedPaths are renderer routes no caller may reach, whatever the method.
var refusedPaths = []string{"/render-ptx", "/die", "/timeout"}

func forwardGets(forward http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			refuse(w, r)
			return
		}
		p := r.URL.Path
		for _, g := range gatewayPrefixes {
			if strings.HasPrefix(p, g) {
				api.WriteError(w, http.StatusNotFound, api.ErrNotFound, "no such page")
				return
			}
		}
		for _, x := range refusedPaths {
			if p == x || strings.HasPrefix(p, x+"/") {
				refuse(w, r)
				return
			}
		}
		forward.ServeHTTP(w, r)
	})
}

func refuse(w http.ResponseWriter, r *http.Request) {
	api.WriteError(w, http.StatusForbidden, api.ErrForbidden, "this route is not served here")
}

var landingTmpl = template.Must(template.New("landing").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Foedus public renderer</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:40rem;margin:3rem auto;padding:0 1rem}</style>
</head>
<body>
<h1>Foedus public renderer</h1>
<p>A WeBWorK problem renderer for authors. Sign in with GitHub, preview a problem from the pg-author plugin or the API, and open it for an hour. Each account may make 10 previews a day (UTC).</p>
{{if .Login}}
<p>Signed in as {{.Login}}.</p>
<form method="post" action="/auth/logout"><button type="submit">Sign out</button></form>
{{else}}
<p><a href="/auth/login">Sign in with GitHub</a></p>
{{end}}
<p><a href="{{.Privacy}}">Privacy statement</a></p>
</body>
</html>
`))

func landing(w http.ResponseWriter, r *http.Request) {
	data := struct {
		Login   string
		Privacy string
	}{Privacy: PrivacyURL}
	if u, ok := account.UserFromContext(r.Context()); ok {
		data.Login = u.Login
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_ = landingTmpl.Execute(w, data)
}
