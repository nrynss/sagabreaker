// Package httpapi serves local reader operations. Ingestion and navigation
// depend only on the library and never start a provider or analysis job.
package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nrynss/keel/id"
	"github.com/nrynss/keel/stream"
	"github.com/nrynss/keel/wire"
	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/store"
)

const (
	MaxTextBytes = 5 << 20
	ownerCookie  = "saga_reader"
)

var (
	tooLarge    = errors.New("request too large")
	unsupported = errors.New("unsupported format")
	invalid     = errors.New("invalid request")
)

type api struct {
	db     *store.Store
	reader *reader.Reader
	eraser *reader.Eraser
}

// Register builds the works-only HTTP surface and returns its
// handler. It now returns an error (and no handler) when the eraser
// cannot be wired or a persisted incomplete erasure cannot be
// resumed at startup: a half-wired surface must never serve DELETE
// traffic whose invalidation would run on the wrong Cache instance
// or whose resume error was silently dropped (the earlier
// best-effort form). Mount the returned handler wherever the works
// routes belong; patterns are absolute paths.
func Register(db *store.Store) (http.Handler, error) {
	rd := reader.New(db)
	eraser, err := buildEraser(db, rd)
	if err != nil {
		return nil, err
	}
	a := &api{db: db, reader: rd, eraser: eraser}
	return a.handler(nil, nil, nil, nil, nil, nil), nil
}

// buildEraser wires a standalone eraser for the works-only surface:
// its own cache and job runner (no stage coordinator exists on this
// surface, so no in-flight makers share the cache instance -- the
// one-instance invalidation guarantee is scoped to makers this
// process actually runs) plus the startup resume of persisted
// incomplete erasures, whose error is propagated to the caller.
func buildEraser(db *store.Store, rd *reader.Reader) (*reader.Eraser, error) {
	cache, err := analysis.OpenCache(context.Background(), db)
	if err != nil {
		return nil, err
	}
	runner, keelEraser, err := reader.OpenEraseRunner(context.Background(), db, stream.New(stream.Config{}), 4, cache)
	if err != nil {
		return nil, err
	}
	e := reader.NewEraser(reader.EraseConfig{Store: db, Reader: rd, Cache: cache, Runner: runner, Keel: keelEraser})
	if err := e.ResumeIncomplete(context.Background()); err != nil {
		return nil, err
	}
	return e, nil
}

func (a *api) register(mux *http.ServeMux, questions *QuestionAPI, create http.Handler, atlasAPI *AtlasAPI, atlasCreate http.Handler, recapAPI *RecapAPI, recapCreate http.Handler) {
	handler := a.handler(questions, create, atlasAPI, atlasCreate, recapAPI, recapCreate)
	mux.Handle("/works", handler)
	mux.Handle("/works/", handler)
	if questions != nil {
		mux.Handle("/questions/", handler)
		// Exact pattern alongside the subtree: without it the mux
		// 307-redirects GET /questions to /questions/. The exact
		// pattern wins and the inner mux answers its JSON 404
		// catch-all for "/questions".
		mux.Handle("/questions", handler)
	}
}

// handler builds the shared inner mux (works, questions, atlas and
// recap routes behind cross-origin and query hygiene guards) without
// mounting it, so Register can return it directly.
func (a *api) handler(questions *QuestionAPI, create http.Handler, atlasAPI *AtlasAPI, atlasCreate http.Handler, recapAPI *RecapAPI, recapCreate http.Handler) http.Handler {
	routes := http.NewServeMux()
	routes.HandleFunc("POST /works", a.create)
	routes.HandleFunc("POST /works/{work}/open", a.open)
	routes.HandleFunc("DELETE /works/{work}", a.deleteWork)
	const session = "/works/{work}/sessions/{session}"
	routes.HandleFunc("POST "+session+"/limit", a.limit)
	routes.HandleFunc("GET "+session+"/source", a.source)
	routes.HandleFunc("POST "+session+"/find", a.find)
	if questions != nil {
		routes.Handle("POST /works/{work}/questions", create)
		routes.HandleFunc("GET /questions/{id}", questions.snapshot)
		routes.HandleFunc("GET /questions/{id}/events", questions.events)
		routes.HandleFunc("POST /questions/{id}/stop", questions.stop)
		routes.HandleFunc("/questions", func(w http.ResponseWriter, r *http.Request) { fail(w, store.ErrNotFound) })
		routes.HandleFunc("/questions/", func(w http.ResponseWriter, r *http.Request) { fail(w, store.ErrNotFound) })
	}
	if atlasAPI != nil {
		atlasAPI.registerRoutes(routes, atlasCreate)
	}
	if recapAPI != nil {
		recapAPI.registerRoutes(routes, recapCreate)
	}
	// Unmatched /works paths (including GET /works/{missing}) answer
	// the shared JSON 404, never a plain-text mux 404 or the SPA
	// shell. The methodless patterns are supertypes of the specific
	// methodful routes above, which always win.
	notFound := func(w http.ResponseWriter, r *http.Request) { fail(w, store.ErrNotFound) }
	routes.HandleFunc("/works", notFound)
	routes.HandleFunc("/works/", notFound)
	handler := http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			fail(w, invalid)
			return
		}
		for _, values := range query {
			if len(values) != 1 {
				fail(w, invalid)
				return
			}
		}
		routes.ServeHTTP(w, r)
	}))
	return handler
}

