package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/nrynss/keel/id"
)

// Snapshot includes only completed stages, in publication order.
type Snapshot struct {
	ID, WorkID string
	Revision   int64
	Stages     []Job
}

type Job struct {
	ID, AnalysisID, Stage string
	Revision              int64 // Zero until committed.
	Projection            json.RawMessage
}

func (s *Store) CreateAnalysis(ctx context.Context, owner, workID string) (string, error) {
	if strings.TrimSpace(owner) == "" {
		return "", ErrInvalid
	}
	key, err := id.New()
	if err != nil {
		return "", err
	}
	err = s.insertOwned(ctx, `INSERT INTO analyses(id,work_id,owner)
 SELECT ?,id,? FROM works WHERE id=? AND (owner=? OR public=1) AND erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=? AND eo.work_id=works.id AND eo.state<>'done')`, key, owner, workID, owner, owner)
	if err != nil {
		return "", err
	}
	return key, nil
}

func (s *Store) CreateJob(ctx context.Context, owner, analysisID, stage string) (string, error) {
	if strings.TrimSpace(stage) == "" {
		return "", ErrInvalid
	}
	key, err := id.New()
	if err != nil {
		return "", err
	}
	err = s.insertOwned(ctx, `INSERT INTO analysis_jobs(id,analysis_id,stage)
 SELECT ?,a.id,? FROM analyses a JOIN works w ON w.id=a.work_id
 WHERE a.id=? AND a.owner=? AND w.erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')`, key, stage, analysisID, owner)
	if err != nil {
		return "", err
	}
	return key, nil
}

func (s *Store) Job(ctx context.Context, owner, key string) (Job, error) {
	var j Job
	var body []byte
	err := s.db.Reader().QueryRowContext(ctx, `SELECT j.id,j.analysis_id,j.stage,coalesce(j.revision,0),j.projection
 FROM analysis_jobs j JOIN analyses a ON j.analysis_id=a.id JOIN works w ON w.id=a.work_id
 WHERE j.id=? AND a.owner=? AND w.erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')`, key, owner).Scan(&j.ID, &j.AnalysisID, &j.Stage, &j.Revision, &body)
	j.Projection = body
	return j, err
}

// CommitStage publishes one complete projection against the caller's last
// observed revision. A stale writer must reread before attempting a merge.
func (s *Store) CommitStage(ctx context.Context, owner, jobID string, expected int64, projection json.RawMessage) (int64, error) {
	if expected < 0 || !json.Valid(projection) {
		return 0, ErrInvalid
	}
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var analysisID string
	var revision int64
	var done bool
	err = tx.QueryRowContext(ctx, `SELECT a.id,a.revision,j.revision IS NOT NULL
 FROM analyses a JOIN analysis_jobs j ON j.analysis_id=a.id JOIN works w ON w.id=a.work_id
 WHERE j.id=? AND a.owner=? AND w.erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')`, jobID, owner).Scan(&analysisID, &revision, &done)
	if err != nil {
		return 0, err
	}
	if done || expected != revision {
		return 0, ErrConflict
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

func (s *Store) Snapshot(ctx context.Context, owner, key string) (Snapshot, error) {
	// A single SELECT pins the revision and all its stages to the same read.
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT a.work_id,a.revision,j.id,j.stage,j.revision,j.projection
 FROM analyses a JOIN works w ON w.id=a.work_id
 LEFT JOIN analysis_jobs j ON j.analysis_id=a.id AND j.revision IS NOT NULL
 WHERE a.id=? AND a.owner=? AND w.erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')
 ORDER BY j.revision`, key, owner)
	if err != nil {
		return Snapshot{}, err
	}
	defer rows.Close()
	var snap Snapshot
	for rows.Next() {
		var jobID, stage sql.NullString
		var revision sql.NullInt64
		var body []byte
		if err := rows.Scan(&snap.WorkID, &snap.Revision, &jobID, &stage, &revision, &body); err != nil {
			return Snapshot{}, err
		}
		snap.ID = key
		if jobID.Valid {
			snap.Stages = append(snap.Stages, Job{ID: jobID.String, AnalysisID: key, Stage: stage.String, Revision: revision.Int64, Projection: body})
		}
	}
	if err := rows.Err(); err != nil {
		return Snapshot{}, err
	}
	if snap.ID == "" {
		return Snapshot{}, ErrNotFound
	}
	return snap, nil
}
