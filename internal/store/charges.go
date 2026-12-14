package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"regexp"
	"strings"

	"github.com/nrynss/keel/cost"
	"github.com/nrynss/sagabreaker/internal/savant"
)

var ErrUnpriced = errors.New("missing or invalid Savant rate card")

// Rates are USD nanodollars per token. All three rates must be supplied,
// including explicitly free tokens. The zero card never means free.
type Rates struct {
	model                 string
	input, cached, output cost.Price
}

func NewRates(model string, input, cached, output cost.Price) (Rates, error) {
	if input < 0 || cached < 0 || output < 0 || model != savant.Model || (input == 0 && cached == 0 && output == 0) {
		return Rates{}, ErrUnpriced
	}
	return Rates{model, input, cached, output}, nil
}

// NewFreeRates requires a deliberate decision that the named model is
// currently free. Missing or zero-valued configuration cannot opt in.
func NewFreeRates(model string) (Rates, error) {
	if model != savant.Model {
		return Rates{}, ErrUnpriced
	}
	return Rates{model: model}, nil
}

// Limits are charged to the UTC day of reservation. Reader and Work
// optionally subdivide Public. A zero Admin limit disables admin calls.
type Limits struct{ Public, Reader, Work, Admin cost.Price }

// Billing identifies one submission. Ref is a server-generated unique
// call ID. Admin must be established by the server, never by request data.
type Billing struct {
	Ref, Reader, Work string
	Admin             bool
	// Hold names a reservation made by ReserveHolds that this call replaces.
	Hold string
}

// HoldPrefix marks reservations for calls that have not been sent. Unlike a
// pending charge, such a row never stands for possibly paid work.
const HoldPrefix = "hold_"

func (p Rates) price(input, cached, output int64) (cost.Price, error) {
	if p.input < 0 || p.cached < 0 || p.output < 0 || p.model != savant.Model {
		return 0, ErrUnpriced
	}
	if input < 0 || input > savant.ContextTokens || cached < 0 || cached > input || output < 0 || output > savant.ContextTokens-input {
		return 0, ErrInvalid
	}
	ledger := cost.NewLedger()
	for _, item := range []cost.Charge{
		{Kind: "input", Units: int(input - cached), UnitPrice: p.input},
		{Kind: "cached", Units: int(cached), UnitPrice: p.cached},
		{Kind: "output", Units: int(output), UnitPrice: p.output},
	} {
		if err := ledger.Add(context.Background(), item); err != nil {
			return 0, err
		}
	}
	return ledger.Total()
}

