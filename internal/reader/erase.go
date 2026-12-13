package reader

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nrynss/keel/erase"
	"github.com/nrynss/keel/job"
	"github.com/nrynss/keel/stream"
	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/store"
)

// Erasure (T6.1) removes a private book and everything derived from it
// -- source blob, conversations, questions, raw answers, stage
// projections and materialized cast/beat/scene/evidence rows -- and
// guarantees no maker, cache hit or healing read can resurrect it.
//
// Order is load-bearing:
//
//  1. Revoke. store.BeginErase (one write transaction) flags a private
//     work erasing and records a non-done erasure operation for its
//     owner, snapshots the per-work cache-key inventory, and is the
//     point from which Work/Original/Scope/Snapshot, session and
//     analysis creation, stage/call writes, question visibility and
//     charge reservation all refuse the footprint as ErrNotFound.
//     Active reader Views for the work are then cancelled with an
//     ErrErased cause, detail jobs for the work are cancelled, and
//     question workers stop because their views die with them.
//  2. Cancel active Keel stage jobs for the footprint (cooperative;
//     a maker blocked in a provider that ignores its context still
//     fails closed at its commit-time checks in analysis.Stages).
//  3. Cache.Invalidate every inventoried key, invoked from here --
//     outside every maker. Keel's guarantee covers calls in progress
//     on ONE Cache instance: Invalidate waits for in-flight
//     GetOrMake calls on that instance to finish, so a write a maker
//     lands precedes the delete and cannot recreate the entry. This
//     eraser must therefore be given the same Cache instance the
//     Stages coordinator uses (the HTTP wiring does exactly that);
//     another instance over the same store would not wait for this
//     process's makers. Across processes the durable stage rows are
//     the backstop: after revocation their writes refuse, and the
//     rows are deleted in phase 4; a cache entry orphaned by a dead
//     process is unreachable because prepare requires the work and
//     analysis, which no longer resolve.
//  4. Delete rows and blobs. Private: the works row (cascading
//     sessions, messages, questions, analyses, jobs, calls, replies,
//     evidence and projections, plus the un-cascaded thread_beats)
//     and the mediastore original. Public edition, one reader: only
//     that reader's analyses and sessions -- the edition row, its
//     blob, other readers' footprints and shared public cache keys
//     are preserved (see store.BeginErase / DeleteEraseRows). The
//     same transaction first scrubs jobs.result for the footprint's
//     Keel stage jobs (a completed RunAsync stores its projection
//     there, beyond any cascade), and before the done transition
//     commits the store VACUUMs best-effort so deleted payloads do
//     not linger in freelist pages (a crash in between resumes and
//     vacuums again; there is no done-without-vacuum window).
//     inference_charges are kept: content-free hashed spend records
//     the daily budget accounting depends on.
//
// Each phase runs through the Keel erase tracker (erase.Eraser over
// the job runner) when a runner is configured, so every confirmed
// target is ledgered in the job record and an interrupted erasure
// resumes with only the unconfirmed targets; without a runner the
// same targets run directly. The store's erase_operations ledger is
// the cross-restart source of truth either way: ResumeIncomplete
// (called at startup by the HTTP wiring) replays every non-done
// operation from its persisted phase, and every step is idempotent.

// CacheInvalidator is the slice of a Keel cache the eraser needs.
// *keelcache.Cache satisfies it.
type CacheInvalidator interface {
	Invalidate(ctx context.Context, key string) error
}

// WorkCanceller cancels a subsystem's non-terminal jobs for one
// owner+work. *analysis.DetailService satisfies it.
type WorkCanceller interface {
	CancelWork(owner, workID string)
}

// EraseConfig wires an Eraser. Cache must be the Stages coordinator's
// Cache instance when one exists (see the file header for the
// one-instance invalidation boundary). Runner and Keel are optional:
// with a runner, phases execute as Keel erase jobs (register the kind
// via OpenEraseRunner so they resume after a restart); without one,
// the same targets execute directly. Detail is optional.
type EraseConfig struct {
	Store  *store.Store
	Reader *Reader
	Cache  CacheInvalidator
	Runner *job.Runner
	Keel   *erase.Eraser
	Detail WorkCanceller
}

