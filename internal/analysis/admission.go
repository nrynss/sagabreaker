// Package analysis coordinates provider work for a single service process.
package analysis

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"time"

	"github.com/nrynss/keel/cost"
	"github.com/nrynss/keel/throttle"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

type Task int

const (
	Extraction Task = iota
	Question
	Recap
	SelectedChapter
)

type AdmissionConfig struct {
	Provider         savant.Config
	Slots, PerMinute int
	Rates            store.Rates
	Limits           store.Limits
	Split            SplitPolicy
	// RateRetries is how often a call refused with HTTP 429 is sent again.
	// SubQ documents that refusal as uncharged. Zero means never.
	RateRetries int
}

type Admission struct {
	gate   *throttle.PriorityGate
	pace   throttle.Config
	db     *store.Store
	client *savant.Client
	rates  store.Rates
	limits store.Limits
	split  SplitPolicy
	input  *inputGate
	again  int
}

// PublicDailyCap is what all readers together may spend on Savant per UTC day.
const PublicDailyCap = 2 * cost.Dollar

// NewAdmission is constructed once and shared by reader and background
// workers. Every submission goes through the same gate and pacer, including
// any retries explicitly scheduled with a fresh billing reference.
func NewAdmission(db *store.Store, c AdmissionConfig) (*Admission, error) {
	if c.Rates == (store.Rates{}) {
		return nil, store.ErrUnpriced
	}
	if db == nil || c.PerMinute <= 0 || c.Limits.Public < 0 || c.Limits.Admin < 0 || c.Limits.Work < 0 || c.Limits.Reader < 0 {
		return nil, store.ErrInvalid
	}
	if c.Limits.Public == 0 {
		c.Limits.Public = PublicDailyCap
	}
	reserved := 0
	if c.Slots > 1 {
		reserved = 1
	}
	gate, err := throttle.NewPriorityGate(c.Slots, reserved, 0)
	if err != nil {
		return nil, err
	}
	c.Provider.Retries = 0
	client, err := savant.New(c.Provider)
	if err != nil {
		return nil, err
	}
	return &Admission{db: db, client: client, gate: gate, rates: c.Rates, limits: c.Limits, split: c.Split, input: newInputGate(InputTokensInFlight), again: c.RateRetries, pace: throttle.Config{Name: "subq-savant", PerMinute: c.PerMinute, Attempts: 1}}, nil
}

func (a *Admission) admit(ctx context.Context, task Task, call throttle.Call) error {
	var class throttle.Class
	switch task {
	case Question, Recap, SelectedChapter:
		class = throttle.Interactive
	case Extraction:
		class = throttle.Background
	default:
		return store.ErrInvalid
	}
	return a.gate.Retry(ctx, a.pace, nil, call, class)
}

// Do reserves only after queueing and pacing, so a backlog cannot consume
// budget ahead of readers. Use a server-generated billing reference even for
// interactive calls. Never replay a pending reference after an interruption.
func (a *Admission) Do(ctx context.Context, b store.Billing, task Task, req savant.Request, emit func(string) error) (savant.Result, error) {
	if (req.Schema == nil) != (emit != nil) {
		return savant.Result{}, savant.ErrInvalid
	}
	bound, err := savant.Estimate(req)
	if err != nil {
		return savant.Result{}, err
	}
	// Wait for room before taking a slot, so a waiting long book blocks nobody.
	release, err := a.input.acquire(ctx, task == Extraction, bound.EstimatedInputTokens)
	if err != nil {
		return savant.Result{}, err
	}
	defer release()
	var result savant.Result
	err = a.admit(ctx, task, func() error {
		if err := a.db.ReserveCharge(ctx, b, a.limits, a.rates, bound); err != nil {
			return err
		}
		var callErr error
		result, callErr = a.send(ctx, req, emit)
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		// The stage row keeps this text too, but questions and recaps do not.
		if broken, ok := errors.AsType[*savant.TransportError](callErr); ok {
			slog.Warn("provider call outcome unknown", "ref", b.Ref, "detail", broken.Error())
		}
		if result.Usage == nil && result.Attempts != 0 && result.HTTPStatus != http.StatusTooManyRequests {
			// Transport errors and missing usage can still represent paid work.
			if callErr == nil {
				callErr = savant.ErrMalformed
			}
			if err := a.db.RecordPending(cleanup, b.Ref, result.RequestID, result.ResponseID, result.HTTPStatus); err != nil {
				return errors.Join(callErr, err)
			}
			return callErr
		}
		if err := a.db.ResolveCharge(cleanup, b.Ref, result.Usage); err != nil {
			return errors.Join(callErr, err)
		}
		return callErr
	})
	return result, err
}

// send repeats only a call refused with HTTP 429, which did no work, cost
// nothing and emitted nothing. The per-minute limits reset each minute, so the
// waits reach past one.
func (a *Admission) send(ctx context.Context, req savant.Request, emit func(string) error) (savant.Result, error) {
	for attempt := 0; ; attempt++ {
		result, err := a.client.Do(ctx, req, emit)
		if !errors.Is(err, savant.ErrRateLimit) || attempt >= a.again {
			return result, err
		}
		delay := 20 * time.Second << attempt
		select {
		case <-time.After(delay + rand.N(delay/2)):
		case <-ctx.Done():
			return result, errors.Join(err, ctx.Err())
		}
	}
}
