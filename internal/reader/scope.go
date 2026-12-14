// Package reader is the boundary between the complete library and one
// reader's visible view. Scope is always derived from the authenticated session.
package reader

import (
	"context"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

type Scope = store.ReadingScope

// Reader coordinates all active views for one service. Durable scope checks
// also catch changes made from another instance or across a restart.
type Reader struct {
	db     *store.Store
	mu     sync.Mutex
	active map[*View]context.CancelCauseFunc
}

func New(db *store.Store) *Reader {
	return &Reader{db: db, active: make(map[*View]context.CancelCauseFunc)}
}

// SetLimit invalidates only prior generations of the changed session.
// Zero means whole work. The expected revision prevents a stale tab from
// silently broadening a more recent limit.
func (r *Reader) SetLimit(ctx context.Context, owner, sessionID string, expected int64, through int) (Scope, error) {
	next, err := r.db.ChangeLimit(ctx, owner, sessionID, expected, through)
	if err != nil {
		return Scope{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for v, cancel := range r.active {
		if v.scope.ID == sessionID && v.scope.Revision < next.Revision {
			cancel(store.ErrStaleScope)
			delete(r.active, v)
		}
	}
	return next, nil
}

// View retains only the allowed source prefix and chapter metadata. Pass
// Context() to inference and stream operations. Call Close when finished.
type View struct {
	reader   *Reader
	scope    Scope
	ctx      context.Context
	cancel   context.CancelCauseFunc
	start    int
	source   string
	chapters []ingest.Chapter
	// estimated is the fit estimate for the whole book body, whatever the
	// reading limit, kept so the open response can show it.
	estimated int
}

func (r *Reader) Open(ctx context.Context, owner, sessionID string) (*View, error) {
	scope, err := r.db.Scope(ctx, owner, sessionID)
	if err != nil {
		return nil, err
	}
	d, err := r.db.Document(ctx, owner, scope.WorkID)
	if err != nil {
		return nil, err
	}
	limit := scope.Through
	if limit == 0 {
		limit = len(d.Chapters)
	}
	if limit < 1 || limit > len(d.Chapters) || scope.EditionHash != d.EditionHash {
		return nil, store.ErrStaleScope
	}
	if scope.Through != 0 && d.Chapters[limit-1].Uncertain {
		return nil, store.ErrInvalid
	}
	prefix, err := d.Excerpt(ingest.Range{Start: d.Body.Start, End: d.Chapters[limit-1].End})
	if err != nil {
		return nil, err
	}
	// The same calibrated estimate the admission check uses, over the body the
	// full prefix is cut from; it reads text this call already holds.
	estimated := 0
	if n, ok := savant.MeasuredTokens(d.EditionHash); ok {
		estimated = n
	} else if whole, err := d.Excerpt(d.Body); err == nil {
		estimated = savant.EstimateTokens(savant.ScriptBytes(whole))
	}
	if scope.Through != 0 {
		prefix = strings.Clone(prefix) // Nothing past the limit stays reachable.
	}
	child, cancel := context.WithCancelCause(ctx)
	v := &View{estimated: estimated, reader: r, scope: scope, ctx: child, cancel: cancel, start: d.Body.Start,
		source: prefix, chapters: slices.Clone(d.Chapters[:limit])}
	for i := range v.chapters {
		v.chapters[i].Title = strings.Clone(v.chapters[i].Title)
	}
	r.mu.Lock()
	r.active[v] = cancel
	r.mu.Unlock()
	context.AfterFunc(child, func() {
		r.mu.Lock()
		delete(r.active, v)
		r.mu.Unlock()
	})
	// Catch a limit change while loading the immutable edition, before this
	// view had registered to receive cancellation.
	if err := v.Check(); err != nil {
		v.Close()
		return nil, err
	}
	return v, nil
}

func (v *View) Scope() Scope             { return v.scope }
func (v *View) Context() context.Context { return v.ctx }
func (v *View) Close()                   { v.cancel(context.Canceled) }

// Through resolves whole-work mode to the explicit inclusive ordinal
// required by evidence verification.
// EstimatedTokens is the Go fit estimate for the whole book, framing excluded.
// It is an estimate, not a count, and ignores the reading limit.
func (v *View) EstimatedTokens() int { return v.estimated }

func (v *View) Through() int { return len(v.chapters) }

// Check guards against publishing a delayed result after a scope change.
func (v *View) Check() error {
	if err := context.Cause(v.ctx); err != nil {
		return err
	}
	current, err := v.reader.db.Scope(v.ctx, v.scope.Owner, v.scope.ID)
	if err != nil {
		return err
	}
	if current != v.scope {
		v.cancel(store.ErrStaleScope)
		return store.ErrStaleScope
	}
	return context.Cause(v.ctx)
}

// Projection travels with the scope that generated it. Never relabel a cached
// whole-work answer or filter it by the chapter numbers of its citations.
type Projection struct {
	Scope        Scope    `json:"-"`
	Summary      string   `json:"summary,omitempty"`
	Aliases      []string `json:"aliases,omitempty"`
	ThreadTitles []string `json:"thread_titles,omitempty"`
	Suggestions  []string `json:"suggestions,omitempty"`
	Recap        string   `json:"recap,omitempty"`
}

type Snapshot struct {
	Scope      Scope            `json:"scope"`
	Chapters   []ingest.Chapter `json:"chapters"`
	History    []store.Message  `json:"history,omitempty"`
	Projection *Projection      `json:"projection,omitempty"`
}

func (v *View) Snapshot(derived *Projection) (Snapshot, error) {
	if err := context.Cause(v.ctx); err != nil {
		return Snapshot{}, err
	}
	session, err := v.reader.db.Session(v.ctx, v.scope.Owner, v.scope.ID)
	if err != nil {
		return Snapshot{}, err
	}
	if session.ReadingScope != v.scope {
		v.cancel(store.ErrStaleScope)
		return Snapshot{}, store.ErrStaleScope
	}
	out := Snapshot{Scope: v.scope, Chapters: slices.Clone(v.chapters), History: session.Messages}
	if derived != nil && derived.Scope == v.scope {
		p := *derived
		p.Aliases = slices.Clone(p.Aliases)
		p.ThreadTitles = slices.Clone(p.ThreadTitles)
		p.Suggestions = slices.Clone(p.Suggestions)
		out.Projection = &p
	}
	if err := v.Check(); err != nil {
		return Snapshot{}, err
	}
	return out, nil
}

// Prompt supplies only the original prefix and metadata from that same
// scope. The API snapshot deliberately excludes the book itself.
type Prompt struct {
	Source string `json:"source"`
	Snapshot
}

func (v *View) Prompt(derived *Projection) (Prompt, error) {
	snapshot, err := v.Snapshot(derived)
	if err != nil {
		return Prompt{}, err
	}
	return Prompt{Source: v.source, Snapshot: snapshot}, nil
}

// Excerpt accepts absolute original byte coordinates, including any
// preamble retained by ingest. Invalid and hidden ranges fail identically.
func (v *View) Excerpt(span ingest.Range) (string, error) {
	if err := v.Check(); err != nil {
		return "", err
	}
	if span.Start < v.start || span.Start >= span.End || span.End > v.start+len(v.source) {
		return "", ingest.ErrRange
	}
	text := v.source[span.Start-v.start : span.End-v.start]
	if !utf8.ValidString(text) {
		return "", ingest.ErrRange
	}
	return text, nil
}

func (v *View) Append(m store.Message) error {
	if err := context.Cause(v.ctx); err != nil {
		return err
	}
	return v.reader.db.AppendScopedMessage(v.ctx, v.scope, m)
}

// ReadingChapters attaches the prologue and each volume's preamble to the
// following chapter for local navigation. Snapshot retains heading offsets.
func (v *View) ReadingChapters() ([]ingest.Chapter, error) {
	if err := v.Check(); err != nil {
		return nil, err
	}
	return readingRanges(v.chapters, v.start), nil
}

func readingRanges(chapters []ingest.Chapter, start int) []ingest.Chapter {
	chapters = slices.Clone(chapters)
	for i := range chapters {
		chapters[i].Start = start
		start = chapters[i].End
	}
	return chapters
}

// Book returns the whole work with its reading chapters, for the contents list
// and the reading pane. The reading limit governs what Savant, the atlas, the
// recap and search may use, not which pages the reader may turn to. Never pass
// this document to any of those.
func (v *View) Book() (*ingest.Document, error) {
	if err := v.Check(); err != nil {
		return nil, err
	}
	doc, err := v.reader.db.Document(v.ctx, v.scope.Owner, v.scope.WorkID)
	if err != nil {
		return nil, err
	}
	doc.Chapters = readingRanges(doc.Chapters, doc.Body.Start)
	return doc, nil
}
