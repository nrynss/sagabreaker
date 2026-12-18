package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nrynss/keel/gate"
	"github.com/nrynss/keel/wire"
	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/atlas"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/store"
)

// AtlasAPI serves scoped, partial atlas projections (T4.5). Every
// handler derives (owner, session, through) from the authenticated
// cookie and the stored reading session — a through value in the
// query string or body is never read, so a tampered broader limit can
// only ever return the session's own restricted picture. The
// analysis_id is a lookup key validated against owner + session work;
// foreign, unknown and cross-work analyses are indistinguishable 404s
// through the shared fail() mapping. Read paths call only store-backed
// atlas reads (which may heal recorded layers from committed stage
// projections); they never reach the provider. The single exception
// is POST detail, which promotes work through the idempotent,
// coalescing analysis.DetailService — see createDetail.
type AtlasAPI struct {
	db     *store.Store
	reader *reader.Reader
	atlas  *atlas.Service
	detail *analysis.DetailService
	auth   *AuthService
	// Provisioning (T8.2): extractionEnabled is true only when a
	// shared admission-backed Stages coordinator exists; pctx scopes
	// the process-local overview extraction goroutines (mirroring the
	// detail promoter's lifetime), and inflight coalesces concurrent
	// starts for one (analysis, session, scope generation).
	extractionEnabled bool
	pctx              context.Context
	pcancel           context.CancelFunc
	pmu               sync.Mutex
	pwg               sync.WaitGroup
	pclosed           bool
	inflight          map[string]*stageRun
	// provisionHandler is the gate-wrapped POST analyses handler
	// (same limiter shape as atlas detail), built by newAtlasAPI;
	// nil means serve provisionAnalysis directly.
	provisionHandler http.Handler
	// assembleHook, when set, runs inside overview assembly attempts
	// (after the bracketing snapshot read). Test seam only (nil in
	// production): it lets a test commit a stage mid-assembly and
	// prove the response is re-assembled to a single generation.
	assembleHook func(attempt int)
}

// Close stops detail promotion and any provisioned overview
// extraction owned by this API. The extraction wait is bounded (5s):
// cancelling pctx makes ctx-aware transports abort promptly, but a
// transport that ignores its context can outlive the wait — such a
// goroutine then leaks only until the provider's own per-attempt
// timeout (savant's 15 minutes) ends it, rather than wedging shutdown
// (or a test's cleanup) forever.
func (a *AtlasAPI) Close() {
	if a == nil {
		return
	}
	a.pmu.Lock()
	a.pclosed = true
	cancel := a.pcancel
	a.pmu.Unlock()
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		a.pwg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	if a.detail != nil {
		a.detail.Close()
	}
}

