package store

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/nrynss/sagabreaker/internal/evidence"
)

func detailRecordFixture() DetailRecord {
	return DetailRecord{
		ParentSource: BeatSourceOverview,
		ParentID:     "beat_token",
		Beats: []DetailBeatRecord{{
			StableID: "dbeat_1", LocalKey: "db1", Ordinal: 0, Title: "Mina notices the brass token",
			Kind: "discovery", Importance: "major", RevealChapter: 2, ChronologyChapter: 1,
			CharacterIDs: []string{"char_mina"}, ThreadIDs: []string{"thread_token"},
			Evidence: evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1},
		}},
		Events: []DetailEventRecord{{
			StableID: "event_1", LocalKey: "e1", BeatID: "dbeat_1", Ordinal: 0,
			Title:    "Mina opens the ferry office",
			Evidence: evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1},
		}},
		ThreadLinks: []ThreadLinkRecord{
			{ThreadID: "thread_token", BeatSource: BeatSourceOverview, BeatID: "beat_token", Ordinal: 0},
			{ThreadID: "thread_token", BeatSource: BeatSourceDetail, BeatID: "dbeat_1", Ordinal: 1},
		},
		ThreadUpdates: []ThreadStatusRecord{{
			ThreadID: "thread_token", Status: ThreadOpen,
			Evidence: &evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2},
		}},
	}
}

func detailSetup(t *testing.T) (*Store, string) {
	t.Helper()
	s, _, aid := castFixture(t)
	if _, err := s.UpsertCast(t.Context(), "alice", aid, 0, 2, castRecordFixture()); err != nil {
		t.Fatal(err)
	}
	return s, aid
}

func castBytes(t *testing.T, s *Store, aid string) []byte {
	t.Helper()
	stored, err := s.Cast(t.Context(), "alice", aid, 0)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDetailRoundTripPreservesCastAndReplays(t *testing.T) {
	ctx := t.Context()
	s, aid := detailSetup(t)
	before := castBytes(t, s, aid)

	stored, err := s.UpsertDetail(ctx, "alice", aid, 0, 2, detailRecordFixture())
	check(t, err)
	if len(stored.Beats) != 1 || len(stored.Events) != 1 || len(stored.Links) != 2 || len(stored.Statuses) != 1 {
		t.Fatalf("stored detail wrong: %+v", stored)
	}
	b := stored.Beats[0]
	if b.ID != "dbeat_1" || b.ParentSource != BeatSourceOverview || b.ParentID != "beat_token" ||
		b.Chapter != 1 || b.RevealChapter != 2 || b.ChronologyChapter != 1 ||
		b.Importance != "major" || b.Kind != "discovery" ||
		len(b.CharacterIDs) != 1 || b.CharacterIDs[0] != "char_mina" ||
		len(b.ThreadIDs) != 1 || b.ThreadIDs[0] != "thread_token" ||
		b.Passage == nil || b.Passage.Highlight != "Mina opened the ferry office at dawn." || b.EvidenceID == "" {
		t.Fatalf("stored beat wrong: %+v", b)
	}
	if stored.Events[0].BeatID != "dbeat_1" || stored.Statuses[0].Status != ThreadOpen {
		t.Fatalf("stored event/status wrong: %+v %+v", stored.Events, stored.Statuses)
	}
	// Enrichment preserved the published cast exactly.
	if after := castBytes(t, s, aid); string(before) != string(after) {
		t.Fatal("detail recording mutated cast rows")
	}

	// Replay is a no-op with the same IDs.
	again, err := s.UpsertDetail(ctx, "alice", aid, 0, 2, detailRecordFixture())
	check(t, err)
	if len(again.Beats) != 1 || again.Beats[0].ID != b.ID || again.Beats[0].EvidenceID != b.EvidenceID {
		t.Fatalf("replay changed detail: %+v", again)
	}

	// Reads: children, single beat, links, status; ownership enforced.
	children, err := s.ChildrenOf(ctx, "alice", aid, 0, BeatSourceOverview, "beat_token")
	check(t, err)
	if len(children) != 1 || children[0].ID != "dbeat_1" {
		t.Fatalf("children wrong: %+v", children)
	}
	if got, err := s.DetailBeat(ctx, "alice", aid, 0, "dbeat_1"); err != nil || got.ID != "dbeat_1" {
		t.Fatal("detail beat does not resolve", got, err)
	}
	links, err := s.ThreadLinks(ctx, "alice", aid, 0, "thread_token")
	check(t, err)
	if len(links) != 2 {
		t.Fatalf("links wrong: %+v", links)
	}
	st, err := s.ThreadStatus(ctx, "alice", aid, 0, "thread_token")
	check(t, err)
	if st.Status != ThreadOpen {
		t.Fatal(st)
	}
	for _, tc := range []struct {
		name string
		fn   func() error
	}{
		{"foreign detail", func() error { _, err := s.Detail(ctx, "bob", aid, 0); return err }},
		{"foreign upsert", func() error {
			_, err := s.UpsertDetail(ctx, "bob", aid, 0, 2, detailRecordFixture())
			return err
		}},
		{"unknown parent children", func() error {
			_, err := s.ChildrenOf(ctx, "alice", aid, 0, BeatSourceOverview, "beat_nope")
			return err
		}},
		{"unknown thread links", func() error {
			_, err := s.ThreadLinks(ctx, "alice", aid, 0, "thread_nope")
			return err
		}},
		{"unknown detail beat", func() error {
			_, err := s.DetailBeat(ctx, "alice", aid, 0, "dbeat_nope")
			return err
		}},
		{"wrong limit detail beat", func() error {
			_, err := s.DetailBeat(ctx, "alice", aid, 2, "dbeat_1")
			return err
		}},
	} {
		if err := tc.fn(); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s: %v, want ErrNotFound", tc.name, err)
		}
	}
}

