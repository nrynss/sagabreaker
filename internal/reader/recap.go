package reader

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
	"github.com/nrynss/sagabreaker/prompts"
)

// Spoiler-safe Previously-on recap (T5.3).
//
// A recap is generated ONLY from the reader View's permitted prefix:
// the source sent to the provider is exactly View.Prompt's source at
// the session's current limit (or the whole work when the limit is 0),
// and every evidence quote is re-resolved exact inside that same limit
// before anything is published. A whole-work recap is never filtered
// down into a restricted one: the stage cache key carries the
// effective limit, the permitted-source hash and the compatible
// projection's registry hash, the published projection records its
// mode and effective limit, and publication through analysis.Stages
// (or the scoped fallback publish below) refuses a stale scope. Moving
// the limit backwards therefore regenerates (or retrieves) the
// correct-scope recap and a broader-scope recap reads as absent.
//
// Design choice — Stages, not a bare Admission.Do: recap is an
// Interactive-priority task (analysis.Recap), but it is also durable,
// coalesced, cache-keyed work whose replay must not re-pay. Running it
// as a Stages stage gives exactly that (one maker per key, validated
// projection persisted before publication, committed rows replayed
// free), at the cost of the Transform/Validate pair below, mirroring
// the atlas overview/detail stages. The fallback path (below) is the
// one place that publishes without a stage maker: its statements come
// from already-verified scoped Q&A answers, so there is no model
// candidate left to transform — the Go-built candidate is validated
// by the same parser and committed through the store's scoped stage
// commit, which re-checks the scope binding transactionally.
//
// Compatible projections: reader cannot import atlas (atlas imports
// reader), so the atlas read APIs are consumed through the
// AtlasSource interface, implemented by an adapter in the HTTP layer
// over atlas.Service Get/ListDetail/ThreadDetail — all limit-keyed
// reads that heal from committed projections without a provider call
// and only ever return data recorded at the session's own limit. The
// registry handed to the model is built from that projection (stable
// IDs included in the listing, temporary charN/threadN/beatN
// references in the reply) and its content hash joins the stage cache
// key, so a changed cast cannot alias a stale recap.
//
// Fallback: sections the compatible projection cannot fill (no
// projection at all, or a cast/sections missing beats, characters or
// threads) are filled by the scoped Q&A path instead — the same
// prompts.Ask request shape and claim verification as ask.go, issued
// as analysis.Question tasks (Interactive) over the same permitted
// prefix, one question per missing section. Verified extractive
// answers become statements; unverified claims are dropped, exactly
// as in Q&A. Sections the projection does fill are produced by the
// projection stage and kept. Each section's provenance is recorded
// in the projection ("projection" or "fallback_qa"), so a mixed
// recap is honest about which sections came from which path.
// Fallback provider calls are linked to the recap stage row
// (store.StartCall per call, billing ref = call id, raw reply saved),
// so an undecided attempt stays visible to UncertainAttempts and
// Reconcile instead of disappearing into an unlinked charge.
//
// Concurrency and idempotency: Generate coalesces concurrent calls
// for the same scope+analysis onto one in-flight generation
// (per-key singleflight; waiters receive the leader's result), and
// binds each caller-supplied idempotency key to its request
// fingerprint (owner, work, session, analysis, scope revision) in a
// process-local registry — reuse with a different fingerprint is
// ErrKeyConflict, mirroring questions/atlas detail. The registry is
// forgotten on restart (bounded retention), which is safe: a
// forgotten key simply re-registers, and a committed recap still
// replays free through the durable stage row/cache with no provider
// call. HTTP callers additionally run generation under a detached,
// bounded context so a client disconnect cannot abort a paid
// generation that the stage cache would otherwise have kept.
//
// Names: every statement's quote must resolve Exact inside the limit,
// every referenced character's canonical name must occur in the
// permitted source (the atlas grounding rule), every capitalised
// name phrase in the statement text must occur in the permitted
// source, AND every token of the statement text must occur in the
// permitted source (case-insensitive, normalized — a lowercase or
// decomposed future name is grounded nowhere and fails closed), so a
// future identity (the bell-book fixture's chapter-4 reveal) cannot
// be named under an earlier limit in text, in the Go-derived
// suggestions, or anywhere else. Thread and beat titles are never
// sent to the provider (refs, chapters, status and evidence quotes
// only), and a thread title surfaces in a suggestion only when every
// one of its tokens is grounded in the permitted source; otherwise
// the suggestion is generic. Suggestions are derived in Go from
// verified statements, never from model output. Passage links carry
// chapter + original byte ranges (the existing source flow), never
// names in URLs. As
// with atlas beat titles, a verified quote certifies provenance, not
// interpretation: paraphrased text can still misdescribe its quote,
// which the reference/grounding checks bound but cannot eliminate.
//
// Last saved chapter: sessions store no separate reading-progress
// field, and this package adds no schema. The last saved chapter is
// therefore derived from the existing session scope: the restricted
// limit itself when Through > 0, else the final chapter of the work.
// Recap scope always equals the session limit; offering an
// entire-work recap to a restricted session is impossible by
// construction (the client sends no through value).

const (
	RecapStageName    = "recap"
	RecapStageVersion = "v1"
	RecapSchemaName   = "recap"

	RecapModeChapter     = "chapter"
	RecapModeEntireWork  = "entire_work"
	ProvenanceProjection = "projection"
	ProvenanceFallbackQA = "fallback_qa"

	maxStatementsPerSection = 5
	// maxStatementTextBytes aligns with ask.go's answerSpan bound.
	maxStatementTextBytes = 2048
	maxQuoteBytes         = 2048
	maxAnchorBytes        = 512

	// maxRetainedRecapKeys bounds the process-local idempotency
	// registry (see RecapService); evicted keys are forgotten, which
	// is safe because committed recaps replay through the stage row.
	maxRetainedRecapKeys = 2048

	fallbackClaimsPerSection = 3
)

// ErrInvalidCandidate marks a recap candidate or published projection
// that failed local validation. Nothing from it is published.
var ErrInvalidCandidate = errors.New("reader: invalid recap candidate")

// ErrKeyConflict reports an idempotency key reused with a different
// recap request fingerprint (owner, work, session, analysis or scope
// revision), mirroring the questions/atlas-detail key conflicts.
var ErrKeyConflict = errors.New("reader: recap idempotency key conflict")

// Fallback scoped-Q&A questions, one per section. They mirror the
// questions the Q&A path answers over the same permitted prefix.
const (
	fallbackRecentQuestion      = "What are the most recent events in the visible text before the stopping point?"
	fallbackAppearancesQuestion = "Who last appeared in the visible text, and where?"
	fallbackThreadsQuestion     = "What questions, goals or conflicts remain unresolved in the visible text?"
)

// AtlasCharacter is one cast member of a compatible atlas projection
// at the caller's limit (see AtlasSource).
type AtlasCharacter struct {
	ID              string
	Name            string
	Unresolved      bool
	Aliases         []string
	FirstChapter    int
	FirstEvidenceID string
	FirstPassage    *evidence.Passage
}

// AtlasBeat is one overview or detail beat of a compatible projection.
type AtlasBeat struct {
	ID            string
	Source        string // "overview" or "detail"
	Title         string
	Kind          string
	Chapter       int
	RevealChapter int
	CharacterIDs  []string
	ThreadIDs     []string
	EvidenceID    string
	Passage       *evidence.Passage
}

// AtlasThread is one thread with its per-limit status overlay: a
// thread resolved only after the caller's limit reads open here.
type AtlasThread struct {
	ID                   string
	Title                string
	Chapter              int
	EvidenceID           string
	Passage              *evidence.Passage
	Status               string // "open" or "resolved" at this limit
	ResolvedChapter      int
	ResolutionEvidenceID string
	ResolutionPassage    *evidence.Passage
}

// AtlasProjection is the limit-keyed picture the recap registry is
// built from. Through is the raw session limit it was read at.
type AtlasProjection struct {
	Through     int
	Characters  []AtlasCharacter
	Beats       []AtlasBeat // overview beats
	DetailBeats []AtlasBeat // detail beats
	Threads     []AtlasThread
}

// AtlasSource supplies compatible beat projections at one reading
// limit. Implementations (the HTTP layer's adapter over
// atlas.Service) must derive the limit from the authenticated session
// scope they are handed — never from a client-supplied value — and
// must return store.ErrNotFound (or any error) when no projection
// exists at that limit, in which case the recap falls back to scoped
// Q&A. Reads must never call the provider.
type AtlasSource interface {
	Atlas(ctx context.Context, owner, analysisID string, through int) (AtlasProjection, error)
}

// RecapStatement is one published recap statement with its verified
// passage. EvidenceID is set only when the passage is the identical
// passage of a recorded evidence row at this limit.
type RecapStatement struct {
	Text         string            `json:"text"`
	Chapter      int               `json:"chapter"`
	Quote        string            `json:"quote"`
	CharacterIDs []string          `json:"character_ids"`
	ThreadIDs    []string          `json:"thread_ids"`
	BeatIDs      []string          `json:"beat_ids"`
	EvidenceID   string            `json:"evidence_id,omitempty"`
	Passage      *evidence.Passage `json:"passage,omitempty"`
}

// Recap is the published Previously-on recap for one session scope.
type Recap struct {
	Mode                   string            `json:"mode"`
	ThroughChapter         int               `json:"through_chapter"`
	ThroughResolvedChapter int               `json:"through_resolved_chapter"`
	LastSavedChapter       int               `json:"last_saved_chapter"`
	WorkID                 string            `json:"work_id"`
	AnalysisID             string            `json:"analysis_id"`
	SessionID              string            `json:"session_id"`
	ScopeRevision          int64             `json:"scope_revision"`
	RecentEvents           []RecapStatement  `json:"recent_events"`
	LastAppearances        []RecapStatement  `json:"last_appearances"`
	OpenThreads            []RecapStatement  `json:"open_threads"`
	Suggestions            []string          `json:"suggestions,omitempty"`
	Provenance             map[string]string `json:"provenance"`
}

// RecapResult is one published recap plus its stage receipts.
type RecapResult struct {
	Recap          Recap           `json:"recap"`
	JobID          string          `json:"job_id"`
	ChargeRef      string          `json:"charge_ref,omitempty"`
	Revision       int64           `json:"revision"`
	CacheHit       bool            `json:"cache_hit"`
	ProviderUsage  *savant.Usage   `json:"provider_usage,omitempty"`
	EvidenceCounts evidence.Counts `json:"evidence_counts"`
}

// recapCall is one in-flight generation waiters coalesce onto.
type recapCall struct {
	done chan struct{}
	res  RecapResult
	err  error
}

// RecapService generates and serves spoiler-safe recaps. Stages may
// be nil only when every read is a stored-projection Get or the
// fallback path (which needs Admission) applies; Admission may be nil
// only when a compatible projection and Stages are present. Atlas may
// be nil, in which case every generation takes the Q&A fallback.
//
// Concurrent Generate calls for the same scope+analysis coalesce
// onto one leader (singleflight keyed by scope cache key + analysis):
// exactly one set of provider calls is dispatched and every waiter
// receives the leader's result or error. Idempotency keys are bound
// to request fingerprints in a process-local registry (see file
// header); the registry is forgotten on restart.
type RecapService struct {
	db        *store.Store
	reader    *Reader
	stages    *analysis.Stages
	admission *analysis.Admission
	atlas     AtlasSource

	mu       sync.Mutex
	inflight map[string]*recapCall
	keys     map[string]string
	keyOrder []string
	// stageCommitHook, when set, runs in stageGenerate right after
	// the projection stage commits and before the published result
	// is read-modelled. Test seam only (nil in production): it lets
	// a test erase mid-flight in exactly the window where the final
	// Generate view check must refuse the committed result.
	stageCommitHook func()
}

