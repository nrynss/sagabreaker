// Package evidence verifies where words occur. A match says nothing about
// the correctness of a model's interpretation of those words.
package evidence

import (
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
// (zero means unspecified). Anchors are adjacent text in the same chapter.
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
func Resolve(d *ingest.Document, through int, c Candidate) (Result, error) {
	if d == nil || through < 1 || through > len(d.Chapters) {
		return Result{}, ingest.ErrRange
	}
	if through < len(d.Chapters) && d.Chapters[through-1].Uncertain {
		return Result{}, ingest.ErrRange
	}
	reject := Result{Status: Rejected}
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

	var found *Passage
	for _, ch := range d.Chapters[:through] {
		if c.Chapter != 0 && ch.Ordinal != c.Chapter {
			continue
		}
		text, err := d.Normalize(ch.Range)
		if err != nil {
			return Result{}, err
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
			if err != nil || !anchorsMatch(text, span, before.Value, after.Value) {
				continue
			}
			if found != nil {
				return Result{Status: Ambiguous}, nil
			}
			raw, err := d.Excerpt(ch.Range)
			if err != nil {
				return Result{}, err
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
	if found == nil {
		return reject, nil
	}
	return Result{Status: Exact, Passage: found}, nil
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
