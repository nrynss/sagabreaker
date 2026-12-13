package store

import (
	"errors"
	"testing"
)

// TestPublishWorkOwnershipAndIdempotence (T9.2): only the exact
// owner's publish flips public=1 (idempotently), after which any
// owner can read the work; foreign, missing and erasing cases are
// all ErrNotFound.
func TestPublishWorkOwnershipAndIdempotence(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreateWork(ctx, "alice", "Mine", []byte("secret book"))
	check(t, err)

	if _, err := s.PublishWork(ctx, "", w.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty account: %v", err)
	}
	if _, err := s.PublishWork(ctx, "alice", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty work: %v", err)
	}
	if _, err := s.PublishWork(ctx, "bob", w.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign publish: %v, want ErrNotFound", err)
	}
	if _, err := s.PublishWork(ctx, "alice", "missing-work"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing publish: %v, want ErrNotFound", err)
	}
	if got, err := s.Work(ctx, "alice", w.ID); err != nil || got.Public {
		t.Fatalf("after refused publishes: %+v err=%v", got, err)
	}
	if _, err := s.Work(ctx, "bob", w.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob before publish: %v, want ErrNotFound", err)
	}

	already, err := s.PublishWork(ctx, "alice", w.ID)
	check(t, err)
	if already {
		t.Fatal("first publish reported already=true")
	}
	got, err := s.Work(ctx, "bob", w.ID)
	check(t, err)
	if !got.Public {
		t.Fatal("work not public after publish")
	}
	if _, err := s.Original(ctx, "bob", w.ID); err != nil {
		t.Fatalf("bob original after publish: %v", err)
	}

	already, err = s.PublishWork(ctx, "alice", w.ID)
	check(t, err)
	if !already {
		t.Fatal("repeat publish reported already=false")
	}
}

// TestPublishWorkRefusesErasing (T9.2): a work whose erasure has
// begun cannot be published — neither while its private erasure is
// in progress nor under a non-done public-reader erasure.
func TestPublishWorkRefusesErasing(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreateWork(ctx, "alice", "Mine", []byte("secret book"))
	check(t, err)
	if _, err := s.BeginErase(ctx, "alice", w.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PublishWork(ctx, "alice", w.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("publish erasing private work: %v, want ErrNotFound", err)
	}

	pub, err := s.CreatePublicEdition(ctx, "carol", "Pub", []byte("public book"))
	check(t, err)
	if _, err := s.BeginErase(ctx, "dave", pub.ID); err != nil {
		t.Fatal(err)
	}
	// Dave is a mid-erasure public reader, not the owner: either way
	// the publish must be the indistinguishable refusal.
	if _, err := s.PublishWork(ctx, "dave", pub.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("publish mid-erasure: %v, want ErrNotFound", err)
	}
}

// TestListPublicWorksIgnoresOtherOwnersEraseOps (T9.3 round 2):
// one reader's in-progress footprint erasure on a public edition
// must not hide the edition from the anonymous public shelf; only
// the edition's own erasing flag (and private works) exclude it.
func TestListPublicWorksIgnoresOtherOwnersEraseOps(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	pub, err := s.CreatePublicEdition(ctx, "carol", "Pub", []byte("Chapter I\npublic book"))
	check(t, err)
	if _, err := s.IndexWork(ctx, "carol", pub.ID); err != nil {
		t.Fatal(err)
	}
	priv, err := s.CreateWork(ctx, "alice", "Mine", []byte("Chapter I\nsecret"))
	check(t, err)
	if _, err := s.BeginErase(ctx, "dave", pub.ID); err != nil {
		t.Fatal(err)
	}
	works, err := s.ListPublicWorks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(works) != 1 || works[0].ID != pub.ID || works[0].ChapterCount != 1 {
		t.Fatalf("shelf = %+v, want only the public edition despite dave's erase op", works)
	}
	if priv.Public {
		t.Fatal("fixture error: private work marked public")
	}
}

// TestPublishThenEraseKeepsEditionForOthers (T9.2): a user-published
// work erases exactly like a corpus public edition — the publisher's
// footprint (analyses/sessions) goes, the works row, blob and other
// readers stay.
func TestPublishThenEraseKeepsEditionForOthers(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreateWork(ctx, "alice", "Mine", []byte("secret book"))
	check(t, err)
	if _, err := s.PublishWork(ctx, "alice", w.ID); err != nil {
		t.Fatal(err)
	}
	aliceSession, err := s.CreateSession(ctx, "alice", w.ID)
	check(t, err)
	aliceAnalysis, err := s.CreateAnalysis(ctx, "alice", w.ID)
	check(t, err)
	bobSession, err := s.CreateSession(ctx, "bob", w.ID)
	check(t, err)
	bobAnalysis, err := s.CreateAnalysis(ctx, "bob", w.ID)
	check(t, err)
	_ = aliceSession
	_ = bobSession

	op, err := s.BeginErase(ctx, "alice", w.ID)
	check(t, err)
	if op.Kind != EraseKindPublicReader || !op.Public {
		t.Fatalf("publisher erase kind = %+v, want public_reader", op)
	}
	check(t, s.DeleteEraseRows(ctx, op))
	check(t, s.FinishErase(ctx, op.ID))

	// The publisher's analyses are gone; bob's and the edition stay.
	if _, err := s.Snapshot(ctx, "alice", aliceAnalysis); !errors.Is(err, ErrNotFound) {
		t.Fatalf("alice snapshot after erase: %v, want ErrNotFound", err)
	}
	if _, err := s.Snapshot(ctx, "bob", bobAnalysis); err != nil {
		t.Fatalf("bob snapshot after publisher erase: %v", err)
	}
	if got, err := s.Work(ctx, "bob", w.ID); err != nil || !got.Public {
		t.Fatalf("bob work after publisher erase: %+v err=%v", got, err)
	}
	if _, err := s.Original(ctx, "carol", w.ID); err != nil {
		t.Fatalf("third reader original after publisher erase: %v", err)
	}
}
