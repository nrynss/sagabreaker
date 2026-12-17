package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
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

// waitStages polls the stored atlas until every named stage reaches a terminal state.
func (f *atlasFixture) waitStages(t *testing.T, cookie *http.Cookie, workID, sessionID, analysisID string, stages ...string) atlasOverview {
	t.Helper()
	// Generous: a long text's continuity grounding takes tens of seconds
	// under the race detector.
	deadline := time.Now().Add(2 * time.Minute)
	for {
		w := f.req(t, cookie, "GET", fmt.Sprintf("/works/%s/sessions/%s/atlas?analysis_id=%s", workID, sessionID, analysisID), "", 200, nil)
		out := read[atlasOverview](t, w)
		by := stagesByName(out.Stages)
		done := true
		for _, name := range stages {
			st, ok := by[name]
			if !ok || (st.Status != store.StageCommitted && st.Status != store.StageFailed && st.Status != store.StageUncertain) {
				done = false
				break
			}
		}
		if done {
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("stages %v never finished; stages=%+v", stages, out.Stages)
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
	if _, err := f.api.atlas.atlas.RunScenes(ctx, "publisher", pubAnalysis, pubSession, atlas.ScenesRequest{RangeLo: 1, RangeHi: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.api.atlas.atlas.RunDetail(ctx, "publisher", pubAnalysis, pubSession, atlas.DetailRequest{RangeLo: 1, RangeHi: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.api.atlas.atlas.RunContinuity(ctx, "publisher", pubAnalysis, pubSession, atlas.ContinuityRequest{RangeLo: 1, RangeHi: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.api.atlas.atlas.RunIllustrations(ctx, "publisher", pubAnalysis, pubSession, atlas.IllustrationsRequest{RangeLo: 1, RangeHi: 3}); err != nil {
		t.Fatal(err)
	}
	baseline := f.ft.count()

	// Fresh reader: open, provision with start, read the atlas.
	book, cookie := f.openWork(t, nil, publicID)
	prov := f.provision(t, cookie, publicID, book.Session, `{"start":true}`, 201)
	if prov.Extraction != "started" && prov.Extraction != "committed" {
		t.Fatalf("provision start = %+v", prov)
	}
	out := f.waitStages(t, cookie, publicID, book.Session, prov.AnalysisID, "overview", "illustrations", "beats", "continuity")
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
	f.waitStages(t, cookie, publicID, book.Session, prov.AnalysisID, "overview", "illustrations", "beats", "continuity")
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

	// Unblock: extraction commits (overview, beats, continuity) and the atlas is readable.
	close(blocker.release)
	out := f.waitStages(t, f.cookie, f.workID, f.sessionID, prov.AnalysisID, "overview", "beats", "continuity")
	if stagesByName(out.Stages)["overview"].Status != store.StageCommitted {
		t.Fatalf("overview stage after unblock = %+v", out.Stages)
	}
	if delta := f.ft.count() - baseline; delta != 6 {
		t.Fatalf("provider calls = %d, want 1 overview + 1 illustrations + 1 scenes + 1 beats + 1 continuity + 1 question", delta)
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
	out := f.waitStages(t, f.cookie, f.workID, f.sessionID, prov.AnalysisID, "overview", "beats", "continuity")
	if len(out.Overview.Characters) != 4 {
		t.Fatalf("whole-work cast = %+v", out.Overview.Characters)
	}
	if delta := f.ft.count() - baseline; delta != 5 {
		t.Fatalf("private extraction calls = %d, want 5 (overview, illustrations, scenes, beats, continuity)", delta)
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
	out := f.waitStages(t, f.cookie, f.workID, f.sessionID, prov.AnalysisID, "overview", "beats", "continuity")
	if len(out.Overview.Characters) != 4 {
		t.Fatalf("reconciled cast = %+v", out.Overview.Characters)
	}
	if delta := f.ft.count() - baseline; delta != 4 {
		t.Fatalf("validated overview replay + extra stages spent %d provider calls, want 4 (illustrations + scenes + beats + continuity only)", delta)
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
	f.waitStages(t, f.cookie, f.workID, f.sessionID, prov.AnalysisID, "overview", "beats", "continuity")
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

// TestProvisionGateSplitsStartFromBrowsing (T9.4): on a
// passcode-configured deployment, start:false provisioning is open
// to anonymous browsing (rate-limited only), while start:true — the
// branch that can dispatch paid extraction — requires the passcode
// or a signed-in account. The limiter still applies on both branches.
func TestProvisionGateSplitsStartFromBrowsing(t *testing.T) {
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
	fr := &fakeResend{}
	srv := httptest.NewServer(http.HandlerFunc(fr.handler))
	t.Cleanup(srv.Close)
	mux := http.NewServeMux()
	api, err := RegisterReaderWithAuth(mux, db, admission, "gate-pass", &EmailConfig{
		APIKey: "re_test_secret", From: "Sagabreaker <sign-in@send.nryn.dev>", APIBase: srv.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)

	w := send(t, mux, nil, "POST", "/works", "text/plain", atlasSource, 201)
	book := read[index](t, w)
	cookie := w.Result().Cookies()[0]
	path := "/works/" + book.ID + "/sessions/" + book.Session + "/analyses"

	post := func(remote, body string, headers map[string]string, cookies ...*http.Cookie) (int, []byte) {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.RemoteAddr = remote
		for _, c := range cookies {
			req.AddCookie(c)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code, rec.Body.Bytes()
	}

	// Anonymous browsing: no passcode, no account — 201 then 200.
	code, body := post("203.0.113.1:1234", `{"start":false}`, nil, cookie)
	if code != http.StatusCreated {
		t.Fatalf("anon start:false: got %d %s", code, body)
	}
	var browsing provisionResponse
	if err := json.Unmarshal(body, &browsing); err != nil || browsing.Extraction != "not_requested" {
		t.Fatalf("anon start:false receipt = %+v (%v)", browsing, err)
	}
	code, body = post("203.0.113.1:1234", `{}`, nil, cookie)
	if code != http.StatusOK {
		t.Fatalf("anon empty-body provision: got %d %s", code, body)
	}

	// Final authorization policy (T9.4): a PUBLIC work needs no
	// passcode and no account even for start:true. A public edition
	// opens a brand-new anonymous session per reader.
	pub, err := db.CreatePublicEdition(ctx, "publisher", "Public tale", []byte(atlasSource))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.IndexWork(ctx, "publisher", pub.ID); err != nil {
		t.Fatal(err)
	}
	w2 := send(t, mux, nil, "POST", "/works/"+pub.ID+"/open", "", "", 200)
	freshBook := read[index](t, w2)
	freshCookie := w2.Result().Cookies()[0]
	freshPath := "/works/" + pub.ID + "/sessions/" + freshBook.Session + "/analyses"
	req := httptest.NewRequest("POST", freshPath, strings.NewReader(`{"start":true}`))
	req.RemoteAddr = "203.0.113.2:1234"
	req.AddCookie(freshCookie)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("anon public start:true: got %d %s, want 201 (public works are ungated)", rec.Code, rec.Body.String())
	}
	var started provisionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil ||
		(started.Extraction != "started" && started.Extraction != "committed") {
		t.Fatalf("anon public start receipt = %+v (%v)", started, err)
	}

	// A PRIVATE work by a non-owner anonymous reader still needs
	// the passcode: 403 passcode_required in the gate's envelope.
	// (freshCookie belongs to a different anonymous owner than the
	// uploaded book's.)
	req = httptest.NewRequest("POST", path, strings.NewReader(`{"start":true}`))
	req.RemoteAddr = "203.0.113.2:1234"
	req.AddCookie(freshCookie)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-owner private start:true: got %d %s, want 403", rec.Code, rec.Body.String())
	}
	var refusal struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil || refusal.Error.Code != "passcode_required" {
		t.Fatalf("non-owner private refusal = %s, want passcode_required envelope", rec.Body.String())
	}

	// The work's own anonymous owner needs no passcode either.
	code, body = post("203.0.113.3:1234", `{"start":true}`, nil, cookie)
	if code == http.StatusForbidden {
		t.Fatalf("owner private start:true refused: %s", body)
	}
	if code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("owner private start:true: got %d %s", code, body)
	}

	// The passcode remains the break-glass: a non-owner presenting
	// it passes the gate (the handler then scope-checks as usual,
	// so the foreign session does not resolve here).
	req = httptest.NewRequest("POST", path, strings.NewReader(`{"start":true}`))
	req.RemoteAddr = "203.0.113.2:1234"
	req.AddCookie(freshCookie)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Passcode", "gate-pass")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code == http.StatusForbidden {
		t.Fatalf("passcode start:true refused at the gate: %s", rec.Body.String())
	}

	// A signed-in account passes without any passcode header.
	af := &authFixture{db: db, mux: mux, resend: fr}
	browser := af.newBrowser()
	browser.signIn(t, "gate-split@example.com")
	w3 := browser.do("POST", "/works", atlasSource, map[string]string{"Content-Type": "text/plain"})
	if w3.Code != http.StatusCreated {
		t.Fatalf("signed-in upload: got %d %s", w3.Code, w3.Body.String())
	}
	signedBook := read[index](t, w3)
	w4 := browser.do("POST", "/works/"+signedBook.ID+"/sessions/"+signedBook.Session+"/analyses", `{"start":true}`, nil)
	if w4.Code == http.StatusForbidden {
		t.Fatalf("signed-in start:true without passcode refused: %s", w4.Body.String())
	}
	if w4.Code != http.StatusCreated && w4.Code != http.StatusOK {
		t.Fatalf("signed-in start:true: got %d %s", w4.Code, w4.Body.String())
	}
	// A signed-in NON-owner on someone else's private work still
	// needs the passcode (an account alone does not authorize it).
	w5 := browser.do("POST", path, `{"start":true}`, nil)
	if w5.Code != http.StatusForbidden {
		t.Fatalf("signed-in non-owner private start:true: got %d %s, want 403", w5.Code, w5.Body.String())
	}

	// The limiter applies on the browsing branch too: spam from one
	// client is 429'd (never 403) after the burst.
	limited := 0
	for range 12 {
		c, _ := post("203.0.113.9:1234", `{"start":false}`, nil, cookie)
		if c == http.StatusForbidden {
			t.Fatalf("browsing spam was passcode-refused; browsing must be rate-limited only")
		}
		if c == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("browsing spam was never rate-limited")
	}
	// And on the start branch with the passcode.
	limited = 0
	for range 12 {
		c, _ := post("203.0.113.10:1234", `{"start":true}`, map[string]string{"X-Passcode": "gate-pass"}, cookie)
		if c == http.StatusTooManyRequests {
			limited++
		} else if c == http.StatusForbidden {
			t.Fatalf("passcode start spam was refused")
		}
	}
	if limited == 0 {
		t.Fatal("passcode start spam was never rate-limited")
	}

	// Limiter-only branches key clients exactly like the main gate
	// (no trusted proxies): rotating X-Forwarded-For from a private
	// peer must NOT mint fresh buckets on the browsing branch —
	// the spam still 429s at the burst (T9.4 fix round 2).
	limited = 0
	for i := range 12 {
		c, _ := post("10.77.0.9:1234", `{"start":false}`,
			map[string]string{"X-Forwarded-For": fmt.Sprintf("203.0.113.%d", 60+i)}, cookie)
		if c == http.StatusForbidden {
			t.Fatalf("xff-rotated browsing spam was passcode-refused")
		}
		if c == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("xff-rotated browsing spam was never rate-limited: limiter-only gate trusted forwarded headers")
	}
}

// TestGatePolicyMatrixPaidPosts (T9.4 final authorization policy):
// on a passcode-configured deployment, every paid POST (question
// create, recap generate, detail dispatch) is allowed by rate
// limit alone when the work is public or the caller owns it
// (anonymous cookie or account), refused 403 passcode_required
// for a private non-owner (anonymous or signed-in), and committed
// recap/detail replays cost Δ0 provider calls. The limiter still
// applies on the ungated public branch.
func TestGatePolicyMatrixPaidPosts(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ft := &atlasFakeTransport{
		streamAnswer: "Mina opened the ferry office.",
		streamQuote:  "Mina opened the ferry office for the first time in eleven years.",
	}
	ft.handler = func(body []byte) string {
		if bytes.Contains(body, []byte("Previously-on recap request")) {
			return restrictedRecapJSON
		}
		return atlasFixtureHandler(body)
	}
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
	fr := &fakeResend{}
	srv := httptest.NewServer(http.HandlerFunc(fr.handler))
	t.Cleanup(srv.Close)
	mux := http.NewServeMux()
	api, err := RegisterReaderWithAuth(mux, db, admission, "gate-pass", &EmailConfig{
		APIKey: "re_test_secret", From: "Sagabreaker <sign-in@send.nryn.dev>", APIBase: srv.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)

	req := func(remote string, cookie *http.Cookie, method, path, body string, headers map[string]string) (int, []byte) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = remote
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec.Code, rec.Body.Bytes()
	}
	const (
		pubRemote  = "203.0.113.20:1234"
		privRemote = "203.0.113.21:1234"
	)

	w := send(t, mux, nil, "POST", "/works", "text/plain", atlasSource, 201)
	privBook := read[index](t, w)
	cookieP := w.Result().Cookies()[0]
	pub, err := db.CreatePublicEdition(ctx, "publisher", "Public tale", []byte(atlasSource))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.IndexWork(ctx, "publisher", pub.ID); err != nil {
		t.Fatal(err)
	}
	w2 := send(t, mux, nil, "POST", "/works/"+pub.ID+"/open", "", "", 200)
	pubBook := read[index](t, w2)
	cookiePub := w2.Result().Cookies()[0]

	provision := func(remote string, cookie *http.Cookie, workID, sessionID string) string {
		t.Helper()
		path := "/works/" + workID + "/sessions/" + sessionID + "/analyses"
		code, body := req(remote, cookie, "POST", path, `{"start":false}`, nil)
		if code != http.StatusCreated && code != http.StatusOK {
			t.Fatalf("provision start:false %s: got %d %s", workID, code, body)
		}
		var out provisionResponse
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		code, body = req(remote, cookie, "POST", path, `{"start":true}`, nil)
		if code == http.StatusForbidden {
			t.Fatalf("provision start:true %s refused for its authorized reader: %s", workID, body)
		}
		if code != http.StatusOK && code != http.StatusCreated {
			t.Fatalf("provision start:true %s: got %d %s", workID, code, body)
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			_, gb := req(remote, cookie, "GET", "/works/"+workID+"/sessions/"+sessionID+"/atlas?analysis_id="+out.AnalysisID, "", nil)
			var ov atlasOverview
			if err := json.Unmarshal(gb, &ov); err == nil && ov.Overview != nil {
				done := true
				for _, name := range []string{"overview", "beats", "continuity"} {
					var found bool
					for _, st := range ov.Stages {
						if st.Stage == name && (st.Status == store.StageCommitted || st.Status == store.StageFailed || st.Status == store.StageUncertain) {
							found = true
						}
					}
					if !found {
						done = false
						break
					}
				}
				if done {
					break
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("stages never finished for %s", workID)
			}
			time.Sleep(10 * time.Millisecond)
		}
		return out.AnalysisID
	}
	analysisP := provision(privRemote, cookieP, privBook.ID, privBook.Session)
	analysisPub := provision(pubRemote, cookiePub, pubBook.ID, pubBook.Session)

	waitCountAbove := func(baseline int, what string) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for ft.count() <= baseline {
			if time.Now().After(deadline) {
				t.Fatalf("%s never dispatched a provider call", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	refusalCode := func(body []byte) string {
		var refusal struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &refusal)
		return refusal.Error.Code
	}

	questionBody := func(session string, rev int64) string {
		return fmt.Sprintf(`{"session_id":%q,"scope_revision":%d,"chapter":1,"question":"Where is Mina?"}`, session, rev)
	}
	baseline := ft.count()
	code, body := req(pubRemote, cookiePub, "POST", "/works/"+pubBook.ID+"/questions",
		questionBody(pubBook.Session, pubBook.Revision), map[string]string{"Idempotency-Key": "q-pub"})
	if code != http.StatusAccepted {
		t.Fatalf("public anon question: got %d %s, want 202", code, body)
	}
	waitCountAbove(baseline, "public question")

	baseline = ft.count()
	code, body = req(privRemote, cookieP, "POST", "/works/"+privBook.ID+"/questions",
		questionBody(privBook.Session, privBook.Revision), map[string]string{"Idempotency-Key": "q-priv-owner"})
	if code != http.StatusAccepted {
		t.Fatalf("private owner question: got %d %s, want 202", code, body)
	}
	waitCountAbove(baseline, "private owner question")

	code, body = req(pubRemote, cookiePub, "POST", "/works/"+privBook.ID+"/questions",
		questionBody(privBook.Session, privBook.Revision), map[string]string{"Idempotency-Key": "q-priv-other"})
	if code != http.StatusForbidden || refusalCode(body) != "passcode_required" {
		t.Fatalf("private non-owner question: got %d %s, want 403 passcode_required", code, body)
	}

	af := &authFixture{db: db, mux: mux, resend: fr}
	browser := af.newBrowser()
	browser.signIn(t, "matrix@example.com")
	wq := browser.do("POST", "/works/"+privBook.ID+"/questions",
		questionBody(privBook.Session, privBook.Revision), map[string]string{"Idempotency-Key": "q-priv-signed"})
	if wq.Code != http.StatusForbidden {
		t.Fatalf("signed-in non-owner private question: got %d %s, want 403", wq.Code, wq.Body.String())
	}

	recapPath := func(workID, sessionID string) string {
		return "/works/" + workID + "/sessions/" + sessionID + "/recap"
	}
	recapBody := func(analysisID string, rev int64) string {
		return fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d}`, analysisID, rev)
	}
	baseline = ft.count()
	code, body = req(pubRemote, cookiePub, "POST", recapPath(pubBook.ID, pubBook.Session),
		recapBody(analysisPub, pubBook.Revision), map[string]string{"Idempotency-Key": "r-pub-1"})
	if code != http.StatusOK {
		t.Fatalf("public recap generate: got %d %s, want 200", code, body)
	}
	if ft.count() <= baseline {
		t.Fatal("public recap generate dispatched no provider call")
	}
	baseline = ft.count()
	code, body = req(pubRemote, cookiePub, "POST", recapPath(pubBook.ID, pubBook.Session),
		recapBody(analysisPub, pubBook.Revision), map[string]string{"Idempotency-Key": "r-pub-2"})
	if code != http.StatusOK {
		t.Fatalf("public recap replay: got %d %s, want 200", code, body)
	}
	if n := ft.count(); n != baseline {
		t.Fatalf("committed recap replay dispatched provider calls: %d -> %d", baseline, n)
	}

	baseline = ft.count()
	code, body = req(privRemote, cookieP, "POST", recapPath(privBook.ID, privBook.Session),
		recapBody(analysisP, privBook.Revision), map[string]string{"Idempotency-Key": "r-priv-1"})
	if code != http.StatusOK {
		t.Fatalf("private owner recap generate: got %d %s, want 200", code, body)
	}
	if ft.count() <= baseline {
		t.Fatal("private owner recap generate dispatched no provider call")
	}
	code, body = req(pubRemote, cookiePub, "POST", recapPath(privBook.ID, privBook.Session),
		recapBody(analysisP, privBook.Revision), map[string]string{"Idempotency-Key": "r-priv-other"})
	if code != http.StatusForbidden || refusalCode(body) != "passcode_required" {
		t.Fatalf("private non-owner recap: got %d %s, want 403 passcode_required", code, body)
	}

	detailPath := func(workID, sessionID string) string {
		return "/works/" + workID + "/sessions/" + sessionID + "/atlas/detail"
	}
	detailBody := func(analysisID string, rev int64, chapter int) string {
		return fmt.Sprintf(`{"analysis_id":%q,"chapter":%d,"scope_revision":%d}`, analysisID, chapter, rev)
	}
	// Detail commit+replay: whole-work chapter 2, the shape the
	// detail fixtures commit under (cf. atlas detail tests).
	baseline = ft.count()
	code, body = req(pubRemote, cookiePub, "POST", detailPath(pubBook.ID, pubBook.Session),
		detailBody(analysisPub, pubBook.Revision, 2), map[string]string{"Idempotency-Key": "d-pub-1"})
	if code != http.StatusAccepted {
		t.Fatalf("public detail: got %d %s, want 202", code, body)
	}
	var jobPub analysis.DetailJob
	if err := json.Unmarshal(body, &jobPub); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, gb := req(pubRemote, cookiePub, "GET", detailPath(pubBook.ID, pubBook.Session)+"/"+jobPub.ID, "", nil)
		var snap analysis.DetailJob
		if err := json.Unmarshal(gb, &snap); err == nil && snap.Status == analysis.DetailCommitted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("public detail job never committed: %s", gb)
		}
		time.Sleep(10 * time.Millisecond)
	}
	waitCountAbove(baseline, "public detail")
	baseline = ft.count()
	code, body = req(pubRemote, cookiePub, "POST", detailPath(pubBook.ID, pubBook.Session),
		detailBody(analysisPub, pubBook.Revision, 2), map[string]string{"Idempotency-Key": "d-pub-2"})
	if code != http.StatusAccepted {
		t.Fatalf("public detail replay: got %d %s, want 202", code, body)
	}
	var replayJob analysis.DetailJob
	if err := json.Unmarshal(body, &replayJob); err != nil {
		t.Fatal(err)
	}
	if replayJob.ID != jobPub.ID {
		t.Fatalf("committed detail replay returned job %s, want %s", replayJob.ID, jobPub.ID)
	}
	if n := ft.count(); n != baseline {
		t.Fatalf("committed detail replay dispatched provider calls: %d -> %d", baseline, n)
	}

	code, body = req(pubRemote, cookiePub, "POST", detailPath(privBook.ID, privBook.Session),
		detailBody(analysisP, privBook.Revision, 1), map[string]string{"Idempotency-Key": "d-priv-other"})
	if code != http.StatusForbidden || refusalCode(body) != "passcode_required" {
		t.Fatalf("private non-owner detail: got %d %s, want 403 passcode_required", code, body)
	}
	code, body = req(privRemote, cookieP, "POST", detailPath(privBook.ID, privBook.Session),
		detailBody(analysisP, privBook.Revision, 1), map[string]string{"Idempotency-Key": "d-priv-owner"})
	if code != http.StatusAccepted {
		t.Fatalf("private owner detail: got %d %s, want 202", code, body)
	}

	limited := 0
	for range 12 {
		c, _ := req("203.0.113.30:1234", cookiePub, "POST", "/works/"+pubBook.ID+"/questions",
			questionBody(pubBook.Session, pubBook.Revision), map[string]string{"Idempotency-Key": "q-spam"})
		if c == http.StatusForbidden {
			t.Fatal("public question spam was passcode-refused; public branch must be rate-limited only")
		}
		if c == http.StatusTooManyRequests {
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("public question spam was never rate-limited")
	}
}

// A stage error the chain continues past (a thin scenes part) is
// recorded, not discarded: the kept work is committed, but the short
// answer must leave a trace. Ids and counts only, never book text.
func TestWarnStageRecordsSwallowedError(t *testing.T) {
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(previous)

	scope := store.ReadingScope{WorkID: "w-thin"}
	warnStage(atlas.ScenesStageName, scope, "ana-thin", errors.New("scenes: kept 1 of 3 returned in part 2"))
	line := buf.String()
	for _, want := range []string{
		"level=WARN", "stage=scenes", "work=w-thin", "analysis_id=ana-thin",
		"kept 1 of 3 returned in part 2",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("log line %q lacks %q", line, want)
		}
	}

	// A clean stage records nothing.
	buf.Reset()
	warnStage(atlas.ScenesStageName, scope, "ana-thin", nil)
	if buf.Len() != 0 {
		t.Fatalf("nil error logged: %q", buf.String())
	}
}

// Step 3 (1): stages start automatically after overview commits in
// illustrations -> scenes -> beats -> continuity order, 1 call each.
func TestProvisionRunsExtraStagesAfterOverview(t *testing.T) {
	f := setupAtlas(t)
	var order []string
	var mu sync.Mutex
	f.ft.setHandler(func(body []byte) string {
		mu.Lock()
		switch {
		case bytes.Contains(body, []byte("Extract a bounded overview")):
			order = append(order, "overview")
		case bytes.Contains(body, []byte("Draw from the supplied source only")):
			order = append(order, "illustrations")
		case bytes.Contains(body, []byte("Extract ordered scenes")):
			order = append(order, "scenes")
		case bytes.Contains(body, []byte("Extract finer story detail")):
			order = append(order, "beats")
		case bytes.Contains(body, []byte("possible continuity problems")):
			order = append(order, "continuity")
		}
		mu.Unlock()
		return atlasFixtureHandler(body)
	})
	defer f.ft.setHandler(nil)

	prov := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":true}`, 201)
	if prov.Extraction != "started" {
		t.Fatalf("provision = %+v", prov)
	}
	out := f.waitStages(t, f.cookie, f.workID, f.sessionID, prov.AnalysisID, "overview", "beats", "continuity")
	by := stagesByName(out.Stages)
	if by["overview"].Status != store.StageCommitted || by["beats"].Status != store.StageCommitted || by["continuity"].Status != store.StageCommitted {
		t.Fatalf("stages = %+v, want overview/beats/continuity committed", out.Stages)
	}
	if len(out.DetailBeats) != 1 {
		t.Fatalf("detail_beats = %+v, want 1 whole-book detail beat", out.DetailBeats)
	}
	w := f.req(t, f.cookie, "GET", f.atlasPath(f.sessionID)+"/continuity?analysis_id="+prov.AnalysisID, "", 200, nil)
	var cont struct {
		Findings []atlas.ContinuityFindingView `json:"findings"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cont); err != nil || len(cont.Findings) != 1 {
		t.Fatalf("continuity = %v %s", err, w.Body.String())
	}
	mu.Lock()
	gotOrder := strings.Join(order, ",")
	mu.Unlock()
	if gotOrder != "overview,illustrations,scenes,beats,continuity" {
		t.Fatalf("stage order = %q, want overview,illustrations,scenes,beats,continuity", gotOrder)
	}
}

// T9.22 (#139): a fresh whole-book reading runs the illustrations stage in
// the chain once and commits it; a second fresh reader replays it from the
// shared public stage cache without a provider call.
func TestProvisionChainRunsIllustrationsOnce(t *testing.T) {
	f := setupAtlas(t)
	publicID := f.makePublic(t)
	var illustrationCalls atomic.Int64
	f.ft.setHandler(func(body []byte) string {
		if bytes.Contains(body, []byte("Draw from the supplied source only")) {
			illustrationCalls.Add(1)
		}
		return atlasFixtureHandler(body)
	})
	defer f.ft.setHandler(nil)

	// First fresh reader: one overview and one illustrations dispatch.
	book1, cookie1 := f.openWork(t, nil, publicID)
	prov1 := f.provision(t, cookie1, publicID, book1.Session, `{"start":true}`, 201)
	out := f.waitStages(t, cookie1, publicID, book1.Session, prov1.AnalysisID, "overview", "illustrations", "scenes", "beats", "continuity")
	if got := stagesByName(out.Stages)["illustrations"].Status; got != store.StageCommitted {
		t.Fatalf("illustrations stage = %q, want committed: %+v", got, out.Stages)
	}
	if n := illustrationCalls.Load(); n != 1 {
		t.Fatalf("illustrations dispatched %d times, want once", n)
	}
	w := f.req(t, cookie1, "GET", fmt.Sprintf("/works/%s/sessions/%s/atlas/illustrations?analysis_id=%s", publicID, book1.Session, prov1.AnalysisID), "", 200, nil)
	var drawn atlas.IllustrationsView
	if err := json.Unmarshal(w.Body.Bytes(), &drawn); err != nil {
		t.Fatal(err)
	}
	if len(drawn.Scenes) != 3 || len(drawn.Portraits) != 4 || !drawn.Complete {
		t.Fatalf("drawn layer = %d scenes / %d portraits complete=%v, want 3/4 complete",
			len(drawn.Scenes), len(drawn.Portraits), drawn.Complete)
	}

	// Second fresh reader: new session and analysis on the same public work;
	// every batch replays from the stage cache, so no provider call is made.
	book2, cookie2 := f.openWork(t, nil, publicID)
	before := f.ft.count()
	prov2 := f.provision(t, cookie2, publicID, book2.Session, `{"start":true}`, 201)
	f.waitStages(t, cookie2, publicID, book2.Session, prov2.AnalysisID, "overview", "illustrations", "scenes", "beats", "continuity")
	if delta := f.ft.count() - before; delta != 0 {
		t.Fatalf("second fresh reader spent %d provider calls, want 0", delta)
	}
	if n := illustrationCalls.Load(); n != 1 {
		t.Fatalf("second reader dispatched illustrations (%d total), want the first reader's single call", n)
	}
}

// Step 3 (2): readers whose overview is already saved get beats and
// continuity started in the background, and an earlier single-chapter
// detail run neither blocks whole-book beats nor changes its cache key.
func TestProvisionStartsExtraStagesForAlreadySavedOverview(t *testing.T) {
	f := setupAtlas(t)
	ctx := t.Context()
	prov := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":false}`, 201)
	if _, err := f.api.atlas.atlas.Run(ctx, f.owner, prov.AnalysisID, f.sessionID); err != nil {
		t.Fatal(err)
	}
	// Run chapter-2 detail earlier (like Dracula's existing ch-1 beat).
	if _, err := f.api.atlas.atlas.RunDetail(ctx, f.owner, prov.AnalysisID, f.sessionID, atlas.DetailRequest{
		RangeLo: 2, RangeHi: 2, Task: analysis.SelectedChapter,
	}); err != nil {
		t.Fatal(err)
	}
	baseline := f.ft.count()

	again := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":true}`, 200)
	if again.Extraction != "committed" {
		t.Fatalf("re-provision = %+v, want committed overview receipt", again)
	}
	out := f.waitStages(t, f.cookie, f.workID, f.sessionID, prov.AnalysisID, "overview", "beats", "continuity")
	by := stagesByName(out.Stages)
	if by["beats"].Status != store.StageCommitted || by["continuity"].Status != store.StageCommitted {
		t.Fatalf("extra stages did not commit after saved overview: %+v", out.Stages)
	}
	if delta := f.ft.count() - baseline; delta != 4 {
		t.Fatalf("provider calls = %d, want 4 (whole-book illustrations + scenes + beats + continuity)", delta)
	}
	// A second reader on a public copy with only the whole-book beats
	// cache entry must still hit cache even though reader 1 had ch-1 detail.
	pubID := f.makePublic(t)
	pubBook1, pubCookie1 := f.openWork(t, nil, pubID)
	pubOwner1 := ownerOfForTest(pubCookie1)
	pubProv1 := f.provision(t, pubCookie1, pubID, pubBook1.Session, `{"start":false}`, 201)
	if _, err := f.api.atlas.atlas.Run(ctx, pubOwner1, pubProv1.AnalysisID, pubBook1.Session); err != nil {
		t.Fatal(err)
	}
	if _, err := f.api.atlas.atlas.RunDetail(ctx, pubOwner1, pubProv1.AnalysisID, pubBook1.Session, atlas.DetailRequest{
		RangeLo: 2, RangeHi: 2, Task: analysis.SelectedChapter,
	}); err != nil {
		t.Fatal(err)
	}
	pubStart1 := f.provision(t, pubCookie1, pubID, pubBook1.Session, `{"start":true}`, 200)
	if pubStart1.Extraction != "committed" {
		t.Fatalf("pubStart1 = %+v", pubStart1)
	}
	f.waitStages(t, pubCookie1, pubID, pubBook1.Session, pubProv1.AnalysisID, "overview", "beats", "continuity")
	pubBaseline := f.ft.count()

	pubBook2, pubCookie2 := f.openWork(t, nil, pubID)
	pubProv2 := f.provision(t, pubCookie2, pubID, pubBook2.Session, `{"start":true}`, 201)
	f.waitStages(t, pubCookie2, pubID, pubBook2.Session, pubProv2.AnalysisID, "overview", "beats", "continuity")
	if delta := f.ft.count() - pubBaseline; delta != 0 {
		t.Fatalf("second public reader after ch-1 + whole-book spent %d calls, want 0", delta)
	}
}

// Step 3 (3): two readers opening the same public book concurrently
// coalesce per stage (3 Savant calls total, not 6), and a third
// reader spends 0 calls.
func TestProvisionConcurrentAndSecondReaderShareExtraStages(t *testing.T) {
	f := setupAtlas(t)
	publicID := f.makePublic(t)
	beatsBlocker := &detailBlocker{entered: make(chan struct{}), release: make(chan struct{})}
	f.ft.setBlock(beatsBlocker)
	defer f.ft.setBlock(nil)
	blocker := &detailBlocker{entered: make(chan struct{}), release: make(chan struct{})}
	f.ft.setBlockContinuity(blocker)
	defer f.ft.setBlockContinuity(nil)
	baseline := f.ft.count()

	b1, c1 := f.openWork(t, nil, publicID)
	b2, c2 := f.openWork(t, nil, publicID)
	p1 := f.provision(t, c1, publicID, b1.Session, `{"start":true}`, 201)
	// While beats is blocked in flight with an open charge (and continuity is next),
	// beats must report running (never uncertain) and continuity must stay pending.
	select {
	case <-beatsBlocker.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("reader 1 never reached beats")
	}
	wb := f.req(t, c1, "GET", fmt.Sprintf("/works/%s/sessions/%s/atlas?analysis_id=%s", publicID, b1.Session, p1.AnalysisID), "", 200, nil)
	midBeats := read[atlasOverview](t, wb)
	if got := stagesByName(midBeats.Stages); got["beats"].Status != store.StageRunning || got["continuity"].Status != store.StagePending {
		t.Fatalf("mid-beats stages = %+v, want beats=running continuity=pending", got)
	}
	close(beatsBlocker.release)

	// Wait until reader 1 has entered continuity (overview & beats committed and cached).
	select {
	case <-blocker.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("reader 1 never reached continuity")
	}
	// While continuity is blocked in flight, atlas GET reports continuity as running.
	w := f.req(t, c1, "GET", fmt.Sprintf("/works/%s/sessions/%s/atlas?analysis_id=%s", publicID, b1.Session, p1.AnalysisID), "", 200, nil)
	mid := read[atlasOverview](t, w)
	if got := stagesByName(mid.Stages)["continuity"].Status; got != store.StageRunning {
		t.Fatalf("mid-flight continuity status = %q, want running", got)
	}

	// Reader 2 starts concurrently while reader 1 is blocked on continuity.
	p2 := f.provision(t, c2, publicID, b2.Session, `{"start":true}`, 201)
	close(blocker.release)

	f.waitStages(t, c1, publicID, b1.Session, p1.AnalysisID, "overview", "beats", "continuity")
	f.waitStages(t, c2, publicID, b2.Session, p2.AnalysisID, "overview", "beats", "continuity")
	if delta := f.ft.count() - baseline; delta != 5 {
		t.Fatalf("two concurrent readers spent %d provider calls, want 5 (1 per stage)", delta)
	}

	// Third reader after completion spends 0 calls.
	b3, c3 := f.openWork(t, nil, publicID)
	p3 := f.provision(t, c3, publicID, b3.Session, `{"start":true}`, 201)
	out3 := f.waitStages(t, c3, publicID, b3.Session, p3.AnalysisID, "overview", "beats", "continuity")
	if len(out3.DetailBeats) != 1 || stagesByName(out3.Stages)["continuity"].Status != store.StageCommitted {
		t.Fatalf("third reader stages = %+v", out3.Stages)
	}
	if delta := f.ft.count() - baseline; delta != 5 {
		t.Fatalf("third reader spent extra calls: total=%d, want 5", delta)
	}
}

// Step 3 (4): one failing stage (beats) does not stop continuity or
// damage overview, and reloading does not auto-retry the failed stage.
func TestProvisionOneExtraStageFailingDoesNotStopOthers(t *testing.T) {
	f := setupAtlas(t)
	f.ft.setHandler(func(body []byte) string {
		if bytes.Contains(body, []byte("Extract finer story detail")) {
			return `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
		}
		return atlasFixtureHandler(body)
	})
	defer f.ft.setHandler(nil)

	prov := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":true}`, 201)
	out := f.waitStages(t, f.cookie, f.workID, f.sessionID, prov.AnalysisID, "overview", "beats", "continuity")
	by := stagesByName(out.Stages)
	if by["overview"].Status != store.StageCommitted || len(out.Overview.Characters) != 4 {
		t.Fatalf("overview damaged: %+v", out.Stages)
	}
	if by["beats"].Status != store.StageFailed {
		t.Fatalf("beats status = %q, want failed", by["beats"].Status)
	}
	if by["continuity"].Status != store.StageCommitted {
		t.Fatalf("continuity status = %q, want committed despite beats failure", by["continuity"].Status)
	}
	baseline := f.ft.count()
	// Re-provisioning must not auto-retry the failed beats stage.
	f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":true}`, 200)
	time.Sleep(50 * time.Millisecond)
	if f.ft.count() != baseline {
		t.Fatalf("re-provision auto-retried failed stage: calls %d -> %d", baseline, f.ft.count())
	}
}

// Step 3 (5): a limited reading runs only the restricted overview and
// never runs whole-book extra stages or exposes later chapters.
func TestProvisionReadingLimitRespected(t *testing.T) {
	f := setupAtlas(t)
	// Narrow session through chapter 2 before provisioning.
	f.req(t, f.cookie, "POST", fmt.Sprintf("/works/%s/sessions/%s/limit", f.workID, f.sessionID),
		`{"through":2,"revision":1}`, 200, nil)
	baseline := f.ft.count()

	prov := f.provision(t, f.cookie, f.workID, f.sessionID, `{"start":true}`, 201)
	out := f.waitOverview(t, f.cookie, f.workID, f.sessionID, prov.AnalysisID)
	// Give background goroutine time to finish (if any extra stage mistakenly ran).
	time.Sleep(50 * time.Millisecond)
	if delta := f.ft.count() - baseline; delta != 1 {
		t.Fatalf("limited session spent %d calls, want 1 (overview only)", delta)
	}
	by := stagesByName(out.Stages)
	if by["illustrations"].Status != store.StagePending || by["beats"].Status != store.StagePending || by["continuity"].Status != store.StagePending {
		t.Fatalf("limited session ran extra stages: %+v", out.Stages)
	}
	for _, c := range out.Overview.Characters {
		if c.Name == "Lúcia Vale" {
			t.Fatalf("limited cast leaked ch-3 character: %+v", out.Overview.Characters)
		}
	}
}

// Step 3 (6) for T9.18: texts over 2M estimated tokens are no longer skipped
// for whole-book extra stages. They are attempted (read in parts where the
// text can be split); here the one-chapter fixture cannot be split, so each
// stage makes its one refused call and stays terminal.
func TestProvisionAttemptsExtraStagesForVeryLongText(t *testing.T) {
	f := setupAtlas(t)
	// >2M estimated tokens via non-Latin script (1 byte/token) while staying well under 4M context.
	longText := "Chapter 1. Long\n\n" + strings.Repeat("अ ", 1_050_000) + "Karna walked.\n"
	w := send(t, f.mux, f.cookie, "POST", "/works", "text/plain", longText, 201)
	book := read[index](t, w)
	f.ft.setHandler(func(body []byte) string {
		if bytes.Contains(body, []byte("overview_long")) {
			return `{"characters":[{"key":"c1","name":"Karna","other_names":[]}],"events":[{"character_keys":["c1"],"key":"e1","kind":"other","quote":"Karna walked.","title":"Karna walks"}],"threads":[]}`
		}
		return atlasFixtureHandler(body)
	})
	defer f.ft.setHandler(nil)

	baseline := f.ft.count()
	prov := f.provision(t, f.cookie, book.ID, book.Session, `{"start":true}`, 201)
	f.waitOverview(t, f.cookie, book.ID, book.Session, prov.AnalysisID)
	out := f.waitStages(t, f.cookie, book.ID, book.Session, prov.AnalysisID,
		"scenes", "beats", "continuity")
	if delta := f.ft.count() - baseline; delta < 2 {
		t.Fatalf(">2M text spent %d calls, want the extra stages attempted", delta)
	}
	by := stagesByName(out.Stages)
	for _, name := range []string{"scenes", "beats", "continuity"} {
		if by[name].Status == store.StagePending {
			t.Fatalf(">2M text skipped %s: %+v", name, out.Stages)
		}
	}

	// Already-terminal stages are not dispatched again by a later provision.
	before := f.ft.count()
	reprov := f.provision(t, f.cookie, book.ID, book.Session, `{"start":true}`, 200)
	if reprov.AnalysisID != prov.AnalysisID {
		t.Fatalf("reprovision = %+v", reprov)
	}
	time.Sleep(50 * time.Millisecond)
	if delta := f.ft.count() - before; delta != 0 {
		t.Fatalf(">2M already-saved overview dispatched %d extra calls", delta)
	}
}
