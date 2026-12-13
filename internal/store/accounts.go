package store

import (
	"context"
	"crypto/subtle"
	"errors"
	"strings"
)

// Email accounts (T9.1): account rows, one-time sign-in codes and
// account sessions. Only hashes are stored for codes (bound to the
// sign-in flow's cookie) and session tokens; the anonymous-owner
// migration moves a browser's existing footprint to the account in
// one transaction on first sign-in.

// UpsertAccount records an account on first sign-in and returns the
// stored display address. The display address is written once: a
// later sign-in with different local-part casing keeps the first form.
func (s *Store) UpsertAccount(ctx context.Context, id, email string, now int64) (string, error) {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(email) == "" || now <= 0 {
		return "", ErrInvalid
	}
	if _, err := s.db.Writer().ExecContext(ctx,
		`INSERT INTO accounts(id,email,created_at) VALUES(?,?,?) ON CONFLICT(id) DO NOTHING`,
		id, email, now); err != nil {
		return "", err
	}
	var stored string
	err := s.db.Reader().QueryRowContext(ctx, `SELECT email FROM accounts WHERE id=?`, id).Scan(&stored)
	return stored, err
}

// PutEmailCode stores (or replaces) the pending code for one sign-in
// flow. Replacing resets the attempt count: a fresh code is a fresh
// budget for that flow, exactly like the code it replaced. No address
// is stored with the code (migration 0016): the verify request
// carries it, and only its derived account id is bound here.
func (s *Store) PutEmailCode(ctx context.Context, pendingKey, accountID, codeHash string, expiresAt, now int64) error {
	if strings.TrimSpace(pendingKey) == "" || strings.TrimSpace(accountID) == "" ||
		strings.TrimSpace(codeHash) == "" || expiresAt <= now {
		return ErrInvalid
	}
	_, err := s.db.Writer().ExecContext(ctx,
		`INSERT INTO email_codes(pending_key,account_id,code_hash,attempts,expires_at,created_at)
		 VALUES(?,?,?,0,?,?)
		 ON CONFLICT(pending_key) DO UPDATE SET
		   account_id=excluded.account_id,code_hash=excluded.code_hash,
		   attempts=0,expires_at=excluded.expires_at,created_at=excluded.created_at`,
		pendingKey, accountID, codeHash, expiresAt, now)
	return err
}

// SweepExpiredEmailCodes deletes every pending code whose expiry has
// passed. Start calls it opportunistically so expired rows do not
// accumulate for flows that never come back to verify.
func (s *Store) SweepExpiredEmailCodes(ctx context.Context, now int64) error {
	_, err := s.db.Writer().ExecContext(ctx, `DELETE FROM email_codes WHERE expires_at<=?`, now)
	return err
}

// SweepExpiredSessions deletes every account session whose expiry has
// passed. Sign-in calls it opportunistically; single sessions are
// also deleted on resolve (AccountBySessionToken).
func (s *Store) SweepExpiredSessions(ctx context.Context, now int64) error {
	_, err := s.db.Writer().ExecContext(ctx, `DELETE FROM account_sessions WHERE expires_at<=?`, now)
	return err
}

// CheckEmailCode verifies one presented code hash against the flow's
// pending code, in one write transaction: a match consumes the code
// (single use); a mismatch — wrong code, wrong address for this
// flow, expired or burned — costs one attempt, and the code is
// deleted when the attempt budget is spent or the code has expired.
// The comparison is constant time. Every refusal is the same
// (false, nil), so callers cannot tell the cases apart.
func (s *Store) CheckEmailCode(ctx context.Context, pendingKey, accountID, presentedHash string, now int64, maxAttempts int) (bool, error) {
	if strings.TrimSpace(pendingKey) == "" || maxAttempts < 1 {
		return false, ErrInvalid
	}
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var rowAccount, rowHash string
	var attempts int
	var expiresAt int64
	err = tx.QueryRowContext(ctx,
		`SELECT account_id,code_hash,attempts,expires_at FROM email_codes WHERE pending_key=?`,
		pendingKey).Scan(&rowAccount, &rowHash, &attempts, &expiresAt)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if now >= expiresAt {
		if _, derr := tx.ExecContext(ctx, `DELETE FROM email_codes WHERE pending_key=?`, pendingKey); derr != nil {
			return false, derr
		}
		if cerr := tx.Commit(); cerr != nil {
			return false, cerr
		}
		return false, nil
	}
	match := rowAccount == accountID && len(rowHash) == len(presentedHash) &&
		subtle.ConstantTimeCompare([]byte(rowHash), []byte(presentedHash)) == 1
	if match {
		if _, derr := tx.ExecContext(ctx, `DELETE FROM email_codes WHERE pending_key=?`, pendingKey); derr != nil {
			return false, derr
		}
		if cerr := tx.Commit(); cerr != nil {
			return false, cerr
		}
		return true, nil
	}
	attempts++
	if attempts >= maxAttempts {
		if _, derr := tx.ExecContext(ctx, `DELETE FROM email_codes WHERE pending_key=?`, pendingKey); derr != nil {
			return false, derr
		}
	} else if _, uerr := tx.ExecContext(ctx,
		`UPDATE email_codes SET attempts=? WHERE pending_key=?`, attempts, pendingKey); uerr != nil {
		return false, uerr
	}
	if cerr := tx.Commit(); cerr != nil {
		return false, cerr
	}
	return false, nil
}

