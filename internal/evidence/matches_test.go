package evidence_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
)

func TestFindAllListsInBookOrderAndCaps(t *testing.T) {
	d, err := ingest.Parse([]byte("Chapter I. One\nMina met Mina.\nChapter II. Two\nMina left."))
	check(t, err)
	all, err := evidence.FindAll(d, 2, evidence.Candidate{Quote: "Mina"}, 10)
	check(t, err)
	if all.Total != 3 || len(all.Matches) != 3 {
		t.Fatalf("got %d of %d", len(all.Matches), all.Total)
	}
	if all.Matches[0].Chapter != 1 || all.Matches[1].Chapter != 1 || all.Matches[2].Chapter != 2 {
		t.Fatal("not in book order")
	}
	for _, m := range all.Matches {
		got, err := d.Excerpt(m.Original)
		check(t, err)
		if got != "Mina" {
			t.Fatalf("original range quotes %q", got)
		}
		if !strings.Contains(m.Snippet, "Mina") || m.Title == "" {
			t.Fatalf("bad snippet %+v", m)
		}
	}

	capped, err := evidence.FindAll(d, 2, evidence.Candidate{Quote: "Mina"}, 1)
	check(t, err)
	if capped.Total != 3 || len(capped.Matches) != 1 {
		t.Fatalf("cap: got %d of %d", len(capped.Matches), capped.Total)
	}

	limited, err := evidence.FindAll(d, 1, evidence.Candidate{Quote: "Mina"}, 10)
	check(t, err)
	if limited.Total != 2 || len(limited.Matches) != 2 {
		t.Fatalf("limit: got %+v", limited)
	}
	for _, m := range limited.Matches {
		if m.Chapter != 1 {
			t.Fatal("listed beyond the limit")
		}
	}

	anchored, err := evidence.FindAll(d, 2, evidence.Candidate{Quote: "Mina", After: "met"}, 10)
	check(t, err)
	if anchored.Total != 1 || !strings.Contains(anchored.Matches[0].Snippet, "met") {
		t.Fatalf("anchors: %+v", anchored)
	}
}

// TestWrappedQuotesUseTheSameCleanup pins one clean-up chain for Resolve,
// FindAll and CountQuote: surrounding quotes, a "text:" label and a JSON
// wrapper all search the words inside, with the same ranges.
func TestWrappedQuotesUseTheSameCleanup(t *testing.T) {
	d, err := ingest.Parse([]byte("Chapter I. One\nMina met Mina.\nChapter II. Two\nMina left."))
	check(t, err)
	plain, err := evidence.FindAll(d, 2, evidence.Candidate{Quote: "Mina"}, 10)
	check(t, err)
	if plain.Total != 3 {
		t.Fatal(plain)
	}
	for _, wrapped := range []string{`"Mina"`, "text: Mina", `{"text":"Mina"}`} {
		want, err := evidence.Resolve(d, 2, evidence.Candidate{Quote: wrapped})
		check(t, err)
		if want.Status != evidence.Ambiguous {
			t.Fatalf("%q resolved to %s", wrapped, want.Status)
		}
		got, err := evidence.FindAll(d, 2, evidence.Candidate{Quote: wrapped}, 10)
		check(t, err)
		if got.Total != plain.Total || len(got.Matches) != len(plain.Matches) {
			t.Fatalf("%q listed %d of %d", wrapped, len(got.Matches), got.Total)
		}
		for i := range got.Matches {
			if got.Matches[i].Original != plain.Matches[i].Original {
				t.Fatalf("%q range %d differs", wrapped, i)
			}
		}
		n, err := evidence.CountQuote(d, ingest.Range{Start: d.Chapters[1].Start, End: d.Body.End}, evidence.Candidate{Quote: wrapped})
		check(t, err)
		if n != 1 {
			t.Fatalf("%q counted %d beyond the first chapter", wrapped, n)
		}
	}
}

func TestFindAllSnippetStaysShort(t *testing.T) {
	d, err := ingest.Parse([]byte("Chapter I. One\n" + strings.Repeat("before ", 60) + "Mina" + strings.Repeat(" after", 60)))
	check(t, err)
	list, err := evidence.FindAll(d, 1, evidence.Candidate{Quote: "Mina"}, 10)
	check(t, err)
	if len(list.Matches) != 1 {
		t.Fatal(list)
	}
	snippet := list.Matches[0].Snippet
	if !strings.Contains(snippet, "Mina") {
		t.Fatal(snippet)
	}
	if n := utf8.RuneCountInString(snippet); n > 130 {
		t.Fatalf("snippet is %d runes: %q", n, snippet)
	}
	if !strings.HasPrefix(snippet, "…") || !strings.HasSuffix(snippet, "…") {
		t.Fatalf("missing ellipsis: %q", snippet)
	}
}

func TestCountQuoteReturnsOnlyACount(t *testing.T) {
	d, err := ingest.Parse([]byte("Chapter I. One\nMina met Mina.\nChapter II. Two\nMina left."))
	check(t, err)
	n, err := evidence.CountQuote(d, d.Body, evidence.Candidate{Quote: "Mina"})
	check(t, err)
	if n != 3 {
		t.Fatalf("counted %d", n)
	}
	n, err = evidence.CountQuote(d, ingest.Range{Start: d.Chapters[1].Start, End: d.Body.End}, evidence.Candidate{Quote: "Mina"})
	check(t, err)
	if n != 1 {
		t.Fatalf("counted %d in the second chapter", n)
	}
	n, err = evidence.CountQuote(d, d.Body, evidence.Candidate{Quote: ""})
	check(t, err)
	if n != 0 {
		t.Fatalf("empty quote counted %d", n)
	}
}

// TestCountQuoteAppliesAnchors pins that the beyond-limit count uses the
// same surrounding anchors as the listed matches: an anchored search
// counts only occurrences FindAll would list, never every bare repeat.
func TestCountQuoteAppliesAnchors(t *testing.T) {
	d, err := ingest.Parse([]byte("Chapter I. One\nMina met Mina. Mina left."))
	check(t, err)
	all, err := evidence.CountQuote(d, d.Body, evidence.Candidate{Quote: "Mina"})
	check(t, err)
	if all != 3 {
		t.Fatalf("unanchored counted %d", all)
	}
	cases := []struct {
		after string
		want  int
	}{
		{"met", 1},
		{"left", 1},
		{"never", 0},
	}
	for _, tc := range cases {
		got, err := evidence.CountQuote(d, d.Body, evidence.Candidate{Quote: "Mina", After: tc.after})
		check(t, err)
		if got != tc.want {
			t.Fatalf("after %q counted %d, want %d", tc.after, got, tc.want)
		}
	}
	// A before anchor behaves the same way.
	got, err := evidence.CountQuote(d, d.Body, evidence.Candidate{Quote: "Mina", Before: "met"})
	check(t, err)
	if got != 1 {
		t.Fatalf("before %q counted %d, want 1", "met", got)
	}
}
