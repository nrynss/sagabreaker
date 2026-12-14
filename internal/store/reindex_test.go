package store

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/nrynss/sagabreaker/corpus"
)

func bibleBytes(t *testing.T) []byte {
	t.Helper()
	books, err := corpus.Load(os.DirFS("../.."))
	check(t, err)
	return books["holy-bible"]
}

// seedOldIndex rewrites a work's stored index into the state a deployment
// before T9.13 left it in: one volume and one uncertain "Full text" chapter.
func seedOldIndex(t *testing.T, s *Store, w Work) {
	t.Helper()
	ctx := context.Background()
	d, err := s.IndexWork(ctx, ownerOf(t, s, w.ID), w.ID)
	check(t, err)
	for _, q := range []string{`DELETE FROM chapters WHERE work_id=?`, `DELETE FROM volumes WHERE work_id=?`} {
		_, err := s.db.Writer().ExecContext(ctx, q, w.ID)
		check(t, err)
	}
	v := d.Volumes[0]
	_, err = s.db.Writer().ExecContext(ctx, `INSERT INTO volumes(work_id,ordinal,title,start_byte,end_byte) VALUES(?,1,?,?,?)`, w.ID, v.Title, v.Start, v.End)
	check(t, err)
	_, err = s.db.Writer().ExecContext(ctx, `INSERT INTO chapters(work_id,ordinal,volume,title,start_byte,end_byte,uncertain) VALUES(?,1,1,'Full text',?,?,1)`, w.ID, v.Start, v.End)
	check(t, err)
	s.upgraded.Range(func(k, _ any) bool { s.upgraded.Delete(k); return true })
}

func ownerOf(t *testing.T, s *Store, id string) string {
	t.Helper()
	var o string
	check(t, s.db.Reader().QueryRow(`SELECT owner FROM works WHERE id=?`, id).Scan(&o))
	return o
}

func shelfCount(t *testing.T, s *Store, id string) int {
	t.Helper()
	works, err := s.ListPublicWorks(context.Background())
	check(t, err)
	for _, w := range works {
		if w.ID == id {
			return w.ChapterCount
		}
	}
	t.Fatal("work not on the shelf")
	return 0
}

func TestUpgradeFallbackIndexSweepAndOpen(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreatePublicEdition(ctx, "library", "The Bible", bibleBytes(t))
	check(t, err)
	seedOldIndex(t, s, w)
	if n := shelfCount(t, s, w.ID); n != 1 {
		t.Fatalf("seeded shelf count %d", n)
	}

	// An existing reader's session, with a message, made on the old index.
	sid, err := s.CreateSession(ctx, "reader", w.ID)
	check(t, err)
	check(t, s.AppendMessage(ctx, "reader", sid, Message{Role: "user", Body: "Who is Moses?"}))
	before, err := s.Scope(ctx, "reader", sid)
	check(t, err)

	// The startup sweep fixes the public shelf with no reader involved.
	up, kept, err := s.UpgradeFallbackIndexes(ctx)
	check(t, err)
	if up != 1 || len(kept) != 0 {
		t.Fatalf("upgraded %d kept %v", up, kept)
	}
	if n := shelfCount(t, s, w.ID); n != 66 {
		t.Fatalf("shelf count %d after upgrade", n)
	}
	chs, err := s.Chapters(ctx, "reader", w.ID)
	check(t, err)
	d, err := s.Document(ctx, "reader", w.ID)
	check(t, err)
	if len(chs) != 66 || len(chs) != len(d.Chapters) {
		t.Fatalf("%d stored chapters vs %d parsed", len(chs), len(d.Chapters))
	}
	for i, c := range chs {
		if c != d.Chapters[i] {
			t.Fatalf("chapter %d differs: %+v vs %+v", i+1, c, d.Chapters[i])
		}
	}

	// The existing session and its history are untouched and still work.
	after, err := s.Scope(ctx, "reader", sid)
	check(t, err)
	if after != before {
		t.Fatalf("scope changed: %+v -> %+v", before, after)
	}
	got, err := s.Session(ctx, "reader", sid)
	check(t, err)
	if len(got.Messages) != 1 || got.Messages[0].Body != "Who is Moses?" {
		t.Fatalf("history %+v", got.Messages)
	}
	limited, err := s.ChangeLimit(ctx, "reader", sid, after.Revision, 2)
	check(t, err)
	if limited.Through != 2 || limited.Revision != after.Revision+1 {
		t.Fatalf("limit %+v", limited)
	}

	// Repeat run: nothing to do, rows unchanged.
	up, kept, err = s.UpgradeFallbackIndexes(ctx)
	check(t, err)
	if up != 0 || len(kept) != 0 || shelfCount(t, s, w.ID) != 66 {
		t.Fatalf("repeat: %d %v", up, kept)
	}
	s.upgraded.Range(func(k, _ any) bool { s.upgraded.Delete(k); return true })
	if res, err := s.UpgradeFallbackIndex(ctx, w.ID); err != nil || res != IndexCurrent {
		t.Fatalf("second upgrade without memo: %v %v", res, err)
	}
}

