package epub

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/url"
	"path"
	"strings"
)

// archive is a validated ZIP: entry names are clean in-archive slash
// paths, compression is store/deflate, nothing is encrypted, and the
// declared sizes already fit the caps. Actual reads are still
// bounded with LimitReader because headers can lie.
type archive struct {
	files map[string]*zip.File
	dirs  map[string]bool
	// First entry in central-directory order (EPUB requires the
	// mimetype entry there, stored uncompressed).
	firstName   string
	firstDir    bool
	firstStored bool
}

func openArchive(data []byte, opts Options) (*archive, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid zip archive: %v", ErrNotEPUB, err)
	}
	if len(zr.File) > opts.MaxEntries {
		return nil, fmt.Errorf("%w: %d entries, limit %d", ErrTooLarge, len(zr.File), opts.MaxEntries)
	}
	arc := &archive{files: make(map[string]*zip.File, len(zr.File)), dirs: make(map[string]bool)}
	var totalExpanded int64
	for i, f := range zr.File {
		name, isDir, err := validateEntryName(f.Name)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			arc.firstName, arc.firstDir, arc.firstStored = name, isDir, f.Method == zip.Store
		}
		if f.Flags&0x41 != 0 { // bit 0 traditional, bit 6 strong encryption
			return nil, fmt.Errorf("%w: entry %q is encrypted", ErrProtected, name)
		}
		if f.Method != zip.Store && f.Method != zip.Deflate {
			return nil, fmt.Errorf("%w: entry %q uses unsupported compression method %d", ErrUnsupported, name, f.Method)
		}
		if _, dup := arc.files[name]; dup || arc.dirs[name] {
			return nil, fmt.Errorf("%w: duplicate entry %q", ErrMalformed, name)
		}
		declared := f.UncompressedSize64
		if declared > uint64(opts.MaxFileBytes) {
			return nil, fmt.Errorf("%w: entry %q declares %d bytes, limit %d", ErrTooLarge, name, declared, opts.MaxFileBytes)
		}
		if declared > uint64(opts.MaxTotalExpandedBytes)-uint64(totalExpanded) {
			return nil, fmt.Errorf("%w: expanded entries exceed %d bytes", ErrTooLarge, opts.MaxTotalExpandedBytes)
		}
		totalExpanded += int64(declared)
		if isDir {
			arc.dirs[name] = true
			continue
		}
		arc.files[name] = f
	}
	if totalExpanded > expansionRatioMinBytes && totalExpanded > opts.MaxExpansionRatio*int64(len(data)) {
		return nil, fmt.Errorf("%w: expanded %d bytes from a %d-byte archive exceeds ratio %d", ErrTooLarge, totalExpanded, len(data), opts.MaxExpansionRatio)
	}
	return arc, nil
}

func (a *archive) readNamed(name string, opts Options) ([]byte, error) {
	f, ok := a.files[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q is missing from the archive", ErrMalformed, name)
	}
	return a.read(f, opts)
}

// read pulls one entry under a hard byte limit. The ZIP reader's own
// checksum verification runs during the read; a size mismatch with
// the header is malformed input, not a silent truncation.
func (a *archive) read(f *zip.File, opts Options) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: cannot open entry %q: %v", ErrMalformed, f.Name, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, opts.MaxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read entry %q: %v", ErrMalformed, f.Name, err)
	}
	if int64(len(data)) > opts.MaxFileBytes {
		return nil, fmt.Errorf("%w: entry %q exceeds %d bytes as read", ErrTooLarge, f.Name, opts.MaxFileBytes)
	}
	if uint64(len(data)) != f.UncompressedSize64 {
		return nil, fmt.Errorf("%w: entry %q read %d bytes, header declares %d", ErrMalformed, f.Name, len(data), f.UncompressedSize64)
	}
	return data, nil
}

