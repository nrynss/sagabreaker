package atlas

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

// B1 regression (1): a second analysis under the same owner sharing
// the cache key reuses the maker's provider call but publishes with
// its own analysis-salted IDs.
func TestSecondAnalysisSameOwnerPublishesOwnIDs(t *testing.T) {
	ft := &fakeTransport{handler: bellHandler(t)}
	h := newHarness(t, ft)
	workID, analysis1, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	analysis2, err := h.db.CreateAnalysis(ctx, "alice", workID)
	if err != nil {
		t.Fatal(err)
	}

	res1, err := h.svc.Run(ctx, "alice", analysis1, session)
	if err != nil {
		t.Fatal(err)
	}
	res2, err := h.svc.Run(ctx, "alice", analysis2, session)
	if err != nil {
		t.Fatal("second analysis run rejected maker's published bytes", err)
	}
	if ft.count() != 1 {
		t.Fatalf("provider calls = %d, want one shared maker", ft.count())
	}
	if !res2.CacheHit {
		t.Fatal("second analysis was not a cache hit")
	}
	if len(res2.Overview.Characters) != len(res1.Overview.Characters) {
		t.Fatal("second analysis cast size differs")
	}
	for i, c := range res2.Overview.Characters {
		if c.ID == res1.Overview.Characters[i].ID {
			t.Fatalf("second analysis reused maker's salted ID %s", c.ID)
		}
		got, err := h.svc.Character(ctx, "alice", analysis2, 0, c.ID)
		if err != nil || got.ID != c.ID {
			t.Fatalf("second analysis ID %s does not resolve in its own analysis: %v", c.ID, err)
		}
	}
	// Maker's cast is untouched.
	got1, err := h.svc.Get(ctx, "alice", analysis1, 0)
	if err != nil || !reflect.DeepEqual(got1, res1.Overview) {
		t.Fatal("first analysis cast changed by second analysis", err)
	}
	// Foreign resolution stays closed.
	if _, err := h.svc.Character(ctx, "alice", analysis1, 0, res2.Overview.Characters[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("second analysis ID resolved in first analysis", err)
	}
}

// B1 regression (2): public whole-work sharing across owners.
func TestPublicCrossOwnerWholeWorkPublishesOwnIDs(t *testing.T) {
	ft := &fakeTransport{handler: bellHandler(t)}
	h := newHarness(t, ft)
	ctx := t.Context()
	w, err := h.db.CreatePublicEdition(ctx, "publisher", "pub", bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.IndexWork(ctx, "publisher", w.ID); err != nil {
		t.Fatal(err)
	}
	mk := func(owner string) (string, string) {
		session, err := h.db.CreateSession(ctx, owner, w.ID)
		if err != nil {
			t.Fatal(err)
		}
		analysisID, err := h.db.CreateAnalysis(ctx, owner, w.ID)
		if err != nil {
			t.Fatal(err)
		}
		return session, analysisID
	}
	aliceSession, aliceAnalysis := mk("alice")
	bobSession, bobAnalysis := mk("bob")

	alice, err := h.svc.Run(ctx, "alice", aliceAnalysis, aliceSession)
	if err != nil {
		t.Fatal(err)
	}
	bob, err := h.svc.Run(ctx, "bob", bobAnalysis, bobSession)
	if err != nil {
		t.Fatal("cross-owner public run rejected maker's published bytes", err)
	}
	if ft.count() != 1 {
		t.Fatalf("provider calls = %d, want one shared public maker", ft.count())
	}
	if !bob.CacheHit {
		t.Fatal("bob run was not a cache hit")
	}
	for i, c := range bob.Overview.Characters {
		if c.ID == alice.Overview.Characters[i].ID {
			t.Fatalf("bob reused alice's salted ID %s", c.ID)
		}
		if _, err := h.svc.Character(ctx, "bob", bobAnalysis, 0, c.ID); err != nil {
			t.Fatalf("bob ID %s does not resolve in bob's analysis: %v", c.ID, err)
		}
	}
	gotAlice, err := h.svc.Get(ctx, "alice", aliceAnalysis, 0)
	if err != nil || !reflect.DeepEqual(gotAlice, alice.Overview) {
		t.Fatal("alice cast changed by bob's run", err)
	}
	if _, err := h.svc.Character(ctx, "alice", aliceAnalysis, 0, bob.Overview.Characters[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("bob ID resolved in alice's analysis", err)
	}
}

// B1 regression (3): committed-row replay stays strict — tampered
// published bytes are rejected, never transformed or healed at Run.
func TestCommittedTamperedProjectionRejectedStrict(t *testing.T) {
	ft := &fakeTransport{handler: bellHandler(t)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()

	res, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || len(snap.Stages) != 1 {
		t.Fatal(snap, err)
	}
	tampered := strings.Replace(string(snap.Stages[0].Projection),
		res.Overview.Characters[0].ID, "char_00000000000000000000000000000000", 1)
	if tampered == string(snap.Stages[0].Projection) {
		t.Fatal("tamper did not change bytes")
	}
	if _, err := h.db.DB().Writer().ExecContext(ctx,
		`UPDATE analysis_jobs SET projection=? WHERE id=?`, []byte(tampered), res.JobID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); !errors.Is(err, savant.ErrOutput) {
		t.Fatalf("tampered committed replay err = %v, want savant.ErrOutput", err)
	}
	if ft.count() != 1 {
		t.Fatal("strict replay dispatched a provider call", ft.count())
	}
	snap2, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || snap2.Revision != res.Revision {
		t.Fatal("tampered replay published a new revision", snap2, err)
	}
}

// Heal scope: partial casts (row-count mismatch) and stale casts
// (stage revision behind) are fully re-materialized by Get.
func TestGetHealsPartialAndStaleCast(t *testing.T) {
	ft := &fakeTransport{handler: bellHandler(t)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()

	res, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	// Partial: delete one beat row.
	if _, err := h.db.DB().Writer().ExecContext(ctx,
		`DELETE FROM beats WHERE analysis_id=? AND stable_id=?`, analysisID, res.Overview.Beats[0].ID); err != nil {
		t.Fatal(err)
	}
	got, err := h.svc.Get(ctx, "alice", analysisID, 0)
	if err != nil || !reflect.DeepEqual(got, res.Overview) {
		t.Fatal("partial cast not healed to full overview", err)
	}
	if ft.count() != 1 {
		t.Fatal("partial heal dispatched a provider call", ft.count())
	}
	// Stale: rewind the recorded stage revision.
	if _, err := h.db.DB().Writer().ExecContext(ctx,
		`UPDATE characters SET stage_revision=0 WHERE analysis_id=?`, analysisID); err != nil {
		t.Fatal(err)
	}
	got, err = h.svc.Get(ctx, "alice", analysisID, 0)
	if err != nil || !reflect.DeepEqual(got, res.Overview) {
		t.Fatal("stale cast not healed", err)
	}
	stored, err := h.db.Cast(ctx, "alice", analysisID, 0)
	if err != nil || stored.StageRevision != res.Revision {
		t.Fatalf("healed cast revision = %d, want %d (%v)", stored.StageRevision, res.Revision, err)
	}
	if ft.count() != 1 {
		t.Fatal("stale heal dispatched a provider call", ft.count())
	}
}

// Anchor probe: a prefixed quote reaching the same absolute token
// position derives the same ID (single absolute position seed).
func TestPrefixedQuoteSameAbsoluteAnchor(t *testing.T) {
	h := newHarness(t, &fakeTransport{handler: bellHandler(t)})
	_, analysisID, _ := h.book(t, "alice", bellSource(t))
	d := mustDoc(t, h, "alice", analysisID)

	ovShort, _, _, err := parseCandidate(analysisID, d, 2, mustRaw(t, bellCandidate(2)))
	if err != nil {
		t.Fatal(err)
	}
	prefixed := bellCandidate(2)
	prefixed.Characters[0].FirstQuote = "At low tide, Mina opened the ferry office for the first time in eleven years."
	ovPre, _, _, err := parseCandidate(analysisID, d, 2, mustRaw(t, prefixed))
	if err != nil {
		t.Fatal(err)
	}
	minaShort, _ := findChar(ovShort, "Mina")
	minaPre, _ := findChar(ovPre, "Mina")
	if minaShort.ID == "" || minaShort.ID != minaPre.ID {
		t.Fatalf("prefixed quote changed ID at same absolute anchor: %q vs %q", minaShort.ID, minaPre.ID)
	}
}