func TestUpgradeFallbackIndexOnLimitChange(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreateWork(ctx, "alice", "My Bible", bibleBytes(t))
	check(t, err)
	seedOldIndex(t, s, w)
	sid, err := s.CreateSession(ctx, "alice", w.ID)
	check(t, err)
	sc, err := s.Scope(ctx, "alice", sid)
	check(t, err)
	// "Through chapter 2" used to be refused: the stored index had one chapter.
	got, err := s.ChangeLimit(ctx, "alice", sid, sc.Revision, 2)
	check(t, err)
	if got.Through != 2 {
		t.Fatalf("%+v", got)
	}
	// A limit that does not exist stays refused after the upgrade.
	if _, err := s.ChangeLimit(ctx, "alice", sid, got.Revision, 67); !errors.Is(err, ErrInvalid) {
		t.Fatalf("limit 67: %v", err)
	}
}

func TestUpgradeFallbackIndexConcurrent(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreatePublicEdition(ctx, "library", "The Bible", bibleBytes(t))
	check(t, err)
	seedOldIndex(t, s, w)
	const n = 12
	results := make(chan IndexUpgrade, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := s.UpgradeFallbackIndex(ctx, w.ID)
			if err != nil {
				t.Error(err)
			}
			results <- res
		}()
	}
	wg.Wait()
	close(results)
	won := 0
	for r := range results {
		if r == IndexUpgraded {
			won++
		}
	}
	if won != 1 || shelfCount(t, s, w.ID) != 66 {
		t.Fatalf("%d winners, shelf %d", won, shelfCount(t, s, w.ID))
	}
	var volumes int
	check(t, s.db.Reader().QueryRow(`SELECT COUNT(*) FROM volumes WHERE work_id=?`, w.ID).Scan(&volumes))
	if volumes != 1 {
		t.Fatalf("%d volumes", volumes)
	}
}

func TestUpgradeFallbackIndexLeavesRealIndexesAlone(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	// A normally indexed Bible: already 66 certain chapters.
	w, err := s.CreatePublicEdition(ctx, "library", "The Bible", bibleBytes(t))
	check(t, err)
	_, err = s.IndexWork(ctx, "library", w.ID)
	check(t, err)
	if res, err := s.UpgradeFallbackIndex(ctx, w.ID); err != nil || res != IndexCurrent {
		t.Fatalf("%v %v", res, err)
	}
	// Two stored chapters, even if the parser would now find more, are real.
	if _, err := s.db.Writer().ExecContext(ctx, `DELETE FROM chapters WHERE work_id=? AND ordinal>2`, w.ID); err != nil {
		t.Fatal(err)
	}
	if res, err := s.UpgradeFallbackIndex(ctx, w.ID); err != nil || res != IndexCurrent || shelfCount(t, s, w.ID) != 2 {
		t.Fatalf("%v %v count %d", res, err, shelfCount(t, s, w.ID))
	}
	// A book with no headings stays one uncertain chapter, and is not
	// parsed again on every call.
	plain, err := s.CreatePublicEdition(ctx, "library", "Plain", []byte(strings.Repeat("Just some words in a row.\n", 40)))
	check(t, err)
	d, err := s.IndexWork(ctx, "library", plain.ID)
	check(t, err)
	if len(d.Chapters) != 1 || !d.Chapters[0].Uncertain {
		t.Fatalf("%+v", d.Chapters)
	}
	if res, err := s.UpgradeFallbackIndex(ctx, plain.ID); err != nil || res != IndexCurrent || shelfCount(t, s, plain.ID) != 1 {
		t.Fatalf("%v %v", res, err)
	}
}