func TestDetailSecondLevelAndStatusMerge(t *testing.T) {
	ctx := t.Context()
	s, aid := detailSetup(t)
	if _, err := s.UpsertDetail(ctx, "alice", aid, 0, 2, detailRecordFixture()); err != nil {
		t.Fatal(err)
	}
	before := castBytes(t, s, aid)

	level2 := DetailRecord{
		ParentSource: BeatSourceDetail,
		ParentID:     "dbeat_1",
		Beats: []DetailBeatRecord{{
			StableID: "dbeat_2", LocalKey: "db1", Ordinal: 0, Title: "Wren wraps the token twice",
			Kind: "choice", Importance: "supporting", RevealChapter: 2,
			CharacterIDs: []string{"char_wren"}, ThreadIDs: []string{"thread_token"},
			Evidence: evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2},
		}},
		Events:        []DetailEventRecord{},
		ThreadLinks:   []ThreadLinkRecord{{ThreadID: "thread_token", BeatSource: BeatSourceDetail, BeatID: "dbeat_2", Ordinal: 2}},
		ThreadUpdates: []ThreadStatusRecord{},
	}
	if _, err := s.UpsertDetail(ctx, "alice", aid, 0, 2, level2); err != nil {
		t.Fatal(err)
	}
	children, err := s.ChildrenOf(ctx, "alice", aid, 0, BeatSourceDetail, "dbeat_1")
	check(t, err)
	if len(children) != 1 || children[0].ID != "dbeat_2" {
		t.Fatalf("level-2 children wrong: %+v", children)
	}
	// First level intact, cast intact.
	overviewChildren, err := s.ChildrenOf(ctx, "alice", aid, 0, BeatSourceOverview, "beat_token")
	check(t, err)
	if len(overviewChildren) != 1 || overviewChildren[0].ID != "dbeat_1" {
		t.Fatalf("first level changed: %+v", overviewChildren)
	}
	if after := castBytes(t, s, aid); string(before) != string(after) {
		t.Fatal("level-2 recording mutated cast rows")
	}

	// Monotone status merge: resolved supersedes open; a later open
	// replay does not un-resolve.
	resolve := DetailRecord{
		ThreadUpdates: []ThreadStatusRecord{{
			ThreadID: "thread_token", Status: ThreadResolved, ResolvedChapter: 2,
			Evidence: &evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2},
		}},
	}
	if _, err := s.UpsertDetail(ctx, "alice", aid, 0, 2, resolve); err != nil {
		t.Fatal(err)
	}
	st, err := s.ThreadStatus(ctx, "alice", aid, 0, "thread_token")
	check(t, err)
	if st.Status != ThreadResolved || st.ResolvedChapter != 2 {
		t.Fatal(st)
	}
	reopen := DetailRecord{
		ThreadUpdates: []ThreadStatusRecord{{ThreadID: "thread_token", Status: ThreadOpen}},
	}
	if _, err := s.UpsertDetail(ctx, "alice", aid, 0, 2, reopen); err != nil {
		t.Fatal(err)
	}
	st, err = s.ThreadStatus(ctx, "alice", aid, 0, "thread_token")
	check(t, err)
	if st.Status != ThreadResolved {
		t.Fatal("open replay un-resolved a thread", st)
	}
}

