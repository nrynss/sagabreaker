package ingest_test

import (
	"os"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/corpus"
	"github.com/nrynss/sagabreaker/internal/ingest"
)

// TestSectionHeadingStyles covers each heading style T9.19 added: a stave, an
// act with scenes inside it, "THE FIRST BOOK", and a bare numeral line.
func TestSectionHeadingStyles(t *testing.T) {
	for _, tc := range []struct {
		name     string
		src      string
		volumes  int
		chapters []string
	}{
		{
			// The stave heading carries its title on the same line.
			name:     "stave",
			src:      "Preface.\n\nSTAVE I: Marley's Ghost\n\nOne.\n\nSTAVE II: The First of the Three Spirits\n\nTwo.\n",
			volumes:  1,
			chapters: []string{"STAVE I: Marley's Ghost", "STAVE II: The First of the Three Spirits"},
		},
		{
			// An act opens a volume; each scene inside it is a chapter.
			name:     "act and scene",
			src:      "Front matter.\n\nACT I\n\nSCENE I. A platform before the Castle.\n\nEnter Francisco.\n\nSCENE II. A room of state.\n\nEnter the King.\n\nACT II\n\nSCENE I. Another room.\n\nEnter Hamlet.\n",
			volumes:  2,
			chapters: []string{"SCENE I. A platform before the Castle.", "SCENE II. A room of state.", "SCENE I. Another room."},
		},
		{
			// The book heading is a chapter, not a volume, and the roman
			// numeral paragraphs inside a book are not headings.
			name:     "book",
			src:      "Introduction.\n\nTHE FIRST BOOK\n\nI. Of my grandfather I learned to be gentle.\n\nII. Of him that brought me up.\n\nTHE SECOND BOOK\n\nI. Of the gods.\n",
			volumes:  1,
			chapters: []string{"THE FIRST BOOK", "THE SECOND BOOK"},
		},
		{
			// A bare numeral followed by one short title line, as The Time
			// Machine writes it.
			name:     "numerals with titles",
			src:      "Contents.\n\n I Introduction\n II The Machine\n\n I.\n Introduction\n\nOne.\n\n II.\n The Machine\n\nTwo.\n",
			volumes:  1,
			chapters: []string{"I. Introduction", "II. The Machine"},
		},
		{
			name:     "arabic numerals",
			src:      "1.\n\nOne.\n\n2.\n\nTwo.\n\n3.\n\nThree.\n",
			volumes:  1,
			chapters: []string{"1.", "2.", "3."},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := ingest.Paste(tc.src)
			check(t, err)
			if len(d.Volumes) != tc.volumes || len(d.Chapters) != len(tc.chapters) {
				t.Fatalf("%d volumes, %d chapters; want %d, %d", len(d.Volumes), len(d.Chapters), tc.volumes, len(tc.chapters))
			}
			for i, c := range d.Chapters {
				if c.Title != tc.chapters[i] || c.Ordinal != i+1 || c.Uncertain {
					t.Errorf("chapter %d = %+v", i+1, c)
				}
			}
		})
	}
}

// TestSectionHeadingsStayNarrow is the no-false-positive side: prose that
// starts with "Act", a number or a roman numeral is not a heading.
func TestSectionHeadingsStayNarrow(t *testing.T) {
	const src = "Act I was the best part of the evening.\n\n" +
		"Stave off the cold, he said.\n\n" +
		"2. Then the door opened.\n\n" +
		"IV. And then the door closed again.\n\n" +
		"He said, “I.”\n\n" +
		"1867.\n\n" +
		"II.\n\n" +
		"III.\n\n" +
		"THE FIRST BOOK of Moses: Called Genesis\n\n" +
		"SCENE. Elsinore.\n\n" +
		"i.\n\n" +
		"ii.\n"
	d, err := ingest.Paste(src)
	check(t, err)
	if len(d.Chapters) != 1 || d.Chapters[0].Title != "Full text" {
		t.Fatalf("chapters = %+v", d.Chapters)
	}
}

