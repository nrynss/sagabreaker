package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"unicode/utf8"

	"github.com/nrynss/keel/gate"
	"github.com/nrynss/keel/wire"
	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/atlas"
	"github.com/nrynss/sagabreaker/internal/store"
)

// errProvisionClosed reports a start racing API Close: the dispatch
// was refused because this API is shutting down (mapped to the same
// 503 disabled receipt as an unconfigured admission).
var errProvisionClosed = errors.New("provision: api closed")

// Analysis provisioning (T8.2): get-or-create the analysis bound to
// one reading session so a fresh browser can open a work (imported or
// a stored public edition) and immediately use a real analysis_id for
// the atlas, recap and continuity reads — no operator-created
// analysis and no bundled fixture id. Provisioning itself never calls
// the provider; only an explicit start request dispatches the
// overview stage, through the shared admission gate at background
// (Extraction) priority, so a running extraction can never starve
// interactive questions: at the production Slots=2 wiring the
// admission gate reserves one slot for interactive classes
// (questions, recaps, selected-chapter detail), leaving background
// extraction the other. Zero-inference reads are unchanged: every
// atlas GET still serves stored projections only.

type provisionInput struct {
	Start bool `json:"start"`
}

// provisionResponse is the provisioning receipt. Extraction is one of:
// not_requested (row only), started (overview dispatch accepted),
// running (a dispatch for this scope is already in flight),
// committed (overview already committed at this scope), uncertain
// (the overview stage holds an unconfirmed attempt; nothing was
// dispatched and nothing will replay it until reconciliation), disabled
// (start requested but no admission-backed extraction is configured
// or this API is closed; the analysis is still provisioned and reads
// stay partial).
type provisionResponse struct {
	AnalysisID string `json:"analysis_id"`
	WorkID     string `json:"work_id"`
	SessionID  string `json:"session_id"`
	Created    bool   `json:"created"`
	Extraction string `json:"extraction"`
}

// protectProvision splits provisioning by intent (T9.4): a
// start:false request only creates/returns the analysis row — zero
// inference, browsing — so it is rate-limited but never needs a
// passcode or an account. A start:true request can dispatch paid
// extraction, so it goes through the work-aware paid gate (public
// work or work owner by rate limit alone; everyone else needs the
// configured passcode, else the gate's 403 passcode_required
// envelope). Exactly one limiter runs per request: the branch is
// chosen by peeking at the restored request body, and the strict
// validation (media type, unknown fields, size) still happens
// inside provisionAnalysis on whichever branch admitted it.
func protectProvision(auth *AuthService, db *store.Store, passcode string, g *gate.Gate, rule gate.Rule, next http.Handler) (http.Handler, error) {
	if g == nil {
		return next, nil
	}
	paid, err := protectPaid(auth, db, passcode, g, rule, next)
	if err != nil {
		return nil, err
	}
	limited, err := limiterOnlyHandler(rule, next)
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if provisionWantsStart(r) {
			paid.ServeHTTP(w, r)
			return
		}
		limited.ServeHTTP(w, r)
	}), nil
}

// readAndRestoreBody reads the request body (bounded like the
// handlers' own 32 KiB limit, plus one byte so oversize is
// detectable) and restores it for the real handler. It returns nil
// for a bodyless request. Gate probes use it to inspect a request
// without consuming it.
func readAndRestoreBody(r *http.Request) []byte {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 32<<10+1))
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	if err != nil {
		return nil
	}
	return raw
}

// provisionWantsStart reports whether the request body asks to start
// extraction. Anything unparseable, empty or oversize counts as
// not-a-start and the handler's strict validation answers for it on
// the rate-limited branch.
func provisionWantsStart(r *http.Request) bool {
	raw := readAndRestoreBody(r)
	if len(raw) == 0 || len(raw) > 32<<10 || !utf8.Valid(raw) {
		return false
	}
	var in provisionInput
	if json.Unmarshal(raw, &in) != nil {
		return false
	}
	return in.Start
}

