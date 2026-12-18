package atlas

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
	"github.com/nrynss/sagabreaker/prompts"
)

// Illustrations stage (T9.20): whole-book readings only. Savant draws the
// most important scene of each chapter as SVG with a verbatim quote and a
// one-line caption, plus portraits of the main characters with a
// describing quote. The whole book is the source of every call (the
// cached prefix), so chapters are batched five units per stage row to
// keep each reply under the output cap and leave room for a richly
// layered drawing per unit. A book with hundreds of chapters
// (the Mahabharata, the Bible) gets one scene per part/book instead of one
// per chapter: when a document has more than IllustrationLongBookChapters
// chapters, the unit is the volume (ingest.Volume: Part/Book/Volume), not
// the chapter.
//
// Every quote resolves Exact inside the whole book exactly like the other
// stages; an illustration whose quote does not resolve is dropped, never
// stored. Every SVG passes CleanSVG's allowlist before it is stored. The
// layer references cast characters for portraits, so it is hidden under
// any reading limit and invalidated with the cast, like scenes and
// continuity.

const (
	IllustrationsStageName    = "illustrations"
	IllustrationsStageVersion = "v1"
	IllustrationsSchemaName   = "illustrations"

	// IllustrationLongBookChapters is the part/book rule threshold: a
	// document with more chapters than this draws one scene per volume.
	// The King James Bible (66 chapters in this corpus) stays per
	// chapter; the Mahabharata (hundreds) goes per part.
	IllustrationLongBookChapters = 200

	MaxSceneIllustrations    = 10
	MaxPortraitIllustrations = 10
	// illustrationBatchUnits is the number of scene units per provider
	// call. Five (not ten) leaves each reply room for the richer drawings
	// the prompt asks for: one layered 4-16 KB SVG per unit, not a handful
	// of shapes.
	illustrationBatchUnits = 5
	maxIllustrationCaption = 512
	// illustrationMinUnitBytes is the shortest unit text worth a drawing
	// call: a chapter (or part) whose excerpt is smaller than this cannot
	// hold a scene, so it is recorded as skipped instead of dispatched and
	// retried. A table-of-contents entry is the typical case.
	illustrationMinUnitBytes = 200

	// IllustrationsReasoningEffort is the provider reasoning effort for
	// this stage only. Drawing a layered scene is more deliberate than
	// extraction, so it asks for medium instead of the low default.
	// Cost stays visible: reasoning is part of the output tokens the
	// provider reports (Usage.Reasoning), bounded by the stage's output
	// cap, and the reservation still prices that cap. Effort is not part
	// of the stage cache key, so a change to it must also bump
	// IllustrationsStageVersion or the prompt version.
	IllustrationsReasoningEffort = savant.ReasoningEffortMedium
)

// IllustrationsSchema is the strict extraction schema.
func IllustrationsSchema() *savant.Schema {
	return &savant.Schema{Name: IllustrationsSchemaName, Definition: []byte(illustrationsSchemaJSON)}
}

const illustrationsSchemaJSON = `{
  "type": "object",
  "properties": {
    "scenes": {"type": "array", "items": {"type": "object", "properties": {
      "key": {"type": "string"},
      "chapter": {"type": "integer"},
      "caption": {"type": "string"},
      "svg": {"type": "string"},
      "quote": {"type": "string"},
      "before": {"type": "string"},
      "after": {"type": "string"},
      "character_ref": {"type": "string"}
    }, "required": ["key", "chapter", "caption", "svg", "quote", "before", "after", "character_ref"], "additionalProperties": false}},
    "portraits": {"type": "array", "items": {"type": "object", "properties": {
      "key": {"type": "string"},
      "chapter": {"type": "integer"},
      "caption": {"type": "string"},
      "svg": {"type": "string"},
      "quote": {"type": "string"},
      "before": {"type": "string"},
      "after": {"type": "string"},
      "character_ref": {"type": "string"}
    }, "required": ["key", "chapter", "caption", "svg", "quote", "before", "after", "character_ref"], "additionalProperties": false}}
  },
  "required": ["scenes", "portraits"],
  "additionalProperties": false
}`

// IllustrationsRequest selects a chapter range. Zero values mean every
// batch of the whole book. Range bounds must lie inside the whole book;
// only whole-book sessions can run the stage.
type IllustrationsRequest struct {
	RangeLo int
	RangeHi int
}

// IllustrationView is one published illustration. EvidenceID/Passage name
// the exact verified quote; CharacterID/Name are set for portraits.
type IllustrationView struct {
	ID            string            `json:"id"`
	LocalKey      string            `json:"local_key,omitempty"`
	Ordinal       int               `json:"ordinal"`
	Kind          string            `json:"kind"`
	Chapter       int               `json:"chapter"`
	Caption       string            `json:"caption"`
	SVG           string            `json:"svg"`
	Quote         string            `json:"quote"`
	EvidenceID    string            `json:"evidence_id,omitempty"`
	Passage       *evidence.Passage `json:"passage,omitempty"`
	CharacterID   string            `json:"character_id,omitempty"`
	CharacterName string            `json:"character_name,omitempty"`
}

// IllustrationsView is the whole recorded layer at the caller's limit.
// Under any limit it is empty: a whole-book drawing may show what the
// reader has not reached.
type IllustrationsView struct {
	Through  int  `json:"through_chapter"`
	Complete bool `json:"complete"`
	// SkippedChapters lists the chapters of units that were deliberately
	// left undrawn (too short to draw, or still missing after their one
	// retry). It is sorted, and a book with skips still shows its other
	// drawings.
	SkippedChapters []int              `json:"skipped_chapters"`
	Scenes          []IllustrationView `json:"scenes"`
	Portraits       []IllustrationView `json:"portraits"`
}

// IllustrationsResult is one run: every batch's published illustrations
// plus receipts. CacheHit is true only when no batch dispatched a provider
// attempt.
type IllustrationsResult struct {
	Scenes          []IllustrationView `json:"scenes"`
	Portraits       []IllustrationView `json:"portraits"`
	SkippedChapters []int              `json:"skipped_chapters"`
	JobID           string             `json:"job_id"`
	ChargeRef       string             `json:"charge_ref,omitempty"`
	Revision        int64              `json:"revision"`
	CacheHit        bool               `json:"cache_hit"`
	ProviderUsage   *savant.Usage      `json:"provider_usage,omitempty"`
	EvidenceCounts  evidence.Counts    `json:"evidence_counts"`
}

// --- Units and batching ---

// illustrationUnit is one scene unit: a chapter, or a volume of a very
// long book. Chapter is the unit's first chapter (the prompt anchor).
type illustrationUnit struct {
	Lo, Hi  int
	Chapter int
	Label   string
}

// illustrationUnits applies the part/book rule: per chapter up to
// IllustrationLongBookChapters chapters, per volume beyond it.
func illustrationUnits(doc *ingest.Document) []illustrationUnit {
	if doc == nil || len(doc.Chapters) == 0 {
		return nil
	}
	var units []illustrationUnit
	if len(doc.Chapters) <= IllustrationLongBookChapters {
		for _, ch := range doc.Chapters {
			units = append(units, illustrationUnit{Lo: ch.Ordinal, Hi: ch.Ordinal, Chapter: ch.Ordinal})
		}
		return units
	}
	for _, ch := range doc.Chapters {
		n := len(units)
		if n > 0 && units[n-1].Hi+1 == ch.Ordinal && unitVolume(doc, units[n-1].Chapter) == ch.Volume {
			units[n-1].Hi = ch.Ordinal
			continue
		}
		label := fmt.Sprintf("part %d", ch.Volume)
		if ch.Volume >= 1 && ch.Volume <= len(doc.Volumes) && strings.TrimSpace(doc.Volumes[ch.Volume-1].Title) != "" {
			label = fmt.Sprintf("part %d %q", ch.Volume, strings.TrimSpace(doc.Volumes[ch.Volume-1].Title))
		}
		units = append(units, illustrationUnit{Lo: ch.Ordinal, Hi: ch.Ordinal, Chapter: ch.Ordinal, Label: label})
	}
	return units
}

