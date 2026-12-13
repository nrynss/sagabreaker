package export

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/atlas"
)

// fixtureGraph is the canonical small graph shared with the web
// mirror (web/src/lib/atlas/chronology): both implementations must
// render it byte-identically (expectedFixtureMermaid).
func fixtureGraph() Graph {
	return Graph{
		Nodes: []Node{
			{ID: "wren", Label: "Wren"},
			{ID: "mina", Label: "Mina"},
			{ID: "sana", Label: "Sana"},
		},
		Edges: []Edge{
			{From: "sana", To: "mina", Kind: "mentor", Direction: DirectionDirected},
			{From: "wren", To: "mina", Kind: "ally", Direction: DirectionMutual},
		},
	}
}

const expectedFixtureMermaid = "graph TD\n" +
	"  n_mina[\"Mina\"]\n" +
	"  n_sana[\"Sana\"]\n" +
	"  n_wren[\"Wren\"]\n" +
	"  n_mina ---|\"ally\"| n_wren\n" +
	"  n_sana -->|\"mentor\"| n_mina\n"

func fixtureVisible() []string { return []string{"mina", "sana", "wren"} }

func TestExportFixtureMatchesExpectedBytes(t *testing.T) {
	out, err := ExportMermaid(fixtureGraph(), fixtureVisible())
	if err != nil {
		t.Fatal(err)
	}
	if out != expectedFixtureMermaid {
		t.Fatalf("export mismatch:\n got %q\nwant %q", out, expectedFixtureMermaid)
	}
}

func TestExportDeterministicUnderShuffleAndRepeat(t *testing.T) {
	// Shuffled nodes/edges, and the mutual edge written wren->mina
	// in the fixture vs mina->wren here: canonical bytes must not
	// change.
	g := Graph{
		Nodes: []Node{{ID: "sana", Label: "Sana"}, {ID: "wren", Label: "Wren"}, {ID: "mina", Label: "Mina"}},
		Edges: []Edge{
			{From: "mina", To: "wren", Kind: "ally", Direction: DirectionMutual},
			{From: "sana", To: "mina", Kind: "mentor", Direction: DirectionDirected},
		},
	}
	first, err := ExportMermaid(g, fixtureVisible())
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		again, err := ExportMermaid(g, fixtureVisible())
		if err != nil {
			t.Fatal(err)
		}
		if again != first || again != expectedFixtureMermaid {
			t.Fatalf("repeat %d diverged:\n%q\nwant\n%q", i, again, expectedFixtureMermaid)
		}
	}
	// Input order untouched (pure function).
	if g.Nodes[0].ID != "sana" || g.Edges[0].From != "mina" {
		t.Fatalf("ExportMermaid mutated its input: %+v", g)
	}
}

func TestExportDirectedVsMutualAndKindlessEdges(t *testing.T) {
	g := Graph{
		Nodes: []Node{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}, {ID: "c", Label: "C"}},
		Edges: []Edge{
			{From: "b", To: "a", Kind: "", Direction: DirectionMutual},
			{From: "a", To: "c", Kind: "mentor", Direction: DirectionDirected},
			// Exact duplicate of the mutual edge after canonicalisation.
			{From: "a", To: "b", Kind: "", Direction: DirectionMutual},
		},
	}
	out, err := ExportMermaid(g, []string{"a", "b", "c"})
	if err != nil {
		t.Fatal(err)
	}
	want := "graph TD\n" +
		"  n_a[\"A\"]\n" +
		"  n_b[\"B\"]\n" +
		"  n_c[\"C\"]\n" +
		"  n_a --- n_b\n" +
		"  n_a -->|\"mentor\"| n_c\n"
	if out != want {
		t.Fatalf("got %q want %q", out, want)
	}
}

// quotedLabelRe extracts the single quoted label of a node line and
// fails the test if the line is not exactly one quoted label.
var quotedLabelRe = regexp.MustCompile(`^  n_[A-Za-z0-9_]+\["(.*)"\]$`)

func nodeLineLabel(t *testing.T, out, alias string) string {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if strings.HasPrefix(line, "  "+alias+"[") {
			m := quotedLabelRe.FindStringSubmatch(line)
			if m == nil {
				t.Fatalf("node line %q is not a single quoted label", line)
			}
			return m[1]
		}
	}
	t.Fatalf("no node line for alias %s in:\n%s", alias, out)
	return ""
}

