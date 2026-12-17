package store

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/nrynss/keel/sqlite"
)

// The illustrations migration was renumbered from 0017 to 0018 because
// 0017_question_parts shipped first and Keel's ledger is keyed by filename. A
// database recorded before the rename has 0017_question_parts applied and no
// illustrations table; opening it with the current schema must apply 0018
// rather than skip it as an already-applied 0017.
func TestMigration0018IllustrationsUpgrade(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	dir := filepath.Join(root, "sagabreaker")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	kdb, err := sqlite.Open(ctx, sqlite.Config{Path: filepath.Join(dir, "sagabreaker.db")})
	check(t, err)

	schema, err := fs.Sub(migrations, "migrations")
	check(t, err)
	entries, err := fs.ReadDir(schema, ".")
	check(t, err)
	before := fstest.MapFS{}
	for _, e := range entries {
		if e.Name() == "0018_illustrations.sql" {
			continue
		}
		b, err := fs.ReadFile(schema, e.Name())
		check(t, err)
		before[e.Name()] = &fstest.MapFile{Data: b}
	}
	check(t, sqlite.Migrate(ctx, kdb, "sagabreaker", before))
	var n int
	check(t, kdb.Reader().QueryRow(`SELECT COUNT(*) FROM sagabreaker_schema_migrations
 WHERE filename='0017_question_parts.sql'`).Scan(&n))
	if n != 1 {
		t.Fatalf("0017_question_parts recorded %d times", n)
	}
	check(t, kdb.Close())

	s := library(t, root)
	check(t, s.db.Reader().QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='illustrations'`).Scan(&n))
	if n != 1 {
		t.Fatalf("illustrations tables after upgrade = %d", n)
	}
	check(t, s.db.Reader().QueryRow(`SELECT COUNT(*) FROM sagabreaker_schema_migrations
 WHERE filename='0018_illustrations.sql'`).Scan(&n))
	if n != 1 {
		t.Fatalf("0018_illustrations recorded %d times", n)
	}
}
