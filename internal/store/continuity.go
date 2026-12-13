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

// Continuity persistence (T7.1): tentative findings for one
// (analysis, reading limit), each anchored by two independent
// verified passages and optionally an alternative explanation with
// its own verified passage. This layer is additive like the scenes
// layer: recording it never rewrites cast rows, an identical replay
// is a no-op, and the same stable ID with different content rejects
// the whole write. Status is 'tentative' by construction — the
// schema admits no other value and Go never writes another — so a
// recorded finding can never be read back as a verdict. Suppressed
// candidates (unresolved, ambiguous, same-passage or beyond-limit
// anchors, ungrounded claims) never reach this table: they leave no
// row and no count behind, so a restricted reader cannot learn that
// a suppressed finding ever existed. Character references carry no
// foreign key (an overview replay re-inserts cast rows under the
// same stable IDs); membership in the cast at the same limit is
// validated inside the write transaction; a cast replace that
// changes the character ID set deletes this layer and supersedes
// the committed continuity stage rows in the same transaction
// (mirroring scenes, in UpsertCast), and the atlas read path
// additionally drops any finding whose characters left the cast.

const (
	MaxContinuityFindings = 10
	ContinuityStageName   = "continuity"

	FindingTentative = "tentative"

	FindingTimeline  = "timeline"
	FindingKnowledge = "knowledge"
	FindingObject    = "object"
	FindingIdentity  = "identity"

	maxFindingClaimBytes = 2048
	maxFindingAltBytes   = 2048
)

var findingKinds = map[string]bool{
	FindingTimeline: true, FindingKnowledge: true,
	FindingObject: true, FindingIdentity: true,
}

// ValidFindingKind reports whether kind is in the bounded finding
// vocabulary: timeline, knowledge, object or identity.
func ValidFindingKind(kind string) bool { return findingKinds[kind] }

// ContinuityFindingRecord is one tentative finding to record. The
// three evidence candidates are re-verified exact inside
// throughResolved here; EvidenceA and EvidenceB must resolve to
// distinct, non-overlapping passages (two independent anchors —
// the same passage twice is not a pair), and AltEvidence, when
// AltText is set, must resolve to a passage distinct from both.
// Claim and alternative wording grounding (every word occurring in
// the permitted source) is enforced by the atlas layer before
// recording, exactly as participant grounding is enforced there
// first and re-checked here for scenes.
type ContinuityFindingRecord struct {
	StableID     string
	LocalKey     string
	Ordinal      int
	Kind         string
	Claim        string
	CharacterIDs []string
	EvidenceA    evidence.Candidate
	EvidenceB    evidence.Candidate
	AltText      string // "" = no alternative explanation.
	AltEvidence  evidence.Candidate
	Recollection bool // Cached derivation: alternative passage lies in a recollection scene (recomputed on read; never part of identity).
}

// ContinuityRecord is one bounded continuity batch. An empty batch
// (an audit that found no supportable hypothesis) is a legitimate
// complete recording and is stored as an empty layer.
type ContinuityRecord struct {
	StageRevision int64
	Findings      []ContinuityFindingRecord
}

// StoredFinding is a recorded tentative finding with verified
// passages. Status is always FindingTentative.
type StoredFinding struct {
	ID            string
	LocalKey      string
	Ordinal       int
	Kind          string
	Status        string
	Claim         string
	CharacterIDs  []string
	EvidenceAID   string
	PassageA      *evidence.Passage
	EvidenceBID   string
	PassageB      *evidence.Passage
	AltText       string
	AltEvidenceID string
	AltPassage    *evidence.Passage
	Recollection  bool
}

// StoredContinuity is the whole recorded layer for one limit.
type StoredContinuity struct {
	Through  int
	Findings []StoredFinding
}

