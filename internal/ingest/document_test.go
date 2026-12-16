package ingest_test

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/corpus"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/store"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestOfflineEditions(t *testing.T) {
	books, err := corpus.Load(os.DirFS("../.."))
	check(t, err)
	raw, err := os.ReadFile("../../corpus/manifest.json")
	check(t, err)
	var editions []corpus.Edition
	check(t, json.Unmarshal(raw, &editions))
	for _, edition := range editions {
		if !edition.Verified {
			continue
		}
		t.Run(edition.ID, func(t *testing.T) {
			source := books[edition.ID]
			d, err := ingest.Parse(source)
			check(t, err)
			pasted, err := ingest.Paste(string(source))
			check(t, err)
			if d.EditionHash != edition.SHA256 || !reflect.DeepEqual(d, pasted) {
				t.Fatal("identity or segmentation changed")
			}
			// Editions that still carry uncertain chapters: their
			// contents lists name sections the general grammar does
			// not segment one-to-one, so the certainty assertion is
			// waived for them (hash/deep-equal/ordinal/containment
			// still apply). T9.19's five editions are not among them:
			// their own heading styles now split them into certain
			// chapters. Manifest chapter_starts records CHAPTER-word
			// offsets only, so editions without such lines (the
			// Bible, the five T9.19 editions) have none and the starts
			// equality is checked only where the manifest has them.
			coarse := map[string]bool{
				"huckleberry-finn": true, "treasure-island": true,
				"faraday-as-a-discoverer": true, "bhagavad-gita": true,
			}[edition.ID]
			var starts []int
			for i, c := range d.Chapters {
				if c.Ordinal != i+1 || (!coarse && c.Uncertain) || c.Start < d.Volumes[c.Volume-1].Start || c.End > d.Volumes[c.Volume-1].End {
					t.Fatal(c)
				}
				starts = append(starts, c.Start)
			}
			if !coarse && len(edition.ChapterStarts) > 0 && !slices.Equal(starts, edition.ChapterStarts) {
				t.Fatalf("chapter starts %v", starts)
			}
			if len(edition.PartStarts) > 0 {
				starts = nil
				for _, v := range d.Volumes {
					starts = append(starts, v.Start)
				}
				if !slices.Equal(starts, edition.PartStarts) {
					t.Fatalf("part starts %v", starts)
				}
			}
			if edition.ID == "the-bell-book" {
				key, err := os.ReadFile("../../testdata/stories/the-bell-book.json")
				check(t, err)
				var notes []struct {
					Chapter, Start, End int
					Quote               string
				}
				check(t, json.Unmarshal(key, &notes))
				for _, n := range notes {
					text, err := d.Normalize(d.Chapters[n.Chapter-1].Range)
					check(t, err)
					quote, err := ingest.Normalize(n.Quote)
					check(t, err)
					start := strings.Index(text.Value, quote.Value)
					got, err := text.Original(ingest.Range{Start: start, End: start + len(quote.Value)})
					check(t, err)
					if got.Start != n.Start || got.End != n.End {
						t.Errorf("%q: got %v", n.Quote, got)
					}
				}
			}
		})
	}
}

func TestRoundTrip(t *testing.T) {
	const raw = "“Ma\u0301ra”\r\n\t  said,\u00a0‘don’t—wait…’"
	src := "\ufeffVolume I\r\nChapter 1. A\r\nignored\r\nChapter 1. A\r\n  " + raw + "\r\nVolume II\rChapter I\rEnd"
	d, err := ingest.Paste(src)
	check(t, err)
	if len(d.Volumes) != 2 || len(d.Chapters) != 3 || d.Chapters[1].End != strings.Index(src, "Volume II") || d.Chapters[2].Volume != 2 {
		t.Fatal(d.Chapters)
	}
	text, err := d.Normalize(d.Chapters[1].Range)
	check(t, err)
	want := `"Mára" said, 'don't-wait...'`
	if !strings.HasSuffix(text.Value, want) {
		t.Fatal(text.Value)
	}
	end := len(text.Value)
	r, err := text.Original(ingest.Range{Start: end - len(want), End: end})
	check(t, err)
	original, err := d.Excerpt(r)
	check(t, err)
	if original != raw {
		t.Fatalf("%q", original)
	}
	for _, invalid := range []ingest.Range{{Start: -1, End: 1}, {Start: end, End: end}, {End: end + 1}, {End: strings.Index(text.Value, "á") + 1}, {End: end - 2}} {
		if _, err := text.Original(invalid); !errors.Is(err, ingest.ErrRange) {
			t.Errorf("accepted %v", invalid)
		}
	}
	if _, err := d.Excerpt(ingest.Range{Start: r.Start + 1, End: r.End}); !errors.Is(err, ingest.ErrRange) {
		t.Fatal("split source rune")
	}
}