// NewRecapService builds a recap service over one reader's views.
func NewRecapService(rd *Reader, stages *analysis.Stages, admission *analysis.Admission, atlas AtlasSource) *RecapService {
	var db *store.Store
	if rd != nil {
		db = rd.db
	}
	return &RecapService{
		db: db, reader: rd, stages: stages, admission: admission, atlas: atlas,
		inflight: make(map[string]*recapCall), keys: make(map[string]string),
	}
}

// SetStageCommitHookForTest installs the stage-commit test seam
// (see stageCommitHook). Test-only; call before Generate.
func (s *RecapService) SetStageCommitHookForTest(fn func()) {
	if s != nil {
		s.stageCommitHook = fn
	}
}

// registerKey binds an idempotency key to a request fingerprint
// within one owner's namespace: the map key is owner-scoped
// (owner + "\x00" + key), so two readers may independently use the
// same key string with no spurious conflict, while the same owner
// reusing a key for a different fingerprint is ErrKeyConflict.
// Reuse with the same fingerprint is a replay (the stage cache then
// decides whether any provider call is needed). Retention is bounded
// and oldest-first; eviction only forgets the binding, never data.
func (s *RecapService) registerKey(owner, key, fingerprint string) error {
	mapKey := owner + "\x00" + key
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keys == nil {
		s.keys = make(map[string]string)
	}
	if existing, ok := s.keys[mapKey]; ok {
		if existing != fingerprint {
			return ErrKeyConflict
		}
		return nil
	}
	s.keys[mapKey] = fingerprint
	s.keyOrder = append(s.keyOrder, mapKey)
	for len(s.keys) > maxRetainedRecapKeys && len(s.keyOrder) > 0 {
		oldest := s.keyOrder[0]
		s.keyOrder = s.keyOrder[1:]
		if oldest == mapKey {
			continue
		}
		delete(s.keys, oldest)
	}
	return nil
}

// RecapSchema is the strict recap extraction schema, inside the
// provider subset savant enforces (closed objects, everything
// required). Bounds, references, evidence and grounding are enforced
// by parseRecapCandidate on every publish path.
func RecapSchema() *savant.Schema {
	return &savant.Schema{Name: RecapSchemaName, Definition: []byte(recapSchemaJSON)}
}

const recapStatementSchema = `{"type":"object","properties":{
  "text":{"type":"string"},
  "quote":{"type":"string"},
  "chapter":{"type":"integer"},
  "before":{"type":"string"},
  "after":{"type":"string"},
  "character_refs":{"type":"array","items":{"type":"string"}},
  "thread_refs":{"type":"array","items":{"type":"string"}},
  "beat_refs":{"type":"array","items":{"type":"string"}}
},"required":["text","quote","chapter","before","after","character_refs","thread_refs","beat_refs"],"additionalProperties":false}`

const recapSchemaJSON = `{
  "type":"object",
  "properties":{
    "recent_events":{"type":"array","items":` + recapStatementSchema + `},
    "last_appearances":{"type":"array","items":` + recapStatementSchema + `},
    "open_threads":{"type":"array","items":` + recapStatementSchema + `}
  },
  "required":["recent_events","last_appearances","open_threads"],
  "additionalProperties":false
}`

// --- Registry ---

type recapAnchor struct {
	Chapter         int `json:"chapter"`
	OriginalStart   int `json:"original_start"`
	OriginalEnd     int `json:"original_end"`
	NormalizedStart int `json:"normalized_start"`
	NormalizedEnd   int `json:"normalized_end"`
}

func anchorOfPassage(p *evidence.Passage) recapAnchor {
	if p == nil {
		return recapAnchor{}
	}
	return recapAnchor{
		Chapter: p.Chapter, OriginalStart: p.Original.Start, OriginalEnd: p.Original.End,
		NormalizedStart: p.Normalized.Start, NormalizedEnd: p.Normalized.End,
	}
}

func anchorLess(a, b recapAnchor) bool {
	if a.Chapter != b.Chapter {
		return a.Chapter < b.Chapter
	}
	if a.NormalizedStart != b.NormalizedStart {
		return a.NormalizedStart < b.NormalizedStart
	}
	return a.OriginalStart < b.OriginalStart
}

type regChar struct {
	ref          string
	id           string
	name         string
	unresolved   bool
	firstChapter int
	aliases      []string
	anchor       recapAnchor
}

type regThread struct {
	ref             string
	id              string
	title           string // local only: hashed, and filtered into suggestions; never sent to the provider
	chapter         int
	status          string
	resolvedChapter int
	quote           string // evidence quote (sent to the provider in place of the title)
	anchor          recapAnchor
}

type regBeat struct {
	ref           string
	id            string
	source        string
	title         string // local only (hash/ordering); never sent to the provider
	kind          string
	chapter       int
	revealChapter int
	charIDs       []string
	threadIDs     []string
	quote         string // evidence quote (sent to the provider in place of the title)
	anchor        recapAnchor
}

type recapRegistry struct {
	hasProjection     bool
	chars             []regChar
	threads           []regThread
	beats             []regBeat
	charByRef         map[string]int
	threadByRef       map[string]int
	beatByRef         map[string]int
	charNameByID      map[string]string
	threadTitleByID   map[string]string
	threadChapterByID map[string]int
}

func emptyRecapRegistry() recapRegistry {
	return recapRegistry{
		charByRef: map[string]int{}, threadByRef: map[string]int{}, beatByRef: map[string]int{},
		charNameByID: map[string]string{}, threadTitleByID: map[string]string{},
		threadChapterByID: map[string]int{},
	}
}

// buildRecapRegistry assigns temporary references in
// content-deterministic order over one compatible projection, exactly
// like the atlas detail registry: salted IDs never decide ordering
// except as the final tiebreak for content-identical entities.
func buildRecapRegistry(p AtlasProjection) recapRegistry {
	reg := emptyRecapRegistry()
	reg.hasProjection = true
	chars := make([]regChar, 0, len(p.Characters))
	for _, c := range p.Characters {
		first := c.FirstChapter
		if c.FirstPassage != nil {
			first = c.FirstPassage.Chapter
		}
		chars = append(chars, regChar{
			id: c.ID, name: c.Name, unresolved: c.Unresolved, firstChapter: first,
			aliases: append([]string(nil), c.Aliases...), anchor: anchorOfPassage(c.FirstPassage),
		})
		reg.charNameByID[c.ID] = c.Name
	}
	sort.SliceStable(chars, func(i, j int) bool {
		a, b := chars[i], chars[j]
		if la, lb := strings.ToLower(a.name), strings.ToLower(b.name); la != lb {
			return la < lb
		}
		if a.firstChapter != b.firstChapter {
			return a.firstChapter < b.firstChapter
		}
		if anchorLess(a.anchor, b.anchor) {
			return true
		}
		if anchorLess(b.anchor, a.anchor) {
			return false
		}
		return a.id < b.id
	})
	for i := range chars {
		chars[i].ref = fmt.Sprintf("char%d", i+1)
		reg.charByRef[chars[i].ref] = i
	}
	reg.chars = chars

	threads := make([]regThread, 0, len(p.Threads))
	for _, t := range p.Threads {
		status := t.Status
		if status == "" {
			status = store.ThreadOpen
		}
		ch := t.Chapter
		if t.Passage != nil {
			ch = t.Passage.Chapter
		}
		quote := ""
		if t.Passage != nil {
			quote = t.Passage.Highlight
		}
		threads = append(threads, regThread{
			id: t.ID, title: t.Title, chapter: ch, status: status,
			resolvedChapter: t.ResolvedChapter, quote: quote, anchor: anchorOfPassage(t.Passage),
		})
		reg.threadTitleByID[t.ID] = t.Title
		reg.threadChapterByID[t.ID] = ch
	}
	sort.SliceStable(threads, func(i, j int) bool {
		a, b := threads[i], threads[j]
		if la, lb := strings.ToLower(a.title), strings.ToLower(b.title); la != lb {
			return la < lb
		}
		if a.chapter != b.chapter {
			return a.chapter < b.chapter
		}
		if anchorLess(a.anchor, b.anchor) {
			return true
		}
		if anchorLess(b.anchor, a.anchor) {
			return false
		}
		return a.id < b.id
	})
	for i := range threads {
		threads[i].ref = fmt.Sprintf("thread%d", i+1)
		reg.threadByRef[threads[i].ref] = i
	}
	reg.threads = threads

	beats := make([]regBeat, 0, len(p.Beats)+len(p.DetailBeats))
	add := func(b AtlasBeat, source string) {
		ch := b.Chapter
		if b.Passage != nil {
			ch = b.Passage.Chapter
		}
		if b.Source != "" {
			source = b.Source
		}
		quote := ""
		if b.Passage != nil {
			quote = b.Passage.Highlight
		}
		beats = append(beats, regBeat{
			id: b.ID, source: source, title: b.Title, kind: b.Kind, chapter: ch,
			revealChapter: b.RevealChapter, charIDs: append([]string(nil), b.CharacterIDs...),
			threadIDs: append([]string(nil), b.ThreadIDs...), quote: quote, anchor: anchorOfPassage(b.Passage),
		})
	}
	for _, b := range p.Beats {
		add(b, store.BeatSourceOverview)
	}
	for _, b := range p.DetailBeats {
		add(b, store.BeatSourceDetail)
	}
	sort.SliceStable(beats, func(i, j int) bool {
		a, b := beats[i], beats[j]
		if a.chapter != b.chapter {
			return a.chapter < b.chapter
		}
		if anchorLess(a.anchor, b.anchor) {
			return true
		}
		if anchorLess(b.anchor, a.anchor) {
			return false
		}
		if a.title != b.title {
			return a.title < b.title
		}
		return a.id < b.id
	})
	for i := range beats {
		beats[i].ref = fmt.Sprintf("beat%d", i+1)
		reg.beatByRef[beats[i].ref] = i
	}
	reg.beats = beats
	return reg
}

// canonicalRecapRegistryBytes is the content hashed into the stage
// cache key: parties by content (never salted IDs), plus the mode, so
// equal registries share a key and a changed cast cannot alias.
func canonicalRecapRegistryBytes(reg recapRegistry, mode string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "mode\x00%s\n", mode)
	for _, c := range reg.chars {
		aliases := append([]string(nil), c.aliases...)
		sort.Strings(aliases)
		fmt.Fprintf(&b, "char\x00%s\x00%t\x00%d\x00%d:%d-%d:%d-%d\x00%s\n", c.name, c.unresolved, c.firstChapter,
			c.anchor.Chapter, c.anchor.OriginalStart, c.anchor.OriginalEnd, c.anchor.NormalizedStart, c.anchor.NormalizedEnd,
			strings.Join(aliases, ","))
	}
	for _, t := range reg.threads {
		fmt.Fprintf(&b, "thread\x00%s\x00%d\x00%s\x00%d\x00%d:%d-%d:%d-%d\n", t.title, t.chapter, t.status, t.resolvedChapter,
			t.anchor.Chapter, t.anchor.OriginalStart, t.anchor.OriginalEnd, t.anchor.NormalizedStart, t.anchor.NormalizedEnd)
	}
	for _, ob := range reg.beats {
		names := make([]string, 0, len(ob.charIDs))
		for _, cid := range ob.charIDs {
			names = append(names, reg.charNameByID[cid])
		}
		sort.Strings(names)
		titles := make([]string, 0, len(ob.threadIDs))
		for _, tid := range ob.threadIDs {
			titles = append(titles, reg.threadTitleByID[tid])
		}
		sort.Strings(titles)
		fmt.Fprintf(&b, "beat\x00%s\x00%s\x00%s\x00%d:%d\x00%d:%d-%d:%d-%d\x00%s\x00%s\n", ob.source, ob.kind, ob.title,
			ob.chapter, ob.revealChapter, ob.anchor.Chapter, ob.anchor.OriginalStart, ob.anchor.OriginalEnd,
			ob.anchor.NormalizedStart, ob.anchor.NormalizedEnd, strings.Join(names, ","), strings.Join(titles, ","))
	}
	return []byte(b.String())
}