// newAtlasAPI builds the atlas service and its detail promoter. When
// admission is nil the promoter is disabled (POST detail answers 503)
// but every read endpoint still serves stored projections. The gated
// create handler is returned for registration beside the questions
// gate so both paid-POST surfaces share one rate-limit gate. stages
// is the one shared Stages coordinator for the process (also used by
// the recap service); when nil and admission is set, a local one is
// built for compatibility.
func newAtlasAPI(db *store.Store, rd *reader.Reader, admission *analysis.Admission, g *gate.Gate, stages *analysis.Stages, auth *AuthService, passcode string) (*AtlasAPI, http.Handler, error) {
	if stages == nil && admission != nil {
		cache, err := analysis.OpenCache(context.Background(), db)
		if err != nil {
			return nil, nil, err
		}
		stages = analysis.NewStages(db, admission, cache, nil)
	}
	svc := atlas.New(db, stages, rd)
	var runner analysis.DetailRunner
	if stages != nil {
		runner = func(ctx context.Context, owner string, req analysis.DetailRunRequest) (analysis.DetailRunResult, error) {
			// Interactive promotion: the selected-chapter stage runs
			// under throttle.Interactive via analysis.SelectedChapter,
			// never the background extraction class.
			res, err := svc.RunDetail(ctx, owner, req.AnalysisID, req.SessionID, atlas.DetailRequest{
				ParentBeatID: req.ParentBeatID, RangeLo: req.RangeLo, RangeHi: req.RangeHi,
				Task:                   analysis.SelectedChapter,
				BeatsQuoteRuleRestated: req.QuoteRuleRestated,
				BeatsMaxItems:          req.MaxItems,
			})
			if err != nil {
				return analysis.DetailRunResult{}, err
			}
			return analysis.DetailRunResult{StageJobID: res.JobID, Revision: res.Revision}, nil
		}
	}
	pctx, pcancel := context.WithCancel(context.Background())
	a := &AtlasAPI{db: db, reader: rd, atlas: svc, detail: analysis.NewDetailService(db, runner), auth: auth,
		extractionEnabled: stages != nil, pctx: pctx, pcancel: pcancel, inflight: make(map[string]*stageRun)}
	if g == nil {
		a.provisionHandler = http.HandlerFunc(a.provisionAnalysis)
		return a, http.HandlerFunc(a.createDetail), nil
	}
	create, err := protectReplayOrPaid(auth, db, passcode, g, gate.Rule{Name: "atlas-detail", PerClient: gate.Limit{Burst: 8, Every: 5 * time.Second}, Global: gate.Limit{Burst: 24, Every: time.Second}}, http.HandlerFunc(a.createDetail), a.detailReplayable, http.HandlerFunc(a.replayCommittedDetail))
	if err != nil {
		return nil, nil, err
	}
	// Provisioning shares the detail limiter's shape: a start:true
	// spam loop against a failed stage is rate-limited (429) instead
	// of repaying a provider attempt per POST, while the burst still
	// admits the concurrent legit starts that coalesce onto one
	// dispatch. protectProvision gates only the start:true branch
	// (potential inference); start:false browsing is rate-limited
	// only, never unlock-gated (T9.4).
	provision, err := protectProvision(auth, db, passcode, g, gate.Rule{Name: "atlas-provision", PerClient: gate.Limit{Burst: 8, Every: 5 * time.Second}, Global: gate.Limit{Burst: 24, Every: time.Second}}, http.HandlerFunc(a.provisionAnalysis))
	if err != nil {
		return nil, nil, err
	}
	a.provisionHandler = provision
	return a, create, nil
}

const atlasSessionBase = "/works/{work}/sessions/{session}/atlas"

// registerRoutes adds the atlas routes to the shared inner mux. The
// create handler is the gate-wrapped POST detail handler built by
// newAtlasAPI; passing the AtlasAPI without it registers reads only.
func (a *AtlasAPI) registerRoutes(routes *http.ServeMux, create http.Handler) {
	if a == nil {
		return
	}
	routes.HandleFunc("GET "+atlasSessionBase, a.overview)
	routes.HandleFunc("GET "+atlasSessionBase+"/characters/{id}", a.character)
	routes.HandleFunc("GET "+atlasSessionBase+"/characters/{id}/meetings", a.meetings)
	routes.HandleFunc("GET "+atlasSessionBase+"/beats/{id}", a.beat)
	routes.HandleFunc("GET "+atlasSessionBase+"/beats/{id}/expand", a.expand)
	routes.HandleFunc("GET "+atlasSessionBase+"/threads/{id}", a.thread)
	routes.HandleFunc("GET "+atlasSessionBase+"/threads/{id}/follow", a.followThread)
	routes.HandleFunc("GET "+atlasSessionBase+"/detail-beats", a.listDetailBeats)
	routes.HandleFunc("GET "+atlasSessionBase+"/scenes", a.listScenes)
	routes.HandleFunc("GET "+atlasSessionBase+"/scenes/{id}", a.scene)
	routes.HandleFunc("GET "+atlasSessionBase+"/relations", a.relations)
	routes.HandleFunc("GET "+atlasSessionBase+"/continuity", a.continuity)
	routes.HandleFunc("GET "+atlasSessionBase+"/illustrations", a.illustrations)
	if a.provisionHandler != nil {
		routes.Handle("POST /works/{work}/sessions/{session}/analyses", a.provisionHandler)
	} else {
		routes.HandleFunc("POST /works/{work}/sessions/{session}/analyses", a.provisionAnalysis)
	}
	routes.HandleFunc("POST "+atlasSessionBase+"/resolve-mentions", a.resolveMentions)
	if create != nil {
		routes.Handle("POST "+atlasSessionBase+"/detail", create)
	}
	routes.HandleFunc("GET "+atlasSessionBase+"/detail/{id}", a.detailSnapshot)
	routes.HandleFunc("GET "+atlasSessionBase+"/detail/{id}/events", a.detailEvents)
	routes.HandleFunc("POST "+atlasSessionBase+"/detail/{id}/stop", a.detailStop)
}

