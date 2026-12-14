// Package epub imports EPUB files through the existing plain-text
// ingestion contract (internal/ingest).
//
// An EPUB archive is untrusted input. Parse reads it entirely in
// memory under explicit size caps, never touches the network or the
// filesystem, and returns a pure result: the extracted text in the
// synthesized plain-text form, the ingest.Document built from that
// text by ingest.Paste, and one Section anchor per readable spine
// document.
//
// Spine order is authoritative (never ZIP entry order). Each kept
// spine section becomes a synthetic heading line followed by its
// extracted paragraphs, so ingest's existing chapter segmentation
// forces a chapter boundary per section. The heading line is the
// section's own first heading when it already matches ingest's
// heading pattern ("Chapter 1. ..."), otherwise "Chapter N. <title>"
// with the section title, otherwise "Chapter N". Section titles come
// deterministically from the first h1-h6 heading in the document
// body, else the XHTML <title> when it differs from the book title,
// else none.
//
// Edition identity is explicit: Result.EditionHash (and
// Document.EditionHash) is the SHA-256 hex of the archive bytes,
// matching the hash the store computes over a stored EPUB original.
// Metadata carries OPF dc:title/creator/identifier/language.
//
// Rejected archives (no partial result): missing PK\x03\x04 magic
// at offset 0, traversal or non-normalized entry names, duplicate
// entries, unsupported compression, encrypted entries or
// META-INF/encryption.xml, a mimetype entry that is missing, not
// first, not stored uncompressed, or mismatched, missing
// container/OPF or dangling spine references, external resources in
// spine documents or spine manifest items, fixed-layout
// (pre-paginated) packages, and anything over the size caps below.
// External *hyperlinks* (<a href>) and external non-spine manifest
// items (images, fonts) are not fetched and do not reject the book.
// Part/Volume-only spine sections are kept as volume headings
// (they consume no chapter number) so volume ranges and their
// anchors survive; volume intro text before the first chapter
// heading stays in the volume range as prologue text, exactly as
// plain-text ingest treats a volume preamble. A chapter-heading-
// only section likewise keeps its heading line as its chunk.
package epub

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/nrynss/sagabreaker/internal/ingest"
)

// Size caps. Defaults align with the HTTP plain-text limit
// (internal/httpapi.MaxTextBytes, 50 MB): an EPUB whose extracted
// text would exceed the text limit is declined, never truncated.
const (
	// MaxArchiveBytes bounds the compressed archive.
	MaxArchiveBytes = 50 << 20
	// MaxEntries bounds the number of ZIP entries.
	MaxEntries = 1024
	// MaxFileBytes bounds any single entry, declared and as read.
	MaxFileBytes = 50 << 20
	// MaxTotalExpandedBytes bounds the sum of declared uncompressed
	// sizes over all entries. Only the entries that are read take memory.
	MaxTotalExpandedBytes = 100 << 20
	// MaxExtractedBytes bounds the synthesized text fed to ingest.
	MaxExtractedBytes = 50 << 20
	// MaxExpansionRatio bounds total expanded bytes per archive byte
	// once the expanded total exceeds expansionRatioMinBytes.
	MaxExpansionRatio = 100
	// MaxMetadataRunes truncates each OPF metadata field.
	MaxMetadataRunes = 512
)

const expansionRatioMinBytes = 1 << 20

var (
	// ErrNotEPUB: not a ZIP archive, or mimetype entry missing/wrong.
	ErrNotEPUB = errors.New("epub: not an EPUB archive")
	// ErrMalformed: structurally broken archive, container, OPF or
	// spine document (including traversal and duplicate entries).
	ErrMalformed = errors.New("epub: malformed archive")
	// ErrTooLarge: a size cap in Options was exceeded.
	ErrTooLarge = errors.New("epub: size limit exceeded")
	// ErrExternal: a spine item or spine-document resource reference
	// points outside the archive.
	ErrExternal = errors.New("epub: external resource")
	// ErrProtected: encrypted entries or META-INF/encryption.xml.
	ErrProtected = errors.New("epub: protected content")
	// ErrUnsupported: well-formed EPUB using a feature this importer
	// declines (compression method, fixed layout, declared encoding).
	ErrUnsupported = errors.New("epub: unsupported content")
)

