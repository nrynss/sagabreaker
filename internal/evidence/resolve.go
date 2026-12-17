// Package evidence verifies where words occur. A match says nothing about
// the correctness of a model's interpretation of those words.
package evidence

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/nrynss/sagabreaker/internal/ingest"
)

type Status string

const (
	Exact     Status = "exact"
	Ambiguous Status = "ambiguous"
	Rejected  Status = "rejected"
)

// Candidate carries untrusted model output. Chapter is a one-based hint
// (zero means unspecified): resolution searches the hinted chapter
// first, and only when no anchor-matching occurrence exists there
// does it fall back to the whole permitted range (see Resolve).
// Anchors are adjacent text in the same chapter as the occurrence.
type Candidate struct {
	Quote   string `json:"quote"`
	Chapter int    `json:"chapter,omitempty"`
	Before  string `json:"before,omitempty"`
	After   string `json:"after,omitempty"`
}

type Result struct {
	Status  Status   `json:"status"`
	Passage *Passage `json:"passage,omitempty"`
}

// Passage exists only for an exact match. Render the three strings directly.
// Original is absolute in the edition and Normalized is local to its chapter.
// Both use half-open UTF-8 bytes, never JavaScript string indices.
type Passage struct {
	ID         string       `json:"id,omitempty"`
	Chapter    int          `json:"chapter"`
	Original   ingest.Range `json:"original"`
	Normalized ingest.Range `json:"normalized"`
	Before     string       `json:"before"`
	Highlight  string       `json:"highlight"`
	After      string       `json:"after"`
}

type Counts struct {
	Exact     int `json:"exact"`
	Ambiguous int `json:"ambiguous"`
	Rejected  int `json:"rejected"`
}

// Resolve requires an explicit inclusive chapter limit from the reader's
// trusted scope. For a whole work pass len(d.Chapters). Hidden chapters cannot
// turn a visible match into an ambiguity, even when a hint names one.
//
// Chapter-hint semantics: a nonzero hint narrows the first search to
// that chapter, so a quote occurring once there is Exact even if it
// also occurs elsewhere in the permitted range. Only when the hinted
// chapter yields no occurrence at all does resolution fall back to
// searching every permitted chapter: exactly one anchor-matching
// occurrence in the permitted range is Exact (the Passage carries
// the resolved chapter, not the hint), several are Ambiguous, and
// none is Rejected. The fallback never searches beyond through, so
// it cannot leak a hidden passage or manufacture a spoiler-safe
// match from outside the reader's scope.
//
// Anchors only choose between repeated occurrences. When they match nothing
// but the quote itself occurs exactly once in the permitted range, there is
// only one place it can be, so that passage is Exact: models often describe
// the surroundings instead of copying them. A repeated quote whose anchors
// match nothing stays Rejected.
//
// Models also wrap a copied passage in quotation marks of their own. Only when
// the quote as given is Rejected, and one pair of double quotation marks
// encloses all of it, the words inside are resolved by the same rules. The
// passage returned is always the book's own text.
func Resolve(d *ingest.Document, through int, c Candidate) (Result, error) {
	for _, quote := range quoteAttempts(c.Quote) {
		c.Quote = quote
		res, err := resolve(d, through, c)
		if err != nil || res.Status != Rejected {
			return res, err
		}
	}
	return Result{Status: Rejected}, nil
}

// quoteAttempts returns the spellings of a model-supplied quote to try, in
// order: the text as given, then the same words with one layer of model
// wrapping removed. It is the single source of that clean-up for Resolve,
// FindAll and CountQuote. The chain stops at the first wrapper that applies,
// exactly as the original one-step rules did: surrounding quotation marks
// (and a label inside them), otherwise a JSON object, otherwise a leading
// "text:" label or ">" marker.
func quoteAttempts(raw string) []string {
	attempts := []string{raw}
	quote, err := ingest.Normalize(raw)
	if err != nil {
		return attempts
	}
	inner, opened := strings.CutPrefix(quote.Value, `"`)
	inner, closed := strings.CutSuffix(inner, `"`)
	if opened && closed && strings.TrimSpace(inner) != "" && !strings.Contains(inner, `"`) {
		attempts = append(attempts, inner)
		// A label inside the quotation marks ("text: ...") gets the
		// same one-step clean-up as an unquoted one.
		if stripped, ok := stripQuoteMarker(inner); ok {
			attempts = append(attempts, stripped)
		}
		return attempts
	}
	// Models sometimes wrap the copied words in a small JSON object
	// ({"text":"...","chapter":1}).
	if inner, ok := unwrapJSONQuote(raw); ok {
		return append(attempts, inner)
	}
	// Models sometimes put a label or a quote marker in front of the
	// copied words ("text: ...", "> ...").
	if stripped, ok := stripQuoteMarker(quote.Value); ok {
		attempts = append(attempts, stripped)
	}
	return attempts
}