func validateContinuityRecord(rec ContinuityRecord) error {
	if rec.StageRevision < 0 || len(rec.Findings) > MaxContinuityFindings {
		return ErrInvalid
	}
	ids := make(map[string]bool, len(rec.Findings))
	ords := make(map[int]bool, len(rec.Findings))
	for _, f := range rec.Findings {
		if strings.TrimSpace(f.StableID) == "" || strings.TrimSpace(f.LocalKey) == "" ||
			strings.TrimSpace(f.Claim) == "" || len(f.Claim) > maxFindingClaimBytes ||
			len(f.AltText) > maxFindingAltBytes ||
			!findingKinds[f.Kind] ||
			f.Ordinal < 0 || ords[f.Ordinal] || ids[f.StableID] ||
			len(f.CharacterIDs) > MaxCastCharacters {
			return ErrInvalid
		}
		ids[f.StableID] = true
		ords[f.Ordinal] = true
		seen := make(map[string]bool, len(f.CharacterIDs))
		for _, cid := range f.CharacterIDs {
			if strings.TrimSpace(cid) == "" || seen[cid] {
				return ErrInvalid
			}
			seen[cid] = true
		}
		// An alternative is either fully present (text plus its
		// own quote) or fully absent; a text without a quote
		// would be an unverified explanation rescuing a finding,
		// which the hypothesis semantics forbid.
		if (strings.TrimSpace(f.AltText) == "") != (strings.TrimSpace(f.AltEvidence.Quote) == "") {
			return ErrInvalid
		}
		// The recollection flag names a property OF the alternative
		// passage, so it is meaningless (and rejected) without one.
		if f.Recollection && (strings.TrimSpace(f.AltText) == "" || strings.TrimSpace(f.AltEvidence.Quote) == "") {
			return ErrInvalid
		}
	}
	return nil
}

type resolvedFinding struct {
	rec  ContinuityFindingRecord
	a, b *evidence.Passage
	alt  *evidence.Passage // nil when no alternative.
	skip bool              // Identical finding already recorded (replay).
}

// passagesIndependent reports whether two passages are distinct
// anchors: different passage keys and non-overlapping original
// ranges. The same passage twice (or overlapping quotes of one
// passage) is one anchor, never independent support.
func passagesIndependent(x, y *evidence.Passage) bool {
	if x == nil || y == nil || passageKey(*x) == passageKey(*y) {
		return false
	}
	return x.Original.End <= y.Original.Start || y.Original.End <= x.Original.Start
}

