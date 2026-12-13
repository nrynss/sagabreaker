package epub_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/ingest/epub"
	"github.com/nrynss/sagabreaker/internal/store"
)

var fixtureTime = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)

type zipPart struct {
	name   string
	body   []byte
	method uint16
}

func part(name, body string) zipPart { return zipPart{name, []byte(body), zip.Deflate} }
func storePart(name, body string) zipPart {
	return zipPart{name, []byte(body), zip.Store}
}
func rawPart(name string, body []byte) zipPart { return zipPart{name, body, zip.Deflate} }

// buildZip writes parts deterministically: fixed order, fixed
// timestamps, no comments or extra fields beyond the writer's own.
func buildZip(t *testing.T, parts []zipPart) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, p := range parts {
		hdr := &zip.FileHeader{Name: p.name, Method: p.method, Modified: fixtureTime}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(p.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const (
	testOPFPath   = "OEBPS/content.opf"
	testMetaTitle = "Test Book"
)

func containerXML(rootfile string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` +
		`<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">` +
		`<rootfiles><rootfile full-path="` + rootfile + `" media-type="application/oebps-package+xml"/></rootfiles></container>`
}

func dcMeta(title, creator, identifier string) string {
	return `<dc:title>` + title + `</dc:title><dc:creator>` + creator +
		`</dc:creator><dc:identifier>` + identifier + `</dc:identifier><dc:language>en</dc:language>`
}

func opfXML(meta, manifest, spine, guide string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` +
		`<package xmlns="http://www.idpf.org/2007/opf" unique-identifier="bookid" version="3.0">` +
		`<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">` + meta + `</metadata>` +
		`<manifest>` + manifest + `</manifest><spine>` + spine + `</spine>` + guide + `</package>`
}

func xhtmlDoc(title, body string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` +
		`<html xmlns="http://www.w3.org/1999/xhtml"><head><title>` + title +
		`</title></head><body>` + body + `</body></html>`
}

type chapSpec struct {
	id     string
	href   string // manifest href, relative to OEBPS/
	path   string // archive path of the entry
	media  string // "" means application/xhtml+xml
	props  string
	linear string
	doc    string
}

// bookFromChapters builds a minimal EPUB whose spine order is the
// chapters order. ZIP entry order is reversed so tests prove spine
// order (not entry order) drives the result.
func bookFromChapters(t *testing.T, metaTitle string, chapters []chapSpec, extraManifest, spinePrefix, spineSuffix string) []byte {
	t.Helper()
	var manifest, spine strings.Builder
	manifest.WriteString(extraManifest)
	spine.WriteString(spinePrefix)
	parts := []zipPart{
		storePart("mimetype", "application/epub+zip"),
		part("META-INF/container.xml", containerXML(testOPFPath)),
	}
	docParts := make([]zipPart, 0, len(chapters))
	for _, c := range chapters {
		media := c.media
		if media == "" {
			media = "application/xhtml+xml"
		}
		props := ""
		if c.props != "" {
			props = ` properties="` + c.props + `"`
		}
		fmt.Fprintf(&manifest, `<item id="%s" href="%s" media-type="%s"%s/>`, c.id, c.href, media, props)
		linear := ""
		if c.linear != "" {
			linear = ` linear="` + c.linear + `"`
		}
		fmt.Fprintf(&spine, `<itemref idref="%s"%s/>`, c.id, linear)
		docParts = append(docParts, part(c.path, c.doc))
	}
	spine.WriteString(spineSuffix)
	parts = append(parts, part(testOPFPath, opfXML(dcMeta(metaTitle, "Test Author", "test-id"), manifest.String(), spine.String(), "")))
	for i := len(docParts) - 1; i >= 0; i-- {
		parts = append(parts, docParts[i])
	}
	return buildZip(t, parts)
}

func mustParse(t *testing.T, data []byte) *epub.Result {
	t.Helper()
	res, err := epub.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func resolveQuote(t *testing.T, doc *ingest.Document, chapter int, quote string) (ingest.Range, string) {
	t.Helper()
	text, err := doc.Normalize(doc.Chapters[chapter-1].Range)
	if err != nil {
		t.Fatal(err)
	}
	want, err := ingest.Normalize(quote)
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(text.Value, want.Value)
	if start < 0 {
		t.Fatalf("quote %q not found in chapter %d normalized text %q", quote, chapter, text.Value)
	}
	r, err := text.Original(ingest.Range{Start: start, End: start + len(want.Value)})
	if err != nil {
		t.Fatal(err)
	}
	excerpt, err := doc.Excerpt(r)
	if err != nil {
		t.Fatal(err)
	}
	return r, excerpt
}

// --- Committed bell-book fixture -------------------------------------------

const (
	bellEpubPath = "../../../testdata/epub/the-bell-book.epub"
	bellJSONPath = "../../../testdata/epub/the-bell-book.json"
	bellTextPath = "../../../testdata/stories/the-bell-book.txt"
	bellKeyPath  = "../../../testdata/stories/the-bell-book.json"
)

// bellBookEPUB wraps testdata/stories/the-bell-book.txt chapter by
// chapter as XHTML, with a skipped title page and contents page, a
// nav document, a cover image, and script/style/img sentinels that
// extraction must drop. ZIP entry order intentionally differs from
// spine order.
func bellBookEPUB(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(bellTextPath)
	if err != nil {
		t.Fatal(err)
	}
	blocks := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n\n")
	type chapter struct {
		heading string
		paras   []string
	}
	var chapters []chapter
	for _, b := range blocks {
		if strings.HasPrefix(b, "Chapter ") {
			chapters = append(chapters, chapter{heading: b})
			continue
		}
		chapters[len(chapters)-1].paras = append(chapters[len(chapters)-1].paras, b)
	}
	if len(chapters) != 4 {
		t.Fatalf("fixture split into %d chapters", len(chapters))
	}
	esc := func(s string) string {
		var buf bytes.Buffer
		if err := xml.EscapeText(&buf, []byte(s)); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	chapterDoc := func(idx int, c chapter) string {
		var body strings.Builder
		body.WriteString("<h1>" + esc(c.heading) + "</h1>")
		for i, p := range c.paras {
			if idx == 0 && i == 0 {
				body.WriteString(`<script>var s = "SCRIPT_SENTINEL";</script>`)
				body.WriteString(`<style>.s{color:red} STYLE_SENTINEL</style>`)
				body.WriteString(`<img src="cover.jpg" alt="ALT_SENTINEL"/>`)
			}
			body.WriteString("<p>" + esc(p) + "</p>")
		}
		return xhtmlDoc(esc(c.heading), body.String())
	}
	manifest := `<item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>` +
		`<item id="titlepage" href="titlepage.xhtml" media-type="application/xhtml+xml" properties="title-page"/>` +
		`<item id="toc" href="toc.xhtml" media-type="application/xhtml+xml"/>` +
		`<item id="cover" href="cover.jpg" media-type="image/jpeg" properties="cover-image"/>`
	spine := `<itemref idref="titlepage"/><itemref idref="toc"/>`
	for i := range chapters {
		id := fmt.Sprintf("ch%d", i+1)
		manifest += `<item id="` + id + `" href="ch` + fmt.Sprint(i+1) + `.xhtml" media-type="application/xhtml+xml"/>`
		spine += `<itemref idref="` + id + `"/>`
	}
	guide := `<guide><reference type="title-page" title="Title Page" href="titlepage.xhtml"/>` +
		`<reference type="toc" title="Contents" href="toc.xhtml"/></guide>`
	opf := opfXML(dcMeta("The Bell Book", "Sagabreaker", "sagabreaker:the-bell-book"), manifest, spine, guide)
	nav := xhtmlDoc("Contents", `<nav><ol><li><a href="ch1.xhtml">Chapter 1. The bell book</a></li></ol></nav>`)
	titlepage := xhtmlDoc("The Bell Book", `<h1>The Bell Book</h1><p>by Sagabreaker</p>`)
	toc := xhtmlDoc("Contents", `<h1>Contents</h1><p><a href="ch1.xhtml">Chapter 1. The bell book</a></p>`)
	parts := []zipPart{
		storePart("mimetype", "application/epub+zip"),
		part("OEBPS/ch3.xhtml", chapterDoc(2, chapters[2])),
		part("META-INF/container.xml", containerXML(testOPFPath)),
		rawPart("OEBPS/cover.jpg", []byte{0xff, 0xd8, 0xff, 0xd9}),
		part(testOPFPath, opf),
		part("OEBPS/ch1.xhtml", chapterDoc(0, chapters[0])),
		part("OEBPS/nav.xhtml", nav),
		part("OEBPS/titlepage.xhtml", titlepage),
		part("OEBPS/toc.xhtml", toc),
		part("OEBPS/ch4.xhtml", chapterDoc(3, chapters[3])),
		part("OEBPS/ch2.xhtml", chapterDoc(1, chapters[1])),
	}
	return buildZip(t, parts)
}

type fixtureExpectation struct {
	SHA256     string `json:"sha256"`
	Title      string `json:"title"`
	Creator    string `json:"creator"`
	Identifier string `json:"identifier"`
	Language   string `json:"language"`
	Chapters   []struct {
		Title      string `json:"title"`
		Href       string `json:"href"`
		SpineIndex int    `json:"spine_index"`
		Start      int    `json:"start"`
		End        int    `json:"end"`
	} `json:"chapters"`
}

func TestCommittedFixtureMatchesTextFixture(t *testing.T) {
	built := bellBookEPUB(t)
	if os.Getenv("UPDATE_EPUB_FIXTURE") != "" {
		if err := os.WriteFile(bellEpubPath, built, 0o644); err != nil {
			t.Fatal(err)
		}
		res := mustParse(t, built)
		exp := fixtureExpectation{
			SHA256:     res.EditionHash,
			Title:      res.Metadata.Title,
			Creator:    res.Metadata.Creator,
			Identifier: res.Metadata.Identifier,
			Language:   res.Metadata.Language,
		}
		for i, s := range res.Sections {
			exp.Chapters = append(exp.Chapters, struct {
				Title      string `json:"title"`
				Href       string `json:"href"`
				SpineIndex int    `json:"spine_index"`
				Start      int    `json:"start"`
				End        int    `json:"end"`
			}{s.Title, s.Href, s.SpineIndex, s.Range.Start, s.Range.End})
			_ = i
		}
		raw, err := json.MarshalIndent(exp, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bellJSONPath, append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Log("regenerated testdata/epub fixture")
	}
	committed, err := os.ReadFile(bellEpubPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(committed, built) {
		t.Fatal("committed EPUB differs from deterministic builder output; regenerate with UPDATE_EPUB_FIXTURE=1")
	}
	res := mustParse(t, committed)

	expRaw, err := os.ReadFile(bellJSONPath)
	if err != nil {
		t.Fatal(err)
	}
	var exp fixtureExpectation
	if err := json.Unmarshal(expRaw, &exp); err != nil {
		t.Fatal(err)
	}
	if exp.SHA256 != res.EditionHash || exp.SHA256 != fmt.Sprintf("%x", sha256.Sum256(committed)) {
		t.Fatalf("edition hash: json %s, parse %s", exp.SHA256, res.EditionHash)
	}
	if res.Metadata.Title != exp.Title || res.Metadata.Creator != exp.Creator ||
		res.Metadata.Identifier != exp.Identifier || res.Metadata.Language != exp.Language {
		t.Fatalf("metadata: got %+v want %+v", res.Metadata, exp)
	}
	if len(res.Sections) != len(exp.Chapters) || len(res.Document.Chapters) != len(exp.Chapters) {
		t.Fatalf("sections %d chapters %d want %d", len(res.Sections), len(res.Document.Chapters), len(exp.Chapters))
	}
	for i, want := range exp.Chapters {
		got := res.Sections[i]
		ch := res.Document.Chapters[i]
		if got.Title != want.Title || got.Href != want.Href || got.SpineIndex != want.SpineIndex ||
			got.Range.Start != want.Start || got.Range.End != want.End {
			t.Errorf("section %d: got %+v want %+v", i, got, want)
		}
		if ch.Title != want.Title || ch.Start != want.Start {
			t.Errorf("chapter %d: got %+v want title %q start %d", i, ch, want.Title, want.Start)
		}
		if i+1 < len(exp.Chapters) && got.Range.End != ch.End-2 {
			t.Errorf("section %d end %d, chapter end %d (separator accounting)", i, got.Range.End, ch.End)
		}
	}

	// Text equivalence: the same-chapter text fixture must segment
	// identically, byte for byte in the extracted stream.
	textRaw, err := os.ReadFile(bellTextPath)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != string(textRaw) {
		at := 0
		for at < len(res.Text) && at < len(textRaw) && res.Text[at] == textRaw[at] {
			at++
		}
		t.Fatalf("extracted text differs from text fixture at byte %d: %q vs %q", at,
			res.Text[max(0, at-20):min(len(res.Text), at+40)], string(textRaw)[max(0, at-20):min(len(textRaw), at+40)])
	}
	textDoc, err := ingest.Parse(textRaw)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Document.Chapters, textDoc.Chapters) ||
		!reflect.DeepEqual(res.Document.Volumes, textDoc.Volumes) ||
		res.Document.Body != textDoc.Body {
		t.Fatal("EPUB segmentation differs from text fixture segmentation")
	}
	if res.Document.EditionHash == textDoc.EditionHash {
		t.Fatal("EPUB edition hash must be the archive hash, not the extracted-text hash")
	}

	// Source jumps: every keyed quote resolves to the same original
	// range and excerpt in both documents.
	keyRaw, err := os.ReadFile(bellKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	var notes []struct {
		Chapter, Start, End int
		Quote               string
	}
	if err := json.Unmarshal(keyRaw, &notes); err != nil {
		t.Fatal(err)
	}
	for _, n := range notes {
		r1, ex1 := resolveQuote(t, res.Document, n.Chapter, n.Quote)
		r2, ex2 := resolveQuote(t, textDoc, n.Chapter, n.Quote)
		if r1 != r2 || ex1 != ex2 || ex1 != n.Quote {
			t.Errorf("quote %q: epub %v %q, text %v %q", n.Quote, r1, ex1, r2, ex2)
		}
	}
	for _, sentinel := range []string{"SCRIPT_SENTINEL", "STYLE_SENTINEL", "ALT_SENTINEL", "by Sagabreaker"} {
		if strings.Contains(res.Text, sentinel) {
			t.Errorf("extracted text contains dropped sentinel %q", sentinel)
		}
	}
}

func TestStoreRoundTrip(t *testing.T) {
	committed, err := os.ReadFile(bellEpubPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	s, err := store.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	w, err := s.CreateWork(ctx, "alice", "The Bell Book", committed)
	if err != nil {
		t.Fatal(err)
	}
	if w.EditionHash != fmt.Sprintf("%x", sha256.Sum256(committed)) {
		t.Fatalf("work edition hash %s", w.EditionHash)
	}
	original, err := s.Original(ctx, "alice", w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(original, committed) {
		t.Fatal("stored original is not the EPUB archive")
	}
	doc, err := s.IndexWork(ctx, "alice", w.ID)
	if err != nil {
		t.Fatal(err)
	}
	textRaw, err := os.ReadFile(bellTextPath)
	if err != nil {
		t.Fatal(err)
	}
	textDoc, err := ingest.Parse(textRaw)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(doc.Chapters, textDoc.Chapters) || doc.EditionHash != w.EditionHash {
		t.Fatal("indexed EPUB document mismatch")
	}
	again, err := s.Document(ctx, "alice", w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again.Chapters, doc.Chapters) {
		t.Fatal("re-derived EPUB document mismatch")
	}
	persisted, err := s.Chapters(ctx, "alice", w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(persisted, doc.Chapters) {
		t.Fatal("persisted chapters mismatch")
	}
}

// --- Variant behavior -------------------------------------------------------

func TestTitleFallbacksAndSpineOrder(t *testing.T) {
	book := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml", doc: xhtmlDoc("Doc One", `<h1>Chapter 1. Alpha</h1><p>one</p>`)},
		{id: "c2", href: "c2.xhtml", path: "OEBPS/c2.xhtml", doc: xhtmlDoc("Doc Two", `<h1>Beta</h1><p>two</p>`)},
		{id: "c3", href: "c3.xhtml", path: "OEBPS/c3.xhtml", doc: xhtmlDoc("Unique Title", `<p>three</p>`)},
		{id: "c4", href: "c4.xhtml", path: "OEBPS/c4.xhtml", doc: xhtmlDoc(testMetaTitle, `<p>four</p>`)},
	}, "", "", "")
	res := mustParse(t, book)
	wantTitles := []string{"Chapter 1. Alpha", "Chapter 2. Beta", "Chapter 3. Unique Title", "Chapter 4"}
	wantSections := []string{"Chapter 1. Alpha", "Beta", "Unique Title", ""}
	if len(res.Document.Chapters) != 4 || len(res.Sections) != 4 {
		t.Fatalf("chapters %v sections %v", res.Document.Chapters, res.Sections)
	}
	for i := range wantTitles {
		if res.Document.Chapters[i].Title != wantTitles[i] {
			t.Errorf("chapter %d title %q want %q", i, res.Document.Chapters[i].Title, wantTitles[i])
		}
		if res.Sections[i].Title != wantSections[i] {
			t.Errorf("section %d title %q want %q", i, res.Sections[i].Title, wantSections[i])
		}
		if res.Sections[i].SpineIndex != i {
			t.Errorf("section %d spine index %d", i, res.Sections[i].SpineIndex)
		}
	}
}

func TestSkippedSectionsPreserveSpineAnchors(t *testing.T) {
	book := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "nav", href: "nav.xhtml", path: "OEBPS/nav.xhtml", props: "nav", doc: xhtmlDoc("Contents", `<p><a href="c1.xhtml">go</a></p>`)},
		{id: "imgonly", href: "img.xhtml", path: "OEBPS/img.xhtml", doc: xhtmlDoc("", `<img src="cover.jpg" alt="cover"/>`)},
		{id: "linearno", href: "no.xhtml", path: "OEBPS/no.xhtml", linear: "no", doc: xhtmlDoc("", `<h1>Hidden</h1><p>LINEAR_NO_SENTINEL</p>`)},
		{id: "toc", href: "toc.xhtml", path: "OEBPS/toc.xhtml", doc: xhtmlDoc("Contents", `<h1>Contents</h1><p>Chapter 1. Alpha</p>`)},
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml", doc: xhtmlDoc("", `<p>real first text</p>`)},
	}, "", "", "")
	res := mustParse(t, book)
	if len(res.Sections) != 1 || res.Sections[0].SpineIndex != 4 {
		t.Fatalf("sections %+v", res.Sections)
	}
	if len(res.Document.Chapters) != 1 || res.Document.Chapters[0].Title != "Chapter 1" {
		t.Fatalf("chapters %+v", res.Document.Chapters)
	}
	if strings.Contains(res.Text, "LINEAR_NO_SENTINEL") {
		t.Fatal("linear=no text leaked")
	}
	if !strings.Contains(res.Text, "real first text") {
		t.Fatalf("text %q", res.Text)
	}
}

func TestExtractionRules(t *testing.T) {
	body := `<h1>Chapter 1. Rules</h1>` +
		`<p>one&nbsp;two &mdash; three &#8212; four &copy; five <a href="https://example.com/x">link words</a></p>` +
		`<script>SCRIPT_SENTINEL</script><style>STYLE_SENTINEL</style>` +
		`<svg><text>SVG_SENTINEL</text></svg>` +
		`<img src="pic.jpg" alt="ALT_SENTINEL"/>` +
		`<blockquote><p>quoted words</p></blockquote>` +
		"<pre>line one\n  indented  keep</pre>" +
		`<ul><li>first item</li><li>second item</li></ul>` +
		`<table><tr><td>cell a</td><td>cell b</td></tr></table>` +
		`<p>alpha<br/>beta</p>`
	book := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml", doc: xhtmlDoc("Rules", body)},
	}, "", "", "")
	res := mustParse(t, book)
	for _, want := range []string{
		"one two \u2014 three \u2014 four \u00a9 five link words",
		"quoted words",
		"line one\n  indented  keep",
		"first item", "second item", "cell a cell b", "alpha\nbeta",
	} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("extracted text missing %q:\n%s", want, res.Text)
		}
	}
	for _, sentinel := range []string{"SCRIPT_SENTINEL", "STYLE_SENTINEL", "SVG_SENTINEL", "ALT_SENTINEL"} {
		if strings.Contains(res.Text, sentinel) {
			t.Errorf("extracted text contains dropped %q", sentinel)
		}
	}
}

