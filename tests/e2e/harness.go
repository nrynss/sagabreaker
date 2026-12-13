package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/atlas"
	"github.com/nrynss/sagabreaker/internal/httpapi"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

// Rates used by every harness. They are fixture rates chosen for
// this harness (10/2/30 nanos per token); charges computed from
// them are arithmetic on fixture usage, labelled as such wherever
// reported.
const (
	RateInput  = 10
	RateCached = 2
	RateOutput = 30
)

type Index struct {
	ID       string `json:"id"`
	Session  string `json:"session"`
	Revision int64  `json:"revision"`
	Through  int    `json:"through"`
	Title    string `json:"title"`
	Ready    bool   `json:"ready"`
}

// RecordedResponse is one HTTP response captured for marker
// sweeps. Headers is the complete response header map serialized
// deterministically (keys sorted, values comma-joined, one
// "Key: value" line per key), so a sweep over Body+Headers covers
// every header the handler set — Location, Set-Cookie,
// Content-Type and any others — not a hand-picked subset.
type RecordedResponse struct {
	Method   string
	Path     string
	Status   int
	Body     string
	Headers  string
	Location string
}

// serializeHeaders renders a header map deterministically: keys in
// sorted order, multiple values joined with ", ".
func serializeHeaders(header http.Header) string {
	keys := make([]string, 0, len(header))
	for k := range header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, k+": "+strings.Join(header[k], ", "))
	}
	return strings.Join(lines, "\n")
}

// Harness is a complete offline reader service: real store, real
// HTTP API (httptest, no listener), real admission/stages, and a
// FixtureProvider transport. No credentials and no network are
// involved; the provider API key is the literal string "fixture".
type Harness struct {
	DB        *store.Store
	Mux       *http.ServeMux
	API       *httpapi.QuestionAPI
	Provider  *FixtureProvider
	Admission *analysis.Admission
	Stages    *analysis.Stages
	Atlas     *atlas.Service
	Reader    *reader.Reader

	ctx    context.Context
	cancel context.CancelFunc
	cookie *http.Cookie
	Owner  string

	mu       sync.Mutex
	recorded []RecordedResponse
}

func NewHarness(root string, provider *FixtureProvider) (*Harness, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	h := &Harness{ctx: ctx, cancel: cancel, Provider: provider}
	db, err := store.Open(ctx, root)
	if err != nil {
		cancel()
		return nil, err
	}
	h.DB = db
	rates, err := store.NewRates(savant.Model, RateInput, RateCached, RateOutput)
	if err != nil {
		return nil, err
	}
	admission, err := analysis.NewAdmission(db, analysis.AdmissionConfig{
		Provider:  savant.Config{APIKey: "fixture", Transport: provider},
		Rates:     rates,
		Slots:     2,
		PerMinute: 60000,
	})
	if err != nil {
		return nil, err
	}
	h.Admission = admission
	// An external Stages/atlas service sharing the same admission
	// and store, used to seed overview/scenes stages (there is no
	// HTTP route for those background stages). Durable stage rows
	// are shared with the HTTP layer's own coordinator.
	cache, err := analysis.OpenCache(ctx, db)
	if err != nil {
		return nil, err
	}
	h.Stages = analysis.NewStages(db, admission, cache, nil)
	h.Reader = reader.New(db)
	h.Atlas = atlas.New(db, h.Stages, h.Reader)

	h.Mux = http.NewServeMux()
	api, err := httpapi.RegisterReader(h.Mux, db, admission, "")
	if err != nil {
		return nil, err
	}
	h.API = api
	return h, nil
}

func (h *Harness) Close() {
	if h.API != nil {
		h.API.Close()
	}
	if h.cancel != nil {
		h.cancel()
	}
	if h.DB != nil {
		_ = h.DB.Close()
	}
}

func (h *Harness) Context() context.Context { return h.ctx }
func (h *Harness) Cookie() *http.Cookie     { return h.cookie }

