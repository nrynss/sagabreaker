package atlas

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// Illustration SVG cleaning. Model-written SVG is untrusted input: it can
// carry scripts, event handlers, external references or entity bombs, and
// the browser renders it. CleanSVG is an allowlist rewriter, not a filter:
// it parses the document and emits a fresh, canonical SVG containing only
// drawing elements and attributes that were validated one by one. Anything
// not on the allowlist is dropped (with its whole subtree); an explicitly
// hostile construct (a DOCTYPE/entity declaration, a non-xml processing
// instruction, an external url() paint, a nested <svg>, duplicate ids) is
// an error, so the caller drops the illustration entirely.
//
// The web layer renders the result through <img src="data:image/svg+xml;
// base64,…">, never innerHTML, as a second guard: an <img> SVG document
// cannot run scripts even if the cleaner missed one.
const (
	// MaxIllustrationSVGBytes caps one stored illustration.
	MaxIllustrationSVGBytes = 64 * 1024
	// maxSVGInputBytes caps the raw model output handed to the cleaner.
	maxSVGInputBytes = 256 * 1024
	// maxSVGElements and maxSVGAttrs bound document complexity.
	maxSVGElements = 512
	maxSVGAttrs    = 2048
	maxSVGDepth    = 32
)

// ErrUnsafeSVG marks a cleaned-away hostile document. Callers treat it
// like any other rejected illustration.
var ErrUnsafeSVG = errors.New("unsafe or invalid svg")

const svgNamespace = "http://www.w3.org/2000/svg"

var svgAllowedElements = map[string]bool{
	"svg": true, "g": true, "defs": true,
	"path": true, "rect": true, "circle": true, "ellipse": true,
	"line": true, "polyline": true, "polygon": true,
	"linearGradient": true, "stop": true,
	"text": true, "tspan": true, "title": true, "desc": true,
}

// svgTextElements may carry character data. Text anywhere else is
// discarded (a stray caption between shapes is not drawing).
var svgTextElements = map[string]bool{
	"text": true, "tspan": true, "title": true, "desc": true,
}

// svgAttrKinds maps each allowed attribute to the validator that must
// accept its value. Anything absent is dropped.
var svgAttrKinds = map[string]string{
	"id": "id", "viewBox": "viewbox", "preserveAspectRatio": "aspect",
	"width": "length", "height": "length",
	"x": "length", "y": "length", "x1": "length", "y1": "length",
	"x2": "length", "y2": "length", "cx": "length", "cy": "length",
	"r": "length", "rx": "length", "ry": "length",
	"d": "path", "points": "numbers",
	"fill": "paint", "stroke": "paint", "stop-color": "paint", "color": "paint",
	"transform": "transform",
	"opacity":   "opacity", "fill-opacity": "opacity", "stroke-opacity": "opacity", "stop-opacity": "opacity",
	"font-size": "length", "font-family": "fontfamily", "font-weight": "fontweight",
	"text-anchor": "anchor", "dominant-baseline": "baseline",
	"stroke-width": "length", "stroke-linecap": "linecap", "stroke-linejoin": "linejoin",
	"stroke-dasharray": "dasharray", "fill-rule": "fillrule", "clip-rule": "fillrule",
	"offset": "offset", "gradientUnits": "gradientunits",
}

var (
	svgIDRe     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
	svgHexRe    = regexp.MustCompile(`^#[0-9a-f]{3,8}$`)
	svgNamedRe  = regexp.MustCompile(`^[a-z]{3,30}$`)
	svgFnRe     = regexp.MustCompile(`^(rgb|rgba|hsl|hsla)\([0-9.,%+\-/\s]*\)$`)
	svgNumRe    = regexp.MustCompile(`^-?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][-+]?\d+)?$`)
	svgLenRe    = regexp.MustCompile(`^-?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][-+]?\d+)?(?:px|em|ex|rem|%|pt|pc|cm|mm|in)?$`)
	svgPathRe   = regexp.MustCompile(`^[MmZzLlHhVvCcSsQqTtAa0-9eE+.,\-\s]*$`)
	svgTransRe  = regexp.MustCompile(`^(?:(?:matrix|translate|scale|rotate|skewX|skewY)\([0-9eE+.,\-\s]*\)\s*)*$`)
	svgFamilyRe = regexp.MustCompile(`^[A-Za-z0-9 ,'"\-]{1,128}$`)
	svgDashRe   = regexp.MustCompile(`^[0-9.,\s]+$`)
)

type svgElement struct {
	name  xml.Name
	attrs []xml.Attr
	kids  []*svgElement
	text  strings.Builder
}

