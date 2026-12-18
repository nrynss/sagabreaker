package analysis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	keelcache "github.com/nrynss/keel/cache"
	"github.com/nrynss/keel/job"
	jobsql "github.com/nrynss/keel/job/sqlitestore"
	"github.com/nrynss/keel/stream"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

// StageKind is the Keel job kind stages run under. It is deliberately
// not idempotent: a restart interrupts a running stage instead of
// replaying a possibly-paid provider call. The interrupted attempt
// stays visible for reconciliation (see Stages.Reconcile).
const StageKind = "stage"

const (
	defaultMaxAttempts     = 3
	maxAttemptsCap         = 8
	defaultMaxOutputTokens = 65536
	commitRetries          = 16
)

// DefaultMaxOutputTokens is the output cap applied when a Spec leaves
// MaxOutputTokens zero. It is exported so cost estimators (the corpus
// precompute dry run) price exactly the cap dispatch will use, never
// a drifting copy of the number. The cap is an upper bound for
// reservation purposes; the provider still reports actual usage. Live
// T8.6 evidence: on a ~1.3k-token input the model spent ~7.4k tokens
// reasoning, truncating candidates at the old 8192 cap; reasoning
// scales with input size, so the cap is generous and prepare()
// still bounds input+output against the 4M-token context window.
const DefaultMaxOutputTokens = defaultMaxOutputTokens

// ErrUncertain reports an unconfirmed provider attempt (a pending
// charge, whether or not a raw reply was saved). The attempt is never
// replayed under the same billing reference; an operator must reconcile
// it first.
var ErrUncertain = errors.New("analysis: uncertain attempt requires reconciliation")

// ErrRunnerUnavailable reports a Stages built without a job Runner.
var ErrRunnerUnavailable = errors.New("analysis: job runner unavailable")

// Spec describes one extraction stage. Instructions, Edition, Source and
// TaskText form the provider request; Source must be exactly the prefix
// the reader scope allows (the full allowed input is retained across
// incomplete-output retries; only the requested range shrinks). Schema
// is required: extraction is strict JSON Schema. Validate, when set, is
// an additional local check run over the schema-valid output before
// anything is persisted as validated.
//
// Transform, when set, maps the schema-valid provider output to the
// bytes that are validated and committed as the stage projection. It
// is applied in publish before commit for every caller — maker,
// cache-hit and recovery callers alike — and validateLocal then runs
// Validate over the transformed output, so the committed projection is
// always the published form, never the raw model candidate. Transform
// must be deterministic and must tolerate already-transformed input
// (recovery and cache paths may hand it publishable bytes produced by
// an earlier caller, possibly under a different analysis salt),
// returning equivalent published bytes FOR THAT CALLER. A nil
// Transform is the identity. EffectiveThrough, when set, overrides
// Scope.Through for cache-key and stage-row purposes only (for limits
// that are semantically identical, e.g. an explicit last chapter and
// the whole work); scope freshness still checks the raw Scope.
//
// Scope binds the stage to one reading session at one revision. The
// stage publishes only while that scope is still current.
type Spec struct {
	AnalysisID string
	Scope      store.ReadingScope
	// Task selects the admission class. Extraction is the zero value;
	// SelectedChapter (interactive) promotes a requested chapter stage.
	Task          Task
	Stage         string
	StageVersion  string
	PromptVersion string
	Schema        *savant.Schema
	Model         string // Defaults to savant.Model.
	RangeLo       int    // Requested output range, inclusive.
	RangeHi       int
	RegistryHash  string

	Instructions    string
	Edition         string // Defaults to the scope edition hash.
	Source          string
	TaskText        string
	MaxOutputTokens int
	// ReasoningEffort is the provider reasoning effort for this stage:
	// empty means savant.ReasoningEffortLow. Only a stage that needs
	// more deliberation (illustrations) raises it.
	ReasoningEffort string
	Timeout         time.Duration // Of each call; zero means savant.CallTimeout.
	MaxAttempts     int           // Total provider attempts, including shrink retries.
	Admin           bool
	Hold            string // Optional hold to swap for the first attempt's charge.
	Validate        func(json.RawMessage) error
	Transform       func(json.RawMessage) (json.RawMessage, error)
	// Variation names the optional request variation this stage carries
	// (#150 retry chain). It is recorded on the stage row so a failed
	// variation can be recognised without re-hashing the request; empty is
	// the default request.
	Variation string
	// EffectiveThrough overrides Scope.Through in the cache key and
	// stage row when set. Nil means Scope.Through.
	EffectiveThrough *int
}

// EffectiveThroughValue resolves the limit used for cache-key and
// stage-row identity: EffectiveThrough when set, else Scope.Through.
func (spec Spec) EffectiveThroughValue() int {
	if spec.EffectiveThrough != nil {
		return *spec.EffectiveThrough
	}
	return spec.Scope.Through
}

// transformPayload applies Spec.Transform (identity when nil) and
// requires JSON output.
func (spec Spec) transformPayload(payload []byte) ([]byte, error) {
	if spec.Transform == nil {
		return payload, nil
	}
	out, err := spec.Transform(json.RawMessage(payload))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", savant.ErrOutput, err)
	}
	if !json.Valid(out) {
		return nil, savant.ErrOutput
	}
	return []byte(out), nil
}

// Outcome is a committed stage result. Projection and Revision are the
// bytes and revision this caller's own stage row committed (or had
// already committed), never merely the cache payload another caller's
// maker produced.
type Outcome struct {
	JobID string
	// ChargeRef names the paying attempt only when that attempt belongs
	// to this owner. It is stripped on cross-owner (public) cache hits
	// and empty on recovery hits, so a reader never inherits another
	// reader's billing reference.
	ChargeRef  string
	Revision   int64
	Projection []byte
}

