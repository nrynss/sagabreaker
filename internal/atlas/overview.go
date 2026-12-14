// Overview extraction: one background stage over the full permitted
// source prefix for a reading scope. The stage projection committed
// through analysis.Stages is the published overview (Go IDs, retained
// local keys, evidence anchors) produced by the Spec Transform; the
// same cast is recorded in the store with evidence IDs. A restricted
// overview is generated from the restricted prefix only (reader.View
// prompt source), never by filtering a whole-work result, so an alias
// revealed after the limit cannot appear in it.
//
// Evidence resolution path for T4.5 readers of a snapshot projection:
// PublishedOverview anchors (chapter + original/normalized ranges)
// resolve via store.EvidenceByPassage(owner, analysisID,
// throughResolved, anchor...) to an evidence ID, then store.Evidence
// returns the passage. Service.Get/Character/Beat/Thread apply the
// same resolution through the recorded cast.
//
// Crash healing: if the process dies between stage commit and cast
// recording, Service.Get (and any read or Run replay) re-materializes
// the cast from the committed published projection with no provider
// call, idempotently. The committed projection is authoritative.
package atlas

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
	"github.com/nrynss/sagabreaker/prompts"
)

// Stage and version dimensions of the overview cache key.
const (
	StageName = "overview"
	// v2: anchor-based ID derivation (absolute token position).
	// v3: one-place quotes ignore anchors, and whole-work beats keep their
	// place when a character is dropped. Saved v2 answers are reused.
	StageVersion = "v3"
	SchemaName   = "overview"
)

// OverviewSchema is the strict extraction schema. It stays inside the
// provider subset savant enforces: closed objects, every property
// required, scalars, arrays and one enum only. Bounds that the subset
// cannot express (caps, lengths, references, evidence) are enforced by
// parseCandidate on every publish path.
func OverviewSchema() *savant.Schema {
	return &savant.Schema{Name: SchemaName, Definition: []byte(overviewSchemaJSON)}
}

const overviewSchemaJSON = `{
  "type": "object",
  "properties": {
    "characters": {"type": "array", "items": {"type": "object", "properties": {
      "key": {"type": "string"},
      "name": {"type": "string"},
      "unresolved": {"type": "boolean"},
      "aliases": {"type": "array", "items": {"type": "object", "properties": {
        "name": {"type": "string"},
        "context": {"type": "string"},
        "quote": {"type": "string"},
        "chapter": {"type": "integer"},
        "before": {"type": "string"},
        "after": {"type": "string"}
      }, "required": ["name", "context", "quote", "chapter", "before", "after"], "additionalProperties": false}},
      "first_quote": {"type": "string"},
      "first_chapter": {"type": "integer"},
      "first_before": {"type": "string"},
      "first_after": {"type": "string"}
    }, "required": ["key", "name", "unresolved", "aliases", "first_quote", "first_chapter", "first_before", "first_after"], "additionalProperties": false}},
    "beats": {"type": "array", "items": {"type": "object", "properties": {
      "key": {"type": "string"},
      "title": {"type": "string"},
      "kind": {"type": "string", "enum": ["introduction", "discovery", "choice", "reversal", "reunion", "resolution", "turning_point", "other"]},
      "chapter": {"type": "integer"},
      "reveal_chapter": {"type": "integer"},
      "character_keys": {"type": "array", "items": {"type": "string"}},
      "thread_keys": {"type": "array", "items": {"type": "string"}},
      "quote": {"type": "string"},
      "before": {"type": "string"},
      "after": {"type": "string"}
    }, "required": ["key", "title", "kind", "chapter", "reveal_chapter", "character_keys", "thread_keys", "quote", "before", "after"], "additionalProperties": false}},
    "threads": {"type": "array", "items": {"type": "object", "properties": {
      "key": {"type": "string"},
      "title": {"type": "string"},
      "quote": {"type": "string"},
      "chapter": {"type": "integer"},
      "before": {"type": "string"},
      "after": {"type": "string"}
    }, "required": ["key", "title", "quote", "chapter", "before", "after"], "additionalProperties": false}}
  },
  "required": ["characters", "beats", "threads"],
  "additionalProperties": false
}`

