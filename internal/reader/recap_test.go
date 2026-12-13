package reader_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
	"github.com/nrynss/sagabreaker/prompts"
)

// recapTransport counts provider calls, records request bodies, and
// serves streaming (Q&A) or completed-JSON (stage) replies through
// the real Savant decoder.
type recapTransport struct {
	mu        sync.Mutex
	calls     int
	bodies    []string
	stream    []bool
	handler   func(body string, streaming bool) string
	streamErr error
}

func (f *recapTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	streaming := req.Header.Get("Accept") != "application/json"
	f.mu.Lock()
	f.calls++
	f.bodies = append(f.bodies, string(body))
	f.stream = append(f.stream, streaming)
	handler := f.handler
	streamErr := f.streamErr
	f.mu.Unlock()
	if streaming && streamErr != nil {
		return nil, streamErr
	}
	text := `{"claims":[]}`
	if handler != nil {
		text = handler(string(body), streaming)
	}
	if streaming {
		return response(text)
	}
	return recapCompleted(text), nil
}

func recapCompleted(text string) *http.Response {
	env := map[string]any{
		"id": "resp_local", "model": savant.Model, "status": "completed",
		"usage": map[string]any{
			"input_tokens": 100, "input_tokens_details": map[string]any{"cached_tokens": 80},
			"output_tokens": 24, "output_tokens_details": map[string]any{"reasoning_tokens": 18},
			"total_tokens": 124,
		},
		"output": []any{map[string]any{
			"type": "message", "status": "completed", "role": "assistant", "phase": "final_answer",
			"content": []any{map[string]any{"type": "output_text", "text": text}},
		}},
	}
	raw, _ := json.Marshal(env)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"req_local"}},
		Body:       io.NopCloser(strings.NewReader(string(raw))),
	}
}

func (f *recapTransport) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *recapTransport) body(i int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bodies[i]
}

func (f *recapTransport) allBodies() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.bodies, "\n")
}

type fakeAtlas struct {
	mu        sync.Mutex
	throughs  []int
	byThrough map[int]reader.AtlasProjection
}

func (f *fakeAtlas) Atlas(_ context.Context, _, _ string, through int) (reader.AtlasProjection, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.throughs = append(f.throughs, through)
	if p, ok := f.byThrough[through]; ok {
		return p, nil
	}
	return reader.AtlasProjection{}, store.ErrNotFound
}

func (f *fakeAtlas) seen() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.throughs...)
}

func setupRecap(t *testing.T, db *store.Store, ft *recapTransport, src reader.AtlasSource) (*reader.Reader, *reader.RecapService) {
	t.Helper()
	r := reader.New(db)
	rates, err := store.NewRates(savant.Model, 10, 1, 20)
	check(t, err)
	admission, err := analysis.NewAdmission(db, analysis.AdmissionConfig{
		Provider: savant.Config{APIKey: "offline", Transport: ft}, Rates: rates, Slots: 2, PerMinute: 60000,
	})
	check(t, err)
	cache, err := analysis.OpenCache(t.Context(), db)
	check(t, err)
	stages := analysis.NewStages(db, admission, cache, nil)
	return r, reader.NewRecapService(r, stages, admission, src)
}

func resolveBellQuote(t *testing.T, db *store.Store, workID string, through int, quote string, chapter int) *evidence.Passage {
	t.Helper()
	doc, err := db.Document(t.Context(), owner, workID)
	check(t, err)
	res, err := evidence.Resolve(doc, through, evidence.Candidate{Quote: quote, Chapter: chapter})
	check(t, err)
	if res.Status != evidence.Exact || res.Passage == nil {
		t.Fatalf("quote %q did not resolve exact at through %d: %s", quote, through, res.Status)
	}
	return res.Passage
}

const sixQuote = "On the final crossing of the Heron, exactly six passengers came home."

func restrictedProjection(t *testing.T, db *store.Store, workID string) reader.AtlasProjection {
	t.Helper()
	minaFirst := resolveBellQuote(t, db, workID, 2, "Mina opened the ferry office for the first time in eleven years.", 1)
	wrenFirst := resolveBellQuote(t, db, workID, 2, "“Call me Wren,” she said.", 1)
	six := resolveBellQuote(t, db, workID, 2, sixQuote, 2)
	warn := resolveBellQuote(t, db, workID, 2, "“Mind the step.”", 1)
	return reader.AtlasProjection{
		Through: 2,
		Characters: []reader.AtlasCharacter{
			{ID: "char_mina", Name: "Mina", FirstChapter: 1, FirstPassage: minaFirst},
			{ID: "char_wren", Name: "Wren", FirstChapter: 1, FirstPassage: wrenFirst},
		},
		Beats: []reader.AtlasBeat{
			{ID: "beat_warn", Source: "overview", Title: "Wren steadies Mina at the ferry office", Kind: "introduction",
				Chapter: 1, RevealChapter: 1, CharacterIDs: []string{"char_mina", "char_wren"}, ThreadIDs: []string{}, Passage: warn},
			{ID: "beat_six", Source: "overview", Title: "The bell book records six passengers", Kind: "discovery",
				Chapter: 2, RevealChapter: 2, CharacterIDs: []string{"char_mina"}, ThreadIDs: []string{"thread_heron"}, Passage: six},
		},
		DetailBeats: []reader.AtlasBeat{
			{ID: "dbeat_six", Source: "detail", Title: "Mina reads the six-passenger entry aloud", Kind: "discovery",
				Chapter: 2, RevealChapter: 2, CharacterIDs: []string{"char_mina"}, ThreadIDs: []string{"thread_heron"}, Passage: six},
		},
		Threads: []reader.AtlasThread{
			{ID: "thread_heron", Title: "What happened on the final crossing of the Heron?", Chapter: 2, Passage: six, Status: "open"},
		},
	}
}

