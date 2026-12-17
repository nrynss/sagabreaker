package savant

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
)

const definition = `{"type":"object","properties":{"name":{"type":"string"}},"required":["name"],"additionalProperties":false}`

func request() Request {
	return Request{Instructions: "Use only this edition.", Edition: "fixture-1", Source: "Wren arrived at the ferry office.", Task: "Who arrived?", CacheKey: "test-key", MaxOutputTokens: 256}
}

func extraction() Request {
	r := request()
	r.Schema = &Schema{Name: "cast", Definition: json.RawMessage(definition)}
	return r
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	return f(r)
}
func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../testdata/savant/" + name + ".http")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
func responseFrom(r *http.Request, s string) (*http.Response, error) {
	return http.ReadResponse(bufio.NewReader(strings.NewReader(s)), r)
}

func TestFixtures(t *testing.T) {
	c := NewFixture(os.DirFS("../../testdata/savant"))
	got, err := c.Do(t.Context(), extraction(), nil)
	if err != nil || got.Text != `{"name":"Wren"}` || got.Usage == nil || *got.Usage != (Usage{100, 80, 24, 18, 124}) ||
		got.RequestID != "req_local" || got.ResponseID != "resp_local" || got.Status != "completed" || got.Attempts != 1 {
		t.Fatal(err, got.Text, got.Usage)
	}
	var deltas []string
	got, err = c.Do(t.Context(), request(), func(d string) error { deltas = append(deltas, d); return nil })
	if err != nil || len(deltas) != 2 || strings.Join(deltas, "") != got.Text || got.Text != "Teo is in Reykjavík." || got.Usage.Reasoning != 18 {
		t.Fatal(err, deltas)
	}
}

func TestStreamChunkBoundaries(t *testing.T) {
	raw := strings.ReplaceAll(fixture(t, "question"), "\n", "\r\n")
	raw = strings.Replace(raw, `"sequence_number":3,`, "\"sequence_number\":3,\r\ndata: ", 1)
	client := &Client{transport: transport(func(r *http.Request) (*http.Response, error) {
		return http.ReadResponse(bufio.NewReader(iotest.OneByteReader(strings.NewReader(raw))), r)
	})}
	got, err := client.Do(t.Context(), request(), func(string) error { return nil })
	if err != nil || got.Text != "Teo is in Reykjavík." {
		t.Fatal(err)
	}
}