// Metadata is the OPF edition identity. Fields are whitespace
// collapsed and truncated to MaxMetadataRunes.
type Metadata struct {
	Title      string
	Creator    string
	Identifier string
	Language   string
}

// Section is one kept spine document and its anchor in the extracted
// text. Range covers the section's synthetic heading line through
// its last paragraph (separators excluded), in Result.Text offsets
// (the same source ingest.Document ranges use). SpineIndex is the
// zero-based position of the itemref in the OPF spine, counting
// skipped itemrefs, so dropped front matter does not renumber the
// original anchors.
type Section struct {
	SpineIndex int
	IDRef      string
	Href       string // resolved archive path
	Title      string // heading/title text, "" when synthesized only
	Range      ingest.Range
}

// Result is the pure extraction outcome. Document.EditionHash is the
// SHA-256 of the archive bytes; Document chapters/ranges address
// Text, which is exactly the string Document was built from.
type Result struct {
	Metadata    Metadata
	EditionHash string
	ArchiveSize int
	Text        string
	Sections    []Section
	Document    *ingest.Document
}

// Options overrides the default caps. A field <= 0 means the
// package default above.
type Options struct {
	MaxArchiveBytes       int64
	MaxEntries            int
	MaxFileBytes          int64
	MaxTotalExpandedBytes int64
	MaxExtractedBytes     int64
	MaxExpansionRatio     int64
}

func (o Options) withDefaults() Options {
	if o.MaxArchiveBytes <= 0 {
		o.MaxArchiveBytes = MaxArchiveBytes
	}
	if o.MaxEntries <= 0 {
		o.MaxEntries = MaxEntries
	}
	if o.MaxFileBytes <= 0 {
		o.MaxFileBytes = MaxFileBytes
	}
	if o.MaxTotalExpandedBytes <= 0 {
		o.MaxTotalExpandedBytes = MaxTotalExpandedBytes
	}
	if o.MaxExtractedBytes <= 0 {
		o.MaxExtractedBytes = MaxExtractedBytes
	}
	if o.MaxExpansionRatio <= 0 {
		o.MaxExpansionRatio = MaxExpansionRatio
	}
	return o
}

// IsEPUB reports whether data starts with the PK\x03\x04 local-file
// magic Parse requires at offset 0. It is a dispatch hint for
// callers that store originals (text vs EPUB), not a validation:
// arbitrary archives starting with those bytes still fail Parse.
func IsEPUB(data []byte) bool {
	return bytes.HasPrefix(data, []byte("PK\x03\x04"))
}

// Parse extracts archive with the default caps.
func Parse(archive []byte) (*Result, error) { return ParseWithOptions(archive, Options{}) }

