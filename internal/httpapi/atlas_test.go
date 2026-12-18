package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/atlas"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

// Deterministic fixture story: two captains share the title
// "Captain", Mina is unambiguous, and Lúcia Vale (alias Wren) is
// revealed only in chapter 3. Every chapter carries enough prose to be
// drawable (illustrationMinUnitBytes), so the illustrations stage draws one
// scene per chapter instead of skipping it as a contents entry.
const atlasSource = "Chapter 1. The harbour\n\n" +
	"Captain Ana Ruiz locked the harbour office at dawn. Captain Tomas Vale mended the harbour nets by the pier. Mina opened the ferry office for the first time in eleven years. " +
	"The tide came over the road and the gulls argued on the roof of the shed, and nobody in the harbour thought the morning unusual enough to mention. " +
	"A ledger of crossings lay open on the counter, its pages stiff with salt and its margins full of small, patient marks.\n\n" +
	"Chapter 2. The crossing\n\n" +
	"On the final crossing of the Heron, exactly six passengers came home. “Call me Wren,” she said. " +
	"The river carried the ferry sideways and the old bell rang once for every passenger, and Wren counted them twice without writing anything down. " +
	"Beyond the windows the far bank slid past slowly, and the wet seats shone in the last of the light.\n\n" +
	"Chapter 3. The reveal\n\n" +
	"My name is Lúcia Vale. " +
	"She had kept the name quiet for eleven years, and the bell book had kept it for her, page after page, in ink that had faded to the colour of weak tea. " +
	"Mina read the entry twice before she answered, and the ferry office was very still around them.\n"

const wholeOverviewJSON = `{
 "characters": [
  {"key":"c1","name":"Ana Ruiz","unresolved":false,"aliases":[{"name":"Captain","context":"title while she holds the office","quote":"Captain Ana Ruiz locked the harbour office at dawn.","chapter":1,"before":"","after":""}],"first_quote":"Captain Ana Ruiz locked the harbour office at dawn.","first_chapter":1,"first_before":"","first_after":""},
  {"key":"c2","name":"Tomas Vale","unresolved":false,"aliases":[{"name":"Captain","context":"former title holder","quote":"Captain Tomas Vale mended the harbour nets by the pier.","chapter":1,"before":"","after":""}],"first_quote":"Captain Tomas Vale mended the harbour nets by the pier.","first_chapter":1,"first_before":"","first_after":""},
  {"key":"c3","name":"Mina","unresolved":false,"aliases":[],"first_quote":"Mina opened the ferry office for the first time in eleven years.","first_chapter":1,"first_before":"","first_after":""},
  {"key":"c4","name":"Lúcia Vale","unresolved":false,"aliases":[{"name":"Wren","context":"name she asks Mina to call her","quote":"“Call me Wren,” she said.","chapter":2,"before":"","after":""}],"first_quote":"“Call me Wren,” she said.","first_chapter":2,"first_before":"","first_after":""}
 ],
 "beats": [
  {"key":"b1","title":"The bell book records six passengers","kind":"discovery","chapter":2,"reveal_chapter":2,"character_keys":["c3"],"thread_keys":["t1"],"quote":"On the final crossing of the Heron, exactly six passengers came home.","before":"","after":""},
  {"key":"b2","title":"Wren reveals her name","kind":"discovery","chapter":3,"reveal_chapter":3,"character_keys":["c4"],"thread_keys":[],"quote":"My name is Lúcia Vale.","before":"","after":""}
 ],
 "threads": [
  {"key":"t1","title":"What happened on the final crossing of the Heron?","quote":"On the final crossing of the Heron, exactly six passengers came home.","chapter":2,"before":"","after":""}
 ]
}`

const restrictedOverviewJSON = `{
 "characters": [
  {"key":"c1","name":"Ana Ruiz","unresolved":false,"aliases":[{"name":"Captain","context":"title while she holds the office","quote":"Captain Ana Ruiz locked the harbour office at dawn.","chapter":1,"before":"","after":""}],"first_quote":"Captain Ana Ruiz locked the harbour office at dawn.","first_chapter":1,"first_before":"","first_after":""},
  {"key":"c2","name":"Tomas Vale","unresolved":false,"aliases":[{"name":"Captain","context":"former title holder","quote":"Captain Tomas Vale mended the harbour nets by the pier.","chapter":1,"before":"","after":""}],"first_quote":"Captain Tomas Vale mended the harbour nets by the pier.","first_chapter":1,"first_before":"","first_after":""},
  {"key":"c3","name":"Mina","unresolved":false,"aliases":[],"first_quote":"Mina opened the ferry office for the first time in eleven years.","first_chapter":1,"first_before":"","first_after":""},
  {"key":"c4","name":"Wren","unresolved":false,"aliases":[],"first_quote":"“Call me Wren,” she said.","first_chapter":2,"first_before":"","first_after":""}
 ],
 "beats": [
  {"key":"b1","title":"The bell book records six passengers","kind":"discovery","chapter":2,"reveal_chapter":2,"character_keys":["c3"],"thread_keys":["t1"],"quote":"On the final crossing of the Heron, exactly six passengers came home.","before":"","after":""}
 ],
 "threads": [
  {"key":"t1","title":"What happened on the final crossing of the Heron?","quote":"On the final crossing of the Heron, exactly six passengers came home.","chapter":2,"before":"","after":""}
 ]
}`

// Whole-work registry refs are by name: char1=Ana Ruiz, char2=Lúcia
// Vale, char3=Mina, char4=Tomas Vale. Restricted (through 2):
// char1=Ana Ruiz, char2=Mina, char3=Tomas Vale, char4=Wren.
const wholeDetailJSON = `{"beats":[{"key":"db1","title":"Mina reads the six-passenger entry aloud","kind":"discovery","importance":"major","chapter":2,"reveal_chapter":2,"chronology_chapter":0,"character_refs":["char3"],"thread_refs":["thread1"],"quote":"On the final crossing of the Heron, exactly six passengers came home.","before":"","after":""}],"events":[],"thread_links":[],"thread_updates":[]}`

const restrictedDetailJSON = `{"beats":[{"key":"db1","title":"Mina reads the six-passenger entry aloud","kind":"discovery","importance":"major","chapter":2,"reveal_chapter":2,"chronology_chapter":0,"character_refs":["char2"],"thread_refs":["thread1"],"quote":"On the final crossing of the Heron, exactly six passengers came home.","before":"","after":""}],"events":[],"thread_links":[],"thread_updates":[]}`

// Scenes answers: whole-work refs char1=Ana Ruiz, char3=Mina;
// restricted refs char1=Ana Ruiz, char2=Mina.
const wholeScenesJSON = `{"scenes":[{"key":"s1","location":"harbour office","start_quote":"Captain Ana Ruiz locked the harbour office at dawn.","start_chapter":1,"start_before":"","start_after":"","end_quote":"Mina opened the ferry office for the first time in eleven years.","end_chapter":1,"end_before":"","end_after":"","participants":[{"character_ref":"char1","role":"present"},{"character_ref":"char3","role":"present"}]}],"relations":[]}`

const restrictedScenesJSON = `{"scenes":[{"key":"s1","location":"harbour office","start_quote":"Captain Ana Ruiz locked the harbour office at dawn.","start_chapter":1,"start_before":"","start_after":"","end_quote":"Mina opened the ferry office for the first time in eleven years.","end_chapter":1,"end_before":"","end_after":"","participants":[{"character_ref":"char1","role":"present"},{"character_ref":"char2","role":"present"}]}],"relations":[]}`

