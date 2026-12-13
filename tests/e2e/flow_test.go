package e2e_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/atlas"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/store"
	"github.com/nrynss/sagabreaker/tests/e2e"
)

type offlineTransport struct{}

func (offlineTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("offline: network transport must not be used")
}

func mustStatus(t *testing.T, w *httptest.ResponseRecorder, want int, what string) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("%s: status %d, want %d: %s", what, w.Code, want, w.Body.String())
	}
}

func decodeJSON[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %T: %v: %s", v, err, w.Body.String())
	}
	return v
}

type atlasOverviewResp struct {
	ThroughChapter  int                    `json:"through_chapter"`
	ThroughResolved int                    `json:"through_resolved_chapter"`
	Partial         bool                   `json:"partial"`
	Revision        int64                  `json:"revision"`
	Overview        *atlas.Overview        `json:"overview"`
	DetailBeats     []atlas.StoryBeat      `json:"detail_beats"`
	Scenes          []atlas.SceneView      `json:"scenes"`
	Relations       *atlas.RelationsView   `json:"relations"`
	Stages          []analysis.StageStatus `json:"stages"`
}

func charByName(t *testing.T, chars []atlas.Character, name string) atlas.Character {
	t.Helper()
	for _, c := range chars {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("character %q not in cast %v", name, charNames(chars))
	return atlas.Character{}
}

func charNames(chars []atlas.Character) []string {
	out := make([]string, len(chars))
	for i, c := range chars {
		out[i] = c.Name
	}
	return out
}

func newHarness(t *testing.T, provider *e2e.FixtureProvider) *e2e.Harness {
	t.Helper()
	h, err := e2e.NewHarness(t.TempDir(), provider)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return h
}

// disconnectRecorder cancels the request context as soon as the
// handler writes headers, simulating a client going away mid-stream.
type disconnectRecorder struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w *disconnectRecorder) WriteHeader(code int) {
	w.ResponseRecorder.WriteHeader(code)
	w.cancel()
}

func (w *disconnectRecorder) Flush() { w.ResponseRecorder.Flush() }