// CreateAccountSession stores one session token hash for an account.
func (s *Store) CreateAccountSession(ctx context.Context, tokenHash, accountID string, createdAt, expiresAt int64) error {
	if strings.TrimSpace(tokenHash) == "" || strings.TrimSpace(accountID) == "" || expiresAt <= createdAt {
		return ErrInvalid
	}
	_, err := s.db.Writer().ExecContext(ctx,
		`INSERT INTO account_sessions(token_hash,account_id,created_at,expires_at) VALUES(?,?,?,?)`,
		tokenHash, accountID, createdAt, expiresAt)
	return err
}

// AccountBySessionToken resolves a session token hash to its account.
// An expired session is deleted on the way out and reports not-found,
// exactly like an unknown token.
func (s *Store) AccountBySessionToken(ctx context.Context, tokenHash string, now int64) (accountID, email string, ok bool, err error) {
	if strings.TrimSpace(tokenHash) == "" {
		return "", "", false, nil
	}
	var expiresAt int64
	err = s.db.Reader().QueryRowContext(ctx,
		`SELECT a.id,a.email,s.expires_at FROM account_sessions s
		 JOIN accounts a ON a.id=s.account_id WHERE s.token_hash=?`,
		tokenHash).Scan(&accountID, &email, &expiresAt)
	if errors.Is(err, ErrNotFound) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	if now >= expiresAt {
		_, _ = s.db.Writer().ExecContext(ctx, `DELETE FROM account_sessions WHERE token_hash=?`, tokenHash)
		return "", "", false, nil
	}
	return accountID, email, true, nil
}

// DeleteAccountSession revokes one session token hash (sign-out).
// Deleting an unknown token is a no-op.
func (s *Store) DeleteAccountSession(ctx context.Context, tokenHash string) error {
	if strings.TrimSpace(tokenHash) == "" {
		return nil
	}
	_, err := s.db.Writer().ExecContext(ctx, `DELETE FROM account_sessions WHERE token_hash=?`, tokenHash)
	return err
}