func TestLenientHTMLAndEPUB2Guide(t *testing.T) {
	// text/html spine item with HTML void elements and an HTML
	// entity: lenient tokenization must still extract.
	htmlDoc := `<html><head><title>Loose</title></head><body><h1>Chapter 1. Loose</h1><p>one<br>two&nbsp;three <img src="p.jpg"></p></body></html>`
	manifest := `<item id="toc" href="toc.xhtml" media-type="application/xhtml+xml"/>` +
		`<item id="c1" href="c1.html" media-type="text/html"/>`
	spine := `<itemref idref="toc"/><itemref idref="c1"/>`
	guide := `<guide><reference type="toc" title="Contents" href="toc.xhtml"/></guide>`
	opf := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<package xmlns="http://www.idpf.org/2007/opf" version="2.0">` +
		`<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">` + dcMeta("Loose Book", "A U Thor", "loose-id") + `</metadata>` +
		`<manifest>` + manifest + `</manifest><spine toc="ncx">` + spine + `</spine>` + guide + `</package>`
	data := buildZip(t, []zipPart{
		storePart("mimetype", "application/epub+zip"),
		part("META-INF/container.xml", containerXML(testOPFPath)),
		part(testOPFPath, opf),
		part("OEBPS/toc.xhtml", xhtmlDoc("Contents", `<p>listed chapter</p>`)),
		part("OEBPS/c1.html", htmlDoc),
	})
	res := mustParse(t, data)
	if res.Metadata.Title != "Loose Book" || len(res.Sections) != 1 || res.Sections[0].SpineIndex != 1 {
		t.Fatalf("result %+v sections %+v", res.Metadata, res.Sections)
	}
	if !strings.Contains(res.Text, "one\ntwo three") {
		t.Fatalf("text %q", res.Text)
	}
}

