// Package atlas extracts bounded story structure from a permitted
// source prefix: a central cast reconciled under Go-assigned stable
// IDs, major beats and threads. Model output is an untrusted candidate
// using local keys only. Go validates it (caps, references, exact
// evidence inside the reader limit, grounded canonical names), derives
// stable IDs deterministically from anchor evidence, transforms it to
// the published projection that Stages commits, and records the
// verified cast in the store. Model-invented IDs are never trusted.
package atlas

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/store"
)

// ErrInvalid marks a model candidate or published projection that
// failed local validation. Nothing from it is published. Its message is
// stage-neutral: each stage wraps it with StageInvalidError, which names
// the stage that actually rejected the candidate.
var ErrInvalid = errors.New("atlas: invalid stage candidate")

// StageInvalidError attributes a candidate rejection to one atlas stage
// while keeping ErrInvalid as the sentinel callers check with errors.Is.
// Err is the validation detail only; the stage prefix is added by Error.
type StageInvalidError struct {
	Stage string
	Err   error
}

func (e *StageInvalidError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("atlas: invalid %s candidate", e.Stage)
	}
	return fmt.Sprintf("atlas: invalid %s candidate: %v", e.Stage, e.Err)
}

// Unwrap keeps errors.Is(err, ErrInvalid) true for every stage.
func (e *StageInvalidError) Unwrap() error { return ErrInvalid }

const (
	MaxCharacters = store.MaxCastCharacters
	MaxBeats      = store.MaxCastBeats
	MaxThreads    = store.MaxCastThreads
	maxAliases    = 10

	maxKeyBytes    = 64
	maxNameBytes   = 256
	maxContext     = 512
	maxQuoteBytes  = 2048
	maxAnchorBytes = 512
)

var beatKinds = map[string]bool{
	"introduction": true, "discovery": true, "choice": true, "reversal": true,
	"reunion": true, "resolution": true, "turning_point": true, "other": true,
}

// Alias is a published alias: a name or title recorded for a character,
// with the context it was used in and its verified passage.
type Alias struct {
	Name       string            `json:"name"`
	Context    string            `json:"context"`
	Chapter    int               `json:"chapter"`
	Quote      string            `json:"quote"`
	EvidenceID string            `json:"evidence_id,omitempty"`
	Passage    *evidence.Passage `json:"passage,omitempty"`
}

// Character is a published cast member under its Go-assigned stable ID.
// LocalKey is the model-local key retained for traceability only.
type Character struct {
	ID              string            `json:"id"`
	LocalKey        string            `json:"local_key,omitempty"`
	Name            string            `json:"name"`
	Unresolved      bool              `json:"unresolved"`
	Aliases         []Alias           `json:"aliases"`
	FirstChapter    int               `json:"first_chapter"`
	FirstQuote      string            `json:"first_quote"`
	FirstEvidenceID string            `json:"first_evidence_id,omitempty"`
	FirstPassage    *evidence.Passage `json:"first_passage,omitempty"`
}

// Beat is a published major beat, linked by stable IDs.
type Beat struct {
	ID            string            `json:"id"`
	LocalKey      string            `json:"local_key,omitempty"`
	Title         string            `json:"title"`
	Kind          string            `json:"kind"`
	Chapter       int               `json:"chapter"`
	RevealChapter int               `json:"reveal_chapter"`
	CharacterIDs  []string          `json:"character_ids"`
	ThreadIDs     []string          `json:"thread_ids"`
	Quote         string            `json:"quote"`
	EvidenceID    string            `json:"evidence_id,omitempty"`
	Passage       *evidence.Passage `json:"passage,omitempty"`
}

// Thread is a published thread.
type Thread struct {
	ID         string            `json:"id"`
	LocalKey   string            `json:"local_key,omitempty"`
	Title      string            `json:"title"`
	Chapter    int               `json:"chapter"`
	Quote      string            `json:"quote"`
	EvidenceID string            `json:"evidence_id,omitempty"`
	Passage    *evidence.Passage `json:"passage,omitempty"`
}

// Overview is the published bounded overview for one (analysis, limit).
type Overview struct {
	Through    int         `json:"through_chapter"`
	Characters []Character `json:"characters"`
	Beats      []Beat      `json:"beats"`
	Threads    []Thread    `json:"threads"`
}

// EvidenceAnchor is the stable passage reference carried in the
// committed stage projection. Resolution path: anchor ->
// store.EvidenceByPassage(owner, analysis, throughResolved, anchor)
// -> store.Evidence(owner, analysis, throughResolved, id) passage.
type EvidenceAnchor struct {
	Chapter         int `json:"chapter"`
	OriginalStart   int `json:"original_start"`
	OriginalEnd     int `json:"original_end"`
	NormalizedStart int `json:"normalized_start"`
	NormalizedEnd   int `json:"normalized_end"`
}

func anchorOf(p *evidence.Passage) EvidenceAnchor {
	if p == nil {
		return EvidenceAnchor{}
	}
	return EvidenceAnchor{
		Chapter: p.Chapter, OriginalStart: p.Original.Start, OriginalEnd: p.Original.End,
		NormalizedStart: p.Normalized.Start, NormalizedEnd: p.Normalized.End,
	}
}

// Published* are the committed stage projection shape (see
// PublishedOverview). They carry Go IDs, the retained local key, the
// candidate evidence quadruple (for exact re-resolution without a
// provider call) and the verified passage anchor. Beat and thread
// titles are paraphrases: their words need not occur in the source.
// The supporting quote is verified exact, but a paraphrased title can
// still misdescribe that quote — that residual risk is inherent and
// titles must be read as hypotheses anchored by the quote. Canonical
// character names, by contrast, are grounded in the source text.
type PublishedAlias struct {
	Name        string         `json:"name"`
	Context     string         `json:"context"`
	Chapter     int            `json:"chapter"`
	ChapterHint int            `json:"chapter_hint"`
	Quote       string         `json:"quote"`
	Before      string         `json:"before"`
	After       string         `json:"after"`
	Anchor      EvidenceAnchor `json:"anchor"`
}

type PublishedCharacter struct {
	ID               string           `json:"id"`
	LocalKey         string           `json:"local_key"`
	Name             string           `json:"name"`
	Unresolved       bool             `json:"unresolved"`
	Aliases          []PublishedAlias `json:"aliases"`
	FirstChapter     int              `json:"first_chapter"`
	FirstChapterHint int              `json:"first_chapter_hint"`
	FirstQuote       string           `json:"first_quote"`
	FirstBefore      string           `json:"first_before"`
	FirstAfter       string           `json:"first_after"`
	FirstAnchor      EvidenceAnchor   `json:"first_anchor"`
}

