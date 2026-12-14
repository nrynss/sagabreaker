package ingest

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/corpus"
)

// wrappedBook is hard-wrapped prose with one double blank line half way in:
// the shape that once made bookSections treat every line before the gap as a
// book title and then scan the rest of the text for each of them.
func wrappedBook(size int) string {
	var b strings.Builder
	gap := false
	for i := 0; b.Len() < size; i++ {
		if !gap && b.Len() >= size/2 {
			b.WriteString("\n\n\n")
			gap = true
		}
		fmt.Fprintf(&b, "Line %d of a long hard wrapped story goes here.\n", i)
	}
	return b.String()
}

// The work done is counted in lines examined, never timed, so the checks hold
// on a slow or busy machine.
func TestBookSectionsStopsAtTheListCap(t *testing.T) {
	d, err := Paste(wrappedBook(1 << 20))
	noError(t, err)
	var steps int
	if got := d.bookSectionsCounting(&steps); got != nil {
		t.Fatalf("%d sections", len(got))
	}
	// Past the cap the scan stops: the cost does not depend on the text.
	if steps > maxBookList+10 {
		t.Fatalf("examined %d lines of a rejected list", steps)
	}
}

func TestBookSectionsMatchingIsLinear(t *testing.T) {
	// A plausible list (30 titles, no verses) followed by a long body in which
	// none of the titles occurs: every entry used to scan the whole body.
	var b strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&b, "Title number %c%d\n", 'A'+i%26, i)
	}
	b.WriteString("\n\n")
	body := 20000
	for i := 0; i < body; i++ {
		fmt.Fprintf(&b, "Ordinary prose line %d.\n", i)
	}
	d, err := Paste(b.String())
	noError(t, err)
	var steps int
	if got := d.bookSectionsCounting(&steps); got != nil {
		t.Fatalf("%d sections", len(got))
	}
	if lines := body + 32; steps > 3*lines {
		t.Fatalf("examined %d lines for %d: not linear", steps, lines)
	}
}

func TestBookSectionsOnTheBibleIsLinear(t *testing.T) {
	books, err := corpus.Load(os.DirFS("../.."))
	noError(t, err)
	d := bibleBeforeSegmenting(t, books["holy-bible"])
	var steps int
	if got := d.bookSectionsCounting(&steps); len(got) != 66 {
		t.Fatalf("%d books", len(got))
	}
	lines := strings.Count(string(books["holy-bible"]), "\n")
	if steps > 4*lines {
		t.Fatalf("examined %d lines of %d", steps, lines)
	}
}

func BenchmarkBookSectionsWrapped5MiB(b *testing.B) {
	d, err := Paste(wrappedBook(5 << 20))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if d.bookSections() != nil {
			b.Fatal("matched")
		}
	}
}

func BenchmarkBookSectionsBible(b *testing.B) {
	books, err := corpus.Load(os.DirFS("../.."))
	if err != nil {
		b.Fatal(err)
	}
	d := bibleBeforeSegmenting(b, books["holy-bible"])
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if len(d.bookSections()) != 66 {
			b.Fatal("not 66")
		}
	}
}

func noError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// bibleBeforeSegmenting returns the Bible with the whole text as its body, as
// it stands when segmentation begins: Parse moves the body start to Genesis
// once the rule has matched.
func bibleBeforeSegmenting(tb testing.TB, raw []byte) *Document {
	tb.Helper()
	d, err := Parse(raw)
	if err != nil {
		tb.Fatal(err)
	}
	return &Document{source: d.source, Body: Range{Start: 0, End: d.Body.End}}
}

// Uploads shaped to be almost a table of books must not cost memory in
// proportion to their line count, or rescan blank runs.
func TestBookSectionsMemoryIsBounded(t *testing.T) {
	const size = 2 << 20
	var titles strings.Builder
	for i := 0; i < 26; i++ {
		fmt.Fprintf(&titles, "%c\n", 'a'+i)
	}
	for name, text := range map[string]string{
		"short title block, blank lines": "Title\nAuthor\n\n\n" + strings.Repeat("\n", size) + "end",
		"listed title repeated":          titles.String() + "\n\n" + strings.Repeat("a\n", size/2),
		"list, unlisted short lines":     titles.String() + "\n\n" + strings.Repeat("!\n", size/2),
		"colon titles, blank runs":       titles.String() + "x:\n\n\n" + strings.Repeat("x:\n", 9) + strings.Repeat("\n", size),
	} {
		t.Run(name, func(t *testing.T) {
			d := &Document{source: text, Body: Range{0, len(text)}}
			steps := 0
			r := testing.Benchmark(func(b *testing.B) {
				b.ReportAllocs()
				for range b.N {
					steps = 0
					if d.bookSectionsCounting(&steps) != nil {
						b.Fatal("sections found")
					}
				}
			})
			if r.AllocedBytesPerOp() > 4<<20 {
				t.Errorf("allocated %d bytes", r.AllocedBytesPerOp())
			}
			if n := strings.Count(text, "\n") + 1; steps > 3*n {
				t.Errorf("examined %d lines of %d", steps, n)
			}
		})
	}
}
