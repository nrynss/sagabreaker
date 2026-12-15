package evidence_test

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nrynss/sagabreaker/corpus"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/store"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func resolve(t *testing.T, d *ingest.Document, limit int, c evidence.Candidate, want evidence.Status) *evidence.Passage {
	t.Helper()
	got, err := evidence.Resolve(d, limit, c)
	check(t, err)
	if got.Status != want || (got.Passage != nil) != (want == evidence.Exact) {
		t.Fatalf("%+v: got %+v want %s", c, got, want)
	}
	if got.Passage == nil {
		raw, err := json.Marshal(got)
		check(t, err)
		if string(raw) != `{"status":"`+string(want)+`"}` {
			t.Fatal("unverified result leaked data")
		}
		return nil
	}
	p := got.Passage
	if p.Chapter < 1 || p.Chapter > limit {
		t.Fatal(p)
	}
	ch := d.Chapters[p.Chapter-1]
	if p.Original.Start-len(p.Before) < ch.Start || p.Original.End+len(p.After) > ch.End {
		t.Fatal("cross-chapter context")
	}
	original, err := d.Excerpt(p.Original)
	check(t, err)
	if p.Highlight != original {
		t.Fatal("changed original")
	}
	text, err := d.Normalize(ch.Range)
	check(t, err)
	match, err := text.Original(p.Normalized)
	check(t, err)
	if match != p.Original {
		t.Fatal("mismatched original coordinates")
	}
	normalized, err := ingest.Normalize(c.Quote)
	check(t, err)
	if normalized.Value != text.Value[p.Normalized.Start:p.Normalized.End] {
		t.Fatal("incorrect normalized match")
	}
	return p
}

func TestFixtures(t *testing.T) {
	books, err := corpus.Load(os.DirFS("../.."))
	check(t, err)
	d, err := ingest.Parse(books["the-bell-book"])
	check(t, err)
	notes, err := os.ReadFile("../../testdata/stories/the-bell-book.json")
	check(t, err)
	var annotations []struct {
		Chapter, Start, End int
		Quote               string
	}
	check(t, json.Unmarshal(notes, &annotations))
	for _, n := range annotations {
		p := resolve(t, d, 4, evidence.Candidate{Quote: n.Quote, Chapter: n.Chapter}, evidence.Exact)
		if p.Original.Start != n.Start || p.Original.End != n.End {
			t.Fatal(p)
		}
	}
	const warning = `"Mind the step."`
	resolve(t, d, 4, evidence.Candidate{Quote: warning}, evidence.Ambiguous)
	// Wrong hint (chapter 2 has no occurrence) falls back to the whole
	// permitted range, where the quote occurs twice: Ambiguous.
	resolve(t, d, 4, evidence.Candidate{Quote: warning, Chapter: 2}, evidence.Ambiguous)
	resolve(t, d, 4, evidence.Candidate{Quote: "Mina counted eight passengers."}, evidence.Rejected)
	resolve(t, d, 3, evidence.Candidate{Quote: "My name is Lúcia Vale."}, evidence.Rejected)
	resolve(t, d, 1, evidence.Candidate{Quote: warning, Chapter: 3}, evidence.Rejected)
	// Visible once within this limit, so the anchor of the hidden repeat is
	// ignored and only the visible passage is returned.
	if p := resolve(t, d, 1, evidence.Candidate{Quote: warning, After: "The girl reached"}, evidence.Exact); p.Chapter != 1 {
		t.Fatal(p)
	}
	p := resolve(t, d, 1, evidence.Candidate{Quote: warning}, evidence.Exact)
	if p.Chapter != 1 {
		t.Fatal(p)
	}
	p = resolve(t, d, 4, evidence.Candidate{Quote: warning, Before: "torn pocket.", After: "The girl reached"}, evidence.Exact)
	if p.Chapter != 3 {
		t.Fatal(p)
	}
	holmes, err := ingest.Parse(books["a-study-in-scarlet"])
	check(t, err)
	p = resolve(t, holmes, 14, evidence.Candidate{Quote: "I'm a consulting detective"}, evidence.Exact)
	if p.Chapter != 2 || p.Highlight != "I’m a consulting detective" {
		t.Fatal(p)
	}
	resolve(t, holmes, 1, evidence.Candidate{Quote: "I'm a consulting detective"}, evidence.Rejected)
}

