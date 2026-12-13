package epub

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
)

// headingPattern mirrors ingest's chapter heading pattern
// (internal/ingest/headings.go). Keep the two in sync: synthesized
// heading lines rely on ingest recognizing exactly these.
var headingPattern = regexp.MustCompile(`(?i)^(chapter|part|volume|book)[ \t]+([0-9]+|[ivxlcdm]+|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve)\b(?:[.:—–-].*|[ \t]+[-–—].*)?$`)

// Extraction rules for one spine document (deterministic):
//
//   - script, style, svg and head subtrees are dropped (the first
//     <title> text is still captured as the document title). Image
//     alt text and SVG text never contribute.
//   - Block elements (p, div, section, li, headings, blockquote,
//     pre, table rows, ...) become paragraphs joined by a blank
//     line. Inline markup is transparent. <br> is a single line
//     break inside a paragraph; table cells are space-separated;
//     <pre> content is preserved verbatim. All other whitespace
//     runs collapse to one space.
//   - Resource-loading attributes (src/href/poster/srcset/
//     imagesrcset/formaction/action/data/codebase/srcdoc and the
//     like, compared case-insensitively), meta refresh targets, and
//     CSS url()/@import references anywhere (style elements, style
//     attributes, and any other attribute value, e.g. SVG fill)
//     must not be external; <a href> hyperlinks are inert text and
//     are not checked.
//   - application/xhtml+xml must be well-formed XML (entities are
//     the predefined ones, numeric references, or the fixed HTML
//     entity table below; DTD-defined entities are never expanded,
//     so entity-expansion inputs fail as undefined entities).
//     text/html documents are tokenized leniently but use the same
//     fixed entity table single-pass; an entity reference outside
//     the table fails closed as malformed.
type extracted struct {
	blocks            []string
	headingText       string
	firstHeadingBlock int
	docTitle          string
}

func (e extracted) bodyBlocks() []string {
	out := make([]string, 0, len(e.blocks))
	for i, b := range e.blocks {
		if i == e.firstHeadingBlock {
			continue
		}
		out = append(out, b)
	}
	return out
}

var dropElements = map[string]bool{
	"script": true, "style": true, "svg": true, "head": true,
}

var blockElements = map[string]bool{
	"p": true, "div": true, "section": true, "article": true,
	"aside": true, "header": true, "footer": true, "main": true,
	"nav": true, "figure": true, "figcaption": true,
	"blockquote": true, "address": true, "li": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"pre": true, "hr": true, "table": true, "tr": true,
	"fieldset": true, "form": true, "dl": true, "dt": true, "dd": true,
	"caption": true, "summary": true, "details": true,
}

var resourceAttributes = map[string][]string{
	"img":    {"src", "srcset", "imagesrcset"},
	"script": {"src"},
	"iframe": {"src", "srcdoc"},
	"embed":  {"src", "codebase"},
	"source": {"src", "srcset"},
	"track":  {"src"},
	"input":  {"src", "formaction"},
	"button": {"formaction"},
	"form":   {"action"},
	"link":   {"href", "imagesrcset"},
	"video":  {"src", "poster"},
	"audio":  {"src"},
	"object": {"data", "codebase"},
	"body":   {"background"},
	"table":  {"background"},
	"td":     {"background"},
	"th":     {"background"},
	"image":  {"href"},
	"use":    {"href"},
}

// genericResourceAttributes are checked on any element, in addition
// to the element-specific sets above.
var genericResourceAttributes = map[string]bool{
	"srcset": true, "imagesrcset": true, "formaction": true, "codebase": true, "srcdoc": true,
}

func isHeading(local string) bool {
	return len(local) == 2 && local[0] == 'h' && local[1] >= '1' && local[1] <= '6'
}

type xmlElement struct {
	local   string
	dropped bool
	block   bool
}

// maxNestingDepth bounds element nesting in every XML document read
// (container, OPF, spine documents). Real packages nest a few dozen
// levels; the cap keeps adversarial deep nesting linear-time.
const maxNestingDepth = 512

