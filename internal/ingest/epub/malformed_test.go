package epub_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/ingest/epub"
)

func simpleBookBytes(t *testing.T) []byte {
	t.Helper()
	return bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml",
			doc: xhtmlDoc("One", `<h1>Chapter 1. One</h1><p>hello world</p>`)},
	}, "", "", "")
}

// patchWord sets the little-endian uint16 at offset in b.
func patchWord(b []byte, offset int, v uint16) {
	binary.LittleEndian.PutUint16(b[offset:offset+2], v)
}

// patchMethod rewrites the compression method of the first local and
// first central header, simulating e.g. a bzip2 entry: the ZIP
// reader yields Method 12 before any decompression is attempted.
func patchMethod(data []byte, method uint16) []byte {
	out := bytes.Clone(data)
	if i := bytes.Index(out, []byte("PK\x03\x04")); i >= 0 {
		patchWord(out, i+8, method)
	}
	if i := bytes.Index(out, []byte("PK\x01\x02")); i >= 0 {
		patchWord(out, i+10, method)
	}
	return out
}

func patchFlags(data []byte, bits byte) []byte {
	out := bytes.Clone(data)
	if i := bytes.Index(out, []byte("PK\x03\x04")); i >= 0 {
		out[i+6] |= bits
	}
	if i := bytes.Index(out, []byte("PK\x01\x02")); i >= 0 {
		out[i+8] |= bits
	}
	return out
}

func patchEncrypted(data []byte) []byte { return patchFlags(data, 0x01) }

func TestMalformedArchives(t *testing.T) {
	valid := simpleBookBytes(t)
	oneChapter := []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml",
			doc: xhtmlDoc("One", `<h1>Chapter 1. One</h1><p>hello world</p>`)},
	}
	withExtra := func(extra zipPart) []byte {
		parts := []zipPart{
			storePart("mimetype", "application/epub+zip"),
			part("META-INF/container.xml", containerXML(testOPFPath)),
			part(testOPFPath, opfXML(dcMeta(testMetaTitle, "A", "id"),
				`<item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>`, `<itemref idref="c1"/>`, "")),
			part("OEBPS/c1.xhtml", oneChapter[0].doc),
			extra,
		}
		return buildZip(t, parts)
	}
	cases := []struct {
		name string
		data []byte
		want error
	}{
		{"not zip", append([]byte("hello "), valid[len(valid)-10:]...), epub.ErrNotEPUB},
		{"empty", nil, epub.ErrNotEPUB},
		{"junk prefix before zip", append([]byte("JUNKJUNK"), valid...), epub.ErrNotEPUB},
		{"truncated zip", valid[:len(valid)/2], epub.ErrNotEPUB},
		{"mimetype not first", buildZip(t, []zipPart{
			part("META-INF/container.xml", containerXML(testOPFPath)),
			storePart("mimetype", "application/epub+zip"),
			part(testOPFPath, opfXML(dcMeta("T", "A", "i"),
				`<item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>`, `<itemref idref="c1"/>`, "")),
			part("OEBPS/c1.xhtml", oneChapter[0].doc),
		}), epub.ErrMalformed},
		{"mimetype deflated", buildZip(t, []zipPart{
			part("mimetype", "application/epub+zip"),
			part("META-INF/container.xml", containerXML(testOPFPath)),
			part(testOPFPath, opfXML(dcMeta("T", "A", "i"),
				`<item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>`, `<itemref idref="c1"/>`, "")),
			part("OEBPS/c1.xhtml", oneChapter[0].doc),
		}), epub.ErrMalformed},
		{"traversal entry", withExtra(part("../evil.txt", "x")), epub.ErrMalformed},
		{"deep traversal entry", withExtra(part("OEBPS/../../evil.txt", "x")), epub.ErrMalformed},
		{"absolute entry", withExtra(part("/evil.txt", "x")), epub.ErrMalformed},
		{"backslash entry", withExtra(part(`OEBPS\evil.xhtml`, "x")), epub.ErrMalformed},
		{"non-normalized entry", withExtra(part("OEBPS//dup.xhtml", "x")), epub.ErrMalformed},
		{"dot entry", withExtra(part("./OEBPS/dup.xhtml", "x")), epub.ErrMalformed},
		{"duplicate entry", withExtra(part("OEBPS/c1.xhtml", "again")), epub.ErrMalformed},
		{"encryption.xml", withExtra(part("META-INF/encryption.xml", "<encryption/>")), epub.ErrProtected},
		{"encrypted flag", patchEncrypted(valid), epub.ErrProtected},
		{"strong encryption flag", patchFlags(valid, 0x40), epub.ErrProtected},
		{"bzip2 method", patchMethod(valid, 12), epub.ErrUnsupported},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := epub.Parse(tc.data)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want errors.Is %v", err, tc.want)
			}
			if res != nil {
				t.Fatal("malformed archive returned a result")
			}
		})
	}
}

