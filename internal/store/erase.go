package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/nrynss/keel/id"
)

// ErrErased marks a work whose erasure has begun (or finished). It is
// always returned wrapped together with ErrNotFound, so an erased work
// is indistinguishable from a missing or foreign one to callers.
var ErrErased = errors.New("work erased")

// Erasure states. revoked -> invalidated -> erased -> done is the happy
// path; failed is entered with phase naming where the failure happened
// and is resumable. done is terminal.
const (
	EraseRevoked     = "revoked"
	EraseInvalidated = "invalidated"
	EraseErased      = "erased"
	EraseDone        = "done"
	EraseFailed      = "failed"
)

// Erasure phases, in execution order: cache invalidation, row deletion,
// blob deletion. A public-reader erasure skips blob (it never owns the
// shared original).
const (
	ErasePhaseCache = "cache"
	ErasePhaseRows  = "rows"
	ErasePhaseBlob  = "blob"
	ErasePhaseDone  = "done"
)

// Erasure kinds.
const (
	EraseKindPrivate      = "private"
	EraseKindPublicReader = "public_reader"
)

// EraseCacheKey is one inventoried Keel cache key for an operation.
type EraseCacheKey struct {
	Key        string
	OwnerScope string
}

// EraseOperation is one persisted erasure of one owner's footprint on
// one work. It carries no book content.
type EraseOperation struct {
	ID          string
	Owner       string
	WorkID      string
	Kind        string
	State       string
	Phase       string
	OriginalID  string
	EditionHash string
	Public      bool
	KeelJobID   string
	Error       string
	CacheKeys   []EraseCacheKey
}

// errErased is the indistinguishable refusal for erased works.
func errErased() error {
	return errors.Join(ErrNotFound, ErrErased)
}

const eraseOpColumns = `id,owner,work_id,kind,state,phase,original_id,edition_hash,public,keel_job_id,error`

func scanEraseOperation(row interface{ Scan(dest ...any) error }) (EraseOperation, error) {
	var op EraseOperation
	var public int
	err := row.Scan(&op.ID, &op.Owner, &op.WorkID, &op.Kind, &op.State, &op.Phase,
		&op.OriginalID, &op.EditionHash, &public, &op.KeelJobID, &op.Error)
	op.Public = public != 0
	return op, err
}

