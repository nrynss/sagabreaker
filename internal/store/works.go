package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/nrynss/keel/id"
	"github.com/nrynss/keel/mediastore"
	"github.com/nrynss/sagabreaker/internal/ingest/epub"
)

type Work struct {
	ID, Title, EditionHash string
	SizeBytes              int
	Public                 bool
}

// CreateWork is the upload path. Its original and metadata are private.
func (s *Store) CreateWork(ctx context.Context, owner, title string, source []byte) (Work, error) {
	return s.createWork(ctx, owner, title, source, false, nil)
}

// CreatePublicEdition is for trusted corpus import after rights verification.
// It never changes the visibility of an existing work or any reader's data.
func (s *Store) CreatePublicEdition(ctx context.Context, owner, title string, source []byte) (Work, error) {
	return s.createWork(ctx, owner, title, source, true, nil)
}

// PublishWork marks one of the caller's own works public (T9.2,
// operator publish). The caller passes its account id (resolved
// server-side from the account session by the HTTP layer); the work
// must be owned by exactly that id — an anonymous-owned work does
// not qualify until sign-in migration has moved it to the account.
// It reports whether the work was already public, so a repeat publish
// is idempotent. A missing work, a foreign work and an erasing/erased
// work are all ErrNotFound, indistinguishable to callers. Publishing
// changes only works.public: it does not share the owner's analyses
// or sessions — other readers provision their own on the now-public
// work (T8.2), and the owner's later erasure takes the existing
// public-reader footprint path (works row and blob preserved).
func (s *Store) PublishWork(ctx context.Context, accountID, workID string) (alreadyPublic bool, err error) {
	if strings.TrimSpace(accountID) == "" || strings.TrimSpace(workID) == "" {
		return false, ErrInvalid
	}
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var owner string
	var public, erasing int
	err = tx.QueryRowContext(ctx, `SELECT owner,public,erasing FROM works WHERE id=?`, workID).
		Scan(&owner, &public, &erasing)
	if err != nil {
		return false, err
	}
	if owner != accountID {
		return false, ErrNotFound
	}
	if erasing != 0 {
		return false, errErased()
	}
	var erasingForOwner bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM erase_operations
		WHERE owner=? AND work_id=? AND state<>'done')`, accountID, workID).Scan(&erasingForOwner); err != nil {
		return false, err
	}
	if erasingForOwner {
		return false, errErased()
	}
	if public != 0 {
		return true, nil
	}
	res, err := tx.ExecContext(ctx, `UPDATE works SET public=1
		WHERE id=? AND owner=? AND erasing=0`, workID, accountID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return false, nil
}

// ImportWork owns a new private upload until finish hands it to the reader.
// If indexing, opening the session or delivery fails, remove only this new
// work and its dependents. Existing works never take this path.
func (s *Store) ImportWork(ctx context.Context, owner, title string, source []byte, finish func(Work) error) error {
	if finish == nil {
		return ErrInvalid
	}
	_, err := s.createWork(ctx, owner, title, source, false, finish)
	return err
}

func (s *Store) createWork(ctx context.Context, owner, title string, source []byte, public bool, finish func(Work) error) (Work, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(title) == "" || len(source) == 0 {
		return Work{}, ErrInvalid
	}
	key, err := id.New()
	if err != nil {
		return Work{}, err
	}
	w := Work{ID: key, Title: title, EditionHash: fmt.Sprintf("%x", sha256.Sum256(source)), SizeBytes: len(source), Public: public}
	contentType := "text/plain"
	if epub.IsEPUB(source) {
		contentType = "application/epub+zip"
	}
	// Even public editions use private blobs. Only a work lookup grants access.
	blob, err := s.media.Persist(ctx, bytes.NewReader(source), mediastore.Put{
		Owner: owner, Group: key, ContentType: contentType, Visibility: mediastore.Private,
	})
	if err != nil {
		return Work{}, err
	}
	_, err = s.db.Writer().ExecContext(ctx, `INSERT INTO works
 (id,owner,title,edition_hash,size_bytes,original_id,public) VALUES(?,?,?,?,?,?,?)`,
		key, owner, title, w.EditionHash, w.SizeBytes, blob, public)
	if err == nil && finish != nil {
		err = finish(w)
	}
	if err != nil {
		// A canceled request cannot cancel compensation. Check both IDs in
		// case the insert raced cancellation or hit a key conflict.
		cleanup := context.WithoutCancel(ctx)
		_, removeErr := s.db.Writer().ExecContext(cleanup, "DELETE FROM works WHERE id=? AND original_id=? AND owner=?", key, blob, owner)
		if removeErr != nil {
			return Work{}, errors.Join(err, removeErr)
		}
		return Work{}, errors.Join(err, s.media.DeleteIfPresent(cleanup, blob))
	}
	return w, nil
}

// PublicEditionByHash returns the public work (and its owner) whose
// edition_hash matches, for corpus import adoption after a ledger
// loss (T6.3 remediation): re-importing a verified edition must
// reuse the existing public copy instead of minting a duplicate.
// Private works never match. ErrNotFound when no live public
// edition carries the hash.
func (s *Store) PublicEditionByHash(ctx context.Context, editionHash string) (Work, string, error) {
	var w Work
	var owner string
	err := s.db.Reader().QueryRowContext(ctx, `SELECT id,title,edition_hash,size_bytes,public,owner FROM works
	WHERE public=1 AND edition_hash=? AND erasing=0
	AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.work_id=works.id AND eo.state<>'done')
	ORDER BY id LIMIT 1`, editionHash).Scan(&w.ID, &w.Title, &w.EditionHash, &w.SizeBytes, &w.Public, &owner)
	return w, owner, err
}

// PublicWork is one row of the public library shelf (T9.3): a live
// public edition's id/title/size plus its indexed chapter count.
type PublicWork struct {
	ID           string
	Title        string
	EditionHash  string
	SizeBytes    int
	ChapterCount int
}

// ListPublicWorks returns every non-erasing public edition ordered by
// title (then id), with its chapter count from the chapters table.
// Only the edition's own erasing flag excludes it: another reader's
// in-progress footprint erasure (an erase_operations row for their
// owner) never hides a public edition from the anonymous shelf —
// matching Work's visibility for a caller with no footprint here.
// Private works never appear. No owner is required: the shelf is
// public catalogue data.
func (s *Store) ListPublicWorks(ctx context.Context) ([]PublicWork, error) {
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT w.id,w.title,w.edition_hash,w.size_bytes,
	(SELECT COUNT(*) FROM chapters c WHERE c.work_id=w.id)
	FROM works w WHERE w.public=1 AND w.erasing=0
	ORDER BY w.title,w.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PublicWork
	for rows.Next() {
		var w PublicWork
		if err := rows.Scan(&w.ID, &w.Title, &w.EditionHash, &w.SizeBytes, &w.ChapterCount); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if out == nil {
		out = []PublicWork{}
	}
	return out, nil
}

// WorkVisibility is the gate-facing visibility of one work: who owns
// it and whether it is a public edition. It performs no identity
// minting and no scope resolution — the HTTP gate layer peeks the
// caller's cookies separately (T9.4 final authorization policy).
type WorkVisibility struct {
	Owner  string
	Public bool
}

// WorkVisibility returns the visibility of workID, or ErrNotFound /
// sql.ErrNoRows when no such (non-erasing) work exists.
func (s *Store) WorkVisibility(ctx context.Context, workID string) (WorkVisibility, error) {
	var vis WorkVisibility
	var public int
	err := s.db.Reader().QueryRowContext(ctx, `SELECT owner, public FROM works
	WHERE id=? AND erasing=0`, workID).Scan(&vis.Owner, &public)
	if err != nil {
		return WorkVisibility{}, err
	}
	vis.Public = public != 0
	return vis, nil
}

func (s *Store) Work(ctx context.Context, owner, key string) (Work, error) {
	var w Work
	err := s.db.Reader().QueryRowContext(ctx, `SELECT id,title,edition_hash,size_bytes,public FROM works
 WHERE id=? AND (owner=? OR public=1) AND erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=? AND eo.work_id=works.id AND eo.state<>'done')`, key, owner, owner).Scan(&w.ID, &w.Title, &w.EditionHash, &w.SizeBytes, &w.Public)
	return w, err
}

func (s *Store) Original(ctx context.Context, owner, key string) ([]byte, error) {
	var blob, author string
	var size int
	err := s.db.Reader().QueryRowContext(ctx, `SELECT original_id,owner,size_bytes FROM works
 WHERE id=? AND (owner=? OR public=1) AND erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=? AND eo.work_id=works.id AND eo.state<>'done')`, key, owner, owner).Scan(&blob, &author, &size)
	if err != nil {
		return nil, err
	}
	r, meta, err := s.media.Open(ctx, blob)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if meta.Owner != author || meta.Group != key {
		return nil, ErrNotFound
	}
	var out bytes.Buffer
	out.Grow(size + bytes.MinRead) // A long book is read without regrowing.
	_, err = out.ReadFrom(r)
	return out.Bytes(), err
}
