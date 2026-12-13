// Package export renders a small, caller-selected relationship graph
// as deterministic Mermaid text (T7.3).
//
// ExportMermaid is a pure function of plain nodes and edges: the
// caller supplies the visible node set for the current reading scope
// (for example the scoped cast from an atlas RelationsView fold) and
// the exporter validates every node and edge endpoint against that
// set. A node or endpoint outside the visible set is refused with
// ErrUnknownNode — the exporter never looks a name up anywhere beyond
// the nodes it was handed, so a hidden character cannot leak into an
// export through an edge. There is deliberately no HTTP route yet:
// a server endpoint would take its visible set from the caller's
// session scope exactly as this package takes it from its caller.
//
// Output is byte-for-byte deterministic: nodes and edges are sorted
// by their stable IDs (never by label), mutual edges are canonicalised
// to ID order, exact duplicate edges collapse, and repeated exports
// of the same graph — in any input order — produce identical bytes.
//
// Labels are data, never syntax. Every node label and edge kind is
// emitted inside double quotes after escaping the characters that
// could break out of the quoted string or inject Mermaid syntax:
// quotes, backslashes, newlines and other control characters are
// removed or entity-encoded, as are [, ], {, }, |, ;, `, %, # and
// angle brackets. A label containing a Mermaid directive such as
// %%{init: ...}%% therefore renders as inert text. Node aliases are
// readable slugs derived from the node's display label (see NodeID),
// with a hash fallback for label-less nodes and deterministic
// collision suffixes in stable-ID order.
package export

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Size bounds for an exported graph. Export is for small graphs:
// beyond the hard caps ExportMermaid refuses with ErrTooLarge rather
// than emitting an unwieldy diagram. The warning thresholds are
// advisory — callers should warn the reader before exporting a graph
// above them (see Warning).
const (
	MaxNodes  = 40
	MaxEdges  = 80
	WarnNodes = 25
	WarnEdges = 60

	// MaxNodeIDBytes bounds a stable ID accepted for export.
	MaxNodeIDBytes = 256

	DirectionDirected = "directed"
	DirectionMutual   = "mutual"
)

var (
	// ErrTooLarge refuses a graph above MaxNodes/MaxEdges.
	ErrTooLarge = errors.New("export: graph too large")
	// ErrUnknownNode refuses a node or edge endpoint outside the
	// caller's visible set.
	ErrUnknownNode = errors.New("export: node not in visible set")
	// ErrInvalidNode refuses an empty or over-long node ID.
	ErrInvalidNode = errors.New("export: invalid node")
	// ErrDuplicateNode refuses two nodes sharing one ID.
	ErrDuplicateNode = errors.New("export: duplicate node")
	// ErrInvalidEdge refuses a malformed edge (self-edge, or a
	// direction outside the directed/mutual vocabulary).
	ErrInvalidEdge = errors.New("export: invalid edge")
)

// Node is one visible graph node: a stable ID plus its display label
// at the caller's scope. Label may be empty, in which case the ID is
// shown instead.
type Node struct {
	ID    string
	Label string
}

// Edge is one relationship between two node IDs. Direction is
// DirectionDirected (From points at To) or DirectionMutual (the pair
// is unordered and rendered undirected). Kind is a display label for
// the edge; empty renders an unlabelled edge.
type Edge struct {
	From      string
	To        string
	Kind      string
	Direction string
}

// Graph is a selected relationship graph. Nodes is the visible set
// for this export; see ExportMermaid.
type Graph struct {
	Nodes []Node
	Edges []Edge
}

// Warning returns an advisory message when a graph of the given size
// exceeds the small-graph thresholds, or "" when it does not. It is
// purely a function of the counts and never refuses: ExportMermaid
// enforces the hard caps separately.
func Warning(nodeCount, edgeCount int) string {
	if nodeCount <= WarnNodes && edgeCount <= WarnEdges {
		return ""
	}
	return fmt.Sprintf("Large graph: %d nodes, %d edges — keep exported graphs small (at or below %d nodes and %d edges).",
		nodeCount, edgeCount, WarnNodes, WarnEdges)
}

