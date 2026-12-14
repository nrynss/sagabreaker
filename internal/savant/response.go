package savant

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"strings"
)

// CachedInput is part of Input. Reasoning is part of Output.
type Usage struct {
	Input, CachedInput, Output, Reasoning, Total int64
}

// Result retains diagnostics even on failure. Raw is the bounded private
// response envelope for protected storage. Text is set only after validation.
type Result struct {
	RequestID, ResponseID, Status, IncompleteReason, ProviderCode string
	HTTPStatus, Attempts                                          int
	Usage                                                         *Usage
	Text                                                          string
	Raw                                                           []byte `json:"-"`
}

type providerError struct {
	Code string `json:"code"`
}
type response struct {
	ID         string         `json:"id"`
	Model      string         `json:"model"`
	Status     string         `json:"status"`
	Error      *providerError `json:"error"`
	Incomplete *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Usage *struct {
		Input        *int64 `json:"input_tokens"`
		Output       *int64 `json:"output_tokens"`
		Total        *int64 `json:"total_tokens"`
		InputDetails struct {
			Cached *int64 `json:"cached_tokens"`
		} `json:"input_tokens_details"`
		OutputDetails struct {
			Reasoning *int64 `json:"reasoning_tokens"`
		} `json:"output_tokens_details"`
	} `json:"usage"`
	Output []struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Phase   string `json:"phase"`
		Status  string `json:"status"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"output"`
}

func (r response) usage() *Usage {
	u := r.Usage
	if u == nil || u.Input == nil || u.Output == nil || u.Total == nil || u.InputDetails.Cached == nil || u.OutputDetails.Reasoning == nil {
		return nil
	}
	x := &Usage{Input: *u.Input, Output: *u.Output, Total: *u.Total, CachedInput: *u.InputDetails.Cached, Reasoning: *u.OutputDetails.Reasoning}
	if x.Input < 0 || x.Output < 0 || x.CachedInput < 0 || x.CachedInput > x.Input || x.Reasoning < 0 || x.Reasoning > x.Output ||
		x.Total < 0 || x.Total > ContextTokens || x.Input+x.Output != x.Total {
		return nil
	}
	return x
}

// finish settles a terminal event. The completed answer must equal the
// streamed deltas. The one exception is an extraction that received no delta
// at all: the provider may then carry the whole answer in the completed event,
// and it has to pass every other check, the strict schema included. A single
// delta, even an empty one, restores the exact match.
func (p prepared) finish(out *Result, raw []byte, event, streamed string, deltas int) error {
	out.Raw = raw
	var r response
	if json.Unmarshal(raw, &r) != nil || r.ID == "" || len(r.ID) > 256 || r.Model != "" && r.Model != Model ||
		(out.ResponseID != "" && r.ID != out.ResponseID) || event != "response."+r.Status {
		return ErrMalformed
	}
	out.ResponseID, out.Status, out.Usage = r.ID, r.Status, r.usage()
	if r.Error != nil {
		out.ProviderCode = r.Error.Code
	}
	if r.Incomplete != nil {
		out.IncompleteReason = r.Incomplete.Reason
	}
	switch r.Status {
	case "incomplete":
		return ErrIncomplete
	case "failed":
		return ErrFailed
	case "completed":
		if r.Error != nil || r.Incomplete != nil || out.Usage == nil || out.Usage.Output > int64(p.budget.OutputLimit) {
			return ErrMalformed
		}
	default:
		return ErrMalformed
	}
	var answer strings.Builder
	for _, item := range r.Output {
		if item.Type == "reasoning" {
			continue
		}
		if item.Type != "message" || item.Role != "assistant" || item.Status != "completed" || item.Phase != "" && item.Phase != "final_answer" {
			return ErrMalformed
		}
		for _, part := range item.Content {
			if part.Type == "refusal" {
				return ErrFailed
			}
			if part.Type != "output_text" {
				return ErrMalformed
			}
			answer.WriteString(part.Text)
		}
	}
	text := answer.String()
	if strings.TrimSpace(text) == "" || text != streamed && (p.schema == nil || deltas > 0) {
		return ErrMalformed
	}
	if p.schema != nil {
		if err := p.validate(text); err != nil {
			return err
		}
	}
	out.Text = text
	return nil
}

