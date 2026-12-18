package atlas

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
	"github.com/nrynss/sagabreaker/prompts"
)

// Bounded detail extraction: one "beats" stage per (parent beat,
// chapter range, registry state) at one reading limit. The stage
// receives the published cast registry (characters, threads and
// overview beats, plus the parent beat) and emits finer beats under
// that parent, the events they record, ordered thread membership and
// thread status updates. Model output uses only temporary registry
// references (char1, thread1, beat1) and new local keys (db1, e1); Go
// resolves every reference to a stable ID minted or recorded at this
// same (analysis, limit), verifies exact evidence inside the requested
// range, and stamps the parent edge itself, so the model cannot forge
// parent links, cycles or cross-scope edges. The committed projection
// is the published detail layer; recording it is additive and never
// rewrites the overview projection or any parent beat row.
//
// Refs in the registry listing are assigned in a content-deterministic
// order (by name/title/chapter/anchor, never by salted ID), and the
// registry hash in the cache key is computed over that same content
// (plus the parent beat and the requested range), so a whole-work
// public cache entry can be rebased onto another analysis by the
// lenient Transform published->candidate conversion, exactly like the
// overview stage. Strict Validate then re-derives every ID, anchor and
// resolved reference for the caller and fails closed on any mismatch.
// A detail beat ID that already exists at this limit is accepted only
// when the recorded content is identical (a replay); the same anchor
// cited under a different parent is rejected rather than moved.

const (
	BeatsStageName    = "beats"
	BeatsStageVersion = "v1"
	BeatsSchemaName   = "beats"

	// BeatsPartStage stores one part of a long text read in several calls.
	BeatsPartStage   = BeatsStageName + "_part"
	BeatsPartVersion = BeatsStageVersion + analysis.PartsSuffix

	MaxDetailBeats   = store.MaxDetailBeats
	MaxDetailEvents  = store.MaxDetailEvents
	MaxThreadLinks   = store.MaxThreadLinks
	MaxThreadUpdates = store.MaxThreadUpdates
)

var detailImportances = map[string]bool{
	"major": true, "supporting": true, "minor": true,
}

// BeatsSchema is the strict extraction schema for the detail stage.
func BeatsSchema() *savant.Schema {
	return &savant.Schema{Name: BeatsSchemaName, Definition: []byte(beatsSchemaJSON)}
}

const beatsSchemaJSON = `{
  "type": "object",
  "properties": {
    "beats": {"type": "array", "items": {"type": "object", "properties": {
      "key": {"type": "string"},
      "title": {"type": "string"},
      "kind": {"type": "string", "enum": ["introduction", "discovery", "choice", "reversal", "reunion", "resolution", "turning_point", "other"]},
      "importance": {"type": "string", "enum": ["major", "supporting", "minor"]},
      "chapter": {"type": "integer"},
      "reveal_chapter": {"type": "integer"},
      "chronology_chapter": {"type": "integer"},
      "character_refs": {"type": "array", "items": {"type": "string"}},
      "thread_refs": {"type": "array", "items": {"type": "string"}},
      "quote": {"type": "string"},
      "before": {"type": "string"},
      "after": {"type": "string"}
    }, "required": ["key", "title", "kind", "importance", "chapter", "reveal_chapter", "chronology_chapter", "character_refs", "thread_refs", "quote", "before", "after"], "additionalProperties": false}},
    "events": {"type": "array", "items": {"type": "object", "properties": {
      "key": {"type": "string"},
      "beat_key": {"type": "string"},
      "title": {"type": "string"},
      "quote": {"type": "string"},
      "chapter": {"type": "integer"},
      "before": {"type": "string"},
      "after": {"type": "string"}
    }, "required": ["key", "beat_key", "title", "quote", "chapter", "before", "after"], "additionalProperties": false}},
    "thread_links": {"type": "array", "items": {"type": "object", "properties": {
      "thread_ref": {"type": "string"},
      "beat_ref": {"type": "string"}
    }, "required": ["thread_ref", "beat_ref"], "additionalProperties": false}},
    "thread_updates": {"type": "array", "items": {"type": "object", "properties": {
      "thread_ref": {"type": "string"},
      "status": {"type": "string", "enum": ["open", "resolved"]},
      "resolved_chapter": {"type": "integer"},
      "quote": {"type": "string"},
      "chapter": {"type": "integer"},
      "before": {"type": "string"},
      "after": {"type": "string"}
    }, "required": ["thread_ref", "status", "resolved_chapter", "quote", "chapter", "before", "after"], "additionalProperties": false}}
  },
  "required": ["beats", "events", "thread_links", "thread_updates"],
  "additionalProperties": false
}`

// DetailRequest is one bounded detail request. ParentBeatID names a
// published overview beat or an already-recorded detail beat at the
// session's limit (empty = no parent). RangeLo/RangeHi bound the
// chapters detail may cite; zero values default to the parent's
// chapter (or chapter 1) through the session limit. Task selects the
// admission class: the zero value (Extraction) is background work;
// SelectedChapter promotes the stage to interactive admission (the
// T4.5 selected-chapter HTTP path). Any other task is rejected here
// rather than silently reclassified by the stage coordinator.
type DetailRequest struct {
	ParentBeatID string
	RangeLo      int
	RangeHi      int
	Task         analysis.Task

	// BeatsQuoteRuleRestated appends the quote rule to the end of the
	// task text and marks the stage key, for a retry after a reply whose
	// quotes were unusable (issue #150). The default (false) keeps the
	// task text and every existing key byte-identical.
	BeatsQuoteRuleRestated bool
	// BeatsMaxItems bounds the beats accepted from this call, so an
	// operator can ask for fewer items on a retry. Zero means the stage
	// default MaxDetailBeats; a value must be in 1..MaxDetailBeats and
	// also marks the stage key.
	BeatsMaxItems int
}

// DetailEvent is a published event view: what happened, recorded
// separately from the beat that says what changed.
type DetailEvent struct {
	ID         string            `json:"id"`
	LocalKey   string            `json:"local_key,omitempty"`
	BeatID     string            `json:"beat_id"`
	Title      string            `json:"title"`
	Chapter    int               `json:"chapter"`
	Quote      string            `json:"quote"`
	EvidenceID string            `json:"evidence_id,omitempty"`
	Passage    *evidence.Passage `json:"passage,omitempty"`
}

// StoryBeat is the unified beat view across published levels: an
// overview beat (Source "overview", Importance unset) or a detail beat
// (Source "detail"). Chapter is the telling chapter (where the
// evidence passage occurs); RevealChapter and ChronologyChapter are
// stored separately and never conflated with it.
type StoryBeat struct {
	ID                string            `json:"id"`
	Source            string            `json:"source"`
	LocalKey          string            `json:"local_key,omitempty"`
	Title             string            `json:"title"`
	Kind              string            `json:"kind"`
	Importance        string            `json:"importance,omitempty"`
	Chapter           int               `json:"chapter"`
	RevealChapter     int               `json:"reveal_chapter"`
	ChronologyChapter int               `json:"chronology_chapter"`
	ParentID          string            `json:"parent_id,omitempty"`
	ParentSource      string            `json:"parent_source,omitempty"`
	CharacterIDs      []string          `json:"character_ids"`
	ThreadIDs         []string          `json:"thread_ids"`
	Quote             string            `json:"quote"`
	EvidenceID        string            `json:"evidence_id,omitempty"`
	Passage           *evidence.Passage `json:"passage,omitempty"`
	Event             *DetailEvent      `json:"event,omitempty"`
}

// ThreadLinkView is one ordered thread membership entry.
type ThreadLinkView struct {
	ThreadID   string `json:"thread_id"`
	BeatSource string `json:"beat_source"`
	BeatID     string `json:"beat_id"`
	Ordinal    int    `json:"ordinal"`
}

// ThreadUpdateView is the published status of one thread after a
// detail stage.
type ThreadUpdateView struct {
	ThreadID        string            `json:"thread_id"`
	Status          string            `json:"status"`
	ResolvedChapter int               `json:"resolved_chapter"`
	EvidenceID      string            `json:"evidence_id,omitempty"`
	Passage         *evidence.Passage `json:"passage,omitempty"`
}

// DetailView is one published detail stage's worth of beats, events,
// thread links and thread statuses at one limit.
type DetailView struct {
	Through       int                `json:"through_chapter"`
	Parent        *StoryBeat         `json:"parent,omitempty"`
	Beats         []StoryBeat        `json:"beats"`
	Events        []DetailEvent      `json:"events"`
	ThreadLinks   []ThreadLinkView   `json:"thread_links"`
	ThreadUpdates []ThreadUpdateView `json:"thread_updates"`
}

// DetailResult is one published detail stage plus its receipts,
// mirroring the overview Result cache-hit measurement.
type DetailResult struct {
	Detail         DetailView      `json:"detail"`
	JobID          string          `json:"job_id"`
	ChargeRef      string          `json:"charge_ref,omitempty"`
	Revision       int64           `json:"revision"`
	CacheHit       bool            `json:"cache_hit"`
	ProviderUsage  *savant.Usage   `json:"provider_usage,omitempty"`
	EvidenceCounts evidence.Counts `json:"evidence_counts"`
}

// Expansion is a parent beat with its direct child detail beats in
// telling order.
type Expansion struct {
	Parent   StoryBeat   `json:"parent"`
	Children []StoryBeat `json:"children"`
}

// --- Registry ---

type regChar struct {
	Ref          string
	ID           string
	Name         string
	FirstChapter int
	Anchor       EvidenceAnchor
	Aliases      []string
}

type regThread struct {
	Ref     string
	ID      string
	Title   string
	Chapter int
	Anchor  EvidenceAnchor
}

type regOverviewBeat struct {
	Ref           string
	ID            string
	Title         string
	Kind          string
	Chapter       int
	RevealChapter int
	Anchor        EvidenceAnchor
	CharacterIDs  []string
	ThreadIDs     []string
}

type regParent struct {
	Source         string
	ID             string
	Title          string
	Kind           string
	Importance     string
	Chapter        int
	RevealChapter  int
	Anchor         EvidenceAnchor
	CharacterNames []string
	// Index is the parent's ordinal within its identical-content
	// sibling group at its level (overview beats, or existing detail
	// beats), ordered by ID. It disambiguates content-identical
	// parents with different IDs in the registry hash: without it two
	// such parents would share a stage key and return each other's
	// projections. Restricting it to the identical group keeps it
	// stable when different-content beats are inserted nearby.
	Index int
}

type detailRegistry struct {
	chars          []regChar
	charByRef      map[string]int
	charNameByID   map[string]string
	threads        []regThread
	threadByRef    map[string]int
	overview       []regOverviewBeat
	overviewByRef  map[string]int
	overviewByID   map[string]int
	parent         *regParent
	existing       []store.StoredDetailBeat
	existingEvents []store.StoredDetailEvent
}

func anchorLess(a, b EvidenceAnchor) bool {
	if a.Chapter != b.Chapter {
		return a.Chapter < b.Chapter
	}
	if a.NormalizedStart != b.NormalizedStart {
		return a.NormalizedStart < b.NormalizedStart
	}
	if a.OriginalStart != b.OriginalStart {
		return a.OriginalStart < b.OriginalStart
	}
	return false
}

