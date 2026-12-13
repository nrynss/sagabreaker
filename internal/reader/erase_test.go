package reader_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/store"
)

func TestRevokeWorkCancelsOnlyThatOwnersViews(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	first, second := fixture(t, db) // public edition, owner = scope_test owner
	r := reader.New(db)
	victim := open(t, r, first)
	survivor := open(t, r, second)
	otherWorkSession := first
	_ = otherWorkSession

	r.RevokeWork(owner, victim.Scope().WorkID)
	if err := victim.Check(); !errors.Is(err, store.ErrErased) {
		t.Fatalf("revoked view Check: %v, want ErrErased", err)
	}
	select {
	case <-victim.Context().Done():
	default:
		t.Fatal("revoked view context is still live")
	}
	// The second session is on the same work, so it is revoked too:
	// revocation is per owner+work, not per session.
	if err := survivor.Check(); !errors.Is(err, store.ErrErased) {
		t.Fatalf("same-work survivor Check: %v, want ErrErased", err)
	}
	// A different owner is untouched by a RevokeWork for this owner:
	// revoke again under a foreign owner name and confirm a fresh
	// view under the real owner still opens (the durable store has
	// no erasure operation here -- RevokeWork is only the in-process
	// liveness half).
	r.RevokeWork("someone-else", victim.Scope().WorkID)
	fresh, err := r.Open(ctx, owner, first)
	check(t, err)
	defer fresh.Close()
	check(t, fresh.Check())
}

// A recap generation that commits before revocation but returns
// after it must be refused for BOTH the leader and a coalesced
// waiter: the leader's final view check and the waiter's own-view
// re-check are the gates.
func TestRecapLeaderAndWaiterRefusedAfterEraseRacesCommit(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	ft := &recapTransport{handler: stageHandler(restrictedCandidateJSON, wholeCandidateJSON)}
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
	r, svc := setupRecap(t, db, ft, fake)
	in := bell(t, db, r)
	fake.byThrough[2] = restrictedProjection(t, db, in.WorkID)
	analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)

	committed := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	svc.SetStageCommitHookForTest(func() {
		once.Do(func() { close(committed) })
		<-release
	})

	type genResult struct {
		res reader.RecapResult
		err error
	}
	leaderCh := make(chan genResult, 1)
	go func() {
		res, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k-leader")
		leaderCh <- genResult{res, err}
	}()
	select {
	case <-committed:
	case <-time.After(10 * time.Second):
		t.Fatal("leader never committed its recap stage")
	}

	// The stage committed before revocation (revision visible now).
	rows, err := db.StageJobs(ctx, owner, analysisID, 2)
	check(t, err)
	committedOK := false
	for _, row := range rows {
		if row.Stage == reader.RecapStageName && row.Revision > 0 {
			committedOK = true
		}
	}
	if !committedOK {
		t.Fatalf("recap stage not committed at hook time: %+v", rows)
	}

	waiterCh := make(chan genResult, 1)
	go func() {
		res, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k-waiter")
		waiterCh <- genResult{res, err}
	}()
	// Give the waiter time to open its view and join the leader's
	// flight while the leader is blocked in the hook.
	time.Sleep(250 * time.Millisecond)

	// Revoke durably and in-process, exactly as Eraser.Erase's first
	// step does, then let the leader finish building its result.
	if _, err := db.BeginErase(ctx, owner, in.WorkID); err != nil {
		check(t, err)
	}
	r.RevokeWork(owner, in.WorkID)
	close(release)

	for name, ch := range map[string]chan genResult{"leader": leaderCh, "waiter": waiterCh} {
		select {
		case got := <-ch:
			if !errors.Is(got.err, store.ErrErased) {
				t.Fatalf("%s: err = %v, want ErrErased (no result may be served)", name, got.err)
			}
			if got.res.Recap.WorkID != "" {
				t.Fatalf("%s: got a recap for an erased work: %+v", name, got.res.Recap)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s never returned", name)
		}
	}
}