func TestExternalNonSpineItemIgnored(t *testing.T) {
	book := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml", doc: xhtmlDoc("", `<h1>Chapter 1. A</h1><p>text</p>`)},
	}, `<item id="remoteimg" href="https://example.com/cover.jpg" media-type="image/jpeg"/>`, "", "")
	res := mustParse(t, book)
	if len(res.Sections) != 1 {
		t.Fatalf("sections %+v", res.Sections)
	}
}

func TestPercentEncodedHrefAndRootOPF(t *testing.T) {
	opf := opfXML(dcMeta("Percent", "A", "pid"),
		`<item id="c1" href="my%20chapter.xhtml" media-type="application/xhtml+xml"/>`,
		`<itemref idref="c1"/>`, "")
	data := buildZip(t, []zipPart{
		storePart("mimetype", "application/epub+zip"),
		part("META-INF/container.xml", containerXML("content.opf")),
		part("content.opf", opf),
		part("my chapter.xhtml", xhtmlDoc("", `<h1>Chapter 1. P</h1><p>percent</p>`)),
	})
	res := mustParse(t, data)
	if len(res.Sections) != 1 || res.Sections[0].Href != "my chapter.xhtml" {
		t.Fatalf("sections %+v", res.Sections)
	}
}

func TestMultipleRootfilesChoosePackage(t *testing.T) {
	container := `<?xml version="1.0"?><container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles>` +
		`<rootfile full-path="decoy.opf" media-type="text/plain"/>` +
		`<rootfile full-path="` + testOPFPath + `" media-type="application/oebps-package+xml"/></rootfiles></container>`
	opf := opfXML(dcMeta("Chosen", "A", "cid"),
		`<item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>`, `<itemref idref="c1"/>`, "")
	data := buildZip(t, []zipPart{
		storePart("mimetype", "application/epub+zip"),
		part("META-INF/container.xml", container),
		part(testOPFPath, opf),
		part("OEBPS/c1.xhtml", xhtmlDoc("", `<h1>Chapter 1. C</h1><p>chosen</p>`)),
	})
	res := mustParse(t, data)
	if res.Metadata.Title != "Chosen" {
		t.Fatalf("metadata %+v", res.Metadata)
	}
}

