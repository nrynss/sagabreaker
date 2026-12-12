package atlas

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/store"
)

// Relationship transitions and as-of queries (T4.4). A transition is
// a cited change in the relationship between two stable cast IDs,
// effective from a scene (or, with no scene, from its evidence
// passage). The bounded kind vocabulary is ally, enemy, kin,
// romantic, rival, mentor, subordinate, estranged and none, with
// "none" ending a relationship of its direction. Mentor and
// subordinate are directed (from_ref bears the kind toward to_ref);
// every other asserted kind is mutual.
// As-of semantics: RelationsAsOfScene folds exactly the transitions
// effective in that scene or an earlier scene (plus scene-less
// transitions whose evidence lies no later than that scene's end);
// RelationsAsOfChapter folds those effective in or before the
// chapter. Folding is a pure function of the persisted transitions
// (see store.RelationsAsOfScene/Chapter): moving the query backwards
// restores earlier edges and excludes later changes, with no model
// recomputation and no provider call on the query path. Like beat
// and thread titles, a relationship kind is a reading of its cited
// passage: the quote is verified exact, but the kind can still
// misdescribe it, so transitions must be read as cited hypotheses.

const (
	RelationMutual      = store.RelationMutual
	RelationDirected    = store.RelationDirected
	RelationAlly        = store.RelationAlly
	RelationEnemy       = store.RelationEnemy
	RelationKin         = store.RelationKin
	RelationRomantic    = store.RelationRomantic
	RelationRival       = store.RelationRival
	RelationMentor      = store.RelationMentor
	RelationSubordinate = store.RelationSubordinate
	RelationEstranged   = store.RelationEstranged
	RelationNone        = store.RelationNone
)

// RelationTransitionView is one published transition with its
// verified evidence and resolved character names.
type RelationTransitionView struct {
	ID              string            `json:"id"`
	LocalKey        string            `json:"local_key,omitempty"`
	Ordinal         int               `json:"ordinal"`
	FromCharacterID string            `json:"from_character_id"`
	FromName        string            `json:"from_name,omitempty"`
	ToCharacterID   string            `json:"to_character_id"`
	ToName          string            `json:"to_name,omitempty"`
	Kind            string            `json:"kind"`
	Direction       string            `json:"direction"`
	SceneID         string            `json:"scene_id,omitempty"`
	Chapter         int               `json:"chapter"`
	Quote           string            `json:"quote"`
	EvidenceID      string            `json:"evidence_id,omitempty"`
	Passage         *evidence.Passage `json:"passage,omitempty"`
}

// RelationEdgeView is one folded relationship edge at a cutoff: the
// winning transition for its character pair.
type RelationEdgeView struct {
	FromCharacterID string            `json:"from_character_id"`
	FromName        string            `json:"from_name,omitempty"`
	ToCharacterID   string            `json:"to_character_id"`
	ToName          string            `json:"to_name,omitempty"`
	Kind            string            `json:"kind"`
	Direction       string            `json:"direction"`
	SceneID         string            `json:"scene_id,omitempty"`
	Chapter         int               `json:"chapter"`
	TransitionID    string            `json:"transition_id"`
	EvidenceID      string            `json:"evidence_id,omitempty"`
	Passage         *evidence.Passage `json:"passage,omitempty"`
}

// RelationsView is one as-of fold: the transitions included at the
// cutoff in fold order and the edges they produce. Exactly one of
// AsOfSceneID/AsOfChapter is set (neither for the current state at
// the caller's limit, which folds through the limit chapter).
type RelationsView struct {
	Through     int                      `json:"through_chapter"`
	AsOfSceneID string                   `json:"as_of_scene_id,omitempty"`
	AsOfChapter int                      `json:"as_of_chapter,omitempty"`
	Transitions []RelationTransitionView `json:"transitions"`
	Edges       []RelationEdgeView       `json:"edges"`
}

// --- Model candidate ---

type candRelation struct {
	Key       string `json:"key"`
	FromRef   string `json:"from_ref"`
	ToRef     string `json:"to_ref"`
	Kind      string `json:"kind"`
	Direction string `json:"direction"`
	SceneKey  string `json:"scene_key"`
	Chapter   int    `json:"chapter"`
	Quote     string `json:"quote"`
	Before    string `json:"before"`
	After     string `json:"after"`
}

// --- Parsed (validated, ID-resolved) ---

type parsedRelation struct {
	cand             candRelation
	passage          *evidence.Passage
	id               string
	from, to         regChar
	sceneLocal       string
	sceneID          string
	effectiveChapter int
}

