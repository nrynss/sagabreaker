// Package savant implements stateless, scoped calls to SubQ's Responses API.
// It does not manage reservations or persist private data.
package savant

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
)

const (
	Model         = "subq-savant-1.4"
	ContextTokens = 4_000_000
	// MaxRequestBytes is a local limit. Savant accepted a 14.6 MB body on
	// 2026-12-14; 24 MB leaves room for JSON escaping of a full window.
	MaxRequestBytes  = 24 << 20
	MaxResponseBytes = 16 << 20
)

var (
	ErrInvalid      = errors.New("savant: invalid request")
	ErrSchema       = errors.New("savant: invalid extraction schema")
	ErrOversize     = errors.New("savant: request exceeds byte or context limit")
	ErrMalformed    = errors.New("savant: invalid provider response")
	ErrIncomplete   = errors.New("savant: incomplete response")
	ErrFailed       = errors.New("savant: provider failure")
	ErrRateLimit    = errors.New("savant: rate limited")
	ErrTransport    = errors.New("savant: unconfirmed transport outcome")
	ErrOutput       = errors.New("savant: output failed schema validation")
	ErrResponseSize = errors.New("savant: response exceeds byte limit")
)

type Schema struct {
	Name       string
	Definition json.RawMessage
}

// Request receives a prefix already trimmed by the reader. Edition contains
// stable edition and volume metadata. Place changing registry/history in Task.
type Request struct {
	Instructions, Edition, Source, Task string
	CacheKey                            string
	MaxOutputTokens                     int
	Schema                              *Schema // nil for questions
	// ReasoningEffort is the provider reasoning effort for this call:
	// ReasoningEffortLow (the default when empty), Medium or High. A
	// stage that needs more deliberation (drawing an illustration)
	// raises it; the answer's reasoning tokens are still part of the
	// output and of the reported usage.
	ReasoningEffort string
	// Timeout ends the call, not the wait for a slot. Zero means CallTimeout.
	Timeout time.Duration
	// IdleTimeout ends the attempt when no connection or stream progress
	// happens for that long. Zero means IdleTimeout.
	IdleTimeout time.Duration
}

// Reasoning effort levels accepted by the provider. Low is the default
// for every request; only a stage with a reason to deliberate more asks
// for Medium or High.
const (
	ReasoningEffortLow    = "low"
	ReasoningEffortMedium = "medium"
	ReasoningEffortHigh   = "high"
)

// ValidReasoningEffort reports whether effort is a provider effort level.
func ValidReasoningEffort(effort string) bool {
	return effort == ReasoningEffortLow || effort == ReasoningEffortMedium || effort == ReasoningEffortHigh
}

// CallTimeout is the outer wall-clock ceiling for one call. Streaming calls
// stay alive on keepalives and fail faster on IdleTimeout if the stream stalls.
const (
	CallTimeout = 60 * time.Minute
	IdleTimeout = 5 * time.Minute
)

type Budget struct {
	RequestBytes int
	// InputUpperBound is a hard upper bound used only to reserve cost: one
	// token per encoded byte plus framing. Never use it to decide fit.
	InputUpperBound int
	// EstimatedInputTokens is the calibrated, deliberately cautious estimate
	// used to decide whether the request fits the window (see tokens.go).
	EstimatedInputTokens int
	OutputLimit          int // reasoning included
}

type prepared struct {
	body   []byte
	budget Budget
	schema *jsonschema.Resolved
}

// Estimate is the same preflight used immediately before dispatch.
func Estimate(req Request) (Budget, error) {
	p, err := prepare(req)
	return p.budget, err
}