const wholeContinuityJSON = `{"findings":[{"key":"k1","kind":"object","claim":"Captain Ana Ruiz locked the harbour office at dawn. On the final crossing of the Heron, exactly six passengers came home.","character_refs":["char1"],"quote_a":"Captain Ana Ruiz locked the harbour office at dawn.","chapter_a":1,"before_a":"","after_a":"","quote_b":"On the final crossing of the Heron, exactly six passengers came home.","chapter_b":2,"before_b":"","after_b":"","alternative":"","alt_quote":"","alt_chapter":0,"alt_before":"","alt_after":""}]}`

const illustrationFixtureSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 320 200"><rect width="320" height="200" fill="#eef3f6"/><circle cx="70" cy="70" r="30" fill="#b5651d"/></svg>`

// Quotes that resolve exactly in atlasSource, one per chapter, so the
// fixture's illustration batches can draw a scene for every unit.
var illustrationFixtureQuotes = map[int]string{
	1: "Captain Ana Ruiz locked the harbour office at dawn.",
	2: "On the final crossing of the Heron, exactly six passengers came home.",
	3: "My name is Lúcia Vale.",
}

var (
	illustrationChapterLine = regexp.MustCompile(`- chapter (\d+)`)
	illustrationRefLine     = regexp.MustCompile(`(char\d+) = `)
)

type fixtureIllustration struct {
	Key          string `json:"key"`
	Chapter      int    `json:"chapter"`
	Caption      string `json:"caption"`
	SVG          string `json:"svg"`
	Quote        string `json:"quote"`
	Before       string `json:"before"`
	After        string `json:"after"`
	CharacterRef string `json:"character_ref"`
}

type fixtureIllustrations struct {
	Scenes    []fixtureIllustration `json:"scenes"`
	Portraits []fixtureIllustration `json:"portraits"`
}

// illustrationsFixtureReply answers the illustrations stage: one scene per
// requested chapter unit and one portrait per cast reference in the prompt.
// Every quote is verbatim from atlasSource, so nothing is dropped and the
// stage commits in one call (no missing-unit or portrait retries).
func illustrationsFixtureReply(body []byte) string {
	out := fixtureIllustrations{Scenes: []fixtureIllustration{}, Portraits: []fixtureIllustration{}}
	if !bytes.Contains(body, []byte("Portraits-only retry")) {
		for i, m := range illustrationChapterLine.FindAllSubmatch(body, -1) {
			ch, _ := strconv.Atoi(string(m[1]))
			quote, ok := illustrationFixtureQuotes[ch]
			if !ok {
				continue
			}
			out.Scenes = append(out.Scenes, fixtureIllustration{
				Key: fmt.Sprintf("s%d_%d", ch, i), Chapter: ch,
				Caption: fmt.Sprintf("Scene %d", ch), SVG: illustrationFixtureSVG, Quote: quote,
			})
		}
	}
	for i, m := range illustrationRefLine.FindAllSubmatch(body, -1) {
		out.Portraits = append(out.Portraits, fixtureIllustration{
			Key: fmt.Sprintf("p%d", i), Chapter: 1, CharacterRef: string(m[1]),
			Caption: "Portrait", SVG: illustrationFixtureSVG, Quote: illustrationFixtureQuotes[1],
		})
	}
	raw, _ := json.Marshal(out)
	return string(raw)
}

func atlasFixtureHandler(body []byte) string {
	switch {
	case bytes.Contains(body, []byte("Draw from the supplied source only")):
		return illustrationsFixtureReply(body)
	case bytes.Contains(body, []byte("possible continuity problems")):
		if bytes.Contains(body, []byte("Lúcia")) {
			return wholeContinuityJSON
		}
		return `{"findings":[]}`
	case bytes.Contains(body, []byte("Extract finer story detail")):
		if bytes.Contains(body, []byte("Lúcia")) {
			return wholeDetailJSON
		}
		return restrictedDetailJSON
	case bytes.Contains(body, []byte("Extract ordered scenes")):
		if bytes.Contains(body, []byte("Lúcia")) {
			return wholeScenesJSON
		}
		return restrictedScenesJSON
	case bytes.Contains(body, []byte("Lúcia")):
		return wholeOverviewJSON
	default:
		return restrictedOverviewJSON
	}
}

type detailBlocker struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

type atlasFakeTransport struct {
	mu              sync.Mutex
	calls           int
	handler         func([]byte) string
	block           *detailBlocker
	blockOverview   *detailBlocker
	blockContinuity *detailBlocker
	// streamAnswer, when set, answers streaming (question) requests
	// with this claims text instead of the extraction envelope.
	streamAnswer string
	streamQuote  string
}

func (f *atlasFakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	f.mu.Lock()
	f.calls++
	handler := f.handler
	block := f.block
	blockOverview := f.blockOverview
	blockContinuity := f.blockContinuity
	streamAnswer, streamQuote := f.streamAnswer, f.streamQuote
	f.mu.Unlock()
	if streamAnswer != "" && !savant.IsExtraction(body) {
		claims, _ := json.Marshal(map[string]any{"claims": []any{map[string]any{
			"answer": streamAnswer, "source": map[string]string{"quote": streamQuote},
		}}})
		encoded, _ := json.Marshal(string(claims))
		sse := "data: {\"type\":\"response.created\",\"response\":{\"id\":\"fixture\",\"status\":\"in_progress\"}}\n\n" +
			"data: {\"type\":\"response.output_text.delta\",\"delta\":" + string(encoded) + "}\n\n" +
			"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"fixture\",\"status\":\"completed\",\"usage\":{\"input_tokens\":100,\"input_tokens_details\":{\"cached_tokens\":0},\"output_tokens\":24,\"output_tokens_details\":{\"reasoning_tokens\":8},\"total_tokens\":124},\"output\":[{\"type\":\"message\",\"status\":\"completed\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":" + string(encoded) + "}]}]}}\n\n"
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}, nil
	}
	if blockOverview != nil && bytes.Contains(body, []byte("Extract a bounded overview")) {
		blockOverview.once.Do(func() { close(blockOverview.entered) })
		<-blockOverview.release
	}
	if block != nil && bytes.Contains(body, []byte("Extract finer story detail")) {
		block.once.Do(func() { close(block.entered) })
		<-block.release
	}
	if blockContinuity != nil && bytes.Contains(body, []byte("possible continuity problems")) {
		blockContinuity.once.Do(func() { close(blockContinuity.entered) })
		<-blockContinuity.release
	}
	text := atlasFixtureHandler(body)
	if handler != nil {
		text = handler(body)
	}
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
	return savant.StreamFixture("req_local", raw), nil
}

func (f *atlasFakeTransport) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *atlasFakeTransport) setBlock(b *detailBlocker) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.block = b
}

func (f *atlasFakeTransport) setBlockOverview(b *detailBlocker) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blockOverview = b
}

func (f *atlasFakeTransport) setBlockContinuity(b *detailBlocker) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blockContinuity = b
}

func (f *atlasFakeTransport) setHandler(h func([]byte) string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handler = h
}

type atlasFixture struct {
	db         *store.Store
	mux        *http.ServeMux
	api        *QuestionAPI
	ft         *atlasFakeTransport
	cookie     *http.Cookie
	owner      string
	workID     string
	sessionID  string
	analysisID string
}

