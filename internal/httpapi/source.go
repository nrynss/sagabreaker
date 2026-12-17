package httpapi

import (
	"net/http"
	"strconv"

	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/store"
)

type chapter struct {
	Ordinal   int    `json:"ordinal"`
	Title     string `json:"title"`
	Start     int    `json:"start"`
	End       int    `json:"end"`
	Uncertain bool   `json:"uncertain"`
}

type index struct {
	ID        string `json:"id"`
	Session   string `json:"session"`
	Revision  int64  `json:"revision"`
	Through   int    `json:"through"`
	Title     string `json:"title"`
	SizeBytes int    `json:"size_bytes"`
	// EstimatedTokens is the server's estimate for the whole book (script
	// aware, ASCII digits counted densely; the same function that decides
	// whether a request fits). Additive: absent when it cannot be computed.
	// An estimate, not a count.
	EstimatedTokens int  `json:"estimated_tokens,omitempty"`
	Ready           bool `json:"ready"`
	// Public reports whether this is a public edition (T9.5): the
	// reader auto-starts extraction on open for public works only
	// (ungated cache replay / library extraction), while private
	// works stay start:false until the explicit action.
	Public   bool      `json:"public"`
	Chapters []chapter `json:"chapters"`
}

func (a *api) index(r *http.Request, who string, work store.Work, key string, expected int64) (index, error) {
	v, err := a.reader.Open(r.Context(), who, key)
	if err != nil {
		return index{}, err
	}
	defer v.Close()
	snap, err := v.Snapshot(nil)
	if err != nil {
		return index{}, err
	}
	if snap.Scope.Revision != expected {
		return index{}, store.ErrStaleScope
	}
	out := index{ID: work.ID, Session: key, Revision: snap.Scope.Revision, Through: snap.Scope.Through, Title: work.Title, SizeBytes: work.SizeBytes, EstimatedTokens: v.EstimatedTokens(), Ready: true, Public: work.Public}
	// The contents list names every chapter, so the reader can turn to any.
	doc, err := a.db.Document(r.Context(), who, work.ID)
	if err != nil {
		return index{}, err
	}
	for _, c := range doc.Chapters {
		out.Chapters = append(out.Chapters, chapter{c.Ordinal, c.Title, c.Start, c.End, c.Uncertain})
	}
	if err := v.Check(); err != nil {
		return index{}, err
	}
	return out, nil
}

func (a *api) limit(w http.ResponseWriter, r *http.Request) {
	raw, err := readBody(w, r, 1024)
	if err != nil {
		fail(w, err)
		return
	}
	var input struct {
		Revision int64
		Through  *int
	}
	if decode(raw, &input) != nil || input.Through == nil || input.Revision < 1 {
		fail(w, invalid)
		return
	}
	who, err := owner(a.auth, w, r)
	if err != nil {
		fail(w, err)
		return
	}
	ctx := r.Context()
	scope, err := a.db.Scope(ctx, who, r.PathValue("session"))
	if err != nil {
		fail(w, err)
		return
	}
	if scope.WorkID != r.PathValue("work") {
		fail(w, store.ErrNotFound)
		return
	}
	work, err := a.db.Work(ctx, who, scope.WorkID)
	if err != nil {
		fail(w, err)
		return
	}
	next, err := a.reader.SetLimit(ctx, who, scope.ID, input.Revision, *input.Through)
	if err != nil {
		fail(w, err)
		return
	}
	out, err := a.index(r, who, work, scope.ID, next.Revision)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, out)
}

func (a *api) view(w http.ResponseWriter, r *http.Request) (*reader.View, error) {
	rev, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
	if err != nil || rev < 1 {
		return nil, invalid
	}
	who, err := owner(a.auth, w, r)
	if err != nil {
		return nil, err
	}
	v, err := a.reader.Open(r.Context(), who, r.PathValue("session"))
	if err != nil {
		return nil, err
	}
	if v.Scope().WorkID != r.PathValue("work") {
		v.Close()
		return nil, store.ErrNotFound
	}
	if v.Scope().Revision != rev {
		v.Close()
		return nil, store.ErrStaleScope
	}
	return v, nil
}

