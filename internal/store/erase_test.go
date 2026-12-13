package store

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nrynss/keel/mediastore"
)

func eraseStageRow(t *testing.T, s *Store, owner, analysisID, stage, cacheKey, ownerScope string) StageJob {
	t.Helper()
	row, err := s.CreateStageJob(t.Context(), owner, StageJobInput{
		AnalysisID: analysisID, Stage: stage, CacheKey: cacheKey, ScopeKey: "scope",
		SessionID: "session", OwnerScope: ownerScope, StageVersion: "v1",
		PromptVersion: "p1", SchemaName: "record", SchemaHash: "hash",
		Model: "model", RangeLo: 1, RangeHi: 2, RegistryHash: "reg", Through: 0,
	})
	check(t, err)
	return row
}

func TestBeginEraseRevokesAndInventoriesPrivate(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreateWork(ctx, "alice", "private", []byte("secret book"))
	check(t, err)
	session, err := s.CreateSession(ctx, "alice", w.ID)
	check(t, err)
	check(t, s.AppendMessage(ctx, "alice", session, Message{Role: "user", Body: "question"}))
	analysisID, err := s.CreateAnalysis(ctx, "alice", w.ID)
	check(t, err)
	row1 := eraseStageRow(t, s, "alice", analysisID, "overview", strings.Repeat("a", 64), "alice")
	eraseStageRow(t, s, "alice", analysisID, "beats", strings.Repeat("b", 64), "alice")
	q, _, err := s.CreateQuestion(ctx, "alice", "k1", QuestionInput{
		WorkID: w.ID, SessionID: session, ScopeRevision: 1, Question: "Where?",
	})
	check(t, err)

	// A foreign owner cannot begin (or even see) the erasure.
	if _, err := s.BeginErase(ctx, "bob", w.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign BeginErase: %v", err)
	}
	if _, err := s.Work(ctx, "alice", w.ID); err != nil {
		t.Fatalf("foreign begin disturbed the work: %v", err)
	}

	op, err := s.BeginErase(ctx, "alice", w.ID)
	check(t, err)
	if op.Kind != EraseKindPrivate || op.State != EraseRevoked || op.Phase != ErasePhaseCache || op.Public {
		t.Fatalf("op = %+v", op)
	}
	if len(op.CacheKeys) != 2 {
		t.Fatalf("inventory = %+v, want both stage keys", op.CacheKeys)
	}

	// Revoked: every access surface refuses, owner included.
	notFound := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: %v, want ErrNotFound", name, err)
		}
	}
	_, err = s.Work(ctx, "alice", w.ID)
	notFound("Work", err)
	_, err = s.Original(ctx, "alice", w.ID)
	notFound("Original", err)
	_, err = s.Scope(ctx, "alice", session)
	notFound("Scope", err)
	_, err = s.Snapshot(ctx, "alice", analysisID)
	notFound("Snapshot", err)
	_, err = s.StageJobByID(ctx, "alice", row1.ID)
	notFound("StageJobByID", err)
	_, err = s.Question(ctx, "alice", q.ID)
	notFound("Question", err)
	_, err = s.CreateSession(ctx, "alice", w.ID)
	notFound("CreateSession", err)
	_, err = s.CreateAnalysis(ctx, "alice", w.ID)
	notFound("CreateAnalysis", err)
	_, err = s.CreateStageJob(ctx, "alice", StageJobInput{
		AnalysisID: analysisID, Stage: "scenes", CacheKey: strings.Repeat("c", 64),
		ScopeKey: "scope", SessionID: session, OwnerScope: "alice",
		Model: "model", RangeLo: 1, RangeHi: 1, RegistryHash: "reg",
	})
	notFound("CreateStageJob", err)
	callID, err := func() (string, error) {
		// StartCall is likewise guarded; capture through its error.
		return s.StartCall(ctx, "alice", row1.ID, "model")
	}()
	_ = callID
	notFound("StartCall", err)
	if err := s.SaveReply(ctx, "alice", "no-such-call", []byte("{}")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SaveReply: %v", err)
	}
	if err := s.SetStageValidated(ctx, "alice", row1.ID, []byte(`{"x":1}`)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetStageValidated: %v", err)
	}
	if _, err := s.CommitStage(ctx, "alice", row1.ID, 0, []byte(`{}`)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CommitStage: %v", err)
	}

	// Idempotent: a second Begin returns the same operation.
	again, err := s.BeginErase(ctx, "alice", w.ID)
	check(t, err)
	if again.ID != op.ID {
		t.Fatalf("second BeginErase = %s, want %s", again.ID, op.ID)
	}
	if blocked, err := s.EraseBlocked(ctx, "alice", w.ID); err != nil || !blocked {
		t.Fatalf("EraseBlocked = %v, %v", blocked, err)
	}
	if blocked, err := s.EraseBlocked(ctx, "bob", w.ID); err != nil || !blocked {
		// A private work flagged erasing blocks any maker for it.
		t.Fatalf("EraseBlocked(bob) = %v, %v", blocked, err)
	}
}