// Stages coordinates persisted extraction stages. A StageSpec runs
// through the Keel cache (one maker per key), the shared admission gate
// and billing, and the store's revisioned publication. The synchronous
// Run path inherits the caller's context, which bounds the maker: pass
// a durable context (or use RunAsync) when the work must outlive a
// request.
type Stages struct {
	db        *store.Store
	admission *Admission
	cache     *keelcache.Cache
	runner    *job.Runner
	do        func(ctx context.Context, b store.Billing, task Task, req savant.Request, emit func(string) error) (savant.Result, error)
}

// NewStages builds a coordinator. runner may be nil, in which case only
// the synchronous Run path works. Build one Stages (with one Cache and
// one Runner) per process: Keel's cache singleflight and job running
// guarantees hold within a single Cache/Runner instance, while the
// durable stage rows are shared through the store. Two processes (or
// two instances) therefore coalesce only through already-persisted
// committed/validated rows, never through an in-flight maker.
func NewStages(db *store.Store, admission *Admission, c *keelcache.Cache, runner *job.Runner) *Stages {
	s := &Stages{db: db, admission: admission, cache: c, runner: runner}
	if admission != nil {
		s.do = admission.Do
	}
	return s
}

// OpenRunner builds the durable Keel job runner over the store's
// database. The stage kind is non-idempotent with one attempt, so
// startup interrupts unfinished stages rather than resuming paid work.
func OpenRunner(ctx context.Context, db *store.Store, broker *stream.Broker, limit int) (*job.Runner, error) {
	return OpenRunnerWithKinds(ctx, db, broker, limit, nil)
}

// OpenRunnerWithKinds is OpenRunner plus caller-registered extra job
// kinds (for example the Keel erase kind, whose resume work rebuilds
// deletion targets from the store's persisted erasure ledger). Extra
// kinds may not replace the stage kind.
func OpenRunnerWithKinds(ctx context.Context, db *store.Store, broker *stream.Broker, limit int, extra map[string]job.Kind) (*job.Runner, error) {
	js, err := jobsql.Open(ctx, jobsql.Config{DB: db.DB()})
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 4
	}
	kinds := map[string]job.Kind{
		StageKind: {Limit: limit, Idempotent: false, MaxAttempts: 1},
	}
	for name, kind := range extra {
		if name != StageKind {
			kinds[name] = kind
		}
	}
	return job.Open(ctx, job.Config{
		Broker:         broker,
		Store:          js,
		MaxResultBytes: savant.MaxResponseBytes,
		Kinds:          kinds,
	})
}

type prepared struct {
	spec Spec
	job  store.StageJob
	key  string
}

// normalize applies defaults and rejects incomplete specs.
func (spec Spec) normalize() (Spec, error) {
	if strings.TrimSpace(spec.AnalysisID) == "" || strings.TrimSpace(spec.Stage) == "" ||
		strings.TrimSpace(spec.Scope.Owner) == "" || strings.TrimSpace(spec.Scope.ID) == "" ||
		strings.TrimSpace(spec.Scope.WorkID) == "" || strings.TrimSpace(spec.Scope.EditionHash) == "" ||
		strings.TrimSpace(spec.Instructions) == "" || strings.TrimSpace(spec.Source) == "" ||
		strings.TrimSpace(spec.TaskText) == "" || spec.Schema == nil ||
		strings.TrimSpace(spec.PromptVersion) == "" || strings.TrimSpace(spec.RegistryHash) == "" ||
		spec.RangeLo < 0 || spec.RangeHi < spec.RangeLo || spec.Scope.Through < 0 ||
		spec.EffectiveThrough != nil && *spec.EffectiveThrough < 0 {
		return Spec{}, store.ErrInvalid
	}
	switch spec.Task {
	case Extraction, Question, Recap, SelectedChapter:
	default:
		return Spec{}, store.ErrInvalid
	}
	// Until the cache key carries real model/edition dimensions beyond
	// the priced model's identity and the scope edition, refuse specs
	// that disagree with them instead of aliasing their output.
	if spec.Model != "" && spec.Model != savant.Model {
		return Spec{}, store.ErrInvalid
	}
	if spec.Edition != "" && spec.Edition != spec.Scope.EditionHash {
		return Spec{}, store.ErrInvalid
	}
	if spec.Model == "" {
		spec.Model = savant.Model
	}
	if spec.Edition == "" {
		spec.Edition = spec.Scope.EditionHash
	}
	if spec.MaxOutputTokens == 0 {
		spec.MaxOutputTokens = defaultMaxOutputTokens
	}
	if spec.MaxAttempts == 0 {
		spec.MaxAttempts = defaultMaxAttempts
	}
	if spec.MaxAttempts < 1 || spec.MaxAttempts > maxAttemptsCap {
		return Spec{}, store.ErrInvalid
	}
	if spec.ReasoningEffort != "" && !savant.ValidReasoningEffort(spec.ReasoningEffort) {
		return Spec{}, store.ErrInvalid
	}
	return spec, nil
}

