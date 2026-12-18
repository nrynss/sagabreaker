package store

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/savant"
)

const storeTestSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10" fill="red"/></svg>`

func illustrationsRecordFixture() IllustrationsRecord {
	return IllustrationsRecord{
		StageRevision:   1,
		SkippedChapters: []int{2},
		Illustrations: []IllustrationRecord{
			{
				StableID: "ill_1", LocalKey: "s1", Ordinal: 0, Kind: IllustrationScene, Chapter: 1,
				Caption: "Mina opens the ferry office", SVG: storeTestSVG,
				Quote: evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1},
			},
			{
				StableID: "por_1", LocalKey: "p1", Ordinal: 1, Kind: IllustrationPortrait, Chapter: 2,
				Caption: "Wren with the brass token", SVG: storeTestSVG, CharacterID: "char_wren",
				Quote: evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2},
			},
		},
	}
}

func TestIllustrationsRoundTripReplayAndRejections(t *testing.T) {
	ctx := t.Context()
	s, aid := scenesSetup(t)

	stored, err := s.UpsertIllustrations(ctx, "alice", aid, 0, 2, illustrationsRecordFixture())
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Illustrations) != 2 {
		t.Fatalf("illustrations = %+v, want two", stored.Illustrations)
	}
	if stored.Illustrations[0].Kind != IllustrationScene || stored.Illustrations[0].CharacterID != "" ||
		stored.Illustrations[0].Passage == nil || stored.Illustrations[0].EvidenceID == "" {
		t.Fatalf("scene wrong: %+v", stored.Illustrations[0])
	}
	if stored.Illustrations[1].Kind != IllustrationPortrait || stored.Illustrations[1].CharacterID != "char_wren" {
		t.Fatalf("portrait wrong: %+v", stored.Illustrations[1])
	}
	if !slices.Equal(stored.SkippedChapters, []int{2}) {
		t.Fatalf("skipped = %v, want [2]", stored.SkippedChapters)
	}

	// A skip for a chapter this same record draws, or an unsorted list, is
	// rejected: the stored list is a sorted set of genuinely undrawn chapters.
	drawnSkip := illustrationsRecordFixture()
	drawnSkip.SkippedChapters = []int{1}
	if _, err := s.UpsertIllustrations(ctx, "alice", aid, 0, 2, drawnSkip); err == nil {
		t.Fatal("skip for a drawn chapter accepted")
	}
	unsorted := illustrationsRecordFixture()
	unsorted.SkippedChapters = []int{2, 1}
	if _, err := s.UpsertIllustrations(ctx, "alice", aid, 0, 2, unsorted); err == nil {
		t.Fatal("unsorted skips accepted")
	}
	outOfRange := illustrationsRecordFixture()
	outOfRange.SkippedChapters = []int{3}
	if _, err := s.UpsertIllustrations(ctx, "alice", aid, 0, 2, outOfRange); err == nil {
		t.Fatal("skip beyond the reading limit accepted")
	}

	// Drawing the skipped chapter later clears its skip.
	drawn := IllustrationsRecord{StageRevision: 2, Illustrations: []IllustrationRecord{{
		StableID: "ill_2", LocalKey: "s2", Ordinal: 0, Kind: IllustrationScene, Chapter: 2,
		Caption: "Wren with the token", SVG: storeTestSVG,
		Quote: evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2},
	}}}
	afterDraw, err := s.UpsertIllustrations(ctx, "alice", aid, 0, 2, drawn)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterDraw.SkippedChapters) != 0 {
		t.Fatalf("skip survived the drawing: %v", afterDraw.SkippedChapters)
	}

	// Identical replay is a no-op.
	again, err := s.UpsertIllustrations(ctx, "alice", aid, 0, 2, illustrationsRecordFixture())
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Illustrations) != 3 || again.Illustrations[0].ID != "ill_1" {
		t.Fatalf("replay = %+v, want the same three", again.Illustrations)
	}

	// Same stable ID, different drawing: rejected.
	conflict := illustrationsRecordFixture()
	conflict.Illustrations[0].SVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 4 4"><circle r="2"/></svg>`
	if _, err := s.UpsertIllustrations(ctx, "alice", aid, 0, 2, conflict); err == nil {
		t.Fatal("conflicting replay accepted")
	}
	// Dangling quote: rejected.
	dangling := illustrationsRecordFixture()
	dangling.Illustrations[0].StableID = "ill_2"
	dangling.Illustrations[0].Quote = evidence.Candidate{Quote: "Nobody wrapped anything anywhere.", Chapter: 1}
	if _, err := s.UpsertIllustrations(ctx, "alice", aid, 0, 2, dangling); err == nil {
		t.Fatal("dangling quote accepted")
	}
	// Unknown portrait character: rejected.
	badChar := illustrationsRecordFixture()
	badChar.Illustrations[1].StableID = "por_2"
	badChar.Illustrations[1].CharacterID = "char_nobody"
	if _, err := s.UpsertIllustrations(ctx, "alice", aid, 0, 2, badChar); err == nil {
		t.Fatal("unknown character accepted")
	}
	// Script-bearing SVG: rejected even before the atlas cleaner.
	hostile := illustrationsRecordFixture()
	hostile.Illustrations[0].StableID = "ill_3"
	hostile.Illustrations[0].SVG = `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`
	if _, err := s.UpsertIllustrations(ctx, "alice", aid, 0, 2, hostile); err == nil {
		t.Fatal("script SVG accepted by the store")
	}
	// A scene may not carry a character.
	sceneChar := illustrationsRecordFixture()
	sceneChar.Illustrations[0].StableID = "ill_4"
	sceneChar.Illustrations[0].CharacterID = "char_wren"
	if _, err := s.UpsertIllustrations(ctx, "alice", aid, 0, 2, sceneChar); err == nil {
		t.Fatal("scene with character accepted")
	}

	// None of the rejections stored anything.
	final, err := s.Illustrations(ctx, "alice", aid, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(final.Illustrations) != 3 {
		t.Fatalf("after rejections = %+v, want the three recorded drawings", final.Illustrations)
	}
	// Foreign reads are ErrNotFound.
	if _, err := s.Illustrations(ctx, "bob", aid, 0); err == nil {
		t.Fatal("foreign read accepted")
	}
}