func wholeProjection(t *testing.T, db *store.Store, workID string) reader.AtlasProjection {
	t.Helper()
	p := restrictedProjection(t, db, workID)
	// Re-resolve every passage at the whole-work limit.
	wrenFirst := resolveBellQuote(t, db, workID, 4, "“Call me Wren,” she said.", 1)
	minaFirst := resolveBellQuote(t, db, workID, 4, "Mina opened the ferry office for the first time in eleven years.", 1)
	teoFirst := resolveBellQuote(t, db, workID, 4, "“Teo is still in Reykjavík,” Mina said.", 2)
	six := resolveBellQuote(t, db, workID, 4, sixQuote, 2)
	seven := resolveBellQuote(t, db, workID, 4, "On the final crossing of the Heron, exactly seven passengers came home.", 3)
	reveal := resolveBellQuote(t, db, workID, 4, "My name is Lúcia Vale.", 4)
	p.Through = 0
	p.Characters = []reader.AtlasCharacter{
		{ID: "char_lucia", Name: "Lúcia Vale", Aliases: []string{"Wren"}, FirstChapter: 1, FirstPassage: wrenFirst},
		{ID: "char_mina", Name: "Mina", FirstChapter: 1, FirstPassage: minaFirst},
		{ID: "char_teo", Name: "Teo", FirstChapter: 2, FirstPassage: teoFirst},
	}
	p.Beats = append(p.Beats, reader.AtlasBeat{
		ID: "beat_seven", Source: "overview", Title: "Mina remembers seven passengers", Kind: "discovery",
		Chapter: 3, RevealChapter: 3, CharacterIDs: []string{"char_mina"}, ThreadIDs: []string{"thread_heron"}, Passage: seven,
	}, reader.AtlasBeat{
		ID: "beat_reveal", Source: "overview", Title: "Wren reveals she is Lúcia Vale", Kind: "discovery",
		Chapter: 4, RevealChapter: 4, CharacterIDs: []string{"char_lucia"}, ThreadIDs: []string{}, Passage: reveal,
	})
	// Beat passages resolved at through=2 keep identical ranges; only
	// the thread quote moves to the chapter-3 passage.
	p.Threads[0].Passage = seven
	p.Threads[0].Chapter = 3
	_ = six
	return p
}

// Registry refs (content order): restricted char1=Mina, char2=Wren,
// thread1=Heron. Whole: char1=Lúcia Vale, char2=Mina, char3=Teo.
const restrictedCandidateJSON = `{
 "recent_events":[
  {"text":"A woman in a green coat set down a brass token.","quote":"A woman in a green coat set down a brass token.","chapter":1,"before":"","after":"","character_refs":["char2"],"thread_refs":[],"beat_refs":[]},
  {"text":"Mina read the last entry aloud.","quote":"On the final crossing of the Heron, exactly six passengers came home.","chapter":2,"before":"","after":"","character_refs":["char1"],"thread_refs":["thread1"],"beat_refs":[]}
 ],
 "last_appearances":[
  {"text":"Mina read the last entry aloud.","quote":"Mina read the last entry aloud.","chapter":2,"before":"","after":"","character_refs":["char1"],"thread_refs":[],"beat_refs":[]},
  {"text":"Wren lifted the book to the light.","quote":"Wren lifted the book to the light.","chapter":2,"before":"","after":"","character_refs":["char2"],"thread_refs":[],"beat_refs":[]}
 ],
 "open_threads":[
  {"text":"Six passengers came home on the final crossing of the Heron.","quote":"On the final crossing of the Heron, exactly six passengers came home.","chapter":2,"before":"","after":"","character_refs":["char1"],"thread_refs":["thread1"],"beat_refs":[]}
 ]
}`

const wholeCandidateJSON = `{
 "recent_events":[
  {"text":"A woman in a green coat set down a brass token.","quote":"A woman in a green coat set down a brass token.","chapter":1,"before":"","after":"","character_refs":["char1"],"thread_refs":[],"beat_refs":[]},
  {"text":"Mina read the last entry aloud.","quote":"On the final crossing of the Heron, exactly six passengers came home.","chapter":2,"before":"","after":"","character_refs":["char2"],"thread_refs":["thread1"],"beat_refs":[]},
  {"text":"Wren is Lúcia Vale.","quote":"My name is Lúcia Vale.","chapter":4,"before":"","after":"","character_refs":["char1"],"thread_refs":[],"beat_refs":[]}
 ],
 "last_appearances":[
  {"text":"Mina read the last entry aloud.","quote":"Mina read the last entry aloud.","chapter":2,"before":"","after":"","character_refs":["char2"],"thread_refs":[],"beat_refs":[]},
  {"text":"My name is Lúcia Vale.","quote":"My name is Lúcia Vale.","chapter":4,"before":"","after":"","character_refs":["char1"],"thread_refs":[],"beat_refs":[]}
 ],
 "open_threads":[
  {"text":"Seven passengers came home on the final crossing of the Heron.","quote":"On the final crossing of the Heron, exactly seven passengers came home.","chapter":3,"before":"","after":"","character_refs":["char2"],"thread_refs":["thread1"],"beat_refs":[]}
 ]
}`

// mixedCandidateJSON is the projection-stage candidate for mixed
// tests: recent statements carry no thread refs (a no-threads
// registry must still parse the kept recent section), while the
// open-threads statement references thread1 (zeroed away when the
// projection has no threads).
const mixedCandidateJSON = `{
 "recent_events":[
  {"text":"A woman in a green coat set down a brass token.","quote":"A woman in a green coat set down a brass token.","chapter":1,"before":"","after":"","character_refs":["char2"],"thread_refs":[],"beat_refs":[]},
  {"text":"Mina read the last entry aloud.","quote":"On the final crossing of the Heron, exactly six passengers came home.","chapter":2,"before":"","after":"","character_refs":["char1"],"thread_refs":[],"beat_refs":[]}
 ],
 "last_appearances":[
  {"text":"Mina read the last entry aloud.","quote":"Mina read the last entry aloud.","chapter":2,"before":"","after":"","character_refs":["char1"],"thread_refs":[],"beat_refs":[]},
  {"text":"Wren lifted the book to the light.","quote":"Wren lifted the book to the light.","chapter":2,"before":"","after":"","character_refs":["char2"],"thread_refs":[],"beat_refs":[]}
 ],
 "open_threads":[
  {"text":"Six passengers came home on the final crossing of the Heron.","quote":"On the final crossing of the Heron, exactly six passengers came home.","chapter":2,"before":"","after":"","character_refs":["char1"],"thread_refs":["thread1"],"beat_refs":[]}
 ]
}`

func stageHandler(restricted, whole string) func(string, bool) string {
	return func(body string, streaming bool) string {
		if streaming {
			return `{"claims":[]}`
		}
		if strings.Contains(body, "Lúcia") {
			return whole
		}
		return restricted
	}
}

func statementsOf(r reader.Recap) []reader.RecapStatement {
	out := append([]reader.RecapStatement{}, r.RecentEvents...)
	out = append(out, r.LastAppearances...)
	out = append(out, r.OpenThreads...)
	return out
}

