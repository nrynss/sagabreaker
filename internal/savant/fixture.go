package savant

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"unicode/utf8"
)

// NewFixture serves synthetic HTTP responses from testdata/savant, with no
// credentials and no fallback to the network. The extraction record uses a
// single required string field named "name". Other schemas fail validation.
func NewFixture(files fs.FS) *Client {
	return &Client{transport: fixtureTransport{files}}
}

type fixtureTransport struct{ files fs.FS }

func (t fixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	name := "question.http"
	if IsExtraction(body) {
		name = "extract.http"
	}
	raw, err := fs.ReadFile(t.files, name)
	if err != nil {
		return nil, err
	}
	return http.ReadResponse(bufio.NewReader(bytes.NewReader(raw)), req)
}

// IsExtraction reports whether an encoded request asks for schema-bound
// output. Fixture transports need it because every request is streamed.
func IsExtraction(body []byte) bool {
	var r struct {
		Text struct {
			Format struct {
				Type string `json:"type"`
			} `json:"format"`
		} `json:"text"`
	}
	return json.Unmarshal(body, &r) == nil && r.Text.Format.Type == "json_schema"
}

// StreamFixture serves a synthetic response envelope as the provider's event
// stream: created, the answer in two deltas, then the envelope in the terminal
// event named by its status. It never touches the network.
func StreamFixture(requestID string, envelope []byte) *http.Response {
	var r struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
	}
	var answer, b strings.Builder
	if json.Unmarshal(envelope, &r) == nil {
		for _, item := range r.Output {
			for _, part := range item.Content {
				if item.Type == "message" && part.Type == "output_text" {
					answer.WriteString(part.Text)
				}
			}
		}
	}
	sequence := 0
	event := func(kind, field string, value any) {
		raw, _ := json.Marshal(map[string]any{"type": kind, "sequence_number": sequence, field: value})
		b.WriteString("event: " + kind + "\ndata: " + string(raw) + "\n\n")
		sequence++
	}
	event("response.created", "response", map[string]string{"id": r.ID, "status": "in_progress"})
	text := answer.String()
	split := len(text) / 2
	for split > 0 && !utf8.RuneStart(text[split]) {
		split--
	}
	for _, delta := range []string{text[:split], text[split:]} {
		if delta != "" {
			event("response.output_text.delta", "delta", delta)
		}
	}
	event("response."+r.Status, "response", json.RawMessage(envelope))
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {requestID}},
		Body:       io.NopCloser(strings.NewReader(b.String())),
	}
}