// sessionScope derives owner and the current reading scope from the
// authenticated cookie and the stored session. The work path segment
// must name the session's work. No through is read from the request.
func (a *AtlasAPI) sessionScope(w http.ResponseWriter, r *http.Request) (string, store.ReadingScope, bool) {
	who, err := owner(a.auth, w, r)
	if err != nil {
		fail(w, err)
		return "", store.ReadingScope{}, false
	}
	scope, err := a.db.Scope(r.Context(), who, r.PathValue("session"))
	if err != nil {
		fail(w, err)
		return "", store.ReadingScope{}, false
	}
	if scope.WorkID != r.PathValue("work") {
		fail(w, store.ErrNotFound)
		return "", store.ReadingScope{}, false
	}
	return who, scope, true
}

// analysisSnapshot validates an analysis lookup key against the
// session: unknown, foreign and cross-work analyses are all 404.
func (a *AtlasAPI) analysisSnapshot(w http.ResponseWriter, r *http.Request, who string, scope store.ReadingScope, analysisID string) (store.Snapshot, bool) {
	if strings.TrimSpace(analysisID) == "" {
		fail(w, invalid)
		return store.Snapshot{}, false
	}
	snap, err := a.db.Snapshot(r.Context(), who, analysisID)
	if err != nil {
		fail(w, err)
		return store.Snapshot{}, false
	}
	if snap.WorkID != scope.WorkID {
		fail(w, store.ErrNotFound)
		return store.Snapshot{}, false
	}
	return snap, true
}

func (a *AtlasAPI) queryAnalysis(w http.ResponseWriter, r *http.Request, who string, scope store.ReadingScope) (string, store.Snapshot, bool) {
	analysisID := r.URL.Query().Get("analysis_id")
	snap, ok := a.analysisSnapshot(w, r, who, scope, analysisID)
	return analysisID, snap, ok
}

// atlasOverview is the partial-projection response: every field is
// present when its stage has committed, absent stages are null/empty
// with a pending (or failed/uncertain) stage entry — never an error.
type atlasOverview struct {
	WorkID          string                 `json:"work_id"`
	AnalysisID      string                 `json:"analysis_id"`
	SessionID       string                 `json:"session_id"`
	ScopeRevision   int64                  `json:"scope_revision"`
	ThroughChapter  int                    `json:"through_chapter"`
	ThroughResolved int                    `json:"through_resolved_chapter"`
	Revision        int64                  `json:"revision"`
	Partial         bool                   `json:"partial"`
	Overview        *atlas.Overview        `json:"overview"`
	DetailBeats     []atlas.StoryBeat      `json:"detail_beats"`
	Scenes          []atlas.SceneView      `json:"scenes"`
	Relations       *atlas.RelationsView   `json:"relations"`
	Stages          []analysis.StageStatus `json:"stages"`
}

// overview assembles every field from one generation: each attempt
// brackets assembly with snapshot+scope reads and is served only
// when both are unchanged at the end, so revision, scope fields,
// stage statuses and data always describe the same snapshot. A
// commit (or limit change) mid-assembly simply re-assembles against
// the new generation; after bounded attempts the handler answers
// 503 busy rather than serving a mixed-generation picture.
func (a *AtlasAPI) overview(w http.ResponseWriter, r *http.Request) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID, _, ok := a.queryAnalysis(w, r, who, scope)
	if !ok {
		return
	}
	ctx := r.Context()
	for attempt := 0; attempt < 8; attempt++ {
		scopeNow, err := a.db.Scope(ctx, who, r.PathValue("session"))
		if err != nil {
			fail(w, err)
			return
		}
		if scopeNow.WorkID != scope.WorkID {
			fail(w, store.ErrNotFound)
			return
		}
		snapNow, err := a.db.Snapshot(ctx, who, analysisID)
		if err != nil {
			fail(w, err)
			return
		}
		if snapNow.WorkID != scopeNow.WorkID {
			fail(w, store.ErrNotFound)
			return
		}
		if a.assembleHook != nil {
			a.assembleHook(attempt)
		}
		out, err := a.assembleOverview(ctx, who, scopeNow, analysisID, snapNow.Revision)
		if err != nil {
			fail(w, err)
			return
		}
		snapAfter, err := a.db.Snapshot(ctx, who, analysisID)
		if err != nil {
			fail(w, err)
			return
		}
		scopeAfter, err := a.db.Scope(ctx, who, r.PathValue("session"))
		if err != nil {
			fail(w, err)
			return
		}
		if snapAfter.Revision == snapNow.Revision && scopeAfter == scopeNow {
			respond(w, http.StatusOK, out)
			return
		}
	}
	_ = wire.WriteError(w, 503, "busy", "Atlas changed while loading; retry.", nil)
}

