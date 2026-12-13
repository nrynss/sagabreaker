package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"testing"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func library(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(t.Context(), dir)
	check(t, err)
	t.Cleanup(func() { check(t, s.Close()) })
	return s
}

func TestReopen(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	s := library(t, dir)
	const owner = "Alice"
	source := []byte("First\r\nLúcia\r\n")
	work, err := s.CreateWork(ctx, owner, "Private", source)
	check(t, err)
	if work.Public || work.SizeBytes != len(source) || len(work.EditionHash) != 64 {
		t.Fatal(work)
	}
	session, err := s.CreateSession(ctx, owner, work.ID)
	check(t, err)
	conversation := []Message{{"user", "Question?"}, {"assistant", "Reply."}}
	for _, msg := range conversation {
		check(t, s.AppendMessage(ctx, owner, session, msg))
	}
	aid, err := s.CreateAnalysis(ctx, owner, work.ID)
	check(t, err)
	job, err := s.CreateJob(ctx, owner, aid, "cast")
	check(t, err)
	call, err := s.StartCall(ctx, owner, job, "offline")
	check(t, err)
	raw := []byte("unfinished response{")
	check(t, s.SaveReply(ctx, owner, call, raw))
	pending, err := s.StartCall(ctx, owner, job, "offline")
	check(t, err)
	snapshot, err := s.Snapshot(ctx, owner, aid)
	check(t, err)
	if snapshot.Revision != 0 || len(snapshot.Stages) != 0 {
		t.Fatal(snapshot)
	}
	check(t, s.Close())

	for range 2 {
		s = library(t, dir)
		got, err := s.Work(ctx, owner, work.ID)
		check(t, err)
		if got != work {
			t.Fatal(got)
		}
		b, err := s.Original(ctx, owner, work.ID)
		check(t, err)
		if !bytes.Equal(b, source) {
			t.Fatal("source bytes changed")
		}
		gotSession, err := s.Session(ctx, owner, session)
		check(t, err)
		if gotSession.WorkID != work.ID || !reflect.DeepEqual(gotSession.Messages, conversation) {
			t.Fatal(gotSession)
		}
		c, err := s.Call(ctx, owner, call)
		check(t, err)
		if c.JobID != job || !bytes.Equal(c.Reply, raw) {
			t.Fatal(c)
		}
		c, err = s.Call(ctx, owner, pending)
		check(t, err)
		if c.Reply != nil {
			t.Fatal("missing reply materialized")
		}
		j, err := s.Job(ctx, owner, job)
		check(t, err)
		if j.Revision != 0 || j.AnalysisID != aid || j.Stage != "cast" {
			t.Fatal(j)
		}
		check(t, s.Close())
	}
}

func TestAccess(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	denied := func(err error) {
		t.Helper()
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected not found, got %v", err)
		}
	}
	source := []byte("same bytes")
	private, err := s.CreateWork(ctx, "alice", "private", source)
	check(t, err)
	public, err := s.CreatePublicEdition(ctx, "alice", "public", source)
	check(t, err)
	if _, err := s.CreateWork(ctx, " ", "anonymous", source); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	for _, other := range []string{"bob", "", "Alice"} {
		_, err := s.Work(ctx, other, private.ID)
		denied(err)
		_, err = s.Original(ctx, other, private.ID)
		denied(err)
		w, err := s.Work(ctx, other, public.ID)
		check(t, err)
		if !w.Public {
			t.Fatal("missing public edition")
		}
		b, err := s.Original(ctx, other, public.ID)
		check(t, err)
		if !bytes.Equal(b, source) {
			t.Fatal("wrong public bytes")
		}
	}
	_, err = s.CreateSession(ctx, "bob", private.ID)
	denied(err)
	_, err = s.CreateAnalysis(ctx, "bob", private.ID)
	denied(err)
	for _, w := range []Work{private, public} {
		owner, other := "alice", "bob"
		if w.Public {
			owner, other = other, owner
		} // Even the publisher cannot see a reader's history.
		session, err := s.CreateSession(ctx, owner, w.ID)
		check(t, err)
		msg := Message{"user", "private conversation"}
		check(t, s.AppendMessage(ctx, owner, session, msg))
		_, err = s.Session(ctx, other, session)
		denied(err)
		denied(s.AppendMessage(ctx, other, session, msg))
		a, err := s.CreateAnalysis(ctx, owner, w.ID)
		check(t, err)
		_, err = s.CreateJob(ctx, other, a, "overview")
		denied(err)
		j, err := s.CreateJob(ctx, owner, a, "overview")
		check(t, err)
		_, err = s.StartCall(ctx, other, j, "offline")
		denied(err)
		c, err := s.StartCall(ctx, owner, j, "offline")
		check(t, err)
		denied(s.SaveReply(ctx, other, c, []byte("forged")))
		check(t, s.SaveReply(ctx, owner, c, []byte("private reply")))
		_, err = s.Call(ctx, other, c)
		denied(err)
		_, err = s.CommitStage(ctx, other, j, 0, json.RawMessage(`{}`))
		denied(err)
		_, err = s.CommitStage(ctx, owner, j, 0, json.RawMessage(`{"secret":true}`))
		check(t, err)
		_, err = s.Snapshot(ctx, other, a)
		denied(err)
		_, err = s.Job(ctx, other, j)
		denied(err)
	}
}

