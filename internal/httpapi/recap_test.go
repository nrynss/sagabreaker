package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

// Restricted registry (through chapter 2): char1=Ana Ruiz, char2=Mina,
// char3=Tomas Vale, char4=Wren; thread1 = the Heron thread.
const restrictedRecapJSON = `{
 "recent_events":[
  {"text":"On the final crossing of the Heron, exactly six passengers came home.","quote":"On the final crossing of the Heron, exactly six passengers came home.","chapter":2,"before":"","after":"","character_refs":["char2"],"thread_refs":["thread1"],"beat_refs":[]}
 ],
 "last_appearances":[
  {"text":"Mina opened the ferry office for the first time in eleven years.","quote":"Mina opened the ferry office for the first time in eleven years.","chapter":1,"before":"","after":"","character_refs":["char2"],"thread_refs":[],"beat_refs":[]}
 ],
 "open_threads":[
  {"text":"Six passengers came home on the final crossing of the Heron.","quote":"On the final crossing of the Heron, exactly six passengers came home.","chapter":2,"before":"","after":"","character_refs":["char2"],"thread_refs":["thread1"],"beat_refs":[]}
 ]
}`

// Whole-work registry: char1=Ana Ruiz, char2=Lúcia Vale, char3=Mina,
// char4=Tomas Vale.
const wholeRecapJSON = `{
 "recent_events":[
  {"text":"My name is Lúcia Vale.","quote":"My name is Lúcia Vale.","chapter":3,"before":"","after":"","character_refs":["char2"],"thread_refs":[],"beat_refs":[]}
 ],
 "last_appearances":[
  {"text":"Mina opened the ferry office for the first time in eleven years.","quote":"Mina opened the ferry office for the first time in eleven years.","chapter":1,"before":"","after":"","character_refs":["char3"],"thread_refs":[],"beat_refs":[]}
 ],
 "open_threads":[
  {"text":"Six passengers came home on the final crossing of the Heron.","quote":"On the final crossing of the Heron, exactly six passengers came home.","chapter":2,"before":"","after":"","character_refs":["char3"],"thread_refs":["thread1"],"beat_refs":[]}
 ]
}`