// buildRegistry assigns temporary references in content-deterministic
// order. Only the cast at this analysis and limit is consulted; a
// higher-limit cast is never read when minting restricted detail.
func buildRegistry(ov Overview, existing []store.StoredDetailBeat, existingEvents []store.StoredDetailEvent, parent *regParent) detailRegistry {
	reg := detailRegistry{
		charByRef:      map[string]int{},
		charNameByID:   map[string]string{},
		threadByRef:    map[string]int{},
		overviewByRef:  map[string]int{},
		overviewByID:   map[string]int{},
		parent:         parent,
		existing:       existing,
		existingEvents: existingEvents,
	}
	chars := make([]regChar, 0, len(ov.Characters))
	for _, c := range ov.Characters {
		rc := regChar{ID: c.ID, Name: c.Name, FirstChapter: c.FirstChapter, Anchor: anchorOf(c.FirstPassage)}
		for _, a := range c.Aliases {
			rc.Aliases = append(rc.Aliases, a.Name)
		}
		chars = append(chars, rc)
		reg.charNameByID[c.ID] = c.Name
	}
	sort.SliceStable(chars, func(i, j int) bool {
		a, b := chars[i], chars[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.FirstChapter != b.FirstChapter {
			return a.FirstChapter < b.FirstChapter
		}
		if anchorLess(a.Anchor, b.Anchor) {
			return true
		}
		if anchorLess(b.Anchor, a.Anchor) {
			return false
		}
		return a.ID < b.ID
	})
	for i := range chars {
		chars[i].Ref = fmt.Sprintf("char%d", i+1)
		reg.charByRef[chars[i].Ref] = i
	}
	reg.chars = chars

	threads := make([]regThread, 0, len(ov.Threads))
	for _, t := range ov.Threads {
		threads = append(threads, regThread{ID: t.ID, Title: t.Title, Chapter: t.Chapter, Anchor: anchorOf(t.Passage)})
	}
	sort.SliceStable(threads, func(i, j int) bool {
		a, b := threads[i], threads[j]
		if a.Title != b.Title {
			return a.Title < b.Title
		}
		if a.Chapter != b.Chapter {
			return a.Chapter < b.Chapter
		}
		if anchorLess(a.Anchor, b.Anchor) {
			return true
		}
		if anchorLess(b.Anchor, a.Anchor) {
			return false
		}
		return a.ID < b.ID
	})
	for i := range threads {
		threads[i].Ref = fmt.Sprintf("thread%d", i+1)
		reg.threadByRef[threads[i].Ref] = i
	}
	reg.threads = threads

	beats := make([]regOverviewBeat, 0, len(ov.Beats))
	for _, b := range ov.Beats {
		beats = append(beats, regOverviewBeat{
			ID: b.ID, Title: b.Title, Kind: b.Kind, Chapter: b.Chapter,
			RevealChapter: b.RevealChapter, Anchor: anchorOf(b.Passage),
			CharacterIDs: b.CharacterIDs, ThreadIDs: b.ThreadIDs,
		})
	}
	sort.SliceStable(beats, func(i, j int) bool {
		a, b := beats[i], beats[j]
		if a.Chapter != b.Chapter {
			return a.Chapter < b.Chapter
		}
		if anchorLess(a.Anchor, b.Anchor) {
			return true
		}
		if anchorLess(b.Anchor, a.Anchor) {
			return false
		}
		if a.Title != b.Title {
			return a.Title < b.Title
		}
		return a.ID < b.ID
	})
	for i := range beats {
		beats[i].Ref = fmt.Sprintf("beat%d", i+1)
		reg.overviewByRef[beats[i].Ref] = i
		reg.overviewByID[beats[i].ID] = i
	}
	reg.overview = beats
	assignParentIndex(&reg)
	return reg
}

// assignParentIndex stamps reg.parent with its ordinal within the
// group of beats at its level whose content is identical to the
// parent's (same content line, index excluded), ordered by ID. Only
// identical siblings share a content line, so inserting a
// different-content beat that sorts earlier never shifts the index —
// a global sorted position would change the registry hash (and the
// committed parent content key) on any such insertion, forcing a
// second-level replay to re-pay and breaking heal matching. Called
// at the end of buildRegistry.
func assignParentIndex(reg *detailRegistry) {
	if reg.parent == nil {
		return
	}
	p := *reg.parent
	p.Index = 0
	key := parentContentLine(p)
	var group []string
	namesOf := func(ids []string) []string {
		names := make([]string, 0, len(ids))
		for _, id := range ids {
			if name, ok := reg.charNameByID[id]; ok {
				names = append(names, name)
			}
		}
		return names
	}
	if p.Source == store.BeatSourceOverview {
		for _, ob := range reg.overview {
			cand := regParent{
				Source: store.BeatSourceOverview, ID: ob.ID, Title: ob.Title, Kind: ob.Kind,
				Chapter: ob.Chapter, RevealChapter: ob.RevealChapter, Anchor: ob.Anchor,
				CharacterNames: namesOf(ob.CharacterIDs),
			}
			if parentContentLine(cand) == key {
				group = append(group, ob.ID)
			}
		}
	} else {
		for _, eb := range reg.existing {
			cand := regParent{
				Source: store.BeatSourceDetail, ID: eb.ID, Title: eb.Title, Kind: eb.Kind,
				Importance: eb.Importance, Chapter: eb.Chapter, RevealChapter: eb.RevealChapter,
				Anchor: anchorOf(eb.Passage), CharacterNames: namesOf(eb.CharacterIDs),
			}
			if parentContentLine(cand) == key {
				group = append(group, eb.ID)
			}
		}
	}
	sort.Strings(group)
	for i, id := range group {
		if id == reg.parent.ID {
			reg.parent.Index = i
			return
		}
	}
}

func parentContentLine(p regParent) string {
	names := append([]string(nil), p.CharacterNames...)
	sort.Strings(names)
	return strings.Join([]string{
		p.Source, fmt.Sprintf("idx:%d", p.Index), p.Kind, p.Importance, p.Title,
		fmt.Sprintf("%d:%d", p.Chapter, p.RevealChapter),
		fmt.Sprintf("%d:%d-%d:%d-%d", p.Anchor.Chapter, p.Anchor.OriginalStart, p.Anchor.OriginalEnd, p.Anchor.NormalizedStart, p.Anchor.NormalizedEnd),
		strings.Join(names, ","),
	}, "\x00")
}

func parentContentKey(p regParent) string {
	return identityHash("detail-parent", parentContentLine(p))
}

// detailOptions are the per-call beats request variations that change
// what is asked (and so must change the stage key). The zero value is
// the ordinary request: default task text and the default item bound.
type detailOptions struct {
	quoteRuleRestated bool
	maxItems          int
}

// detailOptionsFromRequest validates the request variations. A bound
// outside 1..MaxDetailBeats (0 meaning default) is invalid rather than
// silently clamped, so an operator's typo cannot run a different request
// than the one they meant.
func detailOptionsFromRequest(req DetailRequest) (detailOptions, error) {
	if req.BeatsMaxItems < 0 || req.BeatsMaxItems > MaxDetailBeats {
		return detailOptions{}, store.ErrInvalid
	}
	return detailOptions{quoteRuleRestated: req.BeatsQuoteRuleRestated, maxItems: req.BeatsMaxItems}, nil
}

// marker names the variations in the registry hash, like illustrations'
// KeyMarker: a retry with a restated rule or a smaller bound gets its own
// stage key instead of replaying the failed reply from cache. The default
// request has no marker, so existing keys do not move.
func (o detailOptions) marker() string {
	var parts []string
	if o.quoteRuleRestated {
		parts = append(parts, "quote-rule")
	}
	if o.maxItems > 0 && o.maxItems < MaxDetailBeats {
		parts = append(parts, fmt.Sprintf("max-items=%d", o.maxItems))
	}
	return strings.Join(parts, ",")
}

// canonicalRegistryBytes is the exact content hashed into the stage
// cache key: cast parties by content, the parent beat by content, the
// requested range, and any request variation. Salted IDs never enter
// it, so equal registries share a key and rebasing (not re-derivation
// under the wrong salt) is what separates callers' projections.
func canonicalRegistryBytes(reg detailRegistry, lo, hi int, opts detailOptions) []byte {
	var b strings.Builder
	threadTitleByID := make(map[string]string, len(reg.threads))
	for _, t := range reg.threads {
		threadTitleByID[t.ID] = t.Title
	}
	for _, c := range reg.chars {
		aliases := append([]string(nil), c.Aliases...)
		sort.Strings(aliases)
		fmt.Fprintf(&b, "char\x00%s\x00%d\x00%d:%d-%d:%d-%d\x00%s\n", c.Name, c.FirstChapter,
			c.Anchor.Chapter, c.Anchor.OriginalStart, c.Anchor.OriginalEnd, c.Anchor.NormalizedStart, c.Anchor.NormalizedEnd,
			strings.Join(aliases, ","))
	}
	for _, t := range reg.threads {
		fmt.Fprintf(&b, "thread\x00%s\x00%d\x00%d:%d-%d:%d-%d\n", t.Title, t.Chapter,
			t.Anchor.Chapter, t.Anchor.OriginalStart, t.Anchor.OriginalEnd, t.Anchor.NormalizedStart, t.Anchor.NormalizedEnd)
	}
	for _, ob := range reg.overview {
		names := make([]string, 0, len(ob.CharacterIDs))
		for _, cid := range ob.CharacterIDs {
			names = append(names, reg.charNameByID[cid])
		}
		sort.Strings(names)
		titles := make([]string, 0, len(ob.ThreadIDs))
		for _, tid := range ob.ThreadIDs {
			titles = append(titles, threadTitleByID[tid])
		}
		sort.Strings(titles)
		fmt.Fprintf(&b, "beat\x00%s\x00%s\x00%d:%d\x00%d:%d-%d:%d-%d\x00%s\x00%s\n", ob.Kind, ob.Title, ob.Chapter, ob.RevealChapter,
			ob.Anchor.Chapter, ob.Anchor.OriginalStart, ob.Anchor.OriginalEnd, ob.Anchor.NormalizedStart, ob.Anchor.NormalizedEnd,
			strings.Join(names, ","), strings.Join(titles, ","))
	}
	if reg.parent != nil {
		b.WriteString("parent\x00" + parentContentLine(*reg.parent) + "\n")
	}
	fmt.Fprintf(&b, "range\x00%d-%d\n", lo, hi)
	if marker := opts.marker(); marker != "" {
		fmt.Fprintf(&b, "options\x00%s\n", marker)
	}
	return []byte(b.String())
}

// detailQuoteRule restates the quote rule at the end of the task text
// for a retry after a quote-format fault (issue #150): two Mahabharata
// replies had every quote as "," or moved into before/after with a
// leading ':'. It is appended only when BeatsQuoteRuleRestated is set,
// so the default task text (and the prompt it describes) is unchanged.
const detailQuoteRule = "Quote rule: \"quote\" must be a verbatim sentence from the visible text; never a bare separator; never move the quote into \"before\" or \"after\".\n"

func registryTaskText(reg detailRegistry, lo, hi int, opts detailOptions) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Bounded detail request: chapters %d-%d only. Registry references:\n", lo, hi)
	for _, c := range reg.chars {
		aliases := "-"
		if len(c.Aliases) > 0 {
			aliases = strings.Join(c.Aliases, ", ")
		}
		fmt.Fprintf(&b, "%s = %s %q first chapter %d aliases: %s\n", c.Ref, c.ID, c.Name, c.FirstChapter, aliases)
	}
	for _, t := range reg.threads {
		fmt.Fprintf(&b, "%s = %s %q chapter %d\n", t.Ref, t.ID, t.Title, t.Chapter)
	}
	for _, ob := range reg.overview {
		fmt.Fprintf(&b, "%s = %s %q chapter %d kind %s reveal chapter %d\n", ob.Ref, ob.ID, ob.Title, ob.Chapter, ob.Kind, ob.RevealChapter)
	}
	if reg.parent == nil {
		b.WriteString("Parent beat to expand: none.\n")
	} else {
		p := reg.parent
		fmt.Fprintf(&b, "Parent beat to expand: %s %q chapter %d kind %s reveal chapter %d\n", p.ID, p.Title, p.Chapter, p.Kind, p.RevealChapter)
	}
	fmt.Fprintf(&b, "Return new beats with keys db1, db2, ... citing only chapters %d-%d, character_refs and thread_refs by registry reference only.\n", lo, hi)
	if opts.maxItems > 0 && opts.maxItems < MaxDetailBeats {
		fmt.Fprintf(&b, "Return at most %d new beats.\n", opts.maxItems)
	}
	if opts.quoteRuleRestated {
		b.WriteString(detailQuoteRule)
	}
	return b.String()
}

// --- Model candidate ---

type candDetailBeat struct {
	Key               string   `json:"key"`
	Title             string   `json:"title"`
	Kind              string   `json:"kind"`
	Importance        string   `json:"importance"`
	Chapter           int      `json:"chapter"`
	RevealChapter     int      `json:"reveal_chapter"`
	ChronologyChapter int      `json:"chronology_chapter"`
	CharacterRefs     []string `json:"character_refs"`
	ThreadRefs        []string `json:"thread_refs"`
	Quote             string   `json:"quote"`
	Before            string   `json:"before"`
	After             string   `json:"after"`
}

type candDetailEvent struct {
	Key     string `json:"key"`
	BeatKey string `json:"beat_key"`
	Title   string `json:"title"`
	Quote   string `json:"quote"`
	Chapter int    `json:"chapter"`
	Before  string `json:"before"`
	After   string `json:"after"`
}

type candThreadLink struct {
	ThreadRef string `json:"thread_ref"`
	BeatRef   string `json:"beat_ref"`
}

type candThreadUpdate struct {
	ThreadRef       string `json:"thread_ref"`
	Status          string `json:"status"`
	ResolvedChapter int    `json:"resolved_chapter"`
	Quote           string `json:"quote"`
	Chapter         int    `json:"chapter"`
	Before          string `json:"before"`
	After           string `json:"after"`
}

type candDetail struct {
	Beats         []candDetailBeat   `json:"beats"`
	Events        []candDetailEvent  `json:"events"`
	ThreadLinks   []candThreadLink   `json:"thread_links"`
	ThreadUpdates []candThreadUpdate `json:"thread_updates"`
}

// cleanRef trims whitespace and stray leading punctuation a model
// sometimes puts before a registry ref (".char18" for "char18").
func cleanRef(ref string) string {
	return strings.TrimLeft(strings.TrimSpace(ref), ".#@")
}

// --- Quote repair ---

