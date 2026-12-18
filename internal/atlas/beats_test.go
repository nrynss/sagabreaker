package atlas

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

func mustJSONDetail(t *testing.T, c candDetail) string {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// combinedHandler serves overview candidates from bellHandler and the
// given detail candidate for beats-stage requests (identified by the
// beats instruction text, which the overview prompt never contains).
func combinedHandler(t *testing.T, detail string) func(int, []byte) string {
	t.Helper()
	ov := bellHandler(t)
	return func(call int, body []byte) string {
		if bytes.Contains(body, []byte("Extract finer story detail")) {
			return detail
		}
		return ov(call, body)
	}
}

// Whole-work registry refs (content order): char1=Lúcia Vale,
// char2=Mina, char3=Teo; thread1 = the Heron thread; beat1..beat4 are
// the overview beats in telling order (warn, six, seven, reveal).
func wholeDetailCandidate() candDetail {
	return candDetail{
		Beats: []candDetailBeat{
			{
				Key: "db1", Title: "Mina reads the six-passenger entry aloud", Kind: "discovery", Importance: "major",
				Chapter: 2, RevealChapter: 2, ChronologyChapter: 0,
				CharacterRefs: []string{"char2"}, ThreadRefs: []string{"thread1"},
				Quote: "On the final crossing of the Heron, exactly six passengers came home.",
			},
			{
				Key: "db2", Title: "Mina remembers seven passengers coming home", Kind: "reversal", Importance: "major",
				Chapter: 3, RevealChapter: 3, ChronologyChapter: 2,
				CharacterRefs: []string{"char2"}, ThreadRefs: []string{"thread1"},
				Quote: "On the final crossing of the Heron, exactly seven passengers came home.",
			},
			{
				Key: "db3", Title: "The girl reaches back to help Mina aboard", Kind: "choice", Importance: "supporting",
				Chapter: 3, RevealChapter: 3, ChronologyChapter: 0,
				CharacterRefs: []string{"char2"}, ThreadRefs: []string{},
				Quote: "The girl reached back to help her.",
			},
		},
		Events: []candDetailEvent{
			{
				Key: "e1", BeatKey: "db1", Title: "Mina reads the last entry aloud",
				Quote: "On the final crossing of the Heron, exactly six passengers came home.", Chapter: 2,
			},
		},
		ThreadLinks: []candThreadLink{
			{ThreadRef: "thread1", BeatRef: "beat2"},
			{ThreadRef: "thread1", BeatRef: "db2"},
		},
		ThreadUpdates: []candThreadUpdate{
			{
				ThreadRef: "thread1", Status: "open", ResolvedChapter: 0,
				Quote: "On the final crossing of the Heron, exactly six passengers came home.", Chapter: 2,
			},
		},
	}
}

// Restricted (through chapter 2) registry refs: char1=Mina, char2=Wren.
func restrictedDetailCandidate() candDetail {
	return candDetail{
		Beats: []candDetailBeat{
			{
				Key: "db1", Title: "Mina reads the six-passenger entry aloud", Kind: "discovery", Importance: "major",
				Chapter: 2, RevealChapter: 2, ChronologyChapter: 0,
				CharacterRefs: []string{"char1"}, ThreadRefs: []string{"thread1"},
				Quote: "On the final crossing of the Heron, exactly six passengers came home.",
			},
		},
		Events:        []candDetailEvent{},
		ThreadLinks:   []candThreadLink{},
		ThreadUpdates: []candThreadUpdate{},
	}
}

func castSnapshotBytes(t *testing.T, h *harness, owner, analysisID string, through int) []byte {
	t.Helper()
	stored, err := h.db.Cast(t.Context(), owner, analysisID, through)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(struct {
		Characters []store.StoredCharacter
		Beats      []store.StoredBeat
		Threads    []store.StoredThread
		Revision   int64
	}{stored.Characters, stored.Beats, stored.Threads, stored.StageRevision})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Done-when (1)+(2): expanding a published parent beat resolves to
// cited chapter beats, and following the thread yields beats and
// events in telling order. Enrichment preserves the overview.
func TestExpandParentBeatAndFollowThread(t *testing.T) {
	detail := mustJSONDetail(t, wholeDetailCandidate())
	ft := &fakeTransport{handler: combinedHandler(t, detail)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()

	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 1 {
		t.Fatal(ft.count())
	}
	parent := ovRes.Overview.Beats[2] // seven-passenger overview beat.
	if !strings.Contains(parent.Title, "seven") {
		t.Fatalf("unexpected parent beat: %+v", parent)
	}
	mina, ok := findChar(ovRes.Overview, "Mina")
	if !ok {
		t.Fatal("missing Mina")
	}
	threadID := ovRes.Overview.Threads[0].ID

	overviewBytes, _, err := h.db.StageProjection(ctx, "alice", analysisID, StageName, 0)
	if err != nil {
		t.Fatal(err)
	}
	castBefore := castSnapshotBytes(t, h, "alice", analysisID, 0)

	res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		ParentBeatID: parent.ID, RangeLo: 1, RangeHi: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 || res.CacheHit {
		t.Fatalf("calls=%d cacheHit=%v, want one detail call and a miss", ft.count(), res.CacheHit)
	}
	if len(res.Detail.Beats) != 3 {
		t.Fatalf("detail beats = %+v", res.Detail.Beats)
	}
	wantTitles := []string{
		"Mina reads the six-passenger entry aloud",
		"Mina remembers seven passengers coming home",
		"The girl reaches back to help Mina aboard",
	}
	for i, b := range res.Detail.Beats {
		if b.Title != wantTitles[i] {
			t.Fatalf("child %d title = %q, want %q (telling order)", i, b.Title, wantTitles[i])
		}
		if b.Source != store.BeatSourceDetail || b.ParentID != parent.ID || b.ParentSource != store.BeatSourceOverview {
			t.Fatalf("child %d linkage wrong: %+v", i, b)
		}
		if len(b.CharacterIDs) != 1 || b.CharacterIDs[0] != mina.ID {
			t.Fatalf("child %d participants = %v, want Mina only", i, b.CharacterIDs)
		}
		if b.EvidenceID == "" || b.Passage == nil {
			t.Fatalf("child %d has no verified evidence: %+v", i, b)
		}
		p, err := h.db.Evidence(ctx, "alice", analysisID, 4, b.EvidenceID)
		if err != nil || p != *b.Passage {
			t.Fatalf("child %d evidence does not resolve: %v", i, err)
		}
		if p.Chapter != b.Chapter || p.Chapter < 1 || p.Chapter > 4 {
			t.Fatalf("child %d passage chapter %d outside scope", i, p.Chapter)
		}
	}
	// Reveal, telling and chronology are stored separately.
	second := res.Detail.Beats[1]
	if second.Chapter != 3 || second.RevealChapter != 3 || second.ChronologyChapter != 2 {
		t.Fatalf("telling/reveal/chronology conflated: %+v", second)
	}
	if res.Detail.Beats[0].Event == nil || res.Detail.Events[0].Title != "Mina reads the last entry aloud" {
		t.Fatalf("event not recorded separately from its beat: beats=%+v events=%+v", res.Detail.Beats[0], res.Detail.Events)
	}

	// Preservation: overview projection bytes and cast beats unchanged.
	overviewAfter, _, err := h.db.StageProjection(ctx, "alice", analysisID, StageName, 0)
	if err != nil || !bytes.Equal(overviewBytes, overviewAfter) {
		t.Fatal("enrichment rewrote the overview projection")
	}
	if castAfter := castSnapshotBytes(t, h, "alice", analysisID, 0); !bytes.Equal(castBefore, castAfter) {
		t.Fatal("enrichment mutated published cast rows")
	}
	if got, err := h.svc.Beat(ctx, "alice", analysisID, 0, parent.ID); err != nil || got.ID != parent.ID {
		t.Fatal("parent beat no longer resolves after enrichment", got, err)
	}

	// Expansion resolves to the same cited children.
	exp, err := h.svc.Expand(ctx, "alice", analysisID, 0, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if exp.Parent.ID != parent.ID || len(exp.Children) != 3 {
		t.Fatalf("expansion wrong: %+v", exp)
	}
	for i := range exp.Children {
		if exp.Children[i].ID != res.Detail.Beats[i].ID {
			t.Fatal("expansion child IDs differ from the published detail stage")
		}
	}

	// Following the thread yields beats in telling order, deduplicated,
	// with the event attached to its beat.
	follow, err := h.svc.FollowThread(ctx, "alice", analysisID, 0, threadID)
	if err != nil {
		t.Fatal(err)
	}
	if follow.Thread.Status != ThreadOpen {
		t.Fatalf("thread status = %q, want open", follow.Thread.Status)
	}
	sixOverview := ovRes.Overview.Beats[1]
	sevenOverview := ovRes.Overview.Beats[2]
	wantIDs := []string{res.Detail.Beats[0].ID, sixOverview.ID, res.Detail.Beats[1].ID, sevenOverview.ID}
	if len(follow.Entries) != len(wantIDs) {
		t.Fatalf("thread entries = %+v, want IDs %v", follow.Entries, wantIDs)
	}
	for i, e := range follow.Entries {
		if e.Beat.ID != wantIDs[i] || e.Ordinal != i {
			t.Fatalf("entry %d = %+v, want beat %s ordinal %d", i, e.Beat, wantIDs[i], i)
		}
		if i > 0 && follow.Entries[i-1].Beat.Chapter > e.Beat.Chapter {
			t.Fatal("thread entries not in telling order")
		}
	}
	if follow.Entries[0].Event == nil || follow.Entries[0].Event.Title != "Mina reads the last entry aloud" {
		t.Fatal("thread following lost the beat's event")
	}
	if follow.Entries[1].Event != nil {
		t.Fatal("overview beat gained a fabricated event")
	}

	// BeatDetail resolves either level; foreign/other-limit IDs do not.
	if got, err := h.svc.BeatDetail(ctx, "alice", analysisID, 0, res.Detail.Beats[0].ID); err != nil || got.Source != store.BeatSourceDetail {
		t.Fatal("detail beat does not resolve", got, err)
	}
	if _, err := h.svc.Expand(ctx, "bob", analysisID, 0, parent.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("foreign expansion resolved", err)
	}
	if _, err := h.svc.Expand(ctx, "alice", analysisID, 0, "beat_unknown"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("unknown parent resolved", err)
	}
	if _, err := h.svc.FollowThread(ctx, "alice", analysisID, 0, "thread_unknown"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("unknown thread resolved", err)
	}
}

// Done-when (5): replay preserves detail IDs with no repeat charge and
// leaves the overview untouched.
func TestDetailReplayPreservesIDsWithoutProviderCall(t *testing.T) {
	detail := mustJSONDetail(t, wholeDetailCandidate())
	ft := &fakeTransport{handler: combinedHandler(t, detail)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()

	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	parent := ovRes.Overview.Beats[2]
	req := DetailRequest{ParentBeatID: parent.ID, RangeLo: 1, RangeHi: 4}

	first, err := h.svc.RunDetail(ctx, "alice", analysisID, session, req)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 {
		t.Fatal(ft.count())
	}
	second, err := h.svc.RunDetail(ctx, "alice", analysisID, session, req)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 {
		t.Fatalf("replay dispatched a provider call: %d", ft.count())
	}
	if !second.CacheHit || second.ProviderUsage != nil {
		t.Fatalf("replay receipts wrong: %+v", second)
	}
	if second.JobID != first.JobID || second.Revision != first.Revision {
		t.Fatal("replay changed the stage identity")
	}
	if len(second.Detail.Beats) != len(first.Detail.Beats) {
		t.Fatal("replay changed detail beats")
	}
	for i := range first.Detail.Beats {
		if first.Detail.Beats[i].ID != second.Detail.Beats[i].ID ||
			first.Detail.Beats[i].EvidenceID != second.Detail.Beats[i].EvidenceID {
			t.Fatal("replay changed published detail IDs or evidence")
		}
	}
	stored, err := h.db.Detail(ctx, "alice", analysisID, 0)
	if err != nil || len(stored.Beats) != 3 || len(stored.Events) != 1 {
		t.Fatalf("replay duplicated detail rows: %+v %v", stored, err)
	}
}

// Done-when (6): restricted detail is generated from the restricted
// prefix only; the late reveal never enters the request, the detail
// beats, or the thread status.
func TestRestrictedDetailContainsNoFutureReveal(t *testing.T) {
	detail := mustJSONDetail(t, restrictedDetailCandidate())
	ft := &fakeTransport{handler: combinedHandler(t, detail)}
	h := newHarness(t, ft)
	ctx := t.Context()
	workID, analysisID, wholeSession := h.book(t, "alice", bellSource(t))

	// Whole-work run first, to capture an ID that only exists later.
	whole, err := h.svc.Run(ctx, "alice", analysisID, wholeSession)
	if err != nil {
		t.Fatal(err)
	}
	sevenID := whole.Overview.Beats[2].ID

	limitedSession := h.sessionThrough(t, "alice", workID, 2)
	limited, err := h.svc.Run(ctx, "alice", analysisID, limitedSession)
	if err != nil {
		t.Fatal(err)
	}
	parent := limited.Overview.Beats[1] // six-passenger beat at limit 2.
	mina, _ := findChar(limited.Overview, "Mina")
	threadID := limited.Overview.Threads[0].ID
	callsBefore := ft.count()

	res, err := h.svc.RunDetail(ctx, "alice", analysisID, limitedSession, DetailRequest{
		ParentBeatID: parent.ID, RangeLo: 1, RangeHi: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != callsBefore+1 {
		t.Fatalf("detail calls = %d, want exactly one more", ft.count())
	}
	body := ft.body(ft.count() - 1)
	if strings.Contains(body, "Lúcia") || strings.Contains(body, "seven passengers") {
		t.Fatal("restricted detail request leaked later source into the prompt")
	}
	if !strings.Contains(body, "six passengers") {
		t.Fatal("restricted detail request lost the permitted prefix")
	}
	if len(res.Detail.Beats) != 1 {
		t.Fatalf("restricted detail beats = %+v", res.Detail.Beats)
	}
	b := res.Detail.Beats[0]
	if len(b.CharacterIDs) != 1 || b.CharacterIDs[0] != mina.ID {
		t.Fatalf("restricted participants = %v, want Mina", b.CharacterIDs)
	}
	if b.Passage == nil || b.Passage.Chapter > 2 || strings.Contains(b.Quote, "Lúcia") {
		t.Fatalf("restricted beat leaked a later reveal: %+v", b)
	}
	follow, err := h.svc.FollowThread(ctx, "alice", analysisID, 2, threadID)
	if err != nil {
		t.Fatal(err)
	}
	if follow.Thread.Status != ThreadOpen || follow.Thread.ResolvedChapter != 0 {
		t.Fatalf("restricted thread status leaked a resolution: %+v", follow.Thread)
	}
	for _, e := range follow.Entries {
		if e.Beat.Chapter > 2 {
			t.Fatalf("restricted thread entry beyond limit: %+v", e.Beat)
		}
	}
	// The whole-work-only beat is indistinguishable from unknown here.
	if _, err := h.svc.Expand(ctx, "alice", analysisID, 2, sevenID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("later-limit parent resolved under restriction", err)
	}
	if _, err := h.svc.BeatDetail(ctx, "alice", analysisID, 2, sevenID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("later-limit beat resolved under restriction", err)
	}
}

// Done-when (3) at the atlas layer: dangling refs, foreign IDs,
// cross-range evidence and malformed candidates publish nothing.
func TestInvalidDetailCandidatesRejected(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(c *candDetail)
	}{
		{"dangling character ref", func(c *candDetail) { c.Beats[0].CharacterRefs = []string{"char9"} }},
		{"foreign Go ID as character ref", func(c *candDetail) {
			c.Beats[0].CharacterRefs = []string{"char_0123456789abcdef0123456789abcdef"}
		}},
		{"dangling thread ref", func(c *candDetail) { c.Beats[0].ThreadRefs = []string{"thread9"} }},
		{"event for unknown beat", func(c *candDetail) { c.Events[0].BeatKey = "db9" }},
		{"second event for one beat", func(c *candDetail) {
			c.Events = append(c.Events, candDetailEvent{
				Key: "e2", BeatKey: "db1", Title: "Another happening",
				Quote: "On the final crossing of the Heron, exactly six passengers came home.", Chapter: 2,
			})
		}},
		{"dangling thread link beat", func(c *candDetail) {
			c.ThreadLinks = []candThreadLink{{ThreadRef: "thread1", BeatRef: "beat9"}}
		}},
		{"dangling thread link thread", func(c *candDetail) {
			c.ThreadLinks = []candThreadLink{{ThreadRef: "thread9", BeatRef: "db1"}}
		}},
		{"duplicate beat keys", func(c *candDetail) { c.Beats[1].Key = "db1" }},
		{"reveal before evidence", func(c *candDetail) { c.Beats[1].RevealChapter = 2 }},
		{"chronology beyond requested range", func(c *candDetail) {
			// Requested range is 1-3 (hi=3); chronology 4 is within
			// the work (through=4) but outside the bounded request,
			// exactly like reveal/resolved.
			c.Beats[0].ChronologyChapter = 4
		}},
		{"invalid importance", func(c *candDetail) { c.Beats[0].Importance = "critical" }},
		{"evidence outside requested range", func(c *candDetail) {
			// Requested range is 1-3 below; this quote lives in chapter 4.
			c.Beats[0].Quote = "My name is Lúcia Vale."
			c.Beats[0].Chapter = 4
			c.Beats[0].RevealChapter = 4
		}},
		{"resolution reveal before its evidence", func(c *candDetail) {
			c.ThreadUpdates = []candThreadUpdate{{
				ThreadRef: "thread1", Status: "resolved", ResolvedChapter: 2,
				Quote: "On the final crossing of the Heron, exactly seven passengers came home.", Chapter: 3,
			}}
		}},
		{"reveal beyond requested range", func(c *candDetail) {
			// Requested range is 1-3; a reveal in chapter 4 is within
			// the work but outside the bounded request.
			c.Beats[1].RevealChapter = 4
		}},
		{"open update hint beyond limit", func(c *candDetail) {
			c.ThreadUpdates = []candThreadUpdate{{
				ThreadRef: "thread1", Status: "open", ResolvedChapter: 0,
				Quote: "", Chapter: 999,
			}}
		}},
		{"resolution beyond requested range", func(c *candDetail) {
			c.ThreadUpdates = []candThreadUpdate{{
				ThreadRef: "thread1", Status: "resolved", ResolvedChapter: 4,
				Quote: "On the final crossing of the Heron, exactly seven passengers came home.", Chapter: 3,
			}}
		}},
		{"unverified quote", func(c *candDetail) {
			for i := range c.Beats {
				c.Beats[i].Quote = "Mina sailed beneath a silver moon."
			}
			for i := range c.Events {
				c.Events[i].Quote = "Mina sailed beneath a silver moon."
			}
			c.ThreadUpdates = []candThreadUpdate{}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cand := wholeDetailCandidate()
			tc.mutate(&cand)
			detail := mustJSONDetail(t, cand)
			ft := &fakeTransport{handler: combinedHandler(t, detail)}
			h := newHarness(t, ft)
			_, analysisID, session := h.book(t, "alice", bellSource(t))
			ctx := t.Context()
			ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
			if err != nil {
				t.Fatal(err)
			}
			parent := ovRes.Overview.Beats[2]

			res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
				ParentBeatID: parent.ID, RangeLo: 1, RangeHi: 3,
			})
			// A faulty item is dropped on its own; what remains must
			// still be grounded, in range and free of invented refs.
			if err == nil {
				assertSafeDetail(t, res.Detail, ovRes.Overview, 3)
				return
			}
			if !errors.Is(err, savant.ErrOutput) {
				t.Fatalf("run err = %v, want savant.ErrOutput", err)
			}
			projections, err := h.db.StageProjections(ctx, "alice", analysisID, BeatsStageName, 0)
			if err != nil || len(projections) != 0 {
				t.Fatalf("invalid candidate published a beats stage: %v %v", projections, err)
			}
			exp, err := h.svc.Expand(ctx, "alice", analysisID, 0, parent.ID)
			if err != nil || len(exp.Children) != 0 {
				t.Fatalf("invalid candidate left detail children: %+v %v", exp, err)
			}
		})
	}
}

// Done-when (3) cross-scope: under a restricted limit a resolution
// revealed only later, and a character ref that exists only in a
// higher-limit cast, are both rejected and publish nothing.
func TestUnrevealedResolutionAndHigherLimitRefRejected(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(c *candDetail)
	}{
		{"unrevealed resolution", func(c *candDetail) {
			c.ThreadUpdates = []candThreadUpdate{{
				ThreadRef: "thread1", Status: "resolved", ResolvedChapter: 4,
				Quote: "On the final crossing of the Heron, exactly six passengers came home.", Chapter: 2,
			}}
		}},
		{"higher-limit character ref", func(c *candDetail) {
			// char3 is Teo whole-work; at limit 2 the registry has only
			// char1 (Mina) and char2 (Wren).
			c.Beats[0].CharacterRefs = []string{"char3"}
		}},
		{"late-reveal evidence", func(c *candDetail) {
			c.Beats[0].Quote = "My name is Lúcia Vale."
			c.Beats[0].Chapter = 4
			c.Beats[0].RevealChapter = 4
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cand := restrictedDetailCandidate()
			tc.mutate(&cand)
			detail := mustJSONDetail(t, cand)
			ft := &fakeTransport{handler: combinedHandler(t, detail)}
			h := newHarness(t, ft)
			ctx := t.Context()
			workID, analysisID, _ := h.book(t, "alice", bellSource(t))
			session := h.sessionThrough(t, "alice", workID, 2)
			ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
			if err != nil {
				t.Fatal(err)
			}
			parent := ovRes.Overview.Beats[1]
			threadID := ovRes.Overview.Threads[0].ID

			res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
				ParentBeatID: parent.ID, RangeLo: 1, RangeHi: 2,
			})
			if err == nil {
				// The cross-scope item was dropped; nothing beyond
				// limit 2 may be visible.
				assertSafeDetail(t, res.Detail, ovRes.Overview, 2)
			} else {
				projections, perr := h.db.StageProjections(ctx, "alice", analysisID, BeatsStageName, 2)
				if perr != nil || len(projections) != 0 {
					t.Fatalf("cross-scope candidate published a stage: %v %v", projections, perr)
				}
			}
			follow, err := h.svc.FollowThread(ctx, "alice", analysisID, 2, threadID)
			if err != nil {
				t.Fatal(err)
			}
			if follow.Thread.Status != ThreadOpen {
				t.Fatalf("rejected resolution entered the projection: %+v", follow.Thread)
			}
			for _, e := range follow.Entries {
				if e.Beat.Source != store.BeatSourceDetail {
					continue
				}
				if e.Beat.Chapter > 2 || e.Beat.RevealChapter > 2 {
					t.Fatalf("thread entry beyond limit 2: %+v", e.Beat)
				}
				for _, id := range e.Beat.CharacterIDs {
					if _, ok := findCharByID(ovRes.Overview, id); !ok {
						t.Fatalf("thread entry names a character outside the limited cast: %+v", e.Beat)
					}
				}
			}
		})
	}
}

func findCharByID(ov Overview, id string) (Character, bool) {
	for _, c := range ov.Characters {
		if c.ID == id {
			return c, true
		}
	}
	return Character{}, false
}

// Crash healing: if detail rows are lost between stage commit and
// recording, a read re-materializes them from the committed beats
// projection with no provider call.
func TestDetailHealAfterLostRows(t *testing.T) {
	detail := mustJSONDetail(t, wholeDetailCandidate())
	ft := &fakeTransport{handler: combinedHandler(t, detail)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	parent := ovRes.Overview.Beats[2]
	res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		ParentBeatID: parent.ID, RangeLo: 1, RangeHi: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	wantIDs := make([]string, len(res.Detail.Beats))
	for i, b := range res.Detail.Beats {
		wantIDs[i] = b.ID
	}
	callsBefore := ft.count()

	// Simulate a lost detail layer (the crash window): detail rows
	// gone, committed stage projection intact, overview intact.
	if _, err := h.db.DB().Writer().ExecContext(ctx,
		`DELETE FROM detail_beats WHERE analysis_id=?`, analysisID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.DB().Writer().ExecContext(ctx,
		`DELETE FROM thread_status WHERE analysis_id=?`, analysisID); err != nil {
		t.Fatal(err)
	}
	if stored, err := h.db.Detail(ctx, "alice", analysisID, 0); err != nil || len(stored.Beats) != 0 {
		t.Fatalf("setup: detail rows not lost: %+v %v", stored, err)
	}

	exp, err := h.svc.Expand(ctx, "alice", analysisID, 0, parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != callsBefore {
		t.Fatal("healing dispatched a provider call")
	}
	if len(exp.Children) != len(wantIDs) {
		t.Fatalf("healed children = %+v, want %v", exp.Children, wantIDs)
	}
	for i, id := range wantIDs {
		if exp.Children[i].ID != id {
			t.Fatalf("healed child %d = %s, want %s", i, exp.Children[i].ID, id)
		}
	}
}

// A detail beat of a detail beat (second-level expansion) keeps the
// first level intact.
func TestSecondLevelExpansionPreservesFirstLevel(t *testing.T) {
	detail := mustJSONDetail(t, wholeDetailCandidate())
	ft := &fakeTransport{handler: combinedHandler(t, detail)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	parent := ovRes.Overview.Beats[2]
	first, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		ParentBeatID: parent.ID, RangeLo: 1, RangeHi: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	castBefore := castSnapshotBytes(t, h, "alice", analysisID, 0)
	child := first.Detail.Beats[0]

	// Second level: drill into the first-level child beat. The fake
	// provider returns the same detail shape; point its passages at
	// chapter 2 only by requesting the narrow range and swapping the
	// handler text for a one-beat candidate.
	narrow := candDetail{
		Beats: []candDetailBeat{{
			Key: "db1", Title: "The six dots are filled with ink", Kind: "discovery", Importance: "minor",
			Chapter: 2, RevealChapter: 2, ChronologyChapter: 0,
			CharacterRefs: []string{"char2"}, ThreadRefs: []string{},
			Quote: "Beside the line, someone had drawn six small circles and filled each with a dot of ink.",
		}},
		Events:        []candDetailEvent{},
		ThreadLinks:   []candThreadLink{},
		ThreadUpdates: []candThreadUpdate{},
	}
	ov := bellHandler(t)
	narrowText := mustJSONDetail(t, narrow)
	ft.handler = func(call int, body []byte) string {
		if bytes.Contains(body, []byte("Extract finer story detail")) {
			return narrowText
		}
		return ov(call, body)
	}
	second, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		ParentBeatID: child.ID, RangeLo: 2, RangeHi: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Detail.Beats) != 1 || second.Detail.Beats[0].ParentID != child.ID ||
		second.Detail.Beats[0].ParentSource != store.BeatSourceDetail {
		t.Fatalf("second level wrong: %+v", second.Detail.Beats)
	}
	exp, err := h.svc.Expand(ctx, "alice", analysisID, 0, child.ID)
	if err != nil || len(exp.Children) != 1 {
		t.Fatalf("second-level expansion wrong: %+v %v", exp, err)
	}
	// First level and overview are untouched.
	expParent, err := h.svc.Expand(ctx, "alice", analysisID, 0, parent.ID)
	if err != nil || len(expParent.Children) != 3 {
		t.Fatalf("first level changed: %+v %v", expParent, err)
	}
	if castAfter := castSnapshotBytes(t, h, "alice", analysisID, 0); !bytes.Equal(castBefore, castAfter) {
		t.Fatal("second-level enrichment mutated published cast rows")
	}
}

// MINOR 2: two content-identical overview beats (different IDs) must
// not share a detail stage key. Each expands separately.
func TestIdenticalContentParentsExpandSeparately(t *testing.T) {
	const source = "Chapter 1. The harbour\n\n" +
		"Ana opened the harbour office at dawn. Tomas mended the nets.\n\n" +
		"Chapter 2. The handover\n\n" +
		"Ana took the brass key from Tomas.\n"
	quote := "Ana opened the harbour office at dawn."
	cand := candidate{
		Characters: []candCharacter{
			{Key: "c1", Name: "Ana", Aliases: []candAlias{}, FirstQuote: quote, FirstChapter: 1},
			{Key: "c2", Name: "Tomas", Aliases: []candAlias{}, FirstQuote: "Tomas mended the nets.", FirstChapter: 1},
		},
		Beats: []candBeat{
			{Key: "b1", Title: "Ana holds the harbour office", Kind: "choice", Chapter: 1, RevealChapter: 1,
				CharacterKeys: []string{"c1"}, ThreadKeys: []string{}, Quote: quote},
			{Key: "b2", Title: "Ana holds the harbour office", Kind: "choice", Chapter: 1, RevealChapter: 1,
				CharacterKeys: []string{"c1"}, ThreadKeys: []string{}, Quote: quote},
		},
		Threads: []candThread{},
	}
	text := mustJSON(t, cand)
	ft := &fakeTransport{handler: func(int, []byte) string { return text }}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(source))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	parentA, parentB := ovRes.Overview.Beats[0], ovRes.Overview.Beats[1]
	if parentA.ID == parentB.ID || parentA.Title != parentB.Title {
		t.Fatalf("setup: parents not content-identical distinct beats: %+v %+v", parentA, parentB)
	}
	detailA := mustJSONDetail(t, candDetail{
		Beats: []candDetailBeat{{
			Key: "db1", Title: "Morning at the harbour", Kind: "discovery", Importance: "major",
			Chapter: 1, RevealChapter: 1, ChronologyChapter: 0,
			CharacterRefs: []string{"char1"}, ThreadRefs: []string{}, Quote: quote,
		}},
		Events: []candDetailEvent{}, ThreadLinks: []candThreadLink{}, ThreadUpdates: []candThreadUpdate{},
	})
	detailB := mustJSONDetail(t, candDetail{
		Beats: []candDetailBeat{{
			Key: "db1", Title: "The key changes hands", Kind: "choice", Importance: "major",
			Chapter: 2, RevealChapter: 2, ChronologyChapter: 0,
			CharacterRefs: []string{"char1", "char2"}, ThreadRefs: []string{},
			Quote: "Ana took the brass key from Tomas.",
		}},
		Events: []candDetailEvent{}, ThreadLinks: []candThreadLink{}, ThreadUpdates: []candThreadUpdate{},
	})
	ft.handler = func(_ int, body []byte) string {
		switch {
		// Trailing space: B's ID is A's ID plus an "_1" suffix, so an
		// unanchored prefix match would route B's request to A.
		case bytes.Contains(body, []byte("Parent beat to expand: "+parentA.ID+" ")):
			return detailA
		case bytes.Contains(body, []byte("Parent beat to expand: "+parentB.ID+" ")):
			return detailB
		default:
			return text
		}
	}
	resA, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{ParentBeatID: parentA.ID, RangeLo: 1, RangeHi: 2})
	if err != nil {
		t.Fatal("expand A: ", err)
	}
	resB, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{ParentBeatID: parentB.ID, RangeLo: 1, RangeHi: 2})
	if err != nil {
		t.Fatal("expand B (shared stage key?): ", err)
	}
	if resA.JobID == resB.JobID {
		t.Fatal("identical-content parents shared a stage row")
	}
	expA, err := h.svc.Expand(ctx, "alice", analysisID, 0, parentA.ID)
	if err != nil || len(expA.Children) != 1 || expA.Children[0].Title != "Morning at the harbour" {
		t.Fatalf("expansion A wrong: %+v %v", expA, err)
	}
	expB, err := h.svc.Expand(ctx, "alice", analysisID, 0, parentB.ID)
	if err != nil || len(expB.Children) != 1 || expB.Children[0].Title != "The key changes hands" {
		t.Fatalf("expansion B wrong: %+v %v", expB, err)
	}
	if expA.Children[0].ID == expB.Children[0].ID {
		t.Fatal("both parents expanded to the same child")
	}
}

// MINOR 3 + 4: strict validation rejects a tampered published parent,
// and the lenient rebase rejects invented names even when they carry
// a real salted ID.
func TestPublishedDetailTamperRejected(t *testing.T) {
	detail := mustJSONDetail(t, wholeDetailCandidate())
	ft := &fakeTransport{handler: combinedHandler(t, detail)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	parent := ovRes.Overview.Beats[2]
	if _, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		ParentBeatID: parent.ID, RangeLo: 1, RangeHi: 4,
	}); err != nil {
		t.Fatal(err)
	}
	ov, err := h.svc.Get(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := h.db.Detail(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var parentBeat Beat
	for _, b := range ov.Beats {
		if b.ID == parent.ID {
			parentBeat = b
		}
	}
	rp := parentRegFromOverview(parentBeat, ov)
	reg := buildRegistry(ov, stored.Beats, stored.Events, &rp)
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	projections, err := h.db.StageProjections(ctx, "alice", analysisID, BeatsStageName, 0)
	if err != nil || len(projections) != 1 {
		t.Fatalf("projections = %d %v", len(projections), err)
	}
	good := projections[0].Projection
	if _, _, _, err := parsePublishedDetail(analysisID, reg, doc, 4, 0, 1, 4, good); err != nil {
		t.Fatal("untampered projection rejected: ", err)
	}
	mutatePub := func(mutate func(p *PublishedDetail)) []byte {
		var pub PublishedDetail
		if err := json.Unmarshal(good, &pub); err != nil {
			t.Fatal(err)
		}
		mutate(&pub)
		raw, err := json.Marshal(pub)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	// MINOR 3: tampered parent title fails strict validation.
	tamperedParent := mutatePub(func(p *PublishedDetail) { p.Parent.Title = "A forged parent title" })
	if _, _, _, err := parsePublishedDetail(analysisID, reg, doc, 4, 0, 1, 4, tamperedParent); err == nil {
		t.Fatal("tampered parent title accepted by strict validation")
	}
	// MINOR 3 (kind): tampered parent kind also fails.
	tamperedKind := mutatePub(func(p *PublishedDetail) { p.Parent.Kind = "reunion" })
	if _, _, _, err := parsePublishedDetail(analysisID, reg, doc, 4, 0, 1, 4, tamperedKind); err == nil {
		t.Fatal("tampered parent kind accepted by strict validation")
	}
	// MINOR 4: invented participant name carrying the real ID must
	// not rebase in Transform.
	invented := mutatePub(func(p *PublishedDetail) {
		p.Beats[0].Participants[0].Name = "Invented Person"
	})
	if _, err := transformDetail(analysisID, reg, doc, 4, 1, 4, 0, 0, invented); err == nil {
		t.Fatal("invented-name participant rebased via its salted ID")
	}
	inventedThread := mutatePub(func(p *PublishedDetail) {
		p.ThreadUpdates[0].ThreadTitle = "Invented thread"
		p.Beats[0].ThreadRefs[0].Title = "Invented thread"
	})
	if _, err := transformDetail(analysisID, reg, doc, 4, 1, 4, 0, 0, inventedThread); err == nil {
		t.Fatal("invented-name thread rebased via its salted ID")
	}
}

// MAJOR 1 (atlas reads): a cast replace that keeps IDs but changes
// content invalidates committed detail for the new cast. Healing
// regeneration fails strict revalidation, and Expand fails closed
// (ErrNotFound) for the still-valid parent instead of silently
// returning empty children; FollowThread drops the dead detail
// entries and keeps only overview membership.
func TestInvalidatedDetailFailsClosed(t *testing.T) {
	detail := mustJSONDetail(t, wholeDetailCandidate())
	ft := &fakeTransport{handler: combinedHandler(t, detail)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	parent := ovRes.Overview.Beats[2]
	threadID := ovRes.Overview.Threads[0].ID
	res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		ParentBeatID: parent.ID, RangeLo: 1, RangeHi: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	childID := res.Detail.Beats[0].ID

	// Identical overview replay preserves the expansion (pinned).
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	if exp, err := h.svc.Expand(ctx, "alice", analysisID, 0, parent.ID); err != nil || len(exp.Children) != 3 {
		t.Fatalf("identical replay lost expansion: %+v %v", exp, err)
	}

	// Same-ID cast replace with Mina renamed, at the committed stage
	// revision so Get trusts it. Detail rows survive the store layer
	// (IDs unchanged) but no longer validate against this cast.
	_, overviewRevision, err := h.db.StageProjection(ctx, "alice", analysisID, StageName, 0)
	if err != nil {
		t.Fatal(err)
	}
	rec := store.CastRecord{StageRevision: overviewRevision}
	for i, c := range ovRes.Overview.Characters {
		name := c.Name
		if name == "Mina" {
			name = "Mina Vale"
		}
		rec.Characters = append(rec.Characters, store.CastCharacterRecord{
			StableID: c.ID, LocalKey: c.LocalKey, Ordinal: i, Name: name, Unresolved: c.Unresolved,
			Evidence: evidence.Candidate{Quote: c.FirstQuote, Chapter: c.FirstChapter},
		})
	}
	for i, b := range ovRes.Overview.Beats {
		rec.Beats = append(rec.Beats, store.CastBeatRecord{
			StableID: b.ID, LocalKey: b.LocalKey, Ordinal: i, Title: b.Title, Kind: b.Kind,
			RevealChapter: b.RevealChapter, CharacterIDs: b.CharacterIDs, ThreadIDs: b.ThreadIDs,
			Evidence: evidence.Candidate{Quote: b.Quote, Chapter: b.Chapter},
		})
	}
	for i, th := range ovRes.Overview.Threads {
		rec.Threads = append(rec.Threads, store.CastThreadRecord{
			StableID: th.ID, LocalKey: th.LocalKey, Ordinal: i, Title: th.Title,
			Evidence: evidence.Candidate{Quote: th.Quote, Chapter: th.Chapter},
		})
	}
	if _, err := h.db.UpsertCast(ctx, "alice", analysisID, 0, 4, rec); err != nil {
		t.Fatal(err)
	}
	// Simulate the loss of the detail rows themselves (their
	// committed projection remains): healing must fail strict
	// revalidation against the renamed cast.
	if _, err := h.db.DB().Writer().ExecContext(ctx,
		`DELETE FROM detail_beats WHERE analysis_id=?`, analysisID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Expand(ctx, "alice", analysisID, 0, parent.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("invalidated expansion silently succeeded/emptied", err)
	}
	if _, err := h.svc.BeatDetail(ctx, "alice", analysisID, 0, childID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("invalidated beat resolved", err)
	}
	follow, err := h.svc.FollowThread(ctx, "alice", analysisID, 0, threadID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range follow.Entries {
		if e.Beat.Source == store.BeatSourceDetail {
			t.Fatalf("dangling detail entry surfaced: %+v", e.Beat)
		}
	}
	if len(follow.Entries) != 2 {
		t.Fatalf("follow entries = %+v, want the two overview beats only", follow.Entries)
	}
}

func TestValidStoredDetailBeat(t *testing.T) {
	ov := Overview{
		Characters: []Character{{ID: "char1"}},
		Threads:    []Thread{{ID: "thread1"}},
		Beats:      []Beat{{ID: "beat1"}},
	}
	base := store.StoredDetailBeat{
		ID: "dbeat1", ParentSource: store.BeatSourceOverview, ParentID: "beat1",
		CharacterIDs: []string{"char1"}, ThreadIDs: []string{"thread1"},
	}
	stored := store.StoredDetail{Beats: []store.StoredDetailBeat{base,
		{ID: "dbeat2", ParentSource: store.BeatSourceDetail, ParentID: "dbeat1"},
	}}
	if !validStoredDetailBeat(base, ov, stored) {
		t.Fatal("valid beat rejected")
	}
	cases := []struct {
		name   string
		mutate func(b *store.StoredDetailBeat)
	}{
		{"dangling overview parent", func(b *store.StoredDetailBeat) { b.ParentID = "beat_nope" }},
		{"dangling participant", func(b *store.StoredDetailBeat) { b.CharacterIDs = []string{"char_nope"} }},
		{"dangling thread", func(b *store.StoredDetailBeat) { b.ThreadIDs = []string{"thread_nope"} }},
		{"self parent", func(b *store.StoredDetailBeat) {
			b.ParentSource = store.BeatSourceDetail
			b.ParentID = "dbeat1"
		}},
		{"dangling detail parent", func(b *store.StoredDetailBeat) {
			b.ParentSource = store.BeatSourceDetail
			b.ParentID = "dbeat_nope"
		}},
	}
	for _, tc := range cases {
		b := base
		tc.mutate(&b)
		if validStoredDetailBeat(b, ov, stored) {
			t.Fatalf("%s: dangling beat accepted", tc.name)
		}
	}
}

// Round 3.2: a detail parent's registry index is its ordinal within
// its identical-content sibling group only, so inserting an
// earlier-sorting different-content sibling does not change the
// second-level stage key — replay is a cache hit with no new call.
func TestSecondLevelReplayHitAcrossSiblingInsertion(t *testing.T) {
	detail := mustJSONDetail(t, wholeDetailCandidate())
	ft := &fakeTransport{handler: combinedHandler(t, detail)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	parent := ovRes.Overview.Beats[2]
	first, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		ParentBeatID: parent.ID, RangeLo: 1, RangeHi: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	db2 := first.Detail.Beats[1] // chapter-3 detail beat used as level-2 parent.

	ovHandler := bellHandler(t)
	nextDetail := ""
	ft.handler = func(_ int, body []byte) string {
		if bytes.Contains(body, []byte("Extract finer story detail")) {
			return nextDetail
		}
		return ovHandler(0, body)
	}
	// Level 2 under db2.
	nextDetail = mustJSONDetail(t, candDetail{
		Beats: []candDetailBeat{{
			Key: "db1", Title: "Mina counts as the seventh passenger", Kind: "discovery", Importance: "supporting",
			Chapter: 3, RevealChapter: 3, ChronologyChapter: 0,
			CharacterRefs: []string{"char2"}, ThreadRefs: []string{},
			Quote: "Mina was the seventh.",
		}},
		Events: []candDetailEvent{}, ThreadLinks: []candThreadLink{}, ThreadUpdates: []candThreadUpdate{},
	})
	level2, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		ParentBeatID: db2.ID, RangeLo: 3, RangeHi: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(level2.Detail.Beats) != 1 {
		t.Fatalf("level2 beats = %+v", level2.Detail.Beats)
	}
	callsAfterLevel2 := ft.count()

	// Insert an earlier-sorting sibling (chapter 1) under the
	// overview parent via a different bounded stage.
	nextDetail = mustJSONDetail(t, candDetail{
		Beats: []candDetailBeat{{
			Key: "db1", Title: "Aaa earlier sibling beat", Kind: "introduction", Importance: "minor",
			Chapter: 1, RevealChapter: 1, ChronologyChapter: 0,
			CharacterRefs: []string{"char2"}, ThreadRefs: []string{},
			Quote: "Mina caught the woman’s elbow just before the rotten board gave way.",
		}},
		Events: []candDetailEvent{}, ThreadLinks: []candThreadLink{}, ThreadUpdates: []candThreadUpdate{},
	})
	if _, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		ParentBeatID: parent.ID, RangeLo: 1, RangeHi: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if ft.count() != callsAfterLevel2+1 {
		t.Fatalf("sibling insertion calls = %d, want %d", ft.count(), callsAfterLevel2+1)
	}

	// Replay the level-2 stage: must be a cache hit (no provider
	// call) despite the earlier-sorting sibling now existing.
	replay, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		ParentBeatID: db2.ID, RangeLo: 3, RangeHi: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !replay.CacheHit {
		t.Fatal("second-level replay was not a cache hit after sibling insertion")
	}
	if ft.count() != callsAfterLevel2+1 {
		t.Fatalf("replay dispatched a provider call: calls=%d want %d", ft.count(), callsAfterLevel2+1)
	}
	if len(replay.Detail.Beats) != 1 || replay.Detail.Beats[0].ID != level2.Detail.Beats[0].ID {
		t.Fatalf("replay changed level-2 beats: %+v", replay.Detail.Beats)
	}
}

// Round 3.1: a pure ID relabel (same cast content, every stable ID
// replaced) supersedes committed beats stage rows instead of
// poisoning them. Expansion of the new parent is consistent-empty,
// then RunDetail regenerates it (provider delta >= 0).
func TestPureRelabelRegeneratesDetail(t *testing.T) {
	detail := mustJSONDetail(t, wholeDetailCandidate())
	ft := &fakeTransport{handler: combinedHandler(t, detail)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	oldParent := ovRes.Overview.Beats[2]
	if _, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		ParentBeatID: oldParent.ID, RangeLo: 1, RangeHi: 4,
	}); err != nil {
		t.Fatal(err)
	}
	_, overviewRevision, err := h.db.StageProjection(ctx, "alice", analysisID, StageName, 0)
	if err != nil {
		t.Fatal(err)
	}

	// Relabel every cast ID, content unchanged, at the committed
	// overview revision so Get trusts the replaced cast.
	charNew := map[string]string{}
	beatNew := map[string]string{}
	rec := store.CastRecord{StageRevision: overviewRevision}
	for i, c := range ovRes.Overview.Characters {
		charNew[c.ID] = "char_relabel" + string(rune('a'+i))
		rec.Characters = append(rec.Characters, store.CastCharacterRecord{
			StableID: charNew[c.ID], LocalKey: c.LocalKey, Ordinal: i, Name: c.Name, Unresolved: c.Unresolved,
			Evidence: evidence.Candidate{Quote: c.FirstQuote, Chapter: c.FirstChapter},
		})
	}
	for i, b := range ovRes.Overview.Beats {
		beatNew[b.ID] = "beat_relabel" + string(rune('a'+i))
		cids := make([]string, len(b.CharacterIDs))
		for j, cid := range b.CharacterIDs {
			cids[j] = charNew[cid]
		}
		rec.Beats = append(rec.Beats, store.CastBeatRecord{
			StableID: beatNew[b.ID], LocalKey: b.LocalKey, Ordinal: i, Title: b.Title, Kind: b.Kind,
			RevealChapter: b.RevealChapter, CharacterIDs: cids, ThreadIDs: []string{"thread_relabel0"},
			Evidence: evidence.Candidate{Quote: b.Quote, Chapter: b.Chapter},
		})
	}
	rec.Threads = append(rec.Threads, store.CastThreadRecord{
		StableID: "thread_relabel0", LocalKey: "t1", Ordinal: 0,
		Title:    ovRes.Overview.Threads[0].Title,
		Evidence: evidence.Candidate{Quote: ovRes.Overview.Threads[0].Quote, Chapter: ovRes.Overview.Threads[0].Chapter},
	})
	newParentID := beatNew[oldParent.ID]
	minaNewID := charNew[findCharID(t, ovRes.Overview, "Mina")]

	if _, err := h.db.UpsertCast(ctx, "alice", analysisID, 0, 4, rec); err != nil {
		t.Fatal(err)
	}
	// Detail rows wiped and beats stage rows superseded; the
	// overview stage row survives.
	if projections, err := h.db.StageProjections(ctx, "alice", analysisID, BeatsStageName, 0); err != nil || len(projections) != 0 {
		t.Fatalf("beats projections after relabel = %d %v, want 0 (superseded)", len(projections), err)
	}
	if _, _, err := h.db.StageProjection(ctx, "alice", analysisID, StageName, 0); err != nil {
		t.Fatal("overview stage row was superseded by relabel: ", err)
	}
	if stored, err := h.db.Detail(ctx, "alice", analysisID, 0); err != nil || len(stored.Beats) != 0 {
		t.Fatalf("detail after relabel = %+v %v", stored, err)
	}
	// Consistent empty expansion for the new parent (expandable).
	exp, err := h.svc.Expand(ctx, "alice", analysisID, 0, newParentID)
	if err != nil || len(exp.Children) != 0 {
		t.Fatalf("new parent expansion = %+v %v, want consistent empty", exp, err)
	}
	if _, err := h.svc.Expand(ctx, "alice", analysisID, 0, oldParent.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("old parent resolved after relabel", err)
	}

	callsBefore := ft.count()
	res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		ParentBeatID: newParentID, RangeLo: 1, RangeHi: 4,
	})
	if err != nil {
		t.Fatal("regeneration after relabel failed (poisoned stage?): ", err)
	}
	if delta := ft.count() - callsBefore; delta < 0 {
		t.Fatal("provider delta negative")
	}
	if len(res.Detail.Beats) != 3 {
		t.Fatalf("regenerated beats = %+v", res.Detail.Beats)
	}
	for _, b := range res.Detail.Beats {
		if b.ParentID != newParentID {
			t.Fatalf("regenerated beat parent = %s, want %s", b.ParentID, newParentID)
		}
		if len(b.CharacterIDs) != 1 || b.CharacterIDs[0] != minaNewID {
			t.Fatalf("regenerated participants = %v, want new Mina ID %s", b.CharacterIDs, minaNewID)
		}
	}
	exp, err = h.svc.Expand(ctx, "alice", analysisID, 0, newParentID)
	if err != nil || len(exp.Children) != 3 {
		t.Fatalf("expansion after regeneration = %+v %v", exp, err)
	}
}

func findCharID(t *testing.T, ov Overview, name string) string {
	t.Helper()
	c, ok := findChar(ov, name)
	if !ok {
		t.Fatalf("missing character %q", name)
	}
	return c.ID
}

// Round 3.3: validity is transitive over the parent chain and
// cycle-safe.
func TestValidStoredDetailBeatTransitive(t *testing.T) {
	ov := Overview{
		Characters: []Character{{ID: "char1"}},
		Threads:    []Thread{{ID: "thread1"}},
		Beats:      []Beat{{ID: "beat1"}},
	}
	mk := func(id, parentSource, parentID string) store.StoredDetailBeat {
		return store.StoredDetailBeat{
			ID: id, ParentSource: parentSource, ParentID: parentID,
			CharacterIDs: []string{"char1"}, ThreadIDs: []string{},
		}
	}
	// Valid chain: leaf -> mid -> root -> overview beat.
	root := mk("root", store.BeatSourceOverview, "beat1")
	mid := mk("mid", store.BeatSourceDetail, "root")
	leaf := mk("leaf", store.BeatSourceDetail, "mid")
	chain := store.StoredDetail{Beats: []store.StoredDetailBeat{root, mid, leaf}}
	for _, b := range chain.Beats {
		if !validStoredDetailBeat(b, ov, chain) {
			t.Fatalf("valid chain beat %s rejected", b.ID)
		}
	}
	// Invalid grandparent (parent overview beat missing) poisons
	// the whole descendant chain even though their own refs are fine.
	badRoot := mk("root", store.BeatSourceOverview, "beat_nope")
	badChain := store.StoredDetail{Beats: []store.StoredDetailBeat{badRoot, mid, leaf}}
	for _, b := range badChain.Beats {
		if validStoredDetailBeat(b, ov, badChain) {
			t.Fatalf("beat %s under invalid grandparent accepted", b.ID)
		}
	}
	// Invalid grandparent via dangling participant.
	badRoot2 := mk("root", store.BeatSourceOverview, "beat1")
	badRoot2.CharacterIDs = []string{"char_nope"}
	badChain2 := store.StoredDetail{Beats: []store.StoredDetailBeat{badRoot2, mid, leaf}}
	if validStoredDetailBeat(leaf, ov, badChain2) {
		t.Fatal("leaf under participant-dangling grandparent accepted")
	}
	// Parent cycle invalidates both members (and terminates).
	cycA := mk("cycA", store.BeatSourceDetail, "cycB")
	cycB := mk("cycB", store.BeatSourceDetail, "cycA")
	cyc := store.StoredDetail{Beats: []store.StoredDetailBeat{cycA, cycB}}
	if validStoredDetailBeat(cycA, ov, cyc) || validStoredDetailBeat(cycB, ov, cyc) {
		t.Fatal("cyclic beats accepted")
	}
}

// M1 regression: a totally-empty detail candidate (no beats, events
// or thread updates) with no existing detail at the limit is
// rejected pre-commit — the stage stays failed/retryable and the
// snapshot revision is unchanged — and the same request succeeds
// on retry with a grounded candidate.
func TestEmptyDetailCandidateRejectedBeforeCommit(t *testing.T) {
	const empty = `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
	ft := &fakeTransport{handler: combinedHandler(t, empty)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	parent := ovRes.Overview.Beats[2]
	snapBefore, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil {
		t.Fatal(err)
	}
	req := DetailRequest{ParentBeatID: parent.ID, RangeLo: 1, RangeHi: 4}
	if _, err := h.svc.RunDetail(ctx, "alice", analysisID, session, req); !errors.Is(err, savant.ErrOutput) {
		t.Fatalf("empty candidate err = %v, want savant.ErrOutput", err)
	}
	projections, err := h.db.StageProjections(ctx, "alice", analysisID, BeatsStageName, 0)
	if err != nil || len(projections) != 0 {
		t.Fatalf("empty candidate committed a beats stage: %v %v", projections, err)
	}
	snapAfter, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || snapAfter.Revision != snapBefore.Revision {
		t.Fatalf("empty candidate moved snapshot revision %d -> %d", snapBefore.Revision, snapAfter.Revision)
	}
	rows, err := h.db.StageJobs(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	foundFailed := false
	for _, row := range rows {
		if row.Stage == BeatsStageName {
			if row.Revision != 0 || row.Status != store.StageFailed {
				t.Fatalf("empty candidate stage row = %+v, want failed/uncommitted", row)
			}
			foundFailed = true
		}
	}
	if !foundFailed {
		t.Fatal("no beats stage row recorded for the rejected candidate")
	}

	// Retry the identical request with a grounded candidate: the
	// failed stage is retryable and now commits.
	ft.handler = combinedHandler(t, mustJSONDetail(t, wholeDetailCandidate()))
	res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, req)
	if err != nil {
		t.Fatal("retry with grounded candidate failed: ", err)
	}
	if len(res.Detail.Beats) != 3 {
		t.Fatalf("retry detail beats = %+v", res.Detail.Beats)
	}
}

// M1 preservation: once detail exists at the limit, an empty
// increment for another range is legitimate — it commits as the
// record that the range was checked and leaves recorded detail
// unchanged (recording is a no-op rather than an Upsert failure).
func TestEmptyDetailIncrementPreservedWhenDetailExists(t *testing.T) {
	detail := mustJSONDetail(t, wholeDetailCandidate())
	ft := &fakeTransport{handler: combinedHandler(t, detail)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	parent := ovRes.Overview.Beats[2]
	if _, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		ParentBeatID: parent.ID, RangeLo: 1, RangeHi: 4,
	}); err != nil {
		t.Fatal(err)
	}
	const empty = `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
	ft.handler = combinedHandler(t, empty)
	res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		ParentBeatID: parent.ID, RangeLo: 1, RangeHi: 1,
	})
	if err != nil {
		t.Fatal("empty increment over existing detail must succeed: ", err)
	}
	if len(res.Detail.Beats) != 0 {
		t.Fatalf("empty increment reported beats: %+v", res.Detail.Beats)
	}
	exp, err := h.svc.Expand(ctx, "alice", analysisID, 0, parent.ID)
	if err != nil || len(exp.Children) != 3 {
		t.Fatalf("existing detail changed by empty increment: %+v %v", exp, err)
	}
}

func TestDetailDropsSingleUnverifiedEvent(t *testing.T) {
	cand := wholeDetailCandidate()
	cand.Events[0].Quote = "There was a phantom ship at the quay."
	raw := mustJSONDetail(t, cand)
	ft := &fakeTransport{handler: combinedHandler(t, raw)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatalf("single bad event rejected whole detail: %v", err)
	}
	if len(res.Detail.Beats) != 3 || len(res.Detail.Events) != 0 {
		t.Fatalf("got %d beats, %d events; want 3 beats, 0 events", len(res.Detail.Beats), len(res.Detail.Events))
	}
	if res.EvidenceCounts.Exact != 4 || res.EvidenceCounts.Rejected != 0 {
		t.Fatalf("published EvidenceCounts = %+v, want Exact=4 Rejected=0", res.EvidenceCounts)
	}
	doc, err := h.db.Document(ctx, "alice", h.workIDOf(t, analysisID))
	if err != nil {
		t.Fatal(err)
	}
	reg := buildRegistry(ovRes.Overview, nil, nil, nil)
	_, _, candCounts, err := parseDetailCandidate(analysisID, reg, doc, 4, 1, 4, 0, []byte(raw))
	if err != nil || candCounts.Rejected != 1 {
		t.Fatalf("parseDetailCandidate counts=%+v err=%v, want Rejected=1", candCounts, err)
	}
}

func TestDetailDropsUnverifiedBeatAndCascades(t *testing.T) {
	cand := wholeDetailCandidate()
	// Drop db2: its thread_link (thread1 -> db2) must cascade out cleanly.
	cand.Beats[1].Quote = "Nobody ever crossed on the Heron."
	raw := mustJSONDetail(t, cand)
	ft := &fakeTransport{handler: combinedHandler(t, raw)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatalf("single bad beat rejected whole detail: %v", err)
	}
	if len(res.Detail.Beats) != 2 || len(res.Detail.Events) != 1 || len(res.Detail.ThreadUpdates) != 1 {
		t.Fatalf("got beats=%d events=%d updates=%d, want 2/1/1", len(res.Detail.Beats), len(res.Detail.Events), len(res.Detail.ThreadUpdates))
	}
	for _, b := range res.Detail.Beats {
		if b.LocalKey == "db2" {
			t.Fatalf("dropped beat db2 survived: %+v", b)
		}
	}
	for _, l := range res.Detail.ThreadLinks {
		if l.BeatSource == store.BeatSourceDetail && l.BeatID == "" {
			t.Fatalf("broken link: %+v", l)
		}
	}
	if res.EvidenceCounts.Exact != 4 || res.EvidenceCounts.Rejected != 0 {
		t.Fatalf("published EvidenceCounts = %+v, want Exact=4 Rejected=0", res.EvidenceCounts)
	}
	doc, err := h.db.Document(ctx, "alice", h.workIDOf(t, analysisID))
	if err != nil {
		t.Fatal(err)
	}
	reg := buildRegistry(ovRes.Overview, nil, nil, nil)
	_, candOut, candCounts, err := parseDetailCandidate(analysisID, reg, doc, 4, 1, 4, 0, []byte(raw))
	if err != nil || candCounts.Rejected != 1 {
		t.Fatalf("parseDetailCandidate counts=%+v err=%v, want Rejected=1", candCounts, err)
	}
	if len(candOut.ThreadLinks) != 1 || candOut.ThreadLinks[0].BeatRef != "beat2" {
		t.Fatalf("candOut.ThreadLinks = %+v, want dropped db2 link removed", candOut.ThreadLinks)
	}
}

func TestDetailDropsUnverifiedThreadUpdate(t *testing.T) {
	cand := wholeDetailCandidate()
	cand.ThreadUpdates[0] = candThreadUpdate{
		ThreadRef: "thread1", Status: "resolved", ResolvedChapter: 3,
		Quote: "The harbour ledger burned in the storm.", Chapter: 3,
	}
	raw := mustJSONDetail(t, cand)
	ft := &fakeTransport{handler: combinedHandler(t, raw)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatalf("bad thread update rejected whole detail: %v", err)
	}
	if len(res.Detail.Beats) != 3 || len(res.Detail.ThreadUpdates) != 0 {
		t.Fatalf("got %d beats, %d updates; want 3 beats, 0 updates", len(res.Detail.Beats), len(res.Detail.ThreadUpdates))
	}
	if res.EvidenceCounts.Exact != 4 || res.EvidenceCounts.Rejected != 0 {
		t.Fatalf("published EvidenceCounts = %+v, want Exact=4 Rejected=0", res.EvidenceCounts)
	}
	doc, err := h.db.Document(ctx, "alice", h.workIDOf(t, analysisID))
	if err != nil {
		t.Fatal(err)
	}
	reg := buildRegistry(ovRes.Overview, nil, nil, nil)
	_, _, candCounts, err := parseDetailCandidate(analysisID, reg, doc, 4, 1, 4, 0, []byte(raw))
	if err != nil || candCounts.Rejected != 1 {
		t.Fatalf("parseDetailCandidate counts=%+v err=%v, want Rejected=1", candCounts, err)
	}
}

func TestDetailDropsAmbiguousQuote(t *testing.T) {
	src := []byte("Chapter 1. Start\n\nMina walked home.\n\nChapter 2. Again\n\nMina walked home.\n")
	doc, err := ingest.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	ov := Overview{
		Characters: []Character{{ID: "c-mina", Name: "Mina"}},
		Beats:      []Beat{{ID: "b1", Title: "Start"}},
		Threads:    []Thread{{ID: "t1", Title: "Walk"}},
	}
	reg := buildRegistry(ov, nil, nil, nil)
	cand := candDetail{
		Beats: []candDetailBeat{
			{
				Key: "b-ambig", Title: "Ambiguous walk", Kind: "discovery", Importance: "major",
				CharacterRefs: []string{"char1"}, ThreadRefs: []string{"thread1"},
				Quote: "Mina walked home.",
			},
			{
				Key: "b-unique", Title: "First walk", Kind: "turning_point", Importance: "major",
				Chapter: 1, RevealChapter: 1,
				CharacterRefs: []string{"char1"}, ThreadRefs: []string{"thread1"},
				Quote: "Mina walked home.",
			},
		},
		Events:        []candDetailEvent{},
		ThreadLinks:   []candThreadLink{{ThreadRef: "thread1", BeatRef: "b-ambig"}},
		ThreadUpdates: []candThreadUpdate{},
	}
	raw := mustJSONDetail(t, cand)
	parsed, candOut, counts, err := parseDetailCandidate("ana1", reg, doc, 2, 1, 2, 0, []byte(raw))
	if err != nil {
		t.Fatalf("ambiguous item should drop rather than reject all: %v", err)
	}
	if len(parsed.beats) != 1 || parsed.beats[0].cand.Key != "b-unique" || len(candOut.ThreadLinks) != 0 || counts.Ambiguous != 1 {
		t.Fatalf("beats=%+v links=%+v counts=%+v", parsed.beats, candOut.ThreadLinks, counts)
	}
}

func (h *harness) workIDOf(t *testing.T, analysisID string) string {
	t.Helper()
	snap, err := h.db.Snapshot(t.Context(), "alice", analysisID)
	if err != nil {
		t.Fatal(err)
	}
	return snap.WorkID
}

// assertSafeDetail checks that a published detail view holds only
// grounded items inside 1..hi, with no character, beat or thread the
// caller's overview does not know, and at most one event per beat.
func assertSafeDetail(t *testing.T, d DetailView, ov Overview, hi int) {
	t.Helper()
	chars := map[string]bool{}
	for _, c := range ov.Characters {
		chars[c.ID] = true
	}
	threads := map[string]bool{}
	for _, th := range ov.Threads {
		threads[th.ID] = true
	}
	beats := map[string]bool{}
	for _, b := range d.Beats {
		beats[b.ID] = true
		if b.Passage == nil || b.Passage.Chapter < 1 || b.Passage.Chapter > hi {
			t.Fatalf("beat outside 1..%d or ungrounded: %+v", hi, b)
		}
		if b.RevealChapter < b.Passage.Chapter || b.RevealChapter > hi || b.ChronologyChapter > hi {
			t.Fatalf("beat reveal or chronology out of bounds: %+v", b)
		}
		if strings.Contains(b.Quote, "Lúcia") || strings.Contains(b.Quote, "silver moon") {
			t.Fatalf("beat carries a hidden or invented quote: %+v", b)
		}
		for _, id := range b.CharacterIDs {
			if !chars[id] {
				t.Fatalf("beat names a character outside the cast: %+v", b)
			}
		}
		for _, id := range b.ThreadIDs {
			if !threads[id] {
				t.Fatalf("beat names an unknown thread: %+v", b)
			}
		}
	}
	seen := map[string]bool{}
	for _, e := range d.Events {
		if !beats[e.BeatID] || seen[e.BeatID] {
			t.Fatalf("event for an unknown beat or a second event: %+v", e)
		}
		seen[e.BeatID] = true
		if e.Passage == nil || e.Passage.Chapter > hi {
			t.Fatalf("event outside 1..%d or ungrounded: %+v", hi, e)
		}
	}
	for _, u := range d.ThreadUpdates {
		if !threads[u.ThreadID] || u.ResolvedChapter > hi {
			t.Fatalf("thread update out of bounds: %+v", u)
		}
		if u.Status == string(ThreadResolved) && (u.Passage == nil || u.ResolvedChapter < u.Passage.Chapter) {
			t.Fatalf("resolution revealed before its evidence: %+v", u)
		}
	}
}

// A faulty first event or update must not take the slot a later valid
// one for the same beat or thread would fill.
func TestDetailFaultyFirstEventAndUpdateKeepLaterValidOnes(t *testing.T) {
	cand := wholeDetailCandidate()
	badEvent := cand.Events[0]
	badEvent.Key = "e9"
	badEvent.Quote = "There was a phantom ship at the quay."
	cand.Events = append([]candDetailEvent{badEvent}, cand.Events...)
	badUpdate := cand.ThreadUpdates[0]
	badUpdate.Status = "resolved"
	badUpdate.ResolvedChapter = 3
	badUpdate.Quote = "The harbour ledger burned in the storm."
	badUpdate.Chapter = 3
	cand.ThreadUpdates = append([]candThreadUpdate{badUpdate}, cand.ThreadUpdates...)
	raw := mustJSONDetail(t, cand)
	h := newHarness(t, &fakeTransport{handler: combinedHandler(t, raw)})
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Detail.Events) != 1 || res.Detail.Events[0].LocalKey != "e1" {
		t.Fatalf("events = %+v, want the valid e1 kept", res.Detail.Events)
	}
	if len(res.Detail.ThreadUpdates) != 1 || res.Detail.ThreadUpdates[0].Status != store.ThreadOpen {
		t.Fatalf("updates = %+v, want the valid open update kept", res.Detail.ThreadUpdates)
	}
}

// Thread links written with untidy refs (".thread1", "#db2") count for
// the identical-replay check exactly like clean ones.
func TestDetailUntidyLinkRefsReplayCleanly(t *testing.T) {
	cand := wholeDetailCandidate()
	// db3 lists no thread itself, so only the link ties it to thread1.
	cand.ThreadLinks = append(cand.ThreadLinks, candThreadLink{ThreadRef: "thread1", BeatRef: "db3"})
	for i := range cand.ThreadLinks {
		cand.ThreadLinks[i].ThreadRef = "." + cand.ThreadLinks[i].ThreadRef
		cand.ThreadLinks[i].BeatRef = "#" + cand.ThreadLinks[i].BeatRef
	}
	raw := mustJSONDetail(t, cand)
	h := newHarness(t, &fakeTransport{handler: combinedHandler(t, raw)})
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{RangeLo: 1, RangeHi: 4}); err != nil {
		t.Fatal(err)
	}
	stored, err := h.db.Detail(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := h.db.Document(ctx, "alice", h.workIDOf(t, analysisID))
	if err != nil {
		t.Fatal(err)
	}
	reg := buildRegistry(ovRes.Overview, stored.Beats, stored.Events, nil)
	if _, _, _, err := parseDetailCandidate(analysisID, reg, doc, 4, 1, 4, 0, []byte(raw)); err != nil {
		t.Fatalf("replay of untidy link refs failed: %v", err)
	}
}

// requestTask returns the task text of one recorded provider request
// body: the request input is itself a JSON object carrying "task".
func requestTask(t *testing.T, body string) string {
	t.Helper()
	var req struct {
		Input string `json:"input"`
	}
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		t.Fatal(err)
	}
	var in struct {
		Task string `json:"task"`
	}
	if err := json.Unmarshal([]byte(req.Input), &in); err != nil {
		t.Fatal(err)
	}
	return in.Task
}