// Do performs one request through the real mux (with the harness
// cookie once issued) and records the response for marker scans.
func (h *Harness) Do(method, path, body, contentType, idempotencyKey string) *httptest.ResponseRecorder {
	var readerBody *strings.Reader
	if body != "" {
		readerBody = strings.NewReader(body)
	} else {
		readerBody = strings.NewReader("")
	}
	r := httptest.NewRequestWithContext(h.ctx, method, path, readerBody)
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	if idempotencyKey != "" {
		r.Header.Set("Idempotency-Key", idempotencyKey)
	}
	if h.cookie != nil {
		r.AddCookie(h.cookie)
	}
	w := httptest.NewRecorder()
	h.Mux.ServeHTTP(w, r)
	if cookies := w.Result().Cookies(); len(cookies) > 0 && h.cookie == nil {
		h.cookie = cookies[0]
		h.Owner = fmt.Sprintf("reader-%x", sha256.Sum256([]byte(h.cookie.Value)))
	}
	h.RecordResponse(method, path, w)
	return w
}

// RecordResponse appends one already-served response to the
// recorded list, capturing its body and its complete header map
// (serialized sorted, see RecordedResponse). Use it for responses
// served outside Do — for example a manually served SSE stream
// whose listener disconnects mid-answer — so those responses are
// swept exactly like Do-recorded ones. Call it only after serving
// has finished for that recorder; it is safe for concurrent use.
func (h *Harness) RecordResponse(method, path string, w *httptest.ResponseRecorder) {
	h.mu.Lock()
	h.recorded = append(h.recorded, RecordedResponse{
		Method: method, Path: path, Status: w.Code,
		Body: w.Body.String(), Headers: serializeHeaders(w.Header()),
		Location: w.Header().Get("Location"),
	})
	h.mu.Unlock()
}

// RecordedLen is a snapshot point: RecordedSince(n) returns every
// response recorded after the first n.
func (h *Harness) RecordedLen() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.recorded)
}

func (h *Harness) RecordedSince(n int) []RecordedResponse {
	h.mu.Lock()
	defer h.mu.Unlock()
	if n < 0 || n > len(h.recorded) {
		n = len(h.recorded)
	}
	return append([]RecordedResponse(nil), h.recorded[n:]...)
}

// CheckNoMarkers scans the given responses — body, the complete
// serialized header map (which includes Location), and the
// Location field — for any marker. It returns the first offending
// marker and the response path, never the body or headers.
func CheckNoMarkers(responses []RecordedResponse, markers []string) error {
	for _, resp := range responses {
		hay := resp.Body + "\n" + resp.Headers + "\n" + resp.Location
		for _, m := range markers {
			if m != "" && strings.Contains(hay, m) {
				return fmt.Errorf("marker %q leaked in %s %s (status %d)", m, resp.Method, resp.Path, resp.Status)
			}
		}
	}
	return nil
}

func (h *Harness) Upload(text string, through int) (Index, error) {
	path := "/works"
	if through != 0 {
		path = fmt.Sprintf("/works?through=%d", through)
	}
	w := h.Do("POST", path, text, "text/plain", "")
	if w.Code != http.StatusCreated {
		return Index{}, fmt.Errorf("upload: status %d: %s", w.Code, w.Body.String())
	}
	var idx Index
	if err := json.Unmarshal(w.Body.Bytes(), &idx); err != nil {
		return Index{}, err
	}
	return idx, nil
}

func (h *Harness) Open(workID string, through int) (Index, error) {
	path := fmt.Sprintf("/works/%s/open", workID)
	if through != 0 {
		path += fmt.Sprintf("?through=%d", through)
	}
	w := h.Do("POST", path, "", "", "")
	if w.Code != http.StatusOK {
		return Index{}, fmt.Errorf("open: status %d: %s", w.Code, w.Body.String())
	}
	var idx Index
	if err := json.Unmarshal(w.Body.Bytes(), &idx); err != nil {
		return Index{}, err
	}
	return idx, nil
}

func (h *Harness) Scope(sessionID string) (store.ReadingScope, error) {
	return h.DB.Scope(h.ctx, h.Owner, sessionID)
}

func (h *Harness) CreateAnalysis(workID string) (string, error) {
	return h.DB.CreateAnalysis(h.ctx, h.Owner, workID)
}

func (h *Harness) SeedOverview(analysisID, sessionID string) (atlas.Result, error) {
	return h.Atlas.Run(h.ctx, h.Owner, analysisID, sessionID)
}

