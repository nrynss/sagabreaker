package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/atlas"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
	"github.com/nrynss/sagabreaker/prompts"
)

// provisionPath is the T8.2 provisioning route for one session.
func (f *atlasFixture) provisionPath(workID, sessionID string) string {
	return fmt.Sprintf("/works/%s/sessions/%s/analyses", workID, sessionID)
}

func (f *atlasFixture) provision(t *testing.T, cookie *http.Cookie, workID, sessionID, body string, status int) provisionResponse {
	t.Helper()
	w := f.req(t, cookie, "POST", f.provisionPath(workID, sessionID), body, status, nil)
	return read[provisionResponse](t, w)
}

// rawProvision is goroutine-safe (no t.FailNow).
func (f *atlasFixture) rawProvision(cookie *http.Cookie, workID, sessionID, body string) (int, provisionResponse) {
	req := httptest.NewRequest("POST", f.provisionPath(workID, sessionID), strings.NewReader(body))
	req.RemoteAddr = testRemoteAddr(cookie)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, req)
	var out provisionResponse
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// openPublicAs opens a public work as a fresh reader (new cookie when
// cookie is nil is handled by the caller passing the returned one).
func (f *atlasFixture) openWork(t *testing.T, cookie *http.Cookie, workID string) (index, *http.Cookie) {
	t.Helper()
	w := f.req(t, cookie, "POST", "/works/"+workID+"/open", "", 200, nil)
	book := read[index](t, w)
	cookies := w.Result().Cookies()
	if len(cookies) == 0 {
		if cookie == nil {
			t.Fatal("open issued no reader cookie")
		}
		return book, cookie
	}
	return book, cookies[0]
}

func (f *atlasFixture) makePublic(t *testing.T) string {
	t.Helper()
	ctx := t.Context()
	work, err := f.db.CreatePublicEdition(ctx, "publisher", "Public tale", []byte(atlasSource))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.IndexWork(ctx, "publisher", work.ID); err != nil {
		t.Fatal(err)
	}
	return work.ID
}

