package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"strings"

	"github.com/nrynss/keel/id"
	"github.com/nrynss/sagabreaker/internal/evidence"
)

// Illustration persistence: cleaned SVG drawings for one (analysis,
// reading limit), each anchored by one exact verified quote. Two kinds:
// "scene" (the important moment of a chapter or part) and "portrait" (one
// main character, referencing a cast character). The layer is additive
// like scenes/continuity: an identical replay is a no-op, the same stable
// ID with different content rejects the whole write, and a cast replace
// that changes the character ID set deletes the layer inside UpsertCast.
// The SVG stored here has already passed the atlas allowlist cleaner; this
// layer re-checks the size and the obvious unsafe markers as defence in
// depth, and the quote is re-resolved exact inside the limit.

const (
	IllustrationsStageName = "illustrations"

	// MaxIllustrationsPerBatch bounds one recorded batch: up to ten
	// scenes plus up to ten portraits.
	MaxIllustrationsPerBatch = 20

	IllustrationScene    = "scene"
	IllustrationPortrait = "portrait"

	// MaxIllustrationSVGBytes caps one stored drawing.
	MaxIllustrationSVGBytes = 64 * 1024
	maxIllustrationCaption  = 512
)

var illustrationKinds = map[string]bool{
	IllustrationScene: true, IllustrationPortrait: true,
}

// ValidIllustrationKind reports whether kind is "scene" or "portrait".
func ValidIllustrationKind(kind string) bool { return illustrationKinds[kind] }

// IllustrationRecord is one illustration to record. Quote is re-verified
// exact inside throughResolved; its resolved chapter must equal Chapter.
// CharacterID is required for portraits and forbidden for scenes.
type IllustrationRecord struct {
	StableID    string
	LocalKey    string
	Ordinal     int
	Kind        string
	Chapter     int
	Caption     string
	SVG         string
	Quote       evidence.Candidate
	CharacterID string
}

// IllustrationsRecord is one bounded illustrations batch. SkippedChapters
// lists chapters this batch deliberately leaves undrawn (a unit too short to
// hold a scene, or one whose retry came back without a usable drawing),
// sorted ascending. A skip is cleared when the chapter is drawn later.
type IllustrationsRecord struct {
	StageRevision   int64
	Illustrations   []IllustrationRecord
	SkippedChapters []int
}

// StoredIllustration is a recorded illustration with its verified passage.
type StoredIllustration struct {
	ID            string
	LocalKey      string
	Ordinal       int
	Kind          string
	Chapter       int
	Caption       string
	SVG           string
	Passage       *evidence.Passage
	EvidenceID    string
	CharacterID   string
	StageRevision int64
}

// StoredIllustrations is the whole recorded layer for one limit.
// SkippedChapters is the sorted list of chapters recorded as deliberately
// undrawn.
type StoredIllustrations struct {
	Through         int
	Illustrations   []StoredIllustration
	SkippedChapters []int
}

// basicSVGSafe is a second, cheap guard after the allowlist cleaner:
// a stored drawing starts as an svg root and carries none of the obvious
// active-content markers. It deliberately over-rejects rather than
// under-rejects.
func basicSVGSafe(svg string) bool {
	low := strings.ToLower(strings.TrimSpace(svg))
	if !strings.HasPrefix(low, "<svg") {
		return false
	}
	for _, bad := range []string{
		"<script", "<foreignobject", "<image", "<use", "<iframe", "<object", "<embed",
		"javascript:", "onload=", "onerror=", "onclick=", "onmouseover=", "xlink:href",
		`href="http`, `href='http`, "url(http", "url(//", "<!doctype", "<!entity",
	} {
		if strings.Contains(low, bad) {
			return false
		}
	}
	return true
}