// Eraser coordinates revocation, cancellation, cache invalidation and
// row/blob deletion for work erasure. It is safe for concurrent use;
// concurrent erasures of the same footprint serialize in-process.
type Eraser struct {
	db     *store.Store
	reader *Reader
	cache  CacheInvalidator
	runner *job.Runner
	keel   *erase.Eraser
	detail WorkCanceller

	mu    sync.Mutex
	locks map[string]*workLock
}

// workLock serializes erasures of one owner+work footprint. refs is
// guarded by Eraser.mu: it counts the holder plus every waiter that
// has registered but not yet acquired, so the map entry can be
// evicted exactly when the last user releases -- never while a
// waiter is queued on it (which would let a newcomer take a second,
// different mutex for the same footprint).
type workLock struct {
	mu   sync.Mutex
	refs int
}

// NewEraser builds an Eraser from cfg. A nil Store yields an eraser
// whose calls all fail closed with ErrInvalid.
func NewEraser(cfg EraseConfig) *Eraser {
	e := &Eraser{
		db: cfg.Store, reader: cfg.Reader, cache: cfg.Cache,
		runner: cfg.Runner, keel: cfg.Keel, detail: cfg.Detail,
		locks: make(map[string]*workLock),
	}
	if e.keel == nil && e.runner != nil && e.db != nil {
		// Local Keel tracker over the same target source the runner
		// was opened with. (A runner opened without the erase kind
		// still runs the job in-process; OpenEraseRunner is what
		// makes it resumable across restarts.)
		if keelEraser, err := erase.New(eraseSource(e.db, e.cache), erase.Config{}); err == nil {
			e.keel = keelEraser
		}
	}
	return e
}

// OpenEraseRunner builds the durable job runner shared by stage jobs
// and erase jobs: the analysis stage kind plus the Keel erase kind
// whose resume hook rebuilds targets from the store's persisted
// erasure ledger (ref = "<operationID>:<phase>"). cache must be the
// same Cache instance the Stages coordinator uses.
func OpenEraseRunner(ctx context.Context, db *store.Store, broker *stream.Broker, limit int, cache CacheInvalidator) (*job.Runner, *erase.Eraser, error) {
	keelEraser, err := erase.New(eraseSource(db, cache), erase.Config{})
	if err != nil {
		return nil, nil, err
	}
	runner, err := analysis.OpenRunnerWithKinds(ctx, db, broker, limit, map[string]job.Kind{
		erase.KindName: keelEraser.Kind(),
	})
	if err != nil {
		return nil, nil, err
	}
	return runner, keelEraser, nil
}

// RevokeWork cancels every active view of one owner's work with an
// ErrErased cause. Views are the in-process liveness handle for
// questions, recaps, atlas runs and detail runners: their contexts
// die here even before the durable store checks refuse them.
func (r *Reader) RevokeWork(owner, workID string) {
	if r == nil {
		return
	}
	cause := errors.Join(store.ErrNotFound, store.ErrErased)
	r.mu.Lock()
	defer r.mu.Unlock()
	for v, cancel := range r.active {
		if v.scope.Owner == owner && v.scope.WorkID == workID {
			cancel(cause)
			delete(r.active, v)
		}
	}
}

// acquireWorkLock registers this caller on the footprint's lock
// (creating and refcounting the entry), then blocks until it holds
// the lock. The returned release function must be called exactly
// once; it drops the registration and evicts the map entry when the
// last holder/waiter releases, keeping the map bounded by erasures
// actually in flight.
func (e *Eraser) acquireWorkLock(owner, workID string) (*workLock, func()) {
	key := owner + "\x00" + workID
	e.mu.Lock()
	if e.locks == nil {
		e.locks = make(map[string]*workLock)
	}
	wl, ok := e.locks[key]
	if !ok {
		wl = &workLock{}
		e.locks[key] = wl
	}
	wl.refs++
	e.mu.Unlock()

	wl.mu.Lock()
	return wl, func() {
		e.mu.Lock()
		wl.refs--
		if wl.refs == 0 {
			delete(e.locks, key)
		}
		e.mu.Unlock()
		wl.mu.Unlock()
	}
}