// provisionAnalysis handles POST /works/{work}/sessions/{session}/analyses.
// (owner, session, through) come from the authenticated cookie and
// the stored reading session exactly like every other atlas route: a
// foreign session, a cross-work session and a non-owner's private
// work are indistinguishable 404s, and a through field in the body is
// an unknown field (400), never consulted. The body may be empty or
// {"start": bool}; start defaults to false so merely opening a book
// never spends inference. Repeating the call for the same session
// returns the same analysis (created=false); concurrent calls
// converge on one row through the store's (owner, session, work)
// unique index. Status is 201 when this call created the row, 200
// when it returned the existing one. A start request with extraction
// disabled answers 503 with this same receipt plus the shared error
// object, so the client still learns the provisioned analysis_id
// while reads remain partial.
func (a *AtlasAPI) provisionAnalysis(w http.ResponseWriter, r *http.Request) {
	raw, err := readBody(w, r, 32<<10)
	if err != nil {
		fail(w, err)
		return
	}
	start := false
	if len(raw) > 0 {
		kind, params, merr := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if merr != nil || kind != "application/json" || !validCharset(params) || r.Header.Get("Content-Encoding") != "" {
			_ = wire.WriteError(w, 415, "unsupported", "Send a UTF-8 JSON provisioning request.", nil)
			return
		}
		var in provisionInput
		if decode(raw, &in) != nil {
			fail(w, invalid)
			return
		}
		start = in.Start
	}
	who, scope, ok := a.sessionScope(w, r)
	if !ok {
		return
	}
	analysisID, created, err := a.db.ProvisionAnalysis(r.Context(), who, scope.WorkID, scope.ID)
	if err != nil {
		fail(w, err)
		return
	}
	out := provisionResponse{
		AnalysisID: analysisID, WorkID: scope.WorkID, SessionID: scope.ID,
		Created: created, Extraction: "not_requested",
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	if start {
		// Committed-before-disabled: an already-committed overview
		// reports 200 "committed" even when extraction is disabled or
		// this API is closed — only uncommitted starts funnel to the
		// 503 disabled receipt.
		stageStatus, serr := a.overviewStageStatus(r.Context(), who, scope, analysisID)
		if serr != nil {
			fail(w, serr)
			return
		}
		if stageStatus == store.StageCommitted {
			out.Extraction = "committed"
			if a.extractionEnabled && a.atlas != nil && !a.provisionClosed() {
				a.kickExtraStages(r.Context(), who, scope, analysisID)
			}
			respond(w, status, out)
			return
		}
		if !a.extractionEnabled || a.atlas == nil || a.provisionClosed() {
			out.Extraction = "disabled"
			writeProvisionDisabled(w, out)
			return
		}
		state, kerr := a.kickOverview(r.Context(), who, scope, analysisID)
		if errors.Is(kerr, errProvisionClosed) {
			out.Extraction = "disabled"
			writeProvisionDisabled(w, out)
			return
		}
		if kerr != nil {
			fail(w, kerr)
			return
		}
		out.Extraction = state
	}
	respond(w, status, out)
}

// writeProvisionDisabled answers a start request when no
// admission-backed extraction is configured: 503 disabled, but with
// the provision receipt merged in so the analysis_id is never lost.
func writeProvisionDisabled(w http.ResponseWriter, out provisionResponse) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"analysis_id": out.AnalysisID,
		"work_id":     out.WorkID,
		"session_id":  out.SessionID,
		"created":     out.Created,
		"extraction":  out.Extraction,
		"error":       map[string]string{"code": "disabled", "message": "Extraction is disabled."},
	})
}

// provisionClosed reports whether Close has begun (no new overview
// dispatch may start; start:false receipts remain readable).
func (a *AtlasAPI) provisionClosed() bool {
	a.pmu.Lock()
	defer a.pmu.Unlock()
	return a.pclosed
}