func (s *Store) eraseKeys(ctx context.Context, opID string) ([]EraseCacheKey, error) {
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT cache_key,owner_scope FROM erase_cache_keys
		WHERE operation_id=? ORDER BY cache_key`, opID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EraseCacheKey{}
	for rows.Next() {
		var k EraseCacheKey
		if err := rows.Scan(&k.Key, &k.OwnerScope); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) withEraseKeys(ctx context.Context, op EraseOperation) (EraseOperation, error) {
	keys, err := s.eraseKeys(ctx, op.ID)
	if err != nil {
		return EraseOperation{}, err
	}
	op.CacheKeys = keys
	return op, nil
}

// BeginErase revokes access to one owner's footprint on one work and
// snapshots its cache-key inventory, atomically in one write
// transaction. From the moment it commits:
//
//   - a private work is flagged erasing, so Work/Original/Scope/Snapshot
//     and every stage/call write path refuse it (foreign callers and
//     the owner alike get ErrNotFound, indistinguishable);
//   - a non-done erase_operations row for (owner, work) blocks the same
//     paths for that owner on a public edition, without touching other
//     readers;
//   - every cache key minted for the footprint is inventoried, so the
//     caller can invalidate each key from outside any maker.
//
// Beginning an erasure that is already in progress returns the existing
// operation (idempotent, resumable). Beginning one that already
// finished returns the done operation. A foreign private work and a
// missing work are both ErrNotFound.
func (s *Store) BeginErase(ctx context.Context, owner, workID string) (EraseOperation, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(workID) == "" {
		return EraseOperation{}, ErrInvalid
	}
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return EraseOperation{}, err
	}
	defer tx.Rollback()

	var workOwner, originalID, editionHash string
	var public, erasing int
	err = tx.QueryRowContext(ctx, `SELECT owner,original_id,edition_hash,public,erasing FROM works
		WHERE id=? AND (owner=? OR public=1)`, workID, owner).
		Scan(&workOwner, &originalID, &editionHash, &public, &erasing)
	if errors.Is(err, ErrNotFound) {
		// An already-finished erasure is returned so a retried delete
		// is idempotent; anything else is indistinguishable 404.
		op, oerr := scanEraseOperation(tx.QueryRowContext(ctx, `SELECT `+eraseOpColumns+`
			FROM erase_operations WHERE owner=? AND work_id=? AND state='done' ORDER BY rowid DESC LIMIT 1`,
			owner, workID))
		if oerr != nil {
			return EraseOperation{}, ErrNotFound
		}
		if err := tx.Commit(); err != nil {
			return EraseOperation{}, err
		}
		return s.withEraseKeys(ctx, op)
	}
	if err != nil {
		return EraseOperation{}, err
	}

	// Existing in-progress operation for this owner+work: resume it.
	op, oerr := scanEraseOperation(tx.QueryRowContext(ctx, `SELECT `+eraseOpColumns+`
		FROM erase_operations WHERE owner=? AND work_id=? AND state<>'done' ORDER BY rowid DESC LIMIT 1`,
		owner, workID))
	if oerr == nil {
		if err := tx.Commit(); err != nil {
			return EraseOperation{}, err
		}
		// Attach the inventory through the reader (tx is committed).
		return s.withEraseKeys(ctx, op)
	}
	if !errors.Is(oerr, ErrNotFound) {
		return EraseOperation{}, oerr
	}

	kind := EraseKindPrivate
	if public != 0 {
		kind = EraseKindPublicReader
	}
	opID, err := id.New()
	if err != nil {
		return EraseOperation{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO erase_operations
		(id,owner,work_id,kind,state,phase,original_id,edition_hash,public)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		opID, owner, workID, kind, EraseRevoked, ErasePhaseCache, originalID, editionHash, public); err != nil {
		return EraseOperation{}, err
	}
	if public == 0 {
		// Private whole-work erasure: flag the work itself so every
		// access path refuses it from this commit on, including paths
		// that do not know the caller's owner (the row is the owner's).
		if _, err := tx.ExecContext(ctx, `UPDATE works SET erasing=1 WHERE id=? AND owner=?`, workID, owner); err != nil {
			return EraseOperation{}, err
		}
	}
	if err := s.inventoryEraseKeysTx(ctx, tx, opID, owner, workID, public != 0); err != nil {
		return EraseOperation{}, err
	}
	if err := tx.Commit(); err != nil {
		return EraseOperation{}, err
	}
	s.kept.drop(workID)
	op = EraseOperation{
		ID: opID, Owner: owner, WorkID: workID, Kind: kind, State: EraseRevoked,
		Phase: ErasePhaseCache, OriginalID: originalID, EditionHash: editionHash, Public: public != 0,
	}
	return s.withEraseKeys(ctx, op)
}

// inventoryEraseKeysTx unions every cache key minted for the footprint
// into erase_cache_keys. Stage rows carry the keys (prepare creates the
// row before the maker runs), so this is complete for any key a maker
// could have stored. Private footprints take every key on the caller's
// analyses for the work; public footprints take only caller-scoped
// keys, never a shared "public" whole-work key.
func (s *Store) inventoryEraseKeysTx(ctx context.Context, tx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}, opID, owner, workID string, public bool) error {
	q := `INSERT OR IGNORE INTO erase_cache_keys(operation_id,cache_key,owner_scope)
		SELECT ?,j.cache_key,coalesce(j.owner_scope,'')
		FROM analysis_jobs j JOIN analyses a ON a.id=j.analysis_id
		WHERE a.work_id=? AND a.owner=? AND j.cache_key IS NOT NULL AND j.cache_key<>''`
	args := []any{opID, workID, owner}
	if public {
		q += ` AND coalesce(j.owner_scope,'')=?`
		args = append(args, owner)
	}
	_, err := tx.ExecContext(ctx, q, args...)
	return err
}

// RefreshEraseInventory re-unions stage-row keys into the persisted
// inventory and returns an up-to-date operation. It is safe before the
// rows phase (stage rows still exist) and after it (the persisted
// inventory is authoritative then).
func (s *Store) RefreshEraseInventory(ctx context.Context, opID string) (EraseOperation, error) {
	op, err := s.EraseOperationByID(ctx, opID)
	if err != nil {
		return EraseOperation{}, err
	}
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return EraseOperation{}, err
	}
	defer tx.Rollback()
	if err := s.inventoryEraseKeysTx(ctx, tx, op.ID, op.Owner, op.WorkID, op.Public); err != nil {
		return EraseOperation{}, err
	}
	if err := tx.Commit(); err != nil {
		return EraseOperation{}, err
	}
	return s.withEraseKeys(ctx, op)
}

// EraseOperation returns one owner's operation by id.
func (s *Store) EraseOperation(ctx context.Context, owner, opID string) (EraseOperation, error) {
	op, err := scanEraseOperation(s.db.Reader().QueryRowContext(ctx, `SELECT `+eraseOpColumns+`
		FROM erase_operations WHERE id=? AND owner=?`, opID, owner))
	if err != nil {
		return EraseOperation{}, err
	}
	return s.withEraseKeys(ctx, op)
}

// EraseOperationByID returns an operation by id regardless of owner.
// It is the resume path's lookup (restart recovery has no caller
// session); it must never be exposed as a caller-addressable read.
func (s *Store) EraseOperationByID(ctx context.Context, opID string) (EraseOperation, error) {
	op, err := scanEraseOperation(s.db.Reader().QueryRowContext(ctx, `SELECT `+eraseOpColumns+`
		FROM erase_operations WHERE id=?`, opID))
	if err != nil {
		return EraseOperation{}, err
	}
	return s.withEraseKeys(ctx, op)
}

// EraseOperationForWork returns the latest operation for one owner and
// work, done or not. A foreign or never-erased pair is ErrNotFound.
func (s *Store) EraseOperationForWork(ctx context.Context, owner, workID string) (EraseOperation, error) {
	op, err := scanEraseOperation(s.db.Reader().QueryRowContext(ctx, `SELECT `+eraseOpColumns+`
		FROM erase_operations WHERE owner=? AND work_id=? ORDER BY rowid DESC LIMIT 1`, owner, workID))
	if err != nil {
		return EraseOperation{}, err
	}
	return s.withEraseKeys(ctx, op)
}

// IncompleteErasures lists every operation that has not finished, oldest
// first. It is the restart-resume surface: access to those works stays
// revoked until each one reaches done.
func (s *Store) IncompleteErasures(ctx context.Context) ([]EraseOperation, error) {
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT `+eraseOpColumns+`
		FROM erase_operations WHERE state<>'done' ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EraseOperation{}
	for rows.Next() {
		op, err := scanEraseOperation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		withKeys, err := s.withEraseKeys(ctx, out[i])
		if err != nil {
			return nil, err
		}
		out[i] = withKeys
	}
	return out, nil
}

// EraseBlocked reports whether new work for (owner, work) must refuse:
// the work is flagged erasing, or a non-done erasure exists for this
// owner on it. A missing work is not blocked by this check alone --
// callers also verify existence through Work/Snapshot, which fail
// closed on their own.
func (s *Store) EraseBlocked(ctx context.Context, owner, workID string) (bool, error) {
	var blocked bool
	err := s.db.Reader().QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM works WHERE id=? AND erasing=1)
		OR EXISTS(SELECT 1 FROM erase_operations WHERE owner=? AND work_id=? AND state<>'done')`,
		workID, owner, workID).Scan(&blocked)
	return blocked, err
}