func TestStablePrefixAndStrictFormat(t *testing.T) {
	var prefix string
	c, err := New(Config{APIKey: "fake", Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.String() != endpoint+"responses" || r.Header.Get("Authorization") != "Bearer fake" || r.GetBody != nil {
			t.Fatal("wrong request")
		}
		var data struct {
			Model, Input, Instructions string
			Key                        string `json:"prompt_cache_key"`
			Text                       struct {
				Format struct {
					Type, Name string
					Strict     bool
					Schema     json.RawMessage
				}
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
			t.Fatal(err)
		}
		f := data.Text.Format
		if data.Model != Model || data.Key != "test-key" || data.Instructions != request().Instructions || !f.Strict || f.Type != "json_schema" || f.Name != "cast" || string(f.Schema) != definition {
			t.Fatal("wire shape changed")
		}
		lead, _, ok := strings.Cut(data.Input, `,"task":`)
		if !ok || !strings.Contains(lead, request().Source) || prefix != "" && prefix != lead {
			t.Fatal("unstable source prefix")
		}
		prefix = lead
		return responseFrom(r, fixture(t, "extract"))
	})})
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range []string{"who?", "where?"} {
		req := extraction()
		req.Task = task
		if _, err := c.Do(t.Context(), req, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// Reasoning effort is per request: low stays the default, a deliberate
// stage can ask for medium, and an unknown level is refused before sending.
func TestReasoningEffortPerRequest(t *testing.T) {
	body := func(r Request) string {
		t.Helper()
		p, err := prepare(r)
		if err != nil {
			t.Fatal(err)
		}
		return string(p.body)
	}
	if got := body(extraction()); !strings.Contains(got, `"reasoning":{"effort":"low"}`) {
		t.Fatalf("default effort not low: %s", got)
	}
	req := extraction()
	req.ReasoningEffort = ReasoningEffortMedium
	if got := body(req); !strings.Contains(got, `"reasoning":{"effort":"medium"}`) {
		t.Fatalf("medium effort not sent: %s", got)
	}
	req.ReasoningEffort = "extreme"
	if _, err := prepare(req); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown effort err = %v, want ErrInvalid", err)
	}
	if !ValidReasoningEffort(ReasoningEffortHigh) || ValidReasoningEffort("") {
		t.Fatal("effort validation drift")
	}
}

func TestRejectBeforeDispatch(t *testing.T) {
	c := &Client{transport: transport(func(*http.Request) (*http.Response, error) { t.Fatal("request sent"); return nil, nil })}
	for _, schema := range []string{
		`{"type":"array"}`, strings.Replace(definition, "false", "true", 1),
		strings.Replace(definition, `["name"]`, "[]", 1),
		strings.Replace(definition, `"string"`, `"object"`, 1), `{"type":"object","type":"string"}`,
	} {
		req := extraction()
		req.Schema.Definition = []byte(schema)
		if _, err := c.Do(t.Context(), req, nil); !errors.Is(err, ErrSchema) {
			t.Fatal(err)
		}
	}
	req := extraction()
	req.MaxOutputTokens = ContextTokens - 20
	if _, err := c.Do(t.Context(), req, nil); !errors.Is(err, ErrOversize) {
		t.Fatal(err)
	}
	req = extraction()
	req.Source = strings.Repeat("x", MaxRequestBytes+1)
	if _, err := c.Do(t.Context(), req, nil); !errors.Is(err, ErrOversize) {
		t.Fatal(err)
	}
	req.Source = "broken\xff"
	if _, err := c.Do(t.Context(), req, nil); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestFailuresRemainUnpublished(t *testing.T) {
	stream := fixture(t, "question")
	extract := fixture(t, "extract")
	for _, tc := range []struct {
		name, raw string
		stream    bool
		want      error
	}{
		{"incomplete", fixture(t, "incomplete"), false, ErrIncomplete},
		{"truncated", fixture(t, "cancel"), true, ErrIncomplete},
		{"malformed", fixture(t, "malformed"), true, ErrMalformed},
		{"stream cap", fixture(t, "cutoff"), true, ErrIncomplete},
		{"mismatch", strings.Replace(stream, "Teo is", "New text", 1), true, ErrMalformed},
		{"bad usage", strings.Replace(extract, `"cached_tokens":80`, `"cached_tokens":180`, 1), false, ErrMalformed},
		{"trailing data", strings.Replace(extract, "}]}]}}\n", "}]}]}}{}\n", 1), false, ErrMalformed},
		{"invalid extraction", strings.ReplaceAll(extract, `\"Wren\"`, "42"), false, ErrOutput},
		{"missing field", strings.ReplaceAll(extract, `{\"name\":\"Wren\"}`, "{}"), false, ErrOutput},
		{"over cap", strings.Replace(extract, "HTTP/1.1 200 OK", "HTTP/1.1 200 OK\nContent-Length: 20000000", 1), false, ErrResponseSize},
		{"provider", strings.Replace(fixture(t, "rate"), "429", "503", 1), false, ErrFailed},
		{"redirect", strings.Replace(fixture(t, "rate"), "429", "307", 1), false, ErrFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := &Client{retries: 2, transport: transport(func(r *http.Request) (*http.Response, error) {
				calls++
				return responseFrom(r, tc.raw)
			})}
			req := extraction()
			var emit func(string) error
			if tc.stream {
				req = request()
				emit = func(string) error { return nil }
			}
			got, err := c.Do(t.Context(), req, emit)
			if !errors.Is(err, tc.want) || got.Text != "" || calls != 1 {
				t.Fatalf("got %v with %d attempts", err, calls)
			}
			if got.Status == "incomplete" && (got.IncompleteReason != "max_output_tokens" || got.Usage == nil || len(got.Raw) == 0) {
				t.Fatal("lost diagnostic")
			}
		})
	}
}

func TestCancellationAndTransportRedaction(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := &Client{retries: 2, transport: transport(func(r *http.Request) (*http.Response, error) {
		return responseFrom(r, fixture(t, "cancel"))
	})}
	count := 0
	got, err := c.Do(ctx, request(), func(string) error { count++; cancel(); return nil })
	if !errors.Is(err, context.Canceled) || got.Text != "" || count != 1 || got.Attempts != 1 {
		t.Fatal(err, count)
	}
	c.transport = transport(func(*http.Request) (*http.Response, error) { return nil, errors.New("private API key and source") })
	got, err = c.Do(t.Context(), extraction(), nil)
	if !errors.Is(err, ErrTransport) || strings.Contains(err.Error(), "private") || got.Attempts != 1 {
		t.Fatal("unconfirmed request retried or leaked")
	}
}

func TestOnly429Retries(t *testing.T) {
	rate := fixture(t, "rate")
	synctest.Test(t, func(t *testing.T) {
		var first []byte
		c := &Client{retries: 2, transport: transport(func(r *http.Request) (*http.Response, error) {
			body, _ := io.ReadAll(r.Body)
			if first != nil && !bytes.Equal(first, body) {
				t.Fatal("retry changed request")
			}
			first = body
			return responseFrom(r, rate)
		})}
		got, err := c.Do(t.Context(), extraction(), nil)
		if !errors.Is(err, ErrRateLimit) || got.Attempts != 3 || got.ProviderCode != "rate_limit_exceeded" || strings.Contains(err.Error(), "private") {
			t.Fatal(err)
		}
	})
}

func TestStrictNumbers(t *testing.T) {
	for _, tc := range []struct {
		field, value string
		want         error
	}{
		{`{"type":"integer"}`, "1.0000000000000001", ErrOutput},
		{`{"type":"integer"}`, "1.000e+0", nil},
		{`{"type":"integer"}`, "1e-500", ErrOutput},
		{`{"type":"integer","enum":[9007199254740992]}`, "9007199254740993", ErrOutput},
		{`{"type":"integer","enum":[9007199254740992]}`, "9007199254740992", nil},
		{`{"type":"integer","enum":[9007199254740993]}`, "9007199254740992", ErrSchema},
		{`{"type":"number","enum":[0.1]}`, "1e-1", nil},
		{`{"type":"number","enum":[0.1]}`, "0.10000000000000001", ErrOutput},
		{`{"type":"integer","enum":null}`, "1", ErrSchema},
		{`{"type":"integer","enum":[]}`, "1", ErrSchema},
	} {
		req := extraction()
		req.Schema.Definition = []byte(strings.Replace(definition, `{"type":"string"}`, tc.field, 1))
		p, err := prepare(req)
		if err == nil {
			err = p.validate(`{"name":` + tc.value + "}")
		}
		if !errors.Is(err, tc.want) {
			t.Errorf("%s value %s: got %v want %v", tc.field, tc.value, err, tc.want)
		}
	}
}

func TestEventSpecificDelta(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		want     error
	}{
		{`"sequence_number":2`, `"sequence_number":2,"delta":{"future":true}`, nil},
		{`"sequence_number":2`, `"sequence_number":999`, nil},
		{`"sequence_number":4`, `"sequence_number":3`, ErrMalformed},
		{`"delta":"Teo is in "`, `"delta":{"bad":true}`, ErrMalformed},
		{`"delta":"Teo is in "`, `"delta":null`, ErrMalformed},
	} {
		raw := strings.Replace(fixture(t, "question"), tc.from, tc.to, 1)
		c := &Client{transport: transport(func(r *http.Request) (*http.Response, error) { return responseFrom(r, raw) })}
		got, err := c.Do(t.Context(), request(), func(string) error { return nil })
		if !errors.Is(err, tc.want) || err == nil && got.Text != "Teo is in Reykjavík." {
			t.Fatal(tc.to, err, got.Text)
		}
	}
}
