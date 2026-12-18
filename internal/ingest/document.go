// Package ingest indexes plain UTF-8 locally. All original ranges include
// their start byte and exclude their end byte, measured before any cleanup.
package ingest

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"iter"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
	"unsafe"
)

var (
	ErrUTF8    = errors.New("source is not valid UTF-8")
	ErrEmpty   = errors.New("no story text")
	ErrRange   = errors.New("invalid source range")
	ErrMarkers = errors.New("unpaired or repeated Gutenberg markers")
)

type Range struct{ Start, End int }
type Volume struct {
	Range
	Ordinal int
	Title   string
}
type Chapter struct {
	Range
	Ordinal, Volume int
	Title           string
	Uncertain       bool
}

type Document struct {
	EditionHash string
	Body        Range
	Volumes     []Volume
	Chapters    []Chapter
	source      string
	// contentsPrefix is the end of a proven table-of-contents prefix: a
	// CONTENTS label before it has already been consumed by the splitter and
	// is not a sign that later chapters may be missing.
	contentsPrefix int
	// normalized keeps each chapter's normalized text for this Document's
	// lifetime (one request or job), so checking many quotes reads a long book
	// once instead of once per quote.
	normalized sync.Map  // Range -> Text
	whole      *Document // Set on a Section, which shares its text.
}

// Clone returns a document with its own chapter and volume lists that shares
// the immutable text, so a kept document can be handed to many callers.
func (d *Document) Clone() *Document {
	return &Document{EditionHash: d.EditionHash, Body: d.Body, Volumes: slices.Clone(d.Volumes),
		Chapters: slices.Clone(d.Chapters), source: d.source, whole: d.whole}
}

// Section returns chapters from to to, counted from 1, as a document of their
// own. Its chapters are numbered from 1; byte ranges stay those of d. A quote
// checked against a section is therefore never compared with text outside it.
func (d *Document) Section(from, to int) (*Document, error) {
	if from < 1 || to < from || to > len(d.Chapters) {
		return nil, ErrRange
	}
	whole := d
	if d.whole != nil {
		whole = d.whole
	}
	s := &Document{EditionHash: d.EditionHash, Volumes: d.Volumes, source: d.source, whole: whole,
		Body: Range{Start: d.Chapters[from-1].Start, End: d.Chapters[to-1].End}, Chapters: slices.Clone(d.Chapters[from-1 : to])}
	for i := range s.Chapters {
		s.Chapters[i].Ordinal = i + 1
	}
	return s, nil
}

// Excerpt never returns publisher material outside the indexed body.
func (d *Document) Excerpt(r Range) (string, error) {
	if r.Start < d.Body.Start || r.End > d.Body.End || r.Start < 0 || r.Start >= r.End || r.End > len(d.source) ||
		!utf8.RuneStart(d.source[r.Start]) || (r.End < len(d.source) && !utf8.RuneStart(d.source[r.End])) {
		return "", ErrRange
	}
	return d.source[r.Start:r.End], nil
}

func Parse(source []byte) (*Document, error) { return Paste(string(source)) }

// ParseShared is Parse without copying a long text. The document keeps source
// itself, so the caller must never change it afterwards.
func ParseShared(source []byte) (*Document, error) {
	return Paste(unsafe.String(unsafe.SliceData(source), len(source)))
}

func Paste(source string) (*Document, error) {
	if !utf8.ValidString(source) {
		return nil, ErrUTF8
	}
	body, title, err := storyRange(source)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(source[body.Start:body.End]) == "" {
		return nil, ErrEmpty
	}
	d := &Document{EditionHash: fmt.Sprintf("%x", sha256.Sum256([]byte(source))), Body: body, source: source}
	d.segment(title)
	return d, nil
}

type line struct {
	start, next int
	text        string
}

// lines preserves byte offsets through mixed CR, LF and CRLF and does not
// impose a scanner's line-length limit. The next offset includes the newline.
func lines(source string, r Range) iter.Seq[line] {
	return func(yield func(line) bool) {
		for start := r.Start; start < r.End; {
			end := r.End
			if i := strings.IndexAny(source[start:r.End], "\r\n"); i >= 0 {
				end = start + i
			}
			next := end
			if next < r.End && source[next] == '\r' {
				next++
			}
			if next < r.End && source[next] == '\n' {
				next++
			}
			if !yield(line{start, next, source[start:end]}) {
				return
			}
			start = next
		}
	}
}

var marker = regexp.MustCompile(`(?i)^\*{3}\s*(START|END) OF (?:THE|THIS) PROJECT GUTENBERG (?:EBOOK|ETEXT)\b(.*?)\*{3}$`)

func storyRange(source string) (Range, string, error) {
	var title string
	body := Range{len(source) - len(strings.TrimPrefix(source, "\ufeff")), len(source)}
	opened, closed := false, false
	for line := range lines(source, body) {
		m := marker.FindStringSubmatch(strings.TrimSpace(line.text))
		if m == nil {
			continue
		}
		if strings.EqualFold(m[1], "start") {
			if opened {
				return Range{}, "", ErrMarkers
			}
			body.Start = line.next
			title = strings.TrimSpace(m[2])
			opened = true
		} else {
			if !opened || closed {
				return Range{}, "", ErrMarkers
			}
			body.End = line.start
			closed = true
		}
	}
	if opened != closed {
		return Range{}, "", ErrMarkers
	}
	return body, title, nil
}
