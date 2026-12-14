package ingest

import (
	"regexp"
	"strconv"
	"strings"
)

// Accept numbered headings on a line of their own, with optional subtitles.
// A line of prose merely mentioning a chapter is not a heading.
var heading = regexp.MustCompile(`(?i)^(chapter|part|volume|book)[ \t]+([0-9]+|[ivxlcdm]+|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve)\b(?:[.:—–-].*|[ \t]+[-–—].*)?$`)

type headingLine struct {
	start   int
	title   string
	chapter bool
	key     string
}

func sameTitle(line, title string) bool {
	return title != "" && strings.EqualFold(strings.TrimSuffix(line, "."), strings.TrimSuffix(title, "."))
}

var contentsLabel = regexp.MustCompile(`(?i)^(?:table\s+of\s+)?contents\s*[:.]?$`)

// Gutenberg title pages may repeat the book title on both sides of
// CONTENTS. Accept one byline only immediately after the known title.
func (d *Document) contentsStart(bookTitle string) int {
	titleSeen, bylineSeen := false, false
	for l := range lines(d.source, d.Body) {
		text := strings.TrimSpace(l.text)
		switch {
		case text == "":
		case !titleSeen && sameTitle(text, bookTitle):
			titleSeen = true
		case titleSeen && !bylineSeen && strings.HasPrefix(strings.ToLower(text), "by "):
			bylineSeen = true
		case contentsLabel.MatchString(text):
			return l.next
		default:
			return -1
		}
	}
	return -1
}

var numberedEntry = regexp.MustCompile(`^([0-9]+)[.)][ \t]+(.+)$`)

// Match a numbered list against every actual chapter subtitle, in order.
// Keep the first narrative line (including a prologue) at its original offset.
func (d *Document) stripNumberedList(start int, headings []headingLine) {
	if len(headings) == 0 {
		return
	}
	next := 0
	for l := range lines(d.source, Range{start, headings[0].start}) {
		title := strings.TrimSpace(l.text)
		if title == "" {
			continue
		}
		entry := numberedEntry.FindStringSubmatch(title)
		if next == len(headings) {
			if entry == nil {
				d.Body.Start = l.start
			}
			return
		}
		h := headings[next]
		if entry == nil || !h.chapter || entry[1] != strconv.Itoa(next+1) {
			return
		}
		match := heading.FindStringSubmatchIndex(h.title)
		subtitle := strings.TrimLeft(h.title[match[5]:], " .:—–-\t")
		if !sameTitle(entry[2], subtitle) {
			return
		}
		next++
	}
	if next == len(headings) {
		d.Body.Start = headings[0].start
	}
}

func (d *Document) headings(bookTitle string) []headingLine {
	var result []headingLine
	listStart := d.contentsStart(bookTitle)
	contents := listStart >= 0
	listEnd := 0
	for l := range lines(d.source, d.Body) {
		title := strings.TrimSpace(l.text)
		if title == "" || l.start < listStart {
			continue
		}
		if contents && len(result) == 0 && sameTitle(title, bookTitle) {
			continue
		}
		m := heading.FindStringSubmatch(title)
		if m == nil {
			if contents {
				listEnd = len(result)
				contents = false
			}
			continue
		}
		result = append(result, headingLine{l.start, title, strings.EqualFold(m[1], "chapter"), strings.ToLower(m[1] + " " + m[2])})
	}
	// A Gutenberg contents list may duplicate every heading and reveal later
	// chapter titles. Remove it only when the entire sequence repeats in order.
	// The first narrative heading may directly follow the last list entry.
	// Do not skip a partial repeat or any list containing intervening prose.
	if contents {
		listEnd = len(result)
	}
	if listStart >= 0 && listEnd == 0 {
		d.stripNumberedList(listStart, result)
		return result
	}
	halfway := len(result) / 2
	if halfway >= 2 && len(result)%2 == 0 && listEnd >= halfway {
		for i := 0; i < halfway; i++ {
			if result[i].key != result[i+halfway].key {
				return result
			}
		}
		// Retain any prologue or other narrative between the list and
		// first heading. Only a repeated publisher title is known metadata.
		gap := Range{result[halfway-1].start, result[halfway].start}
		result = result[halfway:]
		d.Body.Start = result[0].start
		for l := range lines(d.source, gap) {
			if l.start == gap.Start || strings.TrimSpace(l.text) == "" {
				continue
			}
			if sameTitle(strings.TrimSpace(l.text), bookTitle) {
				bookTitle = ""
				continue
			}
			d.Body.Start = l.start
			break
		}
	}
	return result
}

func (d *Document) segment(bookTitle string) {
	headings := d.bookSections()
	if headings != nil {
		d.Body.Start = headings[0].start
	} else {
		headings = d.headings(bookTitle)
	}
	// A remaining contents section may name later chapters even inside the
	// first visible prefix. Keep whole-work access, but distrust chapter limits.
	uncertain := false
	for l := range lines(d.source, d.Body) {
		if contentsLabel.MatchString(strings.TrimSpace(l.text)) {
			uncertain = true
			break
		}
	}
	var chapters []headingLine
	for _, h := range headings {
		if !h.chapter {
			d.Volumes = append(d.Volumes, Volume{Ordinal: len(d.Volumes) + 1, Title: h.title, Range: Range{h.start, d.Body.End}})
			continue
		}
		if len(d.Volumes) == 0 {
			d.Volumes = append(d.Volumes, Volume{Ordinal: 1, Range: d.Body})
		}
		chapters = append(chapters, h)
	}
	if len(d.Volumes) == 0 {
		d.Volumes = append(d.Volumes, Volume{Ordinal: 1, Range: d.Body})
	}
	for i := range d.Volumes {
		v := &d.Volumes[i]
		if i+1 < len(d.Volumes) {
			v.End = d.Volumes[i+1].Start
		}
		if len(chapters) == 0 || chapters[0].start >= v.End {
			d.Chapters = append(d.Chapters, Chapter{Range: v.Range, Ordinal: len(d.Chapters) + 1, Volume: v.Ordinal, Title: "Full text", Uncertain: true})
			continue
		}
		for len(chapters) > 0 && chapters[0].start < v.End {
			h := chapters[0]
			chapters = chapters[1:]
			end := v.End
			if len(chapters) > 0 && chapters[0].start < end {
				end = chapters[0].start
			}
			d.Chapters = append(d.Chapters, Chapter{Range: Range{h.start, end}, Ordinal: len(d.Chapters) + 1, Volume: v.Ordinal, Title: h.title, Uncertain: uncertain})
		}
	}
}
