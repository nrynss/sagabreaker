package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/nrynss/keel/id"
	"github.com/nrynss/keel/sqlite"
)

// Stage statuses. A row with a revision is committed regardless of the
// stored status, so a crash between CommitStage and the status update
// still reads as published.
const (
	StagePending   = "pending"
	StageRunning   = "running"
	StageValidated = "validated"
	StageCommitted = "committed"
	StageFailed    = "failed"
	StageUncertain = "uncertain"
)

// MaxProjectionBytes bounds a persisted validated projection. It mirrors
// the provider response cap in internal/savant.
const MaxProjectionBytes = 16 << 20

// StageJob is one extraction stage tied to an analysis, a reading scope
// and the versions that produced it. Validated holds a schema-valid
// projection persisted before CommitStage publishes it, so a restart can
// finish publishing without a repeat provider charge.
type StageJob struct {
	ID, AnalysisID, Stage    string
	CacheKey, ScopeKey       string
	SessionID, OwnerScope    string
	StageVersion             string
	PromptVersion            string
	SchemaName, SchemaHash   string
	Model                    string
	RangeLo, RangeHi         int
	RegistryHash             string
	Through                  int
	Status, KeelJobID, Error string
	Validated                []byte
	Revision                 int64 // Zero until committed.
	Projection               []byte
}

// StageJobInput creates one stage row. CacheKey must already carry owner
// or public scope, edition, model, prompt and schema versions, range,
// registry hash and reader limit (see internal/analysis).
type StageJobInput struct {
	AnalysisID, Stage      string
	CacheKey, ScopeKey     string
	SessionID, OwnerScope  string
	StageVersion           string
	PromptVersion          string
	SchemaName, SchemaHash string
	Model                  string
	RangeLo, RangeHi       int
	RegistryHash           string
	Through                int
	// Variation names the optional request variation this row was created
	// for; empty is the default request (#150 retry chain).
	Variation string
}

const stageColumns = `j.id,j.analysis_id,j.stage,coalesce(j.cache_key,''),j.scope_key,j.session_id,
j.owner_scope,j.stage_version,j.prompt_version,j.schema_name,j.schema_hash,j.model,
j.range_lo,j.range_hi,j.registry_hash,j.through_chapter,j.status,j.keel_job_id,j.error,
j.validated_projection,coalesce(j.revision,0),j.projection`

func scanStage(row interface {
	Scan(dest ...any) error
}) (StageJob, error) {
	var j StageJob
	err := row.Scan(&j.ID, &j.AnalysisID, &j.Stage, &j.CacheKey, &j.ScopeKey, &j.SessionID,
		&j.OwnerScope, &j.StageVersion, &j.PromptVersion, &j.SchemaName, &j.SchemaHash, &j.Model,
		&j.RangeLo, &j.RangeHi, &j.RegistryHash, &j.Through, &j.Status, &j.KeelJobID, &j.Error,
		&j.Validated, &j.Revision, &j.Projection)
	if err == nil && j.Revision > 0 {
		j.Status = StageCommitted
	}
	return j, err
}

// DB exposes the underlying SQLite handle for Keel's sqlite-backed cache
// and job stores, which share this database file under their own
// migration namespaces.
func (s *Store) DB() *sqlite.DB { return s.db }

