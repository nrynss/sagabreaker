package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/nrynss/keel/id"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
)

var ErrQuestionConflict = errors.New("question key, state or revision conflict")

type QuestionInput struct {
	WorkID        string        `json:"work_id"`
	SessionID     string        `json:"session_id"`
	ScopeRevision int64         `json:"scope_revision"`
	Question      string        `json:"question"`
	Chapter       int           `json:"chapter,omitempty"`
	Selection     *ingest.Range `json:"selection,omitempty"`
}

type Question struct {
	ID          string            `json:"id"`
	Input       QuestionInput     `json:"input"`
	Revision    int64             `json:"revision"`
	State       string            `json:"state"`
	Answer      string            `json:"answer"`
	Citations   []evidence.Result `json:"citations,omitempty"`
	Suggestions []string          `json:"suggestions,omitempty"`
	// Reason is set only on a failed question whose cause is safe to show.
	// "too_long" means the request was refused as too large (the local
	// estimate or an HTTP 413), which usually means the book does not fit
	// Savant's window. It is additive: other failures leave it empty.
	Reason string `json:"reason,omitempty"`
	// Reading is set when the text needed several calls.
	Reading *Reading `json:"reading,omitempty"`
}

// Reading says how a long text was read. Missing lists the chapters of parts
// that could not be read: the answer does not cover them.
type Reading struct {
	Parts   int           `json:"parts"`
	Missing []ChapterSpan `json:"missing,omitempty"`
}

// ChapterSpan is an inclusive range of chapter numbers.
type ChapterSpan struct {
	From int `json:"from"`
	To   int `json:"to"`
}

type QuestionDelta struct {
	Revision    int64             `json:"revision"`
	Kind        string            `json:"kind"`
	Text        string            `json:"text,omitempty"`
	Citations   []evidence.Result `json:"citations,omitempty"`
	Suggestions []string          `json:"suggestions,omitempty"`
	Reason      string            `json:"reason,omitempty"`
	Reading     *Reading          `json:"reading,omitempty"`
}

// CreateQuestion binds the key to the entire request, including the scope.
// The same key can never start a second generation after a limit change.
func (s *Store) CreateQuestion(ctx context.Context, owner, key string, in QuestionInput) (Question, bool, error) {
	return s.questionByKey(ctx, owner, key, in, true)
}

// LookupQuestion applies the same ownership, revision and payload checks as
// creation without inserting a row when no worker is available.
func (s *Store) LookupQuestion(ctx context.Context, owner, key string, in QuestionInput) (Question, error) {
	q, _, err := s.questionByKey(ctx, owner, key, in, false)
	return q, err
}