func TestMetadataTruncation(t *testing.T) {
	long := strings.Repeat("T", 600)
	book := bookFromChapters(t, long, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml", doc: xhtmlDoc("", `<h1>Chapter 1. A</h1><p>x</p>`)},
	}, "", "", "")
	res := mustParse(t, book)
	if got := utf8.RuneCountInString(res.Metadata.Title); got != epub.MaxMetadataRunes {
		t.Fatalf("title runes %d want %d", got, epub.MaxMetadataRunes)
	}
}

func TestInnerHeadingSplitsChapterDocumented(t *testing.T) {
	// A second heading-pattern line inside one spine document splits
	// the ingest chapter (parity with plain-text ingest); the
	// section anchor still spans the whole spine document.
	body := `<h1>Chapter 1. Outer</h1><p>outer text</p><h2>Chapter 99. Inner</h2><p>inner text</p>`
	book := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml", doc: xhtmlDoc("", body)},
	}, "", "", "")
	res := mustParse(t, book)
	if len(res.Sections) != 1 || len(res.Document.Chapters) != 2 {
		t.Fatalf("sections %+v chapters %+v", res.Sections, res.Document.Chapters)
	}
	sec := res.Sections[0]
	last := res.Document.Chapters[1]
	if last.Start < sec.Range.Start || sec.Range.End < last.End-1 {
		t.Fatalf("section range %+v does not span inner chapter %+v", sec.Range, last)
	}
}