// shapeADetailCandidate is the first failed Mahabharata reply shape
// (issue #150): every quote and anchor is a bare comma. No item can be
// verified, so the candidate records nothing.
func shapeADetailCandidate() candDetail {
	c := wholeDetailCandidate()
	for i := range c.Beats {
		c.Beats[i].Quote, c.Beats[i].Before, c.Beats[i].After = ",", ",", ","
	}
	c.Events[0].Quote, c.Events[0].Before = ",", ","
	c.ThreadUpdates[0].Quote, c.ThreadUpdates[0].Before = ",", ","
	return c
}

// shapeBDetailCandidate is the second failed reply shape: the quote was
// moved into before/after with a leading ':'. db1-db3 name real book
// text (one through "after"), db4 names text that is not in the book.
func shapeBDetailCandidate() candDetail {
	c := wholeDetailCandidate()
	c.Beats[0].Quote, c.Beats[0].Before = ",", `:"On the final crossing of the Heron, exactly six passengers came home."`
	c.Beats[1].Quote, c.Beats[1].After = ",", `:"On the final crossing of the Heron, exactly seven passengers came home."`
	c.Beats[2].Quote, c.Beats[2].Before = ",", `:"The girl reached back to help her."`
	c.Beats = append(c.Beats, candDetailBeat{
		Key: "db4", Title: "A phantom beat", Kind: "other", Importance: "minor",
		Chapter: 4, RevealChapter: 4, ChronologyChapter: 0,
		CharacterRefs: []string{}, ThreadRefs: []string{},
		Quote: ",", Before: `:"There was a phantom ship at the quay."`,
	})
	c.Events[0].Quote, c.Events[0].Before = ",", `:"On the final crossing of the Heron, exactly six passengers came home."`
	c.ThreadUpdates[0].Quote, c.ThreadUpdates[0].Before = ",", `:"On the final crossing of the Heron, exactly six passengers came home."`
	return c
}

