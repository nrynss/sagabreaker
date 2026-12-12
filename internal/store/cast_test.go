package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/nrynss/sagabreaker/internal/evidence"
)

func castFixture(t *testing.T) (*Store, string, string) {
	t.Helper()
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreateWork(ctx, "alice", "book",
		[]byte("Chapter I\nMina opened the ferry office at dawn.\nChapter II\nWren wrapped the brass token twice.\n"))
	check(t, err)
	aid, err := s.CreateAnalysis(ctx, "alice", w.ID)
	check(t, err)
	return s, w.ID, aid
}

func castRecordFixture() CastRecord {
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
				StableID: "char_wren", LocalKey: "c2", Ordinal: 1, Name: "Wren", Unresolved: true,
				Evidence: evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2},
			},
		},
		Threads: []CastThreadRecord{{
			StableID: "thread_token", LocalKey: "t1", Ordinal: 0, Title: "Who left the token?",
			Evidence: evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2},
		}},
		Beats: []CastBeatRecord{{
			StableID: "beat_token", LocalKey: "b1", Ordinal: 0, Title: "Wren wraps the token", Kind: "introduction",
			RevealChapter: 2, CharacterIDs: []string{"char_wren"}, ThreadIDs: []string{"thread_token"},
			Evidence: evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2},
		}},
	}
}

func TestCastRoundTripReplayAndOwnership(t *testing.T) {
	ctx := t.Context()
	s, _, aid := castFixture(t)
	rec := castRecordFixture()

	empty := sha256.Sum256(nil)
	if got, err := s.CastRegistryHash(ctx, "alice", aid, 0); err != nil || got != hex.EncodeToString(empty[:]) {
		t.Fatalf("empty registry hash = %q, %v", got, err)
	}
	stored, err := s.UpsertCast(ctx, "alice", aid, 0, 2, rec)
	check(t, err)
	if stored.Through != 0 || len(stored.Characters) != 2 || len(stored.Beats) != 1 || len(stored.Threads) != 1 {
		t.Fatal(stored)
	}
	mina := stored.Characters[0]
	if mina.ID != "char_mina" || mina.FirstChapter != 1 || mina.FirstEvidenceID == "" ||
		mina.FirstPassage == nil || mina.FirstPassage.Highlight != "Mina opened the ferry office at dawn." {
		t.Fatal(mina)
	}
	if len(mina.Aliases) != 1 || mina.Aliases[0].Name != "the ferryman" || mina.Aliases[0].EvidenceID == "" {
		t.Fatal(mina.Aliases)
	}
	if !stored.Characters[1].Unresolved {
		t.Fatal("unresolved flag lost")
	}
	if len(stored.Beats[0].CharacterIDs) != 1 || stored.Beats[0].CharacterIDs[0] != "char_wren" ||
		len(stored.Beats[0].ThreadIDs) != 1 || stored.Beats[0].ThreadIDs[0] != "thread_token" {
		t.Fatal(stored.Beats)
	}
	counts, err := s.EvidenceCounts(ctx, "alice", aid, 2)
	check(t, err)
	if counts.Exact != 2 {
		t.Fatalf("evidence rows = %+v, want two distinct passages reused", counts)
	}

	// Replay: full replace reuses the same evidence rows and IDs.
	again, err := s.UpsertCast(ctx, "alice", aid, 0, 2, rec)
	check(t, err)
	if again.Characters[0].FirstEvidenceID != mina.FirstEvidenceID {
		t.Fatal("replay minted a new evidence ID")
	}
	counts, err = s.EvidenceCounts(ctx, "alice", aid, 2)
	check(t, err)
	if counts.Exact != 2 {
		t.Fatalf("replay duplicated evidence: %+v", counts)
	}

	// Registry: own limit excluded, other limits counted.
	if got, err := s.CastRegistryHash(ctx, "alice", aid, 0); err != nil || got != hex.EncodeToString(empty[:]) {
		t.Fatal("own-limit cast changed replay registry", got, err)
	}
	if got, err := s.CastRegistryHash(ctx, "alice", aid, 2); err != nil || got == hex.EncodeToString(empty[:]) {
		t.Fatal("other-limit registry hash did not change", got, err)
	}

	// Foreign and unknown reads are indistinguishable.
	for _, tc := range []struct {
		owner, analysis, id string
		through             int
	}{
		{"bob", aid, "char_mina", 0},
		{"alice", "no-such-analysis", "char_mina", 0},
		{"alice", aid, "char_unknown", 0},
		{"alice", aid, "", 0},
		{"alice", aid, "char_mina", 1},
	} {
		if _, err := s.Character(ctx, tc.owner, tc.analysis, tc.through, tc.id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%+v: %v, want ErrNotFound", tc, err)
		}
	}
	if _, err := s.Cast(ctx, "bob", aid, 0); !errors.Is(err, ErrNotFound) {
		t.Fatal("foreign cast resolved", err)
	}

	// M4: a duplicate evidence row inserted afterwards (VerifyEvidence)
	// must not churn the cast's referenced evidence ID on replay.
	if _, err := s.VerifyEvidence(ctx, "alice", aid, 2,
		evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1}); err != nil {
		t.Fatal(err)
	}
	afterDup, err := s.UpsertCast(ctx, "alice", aid, 0, 2, rec)
	check(t, err)
	if afterDup.Characters[0].FirstEvidenceID != mina.FirstEvidenceID {
		t.Fatal("evidence ID churned after duplicate insert", afterDup.Characters[0].FirstEvidenceID, mina.FirstEvidenceID)
	}

	// An unverified candidate stores nothing and keeps the old cast.
	bad := castRecordFixture()
	bad.Characters[0].Evidence.Quote = "Mina sailed beneath a silver moon."
	if _, err := s.UpsertCast(ctx, "alice", aid, 0, 2, bad); !errors.Is(err, ErrInvalid) {
		t.Fatal("unverified cast accepted", err)
	}
	still, err := s.Cast(ctx, "alice", aid, 0)
	check(t, err)
	if still.Characters[0].ID != "char_mina" {
		t.Fatal("failed upsert disturbed the stored cast")
	}
}