// kickOverview dispatches (or reports) the overview stage for one
// provisioned analysis at the session's current scope.
//
// Decision order matters (T8.2 remediation): a durable
// running/validated stage row is NOT proof a dispatch is live — a
// crash between SetStageValidated and publish, a Close mid-flight or
// a scope race can strand such a row forever. So the in-flight
// registry is consulted first among the dispatch decisions: only a
// live goroutine for this (analysis, session, scope generation)
// reports "running". With no live dispatch we dispatch (unless the
// stage is committed or uncertain, below) and let Stages.Run
// reconcile the residue for free: a validated row replays and commits
// with no provider call, a pending-charge attempt reports uncertain
// without spending, and a cross-generation row rebinds. An uncertain
// stage (unconfirmed billing) is reported as "uncertain" and never
// redispatched here — reconciliation must resolve it first.
//
// The dispatch runs atlas.Service.Run — which opens the reader view
// so the provider only ever sees the permitted prefix — on a
// process-local goroutine scoped to this API's lifetime, the same
// pattern as detail promotion: the stage row and any committed
// projection are durable, only the in-flight handle is local, and a
// restart simply re-provisions with start to redispatch (stage-cache
// and validated-row replay make that free when the work already
// landed). The goroutine's failure is not lost: it lands on the
// durable stage row (failed/uncertain) and is reported by the atlas
// stage statuses, exactly like a detail job's failure is reported by
// its snapshot. Concurrent starts coalesce on the inflight key; the
// stage machinery coalesces again per cache key beneath it (which is
// what lets two readers' fresh analyses for one public whole-work
// overview share a single provider call).
// overviewStageStatus returns the durable overview stage status for
// this analysis at the scope's effective limit ("" when no row
// exists is impossible here — StageStatuses always reports the known
// stages, pending when absent). Pure store read: no provider call,
// no dispatch decision.
func (a *AtlasAPI) overviewStageStatus(ctx context.Context, owner string, scope store.ReadingScope, analysisID string) (string, error) {
	statuses, err := a.detail.StageStatuses(ctx, owner, analysisID, scope)
	if err != nil {
		return "", err
	}
	for _, st := range statuses {
		if st.Stage == atlas.StageName {
			return st.Status, nil
		}
	}
	return store.StagePending, nil
}

type stageRun struct {
	current string
	next    string
}

func (a *AtlasAPI) kickOverview(ctx context.Context, owner string, scope store.ReadingScope, analysisID string) (string, error) {
	status, err := a.overviewStageStatus(ctx, owner, scope, analysisID)
	if err != nil {
		return "", err
	}
	if status == store.StageCommitted {
		return "committed", nil
	}
	uncertain := status == store.StageUncertain
	key := analysisID + "\x00" + scope.ID + "\x00" + scopeCacheSuffix(scope)
	a.pmu.Lock()
	if a.pclosed {
		a.pmu.Unlock()
		return "", errProvisionClosed
	}
	if _, dup := a.inflight[key]; dup {
		a.pmu.Unlock()
		return "running", nil
	}
	if uncertain {
		a.pmu.Unlock()
		return "uncertain", nil
	}
	a.inflight[key] = &stageRun{current: atlas.StageName}
	a.pwg.Add(1)
	a.pmu.Unlock()

	go func() {
		defer a.pwg.Done()
		defer func() {
			a.pmu.Lock()
			delete(a.inflight, key)
			a.pmu.Unlock()
		}()
		runCtx, cancel := context.WithCancel(a.pctx)
		defer cancel()
		if _, ok, err := a.atlas.ExtraStagesEligible(runCtx, owner, scope.ID); err == nil && ok && len(extraStageOrder) > 0 {
			a.setLiveStage(key, atlas.StageName, extraStageOrder[0])
		}
		if _, err := a.atlas.Run(runCtx, owner, analysisID, scope.ID); err != nil {
			return
		}
		a.runExtraStages(runCtx, key, owner, scope, analysisID)
	}()
	return "started", nil
}

