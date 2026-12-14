package reader_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

type askTransport func(*http.Request) (*http.Response, error)

func (f askTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	return f(req)
}

// Exercise the real Savant stream decoder, including an untrusted draft split
// across two events. No fixture can fall through to a network transport.
func response(text string) (*http.Response, error) {
	a, b := text[:1], text[1:]
	raw := fmt.Sprintf(`data: {"type":"response.created","response":{"id":"local","status":"in_progress"}}

data: {"type":"response.output_text.delta","delta":%q}

data: {"type":"response.output_text.delta","delta":%q}

data: {"type":"response.completed","response":{"id":"local","status":"completed","usage":{"input_tokens":120,"input_tokens_details":{"cached_tokens":10},"output_tokens":30,"output_tokens_details":{"reasoning_tokens":10},"total_tokens":150},"output":[{"type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":%q}]}]}}

`, a, b, text)
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(raw))}, nil
}

func setupAsk(t *testing.T, db *store.Store, transport askTransport) (*reader.Reader, *analysis.Admission, *reader.Questions) {
	t.Helper()
	r := reader.New(db)
	rates, err := store.NewRates(savant.Model, 10, 1, 20)
	check(t, err)
	a, err := analysis.NewAdmission(db, analysis.AdmissionConfig{Provider: savant.Config{APIKey: "offline", Transport: transport}, Rates: rates, Slots: 2, PerMinute: 60000})
	check(t, err)
	return r, a, reader.NewQuestions(r, a)
}

func bell(t *testing.T, db *store.Store, r *reader.Reader) store.QuestionInput {
	t.Helper()
	ctx := t.Context()
	src, err := os.ReadFile("../../testdata/stories/the-bell-book.txt")
	check(t, err)
	w, err := db.CreatePublicEdition(ctx, "publisher", "Late Lúcia Vale", src)
	check(t, err)
	_, err = db.IndexWork(ctx, "publisher", w.ID)
	check(t, err)
	session, err := db.CreateSession(ctx, owner, w.ID)
	check(t, err)
	check(t, db.AppendMessage(ctx, owner, session, store.Message{Role: "assistant", Body: "Lúcia Vale"}))
	scope, err := r.SetLimit(ctx, owner, session, 1, 2)
	check(t, err)
	check(t, db.AppendScopedMessage(ctx, scope, store.Message{Role: "user", Body: "prior question"}))
	start := strings.Index(string(src), "Has Teo")
	return store.QuestionInput{SessionID: session, WorkID: w.ID, ScopeRevision: scope.Revision, Chapter: 2, Question: "Where is Teo?", Selection: &ingest.Range{Start: start, End: start + 7}}
}

const goodAnswer = `{"claims":[{"answer":"Teo is still in Reykjavík","source":{"quote":"“Teo is still in Reykjavík,” Mina said."}},{"answer":"invented","source":{"quote":"invented"}}]}`