// assembleOverview builds one partial picture at one snapshot
// revision under one scope generation. The caller brackets it with
// re-reads (see overview) so a concurrent commit cannot mix
// generations into the response.
func (a *AtlasAPI) assembleOverview(ctx context.Context, who string, scope store.ReadingScope, analysisID string, snapRevision int64) (atlasOverview, error) {
	doc, err := a.db.Document(ctx, who, scope.WorkID)
	if err != nil {
		return atlasOverview{}, err
	}
	resolved := scope.Through
	if resolved == 0 {
		resolved = len(doc.Chapters)
	}
	out := atlasOverview{
		WorkID: scope.WorkID, AnalysisID: analysisID, SessionID: scope.ID,
		ScopeRevision: scope.Revision, ThroughChapter: scope.Through,
		ThroughResolved: resolved, Revision: snapRevision,
		DetailBeats: []atlas.StoryBeat{}, Scenes: []atlas.SceneView{},
	}
	// Partial by design: a missing cast is an empty picture with
	// pending stages, not a 404 — the analysis itself was validated
	// above. through is the session scope's, never the query's.
	ov, err := a.atlas.Get(ctx, who, analysisID, scope.Through)
	switch {
	case err == nil:
		out.Overview = &ov
		out.DetailBeats = a.collectDetailBeats(ctx, who, analysisID, scope.Through, ov)
		scenes, serr := a.atlas.ListScenes(ctx, who, analysisID, scope.Through)
		if serr != nil && !errors.Is(serr, store.ErrNotFound) {
			return atlasOverview{}, serr
		}
		if scenes != nil {
			out.Scenes = scenes
		}
		relations, rerr := a.atlas.CurrentRelations(ctx, who, analysisID, scope.Through)
		if rerr != nil && !errors.Is(rerr, store.ErrNotFound) {
			return atlasOverview{}, rerr
		}
		if rerr == nil {
			out.Relations = &relations
		}
	case errors.Is(err, store.ErrNotFound):
		// No committed overview at this limit yet.
	default:
		return atlasOverview{}, err
	}
	stages, err := a.detail.StageStatuses(ctx, who, analysisID, scope)
	if err != nil {
		return atlasOverview{}, err
	}
	if live, ok := a.liveStage(analysisID, scope); ok {
		showRunning(stages, live)
	}
	out.Stages = stages
	out.Partial = atlasPartial(out.Overview, stages)
	return out, nil
}

// atlasPartial reports a picture that is still missing something: no overview,
// or any stage not committed. A stage read in parts reads committed once every
// part is committed (see analysis.DetailService.StageStatuses).
func atlasPartial(overview *atlas.Overview, stages []analysis.StageStatus) bool {
	partial := overview == nil
	for _, st := range stages {
		if st.Status != store.StageCommitted {
			partial = true
		}
	}
	return partial
}

// collectDetailBeats lists every recorded detail beat at the limit
// (including chapter-scoped beats with no parent, which expansion
// cannot reach). It is best-effort: the overview above it has already
// loaded, so a detail-layer failure degrades to "no detail yet"
// rather than failing the whole partial picture. The atlas read
// itself fails closed per beat against the current cast.
func (a *AtlasAPI) collectDetailBeats(ctx context.Context, who, analysisID string, through int, ov atlas.Overview) []atlas.StoryBeat {
	beats, err := a.atlas.ListDetail(ctx, who, analysisID, through)
	if err != nil || beats == nil {
		return []atlas.StoryBeat{}
	}
	return beats
}

func (a *AtlasAPI) character(w http.ResponseWriter, r *http.Request) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID, _, ok := a.queryAnalysis(w, r, who, scope)
	if !ok {
		return
	}
	c, err := a.atlas.Character(r.Context(), who, analysisID, scope.Through, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, c)
}

func (a *AtlasAPI) meetings(w http.ResponseWriter, r *http.Request) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID, _, ok := a.queryAnalysis(w, r, who, scope)
	if !ok {
		return
	}
	scenes, err := a.atlas.Meetings(r.Context(), who, analysisID, scope.Through, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if scenes == nil {
		scenes = []atlas.SceneView{}
	}
	respond(w, http.StatusOK, map[string]any{"character_id": r.PathValue("id"), "scenes": scenes})
}

