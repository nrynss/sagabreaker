package analysis

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nrynss/keel/id"
	"github.com/nrynss/keel/stream"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

// This file is the T4.5 selected-chapter detail layer: an idempotent,
// coalescing promoter in front of a caller-supplied detail runner, a
// pure mention resolver for early answers, stage-status aggregation
// for partial atlas projections, and a guarded stage publication that
// binds (owner, analysis, session scope) before anything can commit.
// It deliberately imports neither reader nor atlas: reader already
// imports this package, and atlas builds the runner this layer calls
// (see the HTTP layer, which wires atlas.Service.RunDetail with the
// SelectedChapter task). The runner is the only path that can reach a
// provider, it runs at most once per semantic request, and every read
// path here (Snapshot, StageStatuses, ResolveMentions) is store- or
// pure-local work with no provider call.
//
// Scope discipline (the T4.2 reviewer footgun): every entry point
// takes a store.ReadingScope derived by the caller from the
// authenticated session — never a client-supplied through/owner —
// re-reads the current scope from the store, and rejects a stale or
// foreign binding before doing work. A through value read from a
// request is never consulted anywhere in this file.

// ErrDetailConflict reports an idempotency key reused with a different
// request payload.
var ErrDetailConflict = errors.New("analysis: detail idempotency key conflict")

// ErrDetailBusy reports that the promoter's bound on concurrent
// distinct detail jobs is exhausted. A retry of an existing job is
// never busy.
var ErrDetailBusy = errors.New("analysis: detail queue unavailable")

// Detail job statuses. Queued and running are the only non-terminal
// states; committed, failed and uncertain are terminal and are the
// event names published on the job's stream topic.
const (
	DetailQueued    = "queued"
	DetailRunning   = "running"
	DetailCommitted = "committed"
	DetailFailed    = "failed"
	DetailUncertain = "uncertain"
)

// DetailTerminal reports whether a detail status will never change
// again within this process.
func DetailTerminal(status string) bool {
	switch status {
	case DetailCommitted, DetailFailed, DetailUncertain:
		return true
	}
	return false
}

// SelectedDetailRequest is one promotion request. Exactly one
// selection is required: Chapter (a single selected chapter, promoted
// as the range [chapter, chapter] when no explicit range is given),
// an explicit RangeLo/RangeHi pair, or ParentBeatID (the atlas runner
// resolves its default range from the parent at the session limit).
type SelectedDetailRequest struct {
	AnalysisID   string
	Chapter      int
	ParentBeatID string
	RangeLo      int
	RangeHi      int
	// QuoteRuleRestated and MaxItems are optional beats request
	// variations (issue #150): restate the quote rule at the end of the
	// task text, and bound the beats accepted from the call. MaxItems 0
	// means the stage default; both variations mark the stage key so a
	// retry never replays the failed answer.
	QuoteRuleRestated bool
	MaxItems          int
}

// DetailRunRequest is what the promoter hands its runner. RangeLo/
// RangeHi are the resolved explicit range, or zero when the runner
// must resolve defaults from ParentBeatID at the session limit.
// QuoteRuleRestated and MaxItems are passed through unchanged.
type DetailRunRequest struct {
	AnalysisID        string
	SessionID         string
	Chapter           int
	ParentBeatID      string
	RangeLo           int
	RangeHi           int
	QuoteRuleRestated bool
	MaxItems          int
}

// DetailRunResult receipts a finished runner call: the durable stage
// row it committed and the analysis revision that commit produced.
type DetailRunResult struct {
	StageJobID string
	Revision   int64
}

// DetailRunner executes one selected-chapter detail stage. The HTTP
// layer implements it over atlas.Service.RunDetail with
// Task=SelectedChapter, so admission, validation, evidence checks and
// recording all stay in the atlas/analysis stage machinery; this
// layer owns only idempotency, coalescing, lifetime and status.
type DetailRunner func(ctx context.Context, owner string, req DetailRunRequest) (DetailRunResult, error)

// DetailJob is the durable-shaped snapshot of one promotion. Revision
// is the job's own snapshot revision (it advances on every status
// transition and orders stream events); StageRevision is the analysis
// revision the committed stage published, zero until committed. The
// captured scope fields bind the job to the session generation that
// created it: once that session's limit moves, the job reads as
// missing (see Snapshot), mirroring question visibility.
type DetailJob struct {
	ID            string `json:"id"`
	AnalysisID    string `json:"analysis_id"`
	WorkID        string `json:"work_id"`
	SessionID     string `json:"session_id"`
	ScopeRevision int64  `json:"scope_revision"`
	Through       int    `json:"through_chapter"`
	Chapter       int    `json:"chapter,omitempty"`
	ParentBeatID  string `json:"parent_beat_id,omitempty"`
	RangeLo       int    `json:"range_lo"`
	RangeHi       int    `json:"range_hi"`
	// Optional beats request variations, echoed from the request
	// (omitted when unset).
	QuoteRuleRestated bool   `json:"quote_rule_restated,omitempty"`
	MaxItems          int    `json:"max_items,omitempty"`
	Status            string `json:"status"`
	Stage             string `json:"stage,omitempty"`
	StageJobID        string `json:"stage_job_id,omitempty"`
	StageRevision     int64  `json:"stage_revision,omitempty"`
	FailureCode       string `json:"failure_code,omitempty"`
	Revision          int64  `json:"revision"`

	owner       string
	fingerprint string
	scope       store.ReadingScope
	cancel      context.CancelFunc
}