func keyPartsFor(spec Spec, public bool) StageKeyParts {
	return StageKeyParts{
		OwnerScope:    OwnerScopeFor(public, spec.Scope.Owner, spec.EffectiveThroughValue()),
		WorkID:        spec.Scope.WorkID,
		EditionHash:   spec.Scope.EditionHash,
		SourceHash:    SourceHashOf(spec.Source),
		Model:         spec.Model,
		Stage:         spec.Stage,
		StageVersion:  spec.StageVersion,
		PromptVersion: spec.PromptVersion,
		SchemaName:    spec.Schema.Name,
		SchemaHash:    SchemaHashOf(spec.Schema),
		RangeLo:       spec.RangeLo,
		RangeHi:       spec.RangeHi,
		Through:       spec.EffectiveThroughValue(),
		RegistryHash:  spec.RegistryHash,
	}
}

// stageKey normalizes a spec and computes the cache key it would run under
// without creating a stage row. It is the key-shape half of prepare.
func (s *Stages) stageKey(ctx context.Context, in Spec) (Spec, StageKeyParts, string, error) {
	spec, err := in.normalize()
	if err != nil {
		return Spec{}, StageKeyParts{}, "", err
	}
	work, err := s.db.Work(ctx, spec.Scope.Owner, spec.Scope.WorkID)
	if err != nil {
		return Spec{}, StageKeyParts{}, "", err
	}
	if work.EditionHash != spec.Scope.EditionHash {
		return Spec{}, StageKeyParts{}, "", store.ErrStaleScope
	}
	parts := keyPartsFor(spec, work.Public)
	key, err := StageCacheKey(parts)
	if err != nil {
		return Spec{}, StageKeyParts{}, "", err
	}
	return spec, parts, key, nil
}

// StageKey returns the cache key a spec would run under, without creating a
// stage row. Callers use it to look for committed or failed results under
// optional request variations before dispatching anything.
func (s *Stages) StageKey(ctx context.Context, in Spec) (string, error) {
	if s == nil || s.db == nil {
		return "", store.ErrInvalid
	}
	_, _, key, err := s.stageKey(ctx, in)
	return key, err
}

// Replay publishes a result already committed under spec's cache key by any
// analysis into this caller's analysis, without a provider call. It reports
// false when no committed result exists (the caller may then Run the spec).
// The committed projection is validated under this spec before publishing,
// exactly like a local commit.
func (s *Stages) Replay(ctx context.Context, in Spec) (Outcome, bool, error) {
	if s == nil || s.db == nil || s.cache == nil || s.do == nil {
		return Outcome{}, false, store.ErrInvalid
	}
	p, err := s.prepare(ctx, in)
	if err != nil {
		return Outcome{}, false, err
	}
	row, err := s.db.StageJobByID(ctx, p.spec.Scope.Owner, p.job.ID)
	if err != nil {
		return Outcome{}, false, err
	}
	if row.Revision > 0 || len(row.Validated) > 0 {
		// This analysis already holds the result (or a validated projection
		// awaiting publication): finish through the normal path, which
		// cannot reach the provider in this state.
		out, err := s.runPrepared(ctx, p)
		return out, true, err
	}
	payload, ok, err := s.db.StageKeyProjection(ctx, p.key)
	if err != nil || !ok {
		return Outcome{}, false, err
	}
	rev, published, err := s.publish(ctx, p, payload)
	if err != nil {
		return Outcome{}, false, err
	}
	return Outcome{JobID: p.job.ID, Revision: rev, Projection: published}, true, nil
}

// prepare validates ownership, scope freshness and gets (or creates) the
// durable stage row plus its cache key.
func (s *Stages) prepare(ctx context.Context, in Spec) (prepared, error) {
	if s == nil || s.db == nil || s.cache == nil || s.do == nil {
		return prepared{}, store.ErrInvalid
	}
	spec, parts, key, err := s.stageKey(ctx, in)
	if err != nil {
		return prepared{}, err
	}
	owner := spec.Scope.Owner
	snap, err := s.db.Snapshot(ctx, owner, spec.AnalysisID)
	if err != nil {
		return prepared{}, err
	}
	if snap.WorkID != spec.Scope.WorkID {
		return prepared{}, store.ErrInvalid
	}
	current, err := s.db.Scope(ctx, owner, spec.Scope.ID)
	if err != nil {
		return prepared{}, err
	}
	if current != spec.Scope {
		return prepared{}, store.ErrStaleScope
	}
	row, err := s.db.CreateStageJob(ctx, owner, store.StageJobInput{
		AnalysisID:    spec.AnalysisID,
		Stage:         spec.Stage,
		CacheKey:      key,
		ScopeKey:      spec.Scope.CacheKey(),
		SessionID:     spec.Scope.ID,
		OwnerScope:    parts.OwnerScope,
		StageVersion:  spec.StageVersion,
		PromptVersion: spec.PromptVersion,
		SchemaName:    spec.Schema.Name,
		SchemaHash:    parts.SchemaHash,
		Model:         spec.Model,
		RangeLo:       spec.RangeLo,
		RangeHi:       spec.RangeHi,
		RegistryHash:  spec.RegistryHash,
		Through:       spec.EffectiveThroughValue(),
		Variation:     spec.Variation,
	})
	if err != nil {
		return prepared{}, err
	}
	// Cross-session recovery: the (analysis, cache key) row may have
	// been minted under an earlier session of the same owner/work
	// (the normal reopen-the-book flow mints a fresh session). The
	// cache key already pins owner scope, work, edition, source and
	// effective through, so an existing row for this key differs
	// from the presenting spec only in session/scope-key. Rebind an
	// UNCOMMITTED such row to the presenting scope so this session
	// can publish it (CommitStageScoped's row binding) instead of
	// paying for a maker whose commit then fails binding forever.
	// Committed rows are never rebound — publish's committed path
	// returns them unchanged. Anything else about the row disagreeing
	// with the key-derived expectation fails closed. The rebind
	// touches only session/scope-key: pending attempts and charges
	// are preserved, so uncertain semantics are unchanged.
	if row.Revision == 0 {
		// Unconditional verification of every uncommitted row
		// against the cache-key parts — not only on the rebind
		// path: a row minted (even under this very session) with
		// forged dimensions under a correct cache key must fail
		// closed here rather than be published by this spec.
		if row.AnalysisID != spec.AnalysisID || row.OwnerScope != parts.OwnerScope ||
			row.Model != spec.Model || row.RangeLo != spec.RangeLo || row.RangeHi != spec.RangeHi ||
			row.RegistryHash != spec.RegistryHash || row.SchemaHash != parts.SchemaHash ||
			row.Through != spec.EffectiveThroughValue() {
			return prepared{}, store.ErrInvalid
		}
		if row.SessionID != spec.Scope.ID || row.ScopeKey != spec.Scope.CacheKey() {
			if _, err := s.db.RebindStageScope(ctx, owner, row.ID, spec.Scope.ID, spec.Scope.CacheKey()); err != nil {
				return prepared{}, err
			}
			row, err = s.db.StageJobByID(ctx, owner, row.ID)
			if err != nil {
				return prepared{}, err
			}
		}
	}
	if err := s.checkNotErased(ctx, owner, spec.Scope.WorkID); err != nil {
		return prepared{}, err
	}
	return prepared{spec: spec, job: row, key: key}, nil
}