func TestMalformedPackages(t *testing.T) {
	chapter := `<h1>Chapter 1. One</h1><p>hello</p>`
	goodManifest := `<item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>`
	goodSpine := `<itemref idref="c1"/>`
	build := func(container, opf string, extras []zipPart) []byte {
		parts := []zipPart{
			storePart("mimetype", "application/epub+zip"),
			part("META-INF/container.xml", container),
			part(testOPFPath, opf),
			part("OEBPS/c1.xhtml", xhtmlDoc("One", chapter)),
		}
		return buildZip(t, append(parts, extras...))
	}
	goodOPF := opfXML(dcMeta(testMetaTitle, "A", "id"), goodManifest, goodSpine, "")
	cases := []struct {
		name string
		data []byte
		want error
	}{
		{"wrong mimetype", buildZip(t, []zipPart{
			storePart("mimetype", "application/zip"),
			part("META-INF/container.xml", containerXML(testOPFPath)),
			part(testOPFPath, goodOPF),
			part("OEBPS/c1.xhtml", xhtmlDoc("One", chapter)),
		}), epub.ErrNotEPUB},
		{"missing container", buildZip(t, []zipPart{
			storePart("mimetype", "application/epub+zip"),
			part(testOPFPath, goodOPF),
			part("OEBPS/c1.xhtml", xhtmlDoc("One", chapter)),
		}), epub.ErrMalformed},
		{"container traversal rootfile", build(containerXML("../outside.opf"), goodOPF, nil), epub.ErrMalformed},
		{"container missing rootfile file", build(containerXML("OEBPS/nope.opf"), goodOPF, nil), epub.ErrMalformed},
		{"container no rootfile", build(`<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles/></container>`, goodOPF, nil), epub.ErrMalformed},
		{"malformed OPF", build(containerXML(testOPFPath), "<package><manifest>", nil), epub.ErrMalformed},
		{"empty spine", build(containerXML(testOPFPath), opfXML(dcMeta("T", "A", "i"), goodManifest, "", ""), nil), epub.ErrMalformed},
		{"dangling spine idref", build(containerXML(testOPFPath), opfXML(dcMeta("T", "A", "i"), goodManifest, `<itemref idref="ghost"/>`, ""), nil), epub.ErrMalformed},
		{"duplicate manifest id", build(containerXML(testOPFPath), opfXML(dcMeta("T", "A", "i"), goodManifest+goodManifest, goodSpine, ""), nil), epub.ErrMalformed},
		{"missing spine file", build(containerXML(testOPFPath), opfXML(dcMeta("T", "A", "i"), `<item id="c1" href="gone.xhtml" media-type="application/xhtml+xml"/>`, goodSpine, ""), nil), epub.ErrMalformed},
		{"fixed layout property", build(containerXML(testOPFPath), opfXML(dcMeta("T", "A", "i")+`<meta property="rendition:layout">pre-paginated</meta>`, goodManifest, goodSpine, ""), nil), epub.ErrUnsupported},
		{"fixed layout name", build(containerXML(testOPFPath), opfXML(dcMeta("T", "A", "i")+`<meta name="rendition:layout" content="pre-paginated"/>`, goodManifest, goodSpine, ""), nil), epub.ErrUnsupported},
		{"fixed layout case and space", build(containerXML(testOPFPath), opfXML(dcMeta("T", "A", "i")+`<meta property=" Rendition:Layout "> PRE-PAGINATED </meta>`, goodManifest, goodSpine, ""), nil), epub.ErrUnsupported},
		{"manifest traversal href", build(containerXML(testOPFPath), opfXML(dcMeta("T", "A", "i"), `<item id="c1" href="../../evil.xhtml" media-type="application/xhtml+xml"/>`, goodSpine, ""), nil), epub.ErrMalformed},
		{"external spine href", build(containerXML(testOPFPath), opfXML(dcMeta("T", "A", "i"), `<item id="c1" href="https://example.com/c1.xhtml" media-type="application/xhtml+xml"/>`, goodSpine, ""), nil), epub.ErrExternal},
		{"protocol-relative spine href", build(containerXML(testOPFPath), opfXML(dcMeta("T", "A", "i"), `<item id="c1" href="//example.com/c1.xhtml" media-type="application/xhtml+xml"/>`, goodSpine, ""), nil), epub.ErrExternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := epub.Parse(tc.data)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want errors.Is %v", err, tc.want)
			}
			if res != nil {
				t.Fatal("malformed package returned a result")
			}
		})
	}
}

