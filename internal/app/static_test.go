package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The embedded UI is a catch-all: it must never shadow the API or
// health routes, and missing asset files must 404 rather than being
// masked by the SPA fallback. In a clean checkout dist/ holds only
// the placeholder index.html; after a web build it holds the real
// Vite output (see docs/operations.md). Both satisfy this contract.
func TestStaticServing(t *testing.T) {
	none := func(string) string { return "" }
	s, err := LoadSettings(none)
	if err != nil {
		t.Fatal(err)
	}
	s.DataDir = t.TempDir()
	svc, err := New(s)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		svc.server.Handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}

	// App shell at the root.
	if w := get("/"); w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("GET / = %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	// SPA fallback for extensionless navigations.
	if w := get("/some/deep/route"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<title>") {
		t.Fatalf("GET /some/deep/route = %d", w.Code)
	}
	// The architecture page is one of them: opened directly by its
	// address, it must get the shell rather than a 404.
	if w := get("/architecture"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<title>") {
		t.Fatalf("GET /architecture = %d", w.Code)
	}
	if w := get("/future"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<title>") {
		t.Fatalf("GET /future = %d", w.Code)
	}
	if w := get("/savant"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<title>") {
		t.Fatalf("GET /savant = %d", w.Code)
	}
	// Missing file-like paths 404.
	if w := get("/assets/does-not-exist.js"); w.Code != http.StatusNotFound {
		t.Fatalf("GET missing asset = %d, want 404", w.Code)
	}
	// Health routes win over the catch-all.
	for _, p := range []string{"/healthz", "/readyz"} {
		if w := get(p); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"ok"`) {
			t.Fatalf("GET %s = %d %s", p, w.Code, w.Body.String())
		}
	}
	// The works API route wins over the catch-all (no cookie/book:
	// either the API's own response or its 404, never the app shell).
	if w := get("/works"); strings.Contains(w.Body.String(), "<title>") {
		t.Fatalf("GET /works was answered by the static handler: %d", w.Code)
	}
	// Only GET is served statically; POSTs fall through to the API
	// mux (here: no matching POST route, so not the app shell).
	w := httptest.NewRecorder()
	svc.server.Handler.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader("")))
	if w.Code == http.StatusOK && strings.Contains(w.Body.String(), "<title>") {
		t.Fatal("POST / was answered by the static handler")
	}
}

// Unmatched API paths must never fall back to the SPA shell:
// /works/{missing} answers the works API's JSON 404, and
// near-miss health/API paths (/healthz/, /jobs/…) that reach the
// static catch-all answer the same JSON 404 from the guard.
func TestAPIPathsNeverFallBackToShell(t *testing.T) {
	none := func(string) string { return "" }
	s, err := LoadSettings(none)
	if err != nil {
		t.Fatal(err)
	}
	s.DataDir = t.TempDir()
	svc, err := New(s)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	for _, p := range []string{"/works", "/works/no-such-work", "/works/nope/sessions/x/atlas", "/healthz/", "/readyz/", "/jobs/123", "/atlas", "/questions", "/questions/"} {
		w := httptest.NewRecorder()
		svc.server.Handler.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		body := w.Body.String()
		if loc := w.Header().Get("Location"); loc != "" {
			t.Fatalf("GET %s redirected to %q, want direct JSON 404", p, loc)
		}
		if w.Code != http.StatusNotFound || strings.Contains(body, "<title>") {
			t.Fatalf("GET %s = %d (shell=%v), want JSON 404", p, w.Code, strings.Contains(body, "<title>"))
		}
		if !strings.Contains(body, `"code":"not_found"`) {
			t.Fatalf("GET %s body = %s, want JSON not_found", p, body)
		}
		if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Fatalf("GET %s content-type = %q, want JSON", p, ct)
		}
	}
	// Real question routes are unaffected by the exact pattern:
	// an unknown id reaches the snapshot handler (JSON 404), no
	// redirect to the subtree.
	w := httptest.NewRecorder()
	svc.server.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/questions/no-such-question", nil))
	if w.Code != http.StatusNotFound || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), `"code":"not_found"`) {
		t.Fatalf("GET /questions/{id} = %d loc=%q body=%s, want direct JSON 404", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	// Real SPA navigations still get the shell.
	w = httptest.NewRecorder()
	svc.server.Handler.ServeHTTP(w, httptest.NewRequest("GET", "/reader", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<title>") {
		t.Fatalf("GET /reader = %d, want app shell", w.Code)
	}
}