// Service runs overview extraction over reader views and stages.
type Service struct {
	db     *store.Store
	stages *analysis.Stages
	reader *reader.Reader
}

// New builds an overview service. stages may be a synchronous-only
// Stages (nil job runner): Run is synchronous and needs no runner.
func New(db *store.Store, stages *analysis.Stages, rd *reader.Reader) *Service {
	return &Service{db: db, stages: stages, reader: rd}
}

// Result is one published overview plus its stage receipts.
//
// CacheHit reports that this Run dispatched no provider attempt for
// the stage. It is measured by counting durable provider attempts on
// the stage row across the Run, so concurrent Runs coalesced onto the
// same stage share attribution: an attempt made by a concurrent caller
// for the same row counts against every waiter, and a hit after a
// concurrent maker is still a hit for later callers. When the row
// measurement is unavailable, CacheHit falls back to whether this
// analysis's stage was already committed before the Run (recovery
// evidence), never to the presence of a charge reference — a same-owner
// replay legitimately names the historic paying attempt in ChargeRef.
// ProviderUsage sums the persisted charges of attempts in the measured
// window (all attempts, not just the last, e.g. shrink retries),
// including provider cached-input tokens as recorded by admission;
// it is nil on a cache hit. EvidenceCounts tallies the exact/
// ambiguous/rejected evidence resolutions of the published projection
// revalidated for this Run (a successful run is all-exact by
// construction; the counts make that auditable per run).
type Result struct {
	Overview       Overview        `json:"overview"`
	JobID          string          `json:"job_id"`
	ChargeRef      string          `json:"charge_ref,omitempty"`
	Revision       int64           `json:"revision"`
	CacheHit       bool            `json:"cache_hit"`
	ProviderUsage  *savant.Usage   `json:"provider_usage,omitempty"`
	EvidenceCounts evidence.Counts `json:"evidence_counts"`
}

