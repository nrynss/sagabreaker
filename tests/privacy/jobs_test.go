package privacy_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nrynss/keel/job"
	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/store"
)

// Active Keel stage jobs and in-process detail jobs for the erased
// footprint are cancelled; afterwards their snapshots resolve as
// missing and no provider replay happens.
func TestEraseCancelsKeelJobAndDetailJob(t *testing.T) {
	ctx := t.Context()
	entered := make(chan struct{})
	var once sync.Once
	ft := &fakeTransport{handler: func(_ int, req *http.Request, _ []byte) (*http.Response, error) {
		once.Do(func() { close(entered) })
		<-req.Context().Done()
		return nil, req.Context().Err()
	}}
	h := newHarness(t, ft)
	scope, analysisID, workID := h.privateBook(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE async blocked")

	keelID, err := h.stages.RunAsync(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	waitSignal(t, entered, "async maker entering provider")
	// Wait until the stage row links the Keel id (RunAsync links
	// right after starting the job).
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := h.db.StageByKeelJob(ctx, "alice", keelID); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stage row never linked the Keel job id")
		}
		time.Sleep(time.Millisecond)
	}

	detailStarted := make(chan struct{})
	detailCancelled := make(chan struct{})
	var dOnce sync.Once
	detailSvc := analysis.NewDetailService(h.db, func(jobCtx context.Context, _ string, _ analysis.DetailRunRequest) (analysis.DetailRunResult, error) {
		dOnce.Do(func() { close(detailStarted) })
		<-jobCtx.Done()
		close(detailCancelled)
		return analysis.DetailRunResult{}, jobCtx.Err()
	})
	defer detailSvc.Close()
	detailJob, created, err := detailSvc.Promote(ctx, "alice", scope, analysis.SelectedDetailRequest{
		AnalysisID: analysisID, Chapter: 1,
	}, "detail-key-1")
	if err != nil || !created {
		t.Fatalf("Promote: %+v created=%v err=%v", detailJob, created, err)
	}
	waitSignal(t, detailStarted, "detail runner starting")

	eraser := reader.NewEraser(reader.EraseConfig{
		Store: h.db, Reader: h.rd, Cache: h.cache, Runner: h.runner, Keel: h.keel, Detail: detailSvc,
	})
	type eraseResult struct {
		op  store.EraseOperation
		err error
	}
	eraseCh := make(chan eraseResult, 1)
	go func() {
		op, err := eraser.Erase(ctx, "alice", workID)
		eraseCh <- eraseResult{op, err}
	}()
	select {
	case res := <-eraseCh:
		if res.err != nil {
			t.Fatalf("erase: %v", res.err)
		}
		if res.op.State != store.EraseDone {
			t.Fatalf("op = %+v, want done", res.op)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("erase did not finish after cancelling jobs")
	}

	select {
	case <-detailCancelled:
	default:
		t.Fatal("detail runner context was not cancelled")
	}
	if _, err := detailSvc.Snapshot(ctx, "alice", detailJob.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("detail snapshot after erase: %v, want ErrNotFound", err)
	}
	res, err := h.runner.Result(ctx, keelID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status == job.StatusDone || res.Status == job.StatusRunning || res.Status == job.StatusQueued {
		t.Fatalf("Keel stage job status = %s, want a cancelled/failed terminal", res.Status)
	}
	if ft.count() != 1 {
		t.Fatalf("provider calls = %d, want 1 (no replay)", ft.count())
	}
	_ = entered
}

func waitJobDone(t *testing.T, h *harness, id string) job.Result {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		res, err := h.runner.Result(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status == job.StatusDone {
			return res
		}
		if res.Status != job.StatusQueued && res.Status != job.StatusRunning {
			t.Fatalf("job %s ended %s: %v", id, res.Status, res.Err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s still %s", id, res.Status)
		}
		time.Sleep(time.Millisecond)
	}
}

func jobResultBytes(t *testing.T, h *harness, id string) []byte {
	t.Helper()
	var data []byte
	err := h.db.DB().Reader().QueryRowContext(t.Context(), `SELECT result FROM jobs WHERE id=?`, id).Scan(&data)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// MAJOR: a completed RunAsync stage job retains its projection in
// jobs.result, beyond every cascade. Erasure must scrub it.
func TestEraseScrubsKeelJobResultsPrivate(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID, workID := h.privateBook(t, "alice")

	keelID, err := h.stages.RunAsync(ctx, specFor(scope, analysisID, "FULLSOURCE scrub"))
	if err != nil {
		t.Fatal(err)
	}
	res := waitJobDone(t, h, keelID)
	if len(res.Data) == 0 || len(jobResultBytes(t, h, keelID)) == 0 {
		t.Fatalf("pre-erase job result missing: runner=%q db=%q", res.Data, jobResultBytes(t, h, keelID))
	}

	eraser := h.eraser(h.cache)
	if _, err := eraser.Erase(ctx, "alice", workID); err != nil {
		t.Fatalf("erase: %v", err)
	}
	after, err := h.runner.Result(ctx, keelID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Data) != 0 {
		t.Fatalf("job result retained projection after erase: %q", after.Data)
	}
	if got := jobResultBytes(t, h, keelID); got != nil {
		t.Fatalf("jobs.result after erase = %q, want NULL", got)
	}
}

// On a public edition the scrub is scoped to the caller's analyses:
// Bob's completed job keeps its (shared) result intact.
func TestEraseScrubsOnlyCallersKeelJobResultsOnPublic(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})

	aliceScope, aliceAnalysis, workID := h.publicBook(t, "publisher", "alice")
	bobScope, bobAnalysis, _ := h.publicBookLight(t, workID, "bob")
	src := "FULLSOURCE public scrub"

	idA, err := h.stages.RunAsync(ctx, specFor(aliceScope, aliceAnalysis, src))
	if err != nil {
		t.Fatal(err)
	}
	if res := waitJobDone(t, h, idA); len(res.Data) == 0 {
		t.Fatal("alice job result empty pre-erase")
	}
	idB, err := h.stages.RunAsync(ctx, specFor(bobScope, bobAnalysis, src))
	if err != nil {
		t.Fatal(err)
	}
	resB := waitJobDone(t, h, idB)
	if len(resB.Data) == 0 {
		t.Fatal("bob job result empty pre-erase")
	}
	if idA == idB {
		t.Fatal("expected distinct Keel jobs per owner")
	}

	eraser := h.eraser(h.cache)
	if _, err := eraser.Erase(ctx, "alice", workID); err != nil {
		t.Fatalf("erase alice footprint: %v", err)
	}
	afterA, err := h.runner.Result(ctx, idA)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterA.Data) != 0 || jobResultBytes(t, h, idA) != nil {
		t.Fatalf("alice job result not scrubbed: runner=%q db=%q", afterA.Data, jobResultBytes(t, h, idA))
	}
	afterB, err := h.runner.Result(ctx, idB)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterB.Data) == 0 || jobResultBytes(t, h, idB) == nil {
		t.Fatalf("bob job result disturbed: runner=%q db=%q", afterB.Data, jobResultBytes(t, h, idB))
	}
}