func relationIDFor(analysisID, anchorToken string, passage *evidence.Passage, anchorOffset, ordinal int) (string, error) {
	if strings.TrimSpace(analysisID) == "" || passage == nil || ordinal < 0 || anchorOffset < 0 {
		return "", fieldErr("relation id anchor inputs")
	}
	norm, err := normalizedMatch(anchorToken)
	if err != nil || norm == "" {
		return "", fieldErr("relation id anchor token")
	}
	sum := identityHash(analysisID, "relation",
		fmt.Sprintf("%d:%d", passage.Chapter, passage.Normalized.Start+anchorOffset), norm)
	id := "rel_" + sum[:32]
	if ordinal > 0 {
		id = fmt.Sprintf("%s_%d", id, ordinal)
	}
	return id, nil
}

// RelationID derives a transition ID from its evidence anchor
// passage and the anchor token's occurrence within the quote.
func RelationID(analysisID, anchorToken string, passage *evidence.Passage, anchorOffset, ordinal int) (string, error) {
	return relationIDFor(analysisID, anchorToken, passage, anchorOffset, ordinal)
}

type scenesResolveFunc func(quote string, chapter int, before, after string) (*evidence.Passage, error)

// parseRelationsCandidate validates relation candidates against the
// caller registry, the scenes minted in this candidate (sceneByKey
// maps a scene local key to its parsed scene, whose ID must already
// be minted) and the requested range, via the shared resolver.
func parseRelationsCandidate(analysisID string, reg sceneRegistry, sceneByKey map[string]*parsedScene, cands []candRelation, resolve scenesResolveFunc) ([]parsedRelation, error) {
	var out []parsedRelation
	keys := make(map[string]bool, len(cands))
	for _, r := range cands {
		if !validKey(r.Key) || keys[r.Key] {
			return nil, fieldErr("relation %q key", r.Key)
		}
		keys[r.Key] = true
		if !store.ValidRelationKindDirection(r.Kind, r.Direction) ||
			len(r.Quote) > maxQuoteBytes || len(r.Before) > maxAnchorBytes || len(r.After) > maxAnchorBytes ||
			r.SceneKey != "" && !validKey(r.SceneKey) {
			return nil, fieldErr("relation %q fields", r.Key)
		}
		fromIdx, ok := reg.charByRef[r.FromRef]
		if !ok {
			return nil, fieldErr("relation %q references unknown from ref %q", r.Key, r.FromRef)
		}
		toIdx, ok := reg.charByRef[r.ToRef]
		if !ok {
			return nil, fieldErr("relation %q references unknown to ref %q", r.Key, r.ToRef)
		}
		from, to := reg.chars[fromIdx], reg.chars[toIdx]
		if from.ID == to.ID {
			return nil, fieldErr("relation %q relates a character to themselves", r.Key)
		}
		passage, err := resolve(r.Quote, r.Chapter, r.Before, r.After)
		if err != nil {
			return nil, fmt.Errorf("relation %q: %w", r.Key, err)
		}
		pr := parsedRelation{cand: r, passage: passage, from: from, to: to, effectiveChapter: passage.Chapter}
		var linkedScene *parsedScene
		if r.SceneKey != "" {
			sc, ok := sceneByKey[r.SceneKey]
			if !ok {
				return nil, fieldErr("relation %q references unknown scene %q", r.Key, r.SceneKey)
			}
			if passage.Original.Start < sc.startPassage.Original.Start ||
				passage.Original.End > sc.endPassage.Original.End ||
				passage.Chapter < sc.startPassage.Chapter || passage.Chapter > sc.endPassage.Chapter {
				return nil, fieldErr("relation %q evidence lies outside its scene", r.Key)
			}
			linkedScene = sc
			pr.sceneLocal = r.SceneKey
			pr.sceneID = sc.id
			pr.effectiveChapter = sc.startPassage.Chapter
		}
		// Endpoint grounding: each party must be named (canonical
		// name or alias, token-wise) in the evidence quote, or —
		// for a scene-linked transition — in the linked scene's
		// span. An invented relationship between a named character
		// and someone the passage never mentions is rejected.
		for _, ep := range []struct {
			ref  string
			char regChar
		}{{r.FromRef, from}, {r.ToRef, to}} {
			if charGroundedIn(r.Quote, ep.char) {
				continue
			}
			if linkedScene != nil && charGroundedIn(linkedScene.span, ep.char) {
				continue
			}
			return nil, fieldErr("relation %q endpoint %q is not named in its evidence", r.Key, ep.ref)
		}
		out = append(out, pr)
	}
	// Mint IDs in candidate order (distinct from scene IDs by seed)
	// and enforce identical-content replay against stored rows.
	seedCounts := make(map[string]int)
	existingByID := make(map[string]store.StoredRelation, len(reg.existingRelations))
	for _, er := range reg.existingRelations {
		existingByID[er.ID] = er
	}
	for i := range out {
		pr := &out[i]
		token, off, err := firstTokenOffset(pr.cand.Quote)
		if err != nil {
			return nil, fmt.Errorf("relation %q: %w", pr.cand.Key, err)
		}
		base, err := relationIDFor(analysisID, token, pr.passage, off, 0)
		if err != nil {
			return nil, fmt.Errorf("relation %q: %w", pr.cand.Key, err)
		}
		ord := seedCounts[base]
		seedCounts[base]++
		if ord > 0 {
			pr.id = fmt.Sprintf("%s_%d", base, ord)
		} else {
			pr.id = base
		}
		if ex, ok := existingByID[pr.id]; ok {
			identical := ex.LocalKey == pr.cand.Key && ex.Ordinal == i &&
				ex.FromCharacterID == pr.from.ID && ex.ToCharacterID == pr.to.ID &&
				ex.Kind == pr.cand.Kind && ex.Direction == pr.cand.Direction &&
				ex.SceneID == pr.sceneID && ex.Chapter == pr.effectiveChapter &&
				ex.Passage != nil && anchorOf(ex.Passage) == anchorOf(pr.passage)
			if !identical {
				return nil, fieldErr("relation %q collides with a differently recorded transition", pr.cand.Key)
			}
		}
	}
	if out == nil {
		out = []parsedRelation{}
	}
	return out, nil
}

