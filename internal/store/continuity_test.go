package store

import (
	"encoding/json"
	"testing"

	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/savant"
)

func continuityRecordFixture() ContinuityRecord {
	return ContinuityRecord{
		StageRevision: 1,
		Findings: []ContinuityFindingRecord{
			{
				StableID: "cont_1", LocalKey: "k1", Ordinal: 0, Kind: FindingObject,
				Claim: "six passengers came home and seven passengers came home",
				EvidenceA: evidence.Candidate{
					Quote: "Mina opened the ferry office at dawn.", Chapter: 1,
				},
				EvidenceB: evidence.Candidate{
					Quote: "Wren wrapped the brass token twice.", Chapter: 2,
				},
			},
		},
	}
}

func TestContinuityRoundTripReplayAndRejections(t *testing.T) {
	ctx := t.Context()
	s, aid := scenesSetup(t)

	rec := continuityRecordFixture()
	stored, err := s.UpsertContinuity(ctx, "alice", aid, 0, 2, rec)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Findings) != 1 {
		t.Fatalf("findings = %+v, want one", stored.Findings)
	}
	f := stored.Findings[0]
	if f.Status != FindingTentative || f.PassageA == nil || f.PassageB == nil || f.AltPassage != nil {
		t.Fatalf("stored finding = %+v, want tentative with both passages and no alt", f)
	}

	// Identical replay is a no-op.
	again, err := s.UpsertContinuity(ctx, "alice", aid, 0, 2, rec)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Findings) != 1 || again.Findings[0].ID != "cont_1" {
		t.Fatalf("replay = %+v, want the same single finding", again.Findings)
	}

	// Same stable ID, different content: rejected, nothing changes.
	conflict := continuityRecordFixture()
	conflict.Findings[0].Claim = "Mina opened the ferry office at dawn"
	if _, err := s.UpsertContinuity(ctx, "alice", aid, 0, 2, conflict); err == nil {
		t.Fatal("conflicting replay accepted")
	}

	// Same passage twice is one anchor, not a pair.
	samePassage := continuityRecordFixture()
	samePassage.Findings[0].StableID = "cont_2"
	samePassage.Findings[0].EvidenceB = samePassage.Findings[0].EvidenceA
	if _, err := s.UpsertContinuity(ctx, "alice", aid, 0, 2, samePassage); err == nil {
		t.Fatal("same-passage pair accepted")
	}

	// Dangling quote: rejected.
	dangling := continuityRecordFixture()
	dangling.Findings[0].StableID = "cont_3"
	dangling.Findings[0].EvidenceB = evidence.Candidate{Quote: "Nobody wrapped anything anywhere.", Chapter: 2}
	if _, err := s.UpsertContinuity(ctx, "alice", aid, 0, 2, dangling); err == nil {
		t.Fatal("dangling anchor accepted")
	}

	// Alternative text without its own quote: rejected (an
	// unverified explanation cannot rescue a finding).
	altNoQuote := continuityRecordFixture()
	altNoQuote.Findings[0].StableID = "cont_4"
	altNoQuote.Findings[0].AltText = "it was a memory"
	if _, err := s.UpsertContinuity(ctx, "alice", aid, 0, 2, altNoQuote); err == nil {
		t.Fatal("alternative without quote accepted")
	}

	// Recollection flag without an alternative: rejected (m3: the
	// flag names a property of the alternative passage and is
	// meaningless without one).
	altFlagNoAlt := continuityRecordFixture()
	altFlagNoAlt.Findings[0].StableID = "cont_6"
	altFlagNoAlt.Findings[0].Recollection = true
	if _, err := s.UpsertContinuity(ctx, "alice", aid, 0, 2, altFlagNoAlt); err == nil {
		t.Fatal("recollection=true without alternative accepted")
	}

	// Unknown character reference: rejected.
	badChar := continuityRecordFixture()
	badChar.Findings[0].StableID = "cont_5"
	badChar.Findings[0].CharacterIDs = []string{"char_nobody"}
	if _, err := s.UpsertContinuity(ctx, "alice", aid, 0, 2, badChar); err == nil {
		t.Fatal("unknown character accepted")
	}

	// None of the rejections stored anything.
	final, err := s.Continuity(ctx, "alice", aid, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(final.Findings) != 1 {
		t.Fatalf("findings after rejections = %+v, want still exactly one", final.Findings)
	}

	// Foreign reads are ErrNotFound.
	if _, err := s.Continuity(ctx, "bob", aid, 0); err == nil {
		t.Fatal("foreign continuity read accepted")
	}
}