// CleanSVG parses raw SVG and returns a canonical, allowlisted document.
// It errors on hostile structure and on documents over the size,
// element, attribute or depth caps.
func CleanSVG(raw string) (string, error) {
	if len(raw) == 0 || len(raw) > maxSVGInputBytes {
		return "", fmt.Errorf("%w: size", ErrUnsafeSVG)
	}
	root, err := parseSVGTree(raw)
	if err != nil {
		return "", err
	}
	ids := map[string]bool{}
	if err := collectSVGIDs(root, ids); err != nil {
		return "", err
	}
	var b strings.Builder
	attrs := 0
	if err := renderSVG(&b, root, ids, 0, &attrs); err != nil {
		return "", err
	}
	out := b.String()
	if len(out) > MaxIllustrationSVGBytes {
		return "", fmt.Errorf("%w: output size", ErrUnsafeSVG)
	}
	return out, nil
}

func allowedSVGElement(name xml.Name) bool {
	if name.Space != "" && name.Space != svgNamespace {
		return false
	}
	return svgAllowedElements[name.Local]
}

func parseSVGTree(raw string) (*svgElement, error) {
	dec := xml.NewDecoder(strings.NewReader(raw))
	var root *svgElement
	var stack []*svgElement
	skip := 0
	elements := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: malformed xml", ErrUnsafeSVG)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if skip > 0 {
				skip++
				continue
			}
			if !allowedSVGElement(t.Name) {
				skip = 1
				continue
			}
			if t.Name.Local == "svg" && (root != nil || len(stack) > 0) {
				return nil, fmt.Errorf("%w: nested svg", ErrUnsafeSVG)
			}
			if len(stack)+1 > maxSVGDepth {
				return nil, fmt.Errorf("%w: depth", ErrUnsafeSVG)
			}
			elements++
			if elements > maxSVGElements {
				return nil, fmt.Errorf("%w: element count", ErrUnsafeSVG)
			}
			el := &svgElement{name: t.Name, attrs: t.Attr}
			if len(stack) == 0 {
				root = el
			} else {
				parent := stack[len(stack)-1]
				parent.kids = append(parent.kids, el)
			}
			stack = append(stack, el)
		case xml.EndElement:
			if skip > 0 {
				skip--
				continue
			}
			if len(stack) == 0 {
				return nil, fmt.Errorf("%w: unbalanced xml", ErrUnsafeSVG)
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if skip == 0 && len(stack) > 0 {
				stack[len(stack)-1].text.Write(t)
			}
		case xml.Directive:
			// DOCTYPE and friends: entity declarations live here.
			return nil, fmt.Errorf("%w: directive", ErrUnsafeSVG)
		case xml.ProcInst:
			if t.Target != "xml" {
				return nil, fmt.Errorf("%w: processing instruction", ErrUnsafeSVG)
			}
		case xml.Comment:
			// Dropped.
		}
	}
	if root == nil || root.name.Local != "svg" || len(stack) != 0 {
		return nil, fmt.Errorf("%w: missing svg root", ErrUnsafeSVG)
	}
	return root, nil
}

func collectSVGIDs(el *svgElement, ids map[string]bool) error {
	for _, a := range el.attrs {
		if a.Name.Space != "" || a.Name.Local != "id" {
			continue
		}
		v := strings.TrimSpace(a.Value)
		if !svgIDRe.MatchString(v) {
			return fmt.Errorf("%w: id", ErrUnsafeSVG)
		}
		if ids[v] {
			return fmt.Errorf("%w: duplicate id", ErrUnsafeSVG)
		}
		ids[v] = true
	}
	for _, kid := range el.kids {
		if err := collectSVGIDs(kid, ids); err != nil {
			return err
		}
	}
	return nil
}

func renderSVG(b *strings.Builder, el *svgElement, ids map[string]bool, depth int, attrs *int) error {
	if depth > maxSVGDepth {
		return fmt.Errorf("%w: depth", ErrUnsafeSVG)
	}
	b.WriteByte('<')
	b.WriteString(el.name.Local)
	if depth == 0 {
		b.WriteString(` xmlns="` + svgNamespace + `"`)
	}
	for _, a := range el.attrs {
		if a.Name.Space != "" {
			continue // xlink:/xmlns: prefixes and foreign namespaces.
		}
		kind, ok := svgAttrKinds[a.Name.Local]
		if !ok {
			continue // includes style, class, href and every on* handler.
		}
		value, keep, err := sanitizeSVGAttr(kind, a.Value, ids)
		if err != nil {
			return err
		}
		if !keep {
			continue
		}
		(*attrs)++
		if *attrs > maxSVGAttrs {
			return fmt.Errorf("%w: attribute count", ErrUnsafeSVG)
		}
		b.WriteByte(' ')
		b.WriteString(a.Name.Local)
		b.WriteString(`="`)
		b.WriteString(xmlEscapeAttr(value))
		b.WriteByte('"')
	}
	if len(el.kids) == 0 && strings.TrimSpace(el.text.String()) == "" {
		b.WriteString("/>")
		return nil
	}
	b.WriteByte('>')
	if svgTextElements[el.name.Local] {
		b.WriteString(xmlEscapeText(el.text.String()))
	}
	for _, kid := range el.kids {
		if err := renderSVG(b, kid, ids, depth+1, attrs); err != nil {
			return err
		}
	}
	b.WriteString("</")
	b.WriteString(el.name.Local)
	b.WriteByte('>')
	return nil
}

