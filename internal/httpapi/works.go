// Package httpapi serves local reader operations. Ingestion and navigation
// depend only on the library and never start a provider or analysis job.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nrynss/keel/stream"
	"github.com/nrynss/keel/wire"
	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/ingest/epub"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

const (
	MaxTextBytes = 50 << 20
	// smallUploadBytes is the size up to which uploads are not counted.
	smallUploadBytes  = 5 << 20
	largeUploadTime   = 10 * time.Minute
	ownerCookie       = "__Host-saga_reader"
	legacyOwnerCookie = "saga_reader"
)

var (
	tooLarge    = errors.New("request too large")
	unsupported = errors.New("unsupported format")
	invalid     = errors.New("invalid request")
	busy        = errors.New("too many large uploads")

	// largeUploads limits how many large books are received at once, and
	// largeImport lets one at a time be unpacked, stored and indexed, which
	// takes several times its size in memory.
	largeUploads = make(chan struct{}, 3)
	largeImport  = make(chan struct{}, 1)
)

type api struct {
	db     *store.Store
	reader *reader.Reader
	eraser *reader.Eraser
	auth   *AuthService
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
	auth, err := NewAuthService(db, nil)
	if err != nil {
		return nil, err
	}
	a := &api{db: db, reader: rd, eraser: eraser, auth: auth}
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
	mux.Handle("/auth", handler)
	mux.Handle("/auth/", handler)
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
	routes.HandleFunc("GET /works/public", a.listPublic)
	routes.HandleFunc("POST /works", a.create)
	routes.HandleFunc("POST /works/{work}/publish", a.publish)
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
	// Email sign-in (T9.1): mounted on the same inner mux, so the
	// cross-origin protection above covers the POSTs. A nil auth
	// (an api literal built without one) serves disabled-email
	// responses rather than panicking.
	auth := a.auth
	if auth == nil {
		auth, _ = NewAuthService(a.db, nil)
		a.auth = auth
	}
	routes.HandleFunc("POST /auth/email/start", auth.start)
	routes.HandleFunc("POST /auth/email/verify", auth.verify)
	routes.HandleFunc("POST /auth/logout", auth.logout)
	routes.HandleFunc("GET /auth/session", auth.session)
	// Unmatched /works paths (including GET /works/{missing}) answer
	// the shared JSON 404, never a plain-text mux 404 or the SPA
	// shell. The methodless patterns are supertypes of the specific
	// methodful routes above, which always win.
	notFound := func(w http.ResponseWriter, r *http.Request) { fail(w, store.ErrNotFound) }
	routes.HandleFunc("/works", notFound)
	routes.HandleFunc("/works/", notFound)
	routes.HandleFunc("/auth", notFound)
	routes.HandleFunc("/auth/", notFound)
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
	case errors.Is(err, tooLarge), errors.As(err, &limit), errors.Is(err, epub.ErrTooLarge):
		_ = wire.WriteError(w, 413, "too_large", "Request too large. Books are limited to 50 MB.", nil)
	case errors.Is(err, busy):
		w.Header().Set("Retry-After", "60")
		_ = wire.WriteError(w, 503, "busy", "Other large books are being uploaded. Try again in a minute.", nil)
	case errors.Is(err, unsupported), errors.Is(err, epub.ErrNotEPUB),
		errors.Is(err, epub.ErrExternal), errors.Is(err, epub.ErrProtected), errors.Is(err, epub.ErrUnsupported):
		_ = wire.WriteError(w, 415, "unsupported", "Use a UTF-8 plain text (.txt) or EPUB file.", nil)
	case errors.Is(err, epub.ErrMalformed):
		_ = wire.WriteError(w, 400, "invalid_epub", "The EPUB file is malformed.", nil)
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

// owner resolves the caller's identity: a valid account session
// (__Host-saga_account, legacy saga_account as fallback) wins;
// otherwise the anonymous __Host-saga_reader bearer,
// whose cookie is minted here when absent — the database stores only
// a one-way digest of it. Never take an owner ID from a request
// parameter. See accountOwner in auth.go.
func owner(auth *AuthService, w http.ResponseWriter, r *http.Request) (string, error) {
	return accountOwner(auth, w, r)
}

func readBody(w http.ResponseWriter, r *http.Request, max int64) ([]byte, error) {
	if r.ContentLength > max {
		return nil, tooLarge
	}
	body := http.MaxBytesReader(w, r.Body, max)
	var raw []byte
	var err error
	if r.ContentLength > 0 {
		// The size is known and within max, so the buffer need not grow.
		raw = make([]byte, r.ContentLength)
		_, err = io.ReadFull(body, raw)
	} else {
		raw, err = io.ReadAll(body)
	}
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

// imported is one validated upload. stored is the original kept in
// private storage (EPUB archives stay archives); doc is preset only
// for EPUB, whose document indexes extracted text rather than the
// stored bytes, and nil for plain text (parsed by the caller).
type imported struct {
	title  string
	stored []byte
	doc    *ingest.Document
}

func parseEPUB(raw []byte) (*ingest.Document, string, error) {
	res, err := epub.Parse(raw)
	if err != nil {
		return nil, "", err
	}
	return res.Document, res.Metadata.Title, nil
}

func uploadBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || r.Header.Get("Content-Encoding") != "" || !validCharset(params) {
		return nil, unsupported
	}
	return readBody(w, r, MaxTextBytes+64*1024)
}

func input(r *http.Request, raw []byte) (imported, error) {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return imported{}, unsupported
	}
	out := imported{title: "Untitled"}
	switch kind {
	case "application/json":
		var paste struct{ Title, Text string }
		if err := decode(raw, &paste); err != nil {
			return imported{}, err
		}
		if strings.TrimSpace(paste.Title) != "" {
			out.title = strings.TrimSpace(paste.Title)
		}
		out.stored = []byte(paste.Text)
	case "text/plain":
		out.stored = raw
	case "application/epub+zip":
		doc, title, err := parseEPUB(raw)
		if err != nil {
			return imported{}, err
		}
		out.doc = doc
		out.stored = raw
		if title != "" {
			out.title = title
		}
	case "multipart/form-data":
		r.Body = io.NopCloser(bytes.NewReader(raw))
		parts, err := r.MultipartReader()
		if err != nil {
			return imported{}, invalid
		}
		file, err := parts.NextRawPart()
		if err != nil || file.FormName() != "file" {
			return imported{}, invalid
		}
		name := file.FileName()
		typ, opts, terr := mime.ParseMediaType(file.Header.Get("Content-Type"))
		ext := filepath.Ext(name)
		isText := terr == nil && strings.EqualFold(ext, ".txt") && (typ == "text/plain" || typ == "application/octet-stream")
		isEPUB := terr == nil && strings.EqualFold(ext, ".epub") && (typ == "application/epub+zip" || typ == "application/octet-stream")
		if terr != nil || !validCharset(opts) || (!isText && !isEPUB) || file.Header.Get("Content-Transfer-Encoding") != "" {
			return imported{}, unsupported
		}
		var held bytes.Buffer
		held.Grow(len(raw) + bytes.MinRead) // The file is never larger than its body.
		if _, err := held.ReadFrom(file); err != nil {
			return imported{}, invalid
		}
		data := held.Bytes()
		if _, err = parts.NextRawPart(); err != io.EOF {
			return imported{}, invalid
		}
		out.title = strings.TrimSuffix(name, ext)
		if isEPUB {
			doc, title, err := parseEPUB(data)
			if err != nil {
				return imported{}, err
			}
			out.doc = doc
			out.stored = data
			if title != "" {
				out.title = title
			}
		} else {
			out.stored = data
		}
	default:
		return imported{}, unsupported
	}
	if out.doc == nil {
		if len(out.stored) > MaxTextBytes {
			return imported{}, tooLarge
		}
		if bytes.IndexByte(out.stored, 0) >= 0 || bytes.HasPrefix(out.stored, []byte("%PDF-")) || bytes.HasPrefix(out.stored, []byte("PK\x03\x04")) {
			return imported{}, unsupported
		}
	}
	if utf8.RuneCountInString(out.title) > 512 || !utf8.ValidString(out.title) || strings.ContainsAny(out.title, "\r\n\x00") {
		return imported{}, invalid
	}
	return out, nil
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

// publicWork is one public-library shelf row (T9.3).
type publicWork struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	SizeBytes    int    `json:"size_bytes"`
	ChapterCount int    `json:"chapter_count"`
	// MeasuredTokens is Savant's own count, when the edition has one.
	MeasuredTokens int `json:"measured_tokens,omitempty"`
}

