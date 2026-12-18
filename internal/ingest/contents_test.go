package ingest_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/corpus"
	"github.com/nrynss/sagabreaker/internal/ingest"
)

// contentsLeader matches a dotted leader ending in a page number, as in
// Treasure Island's contents list.
var contentsLeader = regexp.MustCompile(`(?:\.\s*){3,}[0-9]+\s*$`)

// contentsTitle matches a chapter title that is only a heading label: one of
// the general grammar's words or a bare numeral.
var contentsTitle = regexp.MustCompile(`(?i)^(?:chapter|part|volume|book|stave|act|scene)\b|^(?:[ivxlcdm]+|[0-9]+)\.?$`)

// contentsEntryLine matches a numbered contents entry such as
// "I.  THE OLD SEA-DOG".
var contentsEntryLine = regexp.MustCompile(`^(?:[ivxlcdm]+|[0-9]+)\.[ \t]+\S`)

// contentsChapter is a net for a chapter that is really a contents entry: it
// is short (under 1 KB), no line of running prose is longer than 60
// characters, and either its title is a bare heading label or it carries a
// dotted leader with a page number. It is a heuristic, not a proof: it is
// checked against the pinned corpus, never used by the parser. A unique-titled
// entry is caught by the title clause; the leader clause catches entries with
// an ordinary title.
func contentsChapter(title, text string) bool {
	if len(text) >= 1024 {
		return false
	}
	longest, leader := 0, false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case contentsLeader.MatchString(line):
			leader = true
		case contentsEntryLine.MatchString(line):
		case len(line) > longest:
			longest = len(line)
		}
	}
	if longest > 60 {
		return false
	}
	return leader || contentsTitle.MatchString(title)
}

// TestContentsRunDropped: a contents list that the CONTENTS label rules do
// not catch (it follows a title page or dedication) is dropped when the same
// heading labels recur later, even though each entry carries a short title.
func TestContentsRunDropped(t *testing.T) {
	const src = "ADVENTURES OF SOMETHING\n\nCONTENTS.\n\n" +
		"CHAPTER I.\nFirst Things.\n\n" +
		"CHAPTER II.\nSecond Things.\n\n" +
		"CHAPTER III.\nThird Things.\n\n" +
		"CHAPTER IV.\nFourth Things.\n\n" +
		"ILLUSTRATIONS.\n\nA frontispiece\n\n\n\n" +
		"CHAPTER I.\n\nReal one starts here.\n\n" +
		"CHAPTER II.\n\nReal two.\n\n" +
		"CHAPTER III.\n\nReal three.\n\n" +
		"CHAPTER IV.\n\nReal four.\n"
	d, err := ingest.Paste(src)
	check(t, err)
	if len(d.Chapters) != 4 {
		t.Fatalf("chapters = %+v", d.Chapters)
	}
	first := strings.Index(src, "CHAPTER I.\n\nReal one")
	if d.Chapters[0].Start != first || d.Chapters[0].Title != "CHAPTER I." {
		t.Fatalf("chapter 1 = %+v, want start %d", d.Chapters[0], first)
	}
}

// TestContentsDottedLeaders: Treasure Island's contents list of dotted leader
// lines ("I.  THE OLD SEA-DOG . . . .  11") under repeated PART headings is a
// contents list, not twelve part headings. The part headings in the body stay
// volumes, and the bare roman numerals inside them become chapters.
func TestContentsDottedLeaders(t *testing.T) {
	const src = "TREASURE ISLAND\n\n     CONTENTS\n\n" +
		"     PART ONE\n     The Old Buccaneer\n\n" +
		"     I.  THE OLD SEA-DOG . . . .  11\n" +
		"     II.  BLACK DOG . . . . . . .  17\n\n" +
		"     PART TWO\n     The Sea Cook\n\n" +
		"     III.  I GO TO BRISTOL . . .  48\n" +
		"     IV.  THE VOYAGE . . . . . .  64\n\n" +
		"     PART THREE\n     My Shore Adventure\n\n" +
		"     V.  THE FIRST BLOW . . . .  87\n\n" +
		"     PART FOUR\n     The Stockade\n\n" +
		"     VI.  THE ATTACK . . . . .  125\n\n\n\n" +
		"TREASURE ISLAND\n\n" +
		"PART ONE--The Old Buccaneer\n\n\n\n" +
		"I\nThe Old Sea-dog\n\nSquire Trelawney asked me to write this down.\n\n" +
		"II\nBlack Dog\n\nIt was not very long after this that there occurred.\n\n" +
		"PART TWO--The Sea Cook\n\n\n\n" +
		"III\nI Go to Bristol\n\nI had crossed the ferry that evening.\n\n" +
		"IV\nThe Voyage\n\nWe were a week at sea before the trouble.\n\n" +
		"PART THREE--My Shore Adventure\n\n\n\n" +
		"V\nThe First Blow\n\nThe next moment he and the captain had dropped.\n\n" +
		"PART FOUR--The Stockade\n\n\n\n" +
		"VI\nThe Attack\n\nWe made our best speed across the strip of wood.\n"
	d, err := ingest.Paste(src)
	check(t, err)
	if len(d.Volumes) != 4 || len(d.Chapters) != 6 {
		t.Fatalf("%d volumes, %d chapters; volumes %+v chapters %+v", len(d.Volumes), len(d.Chapters), d.Volumes, d.Chapters)
	}
	if title := d.Volumes[0].Title; title != "PART ONE--The Old Buccaneer" {
		t.Fatalf("volume 1 = %q", title)
	}
	if d.Chapters[0].Title != "I. The Old Sea-dog" || d.Chapters[0].Volume != 1 || d.Chapters[5].Volume != 4 {
		t.Fatalf("chapters = %+v", d.Chapters)
	}
}

