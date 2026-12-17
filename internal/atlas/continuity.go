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

// Optional continuity audit (T7.1, priority 6 background extraction):
// one "continuity" stage per chapter range at one reading limit. The
// stage receives the published cast registry at the same (analysis,
// limit) and emits possible timeline, knowledge, object and identity
// conflicts, each anchored by two independent exact passages plus a
// sought alternative explanation with its own exact anchor. Every
// published finding is tentative by construction: Go stamps
// status "tentative" (the model has no status field to set), and no
// severity or certainty score is ever derived or shown.
//
// Suppression semantics (the parse is filtering, per finding): a
// finding whose anchors do not both resolve Exact inside the limit
// and the requested range, whose two anchors are the same or an
// overlapping passage, whose claim or alternative text uses words
// the permitted source does not contain (the recap token-grounding
// rule, lowercase included), or whose references are unknown is
// dropped before anything is persisted — suppressed findings leave
// no row and no count, so a restricted reader cannot learn they
// existed. An alternative explanation whose own anchor does not
// verify is dropped alone: the finding stays tentative-plain. A
// verified alternative never suppresses or "clears" its finding; it
// is published alongside it as a possible explanation. When the
// alternative passage lies inside a recorded scene containing a
// recollection-role participant (T4.4), the finding is flagged
// recollection=true, so a deliberate flashback is offered as the
// possible explanation rather than read as a contradiction. The
// flag is DERIVED, not identity: the scenes layer may be recorded
// before or after the continuity audit, so the flag stored in the
// projection/rows is only a cached derivation — identity checks
// (strict published compare, existing-row replay, store identical
// replay) all ignore it, and the read/heal paths recompute it from
// the same-limit scenes spans, so stale false becomes true once
// scenes land and true falls back when scenes are invalidated.
// The registry hash likewise excludes recollection spans, so
// recording scenes never re-keys the continuity stage.
//
// Stage plumbing mirrors beats/scenes: registry references are
// assigned in content-deterministic order and the registry hash is
// over the same-limit cast content plus the requested range, so a
// public cache entry rebases onto another analysis through the
// lenient Transform; strict Validate re-derives every ID, anchor,
// reference and flag for the caller and fails closed. IDs are
// Go-derived ("cont_" seed) from the earlier of the two anchors
// alone. Recording is additive; an identical replay is a no-op and
// the same ID with different content is rejected at the store.

const (
	ContinuityStageName    = "continuity"
	ContinuityStageVersion = "v1"
	ContinuitySchemaName   = "continuity"

	// ContinuityPartStage stores one part of a long text read in several calls.
	ContinuityPartStage   = ContinuityStageName + "_part"
	ContinuityPartVersion = ContinuityStageVersion + analysis.PartsSuffix

	MaxContinuityFindings = store.MaxContinuityFindings

	FindingTentative = store.FindingTentative
	FindingTimeline  = store.FindingTimeline
	FindingKnowledge = store.FindingKnowledge
	FindingObject    = store.FindingObject
	FindingIdentity  = store.FindingIdentity
)

var findingKinds = map[string]bool{
	FindingTimeline: true, FindingKnowledge: true,
	FindingObject: true, FindingIdentity: true,
}

// ContinuitySchema is the strict extraction schema for the audit.
func ContinuitySchema() *savant.Schema {
	return &savant.Schema{Name: ContinuitySchemaName, Definition: []byte(continuitySchemaJSON)}
}

const continuitySchemaJSON = `{
  "type": "object",
  "properties": {
    "findings": {"type": "array", "items": {"type": "object", "properties": {
      "key": {"type": "string"},
      "kind": {"type": "string", "enum": ["timeline", "knowledge", "object", "identity"]},
      "claim": {"type": "string"},
      "character_refs": {"type": "array", "items": {"type": "string"}},
      "quote_a": {"type": "string"},
      "chapter_a": {"type": "integer"},
      "before_a": {"type": "string"},
      "after_a": {"type": "string"},
      "quote_b": {"type": "string"},
      "chapter_b": {"type": "integer"},
      "before_b": {"type": "string"},
      "after_b": {"type": "string"},
      "alternative": {"type": "string"},
      "alt_quote": {"type": "string"},
      "alt_chapter": {"type": "integer"},
      "alt_before": {"type": "string"},
      "alt_after": {"type": "string"}
    }, "required": ["key", "kind", "claim", "character_refs", "quote_a", "chapter_a", "before_a", "after_a", "quote_b", "chapter_b", "before_b", "after_b", "alternative", "alt_quote", "alt_chapter", "alt_before", "alt_after"], "additionalProperties": false}}
  },
  "required": ["findings"],
  "additionalProperties": false
}`

// ContinuityRequest is one bounded audit request. RangeLo/RangeHi
// bound the chapters anchors may cite; zero values default to
// chapter 1 through the session limit.
type ContinuityRequest struct {
	RangeLo int
	RangeHi int
}

// ContinuityEvidenceView is one verified anchor passage.
type ContinuityEvidenceView struct {
	EvidenceID string            `json:"evidence_id,omitempty"`
	Quote      string            `json:"quote"`
	Chapter    int               `json:"chapter"`
	Passage    *evidence.Passage `json:"passage,omitempty"`
}

// ContinuityAlternativeView is a verified possible explanation: its
// text plus its own independent anchor. Recollection records that
// the anchor lies inside a scene with a recollection-role
// participant (a flashback or recounting frame).
type ContinuityAlternativeView struct {
	Text         string            `json:"text"`
	EvidenceID   string            `json:"evidence_id,omitempty"`
	Chapter      int               `json:"chapter,omitempty"`
	Quote        string            `json:"quote,omitempty"`
	Passage      *evidence.Passage `json:"passage,omitempty"`
	Recollection bool              `json:"recollection,omitempty"`
}

// ContinuityFindingView is one published tentative finding. Status
// is always "tentative": the two passages may support the claim
// without proving it, and the alternative, when present, is a
// possible reading — neither is a verdict.
type ContinuityFindingView struct {
	ID             string                     `json:"id"`
	LocalKey       string                     `json:"local_key,omitempty"`
	Ordinal        int                        `json:"ordinal"`
	Kind           string                     `json:"kind"`
	Status         string                     `json:"status"`
	Claim          string                     `json:"claim"`
	CharacterIDs   []string                   `json:"character_ids"`
	CharacterNames []string                   `json:"character_names,omitempty"`
	EvidenceA      ContinuityEvidenceView     `json:"evidence_a"`
	EvidenceB      ContinuityEvidenceView     `json:"evidence_b"`
	Alternative    *ContinuityAlternativeView `json:"alternative,omitempty"`
}

// ContinuityResult is one published audit batch plus its receipts,
// mirroring the scenes Result cache-hit measurement.
type ContinuityResult struct {
	Findings       []ContinuityFindingView `json:"findings"`
	JobID          string                  `json:"job_id"`
	ChargeRef      string                  `json:"charge_ref,omitempty"`
	Revision       int64                   `json:"revision"`
	CacheHit       bool                    `json:"cache_hit"`
	ProviderUsage  *savant.Usage           `json:"provider_usage,omitempty"`
	EvidenceCounts evidence.Counts         `json:"evidence_counts"`
}

// --- Registry (characters only, same-limit cast) ---

type contInterval struct{ lo, hi int } // Original-offset scene span.

type continuityRegistry struct {
	chars             []regChar
	charByRef         map[string]int
	charNameByID      map[string]string
	existing          []store.StoredFinding
	recollectionSpans []contInterval
}