func fail(w http.ResponseWriter, err error) {
	var limit *http.MaxBytesError
	switch {
	case errors.Is(err, tooLarge), errors.As(err, &limit):
		_ = wire.WriteError(w, 413, "too_large", "Request too large. Books are limited to 5 MiB.", nil)
	case errors.Is(err, unsupported):
		_ = wire.WriteError(w, 415, "unsupported", "Use a UTF-8 plain text file (.txt).", nil)
	case errors.Is(err, store.ErrNotFound):
		_ = wire.WriteError(w, 404, "not_found", "Book or session unavailable.", nil)
	case errors.Is(err, store.ErrStaleScope):
		_ = wire.WriteError(w, 409, "stale_scope", "The reading limit changed. Reopen the book.", nil)
	case errors.Is(err, ingest.ErrRange):
		_ = wire.WriteError(w, 416, "invalid_range", "Choose a passage within the visible chapter.", nil)
	case errors.Is(err, ingest.ErrUTF8), errors.Is(err, ingest.ErrEmpty), errors.Is(err, ingest.ErrMarkers):
		_ = wire.WriteError(w, 400, "invalid_text", err.Error(), nil)
	case errors.Is(err, invalid), errors.Is(err, store.ErrInvalid):
		_ = wire.WriteError(w, 400, "invalid", "Check the request and chapter limit. Use a numbered chapter or the whole work.", nil)
	default:
		_ = wire.WriteError(w, 500, "storage", "The library could not complete this request.", nil)
	}
}

func respond(w http.ResponseWriter, status int, data any) error {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(data)
}

// The random bearer stays in an HttpOnly cookie. The database stores only a
// one-way digest. Never take an owner ID from a request parameter.
func owner(w http.ResponseWriter, r *http.Request) (string, error) {
	c, err := r.Cookie(ownerCookie)
	if err != nil || !id.Valid(c.Value) {
		token, err := id.New()
		if err != nil {
			return "", err
		}
		c = &http.Cookie{Name: ownerCookie, Value: token, HttpOnly: true, SameSite: http.SameSiteStrictMode,
			Path: "/", Secure: r.TLS != nil, MaxAge: 365 * 24 * 60 * 60}
		http.SetCookie(w, c)
	}
	return fmt.Sprintf("reader-%x", sha256.Sum256([]byte(c.Value))), nil
}

func readBody(w http.ResponseWriter, r *http.Request, max int64) ([]byte, error) {
	if r.ContentLength > max {
		return nil, tooLarge
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, max))
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			return nil, tooLarge
		}
		return nil, invalid
	}
	return raw, nil
}