type PublishedBeat struct {
	ID            string         `json:"id"`
	LocalKey      string         `json:"local_key"`
	Title         string         `json:"title"`
	Kind          string         `json:"kind"`
	Chapter       int            `json:"chapter"`
	ChapterHint   int            `json:"chapter_hint"`
	RevealChapter int            `json:"reveal_chapter"`
	CharacterIDs  []string       `json:"character_ids"`
	ThreadIDs     []string       `json:"thread_ids"`
	Quote         string         `json:"quote"`
	Before        string         `json:"before"`
	After         string         `json:"after"`
	Anchor        EvidenceAnchor `json:"anchor"`
}

type PublishedThread struct {
	ID          string         `json:"id"`
	LocalKey    string         `json:"local_key"`
	Title       string         `json:"title"`
	Chapter     int            `json:"chapter"`
	ChapterHint int            `json:"chapter_hint"`
	Quote       string         `json:"quote"`
	Before      string         `json:"before"`
	After       string         `json:"after"`
	Anchor      EvidenceAnchor `json:"anchor"`
}

// PublishedOverview is the projection committed by analysis.Stages for
// the overview stage. Through is the effective limit (0 whole work).
type PublishedOverview struct {
	Through    int                  `json:"through_chapter"`
	Characters []PublishedCharacter `json:"characters"`
	Beats      []PublishedBeat      `json:"beats"`
	Threads    []PublishedThread    `json:"threads"`
}

// --- Model candidate (untrusted) ---

type candAlias struct {
	Name    string `json:"name"`
	Context string `json:"context"`
	Quote   string `json:"quote"`
	Chapter int    `json:"chapter"`
	Before  string `json:"before"`
	After   string `json:"after"`
}

type candCharacter struct {
	Key          string      `json:"key"`
	Name         string      `json:"name"`
	Unresolved   bool        `json:"unresolved"`
	Aliases      []candAlias `json:"aliases"`
	FirstQuote   string      `json:"first_quote"`
	FirstChapter int         `json:"first_chapter"`
	FirstBefore  string      `json:"first_before"`
	FirstAfter   string      `json:"first_after"`
}

type candBeat struct {
	Key           string   `json:"key"`
	Title         string   `json:"title"`
	Kind          string   `json:"kind"`
	Chapter       int      `json:"chapter"`
	RevealChapter int      `json:"reveal_chapter"`
	CharacterKeys []string `json:"character_keys"`
	ThreadKeys    []string `json:"thread_keys"`
	Quote         string   `json:"quote"`
	Before        string   `json:"before"`
	After         string   `json:"after"`
}

type candThread struct {
	Key     string `json:"key"`
	Title   string `json:"title"`
	Quote   string `json:"quote"`
	Chapter int    `json:"chapter"`
	Before  string `json:"before"`
	After   string `json:"after"`
}

type candidate struct {
	Characters []candCharacter `json:"characters"`
	Beats      []candBeat      `json:"beats"`
	Threads    []candThread    `json:"threads"`
}

// normalizedMatch is the comparison form for names and quotes: ingest
// normalization (whitespace, punctuation, NFC) lowercased. Accents are
// deliberately not folded, matching evidence resolution.
func normalizedMatch(s string) (string, error) {
	t, err := ingest.Normalize(s)
	if err != nil {
		return "", err
	}
	return strings.ToLower(t.Value), nil
}

