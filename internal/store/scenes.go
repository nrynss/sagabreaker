package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"unicode"

	"github.com/nrynss/keel/id"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
)

// Scenes persistence: ordered scenes with start/end evidence ranges,
// per-character participation roles, and cited relationship
// transitions, for one (analysis, reading limit). This layer is
// additive like the detail layer: recording it never rewrites cast
// rows, and an identical replay is a no-op. References to cast
// characters carry no foreign key (a full cast replace re-inserts
// identical IDs; a cascade would destroy scenes) and are validated
// inside the write transaction instead; UpsertCast deletes the whole
// scenes layer (and supersedes its stage rows) whenever a cast
// replace changes the character ID set, so references can never
// dangle across a regenerated cast.
// As-of relationship queries are a pure fold over the persisted
// transitions: no model output is recomputed, and moving the query
// backwards simply folds fewer transitions, restoring earlier edges.

const (
	MaxScenes             = 50
	MaxRelations          = 50
	ScenesStageName       = "scenes"
	RolePresent           = "present"
	RoleMention           = "mention"
	RoleRecollection      = "recollection"
	RelationMutual        = "mutual"
	RelationDirected      = "directed"
	RelationAlly          = "ally"
	RelationEnemy         = "enemy"
	RelationKin           = "kin"
	RelationRomantic      = "romantic"
	RelationRival         = "rival"
	RelationMentor        = "mentor"
	RelationSubordinate   = "subordinate"
	RelationEstranged     = "estranged"
	RelationNone          = "none"
	maxSceneLocationBytes = 256
)

var sceneRoles = map[string]bool{
	RolePresent: true, RoleMention: true, RoleRecollection: true,
}

var relationKinds = map[string]bool{
	RelationAlly: true, RelationEnemy: true, RelationKin: true,
	RelationRomantic: true, RelationRival: true, RelationMentor: true,
	RelationSubordinate: true, RelationEstranged: true, RelationNone: true,
}

// ValidRelationKindDirection reports whether a kind/direction pair is
// in the bounded vocabulary: mentor and subordinate are inherently
// directed, every other asserted kind is mutual, and none (ending a
// relationship) may close either form.
func ValidRelationKindDirection(kind, direction string) bool {
	if !relationKinds[kind] {
		return false
	}
	switch direction {
	case RelationMutual:
		return kind != RelationMentor && kind != RelationSubordinate
	case RelationDirected:
		return kind == RelationMentor || kind == RelationSubordinate || kind == RelationNone
	}
	return false
}

// --- Grounding helpers (word-boundary token occurrence) ---

type groundToken struct {
	text   string
	offset int
}

func isGroundRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r)
}

func groundTokens(s string) ([]groundToken, error) {
	norm, err := ingest.Normalize(s)
	if err != nil {
		return nil, err
	}
	lower := strings.ToLower(norm.Value)
	var toks []groundToken
	start := -1
	for i, r := range lower {
		if isGroundRune(r) {
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			toks = append(toks, groundToken{text: lower[start:i], offset: start})
			start = -1
		}
	}
	if start >= 0 {
		toks = append(toks, groundToken{text: lower[start:], offset: start})
	}
	return toks, nil
}