// buildContinuityRegistry assigns temporary character references in
// content-deterministic order from the cast at this analysis and
// limit only — the same assignment the scenes registry makes,
// because both derive from buildSceneRegistry over the same cast.
// A higher-limit cast is never consulted. Scenes at this limit
// contribute their spans when they contain a recollection-role
// participant, for the flashback-explanation flag.
func buildContinuityRegistry(ov Overview, existing []store.StoredFinding, scenes []store.StoredScene) continuityRegistry {
	base := buildSceneRegistry(ov, nil, nil)
	reg := continuityRegistry{
		chars: base.chars, charByRef: base.charByRef, charNameByID: base.charNameByID,
		existing: existing,
	}
	reg.recollectionSpans = recollectionSpansOf(scenes)
	return reg
}

// recollectionSpansOf extracts the original-offset spans of scenes
// containing a recollection-role participant — the T4.4 frame that
// makes an alternative passage a flashback explanation. Purely
// derived from the recorded scenes layer; used both to stamp the
// cached flag at parse time and to recompute it at read time.
func recollectionSpansOf(scenes []store.StoredScene) []contInterval {
	var spans []contInterval
	for _, sc := range scenes {
		if sc.StartPassage == nil || sc.EndPassage == nil {
			continue
		}
		for _, p := range sc.Participants {
			if p.Role == RoleRecollection {
				spans = append(spans, contInterval{
					lo: sc.StartPassage.Original.Start, hi: sc.EndPassage.Original.End,
				})
				break
			}
		}
	}
	return spans
}

// altInRecollectionSpan derives the recollection flag for one
// alternative passage against a set of recollection scene spans.
func altInRecollectionSpan(p *evidence.Passage, spans []contInterval) bool {
	if p == nil {
		return false
	}
	for _, span := range spans {
		if p.Original.Start >= span.lo && p.Original.End <= span.hi {
			return true
		}
	}
	return false
}

// derivedRecollection recomputes the (derived, non-identity)
// recollection flag for a stored finding from the same-limit
// scenes spans.
func derivedRecollection(f store.StoredFinding, spans []contInterval) bool {
	return altInRecollectionSpan(f.AltPassage, spans)
}

// canonicalContinuityRegistryBytes is the exact content hashed into
// the stage cache key: the same-limit cast characters by content
// plus the requested range (the scenes cast-content hash, which
// is the cast/beats content hash over characters, recollection
// spans excluded — spans are derived from the same recorded layer
// the cast gates, and including them would needlessly re-key).
func canonicalContinuityRegistryBytes(reg continuityRegistry, lo, hi int) []byte {
	return canonicalSceneRegistryBytes(sceneRegistry{chars: reg.chars}, lo, hi)
}

func continuityTaskText(reg continuityRegistry, lo, hi int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Bounded continuity audit: chapters %d-%d only. Registry references:\n", lo, hi)
	for _, c := range reg.chars {
		aliases := "-"
		if len(c.Aliases) > 0 {
			aliases = strings.Join(c.Aliases, ", ")
		}
		fmt.Fprintf(&b, "%s = %s %q first chapter %d aliases: %s\n", c.Ref, c.ID, c.Name, c.FirstChapter, aliases)
	}
	b.WriteString("Return at most ten tentative findings. For each, cite two exact quotes from different passages inside the range that may disagree, phrase the claim and any alternative explanation only with words from the source, and give any alternative explanation its own exact quote from a different passage (or leave the alternative fields empty when none is supported).\n")
	return b.String()
}

// --- Model candidate ---

type candFinding struct {
	Key           string   `json:"key"`
	Kind          string   `json:"kind"`
	Claim         string   `json:"claim"`
	CharacterRefs []string `json:"character_refs"`
	QuoteA        string   `json:"quote_a"`
	ChapterA      int      `json:"chapter_a"`
	BeforeA       string   `json:"before_a"`
	AfterA        string   `json:"after_a"`
	QuoteB        string   `json:"quote_b"`
	ChapterB      int      `json:"chapter_b"`
	BeforeB       string   `json:"before_b"`
	AfterB        string   `json:"after_b"`
	Alternative   string   `json:"alternative"`
	AltQuote      string   `json:"alt_quote"`
	AltChapter    int      `json:"alt_chapter"`
	AltBefore     string   `json:"alt_before"`
	AltAfter      string   `json:"alt_after"`
}

type candContinuity struct {
	Findings []candFinding `json:"findings"`
}

// --- Parsed (validated, ID-resolved) ---

type parsedFinding struct {
	cand         candFinding
	passageA     *evidence.Passage
	passageB     *evidence.Passage
	altPassage   *evidence.Passage // nil = tentative-plain.
	altText      string            // Trimmed alternative, "" when none verified.
	recollection bool
	id           string
	ordinal      int
	charIDs      []string
	chars        []regChar
}

type parsedContinuity struct {
	findings []parsedFinding
	lo, hi   int
}

func continuityIDFor(analysisID, anchorToken string, passage *evidence.Passage, anchorOffset, ordinal int) (string, error) {
	if strings.TrimSpace(analysisID) == "" || passage == nil || ordinal < 0 || anchorOffset < 0 {
		return "", continuityErr("continuity id anchor inputs")
	}
	norm, err := normalizedMatch(anchorToken)
	if err != nil || norm == "" {
		return "", continuityErr("continuity id anchor token")
	}
	sum := identityHash(analysisID, "continuity",
		fmt.Sprintf("%d:%d", passage.Chapter, passage.Normalized.Start+anchorOffset), norm)
	id := "cont_" + sum[:32]
	if ordinal > 0 {
		id = fmt.Sprintf("%s_%d", id, ordinal)
	}
	return id, nil
}

// ContinuityID derives a finding ID from its earlier anchor passage
// and the anchor token's occurrence within that anchor's quote.
func ContinuityID(analysisID, anchorToken string, passage *evidence.Passage, anchorOffset, ordinal int) (string, error) {
	return continuityIDFor(analysisID, anchorToken, passage, anchorOffset, ordinal)
}

// passagesDistinct reports whether two passages are independent
// anchors: different passage identity and non-overlapping ranges.
func passagesDistinctAt(x, y *evidence.Passage) bool {
	if x == nil || y == nil {
		return false
	}
	if anchorOf(x) == anchorOf(y) {
		return false
	}
	return x.Original.End <= y.Original.Start || y.Original.End <= x.Original.Start
}

func anchorPosLess(p, q *evidence.Passage) bool {
	if p.Chapter != q.Chapter {
		return p.Chapter < q.Chapter
	}
	if p.Original.Start != q.Original.Start {
		return p.Original.Start < q.Original.Start
	}
	return p.Original.End < q.Original.End
}

// --- Text grounding (recap rule, atlas-local) ---

type contRawToken struct {
	text  string // lowercased, normalized
	upper bool   // first rune was uppercase in the raw text
}

