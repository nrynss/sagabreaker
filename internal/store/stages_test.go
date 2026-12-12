package store

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/nrynss/keel/cost"
	"github.com/nrynss/keel/sqlite"
	"github.com/nrynss/sagabreaker/internal/savant"
)

func stageInput(analysisID string) StageJobInput {
	return StageJobInput{
		AnalysisID: analysisID, Stage: "overview", CacheKey: "key-1", ScopeKey: "scope-1",
		SessionID: "session-1", OwnerScope: "alice", StageVersion: "v1", PromptVersion: "overview-v1",
		SchemaName: "record", SchemaHash: "schema-hash", Model: savant.Model,
		RangeLo: 1, RangeHi: 8, RegistryHash: "registry-1", Through: 0,
	}
}

func stageFixture(t *testing.T) (*Store, string, string) {
	t.Helper()
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreateWork(ctx, "alice", "book", []byte("abc"))
	check(t, err)
	aid, err := s.CreateAnalysis(ctx, "alice", w.ID)
	check(t, err)
	return s, w.ID, aid
}

func TestStageLifecycleAndIdempotency(t *testing.T) {
	ctx := t.Context()
	s, _, aid := stageFixture(t)
	in := stageInput(aid)

	row, err := s.CreateStageJob(ctx, "alice", in)
	check(t, err)
	if row.Status != StagePending || row.CacheKey != "key-1" || row.Revision != 0 {
		t.Fatal(row)
	}
	again, err := s.CreateStageJob(ctx, "alice", in)
	check(t, err)
	if again.ID != row.ID {
		t.Fatal("stage creation not idempotent", row.ID, again.ID)
	}

	check(t, s.MarkStageRunning(ctx, "alice", row.ID))
	check(t, s.SetStageValidated(ctx, "alice", row.ID, []byte(`{"name":"Wren"}`)))
	got, err := s.StageJobByID(ctx, "alice", row.ID)
	check(t, err)
	if got.Status != StageValidated || string(got.Validated) != `{"name":"Wren"}` {
		t.Fatal(got)
	}
	if err := s.SetStageValidated(ctx, "alice", row.ID, []byte(`{`)); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}

	rev, err := s.CommitStage(ctx, "alice", row.ID, 0, json.RawMessage(`{"name":"Wren"}`))
	check(t, err)
	if rev != 1 {
		t.Fatal(rev)
	}
	check(t, s.MarkStageCommitted(ctx, "alice", row.ID))
	got, err = s.StageJobByID(ctx, "alice", row.ID)
	check(t, err)
	if got.Status != StageCommitted || got.Revision != 1 || string(got.Projection) != `{"name":"Wren"}` {
		t.Fatal(got)
	}
	if err := s.SetStageValidated(ctx, "alice", row.ID, []byte(`{}`)); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if err := s.MarkStageFailed(ctx, "alice", row.ID, "late failure"); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

func TestStageAccessDenied(t *testing.T) {
	ctx := t.Context()
	s, _, aid := stageFixture(t)
	in := stageInput(aid)
	row, err := s.CreateStageJob(ctx, "alice", in)
	check(t, err)

	denied := func(err error) {
		t.Helper()
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected not found, got %v", err)
		}
	}
	_, err = s.CreateStageJob(ctx, "bob", in)
	denied(err)
	_, err = s.StageJobByID(ctx, "bob", row.ID)
	denied(err)
	denied(s.MarkStageRunning(ctx, "bob", row.ID))
	denied(s.SetStageValidated(ctx, "bob", row.ID, []byte(`{}`)))
	_, err = s.CallsForJob(ctx, "bob", row.ID)
	check(t, err) // empty result, indistinguishable from no attempts
	if got, err := s.UncertainAttempts(ctx, "bob"); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	if _, err := s.CreateStageJob(ctx, "alice", StageJobInput{AnalysisID: aid}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestUncertainAttemptsVisible(t *testing.T) {
	ctx := t.Context()
	s, workID, aid := stageFixture(t)
	row, err := s.CreateStageJob(ctx, "alice", stageInput(aid))
	check(t, err)
	callID, err := s.StartCall(ctx, "alice", row.ID, savant.Model)
	check(t, err)

	rates, err := NewRates(savant.Model, 10, 2, 30)
	check(t, err)
	bound := savant.Budget{InputUpperBound: 10, OutputLimit: 10}
	check(t, s.ReserveCharge(ctx, Billing{Ref: callID, Reader: "alice", Work: workID},
		Limits{Public: cost.Dollar}, rates, bound))

	pending, err := s.HasPendingAttempt(ctx, "alice", row.ID)
	check(t, err)
	if !pending {
		t.Fatal("pending attempt not detected")
	}
	list, err := s.UncertainAttempts(ctx, "alice")
	check(t, err)
	if len(list) != 1 || list[0].CallID != callID || list[0].JobID != row.ID {
		t.Fatal(list)
	}
	calls, err := s.CallsForJob(ctx, "alice", row.ID)
	check(t, err)
	if len(calls) != 1 || calls[0].Reply != nil {
		t.Fatal(calls)
	}

	// A saved validated projection supersedes the uncertain attempt:
	// reconciliation can publish without touching the pending charge.
	check(t, s.SetStageValidated(ctx, "alice", row.ID, []byte(`{"name":"Wren"}`)))
	if pending, err := s.HasPendingAttempt(ctx, "alice", row.ID); err != nil || pending {
		t.Fatal(pending, err)
	}
	if list, err := s.UncertainAttempts(ctx, "alice"); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}

	// Resolving the charge (operator confirms unbilled) is recorded.
	check(t, s.ResolveCharge(ctx, callID, nil))
	charge, err := s.Charge(ctx, callID)
	check(t, err)
	if charge.Actual == nil || *charge.Actual != 0 {
		t.Fatal(charge)
	}
}

