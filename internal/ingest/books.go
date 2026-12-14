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

// bookSectionsCounting does the work of bookSections and adds one to steps for
// every line it examines, so a test can assert the cost is linear without
// timing anything. Both passes are bounded: the list scan stops after
// maxBookList titles, and each listed title is looked up in an index of the
// body built in one pass, so the matching never rescans the document.
func (d *Document) bookSectionsCounting(steps *int) []headingLine {
	var all []line
	var list []string
	listEnd := -1 // the first of the two blank lines that end the list
	for l := range lines(d.source, d.Body) {
		*steps++
		all = append(all, l)
		if listEnd >= 0 {
			continue
		}
		t := strings.TrimSpace(l.text)
		if t == "" {
			// A single blank may separate testaments; a longer gap ends the list.
			if n := len(all); n > 1 && strings.TrimSpace(all[n-2].text) == "" {
				listEnd = n - 2
			}
			continue
		}
		if heading.MatchString(t) || contentsLabel.MatchString(t) || len(t) > 100 || verseStart.MatchString(t) {
			return nil
		}
		if list = append(list, t); len(list) > maxBookList {
			return nil
		}
	}
	if listEnd < 0 {
		listEnd = len(all)
	}
	if len(list) < minBookList {
		return nil
	}
	listed := make(map[string]bool, len(list))
	for _, t := range list {
		listed[t] = true
	}
	// Where each listed title occurs after the list, in document order.
	where := make(map[string][]int, len(listed))
	for j := listEnd; j < len(all); j++ {
		*steps++
		if t := strings.TrimSpace(all[j].text); listed[t] {
			where[t] = append(where[t], j)
		}
	}
	var result []headingLine
	cursor := listEnd
	for _, title := range list {
		at := where[title]
		n := sort.SearchInts(at, cursor)
		if n == len(at) {
			continue
		}
		// Only the first occurrence at or after the cursor is tried.
		j := at[n]
		if k := versesAfter(all, j, listed, steps); k > 0 {
			result = append(result, headingLine{start: all[j].start, title: title, chapter: true})
			cursor = k
		}
	}
	if len(result) < minBookList {
		return nil
	}
	return result
}

// maxSubtitleLines bounds the subtitle block between a book title and its
// first verse.
const maxSubtitleLines = 8

// versesAfter returns the index of the first verse line after all[at] if only
// blank or short subtitle lines intervene and none is another listed title.
func versesAfter(all []line, at int, listed map[string]bool, steps *int) int {
	seen, prev := 0, ""
	for k := at + 1; k < len(all); k++ {
		*steps++
		t := strings.TrimSpace(all[k].text)
		switch {
		case t == "":
		case verseStart.MatchString(t):
			return k
		case len(t) > 100 || (listed[t] && !strings.HasSuffix(prev, ":")):
			// Another book's title only belongs to this one as the
			// alternative name after "Otherwise Called:".
			return 0
		default:
			if seen++; seen > maxSubtitleLines {
				return 0
			}
		}
		if t != "" {
			prev = t
		}
	}
	return 0
}