func TestCastStoreInvariants(t *testing.T) {
	ctx := t.Context()
	s, _, aid := castFixture(t)

	cases := []struct {
		name              string
		mutate            func(r *CastRecord)
		through, resolved int
	}{
		{"alias cap exceeded", func(r *CastRecord) {
			for len(r.Characters[0].Aliases) <= MaxCastAliases {
				i := len(r.Characters[0].Aliases)
				r.Characters[0].Aliases = append(r.Characters[0].Aliases, CastAliasRecord{
					Ordinal: i, Name: "alias-" + string(rune('a'+i)), Context: "x",
					Evidence: evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1},
				})
			}
		}, 0, 2},
		{"normalized duplicate aliases", func(r *CastRecord) {
			r.Characters[0].Aliases = append(r.Characters[0].Aliases, CastAliasRecord{
				Ordinal: 1, Name: "THE FERRYMAN", Context: "dup",
				Evidence: evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1},
			})
		}, 0, 2},
		{"alias equals canonical name", func(r *CastRecord) {
			r.Characters[0].Aliases[0].Name = "mina"
		}, 0, 2},
		{"negative character ordinal", func(r *CastRecord) {
			r.Characters[0].Ordinal = -1
		}, 0, 2},
		{"negative alias ordinal", func(r *CastRecord) {
			r.Characters[0].Aliases[0].Ordinal = -2
		}, 0, 2},
		{"negative beat ordinal", func(r *CastRecord) {
			r.Beats[0].Ordinal = -1
		}, 0, 2},
		{"whole-work resolved mismatch", func(r *CastRecord) {}, 0, 1},
		{"explicit resolved mismatch", func(r *CastRecord) {}, 1, 2},
		{"reveal before evidence", func(r *CastRecord) {
			r.Beats[0].RevealChapter = 1
		}, 0, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := castRecordFixture()
			tc.mutate(&rec)
			if _, err := s.UpsertCast(ctx, "alice", aid, tc.through, tc.resolved, rec); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
	if _, err := s.Cast(ctx, "alice", aid, 0); !errors.Is(err, ErrNotFound) {
		t.Fatal("invalid invariant casts were stored", err)
	}
	// EvidenceByPassage resolves the anchor of a recorded passage.
	stored, err := s.UpsertCast(ctx, "alice", aid, 0, 2, castRecordFixture())
	check(t, err)
	p := stored.Characters[0].FirstPassage
	eid, err := s.EvidenceByPassage(ctx, "alice", aid, 2, p.Chapter, p.Original.Start, p.Original.End, p.Normalized.Start, p.Normalized.End)
	check(t, err)
	if eid != stored.Characters[0].FirstEvidenceID {
		t.Fatal("anchor did not resolve to recorded evidence", eid)
	}
	if _, err := s.EvidenceByPassage(ctx, "bob", aid, 2, p.Chapter, p.Original.Start, p.Original.End, p.Normalized.Start, p.Normalized.End); !errors.Is(err, ErrNotFound) {
		t.Fatal("foreign anchor resolved", err)
	}
}
