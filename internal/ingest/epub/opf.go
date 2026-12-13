package epub

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

type manifestItem struct {
	id         string
	href       string // resolved archive path; "" when external
	rawHref    string // manifest href as written (trimmed)
	mediaType  string
	properties map[string]bool
	external   bool
}

func (m manifestItem) hasProperty(p string) bool { return m.properties[p] }

// guideSkips reports whether the toc/title-page guide references
// this item. Internal guide targets match the resolved path;
// external guide targets match the manifest href as written, so an
// externally-hosted contents page is skipped consistently instead
// of surfacing as a duplicate chapter (or an external rejection).
func (p *opfPackage) guideSkips(item manifestItem) bool {
	for _, typ := range []string{"toc", "title-page"} {
		gv, ok := p.guide[typ]
		if !ok {
			continue
		}
		if isExternalRef(gv) {
			if strings.EqualFold(gv, item.rawHref) {
				return true
			}
		} else if gv == item.href {
			return true
		}
	}
	return false
}

type spineRef struct {
	IDRef    string
	linearNo bool
}

type opfPackage struct {
	metadata    Metadata
	manifest    map[string]manifestItem
	spine       []spineRef
	guide       map[string]string // guide type -> resolved href, or raw href when external
	fixedLayout bool
}

// parseContainer reads META-INF/container.xml and returns the chosen
// rootfile (OPF) archive path: the first rootfile whose media type is
// a package document, else the first rootfile.
func parseContainer(data []byte) (string, error) {
	dec := newXMLDecoder(bytes.NewReader(data), true)
	var candidates []string
	var stack []string
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", xmlErr(err, "container.xml")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			if local == "rootfile" {
				full := attrValue(t.Attr, "full-path")
				media := attrValue(t.Attr, "media-type")
				if full != "" {
					if strings.EqualFold(strings.TrimSpace(media), "application/oebps-package+xml") {
						return validateEntryPath(full, "container rootfile")
					}
					candidates = append(candidates, full)
				}
			}
			stack = append(stack, local)
			if len(stack) > maxNestingDepth {
				return "", fmt.Errorf("%w: container.xml nested deeper than %d elements", ErrMalformed, maxNestingDepth)
			}
		case xml.EndElement:
			stack = popTo(stack, strings.ToLower(t.Name.Local))
		}
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("%w: container.xml has no rootfile", ErrMalformed)
	}
	return validateEntryPath(candidates[0], "container rootfile")
}

// validateEntryPath applies the entry-name rules to a path taken from
// XML (container full-path): clean, relative, inside the archive.
func validateEntryPath(p, what string) (string, error) {
	clean, isDir, err := validateEntryName(p)
	if err != nil {
		return "", fmt.Errorf("%w in %s %q", err, what, p)
	}
	if isDir {
		return "", fmt.Errorf("%w: %s %q names a directory", ErrMalformed, what, p)
	}
	return clean, nil
}

