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

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
	"github.com/nrynss/sagabreaker/prompts"
)

// Bounded scenes extraction (T4.4): one "scenes" stage per chapter
// range at one reading limit. The stage receives the published cast
// registry at the same (analysis, limit) — characters only, never a
// higher-limit cast — and emits ordered scenes with exact start/end
// anchors, a grounded location, participation roles distinguishing
// physical presence from mention and recollection, and cited
// relationship transitions effective from those scenes. Model
// output uses only temporary registry references (char1, ...) and
// new local keys (s1, r1); Go resolves every reference to a stable
// cast ID minted or recorded at this limit, verifies exact evidence
// inside the requested range, rejects contradictory or overlapping
// scene ranges, and derives scene/relation IDs from anchor evidence
// alone. A mentioned character is recorded with role "mention", a
// recollected one with "recollection"; only "present" ever counts
// as attendance (see Meetings), so an absent character talked about
// in a scene never gains a meeting. The committed projection is the
// published scenes layer; recording it is additive. Participant and
// relation-endpoint grounding (canonical name or alias occurring
// in the scene span / evidence quote) rejects zero-support claims;
// the residual that grounding cannot fix — a character named in
// the span but mislabelled present instead of mention — remains a
// cited reading of the passage, documented at the check.
//
// Registry references are assigned in content-deterministic order
// (by name/chapter/anchor, never by salted ID), and the registry
// hash is computed over that same character content plus the
// requested range, so a public cache entry can be rebased onto
// another analysis by the lenient Transform published->candidate
// conversion, exactly like the beats stage. Strict Validate
// re-derives every ID, anchor and resolved reference for the caller
// and fails closed on any mismatch. A scene/transition ID already
// recorded at this limit is accepted only when the recorded content
// is identical (a replay); the same anchor cited with different
// content is rejected rather than moved.

const (
	ScenesStageName    = "scenes"
	ScenesStageVersion = "v1"
	ScenesSchemaName   = "scenes"

	// ScenesPartStage stores one part of a long text read in several calls.
	// It is a stage name of its own, so keys already committed for other
	// books cannot move.
	ScenesPartStage = ScenesStageName + "_part"
	// ScenesPartVersion moved past the base part suffix when part reading
	// began keeping participant-less scenes: an old thin part must not
	// replay under the new rule.
	ScenesPartVersion = ScenesStageVersion + analysis.PartsSuffix + "-keep"

	MaxScenes    = store.MaxScenes
	MaxRelations = store.MaxRelations

	RolePresent      = store.RolePresent
	RoleMention      = store.RoleMention
	RoleRecollection = store.RoleRecollection
)

// ScenesSchema is the strict extraction schema for the scenes stage.
func ScenesSchema() *savant.Schema {
	return &savant.Schema{Name: ScenesSchemaName, Definition: []byte(scenesSchemaJSON)}
}

const scenesSchemaJSON = `{
  "type": "object",
  "properties": {
    "scenes": {"type": "array", "items": {"type": "object", "properties": {
      "key": {"type": "string"},
      "location": {"type": "string"},
      "start_quote": {"type": "string"},
      "start_chapter": {"type": "integer"},
      "start_before": {"type": "string"},
      "start_after": {"type": "string"},
      "end_quote": {"type": "string"},
      "end_chapter": {"type": "integer"},
      "end_before": {"type": "string"},
      "end_after": {"type": "string"},
      "participants": {"type": "array", "items": {"type": "object", "properties": {
        "character_ref": {"type": "string"},
        "role": {"type": "string", "enum": ["present", "mention", "recollection"]}
      }, "required": ["character_ref", "role"], "additionalProperties": false}}
    }, "required": ["key", "location", "start_quote", "start_chapter", "start_before", "start_after", "end_quote", "end_chapter", "end_before", "end_after", "participants"], "additionalProperties": false}},
    "relations": {"type": "array", "items": {"type": "object", "properties": {
      "key": {"type": "string"},
      "from_ref": {"type": "string"},
      "to_ref": {"type": "string"},
      "kind": {"type": "string", "enum": ["ally", "enemy", "kin", "romantic", "rival", "mentor", "subordinate", "estranged", "none"]},
      "direction": {"type": "string", "enum": ["mutual", "directed"]},
      "scene_key": {"type": "string"},
      "chapter": {"type": "integer"},
      "quote": {"type": "string"},
      "before": {"type": "string"},
      "after": {"type": "string"}
    }, "required": ["key", "from_ref", "to_ref", "kind", "direction", "scene_key", "chapter", "quote", "before", "after"], "additionalProperties": false}}
  },
  "required": ["scenes", "relations"],
  "additionalProperties": false
}`

var sceneRoles = map[string]bool{
	RolePresent: true, RoleMention: true, RoleRecollection: true,
}

// ScenesRequest is one bounded scenes request. RangeLo/RangeHi bound
// the chapters scenes and transitions may cite; zero values default
// to chapter 1 through the session limit.
type ScenesRequest struct {
	RangeLo int
	RangeHi int
}

// SceneParticipantView is one character's role in a scene.
type SceneParticipantView struct {
	CharacterID   string `json:"character_id"`
	CharacterName string `json:"character_name,omitempty"`
	Role          string `json:"role"`
}

// Present reports whether the participation is physical presence.
func (p SceneParticipantView) Present() bool { return p.Role == RolePresent }

// SceneView is one published scene in telling order. Ordinal is
// the read-time global telling rank at this limit (the stored
// ordinal is batch-local).
type SceneView struct {
	ID              string                 `json:"id"`
	LocalKey        string                 `json:"local_key,omitempty"`
	Ordinal         int                    `json:"ordinal"`
	Location        string                 `json:"location"`
	Chapter         int                    `json:"chapter"`
	StartChapter    int                    `json:"start_chapter"`
	EndChapter      int                    `json:"end_chapter"`
	StartQuote      string                 `json:"start_quote"`
	StartEvidenceID string                 `json:"start_evidence_id,omitempty"`
	StartPassage    *evidence.Passage      `json:"start_passage,omitempty"`
	EndQuote        string                 `json:"end_quote"`
	EndEvidenceID   string                 `json:"end_evidence_id,omitempty"`
	EndPassage      *evidence.Passage      `json:"end_passage,omitempty"`
	Participants    []SceneParticipantView `json:"participants"`
}

// ScenesResult is one published scenes stage plus its receipts,
// mirroring the detail Result cache-hit measurement.
type ScenesResult struct {
	Scenes         []SceneView              `json:"scenes"`
	Relations      []RelationTransitionView `json:"relations"`
	JobID          string                   `json:"job_id"`
	ChargeRef      string                   `json:"charge_ref,omitempty"`
	Revision       int64                    `json:"revision"`
	CacheHit       bool                     `json:"cache_hit"`
	ProviderUsage  *savant.Usage            `json:"provider_usage,omitempty"`
	EvidenceCounts evidence.Counts          `json:"evidence_counts"`
}

// --- Registry (characters only, same-limit cast) ---

type sceneRegistry struct {
	chars             []regChar
	charByRef         map[string]int
	charNameByID      map[string]string
	existing          []store.StoredScene
	existingRelations []store.StoredRelation
}