func TestEscapeLabelKitchenSink(t *testing.T) {
	label := "  A \"quoted\" [x] {y} |pipe| ;semi; `tick` %%{init}%%\nnew\tline\\back#hash & amp <tag>  "
	want := "  A #quot;quoted#quot; #91;x#93; #123;y#125; #124;pipe#124; #59;semi#59; #96;tick#96; #37;#37;#123;init#125;#37;#37; new line#92;back#35;hash #38; amp #60;tag#62;  "
	if got := EscapeLabel(label); got != want {
		t.Fatalf("EscapeLabel:\n got %q\nwant %q", got, want)
	}
}

// TestEscapeLabelParityCases mirrors the shared Go↔TS cases in
// web mermaid.test.ts verbatim: C1 controls become spaces, U+0085
// is a control, U+FEFF passes through, bidi controls are stripped,
// and ZWJ (U+200D) survives so emoji sequences stay intact.
func TestEscapeLabelParityCases(t *testing.T) {
	cases := []struct{ label, want string }{
		{"A\u0080B\u009fC", "A B C"},
		{"A\u0085B", "A B"},
		{"A\uFEFFB", "A\uFEFFB"},
		{"evil\u202Etxet", "eviltxet"},
		{"x\u200ey\u200fz\u202a1\u2066g\u2069", "xyz1g"},
		{"👨\u200d👩\u200d👧", "👨\u200d👩\u200d👧"},
	}
	for _, tc := range cases {
		if got := EscapeLabel(tc.label); got != tc.want {
			t.Fatalf("EscapeLabel(%q) = %q, want %q", tc.label, got, tc.want)
		}
	}
	// Invalid UTF-8 bytes become U+FFFD (the TS mirror maps lone
	// surrogates to U+FFFD the same way).
	if got := EscapeLabel("A\xffB"); got != "A\ufffdB" {
		t.Fatalf("EscapeLabel(invalid) = %q, want %q", got, "A\ufffdB")
	}
}

func TestExportBlankFallbackGoTrimSpaceSemantics(t *testing.T) {
	// strings.TrimSpace uses White_Space: U+0085 and U+00A0-only
	// labels are blank (fall back to the ID), U+FEFF-only is not.
	g := Graph{
		Nodes: []Node{
			{ID: "mina", Label: "\u0085"},
			{ID: "wren", Label: "\uFEFF"},
			{ID: "sana", Label: "\u00A0"},
		},
		Edges: []Edge{
			{From: "mina", To: "wren", Kind: "\u00A0", Direction: DirectionMutual},
			{From: "sana", To: "mina", Kind: "\uFEFFx", Direction: DirectionDirected},
		},
	}
	out, err := ExportMermaid(g, []string{"mina", "wren", "sana"})
	if err != nil {
		t.Fatal(err)
	}
	if got := nodeLineLabel(t, out, "n_mina"); got != "mina" {
		t.Fatalf("U+0085-only label fallback = %q, want ID", got)
	}
	if got := nodeLineLabel(t, out, "n_sana"); got != "sana" {
		t.Fatalf("U+00A0-only label fallback = %q, want ID", got)
	}
	// Wren's FEFF-only label slugs to nothing, so its alias is the
	// hash fallback n_<sha256("wren")[:8]>.
	if got := nodeLineLabel(t, out, "n_b1e3c2ec"); got != "\uFEFF" {
		t.Fatalf("U+FEFF-only label = %q, want the FEFF itself", got)
	}
	if !strings.Contains(out, "  n_mina --- n_b1e3c2ec\n") {
		t.Fatalf("NBSP-only kind should render unlabelled:\n%s", out)
	}
	if !strings.Contains(out, "  n_sana -->|\"\uFEFFx\"| n_mina\n") {
		t.Fatalf("FEFF kind should render labelled:\n%s", out)
	}
}