func TestDetailAnchorRepairs(t *testing.T) {
	cases := []struct {
		name, quote, before, after string
		want                       []string
	}{
		{"colon and quotes in before", ",", `:"Bhishma said,"`, "", []string{"Bhishma said,"}},
		{"colon in after", "", "", `: "Mina opened the ferry office."`, []string{"Mina opened the ferry office."}},
		{"usable quote is left alone", "real words", `:"other words"`, "", nil},
		{"anchor without colon is not a quote", ",", "plain context", "", nil},
		{"punctuation-only anchor is not a quote", ",", `:" , "`, "", nil},
		{"same anchor twice is one candidate", ",", `:"Mina opened the ferry office."`, `:"Mina opened the ferry office."`, []string{"Mina opened the ferry office."}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := detailAnchorRepairs(tc.quote, tc.before, tc.after)
			if len(got) != len(tc.want) {
				t.Fatalf("repairs = %q, want %q", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("repairs = %q, want %q", got, tc.want)
				}
			}
		})
	}
}

// Shape A: a reply of bare separators drops every item and fails the
// stage as an output error, committing nothing.
func TestDetailDropsReplyOfBareSeparators(t *testing.T) {
	raw := mustJSONDetail(t, shapeADetailCandidate())
	ft := &fakeTransport{handler: combinedHandler(t, raw)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	snapBefore, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{RangeLo: 1, RangeHi: 4})
	if !errors.Is(err, savant.ErrOutput) {
		t.Fatalf("bare-separator reply err = %v, want savant.ErrOutput", err)
	}
	if !strings.Contains(err.Error(), "adds no beats") {
		t.Fatalf("err = %v, want the empty-candidate error", err)
	}
	projections, err := h.db.StageProjections(ctx, "alice", analysisID, BeatsStageName, 0)
	if err != nil || len(projections) != 0 {
		t.Fatalf("bare-separator reply committed a beats stage: %v %v", projections, err)
	}
	snapAfter, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || snapAfter.Revision != snapBefore.Revision {
		t.Fatalf("bare-separator reply moved snapshot revision %d -> %d", snapBefore.Revision, snapAfter.Revision)
	}
}