func assertPassagesOpen(t *testing.T, db *store.Store, r *reader.Reader, sessionID string, recap reader.Recap, through int) {
	t.Helper()
	v := open(t, r, sessionID)
	doc, err := db.Document(t.Context(), owner, recap.WorkID)
	check(t, err)
	for _, st := range statementsOf(recap) {
		if st.Passage == nil {
			t.Fatalf("statement has no passage: %+v", st)
		}
		if st.Passage.Chapter < 1 || st.Passage.Chapter > through {
			t.Fatalf("passage chapter %d outside limit %d", st.Passage.Chapter, through)
		}
		excerpt, err := v.Excerpt(st.Passage.Original)
		check(t, err)
		if excerpt != st.Passage.Highlight {
			t.Fatalf("passage does not open: excerpt %q highlight %q", excerpt, st.Passage.Highlight)
		}
		res, err := evidence.Resolve(doc, through, evidence.Candidate{Quote: st.Quote, Chapter: st.Chapter})
		check(t, err)
		if res.Status != evidence.Exact || res.Passage == nil || res.Passage.Original != st.Passage.Original {
			t.Fatalf("statement quote does not resolve exact in limit: %+v (%s)", st, res.Status)
		}
	}
}

func TestRecapSchemaAndPromptVersion(t *testing.T) {
	if _, err := savant.Estimate(savant.Request{
		Instructions: prompts.Recap, Edition: "edition-1", Source: "source text",
		Task: "recap", CacheKey: "test-key", MaxOutputTokens: 1024, Schema: reader.RecapSchema(),
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(prompts.RecapVersion, "recap-v") || !strings.Contains(prompts.Recap, "Previously on") {
		t.Fatal(prompts.RecapVersion)
	}
	src, err := os.ReadFile("../../prompts/recap.md")
	check(t, err)
	if string(src) != prompts.Recap {
		t.Fatal("embedded recap prompt drifted from prompts/recap.md")
	}
}

func TestRestrictedRecapNoFutureReveal(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	ft := &recapTransport{handler: stageHandler(restrictedCandidateJSON, wholeCandidateJSON)}
	// The projection is built after the book exists; the fake serves
	// it by through value once installed below.
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
	r, svc := setupRecap(t, db, ft, fake)
	in := bell(t, db, r)
	fake.byThrough[2] = restrictedProjection(t, db, in.WorkID)
	analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)

	res, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k1")
	check(t, err)
	recap := res.Recap
	if recap.Mode != reader.RecapModeChapter || recap.ThroughChapter != 2 ||
		recap.ThroughResolvedChapter != 2 || recap.LastSavedChapter != 2 {
		t.Fatalf("restricted geometry wrong: %+v", recap)
	}
	if len(recap.RecentEvents) != 2 || len(recap.LastAppearances) != 2 || len(recap.OpenThreads) != 1 {
		t.Fatalf("sections wrong: %+v", recap)
	}
	for section, prov := range recap.Provenance {
		if prov != reader.ProvenanceProjection {
			t.Fatalf("provenance %s = %q", section, prov)
		}
	}
	raw, err := json.Marshal(recap)
	check(t, err)
	if strings.Contains(string(raw), "Lúcia") || strings.Contains(string(raw), "seven") {
		t.Fatalf("restricted recap leaked the future reveal: %s", raw)
	}
	for _, s := range recap.Suggestions {
		if strings.Contains(s, "Lúcia") || strings.Contains(s, "seven") {
			t.Fatalf("suggestion leaked: %q", s)
		}
	}
	if len(recap.Suggestions) == 0 || recap.Suggestions[0] != "Unresolved thread from chapter 2" {
		t.Fatalf("expected a generic grounded suggestion, got %v", recap.Suggestions)
	}
	if ft.count() != 1 {
		t.Fatalf("provider calls = %d, want 1 stage call", ft.count())
	}
	body := ft.body(0)
	if strings.Contains(body, "Lúcia") || strings.Contains(body, "seven passengers") {
		t.Fatal("restricted provider request contained later source")
	}
	if !strings.Contains(body, "Call me Wren") || !strings.Contains(body, "Previously-on recap request: through chapter 2") {
		t.Fatal("restricted request missing permitted prefix or task")
	}
	if got := fake.seen(); len(got) == 0 || got[0] != 2 {
		t.Fatalf("atlas consulted at through %v, want session limit 2", got)
	}
	assertPassagesOpen(t, db, r, in.SessionID, recap, 2)
	if _, err := svc.Generate(ctx, "other", analysisID, in.SessionID, "k1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("foreign owner err = %v", err)
	}
	// Stored read replays the same scope with no provider call.
	got, err := svc.Get(ctx, owner, analysisID, in.SessionID)
	check(t, err)
	if !reflect.DeepEqual(got, recap) {
		t.Fatal("stored recap differs from generated recap")
	}
	if ft.count() != 1 {
		t.Fatalf("Get dispatched a provider call: %d", ft.count())
	}
}

func TestEntireWorkRecapLabelledAndMayReveal(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	ft := &recapTransport{handler: stageHandler(restrictedCandidateJSON, wholeCandidateJSON)}
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
	r, svc := setupRecap(t, db, ft, fake)
	in := bell(t, db, r)
	fake.byThrough[0] = wholeProjection(t, db, in.WorkID)
	fake.byThrough[2] = restrictedProjection(t, db, in.WorkID)
	analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)
	wholeSession, err := db.CreateSession(ctx, owner, in.WorkID)
	check(t, err)

	res, err := svc.Generate(ctx, owner, analysisID, wholeSession, "k-whole")
	check(t, err)
	recap := res.Recap
	if recap.Mode != reader.RecapModeEntireWork || recap.ThroughChapter != 0 ||
		recap.ThroughResolvedChapter != 4 || recap.LastSavedChapter != 4 {
		t.Fatalf("entire-work geometry wrong: %+v", recap)
	}
	raw, err := json.Marshal(recap)
	check(t, err)
	if !strings.Contains(string(raw), "Lúcia Vale") {
		t.Fatalf("entire-work recap should be allowed the reveal: %s", raw)
	}
	assertPassagesOpen(t, db, r, wholeSession, recap, 4)
}