func TestExportBidiStrippedAndZWJPreserved(t *testing.T) {
	g := Graph{Nodes: []Node{
		{ID: "mina", Label: "evil\u202Etxet"},
		{ID: "wren", Label: "crew 👨\u200d👩\u200d👧"},
	}}
	out, err := ExportMermaid(g, []string{"mina", "wren"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "\u202E") {
		t.Fatalf("bidi override survived export:\n%q", out)
	}
	if got := nodeLineLabel(t, out, "n_evil_txet"); got != "eviltxet" {
		t.Fatalf("bidi label = %q, want %q", got, "eviltxet")
	}
	if got := nodeLineLabel(t, out, "n_crew"); got != "crew 👨\u200d👩\u200d👧" {
		t.Fatalf("ZWJ emoji label = %q", got)
	}
}

func TestExportDedupeNULBearingIDs(t *testing.T) {
	// Parity probe for the TS dedupe key: struct keys (Go) keep
	// these two edges distinct across NUL-bearing IDs.
	g := Graph{
		Nodes: []Node{
			{ID: "a", Label: "A"},
			{ID: "c", Label: "C"},
			{ID: "b\x00c", Label: "BC"},
			{ID: "a\x00b", Label: "AB"},
		},
		Edges: []Edge{
			{From: "a", To: "b\x00c", Kind: "ally", Direction: DirectionMutual},
			{From: "a\x00b", To: "c", Kind: "ally", Direction: DirectionMutual},
		},
	}
	out, err := ExportMermaid(g, []string{"a", "c", "b\x00c", "a\x00b"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "n_a ---|\"ally\"| n_bc") {
		t.Fatalf("first NUL edge missing:\n%s", out)
	}
	if !strings.Contains(out, "n_ab ---|\"ally\"| n_c") {
		t.Fatalf("second NUL edge missing:\n%s", out)
	}
}

func TestExportEscapingBattery(t *testing.T) {
	cases := []struct {
		name  string
		label string
		// escaped is the exact expected content of the quoted label.
		escaped string
	}{
		{"directive injection", `%%{init: {"theme":"dark"}}%%`, `#37;#37;#123;init: #123;#quot;theme#quot;:#quot;dark#quot;#125;#125;#37;#37;`},
		{"quote breakout", `a" --x --> y`, `a#quot; --x --#62; y`},
		{"subgraph injection", "x\nsubgraph evil\nA[\"pwned\"]", `x subgraph evil A#91;#quot;pwned#quot;#93;`},
		{"linkStyle injection", "a;linkStyle 0 stroke:red", `a#59;linkStyle 0 stroke:red`},
		{"class directive", "a:::evil", `a:::evil`},
		{"carriage return newline", "one\r\ntwo\rthree", `one  two three`},
		{"unicode and emoji preserved", "Lúcia 🛶 — “Wren”", "Lúcia 🛶 — “Wren”"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := Graph{Nodes: []Node{{ID: "mina", Label: tc.label}}}
			out, err := ExportMermaid(g, []string{"mina"})
			if err != nil {
				t.Fatal(err)
			}
			// The alias is now the slug of the (attack) label itself,
			// so extract the single quoted label from the node line
			// whatever alias it carries.
			lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			m := quotedLabelRe.FindStringSubmatch(lines[1])
			if m == nil {
				t.Fatalf("node line %q is not a single quoted label:\n%s", lines[1], out)
			}
			if got := m[1]; got != tc.escaped {
				t.Fatalf("label:\n got %q\nwant %q\nfull:\n%s", got, tc.escaped, out)
			}
			// No directive, comment or statement breakout anywhere:
			// the raw label must not survive, and no line may start
			// a directive.
			if strings.Contains(out, "%%") {
				t.Fatalf("export contains a raw %% sequence:\n%s", out)
			}
			for _, line := range strings.Split(out, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "%%") {
					t.Fatalf("directive line in export: %q", line)
				}
			}
			if strings.Count(out, "\n") != 2 {
				t.Fatalf("export line count changed (header + 1 node):\n%s", out)
			}
		})
	}
}

func TestExportEdgeKindEscaped(t *testing.T) {
	g := Graph{
		Nodes: []Node{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}},
		Edges: []Edge{
			{From: "a", To: "b", Kind: "x\"| --> \n%%{init}%%", Direction: DirectionDirected},
		},
	}
	out, err := ExportMermaid(g, []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	wantLine := `  n_a -->|"x#quot;#124; --#62;  #37;#37;#123;init#125;#37;#37;"| n_b`
	if !strings.Contains(out, wantLine+"\n") {
		t.Fatalf("edge line missing:\n%s\nwant line %q", out, wantLine)
	}
	if strings.Contains(out, "%%") {
		t.Fatalf("export contains raw %%:\n%s", out)
	}
}

func TestExportLabelFallbackAndDuplicateLabels(t *testing.T) {
	g := Graph{Nodes: []Node{
		{ID: "mina", Label: "   "},
		{ID: "wren", Label: "Same Name"},
		{ID: "sana", Label: "Same Name"},
		{ID: "rue", Label: ""},
	}}
	out, err := ExportMermaid(g, []string{"mina", "wren", "sana", "rue"})
	if err != nil {
		t.Fatal(err)
	}
	if got := nodeLineLabel(t, out, "n_mina"); got != "mina" {
		t.Fatalf("blank label fallback = %q, want ID", got)
	}
	if got := nodeLineLabel(t, out, "n_rue"); got != "rue" {
		t.Fatalf("empty label fallback = %q, want ID", got)
	}
	// Duplicate labels slug identically; sorted-ID order (sana
	// before wren) assigns the base alias to sana and "_2" to wren.
	if got := nodeLineLabel(t, out, "n_same_name_2"); got != "Same Name" {
		t.Fatalf("duplicate label wren = %q", got)
	}
	if got := nodeLineLabel(t, out, "n_same_name"); got != "Same Name" {
		t.Fatalf("duplicate label sana = %q", got)
	}
}

