// Package store owns the private library, reading sessions and analysis history.
// Owner arguments must come from the authenticated caller, never request data.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/nrynss/keel/mediastore"
	mediasql "github.com/nrynss/keel/mediastore/sqlitestore"
	"github.com/nrynss/keel/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

var (
	// Missing and inaccessible records are indistinguishable.
	ErrNotFound = sql.ErrNoRows
	ErrInvalid  = errors.New("invalid library input")
	ErrConflict = errors.New("analysis revision conflict")
)

type Store struct {
	db    *sqlite.DB
	media *mediastore.Store
}

func Open(ctx context.Context, dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, ErrInvalid
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	db, err := sqlite.Open(ctx, sqlite.Config{Path: filepath.Join(dir, "sagabreaker.db")})
	if err != nil {
		return nil, err
	}
	s, err := initialize(ctx, db, dir)
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return s, nil
}

func initialize(ctx context.Context, db *sqlite.DB, dir string) (*Store, error) {
	index, err := mediasql.Open(ctx, mediasql.Config{DB: db})
	if err != nil {
		return nil, err
	}
	media, err := mediastore.Open(ctx, mediastore.Config{
		Dir: filepath.Join(dir, "originals"), Index: index, ContentTypes: []string{"text/plain"},
	})
	if err != nil {
		return nil, err
	}
	schema, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return nil, err
	}
	if err := sqlite.Migrate(ctx, db, "sagabreaker", schema); err != nil {
		return nil, err
	}
	return &Store{db: db, media: media}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// insertOwned turns a denied INSERT ... SELECT into the same result as a
// missing parent. The check and write happen in a single SQLite statement.
func (s *Store) insertOwned(ctx context.Context, q string, args ...any) error {
	result, err := s.db.Writer().ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}