func TestLimitBackwardsRegeneratesCorrectScopeAndReplayIsFree(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	ft := &recapTransport{handler: stageHandler(restrictedCandidateJSON, wholeCandidateJSON)}
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
	r, svc := setupRecap(t, db, ft, fake)
	in := bell(t, db, r)
	fake.byThrough[0] = wholeProjection(t, db, in.WorkID)
	fake.byThrough[2] = restrictedProjection(t, db, in.WorkID)
	analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)
	session, err := db.CreateSession(ctx, owner, in.WorkID)
	check(t, err)

	whole, err := svc.Generate(ctx, owner, analysisID, session, "k-whole")
	check(t, err)
	if whole.Recap.Mode != reader.RecapModeEntireWork || ft.count() != 1 {
		t.Fatalf("whole recap wrong: mode=%s calls=%d", whole.Recap.Mode, ft.count())
	}
	// Move the limit backwards: the broader recap must hide, a
	// correct-scope recap must be generated, and replaying that
	// scope must cost no provider call.
	next, err := r.SetLimit(ctx, owner, session, 1, 2)
	check(t, err)
	if _, err := svc.Get(ctx, owner, analysisID, session); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("broader recap served after moving backwards: %v", err)
	}
	restricted, err := svc.Generate(ctx, owner, analysisID, session, "k-restricted")
	check(t, err)
	if restricted.Recap.Mode != reader.RecapModeChapter || ft.count() != 2 {
		t.Fatalf("restricted recap wrong: mode=%s calls=%d", restricted.Recap.Mode, ft.count())
	}
	raw, _ := json.Marshal(restricted.Recap)
	if strings.Contains(string(raw), "Lúcia") {
		t.Fatal("backwards recap leaked the reveal")
	}
	replay, err := svc.Generate(ctx, owner, analysisID, session, "k-restricted")
	check(t, err)
	if ft.count() != 2 || !replay.CacheHit {
		t.Fatalf("replay dispatched a provider call: calls=%d cacheHit=%v", ft.count(), replay.CacheHit)
	}
	rawReplay, _ := json.Marshal(replay.Recap)
	if string(rawReplay) != string(raw) {
		t.Fatal("replay changed the restricted recap")
	}
	// Moving forward again retrieves the whole-work recap for free.
	if _, err := r.SetLimit(ctx, owner, session, next.Revision, 0); err != nil {
		t.Fatal(err)
	}
	forward, err := svc.Generate(ctx, owner, analysisID, session, "k-whole-fwd")
	check(t, err)
	if forward.Recap.Mode != reader.RecapModeEntireWork || ft.count() != 2 {
		t.Fatalf("forward recap wrong: mode=%s calls=%d", forward.Recap.Mode, ft.count())
	}
}

func qaHandler(body string, streaming bool) string {
	if !streaming {
		return restrictedCandidateJSON
	}
	var env struct {
		Input string
	}
	if json.Unmarshal([]byte(body), &env) != nil {
		return `{"claims":[]}`
	}
	var input struct {
		Task string
	}
	if json.Unmarshal([]byte(env.Input), &input) != nil {
		return `{"claims":[]}`
	}
	var task struct {
		Question string
	}
	_ = json.Unmarshal([]byte(input.Task), &task)
	claim := func(answer, quote string, chapter int) string {
		data, _ := json.Marshal(map[string]any{
			"claims": []any{map[string]any{
				"answer": answer,
				"source": map[string]any{"quote": quote, "chapter": chapter},
			}},
		})
		return string(data)
	}
	switch {
	case strings.Contains(task.Question, "most recent events"):
		return claim(sixQuote, sixQuote, 2)
	case strings.Contains(task.Question, "last appeared"):
		return claim("Mina read the last entry aloud.", "Mina read the last entry aloud.", 2)
	case strings.Contains(task.Question, "remain unresolved"):
		return claim(sixQuote, sixQuote, 2)
	default:
		return `{"claims":[]}`
	}
}

func TestFallbackQAAWhenProjectionIncomplete(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	ft := &recapTransport{handler: qaHandler}
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}} // ErrNotFound at every limit
	r, svc := setupRecap(t, db, ft, fake)
	in := bell(t, db, r)
	analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)

	res, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k1")
	check(t, err)
	recap := res.Recap
	if recap.Mode != reader.RecapModeChapter || recap.ThroughChapter != 2 {
		t.Fatalf("fallback geometry wrong: %+v", recap)
	}
	for section, prov := range recap.Provenance {
		if prov != reader.ProvenanceFallbackQA {
			t.Fatalf("provenance %s = %q, want fallback_qa", section, prov)
		}
	}
	if len(recap.RecentEvents) != 1 || len(recap.LastAppearances) != 1 || len(recap.OpenThreads) != 1 {
		t.Fatalf("fallback sections wrong: %+v", recap)
	}
	if recap.RecentEvents[0].Text != sixQuote {
		t.Fatalf("fallback recent text = %q", recap.RecentEvents[0].Text)
	}
	raw, _ := json.Marshal(recap)
	if strings.Contains(string(raw), "Lúcia") {
		t.Fatal("fallback recap leaked the reveal")
	}
	if ft.count() != 3 {
		t.Fatalf("provider calls = %d, want three scoped Q&A calls and no stage call", ft.count())
	}
	for i := range ft.stream {
		if !ft.stream[i] {
			t.Fatalf("call %d was not a scoped Q&A (streaming) call", i)
		}
	}
	if strings.Contains(ft.allBodies(), "Lúcia") || strings.Contains(ft.allBodies(), "seven passengers") {
		t.Fatal("fallback Q&A request contained later source")
	}
	if strings.Contains(ft.allBodies(), "Previously-on recap request") {
		t.Fatal("fallback dispatched a projection stage call")
	}
	assertPassagesOpen(t, db, r, in.SessionID, recap, 2)
	// Replay is free and the stored read reports fallback provenance.
	replay, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k1")
	check(t, err)
	if ft.count() != 3 || !replay.CacheHit {
		t.Fatalf("fallback replay dispatched provider calls: calls=%d cacheHit=%v", ft.count(), replay.CacheHit)
	}
	got, err := svc.Get(ctx, owner, analysisID, in.SessionID)
	check(t, err)
	if got.Provenance["recent_events"] != reader.ProvenanceFallbackQA {
		t.Fatalf("stored fallback provenance = %v", got.Provenance)
	}
}

