package corpus

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"
)

func readJSON[T any](t *testing.T, path string) T {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// The parts of the Mahabharata are its eighteen books.
func partPattern(id string) string {
	if id == "mahabharata" {
		return "(?m)^[ \t]*BOOK "
	}
	return "(?m)^[ \t]*(PART|VOLUME) "
}

func TestEditions(t *testing.T) {
	books, err := Load(os.DirFS(".."))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range readJSON[[]Edition](t, "manifest.json") {
		if !e.Verified {
			continue
		}
		data := books[e.ID]
		if !utf8.Valid(data) || bytes.Contains(data, []byte("\r")) {
			t.Errorf("%s: require UTF-8 and LF", e.ID)
		}
		for pattern, want := range map[string][]int{"(?m)^[ \t]*(Chapter|CHAPTER) ": e.ChapterStarts, partPattern(e.ID): e.PartStarts} {
			var got []int
			for _, m := range regexp.MustCompile(pattern).FindAllIndex(data, -1) {
				got = append(got, m[0])
			}
			// Treasure Island's local text keeps its contents list, which
			// repeats the six part headings. The manifest records the body
			// copy, so compare the last len(want) heading positions.
			if e.ID == "treasure-island" && len(want) > 0 && len(got) == 2*len(want) {
				got = got[len(want):]
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s %s: got %v, want %v", e.ID, pattern, got, want)
			}
		}
		switch e.ID {
		case "the-bell-book":
			checkEvidence(t, data, e.ChapterStarts)
		case "a-study-in-scarlet":
			if len(e.PartStarts) != 2 || len(e.ChapterStarts) != 14 || bytes.Contains(bytes.ToUpper(data), []byte("GUTENBERG")) || bytes.Contains(data, []byte("CONTENTS")) {
				t.Error("expected two parts and fourteen chapters without publisher material")
			}
			if e.SourceURL == "" || e.DownloadURL == "" || e.LicenseURL == "" || e.SourceLicense == "" || !regexp.MustCompile("^[0-9a-f]{64}$").MatchString(e.SourceSHA256) {
				t.Error("incomplete source metadata")
			}
		case "alice", "sherlock-adventures", "frankenstein", "dracula", "monte-cristo",
			"pride-and-prejudice", "hamlet", "the-great-gatsby", "huckleberry-finn",
			"a-christmas-carol", "the-time-machine", "treasure-island",
			"meditations", "faraday-as-a-discoverer", "bhagavad-gita", "holy-bible", "mahabharata":
			wantChapters := map[string]int{
				"alice": 12, "sherlock-adventures": 12, "frankenstein": 24,
				"dracula": 27, "monte-cristo": 117,
				"pride-and-prejudice": 61, "hamlet": 0, "the-great-gatsby": 0,
				"huckleberry-finn": 86, "a-christmas-carol": 0,
				"the-time-machine": 0, "treasure-island": 0, "meditations": 0,
				"faraday-as-a-discoverer": 32, "bhagavad-gita": 18, "holy-bible": 0, "mahabharata": 2108,
			}[e.ID]
			if len(e.ChapterStarts) != wantChapters || bytes.Contains(bytes.ToUpper(data), []byte("GUTENBERG")) || bytes.Contains(data, []byte("Project Gutenberg eBook")) {
				t.Errorf("expected %d chapters without publisher material", wantChapters)
			}
			if e.ID == "mahabharata" && (len(e.PartStarts) != 18 || len(e.FurtherSources) != 3) {
				t.Error("expected eighteen books from four volumes")
			}
			if e.ID == "monte-cristo" && len(e.PartStarts) != 5 {
				t.Error("expected five volumes")
			}
			if e.SourceURL == "" || e.DownloadURL == "" || e.LicenseURL == "" || e.SourceLicense == "" || !regexp.MustCompile("^[0-9a-f]{64}$").MatchString(e.SourceSHA256) {
				t.Error("incomplete source metadata")
			}
		}
	}
	for _, id := range []string{"the-bell-book", "a-study-in-scarlet", "alice", "sherlock-adventures", "frankenstein", "dracula", "monte-cristo"} {
		if len(books[id]) == 0 {
			t.Errorf("missing %s", id)
		}
	}
}

func checkEvidence(t *testing.T, data []byte, starts []int) {
	t.Helper()
	type note struct {
		Kind, Quote, Expect string
		Chapter, Start, End int
		Reveal              int `json:"reveal_chapter"`
	}
	if len(starts) != 4 {
		t.Fatal("expected four chapters")
	}
	counts := make(map[string]int)
	for _, n := range readJSON[[]note](t, "../testdata/stories/the-bell-book.json") {
		counts[n.Kind]++
		if n.Quote == "" || n.Expect == "" || n.Chapter < 1 || n.Reveal < n.Chapter || n.Reveal > len(starts) {
			t.Fatalf("invalid evidence: %+v", n)
		}
		end := len(data)
		if n.Chapter < len(starts) {
			end = starts[n.Chapter]
		}
		if n.Start < starts[n.Chapter-1] || n.End > end || n.End <= n.Start || string(data[n.Start:n.End]) != n.Quote {
			t.Errorf("bad byte range: %+v", n)
		}
		if n.Kind == "ambiguous" && bytes.Count(data, []byte(n.Quote)) != 2 {
			t.Error("expected two matches")
		}
	}
	for kind, want := range map[string]int{"alias": 1, "ambiguous": 2, "mention": 1, "record": 1, "flashback": 1, "contradiction": 1, "identity": 1} {
		if counts[kind] != want {
			t.Errorf("expected %d %s annotations", want, kind)
		}
	}
	if bytes.Contains(data[:starts[3]], []byte("Lúcia Vale")) {
		t.Error("identity leaked before chapter four")
	}
}

func TestDistribution(t *testing.T) {
	entries := readJSON[[]Edition](t, "manifest.json")
	for i := range entries {
		entries[i].Verified = false
	}
	root := fstest.MapFS{}
	load := func() (map[string][]byte, error) {
		b, err := json.Marshal(entries)
		if err != nil {
			t.Fatal(err)
		}
		root["corpus/manifest.json"] = &fstest.MapFile{Data: b}
		return Load(root)
	}
	if books, err := load(); err != nil || len(books) != 0 {
		t.Fatal("unverified editions must be skipped before reading files")
	}
	entries[0].Verified = true
	root[entries[0].Path] = &fstest.MapFile{Data: []byte("changed")}
	books, err := load()
	if len(books) != 0 || err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") || !strings.Contains(err.Error(), entries[0].Path) {
		t.Fatalf("expected named checksum error, got %v", err)
	}
}
