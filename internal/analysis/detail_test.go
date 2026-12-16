package analysis

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nrynss/keel/cost"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

// --- Mention resolution (pure) ---

func TestResolveMentionsUnambiguousAndAmbiguous(t *testing.T) {
	cast := []CastMention{
		{ID: "char_ana", Name: "Ana Ruiz", Aliases: []string{"Captain"}},
		{ID: "char_tomas", Name: "Tomas Vale", Aliases: []string{"Captain"}},
		{ID: "char_mina", Name: "Mina"},
	}
	mentions := ResolveMentions("Captain Ana Ruiz met Mina in Admina. Captain smiled.", cast)
	// "Captain" alone is shared by two characters: ambiguous, no ID.
	// The full name that follows resolves, as does Mina. "Admina"
	// must not match "Mina" (word boundaries), and token matching is
	// case-insensitive via normalization.
	if len(mentions) != 4 {
		t.Fatalf("mentions = %+v, want 4", mentions)
	}
	if mentions[0].Resolved || mentions[0].CharacterID != "" || !mentions[0].Ambiguous {
		t.Fatalf("shared title resolved: %+v", mentions[0])
	}
	if len(mentions[0].Candidates) != 2 || mentions[0].Candidates[0] != "char_ana" || mentions[0].Candidates[1] != "char_tomas" {
		t.Fatalf("ambiguous candidates = %v", mentions[0].Candidates)
	}
	if !mentions[1].Resolved || mentions[1].CharacterID != "char_ana" {
		t.Fatalf("full name did not resolve: %+v", mentions[1])
	}
	if !mentions[2].Resolved || mentions[2].CharacterID != "char_mina" {
		t.Fatalf("Mina did not resolve: %+v", mentions[2])
	}
	if mentions[3].Ambiguous && mentions[3].CharacterID == "" {
		// Trailing bare "Captain" stays ambiguous.
	} else {
		t.Fatalf("trailing Captain misresolved: %+v", mentions[3])
	}
}

func TestResolveMentionsLateAliasHiddenByCastSlice(t *testing.T) {
	// The caller supplies only the cast visible at its session limit.
	// Under restriction the late identity is not in the slice, so her
	// real name resolves to nothing and cannot leak an ID; "Wren" in
	// the restricted cast is a different registry entry.
	restricted := []CastMention{{ID: "char_wren_restricted", Name: "Wren"}, {ID: "char_mina", Name: "Mina"}}
	mentions := ResolveMentions("Lúcia Vale met Wren and Mina.", restricted)
	if len(mentions) != 2 {
		t.Fatalf("restricted mentions = %+v, want Wren+Mina only", mentions)
	}
	for _, m := range mentions {
		if strings.Contains(m.Text, "Lúcia") || m.CharacterID == "char_lucia" {
			t.Fatalf("late identity leaked under restriction: %+v", mentions)
		}
	}
	if mentions[0].CharacterID != "char_wren_restricted" || mentions[1].CharacterID != "char_mina" {
		t.Fatalf("restricted resolution wrong: %+v", mentions)
	}

	whole := []CastMention{
		{ID: "char_lucia", Name: "Lúcia Vale", Aliases: []string{"Wren"}},
		{ID: "char_mina", Name: "Mina"},
	}
	mentions = ResolveMentions("Lúcia Vale met Wren.", whole)
	if len(mentions) != 2 || mentions[0].CharacterID != "char_lucia" || mentions[1].CharacterID != "char_lucia" {
		t.Fatalf("whole-work alias resolution wrong: %+v", mentions)
	}

	if got := ResolveMentions("", whole); got == nil || len(got) != 0 {
		t.Fatal("empty text must yield an empty non-nil result")
	}
	if got := ResolveMentions("\xff", whole); len(got) != 0 {
		t.Fatal("invalid UTF-8 must yield no mentions")
	}
	// Duplicate cast IDs and blank names are ignored deterministically.
	dup := []CastMention{{ID: "x", Name: "Mina"}, {ID: "x", Name: "Other"}, {ID: "", Name: "Ghost"}}
	if got := ResolveMentions("Mina Other Ghost", dup); len(got) != 1 || got[0].CharacterID != "x" {
		t.Fatalf("duplicate/blank cast handling wrong: %+v", got)
	}
}

// --- Detail promotion ---

type fakeDetailRunner struct {
	mu      sync.Mutex
	calls   int
	release chan struct{}
	entered chan struct{}
	once    sync.Once
	err     error
}

