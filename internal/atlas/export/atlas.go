package export

import "github.com/nrynss/sagabreaker/internal/atlas"

// FromRelationEdges maps folded atlas relation edges onto a Graph
// whose nodes are exactly the caller-supplied visible nodes. Edge
// endpoint names carried by the atlas views are deliberately ignored:
// the visible nodes are the only label source, so an edge naming a
// character outside the visible set cannot smuggle that name into an
// export — ExportMermaid refuses such an edge with ErrUnknownNode
// unless the caller deliberately includes the node.
//
// Callers build visible from the scoped cast at their reading limit
// (for example Overview.Characters from atlas.Service.Get, or the
// visible cast at a scope) and pass edges from a RelationsView fold
// (CurrentRelations / RelationsAsOfScene / RelationsAsOfChapter) at
// the same limit.
func FromRelationEdges(visible []Node, edges []atlas.RelationEdgeView) Graph {
	g := Graph{Nodes: append([]Node(nil), visible...)}
	for _, e := range edges {
		g.Edges = append(g.Edges, Edge{
			From:      e.FromCharacterID,
			To:        e.ToCharacterID,
			Kind:      e.Kind,
			Direction: e.Direction,
		})
	}
	return g
}