// EscapeLabel renders a display label safe to place inside a quoted
// Mermaid string: control characters (including newlines, tabs and
// the C1 range, via unicode.IsControl) become spaces, bidi controls
// (U+202A–U+202E, U+2066–U+2069, U+200E, U+200F) are stripped
// entirely (ZWJ U+200D is kept), and the characters that could
// terminate the quote or inject syntax are replaced with Mermaid
// entity codes. The web mirror implements identical rules.
func EscapeLabel(label string) string {
	var b strings.Builder
	b.Grow(len(label))
	for _, r := range label {
		if r == utf8.RuneError {
			// Invalid UTF-8 bytes decode to RuneError; emit the
			// replacement char so output stays valid UTF-8.
			b.WriteRune(unicode.ReplacementChar)
			continue
		}
		if (r >= '\u202a' && r <= '\u202e') ||
			(r >= '\u2066' && r <= '\u2069') ||
			r == '\u200e' || r == '\u200f' {
			continue
		}
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			b.WriteByte(' ')
			continue
		}
		switch r {
		case '"':
			b.WriteString("#quot;")
		case '\\':
			b.WriteString("#92;")
		case '#':
			b.WriteString("#35;")
		case '%':
			b.WriteString("#37;")
		case '`':
			b.WriteString("#96;")
		case '[':
			b.WriteString("#91;")
		case ']':
			b.WriteString("#93;")
		case '{':
			b.WriteString("#123;")
		case '}':
			b.WriteString("#125;")
		case '|':
			b.WriteString("#124;")
		case ';':
			b.WriteString("#59;")
		case '<':
			b.WriteString("#60;")
		case '>':
			b.WriteString("#62;")
		case '&':
			b.WriteString("#38;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// NodeID maps a node to its base Mermaid-safe alias (T9.3): a slug
// of its display label — ASCII-lowercased, runs of characters
// outside [a-z0-9_] collapsed to one "_", leading/trailing "_"
// trimmed — prefixed with "n_". A blank label falls back to the
// stable ID as the slug source (mirroring the rendered label). When
// the slug is empty the alias is "n_" plus the first 8 hex chars of
// the SHA-256 of the stable ID. NodeID alone is not injective:
// ExportMermaid resolves collisions between base aliases with
// deterministic "_2", "_3", … suffixes in sorted stable-ID order.
func NodeID(id, label string) string {
	effective := label
	if strings.TrimSpace(effective) == "" {
		effective = id
	}
	var b strings.Builder
	b.Grow(len(effective) + 2)
	b.WriteString("n_")
	pendingSep := true
	for _, r := range effective {
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			if pendingSep && b.Len() > 2 {
				b.WriteByte('_')
			}
			b.WriteRune(r)
			pendingSep = false
		} else {
			pendingSep = true
		}
	}
	slug := strings.Trim(b.String()[2:], "_")
	if slug == "" {
		sum := sha256.Sum256([]byte(id))
		return fmt.Sprintf("n_%x", sum[:4])
	}
	return "n_" + slug
}

// ExportMermaid renders g as Mermaid flowchart text ("graph TD").
//
// visibleIDs is the caller's visible node set for the current scope:
// every node in g.Nodes and every edge endpoint must appear in it,
// otherwise ErrUnknownNode is returned and nothing is rendered.
// Graphs above MaxNodes nodes or MaxEdges edges (counted before
// duplicate-edge collapse) are refused with ErrTooLarge. The input
// slices are never mutated.
func ExportMermaid(g Graph, visibleIDs []string) (string, error) {
	if len(g.Nodes) > MaxNodes || len(g.Edges) > MaxEdges {
		return "", fmt.Errorf("%w: %d nodes, %d edges (max %d nodes, %d edges)",
			ErrTooLarge, len(g.Nodes), len(g.Edges), MaxNodes, MaxEdges)
	}
	visible := make(map[string]bool, len(visibleIDs))
	for _, id := range visibleIDs {
		visible[id] = true
	}

	nodes := make([]Node, len(g.Nodes))
	copy(nodes, g.Nodes)
	// Aliases are assigned in sorted stable-ID order so collision
	// suffixes ("_2", "_3", …) are deterministic across runs and
	// independent of input order.
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	alias := make(map[string]string, len(nodes))
	usedAlias := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		if n.ID == "" || len(n.ID) > MaxNodeIDBytes {
			return "", fmt.Errorf("%w: empty or over-long node ID", ErrInvalidNode)
		}
		if _, dup := alias[n.ID]; dup {
			return "", fmt.Errorf("%w: node ID repeated", ErrDuplicateNode)
		}
		if !visible[n.ID] {
			return "", fmt.Errorf("%w: node not in the caller's visible set", ErrUnknownNode)
		}
		base := NodeID(n.ID, n.Label)
		candidate := base
		for suffix := 2; usedAlias[candidate]; suffix++ {
			candidate = fmt.Sprintf("%s_%d", base, suffix)
		}
		usedAlias[candidate] = true
		alias[n.ID] = candidate
	}

	type canonEdge struct {
		from, to string // stable IDs, canonical order for mutual edges
		kind     string // sanitised kind label ("" = unlabelled)
		dir      string
	}
	edges := make([]canonEdge, 0, len(g.Edges))
	seen := make(map[canonEdge]bool, len(g.Edges))
	for _, e := range g.Edges {
		if e.Direction != DirectionDirected && e.Direction != DirectionMutual {
			return "", fmt.Errorf("%w: direction outside directed/mutual", ErrInvalidEdge)
		}
		if e.From == e.To {
			return "", fmt.Errorf("%w: edge relates a node to itself", ErrInvalidEdge)
		}
		if _, ok := alias[e.From]; !ok || !visible[e.From] {
			return "", fmt.Errorf("%w: edge starting node not in visible set", ErrUnknownNode)
		}
		if _, ok := alias[e.To]; !ok || !visible[e.To] {
			return "", fmt.Errorf("%w: edge ending node not in visible set", ErrUnknownNode)
		}
		ce := canonEdge{from: e.From, to: e.To, kind: EscapeLabel(e.Kind), dir: e.Direction}
		if ce.dir == DirectionMutual && ce.to < ce.from {
			ce.from, ce.to = ce.to, ce.from
		}
		if seen[ce] {
			continue
		}
		seen[ce] = true
		edges = append(edges, ce)
	}
	sort.Slice(edges, func(i, j int) bool {
		a, b := edges[i], edges[j]
		if a.from != b.from {
			return a.from < b.from
		}
		if a.to != b.to {
			return a.to < b.to
		}
		if a.kind != b.kind {
			return a.kind < b.kind
		}
		return a.dir < b.dir
	})

	var b strings.Builder
	b.WriteString("graph TD\n")
	for _, n := range nodes {
		label := n.Label
		if strings.TrimSpace(label) == "" {
			label = n.ID
		}
		b.WriteString("  ")
		b.WriteString(alias[n.ID])
		b.WriteString("[\"")
		b.WriteString(EscapeLabel(label))
		b.WriteString("\"]\n")
	}
	for _, e := range edges {
		b.WriteString("  ")
		b.WriteString(alias[e.from])
		if e.dir == DirectionDirected {
			b.WriteString(" -->")
		} else {
			b.WriteString(" ---")
		}
		if strings.TrimSpace(e.kind) != "" {
			b.WriteString("|\"")
			b.WriteString(e.kind)
			b.WriteString("\"|")
		}
		b.WriteByte(' ')
		b.WriteString(alias[e.to])
		b.WriteByte('\n')
	}
	return b.String(), nil
}
