package reader_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/nrynss/keel/cost"
	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

// splitBook asks about the bell book with a limit that no single call meets.
type splitBook struct {
	db      *store.Store
	q       *reader.Questions
	in      store.QuestionInput
	mu      sync.Mutex
	sources []string // Sources sent, in order of arrival.
	// part answers a call about book text, final the call that combines.
	part  func(source string) (string, error)
	final func(source string) (string, error)
}

const none = `{"claims":[]}`

func claimOf(answer, quote string) string {
	raw, _ := json.Marshal(map[string]any{"claims": []any{map[string]any{"answer": answer, "source": map[string]any{"quote": quote}}}})
	return string(raw)
}

func newSplitBook(t *testing.T, policy analysis.SplitPolicy, through int) *splitBook {
	t.Helper()
	ctx := t.Context()
	b := &splitBook{db: library(t, t.TempDir())}
	rates, err := store.NewRates(savant.Model, 10, 1, 20)
	check(t, err)
	a, err := analysis.NewAdmission(b.db, analysis.AdmissionConfig{Provider: savant.Config{APIKey: "offline", Transport: askTransport(b.serve)},
		Rates: rates, Slots: 2, PerMinute: 60000, Split: policy})
	check(t, err)
	r := reader.New(b.db)
	b.q = reader.NewQuestions(r, a)
	src, err := os.ReadFile("../../testdata/stories/the-bell-book.txt")
	check(t, err)
	w, err := b.db.CreateWork(ctx, owner, "book", src)
	check(t, err)
	_, err = b.db.IndexWork(ctx, owner, w.ID)
	check(t, err)
	session, err := b.db.CreateSession(ctx, owner, w.ID)
	check(t, err)
	b.in = store.QuestionInput{SessionID: session, WorkID: w.ID, ScopeRevision: 1, Question: "How many came home, and who was the girl?"}
	if through > 0 {
		scope, err := r.SetLimit(ctx, owner, session, 1, through)
		check(t, err)
		b.in.ScopeRevision = scope.Revision
	}
	return b
}

func (b *splitBook) serve(req *http.Request) (*http.Response, error) {
	data, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	var envelope struct{ Input string }
	var input struct{ Task, Source string }
	if err := errors.Join(json.Unmarshal(data, &envelope), json.Unmarshal([]byte(envelope.Input), &input)); err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.sources = append(b.sources, input.Source)
	b.mu.Unlock()
	answer := b.part
	if strings.HasPrefix(input.Source, "[") {
		answer = b.final
	}
	text, err := answer(input.Source)
	if err != nil {
		return nil, err
	}
	return response(text)
}

func (b *splitBook) calls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.sources)
}

func (b *splitBook) ask(t *testing.T, ctx context.Context, key string) (store.Question, error) {
	t.Helper()
	record, _, err := b.q.Create(t.Context(), owner, key, b.in)
	check(t, err)
	runErr := b.q.Run(ctx, owner, record.ID, func(store.QuestionDelta) {})
	got, err := b.q.Get(t.Context(), owner, record.ID)
	check(t, err)
	return got, runErr
}

// clues answers each part with the pieces of the question it holds.
func clues(source string) (string, error) {
	claims := []any{}
	for _, c := range [][2]string{
		{"exactly seven passengers came home", "On the final crossing of the Heron, exactly seven passengers came home."},
		{"My name is Lúcia Vale", "“My name is Lúcia Vale."},
	} {
		if strings.Contains(source, c[1]) {
			claims = append(claims, map[string]any{"answer": c[0], "source": map[string]any{"quote": c[1]}})
		}
	}
	raw, err := json.Marshal(map[string]any{"claims": claims})
	return string(raw), err
}

func useAll(source string) (string, error) {
	var list []struct{ Key string }
	if err := json.Unmarshal([]byte(source), &list); err != nil {
		return "", err
	}
	keys := []string{}
	for _, p := range list {
		keys = append(keys, p.Key)
	}
	raw, err := json.Marshal(map[string]any{"use": keys})
	return string(raw), err
}

func (b *splitBook) noOpenHolds(t *testing.T) {
	t.Helper()
	var open int
	check(t, b.db.DB().Reader().QueryRowContext(t.Context(), `SELECT count(*) FROM inference_charges WHERE actual IS NULL AND ref LIKE 'hold_%'`).Scan(&open))
	if open != 0 {
		t.Fatalf("%d holds left open", open)
	}
}