// Erase revokes and fully erases one owner's footprint on one work:
// a private work whole, or (for a public edition) only the caller's
// analyses, sessions and caller-scoped cache keys. A foreign private
// work, a missing work and an already-erased footprint that this
// owner never touched are indistinguishable ErrNotFound; an
// already-finished erasure by this owner returns its done operation.
// On failure the operation persists in the failed state at the phase
// that failed, access stays revoked, and a retry (Erase again, or
// Resume) continues idempotently.
func (e *Eraser) Erase(ctx context.Context, owner, workID string) (store.EraseOperation, error) {
	if e == nil || e.db == nil {
		return store.EraseOperation{}, store.ErrInvalid
	}
	op, err := e.db.BeginErase(ctx, owner, workID)
	if err != nil {
		return store.EraseOperation{}, err
	}
	// Revoke in-process liveness after the durable revocation above
	// and before any cancellation or invalidation.
	e.revoke(owner, workID)
	return e.runPhases(ctx, op)
}

// Resume continues one owner's erasure for one work from its persisted
// phase. With no operation for the pair it is ErrNotFound.
func (e *Eraser) Resume(ctx context.Context, owner, workID string) (store.EraseOperation, error) {
	if e == nil || e.db == nil {
		return store.EraseOperation{}, store.ErrInvalid
	}
	op, err := e.db.EraseOperationForWork(ctx, owner, workID)
	if err != nil {
		return store.EraseOperation{}, err
	}
	if op.State == store.EraseDone {
		return op, nil
	}
	e.revoke(owner, workID)
	return e.runPhases(ctx, op)
}

// ResumeIncomplete replays every non-done erasure, oldest first. It is
// the startup path: access to those footprints has stayed revoked
// since BeginErase committed, and each operation continues from its
// persisted phase. One operation's failure does not stop the others.
func (e *Eraser) ResumeIncomplete(ctx context.Context) error {
	if e == nil || e.db == nil {
		return store.ErrInvalid
	}
	ops, err := e.db.IncompleteErasures(ctx)
	if err != nil {
		return err
	}
	var joined error
	for _, op := range ops {
		e.revoke(op.Owner, op.WorkID)
		if _, err := e.runPhases(ctx, op); err != nil {
			joined = errors.Join(joined, fmt.Errorf("erase %s: %w", op.ID, err))
		}
	}
	return joined
}

func (e *Eraser) revoke(owner, workID string) {
	if e.reader != nil {
		e.reader.RevokeWork(owner, workID)
	}
	if e.detail != nil {
		e.detail.CancelWork(owner, workID)
	}
	// Cancel active Keel stage jobs for the footprint. Cooperative:
	// failures here are not fatal because makers also fail closed at
	// their commit-time checks, and the cache phase below waits for
	// in-flight makers on this cache instance regardless.
	if e.runner != nil && e.db != nil {
		if ids, err := e.db.KeelJobIDsForWork(context.Background(), owner, workID); err == nil {
			for _, id := range ids {
				_ = e.runner.Cancel(id)
			}
		}
	}
}

// failPhase persists a resumable failure at phase, best-effort: the
// ledger write itself may fail (that is how the caller got here), in
// which case the operation simply stays at its previous persisted
// phase and the next resume replays from there. Every bare error
// return in runPhases goes through here so a failure that *can* be
// recorded always is -- and names the phase to redo (redoing a
// completed phase is idempotent).
func (e *Eraser) failPhase(ctx context.Context, opID, phase string, err error) {
	switch phase {
	case store.ErasePhaseCache, store.ErasePhaseRows, store.ErasePhaseBlob, store.ErasePhaseDone:
	default:
		phase = store.ErasePhaseCache
	}
	_ = e.db.FailErase(context.WithoutCancel(ctx), opID, phase, err.Error())
}

// finishErasure VACUUMs (best-effort) and only then commits the
// done transition. Ordering vacuum BEFORE done closes the crash
// window: a crash between the two leaves the operation at
// erased/failed, and the resume replays from its persisted phase
// (blob delete is idempotent), VACUUMs again, and finishes -- so a
// done operation always had its vacuum. A FinishErase failure is
// persisted as failed@phase here.
func (e *Eraser) finishErasure(ctx context.Context, op store.EraseOperation, phase string) error {
	_ = e.db.Vacuum(context.WithoutCancel(ctx))
	if err := e.db.FinishErase(ctx, op.ID); err != nil {
		e.failPhase(ctx, op.ID, phase, err)
		return err
	}
	return nil
}

