package store

import (
	"context"
	"encoding/json"

	"github.com/nrynss/keel/id"
	"github.com/nrynss/sagabreaker/internal/evidence"
)

// VerifyEvidence records one verification attempt. The analysis determines
// the work, and the caller supplies the trusted reader limit separately from
// the model's candidate. Only a verified result gets a navigable ID.
func (s *Store) VerifyEvidence(ctx context.Context, owner, analysisID string, through int, c evidence.Candidate) (evidence.Result, error) {
	var workID string
	err := s.db.Reader().QueryRowContext(ctx, `SELECT work_id FROM analyses WHERE id=? AND owner=?`, analysisID, owner).Scan(&workID)
	if err != nil {
		return evidence.Result{}, err
	}
	doc, err := s.Document(ctx, owner, workID)
	if err != nil {
		return evidence.Result{}, err
	}
	result, err := evidence.Resolve(doc, through, c)
	if err != nil {
		return evidence.Result{}, err
	}
	key, err := id.New()
	if err != nil {
		return evidence.Result{}, err
	}
	var passage *string
	if result.Passage != nil {
		result.Passage.ID = key
		raw, err := json.Marshal(result.Passage)
		if err != nil {
			return evidence.Result{}, err
		}
		passage = new(string(raw))
	}
	err = s.insertOwned(ctx, `INSERT INTO evidence(id,analysis_id,through_chapter,status,passage)
 SELECT ?,id,?,?,? FROM analyses WHERE id=? AND owner=? AND work_id=?`,
		key, through, result.Status, passage, analysisID, owner, workID)
	if err != nil {
		return evidence.Result{}, err
	}
	return result, nil
}

// Evidence returns only an exact passage from the same analysis and reading
// limit at which it was verified. Public work access never grants this read.
func (s *Store) Evidence(ctx context.Context, owner, analysisID string, through int, key string) (evidence.Passage, error) {
	var data string
	err := s.db.Reader().QueryRowContext(ctx, `SELECT e.passage FROM evidence e
 JOIN analyses a ON a.id=e.analysis_id JOIN works w ON w.id=a.work_id
 WHERE a.owner=? AND a.id=? AND e.through_chapter=? AND e.id=? AND e.status='exact' AND w.erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')`,
		owner, analysisID, through, key).Scan(&data)
	if err != nil {
		return evidence.Passage{}, err
	}
	var p evidence.Passage
	if err := json.Unmarshal([]byte(data), &p); err != nil {
		return evidence.Passage{}, err
	}
	return p, nil
}

func (s *Store) EvidenceCounts(ctx context.Context, owner, analysisID string, through int) (evidence.Counts, error) {
	var c evidence.Counts
	err := s.db.Reader().QueryRowContext(ctx, `SELECT
 COUNT(*) FILTER (WHERE e.status='exact'),
 COUNT(*) FILTER (WHERE e.status='ambiguous'),
 COUNT(*) FILTER (WHERE e.status='rejected')
 FROM analyses a LEFT JOIN evidence e ON e.analysis_id=a.id AND e.through_chapter=?
 WHERE a.id=? AND a.owner=? GROUP BY a.id`, through, analysisID, owner).Scan(&c.Exact, &c.Ambiguous, &c.Rejected)
	return c, err
}
