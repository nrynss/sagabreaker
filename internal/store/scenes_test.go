package store

import (
	"errors"
	"testing"

	"github.com/nrynss/sagabreaker/internal/evidence"
)

// Fixture work: two chapters, two sentences each, both characters
// named in each chapter so participant/endpoint grounding passes
// for the legitimately recorded scenes and transitions.
func scenesWorkText() []byte {
	return []byte("Chapter I\nMina opened the ferry office at dawn. Wren waved from the pier at dawn.\nChapter II\nWren wrapped the brass token twice. Mina watched Wren wrap the brass token.\n")
}

func scenesCastRecord() CastRecord {
	return CastRecord{
		Characters: []CastCharacterRecord{
			{
				StableID: "char_mina", LocalKey: "c1", Ordinal: 0, Name: "Mina",
				Evidence: evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1},
				Aliases: []CastAliasRecord{{
					Ordinal: 0, Name: "the ferryman", Context: "office role she inherits",
					Evidence: evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1},
				}},
			},
			{
				StableID: "char_wren", LocalKey: "c2", Ordinal: 1, Name: "Wren",
				Evidence: evidence.Candidate{Quote: "Wren waved from the pier at dawn.", Chapter: 1},
			},
		},
		Threads: []CastThreadRecord{{
			StableID: "thread_token", LocalKey: "t1", Ordinal: 0, Title: "Who left the token?",
			Evidence: evidence.Candidate{Quote: "Wren waved from the pier at dawn.", Chapter: 1},
		}},
		Beats: []CastBeatRecord{{
			StableID: "beat_token", LocalKey: "b1", Ordinal: 0, Title: "Wren wraps the token", Kind: "introduction",
			RevealChapter: 2, CharacterIDs: []string{"char_wren"}, ThreadIDs: []string{"thread_token"},
			Evidence: evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2},
		}},
	}
}

func scenesRecordFixture() ScenesRecord {
	return ScenesRecord{
		Scenes: []SceneRecord{
			{
				StableID: "scene_1", LocalKey: "s1", Ordinal: 0, Location: "ferry office",
				StartEvidence: evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1},
				EndEvidence:   evidence.Candidate{Quote: "Wren waved from the pier at dawn.", Chapter: 1},
				Participants: []SceneParticipantRecord{
					{CharacterID: "char_mina", Role: RolePresent, Ordinal: 0},
					{CharacterID: "char_wren", Role: RoleMention, Ordinal: 1},
				},
			},
			{
				StableID: "scene_2", LocalKey: "s2", Ordinal: 1, Location: "",
				StartEvidence: evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2},
				EndEvidence:   evidence.Candidate{Quote: "Mina watched Wren wrap the brass token.", Chapter: 2},
				Participants: []SceneParticipantRecord{
					{CharacterID: "char_wren", Role: RolePresent, Ordinal: 0},
					{CharacterID: "char_mina", Role: RoleRecollection, Ordinal: 1},
				},
			},
		},
		Relations: []RelationRecord{
			{
				StableID: "rel_1", LocalKey: "r1", Ordinal: 0,
				FromCharacterID: "char_mina", ToCharacterID: "char_wren",
				Kind: RelationMentor, Direction: RelationDirected, SceneID: "scene_1",
				Evidence: evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1},
			},
			{
				StableID: "rel_2", LocalKey: "r2", Ordinal: 1,
				FromCharacterID: "char_mina", ToCharacterID: "char_wren",
				Kind: RelationAlly, Direction: RelationMutual, SceneID: "scene_1",
				Evidence: evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1},
			},
			{
				StableID: "rel_3", LocalKey: "r3", Ordinal: 2,
				FromCharacterID: "char_wren", ToCharacterID: "char_mina",
				Kind: RelationEstranged, Direction: RelationMutual, SceneID: "scene_2",
				Evidence: evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2},
			},
			{
				StableID: "rel_4", LocalKey: "r4", Ordinal: 3,
				FromCharacterID: "char_mina", ToCharacterID: "char_wren",
				Kind: RelationNone, Direction: RelationMutual, SceneID: "",
				Evidence: evidence.Candidate{Quote: "Mina watched Wren wrap the brass token.", Chapter: 2},
			},
		},
	}
}