func TestPartVolumeSectionsPreserved(t *testing.T) {
	book := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "part1", href: "part1.xhtml", path: "OEBPS/part1.xhtml",
			doc: xhtmlDoc("", `<h1>Part I</h1>`)},
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml",
			doc: xhtmlDoc("", `<h1>Chapter 1. Alpha</h1><p>alpha text</p>`)},
		{id: "part2", href: "part2.xhtml", path: "OEBPS/part2.xhtml",
			doc: xhtmlDoc("", `<h1>Part II</h1><p>intro words before beta</p>`)},
		{id: "c2", href: "c2.xhtml", path: "OEBPS/c2.xhtml",
			doc: xhtmlDoc("", `<p>beta text without heading</p>`)},
	}, "", "", "")
	res := mustParse(t, book)
	if len(res.Sections) != 4 {
		t.Fatalf("sections %+v", res.Sections)
	}
	if res.Sections[0].Title != "Part I" || res.Sections[2].Title != "Part II" {
		t.Fatalf("section titles %+v", res.Sections)
	}
	if len(res.Document.Volumes) != 2 || res.Document.Volumes[0].Title != "Part I" || res.Document.Volumes[1].Title != "Part II" {
		t.Fatalf("volumes %+v", res.Document.Volumes)
	}
	if len(res.Document.Chapters) != 2 {
		t.Fatalf("chapters %+v", res.Document.Chapters)
	}
	// Volume sections consume no chapter number: the unheaded
	// second chapter is synthesized as Chapter 2, in volume 2.
	ch2 := res.Document.Chapters[1]
	if ch2.Title != "Chapter 2" || ch2.Volume != 2 {
		t.Fatalf("chapter 2 %+v", ch2)
	}
	// The volume range is anchored at the Part II section and
	// covers its intro paragraph, which precedes any chapter.
	vol2 := res.Document.Volumes[1]
	if vol2.Start != res.Sections[2].Range.Start {
		t.Fatalf("volume start %d section start %d", vol2.Start, res.Sections[2].Range.Start)
	}
	volText, err := res.Document.Excerpt(vol2.Range)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(volText, "intro words before beta") {
		t.Fatalf("volume text %q", volText)
	}
	if res.Sections[2].Range.End-res.Sections[2].Range.Start < len("Part II\n\nintro words before beta") {
		t.Fatalf("part section range %+v does not cover intro", res.Sections[2].Range)
	}
}

