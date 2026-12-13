package atlas

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

// flashbackHandler serves the synthetic overview/scenes/continuity
// candidates for the flashback story, dispatching on instruction text.
func flashbackHandler(t *testing.T) func(int, []byte) string {
	t.Helper()
	ov := mustJSON(t, flashbackOverviewCandidate())
	scenes := mustJSONScenes(t, flashbackScenesCandidate())
	cont := mustJSONContinuity(t, flashbackContinuityCandidate())
	return func(_ int, body []byte) string {
		switch {
		case bytes.Contains(body, []byte("Audit the supplied source only")):
			return cont
		case bytes.Contains(body, []byte("Extract ordered scenes")):
			return scenes
		default:
			return ov
		}
	}
}

// Misses / false-flags recording harness (T7.1, recorded separately
// from quote matching: evidence tallies live in
// ContinuityResult.EvidenceCounts, while planted-case outcomes are
// recorded here, expected vs actual, and logged by each test).
//
//	planted-bell-six-seven    expect: tentative finding, both anchors
//	                          actual: PASS (TestContinuityPlantedInconsistencyBell)
//	bell-restricted-through2  expect: suppressed, no "seven" leak
//	                          actual: PASS (TestContinuityRestrictedSuppressesFutureAnchor)
//	dangling-anchor           expect: finding suppressed, nothing published for it
//	                          actual: PASS (TestContinuitySuppressionCases k1)
//	same-passage-twice        expect: finding suppressed (one anchor is no pair)
//	                          actual: PASS (TestContinuitySuppressionCases k2)
//	alt-anchor-unverifiable   expect: finding stays tentative-plain, alt dropped
//	                          actual: PASS (TestContinuitySuppressionCases k3)
//	flashback-recollection    expect: alt verified + recollection flag, still tentative
//	                          actual: PASS (TestContinuityFlashbackAlternativeExplains)
//	replay                    expect: free, stable cont_ IDs, CacheHit
//	                          actual: PASS (TestContinuityPlantedInconsistencyBell)
//	flashback-continuity-first expect: replay ok + derived recollection=true, heal restores
//	                          actual: PASS (TestContinuityFlashbackContinuityFirstOrder)
//	cast-relabel-replay       expect: superseded, regenerates with new char ID
//	                          actual: PASS (TestContinuityCastRelabelSupersedesAndRegenerates)
//
// Recorded misses in the deterministic suite: none. Known live-model
// limitations (recorded, not hidden): claims phrased with words the
// source does not contain are suppressed by token grounding, and a
// model that never proposes the planted pair is a miss this harness
// cannot see — quote matching (exact/ambiguous/rejected tallies) is
// evidence about anchors, never about detection, so the two are
// reported separately here and in ContinuityResult.

const bellSixQuote = "On the final crossing of the Heron, exactly six passengers came home."
const bellSevenQuote = "On the final crossing of the Heron, exactly seven passengers came home."

// Every token occurs in the-bell-book and the only capitalised
// phrases are sentence-initial "The" and "Heron" (in source).
const bellConflictClaim = "The bell book entry on the final crossing of the Heron exactly six passengers came home and exactly seven passengers came home"

