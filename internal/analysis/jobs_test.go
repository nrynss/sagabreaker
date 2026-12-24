package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nrynss/keel/job"
	"github.com/nrynss/keel/stream"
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
	bodies  []string
	handler func(call int, req *http.Request, body []byte) (*http.Response, error)
}

func (f *fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	f.mu.Lock()
	f.calls++
	call := f.calls
	f.bodies = append(f.bodies, string(body))
	handler := f.handler
	f.mu.Unlock()
	if handler == nil {
		return completedResponse(`{"name":"Wren"}`), nil
	}
	return handler(call, req, body)
}

func (f *fakeTransport) setHandler(h func(call int, req *http.Request, body []byte) (*http.Response, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handler = h
}

func (f *fakeTransport) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeTransport) body(i int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bodies[i]
}

func providerResponse(status, text string) *http.Response {
	itemStatus := "completed"
	if status == "incomplete" {
		itemStatus = "incomplete"
	}
	env := map[string]any{
		"id": "resp_local", "model": savant.Model, "status": status,
		"usage": map[string]any{
			"input_tokens": 100, "input_tokens_details": map[string]any{"cached_tokens": 80},
			"output_tokens": 24, "output_tokens_details": map[string]any{"reasoning_tokens": 18},
			"total_tokens": 124,
		},
		"output": []any{map[string]any{
			"type": "message", "status": itemStatus, "role": "assistant", "phase": "final_answer",
			"content": []any{map[string]any{"type": "output_text", "text": text}},
		}},
	}
	if status == "incomplete" {
		env["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
	}
	raw, _ := json.Marshal(env)
	return savant.StreamFixture("req_local", raw)
}

func completedResponse(text string) *http.Response { return providerResponse("completed", text) }
func incompleteResponse() *http.Response           { return providerResponse("incomplete", `{"name":"Wr`) }

type harness struct {
	root   string
	db     *store.Store
	ft     *fakeTransport
	st     *Stages
	closed bool
}

func openStages(t *testing.T, db *store.Store, ft *fakeTransport) *Stages {
	t.Helper()
	rates, err := store.NewRates(savant.Model, 10, 2, 30)
	if err != nil {
		t.Fatal(err)
	}
	admission, err := NewAdmission(db, AdmissionConfig{
		Provider: savant.Config{APIKey: "fixture", Transport: ft},
		Rates:    rates, Slots: 2, PerMinute: 60000,
	})
	if err != nil {
		t.Fatal(err)
	}
	c, err := OpenCache(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	runner, err := OpenRunner(t.Context(), db, stream.New(stream.Config{}), 4)
	if err != nil {
		t.Fatal(err)
	}
	return NewStages(db, admission, c, runner)
}

func newHarness(t *testing.T, ft *fakeTransport) *harness {
	t.Helper()
	root := t.TempDir()
	db, err := store.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{root: root, db: db, ft: ft, st: openStages(t, db, ft)}
	t.Cleanup(h.close)
	return h
}

func (h *harness) close() {
	if !h.closed {
		h.closed = true
		_ = h.db.Close()
	}
}

func (h *harness) openDB(t *testing.T) *store.Store {
	t.Helper()
	db, err := store.Open(t.Context(), h.root)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// book creates a private indexed work, a session and an analysis.
func (h *harness) book(t *testing.T, owner string) (store.ReadingScope, string) {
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
	return scope, analysisID
}

func (h *harness) limitedScope(t *testing.T, owner, workID string) store.ReadingScope {
	t.Helper()
	ctx := t.Context()
	session, err := h.db.CreateSession(ctx, owner, workID)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := h.db.ChangeLimit(ctx, owner, session, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	return scope
}

func specFor(scope store.ReadingScope, analysisID, source string) Spec {
	return Spec{
		AnalysisID: analysisID, Scope: scope, Stage: "overview", StageVersion: "v1",
		PromptVersion: "overview-v1", Schema: recordSchema, Model: savant.Model,
		RangeLo: 1, RangeHi: 8, RegistryHash: RegistryHashOf(nil),
		Instructions: "Extract JSON.", Source: source, TaskText: "extract names",
		MaxOutputTokens: 1024, MaxAttempts: 3,
	}
}

func waitTerminal(t *testing.T, st *Stages, owner, id string) job.Result {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		res, err := st.JobResult(t.Context(), owner, id)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != job.StatusRunning && res.Status != job.StatusQueued {
			return res
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s still %s", id, res.Status)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestConcurrentSameKeySharesMaker(t *testing.T) {
	ctx := t.Context()
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	ft := &fakeTransport{handler: func(int, *http.Request, []byte) (*http.Response, error) {
		once.Do(func() { close(entered) })
		<-release
		return completedResponse(`{"name":"Wren"}`), nil
	}}
	h := newHarness(t, ft)
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE shared prefix")

	type outcome struct {
		out Outcome
		err error
	}
	results := make(chan outcome, 2)
	go func() { out, err := h.st.Run(ctx, spec); results <- outcome{out, err} }()
	<-entered // first maker is inside the provider; its flight is registered
	go func() { out, err := h.st.Run(ctx, spec); results <- outcome{out, err} }()
	close(release)

	first, second := <-results, <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("%v %v", first.err, second.err)
	}
	if ft.count() != 1 {
		t.Fatalf("provider calls = %d, want one shared maker", ft.count())
	}
	if string(first.out.Projection) != `{"name":"Wren"}` || string(second.out.Projection) != `{"name":"Wren"}` {
		t.Fatal(first.out, second.out)
	}
	if first.out.Revision != second.out.Revision || first.out.JobID != second.out.JobID {
		t.Fatal("coalesced callers disagree", first.out, second.out)
	}
	snap, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || len(snap.Stages) != 1 || snap.Revision != first.out.Revision {
		t.Fatal(snap, err)
	}
}

func TestDifferentOwnersNeverShare(t *testing.T) {
	ctx := t.Context()
	ft := &fakeTransport{handler: func(call int, _ *http.Request, _ []byte) (*http.Response, error) {
		return completedResponse(fmt.Sprintf(`{"name":"call-%d"}`, call)), nil
	}}
	h := newHarness(t, ft)
	aliceScope, aliceAnalysis := h.book(t, "alice")
	bobScope, bobAnalysis := h.book(t, "bob")
	specA := specFor(aliceScope, aliceAnalysis, "FULLSOURCE same bytes")
	specB := specFor(bobScope, bobAnalysis, "FULLSOURCE same bytes")

	outA, err := h.st.Run(ctx, specA)
	if err != nil {
		t.Fatal(err)
	}
	outB, err := h.st.Run(ctx, specB)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 {
		t.Fatalf("provider calls = %d, want one per owner", ft.count())
	}
	if string(outA.Projection) == string(outB.Projection) || outA.ChargeRef == outB.ChargeRef {
		t.Fatal("owners shared private output", outA, outB)
	}
	snapB, err := h.db.Snapshot(ctx, "bob", bobAnalysis)
	if err != nil || len(snapB.Stages) != 1 || string(snapB.Stages[0].Projection) != string(outB.Projection) {
		t.Fatal(snapB, err)
	}
	if _, err := h.db.StageJobByID(ctx, "bob", outA.JobID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestDifferentLimitsNeverShare(t *testing.T) {
	ctx := t.Context()
	ft := &fakeTransport{handler: func(call int, _ *http.Request, _ []byte) (*http.Response, error) {
		return completedResponse(fmt.Sprintf(`{"name":"call-%d"}`, call)), nil
	}}
	h := newHarness(t, ft)
	whole, analysisID := h.book(t, "alice")
	limited := h.limitedScope(t, "alice", whole.WorkID)

	outWhole, err := h.st.Run(ctx, specFor(whole, analysisID, "FULLSOURCE whole input"))
	if err != nil {
		t.Fatal(err)
	}
	outLimited, err := h.st.Run(ctx, specFor(limited, analysisID, "FULLSOURCE chapter one input"))
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 {
		t.Fatalf("provider calls = %d, want one per limit", ft.count())
	}
	if outWhole.JobID == outLimited.JobID || outWhole.ChargeRef == outLimited.ChargeRef {
		t.Fatal("limits shared a stage", outWhole, outLimited)
	}
	if !strings.Contains(ft.body(1), "chapter one input") {
		t.Fatal("limited run did not receive its own prefix")
	}
	snap, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || len(snap.Stages) != 2 {
		t.Fatal(snap, err)
	}
}

func TestRestartAfterCommitSkipsCharge(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	ft1 := &fakeTransport{}
	db1, err := store.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	h1 := &harness{root: root, db: db1, ft: ft1, st: openStages(t, db1, ft1)}
	scope, analysisID := h1.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE restart")
	out1, err := h1.st.Run(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if ft1.count() != 1 {
		t.Fatal(ft1.count())
	}
	if err := db1.Close(); err != nil {
		t.Fatal(err)
	}

	ft2 := &fakeTransport{}
	db2, err := store.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	st2 := openStages(t, db2, ft2)
	scope2, err := db2.Scope(ctx, "alice", scope.ID)
	if err != nil {
		t.Fatal(err)
	}
	out2, err := st2.Run(ctx, specFor(scope2, analysisID, "FULLSOURCE restart"))
	if err != nil {
		t.Fatal(err)
	}
	if ft2.count() != 0 {
		t.Fatalf("provider calls after restart = %d, want none", ft2.count())
	}
	if string(out2.Projection) != string(out1.Projection) || out2.Revision != out1.Revision || out2.ChargeRef != out1.ChargeRef {
		t.Fatal("restart changed the committed result", out1, out2)
	}
	charge, err := db2.Charge(ctx, out1.ChargeRef)
	if err != nil || charge.Actual == nil {
		t.Fatal(charge, err)
	}
}

func TestValidatedRecoverySkipsCharge(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE recovery")

	parts := keyPartsFor(spec, false)
	key, err := StageCacheKey(parts)
	if err != nil {
		t.Fatal(err)
	}
	row, err := h.db.CreateStageJob(ctx, "alice", store.StageJobInput{
		AnalysisID: analysisID, Stage: spec.Stage, CacheKey: key, ScopeKey: scope.CacheKey(),
		SessionID: scope.ID, OwnerScope: parts.OwnerScope, StageVersion: spec.StageVersion,
		PromptVersion: spec.PromptVersion, SchemaName: spec.Schema.Name, SchemaHash: parts.SchemaHash,
		Model: spec.Model, RangeLo: spec.RangeLo, RangeHi: spec.RangeHi,
		RegistryHash: spec.RegistryHash, Through: spec.Scope.Through,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a crash after the validated projection was persisted
	// but before publication, with its raw reply saved for diagnostics.
	callID, err := h.db.StartCall(ctx, "alice", row.ID, savant.Model)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.db.SaveReply(ctx, "alice", callID, []byte(`{"id":"resp_local"}`)); err != nil {
		t.Fatal(err)
	}
	if err := h.db.SetStageValidated(ctx, "alice", row.ID, []byte(`{"name":"Recovered"}`)); err != nil {
		t.Fatal(err)
	}

	out, err := h.st.Run(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if h.ft.count() != 0 {
		t.Fatalf("provider calls = %d, want recovery without dispatch", h.ft.count())
	}
	if string(out.Projection) != `{"name":"Recovered"}` {
		t.Fatal(out)
	}
	snap, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || len(snap.Stages) != 1 {
		t.Fatal(snap, err)
	}
}

func TestUncertainAttemptVisibleAndNotReplayed(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	ft := &fakeTransport{handler: func(int, *http.Request, []byte) (*http.Response, error) {
		return nil, io.EOF
	}}
	db, err := store.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{root: root, db: db, ft: ft, st: openStages(t, db, ft)}
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE uncertain")

	if _, err := h.st.Run(ctx, spec); !errors.Is(err, savant.ErrTransport) {
		t.Fatal(err)
	}
	if ft.count() != 1 {
		t.Fatal(ft.count())
	}
	list, err := h.st.Uncertain(ctx, "alice")
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	pendingRef := list[0].CallID
	row, err := h.db.StageJobByID(ctx, "alice", list[0].JobID)
	if err != nil || row.Status != store.StageUncertain {
		t.Fatal(row, err)
	}
	rep, err := h.st.Reconcile(ctx, "alice", row.ID, nil)
	if err != nil || rep.State != ReconcileUncertain || rep.PendingRef != pendingRef {
		t.Fatal(rep, err)
	}

	// Restart: the attempt stays visible and a rerun still refuses to
	// dispatch under a new charge while the old one is unconfirmed.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	h.closed = true
	db2 := h.openDB(t)
	h.db = db2
	h.closed = false
	h.st = openStages(t, db2, ft)
	defer h.close()
	scope2, err := db2.Scope(ctx, "alice", scope.ID)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := h.st.Uncertain(ctx, "alice"); err != nil || len(list) != 1 || list[0].CallID != pendingRef {
		t.Fatal(list, err)
	}
	if _, err := h.st.Run(ctx, specFor(scope2, analysisID, "FULLSOURCE uncertain")); !errors.Is(err, ErrUncertain) {
		t.Fatal(err)
	}
	if ft.count() != 1 {
		t.Fatalf("uncertain attempt replayed: calls = %d", ft.count())
	}

	// Operator confirms the attempt was unbilled; a fresh run may now
	// dispatch under a new reference and commit.
	if err := db2.ResolveCharge(ctx, pendingRef, nil); err != nil {
		t.Fatal(err)
	}
	ft.setHandler(func(int, *http.Request, []byte) (*http.Response, error) {
		return completedResponse(`{"name":"Wren"}`), nil
	})
	out, err := h.st.Run(ctx, specFor(scope2, analysisID, "FULLSOURCE uncertain"))
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 || out.ChargeRef == pendingRef {
		t.Fatal(ft.count(), out)
	}
	snap, err := db2.Snapshot(ctx, "alice", analysisID)
	if err != nil || len(snap.Stages) != 1 {
		t.Fatal(snap, err)
	}
}

func TestIncompleteShrinksRangeRetainingInput(t *testing.T) {
	ctx := t.Context()
	ft := &fakeTransport{handler: func(call int, _ *http.Request, _ []byte) (*http.Response, error) {
		if call == 1 {
			return incompleteResponse(), nil
		}
		return completedResponse(`{"name":"Wren"}`), nil
	}}
	h := newHarness(t, ft)
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE retained input")

	out, err := h.st.Run(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 {
		t.Fatal(ft.count())
	}
	if !strings.Contains(ft.body(0), "range:1-8") || !strings.Contains(ft.body(1), "range:1-4") {
		t.Fatalf("range did not shrink: %s / %s", ft.body(0), ft.body(1))
	}
	for i := range 2 {
		if !strings.Contains(ft.body(i), "FULLSOURCE retained input") {
			t.Fatalf("attempt %d lost the full allowed input", i+1)
		}
	}
	calls, err := h.db.CallsForJob(ctx, "alice", out.JobID)
	if err != nil || len(calls) != 2 {
		t.Fatal(calls, err)
	}
	for _, c := range calls {
		if len(c.Reply) == 0 {
			t.Fatal("raw reply diagnostics not kept")
		}
		charge, err := h.db.Charge(ctx, c.ID)
		if err != nil || charge.Actual == nil {
			t.Fatalf("attempt %s not settled: %+v %v", c.ID, charge, err)
		}
	}
	snap, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || len(snap.Stages) != 1 || string(snap.Stages[0].Projection) != `{"name":"Wren"}` {
		t.Fatal(snap, err)
	}
}

func TestIncompleteExhaustedFailsClosed(t *testing.T) {
	ctx := t.Context()
	ft := &fakeTransport{handler: func(int, *http.Request, []byte) (*http.Response, error) {
		return incompleteResponse(), nil
	}}
	h := newHarness(t, ft)
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE exhausted")
	spec.RangeHi = 2
	spec.MaxAttempts = 2

	if _, err := h.st.Run(ctx, spec); !errors.Is(err, savant.ErrIncomplete) {
		t.Fatal(err)
	}
	if ft.count() != 2 || !strings.Contains(ft.body(1), "range:1-1") {
		t.Fatalf("calls=%d second=%s", ft.count(), ft.body(1))
	}
	snap, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || len(snap.Stages) != 0 {
		t.Fatal("partial JSON published as complete:", snap, err)
	}
	list, err := h.db.UncertainAttempts(ctx, "alice")
	if err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

func TestSelectedChapterPromotionUsesInteractive(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")

	// Record what the coordinator hands admission. The mapping from
	// SelectedChapter to the interactive gate class is covered by
	// TestInteractivePriority.
	var gotTask Task
	calls := 0
	h.st.do = func(_ context.Context, _ store.Billing, task Task, _ savant.Request, _ func(string) error) (savant.Result, error) {
		gotTask = task
		calls++
		return savant.Result{Text: `{"name":"Wren"}`, Raw: []byte(`{}`),
			Usage: &savant.Usage{Input: 1, Output: 1, Total: 2}}, nil
	}
	spec := specFor(scope, analysisID, "FULLSOURCE chapter")
	out, err := h.st.RunSelectedChapter(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if gotTask != SelectedChapter || calls != 1 {
		t.Fatalf("task=%v calls=%d", gotTask, calls)
	}
	if string(out.Projection) != `{"name":"Wren"}` {
		t.Fatal(out)
	}
}

func TestStaleScopeNotPublished(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	h.ft.setHandler(func(int, *http.Request, []byte) (*http.Response, error) {
		// The reader narrows the limit while the provider runs.
		if _, err := h.db.ChangeLimit(ctx, "alice", scope.ID, scope.Revision, 1); err != nil {
			return nil, err
		}
		return completedResponse(`{"name":"Wren"}`), nil
	})
	spec := specFor(scope, analysisID, "FULLSOURCE stale")

	if _, err := h.st.Run(ctx, spec); !errors.Is(err, store.ErrStaleScope) {
		t.Fatal(err)
	}
	snap, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || len(snap.Stages) != 0 || snap.Revision != 0 {
		t.Fatal("stale scope published:", snap, err)
	}
	row, err := h.db.CreateStageJob(ctx, "alice", store.StageJobInput{
		AnalysisID: analysisID, Stage: spec.Stage,
		CacheKey: mustStageKey(t, spec), ScopeKey: scope.CacheKey(), SessionID: scope.ID,
		OwnerScope: "alice", StageVersion: spec.StageVersion, PromptVersion: spec.PromptVersion,
		SchemaName: spec.Schema.Name, SchemaHash: SchemaHashOf(spec.Schema), Model: spec.Model,
		RangeLo: spec.RangeLo, RangeHi: spec.RangeHi, RegistryHash: spec.RegistryHash, Through: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(row.Validated) == 0 {
		t.Fatal("validated output was not retained for inspection")
	}
	rep, err := h.st.Reconcile(ctx, "alice", row.ID, nil)
	if err != nil || rep.State != ReconcileStaleScope {
		t.Fatal(rep, err)
	}
}

func mustStageKey(t *testing.T, spec Spec) string {
	t.Helper()
	k, err := StageCacheKey(keyPartsFor(spec, false))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestRunAsyncCommits(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")

	id, err := h.st.RunAsync(ctx, specFor(scope, analysisID, "FULLSOURCE async"))
	if err != nil {
		t.Fatal(err)
	}
	res := waitTerminal(t, h.st, "alice", id)
	if res.Status != job.StatusDone || string(res.Data) != `{"name":"Wren"}` {
		t.Fatal(res.Status, string(res.Data), res.Err)
	}
	snap, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || len(snap.Stages) != 1 {
		t.Fatal(snap, err)
	}
	if snap.Stages[0].ID == "" {
		t.Fatal(snap)
	}
	row, err := h.db.StageJobByID(ctx, "alice", snap.Stages[0].ID)
	if err != nil || row.KeelJobID != id || row.Status != store.StageCommitted {
		t.Fatal(row, err)
	}
}

func TestRunnerRestartInterruptsWithoutReplay(t *testing.T) {
	ctx := t.Context()
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	ft := &fakeTransport{handler: func(int, *http.Request, []byte) (*http.Response, error) {
		once.Do(func() { close(entered) })
		<-release
		return nil, io.EOF
	}}
	h := newHarness(t, ft)
	scope, analysisID := h.book(t, "alice")

	id, err := h.st.RunAsync(ctx, specFor(scope, analysisID, "FULLSOURCE interrupt"))
	if err != nil {
		t.Fatal(err)
	}
	<-entered

	// A new runner over the same database performs restart recovery:
	// the running stage is interrupted, never resumed or replayed.
	second, err := OpenRunner(ctx, h.db, stream.New(stream.Config{}), 4)
	if err != nil {
		t.Fatal(err)
	}
	_ = second
	res, err := h.st.JobResult(ctx, "alice", id)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != job.StatusInterrupted {
		t.Fatalf("status = %s, want interrupted", res.Status)
	}
	if ft.count() != 1 {
		t.Fatal(ft.count())
	}
	close(release)
	_ = waitTerminal(t, h.st, "alice", id)
	_ = analysisID
}

// incompleteNoUsageResponse is a usage-less incomplete provider reply:
// savant keeps the raw envelope but reports no usage, so admission
// records the charge pending (RecordPending) despite the saved reply.
func incompleteNoUsageResponse() *http.Response {
	env := map[string]any{
		"id": "resp_local", "model": savant.Model, "status": "incomplete",
		"incomplete_details": map[string]any{"reason": "max_output_tokens"},
		"output": []any{map[string]any{
			"type": "message", "status": "incomplete", "role": "assistant", "phase": "final_answer",
			"content": []any{map[string]any{"type": "output_text", "text": `{"name":"Wr`}},
		}},
	}
	raw, _ := json.Marshal(env)
	return savant.StreamFixture("req_local", raw)
}

// B1 regression: a pending charge with a saved raw reply is still
// uncertain — visible in Uncertain() and never replayed until resolved.
func TestPendingChargeWithSavedReplyStaysUncertain(t *testing.T) {
	ctx := t.Context()
	ft := &fakeTransport{handler: func(int, *http.Request, []byte) (*http.Response, error) {
		return incompleteNoUsageResponse(), nil
	}}
	h := newHarness(t, ft)
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE pending reply")

	_, err := h.st.Run(ctx, spec)
	if !errors.Is(err, ErrUncertain) || !errors.Is(err, savant.ErrIncomplete) {
		t.Fatalf("first run: %v", err)
	}
	list, err := h.st.Uncertain(ctx, "alice")
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	pendingRef := list[0].CallID
	calls, err := h.db.CallsForJob(ctx, "alice", list[0].JobID)
	if err != nil || len(calls) != 1 || len(calls[0].Reply) == 0 {
		t.Fatalf("expected the saved raw reply that used to mask the pending charge: %+v %v", calls, err)
	}
	rep, err := h.st.Reconcile(ctx, "alice", list[0].JobID, nil)
	if err != nil || rep.State != ReconcileUncertain || rep.PendingRef != pendingRef {
		t.Fatal(rep, err)
	}

	if _, err := h.st.Run(ctx, spec); !errors.Is(err, ErrUncertain) {
		t.Fatal(err)
	}
	if ft.count() != 1 {
		t.Fatalf("pending attempt replayed: calls = %d", ft.count())
	}

	// After the operator resolves the hold, a rerun dispatches under a
	// fresh billing reference and commits.
	if err := h.db.ResolveCharge(ctx, pendingRef, nil); err != nil {
		t.Fatal(err)
	}
	ft.setHandler(func(int, *http.Request, []byte) (*http.Response, error) {
		return completedResponse(`{"name":"Wren"}`), nil
	})
	out, err := h.st.Run(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 || out.ChargeRef == "" || out.ChargeRef == pendingRef {
		t.Fatal(ft.count(), out)
	}
}

// stageRowFor returns the durable row a spec maps to (creating it
// idempotently; Run creates the same row).
func stageRowFor(t *testing.T, h *harness, spec Spec) store.StageJob {
	t.Helper()
	parts := keyPartsFor(spec, false)
	key, err := StageCacheKey(parts)
	if err != nil {
		t.Fatal(err)
	}
	row, err := h.db.CreateStageJob(t.Context(), spec.Scope.Owner, store.StageJobInput{
		AnalysisID: spec.AnalysisID, Stage: spec.Stage, CacheKey: key, ScopeKey: spec.Scope.CacheKey(),
		SessionID: spec.Scope.ID, OwnerScope: parts.OwnerScope, StageVersion: spec.StageVersion,
		PromptVersion: spec.PromptVersion, SchemaName: spec.Schema.Name, SchemaHash: parts.SchemaHash,
		Model: spec.Model, RangeLo: spec.RangeLo, RangeHi: spec.RangeHi,
		RegistryHash: spec.RegistryHash, Through: spec.Scope.Through,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := h.db.StageJobByID(t.Context(), spec.Scope.Owner, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// publicBook creates a public edition (owned by publisher) and a
// reading scope + analysis for reader.
func (h *harness) publicBook(t *testing.T, publisher, reader string) (store.ReadingScope, string, string) {
	t.Helper()
	ctx := t.Context()
	w, err := h.db.CreatePublicEdition(ctx, publisher, "public book", []byte(chapterSource))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.IndexWork(ctx, publisher, w.ID); err != nil {
		t.Fatal(err)
	}
	session, err := h.db.CreateSession(ctx, reader, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := h.db.Scope(ctx, reader, session)
	if err != nil {
		t.Fatal(err)
	}
	analysisID, err := h.db.CreateAnalysis(ctx, reader, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	return scope, analysisID, w.ID
}

func TestPublicWholeWorkSharesAcrossOwners(t *testing.T) {
	ctx := t.Context()
	ft := &fakeTransport{handler: func(call int, _ *http.Request, _ []byte) (*http.Response, error) {
		return completedResponse(fmt.Sprintf(`{"name":"call-%d"}`, call)), nil
	}}
	h := newHarness(t, ft)
	aliceScope, aliceAnalysis, workID := h.publicBook(t, "publisher", "alice")
	// Bob reads the same public edition through his own session.
	bobSession, err := h.db.CreateSession(ctx, "bob", workID)
	if err != nil {
		t.Fatal(err)
	}
	bobScope, err := h.db.Scope(ctx, "bob", bobSession)
	if err != nil {
		t.Fatal(err)
	}
	bobAnalysis, err := h.db.CreateAnalysis(ctx, "bob", workID)
	if err != nil {
		t.Fatal(err)
	}

	outA, err := h.st.Run(ctx, specFor(aliceScope, aliceAnalysis, "FULLSOURCE public whole"))
	if err != nil {
		t.Fatal(err)
	}
	outB, err := h.st.Run(ctx, specFor(bobScope, bobAnalysis, "FULLSOURCE public whole"))
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 1 {
		t.Fatalf("provider calls = %d, want the public whole-work stage paid once", ft.count())
	}
	if outA.JobID == outB.JobID {
		t.Fatal("public readers must keep separate stage rows")
	}
	if outA.ChargeRef == "" {
		t.Fatal("maker owner keeps its charge reference")
	}
	if outB.ChargeRef != "" {
		t.Fatalf("cross-owner hit leaked charge ref %q", outB.ChargeRef)
	}
	if string(outB.Projection) != string(outA.Projection) {
		t.Fatal("public hit did not return the shared projection", outA, outB)
	}
	for owner, analysis := range map[string]string{"alice": aliceAnalysis, "bob": bobAnalysis} {
		snap, err := h.db.Snapshot(ctx, owner, analysis)
		if err != nil || len(snap.Stages) != 1 {
			t.Fatal(owner, snap, err)
		}
	}
}

func TestLimitedOnPublicDoesNotShare(t *testing.T) {
	ctx := t.Context()
	ft := &fakeTransport{handler: func(call int, _ *http.Request, _ []byte) (*http.Response, error) {
		return completedResponse(fmt.Sprintf(`{"name":"call-%d"}`, call)), nil
	}}
	h := newHarness(t, ft)
	aliceWhole, aliceAnalysis, workID := h.publicBook(t, "publisher", "alice")
	aliceLimited := h.limitedScope(t, "alice", workID)
	bobSession, err := h.db.CreateSession(ctx, "bob", workID)
	if err != nil {
		t.Fatal(err)
	}
	bobWhole, err := h.db.Scope(ctx, "bob", bobSession)
	if err != nil {
		t.Fatal(err)
	}
	bobAnalysis, err := h.db.CreateAnalysis(ctx, "bob", workID)
	if err != nil {
		t.Fatal(err)
	}
	_ = aliceWhole

	outLimited, err := h.st.Run(ctx, specFor(aliceLimited, aliceAnalysis, "FULLSOURCE chapter one"))
	if err != nil {
		t.Fatal(err)
	}
	outWhole, err := h.st.Run(ctx, specFor(bobWhole, bobAnalysis, "FULLSOURCE whole work"))
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 {
		t.Fatalf("provider calls = %d, limited and whole-work must not share", ft.count())
	}
	if outLimited.ChargeRef == "" || outWhole.ChargeRef == "" || outLimited.ChargeRef == outWhole.ChargeRef {
		t.Fatal("each side must pay under its own reference", outLimited, outWhole)
	}
	if string(outLimited.Projection) == string(outWhole.Projection) {
		t.Fatal("limited and whole-work outputs were shared")
	}
}

func TestCancellationDuringProviderMarksUncertain(t *testing.T) {
	entered := make(chan struct{})
	var once sync.Once
	ft := &fakeTransport{handler: func(_ int, req *http.Request, _ []byte) (*http.Response, error) {
		once.Do(func() { close(entered) })
		<-req.Context().Done()
		return nil, req.Context().Err()
	}}
	h := newHarness(t, ft)
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE cancel")

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := h.st.Run(ctx, spec)
		errCh <- err
	}()
	<-entered
	cancel()
	if err := <-errCh; !errors.Is(err, ErrUncertain) {
		t.Fatalf("cancelled run: %v", err)
	}
	row := stageRowFor(t, h, spec)
	if row.Status == store.StageRunning {
		t.Fatal("stage stranded in running after cancellation")
	}
	if row.Status != store.StageUncertain {
		t.Fatalf("status = %s, want uncertain", row.Status)
	}
	if pending, err := h.db.HasPendingAttempt(t.Context(), "alice", row.ID); err != nil || !pending {
		t.Fatal(pending, err)
	}
}

// m6: after the Keel entry is invalidated, the maker path reloads the
// committed row and returns its projection with no provider call.
func TestCacheExpiryMakerRecovery(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE expiry")

	out1, err := h.st.Run(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.cache.Invalidate(ctx, mustStageKey(t, spec)); err != nil {
		t.Fatal(err)
	}
	out2, err := h.st.Run(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if h.ft.count() != 1 {
		t.Fatalf("provider calls = %d, want maker recovery without dispatch", h.ft.count())
	}
	if string(out2.Projection) != string(out1.Projection) || out2.Revision != out1.Revision {
		t.Fatal(out1, out2)
	}
	if out2.ChargeRef != "" {
		t.Fatalf("maker recovery must not invent a charge ref: %q", out2.ChargeRef)
	}
}

// A public book's saved result must still serve a new reader long after
// it was made. A new reader has a new analysis with no committed row, so
// an expired entry would mean a provider call.
func TestAgedPublicEntryServesNewReader(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID, workID := h.publicBook(t, "publisher", "alice")
	first, err := h.st.Run(ctx, specFor(scope, analysisID, "FULLSOURCE aged"))
	if err != nil {
		t.Fatal(err)
	}
	aged := time.Now().Add(-400 * 24 * time.Hour).UnixNano()
	res, err := h.db.DB().Writer().ExecContext(ctx, `UPDATE cache_entry SET created_at = ?`, aged)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("aged %d entries (%v), want 1", n, err)
	}

	session, err := h.db.CreateSession(ctx, "bob", workID)
	if err != nil {
		t.Fatal(err)
	}
	bobScope, err := h.db.Scope(ctx, "bob", session)
	if err != nil {
		t.Fatal(err)
	}
	bobAnalysis, err := h.db.CreateAnalysis(ctx, "bob", workID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.st.Run(ctx, specFor(bobScope, bobAnalysis, "FULLSOURCE aged"))
	if err != nil {
		t.Fatal(err)
	}
	if h.ft.count() != 1 {
		t.Fatalf("provider calls = %d, want the aged entry replayed", h.ft.count())
	}
	if string(second.Projection) != string(first.Projection) {
		t.Fatalf("replayed %s, want %s", second.Projection, first.Projection)
	}
}

// M1 regression: with a shared key, a cache entry overwritten by a
// second analysis must not change the first analysis's returned
// revision/projection — the committed row is authoritative.
func TestPublishReturnsOwnCommittedProjection(t *testing.T) {
	ctx := t.Context()
	ft := &fakeTransport{handler: func(call int, _ *http.Request, _ []byte) (*http.Response, error) {
		return completedResponse(fmt.Sprintf(`{"name":"call-%d"}`, call)), nil
	}}
	h := newHarness(t, ft)
	scope, analysis1 := h.book(t, "alice")
	analysis2, err := h.db.CreateAnalysis(ctx, "alice", scope.WorkID)
	if err != nil {
		t.Fatal(err)
	}
	src := "FULLSOURCE two analyses"

	out1, err := h.st.Run(ctx, specFor(scope, analysis1, src))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.st.cache.Invalidate(ctx, mustStageKey(t, specFor(scope, analysis1, src))); err != nil {
		t.Fatal(err)
	}
	out2, err := h.st.Run(ctx, specFor(scope, analysis2, src))
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 || string(out2.Projection) != `{"name":"call-2"}` {
		t.Fatal(ft.count(), out2)
	}

	again, err := h.st.Run(ctx, specFor(scope, analysis1, src))
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 {
		t.Fatalf("provider calls = %d", ft.count())
	}
	if string(again.Projection) != `{"name":"call-1"}` || again.Revision != out1.Revision {
		t.Fatalf("rerun returned another analysis's bytes: %+v (want %+v)", again, out1)
	}
	if again.ChargeRef != out2.ChargeRef {
		t.Fatalf("same-owner cache hit must preserve the charge ref: %q vs %q", again.ChargeRef, out2.ChargeRef)
	}
	snap1, err := h.db.Snapshot(ctx, "alice", analysis1)
	if err != nil || len(snap1.Stages) != 1 || string(snap1.Stages[0].Projection) != `{"name":"call-1"}` {
		t.Fatal(snap1, err)
	}
}

// M2 regression: a cache-hit caller runs its own Validate in publish;
// rejection commits nothing on its row.
func TestPublishValidateRejectsCacheHitCaller(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysis1 := h.book(t, "alice")
	analysis2, err := h.db.CreateAnalysis(ctx, "alice", scope.WorkID)
	if err != nil {
		t.Fatal(err)
	}
	src := "FULLSOURCE validate me"
	if _, err := h.st.Run(ctx, specFor(scope, analysis2, src)); err != nil {
		t.Fatal(err)
	}

	rejecting := specFor(scope, analysis1, src)
	rejecting.Validate = func(json.RawMessage) error { return errors.New("rejected by caller") }
	if _, err := h.st.Run(ctx, rejecting); !errors.Is(err, savant.ErrOutput) {
		t.Fatalf("rejecting caller: %v", err)
	}
	row := stageRowFor(t, h, rejecting)
	if len(row.Validated) != 0 || row.Revision != 0 {
		t.Fatalf("rejected payload persisted/committed: %+v", row)
	}
	snap, err := h.db.Snapshot(ctx, "alice", analysis1)
	if err != nil || len(snap.Stages) != 0 {
		t.Fatal(snap, err)
	}
}

func TestReconcileValidateRejects(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE reconcile validate")
	row := stageRowFor(t, h, spec)
	if err := h.db.SetStageValidated(ctx, "alice", row.ID, []byte(`{"name":"Recovered"}`)); err != nil {
		t.Fatal(err)
	}
	reject := func(json.RawMessage) error { return errors.New("rejected by operator") }
	if _, err := h.st.Reconcile(ctx, "alice", row.ID, reject); !errors.Is(err, savant.ErrOutput) {
		t.Fatalf("reconcile with rejecting validator: %v", err)
	}
	snap, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || len(snap.Stages) != 0 {
		t.Fatal("rejected validated bytes published:", snap, err)
	}
	rep, err := h.st.Reconcile(ctx, "alice", row.ID, nil)
	if err != nil || rep.State != ReconcileCommitted {
		t.Fatal(rep, err)
	}
}

func TestSpecGuardsRejectUnsupportedDimensions(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	base := specFor(scope, analysisID, "FULLSOURCE guards")
	mutations := []struct {
		name string
		f    func(*Spec)
	}{
		{"foreign model", func(s *Spec) { s.Model = "other-model" }},
		{"edition mismatch", func(s *Spec) { s.Edition = "bogus-edition" }},
		{"empty prompt version", func(s *Spec) { s.PromptVersion = "" }},
		{"empty registry hash", func(s *Spec) { s.RegistryHash = "" }},
	}
	for _, m := range mutations {
		spec := base
		m.f(&spec)
		if _, err := h.st.Run(ctx, spec); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%s: %v, want ErrInvalid", m.name, err)
		}
	}
	if h.ft.count() != 0 {
		t.Fatalf("provider calls = %d, want all specs rejected pre-dispatch", h.ft.count())
	}
}

func TestJobResultOwnership(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")

	id, err := h.st.RunAsync(ctx, specFor(scope, analysisID, "FULLSOURCE ownership"))
	if err != nil {
		t.Fatal(err)
	}
	res := waitTerminal(t, h.st, "alice", id)
	if res.Status != job.StatusDone {
		t.Fatal(res.Status)
	}
	if _, err := h.st.JobResult(ctx, "bob", id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign JobResult: %v", err)
	}
	if err := h.st.CancelJob(ctx, "bob", id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign CancelJob: %v", err)
	}
	if _, err := h.st.JobResult(ctx, "alice", "no-such-keel-job"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown JobResult: %v", err)
	}
	if _, err := h.st.JobResult(ctx, "alice", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("empty JobResult: %v", err)
	}
	if err := h.st.CancelJob(ctx, "alice", "  "); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("blank CancelJob: %v", err)
	}
}

// Latest-only linkage: a second RunAsync for the same stage coalesces
// onto one maker (one provider call) but supersedes the first Keel id;
// the older id stops resolving through the owner-checked surface.
func TestSupersededKeelJobID(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE supersede")

	first, err := h.st.RunAsync(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if res := waitTerminal(t, h.st, "alice", first); res.Status != job.StatusDone {
		t.Fatal(res.Status)
	}
	second, err := h.st.RunAsync(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	if second == first {
		t.Fatal("each RunAsync starts its own Keel job")
	}
	if h.ft.count() != 1 {
		t.Fatalf("provider calls = %d, want coalesced maker", h.ft.count())
	}
	if _, err := h.st.JobResult(ctx, "alice", first); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("superseded id still resolves: %v", err)
	}
	if err := h.st.CancelJob(ctx, "alice", first); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("superseded CancelJob: %v", err)
	}
	if res := waitTerminal(t, h.st, "alice", second); res.Status != job.StatusDone {
		t.Fatal(res.Status)
	}
}

// Finding 2: the already-committed publish return runs the same scope
// freshness check as the commit path. prepare() would also refuse a
// stale spec on the Run path, so this drives publish directly to pin
// the committed-return branch itself.
func TestCommittedPublishRefusesStaleScope(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE committed stale")

	out, err := h.st.Run(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	row := stageRowFor(t, h, spec)
	if row.Revision != out.Revision {
		t.Fatal(row, out)
	}
	// Move the reader limit: the captured scope generation is stale.
	if _, err := h.db.ChangeLimit(ctx, "alice", scope.ID, scope.Revision, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.st.publish(ctx, prepared{spec: spec, job: row}, out.Projection); !errors.Is(err, store.ErrStaleScope) {
		t.Fatalf("committed publish under stale scope: %v", err)
	}
	// The current scope generation returns the committed result.
	fresh, err := h.db.Scope(ctx, "alice", scope.ID)
	if err != nil {
		t.Fatal(err)
	}
	freshSpec := specFor(fresh, analysisID, "FULLSOURCE committed stale")
	rev, proj, err := h.st.publish(ctx, prepared{spec: freshSpec, job: row}, out.Projection)
	if err != nil {
		t.Fatal(err)
	}
	if rev != out.Revision || string(proj) != string(out.Projection) {
		t.Fatal(rev, string(proj))
	}
}

// --- Cross-session recovery (R1): a stage row minted under session
// A is rebound to session B in prepare when B presents the same
// (analysis, cache key); committed rows are never rebound. ---

func otherWholeSession(t *testing.T, h *harness, owner, workID string) store.ReadingScope {
	t.Helper()
	session, err := h.db.CreateSession(t.Context(), owner, workID)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := h.db.Scope(t.Context(), owner, session)
	if err != nil {
		t.Fatal(err)
	}
	return scope
}

// (1) A validated-but-unpublished row stranded under session A
// commits under session B with no provider call.
func TestCrossSessionValidatedRecovery(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scopeA, analysisID := h.book(t, "alice")
	scopeB := otherWholeSession(t, h, "alice", scopeA.WorkID)
	const source = "FULLSOURCE xsession validated"
	row := stageRowFor(t, h, specFor(scopeA, analysisID, source))
	callID, err := h.db.StartCall(ctx, "alice", row.ID, savant.Model)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.db.SaveReply(ctx, "alice", callID, []byte(`{"id":"resp_local"}`)); err != nil {
		t.Fatal(err)
	}
	if err := h.db.SetStageValidated(ctx, "alice", row.ID, []byte(`{"name":"Recovered"}`)); err != nil {
		t.Fatal(err)
	}

	out, err := h.st.Run(ctx, specFor(scopeB, analysisID, source))
	if err != nil {
		t.Fatal(err)
	}
	if h.ft.count() != 0 {
		t.Fatalf("provider calls = %d, want validated recovery without dispatch", h.ft.count())
	}
	if string(out.Projection) != `{"name":"Recovered"}` || out.Revision != 1 || out.JobID != row.ID {
		t.Fatal(out)
	}
	got, err := h.db.StageJobByID(ctx, "alice", row.ID)
	if err != nil || got.SessionID != scopeB.ID || got.ScopeKey != scopeB.CacheKey() {
		t.Fatalf("row was not rebound to session B: %+v %v", got, err)
	}
}

// (2) A pending row minted under session A runs and commits under
// session B: exactly one provider call, no paid-then-bind-fail loop.
func TestCrossSessionPendingRowCommits(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scopeA, analysisID := h.book(t, "alice")
	scopeB := otherWholeSession(t, h, "alice", scopeA.WorkID)
	const source = "FULLSOURCE xsession pending"
	row := stageRowFor(t, h, specFor(scopeA, analysisID, source))

	out, err := h.st.Run(ctx, specFor(scopeB, analysisID, source))
	if err != nil {
		t.Fatal(err)
	}
	if h.ft.count() != 1 {
		t.Fatalf("provider calls = %d, want exactly one dispatched maker", h.ft.count())
	}
	if string(out.Projection) != `{"name":"Wren"}` || out.Revision != 1 || out.JobID != row.ID {
		t.Fatal(out)
	}
	got, err := h.db.StageJobByID(ctx, "alice", row.ID)
	if err != nil || got.SessionID != scopeB.ID || got.Revision != 1 {
		t.Fatalf("pending row not rebound+committed under B: %+v %v", got, err)
	}
}

// (3) A committed row under session A replays under session B
// unchanged: no rebind, no provider call, same revision/projection.
func TestCrossSessionCommittedReplay(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scopeA, analysisID := h.book(t, "alice")
	scopeB := otherWholeSession(t, h, "alice", scopeA.WorkID)
	const source = "FULLSOURCE xsession committed"

	first, err := h.st.Run(ctx, specFor(scopeA, analysisID, source))
	if err != nil {
		t.Fatal(err)
	}
	if h.ft.count() != 1 {
		t.Fatal(h.ft.count())
	}
	second, err := h.st.Run(ctx, specFor(scopeB, analysisID, source))
	if err != nil {
		t.Fatal(err)
	}
	if h.ft.count() != 1 {
		t.Fatalf("committed replay dispatched a provider call: %d", h.ft.count())
	}
	if second.JobID != first.JobID || second.Revision != first.Revision ||
		string(second.Projection) != string(first.Projection) {
		t.Fatalf("replay changed committed result: %+v vs %+v", second, first)
	}
	got, err := h.db.StageJobByID(ctx, "alice", first.JobID)
	if err != nil || got.SessionID != scopeA.ID {
		t.Fatalf("committed row must never be rebound: %+v %v", got, err)
	}
}

// Round-3 MAJOR (low): two sessions presenting the same stage
// concurrently — B rebinds the row while A's maker is blocked in
// the provider. Both callers must eventually succeed (commit or
// committed-replay) with exactly one provider call; neither may be
// an ErrInvalid loser. Repeated to shake out the publish race.
func TestConcurrentCrossSessionPresenters(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scopeA, _ := h.book(t, "alice")
	scopeB := otherWholeSession(t, h, "alice", scopeA.WorkID)

	for iter := range 20 {
		analysisID, err := h.db.CreateAnalysis(ctx, "alice", scopeA.WorkID)
		if err != nil {
			t.Fatal(err)
		}
		source := fmt.Sprintf("FULLSOURCE xsession concurrent %d", iter)
		entered := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		h.ft.setHandler(func(int, *http.Request, []byte) (*http.Response, error) {
			once.Do(func() { close(entered) })
			<-release
			return completedResponse(`{"name":"Wren"}`), nil
		})
		before := h.ft.count()

		type outcome struct {
			out Outcome
			err error
		}
		results := make(chan outcome, 2)
		go func() {
			out, err := h.st.Run(ctx, specFor(scopeA, analysisID, source))
			results <- outcome{out, err}
		}()
		<-entered // A's maker is inside the provider; row minted under A

		go func() {
			out, err := h.st.Run(ctx, specFor(scopeB, analysisID, source))
			results <- outcome{out, err}
		}()
		// Wait until B's prepare has rebound the row, then release
		// the maker: A now publishes against a B-bound row.
		deadline := time.Now().Add(10 * time.Second)
		for {
			rows, err := h.db.StageJobs(ctx, "alice", analysisID, 0)
			if err != nil {
				t.Fatal(err)
			}
			rebound := false
			for _, row := range rows {
				if row.Stage == "overview" && row.SessionID == scopeB.ID {
					rebound = true
				}
			}
			if rebound {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("iter %d: B never rebound the row", iter)
			}
			time.Sleep(time.Millisecond)
		}
		close(release)

		var outs [2]Outcome
		for i := range 2 {
			select {
			case got := <-results:
				if got.err != nil {
					t.Fatalf("iter %d caller %d: %v (ErrInvalid loser)", iter, i, got.err)
				}
				outs[i] = got.out
			case <-time.After(10 * time.Second):
				t.Fatalf("iter %d: caller %d never finished", iter, i)
			}
		}
		h.ft.setHandler(nil)
		if delta := h.ft.count() - before; delta != 1 {
			t.Fatalf("iter %d: provider calls = %d, want exactly 1 coalesced maker", iter, delta)
		}
		if outs[0].Revision != outs[1].Revision || outs[0].JobID != outs[1].JobID ||
			string(outs[0].Projection) != `{"name":"Wren"}` || string(outs[1].Projection) != `{"name":"Wren"}` {
			t.Fatalf("iter %d: callers disagree: %+v vs %+v", iter, outs[0], outs[1])
		}
	}
}

// Round-3 MINOR: prepare verifies every uncommitted row against the
// cache-key parts unconditionally — a forged RangeLo under a
// correct cache key (even minted under the presenting session) is
// rejected pre-dispatch, not rebound/published.
func TestPrepareRejectsForgedRangeRow(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{})
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE forged range")
	forged := store.StageJobInput{
		AnalysisID: analysisID, Stage: spec.Stage, CacheKey: mustStageKey(t, spec),
		ScopeKey: scope.CacheKey(), SessionID: scope.ID, OwnerScope: "alice",
		StageVersion: spec.StageVersion, PromptVersion: spec.PromptVersion,
		SchemaName: spec.Schema.Name, SchemaHash: SchemaHashOf(spec.Schema), Model: spec.Model,
		RangeLo: 5, RangeHi: spec.RangeHi, // forged: spec asks for 1-8
		RegistryHash: spec.RegistryHash, Through: spec.Scope.Through,
	}
	if _, err := h.db.CreateStageJob(ctx, "alice", forged); err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.Run(ctx, spec); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("forged-range row run: %v, want ErrInvalid", err)
	}
	if h.ft.count() != 0 {
		t.Fatalf("provider calls = %d, want rejection pre-dispatch", h.ft.count())
	}
	snap, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || snap.Revision != 0 || len(snap.Stages) != 0 {
		t.Fatalf("forged row published: %+v %v", snap, err)
	}
}

// An answer that failed our own checks is paid for. Once the checks accept
// it, a rerun must use it rather than buy another.
func TestRerunRechecksSavedAnswerBeforePaying(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{handler: func(int, *http.Request, []byte) (*http.Response, error) {
		return completedResponse(`{"name":"Wren"}`), nil
	}})
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE recheck")
	strict := func(json.RawMessage) error { return errors.New("too strict") }

	spec.Validate = strict
	if _, err := h.st.Run(ctx, spec); !errors.Is(err, savant.ErrOutput) || h.ft.count() != 1 {
		t.Fatalf("first run: %v after %d calls", err, h.ft.count())
	}
	// Still rejected: the saved answer is no use, so a rerun buys a new one.
	if _, err := h.st.Run(ctx, spec); !errors.Is(err, savant.ErrOutput) || h.ft.count() != 2 {
		t.Fatalf("second run: %v after %d calls", err, h.ft.count())
	}
	spec.Validate = nil
	out, err := h.st.Run(ctx, spec)
	if err != nil || h.ft.count() != 2 || string(out.Projection) != `{"name":"Wren"}` {
		t.Fatalf("recheck: %+v %v after %d calls", out, err, h.ft.count())
	}
	if row := stageRowFor(t, h, spec); row.Status != store.StageCommitted {
		t.Fatalf("status %s", row.Status)
	}
}

// A new stage version changes our checks, not the question. It must reuse the
// answer already bought, but never one from another reader's private copy, a
// different request, or a job whose retry covered only part of the range.
func TestNewStageVersionReusesSavedAnswer(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, &fakeTransport{handler: func(int, *http.Request, []byte) (*http.Response, error) {
		return completedResponse(`{"name":"Wren"}`), nil
	}})
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE versions")
	if _, err := h.st.Run(ctx, spec); err != nil || h.ft.count() != 1 {
		t.Fatal(err, h.ft.count())
	}
	next := spec
	next.StageVersion = "v2"
	out, err := h.st.Run(ctx, next)
	if err != nil || h.ft.count() != 1 || out.ChargeRef != "" || string(out.Projection) != `{"name":"Wren"}` {
		t.Fatalf("new version: %+v %v after %d calls", out, err, h.ft.count())
	}

	prompt := spec
	prompt.StageVersion, prompt.PromptVersion = "v3", "overview-v2"
	if _, err := h.st.Run(ctx, prompt); err != nil || h.ft.count() != 2 {
		t.Fatalf("changed prompt: %v after %d calls, want a new one", err, h.ft.count())
	}
	other, otherAnalysis := h.book(t, "bob")
	bob := specFor(other, otherAnalysis, "FULLSOURCE versions")
	bob.StageVersion = "v4"
	if _, err := h.st.Run(ctx, bob); err != nil || h.ft.count() != 3 {
		t.Fatalf("another reader: %v after %d calls, want a new one", err, h.ft.count())
	}
}

func TestNewStageVersionIgnoresPartialAnswer(t *testing.T) {
	h := newHarness(t, &fakeTransport{handler: func(n int, _ *http.Request, _ []byte) (*http.Response, error) {
		if n == 1 {
			return incompleteResponse(), nil
		}
		return completedResponse(`{"name":"Wren"}`), nil
	}})
	scope, analysisID := h.book(t, "alice")
	spec := specFor(scope, analysisID, "FULLSOURCE partial")
	if _, err := h.st.Run(t.Context(), spec); err != nil || h.ft.count() != 2 {
		t.Fatal(err, h.ft.count())
	}
	spec.StageVersion = "v2"
	if _, err := h.st.Run(t.Context(), spec); err != nil || h.ft.count() != 3 {
		t.Fatalf("%v after %d calls, want a fresh answer", err, h.ft.count())
	}
}