// SetEraseState advances the persisted state machine. The phase names
// the next phase to execute ("done" only with state done).
func (s *Store) SetEraseState(ctx context.Context, opID, state, phase string) error {
	res, err := s.db.Writer().ExecContext(ctx, `UPDATE erase_operations
		SET state=?,phase=?,error='' WHERE id=?`, state, phase, opID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// FailErase records a resumable failure at the phase that failed.
func (s *Store) FailErase(ctx context.Context, opID, phase, cause string) error {
	cause = strings.TrimSpace(cause)
	if len(cause) > 512 {
		cause = cause[:512]
	}
	res, err := s.db.Writer().ExecContext(ctx, `UPDATE erase_operations
		SET state=?,phase=?,error=? WHERE id=? AND state<>'done'`,
		EraseFailed, phase, cause, opID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// FinishErase marks an operation done. Done rows are retained as a
// content-free ledger (ids and key digests only); they no longer block
// anything.
func (s *Store) FinishErase(ctx context.Context, opID string) error {
	return s.SetEraseState(ctx, opID, EraseDone, ErasePhaseDone)
}

// SetEraseKeelJob records the latest Keel erase job for an operation so
// a resumed run can adopt an in-flight job instead of duplicating it.
func (s *Store) SetEraseKeelJob(ctx context.Context, opID, keelJobID string) error {
	_, err := s.db.Writer().ExecContext(ctx, `UPDATE erase_operations SET keel_job_id=? WHERE id=?`,
		keelJobID, opID)
	return err
}

// KeelJobIDsForWork lists every Keel stage-job id ever linked to one
// owner's analyses on one work, for cancellation: the current
// analysis_jobs.keel_job_id per stage row UNION the append-only
// stage_keel_jobs linkage, so a superseded RunAsync job (whose id
// the current column overwrote, but which may still be the flight
// leader a maker is bound to) is cancelled too. This internal
// cancellation surface is deliberately wider than the owner-facing
// Stages.JobResult/CancelJob surface, which stays latest-only.
func (s *Store) KeelJobIDsForWork(ctx context.Context, owner, workID string) ([]string, error) {
	var haveLinkage bool
	if err := s.db.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='stage_keel_jobs')`).Scan(&haveLinkage); err != nil {
		return nil, err
	}
	q := `SELECT DISTINCT j.keel_job_id
		FROM analysis_jobs j JOIN analyses a ON a.id=j.analysis_id
		WHERE a.owner=? AND a.work_id=? AND j.keel_job_id<>''`
	if haveLinkage {
		q += ` UNION SELECT DISTINCT sj.keel_job_id FROM stage_keel_jobs sj
			JOIN analysis_jobs j ON j.id=sj.analysis_job_id JOIN analyses a ON a.id=j.analysis_id
			WHERE a.owner=? AND a.work_id=?`
	}
	args := []any{owner, workID}
	if haveLinkage {
		args = append(args, owner, workID)
	}
	rows, err := s.db.Reader().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// DeleteEraseRows deletes the footprint's rows in one transaction and,
// in the same transaction, advances the operation to erased (private:
// phase blob; public reader: phase done, finished by the caller). It
// is idempotent: a resume after a crash between the row delete and the
// state advance finds its targets already gone and still advances.
//
// Private: the works row goes (cascading volumes, chapters, sessions,
// messages, analyses, jobs, calls, replies, evidence and every cast /
// beat / scene projection), plus thread_beats, the one projection
// table whose analysis_id carries no cascade.
//
// Public reader: only the caller's analyses (with all their cascaded
// projections) and reading sessions go. The works row, its blob and
// every other reader's footprint stay.
//
// Before any stage row goes, the Keel job results of the footprint's
// stage jobs are scrubbed (jobs.result := NULL): a completed
// RunAsync stage job stores its projection bytes as the job result in
// the runner's own jobs table, which no cascade reaches. The scrub
// set is every Keel job ever linked from the footprint's stage rows:
// the current analysis_jobs.keel_job_id, every append-only
// stage_keel_jobs linkage (a second RunAsync overwrites keel_job_id
// with a new logical job, orphaning the first job's id from that
// column -- the append-only table is what still names it), and every
// attempt sharing a root_id with any of those (the runner's resume
// lineage) -- plus a sweep of legacy unreferenced stage-kind
// orphans, jobs predating the append-only linkage whose ids no
// column or table references any more (unreadable by design through
// the latest-only owner surface; see scrubKeelJobResultsTx).
// Erase-phase jobs of this operation and other owners' referenced
// jobs are untouched (erase results carry only state strings). A
// store that never opened a job runner has no jobs table (and a
// never-migrated one no stage_keel_jobs) and the corresponding parts
// of the scrub are skipped.
//
// inference_charges are deliberately kept in both cases: they are the
// content-free spend ledger (hashed reader/work, rates, usage), and
// deleting them would corrupt the daily budget accounting. Their
// references no longer resolve to any call once the rows above are gone.
func (s *Store) DeleteEraseRows(ctx context.Context, op EraseOperation) error {
	if strings.TrimSpace(op.ID) == "" {
		return ErrInvalid
	}
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := scrubKeelJobResultsTx(ctx, tx, op); err != nil {
		return err
	}
	if op.Public {
		if _, err := tx.ExecContext(ctx, `DELETE FROM thread_beats WHERE analysis_id IN
			(SELECT id FROM analyses WHERE work_id=? AND owner=?)`, op.WorkID, op.Owner); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM analyses WHERE work_id=? AND owner=?`,
			op.WorkID, op.Owner); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM reading_sessions WHERE work_id=? AND owner=?`,
			op.WorkID, op.Owner); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE erase_operations SET state=?,phase=? WHERE id=? AND state<>'done'`,
			EraseErased, ErasePhaseDone, op.ID); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `DELETE FROM thread_beats WHERE analysis_id IN
			(SELECT id FROM analyses WHERE work_id=?)`, op.WorkID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM works WHERE id=? AND owner=?`,
			op.WorkID, op.Owner); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE erase_operations SET state=?,phase=? WHERE id=? AND state<>'done'`,
			EraseErased, ErasePhaseBlob, op.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// scrubKeelJobResultsTx nulls jobs.result for every Keel job ever
// linked from the footprint's stage rows. The footprint id set is
// the union of the current analysis_jobs.keel_job_id values and the
// append-only stage_keel_jobs linkage (which retains superseded
// RunAsync ids the current column overwrote), each expanded over
// the runner's root_id attempt lineage.
//
// It additionally sweeps legacy orphans: stage-kind jobs (kind
// "stage" -- analysis.StageKind, spelled out here because store
// cannot import analysis) whose id is referenced by NO
// analysis_jobs.keel_job_id and NO stage_keel_jobs row. Jobs from
// before the append-only linkage existed are exactly this: linked
// once through a keel_job_id column a later RunAsync overwrote,
// with a distinct root_id, so neither the column nor the root
// expansion can reach them. Sweeping them is privacy-positive and
// cannot break reads: the owner-facing job surface is latest-only
// by design (Stages.JobResult/CancelJob resolve only the currently
// linked attempt), so an unreferenced stage job's result is
// unreadable through every product surface. The sweep itself is
// id-scoped (no root expansion); it could in theory null an
// unreferenced attempt sibling of a referenced root, which is
// unreachable for the single-attempt stage kind (MaxAttempts:1,
// so stage jobs never acquire attempt siblings). The footprint
// scoping above is unchanged. Parts whose tables are
// absent (no runner schema, or a never-migrated database) are
// skipped.
func scrubKeelJobResultsTx(ctx context.Context, tx *sql.Tx, op EraseOperation) error {
	var haveJobs bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='jobs')`).Scan(&haveJobs); err != nil {
		return err
	}
	if !haveJobs {
		return nil
	}
	var haveLinkage bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='stage_keel_jobs')`).Scan(&haveLinkage); err != nil {
		return err
	}
	current := `SELECT j.keel_job_id FROM analysis_jobs j JOIN analyses a ON a.id=j.analysis_id
		WHERE a.work_id=? AND a.owner=? AND j.keel_job_id<>''`
	args := []any{op.WorkID, op.Owner}
	q := `UPDATE jobs SET result=NULL WHERE id IN (` + current + `)
		OR root_id IN (SELECT root_id FROM jobs WHERE id IN (` + current + `))`
	args = append(args, op.WorkID, op.Owner)
	if haveLinkage {
		appended := `SELECT sj.keel_job_id FROM stage_keel_jobs sj
			JOIN analysis_jobs j ON j.id=sj.analysis_job_id JOIN analyses a ON a.id=j.analysis_id
			WHERE a.work_id=? AND a.owner=?`
		q += ` OR id IN (` + appended + `)
			OR root_id IN (SELECT root_id FROM jobs WHERE id IN (` + appended + `))`
		args = append(args, op.WorkID, op.Owner, op.WorkID, op.Owner)
	}
	// Legacy-orphan sweep (see doc comment): unreferenced stage-kind
	// job ids have no product surface left to read them through.
	q += ` OR (kind='stage'
		AND id NOT IN (SELECT keel_job_id FROM analysis_jobs WHERE keel_job_id<>'')`
	if haveLinkage {
		q += ` AND id NOT IN (SELECT keel_job_id FROM stage_keel_jobs)`
	}
	q += `)`
	_, err := tx.ExecContext(ctx, q, args...)
	return err
}