// T8.9: per-statement filtering — one bad statement is dropped and the
// rest of the candidate publishes (previously the whole candidate was
// rejected). Each case mutates exactly one statement of an otherwise
// valid restricted candidate.
func TestBadRecapStatementDroppedOthersPublish(t *testing.T) {
	decomposedText, _ := json.Marshal("Lu\u0301cia Vale set down a brass token.")
	cases := map[string]string{
		"ungrounded quote": strings.Replace(restrictedCandidateJSON,
			`"quote":"A woman in a green coat set down a brass token."`,
			`"quote":"Mina sailed beneath a silver moon."`, 1),
		"future name in text": strings.Replace(restrictedCandidateJSON,
			`"text":"A woman in a green coat set down a brass token."`,
			`"text":"Lúcia Vale set down a brass token."`, 1),
		"lowercase future name": strings.Replace(restrictedCandidateJSON,
			`"text":"A woman in a green coat set down a brass token."`,
			`"text":"lúcia vale set down a brass token."`, 1),
		"decomposed future name": strings.Replace(restrictedCandidateJSON,
			`"text":"A woman in a green coat set down a brass token."`,
			`"text":`+string(decomposedText), 1),
		"lowercase seven passengers": strings.Replace(restrictedCandidateJSON,
			`"text":"A woman in a green coat set down a brass token."`,
			`"text":"seven passengers came home."`, 1),
		"assembled names never adjacent in source": strings.Replace(restrictedCandidateJSON,
			`"text":"A woman in a green coat set down a brass token."`,
			`"text":"mina wren set down a brass token."`, 1),
		"possessive invented word": strings.Replace(restrictedCandidateJSON,
			`"text":"A woman in a green coat set down a brass token."`,
			`"text":"Wren's token gleams."`, 1),
		"dangling character reference": strings.Replace(restrictedCandidateJSON,
			`"character_refs":["char1"],"thread_refs":[],"beat_refs":[]},
  {"text":"Wren lifted`,
			`"character_refs":["char9"],"thread_refs":[],"beat_refs":[]},
  {"text":"Wren lifted`, 1),
	}
	for name, candidate := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			db := library(t, t.TempDir())
			ft := &recapTransport{handler: func(string, bool) string { return candidate }}
			fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
			r, svc := setupRecap(t, db, ft, fake)
			in := bell(t, db, r)
			fake.byThrough[2] = restrictedProjection(t, db, in.WorkID)
			analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
			check(t, err)

			res, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k1")
			check(t, err)
			recap := res.Recap
			if total := len(statementsOf(recap)); total != 4 {
				t.Fatalf("surviving statements = %d, want 4 (one dropped): %+v", total, recap)
			}
			raw, err := json.Marshal(recap)
			check(t, err)
			for _, leak := range []string{"Lúcia", "seven passengers", "gleams", "mina wren", "silver moon"} {
				if strings.Contains(string(raw), leak) {
					t.Fatalf("dropped statement leaked %q: %s", leak, raw)
				}
			}
			assertPassagesOpen(t, db, r, in.SessionID, recap, 2)
			got, err := svc.Get(ctx, owner, analysisID, in.SessionID)
			check(t, err)
			if !reflect.DeepEqual(got, recap) {
				t.Fatal("stored recap differs from generated recap")
			}
			if ft.count() != 1 {
				t.Fatalf("provider calls = %d, want 1 stage call", ft.count())
			}
		})
	}
}

// T8.9: a candidate whose every statement fails grounding/evidence is
// rejected whole — nothing publishes.
func TestAllBadRecapCandidateRejectedNothingPublished(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	allBad := `{
  "recent_events":[
   {"text":"Wrenward sailed beneath a silver moon.","quote":"Mina sailed beneath a silver moon.","chapter":1,"before":"","after":"","character_refs":["char2"],"thread_refs":[],"beat_refs":[]}
  ],
  "last_appearances":[
   {"text":"Wrenward sailed beneath a silver moon.","quote":"Mina sailed beneath a silver moon.","chapter":1,"before":"","after":"","character_refs":["char2"],"thread_refs":[],"beat_refs":[]}
  ],
  "open_threads":[
   {"text":"Wrenward sailed beneath a silver moon.","quote":"Mina sailed beneath a silver moon.","chapter":2,"before":"","after":"","character_refs":["char1"],"thread_refs":["thread1"],"beat_refs":[]}
  ]
 }`
	ft := &recapTransport{handler: func(string, bool) string { return allBad }}
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
	r, svc := setupRecap(t, db, ft, fake)
	in := bell(t, db, r)
	fake.byThrough[2] = restrictedProjection(t, db, in.WorkID)
	analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)

	if _, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k1"); err == nil {
		t.Fatal("all-bad candidate generated a recap")
	}
	if _, _, err := db.StageProjection(ctx, owner, analysisID, reader.RecapStageName, 2); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("all-bad candidate published a projection: %v", err)
	}
	if _, err := svc.Get(ctx, owner, analysisID, in.SessionID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("all-bad candidate left a stored recap: %v", err)
	}
}

// T8.9: the fallback path shares parseRecapCandidate, so a fallback
// statement whose text is ungrounded (invented token, exact quote) is
// dropped at parse while the other fallback sections publish.
func TestFallbackUngroundedStatementDroppedAtParse(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	handler := func(body string, streaming bool) string {
		if !streaming {
			return restrictedCandidateJSON
		}
		var env struct {
			Input string
		}
		if json.Unmarshal([]byte(body), &env) != nil {
			return `{"claims":[]}`
		}
		var input struct {
			Task string
		}
		if json.Unmarshal([]byte(env.Input), &input) != nil {
			return `{"claims":[]}`
		}
		var task struct {
			Question string
		}
		_ = json.Unmarshal([]byte(input.Task), &task)
		claim := func(answer, quote string, chapter int) string {
			data, _ := json.Marshal(map[string]any{
				"claims": []any{map[string]any{
					"answer": answer,
					"source": map[string]any{"quote": quote, "chapter": chapter},
				}},
			})
			return string(data)
		}
		switch {
		case strings.Contains(task.Question, "most recent events"):
			// Exact quote, but the answer text invents a token.
			return claim("Wrenward sailed beneath a silver moon.", sixQuote, 2)
		case strings.Contains(task.Question, "last appeared"):
			return claim("Mina read the last entry aloud.", "Mina read the last entry aloud.", 2)
		case strings.Contains(task.Question, "remain unresolved"):
			return claim(sixQuote, sixQuote, 2)
		default:
			return `{"claims":[]}`
		}
	}
	ft := &recapTransport{handler: handler}
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}} // fallback at every limit
	r, svc := setupRecap(t, db, ft, fake)
	in := bell(t, db, r)
	analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)

	res, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k1")
	check(t, err)
	recap := res.Recap
	if len(recap.RecentEvents) != 0 {
		t.Fatalf("ungrounded fallback statement survived: %+v", recap.RecentEvents)
	}
	if len(recap.LastAppearances) != 1 || len(recap.OpenThreads) != 1 {
		t.Fatalf("surviving fallback sections wrong: %+v", recap)
	}
	for section, prov := range recap.Provenance {
		if prov != reader.ProvenanceFallbackQA {
			t.Fatalf("provenance %s = %q, want fallback_qa", section, prov)
		}
	}
	assertPassagesOpen(t, db, r, in.SessionID, recap, 2)
}

