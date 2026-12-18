package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nrynss/keel/id"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
)

// Cast persistence for one (analysis, reading limit). Stable IDs are
// assigned by the atlas layer (deterministically, from the reconciled
// identity); this package only records them, together with the exact
// evidence passages verified inside the permitted source. Owner checks
// go through the owning analysis on every read and write, and a missing
// or foreign analysis, cast or ID is ErrNotFound, indistinguishable.

const (
	MaxCastCharacters = 20
	MaxCastBeats      = 50
	MaxCastThreads    = 10
	MaxCastAliases    = 10
)

// CastAliasRecord is one alias to record for a character.
type CastAliasRecord struct {
	Ordinal  int
	Name     string
	Context  string
	Evidence evidence.Candidate
}

// CastCharacterRecord is one character to record. StableID is the
// Go-assigned identity; Evidence is the untrusted first-appearance
// candidate, re-verified here before anything is stored.
type CastCharacterRecord struct {
	StableID   string
	LocalKey   string // Model-local key retained for traceability.
	Ordinal    int
	Name       string
	Unresolved bool
	Evidence   evidence.Candidate
	Aliases    []CastAliasRecord
}

// CastBeatRecord is one beat to record, linked by stable IDs.
type CastBeatRecord struct {
	StableID      string
	LocalKey      string // Model-local key retained for traceability.
	Ordinal       int
	Title         string
	Kind          string
	RevealChapter int // Zero resolves to the evidence passage chapter.
	CharacterIDs  []string
	ThreadIDs     []string
	Evidence      evidence.Candidate
}

// CastThreadRecord is one thread to record.
type CastThreadRecord struct {
	StableID string
	LocalKey string // Model-local key retained for traceability.
	Ordinal  int
	Title    string
	Evidence evidence.Candidate
}

// CastRecord is a whole bounded cast snapshot for one limit.
type CastRecord struct {
	// StageRevision is the committed stage revision this cast was
	// materialized from (0 = unknown/direct). Get compares it with
	// the latest committed stage revision to heal stale casts.
	StageRevision int64
	Characters    []CastCharacterRecord
	Beats         []CastBeatRecord
	Threads       []CastThreadRecord
}

// StoredAlias is a recorded alias with its verified passage.
type StoredAlias struct {
	Name       string
	Context    string
	Chapter    int
	EvidenceID string
	Passage    *evidence.Passage
}

// StoredCharacter is a recorded character with verified evidence.
type StoredCharacter struct {
	ID              string
	LocalKey        string
	Name            string
	Unresolved      bool
	FirstChapter    int
	FirstEvidenceID string
	FirstPassage    *evidence.Passage
	Aliases         []StoredAlias
}

// StoredBeat is a recorded beat with stable links and verified evidence.
type StoredBeat struct {
	ID            string
	LocalKey      string
	Title         string
	Kind          string
	Chapter       int
	RevealChapter int
	CharacterIDs  []string
	ThreadIDs     []string
	EvidenceID    string
	Passage       *evidence.Passage
}

// StoredThread is a recorded thread with verified evidence.
type StoredThread struct {
	ID         string
	LocalKey   string
	Title      string
	Chapter    int
	EvidenceID string
	Passage    *evidence.Passage
}

// StoredCast is the recorded cast for one (analysis, limit).
type StoredCast struct {
	Through       int   // Raw scope limit: 0 is the whole work.
	StageRevision int64 // Committed stage revision this cast came from.
	Characters    []StoredCharacter
	Beats         []StoredBeat
	Threads       []StoredThread
}

var castBeatKinds = map[string]bool{
	"introduction": true, "discovery": true, "choice": true, "reversal": true,
	"reunion": true, "resolution": true, "turning_point": true, "other": true,
}