// TestChapterHintFallback pins the hint semantics: the hint narrows
// first, and only a complete miss in the hinted chapter falls back
// to searching the whole permitted range (never beyond the limit).
func TestChapterHintFallback(t *testing.T) {
	books, err := corpus.Load(os.DirFS("../.."))
	check(t, err)
	d, err := ingest.Parse(books["the-bell-book"])
	check(t, err)
	const warning = `"Mind the step."`
	const minaFirst = "Mina opened the ferry office for the first time in eleven years."
	// Wrong hint, unique in the permitted range: Exact at the
	// resolved chapter (1), not the hint (4). This is the live T8.6
	// Mina case.
	p := resolve(t, d, 4, evidence.Candidate{Quote: minaFirst, Chapter: 4}, evidence.Exact)
	if p.Chapter != 1 {
		t.Fatal(p)
	}
	// Wrong hint, the quote occurs twice in the permitted range:
	// Ambiguous (the fallback must not pick one arbitrarily).
	resolve(t, d, 4, evidence.Candidate{Quote: warning, Chapter: 2}, evidence.Ambiguous)
	// Hint correct: narrowed first, so a unique occurrence inside the
	// hinted chapter is Exact even though the quote recurs later.
	p = resolve(t, d, 4, evidence.Candidate{Quote: warning, Chapter: 1}, evidence.Exact)
	if p.Chapter != 1 {
		t.Fatal(p)
	}
	// Anchors are respected in the fallback: they select the
	// chapter-3 occurrence under a wrong hint...
	p = resolve(t, d, 4, evidence.Candidate{
		Quote: warning, Chapter: 2, Before: "torn pocket.", After: "The girl reached",
	}, evidence.Exact)
	if p.Chapter != 3 {
		t.Fatal(p)
	}
	// ...and anchors matching no occurrence keep the quote Rejected
	// even though the bare quote occurs in the permitted range.
	resolve(t, d, 4, evidence.Candidate{
		Quote: warning, Chapter: 2, Before: "torn pocket.", After: "Nobody said this",
	}, evidence.Rejected)
	// Beyond-limit text stays rejected under a wrong in-limit hint:
	// the fallback searches chapters[:through] only.
	const reveal = "My name is Lúcia Vale. I was the one who helped you onto the Heron."
	resolve(t, d, 2, evidence.Candidate{Quote: reveal, Chapter: 1}, evidence.Rejected)
	resolve(t, d, 2, evidence.Candidate{Quote: reveal}, evidence.Rejected)
	// A hint beyond the limit is still an immediate rejection.
	resolve(t, d, 1, evidence.Candidate{Quote: warning, Chapter: 3}, evidence.Rejected)
}

// Anchors choose between repeats. They cannot lose a quote that has only one
// possible place, and they cannot reveal or select a hidden one.
func TestUniqueQuoteIgnoresWrongAnchors(t *testing.T) {
	d, err := ingest.Paste("Chapter I\nMina rang the bell. Teo slept. Teo slept.\nChapter II\nMina rang the bell. Vale lied.")
	check(t, err)
	wrong := func(quote string, chapter int) evidence.Candidate {
		return evidence.Candidate{Quote: quote, Chapter: chapter, Before: "the opening scene", After: "she is introduced"}
	}
	for _, chapter := range []int{0, 1, 2} {
		p := resolve(t, d, 2, wrong("Vale lied.", chapter), evidence.Exact)
		if p.Chapter != 2 || p.Highlight != "Vale lied." {
			t.Fatal(p)
		}
	}
	// Repeated in the permitted range, across or within chapters.
	resolve(t, d, 2, wrong("Mina rang the bell.", 1), evidence.Rejected)
	resolve(t, d, 1, wrong("Teo slept.", 1), evidence.Rejected)
	// Absent, or only beyond the reader's limit.
	resolve(t, d, 2, wrong("Vale confessed.", 0), evidence.Rejected)
	resolve(t, d, 1, wrong("Vale lied.", 0), evidence.Rejected)
	// A repeat beyond the limit must not change the visible result.
	if p := resolve(t, d, 1, wrong("Mina rang the bell.", 0), evidence.Exact); p.Chapter != 1 {
		t.Fatal(p)
	}
}