// parsePackage reads the OPF package document located in baseDir.
// Manifest hrefs are resolved against baseDir now; external hrefs are
// recorded, not fetched, and rejected later only when spine-used.
func parsePackage(data []byte, baseDir string) (*opfPackage, error) {
	pkg := &opfPackage{
		manifest: make(map[string]manifestItem),
		guide:    make(map[string]string),
	}
	dec := newXMLDecoder(bytes.NewReader(data), true)
	var stack []string
	capture := "" // metadata text element being captured
	var captureBuf strings.Builder
	layoutCapture := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, xmlErr(err, "OPF package document")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			parent := ""
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			switch {
			case local == "meta" && parent == "metadata":
				if strings.EqualFold(strings.TrimSpace(attrValue(t.Attr, "name")), "rendition:layout") &&
					strings.EqualFold(strings.TrimSpace(attrValue(t.Attr, "content")), "pre-paginated") {
					pkg.fixedLayout = true
				}
				if strings.EqualFold(strings.TrimSpace(attrValue(t.Attr, "property")), "rendition:layout") {
					layoutCapture = true
					captureBuf.Reset()
				}
			case local == "item" && parent == "manifest":
				item, err := parseManifestItem(t, baseDir)
				if err != nil {
					return nil, err
				}
				if _, dup := pkg.manifest[item.id]; dup {
					return nil, fmt.Errorf("%w: duplicate manifest id %q", ErrMalformed, item.id)
				}
				pkg.manifest[item.id] = item
			case local == "itemref" && parent == "spine":
				idref := attrValue(t.Attr, "idref")
				if idref == "" {
					return nil, fmt.Errorf("%w: spine itemref without idref", ErrMalformed)
				}
				pkg.spine = append(pkg.spine, spineRef{IDRef: idref,
					linearNo: strings.EqualFold(strings.TrimSpace(attrValue(t.Attr, "linear")), "no")})
			case local == "reference" && parent == "guide":
				typ, href := strings.ToLower(strings.TrimSpace(attrValue(t.Attr, "type"))), attrValue(t.Attr, "href")
				if typ != "" && href != "" {
					if resolved, external, rerr := resolveHref(baseDir, href); rerr == nil {
						value := resolved
						if external {
							value = strings.TrimSpace(href)
						}
						if _, exists := pkg.guide[typ]; !exists {
							pkg.guide[typ] = value
						}
					}
				}
			case parent == "metadata" && isMetadataField(local):
				capture = local
				captureBuf.Reset()
			}
			stack = append(stack, local)
			if len(stack) > maxNestingDepth {
				return nil, fmt.Errorf("%w: OPF package document nested deeper than %d elements", ErrMalformed, maxNestingDepth)
			}
		case xml.CharData:
			if capture != "" || layoutCapture {
				captureBuf.WriteString(string(t))
			}
		case xml.EndElement:
			local := strings.ToLower(t.Name.Local)
			if layoutCapture && local == "meta" {
				if strings.EqualFold(strings.TrimSpace(captureBuf.String()), "pre-paginated") {
					pkg.fixedLayout = true
				}
				layoutCapture = false
			}
			if capture != "" && local == capture {
				setMetadata(&pkg.metadata, capture, captureBuf.String())
				capture = ""
			}
			stack = popTo(stack, local)
		}
	}
	if len(pkg.spine) == 0 {
		return nil, fmt.Errorf("%w: OPF spine is empty", ErrMalformed)
	}
	return pkg, nil
}

func parseManifestItem(t xml.StartElement, baseDir string) (manifestItem, error) {
	id := attrValue(t.Attr, "id")
	href := attrValue(t.Attr, "href")
	if id == "" {
		return manifestItem{}, fmt.Errorf("%w: manifest item without id", ErrMalformed)
	}
	if href == "" {
		return manifestItem{}, fmt.Errorf("%w: manifest item %q without href", ErrMalformed, id)
	}
	resolved, external, err := resolveHref(baseDir, href)
	if err != nil {
		return manifestItem{}, err
	}
	item := manifestItem{
		id:         id,
		href:       resolved,
		rawHref:    strings.TrimSpace(href),
		mediaType:  strings.TrimSpace(attrValue(t.Attr, "media-type")),
		properties: make(map[string]bool),
		external:   external,
	}
	for _, p := range strings.Fields(attrValue(t.Attr, "properties")) {
		item.properties[strings.ToLower(strings.TrimSpace(p))] = true
	}
	return item, nil
}

func isMetadataField(local string) bool {
	switch local {
	case "title", "creator", "identifier", "language":
		return true
	}
	return false
}

func setMetadata(m *Metadata, field, value string) {
	value = capMetadata(value)
	if value == "" {
		return
	}
	switch field {
	case "title":
		if m.Title == "" {
			m.Title = value
		}
	case "creator":
		if m.Creator == "" {
			m.Creator = value
		}
	case "identifier":
		if m.Identifier == "" {
			m.Identifier = value
		}
	case "language":
		if m.Language == "" {
			m.Language = value
		}
	}
}

func attrValue(attrs []xml.Attr, local string) string {
	for _, a := range attrs {
		if strings.EqualFold(a.Name.Local, local) {
			return a.Value
		}
	}
	return ""
}

func popTo(stack []string, local string) []string {
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i] == local {
			return stack[:i]
		}
	}
	return stack
}