func (h *Harness) SeedScenes(analysisID, sessionID string, lo, hi int) (atlas.ScenesResult, error) {
	return h.Atlas.RunScenes(h.ctx, h.Owner, analysisID, sessionID, atlas.ScenesRequest{RangeLo: lo, RangeHi: hi})
}

func (h *Harness) Ask(workID, sessionID string, scopeRevision int64, question, idempotencyKey string) (string, *httptest.ResponseRecorder, error) {
	body, _ := json.Marshal(map[string]any{
		"session_id": sessionID, "scope_revision": scopeRevision, "question": question,
	})
	w := h.Do("POST", "/works/"+workID+"/questions", string(body), "application/json", idempotencyKey)
	if w.Code != http.StatusAccepted {
		return "", w, fmt.Errorf("ask: status %d: %s", w.Code, w.Body.String())
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.ID == "" {
		return "", w, fmt.Errorf("ask: bad body %q: %v", w.Body.String(), err)
	}
	return out.ID, w, nil
}

func (h *Harness) Question(id string) (store.Question, error) {
	w := h.Do("GET", "/questions/"+id, "", "", "")
	if w.Code != http.StatusOK {
		return store.Question{}, fmt.Errorf("question snapshot: status %d: %s", w.Code, w.Body.String())
	}
	var q store.Question
	if err := json.Unmarshal(w.Body.Bytes(), &q); err != nil {
		return store.Question{}, err
	}
	return q, nil
}

func (h *Harness) WaitQuestion(id, state string) (store.Question, error) {
	deadline := time.Now().Add(30 * time.Second)
	for {
		q, err := h.Question(id)
		if err != nil {
			return q, err
		}
		if q.State == state {
			return q, nil
		}
		if time.Now().After(deadline) {
			return q, fmt.Errorf("question stuck in state %q, want %q", q.State, state)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// Events performs a GET on the question event stream and returns
// the recorder (recorded through Do like every other response).
// For a terminal question this returns promptly; for a running
// question the caller should serve it manually with a cancellable
// context and record it with RecordResponse (see the Bell flow
// test), or use a blocking provider.
func (h *Harness) Events(id string) *httptest.ResponseRecorder {
	return h.Do("GET", "/questions/"+id+"/events", "", "", "")
}

// AllCharges enumerates every settled/pending charge reachable
// from the given analyses' stage calls plus the given question
// refs. It is the benchmark's cost source: sums come from the
// charges table (store.Charge), never from recomputation.
func (h *Harness) AllCharges(analysisIDs []string, questionRefs []string) (map[string]store.Charge, error) {
	out := map[string]store.Charge{}
	add := func(ref string) error {
		if ref == "" {
			return nil
		}
		if _, dup := out[ref]; dup {
			return nil
		}
		c, err := h.DB.Charge(h.ctx, ref)
		if err != nil {
			return fmt.Errorf("charge %s: %w", ref, err)
		}
		out[ref] = c
		return nil
	}
	for _, ref := range questionRefs {
		if err := add(ref); err != nil {
			return nil, err
		}
	}
	for _, analysisID := range analysisIDs {
		jobs, err := h.DB.StageJobs(h.ctx, h.Owner, analysisID, -1)
		if err != nil {
			continue
		}
		for _, job := range jobs {
			calls, err := h.DB.CallsForJob(h.ctx, h.Owner, job.ID)
			if err != nil {
				continue
			}
			for _, call := range calls {
				if err := add(call.ID); err != nil {
					return nil, err
				}
			}
		}
	}
	return out, nil
}

// SumCharges totals actual settled cost (nanodollars) and usage
// over a charge set. Pending charges (Actual nil) contribute their
// tokens only if usage was recorded; settled fixture calls always
// have both.
func SumCharges(charges map[string]store.Charge) (costNanos int64, input, cached, output, reasoning int64, pending int) {
	for _, c := range charges {
		if c.Actual != nil {
			costNanos += int64(*c.Actual)
		} else {
			pending++
		}
		if c.Usage != nil {
			input += c.Usage.Input
			cached += c.Usage.CachedInput
			output += c.Usage.Output
			reasoning += c.Usage.Reasoning
		}
	}
	return
}