func (f *fakeDetailRunner) run(ctx context.Context, owner string, req DetailRunRequest) (DetailRunResult, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.entered != nil {
		f.once.Do(func() { close(f.entered) })
	}
	if f.release != nil {
		select {
		case <-f.release:
		case <-ctx.Done():
			return DetailRunResult{}, ctx.Err()
		}
	}
	if f.err != nil {
		return DetailRunResult{}, f.err
	}
	return DetailRunResult{StageJobID: "stage-1", Revision: 7}, nil
}

func (f *fakeDetailRunner) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func waitDetail(t *testing.T, s *DetailService, owner, id string) DetailJob {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		job, err := s.Snapshot(t.Context(), owner, id)
		if err != nil {
			t.Fatal(err)
		}
		if DetailTerminal(job.Status) {
			return job
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s stuck at %s", id, job.Status)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestPromoteConvergesConcurrentAndReplaysIdempotently(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	runner := &fakeDetailRunner{release: make(chan struct{}), entered: make(chan struct{})}
	svc := NewDetailService(h.db, runner.run)
	defer svc.Close()
	req := SelectedDetailRequest{AnalysisID: analysisID, Chapter: 2}

	first, created, err := svc.Promote(ctx, "alice", scope, req, "key-1")
	if err != nil || !created {
		t.Fatalf("first promote: %+v %v %v", first, created, err)
	}
	<-runner.entered // the one maker is inside the runner
	// A concurrent twin under a different key converges onto the same
	// job instead of starting a second maker.
	twin, created, err := svc.Promote(ctx, "alice", scope, req, "key-2")
	if err != nil || created || twin.ID != first.ID {
		t.Fatalf("concurrent twin did not converge: %+v %v %v", twin, created, err)
	}
	close(runner.release)
	job := waitDetail(t, svc, "alice", first.ID)
	if job.Status != DetailCommitted || job.StageRevision != 7 || job.StageJobID != "stage-1" {
		t.Fatalf("terminal job wrong: %+v", job)
	}
	if runner.count() != 1 {
		t.Fatalf("runner calls = %d, want exactly one maker", runner.count())
	}
	// Idempotent retry after completion: same job, no new call.
	retry, created, err := svc.Promote(ctx, "alice", scope, req, "key-1")
	if err != nil || created || retry.ID != first.ID || retry.Status != DetailCommitted {
		t.Fatalf("retry: %+v %v %v", retry, created, err)
	}
	if runner.count() != 1 {
		t.Fatal("retry dispatched a second maker")
	}
	// Same key, different payload: conflict, and still no new call.
	other := SelectedDetailRequest{AnalysisID: analysisID, Chapter: 1}
	if _, _, err := svc.Promote(ctx, "alice", scope, other, "key-1"); !errors.Is(err, ErrDetailConflict) {
		t.Fatalf("key reuse with new payload: %v, want conflict", err)
	}
	if runner.count() != 1 {
		t.Fatal("conflicting retry dispatched work")
	}
}

func TestPromoteRejectsForeignCrossWorkAndStaleScope(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	runner := &fakeDetailRunner{}
	svc := NewDetailService(h.db, runner.run)
	defer svc.Close()

	// Foreign / unknown analysis.
	if _, _, err := svc.Promote(ctx, "alice", scope, SelectedDetailRequest{AnalysisID: "no-such-analysis", Chapter: 1}, "k"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign analysis: %v", err)
	}
	// Analysis bound to a different work than the session's.
	w2, err := h.db.CreateWork(ctx, "alice", "other", []byte(chapterSource))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.IndexWork(ctx, "alice", w2.ID); err != nil {
		t.Fatal(err)
	}
	foreignAnalysis, err := h.db.CreateAnalysis(ctx, "alice", w2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Promote(ctx, "alice", scope, SelectedDetailRequest{AnalysisID: foreignAnalysis, Chapter: 1}, "k2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-work analysis: %v", err)
	}
	// Another owner's scope cannot be presented at all.
	if _, _, err := svc.Promote(ctx, "bob", scope, SelectedDetailRequest{AnalysisID: analysisID, Chapter: 1}, "k3"); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("scope owner mismatch: %v", err)
	}
	if runner.count() != 0 {
		t.Fatalf("rejected promotions dispatched the runner %d times", runner.count())
	}
	// Snapshot integrity so far: neither analysis gained a revision.
	for _, id := range []string{analysisID, foreignAnalysis} {
		snap, err := h.db.Snapshot(ctx, "alice", id)
		if err != nil || snap.Revision != 0 {
			t.Fatalf("rejected promotion mutated snapshot %s: %+v %v", id, snap, err)
		}
	}

	// Stale scope: the captured generation moved.
	stale := scope
	if _, err := h.db.ChangeLimit(ctx, "alice", scope.ID, scope.Revision, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Promote(ctx, "alice", stale, SelectedDetailRequest{AnalysisID: analysisID, Chapter: 1}, "k4"); !errors.Is(err, store.ErrStaleScope) {
		t.Fatalf("stale scope promotion: %v", err)
	}
	if runner.count() != 0 {
		t.Fatal("stale promotion dispatched the runner")
	}
}

func TestDetailSnapshotScopeVisibility(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	svc := NewDetailService(h.db, (&fakeDetailRunner{}).run)
	defer svc.Close()
	job, _, err := svc.Promote(ctx, "alice", scope, SelectedDetailRequest{AnalysisID: analysisID, Chapter: 1}, "k")
	if err != nil {
		t.Fatal(err)
	}
	done := waitDetail(t, svc, "alice", job.ID)
	if done.Status != DetailCommitted {
		t.Fatal(done)
	}
	if _, err := svc.Snapshot(ctx, "bob", job.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign snapshot: %v", err)
	}
	if _, err := svc.Snapshot(ctx, "alice", "no-such-job"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown snapshot: %v", err)
	}
	// Moving the reading limit hides prior-generation jobs entirely.
	if _, err := h.db.ChangeLimit(ctx, "alice", scope.ID, scope.Revision, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Snapshot(ctx, "alice", job.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("stale-generation snapshot visible: %v", err)
	}
}

func TestPromoteFailureIsTerminalWithoutRetry(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	runner := &fakeDetailRunner{err: ErrUncertain}
	svc := NewDetailService(h.db, runner.run)
	defer svc.Close()
	job, _, err := svc.Promote(ctx, "alice", scope, SelectedDetailRequest{AnalysisID: analysisID, Chapter: 1}, "k")
	if err != nil {
		t.Fatal(err)
	}
	done := waitDetail(t, svc, "alice", job.ID)
	if done.Status != DetailUncertain || done.FailureCode != "uncertain" {
		t.Fatalf("uncertain terminal wrong: %+v", done)
	}
	// Terminal seeding: a late subscriber gets the terminal snapshot
	// from a fresh broker without any runner call.
	b := svc.BrokerForJob(done)
	if b == nil || runner.count() != 1 {
		t.Fatal("terminal broker must be supplied without dispatch")
	}
}

// --- Guarded publication: a foreign stage cannot overwrite ---

func stageRowForDetail(t *testing.T, db *store.Store, owner, analysisID string, scope store.ReadingScope, cacheKey string) store.StageJob {
	t.Helper()
	row, err := db.CreateStageJob(t.Context(), owner, store.StageJobInput{
		AnalysisID: analysisID, Stage: "beats", CacheKey: cacheKey, ScopeKey: scope.CacheKey(),
		SessionID: scope.ID, OwnerScope: owner, StageVersion: "v1", PromptVersion: "p1",
		SchemaName: "beats", SchemaHash: "hash", Model: savant.Model,
		RangeLo: 1, RangeHi: 2, RegistryHash: "reg", Through: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func TestPublishStageScopedRejectsCrossWorkCrossAnalysisAndStale(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scopeA, analysisA := h.book(t, "alice")
	// A second work, session and analysis for the same owner.
	w2, err := h.db.CreateWork(ctx, "alice", "other", []byte(chapterSource))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.IndexWork(ctx, "alice", w2.ID); err != nil {
		t.Fatal(err)
	}
	sessionB, err := h.db.CreateSession(ctx, "alice", w2.ID)
	if err != nil {
		t.Fatal(err)
	}
	scopeB, err := h.db.Scope(ctx, "alice", sessionB)
	if err != nil {
		t.Fatal(err)
	}
	analysisB, err := h.db.CreateAnalysis(ctx, "alice", w2.ID)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewDetailService(h.db, nil)
	rowA := stageRowForDetail(t, h.db, "alice", analysisA, scopeA, "key-a")
	proj := []byte(`{"beats":[]}`)

	// Cross-work scope into analysis A.
	if _, err := svc.PublishStageScoped(ctx, "alice", analysisA, scopeB, rowA.ID, proj); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("cross-work publish: %v", err)
	}
	// Analysis B publishing analysis A's stage row.
	if _, err := svc.PublishStageScoped(ctx, "alice", analysisB, scopeA, rowA.ID, proj); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("cross-analysis publish: %v", err)
	}
	for _, pair := range []struct{ id string }{{analysisA}, {analysisB}} {
		snap, err := h.db.Snapshot(ctx, "alice", pair.id)
		if err != nil || snap.Revision != 0 || len(snap.Stages) != 0 {
			t.Fatalf("rejected publish mutated snapshot %s: %+v %v", pair.id, snap, err)
		}
	}
	// The correctly bound publish commits exactly once.
	rev, err := svc.PublishStageScoped(ctx, "alice", analysisA, scopeA, rowA.ID, proj)
	if err != nil || rev != 1 {
		t.Fatalf("bound publish: rev=%d err=%v", rev, err)
	}
	// A stale generation cannot publish the next stage either.
	rowA2 := stageRowForDetail(t, h.db, "alice", analysisA, scopeA, "key-a2")
	if _, err := h.db.ChangeLimit(ctx, "alice", scopeA.ID, scopeA.Revision, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishStageScoped(ctx, "alice", analysisA, scopeA, rowA2.ID, proj); !errors.Is(err, store.ErrStaleScope) {
		t.Fatalf("stale-scope publish: %v", err)
	}
	snap, err := h.db.Snapshot(ctx, "alice", analysisA)
	if err != nil || snap.Revision != 1 || len(snap.Stages) != 1 {
		t.Fatalf("snapshot after rejected publishes: %+v %v", snap, err)
	}
}

// --- Stage status aggregation ---

func TestStageStatusesAggregateCommittedAndPending(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	svc := NewDetailService(h.db, nil)

	statuses := func(id string) map[string]StageStatus {
		out, err := svc.StageStatuses(ctx, "alice", id, scope)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]StageStatus{}
		for _, s := range out {
			m[s.Stage] = s
		}
		return m
	}
	// No rows yet: every known stage is pending, never an error.
	got := statuses(analysisID)
	// m2 (T7.1): continuity joins the known stages in stable order.
	ordered, err := svc.StageStatuses(ctx, "alice", analysisID, scope)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, st := range ordered {
		order = append(order, st.Stage)
	}
	wantOrder := []string{"overview", "beats", "scenes", "continuity", "illustrations"}
	if len(order) != len(wantOrder) {
		t.Fatalf("stage order = %v, want %v", order, wantOrder)
	}
	for i := range wantOrder {
		if order[i] != wantOrder[i] {
			t.Fatalf("stage order = %v, want %v (known stages in stable order)", order, wantOrder)
		}
	}
	for _, stage := range []string{"overview", "beats", "scenes", "continuity", "illustrations"} {
		if got[stage].Status != store.StagePending {
			t.Fatalf("empty %s = %+v, want pending", stage, got[stage])
		}
	}
	// Commit overview; fail one beats row, then commit another.
	ovRow2, err := h.db.CreateStageJob(ctx, "alice", store.StageJobInput{
		AnalysisID: analysisID, Stage: "overview", CacheKey: "k-ov2", ScopeKey: scope.CacheKey(),
		SessionID: scope.ID, OwnerScope: "alice", StageVersion: "v1", PromptVersion: "p1",
		SchemaName: "overview", SchemaHash: "hash", Model: savant.Model,
		RangeLo: 1, RangeHi: 3, RegistryHash: "reg", Through: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	beatsBad := stageRowForDetail(t, h.db, "alice", analysisID, scope, "k-bad")
	if err := h.db.MarkStageFailed(ctx, "alice", beatsBad.ID, "boom"); err != nil {
		t.Fatal(err)
	}
	beatsGood := stageRowForDetail(t, h.db, "alice", analysisID, scope, "k-good")
	// Commit order determines revisions: overview, then beats-good.
	if _, err := svc.PublishStageScoped(ctx, "alice", analysisID, scope, ovRow2.ID, []byte(`{"characters":[]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishStageScoped(ctx, "alice", analysisID, scope, beatsGood.ID, []byte(`{"beats":[]}`)); err != nil {
		t.Fatal(err)
	}
	scenesRow, err := h.db.CreateStageJob(ctx, "alice", store.StageJobInput{
		AnalysisID: analysisID, Stage: "scenes", CacheKey: "k-sc", ScopeKey: scope.CacheKey(),
		SessionID: scope.ID, OwnerScope: "alice", StageVersion: "v1", PromptVersion: "p1",
		SchemaName: "scenes", SchemaHash: "hash", Model: savant.Model,
		RangeLo: 1, RangeHi: 3, RegistryHash: "reg", Through: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.db.MarkStageRunning(ctx, "alice", scenesRow.ID); err != nil {
		t.Fatal(err)
	}
	got = statuses(analysisID)
	if got["overview"].Status != store.StageCommitted || got["overview"].Revision == 0 {
		t.Fatalf("overview status: %+v", got["overview"])
	}
	if got["beats"].Status != store.StageCommitted || got["beats"].JobID != beatsGood.ID {
		t.Fatalf("committed beats row must win over the failed one: %+v", got["beats"])
	}
	if got["scenes"].Status != store.StageRunning {
		t.Fatalf("scenes status: %+v", got["scenes"])
	}
	// Foreign analysis is ErrNotFound here too.
	if _, err := svc.StageStatuses(ctx, "bob", analysisID, scope); err == nil {
		t.Fatal("foreign StageStatuses must fail (scope owner mismatch or not found)")
	}
	// An explicit limit naming the last chapter is stored as the
	// whole work: statuses (and binding checks) must still find the
	// rows recorded at through 0.
	doc, err := h.db.Document(ctx, "alice", scope.WorkID)
	if err != nil {
		t.Fatal(err)
	}
	lastSession, err := h.db.CreateSession(ctx, "alice", scope.WorkID)
	if err != nil {
		t.Fatal(err)
	}
	lastScope, err := h.db.ChangeLimit(ctx, "alice", lastSession, 1, len(doc.Chapters))
	if err != nil {
		t.Fatal(err)
	}
	lastStatuses, err := svc.StageStatuses(ctx, "alice", analysisID, lastScope)
	if err != nil {
		t.Fatal(err)
	}
	lastByStage := map[string]StageStatus{}
	for _, s := range lastStatuses {
		lastByStage[s.Stage] = s
	}
	if lastByStage["overview"].Status != store.StageCommitted || lastByStage["overview"].Through != 0 {
		t.Fatalf("explicit-last-chapter scope must normalize to through 0: %+v", lastByStage["overview"])
	}
	if _, err := svc.CheckStageBinding(ctx, "alice", analysisID, lastScope, ovRow2.ID); err == nil {
		t.Fatal("binding with a different session must fail even at the same limit")
	}
	// A row recorded under the explicit-last scope (stored through 0,
	// that session's scope key) binds and publishes under it.
	lastRow, err := h.db.CreateStageJob(ctx, "alice", store.StageJobInput{
		AnalysisID: analysisID, Stage: "beats", CacheKey: "k-last", ScopeKey: lastScope.CacheKey(),
		SessionID: lastScope.ID, OwnerScope: "alice", StageVersion: "v1", PromptVersion: "p1",
		SchemaName: "beats", SchemaHash: "hash", Model: savant.Model,
		RangeLo: 1, RangeHi: 1, RegistryHash: "reg", Through: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishStageScoped(ctx, "alice", analysisID, lastScope, lastRow.ID, []byte(`{"beats":[]}`)); err != nil {
		t.Fatalf("explicit-last-chapter publish must normalize through to 0: %v", err)
	}
}

// m2: the semantic fingerprint uses the effective selection only, so
// chapter=2 and range 2–2 (even with a padded parent beat ID) are
// the same request and converge on one job.
func TestPromoteTwinChapterVsRangeConverges(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	runner := &fakeDetailRunner{}
	svc := NewDetailService(h.db, runner.run)
	defer svc.Close()

	first, _, err := svc.Promote(ctx, "alice", scope, SelectedDetailRequest{AnalysisID: analysisID, Chapter: 2}, "key-chapter")
	if err != nil {
		t.Fatal(err)
	}
	if done := waitDetail(t, svc, "alice", first.ID); done.Status != DetailCommitted {
		t.Fatal(done)
	}
	twin, created, err := svc.Promote(ctx, "alice", scope, SelectedDetailRequest{
		AnalysisID: analysisID, RangeLo: 2, RangeHi: 2, ParentBeatID: "  ",
	}, "key-range")
	if err != nil || created || twin.ID != first.ID {
		t.Fatalf("chapter/range twins did not converge: %+v created=%v err=%v", twin, created, err)
	}
	if runner.count() != 1 {
		t.Fatalf("runner calls = %d, want one maker", runner.count())
	}
}

// m3: key-conflict detection precedes range-bounds validation — a
// reused key with an out-of-bounds payload is a conflict (409 at the
// HTTP layer), not a bounds error; a fresh key with the same invalid
// payload still gets the bounds error.
func TestPromoteKeyConflictBeforeBounds(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	runner := &fakeDetailRunner{}
	svc := NewDetailService(h.db, runner.run)
	defer svc.Close()

	job, _, err := svc.Promote(ctx, "alice", scope, SelectedDetailRequest{AnalysisID: analysisID, Chapter: 2}, "key-1")
	if err != nil {
		t.Fatal(err)
	}
	_ = waitDetail(t, svc, "alice", job.ID)
	if _, _, err := svc.Promote(ctx, "alice", scope, SelectedDetailRequest{AnalysisID: analysisID, Chapter: 99}, "key-1"); !errors.Is(err, ErrDetailConflict) {
		t.Fatalf("reused key with invalid payload: %v, want ErrDetailConflict", err)
	}
	if _, _, err := svc.Promote(ctx, "alice", scope, SelectedDetailRequest{AnalysisID: analysisID, Chapter: 99}, "key-fresh"); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("fresh key with invalid payload: %v, want ErrInvalid", err)
	}
	if runner.count() != 1 {
		t.Fatalf("runner calls = %d, want only the original maker", runner.count())
	}
}

// m4: a closed service dispatches nothing new.
func TestPromoteAfterCloseBusy(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	runner := &fakeDetailRunner{}
	svc := NewDetailService(h.db, runner.run)
	svc.Close()
	if _, _, err := svc.Promote(ctx, "alice", scope, SelectedDetailRequest{AnalysisID: analysisID, Chapter: 1}, "k"); !errors.Is(err, ErrDetailBusy) {
		t.Fatalf("post-Close promote: %v, want ErrDetailBusy", err)
	}
	if runner.count() != 0 {
		t.Fatal("post-Close promote dispatched the runner")
	}
}

// M1 retry at the promoter layer: a failed job stays reachable by
// its own key, but a new key for the same selection starts a fresh
// job that can succeed once the candidate is grounded.
func TestPromoteRetryAfterFailureNewKey(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	var calls atomic.Int64
	runner := func(_ context.Context, _ string, _ DetailRunRequest) (DetailRunResult, error) {
		if calls.Add(1) == 1 {
			return DetailRunResult{}, savant.ErrOutput
		}
		return DetailRunResult{StageJobID: "stage-ok", Revision: 3}, nil
	}
	svc := NewDetailService(h.db, runner)
	defer svc.Close()
	req := SelectedDetailRequest{AnalysisID: analysisID, Chapter: 1}

	failed, _, err := svc.Promote(ctx, "alice", scope, req, "key-fail")
	if err != nil {
		t.Fatal(err)
	}
	if done := waitDetail(t, svc, "alice", failed.ID); done.Status != DetailFailed || done.FailureCode != "output" {
		t.Fatalf("first job = %+v, want failed/output", done)
	}
	retry, created, err := svc.Promote(ctx, "alice", scope, req, "key-retry")
	if err != nil || !created || retry.ID == failed.ID {
		t.Fatalf("retry with new key = %+v created=%v err=%v, want a fresh job", retry, created, err)
	}
	if done := waitDetail(t, svc, "alice", retry.ID); done.Status != DetailCommitted {
		t.Fatalf("retry job = %+v, want committed", done)
	}
	if calls.Load() != 2 {
		t.Fatalf("runner calls = %d, want failure then success", calls.Load())
	}
	// The original key no longer replays the failed job forever
	// (T9.3 r3): with a committed twin now holding the semantic
	// request, the same-key retry converges onto it (no dispatch)
	// instead of replaying the failure.
	replay, created, err := svc.Promote(ctx, "alice", scope, req, "key-fail")
	if err != nil || created || replay.ID != retry.ID || replay.Status != DetailCommitted {
		t.Fatalf("original-key retry = %+v created=%v err=%v, want the committed twin", replay, created, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("runner calls = %d, want failure + new-key success only", calls.Load())
	}
	// And it now replays identically under the original key.
	again, created, err := svc.Promote(ctx, "alice", scope, req, "key-fail")
	if err != nil || created || again.ID != retry.ID || again.Status != DetailCommitted {
		t.Fatalf("committed same-key replay = %+v created=%v err=%v", again, created, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("committed replay dispatched: calls = %d", calls.Load())
	}
}

// TestPromoteSameKeyAfterFailureMintsFreshJob (T9.3 r3): a failed
// job reached by its own idempotency key is replaced by a fresh
// dispatch on same-key/same-payload retry; committed and running
// jobs still replay under the same key, and a different payload
// under the same key still conflicts.
func TestPromoteSameKeyAfterFailureMintsFreshJob(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	var calls atomic.Int64
	runner := func(_ context.Context, _ string, _ DetailRunRequest) (DetailRunResult, error) {
		if calls.Add(1) == 1 {
			return DetailRunResult{}, savant.ErrOutput
		}
		return DetailRunResult{StageJobID: "stage-ok", Revision: 3}, nil
	}
	svc := NewDetailService(h.db, runner)
	defer svc.Close()
	req := SelectedDetailRequest{AnalysisID: analysisID, Chapter: 1}

	failed, _, err := svc.Promote(ctx, "alice", scope, req, "key-det")
	if err != nil {
		t.Fatal(err)
	}
	if done := waitDetail(t, svc, "alice", failed.ID); done.Status != DetailFailed {
		t.Fatalf("first job = %+v, want failed", done)
	}
	// Same key, same payload: fresh job dispatched.
	retry, created, err := svc.Promote(ctx, "alice", scope, req, "key-det")
	if err != nil || !created || retry.ID == failed.ID {
		t.Fatalf("same-key retry = %+v created=%v err=%v, want fresh job", retry, created, err)
	}
	if done := waitDetail(t, svc, "alice", retry.ID); done.Status != DetailCommitted {
		t.Fatalf("same-key retry job = %+v, want committed", done)
	}
	if calls.Load() != 2 {
		t.Fatalf("runner calls = %d, want 2", calls.Load())
	}
	// Same key, committed: replay, no dispatch.
	replay, created, err := svc.Promote(ctx, "alice", scope, req, "key-det")
	if err != nil || created || replay.ID != retry.ID || replay.Status != DetailCommitted {
		t.Fatalf("committed replay = %+v created=%v err=%v", replay, created, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("committed replay dispatched: calls = %d", calls.Load())
	}
	// Same key, different payload: still a conflict, no dispatch.
	other := SelectedDetailRequest{AnalysisID: analysisID, Chapter: 2}
	if _, _, err := svc.Promote(ctx, "alice", scope, other, "key-det"); !errors.Is(err, ErrDetailConflict) {
		t.Fatalf("same key different payload: %v, want conflict", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("conflicting retry dispatched: calls = %d", calls.Load())
	}

	// Running job under the same key: converges on the same job.
	svc2runner := &fakeDetailRunner{release: make(chan struct{}), entered: make(chan struct{})}
	svc2 := NewDetailService(h.db, svc2runner.run)
	defer svc2.Close()
	running, created, err := svc2.Promote(ctx, "alice", scope, req, "key-run")
	if err != nil || !created {
		t.Fatalf("running promote: %+v created=%v err=%v", running, created, err)
	}
	<-svc2runner.entered
	twin, created, err := svc2.Promote(ctx, "alice", scope, req, "key-run")
	if err != nil || created || twin.ID != running.ID {
		t.Fatalf("running same-key retry = %+v created=%v err=%v, want same job", twin, created, err)
	}
	if svc2runner.count() != 1 {
		t.Fatalf("running retry dispatched: calls = %d", svc2runner.count())
	}
	close(svc2runner.release)
	if done := waitDetail(t, svc2, "alice", running.ID); done.Status != DetailCommitted {
		t.Fatalf("running job = %+v, want committed", done)
	}
}

// m1: StageStatuses checks pending charges across the whole stage
// group (an earlier pending row must not be hidden by a later
// validated row) and binds the analysis to the scope's work.
func TestStageStatusesGroupPendingAndWorkBinding(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	svc := NewDetailService(h.db, nil)

	// Earlier beats row with an unconfirmed (pending-charge) attempt.
	oldRow := stageRowForDetail(t, h.db, "alice", analysisID, scope, "k-old-pending")
	callID, err := h.db.StartCall(ctx, "alice", oldRow.ID, savant.Model)
	if err != nil {
		t.Fatal(err)
	}
	rates, err := store.NewRates(savant.Model, 10, 2, 30)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.db.ReserveCharge(ctx, store.Billing{Ref: callID, Reader: "alice", Work: scope.WorkID},
		store.Limits{Public: cost.Dollar}, rates, savant.Budget{InputUpperBound: 10, OutputLimit: 10}); err != nil {
		t.Fatal(err)
	}
	// Latest beats row is validated (in-flight publication).
	newRow := stageRowForDetail(t, h.db, "alice", analysisID, scope, "k-new-validated")
	if err := h.db.SetStageValidated(ctx, "alice", newRow.ID, []byte(`{"beats":[]}`)); err != nil {
		t.Fatal(err)
	}
	statuses, err := svc.StageStatuses(ctx, "alice", analysisID, scope)
	if err != nil {
		t.Fatal(err)
	}
	byStage := map[string]StageStatus{}
	for _, s := range statuses {
		byStage[s.Stage] = s
	}
	if byStage["beats"].Status != store.StageUncertain {
		t.Fatalf("beats status = %+v, want uncertain (earlier pending attempt must not be hidden)", byStage["beats"])
	}

	// Cross-work scope binding: consistent with CheckStageBinding.
	w2, err := h.db.CreateWork(ctx, "alice", "other", []byte(chapterSource))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.IndexWork(ctx, "alice", w2.ID); err != nil {
		t.Fatal(err)
	}
	session2, err := h.db.CreateSession(ctx, "alice", w2.ID)
	if err != nil {
		t.Fatal(err)
	}
	scope2, err := h.db.Scope(ctx, "alice", session2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StageStatuses(ctx, "alice", analysisID, scope2); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("cross-work StageStatuses: %v, want ErrInvalid", err)
	}
}

// Round-2 minor: a contradictory selection (chapter encoded
// outside an also-encoded range) is invalid even when its raw
// range would replay an existing job by key; a consistent
// chapter+range encoding of the same selection still replays.
func TestPromoteContradictoryChapterRangeNotReplayed(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	runner := &fakeDetailRunner{}
	svc := NewDetailService(h.db, runner.run)
	defer svc.Close()

	job, _, err := svc.Promote(ctx, "alice", scope, SelectedDetailRequest{AnalysisID: analysisID, Chapter: 2}, "key-1")
	if err != nil {
		t.Fatal(err)
	}
	_ = waitDetail(t, svc, "alice", job.ID)

	bad := SelectedDetailRequest{AnalysisID: analysisID, Chapter: 99, RangeLo: 2, RangeHi: 2}
	if _, _, err := svc.Promote(ctx, "alice", scope, bad, "key-1"); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("contradictory chapter+range with reused key: %v, want ErrInvalid (not replay/conflict)", err)
	}
	// Round-3 minor: a negative chapter encoded with a range is
	// contradictory too (Chapter != 0), never a silent replay.
	neg := SelectedDetailRequest{AnalysisID: analysisID, Chapter: -5, RangeLo: 2, RangeHi: 2}
	if _, _, err := svc.Promote(ctx, "alice", scope, neg, "key-1"); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("negative chapter+range with reused key: %v, want ErrInvalid before replay", err)
	}
	if _, _, err := svc.Promote(ctx, "alice", scope, neg, "key-fresh-neg"); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("negative chapter+range with fresh key: %v, want ErrInvalid", err)
	}
	if _, _, err := svc.Promote(ctx, "alice", scope, bad, "key-fresh"); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("contradictory chapter+range with fresh key: %v, want ErrInvalid", err)
	}
	// Consistent dual encoding of the same selection replays.
	good := SelectedDetailRequest{AnalysisID: analysisID, Chapter: 2, RangeLo: 2, RangeHi: 2}
	replay, created, err := svc.Promote(ctx, "alice", scope, good, "key-1")
	if err != nil || created || replay.ID != job.ID {
		t.Fatalf("consistent chapter+range replay = %+v created=%v err=%v, want the original job", replay, created, err)
	}
	if runner.count() != 1 {
		t.Fatalf("runner calls = %d, want only the original maker", runner.count())
	}
}

// Mention phrases over the 8-token cap never resolve; exactly 8 do.
func TestResolveMentionsPhraseTokenCap(t *testing.T) {
	nine := "One Two Three Four Five Six Seven Eight Nine"
	eight := "One Two Three Four Five Six Seven Eight"
	cast := []CastMention{
		{ID: "char_nine", Name: nine},
		{ID: "char_eight", Name: eight},
	}
	if got := ResolveMentions(nine+".", cast); len(got) != 1 || got[0].CharacterID != "char_eight" {
		t.Fatalf("9-token phrase must be ignored, 8-token prefix resolves: %+v", got)
	}
	if got := ResolveMentions("Nine smiled.", cast); len(got) != 0 {
		t.Fatalf("over-cap name leaked a partial match: %+v", got)
	}
}