func contRawTokens(s string) []contRawToken {
	var out []contRawToken
	start := -1
	upper := false
	flush := func(end int) {
		if start < 0 {
			return
		}
		raw := s[start:end]
		text := strings.ToLower(raw)
		if norm, err := ingest.Normalize(raw); err == nil {
			text = strings.ToLower(norm.Value)
		}
		out = append(out, contRawToken{text: text, upper: upper})
	}
	for i, r := range s {
		if isWordRune(r) {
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

type contGrounding struct {
	chapters  [][]wordToken
	tokenSet  map[string]bool
	nameToken map[string]bool
}

func buildContGrounding(doc *ingest.Document, lo, hi int, reg continuityRegistry) (contGrounding, error) {
	g := contGrounding{tokenSet: map[string]bool{}, nameToken: map[string]bool{}}
	g.chapters = make([][]wordToken, 0, hi-lo+1)
	for _, ch := range doc.Chapters[lo-1 : hi] {
		text, err := doc.Normalize(ch.Range)
		if err != nil {
			return g, err
		}
		toks := tokenizeLower(strings.ToLower(text.Value))
		g.chapters = append(g.chapters, toks)
		for _, t := range toks {
			g.tokenSet[t.text] = true
		}
	}
	for _, c := range reg.chars {
		for _, name := range append([]string{c.Name}, c.Aliases...) {
			toks, err := tokensOf(name)
			if err != nil {
				continue
			}
			for _, t := range toks {
				g.nameToken[t.text] = true
			}
		}
	}
	return g, nil
}

// phraseGrounded reports whether phrase occurs as a token sequence
// inside one permitted chapter.
func (g contGrounding) phraseGrounded(phrase string) bool {
	nt, err := tokensOf(phrase)
	if err != nil || len(nt) == 0 {
		return false
	}
	for _, toks := range g.chapters {
		if findTokenSeq(toks, nt) >= 0 {
			return true
		}
	}
	return false
}

var contSentenceStartWords = map[string]bool{
	"a": true, "an": true, "the": true, "on": true, "in": true, "at": true,
	"after": true, "before": true, "when": true, "while": true, "then": true,
	"there": true, "it": true, "he": true, "she": true, "they": true,
	"this": true, "that": true, "but": true, "and": true, "so": true,
	"now": true, "later": true, "earlier": true, "still": true, "beside": true,
	"back": true, "out": true, "up": true, "down": true, "as": true, "by": true,
}

// checkTextGrounded applies the recap statement rule: every token
// of the text (normalized, lowercased — a lowercase future name
// fails exactly like a capitalised one) must occur in the permitted
// source; an adjacent pair of registry-name tokens must occur
// adjacently; and every capitalised name phrase must occur as a
// token sequence (a lone stoplisted sentence-start word excepted).
func (g contGrounding) checkTextGrounded(text string) bool {
	raw := contRawTokens(text)
	if len(raw) == 0 {
		return false
	}
	texts := make([]string, len(raw))
	for i, t := range raw {
		if t.text == "" || !g.tokenSet[t.text] {
			return false
		}
		texts[i] = t.text
	}
	for i := 0; i+1 < len(texts); i++ {
		a, b := texts[i], texts[i+1]
		if g.nameToken[a] && g.nameToken[b] {
			found := false
			for _, toks := range g.chapters {
				if findTokenSeq(toks, []wordToken{{text: a}, {text: b}}) >= 0 {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
	}
	i := 0
	for i < len(raw) {
		if !raw[i].upper {
			i++
			continue
		}
		j := i
		var seq []wordToken
		for j < len(raw) && raw[j].upper {
			seq = append(seq, wordToken{text: raw[j].text})
			j++
		}
		if !(i == 0 && len(seq) == 1 && contSentenceStartWords[seq[0].text]) {
			found := false
			for _, toks := range g.chapters {
				if findTokenSeq(toks, seq) >= 0 {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		i = j
	}
	return true
}

// continuityErr attributes a continuity-stage validation failure to its stage.
func continuityErr(format string, args ...any) error {
	return stageFieldErr(ContinuityStageName, format, args...)
}

// parseContinuityCandidate validates a raw or rebased candidate.
// Unlike beats/scenes it is filtering per finding (see the file
// header): findings failing any gate are dropped and counted in
// the evidence tallies, never published. Structural failure of the
// candidate itself (malformed JSON, missing array, over the bound)
// is fatal. It runs identically on maker, cache-hit and recovery
// paths; error text names positions and local keys only.
func parseContinuityCandidate(analysisID string, reg continuityRegistry, doc *ingest.Document, through, lo, hi int, raw []byte) (parsedContinuity, candContinuity, evidence.Counts, error) {
	var empty parsedContinuity
	var emptyCand candContinuity
	var counts evidence.Counts
	if doc == nil || strings.TrimSpace(analysisID) == "" || through < 1 || through > len(doc.Chapters) ||
		lo < 1 || hi < lo || hi > through {
		return empty, emptyCand, counts, continuityErr("document, limit or range")
	}
	var cand candContinuity
	if err := jsonv2.Unmarshal(raw, &cand, jsonv2.RejectUnknownMembers(true)); err != nil {
		return empty, emptyCand, counts, continuityErr("malformed continuity candidate")
	}
	if cand.Findings == nil {
		return empty, emptyCand, counts, continuityErr("missing findings array")
	}
	if len(cand.Findings) > MaxContinuityFindings {
		return empty, emptyCand, counts, continuityErr("continuity findings out of bounds")
	}
	ground, err := buildContGrounding(doc, lo, hi, reg)
	if err != nil {
		return empty, emptyCand, counts, continuityErr("chapter normalization")
	}

	resolve := func(quote string, chapter int, before, after string) *evidence.Passage {
		if chapter < 0 || chapter > through {
			counts.Rejected++
			return nil
		}
		res, rerr := evidence.Resolve(doc, through, evidence.Candidate{
			Quote: quote, Chapter: chapter, Before: before, After: after,
		})
		if rerr != nil {
			counts.Rejected++
			return nil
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
			return nil
		}
		if res.Passage.Chapter < lo || res.Passage.Chapter > hi {
			return nil
		}
		return res.Passage
	}

	existingByID := make(map[string]store.StoredFinding, len(reg.existing))
	for _, ef := range reg.existing {
		existingByID[ef.ID] = ef
	}

	seenKeys := make(map[string]bool, len(cand.Findings))
	seenPairs := make(map[string]bool, len(cand.Findings))
	var out []parsedFinding
	for i := range cand.Findings {
		f := &cand.Findings[i]
		if !validKey(f.Key) || seenKeys[f.Key] {
			continue
		}
		seenKeys[f.Key] = true
		claim := strings.TrimSpace(f.Claim)
		altText := strings.TrimSpace(f.Alternative)
		if !findingKinds[f.Kind] || claim == "" ||
			len(f.Claim) > maxQuoteBytes || len(f.Alternative) > maxQuoteBytes ||
			len(f.QuoteA) > maxQuoteBytes || len(f.BeforeA) > maxAnchorBytes || len(f.AfterA) > maxAnchorBytes ||
			len(f.QuoteB) > maxQuoteBytes || len(f.BeforeB) > maxAnchorBytes || len(f.AfterB) > maxAnchorBytes ||
			len(f.AltQuote) > maxQuoteBytes || len(f.AltBefore) > maxAnchorBytes || len(f.AltAfter) > maxAnchorBytes ||
			len(f.CharacterRefs) > len(reg.chars) {
			continue
		}
		f.Claim = claim
		f.Alternative = altText
		var chars []regChar
		var charIDs []string
		seenRefs := make(map[string]bool, len(f.CharacterRefs))
		badRefs := false
		for _, ref := range f.CharacterRefs {
			idx, ok := reg.charByRef[ref]
			if !ok || seenRefs[ref] {
				badRefs = true
				break
			}
			seenRefs[ref] = true
			c := reg.chars[idx]
			if !ground.phraseGrounded(c.Name) {
				badRefs = true
				break
			}
			chars = append(chars, c)
			charIDs = append(charIDs, c.ID)
		}
		if badRefs {
			continue
		}
		if !ground.checkTextGrounded(claim) {
			continue
		}
		pa := resolve(f.QuoteA, f.ChapterA, f.BeforeA, f.AfterA)
		pb := resolve(f.QuoteB, f.ChapterB, f.BeforeB, f.AfterB)
		if pa == nil || pb == nil || !passagesDistinctAt(pa, pb) {
			continue
		}
		ka, kb := anchorOf(pa), anchorOf(pb)
		if anchorPosLess(pb, pa) {
			ka, kb = kb, ka
		}
		pairKey := fmt.Sprintf("%+v|%+v", ka, kb)
		if seenPairs[pairKey] {
			continue
		}
		seenPairs[pairKey] = true

		pf := parsedFinding{
			cand: *f, passageA: pa, passageB: pb,
			charIDs: nonNilStringsLocal(charIDs), chars: chars,
		}
		// Alternative: verified as a whole (text grounded, own
		// quote exact, distinct from both anchors) or dropped
		// alone — the finding stays tentative-plain either way
		// when the alternative itself cannot be supported.
		if altText != "" || strings.TrimSpace(f.AltQuote) != "" {
			var altP *evidence.Passage
			if strings.TrimSpace(f.AltQuote) != "" {
				altP = resolve(f.AltQuote, f.AltChapter, f.AltBefore, f.AltAfter)
			}
			if altText != "" && altP != nil && passagesDistinctAt(altP, pa) && passagesDistinctAt(altP, pb) &&
				ground.checkTextGrounded(altText) {
				pf.altPassage = altP
				pf.altText = altText
				// Cached derivation only (see file header): the
				// read path recomputes this from the scenes layer,
				// and no identity check compares it.
				pf.recollection = altInRecollectionSpan(altP, reg.recollectionSpans)
			} else {
				counts.Rejected++
			}
		}
		out = append(out, pf)
	}

	// Deterministic order: by earlier anchor position, then the
	// later anchor, then local key. Ordinals and ID minting follow.
	sort.SliceStable(out, func(i, j int) bool {
		ei, ej := earlierAnchor(out[i]), earlierAnchor(out[j])
		if anchorPosLess(ei, ej) {
			return true
		}
		if anchorPosLess(ej, ei) {
			return false
		}
		li, lj := laterAnchor(out[i]), laterAnchor(out[j])
		if anchorPosLess(li, lj) {
			return true
		}
		if anchorPosLess(lj, li) {
			return false
		}
		return out[i].cand.Key < out[j].cand.Key
	})

	seedCounts := make(map[string]int)
	kept := out[:0]
	for rank := range out {
		pf := &out[rank]
		pf.ordinal = rank
		earlyPassage, earlyQuote := earlierAnchorOf(pf)
		token, off, err := firstTokenOffset(earlyQuote)
		if err != nil {
			continue
		}
		base, err := continuityIDFor(analysisID, token, earlyPassage, off, 0)
		if err != nil {
			continue
		}
		ord := seedCounts[base]
		seedCounts[base]++
		if ord > 0 {
			pf.id = fmt.Sprintf("%s_%d", base, ord)
		} else {
			pf.id = base
		}
		if ex, ok := existingByID[pf.id]; ok && !storedFindingMatches(ex, pf) {
			continue // Same anchor ID, different recorded content: suppress.
		}
		kept = append(kept, *pf)
	}
	// Re-rank ordinals over the kept set so stored ordinals are a
	// dense 0..n-1 telling order regardless of drops above.
	for i := range kept {
		kept[i].ordinal = i
	}
	if kept == nil {
		kept = []parsedFinding{}
	}
	return parsedContinuity{findings: kept, lo: lo, hi: hi}, cand, counts, nil
}

func nonNilStringsLocal(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func earlierAnchor(pf parsedFinding) *evidence.Passage {
	if anchorPosLess(pf.passageB, pf.passageA) {
		return pf.passageB
	}
	return pf.passageA
}

func laterAnchor(pf parsedFinding) *evidence.Passage {
	if anchorPosLess(pf.passageB, pf.passageA) {
		return pf.passageA
	}
	return pf.passageB
}

func earlierAnchorOf(pf *parsedFinding) (*evidence.Passage, string) {
	if anchorPosLess(pf.passageB, pf.passageA) {
		return pf.passageB, pf.cand.QuoteB
	}
	return pf.passageA, pf.cand.QuoteA
}

func storedFindingMatches(ex store.StoredFinding, pf *parsedFinding) bool {
	// Recollection is deliberately not compared: it is a derived
	// cache of the scenes layer's shape at parse time, and the
	// same finding recorded before the scenes layer landed must
	// replay identically after it.
	if ex.LocalKey != pf.cand.Key ||
		ex.Kind != pf.cand.Kind || ex.Claim != pf.cand.Claim ||
		!equalStringSlices(ex.CharacterIDs, pf.charIDs) ||
		ex.PassageA == nil || ex.PassageB == nil ||
		anchorOf(ex.PassageA) != anchorOf(pf.passageA) ||
		anchorOf(ex.PassageB) != anchorOf(pf.passageB) ||
		ex.AltText != pf.altText {
		return false
	}
	if pf.altPassage == nil {
		return ex.AltPassage == nil
	}
	return ex.AltPassage != nil && anchorOf(ex.AltPassage) == anchorOf(pf.altPassage)
}

func equalStringSlices(a, b []string) bool {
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

// --- Published projection ---

type PublishedFinding struct {
	ID             string                    `json:"id"`
	LocalKey       string                    `json:"local_key"`
	Kind           string                    `json:"kind"`
	Status         string                    `json:"status"`
	Claim          string                    `json:"claim"`
	CharacterIDs   []string                  `json:"character_ids"`
	Participants   []PublishedParticipantRef `json:"participants"`
	QuoteA         string                    `json:"quote_a"`
	ChapterAHint   int                       `json:"chapter_a_hint"`
	BeforeA        string                    `json:"before_a"`
	AfterA         string                    `json:"after_a"`
	AnchorA        EvidenceAnchor            `json:"anchor_a"`
	QuoteB         string                    `json:"quote_b"`
	ChapterBHint   int                       `json:"chapter_b_hint"`
	BeforeB        string                    `json:"before_b"`
	AfterB         string                    `json:"after_b"`
	AnchorB        EvidenceAnchor            `json:"anchor_b"`
	AltText        string                    `json:"alt_text"`
	AltQuote       string                    `json:"alt_quote"`
	AltChapterHint int                       `json:"alt_chapter_hint"`
	AltBefore      string                    `json:"alt_before"`
	AltAfter       string                    `json:"alt_after"`
	AltAnchor      EvidenceAnchor            `json:"alt_anchor"`
	HasAlt         bool                      `json:"has_alt"`
	Recollection   bool                      `json:"recollection"`
}

// PublishedContinuity is the projection committed by analysis.Stages
// for the continuity stage. Through is the effective limit
// (0 whole work).
type PublishedContinuity struct {
	Through  int                `json:"through_chapter"`
	Findings []PublishedFinding `json:"findings"`
}

func buildPublishedContinuity(parsed parsedContinuity, effectiveThrough int) PublishedContinuity {
	pub := PublishedContinuity{Through: effectiveThrough, Findings: []PublishedFinding{}}
	for _, pf := range parsed.findings {
		pp := PublishedFinding{
			ID: pf.id, LocalKey: pf.cand.Key, Kind: pf.cand.Kind, Status: FindingTentative,
			Claim: pf.cand.Claim, CharacterIDs: pf.charIDs, Participants: []PublishedParticipantRef{},
			QuoteA: pf.cand.QuoteA, ChapterAHint: pf.cand.ChapterA, BeforeA: pf.cand.BeforeA, AfterA: pf.cand.AfterA,
			AnchorA: anchorOf(pf.passageA),
			QuoteB:  pf.cand.QuoteB, ChapterBHint: pf.cand.ChapterB, BeforeB: pf.cand.BeforeB, AfterB: pf.cand.AfterB,
			AnchorB: anchorOf(pf.passageB),
		}
		for _, c := range pf.chars {
			pp.Participants = append(pp.Participants, PublishedParticipantRef{
				Ref: c.Ref, ID: c.ID, Name: c.Name, FirstChapter: c.FirstChapter,
			})
		}
		if pf.altPassage != nil {
			pp.AltText = pf.altText
			pp.AltQuote = pf.cand.AltQuote
			pp.AltChapterHint = pf.cand.AltChapter
			pp.AltBefore = pf.cand.AltBefore
			pp.AltAfter = pf.cand.AltAfter
			pp.AltAnchor = anchorOf(pf.altPassage)
			pp.HasAlt = true
			pp.Recollection = pf.recollection
		}
		pub.Findings = append(pub.Findings, pp)
	}
	return pub
}

// publishedContinuityToCandidateRaw converts published bytes back
// to a candidate through the maker registry references stored in
// the projection, without caller-specific checks (see
// parsePublishedContinuity for the strict direction).
func publishedContinuityToCandidateRaw(pub PublishedContinuity) (candContinuity, error) {
	var empty candContinuity
	if pub.Findings == nil {
		return empty, continuityErr("published continuity shape")
	}
	cand := candContinuity{Findings: make([]candFinding, 0, len(pub.Findings))}
	for _, f := range pub.Findings {
		if f.ID == "" || f.Participants == nil || f.CharacterIDs == nil {
			return empty, continuityErr("published finding shape")
		}
		cf := candFinding{
			Key: f.LocalKey, Kind: f.Kind, Claim: f.Claim,
			CharacterRefs: []string{},
			QuoteA:        f.QuoteA, ChapterA: f.ChapterAHint, BeforeA: f.BeforeA, AfterA: f.AfterA,
			QuoteB: f.QuoteB, ChapterB: f.ChapterBHint, BeforeB: f.BeforeB, AfterB: f.AfterB,
			Alternative: f.AltText, AltQuote: f.AltQuote, AltChapter: f.AltChapterHint,
			AltBefore: f.AltBefore, AltAfter: f.AltAfter,
		}
		if !f.HasAlt {
			cf.Alternative = ""
			cf.AltQuote = ""
			cf.AltChapter = 0
			cf.AltBefore = ""
			cf.AltAfter = ""
		}
		for _, p := range f.Participants {
			cf.CharacterRefs = append(cf.CharacterRefs, p.Ref)
		}
		cand.Findings = append(cand.Findings, cf)
	}
	return cand, nil
}

// publishedContinuityToCandidate is the lenient Transform
// direction: it maps a maker's published refs onto THIS caller's
// registry by content only — stored reference plus name/first-
// chapter, falling back to a unique name+first-chapter match.
// Salted IDs are never used as a lookup key.
func publishedContinuityToCandidate(pub PublishedContinuity, reg continuityRegistry) (candContinuity, error) {
	cand, err := publishedContinuityToCandidateRaw(pub)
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
		return "", continuityErr("published character %q cannot be rebased", ref)
	}
	for i, f := range pub.Findings {
		for j, p := range f.Participants {
			ref, err := mapChar(p.Ref, p.Name, p.FirstChapter)
			if err != nil {
				return candContinuity{}, err
			}
			cand.Findings[i].CharacterRefs[j] = ref
		}
	}
	return cand, nil
}

// parsePublishedContinuity strictly validates committed bytes for
// this caller: through must match, the candidate rebuilt through
// stored refs must re-validate, and every published ID, anchor,
// resolved reference, status and flag must match the values
// re-derived for this analysis. Because the candidate parse is
// filtering, a published finding that no longer passes a gate makes
// the sizes disagree and fails here rather than being healed.
func parsePublishedContinuity(analysisID string, reg continuityRegistry, doc *ingest.Document, through, effectiveThrough, lo, hi int, raw []byte) (parsedContinuity, candContinuity, evidence.Counts, error) {
	var empty parsedContinuity
	var emptyCand candContinuity
	var counts evidence.Counts
	var pub PublishedContinuity
	if err := jsonv2.Unmarshal(raw, &pub, jsonv2.RejectUnknownMembers(true)); err != nil {
		return empty, emptyCand, counts, continuityErr("malformed published continuity")
	}
	if pub.Through != effectiveThrough {
		return empty, emptyCand, counts, continuityErr("published continuity through does not match caller effective through")
	}
	conv, err := publishedContinuityToCandidateRaw(pub)
	if err != nil {
		return empty, emptyCand, counts, err
	}
	rawCand, err := json.Marshal(conv)
	if err != nil {
		return empty, emptyCand, counts, continuityErr("candidate rebuild")
	}
	parsed, cand2, counts2, err := parseContinuityCandidate(analysisID, reg, doc, through, lo, hi, rawCand)
	if err != nil {
		return empty, emptyCand, counts2, err
	}
	counts = counts2
	if len(parsed.findings) != len(pub.Findings) {
		return empty, emptyCand, counts, continuityErr("published continuity size mismatch")
	}
	byKey := make(map[string]parsedFinding, len(parsed.findings))
	for _, pf := range parsed.findings {
		byKey[pf.cand.Key] = pf
	}
	for _, pfPub := range pub.Findings {
		pf, ok := byKey[pfPub.LocalKey]
		if !ok {
			return empty, emptyCand, counts, continuityErr("published finding id or anchor mismatch")
		}
		if pf.id != pfPub.ID || pfPub.Status != FindingTentative || pf.cand.Kind != pfPub.Kind ||
			pf.cand.Claim != pfPub.Claim || pf.ordinal != indexOfFinding(pub, pfPub.LocalKey) ||
			anchorOf(pf.passageA) != pfPub.AnchorA || anchorOf(pf.passageB) != pfPub.AnchorB ||
			!equalStringSlices(pf.charIDs, pfPub.CharacterIDs) ||
			len(pf.chars) != len(pfPub.Participants) {
			return empty, emptyCand, counts, continuityErr("published finding id or anchor mismatch")
		}
		for j, p := range pfPub.Participants {
			pp := pf.chars[j]
			if p.Ref != pp.Ref || p.ID != pp.ID || p.Name != pp.Name || p.FirstChapter != pp.FirstChapter {
				return empty, emptyCand, counts, continuityErr("published finding participant mismatch")
			}
		}
		// The published recollection flag is a cached derivation
		// of the scenes layer at publish time and is NOT compared:
		// scenes recorded after this projection committed must not
		// make the committed bytes un-replayable. The read path
		// recomputes the flag from current scenes spans.
		if pf.altPassage == nil {
			if pfPub.HasAlt || pfPub.AltText != "" {
				return empty, emptyCand, counts, continuityErr("published finding alternative mismatch")
			}
		} else {
			if !pfPub.HasAlt || pfPub.AltText != pf.altText ||
				anchorOf(pf.altPassage) != pfPub.AltAnchor {
				return empty, emptyCand, counts, continuityErr("published finding alternative mismatch")
			}
		}
	}
	return parsed, cand2, counts, nil
}

func indexOfFinding(pub PublishedContinuity, key string) int {
	for i, f := range pub.Findings {
		if f.LocalKey == key {
			return i
		}
	}
	return -1
}

// transformContinuity is the Spec.Transform for the continuity
// stage: raw model candidates pass through the filtering parse;
// already-published bytes are rebased leniently onto this caller
// and re-emitted as published bytes for this caller.
func transformContinuity(analysisID string, reg continuityRegistry, doc *ingest.Document, through, lo, hi, effectiveThrough int, raw []byte) ([]byte, error) {
	var probe struct {
		Through  *int `json:"through_chapter"`
		Findings []struct {
			ID string `json:"id"`
		} `json:"findings"`
	}
	published := false
	if err := json.Unmarshal(raw, &probe); err == nil &&
		(probe.Through != nil || (len(probe.Findings) > 0 && probe.Findings[0].ID != "")) {
		published = true
	}
	var parsed parsedContinuity
	var err error
	if published {
		var pub PublishedContinuity
		if err := jsonv2.Unmarshal(raw, &pub, jsonv2.RejectUnknownMembers(true)); err != nil {
			return nil, continuityErr("malformed published continuity")
		}
		conv, convErr := publishedContinuityToCandidate(pub, reg)
		if convErr != nil {
			return nil, convErr
		}
		rawCand, mErr := json.Marshal(conv)
		if mErr != nil {
			return nil, continuityErr("candidate rebuild")
		}
		parsed, _, _, err = parseContinuityCandidate(analysisID, reg, doc, through, lo, hi, rawCand)
	} else {
		parsed, _, _, err = parseContinuityCandidate(analysisID, reg, doc, through, lo, hi, raw)
	}
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(buildPublishedContinuity(parsed, effectiveThrough))
	if err != nil {
		return nil, continuityErr("published continuity marshal")
	}
	return out, nil
}

// recordFromParsedContinuity builds the store record for one
// parsed stage. Ordinals are the deterministic telling ranks
// assigned during parsing.
func recordFromParsedContinuity(parsed parsedContinuity, stageRevision int64) store.ContinuityRecord {
	rec := store.ContinuityRecord{
		StageRevision: stageRevision,
		Findings:      make([]store.ContinuityFindingRecord, 0, len(parsed.findings)),
	}
	for _, pf := range parsed.findings {
		fr := store.ContinuityFindingRecord{
			StableID: pf.id, LocalKey: pf.cand.Key, Ordinal: pf.ordinal,
			Kind: pf.cand.Kind, Claim: pf.cand.Claim, CharacterIDs: pf.charIDs,
			EvidenceA: evidence.Candidate{Quote: pf.cand.QuoteA, Chapter: pf.cand.ChapterA, Before: pf.cand.BeforeA, After: pf.cand.AfterA},
			EvidenceB: evidence.Candidate{Quote: pf.cand.QuoteB, Chapter: pf.cand.ChapterB, Before: pf.cand.BeforeB, After: pf.cand.AfterB},
		}
		if pf.altPassage != nil {
			fr.AltText = pf.altText
			fr.AltEvidence = evidence.Candidate{Quote: pf.cand.AltQuote, Chapter: pf.cand.AltChapter, Before: pf.cand.AltBefore, After: pf.cand.AltAfter}
			fr.Recollection = pf.recollection
		}
		rec.Findings = append(rec.Findings, fr)
	}
	return rec
}

func findingViewFromStored(f store.StoredFinding, names map[string]string) ContinuityFindingView {
	v := ContinuityFindingView{
		ID: f.ID, LocalKey: f.LocalKey, Ordinal: f.Ordinal,
		Kind: f.Kind, Status: FindingTentative, Claim: f.Claim,
		CharacterIDs: f.CharacterIDs,
	}
	if v.CharacterIDs == nil {
		v.CharacterIDs = []string{}
	}
	for _, cid := range f.CharacterIDs {
		if name := names[cid]; name != "" {
			v.CharacterNames = append(v.CharacterNames, name)
		}
	}
	if f.PassageA != nil {
		v.EvidenceA = ContinuityEvidenceView{
			EvidenceID: f.EvidenceAID, Quote: f.PassageA.Highlight,
			Chapter: f.PassageA.Chapter, Passage: f.PassageA,
		}
	}
	if f.PassageB != nil {
		v.EvidenceB = ContinuityEvidenceView{
			EvidenceID: f.EvidenceBID, Quote: f.PassageB.Highlight,
			Chapter: f.PassageB.Chapter, Passage: f.PassageB,
		}
	}
	if strings.TrimSpace(f.AltText) != "" && f.AltPassage != nil {
		v.Alternative = &ContinuityAlternativeView{
			Text: f.AltText, EvidenceID: f.AltEvidenceID,
			Chapter: f.AltPassage.Chapter, Quote: f.AltPassage.Highlight,
			Passage: f.AltPassage, Recollection: f.Recollection,
		}
	}
	return v
}

// validStoredContinuity revalidates stored findings against the
// CURRENT cast at one limit: a finding survives only while every
// referenced character is in the cast, its status is tentative,
// its kind is in vocabulary, all passages are present, its two
// anchors are independent, and a present alternative has its own
// passage independent of both. Read paths fail closed on rows that
// fail this check — a dangling row left by any cast change outside
// UpsertCast's invalidation is never surfaced. The recollection
// flag is then RECOMPUTED from the same-limit scenes spans
// (derivedRecollection), overriding the cached stored value in
// both directions: scenes recorded after the finding turn it true,
// invalidated scenes turn it back false.
func validStoredContinuity(ov Overview, stored store.StoredContinuity, recollectionSpans []contInterval) store.StoredContinuity {
	charIDs := make(map[string]bool, len(ov.Characters))
	for _, c := range ov.Characters {
		charIDs[c.ID] = true
	}
	out := store.StoredContinuity{Through: stored.Through, Findings: []store.StoredFinding{}}
	for _, f := range stored.Findings {
		if f.Status != FindingTentative || !findingKinds[f.Kind] ||
			f.PassageA == nil || f.PassageB == nil ||
			!passagesDistinctAt(f.PassageA, f.PassageB) {
			continue
		}
		if strings.TrimSpace(f.AltText) != "" {
			if f.AltPassage == nil || !passagesDistinctAt(f.AltPassage, f.PassageA) || !passagesDistinctAt(f.AltPassage, f.PassageB) {
				continue
			}
		} else if f.AltPassage != nil {
			continue
		}
		ok := true
		for _, cid := range f.CharacterIDs {
			if !charIDs[cid] {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		f.Recollection = derivedRecollection(f, recollectionSpans)
		out.Findings = append(out.Findings, f)
	}
	// Ordinals are batch-local: parts of a long text each start at zero. The
	// read path orders by the anchors themselves, so a combined layer reads
	// in telling order whatever batches recorded it. One batch already
	// arrives in this order, so nothing moves for a text read in one call.
	sort.SliceStable(out.Findings, func(i, j int) bool {
		a, b := out.Findings[i], out.Findings[j]
		ea, eb := earlierStoredAnchor(a), earlierStoredAnchor(b)
		if anchorPosLess(ea, eb) {
			return true
		}
		if anchorPosLess(eb, ea) {
			return false
		}
		la, lb := laterStoredAnchor(a), laterStoredAnchor(b)
		if anchorPosLess(la, lb) {
			return true
		}
		if anchorPosLess(lb, la) {
			return false
		}
		return a.ID < b.ID
	})
	return out
}

func earlierStoredAnchor(f store.StoredFinding) *evidence.Passage {
	if anchorPosLess(f.PassageB, f.PassageA) {
		return f.PassageB
	}
	return f.PassageA
}

func laterStoredAnchor(f store.StoredFinding) *evidence.Passage {
	if anchorPosLess(f.PassageB, f.PassageA) {
		return f.PassageA
	}
	return f.PassageB
}

// loadContinuityAt is the shared read path: normalize the limit,
// resolve the cast at that limit, heal the continuity layer from
// any committed projections (no provider call), and revalidate the
// stored layer against the current cast.
func (s *Service) loadContinuityAt(ctx context.Context, owner, analysisID string, through int) (Overview, store.StoredContinuity, int, int, error) {
	effective, workID, err := s.normalizeThrough(ctx, owner, analysisID, through)
	if err != nil {
		return Overview{}, store.StoredContinuity{}, 0, 0, err
	}
	ov, err := s.Get(ctx, owner, analysisID, through)
	if err != nil {
		return Overview{}, store.StoredContinuity{}, 0, 0, err
	}
	throughResolved, err := s.throughResolvedFor(ctx, owner, effective, workID)
	if err != nil {
		return Overview{}, store.StoredContinuity{}, 0, 0, err
	}
	_ = s.healContinuity(ctx, owner, analysisID, through, effective, throughResolved, workID)
	stored, err := s.db.Continuity(ctx, owner, analysisID, effective)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			stored = store.StoredContinuity{Through: effective, Findings: []store.StoredFinding{}}
		} else {
			return Overview{}, store.StoredContinuity{}, 0, 0, err
		}
	}
	// Recollection derivation input: the same-limit scenes layer.
	// Best effort — an absent scenes layer simply derives false
	// everywhere (the pre-scenes reading), never an error.
	var spans []contInterval
	if scenes, serr := s.db.Scenes(ctx, owner, analysisID, effective); serr == nil {
		spans = recollectionSpansOf(scenes.Scenes)
	}
	return ov, validStoredContinuity(ov, stored, spans), effective, throughResolved, nil
}

// ListContinuity returns every valid recorded tentative finding at
// the caller's limit in deterministic order. Through MUST be
// derived from the caller's session scope (see Get). Suppressed
// candidates are absent by construction — no count of them exists
// in this response. A missing cast at an owned analysis is
// store.ErrNotFound (the HTTP layer maps it to an empty list, the
// same picture as an audit that found nothing). No provider call
// is made beyond provider-free healing.
func (s *Service) ListContinuity(ctx context.Context, owner, analysisID string, through int) ([]ContinuityFindingView, error) {
	if s == nil || s.db == nil {
		return nil, store.ErrInvalid
	}
	ov, stored, _, _, err := s.loadContinuityAt(ctx, owner, analysisID, through)
	if err != nil {
		return nil, err
	}
	names := charNames(ov)
	out := make([]ContinuityFindingView, 0, len(stored.Findings))
	for _, f := range stored.Findings {
		out = append(out, findingViewFromStored(f, names))
	}
	return out, nil
}

// RunContinuity extracts (or replays) one bounded continuity audit
// stage under background (Extraction) admission — priority 6. The
// cast registry is the same-limit published cast; the provider
// receives only the permitted prefix plus the registry/task text
// appended after it.
func (s *Service) RunContinuity(ctx context.Context, owner, analysisID, sessionID string, req ContinuityRequest) (ContinuityResult, error) {
	if s == nil || s.db == nil || s.stages == nil || s.reader == nil ||
		strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || strings.TrimSpace(sessionID) == "" {
		return ContinuityResult{}, store.ErrInvalid
	}
	v, err := s.reader.Open(ctx, owner, sessionID)
	if err != nil {
		return ContinuityResult{}, err
	}
	defer v.Close()
	scope := v.Scope()
	snap, err := s.db.Snapshot(ctx, owner, analysisID)
	if err != nil {
		return ContinuityResult{}, err
	}
	if snap.WorkID != scope.WorkID {
		return ContinuityResult{}, store.ErrInvalid
	}
	prompt, err := v.Prompt(nil)
	if err != nil {
		return ContinuityResult{}, err
	}
	doc, err := s.db.Document(ctx, owner, scope.WorkID)
	if err != nil {
		return ContinuityResult{}, err
	}
	chapters, err := v.ReadingChapters()
	if err != nil {
		return ContinuityResult{}, err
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
		return ContinuityResult{}, err
	}
	storedFindings, err := s.db.Continuity(ctx, owner, analysisID, effective)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			storedFindings = store.StoredContinuity{Findings: []store.StoredFinding{}}
		} else {
			return ContinuityResult{}, err
		}
	}
	storedScenes, err := s.db.Scenes(ctx, owner, analysisID, effective)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			storedScenes = store.StoredScenes{Scenes: []store.StoredScene{}, Relations: []store.StoredRelation{}}
		} else {
			return ContinuityResult{}, err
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
		return ContinuityResult{}, store.ErrInvalid
	}

	reg := buildContinuityRegistry(ov, storedFindings.Findings, storedScenes.Scenes)
	spec := s.continuitySpec(analysisID, scope, reg, doc, throughResolved, effective, lo, hi, prompt.Source,
		ContinuityStageName, ContinuityStageVersion)
	if need, err := s.needsParts(spec); err != nil {
		return ContinuityResult{}, err
	} else if need {
		parts, err := s.partsFor(v, lo, hi)
		switch {
		case err == nil && len(parts) > 1:
			return s.runContinuityParts(v, owner, analysisID, reg, doc, ov, effective, throughResolved, parts)
		case err == nil && len(parts) == 1:
			spec.Source = parts[0].Source
			spec.TaskText = partNote(1, 1, parts[0].Span) + spec.TaskText
		case err != nil && !errors.Is(err, savant.ErrOversize):
			return ContinuityResult{}, err
		}
	}

	measureJobID, callsBefore, measureOK := s.measureContinuity(ctx, owner, scope, spec, spec.Source)
	out, err := s.stages.Run(v.Context(), spec)
	if err != nil {
		return ContinuityResult{}, err
	}
	parsed, _, counts, err := parsePublishedContinuity(analysisID, reg, doc, throughResolved, effective, lo, hi, out.Projection)
	if err != nil {
		return ContinuityResult{}, err
	}
	if err := v.Check(); err != nil {
		return ContinuityResult{}, err
	}
	rec := recordFromParsedContinuity(parsed, out.Revision)
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(v.Context()), 5*time.Second)
	stored, err := s.db.UpsertContinuity(writeCtx, owner, analysisID, effective, throughResolved, rec)
	cancel()
	if err != nil {
		return ContinuityResult{}, err
	}

	res := ContinuityResult{
		Findings:       continuityBatchView(stored, parsed, ov, reg.recollectionSpans),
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

// continuitySpec builds one continuity stage over chapters lo-hi from source,
// stored under stage/version. reg is the same-limit registry; doc and through
// bound evidence verification.
func (s *Service) continuitySpec(analysisID string, scope store.ReadingScope, reg continuityRegistry, doc *ingest.Document, throughResolved, effective, lo, hi int, source, stage, version string) analysis.Spec {
	return analysis.Spec{
		AnalysisID: analysisID, Scope: scope, Task: analysis.Extraction,
		Stage: stage, StageVersion: version, PromptVersion: prompts.ContinuityVersion,
		Schema: ContinuitySchema(), Model: savant.Model, RangeLo: lo, RangeHi: hi,
		RegistryHash:     analysis.RegistryHashOf(canonicalContinuityRegistryBytes(reg, lo, hi)),
		EffectiveThrough: &effective,
		Instructions:     prompts.Continuity, Edition: scope.EditionHash, Source: source,
		TaskText: continuityTaskText(reg, lo, hi),
		Transform: func(raw json.RawMessage) (json.RawMessage, error) {
			return transformContinuity(analysisID, reg, doc, throughResolved, lo, hi, effective, raw)
		},
		Validate: func(raw json.RawMessage) error {
			_, _, _, err := parsePublishedContinuity(analysisID, reg, doc, throughResolved, effective, lo, hi, raw)
			return err
		},
	}
}

// runContinuityParts reads a long text one part at a time, checking and
// recording each part against its own chapters. Finished parts are stored, so
// a retry pays only for what is missing.
func (s *Service) runContinuityParts(v *reader.View, owner, analysisID string, reg continuityRegistry, doc *ingest.Document, ov Overview, effective, throughResolved int, parts []stagePart) (ContinuityResult, error) {
	specs := make([]analysis.Spec, len(parts))
	for i, p := range parts {
		specs[i] = s.continuitySpec(analysisID, v.Scope(), reg, doc, throughResolved, effective,
			p.Range.From, p.Range.To, p.Source, ContinuityPartStage, ContinuityPartVersion)
		specs[i].TaskText = partNote(i+1, len(parts), p.Span) + specs[i].TaskText
	}
	var all parsedContinuity
	var counts evidence.Counts
	var last analysis.Outcome
	waiting, failures, err := s.runParts(v.Context(), specs, func(i int, out analysis.Outcome) error {
		parsed, _, c, err := parsePublishedContinuity(analysisID, reg, doc, throughResolved, effective,
			specs[i].RangeLo, specs[i].RangeHi, out.Projection)
		if err != nil {
			return err
		}
		counts.Exact += c.Exact
		counts.Ambiguous += c.Ambiguous
		counts.Rejected += c.Rejected
		rec := recordFromParsedContinuity(parsed, out.Revision)
		if len(rec.Findings) > 0 {
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(v.Context()), 5*time.Second)
			_, err = s.db.UpsertContinuity(writeCtx, owner, analysisID, effective, throughResolved, rec)
			cancel()
			if err != nil {
				return err
			}
		}
		all.findings = append(all.findings, parsed.findings...)
		last = out
		return nil
	})
	if err != nil {
		return ContinuityResult{}, err
	}
	if err := errors.Join(failures...); err != nil {
		return ContinuityResult{}, err
	}
	stored, err := s.db.Continuity(v.Context(), owner, analysisID, effective)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return ContinuityResult{}, err
		}
		stored = store.StoredContinuity{Findings: []store.StoredFinding{}}
	}
	return ContinuityResult{
		Findings:       continuityBatchView(stored, all, ov, reg.recollectionSpans),
		JobID:          last.JobID,
		ChargeRef:      last.ChargeRef,
		Revision:       last.Revision,
		CacheHit:       waiting == 0,
		EvidenceCounts: counts,
	}, nil
}

func continuityBatchView(stored store.StoredContinuity, parsed parsedContinuity, ov Overview, recollectionSpans []contInterval) []ContinuityFindingView {
	ids := make(map[string]bool, len(parsed.findings))
	for _, pf := range parsed.findings {
		ids[pf.id] = true
	}
	names := charNames(ov)
	out := []ContinuityFindingView{}
	for _, f := range stored.Findings {
		if ids[f.ID] {
			// Same derivation as the read path: a replay after
			// scenes landed reports the current flag even though
			// the stored row (and committed projection) still
			// carry the older cached derivation.
			f.Recollection = derivedRecollection(f, recollectionSpans)
			out = append(out, findingViewFromStored(f, names))
		}
	}
	return out
}

// measureContinuity resolves the durable continuity stage row for
// spec exactly as analysis.Stages.prepare does and reports its
// attempt count, for cache-hit attribution (see Service.Run).
func (s *Service) measureContinuity(ctx context.Context, owner string, scope store.ReadingScope, spec analysis.Spec, source string) (string, int, bool) {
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
		Stage:         ContinuityStageName,
		StageVersion:  ContinuityStageVersion,
		PromptVersion: prompts.ContinuityVersion,
		SchemaName:    ContinuitySchemaName,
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
		AnalysisID: spec.AnalysisID, Stage: ContinuityStageName, CacheKey: key, ScopeKey: scope.CacheKey(),
		SessionID: scope.ID, OwnerScope: parts.OwnerScope, StageVersion: ContinuityStageVersion,
		PromptVersion: prompts.ContinuityVersion, SchemaName: ContinuitySchemaName, SchemaHash: parts.SchemaHash,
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

// healContinuity re-materializes any committed continuity
// projections at this limit whose rows were lost to a crash
// between stage commit and recording. Best effort per projection:
// a projection that no longer strictly re-validates records
// nothing.
func (s *Service) healContinuity(ctx context.Context, owner, analysisID string, rawThrough, effective, throughResolved int, workID string) error {
	projections, err := s.stageProjections(ctx, owner, analysisID, ContinuityStageName, effective)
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
	stored, err := s.db.Continuity(ctx, owner, analysisID, effective)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			stored = store.StoredContinuity{Findings: []store.StoredFinding{}}
		} else {
			return err
		}
	}
	storedScenes, err := s.db.Scenes(ctx, owner, analysisID, effective)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			storedScenes = store.StoredScenes{Scenes: []store.StoredScene{}, Relations: []store.StoredRelation{}}
		} else {
			return err
		}
	}
	for _, proj := range projections {
		reg := buildContinuityRegistry(ov, stored.Findings, storedScenes.Scenes)
		var pub PublishedContinuity
		if err := jsonv2.Unmarshal(proj.Projection, &pub, jsonv2.RejectUnknownMembers(true)); err != nil {
			continue
		}
		conv, err := publishedContinuityToCandidate(pub, reg)
		if err != nil {
			continue
		}
		rawCand, err := json.Marshal(conv)
		if err != nil {
			continue
		}
		if _, _, _, err := parseContinuityCandidate(analysisID, reg, doc, throughResolved, proj.RangeLo, proj.RangeHi, rawCand); err != nil {
			continue
		}
		parsed, _, _, err := parsePublishedContinuity(analysisID, reg, doc, throughResolved, effective, proj.RangeLo, proj.RangeHi, proj.Projection)
		if err != nil {
			continue
		}
		// The published batch must survive in full: the strict
		// parse already guarantees every published finding
		// re-validates, so record it wholesale.
		rec := recordFromParsedContinuity(parsed, proj.Revision)
		if _, err := s.db.UpsertContinuity(ctx, owner, analysisID, effective, throughResolved, rec); err != nil {
			continue
		}
		if fresh, err := s.db.Continuity(ctx, owner, analysisID, effective); err == nil {
			stored = fresh
		}
	}
	return nil
}
