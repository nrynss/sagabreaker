package analysis

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"github.com/nrynss/sagabreaker/corpus"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nrynss/keel/cost"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

func openStore(t *testing.T, root string) *store.Store {
	t.Helper()
	db, err := store.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func config(t *testing.T) AdmissionConfig {
	t.Helper()
	// Synthetic prices in nanodollars. No live rate or key is needed.
	rates, err := store.NewRates(savant.Model, 10, 2, 30)
	if err != nil {
		t.Fatal(err)
	}
	return AdmissionConfig{Provider: savant.Config{APIKey: "fake", Transport: roundTrip(func(*http.Request) (*http.Response, error) { panic("unexpected provider call") })}, Rates: rates, Slots: 1, PerMinute: 60000}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	return f(r)
}

func admission(t *testing.T, db *store.Store, c AdmissionConfig) *Admission {
	t.Helper()
	a, err := NewAdmission(db, c)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func bill(ref string) store.Billing { return store.Billing{Ref: ref, Reader: "r", Work: "w"} }
func request() savant.Request {
	return savant.Request{Instructions: "Answer", Edition: "a", Source: "Teo is in Reykjavík.", Task: "Where?", CacheKey: "s", MaxOutputTokens: 100}
}
func emit(string) error { return nil }

func TestSettlement(t *testing.T) {
	ctx := t.Context()
	db := openStore(t, t.TempDir())
	a := admission(t, db, config(t))
	if a.limits.Public != PublicDailyCap || a.pace.Name == "" {
		t.Fatal("missing daily cap or shared pacer")
	}
	a.client = savant.NewFixture(os.DirFS("../../testdata/savant"))
	result, err := a.Do(ctx, bill("call"), Question, request(), emit)
	if err != nil {
		t.Fatal(err)
	}
	charge, err := db.Charge(ctx, "call")
	bound, _ := savant.Estimate(request())
	if err != nil || charge.Actual == nil || *charge.Actual != 20*10+80*2+24*30 || charge.Usage == nil || *charge.Usage != *result.Usage || charge.Estimate != cost.Price(bound.InputUpperBound*10+100*30) {
		t.Fatalf("%+v %v", charge, err)
	}
	if err := db.ResolveCharge(ctx, "call", nil); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	if _, err := a.Do(ctx, bill("call"), Question, request(), emit); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
}

func TestDurableUnknownAndRelease(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	c := config(t)
	bound, _ := savant.Estimate(request())
	c.Limits.Public = cost.Price(bound.InputUpperBound*10 + 100*30)
	t.Run("disconnect", func(t *testing.T) {
		db := openStore(t, root)
		c.Provider.Transport = roundTrip(func(*http.Request) (*http.Response, error) { return nil, io.EOF })
		a := admission(t, db, c)
		if _, err := a.Do(ctx, bill("pending"), Question, request(), emit); !errors.Is(err, savant.ErrTransport) {
			t.Fatal(err)
		}
	})
	db := openStore(t, root)
	p, err := db.Charge(ctx, "pending")
	if err != nil || p.Actual != nil || p.Estimate != c.Limits.Public {
		t.Fatalf("%+v %v", p, err)
	}
	c.Provider.Retries = 2
	attempts := 0
	c.Provider.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		attempts++
		return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	a := admission(t, db, c)
	if _, err := a.Do(ctx, bill("blocked"), Question, request(), emit); !errors.Is(err, cost.ErrOverBudget) {
		t.Fatal(err)
	}
	if err := db.ResolveCharge(ctx, "pending", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Do(ctx, bill("refused"), Question, request(), emit); !errors.Is(err, savant.ErrRateLimit) || attempts != 1 {
		t.Fatalf("%d %v", attempts, err)
	}
	released, err := db.Charge(ctx, "refused")
	if err != nil || released.Actual == nil || *released.Actual != 0 || released.Usage != nil {
		t.Fatalf("%+v %v", released, err)
	}
}

func TestAtomicReservations(t *testing.T) {
	root := t.TempDir()
	dbs := []*store.Store{openStore(t, root), openStore(t, root)}
	ctx := t.Context()
	rates := config(t).Rates
	limits := store.Limits{Public: 400, Admin: 40}
	bound := savant.Budget{InputUpperBound: 1, OutputLimit: 1}
	var wg sync.WaitGroup
	results := make(chan error, 40)
	for i := range 40 {
		wg.Go(func() { results <- dbs[i%2].ReserveCharge(ctx, bill(fmt.Sprint(i)), limits, rates, bound) })
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else if !errors.Is(err, cost.ErrOverBudget) {
			t.Fatal(err)
		}
	}
	if successes != 10 {
		t.Fatal(successes)
	}
	admin := bill("admin")
	admin.Admin = true
	if err := dbs[0].ReserveCharge(ctx, admin, limits, rates, bound); err != nil {
		t.Fatal(err)
	}
	admin.Ref = "second"
	if err := dbs[1].ReserveCharge(ctx, admin, limits, rates, bound); !errors.Is(err, cost.ErrOverBudget) {
		t.Fatal(err)
	}
}

// At Savant's list price the daily cap allows five uncached questions on the
// whole Mahabharata, asked one after another, and refuses the sixth.
func TestDailyCapAtListPrice(t *testing.T) {
	db := openStore(t, t.TempDir())
	ctx := t.Context()
	rates, err := store.NewRates(savant.Model, 100, 10, 500)
	if err != nil {
		t.Fatal(err)
	}
	limits := store.Limits{Public: PublicDailyCap}
	bound := savant.Budget{InputUpperBound: 14_600_000, OutputLimit: 16_384}
	usage := savant.Usage{Input: 3_630_042, Output: 16_000, Total: 3_646_042}
	for i := range 5 {
		ref := fmt.Sprint(i)
		if err := db.ReserveCharge(ctx, bill(ref), limits, rates, bound); err != nil {
			t.Fatal(ref, err)
		}
		if err := db.ResolveCharge(ctx, ref, &usage); err != nil {
			t.Fatal(ref, err)
		}
	}
	c, err := db.Charge(ctx, "0")
	if err != nil || c.Actual == nil || *c.Actual != 3_630_042*100+16_000*500 {
		t.Fatalf("settled charge %+v %v", c, err)
	}
	if err := db.ReserveCharge(ctx, bill("sixth"), limits, rates, bound); !errors.Is(err, cost.ErrOverBudget) {
		t.Fatalf("sixth question = %v, want over budget", err)
	}
	// A small book still fits in what is left.
	small := savant.Budget{InputUpperBound: 200_000, OutputLimit: 16_384}
	if err := db.ReserveCharge(ctx, bill("small"), limits, rates, small); err != nil {
		t.Fatal("small book", err)
	}
}

func TestSubLimitsAndUnpriced(t *testing.T) {
	db := openStore(t, t.TempDir())
	c := config(t)
	c.Rates = store.Rates{}
	if _, err := NewAdmission(db, c); !errors.Is(err, store.ErrUnpriced) {
		t.Fatal(err)
	}
	if _, err := store.NewRates("unknown", 0, 0, 0); !errors.Is(err, store.ErrUnpriced) {
		t.Fatal(err)
	}
	rates, _ := store.NewRates(savant.Model, 1, 3, 1)
	limits := store.Limits{Public: 100, Reader: 7, Work: 7}
	bound := savant.Budget{InputUpperBound: 2, OutputLimit: 1}
	reserve := func(b store.Billing) error { return db.ReserveCharge(t.Context(), b, limits, rates, bound) }
	if err := reserve(bill("1")); err != nil {
		t.Fatal(err)
	}
	for _, b := range []store.Billing{{Ref: "2", Reader: "r", Work: "other"}, {Ref: "3", Reader: "other", Work: "w"}} {
		if err := reserve(b); !errors.Is(err, cost.ErrOverBudget) {
			t.Fatal(err)
		}
	}
	rates, _ = store.NewRates(savant.Model, math.MaxInt64, 0, 0)
	if err := reserve(bill("overflow")); !errors.Is(err, cost.ErrOverflow) {
		t.Fatal(err)
	}
}

func TestInteractivePriority(t *testing.T) {
	db := openStore(t, t.TempDir())
	for _, slots := range []int{1, 2} {
		for _, task := range []Task{Question, Recap, SelectedChapter} {
			c := config(t)
			c.Slots = slots
			a := admission(t, db, c)
			a.pace.PerMinute = 0 // exercise only the gate inside the virtual clock
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				order := make(chan Task, 3)
				release := make(chan struct{})
				run := func(task Task, block bool) {
					if err := a.admit(ctx, task, func() error {
						order <- task
						if block {
							<-release
						}
						return nil
					}); err != nil {
						t.Error(err)
					}
				}
				go run(Extraction, true)
				synctest.Wait()
				go run(Extraction, false)
				synctest.Wait()
				go run(task, false)
				synctest.Wait()
				if len(order) != slots {
					t.Errorf("running/started = %d, want %d", len(order), slots)
				}
				close(release)
				synctest.Wait()
				if len(order) != 3 || <-order != Extraction || <-order != task || <-order != Extraction {
					t.Error("wrong admission order")
				}
			})
		}
	}
}

func TestCanceledQueueAndPacing(t *testing.T) {
	db := openStore(t, t.TempDir())
	a := admission(t, db, config(t))
	a.pace.PerMinute = 60
	a.pace.Name = t.Name() + time.Now().String()
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		start := time.Now()
		if err := a.admit(ctx, Extraction, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		canceled, cancel := context.WithCancel(ctx)
		go func() {
			if _, err := a.Do(canceled, bill("cancel"), Question, request(), emit); !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		if err := a.admit(ctx, Question, func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed < time.Second || elapsed >= 2*time.Second {
			t.Errorf("shared pacing: %v", elapsed)
		}
	})
	if _, err := db.Charge(t.Context(), "cancel"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestCancellationAfterDispatchKeepsConfirmedUsage(t *testing.T) {
	db := openStore(t, t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := config(t)
	c.Provider.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		cancel()
		return savant.StreamFixture("", []byte(`{"id":"partial","status":"incomplete","usage":{"input_tokens":12,"output_tokens":20,"total_tokens":32,"input_tokens_details":{"cached_tokens":2},"output_tokens_details":{"reasoning_tokens":15}}}`)), nil
	})
	req := request()
	req.Schema = &savant.Schema{Name: "record", Definition: []byte(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"],"additionalProperties":false}`)}
	a := admission(t, db, c)
	if _, err := a.Do(ctx, bill("partial"), Extraction, req, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	charge, err := db.Charge(t.Context(), "partial")
	if err != nil || charge.Actual == nil || *charge.Actual != 704 {
		t.Fatalf("%+v %v", charge, err)
	}
}

func TestFreePricingRequiresOptIn(t *testing.T) {
	if _, err := store.NewRates(savant.Model, 0, 0, 0); !errors.Is(err, store.ErrUnpriced) {
		t.Fatal("zero config admitted", err)
	}
	for _, model := range []string{"", "unknown"} {
		if _, err := store.NewFreeRates(model); !errors.Is(err, store.ErrUnpriced) {
			t.Fatal("unknown free model admitted", err)
		}
	}
	c := config(t)
	rates, err := store.NewFreeRates(savant.Model)
	if err != nil {
		t.Fatal(err)
	}
	c.Rates = rates
	db := openStore(t, t.TempDir())
	a := admission(t, db, c)
	a.client = savant.NewFixture(os.DirFS("../../testdata/savant"))
	got, err := a.Do(t.Context(), bill("explicit-free"), Question, request(), emit)
	if err != nil {
		t.Fatal(err)
	}
	charge, err := db.Charge(t.Context(), "explicit-free")
	if err != nil || charge.Estimate != 0 || charge.Actual == nil || *charge.Actual != 0 || charge.Usage == nil || *charge.Usage != *got.Usage {
		t.Fatalf("free usage not recorded: %+v %v", charge, err)
	}
}

func TestTruncatedStreamReconciliation(t *testing.T) {
	root := t.TempDir()
	c := config(t)
	calls := 0
	raw, err := os.ReadFile("../../testdata/savant/cancel.http")
	if err != nil {
		t.Fatal(err)
	}
	c.Provider.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		return http.ReadResponse(bufio.NewReader(strings.NewReader(string(raw))), r)
	})
	t.Run("truncated", func(t *testing.T) {
		db := openStore(t, root)
		a := admission(t, db, c)
		if _, err := a.Do(t.Context(), bill("truncated"), Question, request(), emit); !errors.Is(err, savant.ErrIncomplete) {
			t.Fatal(err)
		}
	})
	db := openStore(t, root)
	p, err := db.Charge(t.Context(), "truncated")
	if err != nil || p.Actual != nil || p.Estimate <= 0 || p.Usage != nil || p.RequestID != "req_local" || p.ResponseID != "resp_local" || p.HTTPStatus != 200 {
		t.Fatalf("unexpected receipt: %+v %v", p, err)
	}
	a := admission(t, db, c)
	if _, err := a.Do(t.Context(), bill("truncated"), Question, request(), emit); !errors.Is(err, store.ErrConflict) || calls != 1 {
		t.Fatalf("replayed %d %v", calls, err)
	}
}

// A 413 may be the provider rejecting a long request, or a proxy in front of
// it; either way a request left the building, so the charge stays pending
// rather than being released, and the reference is never replayed.
func TestRequestTooLargeStaysPendingAndIsNotReplayed(t *testing.T) {
	ctx := t.Context()
	db := openStore(t, t.TempDir())
	c := config(t)
	calls := 0
	c.Provider.Retries = 3
	c.Provider.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusRequestEntityTooLarge, Header: http.Header{"X-Request-Id": {"req-413"}}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	a := admission(t, db, c)
	if _, err := a.Do(ctx, bill("long"), Question, request(), emit); !errors.Is(err, savant.ErrTooLong) {
		t.Fatalf("got %v, want ErrTooLong", err)
	}
	if calls != 1 {
		t.Fatalf("%d provider calls, want exactly one", calls)
	}
	charge, err := db.Charge(ctx, "long")
	if err != nil || charge.Actual != nil || charge.Usage != nil || charge.Estimate == 0 {
		t.Fatalf("charge should be pending with its reservation: %+v %v", charge, err)
	}
	if _, err := a.Do(ctx, bill("long"), Question, request(), emit); !errors.Is(err, store.ErrConflict) || calls != 1 {
		t.Fatalf("replay: %v after %d calls", err, calls)
	}
}

// The Bible's byte bound is larger than the whole context window. Its hold
// must be capped at the window, not refused before the call is made.
func TestBibleSizedRequestIsReservedAndSent(t *testing.T) {
	books, err := corpus.Load(os.DirFS("../.."))
	if err != nil {
		t.Fatal(err)
	}
	db := openStore(t, t.TempDir())
	c := config(t)
	c.Limits = store.Limits{Public: 1000 * cost.Dollar}
	calls := 0
	c.Provider.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusRequestEntityTooLarge, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
	})
	req := request()
	req.Source, req.MaxOutputTokens = string(books["holy-bible"]), 32768
	bound, err := savant.Estimate(req)
	if err != nil || bound.InputUpperBound <= savant.ContextTokens {
		t.Fatalf("bound %+v %v: this test needs a byte bound above the window", bound, err)
	}
	if _, err := admission(t, db, c).Do(t.Context(), bill("bible"), Question, req, emit); !errors.Is(err, savant.ErrTooLong) || calls != 1 {
		t.Fatalf("got %v after %d calls, want the request to reach the provider", err, calls)
	}
	charge, err := db.Charge(t.Context(), "bible")
	want := cost.Price((savant.ContextTokens-32768)*10 + 32768*30)
	if err != nil || charge.Estimate != want {
		t.Fatalf("hold %v, want %v: %v", charge.Estimate, want, err)
	}
}