// A cast replace that changes the character ID set deletes the
// illustrations layer and supersedes its committed stage rows.
func TestIllustrationsCastReplaceSupersedes(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreateWork(ctx, "alice", "book", scenesWorkText())
	check(t, err)
	aid, err := s.CreateAnalysis(ctx, "alice", w.ID)
	check(t, err)
	if _, err := s.UpsertCast(ctx, "alice", aid, 0, 2, scenesCastRecord()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertIllustrations(ctx, "alice", aid, 0, 2, illustrationsRecordFixture()); err != nil {
		t.Fatal(err)
	}
	sessionID, err := s.CreateSession(ctx, "alice", w.ID)
	check(t, err)
	scope, err := s.Scope(ctx, "alice", sessionID)
	check(t, err)
	job, err := s.CreateStageJob(ctx, "alice", StageJobInput{
		AnalysisID: aid, Stage: IllustrationsStageName, CacheKey: "k-ill-sup", ScopeKey: scope.CacheKey(),
		SessionID: scope.ID, OwnerScope: "alice", StageVersion: "v1", PromptVersion: "p1",
		SchemaName: "illustrations", SchemaHash: "hash", Model: savant.Model,
		RangeLo: 1, RangeHi: 2, RegistryHash: "reg", Through: 0,
	})
	check(t, err)
	snap, err := s.Snapshot(ctx, "alice", aid)
	check(t, err)
	if _, err := s.CommitStageScoped(ctx, "alice", job.ID, snap.Revision, scope, json.RawMessage(`{"through_chapter":0,"range_lo":1,"range_hi":2,"scenes":[],"portraits":[]}`)); err != nil {
		t.Fatal(err)
	}
	if projs, err := s.StageProjections(ctx, "alice", aid, IllustrationsStageName, 0); err != nil || len(projs) != 1 {
		t.Fatalf("projections before relabel = %d err=%v, want 1", len(projs), err)
	}
	if stored, err := s.Illustrations(ctx, "alice", aid, 0); err != nil || len(stored.Illustrations) != 2 {
		t.Fatalf("stored before relabel = %+v %v", stored, err)
	}

	// Identical cast replay preserves rows and projection.
	if _, err := s.UpsertCast(ctx, "alice", aid, 0, 2, scenesCastRecord()); err != nil {
		t.Fatal(err)
	}
	if stored, err := s.Illustrations(ctx, "alice", aid, 0); err != nil || len(stored.Illustrations) != 2 {
		t.Fatalf("identical cast replay lost illustrations: %+v %v", stored, err)
	}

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
	stored, err := s.Illustrations(ctx, "alice", aid, 0)
	check(t, err)
	if len(stored.Illustrations) != 0 || len(stored.SkippedChapters) != 0 {
		t.Fatalf("character ID change left illustrations: %+v skips %v", stored.Illustrations, stored.SkippedChapters)
	}
	if projs, err := s.StageProjections(ctx, "alice", aid, IllustrationsStageName, 0); err != nil || len(projs) != 0 {
		t.Fatalf("projections after relabel = %d err=%v, want 0 (superseded)", len(projs), err)
	}
}