func identityHash(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// anchorID derives a stable Go ID from anchor evidence only:
// (analysis, kind, earliest evidence chapter, absolute anchor-token
// position = passage Normalized.Start + anchor-token offset within
// the normalized passage, anchor token, occurrence ordinal). The
// single absolute position means quote-boundary choices (a longer or
// prefixed quote reaching the same token) do not change the ID.
// Display name/title, beat kind and passage end are deliberately
// excluded, so a name change at the same anchor passage (Wren vs
// Lúcia Vale) and same-titled beats of different kinds derive the
// same base ID; a still-colliding second entity in one candidate is
// distinguished by the occurrence ordinal suffix instead of failing.
// Note the anchor depends on the earliest-evidence set the caller
// supplies: a character or thread cited with an earlier passage in
// another candidate anchors there, while the same passage anchors
// identically in every candidate that includes it as earliest.
func anchorID(analysisID, kind, anchorToken string, passage *evidence.Passage, anchorOffset, ordinal int) (string, error) {
	if strings.TrimSpace(analysisID) == "" || passage == nil || ordinal < 0 || anchorOffset < 0 {
		return "", fieldErr("id anchor inputs")
	}
	prefix := ""
	switch kind {
	case "character":
		prefix = "char_"
	case "beat":
		prefix = "beat_"
	case "thread":
		prefix = "thread_"
	default:
		return "", fieldErr("id anchor kind")
	}
	norm, err := normalizedMatch(anchorToken)
	if err != nil || norm == "" {
		return "", fieldErr("id anchor token")
	}
	sum := identityHash(analysisID, kind,
		fmt.Sprintf("%d:%d", passage.Chapter, passage.Normalized.Start+anchorOffset), norm)
	id := prefix + sum[:32]
	if ordinal > 0 {
		id = fmt.Sprintf("%s_%d", id, ordinal)
	}
	return id, nil
}

// CharacterID derives a character ID from its earliest anchor passage
// and anchor token occurrence. It returns an error on invalid UTF-8 or
// normalization failure rather than guessing.
func CharacterID(analysisID, anchorToken string, first *evidence.Passage, anchorOffset, ordinal int) (string, error) {
	return anchorID(analysisID, "character", anchorToken, first, anchorOffset, ordinal)
}

// BeatID derives a beat ID from its anchor passage. Beat kind and
// title are excluded from the seed by design (see anchorID).
func BeatID(analysisID, anchorToken string, passage *evidence.Passage, anchorOffset, ordinal int) (string, error) {
	return anchorID(analysisID, "beat", anchorToken, passage, anchorOffset, ordinal)
}

// ThreadID derives a thread ID from its earliest anchor passage.
func ThreadID(analysisID, anchorToken string, passage *evidence.Passage, anchorOffset, ordinal int) (string, error) {
	return anchorID(analysisID, "thread", anchorToken, passage, anchorOffset, ordinal)
}

func validKey(s string) bool {
	if s == "" || len(s) > maxKeyBytes {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// stageFieldErr builds a validation error attributed to stage. The
// detail must not repeat the stage prefix; StageInvalidError adds it.
func stageFieldErr(stage, format string, args ...any) error {
	return &StageInvalidError{Stage: stage, Err: fmt.Errorf(format, args...)}
}

// fieldErr is the overview stage's validation error.
func fieldErr(format string, args ...any) error {
	return stageFieldErr(StageName, format, args...)
}

// --- Word-boundary token matching on normalized text ---

type wordToken struct {
	text   string
	offset int // Byte offset in the normalized (lowercased) string.
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) }

func tokenizeLower(s string) []wordToken {
	var toks []wordToken
	start := -1
	for i, r := range s {
		if isWordRune(r) {
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			toks = append(toks, wordToken{text: s[start:i], offset: start})
			start = -1
		}
	}
	if start >= 0 {
		toks = append(toks, wordToken{text: s[start:], offset: start})
	}
	return toks
}

func tokensOf(s string) ([]wordToken, error) {
	norm, err := normalizedMatch(s)
	if err != nil {
		return nil, err
	}
	return tokenizeLower(norm), nil
}

// findTokenSeq returns the byte offset of the first word-boundary
// occurrence of needle as consecutive tokens in hay, or -1.
func findTokenSeq(hay, needle []wordToken) int {
	if len(needle) == 0 || len(needle) > len(hay) {
		return -1
	}
	for i := 0; i+len(needle) <= len(hay); i++ {
		ok := true
		for j := range needle {
			if hay[i+j].text != needle[j].text {
				ok = false
				break
			}
		}
		if ok {
			return hay[i].offset
		}
	}
	return -1
}

func containsWords(text, phrase string) (bool, int, error) {
	ht, err := tokensOf(text)
	if err != nil {
		return false, -1, err
	}
	nt, err := tokensOf(phrase)
	if err != nil {
		return false, -1, err
	}
	off := findTokenSeq(ht, nt)
	return off >= 0, off, nil
}

func tokenText(toks []wordToken) string {
	parts := make([]string, len(toks))
	for i, t := range toks {
		parts[i] = t.text
	}
	return strings.Join(parts, " ")
}

// parseCandidate validates raw model output against the document inside
// the explicit chapter limit and builds the published overview with
// Go-derived IDs and verified passages. It is pure: it runs identically
// on the maker, cache-hit and recovery paths, and never writes. Error
// messages name positions and local keys only, never quote text. The
// returned counts tally every evidence resolution attempted.
func parseCandidate(analysisID string, doc *ingest.Document, through int, raw []byte) (Overview, candidate, evidence.Counts, error) {
	return parseCandidateScoped(analysisID, doc, through, false, raw)
}

// parseCandidateScoped is parseCandidate with two rules relaxed when whole is
// set, that is when the reader has the whole work and nothing can be spoiled:
//   - a chapter number past the last indexed chapter is treated as no hint. The
//     model counts the headings it reads, and some editions are indexed as a
//     single chapter;
//   - a beat naming a dropped character loses that reference, not its place.
//
// Under a limit both stay strict: a name that fails grounding may be one the
// model knows from outside the permitted text, and the beat's paraphrased
// title could repeat it.
func parseCandidateScoped(analysisID string, doc *ingest.Document, through int, whole bool, raw []byte) (Overview, candidate, evidence.Counts, error) {
	var empty Overview
	var emptyCand candidate
	var counts evidence.Counts
	if doc == nil || through < 1 || through > len(doc.Chapters) || strings.TrimSpace(analysisID) == "" {
		return empty, emptyCand, counts, fieldErr("document or limit")
	}
	var cand candidate
	if err := jsonv2.Unmarshal(raw, &cand, jsonv2.RejectUnknownMembers(true)); err != nil {
		return empty, emptyCand, counts, fieldErr("malformed candidate")
	}
	if cand.Characters == nil || cand.Beats == nil || cand.Threads == nil {
		return empty, emptyCand, counts, fieldErr("missing arrays")
	}
	if len(cand.Characters) == 0 || len(cand.Characters) > MaxCharacters ||
		len(cand.Beats) > MaxBeats || len(cand.Threads) > MaxThreads {
		return empty, emptyCand, counts, fieldErr("cast size out of bounds")
	}

	if whole {
		inRange := func(chapter *int) {
			if *chapter > through {
				*chapter = 0
			}
		}
		for i := range cand.Characters {
			c := &cand.Characters[i]
			inRange(&c.FirstChapter)
			for j := range c.Aliases {
				inRange(&c.Aliases[j].Chapter)
			}
		}
		for i := range cand.Beats {
			inRange(&cand.Beats[i].Chapter)
			inRange(&cand.Beats[i].RevealChapter)
		}
		for i := range cand.Threads {
			inRange(&cand.Threads[i].Chapter)
		}
	}

	// Normalized chapter tokens for canonical-name grounding. Presence
	// anywhere inside the limit suffices; uniqueness is not required.
	chapterTokens := make([][]wordToken, through)
	for i, ch := range doc.Chapters[:through] {
		text, err := doc.Normalize(ch.Range)
		if err != nil {
			return empty, emptyCand, counts, fieldErr("chapter normalization")
		}
		chapterTokens[i] = tokenizeLower(strings.ToLower(text.Value))
	}
	grounded := func(name string) bool {
		nt, err := tokensOf(name)
		if err != nil || len(nt) == 0 {
			return false
		}
		for _, toks := range chapterTokens {
			if findTokenSeq(toks, nt) >= 0 {
				return true
			}
		}
		return false
	}

	resolve := func(quote string, chapter int, before, after string) (*evidence.Passage, error) {
		if chapter < 0 || chapter > through {
			counts.Rejected++
			return nil, fieldErr("chapter hint out of range")
		}
		res, err := evidence.Resolve(doc, through, evidence.Candidate{
			Quote: quote, Chapter: chapter, Before: before, After: after,
		})
		if err != nil {
			counts.Rejected++
			return nil, fieldErr("evidence resolution failed")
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
			return nil, fieldErr("quote is %s inside the limit", res.Status)
		}
		return res.Passage, nil
	}
	// containsWord reports a word-boundary token-sequence occurrence of
	// any phrase in text, with the first match's byte offset.
	containsWord := func(text string, phrases ...string) (string, int, bool) {
		ht, err := tokensOf(text)
		if err != nil {
			return "", -1, false
		}
		for _, ph := range phrases {
			nt, err := tokensOf(ph)
			if err != nil || len(nt) == 0 {
				continue
			}
			if off := findTokenSeq(ht, nt); off >= 0 {
				return tokenText(nt), off, true
			}
		}
		return "", -1, false
	}

	type charWork struct {
		idx           int
		name          string
		firstPassage  *evidence.Passage
		aliasPassages []*evidence.Passage
	}
	type threadWork struct {
		idx     int
		passage *evidence.Passage
	}
	type beatWork struct {
		idx        int
		passage    *evidence.Passage
		reveal     int
		charKeys   []string
		threadKeys []string
	}

	// Per-character filtering (T8.9): a character whose fields/name are
	// malformed, whose canonical name is not grounded in the permitted
	// source, or whose first-appearance quote fails Exact-in-limit (or
	// does not name them) is DROPPED with its aliases instead of
	// rejecting the whole overview — one stochastically mutated quote
	// must not lose the entire cast. Beats referencing a dropped
	// character are dropped in cascade (below); threads referenced only
	// by dropped beats are dropped too. References to keys that never
	// existed in the candidate stay fatal (invented refs are a schema
	// failure, distinct from the known dropped set), as do duplicate
	// entity keys and caps. The candidate publishes iff at least one
	// character survives. Evidence tallies happen in resolve() before
	// any drop decision, so dropped characters' quotes still count.
	charKeys := make(map[string]bool, len(cand.Characters))
	droppedChars := make(map[string]bool)
	var chars []charWork
	for i := range cand.Characters {
		c := &cand.Characters[i]
		if !validKey(c.Key) {
			return empty, emptyCand, counts, fieldErr("character %d key", i)
		}
		if charKeys[c.Key] {
			return empty, emptyCand, counts, fieldErr("duplicate character key %q", c.Key)
		}
		charKeys[c.Key] = true
		name := strings.TrimSpace(c.Name)
		if name == "" || len(c.Name) > maxNameBytes || len(c.FirstQuote) > maxQuoteBytes ||
			len(c.FirstBefore) > maxAnchorBytes || len(c.FirstAfter) > maxAnchorBytes ||
			c.Aliases == nil || len(c.Aliases) > maxAliases {
			droppedChars[c.Key] = true
			continue
		}
		aliasNames := make(map[string]bool, len(c.Aliases))
		nameNorm, err := normalizedMatch(name)
		if err != nil || nameNorm == "" {
			droppedChars[c.Key] = true
			continue
		}
		// Alias entries are individually droppable (T8.9): an alias with
		// malformed fields/name, a quote that does not verify inside the
		// limit, or a quote not containing the alias is omitted from the
		// published candidate instead of rejecting the whole overview.
		// The character survives on its first-appearance evidence; if
		// that evidence itself fails the whole character is dropped
		// (per-character filtering above). Candidate
		// order is preserved minus the dropped aliases, and c.Aliases is
		// filtered in place below so every parallel alias index in this
		// package stays aligned. Dropped alias quotes were already
		// tallied by resolve (rejected/ambiguous, or exact when only the
		// contains-alias check fails); structurally dropped aliases
		// never reach resolution and are not tallied.
		aliasDrop := make([]bool, len(c.Aliases))
		for j := range c.Aliases {
			a := &c.Aliases[j]
			an := strings.TrimSpace(a.Name)
			if an == "" || len(a.Name) > maxNameBytes || len(a.Context) > maxContext ||
				len(a.Quote) > maxQuoteBytes || len(a.Before) > maxAnchorBytes || len(a.After) > maxAnchorBytes {
				aliasDrop[j] = true
				continue
			}
			anNorm, err := normalizedMatch(an)
			if err != nil || anNorm == "" || anNorm == nameNorm || aliasNames[anNorm] {
				aliasDrop[j] = true
				continue
			}
			aliasNames[anNorm] = true
			a.Name = an
		}
		c.Name = name
		// The canonical name itself must occur (word-boundary tokens)
		// in the permitted source, even when the first quote anchors
		// the person through an alias. This rejects a late-revealed
		// name cited under an earlier limit and invented names.
		if !grounded(name) {
			droppedChars[c.Key] = true
			continue
		}
		passage, err := resolve(c.FirstQuote, c.FirstChapter, c.FirstBefore, c.FirstAfter)
		if err != nil {
			droppedChars[c.Key] = true
			continue
		}
		names := []string{name}
		for _, a := range c.Aliases {
			names = append(names, a.Name)
		}
		if _, _, ok := containsWord(c.FirstQuote, names...); !ok {
			droppedChars[c.Key] = true
			continue
		}
		w := charWork{idx: i, name: name, firstPassage: passage}
		for j := range c.Aliases {
			if aliasDrop[j] {
				continue
			}
			a := &c.Aliases[j]
			ap, err := resolve(a.Quote, a.Chapter, a.Before, a.After)
			if err != nil {
				aliasDrop[j] = true
				continue
			}
			if _, _, ok := containsWord(a.Quote, a.Name); !ok {
				aliasDrop[j] = true
				continue
			}
			w.aliasPassages = append(w.aliasPassages, ap)
		}
		// Filter dropped aliases out of the candidate (order preserved),
		// keeping c.Aliases parallel to w.aliasPassages for every
		// downstream consumer in this package.
		if len(w.aliasPassages) != len(c.Aliases) {
			kept := make([]candAlias, 0, len(w.aliasPassages))
			for j := range c.Aliases {
				if !aliasDrop[j] {
					kept = append(kept, c.Aliases[j])
				}
			}
			c.Aliases = kept
		}
		chars = append(chars, w)
	}
	if len(chars) == 0 {
		return empty, emptyCand, counts, fieldErr("no characters survive grounding or evidence checks")
	}

	threadKeys := make(map[string]bool, len(cand.Threads))
	droppedThreads := make(map[string]bool)
	var threads []threadWork
	for i := range cand.Threads {
		th := &cand.Threads[i]
		if !validKey(th.Key) {
			return empty, emptyCand, counts, fieldErr("thread %d key", i)
		}
		if threadKeys[th.Key] {
			return empty, emptyCand, counts, fieldErr("duplicate thread key %q", th.Key)
		}
		threadKeys[th.Key] = true
		title := strings.TrimSpace(th.Title)
		if title == "" || len(th.Title) > maxNameBytes || len(th.Quote) > maxQuoteBytes ||
			len(th.Before) > maxAnchorBytes || len(th.After) > maxAnchorBytes {
			droppedThreads[th.Key] = true
			continue
		}
		th.Title = title
		passage, err := resolve(th.Quote, th.Chapter, th.Before, th.After)
		if err != nil {
			droppedThreads[th.Key] = true
			continue
		}
		threads = append(threads, threadWork{idx: i, passage: passage})
	}

	beatKeys := make(map[string]bool, len(cand.Beats))
	droppedBeats := make(map[string]bool)
	var beats []beatWork
	for i := range cand.Beats {
		b := &cand.Beats[i]
		if !validKey(b.Key) {
			return empty, emptyCand, counts, fieldErr("beat %d key", i)
		}
		if beatKeys[b.Key] {
			return empty, emptyCand, counts, fieldErr("duplicate beat key %q", b.Key)
		}
		beatKeys[b.Key] = true
		title := strings.TrimSpace(b.Title)
		if title == "" || len(b.Title) > maxNameBytes || !beatKinds[b.Kind] ||
			len(b.Quote) > maxQuoteBytes || len(b.Before) > maxAnchorBytes || len(b.After) > maxAnchorBytes ||
			b.CharacterKeys == nil || b.ThreadKeys == nil ||
			len(b.CharacterKeys) > MaxCharacters || len(b.ThreadKeys) > MaxThreads ||
			b.RevealChapter < 0 || b.RevealChapter > through {
			droppedBeats[b.Key] = true
			continue
		}
		b.Title = title
		passage, err := resolve(b.Quote, b.Chapter, b.Before, b.After)
		if err != nil {
			droppedBeats[b.Key] = true
			continue
		}
		// reveal_chapter (0 = the quote's chapter) must lie inside the
		// limit and must not precede the supporting quote's chapter:
		// the reader cannot learn a beat before its anchoring passage.
		reveal := b.RevealChapter
		if reveal == 0 || whole && reveal < passage.Chapter {
			reveal = passage.Chapter
		}
		if reveal < passage.Chapter {
			droppedBeats[b.Key] = true
			continue
		}
		// Cascade: a beat referencing a dropped character is dropped, or
		// loses only that reference when the reader has the whole work.
		// References to keys that never existed in the candidate, and
		// duplicate refs, stay fatal.
		dropBeat := false
		seen := make(map[string]bool, len(b.CharacterKeys))
		filteredChars := make([]string, 0, len(b.CharacterKeys))
		for _, k := range b.CharacterKeys {
			if droppedChars[k] {
				if whole {
					continue
				}
				dropBeat = true
				break
			}
			if !charKeys[k] {
				return empty, emptyCand, counts, fieldErr("beat %q references unknown character %q", b.Key, k)
			}
			if seen[k] {
				return empty, emptyCand, counts, fieldErr("beat %q duplicates character %q", b.Key, k)
			}
			seen[k] = true
			filteredChars = append(filteredChars, k)
		}
		if dropBeat {
			droppedBeats[b.Key] = true
			continue
		}
		// Thread refs to dropped threads are filtered out (the beat
		// survives); refs to never-existent threads stay fatal.
		filteredThreads := make([]string, 0, len(b.ThreadKeys))
		seen = make(map[string]bool, len(b.ThreadKeys))
		for _, k := range b.ThreadKeys {
			if !threadKeys[k] {
				return empty, emptyCand, counts, fieldErr("beat %q references unknown thread %q", b.Key, k)
			}
			if seen[k] {
				return empty, emptyCand, counts, fieldErr("beat %q duplicates thread %q", b.Key, k)
			}
			seen[k] = true
			if droppedThreads[k] {
				continue
			}
			filteredThreads = append(filteredThreads, k)
		}
		beats = append(beats, beatWork{idx: i, passage: passage, reveal: reveal,
			charKeys: filteredChars, threadKeys: filteredThreads})
	}
	// Thread cascade: a thread referenced by candidate beats but by no
	// surviving beat is dropped; standalone threads (no candidate beat
	// references) survive on their own evidence.
	{
		survivingBeats := make(map[int]bool, len(beats))
		for _, bw := range beats {
			survivingBeats[bw.idx] = true
		}
		refBeats := make(map[string][]int)
		for i := range cand.Beats {
			for _, tk := range cand.Beats[i].ThreadKeys {
				refBeats[tk] = append(refBeats[tk], i)
			}
		}
		keptThreads := make([]threadWork, 0, len(threads))
		for _, tw := range threads {
			key := cand.Threads[tw.idx].Key
			refs := refBeats[key]
			if len(refs) > 0 {
				anySurvives := false
				for _, bi := range refs {
					if survivingBeats[bi] {
						anySurvives = true
						break
					}
				}
				if !anySurvives {
					droppedThreads[key] = true
					continue
				}
			}
			keptThreads = append(keptThreads, tw)
		}
		threads = keptThreads
	}

	// --- ID assignment from anchor evidence ---
	seedCounts := make(map[string]int)
	nextID := func(id string) string {
		ord := seedCounts[id]
		seedCounts[id]++
		if ord == 0 {
			return id
		}
		return fmt.Sprintf("%s_%d", id, ord)
	}
	type entry struct {
		passage *evidence.Passage
		quote   string
	}
	earliest := func(entries []entry) entry {
		best := entries[0]
		for _, e := range entries[1:] {
			if e.passage.Chapter < best.passage.Chapter ||
				(e.passage.Chapter == best.passage.Chapter && e.passage.Normalized.Start < best.passage.Normalized.Start) {
				best = e
			}
		}
		return best
	}

	charIDs := make(map[string]string, len(chars))
	charIDByIdx := make(map[int]string, len(chars))
	for _, w := range chars {
		c := cand.Characters[w.idx]
		entries := []entry{{w.firstPassage, c.FirstQuote}}
		for j, ap := range w.aliasPassages {
			entries = append(entries, entry{ap, c.Aliases[j].Quote})
		}
		early := earliest(entries)
		names := []string{w.name}
		for _, a := range c.Aliases {
			names = append(names, a.Name)
		}
		anchorToken, off, ok := containsWord(early.quote, names...)
		if !ok {
			return empty, emptyCand, counts, fieldErr("character %q anchor not in earliest evidence", c.Key)
		}
		base, err := CharacterID(analysisID, anchorToken, early.passage, off, 0)
		if err != nil {
			return empty, emptyCand, counts, fmt.Errorf("character %q: %w", c.Key, err)
		}
		id := nextID(base)
		charIDs[c.Key] = id
		charIDByIdx[w.idx] = id
	}

	threadIDs := make(map[string]string, len(threads))
	threadIDByIdx := make(map[int]string, len(threads))
	for _, tw := range threads {
		th := cand.Threads[tw.idx]
		entries := []entry{{tw.passage, th.Quote}}
		for _, bw := range beats {
			for _, tk := range bw.threadKeys {
				if tk == th.Key {
					entries = append(entries, entry{bw.passage, cand.Beats[bw.idx].Quote})
				}
			}
		}
		early := earliest(entries)
		toks, err := tokensOf(early.quote)
		if err != nil || len(toks) == 0 {
			return empty, emptyCand, counts, fieldErr("thread %q anchor", th.Key)
		}
		base, err := ThreadID(analysisID, toks[0].text, early.passage, toks[0].offset, 0)
		if err != nil {
			return empty, emptyCand, counts, fmt.Errorf("thread %q: %w", th.Key, err)
		}
		id := nextID(base)
		threadIDs[th.Key] = id
		threadIDByIdx[tw.idx] = id
	}

	beatIDByIdx := make(map[int]string, len(beats))
	for _, bw := range beats {
		b := cand.Beats[bw.idx]
		toks, err := tokensOf(b.Quote)
		if err != nil || len(toks) == 0 {
			return empty, emptyCand, counts, fieldErr("beat %q anchor", b.Key)
		}
		base, err := BeatID(analysisID, toks[0].text, bw.passage, toks[0].offset, 0)
		if err != nil {
			return empty, emptyCand, counts, fmt.Errorf("beat %q: %w", b.Key, err)
		}
		beatIDByIdx[bw.idx] = nextID(base)
	}

	// --- Build published overview ---
	out := Overview{Through: 0, Characters: []Character{}, Beats: []Beat{}, Threads: []Thread{}}
	for _, w := range chars {
		c := cand.Characters[w.idx]
		pub := Character{
			ID: charIDByIdx[w.idx], LocalKey: c.Key, Name: w.name, Unresolved: c.Unresolved,
			Aliases: []Alias{}, FirstChapter: w.firstPassage.Chapter,
			FirstQuote: c.FirstQuote, FirstPassage: w.firstPassage,
		}
		for j, ap := range w.aliasPassages {
			a := c.Aliases[j]
			pub.Aliases = append(pub.Aliases, Alias{
				Name: a.Name, Context: strings.TrimSpace(a.Context), Chapter: ap.Chapter,
				Quote: a.Quote, Passage: ap,
			})
		}
		out.Characters = append(out.Characters, pub)
	}
	for _, tw := range threads {
		th := cand.Threads[tw.idx]
		out.Threads = append(out.Threads, Thread{
			ID: threadIDByIdx[tw.idx], LocalKey: th.Key, Title: th.Title,
			Chapter: tw.passage.Chapter, Quote: th.Quote, Passage: tw.passage,
		})
	}
	for _, bw := range beats {
		b := cand.Beats[bw.idx]
		pub := Beat{
			ID: beatIDByIdx[bw.idx], LocalKey: b.Key, Title: b.Title, Kind: b.Kind,
			Chapter: bw.passage.Chapter, RevealChapter: bw.reveal,
			CharacterIDs: []string{}, ThreadIDs: []string{}, Quote: b.Quote, Passage: bw.passage,
		}
		for _, k := range bw.charKeys {
			pub.CharacterIDs = append(pub.CharacterIDs, charIDs[k])
		}
		for _, k := range bw.threadKeys {
			pub.ThreadIDs = append(pub.ThreadIDs, threadIDs[k])
		}
		out.Beats = append(out.Beats, pub)
	}
	// Filter dropped characters/threads/beats out of the candidate
	// (order preserved), keeping cand.* parallel to the published
	// overview slices for every downstream consumer in this package
	// (buildPublished and castRecord index cand by overview position).
	if len(chars) != len(cand.Characters) {
		kept := make([]candCharacter, 0, len(chars))
		for _, w := range chars {
			kept = append(kept, cand.Characters[w.idx])
		}
		cand.Characters = kept
	}
	if len(threads) != len(cand.Threads) {
		kept := make([]candThread, 0, len(threads))
		for _, tw := range threads {
			kept = append(kept, cand.Threads[tw.idx])
		}
		cand.Threads = kept
	}
	if len(beats) != len(cand.Beats) {
		kept := make([]candBeat, 0, len(beats))
		for _, bw := range beats {
			kept = append(kept, cand.Beats[bw.idx])
		}
		cand.Beats = kept
	}
	return out, cand, counts, nil
}

// buildPublished renders the committed projection from a validated
// overview and its candidate.
func buildPublished(ov Overview, cand candidate, effectiveThrough int) PublishedOverview {
	pub := PublishedOverview{
		Through: effectiveThrough, Characters: []PublishedCharacter{},
		Beats: []PublishedBeat{}, Threads: []PublishedThread{},
	}
	for i, c := range ov.Characters {
		cc := cand.Characters[i]
		pc := PublishedCharacter{
			ID: c.ID, LocalKey: c.LocalKey, Name: c.Name, Unresolved: c.Unresolved,
			Aliases: []PublishedAlias{}, FirstChapter: c.FirstChapter,
			FirstChapterHint: cc.FirstChapter, FirstQuote: cc.FirstQuote,
			FirstBefore: cc.FirstBefore, FirstAfter: cc.FirstAfter, FirstAnchor: anchorOf(c.FirstPassage),
		}
		for j, a := range c.Aliases {
			ca := cc.Aliases[j]
			pc.Aliases = append(pc.Aliases, PublishedAlias{
				Name: a.Name, Context: a.Context, Chapter: a.Chapter, ChapterHint: ca.Chapter,
				Quote: ca.Quote, Before: ca.Before, After: ca.After, Anchor: anchorOf(a.Passage),
			})
		}
		pub.Characters = append(pub.Characters, pc)
	}
	for i, b := range ov.Beats {
		cb := cand.Beats[i]
		pub.Beats = append(pub.Beats, PublishedBeat{
			ID: b.ID, LocalKey: b.LocalKey, Title: b.Title, Kind: b.Kind, Chapter: b.Chapter,
			ChapterHint: cb.Chapter, RevealChapter: b.RevealChapter,
			CharacterIDs: b.CharacterIDs, ThreadIDs: b.ThreadIDs,
			Quote: cb.Quote, Before: cb.Before, After: cb.After, Anchor: anchorOf(b.Passage),
		})
	}
	for i, t := range ov.Threads {
		ct := cand.Threads[i]
		pub.Threads = append(pub.Threads, PublishedThread{
			ID: t.ID, LocalKey: t.LocalKey, Title: t.Title, Chapter: t.Chapter,
			ChapterHint: ct.Chapter, Quote: ct.Quote, Before: ct.Before, After: ct.After,
			Anchor: anchorOf(t.Passage),
		})
	}
	return pub
}

// publishedToCandidate converts published bytes back to a candidate
// through their local keys, without any caller-specific checks: stored
// IDs are used only as lookup keys for beat references, and stored
// anchors/through are ignored. This lenient direction is for Transform
// (see transformOverview); strict validation is parsePublished.
func publishedToCandidate(raw []byte) (PublishedOverview, candidate, error) {
	var emptyCand candidate
	var pub PublishedOverview
	if err := jsonv2.Unmarshal(raw, &pub, jsonv2.RejectUnknownMembers(true)); err != nil {
		return pub, emptyCand, fieldErr("malformed published overview")
	}
	if pub.Characters == nil || pub.Beats == nil || pub.Threads == nil {
		return pub, emptyCand, fieldErr("published overview shape")
	}
	charKeyByID := make(map[string]string, len(pub.Characters))
	for _, c := range pub.Characters {
		if c.ID == "" || c.Aliases == nil {
			return pub, emptyCand, fieldErr("published character shape")
		}
		if _, dup := charKeyByID[c.ID]; dup {
			return pub, emptyCand, fieldErr("duplicate published character id")
		}
		charKeyByID[c.ID] = c.LocalKey
	}
	threadKeyByID := make(map[string]string, len(pub.Threads))
	for _, t := range pub.Threads {
		if t.ID == "" {
			return pub, emptyCand, fieldErr("published thread shape")
		}
		if _, dup := threadKeyByID[t.ID]; dup {
			return pub, emptyCand, fieldErr("duplicate published thread id")
		}
		threadKeyByID[t.ID] = t.LocalKey
	}
	cand := candidate{
		Characters: make([]candCharacter, 0, len(pub.Characters)),
		Beats:      make([]candBeat, 0, len(pub.Beats)),
		Threads:    make([]candThread, 0, len(pub.Threads)),
	}
	for _, c := range pub.Characters {
		cc := candCharacter{
			Key: c.LocalKey, Name: c.Name, Unresolved: c.Unresolved,
			Aliases:    make([]candAlias, 0, len(c.Aliases)),
			FirstQuote: c.FirstQuote, FirstChapter: c.FirstChapterHint,
			FirstBefore: c.FirstBefore, FirstAfter: c.FirstAfter,
		}
		for _, a := range c.Aliases {
			cc.Aliases = append(cc.Aliases, candAlias{
				Name: a.Name, Context: a.Context, Quote: a.Quote, Chapter: a.ChapterHint,
				Before: a.Before, After: a.After,
			})
		}
		cand.Characters = append(cand.Characters, cc)
	}
	for _, t := range pub.Threads {
		cand.Threads = append(cand.Threads, candThread{
			Key: t.LocalKey, Title: t.Title, Quote: t.Quote, Chapter: t.ChapterHint,
			Before: t.Before, After: t.After,
		})
	}
	for _, b := range pub.Beats {
		if b.CharacterIDs == nil || b.ThreadIDs == nil {
			return pub, emptyCand, fieldErr("published beat shape")
		}
		cb := candBeat{
			Key: b.LocalKey, Title: b.Title, Kind: b.Kind, Chapter: b.ChapterHint,
			RevealChapter: b.RevealChapter, CharacterKeys: []string{}, ThreadKeys: []string{},
			Quote: b.Quote, Before: b.Before, After: b.After,
		}
		for _, id := range b.CharacterIDs {
			k, ok := charKeyByID[id]
			if !ok {
				return pub, emptyCand, fieldErr("published beat references unknown character")
			}
			cb.CharacterKeys = append(cb.CharacterKeys, k)
		}
		for _, id := range b.ThreadIDs {
			k, ok := threadKeyByID[id]
			if !ok {
				return pub, emptyCand, fieldErr("published beat references unknown thread")
			}
			cb.ThreadKeys = append(cb.ThreadKeys, k)
		}
		cand.Beats = append(cand.Beats, cb)
	}
	return pub, cand, nil
}

// parsePublished strictly validates committed projection bytes for
// this caller (the Validate hook): it requires the stored through to
// equal the caller's effective through, converts back to a candidate
// through local keys, re-validates end to end (evidence, grounding,
// references), and requires every published ID and anchor to match
// the IDs and passages re-derived for this analysis. Committed-row
// validation is therefore fail-closed: bytes committed under another
// analysis salt, or tampered bytes, are rejected rather than healed.
// Healing a missing cast parses the caller's own committed row (same
// analysis, same effective through), which passes this strict check.
func parsePublished(analysisID string, doc *ingest.Document, through, effectiveThrough int, raw []byte) (Overview, candidate, evidence.Counts, error) {
	var empty Overview
	var emptyCand candidate
	var counts evidence.Counts
	pub, cand, err := publishedToCandidate(raw)
	if err != nil {
		return empty, emptyCand, counts, err
	}
	if pub.Through != effectiveThrough {
		return empty, emptyCand, counts, fieldErr("published through does not match caller effective through")
	}
	rawCand, err := json.Marshal(cand)
	if err != nil {
		return empty, emptyCand, counts, fieldErr("candidate rebuild")
	}
	ov, cand2, counts2, err := parseCandidateScoped(analysisID, doc, through, effectiveThrough == 0, rawCand)
	if err != nil {
		return empty, emptyCand, counts2, err
	}
	counts = counts2
	if len(ov.Characters) != len(pub.Characters) || len(ov.Beats) != len(pub.Beats) ||
		len(ov.Threads) != len(pub.Threads) {
		return empty, emptyCand, counts, fieldErr("published overview size mismatch")
	}
	for i, pc := range pub.Characters {
		c := ov.Characters[i]
		if c.ID != pc.ID || c.FirstChapter != pc.FirstChapter || anchorOf(c.FirstPassage) != pc.FirstAnchor {
			return empty, emptyCand, counts, fieldErr("published character id or anchor mismatch")
		}
		if len(c.Aliases) != len(pc.Aliases) {
			return empty, emptyCand, counts, fieldErr("published alias mismatch")
		}
		for j, pa := range pc.Aliases {
			if c.Aliases[j].Chapter != pa.Chapter || anchorOf(c.Aliases[j].Passage) != pa.Anchor {
				return empty, emptyCand, counts, fieldErr("published alias anchor mismatch")
			}
		}
	}
	for i, pt := range pub.Threads {
		t := ov.Threads[i]
		if t.ID != pt.ID || t.Chapter != pt.Chapter || anchorOf(t.Passage) != pt.Anchor {
			return empty, emptyCand, counts, fieldErr("published thread id or anchor mismatch")
		}
	}
	for i, pb := range pub.Beats {
		b := ov.Beats[i]
		if b.ID != pb.ID || b.Chapter != pb.Chapter || b.RevealChapter != pb.RevealChapter ||
			anchorOf(b.Passage) != pb.Anchor {
			return empty, emptyCand, counts, fieldErr("published beat id or anchor mismatch")
		}
	}
	ov.Through = pub.Through
	return ov, cand2, counts, nil
}

// transformOverview is the Spec.Transform for the overview stage. It
// accepts a raw model candidate or an already-published projection
// (cache payloads store the maker's analysis-salted published bytes,
// and recovery paths may hand back validated published bytes). For
// published input it converts leniently published->candidate via
// local keys WITHOUT requiring the stored IDs/anchors to match this
// caller, re-derives IDs under the caller's analysis, and emits
// equivalent published bytes FOR THAT CALLER. Strict ID/anchor
// checking lives only in the Validate hook (parsePublished), which
// publish runs over the transformed output.
func transformOverview(analysisID string, doc *ingest.Document, through, effectiveThrough int, raw []byte) ([]byte, error) {
	published := isPublished(raw)
	var ov Overview
	var cand candidate
	var err error
	if published {
		_, conv, convErr := publishedToCandidate(raw)
		if convErr != nil {
			return nil, convErr
		}
		rawCand, mErr := json.Marshal(conv)
		if mErr != nil {
			return nil, fieldErr("candidate rebuild")
		}
		ov, cand, _, err = parseCandidateScoped(analysisID, doc, through, effectiveThrough == 0, rawCand)
	} else {
		ov, cand, _, err = parseCandidateScoped(analysisID, doc, through, effectiveThrough == 0, raw)
	}
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(buildPublished(ov, cand, effectiveThrough))
	if err != nil {
		return nil, fieldErr("published marshal")
	}
	return out, nil
}

// isPublished tells committed projection bytes, whose characters carry IDs,
// from a raw model reply.
func isPublished(raw []byte) bool {
	var probe struct {
		Characters []struct {
			ID string `json:"id"`
		} `json:"characters"`
	}
	return json.Unmarshal(raw, &probe) == nil && len(probe.Characters) > 0 && probe.Characters[0].ID != ""
}

// castRecord converts a validated overview plus its candidate back into
// the store record, preserving candidate order as ordinals. The stage
// revision records which committed projection this cast was
// materialized from, so Get can detect a stale cast.
func castRecord(ov Overview, cand candidate, stageRevision int64) store.CastRecord {
	rec := store.CastRecord{
		StageRevision: stageRevision,
		Characters:    make([]store.CastCharacterRecord, 0, len(ov.Characters)),
		Beats:         make([]store.CastBeatRecord, 0, len(ov.Beats)),
		Threads:       make([]store.CastThreadRecord, 0, len(ov.Threads)),
	}
	for i, c := range ov.Characters {
		cc := cand.Characters[i]
		sr := store.CastCharacterRecord{
			StableID: c.ID, LocalKey: c.LocalKey, Ordinal: i, Name: c.Name, Unresolved: c.Unresolved,
			Evidence: evidence.Candidate{Quote: cc.FirstQuote, Chapter: cc.FirstChapter, Before: cc.FirstBefore, After: cc.FirstAfter},
		}
		for j, a := range c.Aliases {
			ca := cc.Aliases[j]
			sr.Aliases = append(sr.Aliases, store.CastAliasRecord{
				Ordinal: j, Name: a.Name, Context: a.Context,
				Evidence: evidence.Candidate{Quote: ca.Quote, Chapter: ca.Chapter, Before: ca.Before, After: ca.After},
			})
		}
		rec.Characters = append(rec.Characters, sr)
	}
	for i, t := range ov.Threads {
		ct := cand.Threads[i]
		rec.Threads = append(rec.Threads, store.CastThreadRecord{
			StableID: t.ID, LocalKey: t.LocalKey, Ordinal: i, Title: t.Title,
			Evidence: evidence.Candidate{Quote: ct.Quote, Chapter: ct.Chapter, Before: ct.Before, After: ct.After},
		})
	}
	for i, b := range ov.Beats {
		cb := cand.Beats[i]
		rec.Beats = append(rec.Beats, store.CastBeatRecord{
			StableID: b.ID, LocalKey: b.LocalKey, Ordinal: i, Title: b.Title, Kind: b.Kind, RevealChapter: b.RevealChapter,
			CharacterIDs: b.CharacterIDs, ThreadIDs: b.ThreadIDs,
			Evidence: evidence.Candidate{Quote: cb.Quote, Chapter: cb.Chapter, Before: cb.Before, After: cb.After},
		})
	}
	return rec
}

func overviewFromStored(sc store.StoredCast) Overview {
	ov := Overview{Through: sc.Through, Characters: []Character{}, Beats: []Beat{}, Threads: []Thread{}}
	for _, c := range sc.Characters {
		pub := Character{
			ID: c.ID, LocalKey: c.LocalKey, Name: c.Name, Unresolved: c.Unresolved, Aliases: []Alias{},
			FirstChapter: c.FirstChapter, FirstEvidenceID: c.FirstEvidenceID, FirstPassage: c.FirstPassage,
		}
		if c.FirstPassage != nil {
			pub.FirstQuote = c.FirstPassage.Highlight
		}
		for _, a := range c.Aliases {
			pa := Alias{Name: a.Name, Context: a.Context, Chapter: a.Chapter, EvidenceID: a.EvidenceID, Passage: a.Passage}
			if a.Passage != nil {
				pa.Quote = a.Passage.Highlight
			}
			pub.Aliases = append(pub.Aliases, pa)
		}
		ov.Characters = append(ov.Characters, pub)
	}
	for _, b := range sc.Beats {
		pub := Beat{
			ID: b.ID, LocalKey: b.LocalKey, Title: b.Title, Kind: b.Kind, Chapter: b.Chapter, RevealChapter: b.RevealChapter,
			CharacterIDs: b.CharacterIDs, ThreadIDs: b.ThreadIDs, EvidenceID: b.EvidenceID, Passage: b.Passage,
		}
		if pub.CharacterIDs == nil {
			pub.CharacterIDs = []string{}
		}
		if pub.ThreadIDs == nil {
			pub.ThreadIDs = []string{}
		}
		if b.Passage != nil {
			pub.Quote = b.Passage.Highlight
		}
		ov.Beats = append(ov.Beats, pub)
	}
	for _, t := range sc.Threads {
		pub := Thread{ID: t.ID, LocalKey: t.LocalKey, Title: t.Title, Chapter: t.Chapter, EvidenceID: t.EvidenceID, Passage: t.Passage}
		if t.Passage != nil {
			pub.Quote = t.Passage.Highlight
		}
		ov.Threads = append(ov.Threads, pub)
	}
	return ov
}

func characterFromStored(c store.StoredCharacter) Character {
	return overviewFromStored(store.StoredCast{Characters: []store.StoredCharacter{c}}).Characters[0]
}

func beatFromStored(b store.StoredBeat) Beat {
	return overviewFromStored(store.StoredCast{Beats: []store.StoredBeat{b}}).Beats[0]
}

func threadFromStored(t store.StoredThread) Thread {
	return overviewFromStored(store.StoredCast{Threads: []store.StoredThread{t}}).Threads[0]
}
