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
	fixtureRangeRe        = regexp.MustCompile(`Bounded detail request: chapters (\d+)-(\d+)`)
	fixtureIllustrationRe = regexp.MustCompile(`Whole-book illustration request: chapters (\d+)-(\d+)`)
	fixtureCharRe         = regexp.MustCompile(`(char\d+) = \S+ "([^"]+)" first chapter (\d+)`)
	fixtureHeadRe         = regexp.MustCompile(`(?m)^Chapter \d+`)
	fixtureHeadingLineRe  = regexp.MustCompile(`(?m)^Chapter \d+[^\n]*\n?`)
)

// fixtureSegment returns the source segment for one chapter (segment 0 is
// any preamble, counted only when the range starts at chapter 1 and the book
// has no Chapter 1 heading at the top).
func fixtureSegment(source string, chapter int) string {
	heads := fixtureHeadRe.FindAllStringIndex(source, -1)
	if len(heads) == 0 {
		return source
	}
	if chapter < 1 || chapter > len(heads) {
		return ""
	}
	end := len(source)
	if chapter < len(heads) {
		end = heads[chapter][0]
	}
	return source[heads[chapter-1][0]:end]
}

// fixtureExactSentence returns the first sentence of segment that is an
// exact substring of source (after the same last-line strip the beat
// fixture uses), or "".
func fixtureExactSentence(source, segment string) string {
	for _, sentence := range strings.Split(segment, ". ") {
		s := strings.TrimSpace(sentence)
		if i := strings.LastIndex(s, "\n"); i >= 0 {
			s = strings.TrimSpace(s[i+1:])
		}
		if s == "" || len(s) > 2048 {
			continue
		}
		quote := s
		if !strings.HasSuffix(quote, ".") {
			quote += "."
		}
		if strings.Contains(source, quote) {
			return quote
		}
		if strings.Contains(source, s) {
			return s
		}
	}
	return ""
}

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
	segment := fixtureSegment(in.Source, mustInt(lo))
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

// fixtureIllustrationSVG is the canned drawing for offline demos: a plain,
// allowlisted SVG (the cleaner still runs on it).
const fixtureIllustrationSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 320 200"><rect width="320" height="200" fill="#f3eee4"/><circle cx="80" cy="80" r="34" fill="#b5651d"/><path d="M20 160 L160 70 L300 160" fill="none" stroke="#33414a" stroke-width="3"/><text x="12" y="190" font-family="Literata" font-size="13">A scene from the book</text></svg>`

// fixtureIllustrationsCandidate builds one grounded scene for the first
// requested chapter from the request itself: the chapter's first exact
// sentence, which the atlas resolves like any other quote. Without such a
// sentence it returns the empty candidate (nothing is invented).
func fixtureIllustrationsCandidate(input string) string {
	empty := `{"scenes":[],"portraits":[]}`
	var in struct{ Source, Task string }
	if json.Unmarshal([]byte(input), &in) != nil {
		return empty
	}
	m := fixtureIllustrationRe.FindStringSubmatch(in.Task)
	if m == nil {
		return empty
	}
	chapter := mustInt(m[1])
	segment := fixtureSegment(in.Source, chapter)
	if segment == "" {
		return empty
	}
	segment = fixtureHeadingLineRe.ReplaceAllString(segment, "")
	quote := fixtureExactSentence(in.Source, segment)
	if quote == "" {
		return empty
	}
	cand := map[string]any{
		"scenes": []any{map[string]any{
			"key": "fixture-s1", "chapter": chapter, "caption": "A scene from the book",
			"svg": fixtureIllustrationSVG, "quote": quote, "before": "", "after": "", "character_ref": "",
		}},
		"portraits": []any{},
	}
	raw, err := json.Marshal(cand)
	if err != nil {
		return empty
	}
	return string(raw)
}

func (fixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if err != nil {
		return nil, err
	}
	var probe struct {
		Input string `json:"input"`
		Text  *struct {
			Format struct {
				Name string `json:"name"`
			} `json:"format"`
		} `json:"text"`
	}
	_ = json.Unmarshal(body, &probe)
	if !savant.IsExtraction(body) {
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
	case "illustrations":
		text = fixtureIllustrationsCandidate(probe.Input)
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
	return savant.StreamFixture("req_fixture", []byte(envelope)), nil
}