// DetailService coalesces concurrent identical detail requests onto
// one runner call and replays idempotent retries onto the same job.
// The registry is process-local (like the question worker registry):
// after a restart a job handle no longer resolves, but its committed
// stage rows are durable and a retry POST replays through the stage
// cache with no provider call. Terminal jobs are retained for the
// life of the process up to a bounded window (see
// maxRetainedDetailJobs); eviction only ever drops terminal jobs.
type DetailService struct {
	db     *store.Store
	runner DetailRunner
	broker *stream.Broker
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	byID    map[string]*DetailJob
	byKey   map[string]*DetailJob // owner + idempotency key
	byWork  map[string]*DetailJob // semantic fingerprint
	order   []string              // job IDs in creation order, for eviction
	running int
	wg      sync.WaitGroup
	once    sync.Once
}

const (
	maxRunningDetailJobs  = 24
	maxRetainedDetailJobs = 2048
	maxMentionBytes       = 1 << 20
	// maxMentionPhraseTokens caps name/alias phrases the resolver will
	// match: longer cast names or aliases are ignored by resolution.
	maxMentionPhraseTokens = 8
	detailStageFailureKind = "beats"
)

// NewDetailService builds a promoter. A nil runner disables promotion
// (Enabled reports false) while reads remain available.
func NewDetailService(db *store.Store, runner DetailRunner) *DetailService {
	ctx, cancel := context.WithCancel(context.Background())
	return &DetailService{
		db: db, runner: runner, broker: stream.New(stream.Config{Buffer: 16, Replay: 1}),
		ctx: ctx, cancel: cancel,
		byID: make(map[string]*DetailJob), byKey: make(map[string]*DetailJob), byWork: make(map[string]*DetailJob),
	}
}

// Enabled reports whether promotion can dispatch work.
func (s *DetailService) Enabled() bool { return s != nil && s.runner != nil && s.db != nil }

// Context is the service lifetime context: subscriptions detach from
// it on Close, mirroring the question stream.
func (s *DetailService) Context() context.Context { return s.ctx }

// Close cancels in-flight runners and waits for them. It is safe to
// call more than once.
func (s *DetailService) Close() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		s.cancel()
		s.wg.Wait()
	})
}

func detailSnapshot(j *DetailJob) DetailJob {
	if j == nil {
		return DetailJob{}
	}
	out := *j
	out.cancel = nil
	return out
}

func (s *DetailService) publish(j DetailJob) {
	s.broker.Publish(j.ID, stream.Event{Name: j.Status, Data: j, Terminal: DetailTerminal(j.Status)})
}

// BrokerForJob returns the stream a subscriber should attach to for a
// job snapshot. A terminal job may have published before this
// subscriber arrived (or before a restart of the broker), so it is
// served from an isolated broker seeded with the terminal snapshot —
// the same pattern as terminal questions. Subscribing never starts
// work: this is a pure read of in-memory state.
func (s *DetailService) BrokerForJob(j DetailJob) *stream.Broker {
	if !DetailTerminal(j.Status) {
		return s.broker
	}
	b := stream.New(stream.Config{Retain: time.Minute, Replay: 1})
	b.Publish(j.ID, stream.Event{Name: j.Status, Data: j, Terminal: true})
	return b
}

// effectiveAndResolved maps a session scope to (stored effective
// limit, resolved limit): an explicit limit naming the last chapter
// is the whole work (0), exactly as the atlas services normalize it.
func effectiveAndResolved(ctx context.Context, db *store.Store, owner string, scope store.ReadingScope) (int, int, error) {
	doc, err := db.Document(ctx, owner, scope.WorkID)
	if err != nil {
		return 0, 0, err
	}
	resolved := len(doc.Chapters)
	if resolved < 1 {
		return 0, 0, store.ErrInvalid
	}
	if scope.Through != 0 {
		if scope.Through > resolved {
			return 0, 0, store.ErrInvalid
		}
		if scope.Through == resolved {
			return 0, resolved, nil
		}
		return scope.Through, scope.Through, nil
	}
	return 0, resolved, nil
}

// validatePromotionRange resolves and bounds a selection against the
// resolved limit. It returns the range to key and (for the runner)
// to run: a selected chapter defaults to its single-chapter range; a
// bare parent beat keeps zero bounds for the runner to resolve, but
// its chapter default is still validated through the semantic key.
func validatePromotionRange(req SelectedDetailRequest, resolved int) (lo, hi int, err error) {
	if req.Chapter < 0 || req.RangeLo < 0 || req.RangeHi < 0 || resolved < 1 {
		return 0, 0, store.ErrInvalid
	}
	if req.Chapter > resolved {
		return 0, 0, store.ErrInvalid
	}
	if req.RangeLo == 0 && req.RangeHi == 0 {
		switch {
		case req.Chapter > 0:
			return req.Chapter, req.Chapter, nil
		case strings.TrimSpace(req.ParentBeatID) != "":
			return 0, 0, nil
		default:
			return 0, 0, store.ErrInvalid
		}
	}
	if req.RangeLo < 1 || req.RangeHi < req.RangeLo || req.RangeHi > resolved {
		return 0, 0, store.ErrInvalid
	}
	if req.Chapter > 0 && (req.Chapter < req.RangeLo || req.Chapter > req.RangeHi) {
		return 0, 0, store.ErrInvalid
	}
	return req.RangeLo, req.RangeHi, nil
}