// validateEntryName accepts only clean, relative, slash-separated
// paths: no backslashes, no leading slash, no "." or ".." segments
// (path.Clean must be a no-op), no control characters. Traversal is
// rejected outright; nothing is ever rewritten to a safe path.
func validateEntryName(name string) (clean string, isDir bool, err error) {
	if name == "" {
		return "", false, fmt.Errorf("%w: empty entry name", ErrMalformed)
	}
	if strings.Contains(name, "\\") {
		return "", false, fmt.Errorf("%w: entry name %q contains a backslash", ErrMalformed, name)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return "", false, fmt.Errorf("%w: entry name %q contains a control character", ErrMalformed, name)
		}
	}
	isDir = strings.HasSuffix(name, "/")
	trimmed := strings.TrimSuffix(name, "/")
	if trimmed == "" || strings.HasPrefix(trimmed, "/") {
		return "", false, fmt.Errorf("%w: entry name %q is absolute or empty", ErrMalformed, name)
	}
	clean = path.Clean(trimmed)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false, fmt.Errorf("%w: entry name %q escapes the archive", ErrMalformed, name)
	}
	if clean != trimmed {
		return "", false, fmt.Errorf("%w: entry name %q is not a normalized path", ErrMalformed, name)
	}
	return clean, isDir, nil
}

// resolveHref resolves a package-relative href (manifest, guide)
// against baseDir (the OPF directory, "" for the archive root). It
// reports external=true when the reference carries a scheme or is
// protocol-relative; callers decide whether that rejects the book.
// The resolved path must stay inside the archive root.
func resolveHref(baseDir, href string) (resolved string, external bool, err error) {
	if isExternalRef(href) {
		return "", true, nil
	}
	ref := strings.TrimSpace(href)
	if i := strings.Index(ref, "#"); i >= 0 {
		ref = ref[:i]
	}
	if ref == "" {
		return "", false, fmt.Errorf("%w: empty file reference %q", ErrMalformed, href)
	}
	if strings.Contains(ref, "?") {
		return "", false, fmt.Errorf("%w: file reference %q contains a query", ErrMalformed, href)
	}
	unescaped, uerr := url.PathUnescape(ref)
	if uerr != nil {
		return "", false, fmt.Errorf("%w: file reference %q is not valid percent-encoding", ErrMalformed, href)
	}
	if strings.Contains(unescaped, "\\") {
		return "", false, fmt.Errorf("%w: file reference %q contains a backslash", ErrMalformed, href)
	}
	if strings.ContainsAny(unescaped, "\x00\r\n") || strings.HasPrefix(unescaped, "/") {
		return "", false, fmt.Errorf("%w: file reference %q is absolute or contains controls", ErrMalformed, href)
	}
	joined := path.Clean(path.Join(baseDir, unescaped))
	if joined == "." || joined == ".." || strings.HasPrefix(joined, "../") {
		return "", false, fmt.Errorf("%w: file reference %q escapes the archive", ErrMalformed, href)
	}
	return joined, false, nil
}

// isExternalRef reports whether v is an absolute URI reference: a
// scheme (http:, https:, file:, data:, blob:, ...) or a
// protocol-relative //host reference. Relative paths, fragments and
// empty values are internal.
func isExternalRef(v string) bool {
	// URL consumers strip tab/CR/LF before scheme parsing; do the
	// same so obfuscated schemes cannot slip the check.
	t := strings.NewReplacer("\t", "", "\r", "", "\n", "").Replace(v)
	// URL parsers treat backslash as slash for special schemes (and
	// a leading \\ is protocol-relative), so classify on the
	// slash-normalized form: https\://host cannot slip past.
	t = strings.ReplaceAll(t, "\\", "/")
	t = strings.Trim(t, " ")
	if t == "" {
		return false
	}
	if strings.HasPrefix(t, "//") || strings.HasPrefix(t, "\\\\") {
		return true
	}
	if i := strings.Index(t, "://"); i > 0 {
		// Also catches backslash-doubled forms (https\://host)
		// whose normalized head ends in a slash.
		if isScheme(strings.TrimRight(t[:i], "/")) {
			return true
		}
	}
	for i := 0; i < len(t) && i <= 32; i++ {
		c := t[i]
		switch {
		case c == ':':
			return i > 0 && isScheme(t[:i])
		case c == '/' || c == '?' || c == '#':
			return false
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return false
}

func isScheme(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return len(s) > 0
}
