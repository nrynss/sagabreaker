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

// Detail-beat persistence: the additive enrichment layer under the
// published overview cast. Recording detail beats never rewrites cast
// rows, and an identical replay of an already-recorded detail beat,
// event or thread link is a no-op, so enrichment preserves every
// already-published level byte for byte. A detail beat that already
// exists with different content (or a different parent) rejects the
// whole write. References to cast characters, threads and overview
// beats are validated against the same (analysis, limit) inside the
// write transaction; there are deliberately no foreign keys to cast
// tables, because an overview replay replaces cast rows under the same
// deterministic stable IDs and must not cascade-delete detail rows.
// UpsertCast deletes the whole detail layer in its own transaction
// whenever a replace changes the cast ID set, so detail references can
// never dangle across a regenerated cast; identical-ID replays
// preserve the layer.
// Thread status resolution follows a monotone merge: a resolution
// supersedes an open overlay, a later resolved chapter supersedes an
// earlier one, and ties keep the first record, so replays and
// out-of-order bounded stages converge deterministically. A resolved
// status is only ever recorded with a reveal chapter inside the limit
// the detail was generated under.

const (
	MaxDetailBeats     = 40
	MaxDetailEvents    = 40
	MaxThreadLinks     = 200
	MaxThreadUpdates   = 50
	BeatSourceOverview = "overview"
	BeatSourceDetail   = "detail"
	// DetailStageName is the analysis stage name whose committed rows
	// UpsertCast supersedes when a cast replace changes the ID set.
	DetailStageName = "beats"
	ThreadOpen      = "open"
	ThreadResolved  = "resolved"
)

var detailBeatKinds = castBeatKinds

var detailImportances = map[string]bool{
	"major": true, "supporting": true, "minor": true,
}

var threadStatuses = map[string]bool{
	ThreadOpen: true, ThreadResolved: true,
}

// DetailBeatRecord is one finer beat to record under a parent. StableID
// is Go-assigned by the atlas layer. RevealChapter 0 resolves to the
// evidence passage chapter. ChronologyChapter is an optional story-time
// anchor chapter (0 = not asserted), stored separately from the telling
// chapter (the evidence passage chapter) and the reveal chapter; this
// layer stores it verbatim and draws no chronology conclusions from it.
type DetailBeatRecord struct {
	StableID          string
	LocalKey          string
	Ordinal           int
	Title             string
	Kind              string
	Importance        string
	RevealChapter     int
	ChronologyChapter int
	CharacterIDs      []string
	ThreadIDs         []string
	Evidence          evidence.Candidate
}

// DetailEventRecord is one event to record for a detail beat: what
// happened, as distinct from what the beat says changed.
type DetailEventRecord struct {
	StableID string
	LocalKey string
	BeatID   string
	Ordinal  int
	Title    string
	Evidence evidence.Candidate
}

// ThreadLinkRecord is one ordered thread membership entry. BeatSource
// is BeatSourceOverview or BeatSourceDetail.
type ThreadLinkRecord struct {
	ThreadID   string
	BeatSource string
	BeatID     string
	Ordinal    int
}

// ThreadStatusRecord is one thread status overlay entry. Evidence is
// required for a resolved status and optional for open. ResolvedChapter
// 0 resolves to the evidence passage chapter for a resolved status.
type ThreadStatusRecord struct {
	ThreadID        string
	Status          string
	ResolvedChapter int
	Evidence        *evidence.Candidate
}

// DetailRecord is one bounded enrichment batch. ParentSource/ParentID
// name the parent every beat in the batch hangs under (both empty for
// a parentless batch). Beat ThreadIDs are recorded as thread links by
// the caller (see the atlas record builder), so ThreadLinks is the
// authoritative membership list for this batch.
type DetailRecord struct {
	StageRevision int64
	ParentSource  string
	ParentID      string
	Beats         []DetailBeatRecord
	Events        []DetailEventRecord
	ThreadLinks   []ThreadLinkRecord
	ThreadUpdates []ThreadStatusRecord
}

// StoredDetailBeat is a recorded detail beat with verified evidence,
// its participants and threads, and its parent edge (both empty when
// parentless).
type StoredDetailBeat struct {
	ID                string
	LocalKey          string
	Ordinal           int
	Title             string
	Kind              string
	Importance        string
	Chapter           int // Telling chapter: where the passage occurs.
	RevealChapter     int
	ChronologyChapter int
	ParentSource      string
	ParentID          string
	CharacterIDs      []string
	ThreadIDs         []string
	EvidenceID        string
	Passage           *evidence.Passage
}

// StoredDetailEvent is a recorded event with its verified passage.
type StoredDetailEvent struct {
	ID         string
	LocalKey   string
	BeatID     string
	Ordinal    int
	Title      string
	Chapter    int
	EvidenceID string
	Passage    *evidence.Passage
}

// StoredThreadLink is one recorded ordered thread membership entry.
type StoredThreadLink struct {
	ThreadID   string
	BeatSource string
	BeatID     string
	Ordinal    int
}

// StoredThreadStatus is one recorded thread status overlay.
type StoredThreadStatus struct {
	ThreadID        string
	Status          string
	ResolvedChapter int
	EvidenceID      string
	Passage         *evidence.Passage
	StageRevision   int64
}

// StoredDetail is the whole recorded detail layer for one limit.
type StoredDetail struct {
	Through  int
	Beats    []StoredDetailBeat
	Events   []StoredDetailEvent
	Links    []StoredThreadLink
	Statuses []StoredThreadStatus
}

