package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/nrynss/keel/id"
)

// ReadingScope is issued by the store for one authenticated reading session.
// Through is an inclusive chapter ordinal. Zero names the whole work.
// Revision advances on every change, even a return to a previous limit.
type ReadingScope struct {
	Owner                   string `json:"-"`
	ID, WorkID, EditionHash string
	Through                 int
	Revision                int64
}

// CacheKey namespaces derived data and history, including drafts in flight.
// Callers still key individual requests by their task, model and input.
func (v ReadingScope) CacheKey() string {
	raw := fmt.Sprintf("scope-v1:%q:%q:%q:%q:%d:%d", v.Owner, v.ID, v.WorkID, v.EditionHash, v.Through, v.Revision)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))
}

type Session struct {
	ReadingScope
	Messages []Message
}
type Message struct{ Role, Body string }

var ErrStaleScope = errors.New("reading scope changed")

func (s *Store) CreateSession(ctx context.Context, owner, workID string) (string, error) {
	if strings.TrimSpace(owner) == "" {
		return "", ErrInvalid
	}
	key, err := id.New()
	if err != nil {
		return "", err
	}
	err = s.insertOwned(ctx, `INSERT INTO reading_sessions(id,work_id,owner)
 SELECT ?,id,? FROM works WHERE id=? AND (owner=? OR public=1) AND erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=? AND eo.work_id=works.id AND eo.state<>'done')`, key, owner, workID, owner, owner)
	if err != nil {
		return "", err
	}
	return key, nil
}

const currentScope = `SELECT s.owner,s.id,s.work_id,w.edition_hash,s.through_chapter,s.scope_revision
 FROM reading_sessions s JOIN works w ON w.id=s.work_id
 WHERE s.owner=? AND s.id=? AND (w.owner=s.owner OR w.public=1) AND w.erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=s.owner AND eo.work_id=s.work_id AND eo.state<>'done')`

func scanScope(row *sql.Row) (ReadingScope, error) {
	var v ReadingScope
	err := row.Scan(&v.Owner, &v.ID, &v.WorkID, &v.EditionHash, &v.Through, &v.Revision)
	return v, err
}

func (s *Store) Scope(ctx context.Context, owner, key string) (ReadingScope, error) {
	return scanScope(s.db.Reader().QueryRowContext(ctx, currentScope, owner, key))
}

// ChangeLimit compares the submitted revision under SQLite's write lock.
// Reader.SetLimit also cancels local requests and is the entry point for UI changes.
func (s *Store) ChangeLimit(ctx context.Context, owner, key string, revision int64, through int) (ReadingScope, error) {
	v, err := s.changeLimit(ctx, owner, key, revision, through)
	if errors.Is(err, ErrInvalid) && through > 0 {
		// An index written before the parser knew this layout holds one
		// uncertain chapter. Upgrade it once and retry; any other
		// refusal (or a work that stays as it is) keeps its answer.
		if cur, serr := s.Scope(ctx, owner, key); serr == nil {
			if res, uerr := s.UpgradeFallbackIndex(ctx, cur.WorkID); uerr == nil && res == IndexUpgraded {
				return s.changeLimit(ctx, owner, key, revision, through)
			}
		}
	}
	return v, err
}

func (s *Store) changeLimit(ctx context.Context, owner, key string, revision int64, through int) (ReadingScope, error) {
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return ReadingScope{}, err
	}
	defer tx.Rollback()
	v, err := scanScope(tx.QueryRowContext(ctx, currentScope, owner, key))
	if err != nil {
		return ReadingScope{}, err
	}
	if v.Revision != revision {
		return ReadingScope{}, ErrStaleScope
	}
	if through < 0 {
		return ReadingScope{}, ErrInvalid
	}
	if through == v.Through {
		return v, nil
	}
	if through > 0 {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chapters WHERE work_id=? AND ordinal=? AND uncertain=0)`, v.WorkID, through).Scan(&exists); err != nil {
			return ReadingScope{}, err
		}
		if !exists {
			return ReadingScope{}, ErrInvalid
		}
	}
	v.Through = through
	v.Revision++
	if _, err = tx.ExecContext(ctx, `UPDATE reading_sessions SET through_chapter=?,scope_revision=? WHERE id=?`, through, v.Revision, key); err != nil {
		return ReadingScope{}, err
	}
	if err := tx.Commit(); err != nil {
		return ReadingScope{}, err
	}
	return v, nil
}

// AppendMessage supports only the initial unscoped session. Once a reader
// changes limits, a message must carry its original scope to prevent replay.
func (s *Store) AppendMessage(ctx context.Context, owner, sessionID string, m Message) error {
	v, err := s.Scope(ctx, owner, sessionID)
	if err != nil {
		return err
	}
	if v.Revision != 1 || v.Through != 0 {
		return ErrStaleScope
	}
	return s.AppendScopedMessage(ctx, v, m)
}

// AppendScopedMessage checks the generation in the very same statement that
// publishes a response. A late worker cannot write into a newer view.
func (s *Store) AppendScopedMessage(ctx context.Context, v ReadingScope, m Message) error {
	if (m.Role != "user" && m.Role != "assistant") || strings.TrimSpace(m.Body) == "" {
		return ErrInvalid
	}
	err := s.insertOwned(ctx, `INSERT INTO messages(session_id,scope_revision,role,body)
 SELECT s.id,s.scope_revision,?,? FROM reading_sessions s JOIN works w ON w.id=s.work_id
 WHERE s.owner=? AND s.id=? AND s.work_id=? AND w.edition_hash=?
 AND s.through_chapter=? AND s.scope_revision=? AND (w.owner=s.owner OR w.public=1) AND w.erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=s.owner AND eo.work_id=s.work_id AND eo.state<>'done')`,
		m.Role, m.Body, v.Owner, v.ID, v.WorkID, v.EditionHash, v.Through, v.Revision)
	if errors.Is(err, ErrNotFound) {
		return ErrStaleScope
	}
	return err
}

// Session reads the revision and its conversation in one SQLite snapshot.
func (s *Store) Session(ctx context.Context, owner, key string) (Session, error) {
	tx, err := s.db.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Session{}, err
	}
	defer tx.Rollback()
	v, err := scanScope(tx.QueryRowContext(ctx, currentScope, owner, key))
	if err != nil {
		return Session{}, err
	}
	out := Session{ReadingScope: v}
	rows, err := tx.QueryContext(ctx, `SELECT role,body FROM messages WHERE session_id=? AND scope_revision=? ORDER BY seq`, key, v.Revision)
	if err != nil {
		return Session{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.Role, &m.Body); err != nil {
			return Session{}, err
		}
		out.Messages = append(out.Messages, m)
	}
	if err := rows.Err(); err != nil {
		return Session{}, err
	}
	return out, nil
}