func TestAskWhileAtlasBlocked(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db := library(t, t.TempDir())
	blocked := make(chan struct{})
	var calls atomic.Int32
	r, a, q := setupAsk(t, db, func(req *http.Request) (*http.Response, error) {
		data, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		if savant.IsExtraction(data) {
			close(blocked)
			<-req.Context().Done()
			return nil, req.Context().Err()
		}
		calls.Add(1)
		var envelope struct{ Input string }
		var input struct{ Task, Source string }
		var task struct {
			Selection, Question string
			Chapter             int
		}
		if json.Unmarshal(data, &envelope) != nil || json.Unmarshal([]byte(envelope.Input), &input) != nil || json.Unmarshal([]byte(input.Task), &task) != nil || task.Selection != "Has Teo" || task.Question != "Where is Teo?" || task.Chapter != 2 || !strings.Contains(input.Task, "prior question") || !strings.Contains(input.Source, "Reykjavík") || strings.Contains(string(data), "Lúcia") || strings.Contains(string(data), owner) {
			t.Error("incorrectly scoped request")
		}
		return response(goodAnswer)
	})
	in := bell(t, db, r)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := a.Do(ctx, store.Billing{Reader: owner, Work: in.WorkID, Ref: "atlas"}, analysis.Extraction, savant.Request{Instructions: "Extract", Edition: "edition", Source: "story", Task: "task", CacheKey: "cache", MaxOutputTokens: 100, Schema: &savant.Schema{Name: "item", Definition: []byte(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"],"additionalProperties":false}`)}}, nil)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("atlas: %v", err)
		}
	}()
	defer func() { cancel(); <-done }()
	select {
	case <-blocked:
	case <-ctx.Done():
		t.Fatal("atlas failed to start")
	}
	record, created, err := q.Create(ctx, owner, "key", in)
	check(t, err)
	if !created {
		t.Fatal("not created")
	}
	rev := record.Revision
	var text string
	var kinds []string
	check(t, q.Run(ctx, owner, record.ID, func(d store.QuestionDelta) {
		rev++
		snap, err := q.Get(ctx, owner, record.ID)
		check(t, err)
		text += d.Text
		if d.Revision != rev || snap.Revision != rev || snap.Answer != text {
			t.Fatal("published before commit")
		}
		kinds = append(kinds, d.Kind)
	}))
	select {
	case <-done:
		t.Fatal("answer waited on atlas")
	default:
	}
	snap, created, err := q.Create(ctx, owner, "key", in)
	check(t, err)
	if created || snap.ID != record.ID || snap.State != "complete" || snap.Answer != "Teo is still in Reykjavík" || strings.Join(kinds, ",") != "running,citations,text,citations,complete" || len(snap.Citations) != 2 || len(snap.Suggestions) == 0 {
		t.Fatalf("%+v %v", snap, kinds)
	}
	p := snap.Citations[0].Passage
	if p == nil || p.Chapter != 2 || snap.Citations[1].Status != evidence.Rejected || snap.Citations[1].Passage != nil {
		t.Fatal(snap.Citations)
	}
	actual, err := open(t, r, in.SessionID).Excerpt(p.Original)
	check(t, err)
	if actual != p.Highlight || !strings.Contains(actual, text) {
		t.Fatal(actual)
	}
	session, err := db.Session(ctx, owner, in.SessionID)
	check(t, err)
	if len(session.Messages) != 3 || session.Messages[1].Body != in.Question || session.Messages[2].Body != text {
		t.Fatal(session.Messages)
	}
	if _, err := q.Get(ctx, "other", record.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
}

// The ask request carries reasoning headroom (16384, the recap stage
// cap): at 4096 a live whole-prefix read could spend the entire
// budget reasoning and truncate before emitting claim JSON (T8.7 F3).
func TestAskRequestOutputCap(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	var gotCap int
	r, _, q := setupAsk(t, db, func(req *http.Request) (*http.Response, error) {
		data, err := io.ReadAll(req.Body)
		check(t, err)
		var envelope struct {
			MaxOutputTokens int `json:"max_output_tokens"`
		}
		check(t, json.Unmarshal(data, &envelope))
		gotCap = envelope.MaxOutputTokens
		return response(goodAnswer)
	})
	in := bell(t, db, r)
	record, _, err := q.Create(ctx, owner, "capkey", in)
	check(t, err)
	check(t, q.Run(ctx, owner, record.ID, nil))
	if gotCap != 16384 {
		t.Fatalf("ask max_output_tokens = %d, want 16384", gotCap)
	}
	snap, err := q.Get(ctx, owner, record.ID)
	check(t, err)
	if snap.State != "complete" {
		t.Fatalf("state = %q", snap.State)
	}
}

func TestQuestionConflictAndRecovery(t *testing.T) {
	root := t.TempDir()
	var in store.QuestionInput
	var ref string
	var calls atomic.Int32
	fake := func(*http.Request) (*http.Response, error) { calls.Add(1); return response(goodAnswer) }
	t.Run("race", func(t *testing.T) {
		db := library(t, root)
		r, _, q := setupAsk(t, db, fake)
		in = bell(t, db, r)
		var wg sync.WaitGroup
		var createdCount, completed atomic.Int32
		for range 8 {
			wg.Go(func() {
				record, created, err := q.Create(t.Context(), owner, "retry", in)
				if err != nil {
					t.Error(err)
					return
				}
				if created {
					createdCount.Add(1)
					ref = record.ID
				}
				if err := q.Run(t.Context(), owner, record.ID, nil); err == nil {
					completed.Add(1)
				} else if !errors.Is(err, store.ErrQuestionConflict) {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if createdCount.Load() != 1 || completed.Load() != 1 || calls.Load() != 1 {
			t.Fatal("duplicate dispatch")
		}
	})
	db := library(t, root)
	_, _, q := setupAsk(t, db, fake)
	snap, created, err := q.Create(t.Context(), owner, "retry", in)
	check(t, err)
	if created || snap.ID != ref || snap.State != "complete" {
		t.Fatal(snap)
	}
	in.Question = "different"
	if _, _, err := q.Create(t.Context(), owner, "retry", in); !errors.Is(err, store.ErrQuestionConflict) {
		t.Fatal(err)
	}
	if err := q.Run(t.Context(), owner, ref, nil); !errors.Is(err, store.ErrQuestionConflict) {
		t.Fatal(err)
	}
	charge, err := db.Charge(t.Context(), ref)
	check(t, err)
	if charge.Actual == nil || *charge.Actual != 1710 || calls.Load() != 1 {
		t.Fatalf("%+v", charge)
	}
}

func TestHiddenReveal(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	r, _, q := setupAsk(t, db, func(*http.Request) (*http.Response, error) {
		return response(`{"claims":[{"answer":"Lúcia Vale","source":{"quote":"My name is Lúcia Vale."}},{"answer":"Lúcia Vale","source":{"quote":"A woman in a green coat set down a brass token."}},{"answer":"Teo","source":{"quote":"Teo","chapter":4}}]}`)
	})
	in := bell(t, db, r)
	in.Question = "Who is Wren really?"
	bad := in
	bad.Selection = &ingest.Range{Start: 1000, End: 1010}
	if _, _, err := q.Create(ctx, owner, "bad", bad); !errors.Is(err, store.ErrInvalid) {
		t.Fatal(err)
	}
	record, _, err := q.Create(ctx, owner, "key", in)
	check(t, err)
	check(t, q.Run(ctx, owner, record.ID, func(d store.QuestionDelta) {
		data, _ := json.Marshal(d)
		if strings.Contains(string(data), "Lúcia") {
			t.Fatal("leaked spoiler in draft")
		}
	}))
	snap, err := q.Get(ctx, owner, record.ID)
	check(t, err)
	if snap.Answer != reader.Insufficient || len(snap.Citations) != 3 || snap.State != "complete" {
		t.Fatal(snap)
	}
	for _, c := range snap.Citations {
		if c.Passage != nil || c.Status != evidence.Rejected {
			t.Fatal(c)
		}
	}
	next, err := r.SetLimit(ctx, owner, in.SessionID, in.ScopeRevision, 1)
	check(t, err)
	_, err = r.SetLimit(ctx, owner, in.SessionID, next.Revision, 2)
	check(t, err)
	if _, err := q.Get(ctx, owner, record.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestQuestionInvalidatedInFlight(t *testing.T) {
	db := library(t, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	r, _, q := setupAsk(t, db, func(req *http.Request) (*http.Response, error) {
		close(started)
		<-req.Context().Done()
		return response(goodAnswer)
	})
	in := bell(t, db, r)
	record, _, err := q.Create(ctx, owner, "changing", in)
	check(t, err)
	done := make(chan error, 1)
	go func() {
		done <- q.Run(ctx, owner, record.ID, func(d store.QuestionDelta) {
			if d.Kind != "running" {
				t.Errorf("stale delta: %v", d)
			}
		})
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("question did not start")
	}
	_, err = r.SetLimit(ctx, owner, in.SessionID, in.ScopeRevision, 1)
	check(t, err)
	if err := <-done; err == nil {
		t.Fatal("stale generation completed")
	}
	if _, err := q.Get(ctx, owner, record.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	session, err := db.Session(ctx, owner, in.SessionID)
	check(t, err)
	if len(session.Messages) != 0 {
		t.Fatal("stale conversation")
	}
}

func TestMalformedQuestionOutputFailsClosed(t *testing.T) {
	for _, output := range []string{"Unsupported draft", `{}`, `{"claims":null}`, `{"claims":[null]}`, `{"claims":[{}]}`} {
		t.Run(output, func(t *testing.T) {

			db := library(t, t.TempDir())
			ctx := t.Context()
			r, _, q := setupAsk(t, db, func(*http.Request) (*http.Response, error) { return response(output) })
			in := bell(t, db, r)
			record, _, err := q.Create(ctx, owner, "malformed", in)
			check(t, err)
			if err := q.Run(ctx, owner, record.ID, nil); !errors.Is(err, savant.ErrOutput) {
				t.Fatal(err)
			}
			snap, err := q.Get(ctx, owner, record.ID)
			check(t, err)
			if snap.State != "failed" || snap.Answer != "" || snap.Revision != 3 {
				t.Fatal(snap)
			}
			charge, err := db.Charge(ctx, record.ID)
			check(t, err)
			if charge.Actual == nil {
				t.Fatal("missing confirmed charge")
			}
			if err := q.Run(ctx, owner, record.ID, nil); !errors.Is(err, store.ErrQuestionConflict) {
				t.Fatal(err)
			}
			session, err := db.Session(ctx, owner, in.SessionID)
			check(t, err)
			if len(session.Messages) != 1 || session.Messages[0].Body != "prior question" {
				t.Fatal("failed response changed history", session.Messages)
			}
		})
	}
}

func TestEmptyClaimsAreExplicitlyUnsupported(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	r, _, q := setupAsk(t, db, func(*http.Request) (*http.Response, error) { return response(`{"claims":[]}`) })
	in := bell(t, db, r)
	record, _, err := q.Create(ctx, owner, "empty", in)
	check(t, err)
	check(t, q.Run(ctx, owner, record.ID, nil))
	snap, err := q.Get(ctx, owner, record.ID)
	check(t, err)
	if snap.State != "complete" || snap.Answer != reader.Insufficient {
		t.Fatal(snap)
	}
}

func TestClaimsIncludePreamblesAndLaterWholeWords(t *testing.T) {
	ctx := t.Context()
	db := library(t, t.TempDir())
	r, _, q := setupAsk(t, db, func(*http.Request) (*http.Response, error) {
		return response(`{"claims":[{"answer":"he","source":{"quote":"When he arrived."}},{"answer":"Repeated","source":{"quote":"Repeated."}},{"answer":"Mina","source":{"quote":"Mina was here."}}]}`)
	})
	const source = "Prologue\nWhen he arrived. Repeated.\nChapter I\nRepeated.\nVolume II\nMina was here.\nChapter II\nHere.\nChapter III\nWhen he arrived."
	w, err := db.CreateWork(ctx, owner, "Book", []byte(source))
	check(t, err)
	_, err = db.IndexWork(ctx, owner, w.ID)
	check(t, err)
	session, err := db.CreateSession(ctx, owner, w.ID)
	check(t, err)
	scope, err := r.SetLimit(ctx, owner, session, 1, 2)
	check(t, err)
	record, _, err := q.Create(ctx, owner, "preamble", store.QuestionInput{WorkID: w.ID, SessionID: session, ScopeRevision: scope.Revision, Question: "Who arrived?"})
	check(t, err)
	check(t, q.Run(ctx, owner, record.ID, nil))
	snap, err := q.Get(ctx, owner, record.ID)
	check(t, err)
	if snap.Answer != "he\n\nMina" || len(snap.Citations) != 3 || snap.Citations[1].Status != evidence.Ambiguous {
		t.Fatal(snap)
	}
	for i, quote := range map[int]string{0: "When he arrived.", 2: "Mina was here."} {
		p := snap.Citations[i].Passage
		if p == nil || p.Chapter != i/2+1 || p.Original.Start != strings.Index(source, quote) || p.Highlight != quote {
			t.Fatal(p)
		}
	}
}

// Real editions wrap their lines and use curly marks; the model's copy does
// neither. Such an answer is the book's wording. A changed word is not, nor is
// part of a word.
func TestAnswersAcrossLineBreaks(t *testing.T) {
	const source = "Chapter I\nAll the time the roses in her cheeks are fading, and\nshe gets weaker day by day. “‘Rache,’ is the German for\n‘revenge,’” said Holmes."
	for _, tc := range []struct{ answer, quote, want string }{
		{"the roses in her cheeks are fading, and she gets weaker", "All the time the roses in her cheeks are fading, and she gets weaker day by day.", "the roses in her cheeks are fading, and she gets weaker"},
		{"'Rache,' is the German for 'revenge,'", "'Rache,' is the German for 'revenge,'", "‘Rache,’ is the German for ‘revenge,’"},
		{"the roses in his cheeks are fading", "All the time the roses in her cheeks are fading, and she gets weaker day by day.", reader.Insufficient},
		{"fading, and she get", "All the time the roses in her cheeks are fading, and she gets weaker day by day.", reader.Insufficient},
	} {
		ctx := t.Context()
		db := library(t, t.TempDir())
		_, _, q := setupAsk(t, db, func(*http.Request) (*http.Response, error) {
			return response(fmt.Sprintf(`{"claims":[{"answer":%q,"source":{"quote":%q}}]}`, tc.answer, tc.quote))
		})
		w, err := db.CreateWork(ctx, owner, "Book", []byte(source))
		check(t, err)
		_, err = db.IndexWork(ctx, owner, w.ID)
		check(t, err)
		session, err := db.CreateSession(ctx, owner, w.ID)
		check(t, err)
		scope, err := db.Scope(ctx, owner, session)
		check(t, err)
		record, _, err := q.Create(ctx, owner, "wrapped", store.QuestionInput{WorkID: w.ID, SessionID: session, ScopeRevision: scope.Revision, Question: "What happens?"})
		check(t, err)
		check(t, q.Run(ctx, owner, record.ID, nil))
		snap, err := q.Get(ctx, owner, record.ID)
		check(t, err)
		if snap.Answer != tc.want {
			t.Errorf("%q: answer %q, want %q", tc.answer, snap.Answer, tc.want)
		}
	}
}
