package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/ingest/epub"
)

// Document rebuilds the reversible map from immutable source bytes on demand.
// Readers of public works need no write privileges.
func (s *Store) Document(ctx context.Context, owner, workID string) (*ingest.Document, error) {
	w, err := s.Work(ctx, owner, workID)
	if err != nil {
		return nil, err
	}
	// Every request for a passage needs the document. Reading and indexing a
	// long book each time would be slow and cost several times its size in
	// memory. Work has just checked that this reader may see it.
	keep := w.SizeBytes >= keepDocumentBytes
	if keep {
		if d := s.kept.get(w.ID, w.EditionHash); d != nil {
			return d, nil
		}
	}
	raw, err := s.Original(ctx, owner, workID)
	if err != nil {
		return nil, err
	}
	var d *ingest.Document
	if epub.IsEPUB(raw) {
		// The stored original stays the EPUB archive; the document
		// indexes its extracted text with the archive hash identity.
		res, perr := epub.Parse(raw)
		if perr != nil {
			return nil, perr
		}
		d = res.Document
	} else {
		d, err = ingest.ParseShared(raw)
		if err != nil {
			return nil, err
		}
	}
	if d.EditionHash != w.EditionHash {
		return nil, errors.New("original edition checksum mismatch")
	}
	if keep {
		s.kept.put(w.ID, d)
		// An erasure that began meanwhile has already dropped what was kept.
		if _, err := s.Work(ctx, owner, workID); err != nil {
			s.kept.drop(w.ID)
			return nil, err
		}
		return d.Clone(), nil
	}
	return d, nil
}

// IndexWork derives trusted coordinates from the stored original. Only the
// publisher may index a public work. Retrying never deletes referenced rows.
func (s *Store) IndexWork(ctx context.Context, owner, workID string) (*ingest.Document, error) {
	var key string
	if err := s.db.Reader().QueryRowContext(ctx, `SELECT id FROM works WHERE id=? AND owner=?`, workID, owner).Scan(&key); err != nil {
		return nil, err
	}
	d, err := s.Document(ctx, owner, key)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var indexed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chapters WHERE work_id=works.id)
 FROM works WHERE id=? AND owner=? AND edition_hash=? AND erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=works.owner AND eo.work_id=works.id AND eo.state<>'done')`, workID, owner, d.EditionHash).Scan(&indexed); err != nil {
		return nil, err
	}
	if indexed {
		return d, nil
	}
	if err := writeIndex(ctx, tx, key, d); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d, nil
}

// writeIndex inserts a parsed document's volumes and chapters for one work
// inside an existing write transaction.
func writeIndex(ctx context.Context, tx *sql.Tx, workID string, d *ingest.Document) error {
	for _, v := range d.Volumes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO volumes(work_id,ordinal,title,start_byte,end_byte) VALUES(?,?,?,?,?)`,
			workID, v.Ordinal, v.Title, v.Start, v.End); err != nil {
			return err
		}
	}
	for _, c := range d.Chapters {
		if _, err := tx.ExecContext(ctx, `INSERT INTO chapters(work_id,ordinal,volume,title,start_byte,end_byte,uncertain) VALUES(?,?,?,?,?,?,?)`,
			workID, c.Ordinal, c.Volume, c.Title, c.Start, c.End, c.Uncertain); err != nil {
			return err
		}
	}
	return nil
}