// unwrapJSONQuote returns the "text" or "quote" string of a quote that
// is itself a JSON object. It reports false for anything else or an
// empty string.
func unwrapJSONQuote(q string) (string, bool) {
	q = strings.TrimSpace(q)
	if !strings.HasPrefix(q, "{") || !strings.HasSuffix(q, "}") {
		return "", false
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(q), &obj); err != nil {
		return "", false
	}
	for _, k := range []string{"text", "quote"} {
		if v, ok := obj[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}

// stripQuoteMarker removes one leading "text:" label or run of ">"
// quote markers. It reports false when there is no marker or nothing
// is left after it.
func stripQuoteMarker(q string) (string, bool) {
	s := strings.TrimSpace(q)
	switch {
	case len(s) >= 5 && strings.EqualFold(s[:5], "text:"):
		s = s[5:]
	case strings.HasPrefix(s, ">"):
		s = strings.TrimLeft(s, ">")
	default:
		return "", false
	}
	s = strings.TrimSpace(s)
	return s, s != ""
}

func resolve(d *ingest.Document, through int, c Candidate) (Result, error) {
	if d == nil || through < 1 || through > len(d.Chapters) {
		return Result{}, ingest.ErrRange
	}
	if through < len(d.Chapters) && d.Chapters[through-1].Uncertain {
		return Result{}, ingest.ErrRange
	}
	reject := Result{Status: Rejected}
	// Anchors made only of whitespace say nothing about where the
	// quote is: treat them as absent rather than as a mismatch.
	if strings.TrimSpace(c.Before) == "" {
		c.Before = ""
	}
	if strings.TrimSpace(c.After) == "" {
		c.After = ""
	}
	if c.Chapter < 0 || c.Chapter > through {
		return reject, nil
	}
	quote, err := ingest.Normalize(c.Quote)
	if err != nil || quote.Value == "" {
		return reject, nil
	}
	before, err := ingest.Normalize(c.Before)
	if err != nil || (c.Before != "" && before.Value == "") {
		return reject, nil
	}
	after, err := ingest.Normalize(c.After)
	if err != nil || (c.After != "" && after.Value == "") {
		return reject, nil
	}

	// search scans the permitted chapters (onlyChapter != 0 restricts
	// to that one chapter) for anchor-matching occurrences. It reports
	// the first passage and whether a second occurrence was seen
	// (ambiguous), stopping as soon as ambiguity is proven.
	search := func(onlyChapter int, before, after string) (*Passage, bool, error) {
		var found *Passage
		for _, ch := range d.Chapters[:through] {
			if onlyChapter != 0 && ch.Ordinal != onlyChapter {
				continue
			}
			text, err := d.Normalize(ch.Range)
			if err != nil {
				return nil, false, err
			}
			for offset := 0; offset < len(text.Value); {
				i := strings.Index(text.Value[offset:], quote.Value)
				if i < 0 {
					break
				}
				start := offset + i
				// Advance only one byte so overlapping occurrences still count.
				offset = start + 1
				span := ingest.Range{Start: start, End: start + len(quote.Value)}
				original, err := text.Original(span)
				if err != nil || !anchorsMatch(text, span, before, after) {
					continue
				}
				if found != nil {
					return nil, true, nil
				}
				raw, err := d.Excerpt(ch.Range)
				if err != nil {
					return nil, false, err
				}
				left, right := original.Start-ch.Start, original.End-ch.Start
				found = &Passage{
					Chapter: ch.Ordinal, Original: original, Normalized: span,
					// Keep a retained citation from pinning the entire original book.
					Before:    strings.Clone(tail(raw[:left])),
					Highlight: strings.Clone(raw[left:right]),
					After:     strings.Clone(head(raw[right:])),
				}
			}
		}
		return found, false, nil
	}

	// A nonzero hint narrows first: a unique occurrence inside the
	// hinted chapter is Exact even if the quote recurs elsewhere,
	// and duplicates inside the hinted chapter stay Ambiguous. Only
	// a complete miss in the hinted chapter falls back to the whole
	// permitted range, where uniqueness over chapters[:through] is
	// then required.
	passes := []int{0}
	if c.Chapter != 0 {
		passes = []int{c.Chapter, 0}
	}
	for _, only := range passes {
		found, ambiguous, err := search(only, before.Value, after.Value)
		if err != nil {
			return Result{}, err
		}
		if ambiguous {
			return Result{Status: Ambiguous}, nil
		}
		if found != nil {
			return Result{Status: Exact, Passage: found}, nil
		}
	}
	if before.Value != "" || after.Value != "" {
		found, _, err := search(0, "", "")
		if err != nil {
			return Result{}, err
		}
		if found != nil {
			return Result{Status: Exact, Passage: found}, nil
		}
	}
	return reject, nil
}

// Whitespace separating a quote from an anchor is optional. Each anchor
// must itself end on real source boundaries (no partial ellipsis matches).
func anchorsMatch(text ingest.Text, span ingest.Range, before, after string) bool {
	if before != "" {
		left := strings.TrimSuffix(text.Value[:span.Start], " ")
		if !strings.HasSuffix(left, before) {
			return false
		}
		if _, err := text.Original(ingest.Range{Start: len(left) - len(before), End: len(left)}); err != nil {
			return false
		}
	}
	if after != "" {
		right := strings.TrimPrefix(text.Value[span.End:], " ")
		if !strings.HasPrefix(right, after) {
			return false
		}
		start := len(text.Value) - len(right)
		if _, err := text.Original(ingest.Range{Start: start, End: start + len(after)}); err != nil {
			return false
		}
	}
	return true
}

const contextRunes = 100

func head(s string) string {
	n := 0
	for i := range s {
		if n == contextRunes {
			return s[:i]
		}
		n++
	}
	return s
}

func tail(s string) string {
	i := len(s)
	for n := 0; n < contextRunes && i > 0; n++ {
		_, size := utf8.DecodeLastRuneInString(s[:i])
		i -= size
	}
	return s[i:]
}