func TestDetailRejections(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(r *DetailRecord)
		seed   bool // Insert the fixture record first.
	}{
		{"dangling participant", func(r *DetailRecord) {
			r.Beats[0].CharacterIDs = []string{"char_nope"}
		}, false},
		{"foreign participant", func(r *DetailRecord) {
			r.Beats[0].CharacterIDs = []string{"char_0123456789abcdef0123456789abcdef"}
		}, false},
		{"dangling parent", func(r *DetailRecord) {
			r.ParentID = "beat_nope"
		}, false},
		{"dangling beat thread", func(r *DetailRecord) {
			r.Beats[0].ThreadIDs = []string{"thread_nope"}
			r.ThreadLinks[1].ThreadID = "thread_nope"
		}, false},
		{"dangling link beat", func(r *DetailRecord) {
			r.ThreadLinks[1].BeatID = "dbeat_nope"
		}, false},
		{"dangling link thread", func(r *DetailRecord) {
			r.ThreadLinks[0].ThreadID = "thread_nope"
		}, false},
		{"event for unknown beat", func(r *DetailRecord) {
			r.Events[0].BeatID = "dbeat_nope"
		}, false},
		{"unverified evidence", func(r *DetailRecord) {
			r.Beats[0].Evidence.Quote = "Mina sailed beneath a silver moon."
		}, false},
		{"reveal before evidence", func(r *DetailRecord) {
			r.Beats[0].RevealChapter = 1
			r.Beats[0].Evidence.Chapter = 2
			r.Beats[0].Evidence.Quote = "Wren wrapped the brass token twice."
		}, false},
		{"chronology beyond limit", func(r *DetailRecord) {
			r.Beats[0].ChronologyChapter = 3
		}, false},
		{"invalid importance", func(r *DetailRecord) {
			r.Beats[0].Importance = "critical"
		}, false},
		{"thread declared without link", func(r *DetailRecord) {
			r.ThreadLinks = r.ThreadLinks[:1] // overview link only; beat declares the thread
		}, false},
		{"link without declared thread", func(r *DetailRecord) {
			r.Beats[0].ThreadIDs = []string{}
		}, false},
		{"unrevealed resolution", func(r *DetailRecord) {
			r.ThreadUpdates = []ThreadStatusRecord{{
				ThreadID: "thread_token", Status: ThreadResolved, ResolvedChapter: 3,
				Evidence: &evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2},
			}}
		}, false},
		{"resolution before evidence", func(r *DetailRecord) {
			r.ThreadUpdates = []ThreadStatusRecord{{
				ThreadID: "thread_token", Status: ThreadResolved, ResolvedChapter: 1,
				Evidence: &evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2},
			}}
		}, false},
		{"self-parent beat", func(r *DetailRecord) {
			r.ParentSource = BeatSourceDetail
			r.ParentID = "dbeat_1"
			r.Beats[0].Title = "A different beat under itself"
		}, true},
		{"same ID different content", func(r *DetailRecord) {
			r.Beats[0].Title = "A rewritten Mina beat"
		}, true},
		{"same ID different parent", func(r *DetailRecord) {
			r.ParentSource = BeatSourceDetail
			r.ParentID = "dbeat_1"
			r.Beats[0].StableID = "dbeat_2"
			r.Events[0].BeatID = "dbeat_2"
			r.ThreadLinks[1].BeatID = "dbeat_2"
			// Reuse the existing beat ID under a new parent: the
			// collision/cycle guards must reject, not reparent.
			r.Beats[0].StableID = "dbeat_1"
			r.Events[0].BeatID = "dbeat_1"
			r.ThreadLinks[1].BeatID = "dbeat_1"
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, aid := detailSetup(t)
			wantBeats := 0
			if tc.seed {
				if _, err := s.UpsertDetail(ctx, "alice", aid, 0, 2, detailRecordFixture()); err != nil {
					t.Fatal(err)
				}
				wantBeats = 1
			}
			rec := detailRecordFixture()
			tc.mutate(&rec)
			if _, err := s.UpsertDetail(ctx, "alice", aid, 0, 2, rec); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
			stored, err := s.Detail(ctx, "alice", aid, 0)
			check(t, err)
			if len(stored.Beats) != wantBeats {
				t.Fatalf("rejected record stored beats: %+v", stored.Beats)
			}
			if tc.seed {
				if stored.Beats[0].Title != "Mina notices the brass token" ||
					stored.Beats[0].ParentID != "beat_token" {
					t.Fatalf("rejected record mutated the existing beat: %+v", stored.Beats[0])
				}
			}
		})
	}
}