func (a *AtlasAPI) beat(w http.ResponseWriter, r *http.Request) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID, _, ok := a.queryAnalysis(w, r, who, scope)
	if !ok {
		return
	}
	b, err := a.atlas.BeatDetail(r.Context(), who, analysisID, scope.Through, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, b)
}

func (a *AtlasAPI) expand(w http.ResponseWriter, r *http.Request) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID, _, ok := a.queryAnalysis(w, r, who, scope)
	if !ok {
		return
	}
	exp, err := a.atlas.Expand(r.Context(), who, analysisID, scope.Through, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, exp)
}

func (a *AtlasAPI) thread(w http.ResponseWriter, r *http.Request) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID, _, ok := a.queryAnalysis(w, r, who, scope)
	if !ok {
		return
	}
	th, err := a.atlas.ThreadDetail(r.Context(), who, analysisID, scope.Through, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, th)
}

func (a *AtlasAPI) followThread(w http.ResponseWriter, r *http.Request) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID, _, ok := a.queryAnalysis(w, r, who, scope)
	if !ok {
		return
	}
	follow, err := a.atlas.FollowThread(r.Context(), who, analysisID, scope.Through, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, follow)
}

// listDetailBeats returns every recorded detail beat at the limit,
// including chapter-scoped beats with no parent. Stored-result read:
// no provider call.
func (a *AtlasAPI) listDetailBeats(w http.ResponseWriter, r *http.Request) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID, _, ok := a.queryAnalysis(w, r, who, scope)
	if !ok {
		return
	}
	beats, err := a.atlas.ListDetail(r.Context(), who, analysisID, scope.Through)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respond(w, http.StatusOK, map[string]any{"beats": []atlas.StoryBeat{}})
			return
		}
		fail(w, err)
		return
	}
	if beats == nil {
		beats = []atlas.StoryBeat{}
	}
	respond(w, http.StatusOK, map[string]any{"beats": beats})
}

func (a *AtlasAPI) listScenes(w http.ResponseWriter, r *http.Request) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID, _, ok := a.queryAnalysis(w, r, who, scope)
	if !ok {
		return
	}
	scenes, err := a.atlas.ListScenes(r.Context(), who, analysisID, scope.Through)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// No cast at this limit yet: scenes are absent, which is
			// a partial picture, not an error. (The analysis itself
			// was validated above.)
			respond(w, http.StatusOK, map[string]any{"scenes": []atlas.SceneView{}})
			return
		}
		fail(w, err)
		return
	}
	if scenes == nil {
		scenes = []atlas.SceneView{}
	}
	respond(w, http.StatusOK, map[string]any{"scenes": scenes})
}

// continuity returns the tentative continuity findings recorded at
// the session's own limit (T7.1). Suppressed candidates leave no
// stored trace, so an empty list is the only picture a restricted
// reader ever sees for them — never a count. A missing cast maps to
// the same empty list. Stored-result read: no provider call.
func (a *AtlasAPI) continuity(w http.ResponseWriter, r *http.Request) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID, _, ok := a.queryAnalysis(w, r, who, scope)
	if !ok {
		return
	}
	findings, err := a.atlas.ListContinuity(r.Context(), who, analysisID, scope.Through)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respond(w, http.StatusOK, map[string]any{"findings": []atlas.ContinuityFindingView{}})
			return
		}
		fail(w, err)
		return
	}
	if findings == nil {
		findings = []atlas.ContinuityFindingView{}
	}
	respond(w, http.StatusOK, map[string]any{"findings": findings})
}

// illustrations returns the whole-book scene drawings and character
// portraits recorded at the session's own limit (T9.20). The layer is
// whole-book only: under any limit both lists are empty, because a
// drawing made from the whole book may show what the reader has not
// reached. Stored-result read: no provider call.
func (a *AtlasAPI) illustrations(w http.ResponseWriter, r *http.Request) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID, _, ok := a.queryAnalysis(w, r, who, scope)
	if !ok {
		return
	}
	view, err := a.atlas.ListIllustrations(r.Context(), who, analysisID, scope.Through)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			respond(w, http.StatusOK, atlas.IllustrationsView{
				Through:         scope.Through,
				SkippedChapters: []int{},
				Scenes:          []atlas.IllustrationView{},
				Portraits:       []atlas.IllustrationView{},
			})
			return
		}
		fail(w, err)
		return
	}
	if view.Scenes == nil {
		view.Scenes = []atlas.IllustrationView{}
	}
	if view.Portraits == nil {
		view.Portraits = []atlas.IllustrationView{}
	}
	if view.SkippedChapters == nil {
		view.SkippedChapters = []int{}
	}
	respond(w, http.StatusOK, view)
}

