package reader

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
	"github.com/nrynss/sagabreaker/prompts"
)

const Insufficient = "I couldn’t find enough evidence in the visible text to answer that."

type Questions struct {
	reader    *Reader
	admission *analysis.Admission
}

func NewQuestions(r *Reader, a *analysis.Admission) *Questions {
	return &Questions{reader: r, admission: a}
}

func (q *Questions) Create(ctx context.Context, owner, key string, in store.QuestionInput) (store.Question, bool, error) {
	v, err := q.reader.Open(ctx, owner, in.SessionID)
	if err != nil {
		return store.Question{}, false, err
	}
	defer v.Close()
	if _, err := selection(v, in); err != nil {
		return store.Question{}, false, err
	}
	return q.reader.db.CreateQuestion(v.Context(), owner, key, in)
}

func selection(v *View, in store.QuestionInput) (string, error) {
	if v.scope.WorkID != in.WorkID {
		return "", store.ErrNotFound
	}
	if v.scope.Revision != in.ScopeRevision {
		return "", store.ErrStaleScope
	}
	if in.Chapter < 0 || in.Chapter > v.Through() {
		return "", store.ErrInvalid
	}
	if in.Selection == nil {
		return "", nil
	}
	text, err := v.Excerpt(*in.Selection)
	if err != nil || len(text) > 8192 {
		return "", store.ErrInvalid
	}
	return text, nil
}

func (q *Questions) Get(ctx context.Context, owner, ref string) (store.Question, error) {
	return q.reader.db.Question(ctx, owner, ref)
}

func askRequest(v *View, in store.QuestionInput) (savant.Request, error) {
	selected, err := selection(v, in)
	if err != nil {
		return savant.Request{}, err
	}
	p, err := v.Prompt(nil)
	if err != nil {
		return savant.Request{}, err
	}
	task, err := askTask(p.History, in, selected)
	if err != nil {
		return savant.Request{}, err
	}
	// 16384 (the recap stage cap): live reasoning on a whole-prefix
	// read can consume the entire 4096 budget before any JSON is
	// emitted, truncating the reply (max_output_tokens). The claim
	// JSON itself stays small; the headroom is for reasoning.
	return savant.Request{Instructions: prompts.Ask, Edition: v.scope.EditionHash, Source: p.Source, Task: task, CacheKey: v.scope.CacheKey(), MaxOutputTokens: 16384}, nil
}

// askTask keeps recent complete exchanges after the stable edition and source
// prefix.
func askTask(history []store.Message, in store.QuestionInput, selected string) (string, error) {
	task, err := json.Marshal(struct {
		History             []store.Message
		Chapter             int
		Selection, Question string
	}{history[max(0, len(history)-16):], in.Chapter, selected, in.Question})
	return string(task), err
}

// splitTask is the task for a text read in parts. An earlier exchange with the
// same question is left out: asking again after a part failed must produce the
// same requests, so that the finished parts are found and not paid for twice.
func splitTask(v *View, in store.QuestionInput) (string, error) {
	selected, err := selection(v, in)
	if err != nil {
		return "", err
	}
	p, err := v.Prompt(nil)
	if err != nil {
		return "", err
	}
	history := p.History
	for n := len(history); n >= 2 && history[n-2].Role == "user" && history[n-2].Body == in.Question && history[n-1].Role == "assistant"; n = len(history) {
		history = history[:n-2]
	}
	if len(history) == 0 {
		history = nil // Encodes like a first question, where there is none yet.
	}
	return askTask(history, in, selected)
}