func validateDetailRecord(rec DetailRecord) error {
	// Note: ThreadLinks has no per-record cap here. Cumulative merged
	// membership (existing links rewritten with fresh ordinals by a
	// later bounded stage) may exceed MaxThreadLinks in total; the cap
	// applies to NEW links per batch and is enforced in UpsertDetail
	// against the stored link set.
	if rec.StageRevision < 0 || len(rec.Beats) > MaxDetailBeats ||
		len(rec.Events) > MaxDetailEvents ||
		len(rec.ThreadUpdates) > MaxThreadUpdates {
		return ErrInvalid
	}
	if len(rec.Beats)+len(rec.Events)+len(rec.ThreadLinks)+len(rec.ThreadUpdates) == 0 {
		return ErrInvalid
	}
	if (rec.ParentSource == "") != (rec.ParentID == "") {
		return ErrInvalid
	}
	if rec.ParentSource != "" && rec.ParentSource != BeatSourceOverview && rec.ParentSource != BeatSourceDetail {
		return ErrInvalid
	}
	beatIDs := make(map[string]bool, len(rec.Beats))
	ordinals := make(map[int]bool, len(rec.Beats))
	for _, b := range rec.Beats {
		if strings.TrimSpace(b.StableID) == "" || strings.TrimSpace(b.LocalKey) == "" ||
			strings.TrimSpace(b.Title) == "" || !detailBeatKinds[b.Kind] || !detailImportances[b.Importance] ||
			b.Ordinal < 0 || ordinals[b.Ordinal] || b.RevealChapter < 0 || b.ChronologyChapter < 0 ||
			b.CharacterIDs == nil || b.ThreadIDs == nil ||
			len(b.CharacterIDs) > MaxCastCharacters || len(b.ThreadIDs) > MaxCastThreads {
			return ErrInvalid
		}
		if beatIDs[b.StableID] {
			return ErrInvalid
		}
		beatIDs[b.StableID] = true
		ordinals[b.Ordinal] = true
		seen := make(map[string]bool, len(b.CharacterIDs))
		for _, cid := range b.CharacterIDs {
			if strings.TrimSpace(cid) == "" || seen[cid] {
				return ErrInvalid
			}
			seen[cid] = true
		}
		seen = make(map[string]bool, len(b.ThreadIDs))
		for _, tid := range b.ThreadIDs {
			if strings.TrimSpace(tid) == "" || seen[tid] {
				return ErrInvalid
			}
			seen[tid] = true
		}
	}
	eventIDs := make(map[string]bool, len(rec.Events))
	eventBeats := make(map[string]bool, len(rec.Events))
	ordinals = make(map[int]bool, len(rec.Events))
	for _, e := range rec.Events {
		if strings.TrimSpace(e.StableID) == "" || strings.TrimSpace(e.LocalKey) == "" ||
			strings.TrimSpace(e.BeatID) == "" || strings.TrimSpace(e.Title) == "" ||
			e.Ordinal < 0 || ordinals[e.Ordinal] || eventIDs[e.StableID] || eventBeats[e.BeatID] {
			return ErrInvalid
		}
		eventIDs[e.StableID] = true
		eventBeats[e.BeatID] = true
		ordinals[e.Ordinal] = true
	}
	linkKeys := make(map[string]bool, len(rec.ThreadLinks))
	threadsByBeat := make(map[string]map[string]bool)
	for _, l := range rec.ThreadLinks {
		if strings.TrimSpace(l.ThreadID) == "" || strings.TrimSpace(l.BeatID) == "" ||
			(l.BeatSource != BeatSourceOverview && l.BeatSource != BeatSourceDetail) || l.Ordinal < 0 {
			return ErrInvalid
		}
		k := l.ThreadID + "\x00" + l.BeatSource + "\x00" + l.BeatID
		if linkKeys[k] {
			return ErrInvalid
		}
		linkKeys[k] = true
		if l.BeatSource == BeatSourceDetail {
			m, ok := threadsByBeat[l.BeatID]
			if !ok {
				m = map[string]bool{}
				threadsByBeat[l.BeatID] = m
			}
			m[l.ThreadID] = true
		}
	}
	// Consistency between a beat's declared ThreadIDs and the detail
	// thread links naming it in this record: a thread declared without
	// its link, or a link to a thread the beat does not declare, is
	// rejected at first write. Stored beats derive ThreadIDs from
	// thread_beats, so an inconsistent record could never replay
	// identically. (Links to beats not in this record are unaffected.)
	for _, b := range rec.Beats {
		linked := threadsByBeat[b.StableID]
		if len(linked) != len(b.ThreadIDs) {
			return ErrInvalid
		}
		for _, tid := range b.ThreadIDs {
			if !linked[tid] {
				return ErrInvalid
			}
		}
	}
	updateThreads := make(map[string]bool, len(rec.ThreadUpdates))
	for _, u := range rec.ThreadUpdates {
		if strings.TrimSpace(u.ThreadID) == "" || !threadStatuses[u.Status] ||
			u.ResolvedChapter < 0 || updateThreads[u.ThreadID] {
			return ErrInvalid
		}
		updateThreads[u.ThreadID] = true
		if u.Status == ThreadResolved && u.Evidence == nil {
			return ErrInvalid
		}
		if u.Status == ThreadOpen && u.ResolvedChapter != 0 {
			return ErrInvalid
		}
	}
	return nil
}

type resolvedDetailBeat struct {
	rec     DetailBeatRecord
	passage *evidence.Passage
	reveal  int
	skip    bool // Identical beat already recorded (replay).
}

type resolvedDetailEvent struct {
	rec     DetailEventRecord
	passage *evidence.Passage
	skip    bool
}

type resolvedThreadUpdate struct {
	rec             ThreadStatusRecord
	passage         *evidence.Passage // Nil only for an evidence-free open update.
	resolvedChapter int
}