func ownerOfForTest(c *http.Cookie) string {
	return fmt.Sprintf("reader-%x", sha256.Sum256([]byte(c.Value)))
}

func setupAtlas(t *testing.T) *atlasFixture {
	t.Helper()
	ctx := t.Context()
	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ft := &atlasFakeTransport{}
	rates, err := store.NewFreeRates(savant.Model)
	if err != nil {
		t.Fatal(err)
	}
	admission, err := analysis.NewAdmission(db, analysis.AdmissionConfig{
		Provider: savant.Config{APIKey: "fixture", Transport: ft},
		Rates:    rates, Slots: 2, PerMinute: 60000,
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	api, err := RegisterReader(mux, db, admission, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)
	f := &atlasFixture{db: db, mux: mux, api: api, ft: ft}
	w := send(t, mux, nil, "POST", "/works", "text/plain", atlasSource, 201)
	book := read[index](t, w)
	f.workID, f.sessionID = book.ID, book.Session
	f.cookie = w.Result().Cookies()[0]
	f.owner = ownerOfForTest(f.cookie)
	analysisID, err := db.CreateAnalysis(ctx, f.owner, f.workID)
	if err != nil {
		t.Fatal(err)
	}
	f.analysisID = analysisID
	return f
}

func (f *atlasFixture) seedOverview(t *testing.T, sessionID string) atlas.Overview {
	t.Helper()
	res, err := f.api.atlas.atlas.Run(t.Context(), f.owner, f.analysisID, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	return res.Overview
}

func (f *atlasFixture) atlasPath(sessionID string) string {
	return fmt.Sprintf("/works/%s/sessions/%s/atlas", f.workID, sessionID)
}

// testRemoteAddr gives each reader cookie a stable distinct client
// IP, so per-client gate buckets (detail/provision POSTs) are
// per-reader like in production instead of one shared httptest IP.
func testRemoteAddr(cookie *http.Cookie) string {
	if cookie == nil {
		return "192.0.2.1:1234"
	}
	sum := sha256.Sum256([]byte(cookie.Value))
	return fmt.Sprintf("198.51.100.%d:1234", int(sum[0])+1)
}

func (f *atlasFixture) req(t *testing.T, cookie *http.Cookie, method, path, body string, status int, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = testRemoteAddr(cookie)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s: got %d, want %d: %.300s", method, path, w.Code, status, w.Body.String())
	}
	return w
}

// rawReq is safe to call from goroutines (no t.FailNow).
func (f *atlasFixture) rawReq(method, path, body, key string) (int, []byte) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = testRemoteAddr(f.cookie)
	req.AddCookie(f.cookie)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, req)
	return w.Code, w.Body.Bytes()
}

func (f *atlasFixture) postDetail(t *testing.T, sessionID, key, body string, status int) analysis.DetailJob {
	t.Helper()
	w := f.req(t, f.cookie, "POST", f.atlasPath(sessionID)+"/detail", body, status,
		map[string]string{"Idempotency-Key": key})
	if status != http.StatusAccepted {
		return analysis.DetailJob{}
	}
	return read[analysis.DetailJob](t, w)
}