func unitVolume(doc *ingest.Document, chapter int) int {
	if doc == nil || chapter < 1 || chapter > len(doc.Chapters) {
		return 0
	}
	return doc.Chapters[chapter-1].Volume
}

// illustrationBatch is one provider call: a contiguous chapter range and
// the units it should draw. Required units must each have a scene in the
// reply (a retry batch); an ordinary batch leaves it empty so a short reply
// can be completed by later retries instead of failing wholesale.
// KeyMarker distinguishes a retry's stage cache key from the original
// batch's when their ranges coincide (portraits-only, missing-unit).
// PortraitsOnly marks the one bounded portrait completion call: no scenes
// are requested and RemainingRefs lists the characters still undrawn.
type illustrationBatch struct {
	RangeLo, RangeHi int
	Units            []illustrationUnit
	Required         []illustrationUnit
	KeyMarker        string
	PortraitsOnly    bool
	RemainingRefs    []string
}

func illustrationBatches(units []illustrationUnit, size int) []illustrationBatch {
	if size < 1 {
		size = illustrationBatchUnits
	}
	var out []illustrationBatch
	for i := 0; i < len(units); i += size {
		j := i + size
		if j > len(units) {
			j = len(units)
		}
		chunk := units[i:j]
		out = append(out, illustrationBatch{
			RangeLo: chunk[0].Lo, RangeHi: chunk[len(chunk)-1].Hi, Units: chunk,
		})
	}
	return out
}

// illustrationUnitsInRange selects the whole book's units that overlap a
// chapter range. A retry range is exactly one unit's span, so this yields
// that unit (and the parse below can require it).
func illustrationUnitsInRange(doc *ingest.Document, lo, hi int) []illustrationUnit {
	all := illustrationUnits(doc)
	out := make([]illustrationUnit, 0, len(all))
	for _, u := range all {
		if u.Hi >= lo && u.Lo <= hi {
			out = append(out, u)
		}
	}
	return out
}

func unitLabel(u illustrationUnit) string {
	if u.Label != "" {
		return fmt.Sprintf("%s (chapters %d-%d)", u.Label, u.Lo, u.Hi)
	}
	if u.Lo == u.Hi {
		return fmt.Sprintf("chapter %d", u.Lo)
	}
	return fmt.Sprintf("chapters %d-%d", u.Lo, u.Hi)
}

// unitIndexForChapter names the unit a resolved passage belongs to.
func unitIndexForChapter(units []illustrationUnit, chapter int) int {
	for i, u := range units {
		if chapter >= u.Lo && chapter <= u.Hi {
			return i
		}
	}
	return -1
}

// missingUnits lists the requested units a parsed batch did not draw.
func missingUnits(units []illustrationUnit, scenes []parsedIllustration) []illustrationUnit {
	covered := make(map[int]bool, len(units))
	for _, sc := range scenes {
		if i := unitIndexForChapter(units, sc.passage.Chapter); i >= 0 {
			covered[i] = true
		}
	}
	var out []illustrationUnit
	for i, u := range units {
		if !covered[i] {
			out = append(out, u)
		}
	}
	return out
}

// portraitShortfall lists registry references still without a portrait,
// bounded by MaxPortraitIllustrations. Portraits are best effort after one
// completion retry, never a stage failure.
func portraitShortfall(reg illustrationRegistry, drawn []parsedIllustration) []string {
	remaining := MaxPortraitIllustrations - len(drawn)
	if remaining <= 0 {
		return nil
	}
	have := make(map[string]bool, len(drawn))
	for _, p := range drawn {
		if p.char != nil {
			have[p.char.ID] = true
		}
	}
	var refs []string
	for _, c := range reg.chars {
		if len(refs) >= remaining {
			break
		}
		if !have[c.ID] {
			refs = append(refs, c.Ref)
		}
	}
	return refs
}

// --- Registry (characters only) ---

type illustrationRegistry struct {
	chars        []regChar
	charByRef    map[string]int
	charNameByID map[string]string
}

func buildIllustrationRegistry(ov Overview) illustrationRegistry {
	base := buildSceneRegistry(ov, nil, nil)
	return illustrationRegistry{chars: base.chars, charByRef: base.charByRef, charNameByID: base.charNameByID}
}

func canonicalIllustrationRegistryBytes(reg illustrationRegistry, lo, hi int) []byte {
	return canonicalSceneRegistryBytes(sceneRegistry{chars: reg.chars}, lo, hi)
}

func illustrationTaskText(reg illustrationRegistry, b illustrationBatch, portraits bool, batchIndex, batchCount int) string {
	var sb strings.Builder
	if b.PortraitsOnly {
		fmt.Fprintf(&sb, "Portraits-only retry: the first call drew too few character portraits. Draw one portrait for each remaining character below (at most %d), using the registry reference. Return \"scenes\": [].\n", len(b.RemainingRefs))
		for _, ref := range b.RemainingRefs {
			idx, ok := reg.charByRef[ref]
			if !ok {
				continue
			}
			c := reg.chars[idx]
			aliases := "-"
			if len(c.Aliases) > 0 {
				aliases = strings.Join(c.Aliases, ", ")
			}
			fmt.Fprintf(&sb, "%s = %s %q first chapter %d aliases: %s\n", c.Ref, c.ID, c.Name, c.FirstChapter, aliases)
		}
		return sb.String()
	}
	fmt.Fprintf(&sb, "Whole-book illustration request: chapters %d-%d (batch %d of %d). Draw one scene for each unit:\n",
		b.RangeLo, b.RangeHi, batchIndex+1, batchCount)
	for _, u := range b.Units {
		if u.Lo == u.Hi {
			fmt.Fprintf(&sb, "- chapter %d\n", u.Lo)
		} else {
			label := u.Label
			if label == "" {
				label = fmt.Sprintf("part at chapter %d", u.Chapter)
			}
			fmt.Fprintf(&sb, "- %s: chapters %d-%d, one scene for the whole part\n", label, u.Lo, u.Hi)
		}
	}
	if len(b.Required) > 0 {
		sb.WriteString("A previous reply omitted these units. Draw exactly these, and no others:\n")
		for _, u := range b.Required {
			fmt.Fprintf(&sb, "- %s: chapter inside %d-%d\n", unitLabel(u), u.Lo, u.Hi)
		}
	}
	if portraits {
		sb.WriteString("Also draw portraits: one per main character below, at most ten, using the registry reference. Registry references:\n")
		for _, c := range reg.chars {
			aliases := "-"
			if len(c.Aliases) > 0 {
				aliases = strings.Join(c.Aliases, ", ")
			}
			fmt.Fprintf(&sb, "%s = %s %q first chapter %d aliases: %s\n", c.Ref, c.ID, c.Name, c.FirstChapter, aliases)
		}
	} else {
		sb.WriteString("Return scenes only; the portraits array must be empty.\n")
	}
	fmt.Fprintf(&sb, "Return at most %d scenes, one per unit above, each with a chapter inside %d-%d, a verbatim quote from that chapter, and a cleaned drawing.\n",
		len(b.Units), b.RangeLo, b.RangeHi)
	return sb.String()
}

// --- Model candidate ---

