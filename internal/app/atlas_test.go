package app

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/store"
)

// Fixture mode serves the atlas endpoints offline: no API key, no
// network transport. Reads come from stored projections and the
// detail POST commits the fixture transport's empty beats candidate
// against the stored cast.
func TestAtlasFixtureOffline(t *testing.T) {
	env := map[string]string{"SAGABREAKER_DATA_DIR": t.TempDir(), "SAGABREAKER_FIXTURE": "true"}
	settings, err := LoadSettings(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(settings)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ctx := t.Context()

	var cookie *http.Cookie
	request := func(method, path, body string, status int, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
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
		svc.server.Handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body.String())
		}
		return w
	}

	const text = "Chapter 1. The office\nMina opened the ferry office.\nChapter 2. Later\nMina read the last entry aloud."
	w := request("POST", "/works", fmt.Sprintf(`{"title":"Book","text":%q}`, text), 201, nil)
	cookie = w.Result().Cookies()[0]
	var book struct{ ID, Session string }
	if err := json.Unmarshal(w.Body.Bytes(), &book); err != nil {
		t.Fatal(err)
	}
	owner := fmt.Sprintf("reader-%x", sha256.Sum256([]byte(cookie.Value)))
	analysisID, err := svc.storage.CreateAnalysis(ctx, owner, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.storage.UpsertCast(ctx, owner, analysisID, 0, 2, store.CastRecord{
		Characters: []store.CastCharacterRecord{{
			StableID: "char_mina", LocalKey: "c1", Ordinal: 0, Name: "Mina",
			Evidence: evidence.Candidate{Quote: "Mina opened the ferry office.", Chapter: 1},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	base := fmt.Sprintf("/works/%s/sessions/%s/atlas", book.ID, book.Session)
	w = request("GET", base+"?analysis_id="+analysisID, "", 200, nil)
	var overview struct {
		Partial  bool `json:"partial"`
		Overview *struct {
			Characters []struct {
				Name string `json:"name"`
			} `json:"characters"`
		} `json:"overview"`
		Stages []analysis.StageStatus `json:"stages"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	if overview.Overview == nil || len(overview.Overview.Characters) != 1 || overview.Overview.Characters[0].Name != "Mina" {
		t.Fatalf("fixture overview = %+v", overview.Overview)
	}
	seen := map[string]string{}
	for _, s := range overview.Stages {
		seen[s.Stage] = s.Status
	}
	if seen["beats"] != store.StagePending || seen["scenes"] != store.StagePending {
		t.Fatalf("fixture stages before detail = %v", seen)
	}

	body := fmt.Sprintf(`{"analysis_id":%q,"chapter":1,"scope_revision":1}`, analysisID)
	w = request("POST", base+"/detail", body, 202, map[string]string{"Idempotency-Key": "fixture-detail"})
	var job analysis.DetailJob
	if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil || job.ID == "" {
		t.Fatalf("detail job = %s (%v)", w.Body.String(), err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		w = request("GET", base+"/detail/"+job.ID, "", 200, nil)
		if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
		if analysis.DetailTerminal(job.Status) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("fixture detail job stuck at %s", job.Status)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if job.Status != analysis.DetailCommitted {
		rows, _ := svc.storage.StageJobs(ctx, owner, analysisID, -1)
		t.Fatalf("fixture detail job = %+v, want committed against the stored cast; stages=%+v", job, rows)
	}
	w = request("GET", base+"?analysis_id="+analysisID, "", 200, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	seen = map[string]string{}
	for _, s := range overview.Stages {
		seen[s.Stage] = s.Status
	}
	if seen["beats"] != store.StageCommitted {
		t.Fatalf("beats stage after fixture promotion = %v (%s)", seen, w.Body.String())
	}
	// Unknown analyses stay indistinguishable in fixture mode too.
	request("GET", base+"?analysis_id=no-such-analysis", "", 404, nil)
}

// m6: fixture beat attribution is token-wise — "Tomas Vale" is never
// grounded in a sentence about "Tomas Valencia".
func TestFixtureBeatCandidateTokenWise(t *testing.T) {
	task := "Bounded detail request: chapters 1-1 only. Registry references:\n" +
		"char1 = char_x \"Tomas Vale\" first chapter 1 aliases: -\n"
	mkInput := func(source string) string {
		raw, err := json.Marshal(map[string]string{"edition": "e", "source": source, "task": task})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	quoteOf := func(candidate string) (string, int) {
		var cand struct {
			Beats []struct {
				Quote         string   `json:"quote"`
				CharacterRefs []string `json:"character_refs"`
			} `json:"beats"`
		}
		if err := json.Unmarshal([]byte(candidate), &cand); err != nil {
			t.Fatal(err)
		}
		if len(cand.Beats) == 0 {
			return "", 0
		}
		return cand.Beats[0].Quote, len(cand.Beats[0].CharacterRefs)
	}

	// The Valencia sentence comes first but must be skipped for the
	// exact-name sentence.
	source := "Chapter 1. Harbour\nTomas Valencia sailed at dawn. Tomas Vale mended the nets.\nChapter 2. Later\nTomas Vale went home."
	quote, refs := quoteOf(fixtureBeatCandidate(mkInput(source)))
	if quote != "Tomas Vale mended the nets." || refs != 1 {
		t.Fatalf("fixture quote = %q refs=%d, want the exact-name sentence", quote, refs)
	}
	// Only a Valencia sentence in range: no grounded beat.
	source = "Chapter 1. Harbour\nTomas Valencia sailed at dawn.\nChapter 2. Later\nTomas Vale went home."
	if quote, _ := quoteOf(fixtureBeatCandidate(mkInput(source))); quote != "" {
		t.Fatalf("fixture attributed Tomas Vale from Valencia sentence: %q", quote)
	}

	// Chunk stripping happens BEFORE name matching: a chunk whose
	// earlier line names Tomas Vale but whose last line is Mina's
	// sentence must not attribute Mina's sentence to Tomas Vale.
	source = "Chapter 1. Harbour\nTomas Vale wrote a note\nMina opened the ferry office. Tomas Vale mended the nets.\nChapter 2. Later\nTomas Vale went home."
	quote, _ = quoteOf(fixtureBeatCandidate(mkInput(source)))
	if quote != "Tomas Vale mended the nets." {
		t.Fatalf("fixture quote after strip-first = %q, want the exact-name last-line sentence", quote)
	}
}

// M1 at the fixture layer: a chapter with no sentence naming the
// cast character yields the empty fixture candidate, which the
// atlas layer rejects pre-commit — job failed/output, snapshot
// revision unchanged, beats stage failed (not committed).
func TestAtlasFixtureEmptyDetailNotCommitted(t *testing.T) {
	env := map[string]string{"SAGABREAKER_DATA_DIR": t.TempDir(), "SAGABREAKER_FIXTURE": "true"}
	settings, err := LoadSettings(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(settings)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ctx := t.Context()

	var cookie *http.Cookie
	request := func(method, path, body string, status int, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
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
		svc.server.Handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body.String())
		}
		return w
	}
	const text = "Chapter 1. The office\nMina opened the ferry office.\nChapter 2. Later\nZara locked the harbour office."
	w := request("POST", "/works", fmt.Sprintf(`{"title":"Book","text":%q}`, text), 201, nil)
	cookie = w.Result().Cookies()[0]
	var book struct{ ID, Session string }
	if err := json.Unmarshal(w.Body.Bytes(), &book); err != nil {
		t.Fatal(err)
	}
	owner := fmt.Sprintf("reader-%x", sha256.Sum256([]byte(cookie.Value)))
	analysisID, err := svc.storage.CreateAnalysis(ctx, owner, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Zara is revealed only in chapter 2; chapter 1 has no sentence
	// naming her, so the fixture candidate for chapter 1 is empty.
	if _, err := svc.storage.UpsertCast(ctx, owner, analysisID, 0, 2, store.CastRecord{
		Characters: []store.CastCharacterRecord{{
			StableID: "char_zara", LocalKey: "c1", Ordinal: 0, Name: "Zara",
			Evidence: evidence.Candidate{Quote: "Zara locked the harbour office.", Chapter: 2},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("/works/%s/sessions/%s/atlas", book.ID, book.Session)
	body := fmt.Sprintf(`{"analysis_id":%q,"chapter":1,"scope_revision":1}`, analysisID)
	w = request("POST", base+"/detail", body, 202, map[string]string{"Idempotency-Key": "fixture-empty"})
	var job analysis.DetailJob
	if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil || job.ID == "" {
		t.Fatalf("detail job = %s (%v)", w.Body.String(), err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		w = request("GET", base+"/detail/"+job.ID, "", 200, nil)
		if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
		if analysis.DetailTerminal(job.Status) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("fixture empty detail job stuck at %s", job.Status)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if job.Status != analysis.DetailFailed || job.FailureCode != "output" {
		t.Fatalf("empty fixture job = %+v, want failed/output", job)
	}
	snap, err := svc.storage.Snapshot(ctx, owner, analysisID)
	if err != nil || snap.Revision != 0 || len(snap.Stages) != 0 {
		t.Fatalf("empty fixture candidate committed into snapshot: %+v %v", snap, err)
	}
	w = request("GET", base+"?analysis_id="+analysisID, "", 200, nil)
	var overview struct {
		Stages []analysis.StageStatus `json:"stages"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	for _, s := range overview.Stages {
		if s.Stage == "beats" && s.Status != store.StageFailed {
			t.Fatalf("beats stage = %+v, want failed (retryable), not committed", s)
		}
	}
}

// T9.20: the fixture illustrations candidate is grounded in the requested
// chapter's own text and carries a clean, allowlisted SVG; when the chapter
// has no exact sentence the empty candidate is returned instead of an
// invented drawing.
func TestFixtureIllustrationsCandidateGrounded(t *testing.T) {
	const source = "Chapter 1. The office\nMina opened the ferry office.\nChapter 2. Later\nMina read the last entry aloud."
	mkInput := func(task string) string {
		raw, err := json.Marshal(map[string]string{"edition": "e", "source": source, "task": task})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	type cand struct {
		Scenes []struct {
			Key, Caption, SVG, Quote string
			Chapter                  int
		} `json:"scenes"`
		Portraits []any `json:"portraits"`
	}
	decode := func(s string) cand {
		var c cand
		if err := json.Unmarshal([]byte(s), &c); err != nil {
			t.Fatal(err)
		}
		return c
	}

	c := decode(fixtureIllustrationsCandidate(mkInput("Whole-book illustration request: chapters 1-2 (batch 1 of 1). Draw one scene for each unit:\n- chapter 1\n- chapter 2\n")))
	if len(c.Scenes) != 1 || c.Scenes[0].Chapter != 1 || c.Portraits == nil {
		t.Fatalf("fixture illustrations = %+v, want one chapter-1 scene and an empty portraits array", c)
	}
	if !strings.Contains(source, c.Scenes[0].Quote) || c.Scenes[0].Quote == "" {
		t.Fatalf("fixture quote %q is not exact source text", c.Scenes[0].Quote)
	}
	if !strings.HasPrefix(c.Scenes[0].SVG, "<svg") || strings.Contains(strings.ToLower(c.Scenes[0].SVG), "<script") {
		t.Fatalf("fixture SVG = %q, want a clean svg", c.Scenes[0].SVG)
	}
	if c.Scenes[0].Key == "" || c.Scenes[0].Caption == "" {
		t.Fatalf("fixture scene lacks key/caption: %+v", c.Scenes[0])
	}

	// A range naming no chapter in the book yields the empty candidate.
	c = decode(fixtureIllustrationsCandidate(mkInput("Whole-book illustration request: chapters 9-9 (batch 1 of 1).\n")))
	if len(c.Scenes) != 0 {
		t.Fatalf("out-of-range fixture = %+v, want empty", c)
	}
}