func TestMalformedDocuments(t *testing.T) {
	deep := xhtmlDoc("", strings.Repeat("<div>", 600)+`<h1>Chapter 1. A</h1><p>x</p>`+strings.Repeat("</div>", 600))
	cases := []struct {
		name string
		doc  string
		want error
	}{
		{"external img", xhtmlDoc("", `<h1>Chapter 1. A</h1><p>x</p><img src="https://example.com/p.jpg"/>`), epub.ErrExternal},
		{"data uri img", xhtmlDoc("", `<h1>Chapter 1. A</h1><img src="data:image/png;base64,AAAA"/>`), epub.ErrExternal},
		{"external script", xhtmlDoc("", `<h1>Chapter 1. A</h1><script src="https://example.com/s.js"></script><p>x</p>`), epub.ErrExternal},
		{"external stylesheet", `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><head><title>T</title><link rel="stylesheet" href="https://example.com/s.css"/></head><body><h1>Chapter 1. A</h1><p>x</p></body></html>`, epub.ErrExternal},
		{"style url external", xhtmlDoc("", `<h1>Chapter 1. A</h1><style>.x{background:url(https://example.com/p.png)}</style><p>x</p>`), epub.ErrExternal},
		{"inline style import", xhtmlDoc("", `<h1>Chapter 1. A</h1><p style="@import 'https://example.com/s.css'">x</p>`), epub.ErrExternal},
		{"entity bomb", `<?xml version="1.0"?><!DOCTYPE html [<!ENTITY lol "xxxxxxxxxx"><!ENTITY lol2 "&lol;&lol;&lol;&lol;">]><html xmlns="http://www.w3.org/1999/xhtml"><head><title>T</title></head><body><h1>Chapter 1. A</h1><p>&lol2;</p></body></html>`, epub.ErrMalformed},
		{"dtd defined entity", `<?xml version="1.0"?><!DOCTYPE html [<!ENTITY mine "EXPANDED">]><html xmlns="http://www.w3.org/1999/xhtml"><head><title>T</title></head><body><h1>Chapter 1. A</h1><p>&mine;</p></body></html>`, epub.ErrMalformed},
		{"unknown entity", xhtmlDoc("", `<h1>Chapter 1. A</h1><p>&nosuchentity;</p>`), epub.ErrMalformed},
		{"latin1 declared", "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><html xmlns=\"http://www.w3.org/1999/xhtml\"><head><title>T</title></head><body><h1>Chapter 1. A</h1><p>x</p></body></html>", epub.ErrUnsupported},
		{"unclosed xml", xhtmlDoc("", `<h1>Chapter 1. A</h1><p>never closed`), epub.ErrMalformed},
		{"deep nesting", deep, epub.ErrMalformed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			book := bookFromChapters(t, testMetaTitle, []chapSpec{
				{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml", doc: tc.doc},
			}, "", "", "")
			res, err := epub.Parse(book)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v want errors.Is %v", err, tc.want)
			}
			if res != nil {
				t.Fatal("malformed document returned a result")
			}
		})
	}
	// Invalid UTF-8 bytes in a spine document.
	book := buildZip(t, []zipPart{
		storePart("mimetype", "application/epub+zip"),
		part("META-INF/container.xml", containerXML(testOPFPath)),
		part(testOPFPath, opfXML(dcMeta("T", "A", "i"),
			`<item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>`, `<itemref idref="c1"/>`, "")),
		rawPart("OEBPS/c1.xhtml", []byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?><html xmlns=\"http://www.w3.org/1999/xhtml\"><head><title>T</title></head><body><h1>Chapter 1. A</h1><p>bad \xff</p></body></html>")),
	})
	if res, err := epub.Parse(book); !errors.Is(err, epub.ErrMalformed) || res != nil {
		t.Fatalf("invalid utf8: res=%v err=%v", res, err)
	}
	// No readable spine text at all.
	book = bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml", linear: "no", doc: xhtmlDoc("", `<h1>Chapter 1. A</h1><p>x</p>`)},
	}, "", "", "")
	res, err := epub.Parse(book)
	if !errors.Is(err, epub.ErrMalformed) || !errors.Is(err, ingest.ErrEmpty) || res != nil {
		t.Fatalf("empty: res=%v err=%v", res, err)
	}
}

