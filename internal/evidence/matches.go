package evidence

import (
	"strings"
	"unicode/utf8"

	"github.com/nrynss/sagabreaker/internal/ingest"
)

// Match is one occurrence of a searched phrase in the permitted reading
// range, ready for the reader's match list. Original is absolute in the
// edition (half-open UTF-8 bytes); Snippet is display text around it.
type Match struct {
	Chapter  int          `json:"chapter"`
	Title    string       `json:"title,omitempty"`
	Snippet  string       `json:"snippet"`
	Original ingest.Range `json:"original"`
}

// MatchList is a bounded list of matches plus the full count. Total can
// exceed len(Matches) when the list is capped; it never counts text
// outside the permitted range.
type MatchList struct {
	Matches []Match
	Total   int
}

// FindAll lists occurrences of the candidate's quote in book order across
// the permitted chapters, stopping collection at limit but still counting
// every occurrence. It applies the candidate's surrounding anchors exactly
// as Resolve does; the chapter hint is ignored because a list is always in
// book order. Quote clean-up is the same quoteAttempts chain Resolve uses,
// so a wrapped phrase lists the same matches as the plain words. Only text
// within d.Chapters[:through] is read.
func FindAll(d *ingest.Document, through int, c Candidate, limit int) (MatchList, error) {
	if d == nil || through < 1 || through > len(d.Chapters) {
		return MatchList{}, ingest.ErrRange
	}
	if limit < 1 {
		limit = 1
	}
	var last MatchList
	for _, quote := range quoteAttempts(c.Quote) {
		c.Quote = quote
		list, err := findAll(d, through, c, limit)
		if err != nil {
			return MatchList{}, err
		}
		if list.Total > 0 {
			return list, nil
		}
		last = list
	}
	return last, nil
}

// findAll is FindAll for one already-cleaned quote spelling.
func findAll(d *ingest.Document, through int, c Candidate, limit int) (MatchList, error) {
	var out MatchList
	// Whitespace-only anchors say nothing about where the quote is.
	if strings.TrimSpace(c.Before) == "" {
		c.Before = ""
	}
	if strings.TrimSpace(c.After) == "" {
		c.After = ""
	}
	quote, err := ingest.Normalize(c.Quote)
	if err != nil {
		return out, err
	}
	if quote.Value == "" {
		return out, nil
	}
	before, err := ingest.Normalize(c.Before)
	if err != nil {
		return out, err
	}
	if c.Before != "" && before.Value == "" {
		return out, nil
	}
	after, err := ingest.Normalize(c.After)
	if err != nil {
		return out, err
	}
	if c.After != "" && after.Value == "" {
		return out, nil
	}
	for _, ch := range d.Chapters[:through] {
		text, err := d.Normalize(ch.Range)
		if err != nil {
			return out, err
		}
		var raw string
		for offset := 0; offset < len(text.Value); {
			i := strings.Index(text.Value[offset:], quote.Value)
			if i < 0 {
				break
			}
			start := offset + i
			// Advance one byte so overlapping occurrences still count.
			offset = start + 1
			span := ingest.Range{Start: start, End: start + len(quote.Value)}
			if !anchorsMatch(text, span, before.Value, after.Value) {
				continue
			}
			original, err := text.Original(span)
			if err != nil {
				continue
			}
			out.Total++
			if len(out.Matches) >= limit {
				continue
			}
			if raw == "" {
				raw, err = d.Excerpt(ch.Range)
				if err != nil {
					return out, err
				}
			}
			out.Matches = append(out.Matches, Match{
				Chapter:  ch.Ordinal,
				Title:    ch.Title,
				Snippet:  snippet(raw, original.Start-ch.Start, original.End-ch.Start),
				Original: original,
			})
		}
	}
	return out, nil
}

// CountQuote counts occurrences of the candidate's quote in the normalized
// text of r, overlapping ones included, without returning any of that text.
// It is how matches beyond the reading limit are reported: a count, never a
// passage. It applies the candidate's surrounding anchors exactly as FindAll
// does, so a listed match and a counted one agree on what is an occurrence;
// the chapter hint is ignored because r is an explicit range. It tries the
// same quoteAttempts clean-up as Resolve and FindAll, so a hidden phrase
// wrapped in quotation marks is counted like the plain words.
func CountQuote(d *ingest.Document, r ingest.Range, c Candidate) (int, error) {
	if d == nil {
		return 0, ingest.ErrRange
	}
	if r.Start >= r.End {
		return 0, nil
	}
	for _, q := range quoteAttempts(c.Quote) {
		c.Quote = q
		n, err := countQuote(d, r, c)
		if err != nil {
			return 0, err
		}
		if n > 0 {
			return n, nil
		}
	}
	return 0, nil
}

// countQuote is CountQuote for one already-cleaned quote spelling.
func countQuote(d *ingest.Document, r ingest.Range, c Candidate) (int, error) {
	// Whitespace-only anchors say nothing about where the quote is.
	if strings.TrimSpace(c.Before) == "" {
		c.Before = ""
	}
	if strings.TrimSpace(c.After) == "" {
		c.After = ""
	}
	q, err := ingest.Normalize(c.Quote)
	if err != nil {
		return 0, err
	}
	if q.Value == "" || r.Start >= r.End {
		return 0, nil
	}
	before, err := ingest.Normalize(c.Before)
	if err != nil {
		return 0, err
	}
	if c.Before != "" && before.Value == "" {
		return 0, nil
	}
	after, err := ingest.Normalize(c.After)
	if err != nil {
		return 0, err
	}
	if c.After != "" && after.Value == "" {
		return 0, nil
	}
	text, err := d.Normalize(r)
	if err != nil {
		return 0, err
	}
	count := 0
	for offset := 0; offset < len(text.Value); {
		i := strings.Index(text.Value[offset:], q.Value)
		if i < 0 {
			break
		}
		start := offset + i
		offset = start + 1
		if !anchorsMatch(text, ingest.Range{Start: start, End: start + len(q.Value)}, before.Value, after.Value) {
			continue
		}
		count++
	}
	return count, nil
}

// snippetRunes is the display width of a match snippet, hit included.
const snippetRunes = 120

// snippet returns about snippetRunes runes of raw around [start,end), with
// an ellipsis on each side that was clipped. Whitespace is collapsed so the
// result reads as one list label.
func snippet(raw string, start, end int) string {
	if start < 0 {
		start = 0
	}
	if end > len(raw) {
		end = len(raw)
	}
	if start >= end {
		return ""
	}
	budget := snippetRunes - utf8.RuneCountInString(raw[start:end])
	if budget < 0 {
		budget = 0
	}
	leftBudget := budget / 2
	rightBudget := budget - leftBudget
	left := start
	for n := 0; n < leftBudget && left > 0; n++ {
		_, size := utf8.DecodeLastRuneInString(raw[:left])
		left -= size
	}
	right := end
	for n := 0; n < rightBudget && right < len(raw); n++ {
		_, size := utf8.DecodeRuneInString(raw[right:])
		right += size
	}
	text := strings.Join(strings.Fields(raw[left:right]), " ")
	if left > 0 {
		text = "…" + text
	}
	if right < len(raw) {
		text += "…"
	}
	return text
}