func (a *AtlasAPI) scene(w http.ResponseWriter, r *http.Request) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID, _, ok := a.queryAnalysis(w, r, who, scope)
	if !ok {
		return
	}
	sc, err := a.atlas.Scene(r.Context(), who, analysisID, scope.Through, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, sc)
}

func (a *AtlasAPI) relations(w http.ResponseWriter, r *http.Request) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID, _, ok := a.queryAnalysis(w, r, who, scope)
	if !ok {
		return
	}
	q := r.URL.Query()
	hasScene, hasChapter := q.Has("as_of_scene"), q.Has("as_of_chapter")
	if hasScene && hasChapter {
		fail(w, invalid)
		return
	}
	ctx := r.Context()
	var view atlas.RelationsView
	var err error
	switch {
	case hasScene:
		view, err = a.atlas.RelationsAsOfScene(ctx, who, analysisID, scope.Through, q.Get("as_of_scene"))
	case hasChapter:
		n, perr := strconv.Atoi(q.Get("as_of_chapter"))
		if perr != nil || n < 1 {
			fail(w, invalid)
			return
		}
		view, err = a.atlas.RelationsAsOfChapter(ctx, who, analysisID, scope.Through, n)
	default:
		view, err = a.atlas.CurrentRelations(ctx, who, analysisID, scope.Through)
	}
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, view)
}

type resolveMentionsInput struct {
	AnalysisID string `json:"analysis_id"`
	Text       string `json:"text"`
}

// resolveMentions resolves names in caller-supplied answer text to
// registry IDs using only the cast visible at this session's limit.
// It is a pure local computation over stored data: no provider call,
// and hidden characters are absent from the cast it sees, so they can
// never resolve or leak.
func (a *AtlasAPI) resolveMentions(w http.ResponseWriter, r *http.Request) {
	raw, err := readBody(w, r, 32<<10)
	if err != nil {
		fail(w, err)
		return
	}
	var in resolveMentionsInput
	if decode(raw, &in) != nil {
		fail(w, invalid)
		return
	}
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID := in.AnalysisID
	if _, ok := a.analysisSnapshot(w, r, who, scope, analysisID); !ok {
		return
	}
	ov, err := a.atlas.Get(r.Context(), who, analysisID, scope.Through)
	if err != nil {
		fail(w, err)
		return
	}
	cast := make([]analysis.CastMention, 0, len(ov.Characters))
	for _, c := range ov.Characters {
		cm := analysis.CastMention{ID: c.ID, Name: c.Name, Unresolved: c.Unresolved}
		for _, alias := range c.Aliases {
			cm.Aliases = append(cm.Aliases, alias.Name)
		}
		cast = append(cast, cm)
	}
	mentions := analysis.ResolveMentions(in.Text, cast)
	respond(w, http.StatusOK, map[string]any{"mentions": mentions})
}

type detailCreateInput struct {
	AnalysisID    string `json:"analysis_id"`
	Chapter       int    `json:"chapter,omitempty"`
	ParentBeatID  string `json:"parent_beat_id,omitempty"`
	RangeLo       int    `json:"range_lo,omitempty"`
	RangeHi       int    `json:"range_hi,omitempty"`
	ScopeRevision int64  `json:"scope_revision"`
	// Optional beats request variations (issue #150): nil keeps the
	// default request. max_items, when present, must be 1..MaxDetailBeats.
	QuoteRuleRestated *bool `json:"quote_rule_restated,omitempty"`
	MaxItems          *int  `json:"max_items,omitempty"`
}