func prepare(req Request) (prepared, error) {
	if req.MaxOutputTokens < 16 || req.MaxOutputTokens > ContextTokens {
		return prepared{}, ErrInvalid
	}
	for _, s := range []string{req.Instructions, req.Edition, req.Source, req.Task, req.CacheKey} {
		if len(s) > MaxRequestBytes {
			return prepared{}, ErrOversize
		}
		if !utf8.ValidString(s) || strings.TrimSpace(s) == "" {
			return prepared{}, ErrInvalid
		}
	}
	if len(req.CacheKey) > 64 {
		return prepared{}, ErrInvalid
	}
	// Struct field order and JSON escaping keep the prefix identical and
	// preserve embedded delimiters in pasted text.
	input, err := json.Marshal(struct {
		Edition string `json:"edition"`
		Source  string `json:"source"`
		Task    string `json:"task"`
	}{req.Edition, req.Source, req.Task})
	if err != nil {
		return prepared{}, ErrInvalid
	}
	effort := req.ReasoningEffort
	if effort == "" {
		effort = ReasoningEffortLow
	}
	if !ValidReasoningEffort(effort) {
		return prepared{}, ErrInvalid
	}
	payload := map[string]any{
		"model": Model, "instructions": req.Instructions, "input": string(input),
		"prompt_cache_key": req.CacheKey, "max_output_tokens": req.MaxOutputTokens,
		"stream": true, "reasoning": map[string]string{"effort": effort},
	}
	var p prepared
	if req.Schema != nil {
		if len(req.Schema.Definition) > MaxRequestBytes {
			return prepared{}, ErrOversize
		}
		p.schema, err = compile(req.Schema)
		if err != nil {
			return prepared{}, err
		}
		payload["text"] = map[string]any{"format": map[string]any{
			"type": "json_schema", "name": req.Schema.Name, "strict": true, "schema": req.Schema.Definition,
		}}
	}
	p.body, err = json.Marshal(payload)
	if err != nil {
		return prepared{}, ErrInvalid
	}
	// Reserve cost at one token per encoded byte plus framing, a bound that
	// cannot be undercut. Decide fit separately from the calibrated estimate.
	// Never truncate to make a request fit.
	latin, other := ScriptBytes(string(p.body))
	p.budget = Budget{
		RequestBytes: len(p.body), InputUpperBound: len(p.body) + 1024, OutputLimit: req.MaxOutputTokens,
		EstimatedInputTokens: EstimateTokens(latin, other) + FramingTokens,
	}
	if _, ok := measured[req.Edition]; ok {
		rest := req.Instructions + req.Edition + req.Task + req.CacheKey
		if req.Schema != nil {
			rest += string(req.Schema.Definition)
		}
		p.budget.EstimatedInputTokens = EstimateText(req.Edition, req.Source) + EstimateTokens(ScriptBytes(rest)) + FramingTokens
	}
	if len(p.body) > MaxRequestBytes || p.budget.EstimatedInputTokens+req.MaxOutputTokens > ContextTokens {
		return prepared{}, ErrOversize
	}
	return p, nil
}

var schemaName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// Limit callers to the provider's documented closed object subset, with
// arrays, scalar fields and enums. References and external loaders are absent.
type shape struct {
	Type        string            `json:"type"`
	Description string            `json:"description"`
	Enum        jsontext.Value    `json:"enum"`
	Items       *shape            `json:"items"`
	Properties  map[string]*shape `json:"properties"`
	Required    []string          `json:"required"`
	Additional  *bool             `json:"additionalProperties"`
}

func (s *shape) valid() bool {
	if s == nil {
		return false
	}
	if s.Enum != nil {
		var choices []jsontext.Value
		if jsonv2.Unmarshal(s.Enum, &choices) != nil || len(choices) == 0 {
			return false
		}
	}
	if s.Type != "object" && (s.Properties != nil || s.Required != nil || s.Additional != nil) {
		return false
	}
	if s.Type != "array" && s.Items != nil {
		return false
	}
	switch s.Type {
	case "object":
		if s.Properties == nil || s.Required == nil || s.Additional == nil || *s.Additional || len(s.Required) != len(s.Properties) {
			return false
		}
		seen := make(map[string]bool)
		for _, key := range s.Required {
			if seen[key] || !s.Properties[key].valid() {
				return false
			}
			seen[key] = true
		}
		return true
	case "array":
		return s.Items.valid()
	case "string", "integer", "number", "boolean":
		return true
	default:
		return false
	}
}

// jsonschema-go validates decoded numbers as float64. Admit only decimals
// whose value survives the shortest-decimal round trip. This prevents
// rounding fractional values to integers and distinct enum choices to the
// same number. Bound the fallback rational comparison for untrusted input.
func supportedNumbers(data []byte) bool {
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	for {
		token, err := dec.ReadToken()
		if err != nil {
			return err == io.EOF
		}
		if token.Kind() != '0' {
			continue
		}
		raw := token.String()
		if len(raw) > 128 {
			return false
		}
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return false
		}
		decimal := strconv.FormatFloat(f, 'g', -1, 64)
		if raw == decimal {
			continue
		}
		if i := strings.IndexAny(raw, "Ee"); i >= 0 {
			exp, err := strconv.Atoi(raw[i+1:])
			if err != nil || exp < -512 || exp > 512 {
				return false
			}
		}
		original, ok := new(big.Rat).SetString(raw)
		rounded, valid := new(big.Rat).SetString(decimal)
		if !ok || !valid || original.Cmp(rounded) != 0 {
			return false
		}
	}
}

func compile(s *Schema) (*jsonschema.Resolved, error) {
	var spec shape
	var schema jsonschema.Schema
	if !schemaName.MatchString(s.Name) || !supportedNumbers(s.Definition) || jsonv2.Unmarshal(s.Definition, &spec, jsonv2.RejectUnknownMembers(true)) != nil ||
		spec.Type != "object" || !spec.valid() || json.Unmarshal(s.Definition, &schema) != nil {
		return nil, ErrSchema
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return nil, ErrSchema
	}
	return resolved, nil
}

func (p prepared) validate(text string) error {
	var value any
	raw := []byte(text)
	if !supportedNumbers(raw) || jsonv2.Unmarshal(raw, &value) != nil || p.schema.Validate(value) != nil {
		return ErrOutput
	}
	return nil
}
