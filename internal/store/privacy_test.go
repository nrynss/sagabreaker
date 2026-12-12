package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStorageInSharedReadableRoot(t *testing.T) {
	root := t.TempDir()
	check(t, os.Chmod(root, 0755))
	s := library(t, root)
	_, err := s.CreateWork(t.Context(), "owner", "Private book", []byte("secret"))
	check(t, err)

	info, err := os.Stat(root)
	check(t, err)
	if info.Mode().Perm() != 0755 {
		t.Fatal("configured directory permissions changed")
	}
	files, err := os.ReadDir(root)
	check(t, err)
	if len(files) != 1 || files[0].Name() != "sagabreaker" {
		t.Fatalf("unexpected files outside private directory: %v", files)
	}
	dir := filepath.Join(root, "sagabreaker")
	info, err = os.Lstat(dir)
	check(t, err)
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatalf("private directory mode %v", info.Mode())
	}
	for _, name := range []string{"sagabreaker.db", "originals"} {
		_, err := os.Stat(filepath.Join(dir, name))
		check(t, err)
	}
}

func TestRefuseUnsafeOrLegacyStorage(t *testing.T) {
	for _, kind := range []string{"symlink", "readable", "legacy", "writable root"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "sagabreaker")
			switch kind {
			case "symlink":
				check(t, os.Symlink(t.TempDir(), dir))
			case "readable":
				check(t, os.Mkdir(dir, 0700))
				check(t, os.Chmod(dir, 0755))
			case "legacy":
				check(t, os.WriteFile(filepath.Join(root, "sagabreaker.db"), nil, 0600))
			case "writable root":
				check(t, os.Chmod(root, 0777))
			}
			if s, err := Open(t.Context(), root); err == nil {
				s.Close()
				t.Fatal("opened unsafe or legacy library")
			}
			if _, err := os.Stat(filepath.Join(dir, "sagabreaker.db")); !os.IsNotExist(err) {
				t.Fatalf("unexpected database: %v", err)
			}
		})
	}
}