// ReserveCharge serializes the Keel budget check and durable hold in one
// SQLite write transaction. Pending calls never expire automatically.
func (s *Store) ReserveCharge(ctx context.Context, b Billing, limits Limits, p Rates, bound savant.Budget) error {
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if b.Hold != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE inference_charges SET actual=0 WHERE ref=? AND actual IS NULL`, b.Hold); err != nil {
			return err
		}
	}
	if err := reserveCharge(ctx, tx, b, limits, p, bound); err != nil {
		return err
	}
	return tx.Commit()
}

// ReserveHolds reserves several future calls for one reader and work, or none
// of them. The calls have not been sent, so ReleaseHolds may free them.
func (s *Store) ReserveHolds(ctx context.Context, b Billing, refs []string, limits Limits, p Rates, bounds []savant.Budget) error {
	if len(refs) == 0 || len(refs) != len(bounds) {
		return ErrInvalid
	}
	tx, err := s.db.BeginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, ref := range refs {
		if !strings.HasPrefix(ref, HoldPrefix) {
			return ErrInvalid
		}
		b.Ref = ref
		if err := reserveCharge(ctx, tx, b, limits, p, bounds[i]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReleaseHolds frees the holds that no call has replaced.
func (s *Store) ReleaseHolds(ctx context.Context, refs []string) error {
	for _, ref := range refs {
		if !strings.HasPrefix(ref, HoldPrefix) {
			return ErrInvalid
		}
		if _, err := s.db.Writer().ExecContext(ctx, `UPDATE inference_charges SET actual=0 WHERE ref=? AND actual IS NULL`, ref); err != nil {
			return err
		}
	}
	return nil
}

func reserveCharge(ctx context.Context, tx *sql.Tx, b Billing, limits Limits, p Rates, bound savant.Budget) error {
	if strings.TrimSpace(b.Ref) == "" || strings.TrimSpace(b.Reader) == "" || strings.TrimSpace(b.Work) == "" || bound.InputUpperBound <= 0 || bound.OutputLimit <= 0 {
		return ErrInvalid
	}
	if b.Admin && limits.Admin == 0 {
		return cost.ErrOverBudget
	}
	upper := p
	upper.input = max(p.input, p.cached)
	if p.input < 0 {
		return ErrUnpriced
	}
	// The byte bound of a very long book exceeds the whole context window, but
	// the provider can never bill more input than the window leaves after the
	// output limit. Whether the request fits was decided by savant.Estimate.
	input := min(int64(bound.InputUpperBound), int64(savant.ContextTokens)-int64(bound.OutputLimit))
	estimate, err := upper.price(input, 0, int64(bound.OutputLimit))
	if err != nil {
		return err
	}
	reader, work := sha256.Sum256([]byte(b.Reader)), sha256.Sum256([]byte(b.Work))
	var day string
	if err := tx.QueryRowContext(ctx, "SELECT date('now')").Scan(&day); err != nil {
		return err
	}
	// A work whose erasure has begun must never dispatch paid work
	// again, even if a caller reaches admission without a live view.
	var erased bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM works WHERE id=? AND erasing=1)
		OR EXISTS(SELECT 1 FROM erase_operations WHERE owner=? AND work_id=? AND state<>'done')`,
		b.Work, b.Reader, b.Work).Scan(&erased); err != nil {
		return err
	}
	if erased {
		return ErrNotFound
	}
	var pool, readerUsed, workUsed cost.Price
	err = tx.QueryRowContext(ctx, `SELECT coalesce(sum(amount),0),
 coalesce(sum(amount) FILTER (WHERE reader_hash=?),0),
 coalesce(sum(amount) FILTER (WHERE work_hash=?),0)
 FROM (SELECT coalesce(actual,estimate) amount,reader_hash,work_hash
 FROM inference_charges WHERE day=? AND administrator=?)`, reader[:], work[:], day, b.Admin).Scan(&pool, &readerUsed, &workUsed)
	if err != nil {
		return err
	}
	limit := limits.Public
	if b.Admin {
		limit = limits.Admin
	} else {
		if limits.Reader != 0 {
			if err := reserve(limits.Reader, readerUsed, estimate); err != nil {
				return err
			}
		}
		if limits.Work != 0 {
			if err := reserve(limits.Work, workUsed, estimate); err != nil {
				return err
			}
		}
	}
	if err := reserve(limit, pool, estimate); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO inference_charges
 (ref,day,administrator,reader_hash,work_hash,model,input_rate,cached_rate,output_rate,estimate)
 VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(ref) DO NOTHING`, b.Ref, day, b.Admin, reader[:], work[:], p.model, p.input, p.cached, p.output, estimate)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrConflict
	}
	return nil
}

func reserve(limit, used, estimate cost.Price) error {
	budget, err := cost.NewBudget(limit)
	if err != nil {
		return err
	}
	if err := budget.Reserve(used); err != nil {
		return err
	}
	return budget.Reserve(estimate)
}

type Charge struct {
	RequestID, ResponseID string
	HTTPStatus            int
	Rates                 Rates
	Estimate              cost.Price
	Actual                *cost.Price   // nil pending, including ambiguous outcomes
	Usage                 *savant.Usage // nil on release
}

// Charge is an internal reconciliation record. Never expose it by reference
// to an unauthenticated caller.
func (s *Store) Charge(ctx context.Context, ref string) (Charge, error) {
	var c Charge
	var input *int64
	var u savant.Usage
	err := s.db.Reader().QueryRowContext(ctx, `SELECT model,input_rate,cached_rate,output_rate,
 estimate,actual,input,coalesce(cached,0),coalesce(output,0),coalesce(reasoning,0),request_id,response_id,http_status
 FROM inference_charges WHERE ref=?`, ref).Scan(&c.Rates.model, &c.Rates.input, &c.Rates.cached, &c.Rates.output, &c.Estimate, &c.Actual, &input, &u.CachedInput, &u.Output, &u.Reasoning,
		&c.RequestID, &c.ResponseID, &c.HTTPStatus)
	if input != nil {
		u.Input = *input
		u.Total = u.Input + u.Output
		c.Usage = &u
	}
	return c, err
}

// Provider headers and stream fields are untrusted. Retain only bounded,
// opaque identifiers, never free-form errors or partial answers.
var receiptID = regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,256}$`)

// RecordPending stores the identifiers available for reconciliation without
// settling or releasing the hold. Missing identifiers are left blank.
func (s *Store) RecordPending(ctx context.Context, ref, requestID, responseID string, status int) error {
	if !receiptID.MatchString(requestID) {
		requestID = ""
	}
	if !receiptID.MatchString(responseID) {
		responseID = ""
	}
	if status < 100 || status > 599 {
		status = 0
	}
	res, err := s.db.Writer().ExecContext(ctx, `UPDATE inference_charges SET request_id=?,response_id=?,http_status=?
 WHERE ref=? AND actual IS NULL`, requestID, responseID, status, ref)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrConflict
	}
	return nil
}

// ResolveCharge closes the reservation exactly once with the original card.
// Supply nil only for a confirmed unbilled attempt. An unknown outcome must
// remain pending until the provider confirms its usage or non-billing.
func (s *Store) ResolveCharge(ctx context.Context, ref string, u *savant.Usage) error {
	c, err := s.Charge(ctx, ref)
	if err != nil {
		return err
	}
	var amount cost.Price
	var input, cached, output, reasoning *int64
	if u != nil {
		if u.Reasoning < 0 || u.Reasoning > u.Output || u.Total != u.Input+u.Output {
			return ErrInvalid
		}
		amount, err = c.Rates.price(u.Input, u.CachedInput, u.Output)
		if err != nil {
			return err
		}
		input, cached, output, reasoning = &u.Input, &u.CachedInput, &u.Output, &u.Reasoning
	}
	res, err := s.db.Writer().ExecContext(ctx, `UPDATE inference_charges SET actual=?,input=?,cached=?,output=?,reasoning=?
 WHERE ref=? AND actual IS NULL`, amount, input, cached, output, reasoning, ref)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrConflict
	}
	return nil
}