type passage struct {
	Before    string `json:"before"`
	Highlight string `json:"highlight"`
	After     string `json:"after"`
}

// source returns any chapter of the book: a reader may turn past the limit,
// which only bounds what Savant and everything made from it can use.
//
// source accepts an optional pair of absolute original byte offsets. Slicing
// stays on the server so the client can render Unicode segments verbatim.
func (a *api) source(w http.ResponseWriter, r *http.Request) {
	v, err := a.view(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	defer v.Close()
	q := r.URL.Query()
	ordinal, err := strconv.Atoi(q.Get("chapter"))
	if err != nil || ordinal < 1 {
		fail(w, ingest.ErrRange)
		return
	}
	book, err := v.Book()
	if err != nil {
		fail(w, err)
		return
	}
	if ordinal > len(book.Chapters) {
		fail(w, ingest.ErrRange)
		return
	}
	ch := book.Chapters[ordinal-1]
	body, err := book.Excerpt(ch.Range)
	if err != nil {
		fail(w, err)
		return
	}
	out := passage{Before: body}
	if q.Has("start") || q.Has("end") {
		start, e1 := strconv.Atoi(q.Get("start"))
		end, e2 := strconv.Atoi(q.Get("end"))
		if e1 != nil || e2 != nil || start < ch.Start || end > ch.End || start >= end {
			fail(w, ingest.ErrRange)
			return
		}
		highlight, err := book.Excerpt(ingest.Range{Start: start, End: end})
		if err != nil {
			fail(w, err)
			return
		}
		out = passage{body[:start-ch.Start], highlight, body[end-ch.Start:]}
	}
	if err := v.Check(); err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, out)
}

// findMatchLimit caps the listed matches. The total keeps counting, so a
// reader sees how many there are without rendering a whole concordance.
const findMatchLimit = 50

// findResult is additive over evidence.Result: a single match keeps the
// exact status and passage, while several add the bounded list. Beyond
// counts matches after the reading limit, text never included.
type findResult struct {
	evidence.Result
	Matches []evidence.Match `json:"matches,omitempty"`
	Total   int              `json:"total,omitempty"`
	Beyond  int              `json:"beyond_count,omitempty"`
}

// find is literal passage search for the offline reader, never inference.
func (a *api) find(w http.ResponseWriter, r *http.Request) {
	raw, err := readBody(w, r, 8192)
	if err != nil {
		fail(w, err)
		return
	}
	var candidate evidence.Candidate
	if decode(raw, &candidate) != nil {
		fail(w, invalid)
		return
	}
	v, err := a.view(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	defer v.Close()
	scope := v.Scope()
	doc, err := a.db.Document(v.Context(), scope.Owner, scope.WorkID)
	if err != nil {
		fail(w, err)
		return
	}
	// This document belongs only to this request. Search the same ranges
	// returned by source, without changing the stored heading coordinates.
	// The stored end of the last permitted chapter is also where the
	// beyond-limit suffix starts, so take both bounds before replacing
	// the table. The suffix ends at the last chapter, not the body's
	// trailing matter, which is not a chapter anyone may read.
	through := v.Through()
	limitEnd := doc.Chapters[through-1].End
	beyondEnd := doc.Chapters[len(doc.Chapters)-1].End
	doc.Chapters, err = v.ReadingChapters()
	if err != nil {
		fail(w, err)
		return
	}
	result, err := evidence.Resolve(doc, through, candidate)
	if err != nil {
		fail(w, err)
		return
	}
	out := findResult{Result: result}
	if result.Status == evidence.Ambiguous {
		list, err := evidence.FindAll(doc, through, candidate, findMatchLimit)
		if err != nil {
			fail(w, err)
			return
		}
		out.Matches = list.Matches
		out.Total = list.Total
	}
	// Count, never show, what the reading limit hides. Normalize reads the
	// stored suffix only; nothing from it enters Matches or the passage.
	if limitEnd < beyondEnd {
		beyond, err := evidence.CountQuote(doc, ingest.Range{Start: limitEnd, End: beyondEnd}, candidate.Quote)
		if err != nil {
			fail(w, err)
			return
		}
		out.Beyond = beyond
	}
	if err := v.Check(); err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, out)
}