func TestUpgradeFallbackIndexKeepsWorkWithDerivedData(t *testing.T) {
	cases := map[string]func(t *testing.T, s *Store, w Work, sid string){
		"answer with citations": func(t *testing.T, s *Store, w Work, sid string) {
			_, err := s.db.Writer().ExecContext(context.Background(), `INSERT INTO questions(id,owner,request_key,session_id,scope_revision,input,revision,snapshot)
 VALUES('q1','reader','k',?,1,'{}',1,'{"state":"done","citations":[{"status":"exact","passage":{"chapter":1}}]}')`, sid)
			check(t, err)
		},
		"evidence": func(t *testing.T, s *Store, w Work, sid string) {
			ctx := context.Background()
			_, err := s.db.Writer().ExecContext(ctx, `INSERT INTO analyses(id,work_id,owner) VALUES('a1',?,'reader')`, w.ID)
			check(t, err)
			_, err = s.db.Writer().ExecContext(ctx, `INSERT INTO evidence(id,analysis_id,through_chapter,status) VALUES('e1','a1',1,'rejected')`)
			check(t, err)
		},
	}
	for name, seed := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			s := library(t, t.TempDir())
			w, err := s.CreatePublicEdition(ctx, "library", "The Bible", bibleBytes(t))
			check(t, err)
			seedOldIndex(t, s, w)
			sid, err := s.CreateSession(ctx, "reader", w.ID)
			check(t, err)
			seed(t, s, w, sid)
			up, kept, err := s.UpgradeFallbackIndexes(ctx)
			check(t, err)
			if up != 0 || len(kept) != 1 || kept[0] != w.ID || shelfCount(t, s, w.ID) != 1 {
				t.Fatalf("upgraded %d kept %v count %d", up, kept, shelfCount(t, s, w.ID))
			}
			// Still the old, self-consistent index; nothing was rewritten.
			chs, err := s.Chapters(ctx, "reader", w.ID)
			check(t, err)
			if len(chs) != 1 || chs[0].Title != "Full text" || !chs[0].Uncertain {
				t.Fatalf("%+v", chs)
			}
		})
	}
}

func TestUpgradeFallbackIndexSkipsErasingWork(t *testing.T) {
	ctx := t.Context()
	s := library(t, t.TempDir())
	w, err := s.CreateWork(ctx, "alice", "My Bible", bibleBytes(t))
	check(t, err)
	seedOldIndex(t, s, w)
	_, err = s.db.Writer().ExecContext(ctx, `UPDATE works SET erasing=1 WHERE id=?`, w.ID)
	check(t, err)
	if res, err := s.UpgradeFallbackIndex(ctx, w.ID); err != nil || res != IndexCurrent {
		t.Fatalf("%v %v", res, err)
	}
	var n int
	check(t, s.db.Reader().QueryRow(`SELECT COUNT(*) FROM chapters WHERE work_id=?`, w.ID).Scan(&n))
	if n != 1 {
		t.Fatalf("%d chapters", n)
	}
}

// The web app always sends the reader's chapter, so every question the old
// binary refused is stored with one. It has no answer to misread and must not
// hold the index back.
func TestUpgradeFallbackIndexIgnoresFailedQuestions(t *testing.T) {
	for state, want := range map[string]int{"failed": 66, "done": 1} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			s := library(t, t.TempDir())
			w, err := s.CreatePublicEdition(ctx, "library", "The Bible", bibleBytes(t))
			check(t, err)
			seedOldIndex(t, s, w)
			sid, err := s.CreateSession(ctx, "reader", w.ID)
			check(t, err)
			_, err = s.db.Writer().ExecContext(ctx, `INSERT INTO questions(id,owner,request_key,session_id,scope_revision,input,revision,snapshot)
 VALUES('q1','reader','k',?,1,'{"chapter":1}',1,json_object('state',?))`, sid, state)
			check(t, err)
			_, _, err = s.UpgradeFallbackIndexes(ctx)
			check(t, err)
			if n := shelfCount(t, s, w.ID); n != want {
				t.Fatalf("%d chapters, want %d", n, want)
			}
		})
	}
}