func (s *Store) questionByKey(ctx context.Context, owner, key string, in QuestionInput, create bool) (Question, bool, error) {
	if strings.TrimSpace(key) == "" || len(key) > 256 || !utf8.ValidString(key) || strings.TrimSpace(in.Question) == "" || len(in.Question) > 4096 || !utf8.ValidString(in.Question) || in.Chapter < 0 {
		return Question{}, false, ErrInvalid
	}
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return Question{}, false, err
	}
	defer tx.Rollback()
	scope, err := scanScope(tx.QueryRowContext(ctx, currentScope, owner, in.SessionID))
	if err != nil {
		return Question{}, false, err
	}
	if scope.WorkID != in.WorkID {
		return Question{}, false, ErrNotFound
	}
	if scope.Revision != in.ScopeRevision {
		return Question{}, false, ErrStaleScope
	}
	input, err := json.Marshal(in)
	if err != nil {
		return Question{}, false, err
	}
	var existing, snapshot string
	err = tx.QueryRowContext(ctx, "SELECT input,snapshot FROM questions WHERE owner=? AND request_key=?", owner, key).Scan(&existing, &snapshot)
	if err == nil {
		if existing != string(input) {
			return Question{}, false, ErrQuestionConflict
		}
		var q Question
		err = json.Unmarshal([]byte(snapshot), &q)
		return q, false, err
	}
	if !errors.Is(err, ErrNotFound) {
		return Question{}, false, err
	}
	if !create {
		return Question{}, false, nil
	}
	ref, err := id.New()
	if err != nil {
		return Question{}, false, err
	}
	q := Question{ID: ref, Input: in, State: "queued", Revision: 1}
	data, err := json.Marshal(q)
	if err != nil {
		return Question{}, false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO questions(id,owner,request_key,session_id,scope_revision,input,revision,snapshot)
 VALUES(?,?,?,?,?,?,1,?)`, ref, owner, key, scope.ID, scope.Revision, string(input), string(data))
	if err != nil {
		return Question{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Question{}, false, err
	}
	return q, true, nil
}

const visibleQuestion = `SELECT q.snapshot FROM questions q
 JOIN reading_sessions s ON s.id=q.session_id AND s.owner=q.owner AND q.scope_revision=s.scope_revision
 JOIN works w ON w.id=s.work_id
 WHERE q.owner=? AND q.id=? AND (w.owner=s.owner OR w.public=1) AND w.erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=q.owner AND eo.work_id=w.id AND eo.state<>'done')`

func (s *Store) Question(ctx context.Context, owner, ref string) (Question, error) {
	var data string
	if err := s.db.Reader().QueryRowContext(ctx, visibleQuestion, owner, ref).Scan(&data); err != nil {
		return Question{}, err
	}
	var q Question
	err := json.Unmarshal([]byte(data), &q)
	return q, err
}

// AdvanceQuestion claims queued work and commits each visible revision before
// notification. The final conversation pair and answer commit together.
func (s *Store) AdvanceQuestion(ctx context.Context, owner, ref string, d QuestionDelta, raw []byte) error {
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var previous string
	if err := tx.QueryRowContext(ctx, visibleQuestion, owner, ref).Scan(&previous); err != nil {
		return err
	}
	var q Question
	if err := json.Unmarshal([]byte(previous), &q); err != nil {
		return err
	}
	if d.Revision != q.Revision+1 || !(q.State == "queued" && d.Kind == "running" || q.State == "running" && d.Kind != "running") {
		return ErrQuestionConflict
	}
	q.Revision = d.Revision
	switch d.Kind {
	case "running":
		q.State = "running"
	case "reading":
		if d.Reading == nil || d.Reading.Parts < 2 {
			return ErrInvalid
		}
		q.Reading = d.Reading
	case "text":
		q.Answer += d.Text
	case "citations":
		q.Citations = d.Citations
	case "failed":
		q.State = "failed"
		q.Answer = ""
		q.Citations = nil
		q.Reason = d.Reason
	case "complete":
		if q.Answer == "" {
			return ErrInvalid
		}
		q.State = "complete"
		q.Suggestions = d.Suggestions
		_, err = tx.ExecContext(ctx, `INSERT INTO messages(session_id,scope_revision,role,body)
 VALUES(?,?,'user',?),(?,?,'assistant',?)`, q.Input.SessionID, q.Input.ScopeRevision, q.Input.Question, q.Input.SessionID, q.Input.ScopeRevision, q.Answer)
		if err != nil {
			return err
		}
	default:
		return ErrInvalid
	}
	snapshot, err := json.Marshal(q)
	if err != nil {
		return err
	}
	delta, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO question_deltas(question_id,revision,delta) VALUES(?,?,?)`, ref, d.Revision, string(delta)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE questions SET snapshot=?,revision=?,raw_reply=coalesce(?,raw_reply) WHERE id=?`, string(snapshot), d.Revision, raw, ref); err != nil {
		return err
	}
	return tx.Commit()
}

// FailInterruptedQuestions runs before the single service owning this data
// directory accepts requests. A restart cannot prove whether an unfinished
// call was billed. Keep all reservations and keys, and never resubmit.
func (s *Store) FailInterruptedQuestions(ctx context.Context) error {
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO question_deltas(question_id,revision,delta)
 SELECT id, revision+1, json_object('revision',revision+1,'kind','failed')
 FROM questions WHERE json_extract(snapshot,'$.state') IN ('queued','running')`); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE questions SET revision=revision+1,
 snapshot=json_set(json_remove(snapshot,'$.citations','$.suggestions'),
 '$.revision',revision+1,'$.state','failed','$.answer','')
 WHERE json_extract(snapshot,'$.state') IN ('queued','running')`); err != nil {
		return err
	}
	// A hold belongs to a call that was never sent, so nothing can be owed.
	if _, err = tx.ExecContext(ctx, `UPDATE inference_charges SET actual=0
 WHERE actual IS NULL AND substr(ref,1,?)=?`, len(HoldPrefix), HoldPrefix); err != nil {
		return err
	}
	return tx.Commit()
}

// QuestionPart returns the saved reply for one part of a question.
func (s *Store) QuestionPart(ctx context.Context, scope ReadingScope, key string) (string, error) {
	var reply string
	err := s.db.Reader().QueryRowContext(ctx, `SELECT p.reply FROM question_parts p
 JOIN reading_sessions s ON s.id=p.session_id JOIN works w ON w.id=s.work_id
 WHERE p.session_id=? AND p.part_key=? AND s.owner=? AND w.erasing=0`, scope.ID, key, scope.Owner).Scan(&reply)
	return reply, err
}

// SaveQuestionPart keeps a usable reply while its scope is still current.
func (s *Store) SaveQuestionPart(ctx context.Context, scope ReadingScope, key, reply string) error {
	return s.insertOwned(ctx, `INSERT OR REPLACE INTO question_parts(session_id,part_key,reply)
 SELECT s.id,?,? FROM reading_sessions s JOIN works w ON w.id=s.work_id
 WHERE s.id=? AND s.owner=? AND s.scope_revision=? AND w.erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=s.owner AND eo.work_id=w.id AND eo.state<>'done')`,
		key, reply, scope.ID, scope.Owner, scope.Revision)
}