func (e *Eraser) runPhases(ctx context.Context, op store.EraseOperation) (store.EraseOperation, error) {
	_, release := e.acquireWorkLock(op.Owner, op.WorkID)
	defer release()
	for {
		fresh, err := e.db.EraseOperationByID(ctx, op.ID)
		if err != nil {
			e.failPhase(ctx, op.ID, op.Phase, err)
			return store.EraseOperation{}, err
		}
		op = fresh
		switch op.State {
		case store.EraseDone:
			return op, nil
		}
		switch op.Phase {
		case store.ErasePhaseCache:
			refreshed, err := e.db.RefreshEraseInventory(ctx, op.ID)
			if err != nil {
				e.failPhase(ctx, op.ID, store.ErasePhaseCache, err)
				return op, err
			}
			targets := cacheTargets(refreshed, e.cache)
			if err := e.runTargets(ctx, refreshed, store.ErasePhaseCache, targets); err != nil {
				e.failPhase(ctx, op.ID, store.ErasePhaseCache, err)
				return refreshed, fmt.Errorf("erase cache phase: %w", err)
			}
			if err := e.db.SetEraseState(ctx, op.ID, store.EraseInvalidated, store.ErasePhaseRows); err != nil {
				e.failPhase(ctx, op.ID, store.ErasePhaseCache, err)
				return op, err
			}
		case store.ErasePhaseRows:
			targets := []erase.Target{rowsTarget{db: e.db, op: op}}
			if err := e.runTargets(ctx, op, store.ErasePhaseRows, targets); err != nil {
				e.failPhase(ctx, op.ID, store.ErasePhaseRows, err)
				return op, fmt.Errorf("erase rows phase: %w", err)
			}
			// DeleteEraseRows advanced the operation to erased with
			// its next phase (blob, or done for a public footprint)
			// in the same transaction.
		case store.ErasePhaseBlob:
			if op.Public {
				if err := e.finishErasure(ctx, op, store.ErasePhaseBlob); err != nil {
					return op, err
				}
				continue
			}
			targets := []erase.Target{blobTarget{db: e.db, op: op}}
			if err := e.runTargets(ctx, op, store.ErasePhaseBlob, targets); err != nil {
				e.failPhase(ctx, op.ID, store.ErasePhaseBlob, err)
				return op, fmt.Errorf("erase blob phase: %w", err)
			}
			if err := e.finishErasure(ctx, op, store.ErasePhaseBlob); err != nil {
				return op, err
			}
		case store.ErasePhaseDone:
			if err := e.finishErasure(ctx, op, store.ErasePhaseDone); err != nil {
				return op, err
			}
		default:
			err := fmt.Errorf("erase: unknown phase %q", op.Phase)
			e.failPhase(ctx, op.ID, op.Phase, err)
			return op, err
		}
	}
}

// runTargets executes one phase's targets through the Keel erase
// tracker when a runner is configured, adopting an identical
// in-flight job (recorded on the operation) instead of duplicating
// it; otherwise it runs the targets directly, in order. Every target
// is idempotent, so a rerun after any failure is safe.
func (e *Eraser) runTargets(ctx context.Context, op store.EraseOperation, phase string, targets []erase.Target) error {
	if len(targets) == 0 {
		return nil
	}
	if e.runner == nil || e.keel == nil {
		for _, t := range targets {
			if err := t.Delete(ctx); err != nil && !errors.Is(err, erase.ErrGone) {
				return err
			}
		}
		return nil
	}
	ref := op.ID + ":" + phase
	if op.KeelJobID != "" {
		// Adopt only a job for this same phase (the recorded id is
		// overwritten per phase, so a previous phase's done job must
		// never satisfy this one).
		if rep, ierr := e.keel.Inspect(ctx, e.runner, op.KeelJobID); ierr == nil && rep.Ref == ref {
			if terminal, jobErr, known := e.awaitKeelJob(ctx, op.KeelJobID); known && terminal {
				if jobErr == nil {
					return nil
				}
				// A terminally failed adoption falls through to a
				// fresh job for this phase below.
			} else if ctx.Err() != nil {
				return ctx.Err()
			}
		}
	}
	id, err := e.keel.Start(ctx, e.runner, ref, targets)
	if err != nil {
		return err
	}
	// Record the job id so a later resume can adopt this job instead
	// of duplicating it. A failure here fails the phase (the caller
	// persists failed@phase): silently continuing could leave a
	// running job no resume can find again. The job itself is
	// idempotent, so a fresh job on resume converges.
	if err := e.db.SetEraseKeelJob(context.WithoutCancel(ctx), op.ID, id); err != nil {
		return fmt.Errorf("erase: record keel job %s: %w", id, err)
	}
	_, jobErr, _ := e.awaitKeelJob(ctx, id)
	return jobErr
}