// listPublic serves the landing library shelf: every live public
// edition (id/title/size/chapter count), title-ordered. It is a
// catalogue read — no owner cookie is minted or required, and no
// private work, owner, hash or blob data is exposed.
func (a *api) listPublic(w http.ResponseWriter, r *http.Request) {
	works, err := a.db.ListPublicWorks(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	out := make([]publicWork, 0, len(works))
	for _, work := range works {
		tokens, _ := savant.MeasuredTokens(work.EditionHash)
		out = append(out, publicWork{MeasuredTokens: tokens, ID: work.ID, Title: work.Title, SizeBytes: work.SizeBytes, ChapterCount: work.ChapterCount})
	}
	respond(w, http.StatusOK, map[string]any{"works": out})
}

func (a *api) create(w http.ResponseWriter, r *http.Request) {
	large := r.ContentLength < 0 || r.ContentLength > smallUploadBytes
	if large {
		select {
		case largeUploads <- struct{}{}:
			defer func() { <-largeUploads }()
		default:
			fail(w, busy)
			return
		}
		// A stalled sender must not keep its place.
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(largeUploadTime))
	}
	raw, err := uploadBody(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	if large {
		select {
		case largeImport <- struct{}{}:
			defer func() { <-largeImport }()
		case <-r.Context().Done():
			return
		}
	}
	in, err := input(r, raw)
	if err != nil {
		fail(w, err)
		return
	}
	title := in.title
	raw = in.stored
	d := in.doc
	if d == nil {
		d, err = ingest.ParseShared(raw)
		if err != nil {
			fail(w, err)
			return
		}
	}
	through, err := requestedLimit(r)
	if err != nil || through > len(d.Chapters) || (through > 0 && d.Chapters[through-1].Uncertain) {
		fail(w, invalid)
		return
	}
	who, err := owner(a.auth, w, r)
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
	who, err := owner(a.auth, w, r)
	if err != nil {
		fail(w, err)
		return
	}
	work, err := a.db.Work(r.Context(), who, r.PathValue("work"))
	if err != nil {
		fail(w, err)
		return
	}
	// A work indexed before its layout was understood is re-indexed on
	// first open (the public shelf is upgraded at startup). Failure leaves
	// the stored index in place.
	if _, err := a.db.UpgradeFallbackIndex(r.Context(), work.ID); err != nil {
		log.Printf("re-index %s: %v", work.ID, err)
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
// The owner comes only from the saga_reader cookies, exactly like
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
	who, err := owner(a.auth, w, r)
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
