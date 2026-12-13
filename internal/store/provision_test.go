package store

import (
	"errors"
	"sync"
	"testing"
)

// T8.2: provisioning is get-or-create bound to (owner, session, work).
func TestProvisionAnalysisBoundToSession(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	source := []byte("Chapter 1\nHello.")
	private, err := s.CreateWork(ctx, "alice", "private", source)
	check(t, err)
	public, err := s.CreatePublicEdition(ctx, "publisher", "public", source)
	check(t, err)

	aliceSession, err := s.CreateSession(ctx, "alice", private.ID)
	check(t, err)
	id1, created, err := s.ProvisionAnalysis(ctx, "alice", private.ID, aliceSession)
	check(t, err)
	if !created || id1 == "" {
		t.Fatalf("first provision = %q created=%v, want a new row", id1, created)
	}
	idAgain, created, err := s.ProvisionAnalysis(ctx, "alice", private.ID, aliceSession)
	check(t, err)
	if created || idAgain != id1 {
		t.Fatalf("repeat provision = %q created=%v, want same row %q", idAgain, created, id1)
	}

	// A second session of the same owner on the same work is a
	// distinct binding and gets its own analysis.
	aliceSession2, err := s.CreateSession(ctx, "alice", private.ID)
	check(t, err)
	id2, created, err := s.ProvisionAnalysis(ctx, "alice", private.ID, aliceSession2)
	check(t, err)
	if !created || id2 == id1 {
		t.Fatalf("second session provision = %q created=%v, want a distinct row", id2, created)
	}

	// Concurrent provisions for one session converge on one row.
	bobSession, err := s.CreateSession(ctx, "bob", public.ID)
	check(t, err)
	var wg sync.WaitGroup
	ids := make(chan string, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, _, err := s.ProvisionAnalysis(ctx, "bob", public.ID, bobSession)
			if err != nil {
				t.Error(err)
				return
			}
			ids <- id
		}()
	}
	wg.Wait()
	close(ids)
	var rows int
	err = s.db.Reader().QueryRowContext(ctx,
		`SELECT count(*) FROM analyses WHERE owner='bob' AND session_id=? AND work_id=?`,
		bobSession, public.ID).Scan(&rows)
	check(t, err)
	if rows != 1 {
		t.Fatalf("concurrent provisions left %d bound rows, want exactly 1", rows)
	}
	first := ""
	for id := range ids {
		if id == "" {
			t.Fatal("concurrent provision returned an empty id")
		}
		if first == "" {
			first = id
		} else if id != first {
			t.Fatalf("concurrent provisions diverged: %q vs %q", id, first)
		}
	}

	// Foreign session, cross-work session and a non-owner's private
	// work are indistinguishable not-founds.
	denied := func(owner, workID, sessionID string) {
		t.Helper()
		if _, _, err := s.ProvisionAnalysis(ctx, owner, workID, sessionID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("ProvisionAnalysis(%q,%q,%q): err=%v, want ErrNotFound", owner, workID, sessionID, err)
		}
	}
	denied("mallory", private.ID, aliceSession)    // session belongs to alice
	denied("alice", public.ID, aliceSession)       // session names the private work
	denied("bob", private.ID, bobSession)          // bob has no session on the private work
	denied("alice", private.ID, "no-such-session") // unknown session
	denied("alice", "no-such-work", aliceSession)  // unknown work

	// Legacy unbound analyses keep working beside provisioned ones.
	legacy, err := s.CreateAnalysis(ctx, "alice", private.ID)
	check(t, err)
	if legacy == id1 || legacy == id2 {
		t.Fatalf("legacy analysis %q collided with a provisioned row", legacy)
	}
	if _, err := s.Snapshot(ctx, "alice", legacy); err != nil {
		t.Fatal(err)
	}
}
