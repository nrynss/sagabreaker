package privacy_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	keelcache "github.com/nrynss/keel/cache"
	"github.com/nrynss/keel/erase"
	"github.com/nrynss/keel/job"
	"github.com/nrynss/keel/stream"
	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/atlas"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

const chapterSource = "\ufeffPrologue\r\nChapter I. The visit\r\nA traveller appeared.\r\n" +
	"Chapter II. The reveal\r\nHer real name is Wren.\nChapter III\nEpilogue"

var recordSchema = &savant.Schema{Name: "record", Definition: []byte(
	`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"],"additionalProperties":false}`)}

// fakeTransport counts provider calls and delegates to a per-test handler.
type fakeTransport struct {
	mu      sync.Mutex
	calls   int
	handler func(call int, req *http.Request, body []byte) (*http.Response, error)
}

func (f *fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	f.mu.Lock()
	f.calls++
	call := f.calls
	handler := f.handler
	f.mu.Unlock()
	if handler == nil {
		return completedResponse(fmt.Sprintf(`{"name":"call-%d"}`, call)), nil
	}
	return handler(call, req, body)
}

func (f *fakeTransport) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func completedResponse(text string) *http.Response {
	env := map[string]any{
		"id": "resp_local", "model": savant.Model, "status": "completed",
		"usage": map[string]any{
			"input_tokens": 100, "input_tokens_details": map[string]any{"cached_tokens": 80},
			"output_tokens": 24, "output_tokens_details": map[string]any{"reasoning_tokens": 18},
			"total_tokens": 124,
		},
		"output": []any{map[string]any{
			"type": "message", "status": "completed", "role": "assistant", "phase": "final_answer",
			"content": []any{map[string]any{"type": "output_text", "text": text}},
		}},
	}
	raw, _ := json.Marshal(env)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"req_local"}},
		Body:       io.NopCloser(strings.NewReader(string(raw))),
	}
}

// spyInvalidator wraps the real shared cache, recording every key and
// whether a maker was mid-flight at the moment Invalidate entered and
// whether it had exited by the time Invalidate returned.
type spyInvalidator struct {
	inner                 *keelcache.Cache
	makerDone             *atomic.Bool
	fail                  atomic.Bool
	mu                    sync.Mutex
	keys                  []string
	entered               chan struct{}
	enteredOnce           sync.Once
	enteredWhileMakerLive atomic.Bool
	afterMakerDone        atomic.Bool
}

func newSpy(inner *keelcache.Cache, makerDone *atomic.Bool) *spyInvalidator {
	return &spyInvalidator{inner: inner, makerDone: makerDone, entered: make(chan struct{})}
}

func (s *spyInvalidator) Invalidate(ctx context.Context, key string) error {
	if s.makerDone != nil && !s.makerDone.Load() {
		s.enteredWhileMakerLive.Store(true)
	}
	s.mu.Lock()
	s.keys = append(s.keys, key)
	s.mu.Unlock()
	s.enteredOnce.Do(func() { close(s.entered) })
	if s.fail.Load() {
		return errors.New("injected cache fault")
	}
	err := s.inner.Invalidate(ctx, key)
	if s.makerDone != nil && s.makerDone.Load() {
		s.afterMakerDone.Store(true)
	}
	return err
}

func (s *spyInvalidator) invalidated() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.keys...)
}

type harness struct {
	root   string
	db     *store.Store
	ft     *fakeTransport
	cache  *keelcache.Cache
	runner *job.Runner
	keel   *erase.Eraser
	stages *analysis.Stages
	rd     *reader.Reader
	closed bool
}

func newHarness(t *testing.T, ft *fakeTransport) *harness {
	t.Helper()
	h := &harness{root: t.TempDir(), ft: ft}
	h.open(t)
	t.Cleanup(h.close)
	return h
}