// buildSceneRegistry assigns temporary character references in
// content-deterministic order from the cast at this analysis and
// limit only; a higher-limit cast is never consulted.
func buildSceneRegistry(ov Overview, existing []store.StoredScene, existingRelations []store.StoredRelation) sceneRegistry {
	reg := sceneRegistry{
		charByRef:         map[string]int{},
		charNameByID:      map[string]string{},
		existing:          existing,
		existingRelations: existingRelations,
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
	return reg
}

// canonicalSceneRegistryBytes is the exact content hashed into the
// stage cache key: the same-limit cast characters by content plus
// the requested range. Salted IDs never enter it.
func canonicalSceneRegistryBytes(reg sceneRegistry, lo, hi int) []byte {
	var b strings.Builder
	for _, c := range reg.chars {
		aliases := append([]string(nil), c.Aliases...)
		sort.Strings(aliases)
		fmt.Fprintf(&b, "char\x00%s\x00%d\x00%d:%d-%d:%d-%d\x00%s\n", c.Name, c.FirstChapter,
			c.Anchor.Chapter, c.Anchor.OriginalStart, c.Anchor.OriginalEnd, c.Anchor.NormalizedStart, c.Anchor.NormalizedEnd,
			strings.Join(aliases, ","))
	}
	fmt.Fprintf(&b, "range\x00%d-%d\n", lo, hi)
	return []byte(b.String())
}

func sceneTaskText(reg sceneRegistry, lo, hi int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Bounded scenes request: chapters %d-%d only. Registry references:\n", lo, hi)
	for _, c := range reg.chars {
		aliases := "-"
		if len(c.Aliases) > 0 {
			aliases = strings.Join(c.Aliases, ", ")
		}
		fmt.Fprintf(&b, "%s = %s %q first chapter %d aliases: %s\n", c.Ref, c.ID, c.Name, c.FirstChapter, aliases)
	}
	fmt.Fprintf(&b, "Return ordered, non-overlapping scenes citing only chapters %d-%d, participants by registry reference with role present, mention or recollection, and relationship changes by registry reference.\n", lo, hi)
	return b.String()
}

// --- Model candidate ---

type candParticipant struct {
	CharacterRef string `json:"character_ref"`
	Role         string `json:"role"`
}

type candScene struct {
	Key          string            `json:"key"`
	Location     string            `json:"location"`
	StartQuote   string            `json:"start_quote"`
	StartChapter int               `json:"start_chapter"`
	StartBefore  string            `json:"start_before"`
	StartAfter   string            `json:"start_after"`
	EndQuote     string            `json:"end_quote"`
	EndChapter   int               `json:"end_chapter"`
	EndBefore    string            `json:"end_before"`
	EndAfter     string            `json:"end_after"`
	Participants []candParticipant `json:"participants"`
}

type candScenes struct {
	Scenes    []candScene    `json:"scenes"`
	Relations []candRelation `json:"relations"`
}

// --- Parsed (validated, ID-resolved) ---

type parsedParticipant struct {
	char regChar
	role string
}

type parsedScene struct {
	cand         candScene
	startPassage *evidence.Passage
	endPassage   *evidence.Passage
	span         string // Normalized text between the anchors (inclusive).
	id           string
	ordinal      int // Telling rank within this batch.
	participants []parsedParticipant
}

type parsedScenes struct {
	scenes    []parsedScene
	relations []parsedRelation
	lo, hi    int
}

func sceneIDFor(analysisID, anchorToken string, passage *evidence.Passage, anchorOffset, ordinal int) (string, error) {
	if strings.TrimSpace(analysisID) == "" || passage == nil || ordinal < 0 || anchorOffset < 0 {
		return "", scenesErr("scene id anchor inputs")
	}
	norm, err := normalizedMatch(anchorToken)
	if err != nil || norm == "" {
		return "", scenesErr("scene id anchor token")
	}
	sum := identityHash(analysisID, "scene",
		fmt.Sprintf("%d:%d", passage.Chapter, passage.Normalized.Start+anchorOffset), norm)
	id := "scene_" + sum[:32]
	if ordinal > 0 {
		id = fmt.Sprintf("%s_%d", id, ordinal)
	}
	return id, nil
}

// SceneID derives a scene ID from its start anchor passage and the
// anchor token's occurrence within the start quote.
func SceneID(analysisID, anchorToken string, passage *evidence.Passage, anchorOffset, ordinal int) (string, error) {
	return sceneIDFor(analysisID, anchorToken, passage, anchorOffset, ordinal)
}

// sceneSpanText renders the normalized source text between a scene's
// start and end passages (inclusive) for location grounding.
func sceneSpanText(doc *ingest.Document, startP, endP *evidence.Passage) (string, error) {
	var b strings.Builder
	for ord := startP.Chapter; ord <= endP.Chapter; ord++ {
		var ch *ingest.Chapter
		for i := range doc.Chapters {
			if doc.Chapters[i].Ordinal == ord {
				ch = &doc.Chapters[i]
				break
			}
		}
		if ch == nil {
			return "", scenesErr("scene chapter %d not in document", ord)
		}
		text, err := doc.Normalize(ch.Range)
		if err != nil {
			return "", err
		}
		lo, hi := 0, len(text.Value)
		if ord == startP.Chapter {
			lo = startP.Normalized.Start
		}
		if ord == endP.Chapter {
			hi = endP.Normalized.End
		}
		if lo < 0 || hi < lo || hi > len(text.Value) {
			return "", scenesErr("scene span offsets")
		}
		b.WriteString(text.Value[lo:hi])
		b.WriteString(" ")
	}
	return b.String(), nil
}

// charGroundedIn reports whether the character's canonical name or
// any alias occurs as word-boundary tokens in text.
func charGroundedIn(text string, c regChar) bool {
	if ok, _, err := containsWords(text, c.Name); err == nil && ok {
		return true
	}
	for _, alias := range c.Aliases {
		if ok, _, err := containsWords(text, alias); err == nil && ok {
			return true
		}
	}
	return false
}

// scenesErr attributes a scenes-stage validation failure to its stage.
func scenesErr(format string, args ...any) error {
	return stageFieldErr(ScenesStageName, format, args...)
}

// parseScenesCandidate validates a raw or rebased candidate against
// the caller's registry and the document inside the limit and
// range. It is pure and runs identically on maker, cache-hit and
// recovery paths. Error messages name positions and local keys only.
// keepEmpty keeps a scene whose quotes resolve but whose participants all
// failed grounding. It is set when reading a long book in parts, where the
// cast is small against the text and a scene can name nobody in it.
func parseScenesCandidate(analysisID string, reg sceneRegistry, doc *ingest.Document, through, lo, hi int, keepEmpty bool, raw []byte) (parsedScenes, candScenes, evidence.Counts, error) {
	var empty parsedScenes
	var emptyCand candScenes
	var counts evidence.Counts
	if doc == nil || strings.TrimSpace(analysisID) == "" || through < 1 || through > len(doc.Chapters) ||
		lo < 1 || hi < lo || hi > through {
		return empty, emptyCand, counts, scenesErr("document, limit or range")
	}
	var cand candScenes
	if err := jsonv2.Unmarshal(raw, &cand, jsonv2.RejectUnknownMembers(true)); err != nil {
		return empty, emptyCand, counts, scenesErr("malformed scenes candidate")
	}
	if cand.Scenes == nil || cand.Relations == nil {
		return empty, emptyCand, counts, scenesErr("missing scenes arrays")
	}
	if len(cand.Scenes) == 0 {
		return empty, emptyCand, counts, scenesErr("scenes size out of bounds")
	}
	// Items past a cap are cut off rather than failing the answer.
	if len(cand.Scenes) > MaxScenes {
		cand.Scenes = cand.Scenes[:MaxScenes]
	}
	if len(cand.Relations) > MaxRelations {
		cand.Relations = cand.Relations[:MaxRelations]
	}

	resolve := func(quote string, chapter int, before, after string) (*evidence.Passage, error) {
		if chapter < 0 || chapter > through {
			counts.Rejected++
			return nil, scenesErr("chapter hint out of range")
		}
		res, err := evidence.Resolve(doc, through, evidence.Candidate{
			Quote: quote, Chapter: chapter, Before: before, After: after,
		})
		if err != nil {
			counts.Rejected++
			return nil, scenesErr("evidence resolution failed")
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
			return nil, scenesErr("quote is %s inside the limit", res.Status)
		}
		if res.Passage.Chapter < lo || res.Passage.Chapter > hi {
			return nil, scenesErr("quote outside the requested range")
		}
		return res.Passage, nil
	}

	// One faulty scene costs only that scene: a scene whose quotes do
	// not resolve, whose anchors contradict each other, or that keeps
	// no grounded participant is dropped, and so is any relation tied
	// to it. A participant the registry does not know, or who is not
	// named inside the scene, is left out; an unstated location is
	// recorded as "". Nothing enters without its quotes resolving.
	sceneKeys := make(map[string]int, len(cand.Scenes))
	var scenes []parsedScene
	for i := range cand.Scenes {
		s := &cand.Scenes[i]
		if !validKey(s.Key) {
			continue
		}
		if _, dup := sceneKeys[s.Key]; dup {
			continue
		}
		sceneKeys[s.Key] = i
		location := strings.TrimSpace(s.Location)
		if len(s.Location) > maxNameBytes ||
			len(s.StartQuote) > maxQuoteBytes || len(s.StartBefore) > maxAnchorBytes || len(s.StartAfter) > maxAnchorBytes ||
			len(s.EndQuote) > maxQuoteBytes || len(s.EndBefore) > maxAnchorBytes || len(s.EndAfter) > maxAnchorBytes ||
			s.Participants == nil {
			continue
		}
		s.Location = location
		startP, err := resolve(s.StartQuote, s.StartChapter, s.StartBefore, s.StartAfter)
		if err != nil {
			continue
		}
		endP, err := resolve(s.EndQuote, s.EndChapter, s.EndBefore, s.EndAfter)
		if err != nil {
			continue
		}
		// The range must not contradict itself: the end anchor may
		// not precede the start anchor, the span must be
		// non-degenerate, and the two anchor passages must not
		// overlap unless they are the identical passage (a
		// one-quote scene, documented as allowed).
		if endP.Chapter < startP.Chapter || endP.Original.Start < startP.Original.Start ||
			!(startP.Original.Start < endP.Original.End) {
			continue
		}
		if anchorOf(startP) != anchorOf(endP) &&
			startP.Original.Start < endP.Original.End && endP.Original.Start < startP.Original.End {
			continue
		}
		span, err := sceneSpanText(doc, startP, endP)
		if err != nil {
			continue
		}
		// Location grounding: a stated location must occur
		// (word-boundary tokens) inside the scene span itself.
		// "" records that the scene states no place verbatim. This
		// is stricter than the documented paraphrase rule for
		// titles; locations are never paraphrased in this layer.
		if location != "" {
			ok, _, err := containsWords(span, location)
			if err != nil || !ok {
				s.Location = ""
			}
		}
		ps := parsedScene{cand: *s, startPassage: startP, endPassage: endP, span: span}
		seen := make(map[string]bool, len(s.Participants))
		keptParts := make([]candParticipant, 0, len(s.Participants))
		for _, part := range s.Participants {
			part.CharacterRef = cleanRef(part.CharacterRef)
			idx, ok := reg.charByRef[part.CharacterRef]
			if !ok || !sceneRoles[part.Role] || seen[part.CharacterRef] {
				continue
			}
			seen[part.CharacterRef] = true
			// Participant grounding (all roles): the character's
			// canonical name or an alias must occur token-wise in
			// the scene span. Zero-support presence — a character
			// whose name never appears in the scene at all — is
			// rejected rather than recorded. Residual: a character
			// who IS named in the span but mislabelled present
			// instead of mention cannot be detected in Go; roles
			// remain cited readings of the passage.
			if !charGroundedIn(span, reg.chars[idx]) {
				continue
			}
			keptParts = append(keptParts, part)
			ps.participants = append(ps.participants, parsedParticipant{char: reg.chars[idx], role: part.Role})
		}
		if len(ps.participants) == 0 && !keepEmpty {
			continue
		}
		s.Participants = keptParts
		ps.cand = *s
		scenes = append(scenes, ps)
	}

	// Telling order and non-overlap: sort by start position, rank,
	// and reject any scene starting before the previous scene's
	// end. Adjacent ranges (start == previous end) are allowed.
	order := make([]int, len(scenes))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := scenes[order[a]], scenes[order[b]]
		if x.startPassage.Chapter != y.startPassage.Chapter {
			return x.startPassage.Chapter < y.startPassage.Chapter
		}
		if x.startPassage.Original.Start != y.startPassage.Original.Start {
			return x.startPassage.Original.Start < y.startPassage.Original.Start
		}
		if x.endPassage.Original.End != y.endPassage.Original.End {
			return x.endPassage.Original.End < y.endPassage.Original.End
		}
		return x.cand.Key < y.cand.Key
	})
	// A scene starting before the previous kept scene ends, or
	// overlapping a scene already recorded at this limit, is dropped.
	kept := make([]parsedScene, 0, len(scenes))
	for _, idx := range order {
		sc := scenes[idx]
		if n := len(kept); n > 0 && sc.startPassage.Original.Start < kept[n-1].endPassage.Original.End {
			continue
		}
		clash := false
		for _, ex := range reg.existing {
			if ex.StartPassage == nil || ex.EndPassage == nil {
				continue
			}
			if anchorOf(ex.StartPassage) == anchorOf(sc.startPassage) && anchorOf(ex.EndPassage) == anchorOf(sc.endPassage) {
				continue
			}
			if sc.startPassage.Original.Start < ex.EndPassage.Original.End &&
				ex.StartPassage.Original.Start < sc.endPassage.Original.End {
				clash = true
				break
			}
		}
		if clash {
			continue
		}
		sc.ordinal = len(kept)
		kept = append(kept, sc)
	}
	scenes = kept
	if len(scenes) == 0 {
		return empty, emptyCand, counts, scenesErr("no scene in the answer could be grounded")
	}
	order = make([]int, len(scenes))
	for i := range order {
		order[i] = i
	}

	// Mint scene IDs in telling order from the start anchor.
	seedCounts := make(map[string]int)
	existingByID := make(map[string]store.StoredScene, len(reg.existing))
	for _, es := range reg.existing {
		existingByID[es.ID] = es
	}
	identicalReplay := make(map[string]bool)
	for _, idx := range order {
		ps := &scenes[idx]
		token, off, err := firstTokenOffset(ps.cand.StartQuote)
		if err != nil {
			return empty, emptyCand, counts, scenesErr("scene %q: %v", ps.cand.Key, err)
		}
		base, err := sceneIDFor(analysisID, token, ps.startPassage, off, 0)
		if err != nil {
			return empty, emptyCand, counts, fmt.Errorf("scene %q: %w", ps.cand.Key, err)
		}
		ord := seedCounts[base]
		seedCounts[base]++
		if ord > 0 {
			ps.id = fmt.Sprintf("%s_%d", base, ord)
		} else {
			ps.id = base
		}
		if ex, ok := existingByID[ps.id]; ok {
			identical := ex.LocalKey == ps.cand.Key && ex.Ordinal == ps.ordinal &&
				ex.Location == ps.cand.Location &&
				ex.StartPassage != nil && ex.EndPassage != nil &&
				anchorOf(ex.StartPassage) == anchorOf(ps.startPassage) &&
				anchorOf(ex.EndPassage) == anchorOf(ps.endPassage) &&
				len(ex.Participants) == len(ps.participants)
			if identical {
				for j, p := range ex.Participants {
					pp := ps.participants[j]
					if p.CharacterID != pp.char.ID || p.Role != pp.role || p.Ordinal != j {
						identical = false
						break
					}
				}
			}
			if !identical {
				return empty, emptyCand, counts, scenesErr("scene %q collides with a differently recorded scene", ps.cand.Key)
			}
			identicalReplay[ps.id] = true
		}
	}

	// Cross-batch overlap (pre-commit): a new scene may not overlap
	// any non-identical scene already recorded at this limit, using
	// the same absolute original-offset arithmetic as the store.
	// Identical replays are exempt (their interval is the stored
	// one). Rejecting here fails the stage before anything commits,
	// instead of poisoning a second committed projection that the
	// store would only reject after publication.
	for i := range scenes {
		ps := &scenes[i]
		if identicalReplay[ps.id] {
			continue
		}
		for _, ex := range reg.existing {
			if ex.ID == ps.id || ex.StartPassage == nil || ex.EndPassage == nil {
				continue
			}
			if ps.startPassage.Original.Start < ex.EndPassage.Original.End &&
				ex.StartPassage.Original.Start < ps.endPassage.Original.End {
				return empty, emptyCand, counts, scenesErr("scene %q overlaps a previously recorded scene", ps.cand.Key)
			}
		}
	}

	sceneByKey := make(map[string]*parsedScene, len(scenes))
	for i := range scenes {
		sceneByKey[scenes[i].cand.Key] = &scenes[i]
	}
	relations, err := parseRelationsCandidate(analysisID, reg, sceneByKey, cand.Relations, resolve)
	if err != nil {
		// Counts from the shared resolver are still reported by
		// the caller through counts; keep the wrapping error.
		return empty, emptyCand, counts, err
	}

	return parsedScenes{scenes: scenes, relations: relations, lo: lo, hi: hi}, cand, counts, nil
}