func TestInterruptedProjection(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	s := library(t, dir)
	w, err := s.CreateWork(ctx, "a", "book", []byte("abc"))
	check(t, err)
	a, err := s.CreateAnalysis(ctx, "a", w.ID)
	check(t, err)
	first, err := s.CreateJob(ctx, "a", a, "overview")
	check(t, err)
	rev, err := s.CommitStage(ctx, "a", first, 0, json.RawMessage(`{"version":1}`))
	check(t, err)
	if rev != 1 {
		t.Fatal(rev)
	}
	second, err := s.CreateJob(ctx, "a", a, "cast")
	check(t, err)
	if _, err := s.CommitStage(ctx, "a", second, 1, json.RawMessage(`{`)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	// Fail the second write after the stage row has changed.
	_, err = s.db.Writer().ExecContext(ctx, `CREATE TEMP TRIGGER interrupt BEFORE UPDATE ON analyses
 BEGIN SELECT RAISE(ABORT,'interrupted'); END`)
	check(t, err)
	if _, err := s.CommitStage(ctx, "a", second, 1, json.RawMessage(`[]`)); err == nil {
		t.Fatal("expected interruption")
	}
	check(t, s.Close())
	s = library(t, dir)
	snap, err := s.Snapshot(ctx, "a", a)
	check(t, err)
	if snap.Revision != 1 || len(snap.Stages) != 1 || string(snap.Stages[0].Projection) != `{"version":1}` {
		t.Fatal(snap)
	}
	j, err := s.Job(ctx, "a", second)
	check(t, err)
	if j.Revision != 0 || j.Projection != nil {
		t.Fatal("interrupted stage was visible")
	}
	rev, err = s.CommitStage(ctx, "a", second, 1, json.RawMessage(`[]`))
	check(t, err)
	if rev != 2 {
		t.Fatal(rev)
	}
	if _, err := s.CommitStage(ctx, "a", first, 2, json.RawMessage(`{}`)); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

func TestConcurrentWriters(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	s := library(t, dir)
	w, err := s.CreateWork(ctx, "a", "book", []byte("abc"))
	check(t, err)
	a, err := s.CreateAnalysis(ctx, "a", w.ID)
	check(t, err)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, db := range []*Store{s, library(t, dir)} {
		j, err := s.CreateJob(ctx, "a", a, "overview")
		check(t, err)
		wg.Go(func() {
			_, err := db.CommitStage(ctx, "a", j, 0, json.RawMessage(`{}`))
			results <- err
		})
	}
	wg.Wait()
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, ErrConflict) {
		t.Fatalf("got %v and %v", first, second)
	}
}

func TestFailedInsertCleansUpBlob(t *testing.T) {
	s := library(t, t.TempDir())
	ctx := t.Context()
	_, err := s.db.Writer().ExecContext(ctx, `CREATE TRIGGER interrupt BEFORE INSERT ON works
 BEGIN SELECT RAISE(ABORT,'interrupted'); END`)
	check(t, err)
	if _, err := s.CreateWork(ctx, "a", "bad", []byte("abc")); err == nil {
		t.Fatal("expected insert failure")
	}
	var n int
	check(t, s.db.Reader().QueryRowContext(context.Background(), "SELECT COUNT(*) FROM media").Scan(&n))
	if n != 0 {
		t.Fatal("orphaned original")
	}
}

func TestPublicEditionByHash(t *testing.T) {
	s := library(t, t.TempDir())
	ctx := t.Context()
	source := []byte("Chapter 1. Start\nPublic text.\n")
	pub, err := s.CreatePublicEdition(ctx, "publisher", "Pub", source)
	check(t, err)
	// A private copy of the same bytes must never match.
	if _, err := s.CreateWork(ctx, "alice", "Priv", source); err != nil {
		t.Fatal(err)
	}
	got, owner, err := s.PublicEditionByHash(ctx, pub.EditionHash)
	check(t, err)
	if got.ID != pub.ID || !got.Public || owner != "publisher" {
		t.Fatalf("lookup = %+v owner=%q, want public work %s owned by publisher", got, owner, pub.ID)
	}
	if _, _, err := s.PublicEditionByHash(ctx, "0000000000000000000000000000000000000000000000000000000000000000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown hash err = %v, want ErrNotFound", err)
	}
}