// --- Published projection ---

type PublishedRelation struct {
	ID               string         `json:"id"`
	LocalKey         string         `json:"local_key"`
	FromRef          string         `json:"from_ref"`
	FromID           string         `json:"from_id"`
	FromName         string         `json:"from_name"`
	FromFirstChapter int            `json:"from_first_chapter"`
	ToRef            string         `json:"to_ref"`
	ToID             string         `json:"to_id"`
	ToName           string         `json:"to_name"`
	ToFirstChapter   int            `json:"to_first_chapter"`
	Kind             string         `json:"kind"`
	Direction        string         `json:"direction"`
	SceneID          string         `json:"scene_id"`
	SceneLocalKey    string         `json:"scene_local_key"`
	Chapter          int            `json:"chapter"`
	ChapterHint      int            `json:"chapter_hint"`
	Quote            string         `json:"quote"`
	Before           string         `json:"before"`
	After            string         `json:"after"`
	Anchor           EvidenceAnchor `json:"anchor"`
}

func publishedRelationFromParsed(pr parsedRelation) PublishedRelation {
	return PublishedRelation{
		ID: pr.id, LocalKey: pr.cand.Key,
		FromRef: pr.from.Ref, FromID: pr.from.ID, FromName: pr.from.Name, FromFirstChapter: pr.from.FirstChapter,
		ToRef: pr.to.Ref, ToID: pr.to.ID, ToName: pr.to.Name, ToFirstChapter: pr.to.FirstChapter,
		Kind: pr.cand.Kind, Direction: pr.cand.Direction,
		SceneID: pr.sceneID, SceneLocalKey: pr.sceneLocal,
		Chapter: pr.effectiveChapter, ChapterHint: pr.cand.Chapter,
		Quote: pr.cand.Quote, Before: pr.cand.Before, After: pr.cand.After, Anchor: anchorOf(pr.passage),
	}
}

func relationTransitionViewFromStored(r store.StoredRelation, names map[string]string) RelationTransitionView {
	v := RelationTransitionView{
		ID: r.ID, LocalKey: r.LocalKey, Ordinal: r.Ordinal,
		FromCharacterID: r.FromCharacterID, FromName: names[r.FromCharacterID],
		ToCharacterID: r.ToCharacterID, ToName: names[r.ToCharacterID],
		Kind: r.Kind, Direction: r.Direction, SceneID: r.SceneID, Chapter: r.Chapter,
		EvidenceID: r.EvidenceID, Passage: r.Passage,
	}
	if r.Passage != nil {
		v.Quote = r.Passage.Highlight
	}
	return v
}

func relationEdgeViewFromStored(e store.StoredRelationEdge, names map[string]string) RelationEdgeView {
	return RelationEdgeView{
		FromCharacterID: e.FromCharacterID, FromName: names[e.FromCharacterID],
		ToCharacterID: e.ToCharacterID, ToName: names[e.ToCharacterID],
		Kind: e.Kind, Direction: e.Direction, SceneID: e.SceneID, Chapter: e.Chapter,
		TransitionID: e.TransitionID, EvidenceID: e.EvidenceID, Passage: e.Passage,
	}
}

func charNames(ov Overview) map[string]string {
	m := make(map[string]string, len(ov.Characters))
	for _, c := range ov.Characters {
		m[c.ID] = c.Name
	}
	return m
}

