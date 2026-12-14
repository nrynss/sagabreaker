package ingest

import (
	"regexp"
	"sort"
	"strings"
)

// minBookList is the shortest title list treated as a table of books.
const minBookList = 20

var verseStart = regexp.MustCompile(`^[0-9]+:[0-9]+[ \t]`)

// bookSections recognises the layout of the Project Gutenberg King James
// Bible, whose 66 books have no "Chapter N" heading. The text opens with an
// unlabelled list of book titles, then repeats each title on a line of its
// own as the head of that book's verses ("1:1 ..."). The rule needs all of:
// a leading list of at least minBookList title lines, no line of which is a
// numbered heading; and, for each list entry in order, the next line equal to
// it in the body must be followed by a verse line, allowing a short subtitle
// ("Otherwise Called: ...", "or The Preacher") in between. Testament titles
// also appear in the list but run straight into the next book's title, so
// they are skipped. The general
// heading grammar is deliberately untouched. The leading list is capped at
// maxBookList titles, so hard-wrapped prose is rejected after a hundred lines
// and matching is linear in the text. Returns nil when the layout is
// not matched, leaving ordinary segmentation in charge.
func (d *Document) bookSections() []headingLine {
	var steps int
	return d.bookSectionsCounting(&steps)
}

// maxBookList caps the leading list. The Bible has 66 books and two testament
// titles; anything much longer is prose, not a table of books, and is
// rejected as soon as the cap is passed instead of being read to its end.
const maxBookList = 100

// maxOccurrences caps the lines that repeat a listed title. The Bible has a
// few hundred at most; a text with more is not laid out as a table of books.
const maxOccurrences = 10_000

// occurrence is one body line equal to a listed title.
type occurrence struct {
	start  int // byte offset of the line
	number int // line number
	verse  int // line number of the verse line that follows it, 0 if none
}

// bookSectionsCounting does the work of bookSections and adds one to steps for
// every line it examines, so a test can assert the cost is linear without
// timing anything. It reads the body once and never keeps its lines: only the
// listed titles and the places they recur are stored, both capped, so a large
// upload costs no extra memory.
func (d *Document) bookSectionsCounting(steps *int) []headingLine {
	var list []string
	var listed map[string]bool // set once the list has ended
	where := map[string][]*occurrence{}
	total, number, blank := 0, 0, false
	// Occurrences still waiting for a verse line. Each lasts at most
	// maxSubtitleLines non-blank lines, so there are never many.
	var open []pending
	for l := range lines(d.source, d.Body) {
		*steps++
		number++
		t := strings.TrimSpace(l.text)
		if listed == nil {
			if t == "" {
				// A single blank may separate testaments; a longer gap ends the list.
				if blank {
					if len(list) < minBookList {
						return nil
					}
					listed = make(map[string]bool, len(list))
					for _, title := range list {
						listed[title] = true
					}
				}
				blank = true
				continue
			}
			blank = false
			if heading.MatchString(t) || contentsLabel.MatchString(t) || len(t) > 100 || verseStart.MatchString(t) {
				return nil
			}
			if list = append(list, t); len(list) > maxBookList {
				return nil
			}
			continue
		}
		if t == "" {
			continue
		}
		if len(open) > 0 {
			verse := verseStart.MatchString(t)
			keep := open[:0]
			for _, p := range open {
				*steps++
				if verse {
					p.at.verse = number
				} else if p.next(t, listed[t]) {
					keep = append(keep, p)
				}
			}
			open = keep
		}
		if listed[t] {
			if total++; total > maxOccurrences {
				return nil
			}
			o := &occurrence{start: l.start, number: number}
			where[t] = append(where[t], o)
			open = append(open, pending{at: o})
		}
	}
	var result []headingLine
	cursor := 0
	for _, title := range list {
		at := where[title]
		n := sort.Search(len(at), func(i int) bool { return at[i].number >= cursor })
		// Only the first occurrence at or after the cursor is tried.
		if n == len(at) || at[n].verse == 0 {
			continue
		}
		result = append(result, headingLine{start: at[n].start, title: title, chapter: true})
		cursor = at[n].verse
	}
	if len(result) < minBookList {
		return nil
	}
	return result
}

// maxSubtitleLines bounds the subtitle block between a book title and its
// first verse.
const maxSubtitleLines = 8

// pending is a title occurrence whose verse line has not been reached: only
// blank or short subtitle lines, none of them another listed title, may
// intervene.
type pending struct {
	at    *occurrence
	seen  int
	colon bool // the previous subtitle line ended with a colon
}

// next takes a non-blank line that is not a verse and reports whether the
// occurrence can still be a book head.
func (p *pending) next(t string, isTitle bool) bool {
	// Another book's title only belongs to this one as the alternative name
	// after "Otherwise Called:".
	if len(t) > 100 || (isTitle && !p.colon) {
		return false
	}
	p.seen++
	p.colon = strings.HasSuffix(t, ":")
	return p.seen <= maxSubtitleLines
}