// ParseWithOptions extracts archive. It never writes files and never
// accesses the network; on error the result is nil.
func ParseWithOptions(archive []byte, opts Options) (*Result, error) {
	opts = opts.withDefaults()
	if int64(len(archive)) > opts.MaxArchiveBytes {
		return nil, fmt.Errorf("%w: archive is %d bytes, limit %d", ErrTooLarge, len(archive), opts.MaxArchiveBytes)
	}
	if len(archive) == 0 {
		return nil, fmt.Errorf("%w: empty input", ErrNotEPUB)
	}
	if !bytes.HasPrefix(archive, []byte("PK\x03\x04")) {
		// Reject self-extracting/junk-prefixed archives outright;
		// zip.Reader would otherwise locate the directory at a
		// nonzero base offset.
		return nil, fmt.Errorf("%w: missing PK\\x03\\x04 magic at offset 0", ErrNotEPUB)
	}
	arc, err := openArchive(archive, opts)
	if err != nil {
		return nil, err
	}
	// Encryption metadata rejects the whole archive before any
	// spine content is trusted.
	for name := range arc.files {
		if strings.EqualFold(name, "META-INF/encryption.xml") {
			return nil, fmt.Errorf("%w: encryption.xml present", ErrProtected)
		}
	}
	if arc.firstName != "mimetype" || arc.firstDir {
		return nil, fmt.Errorf("%w: mimetype entry is not the first entry in the archive", ErrMalformed)
	}
	if !arc.firstStored {
		return nil, fmt.Errorf("%w: mimetype entry must be stored uncompressed", ErrMalformed)
	}
	mimetype, ok := arc.files["mimetype"]
	if !ok {
		return nil, fmt.Errorf("%w: missing mimetype entry", ErrNotEPUB)
	}
	mimeBytes, err := arc.read(mimetype, opts)
	if err != nil {
		return nil, err
	}
	if got := strings.TrimRight(string(mimeBytes), "\r\n"); got != "application/epub+zip" {
		return nil, fmt.Errorf("%w: mimetype entry is %q", ErrNotEPUB, truncForError(got))
	}
	containerBytes, err := arc.readNamed("META-INF/container.xml", opts)
	if err != nil {
		return nil, err
	}
	rootfile, err := parseContainer(containerBytes)
	if err != nil {
		return nil, err
	}
	opf, err := arc.readNamed(rootfile, opts)
	if err != nil {
		return nil, err
	}
	pkg, err := parsePackage(opf, dirOf(rootfile))
	if err != nil {
		return nil, err
	}
	if pkg.fixedLayout {
		return nil, fmt.Errorf("%w: fixed-layout (pre-paginated) packages are not imported", ErrUnsupported)
	}

	var chunks []string
	var sections []Section
	seq := 0
	var extractedLen int64
	for i, ref := range pkg.spine {
		item, ok := pkg.manifest[ref.IDRef]
		if !ok {
			return nil, fmt.Errorf("%w: spine itemref %q has no manifest item", ErrMalformed, ref.IDRef)
		}
		if pkg.guideSkips(item) {
			continue
		}
		if item.external {
			return nil, fmt.Errorf("%w: spine item %q references an external resource", ErrExternal, ref.IDRef)
		}
		if ref.linearNo || item.hasProperty("nav") || item.hasProperty("title-page") {
			continue
		}
		strict, isDoc := documentStrictness(item.mediaType)
		if !isDoc {
			continue // non-document spine item (cover, image, ...): no text
		}
		file, ok := arc.files[item.href]
		if !ok {
			return nil, fmt.Errorf("%w: spine document %q is missing from the archive", ErrMalformed, item.href)
		}
		raw, err := arc.read(file, opts)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(raw) {
			return nil, fmt.Errorf("%w: spine document %q is not valid UTF-8", ErrMalformed, item.href)
		}
		ext, err := extractXHTML(raw, strict)
		if err != nil {
			return nil, err
		}
		if isContentsTitle(ext.headingText) || (ext.headingText == "" && isContentsTitle(ext.docTitle)) {
			continue
		}
		body := ext.bodyBlocks()
		bodyText := strings.Join(body, "\n\n")
		title := sectionTitle(ext, pkg.metadata.Title)
		isVolume := volumePattern.MatchString(title)
		if strings.TrimSpace(bodyText) == "" && !isVolume && !chapterHeadingPattern.MatchString(title) {
			continue // blank or cover-only section carries no text
		}
		var chunk string
		if isVolume {
			// Part/Volume/Book sections are not chapters: emit the
			// heading line itself (alone, or above its intro text)
			// so ingest creates the volume, keep the section
			// anchor, and consume no chapter sequence number.
			chunk = title
			if strings.TrimSpace(bodyText) != "" {
				chunk += "\n\n" + bodyText
			}
		} else {
			seq++
			_, headingLine := sectionHeading(seq, ext, pkg.metadata.Title)
			if strings.TrimSpace(bodyText) == "" {
				chunk = headingLine // chapter-heading-only section
			} else {
				chunk = headingLine + "\n\n" + bodyText
			}
		}
		sections = append(sections, Section{SpineIndex: i, IDRef: ref.IDRef, Href: item.href, Title: title})
		chunks = append(chunks, chunk)
		extractedLen += int64(len(chunk)) + 2 // "\n\n" separator
		if extractedLen > opts.MaxExtractedBytes {
			return nil, fmt.Errorf("%w: extracted text exceeds %d bytes", ErrTooLarge, opts.MaxExtractedBytes)
		}
	}
	if len(sections) == 0 {
		return nil, fmt.Errorf("%w: %w: no readable spine text", ErrMalformed, ingest.ErrEmpty)
	}
	text := strings.Join(chunks, "\n\n") + "\n"
	if int64(len(text)) > opts.MaxExtractedBytes {
		return nil, fmt.Errorf("%w: extracted text exceeds %d bytes", ErrTooLarge, opts.MaxExtractedBytes)
	}
	doc, err := ingest.Paste(text)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	offset := 0
	for i := range sections {
		sections[i].Range = ingest.Range{Start: offset, End: offset + len(chunks[i])}
		offset += len(chunks[i]) + 2 // "\n\n" separator
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(archive))
	doc.EditionHash = digest
	return &Result{
		Metadata:    pkg.metadata,
		EditionHash: digest,
		ArchiveSize: len(archive),
		Text:        text,
		Sections:    sections,
		Document:    doc,
	}, nil
}