// CreateStageJob returns the existing row for (analysis, cache key) or
// creates a pending one. A missing or foreign analysis is ErrNotFound.
func (s *Store) CreateStageJob(ctx context.Context, owner string, in StageJobInput) (StageJob, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(in.AnalysisID) == "" ||
		strings.TrimSpace(in.Stage) == "" || strings.TrimSpace(in.CacheKey) == "" ||
		strings.TrimSpace(in.ScopeKey) == "" || strings.TrimSpace(in.SessionID) == "" ||
		strings.TrimSpace(in.Model) == "" || in.RangeLo < 0 || in.RangeHi < in.RangeLo || in.Through < 0 {
		return StageJob{}, ErrInvalid
	}
	key, err := id.New()
	if err != nil {
		return StageJob{}, err
	}
	err = s.insertOwned(ctx, `INSERT INTO analysis_jobs(id,analysis_id,stage,cache_key,scope_key,session_id,
	owner_scope,stage_version,prompt_version,schema_name,schema_hash,model,range_lo,range_hi,registry_hash,
	through_chapter,status,variation)
	SELECT ?,a.id,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'pending',? FROM analyses a JOIN works w ON w.id=a.work_id
	WHERE a.id=? AND a.owner=? AND w.erasing=0
	AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')
	ON CONFLICT(analysis_id,cache_key) DO NOTHING`,
		key, in.Stage, in.CacheKey, in.ScopeKey, in.SessionID, in.OwnerScope, in.StageVersion,
		in.PromptVersion, in.SchemaName, in.SchemaHash, in.Model, in.RangeLo, in.RangeHi,
		in.RegistryHash, in.Through, in.Variation, in.AnalysisID, owner)
	if err != nil && err != ErrNotFound {
		return StageJob{}, err
	}
	// A conflict (rows affected 0) and a missing parent both arrive here;
	// the lookup decides, without distinguishing a foreign analysis.
	return scanStage(s.db.Reader().QueryRowContext(ctx, `SELECT `+stageColumns+`
	 FROM analysis_jobs j JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id
	 WHERE j.analysis_id=? AND a.owner=? AND j.cache_key=? AND w.erasing=0
	 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')`, in.AnalysisID, owner, in.CacheKey))
}

// StageJobByID reads one stage row for its owner only.
func (s *Store) StageJobByID(ctx context.Context, owner, jobID string) (StageJob, error) {
	return scanStage(s.db.Reader().QueryRowContext(ctx, `SELECT `+stageColumns+`
	 FROM analysis_jobs j JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id
	 WHERE j.id=? AND a.owner=? AND w.erasing=0
	 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')`, jobID, owner))
}

// StageByKeelJob resolves a Keel job id to its stage row for the owning
// reader only. A foreign, unknown, empty or blank Keel id is
// ErrNotFound, exactly like a stage this caller never owned, so job
// lookups cannot probe other readers' work — and an empty id never
// matches the many not-yet-linked rows whose keel_job_id is empty. Only
// the latest linked attempt resolves: a newer RunAsync for the same
// stage overwrites keel_job_id, superseding the previous id.
func (s *Store) StageByKeelJob(ctx context.Context, owner, keelJobID string) (StageJob, error) {
	if strings.TrimSpace(keelJobID) == "" {
		return StageJob{}, ErrNotFound
	}
	return scanStage(s.db.Reader().QueryRowContext(ctx, `SELECT `+stageColumns+`
	 FROM analysis_jobs j JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id
	 WHERE j.keel_job_id=? AND a.owner=? AND w.erasing=0
	 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')`, keelJobID, owner))
}

