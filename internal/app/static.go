package app

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/nrynss/keel/wire"
)

// webFS holds the Vite build embedded into the binary (T6.3). The
// committed placeholder index.html keeps `go build`/`go test` working
// in a clean checkout; the Docker build and the documented local
// build copy the real web/dist output over this directory first (see
// docs/operations.md). Built assets are git-ignored (internal/app/.gitignore).
//
//go:embed all:dist
var webFS embed.FS

// registerStatic serves the embedded reader UI as a catch-all.
// API routes registered on the same mux are more specific patterns
// (/works, /questions/, /healthz, /readyz) and always win over "/".
// The pattern carries no method (a methodful "GET /" conflicts with
// the methodless "/works/" subtree in ServeMux); the handler itself
// only answers GET and HEAD.
func registerStatic(mux *http.ServeMux) error {
	sub, err := fs.Sub(webFS, "dist")
	if err != nil {
		return err
	}
	mux.Handle("/", staticHandler(sub))
	return nil
}

// apiPrefixes are the first path segments owned by the JSON APIs
// registered on the same mux. Requests under them that reach this
// handler matched no API route (e.g. GET /healthz/): they get the
// JSON 404, never the SPA shell.
var apiPrefixes = map[string]bool{
	"works": true, "questions": true, "healthz": true,
	"readyz": true, "jobs": true, "atlas": true,
}

// staticHandler serves a file from dist when one exists, falls back
// to index.html for extensionless SPA navigations, and 404s missing
// file-like paths instead of masking them with the app shell.
func staticHandler(fsys fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if first, _, _ := strings.Cut(name, "/"); apiPrefixes[first] {
			_ = wire.WriteError(w, http.StatusNotFound, "not_found", "Not found", nil)
			return
		}
		if name == "" || name == "." {
			name = "index.html"
		}
		if info, err := fs.Stat(fsys, name); err == nil && !info.IsDir() {
			content, err := fs.ReadFile(fsys, name)
			if err != nil {
				serveIndex(w, r, fsys)
				return
			}
			if strings.HasPrefix(name, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			http.ServeContent(w, r, path.Base(name), info.ModTime(), bytes.NewReader(content))
			return
		}
		if path.Ext(name) != "" {
			http.NotFound(w, r)
			return
		}
		serveIndex(w, r, fsys)
	})
}

func serveIndex(w http.ResponseWriter, r *http.Request, fsys fs.FS) {
	content, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(content))
}