// TestFullReaderFlowBellBook exercises the complete offline reader
// path on the Bell Book fixture at a restricted limit (through
// chapter 2), then contrasts the whole-work view, then deletes.
func TestFullReaderFlowBellBook(t *testing.T) {
	original := http.DefaultTransport
	http.DefaultTransport = offlineTransport{}
	defer func() { http.DefaultTransport = original }()

	text, err := e2e.LoadBellText()
	if err != nil {
		t.Fatal(err)
	}
	spec := e2e.BellBookSpec(text)
	started := make(chan struct{})
	release := make(chan struct{})
	provider := e2e.NewFixtureProvider(spec)
	provider.BlockStream = release
	provider.StreamStarted = started
	h := newHarness(t, provider)

	mark := h.RecordedLen()
	_ = mark
	book, err := h.Upload(text, 2)
	if err != nil {
		t.Fatal(err)
	}
	if book.Through != 2 || book.Revision != 2 {
		t.Fatalf("restricted upload = %+v, want through 2 revision 2", book)
	}

	// Immediate question BEFORE any atlas extraction, with a
	// mid-stream listener disconnect and a reconnect.
	qid, _, err := h.Ask(book.ID, book.Session, book.Revision, "Where is Teo?", "bell-q1")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("provider question never started")
	}
	running, err := h.Question(qid)
	if err != nil {
		t.Fatal(err)
	}
	if running.State != "running" || running.Answer != "" {
		t.Fatalf("mid-stream snapshot = %+v, want running with no answer yet", running)
	}
	// Disconnect the SSE listener mid-answer: subscribing, then the
	// client goes away. Generation must survive and no second
	// provider call may happen on reconnect.
	ctx, cancel := context.WithCancel(h.Context())
	req := httptest.NewRequestWithContext(ctx, "GET", "/questions/"+qid+"/events", nil)
	req.AddCookie(h.Cookie())
	rec := &disconnectRecorder{ResponseRecorder: httptest.NewRecorder(), cancel: cancel}
	done := make(chan struct{})
	go func() {
		h.Mux.ServeHTTP(rec, req)
		// This serve bypasses Harness.Do, so record it into the
		// same recorded-responses list (body + all headers) before
		// signalling completion: the restricted marker sweep below
		// must cover this disconnected stream too.
		h.RecordResponse("GET", "/questions/"+qid+"/events", rec.ResponseRecorder)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("events handler did not exit after listener disconnect")
	}
	// The disconnected stream is the most recently recorded response.
	if last := h.RecordedSince(h.RecordedLen() - 1); len(last) != 1 ||
		last[0].Method != "GET" || last[0].Path != "/questions/"+qid+"/events" {
		t.Fatalf("disconnected SSE stream was not recorded last: %+v", last)
	}
	close(release)
	complete, err := h.WaitQuestion(qid, "complete")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(complete.Answer, "Teo is still in Reykjavík") {
		t.Fatalf("answer = %q", complete.Answer)
	}
	if len(complete.Citations) != 1 || complete.Citations[0].Status != evidence.Exact || complete.Citations[0].Passage == nil {
		t.Fatalf("citations = %+v, want one exact", complete.Citations)
	}
	cit := complete.Citations[0].Passage
	if cit.Chapter != 2 {
		t.Fatalf("citation chapter = %d, want 2", cit.Chapter)
	}
	if got := provider.StreamCalls(); got != 1 {
		t.Fatalf("streaming provider calls = %d, want exactly 1 (reconnect must not re-pay)", got)
	}
	// Reconnect: terminal snapshot over GET only, still one call.
	ev := h.Events(qid)
	mustStatus(t, ev, 200, "reconnect events")
	if !strings.Contains(ev.Body.String(), "event: complete") {
		t.Fatalf("reconnect stream = %q", ev.Body.String())
	}
	if got := provider.StreamCalls(); got != 1 {
		t.Fatalf("provider calls after reconnect = %d, want 1", got)
	}
	// The citation opens in the source at the restricted revision.
	srcPath := fmt.Sprintf("/works/%s/sessions/%s/source?revision=%d&chapter=%d&start=%d&end=%d",
		book.ID, book.Session, book.Revision, cit.Chapter, cit.Original.Start, cit.Original.End)
	sw := h.Do("GET", srcPath, "", "", "")
	mustStatus(t, sw, 200, "citation source")
	var passage struct {
		Highlight string `json:"highlight"`
	}
	if err := json.Unmarshal(sw.Body.Bytes(), &passage); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(passage.Highlight, "Teo is still in Reykjavík") {
		t.Fatalf("citation highlight = %q", passage.Highlight)
	}

	// The late identity is not answerable at this limit.
	q2, _, err := h.Ask(book.ID, book.Session, book.Revision, "Who is Wren really?", "bell-q2")
	if err != nil {
		t.Fatal(err)
	}
	done2, err := h.WaitQuestion(q2, "complete")
	if err != nil {
		t.Fatal(err)
	}
	if done2.Answer != reader.Insufficient {
		t.Fatalf("restricted identity answer = %q, want insufficient-evidence text", done2.Answer)
	}

	analysisID, err := h.CreateAnalysis(book.ID)
	if err != nil {
		t.Fatal(err)
	}
	restricted, err := h.SeedOverview(analysisID, book.Session)
	if err != nil {
		t.Fatal(err)
	}
	if restricted.CacheHit {
		t.Fatal("first restricted overview must dispatch a provider call")
	}
	if len(restricted.Overview.Characters) != 3 {
		t.Fatalf("restricted cast = %v, want Mina/Wren/Teo", charNames(restricted.Overview.Characters))
	}
	mina := charByName(t, restricted.Overview.Characters, "Mina")
	wren := charByName(t, restricted.Overview.Characters, "Wren")
	teo := charByName(t, restricted.Overview.Characters, "Teo")
	_ = mina
	if len(restricted.Overview.Beats) != 1 || !strings.Contains(restricted.Overview.Beats[0].Quote, "exactly six passengers") {
		t.Fatalf("restricted beats = %+v, want the six-passenger beat only", restricted.Overview.Beats)
	}
	if len(restricted.Overview.Threads) != 1 {
		t.Fatalf("restricted threads = %+v", restricted.Overview.Threads)
	}
	overviewBeat := restricted.Overview.Beats[0]
	thread := restricted.Overview.Threads[0]
	// Replay is a cache hit with no provider call.
	callsBefore := provider.Calls()
	if again, err := h.SeedOverview(analysisID, book.Session); err != nil {
		t.Fatal(err)
	} else if !again.CacheHit {
		t.Fatal("restricted overview replay must be a cache hit")
	}
	if provider.Calls() != callsBefore {
		t.Fatal("overview replay dispatched a provider call")
	}

	// Scenes at chapter 2: Teo is mentioned, never present.
	scenesRes, err := h.SeedScenes(analysisID, book.Session, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(scenesRes.Scenes) != 1 {
		t.Fatalf("scenes = %+v, want one chapter-2 scene", scenesRes.Scenes)
	}
	scene := scenesRes.Scenes[0]
	roles := map[string]string{}
	for _, part := range scene.Participants {
		roles[part.CharacterName] = part.Role
	}
	if roles["Teo"] != "mention" || roles["Mina"] != "present" || roles["Wren"] != "present" {
		t.Fatalf("scene participant roles = %v, want Teo mention / Mina+Wren present", roles)
	}

	base := fmt.Sprintf("/works/%s/sessions/%s/atlas", book.ID, book.Session)
	atlasQ := "?analysis_id=" + analysisID
	get := func(path string, want int) *httptest.ResponseRecorder {
		w := h.Do("GET", path, "", "", "")
		mustStatus(t, w, want, "GET "+path)
		return w
	}
	// HTTP atlas reads (all provider-free).
	callsBefore = provider.Calls()
	ovw := get(base+atlasQ, 200)
	ov := decodeJSON[atlasOverviewResp](t, ovw)
	if ov.Overview == nil || ov.ThroughChapter != 2 || ov.ThroughResolved != 2 {
		t.Fatalf("HTTP restricted overview = %+v", ov)
	}
	if len(ov.Scenes) != 1 {
		t.Fatalf("HTTP overview scenes = %+v, want the seeded scene", ov.Scenes)
	}
	get(base+"/characters/"+teo.ID+atlasQ, 200)
	get(base+"/characters/"+wren.ID+atlasQ, 200)
	meetTeo := decodeJSON[struct {
		Scenes []atlas.SceneView `json:"scenes"`
	}](t, get(base+"/characters/"+teo.ID+"/meetings"+atlasQ, 200))
	if len(meetTeo.Scenes) != 0 {
		t.Fatalf("Teo meetings = %+v, want none (mention is not a meeting)", meetTeo.Scenes)
	}
	meetMina := decodeJSON[struct {
		Scenes []atlas.SceneView `json:"scenes"`
	}](t, get(base+"/characters/"+mina.ID+"/meetings"+atlasQ, 200))
	if len(meetMina.Scenes) != 1 {
		t.Fatalf("Mina meetings = %+v, want the chapter-2 scene", meetMina.Scenes)
	}
	get(base+"/scenes"+atlasQ, 200)
	get(base+"/scenes/"+scene.ID+atlasQ, 200)
	get(base+"/relations"+atlasQ, 200)
	get(base+"/threads/"+thread.ID+atlasQ, 200)
	get(base+"/beats/"+overviewBeat.ID+atlasQ, 200)
	mentionsBody := fmt.Sprintf(`{"analysis_id":%q,"text":"Lúcia Vale met Mina."}`, analysisID)
	mw := h.Do("POST", base+"/resolve-mentions", mentionsBody, "application/json", "")
	mustStatus(t, mw, 200, "resolve-mentions")
	if provider.Calls() != callsBefore {
		t.Fatalf("HTTP atlas reads dispatched provider calls: %d -> %d", callsBefore, provider.Calls())
	}

	// Interactive chapter expansion via detail POST: expand the
	// overview beat (parent detail), then promote chapter detail.
	scopeRev := book.Revision
	postDetail := func(key, body string) analysis.DetailJob {
		w := h.Do("POST", base+"/detail", body, "application/json", key)
		mustStatus(t, w, 202, "POST detail")
		return decodeJSON[analysis.DetailJob](t, w)
	}
	waitDetail := func(id string) analysis.DetailJob {
		deadline := time.Now().Add(15 * time.Second)
		for {
			job := decodeJSON[analysis.DetailJob](t, get(base+"/detail/"+id, 200))
			if analysis.DetailTerminal(job.Status) {
				return job
			}
			if time.Now().After(deadline) {
				t.Fatalf("detail job stuck at %s", job.Status)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	parentBody := fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d,"parent_beat_id":%q}`, analysisID, scopeRev, overviewBeat.ID)
	pjob := postDetail("bell-detail-parent", parentBody)
	if done := waitDetail(pjob.ID); done.Status != analysis.DetailCommitted {
		t.Fatalf("parent detail job = %+v, want committed", done)
	}
	exp := decodeJSON[atlas.Expansion](t, get(base+"/beats/"+overviewBeat.ID+"/expand"+atlasQ, 200))
	if exp.Parent.ID != overviewBeat.ID || len(exp.Children) != 1 {
		t.Fatalf("expansion = %+v, want one detail child", exp)
	}
	if exp.Children[0].Source != store.BeatSourceDetail || exp.Children[0].ParentID != overviewBeat.ID {
		t.Fatalf("detail child = %+v", exp.Children[0])
	}
	chapterBody := fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d,"chapter":2}`, analysisID, scopeRev)
	cjob := postDetail("bell-detail-chapter", chapterBody)
	if done := waitDetail(cjob.ID); done.Status != analysis.DetailCommitted {
		t.Fatalf("chapter detail job = %+v, want committed", done)
	}
	detailList := decodeJSON[struct {
		Beats []atlas.StoryBeat `json:"beats"`
	}](t, get(base+"/detail-beats"+atlasQ, 200))
	if len(detailList.Beats) != 2 {
		t.Fatalf("detail beats = %+v, want parent child + chapter beat", detailList.Beats)
	}
	// A committed-selection replay under a new key costs no call.
	callsBefore = provider.Calls()
	replayJob := postDetail("bell-detail-replay", chapterBody)
	if done := waitDetail(replayJob.ID); done.Status != analysis.DetailCommitted {
		t.Fatalf("replay detail job = %+v", done)
	}
	if provider.Calls() != callsBefore {
		t.Fatal("committed detail replay dispatched a provider call")
	}

	// Thread navigation in telling order.
	follow := decodeJSON[atlas.ThreadFollow](t, get(base+"/threads/"+thread.ID+"/follow"+atlasQ, 200))
	if len(follow.Entries) != 3 {
		t.Fatalf("thread follow entries = %+v, want overview + 2 detail beats", follow.Entries)
	}
	for i, e := range follow.Entries {
		if e.Ordinal != i || e.Beat.Passage == nil {
			t.Fatalf("follow entry %d = %+v", i, e)
		}
		if i > 0 {
			prev := follow.Entries[i-1].Beat.Passage
			cur := e.Beat.Passage
			ordered := prev.Chapter < cur.Chapter ||
				(prev.Chapter == cur.Chapter && prev.Original.Start <= cur.Original.Start)
			if !ordered {
				t.Fatalf("thread entries out of telling order at %d: %+v then %+v", i, prev, cur)
			}
		}
	}

	// Restricted recap, then a free replay and a stored GET.
	recapBase := fmt.Sprintf("/works/%s/sessions/%s/recap", book.ID, book.Session)
	recapBody := fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d}`, analysisID, scopeRev)
	rw := h.Do("POST", recapBase, recapBody, "application/json", "bell-recap")
	mustStatus(t, rw, 200, "POST recap")
	recap := decodeJSON[reader.Recap](t, rw)
	if recap.Mode != reader.RecapModeChapter || recap.ThroughChapter != 2 || recap.ThroughResolvedChapter != 2 {
		t.Fatalf("restricted recap geometry = %+v", recap)
	}
	totalStmts := len(recap.RecentEvents) + len(recap.LastAppearances) + len(recap.OpenThreads)
	if totalStmts == 0 {
		t.Fatalf("restricted recap is empty: %+v", recap)
	}
	for _, st := range append(append(append([]reader.RecapStatement{}, recap.RecentEvents...), recap.LastAppearances...), recap.OpenThreads...) {
		if st.Passage != nil && st.Passage.Chapter > 2 {
			t.Fatalf("restricted recap statement from future chapter: %+v", st.Passage)
		}
	}
	callsBefore = provider.Calls()
	rw2 := h.Do("POST", recapBase, recapBody, "application/json", "bell-recap")
	mustStatus(t, rw2, 200, "POST recap replay")
	gw := h.Do("GET", recapBase+"?analysis_id="+analysisID, "", "", "")
	mustStatus(t, gw, 200, "GET recap")
	if provider.Calls() != callsBefore {
		t.Fatal("recap replay/GET dispatched a provider call")
	}

	// Restricted sweep: every response recorded so far is a
	// restricted-view response; none may carry a future marker.
	if err := e2e.CheckNoMarkers(h.RecordedSince(0), spec.FutureMarkers); err != nil {
		t.Fatal(err)
	}
	for i, body := range provider.Bodies() {
		for _, m := range spec.FutureMarkers {
			if strings.Contains(string(body), m) {
				t.Fatalf("provider request %d (restricted phase) contained future marker %q", i, m)
			}
		}
	}

	// Whole-work contrast: the reveal is available at this limit.
	wholeBook, err := h.Open(book.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	wholeOv, err := h.SeedOverview(analysisID, wholeBook.Session)
	if err != nil {
		t.Fatal(err)
	}
	lucia := charByName(t, wholeOv.Overview.Characters, "Lúcia Vale")
	if len(lucia.Aliases) != 1 || lucia.Aliases[0].Name != "Wren" {
		t.Fatalf("whole-work Lucia aliases = %+v, want Wren", lucia.Aliases)
	}
	q3, _, err := h.Ask(book.ID, wholeBook.Session, wholeBook.Revision, "Who is Wren really?", "bell-q3")
	if err != nil {
		t.Fatal(err)
	}
	done3, err := h.WaitQuestion(q3, "complete")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(done3.Answer, "Lúcia Vale") {
		t.Fatalf("whole-work identity answer = %q", done3.Answer)
	}
	wholeRecapBase := fmt.Sprintf("/works/%s/sessions/%s/recap", book.ID, wholeBook.Session)
	wr := h.Do("POST", wholeRecapBase, fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d}`, analysisID, wholeBook.Revision), "application/json", "bell-recap-whole")
	mustStatus(t, wr, 200, "whole recap")
	wholeRecap := decodeJSON[reader.Recap](t, wr)
	if wholeRecap.Mode != reader.RecapModeEntireWork {
		t.Fatalf("whole recap mode = %q, want entire_work", wholeRecap.Mode)
	}
	if !strings.Contains(wr.Body.String(), "Lúcia Vale") {
		t.Fatalf("whole-work recap should be allowed the reveal: %s", wr.Body.String())
	}

	// Deletion (one pass; exhaustive semantics live in T6.1 tests):
	// reads 404 afterwards and nothing re-dispatches.
	callsBefore = provider.Calls()
	dw := h.Do("DELETE", "/works/"+book.ID, "", "", "")
	mustStatus(t, dw, 204, "DELETE work")
	for _, path := range []string{
		srcPath,
		base + atlasQ,
		"/questions/" + qid,
		recapBase + "?analysis_id=" + analysisID,
	} {
		w := h.Do("GET", path, "", "", "")
		mustStatus(t, w, 404, "GET after delete "+path)
	}
	askBody := fmt.Sprintf(`{"session_id":%q,"scope_revision":%d,"question":"Where is Teo?"}`, book.Session, book.Revision)
	aw := h.Do("POST", "/works/"+book.ID+"/questions", askBody, "application/json", "bell-after-delete")
	if aw.Code != 404 && aw.Code != 409 {
		t.Fatalf("ask after delete = %d, want 404: %s", aw.Code, aw.Body.String())
	}
	if provider.Calls() != callsBefore {
		t.Fatalf("reads after delete dispatched provider calls: %d -> %d", callsBefore, provider.Calls())
	}
	dw2 := h.Do("DELETE", "/works/"+book.ID, "", "", "")
	mustStatus(t, dw2, 204, "DELETE work repeat (idempotent)")
}