func TestLimits(t *testing.T) {
	valid := simpleBookBytes(t)
	for _, tc := range []struct {
		name string
		opts epub.Options
	}{
		{"archive bytes", epub.Options{MaxArchiveBytes: 16}},
		{"entries", epub.Options{MaxEntries: 2}},
		{"per file", epub.Options{MaxFileBytes: 16}},
		{"total expanded", epub.Options{MaxTotalExpandedBytes: 64}},
		{"extracted", epub.Options{MaxExtractedBytes: 16}},
	} {
		res, err := epub.ParseWithOptions(valid, tc.opts)
		if !errors.Is(err, epub.ErrTooLarge) || res != nil {
			t.Errorf("%s: res=%v err=%v", tc.name, res, err)
		}
	}

	t.Run("default entry cap", func(t *testing.T) {
		parts := []zipPart{
			storePart("mimetype", "application/epub+zip"),
			part("META-INF/container.xml", containerXML(testOPFPath)),
			part(testOPFPath, opfXML(dcMeta("T", "A", "i"),
				`<item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>`, `<itemref idref="c1"/>`, "")),
			part("OEBPS/c1.xhtml", xhtmlDoc("", `<h1>Chapter 1. A</h1><p>x</p>`)),
		}
		for i := 0; i < epub.MaxEntries; i++ {
			parts = append(parts, part("OEBPS/assets/a"+strings.Repeat("x", 4)+string(rune('a'+i%26))+itoa(i)+".txt", "x"))
		}
		res, err := epub.Parse(buildZip(t, parts))
		if !errors.Is(err, epub.ErrTooLarge) || res != nil {
			t.Fatalf("res=%v err=%v", res, err)
		}
	})

	t.Run("zip bomb ratio under default caps", func(t *testing.T) {
		big := strings.Repeat("a", (1<<20)+4096)
		book := bookFromChapters(t, testMetaTitle, []chapSpec{
			{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml",
				doc: xhtmlDoc("", `<h1>Chapter 1. A</h1><p>`+big+`</p>`)},
		}, "", "", "")
		if len(book) > 64<<10 {
			t.Fatalf("bomb fixture compressed to %d bytes; test no longer exercises ratio", len(book))
		}
		res, err := epub.Parse(book)
		if !errors.Is(err, epub.ErrTooLarge) || res != nil {
			t.Fatalf("res=%v err=%v", res, err)
		}
		// The ratio cap is configurable and only bites once the
		// expanded total passes the 1 MiB guard.
		res, err = epub.ParseWithOptions(book, epub.Options{MaxExpansionRatio: 10})
		if !errors.Is(err, epub.ErrTooLarge) || res != nil {
			t.Fatalf("ratio=10: res=%v err=%v", res, err)
		}
	})
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var digits []byte
	for i > 0 {
		digits = append([]byte{byte('0' + i%10)}, digits...)
		i /= 10
	}
	return string(digits)
}