func TestCaseInsensitivePackageMeta(t *testing.T) {
	manifest := `<item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="NAV"/>` +
		`<item id="toc" href="toc.xhtml" media-type="application/xhtml+xml"/>` +
		`<item id="hidden" href="hidden.xhtml" media-type="application/xhtml+xml"/>` +
		`<item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>`
	spine := `<itemref idref="nav"/><itemref idref="toc"/><itemref idref="hidden" linear="No"/><itemref idref="c1"/>`
	guide := `<guide><reference type="TOC" title="Contents" href="toc.xhtml"/></guide>`
	opf := opfXML(dcMeta(testMetaTitle, "A", "id"), manifest, spine, guide)
	data := buildZip(t, []zipPart{
		storePart("mimetype", "application/epub+zip"),
		part("META-INF/container.xml", containerXML(testOPFPath)),
		part(testOPFPath, opf),
		part("OEBPS/nav.xhtml", xhtmlDoc("Contents", `<p>nav sentinel</p>`)),
		part("OEBPS/toc.xhtml", xhtmlDoc("Contents", `<p>toc sentinel</p>`)),
		part("OEBPS/hidden.xhtml", xhtmlDoc("", `<h1>Chapter 9. Hidden</h1><p>HIDDEN_SENTINEL</p>`)),
		part("OEBPS/c1.xhtml", xhtmlDoc("", `<h1>Chapter 1. Real</h1><p>real text</p>`)),
	})
	res := mustParse(t, data)
	if len(res.Sections) != 1 || res.Sections[0].SpineIndex != 3 {
		t.Fatalf("sections %+v", res.Sections)
	}
	if strings.Contains(res.Text, "SENTINEL") {
		t.Fatalf("skipped text leaked: %q", res.Text)
	}
}