// Run extracts (or replays) the overview for one analysis at the
// session's current reading limit. It opens the reader view (so the
// source sent is exactly the permitted prefix for that scope),
// transforms the candidate to the published projection in publish
// (validated for every caller), then records the cast with derived
// stable IDs. A replay of the same analysis and scope returns the
// committed projection without a provider call and re-records the
// identical cast. An explicit limit equal to the last chapter is
// normalized to whole-work for key and storage purposes.
func (s *Service) Run(ctx context.Context, owner, analysisID, sessionID string) (Result, error) {
	if s == nil || s.db == nil || s.stages == nil || s.reader == nil ||
		strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || strings.TrimSpace(sessionID) == "" {
		return Result{}, store.ErrInvalid
	}
	v, err := s.reader.Open(ctx, owner, sessionID)
	if err != nil {
		return Result{}, err
	}
	defer v.Close()
	scope := v.Scope()
	snap, err := s.db.Snapshot(ctx, owner, analysisID)
	if err != nil {
		return Result{}, err
	}
	if snap.WorkID != scope.WorkID {
		return Result{}, store.ErrInvalid
	}
	committedBefore := make(map[string]int64, len(snap.Stages))
	for _, st := range snap.Stages {
		committedBefore[st.ID] = st.Revision
	}
	prompt, err := v.Prompt(nil)
	if err != nil {
		return Result{}, err
	}
	doc, err := s.db.Document(ctx, owner, scope.WorkID)
	if err != nil {
		return Result{}, err
	}
	chapters, err := v.ReadingChapters()
	if err != nil {
		return Result{}, err
	}
	totalChapters := len(doc.Chapters)
	doc.Chapters = chapters
	through := v.Through()
	// An explicit limit naming the last chapter is semantically the
	// whole work; normalize it to 0 for key and storage purposes. A
	// genuinely restricted limit (through < total chapters) is kept.
	effective := scope.Through
	if effective != 0 && effective == totalChapters {
		effective = 0
	}

	schema := OverviewSchema()
	// The overview stage creates the cast registry; no registry
	// contents are sent to the provider for it, so its registry hash
	// is the stable empty hash. A varying registry hash is reserved
	// for future stages that consume an existing cast.
	registryHash := analysis.RegistryHashOf(nil)
	spec := analysis.Spec{
		AnalysisID: analysisID, Scope: scope, Task: analysis.Extraction,
		Stage: StageName, StageVersion: StageVersion, PromptVersion: prompts.OverviewVersion,
		Schema: schema, Model: savant.Model, RangeLo: 1, RangeHi: through,
		RegistryHash:     registryHash,
		EffectiveThrough: &effective,
		Instructions:     prompts.Overview, Edition: scope.EditionHash, Source: prompt.Source,
		TaskText: "Extract a bounded overview from the supplied source only: at most 20 central " +
			"characters with first-appearance evidence and aliases, at most 50 major beats and at " +
			"most 10 threads. Use local keys only (c1, b1, t1). Keep distinct people separate " +
			"even when they share a title; mark unresolved identities unresolved instead of merging.",
		Transform: func(raw json.RawMessage) (json.RawMessage, error) {
			return transformOverview(analysisID, doc, through, effective, raw)
		},
		Validate: func(raw json.RawMessage) error {
			_, _, _, err := parsePublished(analysisID, doc, through, effective, raw)
			return err
		},
	}

	fits, err := s.stages.Fits(spec)
	if err != nil {
		return Result{}, err
	}
	if fits && savant.EstimateText(spec.Edition, spec.Source) > longTextTokens {
		spec = longSpec(spec, doc, through)
	}
	if !fits && s.stages.Split().Overviews {
		combined, release, err := s.partsSpec(v.Context(), v, spec, doc)
		defer release()
		switch {
		case err == nil:
			spec = combined
		case !errors.Is(err, savant.ErrOversize):
			return Result{}, err
		}
	}
	// A text still too long goes on as it is: the stage then refuses it before
	// any call and records why.

	measureJobID, callsBefore, measureOK := s.measure(ctx, owner, scope, spec)
	out, err := s.stages.Run(v.Context(), spec)
	if err != nil {
		return Result{}, err
	}
	ov, cand, counts, err := parsePublished(analysisID, doc, through, effective, out.Projection)
	if err != nil {
		return Result{}, err
	}
	ov.Through = effective
	// Re-check the view, then record the cast under a detached bounded
	// context: cancellation of the triggering request must not strand a
	// committed stage without its cast (Get heals regardless).
	if err := v.Check(); err != nil {
		return Result{}, err
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(v.Context()), 5*time.Second)
	stored, err := s.db.UpsertCast(writeCtx, owner, analysisID, effective, through, castRecord(ov, cand, out.Revision))
	cancel()
	if err != nil {
		return Result{}, err
	}

	res := Result{
		Overview: overviewFromStored(stored), JobID: out.JobID, ChargeRef: out.ChargeRef,
		Revision: out.Revision, EvidenceCounts: counts,
	}
	if rev, wasCommitted := committedBefore[out.JobID]; wasCommitted && rev == out.Revision {
		res.CacheHit = true
	}
	if measureOK {
		jobID := measureJobID
		if out.JobID != "" {
			jobID = out.JobID
		}
		if calls, err := s.db.CallsForJob(ctx, owner, jobID); err == nil && len(calls) >= callsBefore {
			window := calls[callsBefore:]
			res.CacheHit = len(window) == 0
			if len(window) > 0 {
				var sum savant.Usage
				any := false
				for _, c := range window {
					charge, err := s.db.Charge(ctx, c.ID)
					if err == nil && charge.Usage != nil {
						sum.Input += charge.Usage.Input
						sum.CachedInput += charge.Usage.CachedInput
						sum.Output += charge.Usage.Output
						sum.Reasoning += charge.Usage.Reasoning
						sum.Total += charge.Usage.Total
						any = true
					}
				}
				if any {
					res.ProviderUsage = &sum
				}
			}
		}
	}
	return res, nil
}