// StageJobs lists one owner's stage rows for an analysis at one stored
// limit (through < 0 lists every limit), oldest first by insertion.
// Projection and validated bytes are deliberately not loaded: this is
// the status surface (T4.5), and committed bytes are read through
// StageProjection(s). A missing or foreign analysis is ErrNotFound; an
// owned analysis with no rows at the limit returns an empty slice.
func (s *Store) StageJobs(ctx context.Context, owner, analysisID string, through int) ([]StageJob, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" {
		return nil, ErrNotFound
	}
	var exists bool
	if err := s.db.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM analyses a JOIN works w ON w.id=a.work_id WHERE a.id=? AND a.owner=? AND w.erasing=0
		AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done'))`,
		analysisID, owner).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	q := `SELECT j.id,j.analysis_id,j.stage,coalesce(j.cache_key,''),j.scope_key,j.session_id,
	j.owner_scope,j.stage_version,j.prompt_version,j.schema_name,j.schema_hash,j.model,
	j.range_lo,j.range_hi,j.registry_hash,j.through_chapter,j.status,j.keel_job_id,j.error,coalesce(j.revision,0)
	FROM analysis_jobs j JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id
	WHERE j.analysis_id=? AND a.owner=? AND w.erasing=0
	AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')`
	args := []any{analysisID, owner}
	if through >= 0 {
		q += ` AND j.through_chapter=?`
		args = append(args, through)
	}
	q += ` ORDER BY j.rowid`
	rows, err := s.db.Reader().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StageJob{}
	for rows.Next() {
		var j StageJob
		if err := rows.Scan(&j.ID, &j.AnalysisID, &j.Stage, &j.CacheKey, &j.ScopeKey, &j.SessionID,
			&j.OwnerScope, &j.StageVersion, &j.PromptVersion, &j.SchemaName, &j.SchemaHash, &j.Model,
			&j.RangeLo, &j.RangeHi, &j.RegistryHash, &j.Through, &j.Status, &j.KeelJobID, &j.Error,
			&j.Revision); err != nil {
			return nil, err
		}
		if j.Revision > 0 {
			j.Status = StageCommitted
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// updateStageOwned runs one trusted UPDATE fragment scoped to the owning
// analysis. It reports whether a row changed; callers needing existence
// semantics check with StageJobByID.
func (s *Store) updateStageOwned(ctx context.Context, owner, jobID, set string, extra string, args ...any) (bool, error) {
	q := `UPDATE analysis_jobs SET ` + set + ` WHERE id=? AND revision IS NULL` + extra +
		` AND EXISTS(SELECT 1 FROM analyses a JOIN works w ON w.id=a.work_id WHERE a.id=analysis_jobs.analysis_id AND a.owner=? AND w.erasing=0 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done'))`
	full := append([]any{}, args...)
	full = append(full, jobID, owner)
	res, err := s.db.Writer().ExecContext(ctx, q, full...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func stageErrorText(cause string) string {
	cause = strings.TrimSpace(cause)
	if len(cause) > 512 {
		return cause[:512]
	}
	return cause
}

// MarkStageRunning moves a pending stage to running. Already-started
// stages are left untouched.
func (s *Store) MarkStageRunning(ctx context.Context, owner, jobID string) error {
	changed, err := s.updateStageOwned(ctx, owner, jobID, "status='running',error=''", " AND status='pending'")
	if err != nil || changed {
		return err
	}
	_, err = s.StageJobByID(ctx, owner, jobID)
	return err
}

// SetStageValidated persists the validated projection before publication.
// It never overwrites a committed stage.
func (s *Store) SetStageValidated(ctx context.Context, owner, jobID string, projection []byte) error {
	if len(projection) == 0 || len(projection) > MaxProjectionBytes || !json.Valid(projection) {
		return ErrInvalid
	}
	changed, err := s.updateStageOwned(ctx, owner, jobID, "validated_projection=?,status='validated',error=''", "", projection)
	if err != nil || changed {
		return err
	}
	if _, err := s.StageJobByID(ctx, owner, jobID); err != nil {
		return err
	}
	return ErrConflict
}

// MarkStageCommitted records a published stage. It is a no-op until the
// revision exists, so callers may retry it freely.
func (s *Store) MarkStageCommitted(ctx context.Context, owner, jobID string) error {
	res, err := s.db.Writer().ExecContext(ctx, `UPDATE analysis_jobs SET status='committed',error=''
	 WHERE id=? AND revision IS NOT NULL
	 AND EXISTS(SELECT 1 FROM analyses a JOIN works w ON w.id=a.work_id WHERE a.id=analysis_jobs.analysis_id AND a.owner=? AND w.erasing=0 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done'))`, jobID, owner)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.StageJobByID(ctx, owner, jobID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) markStageTerminal(ctx context.Context, owner, jobID, status, cause string) error {
	changed, err := s.updateStageOwned(ctx, owner, jobID, "status=?,error=?", "", status, stageErrorText(cause))
	if err != nil || changed {
		return err
	}
	if _, err := s.StageJobByID(ctx, owner, jobID); err != nil {
		return err
	}
	return ErrConflict
}

// MarkStageFailed records a confirmed failure. It never touches a
// committed stage.
func (s *Store) MarkStageFailed(ctx context.Context, owner, jobID, cause string) error {
	return s.markStageTerminal(ctx, owner, jobID, StageFailed, cause)
}

// MarkStageUncertain records an attempt whose provider outcome is
// unconfirmed (a pending charge, with or without a saved reply). It
// stays visible for reconciliation and must not be replayed blindly.
func (s *Store) MarkStageUncertain(ctx context.Context, owner, jobID, cause string) error {
	return s.markStageTerminal(ctx, owner, jobID, StageUncertain, cause)
}

// RebindStageScope re-points an UNCOMMITTED stage row at a new
// presenting session/scope: the row was minted under an earlier
// session (e.g. before the reader reopened the book, which mints a
// fresh session) for the same owner/analysis/cache key, and the new
// session is recovering it. Callers must already have established
// that owner, work and effective through match (the cache key
// guarantees them); this method enforces owner + uncommitted in SQL
// and touches nothing else — status, validated bytes, model calls
// and pending charges are all preserved, so an unconfirmed attempt
// stays uncertain and is never replayed by the rebind itself.
// Committed rows are never rebound: if the row committed meanwhile
// (a concurrent presenter won), it reports rebound=false and the
// caller's committed-result path takes over. A missing or foreign
// row is ErrNotFound; a row that is neither rebound nor committed
// is ErrConflict.
func (s *Store) RebindStageScope(ctx context.Context, owner, jobID, sessionID, scopeKey string) (bool, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(jobID) == "" ||
		strings.TrimSpace(sessionID) == "" || strings.TrimSpace(scopeKey) == "" {
		return false, ErrInvalid
	}
	res, err := s.db.Writer().ExecContext(ctx, `UPDATE analysis_jobs SET session_id=?,scope_key=?
	 WHERE id=? AND revision IS NULL
	 AND EXISTS(SELECT 1 FROM analyses a JOIN works w ON w.id=a.work_id WHERE a.id=analysis_jobs.analysis_id AND a.owner=? AND w.erasing=0 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done'))`,
		sessionID, scopeKey, jobID, owner)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return true, nil
	}
	row, err := s.StageJobByID(ctx, owner, jobID)
	if err != nil {
		return false, err
	}
	if row.Revision > 0 {
		return false, nil
	}
	return false, ErrConflict
}

// SetStageKeelJob links a stage row to the Keel job executing it. The
// job may already have finished and committed by the time the caller
// records the link, so committed rows accept it too (unlike the
// pre-publication updates above). The linkage is also appended to
// stage_keel_jobs in the same transaction: analysis_jobs.keel_job_id
// holds only the latest attempt, and a second RunAsync overwrites
// it, orphaning the first job's id (whose runner-side result erasure
// must still scrub and whose cancellation revocation may still
// need). The append is skipped only if the linkage table is absent
// (a database that somehow never migrated -- store.Open always
// does).
func (s *Store) SetStageKeelJob(ctx context.Context, owner, jobID, keelJobID string) error {
	if strings.TrimSpace(keelJobID) == "" {
		return ErrInvalid
	}
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE analysis_jobs SET keel_job_id=?
	 WHERE id=? AND EXISTS(SELECT 1 FROM analyses a JOIN works w ON w.id=a.work_id WHERE a.id=analysis_jobs.analysis_id AND a.owner=? AND w.erasing=0 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done'))`,
		keelJobID, jobID, owner)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		_ = tx.Rollback()
		_, err = s.StageJobByID(ctx, owner, jobID)
		return err
	}
	var haveLinkage bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='stage_keel_jobs')`).Scan(&haveLinkage); err != nil {
		return err
	}
	if haveLinkage {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO stage_keel_jobs(analysis_job_id,keel_job_id) VALUES(?,?)`,
			jobID, keelJobID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CommitStageScoped publishes one projection only while the reading
// scope it was produced under is still current. The scope comparison
// (owner, session, work, edition hash, through chapter and revision)
// runs inside the same write transaction as the revision check and the
// stage update, mirroring AppendScopedMessage: SQLite's single writer
// serializes against ChangeLimit, so a limit change cannot slip between
// the check and the commit. The stage row itself is bound in the same
// transaction: its session_id and scope_key must be the ones minted
// for this scope, and its stored through must equal this scope's
// effective limit (an explicit last-chapter limit and the whole work
// normalize to the same stored through on both sides), so a row minted
// under another session/scope cannot publish into this snapshot even
// when the caller presents a current scope. ErrConflict means the
// analysis revision or stage state moved (retryable); ErrStaleScope
// means the scope itself moved (terminal for this projection);
// ErrInvalid means the row does not belong to this scope.
func (s *Store) CommitStageScoped(ctx context.Context, owner, jobID string, expected int64, scope ReadingScope, projection json.RawMessage) (int64, error) {
	if expected < 0 || !json.Valid(projection) || strings.TrimSpace(owner) == "" ||
		scope.Owner != owner || strings.TrimSpace(scope.ID) == "" ||
		strings.TrimSpace(scope.WorkID) == "" || strings.TrimSpace(scope.EditionHash) == "" ||
		scope.Revision < 1 || scope.Through < 0 {
		return 0, ErrInvalid
	}
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var analysisID, workID, rowSessionID, rowScopeKey string
	var revision int64
	var done bool
	var rowThrough int
	err = tx.QueryRowContext(ctx, `SELECT a.id,a.work_id,a.revision,j.revision IS NOT NULL,j.session_id,j.scope_key,j.through_chapter
	 FROM analyses a JOIN analysis_jobs j ON j.analysis_id=a.id WHERE j.id=? AND a.owner=?`, jobID, owner).Scan(&analysisID, &workID, &revision, &done, &rowSessionID, &rowScopeKey, &rowThrough)
	if err != nil {
		return 0, err
	}
	if done || expected != revision {
		return 0, ErrConflict
	}
	if workID != scope.WorkID {
		return 0, ErrStaleScope
	}
	current, err := scanScope(tx.QueryRowContext(ctx, currentScope, owner, scope.ID))
	if err != nil || current != scope {
		if err == nil || errors.Is(err, ErrNotFound) {
			return 0, ErrStaleScope
		}
		return 0, err
	}
	// Row binding: the row must have been minted for exactly this
	// session generation. Session and scope-key mismatches are
	// ErrInvalid (the presented scope is current; the row simply
	// does not belong to it — e.g. minted by another session of the
	// same work and limit).
	if rowSessionID != scope.ID || rowScopeKey != scope.CacheKey() {
		return 0, ErrInvalid
	}
	if rowThrough != scope.Through {
		// Normalize an explicit last-chapter limit to the whole
		// work (stored through 0) on both sides before comparing:
		// stage rows store the effective limit, callers present the
		// raw scope limit.
		var total int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM chapters WHERE work_id=?`, workID).Scan(&total); err != nil {
			return 0, err
		}
		normalize := func(through int) int {
			if through != 0 && through == total {
				return 0
			}
			return through
		}
		if normalize(rowThrough) != normalize(scope.Through) {
			return 0, ErrInvalid
		}
	}
	revision++
	if _, err := tx.ExecContext(ctx, `UPDATE analysis_jobs SET revision=?,projection=? WHERE id=?`, revision, []byte(projection), jobID); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE analyses SET revision=? WHERE id=?`, revision, analysisID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return revision, nil
}

// CallsForJob returns every provider attempt of a stage, oldest first by
// insertion. A call with a nil Reply has no saved raw reply.
func (s *Store) CallsForJob(ctx context.Context, owner, jobID string) ([]Call, error) {
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT c.id,c.job_id,c.model,r.body
	 FROM model_calls c JOIN analysis_jobs j ON j.id=c.job_id
	 JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id LEFT JOIN raw_replies r ON r.call_id=c.id
	 WHERE c.job_id=? AND a.owner=? AND w.erasing=0
	 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done') ORDER BY c.rowid`, jobID, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Call
	for rows.Next() {
		var c Call
		if err := rows.Scan(&c.ID, &c.JobID, &c.Model, &c.Reply); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// StageKeyCommitted reports whether any analysis already holds a committed
// result for this cache key. The key pins the owner scope, so a private result
// is only ever found by its own owner.
func (s *Store) StageKeyCommitted(ctx context.Context, key string) (bool, error) {
	var found bool
	err := s.db.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM analysis_jobs j
	 JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id
	 WHERE j.cache_key=? AND j.revision IS NOT NULL AND w.erasing=0)`, key).Scan(&found)
	return found, err
}

// StageKeyProjection returns a committed projection for key, if any analysis
// holds one. The key pins the owner scope, so a private result is only ever
// found by its own owner.
func (s *Store) StageKeyProjection(ctx context.Context, key string) ([]byte, bool, error) {
	var projection []byte
	err := s.db.Reader().QueryRowContext(ctx, `SELECT j.projection FROM analysis_jobs j
	 JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id
	 WHERE j.cache_key=? AND j.revision IS NOT NULL AND j.projection IS NOT NULL AND w.erasing=0
	 ORDER BY j.revision DESC LIMIT 1`, key).Scan(&projection)
	if errors.Is(err, ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return projection, true, nil
}

// StageVariationFailed reports whether any analysis of work has a failed,
// uncommitted row for these stage dimensions and request variation. Variation
// is recorded per row, so a failure is recognised by edition (work), stage and
// prompt version even when the registry or source hash later changes.
func (s *Store) StageVariationFailed(ctx context.Context, workID, stage, stageVersion, promptVersion string, lo, hi int, variation string) (bool, error) {
	var found bool
	err := s.db.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM analysis_jobs j
	 JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id
	 WHERE w.id=? AND j.stage=? AND j.stage_version=? AND j.prompt_version=?
	 AND j.range_lo=? AND j.range_hi=? AND j.variation=? AND j.revision IS NULL
	 AND j.status='failed' AND w.erasing=0
	 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done'))`,
		workID, stage, stageVersion, promptVersion, lo, hi, variation).Scan(&found)
	return found, err
}

// PartVariationEpoch is the current operator reset generation of a work's
// part-variation failures (0 when never reset).
func (s *Store) PartVariationEpoch(ctx context.Context, workID string) (int64, error) {
	var epoch int64
	err := s.db.Reader().QueryRowContext(ctx, `SELECT epoch FROM part_variation_epoch WHERE work_id=?`, workID).Scan(&epoch)
	if errors.Is(err, ErrNotFound) {
		return 0, nil
	}
	return epoch, err
}

// BumpPartVariationEpoch deliberately clears the recorded part-variation
// failures of one work by advancing its epoch: older failed rows no longer
// match, and no stage row, saved reply or billing record is deleted. The work
// must belong to owner.
func (s *Store) BumpPartVariationEpoch(ctx context.Context, owner, workID string) (int64, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(workID) == "" {
		return 0, ErrInvalid
	}
	var exists bool
	if err := s.db.Reader().QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM works WHERE id=? AND owner=? AND erasing=0)`, workID, owner).Scan(&exists); err != nil {
		return 0, err
	}
	if !exists {
		return 0, ErrNotFound
	}
	if _, err := s.db.Writer().ExecContext(ctx, `INSERT INTO part_variation_epoch(work_id,epoch) VALUES(?,1)
	 ON CONFLICT(work_id) DO UPDATE SET epoch=epoch+1`, workID); err != nil {
		return 0, err
	}
	return s.PartVariationEpoch(ctx, workID)
}

// EarlierReplies returns the saved answers, newest first, that the same
// request received under another stage version. Everything that shaped the
// request must match, and so must the owner scope: a private or limited stage
// never sees another reader's answer, while a whole public edition is shared
// as its cache is. A job with several attempts is skipped, because a retry
// after a cut-off answer covers only part of the range.
func (s *Store) EarlierReplies(ctx context.Context, owner, jobID string) ([][]byte, error) {
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT r.body
	 FROM analysis_jobs j JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id
	 JOIN analyses pa ON pa.work_id=a.work_id
	 JOIN analysis_jobs p ON p.analysis_id=pa.id AND p.stage=j.stage AND p.stage_version<>j.stage_version
	  AND p.owner_scope=j.owner_scope AND p.prompt_version=j.prompt_version
	  AND p.schema_name=j.schema_name AND p.schema_hash=j.schema_hash AND p.model=j.model
	  AND p.range_lo=j.range_lo AND p.range_hi=j.range_hi
	  AND p.registry_hash=j.registry_hash AND p.through_chapter=j.through_chapter
	 JOIN model_calls c ON c.job_id=p.id JOIN raw_replies r ON r.call_id=c.id
	 LEFT JOIN inference_charges ch ON ch.ref=c.id
	 WHERE j.id=? AND a.owner=? AND w.erasing=0 AND j.owner_scope<>''
	 AND (pa.owner=a.owner OR w.public=1 AND j.owner_scope='public')
	 AND (ch.ref IS NULL OR ch.actual IS NOT NULL)
	 AND (SELECT count(*) FROM model_calls o WHERE o.job_id=p.id)=1
	 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner IN (a.owner,pa.owner) AND eo.work_id=a.work_id AND eo.state<>'done')
	 ORDER BY c.rowid DESC LIMIT 5`, jobID, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]byte
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// A pending charge alone makes an attempt uncertain, even when a raw
// reply was saved: admission records some outcomes (for example a
// usage-less incomplete response) as pending despite holding the reply,
// and the charge still represents a possibly-paid, unconfirmed attempt.
const uncertainWhere = `j.revision IS NULL AND coalesce(j.validated_projection,'')=''
 AND ch.ref IS NOT NULL AND ch.actual IS NULL`

// HasPendingAttempt reports whether the stage has an unconfirmed attempt:
// a model call whose charge is still pending, with or without a saved
// reply. Such an attempt may already have been paid for and must never
// be replayed under the same reference.
func (s *Store) HasPendingAttempt(ctx context.Context, owner, jobID string) (bool, error) {
	var found bool
	err := s.db.Reader().QueryRowContext(ctx, `SELECT EXISTS(
	 SELECT 1 FROM analysis_jobs j JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id
	 JOIN model_calls c ON c.job_id=j.id
	 LEFT JOIN raw_replies r ON r.call_id=c.id
	 LEFT JOIN inference_charges ch ON ch.ref=c.id
	 WHERE j.id=? AND a.owner=? AND w.erasing=0
	 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')
	 AND `+uncertainWhere+`)`, jobID, owner).Scan(&found)
	return found, err
}

// UncertainAttempt is one unconfirmed provider attempt awaiting
// reconciliation.
type UncertainAttempt struct {
	JobID, AnalysisID, Stage, CallID, Model, Status string
}

// UncertainAttempts lists a reader's unconfirmed attempts. It only
// surfaces stages that have neither published nor persisted a validated
// projection.
func (s *Store) UncertainAttempts(ctx context.Context, owner string) ([]UncertainAttempt, error) {
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT j.id,j.analysis_id,j.stage,c.id,c.model,j.status
	 FROM analysis_jobs j JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id
	 JOIN model_calls c ON c.job_id=j.id
	 LEFT JOIN raw_replies r ON r.call_id=c.id
	 LEFT JOIN inference_charges ch ON ch.ref=c.id
	 WHERE a.owner=? AND w.erasing=0
	 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')
	 AND `+uncertainWhere+` ORDER BY c.rowid`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UncertainAttempt
	for rows.Next() {
		var u UncertainAttempt
		if err := rows.Scan(&u.JobID, &u.AnalysisID, &u.Stage, &u.CallID, &u.Model, &u.Status); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