// --- Published projection ---

type PublishedSceneParticipant struct {
	Ref          string `json:"ref"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	FirstChapter int    `json:"first_chapter"`
	Role         string `json:"role"`
}

type PublishedScene struct {
	ID               string                      `json:"id"`
	LocalKey         string                      `json:"local_key"`
	Ordinal          int                         `json:"ordinal"`
	Location         string                      `json:"location"`
	StartChapter     int                         `json:"start_chapter"`
	StartChapterHint int                         `json:"start_chapter_hint"`
	StartQuote       string                      `json:"start_quote"`
	StartBefore      string                      `json:"start_before"`
	StartAfter       string                      `json:"start_after"`
	StartAnchor      EvidenceAnchor              `json:"start_anchor"`
	EndChapter       int                         `json:"end_chapter"`
	EndChapterHint   int                         `json:"end_chapter_hint"`
	EndQuote         string                      `json:"end_quote"`
	EndBefore        string                      `json:"end_before"`
	EndAfter         string                      `json:"end_after"`
	EndAnchor        EvidenceAnchor              `json:"end_anchor"`
	Participants     []PublishedSceneParticipant `json:"participants"`
}

// PublishedScenes is the projection committed by analysis.Stages
// for the scenes stage. Through is the effective limit (0 whole).
type PublishedScenes struct {
	Through   int                 `json:"through_chapter"`
	Scenes    []PublishedScene    `json:"scenes"`
	Relations []PublishedRelation `json:"relations"`
}

func buildPublishedScenes(parsed parsedScenes, effectiveThrough int) PublishedScenes {
	pub := PublishedScenes{
		Through:   effectiveThrough,
		Scenes:    []PublishedScene{},
		Relations: []PublishedRelation{},
	}
	for _, ps := range parsed.scenes {
		psPub := PublishedScene{
			ID: ps.id, LocalKey: ps.cand.Key, Ordinal: ps.ordinal, Location: ps.cand.Location,
			StartChapter: ps.startPassage.Chapter, StartChapterHint: ps.cand.StartChapter,
			StartQuote: ps.cand.StartQuote, StartBefore: ps.cand.StartBefore, StartAfter: ps.cand.StartAfter,
			StartAnchor: anchorOf(ps.startPassage),
			EndChapter:  ps.endPassage.Chapter, EndChapterHint: ps.cand.EndChapter,
			EndQuote: ps.cand.EndQuote, EndBefore: ps.cand.EndBefore, EndAfter: ps.cand.EndAfter,
			EndAnchor:    anchorOf(ps.endPassage),
			Participants: []PublishedSceneParticipant{},
		}
		for _, p := range ps.participants {
			psPub.Participants = append(psPub.Participants, PublishedSceneParticipant{
				Ref: p.char.Ref, ID: p.char.ID, Name: p.char.Name, FirstChapter: p.char.FirstChapter, Role: p.role,
			})
		}
		pub.Scenes = append(pub.Scenes, psPub)
	}
	for _, pr := range parsed.relations {
		pub.Relations = append(pub.Relations, publishedRelationFromParsed(pr))
	}
	return pub
}

// publishedScenesToCandidateRaw converts published bytes back to a
// candidate through the maker registry references stored in the
// projection, without caller-specific checks (see
// parsePublishedScenes for the strict direction).
func publishedScenesToCandidateRaw(pub PublishedScenes) (candScenes, error) {
	var empty candScenes
	if pub.Scenes == nil || pub.Relations == nil {
		return empty, scenesErr("published scenes shape")
	}
	cand := candScenes{
		Scenes:    make([]candScene, 0, len(pub.Scenes)),
		Relations: make([]candRelation, 0, len(pub.Relations)),
	}
	for _, s := range pub.Scenes {
		if s.ID == "" || s.Participants == nil {
			return empty, scenesErr("published scene shape")
		}
		cs := candScene{
			Key: s.LocalKey, Location: s.Location,
			StartQuote: s.StartQuote, StartChapter: s.StartChapterHint,
			StartBefore: s.StartBefore, StartAfter: s.StartAfter,
			EndQuote: s.EndQuote, EndChapter: s.EndChapterHint,
			EndBefore: s.EndBefore, EndAfter: s.EndAfter,
			Participants: []candParticipant{},
		}
		for _, p := range s.Participants {
			cs.Participants = append(cs.Participants, candParticipant{CharacterRef: p.Ref, Role: p.Role})
		}
		cand.Scenes = append(cand.Scenes, cs)
	}
	for _, r := range pub.Relations {
		if r.ID == "" {
			return empty, scenesErr("published relation shape")
		}
		sceneKey := r.SceneLocalKey
		if r.SceneID != "" && sceneKey == "" {
			return empty, scenesErr("published relation scene shape")
		}
		cand.Relations = append(cand.Relations, candRelation{
			Key: r.LocalKey, FromRef: r.FromRef, ToRef: r.ToRef,
			Kind: r.Kind, Direction: r.Direction, SceneKey: sceneKey,
			Chapter: r.ChapterHint, Quote: r.Quote, Before: r.Before, After: r.After,
		})
	}
	return cand, nil
}

// publishedScenesToCandidate is the lenient Transform direction: it
// maps a maker's published refs onto THIS caller's registry by
// content only — stored reference plus name/first-chapter, falling
// back to a unique name+first-chapter match. Salted IDs are never
// used as a lookup key.
func publishedScenesToCandidate(pub PublishedScenes, reg sceneRegistry) (candScenes, error) {
	cand, err := publishedScenesToCandidateRaw(pub)
	if err != nil {
		return cand, err
	}
	mapChar := func(ref, name string, firstChapter int) (string, error) {
		if idx, ok := reg.charByRef[ref]; ok && reg.chars[idx].Name == name {
			return ref, nil
		}
		var match string
		count := 0
		for _, c := range reg.chars {
			if c.Name == name && c.FirstChapter == firstChapter {
				match = c.Ref
				count++
			}
		}
		if count == 1 {
			return match, nil
		}
		return "", scenesErr("published character %q cannot be rebased", ref)
	}
	for i, s := range pub.Scenes {
		for j, p := range s.Participants {
			ref, err := mapChar(p.Ref, p.Name, p.FirstChapter)
			if err != nil {
				return candScenes{}, err
			}
			cand.Scenes[i].Participants[j].CharacterRef = ref
		}
	}
	for i, r := range pub.Relations {
		fromRef, err := mapChar(r.FromRef, r.FromName, r.FromFirstChapter)
		if err != nil {
			return candScenes{}, err
		}
		toRef, err := mapChar(r.ToRef, r.ToName, r.ToFirstChapter)
		if err != nil {
			return candScenes{}, err
		}
		cand.Relations[i].FromRef = fromRef
		cand.Relations[i].ToRef = toRef
	}
	return cand, nil
}

// parsePublishedScenes strictly validates committed scenes bytes
// for this caller: through must match, the candidate rebuilt
// through stored refs must re-validate end to end, and every
// published ID, anchor and resolved reference must match the
// values re-derived for this analysis.
func parsePublishedScenes(analysisID string, reg sceneRegistry, doc *ingest.Document, through, effectiveThrough, lo, hi int, keepEmpty bool, raw []byte) (parsedScenes, candScenes, evidence.Counts, error) {
	var empty parsedScenes
	var emptyCand candScenes
	var counts evidence.Counts
	var pub PublishedScenes
	if err := jsonv2.Unmarshal(raw, &pub, jsonv2.RejectUnknownMembers(true)); err != nil {
		return empty, emptyCand, counts, scenesErr("malformed published scenes")
	}
	if pub.Through != effectiveThrough {
		return empty, emptyCand, counts, scenesErr("published scenes through does not match caller effective through")
	}
	conv, err := publishedScenesToCandidateRaw(pub)
	if err != nil {
		return empty, emptyCand, counts, err
	}
	rawCand, err := json.Marshal(conv)
	if err != nil {
		return empty, emptyCand, counts, scenesErr("candidate rebuild")
	}
	parsed, cand2, counts2, err := parseScenesCandidate(analysisID, reg, doc, through, lo, hi, keepEmpty, rawCand)
	if err != nil {
		return empty, emptyCand, counts2, err
	}
	counts = counts2
	if len(parsed.scenes) != len(pub.Scenes) || len(parsed.relations) != len(pub.Relations) {
		return empty, emptyCand, counts, scenesErr("published scenes size mismatch")
	}
	byKey := make(map[string]parsedScene, len(parsed.scenes))
	for _, ps := range parsed.scenes {
		byKey[ps.cand.Key] = ps
	}
	for _, psPub := range pub.Scenes {
		ps, ok := byKey[psPub.LocalKey]
		if !ok {
			return empty, emptyCand, counts, scenesErr("published scene id or anchor mismatch")
		}
		if ps.id != psPub.ID || ps.ordinal != psPub.Ordinal || ps.cand.Location != psPub.Location ||
			ps.startPassage.Chapter != psPub.StartChapter || anchorOf(ps.startPassage) != psPub.StartAnchor ||
			ps.endPassage.Chapter != psPub.EndChapter || anchorOf(ps.endPassage) != psPub.EndAnchor ||
			len(ps.participants) != len(psPub.Participants) {
			return empty, emptyCand, counts, scenesErr("published scene id or anchor mismatch")
		}
		for j, p := range psPub.Participants {
			pp := ps.participants[j]
			if p.Ref != pp.char.Ref || p.ID != pp.char.ID || p.Name != pp.char.Name ||
				p.FirstChapter != pp.char.FirstChapter || p.Role != pp.role {
				return empty, emptyCand, counts, scenesErr("published scene participant mismatch")
			}
		}
	}
	for i, prPub := range pub.Relations {
		pr := parsed.relations[i]
		if pr.id != prPub.ID || pr.from.ID != prPub.FromID || pr.to.ID != prPub.ToID ||
			pr.from.Ref != prPub.FromRef || pr.to.Ref != prPub.ToRef ||
			pr.from.Name != prPub.FromName || pr.to.Name != prPub.ToName ||
			pr.cand.Kind != prPub.Kind || pr.cand.Direction != prPub.Direction ||
			pr.sceneID != prPub.SceneID || pr.sceneLocal != prPub.SceneLocalKey ||
			pr.effectiveChapter != prPub.Chapter || anchorOf(pr.passage) != prPub.Anchor {
			return empty, emptyCand, counts, scenesErr("published relation id, anchor or refs mismatch")
		}
	}
	return parsed, cand2, counts, nil
}

// isPublishedScenes tells committed projection bytes, which name their
// through and give scenes IDs, from a raw model reply.
func isPublishedScenes(raw []byte) bool {
	var probe struct {
		Through *int `json:"through_chapter"`
		Scenes  []struct {
			ID string `json:"id"`
		} `json:"scenes"`
	}
	return json.Unmarshal(raw, &probe) == nil &&
		(probe.Through != nil || (len(probe.Scenes) > 0 && probe.Scenes[0].ID != ""))
}

// transformScenes is the Spec.Transform for the scenes stage: raw
// model candidates pass through parse; already-published bytes are
// rebased leniently onto this caller and re-emitted as published
// bytes for this caller.
func transformScenes(analysisID string, reg sceneRegistry, doc *ingest.Document, through, lo, hi, effectiveThrough int, keepEmpty bool, raw []byte) ([]byte, error) {
	published := isPublishedScenes(raw)
	var parsed parsedScenes
	var err error
	if published {
		var pub PublishedScenes
		if err := jsonv2.Unmarshal(raw, &pub, jsonv2.RejectUnknownMembers(true)); err != nil {
			return nil, scenesErr("malformed published scenes")
		}
		conv, convErr := publishedScenesToCandidate(pub, reg)
		if convErr != nil {
			return nil, convErr
		}
		rawCand, mErr := json.Marshal(conv)
		if mErr != nil {
			return nil, scenesErr("candidate rebuild")
		}
		parsed, _, _, err = parseScenesCandidate(analysisID, reg, doc, through, lo, hi, keepEmpty, rawCand)
	} else {
		parsed, _, _, err = parseScenesCandidate(analysisID, reg, doc, through, lo, hi, keepEmpty, raw)
	}
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(buildPublishedScenes(parsed, effectiveThrough))
	if err != nil {
		return nil, scenesErr("published scenes marshal")
	}
	return out, nil
}

// recordFromParsedScenes builds the store record for one parsed
// stage. Scene ordinals are the telling ranks assigned during
// parsing; relation ordinals are candidate order.
func recordFromParsedScenes(parsed parsedScenes, stageRevision int64) store.ScenesRecord {
	rec := store.ScenesRecord{
		StageRevision: stageRevision,
		Scenes:        make([]store.SceneRecord, 0, len(parsed.scenes)),
		Relations:     make([]store.RelationRecord, 0, len(parsed.relations)),
	}
	for _, ps := range parsed.scenes {
		sr := store.SceneRecord{
			StableID: ps.id, LocalKey: ps.cand.Key, Ordinal: ps.ordinal, Location: ps.cand.Location,
			StartEvidence: evidence.Candidate{Quote: ps.cand.StartQuote, Chapter: ps.cand.StartChapter, Before: ps.cand.StartBefore, After: ps.cand.StartAfter},
			EndEvidence:   evidence.Candidate{Quote: ps.cand.EndQuote, Chapter: ps.cand.EndChapter, Before: ps.cand.EndBefore, After: ps.cand.EndAfter},
			Participants:  make([]store.SceneParticipantRecord, 0, len(ps.participants)),
		}
		for j, p := range ps.participants {
			sr.Participants = append(sr.Participants, store.SceneParticipantRecord{
				CharacterID: p.char.ID, Role: p.role, Ordinal: j,
			})
		}
		rec.Scenes = append(rec.Scenes, sr)
	}
	for i, pr := range parsed.relations {
		rec.Relations = append(rec.Relations, store.RelationRecord{
			StableID: pr.id, LocalKey: pr.cand.Key, Ordinal: i,
			FromCharacterID: pr.from.ID, ToCharacterID: pr.to.ID,
			Kind: pr.cand.Kind, Direction: pr.cand.Direction,
			SceneID: pr.sceneID, Chapter: pr.effectiveChapter,
			Evidence: evidence.Candidate{Quote: pr.cand.Quote, Chapter: pr.cand.Chapter, Before: pr.cand.Before, After: pr.cand.After},
		})
	}
	return rec
}

func sceneViewFromStored(sc store.StoredScene, names map[string]string) SceneView {
	v := SceneView{
		ID: sc.ID, LocalKey: sc.LocalKey, Ordinal: sc.Ordinal, Location: sc.Location,
		Chapter: sc.StartChapter, StartChapter: sc.StartChapter, EndChapter: sc.EndChapter,
		StartEvidenceID: sc.StartEvidenceID, StartPassage: sc.StartPassage,
		EndEvidenceID: sc.EndEvidenceID, EndPassage: sc.EndPassage,
		Participants: []SceneParticipantView{},
	}
	if sc.StartPassage != nil {
		v.StartQuote = sc.StartPassage.Highlight
	}
	if sc.EndPassage != nil {
		v.EndQuote = sc.EndPassage.Highlight
	}
	for _, p := range sc.Participants {
		v.Participants = append(v.Participants, SceneParticipantView{
			CharacterID: p.CharacterID, CharacterName: names[p.CharacterID], Role: p.Role,
		})
	}
	return v
}

// validStoredScenes revalidates stored scenes and transitions
// against the CURRENT cast at one limit: a scene survives only if
// every participant is a current cast character (a scene with no
// participants survives, since there is nothing to dangle), its
// anchors are ordered, and it does not overlap an earlier surviving
// scene; a transition survives only if both parties are current cast
// characters and its effective scene survives. Read paths fail
// closed on rows that fail this check — a dangling row left by any
// cast change outside UpsertCast's invalidation is never surfaced.
func validStoredScenes(ov Overview, stored store.StoredScenes) store.StoredScenes {
	charIDs := make(map[string]bool, len(ov.Characters))
	for _, c := range ov.Characters {
		charIDs[c.ID] = true
	}
	out := store.StoredScenes{
		Through: stored.Through,
		Scenes:  []store.StoredScene{}, Relations: []store.StoredRelation{},
	}
	keptScenes := make(map[string]bool)
	lastEnd := -1 << 30
	sorted := append([]store.StoredScene(nil), stored.Scenes...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.StartChapter != b.StartChapter {
			return a.StartChapter < b.StartChapter
		}
		an, bn := 0, 0
		if a.StartPassage != nil {
			an = a.StartPassage.Original.Start
		}
		if b.StartPassage != nil {
			bn = b.StartPassage.Original.Start
		}
		if an != bn {
			return an < bn
		}
		return a.ID < b.ID
	})
	for _, sc := range sorted {
		// A scene with no participants is kept: its anchors are verified and
		// it names no cast member, so there is nothing to dangle.
		if sc.StartPassage == nil || sc.EndPassage == nil {
			continue
		}
		if sc.EndPassage.Chapter < sc.StartPassage.Chapter ||
			sc.EndPassage.Original.Start < sc.StartPassage.Original.Start ||
			!(sc.StartPassage.Original.Start < sc.EndPassage.Original.End) {
			continue
		}
		// Overlapping anchor passages survive only when identical
		// (a one-quote scene); partial overlaps are dropped.
		if anchorOf(sc.StartPassage) != anchorOf(sc.EndPassage) &&
			sc.StartPassage.Original.Start < sc.EndPassage.Original.End &&
			sc.EndPassage.Original.Start < sc.StartPassage.Original.End {
			continue
		}
		if sc.StartPassage.Original.Start < lastEnd {
			continue // Overlaps an earlier surviving scene.
		}
		ok := true
		for _, p := range sc.Participants {
			if !charIDs[p.CharacterID] || !sceneRoles[p.Role] {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		keptScenes[sc.ID] = true
		lastEnd = sc.EndPassage.Original.End
		out.Scenes = append(out.Scenes, sc)
	}
	for _, r := range stored.Relations {
		if !charIDs[r.FromCharacterID] || !charIDs[r.ToCharacterID] {
			continue
		}
		if r.SceneID != "" && !keptScenes[r.SceneID] {
			continue
		}
		if !store.ValidRelationKindDirection(r.Kind, r.Direction) {
			continue
		}
		out.Relations = append(out.Relations, r)
	}
	return out
}

// loadScenesAt is the shared read path: normalize the limit, resolve
// the cast at that limit, heal the scenes layer from any committed
// projections (no provider call), and revalidate the stored layer
// against the current cast.
func (s *Service) loadScenesAt(ctx context.Context, owner, analysisID string, through int) (Overview, store.StoredScenes, int, int, error) {
	effective, workID, err := s.normalizeThrough(ctx, owner, analysisID, through)
	if err != nil {
		return Overview{}, store.StoredScenes{}, 0, 0, err
	}
	ov, err := s.Get(ctx, owner, analysisID, through)
	if err != nil {
		return Overview{}, store.StoredScenes{}, 0, 0, err
	}
	throughResolved, err := s.throughResolvedFor(ctx, owner, effective, workID)
	if err != nil {
		return Overview{}, store.StoredScenes{}, 0, 0, err
	}
	_ = s.healScenes(ctx, owner, analysisID, through, effective, throughResolved, workID)
	stored, err := s.db.Scenes(ctx, owner, analysisID, effective)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			stored = store.StoredScenes{Through: effective, Scenes: []store.StoredScene{}, Relations: []store.StoredRelation{}}
		} else {
			return Overview{}, store.StoredScenes{}, 0, 0, err
		}
	}
	return ov, validStoredScenes(ov, stored), effective, throughResolved, nil
}

// ListScenes returns every valid recorded scene at the caller's
// limit in telling order. Through MUST be derived from the caller's
// session scope (see Get). A missing or foreign layer at an owned
// analysis with a cast returns empty; restricted queries never
// surface scenes beyond the limit because the layer is recorded
// per limit. No provider call is made beyond provider-free healing.
func (s *Service) ListScenes(ctx context.Context, owner, analysisID string, through int) ([]SceneView, error) {
	if s == nil || s.db == nil {
		return nil, store.ErrInvalid
	}
	ov, stored, _, _, err := s.loadScenesAt(ctx, owner, analysisID, through)
	if err != nil {
		return nil, err
	}
	names := charNames(ov)
	out := make([]SceneView, 0, len(stored.Scenes))
	for i, sc := range stored.Scenes {
		// Ordinal is the read-time global telling rank at this
		// limit; the stored ordinal is batch-local and batches
		// extracted over split ranges would otherwise collide.
		v := sceneViewFromStored(sc, names)
		v.Ordinal = i
		out = append(out, v)
	}
	return out, nil
}

// Scene resolves one published scene ID within its analysis and
// limit. Through MUST be session-derived (see Get). Foreign,
// unknown, other-limit and invalidated scene IDs are
// store.ErrNotFound, indistinguishable.
func (s *Service) Scene(ctx context.Context, owner, analysisID string, through int, id string) (SceneView, error) {
	if s == nil || s.db == nil {
		return SceneView{}, store.ErrInvalid
	}
	if strings.TrimSpace(id) == "" {
		return SceneView{}, store.ErrNotFound
	}
	ov, stored, _, _, err := s.loadScenesAt(ctx, owner, analysisID, through)
	if err != nil {
		return SceneView{}, err
	}
	names := charNames(ov)
	for i, sc := range stored.Scenes {
		if sc.ID == id {
			v := sceneViewFromStored(sc, names)
			v.Ordinal = i // Read-time global rank (see ListScenes).
			return v, nil
		}
	}
	return SceneView{}, store.ErrNotFound
}

// Meetings returns the scenes at the caller's limit where the named
// character is physically present (role "present") — never scenes
// where the character is merely mentioned or recollected, so a
// character talked about in a scene gains no meeting from it.
// Through MUST be session-derived (see Get). A character absent
// from the cast at this limit is store.ErrNotFound.
func (s *Service) Meetings(ctx context.Context, owner, analysisID string, through int, characterID string) ([]SceneView, error) {
	if s == nil || s.db == nil {
		return nil, store.ErrInvalid
	}
	if strings.TrimSpace(characterID) == "" {
		return nil, store.ErrNotFound
	}
	ov, stored, _, _, err := s.loadScenesAt(ctx, owner, analysisID, through)
	if err != nil {
		return nil, err
	}
	names := charNames(ov)
	if _, ok := names[characterID]; !ok {
		return nil, store.ErrNotFound
	}
	out := []SceneView{}
	for i, sc := range stored.Scenes {
		for _, p := range sc.Participants {
			if p.CharacterID == characterID && p.Role == RolePresent {
				v := sceneViewFromStored(sc, names)
				v.Ordinal = i // Read-time global rank (see ListScenes).
				out = append(out, v)
				break
			}
		}
	}
	return out, nil
}

// RunScenes extracts (or replays) one bounded scenes stage. The
// cast registry is the same-limit published cast; the provider
// receives only the permitted prefix plus the registry/task text
// appended after it.
func (s *Service) RunScenes(ctx context.Context, owner, analysisID, sessionID string, req ScenesRequest) (ScenesResult, error) {
	if s == nil || s.db == nil || s.stages == nil || s.reader == nil ||
		strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || strings.TrimSpace(sessionID) == "" {
		return ScenesResult{}, store.ErrInvalid
	}
	v, err := s.reader.Open(ctx, owner, sessionID)
	if err != nil {
		return ScenesResult{}, err
	}
	defer v.Close()
	scope := v.Scope()
	snap, err := s.db.Snapshot(ctx, owner, analysisID)
	if err != nil {
		return ScenesResult{}, err
	}
	if snap.WorkID != scope.WorkID {
		return ScenesResult{}, store.ErrInvalid
	}
	prompt, err := v.Prompt(nil)
	if err != nil {
		return ScenesResult{}, err
	}
	doc, err := s.db.Document(ctx, owner, scope.WorkID)
	if err != nil {
		return ScenesResult{}, err
	}
	chapters, err := v.ReadingChapters()
	if err != nil {
		return ScenesResult{}, err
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
		return ScenesResult{}, err
	}
	storedScenes, err := s.db.Scenes(ctx, owner, analysisID, effective)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			storedScenes = store.StoredScenes{Scenes: []store.StoredScene{}, Relations: []store.StoredRelation{}}
		} else {
			return ScenesResult{}, err
		}
	}
	lo, hi := req.RangeLo, req.RangeHi
	if lo == 0 {
		lo = 1
	}
	if hi == 0 {
		hi = throughResolved
	}
	if lo < 1 || hi < lo || hi > throughResolved {
		return ScenesResult{}, store.ErrInvalid
	}

	reg := buildSceneRegistry(ov, storedScenes.Scenes, storedScenes.Relations)
	keepEmpty := false
	spec := s.scenesSpec(analysisID, scope, reg, doc, throughResolved, effective, lo, hi, keepEmpty, prompt.Source,
		ScenesStageName, ScenesStageVersion)
	if need, err := s.needsParts(spec); err != nil {
		return ScenesResult{}, err
	} else if need {
		// A text this long is read in parts: the cast is small against
		// it, so a scene whose quotes resolve but whose cast names all
		// fail grounding is kept rather than lost.
		keepEmpty = true
		spec = s.scenesSpec(analysisID, scope, reg, doc, throughResolved, effective, lo, hi, keepEmpty, prompt.Source,
			ScenesStageName, ScenesStageVersion)
		parts, err := s.partsFor(v, lo, hi)
		switch {
		case err == nil && len(parts) > 1:
			return s.runScenesParts(v, owner, analysisID, reg, doc, ov, effective, throughResolved, parts)
		case err == nil && len(parts) == 1:
			spec.Source = parts[0].Source
			spec.TaskText = partNote(1, 1, parts[0].Span) + spec.TaskText
		case err != nil && !errors.Is(err, savant.ErrOversize):
			return ScenesResult{}, err
		}
	}

	measureJobID, callsBefore, measureOK := s.measureScenes(ctx, owner, scope, spec, spec.Source)
	out, err := s.stages.Run(v.Context(), spec)
	if err != nil {
		return ScenesResult{}, err
	}
	parsed, _, counts, err := parsePublishedScenes(analysisID, reg, doc, throughResolved, effective, lo, hi, keepEmpty, out.Projection)
	if err != nil {
		return ScenesResult{}, err
	}
	if err := v.Check(); err != nil {
		return ScenesResult{}, err
	}
	rec := recordFromParsedScenes(parsed, out.Revision)
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(v.Context()), 5*time.Second)
	stored, err := s.db.UpsertScenes(writeCtx, owner, analysisID, effective, throughResolved, rec)
	cancel()
	if err != nil {
		return ScenesResult{}, err
	}

	res := ScenesResult{
		Scenes:         scenesBatchView(stored, parsed, ov),
		Relations:      relationsBatchView(stored, parsed, ov),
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

// scenesSpec builds one scenes stage over chapters lo-hi from source, stored
// under stage/version. reg is the same-limit cast registry; doc and through
// bound evidence verification.
func (s *Service) scenesSpec(analysisID string, scope store.ReadingScope, reg sceneRegistry, doc *ingest.Document, throughResolved, effective, lo, hi int, keepEmpty bool, source, stage, version string) analysis.Spec {
	return analysis.Spec{
		AnalysisID: analysisID, Scope: scope, Task: analysis.Extraction,
		Stage: stage, StageVersion: version, PromptVersion: prompts.ScenesVersion,
		Schema: ScenesSchema(), Model: savant.Model, RangeLo: lo, RangeHi: hi,
		RegistryHash:     analysis.RegistryHashOf(canonicalSceneRegistryBytes(reg, lo, hi)),
		EffectiveThrough: &effective,
		Instructions:     prompts.Scenes, Edition: scope.EditionHash, Source: source,
		TaskText: sceneTaskText(reg, lo, hi),
		Transform: func(raw json.RawMessage) (json.RawMessage, error) {
			return transformScenes(analysisID, reg, doc, throughResolved, lo, hi, effective, keepEmpty, raw)
		},
		Validate: func(raw json.RawMessage) error {
			_, _, _, err := parsePublishedScenes(analysisID, reg, doc, throughResolved, effective, lo, hi, keepEmpty, raw)
			return err
		},
	}
}

// runScenesParts reads a long text one part at a time, checking and recording
// each part against its own chapters. Finished parts are stored, so a retry
// pays only for what is missing.
func (s *Service) runScenesParts(v *reader.View, owner, analysisID string, reg sceneRegistry, doc *ingest.Document, ov Overview, effective, throughResolved int, parts []stagePart) (ScenesResult, error) {
	specs := make([]analysis.Spec, len(parts))
	// returned remembers how many scenes the model returned per part, so a
	// part that keeps fewer than half of them can be reported. It is filled
	// in Transform, which runs only when a part is actually made, not on a
	// cached replay: the alert fires once, on the thin answer itself.
	returned := make([]int, len(parts))
	for i, p := range parts {
		specs[i] = s.scenesSpec(analysisID, v.Scope(), reg, doc, throughResolved, effective,
			p.Range.From, p.Range.To, true, p.Source, ScenesPartStage, ScenesPartVersion)
		specs[i].TaskText = partNote(i+1, len(parts), p.Span) + specs[i].TaskText
		base := specs[i].Transform
		specs[i].Transform = func(raw json.RawMessage) (json.RawMessage, error) {
			if !isPublishedScenes(raw) {
				var probe struct {
					Scenes []json.RawMessage `json:"scenes"`
				}
				if json.Unmarshal(raw, &probe) == nil {
					returned[i] = len(probe.Scenes)
				}
			}
			return base(raw)
		}
	}
	var all parsedScenes
	var counts evidence.Counts
	var last analysis.Outcome
	waiting, failures, err := s.runParts(v.Context(), specs, func(i int, out analysis.Outcome) error {
		parsed, _, c, err := parsePublishedScenes(analysisID, reg, doc, throughResolved, effective,
			specs[i].RangeLo, specs[i].RangeHi, true, out.Projection)
		if err != nil {
			return err
		}
		counts.Exact += c.Exact
		counts.Ambiguous += c.Ambiguous
		counts.Rejected += c.Rejected
		rec := recordFromParsedScenes(parsed, out.Revision)
		if len(rec.Scenes)+len(rec.Relations) > 0 {
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(v.Context()), 5*time.Second)
			_, err = s.db.UpsertScenes(writeCtx, owner, analysisID, effective, throughResolved, rec)
			cancel()
			if err != nil {
				return err
			}
		}
		all.scenes = append(all.scenes, parsed.scenes...)
		all.relations = append(all.relations, parsed.relations...)
		last = out
		// A part that keeps fewer than half of what it returned is
		// reported instead of being committed silently. Its kept work is
		// already stored, and a retry replays the committed part free.
		if n := returned[i]; n > 0 && len(parsed.scenes)*2 < n {
			return fmt.Errorf("scenes: kept %d of %d returned in part %d", len(parsed.scenes), n, i+1)
		}
		return nil
	})
	if err != nil {
		return ScenesResult{}, err
	}
	if err := errors.Join(failures...); err != nil {
		return ScenesResult{}, err
	}
	stored, err := s.db.Scenes(v.Context(), owner, analysisID, effective)
	if err != nil {
		return ScenesResult{}, err
	}
	return ScenesResult{
		Scenes:         scenesBatchView(stored, all, ov),
		Relations:      relationsBatchView(stored, all, ov),
		JobID:          last.JobID,
		ChargeRef:      last.ChargeRef,
		Revision:       last.Revision,
		CacheHit:       waiting == 0,
		EvidenceCounts: counts,
	}, nil
}

func scenesBatchView(stored store.StoredScenes, parsed parsedScenes, ov Overview) []SceneView {
	ids := make(map[string]bool, len(parsed.scenes))
	for _, ps := range parsed.scenes {
		ids[ps.id] = true
	}
	names := charNames(ov)
	out := []SceneView{}
	// Stored scenes arrive in telling order; assign the read-time
	// global rank (see ListScenes) rather than the batch ordinal.
	for i, sc := range stored.Scenes {
		if ids[sc.ID] {
			v := sceneViewFromStored(sc, names)
			v.Ordinal = i
			out = append(out, v)
		}
	}
	return out
}

func relationsBatchView(stored store.StoredScenes, parsed parsedScenes, ov Overview) []RelationTransitionView {
	ids := make(map[string]bool, len(parsed.relations))
	for _, pr := range parsed.relations {
		ids[pr.id] = true
	}
	names := charNames(ov)
	out := []RelationTransitionView{}
	for _, r := range stored.Relations {
		if ids[r.ID] {
			out = append(out, relationTransitionViewFromStored(r, names))
		}
	}
	return out
}

// measureScenes resolves the durable scenes stage row for spec
// exactly as analysis.Stages.prepare does and reports its attempt
// count, for cache-hit attribution (see Service.Run).
func (s *Service) measureScenes(ctx context.Context, owner string, scope store.ReadingScope, spec analysis.Spec, source string) (string, int, bool) {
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
		Stage:         ScenesStageName,
		StageVersion:  ScenesStageVersion,
		PromptVersion: prompts.ScenesVersion,
		SchemaName:    ScenesSchemaName,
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
		AnalysisID: spec.AnalysisID, Stage: ScenesStageName, CacheKey: key, ScopeKey: scope.CacheKey(),
		SessionID: scope.ID, OwnerScope: parts.OwnerScope, StageVersion: ScenesStageVersion,
		PromptVersion: prompts.ScenesVersion, SchemaName: ScenesSchemaName, SchemaHash: parts.SchemaHash,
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

// healScenes re-materializes any committed scenes projections at
// this limit whose rows were lost to a crash between stage commit
// and recording. It is best effort per projection: a projection
// that no longer re-validates records nothing.
func (s *Service) healScenes(ctx context.Context, owner, analysisID string, rawThrough, effective, throughResolved int, workID string) error {
	projections, err := s.stageProjections(ctx, owner, analysisID, ScenesStageName, effective)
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
	stored, err := s.db.Scenes(ctx, owner, analysisID, effective)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			stored = store.StoredScenes{Scenes: []store.StoredScene{}, Relations: []store.StoredRelation{}}
		} else {
			return err
		}
	}
	for _, proj := range projections {
		reg := buildSceneRegistry(ov, stored.Scenes, stored.Relations)
		// Full candidate validation first (heal-from-projection
		// only path): convert the committed bytes leniently to a
		// candidate by content and run it through the same
		// parseScenesCandidate checks as a fresh provider reply
		// (roles enum, location occurrence, participant/relation
		// grounding, overlap vs existing). With no stored rows
		// there is no identical-replay anchor to lean on, so a
		// tampered projection must fail here rather than be
		// resurrected into the layer.
		var pub PublishedScenes
		if err := jsonv2.Unmarshal(proj.Projection, &pub, jsonv2.RejectUnknownMembers(true)); err != nil {
			continue
		}
		conv, err := publishedScenesToCandidate(pub, reg)
		if err != nil {
			continue
		}
		rawCand, err := json.Marshal(conv)
		if err != nil {
			continue
		}
		if _, _, _, err := parseScenesCandidate(analysisID, reg, doc, throughResolved, proj.RangeLo, proj.RangeHi, true, rawCand); err != nil {
			continue
		}
		parsed, _, _, err := parsePublishedScenes(analysisID, reg, doc, throughResolved, effective, proj.RangeLo, proj.RangeHi, true, proj.Projection)
		if err != nil {
			continue
		}
		rec := recordFromParsedScenes(parsed, proj.Revision)
		if _, err := s.db.UpsertScenes(ctx, owner, analysisID, effective, throughResolved, rec); err != nil {
			continue
		}
		if fresh, err := s.db.Scenes(ctx, owner, analysisID, effective); err == nil {
			stored = fresh
		}
	}
	return nil
}