// ExtraStagesEligible reports whether this session should run whole-book
// extra stages (beats and continuity): whole-book scope (effective == 0)
// and estimated source size within longTextTokens.
func (s *Service) ExtraStagesEligible(ctx context.Context, owner, sessionID string) (int, bool, error) {
	if s == nil || s.db == nil || s.reader == nil ||
		strings.TrimSpace(owner) == "" || strings.TrimSpace(sessionID) == "" {
		return 0, false, store.ErrInvalid
	}
	v, err := s.reader.Open(ctx, owner, sessionID)
	if err != nil {
		return 0, false, err
	}
	defer v.Close()
	scope := v.Scope()
	doc, err := s.db.Document(ctx, owner, scope.WorkID)
	if err != nil {
		return 0, false, err
	}
	totalChapters := len(doc.Chapters)
	effective := scope.Through
	if effective != 0 && effective == totalChapters {
		effective = 0
	}
	if effective != 0 || totalChapters == 0 {
		return totalChapters, false, nil
	}
	prompt, err := v.Prompt(nil)
	if err != nil {
		return 0, false, err
	}
	return totalChapters, savant.EstimateText(scope.EditionHash, prompt.Source) <= longTextTokens, nil
}

// measure resolves the durable stage row for spec exactly as
// analysis.Stages.prepare does and reports how many provider attempts
// it already has. Failures are not fatal: Run proceeds and falls back
// to committed-before recovery evidence for its cache-hit signal.
func (s *Service) measure(ctx context.Context, owner string, scope store.ReadingScope, spec analysis.Spec) (string, int, bool) {
	work, err := s.db.Work(ctx, owner, scope.WorkID)
	if err != nil {
		return "", 0, false
	}
	effective := spec.EffectiveThroughValue()
	parts := analysis.StageKeyParts{
		OwnerScope:    analysis.OwnerScopeFor(work.Public, owner, effective),
		WorkID:        scope.WorkID,
		EditionHash:   scope.EditionHash,
		SourceHash:    analysis.SourceHashOf(spec.Source),
		Model:         savant.Model,
		Stage:         StageName,
		StageVersion:  spec.StageVersion,
		PromptVersion: spec.PromptVersion,
		SchemaName:    spec.Schema.Name,
		SchemaHash:    analysis.SchemaHashOf(spec.Schema),
		RangeLo:       spec.RangeLo,
		RangeHi:       spec.RangeHi,
		Through:       effective,
		RegistryHash:  spec.RegistryHash,
	}
	key, err := analysis.StageCacheKey(parts)
	if err != nil {
		return "", 0, false
	}
	row, err := s.db.CreateStageJob(ctx, owner, store.StageJobInput{
		AnalysisID: spec.AnalysisID, Stage: StageName, CacheKey: key, ScopeKey: scope.CacheKey(),
		SessionID: scope.ID, OwnerScope: parts.OwnerScope, StageVersion: spec.StageVersion,
		PromptVersion: spec.PromptVersion, SchemaName: spec.Schema.Name, SchemaHash: parts.SchemaHash,
		Model: savant.Model, RangeLo: spec.RangeLo, RangeHi: spec.RangeHi,
		RegistryHash: spec.RegistryHash, Through: effective,
	})
	if err != nil {
		return "", 0, false
	}
	calls, err := s.db.CallsForJob(ctx, owner, row.ID)
	if err != nil {
		return row.ID, 0, false
	}
	return row.ID, len(calls), true
}

// normalizeThrough maps a caller-supplied limit to the stored
// effective limit (explicit last chapter ≡ whole work) and returns
// the analysis's work ID. Through values must be derived by callers
// from their authenticated session scope (see Get).
func (s *Service) normalizeThrough(ctx context.Context, owner, analysisID string, through int) (int, string, error) {
	if through < 0 {
		return 0, "", store.ErrNotFound
	}
	snap, err := s.db.Snapshot(ctx, owner, analysisID)
	if err != nil {
		return 0, "", err
	}
	if through == 0 {
		return 0, snap.WorkID, nil
	}
	doc, err := s.db.Document(ctx, owner, snap.WorkID)
	if err != nil {
		return 0, "", err
	}
	if through == len(doc.Chapters) {
		return 0, snap.WorkID, nil
	}
	return through, snap.WorkID, nil
}