func recapTaskText(reg recapRegistry, mode string, throughResolved int) string {
	var b strings.Builder
	if mode == RecapModeEntireWork {
		fmt.Fprintf(&b, "Previously-on recap request: entire work (all %d chapters). Registry references:\n", throughResolved)
	} else {
		fmt.Fprintf(&b, "Previously-on recap request: through chapter %d only, the last saved chapter. Registry references:\n", throughResolved)
	}
	for _, c := range reg.chars {
		aliases := "-"
		if len(c.aliases) > 0 {
			aliases = strings.Join(c.aliases, ", ")
		}
		fmt.Fprintf(&b, "%s = %s %q first chapter %d aliases: %s\n", c.ref, c.id, c.name, c.firstChapter, aliases)
	}
	// Thread and beat TITLES are deliberately not sent: a title is a
	// paraphrase that may name something the permitted text has not
	// established. Refs, chapters, status/kind and the verified
	// evidence quote are enough for the model to choose statements.
	for _, t := range reg.threads {
		fmt.Fprintf(&b, "%s = %s chapter %d status %s quote %q\n", t.ref, t.id, t.chapter, t.status, t.quote)
	}
	for _, ob := range reg.beats {
		fmt.Fprintf(&b, "%s = %s chapter %d kind %s quote %q\n", ob.ref, ob.id, ob.chapter, ob.kind, ob.quote)
	}
	b.WriteString("Return at most five statements per section. Open threads must reference a thread above whose status is open at this limit; last appearances must reference the character who last appeared.\n")
	return b.String()
}

// --- Candidate / published shapes ---

type candStatement struct {
	Text          string   `json:"text"`
	Quote         string   `json:"quote"`
	Chapter       int      `json:"chapter"`
	Before        string   `json:"before"`
	After         string   `json:"after"`
	CharacterRefs []string `json:"character_refs"`
	ThreadRefs    []string `json:"thread_refs"`
	BeatRefs      []string `json:"beat_refs"`
}

type candRecap struct {
	RecentEvents    []candStatement `json:"recent_events"`
	LastAppearances []candStatement `json:"last_appearances"`
	OpenThreads     []candStatement `json:"open_threads"`
}

type publishedStatement struct {
	Text          string      `json:"text"`
	Chapter       int         `json:"chapter"`
	ChapterHint   int         `json:"chapter_hint"`
	Quote         string      `json:"quote"`
	Before        string      `json:"before"`
	After         string      `json:"after"`
	CharacterIDs  []string    `json:"character_ids"`
	ThreadIDs     []string    `json:"thread_ids"`
	BeatIDs       []string    `json:"beat_ids"`
	CharacterRefs []string    `json:"character_refs"`
	ThreadRefs    []string    `json:"thread_refs"`
	BeatRefs      []string    `json:"beat_refs"`
	Anchor        recapAnchor `json:"anchor"`
}

type publishedRecap struct {
	Through         int                  `json:"through_chapter"`
	Mode            string               `json:"mode"`
	Provenance      map[string]string    `json:"provenance"`
	RecentEvents    []publishedStatement `json:"recent_events"`
	LastAppearances []publishedStatement `json:"last_appearances"`
	OpenThreads     []publishedStatement `json:"open_threads"`
}

func recapFieldErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidCandidate, fmt.Sprintf(format, args...))
}

type parsedStatement struct {
	cand      candStatement
	passage   *evidence.Passage
	charIDs   []string
	threadIDs []string
	beatIDs   []string
}

type parsedRecap struct {
	recent []parsedStatement
	last   []parsedStatement
	open   []parsedStatement
}

// --- Grounding (atlas rule, reused) ---

type recapToken struct {
	text  string // lowercased, normalized
	upper bool   // first rune was uppercase in the raw text
}

func isRecapWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r)
}

func recapRawTokens(s string) []recapToken {
	var out []recapToken
	start := -1
	upper := false
	flush := func(end int) {
		if start < 0 {
			return
		}
		raw := s[start:end]
		norm, err := ingest.Normalize(raw)
		text := strings.ToLower(raw)
		if err == nil {
			text = strings.ToLower(norm.Value)
		}
		out = append(out, recapToken{text: text, upper: upper})
	}
	for i, r := range s {
		if isRecapWordRune(r) {
			if start < 0 {
				start = i
				upper = unicode.IsUpper(r)
			}
		} else if start >= 0 {
			flush(i)
			start = -1
		}
	}
	if start >= 0 {
		flush(len(s))
	}
	return out
}

func recapTokensOf(s string) ([]string, error) {
	norm, err := ingest.Normalize(s)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, t := range recapRawTokens(strings.ToLower(norm.Value)) {
		out = append(out, t.text)
	}
	return out, nil
}