type candIllustration struct {
	Key          string `json:"key"`
	Chapter      int    `json:"chapter"`
	Caption      string `json:"caption"`
	SVG          string `json:"svg"`
	Quote        string `json:"quote"`
	Before       string `json:"before"`
	After        string `json:"after"`
	CharacterRef string `json:"character_ref"`
}

type candIllustrations struct {
	Scenes    []candIllustration `json:"scenes"`
	Portraits []candIllustration `json:"portraits"`
}

// --- Parsed ---

type parsedIllustration struct {
	cand     candIllustration
	kind     string
	passage  *evidence.Passage
	svg      string
	ordinal  int
	id       string
	char     *regChar
	charName string
}

type parsedIllustrations struct {
	scenes    []parsedIllustration
	portraits []parsedIllustration
	lo, hi    int
	required  []illustrationUnit
	// skipped lists the chapters of required units this reply left out
	// after the retry: sorted, unique, and expanded over a volume unit.
	skipped []int
}

// unitChapters expands a unit to every chapter it covers, so a skipped
// part reports each of its chapters (the note counts chapters, not units).
func unitChapters(u illustrationUnit) []int {
	out := make([]int, 0, u.Hi-u.Lo+1)
	for ch := u.Lo; ch <= u.Hi; ch++ {
		out = append(out, ch)
	}
	return out
}

// sortedUniqueInts normalizes a chapter list to the stored shape.
func sortedUniqueInts(in []int) []int {
	if len(in) == 0 {
		return []int{}
	}
	out := append([]int{}, in...)
	sort.Ints(out)
	n := 1
	for i := 1; i < len(out); i++ {
		if out[i] != out[n-1] {
			out[n] = out[i]
			n++
		}
	}
	return out[:n]
}

func illustrationIDFor(analysisID, kind, anchorToken string, passage *evidence.Passage, anchorOffset, ordinal int) (string, error) {
	if strings.TrimSpace(analysisID) == "" || passage == nil || ordinal < 0 || anchorOffset < 0 {
		return "", illustrationsErr("illustration id anchor inputs")
	}
	prefix := "ill_"
	if kind == store.IllustrationPortrait {
		prefix = "por_"
	}
	norm, err := normalizedMatch(anchorToken)
	if err != nil || norm == "" {
		return "", illustrationsErr("illustration id anchor token")
	}
	sum := identityHash(analysisID, kind, fmt.Sprintf("%d:%d", passage.Chapter, passage.Normalized.Start+anchorOffset), norm)
	out := prefix + sum[:32]
	if ordinal > 0 {
		out = fmt.Sprintf("%s_%d", out, ordinal)
	}
	return out, nil
}

// illustrationAnchorLess orders passages in telling order.
func illustrationAnchorLess(p, q *evidence.Passage) bool {
	if p == nil || q == nil {
		return p == nil && q != nil
	}
	if p.Chapter != q.Chapter {
		return p.Chapter < q.Chapter
	}
	if p.Original.Start != q.Original.Start {
		return p.Original.Start < q.Original.Start
	}
	return p.Original.End < q.Original.End
}

// illustrationsErr attributes an illustrations-stage validation failure
// to its stage.
func illustrationsErr(format string, args ...any) error {
	return stageFieldErr(IllustrationsStageName, format, args...)
}

