package store

import (
	"context"
	"strings"

	"github.com/nrynss/keel/id"
)

type Session struct {
	ID, WorkID string
	Messages   []Message
}
type Message struct{ Role, Body string }

func (s *Store) CreateSession(ctx context.Context, owner, workID string) (string, error) {
	if strings.TrimSpace(owner) == "" {
		return "", ErrInvalid
	}
	key, err := id.New()
	if err != nil {
		return "", err
	}
	err = s.insertOwned(ctx, `INSERT INTO reading_sessions(id,work_id,owner)
 SELECT ?,id,? FROM works WHERE id=? AND (owner=? OR public=1)`, key, owner, workID, owner)
	if err != nil {
		return "", err
	}
	return key, nil
}

func (s *Store) AppendMessage(ctx context.Context, owner, sessionID string, m Message) error {
	if (m.Role != "user" && m.Role != "assistant") || strings.TrimSpace(m.Body) == "" {
		return ErrInvalid
	}
	return s.insertOwned(ctx, `INSERT INTO messages(session_id,role,body)
 SELECT id,?,? FROM reading_sessions WHERE id=? AND owner=?`, m.Role, m.Body, sessionID, owner)
}

func (s *Store) Session(ctx context.Context, owner, key string) (Session, error) {
	var out Session
	err := s.db.Reader().QueryRowContext(ctx, `SELECT id,work_id FROM reading_sessions
 WHERE id=? AND owner=?`, key, owner).Scan(&out.ID, &out.WorkID)
	if err != nil {
		return Session{}, err
	}
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT role,body FROM messages
 WHERE session_id=? ORDER BY seq`, key)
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
	return out, rows.Err()
}