// SavedText returns the answer of a completed extraction from its saved
// Result.Raw, after the same envelope, usage and schema checks as a live
// call. It sends nothing.
func SavedText(raw []byte, s *Schema) (string, error) {
	if s == nil {
		return "", ErrInvalid
	}
	schema, err := compile(s)
	if err != nil {
		return "", err
	}
	var out Result
	p := prepared{schema: schema, budget: Budget{OutputLimit: ContextTokens}}
	if err := p.finish(&out, raw, "response.completed", "", 0); err != nil {
		return "", err
	}
	return out.Text, nil
}

type frame struct {
	Type     string         `json:"type"`
	Sequence jsontext.Value `json:"sequence_number"`
	Delta    jsontext.Value `json:"delta"`
	Response jsontext.Value `json:"response"`
}

var errNoTerminal = errors.New("stream closed without a terminal event")

// readError marks a broken stream, as opposed to a malformed one. The client
// turns it into a TransportError and drops the underlying text.
type readError struct{ err error }

func (e *readError) Error() string { return "savant: stream read failed" }

// Allow LF, CRLF, comments and multi-line data. EOF alone never commits an
// event. The outer reader limits aggregate bytes including ignored events.
func readEvent(br *bufio.Reader) (frame, error) {
	var name string
	var data strings.Builder
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				err = errNoTerminal
			}
			return frame{}, &readError{err}
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == "" {
			if data.Len() == 0 {
				name = ""
				continue
			}
			var f frame
			if json.Unmarshal([]byte(data.String()), &f) != nil || f.Type == "" || name != "" && name != f.Type {
				return frame{}, ErrMalformed
			}
			return f, nil
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			name = value
		case "data":
			data.WriteString(value)
			data.WriteByte('\n')
		}
	}
}

// stream accumulates the answer until its terminal event. With a nil emit
// the draft never leaves this function. Such a call also keeps reading after
// cancellation for as long as the transport delivers data, because a terminal
// event already received still settles the charge.
func (p prepared) stream(ctx context.Context, out *Result, r io.Reader, emit func(string) error) error {
	br := bufio.NewReader(r)
	var answer strings.Builder
	deltas, last := 0, -1
	for {
		if err := ctx.Err(); err != nil && emit != nil {
			return err
		}
		f, err := readEvent(br)
		if err != nil {
			return err
		}
		// Future event types are opaque. They neither emit text nor advance
		// the sequence we validate for supported events.
		switch f.Type {
		case "response.created", "response.output_text.delta", "response.incomplete", "response.completed", "response.failed", "error":
		default:
			continue
		}
		if f.Sequence != nil {
			var seq int
			if f.Sequence.Kind() != '0' || json.Unmarshal(f.Sequence, &seq) != nil || seq <= last {
				return ErrMalformed
			}
			last = seq
		}
		switch f.Type {
		case "response.created":
			var created response
			if out.ResponseID != "" || json.Unmarshal(f.Response, &created) != nil || created.ID == "" || len(created.ID) > 256 || created.Status != "in_progress" {
				return ErrMalformed
			}
			out.ResponseID, out.Status = created.ID, created.Status
		case "response.output_text.delta":
			var delta string
			if out.ResponseID == "" || f.Delta.Kind() != '"' || json.Unmarshal(f.Delta, &delta) != nil {
				return ErrMalformed
			}
			answer.WriteString(delta)
			deltas++
			if emit == nil {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := emit(delta); err != nil {
				return err
			}
		case "response.incomplete", "response.completed", "response.failed":
			if out.ResponseID == "" {
				return ErrMalformed
			}
			return p.finish(out, f.Response, f.Type, answer.String(), deltas)
		case "error":
			return ErrFailed
		}
	}
}