func TestBoundaries(t *testing.T) {
	const original = "“Cafe\u0301”\r\n\twait…"
	d, err := ingest.Paste("Chapter I\r\n" + strings.Repeat("あ", 130) + original + strings.Repeat("📚", 130) + "\nlast\nChapter II\nSENTINEL")
	check(t, err)
	p := resolve(t, d, 1, evidence.Candidate{Quote: `"Café" wait...`}, evidence.Exact)
	if p.Highlight != original || p.Before != strings.Repeat("あ", 100) || p.After != strings.Repeat("📚", 100) {
		t.Fatal(p)
	}
	p = resolve(t, d, 1, evidence.Candidate{Quote: "last"}, evidence.Exact)
	if !utf8.ValidString(p.Before) || p.After != "\n" {
		t.Fatal(p)
	}
	for _, c := range []evidence.Candidate{
		{Quote: "\xff"}, {Quote: " "}, {Quote: "wait."}, {Quote: "last Chapter II"}, {Quote: "SENTINEL"}, {Quote: "last", Chapter: -1},
		{Quote: "text:"}, {Quote: ">>"}, {Quote: "text: SENTINEL"},
		{Quote: `{"text":""}`}, {Quote: `{"text":"SENTINEL"}`}, {Quote: `{"chapter":1}`}, {Quote: `{not json}`},
	} {
		resolve(t, d, 1, c, evidence.Rejected)
	}
	// A blank anchor says nothing about place, so it is ignored rather
	// than treated as a mismatch; so is a "text:" or ">" marker the
	// model put before the copied words.
	for _, c := range []evidence.Candidate{
		{Quote: "last", Before: "\n"}, {Quote: "last", Before: "  ", After: "\t"},
		{Quote: "text: last"}, {Quote: "TEXT:last"}, {Quote: "> last"},
		{Quote: `{"text":"last","chapter":1}`}, {Quote: `{"quote": "last"}`},
		{Quote: `"text: last"`}, {Quote: `"> last"`},
	} {
		got, err := evidence.Resolve(d, 1, c)
		check(t, err)
		if got.Status != evidence.Exact || got.Passage == nil || got.Passage.Highlight != "last" {
			t.Fatalf("%+v: got %+v", c, got)
		}
	}
	// An anchor across the chapter boundary never matches; the quote has one place.
	resolve(t, d, 1, evidence.Candidate{Quote: "last", After: "Chapter II"}, evidence.Exact)
	for _, limit := range []int{-1, 0, 3} {
		if _, err := evidence.Resolve(d, limit, evidence.Candidate{Quote: "last"}); !errors.Is(err, ingest.ErrRange) {
			t.Fatal(err)
		}
	}
}

func TestOverlappingAndAnchors(t *testing.T) {
	d, err := ingest.Paste("ababa at noon. red fox sleeps. green fox sleeps. red fox runs. …go")
	check(t, err)
	resolve(t, d, 1, evidence.Candidate{Quote: "aba", Chapter: 1}, evidence.Ambiguous)
	p := resolve(t, d, 1, evidence.Candidate{Quote: "aba", After: "at noon"}, evidence.Exact)
	if p.Original.Start != 2 {
		t.Fatal(p)
	}
	resolve(t, d, 1, evidence.Candidate{Quote: "fox", Before: "red"}, evidence.Ambiguous)
	resolve(t, d, 1, evidence.Candidate{Quote: "fox", Before: "green", After: "runs."}, evidence.Rejected)
	resolve(t, d, 1, evidence.Candidate{Quote: "fox", Before: "at noon."}, evidence.Rejected)
	// "." is only part of the ellipsis, so it is no anchor; "go" occurs once.
	resolve(t, d, 1, evidence.Candidate{Quote: "go", Before: "."}, evidence.Exact)
	resolve(t, d, 1, evidence.Candidate{Quote: "fox", Before: "red", After: "runs."}, evidence.Exact)
}