func TestThreadTitleNeverSentAndSuggestionFiltered(t *testing.T) {
	run := func(t *testing.T, title string) (reader.Recap, string) {
		t.Helper()
		ctx := t.Context()
		db := library(t, t.TempDir())
		ft := &recapTransport{handler: stageHandler(restrictedCandidateJSON, wholeCandidateJSON)}
		fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
		r, svc := setupRecap(t, db, ft, fake)
		in := bell(t, db, r)
		proj := restrictedProjection(t, db, in.WorkID)
		proj.Threads[0].Title = title
		fake.byThrough[2] = proj
		analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
		check(t, err)
		res, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k-title")
		check(t, err)
		if ft.count() == 0 {
			t.Fatal("no provider call recorded")
		}
		return res.Recap, ft.body(0)
	}
	t.Run("ungrounded title never sent or surfaced", func(t *testing.T) {
		recap, body := run(t, "Who is Lúcia Vale?")
		if strings.Contains(body, "Who is Lúcia") || strings.Contains(body, "Lúcia") {
			t.Fatalf("provider body contained the thread title: %.400s", body)
		}
		if strings.Contains(body, "What happened on the final crossing") {
			t.Fatal("provider body contained a thread title")
		}
		if len(recap.Suggestions) == 0 || recap.Suggestions[0] != "Unresolved thread from chapter 2" {
			t.Fatalf("suggestions = %v, want generic", recap.Suggestions)
		}
		raw, _ := json.Marshal(recap)
		if strings.Contains(string(raw), "Lúcia") {
			t.Fatal("recap leaked the ungrounded thread title")
		}
	})
	t.Run("assembled name-pair title falls back to generic", func(t *testing.T) {
		// Both tokens occur in the permitted source individually, but
		// the pair "mina wren" never occurs adjacently there.
		recap, _ := run(t, "Mina Wren")
		if len(recap.Suggestions) == 0 || recap.Suggestions[0] != "Unresolved thread from chapter 2" {
			t.Fatalf("suggestions = %v, want generic for assembled pair title", recap.Suggestions)
		}
	})
	t.Run("fully grounded title may surface in suggestions only", func(t *testing.T) {
		recap, body := run(t, "Six passengers came home on the Heron")
		if strings.Contains(body, "Six passengers came home on the Heron") {
			t.Fatal("provider body contained the thread title")
		}
		if len(recap.Suggestions) == 0 || recap.Suggestions[0] != "What remains unresolved: Six passengers came home on the Heron" {
			t.Fatalf("suggestions = %v", recap.Suggestions)
		}
	})
}

func TestFallbackSingleflightConcurrentGenerate(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	ft := &recapTransport{handler: func(body string, streaming bool) string {
		if streaming {
			time.Sleep(30 * time.Millisecond)
		}
		return qaHandler(body, streaming)
	}}
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
	r, svc := setupRecap(t, db, ft, fake)
	in := bell(t, db, r)
	analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)

	const workers = 8
	start := make(chan struct{})
	results := make(chan reader.RecapResult, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Go(func() {
			<-start
			res, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k-flight")
			results <- res
			errs <- err
		})
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		check(t, err)
	}
	var first []byte
	for res := range results {
		raw, err := json.Marshal(res.Recap)
		check(t, err)
		if first == nil {
			first = raw
		} else if string(raw) != string(first) {
			t.Fatal("coalesced results differ")
		}
	}
	if ft.count() != 3 {
		t.Fatalf("provider calls = %d, want exactly 3 coalesced Q&A calls", ft.count())
	}
}

func TestRecapIdempotencyKeyConflictAndReplay(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	ft := &recapTransport{handler: stageHandler(restrictedCandidateJSON, wholeCandidateJSON)}
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
	r, svc := setupRecap(t, db, ft, fake)
	in := bell(t, db, r)
	fake.byThrough[2] = restrictedProjection(t, db, in.WorkID)
	analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)
	otherAnalysis, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)

	if _, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k-same"); err != nil {
		t.Fatal(err)
	}
	if ft.count() != 1 {
		t.Fatalf("calls = %d", ft.count())
	}
	if _, err := svc.Generate(ctx, owner, otherAnalysis, in.SessionID, "k-same"); !errors.Is(err, reader.ErrKeyConflict) {
		t.Fatalf("same key different analysis err = %v, want ErrKeyConflict", err)
	}
	if ft.count() != 1 {
		t.Fatalf("conflict dispatched a provider call: %d", ft.count())
	}
	replay, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k-same")
	check(t, err)
	if ft.count() != 1 || !replay.CacheHit {
		t.Fatalf("same key same payload replay: calls=%d cacheHit=%v", ft.count(), replay.CacheHit)
	}
	diffKey, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k-other")
	check(t, err)
	if ft.count() != 1 || !diffKey.CacheHit {
		t.Fatalf("different key same scope: calls=%d cacheHit=%v", ft.count(), diffKey.CacheHit)
	}
}

func TestFallbackUncertainAttemptVisible(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	ft := &recapTransport{handler: qaHandler, streamErr: errors.New("fixture transport failure")}
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
	r, svc := setupRecap(t, db, ft, fake)
	in := bell(t, db, r)
	analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)

	if _, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k-uncertain"); err == nil {
		t.Fatal("expected generation to fail on undecided provider error")
	}
	rows, err := db.StageJobs(ctx, owner, analysisID, 2)
	check(t, err)
	if len(rows) != 1 {
		t.Fatalf("recap stage rows = %d, want the linked fallback row", len(rows))
	}
	attempts, err := db.UncertainAttempts(ctx, owner)
	check(t, err)
	if len(attempts) != 1 || attempts[0].JobID != rows[0].ID {
		t.Fatalf("uncertain attempts = %+v, want the fallback row %s", attempts, rows[0].ID)
	}
	charge, err := db.Charge(ctx, attempts[0].CallID)
	check(t, err)
	if charge.Actual != nil {
		t.Fatal("uncertain attempt charge was settled")
	}
	calls, err := db.CallsForJob(ctx, owner, rows[0].ID)
	check(t, err)
	if len(calls) != 1 {
		t.Fatalf("linked fallback calls = %d, want 1 StartCall row", len(calls))
	}
}