// awaitKeelJob polls a job to terminal. known is false when the runner
// has no such record (a superseded or never-started id), in which case
// terminal is false and the caller starts fresh work.
func (e *Eraser) awaitKeelJob(ctx context.Context, id string) (terminal bool, err error, known bool) {
	for {
		res, rerr := e.runner.Result(ctx, id)
		if rerr != nil {
			return false, nil, false
		}
		switch res.Status {
		case job.StatusDone:
			return true, nil, true
		case job.StatusError, job.StatusCancelled, job.StatusInterrupted:
			if res.Err != nil {
				return true, res.Err, true
			}
			return true, fmt.Errorf("erase job %s ended %s", id, res.Status), true
		case job.StatusQueued, job.StatusRunning:
			select {
			case <-ctx.Done():
				return false, ctx.Err(), true
			case <-time.After(10 * time.Millisecond):
			}
		default:
			return true, fmt.Errorf("erase job %s ended %s", id, res.Status), true
		}
	}
}

// --- Targets ---

type cacheTarget struct {
	key   string
	cache CacheInvalidator
}

func (t cacheTarget) Name() string { return "cache:" + t.key }

func (t cacheTarget) Delete(ctx context.Context) error {
	if t.cache == nil {
		return errors.New("reader: erase: no cache invalidator configured")
	}
	return t.cache.Invalidate(ctx, t.key)
}

type rowsTarget struct {
	db *store.Store
	op store.EraseOperation
}

func (t rowsTarget) Name() string { return "rows" }

func (t rowsTarget) Delete(ctx context.Context) error {
	return t.db.DeleteEraseRows(ctx, t.op)
}

type blobTarget struct {
	db *store.Store
	op store.EraseOperation
}

func (t blobTarget) Name() string {
	if t.op.OriginalID != "" {
		return "blob:" + t.op.OriginalID
	}
	return "blob"
}

func (t blobTarget) Delete(ctx context.Context) error {
	return t.db.DeleteEraseBlob(ctx, t.op)
}

func cacheTargets(op store.EraseOperation, cache CacheInvalidator) []erase.Target {
	out := make([]erase.Target, 0, len(op.CacheKeys))
	for _, k := range op.CacheKeys {
		out = append(out, cacheTarget{key: k.Key, cache: cache})
	}
	return out
}

func phaseTargets(db *store.Store, op store.EraseOperation, phase string, cache CacheInvalidator) []erase.Target {
	switch phase {
	case store.ErasePhaseCache:
		return cacheTargets(op, cache)
	case store.ErasePhaseRows:
		return []erase.Target{rowsTarget{db: db, op: op}}
	case store.ErasePhaseBlob:
		if op.Public {
			return []erase.Target{rowsTarget{db: db, op: op}}
		}
		return []erase.Target{blobTarget{db: db, op: op}}
	default:
		return []erase.Target{rowsTarget{db: db, op: op}}
	}
}

// eraseSource rebuilds a phase's targets for a Keel job resume. The
// ref is "<operationID>:<phase>"; the operation's persisted inventory
// is refreshed (stage rows still exist during the cache phase) so the
// rebuilt list matches the original run's.
func eraseSource(db *store.Store, cache CacheInvalidator) erase.Source {
	return func(ctx context.Context, ref string) ([]erase.Target, error) {
		opID, phase, ok := strings.Cut(ref, ":")
		if !ok || opID == "" {
			return nil, fmt.Errorf("reader: erase: malformed ref %q", ref)
		}
		op, err := db.EraseOperationByID(ctx, opID)
		if err != nil {
			return nil, err
		}
		if phase == store.ErasePhaseCache {
			op, err = db.RefreshEraseInventory(ctx, opID)
			if err != nil {
				return nil, err
			}
		}
		targets := phaseTargets(db, op, phase, cache)
		if len(targets) == 0 {
			// A cache phase with an empty inventory has nothing to
			// ledger; a no-op target keeps a resumed record's name
			// set completable.
			targets = []erase.Target{noopTarget{name: "cache:none"}}
		}
		return targets, nil
	}
}

type noopTarget struct{ name string }

func (t noopTarget) Name() string                 { return t.name }
func (t noopTarget) Delete(context.Context) error { return nil }