// Shape B: a ':'-prefixed quote in an anchor is repaired and kept only
// when it verifies exactly; an unverifiable one is dropped as before.
func TestDetailRepairsQuoteMovedIntoAnchor(t *testing.T) {
	raw := mustJSONDetail(t, shapeBDetailCandidate())
	ft := &fakeTransport{handler: combinedHandler(t, raw)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatal(err)
	}
	wantQuote := map[string]string{
		"db1": "On the final crossing of the Heron, exactly six passengers came home.",
		"db2": "On the final crossing of the Heron, exactly seven passengers came home.",
		"db3": "The girl reached back to help her.",
	}
	if len(res.Detail.Beats) != len(wantQuote) {
		t.Fatalf("beats = %+v, want the three verified repairs", res.Detail.Beats)
	}
	for _, b := range res.Detail.Beats {
		if want, ok := wantQuote[b.LocalKey]; !ok || b.Quote != want {
			t.Fatalf("beat %q quote = %q, want a verified repair %q", b.LocalKey, b.Quote, want)
		}
	}
	// The published projection carries the repaired quote with no
	// anchors: the ':'-prefixed originals are never stored.
	proj, _, err := h.db.StageProjection(ctx, "alice", analysisID, BeatsStageName, 0)
	if err != nil {
		t.Fatal(err)
	}
	var pub PublishedDetail
	if err := json.Unmarshal(proj, &pub); err != nil {
		t.Fatal(err)
	}
	for _, b := range pub.Beats {
		if b.Before != "" || b.After != "" {
			t.Fatalf("repaired beat %q kept unverified anchors: before=%q after=%q", b.LocalKey, b.Before, b.After)
		}
	}
	if len(res.Detail.Events) != 1 || res.Detail.Events[0].Quote != wantQuote["db1"] {
		t.Fatalf("event not repaired: %+v", res.Detail.Events)
	}
	if len(res.Detail.ThreadUpdates) != 1 || res.Detail.ThreadUpdates[0].EvidenceID == "" ||
		res.Detail.ThreadUpdates[0].Passage == nil {
		t.Fatalf("thread update not repaired: %+v", res.Detail.ThreadUpdates)
	}
	// Three repaired beats, the repaired event and update: five exact.
	// The phantom anchor was a rejected attempt and never a kept quote,
	// so it is absent above and adds nothing to the published counts.
	if res.EvidenceCounts.Exact != 5 {
		t.Fatalf("EvidenceCounts = %+v, want Exact=5", res.EvidenceCounts)
	}
	for _, b := range res.Detail.Beats {
		if b.LocalKey == "db4" {
			t.Fatalf("unverified repair kept: %+v", b)
		}
	}
}