// heal materializes the cast for one effective limit from its
// committed published projection, with no provider call. It returns
// ErrNotFound when no committed overview exists at that limit.
func (s *Service) heal(ctx context.Context, owner, analysisID string, rawThrough, effective int, workID string) (Overview, error) {
	doc, err := s.db.Document(ctx, owner, workID)
	if err != nil {
		return Overview{}, err
	}
	start := doc.Body.Start
	for i := range doc.Chapters {
		doc.Chapters[i].Start = start
		start = doc.Chapters[i].End
	}
	projection, revision, foundThrough, err := s.committedProjection(ctx, owner, analysisID, rawThrough, effective)
	if err != nil {
		return Overview{}, err
	}
	throughResolved := foundThrough
	if foundThrough == 0 {
		throughResolved = len(doc.Chapters)
	}
	ov, cand, _, err := parsePublished(analysisID, doc, throughResolved, foundThrough, projection)
	if err != nil {
		return Overview{}, err
	}
	ov.Through = effective
	if _, err := s.db.UpsertCast(ctx, owner, analysisID, effective, throughResolved, castRecord(ov, cand, revision)); err != nil {
		return Overview{}, err
	}
	stored, err := s.db.Cast(ctx, owner, analysisID, effective)
	if err != nil {
		return Overview{}, err
	}
	return overviewFromStored(stored), nil
}

// committedProjection returns the latest committed overview bytes,
// their stage revision and the stored through they were found at
// (effective, or the raw explicit limit for legacy rows).
func (s *Service) committedProjection(ctx context.Context, owner, analysisID string, rawThrough, effective int) ([]byte, int64, int, error) {
	projection, revision, err := s.db.StageProjection(ctx, owner, analysisID, StageName, effective)
	if err == nil {
		return projection, revision, effective, nil
	}
	if errors.Is(err, store.ErrNotFound) && rawThrough != effective {
		// Legacy rows stored the raw explicit limit.
		projection, revision, err = s.db.StageProjection(ctx, owner, analysisID, StageName, rawThrough)
		if err == nil {
			return projection, revision, rawThrough, nil
		}
	}
	return nil, 0, 0, err
}

// healIfStale fully re-materializes a recorded cast when it is
// detectably partial (row counts differ from the committed
// projection) or stale (its recorded stage revision differs from the
// latest committed stage revision at this limit). It reports whether
// healing happened. A cast with no committed projection to compare
// against is trusted as-is; a same-count, same-revision cast is
// trusted (content tampering inside cast rows is not detectable
// cheaply and remains fail-closed only at the stage layer).
func (s *Service) healIfStale(ctx context.Context, owner, analysisID string, rawThrough, effective int, workID string, stored store.StoredCast) (Overview, bool, error) {
	projection, revision, _, err := s.committedProjection(ctx, owner, analysisID, rawThrough, effective)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return Overview{}, false, nil
		}
		return Overview{}, false, err
	}
	var pub PublishedOverview
	if err := json.Unmarshal(projection, &pub); err != nil {
		return Overview{}, false, nil
	}
	countsMatch := len(pub.Characters) == len(stored.Characters) &&
		len(pub.Beats) == len(stored.Beats) && len(pub.Threads) == len(stored.Threads)
	if countsMatch && revision == stored.StageRevision {
		return Overview{}, false, nil
	}
	ov, err := s.heal(ctx, owner, analysisID, rawThrough, effective, workID)
	if err != nil {
		return Overview{}, false, err
	}
	return ov, true, nil
}