func TestRecapRoutesAreScopedAndReplayFree(t *testing.T) {
	f := setupAtlas(t)
	var bodies []string
	f.ft.setHandler(func(body []byte) string {
		bodies = append(bodies, string(body))
		if bytes.Contains(body, []byte("Previously-on recap request")) {
			if bytes.Contains(body, []byte("Lúcia")) {
				return wholeRecapJSON
			}
			return restrictedRecapJSON
		}
		return atlasFixtureHandler(body)
	})
	ctx := t.Context()
	limited, err := f.db.CreateSession(ctx, f.owner, f.workID)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := f.db.ChangeLimit(ctx, f.owner, limited, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	f.seedOverview(t, limited)

	base := fmt.Sprintf("/works/%s/sessions/%s/recap", f.workID, limited)
	getPath := base + "?analysis_id=" + f.analysisID
	// Nothing stored yet: a plain 404 empty state, no provider call.
	f.req(t, f.cookie, "GET", getPath, "", http.StatusNotFound, nil)
	// The paid POST requires an idempotency key, rejects any through
	// smuggled in the body, and refuses a stale scope revision.
	body := fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d}`, f.analysisID, scope.Revision)
	f.req(t, f.cookie, "POST", base, body, http.StatusBadRequest, nil)
	f.req(t, f.cookie, "POST", base,
		fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d,"through":0}`, f.analysisID, scope.Revision),
		http.StatusBadRequest, map[string]string{"Idempotency-Key": "k-through"})
	stale := fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d}`, f.analysisID, scope.Revision+9)
	f.req(t, f.cookie, "POST", base, stale, http.StatusConflict, map[string]string{"Idempotency-Key": "k-stale"})

	callsBefore := f.ft.count()
	w := f.req(t, f.cookie, "POST", base, body, http.StatusOK, map[string]string{"Idempotency-Key": "k1"})
	if strings.Contains(w.Body.String(), "Lúcia") {
		t.Fatalf("restricted recap route leaked the reveal: %s", w.Body.String())
	}
	var recap reader.Recap
	if err := json.Unmarshal(w.Body.Bytes(), &recap); err != nil {
		t.Fatal(err)
	}
	if recap.Mode != reader.RecapModeChapter || recap.ThroughChapter != 2 ||
		recap.ThroughResolvedChapter != 2 || recap.LastSavedChapter != 2 {
		t.Fatalf("restricted recap geometry: %+v", recap)
	}
	if len(recap.RecentEvents) != 1 || recap.RecentEvents[0].Passage == nil ||
		recap.RecentEvents[0].Passage.Chapter > 2 {
		t.Fatalf("restricted recap statement: %+v", recap.RecentEvents)
	}
	if f.ft.count() != callsBefore+1 {
		t.Fatalf("provider calls = %d, want one recap stage call", f.ft.count())
	}
	// Replay: same key and payload, no new provider call.
	f.req(t, f.cookie, "POST", base, body, http.StatusOK, map[string]string{"Idempotency-Key": "k1"})
	f.req(t, f.cookie, "GET", getPath, "", http.StatusOK, nil)
	if f.ft.count() != callsBefore+1 {
		t.Fatalf("replay dispatched a provider call: %d", f.ft.count())
	}
	for _, b := range bodies {
		if strings.Contains(b, "Previously-on recap request: through chapter 2") &&
			strings.Contains(b, "Lúcia") {
			t.Fatal("restricted recap request contained later source")
		}
	}

	// Whole-work session: clearly labelled entire-work, reveal allowed.
	f.seedOverview(t, f.sessionID)
	wholeScope, err := f.db.Scope(ctx, f.owner, f.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	wholeBase := fmt.Sprintf("/works/%s/sessions/%s/recap", f.workID, f.sessionID)
	wholeBody := fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d}`, f.analysisID, wholeScope.Revision)
	w = f.req(t, f.cookie, "POST", wholeBase, wholeBody, http.StatusOK, map[string]string{"Idempotency-Key": "k2"})
	var whole reader.Recap
	if err := json.Unmarshal(w.Body.Bytes(), &whole); err != nil {
		t.Fatal(err)
	}
	if whole.Mode != reader.RecapModeEntireWork || whole.ThroughChapter != 0 || whole.ThroughResolvedChapter != 3 {
		t.Fatalf("whole recap geometry: %+v", whole)
	}
	if !strings.Contains(w.Body.String(), "Lúcia Vale") {
		t.Fatalf("whole-work recap should be allowed the reveal: %s", w.Body.String())
	}
}

func TestRecapRoutesDisabledWithoutAdmission(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	mux := http.NewServeMux()
	api, err := RegisterReader(mux, db, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)
	w := send(t, mux, nil, "POST", "/works", "text/plain", atlasSource, 201)
	book := read[index](t, w)
	cookie := w.Result().Cookies()[0]
	analysisID, err := db.CreateAnalysis(ctx, ownerOfForTest(cookie), book.ID)
	if err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("/works/%s/sessions/%s/recap", book.ID, book.Session)
	mk := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.AddCookie(cookie)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", "k1")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	post := mk("POST", base, fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d}`, analysisID, book.Revision))
	if post.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled recap POST = %d, want 503: %s", post.Code, post.Body.String())
	}
	get := mk("GET", base+"?analysis_id="+analysisID, "")
	if get.Code != http.StatusNotFound {
		t.Fatalf("empty recap GET = %d, want 404: %s", get.Code, get.Body.String())
	}
}