func groundContainsPhrase(text, phrase string) bool {
	hay, err := groundTokens(text)
	if err != nil || len(hay) == 0 {
		return false
	}
	needle, err := groundTokens(phrase)
	if err != nil || len(needle) == 0 || len(needle) > len(hay) {
		return false
	}
	for i := 0; i+len(needle) <= len(hay); i++ {
		ok := true
		for j := range needle {
			if hay[i+j].text != needle[j].text {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// charGroundedStore reports whether any of the character's names
// (canonical first, then aliases) occurs token-wise in text.
func charGroundedStore(text string, names []string) bool {
	for _, n := range names {
		if groundContainsPhrase(text, n) {
			return true
		}
	}
	return false
}

// sceneSpanTextStore renders the normalized text between a scene's
// start and end passages (inclusive), for grounding checks.
func sceneSpanTextStore(doc *ingest.Document, startP, endP *evidence.Passage) (string, error) {
	var b strings.Builder
	for ord := startP.Chapter; ord <= endP.Chapter; ord++ {
		var ch *ingest.Chapter
		for i := range doc.Chapters {
			if doc.Chapters[i].Ordinal == ord {
				ch = &doc.Chapters[i]
				break
			}
		}
		if ch == nil {
			return "", ErrInvalid
		}
		text, err := doc.Normalize(ch.Range)
		if err != nil {
			return "", err
		}
		lo, hi := 0, len(text.Value)
		if ord == startP.Chapter {
			lo = startP.Normalized.Start
		}
		if ord == endP.Chapter {
			hi = endP.Normalized.End
		}
		if lo < 0 || hi < lo || hi > len(text.Value) {
			return "", ErrInvalid
		}
		b.WriteString(text.Value[lo:hi])
		b.WriteString(" ")
	}
	return b.String(), nil
}

// SceneParticipantRecord is one character's role in a scene.
type SceneParticipantRecord struct {
	CharacterID string
	Role        string
	Ordinal     int
}

// SceneRecord is one ordered scene to record. StartEvidence and
// EndEvidence are untrusted exact-quote candidates for the scene's
// first and last lines; both are re-verified here.
type SceneRecord struct {
	StableID      string
	LocalKey      string
	Ordinal       int
	Location      string // Verbatim place words from inside the scene, or "".
	StartEvidence evidence.Candidate
	EndEvidence   evidence.Candidate
	Participants  []SceneParticipantRecord
}

// RelationRecord is one cited relationship transition. SceneID names
// the scene from which the change is effective ("" = effective from
// the evidence passage alone). Chapter is the effective chapter:
// 0 resolves to the scene's start chapter, else the evidence
// passage chapter.
type RelationRecord struct {
	StableID        string
	LocalKey        string
	Ordinal         int
	FromCharacterID string
	ToCharacterID   string
	Kind            string
	Direction       string
	SceneID         string
	Chapter         int
	Evidence        evidence.Candidate
}

// ScenesRecord is one bounded scenes batch.
type ScenesRecord struct {
	StageRevision int64
	Scenes        []SceneRecord
	Relations     []RelationRecord
}

// StoredSceneParticipant is a recorded participation role.
type StoredSceneParticipant struct {
	CharacterID string
	Role        string
	Ordinal     int
}

// StoredScene is a recorded scene with verified start/end passages.
type StoredScene struct {
	ID              string
	LocalKey        string
	Ordinal         int
	Location        string
	StartChapter    int
	StartEvidenceID string
	StartPassage    *evidence.Passage
	EndChapter      int
	EndEvidenceID   string
	EndPassage      *evidence.Passage
	Participants    []StoredSceneParticipant
}

// StoredRelation is a recorded relationship transition.
type StoredRelation struct {
	ID              string
	LocalKey        string
	Ordinal         int
	FromCharacterID string
	ToCharacterID   string
	Kind            string
	Direction       string
	SceneID         string
	Chapter         int // Effective chapter.
	EvidenceID      string
	Passage         *evidence.Passage
}

// StoredRelationEdge is one relationship state edge produced by
// folding transitions: the winning transition for its pair.
type StoredRelationEdge struct {
	FromCharacterID string // Normalized (sorted) for mutual edges.
	ToCharacterID   string
	Kind            string
	Direction       string
	SceneID         string // Effective scene of the winning transition.
	Chapter         int    // Effective chapter of the winning transition.
	TransitionID    string
	EvidenceID      string
	Passage         *evidence.Passage
}

// StoredRelationFold is the result of an as-of fold: the transitions
// included at the cutoff in fold order and the edges they produce.
type StoredRelationFold struct {
	Transitions []StoredRelation
	Edges       []StoredRelationEdge
}

// StoredScenes is the whole recorded scenes layer for one limit.
type StoredScenes struct {
	Through   int
	Scenes    []StoredScene
	Relations []StoredRelation
}

func validateScenesRecord(rec ScenesRecord) error {
	if rec.StageRevision < 0 || len(rec.Scenes) > MaxScenes ||
		len(rec.Relations) > MaxRelations {
		return ErrInvalid
	}
	if len(rec.Scenes)+len(rec.Relations) == 0 {
		return ErrInvalid
	}
	sceneIDs := make(map[string]bool, len(rec.Scenes))
	ordinals := make(map[int]bool, len(rec.Scenes))
	for _, sc := range rec.Scenes {
		// A scene may record no participants: in a long book read in
		// parts, its anchors can verify while no cast member is named in
		// its span. It is still a real scene with a real range.
		if strings.TrimSpace(sc.StableID) == "" || strings.TrimSpace(sc.LocalKey) == "" ||
			sc.Ordinal < 0 || ordinals[sc.Ordinal] || sceneIDs[sc.StableID] ||
			len(sc.Location) > maxSceneLocationBytes ||
			len(sc.Participants) > MaxCastCharacters {
			return ErrInvalid
		}
		sceneIDs[sc.StableID] = true
		ordinals[sc.Ordinal] = true
		seenChars := make(map[string]bool, len(sc.Participants))
		seenOrds := make(map[int]bool, len(sc.Participants))
		for _, p := range sc.Participants {
			if strings.TrimSpace(p.CharacterID) == "" || !sceneRoles[p.Role] ||
				p.Ordinal < 0 || seenOrds[p.Ordinal] || seenChars[p.CharacterID] {
				return ErrInvalid
			}
			seenChars[p.CharacterID] = true
			seenOrds[p.Ordinal] = true
		}
	}
	relIDs := make(map[string]bool, len(rec.Relations))
	ordinals = make(map[int]bool, len(rec.Relations))
	for _, r := range rec.Relations {
		if strings.TrimSpace(r.StableID) == "" || strings.TrimSpace(r.LocalKey) == "" ||
			strings.TrimSpace(r.FromCharacterID) == "" || strings.TrimSpace(r.ToCharacterID) == "" ||
			r.FromCharacterID == r.ToCharacterID ||
			!ValidRelationKindDirection(r.Kind, r.Direction) ||
			r.Ordinal < 0 || ordinals[r.Ordinal] || relIDs[r.StableID] || r.Chapter < 0 {
			return ErrInvalid
		}
		relIDs[r.StableID] = true
		ordinals[r.Ordinal] = true
	}
	return nil
}

type resolvedScene struct {
	rec   SceneRecord
	start *evidence.Passage
	end   *evidence.Passage
	span  string // Normalized text between the anchors (inclusive).
	skip  bool   // Identical scene already recorded (replay).
}

type resolvedRelation struct {
	rec     RelationRecord
	passage *evidence.Passage
	chapter int // Effective chapter.
	skip    bool
}

// sceneInterval is one scene's original-range span for overlap and
// containment checks.
type sceneInterval struct {
	id         string
	startChap  int
	startOrig  int
	endChap    int
	endOrigEnd int
}

// UpsertScenes atomically merges one bounded scenes batch into the
// scenes layer for one (analysis, limit). Every evidence candidate
// is resolved exactly inside throughResolved before the transaction.
// Inside it: scene ranges must be non-contradictory (start not after
// end) and non-overlapping against every scene recorded at the
// limit (adjacent ranges are allowed); participants and relationship
// parties must be cast characters at the same limit; a relation
// naming a scene must cite evidence inside that scene's range with
// the matching effective chapter; and a scene/relation ID already
// recorded with different content rejects the whole write.
// Identical replays are no-ops. Existing cast rows are never touched.
func (s *Store) UpsertScenes(ctx context.Context, owner, analysisID string, through, throughResolved int, rec ScenesRecord) (StoredScenes, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || through < 0 || throughResolved < 1 {
		return StoredScenes{}, ErrInvalid
	}
	if err := validateScenesRecord(rec); err != nil {
		return StoredScenes{}, ErrInvalid
	}
	var workID string
	if err := s.db.Reader().QueryRowContext(ctx, `SELECT work_id FROM analyses WHERE id=? AND owner=?`, analysisID, owner).Scan(&workID); err != nil {
		return StoredScenes{}, err
	}
	doc, err := s.Document(ctx, owner, workID)
	if err != nil {
		return StoredScenes{}, err
	}
	start := doc.Body.Start
	for i := range doc.Chapters {
		doc.Chapters[i].Start = start
		start = doc.Chapters[i].End
	}
	if throughResolved > len(doc.Chapters) {
		return StoredScenes{}, ErrInvalid
	}
	if (through == 0 && throughResolved != len(doc.Chapters)) ||
		(through != 0 && throughResolved != through) {
		return StoredScenes{}, ErrInvalid
	}
	resolve := func(c evidence.Candidate) (*evidence.Passage, error) {
		if c.Chapter < 0 || c.Chapter > throughResolved {
			return nil, ErrInvalid
		}
		res, err := evidence.Resolve(doc, throughResolved, c)
		if err != nil {
			return nil, err
		}
		if res.Status != evidence.Exact || res.Passage == nil {
			return nil, ErrInvalid
		}
		return res.Passage, nil
	}
	var scenes []resolvedScene
	for _, sc := range rec.Scenes {
		sp, err := resolve(sc.StartEvidence)
		if err != nil {
			return StoredScenes{}, err
		}
		ep, err := resolve(sc.EndEvidence)
		if err != nil {
			return StoredScenes{}, err
		}
		if ep.Chapter < sp.Chapter || ep.Original.Start < sp.Original.Start ||
			!(sp.Original.Start < ep.Original.End) {
			return StoredScenes{}, ErrInvalid // Contradictory (reversed/empty) range.
		}
		// Overlapping anchor passages are rejected unless they are
		// the identical passage (documented one-quote scene).
		if passageKey(*ep) != passageKey(*sp) &&
			sp.Original.Start < ep.Original.End && ep.Original.Start < sp.Original.End {
			return StoredScenes{}, ErrInvalid
		}
		span, err := sceneSpanTextStore(doc, sp, ep)
		if err != nil {
			return StoredScenes{}, err
		}
		scenes = append(scenes, resolvedScene{rec: sc, start: sp, end: ep, span: span})
	}
	var relations []resolvedRelation
	for _, r := range rec.Relations {
		if r.Chapter > throughResolved {
			return StoredScenes{}, ErrInvalid
		}
		p, err := resolve(r.Evidence)
		if err != nil {
			return StoredScenes{}, err
		}
		relations = append(relations, resolvedRelation{rec: r, passage: p})
	}

	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return StoredScenes{}, err
	}
	defer tx.Rollback()
	var txWork string
	if err := tx.QueryRowContext(ctx, `SELECT work_id FROM analyses WHERE id=? AND owner=?`, analysisID, owner).Scan(&txWork); err != nil {
		return StoredScenes{}, err
	}
	if txWork != workID {
		return StoredScenes{}, ErrInvalid
	}

	// Cast characters at this limit only, with canonical names and
	// aliases for grounding checks.
	charIDs := make(map[string]bool)
	charGround := make(map[string][]string)
	{
		rows, err := tx.QueryContext(ctx, `SELECT stable_id,name FROM characters WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
		if err != nil {
			return StoredScenes{}, err
		}
		for rows.Next() {
			var v, n string
			if err := rows.Scan(&v, &n); err != nil {
				rows.Close()
				return StoredScenes{}, err
			}
			charIDs[v] = true
			charGround[v] = []string{n}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredScenes{}, err
		}
		rows.Close()
		arows, err := tx.QueryContext(ctx, `SELECT character_id,name FROM aliases WHERE analysis_id=? AND through_chapter=? ORDER BY character_id,ordinal,name`, analysisID, through)
		if err != nil {
			return StoredScenes{}, err
		}
		for arows.Next() {
			var cid, n string
			if err := arows.Scan(&cid, &n); err != nil {
				arows.Close()
				return StoredScenes{}, err
			}
			if _, ok := charGround[cid]; ok {
				charGround[cid] = append(charGround[cid], n)
			}
		}
		if err := arows.Err(); err != nil {
			arows.Close()
			return StoredScenes{}, err
		}
		arows.Close()
	}
	if len(charIDs) == 0 {
		return StoredScenes{}, ErrInvalid
	}

	// Existing scenes and relations at this limit.
	existingScenes := make(map[string]*StoredScene)
	{
		rows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,ordinal,location,start_chapter,start_evidence_id,end_chapter,end_evidence_id
			FROM scenes WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
		if err != nil {
			return StoredScenes{}, err
		}
		type srow struct{ sc StoredScene }
		var list []srow
		for rows.Next() {
			var r srow
			if err := rows.Scan(&r.sc.ID, &r.sc.LocalKey, &r.sc.Ordinal, &r.sc.Location,
				&r.sc.StartChapter, &r.sc.StartEvidenceID, &r.sc.EndChapter, &r.sc.EndEvidenceID); err != nil {
				rows.Close()
				return StoredScenes{}, err
			}
			r.sc.Participants = []StoredSceneParticipant{}
			list = append(list, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredScenes{}, err
		}
		rows.Close()
		for _, r := range list {
			sc := r.sc
			sp, err := castPassageTx(ctx, tx, owner, analysisID, sc.StartEvidenceID)
			if err != nil {
				return StoredScenes{}, err
			}
			ep, err := castPassageTx(ctx, tx, owner, analysisID, sc.EndEvidenceID)
			if err != nil {
				return StoredScenes{}, err
			}
			sc.StartPassage, sc.EndPassage = sp, ep
			existingScenes[sc.ID] = &sc
		}
		prows, err := tx.QueryContext(ctx, `SELECT scene_id,character_id,role,ordinal FROM scene_participants
			WHERE analysis_id=? AND through_chapter=? ORDER BY scene_id,ordinal,character_id`, analysisID, through)
		if err != nil {
			return StoredScenes{}, err
		}
		for prows.Next() {
			var sid string
			var p StoredSceneParticipant
			if err := prows.Scan(&sid, &p.CharacterID, &p.Role, &p.Ordinal); err != nil {
				prows.Close()
				return StoredScenes{}, err
			}
			if sc, ok := existingScenes[sid]; ok {
				sc.Participants = append(sc.Participants, p)
			}
		}
		if err := prows.Err(); err != nil {
			prows.Close()
			return StoredScenes{}, err
		}
		prows.Close()
	}
	existingRelations := make(map[string]*StoredRelation)
	{
		rows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,ordinal,from_character_id,to_character_id,kind,direction,scene_id,chapter,evidence_id
			FROM relationship_changes WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
		if err != nil {
			return StoredScenes{}, err
		}
		type rrow struct{ r StoredRelation }
		var list []rrow
		for rows.Next() {
			var rr rrow
			if err := rows.Scan(&rr.r.ID, &rr.r.LocalKey, &rr.r.Ordinal, &rr.r.FromCharacterID,
				&rr.r.ToCharacterID, &rr.r.Kind, &rr.r.Direction, &rr.r.SceneID, &rr.r.Chapter, &rr.r.EvidenceID); err != nil {
				rows.Close()
				return StoredScenes{}, err
			}
			list = append(list, rr)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredScenes{}, err
		}
		rows.Close()
		for _, rr := range list {
			r := rr.r
			p, err := castPassageTx(ctx, tx, owner, analysisID, r.EvidenceID)
			if err != nil {
				return StoredScenes{}, err
			}
			r.Passage = p
			existingRelations[r.ID] = &r
		}
	}

	// Scene intervals: existing scenes plus this batch's new scenes.
	// Identical replays of an existing scene contribute its stored
	// interval once, never a second overlapping copy.
	intervalsByID := make(map[string]sceneInterval, len(existingScenes)+len(scenes))
	for id, sc := range existingScenes {
		intervalsByID[id] = sceneInterval{
			id: id, startChap: sc.StartPassage.Chapter, startOrig: sc.StartPassage.Original.Start,
			endChap: sc.EndPassage.Chapter, endOrigEnd: sc.EndPassage.Original.End,
		}
	}
	spanBySceneID := make(map[string]string, len(existingScenes)+len(scenes))
	for id, sc := range existingScenes {
		span, err := sceneSpanTextStore(doc, sc.StartPassage, sc.EndPassage)
		if err != nil {
			return StoredScenes{}, err
		}
		spanBySceneID[id] = span
	}
	for i := range scenes {
		rs := &scenes[i]
		spanBySceneID[rs.rec.StableID] = rs.span
		for _, p := range rs.rec.Participants {
			if !charIDs[p.CharacterID] {
				return StoredScenes{}, ErrInvalid
			}
			// Participant grounding (all roles), mirroring the
			// atlas rule: canonical name or an alias must occur
			// token-wise in the scene span.
			if !charGroundedStore(rs.span, charGround[p.CharacterID]) {
				return StoredScenes{}, ErrInvalid
			}
		}
		if ex, ok := existingScenes[rs.rec.StableID]; ok {
			identical := ex.LocalKey == rs.rec.LocalKey && ex.Ordinal == rs.rec.Ordinal &&
				ex.Location == rs.rec.Location &&
				passageKey(*ex.StartPassage) == passageKey(*rs.start) &&
				passageKey(*ex.EndPassage) == passageKey(*rs.end) &&
				len(ex.Participants) == len(rs.rec.Participants)
			if identical {
				for j, p := range ex.Participants {
					rp := rs.rec.Participants[j]
					if p.CharacterID != rp.CharacterID || p.Role != rp.Role || p.Ordinal != rp.Ordinal {
						identical = false
						break
					}
				}
			}
			if !identical {
				return StoredScenes{}, ErrInvalid
			}
			rs.skip = true
			continue
		}
		intervalsByID[rs.rec.StableID] = sceneInterval{
			id: rs.rec.StableID, startChap: rs.start.Chapter, startOrig: rs.start.Original.Start,
			endChap: rs.end.Chapter, endOrigEnd: rs.end.Original.End,
		}
	}
	{
		list := make([]sceneInterval, 0, len(intervalsByID))
		for _, iv := range intervalsByID {
			list = append(list, iv)
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].startOrig != list[j].startOrig {
				return list[i].startOrig < list[j].startOrig
			}
			return list[i].id < list[j].id
		})
		for i := 1; i < len(list); i++ {
			// Adjacent ranges (next start == previous end) are fine;
			// any earlier start overlaps the previous scene.
			if list[i].startOrig < list[i-1].endOrigEnd {
				return StoredScenes{}, ErrInvalid
			}
		}
	}

	for i := range relations {
		rr := &relations[i]
		r := rr.rec
		if !charIDs[r.FromCharacterID] || !charIDs[r.ToCharacterID] {
			return StoredScenes{}, ErrInvalid
		}
		effective := rr.passage.Chapter
		if r.SceneID != "" {
			iv, ok := intervalsByID[r.SceneID]
			if !ok {
				return StoredScenes{}, ErrInvalid
			}
			effective = iv.startChap
			if rr.passage.Original.Start < iv.startOrig || rr.passage.Original.End > iv.endOrigEnd ||
				rr.passage.Chapter < iv.startChap || rr.passage.Chapter > iv.endChap {
				return StoredScenes{}, ErrInvalid // Evidence outside its effective scene.
			}
		}
		if r.Chapter != 0 && r.Chapter != effective {
			return StoredScenes{}, ErrInvalid
		}
		rr.chapter = effective
		// Endpoint grounding, mirroring the atlas rule: each party
		// must be named (canonical name or alias, token-wise) in
		// the evidence quote, or — for a scene-linked transition —
		// in the linked scene's span.
		for _, cid := range []string{r.FromCharacterID, r.ToCharacterID} {
			names := charGround[cid]
			if charGroundedStore(rr.passage.Highlight, names) {
				continue
			}
			if r.SceneID != "" && charGroundedStore(spanBySceneID[r.SceneID], names) {
				continue
			}
			return StoredScenes{}, ErrInvalid
		}
		if ex, ok := existingRelations[r.StableID]; ok {
			identical := ex.LocalKey == r.LocalKey && ex.Ordinal == r.Ordinal &&
				ex.FromCharacterID == r.FromCharacterID && ex.ToCharacterID == r.ToCharacterID &&
				ex.Kind == r.Kind && ex.Direction == r.Direction && ex.SceneID == r.SceneID &&
				ex.Chapter == effective && passageKey(*ex.Passage) == passageKey(*rr.passage)
			if !identical {
				return StoredScenes{}, ErrInvalid
			}
			rr.skip = true
		}
	}

	evidenceIDs := make(map[string]string)
	{
		erows, err := tx.QueryContext(ctx, `SELECT id,passage FROM evidence
			WHERE analysis_id=? AND through_chapter=? AND status='exact' ORDER BY rowid`, analysisID, throughResolved)
		if err != nil {
			return StoredScenes{}, err
		}
		for erows.Next() {
			var idv, data string
			if err := erows.Scan(&idv, &data); err != nil {
				erows.Close()
				return StoredScenes{}, err
			}
			var p evidence.Passage
			if err := json.Unmarshal([]byte(data), &p); err != nil {
				continue
			}
			k := passageKey(p)
			if _, seen := evidenceIDs[k]; !seen {
				evidenceIDs[k] = idv
			}
		}
		if err := erows.Err(); err != nil {
			erows.Close()
			return StoredScenes{}, err
		}
		erows.Close()
	}
	evidenceIDFor := func(p *evidence.Passage) (string, error) {
		key := passageKey(*p)
		if got, ok := evidenceIDs[key]; ok {
			return got, nil
		}
		newID, err := id.New()
		if err != nil {
			return "", err
		}
		stored := *p
		stored.ID = newID
		raw, err := json.Marshal(stored)
		if err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO evidence(id,analysis_id,through_chapter,status,passage)
			VALUES(?,?,?,'exact',?)`, newID, analysisID, throughResolved, string(raw)); err != nil {
			return "", err
		}
		evidenceIDs[key] = newID
		return newID, nil
	}

	for i := range scenes {
		rs := &scenes[i]
		if rs.skip {
			continue
		}
		sc := rs.rec
		startID, err := evidenceIDFor(rs.start)
		if err != nil {
			return StoredScenes{}, err
		}
		endID, err := evidenceIDFor(rs.end)
		if err != nil {
			return StoredScenes{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO scenes
			(analysis_id,through_chapter,stable_id,local_key,ordinal,location,start_chapter,start_evidence_id,end_chapter,end_evidence_id,stage_revision)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, analysisID, through, sc.StableID, sc.LocalKey, sc.Ordinal,
			sc.Location, rs.start.Chapter, startID, rs.end.Chapter, endID, rec.StageRevision); err != nil {
			return StoredScenes{}, err
		}
		for _, p := range sc.Participants {
			if _, err := tx.ExecContext(ctx, `INSERT INTO scene_participants
				(analysis_id,through_chapter,scene_id,character_id,role,ordinal) VALUES(?,?,?,?,?,?)`,
				analysisID, through, sc.StableID, p.CharacterID, p.Role, p.Ordinal); err != nil {
				return StoredScenes{}, err
			}
		}
	}
	for i := range relations {
		rr := &relations[i]
		if rr.skip {
			continue
		}
		r := rr.rec
		evID, err := evidenceIDFor(rr.passage)
		if err != nil {
			return StoredScenes{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO relationship_changes
			(analysis_id,through_chapter,stable_id,local_key,ordinal,from_character_id,to_character_id,kind,direction,scene_id,chapter,evidence_id,stage_revision)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, analysisID, through, r.StableID, r.LocalKey, r.Ordinal,
			r.FromCharacterID, r.ToCharacterID, r.Kind, r.Direction, r.SceneID, rr.chapter, evID, rec.StageRevision); err != nil {
			return StoredScenes{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return StoredScenes{}, err
	}
	return s.Scenes(ctx, owner, analysisID, through)
}

// Scenes returns the whole recorded scenes layer for one analysis and
// limit, scenes in telling order (start passage position) and
// relations in fold order. A missing or foreign analysis is
// ErrNotFound; an owned analysis with no scenes yet returns empty
// (non-nil) slices.
func (s *Store) Scenes(ctx context.Context, owner, analysisID string, through int) (StoredScenes, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || through < 0 {
		return StoredScenes{}, ErrNotFound
	}
	tx, err := s.db.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return StoredScenes{}, err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM analyses a JOIN works w ON w.id=a.work_id WHERE a.id=? AND a.owner=? AND w.erasing=0
		AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done'))`,
		analysisID, owner).Scan(&exists); err != nil {
		return StoredScenes{}, err
	}
	if !exists {
		return StoredScenes{}, ErrNotFound
	}
	out := StoredScenes{Through: through, Scenes: []StoredScene{}, Relations: []StoredRelation{}}
	participantsByScene := make(map[string][]StoredSceneParticipant)
	{
		rows, err := tx.QueryContext(ctx, `SELECT scene_id,character_id,role,ordinal FROM scene_participants
			WHERE analysis_id=? AND through_chapter=? ORDER BY scene_id,ordinal,character_id`, analysisID, through)
		if err != nil {
			return StoredScenes{}, err
		}
		for rows.Next() {
			var sid string
			var p StoredSceneParticipant
			if err := rows.Scan(&sid, &p.CharacterID, &p.Role, &p.Ordinal); err != nil {
				rows.Close()
				return StoredScenes{}, err
			}
			participantsByScene[sid] = append(participantsByScene[sid], p)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredScenes{}, err
		}
		rows.Close()
	}
	{
		rows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,ordinal,location,start_chapter,start_evidence_id,end_chapter,end_evidence_id
			FROM scenes WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
		if err != nil {
			return StoredScenes{}, err
		}
		type srow struct{ sc StoredScene }
		var list []srow
		for rows.Next() {
			var r srow
			if err := rows.Scan(&r.sc.ID, &r.sc.LocalKey, &r.sc.Ordinal, &r.sc.Location,
				&r.sc.StartChapter, &r.sc.StartEvidenceID, &r.sc.EndChapter, &r.sc.EndEvidenceID); err != nil {
				rows.Close()
				return StoredScenes{}, err
			}
			r.sc.Participants = []StoredSceneParticipant{}
			list = append(list, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredScenes{}, err
		}
		rows.Close()
		for _, r := range list {
			sc := r.sc
			sp, err := castPassageTx(ctx, tx, owner, analysisID, sc.StartEvidenceID)
			if err != nil {
				return StoredScenes{}, err
			}
			ep, err := castPassageTx(ctx, tx, owner, analysisID, sc.EndEvidenceID)
			if err != nil {
				return StoredScenes{}, err
			}
			sc.StartPassage, sc.EndPassage = sp, ep
			if ps, ok := participantsByScene[sc.ID]; ok {
				sc.Participants = ps
			}
			out.Scenes = append(out.Scenes, sc)
		}
	}
	sortStoredScenes(out.Scenes)
	{
		rows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,ordinal,from_character_id,to_character_id,kind,direction,scene_id,chapter,evidence_id
			FROM relationship_changes WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
		if err != nil {
			return StoredScenes{}, err
		}
		type rrow struct{ r StoredRelation }
		var list []rrow
		for rows.Next() {
			var rr rrow
			if err := rows.Scan(&rr.r.ID, &rr.r.LocalKey, &rr.r.Ordinal, &rr.r.FromCharacterID,
				&rr.r.ToCharacterID, &rr.r.Kind, &rr.r.Direction, &rr.r.SceneID, &rr.r.Chapter, &rr.r.EvidenceID); err != nil {
				rows.Close()
				return StoredScenes{}, err
			}
			list = append(list, rr)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredScenes{}, err
		}
		rows.Close()
		for _, rr := range list {
			r := rr.r
			p, err := castPassageTx(ctx, tx, owner, analysisID, r.EvidenceID)
			if err != nil {
				return StoredScenes{}, err
			}
			r.Passage = p
			out.Relations = append(out.Relations, r)
		}
	}
	sortStoredRelationsFold(out.Scenes, out.Relations)
	return out, nil
}

func sortStoredScenes(scenes []StoredScene) {
	sort.SliceStable(scenes, func(i, j int) bool {
		a, b := scenes[i], scenes[j]
		if a.StartChapter != b.StartChapter {
			return a.StartChapter < b.StartChapter
		}
		an, bn := 0, 0
		if a.StartPassage != nil {
			an = a.StartPassage.Original.Start
		}
		if b.StartPassage != nil {
			bn = b.StartPassage.Original.Start
		}
		if an != bn {
			return an < bn
		}
		if a.Ordinal != b.Ordinal {
			return a.Ordinal < b.Ordinal
		}
		return a.ID < b.ID
	})
}

// relationEffectiveStart returns the absolute original offset from
// which a transition takes effect: its scene's start, else its
// evidence passage start.
func relationEffectiveStart(r StoredRelation, sceneByID map[string]StoredScene) int {
	if r.SceneID != "" {
		if sc, ok := sceneByID[r.SceneID]; ok && sc.StartPassage != nil {
			return sc.StartPassage.Original.Start
		}
	}
	if r.Passage != nil {
		return r.Passage.Original.Start
	}
	return 0
}

func sortStoredRelationsFold(scenes []StoredScene, relations []StoredRelation) {
	sceneByID := make(map[string]StoredScene, len(scenes))
	for _, sc := range scenes {
		sceneByID[sc.ID] = sc
	}
	sort.SliceStable(relations, func(i, j int) bool {
		a, b := relations[i], relations[j]
		if a.Chapter != b.Chapter {
			return a.Chapter < b.Chapter
		}
		ea, eb := relationEffectiveStart(a, sceneByID), relationEffectiveStart(b, sceneByID)
		if ea != eb {
			return ea < eb
		}
		an, bn := 0, 0
		if a.Passage != nil {
			an = a.Passage.Original.Start
		}
		if b.Passage != nil {
			bn = b.Passage.Original.Start
		}
		if an != bn {
			return an < bn
		}
		if a.Ordinal != b.Ordinal {
			return a.Ordinal < b.Ordinal
		}
		return a.ID < b.ID
	})
}

// Scene returns one recorded scene by stable ID within its analysis
// and limit. Foreign, unknown and empty IDs are ErrNotFound.
func (s *Store) Scene(ctx context.Context, owner, analysisID string, through int, stableID string) (StoredScene, error) {
	if strings.TrimSpace(stableID) == "" {
		return StoredScene{}, ErrNotFound
	}
	all, err := s.Scenes(ctx, owner, analysisID, through)
	if err != nil {
		return StoredScene{}, err
	}
	for _, sc := range all.Scenes {
		if sc.ID == stableID {
			return sc, nil
		}
	}
	return StoredScene{}, ErrNotFound
}

// characterIDSetAt returns the cast character IDs recorded for one
// (owner, analysis, limit).
func (s *Store) characterIDSetAt(ctx context.Context, owner, analysisID string, through int) (map[string]bool, error) {
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT stable_id FROM characters c
		JOIN analyses a ON a.id=c.analysis_id WHERE a.owner=? AND a.id=? AND c.through_chapter=?`,
		owner, analysisID, through)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out[v] = true
	}
	return out, rows.Err()
}

func relationEdgeKey(r StoredRelation) string {
	if r.Direction == RelationDirected {
		return "d\x00" + r.FromCharacterID + "\x00" + r.ToCharacterID
	}
	a, b := r.FromCharacterID, r.ToCharacterID
	if b < a {
		a, b = b, a
	}
	return "m\x00" + a + "\x00" + b
}

// FoldRelations applies the included transitions in fold order and
// returns the resulting edges sorted deterministically. A 'none'
// transition deletes its pair's edge; any other kind replaces it.
// Exported so callers that filter transitions (atlas read
// revalidation) can recompute edges from the filtered set instead
// of dropping a filtered winner and losing the earlier edge.
func FoldRelations(included []StoredRelation) []StoredRelationEdge {
	state := make(map[string]StoredRelationEdge)
	for _, r := range included {
		key := relationEdgeKey(r)
		if r.Kind == RelationNone {
			delete(state, key)
			continue
		}
		from, to := r.FromCharacterID, r.ToCharacterID
		if r.Direction != RelationDirected && to < from {
			from, to = to, from
		}
		state[key] = StoredRelationEdge{
			FromCharacterID: from, ToCharacterID: to, Kind: r.Kind,
			Direction: r.Direction, SceneID: r.SceneID, Chapter: r.Chapter,
			TransitionID: r.ID, EvidenceID: r.EvidenceID, Passage: r.Passage,
		}
	}
	out := make([]StoredRelationEdge, 0, len(state))
	for _, e := range state {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].FromCharacterID != out[j].FromCharacterID {
			return out[i].FromCharacterID < out[j].FromCharacterID
		}
		if out[i].ToCharacterID != out[j].ToCharacterID {
			return out[i].ToCharacterID < out[j].ToCharacterID
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].TransitionID < out[j].TransitionID
	})
	return out
}

// validFoldTransitions drops transitions with a dangling character
// or effective-scene reference against the current cast/scene set,
// or with an invalid kind/direction pairing, so a fold never
// surfaces an edge the cast no longer contains. Callers recompute
// edges from the surviving transitions (FoldRelations), so dropping
// a corrupt latest transition restores the earlier edge instead of
// leaving a hole.
func validFoldTransitions(relations []StoredRelation, scenes []StoredScene, charIDs map[string]bool) []StoredRelation {
	sceneByID := make(map[string]bool, len(scenes))
	for _, sc := range scenes {
		sceneByID[sc.ID] = true
	}
	out := make([]StoredRelation, 0, len(relations))
	for _, r := range relations {
		if !charIDs[r.FromCharacterID] || !charIDs[r.ToCharacterID] {
			continue
		}
		if !ValidRelationKindDirection(r.Kind, r.Direction) {
			continue
		}
		if r.SceneID != "" && !sceneByID[r.SceneID] {
			continue
		}
		out = append(out, r)
	}
	return out
}

// RelationsAsOfScene folds the persisted transitions effective up to
// and including the named scene: transitions effective in that
// scene or an earlier one, plus scene-less transitions whose
// evidence lies no later than that scene's end. A scene that does
// not exist at this analysis and limit (including a later-limit or
// foreign scene) is ErrNotFound, indistinguishable from unknown.
// The fold is over stored rows only; it makes no provider call.
func (s *Store) RelationsAsOfScene(ctx context.Context, owner, analysisID string, through int, sceneID string) (StoredRelationFold, error) {
	empty := StoredRelationFold{Transitions: []StoredRelation{}, Edges: []StoredRelationEdge{}}
	if strings.TrimSpace(sceneID) == "" {
		return empty, ErrNotFound
	}
	all, err := s.Scenes(ctx, owner, analysisID, through)
	if err != nil {
		return empty, err
	}
	charIDs, err := s.characterIDSetAt(ctx, owner, analysisID, through)
	if err != nil {
		return empty, err
	}
	var cutoff *StoredScene
	sceneByID := make(map[string]StoredScene, len(all.Scenes))
	for i := range all.Scenes {
		sceneByID[all.Scenes[i].ID] = all.Scenes[i]
		if all.Scenes[i].ID == sceneID {
			cutoff = &all.Scenes[i]
		}
	}
	if cutoff == nil || cutoff.StartPassage == nil || cutoff.EndPassage == nil {
		return empty, ErrNotFound
	}
	valid := validFoldTransitions(all.Relations, all.Scenes, charIDs)
	included := make([]StoredRelation, 0, len(valid))
	for _, r := range valid {
		if r.SceneID != "" {
			sc, ok := sceneByID[r.SceneID]
			if !ok || sc.StartPassage == nil {
				continue
			}
			if sc.StartPassage.Original.Start <= cutoff.StartPassage.Original.Start {
				included = append(included, r)
			}
			continue
		}
		if r.Passage != nil && r.Passage.Original.Start < cutoff.EndPassage.Original.End {
			included = append(included, r)
		}
	}
	if included == nil {
		included = []StoredRelation{}
	}
	return StoredRelationFold{Transitions: included, Edges: FoldRelations(included)}, nil
}

// RelationsAsOfChapter folds the persisted transitions effective in
// or before the named chapter (effective chapter no later than the
// chapter and evidence no later than the chapter). A chapter before
// 1 or, at a restricted limit, beyond that limit is ErrNotFound.
// The fold is over stored rows only; it makes no provider call.
func (s *Store) RelationsAsOfChapter(ctx context.Context, owner, analysisID string, through, chapter int) (StoredRelationFold, error) {
	empty := StoredRelationFold{Transitions: []StoredRelation{}, Edges: []StoredRelationEdge{}}
	if chapter < 1 || (through != 0 && chapter > through) {
		return empty, ErrNotFound
	}
	all, err := s.Scenes(ctx, owner, analysisID, through)
	if err != nil {
		return empty, err
	}
	if through == 0 {
		// Whole-work limit: the chapter must still name a real
		// chapter of the work (99 is not silently "current").
		var workID string
		if err := s.db.Reader().QueryRowContext(ctx, `SELECT work_id FROM analyses WHERE id=? AND owner=?`, analysisID, owner).Scan(&workID); err != nil {
			return empty, err
		}
		doc, err := s.Document(ctx, owner, workID)
		if err != nil {
			return empty, err
		}
		if chapter > len(doc.Chapters) {
			return empty, ErrNotFound
		}
	}
	charIDs, err := s.characterIDSetAt(ctx, owner, analysisID, through)
	if err != nil {
		return empty, err
	}
	valid := validFoldTransitions(all.Relations, all.Scenes, charIDs)
	included := make([]StoredRelation, 0, len(valid))
	for _, r := range valid {
		if r.Chapter <= chapter && (r.Passage == nil || r.Passage.Chapter <= chapter) {
			included = append(included, r)
		}
	}
	if included == nil {
		included = []StoredRelation{}
	}
	return StoredRelationFold{Transitions: included, Edges: FoldRelations(included)}, nil
}