func validateCastRecord(rec CastRecord) error {
	if rec.StageRevision < 0 {
		return ErrInvalid
	}
	if len(rec.Characters) == 0 || len(rec.Characters) > MaxCastCharacters ||
		len(rec.Beats) > MaxCastBeats || len(rec.Threads) > MaxCastThreads {
		return ErrInvalid
	}
	charIDs := make(map[string]bool, len(rec.Characters))
	ordinals := make(map[int]bool, len(rec.Characters))
	for _, c := range rec.Characters {
		if strings.TrimSpace(c.StableID) == "" || strings.TrimSpace(c.LocalKey) == "" ||
			strings.TrimSpace(c.Name) == "" || c.Ordinal < 0 || ordinals[c.Ordinal] ||
			len(c.Aliases) > MaxCastAliases {
			return ErrInvalid
		}
		if charIDs[c.StableID] {
			return ErrInvalid
		}
		charIDs[c.StableID] = true
		ordinals[c.Ordinal] = true
		nameNormText, err := ingest.Normalize(c.Name)
		if err != nil || nameNormText.Value == "" {
			return ErrInvalid
		}
		canonicalKey := strings.ToLower(nameNormText.Value)
		aliasNames := make(map[string]bool, len(c.Aliases))
		aliasOrdinals := make(map[int]bool, len(c.Aliases))
		for _, a := range c.Aliases {
			if strings.TrimSpace(a.Name) == "" || a.Ordinal < 0 || aliasOrdinals[a.Ordinal] {
				return ErrInvalid
			}
			norm, err := ingest.Normalize(a.Name)
			if err != nil || norm.Value == "" {
				return ErrInvalid
			}
			key := strings.ToLower(norm.Value)
			if aliasNames[key] || key == canonicalKey {
				return ErrInvalid
			}
			aliasNames[key] = true
			aliasOrdinals[a.Ordinal] = true
		}
	}
	threadIDs := make(map[string]bool, len(rec.Threads))
	ordinals = make(map[int]bool, len(rec.Threads))
	for _, th := range rec.Threads {
		if strings.TrimSpace(th.StableID) == "" || strings.TrimSpace(th.LocalKey) == "" ||
			strings.TrimSpace(th.Title) == "" || th.Ordinal < 0 || ordinals[th.Ordinal] {
			return ErrInvalid
		}
		if threadIDs[th.StableID] {
			return ErrInvalid
		}
		threadIDs[th.StableID] = true
		ordinals[th.Ordinal] = true
	}
	beatIDs := make(map[string]bool, len(rec.Beats))
	ordinals = make(map[int]bool, len(rec.Beats))
	for _, b := range rec.Beats {
		if strings.TrimSpace(b.StableID) == "" || strings.TrimSpace(b.LocalKey) == "" ||
			strings.TrimSpace(b.Title) == "" || !castBeatKinds[b.Kind] ||
			b.Ordinal < 0 || ordinals[b.Ordinal] {
			return ErrInvalid
		}
		if beatIDs[b.StableID] {
			return ErrInvalid
		}
		beatIDs[b.StableID] = true
		ordinals[b.Ordinal] = true
		seen := make(map[string]bool, len(b.CharacterIDs))
		for _, cid := range b.CharacterIDs {
			if !charIDs[cid] || seen[cid] {
				return ErrInvalid
			}
			seen[cid] = true
		}
		seen = make(map[string]bool, len(b.ThreadIDs))
		for _, tid := range b.ThreadIDs {
			if !threadIDs[tid] || seen[tid] {
				return ErrInvalid
			}
			seen[tid] = true
		}
	}
	return nil
}

type resolvedCast struct {
	characters []resolvedCharacter
	beats      []resolvedBeat
	threads    []resolvedThread
}

type resolvedCharacter struct {
	rec     CastCharacterRecord
	passage *evidence.Passage
	aliases []resolvedAlias
}

type resolvedAlias struct {
	rec     CastAliasRecord
	passage *evidence.Passage
}

type resolvedBeat struct {
	rec     CastBeatRecord
	passage *evidence.Passage
	reveal  int
}

type resolvedThread struct {
	rec     CastThreadRecord
	passage *evidence.Passage
}

