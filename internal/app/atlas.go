package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/savant"
)

// fixtureTransport is the offline provider for SAGABREAKER_FIXTURE.
// Streaming question requests delegate to savant.QuestionFixture
// (the pre-existing fixture path, unchanged). Non-streaming
// extraction requests return a deterministic completed envelope.
// For the beats stage it builds one grounded beat from the request
// itself: the first registry character, cited with the first
// sentence of the requested range that names them. That keeps a
// selected-chapter POST against a stored cast committable offline
// (an all-empty detail candidate commits the stage but records
// nothing, which the store rejects). When no such sentence can be
// found the empty candidate is returned and the stage fails
// visibly instead of inventing evidence. An empty overview or
// scenes candidate is returned for those schema names knowingly:
// the atlas layer rejects zero-character/zero-scene candidates, and
// a fixture cannot fabricate evidence-grounded people or scenes
// for arbitrary books — overview/scenes extraction in fixture mode
// therefore reports a failed stage rather than inventing data. GET
// atlas endpoints never reach this transport at all: they serve
// stored projections only.
type fixtureTransport struct{}

var (
	fixtureRangeRe = regexp.MustCompile(`Bounded detail request: chapters (\d+)-(\d+)`)
	fixtureCharRe  = regexp.MustCompile(`(char\d+) = \S+ "([^"]+)" first chapter (\d+)`)
	fixtureHeadRe  = regexp.MustCompile(`(?m)^Chapter \d+`)
)

func fixtureBeatCandidate(input string) string {
	var in struct{ Source, Task string }
	if json.Unmarshal([]byte(input), &in) != nil {
		return `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
	}
	rangeMatch := fixtureRangeRe.FindStringSubmatch(in.Task)
	charMatch := fixtureCharRe.FindStringSubmatch(in.Task)
	if rangeMatch == nil || charMatch == nil {
		return `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
	}
	lo := rangeMatch[1]
	ref, name := charMatch[1], charMatch[2]
	// Segment the source at chapter headings and take the segment
	// for the requested first chapter (segment 0 is any preamble,
	// counted only when the range starts at chapter 1 and the book
	// has no Chapter 1 heading at the top).
	heads := fixtureHeadRe.FindAllStringIndex(in.Source, -1)
	segment := ""
	if len(heads) == 0 {
		segment = in.Source
	} else {
		idx := 0
		fmt.Sscanf(lo, "%d", &idx)
		if idx >= 1 && idx <= len(heads) {
			end := len(in.Source)
			if idx < len(heads) {
				end = heads[idx][0]
			}
			segment = in.Source[heads[idx-1][0]:end]
		}
	}
	if segment == "" {
		return `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
	}
	quote := ""
	for _, sentence := range strings.Split(segment, ". ") {
		// Strip the chunk to its last line FIRST (a ". "-delimited
		// chunk can span a heading or a previous sentence fragment
		// on earlier lines), then name-match on the stripped text:
		// a name occurring only on an earlier line of the chunk
		// must not attribute the last line's sentence.
		s := strings.TrimSpace(sentence)
		if i := strings.LastIndex(s, "\n"); i >= 0 {
			s = strings.TrimSpace(s[i+1:])
		}
		// Token-wise name matching (the mention resolver's rules):
		// "Tomas Vale" must not be attributed from a sentence about
		// "Tomas Valencia" — substring containment would conflate
		// the two.
		if s == "" || !fixtureNamesSentence(s, name) {
			continue
		}
		// Keep the sentence exact (it is a substring of the source
		// segment, modulo surrounding whitespace/newlines).
		if s != "" && len(s) <= 2048 {
			quote = s
			if !strings.HasSuffix(quote, ".") {
				quote += "."
			}
			// The re-added period must still be exact: only keep
			// the quote when the source contains it verbatim.
			if !strings.Contains(in.Source, quote) {
				quote = strings.TrimSuffix(quote, ".")
			}
			break
		}
	}
	if quote == "" {
		return `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
	}
	cand := map[string]any{
		"beats": []any{map[string]any{
			"key": "db1", "title": "Fixture detail", "kind": "other", "importance": "minor",
			"chapter": mustInt(lo), "reveal_chapter": mustInt(lo), "chronology_chapter": 0,
			"character_refs": []string{ref}, "thread_refs": []string{},
			"quote": quote, "before": "", "after": "",
		}},
		"events": []any{}, "thread_links": []any{}, "thread_updates": []any{},
	}
	raw, err := json.Marshal(cand)
	if err != nil {
		return `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
	}
	return string(raw)
}

// fixtureNamesSentence reports whether the registry name occurs in
// the sentence as a word-boundary token sequence (accent-preserving,
// case-insensitive), reusing the mention resolver so fixture
// attribution follows exactly the rules answers are resolved by.
func fixtureNamesSentence(sentence, name string) bool {
	for _, m := range analysis.ResolveMentions(sentence, []analysis.CastMention{{ID: "fixture", Name: name}}) {
		if m.Resolved {
			return true
		}
	}
	return false
}

func mustInt(s string) int {
	n := 0
	_, _ = fmt.Sscanf(s, "%d", &n)
	return n
}

func (fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if err != nil {
		return nil, err
	}
	var probe struct {
		Stream bool   `json:"stream"`
		Input  string `json:"input"`
		Text   *struct {
			Format struct {
				Name string `json:"name"`
			} `json:"format"`
		} `json:"text"`
	}
	_ = json.Unmarshal(body, &probe)
	if probe.Stream {
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		return savant.QuestionFixture{}.RoundTrip(r)
	}
	name := ""
	if probe.Text != nil {
		name = probe.Text.Format.Name
	}
	text := `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
	switch name {
	case "overview":
		text = `{"characters":[],"beats":[],"threads":[]}`
	case "scenes":
		text = `{"scenes":[],"relations":[]}`
	case "beats":
		text = fixtureBeatCandidate(probe.Input)
	default:
		// Unknown extraction schemas fail validation downstream
		// rather than being silently answered here.
		text = `{}`
	}
	encoded, err := json.Marshal(text)
	if err != nil {
		return nil, err
	}
	envelope := fmt.Sprintf(`{"id":"resp_fixture","model":%q,"status":"completed","usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":0},"output_tokens":24,"output_tokens_details":{"reasoning_tokens":8},"total_tokens":124},"output":[{"type":"message","status":"completed","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":%s}]}]}`,
		savant.Model, encoded)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"req_fixture"}},
		Body:       io.NopCloser(strings.NewReader(envelope)),
	}, nil
}