func validateIllustrationsRecord(rec IllustrationsRecord) error {
	if rec.StageRevision < 0 || len(rec.Illustrations) > MaxIllustrationsPerBatch {
		return ErrInvalid
	}
	ids := make(map[string]bool, len(rec.Illustrations))
	ords := make(map[int]bool, len(rec.Illustrations))
	for _, il := range rec.Illustrations {
		caption := strings.TrimSpace(il.Caption)
		if strings.TrimSpace(il.StableID) == "" || strings.TrimSpace(il.LocalKey) == "" ||
			!illustrationKinds[il.Kind] || il.Chapter < 1 ||
			caption == "" || len(caption) > maxIllustrationCaption ||
			il.SVG == "" || len(il.SVG) > MaxIllustrationSVGBytes || !basicSVGSafe(il.SVG) ||
			il.Ordinal < 0 || ords[il.Ordinal] || ids[il.StableID] {
			return ErrInvalid
		}
		if il.Kind == IllustrationPortrait {
			if strings.TrimSpace(il.CharacterID) == "" {
				return ErrInvalid
			}
		} else if strings.TrimSpace(il.CharacterID) != "" {
			return ErrInvalid
		}
		ids[il.StableID] = true
		ords[il.Ordinal] = true
	}
	drawn := make(map[int]bool, len(rec.Illustrations))
	for _, il := range rec.Illustrations {
		if il.Kind == IllustrationScene {
			drawn[il.Chapter] = true
		}
	}
	prev := 0
	for _, ch := range rec.SkippedChapters {
		// Sorted, unique and positive: the list is a set, and its order is
		// part of the stored shape so a replay is byte-stable.
		if ch <= prev || drawn[ch] {
			return ErrInvalid
		}
		prev = ch
	}
	return nil
}

type resolvedIllustration struct {
	rec     IllustrationRecord
	passage *evidence.Passage
	skip    bool
}

