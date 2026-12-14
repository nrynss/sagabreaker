package reader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"sync"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
	"github.com/nrynss/sagabreaker/prompts"
)

// Part is one piece of the permitted text. Chapter numbers are those of the
// whole book.
type Part struct {
	analysis.Span
	Source string
}

// Parts cuts the permitted text at chapter or volume boundaries. The view is
// already trimmed to the reading limit, so no part can reach past it.
func (v *View) Parts(policy analysis.SplitPolicy) ([]Part, error) {
	chapters, err := v.ReadingChapters()
	if err != nil {
		return nil, err
	}
	tokens := make([]int, len(chapters))
	for i, c := range chapters {
		latin, other := savant.ScriptBytes(v.source[c.Start-v.start : c.End-v.start])
		tokens[i] = savant.EstimateTokens(latin, other)
	}
	plan, err := policy.Plan(chapters, tokens)
	if err != nil {
		return nil, err
	}
	parts := make([]Part, len(plan))
	for i, span := range plan {
		from, to := chapters[span.From-1], chapters[span.To-1]
		parts[i] = Part{Span: span, Source: v.source[from.Start-v.start : to.End-v.start]}
	}
	return parts, nil
}

// maxAnswers is the most claims an answer shows, split or not.
const maxAnswers = 3

type found struct {
	answer string
	result evidence.Result
}

// partAnswer is the checked outcome of one part.
type partAnswer struct {
	found []found
	err   error
}

