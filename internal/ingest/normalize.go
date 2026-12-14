package ingest

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Text is the matching form of a source excerpt. Its offsets are local UTF-8
// bytes. Only whole normalization segments can become original quotations.
type Text struct {
	Value string
	// cuts[i] is the absolute original byte offset at normalized boundary i.
	// Interior bytes of a single emitted segment have no exact source boundary.
	// Editions are far below 2 GiB, and a Document keeps these for a whole book.
	cuts []int32
}

// Original maps a nonempty normalized match to absolute original coordinates.
// In particular, one dot within a folded ellipsis cannot be a verified quote.
func (t Text) Original(match Range) (Range, error) {
	if match.Start < 0 || match.Start >= match.End || match.End >= len(t.cuts) ||
		t.cuts[match.Start] < 0 || t.cuts[match.End] < 0 {
		return Range{}, ErrRange
	}
	return Range{int(t.cuts[match.Start]), int(t.cuts[match.End])}, nil
}

// Normalize applies the same rules to a candidate quotation as to a chapter.
func Normalize(text string) (Text, error) {
	if !utf8.ValidString(text) {
		return Text{}, ErrUTF8
	}
	return normalize(text, 0), nil
}

// Normalize returns the normalized text of r. The result is shared and must
// not be modified.
func (d *Document) Normalize(r Range) (Text, error) {
	if d.whole != nil {
		return d.whole.Normalize(r)
	}
	if t, ok := d.normalized.Load(r); ok {
		return t.(Text), nil
	}
	raw, err := d.Excerpt(r)
	if err != nil {
		return Text{}, err
	}
	t := normalize(raw, r.Start)
	d.normalized.Store(r, t)
	return t, nil
}

func normalize(raw string, base int) Text {
	var iter norm.Iter
	iter.InitString(norm.NFC, raw)
	var out strings.Builder
	out.Grow(len(raw))
	cuts := make([]int32, 1, len(raw)+1)
	space := false
	for !iter.Done() {
		start := iter.Pos()
		segment := string(iter.Next())
		// One source rune can emit multiple NFC segments (e.g. U+0F43).
		// Only mark a cut once the iterator has consumed source bytes.
		for iter.Pos() == start {
			segment += string(iter.Next())
		}
		first, width := utf8.DecodeRuneInString(segment)
		if width == len(segment) && unicode.IsSpace(first) {
			// Delay one separator until the next non-blank segment. Trailing and
			// leading whitespace never become part of a match.
			space = out.Len() != 0
			continue
		}
		if space {
			out.WriteByte(' ')
			cuts = append(cuts, int32(base+start))
			space = false
		}
		if out.Len() == 0 {
			cuts[0] = int32(base + start)
		}
		// Stream-safe NFC inserts a joiner between runs of combining
		// marks. The position before that joiner is not a source boundary:
		// normalizing the suffix alone would omit the inserted character.
		if strings.HasPrefix(segment, norm.GraphemeJoiner) && !strings.HasPrefix(raw[start:], norm.GraphemeJoiner) {
			cuts[len(cuts)-1] = -1
		}
		switch segment {
		case "‘", "’", "‚", "‛":
			segment = "'"
		case "“", "”", "„", "‟":
			segment = "\""
		case "‐", "‑", "‒", "–", "—", "―":
			segment = "-"
		case "…":
			segment = "..."
		}
		out.WriteString(segment)
		for len(cuts) < out.Len() {
			cuts = append(cuts, -1)
		}
		cuts = append(cuts, int32(base+iter.Pos()))
	}
	return Text{Value: out.String(), cuts: cuts}
}
