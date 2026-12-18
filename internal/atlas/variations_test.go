package atlas

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/analysis"
)

// detailRange reads the range the detail task text asks for.
func detailRange(t *testing.T, body []byte) (int, int) {
	t.Helper()
	m := regexp.MustCompile(`chapters (\d+)-(\d+) only`).FindSubmatch(body)
	if m == nil {
		t.Fatal("detail request has no range")
	}
	lo, _ := strconv.Atoi(string(m[1]))
	hi, _ := strconv.Atoi(string(m[2]))
	return lo, hi
}

// colonShapePart is the second failed Mahabharata reply shape (#150) for one
// part: the quote moved into before with a leading ':', naming a real sentence
// of the part's first chapter. The repair must verify it against the book.
func colonShapePart(t *testing.T, body []byte) string {
	t.Helper()
	lo, _ := detailRange(t, body)
	quotes := map[int]string{
		1: "At low tide, Mina opened the ferry office for the first time in eleven years.",
		2: "Wren lifted the book to the light.",
		3: "Eleven years earlier, Mina had been small enough to sit on the ferryman’s tool chest.",
		4: "Back in the office, Mina rubbed the token clean on her sleeve.",
	}
	return mustJSONDetail(t, candDetail{
		Beats: []candDetailBeat{{
			Key: "db" + strconv.Itoa(lo), Title: "Detail of chapter " + strconv.Itoa(lo), Kind: "discovery",
			Importance: "major", Chapter: lo, RevealChapter: lo, ChronologyChapter: 0,
			CharacterRefs: []string{}, ThreadRefs: []string{},
			Quote: ",", Before: `:"` + quotes[lo] + `"`,
		}},
		Events: []candDetailEvent{}, ThreadLinks: []candThreadLink{}, ThreadUpdates: []candThreadUpdate{},
	})
}

// bareSeparatorBeats is the first failed reply shape (#150) with the 41 items
// the Mahabharata reply returned: every quote and anchor is a bare comma.
func bareSeparatorBeats(t *testing.T) string {
	t.Helper()
	beats := make([]candDetailBeat, 41)
	for i := range beats {
		beats[i] = candDetailBeat{
			Key: "db" + strconv.Itoa(i+1), Title: "Beat " + strconv.Itoa(i+1), Kind: "discovery",
			Importance: "minor", Chapter: i%4 + 1, RevealChapter: i%4 + 1, ChronologyChapter: 0,
			CharacterRefs: []string{}, ThreadRefs: []string{},
			Quote: ",", Before: ",", After: ",",
		}
	}
	return mustJSONDetail(t, candDetail{
		Beats: beats, Events: []candDetailEvent{}, ThreadLinks: []candThreadLink{},
		ThreadUpdates: []candThreadUpdate{},
	})
}

// variationChainHandler serves the overview as splitHandler does and the
// detail as the 41-item bare-separator shape for the default request, then
// the ':'-prefixed shape (repaired only when it verifies) for a retry that
// restates the quote rule.
func variationChainHandler(t *testing.T) func(int, []byte) string {
	overview := splitHandler(t)
	return func(n int, body []byte) string {
		if !bytes.Contains(body, []byte("Extract finer story detail")) {
			return overview(n, body)
		}
		if bytes.Contains(body, []byte("Quote rule:")) {
			return colonShapePart(t, body)
		}
		return bareSeparatorBeats(t)
	}
}

func TestDetailPartVariationOrderOnRetry(t *testing.T) {
	ft := &fakeTransport{handler: variationChainHandler(t)}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 400})
	_, id, session := h.book(t, "reader", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "reader", id, session); err != nil {
		t.Fatal(err)
	}
	before := ft.count()
	res, err := h.svc.RunDetail(ctx, "reader", id, session, DetailRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Detail.Beats) != 2 {
		t.Fatalf("beats = %+v, want one repaired beat per part", res.Detail.Beats)
	}
	for _, b := range res.Detail.Beats {
		if b.Quote == "," || b.Quote == "" {
			t.Fatalf("beat was not repaired cleanly: %+v", b)
		}
	}
	var detailBodies []string
	for i := before; i < ft.count(); i++ {
		if body := ft.body(i); bytes.Contains([]byte(body), []byte("Extract finer story detail")) {
			detailBodies = append(detailBodies, body)
		}
	}
	if len(detailBodies) != 4 {
		t.Fatalf("detail calls = %d, want 2 parts x (default + one retry)", len(detailBodies))
	}
	for pair := 0; pair < len(detailBodies); pair += 2 {
		if strings.Contains(detailBodies[pair], "Quote rule:") {
			t.Fatalf("first attempt already restated the rule: %q", detailBodies[pair])
		}
		if !strings.Contains(detailBodies[pair+1], "Quote rule:") ||
			!strings.Contains(detailBodies[pair+1], "Return at most 20 new beats.") {
			t.Fatalf("retry is not the first variation: %q", detailBodies[pair+1])
		}
	}
	// The variation keys are committed: a repeat replays with no call.
	after := ft.count()
	if _, err := h.svc.RunDetail(ctx, "reader", id, session, DetailRequest{RangeLo: 1, RangeHi: 4}); err != nil {
		t.Fatal(err)
	}
	if ft.count() != after {
		t.Fatalf("repeat dispatched %d calls", ft.count()-after)
	}
}