func (h *harness) open(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	db, err := store.Open(ctx, h.root)
	if err != nil {
		t.Fatal(err)
	}
	h.db = db
	h.closed = false
	rates, err := store.NewRates(savant.Model, 10, 2, 30)
	if err != nil {
		t.Fatal(err)
	}
	admission, err := analysis.NewAdmission(db, analysis.AdmissionConfig{
		Provider: savant.Config{APIKey: "fixture", Transport: h.ft},
		Rates:    rates, Slots: 2, PerMinute: 60000,
	})
	if err != nil {
		t.Fatal(err)
	}
	cache, err := analysis.OpenCache(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	h.cache = cache
	runner, keelEraser, err := reader.OpenEraseRunner(ctx, db, stream.New(stream.Config{}), 4, cache)
	if err != nil {
		t.Fatal(err)
	}
	h.runner = runner
	h.keel = keelEraser
	h.stages = analysis.NewStages(db, admission, cache, runner)
	h.rd = reader.New(db)
}

func (h *harness) close() {
	if !h.closed {
		h.closed = true
		_ = h.db.Close()
	}
}

func (h *harness) reopen(t *testing.T) {
	t.Helper()
	h.close()
	h.open(t)
}

func (h *harness) eraser(cacheInv reader.CacheInvalidator) *reader.Eraser {
	return reader.NewEraser(reader.EraseConfig{
		Store: h.db, Reader: h.rd, Cache: cacheInv, Runner: h.runner, Keel: h.keel,
	})
}

func (h *harness) privateBook(t *testing.T, owner string) (store.ReadingScope, string, string) {
	t.Helper()
	ctx := t.Context()
	w, err := h.db.CreateWork(ctx, owner, "book", []byte(chapterSource))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.IndexWork(ctx, owner, w.ID); err != nil {
		t.Fatal(err)
	}
	session, err := h.db.CreateSession(ctx, owner, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := h.db.Scope(ctx, owner, session)
	if err != nil {
		t.Fatal(err)
	}
	analysisID, err := h.db.CreateAnalysis(ctx, owner, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	return scope, analysisID, w.ID
}

func (h *harness) publicBook(t *testing.T, publisher, readerOwner string) (store.ReadingScope, string, string) {
	t.Helper()
	ctx := t.Context()
	w, err := h.db.CreatePublicEdition(ctx, publisher, "public book", []byte(chapterSource))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.IndexWork(ctx, publisher, w.ID); err != nil {
		t.Fatal(err)
	}
	session, err := h.db.CreateSession(ctx, readerOwner, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := h.db.Scope(ctx, readerOwner, session)
	if err != nil {
		t.Fatal(err)
	}
	analysisID, err := h.db.CreateAnalysis(ctx, readerOwner, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	return scope, analysisID, w.ID
}

func specFor(scope store.ReadingScope, analysisID, source string) analysis.Spec {
	return analysis.Spec{
		AnalysisID: analysisID, Scope: scope, Stage: "overview", StageVersion: "v1",
		PromptVersion: "overview-v1", Schema: recordSchema, Model: savant.Model,
		RangeLo: 1, RangeHi: 8, RegistryHash: analysis.RegistryHashOf(nil),
		Instructions: "Extract JSON.", Source: source, TaskText: "extract names",
		MaxOutputTokens: 1024, MaxAttempts: 3,
	}
}

func notFound(t *testing.T, name string, err error) {
	t.Helper()
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("%s: %v, want ErrNotFound", name, err)
	}
}

func waitSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// Done-when 1: a maker blocked mid-write, the work deleted, the maker
// released -- no later read, publish or cache hit may resurrect it.
func TestMidWriteMakerCannotResurrectErasedWork(t *testing.T) {
	ctx := t.Context()
	entered := make(chan struct{})
	release := make(chan struct{})
	var makerDone atomic.Bool
	var once sync.Once
	ft := &fakeTransport{handler: func(call int, _ *http.Request, _ []byte) (*http.Response, error) {
		if call == 2 {
			once.Do(func() { close(entered) })
			<-release
			makerDone.Store(true)
		}
		return completedResponse(fmt.Sprintf(`{"name":"call-%d"}`, call)), nil
	}}
	h := newHarness(t, ft)

	// Bob's book and stage complete first (provider call 1).
	bobScope, bobAnalysis, bobWork := h.privateBook(t, "bob")
	bobSpec := specFor(bobScope, bobAnalysis, "FULLSOURCE bob")
	if _, err := h.stages.Run(ctx, bobSpec); err != nil {
		t.Fatal(err)
	}

	// Alice's maker blocks inside the provider (call 2).
	aliceScope, aliceAnalysis, aliceWork := h.privateBook(t, "alice")
	view, err := h.rd.Open(ctx, "alice", aliceScope.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	aliceSpec := specFor(aliceScope, aliceAnalysis, "FULLSOURCE alice")
	type runResult struct {
		out analysis.Outcome
		err error
	}
	runCh := make(chan runResult, 1)
	go func() {
		out, err := h.stages.Run(ctx, aliceSpec)
		runCh <- runResult{out, err}
	}()
	waitSignal(t, entered, "maker entering provider")

	// Erase from another goroutine: it revokes first, then its cache
	// phase blocks in Invalidate behind the live maker.
	spy := newSpy(h.cache, &makerDone)
	eraser := h.eraser(spy)
	type eraseResult struct {
		op  store.EraseOperation
		err error
	}
	eraseCh := make(chan eraseResult, 1)
	go func() {
		op, err := eraser.Erase(ctx, "alice", aliceWork)
		eraseCh <- eraseResult{op, err}
	}()
	waitSignal(t, spy.entered, "cache invalidation starting")

	if !spy.enteredWhileMakerLive.Load() {
		t.Fatal("Invalidate was not invoked while the maker was live")
	}
	if err := view.Check(); !errors.Is(err, store.ErrErased) {
		t.Fatalf("active view after revoke: %v, want ErrErased", err)
	}
	select {
	case <-view.Context().Done():
	default:
		t.Fatal("active view context still live after revoke")
	}
	_, err = h.db.Work(ctx, "alice", aliceWork)
	notFound(t, "Work during erase", err)

	// A fresh maker attempt for the same work refuses pre-dispatch.
	if _, err := h.stages.Run(ctx, aliceSpec); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Run during erase: %v, want ErrNotFound", err)
	}
	if ft.count() != 2 {
		t.Fatalf("provider calls = %d, want 2 (refused run must not dispatch)", ft.count())
	}

	// Release the blocked maker: its commit-time gate must fail
	// closed and store no cache entry.
	close(release)
	run := <-runCh
	if !errors.Is(run.err, store.ErrNotFound) {
		t.Fatalf("blocked maker run: %v, want ErrNotFound", run.err)
	}
	erased := <-eraseCh
	if erased.err != nil {
		t.Fatalf("erase: %v", erased.err)
	}
	if erased.op.State != store.EraseDone {
		t.Fatalf("operation = %+v, want done", erased.op)
	}
	if len(spy.invalidated()) != 1 {
		t.Fatalf("invalidated keys = %v, want exactly the stage key", spy.invalidated())
	}
	if !spy.afterMakerDone.Load() {
		t.Fatal("Invalidate returned before the maker exited (outside-maker ordering broken)")
	}

	// Nothing resurrects: reads, healing, new makers and cache hits
	// are all refused, and no further provider call happens.
	_, err = h.db.Work(ctx, "alice", aliceWork)
	notFound(t, "Work after erase", err)
	_, err = h.db.Original(ctx, "alice", aliceWork)
	notFound(t, "Original after erase", err)
	_, err = h.db.Snapshot(ctx, "alice", aliceAnalysis)
	notFound(t, "Snapshot after erase", err)
	_, err = h.db.Scope(ctx, "alice", aliceScope.ID)
	notFound(t, "Scope after erase", err)
	if _, err := h.rd.Open(ctx, "alice", aliceScope.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("reader.Open after erase: %v", err)
	}
	atlasSvc := atlas.New(h.db, h.stages, h.rd)
	if _, err := atlasSvc.Get(ctx, "alice", aliceAnalysis, 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("atlas heal after erase: %v, want ErrNotFound", err)
	}
	if _, err := h.stages.Run(ctx, aliceSpec); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Run after erase: %v, want ErrNotFound", err)
	}
	if ft.count() != 2 {
		t.Fatalf("provider calls after erase = %d, want 2", ft.count())
	}
	entries, err := os.ReadDir(filepath.Join(h.root, "sagabreaker", "originals"))
	if err != nil {
		t.Fatal(err)
	}
	// Bob's original remains; Alice's blob is gone.
	if len(entries) != 1 {
		t.Fatalf("originals after erase = %d entries, want Bob's only", len(entries))
	}

	// Bob is fully intact and replays without a provider call.
	if _, err := h.db.Work(ctx, "bob", bobWork); err != nil {
		t.Fatalf("bob Work: %v", err)
	}
	if _, err := h.db.Original(ctx, "bob", bobWork); err != nil {
		t.Fatalf("bob Original: %v", err)
	}
	if _, err := h.stages.Run(ctx, bobSpec); err != nil {
		t.Fatalf("bob replay: %v", err)
	}
	if ft.count() != 2 {
		t.Fatalf("provider calls after bob replay = %d, want 2", ft.count())
	}
}

// Done-when 2 (failure half): a failed erasure persists revoked, and
// after a restart it resumes to completion without touching Bob.
func TestFailedErasureResumesAfterRestart(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})

	bobScope, bobAnalysis, bobWork := h.privateBook(t, "bob")
	bobSpec := specFor(bobScope, bobAnalysis, "FULLSOURCE bob")
	if _, err := h.stages.Run(ctx, bobSpec); err != nil {
		t.Fatal(err)
	}
	aliceScope, aliceAnalysis, aliceWork := h.privateBook(t, "alice")
	aliceSpec := specFor(aliceScope, aliceAnalysis, "FULLSOURCE alice")
	if _, err := h.stages.Run(ctx, aliceSpec); err != nil {
		t.Fatal(err)
	}
	if h.ft.count() != 2 {
		t.Fatalf("setup calls = %d, want 2", h.ft.count())
	}

	// Inject failure at the cache phase.
	spy := newSpy(h.cache, nil)
	spy.fail.Store(true)
	eraser := h.eraser(spy)
	if _, err := eraser.Erase(ctx, "alice", aliceWork); err == nil {
		t.Fatal("erase with failing cache phase succeeded")
	}
	op, err := h.db.EraseOperationForWork(ctx, "alice", aliceWork)
	if err != nil {
		t.Fatal(err)
	}
	if op.State != store.EraseFailed || op.Phase != store.ErasePhaseCache {
		t.Fatalf("failed op = %+v, want failed/cache", op)
	}
	// Access stayed revoked through the failure.
	_, err = h.db.Work(ctx, "alice", aliceWork)
	notFound(t, "Work after failed erase", err)

	// Restart: fresh store/cache/runner over the same root, then
	// resume with a healthy cache.
	h.reopen(t)
	eraser2 := h.eraser(h.cache)
	done, err := eraser2.Resume(ctx, "alice", aliceWork)
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if done.State != store.EraseDone {
		t.Fatalf("resumed op = %+v, want done", done)
	}
	_, err = h.db.Work(ctx, "alice", aliceWork)
	notFound(t, "Work after resume", err)
	_, err = h.db.Snapshot(ctx, "alice", aliceAnalysis)
	notFound(t, "Snapshot after resume", err)
	_, err = h.db.Scope(ctx, "alice", aliceScope.ID)
	notFound(t, "Scope after resume", err)
	if h.ft.count() != 2 {
		t.Fatalf("provider calls = %d, want 2 (resume replays nothing)", h.ft.count())
	}
	entries, err := os.ReadDir(filepath.Join(h.root, "sagabreaker", "originals"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("originals after resume = %d, want Bob's only", len(entries))
	}

	// Bob untouched by the restart resume.
	if _, err := h.db.Work(ctx, "bob", bobWork); err != nil {
		t.Fatalf("bob Work: %v", err)
	}
	if _, err := h.stages.Run(ctx, bobSpec); err != nil {
		t.Fatalf("bob replay: %v", err)
	}
	if h.ft.count() != 2 {
		t.Fatalf("provider calls after bob replay = %d, want 2", h.ft.count())
	}
}

// Public semantics: erasing one reader's footprint on a public
// edition preserves the edition, its blob, other readers' analyses
// and the shared public cache entry.
func TestPublicReaderErasePreservesSharedArtifacts(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})

	aliceScope, aliceAnalysis, workID := h.publicBook(t, "publisher", "alice")
	bobScope, bobAnalysis, _ := h.publicBookLight(t, workID, "bob")
	_ = bobScope

	src := "FULLSOURCE public whole"
	if _, err := h.stages.Run(ctx, specFor(aliceScope, aliceAnalysis, src)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.stages.Run(ctx, specFor(bobScope, bobAnalysis, src)); err != nil {
		t.Fatal(err)
	}
	if h.ft.count() != 1 {
		t.Fatalf("public whole-work setup calls = %d, want 1 shared maker", h.ft.count())
	}

	spy := newSpy(h.cache, nil)
	eraser := h.eraser(spy)
	op, err := eraser.Erase(ctx, "alice", workID)
	if err != nil {
		t.Fatalf("erase public footprint: %v", err)
	}
	if op.Kind != store.EraseKindPublicReader || op.State != store.EraseDone {
		t.Fatalf("op = %+v", op)
	}
	if len(spy.invalidated()) != 0 {
		t.Fatalf("shared public keys invalidated: %v, want none", spy.invalidated())
	}

	// Alice's footprint is gone; the edition itself is not.
	_, err = h.db.Snapshot(ctx, "alice", aliceAnalysis)
	notFound(t, "alice Snapshot", err)
	_, err = h.db.Scope(ctx, "alice", aliceScope.ID)
	notFound(t, "alice Scope", err)
	if _, err := h.db.Work(ctx, "alice", workID); err != nil {
		t.Fatalf("alice Work on preserved edition: %v", err)
	}
	if _, err := h.db.Work(ctx, "publisher", workID); err != nil {
		t.Fatalf("publisher Work: %v", err)
	}
	if raw, err := h.db.Original(ctx, "publisher", workID); err != nil || string(raw) != chapterSource {
		t.Fatalf("publisher Original = %q, %v", raw, err)
	}

	// Bob keeps working, and a brand-new Bob analysis hits the
	// preserved shared cache entry with no provider call.
	if _, err := h.db.Snapshot(ctx, "bob", bobAnalysis); err != nil {
		t.Fatalf("bob Snapshot: %v", err)
	}
	bobAnalysis2, err := h.db.CreateAnalysis(ctx, "bob", workID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.stages.Run(ctx, specFor(bobScope, bobAnalysis2, src)); err != nil {
		t.Fatalf("bob fresh-analysis run: %v", err)
	}
	if h.ft.count() != 1 {
		t.Fatalf("provider calls = %d, want 1 (public cache entry must survive)", h.ft.count())
	}
}

// publicBookLight opens a second reader's session+analysis on an
// existing public edition.
func (h *harness) publicBookLight(t *testing.T, workID, readerOwner string) (store.ReadingScope, string, error) {
	t.Helper()
	ctx := t.Context()
	session, err := h.db.CreateSession(ctx, readerOwner, workID)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := h.db.Scope(ctx, readerOwner, session)
	if err != nil {
		t.Fatal(err)
	}
	analysisID, err := h.db.CreateAnalysis(ctx, readerOwner, workID)
	if err != nil {
		t.Fatal(err)
	}
	return scope, analysisID, nil
}
