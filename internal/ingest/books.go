package ingest

import (
	"regexp"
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
// heading grammar is deliberately untouched. Returns nil when the layout is
// not matched, leaving ordinary segmentation in charge.
func (d *Document) bookSections() []headingLine {
	var all []line
	for l := range lines(d.source, d.Body) {
		all = append(all, l)
	}
	var list []string
	i := 0
	for ; i < len(all); i++ {
		t := strings.TrimSpace(all[i].text)
		if t == "" {
			// A single blank may separate testaments; a longer gap ends the list.
			if i+1 < len(all) && strings.TrimSpace(all[i+1].text) == "" {
				break
			}
			continue
		}
		if heading.MatchString(t) || contentsLabel.MatchString(t) || len(t) > 100 || verseStart.MatchString(t) {
			return nil
		}
		list = append(list, t)
	}
	if len(list) < minBookList {
		return nil
	}
	listed := make(map[string]bool, len(list))
	for _, t := range list {
		listed[t] = true
	}
	var result []headingLine
	cursor := i
	for _, title := range list {
		for j := cursor; j < len(all); j++ {
			if strings.TrimSpace(all[j].text) != title {
				continue
			}
			if k := versesAfter(all, j, listed); k > 0 {
				result = append(result, headingLine{start: all[j].start, title: title, chapter: true})
				cursor = k
			}
			break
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
func versesAfter(all []line, at int, listed map[string]bool) int {
	seen, prev := 0, ""
	for k := at + 1; k < len(all); k++ {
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