func (a *AtlasAPI) setLiveStage(key, current, next string) {
	a.pmu.Lock()
	defer a.pmu.Unlock()
	if r, ok := a.inflight[key]; ok {
		r.current = current
		r.next = next
	}
}

// stageNeedsWholeRun reports whether stage still needs background work at
// effective == 0. A whole-range row settles it as before: already committed,
// failed, or uncertain rows (including pending attempts) are not automatically
// re-run. A stage read in parts is done when committed part rows cover every
// chapter; a missing or failed part is retried (committed parts replay free),
// while an uncertain part waits for reconciliation.
func (a *AtlasAPI) stageNeedsWholeRun(ctx context.Context, owner, analysisID, stage string, totalChapters int) (bool, error) {
	rows, err := a.db.StageJobs(ctx, owner, analysisID, 0)
	if err != nil {
		return false, err
	}
	covered := make(map[[2]int]bool)
	for _, row := range rows {
		switch row.Stage {
		case stage:
			if row.RangeLo != 1 || row.RangeHi != totalChapters {
				continue
			}
			if row.Revision > 0 || row.Status == store.StageUncertain || row.Status == store.StageFailed {
				return false, nil
			}
			pending, perr := a.db.HasPendingAttempt(ctx, owner, row.ID)
			if perr != nil {
				return false, perr
			}
			if pending {
				return false, nil
			}
		case atlas.PartStage(stage):
			if row.Revision > 0 {
				covered[[2]int{row.RangeLo, row.RangeHi}] = true
			} else if row.Status == store.StageUncertain {
				return false, nil
			}
		}
	}
	for at := 1; at <= totalChapters; {
		next := at
		for span := range covered {
			if span[0] <= at && at <= span[1] && span[1]+1 > next {
				next = span[1] + 1
			}
		}
		if next == at {
			return true, nil
		}
		at = next
	}
	return false, nil
}

// extraStageOrder is the order whole-book stages run in after the
// overview: illustrations first, because it needs only the overview's
// cast (not scenes) and the drawings are ready early; then scenes,
// beats and continuity (continuity reads the stored scenes).
var extraStageOrder = []string{atlas.IllustrationsStageName, atlas.ScenesStageName, atlas.BeatsStageName, atlas.ContinuityStageName}

// planExtraStages lists, in run order, the whole-book stages this
// reading still needs. Only whole-book readings run them; a text too
// long for one call is read in parts by each stage.
func (a *AtlasAPI) planExtraStages(ctx context.Context, owner, analysisID string, scope store.ReadingScope) (totalChapters int, need []string) {
	chapters, ok, err := a.atlas.ExtraStagesEligible(ctx, owner, scope.ID)
	if err != nil || !ok {
		return 0, nil
	}
	for _, stage := range extraStageOrder {
		if yes, err := a.stageNeedsWholeRun(ctx, owner, analysisID, stage, chapters); err == nil && yes {
			need = append(need, stage)
		}
	}
	return chapters, need
}

func (a *AtlasAPI) runExtraStages(ctx context.Context, key, owner string, scope store.ReadingScope, analysisID string) {
	chapters, need := a.planExtraStages(ctx, owner, analysisID, scope)
	if chapters == 0 {
		return
	}
	for i, stage := range need {
		if ctx.Err() != nil {
			return
		}
		next := ""
		if i+1 < len(need) {
			next = need[i+1]
		}
		a.setLiveStage(key, stage, next)
		// A failed stage does not stop the others: each is
		// committed or failed on its own.
		switch stage {
		case atlas.IllustrationsStageName:
			_, _ = a.atlas.RunIllustrations(ctx, owner, analysisID, scope.ID, atlas.IllustrationsRequest{RangeLo: 1, RangeHi: chapters})
		case atlas.ScenesStageName:
			// A thin part is an alert, not a stop: the kept scenes are
			// already committed and the chain continues. Discarding the
			// error would lose the only report of it, so record it in the
			// server log (ids and counts only, never book text).
			_, err := a.atlas.RunScenes(ctx, owner, analysisID, scope.ID, atlas.ScenesRequest{RangeLo: 1, RangeHi: chapters})
			if ctx.Err() == nil {
				warnStage(atlas.ScenesStageName, scope, analysisID, err)
			}
		case atlas.BeatsStageName:
			_, _ = a.atlas.RunDetail(ctx, owner, analysisID, scope.ID, atlas.DetailRequest{
				RangeLo: 1, RangeHi: chapters, Task: analysis.Extraction,
			})
		case atlas.ContinuityStageName:
			_, _ = a.atlas.RunContinuity(ctx, owner, analysisID, scope.ID, atlas.ContinuityRequest{
				RangeLo: 1, RangeHi: chapters,
			})
		}
	}
}