type xhtmlParser struct {
	dec               *xml.Decoder
	strict            bool
	stack             []xmlElement
	cur               strings.Builder
	curPre            bool
	preDepth          int
	scriptDepth       int
	styleDepth        int
	svgDepth          int
	blocks            []string
	headingText       string
	firstHeadingBlock int
	capturingTitle    bool
	titleSeen         bool
	titleBuf          strings.Builder
	docTitle          string
}

func (p *xhtmlParser) bump(local string, delta int) {
	switch local {
	case "script":
		p.scriptDepth += delta
	case "style":
		p.styleDepth += delta
	case "svg":
		p.svgDepth += delta
	}
}

func (p *xhtmlParser) flushBlock() (string, bool) {
	raw := p.cur.String()
	p.cur.Reset()
	pre := p.curPre
	p.curPre = false
	var text string
	if pre {
		text = strings.Trim(raw, "\r\n")
		if strings.TrimSpace(text) == "" {
			return "", false
		}
	} else {
		text = collapseBlock(raw)
		if text == "" {
			return "", false
		}
	}
	p.blocks = append(p.blocks, text)
	return text, true
}

func (p *xhtmlParser) parentDropped() bool {
	return len(p.stack) > 0 && p.stack[len(p.stack)-1].dropped
}

func extractXHTML(data []byte, strict bool) (extracted, error) {
	p := &xhtmlParser{
		dec:               newXMLDecoder(bytes.NewReader(data), strict),
		strict:            strict,
		firstHeadingBlock: -1,
	}
	for {
		tok, err := p.dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return extracted{}, xmlErr(err, "spine document")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if err := p.startElement(t); err != nil {
				return extracted{}, err
			}
		case xml.CharData:
			if err := p.charData(string(t)); err != nil {
				return extracted{}, err
			}
		case xml.EndElement:
			p.endElement(strings.ToLower(t.Name.Local))
		}
	}
	p.flushBlock()
	return extracted{
		blocks:            p.blocks,
		headingText:       collapseLine(p.headingText),
		firstHeadingBlock: p.firstHeadingBlock,
		docTitle:          collapseLine(p.docTitle),
	}, nil
}

func (p *xhtmlParser) startElement(t xml.StartElement) error {
	local := strings.ToLower(t.Name.Local)
	if p.scriptDepth == 0 && p.styleDepth == 0 {
		// Unknown-entity checks do not fire inside dropped subtrees.
		checkEntities := !p.parentDropped() && !dropElements[local]
		if err := checkResourceAttrs(local, t.Attr, p.strict, 0, checkEntities); err != nil {
			return err
		}
	}
	if len(p.stack) >= maxNestingDepth {
		return fmt.Errorf("%w: spine document nested deeper than %d elements", ErrMalformed, maxNestingDepth)
	}
	dropped := p.parentDropped() || dropElements[local]
	titleStart := local == "title" && !p.titleSeen && !p.capturingTitle &&
		p.svgDepth == 0 && p.scriptDepth == 0 && p.styleDepth == 0
	elem := xmlElement{local: local, dropped: dropped, block: blockElements[local]}
	p.stack = append(p.stack, elem)
	p.bump(local, 1)
	if titleStart {
		p.capturingTitle = true
		p.titleSeen = true
		p.titleBuf.Reset()
	}
	if dropped || p.capturingTitle && local != "title" {
		return nil
	}
	switch {
	case local == "br":
		p.cur.WriteByte('\n')
	case local == "td" || local == "th":
		p.cur.WriteByte(' ')
	case elem.block && p.preDepth == 0:
		p.flushBlock()
		if local == "pre" {
			p.curPre = true
			p.preDepth++
		}
	case local == "pre" && p.preDepth > 0:
		// Nested pre inside pre: treated as literal content.
	}
	return nil
}

func (p *xhtmlParser) charData(s string) error {
	// Unknown-entity checks apply only to text that is kept (or to
	// the captured title): content inside dropped subtrees
	// (script/style/svg/head) is discarded and never rejects.
	if p.capturingTitle {
		if !p.strict {
			if err := checkUnknownEntities(s); err != nil {
				return err
			}
		}
		p.titleBuf.WriteString(s)
		return nil
	}
	if p.styleDepth > 0 {
		return checkStyleText(s)
	}
	if len(p.stack) == 0 || p.stack[len(p.stack)-1].dropped {
		return nil
	}
	if !p.strict {
		if err := checkUnknownEntities(s); err != nil {
			return err
		}
	}
	p.cur.WriteString(s)
	return nil
}