// documentStrictness reports whether a manifest media type is a spine
// text document and whether it must parse as well-formed XML.
// Parameters after ";" are stripped before comparison.
// application/xhtml+xml requires well-formed XML; text/html is
// tokenized leniently (HTML void elements, unmatched tags).
func documentStrictness(mediaType string) (strict, isDoc bool) {
	mt := mediaType
	if i := strings.Index(mt, ";"); i >= 0 {
		mt = mt[:i]
	}
	switch strings.ToLower(strings.TrimSpace(mt)) {
	case "application/xhtml+xml":
		return true, true
	case "text/html":
		return false, true
	}
	return false, false
}

func dirOf(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i]
	}
	return ""
}

func truncForError(s string) string {
	if len(s) > 64 {
		return s[:64] + "..."
	}
	return s
}

// volumePattern matches ingest's non-chapter headings (Part,
// Volume, Book). Keep in sync with headingPattern in xhtml.go.
var volumePattern = regexp.MustCompile(`(?i)^(part|volume|book)[ \t]+([0-9]+|[ivxlcdm]+|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve)\b(?:[.:—–-].*|[ \t]+[-–—].*)?$`)

// chapterHeadingPattern matches ingest's chapter headings only.
var chapterHeadingPattern = regexp.MustCompile(`(?i)^chapter[ \t]+([0-9]+|[ivxlcdm]+|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve)\b(?:[.:—–-].*|[ \t]+[-–—].*)?$`)

func sectionTitle(ext extracted, bookTitle string) string {
	if ext.headingText != "" {
		return ext.headingText
	}
	if ext.docTitle != "" && !strings.EqualFold(ext.docTitle, bookTitle) {
		return ext.docTitle
	}
	return ""
}

// sectionHeading picks the section title and the synthetic heading
// line that forces ingest segmentation at this section.
func sectionHeading(seq int, ext extracted, bookTitle string) (title, line string) {
	title = sectionTitle(ext, bookTitle)
	switch {
	case headingPattern.MatchString(title):
		return title, title
	case title != "":
		return title, fmt.Sprintf("Chapter %d. %s", seq, title)
	default:
		return "", fmt.Sprintf("Chapter %d", seq)
	}
}

func isContentsTitle(s string) bool {
	switch strings.ToLower(collapseLine(s)) {
	case "contents", "table of contents":
		return true
	}
	return false
}

// collapseLine collapses every whitespace run (including NBSP) to one
// space and trims, for titles and metadata.
func collapseLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func capMetadata(s string) string {
	s = collapseLine(s)
	if utf8.RuneCountInString(s) <= MaxMetadataRunes {
		return s
	}
	out := make([]byte, 0, len(s))
	n := 0
	for _, r := range s {
		if n == MaxMetadataRunes {
			break
		}
		out = utf8.AppendRune(out, r)
		n++
	}
	return string(out)
}