// TestContentsRunLongestMatch: when a contents list is printed twice, the
// longest repeating prefix is dropped first and the drop repeats, so only the
// body copy is left.
func TestContentsRunLongestMatch(t *testing.T) {
	var b strings.Builder
	for range 2 {
		for _, n := range []string{"I", "II", "III", "IV"} {
			b.WriteString("Chapter " + n + ".\nA short title.\n\n")
		}
	}
	for _, n := range []string{"I", "II", "III", "IV"} {
		b.WriteString("Chapter " + n + ".\n\nReal prose for chapter " + n + " runs on here.\n\n")
	}
	d, err := ingest.Paste(b.String())
	check(t, err)
	if len(d.Chapters) != 4 {
		t.Fatalf("chapters = %+v", d.Chapters)
	}
	if d.Chapters[0].Title != "Chapter I." || d.Chapters[0].Start != strings.LastIndex(b.String(), "Chapter I.") {
		t.Fatalf("chapter 1 = %+v", d.Chapters[0])
	}
}

// TestContentsRunNeedsARepeat: four headings with short lines between them are
// not a contents list unless the same labels appear again. A book that really
// opens with four short chapters keeps them.
func TestContentsRunNeedsARepeat(t *testing.T) {
	src := "CHAPTER I.\nOne.\n\nCHAPTER II.\nTwo.\n\nCHAPTER III.\nThree.\n\nCHAPTER IV.\nFour.\n\n" +
		strings.Repeat("Then the story went on for a while.\n", 10)
	d, err := ingest.Paste(src)
	check(t, err)
	if len(d.Chapters) != 4 {
		t.Fatalf("chapters = %+v", d.Chapters)
	}
}

// TestContentsRunNeedsShortGaps: a repeated heading sequence with real prose
// between the headings is a body with recurring part titles, not a contents
// list, so it is not dropped.
func TestContentsRunNeedsShortGaps(t *testing.T) {
	const prose = "The paragraph ran on for several lines of ordinary narrative.\n"
	src := "CHAPTER I.\n" + strings.Repeat(prose, 6) + "\nCHAPTER II.\n" + strings.Repeat(prose, 6)
	src += "\nCHAPTER III.\n" + strings.Repeat(prose, 6) + "\nCHAPTER IV.\n" + strings.Repeat(prose, 6)
	src += "\nCHAPTER I.\nBody one.\n\nCHAPTER II.\nBody two.\n\nCHAPTER III.\nBody three.\n\nCHAPTER IV.\nBody four.\n"
	d, err := ingest.Paste(src)
	check(t, err)
	if len(d.Chapters) != 8 {
		t.Fatalf("chapters = %+v", d.Chapters)
	}
}

// TestTreasureIslandPartsAreVolumes pins #148's Treasure Island split: the six
// PART headings are volumes, and the 34 bare roman-numeral chapter headings
// inside them are chapters (the source prints XXVII twice and never XVII, so
// the numerals are accepted with one break).
func TestTreasureIslandPartsAreVolumes(t *testing.T) {
	books, err := corpus.Load(os.DirFS("../.."))
	check(t, err)
	d, err := ingest.Parse(books["treasure-island"])
	check(t, err)
	if len(d.Volumes) != 6 || len(d.Chapters) != 34 {
		t.Fatalf("%d volumes, %d chapters", len(d.Volumes), len(d.Chapters))
	}
	wantVolumes := []string{"PART ONE--The Old Buccaneer", "PART TWO--The Sea-cook", "PART THREE--My Shore Adventure", "PART FOUR--The Stockade", "PART FIVE--My Sea Adventure", "PART SIX--Captain Silver"}
	wantPerVolume := []int{6, 6, 3, 6, 6, 7}
	per := make([]int, len(d.Volumes))
	for i, v := range d.Volumes {
		if v.Ordinal != i+1 || v.Title != wantVolumes[i] {
			t.Fatalf("volume %d = %+v", i+1, v)
		}
	}
	for i, c := range d.Chapters {
		if c.Ordinal != i+1 || c.Uncertain || c.Start >= c.End || c.Volume < 1 || c.Volume > len(d.Volumes) {
			t.Fatalf("chapter %d = %+v", i+1, c)
		}
		per[c.Volume-1]++
		if !strings.HasPrefix(c.Title, "I") && !strings.HasPrefix(c.Title, "V") && !strings.HasPrefix(c.Title, "X") {
			t.Fatalf("chapter %d title %q", i+1, c.Title)
		}
	}
	for i := range per {
		if per[i] != wantPerVolume[i] {
			t.Fatalf("volume %d has %d chapters, want %d", i+1, per[i], wantPerVolume[i])
		}
	}
}