// Run claims exactly one queued question. Use a service-owned context so a
// disconnected HTTP reader cannot abort the generation. Do not retry a running
// question after a restart until its charge has been reconciled.
func (q *Questions) Run(ctx context.Context, owner, ref string, notify func(store.QuestionDelta)) (runErr error) {
	record, err := q.Get(ctx, owner, ref)
	if err != nil {
		return err
	}
	if record.State != "queued" {
		return store.ErrQuestionConflict
	}
	var raw []byte
	advance := func(ctx context.Context, d store.QuestionDelta) error {
		d.Revision = record.Revision + 1
		if err := q.reader.db.AdvanceQuestion(ctx, owner, ref, d, raw); err != nil {
			return err
		}
		raw = nil
		record.Revision = d.Revision
		if notify != nil {
			notify(d)
		}
		return nil
	}
	if err := advance(ctx, store.QuestionDelta{Kind: "running"}); err != nil {
		return err
	}
	defer func() {
		if runErr != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			delta := store.QuestionDelta{Kind: "failed"}
			if savant.ReaderMessage(runErr) != "" {
				delta.Reason = "too_long"
			}
			if err := advance(cleanup, delta); err != nil {
				runErr = errors.Join(runErr, err)
			}
		}
	}()
	v, err := q.reader.Open(ctx, owner, record.Input.SessionID)
	if err != nil {
		return err
	}
	defer v.Close()
	req, err := askRequest(v, record.Input)
	if err != nil {
		return err
	}
	publish := func(d store.QuestionDelta) error { return advance(v.Context(), d) }
	fits, err := q.admission.Split().Fits(req)
	if err != nil {
		return err
	}
	if !fits {
		req.Task, err = splitTask(v, record.Input)
		if err != nil {
			return err
		}
		answers, citations, reply, err := q.runSplit(v.Context(), v, record, req, publish)
		raw = reply
		if err != nil {
			return err
		}
		if err := v.Check(); err != nil {
			return err
		}
		return deliver(publish, answers, citations)
	}
	billing := store.Billing{Ref: ref, Reader: owner, Work: v.scope.WorkID}
	// Provider deltas are untrusted JSON drafts. Only emit answer spans from
	// the validated terminal envelope, after checking the original source.
	result, err := q.admission.Do(v.Context(), billing, analysis.Question, req, func(string) error { return nil })
	raw = result.Raw
	if err != nil {
		return err
	}
	if err := v.Check(); err != nil {
		return err
	}
	reply, err := parseClaims(result.Text)
	if err != nil {
		return err
	}
	var answers []string
	var citations []evidence.Result
	if len(reply.Claims) > 0 {
		pending := make([]evidence.Result, len(reply.Claims))
		for i := range pending {
			pending[i].Status = "pending"
		}
		if err := publish(store.QuestionDelta{Kind: "citations", Citations: pending}); err != nil {
			return err
		}
		answers, citations, err = verifyClaims(v, reply.Claims)
		if err != nil {
			return err
		}
	}
	return deliver(publish, answers, citations)
}

// deliver publishes checked answers in order, then their citations.
func deliver(publish func(store.QuestionDelta) error, answers []string, citations []evidence.Result) error {
	var suggestions []string
	if len(citations) > 0 {
		for i, text := range answers {
			if i > 0 {
				text = "\n\n" + text
			}
			if err := publish(store.QuestionDelta{Kind: "text", Text: text}); err != nil {
				return err
			}
		}
		for _, c := range citations {
			if c.Passage != nil {
				suggestions = append(suggestions, fmt.Sprintf("What else happens in chapter %d?", c.Passage.Chapter))
				break
			}
		}
		if err := publish(store.QuestionDelta{Kind: "citations", Citations: citations}); err != nil {
			return err
		}
	}
	if len(answers) == 0 {
		if err := publish(store.QuestionDelta{Kind: "text", Text: Insufficient}); err != nil {
			return err
		}
		suggestions = []string{"What do we know so far?"}
	}
	return publish(store.QuestionDelta{Kind: "complete", Suggestions: suggestions})
}

type claim struct {
	Answer string             `json:"answer"`
	Source evidence.Candidate `json:"source"`
}

type reply struct {
	Claims []claim `json:"claims"`
}