func (p *xhtmlParser) endElement(local string) {
	// Pop through the matching open element (strict tokens nest
	// correctly; lenient tokens auto-close in order, tolerated here).
	idx := -1
	for i := len(p.stack) - 1; i >= 0; i-- {
		if p.stack[i].local == local {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	elem := p.stack[idx]
	for _, popped := range p.stack[idx:] {
		p.bump(popped.local, -1)
	}
	p.stack = p.stack[:idx]

	if p.capturingTitle && local == "title" {
		p.docTitle = p.titleBuf.String()
		p.capturingTitle = false
		return
	}
	if elem.local == "pre" && !elem.dropped && p.preDepth > 0 {
		p.preDepth--
	}
	if elem.dropped || !elem.block {
		return
	}
	if p.preDepth > 0 && elem.local != "pre" {
		return // block boundary inside <pre> is literal content
	}
	text, ok := p.flushBlock()
	if ok && isHeading(elem.local) && p.headingText == "" {
		p.headingText = text
		p.firstHeadingBlock = len(p.blocks) - 1
	}
}

// collapseBlock collapses whitespace runs to one space, preserving a
// single newline for runs that contain one (from <br>).
func collapseBlock(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	pendingSpace, pendingNewline := false, false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if r == '\n' || r == '\r' {
				pendingNewline = true
				pendingSpace = false
			} else if !pendingNewline {
				pendingSpace = true
			}
			continue
		}
		if b.Len() > 0 {
			if pendingNewline {
				b.WriteByte('\n')
			} else if pendingSpace {
				b.WriteByte(' ')
			}
		}
		pendingSpace, pendingNewline = false, false
		b.WriteRune(r)
	}
	return b.String()
}

func checkResourceAttrs(local string, attrs []xml.Attr, strict bool, depth int, checkEntities bool) error {
	wanted := resourceAttributes[local]
	isRefresh := false
	var refreshContent string
	for _, a := range attrs {
		name := a.Name.Local
		if checkEntities && !strict {
			if err := checkUnknownEntities(a.Value); err != nil {
				return err
			}
		}
		if local == "base" && strings.EqualFold(name, "href") {
			// Any <base href> repoints resolution of every
			// relative reference in the document: reject outright.
			return fmt.Errorf("%w: <base href> redefines reference resolution", ErrExternal)
		}
		if strings.EqualFold(name, "ping") {
			for _, token := range strings.Fields(a.Value) {
				if isExternalRef(token) {
					return fmt.Errorf("%w: ping attribute references an external resource", ErrExternal)
				}
			}
		}
		lname := strings.ToLower(name)
		if local == "meta" && strings.EqualFold(name, "http-equiv") &&
			strings.EqualFold(strings.TrimSpace(a.Value), "refresh") {
			isRefresh = true
		}
		if strings.EqualFold(name, "content") && local == "meta" {
			refreshContent = a.Value
		}
		// url() is scanned in every attribute value (style
		// attributes, SVG presentation attributes such as fill,
		// and the rest), except inert <a href> and srcdoc, whose
		// HTML fragment is scanned recursively instead.
		if !(local == "a" && strings.EqualFold(name, "href")) && !strings.EqualFold(name, "srcdoc") {
			if err := checkCSSURLs(a.Value); err != nil {
				return err
			}
		}
		if strings.EqualFold(name, "style") {
			if err := checkStyleText(a.Value); err != nil {
				return err
			}
		}
		isResource := genericResourceAttributes[lname]
		for _, w := range wanted {
			if strings.EqualFold(name, w) {
				isResource = true
				break
			}
		}
		if !isResource {
			continue
		}
		switch lname {
		case "srcset", "imagesrcset":
			if err := checkSrcset(a.Value); err != nil {
				return err
			}
		case "srcdoc":
			if err := checkSrcdoc(a.Value, depth); err != nil {
				return err
			}
		default:
			if isExternalRef(a.Value) {
				return fmt.Errorf("%w: <%s %s> references an external resource", ErrExternal, local, lname)
			}
		}
	}
	if local == "meta" && isRefresh {
		if target, ok := parseMetaRefresh(refreshContent); ok && isExternalRef(target) {
			return fmt.Errorf("%w: <meta refresh> references an external resource", ErrExternal)
		}
	}
	return nil
}

