package atlas

import (
	"strings"
	"testing"
)

func TestCleanSVGKeepsDrawing(t *testing.T) {
	in := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 320 200" width="320" height="200">
  <title>A bell by the river</title>
  <defs><linearGradient id="sky" x1="0" y1="0" x2="0" y2="1">
    <stop offset="0" stop-color="#dfe9f3"/><stop offset="1" stop-color="#8fb3c9"/>
  </linearGradient></defs>
  <rect x="0" y="0" width="320" height="200" fill="url(#sky)"/>
  <g transform="translate(40 30)" opacity="0.9">
    <circle cx="40" cy="40" r="18" fill="none" stroke="#334" stroke-width="2"/>
    <path d="M10 10 L40 70 L70 10 Z" fill="#b5651d"/>
    <text x="10" y="120" font-family="Literata" font-size="14" text-anchor="middle">The Heron</text>
  </g>
</svg>`
	out, err := CleanSVG(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<svg", `xmlns="http://www.w3.org/2000/svg"`, "<linearGradient", `fill="url(#sky)"`, "<text", "The Heron", "<title>A bell by the river</title>"} {
		if !strings.Contains(out, want) {
			t.Fatalf("cleaned SVG lost %q:\n%s", want, out)
		}
	}
}

func TestCleanSVGHostileBattery(t *testing.T) {
	cases := map[string]string{
		"script":                    `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script><rect width="10" height="10" fill="red"/></svg>`,
		"onload":                    `<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><rect width="10" height="10" onclick="alert(2)" fill="red"/></svg>`,
		"javascript-href":           `<svg xmlns="http://www.w3.org/2000/svg"><a href="javascript:alert(1)"><text>go</text></a></svg>`,
		"foreignObject-img-onerror": `<svg xmlns="http://www.w3.org/2000/svg"><foreignObject><img src="x" onerror="alert(1)"/></foreignObject><circle r="4"/></svg>`,
		"external-image":            `<svg xmlns="http://www.w3.org/2000/svg"><image href="https://evil.example/x.png" width="10" height="10"/></svg>`,
		"external-use":              `<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><use xlink:href="https://evil.example/sprite.svg#x"/></svg>`,
		"style-url":                 `<svg xmlns="http://www.w3.org/2000/svg"><style>@import url(https://evil.example/x.css);</style><rect style="fill:url(https://evil.example/x)" width="10" height="10"/></svg>`,
		"entity-bomb":               `<?xml version="1.0"?><!DOCTYPE svg [<!ENTITY lol "lol"><!ENTITY lol2 "&lol;&lol;&lol;&lol;">]><svg xmlns="http://www.w3.org/2000/svg"><text>&lol2;</text></svg>`,
		"nested-svg":                `<svg xmlns="http://www.w3.org/2000/svg"><svg><rect width="10" height="10"/></svg></svg>`,
		"external-paint":            `<svg xmlns="http://www.w3.org/2000/svg"><rect fill="url(https://evil.example/p.svg#g)" width="10" height="10"/></svg>`,
		"processing-instruction":    `<?xml-stylesheet href="https://evil.example/x.css"?><svg xmlns="http://www.w3.org/2000/svg"><rect width="10" height="10"/></svg>`,
		"duplicate-id":              `<svg xmlns="http://www.w3.org/2000/svg"><defs><linearGradient id="a"/><linearGradient id="a"/></defs></svg>`,
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := CleanSVG(in)
			if err != nil {
				if !strings.Contains(err.Error(), ErrUnsafeSVG.Error()) {
					t.Fatalf("error not marked unsafe: %v", err)
				}
				return
			}
			lower := strings.ToLower(out)
			for _, bad := range []string{"<script", "onload", "onerror", "onclick", "javascript:", "foreignobject", "<image", "<use", "xlink", "https://evil", "<style", "<!doctype", "<!entity"} {
				if strings.Contains(lower, bad) {
					t.Fatalf("hostile content %q survived:\n%s", bad, out)
				}
			}
			if _, err := CleanSVG(out); err != nil {
				t.Fatalf("clean output not idempotent: %v\n%s", err, out)
			}
		})
	}
}

func TestCleanSVGSizeCaps(t *testing.T) {
	// An oversized input is refused before parsing.
	big := `<svg xmlns="http://www.w3.org/2000/svg">` + strings.Repeat(" ", maxSVGInputBytes) + `</svg>`
	if _, err := CleanSVG(big); err == nil {
		t.Fatal("oversized input accepted")
	}
	// Too many elements.
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg">`)
	for i := 0; i < maxSVGElements+1; i++ {
		b.WriteString(`<rect width="1" height="1"/>`)
	}
	b.WriteString(`</svg>`)
	if _, err := CleanSVG(b.String()); err == nil {
		t.Fatal("element bomb accepted")
	}
	// Too deep.
	b.Reset()
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg">`)
	for i := 0; i < maxSVGDepth+1; i++ {
		b.WriteString(`<g>`)
	}
	b.WriteString(`</svg>`)
	if _, err := CleanSVG(b.String()); err == nil {
		t.Fatal("deep nesting accepted")
	}
}

func TestCleanSVGRejectsNonSVGRoot(t *testing.T) {
	for _, in := range []string{
		`<html xmlns="http://www.w3.org/1999/xhtml"><body>hi</body></html>`,
		`plain text`,
		``,
	} {
		if _, err := CleanSVG(in); err == nil {
			t.Fatalf("non-SVG %q accepted", in)
		}
	}
}