func TestMixedFallbackFillsOnlyMissingSections(t *testing.T) {
	run := func(t *testing.T, mutate func(*reader.AtlasProjection)) (reader.Recap, *reader.RecapService, string, string, *recapTransport) {
		t.Helper()
		ctx := t.Context()
		db := library(t, t.TempDir())
		ft := &recapTransport{handler: func(body string, streaming bool) string {
			if streaming {
				return qaHandler(body, true)
			}
			return stageHandler(mixedCandidateJSON, wholeCandidateJSON)(body, false)
		}}
		fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
		r, svc := setupRecap(t, db, ft, fake)
		in := bell(t, db, r)
		proj := restrictedProjection(t, db, in.WorkID)
		mutate(&proj)
		fake.byThrough[2] = proj
		analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
		check(t, err)
		res, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k-mixed")
		check(t, err)
		return res.Recap, svc, analysisID, in.SessionID, ft
	}
	streamCount := func(ft *recapTransport) int {
		n := 0
		for _, s := range ft.stream {
			if s {
				n++
			}
		}
		return n
	}
	t.Run("cast and threads without beats fills only recent events", func(t *testing.T) {
		recap, svc, analysisID, sessionID, ft := run(t, func(p *reader.AtlasProjection) {
			p.Beats = nil
			p.DetailBeats = nil
		})
		if recap.Provenance["recent_events"] != reader.ProvenanceFallbackQA ||
			recap.Provenance["last_appearances"] != reader.ProvenanceProjection ||
			recap.Provenance["open_threads"] != reader.ProvenanceProjection {
			t.Fatalf("provenance = %v, want mixed", recap.Provenance)
		}
		if len(recap.RecentEvents) != 1 || recap.RecentEvents[0].Text != sixQuote {
			t.Fatalf("recent from Q&A = %+v", recap.RecentEvents)
		}
		if len(recap.LastAppearances) == 0 || recap.LastAppearances[0].Text != "Mina read the last entry aloud." {
			t.Fatalf("last appearances kept from projection = %+v", recap.LastAppearances)
		}
		if streamCount(ft) != 1 || ft.count() != 2 {
			t.Fatalf("calls = %d (streaming %d), want 1 stage + 1 Q&A", ft.count(), streamCount(ft))
		}
		if !strings.Contains(ft.allBodies(), "most recent events") || strings.Contains(ft.allBodies(), "remain unresolved") {
			t.Fatal("Q&A filled the wrong sections")
		}
		got, err := svc.Get(t.Context(), owner, analysisID, sessionID)
		check(t, err)
		if got.Provenance["recent_events"] != reader.ProvenanceFallbackQA {
			t.Fatalf("stored mixed provenance = %v", got.Provenance)
		}
	})
	t.Run("beats without threads fills only open threads", func(t *testing.T) {
		recap, _, _, _, ft := run(t, func(p *reader.AtlasProjection) {
			p.Threads = nil
		})
		if recap.Provenance["open_threads"] != reader.ProvenanceFallbackQA ||
			recap.Provenance["recent_events"] != reader.ProvenanceProjection ||
			recap.Provenance["last_appearances"] != reader.ProvenanceProjection {
			t.Fatalf("provenance = %v, want mixed", recap.Provenance)
		}
		if len(recap.OpenThreads) != 1 || recap.OpenThreads[0].Text != sixQuote {
			t.Fatalf("open threads from Q&A = %+v", recap.OpenThreads)
		}
		if streamCount(ft) != 1 || ft.count() != 2 {
			t.Fatalf("calls = %d (streaming %d), want 1 stage + 1 Q&A", ft.count(), streamCount(ft))
		}
		if !strings.Contains(ft.allBodies(), "remain unresolved") || strings.Contains(ft.allBodies(), "most recent events") {
			t.Fatal("Q&A filled the wrong sections")
		}
	})
}

func TestEmptyRecapCandidateCommits(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	empty := `{"recent_events":[],"last_appearances":[],"open_threads":[]}`
	ft := &recapTransport{handler: func(string, bool) string { return empty }}
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
	r, svc := setupRecap(t, db, ft, fake)
	in := bell(t, db, r)
	fake.byThrough[2] = restrictedProjection(t, db, in.WorkID)
	analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)

	res, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k-empty")
	check(t, err)
	if len(res.Recap.RecentEvents) != 0 || len(res.Recap.LastAppearances) != 0 || len(res.Recap.OpenThreads) != 0 {
		t.Fatalf("empty recap sections = %+v", res.Recap)
	}
	got, err := svc.Get(ctx, owner, analysisID, in.SessionID)
	check(t, err)
	if len(got.RecentEvents) != 0 {
		t.Fatalf("stored empty recap = %+v", got)
	}
	calls := ft.count()
	if _, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k-empty"); err != nil {
		t.Fatal(err)
	}
	if ft.count() != calls {
		t.Fatal("empty recap replay dispatched a provider call")
	}
}

func TestWholeProjectionAtRestrictedLimitFallsBack(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	ft := &recapTransport{handler: qaHandler}
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
	r, svc := setupRecap(t, db, ft, fake)
	in := bell(t, db, r)
	// A whole-work projection (through=0, chapter-4 reveal beat)
	// presented at the restricted limit must not be trusted at all.
	fake.byThrough[2] = wholeProjection(t, db, in.WorkID)
	analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)

	res, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k-wrongproj")
	check(t, err)
	for section, prov := range res.Recap.Provenance {
		if prov != reader.ProvenanceFallbackQA {
			t.Fatalf("provenance %s = %q, want all fallback", section, prov)
		}
	}
	raw, _ := json.Marshal(res.Recap)
	if strings.Contains(string(raw), "Lúcia") {
		t.Fatal("wrong-scope projection leaked into the recap")
	}
	if strings.Contains(ft.allBodies(), "Previously-on recap request") {
		t.Fatal("wrong-scope projection reached the provider task text")
	}
	if strings.Contains(ft.allBodies(), "Lúcia") {
		t.Fatal("fallback Q&A request contained later source")
	}
	if ft.count() != 3 {
		t.Fatalf("provider calls = %d, want 3 Q&A fallback calls", ft.count())
	}
}