func TestDeleteEraseRowsAndBlobFaultResume(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreateWork(ctx, "alice", "private", []byte("secret book"))
	check(t, err)
	session, err := s.CreateSession(ctx, "alice", w.ID)
	check(t, err)
	analysisID, err := s.CreateAnalysis(ctx, "alice", w.ID)
	check(t, err)
	row := eraseStageRow(t, s, "alice", analysisID, "overview", strings.Repeat("a", 64), "alice")
	callID, err := s.StartCall(ctx, "alice", row.ID, "model")
	check(t, err)
	check(t, s.SaveReply(ctx, "alice", callID, []byte("raw reply")))
	q, _, err := s.CreateQuestion(ctx, "alice", "k1", QuestionInput{
		WorkID: w.ID, SessionID: session, ScopeRevision: 1, Question: "Where?",
	})
	check(t, err)
	// thread_beats is the one projection table with no FK cascade.
	_, err = s.db.Writer().ExecContext(ctx, `INSERT INTO thread_beats(analysis_id,through_chapter,thread_id,beat_source,beat_id,ordinal)
		VALUES(?,0,'t1','overview','b1',0)`, analysisID)
	check(t, err)

	op, err := s.BeginErase(ctx, "alice", w.ID)
	check(t, err)

	// Fault injection: the blob delete refuses once; the blob stays.
	var failBlob atomic.Bool
	failBlob.Store(true)
	s.eraseBlobHook = func(context.Context, string) error {
		if failBlob.Load() {
			return errors.New("injected blob fault")
		}
		return nil
	}
	if err := s.DeleteEraseBlob(ctx, op); err == nil {
		t.Fatal("injected blob fault did not refuse")
	}
	r, _, err := s.media.Open(ctx, op.OriginalID)
	check(t, err)
	check(t, r.Close())

	// Rows go in one transaction, advancing the operation with them.
	check(t, s.DeleteEraseRows(ctx, op))
	after, err := s.EraseOperationByID(ctx, op.ID)
	check(t, err)
	if after.State != EraseErased || after.Phase != ErasePhaseBlob {
		t.Fatalf("after rows: %+v", after)
	}
	notFound := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: %v, want ErrNotFound", name, err)
		}
	}
	_, err = s.Snapshot(ctx, "alice", analysisID)
	notFound("Snapshot", err)
	_, err = s.Call(ctx, "alice", callID)
	notFound("Call", err)
	_, err = s.Question(ctx, "alice", q.ID)
	notFound("Question", err)
	_, err = s.Scope(ctx, "alice", session)
	notFound("Scope", err)
	var n int
	check(t, s.db.Reader().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM thread_beats WHERE analysis_id=?`, analysisID).Scan(&n))
	if n != 0 {
		t.Fatal("thread_beats orphan survived row erasure")
	}

	// Resume: clear the fault; the blob delete now confirms, and
	// repeating both deletes is a no-op success.
	failBlob.Store(false)
	check(t, s.DeleteEraseBlob(ctx, after))
	check(t, s.DeleteEraseBlob(ctx, after))
	if _, _, err := s.media.Open(ctx, op.OriginalID); !errors.Is(err, mediastore.ErrNotFound) {
		t.Fatalf("blob still present: %v", err)
	}
	check(t, s.DeleteEraseRows(ctx, after))
	check(t, s.FinishErase(ctx, op.ID))
	done, err := s.EraseOperationByID(ctx, op.ID)
	check(t, err)
	if done.State != EraseDone || done.Phase != ErasePhaseDone {
		t.Fatalf("done op: %+v", done)
	}
	if blocked, err := s.EraseBlocked(ctx, "alice", w.ID); err != nil || blocked {
		t.Fatalf("done op still blocks: %v %v", blocked, err)
	}
}

// Cast/Detail/Scenes/StageProjection reads refuse during the revoked
// window exactly like Snapshot, and work normally before it.
func TestEraseGuardsCastDetailScenesReads(t *testing.T) {
	ctx := t.Context()
	s, workID, aid := castFixture(t)
	_, err := s.UpsertCast(ctx, "alice", aid, 0, 2, castRecordFixture())
	check(t, err)
	jobID, err := s.CreateJob(ctx, "alice", aid, "overview")
	check(t, err)
	if _, err := s.CommitStage(ctx, "alice", jobID, 0, []byte(`{"projection":true}`)); err != nil {
		check(t, err)
	}

	// Pre-erasure reads work.
	cast, err := s.Cast(ctx, "alice", aid, 0)
	if err != nil || len(cast.Characters) != 2 {
		t.Fatalf("Cast pre-erase: %+v %v", cast, err)
	}
	evidenceID := cast.Characters[0].FirstEvidenceID
	if passage, err := s.Evidence(ctx, "alice", aid, 2, evidenceID); err != nil || passage.Highlight == "" {
		t.Fatalf("Evidence pre-erase: %+v %v", passage, err)
	}
	if detail, err := s.Detail(ctx, "alice", aid, 0); err != nil || detail.Beats == nil {
		t.Fatalf("Detail pre-erase: %+v %v", detail, err)
	}
	if scenes, err := s.Scenes(ctx, "alice", aid, 0); err != nil || scenes.Scenes == nil {
		t.Fatalf("Scenes pre-erase: %+v %v", scenes, err)
	}
	if proj, rev, err := s.StageProjection(ctx, "alice", aid, "overview", 0); err != nil || rev != 1 || string(proj) != `{"projection":true}` {
		t.Fatalf("StageProjection pre-erase: %q rev=%d %v", proj, rev, err)
	}
	if _, err := s.StageProjections(ctx, "alice", aid, "overview", 0); err != nil {
		t.Fatalf("StageProjections pre-erase: %v", err)
	}

	// Revoked window (rows still present): every read refuses.
	if _, err := s.BeginErase(ctx, "alice", workID); err != nil {
		check(t, err)
	}
	notFound := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s during revoked window: %v, want ErrNotFound", name, err)
		}
	}
	_, err = s.Cast(ctx, "alice", aid, 0)
	notFound("Cast", err)
	_, err = s.Evidence(ctx, "alice", aid, 2, evidenceID)
	notFound("Evidence", err)
	_, err = s.Detail(ctx, "alice", aid, 0)
	notFound("Detail", err)
	_, err = s.Scenes(ctx, "alice", aid, 0)
	notFound("Scenes", err)
	_, err = s.Scene(ctx, "alice", aid, 0, "scene_x")
	notFound("Scene", err)
	_, _, err = s.StageProjection(ctx, "alice", aid, "overview", 0)
	notFound("StageProjection", err)
	_, err = s.StageProjections(ctx, "alice", aid, "overview", 0)
	notFound("StageProjections", err)
	if _, err := s.CastRegistryHash(ctx, "alice", aid, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CastRegistryHash during revoked window: %v", err)
	}
}

// SetStageKeelJob appends every linkage to stage_keel_jobs (same
// transaction as the current-column update), so a superseded
// RunAsync id remains recoverable after keel_job_id is overwritten.
func TestSetStageKeelJobAppendOnlyLinkage(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreateWork(ctx, "alice", "book", []byte("book"))
	check(t, err)
	aid, err := s.CreateAnalysis(ctx, "alice", w.ID)
	check(t, err)
	row := eraseStageRow(t, s, "alice", aid, "overview", strings.Repeat("a", 64), "alice")

	check(t, s.SetStageKeelJob(ctx, "alice", row.ID, "keel-1"))
	check(t, s.SetStageKeelJob(ctx, "alice", row.ID, "keel-2"))
	// Re-linking the same id is a duplicate-ignored no-op append.
	check(t, s.SetStageKeelJob(ctx, "alice", row.ID, "keel-2"))

	var n int
	check(t, s.db.Reader().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM stage_keel_jobs WHERE analysis_job_id=?`, row.ID).Scan(&n))
	if n != 2 {
		t.Fatalf("stage_keel_jobs rows = %d, want keel-1 + keel-2", n)
	}
	got, err := s.StageJobByID(ctx, "alice", row.ID)
	check(t, err)
	if got.KeelJobID != "keel-2" {
		t.Fatalf("current linkage = %q, want keel-2", got.KeelJobID)
	}
	ids, err := s.KeelJobIDsForWork(ctx, "alice", w.ID)
	check(t, err)
	if len(ids) != 2 {
		t.Fatalf("KeelJobIDsForWork = %v, want both attempts", ids)
	}
	// Foreign linkage still refuses and appends nothing.
	if err := s.SetStageKeelJob(ctx, "bob", row.ID, "keel-3"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign SetStageKeelJob: %v", err)
	}
	check(t, s.db.Reader().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM stage_keel_jobs WHERE keel_job_id='keel-3'`).Scan(&n))
	if n != 0 {
		t.Fatal("foreign linkage was appended")
	}
}

func TestBeginErasePublicInventoryExcludesSharedKeys(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	pub, err := s.CreatePublicEdition(ctx, "publisher", "public", []byte("public book"))
	check(t, err)
	aliceAnalysis, err := s.CreateAnalysis(ctx, "alice", pub.ID)
	check(t, err)
	eraseStageRow(t, s, "alice", aliceAnalysis, "overview", strings.Repeat("a", 64), "public")
	eraseStageRow(t, s, "alice", aliceAnalysis, "beats", strings.Repeat("b", 64), "alice")
	bobAnalysis, err := s.CreateAnalysis(ctx, "bob", pub.ID)
	check(t, err)
	eraseStageRow(t, s, "bob", bobAnalysis, "overview", strings.Repeat("a", 64), "public")

	op, err := s.BeginErase(ctx, "alice", pub.ID)
	check(t, err)
	if op.Kind != EraseKindPublicReader || !op.Public {
		t.Fatalf("op = %+v", op)
	}
	if len(op.CacheKeys) != 1 || op.CacheKeys[0].Key != strings.Repeat("b", 64) {
		t.Fatalf("public inventory = %+v, want only the caller-scoped key", op.CacheKeys)
	}
	// The caller is revoked on the public edition; Bob and the
	// edition itself are untouched.
	if _, err := s.Work(ctx, "alice", pub.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("alice Work during her erasure: %v", err)
	}
	if _, err := s.Work(ctx, "bob", pub.ID); err != nil {
		t.Fatalf("bob Work: %v", err)
	}
	if _, err := s.Snapshot(ctx, "bob", bobAnalysis); err != nil {
		t.Fatalf("bob Snapshot: %v", err)
	}
	if _, err := s.Work(ctx, "publisher", pub.ID); err != nil {
		t.Fatalf("publisher Work: %v", err)
	}
}