// unusableDetailQuote reports a quote that cannot be a real passage:
// empty, or nothing but whitespace and punctuation. A failed Mahabharata
// reply returned "," for every quote and anchor (issue #150).
func unusableDetailQuote(q string) bool {
	for _, r := range q {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// detailAnchorRepairs returns the text to try as the quote when the
// model's quote is unusable but it moved the quote into an anchor with a
// leading ':'. Each anchor loses the ':' and one layer of surrounding
// double quotes. The result is only a candidate: the caller keeps it
// only when evidence.Resolve verifies it exactly against the visible
// text, so an invented anchor can never become a quote.
func detailAnchorRepairs(quote, before, after string) []string {
	if !unusableDetailQuote(quote) {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, anchor := range []string{before, after} {
		s := strings.TrimSpace(anchor)
		if !strings.HasPrefix(s, ":") {
			continue
		}
		s = strings.TrimSpace(strings.TrimPrefix(s, ":"))
		s = strings.TrimSpace(strings.TrimPrefix(s, `"`))
		s = strings.TrimSpace(strings.TrimSuffix(s, `"`))
		if unusableDetailQuote(s) || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// detailQuoteAttempt is one (quote, anchors) spelling to verify.
type detailQuoteAttempt struct {
	quote, before, after string
}

// resolveDetailQuote verifies one item's evidence. When the quote is
// unusable and an anchor carries a ':'-prefixed copy of it, the anchor
// text is tried instead with no anchors, under the same chapter hint.
// It returns the fields to publish: a repaired quote replaces the
// original and drops the anchors, so a stored item never claims
// unverified context. Only an Exact resolution is ever returned.
func resolveDetailQuote(resolve func(quote string, chapter int, before, after string) (*evidence.Passage, bool, error), quote string, chapter int, before, after string) (passage *evidence.Passage, outQuote, outBefore, outAfter string, drop bool, err error) {
	attempts := []detailQuoteAttempt{{quote: quote, before: before, after: after}}
	if repaired := detailAnchorRepairs(quote, before, after); len(repaired) > 0 {
		attempts = nil
		for _, q := range repaired {
			attempts = append(attempts, detailQuoteAttempt{quote: q})
		}
	}
	for _, at := range attempts {
		p, dropped, rerr := resolve(at.quote, chapter, at.before, at.after)
		if rerr != nil {
			return nil, quote, before, after, false, rerr
		}
		if dropped || p == nil {
			continue
		}
		return p, at.quote, at.before, at.after, false, nil
	}
	return nil, quote, before, after, true, nil
}

// --- Parsed (validated, ID-resolved) detail ---

type parsedBeat struct {
	cand      candDetailBeat
	passage   *evidence.Passage
	reveal    int
	id        string
	charIDs   []string
	chars     []regChar
	threadIDs []string
	threads   []regThread
}

type parsedEvent struct {
	cand    candDetailEvent
	passage *evidence.Passage
	id      string
	beatID  string
}

type parsedLink struct {
	thread     regThread
	beatSource string
	beatID     string
	beatLocal  string // New-beat local key for detail beats, else "".
	beatRef    string // Registry ref for overview beats, else "".
	beatTitle  string
	chapter    int
	normStart  int
}

type parsedUpdate struct {
	cand            candThreadUpdate
	thread          regThread
	passage         *evidence.Passage
	resolvedChapter int
}

type parsedDetail struct {
	beats   []parsedBeat
	events  []parsedEvent
	links   []parsedLink
	updates []parsedUpdate
	parent  *regParent
	lo, hi  int
}

func detailBeatID(analysisID, anchorToken string, passage *evidence.Passage, anchorOffset, ordinal int) (string, error) {
	if strings.TrimSpace(analysisID) == "" || passage == nil || ordinal < 0 || anchorOffset < 0 {
		return "", beatsErr("detail beat id anchor inputs")
	}
	norm, err := normalizedMatch(anchorToken)
	if err != nil || norm == "" {
		return "", beatsErr("detail beat id anchor token")
	}
	sum := identityHash(analysisID, "detail_beat",
		fmt.Sprintf("%d:%d", passage.Chapter, passage.Normalized.Start+anchorOffset), norm)
	id := "dbeat_" + sum[:32]
	if ordinal > 0 {
		id = fmt.Sprintf("%s_%d", id, ordinal)
	}
	return id, nil
}

func detailEventID(analysisID, anchorToken string, passage *evidence.Passage, anchorOffset, ordinal int) (string, error) {
	if strings.TrimSpace(analysisID) == "" || passage == nil || ordinal < 0 || anchorOffset < 0 {
		return "", beatsErr("detail event id anchor inputs")
	}
	norm, err := normalizedMatch(anchorToken)
	if err != nil || norm == "" {
		return "", beatsErr("detail event id anchor token")
	}
	sum := identityHash(analysisID, "detail_event",
		fmt.Sprintf("%d:%d", passage.Chapter, passage.Normalized.Start+anchorOffset), norm)
	id := "event_" + sum[:32]
	if ordinal > 0 {
		id = fmt.Sprintf("%s_%d", id, ordinal)
	}
	return id, nil
}

// firstTokenOffset finds the anchor token of a quote. It is shared by
// every stage, so its error is a plain detail: the calling stage wraps it
// with its own stage error.
func firstTokenOffset(quote string) (string, int, error) {
	toks, err := tokensOf(quote)
	if err != nil || len(toks) == 0 {
		return "", -1, errors.New("quote anchor token")
	}
	return toks[0].text, toks[0].offset, nil
}

// beatsErr attributes a beats-stage validation failure to its stage.
func beatsErr(format string, args ...any) error {
	return stageFieldErr(BeatsStageName, format, args...)
}

// parseDetailCandidate validates a raw or rebased candidate against
// the caller's registry and the document inside the limit and range.
// maxItems bounds accepted beats (0 = MaxDetailBeats); items past it are
// cut with their events and links. It is pure and runs identically on
// maker, cache-hit and recovery paths. Error messages name positions and
// local keys only.
func parseDetailCandidate(analysisID string, reg detailRegistry, doc *ingest.Document, through, lo, hi, maxItems int, raw []byte) (parsedDetail, candDetail, evidence.Counts, error) {
	var empty parsedDetail
	var emptyCand candDetail
	var counts evidence.Counts
	if doc == nil || strings.TrimSpace(analysisID) == "" || through < 1 || through > len(doc.Chapters) ||
		lo < 1 || hi < lo || hi > through {
		return empty, emptyCand, counts, beatsErr("document, limit or range")
	}
	if maxItems <= 0 || maxItems > MaxDetailBeats {
		maxItems = MaxDetailBeats
	}
	var cand candDetail
	if err := jsonv2.Unmarshal(raw, &cand, jsonv2.RejectUnknownMembers(true)); err != nil {
		return empty, emptyCand, counts, beatsErr("malformed detail candidate")
	}
	if cand.Beats == nil || cand.Events == nil || cand.ThreadLinks == nil || cand.ThreadUpdates == nil {
		return empty, emptyCand, counts, beatsErr("missing detail arrays")
	}
	// Items past a cap are cut off rather than failing the whole
	// answer. Events, links and updates that name a cut beat are
	// dropped below like those naming a beat whose quote failed.
	overflowBeats := make(map[string]bool)
	if len(cand.Beats) > maxItems {
		for _, b := range cand.Beats[maxItems:] {
			overflowBeats[b.Key] = true
		}
		cand.Beats = cand.Beats[:maxItems]
	}
	if len(cand.Events) > MaxDetailEvents {
		cand.Events = cand.Events[:MaxDetailEvents]
	}
	if len(cand.ThreadLinks) > MaxThreadLinks {
		cand.ThreadLinks = cand.ThreadLinks[:MaxThreadLinks]
	}
	if len(cand.ThreadUpdates) > MaxThreadUpdates {
		cand.ThreadUpdates = cand.ThreadUpdates[:MaxThreadUpdates]
	}
	// A candidate contributing no beats, events or thread updates
	// records nothing. When no detail has been recorded at this
	// limit yet it must fail here — pre-commit, as an output error
	// leaving the stage failed/retryable — instead of committing a
	// projection that materialization (UpsertDetail) then rejects,
	// which would poison the snapshot with a committed-but-empty
	// stage. Thread links alone do not rescue the candidate: they
	// attach beats this stage did not produce. When detail already
	// exists at this limit an empty increment is legitimate (the
	// requested range/parent simply added nothing) and the caller
	// merges it as a no-op recording.
	if len(cand.Beats) == 0 && len(cand.Events) == 0 && len(cand.ThreadUpdates) == 0 &&
		len(reg.existing) == 0 && len(reg.existingEvents) == 0 {
		return empty, emptyCand, counts, beatsErr("detail candidate adds no beats, events or thread updates")
	}

	resolve := func(quote string, chapter int, before, after string) (*evidence.Passage, bool, error) {
		if chapter < 0 || chapter > through {
			counts.Rejected++
			return nil, false, beatsErr("chapter hint out of range")
		}
		res, err := evidence.Resolve(doc, through, evidence.Candidate{
			Quote: quote, Chapter: chapter, Before: before, After: after,
		})
		if err != nil {
			counts.Rejected++
			return nil, false, beatsErr("evidence resolution failed")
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
			return nil, true, nil
		}
		if res.Passage.Chapter < lo || res.Passage.Chapter > hi {
			return nil, false, beatsErr("quote outside the requested range")
		}
		return res.Passage, false, nil
	}

	// One faulty item costs only that item: a beat with bad fields is
	// dropped (with anything that names it), and a reference to a
	// character or thread the registry does not know is left out of
	// the beat. Nothing enters without its quote resolving in the book.
	allBeatKeys := make(map[string]bool, len(cand.Beats)+len(overflowBeats))
	droppedBeats := make(map[string]bool)
	for k := range overflowBeats {
		allBeatKeys[k] = true
		droppedBeats[k] = true
	}
	beatKeys := make(map[string]int, len(cand.Beats))
	var beats []parsedBeat
	var keptBeats []candDetailBeat
	for i := range cand.Beats {
		b := &cand.Beats[i]
		if !validKey(b.Key) || allBeatKeys[b.Key] {
			continue
		}
		allBeatKeys[b.Key] = true
		title := strings.TrimSpace(b.Title)
		if title == "" || len(b.Title) > maxNameBytes || !beatKinds[b.Kind] || !detailImportances[b.Importance] ||
			len(b.Quote) > maxQuoteBytes || len(b.Before) > maxAnchorBytes || len(b.After) > maxAnchorBytes ||
			b.RevealChapter < 0 || b.RevealChapter > through ||
			b.ChronologyChapter < 0 || b.ChronologyChapter > hi {
			droppedBeats[b.Key] = true
			continue
		}
		b.Title = title
		seenChars := make(map[string]bool, len(b.CharacterRefs))
		var resolvedChars []regChar
		var resolvedCharIDs []string
		cleanChars := []string{}
		for _, ref := range b.CharacterRefs {
			ref = cleanRef(ref)
			idx, ok := reg.charByRef[ref]
			if !ok || seenChars[ref] {
				continue
			}
			seenChars[ref] = true
			cleanChars = append(cleanChars, ref)
			resolvedChars = append(resolvedChars, reg.chars[idx])
			resolvedCharIDs = append(resolvedCharIDs, reg.chars[idx].ID)
		}
		b.CharacterRefs = cleanChars
		seenThreads := make(map[string]bool, len(b.ThreadRefs))
		var resolvedThreads []regThread
		var resolvedThreadIDs []string
		cleanThreads := []string{}
		for _, ref := range b.ThreadRefs {
			ref = cleanRef(ref)
			idx, ok := reg.threadByRef[ref]
			if !ok || seenThreads[ref] {
				continue
			}
			seenThreads[ref] = true
			cleanThreads = append(cleanThreads, ref)
			resolvedThreads = append(resolvedThreads, reg.threads[idx])
			resolvedThreadIDs = append(resolvedThreadIDs, reg.threads[idx].ID)
		}
		b.ThreadRefs = cleanThreads
		if resolvedCharIDs == nil {
			resolvedCharIDs = []string{}
		}
		if resolvedThreadIDs == nil {
			resolvedThreadIDs = []string{}
		}
		passage, quote, before, after, drop, err := resolveDetailQuote(resolve, b.Quote, b.Chapter, b.Before, b.After)
		if err != nil || drop {
			droppedBeats[b.Key] = true
			continue
		}
		// A repaired quote is the verified one: publish it and drop the
		// anchors that carried the unverified original.
		b.Quote, b.Before, b.After = quote, before, after
		reveal := b.RevealChapter
		if reveal == 0 {
			reveal = passage.Chapter
		}
		// A beat cannot be revealed before the passage that shows
		// it: the reveal moves to the evidence's chapter.
		if reveal < passage.Chapter {
			reveal = passage.Chapter
			b.RevealChapter = reveal
		}
		if reveal > hi {
			droppedBeats[b.Key] = true
			continue
		}
		pb := parsedBeat{
			cand: *b, passage: passage, reveal: reveal,
			chars: resolvedChars, charIDs: resolvedCharIDs,
			threads: resolvedThreads, threadIDs: resolvedThreadIDs,
		}
		beatKeys[b.Key] = len(beats)
		beats = append(beats, pb)
		keptBeats = append(keptBeats, *b)
	}

	var events []parsedEvent
	var keptEvents []candDetailEvent
	eventBeats := make(map[string]bool, len(cand.Events))
	eventKeys := make(map[string]bool, len(cand.Events))
	for i := range cand.Events {
		e := &cand.Events[i]
		if !validKey(e.Key) || eventKeys[e.Key] {
			continue
		}
		eventKeys[e.Key] = true
		title := strings.TrimSpace(e.Title)
		if title == "" || len(e.Title) > maxNameBytes || len(e.Quote) > maxQuoteBytes ||
			len(e.Before) > maxAnchorBytes || len(e.After) > maxAnchorBytes {
			continue
		}
		e.Title = title
		// An event naming no known beat, or a beat that already has
		// its event, is dropped on its own.
		if !allBeatKeys[e.BeatKey] || eventBeats[e.BeatKey] {
			continue
		}
		if droppedBeats[e.BeatKey] {
			continue
		}
		passage, quote, before, after, drop, err := resolveDetailQuote(resolve, e.Quote, e.Chapter, e.Before, e.After)
		if err != nil || drop {
			continue
		}
		e.Quote, e.Before, e.After = quote, before, after
		// The beat's one event slot is taken only by an event that
		// passed every check, so a faulty first event does not
		// crowd out a valid second one.
		eventBeats[e.BeatKey] = true
		events = append(events, parsedEvent{cand: *e, passage: passage})
		keptEvents = append(keptEvents, *e)
	}

	// IDs for beats, then events (events need their beat's minted ID).
	seedCounts := make(map[string]int)
	nextID := func(id string) string {
		ord := seedCounts[id]
		seedCounts[id]++
		if ord == 0 {
			return id
		}
		return fmt.Sprintf("%s_%d", id, ord)
	}
	existingByID := make(map[string]store.StoredDetailBeat, len(reg.existing))
	for _, eb := range reg.existing {
		existingByID[eb.ID] = eb
	}
	parentSource, parentID := "", ""
	if reg.parent != nil {
		parentSource, parentID = reg.parent.Source, reg.parent.ID
	}
	// A beat's effective thread set is its thread_refs plus any
	// explicit thread_links naming it; stored beats derive ThreadIDs
	// from their links, so the identical-replay comparison must use
	// the same union.
	extraThreads := make(map[string][]string)
	for _, l := range cand.ThreadLinks {
		beatRef, threadRef := cleanRef(l.BeatRef), cleanRef(l.ThreadRef)
		if _, isNew := beatKeys[beatRef]; isNew {
			if idx, ok := reg.threadByRef[threadRef]; ok {
				extraThreads[beatRef] = append(extraThreads[beatRef], reg.threads[idx].ID)
			}
		}
	}
	for i := range beats {
		pb := &beats[i]
		token, off, err := firstTokenOffset(pb.cand.Quote)
		if err != nil {
			return empty, emptyCand, counts, beatsErr("detail beat %q: %v", pb.cand.Key, err)
		}
		base, err := detailBeatID(analysisID, token, pb.passage, off, 0)
		if err != nil {
			return empty, emptyCand, counts, fmt.Errorf("detail beat %q: %w", pb.cand.Key, err)
		}
		pb.id = nextID(base)
		if parentID != "" && pb.id == parentID {
			return empty, emptyCand, counts, beatsErr("detail beat %q is its own parent", pb.cand.Key)
		}
		if _, clash := reg.overviewByID[pb.id]; clash {
			return empty, emptyCand, counts, beatsErr("detail beat %q collides with a published beat", pb.cand.Key)
		}
		if ex, ok := existingByID[pb.id]; ok {
			wantThreads := append([]string{}, pb.threadIDs...)
			for _, tid := range extraThreads[pb.cand.Key] {
				found := false
				for _, have := range wantThreads {
					if have == tid {
						found = true
						break
					}
				}
				if !found {
					wantThreads = append(wantThreads, tid)
				}
			}
			identical := ex.LocalKey == pb.cand.Key && ex.Ordinal == i && ex.Title == pb.cand.Title &&
				ex.Kind == pb.cand.Kind && ex.Importance == pb.cand.Importance &&
				ex.Chapter == pb.passage.Chapter && ex.RevealChapter == pb.reveal &&
				ex.ChronologyChapter == pb.cand.ChronologyChapter &&
				ex.ParentSource == parentSource && ex.ParentID == parentID &&
				ex.Passage != nil && anchorOf(ex.Passage) == anchorOf(pb.passage) &&
				equalStringsForDetail(ex.CharacterIDs, pb.charIDs) &&
				equalStringSetForDetail(ex.ThreadIDs, wantThreads)
			if !identical {
				return empty, emptyCand, counts, beatsErr("detail beat %q collides with a differently recorded beat", pb.cand.Key)
			}
		}
	}
	existingEventByID := make(map[string]store.StoredDetailEvent, len(reg.existingEvents))
	for _, ee := range reg.existingEvents {
		existingEventByID[ee.ID] = ee
	}
	for i := range events {
		pe := &events[i]
		pe.beatID = beats[beatKeys[pe.cand.BeatKey]].id
		token, off, err := firstTokenOffset(pe.cand.Quote)
		if err != nil {
			return empty, emptyCand, counts, beatsErr("detail event %q: %v", pe.cand.Key, err)
		}
		base, err := detailEventID(analysisID, token, pe.passage, off, 0)
		if err != nil {
			return empty, emptyCand, counts, fmt.Errorf("detail event %q: %w", pe.cand.Key, err)
		}
		pe.id = nextID(base)
		if ex, ok := existingEventByID[pe.id]; ok {
			identical := ex.LocalKey == pe.cand.Key && ex.BeatID == pe.beatID && ex.Ordinal == i &&
				ex.Title == pe.cand.Title && ex.Chapter == pe.passage.Chapter &&
				ex.Passage != nil && anchorOf(ex.Passage) == anchorOf(pe.passage)
			if !identical {
				return empty, emptyCand, counts, beatsErr("detail event %q collides with a differently recorded event", pe.cand.Key)
			}
		}
	}

	// Thread membership: each beat's own thread refs, plus explicit
	// links to new beats or existing overview beats. Deduplicated by
	// (thread, beat); telling order is derived by Go at read/record
	// time from passage positions, never from candidate order.
	var links []parsedLink
	linkSeen := make(map[string]bool)
	addLink := func(l parsedLink) {
		k := l.thread.Ref + "\x00" + l.beatSource + "\x00" + l.beatID + "\x00" + l.beatLocal
		if linkSeen[k] {
			return
		}
		linkSeen[k] = true
		links = append(links, l)
	}
	for i := range beats {
		pb := &beats[i]
		for _, th := range pb.threads {
			addLink(parsedLink{
				thread: th, beatSource: store.BeatSourceDetail, beatID: pb.id,
				beatLocal: pb.cand.Key, chapter: pb.passage.Chapter, normStart: pb.passage.Normalized.Start,
			})
		}
	}
	var keptLinks []candThreadLink
	for i := range cand.ThreadLinks {
		l := &cand.ThreadLinks[i]
		l.ThreadRef, l.BeatRef = cleanRef(l.ThreadRef), cleanRef(l.BeatRef)
		thIdx, ok := reg.threadByRef[l.ThreadRef]
		if !ok {
			continue
		}
		th := reg.threads[thIdx]
		if droppedBeats[l.BeatRef] {
			continue
		}
		if beatIdx, isNew := beatKeys[l.BeatRef]; isNew {
			pb := &beats[beatIdx]
			addLink(parsedLink{
				thread: th, beatSource: store.BeatSourceDetail, beatID: pb.id,
				beatLocal: pb.cand.Key, chapter: pb.passage.Chapter, normStart: pb.passage.Normalized.Start,
			})
		} else if obIdx, isExisting := reg.overviewByRef[l.BeatRef]; isExisting {
			ob := reg.overview[obIdx]
			addLink(parsedLink{
				thread: th, beatSource: store.BeatSourceOverview, beatID: ob.ID,
				beatRef: ob.Ref, beatTitle: ob.Title,
				chapter: ob.Chapter, normStart: ob.Anchor.NormalizedStart,
			})
		} else {
			continue
		}
		keptLinks = append(keptLinks, *l)
	}
	if len(links) > MaxThreadLinks {
		return empty, emptyCand, counts, beatsErr("thread membership out of bounds")
	}

	var updates []parsedUpdate
	var keptUpdates []candThreadUpdate
	updateThreads := make(map[string]bool, len(cand.ThreadUpdates))
	for i := range cand.ThreadUpdates {
		u := &cand.ThreadUpdates[i]
		u.ThreadRef = cleanRef(u.ThreadRef)
		thIdx, ok := reg.threadByRef[u.ThreadRef]
		if !ok || updateThreads[u.ThreadRef] {
			continue
		}
		th := reg.threads[thIdx]
		if u.Status != store.ThreadOpen && u.Status != store.ThreadResolved {
			continue
		}
		// Every chapter hint is bounded unconditionally, including an
		// evidence-free open update (a 999 hint must not slip through
		// just because no quote forced resolution).
		if len(u.Quote) > maxQuoteBytes || len(u.Before) > maxAnchorBytes || len(u.After) > maxAnchorBytes ||
			u.Chapter < 0 || u.Chapter > through ||
			u.ResolvedChapter < 0 || u.ResolvedChapter > through {
			continue
		}
		if u.Status != store.ThreadResolved && u.ResolvedChapter != 0 {
			continue
		}
		var passage *evidence.Passage
		if u.Status == store.ThreadResolved || strings.TrimSpace(u.Quote) != "" ||
			len(detailAnchorRepairs(u.Quote, u.Before, u.After)) > 0 {
			p, quote, before, after, drop, err := resolveDetailQuote(resolve, u.Quote, u.Chapter, u.Before, u.After)
			if err != nil || drop {
				continue
			}
			u.Quote, u.Before, u.After = quote, before, after
			passage = p
		}
		// The candidate is copied after any repair, so the recorded
		// evidence is the verified text, never the ':'-prefixed original.
		pu := parsedUpdate{cand: *u, thread: th, passage: passage}
		if u.Status == store.ThreadResolved {
			rc := u.ResolvedChapter
			if rc == 0 {
				rc = passage.Chapter
			}
			// An unrevealed resolution cannot enter the projection:
			// the reveal must lie within the limit and the range,
			// after its evidence, and after the thread opened.
			if rc > through || rc > hi || rc < passage.Chapter || rc < th.Chapter {
				continue
			}
			pu.resolvedChapter = rc
		}
		// The thread's one update slot is taken only by an update
		// that passed every check.
		updateThreads[u.ThreadRef] = true
		updates = append(updates, pu)
		keptUpdates = append(keptUpdates, *u)
	}
	if len(beats) == 0 && len(events) == 0 && len(updates) == 0 &&
		len(reg.existing) == 0 && len(reg.existingEvents) == 0 {
		return empty, emptyCand, counts, beatsErr("detail candidate adds no beats, events or thread updates")
	}
	if keptBeats == nil {
		keptBeats = []candDetailBeat{}
	}
	if keptEvents == nil {
		keptEvents = []candDetailEvent{}
	}
	if keptUpdates == nil {
		keptUpdates = []candThreadUpdate{}
	}
	if keptLinks == nil {
		keptLinks = []candThreadLink{}
	}
	cand.Beats = keptBeats
	cand.Events = keptEvents
	cand.ThreadLinks = keptLinks
	cand.ThreadUpdates = keptUpdates

	// Cycle check over the combined hierarchy: existing detail edges
	// plus this stage's Go-stamped parent edges. New beats are minted
	// here, so a cycle can only arise through an ID collision with an
	// ancestor, which identical-replay handling above already admits
	// only with the same parent; the check is defense in depth.
	if reg.parent != nil && len(beats) > 0 {
		edges := make(map[string][2]string)
		for _, eb := range reg.existing {
			if eb.ParentID != "" {
				edges[store.BeatSourceDetail+":"+eb.ID] = [2]string{eb.ParentSource, eb.ParentID}
			}
		}
		for i := range beats {
			edges[store.BeatSourceDetail+":"+beats[i].id] = [2]string{reg.parent.Source, reg.parent.ID}
		}
		if detailHasCycle(edges) {
			return empty, emptyCand, counts, beatsErr("detail hierarchy contains a cycle")
		}
	}

	if beats == nil {
		beats = []parsedBeat{}
	}
	if events == nil {
		events = []parsedEvent{}
	}
	if links == nil {
		links = []parsedLink{}
	}
	if updates == nil {
		updates = []parsedUpdate{}
	}
	out := parsedDetail{beats: beats, events: events, links: links, updates: updates, parent: reg.parent, lo: lo, hi: hi}
	return out, cand, counts, nil
}

func equalStringsForDetail(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalStringSetForDetail(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]int, len(a))
	for _, v := range a {
		set[v]++
	}
	for _, v := range b {
		set[v]--
		if set[v] < 0 {
			return false
		}
	}
	return true
}

func detailHasCycle(parent map[string][2]string) bool {
	const (
		white = 0
		grey  = 1
		black = 2
	)
	state := make(map[string]int)
	var visit func(n string) bool
	visit = func(n string) bool {
		switch state[n] {
		case grey:
			return true
		case black:
			return false
		}
		state[n] = grey
		if p, ok := parent[n]; ok && visit(p[0]+":"+p[1]) {
			return true
		}
		state[n] = black
		return false
	}
	for child := range parent {
		if visit(child) {
			return true
		}
	}
	return false
}

// --- Published projection ---

type PublishedParentRef struct {
	Source        string `json:"source"`
	ID            string `json:"id"`
	Title         string `json:"title"`
	Kind          string `json:"kind"`
	Importance    string `json:"importance"`
	Chapter       int    `json:"chapter"`
	RevealChapter int    `json:"reveal_chapter"`
	Key           string `json:"content_key"`
}

type PublishedParticipantRef struct {
	Ref          string `json:"ref"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	FirstChapter int    `json:"first_chapter"`
}

type PublishedThreadRef struct {
	Ref     string `json:"ref"`
	ID      string `json:"id"`
	Title   string `json:"title"`
	Chapter int    `json:"chapter"`
}

type PublishedDetailBeat struct {
	ID                string                    `json:"id"`
	LocalKey          string                    `json:"local_key"`
	Title             string                    `json:"title"`
	Kind              string                    `json:"kind"`
	Importance        string                    `json:"importance"`
	Chapter           int                       `json:"chapter"`
	ChapterHint       int                       `json:"chapter_hint"`
	RevealChapter     int                       `json:"reveal_chapter"`
	ChronologyChapter int                       `json:"chronology_chapter"`
	CharacterIDs      []string                  `json:"character_ids"`
	Participants      []PublishedParticipantRef `json:"participants"`
	ThreadIDs         []string                  `json:"thread_ids"`
	ThreadRefs        []PublishedThreadRef      `json:"thread_refs"`
	Quote             string                    `json:"quote"`
	Before            string                    `json:"before"`
	After             string                    `json:"after"`
	Anchor            EvidenceAnchor            `json:"anchor"`
}

type PublishedDetailEvent struct {
	ID           string         `json:"id"`
	LocalKey     string         `json:"local_key"`
	BeatID       string         `json:"beat_id"`
	BeatLocalKey string         `json:"beat_local_key"`
	Title        string         `json:"title"`
	Chapter      int            `json:"chapter"`
	ChapterHint  int            `json:"chapter_hint"`
	Quote        string         `json:"quote"`
	Before       string         `json:"before"`
	After        string         `json:"after"`
	Anchor       EvidenceAnchor `json:"anchor"`
}

type PublishedThreadLink struct {
	ThreadID      string `json:"thread_id"`
	ThreadRef     string `json:"thread_ref"`
	ThreadTitle   string `json:"thread_title"`
	ThreadChapter int    `json:"thread_chapter"`
	BeatSource    string `json:"beat_source"`
	BeatID        string `json:"beat_id"`
	BeatLocalKey  string `json:"beat_local_key"`
	BeatRef       string `json:"beat_ref"`
	BeatTitle     string `json:"beat_title"`
	BeatChapter   int    `json:"beat_chapter"`
}

type PublishedThreadUpdate struct {
	ThreadID        string         `json:"thread_id"`
	ThreadRef       string         `json:"thread_ref"`
	ThreadTitle     string         `json:"thread_title"`
	ThreadChapter   int            `json:"thread_chapter"`
	Status          string         `json:"status"`
	ResolvedChapter int            `json:"resolved_chapter"`
	ChapterHint     int            `json:"chapter_hint"`
	Quote           string         `json:"quote"`
	Before          string         `json:"before"`
	After           string         `json:"after"`
	Anchor          EvidenceAnchor `json:"anchor"`
}

// PublishedDetail is the projection committed by analysis.Stages for
// the beats stage. Through is the effective limit (0 whole work).
type PublishedDetail struct {
	Through       int                     `json:"through_chapter"`
	Parent        *PublishedParentRef     `json:"parent,omitempty"`
	Beats         []PublishedDetailBeat   `json:"beats"`
	Events        []PublishedDetailEvent  `json:"events"`
	ThreadLinks   []PublishedThreadLink   `json:"thread_links"`
	ThreadUpdates []PublishedThreadUpdate `json:"thread_updates"`
}

func buildPublishedDetail(parsed parsedDetail, cand candDetail, effectiveThrough int) PublishedDetail {
	pub := PublishedDetail{
		Beats:         []PublishedDetailBeat{},
		Events:        []PublishedDetailEvent{},
		ThreadLinks:   []PublishedThreadLink{},
		ThreadUpdates: []PublishedThreadUpdate{},
		Through:       effectiveThrough,
	}
	if parsed.parent != nil {
		p := parsed.parent
		pub.Parent = &PublishedParentRef{
			Source: p.Source, ID: p.ID, Title: p.Title, Kind: p.Kind, Importance: p.Importance,
			Chapter: p.Chapter, RevealChapter: p.RevealChapter, Key: parentContentKey(*p),
		}
	}
	for i, pb := range parsed.beats {
		cc := cand.Beats[i]
		pbPub := PublishedDetailBeat{
			ID: pb.id, LocalKey: pb.cand.Key, Title: pb.cand.Title, Kind: pb.cand.Kind,
			Importance: pb.cand.Importance, Chapter: pb.passage.Chapter, ChapterHint: cc.Chapter,
			RevealChapter: pb.reveal, ChronologyChapter: pb.cand.ChronologyChapter,
			CharacterIDs: pb.charIDs, Participants: []PublishedParticipantRef{},
			ThreadIDs: pb.threadIDs, ThreadRefs: []PublishedThreadRef{},
			Quote: cc.Quote, Before: cc.Before, After: cc.After, Anchor: anchorOf(pb.passage),
		}
		for _, c := range pb.chars {
			pbPub.Participants = append(pbPub.Participants, PublishedParticipantRef{
				Ref: c.Ref, ID: c.ID, Name: c.Name, FirstChapter: c.FirstChapter,
			})
		}
		for _, t := range pb.threads {
			pbPub.ThreadRefs = append(pbPub.ThreadRefs, PublishedThreadRef{
				Ref: t.Ref, ID: t.ID, Title: t.Title, Chapter: t.Chapter,
			})
		}
		pub.Beats = append(pub.Beats, pbPub)
	}
	for i, pe := range parsed.events {
		cc := cand.Events[i]
		pub.Events = append(pub.Events, PublishedDetailEvent{
			ID: pe.id, LocalKey: pe.cand.Key, BeatID: pe.beatID, BeatLocalKey: pe.cand.BeatKey,
			Title: pe.cand.Title, Chapter: pe.passage.Chapter, ChapterHint: cc.Chapter,
			Quote: cc.Quote, Before: cc.Before, After: cc.After, Anchor: anchorOf(pe.passage),
		})
	}
	for _, l := range parsed.links {
		pl := PublishedThreadLink{
			ThreadID: l.thread.ID, ThreadRef: l.thread.Ref, ThreadTitle: l.thread.Title,
			ThreadChapter: l.thread.Chapter, BeatSource: l.beatSource, BeatID: l.beatID,
			BeatLocalKey: l.beatLocal, BeatRef: l.beatRef, BeatTitle: l.beatTitle, BeatChapter: l.chapter,
		}
		if l.beatSource == store.BeatSourceDetail {
			for i := range parsed.beats {
				if parsed.beats[i].id == l.beatID {
					pl.BeatTitle = parsed.beats[i].cand.Title
					break
				}
			}
		}
		pub.ThreadLinks = append(pub.ThreadLinks, pl)
	}
	for _, u := range parsed.updates {
		pu := PublishedThreadUpdate{
			ThreadID: u.thread.ID, ThreadRef: u.thread.Ref, ThreadTitle: u.thread.Title,
			ThreadChapter: u.thread.Chapter, Status: u.cand.Status, ResolvedChapter: u.resolvedChapter,
			ChapterHint: u.cand.Chapter, Quote: u.cand.Quote, Before: u.cand.Before, After: u.cand.After,
		}
		if u.passage != nil {
			pu.Anchor = anchorOf(u.passage)
		}
		pub.ThreadUpdates = append(pub.ThreadUpdates, pu)
	}
	return pub
}

// publishedDetailToCandidateRaw converts published bytes back to a
// candidate through the maker registry references stored in the
// projection, without caller-specific checks. This is the strict
// direction's first half (see parsePublishedDetail).
func publishedDetailToCandidateRaw(pub PublishedDetail) (candDetail, error) {
	var empty candDetail
	if pub.Beats == nil || pub.Events == nil || pub.ThreadLinks == nil || pub.ThreadUpdates == nil {
		return empty, beatsErr("published detail shape")
	}
	cand := candDetail{
		Beats:         make([]candDetailBeat, 0, len(pub.Beats)),
		Events:        make([]candDetailEvent, 0, len(pub.Events)),
		ThreadLinks:   make([]candThreadLink, 0, len(pub.ThreadLinks)),
		ThreadUpdates: make([]candThreadUpdate, 0, len(pub.ThreadUpdates)),
	}
	for _, b := range pub.Beats {
		if b.ID == "" || b.CharacterIDs == nil || b.Participants == nil || b.ThreadIDs == nil || b.ThreadRefs == nil {
			return empty, beatsErr("published detail beat shape")
		}
		cb := candDetailBeat{
			Key: b.LocalKey, Title: b.Title, Kind: b.Kind, Importance: b.Importance,
			Chapter: b.ChapterHint, RevealChapter: b.RevealChapter, ChronologyChapter: b.ChronologyChapter,
			CharacterRefs: []string{}, ThreadRefs: []string{},
			Quote: b.Quote, Before: b.Before, After: b.After,
		}
		for _, p := range b.Participants {
			cb.CharacterRefs = append(cb.CharacterRefs, p.Ref)
		}
		for _, t := range b.ThreadRefs {
			cb.ThreadRefs = append(cb.ThreadRefs, t.Ref)
		}
		cand.Beats = append(cand.Beats, cb)
	}
	for _, e := range pub.Events {
		if e.ID == "" {
			return empty, beatsErr("published detail event shape")
		}
		cand.Events = append(cand.Events, candDetailEvent{
			Key: e.LocalKey, BeatKey: e.BeatLocalKey, Title: e.Title,
			Quote: e.Quote, Chapter: e.ChapterHint, Before: e.Before, After: e.After,
		})
	}
	for _, l := range pub.ThreadLinks {
		if l.BeatSource == "" || l.BeatID == "" {
			return empty, beatsErr("published thread link shape")
		}
		// Links already implied by a beat's own thread refs are
		// re-derived by the parser; including every published link
		// here is still correct because the parser deduplicates.
		beatRef := l.BeatLocalKey
		if l.BeatSource == store.BeatSourceOverview {
			beatRef = l.BeatRef
		}
		cand.ThreadLinks = append(cand.ThreadLinks, candThreadLink{ThreadRef: l.ThreadRef, BeatRef: beatRef})
	}
	for _, u := range pub.ThreadUpdates {
		if u.ThreadID == "" {
			return empty, beatsErr("published thread update shape")
		}
		cand.ThreadUpdates = append(cand.ThreadUpdates, candThreadUpdate{
			ThreadRef: u.ThreadRef, Status: u.Status, ResolvedChapter: u.ResolvedChapter,
			Quote: u.Quote, Chapter: u.ChapterHint, Before: u.Before, After: u.After,
		})
	}
	return cand, nil
}

// publishedDetailToCandidate is the lenient Transform direction: it
// maps a maker's published refs onto THIS caller's registry by
// content only — stored reference plus name/title, falling back to a
// unique name/title+chapter match. Salted IDs are never used as a
// lookup key: an invented name carrying a real ID must not rebase.
// Strict ID/anchor checking lives in parsePublishedDetail.
func publishedDetailToCandidate(pub PublishedDetail, reg detailRegistry) (candDetail, error) {
	cand, err := publishedDetailToCandidateRaw(pub)
	if err != nil {
		return cand, err
	}
	mapChar := func(p PublishedParticipantRef) (string, error) {
		if idx, ok := reg.charByRef[p.Ref]; ok && reg.chars[idx].Name == p.Name {
			return p.Ref, nil
		}
		var match string
		count := 0
		for _, c := range reg.chars {
			if c.Name == p.Name && c.FirstChapter == p.FirstChapter {
				match = c.Ref
				count++
			}
		}
		if count == 1 {
			return match, nil
		}
		return "", beatsErr("published participant %q cannot be rebased", p.Ref)
	}
	mapThread := func(ref, title string, chapter int) (string, error) {
		if idx, ok := reg.threadByRef[ref]; ok && reg.threads[idx].Title == title {
			return ref, nil
		}
		var match string
		count := 0
		for _, t := range reg.threads {
			if t.Title == title && t.Chapter == chapter {
				match = t.Ref
				count++
			}
		}
		if count == 1 {
			return match, nil
		}
		// No salted-ID fallback: content match only (see above).
		return "", beatsErr("published thread %q cannot be rebased", ref)
	}
	for i, b := range pub.Beats {
		if len(b.Participants) != len(cand.Beats[i].CharacterRefs) {
			return candDetail{}, beatsErr("published participant shape")
		}
		for j, p := range b.Participants {
			ref, err := mapChar(p)
			if err != nil {
				return candDetail{}, err
			}
			cand.Beats[i].CharacterRefs[j] = ref
		}
		for j, t := range b.ThreadRefs {
			ref, err := mapThread(t.Ref, t.Title, t.Chapter)
			if err != nil {
				return candDetail{}, err
			}
			cand.Beats[i].ThreadRefs[j] = ref
		}
	}
	for i, l := range pub.ThreadLinks {
		ref, err := mapThread(l.ThreadRef, l.ThreadTitle, l.ThreadChapter)
		if err != nil {
			return candDetail{}, err
		}
		cand.ThreadLinks[i].ThreadRef = ref
		if l.BeatSource == store.BeatSourceOverview {
			mapped, ok := "", false
			if idx, hit := reg.overviewByRef[l.BeatRef]; hit && reg.overview[idx].Title == l.BeatTitle {
				mapped, ok = l.BeatRef, true
			} else {
				count := 0
				for _, ob := range reg.overview {
					if ob.Title == l.BeatTitle && ob.Chapter == l.BeatChapter {
						mapped = ob.Ref
						count++
					}
				}
				ok = count == 1
			}
			if !ok {
				return candDetail{}, beatsErr("published thread link beat cannot be rebased")
			}
			cand.ThreadLinks[i].BeatRef = mapped
		}
	}
	for i, u := range pub.ThreadUpdates {
		ref, err := mapThread(u.ThreadRef, u.ThreadTitle, u.ThreadChapter)
		if err != nil {
			return candDetail{}, err
		}
		cand.ThreadUpdates[i].ThreadRef = ref
	}
	return cand, nil
}

// parsePublishedDetail strictly validates committed detail bytes for
// this caller: through and parent must match, the candidate rebuilt
// through stored refs must re-validate end to end, and every
// published ID, anchor and resolved reference must match the values
// re-derived for this analysis.
func parsePublishedDetail(analysisID string, reg detailRegistry, doc *ingest.Document, through, effectiveThrough, lo, hi int, raw []byte) (parsedDetail, candDetail, evidence.Counts, error) {
	var empty parsedDetail
	var emptyCand candDetail
	var counts evidence.Counts
	var pub PublishedDetail
	if err := jsonv2.Unmarshal(raw, &pub, jsonv2.RejectUnknownMembers(true)); err != nil {
		return empty, emptyCand, counts, beatsErr("malformed published detail")
	}
	if pub.Through != effectiveThrough {
		return empty, emptyCand, counts, beatsErr("published detail through does not match caller effective through")
	}
	if reg.parent == nil {
		if pub.Parent != nil {
			return empty, emptyCand, counts, beatsErr("published detail parent does not match caller")
		}
	} else if pub.Parent == nil || pub.Parent.ID != reg.parent.ID || pub.Parent.Source != reg.parent.Source ||
		pub.Parent.Title != reg.parent.Title || pub.Parent.Kind != reg.parent.Kind ||
		pub.Parent.Importance != reg.parent.Importance || pub.Parent.Chapter != reg.parent.Chapter ||
		pub.Parent.RevealChapter != reg.parent.RevealChapter ||
		pub.Parent.Key != parentContentKey(*reg.parent) {
		return empty, emptyCand, counts, beatsErr("published detail parent does not match caller")
	}
	// Overview thread links need their registry refs (beatN) for the
	// strict rebuild; fill any missing ref from this caller's
	// registry (current bytes always carry it).
	for i := range pub.ThreadLinks {
		if pub.ThreadLinks[i].BeatSource == store.BeatSourceOverview && pub.ThreadLinks[i].BeatRef == "" {
			if idx, ok := reg.overviewByID[pub.ThreadLinks[i].BeatID]; ok {
				pub.ThreadLinks[i].BeatRef = reg.overview[idx].Ref
				pub.ThreadLinks[i].BeatTitle = reg.overview[idx].Title
				pub.ThreadLinks[i].BeatChapter = reg.overview[idx].Chapter
			}
		}
	}
	conv, err := publishedDetailToCandidateRaw(pub)
	if err != nil {
		return empty, emptyCand, counts, err
	}
	rawCand, err := json.Marshal(conv)
	if err != nil {
		return empty, emptyCand, counts, beatsErr("candidate rebuild")
	}
	parsed, cand2, counts2, err := parseDetailCandidate(analysisID, reg, doc, through, lo, hi, 0, rawCand)
	if err != nil {
		return empty, emptyCand, counts2, err
	}
	counts = counts2
	if len(parsed.beats) != len(pub.Beats) || len(parsed.events) != len(pub.Events) ||
		len(parsed.updates) != len(pub.ThreadUpdates) {
		return empty, emptyCand, counts, beatsErr("published detail size mismatch")
	}
	for i, pbPub := range pub.Beats {
		pb := parsed.beats[i]
		if pb.id != pbPub.ID || pb.passage.Chapter != pbPub.Chapter || pb.reveal != pbPub.RevealChapter ||
			pb.cand.ChronologyChapter != pbPub.ChronologyChapter ||
			anchorOf(pb.passage) != pbPub.Anchor ||
			!equalStringsForDetail(pb.charIDs, pbPub.CharacterIDs) ||
			!equalStringsForDetail(pb.threadIDs, pbPub.ThreadIDs) ||
			len(pb.chars) != len(pbPub.Participants) || len(pb.threads) != len(pbPub.ThreadRefs) {
			return empty, emptyCand, counts, beatsErr("published detail beat id, anchor or refs mismatch")
		}
		for j, p := range pbPub.Participants {
			c := pb.chars[j]
			if p.Ref != c.Ref || p.ID != c.ID || p.Name != c.Name || p.FirstChapter != c.FirstChapter {
				return empty, emptyCand, counts, beatsErr("published detail participant mismatch")
			}
		}
		for j, t := range pbPub.ThreadRefs {
			th := pb.threads[j]
			if t.Ref != th.Ref || t.ID != th.ID || t.Title != th.Title || t.Chapter != th.Chapter {
				return empty, emptyCand, counts, beatsErr("published detail thread ref mismatch")
			}
		}
	}
	for i, pePub := range pub.Events {
		pe := parsed.events[i]
		if pe.id != pePub.ID || pe.beatID != pePub.BeatID || pe.passage.Chapter != pePub.Chapter ||
			anchorOf(pe.passage) != pePub.Anchor {
			return empty, emptyCand, counts, beatsErr("published detail event id or anchor mismatch")
		}
	}
	// Links: compare as sets over (thread, source, beat).
	derived := make(map[string]int, len(parsed.links))
	for _, l := range parsed.links {
		derived[l.thread.ID+"\x00"+l.beatSource+"\x00"+l.beatID]++
	}
	if len(derived) != len(pub.ThreadLinks) {
		return empty, emptyCand, counts, beatsErr("published thread link count mismatch")
	}
	for _, l := range pub.ThreadLinks {
		k := l.ThreadID + "\x00" + l.BeatSource + "\x00" + l.BeatID
		if derived[k] != 1 {
			return empty, emptyCand, counts, beatsErr("published thread link mismatch")
		}
		derived[k]--
	}
	for i, puPub := range pub.ThreadUpdates {
		pu := parsed.updates[i]
		wantAnchor := EvidenceAnchor{}
		if pu.passage != nil {
			wantAnchor = anchorOf(pu.passage)
		}
		if pu.thread.ID != puPub.ThreadID || pu.cand.Status != puPub.Status ||
			pu.resolvedChapter != puPub.ResolvedChapter || wantAnchor != puPub.Anchor {
			return empty, emptyCand, counts, beatsErr("published thread update mismatch")
		}
	}
	return parsed, cand2, counts, nil
}

// transformDetail is the Spec.Transform for the beats stage: raw model
// candidates pass through parse; already-published bytes are rebased
// leniently onto this caller (see publishedDetailToCandidate) and
// re-emitted as published bytes for this caller.
func transformDetail(analysisID string, reg detailRegistry, doc *ingest.Document, through, lo, hi, effectiveThrough, maxItems int, raw []byte) ([]byte, error) {
	var probe struct {
		Through *int `json:"through_chapter"`
		Beats   []struct {
			ID string `json:"id"`
		} `json:"beats"`
	}
	published := false
	if err := json.Unmarshal(raw, &probe); err == nil &&
		(probe.Through != nil || (len(probe.Beats) > 0 && probe.Beats[0].ID != "")) {
		published = true
	}
	var parsed parsedDetail
	var cand candDetail
	var err error
	if published {
		var pub PublishedDetail
		if err := jsonv2.Unmarshal(raw, &pub, jsonv2.RejectUnknownMembers(true)); err != nil {
			return nil, beatsErr("malformed published detail")
		}
		if reg.parent == nil {
			if pub.Parent != nil {
				return nil, beatsErr("published detail parent does not match caller")
			}
		} else if pub.Parent == nil || pub.Parent.Source != reg.parent.Source ||
			pub.Parent.Title != reg.parent.Title || pub.Parent.Kind != reg.parent.Kind ||
			pub.Parent.Importance != reg.parent.Importance || pub.Parent.Chapter != reg.parent.Chapter ||
			pub.Parent.RevealChapter != reg.parent.RevealChapter {
			return nil, beatsErr("published detail parent does not match caller")
		}
		conv, convErr := publishedDetailToCandidate(pub, reg)
		if convErr != nil {
			return nil, convErr
		}
		rawCand, mErr := json.Marshal(conv)
		if mErr != nil {
			return nil, beatsErr("candidate rebuild")
		}
		parsed, cand, _, err = parseDetailCandidate(analysisID, reg, doc, through, lo, hi, 0, rawCand)
	} else {
		parsed, cand, _, err = parseDetailCandidate(analysisID, reg, doc, through, lo, hi, maxItems, raw)
	}
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(buildPublishedDetail(parsed, cand, effectiveThrough))
	if err != nil {
		return nil, beatsErr("published detail marshal")
	}
	return out, nil
}

// recordFromParsed builds the store record for one parsed stage. Beat
// thread refs become thread links; ordinals for links of affected
// threads are re-ranked over merged membership (existing stored links
// plus this stage's) in telling order.
func recordFromParsed(parsed parsedDetail, cand candDetail, stageRevision int64, ov Overview, stored store.StoredDetail) store.DetailRecord {
	rec := store.DetailRecord{
		StageRevision: stageRevision,
		Beats:         make([]store.DetailBeatRecord, 0, len(parsed.beats)),
		Events:        make([]store.DetailEventRecord, 0, len(parsed.events)),
	}
	if parsed.parent != nil {
		rec.ParentSource = parsed.parent.Source
		rec.ParentID = parsed.parent.ID
	}
	for i, pb := range parsed.beats {
		cc := cand.Beats[i]
		rec.Beats = append(rec.Beats, store.DetailBeatRecord{
			StableID: pb.id, LocalKey: pb.cand.Key, Ordinal: i, Title: pb.cand.Title,
			Kind: pb.cand.Kind, Importance: pb.cand.Importance,
			RevealChapter: pb.cand.RevealChapter, ChronologyChapter: pb.cand.ChronologyChapter,
			CharacterIDs: pb.charIDs, ThreadIDs: pb.threadIDs,
			Evidence: evidence.Candidate{Quote: cc.Quote, Chapter: cc.Chapter, Before: cc.Before, After: cc.After},
		})
	}
	for i, pe := range parsed.events {
		cc := cand.Events[i]
		rec.Events = append(rec.Events, store.DetailEventRecord{
			StableID: pe.id, LocalKey: pe.cand.Key, BeatID: pe.beatID, Ordinal: i, Title: pe.cand.Title,
			Evidence: evidence.Candidate{Quote: cc.Quote, Chapter: cc.Chapter, Before: cc.Before, After: cc.After},
		})
	}
	// Telling-order sort keys for every beat that can appear in a link.
	type sortKey struct {
		chapter, normStart int
	}
	keys := make(map[string]sortKey)
	for _, b := range ov.Beats {
		k := sortKey{chapter: b.Chapter}
		if b.Passage != nil {
			k.normStart = b.Passage.Normalized.Start
		}
		keys[store.BeatSourceOverview+":"+b.ID] = k
	}
	for _, b := range stored.Beats {
		k := sortKey{chapter: b.Chapter}
		if b.Passage != nil {
			k.normStart = b.Passage.Normalized.Start
		}
		keys[store.BeatSourceDetail+":"+b.ID] = k
	}
	for _, pb := range parsed.beats {
		keys[store.BeatSourceDetail+":"+pb.id] = sortKey{chapter: pb.passage.Chapter, normStart: pb.passage.Normalized.Start}
	}
	merged := make(map[string]map[string]store.ThreadLinkRecord)
	addMerged := func(l store.ThreadLinkRecord) {
		m, ok := merged[l.ThreadID]
		if !ok {
			m = map[string]store.ThreadLinkRecord{}
			merged[l.ThreadID] = m
		}
		m[l.BeatSource+"\x00"+l.BeatID] = l
	}
	affected := make(map[string]bool)
	for _, l := range parsed.links {
		addMerged(store.ThreadLinkRecord{ThreadID: l.thread.ID, BeatSource: l.beatSource, BeatID: l.beatID})
		affected[l.thread.ID] = true
	}
	for _, l := range stored.Links {
		if affected[l.ThreadID] {
			addMerged(store.ThreadLinkRecord{ThreadID: l.ThreadID, BeatSource: l.BeatSource, BeatID: l.BeatID})
		}
	}
	for threadID, m := range merged {
		list := make([]store.ThreadLinkRecord, 0, len(m))
		for _, l := range m {
			list = append(list, l)
		}
		sort.SliceStable(list, func(i, j int) bool {
			a, b := list[i], list[j]
			ka := keys[a.BeatSource+":"+a.BeatID]
			kb := keys[b.BeatSource+":"+b.BeatID]
			if ka.chapter != kb.chapter {
				return ka.chapter < kb.chapter
			}
			if ka.normStart != kb.normStart {
				return ka.normStart < kb.normStart
			}
			if a.BeatSource != b.BeatSource {
				return a.BeatSource < b.BeatSource
			}
			return a.BeatID < b.BeatID
		})
		for i := range list {
			list[i].Ordinal = i
		}
		_ = threadID
		rec.ThreadLinks = append(rec.ThreadLinks, list...)
	}
	sort.SliceStable(rec.ThreadLinks, func(i, j int) bool {
		a, b := rec.ThreadLinks[i], rec.ThreadLinks[j]
		if a.ThreadID != b.ThreadID {
			return a.ThreadID < b.ThreadID
		}
		return a.Ordinal < b.Ordinal
	})
	// Derive each beat's ThreadIDs from its final merged links, so the
	// record is store-consistent by construction (the store rejects a
	// beat whose declared threads and detail links disagree). This
	// also folds explicit thread_links beyond the beat's own
	// thread_refs into the declared set, exactly as stored beats
	// derive ThreadIDs from thread_beats on read.
	{
		byBeat := make(map[string][]string)
		for _, l := range rec.ThreadLinks {
			if l.BeatSource == store.BeatSourceDetail {
				byBeat[l.BeatID] = append(byBeat[l.BeatID], l.ThreadID)
			}
		}
		for i := range rec.Beats {
			if tids, ok := byBeat[rec.Beats[i].StableID]; ok {
				rec.Beats[i].ThreadIDs = tids
			} else {
				rec.Beats[i].ThreadIDs = []string{}
			}
		}
	}
	for _, u := range parsed.updates {
		ru := store.ThreadStatusRecord{
			ThreadID: u.thread.ID, Status: u.cand.Status, ResolvedChapter: u.resolvedChapter,
		}
		if strings.TrimSpace(u.cand.Quote) != "" {
			ev := evidence.Candidate{Quote: u.cand.Quote, Chapter: u.cand.Chapter, Before: u.cand.Before, After: u.cand.After}
			ru.Evidence = &ev
		}
		rec.ThreadUpdates = append(rec.ThreadUpdates, ru)
	}
	if rec.ThreadLinks == nil {
		rec.ThreadLinks = []store.ThreadLinkRecord{}
	}
	if rec.ThreadUpdates == nil {
		rec.ThreadUpdates = []store.ThreadStatusRecord{}
	}
	return rec
}

func overviewBeatToStoryBeat(b Beat) StoryBeat {
	sb := StoryBeat{
		ID: b.ID, Source: store.BeatSourceOverview, LocalKey: b.LocalKey, Title: b.Title,
		Kind: b.Kind, Chapter: b.Chapter, RevealChapter: b.RevealChapter,
		CharacterIDs: append([]string{}, b.CharacterIDs...),
		ThreadIDs:    append([]string{}, b.ThreadIDs...),
		Quote:        b.Quote, EvidenceID: b.EvidenceID, Passage: b.Passage,
	}
	if sb.CharacterIDs == nil {
		sb.CharacterIDs = []string{}
	}
	if sb.ThreadIDs == nil {
		sb.ThreadIDs = []string{}
	}
	return sb
}

func eventViewFromStored(e store.StoredDetailEvent) DetailEvent {
	ev := DetailEvent{
		ID: e.ID, LocalKey: e.LocalKey, BeatID: e.BeatID, Title: e.Title,
		Chapter: e.Chapter, EvidenceID: e.EvidenceID, Passage: e.Passage,
	}
	if e.Passage != nil {
		ev.Quote = e.Passage.Highlight
	}
	return ev
}

func detailBeatToStoryBeat(b store.StoredDetailBeat, eventsByBeat map[string]store.StoredDetailEvent) StoryBeat {
	sb := StoryBeat{
		ID: b.ID, Source: store.BeatSourceDetail, LocalKey: b.LocalKey, Title: b.Title,
		Kind: b.Kind, Importance: b.Importance, Chapter: b.Chapter, RevealChapter: b.RevealChapter,
		ChronologyChapter: b.ChronologyChapter, ParentID: b.ParentID, ParentSource: b.ParentSource,
		CharacterIDs: append([]string{}, b.CharacterIDs...),
		ThreadIDs:    append([]string{}, b.ThreadIDs...),
		EvidenceID:   b.EvidenceID, Passage: b.Passage,
	}
	if sb.CharacterIDs == nil {
		sb.CharacterIDs = []string{}
	}
	if sb.ThreadIDs == nil {
		sb.ThreadIDs = []string{}
	}
	if b.Passage != nil {
		sb.Quote = b.Passage.Highlight
	}
	if e, ok := eventsByBeat[b.ID]; ok {
		ev := eventViewFromStored(e)
		sb.Event = &ev
	}
	return sb
}

func sortStoryBeatsTelling(beats []StoryBeat) {
	sort.SliceStable(beats, func(i, j int) bool {
		a, b := beats[i], beats[j]
		if a.Chapter != b.Chapter {
			return a.Chapter < b.Chapter
		}
		an, bn := 0, 0
		if a.Passage != nil {
			an = a.Passage.Normalized.Start
		}
		if b.Passage != nil {
			bn = b.Passage.Normalized.Start
		}
		if an != bn {
			return an < bn
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		return a.ID < b.ID
	})
}

func parentRegFromOverview(b Beat, ov Overview) regParent {
	namesByID := make(map[string]string, len(ov.Characters))
	for _, c := range ov.Characters {
		namesByID[c.ID] = c.Name
	}
	p := regParent{
		Source: store.BeatSourceOverview, ID: b.ID, Title: b.Title, Kind: b.Kind,
		Chapter: b.Chapter, RevealChapter: b.RevealChapter, Anchor: anchorOf(b.Passage),
	}
	for _, cid := range b.CharacterIDs {
		if n, ok := namesByID[cid]; ok {
			p.CharacterNames = append(p.CharacterNames, n)
		}
	}
	return p
}

func parentRegFromStored(b store.StoredDetailBeat, ov Overview) regParent {
	namesByID := make(map[string]string, len(ov.Characters))
	for _, c := range ov.Characters {
		namesByID[c.ID] = c.Name
	}
	p := regParent{
		Source: store.BeatSourceDetail, ID: b.ID, Title: b.Title, Kind: b.Kind, Importance: b.Importance,
		Chapter: b.Chapter, RevealChapter: b.RevealChapter, Anchor: anchorOf(b.Passage),
	}
	for _, cid := range b.CharacterIDs {
		if n, ok := namesByID[cid]; ok {
			p.CharacterNames = append(p.CharacterNames, n)
		}
	}
	return p
}

// RunDetail extracts (or replays) one bounded detail stage. The
// request's parent beat must resolve at the session's limit in the
// published cast registry; the provider receives only the permitted
// prefix plus the registry/task text appended after it.
func (s *Service) RunDetail(ctx context.Context, owner, analysisID, sessionID string, req DetailRequest) (DetailResult, error) {
	if s == nil || s.db == nil || s.stages == nil || s.reader == nil ||
		strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || strings.TrimSpace(sessionID) == "" {
		return DetailResult{}, store.ErrInvalid
	}
	switch req.Task {
	case analysis.Extraction, analysis.SelectedChapter:
	default:
		return DetailResult{}, store.ErrInvalid
	}
	v, err := s.reader.Open(ctx, owner, sessionID)
	if err != nil {
		return DetailResult{}, err
	}
	defer v.Close()
	scope := v.Scope()
	snap, err := s.db.Snapshot(ctx, owner, analysisID)
	if err != nil {
		return DetailResult{}, err
	}
	if snap.WorkID != scope.WorkID {
		return DetailResult{}, store.ErrInvalid
	}
	prompt, err := v.Prompt(nil)
	if err != nil {
		return DetailResult{}, err
	}
	doc, err := s.db.Document(ctx, owner, scope.WorkID)
	if err != nil {
		return DetailResult{}, err
	}
	chapters, err := v.ReadingChapters()
	if err != nil {
		return DetailResult{}, err
	}
	totalChapters := len(doc.Chapters)
	doc.Chapters = chapters
	throughResolved := v.Through()
	effective := scope.Through
	if effective != 0 && effective == totalChapters {
		effective = 0
	}

	ov, err := s.Get(ctx, owner, analysisID, scope.Through)
	if err != nil {
		return DetailResult{}, err
	}
	storedDetail, err := s.db.Detail(ctx, owner, analysisID, effective)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			storedDetail = store.StoredDetail{Beats: []store.StoredDetailBeat{}, Events: []store.StoredDetailEvent{}}
		} else {
			return DetailResult{}, err
		}
	}
	var parent *regParent
	var parentView *StoryBeat
	if strings.TrimSpace(req.ParentBeatID) != "" {
		found := false
		for _, b := range ov.Beats {
			if b.ID == req.ParentBeatID {
				p := parentRegFromOverview(b, ov)
				parent = &p
				sb := overviewBeatToStoryBeat(b)
				parentView = &sb
				found = true
				break
			}
		}
		if !found {
			for _, b := range storedDetail.Beats {
				if b.ID == req.ParentBeatID {
					p := parentRegFromStored(b, ov)
					parent = &p
					sb := detailBeatToStoryBeat(b, eventsByBeat(storedDetail.Events))
					parentView = &sb
					found = true
					break
				}
			}
		}
		if !found {
			return DetailResult{}, store.ErrNotFound
		}
	}
	lo, hi := req.RangeLo, req.RangeHi
	if lo == 0 {
		if parent != nil {
			lo = parent.Chapter
		} else {
			lo = 1
		}
	}
	if hi == 0 {
		hi = throughResolved
	}
	if lo < 1 || hi < lo || hi > throughResolved {
		return DetailResult{}, store.ErrInvalid
	}

	opts, err := detailOptionsFromRequest(req)
	if err != nil {
		return DetailResult{}, err
	}
	reg := buildRegistry(ov, storedDetail.Beats, storedDetail.Events, parent)
	spec := s.detailSpec(analysisID, scope, reg, doc, throughResolved, effective, lo, hi, prompt.Source,
		BeatsStageName, BeatsStageVersion, req.Task, opts)
	if need, err := s.needsParts(spec); err != nil {
		return DetailResult{}, err
	} else if need && parent == nil {
		parts, err := s.partsFor(v, lo, hi)
		if err != nil && !errors.Is(err, savant.ErrOversize) {
			return DetailResult{}, err
		}
		if len(parts) > 1 {
			return s.runDetailParts(v, owner, analysisID, reg, doc, ov, effective, throughResolved, parts, req.Task, opts)
		}
	}
	if err := s.sourceFor(v, &spec); err != nil {
		return DetailResult{}, err
	}
	measureJobID, callsBefore, measureOK := s.measureDetail(ctx, owner, scope, spec, spec.Source)
	out, err := s.stages.Run(v.Context(), spec)
	if err != nil {
		return DetailResult{}, err
	}
	parsed, cand, counts, err := parsePublishedDetail(analysisID, reg, doc, throughResolved, effective, lo, hi, out.Projection)
	if err != nil {
		return DetailResult{}, err
	}
	if err := v.Check(); err != nil {
		return DetailResult{}, err
	}
	rec := recordFromParsed(parsed, cand, out.Revision, ov, storedDetail)
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(v.Context()), 5*time.Second)
	var stored store.StoredDetail
	if len(rec.Beats) == 0 && len(rec.Events) == 0 && len(rec.ThreadLinks) == 0 && len(rec.ThreadUpdates) == 0 {
		// Legit empty increment: parseDetailCandidate admits a
		// totally-empty candidate only when detail already exists
		// at this limit, so the committed stage above is the record
		// that this range/parent was checked and added nothing.
		// Recording is a no-op (UpsertDetail rejects empty batches);
		// surface the existing layer unchanged.
		stored, err = s.db.Detail(writeCtx, owner, analysisID, effective)
	} else {
		stored, err = s.db.UpsertDetail(writeCtx, owner, analysisID, effective, throughResolved, rec)
	}
	cancel()
	if err != nil {
		return DetailResult{}, err
	}

	res := DetailResult{
		Detail:         detailViewFromStored(stored, parentView, parsed),
		JobID:          out.JobID,
		ChargeRef:      out.ChargeRef,
		Revision:       out.Revision,
		EvidenceCounts: counts,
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

// detailSpec builds one beats stage over chapters lo-hi from source, stored
// under stage/version. reg is the same-limit registry; doc and through bound
// evidence verification; opts are the request variations that also mark the
// stage key.
func (s *Service) detailSpec(analysisID string, scope store.ReadingScope, reg detailRegistry, doc *ingest.Document, throughResolved, effective, lo, hi int, source, stage, version string, task analysis.Task, opts detailOptions) analysis.Spec {
	return analysis.Spec{
		AnalysisID: analysisID, Scope: scope, Task: task,
		Stage: stage, StageVersion: version, PromptVersion: prompts.BeatsVersion,
		Schema: BeatsSchema(), Model: savant.Model, RangeLo: lo, RangeHi: hi,
		RegistryHash:     analysis.RegistryHashOf(canonicalRegistryBytes(reg, lo, hi, opts)),
		Variation:        opts.marker(),
		EffectiveThrough: &effective,
		Instructions:     prompts.Beats, Edition: scope.EditionHash, Source: source,
		TaskText: registryTaskText(reg, lo, hi, opts),
		Transform: func(raw json.RawMessage) (json.RawMessage, error) {
			return transformDetail(analysisID, reg, doc, throughResolved, lo, hi, effective, opts.maxItems, raw)
		},
		Validate: func(raw json.RawMessage) error {
			_, _, _, err := parsePublishedDetail(analysisID, reg, doc, throughResolved, effective, lo, hi, raw)
			return err
		},
	}
}

// runDetailParts reads a long text one part at a time, checking and recording
// each part against its own chapters. Finished parts are stored, so a retry
// pays only for what is missing.
func (s *Service) runDetailParts(v *reader.View, owner, analysisID string, reg detailRegistry, doc *ingest.Document, ov Overview, effective, throughResolved int, parts []stagePart, task analysis.Task, opts detailOptions) (DetailResult, error) {
	scope := v.Scope()
	epoch, err := s.db.PartVariationEpoch(v.Context(), scope.WorkID)
	if err != nil {
		return DetailResult{}, err
	}
	// One ordered attempt list per part. An explicit request variation is
	// honored exactly; the automatic chain applies to the default request.
	lists := make([][]analysis.Spec, len(parts))
	for i, p := range parts {
		variations := variationsFor(BeatsPartStage)
		if opts != (detailOptions{}) {
			variations = []partVariation{{QuoteRuleRestated: opts.quoteRuleRestated, MaxItems: opts.maxItems}}
		}
		for _, variation := range variations {
			spec := s.detailSpec(analysisID, scope, reg, doc, throughResolved, effective,
				p.Range.From, p.Range.To, p.Source, BeatsPartStage, BeatsPartVersion, task, variation.options())
			spec.TaskText = partNote(i+1, len(parts), p.Span) + spec.TaskText
			// The row records the epoch-scoped variation, so an operator
			// reset stops older failures matching without moving the key.
			spec.Variation = variationKey(spec.Variation, epoch)
			lists[i] = append(lists[i], spec)
		}
	}
	choices := make([]partAvailability, len(parts))
	var held []analysis.Spec
	for i := range parts {
		choice, err := s.choosePartAttempt(v.Context(), lists[i], 0, scope.WorkID, epoch)
		if err != nil {
			return DetailResult{}, err
		}
		choices[i] = choice
		if choice.index >= 0 && !choice.committed {
			held = append(held, lists[i][choice.index])
		}
	}
	waiting, release, err := s.stages.HoldParts(v.Context(), held)
	if err != nil {
		return DetailResult{}, err
	}
	defer release()

	var all parsedDetail
	var counts evidence.Counts
	var last analysis.Outcome
	var failures []error
	for i := range parts {
		var out analysis.Outcome
		var spec analysis.Spec
		next := choices[i]
		succeeded := false
		var partFailures []error
		for next.index >= 0 {
			spec = lists[i][next.index]
			if next.committed {
				var replayed bool
				out, replayed, err = s.stages.Replay(v.Context(), spec)
				if err == nil && !replayed {
					err = fmt.Errorf("committed result for variation %q was not replayable", spec.Variation)
				}
			} else {
				out, err = s.stages.Run(v.Context(), spec)
			}
			if err == nil {
				succeeded = true
				break
			}
			partFailures = append(partFailures, fmt.Errorf("chapters %d to %d: %w", spec.RangeLo, spec.RangeHi, err))
			if v.Context().Err() != nil {
				return DetailResult{}, v.Context().Err()
			}
			if !errors.Is(err, savant.ErrOutput) && !errors.Is(err, savant.ErrFailed) &&
				!errors.Is(err, savant.ErrTooLong) {
				// A scope, admission or accounting error is not a variation
				// outcome: another variation would repeat it.
				return DetailResult{}, err
			}
			next, err = s.choosePartAttempt(v.Context(), lists[i], next.index+1, scope.WorkID, epoch)
			if err != nil {
				return DetailResult{}, err
			}
		}
		if !succeeded {
			failures = append(failures, partFailures...)
			failures = append(failures, fmt.Errorf(
				"chapters %d to %d: every beats request variation has failed for this edition; an operator must clear the recorded failures before it is retried",
				parts[i].Range.From, parts[i].Range.To))
			continue
		}
		parsed, cand, c, err := parsePublishedDetail(analysisID, reg, doc, throughResolved, effective,
			spec.RangeLo, spec.RangeHi, out.Projection)
		if err != nil {
			failures = append(failures, fmt.Errorf("chapters %d to %d: %w", spec.RangeLo, spec.RangeHi, err))
			continue
		}
		counts.Exact += c.Exact
		counts.Ambiguous += c.Ambiguous
		counts.Rejected += c.Rejected
		current, err := s.db.Detail(v.Context(), owner, analysisID, effective)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return DetailResult{}, err
		}
		rec := recordFromParsed(parsed, cand, out.Revision, ov, current)
		if len(rec.Beats)+len(rec.Events)+len(rec.ThreadLinks)+len(rec.ThreadUpdates) > 0 {
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(v.Context()), 5*time.Second)
			_, err = s.db.UpsertDetail(writeCtx, owner, analysisID, effective, throughResolved, rec)
			cancel()
			if err != nil {
				return DetailResult{}, err
			}
		}
		all.beats = append(all.beats, parsed.beats...)
		all.events = append(all.events, parsed.events...)
		all.links = append(all.links, parsed.links...)
		all.updates = append(all.updates, parsed.updates...)
		last = out
	}
	if err := errors.Join(failures...); err != nil {
		return DetailResult{}, err
	}
	stored, err := s.db.Detail(v.Context(), owner, analysisID, effective)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return DetailResult{}, err
		}
		stored = store.StoredDetail{Beats: []store.StoredDetailBeat{}, Events: []store.StoredDetailEvent{}}
	}
	return DetailResult{
		Detail:         detailViewFromStored(stored, nil, all),
		JobID:          last.JobID,
		ChargeRef:      last.ChargeRef,
		Revision:       last.Revision,
		CacheHit:       waiting == 0,
		EvidenceCounts: counts,
	}, nil
}

func eventsByBeat(events []store.StoredDetailEvent) map[string]store.StoredDetailEvent {
	m := make(map[string]store.StoredDetailEvent, len(events))
	for _, e := range events {
		m[e.BeatID] = e
	}
	return m
}

func detailViewFromStored(stored store.StoredDetail, parent *StoryBeat, parsed parsedDetail) DetailView {
	beatIDs := make(map[string]bool, len(parsed.beats))
	for _, pb := range parsed.beats {
		beatIDs[pb.id] = true
	}
	eventIDs := make(map[string]bool, len(parsed.events))
	for _, pe := range parsed.events {
		eventIDs[pe.id] = true
	}
	affectedThreads := make(map[string]bool)
	for _, l := range parsed.links {
		affectedThreads[l.thread.ID] = true
	}
	for _, u := range parsed.updates {
		affectedThreads[u.thread.ID] = true
	}
	view := DetailView{
		Through: stored.Through, Parent: parent,
		Beats: []StoryBeat{}, Events: []DetailEvent{},
		ThreadLinks: []ThreadLinkView{}, ThreadUpdates: []ThreadUpdateView{},
	}
	eb := eventsByBeat(stored.Events)
	for _, b := range stored.Beats {
		if beatIDs[b.ID] {
			view.Beats = append(view.Beats, detailBeatToStoryBeat(b, eb))
		}
	}
	for _, e := range stored.Events {
		if eventIDs[e.ID] {
			view.Events = append(view.Events, eventViewFromStored(e))
		}
	}
	for _, l := range stored.Links {
		if affectedThreads[l.ThreadID] {
			view.ThreadLinks = append(view.ThreadLinks, ThreadLinkView{
				ThreadID: l.ThreadID, BeatSource: l.BeatSource, BeatID: l.BeatID, Ordinal: l.Ordinal,
			})
		}
	}
	for _, u := range parsed.updates {
		uv := ThreadUpdateView{ThreadID: u.thread.ID, Status: u.cand.Status, ResolvedChapter: u.resolvedChapter}
		for _, st := range stored.Statuses {
			if st.ThreadID == u.thread.ID {
				uv.Status = st.Status
				uv.ResolvedChapter = st.ResolvedChapter
				uv.EvidenceID = st.EvidenceID
				uv.Passage = st.Passage
				break
			}
		}
		view.ThreadUpdates = append(view.ThreadUpdates, uv)
	}
	return view
}

// measureDetail resolves the durable beats stage row for spec exactly
// as analysis.Stages.prepare does and reports its attempt count, for
// cache-hit attribution (see Service.Run).
func (s *Service) measureDetail(ctx context.Context, owner string, scope store.ReadingScope, spec analysis.Spec, source string) (string, int, bool) {
	work, err := s.db.Work(ctx, owner, scope.WorkID)
	if err != nil {
		return "", 0, false
	}
	effective := spec.EffectiveThroughValue()
	parts := analysis.StageKeyParts{
		OwnerScope:    analysis.OwnerScopeFor(work.Public, owner, effective),
		WorkID:        scope.WorkID,
		EditionHash:   scope.EditionHash,
		SourceHash:    analysis.SourceHashOf(source),
		Model:         savant.Model,
		Stage:         BeatsStageName,
		StageVersion:  BeatsStageVersion,
		PromptVersion: prompts.BeatsVersion,
		SchemaName:    BeatsSchemaName,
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
		AnalysisID: spec.AnalysisID, Stage: BeatsStageName, CacheKey: key, ScopeKey: scope.CacheKey(),
		SessionID: scope.ID, OwnerScope: parts.OwnerScope, StageVersion: BeatsStageVersion,
		PromptVersion: prompts.BeatsVersion, SchemaName: BeatsSchemaName, SchemaHash: parts.SchemaHash,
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

// healDetail re-materializes any committed beats projections at this
// limit whose detail rows were lost to a crash between stage commit
// and detail recording. It is best effort per projection: a projection
// that no longer re-validates records nothing.
func (s *Service) healDetail(ctx context.Context, owner, analysisID string, rawThrough, effective, throughResolved int, workID string) error {
	projections, err := s.stageProjections(ctx, owner, analysisID, BeatsStageName, effective)
	if err != nil || len(projections) == 0 {
		return err
	}
	doc, err := s.db.Document(ctx, owner, workID)
	if err != nil {
		return err
	}
	start := doc.Body.Start
	for i := range doc.Chapters {
		doc.Chapters[i].Start = start
		start = doc.Chapters[i].End
	}
	ov, err := s.Get(ctx, owner, analysisID, rawThrough)
	if err != nil {
		return err
	}
	stored, err := s.db.Detail(ctx, owner, analysisID, effective)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		stored = store.StoredDetail{Beats: []store.StoredDetailBeat{}, Events: []store.StoredDetailEvent{}}
	}
	for _, proj := range projections {
		var pub PublishedDetail
		if err := jsonv2.Unmarshal(proj.Projection, &pub, jsonv2.RejectUnknownMembers(true)); err != nil {
			continue
		}
		var parent *regParent
		if pub.Parent != nil {
			found := false
			for _, b := range ov.Beats {
				if b.ID == pub.Parent.ID {
					p := parentRegFromOverview(b, ov)
					parent = &p
					found = true
					break
				}
			}
			if !found {
				for _, b := range stored.Beats {
					if b.ID == pub.Parent.ID {
						p := parentRegFromStored(b, ov)
						parent = &p
						found = true
						break
					}
				}
			}
			if !found {
				continue
			}
		}
		reg := buildRegistry(ov, stored.Beats, stored.Events, parent)
		parsed, cand, _, err := parsePublishedDetail(analysisID, reg, doc, throughResolved, effective, proj.RangeLo, proj.RangeHi, proj.Projection)
		if err != nil {
			continue
		}
		rec := recordFromParsed(parsed, cand, proj.Revision, ov, stored)
		if _, err := s.db.UpsertDetail(ctx, owner, analysisID, effective, throughResolved, rec); err != nil {
			continue
		}
		if fresh, err := s.db.Detail(ctx, owner, analysisID, effective); err == nil {
			stored = fresh
		}
	}
	return nil
}

func (s *Service) throughResolvedFor(ctx context.Context, owner string, effective int, workID string) (int, error) {
	if effective != 0 {
		return effective, nil
	}
	doc, err := s.db.Document(ctx, owner, workID)
	if err != nil {
		return 0, err
	}
	return len(doc.Chapters), nil
}

// detailValidator revalidates stored detail beats against the
// CURRENT cast at one limit, transitively over parent chains: a beat
// is valid only if its own participants/threads exist in the cast
// and its parent chain terminates at a published overview beat (or
// no parent) with every link valid. Cycles and self-parents are
// invalid. Results are memoized per validator; build one per read.
type detailValidator struct {
	charIDs     map[string]bool
	threadIDs   map[string]bool
	overviewIDs map[string]bool
	byID        map[string]store.StoredDetailBeat
	memo        map[string]bool
	visiting    map[string]bool
}

func newDetailValidator(ov Overview, stored store.StoredDetail) *detailValidator {
	v := &detailValidator{
		charIDs:     make(map[string]bool, len(ov.Characters)),
		threadIDs:   make(map[string]bool, len(ov.Threads)),
		overviewIDs: make(map[string]bool, len(ov.Beats)),
		byID:        make(map[string]store.StoredDetailBeat, len(stored.Beats)),
		memo:        make(map[string]bool, len(stored.Beats)),
		visiting:    make(map[string]bool),
	}
	for _, c := range ov.Characters {
		v.charIDs[c.ID] = true
	}
	for _, t := range ov.Threads {
		v.threadIDs[t.ID] = true
	}
	for _, ob := range ov.Beats {
		v.overviewIDs[ob.ID] = true
	}
	for _, db := range stored.Beats {
		v.byID[db.ID] = db
	}
	return v
}

func (v *detailValidator) valid(b store.StoredDetailBeat) bool {
	if ok, done := v.memo[b.ID]; done {
		return ok
	}
	if v.visiting[b.ID] {
		return false // Parent cycle: every beat on the cycle is invalid.
	}
	v.visiting[b.ID] = true
	ok := v.check(b)
	delete(v.visiting, b.ID)
	v.memo[b.ID] = ok
	return ok
}

func (v *detailValidator) check(b store.StoredDetailBeat) bool {
	for _, cid := range b.CharacterIDs {
		if !v.charIDs[cid] {
			return false
		}
	}
	for _, tid := range b.ThreadIDs {
		if !v.threadIDs[tid] {
			return false
		}
	}
	if b.ParentID == "" {
		return true
	}
	switch b.ParentSource {
	case store.BeatSourceOverview:
		return v.overviewIDs[b.ParentID]
	case store.BeatSourceDetail:
		if b.ParentID == b.ID {
			return false
		}
		parent, ok := v.byID[b.ParentID]
		if !ok {
			return false
		}
		return v.valid(parent)
	default:
		return false
	}
}

// validStoredDetailBeat revalidates one stored detail beat against
// the CURRENT cast at this limit (see detailValidator). Read paths
// fail closed on beats that fail this check — a detail row left
// dangling by any cast change outside UpsertCast's invalidation
// (defense in depth) is never surfaced.
func validStoredDetailBeat(b store.StoredDetailBeat, ov Overview, stored store.StoredDetail) bool {
	return newDetailValidator(ov, stored).valid(b)
}

// committedDetailForParent reports whether any committed beats
// projection at this limit names parentBeatID as its parent. Expand
// uses it to fail closed (ErrNotFound) when detail was published for
// a still-valid parent but can no longer be materialized — a silent
// empty expansion would hide the loss. A parent that was never
// enriched has no such projection and expands empty, consistently.
func (s *Service) committedDetailForParent(ctx context.Context, owner, analysisID string, effective int, parentBeatID string) bool {
	projections, err := s.stageProjections(ctx, owner, analysisID, BeatsStageName, effective)
	if err != nil {
		return false
	}
	for _, proj := range projections {
		var pub PublishedDetail
		if err := json.Unmarshal(proj.Projection, &pub); err != nil {
			continue
		}
		if pub.Parent != nil && pub.Parent.ID == parentBeatID {
			return true
		}
	}
	return false
}

// Expand resolves one published beat (overview or detail) at the
// caller's limit to its direct child detail beats in telling order,
// each with verified evidence and its recorded event. The through
// argument MUST be derived from the caller's session scope (see Get).
// Foreign, unknown and other-limit parent IDs are ErrNotFound, as is
// a valid parent whose published detail can no longer be validated
// against the current cast (fail closed, never a silent empty
// expansion). A valid parent that was never enriched expands to an
// empty child list.
func (s *Service) Expand(ctx context.Context, owner, analysisID string, through int, parentBeatID string) (Expansion, error) {
	if s == nil || s.db == nil {
		return Expansion{}, store.ErrInvalid
	}
	if strings.TrimSpace(parentBeatID) == "" {
		return Expansion{}, store.ErrNotFound
	}
	effective, workID, err := s.normalizeThrough(ctx, owner, analysisID, through)
	if err != nil {
		return Expansion{}, err
	}
	throughResolved, err := s.throughResolvedFor(ctx, owner, effective, workID)
	if err != nil {
		return Expansion{}, err
	}
	ov, err := s.Get(ctx, owner, analysisID, through)
	if err != nil {
		return Expansion{}, err
	}
	_ = s.healDetail(ctx, owner, analysisID, through, effective, throughResolved, workID)
	stored, err := s.db.Detail(ctx, owner, analysisID, effective)
	if err != nil {
		return Expansion{}, err
	}
	eb := eventsByBeat(stored.Events)
	validator := newDetailValidator(ov, stored)
	var parent StoryBeat
	found := false
	for _, b := range ov.Beats {
		if b.ID == parentBeatID {
			parent = overviewBeatToStoryBeat(b)
			found = true
			break
		}
	}
	if !found {
		for _, b := range stored.Beats {
			if b.ID == parentBeatID && validator.valid(b) {
				parent = detailBeatToStoryBeat(b, eb)
				found = true
				break
			}
		}
	}
	if !found {
		return Expansion{}, store.ErrNotFound
	}
	children := []StoryBeat{}
	for _, b := range stored.Beats {
		if b.ParentID == parentBeatID && b.ParentSource == parent.Source && validator.valid(b) {
			children = append(children, detailBeatToStoryBeat(b, eb))
		}
	}
	sortStoryBeatsTelling(children)
	if len(children) == 0 && s.committedDetailForParent(ctx, owner, analysisID, effective, parentBeatID) {
		// Detail was published for this (still valid) parent but no
		// valid child survives against the current cast, and healing
		// from the committed projection already failed above. Fail
		// closed instead of silently reporting an unexpanded parent.
		return Expansion{}, store.ErrNotFound
	}
	return Expansion{Parent: parent, Children: children}, nil
}

// ListDetail returns every valid recorded detail beat at the
// caller's limit in telling order, including chapter-scoped beats
// recorded without a parent (which Expand cannot reach). It heals
// the detail layer from committed projections first (no provider
// call) and drops beats that no longer validate against the current
// cast, exactly like Expand. Through MUST be session-derived (see
// Get); a missing cast at the limit is store.ErrNotFound, while an
// owned analysis with a cast but no detail yet returns empty.
func (s *Service) ListDetail(ctx context.Context, owner, analysisID string, through int) ([]StoryBeat, error) {
	if s == nil || s.db == nil {
		return nil, store.ErrInvalid
	}
	effective, workID, err := s.normalizeThrough(ctx, owner, analysisID, through)
	if err != nil {
		return nil, err
	}
	ov, err := s.Get(ctx, owner, analysisID, through)
	if err != nil {
		return nil, err
	}
	throughResolved, err := s.throughResolvedFor(ctx, owner, effective, workID)
	if err != nil {
		return nil, err
	}
	_ = s.healDetail(ctx, owner, analysisID, through, effective, throughResolved, workID)
	stored, err := s.db.Detail(ctx, owner, analysisID, effective)
	if err != nil {
		return nil, err
	}
	eb := eventsByBeat(stored.Events)
	validator := newDetailValidator(ov, stored)
	out := []StoryBeat{}
	for _, b := range stored.Beats {
		if validator.valid(b) {
			out = append(out, detailBeatToStoryBeat(b, eb))
		}
	}
	sortStoryBeatsTelling(out)
	return out, nil
}

// BeatDetail resolves one beat at either published level within its
// analysis and limit. Through MUST be session-derived (see Get).
// Foreign, unknown and empty IDs are store.ErrNotFound.
func (s *Service) BeatDetail(ctx context.Context, owner, analysisID string, through int, id string) (StoryBeat, error) {
	if s == nil || s.db == nil {
		return StoryBeat{}, store.ErrInvalid
	}
	if strings.TrimSpace(id) == "" {
		return StoryBeat{}, store.ErrNotFound
	}
	effective, workID, err := s.normalizeThrough(ctx, owner, analysisID, through)
	if err != nil {
		return StoryBeat{}, err
	}
	ov, err := s.Get(ctx, owner, analysisID, through)
	if err != nil {
		return StoryBeat{}, err
	}
	for _, b := range ov.Beats {
		if b.ID == id {
			return overviewBeatToStoryBeat(b), nil
		}
	}
	throughResolved, err := s.throughResolvedFor(ctx, owner, effective, workID)
	if err != nil {
		return StoryBeat{}, err
	}
	_ = s.healDetail(ctx, owner, analysisID, through, effective, throughResolved, workID)
	stored, err := s.db.Detail(ctx, owner, analysisID, effective)
	if err != nil {
		return StoryBeat{}, err
	}
	eb := eventsByBeat(stored.Events)
	for _, b := range stored.Beats {
		if b.ID == id {
			if !validStoredDetailBeat(b, ov, stored) {
				return StoryBeat{}, store.ErrNotFound
			}
			return detailBeatToStoryBeat(b, eb), nil
		}
	}
	return StoryBeat{}, store.ErrNotFound
}