func TestPublisherMaterial(t *testing.T) {
	const body = "Chapter I. Start\r\nmessage\r\nChapter II. End\r\nend\r\n"
	src := "\ufeffTitle\n*** START OF THE PROJECT GUTENBERG EBOOK TITLE ***\r\nContents\n Chapter I. Start\n Chapter II. End\nTitle\n" + body + "*** END OF THE PROJECT GUTENBERG EBOOK TITLE ***\nLicence"
	d, err := ingest.Paste(src)
	check(t, err)
	direct, err := ingest.Paste(strings.Replace(src, "\nTitle\n"+body, "\n"+body, 1))
	check(t, err)
	if len(direct.Chapters) != 2 {
		t.Fatal("duplicate headings from contents")
	}
	got, err := d.Excerpt(d.Body)
	check(t, err)
	if got != body || len(d.Chapters) != 2 {
		t.Fatalf("body %q, chapters %v", got, d.Chapters)
	}
	if _, err := d.Excerpt(ingest.Range{Start: 0, End: len(src)}); !errors.Is(err, ingest.ErrRange) {
		t.Fatal("publisher text accessible")
	}
}

func TestInvalidAndFallback(t *testing.T) {
	for src, want := range map[string]error{"": ingest.ErrEmpty, "\ufeff  ": ingest.ErrEmpty, "\xff": ingest.ErrUTF8, "*** START OF THE PROJECT GUTENBERG EBOOK X ***\nbody": ingest.ErrMarkers} {
		if _, err := ingest.Parse([]byte(src)); !errors.Is(err, want) {
			t.Errorf("got %v, want %v", err, want)
		}
	}
	src := strings.Repeat("é", 70000) + "\nChapter two is mentioned here."
	d, err := ingest.Paste(src)
	check(t, err)
	if len(d.Chapters) != 1 || !d.Chapters[0].Uncertain || d.Chapters[0].End != len(src) {
		t.Fatal(d.Chapters)
	}
}