// RelationsAsOfScene folds the persisted transitions effective up to
// and including the named scene at the caller's limit, in scene
// order. Through MUST be derived from the caller's session scope
// (see Get). A scene that is foreign, unknown, or only exists at
// another limit is store.ErrNotFound, indistinguishable, and no
// later transition is ever included. The query is a pure fold over
// stored transitions: it makes no provider call (healing a lost
// scenes layer from its committed projection is also provider-free).
func (s *Service) RelationsAsOfScene(ctx context.Context, owner, analysisID string, through int, sceneID string) (RelationsView, error) {
	if s == nil || s.db == nil {
		return RelationsView{}, store.ErrInvalid
	}
	if strings.TrimSpace(sceneID) == "" {
		return RelationsView{}, store.ErrNotFound
	}
	ov, stored, effective, _, err := s.loadScenesAt(ctx, owner, analysisID, through)
	if err != nil {
		return RelationsView{}, err
	}
	found := false
	for _, sc := range stored.Scenes {
		if sc.ID == sceneID {
			found = true
			break
		}
	}
	if !found {
		return RelationsView{}, store.ErrNotFound
	}
	fold, err := s.db.RelationsAsOfScene(ctx, owner, analysisID, effective, sceneID)
	if err != nil {
		return RelationsView{}, err
	}
	return relationsViewFromFold(fold, ov, effective, sceneID, 0, stored), nil
}

// RelationsAsOfChapter folds the persisted transitions effective in
// or before the named chapter at the caller's limit. Through MUST
// be session-derived (see Get); a chapter before 1 or beyond the
// resolved limit is store.ErrNotFound. No provider call is made.
func (s *Service) RelationsAsOfChapter(ctx context.Context, owner, analysisID string, through, chapter int) (RelationsView, error) {
	if s == nil || s.db == nil {
		return RelationsView{}, store.ErrInvalid
	}
	ov, stored, effective, throughResolved, err := s.loadScenesAt(ctx, owner, analysisID, through)
	if err != nil {
		return RelationsView{}, err
	}
	if chapter < 1 || chapter > throughResolved {
		return RelationsView{}, store.ErrNotFound
	}
	fold, err := s.db.RelationsAsOfChapter(ctx, owner, analysisID, effective, chapter)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return RelationsView{}, err
		}
		return RelationsView{}, err
	}
	return relationsViewFromFold(fold, ov, effective, "", chapter, stored), nil
}

// CurrentRelations folds every persisted transition at the caller's
// limit (as of the limit's last chapter). No provider call is made.
func (s *Service) CurrentRelations(ctx context.Context, owner, analysisID string, through int) (RelationsView, error) {
	if s == nil || s.db == nil {
		return RelationsView{}, store.ErrInvalid
	}
	ov, stored, effective, throughResolved, err := s.loadScenesAt(ctx, owner, analysisID, through)
	if err != nil {
		return RelationsView{}, err
	}
	fold, err := s.db.RelationsAsOfChapter(ctx, owner, analysisID, effective, throughResolved)
	if err != nil {
		return RelationsView{}, err
	}
	return relationsViewFromFold(fold, ov, effective, "", 0, stored), nil
}

// relationsViewFromFold enriches a store fold with cast names,
// filters its transitions by the atlas-level revalidation against
// the current cast, and RECOMPUTES the edges from the filtered
// transitions — dropping a filtered winning transition therefore
// restores the earlier edge it had replaced, instead of leaving a
// hole where the winner was.
func relationsViewFromFold(fold store.StoredRelationFold, ov Overview, effective int, asOfScene string, asOfChapter int, stored store.StoredScenes) RelationsView {
	names := charNames(ov)
	valid := make(map[string]bool, len(stored.Relations))
	for _, r := range stored.Relations {
		valid[r.ID] = true
	}
	view := RelationsView{
		Through: effective, AsOfSceneID: asOfScene, AsOfChapter: asOfChapter,
		Transitions: []RelationTransitionView{}, Edges: []RelationEdgeView{},
	}
	filtered := make([]store.StoredRelation, 0, len(fold.Transitions))
	for _, tr := range fold.Transitions {
		if !valid[tr.ID] {
			continue
		}
		if _, ok := names[tr.FromCharacterID]; !ok {
			continue
		}
		if _, ok := names[tr.ToCharacterID]; !ok {
			continue
		}
		if !store.ValidRelationKindDirection(tr.Kind, tr.Direction) {
			continue
		}
		filtered = append(filtered, tr)
		view.Transitions = append(view.Transitions, relationTransitionViewFromStored(tr, names))
	}
	for _, e := range store.FoldRelations(filtered) {
		view.Edges = append(view.Edges, relationEdgeViewFromStored(e, names))
	}
	return view
}
