package ingest

import (
	"regexp"
	"strconv"
	"strings"
)

// Accept numbered headings on a line of their own, with optional subtitles.
// A line of prose merely mentioning a chapter is not a heading. "Chapter the
// Last" is the closing chapter of some books (Huckleberry Finn).
var heading = regexp.MustCompile(`(?i)^(chapter|part|volume|book)[ \t]+([0-9]+|[ivxlcdm]+|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|the[ \t]+last)\b(?:[.:—–-].*|[ \t]+[-–—].*)?$`)

// Some editions number their sections without the word "chapter": a stave
// (A Christmas Carol), an act or scene (Hamlet), "THE FIRST BOOK"
// (Meditations), or a bare numeral on a line of its own (The Great Gatsby,
// The Time Machine). Each pattern below is anchored to the whole line and
// allows a subtitle only after punctuation or a dash, so a prose line that
// merely begins with "Act" or a number is never a heading. They are tried
// only when the general grammar found nothing (see segment), so an edition
// that already splits is untouched.
const sectionNumeral = `[0-9]+|[ivxlcdm]+|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve`

var (
	staveHeading = regexp.MustCompile(`(?i)^stave[ \t]+(` + sectionNumeral + `)\b(?:[.:—–-].*|[ \t]+[-–—].*)?$`)
	actHeading   = regexp.MustCompile(`(?i)^act[ \t]+(` + sectionNumeral + `)\b(?:[.:—–-].*|[ \t]+[-–—].*)?$`)
	sceneHeading = regexp.MustCompile(`(?i)^scene[ \t]+(` + sectionNumeral + `)\b(?:[.:—–-].*|[ \t]+[-–—].*)?$`)
	ordinalBook  = regexp.MustCompile(`(?i)^the[ \t]+(first|second|third|fourth|fifth|sixth|seventh|eighth|ninth|tenth|eleventh|twelfth)[ \t]+book$`)
	// An uppercase Roman or Arabic numeral alone: the conservative context
	// (blank lines around it, and a 1..N sequence in sectionHeadings) is
	// what keeps it out of running text. Lowercase Roman is left out on
	// purpose: "i." is far more often a list item or prose than a chapter.
	bareNumeral = regexp.MustCompile(`^(?:[0-9]+|[IVXLCDM]+)\.?$`)
)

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
		return d.numeralChapters(d.dropContentsRun(result))
	}
	halfway := len(result) / 2
	if halfway >= 2 && len(result)%2 == 0 && listEnd >= halfway {
		for i := 0; i < halfway; i++ {
			if result[i].key != result[i+halfway].key {
				return d.numeralChapters(d.dropContentsRun(result))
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
	return d.numeralChapters(d.dropContentsRun(result))
}

// minContentsRun is the shortest run of headings treated as a table of
// contents. Two or three repeated headings are too easily a real structure
// (a part and its first chapters), while a contents list names many.
const minContentsRun = 4

// maxContentsGap bounds the lines between two headings of a contents run.
// A real chapter's gap is prose and breaks the run after a few lines.
const maxContentsGap = 40

// maxContentsPlain bounds the lines in a gap that are neither blank nor a
// recognised contents entry. Huckleberry Finn writes one or two wrapped
// subtitle lines after each contents heading; Faraday as a Discoverer up to
// three; Treasure Island writes one part title.
const maxContentsPlain = 3

// maxContentsPlainLine bounds each of those lines. A contents entry is a
// title, not a paragraph.
const maxContentsPlainLine = 100

// contentsEntry recognises the lines of a table of contents that are not
// themselves headings: a numbered chapter entry ("I.  THE OLD SEA-DOG ...")
// and a dotted leader ending in a page number ("... . . . .  11"). They do not
// count against maxContentsPlain, so a long dotted list still reads as one
// contents block.
var contentsEntry = regexp.MustCompile(`^(?:[ivxlcdm]+|[0-9]+)\.[ \t]+\S|(?:\.[ \t]*){3,}[0-9]+[ \t]*$`)

// dropContentsRun removes a leading table of contents that the CONTENTS
// label rules did not catch, because the list sits after a title page,
// dedication or preface. A run is accepted only when all of the following
// hold, so ordinary books are untouched:
//
//   - at least minContentsRun headings are joined by contents-like gaps: each
//     gap has at most maxContentsPlain short lines that are not contents
//     entries, and at most maxContentsGap lines in all;
//   - the same heading sequence (by label, not subtitle) repeats later in the
//     document, which is what distinguishes a list from a real opening run;
//   - the dropped prefix is exactly as long as that repeat, so the body copy
//     is kept whole.
//
// The longest matching run is dropped, and the drop repeats while another
// copy follows, so a list printed twice still leaves the body. The length
// check also covers a list that runs straight into the first body heading
// (Treasure Island repeats the part headings with only the book title
// between them): the repeat starts at the first body heading, so dropping
// the prefix there leaves the body copy.
//
// The retained body copy's start is recorded in contentsPrefix, so segment
// does not distrust the chapters because the consumed CONTENTS label is
// still inside the body range.
func (d *Document) dropContentsRun(headings []headingLine) []headingLine {
	for len(headings) > 0 {
		run := 1
		for run < len(headings) && d.contentsGap(Range{headings[run-1].start, headings[run].start}) {
			run++
		}
		match := 0
		for n := min(run, len(headings)/2); n >= minContentsRun; n-- {
			same := true
			for i := 0; i < n && same; i++ {
				same = headings[i].key == headings[n+i].key
			}
			if same {
				match = n
				break
			}
		}
		if match == 0 {
			return headings
		}
		d.contentsPrefix = headings[match].start
		headings = headings[match:]
	}
	return headings
}

// contentsGap reports whether the text between two headings looks like the
// inside of a contents list rather than a chapter.
func (d *Document) contentsGap(r Range) bool {
	plain, total := 0, 0
	for l := range lines(d.source, r) {
		if l.start == r.Start {
			continue // the heading itself
		}
		text := strings.TrimSpace(l.text)
		if text == "" {
			continue
		}
		total++
		if total > maxContentsGap {
			return false
		}
		if contentsEntry.MatchString(strings.ToLower(text)) {
			continue
		}
		plain++
		if plain > maxContentsPlain || len(text) > maxContentsPlainLine {
			return false
		}
	}
	return true
}

// numeralChapters adds bare Roman numeral chapter headings inside volumes to
// a document that has volume headings but no chapter headings, as Treasure
// Island writes "PART ONE--The Old Buccaneer" and then "I" over the chapter
// title. sectionHeadings does this when no other heading exists; here the
// part headings already matched the general grammar, so the numerals are
// merged in.
//
// The numeral must be a line of its own between blank lines, followed by one
// short title line and a blank (see maxNumeralTitle). At least four are
// required. They must start at 1 and rise, with at most one break: Treasure
// Island prints XXVII where XVII belongs, and one misprint must not discard
// every chapter.
func (d *Document) numeralChapters(headings []headingLine) []headingLine {
	hasChapter, hasVolume := false, false
	for _, h := range headings {
		if h.chapter {
			hasChapter = true
		} else {
			hasVolume = true
		}
	}
	if hasChapter || !hasVolume {
		return headings
	}
	type candidate struct {
		start int
		title string
		value int
	}
	var found []candidate
	for i := range headings {
		end := d.Body.End
		if i+1 < len(headings) {
			end = headings[i+1].start
		}
		var all []string
		var starts []int
		for l := range lines(d.source, Range{headings[i].start, end}) {
			all = append(all, strings.TrimSpace(l.text))
			starts = append(starts, l.start)
		}
		for j, text := range all {
			if !bareNumeral.MatchString(text) {
				continue
			}
			value, ok := numeralValue(text)
			if !ok {
				continue
			}
			title := text
			next := j + 1
			switch {
			case next >= len(all) || all[next] == "":
			case len(all[next]) <= maxNumeralTitle && next+1 < len(all) && all[next+1] == "":
				if !strings.HasSuffix(title, ".") {
					title += "."
				}
				title += " " + all[next]
			default:
				continue
			}
			found = append(found, candidate{starts[j], title, value})
		}
	}
	if len(found) < 4 || found[0].value != 1 {
		return headings
	}
	breaks := 0
	for i := 1; i < len(found); i++ {
		if found[i].value <= found[i-1].value {
			breaks++
		}
	}
	if breaks > 1 {
		return headings
	}
	out := make([]headingLine, 0, len(headings)+len(found))
	next := 0
	for _, h := range headings {
		for next < len(found) && found[next].start < h.start {
			c := found[next]
			out = append(out, headingLine{start: c.start, title: c.title, chapter: true, key: "numeral " + strconv.Itoa(c.value)})
			next++
		}
		out = append(out, h)
	}
	for ; next < len(found); next++ {
		c := found[next]
		out = append(out, headingLine{start: c.start, title: c.title, chapter: true, key: "numeral " + strconv.Itoa(c.value)})
	}
	return out
}

func (d *Document) segment(bookTitle string) {
	headings := d.bookSections()
	if headings != nil {
		d.Body.Start = headings[0].start
	} else {
		headings = d.headings(bookTitle)
		if len(headings) == 0 {
			// Section styles are anchored to a line of their own between blank
			// lines, and a repeated contents list is dropped. A partly matched
			// list still leaves the sequence out of order, which sectionHeadings
			// reports so limits through it are not trusted.
			if sections, uncertain := d.sectionHeadings(); len(sections) > 0 {
				d.split(sections, uncertain)
				return
			}
		}
	}
	// A remaining contents section may name later chapters even inside the
	// first visible prefix. Keep whole-work access, but distrust chapter limits.
	// A contents prefix the splitter already dropped and proved is consumed:
	// its label stays in the body range only because a preface or front matter
	// before the first real heading is kept for whole-book reading.
	uncertain := false
	for l := range lines(d.source, d.Body) {
		if l.start < d.contentsPrefix {
			continue
		}
		if contentsLabel.MatchString(strings.TrimSpace(l.text)) {
			uncertain = true
			break
		}
	}
	d.split(headings, uncertain)
}

// split turns heading lines into volumes and chapters. A non-chapter heading
// opens a volume; chapters are numbered continuously across volumes.
func (d *Document) split(headings []headingLine, uncertain bool) {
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

// maxNumeralTitle bounds the short title line that may follow a bare numeral
// (The Time Machine writes " I." and then "Introduction").
const maxNumeralTitle = 80

// sectionHeading is a candidate section heading with its style and value.
type sectionHeading struct {
	headingLine
	kind  string // stave, act, scene, book or numeral
	value int
}

// sectionHeadings recognises the styles of books that do not number their
// sections with the word "chapter". It is only consulted when the general
// grammar found nothing, so every edition that already splits is untouched.
//
// Every heading is a line of its own between blank lines: the surrounding
// blanks are what separate a heading from running text that merely starts
// with "Act" or a number, and they also reject a normal contents list, whose
// entries sit on consecutive lines. A bare numeral may instead be followed by
// one short title line and a blank (The Time Machine). Bare numerals must also
// form one 1..N sequence in order, which rejects a year or a lone number. A
// leading list that repeats exactly (a contents list with blank lines between
// entries) is dropped before that check, so a numeral list repeats cleanly.
//
// The second result says a limit through these chapters should be distrusted:
// the recognised styles do not run in order, so a partially matched contents
// list may have left a tail folded into the last chapter. Returns nil headings
// when no style is matched.
func (d *Document) sectionHeadings() ([]headingLine, bool) {
	type textLine struct {
		start int
		text  string
	}
	var all []textLine
	for l := range lines(d.source, d.Body) {
		all = append(all, textLine{l.start, strings.TrimSpace(l.text)})
	}
	blank := func(i int) bool { return i < 0 || i >= len(all) || all[i].text == "" }
	var collected []sectionHeading
	for i, l := range all {
		if l.text == "" || !blank(i-1) {
			continue
		}
		add := func(chapter bool, kind string, value int) {
			collected = append(collected, sectionHeading{
				headingLine: headingLine{start: l.start, title: l.text, chapter: chapter, key: kind + " " + strconv.Itoa(value)},
				kind:        kind, value: value,
			})
		}
		if m := staveHeading.FindStringSubmatch(l.text); m != nil && blank(i+1) {
			if n, ok := numeralValue(m[1]); ok {
				add(true, "stave", n)
			}
			continue
		}
		if m := actHeading.FindStringSubmatch(l.text); m != nil && blank(i+1) {
			if n, ok := numeralValue(m[1]); ok {
				add(false, "act", n)
			}
			continue
		}
		if m := sceneHeading.FindStringSubmatch(l.text); m != nil && blank(i+1) {
			if n, ok := numeralValue(m[1]); ok {
				add(true, "scene", n)
			}
			continue
		}
		if m := ordinalBook.FindStringSubmatch(l.text); m != nil && blank(i+1) {
			if n, ok := numeralValue(m[1]); ok {
				add(true, "book", n)
			}
			continue
		}
		if bareNumeral.MatchString(l.text) {
			value, ok := numeralValue(l.text)
			title := l.text
			switch {
			case blank(i + 1):
			case len(all[i+1].text) <= maxNumeralTitle && blank(i+2):
				title += " " + all[i+1].text
			default:
				ok = false
			}
			if ok {
				collected = append(collected, sectionHeading{
					headingLine: headingLine{start: l.start, title: title, chapter: true, key: "numeral " + strconv.Itoa(value)},
					kind:        "numeral", value: value,
				})
			}
		}
	}
	// A contents list with a blank line between entries would pass the line
	// rules above. When the whole list repeats exactly, keep the second copy.
	if n := len(collected); n >= 4 && n%2 == 0 {
		half := n / 2
		same := true
		for i := 0; i < half && same; i++ {
			same = collected[i].key == collected[i+half].key
		}
		if same {
			collected = collected[half:]
			d.Body.Start = collected[0].start
		}
	}
	// A bare numeral is a heading only when the whole set is one increasing
	// 1..N sequence: two or more sections, in order, none skipped.
	var numerals []int
	for _, s := range collected {
		if s.kind == "numeral" {
			numerals = append(numerals, s.value)
		}
	}
	sequence := len(numerals) >= 2
	for i, value := range numerals {
		if value != i+1 {
			sequence = false
			break
		}
	}
	var found []sectionHeading
	for _, s := range collected {
		if s.kind == "numeral" && !sequence {
			continue
		}
		found = append(found, s)
	}
	// The styles must run in order. A partially matched contents list leaves a
	// duplicate or a jump, so the last chapter may hide an unparsed tail and a
	// limit through it is not trusted.
	uncertain := !sectionsInOrder(found)
	out := make([]headingLine, len(found))
	for i := range found {
		out[i] = found[i].headingLine
	}
	return out, uncertain
}

// sectionsInOrder reports whether the stave, act, scene and book headings each
// run 1, 2, 3... (scenes restart inside every act). Bare numerals are checked
// separately, as one sequence, in sectionHeadings.
func sectionsInOrder(found []sectionHeading) bool {
	act, scene, stave, book := 0, 0, 0, 0
	for _, s := range found {
		switch s.kind {
		case "stave":
			if s.value != stave+1 {
				return false
			}
			stave = s.value
		case "act":
			if s.value != act+1 {
				return false
			}
			act, scene = s.value, 0
		case "scene":
			if s.value != scene+1 {
				return false
			}
			scene = s.value
		case "book":
			if s.value != book+1 {
				return false
			}
			book = s.value
		}
	}
	return true
}

// numberWords reads the word numerals and ordinals the heading patterns allow.
var numberWords = map[string]int{
	"one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6,
	"seven": 7, "eight": 8, "nine": 9, "ten": 10, "eleven": 11, "twelve": 12,
	"first": 1, "second": 2, "third": 3, "fourth": 4, "fifth": 5, "sixth": 6,
	"seventh": 7, "eighth": 8, "ninth": 9, "tenth": 10, "eleventh": 11, "twelfth": 12,
}

// numeralValue reads a numeral as a positive number: Arabic digits, a number
// word, or a Roman numeral (right to left, subtracting a smaller symbol before
// a larger one).
func numeralValue(text string) (int, bool) {
	s := strings.TrimSuffix(text, ".")
	if n, err := strconv.Atoi(s); err == nil {
		return n, n > 0
	}
	if n, ok := numberWords[strings.ToLower(s)]; ok {
		return n, true
	}
	values := map[byte]int{'I': 1, 'V': 5, 'X': 10, 'L': 50, 'C': 100, 'D': 500, 'M': 1000}
	upper := strings.ToUpper(s)
	total, previous := 0, 0
	for i := len(upper) - 1; i >= 0; i-- {
		v, ok := values[upper[i]]
		if !ok {
			return 0, false
		}
		if v < previous {
			total -= v
		} else {
			total += v
			previous = v
		}
	}
	return total, total > 0
}