func decode(data []byte, dest any) error {
	if !utf8.Valid(data) {
		return ingest.ErrUTF8
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(dest) != nil || d.Decode(new(any)) != io.EOF {
		return invalid
	}
	return nil
}

func input(w http.ResponseWriter, r *http.Request) (string, []byte, error) {
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || r.Header.Get("Content-Encoding") != "" || !validCharset(params) {
		return "", nil, unsupported
	}
	raw, err := readBody(w, r, MaxTextBytes+64*1024)
	if err != nil {
		return "", nil, err
	}
	title := "Untitled"
	var text []byte
	switch kind {
	case "application/json":
		var paste struct{ Title, Text string }
		if err := decode(raw, &paste); err != nil {
			return "", nil, err
		}
		if strings.TrimSpace(paste.Title) != "" {
			title = strings.TrimSpace(paste.Title)
		}
		text = []byte(paste.Text)
	case "text/plain":
		text = raw
	case "multipart/form-data":
		r.Body = io.NopCloser(bytes.NewReader(raw))
		parts, err := r.MultipartReader()
		if err != nil {
			return "", nil, invalid
		}
		file, err := parts.NextRawPart()
		if err != nil || file.FormName() != "file" {
			return "", nil, invalid
		}
		name := file.FileName()
		typ, opts, err := mime.ParseMediaType(file.Header.Get("Content-Type"))
		if err != nil || !validCharset(opts) || (typ != "text/plain" && typ != "application/octet-stream") ||
			!strings.EqualFold(filepath.Ext(name), ".txt") || file.Header.Get("Content-Transfer-Encoding") != "" {
			return "", nil, unsupported
		}
		title = strings.TrimSuffix(name, filepath.Ext(name))
		text, err = io.ReadAll(file)
		if err != nil {
			return "", nil, invalid
		}
		if _, err = parts.NextRawPart(); err != io.EOF {
			return "", nil, invalid
		}
	default:
		return "", nil, unsupported
	}
	if len(text) > MaxTextBytes {
		return "", nil, tooLarge
	}
	if len(title) > 512 || !utf8.ValidString(title) || strings.ContainsAny(title, "\r\n\x00") {
		return "", nil, invalid
	}
	if bytes.IndexByte(text, 0) >= 0 || bytes.HasPrefix(text, []byte("%PDF-")) || bytes.HasPrefix(text, []byte("PK\x03\x04")) {
		return "", nil, unsupported
	}
	return title, text, nil
}

func validCharset(params map[string]string) bool {
	return params["charset"] == "" || strings.EqualFold(params["charset"], "utf-8")
}

func requestedLimit(r *http.Request) (int, error) {
	if !r.URL.Query().Has("through") {
		return 0, nil
	}
	n, err := strconv.Atoi(r.URL.Query().Get("through"))
	if err != nil || n < 0 {
		return 0, invalid
	}
	return n, nil
}

func (a *api) create(w http.ResponseWriter, r *http.Request) {
	title, raw, err := input(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	d, err := ingest.Parse(raw)
	if err != nil {
		fail(w, err)
		return
	}
	through, err := requestedLimit(r)
	if err != nil || through > len(d.Chapters) || (through > 0 && d.Chapters[through-1].Uncertain) {
		fail(w, invalid)
		return
	}
	who, err := owner(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	writing := false
	err = a.db.ImportWork(r.Context(), who, title, raw, func(work store.Work) error {
		if _, err := a.db.IndexWork(r.Context(), who, work.ID); err != nil {
			return err
		}
		out, err := a.newSession(r, who, work, through)
		if err != nil {
			return err
		}
		writing = true
		if err := respond(w, http.StatusCreated, out); err != nil {
			return err
		}
		return r.Context().Err()
	})
	if err != nil && !writing {
		fail(w, err)
	}
}

func (a *api) open(w http.ResponseWriter, r *http.Request) {
	through, err := requestedLimit(r)
	if err != nil {
		fail(w, err)
		return
	}
	who, err := owner(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	work, err := a.db.Work(r.Context(), who, r.PathValue("work"))
	if err != nil {
		fail(w, err)
		return
	}
	chapters, err := a.db.Chapters(r.Context(), who, work.ID)
	if err != nil {
		fail(w, err)
		return
	}
	if through > len(chapters) || (through > 0 && chapters[through-1].Uncertain) {
		fail(w, invalid)
		return
	}
	out, err := a.newSession(r, who, work, through)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, out)
}

// deleteWork erases the caller's footprint on one work (T6.1): a
// private book whole, or only the caller's own analyses, sessions and
// caller-scoped cache keys on a public edition (see reader.Eraser).
// The owner comes only from the saga_reader cookie, exactly like
// every other route; a foreign or missing book is the shared 404.
// Erasure is synchronous and resumable: a failure leaves access
// revoked and the operation persisted for the next attempt, so a
// retried DELETE continues where the last one stopped, and a DELETE
// of an already-erased book answers 204 again.
func (a *api) deleteWork(w http.ResponseWriter, r *http.Request) {
	if a.eraser == nil {
		_ = wire.WriteError(w, 503, "disabled", "Book deletion is unavailable.", nil)
		return
	}
	who, err := owner(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := a.eraser.Erase(r.Context(), who, r.PathValue("work")); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) newSession(r *http.Request, who string, work store.Work, through int) (index, error) {
	session, err := a.db.CreateSession(r.Context(), who, work.ID)
	if err != nil {
		return index{}, err
	}
	revision := int64(1)
	if through != 0 {
		next, err := a.reader.SetLimit(r.Context(), who, session, 1, through)
		if err != nil {
			return index{}, err
		}
		revision = next.Revision
	}
	return a.index(r, who, work, session, revision)
}