func TestRecapKeyConflictRoute(t *testing.T) {
	f := setupAtlas(t)
	f.ft.setHandler(func(body []byte) string {
		if bytes.Contains(body, []byte("Previously-on recap request")) {
			return restrictedRecapJSON
		}
		return atlasFixtureHandler(body)
	})
	ctx := t.Context()
	limited, err := f.db.CreateSession(ctx, f.owner, f.workID)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := f.db.ChangeLimit(ctx, f.owner, limited, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	f.seedOverview(t, limited)
	base := fmt.Sprintf("/works/%s/sessions/%s/recap", f.workID, limited)
	body := fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d}`, f.analysisID, scope.Revision)
	f.req(t, f.cookie, "POST", base, body, http.StatusOK, map[string]string{"Idempotency-Key": "k-conflict"})
	calls := f.ft.count()

	other, err := f.db.CreateAnalysis(ctx, f.owner, f.workID)
	if err != nil {
		t.Fatal(err)
	}
	otherBody := fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d}`, other, scope.Revision)
	w := f.req(t, f.cookie, "POST", base, otherBody, http.StatusConflict, map[string]string{"Idempotency-Key": "k-conflict"})
	if !strings.Contains(w.Body.String(), "key_conflict") {
		t.Fatalf("conflict body = %s", w.Body.String())
	}
	if f.ft.count() != calls {
		t.Fatal("key conflict dispatched a provider call")
	}
	// Same key + same payload replays free.
	f.req(t, f.cookie, "POST", base, body, http.StatusOK, map[string]string{"Idempotency-Key": "k-conflict"})
	if f.ft.count() != calls {
		t.Fatal("same-key replay dispatched a provider call")
	}
}

// recapBlockTransport blocks recap stage calls while armed, so a
// test can cancel the client context mid-generation.
type recapBlockTransport struct {
	mu      sync.Mutex
	calls   int
	armed   bool
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (f *recapBlockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	f.mu.Lock()
	f.calls++
	armed := f.armed
	f.mu.Unlock()
	isRecap := bytes.Contains(body, []byte("Previously-on recap request"))
	if armed && isRecap {
		f.once.Do(func() { close(f.entered) })
		<-f.release
	}
	text := atlasFixtureHandler(body)
	if isRecap {
		text = restrictedRecapJSON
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
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"req_local"}},
		Body:       io.NopCloser(strings.NewReader(string(raw))),
	}, nil
}

func (f *recapBlockTransport) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *recapBlockTransport) arm() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.armed = true
}

func TestRecapPostSurvivesClientCancel(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ft := &recapBlockTransport{entered: make(chan struct{}), release: make(chan struct{})}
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
	w := send(t, mux, nil, "POST", "/works", "text/plain", atlasSource, 201)
	book := read[index](t, w)
	cookie := w.Result().Cookies()[0]
	owner := ownerOfForTest(cookie)
	analysisID, err := db.CreateAnalysis(ctx, owner, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	limited, err := db.CreateSession(ctx, owner, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := db.ChangeLimit(ctx, owner, limited, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.atlas.atlas.Run(ctx, owner, analysisID, limited); err != nil {
		t.Fatal(err)
	}
	base := fmt.Sprintf("/works/%s/sessions/%s/recap", book.ID, limited)
	body := fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d}`, analysisID, scope.Revision)

	ft.arm()
	clientCtx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("POST", base, strings.NewReader(body)).WithContext(clientCtx)
	req.AddCookie(cookie)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "k-cancel")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		mux.ServeHTTP(rec, req)
		close(done)
	}()
	select {
	case <-ft.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("recap generation never reached the provider")
	}
	cancel()
	close(ft.release)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("handler did not finish after client cancel")
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("detached generation after cancel = %d: %s", rec.Code, rec.Body.String())
	}
	calls := ft.count()
	// Retry with the same key replays the committed stage row free.
	req2 := httptest.NewRequest("POST", base, strings.NewReader(body))
	req2.AddCookie(cookie)
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Idempotency-Key", "k-cancel")
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("retry = %d: %s", rec2.Code, rec2.Body.String())
	}
	if ft.count() != calls {
		t.Fatalf("retry dispatched a provider call: %d != %d", ft.count(), calls)
	}
}