// parseIllustrationsCandidate validates one raw or rebased candidate. It
// filters per illustration (a bad drawing or an unresolvable quote drops
// that illustration), keeps at most one scene per unit, and for every unit
// in `required` (a retry batch) that still has no scene records the unit's
// chapters as skipped: one undrawable unit is carried in the result, not
// raised as an error. A required unit outside the batch range is fatal, as
// are a malformed candidate and a missing array. It runs identically on
// maker, cache-hit and recovery paths.
func parseIllustrationsCandidate(analysisID string, reg illustrationRegistry, doc *ingest.Document, through, lo, hi int, portraits bool, required []illustrationUnit, raw []byte) (parsedIllustrations, candIllustrations, evidence.Counts, error) {
	var empty parsedIllustrations
	var emptyCand candIllustrations
	var counts evidence.Counts
	if doc == nil || strings.TrimSpace(analysisID) == "" || through < 1 || through > len(doc.Chapters) ||
		lo < 1 || hi < lo || hi > through {
		return empty, emptyCand, counts, illustrationsErr("document, limit or range")
	}
	var cand candIllustrations
	if err := jsonv2.Unmarshal(raw, &cand, jsonv2.RejectUnknownMembers(true)); err != nil {
		return empty, emptyCand, counts, illustrationsErr("malformed illustrations candidate")
	}
	if cand.Scenes == nil || cand.Portraits == nil {
		return empty, emptyCand, counts, illustrationsErr("missing illustration arrays")
	}
	if len(cand.Scenes) > MaxSceneIllustrations || len(cand.Portraits) > MaxPortraitIllustrations {
		return empty, emptyCand, counts, illustrationsErr("illustration counts out of bounds")
	}
	units := illustrationUnitsInRange(doc, lo, hi)

	resolve := func(quote string, chapter int, before, after string, bounded bool) *evidence.Passage {
		if chapter < 0 || chapter > through || len(quote) > maxQuoteBytes ||
			len(before) > maxAnchorBytes || len(after) > maxAnchorBytes {
			counts.Rejected++
			return nil
		}
		res, err := evidence.Resolve(doc, through, evidence.Candidate{Quote: quote, Chapter: chapter, Before: before, After: after})
		if err != nil {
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
		if bounded && (res.Passage.Chapter < lo || res.Passage.Chapter > hi) {
			return nil
		}
		return res.Passage
	}

	seenKeys := map[string]bool{}
	seenUnit := map[int]bool{}
	seenPortrait := map[string]bool{}
	var scenes, portraitList []parsedIllustration
	add := func(c *candIllustration, kind string) {
		if !validKey(c.Key) || seenKeys[c.Key] {
			return
		}
		seenKeys[c.Key] = true
		caption := strings.TrimSpace(c.Caption)
		if caption == "" || len(caption) > maxIllustrationCaption || strings.TrimSpace(c.SVG) == "" {
			return
		}
		cleaned, err := CleanSVG(c.SVG)
		if err != nil {
			counts.Rejected++
			return
		}
		if kind == store.IllustrationPortrait {
			if !portraits {
				return
			}
			idx, ok := reg.charByRef[c.CharacterRef]
			if !ok {
				return
			}
			p := resolve(c.Quote, c.Chapter, c.Before, c.After, false)
			if p == nil {
				return
			}
			ch := reg.chars[idx]
			key := fmt.Sprintf("%s|%s", ch.ID, passageKeyLocal(*p))
			if seenPortrait[key] {
				return
			}
			seenPortrait[key] = true
			c.Caption = caption
			portraitList = append(portraitList, parsedIllustration{cand: *c, kind: kind, passage: p, svg: cleaned, char: &ch, charName: ch.Name})
			return
		}
		p := resolve(c.Quote, c.Chapter, c.Before, c.After, true)
		if p == nil {
			return
		}
		// One scene per unit: a second drawing of the same chapter/part
		// is dropped, and a drawing outside every unit cannot happen
		// inside the bounded range but is dropped defensively.
		ui := unitIndexForChapter(units, p.Chapter)
		if ui < 0 || seenUnit[ui] {
			return
		}
		seenUnit[ui] = true
		c.Caption = caption
		scenes = append(scenes, parsedIllustration{cand: *c, kind: kind, passage: p, svg: cleaned})
	}
	for i := range cand.Scenes {
		add(&cand.Scenes[i], store.IllustrationScene)
	}
	for i := range cand.Portraits {
		add(&cand.Portraits[i], store.IllustrationPortrait)
	}
	var skipped []int
	for _, u := range required {
		idx := -1
		for i, du := range units {
			if du.Lo == u.Lo && du.Hi == u.Hi {
				idx = i
				break
			}
		}
		if idx < 0 {
			return empty, emptyCand, counts, illustrationsErr("required unit outside the batch range: %s", unitLabel(u))
		}
		if !seenUnit[idx] {
			skipped = append(skipped, unitChapters(u)...)
		}
	}

	sort.SliceStable(scenes, func(i, j int) bool {
		if illustrationAnchorLess(scenes[i].passage, scenes[j].passage) {
			return true
		}
		if illustrationAnchorLess(scenes[j].passage, scenes[i].passage) {
			return false
		}
		return scenes[i].cand.Key < scenes[j].cand.Key
	})
	sort.SliceStable(portraitList, func(i, j int) bool {
		ci, cj := portraitCharIndex(reg, portraitList[i]), portraitCharIndex(reg, portraitList[j])
		if ci != cj {
			return ci < cj
		}
		if illustrationAnchorLess(portraitList[i].passage, portraitList[j].passage) {
			return true
		}
		if illustrationAnchorLess(portraitList[j].passage, portraitList[i].passage) {
			return false
		}
		return portraitList[i].cand.Key < portraitList[j].cand.Key
	})
	for i := range scenes {
		scenes[i].ordinal = i
	}
	for i := range portraitList {
		portraitList[i].ordinal = i
	}
	scenes = assignIllustrationIDs(analysisID, scenes)
	portraitList = assignIllustrationIDs(analysisID, portraitList)
	return parsedIllustrations{scenes: scenes, portraits: portraitList, lo: lo, hi: hi, required: required,
		skipped: sortedUniqueInts(skipped)}, cand, counts, nil
}

func portraitCharIndex(reg illustrationRegistry, p parsedIllustration) int {
	if p.char == nil {
		return len(reg.chars)
	}
	for i := range reg.chars {
		if reg.chars[i].ID == p.char.ID {
			return i
		}
	}
	return len(reg.chars)
}

func passageKeyLocal(p evidence.Passage) string {
	return fmt.Sprintf("%d:%d-%d", p.Chapter, p.Original.Start, p.Original.End)
}

func assignIllustrationIDs(analysisID string, list []parsedIllustration) []parsedIllustration {
	seedCounts := map[string]int{}
	out := make([]parsedIllustration, 0, len(list))
	for i := range list {
		p := list[i]
		token, off, err := firstTokenOffset(p.cand.Quote)
		if err != nil {
			continue // No anchor token: never publish an unidentified drawing.
		}
		base, err := illustrationIDFor(analysisID, p.kind, token, p.passage, off, 0)
		if err != nil {
			continue
		}
		n := seedCounts[base]
		seedCounts[base]++
		if n > 0 {
			p.id = fmt.Sprintf("%s_%d", base, n)
		} else {
			p.id = base
		}
		p.ordinal = len(out)
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// --- Published projection ---

// PublishedIllustration is one committed illustration: Go ID, local key,
// kind, cleaned SVG, caption, the quote quadruple for exact re-resolution,
// its verified anchor, and (portraits) the cast reference by content.
type PublishedIllustration struct {
	ID            string         `json:"id"`
	LocalKey      string         `json:"local_key"`
	Kind          string         `json:"kind"`
	Chapter       int            `json:"chapter"`
	Caption       string         `json:"caption"`
	SVG           string         `json:"svg"`
	Quote         string         `json:"quote"`
	ChapterHint   int            `json:"chapter_hint"`
	Before        string         `json:"before"`
	After         string         `json:"after"`
	Anchor        EvidenceAnchor `json:"anchor"`
	CharacterRef  string         `json:"character_ref,omitempty"`
	CharacterID   string         `json:"character_id,omitempty"`
	CharacterName string         `json:"character_name,omitempty"`
	FirstChapter  int            `json:"first_chapter,omitempty"`
}

// PublishedUnit is one unit a retry batch required a scene for.
type PublishedUnit struct {
	Lo int `json:"lo"`
	Hi int `json:"hi"`
}

// PublishedIllustrations is the projection committed for one batch.
// SkippedChapters is the sorted expansion of the required units this reply
// left undrawn: a retry that still omits a chapter commits an honest skip
// instead of failing the whole stage.
type PublishedIllustrations struct {
	Through         int                     `json:"through_chapter"`
	RangeLo         int                     `json:"range_lo"`
	RangeHi         int                     `json:"range_hi"`
	RequiredUnits   []PublishedUnit         `json:"required_units"`
	SkippedChapters []int                   `json:"skipped_chapters"`
	Scenes          []PublishedIllustration `json:"scenes"`
	Portraits       []PublishedIllustration `json:"portraits"`
}

func publishedUnits(units []illustrationUnit) []PublishedUnit {
	out := make([]PublishedUnit, 0, len(units))
	for _, u := range units {
		out = append(out, PublishedUnit{Lo: u.Lo, Hi: u.Hi})
	}
	return out
}

func unitsFromPublished(in []PublishedUnit) []illustrationUnit {
	out := make([]illustrationUnit, 0, len(in))
	for _, u := range in {
		out = append(out, illustrationUnit{Lo: u.Lo, Hi: u.Hi, Chapter: u.Lo})
	}
	return out
}

func buildPublishedIllustrations(parsed parsedIllustrations, effectiveThrough int) PublishedIllustrations {
	pub := PublishedIllustrations{
		Through: effectiveThrough, RangeLo: parsed.lo, RangeHi: parsed.hi,
		RequiredUnits: publishedUnits(parsed.required), SkippedChapters: sortedUniqueInts(parsed.skipped),
		Scenes: []PublishedIllustration{}, Portraits: []PublishedIllustration{},
	}
	one := func(p parsedIllustration) PublishedIllustration {
		out := PublishedIllustration{
			ID: p.id, LocalKey: p.cand.Key, Kind: p.kind, Chapter: p.passage.Chapter,
			Caption: p.cand.Caption, SVG: p.svg,
			Quote: p.cand.Quote, ChapterHint: p.cand.Chapter,
			Before: p.cand.Before, After: p.cand.After,
			Anchor: anchorOf(p.passage),
		}
		if p.char != nil {
			out.CharacterRef = p.char.Ref
			out.CharacterID = p.char.ID
			out.CharacterName = p.char.Name
			out.FirstChapter = p.char.FirstChapter
		}
		return out
	}
	for _, p := range parsed.scenes {
		pub.Scenes = append(pub.Scenes, one(p))
	}
	for _, p := range parsed.portraits {
		pub.Portraits = append(pub.Portraits, one(p))
	}
	return pub
}

// publishedIllustrationsToCandidateRaw rebuilds the candidate through the
// stored maker references, without caller-specific checks.
func publishedIllustrationsToCandidateRaw(pub PublishedIllustrations) (candIllustrations, error) {
	var empty candIllustrations
	if pub.Scenes == nil || pub.Portraits == nil {
		return empty, illustrationsErr("published illustrations shape")
	}
	cand := candIllustrations{Scenes: make([]candIllustration, 0, len(pub.Scenes)), Portraits: make([]candIllustration, 0, len(pub.Portraits))}
	convert := func(items []PublishedIllustration) ([]candIllustration, error) {
		out := make([]candIllustration, 0, len(items))
		for _, it := range items {
			if it.ID == "" || it.LocalKey == "" {
				return nil, illustrationsErr("published illustration shape")
			}
			out = append(out, candIllustration{
				Key: it.LocalKey, Chapter: it.ChapterHint, Caption: it.Caption, SVG: it.SVG,
				Quote: it.Quote, Before: it.Before, After: it.After, CharacterRef: it.CharacterRef,
			})
		}
		return out, nil
	}
	var err error
	if cand.Scenes, err = convert(pub.Scenes); err != nil {
		return empty, err
	}
	if cand.Portraits, err = convert(pub.Portraits); err != nil {
		return empty, err
	}
	return cand, nil
}

// publishedIllustrationsToCandidate is the lenient Transform direction:
// it maps a maker's portrait references onto THIS caller's registry by
// content (stored reference plus name/first-chapter, falling back to a
// unique name+first-chapter match). Salted IDs are never lookup keys.
func publishedIllustrationsToCandidate(pub PublishedIllustrations, reg illustrationRegistry) (candIllustrations, error) {
	cand, err := publishedIllustrationsToCandidateRaw(pub)
	if err != nil {
		return cand, err
	}
	mapChar := func(ref, name string, firstChapter int) (string, error) {
		if idx, ok := reg.charByRef[ref]; ok && reg.chars[idx].Name == name {
			return ref, nil
		}
		match := ""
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
		return "", illustrationsErr("published character %q cannot be rebased", ref)
	}
	for i, it := range pub.Portraits {
		ref, err := mapChar(it.CharacterRef, it.CharacterName, it.FirstChapter)
		if err != nil {
			return candIllustrations{}, err
		}
		cand.Portraits[i].CharacterRef = ref
	}
	for i := range cand.Scenes {
		cand.Scenes[i].CharacterRef = ""
	}
	return cand, nil
}

// parsePublishedIllustrations strictly validates committed bytes for this
// caller: through and range must match, the candidate rebuilt through
// stored refs must re-validate, and every published ID, anchor, drawing,
// caption, kind and character must match the values re-derived here.
func parsePublishedIllustrations(analysisID string, reg illustrationRegistry, doc *ingest.Document, through, effectiveThrough, lo, hi int, portraits bool, raw []byte) (parsedIllustrations, candIllustrations, evidence.Counts, error) {
	var empty parsedIllustrations
	var emptyCand candIllustrations
	var counts evidence.Counts
	var pub PublishedIllustrations
	if err := jsonv2.Unmarshal(raw, &pub, jsonv2.RejectUnknownMembers(true)); err != nil {
		return empty, emptyCand, counts, illustrationsErr("malformed published illustrations")
	}
	if pub.Through != effectiveThrough || pub.RangeLo != lo || pub.RangeHi != hi {
		return empty, emptyCand, counts, illustrationsErr("published illustrations through or range mismatch")
	}
	conv, err := publishedIllustrationsToCandidateRaw(pub)
	if err != nil {
		return empty, emptyCand, counts, err
	}
	rawCand, err := json.Marshal(conv)
	if err != nil {
		return empty, emptyCand, counts, illustrationsErr("candidate rebuild")
	}
	required := unitsFromPublished(pub.RequiredUnits)
	parsed, _, counts2, err := parseIllustrationsCandidate(analysisID, reg, doc, through, lo, hi, portraits, required, rawCand)
	if err != nil {
		return empty, emptyCand, counts2, err
	}
	counts = counts2
	if len(parsed.scenes) != len(pub.Scenes) || len(parsed.portraits) != len(pub.Portraits) ||
		len(parsed.required) != len(pub.RequiredUnits) {
		return empty, emptyCand, counts, illustrationsErr("published illustrations size mismatch")
	}
	for i, u := range pub.RequiredUnits {
		if parsed.required[i].Lo != u.Lo || parsed.required[i].Hi != u.Hi {
			return empty, emptyCand, counts, illustrationsErr("published illustrations required unit mismatch")
		}
	}
	if !slices.Equal(parsed.skipped, pub.SkippedChapters) {
		return empty, emptyCand, counts, illustrationsErr("published illustrations skipped chapter mismatch")
	}
	compare := func(got []parsedIllustration, want []PublishedIllustration) error {
		for i := range want {
			g := got[i]
			w := want[i]
			if g.id != w.ID || g.kind != w.Kind || g.cand.Key != w.LocalKey ||
				g.passage.Chapter != w.Chapter || anchorOf(g.passage) != w.Anchor ||
				g.svg != w.SVG || g.cand.Caption != w.Caption {
				return illustrationsErr("published illustration mismatch")
			}
			if w.Kind == store.IllustrationPortrait {
				if g.char == nil || g.char.Ref != w.CharacterRef || g.char.ID != w.CharacterID ||
					g.char.Name != w.CharacterName || g.char.FirstChapter != w.FirstChapter {
					return illustrationsErr("published illustration character mismatch")
				}
			} else if w.CharacterRef != "" || w.CharacterID != "" {
				return illustrationsErr("published scene carries a character")
			}
		}
		return nil
	}
	if err := compare(parsed.scenes, pub.Scenes); err != nil {
		return empty, emptyCand, counts, err
	}
	if err := compare(parsed.portraits, pub.Portraits); err != nil {
		return empty, emptyCand, counts, err
	}
	return parsed, conv, counts, nil
}

// transformIllustrations is the Spec.Transform: raw candidates go through
// the filtering parse; already-published bytes are rebased onto this
// caller and re-emitted as published bytes for this caller.
func transformIllustrations(analysisID string, reg illustrationRegistry, doc *ingest.Document, through, lo, hi, effectiveThrough int, portraits bool, required []illustrationUnit, raw []byte) ([]byte, error) {
	var probe struct {
		Through *int `json:"through_chapter"`
		Scenes  []struct {
			ID string `json:"id"`
		} `json:"scenes"`
	}
	published := false
	if err := json.Unmarshal(raw, &probe); err == nil &&
		(probe.Through != nil || (len(probe.Scenes) > 0 && probe.Scenes[0].ID != "")) {
		published = true
	}
	var parsed parsedIllustrations
	var err error
	if published {
		var pub PublishedIllustrations
		if err := jsonv2.Unmarshal(raw, &pub, jsonv2.RejectUnknownMembers(true)); err != nil {
			return nil, illustrationsErr("malformed published illustrations")
		}
		conv, convErr := publishedIllustrationsToCandidate(pub, reg)
		if convErr != nil {
			return nil, convErr
		}
		rawCand, mErr := json.Marshal(conv)
		if mErr != nil {
			return nil, illustrationsErr("candidate rebuild")
		}
		parsed, _, _, err = parseIllustrationsCandidate(analysisID, reg, doc, through, lo, hi, portraits, unitsFromPublished(pub.RequiredUnits), rawCand)
	} else {
		parsed, _, _, err = parseIllustrationsCandidate(analysisID, reg, doc, through, lo, hi, portraits, required, raw)
	}
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(buildPublishedIllustrations(parsed, effectiveThrough))
	if err != nil {
		return nil, illustrationsErr("published illustrations marshal")
	}
	return out, nil
}

// recordFromParsedIllustrations builds the store record for one batch.
func recordFromParsedIllustrations(parsed parsedIllustrations, stageRevision int64) store.IllustrationsRecord {
	rec := store.IllustrationsRecord{StageRevision: stageRevision,
		Illustrations: []store.IllustrationRecord{}, SkippedChapters: sortedUniqueInts(parsed.skipped)}
	add := func(p parsedIllustration) {
		il := store.IllustrationRecord{
			StableID: p.id, LocalKey: p.cand.Key, Ordinal: p.ordinal, Kind: p.kind,
			Chapter: p.passage.Chapter, Caption: p.cand.Caption, SVG: p.svg,
			Quote: evidence.Candidate{Quote: p.cand.Quote, Chapter: p.cand.Chapter, Before: p.cand.Before, After: p.cand.After},
		}
		if p.char != nil {
			il.CharacterID = p.char.ID
		}
		rec.Illustrations = append(rec.Illustrations, il)
	}
	for _, p := range parsed.scenes {
		add(p)
	}
	for _, p := range parsed.portraits {
		p.ordinal += len(parsed.scenes)
		add(p)
	}
	return rec
}

func illustrationViewFromStored(il store.StoredIllustration, names map[string]string) IllustrationView {
	v := IllustrationView{
		ID: il.ID, LocalKey: il.LocalKey, Ordinal: il.Ordinal, Kind: il.Kind,
		Chapter: il.Chapter, Caption: il.Caption, SVG: il.SVG,
		EvidenceID: il.EvidenceID, CharacterID: il.CharacterID,
	}
	if il.Passage != nil {
		v.Quote = il.Passage.Highlight
		v.Passage = il.Passage
	}
	if il.CharacterID != "" {
		v.CharacterName = names[il.CharacterID]
	}
	return v
}

// validStoredIllustrations revalidates rows against the CURRENT cast and
// the safety caps: a portrait of a character who left the cast is never
// surfaced, and a row whose SVG no longer passes the basic guard is
// dropped. Read-time ordinals are global per kind (stored ordinals are
// batch-local).
func validStoredIllustrations(ov Overview, stored store.StoredIllustrations) store.StoredIllustrations {
	charIDs := make(map[string]bool, len(ov.Characters))
	for _, c := range ov.Characters {
		charIDs[c.ID] = true
	}
	out := store.StoredIllustrations{Through: stored.Through, Illustrations: []store.StoredIllustration{},
		SkippedChapters: stored.SkippedChapters}
	for _, il := range stored.Illustrations {
		if !store.ValidIllustrationKind(il.Kind) || il.Passage == nil ||
			il.Caption == "" || il.SVG == "" || len(il.SVG) > store.MaxIllustrationSVGBytes || !basicSVGSafeLocal(il.SVG) {
			continue
		}
		if il.Kind == store.IllustrationPortrait && !charIDs[il.CharacterID] {
			continue
		}
		if il.Kind == store.IllustrationScene && il.CharacterID != "" {
			continue
		}
		out.Illustrations = append(out.Illustrations, il)
	}
	return out
}

// basicSVGSafeLocal mirrors the store's defence-in-depth guard so a row
// edited outside the store is still never surfaced with active content.
func basicSVGSafeLocal(svg string) bool {
	low := strings.ToLower(strings.TrimSpace(svg))
	if !strings.HasPrefix(low, "<svg") {
		return false
	}
	for _, bad := range []string{"<script", "javascript:", "onload=", "onerror=", "<foreignobject", "<image", "<use", "xlink:href"} {
		if strings.Contains(low, bad) {
			return false
		}
	}
	return true
}

// loadIllustrationsAt is the shared read path. A restricted limit is the
// empty picture by construction: no row is even read, so a whole-book
// drawing can never leak under a limit.
func (s *Service) loadIllustrationsAt(ctx context.Context, owner, analysisID string, through int) (Overview, store.StoredIllustrations, bool, error) {
	effective, workID, err := s.normalizeThrough(ctx, owner, analysisID, through)
	if err != nil {
		return Overview{}, store.StoredIllustrations{}, false, err
	}
	ov, err := s.Get(ctx, owner, analysisID, through)
	if err != nil {
		return Overview{}, store.StoredIllustrations{}, false, err
	}
	if effective != 0 {
		return ov, store.StoredIllustrations{Through: effective, Illustrations: []store.StoredIllustration{}}, false, nil
	}
	_ = s.healIllustrations(ctx, owner, analysisID, through, workID)
	stored, err := s.db.Illustrations(ctx, owner, analysisID, effective)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			stored = store.StoredIllustrations{Through: effective, Illustrations: []store.StoredIllustration{}}
		} else {
			return Overview{}, store.StoredIllustrations{}, false, err
		}
	}
	valid := validStoredIllustrations(ov, stored)
	doc, err := s.db.Document(ctx, owner, workID)
	if err != nil {
		return Overview{}, store.StoredIllustrations{}, false, err
	}
	units := illustrationUnits(doc)
	// Telling order at read time: chapter, then anchor. Batch-local stored
	// ordinals never order the layer across batches.
	sort.SliceStable(valid.Illustrations, func(i, j int) bool {
		a, b := valid.Illustrations[i], valid.Illustrations[j]
		if a.Chapter != b.Chapter {
			return a.Chapter < b.Chapter
		}
		as, bs := 0, 0
		if a.Passage != nil {
			as = a.Passage.Original.Start
		}
		if b.Passage != nil {
			bs = b.Passage.Original.Start
		}
		if as != bs {
			return as < bs
		}
		return a.ID < b.ID
	})
	// One scene per unit: keep the first, drop extras a retry or an older
	// run may have left in the same chapter/part, and measure coverage.
	seen := make([]bool, len(units))
	var kept []store.StoredIllustration
	for _, il := range valid.Illustrations {
		if il.Kind == store.IllustrationScene && il.Passage != nil {
			ui := unitIndexForChapter(units, il.Passage.Chapter)
			if ui < 0 || seen[ui] {
				continue
			}
			seen[ui] = true
		}
		kept = append(kept, il)
	}
	valid.Illustrations = kept
	complete := len(units) > 0
	var missing []int
	for i, c := range seen {
		if !c {
			complete = false
			missing = append(missing, i)
		}
	}
	// A skip explains a missing unit only when every chapter of that unit
	// was recorded as skipped. With an unexplained gap the layer keeps the
	// old rule (hidden, never shown as if it were the whole book); with
	// every gap explained the rest of the book is shown beside an honest
	// skip count.
	skipSet := make(map[int]bool, len(valid.SkippedChapters))
	for _, ch := range valid.SkippedChapters {
		skipSet[ch] = true
	}
	var explained []int
	if !complete {
		all := true
		for _, ui := range missing {
			for ch := units[ui].Lo; ch <= units[ui].Hi; ch++ {
				if skipSet[ch] {
					explained = append(explained, ch)
				} else {
					all = false
				}
			}
		}
		if !all {
			explained = nil
		}
	}
	valid.SkippedChapters = sortedUniqueInts(explained)
	return ov, valid, complete, nil
}

// ListIllustrations returns the recorded whole-book illustrations at the
// caller's limit. Under any limit both lists are empty (never an error):
// the layer is whole-book only until a limit-safe version exists. An
// incomplete scene layer whose gaps are all recorded skips is shown with
// skipped_chapters and complete=false; an incomplete layer with an
// unexplained gap is hidden, so a partial set is never shown as if it were
// the book.
func (s *Service) ListIllustrations(ctx context.Context, owner, analysisID string, through int) (IllustrationsView, error) {
	if s == nil || s.db == nil {
		return IllustrationsView{}, store.ErrInvalid
	}
	ov, stored, complete, err := s.loadIllustrationsAt(ctx, owner, analysisID, through)
	if err != nil {
		return IllustrationsView{}, err
	}
	names := charNames(ov)
	skipped := stored.SkippedChapters
	if skipped == nil {
		skipped = []int{}
	}
	view := IllustrationsView{Through: stored.Through, Complete: complete, SkippedChapters: skipped,
		Scenes: []IllustrationView{}, Portraits: []IllustrationView{}}
	for _, il := range stored.Illustrations {
		v := illustrationViewFromStored(il, names)
		if il.Kind == store.IllustrationPortrait {
			if len(view.Portraits) >= MaxPortraitIllustrations {
				continue
			}
			v.Ordinal = len(view.Portraits)
			view.Portraits = append(view.Portraits, v)
		} else {
			v.Ordinal = len(view.Scenes)
			view.Scenes = append(view.Scenes, v)
		}
	}
	if !complete && len(skipped) == 0 {
		view.Scenes = []IllustrationView{}
	}
	return view, nil
}

// RunIllustrations extracts (or replays) the whole-book illustrations in
// batches. It refuses any restricted limit: the drawing is made from the
// whole book and may show what a limited reader has not reached. Each
// batch is its own stage row (range = its units) sharing the whole-book
// source prefix, so a replay of every batch costs no provider call.
func (s *Service) RunIllustrations(ctx context.Context, owner, analysisID, sessionID string, req IllustrationsRequest) (IllustrationsResult, error) {
	if s == nil || s.db == nil || s.stages == nil || s.reader == nil ||
		strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || strings.TrimSpace(sessionID) == "" {
		return IllustrationsResult{}, store.ErrInvalid
	}
	v, err := s.reader.Open(ctx, owner, sessionID)
	if err != nil {
		return IllustrationsResult{}, err
	}
	defer v.Close()
	scope := v.Scope()
	snap, err := s.db.Snapshot(ctx, owner, analysisID)
	if err != nil {
		return IllustrationsResult{}, err
	}
	if snap.WorkID != scope.WorkID {
		return IllustrationsResult{}, store.ErrInvalid
	}
	prompt, err := v.Prompt(nil)
	if err != nil {
		return IllustrationsResult{}, err
	}
	doc, err := s.db.Document(ctx, owner, scope.WorkID)
	if err != nil {
		return IllustrationsResult{}, err
	}
	chapters, err := v.ReadingChapters()
	if err != nil {
		return IllustrationsResult{}, err
	}
	totalChapters := len(doc.Chapters)
	doc.Chapters = chapters
	throughResolved := v.Through()
	effective := scope.Through
	if effective != 0 && effective == totalChapters {
		effective = 0
	}
	if effective != 0 {
		return IllustrationsResult{}, store.ErrInvalid
	}

	ov, err := s.Get(ctx, owner, analysisID, scope.Through)
	if err != nil {
		return IllustrationsResult{}, err
	}
	reg := buildIllustrationRegistry(ov)
	units := illustrationUnits(doc)
	lo, hi := req.RangeLo, req.RangeHi
	if lo == 0 && hi == 0 {
		lo, hi = 1, throughResolved
	} else {
		if lo == 0 {
			lo = 1
		}
		if hi == 0 {
			hi = throughResolved
		}
		if lo < 1 || hi < lo || hi > throughResolved {
			return IllustrationsResult{}, store.ErrInvalid
		}
		selected := make([]illustrationUnit, 0, len(units))
		for _, u := range units {
			if u.Hi >= lo && u.Lo <= hi {
				selected = append(selected, u)
			}
		}
		units = selected
	}
	// Units too short to hold a scene are never dispatched (and never
	// retried): they are recorded as skipped so the rest of the book still
	// runs and the read path can say what is missing.
	var short []int
	drawable := make([]illustrationUnit, 0, len(units))
	for _, u := range units {
		if illustrationUnitTooShort(doc, u) {
			short = append(short, unitChapters(u)...)
			continue
		}
		drawable = append(drawable, u)
	}
	units = drawable
	batches := illustrationBatches(units, illustrationBatchUnits)

	res := IllustrationsResult{CacheHit: true, SkippedChapters: []int{}}
	skipped := append([]int{}, short...)
	// persistSkips records every chapter this run could not draw: short units
	// never reach a stage row, and a retry that errored never commits its skip
	// projection. Without this the result would name skips the read path never
	// sees, hiding the drawings that did succeed. It is idempotent, and a
	// chapter drawn by another batch keeps its drawing (the store ignores a
	// skip for an already drawn chapter).
	persistSkips := func(list []int) error {
		all := sortedUniqueInts(list)
		if len(all) == 0 {
			return nil
		}
		rec := store.IllustrationsRecord{StageRevision: res.Revision, SkippedChapters: all}
		_, err := s.db.UpsertIllustrations(ctx, owner, analysisID, effective, throughResolved, rec)
		return err
	}
	if len(batches) == 0 {
		shortSkips := sortedUniqueInts(short)
		if err := persistSkips(shortSkips); err != nil {
			return res, err
		}
		view, lerr := s.ListIllustrations(ctx, owner, analysisID, scope.Through)
		if lerr != nil {
			return IllustrationsResult{}, lerr
		}
		res.Scenes, res.Portraits, res.SkippedChapters = view.Scenes, view.Portraits, view.SkippedChapters
		if len(shortSkips) > 0 {
			slog.Warn("illustrations: chapters could not be drawn",
				"analysis_id", analysisID, "skipped", len(shortSkips), "chapters", shortSkips)
		}
		if len(view.Scenes) == 0 && len(view.Portraits) == 0 && len(res.SkippedChapters) > 0 {
			return res, fmt.Errorf("illustrations: nothing could be drawn (%d chapters skipped)", len(res.SkippedChapters))
		}
		return res, nil
	}

	schema := IllustrationsSchema()
	var usage savant.Usage
	usageAny := false

	// runBatch dispatches one stage row (a scene batch, a missing-unit
	// retry or the portraits-only retry), records its published drawings
	// and folds its receipts into res. It is the only place that calls the
	// provider machinery, so every retry is bounded by the batches it is
	// given.
	runBatch := func(batch illustrationBatch, portraits bool, batchIndex, batchCount int) (parsedIllustrations, error) {
		regBytes := canonicalIllustrationRegistryBytes(reg, batch.RangeLo, batch.RangeHi)
		if batch.KeyMarker != "" {
			// Distinct cache key when a retry shares the original
			// batch's range (portraits-only, or a one-unit retry that
			// lands inside it).
			regBytes = append(regBytes, []byte("\x00"+batch.KeyMarker)...)
		}
		registryHash := analysis.RegistryHashOf(regBytes)
		spec := analysis.Spec{
			AnalysisID: analysisID, Scope: scope, Task: analysis.Extraction,
			Stage: IllustrationsStageName, StageVersion: IllustrationsStageVersion, PromptVersion: prompts.IllustrationsVersion,
			Schema: schema, Model: savant.Model, RangeLo: batch.RangeLo, RangeHi: batch.RangeHi,
			RegistryHash:     registryHash,
			EffectiveThrough: &effective,
			Instructions:     prompts.Illustrations, Edition: scope.EditionHash, Source: prompt.Source,
			ReasoningEffort: IllustrationsReasoningEffort,
			TaskText:        illustrationTaskText(reg, batch, portraits, batchIndex, batchCount),
			Transform: func(raw json.RawMessage) (json.RawMessage, error) {
				return transformIllustrations(analysisID, reg, doc, throughResolved, batch.RangeLo, batch.RangeHi, effective, portraits, batch.Required, raw)
			},
			Validate: func(raw json.RawMessage) error {
				_, _, _, err := parsePublishedIllustrations(analysisID, reg, doc, throughResolved, effective, batch.RangeLo, batch.RangeHi, portraits, raw)
				return err
			},
		}
		measureJobID, callsBefore, measureOK := s.measureIllustrations(ctx, owner, scope, spec, prompt.Source)
		out, err := s.stages.Run(v.Context(), spec)
		if err != nil {
			return parsedIllustrations{}, err
		}
		parsed, _, counts, err := parsePublishedIllustrations(analysisID, reg, doc, throughResolved, effective, batch.RangeLo, batch.RangeHi, portraits, out.Projection)
		if err != nil {
			return parsedIllustrations{}, err
		}
		if err := v.Check(); err != nil {
			return parsedIllustrations{}, err
		}
		rec := recordFromParsedIllustrations(parsed, out.Revision)
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(v.Context()), 5*time.Second)
		_, werr := s.db.UpsertIllustrations(writeCtx, owner, analysisID, effective, throughResolved, rec)
		cancel()
		if werr != nil {
			return parsedIllustrations{}, werr
		}
		res.JobID = out.JobID
		res.ChargeRef = out.ChargeRef
		res.Revision = out.Revision
		res.EvidenceCounts.Exact += counts.Exact
		res.EvidenceCounts.Ambiguous += counts.Ambiguous
		res.EvidenceCounts.Rejected += counts.Rejected
		if measureOK {
			jobID := measureJobID
			if out.JobID != "" {
				jobID = out.JobID
			}
			hit := false
			if calls, err := s.db.CallsForJob(ctx, owner, jobID); err == nil && len(calls) >= callsBefore {
				window := calls[callsBefore:]
				hit = len(window) == 0
				for _, c := range window {
					charge, err := s.db.Charge(ctx, c.ID)
					if err == nil && charge.Usage != nil {
						usage.Input += charge.Usage.Input
						usage.CachedInput += charge.Usage.CachedInput
						usage.Output += charge.Usage.Output
						usage.Reasoning += charge.Usage.Reasoning
						usage.Total += charge.Usage.Total
						usageAny = true
					}
				}
			}
			if !hit {
				res.CacheHit = false
			}
		} else {
			res.CacheHit = false
		}
		return parsed, nil
	}

	for bi, batch := range batches {
		// Portraits are book-wide, so they are requested once, in the
		// first batch; later batches are scenes only and their prompts
		// say the portraits array must be empty.
		parsed, err := runBatch(batch, bi == 0, bi, len(batches))
		if err != nil {
			return res, err
		}
		if bi == 0 {
			// One bounded portrait completion call: if the first reply
			// drew fewer portraits than the cast can hold (at most ten),
			// ask once for the remaining characters. Portraits are best
			// effort after that, never a stage failure.
			if refs := portraitShortfall(reg, parsed.portraits); len(refs) > 0 {
				retry := illustrationBatch{
					RangeLo: 1, RangeHi: throughResolved, PortraitsOnly: true,
					RemainingRefs: refs, KeyMarker: "portraits-only:" + strings.Join(refs, ","),
				}
				_, _ = runBatch(retry, true, bi, len(batches))
			}
		}
		// One bounded missing-unit retry per undrawn unit. The retry is
		// still asked to contain that unit, but a reply that omits it
		// again commits an honest skip (its projection carries
		// skipped_chapters) instead of failing the whole stage: one
		// undrawable chapter must not cost the rest of the book. A retry
		// that errors outright is skipped the same way.
		for _, u := range missingUnits(batch.Units, parsed.scenes) {
			retry := illustrationBatch{
				RangeLo: u.Lo, RangeHi: u.Hi, Units: []illustrationUnit{u},
				Required:  []illustrationUnit{u},
				KeyMarker: fmt.Sprintf("missing-unit:%d-%d", u.Lo, u.Hi),
			}
			retried, rerr := runBatch(retry, false, bi, len(batches))
			if rerr != nil {
				slog.Warn("illustrations: leaving a unit undrawn after its retry",
					"analysis_id", analysisID, "unit", unitLabel(u), "error", rerr)
				skipped = append(skipped, unitChapters(u)...)
				continue
			}
			if len(retried.skipped) > 0 {
				slog.Warn("illustrations: unit still undrawn after its retry",
					"analysis_id", analysisID, "unit", unitLabel(u), "chapters", retried.skipped)
				skipped = append(skipped, retried.skipped...)
			}
		}
	}
	if usageAny {
		res.ProviderUsage = &usage
	}
	if err := persistSkips(skipped); err != nil {
		return res, err
	}
	view, err := s.ListIllustrations(ctx, owner, analysisID, scope.Through)
	if err != nil {
		return res, err
	}
	// The stored state is the truth: a chapter a batch actually drew is not
	// skipped, even when its unit was filtered as short before dispatch.
	res.Scenes, res.Portraits, res.SkippedChapters = view.Scenes, view.Portraits, view.SkippedChapters
	if len(res.SkippedChapters) > 0 {
		slog.Warn("illustrations: chapters could not be drawn",
			"analysis_id", analysisID, "skipped", len(res.SkippedChapters), "chapters", res.SkippedChapters)
	}
	if len(res.Scenes) == 0 && len(res.Portraits) == 0 {
		return res, fmt.Errorf("illustrations: nothing could be drawn (%d chapters could not be drawn)", len(res.SkippedChapters))
	}
	return res, nil
}