func parseClaims(text string) (reply, error) {
	var r reply
	if len(text) > 32768 || jsonv2.Unmarshal([]byte(text), &r, jsonv2.RejectUnknownMembers(true)) != nil || r.Claims == nil || len(r.Claims) > maxAnswers {
		return reply{}, savant.ErrOutput
	}
	for _, c := range r.Claims {
		if strings.TrimSpace(c.Answer) == "" || strings.TrimSpace(c.Source.Quote) == "" {
			return reply{}, savant.ErrOutput
		}
	}
	return r, nil
}

// document is the indexed book with exactly the chapters and ranges the reader
// can navigate. This includes preambles, whose text may also duplicate a later
// passage.
func (v *View) document() (*ingest.Document, error) {
	doc, err := v.reader.db.Document(v.ctx, v.scope.Owner, v.scope.WorkID)
	if err != nil {
		return nil, err
	}
	doc.Chapters, err = v.ReadingChapters()
	return doc, err
}

// verifyClaim checks one claim. The answer is empty when the claim fails.
func verifyClaim(doc *ingest.Document, through int, c claim) (string, evidence.Result, error) {
	verified, err := evidence.Resolve(doc, through, c.Source)
	if err != nil || verified.Passage == nil {
		return "", verified, err
	}
	if answer, ok := answerSpan(verified.Passage, c.Answer); ok {
		return answer, verified, nil
	}
	return "", evidence.Result{Status: evidence.Rejected}, nil
}

// This is extractive Q&A. A real quote cannot certify arbitrary prose, so
// even the concise answer must occur inside its verified supporting passage.
// Names remain plain text until a registry can resolve them. Verifying spans
// establishes provenance, not the relevance or interpretation of the passage.
func verifyClaims(v *View, claims []claim) ([]string, []evidence.Result, error) {
	doc, err := v.document()
	if err != nil {
		return nil, nil, err
	}
	var answers []string
	results := make([]evidence.Result, len(claims))
	for i, c := range claims {
		if err := v.Check(); err != nil {
			return nil, nil, err
		}
		answer, verified, err := verifyClaim(doc, v.Through(), c)
		if err != nil {
			return nil, nil, err
		}
		if answer != "" {
			answers = append(answers, answer)
		}
		results[i] = verified
	}
	return answers, results, nil
}

// answerSpan finds the answer inside its verified passage and returns the
// book's own words. It compares the same normalized forms as the quote check:
// source lines are wrapped and use curly marks, and the model's copy does not.
// Line breaks in the result become spaces.
func answerSpan(p *evidence.Passage, s string) (string, bool) {
	if len(strings.TrimSpace(s)) > 2048 {
		return "", false
	}
	answer, err := ingest.Normalize(s)
	if err != nil || answer.Value == "" {
		return "", false
	}
	text, err := ingest.Normalize(p.Highlight)
	if err != nil {
		return "", false
	}
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) }
	for offset := 0; offset < len(text.Value); {
		pos := strings.Index(text.Value[offset:], answer.Value)
		if pos < 0 {
			break
		}
		start := offset + pos
		offset = start + 1 // Keep overlapping matches eligible.
		span, err := text.Original(ingest.Range{Start: start, End: start + len(answer.Value)})
		if err != nil {
			continue
		}
		found := p.Highlight[span.Start:span.End]
		left, right := p.Highlight[:span.Start], p.Highlight[span.End:]
		if left == "" {
			left = p.Before
		}
		if right == "" {
			right = p.After
		}
		before, _ := utf8.DecodeLastRuneInString(left)
		after, _ := utf8.DecodeRuneInString(right)
		first, _ := utf8.DecodeRuneInString(found)
		last, _ := utf8.DecodeLastRuneInString(found)
		if word(before) && word(first) || word(last) && word(after) {
			continue
		}
		return strings.Join(strings.Fields(found), " "), true
	}
	return "", false
}