func scenesSetup(t *testing.T) (*Store, string) {
	t.Helper()
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreateWork(ctx, "alice", "book", scenesWorkText())
	check(t, err)
	aid, err := s.CreateAnalysis(ctx, "alice", w.ID)
	check(t, err)
	if _, err := s.UpsertCast(ctx, "alice", aid, 0, 2, scenesCastRecord()); err != nil {
		t.Fatal(err)
	}
	return s, aid
}

func edgeKinds(edges []StoredRelationEdge) map[string]string {
	out := make(map[string]string)
	for _, e := range edges {
		out[e.Direction+":"+e.FromCharacterID+"->"+e.ToCharacterID] = e.Kind
	}
	return out
}

func TestScenesRoundTripRolesReplayAndAsOfFold(t *testing.T) {
	ctx := t.Context()
	s, aid := scenesSetup(t)
	before := castBytes(t, s, aid)

	stored, err := s.UpsertScenes(ctx, "alice", aid, 0, 2, scenesRecordFixture())
	check(t, err)
	if len(stored.Scenes) != 2 || len(stored.Relations) != 4 {
		t.Fatalf("stored scenes wrong: %+v", stored)
	}
	s1 := stored.Scenes[0]
	if s1.ID != "scene_1" || s1.Location != "ferry office" || s1.StartChapter != 1 ||
		s1.StartPassage == nil || s1.StartEvidenceID == "" || s1.EndPassage == nil {
		t.Fatalf("scene 1 wrong: %+v", s1)
	}
	if len(s1.Participants) != 2 || s1.Participants[0].Role != RolePresent ||
		s1.Participants[1].Role != RoleMention {
		t.Fatalf("scene 1 roles wrong (mention must not become presence): %+v", s1.Participants)
	}
	if stored.Scenes[1].Participants[1].Role != RoleRecollection {
		t.Fatalf("scene 2 roles wrong: %+v", stored.Scenes[1].Participants)
	}
	// Enrichment preserved the published cast exactly.
	if after := castBytes(t, s, aid); string(before) != string(after) {
		t.Fatal("scenes recording mutated cast rows")
	}

	// Identical replay is a no-op with the same IDs/evidence.
	again, err := s.UpsertScenes(ctx, "alice", aid, 0, 2, scenesRecordFixture())
	check(t, err)
	if len(again.Scenes) != 2 || len(again.Relations) != 4 ||
		again.Scenes[0].ID != s1.ID || again.Scenes[0].StartEvidenceID != s1.StartEvidenceID {
		t.Fatalf("replay changed scenes: %+v", again)
	}

	// As-of scene 1: directed mentor and mutual ally coexist.
	fold, err := s.RelationsAsOfScene(ctx, "alice", aid, 0, "scene_1")
	check(t, err)
	if len(fold.Transitions) != 2 {
		t.Fatalf("as-of scene_1 transitions = %+v, want the two scene_1 transitions", fold.Transitions)
	}
	kinds := edgeKinds(fold.Edges)
	if kinds["directed:char_mina->char_wren"] != RelationMentor ||
		kinds["mutual:char_mina->char_wren"] != RelationAlly || len(fold.Edges) != 2 {
		t.Fatalf("as-of scene_1 edges wrong: %+v", fold.Edges)
	}
	// As-of chapter 1 agrees (later transitions excluded).
	byChapter, err := s.RelationsAsOfChapter(ctx, "alice", aid, 0, 1)
	check(t, err)
	if len(byChapter.Transitions) != 2 || len(byChapter.Edges) != 2 {
		t.Fatalf("as-of chapter 1 wrong: %+v", byChapter)
	}

	// As-of scene 2: the mutual edge moved ally -> estranged ->
	// none (ended, so it disappears), while the directed mentor
	// edge persists. Moving backwards above restored the ally.
	fold, err = s.RelationsAsOfScene(ctx, "alice", aid, 0, "scene_2")
	check(t, err)
	if len(fold.Transitions) != 4 {
		t.Fatalf("as-of scene_2 transitions = %d, want 4", len(fold.Transitions))
	}
	kinds = edgeKinds(fold.Edges)
	if len(fold.Edges) != 1 || kinds["directed:char_mina->char_wren"] != RelationMentor {
		t.Fatalf("as-of scene_2 edges wrong (mutual edge should have ended): %+v", fold.Edges)
	}
	byChapter, err = s.RelationsAsOfChapter(ctx, "alice", aid, 0, 2)
	check(t, err)
	if len(byChapter.Edges) != 1 {
		t.Fatalf("as-of chapter 2 edges wrong: %+v", byChapter.Edges)
	}

	// Reads: single scene; ownership and unknowns are ErrNotFound.
	if got, err := s.Scene(ctx, "alice", aid, 0, "scene_2"); err != nil || got.ID != "scene_2" {
		t.Fatal("scene does not resolve", got, err)
	}
	for _, tc := range []struct {
		name string
		fn   func() error
	}{
		{"foreign scenes", func() error { _, err := s.Scenes(ctx, "bob", aid, 0); return err }},
		{"foreign upsert", func() error { _, err := s.UpsertScenes(ctx, "bob", aid, 0, 2, scenesRecordFixture()); return err }},
		{"unknown scene", func() error { _, err := s.Scene(ctx, "alice", aid, 0, "scene_nope"); return err }},
		{"empty scene", func() error { _, err := s.Scene(ctx, "alice", aid, 0, ""); return err }},
		{"unknown as-of scene", func() error { _, err := s.RelationsAsOfScene(ctx, "alice", aid, 0, "scene_nope"); return err }},
		{"foreign as-of scene", func() error { _, err := s.RelationsAsOfScene(ctx, "bob", aid, 0, "scene_1"); return err }},
		{"as-of chapter zero", func() error { _, err := s.RelationsAsOfChapter(ctx, "alice", aid, 0, 0); return err }},
		{"as-of chapter beyond whole work", func() error { _, err := s.RelationsAsOfChapter(ctx, "alice", aid, 0, 99); return err }},
		{"wrong limit scene", func() error { _, err := s.Scene(ctx, "alice", aid, 1, "scene_1"); return err }},
	} {
		if err := tc.fn(); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: %v, want ErrNotFound", tc.name, err)
		}
	}
	// A foreign upsert stored nothing new for bob (already covered
	// above) and alice's layer is untouched.
	if stored, err := s.Scenes(ctx, "alice", aid, 0); err != nil || len(stored.Scenes) != 2 {
		t.Fatalf("alice scenes disturbed: %+v %v", stored, err)
	}
}