func TestCommittedVariationReplaysForAnotherReader(t *testing.T) {
	ft := &fakeTransport{handler: variationChainHandler(t)}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 400})
	ctx := t.Context()
	workID, aliceAnalysis, aliceSession := h.book(t, "alice", bellSource(t))
	if _, err := h.db.PublishWork(ctx, "alice", workID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Run(ctx, "alice", aliceAnalysis, aliceSession); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunDetail(ctx, "alice", aliceAnalysis, aliceSession, DetailRequest{RangeLo: 1, RangeHi: 4}); err != nil {
		t.Fatal(err)
	}

	bobSession, err := h.db.CreateSession(ctx, "bob", workID)
	if err != nil {
		t.Fatal(err)
	}
	bobAnalysis, err := h.db.CreateAnalysis(ctx, "bob", workID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Run(ctx, "bob", bobAnalysis, bobSession); err != nil {
		t.Fatal(err)
	}
	before := ft.count()
	res, err := h.svc.RunDetail(ctx, "bob", bobAnalysis, bobSession, DetailRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != before {
		t.Fatalf("second reader dispatched %d calls instead of replaying", ft.count()-before)
	}
	if len(res.Detail.Beats) != 2 {
		t.Fatalf("second reader beats = %+v", res.Detail.Beats)
	}
	projections, err := h.db.StageProjections(ctx, "bob", bobAnalysis, BeatsPartStage, 0)
	if err != nil || len(projections) != 2 {
		t.Fatalf("second reader part projections = %d, %v; want 2", len(projections), err)
	}
}

func TestFailedVariationsStopRetriesUntilOperatorReset(t *testing.T) {
	ft := &fakeTransport{handler: func(n int, body []byte) string {
		if bytes.Contains(body, []byte("Extract finer story detail")) {
			return bareSeparatorBeats(t)
		}
		return splitHandler(t)(n, body)
	}}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 400})
	ctx := t.Context()
	workID, aliceAnalysis, aliceSession := h.book(t, "alice", bellSource(t))
	if _, err := h.db.PublishWork(ctx, "alice", workID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Run(ctx, "alice", aliceAnalysis, aliceSession); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunDetail(ctx, "alice", aliceAnalysis, aliceSession, DetailRequest{RangeLo: 1, RangeHi: 4}); err == nil ||
		!strings.Contains(err.Error(), "every beats request variation has failed") {
		t.Fatalf("exhausted chain err = %v", err)
	}

	bobSession, err := h.db.CreateSession(ctx, "bob", workID)
	if err != nil {
		t.Fatal(err)
	}
	bobAnalysis, err := h.db.CreateAnalysis(ctx, "bob", workID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Run(ctx, "bob", bobAnalysis, bobSession); err != nil {
		t.Fatal(err)
	}
	before := ft.count()
	if _, err := h.svc.RunDetail(ctx, "bob", bobAnalysis, bobSession, DetailRequest{RangeLo: 1, RangeHi: 4}); err == nil {
		t.Fatal("exhausted chain succeeded")
	}
	if ft.count() != before {
		t.Fatalf("exhausted chain dispatched %d calls", ft.count()-before)
	}

	// The documented operator step: advance the work's epoch. No stage row,
	// reply or charge is deleted, and the next reader retries the chain.
	if _, err := h.db.BumpPartVariationEpoch(ctx, "alice", workID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunDetail(ctx, "bob", bobAnalysis, bobSession, DetailRequest{RangeLo: 1, RangeHi: 4}); err == nil {
		t.Fatal("bare-separator retry succeeded")
	}
	if ft.count() == before {
		t.Fatal("operator reset did not clear the recorded failures")
	}
}

// The variation label and epoch stored on a row are context, not key input:
// two specs that differ only in Variation must share a cache key, while the
// request variations themselves still get distinct keys.
func TestVariationLabelDoesNotMoveStageKey(t *testing.T) {
	ft := &fakeTransport{handler: beatsPartHandler(t)}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 400})
	ctx := t.Context()
	_, id, session := h.book(t, "reader", bellSource(t))
	if _, err := h.svc.Run(ctx, "reader", id, session); err != nil {
		t.Fatal(err)
	}
	scope, err := h.db.Scope(ctx, "reader", session)
	if err != nil {
		t.Fatal(err)
	}
	spec := analysis.Spec{
		AnalysisID: id, Scope: scope, Stage: BeatsPartStage, StageVersion: BeatsPartVersion,
		PromptVersion: "prompt", Schema: BeatsSchema(), RangeLo: 1, RangeHi: 2,
		RegistryHash: "registry", Instructions: "instructions", Source: "source", TaskText: "task",
	}
	base, err := h.stages.StageKey(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	labelled := spec
	labelled.Variation = "quote-rule,max-items=20#7"
	if key, err := h.stages.StageKey(ctx, labelled); err != nil || key != base {
		t.Fatalf("variation label moved the key: %q vs %q (%v)", key, base, err)
	}
	varied := spec
	varied.RegistryHash = "other-registry"
	if key, err := h.stages.StageKey(ctx, varied); err != nil || key == base {
		t.Fatalf("a different registry did not move the key: %q vs %q (%v)", key, base, err)
	}
}