// rawSelection maps a request to its selection range without bounds
// validation: an explicit range wins, a selected chapter becomes its
// single-chapter range, a bare parent keeps zero bounds. For every
// bounds-valid request rawSelection equals validatePromotionRange's
// result, so a raw fingerprint and an effective fingerprint coincide
// exactly when the payload is valid.
func rawSelection(req SelectedDetailRequest) (int, int) {
	if req.RangeLo != 0 || req.RangeHi != 0 {
		return req.RangeLo, req.RangeHi
	}
	if req.Chapter > 0 {
		return req.Chapter, req.Chapter
	}
	return 0, 0
}

// detailFingerprint identifies a semantic detail request by its
// effective selection only — resolved range, trimmed parent beat and the
// normalized beats variations — plus owner, analysis and the full session
// scope generation. The raw Chapter encoding deliberately does not
// participate: chapter=2 and range 2–2 are the same request and converge
// on one job. An explicit default item bound normalizes to the omitted
// one, so it is the same request too.
func detailFingerprint(owner string, scope store.ReadingScope, analysisID string, lo, hi int, parentBeatID string, quoteRuleRestated bool, maxItems int) string {
	if maxItems >= store.MaxDetailBeats {
		maxItems = 0
	}
	h := sha256.New()
	for _, p := range []string{owner, analysisID, scope.CacheKey(),
		fmt.Sprintf("%d:%d:%t:%d:%s", lo, hi, quoteRuleRestated, maxItems, strings.TrimSpace(parentBeatID))} {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Promote registers (or replays) one selected-chapter detail job.
// scope MUST be the store scope derived from the authenticated
// session by the caller; it is re-read and compared here, and the
// analysis must belong to the scope's work — a foreign analysis or a
// cross-work binding is store.ErrNotFound, indistinguishable from a
// missing analysis. The same idempotency key with a different payload
// is ErrDetailConflict; the same semantic request under any key (or
// no concurrent twin) coalesces onto the existing job while it is
// retained. The runner, when it runs, runs exactly once per semantic
// request in this process — and the stage machinery beneath it
// coalesces again per stage row across processes and retries. One
// exception: a same-key retry landing on a terminally *failed* job
// mints a fresh job (and replaces the key mapping) instead of
// replaying the failure forever; committed, queued/running and
// uncertain jobs still replay identically.
func (s *DetailService) Promote(ctx context.Context, owner string, scope store.ReadingScope, req SelectedDetailRequest, key string) (DetailJob, bool, error) {
	if s == nil || s.db == nil || s.runner == nil {
		return DetailJob{}, false, store.ErrInvalid
	}
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(scope.ID) == "" ||
		strings.TrimSpace(scope.WorkID) == "" || scope.Owner != owner || scope.Revision < 1 ||
		strings.TrimSpace(req.AnalysisID) == "" || strings.TrimSpace(key) == "" ||
		len(key) > 256 || !utf8.ValidString(key) ||
		req.MaxItems < 0 || req.MaxItems > store.MaxDetailBeats {
		return DetailJob{}, false, store.ErrInvalid
	}
	current, err := s.db.Scope(ctx, owner, scope.ID)
	if err != nil {
		return DetailJob{}, false, err
	}
	if current != scope {
		return DetailJob{}, false, store.ErrStaleScope
	}
	snap, err := s.db.Snapshot(ctx, owner, req.AnalysisID)
	if err != nil {
		return DetailJob{}, false, err
	}
	if snap.WorkID != scope.WorkID {
		// An analysis for a different work can never publish into
		// this session's snapshot; do not confirm the binding.
		return DetailJob{}, false, store.ErrNotFound
	}
	_, resolved, err := effectiveAndResolved(ctx, s.db, owner, scope)
	if err != nil {
		return DetailJob{}, false, err
	}
	// A contradictory selection (chapter encoded outside an
	// also-encoded range) is invalid even when its raw range would
	// replay an existing job: check it before the by-key replay hit
	// below so it can never silently return that job.
	if req.Chapter != 0 && req.RangeLo != 0 && req.RangeHi != 0 &&
		(req.Chapter < req.RangeLo || req.Chapter > req.RangeHi) {
		return DetailJob{}, false, store.ErrInvalid
	}
	rawLo, rawHi := rawSelection(req)
	rawFP := detailFingerprint(owner, scope, req.AnalysisID, rawLo, rawHi, req.ParentBeatID, req.QuoteRuleRestated, req.MaxItems)
	keyScope := owner + "\x00" + key

	s.mu.Lock()
	// Key-conflict detection precedes range-bounds validation (after
	// the scope and snapshot/analysis binding above): a reused key
	// naming a different selection is a conflict even when the new
	// payload is itself invalid (e.g. chapter beyond the limit),
	// because the raw fingerprint is computed without bounds checks
	// and coincides with the effective fingerprint for valid payloads.
	if existing, ok := s.byKey[keyScope]; ok {
		if existing.fingerprint != rawFP {
			s.mu.Unlock()
			return DetailJob{}, false, ErrDetailConflict
		}
		if existing.Status != DetailFailed {
			// Committed, queued/running and uncertain jobs replay
			// identically under their key (an uncertain outcome is
			// never replayed into a new dispatch).
			out := detailSnapshot(existing)
			s.mu.Unlock()
			return out, false, nil
		}
		// Terminal failed: fall through and mint a fresh job,
		// replacing this key's mapping at creation below (T9.3 r3).
		// A deterministic client key (session+revision+chapter)
		// must be able to retry after a failure instead of trapping
		// on the failed job forever — the same semantics a new key
		// already had via the byWork branch below. The failed job
		// stays reachable by its own id until eviction.
	}
	lo, hi, err := validatePromotionRange(req, resolved)
	if err != nil {
		s.mu.Unlock()
		return DetailJob{}, false, err
	}
	fp := detailFingerprint(owner, scope, req.AnalysisID, lo, hi, req.ParentBeatID, req.QuoteRuleRestated, req.MaxItems)
	if existing, ok := s.byWork[fp]; ok && DetailTerminal(existing.Status) && existing.Status != DetailCommitted {
		// Failed/uncertain jobs stay reachable by their own
		// idempotency key above, but a new key starts a fresh job
		// instead of coalescing forever onto the terminal failure:
		// failed stages are retryable, and the stage machinery still
		// refuses to dispatch over an unconfirmed attempt.
		delete(s.byWork, fp)
	} else if existing, ok := s.byWork[fp]; ok {
		// Converge a concurrent twin (another tab, a retry without
		// its key) onto the one job, and bind this key to it so a
		// later retry with the same key replays identically.
		s.byKey[keyScope] = existing
		out := detailSnapshot(existing)
		s.mu.Unlock()
		return out, false, nil
	}
	if s.ctx.Err() != nil {
		// Closed services dispatch nothing new; replay of an
		// existing job above remains a pure read.
		s.mu.Unlock()
		return DetailJob{}, false, ErrDetailBusy
	}
	if s.running >= maxRunningDetailJobs {
		s.mu.Unlock()
		return DetailJob{}, false, ErrDetailBusy
	}
	ref, err := id.New()
	if err != nil {
		s.mu.Unlock()
		return DetailJob{}, false, err
	}
	runCtx, cancel := context.WithCancel(s.ctx)
	job := &DetailJob{
		ID: ref, AnalysisID: req.AnalysisID, WorkID: scope.WorkID, SessionID: scope.ID,
		ScopeRevision: scope.Revision, Through: scope.Through,
		Chapter: req.Chapter, ParentBeatID: strings.TrimSpace(req.ParentBeatID),
		RangeLo: lo, RangeHi: hi, QuoteRuleRestated: req.QuoteRuleRestated, MaxItems: req.MaxItems,
		Status: DetailQueued, Stage: detailStageFailureKind,
		Revision: 1, owner: owner, fingerprint: fp, scope: scope, cancel: cancel,
	}
	s.byID[ref] = job
	s.byKey[keyScope] = job
	s.byWork[fp] = job
	s.order = append(s.order, ref)
	s.running++
	s.evictLocked()
	queued := detailSnapshot(job)
	s.mu.Unlock()

	s.publish(queued)
	s.wg.Go(func() {
		s.run(runCtx, job, DetailRunRequest{
			AnalysisID: req.AnalysisID, SessionID: scope.ID, Chapter: req.Chapter,
			ParentBeatID: job.ParentBeatID, RangeLo: lo, RangeHi: hi,
			QuoteRuleRestated: req.QuoteRuleRestated, MaxItems: req.MaxItems,
		})
	})
	return queued, true, nil
}

// CommittedReplay reports the already-committed job for this exact
// detail selection, if one exists — the zero-inference replay the
// HTTP layer serves before any passcode gate (T9.4). It applies the
// same binding discipline as Promote (current scope re-read,
// analysis-work binding, contradictory-selection rejection,
// idempotency-key conflict) but dispatches nothing: only a
// committed in-memory job for the same idempotency key or the same
// semantic fingerprint (resolved range + parent beat) replays. A
// durable beats stage row alone is NOT proof of replayability for
// this selection — a parent-beat selection and a chapter selection
// can commit stage rows over the same range under different cache
// keys — so after a restart (no surviving job handle) the normal
// promote path runs and its runner replays the committed stage at
// zero provider calls. A queued/running/failed/uncertain selection
// is not a committed replay: ok is false with no error, and the
// caller falls through to the normal promote path. An invalid
// selection (range outside the resolved limit) is likewise not
// replayable.
func (s *DetailService) CommittedReplay(ctx context.Context, owner string, scope store.ReadingScope, req SelectedDetailRequest, key string) (DetailJob, bool, error) {
	if s == nil || s.db == nil || s.runner == nil {
		return DetailJob{}, false, store.ErrInvalid
	}
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(scope.ID) == "" ||
		strings.TrimSpace(scope.WorkID) == "" || scope.Owner != owner || scope.Revision < 1 ||
		strings.TrimSpace(req.AnalysisID) == "" || strings.TrimSpace(key) == "" ||
		len(key) > 256 || !utf8.ValidString(key) ||
		req.MaxItems < 0 || req.MaxItems > store.MaxDetailBeats {
		return DetailJob{}, false, store.ErrInvalid
	}
	current, err := s.db.Scope(ctx, owner, scope.ID)
	if err != nil {
		return DetailJob{}, false, err
	}
	if current != scope {
		return DetailJob{}, false, store.ErrStaleScope
	}
	snap, err := s.db.Snapshot(ctx, owner, req.AnalysisID)
	if err != nil {
		return DetailJob{}, false, err
	}
	if snap.WorkID != scope.WorkID {
		return DetailJob{}, false, store.ErrNotFound
	}
	_, resolved, err := effectiveAndResolved(ctx, s.db, owner, scope)
	if err != nil {
		return DetailJob{}, false, err
	}
	if req.Chapter != 0 && req.RangeLo != 0 && req.RangeHi != 0 &&
		(req.Chapter < req.RangeLo || req.Chapter > req.RangeHi) {
		return DetailJob{}, false, store.ErrInvalid
	}
	lo, hi, verr := validatePromotionRange(req, resolved)
	if verr != nil {
		return DetailJob{}, false, nil
	}
	fp := detailFingerprint(owner, scope, req.AnalysisID, lo, hi, req.ParentBeatID, req.QuoteRuleRestated, req.MaxItems)
	rawLo, rawHi := rawSelection(req)
	rawFP := detailFingerprint(owner, scope, req.AnalysisID, rawLo, rawHi, req.ParentBeatID, req.QuoteRuleRestated, req.MaxItems)
	keyScope := owner + "\x00" + key

	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.byKey[keyScope]; ok {
		if existing.fingerprint != rawFP {
			return DetailJob{}, false, ErrDetailConflict
		}
		if existing.Status == DetailCommitted {
			return detailSnapshot(existing), true, nil
		}
	}
	if existing, ok := s.byWork[fp]; ok && existing.Status == DetailCommitted {
		s.byKey[keyScope] = existing
		return detailSnapshot(existing), true, nil
	}
	return DetailJob{}, false, nil
}

// evictLocked drops oldest terminal jobs past the retention bound.
// Caller holds s.mu. Running and queued jobs are never evicted, so
// the bound is soft under load.
func (s *DetailService) evictLocked() {
	for len(s.byID) > maxRetainedDetailJobs {
		evicted := false
		for i, ref := range s.order {
			job := s.byID[ref]
			if job == nil || !DetailTerminal(job.Status) {
				continue
			}
			delete(s.byID, ref)
			if s.byWork[job.fingerprint] == job {
				delete(s.byWork, job.fingerprint)
			}
			for k, v := range s.byKey {
				if v == job {
					delete(s.byKey, k)
				}
			}
			s.order = append(s.order[:i], s.order[i+1:]...)
			evicted = true
			break
		}
		if !evicted {
			return
		}
	}
}

func (s *DetailService) transition(job *DetailJob, mutate func(*DetailJob)) DetailJob {
	s.mu.Lock()
	mutate(job)
	job.Revision++
	out := detailSnapshot(job)
	s.mu.Unlock()
	s.publish(out)
	return out
}

func (s *DetailService) run(ctx context.Context, job *DetailJob, req DetailRunRequest) {
	defer func() {
		s.mu.Lock()
		s.running--
		s.mu.Unlock()
	}()
	s.transition(job, func(j *DetailJob) { j.Status = DetailRunning })
	res, err := s.runner(ctx, job.owner, req)
	if err != nil {
		code := detailFailureCode(err)
		status := DetailFailed
		if errors.Is(err, ErrUncertain) {
			status = DetailUncertain
		}
		s.transition(job, func(j *DetailJob) {
			j.Status = status
			j.FailureCode = code
		})
		return
	}
	s.transition(job, func(j *DetailJob) {
		j.Status = DetailCommitted
		j.StageJobID = res.StageJobID
		j.StageRevision = res.Revision
	})
}

func detailFailureCode(err error) string {
	switch {
	case errors.Is(err, ErrUncertain):
		return "uncertain"
	case errors.Is(err, store.ErrStaleScope):
		return "stale_scope"
	case errors.Is(err, store.ErrNotFound):
		return "not_found"
	case errors.Is(err, savant.ErrIncomplete):
		return "incomplete"
	case errors.Is(err, savant.ErrOutput):
		return "output"
	case savant.ReaderMessage(err) != "":
		return "too_long"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "failed"
	}
}

// Snapshot returns one job for its owner only, and only while the
// session generation that created it is still current: a limit change
// makes prior-scope jobs indistinguishable from missing ones, exactly
// like question visibility. Foreign, unknown and evicted IDs are all
// store.ErrNotFound. This is a pure registry read — it never starts
// or resumes work.
func (s *DetailService) Snapshot(ctx context.Context, owner, ref string) (DetailJob, error) {
	if s == nil || s.db == nil || strings.TrimSpace(ref) == "" {
		return DetailJob{}, store.ErrNotFound
	}
	s.mu.Lock()
	job := s.byID[ref]
	var out DetailJob
	if job != nil {
		out = detailSnapshot(job)
	}
	s.mu.Unlock()
	if job == nil || job.owner != owner {
		return DetailJob{}, store.ErrNotFound
	}
	current, err := s.db.Scope(ctx, owner, out.SessionID)
	if err != nil {
		return DetailJob{}, err
	}
	if current != job.scope {
		return DetailJob{}, store.ErrNotFound
	}
	return out, nil
}

// Cancel asks a running job's runner to stop. It is idempotent and
// reports store.ErrNotFound for foreign or unknown jobs (after the
// same scope check as Snapshot). Cancellation only signals the
// runner; the stage machinery classifies the interrupted attempt
// (typically uncertain) and the job's terminal transition publishes
// the outcome.
func (s *DetailService) Cancel(ctx context.Context, owner, ref string) error {
	if _, err := s.Snapshot(ctx, owner, ref); err != nil {
		return err
	}
	s.mu.Lock()
	live := s.byID[ref]
	var cancel context.CancelFunc
	if live != nil {
		cancel = live.cancel
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

// CancelWork cancels every non-terminal detail job of one owner on
// one work. It is the erasure path's hook (T6.1): the runner contexts
// are cancelled so in-flight provider work stops, and the jobs'
// snapshots read as missing afterwards because their session scope no
// longer resolves. Other owners' jobs on the same (public) work are
// untouched.
func (s *DetailService) CancelWork(owner, workID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	var cancels []context.CancelFunc
	for _, job := range s.byID {
		if job.owner == owner && job.WorkID == workID && !DetailTerminal(job.Status) && job.cancel != nil {
			cancels = append(cancels, job.cancel)
		}
	}
	s.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// StageStatus is one stage's published state at a limit. Status is
// the store stage status, with two normalizations: any committed row
// (revision > 0) reads "committed" regardless of the stored status
// column, and a stage with no row at this limit reads "pending"
// (absent is not an error — the atlas is partial by design).
// "validated" (provider-validated, awaiting publication) is reported
// as-is: the stage's data is absent from reads until the runner
// publishes it, so it is in-flight, not failed.
type StageStatus struct {
	Stage     string `json:"stage"`
	Status    string `json:"status"`
	JobID     string `json:"job_id,omitempty"`
	Revision  int64  `json:"revision,omitempty"`
	RangeLo   int    `json:"range_lo"`
	RangeHi   int    `json:"range_hi"`
	Through   int    `json:"through_chapter"`
	KeelJobID string `json:"keel_job_id,omitempty"`
	// Parts is set on a stage that needed several calls, in book order.
	Parts []PartStatus `json:"parts,omitempty"`
}

// PartStatus is the state of one part of a long text.
type PartStatus struct {
	RangeLo int    `json:"range_lo"`
	RangeHi int    `json:"range_hi"`
	Status  string `json:"status"`
}

// foldParts reports the parts of a split stage on the stage itself, for any
// stage whose rows were written under "<stage>_part". Precedence:
//   - a committed base row is authoritative;
//   - for stages finished by their parts alone (scenes, beats, continuity),
//     every part committed and covering the whole limit makes the stage
//     committed, even over an older failed base row;
//   - otherwise uncertain, running, failed, as any part is.
//
// The overview is not finished by its parts: it still needs the combine call,
// so its parts never make it committed on their own.
func (s *DetailService) foldParts(ctx context.Context, owner string, st *StageStatus, base, rows []store.StageJob, total int) {
	if len(rows) == 0 {
		return
	}
	// An earlier way of cutting the text may have left rows for the same
	// ranges; the latest row for a range wins.
	latest := make(map[[2]int]store.StageJob, len(rows))
	for _, row := range rows {
		latest[[2]int{row.RangeLo, row.RangeHi}] = row
	}
	seen := make(map[string]int)
	var committed [][2]int
	var maxRevision int64
	maxJob := ""
	for _, row := range latest {
		part := PartStatus{RangeLo: row.RangeLo, RangeHi: row.RangeHi, Status: row.Status}
		if row.Revision > 0 {
			part.Status = store.StageCommitted
			committed = append(committed, [2]int{row.RangeLo, row.RangeHi})
			if row.Revision > maxRevision {
				maxRevision, maxJob = row.Revision, row.ID
			}
		} else if pending, err := s.db.HasPendingAttempt(ctx, owner, row.ID); err == nil && pending {
			part.Status = store.StageUncertain
		}
		seen[part.Status]++
		st.Parts = append(st.Parts, part)
	}
	sort.SliceStable(st.Parts, func(i, j int) bool {
		if st.Parts[i].RangeLo != st.Parts[j].RangeLo {
			return st.Parts[i].RangeLo < st.Parts[j].RangeLo
		}
		return st.Parts[i].RangeHi < st.Parts[j].RangeHi
	})
	// A committed base row is authoritative, but its parts are still shown.
	for _, row := range base {
		if row.Revision > 0 {
			return
		}
	}
	if st.Stage != overviewStageName && coversAll(committed, total) {
		st.Status = store.StageCommitted
		st.Revision = maxRevision
		if maxJob != "" {
			st.JobID = maxJob
		}
		return
	}
	switch {
	case seen[store.StageUncertain] > 0:
		st.Status = store.StageUncertain
	case seen[store.StageRunning] > 0 || seen[store.StageValidated] > 0:
		st.Status = store.StageRunning
	case seen[store.StageFailed] > 0:
		st.Status = store.StageFailed
	}
}

const overviewStageName = "overview"

// coversAll reports whether the ranges cover every chapter from 1 to total.
func coversAll(ranges [][2]int, total int) bool {
	if total < 1 || len(ranges) == 0 {
		return false
	}
	for at := 1; at <= total; {
		next := at
		for _, r := range ranges {
			if r[0] <= at && at <= r[1] && r[1]+1 > next {
				next = r[1] + 1
			}
		}
		if next == at {
			return false
		}
		at = next
	}
	return true
}

// knownAtlasStages are reported, in this order, even when no row
// exists yet, so clients can render a stable partial picture.
var knownAtlasStages = []string{"overview", "beats", "scenes", "continuity", "illustrations"}

// StageStatuses aggregates durable stage rows for one analysis at the
// scope's effective limit, one entry per stage name: committed wins
// (latest committed revision), otherwise the latest row's status,
// overridden to "uncertain" while any row in the group is uncertain
// or still holds a pending-charge attempt (the Reconcile
// classification, without publishing anything) — a failed or
// validated latest row must not hide an earlier unconfirmed attempt
// for the same stage. The analysis must belong to the scope's work
// (ErrInvalid, consistent with CheckStageBinding; a missing or
// foreign analysis is store.ErrNotFound from the snapshot read). It
// reads store rows only — no provider call, no publication side
// effect.
func (s *DetailService) StageStatuses(ctx context.Context, owner, analysisID string, scope store.ReadingScope) ([]StageStatus, error) {
	if s == nil || s.db == nil || strings.TrimSpace(owner) == "" ||
		strings.TrimSpace(analysisID) == "" || scope.Owner != owner {
		return nil, store.ErrInvalid
	}
	snap, err := s.db.Snapshot(ctx, owner, analysisID)
	if err != nil {
		return nil, err
	}
	if snap.WorkID != scope.WorkID {
		return nil, store.ErrInvalid
	}
	effective, resolved, err := effectiveAndResolved(ctx, s.db, owner, scope)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.StageJobs(ctx, owner, analysisID, effective)
	if err != nil {
		return nil, err
	}
	byStage := make(map[string][]store.StageJob)
	for _, row := range rows {
		byStage[row.Stage] = append(byStage[row.Stage], row)
	}
	partRows := make(map[string][]store.StageJob)
	for stage, rows := range byStage {
		if base, ok := strings.CutSuffix(stage, "_part"); ok {
			partRows[base] = append(partRows[base], rows...)
			delete(byStage, stage)
		}
	}
	order := append([]string{}, knownAtlasStages...)
	extra := make([]string, 0)
	for stage := range byStage {
		known := false
		for _, k := range knownAtlasStages {
			if k == stage {
				known = true
				break
			}
		}
		if !known {
			extra = append(extra, stage)
		}
	}
	sort.Strings(extra)
	order = append(order, extra...)

	out := make([]StageStatus, 0, len(order))
	for _, stage := range order {
		st := StageStatus{Stage: stage, Status: store.StagePending, Through: effective}
		group := byStage[stage]
		if len(group) > 0 {
			var committed *store.StageJob
			for i := range group {
				if group[i].Revision > 0 && (committed == nil || group[i].Revision >= committed.Revision) {
					committed = &group[i]
				}
			}
			pick := committed
			if pick == nil {
				pick = &group[len(group)-1]
			}
			st.JobID = pick.ID
			st.Revision = pick.Revision
			st.RangeLo = pick.RangeLo
			st.RangeHi = pick.RangeHi
			st.KeelJobID = pick.KeelJobID
			switch {
			case pick.Revision > 0:
				st.Status = store.StageCommitted
			default:
				st.Status = pick.Status
				// Pending-charge check across the whole group: an
				// earlier uncertain/pending row must not be hidden
				// by a later failed or validated row.
				for _, row := range group {
					if row.Revision > 0 {
						continue
					}
					if row.Status == store.StageUncertain {
						st.Status = store.StageUncertain
						break
					}
					if pending, perr := s.db.HasPendingAttempt(ctx, owner, row.ID); perr == nil && pending {
						st.Status = store.StageUncertain
						break
					}
				}
			}
			if st.Status == "" {
				st.Status = store.StagePending
			}
		}
		if parts := partRows[stage]; len(parts) > 0 {
			s.foldParts(ctx, owner, &st, group, parts, resolved)
		}
		out = append(out, st)
	}
	return out, nil
}

// CheckStageBinding verifies that a stage row belongs to exactly this
// (owner, analysis, session scope): the analysis must belong to the
// scope's work, the scope must still be current, and the row's
// session, scope key and stored through must match the scope. A
// foreign stage row or analysis is store.ErrNotFound; a row or scope
// that exists but does not bind here is store.ErrInvalid; a moved
// scope is store.ErrStaleScope. Nothing is written.
func (s *DetailService) CheckStageBinding(ctx context.Context, owner, analysisID string, scope store.ReadingScope, stageJobID string) (store.StageJob, error) {
	if s == nil || s.db == nil || strings.TrimSpace(owner) == "" ||
		strings.TrimSpace(analysisID) == "" || strings.TrimSpace(stageJobID) == "" ||
		scope.Owner != owner || strings.TrimSpace(scope.ID) == "" ||
		strings.TrimSpace(scope.WorkID) == "" || strings.TrimSpace(scope.EditionHash) == "" ||
		scope.Revision < 1 || scope.Through < 0 {
		return store.StageJob{}, store.ErrInvalid
	}
	snap, err := s.db.Snapshot(ctx, owner, analysisID)
	if err != nil {
		return store.StageJob{}, err
	}
	if snap.WorkID != scope.WorkID {
		return store.StageJob{}, store.ErrInvalid
	}
	row, err := s.db.StageJobByID(ctx, owner, stageJobID)
	if err != nil {
		return store.StageJob{}, err
	}
	if row.AnalysisID != analysisID {
		return store.StageJob{}, store.ErrInvalid
	}
	current, err := s.db.Scope(ctx, owner, scope.ID)
	if err != nil {
		return store.StageJob{}, err
	}
	if current != scope {
		return store.StageJob{}, store.ErrStaleScope
	}
	effective, _, err := effectiveAndResolved(ctx, s.db, owner, scope)
	if err != nil {
		return store.StageJob{}, err
	}
	if row.SessionID != scope.ID || row.ScopeKey != scope.CacheKey() || row.Through != effective {
		return store.StageJob{}, store.ErrInvalid
	}
	return row, nil
}

// PublishStageScoped is the guarded publication path for callers that
// hold a validated projection for an existing stage row: it re-checks
// the (analysis, scope, stage) binding above and then commits through
// the store's transactional CommitStageScoped, which re-validates the
// scope inside the write transaction. A stage from a different work,
// analysis or scope therefore cannot overwrite the active snapshot —
// it is rejected here (or, at the latest, by ErrStaleScope inside the
// commit) with the snapshot revision unchanged. The atlas stage
// machinery publishes through Stages, whose publish path performs the
// same binding transactionally; this helper is the service-level
// guard the HTTP/promotion layer and its tests exercise directly.
func (s *DetailService) PublishStageScoped(ctx context.Context, owner, analysisID string, scope store.ReadingScope, stageJobID string, projection json.RawMessage) (int64, error) {
	if !json.Valid(projection) || len(projection) > store.MaxProjectionBytes {
		return 0, store.ErrInvalid
	}
	if _, err := s.CheckStageBinding(ctx, owner, analysisID, scope, stageJobID); err != nil {
		return 0, err
	}
	snap, err := s.db.Snapshot(ctx, owner, analysisID)
	if err != nil {
		return 0, err
	}
	return s.db.CommitStageScoped(ctx, owner, stageJobID, snap.Revision, scope, projection)
}

// --- Early-answer mention resolution ---

// CastMention is one registry character as the resolver may see it:
// only characters visible at the caller's session-derived limit are
// ever passed in, so a late alias cannot resolve under restriction
// because its character is simply not in the slice.
type CastMention struct {
	ID         string
	Name       string
	Aliases    []string
	Unresolved bool
}

// ResolvedMention is one name occurrence in answer text. CharacterID
// is set only when exactly one visible character matches; an
// ambiguous occurrence (two Captains) carries no ID and lists the
// candidate IDs instead — both are visible characters, so listing
// them leaks nothing the caller could not already see in the cast.
type ResolvedMention struct {
	Text        string   `json:"text"`
	CharacterID string   `json:"character_id,omitempty"`
	Resolved    bool     `json:"resolved"`
	Ambiguous   bool     `json:"ambiguous,omitempty"`
	Candidates  []string `json:"candidates,omitempty"`
}

type mentionPhrase struct {
	tokens  []string
	display string
	char    int // index into the deduped cast
}

func mentionIsWord(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r)
}

func mentionTokens(s string) ([]string, error) {
	norm, err := ingest.Normalize(s)
	if err != nil {
		return nil, err
	}
	lowered := strings.ToLower(norm.Value)
	var toks []string
	start := -1
	for i, r := range lowered {
		if mentionIsWord(r) {
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			toks = append(toks, lowered[start:i])
			start = -1
		}
	}
	if start >= 0 {
		toks = append(toks, lowered[start:])
	}
	return toks, nil
}

// ResolveMentions finds name/alias occurrences in text and resolves
// each to a registry ID only when unambiguous among the visible cast
// supplied. Matching is word-boundary token-sequence matching on
// ingested-normalized, lowercased text (accents are not folded,
// matching evidence resolution): "Mina" does not match inside
// "Admina". At each position the longest matching phrase wins; if
// that longest match names more than one character the occurrence is
// ambiguous and unresolved, and scanning resumes after it — so
// "Captain Ana Ruiz" yields an ambiguous "Captain" mention followed
// by a resolved "Ana Ruiz". Name/alias phrases longer than
// maxMentionPhraseTokens (8 tokens) are ignored — they never resolve.
// Unresolved registry entries participate
// like any other character (their ID is the registry's honest
// "unresolved identity" ID); characters the caller did not supply —
// hidden by the reading limit — can never match, by construction.
// The function is pure and deterministic: no I/O, no provider call.
func ResolveMentions(text string, cast []CastMention) []ResolvedMention {
	out := []ResolvedMention{}
	if len(text) == 0 || len(text) > maxMentionBytes || !utf8.ValidString(text) {
		return out
	}
	type visible struct {
		id string
	}
	var chars []visible
	seenID := make(map[string]bool)
	var phrases []mentionPhrase
	for _, c := range cast {
		id := strings.TrimSpace(c.ID)
		if id == "" || seenID[id] {
			continue
		}
		seenID[id] = true
		idx := len(chars)
		chars = append(chars, visible{id: id})
		seenPhrase := make(map[string]bool)
		names := append([]string{c.Name}, c.Aliases...)
		for _, name := range names {
			display := strings.TrimSpace(name)
			if display == "" {
				continue
			}
			toks, err := mentionTokens(display)
			if err != nil || len(toks) == 0 || len(toks) > maxMentionPhraseTokens {
				continue
			}
			key := strings.Join(toks, "\x00")
			if seenPhrase[key] {
				continue
			}
			seenPhrase[key] = true
			phrases = append(phrases, mentionPhrase{tokens: toks, display: display, char: idx})
		}
	}
	textToks, err := mentionTokens(text)
	if err != nil || len(textToks) == 0 || len(phrases) == 0 {
		return out
	}
	seqEqual := func(at int, toks []string) bool {
		if at+len(toks) > len(textToks) {
			return false
		}
		for j, t := range toks {
			if textToks[at+j] != t {
				return false
			}
		}
		return true
	}
	for i := 0; i < len(textToks); {
		best := 0
		for _, p := range phrases {
			if len(p.tokens) > best && seqEqual(i, p.tokens) {
				best = len(p.tokens)
			}
		}
		if best == 0 {
			i++
			continue
		}
		var atBest []mentionPhrase
		for _, p := range phrases {
			if len(p.tokens) == best && seqEqual(i, p.tokens) {
				atBest = append(atBest, p)
			}
		}
		distinct := make(map[string]bool)
		for _, p := range atBest {
			distinct[chars[p.char].id] = true
		}
		if len(distinct) == 1 {
			id := chars[atBest[0].char].id
			out = append(out, ResolvedMention{Text: atBest[0].display, CharacterID: id, Resolved: true})
		} else {
			candidates := make([]string, 0, len(distinct))
			for cid := range distinct {
				candidates = append(candidates, cid)
			}
			sort.Strings(candidates)
			out = append(out, ResolvedMention{
				Text: atBest[0].display, Ambiguous: true, Candidates: candidates,
			})
		}
		i += best
	}
	return out
}