func (f *atlasFixture) boundAnalysisCount(t *testing.T, owner, sessionID, workID string) int {
	t.Helper()
	var n int
	err := f.db.DB().Reader().QueryRowContext(t.Context(),
		`SELECT count(*) FROM analyses WHERE owner=? AND session_id=? AND work_id=?`,
		owner, sessionID, workID).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// waitOverview polls the stored atlas until its overview commits (or
// the deadline passes). Reads are the zero-inference surface, so this
// also proves polling costs no provider calls.
func (f *atlasFixture) waitOverview(t *testing.T, cookie *http.Cookie, workID, sessionID, analysisID string) atlasOverview {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		w := f.req(t, cookie, "GET", fmt.Sprintf("/works/%s/sessions/%s/atlas?analysis_id=%s", workID, sessionID, analysisID), "", 200, nil)
		out := read[atlasOverview](t, w)
		if out.Overview != nil {
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("overview never committed; stages=%+v", out.Stages)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// T8.2 (1): two independent cookies provision the same public work —
// repeat and concurrent calls converge on one analysis per session,
// distinct across sessions; foreign/cross-work/private attempts 404.
func TestProvisionIdempotentPerSession(t *testing.T) {
	f := setupAtlas(t)
	publicID := f.makePublic(t)

	book1, cookie1 := f.openWork(t, nil, publicID)
	owner1 := ownerOfForTest(cookie1)
	first := f.provision(t, cookie1, publicID, book1.Session, `{"start":false}`, 201)
	if !first.Created || first.Extraction != "not_requested" || first.WorkID != publicID || first.SessionID != book1.Session {
		t.Fatalf("first provision = %+v", first)
	}
	// Repeat: same row, no new provider call (start=false never pays).
	calls := f.ft.count()
	again := f.provision(t, cookie1, publicID, book1.Session, `{}`, 200)
	if again.Created || again.AnalysisID != first.AnalysisID {
		t.Fatalf("repeat provision = %+v, want same analysis", again)
	}
	// Empty body is also a valid no-start provision.
	empty := f.provision(t, cookie1, publicID, book1.Session, "", 200)
	if empty.AnalysisID != first.AnalysisID {
		t.Fatalf("empty-body provision = %+v", empty)
	}
	if f.ft.count() != calls {
		t.Fatal("provision without start dispatched a provider call")
	}

	// Concurrent calls for one session converge on the one row.
	type result struct {
		code int
		id   string
	}
	results := make(chan result, 4)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, out := f.rawProvision(cookie1, publicID, book1.Session, `{"start":false}`)
			results <- result{code, out.AnalysisID}
		}()
	}
	wg.Wait()
	close(results)
	for r := range results {
		if r.code != 200 || r.id != first.AnalysisID {
			t.Fatalf("concurrent provision = %+v, want the bound analysis", r)
		}
	}
	if n := f.boundAnalysisCount(t, owner1, book1.Session, publicID); n != 1 {
		t.Fatalf("bound analysis rows for session 1 = %d, want 1", n)
	}

	// A second cookie (second reader) gets its own analysis.
	book2, cookie2 := f.openWork(t, nil, publicID)
	owner2 := ownerOfForTest(cookie2)
	second := f.provision(t, cookie2, publicID, book2.Session, `{"start":false}`, 201)
	if second.AnalysisID == first.AnalysisID {
		t.Fatal("distinct sessions must not share an analysis")
	}
	if n := f.boundAnalysisCount(t, owner2, book2.Session, publicID); n != 1 {
		t.Fatalf("bound analysis rows for session 2 = %d, want 1", n)
	}
	// Neither reader can read the other's analysis.
	f.req(t, cookie2, "GET", fmt.Sprintf("/works/%s/sessions/%s/atlas?analysis_id=%s", publicID, book1.Session, first.AnalysisID), "", 404, nil)

	// Private work of reader 1: reader 2 cannot even open it, and a
	// provision naming reader 1's private work under reader 2's
	// session, under a mismatched work segment, or with a foreign
	// session is the same indistinguishable 404.
	f.req(t, cookie2, "POST", "/works/"+f.workID+"/open", "", 404, nil)
	f.req(t, cookie2, "POST", f.provisionPath(f.workID, book2.Session), `{}`, 404, nil)
	// Malformed bodies are rejected before any scope work (asserted
	// on reader 2's gate bucket; reader 1 is at its burst edge).
	f.req(t, cookie2, "POST", f.provisionPath(publicID, book2.Session), `{"through":0}`, 400, nil)
	f.req(t, cookie2, "POST", f.provisionPath(f.workID, "no-such-session"), `{}`, 404, nil)
	// Unknown body fields are rejected, never consulted.
	f.req(t, cookie2, "POST", f.provisionPath(publicID, book2.Session), `{"start":false,"bogus":1}`, 400, nil)
	if f.ft.count() != calls {
		t.Fatal("rejected provisions dispatched provider calls")
	}
}

// T8.2 (2): a stored (precomputed) public atlas opens in a fresh
// reader session with zero inference, and reload returns the same
// analysis. The fresh analysis re-derives the whole-work overview
// from the shared public stage cache — one provider call total, made
// by the publisher's precompute, none by the reader.
func TestProvisionStoredPublicAtlasZeroInference(t *testing.T) {
	f := setupAtlas(t)
	publicID := f.makePublic(t)
	ctx := t.Context()

	// Publisher precomputes the public edition (the corpus path),
	// under the publisher's own session and analysis.
	pubSession, err := f.db.CreateSession(ctx, "publisher", publicID)
	if err != nil {
		t.Fatal(err)
	}
	pubAnalysis, err := f.db.CreateAnalysis(ctx, "publisher", publicID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.api.atlas.atlas.Run(ctx, "publisher", pubAnalysis, pubSession); err != nil {
		t.Fatal(err)
	}
	baseline := f.ft.count()

	// Fresh reader: open, provision with start, read the atlas.
	book, cookie := f.openWork(t, nil, publicID)
	prov := f.provision(t, cookie, publicID, book.Session, `{"start":true}`, 201)
	if prov.Extraction != "started" && prov.Extraction != "committed" {
		t.Fatalf("provision start = %+v", prov)
	}
	out := f.waitOverview(t, cookie, publicID, book.Session, prov.AnalysisID)
	if len(out.Overview.Characters) != 4 {
		t.Fatalf("stored atlas characters = %+v, want the precomputed cast", out.Overview.Characters)
	}
	if delta := f.ft.count() - baseline; delta != 0 {
		t.Fatalf("fresh reader spent %d provider calls opening a stored atlas, want 0", delta)
	}

	// Reload: same session re-provisions to the same analysis, the
	// overview reports committed (no redispatch), reads stay free.
	again := f.provision(t, cookie, publicID, book.Session, `{"start":true}`, 200)
	if again.AnalysisID != prov.AnalysisID || again.Created || again.Extraction != "committed" {
		t.Fatalf("reload provision = %+v", again)
	}
	f.waitOverview(t, cookie, publicID, book.Session, prov.AnalysisID)
	if f.ft.count() != baseline {
		t.Fatalf("reload dispatched provider calls: %d != %d", f.ft.count(), baseline)
	}
}

// T8.2 (3): a blocked background extraction (provider blocked
// mid-overview) does not starve an interactive question; after
// unblocking, the extraction commits and the atlas reads back.
func TestProvisionBlockedExtractionQuestionCompletes(t *testing.T) {
	f := setupAtlas(t)
	f.ft.streamAnswer = "Mina opened the ferry office"
	f.ft.streamQuote = "Mina opened the ferry office"
	blocker := &detailBlocker{entered: make(chan struct{}), release: make(chan struct{})}
	f.ft.setBlockOverview(blocker)
	baseline := f.ft.count()

	prov := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":true}`, 201)
	if prov.Extraction != "started" {
		t.Fatalf("provision start = %+v", prov)
	}
	select {
	case <-blocker.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("overview extraction never reached the provider")
	}
	// A concurrent start coalesces onto the in-flight dispatch.
	twin := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":true}`, 200)
	if twin.AnalysisID != prov.AnalysisID || twin.Extraction != "running" {
		t.Fatalf("twin start = %+v, want running on the same analysis", twin)
	}

	// Interactive question completes while extraction is blocked.
	qbody := fmt.Sprintf(`{"session_id":%q,"scope_revision":1,"question":"What did Mina open?"}`, f.sessionID)
	w := f.req(t, f.cookie, "POST", "/works/"+f.workID+"/questions", qbody, 202,
		map[string]string{"Idempotency-Key": "blocked-extraction-q"})
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("question create = %d %s", w.Code, w.Body.String())
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		w = f.req(t, f.cookie, "GET", "/questions/"+created.ID, "", 200, nil)
		q := read[store.Question](t, w)
		if q.State == "complete" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("question stuck at %q while extraction blocked", q.State)
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Unblock: extraction commits and the atlas is readable.
	close(blocker.release)
	out := f.waitOverview(t, f.cookie, f.workID, f.sessionID, prov.AnalysisID)
	if stagesByName(out.Stages)["overview"].Status != store.StageCommitted {
		t.Fatalf("overview stage after unblock = %+v", out.Stages)
	}
	if delta := f.ft.count() - baseline; delta != 2 {
		t.Fatalf("provider calls = %d, want 1 extraction + 1 question", delta)
	}
	f.ft.setBlockOverview(nil)
}

// T8.2 (4)+(5): a private work provisions and extracts only for its
// owner; an analysis created whole-work still reads restricted after
// the session narrows (limit-keyed casts, never filtered wholes).
func TestProvisionPrivateOwnerAndNarrowedLimit(t *testing.T) {
	f := setupAtlas(t)
	baseline := f.ft.count()

	// Owner provisions + starts on the private upload.
	prov := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":true}`, 201)
	out := f.waitOverview(t, f.cookie, f.workID, f.sessionID, prov.AnalysisID)
	if len(out.Overview.Characters) != 4 {
		t.Fatalf("whole-work cast = %+v", out.Overview.Characters)
	}
	if delta := f.ft.count() - baseline; delta != 1 {
		t.Fatalf("private extraction calls = %d, want 1", delta)
	}

	// Narrow the same session through chapter 2 and re-provision:
	// same bound analysis, then a restricted start derives the
	// restricted cast (through=2 cache key) — the late identity
	// never appears.
	f.req(t, f.cookie, "POST", fmt.Sprintf("/works/%s/sessions/%s/limit", f.workID, f.sessionID),
		`{"through":2,"revision":1}`, 200, nil)
	again := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":true}`, 200)
	if again.AnalysisID != prov.AnalysisID || again.Created {
		t.Fatalf("narrowed re-provision = %+v, want the same bound analysis", again)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		w := f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"?analysis_id="+prov.AnalysisID, "", 200, nil)
		got := read[atlasOverview](t, w)
		if got.Overview != nil {
			out = got
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restricted overview never committed; stages=%+v", got.Stages)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if out.ThroughChapter != 2 {
		t.Fatalf("through = %d, want the session's 2", out.ThroughChapter)
	}
	for _, c := range out.Overview.Characters {
		if c.Name == "Lúcia Vale" {
			t.Fatalf("restricted cast leaked the late identity: %+v", out.Overview.Characters)
		}
	}
	charByName(t, *out.Overview, "Wren")
	// A stranger can neither open nor provision this private work.
	f.req(t, nil, "POST", "/works/"+f.workID+"/open", "", 404, nil)
}

// seedOverviewResidue plants a durable, uncommitted overview stage
// row for the target analysis — exactly the residue a crash between
// SetStageValidated and publish (or a Close mid-flight) leaves
// behind: correct cache key, validated published projection, status
// validated (or uncertain when uncertain=true), revision 0, and no
// live dispatch. The projection is harvested from a donor analysis's
// real committed run (published bytes re-derive per-analysis in
// Stages' maker recovery), so the row reconciles with zero provider
// calls when redispatched.
func (f *atlasFixture) seedOverviewResidue(t *testing.T, analysisID string, uncertain bool) {
	t.Helper()
	ctx := t.Context()
	donor, err := f.db.CreateAnalysis(ctx, f.owner, f.workID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.api.atlas.atlas.Run(ctx, f.owner, donor, f.sessionID); err != nil {
		t.Fatal(err)
	}
	projection, _, err := f.db.StageProjection(ctx, f.owner, donor, atlas.StageName, 0)
	if err != nil {
		t.Fatal(err)
	}
	view, err := f.api.atlas.reader.Open(ctx, f.owner, f.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	prompt, err := view.Prompt(nil)
	if err != nil {
		t.Fatal(err)
	}
	scope := view.Scope()
	work, err := f.db.Work(ctx, f.owner, scope.WorkID)
	if err != nil {
		t.Fatal(err)
	}
	// The session is whole-work in these tests, so the effective
	// limit is 0 and the resolved range is the whole document.
	parts := analysis.StageKeyParts{
		OwnerScope:    analysis.OwnerScopeFor(work.Public, f.owner, 0),
		WorkID:        scope.WorkID,
		EditionHash:   scope.EditionHash,
		SourceHash:    analysis.SourceHashOf(prompt.Source),
		Model:         savant.Model,
		Stage:         atlas.StageName,
		StageVersion:  atlas.StageVersion,
		PromptVersion: prompts.OverviewVersion,
		SchemaName:    atlas.SchemaName,
		SchemaHash:    analysis.SchemaHashOf(atlas.OverviewSchema()),
		RangeLo:       1,
		RangeHi:       view.Through(),
		RegistryHash:  analysis.RegistryHashOf(nil),
		Through:       0,
	}
	key, err := analysis.StageCacheKey(parts)
	if err != nil {
		t.Fatal(err)
	}
	row, err := f.db.CreateStageJob(ctx, f.owner, store.StageJobInput{
		AnalysisID: analysisID, Stage: atlas.StageName, CacheKey: key,
		ScopeKey: scope.CacheKey(), SessionID: scope.ID, OwnerScope: parts.OwnerScope,
		StageVersion: atlas.StageVersion, PromptVersion: prompts.OverviewVersion,
		SchemaName: atlas.SchemaName, SchemaHash: parts.SchemaHash,
		Model: savant.Model, RangeLo: 1, RangeHi: view.Through(),
		RegistryHash: parts.RegistryHash, Through: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.SetStageValidated(ctx, f.owner, row.ID, projection); err != nil {
		t.Fatal(err)
	}
	if uncertain {
		if err := f.db.MarkStageUncertain(ctx, f.owner, row.ID, "seeded residue"); err != nil {
			t.Fatal(err)
		}
	}
}

// BLOCKER regression: a validated residue row with no live dispatch
// must not wedge kickOverview on "running" — start:true redispatches,
// Stages.Run replays the validated projection and commits at Δ0
// provider calls, and the next start reports committed.
func TestProvisionValidatedResidueRedispatches(t *testing.T) {
	f := setupAtlas(t)
	prov := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":false}`, 201)
	f.seedOverviewResidue(t, prov.AnalysisID, false)
	// The residue reads validated (in flight on paper, dead in fact).
	scope, err := f.db.Scope(t.Context(), f.owner, f.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := f.api.atlas.detail.StageStatuses(t.Context(), f.owner, prov.AnalysisID, scope)
	if err != nil {
		t.Fatal(err)
	}
	if got := stagesByName(statuses)["overview"].Status; got != store.StageValidated {
		t.Fatalf("seeded overview stage = %q, want validated residue", got)
	}

	baseline := f.ft.count()
	started := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":true}`, 200)
	if started.Extraction != "started" {
		t.Fatalf("residue start = %+v, want a dispatch (started), not a wedged running", started)
	}
	out := f.waitOverview(t, f.cookie, f.workID, f.sessionID, prov.AnalysisID)
	if len(out.Overview.Characters) != 4 {
		t.Fatalf("reconciled cast = %+v", out.Overview.Characters)
	}
	if delta := f.ft.count() - baseline; delta != 0 {
		t.Fatalf("validated replay spent %d provider calls, want 0", delta)
	}
	again := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":true}`, 200)
	if again.Extraction != "committed" {
		t.Fatalf("post-commit start = %+v, want committed", again)
	}
}

// Uncertain residue: start reports "uncertain" and dispatches
// nothing — an unconfirmed attempt is never replayed by provisioning.
func TestProvisionUncertainResidueNoDispatch(t *testing.T) {
	f := setupAtlas(t)
	prov := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":false}`, 201)
	f.seedOverviewResidue(t, prov.AnalysisID, true)
	baseline := f.ft.count()

	out := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":true}`, 200)
	if out.Extraction != "uncertain" {
		t.Fatalf("uncertain start = %+v, want extraction uncertain with no dispatch", out)
	}
	// Give any (incorrect) dispatch a chance to spend, then verify.
	time.Sleep(150 * time.Millisecond)
	if f.ft.count() != baseline {
		t.Fatalf("uncertain start dispatched provider calls: %d -> %d", baseline, f.ft.count())
	}
	w := f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"?analysis_id="+prov.AnalysisID, "", 200, nil)
	overview := read[atlasOverview](t, w)
	if overview.Overview != nil {
		t.Fatalf("uncertain stage must not publish: %+v", overview.Overview)
	}
	if got := stagesByName(overview.Stages)["overview"].Status; got != store.StageUncertain {
		t.Fatalf("overview stage = %q, want uncertain", got)
	}
}

// Post-close: start:true gets the 503 disabled receipt even for an
// existing analysis, while start:false still replays the row.
func TestProvisionPostCloseStartDisabled(t *testing.T) {
	f := setupAtlas(t)
	prov := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":false}`, 201)

	f.api.atlas.Close()

	code, out := f.rawProvision(f.cookie, f.workID, f.sessionID, `{"start":true}`)
	if code != http.StatusServiceUnavailable || out.Extraction != "disabled" || out.AnalysisID != prov.AnalysisID {
		t.Fatalf("post-close start = %d %+v, want 503 disabled receipt for the same analysis", code, out)
	}
	code, out = f.rawProvision(f.cookie, f.workID, f.sessionID, `{"start":false}`)
	if code != http.StatusOK || out.AnalysisID != prov.AnalysisID || out.Created {
		t.Fatalf("post-close replay = %d %+v, want 200 existing receipt", code, out)
	}
}

// Committed-before-disabled (round 3): an already-committed
// overview reports 200 "committed" on start:true even after Close —
// only uncommitted starts funnel to the 503 disabled receipt.
func TestProvisionCommittedBeforeClose(t *testing.T) {
	f := setupAtlas(t)
	prov := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":true}`, 201)
	f.waitOverview(t, f.cookie, f.workID, f.sessionID, prov.AnalysisID)
	baseline := f.ft.count()

	f.api.atlas.Close()

	code, out := f.rawProvision(f.cookie, f.workID, f.sessionID, `{"start":true}`)
	if code != http.StatusOK || out.Extraction != "committed" || out.AnalysisID != prov.AnalysisID || out.Created {
		t.Fatalf("post-close committed start = %d %+v, want 200 committed receipt", code, out)
	}
	code, out = f.rawProvision(f.cookie, f.workID, f.sessionID, `{"start":false}`)
	if code != http.StatusOK || out.AnalysisID != prov.AnalysisID {
		t.Fatalf("post-close replay = %d %+v, want 200 receipt", code, out)
	}
	if f.ft.count() != baseline {
		t.Fatalf("post-close committed start spent provider calls: %d -> %d", baseline, f.ft.count())
	}
}

// Committed-before-disabled with no admission configured at all: a
// committed overview still reports 200 "committed", while a fresh
// uncommitted analysis on the same service still gets 503 disabled.
func TestProvisionCommittedBeforeDisabled(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	mux := http.NewServeMux()
	api, err := RegisterReader(mux, db, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)

	w := send(t, mux, nil, "POST", "/works", "text/plain", atlasSource, 201)
	book := read[index](t, w)
	cookie := w.Result().Cookies()[0]
	owner := ownerOfForTest(cookie)

	post := func(sessionID, body string, want int) provisionResponse {
		t.Helper()
		req := httptest.NewRequest("POST", "/works/"+book.ID+"/sessions/"+sessionID+"/analyses", strings.NewReader(body))
		req.RemoteAddr = testRemoteAddr(cookie)
		req.AddCookie(cookie)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("POST analyses %s: got %d, want %d: %s", body, rec.Code, want, rec.Body.String())
		}
		var out provisionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode provision response: %v (%s)", err, rec.Body.String())
		}
		return out
	}

	prov := post(book.Session, `{"start":false}`, 201)
	// Seed a committed overview stage row directly (no admission
	// exists in this fixture to run a real extraction).
	scope, err := db.Scope(ctx, owner, book.Session)
	if err != nil {
		t.Fatal(err)
	}
	row, err := db.CreateStageJob(ctx, owner, store.StageJobInput{
		AnalysisID: prov.AnalysisID, Stage: "overview", CacheKey: "seeded-committed-overview",
		ScopeKey: scope.CacheKey(), SessionID: scope.ID, OwnerScope: owner,
		StageVersion: "v2", PromptVersion: "p1", SchemaName: "overview", SchemaHash: "h",
		Model: savant.Model, RangeLo: 1, RangeHi: 3, RegistryHash: "r", Through: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := db.Snapshot(ctx, owner, prov.AnalysisID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CommitStageScoped(ctx, owner, row.ID, snap.Revision, scope,
		[]byte(`{"through_chapter":0,"characters":[],"beats":[],"threads":[]}`)); err != nil {
		t.Fatal(err)
	}

	committed := post(book.Session, `{"start":true}`, 200)
	if committed.Extraction != "committed" || committed.AnalysisID != prov.AnalysisID {
		t.Fatalf("disabled-mode committed start = %+v, want 200 committed (not 503)", committed)
	}

	// A fresh session's uncommitted analysis still funnels to 503.
	book2 := read[index](t, send(t, mux, cookie, "POST", "/works/"+book.ID+"/open", "", "", 200))
	disabled := post(book2.Session, `{"start":true}`, 503)
	if disabled.Extraction != "disabled" || disabled.AnalysisID == prov.AnalysisID {
		t.Fatalf("disabled-mode uncommitted start = %+v, want 503 disabled on its own analysis", disabled)
	}
}

// Gate limiter: spamming start:true against a failed stage is
// rate-limited (429) instead of repaying an attempt per POST.
func TestProvisionStartGateLimitsSpam(t *testing.T) {
	f := setupAtlas(t)
	f.ft.setHandler(func(body []byte) string {
		if bytes.Contains(body, []byte("Extract a bounded overview")) {
			return `{"characters":[],"beats":[],"threads":[]}`
		}
		return atlasFixtureHandler(body)
	})
	defer f.ft.setHandler(nil)
	prov := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":false}`, 201)
	baseline := f.ft.count()

	codes := make([]int, 0, 12)
	for range 12 {
		code, out := f.rawProvision(f.cookie, f.workID, f.sessionID, `{"start":true}`)
		if out.AnalysisID != "" && out.AnalysisID != prov.AnalysisID {
			t.Fatalf("spam provision returned a foreign analysis: %+v", out)
		}
		codes = append(codes, code)
		// Let each failed dispatch settle so the next start is a
		// genuine redispatch attempt, not an inflight coalesce.
		time.Sleep(20 * time.Millisecond)
	}
	limited := 0
	for _, code := range codes {
		if code == http.StatusTooManyRequests {
			limited++
		} else if code != http.StatusOK && code != http.StatusAccepted {
			t.Fatalf("spam codes = %v, want 200s then 429s", codes)
		}
	}
	if limited == 0 {
		t.Fatalf("spam start:true was never rate-limited: codes=%v", codes)
	}
	// Provider spend stays bounded by the burst, not the spam count:
	// wait until in-flight failures settle (count stable), then check.
	deadline := time.Now().Add(5 * time.Second)
	last, stable := -1, 0
	for {
		calls := f.ft.count()
		if calls == last {
			stable++
			if stable >= 4 {
				break
			}
		} else {
			last, stable = calls, 0
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if delta := f.ft.count() - baseline; delta > 9 {
		t.Fatalf("spam spent %d provider calls, want at most the gate burst", delta)
	}
}

// Provisioning with extraction disabled (no admission configured):
// the row is still created, start answers 503 disabled with the
// receipt, and reads stay partial with zero inference.
func TestProvisionExtractionDisabled(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	mux := http.NewServeMux()
	api, err := RegisterReader(mux, db, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)

	w := send(t, mux, nil, "POST", "/works", "text/plain", atlasSource, 201)
	book := read[index](t, w)
	cookie := w.Result().Cookies()[0]
	path := "/works/" + book.ID + "/sessions/" + book.Session + "/analyses"

	post := func(body string, want int) provisionResponse {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.AddCookie(cookie)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("POST analyses %s: got %d, want %d: %s", body, rec.Code, want, rec.Body.String())
		}
		var out provisionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode provision response: %v (%s)", err, rec.Body.String())
		}
		return out
	}

	first := post(`{"start":false}`, 201)
	if !first.Created || first.Extraction != "not_requested" {
		t.Fatalf("disabled-mode provision = %+v", first)
	}
	disabled := post(`{"start":true}`, 503)
	if disabled.AnalysisID != first.AnalysisID || disabled.Extraction != "disabled" {
		t.Fatalf("disabled start must still return the bound analysis: %+v", disabled)
	}
	// Reads remain available and partial.
	req := httptest.NewRequest("GET", "/works/"+book.ID+"/sessions/"+book.Session+"/atlas?analysis_id="+first.AnalysisID, nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("atlas read after disabled start = %d %s", rec.Code, rec.Body.String())
	}
	var out atlasOverview
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Overview != nil || !out.Partial {
		t.Fatalf("partial overview = %+v (%v)", out, err)
	}
	// A repeated start=false returns the same row at 200.
	again := post(`{}`, 200)
	if again.AnalysisID != first.AnalysisID || again.Created {
		t.Fatalf("repeat provision = %+v", again)
	}
}