// runSplit reads the parts side by side, checks every quote against its own
// part, and lets one final call choose among the checked passages. A part that
// fails is named in the result; the others still count.
func (q *Questions) runSplit(ctx context.Context, v *View, record store.Question, whole savant.Request, publish func(store.QuestionDelta) error) ([]string, []evidence.Result, []byte, error) {
	parts, err := v.Parts(q.admission.Split())
	if err != nil {
		return nil, nil, nil, err
	}
	if err := publish(store.QuestionDelta{Kind: "reading", Reading: &store.Reading{Parts: len(parts)}}); err != nil {
		return nil, nil, nil, err
	}
	doc, err := v.document()
	if err != nil {
		return nil, nil, nil, err
	}

	requests := make([]savant.Request, len(parts))
	keys := make([]string, len(parts))
	saved := make([]*reply, len(parts))
	var bounds []savant.Budget
	var waiting []int
	for i, p := range parts {
		req := whole
		req.Instructions = prompts.AskPart
		req.Source = p.Source
		req.Task = fmt.Sprintf("Part %d of %d: chapters %d to %d.\n%s", i+1, len(parts), p.From, p.To, whole.Task)
		sum := sha256.Sum256([]byte(req.Instructions + "\x00" + req.Edition + "\x00" + req.Task + "\x00" + req.Source))
		keys[i] = hex.EncodeToString(sum[:])
		// Each part is its own cached prefix.
		req.CacheKey = keys[i]
		requests[i] = req
		text, err := q.reader.db.QuestionPart(ctx, v.scope, keys[i])
		if err == nil {
			if r, err := parseClaims(text); err == nil {
				saved[i] = &r
				continue
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, nil, nil, err
		}
		bound, err := savant.Estimate(req)
		if err != nil {
			return nil, nil, nil, err
		}
		waiting = append(waiting, i)
		bounds = append(bounds, bound)
	}
	billing := func(suffix, hold string) store.Billing {
		return store.Billing{Ref: record.ID + suffix, Reader: v.scope.Owner, Work: v.scope.WorkID, Hold: hold}
	}
	holds, err := q.admission.Hold(ctx, billing("", ""), append(bounds, analysis.FinalBudget(whole.MaxOutputTokens)))
	if err != nil {
		return nil, nil, nil, err
	}
	defer q.admission.Release(ctx, holds)

	results := make([]partAnswer, len(parts))
	var wg sync.WaitGroup
	check := func(i int, r reply) {
		section, err := doc.Section(parts[i].From, parts[i].To)
		if err != nil {
			results[i].err = err
			return
		}
		for _, c := range r.Claims {
			if err := v.Check(); err != nil {
				results[i].err = err
				return
			}
			// The section counts its chapters from 1. A hint outside the part
			// is dropped: the quote still has to be found in this part alone.
			if c.Source.Chapter < parts[i].From || c.Source.Chapter > parts[i].To {
				c.Source.Chapter = 0
			} else {
				c.Source.Chapter -= parts[i].From - 1
			}
			answer, result, err := verifyClaim(section, len(section.Chapters), c)
			if err != nil {
				results[i].err = err
				return
			}
			if answer == "" {
				continue
			}
			result.Passage.Chapter += parts[i].From - 1
			results[i].found = append(results[i].found, found{answer, result})
		}
	}
	for at, i := range waiting {
		wg.Go(func() {
			got, err := q.admission.Do(ctx, billing(fmt.Sprintf(":part%d", i+1), holds[at]), analysis.Question, requests[i], func(string) error { return nil })
			if err != nil {
				results[i].err = err
				return
			}
			r, err := parseClaims(got.Text)
			if err != nil {
				results[i].err = err
				return
			}
			// Losing the saved copy only costs a later retry, not this answer.
			_ = q.reader.db.SaveQuestionPart(ctx, v.scope, keys[i], got.Text)
			check(i, r)
		})
	}
	for i, r := range saved {
		if r != nil {
			check(i, *r)
		}
	}
	wg.Wait()
	if err := v.Check(); err != nil {
		return nil, nil, nil, err
	}

	type passage struct {
		Key     string `json:"key"`
		Chapter int    `json:"chapter"`
		Answer  string `json:"answer"`
		Quote   string `json:"quote"`
	}
	var failed []error
	var missing []store.ChapterSpan
	list := []passage{}
	byKey := make(map[string]found)
	for i, r := range results {
		if r.err != nil {
			failed = append(failed, r.err)
			missing = append(missing, store.ChapterSpan{From: parts[i].From, To: parts[i].To})
			continue
		}
		for n, f := range r.found {
			key := fmt.Sprintf("p%da%d", i+1, n+1)
			byKey[key] = f
			list = append(list, passage{key, f.result.Passage.Chapter, f.answer, f.result.Passage.Highlight})
		}
	}
	if len(failed) > 0 {
		// The first value may still be on its way to readers, so it stays as it is.
		if err := publish(store.QuestionDelta{Kind: "reading", Reading: &store.Reading{Parts: len(parts), Missing: missing}}); err != nil {
			return nil, nil, nil, err
		}
	}
	if len(failed) == len(parts) {
		return nil, nil, nil, errors.Join(failed...)
	}
	if len(list) == 0 {
		return nil, nil, nil, nil
	}

	source, err := json.Marshal(list)
	if err != nil {
		return nil, nil, nil, err
	}
	final := whole
	final.Instructions = prompts.AskCombine
	final.Source = string(source)
	sum := sha256.Sum256(append([]byte("combine\x00"+v.scope.CacheKey()), source...))
	final.CacheKey = hex.EncodeToString(sum[:])
	got, err := q.admission.Do(ctx, billing(":final", holds[len(holds)-1]), analysis.Question, final, func(string) error { return nil })
	if err != nil {
		return nil, nil, got.Raw, err
	}
	var chosen struct {
		Use []string `json:"use"`
	}
	if len(got.Text) > 4096 || jsonv2.Unmarshal([]byte(got.Text), &chosen, jsonv2.RejectUnknownMembers(true)) != nil || chosen.Use == nil || len(chosen.Use) > maxAnswers {
		return nil, nil, got.Raw, savant.ErrOutput
	}
	var answers []string
	var citations []evidence.Result
	for _, key := range chosen.Use {
		f, ok := byKey[key]
		if !ok {
			return nil, nil, got.Raw, savant.ErrOutput
		}
		delete(byKey, key)
		answers = append(answers, f.answer)
		citations = append(citations, f.result)
	}
	return answers, citations, got.Raw, nil
}