func sanitizeSVGAttr(kind, raw string, ids map[string]bool) (string, bool, error) {
	v := cleanXMLChars(strings.TrimSpace(raw))
	if v == "" || len(v) > 4096 {
		return "", false, nil
	}
	switch kind {
	case "id":
		return v, svgIDRe.MatchString(v), nil
	case "viewbox":
		parts := strings.Fields(strings.ReplaceAll(v, ",", " "))
		if len(parts) != 4 {
			return "", false, nil
		}
		for _, p := range parts {
			if !svgNumRe.MatchString(p) {
				return "", false, nil
			}
		}
		return strings.Join(parts, " "), true, nil
	case "length":
		return v, svgLenRe.MatchString(v), nil
	case "numbers":
		for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ' ' || r == ',' }) {
			if !svgNumRe.MatchString(f) {
				return "", false, nil
			}
		}
		return v, true, nil
	case "path":
		if !svgPathRe.MatchString(v) {
			return "", false, nil
		}
		return v, true, nil
	case "paint":
		if !validSVGPaint(v, ids) {
			return "", false, fmt.Errorf("%w: paint reference", ErrUnsafeSVG)
		}
		return v, true, nil
	case "transform":
		if !svgTransRe.MatchString(v) {
			return "", false, nil
		}
		return v, true, nil
	case "opacity":
		f, err := strconv.ParseFloat(strings.TrimSuffix(v, "%"), 64)
		if err != nil || f < 0 || f > 1 {
			return "", false, nil
		}
		return v, true, nil
	case "fontfamily":
		return v, svgFamilyRe.MatchString(v), nil
	case "fontweight":
		if v == "normal" || v == "bold" || v == "bolder" || v == "lighter" {
			return v, true, nil
		}
		n, err := strconv.Atoi(v)
		return v, err == nil && n >= 100 && n <= 900, nil
	case "anchor":
		return v, v == "start" || v == "middle" || v == "end", nil
	case "baseline":
		switch v {
		case "auto", "middle", "central", "hanging", "text-top", "text-bottom", "alphabetic", "ideographic":
			return v, true, nil
		}
		return "", false, nil
	case "linecap":
		return v, v == "butt" || v == "round" || v == "square", nil
	case "linejoin":
		return v, v == "miter" || v == "round" || v == "bevel", nil
	case "dasharray":
		return v, svgDashRe.MatchString(v), nil
	case "fillrule":
		return v, v == "nonzero" || v == "evenodd", nil
	case "offset":
		f, err := strconv.ParseFloat(strings.TrimSuffix(v, "%"), 64)
		return v, err == nil && f >= 0 && f <= 100, nil
	case "gradientunits":
		return v, v == "userSpaceOnUse" || v == "objectBoundingBox", nil
	case "aspect":
		for _, r := range v {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == ' ' || r >= '0' && r <= '9') {
				return "", false, nil
			}
		}
		return v, true, nil
	}
	return "", false, nil
}

func validSVGPaint(v string, ids map[string]bool) bool {
	low := strings.ToLower(v)
	if strings.HasPrefix(low, "url(") {
		end := strings.Index(v, ")")
		if end < 0 {
			return false
		}
		ref := strings.TrimSpace(v[4:end])
		if !strings.HasPrefix(ref, "#") || !ids[ref[1:]] {
			return false
		}
		rest := strings.TrimSpace(v[end+1:])
		return rest == "" || validSVGPaintColor(rest)
	}
	return validSVGPaintColor(v)
}

func validSVGPaintColor(v string) bool {
	low := strings.ToLower(strings.TrimSpace(v))
	switch low {
	case "none", "currentcolor", "transparent", "inherit":
		return true
	}
	return svgHexRe.MatchString(low) || svgNamedRe.MatchString(low) || svgFnRe.MatchString(low)
}

// cleanXMLChars removes bytes XML 1.0 cannot carry, keeping tab,
// newline and carriage return.
func cleanXMLChars(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\t' || r == '\n' || r == '\r' || r >= 0x20 {
			if r == 0xFFFE || r == 0xFFFF {
				continue
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

func xmlEscapeAttr(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "\t", "&#9;", "\n", "&#10;", "\r", "&#13;")
	return r.Replace(cleanXMLChars(s))
}

func xmlEscapeText(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(cleanXMLChars(s))
}