// MAJOR round 3: a second RunAsync for the same stage overwrites
// analysis_jobs.keel_job_id with a new logical job, orphaning the
// first job's id (and its retained result) from the current column.
// The append-only stage_keel_jobs linkage must still let erasure
// scrub BOTH results.
func TestEraseScrubsSupersededKeelJobResults(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID, workID := h.privateBook(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE superseded")

	id1, err := h.stages.RunAsync(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if res := waitJobDone(t, h, id1); len(res.Data) == 0 {
		t.Fatal("first job result empty pre-erase")
	}
	id2, err := h.stages.RunAsync(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if id2 == id1 {
		t.Fatal("second RunAsync reused the first Keel job id")
	}
	if res := waitJobDone(t, h, id2); len(res.Data) == 0 {
		t.Fatal("second job result empty pre-erase")
	}
	if h.ft.count() != 1 {
		t.Fatalf("provider calls = %d, want 1 coalesced maker", h.ft.count())
	}
	if _, err := h.stages.JobResult(ctx, "alice", id1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("superseded JobResult pre-erase: %v, want ErrNotFound (latest-only surface)", err)
	}
	for _, id := range []string{id1, id2} {
		if got := jobResultBytes(t, h, id); len(got) == 0 {
			t.Fatalf("job %s result missing pre-erase", id)
		}
	}

	eraser := h.eraser(h.cache)
	if _, err := eraser.Erase(ctx, "alice", workID); err != nil {
		t.Fatalf("erase: %v", err)
	}
	for _, id := range []string{id1, id2} {
		res, err := h.runner.Result(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Data) != 0 || jobResultBytes(t, h, id) != nil {
			t.Fatalf("superseded job %s result retained after erase: runner=%q", id, res.Data)
		}
	}
}

// Public variant: only the caller's superseded jobs are scrubbed;
// Bob's job (same shared projection, his own logical job) survives.
func TestEraseScrubsSupersededOnlyCallersOnPublic(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})

	aliceScope, aliceAnalysis, workID := h.publicBook(t, "publisher", "alice")
	bobScope, bobAnalysis, _ := h.publicBookLight(t, workID, "bob")
	src := "FULLSOURCE public superseded"

	idA1, err := h.stages.RunAsync(ctx, specFor(aliceScope, aliceAnalysis, src))
	if err != nil {
		t.Fatal(err)
	}
	waitJobDone(t, h, idA1)
	idA2, err := h.stages.RunAsync(ctx, specFor(aliceScope, aliceAnalysis, src))
	if err != nil {
		t.Fatal(err)
	}
	waitJobDone(t, h, idA2)
	idB, err := h.stages.RunAsync(ctx, specFor(bobScope, bobAnalysis, src))
	if err != nil {
		t.Fatal(err)
	}
	if res := waitJobDone(t, h, idB); len(res.Data) == 0 {
		t.Fatal("bob job result empty pre-erase")
	}
	if h.ft.count() != 1 {
		t.Fatalf("provider calls = %d, want 1 shared maker", h.ft.count())
	}

	eraser := h.eraser(h.cache)
	if _, err := eraser.Erase(ctx, "alice", workID); err != nil {
		t.Fatalf("erase alice footprint: %v", err)
	}
	for _, id := range []string{idA1, idA2} {
		res, err := h.runner.Result(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Data) != 0 || jobResultBytes(t, h, id) != nil {
			t.Fatalf("alice superseded job %s result retained: runner=%q db=%q", id, res.Data, jobResultBytes(t, h, id))
		}
	}
	resB, err := h.runner.Result(ctx, idB)
	if err != nil {
		t.Fatal(err)
	}
	if len(resB.Data) == 0 || jobResultBytes(t, h, idB) == nil {
		t.Fatalf("bob job result disturbed: runner=%q", resB.Data)
	}
}

// Vacuum runs BEFORE the done transition: a failure injected at
// FinishErase leaves the operation failed@blob (vacuum already ran,
// blob already gone), and the resume replays blob → vacuum → done,
// after which the payload is absent from the database file.
func TestVacuumBeforeFinishEraseFailureResumes(t *testing.T) {
	ctx := t.Context()
	const sentinel = "ERASED-PAYLOAD-SENTINEL-b7e2"
	ft := &fakeTransport{handler: func(call int, _ *http.Request, _ []byte) (*http.Response, error) {
		if call == 1 {
			return completedResponse(fmt.Sprintf(`{"name":%q}`, sentinel)), nil
		}
		return completedResponse(fmt.Sprintf(`{"name":"call-%d"}`, call)), nil
	}}
	h := newHarness(t, ft)
	scope, analysisID, workID := h.privateBook(t, "alice")
	if _, err := h.stages.Run(ctx, specFor(scope, analysisID, "FULLSOURCE vacuum-order")); err != nil {
		t.Fatal(err)
	}

	writer := h.db.DB().Writer()
	if _, err := writer.ExecContext(ctx, `CREATE TRIGGER erase_finish_fault
		BEFORE UPDATE ON erase_operations WHEN NEW.state='done'
		BEGIN SELECT RAISE(ABORT,'injected finish fault'); END`); err != nil {
		t.Fatal(err)
	}
	eraser := h.eraser(h.cache)
	if _, err := eraser.Erase(ctx, "alice", workID); err == nil {
		t.Fatal("erase succeeded despite injected FinishErase fault")
	}
	op, err := h.db.EraseOperationForWork(ctx, "alice", workID)
	if err != nil {
		t.Fatal(err)
	}
	if op.State != store.EraseFailed || op.Phase != store.ErasePhaseBlob {
		t.Fatalf("op after finish fault = %+v, want failed@blob", op)
	}
	entries, err := os.ReadDir(filepath.Join(h.root, "sagabreaker", "originals"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("originals after finish fault = %v, %v; want blob already deleted", entries, err)
	}

	if _, err := writer.ExecContext(ctx, `DROP TRIGGER IF EXISTS erase_finish_fault`); err != nil {
		t.Fatal(err)
	}
	done, err := eraser.Resume(ctx, "alice", workID)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if done.State != store.EraseDone {
		t.Fatalf("resumed op = %+v, want done", done)
	}
	h.close()
	raw, err := os.ReadFile(filepath.Join(h.root, "sagabreaker", "sagabreaker.db"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(sentinel)) {
		t.Fatal("erased payload bytes still present in database file after resume vacuum")
	}
}

// Round 4: a stage job superseded before the append-only linkage
// existed (simulated by deleting its stage_keel_jobs row) is an
// unreferenced orphan with a distinct root_id. Erasing an unrelated
// work sweeps its result, while another owner's still-referenced
// job keeps its result.
func TestEraseSweepsLegacyOrphanStageJobResults(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})

	bobScope, bobAnalysis, _ := h.privateBook(t, "bob")
	bobSpec := specFor(bobScope, bobAnalysis, "FULLSOURCE legacy orphan owner")
	idB1, err := h.stages.RunAsync(ctx, bobSpec)
	if err != nil {
		t.Fatal(err)
	}
	waitJobDone(t, h, idB1)
	idB2, err := h.stages.RunAsync(ctx, bobSpec)
	if err != nil {
		t.Fatal(err)
	}
	waitJobDone(t, h, idB2)
	if idB1 == idB2 {
		t.Fatal("second RunAsync reused the first Keel job id")
	}
	// The jobs really are stage-kind rows (analysis.StageKind).
	var kind string
	if err := h.db.DB().Reader().QueryRowContext(ctx, `SELECT kind FROM jobs WHERE id=?`, idB1).Scan(&kind); err != nil {
		t.Fatal(err)
	}
	if kind != analysis.StageKind {
		t.Fatalf("job kind = %q, want analysis.StageKind %q", kind, analysis.StageKind)
	}
	// Simulate pre-0012: the superseded job's only remaining linkage
	// was the overwritten column, which now points at idB2.
	if _, err := h.db.DB().Writer().ExecContext(ctx,
		`DELETE FROM stage_keel_jobs WHERE keel_job_id=?`, idB1); err != nil {
		t.Fatal(err)
	}
	if got := jobResultBytes(t, h, idB1); len(got) == 0 {
		t.Fatal("orphan job result missing pre-erase (test setup)")
	}

	// Erase a completely unrelated work.
	_, _, aliceWork := h.privateBook(t, "alice")
	eraser := h.eraser(h.cache)
	if _, err := eraser.Erase(ctx, "alice", aliceWork); err != nil {
		t.Fatalf("erase unrelated work: %v", err)
	}

	if got := jobResultBytes(t, h, idB1); got != nil {
		t.Fatalf("legacy orphan result retained after unrelated erase: %q", got)
	}
	resB1, err := h.runner.Result(ctx, idB1)
	if err != nil {
		t.Fatal(err)
	}
	if len(resB1.Data) != 0 {
		t.Fatalf("orphan runner result retained: %q", resB1.Data)
	}
	// Bob's still-referenced latest job is untouched by the sweep.
	resB2, err := h.runner.Result(ctx, idB2)
	if err != nil {
		t.Fatal(err)
	}
	if len(resB2.Data) == 0 || jobResultBytes(t, h, idB2) == nil {
		t.Fatalf("referenced job of another owner was nulled: runner=%q db=%q", resB2.Data, jobResultBytes(t, h, idB2))
	}
}

// Concurrent erasures of the same footprint serialize on the
// refcounted per-work lock and all succeed; the lock entry is
// evicted when the last user releases.
func TestConcurrentEraseSameWork(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID, workID := h.privateBook(t, "alice")
	if _, err := h.stages.Run(ctx, specFor(scope, analysisID, "FULLSOURCE concurrent")); err != nil {
		t.Fatal(err)
	}
	eraser := h.eraser(h.cache)

	const n = 8
	wave := func(what string) {
		t.Helper()
		var wg sync.WaitGroup
		errs := make(chan error, n)
		for range n {
			wg.Go(func() {
				_, err := eraser.Erase(ctx, "alice", workID)
				errs <- err
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
		}
	}
	wave("concurrent erase")
	op, err := h.db.EraseOperationForWork(ctx, "alice", workID)
	if err != nil || op.State != store.EraseDone {
		t.Fatalf("op after concurrent erase = %+v, %v", op, err)
	}

	// A second concurrent wave over the finished erasure is equally
	// safe (idempotent done path, lock re-acquired and evicted).
	wave("concurrent re-erase")
}

// After a completed erasure the best-effort VACUUM must have
// reclaimed the pages: the erased payload bytes are absent from the
// database file itself.
func TestErasedPayloadAbsentFromDBFile(t *testing.T) {
	ctx := t.Context()
	const sentinel = "ERASED-PAYLOAD-SENTINEL-9f3c"
	ft := &fakeTransport{handler: func(call int, _ *http.Request, _ []byte) (*http.Response, error) {
		if call == 1 {
			return completedResponse(fmt.Sprintf(`{"name":%q}`, sentinel)), nil
		}
		return completedResponse(fmt.Sprintf(`{"name":"call-%d"}`, call)), nil
	}}
	h := newHarness(t, ft)
	scope, analysisID, workID := h.privateBook(t, "alice")
	if _, err := h.stages.Run(ctx, specFor(scope, analysisID, "FULLSOURCE vacuum")); err != nil {
		t.Fatal(err)
	}
	snap, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || len(snap.Stages) != 1 || !bytes.Contains(snap.Stages[0].Projection, []byte(sentinel)) {
		t.Fatalf("setup projection missing sentinel: %+v %v", snap, err)
	}

	eraser := h.eraser(h.cache)
	if _, err := eraser.Erase(ctx, "alice", workID); err != nil {
		t.Fatalf("erase: %v", err)
	}
	h.close()

	raw, err := os.ReadFile(filepath.Join(h.root, "sagabreaker", "sagabreaker.db"))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) == 0 {
		t.Fatal("empty db file")
	}
	if bytes.Contains(raw, []byte(sentinel)) {
		t.Fatal("erased payload bytes still present in database file after VACUUM")
	}
}