// warnStage records a stage error the chain deliberately continues past
// (a part that kept fewer scenes than Savant returned, for example). Its
// kept work is already committed, so this is a warning, not a failure:
// ids and the stage's own message only, never book text.
func warnStage(stage string, scope store.ReadingScope, analysisID string, err error) {
	if err == nil {
		return
	}
	slog.Warn("atlas stage reported a problem",
		"stage", stage, "work", scope.WorkID, "analysis_id", analysisID, "error", err)
}

func (a *AtlasAPI) kickExtraStages(ctx context.Context, owner string, scope store.ReadingScope, analysisID string) {
	chapters, need := a.planExtraStages(ctx, owner, analysisID, scope)
	if chapters == 0 || len(need) == 0 {
		return
	}
	first, next := need[0], ""
	if len(need) > 1 {
		next = need[1]
	}
	key := analysisID + "\x00" + scope.ID + "\x00" + scopeCacheSuffix(scope)
	a.pmu.Lock()
	if a.pclosed {
		a.pmu.Unlock()
		return
	}
	if _, dup := a.inflight[key]; dup {
		a.pmu.Unlock()
		return
	}
	a.inflight[key] = &stageRun{current: first, next: next}
	a.pwg.Add(1)
	a.pmu.Unlock()

	go func() {
		defer a.pwg.Done()
		defer func() {
			a.pmu.Lock()
			delete(a.inflight, key)
			a.pmu.Unlock()
		}()
		runCtx, cancel := context.WithCancel(a.pctx)
		defer cancel()
		a.runExtraStages(runCtx, key, owner, scope, analysisID)
	}()
}

// liveStage reports the active stage run for this analysis and scope.
func (a *AtlasAPI) liveStage(analysisID string, scope store.ReadingScope) (stageRun, bool) {
	a.pmu.Lock()
	defer a.pmu.Unlock()
	r, live := a.inflight[analysisID+"\x00"+scope.ID+"\x00"+scopeCacheSuffix(scope)]
	if !live || r == nil {
		return stageRun{}, false
	}
	return *r, true
}

// showRunning corrects the active stage's status while its extraction is live.
// The stored rows alone cannot tell a call in progress from one whose outcome
// was lost: both have an open charge, which reads as "uncertain". A reader told
// "uncertain" stops waiting for an atlas that is on its way.
func showRunning(stages []analysis.StageStatus, live stageRun) {
	target := live.current
	if live.next != "" {
		for _, st := range stages {
			if st.Stage != live.current {
				continue
			}
			if st.Status == store.StageCommitted ||
				(live.current != atlas.StageName && st.Status == store.StageFailed) {
				target = live.next
			}
			break
		}
	}
	for i := range stages {
		st := &stages[i]
		if st.Stage != target || st.Status == store.StageCommitted {
			continue
		}
		st.Status = store.StageRunning
		for j := range st.Parts {
			if st.Parts[j].Status == store.StageUncertain {
				st.Parts[j].Status = store.StageRunning
			}
		}
	}
}

// scopeCacheSuffix distinguishes scope generations in the inflight
// key without importing the scope-hash internals here.
func scopeCacheSuffix(scope store.ReadingScope) string {
	return scope.CacheKey()
}