// m1 (T7.1): a cast replace that changes the character ID set
// supersedes continuity exactly like scenes — rows deleted and the
// committed continuity projection cleared in the same transaction —
// while an identical cast replay preserves both.
func TestContinuityCastReplaceSupersedes(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreateWork(ctx, "alice", "book", scenesWorkText())
	check(t, err)
	aid, err := s.CreateAnalysis(ctx, "alice", w.ID)
	check(t, err)
	if _, err := s.UpsertCast(ctx, "alice", aid, 0, 2, scenesCastRecord()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertContinuity(ctx, "alice", aid, 0, 2, continuityRecordFixture()); err != nil {
		t.Fatal(err)
	}
	// Commit a continuity stage projection for this analysis.
	sessionID, err := s.CreateSession(ctx, "alice", w.ID)
	check(t, err)
	scope, err := s.Scope(ctx, "alice", sessionID)
	check(t, err)
	job, err := s.CreateStageJob(ctx, "alice", StageJobInput{
		AnalysisID: aid, Stage: ContinuityStageName, CacheKey: "k-cont-sup", ScopeKey: scope.CacheKey(),
		SessionID: scope.ID, OwnerScope: "alice", StageVersion: "v1", PromptVersion: "p1",
		SchemaName: "continuity", SchemaHash: "hash", Model: savant.Model,
		RangeLo: 1, RangeHi: 2, RegistryHash: "reg", Through: 0,
	})
	check(t, err)
	snap, err := s.Snapshot(ctx, "alice", aid)
	check(t, err)
	if _, err := s.CommitStageScoped(ctx, "alice", job.ID, snap.Revision, scope, json.RawMessage(`{"through_chapter":0,"findings":[]}`)); err != nil {
		t.Fatal(err)
	}
	if projs, err := s.StageProjections(ctx, "alice", aid, ContinuityStageName, 0); err != nil || len(projs) != 1 {
		t.Fatalf("projections before relabel = %d err=%v, want 1", len(projs), err)
	}

	// Identical cast replay preserves rows and projection.
	if _, err := s.UpsertCast(ctx, "alice", aid, 0, 2, scenesCastRecord()); err != nil {
		t.Fatal(err)
	}
	if stored, err := s.Continuity(ctx, "alice", aid, 0); err != nil || len(stored.Findings) != 1 {
		t.Fatalf("identical cast replay lost findings: %+v %v", stored, err)
	}

	// Relabel Wren: character ID set changes.
	rec := scenesCastRecord()
	for i := range rec.Characters {
		if rec.Characters[i].StableID == "char_wren" {
			rec.Characters[i].StableID = "char_wren_new"
		}
	}
	for i := range rec.Beats {
		for j := range rec.Beats[i].CharacterIDs {
			if rec.Beats[i].CharacterIDs[j] == "char_wren" {
				rec.Beats[i].CharacterIDs[j] = "char_wren_new"
			}
		}
	}
	if _, err := s.UpsertCast(ctx, "alice", aid, 0, 2, rec); err != nil {
		t.Fatal(err)
	}
	stored, err := s.Continuity(ctx, "alice", aid, 0)
	check(t, err)
	if len(stored.Findings) != 0 {
		t.Fatalf("character ID change left dangling findings: %+v", stored.Findings)
	}
	if projs, err := s.StageProjections(ctx, "alice", aid, ContinuityStageName, 0); err != nil || len(projs) != 0 {
		t.Fatalf("projections after relabel = %d err=%v, want 0 (superseded)", len(projs), err)
	}
	// The relabelled cast records fresh findings cleanly.
	fresh := continuityRecordFixture()
	fresh.Findings[0].StableID = "cont_9"
	fresh.Findings[0].CharacterIDs = []string{"char_wren_new"}
	if _, err := s.UpsertContinuity(ctx, "alice", aid, 0, 2, fresh); err != nil {
		t.Fatal(err)
	}
}