// A scene may record no participants (a long book read in parts can have a
// verified range that names nobody in the cast), and a relation effective
// from it stays valid.
func TestScenesParticipantlessSceneKeepsItsRelation(t *testing.T) {
	ctx := t.Context()
	s, aid := scenesSetup(t)
	rec := scenesRecordFixture()
	rec.Scenes[1].Participants = nil
	stored, err := s.UpsertScenes(ctx, "alice", aid, 0, 2, rec)
	check(t, err)
	if len(stored.Scenes) != 2 || len(stored.Scenes[1].Participants) != 0 {
		t.Fatalf("participant-less scene not stored: %+v", stored.Scenes)
	}
	found := false
	for _, r := range stored.Relations {
		if r.ID == "rel_3" {
			found = true
		}
	}
	if !found {
		t.Fatalf("relation effective from a participant-less scene lost: %+v", stored.Relations)
	}
}

func TestScenesRejectionsStoreNothing(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(r *ScenesRecord)
		seed   bool // Insert the fixture record first.
	}{
		{"overlapping scenes", func(r *ScenesRecord) {
			// Scene 2 entirely inside scene 1's chapter-1 span.
			r.Scenes[1].StartEvidence = evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1}
			r.Scenes[1].EndEvidence = evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1}
			r.Scenes[1].Participants = []SceneParticipantRecord{{CharacterID: "char_mina", Role: RolePresent, Ordinal: 0}}
			r.Relations = r.Relations[:2]
			for i := range r.Relations {
				r.Relations[i].SceneID = "scene_1"
			}
		}, false},
		{"reversed anchors", func(r *ScenesRecord) {
			r.Scenes[0].StartEvidence = evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2}
			r.Scenes[0].EndEvidence = evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1}
		}, false},
		{"dangling participant", func(r *ScenesRecord) {
			r.Scenes[0].Participants[0].CharacterID = "char_nope"
		}, false},
		{"invalid role", func(r *ScenesRecord) {
			r.Scenes[0].Participants[0].Role = "attending"
		}, false},
		{"participant not named in scene span", func(r *ScenesRecord) {
			// Shrink scene 1 to Mina's sentence alone: Wren's
			// mention now has zero support in the span.
			r.Scenes[0].EndEvidence = evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1}
		}, false},
		{"overlapping anchor passages", func(r *ScenesRecord) {
			r.Scenes[0].EndEvidence = evidence.Candidate{Quote: "Mina opened the ferry office", Chapter: 1}
		}, false},
		{"scene-less relation endpoint not in quote", func(r *ScenesRecord) {
			// rel_4 is scene-less: its quote must name both
			// parties; this one names only Wren.
			r.Relations[3].Evidence = evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2}
		}, false},
		{"dangling relation party", func(r *ScenesRecord) {
			r.Relations[1].ToCharacterID = "char_nope"
		}, false},
		{"relation to self", func(r *ScenesRecord) {
			r.Relations[1].ToCharacterID = r.Relations[1].FromCharacterID
		}, false},
		{"mutual kind directed", func(r *ScenesRecord) {
			r.Relations[1].Direction = RelationDirected
		}, false},
		{"directed kind mutual", func(r *ScenesRecord) {
			r.Relations[0].Direction = RelationMutual
		}, false},
		{"relation evidence outside its scene", func(r *ScenesRecord) {
			r.Relations[1].Evidence = evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2}
			r.Relations[1].SceneID = "scene_1"
		}, false},
		{"relation unknown scene", func(r *ScenesRecord) {
			r.Relations[1].SceneID = "scene_nope"
		}, false},
		{"relation effective chapter mismatch", func(r *ScenesRecord) {
			r.Relations[1].Chapter = 2 // Scene_1 starts in chapter 1.
		}, false},
		{"unverified scene evidence", func(r *ScenesRecord) {
			r.Scenes[0].StartEvidence.Quote = "Mina sailed beneath a silver moon."
		}, false},
		{"differently recorded scene ID", func(r *ScenesRecord) {
			r.Scenes[0].Location = "somewhere else"
		}, true},
		{"differently recorded relation ID", func(r *ScenesRecord) {
			r.Relations[1].Kind = RelationEnemy
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, aid := scenesSetup(t)
			if tc.seed {
				if _, err := s.UpsertScenes(ctx, "alice", aid, 0, 2, scenesRecordFixture()); err != nil {
					t.Fatal(err)
				}
			}
			rec := scenesRecordFixture()
			tc.mutate(&rec)
			if _, err := s.UpsertScenes(ctx, "alice", aid, 0, 2, rec); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
			stored, err := s.Scenes(ctx, "alice", aid, 0)
			check(t, err)
			want := 0
			if tc.seed {
				want = 2
			}
			if len(stored.Scenes) != want {
				t.Fatalf("rejected write left scenes: %+v, want %d scenes", stored.Scenes, want)
			}
		})
	}
}