// MINOR 6: the 200 cap bounds NEW links per batch; a merged rewrite
// carrying 200 existing links plus 1 new link succeeds, while 201 new
// links in one batch are rejected.
func TestDetailThreadLinkCapCumulative(t *testing.T) {
	ctx := t.Context()
	mkCast := func(s *Store, aid string) {
		rec := CastRecord{
			Characters: []CastCharacterRecord{{
				StableID: "char_a", LocalKey: "c1", Ordinal: 0, Name: "Mina",
				Evidence: evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1},
			}},
		}
		for i := 0; i < 10; i++ {
			rec.Threads = append(rec.Threads, CastThreadRecord{
				StableID: "thread_" + string(rune('0'+i)), LocalKey: "t", Ordinal: i,
				Title:    "Thread",
				Evidence: evidence.Candidate{Quote: "Wren wrapped the brass token twice.", Chapter: 2},
			})
		}
		for j := 0; j < 20; j++ {
			rec.Beats = append(rec.Beats, CastBeatRecord{
				StableID: "beat_" + string(rune('0'+j/10)) + string(rune('0'+j%10)), LocalKey: "b", Ordinal: j,
				Title: "Beat", Kind: "other", RevealChapter: 1,
				CharacterIDs: []string{"char_a"}, ThreadIDs: []string{},
				Evidence: evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1},
			})
		}
		if _, err := s.UpsertCast(ctx, "alice", aid, 0, 2, rec); err != nil {
			t.Fatal(err)
		}
	}
	beatID := func(j int) string { return "beat_" + string(rune('0'+j/10)) + string(rune('0'+j%10)) }
	threadID := func(i int) string { return "thread_" + string(rune('0'+i)) }
	allLinks := func() []ThreadLinkRecord {
		var links []ThreadLinkRecord
		ord := 0
		for i := 0; i < 10; i++ {
			for j := 0; j < 20; j++ {
				links = append(links, ThreadLinkRecord{ThreadID: threadID(i), BeatSource: BeatSourceOverview, BeatID: beatID(j), Ordinal: ord})
				ord++
			}
		}
		return links
	}

	// 201 new links in one batch on a fresh cast: rejected, nothing stored.
	s1, _, aid1 := castFixture(t)
	mkCast(s1, aid1)
	fresh := DetailRecord{
		ParentSource: BeatSourceOverview, ParentID: beatID(0),
		Beats: []DetailBeatRecord{{
			StableID: "dbeat_x", LocalKey: "db1", Ordinal: 0, Title: "Extra beat",
			Kind: "other", Importance: "minor", RevealChapter: 1,
			CharacterIDs: []string{"char_a"}, ThreadIDs: []string{threadID(0)},
			Evidence: evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1},
		}},
		Events:        []DetailEventRecord{},
		ThreadLinks:   append(allLinks(), ThreadLinkRecord{ThreadID: threadID(0), BeatSource: BeatSourceDetail, BeatID: "dbeat_x", Ordinal: 0}),
		ThreadUpdates: []ThreadStatusRecord{},
	}
	if _, err := s1.UpsertDetail(ctx, "alice", aid1, 0, 2, fresh); !errors.Is(err, ErrInvalid) {
		t.Fatalf("201 new links err = %v, want ErrInvalid", err)
	}

	// Cumulative: first 200 links stored; a merged rewrite of those
	// 200 plus one new link (201 total in the record) succeeds.
	s2, _, aid2 := castFixture(t)
	mkCast(s2, aid2)
	first := DetailRecord{ThreadLinks: allLinks()}
	if _, err := s2.UpsertDetail(ctx, "alice", aid2, 0, 2, first); err != nil {
		t.Fatal(err)
	}
	merged := DetailRecord{
		ParentSource: BeatSourceOverview, ParentID: beatID(0),
		Beats: []DetailBeatRecord{{
			StableID: "dbeat_x", LocalKey: "db1", Ordinal: 0, Title: "Extra beat",
			Kind: "other", Importance: "minor", RevealChapter: 1,
			CharacterIDs: []string{"char_a"}, ThreadIDs: []string{threadID(0)},
			Evidence: evidence.Candidate{Quote: "Mina opened the ferry office at dawn.", Chapter: 1},
		}},
		Events:        []DetailEventRecord{},
		ThreadLinks:   append(allLinks(), ThreadLinkRecord{ThreadID: threadID(0), BeatSource: BeatSourceDetail, BeatID: "dbeat_x", Ordinal: 0}),
		ThreadUpdates: []ThreadStatusRecord{},
	}
	stored, err := s2.UpsertDetail(ctx, "alice", aid2, 0, 2, merged)
	check(t, err)
	if len(stored.Links) != 201 || len(stored.Beats) != 1 {
		t.Fatalf("merged record wrong: links=%d beats=%d", len(stored.Links), len(stored.Beats))
	}
}

