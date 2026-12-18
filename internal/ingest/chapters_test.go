package ingest_test

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/corpus"
	"github.com/nrynss/sagabreaker/internal/ingest"
)

// chapters_pinned.json holds every manifest edition's body, volumes (range and
// title) and chapters: first captured before the Bible rule (T9.13), refreshed
// for the five editions T9.19 re-split and for the three contents-headed
// editions T9.31 (#148) corrected. Any other change is a regression.
func TestEditionsSegmentationPinned(t *testing.T) {
	books, err := corpus.Load(os.DirFS("../.."))
	check(t, err)
	raw, err := os.ReadFile("testdata/chapters_pinned.json")
	check(t, err)
	var golden map[string]struct {
		Body     [2]int
		Volumes  [][3]any // start, end, title
		Chapters [][5]any // start, end, volume, uncertain, title
	}
	check(t, json.Unmarshal(raw, &golden))
	if len(golden) != 19 {
		t.Fatalf("golden covers %d editions", len(golden))
	}
	for id, want := range golden {
		d, err := ingest.Parse(books[id])
		check(t, err)
		if [2]int{d.Body.Start, d.Body.End} != want.Body || len(d.Volumes) != len(want.Volumes) || len(d.Chapters) != len(want.Chapters) {
			t.Errorf("%s: body %v volumes %d chapters %d", id, d.Body, len(d.Volumes), len(d.Chapters))
			continue
		}
		for i, v := range d.Volumes {
			w := want.Volumes[i]
			if float64(v.Start) != w[0] || float64(v.End) != w[1] || v.Title != w[2] {
				t.Errorf("%s volume %d: %+v, want %v", id, i+1, v, w)
				break
			}
		}
		for i, c := range d.Chapters {
			w := want.Chapters[i]
			if float64(c.Start) != w[0] || float64(c.End) != w[1] || float64(c.Volume) != w[2] || c.Uncertain != w[3] || c.Title != w[4] {
				t.Errorf("%s chapter %d: %+v, want %v", id, i+1, c, w)
				break
			}
		}
	}
}

func TestBibleHasSixtySixBooks(t *testing.T) {
	books, err := corpus.Load(os.DirFS("../.."))
	check(t, err)
	source := string(books["holy-bible"])
	d, err := ingest.Parse(books["holy-bible"])
	check(t, err)
	if len(d.Chapters) != 66 || len(d.Volumes) != 1 {
		t.Fatalf("%d chapters, %d volumes", len(d.Chapters), len(d.Volumes))
	}
	for i, c := range d.Chapters {
		if c.Uncertain || c.Ordinal != i+1 || c.Start >= c.End || (i > 0 && c.Start != d.Chapters[i-1].End) {
			t.Fatalf("chapter %d: %+v", i+1, c)
		}
		// Each chapter begins with its title line and then its own text, not
		// the contents list.
		if !strings.HasPrefix(source[c.Start:], c.Title+"\n") || !strings.Contains(source[c.Start:min(c.End, c.Start+400)], "1:1 ") {
			t.Fatalf("chapter %d %q does not start at its heading", i+1, c.Title)
		}
	}
	// The contents list and the opening testament title are not chapters or
	// narrative: the body begins at Genesis.
	if source[d.Body.Start:d.Body.Start+len("The First Book of Moses")] != "The First Book of Moses" || d.Body.End != len(source) || d.Chapters[len(d.Chapters)-1].End != d.Body.End {
		t.Fatalf("body %v", d.Body)
	}
	titles := func(i ...int) []string {
		var s []string
		for _, n := range i {
			s = append(s, d.Chapters[n-1].Title)
		}
		return s
	}
	want := []string{"The First Book of Moses: Called Genesis", "The First Book of Samuel", "Ecclesiastes", "The Gospel According to Saint Matthew", "The Revelation of Saint John the Divine"}
	if got := titles(1, 9, 21, 40, 66); !slices.Equal(got, want) {
		t.Fatalf("titles %q", got)
	}
}

func TestBookRuleStaysNarrow(t *testing.T) {
	// A prose list of lines with no verses must not turn into chapters, and
	// ordinary numbered headings are untouched.
	var list strings.Builder
	for i := 0; i < 30; i++ {
		list.WriteString("A title line number " + string(rune('A'+i%26)) + "\n")
	}
	d, err := ingest.Paste(list.String() + "\n\n\n\n" + strings.Repeat("Some prose.\n", 5))
	check(t, err)
	if len(d.Chapters) != 1 || d.Chapters[0].Title != "Full text" {
		t.Fatalf("%+v", d.Chapters)
	}
}