// B1 at the SQL level: a saved reply must not mask a pending charge.
func TestUncertainWithSavedReply(t *testing.T) {
	ctx := t.Context()
	s, workID, aid := stageFixture(t)
	row, err := s.CreateStageJob(ctx, "alice", stageInput(aid))
	check(t, err)
	callID, err := s.StartCall(ctx, "alice", row.ID, savant.Model)
	check(t, err)
	// Admission saves the raw reply even when the outcome stays pending
	// (usage-less responses). The pending charge alone decides.
	check(t, s.SaveReply(ctx, "alice", callID, []byte(`{"status":"incomplete"}`)))
	rates, err := NewRates(savant.Model, 10, 2, 30)
	check(t, err)
	check(t, s.ReserveCharge(ctx, Billing{Ref: callID, Reader: "alice", Work: workID},
		Limits{Public: cost.Dollar}, rates, savant.Budget{InputUpperBound: 10, OutputLimit: 10}))

	if pending, err := s.HasPendingAttempt(ctx, "alice", row.ID); err != nil || !pending {
		t.Fatal(pending, err)
	}
	list, err := s.UncertainAttempts(ctx, "alice")
	check(t, err)
	if len(list) != 1 || list[0].CallID != callID {
		t.Fatal(list)
	}
}

// M3: the scoped commit refuses a stale scope inside its transaction
// and leaves all revisions untouched.
func TestCommitStageScopedRefusesStaleScope(t *testing.T) {
	ctx := t.Context()
	s, workID, aid := stageFixture(t)
	session, err := s.CreateSession(ctx, "alice", workID)
	check(t, err)
	scope, err := s.Scope(ctx, "alice", session)
	check(t, err)
	in := stageInput(aid)
	in.SessionID, in.ScopeKey = session, scope.CacheKey()
	row, err := s.CreateStageJob(ctx, "alice", in)
	check(t, err)
	check(t, s.SetStageValidated(ctx, "alice", row.ID, []byte(`{"name":"Wren"}`)))

	stale := scope
	stale.Revision++
	if _, err := s.CommitStageScoped(ctx, "alice", row.ID, 0, stale, json.RawMessage(`{"name":"Wren"}`)); !errors.Is(err, ErrStaleScope) {
		t.Fatalf("stale revision: %v", err)
	}
	wrongLimit := scope
	wrongLimit.Through = 7
	if _, err := s.CommitStageScoped(ctx, "alice", row.ID, 0, wrongLimit, json.RawMessage(`{"name":"Wren"}`)); !errors.Is(err, ErrStaleScope) {
		t.Fatalf("wrong limit: %v", err)
	}
	snap, err := s.Snapshot(ctx, "alice", aid)
	check(t, err)
	if len(snap.Stages) != 0 || snap.Revision != 0 {
		t.Fatal("stale scoped commit published:", snap)
	}

	rev, err := s.CommitStageScoped(ctx, "alice", row.ID, 0, scope, json.RawMessage(`{"name":"Wren"}`))
	check(t, err)
	if rev != 1 {
		t.Fatal(rev)
	}
	// The legacy CommitStage contract is unchanged for other callers.
	second, err := s.CreateJob(ctx, "alice", aid, "cast")
	check(t, err)
	if _, err := s.CommitStage(ctx, "alice", second, 1, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
}

// m5: CommitStageScoped binds the stage row itself — a row minted
// under another session (same owner, work and limit) cannot publish
// under this session's scope, and nothing commits.
func TestCommitStageScopedRowBinding(t *testing.T) {
	ctx := t.Context()
	s, workID, aid := stageFixture(t)
	sessionA, err := s.CreateSession(ctx, "alice", workID)
	check(t, err)
	scopeA, err := s.Scope(ctx, "alice", sessionA)
	check(t, err)
	sessionB, err := s.CreateSession(ctx, "alice", workID)
	check(t, err)
	scopeB, err := s.Scope(ctx, "alice", sessionB)
	check(t, err)

	in := stageInput(aid)
	in.SessionID, in.ScopeKey = sessionA, scopeA.CacheKey()
	row, err := s.CreateStageJob(ctx, "alice", in)
	check(t, err)

	// Other session's current scope, same work/limit/revision shape:
	// the row binding rejects it before anything is written.
	if _, err := s.CommitStageScoped(ctx, "alice", row.ID, 0, scopeB, json.RawMessage(`{"name":"Wren"}`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("other-session row publish: %v, want ErrInvalid", err)
	}
	// Same session but a forged scope generation also fails the
	// row's scope-key binding (current-scope check catches the
	// generation move first as stale in the normal path; a scope
	// that is current for its own session but not the row's is the
	// ErrInvalid case above).
	snap, err := s.Snapshot(ctx, "alice", aid)
	check(t, err)
	if len(snap.Stages) != 0 || snap.Revision != 0 {
		t.Fatal("foreign-session row published:", snap)
	}
	got, err := s.StageJobByID(ctx, "alice", row.ID)
	check(t, err)
	if got.Revision != 0 {
		t.Fatal("rejected row committed:", got)
	}

	// The minting session publishes normally.
	rev, err := s.CommitStageScoped(ctx, "alice", row.ID, 0, scopeA, json.RawMessage(`{"name":"Wren"}`))
	check(t, err)
	if rev != 1 {
		t.Fatal(rev)
	}
}

// M4 at the store level: Keel job ids resolve only for their owner, and
// linkage still lands after the stage committed.
func TestStageByKeelJobOwnership(t *testing.T) {
	ctx := t.Context()
	s, _, aid := stageFixture(t)
	row, err := s.CreateStageJob(ctx, "alice", stageInput(aid))
	check(t, err)
	check(t, s.SetStageKeelJob(ctx, "alice", row.ID, "keel-1"))

	got, err := s.StageByKeelJob(ctx, "alice", "keel-1")
	check(t, err)
	if got.ID != row.ID {
		t.Fatal(got)
	}
	if _, err := s.StageByKeelJob(ctx, "bob", "keel-1"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.StageByKeelJob(ctx, "alice", "keel-unknown"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	// Empty/blank ids must never match not-yet-linked rows (keel_job_id '').
	for _, blank := range []string{"", "  "} {
		if _, err := s.StageByKeelJob(ctx, "alice", blank); !errors.Is(err, ErrNotFound) {
			t.Fatalf("blank keel id %q: %v", blank, err)
		}
	}

	// A fast job can finish before the caller records the link.
	check(t, s.SetStageValidated(ctx, "alice", row.ID, []byte(`{"name":"Wren"}`)))
	if _, err := s.CommitStage(ctx, "alice", row.ID, 0, json.RawMessage(`{"name":"Wren"}`)); err != nil {
		t.Fatal(err)
	}
	check(t, s.SetStageKeelJob(ctx, "alice", row.ID, "keel-2"))
	got, err = s.StageByKeelJob(ctx, "alice", "keel-2")
	check(t, err)
	if got.ID != row.ID || got.Status != StageCommitted {
		t.Fatal(got)
	}
	if err := s.SetStageKeelJob(ctx, "bob", row.ID, "keel-3"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

// m6: a pre-0007 database (migrations 0001-0006 applied through Keel's
// own runner, with one legacy committed job) upgrades in place: new
// columns appear, the committed row is backfilled, and legacy reads
// keep working.
func TestMigration0007Upgrade(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	dir := filepath.Join(root, "sagabreaker")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	kdb, err := sqlite.Open(ctx, sqlite.Config{Path: filepath.Join(dir, "sagabreaker.db")})
	check(t, err)

	schema, err := fs.Sub(migrations, "migrations")
	check(t, err)
	entries, err := fs.ReadDir(schema, ".")
	check(t, err)
	legacy := fstest.MapFS{}
	for _, e := range entries {
		if e.Name() == "0007_stages.sql" {
			continue
		}
		b, err := fs.ReadFile(schema, e.Name())
		check(t, err)
		legacy[e.Name()] = &fstest.MapFile{Data: b}
	}
	check(t, sqlite.Migrate(ctx, kdb, "sagabreaker", legacy))
	if _, err := kdb.Writer().ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO works(id,owner,title,edition_hash,size_bytes,original_id,public) VALUES('w1','alice','book','h1',3,'blob1',0)`,
		`INSERT INTO analyses(id,work_id,owner,revision) VALUES('a1','w1','alice',1)`,
		`INSERT INTO analysis_jobs(id,analysis_id,stage,revision,projection) VALUES('j1','a1','overview',1,'{"v":1}')`,
	} {
		if _, err := kdb.Writer().ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	check(t, kdb.Close())

	s := library(t, root)
	row, err := s.StageJobByID(ctx, "alice", "j1")
	check(t, err)
	if row.Status != StageCommitted || row.Revision != 1 || string(row.Projection) != `{"v":1}` || row.CacheKey != "" {
		t.Fatalf("backfilled legacy row: %+v", row)
	}
	snap, err := s.Snapshot(ctx, "alice", "a1")
	check(t, err)
	if len(snap.Stages) != 1 || snap.Revision != 1 {
		t.Fatal(snap)
	}
	// New stage creation works on the upgraded schema.
	if _, err := s.CreateStageJob(ctx, "alice", stageInput("a1")); err != nil {
		t.Fatal(err)
	}
}