// beatsOptions validates and flattens the optional beats variations.
// A present max_items outside 1..store.MaxDetailBeats is invalid; an
// absent field (nil) means the stage default.
func (in detailCreateInput) beatsOptions() (quoteRuleRestated bool, maxItems int, err error) {
	if in.MaxItems != nil {
		if *in.MaxItems < 1 || *in.MaxItems > store.MaxDetailBeats {
			return false, 0, invalid
		}
		maxItems = *in.MaxItems
	}
	if in.QuoteRuleRestated != nil {
		quoteRuleRestated = *in.QuoteRuleRestated
	}
	return quoteRuleRestated, maxItems, nil
}

// committedDetailFor is the silent probe behind the zero-inference
// replay gate (T9.4): peeked owner/scope resolution (never minting,
// never writing) plus DetailService.CommittedReplay. The body is
// restored for whichever handler ultimately serves the request; any
// mismatch is simply "not replayable" and the gated create answers.
func (a *AtlasAPI) committedDetailFor(r *http.Request) (analysis.DetailJob, store.ReadingScope, bool) {
	if a.detail == nil || !a.detail.Enabled() {
		return analysis.DetailJob{}, store.ReadingScope{}, false
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" || len(keys[0]) > 256 {
		return analysis.DetailJob{}, store.ReadingScope{}, false
	}
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || !validCharset(params) || r.Header.Get("Content-Encoding") != "" {
		return analysis.DetailJob{}, store.ReadingScope{}, false
	}
	raw := readAndRestoreBody(r)
	if len(raw) == 0 || len(raw) > 32<<10 {
		return analysis.DetailJob{}, store.ReadingScope{}, false
	}
	var in detailCreateInput
	if decode(raw, &in) != nil || in.ScopeRevision < 1 {
		return analysis.DetailJob{}, store.ReadingScope{}, false
	}
	quoteRuleRestated, maxItems, err := in.beatsOptions()
	if err != nil {
		return analysis.DetailJob{}, store.ReadingScope{}, false
	}
	who := peekOwner(a.auth, r)
	if who == "" {
		return analysis.DetailJob{}, store.ReadingScope{}, false
	}
	scope, err := a.db.Scope(r.Context(), who, r.PathValue("session"))
	if err != nil || scope.WorkID != r.PathValue("work") || scope.Revision != in.ScopeRevision {
		return analysis.DetailJob{}, store.ReadingScope{}, false
	}
	job, ok, err := a.detail.CommittedReplay(r.Context(), who, scope, analysis.SelectedDetailRequest{
		AnalysisID: in.AnalysisID, Chapter: in.Chapter, ParentBeatID: in.ParentBeatID,
		RangeLo: in.RangeLo, RangeHi: in.RangeHi,
		QuoteRuleRestated: quoteRuleRestated, MaxItems: maxItems,
	}, keys[0])
	if err != nil || !ok {
		return analysis.DetailJob{}, store.ReadingScope{}, false
	}
	return job, scope, true
}

func (a *AtlasAPI) detailReplayable(r *http.Request) bool {
	_, _, ok := a.committedDetailFor(r)
	return ok
}

// replayCommittedDetail serves the committed detail job (202, Δ0)
// through the limiter-only branch, with the same Location header
// createDetail sets. A re-check failure (an erasure racing the
// probe) answers the busy shape createDetail uses.
func (a *AtlasAPI) replayCommittedDetail(w http.ResponseWriter, r *http.Request) {
	job, scope, ok := a.committedDetailFor(r)
	if !ok {
		_ = wire.WriteError(w, 503, "busy", "Atlas detail is temporarily unavailable.", nil)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/works/%s/sessions/%s/atlas/detail/%s",
		scope.WorkID, scope.ID, job.ID))
	_ = respond(w, http.StatusAccepted, job)
}

