package e2e_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/tests/e2e"
)

type faultCase struct {
	label   string
	quote   string
	chapter int
	through int
	want    evidence.Status
}

func runFaultCases(t *testing.T, h *e2e.Harness, analysisID string, cases []faultCase) {
	t.Helper()
	for _, c := range cases {
		res, err := h.DB.VerifyEvidence(h.Context(), h.Owner, analysisID, c.through, evidence.Candidate{
			Quote: c.quote, Chapter: c.chapter,
		})
		if err != nil {
			t.Fatalf("%s: VerifyEvidence: %v", c.label, err)
		}
		if res.Status != c.want {
			t.Errorf("%s: status = %s, want %s", c.label, res.Status, c.want)
		}
		if c.want == evidence.Exact && res.Passage == nil {
			t.Errorf("%s: exact result without passage", c.label)
		}
		if c.want != evidence.Exact && res.Passage != nil {
			t.Errorf("%s: %s result must not carry a passage", c.label, res.Status)
		}
	}
}

func checkCounts(t *testing.T, h *e2e.Harness, analysisID string, through int, want evidence.Counts) {
	t.Helper()
	got, err := h.DB.EvidenceCounts(h.Context(), h.Owner, analysisID, through)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("store evidence counts through=%d: got %+v, want %+v", through, got, want)
	}
}

// TestEvidenceFaultInjectionBell drives the store's recorded
// evidence verification with exact, ambiguous (duplicated,
// unanchored), anchored, out-of-scope (late reveal) and invented
// quotes, and checks the counts the store records per limit.
func TestEvidenceFaultInjectionBell(t *testing.T) {
	text, err := e2e.LoadBellText()
	if err != nil {
		t.Fatal(err)
	}
	provider := e2e.NewFixtureProvider(e2e.BellBookSpec(text))
	h := newHarness(t, provider)
	book, err := h.Upload(text, 0)
	if err != nil {
		t.Fatal(err)
	}
	analysisID, err := h.CreateAnalysis(book.ID)
	if err != nil {
		t.Fatal(err)
	}
	sixQuote := "On the final crossing of the Heron, exactly six passengers came home."
	sevenQuote := "On the final crossing of the Heron, exactly seven passengers came home."
	identityQuote := "Wren nodded. “My name is Lúcia Vale. I was the one who helped you onto the Heron.”"
	cases := []faultCase{
		{"alias-exact-through1", "“Call me Wren,”", 1, 1, evidence.Exact},
		{"teo-mention-exact-through2", "“Teo is still in Reykjavík,”", 2, 2, evidence.Exact},
		{"mind-step-exact-through2", "“Mind the step.”", 0, 2, evidence.Exact},
		{"late-identity-hidden-through2", identityQuote, 0, 2, evidence.Rejected},
		{"mind-step-ambiguous-through3", "“Mind the step.”", 0, 3, evidence.Ambiguous},
		{"mind-step-anchored-ch3-through3", "“Mind the step.”", 3, 3, evidence.Exact},
		{"six-record-through3", sixQuote, 2, 3, evidence.Exact},
		{"seven-contradiction-through3", sevenQuote, 0, 3, evidence.Exact},
		{"late-identity-visible-through4", identityQuote, 4, 4, evidence.Exact},
		{"invented-absent-through4", "The purple ferry never left the harbour at midnight.", 0, 4, evidence.Rejected},
	}
	runFaultCases(t, h, analysisID, cases)
	checkCounts(t, h, analysisID, 1, evidence.Counts{Exact: 1})
	checkCounts(t, h, analysisID, 2, evidence.Counts{Exact: 2, Rejected: 1})
	checkCounts(t, h, analysisID, 3, evidence.Counts{Exact: 3, Ambiguous: 1})
	checkCounts(t, h, analysisID, 4, evidence.Counts{Exact: 1, Rejected: 1})
	if provider.Calls() != 0 {
		t.Fatalf("evidence verification dispatched %d provider calls, want 0", provider.Calls())
	}
}