func TestStoredEvidence(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	s, err := store.Open(ctx, dir)
	check(t, err)
	defer s.Close()
	work, err := s.CreatePublicEdition(ctx, "publisher", "shared", []byte("Chapter I\none twice\nChapter II\ntwice secret"))
	check(t, err)
	a, err := s.CreateAnalysis(ctx, "reader", work.ID)
	check(t, err)
	b, err := s.CreateAnalysis(ctx, "reader", work.ID)
	check(t, err)
	for _, c := range []string{"one", "twice", "absent"} {
		result, err := s.VerifyEvidence(ctx, "reader", a, 2, evidence.Candidate{Quote: c})
		check(t, err)
		if (result.Passage != nil) != (c == "one") {
			t.Fatal(result)
		}
	}
	exact, err := s.VerifyEvidence(ctx, "reader", a, 1, evidence.Candidate{Quote: "twice"})
	check(t, err)
	if exact.Passage == nil || exact.Passage.ID == "" {
		t.Fatal(exact)
	}
	key := exact.Passage.ID
	check(t, s.Close())
	s, err = store.Open(ctx, dir)
	check(t, err)
	defer s.Close()
	p, err := s.Evidence(ctx, "reader", a, 1, key)
	check(t, err)
	if p != *exact.Passage || strings.Contains(p.After, "secret") {
		t.Fatal(p)
	}
	for _, tc := range []struct {
		owner, analysis string
		limit           int
	}{
		{"publisher", a, 1}, {"reader", b, 1}, {"reader", a, 2},
	} {
		if _, err := s.Evidence(ctx, tc.owner, tc.analysis, tc.limit, key); !errors.Is(err, store.ErrNotFound) {
			t.Fatal(err)
		}
	}
	if _, err := s.VerifyEvidence(ctx, "publisher", a, 1, evidence.Candidate{Quote: "one"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.EvidenceCounts(ctx, "publisher", a, 2); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		analysis string
		limit    int
		want     evidence.Counts
	}{
		{a, 2, evidence.Counts{Exact: 1, Ambiguous: 1, Rejected: 1}},
		{a, 1, evidence.Counts{Exact: 1}},
		{b, 1, evidence.Counts{}},
	} {
		got, err := s.EvidenceCounts(ctx, "reader", tc.analysis, tc.limit)
		check(t, err)
		if got != tc.want {
			t.Fatalf("got %+v want %+v", got, tc.want)
		}
	}
}

// Checking an atlas resolves around a hundred quotes. Each must not normalize
// the whole book again.
func TestResolveNormalizesABookOnce(t *testing.T) {
	books, err := corpus.Load(os.DirFS("../.."))
	check(t, err)
	d, err := ingest.Parse(books["holy-bible"])
	check(t, err)
	missing := evidence.Candidate{Quote: "No such verse is here.", Chapter: 1, Before: "a", After: "b"}
	resolve(t, d, len(d.Chapters), missing, evidence.Rejected) // fills the cache
	r := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if _, err := evidence.Resolve(d, len(d.Chapters), missing); err != nil {
				b.Fatal(err)
			}
		}
	})
	if r.AllocedBytesPerOp() > 1<<20 {
		t.Fatalf("%d bytes allocated for one quote in a book already read", r.AllocedBytesPerOp())
	}
}

func TestWrappedQuote(t *testing.T) {
	d, err := ingest.Paste("Chapter I\nMina rang the bell. “Who is there?” Teo slept. Teo slept.\nChapter II\nVale lied.")
	check(t, err)
	got, err := evidence.Resolve(d, 2, evidence.Candidate{Quote: `"Mina rang the bell."`})
	if err != nil || got.Status != evidence.Exact || got.Passage.Highlight != "Mina rang the bell." {
		t.Fatal(got, err)
	}
	// Marks that are in the book stay part of the passage.
	if p := resolve(t, d, 2, evidence.Candidate{Quote: `"Who is there?"`}, evidence.Exact); p.Highlight != "“Who is there?”" {
		t.Fatal(p)
	}
	resolve(t, d, 2, evidence.Candidate{Quote: `"Teo slept."`}, evidence.Ambiguous)
	resolve(t, d, 1, evidence.Candidate{Quote: `"Vale lied."`}, evidence.Rejected) // beyond the limit
	for _, q := range []string{`""`, `" "`, `"Mina rang the bell.`, `"Mina sang."`, `"Mina" rang "the bell."`} {
		resolve(t, d, 1, evidence.Candidate{Quote: q}, evidence.Rejected)
	}
}