// createDetail promotes one selected chapter's detail under
// interactive admission. The Idempotency-Key binds the whole request
// (including the scope generation): a retry with the same key and
// payload returns the same job, concurrent twins converge onto one
// maker, and reconnecting to the job's snapshot/stream never repeats
// the POST. through is derived from the session scope; any through
// field in the body is an unknown field and rejected.
func (a *AtlasAPI) createDetail(w http.ResponseWriter, r *http.Request) {
	if a.detail == nil || !a.detail.Enabled() {
		_ = wire.WriteError(w, 503, "disabled", "Atlas detail is disabled.", nil)
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || strings.TrimSpace(keys[0]) == "" || len(keys[0]) > 256 {
		fail(w, invalid)
		return
	}
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || !validCharset(params) || r.Header.Get("Content-Encoding") != "" {
		_ = wire.WriteError(w, 415, "unsupported", "Send a UTF-8 JSON detail request.", nil)
		return
	}
	raw, err := readBody(w, r, 32<<10)
	if err != nil {
		fail(w, err)
		return
	}
	var in detailCreateInput
	if decode(raw, &in) != nil || in.ScopeRevision < 1 {
		fail(w, invalid)
		return
	}
	quoteRuleRestated, maxItems, err := in.beatsOptions()
	if err != nil {
		fail(w, err)
		return
	}
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	if scope.Revision != in.ScopeRevision {
		fail(w, store.ErrStaleScope)
		return
	}
	job, _, err := a.detail.Promote(r.Context(), who, scope, analysis.SelectedDetailRequest{
		AnalysisID: in.AnalysisID, Chapter: in.Chapter, ParentBeatID: in.ParentBeatID,
		RangeLo: in.RangeLo, RangeHi: in.RangeHi,
		QuoteRuleRestated: quoteRuleRestated, MaxItems: maxItems,
	}, keys[0])
	if errors.Is(err, analysis.ErrDetailConflict) {
		_ = wire.WriteError(w, 409, "key_conflict", "This key already identifies a different detail request.", nil)
		return
	}
	if errors.Is(err, analysis.ErrDetailBusy) {
		_ = wire.WriteError(w, 503, "busy", "Atlas detail is temporarily unavailable.", nil)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("/works/%s/sessions/%s/atlas/detail/%s",
		scope.WorkID, scope.ID, job.ID))
	_ = respond(w, http.StatusAccepted, job)
}

func (a *AtlasAPI) detailJob(w http.ResponseWriter, r *http.Request) (analysis.DetailJob, bool) {
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return analysis.DetailJob{}, false
	}
	job, err := a.detail.Snapshot(r.Context(), who, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return analysis.DetailJob{}, false
	}
	if job.WorkID != scope.WorkID || job.SessionID != scope.ID {
		fail(w, store.ErrNotFound)
		return analysis.DetailJob{}, false
	}
	return job, true
}

func (a *AtlasAPI) detailSnapshot(w http.ResponseWriter, r *http.Request) {
	job, ok := a.detailJob(w, r)
	if !ok {
		return
	}
	_ = respond(w, http.StatusOK, job)
}

// detailEvents subscribes to a job's transitions by snapshot+SSe, the
// same pattern as questions: disconnecting only unsubscribes, an
// explicit stop is separate, and subscribing (or reconnecting) never
// triggers a POST or any provider work.
func (a *AtlasAPI) detailEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	job, err := a.detail.Snapshot(r.Context(), who, r.PathValue("id"))
	if err != nil || job.WorkID != scope.WorkID || job.SessionID != scope.ID {
		if err == nil {
			err = store.ErrNotFound
		}
		fail(w, err)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	detach := context.AfterFunc(a.detail.Context(), cancel)
	defer detach()
	// Re-check the captured scope generation before every frame: a
	// limit change mid-stream stops delivery, mirroring questions.
	wrapped := detailScopedWriter{
		ResponseWriter: w,
		cancel:         cancel,
		check: func() error {
			_, err := a.detail.Snapshot(ctx, who, job.ID)
			return err
		},
	}
	b := a.detail.BrokerForJob(job)
	b.ServeTopicSnapshot(wrapped, r.WithContext(ctx), job.ID)
}

// detailScopedWriter re-checks the job's scope generation before
// every frame (a limit change mid-stream stops delivery) and ends
// the subscription after the terminal frame, mirroring the question
// stream writer.
type detailScopedWriter struct {
	http.ResponseWriter
	check  func() error
	cancel context.CancelFunc
}

func (w detailScopedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w detailScopedWriter) Write(data []byte) (int, error) {
	if w.check != nil {
		if err := w.check(); err != nil {
			return 0, err
		}
	}
	n, err := w.ResponseWriter.Write(data)
	if err == nil && (bytes.HasPrefix(data, []byte("event: committed\n")) ||
		bytes.HasPrefix(data, []byte("event: failed\n")) ||
		bytes.HasPrefix(data, []byte("event: uncertain\n"))) {
		w.cancel()
	}
	return n, err
}

func (a *AtlasAPI) detailStop(w http.ResponseWriter, r *http.Request) {
	job, ok := a.detailJob(w, r)
	if !ok {
		return
	}
	who, _, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	if err := a.detail.Cancel(r.Context(), who, job.ID); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