// TestEvidenceFaultInjectionDense repeats the fault matrix on the
// generated dense-cast text (its own repeated warning and reveal).
func TestEvidenceFaultInjectionDense(t *testing.T) {
	spec := e2e.DenseStorySpec()
	provider := e2e.NewFixtureProvider(spec)
	h := newHarness(t, provider)
	book, err := h.Upload(spec.Text, 0)
	if err != nil {
		t.Fatal(err)
	}
	analysisID, err := h.CreateAnalysis(book.ID)
	if err != nil {
		t.Fatal(err)
	}
	cases := []faultCase{
		{"repeated-exact-through1", spec.RepeatedQuote, 0, 1, evidence.Exact},
		{"reveal-hidden-through3", "My name is Odette Marlowe. I was the one who carried the harbour map through the fire.", 0, 3, evidence.Rejected},
		{"repeated-ambiguous-through4", spec.RepeatedQuote, 0, 4, evidence.Ambiguous},
		{"repeated-anchored-ch4-through4", spec.RepeatedQuote, 4, 4, evidence.Exact},
		{"reveal-visible-through6", "My name is Odette Marlowe. I was the one who carried the harbour map through the fire.", 6, 6, evidence.Exact},
		{"invented-absent-through6", "The silver dragon landed on the harbour office roof.", 0, 6, evidence.Rejected},
	}
	runFaultCases(t, h, analysisID, cases)
	checkCounts(t, h, analysisID, 1, evidence.Counts{Exact: 1})
	checkCounts(t, h, analysisID, 3, evidence.Counts{Rejected: 1})
	checkCounts(t, h, analysisID, 4, evidence.Counts{Exact: 1, Ambiguous: 1})
	checkCounts(t, h, analysisID, 6, evidence.Counts{Exact: 1, Rejected: 1})
}