// TestSectionHeadingsNeedASequence checks the bare-numeral context rule: a
// lone numeral, a sequence that does not start at 1, and one with a gap are
// all rejected.
func TestSectionHeadingsNeedASequence(t *testing.T) {
	for _, src := range []string{
		"Text.\n\nI.\n\nMore text.\n",
		"Text.\n\nII.\n\nMore.\n\nIII.\n\nEven more.\n",
		"Text.\n\nI.\n\nMore.\n\nIII.\n\nEven more.\n",
		"Text.\n\nI.\n\nMore.\n\nII.\n\nEven more.\n\nII.\n\nLast.\n",
	} {
		d, err := ingest.Paste(src)
		check(t, err)
		if len(d.Chapters) != 1 || d.Chapters[0].Title != "Full text" {
			t.Errorf("%q: chapters = %+v", src, d.Chapters)
		}
	}
}

// TestSectionHeadingsDropRepeatedNumeralList: a blank-separated bare-numeral
// contents list repeats the body list. The first copy is dropped before the
// 1..N check, so the repeat does not defeat it.
func TestSectionHeadingsDropRepeatedNumeralList(t *testing.T) {
	const src = "CONTENTS\n\nI\n\nII\n\nIII\n\nI\n\nOne.\n\nII\n\nTwo.\n\nIII\n\nThree.\n"
	d, err := ingest.Paste(src)
	check(t, err)
	if len(d.Chapters) != 3 {
		t.Fatalf("chapters = %+v", d.Chapters)
	}
	want := strings.Index(src, "I\n\nOne.")
	if d.Chapters[0].Start != want || d.Chapters[0].Uncertain {
		t.Fatalf("chapter 1 = %+v, want start %d and certain", d.Chapters[0], want)
	}
}

// TestSectionHeadingsPartialContentsIsUncertain: a contents list that only
// partly matches leaves the heading sequence out of order. The chapters are
// still listed, but a limit through them is not trusted because a tail may be
// folded into the last one.
func TestSectionHeadingsPartialContentsIsUncertain(t *testing.T) {
	const src = "CONTENTS\n\nSTAVE I: One\n\nSTAVE II: Two\n\nSTAVE III: Three\n\nSTAVE I: One\n\nBody one.\n\nSTAVE II: Two\n\nBody two.\n"
	d, err := ingest.Paste(src)
	check(t, err)
	if len(d.Chapters) < 2 {
		t.Fatalf("chapters = %+v", d.Chapters)
	}
	for _, c := range d.Chapters {
		if !c.Uncertain {
			t.Fatalf("chapter %+v is trusted after a partial contents list", c)
		}
	}
}

// TestSectionEditionsSplit pins the five public editions T9.19 splits, and
// that their chapters are certain (so a spoiler limit can step through them).
func TestSectionEditionsSplit(t *testing.T) {
	books, err := corpus.Load(os.DirFS("../.."))
	check(t, err)
	want := map[string]struct{ volumes, chapters int }{
		"a-christmas-carol": {1, 5},
		"hamlet":            {5, 20},
		"meditations":       {1, 12},
		"the-great-gatsby":  {1, 9},
		"the-time-machine":  {1, 16},
	}
	for id, w := range want {
		t.Run(id, func(t *testing.T) {
			d, err := ingest.Parse(books[id])
			check(t, err)
			if len(d.Volumes) != w.volumes || len(d.Chapters) != w.chapters {
				t.Fatalf("%d volumes, %d chapters; want %d, %d", len(d.Volumes), len(d.Chapters), w.volumes, w.chapters)
			}
			for i, c := range d.Chapters {
				if c.Uncertain || c.Ordinal != i+1 || c.Start >= c.End {
					t.Fatalf("chapter %d = %+v", i+1, c)
				}
				if i > 0 && c.Volume == d.Chapters[i-1].Volume && c.Start != d.Chapters[i-1].End {
					t.Fatalf("chapter %d starts at %d, previous ended %d", i+1, c.Start, d.Chapters[i-1].End)
				}
			}
			if last := d.Chapters[len(d.Chapters)-1]; last.End != d.Body.End {
				t.Fatalf("last chapter ends %d, body %d", last.End, d.Body.End)
			}
		})
	}
}