// Option: restating the quote rule changes the task text and the stage
// key, so the retry neither reuses nor poisons the failed answer's key.
func TestDetailQuoteRuleRestatedChangesTaskAndKey(t *testing.T) {
	ft := &fakeTransport{handler: combinedHandler(t, mustJSONDetail(t, wholeDetailCandidate()))}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{RangeLo: 1, RangeHi: 4}); err != nil {
		t.Fatal(err)
	}
	baseCalls := ft.count()
	baseTask := requestTask(t, ft.body(baseCalls-1))
	if strings.Contains(baseTask, "Quote rule:") {
		t.Fatalf("default task text already carries the retry rule: %q", baseTask)
	}

	res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		RangeLo: 1, RangeHi: 4, BeatsQuoteRuleRestated: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != baseCalls+1 || res.CacheHit {
		t.Fatalf("quote-rule retry replayed the default key: calls=%d cacheHit=%v", ft.count(), res.CacheHit)
	}
	task := requestTask(t, ft.body(ft.count()-1))
	if !strings.Contains(task, detailQuoteRule) {
		t.Fatalf("task text does not carry the restated rule: %q", task)
	}
	if strings.Index(task, detailQuoteRule) < strings.Index(task, "Return new beats") {
		t.Fatalf("restated rule is not at the end of the task text: %q", task)
	}
	// The retry's own key is stable: repeating it is a cache hit.
	if _, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		RangeLo: 1, RangeHi: 4, BeatsQuoteRuleRestated: true,
	}); err != nil {
		t.Fatal(err)
	}
	if ft.count() != baseCalls+1 {
		t.Fatalf("repeat of the quote-rule request dispatched again: calls=%d", ft.count())
	}
}