func TestPersistedIndexPermissions(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	s, err := store.Open(ctx, dir)
	check(t, err)
	defer s.Close()
	src := []byte("Volume I\r\nChapter 1\r\nOne\r\nVolume II\nTwo")
	w, err := s.CreateWork(ctx, "alice", "private", src)
	check(t, err)
	d, err := s.IndexWork(ctx, "alice", w.ID)
	check(t, err)
	again, err := s.IndexWork(ctx, "alice", w.ID)
	check(t, err)
	if !reflect.DeepEqual(d, again) || len(d.Chapters) != 2 || !d.Chapters[1].Uncertain {
		t.Fatal(d.Chapters)
	}
	shared, err := s.CreatePublicEdition(ctx, "alice", "public", src)
	check(t, err)
	_, err = s.IndexWork(ctx, "alice", shared.ID)
	check(t, err)
	check(t, s.Close())
	s, err = store.Open(ctx, dir)
	check(t, err)
	defer s.Close()
	for _, key := range []string{w.ID, shared.ID} {
		if _, err := s.IndexWork(ctx, "bob", key); !errors.Is(err, store.ErrNotFound) {
			t.Fatal(err)
		}
	}
	if _, err := s.Document(ctx, "bob", w.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.Chapters(ctx, "bob", w.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	got, err := s.Chapters(ctx, "bob", shared.ID)
	check(t, err)
	if !slices.Equal(got, d.Chapters) {
		t.Fatal(got)
	}
	got, err = s.Chapters(ctx, "alice", w.ID)
	check(t, err)
	if !slices.Equal(got, d.Chapters) {
		t.Fatal(got)
	}
}

func TestContentsPreservesNarrative(t *testing.T) {
	const toc = "Contents\nChapter I\nChapter II\n"
	const chapters = "Chapter I\nHere\nChapter II\nThere"
	for _, preface := range []string{"Prologue\nMina ran away.\n", "An unexpected beginning.\r\n", ""} {
		src := toc + preface + chapters
		d, err := ingest.Paste(src)
		check(t, err)
		got, err := d.Excerpt(d.Body)
		check(t, err)
		if got != preface+chapters || len(d.Chapters) != 2 || d.Chapters[0].Start != len(toc+preface) {
			t.Fatalf("got body %q and chapters %v", got, d.Chapters)
		}
	}
}

func TestMultiSegmentRune(t *testing.T) {
	for _, prefix := range []string{"", "A "} {
		text, err := ingest.Normalize(prefix + "\u0f43")
		check(t, err)
		if text.Value != prefix+"\u0f42\u0fb7" {
			t.Fatal(text.Value)
		}
		start := len(prefix)
		got, err := text.Original(ingest.Range{Start: start, End: start + 6})
		check(t, err)
		if got.Start != start || got.End != start+3 {
			t.Fatal(got)
		}
		for _, part := range []ingest.Range{{Start: start, End: start + 3}, {Start: start + 3, End: start + 6}} {
			if _, err := text.Original(part); !errors.Is(err, ingest.ErrRange) {
				t.Fatalf("accepted partial rune %v", part)
			}
		}
	}
}

func TestGutenbergTitlePage(t *testing.T) {
	const front = `*** START OF THE PROJECT GUTENBERG EBOOK A STUDY IN SCARLET ***

A STUDY IN SCARLET

By A. Conan Doyle

CONTENTS

 A STUDY IN SCARLET.

 PART I.
 CHAPTER I. MR. SHERLOCK HOLMES.
 PART II. THE COUNTRY OF THE SAINTS
 CHAPTER I. ON THE GREAT ALKALI PLAIN.

A STUDY IN SCARLET.

`
	const chapters = "PART I.\nCHAPTER I.\nMR. SHERLOCK HOLMES.\nHere\nPART II.\nCHAPTER I.\nThere\n"
	const end = "*** END OF THE PROJECT GUTENBERG EBOOK A STUDY IN SCARLET ***"
	for _, prologue := range []string{"", "Prologue\nMina ran away.\n"} {
		body := prologue + chapters
		d, err := ingest.Paste(front + body + end)
		check(t, err)
		got, err := d.Excerpt(d.Body)
		check(t, err)
		if got != body || len(d.Volumes) != 2 || len(d.Chapters) != 2 {
			t.Fatalf("body %q, volumes %v chapters %v", got, d.Volumes, d.Chapters)
		}
	}
}

func TestStreamSafeExpansion(t *testing.T) {
	for _, n := range []int{33, 65} {
		raw := "A" + strings.Repeat("\u0301", n)
		text, err := ingest.Normalize(raw)
		check(t, err)
		got, err := text.Original(ingest.Range{End: len(text.Value)})
		check(t, err)
		if got.Start != 0 || got.End != len(raw) {
			t.Fatal(got)
		}
		for i := 1; i < len(text.Value); i++ {
			for _, part := range []ingest.Range{{End: i}, {Start: i, End: len(text.Value)}} {
				if _, err := text.Original(part); !errors.Is(err, ingest.ErrRange) {
					t.Fatalf("accepted partial expansion %v", part)
				}
			}
		}
	}
	// An explicit joiner in the source is still a real boundary.
	text, err := ingest.Normalize("A\u034fB")
	check(t, err)
	got, err := text.Original(ingest.Range{Start: 1, End: 3})
	check(t, err)
	if got.Start != 1 || got.End != 3 {
		t.Fatal(got)
	}
}