// TestDenseCastFlow exercises the generated dense-cast fixture:
// restricted prevalence of later-cast markers, shared-title
// ambiguity, mention vs meeting, the 20-character overview cap,
// and the late reveal at the whole-work limit.
func TestDenseCastFlow(t *testing.T) {
	spec := e2e.DenseStorySpec()
	provider := e2e.NewFixtureProvider(spec)
	h := newHarness(t, provider)

	book, err := h.Upload(spec.Text, 3)
	if err != nil {
		t.Fatal(err)
	}
	// Restricted identity question: insufficient evidence.
	qid, _, err := h.Ask(book.ID, book.Session, book.Revision, "Who is Sable really?", "dense-q1")
	if err != nil {
		t.Fatal(err)
	}
	done, err := h.WaitQuestion(qid, "complete")
	if err != nil {
		t.Fatal(err)
	}
	if done.Answer != reader.Insufficient {
		t.Fatalf("restricted Sable answer = %q, want insufficient", done.Answer)
	}

	analysisID, err := h.CreateAnalysis(book.ID)
	if err != nil {
		t.Fatal(err)
	}
	restricted, err := h.SeedOverview(analysisID, book.Session)
	if err != nil {
		t.Fatal(err)
	}
	// Chapters 1-3 introduce 15 people; all fit under the cap.
	if len(restricted.Overview.Characters) != 15 {
		t.Fatalf("restricted cast size = %d (%v), want 15", len(restricted.Overview.Characters), charNames(restricted.Overview.Characters))
	}
	mira := charByName(t, restricted.Overview.Characters, "Mira Castellan")
	jonah := charByName(t, restricted.Overview.Characters, "Jonah Pell")
	rosa := charByName(t, restricted.Overview.Characters, "Rosa Delgado")
	bram := charByName(t, restricted.Overview.Characters, "Bram Okafor")
	sable := charByName(t, restricted.Overview.Characters, "Sable")

	base := fmt.Sprintf("/works/%s/sessions/%s/atlas", book.ID, book.Session)
	atlasQ := "?analysis_id=" + analysisID
	// Shared title "Captain" stays ambiguous; full names resolve.
	body := fmt.Sprintf(`{"analysis_id":%q,"text":"Captain smiled at Rosa Delgado."}`, analysisID)
	mw := h.Do("POST", base+"/resolve-mentions", body, "application/json", "")
	mustStatus(t, mw, 200, "dense resolve-mentions")
	var mout struct {
		Mentions []analysis.ResolvedMention `json:"mentions"`
	}
	if err := json.Unmarshal(mw.Body.Bytes(), &mout); err != nil {
		t.Fatal(err)
	}
	if len(mout.Mentions) != 2 {
		t.Fatalf("mentions = %+v, want Captain + Rosa Delgado", mout.Mentions)
	}
	capt := mout.Mentions[0]
	if capt.Resolved || !capt.Ambiguous || len(capt.Candidates) != 2 {
		t.Fatalf("shared Captain mention = %+v, want unresolved with 2 candidates", capt)
	}
	candSet := map[string]bool{capt.Candidates[0]: true, capt.Candidates[1]: true}
	if !candSet[mira.ID] || !candSet[jonah.ID] {
		t.Fatalf("Captain candidates = %v, want both captains", capt.Candidates)
	}
	if !mout.Mentions[1].Resolved || mout.Mentions[1].CharacterID != rosa.ID {
		t.Fatalf("Rosa mention = %+v", mout.Mentions[1])
	}

	// Chapter-2 scene: Bram is mentioned, not present.
	if _, err := h.SeedScenes(analysisID, book.Session, 2, 2); err != nil {
		t.Fatal(err)
	}
	get := func(path string, want int) *httptest.ResponseRecorder {
		w := h.Do("GET", path, "", "", "")
		mustStatus(t, w, want, "GET "+path)
		return w
	}
	meetBram := decodeJSON[struct {
		Scenes []atlas.SceneView `json:"scenes"`
	}](t, get(base+"/characters/"+bram.ID+"/meetings"+atlasQ, 200))
	if len(meetBram.Scenes) != 0 {
		t.Fatalf("Bram meetings = %+v, want none (mention only)", meetBram.Scenes)
	}
	meetRosa := decodeJSON[struct {
		Scenes []atlas.SceneView `json:"scenes"`
	}](t, get(base+"/characters/"+rosa.ID+"/meetings"+atlasQ, 200))
	if len(meetRosa.Scenes) != 1 {
		t.Fatalf("Rosa meetings = %+v, want one", meetRosa.Scenes)
	}
	_ = sable

	// Restricted sweep over everything recorded so far, including
	// provider requests (their sources are the permitted prefix).
	if err := e2e.CheckNoMarkers(h.RecordedSince(0), spec.FutureMarkers); err != nil {
		t.Fatal(err)
	}
	for i, reqBody := range provider.Bodies() {
		for _, m := range spec.FutureMarkers {
			if strings.Contains(string(reqBody), m) {
				t.Fatalf("provider request %d (restricted phase) contained future marker %q", i, m)
			}
		}
	}

	// Whole work: the 20-character cap binds. 29 people exist in
	// the text; the overview detects the first 20 in story order
	// (priority people included) and misses the 9 introduced in
	// chapters 5-6. The reveal person is detected as Odette.
	wholeBook, err := h.Open(book.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	wholeOv, err := h.SeedOverview(analysisID, wholeBook.Session)
	if err != nil {
		t.Fatal(err)
	}
	if len(wholeOv.Overview.Characters) != 20 {
		t.Fatalf("whole cast size = %d, want the 20 cap", len(wholeOv.Overview.Characters))
	}
	odette := charByName(t, wholeOv.Overview.Characters, "Odette Marlowe")
	if len(odette.Aliases) != 1 || odette.Aliases[0].Name != "Sable" {
		t.Fatalf("Odette aliases = %+v, want Sable", odette.Aliases)
	}
	detected := map[string]bool{}
	for _, c := range wholeOv.Overview.Characters {
		detected[c.Name] = true
	}
	var missed []string
	for _, p := range spec.Persons {
		if !detected[p.WholeName] {
			missed = append(missed, p.WholeName)
		}
	}
	wantMissed := []string{"Marco Bianchi", "Nadia Sokolov", "Oscar Lindberg", "Paula Herrero", "Quentin Roche", "Ruth Adler", "Stefan Weiss", "Tessa Grant", "Umar Farouk"}
	if strings.Join(missed, ",") != strings.Join(wantMissed, ",") {
		t.Fatalf("missed (over-cap) cast = %v, want %v", missed, wantMissed)
	}
	// Whole-work identity question now resolves.
	q2, _, err := h.Ask(book.ID, wholeBook.Session, wholeBook.Revision, "Who is Sable really?", "dense-q2")
	if err != nil {
		t.Fatal(err)
	}
	done2, err := h.WaitQuestion(q2, "complete")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(done2.Answer, "Odette Marlowe") {
		t.Fatalf("whole-work Sable answer = %q", done2.Answer)
	}
}