func TestNodeIDSanitization(t *testing.T) {
	// Slug from label (blank label falls back to the stable ID);
	// empty slug falls back to n_<sha256(id)[:8]>.
	cases := []struct{ id, label, want string }{
		{"mina", "Mina", "n_mina"},
		{"c1", "Ana Ruiz", "n_ana_ruiz"},
		{"c2", "  --Hello,   World!-- ", "n_hello_world"},
		{"a-b", "", "n_a_b"},
		{"üser", "", "n_ser"},
		{"!!!", "!!!", "n_e84c538e"},
		{"�", "�", "n_83d544cc"},
		{"char_ab", "char_ab", "n_char_ab"},
	}
	seen := map[string]string{}
	for _, tc := range cases {
		got := NodeID(tc.id, tc.label)
		if got != tc.want {
			t.Fatalf("NodeID(%q, %q) = %q, want %q", tc.id, tc.label, got, tc.want)
		}
		if prev, dup := seen[got]; dup {
			t.Fatalf("alias collision: %q and %q both map to %q", prev, tc.id, got)
		}
		seen[got] = tc.id
		if !regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`).MatchString(got) {
			t.Fatalf("alias %q is not a safe Mermaid identifier", got)
		}
	}
}

func TestExportSlugCollisionSuffixes(t *testing.T) {
	// Sorted stable-ID order assigns the base slug first; later
	// collisions take "_2", "_3", … deterministically.
	g := Graph{Nodes: []Node{
		{ID: "b-id", Label: "Same Name"},
		{ID: "a-id", Label: "Same Name"},
		{ID: "c-id", Label: "Same Name"},
		{ID: "d-id", Label: "Same Name 2"},
	}}
	out, err := ExportMermaid(g, []string{"a-id", "b-id", "c-id", "d-id"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"n_same_name[\"Same Name\"]",
		"n_same_name_2[\"Same Name\"]",
		"n_same_name_3[\"Same Name\"]",
		"n_same_name_2_2[\"Same Name 2\"]",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("export missing %q:\n%s", want, out)
		}
	}
	again, err := ExportMermaid(g, []string{"d-id", "c-id", "b-id", "a-id"})
	if err != nil {
		t.Fatal(err)
	}
	if again != out {
		t.Fatalf("collision suffixes not deterministic:\n%s\nvs\n%s", again, out)
	}
}

func TestExportRefusesHiddenNodes(t *testing.T) {
	// Node outside the visible set.
	g := Graph{Nodes: []Node{{ID: "mina", Label: "Mina"}, {ID: "rue", Label: "Rue"}}}
	if _, err := ExportMermaid(g, []string{"mina"}); !errors.Is(err, ErrUnknownNode) {
		t.Fatalf("hidden node err = %v, want ErrUnknownNode", err)
	}
	// Edge endpoint outside the visible set / node list.
	g2 := Graph{
		Nodes: []Node{{ID: "mina", Label: "Mina"}, {ID: "wren", Label: "Wren"}},
		Edges: []Edge{{From: "mina", To: "rue", Kind: "kin", Direction: DirectionMutual}},
	}
	_, err := ExportMermaid(g2, []string{"mina", "wren", "rue"})
	if !errors.Is(err, ErrUnknownNode) {
		t.Fatalf("hidden endpoint err = %v, want ErrUnknownNode", err)
	}
	// No visible set at all fails closed.
	if _, err := ExportMermaid(fixtureGraph(), nil); !errors.Is(err, ErrUnknownNode) {
		t.Fatalf("empty visible err = %v, want ErrUnknownNode", err)
	}
	// The hidden label must not appear in any refusal.
	_, err = ExportMermaid(g, []string{"mina"})
	if err != nil && strings.Contains(err.Error(), "Rue") {
		t.Fatalf("error leaked hidden label: %v", err)
	}
}

func TestExportValidation(t *testing.T) {
	visible := []string{"a", "b"}
	cases := []struct {
		name string
		g    Graph
		want error
	}{
		{"empty id", Graph{Nodes: []Node{{ID: "", Label: "X"}}}, ErrInvalidNode},
		{"over-long id", Graph{Nodes: []Node{{ID: strings.Repeat("x", 257), Label: "X"}}}, ErrInvalidNode},
		{"duplicate id", Graph{Nodes: []Node{{ID: "a", Label: "A"}, {ID: "a", Label: "Again"}}}, ErrDuplicateNode},
		{"self edge", Graph{
			Nodes: []Node{{ID: "a", Label: "A"}},
			Edges: []Edge{{From: "a", To: "a", Kind: "ally", Direction: DirectionMutual}},
		}, ErrInvalidEdge},
		{"bad direction", Graph{
			Nodes: []Node{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}},
			Edges: []Edge{{From: "a", To: "b", Kind: "ally", Direction: "sideways"}},
		}, ErrInvalidEdge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ExportMermaid(tc.g, visible); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestExportSizeCaps(t *testing.T) {
	mkNodes := func(n int) ([]Node, []string) {
		nodes := make([]Node, n)
		ids := make([]string, n)
		for i := range nodes {
			nodes[i] = Node{ID: fmt.Sprintf("c%02d", i), Label: fmt.Sprintf("C%d", i)}
			ids[i] = nodes[i].ID
		}
		return nodes, ids
	}
	nodes, ids := mkNodes(MaxNodes + 1)
	if _, err := ExportMermaid(Graph{Nodes: nodes}, ids); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("41 nodes err = %v, want ErrTooLarge", err)
	}
	nodes, ids = mkNodes(MaxNodes)
	if _, err := ExportMermaid(Graph{Nodes: nodes}, ids); err != nil {
		t.Fatalf("40 nodes should export: %v", err)
	}
	// Edge cap counts raw input edges (before dedupe): 80 copies of
	// one edge pass, 81 refuse.
	small := Graph{
		Nodes: []Node{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}},
	}
	for i := 0; i < MaxEdges; i++ {
		small.Edges = append(small.Edges, Edge{From: "a", To: "b", Kind: "ally", Direction: DirectionMutual})
	}
	out, err := ExportMermaid(small, []string{"a", "b"})
	if err != nil {
		t.Fatalf("80 raw edges should export: %v", err)
	}
	if strings.Count(out, "n_a ---") != 1 {
		t.Fatalf("duplicate edges did not collapse:\n%s", out)
	}
	small.Edges = append(small.Edges, Edge{From: "a", To: "b", Kind: "ally", Direction: DirectionMutual})
	if _, err := ExportMermaid(small, []string{"a", "b"}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("81 edges err = %v, want ErrTooLarge", err)
	}
}

func TestWarningThresholds(t *testing.T) {
	if got := Warning(WarnNodes, WarnEdges); got != "" {
		t.Fatalf("at-threshold warning = %q, want empty", got)
	}
	if got := Warning(0, 0); got != "" {
		t.Fatalf("empty graph warning = %q", got)
	}
	if got := Warning(WarnNodes+1, 0); !strings.Contains(got, "26 nodes") {
		t.Fatalf("node warning = %q", got)
	}
	if got := Warning(0, WarnEdges+1); !strings.Contains(got, "61 edges") {
		t.Fatalf("edge warning = %q", got)
	}
}

func TestFromRelationEdgesScopeGate(t *testing.T) {
	visible := []Node{{ID: "mina", Label: "Mina"}, {ID: "wren", Label: "Wren"}}
	edges := []atlas.RelationEdgeView{
		{FromCharacterID: "mina", FromName: "Mina", ToCharacterID: "wren", ToName: "Wren", Kind: "ally", Direction: "mutual"},
	}
	g := FromRelationEdges(visible, edges)
	out, err := ExportMermaid(g, []string{"mina", "wren"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `n_mina ---|"ally"| n_wren`) {
		t.Fatalf("folded edge missing:\n%s", out)
	}
	// A folded edge naming a character outside the visible nodes is
	// refused even though the edge view carries that character's
	// name — the name is never consulted.
	g.Edges = append(g.Edges, Edge{From: "wren", To: "rue", Kind: "kin", Direction: DirectionMutual})
	_, err = ExportMermaid(g, []string{"mina", "wren"})
	if !errors.Is(err, ErrUnknownNode) {
		t.Fatalf("hidden fold endpoint err = %v, want ErrUnknownNode", err)
	}
	if err != nil && strings.Contains(err.Error(), "Hidden Rue") {
		t.Fatalf("error leaked hidden name: %v", err)
	}
}

func TestExportEmptyGraph(t *testing.T) {
	out, err := ExportMermaid(Graph{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "graph TD\n" {
		t.Fatalf("empty graph = %q", out)
	}
}