func TestSplitQuestionCombinesClues(t *testing.T) {
	src, err := os.ReadFile("../../testdata/stories/the-bell-book.txt")
	check(t, err)
	for parts, tokens := range map[int]int{2: 400, 3: 314, 4: 1} {
		b := newSplitBook(t, analysis.SplitPolicy{CallTokens: 1, PartTokens: tokens}, 0)
		b.part, b.final = clues, useAll
		got, err := b.ask(t, t.Context(), "key")
		check(t, err)
		if got.State != "complete" || got.Reading == nil || got.Reading.Parts != parts || len(got.Reading.Missing) != 0 || b.calls() != parts+1 {
			t.Fatalf("%d parts: %+v reading %+v after %d calls", parts, got, got.Reading, b.calls())
		}
		if len(got.Citations) != 2 || !strings.Contains(got.Answer, "exactly seven") || !strings.Contains(got.Answer, "Lúcia Vale") {
			t.Fatalf("%d parts: answer %q %+v", parts, got.Answer, got.Citations)
		}
		for i, chapter := range []int{3, 4} {
			p := got.Citations[i].Passage
			if got.Citations[i].Status != evidence.Exact || p.Chapter != chapter || !strings.Contains(string(src[p.Original.Start:p.Original.End]), []string{"exactly seven", "Lúcia Vale"}[i]) {
				t.Fatalf("citation %d opens %+v", i, p)
			}
		}
		b.noOpenHolds(t)
	}
}

func TestFittingQuestionUsesOneCall(t *testing.T) {
	b := newSplitBook(t, analysis.SplitPolicy{CallTokens: 100_000, PartTokens: 1}, 0)
	b.part = clues
	got, err := b.ask(t, t.Context(), "key")
	check(t, err)
	if b.calls() != 1 || got.Reading != nil || got.State != "complete" {
		t.Fatalf("%d calls, %+v", b.calls(), got)
	}
}

// A quote belonging to another part is not evidence for this one, even though
// the book contains it.
func TestSplitQuestionChecksQuoteAgainstItsPart(t *testing.T) {
	b := newSplitBook(t, analysis.SplitPolicy{CallTokens: 1, PartTokens: 1}, 0)
	b.part = func(source string) (string, error) {
		if strings.Contains(source, "green coat") {
			return claimOf("My name is Lúcia Vale", "“My name is Lúcia Vale."), nil
		}
		return none, nil
	}
	got, err := b.ask(t, t.Context(), "key")
	check(t, err)
	if b.calls() != 4 || got.State != "complete" || len(got.Citations) != 0 {
		t.Fatalf("%d calls, %+v", b.calls(), got)
	}
}

// Savant may name a chapter as the whole book numbers it, or by a number that
// is not in the part at all. Neither may lose a good quote.
func TestSplitQuestionAcceptsChapterHints(t *testing.T) {
	for _, hint := range []int{4, 1, 99} {
		b := newSplitBook(t, analysis.SplitPolicy{CallTokens: 1, PartTokens: 400}, 0)
		b.part = func(source string) (string, error) {
			if !strings.Contains(source, "My name is Lúcia Vale") {
				return none, nil
			}
			raw, err := json.Marshal(map[string]any{"claims": []any{map[string]any{"answer": "My name is Lúcia Vale",
				"source": map[string]any{"quote": "“My name is Lúcia Vale.", "chapter": hint}}}})
			return string(raw), err
		}
		b.final = useAll
		got, err := b.ask(t, t.Context(), "key")
		check(t, err)
		if len(got.Citations) != 1 || got.Citations[0].Status != evidence.Exact || got.Citations[0].Passage.Chapter != 4 {
			t.Fatalf("hint %d: %+v", hint, got.Citations)
		}
	}
}