// Get returns the recorded overview for one analysis and limit,
// healing when needed (no provider call): a wholly missing cast is
// materialized from the committed stage projection, and a partial
// cast (row counts differing from the projection) or stale cast
// (recorded stage revision behind the latest committed revision at
// this limit) is fully re-materialized. Limitation: a cast whose row
// counts and stage revision both match the projection is trusted
// without content comparison, and a cast with no committed projection
// at its limit is trusted as-is. A missing or foreign analysis, limit
// or (for missing casts) committed overview is store.ErrNotFound.
//
// The through argument MUST be derived by the caller from its
// authenticated session scope (the reader's current limit), never
// accepted as an unbounded request value: T4.5 wiring must pass the
// session scope's Through, or a whole-work result could be served to
// a restricted reader. An explicit last-chapter limit is normalized
// to whole-work.
func (s *Service) Get(ctx context.Context, owner, analysisID string, through int) (Overview, error) {
	if s == nil || s.db == nil {
		return Overview{}, store.ErrInvalid
	}
	effective, workID, err := s.normalizeThrough(ctx, owner, analysisID, through)
	if err != nil {
		return Overview{}, err
	}
	stored, err := s.db.Cast(ctx, owner, analysisID, effective)
	if err == nil {
		if ov, healed, herr := s.healIfStale(ctx, owner, analysisID, through, effective, workID, stored); herr != nil {
			return Overview{}, herr
		} else if healed {
			return ov, nil
		}
		return overviewFromStored(stored), nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return Overview{}, err
	}
	return s.heal(ctx, owner, analysisID, through, effective, workID)
}

// Character resolves one published character ID within its analysis
// and limit, healing the cast first if needed. The through argument
// MUST be derived from the caller's session scope (see Get); a
// restricted cast never resolves a whole-work-only person, even when
// the same stable ID exists at another limit. Foreign, unknown and
// empty IDs are store.ErrNotFound.
func (s *Service) Character(ctx context.Context, owner, analysisID string, through int, id string) (Character, error) {
	if s == nil || s.db == nil {
		return Character{}, store.ErrInvalid
	}
	if strings.TrimSpace(id) == "" {
		return Character{}, store.ErrNotFound
	}
	effective, _, err := s.normalizeThrough(ctx, owner, analysisID, through)
	if err != nil {
		return Character{}, err
	}
	if c, err := s.db.Character(ctx, owner, analysisID, effective, id); err == nil {
		return characterFromStored(c), nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return Character{}, err
	}
	ov, err := s.Get(ctx, owner, analysisID, through)
	if err != nil {
		return Character{}, err
	}
	for _, c := range ov.Characters {
		if c.ID == id {
			return c, nil
		}
	}
	return Character{}, store.ErrNotFound
}

// Beat resolves one published beat ID within its analysis and limit,
// healing the cast first if needed. Through MUST be session-derived
// (see Get). Foreign, unknown and empty IDs are store.ErrNotFound.
func (s *Service) Beat(ctx context.Context, owner, analysisID string, through int, id string) (Beat, error) {
	if s == nil || s.db == nil {
		return Beat{}, store.ErrInvalid
	}
	if strings.TrimSpace(id) == "" {
		return Beat{}, store.ErrNotFound
	}
	effective, _, err := s.normalizeThrough(ctx, owner, analysisID, through)
	if err != nil {
		return Beat{}, err
	}
	if b, err := s.db.Beat(ctx, owner, analysisID, effective, id); err == nil {
		return beatFromStored(b), nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return Beat{}, err
	}
	ov, err := s.Get(ctx, owner, analysisID, through)
	if err != nil {
		return Beat{}, err
	}
	for _, b := range ov.Beats {
		if b.ID == id {
			return b, nil
		}
	}
	return Beat{}, store.ErrNotFound
}

// Thread resolves one published thread ID within its analysis and
// limit, healing the cast first if needed. Through MUST be
// session-derived (see Get). Foreign, unknown and empty IDs are
// store.ErrNotFound.
func (s *Service) Thread(ctx context.Context, owner, analysisID string, through int, id string) (Thread, error) {
	if s == nil || s.db == nil {
		return Thread{}, store.ErrInvalid
	}
	if strings.TrimSpace(id) == "" {
		return Thread{}, store.ErrNotFound
	}
	effective, _, err := s.normalizeThrough(ctx, owner, analysisID, through)
	if err != nil {
		return Thread{}, err
	}
	if t, err := s.db.Thread(ctx, owner, analysisID, effective, id); err == nil {
		return threadFromStored(t), nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return Thread{}, err
	}
	ov, err := s.Get(ctx, owner, analysisID, through)
	if err != nil {
		return Thread{}, err
	}
	for _, t := range ov.Threads {
		if t.ID == id {
			return t, nil
		}
	}
	return Thread{}, store.ErrNotFound
}