// UpsertIllustrations atomically merges one bounded illustrations batch
// into the layer for one (analysis, limit). Every quote is resolved exact
// inside throughResolved before the transaction; inside it, portrait
// characters must be in the cast at the same limit and a stable ID already
// recorded with different content rejects the whole write. Identical
// replays are no-ops.
func (s *Store) UpsertIllustrations(ctx context.Context, owner, analysisID string, through, throughResolved int, rec IllustrationsRecord) (StoredIllustrations, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || through < 0 || throughResolved < 1 {
		return StoredIllustrations{}, ErrInvalid
	}
	if err := validateIllustrationsRecord(rec); err != nil {
		return StoredIllustrations{}, ErrInvalid
	}
	var workID string
	if err := s.db.Reader().QueryRowContext(ctx, `SELECT work_id FROM analyses WHERE id=? AND owner=?`, analysisID, owner).Scan(&workID); err != nil {
		return StoredIllustrations{}, err
	}
	doc, err := s.Document(ctx, owner, workID)
	if err != nil {
		return StoredIllustrations{}, err
	}
	start := doc.Body.Start
	for i := range doc.Chapters {
		doc.Chapters[i].Start = start
		start = doc.Chapters[i].End
	}
	if throughResolved > len(doc.Chapters) {
		return StoredIllustrations{}, ErrInvalid
	}
	if (through == 0 && throughResolved != len(doc.Chapters)) ||
		(through != 0 && throughResolved != through) {
		return StoredIllustrations{}, ErrInvalid
	}
	for _, ch := range rec.SkippedChapters {
		if ch > throughResolved {
			return StoredIllustrations{}, ErrInvalid
		}
	}
	var resolved []resolvedIllustration
	for _, il := range rec.Illustrations {
		if il.Quote.Chapter < 0 || il.Quote.Chapter > throughResolved {
			return StoredIllustrations{}, ErrInvalid
		}
		res, err := evidence.Resolve(doc, throughResolved, il.Quote)
		if err != nil {
			return StoredIllustrations{}, err
		}
		if res.Status != evidence.Exact || res.Passage == nil || res.Passage.Chapter != il.Chapter {
			return StoredIllustrations{}, ErrInvalid
		}
		il.Caption = strings.TrimSpace(il.Caption)
		resolved = append(resolved, resolvedIllustration{rec: il, passage: res.Passage})
	}

	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return StoredIllustrations{}, err
	}
	defer tx.Rollback()
	var txWork string
	if err := tx.QueryRowContext(ctx, `SELECT work_id FROM analyses WHERE id=? AND owner=?`, analysisID, owner).Scan(&txWork); err != nil {
		return StoredIllustrations{}, err
	}
	if txWork != workID {
		return StoredIllustrations{}, ErrInvalid
	}

	charIDs := make(map[string]bool)
	{
		rows, err := tx.QueryContext(ctx, `SELECT stable_id FROM characters WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
		if err != nil {
			return StoredIllustrations{}, err
		}
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				rows.Close()
				return StoredIllustrations{}, err
			}
			charIDs[v] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredIllustrations{}, err
		}
		rows.Close()
	}

	existing := map[string]StoredIllustration{}
	{
		rows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,ordinal,kind,chapter,caption,svg,quote_evidence_id,character_id
			FROM illustrations WHERE analysis_id=? AND through_chapter=? ORDER BY chapter,ordinal,stable_id`, analysisID, through)
		if err != nil {
			return StoredIllustrations{}, err
		}
		var list []StoredIllustration
		for rows.Next() {
			var il StoredIllustration
			if err := rows.Scan(&il.ID, &il.LocalKey, &il.Ordinal, &il.Kind, &il.Chapter, &il.Caption, &il.SVG,
				&il.EvidenceID, &il.CharacterID); err != nil {
				rows.Close()
				return StoredIllustrations{}, err
			}
			list = append(list, il)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredIllustrations{}, err
		}
		rows.Close()
		for _, il := range list {
			p, err := castPassageTx(ctx, tx, owner, analysisID, il.EvidenceID)
			if err != nil {
				return StoredIllustrations{}, err
			}
			il.Passage = p
			existing[il.ID] = il
		}
	}

	for i := range resolved {
		ri := &resolved[i]
		if ri.rec.Kind == IllustrationPortrait && !charIDs[ri.rec.CharacterID] {
			return StoredIllustrations{}, ErrInvalid
		}
		if ex, ok := existing[ri.rec.StableID]; ok {
			identical := ex.LocalKey == ri.rec.LocalKey && ex.Ordinal == ri.rec.Ordinal &&
				ex.Kind == ri.rec.Kind && ex.Chapter == ri.rec.Chapter &&
				ex.Caption == strings.TrimSpace(ri.rec.Caption) && ex.SVG == ri.rec.SVG &&
				ex.CharacterID == ri.rec.CharacterID &&
				ex.Passage != nil && passageKey(*ex.Passage) == passageKey(*ri.passage)
			if !identical {
				return StoredIllustrations{}, ErrInvalid
			}
			ri.skip = true
		}
	}

	evidenceIDs := map[string]string{}
	{
		erows, err := tx.QueryContext(ctx, `SELECT id,passage FROM evidence
			WHERE analysis_id=? AND through_chapter=? AND status='exact' ORDER BY rowid`, analysisID, throughResolved)
		if err != nil {
			return StoredIllustrations{}, err
		}
		for erows.Next() {
			var idv, data string
			if err := erows.Scan(&idv, &data); err != nil {
				erows.Close()
				return StoredIllustrations{}, err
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
			return StoredIllustrations{}, err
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

	for i := range resolved {
		ri := &resolved[i]
		if ri.skip {
			continue
		}
		evID, err := evidenceIDFor(ri.passage)
		if err != nil {
			return StoredIllustrations{}, err
		}
		charID := ""
		if ri.rec.Kind == IllustrationPortrait {
			charID = ri.rec.CharacterID
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO illustrations
			(analysis_id,through_chapter,stable_id,local_key,kind,ordinal,chapter,caption,svg,quote_evidence_id,character_id,stage_revision)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, analysisID, through, ri.rec.StableID, ri.rec.LocalKey, ri.rec.Kind, ri.rec.Ordinal,
			ri.rec.Chapter, strings.TrimSpace(ri.rec.Caption), ri.rec.SVG, evID, charID, rec.StageRevision); err != nil {
			return StoredIllustrations{}, err
		}
	}
	// A chapter drawn now is no longer skipped, and a skip is never recorded
	// for a chapter this layer already draws.
	for _, ri := range resolved {
		if ri.rec.Kind != IllustrationScene {
			continue
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM illustration_skips
			WHERE analysis_id=? AND through_chapter=? AND chapter=?`, analysisID, through, ri.rec.Chapter); err != nil {
			return StoredIllustrations{}, err
		}
	}
	for _, ch := range rec.SkippedChapters {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO illustration_skips
			(analysis_id,through_chapter,chapter,stage_revision)
			SELECT ?,?,?,? WHERE NOT EXISTS(SELECT 1 FROM illustrations
				WHERE analysis_id=? AND through_chapter=? AND chapter=? AND kind=?)`,
			analysisID, through, ch, rec.StageRevision, analysisID, through, ch, IllustrationScene); err != nil {
			return StoredIllustrations{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return StoredIllustrations{}, err
	}
	return s.Illustrations(ctx, owner, analysisID, through)
}

// Illustrations returns the whole recorded illustrations layer for one
// analysis and limit, in stored order. A missing or foreign analysis is
// ErrNotFound; an owned analysis with no illustrations returns an empty
// (non-nil) slice.
func (s *Store) Illustrations(ctx context.Context, owner, analysisID string, through int) (StoredIllustrations, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || through < 0 {
		return StoredIllustrations{}, ErrNotFound
	}
	tx, err := s.db.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return StoredIllustrations{}, err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM analyses a JOIN works w ON w.id=a.work_id WHERE a.id=? AND a.owner=? AND w.erasing=0
		AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done'))`,
		analysisID, owner).Scan(&exists); err != nil {
		return StoredIllustrations{}, err
	}
	if !exists {
		return StoredIllustrations{}, ErrNotFound
	}
	out := StoredIllustrations{Through: through, Illustrations: []StoredIllustration{}, SkippedChapters: []int{}}
	{
		srows, err := tx.QueryContext(ctx, `SELECT chapter FROM illustration_skips
			WHERE analysis_id=? AND through_chapter=? ORDER BY chapter`, analysisID, through)
		if err != nil {
			return StoredIllustrations{}, err
		}
		for srows.Next() {
			var ch int
			if err := srows.Scan(&ch); err != nil {
				srows.Close()
				return StoredIllustrations{}, err
			}
			out.SkippedChapters = append(out.SkippedChapters, ch)
		}
		if err := srows.Err(); err != nil {
			srows.Close()
			return StoredIllustrations{}, err
		}
		srows.Close()
	}
	rows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,ordinal,kind,chapter,caption,svg,quote_evidence_id,character_id,stage_revision
		FROM illustrations WHERE analysis_id=? AND through_chapter=? ORDER BY chapter,ordinal,stable_id`, analysisID, through)
	if err != nil {
		return StoredIllustrations{}, err
	}
	var list []StoredIllustration
	for rows.Next() {
		var il StoredIllustration
		if err := rows.Scan(&il.ID, &il.LocalKey, &il.Ordinal, &il.Kind, &il.Chapter, &il.Caption, &il.SVG,
			&il.EvidenceID, &il.CharacterID, &il.StageRevision); err != nil {
			rows.Close()
			return StoredIllustrations{}, err
		}
		list = append(list, il)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return StoredIllustrations{}, err
	}
	rows.Close()
	for _, il := range list {
		p, err := castPassageTx(ctx, tx, owner, analysisID, il.EvidenceID)
		if err != nil {
			return StoredIllustrations{}, err
		}
		il.Passage = p
		out.Illustrations = append(out.Illustrations, il)
	}
	sort.SliceStable(out.Illustrations, func(i, j int) bool {
		a, b := out.Illustrations[i], out.Illustrations[j]
		if a.Ordinal != b.Ordinal {
			return a.Ordinal < b.Ordinal
		}
		return a.ID < b.ID
	})
	return out, nil
}