// TestExternalReferencesCaseAndCSS is the M1/M2 regression corpus:
// case-mangled resource attributes, srcset/imagesrcset, meta
// refresh, formaction, srcdoc fragments, codebase, presentation-
// attribute url(), and comment-spliced @import must all reject;
// U+0130/U+212A prefixes before url() must neither panic nor hide
// an external target (offsets are computed on the original string).
func TestExternalReferencesCaseAndCSS(t *testing.T) {
	const ext = "https://example.com/x"
	head := func(inner string) string {
		return `<?xml version="1.0" encoding="UTF-8"?>` +
			`<html xmlns="http://www.w3.org/1999/xhtml"><head><title>T</title>` + inner +
			`</head><body><h1>Chapter 1. A</h1><p>text</p></body></html>`
	}
	cases := []struct {
		name  string
		media string // "" = application/xhtml+xml (strict)
		doc   string
	}{
		{"IMG SRC strict", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><IMG SRC="`+ext+`.jpg"/><p>x</p>`)},
		{"img SRC lenient", "text/html", xhtmlDoc("", `<h1>Chapter 1. A</h1><img SRC="`+ext+`.jpg"><p>x</p>`)},
		{"SCRIPT SRC strict", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><SCRIPT SRC="`+ext+`.js"></SCRIPT><p>x</p>`)},
		{"video POSTER", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><video POSTER="`+ext+`.jpg"></video><p>x</p>`)},
		{"link HREF", "", head(`<link rel="stylesheet" HREF="` + ext + `.css"/>`)},
		{"use HREF strict", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><svg><use HREF="`+ext+`.svg#i"/></svg><p>x</p>`)},
		{"use HREF lenient", "text/html", xhtmlDoc("", `<h1>Chapter 1. A</h1><svg><use HREF="`+ext+`.svg#i"></use></svg><p>x</p>`)},
		{"img srcset", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><img srcset="`+ext+`.jpg 480w, local.jpg 800w"/><p>x</p>`)},
		{"link imagesrcset", "", head(`<link rel="preload" as="image" imagesrcset="` + ext + `.jpg 1x"/>`)},
		{"meta refresh", "", head(`<meta http-equiv="refresh" content="0; url=` + ext + `"/>`)},
		{"meta refresh uppercase", "", head(`<META HTTP-EQUIV="Refresh" CONTENT="5; URL='` + ext + `'"/>`)},
		{"button formaction", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><button formaction="`+ext+`/submit">go</button><p>x</p>`)},
		{"input formaction", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><input type="submit" formaction="`+ext+`/submit"/><p>x</p>`)},
		{"form action", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><form action="`+ext+`/submit"><p>x</p></form>`)},
		{"srcdoc nested img", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><iframe srcdoc="&lt;img src=&quot;`+ext+`.jpg&quot;&gt;"></iframe><p>x</p>`)},
		{"object codebase", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><object codebase="`+ext+`/" data="local.swf"></object><p>x</p>`)},
		{"fill url", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><svg><path fill="url(`+ext+`.svg#g)"/></svg><p>x</p>`)},
		{"import comment string", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><style>@import/*c*/"`+ext+`.css";</style><p>x</p>`)},
		{"import comment url", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><style>@import /*c*/ url(`+ext+`.css);</style><p>x</p>`)},
		{"dotted I prefix url", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><style>`+strings.Repeat("\u0130", 100)+`.x{background:url(`+ext+`.png)}</style><p>x</p>`)},
		{"kelvin prefix url", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><style>`+strings.Repeat("\u212a", 100)+`.x{background:url(`+ext+`.png)}</style><p>x</p>`)},
		{"dotted I prefix style attr", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><p style="`+strings.Repeat("\u0130", 100)+`background:url(`+ext+`.png)">x</p>`)},
		{"comment marker inside string", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><style>.x{content:"/*";background:url(`+ext+`.png)}</style><p>x</p>`)},
		{"escaped scheme slash", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><style>.x{background:url(https\://`+ext+`.png)}</style><p>x</p>`)},
		{"double escaped scheme slash", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><style>.x{background:url(https\\://`+ext+`.png)}</style><p>x</p>`)},
		{"hex escaped scheme", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><style>.x{background:url(h\74tps://`+ext+`.png)}</style><p>x</p>`)},
		{"import escaped scheme", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><style>@import "https\://`+ext+`.css";</style><p>x</p>`)},
		{"url in quoted content", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><style>.x{content:"url(`+ext+`)"}</style><p>x</p>`)},
		{"base external", "", head(`<base href="` + ext + `/"/>`)},
		{"base relative", "", head(`<base href="sub/"/>`)},
		{"ping external", "", xhtmlDoc("", `<h1>Chapter 1. A</h1><p><a href="local.html" ping="`+ext+`/track">words</a></p>`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			book := bookFromChapters(t, testMetaTitle, []chapSpec{
				{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml", media: tc.media, doc: tc.doc},
			}, "", "", "")
			res, err := epub.Parse(book)
			if !errors.Is(err, epub.ErrExternal) || res != nil {
				t.Fatalf("res=%v err=%v, want ErrExternal", res, err)
			}
		})
	}
	// Internal url() targets after expanding/shrinking runes parse.
	okBook := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml", doc: xhtmlDoc("", `<h1>Chapter 1. A</h1><style>`+
			strings.Repeat("\u0130\u212a", 20)+`.x{background:url(local.png)}</style><p>ok text</p>`)},
	}, "", "", "")
	res := mustParse(t, okBook)
	if !strings.Contains(res.Text, "ok text") {
		t.Fatalf("text %q", res.Text)
	}
	// <a href> stays inert in all cases.
	linkBook := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml", doc: xhtmlDoc("", `<h1>Chapter 1. A</h1><p><A HREF="`+ext+`/page">linked words</A></p>`)},
	}, "", "", "")
	res = mustParse(t, linkBook)
	if !strings.Contains(res.Text, "linked words") {
		t.Fatalf("text %q", res.Text)
	}
	// An internal (relative) ping target is not an external ref.
	pingBook := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml", doc: xhtmlDoc("", `<h1>Chapter 1. A</h1><p><a href="local.html" ping="local-track">words</a></p>`)},
	}, "", "", "")
	res = mustParse(t, pingBook)
	if !strings.Contains(res.Text, "words") {
		t.Fatalf("text %q", res.Text)
	}
}

