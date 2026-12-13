package store

import (
	"context"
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
		d, err = ingest.Parse(raw)
		if err != nil {
			return nil, err
		}
	}
	if d.EditionHash != w.EditionHash {
		return nil, errors.New("original edition checksum mismatch")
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
	for _, v := range d.Volumes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO volumes(work_id,ordinal,title,start_byte,end_byte) VALUES(?,?,?,?,?)`,
			key, v.Ordinal, v.Title, v.Start, v.End); err != nil {
			return nil, err
		}
	}
	for _, c := range d.Chapters {
		if _, err := tx.ExecContext(ctx, `INSERT INTO chapters(work_id,ordinal,volume,title,start_byte,end_byte,uncertain) VALUES(?,?,?,?,?,?,?)`,
			key, c.Ordinal, c.Volume, c.Title, c.Start, c.End, c.Uncertain); err != nil {
			return nil, err
		}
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