// maxSrcdocDepth bounds srcdoc recursion. Deeper nesting, and any
// tokenization error inside a fragment, fail closed: a fragment we
// cannot fully scan must not hide external references.
const maxSrcdocDepth = 4

// checkSrcdoc scans an iframe srcdoc HTML fragment for nested
// resource references.
func checkSrcdoc(fragment string, depth int) error {
	if depth >= maxSrcdocDepth {
		return fmt.Errorf("%w: srcdoc nested deeper than %d levels", ErrMalformed, maxSrcdocDepth)
	}
	dec := newXMLDecoder(strings.NewReader(fragment), false)
	styleDepth := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: srcdoc fragment: %v", ErrMalformed, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			if local == "style" {
				styleDepth++
			}
			if err := checkResourceAttrs(local, t.Attr, false, depth+1, true); err != nil {
				return err
			}
		case xml.CharData:
			if styleDepth > 0 {
				if err := checkStyleText(string(t)); err != nil {
					return err
				}
			}
		case xml.EndElement:
			if strings.ToLower(t.Name.Local) == "style" && styleDepth > 0 {
				styleDepth--
			}
		}
	}
}

func checkSrcset(v string) error {
	for _, candidate := range strings.Split(v, ",") {
		fields := strings.Fields(candidate)
		if len(fields) > 0 && isExternalRef(fields[0]) {
			return fmt.Errorf("%w: srcset candidate %q is external", ErrExternal, fields[0])
		}
	}
	return nil
}

func parseMetaRefresh(content string) (string, bool) {
	for from := 0; ; {
		j := indexFoldASCII(content, "url", from)
		if j < 0 {
			return "", false
		}
		k := j + len("url")
		for k < len(content) && (content[k] == ' ' || content[k] == '\t') {
			k++
		}
		if k >= len(content) || content[k] != '=' {
			from = j + len("url")
			continue
		}
		rest := strings.TrimSpace(content[k+1:])
		if rest == "" {
			return "", false
		}
		if rest[0] == '"' || rest[0] == '\'' {
			if end := strings.IndexByte(rest[1:], rest[0]); end >= 0 {
				return rest[1 : 1+end], true
			}
			return strings.Trim(rest, "\"'"), true
		}
		if end := strings.Index(rest, ";"); end >= 0 {
			rest = strings.TrimSpace(rest[:end])
		}
		return rest, true
	}
}

// checkUnknownEntities rejects named character references that the
// fixed table did not expand. In lenient tokenization they survive
// literally in the text; references the table contains can only
// survive via double-escaping (&amp;nbsp;) and stay literal text.
func checkUnknownEntities(s string) error {
	for i := 0; i < len(s); {
		j := strings.IndexByte(s[i:], '&')
		if j < 0 {
			return nil
		}
		s = s[i+j:]
		i = 0
		k := 1
		for k < len(s) && isEntityNameByte(s[k]) {
			k++
		}
		if k > 1 && k < len(s) && s[k] == ';' {
			name := s[1:k]
			if _, ok := htmlEntities[name]; !ok {
				return fmt.Errorf("%w: unknown entity &%s;", ErrMalformed, name)
			}
			i = k + 1
		} else {
			i = 1
		}
	}
	return nil
}

func isEntityNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// stripCSSComments removes /* ... */ comments, replacing each with a
// single space so adjacent tokens cannot fuse. Quoted strings are
// honored: a /* inside a string is literal text, never a comment
// opener hiding later references; backslash escapes inside strings
// keep an escaped quote from ending the string. Byte-wise scanning
// is safe on UTF-8: multibyte sequences never contain ASCII bytes.
func stripCSSComments(s string) string {
	if !strings.Contains(s, "/*") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	var quote byte
	for i := 0; i < len(s); {
		c := s[i]
		if quote != 0 {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(s) {
				b.WriteByte(s[i+1])
				i += 2
				continue
			}
			if c == quote || c == '\n' {
				quote = 0
			}
			i++
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			b.WriteByte(c)
			i++
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			b.WriteByte(' ')
			if end < 0 {
				break
			}
			i += 2 + end + 2
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

func isHexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func hexValue(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	default:
		return int(c-'A') + 10
	}
}

// unescapeCSS expands CSS backslash escapes: a hex escape (1-6
// digits plus one optional whitespace terminator) becomes its
// character, an escaped newline vanishes, and any other escaped
// character stands for itself. Applied to URL targets before
// scheme classification so https\:// and h\74tps cannot smuggle
// an external reference past the checker.
func unescapeCSS(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c != '\\' {
			b.WriteByte(c)
			i++
			continue
		}
		if i+1 >= len(s) {
			b.WriteRune('\ufffd')
			break
		}
		n := s[i+1]
		switch {
		case n == '\n':
			i += 2
		case n == '\r':
			i += 2
			if i < len(s) && s[i] == '\n' {
				i++
			}
		case isHexDigit(n):
			j, val, digits := i+1, 0, 0
			for j < len(s) && digits < 6 && isHexDigit(s[j]) {
				val = val*16 + hexValue(s[j])
				j++
				digits++
			}
			if j < len(s) {
				switch s[j] {
				case ' ', '\t', '\n', '\f':
					j++
				case '\r':
					j++
					if j < len(s) && s[j] == '\n' {
						j++
					}
				}
			}
			if val == 0 || val > 0x10FFFF || (val >= 0xD800 && val <= 0xDFFF) {
				b.WriteRune('\ufffd')
			} else {
				b.WriteRune(rune(val))
			}
			i = j
		default:
			b.WriteByte(n)
			i += 2
		}
	}
	return b.String()
}

// indexFoldASCII finds needle (lowercase ASCII) in s under ASCII
// case folding. Returned offsets index s itself: folding is
// bytewise ASCII-only, never a Unicode lowercase whose byte length
// can differ from the original (U+0130 expands, U+212A shrinks).
func indexFoldASCII(s, needle string, from int) int {
	if from > len(s)-len(needle) {
		return -1
	}
	for i := from; i+len(needle) <= len(s); i++ {
		match := true
		for j := 0; j < len(needle); j++ {
			c := s[i+j]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != needle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

// scanCSSURLs checks every url(...) in an already comment-stripped
// string. Extraction reads the same string that was searched, so
// offsets are always byte-accurate.
func scanCSSURLs(s string) error {
	for pos := 0; ; {
		j := indexFoldASCII(s, "url", pos)
		if j < 0 {
			return nil
		}
		k := j + len("url")
		for k < len(s) && (s[k] == ' ' || s[k] == '\t' || s[k] == '\r' || s[k] == '\n') {
			k++
		}
		if k >= len(s) || s[k] != '(' {
			pos = j + len("url")
			continue
		}
		end := -1
		for m := k + 1; m < len(s); m++ {
			if s[m] == '\\' {
				m++
				continue
			}
			if s[m] == ')' {
				end = m
				break
			}
		}
		if end < 0 {
			return nil
		}
		target := unescapeCSS(strings.Trim(s[k+1:end], " \t\r\n\"'"))
		if isExternalRef(target) {
			return fmt.Errorf("%w: CSS url() references an external resource", ErrExternal)
		}
		pos = end + 1
	}
}

func checkCSSURLs(s string) error { return scanCSSURLs(stripCSSComments(s)) }

func checkStyleText(s string) error {
	stripped := stripCSSComments(s)
	if err := scanCSSURLs(stripped); err != nil {
		return err
	}
	for pos := 0; ; {
		j := indexFoldASCII(stripped, "@import", pos)
		if j < 0 {
			return nil
		}
		rest := stripped[j+len("@import"):]
		pos = j + len("@import")
		rest = strings.TrimLeft(rest, " \t\r\n")
		if rest == "" {
			return nil
		}
		if indexFoldASCII(rest, "url", 0) == 0 {
			continue // url() form already scanned above
		}
		var target string
		if rest[0] == '"' || rest[0] == '\'' {
			end := -1
			for m := 1; m < len(rest); m++ {
				if rest[m] == '\\' {
					m++
					continue
				}
				if rest[m] == rest[0] {
					end = m
					break
				}
			}
			if end < 0 {
				return nil
			}
			target = unescapeCSS(rest[1:end])
		} else {
			end := strings.IndexAny(rest, " \t\r\n;")
			if end < 0 {
				target = rest
			} else {
				target = rest[:end]
			}
			target = unescapeCSS(target)
		}
		if isExternalRef(target) {
			return fmt.Errorf("%w: stylesheet @import references an external resource", ErrExternal)
		}
	}
}

var errDeclaredEncoding = errors.New("declared encoding is not UTF-8")

func newXMLDecoder(r io.Reader, strict bool) *xml.Decoder {
	d := xml.NewDecoder(r)
	d.Strict = strict
	d.Entity = htmlEntities
	d.CharsetReader = func(charset string, input io.Reader) (io.Reader, error) {
		n := strings.ReplaceAll(strings.ToLower(charset), "-", "")
		if n == "utf8" {
			return input, nil
		}
		return nil, errDeclaredEncoding
	}
	return d
}

func xmlErr(err error, what string) error {
	if errors.Is(err, errDeclaredEncoding) {
		return fmt.Errorf("%w: %s declares a non-UTF-8 encoding", ErrUnsupported, what)
	}
	return fmt.Errorf("%w: %s: %v", ErrMalformed, what, err)
}

// htmlEntities is the fixed entity table for strict XML parsing:
// HTML 4 Latin-1 plus common punctuation, symbols and Greek. Values
// are single runes chosen by this package; document-defined entities
// are never consulted, so no expansion beyond these constants is
// possible. Numeric character references always work.
var htmlEntities = buildHTMLEntities()

func buildHTMLEntities() map[string]string {
	latin1 := []string{
		"nbsp", "iexcl", "cent", "pound", "curren", "yen", "brvbar", "sect",
		"uml", "copy", "ordf", "laquo", "not", "shy", "reg", "macr",
		"deg", "plusmn", "sup2", "sup3", "acute", "micro", "para", "middot",
		"cedil", "sup1", "ordm", "raquo", "frac14", "frac12", "frac34", "iquest",
		"Agrave", "Aacute", "Acirc", "Atilde", "Auml", "Aring", "AElig",
		"Ccedil", "Egrave", "Eacute", "Ecirc", "Euml", "Igrave", "Iacute",
		"Icirc", "Iuml", "ETH", "Ntilde", "Ograve", "Oacute", "Ocirc",
		"Otilde", "Ouml", "times", "Oslash", "Ugrave", "Uacute", "Ucirc",
		"Uuml", "Yacute", "THORN", "szlig",
		"agrave", "aacute", "acirc", "atilde", "auml", "aring", "aelig",
		"ccedil", "egrave", "eacute", "ecirc", "euml", "igrave", "iacute",
		"icirc", "iuml", "eth", "ntilde", "ograve", "oacute", "ocirc",
		"otilde", "ouml", "divide", "oslash", "ugrave", "uacute", "ucirc",
		"uuml", "yacute", "thorn", "yuml",
	}
	m := make(map[string]string, len(latin1)+64)
	for i, name := range latin1 {
		m[name] = string(rune(0xA0 + i))
	}
	symbols := map[string]rune{
		"quot": '"', "amp": '&', "lt": '<', "gt": '>', "apos": '\'',
		"OElig": '\u0152', "oelig": '\u0153', "Scaron": '\u0160', "scaron": '\u0161',
		"Yuml": '\u0178', "fnof": '\u0192', "circ": '\u02C6', "tilde": '\u02DC',
		"ensp": '\u2002', "emsp": '\u2003', "thinsp": '\u2009', "zwnj": '\u200C',
		"zwj": '\u200D', "lrm": '\u200E', "rlm": '\u200F',
		"ndash": '\u2013', "mdash": '\u2014', "lsquo": '\u2018', "rsquo": '\u2019',
		"sbquo": '\u201A', "ldquo": '\u201C', "rdquo": '\u201D', "bdquo": '\u201E',
		"dagger": '\u2020', "Dagger": '\u2021', "bull": '\u2022', "hellip": '\u2026',
		"permil": '\u2030', "prime": '\u2032', "Prime": '\u2033',
		"lsaquo": '\u2039', "rsaquo": '\u203A', "oline": '\u203E', "frasl": '\u2044',
		"euro": '\u20AC', "image": '\u2111', "weierp": '\u2118', "real": '\u211C',
		"trade": '\u2122', "alefsym": '\u2135',
		"larr": '\u2190', "uarr": '\u2191', "rarr": '\u2192', "darr": '\u2193',
		"harr": '\u2194', "crarr": '\u21B5',
		"lArr": '\u21D0', "uArr": '\u21D1', "rArr": '\u21D2', "dArr": '\u21D3', "hArr": '\u21D4',
		"forall": '\u2200', "part": '\u2202', "exist": '\u2203', "empty": '\u2205',
		"nabla": '\u2207', "isin": '\u2208', "notin": '\u2209', "ni": '\u220B',
		"prod": '\u220F', "sum": '\u2211', "minus": '\u2212', "lowast": '\u2217',
		"radic": '\u221A', "prop": '\u221D', "infin": '\u221E', "ang": '\u2220',
		"and": '\u2227', "or": '\u2228', "cap": '\u2229', "cup": '\u222A',
		"int": '\u222B', "there4": '\u2234', "sim": '\u223C', "cong": '\u2245',
		"asymp": '\u2248', "ne": '\u2260', "equiv": '\u2261', "le": '\u2264', "ge": '\u2265',
		"sub": '\u2282', "sup": '\u2283', "nsub": '\u2284', "sube": '\u2286',
		"supe": '\u2287', "oplus": '\u2295', "otimes": '\u2297', "perp": '\u22A5',
		"sdot": '\u22C5', "lceil": '\u2308', "rceil": '\u2309', "lfloor": '\u230A',
		"rfloor": '\u230B', "lang": '\u27E8', "rang": '\u27E9', "loz": '\u25CA',
		"spades": '\u2660', "clubs": '\u2663', "hearts": '\u2665', "diams": '\u2666',
		"Alpha": '\u0391', "Beta": '\u0392', "Gamma": '\u0393', "Delta": '\u0394',
		"Epsilon": '\u0395', "Zeta": '\u0396', "Eta": '\u0397', "Theta": '\u0398',
		"Iota": '\u0399', "Kappa": '\u039A', "Lambda": '\u039B', "Mu": '\u039C',
		"Nu": '\u039D', "Xi": '\u039E', "Omicron": '\u039F', "Pi": '\u03A0',
		"Rho": '\u03A1', "Sigma": '\u03A3', "Tau": '\u03A4', "Upsilon": '\u03A5',
		"Phi": '\u03A6', "Chi": '\u03A7', "Psi": '\u03A8', "Omega": '\u03A9',
		"alpha": '\u03B1', "beta": '\u03B2', "gamma": '\u03B3', "delta": '\u03B4',
		"epsilon": '\u03B5', "zeta": '\u03B6', "eta": '\u03B7', "theta": '\u03B8',
		"iota": '\u03B9', "kappa": '\u03BA', "lambda": '\u03BB', "mu": '\u03BC',
		"nu": '\u03BD', "xi": '\u03BE', "omicron": '\u03BF', "pi": '\u03C0',
		"rho": '\u03C1', "sigmaf": '\u03C2', "sigma": '\u03C3', "tau": '\u03C4',
		"upsilon": '\u03C5', "phi": '\u03C6', "chi": '\u03C7', "psi": '\u03C8',
		"omega": '\u03C9', "thetasym": '\u03D1', "upsih": '\u03D2', "piv": '\u03D6',
	}
	for name, r := range symbols {
		m[name] = string(r)
	}
	return m
}