func mustJSONContinuity(t *testing.T, c candContinuity) string {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// continuityHandler serves the bell overview (via bellHandler) and
// the given continuity candidate for audit-stage requests, which
// are identified by the continuity instruction text.
func continuityHandler(t *testing.T, cont string) func(int, []byte) string {
	t.Helper()
	ov := bellHandler(t)
	return func(call int, body []byte) string {
		if bytes.Contains(body, []byte("Audit the supplied source only")) {
			return cont
		}
		return ov(call, body)
	}
}

func bellPlantedFinding() candFinding {
	return candFinding{
		Key: "k1", Kind: "object", Claim: bellConflictClaim,
		CharacterRefs: []string{"char2"}, // Whole-work registry: char2=Mina.
		QuoteA:        bellSixQuote, ChapterA: 2,
		QuoteB: bellSevenQuote, ChapterB: 3,
	}
}

func TestContinuitySchemaCompiles(t *testing.T) {
	_, err := savant.Estimate(savant.Request{
		Instructions: "audit", Edition: "edition-1", Source: "source text",
		Task: "continuity", CacheKey: "test-key", MaxOutputTokens: 1024, Schema: ContinuitySchema(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if ContinuitySchema().Name != ContinuitySchemaName {
		t.Fatal("schema name drift")
	}
}

// Done-when (1): the fixture's planted inconsistency (book entry
// "exactly six" in chapter 2 vs narrated "exactly seven" in
// chapter 3) is surfaced with both links as a tentative finding.
// Replay is free with stable IDs.
func TestContinuityPlantedInconsistencyBell(t *testing.T) {
	cont := mustJSONContinuity(t, candContinuity{Findings: []candFinding{bellPlantedFinding()}})
	ft := &fakeTransport{handler: continuityHandler(t, cont)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()

	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunContinuity(ctx, "alice", analysisID, session, ContinuityRequest{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("planted-case planted-bell-six-seven: expected=tentative-finding-both-anchors actual=%d finding(s)", len(res.Findings))
	if ft.count() != 2 || res.CacheHit {
		t.Fatalf("calls=%d cacheHit=%v, want overview+audit calls and a miss", ft.count(), res.CacheHit)
	}
	if len(res.Findings) != 1 {
		t.Fatalf("findings = %+v, want exactly the planted inconsistency", res.Findings)
	}
	f := res.Findings[0]
	if !strings.HasPrefix(f.ID, "cont_") {
		t.Fatalf("finding ID not Go-derived cont_ seed: %q", f.ID)
	}
	if f.Kind != "object" || f.Status != "tentative" {
		t.Fatalf("finding kind/status = %q/%q, want object/tentative (never a verdict)", f.Kind, f.Status)
	}
	if f.EvidenceA.Chapter != 2 || !strings.Contains(f.EvidenceA.Quote, "exactly six") || f.EvidenceA.Passage == nil {
		t.Fatalf("evidence A = %+v, want the chapter-2 six-passengers passage", f.EvidenceA)
	}
	if f.EvidenceB.Chapter != 3 || !strings.Contains(f.EvidenceB.Quote, "exactly seven") || f.EvidenceB.Passage == nil {
		t.Fatalf("evidence B = %+v, want the chapter-3 seven-passengers passage", f.EvidenceB)
	}
	if f.EvidenceA.EvidenceID == "" || f.EvidenceB.EvidenceID == "" || f.EvidenceA.EvidenceID == f.EvidenceB.EvidenceID {
		t.Fatalf("evidence IDs must be present and distinct: %q / %q", f.EvidenceA.EvidenceID, f.EvidenceB.EvidenceID)
	}
	if len(f.CharacterNames) != 1 || f.CharacterNames[0] != "Mina" {
		t.Fatalf("character names = %v, want [Mina]", f.CharacterNames)
	}
	if f.Alternative != nil {
		t.Fatalf("planted bell finding carries no alternative in this candidate, got %+v", f.Alternative)
	}
	if res.EvidenceCounts.Exact != 2 || res.EvidenceCounts.Rejected != 0 {
		t.Fatalf("evidence counts = %+v, want 2 exact / 0 rejected for the published projection", res.EvidenceCounts)
	}

	// Read path returns the same single tentative card, provider-free.
	listed, err := h.svc.ListContinuity(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ID != f.ID || listed[0].Status != "tentative" {
		t.Fatalf("listed findings = %+v, want the same tentative finding", listed)
	}

	// Replay: free, stable ID, honest CacheHit.
	replay, err := h.svc.RunContinuity(ctx, "alice", analysisID, session, ContinuityRequest{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("planted-case replay: expected=free-stable-id actual=calls=%d cache_hit=%v same_id=%v", ft.count(), replay.CacheHit, len(replay.Findings) == 1 && replay.Findings[0].ID == f.ID)
	if ft.count() != 2 || !replay.CacheHit {
		t.Fatalf("replay calls=%d cacheHit=%v, want 2 calls and a hit", ft.count(), replay.CacheHit)
	}
	if len(replay.Findings) != 1 || replay.Findings[0].ID != f.ID {
		t.Fatalf("replay findings = %+v, want stable ID %q", replay.Findings, f.ID)
	}
}

// Restricted readers never see the beyond-limit anchor: a hostile
// candidate at through=2 whose second anchor lies in chapter 3 is
// suppressed entirely — no card, no row, no "seven" anywhere in the
// response (counts of suppressed findings must not leak existence).
func TestContinuityRestrictedSuppressesFutureAnchor(t *testing.T) {
	hostile := bellPlantedFinding()
	// Claim grounded at through=2 (six-passage words only), so only
	// the beyond-limit second anchor can suppress this finding.
	hostile.Claim = "The bell book entry on the final crossing of the Heron exactly six passengers came home"
	hostile.CharacterRefs = []string{"char1"} // Restricted registry: char1=Mina.
	cont := mustJSONContinuity(t, candContinuity{Findings: []candFinding{hostile}})
	ft := &fakeTransport{handler: continuityHandler(t, cont)}
	h := newHarness(t, ft)
	workID, analysisID, _ := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	session := h.sessionThrough(t, "alice", workID, 2)

	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunContinuity(ctx, "alice", analysisID, session, ContinuityRequest{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("planted-case bell-restricted-through2: expected=suppressed-no-leak actual=%d finding(s)", len(res.Findings))
	if len(res.Findings) != 0 {
		t.Fatalf("findings = %+v, want none published from a beyond-limit anchor", res.Findings)
	}
	listed, err := h.svc.ListContinuity(ctx, "alice", analysisID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 0 {
		t.Fatalf("listed = %+v, want empty", listed)
	}
	raw, _ := json.Marshal(map[string]any{"findings": listed})
	if strings.Contains(string(raw), "seven") {
		t.Fatalf("restricted response leaks the future anchor: %s", raw)
	}
	stored, err := h.db.Continuity(ctx, "alice", analysisID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Findings) != 0 {
		t.Fatalf("stored findings = %+v, want no row for a suppressed candidate", stored.Findings)
	}
}

// Suppression cases at the whole-work limit: a dangling second
// anchor and the same passage cited twice publish nothing; a valid
// pair whose alternative anchor is invented stays tentative-plain.
func TestContinuitySuppressionCases(t *testing.T) {
	valid := bellPlantedFinding()
	valid.Key = "k3"
	valid.Alternative = "Mina was the seventh on the final crossing of the Heron"
	valid.AltQuote = "Mina counted seven pairs of wet shoes aboard the Heron."
	valid.AltChapter = 3
	cont := mustJSONContinuity(t, candContinuity{Findings: []candFinding{
		{
			Key: "k1", Kind: "object", Claim: bellConflictClaim,
			CharacterRefs: []string{"char2"},
			QuoteA:        bellSixQuote, ChapterA: 2,
			QuoteB: "On the final crossing of the Heron, exactly nine passengers came home.", ChapterB: 3,
		},
		{
			Key: "k2", Kind: "object", Claim: bellConflictClaim,
			CharacterRefs: []string{"char2"},
			QuoteA:        bellSixQuote, ChapterA: 2,
			QuoteB: bellSixQuote, ChapterB: 2,
		},
		valid,
	}})
	ft := &fakeTransport{handler: continuityHandler(t, cont)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()

	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunContinuity(ctx, "alice", analysisID, session, ContinuityRequest{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("planted-case dangling/same-passage/alt-unverifiable: expected=1-plain-finding actual=%d finding(s)", len(res.Findings))
	if len(res.Findings) != 1 {
		t.Fatalf("findings = %+v, want only k3 surviving suppression", res.Findings)
	}
	f := res.Findings[0]
	if f.LocalKey != "k3" || f.Status != "tentative" {
		t.Fatalf("surviving finding = %+v, want k3 tentative", f)
	}
	if f.Alternative != nil {
		t.Fatalf("unverifiable alternative must be dropped alone (tentative-plain), got %+v", f.Alternative)
	}
	if f.EvidenceA.Passage == nil || f.EvidenceB.Passage == nil {
		t.Fatalf("surviving finding must carry both verified anchors: %+v", f)
	}
	listed, err := h.svc.ListContinuity(ctx, "alice", analysisID, 0)
	if err != nil || len(listed) != 1 {
		t.Fatalf("listed = %+v err=%v, want exactly one", listed, err)
	}
}

// --- Synthetic flashback story ---

const flashbackSource = "Chapter 1. The lamp\n\n" +
	"On Friday, Ana lit the tall lamp in the harbour office. “The tall lamp is lit on Friday and stays lit,” Ana said.\n\n" +
	"Chapter 2. A memory\n\n" +
	"Tomas remembered the harbour office on Friday. The tall lamp was dark on Friday. “Ana reached for the harbour notice,” Tomas said. He closed the harbour office door.\n"

func flashbackOverviewCandidate() candidate {
	return candidate{
		Characters: []candCharacter{
			{
				Key: "c1", Name: "Ana", Aliases: []candAlias{},
				FirstQuote: "On Friday, Ana lit the tall lamp in the harbour office.", FirstChapter: 1,
			},
			{
				Key: "c2", Name: "Tomas", Aliases: []candAlias{},
				FirstQuote: "Tomas remembered the harbour office on Friday.", FirstChapter: 2,
			},
		},
		Beats:   []candBeat{},
		Threads: []candThread{},
	}
}

func flashbackScenesCandidate() candScenes {
	return candScenes{
		Scenes: []candScene{
			{
				Key: "s1", Location: "",
				StartQuote: "On Friday, Ana lit the tall lamp in the harbour office.", StartChapter: 1,
				EndQuote: "“The tall lamp is lit on Friday and stays lit,” Ana said.", EndChapter: 1,
				Participants: []candParticipant{{CharacterRef: "char1", Role: "present"}},
			},
			{
				Key: "s2", Location: "",
				StartQuote: "Tomas remembered the harbour office on Friday.", StartChapter: 2,
				EndQuote: "He closed the harbour office door.", EndChapter: 2,
				Participants: []candParticipant{{CharacterRef: "char2", Role: "recollection"}},
			},
		},
		Relations: []candRelation{},
	}
}

func flashbackContinuityCandidate() candContinuity {
	return candContinuity{Findings: []candFinding{
		{
			Key: "k1", Kind: "timeline",
			Claim:         "The tall lamp was lit on Friday and the tall lamp was dark on Friday",
			CharacterRefs: []string{"char1", "char2"},
			QuoteA:        "On Friday, Ana lit the tall lamp in the harbour office.", ChapterA: 1,
			QuoteB: "The tall lamp was dark on Friday.", ChapterB: 2,
			Alternative: "Tomas remembered the harbour office on Friday",
			AltQuote:    "Tomas remembered the harbour office on Friday.", AltChapter: 2,
		},
	}}
}

// Done-when (2): a deliberate flashback is treated as a possible
// explanation, not a contradiction verdict. Chapter 2 is a recorded
// recollection scene, so the verified alternative (Tomas
// remembering) is flagged recollection=true; the finding itself
// remains tentative and listed, never suppressed and never a
// verdict.
func TestContinuityFlashbackAlternativeExplains(t *testing.T) {
	ov := mustJSON(t, flashbackOverviewCandidate())
	scenes := mustJSONScenes(t, flashbackScenesCandidate())
	cont := mustJSONContinuity(t, flashbackContinuityCandidate())
	handler := func(_ int, body []byte) string {
		switch {
		case bytes.Contains(body, []byte("Audit the supplied source only")):
			return cont
		case bytes.Contains(body, []byte("Extract ordered scenes")):
			return scenes
		default:
			return ov
		}
	}
	ft := &fakeTransport{handler: handler}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(flashbackSource))
	ctx := t.Context()

	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunScenes(ctx, "alice", analysisID, session, ScenesRequest{RangeLo: 1, RangeHi: 2}); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunContinuity(ctx, "alice", analysisID, session, ContinuityRequest{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("planted-case flashback-recollection: expected=tentative-with-recollection-alt actual=%d finding(s)", len(res.Findings))
	if len(res.Findings) != 1 {
		t.Fatalf("findings = %+v, want the apparent timeline conflict kept as a hypothesis", res.Findings)
	}
	f := res.Findings[0]
	if f.Kind != "timeline" || f.Status != "tentative" {
		t.Fatalf("kind/status = %q/%q, want timeline/tentative", f.Kind, f.Status)
	}
	if f.Alternative == nil {
		t.Fatalf("flashback finding must carry the verified alternative explanation, got %+v", f)
	}
	if !f.Alternative.Recollection {
		t.Fatalf("alternative = %+v, want Recollection=true (anchor inside the recollection scene)", f.Alternative)
	}
	if f.Alternative.Passage == nil || f.Alternative.Chapter != 2 {
		t.Fatalf("alternative passage = %+v, want the chapter-2 recollection sentence", f.Alternative)
	}
	if f.EvidenceA.Passage == nil || f.EvidenceB.Passage == nil {
		t.Fatalf("both anchors must be verified: %+v", f)
	}
	listed, err := h.svc.ListContinuity(ctx, "alice", analysisID, 0)
	if err != nil || len(listed) != 1 || listed[0].Alternative == nil || !listed[0].Alternative.Recollection {
		t.Fatalf("listed = %+v err=%v, want the recollection-flagged alternative on the read path", listed, err)
	}
	// The stored layer agrees (status tentative by construction).
	stored, err := h.db.Continuity(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Findings) != 1 || stored.Findings[0].Status != store.FindingTentative || !stored.Findings[0].Recollection {
		t.Fatalf("stored findings = %+v, want one tentative recollection finding", stored.Findings)
	}
}

// M1 regression (both orders): the recollection flag is derived,
// not identity. Continuity runs BEFORE the scenes layer exists
// (cached flag false); recording scenes afterwards must let the
// read path report recollection=true, a replay must succeed cache-
// free of provider calls instead of failing strict compare, and
// healing lost rows in this order must restore the finding with
// the correct derived flag.
func TestContinuityFlashbackContinuityFirstOrder(t *testing.T) {
	ft := &fakeTransport{handler: flashbackHandler(t)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(flashbackSource))
	ctx := t.Context()

	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	// Continuity FIRST: no scenes layer yet, so the derived flag
	// is false — but the verified alternative still publishes.
	res, err := h.svc.RunContinuity(ctx, "alice", analysisID, session, ContinuityRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Findings) != 1 || res.Findings[0].Alternative == nil || res.Findings[0].Alternative.Recollection {
		t.Fatalf("continuity-first findings = %+v, want one alt-carrying finding with recollection=false", res.Findings)
	}
	if listed, err := h.svc.ListContinuity(ctx, "alice", analysisID, 0); err != nil || len(listed) != 1 || listed[0].Alternative == nil || listed[0].Alternative.Recollection {
		t.Fatalf("listed before scenes = %+v err=%v, want recollection=false", listed, err)
	}

	// Scenes land afterwards, recording the recollection scene.
	if _, err := h.svc.RunScenes(ctx, "alice", analysisID, session, ScenesRequest{RangeLo: 1, RangeHi: 2}); err != nil {
		t.Fatal(err)
	}
	listed, err := h.svc.ListContinuity(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Alternative == nil || !listed[0].Alternative.Recollection {
		t.Fatalf("listed after scenes = %+v, want derived recollection=true without re-running continuity", listed)
	}

	// Replay in the new order: previously poisoned by the strict
	// recollection compare ("published continuity size mismatch").
	// Now it succeeds, provider-free (cache hit, Δ0 calls).
	callsBefore := ft.count()
	replay, err := h.svc.RunContinuity(ctx, "alice", analysisID, session, ContinuityRequest{})
	if err != nil {
		t.Fatalf("replay after scenes recorded failed (order-dependent poisoning): %v", err)
	}
	t.Logf("planted-case flashback-continuity-first: expected=replay-ok-recollection-true actual=calls_delta=%d recollection=%v", ft.count()-callsBefore, len(replay.Findings) == 1 && replay.Findings[0].Alternative != nil && replay.Findings[0].Alternative.Recollection)
	if ft.count() != callsBefore || !replay.CacheHit {
		t.Fatalf("replay calls delta=%d cacheHit=%v, want Δ0 and a hit", ft.count()-callsBefore, replay.CacheHit)
	}
	if len(replay.Findings) != 1 || replay.Findings[0].Alternative == nil || !replay.Findings[0].Alternative.Recollection {
		t.Fatalf("replay findings = %+v, want recollection=true", replay.Findings)
	}

	// Heal in continuity-first order: lose the rows (crash between
	// commit and record), heal restores with the derived flag true
	// and no provider call.
	if _, err := h.db.DB().Writer().ExecContext(ctx,
		`DELETE FROM continuity_findings WHERE analysis_id=?`, analysisID); err != nil {
		t.Fatal(err)
	}
	callsBefore = ft.count()
	healed, err := h.svc.ListContinuity(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("planted-case flashback-heal: expected=restored-recollection-true actual=%d finding(s) calls_delta=%d", len(healed), ft.count()-callsBefore)
	if len(healed) != 1 || healed[0].Alternative == nil || !healed[0].Alternative.Recollection {
		t.Fatalf("healed = %+v, want the finding restored with recollection=true", healed)
	}
	if ft.count() != callsBefore {
		t.Fatalf("heal dispatched provider calls: delta=%d", ft.count()-callsBefore)
	}
}

// m1 (T7.1): relabelling a cast character supersedes continuity —
// rows and committed projection gone in the cast transaction — and
// the next continuity run regenerates fail-closed against the new
// cast instead of serving or resurrecting the stale finding.
func TestContinuityCastRelabelSupersedesAndRegenerates(t *testing.T) {
	cont := mustJSONContinuity(t, candContinuity{Findings: []candFinding{bellPlantedFinding()}})
	ft := &fakeTransport{handler: continuityHandler(t, cont)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()

	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunContinuity(ctx, "alice", analysisID, session, ContinuityRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Findings) != 1 || len(res.Findings[0].CharacterIDs) != 1 {
		t.Fatalf("findings = %+v, want the planted finding naming Mina", res.Findings)
	}
	oldMinaID := res.Findings[0].CharacterIDs[0]

	// Relabel Mina in the cast (same name/quotes, new stable ID) —
	// the character ID set changes, so UpsertCast must supersede
	// the continuity layer and its stage projection.
	cand := bellCandidate(0)
	charIDByKey := map[string]string{}
	for _, c := range ovRes.Overview.Characters {
		charIDByKey[c.LocalKey] = c.ID
	}
	threadIDByKey := map[string]string{}
	for _, th := range ovRes.Overview.Threads {
		threadIDByKey[th.LocalKey] = th.ID
	}
	beatIDByKey := map[string]string{}
	for _, b := range ovRes.Overview.Beats {
		beatIDByKey[b.LocalKey] = b.ID
	}
	newCharIDs := map[string]string{}
	rec := store.CastRecord{StageRevision: ovRes.Revision}
	for i, c := range cand.Characters {
		id := charIDByKey[c.Key]
		if c.Name == "Mina" {
			id = oldMinaID + "_relabelled"
		}
		newCharIDs[c.Key] = id
		cr := store.CastCharacterRecord{
			StableID: id, LocalKey: c.Key, Ordinal: i, Name: c.Name, Unresolved: c.Unresolved,
			Evidence: evidence.Candidate{Quote: c.FirstQuote, Chapter: c.FirstChapter},
		}
		for j, a := range c.Aliases {
			cr.Aliases = append(cr.Aliases, store.CastAliasRecord{
				Ordinal: j, Name: a.Name, Context: a.Context,
				Evidence: evidence.Candidate{Quote: a.Quote, Chapter: a.Chapter, Before: a.Before, After: a.After},
			})
		}
		if cr.Aliases == nil {
			cr.Aliases = []store.CastAliasRecord{}
		}
		rec.Characters = append(rec.Characters, cr)
	}
	for i, b := range cand.Beats {
		br := store.CastBeatRecord{
			StableID: beatIDByKey[b.Key], LocalKey: b.Key, Ordinal: i, Title: b.Title, Kind: b.Kind,
			RevealChapter: b.RevealChapter,
			Evidence:      evidence.Candidate{Quote: b.Quote, Chapter: b.Chapter, Before: b.Before, After: b.After},
		}
		for _, k := range b.CharacterKeys {
			br.CharacterIDs = append(br.CharacterIDs, newCharIDs[k])
		}
		for _, k := range b.ThreadKeys {
			br.ThreadIDs = append(br.ThreadIDs, threadIDByKey[k])
		}
		rec.Beats = append(rec.Beats, br)
	}
	for i, th := range cand.Threads {
		rec.Threads = append(rec.Threads, store.CastThreadRecord{
			StableID: threadIDByKey[th.Key], LocalKey: th.Key, Ordinal: i, Title: th.Title,
			Evidence: evidence.Candidate{Quote: th.Quote, Chapter: th.Chapter, Before: th.Before, After: th.After},
		})
	}
	if _, err := h.db.UpsertCast(ctx, "alice", analysisID, 0, 4, rec); err != nil {
		t.Fatal(err)
	}

	stored, err := h.db.Continuity(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Findings) != 0 {
		t.Fatalf("relabel left continuity rows: %+v", stored.Findings)
	}
	if projs, err := h.db.StageProjections(ctx, "alice", analysisID, ContinuityStageName, 0); err != nil || len(projs) != 0 {
		t.Fatalf("relabel left committed continuity projections: %d err=%v", len(projs), err)
	}
	if listed, err := h.svc.ListContinuity(ctx, "alice", analysisID, 0); err != nil || len(listed) != 0 {
		t.Fatalf("listed after relabel = %+v err=%v, want empty", listed, err)
	}

	// Replay regenerates against the relabelled cast (content-based
	// rebase), carrying the NEW character ID — fail-closed, never
	// the stale finding.
	replay, err := h.svc.RunContinuity(ctx, "alice", analysisID, session, ContinuityRequest{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("planted-case cast-relabel-replay: expected=regenerated-new-id actual=%d finding(s) char=%v", len(replay.Findings), func() []string {
		if len(replay.Findings) == 1 {
			return replay.Findings[0].CharacterIDs
		}
		return nil
	}())
	if len(replay.Findings) != 1 {
		t.Fatalf("replay findings = %+v, want regenerated planted finding", replay.Findings)
	}
	if got := replay.Findings[0].CharacterIDs; len(got) != 1 || got[0] != oldMinaID+"_relabelled" {
		t.Fatalf("replay character IDs = %v, want [%s_relabelled]", got, oldMinaID)
	}
}
