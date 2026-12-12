package savant

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// QuestionFixture serves deterministic examples only. It reads the permitted
// request prefix, never the library, an answer key or a remote endpoint.
type QuestionFixture struct{}

func (QuestionFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	var request struct {
		Input  string
		Stream bool
	}
	var input struct{ Source, Task string }
	var task struct{ Question, Selection string }
	if json.NewDecoder(r.Body).Decode(&request) != nil || !request.Stream || json.Unmarshal([]byte(request.Input), &input) != nil || json.Unmarshal([]byte(input.Task), &task) != nil {
		return nil, ErrInvalid
	}
	q := strings.ToLower(strings.TrimSpace(strings.TrimRight(task.Question, "? ")))
	var answer, quote string
	switch q {
	case "where is teo":
		for _, s := range []string{"Teo is still in Reykjavík", "Teo is in Reykjavík"} {
			if strings.Contains(input.Source, s) {
				answer = s
				quote = s
				break
			}
		}
	case "who is wren really", "what is wren’s real name", "what is wren's real name":
		answer, quote = "My name is Lúcia Vale.", "My name is Lúcia Vale. I was the one who helped you onto the Heron."
	case "what did mina open":
		answer, quote = "Mina opened the ferry office", "At low tide, Mina opened the ferry office for the first time in eleven years."
	case "what does this passage say":
		answer, quote = task.Selection, task.Selection
	}
	claims := []any{}
	if answer != "" && len(answer) <= 2048 && strings.Contains(input.Source, quote) {
		claims = append(claims, map[string]any{"answer": answer, "source": map[string]string{"quote": quote}})
	}
	text, err := json.Marshal(map[string]any{"claims": claims})
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(string(text))
	if err != nil {
		return nil, err
	}
	body := fmt.Sprintf(`data: {"type":"response.created","response":{"id":"fixture","status":"in_progress"}}

data: {"type":"response.output_text.delta","delta":%s}

data: {"type":"response.completed","response":{"id":"fixture","status":"completed","usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":0},"output_tokens":24,"output_tokens_details":{"reasoning_tokens":8},"total_tokens":124},"output":[{"type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":%s}]}]}}

`, encoded, encoded)
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}