func findTokenSeq(hay, needle []string) bool {
	if len(needle) == 0 || len(needle) > len(hay) {
		return false
	}
	for i := 0; i+len(needle) <= len(hay); i++ {
		ok := true
		for j := range needle {
			if hay[i+j] != needle[j] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// permittedChapterTokens tokenizes each permitted chapter once, for
// name grounding: a phrase is grounded only if its token sequence
// occurs inside one permitted chapter.
func permittedChapterTokens(doc *ingest.Document, through int) ([][]string, error) {
	out := make([][]string, through)
	for i, ch := range doc.Chapters[:through] {
		text, err := doc.Normalize(ch.Range)
		if err != nil {
			return nil, err
		}
		var toks []string
		for _, t := range recapRawTokens(strings.ToLower(text.Value)) {
			toks = append(toks, t.text)
		}
		out[i] = toks
	}
	return out, nil
}

// registryNameTokens collects every token of every canonical name
// and alias in a permitted registry. Adjacent pairs of such tokens
// in statement text are phrase-checked in checkStatementGrounding:
// assembling two permitted names into a phrase the source never
// contains ("mina wren set down…") must fail even though each token
// individually occurs.
func registryNameTokens(reg recapRegistry) map[string]bool {
	set := make(map[string]bool)
	for _, c := range reg.chars {
		for _, name := range append([]string{c.name}, c.aliases...) {
			toks, err := recapTokensOf(name)
			if err != nil {
				continue
			}
			for _, t := range toks {
				set[t] = true
			}
		}
	}
	return set
}

func pairOccursInChapters(chapters [][]string, a, b string) bool {
	for _, ch := range chapters {
		if findTokenSeq(ch, []string{a, b}) {
			return true
		}
	}
	return false
}

func groundedInPermitted(chapters [][]string, phrase string) bool {
	nt, err := recapTokensOf(phrase)
	if err != nil || len(nt) == 0 {
		return false
	}
	for _, toks := range chapters {
		if findTokenSeq(toks, nt) {
			return true
		}
	}
	return false
}

// Sentence-initial function words may be capitalised without being
// names; a one-token capitalised sequence starting a sentence is
// checked unless it is one of these. Multi-token sequences (real
// names such as a two-word future identity) are always checked.
var recapSentenceStartWords = map[string]bool{
	"a": true, "an": true, "the": true, "on": true, "in": true, "at": true,
	"after": true, "before": true, "when": true, "while": true, "then": true,
	"there": true, "it": true, "he": true, "she": true, "they": true,
	"this": true, "that": true, "but": true, "and": true, "so": true,
	"now": true, "later": true, "earlier": true, "still": true, "beside": true,
	"back": true, "out": true, "up": true, "down": true, "as": true, "by": true,
}

// adjacentNamePairViolation reports whether any adjacent token pair
// in toks consists of two registry character-name tokens whose pair
// never occurs adjacently in the permitted text. Shared by statement
// grounding and suggestion-title filtering ("Mina Wren" as a title is
// rejected the same way as in statement text).
func adjacentNamePairViolation(chapters [][]string, nameTokens map[string]bool, toks []string) bool {
	if len(nameTokens) == 0 {
		return false
	}
	for i := 0; i+1 < len(toks); i++ {
		a, b := toks[i], toks[i+1]
		if nameTokens[a] && nameTokens[b] && !pairOccursInChapters(chapters, a, b) {
			return true
		}
	}
	return false
}

// checkStatementGrounding fails closed unless the statement text is
// grounded in the permitted source at two levels: every token of the
// text (normalized, lowercased, accents preserved) must occur in the
// permitted token set — so a lowercase, possessive or decomposed
// future name is rejected exactly like a capitalised one — and every
// capitalised name phrase must occur as a token sequence (the only
// exemption is a lone stoplisted function word opening the
// statement). Error text names a position only, never the text.
func checkStatementGrounding(chapters [][]string, tokenSet map[string]bool, nameTokens map[string]bool, section string, idx int, text string) error {
	for _, tok := range recapRawTokens(text) {
		if tok.text == "" || !tokenSet[tok.text] {
			return recapFieldErr("%s statement %d has words the permitted source does not", section, idx)
		}
	}
	// Assembled-name phrase check: an adjacent pair of registry
	// character-name tokens must occur adjacently in the permitted
	// text. Single-name statements and genuinely occurring pairs pass.
	{
		raw := recapRawTokens(text)
		texts := make([]string, len(raw))
		for i, t := range raw {
			texts[i] = t.text
		}
		if adjacentNamePairViolation(chapters, nameTokens, texts) {
			return recapFieldErr("%s statement %d assembles names the permitted source does not", section, idx)
		}
	}
	toks := recapRawTokens(text)
	i := 0
	for i < len(toks) {
		if !toks[i].upper {
			i++
			continue
		}
		j := i
		var seq []string
		for j < len(toks) && toks[j].upper {
			seq = append(seq, toks[j].text)
			j++
		}
		if !(i == 0 && len(seq) == 1 && recapSentenceStartWords[seq[0]]) {
			found := false
			for _, chapter := range chapters {
				if findTokenSeq(chapter, seq) {
					found = true
					break
				}
			}
			if !found {
				return recapFieldErr("%s statement %d names someone the permitted source does not", section, idx)
			}
		}
		i = j
	}
	return nil
}

// --- Parsing / validation ---

// permittedTokenSet flattens permitted chapter tokens into the
// case-insensitive membership set every statement token (and any
// surfaced title) must belong to.
func permittedTokenSet(chapters [][]string) map[string]bool {
	set := make(map[string]bool)
	for _, toks := range chapters {
		for _, t := range toks {
			set[t] = true
		}
	}
	return set
}

// fullyGroundedTokens reports whether every token of phrase occurs
// in the permitted token set. Used before any paraphrased title may
// surface anywhere (suggestions).
func fullyGroundedTokens(tokenSet map[string]bool, phrase string) bool {
	toks, err := recapTokensOf(phrase)
	if err != nil || len(toks) == 0 {
		return false
	}
	for _, t := range toks {
		if !tokenSet[t] {
			return false
		}
	}
	return true
}

func parseOneSection(reg recapRegistry, doc *ingest.Document, through int, section string, stmts []candStatement, chapters [][]string, tokenSet map[string]bool, nameTokens map[string]bool) ([]parsedStatement, evidence.Counts, error) {
	var counts evidence.Counts
	if stmts == nil {
		return nil, counts, recapFieldErr("%s missing", section)
	}
	if len(stmts) > maxStatementsPerSection {
		return nil, counts, recapFieldErr("%s over bound", section)
	}
	// Per-statement filtering (T8.9): a statement failing fields,
	// evidence, reference or grounding checks is DROPPED and the rest
	// of the section still publishes (the section may become empty;
	// provenance is unchanged). Evidence counts are tallied at
	// resolution time exactly as before, so a dropped statement still
	// counts its evidence outcome. Whole-candidate rejection now lives
	// in parseRecapCandidate (zero survivors). Published bytes
	// re-parsed via parsePublishedRecap stay strict: a statement
	// dropped there surfaces as a section size mismatch.
	parsed := make([]parsedStatement, 0, len(stmts))
	for i := range stmts {
		ps, keep := func() (parsedStatement, bool) {
			c := stmts[i]
			text := strings.TrimSpace(c.Text)
			if text == "" || len(c.Text) > maxStatementTextBytes || !utf8.ValidString(c.Text) ||
				len(c.Quote) > maxQuoteBytes || len(c.Before) > maxAnchorBytes || len(c.After) > maxAnchorBytes ||
				c.CharacterRefs == nil || c.ThreadRefs == nil || c.BeatRefs == nil {
				return parsedStatement{}, false
			}
			c.Text = text
			if c.Chapter < 0 || c.Chapter > through {
				counts.Rejected++
				return parsedStatement{}, false
			}
			res, err := evidence.Resolve(doc, through, evidence.Candidate{
				Quote: c.Quote, Chapter: c.Chapter, Before: c.Before, After: c.After,
			})
			if err != nil {
				counts.Rejected++
				return parsedStatement{}, false
			}
			switch res.Status {
			case evidence.Exact:
				counts.Exact++
			case evidence.Ambiguous:
				counts.Ambiguous++
			default:
				counts.Rejected++
			}
			if res.Status != evidence.Exact || res.Passage == nil {
				return parsedStatement{}, false
			}
			ps := parsedStatement{cand: c, passage: res.Passage, charIDs: []string{}, threadIDs: []string{}, beatIDs: []string{}}
			seen := make(map[string]bool)
			for _, ref := range c.CharacterRefs {
				idx, ok := reg.charByRef[ref]
				if !ok || seen[ref] {
					return parsedStatement{}, false
				}
				seen[ref] = true
				ch := reg.chars[idx]
				if !groundedInPermitted(chapters, ch.name) {
					return parsedStatement{}, false
				}
				ps.charIDs = append(ps.charIDs, ch.id)
			}
			seen = make(map[string]bool)
			for _, ref := range c.ThreadRefs {
				idx, ok := reg.threadByRef[ref]
				if !ok || seen[ref] {
					return parsedStatement{}, false
				}
				seen[ref] = true
				th := reg.threads[idx]
				if section == "open_threads" && th.status != store.ThreadOpen {
					return parsedStatement{}, false
				}
				ps.threadIDs = append(ps.threadIDs, th.id)
			}
			seen = make(map[string]bool)
			for _, ref := range c.BeatRefs {
				idx, ok := reg.beatByRef[ref]
				if !ok || seen[ref] {
					return parsedStatement{}, false
				}
				seen[ref] = true
				ps.beatIDs = append(ps.beatIDs, reg.beats[idx].id)
			}
			if reg.hasProjection {
				if section == "last_appearances" && len(ps.charIDs) == 0 {
					return parsedStatement{}, false
				}
				if section == "open_threads" && len(ps.threadIDs) == 0 {
					return parsedStatement{}, false
				}
			}
			if err := checkStatementGrounding(chapters, tokenSet, nameTokens, section, i, c.Text); err != nil {
				return parsedStatement{}, false
			}
			return ps, true
		}()
		if keep {
			parsed = append(parsed, ps)
		}
	}
	return parsed, counts, nil
}

func parseRecapSections(reg recapRegistry, doc *ingest.Document, through int, sections map[string][]candStatement, chapters [][]string, tokenSet map[string]bool, nameTokens map[string]bool) (map[string][]parsedStatement, evidence.Counts, error) {
	var counts evidence.Counts
	out := make(map[string][]parsedStatement, len(sections))
	for _, section := range []string{"recent_events", "last_appearances", "open_threads"} {
		parsed, c, err := parseOneSection(reg, doc, through, section, sections[section], chapters, tokenSet, nameTokens)
		counts.Exact += c.Exact
		counts.Ambiguous += c.Ambiguous
		counts.Rejected += c.Rejected
		if err != nil {
			return nil, counts, err
		}
		out[section] = parsed
	}
	return out, counts, nil
}

func parseRecapCandidate(reg recapRegistry, doc *ingest.Document, through int, raw []byte) (parsedRecap, evidence.Counts, error) {
	var counts evidence.Counts
	if doc == nil || through < 1 || through > len(doc.Chapters) {
		return parsedRecap{}, counts, recapFieldErr("document or limit")
	}
	var cand candRecap
	if err := jsonv2.Unmarshal(raw, &cand, jsonv2.RejectUnknownMembers(true)); err != nil || !utf8.Valid(raw) {
		return parsedRecap{}, counts, recapFieldErr("malformed candidate")
	}
	chapters, err := permittedChapterTokens(doc, through)
	if err != nil {
		return parsedRecap{}, counts, recapFieldErr("chapter normalization")
	}
	sections := map[string][]candStatement{
		"recent_events": cand.RecentEvents, "last_appearances": cand.LastAppearances, "open_threads": cand.OpenThreads,
	}
	parsed, counts2, err := parseRecapSections(reg, doc, through, sections, chapters, permittedTokenSet(chapters), registryNameTokens(reg))
	counts = counts2
	if err != nil {
		return parsedRecap{}, counts, err
	}
	// Per-statement filtering above may drop every proposed statement;
	// a candidate that proposed statements but has zero survivors has
	// nothing to publish and is rejected whole. A candidate that
	// proposed none (all-empty sections) still publishes empty, as
	// before (mixed generation and stored empty recaps rely on it).
	proposed := len(cand.RecentEvents) + len(cand.LastAppearances) + len(cand.OpenThreads)
	surviving := len(parsed["recent_events"]) + len(parsed["last_appearances"]) + len(parsed["open_threads"])
	if proposed > 0 && surviving == 0 {
		return parsedRecap{}, counts, recapFieldErr("no statements survive grounding or evidence checks")
	}
	return parsedRecap{recent: parsed["recent_events"], last: parsed["last_appearances"], open: parsed["open_threads"]}, counts, nil
}

func buildPublishedRecap(parsed parsedRecap, effective int, mode string, provenance map[string]string) publishedRecap {
	conv := func(in []parsedStatement) []publishedStatement {
		out := make([]publishedStatement, 0, len(in))
		for _, ps := range in {
			out = append(out, publishedStatement{
				Text: ps.cand.Text, Chapter: ps.passage.Chapter, ChapterHint: ps.cand.Chapter,
				Quote: ps.cand.Quote, Before: ps.cand.Before, After: ps.cand.After,
				CharacterIDs: ps.charIDs, ThreadIDs: ps.threadIDs, BeatIDs: ps.beatIDs,
				CharacterRefs: append([]string{}, ps.cand.CharacterRefs...),
				ThreadRefs:    append([]string{}, ps.cand.ThreadRefs...),
				BeatRefs:      append([]string{}, ps.cand.BeatRefs...),
				Anchor:        anchorOfPassage(ps.passage),
			})
		}
		if out == nil {
			out = []publishedStatement{}
		}
		return out
	}
	return publishedRecap{
		Through: effective, Mode: mode, Provenance: provenance,
		RecentEvents: conv(parsed.recent), LastAppearances: conv(parsed.last), OpenThreads: conv(parsed.open),
	}
}

func provenanceMap(value string) map[string]string {
	return map[string]string{
		"recent_events": value, "last_appearances": value, "open_threads": value,
	}
}

func publishedToCandidateRecap(pub publishedRecap) candRecap {
	conv := func(in []publishedStatement) []candStatement {
		out := make([]candStatement, 0, len(in))
		for _, s := range in {
			out = append(out, candStatement{
				Text: s.Text, Quote: s.Quote, Chapter: s.ChapterHint, Before: s.Before, After: s.After,
				CharacterRefs: append([]string{}, s.CharacterRefs...),
				ThreadRefs:    append([]string{}, s.ThreadRefs...),
				BeatRefs:      append([]string{}, s.BeatRefs...),
			})
		}
		return out
	}
	return candRecap{RecentEvents: conv(pub.RecentEvents), LastAppearances: conv(pub.LastAppearances), OpenThreads: conv(pub.OpenThreads)}
}

// parsePublishedRecap strictly validates committed projection bytes
// for this caller: stored through/mode must match, each section's
// provenance must match expected when expected is non-nil (nil
// accepts any valid per-section assignment, for stored reads whose
// generation-time availability may differ from today's), each
// section is re-validated end to end under the registry its
// provenance implies (projection sections against reg, fallback_qa
// sections against the empty registry), and every published ID and
// anchor must match the values re-derived for this caller. Tampered
// bytes are rejected rather than healed.
func parsePublishedRecap(reg recapRegistry, doc *ingest.Document, through, effective int, mode string, expected map[string]string, raw []byte) (publishedRecap, parsedRecap, evidence.Counts, error) {
	var counts evidence.Counts
	var pub publishedRecap
	if err := jsonv2.Unmarshal(raw, &pub, jsonv2.RejectUnknownMembers(true)); err != nil || !utf8.Valid(raw) {
		return pub, parsedRecap{}, counts, recapFieldErr("malformed published recap")
	}
	if pub.Through != effective || pub.Mode != mode {
		return pub, parsedRecap{}, counts, recapFieldErr("published mode or through does not match caller")
	}
	if pub.Provenance == nil || len(pub.Provenance) != 3 {
		return pub, parsedRecap{}, counts, recapFieldErr("published provenance")
	}
	sectionNames := []string{"recent_events", "last_appearances", "open_threads"}
	for _, section := range sectionNames {
		v := pub.Provenance[section]
		if v != ProvenanceProjection && v != ProvenanceFallbackQA {
			return pub, parsedRecap{}, counts, recapFieldErr("published provenance value")
		}
		if expected != nil && v != expected[section] {
			return pub, parsedRecap{}, counts, recapFieldErr("published provenance does not match caller")
		}
	}
	if pub.RecentEvents == nil || pub.LastAppearances == nil || pub.OpenThreads == nil {
		return pub, parsedRecap{}, counts, recapFieldErr("published sections")
	}
	chapters, err := permittedChapterTokens(doc, through)
	if err != nil {
		return pub, parsedRecap{}, counts, recapFieldErr("chapter normalization")
	}
	tokenSet := permittedTokenSet(chapters)
	cand := publishedToCandidateRecap(pub)
	bySection := map[string][]candStatement{
		"recent_events": cand.RecentEvents, "last_appearances": cand.LastAppearances, "open_threads": cand.OpenThreads,
	}
	parsedBySection := make(map[string][]parsedStatement, 3)
	for _, section := range sectionNames {
		sectionReg := reg
		if pub.Provenance[section] == ProvenanceFallbackQA {
			sectionReg = emptyRecapRegistry()
		}
		parsed, c, perr := parseOneSection(sectionReg, doc, through, section, bySection[section], chapters, tokenSet, registryNameTokens(sectionReg))
		counts.Exact += c.Exact
		counts.Ambiguous += c.Ambiguous
		counts.Rejected += c.Rejected
		if perr != nil {
			return pub, parsedRecap{}, counts, perr
		}
		parsedBySection[section] = parsed
	}
	parsed := parsedRecap{
		recent: parsedBySection["recent_events"],
		last:   parsedBySection["last_appearances"],
		open:   parsedBySection["open_threads"],
	}
	checkSection := func(pubSection []publishedStatement, parsedSection []parsedStatement, name string) error {
		if len(pubSection) != len(parsedSection) {
			return recapFieldErr("published %s size mismatch", name)
		}
		for i := range pubSection {
			p, q := pubSection[i], parsedSection[i]
			if q.cand.Text != p.Text || q.passage.Chapter != p.Chapter ||
				!slices.Equal(q.charIDs, p.CharacterIDs) || !slices.Equal(q.threadIDs, p.ThreadIDs) ||
				!slices.Equal(q.beatIDs, p.BeatIDs) || anchorOfPassage(q.passage) != p.Anchor {
				return recapFieldErr("published %s statement %d id or anchor mismatch", name, i)
			}
		}
		return nil
	}
	if err := checkSection(pub.RecentEvents, parsed.recent, "recent_events"); err != nil {
		return pub, parsedRecap{}, counts, err
	}
	if err := checkSection(pub.LastAppearances, parsed.last, "last_appearances"); err != nil {
		return pub, parsedRecap{}, counts, err
	}
	if err := checkSection(pub.OpenThreads, parsed.open, "open_threads"); err != nil {
		return pub, parsedRecap{}, counts, err
	}
	return pub, parsed, counts, nil
}

// zeroMissingSections empties sections the projection cannot fill
// (keep[section] false) before parsing, so mixed generation can
// discard whatever the model invented for a section it was never
// asked to fill from the registry. A nil keep keeps every section.
func zeroMissingSections(cand *candRecap, keep map[string]bool) {
	if keep == nil {
		return
	}
	if !keep["recent_events"] {
		cand.RecentEvents = []candStatement{}
	}
	if !keep["last_appearances"] {
		cand.LastAppearances = []candStatement{}
	}
	if !keep["open_threads"] {
		cand.OpenThreads = []candStatement{}
	}
}

// transformRecap is the Spec.Transform for the recap stage. It
// accepts a raw model candidate or an already-published projection
// (cache payloads and recovery paths may hand back published bytes;
// an all-empty published recap is detected by its top-level
// through/mode/provenance fields, not by any statement anchor),
// re-deriving caller-local IDs through the registry references stored
// in the projection and preserving its provenance. Sections outside
// keep (mixed generation) are emptied before parsing. Strict
// checking lives in the Validate hook (parsePublishedRecap).
func transformRecap(reg recapRegistry, doc *ingest.Document, through, effective int, mode, provenance string, keep map[string]bool, raw []byte) ([]byte, error) {
	var probe struct {
		Through    *int              `json:"through_chapter"`
		Mode       *string           `json:"mode"`
		Provenance map[string]string `json:"provenance"`
	}
	published := json.Unmarshal(raw, &probe) == nil &&
		(probe.Through != nil || probe.Mode != nil || probe.Provenance != nil)
	var parsed parsedRecap
	var prov map[string]string
	if published {
		var pub publishedRecap
		if err := jsonv2.Unmarshal(raw, &pub, jsonv2.RejectUnknownMembers(true)); err != nil {
			return nil, recapFieldErr("malformed published recap")
		}
		if pub.Provenance == nil {
			return nil, recapFieldErr("published provenance")
		}
		for _, section := range []string{"recent_events", "last_appearances", "open_threads"} {
			if v := pub.Provenance[section]; v != ProvenanceProjection && v != ProvenanceFallbackQA {
				return nil, recapFieldErr("published provenance value")
			}
		}
		prov = pub.Provenance
		cand := publishedToCandidateRecap(pub)
		zeroMissingSections(&cand, keep)
		candRaw, err := json.Marshal(cand)
		if err != nil {
			return nil, recapFieldErr("candidate rebuild")
		}
		p, _, err := parseRecapCandidate(reg, doc, through, candRaw)
		if err != nil {
			return nil, err
		}
		parsed = p
	} else {
		var cand candRecap
		if err := jsonv2.Unmarshal(raw, &cand, jsonv2.RejectUnknownMembers(true)); err != nil {
			return nil, recapFieldErr("malformed candidate")
		}
		zeroMissingSections(&cand, keep)
		candRaw, err := json.Marshal(cand)
		if err != nil {
			return nil, recapFieldErr("candidate rebuild")
		}
		p, _, err := parseRecapCandidate(reg, doc, through, candRaw)
		if err != nil {
			return nil, err
		}
		parsed = p
		prov = provenanceMap(provenance)
	}
	out, err := json.Marshal(buildPublishedRecap(parsed, effective, mode, prov))
	if err != nil {
		return nil, recapFieldErr("published marshal")
	}
	return out, nil
}

// --- Suggestions (Go-derived, never model text) ---

// recapSuggestions derives suggestions in Go. A thread title may
// surface only when every one of its tokens is grounded in the
// permitted source (case-insensitive token set) AND it does not
// assemble an adjacent registry-name pair the source never contains
// (the same pair rule as statement grounding); otherwise the
// suggestion stays generic with the thread's chapter.
func recapSuggestions(pub publishedRecap, reg recapRegistry, chapters [][]string) []string {
	tokenSet := permittedTokenSet(chapters)
	nameTokens := registryNameTokens(reg)
	var out []string
	seen := make(map[string]bool)
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] || len(out) >= 3 {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, st := range pub.OpenThreads {
		for _, tid := range st.ThreadIDs {
			title := strings.TrimSpace(reg.threadTitleByID[tid])
			titleToks, _ := recapTokensOf(title)
			if title != "" && fullyGroundedTokens(tokenSet, title) && !adjacentNamePairViolation(chapters, nameTokens, titleToks) {
				add("What remains unresolved: " + truncateRunes(title, 180))
				continue
			}
			chapter := reg.threadChapterByID[tid]
			if chapter == 0 {
				chapter = st.Chapter
			}
			if chapter > 0 {
				add(fmt.Sprintf("Unresolved thread from chapter %d", chapter))
			} else {
				add("Unresolved thread")
			}
		}
	}
	latest := 0
	for _, st := range pub.RecentEvents {
		if st.Chapter > latest {
			latest = st.Chapter
		}
	}
	if latest > 0 {
		add(fmt.Sprintf("What happens in chapter %d?", latest))
	}
	return out
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// --- Read model ---

func (s *RecapService) recapFromPublished(ctx context.Context, owner, analysisID string, scope Scope, effective, throughResolved, lastSaved int, pub publishedRecap, parsed parsedRecap, reg recapRegistry, chapters [][]string) (Recap, error) {
	conv := func(in []parsedStatement) ([]RecapStatement, error) {
		out := make([]RecapStatement, 0, len(in))
		for _, ps := range in {
			st := RecapStatement{
				Text: ps.cand.Text, Chapter: ps.passage.Chapter, Quote: ps.cand.Quote,
				CharacterIDs: ps.charIDs, ThreadIDs: ps.threadIDs, BeatIDs: ps.beatIDs, Passage: ps.passage,
			}
			if st.CharacterIDs == nil {
				st.CharacterIDs = []string{}
			}
			if st.ThreadIDs == nil {
				st.ThreadIDs = []string{}
			}
			if st.BeatIDs == nil {
				st.BeatIDs = []string{}
			}
			anchor := anchorOfPassage(ps.passage)
			if eid, err := s.db.EvidenceByPassage(ctx, owner, analysisID, throughResolved,
				anchor.Chapter, anchor.OriginalStart, anchor.OriginalEnd, anchor.NormalizedStart, anchor.NormalizedEnd); err == nil {
				st.EvidenceID = eid
			}
			out = append(out, st)
		}
		return out, nil
	}
	recent, err := conv(parsed.recent)
	if err != nil {
		return Recap{}, err
	}
	last, err := conv(parsed.last)
	if err != nil {
		return Recap{}, err
	}
	open, err := conv(parsed.open)
	if err != nil {
		return Recap{}, err
	}
	prov := make(map[string]string, len(pub.Provenance))
	for k, v := range pub.Provenance {
		prov[k] = v
	}
	return Recap{
		Mode: pub.Mode, ThroughChapter: effective, ThroughResolvedChapter: throughResolved,
		LastSavedChapter: lastSaved, WorkID: scope.WorkID, AnalysisID: analysisID,
		SessionID: scope.ID, ScopeRevision: scope.Revision,
		RecentEvents: recent, LastAppearances: last, OpenThreads: open,
		Suggestions: recapSuggestions(pub, reg, chapters), Provenance: prov,
	}, nil
}

// scopeGeometry resolves (effective limit, resolved limit, mode,
// last saved chapter) for one view. An explicit limit naming the
// last chapter is the whole work, as in the atlas services.
func (s *RecapService) scopeGeometry(ctx context.Context, owner string, v *View, workID string) (effective, throughResolved, total int, mode string, lastSaved int, doc *ingest.Document, err error) {
	full, err := s.db.Document(ctx, owner, workID)
	if err != nil {
		return 0, 0, 0, "", 0, nil, err
	}
	total = len(full.Chapters)
	chapters, err := v.ReadingChapters()
	if err != nil {
		return 0, 0, 0, "", 0, nil, err
	}
	full.Chapters = chapters
	throughResolved = v.Through()
	effective = v.Scope().Through
	if effective != 0 && effective == total {
		effective = 0
	}
	mode = RecapModeChapter
	if effective == 0 {
		mode = RecapModeEntireWork
	}
	lastSaved = throughResolved
	return effective, throughResolved, total, mode, lastSaved, full, nil
}

// normalizeProjThrough maps a projection's stored limit to the
// effective limit the atlas services store (explicit last chapter
// ≡ whole work).
func normalizeProjThrough(through, total int) int {
	if through == 0 || (through != 0 && through == total) {
		return 0
	}
	return through
}

func entityChapter(declared int, p *evidence.Passage) int {
	if p != nil {
		return p.Chapter
	}
	return declared
}

// projectionValid fail-closed checks a compatible projection against
// this scope before any of it is trusted: its normalized limit must
// equal the session's effective limit, and every entity chapter and
// reveal (including resolution chapters) must lie inside the
// resolved limit. A whole-work projection presented at a restricted
// limit — by bug or by a hostile adapter — is not partially trusted;
// the caller treats it as no projection and falls back to Q&A over
// the permitted prefix only.
func projectionValid(p AtlasProjection, effective, throughResolved, total int) bool {
	if normalizeProjThrough(p.Through, total) != effective {
		return false
	}
	inRange := func(ch int) bool { return ch >= 1 && ch <= throughResolved }
	for _, c := range p.Characters {
		if !inRange(entityChapter(c.FirstChapter, c.FirstPassage)) {
			return false
		}
	}
	checkBeat := func(b AtlasBeat) bool {
		ch := entityChapter(b.Chapter, b.Passage)
		if !inRange(ch) {
			return false
		}
		reveal := b.RevealChapter
		if reveal == 0 {
			reveal = ch
		}
		return reveal >= ch && reveal <= throughResolved
	}
	for _, b := range p.Beats {
		if !checkBeat(b) {
			return false
		}
	}
	for _, b := range p.DetailBeats {
		if !checkBeat(b) {
			return false
		}
	}
	for _, t := range p.Threads {
		ch := entityChapter(t.Chapter, t.Passage)
		if !inRange(ch) {
			return false
		}
		if t.Status == store.ThreadResolved {
			rc := t.ResolvedChapter
			if rc == 0 && t.ResolutionPassage != nil {
				rc = t.ResolutionPassage.Chapter
			}
			if rc < ch || rc > throughResolved {
				return false
			}
		}
		if t.ResolutionPassage != nil && !inRange(t.ResolutionPassage.Chapter) {
			return false
		}
	}
	return true
}

// projectionAvailability reports which sections a valid projection
// can fill: recent events need beats, last appearances need cast
// members, open threads need threads.
func projectionAvailability(p AtlasProjection) map[string]bool {
	return map[string]bool{
		"recent_events":    len(p.Beats)+len(p.DetailBeats) > 0,
		"last_appearances": len(p.Characters) > 0,
		"open_threads":     len(p.Threads) > 0,
	}
}

func availabilityProvenance(avail map[string]bool) map[string]string {
	out := make(map[string]string, 3)
	for _, section := range []string{"recent_events", "last_appearances", "open_threads"} {
		if avail[section] {
			out[section] = ProvenanceProjection
		} else {
			out[section] = ProvenanceFallbackQA
		}
	}
	return out
}

func committedBeforeMap(snap store.Snapshot) map[string]int64 {
	m := make(map[string]int64, len(snap.Stages))
	for _, st := range snap.Stages {
		m[st.ID] = st.Revision
	}
	return m
}

// Generate returns the recap for the session's current scope,
// generating it (projection stage, mixed projection+Q&A fill, or the
// scoped-Q&A fallback) when no committed recap exists for that
// scope. key is the caller's idempotency key: it is bound to this
// request's fingerprint (owner, work, session, analysis, scope
// revision) and reuse with a different fingerprint is
// ErrKeyConflict. Concurrent calls for the same scope+analysis
// coalesce onto one leader generation (singleflight) and share its
// result; a replay of the same scope returns the committed
// projection with no provider call. Moving the limit in either
// direction keys a different stage and can never return the broader
// scope's recap.
func (s *RecapService) Generate(ctx context.Context, owner, analysisID, sessionID, key string) (RecapResult, error) {
	if s == nil || s.db == nil || s.reader == nil ||
		strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || strings.TrimSpace(sessionID) == "" ||
		strings.TrimSpace(key) == "" || len(key) > 256 || !utf8.ValidString(key) {
		return RecapResult{}, store.ErrInvalid
	}
	v, err := s.reader.Open(ctx, owner, sessionID)
	if err != nil {
		return RecapResult{}, err
	}
	defer v.Close()
	scope := v.Scope()
	snap, err := s.db.Snapshot(ctx, owner, analysisID)
	if err != nil {
		return RecapResult{}, err
	}
	if snap.WorkID != scope.WorkID {
		return RecapResult{}, store.ErrInvalid
	}
	fingerprint := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d", owner, scope.WorkID, scope.ID, analysisID, scope.Revision)
	if err := s.registerKey(owner, key, fingerprint); err != nil {
		return RecapResult{}, err
	}
	flightKey := scope.CacheKey() + "\x00" + analysisID
	s.mu.Lock()
	if s.inflight == nil {
		s.inflight = make(map[string]*recapCall)
	}
	if call, ok := s.inflight[flightKey]; ok {
		s.mu.Unlock()
		select {
		case <-call.done:
			// The waiter re-checks its OWN view before accepting
			// the leader's result: an erasure (or limit change)
			// that revoked this waiter's view while the leader
			// generated must refuse the shared result too, even
			// when the generation committed before the revoke.
			if call.err == nil {
				if cerr := v.Check(); cerr != nil {
					return RecapResult{}, cerr
				}
			}
			return call.res, call.err
		case <-ctx.Done():
			return RecapResult{}, ctx.Err()
		}
	}
	call := &recapCall{done: make(chan struct{})}
	s.inflight[flightKey] = call
	s.mu.Unlock()

	res, err := func() (res RecapResult, err error) {
		defer func() {
			if r := recover(); r != nil {
				res = RecapResult{}
				err = errors.New("reader: recap generation failed")
			}
		}()
		return s.generateOnce(v, owner, analysisID, scope, snap)
	}()
	if err == nil {
		// Final liveness check before the result is published to
		// the leader's caller or stored for waiters: a generation
		// that committed before an erasure revoked this view must
		// still be refused here, so no caller receives a recap for
		// a work that no longer exists.
		if cerr := v.Check(); cerr != nil {
			res, err = RecapResult{}, cerr
		}
	}
	s.mu.Lock()
	call.res = res
	call.err = err
	delete(s.inflight, flightKey)
	s.mu.Unlock()
	close(call.done)
	return res, err
}

// generateOnce runs exactly one generation under the leader's view:
// the projection stage when a valid compatible projection fills
// every section, mixed generation when it fills some sections (Q&A
// fills only the missing ones), and the scoped-Q&A fallback when no
// valid projection fills any section.
func (s *RecapService) generateOnce(v *View, owner, analysisID string, scope Scope, snap store.Snapshot) (RecapResult, error) {
	committedBefore := committedBeforeMap(snap)
	effective, throughResolved, total, mode, lastSaved, doc, err := s.scopeGeometry(v.Context(), owner, v, scope.WorkID)
	if err != nil {
		return RecapResult{}, err
	}
	chapterTokens, _ := permittedChapterTokens(doc, throughResolved)

	var proj *AtlasProjection
	var avail map[string]bool
	if s.atlas != nil {
		if p, aerr := s.atlas.Atlas(v.Context(), owner, analysisID, scope.Through); aerr == nil &&
			projectionValid(p, effective, throughResolved, total) {
			proj = &p
			avail = projectionAvailability(p)
		}
	}
	if proj != nil && avail["recent_events"] && avail["last_appearances"] && avail["open_threads"] {
		reg := buildRecapRegistry(*proj)
		return s.stageGenerate(v, owner, analysisID, scope, reg, doc, effective, throughResolved, mode, lastSaved, chapterTokens, committedBefore)
	}
	if proj != nil && (avail["recent_events"] || avail["last_appearances"] || avail["open_threads"]) {
		reg := buildRecapRegistry(*proj)
		return s.mixedGenerate(v, owner, analysisID, scope, reg, avail, doc, effective, throughResolved, mode, lastSaved, chapterTokens, committedBefore)
	}
	return s.fallbackGenerate(v, owner, analysisID, effective, throughResolved, mode, lastSaved, doc, chapterTokens, committedBefore)
}

type stageOutcome struct {
	pub       publishedRecap
	parsed    parsedRecap
	counts    evidence.Counts
	jobID     string
	chargeRef string
	revision  int64
	cacheHit  bool
	usage     *savant.Usage
}

// runProjectionStage runs (or replays) the recap stage for the
// sections in keep (nil = all), returning the parsed published
// projection. Sections outside keep are emptied by the Transform.
func (s *RecapService) runProjectionStage(v *View, owner, analysisID string, scope Scope, reg recapRegistry, doc *ingest.Document, effective, throughResolved int, mode string, committedBefore map[string]int64, keep map[string]bool) (stageOutcome, error) {
	var out stageOutcome
	if s.stages == nil {
		return out, store.ErrInvalid
	}
	prompt, err := v.Prompt(nil)
	if err != nil {
		return out, err
	}
	registryHash := analysis.RegistryHashOf(canonicalRecapRegistryBytes(reg, mode))
	schema := RecapSchema()
	spec := analysis.Spec{
		AnalysisID: analysisID, Scope: scope, Task: analysis.Recap,
		Stage: RecapStageName, StageVersion: RecapStageVersion, PromptVersion: prompts.RecapVersion,
		Schema: schema, Model: savant.Model, RangeLo: 1, RangeHi: throughResolved,
		RegistryHash: registryHash, EffectiveThrough: &effective,
		Instructions: prompts.Recap, Edition: scope.EditionHash, Source: prompt.Source,
		TaskText:        recapTaskText(reg, mode, throughResolved),
		MaxOutputTokens: 16384,
		Transform: func(raw json.RawMessage) (json.RawMessage, error) {
			return transformRecap(reg, doc, throughResolved, effective, mode, ProvenanceProjection, keep, raw)
		},
		Validate: func(raw json.RawMessage) error {
			_, _, _, err := parsePublishedRecap(reg, doc, throughResolved, effective, mode, provenanceMap(ProvenanceProjection), raw)
			return err
		},
	}
	measureJobID, callsBefore, measureOK := s.measure(v.Context(), owner, analysisID, scope, effective, throughResolved, registryHash, prompt.Source)
	runOut, err := s.stages.Run(v.Context(), spec)
	if err != nil {
		return out, err
	}
	pub, parsed, counts, err := parsePublishedRecap(reg, doc, throughResolved, effective, mode, provenanceMap(ProvenanceProjection), runOut.Projection)
	if err != nil {
		return out, err
	}
	if err := v.Check(); err != nil {
		return out, err
	}
	out = stageOutcome{
		pub: pub, parsed: parsed, counts: counts,
		jobID: runOut.JobID, chargeRef: runOut.ChargeRef, revision: runOut.Revision,
	}
	if rev, was := committedBefore[runOut.JobID]; was && rev == runOut.Revision {
		out.cacheHit = true
	}
	if measureOK {
		jobID := measureJobID
		if runOut.JobID != "" {
			jobID = runOut.JobID
		}
		if calls, cerr := s.db.CallsForJob(v.Context(), owner, jobID); cerr == nil && len(calls) >= callsBefore {
			window := calls[callsBefore:]
			out.cacheHit = len(window) == 0
			if len(window) > 0 {
				var sum savant.Usage
				any := false
				for _, c := range window {
					charge, chErr := s.db.Charge(v.Context(), c.ID)
					if chErr == nil && charge.Usage != nil {
						sum.Input += charge.Usage.Input
						sum.CachedInput += charge.Usage.CachedInput
						sum.Output += charge.Usage.Output
						sum.Reasoning += charge.Usage.Reasoning
						sum.Total += charge.Usage.Total
						any = true
					}
				}
				if any {
					out.usage = &sum
				}
			}
		}
	}
	return out, nil
}

func (s *RecapService) stageGenerate(v *View, owner, analysisID string, scope Scope, reg recapRegistry, doc *ingest.Document, effective, throughResolved int, mode string, lastSaved int, chapters [][]string, committedBefore map[string]int64) (RecapResult, error) {
	outcome, err := s.runProjectionStage(v, owner, analysisID, scope, reg, doc, effective, throughResolved, mode, committedBefore, nil)
	if err != nil {
		return RecapResult{}, err
	}
	if s.stageCommitHook != nil {
		s.stageCommitHook()
	}
	recap, err := s.recapFromPublished(v.Context(), owner, analysisID, scope, effective, throughResolved, lastSaved, outcome.pub, outcome.parsed, reg, chapters)
	if err != nil {
		return RecapResult{}, err
	}
	return RecapResult{
		Recap: recap, JobID: outcome.jobID, ChargeRef: outcome.chargeRef,
		Revision: outcome.revision, CacheHit: outcome.cacheHit,
		ProviderUsage: outcome.usage, EvidenceCounts: outcome.counts,
	}, nil
}

// recapStageRow creates (or finds) the durable stage row for one
// recap cache key and rebinds an uncommitted row minted under an
// earlier session of the same scope key family, exactly like
// Stages.prepare. Committed rows are returned untouched.
func (s *RecapService) recapStageRow(ctx context.Context, owner, analysisID string, scope Scope, parts analysis.StageKeyParts, key string) (store.StageJob, error) {
	row, err := s.db.CreateStageJob(ctx, owner, store.StageJobInput{
		AnalysisID: analysisID, Stage: RecapStageName, CacheKey: key, ScopeKey: scope.CacheKey(),
		SessionID: scope.ID, OwnerScope: parts.OwnerScope, StageVersion: RecapStageVersion,
		PromptVersion: prompts.RecapVersion, SchemaName: RecapSchemaName, SchemaHash: parts.SchemaHash,
		Model: savant.Model, RangeLo: parts.RangeLo, RangeHi: parts.RangeHi,
		RegistryHash: parts.RegistryHash, Through: parts.Through,
	})
	if err != nil {
		return store.StageJob{}, err
	}
	if row.Revision == 0 {
		if row.AnalysisID != analysisID || row.OwnerScope != parts.OwnerScope || row.Model != savant.Model ||
			row.RangeLo != parts.RangeLo || row.RangeHi != parts.RangeHi || row.RegistryHash != parts.RegistryHash ||
			row.SchemaHash != parts.SchemaHash || row.Through != parts.Through {
			return store.StageJob{}, store.ErrInvalid
		}
		if row.SessionID != scope.ID || row.ScopeKey != scope.CacheKey() {
			if _, rerr := s.db.RebindStageScope(ctx, owner, row.ID, scope.ID, scope.CacheKey()); rerr != nil {
				return store.StageJob{}, rerr
			}
			row, err = s.db.StageJobByID(ctx, owner, row.ID)
			if err != nil {
				return store.StageJob{}, err
			}
		}
	}
	return row, nil
}

// publishRecapRow commits one validated published recap through the
// store's scoped stage commit (the transaction re-checks the session
// generation, so a limit change mid-generation refuses publication),
// retrying snapshot conflicts and cross-session rebind races exactly
// like Stages.publish. It returns the committed revision and the
// re-parsed published form.
func (s *RecapService) publishRecapRow(v *View, owner, analysisID string, scope Scope, rowID string, rawPub []byte, reg recapRegistry, expected map[string]string, doc *ingest.Document, effective, throughResolved int, mode string) (int64, publishedRecap, parsedRecap, evidence.Counts, error) {
	var emptyPub publishedRecap
	var emptyParsed parsedRecap
	var emptyCounts evidence.Counts
	for attempt := 0; attempt < 16; attempt++ {
		snapNow, err := s.db.Snapshot(v.Context(), owner, analysisID)
		if err != nil {
			return 0, emptyPub, emptyParsed, emptyCounts, err
		}
		rev, err := s.db.CommitStageScoped(v.Context(), owner, rowID, snapNow.Revision, scope, json.RawMessage(rawPub))
		if err == nil {
			pub, parsed, counts, perr := parsePublishedRecap(reg, doc, throughResolved, effective, mode, expected, rawPub)
			if perr != nil {
				return 0, emptyPub, emptyParsed, emptyCounts, perr
			}
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(v.Context()), 5*time.Second)
			_ = s.db.MarkStageCommitted(cleanup, owner, rowID)
			cancel()
			return rev, pub, parsed, counts, nil
		}
		if errors.Is(err, store.ErrStaleScope) {
			return 0, emptyPub, emptyParsed, emptyCounts, err
		}
		current, rerr := s.db.StageJobByID(v.Context(), owner, rowID)
		if rerr != nil {
			return 0, emptyPub, emptyParsed, emptyCounts, err
		}
		if current.Revision > 0 {
			pub, parsed, counts, perr := parsePublishedRecap(reg, doc, throughResolved, effective, mode, expected, current.Projection)
			if perr != nil {
				return 0, emptyPub, emptyParsed, emptyCounts, perr
			}
			return current.Revision, pub, parsed, counts, nil
		}
		if errors.Is(err, store.ErrInvalid) {
			if _, rerr := s.db.RebindStageScope(v.Context(), owner, rowID, scope.ID, scope.CacheKey()); rerr != nil {
				return 0, emptyPub, emptyParsed, emptyCounts, err
			}
			continue
		}
		if !errors.Is(err, store.ErrConflict) {
			return 0, emptyPub, emptyParsed, emptyCounts, err
		}
	}
	return 0, emptyPub, emptyParsed, emptyCounts, store.ErrConflict
}

// runFallbackQA answers the given per-section scoped questions over
// the permitted prefix. Every provider call is linked to jobID
// (StartCall + billing ref = call id + saved raw reply), so an
// undecided attempt remains visible to UncertainAttempts/Reconcile;
// on failure the stage row is classified uncertain (charge still
// pending) or failed under a detached context. Malformed claim
// lists fail closed; individually invalid or surplus claims are
// dropped (at most fallbackClaimsPerSection kept, in order).
func (s *RecapService) runFallbackQA(v *View, owner, jobID string, questions map[string]string) (map[string][]candStatement, savant.Usage, bool, error) {
	scope := v.Scope()
	out := make(map[string][]candStatement, len(questions))
	var usage savant.Usage
	anyUsage := false
	_ = s.db.MarkStageRunning(v.Context(), owner, jobID)
	for _, section := range []string{"recent_events", "last_appearances", "open_threads"} {
		question, wanted := questions[section]
		if !wanted {
			continue
		}
		if err := v.Check(); err != nil {
			return nil, usage, anyUsage, err
		}
		req, err := askRequest(v, store.QuestionInput{
			WorkID: scope.WorkID, SessionID: scope.ID, ScopeRevision: scope.Revision,
			Chapter: v.Through(), Question: question,
		})
		if err != nil {
			return nil, usage, anyUsage, err
		}
		callID, err := s.db.StartCall(v.Context(), owner, jobID, savant.Model)
		if err != nil {
			return nil, usage, anyUsage, err
		}
		fail := func(cause string, retErr error) error {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(v.Context()), 5*time.Second)
			defer cancel()
			if ch, chErr := s.db.Charge(cleanup, callID); chErr == nil && ch.Actual == nil {
				_ = s.db.MarkStageUncertain(cleanup, owner, jobID, cause)
			} else {
				_ = s.db.MarkStageFailed(cleanup, owner, jobID, cause)
			}
			return retErr
		}
		billing := store.Billing{Ref: callID, Reader: owner, Work: scope.WorkID}
		result, derr := s.admission.Do(v.Context(), billing, analysis.Question, req, func(string) error { return nil })
		if len(result.Raw) > 0 {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(v.Context()), 5*time.Second)
			_ = s.db.SaveReply(cleanup, owner, callID, result.Raw)
			cancel()
		}
		if derr != nil {
			return nil, usage, anyUsage, fail("recap fallback provider call failed", derr)
		}
		if result.Usage != nil {
			usage.Input += result.Usage.Input
			usage.CachedInput += result.Usage.CachedInput
			usage.Output += result.Usage.Output
			usage.Reasoning += result.Usage.Reasoning
			usage.Total += result.Usage.Total
			anyUsage = true
		}
		var reply struct {
			Claims []claim `json:"claims"`
		}
		if len(result.Text) > 32768 || jsonv2.Unmarshal([]byte(result.Text), &reply, jsonv2.RejectUnknownMembers(true)) != nil || reply.Claims == nil {
			return nil, usage, anyUsage, fail("recap fallback output invalid", savant.ErrOutput)
		}
		var collected []claim
		for _, c := range reply.Claims {
			if len(collected) >= fallbackClaimsPerSection {
				break
			}
			if strings.TrimSpace(c.Answer) == "" || strings.TrimSpace(c.Source.Quote) == "" {
				continue
			}
			collected = append(collected, c)
		}
		answers, results, verr := verifyClaims(v, collected)
		if verr != nil {
			return nil, usage, anyUsage, fail("recap fallback verification failed", verr)
		}
		stmts := []candStatement{}
		ai := 0
		for i, c := range collected {
			if results[i].Passage == nil || ai >= len(answers) {
				continue
			}
			answer := answers[ai]
			ai++
			stmts = append(stmts, candStatement{
				Text: answer, Quote: c.Source.Quote, Chapter: c.Source.Chapter,
				Before: c.Source.Before, After: c.Source.After,
				CharacterRefs: []string{}, ThreadRefs: []string{}, BeatRefs: []string{},
			})
		}
		out[section] = stmts
	}
	return out, usage, anyUsage, nil
}

// mixedGenerate fills the sections a valid projection covers through
// the projection stage (keeping only those sections) and fills only
// the missing sections from scoped Q&A, publishing one combined
// projection whose per-section provenance records the mix. The
// combined stage row's cache key carries the projection registry
// hash plus the availability bits, so a committed combined recap
// replays with no provider call at all.
func (s *RecapService) mixedGenerate(v *View, owner, analysisID string, scope Scope, reg recapRegistry, avail map[string]bool, doc *ingest.Document, effective, throughResolved int, mode string, lastSaved int, chapterTokens [][]string, committedBefore map[string]int64) (RecapResult, error) {
	if s.admission == nil {
		return RecapResult{}, store.ErrInvalid
	}
	expected := availabilityProvenance(avail)
	prompt, err := v.Prompt(nil)
	if err != nil {
		return RecapResult{}, err
	}
	work, err := s.db.Work(v.Context(), owner, scope.WorkID)
	if err != nil {
		return RecapResult{}, err
	}
	bits := ""
	for _, section := range []string{"recent_events", "last_appearances", "open_threads"} {
		if avail[section] {
			bits += "1"
		} else {
			bits += "0"
		}
	}
	combinedHash := analysis.RegistryHashOf(append(
		append([]byte{}, canonicalRecapRegistryBytes(reg, mode)...),
		[]byte("mixed\x00"+bits)...),
	)
	parts := analysis.StageKeyParts{
		OwnerScope:    analysis.OwnerScopeFor(work.Public, owner, effective),
		WorkID:        scope.WorkID,
		EditionHash:   scope.EditionHash,
		SourceHash:    analysis.SourceHashOf(prompt.Source),
		Model:         savant.Model,
		Stage:         RecapStageName,
		StageVersion:  RecapStageVersion,
		PromptVersion: prompts.RecapVersion,
		SchemaName:    RecapSchemaName,
		SchemaHash:    analysis.SchemaHashOf(RecapSchema()),
		RangeLo:       1,
		RangeHi:       throughResolved,
		Through:       effective,
		RegistryHash:  combinedHash,
	}
	key, err := analysis.StageCacheKey(parts)
	if err != nil {
		return RecapResult{}, err
	}
	row, err := s.recapStageRow(v.Context(), owner, analysisID, scope, parts, key)
	if err != nil {
		return RecapResult{}, err
	}
	if row.Revision > 0 {
		pub, parsed, counts, perr := parsePublishedRecap(reg, doc, throughResolved, effective, mode, expected, row.Projection)
		if perr != nil {
			return RecapResult{}, perr
		}
		recap, rerr := s.recapFromPublished(v.Context(), owner, analysisID, scope, effective, throughResolved, lastSaved, pub, parsed, reg, chapterTokens)
		if rerr != nil {
			return RecapResult{}, rerr
		}
		return RecapResult{Recap: recap, JobID: row.ID, Revision: row.Revision, CacheHit: true, EvidenceCounts: counts}, nil
	}
	outcome, err := s.runProjectionStage(v, owner, analysisID, scope, reg, doc, effective, throughResolved, mode, committedBefore, avail)
	if err != nil {
		return RecapResult{}, err
	}
	questions := make(map[string]string)
	questionFor := map[string]string{
		"recent_events": fallbackRecentQuestion, "last_appearances": fallbackAppearancesQuestion, "open_threads": fallbackThreadsQuestion,
	}
	for section, q := range questionFor {
		if !avail[section] {
			questions[section] = q
		}
	}
	qa, qaUsage, anyQA, err := s.runFallbackQA(v, owner, row.ID, questions)
	if err != nil {
		return RecapResult{}, err
	}
	combined := candRecap{
		RecentEvents:    []candStatement{},
		LastAppearances: []candStatement{},
		OpenThreads:     []candStatement{},
	}
	fromParsed := func(in []parsedStatement) []candStatement {
		out := make([]candStatement, 0, len(in))
		for _, ps := range in {
			out = append(out, ps.cand)
		}
		return out
	}
	if avail["recent_events"] {
		combined.RecentEvents = fromParsed(outcome.parsed.recent)
	} else {
		combined.RecentEvents = qa["recent_events"]
	}
	if avail["last_appearances"] {
		combined.LastAppearances = fromParsed(outcome.parsed.last)
	} else {
		combined.LastAppearances = qa["last_appearances"]
	}
	if avail["open_threads"] {
		combined.OpenThreads = fromParsed(outcome.parsed.open)
	} else {
		combined.OpenThreads = qa["open_threads"]
	}
	chapters, err := permittedChapterTokens(doc, throughResolved)
	if err != nil {
		return RecapResult{}, err
	}
	tokenSet := permittedTokenSet(chapters)
	sections := map[string][]candStatement{
		"recent_events": combined.RecentEvents, "last_appearances": combined.LastAppearances, "open_threads": combined.OpenThreads,
	}
	parsedBySection := make(map[string][]parsedStatement, 3)
	var counts evidence.Counts
	for _, section := range []string{"recent_events", "last_appearances", "open_threads"} {
		sectionReg := reg
		if !avail[section] {
			sectionReg = emptyRecapRegistry()
		}
		parsed, c, perr := parseOneSection(sectionReg, doc, throughResolved, section, sections[section], chapters, tokenSet, registryNameTokens(sectionReg))
		counts.Exact += c.Exact
		counts.Ambiguous += c.Ambiguous
		counts.Rejected += c.Rejected
		if perr != nil {
			return RecapResult{}, perr
		}
		parsedBySection[section] = parsed
	}
	parsed := parsedRecap{
		recent: parsedBySection["recent_events"],
		last:   parsedBySection["last_appearances"],
		open:   parsedBySection["open_threads"],
	}
	pub := buildPublishedRecap(parsed, effective, mode, expected)
	rawPub, err := json.Marshal(pub)
	if err != nil {
		return RecapResult{}, err
	}
	if err := v.Check(); err != nil {
		return RecapResult{}, err
	}
	rev, pub2, parsed2, counts2, err := s.publishRecapRow(v, owner, analysisID, scope, row.ID, rawPub, reg, expected, doc, effective, throughResolved, mode)
	if err != nil {
		return RecapResult{}, err
	}
	recap, err := s.recapFromPublished(v.Context(), owner, analysisID, scope, effective, throughResolved, lastSaved, pub2, parsed2, reg, chapterTokens)
	if err != nil {
		return RecapResult{}, err
	}
	res := RecapResult{Recap: recap, JobID: row.ID, Revision: rev, EvidenceCounts: counts2}
	if rev2, was := committedBefore[row.ID]; was && rev2 == rev {
		res.CacheHit = true
	}
	usage := savant.Usage{}
	anyUsage := false
	if outcome.usage != nil {
		usage = *outcome.usage
		anyUsage = true
	}
	if anyQA {
		usage.Input += qaUsage.Input
		usage.CachedInput += qaUsage.CachedInput
		usage.Output += qaUsage.Output
		usage.Reasoning += qaUsage.Reasoning
		usage.Total += qaUsage.Total
		anyUsage = true
	}
	if anyUsage {
		res.ProviderUsage = &usage
	}
	return res, nil
}

// measure mirrors the overview stage measurement for the recap key.
func (s *RecapService) measure(ctx context.Context, owner, analysisID string, scope Scope, effective, throughResolved int, registryHash, source string) (string, int, bool) {
	work, err := s.db.Work(ctx, owner, scope.WorkID)
	if err != nil {
		return "", 0, false
	}
	parts := analysis.StageKeyParts{
		OwnerScope:    analysis.OwnerScopeFor(work.Public, owner, effective),
		WorkID:        scope.WorkID,
		EditionHash:   scope.EditionHash,
		SourceHash:    analysis.SourceHashOf(source),
		Model:         savant.Model,
		Stage:         RecapStageName,
		StageVersion:  RecapStageVersion,
		PromptVersion: prompts.RecapVersion,
		SchemaName:    RecapSchemaName,
		SchemaHash:    analysis.SchemaHashOf(RecapSchema()),
		RangeLo:       1,
		RangeHi:       throughResolved,
		Through:       effective,
		RegistryHash:  registryHash,
	}
	key, err := analysis.StageCacheKey(parts)
	if err != nil {
		return "", 0, false
	}
	row, err := s.db.CreateStageJob(ctx, owner, store.StageJobInput{
		AnalysisID: analysisID, Stage: RecapStageName, CacheKey: key, ScopeKey: scope.CacheKey(),
		SessionID: scope.ID, OwnerScope: parts.OwnerScope, StageVersion: RecapStageVersion,
		PromptVersion: prompts.RecapVersion, SchemaName: RecapSchemaName, SchemaHash: parts.SchemaHash,
		Model: savant.Model, RangeLo: 1, RangeHi: throughResolved, RegistryHash: registryHash, Through: effective,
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

// Get returns the stored recap for the session's current scope with
// no provider call. A recap committed at another limit, or one whose
// published bytes no longer validate against the current compatible
// projection (or the fallback registry), is store.ErrNotFound:
// moving the limit backwards hides the broader recap until the
// correct scope is generated.
func (s *RecapService) Get(ctx context.Context, owner, analysisID, sessionID string) (Recap, error) {
	if s == nil || s.db == nil || s.reader == nil ||
		strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || strings.TrimSpace(sessionID) == "" {
		return Recap{}, store.ErrInvalid
	}
	v, err := s.reader.Open(ctx, owner, sessionID)
	if err != nil {
		return Recap{}, err
	}
	defer v.Close()
	scope := v.Scope()
	snap, err := s.db.Snapshot(ctx, owner, analysisID)
	if err != nil {
		return Recap{}, err
	}
	if snap.WorkID != scope.WorkID {
		return Recap{}, store.ErrInvalid
	}
	effective, throughResolved, total, mode, lastSaved, doc, err := s.scopeGeometry(v.Context(), owner, v, scope.WorkID)
	if err != nil {
		return Recap{}, err
	}
	chapterTokens, _ := permittedChapterTokens(doc, throughResolved)
	projection, _, err := s.db.StageProjection(v.Context(), owner, analysisID, RecapStageName, effective)
	if err != nil {
		return Recap{}, err
	}
	type trial struct {
		reg      recapRegistry
		expected map[string]string
	}
	var trials []trial
	if s.atlas != nil {
		if p, aerr := s.atlas.Atlas(v.Context(), owner, analysisID, scope.Through); aerr == nil &&
			projectionValid(p, effective, throughResolved, total) {
			reg := buildRecapRegistry(p)
			trials = append(trials,
				trial{reg, availabilityProvenance(projectionAvailability(p))},
				trial{reg, nil},
			)
		}
	}
	trials = append(trials, trial{emptyRecapRegistry(), provenanceMap(ProvenanceFallbackQA)})
	for _, t := range trials {
		pub, parsed, _, perr := parsePublishedRecap(t.reg, doc, throughResolved, effective, mode, t.expected, projection)
		if perr != nil {
			continue
		}
		if err := v.Check(); err != nil {
			return Recap{}, err
		}
		return s.recapFromPublished(v.Context(), owner, analysisID, scope, effective, throughResolved, lastSaved, pub, parsed, t.reg, chapterTokens)
	}
	return Recap{}, store.ErrNotFound
}

// fallbackGenerate fills every section from scoped Q&A over the
// permitted prefix (analysis.Question tasks, prompts.Ask requests,
// ask.go claim verification), validates the assembled candidate with
// the same parser as the stage path, and publishes it through the
// scoped stage commit. Every provider call is linked to the stage
// row (see runFallbackQA). A committed fallback recap for this exact
// cache key replays with no provider call.
func (s *RecapService) fallbackGenerate(v *View, owner, analysisID string, effective, throughResolved int, mode string, lastSaved int, doc *ingest.Document, chapters [][]string, committedBefore map[string]int64) (RecapResult, error) {
	if s.admission == nil {
		return RecapResult{}, store.ErrInvalid
	}
	scope := v.Scope()
	reg := emptyRecapRegistry()
	registryHash := analysis.RegistryHashOf(canonicalRecapRegistryBytes(reg, mode))
	prompt, err := v.Prompt(nil)
	if err != nil {
		return RecapResult{}, err
	}
	work, err := s.db.Work(v.Context(), owner, scope.WorkID)
	if err != nil {
		return RecapResult{}, err
	}
	parts := analysis.StageKeyParts{
		OwnerScope:    analysis.OwnerScopeFor(work.Public, owner, effective),
		WorkID:        scope.WorkID,
		EditionHash:   scope.EditionHash,
		SourceHash:    analysis.SourceHashOf(prompt.Source),
		Model:         savant.Model,
		Stage:         RecapStageName,
		StageVersion:  RecapStageVersion,
		PromptVersion: prompts.RecapVersion,
		SchemaName:    RecapSchemaName,
		SchemaHash:    analysis.SchemaHashOf(RecapSchema()),
		RangeLo:       1,
		RangeHi:       throughResolved,
		Through:       effective,
		RegistryHash:  registryHash,
	}
	key, err := analysis.StageCacheKey(parts)
	if err != nil {
		return RecapResult{}, err
	}
	row, err := s.recapStageRow(v.Context(), owner, analysisID, scope, parts, key)
	if err != nil {
		return RecapResult{}, err
	}
	expected := provenanceMap(ProvenanceFallbackQA)
	if row.Revision > 0 {
		pub, parsed, counts, perr := parsePublishedRecap(reg, doc, throughResolved, effective, mode, expected, row.Projection)
		if perr != nil {
			return RecapResult{}, perr
		}
		recap, rerr := s.recapFromPublished(v.Context(), owner, analysisID, scope, effective, throughResolved, lastSaved, pub, parsed, reg, chapters)
		if rerr != nil {
			return RecapResult{}, rerr
		}
		return RecapResult{Recap: recap, JobID: row.ID, Revision: row.Revision, CacheHit: true, EvidenceCounts: counts}, nil
	}
	qa, usage, anyUsage, err := s.runFallbackQA(v, owner, row.ID, map[string]string{
		"recent_events": fallbackRecentQuestion, "last_appearances": fallbackAppearancesQuestion, "open_threads": fallbackThreadsQuestion,
	})
	if err != nil {
		return RecapResult{}, err
	}
	cand := candRecap{
		RecentEvents:    qa["recent_events"],
		LastAppearances: qa["last_appearances"],
		OpenThreads:     qa["open_threads"],
	}
	if cand.RecentEvents == nil {
		cand.RecentEvents = []candStatement{}
	}
	if cand.LastAppearances == nil {
		cand.LastAppearances = []candStatement{}
	}
	if cand.OpenThreads == nil {
		cand.OpenThreads = []candStatement{}
	}
	rawCand, err := json.Marshal(cand)
	if err != nil {
		return RecapResult{}, err
	}
	parsed, _, err := parseRecapCandidate(reg, doc, throughResolved, rawCand)
	if err != nil {
		return RecapResult{}, err
	}
	pub := buildPublishedRecap(parsed, effective, mode, expected)
	rawPub, err := json.Marshal(pub)
	if err != nil {
		return RecapResult{}, err
	}
	if err := v.Check(); err != nil {
		return RecapResult{}, err
	}
	rev, pub2, parsed2, counts, err := s.publishRecapRow(v, owner, analysisID, scope, row.ID, rawPub, reg, expected, doc, effective, throughResolved, mode)
	if err != nil {
		return RecapResult{}, err
	}
	recap, err := s.recapFromPublished(v.Context(), owner, analysisID, scope, effective, throughResolved, lastSaved, pub2, parsed2, reg, chapters)
	if err != nil {
		return RecapResult{}, err
	}
	res := RecapResult{Recap: recap, JobID: row.ID, Revision: rev, EvidenceCounts: counts}
	if rev2, was := committedBefore[row.ID]; was && rev2 == rev {
		res.CacheHit = true
	}
	if anyUsage {
		u := usage
		res.ProviderUsage = &u
	}
	return res, nil
}