// MigrateAnonOwner moves one anonymous browser owner's whole footprint
// to an account in a single write transaction, on first sign-in from
// that browser. The direct owner columns (from migrations 0001-0014)
// are: works.owner, reading_sessions.owner, analyses.owner,
// questions.owner and erase_operations.owner. Children keyed by
// analysis or session (messages, analysis_jobs, evidence, cast/beats/
// scenes layers, question_deltas, stage_keel_jobs, ...) follow their
// parents automatically and are not touched. Two owner-denominated
// side columns are updated with their parents: analysis_jobs.
// owner_scope and erase_cache_keys.owner_scope hold the owner id (or
// "public") for cache sharing, and analysis_jobs.scope_key embeds the
// owner in the scope hash, so both are recomputed for the migrated
// rows. The media index row for each migrated work's original blob
// carries the uploading owner and is checked against works.owner on
// every read (Store.Original), so it migrates with the work. The
// inference charge ledger is deliberately untouched: its reader/work
// references are hashes, kept for budget accounting.
//
// Cache keys proper (analysis_jobs.cache_key, the Keel cache) embed
// the old owner in a one-way hash over the stage inputs and cannot be
// recomputed from the stored rows (the source hash is not stored).
// Committed projections stay readable — every read surface resolves
// them by (stage, through) under the migrated analysis — but an
// uncommitted stage row's validated replay is orphaned under its old
// key and a fresh dispatch under the account key may repay it. That
// is the accepted cost of a one-time identity move.
//
// Collisions with rows the account already owns under the same unique
// keys (questions.(owner,request_key), the partial analyses
// (owner,session_id,work_id) index) resolve in the account's favour:
// the anonymous duplicate is deleted (with its thread_beats, the one
// projection without a cascade) before the update, so the migration
// itself never fails on a key the account already holds. An empty or
// identical source is a no-op.
func (s *Store) MigrateAnonOwner(ctx context.Context, anonOwner, accountID string) error {
	if strings.TrimSpace(anonOwner) == "" || strings.TrimSpace(accountID) == "" || anonOwner == accountID {
		return nil
	}
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Capture the migrated sessions' scope fields before the owner
	// update, so their stage rows' scope keys can be recomputed under
	// the account owner below.
	type sessionScope struct {
		id, workID, edition string
		through             int
		revision            int64
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT s.id,s.work_id,w.edition_hash,s.through_chapter,s.scope_revision
		 FROM reading_sessions s JOIN works w ON w.id=s.work_id WHERE s.owner=?`, anonOwner)
	if err != nil {
		return err
	}
	var sessions []sessionScope
	for rows.Next() {
		var sc sessionScope
		if serr := rows.Scan(&sc.id, &sc.workID, &sc.edition, &sc.through, &sc.revision); serr != nil {
			rows.Close()
			return serr
		}
		sessions = append(sessions, sc)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	exec := func(q string, args ...any) error {
		_, err := tx.ExecContext(ctx, q, args...)
		return err
	}
	// Media blob ownership follows the work (see doc comment).
	if err := exec(`UPDATE media SET owner=? WHERE owner=?
		AND id IN (SELECT original_id FROM works WHERE owner=?)`,
		accountID, anonOwner, anonOwner); err != nil {
		return err
	}
	// Account-favouring duplicate cleanup for the two unique keys.
	if err := exec(`DELETE FROM thread_beats WHERE analysis_id IN
		(SELECT a.id FROM analyses a WHERE a.owner=? AND a.session_id<>''
		 AND EXISTS(SELECT 1 FROM analyses b WHERE b.owner=? AND b.session_id=a.session_id AND b.work_id=a.work_id))`,
		anonOwner, accountID); err != nil {
		return err
	}
	if err := exec(`DELETE FROM analyses WHERE owner=? AND session_id<>''
		AND EXISTS(SELECT 1 FROM analyses b WHERE b.owner=? AND b.session_id=analyses.session_id AND b.work_id=analyses.work_id)`,
		anonOwner, accountID); err != nil {
		return err
	}
	if err := exec(`DELETE FROM questions WHERE owner=?
		AND EXISTS(SELECT 1 FROM questions q WHERE q.owner=? AND q.request_key=questions.request_key)`,
		anonOwner, accountID); err != nil {
		return err
	}
	for _, q := range []string{
		`UPDATE works SET owner=? WHERE owner=?`,
		`UPDATE reading_sessions SET owner=? WHERE owner=?`,
		`UPDATE analyses SET owner=? WHERE owner=?`,
		`UPDATE questions SET owner=? WHERE owner=?`,
		`UPDATE erase_operations SET owner=? WHERE owner=?`,
	} {
		if err := exec(q, accountID, anonOwner); err != nil {
			return err
		}
	}
	if err := exec(`UPDATE analysis_jobs SET owner_scope=? WHERE owner_scope=?
		AND analysis_id IN (SELECT id FROM analyses WHERE owner=?)`,
		accountID, anonOwner, accountID); err != nil {
		return err
	}
	if err := exec(`UPDATE erase_cache_keys SET owner_scope=? WHERE owner_scope=?
		AND operation_id IN (SELECT id FROM erase_operations WHERE owner=?)`,
		accountID, anonOwner, accountID); err != nil {
		return err
	}
	for _, sc := range sessions {
		scope := ReadingScope{Owner: accountID, ID: sc.id, WorkID: sc.workID,
			EditionHash: sc.edition, Through: sc.through, Revision: sc.revision}
		if err := exec(`UPDATE analysis_jobs SET scope_key=? WHERE session_id=?`, scope.CacheKey(), sc.id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