// checkNotErased is the maker/publish erasure gate (T6.1): once an
// erasure for this owner+work has begun, no maker may start, persist a
// validated projection, or publish -- even one that was already inside
// the provider when the erasure began. The refusal is ErrNotFound
// (wrapped with ErrErased) so erased works stay indistinguishable from
// missing ones. Commit-time enforcement is layered: this check, the
// store's erasure-guarded writes, and CommitStageScoped's in-
// transaction scope re-read (the scope query itself refuses erased
// works), so a maker racing BeginErase either commits entirely before
// revocation (and is then invalidated and deleted by the erasure) or
// fails closed and can never resurrect the work.
func (s *Stages) checkNotErased(ctx context.Context, owner, workID string) error {
	blocked, err := s.db.EraseBlocked(ctx, owner, workID)
	if err != nil {
		return err
	}
	if blocked {
		return errors.Join(store.ErrNotFound, store.ErrErased)
	}
	return nil
}

// Run executes one stage synchronously through the coalescing cache and
// publishes its validated projection. A committed or previously
// validated result is returned without a provider call.
func (s *Stages) Run(ctx context.Context, spec Spec) (Outcome, error) {
	p, err := s.prepare(ctx, spec)
	if err != nil {
		return Outcome{}, err
	}
	return s.runPrepared(ctx, p)
}

// RunSelectedChapter promotes a selected-chapter stage to interactive
// admission. If a background maker for the same key is already running
// it cannot be preempted; the caller coalesces onto its result instead.
func (s *Stages) RunSelectedChapter(ctx context.Context, spec Spec) (Outcome, error) {
	spec.Task = SelectedChapter
	return s.Run(ctx, spec)
}

// detached derives a bounded context that survives caller cancellation,
// for the writes that must land even when the request that triggered
// them is gone (status classification, validated persistence, job
// linkage). Mirrors admission's cleanup pattern.
func detached(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
}

func (s *Stages) runPrepared(ctx context.Context, p prepared) (Outcome, error) {
	res, err := s.cache.GetOrMake(ctx, p.key, func(mctx context.Context) (keelcache.Result, error) {
		return s.make(mctx, p)
	})
	if err != nil {
		return Outcome{}, err
	}
	rev, published, err := s.publish(ctx, p, res.Payload)
	if err != nil {
		return Outcome{}, err
	}
	return Outcome{JobID: p.job.ID, ChargeRef: s.ownChargeRef(ctx, p.spec.Scope.Owner, res.ChargeRef), Revision: rev, Projection: published}, nil
}

// ownChargeRef keeps a cache entry's charge reference only when the
// paying attempt belongs to this owner. A public cross-owner hit names
// another reader's call; surfacing it would misattribute billing and
// leak a foreign reference, so it is stripped.
func (s *Stages) ownChargeRef(ctx context.Context, owner, ref string) string {
	if ref == "" {
		return ""
	}
	if _, err := s.db.Call(ctx, owner, ref); err != nil {
		return ""
	}
	return ref
}

func (s *Stages) validateLocal(spec Spec, payload []byte) error {
	if !json.Valid(payload) {
		return savant.ErrOutput
	}
	if spec.Validate != nil {
		if err := spec.Validate(json.RawMessage(payload)); err != nil {
			return fmt.Errorf("%w: %v", savant.ErrOutput, err)
		}
	}
	return nil
}

// chargePending reports whether ref still holds an unsettled reservation.
// A missing charge row means the attempt was never reserved (and, because
// admission reserves before dispatch, never sent).
func (s *Stages) chargePending(ctx context.Context, ref string) (bool, error) {
	ch, err := s.db.Charge(ctx, ref)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return ch.Actual == nil, nil
}