// illustrationUnitTooShort reports whether a unit's text is too short to
// hold a scene: a contents entry, a bare heading, a one-line chapter. An
// unreadable range is not skipped, so the model still gets its chance.
func illustrationUnitTooShort(doc *ingest.Document, u illustrationUnit) bool {
	if doc == nil || u.Lo < 1 || u.Hi < u.Lo || u.Hi > len(doc.Chapters) {
		return false
	}
	text, err := doc.Excerpt(ingest.Range{Start: doc.Chapters[u.Lo-1].Start, End: doc.Chapters[u.Hi-1].End})
	if err != nil {
		return false
	}
	return len(strings.TrimSpace(text)) < illustrationMinUnitBytes
}

// measureIllustrations resolves the durable stage row for spec exactly as
// analysis.Stages.prepare does and reports its attempt count, for
// cache-hit attribution.
func (s *Service) measureIllustrations(ctx context.Context, owner string, scope store.ReadingScope, spec analysis.Spec, source string) (string, int, bool) {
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
		Stage:         IllustrationsStageName,
		StageVersion:  IllustrationsStageVersion,
		PromptVersion: prompts.IllustrationsVersion,
		SchemaName:    IllustrationsSchemaName,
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
		AnalysisID: spec.AnalysisID, Stage: IllustrationsStageName, CacheKey: key, ScopeKey: scope.CacheKey(),
		SessionID: scope.ID, OwnerScope: parts.OwnerScope, StageVersion: IllustrationsStageVersion,
		PromptVersion: prompts.IllustrationsVersion, SchemaName: IllustrationsSchemaName, SchemaHash: parts.SchemaHash,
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

// healIllustrations re-materializes committed illustration projections
// whose rows were lost to a crash between stage commit and recording.
// Best effort per projection: bytes that no longer strictly re-validate
// record nothing.
func (s *Service) healIllustrations(ctx context.Context, owner, analysisID string, rawThrough int, workID string) error {
	projections, err := s.db.StageProjections(ctx, owner, analysisID, IllustrationsStageName, 0)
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
	reg := buildIllustrationRegistry(ov)
	for _, proj := range projections {
		var pub PublishedIllustrations
		if err := jsonv2.Unmarshal(proj.Projection, &pub, jsonv2.RejectUnknownMembers(true)); err != nil {
			continue
		}
		conv, err := publishedIllustrationsToCandidate(pub, reg)
		if err != nil {
			continue
		}
		rawCand, err := json.Marshal(conv)
		if err != nil {
			continue
		}
		portraits := len(pub.Portraits) > 0
		if _, _, _, err := parseIllustrationsCandidate(analysisID, reg, doc, len(doc.Chapters), proj.RangeLo, proj.RangeHi, portraits, unitsFromPublished(pub.RequiredUnits), rawCand); err != nil {
			continue
		}
		parsed, _, _, err := parsePublishedIllustrations(analysisID, reg, doc, len(doc.Chapters), 0, proj.RangeLo, proj.RangeHi, portraits, proj.Projection)
		if err != nil {
			continue
		}
		if _, err := s.db.UpsertIllustrations(ctx, owner, analysisID, 0, len(doc.Chapters), recordFromParsedIllustrations(parsed, proj.Revision)); err != nil {
			continue
		}
	}
	return nil
}