// MAJOR 1 (store level): a cast replace that changes the ID set wipes
// the detail layer for the limit in the same transaction; an
// identical-ID replay preserves it.
func TestCastReplaceInvalidatesDetail(t *testing.T) {
	ctx := t.Context()
	s, aid := detailSetup(t)
	if _, err := s.UpsertDetail(ctx, "alice", aid, 0, 2, detailRecordFixture()); err != nil {
		t.Fatal(err)
	}
	// Identical-ID replay preserves detail.
	if _, err := s.UpsertCast(ctx, "alice", aid, 0, 2, castRecordFixture()); err != nil {
		t.Fatal(err)
	}
	stored, err := s.Detail(ctx, "alice", aid, 0)
	check(t, err)
	if len(stored.Beats) != 1 || len(stored.Links) != 2 || len(stored.Statuses) != 1 {
		t.Fatalf("identical replay lost detail: %+v", stored)
	}

	// New IDs: detail layer wiped atomically with the replace.
	rec := castRecordFixture()
	rec.Characters[0].StableID = "char_mina2"
	rec.Characters[1].StableID = "char_wren2"
	rec.Threads[0].StableID = "thread_token2"
	rec.Beats[0].StableID = "beat_token2"
	rec.Beats[0].CharacterIDs = []string{"char_wren2"}
	rec.Beats[0].ThreadIDs = []string{"thread_token2"}
	for i := range rec.Characters {
		rec.Characters[i].Aliases = nil
	}
	if _, err := s.UpsertCast(ctx, "alice", aid, 0, 2, rec); err != nil {
		t.Fatal(err)
	}
	stored, err = s.Detail(ctx, "alice", aid, 0)
	check(t, err)
	if len(stored.Beats) != 0 || len(stored.Events) != 0 || len(stored.Links) != 0 || len(stored.Statuses) != 0 {
		t.Fatalf("cast replace left orphaned detail: %+v", stored)
	}
	if _, err := s.ThreadStatus(ctx, "alice", aid, 0, "thread_token"); !errors.Is(err, ErrNotFound) {
		t.Fatal("old thread status surfaced after invalidation", err)
	}
	if _, err := s.ThreadStatus(ctx, "alice", aid, 0, "thread_token2"); !errors.Is(err, ErrNotFound) {
		t.Fatal("new thread gained a phantom status", err)
	}
	if _, err := s.DetailBeat(ctx, "alice", aid, 0, "dbeat_1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("invalidated beat resolved", err)
	}
	children, err := s.ChildrenOf(ctx, "alice", aid, 0, BeatSourceOverview, "beat_token2")
	check(t, err)
	if len(children) != 0 {
		t.Fatalf("new parent inherited orphaned children: %+v", children)
	}
}

func TestDetailCrossLimitRejected(t *testing.T) {
	ctx := t.Context()
	s, aid := detailSetup(t)
	// The cast exists only at through=0; recording the same detail at
	// through=2 references characters/parents of another limit.
	if _, err := s.UpsertDetail(ctx, "alice", aid, 2, 2, detailRecordFixture()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("cross-limit err = %v, want ErrInvalid", err)
	}
	// Raw and resolved limits must agree.
	if _, err := s.UpsertDetail(ctx, "alice", aid, 1, 2, detailRecordFixture()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("mismatched limits err = %v, want ErrInvalid", err)
	}
	stored, err := s.Detail(ctx, "alice", aid, 0)
	check(t, err)
	if len(stored.Beats) != 0 {
		t.Fatalf("cross-limit record stored beats: %+v", stored.Beats)
	}
}