func TestSplitQuestionNamesMissingPartAndRetriesOnlyThat(t *testing.T) {
	b := newSplitBook(t, analysis.SplitPolicy{CallTokens: 1, PartTokens: 1}, 0)
	broken := true
	b.part = func(source string) (string, error) {
		if broken && strings.Contains(source, "seven passengers") {
			return "not json", nil
		}
		return clues(source)
	}
	b.final = useAll
	got, err := b.ask(t, t.Context(), "first")
	check(t, err)
	if got.State != "complete" || got.Reading == nil || len(got.Reading.Missing) != 1 || got.Reading.Missing[0] != (store.ChapterSpan{From: 3, To: 3}) || !strings.Contains(got.Answer, "Lúcia Vale") {
		t.Fatalf("%+v reading %+v", got, got.Reading)
	}
	b.noOpenHolds(t)
	before := b.calls()
	broken = false
	got, err = b.ask(t, t.Context(), "second")
	check(t, err)
	if n := b.calls() - before; n != 2 || len(got.Reading.Missing) != 0 || len(got.Citations) != 2 {
		t.Fatalf("retry made %d calls, %+v", n, got)
	}
}

func TestSplitQuestionFailsWhenNothingCouldBeRead(t *testing.T) {
	b := newSplitBook(t, analysis.SplitPolicy{CallTokens: 1, PartTokens: 1}, 0)
	b.part = func(string) (string, error) { return "not json", nil }
	got, err := b.ask(t, t.Context(), "key")
	if err == nil || got.State != "failed" || got.Reading == nil || len(got.Reading.Missing) != 4 {
		t.Fatalf("%v %+v reading %+v", err, got, got.Reading)
	}
	b.noOpenHolds(t)
}

func TestSplitQuestionCancelled(t *testing.T) {
	b := newSplitBook(t, analysis.SplitPolicy{CallTokens: 1, PartTokens: 1}, 0)
	ctx, cancel := context.WithCancel(t.Context())
	b.part = func(string) (string, error) { cancel(); return "", context.Canceled }
	b.final = func(string) (string, error) { t.Error("combined a cancelled run"); return "", io.EOF }
	got, err := b.ask(t, ctx, "key")
	if err == nil || got.State == "complete" {
		t.Fatalf("%v %+v", err, got)
	}
	b.noOpenHolds(t)
}

// The limit falls inside what would be a part of the whole book: nothing past
// it may be sent, whatever the split.
func TestSplitQuestionKeepsReadingLimit(t *testing.T) {
	b := newSplitBook(t, analysis.SplitPolicy{CallTokens: 1, PartTokens: 260}, 3)
	b.part, b.final = clues, useAll
	got, err := b.ask(t, t.Context(), "key")
	check(t, err)
	if got.State != "complete" || got.Reading == nil {
		t.Fatalf("%+v", got)
	}
	for _, s := range b.sources {
		if strings.Contains(s, "Lúcia") || strings.Contains(s, "margin") {
			t.Fatal("a part reached past the reading limit")
		}
	}
}

func TestSplitQuestionReservesEverythingFirst(t *testing.T) {
	b := newSplitBook(t, analysis.SplitPolicy{CallTokens: 1, PartTokens: 1}, 0)
	rates, err := store.NewRates(savant.Model, 10, 1, 20)
	check(t, err)
	bound := savant.Budget{InputUpperBound: 1000, OutputLimit: 100}
	const one = cost.Price(1000*10 + 100*20)
	limits := store.Limits{Public: one*3 + one/2, Reader: one * 100, Work: one * 100}
	who := store.Billing{Reader: owner, Work: b.in.WorkID}
	refs := []string{store.HoldPrefix + "a", store.HoldPrefix + "b", store.HoldPrefix + "c", store.HoldPrefix + "d"}
	if err := b.db.ReserveHolds(t.Context(), who, refs, limits, rates, []savant.Budget{bound, bound, bound, bound}); !errors.Is(err, cost.ErrOverBudget) {
		t.Fatalf("four holds: %v", err)
	}
	// The refusal left nothing behind: three still fit, and a call can take
	// the place of its own hold when the budget is otherwise full.
	check(t, b.db.ReserveHolds(t.Context(), who, refs[:3], limits, rates, []savant.Budget{bound, bound, bound}))
	who.Ref = "call"
	if err := b.db.ReserveCharge(t.Context(), who, limits, rates, bound); !errors.Is(err, cost.ErrOverBudget) {
		t.Fatalf("call beside full holds: %v", err)
	}
	who.Hold = refs[0]
	check(t, b.db.ReserveCharge(t.Context(), who, limits, rates, bound))
}
