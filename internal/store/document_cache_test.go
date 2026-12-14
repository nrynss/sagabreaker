package store

import (
	"errors"
	"strings"
	"testing"
)

func TestLongBookIsKeptUntilErased(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	text := "Chapter 1. One\n\n" + strings.Repeat("A line of story.\n", keepDocumentBytes/16)
	w, err := db.CreateWork(ctx, "owner", "Long", []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	first, err := db.Document(ctx, "owner", w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(db.kept.docs) != 1 {
		t.Fatal("long book not kept")
	}
	// Callers may change their own chapter list.
	first.Chapters[0].Title = "changed"
	again, err := db.Document(ctx, "owner", w.ID)
	if err != nil || again.Chapters[0].Title != "Chapter 1. One" {
		t.Fatalf("%v %+v", err, again)
	}
	if _, err := db.Document(ctx, "someone else", w.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("kept book shown to another reader: %v", err)
	}
	if _, err := db.BeginErase(ctx, "owner", w.ID); err != nil {
		t.Fatal(err)
	}
	if len(db.kept.docs) != 0 {
		t.Fatal("erased book still in memory")
	}
	if _, err := db.Document(ctx, "owner", w.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("erased book: %v", err)
	}
}