// Cast-replace invalidation at the store layer: an identical-ID
// replay preserves the scenes layer; changing a character ID
// deletes scenes/relations (they reference the vanished ID).
func TestScenesCastReplaceInvalidation(t *testing.T) {
	ctx := t.Context()
	s, aid := scenesSetup(t)
	if _, err := s.UpsertScenes(ctx, "alice", aid, 0, 2, scenesRecordFixture()); err != nil {
		t.Fatal(err)
	}
	// Identical cast replay preserves scenes.
	if _, err := s.UpsertCast(ctx, "alice", aid, 0, 2, scenesCastRecord()); err != nil {
		t.Fatal(err)
	}
	if stored, err := s.Scenes(ctx, "alice", aid, 0); err != nil || len(stored.Scenes) != 2 || len(stored.Relations) != 4 {
		t.Fatalf("identical cast replay lost scenes: %+v %v", stored, err)
	}
	// Relabel Wren (and the beat referencing her).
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
	stored, err := s.Scenes(ctx, "alice", aid, 0)
	check(t, err)
	if len(stored.Scenes) != 0 || len(stored.Relations) != 0 {
		t.Fatalf("character ID change left dangling scenes: %+v", stored)
	}
	if _, err := s.RelationsAsOfScene(ctx, "alice", aid, 0, "scene_1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("invalidated scene resolved in as-of fold", err)
	}
	// The new fixture records cleanly against the new cast IDs.
	fresh := scenesRecordFixture()
	for i := range fresh.Scenes {
		for j := range fresh.Scenes[i].Participants {
			if fresh.Scenes[i].Participants[j].CharacterID == "char_wren" {
				fresh.Scenes[i].Participants[j].CharacterID = "char_wren_new"
			}
		}
	}
	for i := range fresh.Relations {
		if fresh.Relations[i].FromCharacterID == "char_wren" {
			fresh.Relations[i].FromCharacterID = "char_wren_new"
		}
		if fresh.Relations[i].ToCharacterID == "char_wren" {
			fresh.Relations[i].ToCharacterID = "char_wren_new"
		}
	}
	if _, err := s.UpsertScenes(ctx, "alice", aid, 0, 2, fresh); err != nil {
		t.Fatal("re-recording against relabelled cast failed", err)
	}
}

