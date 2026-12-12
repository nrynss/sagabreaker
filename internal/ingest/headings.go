package ingest

import (
	"regexp"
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

func (d *Document) headings() []headingLine {
	var result []headingLine
	contents := false
	listEnd := 0
	for l := range lines(d.source, d.Body) {
		title := strings.TrimSpace(l.text)
		if title == "" {
			continue
		}
		if len(result) == 0 && (strings.EqualFold(title, "CONTENTS") || strings.EqualFold(title, "TABLE OF CONTENTS")) {
			contents = true
			continue
		}
		m := heading.FindStringSubmatch(title)
		if m == nil {
			if contents && len(result) > 0 {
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
	halfway := len(result) / 2
	if halfway >= 2 && len(result)%2 == 0 && listEnd >= halfway {
		for i := 0; i < halfway; i++ {
			if result[i].key != result[i+halfway].key {
				return result
			}
		}
		result = result[halfway:]
		d.Body.Start = result[0].start
	}
	return result
}

func (d *Document) segment() {
	headings := d.headings()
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
			d.Chapters = append(d.Chapters, Chapter{Range: Range{h.start, end}, Ordinal: len(d.Chapters) + 1, Volume: v.Ordinal, Title: h.title})
		}
	}
}