func TestMediaTypeParametersCountAsDocument(t *testing.T) {
	book := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml",
			media: "application/xhtml+xml; charset=UTF-8",
			doc:   xhtmlDoc("", `<h1>Chapter 1. Params</h1><p>parameter text</p>`)},
	}, "", "", "")
	res := mustParse(t, book)
	if len(res.Sections) != 1 || !strings.Contains(res.Text, "parameter text") {
		t.Fatalf("sections %+v text %q", res.Sections, res.Text)
	}
}

func TestLenientEntitiesFailClosedSinglePass(t *testing.T) {
	// &amp;nbsp; stays the literal text "&nbsp;" (single-pass
	// decoding), while &nbsp; itself is the NBSP character.
	book := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.html", path: "OEBPS/c1.html", media: "text/html",
			doc: `<html><head><title>T</title></head><body><h1>Chapter 1. A</h1><p>one&nbsp;two &amp;nbsp; three</p></body></html>`},
	}, "", "", "")
	res := mustParse(t, book)
	if !strings.Contains(res.Text, "one two &nbsp; three") {
		t.Fatalf("text %q", res.Text)
	}
	// An entity outside the fixed table fails closed in lenient mode.
	bad := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.html", path: "OEBPS/c1.html", media: "text/html",
			doc: `<html><head><title>T</title></head><body><h1>Chapter 1. A</h1><p>&nosuchentity;</p></body></html>`},
	}, "", "", "")
	if out, err := epub.Parse(bad); !errors.Is(err, epub.ErrMalformed) || out != nil {
		t.Fatalf("out=%v err=%v, want ErrMalformed", out, err)
	}
}

func TestChapterHeadingOnlySectionPreserved(t *testing.T) {
	book := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml",
			doc: xhtmlDoc("", `<h1>Chapter 1. Alpha</h1><p>alpha text</p>`)},
		{id: "c2", href: "c2.xhtml", path: "OEBPS/c2.xhtml",
			doc: xhtmlDoc("", `<h1>Chapter 2. Empty</h1>`)},
		{id: "c3", href: "c3.xhtml", path: "OEBPS/c3.xhtml",
			doc: xhtmlDoc("", `<p>gamma text without heading</p>`)},
	}, "", "", "")
	res := mustParse(t, book)
	if len(res.Sections) != 3 || len(res.Document.Chapters) != 3 {
		t.Fatalf("sections %+v chapters %+v", res.Sections, res.Document.Chapters)
	}
	empty := res.Document.Chapters[1]
	if empty.Title != "Chapter 2. Empty" {
		t.Fatalf("empty chapter %+v", empty)
	}
	excerpt, err := res.Document.Excerpt(empty.Range)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(excerpt) != "Chapter 2. Empty" {
		t.Fatalf("empty chapter excerpt %q", excerpt)
	}
	// The section range is exactly the heading line; the chapter
	// range additionally carries the separator before Chapter 3,
	// as with every other chapter.
	secExcerpt, err := res.Document.Excerpt(res.Sections[1].Range)
	if err != nil {
		t.Fatal(err)
	}
	if secExcerpt != "Chapter 2. Empty" {
		t.Fatalf("empty section excerpt %q", secExcerpt)
	}
	if got := res.Sections[1]; got.Href != "OEBPS/c2.xhtml" || got.Range.Start != empty.Start {
		t.Fatalf("empty section %+v chapter %+v", got, empty)
	}
	// The heading-only chapter consumes its sequence number.
	if res.Document.Chapters[2].Title != "Chapter 3" {
		t.Fatalf("third chapter %+v", res.Document.Chapters[2])
	}
}