// TestBellAnnotationsResolveAtRevealChapter checks every checked-in
// Bell Book annotation against the production evidence resolver at
// its earliest supporting chapter, with the annotated byte range.
func TestBellAnnotationsResolveAtRevealChapter(t *testing.T) {
	text, err := e2e.LoadBellText()
	if err != nil {
		t.Fatal(err)
	}
	root, err := e2e.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "testdata", "stories", "the-bell-book.json"))
	if err != nil {
		t.Fatal(err)
	}
	var annotations []struct {
		Kind          string `json:"kind"`
		Chapter       int    `json:"chapter"`
		Start         int    `json:"start"`
		End           int    `json:"end"`
		Quote         string `json:"quote"`
		RevealChapter int    `json:"reveal_chapter"`
	}
	if err := json.Unmarshal(raw, &annotations); err != nil {
		t.Fatal(err)
	}
	if len(annotations) != 8 {
		t.Fatalf("annotations = %d, want 8", len(annotations))
	}
	doc, err := ingest.Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	for _, ann := range annotations {
		res, err := evidence.Resolve(doc, ann.RevealChapter, evidence.Candidate{
			Quote: ann.Quote, Chapter: ann.Chapter,
		})
		if err != nil {
			t.Fatalf("%s: %v", ann.Kind, err)
		}
		if res.Status != evidence.Exact || res.Passage == nil {
			t.Errorf("%s (ch%d): status %s, want exact at reveal chapter %d", ann.Kind, ann.Chapter, res.Status, ann.RevealChapter)
			continue
		}
		if res.Passage.Original.Start != ann.Start || res.Passage.Original.End != ann.End {
			t.Errorf("%s: passage range [%d,%d), want annotated [%d,%d)",
				ann.Kind, res.Passage.Original.Start, res.Passage.Original.End, ann.Start, ann.End)
		}
		if res.Passage.Chapter != ann.Chapter {
			t.Errorf("%s: passage chapter %d, want %d", ann.Kind, res.Passage.Chapter, ann.Chapter)
		}
	}
	// The duplicated warning is ambiguous without an anchor once
	// both occurrences are visible.
	res, err := evidence.Resolve(doc, 3, evidence.Candidate{Quote: "“Mind the step.”"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != evidence.Ambiguous {
		t.Errorf("unanchored duplicated warning through 3: %s, want ambiguous", res.Status)
	}
}

// TestDenseFixtureDeterministicAndGrounded pins the generated
// dense-cast fixture: byte-identical rebuilds, every spec quote a
// verbatim substring, and the planted repetitions/reveal counts.
func TestDenseFixtureDeterministicAndGrounded(t *testing.T) {
	a := e2e.DenseStorySpec()
	b := e2e.DenseStorySpec()
	if a.Text != b.Text {
		t.Fatal("dense text is not deterministic across builds")
	}
	if sha256.Sum256([]byte(a.Text)) != sha256.Sum256([]byte(b.Text)) {
		t.Fatal("dense text hash differs across builds")
	}
	if len(a.Persons) < 25 {
		t.Fatalf("dense persons = %d, want at least 25 named characters", len(a.Persons))
	}
	for _, p := range a.Persons {
		for _, name := range p.Names() {
			if !strings.Contains(a.Text, name) {
				t.Errorf("person %s name %q not in dense text", p.Key, name)
			}
		}
		for _, q := range []string{p.WholeFirstQuote, p.RestrictedFirstQuote} {
			if !strings.Contains(a.Text, q) {
				t.Errorf("person %s first quote not verbatim in text: %q", p.Key, q)
			}
		}
		for _, al := range append(append([]e2e.AliasSpec{}, p.WholeAliases...), p.RestrictedAliases...) {
			if !strings.Contains(a.Text, al.Quote) {
				t.Errorf("person %s alias quote not verbatim: %q", p.Key, al.Quote)
			}
		}
	}
	for _, beat := range a.Beats {
		if !strings.Contains(a.Text, beat.Quote) {
			t.Errorf("beat %s quote not verbatim", beat.Key)
		}
	}
	for _, th := range a.Threads {
		if !strings.Contains(a.Text, th.Quote) {
			t.Errorf("thread %s quote not verbatim", th.Key)
		}
	}
	for _, sc := range a.Scenes {
		if !strings.Contains(a.Text, sc.StartQuote) || !strings.Contains(a.Text, sc.EndQuote) {
			t.Errorf("scene quotes not verbatim: %q .. %q", sc.StartQuote, sc.EndQuote)
		}
	}
	if got := strings.Count(a.Text, a.RepeatedQuote); got != 2 {
		t.Errorf("repeated warning occurs %d times, want exactly 2", got)
	}
	if got := strings.Count(a.Text, a.RevealQuote); got != 1 {
		t.Errorf("reveal quote occurs %d times, want exactly 1", got)
	}
	for ch := 1; ch <= 6; ch++ {
		heading := fmt.Sprintf("Chapter %d.", ch)
		if !strings.Contains(a.Text, heading) {
			t.Errorf("missing %s heading", heading)
		}
	}
}

// TestScarletCrossVolumeEvidence verifies the documented
// cross-volume RACHE discovery against the ingested Scarlet
// fixture with the production evidence resolver (via the store's
// recorded verification), including volume membership of each
// passage and rejection of the Part II quote at a Part I limit.
func TestScarletCrossVolumeEvidence(t *testing.T) {
	text, err := e2e.LoadScarletText()
	if err != nil {
		t.Fatal(err)
	}
	provider := e2e.NewFixtureProvider()
	h := newHarness(t, provider)
	book, err := h.Upload(text, 0)
	if err != nil {
		t.Fatal(err)
	}
	analysisID, err := h.CreateAnalysis(book.ID)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := h.DB.Document(h.Context(), h.Owner, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Volumes) != 2 {
		t.Fatalf("scarlet volumes = %+v, want 2 (Part I / Part II)", doc.Volumes)
	}
	if len(doc.Chapters) != 14 {
		t.Fatalf("scarlet chapters = %d, want 14", len(doc.Chapters))
	}
	for _, q := range e2e.ScarletCrossVolumeQuotes() {
		res, err := h.DB.VerifyEvidence(h.Context(), h.Owner, analysisID, q.Through, evidence.Candidate{
			Quote: q.Quote, Chapter: q.ChapterHint,
		})
		if err != nil {
			t.Fatalf("%s: %v", q.Label, err)
		}
		if res.Status != evidence.Exact || res.Passage == nil {
			t.Fatalf("%s: status %s, want exact", q.Label, res.Status)
		}
		p := res.Passage
		if p.Chapter != q.ExpectChapter {
			t.Errorf("%s: passage chapter %d, want %d", q.Label, p.Chapter, q.ExpectChapter)
		}
		var chVolume int
		for _, ch := range doc.Chapters {
			if ch.Ordinal == q.ExpectChapter {
				chVolume = ch.Volume
			}
		}
		if chVolume != q.ExpectVolume {
			t.Errorf("%s: chapter volume %d, want %d", q.Label, chVolume, q.ExpectVolume)
		}
		vol := doc.Volumes[q.ExpectVolume-1]
		if p.Original.Start < vol.Range.Start || p.Original.End > vol.Range.End {
			t.Errorf("%s: passage [%d,%d) outside volume %d range [%d,%d)",
				q.Label, p.Original.Start, p.Original.End, q.ExpectVolume, vol.Range.Start, vol.Range.End)
		}
		if !strings.Contains(p.Highlight, "RACHE") {
			t.Errorf("%s: passage highlight does not contain RACHE: %q", q.Label, p.Highlight)
		}
		t.Logf("%s: chapter %d volume %d original [%d,%d) highlight %q",
			q.Label, p.Chapter, chVolume, p.Original.Start, p.Original.End, strings.TrimSpace(p.Highlight))
	}
	// At a Part I limit (through chapter 7) the Part II quote is
	// not visible and must be rejected, even with no hint.
	part2 := e2e.ScarletCrossVolumeQuotes()[1]
	res, err := h.DB.VerifyEvidence(h.Context(), h.Owner, analysisID, 7, evidence.Candidate{Quote: part2.Quote})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != evidence.Rejected {
		t.Fatalf("Part II quote at through=7: %s, want rejected", res.Status)
	}
	checkCounts(t, h, analysisID, 14, evidence.Counts{Exact: 2})
	checkCounts(t, h, analysisID, 7, evidence.Counts{Rejected: 1})
	if provider.Calls() != 0 {
		t.Fatalf("scarlet evidence checks dispatched %d provider calls, want 0", provider.Calls())
	}
}

// TestMarkerSweepCoversHeaders pins the sweep surface: a marker
// present only in a response header (serialized Headers, or the
// Location field) must be caught exactly like a body marker, and
// headers recorded by the harness are serialized with sorted keys.
// (The manually served, disconnected SSE stream is asserted to be
// recorded into the same list in TestFullReaderFlowBellBook.)
func TestMarkerSweepCoversHeaders(t *testing.T) {
	markers := []string{"Lúcia Vale"}
	clean := []e2e.RecordedResponse{{
		Method: "GET", Path: "/x", Status: 200, Body: "Mina opened the office.",
		Headers: "Content-Type: application/json",
	}}
	if err := e2e.CheckNoMarkers(clean, markers); err != nil {
		t.Fatalf("clean response flagged: %v", err)
	}
	for name, resp := range map[string]e2e.RecordedResponse{
		"body":     {Method: "GET", Path: "/x", Status: 200, Body: "My name is Lúcia Vale."},
		"headers":  {Method: "GET", Path: "/x", Status: 200, Body: "ok", Headers: "Location: /works/Lúcia Vale"},
		"location": {Method: "POST", Path: "/x", Status: 202, Body: "{}", Location: "/questions/Lúcia Vale"},
		"bareName": {Method: "GET", Path: "/x", Status: 200, Headers: "X-Note: Lúcia"},
	} {
		want := markers
		if name == "bareName" {
			want = []string{"Lúcia"}
		}
		if err := e2e.CheckNoMarkers([]e2e.RecordedResponse{resp}, want); err == nil {
			t.Errorf("%s-only marker was not caught", name)
		}
	}

	// Harness-recorded responses carry every header, serialized
	// with sorted keys.
	text, err := e2e.LoadBellText()
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, e2e.NewFixtureProvider(e2e.BellBookSpec(text)))
	book, err := h.Upload(text, 2)
	if err != nil {
		t.Fatal(err)
	}
	upload := h.RecordedSince(h.RecordedLen() - 1)
	if len(upload) != 1 || upload[0].Headers == "" {
		t.Fatalf("upload response not recorded with headers: %+v", upload)
	}
	var keys []string
	for _, line := range strings.Split(upload[0].Headers, "\n") {
		k, _, ok := strings.Cut(line, ": ")
		if !ok {
			t.Fatalf("serialized header line %q has no key separator", line)
		}
		keys = append(keys, k)
	}
	if !slices.IsSorted(keys) {
		t.Errorf("serialized header keys not sorted: %v (headers %q)", keys, upload[0].Headers)
	}
	for _, want := range []string{"Cache-Control:", "Content-Type:", "Set-Cookie:"} {
		if !strings.Contains(upload[0].Headers, want) {
			t.Errorf("recorded headers missing %q: %q", want, upload[0].Headers)
		}
	}
	if err := e2e.CheckNoMarkers(h.RecordedSince(0), e2e.BellBookSpec(text).FutureMarkers); err != nil {
		t.Fatal(err)
	}
	_ = book
}
