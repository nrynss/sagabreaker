package store

import (
	"context"
	"strings"

	"github.com/nrynss/keel/id"
)

// A call without a reply is retained for reconciliation after interruption.
// A raw reply need not be valid JSON and is never a published projection.
type Call struct {
	ID, JobID, Model string
	Reply            []byte
}

func (s *Store) StartCall(ctx context.Context, owner, jobID, model string) (string, error) {
	if strings.TrimSpace(model) == "" {
		return "", ErrInvalid
	}
	key, err := id.New()
	if err != nil {
		return "", err
	}
	err = s.insertOwned(ctx, `INSERT INTO model_calls(id,job_id,model)
 SELECT ?,j.id,? FROM analysis_jobs j JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id
 WHERE j.id=? AND a.owner=? AND j.revision IS NULL AND w.erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')`, key, model, jobID, owner)
	if err != nil {
		return "", err
	}
	return key, nil
}

func (s *Store) SaveReply(ctx context.Context, owner, callID string, raw []byte) error {
	if len(raw) == 0 {
		return ErrInvalid
	}
	return s.insertOwned(ctx, `INSERT INTO raw_replies(call_id,body)
 SELECT c.id,? FROM model_calls c JOIN analysis_jobs j ON j.id=c.job_id
 JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id
 WHERE c.id=? AND a.owner=? AND w.erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')`, raw, callID, owner)
}

func (s *Store) Call(ctx context.Context, owner, key string) (Call, error) {
	var c Call
	err := s.db.Reader().QueryRowContext(ctx, `SELECT c.id,c.job_id,c.model,r.body
 FROM model_calls c JOIN analysis_jobs j ON j.id=c.job_id
 JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id LEFT JOIN raw_replies r ON r.call_id=c.id
 WHERE c.id=? AND a.owner=? AND w.erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')`, key, owner).Scan(&c.ID, &c.JobID, &c.Model, &c.Reply)
	return c, err
}