// Vacuum rewrites the database file, reclaiming freelist pages left
// by erasure (and everything else) so deleted payload bytes do not
// linger in the file. It must run outside any transaction. Erasure
// calls it best-effort BEFORE the done transition commits: a crash
// between the VACUUM and the transition leaves the operation at
// erased/failed, and the resume replays (idempotent blob delete),
// VACUUMs again, then finishes -- there is no window where the
// operation is done but the file was never vacuumed. A VACUUM
// failure itself (locked database, read-only file) is ignored by
// the caller: the payload is logically gone, only unreclaimed
// pages remain.
func (s *Store) Vacuum(ctx context.Context) error {
	_, err := s.db.Writer().ExecContext(ctx, "VACUUM")
	return err
}

// DeleteEraseBlob removes the private original blob for an operation.
// It is idempotent (an already-absent blob confirms). The
// eraseBlobHook, when set (tests), runs first and may refuse, which
// leaves the blob in place for a later resume retry.
func (s *Store) DeleteEraseBlob(ctx context.Context, op EraseOperation) error {
	if strings.TrimSpace(op.OriginalID) == "" {
		return nil
	}
	if s.eraseBlobHook != nil {
		if err := s.eraseBlobHook(ctx, op.OriginalID); err != nil {
			return err
		}
	}
	return s.media.DeleteIfPresent(ctx, op.OriginalID)
}