func TestSrcdocDepthAndErrorsFailClosed(t *testing.T) {
	escAttr := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	// Ten nested srcdoc levels ending in an external <img>: the
	// scan must fail closed long before depth 10.
	frag := `<img src="https://example.com/x.jpg">`
	for i := 0; i < 10; i++ {
		frag = `<iframe srcdoc="` + escAttr.Replace(frag) + `"></iframe>`
	}
	book := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml",
			doc: xhtmlDoc("", `<h1>Chapter 1. A</h1>`+frag+`<p>x</p>`)},
	}, "", "", "")
	res, err := epub.Parse(book)
	if res != nil || (!errors.Is(err, epub.ErrMalformed) && !errors.Is(err, epub.ErrExternal)) {
		t.Fatalf("depth-10 srcdoc: res=%v err=%v, want fail-closed", res, err)
	}
	// A fragment that cannot even be tokenized (non-UTF-8 declared
	// encoding) also fails closed instead of ending the scan.
	badFrag := `<iframe srcdoc="` + escAttr.Replace(`<?xml version="1.0" encoding="ISO-8859-1"?><p>x</p>`) + `"></iframe>`
	book = bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml",
			doc: xhtmlDoc("", `<h1>Chapter 1. A</h1>`+badFrag+`<p>x</p>`)},
	}, "", "", "")
	res, err = epub.Parse(book)
	if res != nil || !errors.Is(err, epub.ErrMalformed) {
		t.Fatalf("bad srcdoc fragment: res=%v err=%v, want ErrMalformed", res, err)
	}
}

// TestMalformedWritesNothingWorkingDirClean runs the malformed corpus
// above in a scratch working directory and asserts no file appears:
// the package is pure, so writes outside the caller's private storage
// are impossible by construction (it has no file API at all).
func TestMalformedWritesNothing(t *testing.T) {
	dir := t.TempDir()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(previous)
	valid := simpleBookBytes(t)
	for _, data := range [][]byte{
		valid[:len(valid)/2],
		patchMethod(valid, 12),
		patchEncrypted(valid),
		[]byte("not a zip"),
	} {
		if _, err := epub.Parse(data); err == nil {
			t.Fatal("expected failure")
		}
	}
	entries, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("parse wrote files: %v", entries)
	}
}
