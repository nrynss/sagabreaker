package httpapi

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/nrynss/sagabreaker/internal/store"
)

func TestFullQueuePreservesIdempotency(t *testing.T) {
	ctx := t.Context()
	db, _ := setup(t)
	api, err := RegisterReader(http.NewServeMux(), db, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	w, err := db.CreateWork(ctx, "alice", "book", []byte("Chapter I\nHere."))
	if err != nil {
		t.Fatal(err)
	}
	session, err := db.CreateSession(ctx, "alice", w.ID)
	if err != nil {
		t.Fatal(err)
	}
	in := store.QuestionInput{WorkID: w.ID, SessionID: session, ScopeRevision: 1, Question: "Where?"}
	original, _, err := db.CreateQuestion(ctx, "alice", "original", in)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 24 {
		_, cancel := context.WithCancel(ctx)
		defer cancel()
		api.running[string(rune('a'+i))] = cancel
	}
	if q, err := api.submit(ctx, "alice", "original", in); err != nil || q.ID != original.ID {
		t.Fatal(q, err)
	}
	if _, err := api.submit(ctx, "other", "original", in); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := api.submit(ctx, "alice", "new", in); !errors.Is(err, errBusy) {
		t.Fatal(err)
	}
	if _, created, err := db.CreateQuestion(ctx, "alice", "new", in); err != nil || !created {
		t.Fatal("busy submission persisted", err)
	}
	in.Question = "Different"
	if _, err := api.submit(ctx, "alice", "original", in); !errors.Is(err, store.ErrQuestionConflict) {
		t.Fatal(err)
	}
	in.ScopeRevision++
	if _, err := api.submit(ctx, "alice", "original", in); !errors.Is(err, store.ErrStaleScope) {
		t.Fatal(err)
	}
}