func (f *atlasFixture) waitJob(t *testing.T, sessionID, id string) analysis.DetailJob {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		w := f.req(t, f.cookie, "GET", f.atlasPath(sessionID)+"/detail/"+id, "", 200, nil)
		job := read[analysis.DetailJob](t, w)
		if analysis.DetailTerminal(job.Status) {
			return job
		}
		if time.Now().After(deadline) {
			t.Fatalf("detail job stuck at %s", job.Status)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func stagesByName(stages []analysis.StageStatus) map[string]analysis.StageStatus {
	m := map[string]analysis.StageStatus{}
	for _, s := range stages {
		m[s.Stage] = s
	}
	return m
}

func charByName(t *testing.T, ov atlas.Overview, name string) atlas.Character {
	t.Helper()
	for _, c := range ov.Characters {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("missing character %q in %+v", name, ov.Characters)
	return atlas.Character{}
}

// T7.1: the continuity GET serves stored tentative findings at the
// session limit (here whole-work), maps unknown analyses to 404,
// and never calls the provider on read.
func TestAtlasContinuityRoute(t *testing.T) {
	f := setupAtlas(t)
	f.seedOverview(t, f.sessionID)
	const contJSON = `{"findings":[{"key":"k1","kind":"identity","claim":"My name is Lúcia Vale came home on the final crossing of the Heron exactly six passengers","character_refs":["char2"],"quote_a":"On the final crossing of the Heron, exactly six passengers came home.","chapter_a":2,"before_a":"","after_a":"","quote_b":"My name is Lúcia Vale.","chapter_b":3,"before_b":"","after_b":"","alternative":"","alt_quote":"","alt_chapter":0,"alt_before":"","alt_after":""}]}`
	f.ft.setHandler(func(body []byte) string {
		if bytes.Contains(body, []byte("Audit the supplied source only")) {
			return contJSON
		}
		return atlasFixtureHandler(body)
	})
	if _, err := f.api.atlas.atlas.RunContinuity(t.Context(), f.owner, f.analysisID, f.sessionID, atlas.ContinuityRequest{}); err != nil {
		t.Fatal(err)
	}
	calls := f.ft.count()

	w := f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/continuity?analysis_id="+f.analysisID, "", 200, nil)
	out := read[struct {
		Findings []atlas.ContinuityFindingView `json:"findings"`
	}](t, w)
	if len(out.Findings) != 1 {
		t.Fatalf("findings = %+v, want the one seeded tentative finding", out.Findings)
	}
	got := out.Findings[0]
	if got.Kind != "identity" || got.Status != "tentative" || !strings.HasPrefix(got.ID, "cont_") {
		t.Fatalf("finding = %+v, want identity/tentative with a Go cont_ ID", got)
	}
	if got.EvidenceA.Passage == nil || got.EvidenceB.Passage == nil {
		t.Fatalf("finding anchors must carry verified passages: %+v", got)
	}
	f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/continuity?analysis_id=unknown", "", 404, nil)
	if f.ft.count() != calls {
		t.Fatalf("GET continuity dispatched provider calls: %d -> %d", calls, f.ft.count())
	}
}

// T9.20: the illustrations GET serves the stored whole-book drawings at
// the session limit, hides them entirely under a limit, maps unknown
// analyses to 404, and never calls the provider on read.
func TestAtlasIllustrationsRoute(t *testing.T) {
	f := setupAtlas(t)
	ov := f.seedOverview(t, f.sessionID)
	const sceneSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 20"><rect width="20" height="20" fill="#eee"/><circle cx="10" cy="10" r="6" fill="#b5651d"/></svg>`
	mina := charByName(t, ov, "Mina")
	rec := store.IllustrationsRecord{StageRevision: 1, Illustrations: []store.IllustrationRecord{
		{
			StableID: "ill_route_1", LocalKey: "s1", Ordinal: 0, Kind: store.IllustrationScene, Chapter: 1,
			Caption: "Mina opens the ferry office", SVG: sceneSVG,
			Quote: evidence.Candidate{Quote: "Mina opened the ferry office for the first time in eleven years.", Chapter: 1},
		},
		{
			StableID: "ill_route_2", LocalKey: "s2", Ordinal: 1, Kind: store.IllustrationScene, Chapter: 2,
			Caption: "The six-passenger entry", SVG: sceneSVG,
			Quote: evidence.Candidate{Quote: "On the final crossing of the Heron, exactly six passengers came home.", Chapter: 2},
		},
		{
			StableID: "ill_route_3", LocalKey: "s3", Ordinal: 2, Kind: store.IllustrationScene, Chapter: 3,
			Caption: "The name revealed", SVG: sceneSVG,
			Quote: evidence.Candidate{Quote: "My name is Lúcia Vale.", Chapter: 3},
		},
		{
			StableID: "por_route_1", LocalKey: "p1", Ordinal: 3, Kind: store.IllustrationPortrait, Chapter: 2,
			Caption: "Mina with the bell book", SVG: sceneSVG, CharacterID: mina.ID,
			Quote: evidence.Candidate{Quote: "On the final crossing of the Heron, exactly six passengers came home.", Chapter: 2},
		},
	}}
	if _, err := f.db.UpsertIllustrations(t.Context(), f.owner, f.analysisID, 0, 3, rec); err != nil {
		t.Fatal(err)
	}
	calls := f.ft.count()

	w := f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/illustrations?analysis_id="+f.analysisID, "", 200, nil)
	out := read[atlas.IllustrationsView](t, w)
	if len(out.Scenes) != 3 || len(out.Portraits) != 1 || !out.Complete {
		t.Fatalf("illustrations = %+v, want three scenes, one portrait and complete", out)
	}
	for i, sc := range out.Scenes {
		if sc.Chapter != i+1 {
			t.Fatalf("scene %d = chapter %d, want strictly chapter-ascending", i, sc.Chapter)
		}
	}
	if !strings.HasPrefix(out.Scenes[0].ID, "ill_") || !strings.HasPrefix(out.Portraits[0].ID, "por_") {
		t.Fatalf("IDs = %q / %q, want Go-derived ill_/por_ seeds", out.Scenes[0].ID, out.Portraits[0].ID)
	}
	if out.Scenes[0].Passage == nil || out.Portraits[0].CharacterName != "Mina" || out.Portraits[0].SVG != sceneSVG {
		t.Fatalf("illustration view incomplete: %+v", out)
	}
	f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/illustrations?analysis_id=unknown", "", 404, nil)

	// Under a limit the layer is the empty picture, never a whole-book
	// drawing that may show what the reader has not reached.
	limited, err := f.db.CreateSession(t.Context(), f.owner, f.workID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ChangeLimit(t.Context(), f.owner, limited, 1, 2); err != nil {
		t.Fatal(err)
	}
	f.seedOverview(t, limited)
	calls = f.ft.count()
	w = f.req(t, f.cookie, "GET", f.atlasPath(limited)+"/illustrations?analysis_id="+f.analysisID, "", 200, nil)
	limitedView := read[atlas.IllustrationsView](t, w)
	if len(limitedView.Scenes) != 0 || len(limitedView.Portraits) != 0 {
		t.Fatalf("restricted illustrations leaked: %+v", limitedView)
	}
	if f.ft.count() != calls {
		t.Fatalf("GET illustrations dispatched provider calls: %d -> %d", calls, f.ft.count())
	}
}

// A whole-book layer with one undrawn chapter still serves its other
// drawings, lists the skipped chapter, and clears the skip once the chapter
// is drawn.
func TestAtlasIllustrationsRouteSkippedChapters(t *testing.T) {
	f := setupAtlas(t)
	f.seedOverview(t, f.sessionID)
	const sceneSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 20 20"><rect width="20" height="20" fill="#eee"/></svg>`
	scene := func(id, key string, chapter int, quote string) store.IllustrationRecord {
		return store.IllustrationRecord{
			StableID: id, LocalKey: key, Ordinal: chapter - 1, Kind: store.IllustrationScene, Chapter: chapter,
			Caption: fmt.Sprintf("Scene %d", chapter), SVG: sceneSVG,
			Quote: evidence.Candidate{Quote: quote, Chapter: chapter},
		}
	}
	first := store.IllustrationsRecord{StageRevision: 1, SkippedChapters: []int{2},
		Illustrations: []store.IllustrationRecord{
			scene("ill_skip_1", "s1", 1, "Mina opened the ferry office for the first time in eleven years."),
			scene("ill_skip_3", "s3", 3, "My name is Lúcia Vale."),
		}}
	if _, err := f.db.UpsertIllustrations(t.Context(), f.owner, f.analysisID, 0, 3, first); err != nil {
		t.Fatal(err)
	}
	w := f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/illustrations?analysis_id="+f.analysisID, "", 200, nil)
	out := read[atlas.IllustrationsView](t, w)
	if out.Complete || len(out.Scenes) != 2 || !slices.Equal(out.SkippedChapters, []int{2}) {
		t.Fatalf("illustrations = %+v, want two scenes, skipped [2] and not complete", out)
	}

	// The retry eventually draws chapter 2: the skip is cleared and the
	// layer becomes complete.
	second := store.IllustrationsRecord{StageRevision: 2, Illustrations: []store.IllustrationRecord{
		scene("ill_skip_2", "s2", 2, "On the final crossing of the Heron, exactly six passengers came home."),
	}}
	if _, err := f.db.UpsertIllustrations(t.Context(), f.owner, f.analysisID, 0, 3, second); err != nil {
		t.Fatal(err)
	}
	w = f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/illustrations?analysis_id="+f.analysisID, "", 200, nil)
	out = read[atlas.IllustrationsView](t, w)
	if !out.Complete || len(out.Scenes) != 3 || len(out.SkippedChapters) != 0 {
		t.Fatalf("illustrations after the retry = %+v, want three scenes, no skips and complete", out)
	}
}

// Done-when (1): an overview loads with scenes (and detail) missing.
func TestAtlasOverviewPartialWithMissingScenes(t *testing.T) {
	f := setupAtlas(t)
	ov := f.seedOverview(t, f.sessionID)
	calls := f.ft.count()

	w := f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"?analysis_id="+f.analysisID, "", 200, nil)
	out := read[atlasOverview](t, w)
	if out.Overview == nil || len(out.Overview.Characters) != 4 || len(out.Overview.Beats) != 2 || len(out.Overview.Threads) != 1 {
		t.Fatalf("overview = %+v, want seeded cast", out.Overview)
	}
	if !out.Partial || len(out.Scenes) != 0 || len(out.DetailBeats) != 0 {
		t.Fatalf("partial/scene/detail = %v %+v %+v", out.Partial, out.Scenes, out.DetailBeats)
	}
	stages := stagesByName(out.Stages)
	if stages["overview"].Status != store.StageCommitted {
		t.Fatalf("overview stage = %+v", stages["overview"])
	}
	if stages["scenes"].Status != store.StagePending || stages["beats"].Status != store.StagePending {
		t.Fatalf("missing stages must read pending: %+v", stages)
	}
	if out.Relations == nil || len(out.Relations.Edges) != 0 {
		t.Fatalf("relations with no scenes = %+v", out.Relations)
	}

	// Thread follow and expansion work over the overview alone.
	threadID := ov.Threads[0].ID
	w = f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/threads/"+threadID+"/follow?analysis_id="+f.analysisID, "", 200, nil)
	follow := read[atlas.ThreadFollow](t, w)
	if len(follow.Entries) != 1 || follow.Thread.Status != atlas.ThreadOpen {
		t.Fatalf("follow before detail = %+v", follow)
	}
	parent := ov.Beats[0]
	w = f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/beats/"+parent.ID+"/expand?analysis_id="+f.analysisID, "", 200, nil)
	exp := read[atlas.Expansion](t, w)
	if exp.Parent.ID != parent.ID || len(exp.Children) != 0 {
		t.Fatalf("expansion before detail = %+v", exp)
	}
	w = f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/scenes?analysis_id="+f.analysisID, "", 200, nil)
	if !strings.Contains(w.Body.String(), `"scenes":[]`) {
		t.Fatalf("missing scenes must be an empty list, got %s", w.Body.String())
	}
	w = f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/relations?analysis_id="+f.analysisID, "", 200, nil)
	rel := read[atlas.RelationsView](t, w)
	if len(rel.Transitions) != 0 || len(rel.Edges) != 0 {
		t.Fatalf("relations before scenes = %+v", rel)
	}
	if f.ft.count() != calls {
		t.Fatalf("GET reads dispatched provider calls: %d -> %d", calls, f.ft.count())
	}
}

// Done-when (1)+(2): concurrent detail POSTs converge on one maker;
// idempotent retry returns the same job; stored-result reads and
// event subscriptions cost zero inference.
func TestAtlasDetailConcurrentConvergeAndZeroCostReads(t *testing.T) {
	f := setupAtlas(t)
	ov := f.seedOverview(t, f.sessionID)
	baseline := f.ft.count()
	blocker := &detailBlocker{entered: make(chan struct{}), release: make(chan struct{})}
	f.ft.setBlock(blocker)
	body := fmt.Sprintf(`{"analysis_id":%q,"chapter":2,"scope_revision":1}`, f.analysisID)
	path := f.atlasPath(f.sessionID) + "/detail"

	type result struct {
		code int
		id   string
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, key := range []string{"detail-key-1", "detail-key-2"} {
		wg.Add(1)
		go func(key string) {
			defer wg.Done()
			code, raw := f.rawReq("POST", path, body, key)
			var job analysis.DetailJob
			_ = json.Unmarshal(raw, &job)
			results <- result{code, job.ID}
		}(key)
	}
	<-blocker.entered
	wg.Wait()
	close(blocker.release)

	first := <-results
	second := <-results
	if first.code != 202 || second.code != 202 {
		t.Fatalf("concurrent POST codes = %d, %d", first.code, second.code)
	}
	if first.id == "" || first.id != second.id {
		t.Fatalf("concurrent POSTs did not converge: %q vs %q", first.id, second.id)
	}
	job := f.waitJob(t, f.sessionID, first.id)
	if job.Status != analysis.DetailCommitted || job.StageJobID == "" || job.StageRevision == 0 {
		t.Fatalf("committed job = %+v", job)
	}
	if delta := f.ft.count() - baseline; delta != 1 {
		t.Fatalf("provider calls for concurrent detail = %d, want exactly 1", delta)
	}

	// Idempotent retry: same key and payload, same job, no new call.
	retry := f.postDetail(t, f.sessionID, "detail-key-1", body, 202)
	if retry.ID != first.id || retry.Status != analysis.DetailCommitted {
		t.Fatalf("retry = %+v, want same committed job", retry)
	}
	// Same key, different payload: conflict, still no call.
	other := fmt.Sprintf(`{"analysis_id":%q,"chapter":1,"scope_revision":1}`, f.analysisID)
	f.postDetail(t, f.sessionID, "detail-key-1", other, 409)
	if f.ft.count() != baseline+1 {
		t.Fatalf("retries dispatched provider calls: calls=%d", f.ft.count())
	}

	// Stored results: overview now carries the detail beats, and
	// every read below is provider-free.
	calls := f.ft.count()
	w := f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"?analysis_id="+f.analysisID, "", 200, nil)
	out := read[atlasOverview](t, w)
	if stagesByName(out.Stages)["beats"].Status != store.StageCommitted {
		t.Fatalf("beats stage after promotion = %+v", out.Stages)
	}
	if len(out.DetailBeats) != 1 || !strings.Contains(out.DetailBeats[0].Title, "six-passenger") {
		t.Fatalf("detail beats in overview = %+v", out.DetailBeats)
	}
	parent := ov.Beats[0]
	w = f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/beats/"+parent.ID+"/expand?analysis_id="+f.analysisID, "", 200, nil)
	exp := read[atlas.Expansion](t, w)
	// Chapter-scoped detail has no parent beat, so expansion of the
	// overview beat stays consistently empty; the beat itself is
	// listed and addressable directly.
	if len(exp.Children) != 0 {
		t.Fatalf("parentless chapter detail must not hang under a beat: %+v", exp)
	}
	w = f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/detail-beats?analysis_id="+f.analysisID, "", 200, nil)
	var listed struct {
		Beats []atlas.StoryBeat `json:"beats"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil || len(listed.Beats) != 1 || listed.Beats[0].ID != out.DetailBeats[0].ID {
		t.Fatalf("detail-beats list = %+v (%v)", listed, err)
	}
	w = f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/beats/"+out.DetailBeats[0].ID+"?analysis_id="+f.analysisID, "", 200, nil)
	one := read[atlas.StoryBeat](t, w)
	if one.Source != store.BeatSourceDetail || one.ParentID != "" {
		t.Fatalf("detail beat by id = %+v", one)
	}
	// Snapshot and terminal-event reconnects: zero inference.
	f.req(t, f.cookie, "GET", path+"/"+first.id, "", 200, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "GET", path+"/"+first.id+"/events", nil)
	req.AddCookie(f.cookie)
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "event: committed") {
		t.Fatalf("terminal events = %d %q", rec.Code, rec.Body.String())
	}
	if f.ft.count() != calls {
		t.Fatalf("stored-result reads dispatched provider calls: %d -> %d", calls, f.ft.count())
	}
}

// Subscribing to the stream mid-run (and reconnecting) never triggers
// a POST or a second provider call.
func TestAtlasDetailEventsSubscribeDuringRun(t *testing.T) {
	f := setupAtlas(t)
	f.seedOverview(t, f.sessionID)
	baseline := f.ft.count()
	blocker := &detailBlocker{entered: make(chan struct{}), release: make(chan struct{})}
	f.ft.setBlock(blocker)
	body := fmt.Sprintf(`{"analysis_id":%q,"chapter":2,"scope_revision":1}`, f.analysisID)
	job := f.postDetail(t, f.sessionID, "stream-key", body, 202)
	<-blocker.entered

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "GET", f.atlasPath(f.sessionID)+"/detail/"+job.ID+"/events", nil)
	req.AddCookie(f.cookie)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		f.mux.ServeHTTP(rec, req)
		close(done)
	}()
	time.Sleep(50 * time.Millisecond) // let the subscription land
	close(blocker.release)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("events stream did not terminate after commit")
	}
	if !strings.Contains(rec.Body.String(), "event: committed") {
		t.Fatalf("stream body = %q", rec.Body.String())
	}
	if delta := f.ft.count() - baseline; delta != 1 {
		t.Fatalf("streaming dispatched extra provider calls: delta=%d", delta)
	}
}

// Done-when (supporting): through is derived from the session scope;
// tampered broader through parameters never widen the picture.
func TestAtlasThroughDerivedFromSession(t *testing.T) {
	f := setupAtlas(t)
	whole := f.seedOverview(t, f.sessionID)
	// A second, restricted session on the same work.
	w := f.req(t, f.cookie, "POST", "/works/"+f.workID+"/open?through=2", "", 200, nil)
	restricted := read[index](t, w)
	restrictedOv := f.seedOverview(t, restricted.Session)
	calls := f.ft.count()

	for _, tamper := range []string{"through=0", "through=99", "through=3"} {
		w = f.req(t, f.cookie, "GET", f.atlasPath(restricted.Session)+"?analysis_id="+f.analysisID+"&"+tamper, "", 200, nil)
		out := read[atlasOverview](t, w)
		if out.ThroughChapter != 2 || out.ScopeRevision != restricted.Revision {
			t.Fatalf("%s: scope = through %d rev %d, want the session's 2/%d", tamper, out.ThroughChapter, out.ScopeRevision, restricted.Revision)
		}
		if strings.Contains(w.Body.String(), "Lúcia") {
			t.Fatalf("%s: restricted picture leaked the chapter-3 reveal", tamper)
		}
		if out.Overview == nil {
			t.Fatalf("%s: restricted overview missing", tamper)
		}
		for _, c := range out.Overview.Characters {
			if c.Name == "Lúcia Vale" {
				t.Fatalf("%s: late identity in restricted cast", tamper)
			}
		}
	}
	// The whole-work person's ID resolves only to her restricted
	// registry entry (Wren, by anchor) — never to the late name.
	wholeLucia := charByName(t, whole, "Lúcia Vale")
	restrictedWren := charByName(t, restrictedOv, "Wren")
	w = f.req(t, f.cookie, "GET", f.atlasPath(restricted.Session)+"/characters/"+wholeLucia.ID+"?analysis_id="+f.analysisID, "", 200, nil)
	got := read[atlas.Character](t, w)
	if got.Name != "Wren" || strings.Contains(w.Body.String(), "Lúcia Vale") {
		t.Fatalf("restricted character = %+v (want Wren, no late name)", got)
	}
	if got.ID != restrictedWren.ID {
		t.Fatal("restricted character ID mismatch")
	}
	if f.ft.count() != calls {
		t.Fatalf("tampered reads dispatched provider calls: %d -> %d", calls, f.ft.count())
	}
}

// Foreign work/analysis/session and unknown IDs are indistinguishable
// 404s, and a cross-work detail attempt cannot mutate a snapshot.
func TestAtlasForeignUnknownAndCrossWork404(t *testing.T) {
	f := setupAtlas(t)
	f.seedOverview(t, f.sessionID)
	ctx := t.Context()
	otherWork, err := f.db.CreateWork(ctx, f.owner, "other", []byte(atlasSource))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.IndexWork(ctx, f.owner, otherWork.ID); err != nil {
		t.Fatal(err)
	}
	otherAnalysis, err := f.db.CreateAnalysis(ctx, f.owner, otherWork.ID)
	if err != nil {
		t.Fatal(err)
	}

	// No session cookie: a fresh foreign owner sees nothing.
	f.req(t, nil, "GET", f.atlasPath(f.sessionID)+"?analysis_id="+f.analysisID, "", 404, nil)
	// Unknown analysis with the right owner.
	f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"?analysis_id=no-such-analysis", "", 404, nil)
	// Missing analysis parameter is a malformed request.
	f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID), "", 400, nil)
	// Analysis of a different work under this session.
	f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"?analysis_id="+otherAnalysis, "", 404, nil)
	body := fmt.Sprintf(`{"analysis_id":%q,"chapter":1,"scope_revision":1}`, otherAnalysis)
	f.req(t, f.cookie, "POST", f.atlasPath(f.sessionID)+"/detail", body, 404,
		map[string]string{"Idempotency-Key": "cross-work"})
	snap, err := f.db.Snapshot(ctx, f.owner, otherAnalysis)
	if err != nil || snap.Revision != 0 {
		t.Fatalf("cross-work attempt mutated the foreign snapshot: %+v %v", snap, err)
	}
	// Unknown beats/characters/scenes are 404, like foreign ones.
	f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/beats/beat_unknown?analysis_id="+f.analysisID, "", 404, nil)
	f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/characters/char_unknown?analysis_id="+f.analysisID, "", 404, nil)
	f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/scenes/scene_unknown?analysis_id="+f.analysisID, "", 404, nil)
	f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/threads/thread_unknown/follow?analysis_id="+f.analysisID, "", 404, nil)
	// Relations cutoffs are validated inside the session limit.
	f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/relations?analysis_id="+f.analysisID+"&as_of_chapter=99", "", 404, nil)
	f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/relations?analysis_id="+f.analysisID+"&as_of_chapter=abc", "", 400, nil)
	f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/relations?analysis_id="+f.analysisID+"&as_of_scene=x&as_of_chapter=1", "", 400, nil)
}

// Mention resolution over HTTP: unambiguous names resolve, a shared
// title does not, and a late-revealed name cannot resolve (or leak)
// under a restricted session.
func TestAtlasResolveMentionsHTTP(t *testing.T) {
	f := setupAtlas(t)
	whole := f.seedOverview(t, f.sessionID)
	ana := charByName(t, whole, "Ana Ruiz")
	tomas := charByName(t, whole, "Tomas Vale")
	mina := charByName(t, whole, "Mina")

	resolve := func(sessionID, text string, status int) ([]analysis.ResolvedMention, string) {
		body := fmt.Sprintf(`{"analysis_id":%q,"text":%q}`, f.analysisID, text)
		w := f.req(t, f.cookie, "POST", f.atlasPath(sessionID)+"/resolve-mentions", body, status, nil)
		var out struct {
			Mentions []analysis.ResolvedMention `json:"mentions"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out.Mentions, w.Body.String()
	}

	mentions, _ := resolve(f.sessionID, "Captain smiled at Mina and Ana Ruiz.", 200)
	if len(mentions) != 3 {
		t.Fatalf("mentions = %+v, want 3", mentions)
	}
	if mentions[0].Resolved || mentions[0].CharacterID != "" || !mentions[0].Ambiguous {
		t.Fatalf("shared Captain title must stay unresolved: %+v", mentions[0])
	}
	if len(mentions[0].Candidates) != 2 || mentions[0].Candidates[0] != ana.ID || mentions[0].Candidates[1] != tomas.ID {
		// Candidates are sorted; compare as a set.
		set := map[string]bool{}
		for _, c := range mentions[0].Candidates {
			set[c] = true
		}
		if !set[ana.ID] || !set[tomas.ID] || len(set) != 2 {
			t.Fatalf("Captain candidates = %v, want both captains", mentions[0].Candidates)
		}
	}
	if !mentions[1].Resolved || mentions[1].CharacterID != mina.ID {
		t.Fatalf("Mina = %+v", mentions[1])
	}
	if !mentions[2].Resolved || mentions[2].CharacterID != ana.ID {
		t.Fatalf("Ana Ruiz = %+v", mentions[2])
	}

	// Restricted session: the late name is invisible, hence unresolvable.
	w := f.req(t, f.cookie, "POST", "/works/"+f.workID+"/open?through=2", "", 200, nil)
	restrictedSession := read[index](t, w).Session
	f.seedOverview(t, restrictedSession)
	mentions, raw := resolve(restrictedSession, "Lúcia Vale met Wren and Mina.", 200)
	if strings.Contains(raw, "Lúcia") {
		t.Fatalf("restricted resolution leaked the late name: %s", raw)
	}
	if len(mentions) != 2 {
		t.Fatalf("restricted mentions = %+v, want Wren+Mina", mentions)
	}
	if mentions[0].Text != "Wren" || !mentions[0].Resolved {
		t.Fatalf("restricted Wren = %+v", mentions[0])
	}
	if mentions[1].CharacterID != charByName(t, readRestrictedOv(t, f, restrictedSession), "Mina").ID {
		t.Fatalf("restricted Mina = %+v", mentions[1])
	}
	// A through field in the body is unknown and rejected outright.
	body := fmt.Sprintf(`{"analysis_id":%q,"text":"Mina","through":0}`, f.analysisID)
	f.req(t, f.cookie, "POST", f.atlasPath(f.sessionID)+"/resolve-mentions", body, 400, nil)
}

// M1 regression at the HTTP layer: an empty detail candidate fails
// pre-commit (job failed/output, stage failed, snapshot revision
// unchanged); a retry with a new key and a grounded candidate then
// succeeds, and the original key converges onto the committed twin
// instead of replaying the failed job forever (T9.3 r3).
func TestAtlasEmptyDetailRejectedBeforeCommit(t *testing.T) {
	f := setupAtlas(t)
	f.seedOverview(t, f.sessionID)
	ctx := t.Context()
	snapBefore, err := f.db.Snapshot(ctx, f.owner, f.analysisID)
	if err != nil {
		t.Fatal(err)
	}
	baseline := f.ft.count()
	const emptyDetail = `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
	f.ft.setHandler(func(body []byte) string {
		if bytes.Contains(body, []byte("Extract finer story detail")) {
			return emptyDetail
		}
		return atlasFixtureHandler(body)
	})
	body := fmt.Sprintf(`{"analysis_id":%q,"chapter":2,"scope_revision":1}`, f.analysisID)
	job := f.postDetail(t, f.sessionID, "empty-key", body, 202)
	done := f.waitJob(t, f.sessionID, job.ID)
	if done.Status != analysis.DetailFailed || done.FailureCode != "output" {
		t.Fatalf("empty candidate job = %+v, want failed/output", done)
	}
	snapAfter, err := f.db.Snapshot(ctx, f.owner, f.analysisID)
	if err != nil || snapAfter.Revision != snapBefore.Revision || len(snapAfter.Stages) != len(snapBefore.Stages) {
		t.Fatalf("empty candidate committed into snapshot: before=%+v after=%+v", snapBefore, snapAfter)
	}
	w := f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"?analysis_id="+f.analysisID, "", 200, nil)
	out := read[atlasOverview](t, w)
	if got := stagesByName(out.Stages)["beats"]; got.Status != store.StageFailed || got.Revision != 0 {
		t.Fatalf("beats stage after empty candidate = %+v, want failed/uncommitted", got)
	}

	// Retry with a grounded candidate under a new key: fresh job,
	// succeeds. The original key converges onto the committed twin
	// rather than replaying the failed job (T9.3 r3).
	f.ft.setHandler(nil)
	retry := f.postDetail(t, f.sessionID, "retry-key", body, 202)
	if retry.ID == job.ID {
		t.Fatal("retry with a new key must start a fresh job")
	}
	if done := f.waitJob(t, f.sessionID, retry.ID); done.Status != analysis.DetailCommitted {
		t.Fatalf("retry job = %+v, want committed", done)
	}
	replay := f.postDetail(t, f.sessionID, "empty-key", body, 202)
	if replay.ID != retry.ID || replay.Status != analysis.DetailCommitted {
		t.Fatalf("original-key replay = %+v, want the committed twin %s", replay, retry.ID)
	}
	if delta := f.ft.count() - baseline; delta != 2 {
		t.Fatalf("provider calls = %d, want empty attempt + retry", delta)
	}
}

// M2 regression: a stage committing mid-assembly cannot produce a
// mixed-generation response — the handler re-assembles until the
// bracketing snapshot+scope reads agree, so revision, stage
// revisions and data in one payload describe one generation.
func TestAtlasOverviewConsistentGeneration(t *testing.T) {
	f := setupAtlas(t)
	f.seedOverview(t, f.sessionID)
	ctx := t.Context()
	scope, err := f.db.Scope(ctx, f.owner, f.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	snapBefore, err := f.db.Snapshot(ctx, f.owner, f.analysisID)
	if err != nil {
		t.Fatal(err)
	}
	var hookAttempts atomic.Int64
	f.api.atlas.assembleHook = func(attempt int) {
		hookAttempts.Add(1)
		if attempt != 0 {
			return
		}
		// Commit a beats stage synchronously mid-assembly (as a
		// concurrent detail job finishing would).
		snap, err := f.db.Snapshot(ctx, f.owner, f.analysisID)
		if err != nil {
			t.Error(err)
			return
		}
		row, err := f.db.CreateStageJob(ctx, f.owner, store.StageJobInput{
			AnalysisID: f.analysisID, Stage: "beats", CacheKey: "hook-beats-1",
			ScopeKey: scope.CacheKey(), SessionID: scope.ID, OwnerScope: f.owner,
			StageVersion: "v1", PromptVersion: "p1", SchemaName: "beats", SchemaHash: "hash",
			Model: savant.Model, RangeLo: 2, RangeHi: 2, RegistryHash: "reg", Through: 0,
		})
		if err != nil {
			t.Error(err)
			return
		}
		if _, err := f.db.CommitStageScoped(ctx, f.owner, row.ID, snap.Revision, scope, []byte(`{"beats":[]}`)); err != nil {
			t.Error(err)
		}
	}
	defer func() { f.api.atlas.assembleHook = nil }()

	w := f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"?analysis_id="+f.analysisID, "", 200, nil)
	out := read[atlasOverview](t, w)
	if hookAttempts.Load() == 0 {
		t.Fatal("assembly hook never ran")
	}
	if want := snapBefore.Revision + 1; out.Revision != want {
		t.Fatalf("response revision = %d, want post-commit generation %d", out.Revision, want)
	}
	beats := stagesByName(out.Stages)["beats"]
	if beats.Status != store.StageCommitted || beats.Revision != out.Revision {
		t.Fatalf("beats stage = %+v in a revision-%d response: mixed generation", beats, out.Revision)
	}
	if out.Overview == nil || len(out.Overview.Characters) != 4 {
		t.Fatalf("overview data inconsistent with revision %d: %+v", out.Revision, out.Overview)
	}
}

// R1 end-to-end: detail interrupted under session A (empty
// candidate fails pre-commit, leaving the failed stage row minted
// under A), then a fresh session B (the reopen-the-book flow) POSTs
// the same detail with a grounded candidate — prepare rebinds the
// row to B and the job commits on that same stage row.
func TestAtlasDetailCrossSessionRecovery(t *testing.T) {
	f := setupAtlas(t)
	f.seedOverview(t, f.sessionID)
	ctx := t.Context()
	baseline := f.ft.count()
	const emptyDetail = `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
	f.ft.setHandler(func(body []byte) string {
		if bytes.Contains(body, []byte("Extract finer story detail")) {
			return emptyDetail
		}
		return atlasFixtureHandler(body)
	})
	bodyA := fmt.Sprintf(`{"analysis_id":%q,"chapter":2,"scope_revision":1}`, f.analysisID)
	jobA := f.postDetail(t, f.sessionID, "session-a-key", bodyA, 202)
	if done := f.waitJob(t, f.sessionID, jobA.ID); done.Status != analysis.DetailFailed {
		t.Fatalf("session A job = %+v, want failed (interrupted)", done)
	}
	rows, err := f.db.StageJobs(ctx, f.owner, f.analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var beatsRow store.StageJob
	for _, row := range rows {
		if row.Stage == "beats" {
			beatsRow = row
		}
	}
	if beatsRow.ID == "" || beatsRow.SessionID != f.sessionID || beatsRow.Revision != 0 {
		t.Fatalf("interrupted beats row = %+v, want uncommitted row minted under session A", beatsRow)
	}

	// Fresh session B on the same work (reopen flow), grounded provider.
	f.ft.setHandler(nil)
	w := f.req(t, f.cookie, "POST", "/works/"+f.workID+"/open", "", 200, nil)
	sessionB := read[index](t, w).Session
	if sessionB == f.sessionID {
		t.Fatal("reopen must mint a fresh session")
	}
	bodyB := fmt.Sprintf(`{"analysis_id":%q,"chapter":2,"scope_revision":1}`, f.analysisID)
	jobB := f.postDetail(t, sessionB, "session-b-key", bodyB, 202)
	doneB := f.waitJob(t, sessionB, jobB.ID)
	if doneB.Status != analysis.DetailCommitted {
		t.Fatalf("session B job = %+v, want committed via cross-session recovery", doneB)
	}
	if doneB.StageJobID != beatsRow.ID {
		t.Fatalf("session B committed stage %q, want rebound row %q", doneB.StageJobID, beatsRow.ID)
	}
	got, err := f.db.StageJobByID(ctx, f.owner, beatsRow.ID)
	if err != nil || got.SessionID != sessionB || got.Revision == 0 {
		t.Fatalf("rebound row = %+v %v, want session B + committed", got, err)
	}
	if delta := f.ft.count() - baseline; delta != 2 {
		t.Fatalf("provider calls = %d, want interrupted attempt + one recovery dispatch", delta)
	}
}

// A stage finished in parts reads committed, so the atlas is no longer
// partial once every stage is committed.
func TestAtlasPartialOnlyWhenSomethingIsMissing(t *testing.T) {
	ov := &atlas.Overview{}
	committed := []analysis.StageStatus{
		{Stage: "overview", Status: store.StageCommitted},
		{Stage: "scenes", Status: store.StageCommitted},
		{Stage: "beats", Status: store.StageCommitted},
		{Stage: "continuity", Status: store.StageCommitted},
	}
	if atlasPartial(ov, committed) {
		t.Fatal("a fully committed atlas is partial")
	}
	if !atlasPartial(nil, committed) {
		t.Fatal("a missing overview is not partial")
	}
	if !atlasPartial(ov, []analysis.StageStatus{{Stage: "scenes", Status: store.StagePending}}) {
		t.Fatal("a pending stage is not partial")
	}
	if !atlasPartial(ov, []analysis.StageStatus{{Stage: "scenes", Status: store.StageFailed}}) {
		t.Fatal("a failed stage is not partial")
	}
}

func readRestrictedOv(t *testing.T, f *atlasFixture, sessionID string) atlas.Overview {
	t.Helper()
	w := f.req(t, f.cookie, "GET", f.atlasPath(sessionID)+"?analysis_id="+f.analysisID, "", 200, nil)
	out := read[atlasOverview](t, w)
	if out.Overview == nil {
		t.Fatal("restricted overview missing")
	}
	return *out.Overview
}

// detailTaskAndRegistry splits one recorded beats request into the task
// text and the registry hash the stage key is built from.
func detailTaskAndRegistry(t *testing.T, body string) (task, registry string) {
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
	head, reg, ok := strings.Cut(in.Task, "registry:")
	if !ok {
		t.Fatalf("task text has no registry marker: %q", in.Task)
	}
	return head, strings.TrimSpace(reg)
}

// The detail POST accepts the optional beats variations, passes them to
// the atlas request (visible in the task text and the stage-key marker),
// rejects an out-of-range bound with 400, and keeps the default body
// unchanged.
func TestAtlasDetailRequestOptions(t *testing.T) {
	f := setupAtlas(t)
	f.seedOverview(t, f.sessionID)

	var mu sync.Mutex
	var bodies []string
	f.ft.setHandler(func(body []byte) string {
		if bytes.Contains(body, []byte("Extract finer story detail")) {
			mu.Lock()
			bodies = append(bodies, string(body))
			mu.Unlock()
		}
		return atlasFixtureHandler(body)
	})
	lastBody := func() string {
		mu.Lock()
		defer mu.Unlock()
		return bodies[len(bodies)-1]
	}

	// Default body: no variations in the task text or the job snapshot.
	def := f.postDetail(t, f.sessionID, "opt-default",
		fmt.Sprintf(`{"analysis_id":%q,"chapter":2,"scope_revision":1}`, f.analysisID), 202)
	defJob := f.waitJob(t, f.sessionID, def.ID)
	if defJob.Status != analysis.DetailCommitted {
		t.Fatalf("default job = %+v", defJob)
	}
	defRaw, err := json.Marshal(defJob)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(defRaw), "quote_rule_restated") || strings.Contains(string(defRaw), "max_items") {
		t.Fatalf("default job snapshot carries option fields: %s", defRaw)
	}
	defTask, defReg := detailTaskAndRegistry(t, lastBody())
	if strings.Contains(defTask, "Quote rule:") || strings.Contains(defTask, "Return at most") {
		t.Fatalf("default task text carries variations: %q", defTask)
	}

	// The variations reach the atlas request: task text and key marker.
	opt := f.postDetail(t, f.sessionID, "opt-bounded",
		fmt.Sprintf(`{"analysis_id":%q,"chapter":2,"scope_revision":1,"quote_rule_restated":true,"max_items":2}`, f.analysisID), 202)
	optJob := f.waitJob(t, f.sessionID, opt.ID)
	if optJob.Status != analysis.DetailCommitted || !optJob.QuoteRuleRestated || optJob.MaxItems != 2 {
		t.Fatalf("option job = %+v", optJob)
	}
	optTask, optReg := detailTaskAndRegistry(t, lastBody())
	for _, want := range []string{
		"Quote rule:",
		"never move the quote into",
		"Return at most 2 new beats.",
	} {
		if !strings.Contains(optTask, want) {
			t.Fatalf("option task text missing %q: %q", want, optTask)
		}
	}
	if optReg == defReg {
		t.Fatalf("option request reused the default stage key: registry %q", optReg)
	}
	// The options are part of the request identity: the same key with a
	// different bound is a conflict, not a replay.
	f.postDetail(t, f.sessionID, "opt-bounded",
		fmt.Sprintf(`{"analysis_id":%q,"chapter":2,"scope_revision":1,"quote_rule_restated":true,"max_items":3}`, f.analysisID), 409)

	// A present max_items must be 1..MaxDetailBeats.
	for _, bad := range []string{"0", "-1", strconv.Itoa(store.MaxDetailBeats + 1)} {
		f.postDetail(t, f.sessionID, "opt-bad-"+bad,
			fmt.Sprintf(`{"analysis_id":%q,"chapter":2,"scope_revision":1,"max_items":%s}`, f.analysisID, bad), 400)
	}
	// Strict decoding survives the new fields.
	f.postDetail(t, f.sessionID, "opt-unknown",
		fmt.Sprintf(`{"analysis_id":%q,"chapter":2,"scope_revision":1,"quote_rule":true}`, f.analysisID), 400)
}