// UpsertContinuity atomically merges one bounded continuity batch
// into the layer for one (analysis, limit). Every evidence
// candidate is resolved exactly inside throughResolved before the
// transaction; inside it, every referenced character must be in
// the cast at the same limit, anchors must be independent, and a
// stable ID already recorded with different content rejects the
// whole write. Identical replays are no-ops.
func (s *Store) UpsertContinuity(ctx context.Context, owner, analysisID string, through, throughResolved int, rec ContinuityRecord) (StoredContinuity, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || through < 0 || throughResolved < 1 {
		return StoredContinuity{}, ErrInvalid
	}
	if err := validateContinuityRecord(rec); err != nil {
		return StoredContinuity{}, ErrInvalid
	}
	var workID string
	if err := s.db.Reader().QueryRowContext(ctx, `SELECT work_id FROM analyses WHERE id=? AND owner=?`, analysisID, owner).Scan(&workID); err != nil {
		return StoredContinuity{}, err
	}
	doc, err := s.Document(ctx, owner, workID)
	if err != nil {
		return StoredContinuity{}, err
	}
	start := doc.Body.Start
	for i := range doc.Chapters {
		doc.Chapters[i].Start = start
		start = doc.Chapters[i].End
	}
	if throughResolved > len(doc.Chapters) {
		return StoredContinuity{}, ErrInvalid
	}
	if (through == 0 && throughResolved != len(doc.Chapters)) ||
		(through != 0 && throughResolved != through) {
		return StoredContinuity{}, ErrInvalid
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
	var findings []resolvedFinding
	for _, f := range rec.Findings {
		a, err := resolve(f.EvidenceA)
		if err != nil {
			return StoredContinuity{}, err
		}
		b, err := resolve(f.EvidenceB)
		if err != nil {
			return StoredContinuity{}, err
		}
		if !passagesIndependent(a, b) {
			return StoredContinuity{}, ErrInvalid
		}
		rf := resolvedFinding{rec: f, a: a, b: b}
		if strings.TrimSpace(f.AltText) != "" {
			alt, err := resolve(f.AltEvidence)
			if err != nil {
				return StoredContinuity{}, err
			}
			if !passagesIndependent(alt, a) || !passagesIndependent(alt, b) {
				return StoredContinuity{}, ErrInvalid
			}
			rf.alt = alt
		}
		findings = append(findings, rf)
	}

	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return StoredContinuity{}, err
	}
	defer tx.Rollback()
	var txWork string
	if err := tx.QueryRowContext(ctx, `SELECT work_id FROM analyses WHERE id=? AND owner=?`, analysisID, owner).Scan(&txWork); err != nil {
		return StoredContinuity{}, err
	}
	if txWork != workID {
		return StoredContinuity{}, ErrInvalid
	}

	charIDs := make(map[string]bool)
	{
		rows, err := tx.QueryContext(ctx, `SELECT stable_id FROM characters WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
		if err != nil {
			return StoredContinuity{}, err
		}
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				rows.Close()
				return StoredContinuity{}, err
			}
			charIDs[v] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredContinuity{}, err
		}
		rows.Close()
	}

	existing := make(map[string]*StoredFinding)
	{
		rows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,ordinal,kind,status,claim,character_ids,evidence_a_id,evidence_b_id,alt_text,alt_evidence_id,recollection
			FROM continuity_findings WHERE analysis_id=? AND through_chapter=? ORDER BY ordinal,stable_id`, analysisID, through)
		if err != nil {
			return StoredContinuity{}, err
		}
		type rrow struct{ f StoredFinding }
		var list []rrow
		for rows.Next() {
			var r rrow
			var charIDsJSON string
			var altID sql.NullString
			var recol int
			if err := rows.Scan(&r.f.ID, &r.f.LocalKey, &r.f.Ordinal, &r.f.Kind, &r.f.Status, &r.f.Claim, &charIDsJSON,
				&r.f.EvidenceAID, &r.f.EvidenceBID, &r.f.AltText, &altID, &recol); err != nil {
				rows.Close()
				return StoredContinuity{}, err
			}
			if altID.Valid {
				r.f.AltEvidenceID = altID.String
			}
			r.f.Recollection = recol != 0
			if err := json.Unmarshal([]byte(charIDsJSON), &r.f.CharacterIDs); err != nil {
				rows.Close()
				return StoredContinuity{}, ErrInvalid
			}
			list = append(list, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredContinuity{}, err
		}
		rows.Close()
		for _, r := range list {
			f := r.f
			pa, err := castPassageTx(ctx, tx, owner, analysisID, f.EvidenceAID)
			if err != nil {
				return StoredContinuity{}, err
			}
			pb, err := castPassageTx(ctx, tx, owner, analysisID, f.EvidenceBID)
			if err != nil {
				return StoredContinuity{}, err
			}
			f.PassageA, f.PassageB = pa, pb
			if f.AltEvidenceID != "" {
				palt, err := castPassageTx(ctx, tx, owner, analysisID, f.AltEvidenceID)
				if err != nil {
					return StoredContinuity{}, err
				}
				f.AltPassage = palt
			}
			existing[f.ID] = &f
		}
	}

	for i := range findings {
		rf := &findings[i]
		for _, cid := range rf.rec.CharacterIDs {
			if !charIDs[cid] {
				return StoredContinuity{}, ErrInvalid
			}
		}
		if ex, ok := existing[rf.rec.StableID]; ok {
			// Recollection is intentionally NOT part of identity:
			// it is a cached derivation of the scenes layer at
			// record time, recomputed on read, so a finding
			// recorded before the scenes layer landed replays
			// identically after it (and vice versa).
			identical := ex.LocalKey == rf.rec.LocalKey && ex.Ordinal == rf.rec.Ordinal &&
				ex.Kind == rf.rec.Kind && ex.Status == FindingTentative &&
				ex.Claim == rf.rec.Claim &&
				equalStringsForContinuity(ex.CharacterIDs, rf.rec.CharacterIDs) &&
				passageKey(*ex.PassageA) == passageKey(*rf.a) &&
				passageKey(*ex.PassageB) == passageKey(*rf.b) &&
				ex.AltText == strings.TrimSpace(rf.rec.AltText)
			if identical && rf.alt != nil {
				identical = ex.AltPassage != nil && passageKey(*ex.AltPassage) == passageKey(*rf.alt)
			} else if identical {
				identical = ex.AltPassage == nil && ex.AltText == ""
			}
			if !identical {
				return StoredContinuity{}, ErrInvalid
			}
			rf.skip = true
		}
	}

	evidenceIDs := make(map[string]string)
	{
		erows, err := tx.QueryContext(ctx, `SELECT id,passage FROM evidence
			WHERE analysis_id=? AND through_chapter=? AND status='exact' ORDER BY rowid`, analysisID, throughResolved)
		if err != nil {
			return StoredContinuity{}, err
		}
		for erows.Next() {
			var idv, data string
			if err := erows.Scan(&idv, &data); err != nil {
				erows.Close()
				return StoredContinuity{}, err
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
			return StoredContinuity{}, err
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

	for i := range findings {
		rf := &findings[i]
		if rf.skip {
			continue
		}
		f := rf.rec
		aID, err := evidenceIDFor(rf.a)
		if err != nil {
			return StoredContinuity{}, err
		}
		bID, err := evidenceIDFor(rf.b)
		if err != nil {
			return StoredContinuity{}, err
		}
		var altID any
		if rf.alt != nil {
			idv, err := evidenceIDFor(rf.alt)
			if err != nil {
				return StoredContinuity{}, err
			}
			altID = idv
		}
		charJSON, err := json.Marshal(nonNilStrings(f.CharacterIDs))
		if err != nil {
			return StoredContinuity{}, ErrInvalid
		}
		recol := 0
		if f.Recollection {
			recol = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO continuity_findings
			(analysis_id,through_chapter,stable_id,local_key,ordinal,kind,status,claim,character_ids,evidence_a_id,evidence_b_id,alt_text,alt_evidence_id,recollection,stage_revision)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, analysisID, through, f.StableID, f.LocalKey, f.Ordinal,
			f.Kind, FindingTentative, strings.TrimSpace(f.Claim), string(charJSON), aID, bID,
			strings.TrimSpace(f.AltText), altID, recol, rec.StageRevision); err != nil {
			return StoredContinuity{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return StoredContinuity{}, err
	}
	return s.Continuity(ctx, owner, analysisID, through)
}

func equalStringsForContinuity(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// Continuity returns the whole recorded continuity layer for one
// analysis and limit, findings in stored order. A missing or
// foreign analysis is ErrNotFound; an owned analysis with no
// findings yet returns an empty (non-nil) slice. Suppressed
// candidates leave no rows, so this read cannot reveal them.
func (s *Store) Continuity(ctx context.Context, owner, analysisID string, through int) (StoredContinuity, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || through < 0 {
		return StoredContinuity{}, ErrNotFound
	}
	tx, err := s.db.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return StoredContinuity{}, err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM analyses a JOIN works w ON w.id=a.work_id WHERE a.id=? AND a.owner=? AND w.erasing=0
		AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done'))`,
		analysisID, owner).Scan(&exists); err != nil {
		return StoredContinuity{}, err
	}
	if !exists {
		return StoredContinuity{}, ErrNotFound
	}
	out := StoredContinuity{Through: through, Findings: []StoredFinding{}}
	rows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,ordinal,kind,status,claim,character_ids,evidence_a_id,evidence_b_id,alt_text,alt_evidence_id,recollection
		FROM continuity_findings WHERE analysis_id=? AND through_chapter=? ORDER BY ordinal,stable_id`, analysisID, through)
	if err != nil {
		return StoredContinuity{}, err
	}
	type rrow struct{ f StoredFinding }
	var list []rrow
	for rows.Next() {
		var r rrow
		var charIDsJSON string
		var altID sql.NullString
		var recol int
		if err := rows.Scan(&r.f.ID, &r.f.LocalKey, &r.f.Ordinal, &r.f.Kind, &r.f.Status, &r.f.Claim, &charIDsJSON,
			&r.f.EvidenceAID, &r.f.EvidenceBID, &r.f.AltText, &altID, &recol); err != nil {
			rows.Close()
			return StoredContinuity{}, err
		}
		if altID.Valid {
			r.f.AltEvidenceID = altID.String
		}
		r.f.Recollection = recol != 0
		if err := json.Unmarshal([]byte(charIDsJSON), &r.f.CharacterIDs); err != nil {
			rows.Close()
			return StoredContinuity{}, ErrInvalid
		}
		if r.f.CharacterIDs == nil {
			r.f.CharacterIDs = []string{}
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return StoredContinuity{}, err
	}
	rows.Close()
	for _, r := range list {
		f := r.f
		pa, err := castPassageTx(ctx, tx, owner, analysisID, f.EvidenceAID)
		if err != nil {
			return StoredContinuity{}, err
		}
		pb, err := castPassageTx(ctx, tx, owner, analysisID, f.EvidenceBID)
		if err != nil {
			return StoredContinuity{}, err
		}
		f.PassageA, f.PassageB = pa, pb
		if f.AltEvidenceID != "" {
			palt, err := castPassageTx(ctx, tx, owner, analysisID, f.AltEvidenceID)
			if err != nil {
				return StoredContinuity{}, err
			}
			f.AltPassage = palt
		}
		out.Findings = append(out.Findings, f)
	}
	sort.SliceStable(out.Findings, func(i, j int) bool {
		if out.Findings[i].Ordinal != out.Findings[j].Ordinal {
			return out.Findings[i].Ordinal < out.Findings[j].Ordinal
		}
		return out.Findings[i].ID < out.Findings[j].ID
	})
	return out, nil
}