func TestExternalGuideTOCSkipped(t *testing.T) {
	manifest := `<item id="toc" href="https://example.com/toc.xhtml" media-type="application/xhtml+xml"/>` +
		`<item id="c1" href="c1.xhtml" media-type="application/xhtml+xml"/>`
	spine := `<itemref idref="toc"/><itemref idref="c1"/>`
	guide := `<guide><reference type="toc" title="Contents" href="https://example.com/toc.xhtml"/></guide>`
	opf := opfXML(dcMeta(testMetaTitle, "A", "id"), manifest, spine, guide)
	data := buildZip(t, []zipPart{
		storePart("mimetype", "application/epub+zip"),
		part("META-INF/container.xml", containerXML(testOPFPath)),
		part(testOPFPath, opf),
		part("OEBPS/c1.xhtml", xhtmlDoc("", `<h1>Chapter 1. Real</h1><p>real text</p>`)),
	})
	res := mustParse(t, data)
	if len(res.Sections) != 1 || res.Sections[0].SpineIndex != 1 || len(res.Document.Chapters) != 1 {
		t.Fatalf("sections %+v chapters %+v", res.Sections, res.Document.Chapters)
	}
	// A mismatched external guide target does not skip the item:
	// the external spine reference is rejected as before.
	guide2 := `<guide><reference type="toc" title="Contents" href="https://example.com/other.xhtml"/></guide>`
	opf2 := opfXML(dcMeta(testMetaTitle, "A", "id"), manifest, spine, guide2)
	data2 := buildZip(t, []zipPart{
		storePart("mimetype", "application/epub+zip"),
		part("META-INF/container.xml", containerXML(testOPFPath)),
		part(testOPFPath, opf2),
		part("OEBPS/c1.xhtml", xhtmlDoc("", `<h1>Chapter 1. Real</h1><p>real text</p>`)),
	})
	if out, err := epub.Parse(data2); !errors.Is(err, epub.ErrExternal) || out != nil {
		t.Fatalf("mismatched guide: out=%v err=%v, want ErrExternal", out, err)
	}
}

func TestLenientUnknownEntityScoping(t *testing.T) {
	lenient := func(body string) []byte {
		return bookFromChapters(t, testMetaTitle, []chapSpec{
			{id: "c1", href: "c1.html", path: "OEBPS/c1.html", media: "text/html",
				doc: `<html><head><title>T</title></head><body>` + body + `</body></html>`},
		}, "", "", "")
	}
	// Entities inside dropped subtrees never reject the book.
	ok := lenient(`<h1>Chapter 1. A</h1><script>var x = "&foo;";</script>` +
		`<style>.x{content:"&bar;"}</style><svg><text>&baz;</text></svg><p>visible text</p>`)
	res := mustParse(t, ok)
	if !strings.Contains(res.Text, "visible text") || strings.Contains(res.Text, "&foo;") {
		t.Fatalf("text %q", res.Text)
	}
	// Visible text stays fail-closed.
	bad := lenient(`<h1>Chapter 1. A</h1><p>AT&T; visible</p>`)
	if out, err := epub.Parse(bad); !errors.Is(err, epub.ErrMalformed) || out != nil {
		t.Fatalf("visible entity: out=%v err=%v, want ErrMalformed", out, err)
	}
	// The captured <title> is kept text, so it stays fail-closed too.
	badTitle := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.html", path: "OEBPS/c1.html", media: "text/html",
			doc: `<html><head><title>&foo;</title></head><body><h1>Chapter 1. A</h1><p>x</p></body></html>`},
	}, "", "", "")
	if out, err := epub.Parse(badTitle); !errors.Is(err, epub.ErrMalformed) || out != nil {
		t.Fatalf("title entity: out=%v err=%v, want ErrMalformed", out, err)
	}
}

func TestIsEPUBSniff(t *testing.T) {
	for data, want := range map[string]bool{
		"PK\x03\x04rest": true,
		"PK\x05\x06":     false, // empty archive: Parse requires local-header magic
		"PK\x07\x08":     false, // spanned archive: likewise
		"PK\x01\x02":     false,
		"Chapter 1":      false,
		"PK":             false,
		"":               false,
	} {
		if got := epub.IsEPUB([]byte(data)); got != want {
			t.Errorf("IsEPUB(%q) = %v want %v", data, got, want)
		}
	}
}

func TestParseNeverUsesNetwork(t *testing.T) {
	calls := 0
	original := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("offline")
	})
	defer func() { http.DefaultTransport = original }()
	valid := bookFromChapters(t, testMetaTitle, []chapSpec{
		{id: "c1", href: "c1.xhtml", path: "OEBPS/c1.xhtml", doc: xhtmlDoc("", `<h1>Chapter 1. A</h1><p>x</p>`)},
	}, "", "", "")
	mustParse(t, valid)
	if _, err := epub.Parse([]byte("PK\x03\x04garbage")); err == nil {
		t.Fatal("garbage zip unexpectedly parsed")
	}
	if calls != 0 {
		t.Fatalf("transport called %d times", calls)
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestPackageImportsAreOffline is the by-construction complement of
// the transport spy: the package must never import net/http or os.
func TestPackageImportsAreOffline(t *testing.T) {
	for _, file := range []string{"epub.go", "archive.go", "opf.go", "xhtml.go"} {
		raw, err := os.ReadFile(filepath.Join(".", file))
		if err != nil {
			os.ReadFile(file) //nolint:errcheck
			t.Fatal(err)
		}
		for _, banned := range []string{`"net/http"`, `"os"`, `"net"`} {
			if strings.Contains(string(raw), banned) {
				t.Errorf("%s imports %s", file, banned)
			}
		}
	}
}
