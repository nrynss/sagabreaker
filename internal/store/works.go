package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/nrynss/keel/id"
	"github.com/nrynss/keel/mediastore"
)

type Work struct {
	ID, Title, EditionHash string
	SizeBytes              int
	Public                 bool
}

// CreateWork is the upload path. Its original and metadata are private.
func (s *Store) CreateWork(ctx context.Context, owner, title string, source []byte) (Work, error) {
	return s.createWork(ctx, owner, title, source, false)
}

// CreatePublicEdition is for trusted corpus import after rights verification.
// It never changes the visibility of an existing work or any reader's data.
func (s *Store) CreatePublicEdition(ctx context.Context, owner, title string, source []byte) (Work, error) {
	return s.createWork(ctx, owner, title, source, true)
}

func (s *Store) createWork(ctx context.Context, owner, title string, source []byte, public bool) (Work, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(title) == "" || len(source) == 0 {
		return Work{}, ErrInvalid
	}
	key, err := id.New()
	if err != nil {
		return Work{}, err
	}
	w := Work{ID: key, Title: title, EditionHash: fmt.Sprintf("%x", sha256.Sum256(source)), SizeBytes: len(source), Public: public}
	// Even public editions use private blobs. Only a work lookup grants access.
	blob, err := s.media.Persist(ctx, bytes.NewReader(source), mediastore.Put{
		Owner: owner, Group: key, ContentType: "text/plain", Visibility: mediastore.Private,
	})
	if err != nil {
		return Work{}, err
	}
	_, err = s.db.Writer().ExecContext(ctx, `INSERT INTO works
 (id,owner,title,edition_hash,size_bytes,original_id,public) VALUES(?,?,?,?,?,?,?)`,
		key, owner, title, w.EditionHash, w.SizeBytes, blob, public)
	if err != nil {
		// The FK prevents deletion of a referenced blob if a commit raced cancellation.
		return Work{}, errors.Join(err, s.media.DeleteIfPresent(context.WithoutCancel(ctx), blob))
	}
	return w, nil
}

func (s *Store) Work(ctx context.Context, owner, key string) (Work, error) {
	var w Work
	err := s.db.Reader().QueryRowContext(ctx, `SELECT id,title,edition_hash,size_bytes,public FROM works
 WHERE id=? AND (owner=? OR public=1)`, key, owner).Scan(&w.ID, &w.Title, &w.EditionHash, &w.SizeBytes, &w.Public)
	return w, err
}

func (s *Store) Original(ctx context.Context, owner, key string) ([]byte, error) {
	var blob, author string
	err := s.db.Reader().QueryRowContext(ctx, `SELECT original_id,owner FROM works
 WHERE id=? AND (owner=? OR public=1)`, key, owner).Scan(&blob, &author)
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
	return io.ReadAll(r)
}