// Option: a smaller item bound asks for fewer beats, cuts the rest (and
// their events) before parsing, and gets its own stage key. A bound
// outside 1..MaxDetailBeats is refused before any provider call.
func TestDetailMaxItemsOption(t *testing.T) {
	cand := wholeDetailCandidate()
	cand.Events = append(cand.Events, candDetailEvent{
		Key: "e2", BeatKey: "db3", Title: "The girl helps Mina aboard",
		Quote: "The girl reached back to help her.", Chapter: 3,
	})
	ft := &fakeTransport{handler: combinedHandler(t, mustJSONDetail(t, cand))}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	base, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(base.Detail.Beats) != 3 || len(base.Detail.Events) != 2 {
		t.Fatalf("base detail = %d beats, %d events; want 3/2", len(base.Detail.Beats), len(base.Detail.Events))
	}
	baseCalls := ft.count()
	res, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		RangeLo: 1, RangeHi: 4, BeatsMaxItems: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != baseCalls+1 || res.CacheHit {
		t.Fatalf("bounded retry replayed the default key: calls=%d cacheHit=%v", ft.count(), res.CacheHit)
	}
	if len(res.Detail.Beats) != 2 || len(res.Detail.Events) != 1 {
		t.Fatalf("bounded detail = %d beats, %d events; want 2/1 (db3 and its event cut)",
			len(res.Detail.Beats), len(res.Detail.Events))
	}
	for _, b := range res.Detail.Beats {
		if b.LocalKey != "db1" && b.LocalKey != "db2" {
			t.Fatalf("bounded detail kept %q past the bound", b.LocalKey)
		}
	}
	task := requestTask(t, ft.body(ft.count()-1))
	if !strings.Contains(task, "Return at most 2 new beats.") {
		t.Fatalf("bounded task text missing the item bound: %q", task)
	}
	before := ft.count()
	if _, err := h.svc.RunDetail(ctx, "alice", analysisID, session, DetailRequest{
		RangeLo: 1, RangeHi: 4, BeatsMaxItems: MaxDetailBeats + 1,
	}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("oversized bound err = %v, want store.ErrInvalid", err)
	}
	if ft.count() != before {
		t.Fatalf("invalid bound dispatched a provider call: calls=%d", ft.count())
	}
}