// make is the Keel cache maker: recovery first, then the provider. It
// persists raw replies and validated projections on the stage row, but
// publication happens in publish so every coalesced caller finishes its
// own analysis copy.
func (s *Stages) make(ctx context.Context, p prepared) (keelcache.Result, error) {
	spec := p.spec
	owner := spec.Scope.Owner
	if err := s.checkNotErased(ctx, owner, spec.Scope.WorkID); err != nil {
		return keelcache.Result{}, err
	}
	row, err := s.db.StageJobByID(ctx, owner, p.job.ID)
	if err != nil {
		return keelcache.Result{}, err
	}
	if row.Revision > 0 {
		return keelcache.Result{Payload: bytes.Clone(row.Projection), ContentType: "application/json"}, nil
	}
	if len(row.Validated) > 0 {
		transformed, err := spec.transformPayload(row.Validated)
		if err != nil {
			s.markFailed(ctx, owner, row.ID, err.Error())
			return keelcache.Result{}, err
		}
		if err := s.validateLocal(spec, transformed); err != nil {
			s.markFailed(ctx, owner, row.ID, err.Error())
			return keelcache.Result{}, err
		}
		return keelcache.Result{Payload: transformed, ContentType: "application/json"}, nil
	}
	if pending, err := s.db.HasPendingAttempt(ctx, owner, row.ID); err == nil && pending {
		s.markUncertain(ctx, owner, row.ID, "pending charge")
		return keelcache.Result{}, fmt.Errorf("%w: %s", ErrUncertain, row.ID)
	} else if err != nil {
		return keelcache.Result{}, err
	}
	if payload, err := s.recheckSaved(ctx, spec, row); err != nil {
		return keelcache.Result{}, err
	} else if payload != nil {
		return keelcache.Result{Payload: payload, ContentType: "application/json"}, nil
	}
	if err := s.db.MarkStageRunning(ctx, owner, row.ID); err != nil {
		return keelcache.Result{}, err
	}

	lo, hi := spec.RangeLo, spec.RangeHi
	for attempt := 1; attempt <= spec.MaxAttempts; attempt++ {
		if err := s.checkNotErased(ctx, owner, spec.Scope.WorkID); err != nil {
			return keelcache.Result{}, err
		}
		callID, err := s.db.StartCall(ctx, owner, row.ID, spec.Model)
		if err != nil {
			return keelcache.Result{}, err
		}
		req := savant.Request{
			Instructions:    spec.Instructions,
			Edition:         spec.Edition,
			Source:          spec.Source,
			Task:            fmt.Sprintf("%s\nrange:%d-%d\nregistry:%s", spec.TaskText, lo, hi, spec.RegistryHash),
			CacheKey:        p.key,
			MaxOutputTokens: spec.MaxOutputTokens,
			Schema:          spec.Schema,
			ReasoningEffort: spec.ReasoningEffort,
			Timeout:         spec.Timeout,
		}
		billing := store.Billing{Ref: callID, Reader: owner, Work: spec.Scope.WorkID, Admin: spec.Admin, Hold: spec.Hold}
		result, callErr := s.do(ctx, billing, spec.Task, req, nil)
		if callErr == nil {
			payload := []byte(result.Text)
			transformed, err := spec.transformPayload(payload)
			if err != nil {
				s.saveReply(ctx, owner, callID, result.Raw)
				s.failOrUncertain(ctx, owner, row.ID, callID, err)
				return keelcache.Result{}, err
			}
			if err := s.validateLocal(spec, transformed); err != nil {
				s.saveReply(ctx, owner, callID, result.Raw)
				s.failOrUncertain(ctx, owner, row.ID, callID, err)
				return keelcache.Result{}, err
			}
			// Commit-time gate: an erasure that began while the
			// provider ran refuses the validated write, so this
			// maker returns an error and the cache stores nothing.
			if err := s.checkNotErased(ctx, owner, spec.Scope.WorkID); err != nil {
				return keelcache.Result{}, err
			}
			if err := s.setValidated(ctx, owner, row.ID, transformed); err != nil {
				return keelcache.Result{}, err
			}
			s.saveReply(ctx, owner, callID, result.Raw)
			return keelcache.Result{Payload: transformed, ContentType: "application/json", ChargeRef: callID}, nil
		}
		s.saveReply(ctx, owner, callID, result.Raw)
		cleanup, cancel := detached(ctx)
		pending, perr := s.chargePending(cleanup, callID)
		if perr != nil {
			cancel()
			return keelcache.Result{}, errors.Join(callErr, perr)
		}
		if pending {
			s.markUncertain(cleanup, owner, row.ID, callErr.Error())
			cancel()
			return keelcache.Result{}, errors.Join(callErr, fmt.Errorf("%w: %s", ErrUncertain, callID))
		}
		cancel()
		if errors.Is(callErr, savant.ErrIncomplete) && attempt < spec.MaxAttempts && hi > lo {
			// Confirmed-billed incomplete output: keep the full
			// allowed input, shrink only the requested range.
			hi = lo + (hi-lo)/2
			continue
		}
		s.markFailed(ctx, owner, row.ID, callErr.Error())
		return keelcache.Result{}, callErr
	}
	return keelcache.Result{}, savant.ErrIncomplete
}