// F3 (store layer): a kind/direction-corrupt latest transition is
// dropped by validFoldTransitions and the fold recomputes from the
// survivors, restoring the earlier ally edge.
func TestScenesFoldDropsCorruptKindPairing(t *testing.T) {
	ctx := t.Context()
	s, aid := scenesSetup(t)
	rec := scenesRecordFixture()
	rec.Relations = rec.Relations[:3] // mentor directed, ally, estranged (no 'none').
	if _, err := s.UpsertScenes(ctx, "alice", aid, 0, 2, rec); err != nil {
		t.Fatal(err)
	}
	wr := s.DB().Writer()
	if _, err := wr.ExecContext(ctx, `PRAGMA ignore_check_constraints=ON`); err != nil {
		t.Fatal(err)
	}
	if _, err := wr.ExecContext(ctx, `UPDATE relationship_changes SET kind='mentor', direction='mutual' WHERE analysis_id=? AND stable_id='rel_3'`, aid); err != nil {
		t.Fatalf("corrupting update failed: %v", err)
	}
	if _, err := wr.ExecContext(ctx, `PRAGMA ignore_check_constraints=OFF`); err != nil {
		t.Fatal(err)
	}
	fold, err := s.RelationsAsOfChapter(ctx, "alice", aid, 0, 2)
	check(t, err)
	for _, tr := range fold.Transitions {
		if tr.ID == "rel_3" {
			t.Fatalf("corrupt transition survived the fold filter: %+v", tr)
		}
	}
	kinds := edgeKinds(fold.Edges)
	if kinds["mutual:char_mina->char_wren"] != RelationAlly {
		t.Fatalf("edges after corrupt filter = %+v, want earlier ally restored", fold.Edges)
	}
	if kinds["directed:char_mina->char_wren"] != RelationMentor || len(fold.Edges) != 2 {
		t.Fatalf("edges wrong: %+v", fold.Edges)
	}
}

// F5: the migration's kind/direction CHECK pairing rejects a
// mentor+mutual row at SQL level (and accepts directed 'none').
func TestScenesKindDirectionCheckConstraint(t *testing.T) {
	ctx := t.Context()
	s, aid := scenesSetup(t)
	stored, err := s.UpsertScenes(ctx, "alice", aid, 0, 2, scenesRecordFixture())
	check(t, err)
	var evidenceID string
	for _, r := range stored.Relations {
		if r.ID == "rel_2" {
			evidenceID = r.EvidenceID
		}
	}
	if evidenceID == "" {
		t.Fatal("setup: rel_2 evidence missing")
	}
	wr := s.DB().Writer()
	if _, err := wr.ExecContext(ctx, `INSERT INTO relationship_changes
		(analysis_id,through_chapter,stable_id,local_key,ordinal,from_character_id,to_character_id,kind,direction,scene_id,chapter,evidence_id,stage_revision)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		aid, 0, "rel_bad", "rbad", 90, "char_mina", "char_wren", "mentor", "mutual", "", 1, evidenceID, 0); err == nil {
		t.Fatal("mentor+mutual row inserted past the CHECK pairing")
	}
	if _, err := wr.ExecContext(ctx, `INSERT INTO relationship_changes
		(analysis_id,through_chapter,stable_id,local_key,ordinal,from_character_id,to_character_id,kind,direction,scene_id,chapter,evidence_id,stage_revision)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		aid, 0, "rel_ok_none", "rok", 91, "char_mina", "char_wren", "none", "directed", "", 1, evidenceID, 0); err != nil {
		t.Fatal("directed none row rejected by CHECK pairing: ", err)
	}
}