// UpsertDetail atomically merges one bounded enrichment batch into the
// detail layer for one (analysis, limit). Every evidence candidate is
// resolved exactly inside throughResolved before the transaction, and
// every reference (parent, participants, threads, link beats, event
// beats) is validated against the same analysis and limit inside it:
// a dangling, foreign, other-limit or cross-scope reference, a cyclic
// or self-referential parent edge, an unrevealed resolution, or a
// detail beat/event ID already recorded with different content fails
// the whole write with ErrInvalid and stores nothing. Identical
// replays are no-ops. Existing cast rows are never touched.
func (s *Store) UpsertDetail(ctx context.Context, owner, analysisID string, through, throughResolved int, rec DetailRecord) (StoredDetail, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || through < 0 || throughResolved < 1 {
		return StoredDetail{}, ErrInvalid
	}
	if err := validateDetailRecord(rec); err != nil {
		return StoredDetail{}, err
	}
	var workID string
	if err := s.db.Reader().QueryRowContext(ctx, `SELECT work_id FROM analyses WHERE id=? AND owner=?`, analysisID, owner).Scan(&workID); err != nil {
		return StoredDetail{}, err
	}
	doc, err := s.Document(ctx, owner, workID)
	if err != nil {
		return StoredDetail{}, err
	}
	start := doc.Body.Start
	for i := range doc.Chapters {
		doc.Chapters[i].Start = start
		start = doc.Chapters[i].End
	}
	if throughResolved > len(doc.Chapters) {
		return StoredDetail{}, ErrInvalid
	}
	if (through == 0 && throughResolved != len(doc.Chapters)) ||
		(through != 0 && throughResolved != through) {
		return StoredDetail{}, ErrInvalid
	}
	resolve := func(c evidence.Candidate) (*evidence.Passage, error) {
		res, err := evidence.Resolve(doc, throughResolved, c)
		if err != nil {
			return nil, err
		}
		if res.Status != evidence.Exact || res.Passage == nil {
			return nil, ErrInvalid
		}
		return res.Passage, nil
	}
	var beats []resolvedDetailBeat
	for _, b := range rec.Beats {
		if b.Evidence.Chapter < 0 || b.Evidence.Chapter > throughResolved ||
			b.RevealChapter > throughResolved || b.ChronologyChapter > throughResolved {
			return StoredDetail{}, ErrInvalid
		}
		p, err := resolve(b.Evidence)
		if err != nil {
			return StoredDetail{}, err
		}
		reveal := b.RevealChapter
		if reveal == 0 {
			reveal = p.Chapter
		}
		if reveal < p.Chapter {
			return StoredDetail{}, ErrInvalid
		}
		beats = append(beats, resolvedDetailBeat{rec: b, passage: p, reveal: reveal})
	}
	var events []resolvedDetailEvent
	for _, e := range rec.Events {
		if e.Evidence.Chapter < 0 || e.Evidence.Chapter > throughResolved {
			return StoredDetail{}, ErrInvalid
		}
		p, err := resolve(e.Evidence)
		if err != nil {
			return StoredDetail{}, err
		}
		events = append(events, resolvedDetailEvent{rec: e, passage: p})
	}
	var updates []resolvedThreadUpdate
	for _, u := range rec.ThreadUpdates {
		ru := resolvedThreadUpdate{rec: u}
		if u.Evidence != nil {
			if u.Evidence.Chapter < 0 || u.Evidence.Chapter > throughResolved {
				return StoredDetail{}, ErrInvalid
			}
			p, err := resolve(*u.Evidence)
			if err != nil {
				return StoredDetail{}, err
			}
			ru.passage = p
		}
		if u.Status == ThreadResolved {
			rc := u.ResolvedChapter
			if rc == 0 {
				rc = ru.passage.Chapter
			}
			// An unrevealed resolution can never be recorded: the
			// reveal must lie inside the limit and must not precede
			// its supporting evidence.
			if rc < 1 || rc > throughResolved || rc < ru.passage.Chapter {
				return StoredDetail{}, ErrInvalid
			}
			ru.resolvedChapter = rc
		}
		updates = append(updates, ru)
	}

	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return StoredDetail{}, err
	}
	defer tx.Rollback()
	var txWork string
	if err := tx.QueryRowContext(ctx, `SELECT work_id FROM analyses WHERE id=? AND owner=?`, analysisID, owner).Scan(&txWork); err != nil {
		return StoredDetail{}, err
	}
	if txWork != workID {
		return StoredDetail{}, ErrInvalid
	}

	// Reference sets at this (analysis, limit) only.
	charIDs := make(map[string]bool)
	rows, err := tx.QueryContext(ctx, `SELECT stable_id FROM characters WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
	if err != nil {
		return StoredDetail{}, err
	}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return StoredDetail{}, err
		}
		charIDs[v] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return StoredDetail{}, err
	}
	rows.Close()

	threadChapter := make(map[string]int)
	rows, err = tx.QueryContext(ctx, `SELECT stable_id,chapter FROM threads WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
	if err != nil {
		return StoredDetail{}, err
	}
	for rows.Next() {
		var v string
		var ch int
		if err := rows.Scan(&v, &ch); err != nil {
			rows.Close()
			return StoredDetail{}, err
		}
		threadChapter[v] = ch
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return StoredDetail{}, err
	}
	rows.Close()

	overviewBeatIDs := make(map[string]bool)
	rows, err = tx.QueryContext(ctx, `SELECT stable_id FROM beats WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
	if err != nil {
		return StoredDetail{}, err
	}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			rows.Close()
			return StoredDetail{}, err
		}
		overviewBeatIDs[v] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return StoredDetail{}, err
	}
	rows.Close()

	// Existing detail beats, their links and their parent edges.
	existingBeats := make(map[string]*StoredDetailBeat)
	{
		brows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,ordinal,title,kind,importance,chapter,reveal_chapter,chronology_chapter,evidence_id
			FROM detail_beats WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
		if err != nil {
			return StoredDetail{}, err
		}
		type brow struct {
			b StoredDetailBeat
		}
		var list []brow
		for brows.Next() {
			var r brow
			if err := brows.Scan(&r.b.ID, &r.b.LocalKey, &r.b.Ordinal, &r.b.Title, &r.b.Kind, &r.b.Importance,
				&r.b.Chapter, &r.b.RevealChapter, &r.b.ChronologyChapter, &r.b.EvidenceID); err != nil {
				brows.Close()
				return StoredDetail{}, err
			}
			r.b.CharacterIDs = []string{}
			r.b.ThreadIDs = []string{}
			list = append(list, r)
		}
		if err := brows.Err(); err != nil {
			brows.Close()
			return StoredDetail{}, err
		}
		brows.Close()
		for _, r := range list {
			b := r.b
			p, err := castPassageTx(ctx, tx, owner, analysisID, b.EvidenceID)
			if err != nil {
				return StoredDetail{}, err
			}
			b.Passage = p
			existingBeats[b.ID] = &b
		}
	}
	existingEvents := make(map[string]*StoredDetailEvent)
	existingEventByBeat := make(map[string]*StoredDetailEvent)
	{
		erows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,beat_id,ordinal,title,chapter,evidence_id
			FROM detail_events WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
		if err != nil {
			return StoredDetail{}, err
		}
		type erow struct{ e StoredDetailEvent }
		var list []erow
		for erows.Next() {
			var r erow
			if err := erows.Scan(&r.e.ID, &r.e.LocalKey, &r.e.BeatID, &r.e.Ordinal, &r.e.Title, &r.e.Chapter, &r.e.EvidenceID); err != nil {
				erows.Close()
				return StoredDetail{}, err
			}
			list = append(list, r)
		}
		if err := erows.Err(); err != nil {
			erows.Close()
			return StoredDetail{}, err
		}
		erows.Close()
		for _, r := range list {
			e := r.e
			p, err := castPassageTx(ctx, tx, owner, analysisID, e.EvidenceID)
			if err != nil {
				return StoredDetail{}, err
			}
			e.Passage = p
			ev := e
			existingEvents[e.ID] = &ev
			existingEventByBeat[e.BeatID] = &ev
		}
	}
	edges := make(map[string][2]string) // child key -> parent key ("source:id")
	{
		crows, err := tx.QueryContext(ctx, `SELECT parent_source,parent_id,child_id FROM beat_children
			WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
		if err != nil {
			return StoredDetail{}, err
		}
		for crows.Next() {
			var ps, pid, child string
			if err := crows.Scan(&ps, &pid, &child); err != nil {
				crows.Close()
				return StoredDetail{}, err
			}
			edges[BeatSourceDetail+":"+child] = [2]string{ps, pid}
			if b, ok := existingBeats[child]; ok {
				b.ParentSource, b.ParentID = ps, pid
			}
		}
		if err := crows.Err(); err != nil {
			crows.Close()
			return StoredDetail{}, err
		}
		crows.Close()
	}
	// Participants, thread membership and status rows for existing beats.
	{
		prows, err := tx.QueryContext(ctx, `SELECT beat_id,character_id FROM detail_beat_characters
			WHERE analysis_id=? AND through_chapter=? ORDER BY beat_id,ordinal,character_id`, analysisID, through)
		if err != nil {
			return StoredDetail{}, err
		}
		for prows.Next() {
			var bid, cid string
			if err := prows.Scan(&bid, &cid); err != nil {
				prows.Close()
				return StoredDetail{}, err
			}
			if b, ok := existingBeats[bid]; ok {
				b.CharacterIDs = append(b.CharacterIDs, cid)
			}
		}
		if err := prows.Err(); err != nil {
			prows.Close()
			return StoredDetail{}, err
		}
		prows.Close()
		lrows, err := tx.QueryContext(ctx, `SELECT thread_id,beat_source,beat_id FROM thread_beats
			WHERE analysis_id=? AND through_chapter=? ORDER BY thread_id,ordinal,beat_source,beat_id`, analysisID, through)
		if err != nil {
			return StoredDetail{}, err
		}
		for lrows.Next() {
			var tid, src, bid string
			if err := lrows.Scan(&tid, &src, &bid); err != nil {
				lrows.Close()
				return StoredDetail{}, err
			}
			if src == BeatSourceDetail {
				if b, ok := existingBeats[bid]; ok {
					b.ThreadIDs = append(b.ThreadIDs, tid)
				}
			}
		}
		if err := lrows.Err(); err != nil {
			lrows.Close()
			return StoredDetail{}, err
		}
		lrows.Close()
	}
	existingStatus := make(map[string]*StoredThreadStatus)
	{
		srows, err := tx.QueryContext(ctx, `SELECT thread_id,status,resolved_chapter,evidence_id FROM thread_status
			WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
		if err != nil {
			return StoredDetail{}, err
		}
		type srow struct {
			st   StoredThreadStatus
			evID sql.NullString
		}
		var list []srow
		for srows.Next() {
			var r srow
			if err := srows.Scan(&r.st.ThreadID, &r.st.Status, &r.st.ResolvedChapter, &r.evID); err != nil {
				srows.Close()
				return StoredDetail{}, err
			}
			r.st.EvidenceID = r.evID.String
			list = append(list, r)
		}
		if err := srows.Err(); err != nil {
			srows.Close()
			return StoredDetail{}, err
		}
		srows.Close()
		for _, r := range list {
			st := r.st
			if st.EvidenceID != "" {
				p, err := castPassageTx(ctx, tx, owner, analysisID, st.EvidenceID)
				if err != nil {
					return StoredDetail{}, err
				}
				st.Passage = p
			}
			existingStatus[st.ThreadID] = &st
		}
	}

	recordBeatIDs := make(map[string]bool, len(beats))
	for i := range beats {
		recordBeatIDs[beats[i].rec.StableID] = true
	}
	// Parent must exist at this limit (or be empty). A parent named by
	// this very batch would be an intra-batch level, which this layer
	// does not accept: parents come from already-published levels.
	if rec.ParentID != "" {
		if recordBeatIDs[rec.ParentID] {
			return StoredDetail{}, ErrInvalid
		}
		switch rec.ParentSource {
		case BeatSourceOverview:
			if !overviewBeatIDs[rec.ParentID] {
				return StoredDetail{}, ErrInvalid
			}
		case BeatSourceDetail:
			if _, ok := existingBeats[rec.ParentID]; !ok {
				return StoredDetail{}, ErrInvalid
			}
		default:
			return StoredDetail{}, ErrInvalid
		}
	}

	nodeKey := func(source, id string) string { return source + ":" + id }
	for i := range beats {
		rb := &beats[i]
		b := rb.rec
		if overviewBeatIDs[b.StableID] {
			return StoredDetail{}, ErrInvalid
		}
		if rec.ParentID != "" && rec.ParentSource == BeatSourceDetail && rec.ParentID == b.StableID {
			return StoredDetail{}, ErrInvalid // Self-loop.
		}
		for _, cid := range b.CharacterIDs {
			if !charIDs[cid] {
				return StoredDetail{}, ErrInvalid
			}
		}
		for _, tid := range b.ThreadIDs {
			if _, ok := threadChapter[tid]; !ok {
				return StoredDetail{}, ErrInvalid
			}
		}
		if ex, ok := existingBeats[b.StableID]; ok {
			identical := ex.LocalKey == b.LocalKey && ex.Ordinal == b.Ordinal && ex.Title == b.Title &&
				ex.Kind == b.Kind && ex.Importance == b.Importance && ex.Chapter == rb.passage.Chapter &&
				ex.RevealChapter == rb.reveal && ex.ChronologyChapter == b.ChronologyChapter &&
				ex.ParentSource == rec.ParentSource && ex.ParentID == rec.ParentID &&
				passageKey(*ex.Passage) == passageKey(*rb.passage) &&
				equalStrings(ex.CharacterIDs, b.CharacterIDs) && equalStringSet(ex.ThreadIDs, b.ThreadIDs)
			if !identical {
				return StoredDetail{}, ErrInvalid
			}
			rb.skip = true
			continue
		}
		if rec.ParentID != "" {
			edges[nodeKey(BeatSourceDetail, b.StableID)] = [2]string{rec.ParentSource, rec.ParentID}
		}
	}
	if hasCycle(edges) {
		return StoredDetail{}, ErrInvalid
	}

	for i := range events {
		re := &events[i]
		e := re.rec
		_, inRecord := recordBeatIDs[e.BeatID]
		_, inExisting := existingBeats[e.BeatID]
		if !inRecord && !inExisting {
			return StoredDetail{}, ErrInvalid
		}
		if ex, ok := existingEvents[e.StableID]; ok {
			identical := ex.LocalKey == e.LocalKey && ex.BeatID == e.BeatID && ex.Ordinal == e.Ordinal &&
				ex.Title == e.Title && ex.Chapter == re.passage.Chapter &&
				passageKey(*ex.Passage) == passageKey(*re.passage)
			if !identical {
				return StoredDetail{}, ErrInvalid
			}
			re.skip = true
			continue
		}
		if _, taken := existingEventByBeat[e.BeatID]; taken {
			return StoredDetail{}, ErrInvalid
		}
	}
	// New-link cap: MaxThreadLinks bounds links first introduced by
	// one batch. Rewrites of already-stored links (merged re-ranking
	// by the atlas record builder) are exempt, so cumulative
	// membership past the cap does not poison later stages.
	existingLinkKeys := make(map[string]bool)
	{
		krows, err := tx.QueryContext(ctx, `SELECT thread_id,beat_source,beat_id FROM thread_beats
			WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
		if err != nil {
			return StoredDetail{}, err
		}
		for krows.Next() {
			var tid, src, bid string
			if err := krows.Scan(&tid, &src, &bid); err != nil {
				krows.Close()
				return StoredDetail{}, err
			}
			existingLinkKeys[tid+"\x00"+src+"\x00"+bid] = true
		}
		if err := krows.Err(); err != nil {
			krows.Close()
			return StoredDetail{}, err
		}
		krows.Close()
	}
	newLinks := 0
	for _, l := range rec.ThreadLinks {
		if _, ok := threadChapter[l.ThreadID]; !ok {
			return StoredDetail{}, ErrInvalid
		}
		switch l.BeatSource {
		case BeatSourceOverview:
			if !overviewBeatIDs[l.BeatID] {
				return StoredDetail{}, ErrInvalid
			}
		case BeatSourceDetail:
			if !recordBeatIDs[l.BeatID] {
				if _, ok := existingBeats[l.BeatID]; !ok {
					return StoredDetail{}, ErrInvalid
				}
			}
		default:
			return StoredDetail{}, ErrInvalid
		}
		if !existingLinkKeys[l.ThreadID+"\x00"+l.BeatSource+"\x00"+l.BeatID] {
			newLinks++
		}
	}
	if newLinks > MaxThreadLinks {
		return StoredDetail{}, ErrInvalid
	}
	for _, u := range updates {
		thChapter, ok := threadChapter[u.rec.ThreadID]
		if !ok {
			return StoredDetail{}, ErrInvalid
		}
		if u.rec.Status == ThreadResolved && u.resolvedChapter < thChapter {
			return StoredDetail{}, ErrInvalid
		}
	}

	evidenceIDs := make(map[string]string)
	{
		erows, err := tx.QueryContext(ctx, `SELECT id,passage FROM evidence
			WHERE analysis_id=? AND through_chapter=? AND status='exact' ORDER BY rowid`, analysisID, throughResolved)
		if err != nil {
			return StoredDetail{}, err
		}
		for erows.Next() {
			var idv, data string
			if err := erows.Scan(&idv, &data); err != nil {
				erows.Close()
				return StoredDetail{}, err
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
			return StoredDetail{}, err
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

	for i := range beats {
		rb := &beats[i]
		if rb.skip {
			continue
		}
		b := rb.rec
		evID, err := evidenceIDFor(rb.passage)
		if err != nil {
			return StoredDetail{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO detail_beats
			(analysis_id,through_chapter,stable_id,local_key,ordinal,title,kind,importance,chapter,reveal_chapter,chronology_chapter,evidence_id,stage_revision)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, analysisID, through, b.StableID, b.LocalKey, b.Ordinal,
			b.Title, b.Kind, b.Importance, rb.passage.Chapter, rb.reveal, b.ChronologyChapter, evID, rec.StageRevision); err != nil {
			return StoredDetail{}, err
		}
		for j, cid := range b.CharacterIDs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO detail_beat_characters
				(analysis_id,through_chapter,beat_id,character_id,ordinal) VALUES(?,?,?,?,?)`,
				analysisID, through, b.StableID, cid, j); err != nil {
				return StoredDetail{}, err
			}
		}
		if rec.ParentID != "" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO beat_children
				(analysis_id,through_chapter,parent_source,parent_id,child_id,ordinal) VALUES(?,?,?,?,?,?)`,
				analysisID, through, rec.ParentSource, rec.ParentID, b.StableID, b.Ordinal); err != nil {
				return StoredDetail{}, err
			}
		}
	}
	for i := range events {
		re := &events[i]
		if re.skip {
			continue
		}
		e := re.rec
		evID, err := evidenceIDFor(re.passage)
		if err != nil {
			return StoredDetail{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO detail_events
			(analysis_id,through_chapter,stable_id,local_key,beat_id,ordinal,title,chapter,evidence_id)
			VALUES(?,?,?,?,?,?,?,?,?)`, analysisID, through, e.StableID, e.LocalKey, e.BeatID, e.Ordinal,
			e.Title, re.passage.Chapter, evID); err != nil {
			return StoredDetail{}, err
		}
	}
	for _, l := range rec.ThreadLinks {
		if _, err := tx.ExecContext(ctx, `INSERT INTO thread_beats
			(analysis_id,through_chapter,thread_id,beat_source,beat_id,ordinal) VALUES(?,?,?,?,?,?)
			ON CONFLICT(analysis_id,through_chapter,thread_id,beat_source,beat_id) DO UPDATE SET ordinal=excluded.ordinal`,
			analysisID, through, l.ThreadID, l.BeatSource, l.BeatID, l.Ordinal); err != nil {
			return StoredDetail{}, err
		}
	}
	for _, u := range updates {
		ex, exists := existingStatus[u.rec.ThreadID]
		if exists {
			// Monotone merge (see package comment): keep the stronger
			// record; a replay of a weaker stage changes nothing.
			if u.rec.Status == ThreadOpen {
				continue
			}
			if ex.Status == ThreadResolved && u.resolvedChapter <= ex.ResolvedChapter {
				continue
			}
		}
		var evID any
		if u.passage != nil {
			got, err := evidenceIDFor(u.passage)
			if err != nil {
				return StoredDetail{}, err
			}
			evID = got
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO thread_status
			(analysis_id,through_chapter,thread_id,status,resolved_chapter,evidence_id,stage_revision)
			VALUES(?,?,?,?,?,?,?)
			ON CONFLICT(analysis_id,through_chapter,thread_id) DO UPDATE SET
				status=excluded.status,resolved_chapter=excluded.resolved_chapter,
				evidence_id=excluded.evidence_id,stage_revision=excluded.stage_revision`,
			analysisID, through, u.rec.ThreadID, u.rec.Status, u.resolvedChapter, evID, rec.StageRevision); err != nil {
			return StoredDetail{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return StoredDetail{}, err
	}
	return s.Detail(ctx, owner, analysisID, through)
}

func equalStrings(a, b []string) bool {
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

func equalStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]int, len(a))
	for _, v := range a {
		set[v]++
	}
	for _, v := range b {
		set[v]--
		if set[v] < 0 {
			return false
		}
	}
	return true
}

// hasCycle reports whether the child->parent map contains a cycle.
// Keys are "source:id" node names.
func hasCycle(parent map[string][2]string) bool {
	const (
		white = 0
		grey  = 1
		black = 2
	)
	state := make(map[string]int)
	var visit func(n string) bool
	visit = func(n string) bool {
		switch state[n] {
		case grey:
			return true
		case black:
			return false
		}
		state[n] = grey
		if p, ok := parent[n]; ok {
			if visit(p[0] + ":" + p[1]) {
				return true
			}
		}
		state[n] = black
		return false
	}
	for child := range parent {
		if visit(child) {
			return true
		}
	}
	return false
}

// Detail returns the whole recorded detail layer for one analysis and
// limit. A missing or foreign analysis is ErrNotFound; an owned
// analysis with no detail yet returns empty (non-nil) slices.
func (s *Store) Detail(ctx context.Context, owner, analysisID string, through int) (StoredDetail, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || through < 0 {
		return StoredDetail{}, ErrNotFound
	}
	tx, err := s.db.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return StoredDetail{}, err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM analyses a JOIN works w ON w.id=a.work_id WHERE a.id=? AND a.owner=? AND w.erasing=0
		AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done'))`,
		analysisID, owner).Scan(&exists); err != nil {
		return StoredDetail{}, err
	}
	if !exists {
		return StoredDetail{}, ErrNotFound
	}
	out := StoredDetail{
		Through:  through,
		Beats:    []StoredDetailBeat{},
		Events:   []StoredDetailEvent{},
		Links:    []StoredThreadLink{},
		Statuses: []StoredThreadStatus{},
	}
	parents := make(map[string][2]string)
	{
		rows, err := tx.QueryContext(ctx, `SELECT parent_source,parent_id,child_id FROM beat_children
			WHERE analysis_id=? AND through_chapter=?`, analysisID, through)
		if err != nil {
			return StoredDetail{}, err
		}
		for rows.Next() {
			var ps, pid, child string
			if err := rows.Scan(&ps, &pid, &child); err != nil {
				rows.Close()
				return StoredDetail{}, err
			}
			parents[child] = [2]string{ps, pid}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredDetail{}, err
		}
		rows.Close()
	}
	linkThreads := make(map[string][]string)
	{
		rows, err := tx.QueryContext(ctx, `SELECT thread_id,beat_source,beat_id,ordinal FROM thread_beats
			WHERE analysis_id=? AND through_chapter=? ORDER BY thread_id,ordinal,beat_source,beat_id`, analysisID, through)
		if err != nil {
			return StoredDetail{}, err
		}
		for rows.Next() {
			var l StoredThreadLink
			if err := rows.Scan(&l.ThreadID, &l.BeatSource, &l.BeatID, &l.Ordinal); err != nil {
				rows.Close()
				return StoredDetail{}, err
			}
			out.Links = append(out.Links, l)
			if l.BeatSource == BeatSourceDetail {
				linkThreads[l.BeatID] = append(linkThreads[l.BeatID], l.ThreadID)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredDetail{}, err
		}
		rows.Close()
	}
	{
		rows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,ordinal,title,kind,importance,chapter,reveal_chapter,chronology_chapter,evidence_id
			FROM detail_beats WHERE analysis_id=? AND through_chapter=? ORDER BY ordinal,stable_id`, analysisID, through)
		if err != nil {
			return StoredDetail{}, err
		}
		type brow struct{ b StoredDetailBeat }
		var list []brow
		for rows.Next() {
			var r brow
			if err := rows.Scan(&r.b.ID, &r.b.LocalKey, &r.b.Ordinal, &r.b.Title, &r.b.Kind, &r.b.Importance,
				&r.b.Chapter, &r.b.RevealChapter, &r.b.ChronologyChapter, &r.b.EvidenceID); err != nil {
				rows.Close()
				return StoredDetail{}, err
			}
			r.b.CharacterIDs = []string{}
			r.b.ThreadIDs = []string{}
			list = append(list, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredDetail{}, err
		}
		rows.Close()
		for _, r := range list {
			b := r.b
			p, err := castPassageTx(ctx, tx, owner, analysisID, b.EvidenceID)
			if err != nil {
				return StoredDetail{}, err
			}
			b.Passage = p
			if pr, ok := parents[b.ID]; ok {
				b.ParentSource, b.ParentID = pr[0], pr[1]
			}
			if tids, ok := linkThreads[b.ID]; ok {
				b.ThreadIDs = tids
			}
			{
				prows, err := tx.QueryContext(ctx, `SELECT character_id FROM detail_beat_characters
					WHERE analysis_id=? AND through_chapter=? AND beat_id=? ORDER BY ordinal,character_id`, analysisID, through, b.ID)
				if err != nil {
					return StoredDetail{}, err
				}
				for prows.Next() {
					var cid string
					if err := prows.Scan(&cid); err != nil {
						prows.Close()
						return StoredDetail{}, err
					}
					b.CharacterIDs = append(b.CharacterIDs, cid)
				}
				if err := prows.Err(); err != nil {
					prows.Close()
					return StoredDetail{}, err
				}
				prows.Close()
			}
			out.Beats = append(out.Beats, b)
		}
	}
	{
		rows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,beat_id,ordinal,title,chapter,evidence_id
			FROM detail_events WHERE analysis_id=? AND through_chapter=? ORDER BY ordinal,stable_id`, analysisID, through)
		if err != nil {
			return StoredDetail{}, err
		}
		type erow struct{ e StoredDetailEvent }
		var list []erow
		for rows.Next() {
			var r erow
			if err := rows.Scan(&r.e.ID, &r.e.LocalKey, &r.e.BeatID, &r.e.Ordinal, &r.e.Title, &r.e.Chapter, &r.e.EvidenceID); err != nil {
				rows.Close()
				return StoredDetail{}, err
			}
			list = append(list, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredDetail{}, err
		}
		rows.Close()
		for _, r := range list {
			e := r.e
			p, err := castPassageTx(ctx, tx, owner, analysisID, e.EvidenceID)
			if err != nil {
				return StoredDetail{}, err
			}
			e.Passage = p
			out.Events = append(out.Events, e)
		}
	}
	{
		rows, err := tx.QueryContext(ctx, `SELECT thread_id,status,resolved_chapter,evidence_id,stage_revision FROM thread_status
			WHERE analysis_id=? AND through_chapter=? ORDER BY thread_id`, analysisID, through)
		if err != nil {
			return StoredDetail{}, err
		}
		type srow struct {
			st   StoredThreadStatus
			evID sql.NullString
		}
		var list []srow
		for rows.Next() {
			var r srow
			if err := rows.Scan(&r.st.ThreadID, &r.st.Status, &r.st.ResolvedChapter, &r.evID, &r.st.StageRevision); err != nil {
				rows.Close()
				return StoredDetail{}, err
			}
			r.st.EvidenceID = r.evID.String
			list = append(list, r)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredDetail{}, err
		}
		rows.Close()
		for _, r := range list {
			st := r.st
			if st.EvidenceID != "" {
				p, err := castPassageTx(ctx, tx, owner, analysisID, st.EvidenceID)
				if err != nil {
					return StoredDetail{}, err
				}
				st.Passage = p
			}
			out.Statuses = append(out.Statuses, st)
		}
	}
	return out, nil
}

// DetailBeat returns one recorded detail beat by stable ID within its
// analysis and limit. Foreign, unknown and empty IDs are ErrNotFound.
func (s *Store) DetailBeat(ctx context.Context, owner, analysisID string, through int, stableID string) (StoredDetailBeat, error) {
	if strings.TrimSpace(stableID) == "" {
		return StoredDetailBeat{}, ErrNotFound
	}
	d, err := s.Detail(ctx, owner, analysisID, through)
	if err != nil {
		return StoredDetailBeat{}, err
	}
	for _, b := range d.Beats {
		if b.ID == stableID {
			return b, nil
		}
	}
	return StoredDetailBeat{}, ErrNotFound
}

// ChildrenOf returns the recorded detail beats hanging directly under
// one parent (an overview or detail beat) in telling order: passage
// chapter, then passage position, then recorded ordinal. A parent that
// does not exist at this analysis and limit is ErrNotFound.
func (s *Store) ChildrenOf(ctx context.Context, owner, analysisID string, through int, parentSource, parentID string) ([]StoredDetailBeat, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || through < 0 ||
		strings.TrimSpace(parentID) == "" ||
		(parentSource != BeatSourceOverview && parentSource != BeatSourceDetail) {
		return nil, ErrNotFound
	}
	d, err := s.Detail(ctx, owner, analysisID, through)
	if err != nil {
		return nil, err
	}
	if _, err := s.parentExists(ctx, owner, analysisID, through, parentSource, parentID); err != nil {
		return nil, err
	}
	out := []StoredDetailBeat{}
	for _, b := range d.Beats {
		if b.ParentSource == parentSource && b.ParentID == parentID {
			out = append(out, b)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Chapter != b.Chapter {
			return a.Chapter < b.Chapter
		}
		an, bn := 0, 0
		if a.Passage != nil {
			an = a.Passage.Normalized.Start
		}
		if b.Passage != nil {
			bn = b.Passage.Normalized.Start
		}
		if an != bn {
			return an < bn
		}
		if a.Ordinal != b.Ordinal {
			return a.Ordinal < b.Ordinal
		}
		return a.ID < b.ID
	})
	return out, nil
}

func (s *Store) parentExists(ctx context.Context, owner, analysisID string, through int, parentSource, parentID string) (bool, error) {
	q := `SELECT EXISTS(SELECT 1 FROM analyses a WHERE a.id=? AND a.owner=?`
	args := []any{analysisID, owner}
	switch parentSource {
	case BeatSourceOverview:
		q += ` AND EXISTS(SELECT 1 FROM beats WHERE analysis_id=a.id AND through_chapter=? AND stable_id=?)`
		args = append(args, through, parentID)
	case BeatSourceDetail:
		q += ` AND EXISTS(SELECT 1 FROM detail_beats WHERE analysis_id=a.id AND through_chapter=? AND stable_id=?)`
		args = append(args, through, parentID)
	default:
		return false, ErrNotFound
	}
	q += `)`
	var ok bool
	if err := s.db.Reader().QueryRowContext(ctx, q, args...).Scan(&ok); err != nil {
		return false, err
	}
	if !ok {
		return false, ErrNotFound
	}
	return true, nil
}

// ThreadLinks returns the recorded ordered membership links for one
// thread at one analysis and limit. A missing or foreign thread is
// ErrNotFound, indistinguishable from an unknown thread.
func (s *Store) ThreadLinks(ctx context.Context, owner, analysisID string, through int, threadID string) ([]StoredThreadLink, error) {
	if strings.TrimSpace(threadID) == "" {
		return nil, ErrNotFound
	}
	d, err := s.Detail(ctx, owner, analysisID, through)
	if err != nil {
		return nil, err
	}
	exists, err := s.threadExists(ctx, owner, analysisID, through, threadID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	out := []StoredThreadLink{}
	for _, l := range d.Links {
		if l.ThreadID == threadID {
			out = append(out, l)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Ordinal != out[j].Ordinal {
			return out[i].Ordinal < out[j].Ordinal
		}
		return out[i].BeatID < out[j].BeatID
	})
	return out, nil
}

// threadExists reports whether a thread ID is recorded in the cast
// for this (owner, analysis, limit).
func (s *Store) threadExists(ctx context.Context, owner, analysisID string, through int, threadID string) (bool, error) {
	var exists bool
	err := s.db.Reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM threads t JOIN analyses a ON a.id=t.analysis_id
		WHERE a.owner=? AND a.id=? AND t.through_chapter=? AND t.stable_id=?)`, owner, analysisID, through, threadID).Scan(&exists)
	return exists, err
}

// ThreadStatus returns the recorded status overlay for one thread.
// ErrNotFound means no overlay was recorded (the thread is open by
// default); a thread missing from the cast at this limit — including
// one invalidated by a cast replace — is likewise ErrNotFound, so a
// dangling overlay can never surface.
func (s *Store) ThreadStatus(ctx context.Context, owner, analysisID string, through int, threadID string) (StoredThreadStatus, error) {
	if strings.TrimSpace(threadID) == "" {
		return StoredThreadStatus{}, ErrNotFound
	}
	d, err := s.Detail(ctx, owner, analysisID, through)
	if err != nil {
		return StoredThreadStatus{}, err
	}
	exists, err := s.threadExists(ctx, owner, analysisID, through, threadID)
	if err != nil {
		return StoredThreadStatus{}, err
	}
	if !exists {
		return StoredThreadStatus{}, ErrNotFound
	}
	for _, st := range d.Statuses {
		if st.ThreadID == threadID {
			return st, nil
		}
	}
	return StoredThreadStatus{}, ErrNotFound
}

// CommittedStage is one committed stage projection row returned for
// crash healing (see StageProjections).
type CommittedStage struct {
	JobID        string
	Revision     int64
	RangeLo      int
	RangeHi      int
	RegistryHash string
	Projection   []byte
}

// StageProjections returns every committed projection for one
// (analysis, stage, stored through), oldest revision first. It backs
// detail-layer healing after a crash between stage commit and detail
// recording: each committed beats projection is re-parsed against the
// caller's own cast registry and re-materialized idempotently. A
// missing or foreign analysis is ErrNotFound.
func (s *Store) StageProjections(ctx context.Context, owner, analysisID, stage string, through int) ([]CommittedStage, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || strings.TrimSpace(stage) == "" || through < 0 {
		return nil, ErrNotFound
	}
	tx, err := s.db.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM analyses a JOIN works w ON w.id=a.work_id WHERE a.id=? AND a.owner=? AND w.erasing=0
		AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done'))`,
		analysisID, owner).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := tx.QueryContext(ctx, `SELECT j.id,j.revision,j.range_lo,j.range_hi,j.registry_hash,j.projection
		FROM analysis_jobs j JOIN analyses a ON a.id=j.analysis_id
		WHERE a.owner=? AND a.id=? AND j.stage=? AND j.through_chapter=? AND j.revision IS NOT NULL
		ORDER BY j.revision`, owner, analysisID, stage, through)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CommittedStage{}
	for rows.Next() {
		var c CommittedStage
		if err := rows.Scan(&c.JobID, &c.Revision, &c.RangeLo, &c.RangeHi, &c.RegistryHash, &c.Projection); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