// recheckSaved looks again at answers already paid for, so a correction to our
// own output checks does not buy them twice. It tries the last answer of a
// stage that failed those checks, or, for a stage never sent, the answers the
// same request got under an earlier stage version. It returns nil when there is nothing usable and the
// caller should go on to a new attempt. Callers must have ruled out a pending
// charge.
func (s *Stages) recheckSaved(ctx context.Context, spec Spec, row store.StageJob) ([]byte, error) {
	owner := spec.Scope.Owner
	calls, err := s.db.CallsForJob(ctx, owner, row.ID)
	if err != nil {
		return nil, err
	}
	var replies [][]byte
	switch {
	case len(calls) == 0:
		if replies, err = s.db.EarlierReplies(ctx, owner, row.ID); err != nil {
			return nil, err
		}
	case row.Status == store.StageFailed && strings.HasPrefix(row.Error, savant.ErrOutput.Error()):
		if last := calls[len(calls)-1].Reply; last != nil {
			replies = [][]byte{last}
		}
	}
	var payload []byte
	for _, reply := range replies {
		text, err := savant.SavedText(reply, spec.Schema)
		if err != nil {
			continue
		}
		candidate, err := spec.transformPayload([]byte(text))
		if err == nil && s.validateLocal(spec, candidate) == nil {
			payload = candidate
			break
		}
	}
	if payload == nil {
		return nil, nil
	}
	if err := s.checkNotErased(ctx, owner, spec.Scope.WorkID); err != nil {
		return nil, err
	}
	if err := s.setValidated(ctx, owner, row.ID, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func (s *Stages) saveReply(ctx context.Context, owner, callID string, raw []byte) {
	if len(raw) == 0 {
		return
	}
	cleanup, cancel := detached(ctx)
	defer cancel()
	_ = s.db.SaveReply(cleanup, owner, callID, raw)
}

// Durability writes run under a detached context: when the triggering
// request or job context is cancelled (client disconnect, Runner.Cancel,
// test teardown), the classification must still land, or the row is
// stranded in "running" with a pending charge nobody can see.
func (s *Stages) setValidated(ctx context.Context, owner, jobID string, payload []byte) error {
	cleanup, cancel := detached(ctx)
	defer cancel()
	return s.db.SetStageValidated(cleanup, owner, jobID, payload)
}

func (s *Stages) markFailed(ctx context.Context, owner, jobID, cause string) {
	cleanup, cancel := detached(ctx)
	defer cancel()
	_ = s.db.MarkStageFailed(cleanup, owner, jobID, cause)
}

func (s *Stages) markUncertain(ctx context.Context, owner, jobID, cause string) {
	cleanup, cancel := detached(ctx)
	defer cancel()
	_ = s.db.MarkStageUncertain(cleanup, owner, jobID, cause)
}

func (s *Stages) markCommitted(ctx context.Context, owner, jobID string) {
	cleanup, cancel := detached(ctx)
	defer cancel()
	_ = s.db.MarkStageCommitted(cleanup, owner, jobID)
}

func (s *Stages) failOrUncertain(ctx context.Context, owner, jobID, chargeRef string, err error) {
	cleanup, cancel := detached(ctx)
	defer cancel()
	pending, perr := s.chargePending(cleanup, chargeRef)
	if perr == nil && pending {
		_ = s.db.MarkStageUncertain(cleanup, owner, jobID, err.Error())
		return
	}
	_ = s.db.MarkStageFailed(cleanup, owner, jobID, err.Error())
}

// checkScope reports ErrStaleScope unless the spec's scope generation
// is still the session's current one. Every publish return path runs
// it — including already-committed rows — because a stage publishes
// only while its scope is current (see Spec), even when no write
// remains to be made.
func (s *Stages) checkScope(ctx context.Context, spec Spec) error {
	current, err := s.db.Scope(ctx, spec.Scope.Owner, spec.Scope.ID)
	if err != nil {
		return err
	}
	if current != spec.Scope {
		return store.ErrStaleScope
	}
	return nil
}

// publish commits this caller's stage and returns the revision and
// bytes THIS row committed. The durable row is authoritative over the
// cache payload: a cache entry may have been overwritten by another
// analysis's maker under a shared (public) key, and a previously
// validated projection outranks a differing payload. Every caller also
// runs its own local validation over the bytes it is about to publish,
// including cache-hit callers whose spec the maker never saw. When the
// spec carries a Transform, publish applies it per caller to the
// effective (validated or cache) bytes before committing, so the
// committed projection is this caller's published form; the result is
// then validated for every caller. The scope freshness check inside
// CommitStageScoped re-runs on every retry attempt inside the commit
// transaction, closing the check/commit gap.
func (s *Stages) publish(ctx context.Context, p prepared, payload []byte) (int64, []byte, error) {
	spec := p.spec
	owner := spec.Scope.Owner
	if err := s.checkNotErased(ctx, owner, spec.Scope.WorkID); err != nil {
		return 0, nil, err
	}
	row, err := s.db.StageJobByID(ctx, owner, p.job.ID)
	if err != nil {
		return 0, nil, err
	}
	if row.Revision > 0 {
		// Committed rows are never transformed: their bytes were
		// published for this caller at commit time and must
		// re-validate fail-closed. Stale or tampered committed bytes
		// therefore fail here until a stage/key version bump makes a
		// new stage row.
		if err := s.validateLocal(spec, row.Projection); err != nil {
			return 0, nil, err
		}
		if err := s.checkScope(ctx, spec); err != nil {
			return 0, nil, err
		}
		s.markCommitted(ctx, owner, row.ID)
		return row.Revision, bytes.Clone(row.Projection), nil
	}
	effective := payload
	if len(row.Validated) > 0 {
		effective = row.Validated
	}
	transformed, err := spec.transformPayload(effective)
	if err != nil {
		return 0, nil, err
	}
	effective = transformed
	if err := s.validateLocal(spec, effective); err != nil {
		return 0, nil, err
	}
	if err := s.checkScope(ctx, spec); err != nil {
		return 0, nil, err
	}
	if len(row.Validated) == 0 {
		if err := s.setValidated(ctx, owner, row.ID, effective); err != nil {
			return 0, nil, err
		}
	}
	for range commitRetries {
		snap, err := s.db.Snapshot(ctx, owner, spec.AnalysisID)
		if err != nil {
			return 0, nil, err
		}
		rev, err := s.db.CommitStageScoped(ctx, owner, row.ID, snap.Revision, spec.Scope, json.RawMessage(effective))
		if err == nil {
			s.markCommitted(ctx, owner, row.ID)
			return rev, bytes.Clone(effective), nil
		}
		if errors.Is(err, store.ErrStaleScope) {
			return 0, nil, store.ErrStaleScope
		}
		if errors.Is(err, store.ErrInvalid) {
			// Cross-session rebind race: a concurrent presenter of
			// the same stage (another session of this owner) may
			// have rebound the row to its scope while our maker was
			// in flight, so our row binding now fails. Reload: if
			// the other presenter has since committed, return that
			// committed result exactly like the committed-row path
			// above. If the row is still uncommitted, rebind it
			// back to our presenting scope and CONTINUE the bounded
			// commit-retry loop — last publisher wins, and the next
			// pass either commits for us or returns the now-committed
			// row. Presenters ping-ponging rebinds are bounded by
			// commitRetries DB round-trips, never a spin loop.
			current, rerr := s.db.StageJobByID(ctx, owner, p.job.ID)
			if rerr != nil {
				return 0, nil, err
			}
			if current.Revision > 0 {
				if err := s.validateLocal(spec, current.Projection); err != nil {
					return 0, nil, err
				}
				if err := s.checkScope(ctx, spec); err != nil {
					return 0, nil, err
				}
				return current.Revision, bytes.Clone(current.Projection), nil
			}
			if _, rerr := s.db.RebindStageScope(ctx, owner, p.job.ID, spec.Scope.ID, spec.Scope.CacheKey()); rerr != nil {
				return 0, nil, err
			}
			continue
		}
		if !errors.Is(err, store.ErrConflict) {
			return 0, nil, err
		}
		// Another stage of this analysis published first; our
		// validated projection is already durable, so retrying the
		// commit costs nothing.
		row, err = s.db.StageJobByID(ctx, owner, p.job.ID)
		if err != nil {
			return 0, nil, err
		}
		if row.Revision > 0 {
			if err := s.validateLocal(spec, row.Projection); err != nil {
				return 0, nil, err
			}
			if err := s.checkScope(ctx, spec); err != nil {
				return 0, nil, err
			}
			return row.Revision, bytes.Clone(row.Projection), nil
		}
	}
	return 0, nil, store.ErrConflict
}

// RunAsync starts a stage on the Keel job runner and returns the Keel
// job id at once. The work outlives the caller's context. Concurrent
// calls for the same stage coalesce onto one maker through the cache,
// but each call still starts its own Keel job; the stage row links only
// the latest started id (see JobResult), so polling callers must always
// use the most recent id this function returned for the stage.
func (s *Stages) RunAsync(ctx context.Context, spec Spec) (string, error) {
	if s.runner == nil {
		return "", ErrRunnerUnavailable
	}
	p, err := s.prepare(ctx, spec)
	if err != nil {
		return "", err
	}
	id, err := s.runner.StartKind(ctx, StageKind, func(jctx context.Context, progress func(job.Progress)) ([]byte, error) {
		progress(job.Progress{Stage: "running"})
		out, err := s.runPrepared(jctx, p)
		if err != nil {
			return nil, job.Failure{Code: failureCode(err), Err: err}
		}
		detail, _ := json.Marshal(map[string]any{"revision": out.Revision})
		progress(job.Progress{Stage: "committed", Current: &out.Revision, Detail: detail})
		return out.Projection, nil
	})
	if err != nil {
		return "", err
	}
	// Link the stage row to its Keel job under a detached context and
	// surface failures: an unlinked job cannot be resolved by owner
	// (JobResult/CancelJob), so fail the start and cancel the orphan
	// rather than silently returning an unowned id.
	cleanup, cancel := detached(ctx)
	linkErr := s.db.SetStageKeelJob(cleanup, spec.Scope.Owner, p.job.ID, id)
	cancel()
	if linkErr != nil {
		_ = s.runner.Cancel(id)
		return "", linkErr
	}
	return id, nil
}

// RunSelectedChapterAsync is RunAsync with interactive promotion.
func (s *Stages) RunSelectedChapterAsync(ctx context.Context, spec Spec) (string, error) {
	spec.Task = SelectedChapter
	return s.RunAsync(ctx, spec)
}

// JobResult reads a Keel job's state by id for its owner only. The id
// is resolved through the stage row first (keel_job_id joined to the
// analysis owner), so a foreign, unknown or empty id is
// store.ErrNotFound, indistinguishable from a missing stage. Only the
// latest linked attempt resolves: starting a newer RunAsync for the
// same stage supersedes the previous keel_job_id, after which the older
// id reads as ErrNotFound (its Keel record still exists in the runner
// store, but this ownership-checked surface no longer resolves it).
// Polling callers — including the T4.5 HTTP layer — must use the most
// recent id returned for the stage; per-attempt polling history would
// need append-only linkage, which stages do not keep.
func (s *Stages) JobResult(ctx context.Context, owner, jobID string) (job.Result, error) {
	if s.runner == nil {
		return job.Result{}, ErrRunnerUnavailable
	}
	if _, err := s.db.StageByKeelJob(ctx, owner, jobID); err != nil {
		return job.Result{}, err
	}
	return s.runner.Result(ctx, jobID)
}

// CancelJob asks a running stage job to stop, for its owner only (see
// JobResult; only the latest linked attempt resolves, superseded ids
// are ErrNotFound). Interruption here is cooperative; an in-flight
// provider attempt is classified by its charge, never silently replayed.
func (s *Stages) CancelJob(ctx context.Context, owner, jobID string) error {
	if s.runner == nil {
		return ErrRunnerUnavailable
	}
	if _, err := s.db.StageByKeelJob(ctx, owner, jobID); err != nil {
		return err
	}
	return s.runner.Cancel(jobID)
}

func failureCode(err error) string {
	switch {
	case errors.Is(err, ErrUncertain):
		return "uncertain"
	case errors.Is(err, store.ErrStaleScope):
		return "stale_scope"
	case errors.Is(err, savant.ErrIncomplete):
		return "incomplete"
	case errors.Is(err, store.ErrNotFound):
		return "not_found"
	case savant.ReaderMessage(err) != "":
		return "too_long"
	default:
		return ""
	}
}

// ReconcileState classifies a stage for an operator without any
// provider call.
type ReconcileState string

const (
	ReconcileCommitted        ReconcileState = "committed"
	ReconcilePublishable      ReconcileState = "publishable"
	ReconcileStaleScope       ReconcileState = "stale_scope"
	ReconcileUncertain        ReconcileState = "uncertain"
	ReconcileReplyUnvalidated ReconcileState = "reply_unvalidated"
	ReconcileRetryable        ReconcileState = "retryable"
	ReconcileFailed           ReconcileState = "failed"
	ReconcilePending          ReconcileState = "pending"
)

// Report is a stage's reconciliation verdict.
type Report struct {
	Job        store.StageJob
	State      ReconcileState
	Calls      []store.Call
	PendingRef string // Unconfirmed billing reference, when uncertain.
	Revision   int64
}

// Reconcile inspects durable state only. A validated-but-unpublished
// stage is published when its scope is still current; an unconfirmed
// attempt is reported and left untouched. validate, when non-nil, is
// the caller's local check and must pass over the validated bytes
// before anything is published (mirroring publish on the Run path).
// Validated bytes are already in published form when the producing
// spec carried a Transform, so a reconcile publish commits them as-is;
// callers that materialize derived records from a committed projection
// heal from the committed bytes (see atlas.Service.Get).
//
// Residual window:
// two settled shapes have no validated projection to publish. (a) The
// local Validate rejection path saves the raw reply for diagnostics
// and then fails before SetStageValidated, so the attempt reports
// reply_unvalidated below. (b) A crash between the provider call
// settling and the reply being saved leaves a settled charge, no
// reply and no validated projection; that attempt reports retryable
// below. A rerun of shape (a) first rechecks the saved reply (see
// recheckSaved) and dispatches only if it still fails. Otherwise a rerun
// dispatches a fresh attempt under a new billing reference and may pay
// again for either shape. The window never applies to pending charges: an
// unconfirmed attempt is classified uncertain below regardless of any
// saved reply.
func (s *Stages) Reconcile(ctx context.Context, owner, jobID string, validate func(json.RawMessage) error) (Report, error) {
	row, err := s.db.StageJobByID(ctx, owner, jobID)
	if err != nil {
		return Report{}, err
	}
	calls, err := s.db.CallsForJob(ctx, owner, jobID)
	if err != nil {
		return Report{}, err
	}
	rep := Report{Job: row, Calls: calls, Revision: row.Revision}
	if row.Revision > 0 {
		rep.State = ReconcileCommitted
		return rep, nil
	}
	if len(row.Validated) > 0 && json.Valid(row.Validated) {
		current, err := s.db.Scope(ctx, owner, row.SessionID)
		if err != nil {
			return Report{}, err
		}
		if current.CacheKey() != row.ScopeKey {
			rep.State = ReconcileStaleScope
			return rep, nil
		}
		p := prepared{job: row, spec: Spec{AnalysisID: row.AnalysisID, Scope: current, Validate: validate}}
		rev, _, err := s.publish(ctx, p, row.Validated)
		if err != nil {
			return Report{}, err
		}
		rep.State = ReconcileCommitted
		rep.Revision = rev
		rep.Job, err = s.db.StageJobByID(ctx, owner, jobID)
		return rep, err
	}
	// Pending charges outrank every other classification, including a
	// saved raw reply: admission can hold a charge pending while the
	// reply exists (usage-less outcomes), and that attempt is still
	// unconfirmed money that must stay visible, never replayed.
	for _, c := range calls {
		pending, err := s.chargePending(ctx, c.ID)
		if err != nil {
			return Report{}, err
		}
		if pending {
			rep.State = ReconcileUncertain
			rep.PendingRef = c.ID
			return rep, nil
		}
	}
	for _, c := range calls {
		if c.Reply != nil {
			rep.State = ReconcileReplyUnvalidated
			return rep, nil
		}
	}
	switch row.Status {
	case store.StageFailed:
		rep.State = ReconcileFailed
	case store.StageUncertain:
		// No pending charge found above: the hold was resolved
		// after the stage was marked. Safe to run again.
		rep.State = ReconcileRetryable
	default:
		if len(calls) > 0 {
			rep.State = ReconcileRetryable
		} else {
			rep.State = ReconcilePending
		}
	}
	return rep, nil
}

// Uncertain lists the owner's unconfirmed attempts for reconciliation.
func (s *Stages) Uncertain(ctx context.Context, owner string) ([]store.UncertainAttempt, error) {
	return s.db.UncertainAttempts(ctx, owner)
}
