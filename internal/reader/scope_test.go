package reader_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nrynss/sagabreaker/corpus"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/store"
)

const (
	owner    = "reader-secret"
	sentinel = "LATE_REVEAL"
	early    = "Prologue\r\nChapter I. The visit\r\nA traveller appeared.\r\n"
	source   = "\ufeff" + early + "Chapter II. " + sentinel + "\r\nHer real name is " + sentinel + ".\nChapter III\nEpilogue"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func library(t *testing.T, root string) *store.Store {
	t.Helper()
	db, err := store.Open(t.Context(), root)
	check(t, err)
	t.Cleanup(func() { check(t, db.Close()) })
	return db
}

func fixture(t *testing.T, db *store.Store) (string, string) {
	t.Helper()
	ctx := t.Context()
	w, err := db.CreatePublicEdition(ctx, "publisher", sentinel, []byte(source))
	check(t, err)
	_, err = db.IndexWork(ctx, "publisher", w.ID)
	check(t, err)
	first, err := db.CreateSession(ctx, owner, w.ID)
	check(t, err)
	second, err := db.CreateSession(ctx, owner, w.ID)
	check(t, err)
	return first, second
}

func open(t *testing.T, r *reader.Reader, key string) *reader.View {
	t.Helper()
	v, err := r.Open(t.Context(), owner, key)
	check(t, err)
	t.Cleanup(v.Close)
	return v
}

func noLeak(t *testing.T, data any) {
	t.Helper()
	raw, err := json.Marshal(data)
	check(t, err)
	if strings.Contains(string(raw), sentinel) || strings.Contains(string(raw), owner) {
		t.Fatalf("leaked in %s", raw)
	}
}

func TestLimitedPromptAndSnapshot(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	first, second := fixture(t, db)
	r := reader.New(db)
	whole := open(t, r, first)
	other := open(t, r, second)
	check(t, whole.Append(store.Message{Role: "assistant", Body: sentinel}))
	check(t, other.Append(store.Message{Role: "user", Body: "other"}))
	full := &reader.Projection{Scope: whole.Scope(), Summary: sentinel, Aliases: []string{sentinel}, ThreadTitles: []string{sentinel}, Recap: sentinel, Suggestions: []string{sentinel}}
	before, err := whole.Prompt(full)
	check(t, err)
	if before.Projection == nil || len(before.History) != 1 || !strings.Contains(before.Source, sentinel) {
		t.Fatal("missing whole-work data")
	}
	next, err := r.SetLimit(ctx, owner, first, whole.Scope().Revision, 1)
	check(t, err)
	if next.Revision != 2 || next.Through != 1 {
		t.Fatal(next)
	}
	limited := open(t, r, first)
	check(t, limited.Append(store.Message{Role: "user", Body: "An early question"}))
	p, err := limited.Prompt(full)
	check(t, err)
	noLeak(t, p)
	if p.Source != early || p.Projection != nil || len(p.Chapters) != 1 || p.Chapters[0].End != len("\ufeff"+early) || len(p.History) != 1 {
		t.Fatalf("bad prompt %+v", p)
	}
	snap, err := limited.Snapshot(full)
	check(t, err)
	noLeak(t, snap)
	if snap.Projection != nil {
		t.Fatal("accepted an unscoped projection")
	}
	own := &reader.Projection{Scope: next, Aliases: []string{"traveller"}}
	snap, err = limited.Snapshot(own)
	check(t, err)
	if snap.Projection == nil || snap.Projection.Aliases[0] != "traveller" {
		t.Fatal("scoped alias missing")
	}
	own.Aliases[0] = sentinel
	noLeak(t, snap)
	text, err := limited.Excerpt(snap.Chapters[0].Range)
	check(t, err)
	if text != strings.TrimPrefix(early, "Prologue\r\n") {
		t.Fatal(text)
	}
	for _, span := range []ingest.Range{{Start: 0, End: 3}, {Start: 3, End: len(source)}, {Start: 3, End: snap.Chapters[0].End + 1}, {Start: -1, End: 4}} {
		if text, err := limited.Excerpt(span); !errors.Is(err, ingest.ErrRange) || text != "" {
			t.Fatal("invalid range accepted", span)
		}
	}
	otherView, err := other.Snapshot(full)
	check(t, err)
	if len(otherView.History) != 1 || otherView.History[0].Body != "other" || otherView.Projection != nil {
		t.Fatal("sessions crossed")
	}
	if whole.Scope().CacheKey() == other.Scope().CacheKey() || whole.Scope().CacheKey() == next.CacheKey() {
		t.Fatal("shared cache key")
	}
	if _, err := r.Open(ctx, "publisher", first); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := r.SetLimit(ctx, "publisher", first, next.Revision, 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestStaleAnswerAndReturnToWhole(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	first, _ := fixture(t, db)
	r := reader.New(db)
	v := open(t, r, first)
	parallel := open(t, r, first)
	start := v.Scope()
	reply := store.Message{Role: "assistant", Body: sentinel}
	check(t, v.Append(reply))
	done := make(chan error, 1)
	go func() {
		<-v.Context().Done()
		done <- v.Append(reply)
	}()
	next, err := r.SetLimit(ctx, owner, first, start.Revision, 1)
	check(t, err)
	select {
	case err := <-done:
		if !errors.Is(err, store.ErrStaleScope) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("answer still active")
	}
	if !errors.Is(context.Cause(parallel.Context()), store.ErrStaleScope) {
		t.Fatal("another request survived")
	}
	if p, err := v.Prompt(nil); !errors.Is(err, store.ErrStaleScope) || p.Source != "" {
		t.Fatal("stale prompt")
	}
	if snap, err := v.Snapshot(nil); !errors.Is(err, store.ErrStaleScope) || len(snap.History) != 0 {
		t.Fatal("stale history")
	}
	if s, err := v.Excerpt(ingest.Range{Start: 3, End: len(source)}); !errors.Is(err, store.ErrStaleScope) || s != "" {
		t.Fatal("stale passage")
	}
	if err := db.AppendScopedMessage(ctx, start, reply); !errors.Is(err, store.ErrStaleScope) {
		t.Fatal(err)
	}
	if err := db.AppendMessage(ctx, owner, first, reply); !errors.Is(err, store.ErrStaleScope) {
		t.Fatal(err)
	}
	if _, err := r.SetLimit(ctx, owner, first, start.Revision, 0); !errors.Is(err, store.ErrStaleScope) {
		t.Fatal(err)
	}
	for _, limit := range []int{-1, 4} {
		if _, err := r.SetLimit(ctx, owner, first, next.Revision, limit); !errors.Is(err, store.ErrInvalid) {
			t.Fatal(err)
		}
	}
	limited := open(t, r, first)
	same, err := r.SetLimit(ctx, owner, first, next.Revision, 1)
	check(t, err)
	if same != next || limited.Check() != nil {
		t.Fatal("unchanged limit invalidated the view")
	}
	back, err := r.SetLimit(ctx, owner, first, next.Revision, 0)
	check(t, err)
	if back.CacheKey() == start.CacheKey() {
		t.Fatal("reused a stale view key")
	}
	snap, err := open(t, r, first).Snapshot(&reader.Projection{Scope: start, Summary: sentinel})
	check(t, err)
	if snap.Projection != nil || len(snap.History) != 0 {
		t.Fatal("old revision visible")
	}
}

func TestDurableScopeAndCompetingChanges(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	db := library(t, root)
	first, _ := fixture(t, db)
	a := reader.New(db)
	old := open(t, a, first)
	b := reader.New(library(t, root))
	var wg sync.WaitGroup
	errorsOut := make(chan error, 2)
	for _, limit := range []int{1, 2} {
		wg.Go(func() {
			_, err := b.SetLimit(ctx, owner, first, 1, limit)
			errorsOut <- err
		})
	}
	wg.Wait()
	one, two := <-errorsOut, <-errorsOut
	if one != nil {
		one, two = two, one
	}
	if one != nil || !errors.Is(two, store.ErrStaleScope) {
		t.Fatal(one, two)
	}
	if err := old.Check(); !errors.Is(err, store.ErrStaleScope) {
		t.Fatal(err)
	}
	if _, err := old.Prompt(nil); !errors.Is(err, store.ErrStaleScope) {
		t.Fatal(err)
	}
	if err := old.Append(store.Message{Role: "assistant", Body: sentinel}); !errors.Is(err, store.ErrStaleScope) {
		t.Fatal(err)
	}
	fresh := open(t, b, first)
	check(t, fresh.Append(store.Message{Role: "user", Body: "persisted"}))
	again := open(t, reader.New(library(t, root)), first)
	if again.Scope() != fresh.Scope() {
		t.Fatal("scope changed on reopen")
	}
	snap, err := again.Snapshot(nil)
	check(t, err)
	if len(snap.History) != 1 || snap.History[0].Body != "persisted" {
		t.Fatal(snap.History)
	}
}

// TestContentsEditionsAcceptLimits is #148's product check: the three
// contents-headed editions now have certain chapters, so a spoiler limit at
// chapter 2 is accepted by the reader scope and by evidence resolution.
func TestContentsEditionsAcceptLimits(t *testing.T) {
	books, err := corpus.Load(os.DirFS("../.."))
	check(t, err)
	ctx := t.Context()
	for _, id := range []string{"huckleberry-finn", "faraday-as-a-discoverer", "treasure-island"} {
		t.Run(id, func(t *testing.T) {
			db := library(t, t.TempDir())
			r := reader.New(db)
			d, err := ingest.Parse(books[id])
			check(t, err)
			w, err := db.CreatePublicEdition(ctx, "publisher", id, books[id])
			check(t, err)
			_, err = db.IndexWork(ctx, "publisher", w.ID)
			check(t, err)
			key, err := db.CreateSession(ctx, owner, w.ID)
			check(t, err)
			if _, err := r.SetLimit(ctx, owner, key, 1, 2); err != nil {
				t.Fatalf("limit at chapter 2 refused: %v", err)
			}
			view := open(t, r, key)
			if view.Through() != 2 {
				t.Fatalf("view through %d", view.Through())
			}
			got, err := evidence.Resolve(d, 2, evidence.Candidate{Quote: "zzzz nothing matches zzzz"})
			check(t, err)
			if got.Status != evidence.Rejected {
				t.Fatalf("resolution through chapter 2 = %+v", got)
			}
		})
	}
}

func TestContentsBoundaries(t *testing.T) {
	const toc = "Contents\n1. The visit\n2. LATE_REVEAL\n\n"
	const chapter = "Chapter I. The visit\nEarly text\n"
	const rest = "Chapter II. LATE_REVEAL\nSecret"
	ctx := t.Context()
	db := library(t, t.TempDir())
	r := reader.New(db)
	for _, prefix := range []string{toc, toc + "Prologue\nMina ran away.\n", "Contents\nThe visit\nLATE_REVEAL\n"} {
		w, err := db.CreateWork(ctx, owner, "book", []byte(prefix+chapter+rest))
		check(t, err)
		d, err := db.IndexWork(ctx, owner, w.ID)
		check(t, err)
		key, err := db.CreateSession(ctx, owner, w.ID)
		check(t, err)
		_, err = r.SetLimit(ctx, owner, key, 1, 1)
		if !strings.HasPrefix(prefix, toc) {
			if !errors.Is(err, store.ErrInvalid) {
				t.Fatalf("accepted unresolved contents: %v", err)
			}
			if _, err := evidence.Resolve(d, 1, evidence.Candidate{Quote: sentinel}); !errors.Is(err, ingest.ErrRange) {
				t.Fatalf("unsafe verification: %v", err)
			}
			whole, err := open(t, r, key).Prompt(nil)
			check(t, err)
			if whole.Source != prefix+chapter+rest {
				t.Fatal("lost original text")
			}
			continue
		}
		check(t, err)
		view := open(t, r, key)
		p, err := view.Prompt(nil)
		check(t, err)
		noLeak(t, p)
		if p.Source != strings.TrimPrefix(prefix, toc)+chapter || p.Chapters[0].Start != len(prefix) {
			t.Fatal("wrong prefix or chapter offset", p)
		}
		start := strings.Index(prefix, sentinel)
		if text, err := view.Excerpt(ingest.Range{Start: start, End: start + len(sentinel)}); !errors.Is(err, ingest.ErrRange) || text != "" {
			t.Fatal("contents accessible")
		}
		got, err := evidence.Resolve(d, 1, evidence.Candidate{Quote: sentinel})
		check(t, err)
		if got.Status != evidence.Rejected {
			t.Fatal("contents evidence accepted")
		}
	}
}