// TestNoChapterIsAContentsEntry asserts #148 over all nineteen editions: no
// chapter may be a table-of-contents entry. The contentsChapter net documents
// what it flags: a short chapter with no line of running prose over 60
// characters whose title is a bare heading label, or that carries a dotted
// leader. It catches repeated entries with an ordinary title as well as
// unique-titled ones.
func TestNoChapterIsAContentsEntry(t *testing.T) {
	books, err := corpus.Load(os.DirFS("../.."))
	check(t, err)
	for id, source := range books {
		d, err := ingest.Parse(source)
		check(t, err)
		for i, c := range d.Chapters {
			if text := string(source[c.Start:c.End]); contentsChapter(c.Title, text) {
				t.Errorf("%s chapter %d %q is a contents entry (%d bytes)", id, i+1, c.Title, c.End-c.Start)
			}
		}
	}
}

// TestContentsChapterNet exercises the net, including a unique-titled
// contents entry that no repeat check would catch.
func TestContentsChapterNet(t *testing.T) {
	for _, tc := range []struct {
		name, title, text string
		want              bool
	}{
		{"unique titled entry", "CHAPTER XLIV.", "CHAPTER XLIV.\nA unique contents title.\n", true},
		{"dotted leader", "Full text", "PART ONE\nThe Old Buccaneer\nI.  THE OLD SEA-DOG . . . .  11\n", true},
		{"real prose chapter", "CHAPTER I.", "CHAPTER I.\n" + strings.Repeat("The story ran on in ordinary prose for a while. ", 4), false},
		{"short real chapter", "Chapter 1. The bell book", "Chapter 1. The bell book\n" + strings.Repeat("Mina opened the ferry office. ", 6), false},
		{"long contents-titled chapter", "CHAPTER I.", "CHAPTER I.\n" + strings.Repeat("Prose.\n", 300), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := contentsChapter(tc.title, tc.text); got != tc.want {
				t.Fatalf("contentsChapter(%q) = %v, want %v", tc.title, got, tc.want)
			}
		})
	}
}

// TestContentsEditionsSplit pins the three editions #148 re-split. The counts
// are the parse's own, not the issue's approximations: Faraday as a Discoverer
// has sixteen chapters (the issue said about seventeen; its contents lists a
// Preface and Chapters 1 to 16).
//
// The body is deliberately not trimmed: Faraday's Preface is authorial and
// must stay readable, so Body still starts at 0 and the preface sits in
// volume 1's preamble before chapter 1 (the reader attaches a volume preamble
// to the chapter that follows it). The chapters are certain all the same,
// because the consumed CONTENTS label no longer marks them.
func TestContentsEditionsSplit(t *testing.T) {
	books, err := corpus.Load(os.DirFS("../.."))
	check(t, err)
	for id, want := range map[string]struct{ volumes, chapters int }{
		"huckleberry-finn":        {1, 43},
		"faraday-as-a-discoverer": {1, 16},
		"treasure-island":         {6, 34},
	} {
		t.Run(id, func(t *testing.T) {
			source := books[id]
			d, err := ingest.Parse(source)
			check(t, err)
			if len(d.Volumes) != want.volumes || len(d.Chapters) != want.chapters {
				t.Fatalf("%d volumes, %d chapters; want %d, %d", len(d.Volumes), len(d.Chapters), want.volumes, want.chapters)
			}
			if d.Body.Start != 0 || d.Body.End != len(source) {
				t.Fatalf("body %v of %d bytes: whole-book reading must keep the front matter", d.Body, len(source))
			}
			for i, c := range d.Chapters {
				if c.Ordinal != i+1 || c.Uncertain || c.Start >= c.End {
					t.Fatalf("chapter %d = %+v", i+1, c)
				}
			}
			// A spoiler limit at chapter 2 is the check scope and evidence
			// make: both refuse a limit through an uncertain chapter.
			if d.Chapters[1].Uncertain {
				t.Fatal("a limit at chapter 2 would be refused")
			}
			if d.Chapters[0].Start <= d.Body.Start {
				t.Fatalf("chapter 1 starts at %d, inside the contents prefix", d.Chapters[0].Start)
			}
			last := d.Chapters[len(d.Chapters)-1]
			if last.End != d.Body.End {
				t.Fatalf("last chapter ends %d, body %d", last.End, d.Body.End)
			}
		})
	}
	// Faraday's Preface stays in the body before chapter 1.
	d, err := ingest.Parse(books["faraday-as-a-discoverer"])
	check(t, err)
	if preamble := string(books["faraday-as-a-discoverer"][d.Body.Start:d.Chapters[0].Start]); !strings.Contains(preamble, "Preface to the fifth edition.") {
		t.Fatal("Faraday's Preface is not in the volume-1 preamble")
	}
}