// ReindexWork replaces a work's stored volumes and chapters with the current
// parse of its original, whatever the stored index was. When the stored index
// was the one-chapter fallback it also drops the chapter-1 materialized cast
// and supersedes the committed chapter-1 stage rows (see below), because both
// were made when chapter 1 was the whole book. It is the deliberate operator
// action for an index the narrow fallback upgrade refuses because derived data
// names the old ordinals (T9.19): the caller must rebuild the atlas stages
// afterwards. Only the publisher may reindex a public work, and an erasing
// work is left alone.
func (s *Store) ReindexWork(ctx context.Context, owner, workID string) (*ingest.Document, error) {
	var key string
	if err := s.db.Reader().QueryRowContext(ctx, `SELECT id FROM works WHERE id=? AND owner=? AND erasing=0`, workID, owner).Scan(&key); err != nil {
		return nil, err
	}
	d, err := s.Document(ctx, owner, key)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Only a work still stored as one chapter can have a chapter-1 cast and
	// stage rows that describe the whole book. Read that before replacing the
	// index, in this transaction: a second reindex after the rebuild must not
	// destroy legitimate chapter-1 stages of the new index.
	var oneChapter bool
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*)=1 FROM chapters WHERE work_id=?`, key).Scan(&oneChapter); err != nil {
		return nil, err
	}
	if oneChapter {
		// The materialized cast at through 1 was built against the whole book.
		// Delete it, with the detail and scenes layers that reference it, so
		// Cast at through 1 cannot serve it under the new, smaller chapter 1.
		// This mirrors the cast invalidation in cast.go: thread_beats,
		// thread_status and illustrations carry no foreign key to the cast
		// rows and go by hand; the rest cascade from their parents. Evidence
		// is shared and stays.
		for _, q := range []string{
			`DELETE FROM thread_beats WHERE through_chapter=1 AND analysis_id IN (SELECT id FROM analyses WHERE work_id=?)`,
			`DELETE FROM thread_status WHERE through_chapter=1 AND analysis_id IN (SELECT id FROM analyses WHERE work_id=?)`,
			`DELETE FROM detail_beats WHERE through_chapter=1 AND analysis_id IN (SELECT id FROM analyses WHERE work_id=?)`,
			`DELETE FROM relationship_changes WHERE through_chapter=1 AND analysis_id IN (SELECT id FROM analyses WHERE work_id=?)`,
			`DELETE FROM scenes WHERE through_chapter=1 AND analysis_id IN (SELECT id FROM analyses WHERE work_id=?)`,
			`DELETE FROM continuity_findings WHERE through_chapter=1 AND analysis_id IN (SELECT id FROM analyses WHERE work_id=?)`,
			`DELETE FROM illustrations WHERE through_chapter=1 AND analysis_id IN (SELECT id FROM analyses WHERE work_id=?)`,
			`DELETE FROM illustration_skips WHERE through_chapter=1 AND analysis_id IN (SELECT id FROM analyses WHERE work_id=?)`,
			`DELETE FROM beats WHERE through_chapter=1 AND analysis_id IN (SELECT id FROM analyses WHERE work_id=?)`,
			`DELETE FROM threads WHERE through_chapter=1 AND analysis_id IN (SELECT id FROM analyses WHERE work_id=?)`,
			`DELETE FROM characters WHERE through_chapter=1 AND analysis_id IN (SELECT id FROM analyses WHERE work_id=?)`,
		} {
			if _, err := tx.ExecContext(ctx, q, key); err != nil {
				return nil, err
			}
		}
		// A committed stage row at through 1 is stale for the same reason: its
		// projection was made when chapter 1 was the whole book. Supersede
		// those rows (whole-work rows at through 0 stay legitimately whole).
		// Uncommitted rows are left alone; they hold no published projection.
		if _, err := tx.ExecContext(ctx, `UPDATE analysis_jobs
			SET revision=NULL, projection=NULL, validated_projection=NULL,
			status='pending', error='', keel_job_id=''
			WHERE through_chapter=1 AND revision IS NOT NULL
			AND analysis_id IN (SELECT id FROM analyses WHERE work_id=?)`, key); err != nil {
			return nil, err
		}
	}
	for _, q := range []string{`DELETE FROM chapters WHERE work_id=?`, `DELETE FROM volumes WHERE work_id=?`} {
		if _, err := tx.ExecContext(ctx, q, key); err != nil {
			return nil, err
		}
	}
	if err := writeIndex(ctx, tx, key, d); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d, nil
}

func (s *Store) Chapters(ctx context.Context, owner, workID string) ([]ingest.Chapter, error) {
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT c.ordinal,c.volume,c.title,c.start_byte,c.end_byte,c.uncertain
 FROM chapters c JOIN works w ON w.id=c.work_id WHERE w.id=? AND (w.owner=? OR w.public=1) AND w.erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=? AND eo.work_id=w.id AND eo.state<>'done') ORDER BY c.ordinal`, workID, owner, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var chapters []ingest.Chapter
	for rows.Next() {
		var c ingest.Chapter
		if err := rows.Scan(&c.Ordinal, &c.Volume, &c.Title, &c.Start, &c.End, &c.Uncertain); err != nil {
			return nil, err
		}
		chapters = append(chapters, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(chapters) == 0 {
		return nil, ErrNotFound
	}
	return chapters, nil
}

// fallbackTitle is the title ingest gives the single chapter it falls back to
// when it finds no headings.
const fallbackTitle = "Full text"

// IndexUpgrade says what UpgradeFallbackIndex did for one work.
type IndexUpgrade int

const (
	// IndexCurrent: the stored index is not the lone fallback chapter, or
	// the current parse finds no certain chapters either. Nothing changed.
	IndexCurrent IndexUpgrade = iota
	// IndexUpgraded: the fallback row was replaced by the current parse.
	IndexUpgraded
	// IndexKeptForHistory: the work already has derived data that names
	// chapter ordinals of the old one-chapter index, so it was left alone.
	IndexKeptForHistory
)

// UpgradeFallbackIndex re-segments a work that was indexed before the parser
// learned its layout (T9.13: the King James Bible, stored as one uncertain
// "Full text" chapter, now parses as 66 books). It is deliberately narrow:
//
//   - It acts only when the stored index is exactly one uncertain chapter
//     titled "Full text" and the current parse of the immutable original
//     yields more than one chapter, at least one of them certain. An index
//     with any real chapter is never touched, whatever the parser now says.
//   - It runs in one write transaction that re-checks the stored state
//     first, so concurrent callers upgrade at most once and a repeat is a
//     no-op. The work row is matched on its edition hash, so a stale parse
//     cannot be written under a different edition.
//   - Nothing else refers to chapter or volume rows by key: sessions, messages
//     and questions are untouched and stay valid (sessions are whole-work and
//     their scope revision is unchanged). Derived data that does record the
//     old ordinals (evidence, published stage projections, questions that
//     carry citations, any limited session or job) would be misread as
//     "chapter 1" of the new index, so a work holding any of it is kept as
//     it is (IndexKeptForHistory) rather than rewritten under it.
//
// Only the work id is needed: the result is derived from bytes the store
// already holds and discloses nothing. Callers authorise the work first.
func (s *Store) UpgradeFallbackIndex(ctx context.Context, workID string) (IndexUpgrade, error) {
	if !s.fallbackCandidate(ctx, workID) {
		return IndexCurrent, nil
	}
	var owner, edition string
	if err := s.db.Reader().QueryRowContext(ctx, `SELECT owner,edition_hash FROM works WHERE id=?`, workID).Scan(&owner, &edition); err != nil {
		return IndexCurrent, err
	}
	memo := workID + "/" + edition
	if _, seen := s.upgraded.Load(memo); seen {
		return IndexCurrent, nil
	}
	d, err := s.Document(ctx, owner, workID)
	if errors.Is(err, ErrNotFound) {
		return IndexCurrent, nil // erasing or gone
	}
	if err != nil {
		return IndexCurrent, err
	}
	certain := false
	for _, c := range d.Chapters {
		certain = certain || !c.Uncertain
	}
	if len(d.Chapters) < 2 || !certain {
		// Re-parsing a genuinely heading-less book on every open would
		// waste work; the original is immutable, so remember the answer.
		s.upgraded.Store(memo, struct{}{})
		return IndexCurrent, nil
	}
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return IndexCurrent, err
	}
	defer tx.Rollback()
	var ok bool
	if err := tx.QueryRowContext(ctx, `SELECT `+fallbackStored+` FROM works WHERE id=? AND edition_hash=? AND erasing=0
 AND NOT EXISTS(SELECT 1 FROM erase_operations eo WHERE eo.owner=works.owner AND eo.work_id=works.id AND eo.state<>'done')`,
		workID, edition).Scan(&ok); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return IndexCurrent, nil
		}
		return IndexCurrent, err
	}
	if !ok {
		return IndexCurrent, nil
	}
	var held bool
	if err := tx.QueryRowContext(ctx, `SELECT
 EXISTS(SELECT 1 FROM evidence e JOIN analyses a ON a.id=e.analysis_id WHERE a.work_id=?1)
 OR EXISTS(SELECT 1 FROM analysis_jobs j JOIN analyses a ON a.id=j.analysis_id WHERE a.work_id=?1
   AND (j.revision IS NOT NULL OR j.validated_projection IS NOT NULL OR j.through_chapter>0))
 OR EXISTS(SELECT 1 FROM reading_sessions s WHERE s.work_id=?1 AND s.through_chapter>0)
 OR EXISTS(SELECT 1 FROM questions q JOIN reading_sessions s ON s.id=q.session_id WHERE s.work_id=?1
   AND (json_valid(q.snapshot)=0 OR COALESCE(json_array_length(q.snapshot,'$.citations'),0)>0
        OR (COALESCE(json_extract(q.snapshot,'$.state'),'')<>'failed'
            AND (COALESCE(json_extract(q.input,'$.chapter'),0)>0 OR json_extract(q.input,'$.selection') IS NOT NULL))))`, workID).Scan(&held); err != nil {
		return IndexCurrent, err
	}
	if held {
		s.upgraded.Store(memo, struct{}{})
		return IndexKeptForHistory, nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM chapters WHERE work_id=?`, workID); err != nil {
		return IndexCurrent, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM volumes WHERE work_id=?`, workID); err != nil {
		return IndexCurrent, err
	}
	for _, v := range d.Volumes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO volumes(work_id,ordinal,title,start_byte,end_byte) VALUES(?,?,?,?,?)`,
			workID, v.Ordinal, v.Title, v.Start, v.End); err != nil {
			return IndexCurrent, err
		}
	}
	for _, c := range d.Chapters {
		if _, err := tx.ExecContext(ctx, `INSERT INTO chapters(work_id,ordinal,volume,title,start_byte,end_byte,uncertain) VALUES(?,?,?,?,?,?,?)`,
			workID, c.Ordinal, c.Volume, c.Title, c.Start, c.End, c.Uncertain); err != nil {
			return IndexCurrent, err
		}
	}
	if err := tx.Commit(); err != nil {
		return IndexCurrent, err
	}
	s.upgraded.Store(memo, struct{}{})
	return IndexUpgraded, nil
}

// fallbackStored is true for a work whose whole stored index is one uncertain
// "Full text" chapter. Written once so the cheap pre-check and the
// transactional re-check cannot drift apart.
const fallbackStored = `(SELECT COUNT(*) FROM chapters c WHERE c.work_id=works.id)=1
 AND EXISTS(SELECT 1 FROM chapters c WHERE c.work_id=works.id AND c.ordinal=1 AND c.uncertain=1 AND c.title='` + fallbackTitle + `')`

func (s *Store) fallbackCandidate(ctx context.Context, workID string) bool {
	var ok bool
	err := s.db.Reader().QueryRowContext(ctx, `SELECT `+fallbackStored+` FROM works WHERE id=?`, workID).Scan(&ok)
	return err == nil && ok
}

// UpgradeFallbackIndexes upgrades every public work still indexed as the lone
// fallback chapter, so the anonymous shelf count is right without anyone
// opening the book. The candidate query reads two small tables; only those
// few works are parsed, once per process. kept lists works left as they were
// because they hold derived data (see UpgradeFallbackIndex).
func (s *Store) UpgradeFallbackIndexes(ctx context.Context) (upgraded int, kept []string, err error) {
	rows, err := s.db.Reader().QueryContext(ctx, `SELECT id FROM works WHERE public=1 AND erasing=0 AND `+fallbackStored+` ORDER BY id`)
	if err != nil {
		return 0, nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	for _, id := range ids {
		res, uerr := s.UpgradeFallbackIndex(ctx, id)
		if uerr != nil {
			err = errors.Join(err, uerr)
			continue
		}
		switch res {
		case IndexUpgraded:
			upgraded++
		case IndexKeptForHistory:
			kept = append(kept, id)
		}
	}
	return upgraded, kept, err
}