func TestFallbackLongClaimAccepted(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	long := strings.TrimSpace(strings.Repeat("Mina carried the brass token across the ferry office while the river rose outside the windows and the bell book lay open on the counter. ", 8))
	if len(long) <= 512 {
		t.Fatalf("fixture sentence too short: %d", len(long))
	}
	source := "Chapter 1. The long crossing\n\n" + long + "\n\nChapter 2. End\n\nShort end.\n"
	ft := &recapTransport{handler: func(body string, streaming bool) string {
		if !streaming {
			return `{"claims":[]}`
		}
		var env struct {
			Input string
		}
		_ = json.Unmarshal([]byte(body), &env)
		var input struct {
			Task string
		}
		_ = json.Unmarshal([]byte(env.Input), &input)
		var task struct {
			Question string
		}
		_ = json.Unmarshal([]byte(input.Task), &task)
		if strings.Contains(task.Question, "most recent events") {
			data, _ := json.Marshal(map[string]any{
				"claims": []any{map[string]any{
					"answer": long,
					"source": map[string]any{"quote": long, "chapter": 1},
				}},
			})
			return string(data)
		}
		return `{"claims":[]}`
	}}
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
	r, svc := setupRecap(t, db, ft, fake)
	w, err := db.CreateWork(ctx, owner, "Long book", []byte(source))
	check(t, err)
	_, err = db.IndexWork(ctx, owner, w.ID)
	check(t, err)
	session, err := db.CreateSession(ctx, owner, w.ID)
	check(t, err)
	scope, err := r.SetLimit(ctx, owner, session, 1, 1)
	check(t, err)
	_ = scope
	analysisID, err := db.CreateAnalysis(ctx, owner, w.ID)
	check(t, err)

	res, err := svc.Generate(ctx, owner, analysisID, session, "k-long")
	check(t, err)
	if len(res.Recap.RecentEvents) != 1 || res.Recap.RecentEvents[0].Text != long {
		t.Fatalf("long extractive claim = %+v", res.Recap.RecentEvents)
	}
}

func TestFallbackClaimsOverThreeKeepFirstValid(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	claim := func(answer, quote string, chapter int) map[string]any {
		return map[string]any{"answer": answer, "source": map[string]any{"quote": quote, "chapter": chapter}}
	}
	ft := &recapTransport{handler: func(body string, streaming bool) string {
		if !streaming {
			return `{"claims":[]}`
		}
		var env struct {
			Input string
		}
		_ = json.Unmarshal([]byte(body), &env)
		var input struct {
			Task string
		}
		_ = json.Unmarshal([]byte(env.Input), &input)
		var task struct {
			Question string
		}
		_ = json.Unmarshal([]byte(input.Task), &task)
		if strings.Contains(task.Question, "most recent events") {
			data, _ := json.Marshal(map[string]any{"claims": []any{
				claim(sixQuote, sixQuote, 2),
				claim("Mina read the last entry aloud.", "Mina read the last entry aloud.", 2),
				claim("Wren lifted the book to the light.", "Wren lifted the book to the light.", 2),
				claim(sixQuote, sixQuote, 2),
				claim("Mina read the last entry aloud.", "Mina read the last entry aloud.", 2),
			}})
			return string(data)
		}
		return `{"claims":[]}`
	}}
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
	r, svc := setupRecap(t, db, ft, fake)
	in := bell(t, db, r)
	analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)

	res, err := svc.Generate(ctx, owner, analysisID, in.SessionID, "k-many")
	check(t, err)
	if len(res.Recap.RecentEvents) != 3 {
		t.Fatalf("recent statements = %d, want first 3 valid claims kept", len(res.Recap.RecentEvents))
	}
	if res.Recap.RecentEvents[0].Text != sixQuote {
		t.Fatalf("first kept claim = %q", res.Recap.RecentEvents[0].Text)
	}
}

func TestRecapIdempotencyKeyScopedByOwner(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	ft := &recapTransport{handler: stageHandler(restrictedCandidateJSON, wholeCandidateJSON)}
	fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
	r, svc := setupRecap(t, db, ft, fake)
	in := bell(t, db, r)
	fake.byThrough[2] = restrictedProjection(t, db, in.WorkID)
	analysisA, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)

	if _, err := svc.Generate(ctx, owner, analysisA, in.SessionID, "shared-key"); err != nil {
		t.Fatal(err)
	}
	// Owner B reusing the same key string on their own session and
	// analysis must not spuriously conflict with owner A's binding.
	sessionB, err := db.CreateSession(ctx, "reader-b", in.WorkID)
	check(t, err)
	if _, err := r.SetLimit(ctx, "reader-b", sessionB, 1, 2); err != nil {
		t.Fatal(err)
	}
	analysisB, err := db.CreateAnalysis(ctx, "reader-b", in.WorkID)
	check(t, err)
	resB, err := svc.Generate(ctx, "reader-b", analysisB, sessionB, "shared-key")
	check(t, err)
	if resB.Recap.Mode != reader.RecapModeChapter {
		t.Fatalf("owner B recap mode = %s", resB.Recap.Mode)
	}
	// The same owner reusing the key for a different payload still
	// conflicts, exactly as before owner-scoping.
	analysisA2, err := db.CreateAnalysis(ctx, owner, in.WorkID)
	check(t, err)
	if _, err := svc.Generate(ctx, owner, analysisA2, in.SessionID, "shared-key"); !errors.Is(err, reader.ErrKeyConflict) {
		t.Fatalf("same-owner different-payload err = %v, want ErrKeyConflict", err)
	}
}

func TestSuggestionTitleAdjacentNamePairWholeWork(t *testing.T) {
	runWhole := func(t *testing.T, title string) reader.Recap {
		t.Helper()
		ctx := t.Context()
		db := library(t, t.TempDir())
		ft := &recapTransport{handler: stageHandler(restrictedCandidateJSON, wholeCandidateJSON)}
		fake := &fakeAtlas{byThrough: map[int]reader.AtlasProjection{}}
		r, svc := setupRecap(t, db, ft, fake)
		in := bell(t, db, r)
		proj := wholeProjection(t, db, in.WorkID)
		proj.Threads[0].Title = title
		fake.byThrough[0] = proj
		analysisID, err := db.CreateAnalysis(ctx, owner, in.WorkID)
		check(t, err)
		wholeSession, err := db.CreateSession(ctx, owner, in.WorkID)
		check(t, err)
		res, err := svc.Generate(ctx, owner, analysisID, wholeSession, "k-pair-title")
		check(t, err)
		return res.Recap
	}
	t.Run("legitimately adjacent name pair surfaces", func(t *testing.T) {
		recap := runWhole(t, "Lúcia Vale")
		if len(recap.Suggestions) == 0 || recap.Suggestions[0] != "What remains unresolved: Lúcia Vale" {
			t.Fatalf("suggestions = %v", recap.Suggestions)
		}
	})
	t.Run("assembled name pair falls back to generic", func(t *testing.T) {
		recap := runWhole(t, "Mina Lúcia")
		if len(recap.Suggestions) == 0 || recap.Suggestions[0] != "Unresolved thread from chapter 3" {
			t.Fatalf("suggestions = %v, want generic for assembled pair", recap.Suggestions)
		}
	})
}