// UpsertCast atomically replaces the recorded cast for one
// (analysis, limit) with rec. Every evidence candidate is resolved
// against the work inside throughResolved (the explicit chapter limit;
// the whole work is len(chapters)) before the transaction begins, and
// only exact matches are recorded: a candidate that is ambiguous,
// absent or outside the limit fails the whole write with ErrInvalid
// and stores nothing. Evidence rows are reused when the same passage
// was already recorded for this analysis and limit, so replaying the
// same cast keeps the same evidence IDs. Replacing a cast never deletes
// evidence rows other casts or questions may still reference.
func (s *Store) UpsertCast(ctx context.Context, owner, analysisID string, through, throughResolved int, rec CastRecord) (StoredCast, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || through < 0 || throughResolved < 1 {
		return StoredCast{}, ErrInvalid
	}
	if err := validateCastRecord(rec); err != nil {
		return StoredCast{}, err
	}
	var workID string
	if err := s.db.Reader().QueryRowContext(ctx, `SELECT work_id FROM analyses WHERE id=? AND owner=?`, analysisID, owner).Scan(&workID); err != nil {
		return StoredCast{}, err
	}
	doc, err := s.Document(ctx, owner, workID)
	if err != nil {
		return StoredCast{}, err
	}
	// Attach any preamble to the following chapter, as the reader view
	// does, so stored chapters match navigable ranges.
	start := doc.Body.Start
	for i := range doc.Chapters {
		doc.Chapters[i].Start = start
		start = doc.Chapters[i].End
	}
	if throughResolved > len(doc.Chapters) {
		return StoredCast{}, ErrInvalid
	}
	// The raw limit and the resolved limit must agree: whole-work (0)
	// resolves to every chapter, an explicit limit resolves to itself.
	if (through == 0 && throughResolved != len(doc.Chapters)) ||
		(through != 0 && throughResolved != through) {
		return StoredCast{}, ErrInvalid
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
	resolved := resolvedCast{}
	for _, c := range rec.Characters {
		if c.Evidence.Chapter < 0 || c.Evidence.Chapter > throughResolved {
			return StoredCast{}, ErrInvalid
		}
		p, err := resolve(c.Evidence)
		if err != nil {
			return StoredCast{}, err
		}
		rc := resolvedCharacter{rec: c, passage: p}
		for _, a := range c.Aliases {
			ap, err := resolve(a.Evidence)
			if err != nil {
				return StoredCast{}, err
			}
			rc.aliases = append(rc.aliases, resolvedAlias{rec: a, passage: ap})
		}
		resolved.characters = append(resolved.characters, rc)
	}
	for _, th := range rec.Threads {
		p, err := resolve(th.Evidence)
		if err != nil {
			return StoredCast{}, err
		}
		resolved.threads = append(resolved.threads, resolvedThread{rec: th, passage: p})
	}
	for _, b := range rec.Beats {
		if b.RevealChapter < 0 || b.RevealChapter > throughResolved {
			return StoredCast{}, ErrInvalid
		}
		p, err := resolve(b.Evidence)
		if err != nil {
			return StoredCast{}, err
		}
		if b.RevealChapter != 0 && b.RevealChapter < p.Chapter {
			return StoredCast{}, ErrInvalid
		}
		reveal := b.RevealChapter
		if reveal == 0 {
			reveal = p.Chapter
		}
		resolved.beats = append(resolved.beats, resolvedBeat{rec: b, passage: p, reveal: reveal})
	}

	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return StoredCast{}, err
	}
	defer tx.Rollback()
	var txWork string
	if err := tx.QueryRowContext(ctx, `SELECT work_id FROM analyses WHERE id=? AND owner=?`, analysisID, owner).Scan(&txWork); err != nil {
		return StoredCast{}, err
	}
	if txWork != workID {
		return StoredCast{}, ErrInvalid
	}

	// Reuse evidence rows for identical passages in this analysis and
	// limit; insert the rest once, inside this transaction. Duplicate
	// rows for one passage can exist (e.g. VerifyEvidence from the
	// question path); selection is deterministic: rows are read in
	// rowid order, the first row wins, except that an ID currently
	// referenced by this limit's existing cast rows is preferred, so a
	// replay never churns published evidence IDs.
	evidenceIDs := make(map[string]string)
	{
		referenced := make(map[string]bool)
		for _, q := range []string{
			`SELECT first_evidence_id FROM characters WHERE analysis_id=? AND through_chapter=?`,
			`SELECT evidence_id FROM aliases WHERE analysis_id=? AND through_chapter=?`,
			`SELECT evidence_id FROM beats WHERE analysis_id=? AND through_chapter=?`,
			`SELECT evidence_id FROM threads WHERE analysis_id=? AND through_chapter=?`,
		} {
			rows, err := tx.QueryContext(ctx, q, analysisID, through)
			if err != nil {
				return StoredCast{}, err
			}
			for rows.Next() {
				var eid string
				if err := rows.Scan(&eid); err != nil {
					rows.Close()
					return StoredCast{}, err
				}
				referenced[eid] = true
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return StoredCast{}, err
			}
			rows.Close()
		}
		rows, err := tx.QueryContext(ctx, `SELECT id,passage FROM evidence
			WHERE analysis_id=? AND through_chapter=? AND status='exact' ORDER BY rowid`, analysisID, throughResolved)
		if err != nil {
			return StoredCast{}, err
		}
		candidates := make(map[string][]string)
		var keyOrder []string
		for rows.Next() {
			var id, data string
			if err := rows.Scan(&id, &data); err != nil {
				rows.Close()
				return StoredCast{}, err
			}
			var p evidence.Passage
			if err := json.Unmarshal([]byte(data), &p); err != nil {
				continue
			}
			k := passageKey(p)
			if _, seen := candidates[k]; !seen {
				keyOrder = append(keyOrder, k)
			}
			candidates[k] = append(candidates[k], id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return StoredCast{}, err
		}
		rows.Close()
		for _, k := range keyOrder {
			ids := candidates[k]
			pick := ids[0]
			for _, id := range ids {
				if referenced[id] {
					pick = id
					break
				}
			}
			evidenceIDs[k] = pick
		}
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

	// Detail-layer invalidation: detail rows (detail_beats, their
	// participants/children/events, thread links and thread statuses)
	// and committed detail-stage projections reference cast IDs. If
	// this replace changes the ID set for the limit, those references
	// would dangle, so the whole detail layer for the limit is
	// deleted and its stage rows superseded in this same transaction.
	// An identical-ID replay (the normal overview replay, whose IDs
	// are anchor-derived) preserves the detail layer untouched.
	{
		prev := make(map[string]bool)
		for _, q := range []struct{ kind, sql string }{
			{"character", `SELECT stable_id FROM characters WHERE analysis_id=? AND through_chapter=?`},
			{"beat", `SELECT stable_id FROM beats WHERE analysis_id=? AND through_chapter=?`},
			{"thread", `SELECT stable_id FROM threads WHERE analysis_id=? AND through_chapter=?`},
		} {
			rows, err := tx.QueryContext(ctx, q.sql, analysisID, through)
			if err != nil {
				return StoredCast{}, err
			}
			for rows.Next() {
				var v string
				if err := rows.Scan(&v); err != nil {
					rows.Close()
					return StoredCast{}, err
				}
				prev[q.kind+":"+v] = true
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return StoredCast{}, err
			}
			rows.Close()
		}
		next := make(map[string]bool, len(prev))
		for _, c := range rec.Characters {
			next["character:"+c.StableID] = true
		}
		for _, b := range rec.Beats {
			next["beat:"+b.StableID] = true
		}
		for _, t := range rec.Threads {
			next["thread:"+t.StableID] = true
		}
		same := len(prev) == len(next)
		if same {
			for v := range prev {
				if !next[v] {
					same = false
					break
				}
			}
		}
		if !same {
			// beat_children, detail_beat_characters and detail_events
			// cascade from detail_beats; thread_beats and
			// thread_status carry no FK to cast rows by design.
			for _, q := range []string{
				`DELETE FROM thread_beats WHERE analysis_id=? AND through_chapter=?`,
				`DELETE FROM thread_status WHERE analysis_id=? AND through_chapter=?`,
				`DELETE FROM detail_beats WHERE analysis_id=? AND through_chapter=?`,
			} {
				if _, err := tx.ExecContext(ctx, q, analysisID, through); err != nil {
					return StoredCast{}, err
				}
			}
			// Supersede committed detail-stage rows for this limit in
			// the same transaction. Their projections reference the
			// old cast IDs (parent, participants, threads); leaving
			// them committed would poison the stage permanently —
			// strict validation would reject the stale bytes on
			// every replay and healing would keep finding them.
			// Clearing revision/projection returns the rows to
			// pending, so the next RunDetail re-dispatches (or
			// rebases a cache payload onto the new cast IDs through
			// the stage Transform) and commits fresh bytes. Only
			// detail-stage rows are touched: the overview stage row
			// must survive for the T4.2 cast-healing path.
			if _, err := tx.ExecContext(ctx, `UPDATE analysis_jobs
				SET revision=NULL, projection=NULL, validated_projection=NULL,
				status='pending', error='', keel_job_id=''
				WHERE analysis_id=? AND stage=? AND through_chapter=?`,
				analysisID, DetailStageName, through); err != nil {
				return StoredCast{}, err
			}
			// Scenes-layer invalidation (T4.4): scenes and
			// relationship changes reference cast characters only,
			// so they are invalidated exactly when the character
			// ID set changes (a beat/thread-only change leaves them
			// intact). Deleting the scenes cascades their
			// participants; relationships go first (no FK), then
			// the committed scenes-stage projections are
			// superseded in the same transaction so strict
			// revalidation against the new cast cannot resurrect
			// rows referencing vanished characters.
			prevChars := make(map[string]bool)
			for k := range prev {
				if strings.HasPrefix(k, "character:") {
					prevChars[strings.TrimPrefix(k, "character:")] = true
				}
			}
			nextChars := make(map[string]bool, len(rec.Characters))
			for _, c := range rec.Characters {
				nextChars[c.StableID] = true
			}
			charSame := len(prevChars) == len(nextChars)
			if charSame {
				for id := range prevChars {
					if !nextChars[id] {
						charSame = false
						break
					}
				}
			}
			if !charSame {
				// Continuity findings (T7.1) reference cast
				// characters the same way, so they are superseded
				// with the scenes layer: rows deleted and the
				// committed continuity-stage projections cleared
				// in this transaction, so neither strict
				// revalidation nor healing can resurrect findings
				// referencing vanished characters. The next
				// continuity run re-dispatches (or rebases a cache
				// payload by content) and records fresh rows.
				for _, q := range []string{
					`DELETE FROM relationship_changes WHERE analysis_id=? AND through_chapter=?`,
					`DELETE FROM scenes WHERE analysis_id=? AND through_chapter=?`,
					`DELETE FROM continuity_findings WHERE analysis_id=? AND through_chapter=?`,
					`DELETE FROM illustrations WHERE analysis_id=? AND through_chapter=?`,
					`DELETE FROM illustration_skips WHERE analysis_id=? AND through_chapter=?`,
				} {
					if _, err := tx.ExecContext(ctx, q, analysisID, through); err != nil {
						return StoredCast{}, err
					}
				}
				for _, stage := range []string{ScenesStageName, ContinuityStageName, IllustrationsStageName} {
					if _, err := tx.ExecContext(ctx, `UPDATE analysis_jobs
						SET revision=NULL, projection=NULL, validated_projection=NULL,
						status='pending', error='', keel_job_id=''
						WHERE analysis_id=? AND stage=? AND through_chapter=?`,
						analysisID, stage, through); err != nil {
						return StoredCast{}, err
					}
				}
			}
		}
	}

	// Full replace for this limit: deleting parents cascades aliases,
	// appearances and links, so a replayed or regenerated cast cannot
	// leave stale rows behind.
	for _, q := range []string{
		`DELETE FROM beats WHERE analysis_id=? AND through_chapter=?`,
		`DELETE FROM threads WHERE analysis_id=? AND through_chapter=?`,
		`DELETE FROM characters WHERE analysis_id=? AND through_chapter=?`,
	} {
		if _, err := tx.ExecContext(ctx, q, analysisID, through); err != nil {
			return StoredCast{}, err
		}
	}
	for _, rc := range resolved.characters {
		evID, err := evidenceIDFor(rc.passage)
		if err != nil {
			return StoredCast{}, err
		}
		unresolved := 0
		if rc.rec.Unresolved {
			unresolved = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO characters
			(analysis_id,through_chapter,stable_id,local_key,ordinal,name,unresolved,first_chapter,first_evidence_id,stage_revision)
			VALUES(?,?,?,?,?,?,?,?,?,?)`, analysisID, through, rc.rec.StableID, rc.rec.LocalKey, rc.rec.Ordinal,
			rc.rec.Name, unresolved, rc.passage.Chapter, evID, rec.StageRevision); err != nil {
			return StoredCast{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO appearances
			(analysis_id,through_chapter,character_id,kind,chapter,evidence_id) VALUES(?,?,?,'first_known',?,?)`,
			analysisID, through, rc.rec.StableID, rc.passage.Chapter, evID); err != nil {
			return StoredCast{}, err
		}
		for _, ra := range rc.aliases {
			aeID, err := evidenceIDFor(ra.passage)
			if err != nil {
				return StoredCast{}, err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO aliases
				(analysis_id,through_chapter,character_id,ordinal,name,context,chapter,evidence_id)
				VALUES(?,?,?,?,?,?,?,?)`, analysisID, through, rc.rec.StableID, ra.rec.Ordinal,
				ra.rec.Name, ra.rec.Context, ra.passage.Chapter, aeID); err != nil {
				return StoredCast{}, err
			}
		}
	}
	for _, rt := range resolved.threads {
		evID, err := evidenceIDFor(rt.passage)
		if err != nil {
			return StoredCast{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO threads
			(analysis_id,through_chapter,stable_id,local_key,ordinal,title,chapter,evidence_id)
			VALUES(?,?,?,?,?,?,?,?)`, analysisID, through, rt.rec.StableID, rt.rec.LocalKey, rt.rec.Ordinal,
			rt.rec.Title, rt.passage.Chapter, evID); err != nil {
			return StoredCast{}, err
		}
	}
	for _, rb := range resolved.beats {
		evID, err := evidenceIDFor(rb.passage)
		if err != nil {
			return StoredCast{}, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO beats
			(analysis_id,through_chapter,stable_id,local_key,ordinal,title,kind,chapter,reveal_chapter,evidence_id)
			VALUES(?,?,?,?,?,?,?,?,?,?)`, analysisID, through, rb.rec.StableID, rb.rec.LocalKey, rb.rec.Ordinal,
			rb.rec.Title, rb.rec.Kind, rb.passage.Chapter, rb.reveal, evID); err != nil {
			return StoredCast{}, err
		}
		for i, cid := range rb.rec.CharacterIDs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO beat_characters
				(analysis_id,through_chapter,beat_id,character_id,ordinal) VALUES(?,?,?,?,?)`,
				analysisID, through, rb.rec.StableID, cid, i); err != nil {
				return StoredCast{}, err
			}
		}
		for i, tid := range rb.rec.ThreadIDs {
			if _, err := tx.ExecContext(ctx, `INSERT INTO beat_threads
				(analysis_id,through_chapter,beat_id,thread_id,ordinal) VALUES(?,?,?,?,?)`,
				analysisID, through, rb.rec.StableID, tid, i); err != nil {
				return StoredCast{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return StoredCast{}, err
	}
	return s.Cast(ctx, owner, analysisID, through)
}

func passageKey(p evidence.Passage) string {
	return fmt.Sprintf("%d:%d-%d:%d-%d", p.Chapter, p.Original.Start, p.Original.End, p.Normalized.Start, p.Normalized.End)
}

func castPassageTx(ctx context.Context, tx *sql.Tx, owner, analysisID, evidenceID string) (*evidence.Passage, error) {
	var data string
	if err := tx.QueryRowContext(ctx, `SELECT e.passage FROM evidence e
		JOIN analyses a ON a.id=e.analysis_id WHERE a.owner=? AND a.id=? AND e.id=? AND e.status='exact'`,
		owner, analysisID, evidenceID).Scan(&data); err != nil {
		return nil, err
	}
	var p evidence.Passage
	if err := json.Unmarshal([]byte(data), &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// Cast returns the recorded cast for one analysis and limit. A missing
// or foreign analysis and an analysis with no cast at this limit are
// all ErrNotFound. All reads run in one read transaction snapshot.
func (s *Store) Cast(ctx context.Context, owner, analysisID string, through int) (StoredCast, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || through < 0 {
		return StoredCast{}, ErrNotFound
	}
	tx, err := s.db.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return StoredCast{}, err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM analyses a JOIN works w ON w.id=a.work_id WHERE a.id=? AND a.owner=? AND w.erasing=0
		AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done'))`,
		analysisID, owner).Scan(&exists); err != nil {
		return StoredCast{}, err
	}
	if !exists {
		return StoredCast{}, ErrNotFound
	}
	out := StoredCast{Through: through, Characters: []StoredCharacter{}, Beats: []StoredBeat{}, Threads: []StoredThread{}}

	rows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,name,unresolved,first_chapter,first_evidence_id,stage_revision
		FROM characters WHERE analysis_id=? AND through_chapter=? ORDER BY ordinal,stable_id`, analysisID, through)
	if err != nil {
		return StoredCast{}, err
	}
	type charRow struct {
		c StoredCharacter
	}
	var charRows []charRow
	for rows.Next() {
		var r charRow
		var unresolved int
		if err := rows.Scan(&r.c.ID, &r.c.LocalKey, &r.c.Name, &unresolved, &r.c.FirstChapter, &r.c.FirstEvidenceID, &out.StageRevision); err != nil {
			rows.Close()
			return StoredCast{}, err
		}
		r.c.Unresolved = unresolved != 0
		r.c.Aliases = []StoredAlias{}
		charRows = append(charRows, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return StoredCast{}, err
	}
	rows.Close()
	if len(charRows) == 0 {
		return StoredCast{}, ErrNotFound
	}
	for _, r := range charRows {
		c := r.c
		p, err := castPassageTx(ctx, tx, owner, analysisID, c.FirstEvidenceID)
		if err != nil {
			return StoredCast{}, err
		}
		c.FirstPassage = p
		arows, err := tx.QueryContext(ctx, `SELECT name,context,chapter,evidence_id FROM aliases
			WHERE analysis_id=? AND through_chapter=? AND character_id=? ORDER BY ordinal,name`,
			analysisID, through, c.ID)
		if err != nil {
			return StoredCast{}, err
		}
		var aliasRows []StoredAlias
		for arows.Next() {
			var a StoredAlias
			if err := arows.Scan(&a.Name, &a.Context, &a.Chapter, &a.EvidenceID); err != nil {
				arows.Close()
				return StoredCast{}, err
			}
			aliasRows = append(aliasRows, a)
		}
		if err := arows.Err(); err != nil {
			arows.Close()
			return StoredCast{}, err
		}
		arows.Close()
		for _, a := range aliasRows {
			ap, err := castPassageTx(ctx, tx, owner, analysisID, a.EvidenceID)
			if err != nil {
				return StoredCast{}, err
			}
			a.Passage = ap
			c.Aliases = append(c.Aliases, a)
		}
		out.Characters = append(out.Characters, c)
	}

	trows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,title,chapter,evidence_id FROM threads
		WHERE analysis_id=? AND through_chapter=? ORDER BY ordinal,stable_id`, analysisID, through)
	if err != nil {
		return StoredCast{}, err
	}
	var threadRows []StoredThread
	for trows.Next() {
		var th StoredThread
		if err := trows.Scan(&th.ID, &th.LocalKey, &th.Title, &th.Chapter, &th.EvidenceID); err != nil {
			trows.Close()
			return StoredCast{}, err
		}
		threadRows = append(threadRows, th)
	}
	if err := trows.Err(); err != nil {
		trows.Close()
		return StoredCast{}, err
	}
	trows.Close()
	for _, th := range threadRows {
		p, err := castPassageTx(ctx, tx, owner, analysisID, th.EvidenceID)
		if err != nil {
			return StoredCast{}, err
		}
		th.Passage = p
		out.Threads = append(out.Threads, th)
	}

	brows, err := tx.QueryContext(ctx, `SELECT stable_id,local_key,title,kind,chapter,reveal_chapter,evidence_id FROM beats
		WHERE analysis_id=? AND through_chapter=? ORDER BY ordinal,stable_id`, analysisID, through)
	if err != nil {
		return StoredCast{}, err
	}
	var beatRows []StoredBeat
	for brows.Next() {
		var b StoredBeat
		if err := brows.Scan(&b.ID, &b.LocalKey, &b.Title, &b.Kind, &b.Chapter, &b.RevealChapter, &b.EvidenceID); err != nil {
			brows.Close()
			return StoredCast{}, err
		}
		b.CharacterIDs = []string{}
		b.ThreadIDs = []string{}
		beatRows = append(beatRows, b)
	}
	if err := brows.Err(); err != nil {
		brows.Close()
		return StoredCast{}, err
	}
	brows.Close()
	for _, b := range beatRows {
		p, err := castPassageTx(ctx, tx, owner, analysisID, b.EvidenceID)
		if err != nil {
			return StoredCast{}, err
		}
		b.Passage = p
		for _, link := range []struct {
			query string
			dest  *[]string
		}{
			{`SELECT character_id FROM beat_characters
			WHERE analysis_id=? AND through_chapter=? AND beat_id=? ORDER BY ordinal,character_id`, &b.CharacterIDs},
			{`SELECT thread_id FROM beat_threads
			WHERE analysis_id=? AND through_chapter=? AND beat_id=? ORDER BY ordinal,thread_id`, &b.ThreadIDs},
		} {
			lrows, err := tx.QueryContext(ctx, link.query, analysisID, through, b.ID)
			if err != nil {
				return StoredCast{}, err
			}
			for lrows.Next() {
				var lid string
				if err := lrows.Scan(&lid); err != nil {
					lrows.Close()
					return StoredCast{}, err
				}
				*link.dest = append(*link.dest, lid)
			}
			if err := lrows.Err(); err != nil {
				lrows.Close()
				return StoredCast{}, err
			}
			lrows.Close()
		}
		out.Beats = append(out.Beats, b)
	}
	return out, nil
}

// Character returns one recorded character by stable ID within its
// analysis and limit. Foreign, unknown and empty IDs are ErrNotFound.
func (s *Store) Character(ctx context.Context, owner, analysisID string, through int, stableID string) (StoredCharacter, error) {
	if strings.TrimSpace(stableID) == "" {
		return StoredCharacter{}, ErrNotFound
	}
	cast, err := s.Cast(ctx, owner, analysisID, through)
	if err != nil {
		return StoredCharacter{}, err
	}
	for _, c := range cast.Characters {
		if c.ID == stableID {
			return c, nil
		}
	}
	return StoredCharacter{}, ErrNotFound
}

// Beat returns one recorded beat by stable ID within its analysis and
// limit. Foreign, unknown and empty IDs are ErrNotFound.
func (s *Store) Beat(ctx context.Context, owner, analysisID string, through int, stableID string) (StoredBeat, error) {
	if strings.TrimSpace(stableID) == "" {
		return StoredBeat{}, ErrNotFound
	}
	cast, err := s.Cast(ctx, owner, analysisID, through)
	if err != nil {
		return StoredBeat{}, err
	}
	for _, b := range cast.Beats {
		if b.ID == stableID {
			return b, nil
		}
	}
	return StoredBeat{}, ErrNotFound
}

// Thread returns one recorded thread by stable ID within its analysis
// and limit. Foreign, unknown and empty IDs are ErrNotFound.
func (s *Store) Thread(ctx context.Context, owner, analysisID string, through int, stableID string) (StoredThread, error) {
	if strings.TrimSpace(stableID) == "" {
		return StoredThread{}, ErrNotFound
	}
	cast, err := s.Cast(ctx, owner, analysisID, through)
	if err != nil {
		return StoredThread{}, err
	}
	for _, th := range cast.Threads {
		if th.ID == stableID {
			return th, nil
		}
	}
	return StoredThread{}, ErrNotFound
}

// EvidenceByPassage resolves a published evidence anchor to the
// recorded evidence row for the identical passage in one analysis at
// one resolved limit. This is the resolution path for anchors carried
// in a committed stage projection: anchor (chapter + original and
// normalized ranges) -> EvidenceByPassage -> Evidence(id) passage.
// A missing or foreign analysis or passage is ErrNotFound. When
// duplicate rows exist for one passage the earliest rowid wins.
func (s *Store) EvidenceByPassage(ctx context.Context, owner, analysisID string, throughResolved, chapter, originalStart, originalEnd, normalizedStart, normalizedEnd int) (string, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || throughResolved < 1 {
		return "", ErrNotFound
	}
	tx, err := s.db.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM analyses a JOIN works w ON w.id=a.work_id WHERE a.id=? AND a.owner=? AND w.erasing=0
		AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done'))`,
		analysisID, owner).Scan(&exists); err != nil {
		return "", err
	}
	if !exists {
		return "", ErrNotFound
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,passage FROM evidence
		WHERE analysis_id=? AND through_chapter=? AND status='exact' ORDER BY rowid`, analysisID, throughResolved)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var id, data string
		if err := rows.Scan(&id, &data); err != nil {
			return "", err
		}
		var p evidence.Passage
		if err := json.Unmarshal([]byte(data), &p); err != nil {
			continue
		}
		if p.Chapter == chapter && p.Original.Start == originalStart && p.Original.End == originalEnd &&
			p.Normalized.Start == normalizedStart && p.Normalized.End == normalizedEnd {
			return id, nil
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return "", ErrNotFound
}

// StageProjection returns the latest committed projection bytes and
// revision for one (analysis, stage, stored through). It backs cast
// healing after a crash between stage commit and cast recording: the
// committed bytes are the published overview, from which the cast is
// re-materialized without a provider call. Missing, foreign or
// uncommitted stages are ErrNotFound.
func (s *Store) StageProjection(ctx context.Context, owner, analysisID, stage string, through int) ([]byte, int64, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" ||
		strings.TrimSpace(stage) == "" || through < 0 {
		return nil, 0, ErrNotFound
	}
	var data []byte
	var rev int64
	err := s.db.Reader().QueryRowContext(ctx, `SELECT j.projection,j.revision FROM analysis_jobs j
		JOIN analyses a ON a.id=j.analysis_id JOIN works w ON w.id=a.work_id
		WHERE a.owner=? AND a.id=? AND j.stage=? AND j.through_chapter=? AND j.revision IS NOT NULL AND w.erasing=0
		AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done')
		ORDER BY j.revision DESC LIMIT 1`, owner, analysisID, stage, through).Scan(&data, &rev)
	if err != nil {
		return nil, 0, err
	}
	return data, rev, nil
}

// CastRegistryHash hashes the canonical cast registry for an analysis
// excluding one limit: the sorted stable character IDs, names and
// aliases recorded at every other limit. Excluding the caller's own
// limit keeps a replay of the same stage on the same cache key after
// its own cast was recorded, while a cast recorded under another limit
// still changes the next stage's key. An empty registry hashes the
// empty byte string, exactly as analysis.RegistryHashOf(nil) does.
// The overview stage itself uses that stable empty hash (its registry
// contents are never sent); a varying registry hash is reserved for
// future same-limit stages that consume an existing cast.
func (s *Store) CastRegistryHash(ctx context.Context, owner, analysisID string, excludeThrough int) (string, error) {
	if strings.TrimSpace(owner) == "" || strings.TrimSpace(analysisID) == "" || excludeThrough < 0 {
		return "", ErrNotFound
	}
	tx, err := s.db.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM analyses a JOIN works w ON w.id=a.work_id WHERE a.id=? AND a.owner=? AND w.erasing=0
		AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=a.owner AND eo.work_id=a.work_id AND eo.state<>'done'))`,
		analysisID, owner).Scan(&exists); err != nil {
		return "", err
	}
	if !exists {
		return "", ErrNotFound
	}
	var canonical strings.Builder
	rows, err := tx.QueryContext(ctx, `SELECT stable_id,name FROM characters
		WHERE analysis_id=? AND through_chapter<>? ORDER BY stable_id,name`, analysisID, excludeThrough)
	if err != nil {
		return "", err
	}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return "", err
		}
		fmt.Fprintf(&canonical, "character\x00%s\x00%s\n", id, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", err
	}
	rows.Close()
	rows, err = tx.QueryContext(ctx, `SELECT character_id,name FROM aliases
		WHERE analysis_id=? AND through_chapter<>? ORDER BY character_id,name`, analysisID, excludeThrough)
	if err != nil {
		return "", err
	}
	for rows.Next() {
		var cid, name string
		if err := rows.Scan(&cid, &name); err != nil {
			rows.Close()
			return "", err
		}
		fmt.Fprintf(&canonical, "alias\x00%s\x00%s\n", cid, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", err
	}
	rows.Close()
	sum := sha256.Sum256([]byte(canonical.String()))
	return hex.EncodeToString(sum[:]), nil
}
