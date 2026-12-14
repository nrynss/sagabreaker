// Package store owns the private library, reading sessions and analysis history.
// Owner arguments must come from the authenticated caller, never request data.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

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
	kept  documentCache
	db    *sqlite.DB
	media *mediastore.Store
	// eraseBlobHook, when set, runs before a blob deletion during
	// erasure and may refuse it. Test seam only (nil in production):
	// it lets a test prove a failed blob delete is retried on resume.
	eraseBlobHook func(ctx context.Context, blobID string) error
	// upgraded remembers works whose stored index was already checked
	// against the current parser (see UpgradeFallbackIndex).
	upgraded sync.Map
}

// privateDir protects SQLite (including its sidecars) and media together,
// regardless of the process umask. Never chmod a caller's configured root.
func privateDir(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", ErrInvalid
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", err
	}
	if info.Mode().Perm()&0022 != 0 {
		return "", fmt.Errorf("data root %q must not be writable by group or others", root)
	}

	dir := filepath.Join(root, "sagabreaker")
	// Never create a second library beside an existing flat installation.
	if _, err := os.Lstat(filepath.Join(root, "sagabreaker.db")); err == nil {
		return "", fmt.Errorf("legacy database in %q: stop the service and move sagabreaker.db, its sidecars and originals into %q (mode 0700)", root, dir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	info, err = os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		return "", fmt.Errorf("expected a private directory (mode 0700, no symlink) at %q", dir)
	}
	return dir, nil
}

func Open(ctx context.Context, root string) (*Store, error) {
	dir, err := privateDir(root)
	if err != nil {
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
		Dir: filepath.Join(dir, "originals"), Index: index,
		ContentTypes: []string{"text/plain", "application/epub+zip"},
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
