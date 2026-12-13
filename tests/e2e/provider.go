package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/nrynss/sagabreaker/internal/savant"
)

// FixtureUsage is the fixed usage every fixture provider call
// reports. Costs derived from it are computed-fixture costs at the
// harness's configured rates, never live provider charges.
var FixtureUsage = savant.Usage{
	Input:       100,
	CachedInput: 20,
	Output:      24,
	Reasoning:   8,
	Total:       124,
}

// FixtureProvider is a deterministic in-process transport for the
// Savant Responses API. It never touches the network: it parses the
// request the production code built (permitted source + task),
// selects a story specification whose signature occurs in that
// source, and returns a schema-shaped envelope whose quotes are
// verbatim substrings of the supplied source. A quote that is not
// in the supplied source is never emitted, so restricted-scope
// requests cannot smuggle later text through this fixture. The
// production validation stages still decide what publishes.
//
// Streaming questions are answered extractively from the supplied
// source for a small set of planted questions (the Bell Book
// questions plus their dense-cast analogues); anything else
// delegates to savant.QuestionFixture. BlockStream, when set,
// holds streaming calls until the channel is closed so tests can
// disconnect a listener mid-answer.
type FixtureProvider struct {
	Stories []*StorySpec

	BlockStream   chan struct{}
	StreamStarted chan struct{}
	streamOnce    atomic.Bool

	calls       atomic.Int32
	byKind      atomic.Int32 // extraction calls; streaming calls counted separately below
	streamCalls atomic.Int32

	mu     sync.Mutex
	bodies [][]byte
	kinds  []string
}

func NewFixtureProvider(stories ...*StorySpec) *FixtureProvider {
	return &FixtureProvider{Stories: stories}
}

func (p *FixtureProvider) Calls() int           { return int(p.calls.Load()) }
func (p *FixtureProvider) StreamCalls() int     { return int(p.streamCalls.Load()) }
func (p *FixtureProvider) ExtractionCalls() int { return int(p.byKind.Load()) }

// Bodies returns copies of every raw request body received, in
// order. Tests use its length as a snapshot point to scan only the
// requests made during a restricted phase.
func (p *FixtureProvider) Bodies() [][]byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([][]byte, len(p.bodies))
	for i, b := range p.bodies {
		out[i] = append([]byte(nil), b...)
	}
	return out
}

func (p *FixtureProvider) Kinds() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.kinds...)
}

type parsedRequest struct {
	Stream bool
	Source string
	Task   string
	Schema string
}

func parseProviderRequest(body []byte) (parsedRequest, error) {
	var outer struct {
		Input  string `json:"input"`
		Stream bool   `json:"stream"`
		Text   struct {
			Format struct {
				Name string `json:"name"`
			} `json:"format"`
		} `json:"text"`
	}
	if err := json.Unmarshal(body, &outer); err != nil {
		return parsedRequest{}, err
	}
	var inner struct {
		Source string `json:"source"`
		Task   string `json:"task"`
	}
	if err := json.Unmarshal([]byte(outer.Input), &inner); err != nil {
		return parsedRequest{}, err
	}
	return parsedRequest{Stream: outer.Stream, Source: inner.Source, Task: inner.Task, Schema: outer.Text.Format.Name}, nil
}

func (p *FixtureProvider) storyFor(source string) *StorySpec {
	for _, s := range p.Stories {
		if s != nil && strings.Contains(source, s.Signature) {
			return s
		}
	}
	return nil
}

func (p *FixtureProvider) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	r.Body.Close()
	if err != nil {
		return nil, err
	}
	p.calls.Add(1)
	p.mu.Lock()
	p.bodies = append(p.bodies, append([]byte(nil), body...))
	p.mu.Unlock()

	req, perr := parseProviderRequest(body)
	if perr != nil {
		return nil, savant.ErrInvalid
	}
	if req.Stream {
		p.streamCalls.Add(1)
		p.mu.Lock()
		p.kinds = append(p.kinds, "question")
		p.mu.Unlock()
		if p.BlockStream != nil {
			if p.streamOnce.CompareAndSwap(false, true) && p.StreamStarted != nil {
				close(p.StreamStarted)
			}
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-p.BlockStream:
			}
		}
		return p.questionResponse(r, body, req)
	}
	p.byKind.Add(1)
	p.mu.Lock()
	p.kinds = append(p.kinds, req.Schema)
	p.mu.Unlock()

	story := p.storyFor(req.Source)
	var text string
	switch req.Schema {
	case "overview":
		text = overviewCandidate(story, req.Source)
	case "beats":
		text = detailCandidate(story, req.Source, req.Task)
	case "scenes":
		text = scenesCandidate(story, req.Source, req.Task)
	case "recap":
		text = recapCandidate(story, req.Source, req.Task)
	default:
		// Unknown extraction schema: return a JSON object; schema
		// validation in production will reject it, exactly as a
		// wrong live reply would be rejected.
		text = `{}`
	}
	return extractionResponse(text), nil
}

func extractionResponse(text string) *http.Response {
	env := map[string]any{
		"id": "resp_fixture", "model": savant.Model, "status": "completed",
		"usage": map[string]any{
			"input_tokens":          FixtureUsage.Input,
			"input_tokens_details":  map[string]any{"cached_tokens": FixtureUsage.CachedInput},
			"output_tokens":         FixtureUsage.Output,
			"output_tokens_details": map[string]any{"reasoning_tokens": FixtureUsage.Reasoning},
			"total_tokens":          FixtureUsage.Total,
		},
		"output": []any{map[string]any{
			"type": "message", "status": "completed", "role": "assistant", "phase": "final_answer",
			"content": []any{map[string]any{"type": "output_text", "text": text}},
		}},
	}
	raw, _ := json.Marshal(env)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"req_fixture"}},
		Body:       io.NopCloser(bytes.NewReader(raw)),
	}
}

// questionResponse answers a streaming question extractively. It
// first tries the planted-question rules against the supplied
// source; unmatched questions delegate to savant.QuestionFixture
// with a rebuilt request body.
func (p *FixtureProvider) questionResponse(r *http.Request, body []byte, req parsedRequest) (*http.Response, error) {
	var task struct {
		Question string `json:"question"`
	}
	// Task is either the Q&A JSON task or (recap fallback) the same
	// shape via reader.askRequest.
	_ = json.Unmarshal([]byte(req.Task), &task)
	q := strings.ToLower(strings.TrimSpace(strings.TrimRight(task.Question, "? ")))
	type rule struct {
		quote  string
		answer string
	}
	var rules []rule
	switch q {
	case "where is teo":
		rules = []rule{{"Teo is still in Reykjavík", "Teo is still in Reykjavík"}, {"Teo is in Reykjavík", "Teo is in Reykjavík"}}
	case "who is wren really", "what is wren's real name", "what is wren’s real name":
		rules = []rule{{"My name is Lúcia Vale. I was the one who helped you onto the Heron.", "My name is Lúcia Vale."}}
	case "who is sable really", "what is sable's real name", "what is sable’s real name":
		rules = []rule{{denseRevealQuote, "My name is Odette Marlowe."}}
	case "what did mina open":
		rules = []rule{{"At low tide, Mina opened the ferry office for the first time in eleven years.", "Mina opened the ferry office"}}
	}
	for _, rule := range rules {
		if !strings.Contains(req.Source, rule.quote) {
			continue
		}
		claims := []any{
			map[string]any{"answer": rule.answer, "source": map[string]string{"quote": rule.quote}},
		}
		text, _ := json.Marshal(map[string]any{"claims": claims})
		return streamingResponse(text), nil
	}
	if len(rules) > 0 {
		// A planted question whose supporting quote is outside the
		// supplied source: answer with no claims (production then
		// returns its insufficient-evidence text), using the same
		// fixture usage as every other call.
		return streamingResponse([]byte(`{"claims":[]}`)), nil
	}
	// Delegate to the production QuestionFixture (Bell Book examples
	// and the empty-claims fallback for anything else).
	clone := r.Clone(r.Context())
	clone.Body = io.NopCloser(bytes.NewReader(body))
	clone.ContentLength = int64(len(body))
	return (savant.QuestionFixture{}).RoundTrip(clone)
}

func streamingResponse(text []byte) *http.Response {
	encoded, _ := json.Marshal(string(text))
	body := fmt.Sprintf(`data: {"type":"response.created","response":{"id":"fixture","status":"in_progress"}}

data: {"type":"response.output_text.delta","delta":%s}

data: {"type":"response.completed","response":{"id":"fixture","status":"completed","usage":{"input_tokens":%d,"input_tokens_details":{"cached_tokens":%d},"output_tokens":%d,"output_tokens_details":{"reasoning_tokens":%d},"total_tokens":%d},"output":[{"type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":%s}]}]}}

`, encoded, FixtureUsage.Input, FixtureUsage.CachedInput, FixtureUsage.Output, FixtureUsage.Reasoning, FixtureUsage.Total, encoded)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// --- Candidate builders ---

func inSource(source, quote string) bool {
	return quote != "" && strings.Contains(source, quote)
}

var chapterHeadingRe = regexp.MustCompile(`(?m)^Chapter (\d+)\.`)

// maxChapterInSource returns the highest chapter heading present in
// a request source (the permitted prefix), or 0 when none is found.
func maxChapterInSource(source string) int {
	max := 0
	for _, m := range chapterHeadingRe.FindAllStringSubmatch(source, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > max {
			max = n
		}
	}
	return max
}

func personView(p PersonSpec, whole bool) (name, firstQuote string, firstChapter int, aliases []AliasSpec) {
	if whole {
		return p.WholeName, p.WholeFirstQuote, p.WholeFirstChapter, p.WholeAliases
	}
	return p.RestrictedName, p.RestrictedFirstQuote, p.RestrictedFirstChapter, p.RestrictedAliases
}

func overviewCandidate(story *StorySpec, source string) string {
	type aliasOut struct {
		Name    string `json:"name"`
		Context string `json:"context"`
		Quote   string `json:"quote"`
		Chapter int    `json:"chapter"`
		Before  string `json:"before"`
		After   string `json:"after"`
	}
	type charOut struct {
		Key          string     `json:"key"`
		Name         string     `json:"name"`
		Unresolved   bool       `json:"unresolved"`
		Aliases      []aliasOut `json:"aliases"`
		FirstQuote   string     `json:"first_quote"`
		FirstChapter int        `json:"first_chapter"`
		FirstBefore  string     `json:"first_before"`
		FirstAfter   string     `json:"first_after"`
	}
	type beatOut struct {
		Key           string   `json:"key"`
		Title         string   `json:"title"`
		Kind          string   `json:"kind"`
		Chapter       int      `json:"chapter"`
		RevealChapter int      `json:"reveal_chapter"`
		CharacterKeys []string `json:"character_keys"`
		ThreadKeys    []string `json:"thread_keys"`
		Quote         string   `json:"quote"`
		Before        string   `json:"before"`
		After         string   `json:"after"`
	}
	type threadOut struct {
		Key     string `json:"key"`
		Title   string `json:"title"`
		Quote   string `json:"quote"`
		Chapter int    `json:"chapter"`
		Before  string `json:"before"`
		After   string `json:"after"`
	}

	out := struct {
		Characters []charOut   `json:"characters"`
		Beats      []beatOut   `json:"beats"`
		Threads    []threadOut `json:"threads"`
	}{
		Characters: []charOut{}, Beats: []beatOut{}, Threads: []threadOut{},
	}
	if story == nil {
		b, _ := json.Marshal(out)
		return string(b)
	}
	whole := story.RevealQuote != "" && strings.Contains(source, story.RevealQuote)

	type eligible struct {
		idx  int
		name string
	}
	var elig []eligible
	for i, p := range story.Persons {
		name, firstQuote, _, _ := personView(p, whole)
		if !inSource(source, firstQuote) {
			continue
		}
		// The canonical name itself must occur in the supplied
		// source (production grounding enforces the same rule).
		if !strings.Contains(source, name) {
			continue
		}
		elig = append(elig, eligible{i, name})
	}
	// Bounded overview: at most 20 characters (the production cap).
	// Priority people first, then story order; output in story order.
	const maxChars = 20
	selected := map[int]bool{}
	for _, e := range elig {
		if story.Persons[e.idx].Priority {
			selected[e.idx] = true
		}
	}
	for _, e := range elig {
		if len(selected) >= maxChars {
			break
		}
		selected[e.idx] = true
	}
	for _, e := range elig {
		if !selected[e.idx] {
			continue
		}
		p := story.Persons[e.idx]
		name, firstQuote, firstChapter, aliases := personView(p, whole)
		co := charOut{
			Key: p.Key, Name: name, Unresolved: false,
			Aliases: []aliasOut{}, FirstQuote: firstQuote, FirstChapter: firstChapter,
		}
		for _, a := range aliases {
			if inSource(source, a.Quote) {
				co.Aliases = append(co.Aliases, aliasOut{Name: a.Name, Context: a.Context, Quote: a.Quote, Chapter: a.Chapter})
			}
		}
		out.Characters = append(out.Characters, co)
	}
	// Beats/threads may only reference selected characters.
	selectedKeys := map[string]bool{}
	for i := range out.Characters {
		selectedKeys[out.Characters[i].Key] = true
	}
	maxCh := maxChapterInSource(source)
	for _, b := range story.Beats {
		if !inSource(source, b.Quote) || (maxCh > 0 && b.Chapter > maxCh) {
			continue
		}
		bo := beatOut{Key: b.Key, Title: b.Title, Kind: b.Kind, Chapter: b.Chapter, RevealChapter: b.Reveal, CharacterKeys: []string{}, ThreadKeys: []string{}, Quote: b.Quote}
		ok := true
		for _, ck := range b.CharacterKeys {
			if !selectedKeys[ck] {
				ok = false
				break
			}
			bo.CharacterKeys = append(bo.CharacterKeys, ck)
		}
		if !ok {
			continue
		}
		for _, tk := range b.ThreadKeys {
			bo.ThreadKeys = append(bo.ThreadKeys, tk)
		}
		out.Beats = append(out.Beats, bo)
	}
	for _, t := range story.Threads {
		if !inSource(source, t.Quote) || (maxCh > 0 && t.Chapter > maxCh) {
			continue
		}
		out.Threads = append(out.Threads, threadOut{Key: t.Key, Title: t.Title, Quote: t.Quote, Chapter: t.Chapter})
	}
	b, _ := json.Marshal(out)
	return string(b)
}

var (
	registryLineRe = regexp.MustCompile(`(?m)^(char\d+) = \S+ "([^"]*)"`)
	threadLineRe   = regexp.MustCompile(`(?m)^(thread\d+) = \S+ "([^"]*)"`)
	rangeRe        = regexp.MustCompile(`range:(\d+)-(\d+)`)
	chapterRangeRe = regexp.MustCompile(`chapters (\d+)-(\d+)`)
	parentTitleRe  = regexp.MustCompile(`(?m)^Parent beat to expand: \S+ "([^"]*)"`)
	recapThreadRe  = regexp.MustCompile(`(?m)^(thread\d+) = \S+ chapter \d+ status \S+ quote "((?:[^"\\]|\\.)*)"`)
)

func parseRange(task string) (int, int) {
	if m := rangeRe.FindAllStringSubmatch(task, -1); len(m) > 0 {
		lo, _ := strconv.Atoi(m[len(m)-1][1])
		hi, _ := strconv.Atoi(m[len(m)-1][2])
		return lo, hi
	}
	if m := chapterRangeRe.FindStringSubmatch(task); m != nil {
		lo, _ := strconv.Atoi(m[1])
		hi, _ := strconv.Atoi(m[2])
		return lo, hi
	}
	return 0, 0
}

func registryByName(task string) map[string]string {
	out := map[string]string{}
	for _, m := range registryLineRe.FindAllStringSubmatch(task, -1) {
		if name, err := strconv.Unquote(`"` + m[2] + `"`); err == nil {
			out[name] = m[1]
		} else {
			out[m[2]] = m[1]
		}
	}
	return out
}

func threadRegistryByTitle(task string) map[string]string {
	out := map[string]string{}
	for _, m := range threadLineRe.FindAllStringSubmatch(task, -1) {
		out[m[2]] = m[1]
	}
	return out
}

type detailBeatOut struct {
	Key               string   `json:"key"`
	Title             string   `json:"title"`
	Kind              string   `json:"kind"`
	Importance        string   `json:"importance"`
	Chapter           int      `json:"chapter"`
	RevealChapter     int      `json:"reveal_chapter"`
	ChronologyChapter int      `json:"chronology_chapter"`
	CharacterRefs     []string `json:"character_refs"`
	ThreadRefs        []string `json:"thread_refs"`
	Quote             string   `json:"quote"`
	Before            string   `json:"before"`
	After             string   `json:"after"`
}

func marshalDetail(beat *detailBeatOut) string {
	out := map[string]any{
		"beats":          []detailBeatOut{},
		"events":         []any{},
		"thread_links":   []any{},
		"thread_updates": []any{},
	}
	if beat != nil {
		out["beats"] = []detailBeatOut{*beat}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func detailCandidate(story *StorySpec, source, task string) string {
	if story == nil {
		return marshalDetail(nil)
	}
	lo, hi := parseRange(task)
	byName := registryByName(task)
	byThreadTitle := threadRegistryByTitle(task)

	resolveNames := func(names []string) ([]string, bool) {
		refs := []string{}
		for _, entry := range names {
			found := ""
			for _, variant := range strings.Split(entry, "|") {
				if ref, ok := byName[variant]; ok {
					found = ref
					break
				}
			}
			if found == "" {
				return nil, false
			}
			refs = append(refs, found)
		}
		return refs, true
	}
	resolveThreads := func(titles []string) ([]string, bool) {
		refs := []string{}
		for _, title := range titles {
			ref, ok := byThreadTitle[title]
			if !ok {
				return nil, false
			}
			refs = append(refs, ref)
		}
		return refs, true
	}
	inRange := func(ch int) bool { return lo == 0 || (ch >= lo && ch <= hi) }

	// 1. Parent-beat expansion: emit the spec beat with that title.
	if m := parentTitleRe.FindStringSubmatch(task); m != nil && m[1] != "" {
		if beat, ok := story.BeatByTitle(m[1]); ok && inRange(beat.Chapter) && inSource(source, beat.Quote) {
			var names []string
			for _, ck := range beat.CharacterKeys {
				if p, ok := story.PersonByKey(ck); ok {
					names = append(names, strings.Join(p.Names(), "|"))
				}
			}
			var titles []string
			for _, tk := range beat.ThreadKeys {
				if t, ok := story.ThreadByKey(tk); ok {
					titles = append(titles, t.Title)
				}
			}
			if charRefs, ok1 := resolveNames(names); ok1 {
				if threadRefs, ok2 := resolveThreads(titles); ok2 {
					return marshalDetail(&detailBeatOut{
						Key: "db1", Title: beat.Title + " (detail)", Kind: beat.Kind, Importance: "major",
						Chapter: beat.Chapter, RevealChapter: beat.Reveal, ChronologyChapter: 0,
						CharacterRefs: charRefs, ThreadRefs: threadRefs, Quote: beat.Quote,
					})
				}
			}
		}
	}
	// 2. Explicit chapter facts.
	for _, fact := range story.DetailFacts {
		if !inRange(fact.Chapter) || !inSource(source, fact.Quote) {
			continue
		}
		charRefs, ok1 := resolveNames(fact.Characters)
		threadRefs, ok2 := resolveThreads(fact.Threads)
		if ok1 && ok2 {
			return marshalDetail(&detailBeatOut{
				Key: "db1", Title: fact.Title, Kind: fact.Kind, Importance: "major",
				Chapter: fact.Chapter, RevealChapter: fact.Chapter, ChronologyChapter: 0,
				CharacterRefs: charRefs, ThreadRefs: threadRefs, Quote: fact.Quote,
			})
		}
	}
	// 3. Generic fallback: first person sentence inside the range
	// whose name the registry knows.
	whole := story.RevealQuote != "" && strings.Contains(source, story.RevealQuote)
	for _, p := range story.Persons {
		_, firstQuote, firstChapter, _ := personView(p, whole)
		if !inRange(firstChapter) || !inSource(source, firstQuote) {
			continue
		}
		charRefs, ok := resolveNames([]string{strings.Join(p.Names(), "|")})
		if !ok {
			continue
		}
		name, _, _, _ := personView(p, whole)
		return marshalDetail(&detailBeatOut{
			Key: "db1", Title: name + " in chapter " + strconv.Itoa(firstChapter), Kind: "introduction", Importance: "supporting",
			Chapter: firstChapter, RevealChapter: firstChapter, ChronologyChapter: 0,
			CharacterRefs: charRefs, ThreadRefs: []string{}, Quote: firstQuote,
		})
	}
	return marshalDetail(nil)
}

func scenesCandidate(story *StorySpec, source, task string) string {
	type partOut struct {
		CharacterRef string `json:"character_ref"`
		Role         string `json:"role"`
	}
	type sceneOut struct {
		Key          string    `json:"key"`
		Location     string    `json:"location"`
		StartQuote   string    `json:"start_quote"`
		StartChapter int       `json:"start_chapter"`
		StartBefore  string    `json:"start_before"`
		StartAfter   string    `json:"start_after"`
		EndQuote     string    `json:"end_quote"`
		EndChapter   int       `json:"end_chapter"`
		EndBefore    string    `json:"end_before"`
		EndAfter     string    `json:"end_after"`
		Participants []partOut `json:"participants"`
	}
	out := struct {
		Scenes    []sceneOut `json:"scenes"`
		Relations []any      `json:"relations"`
	}{Scenes: []sceneOut{}, Relations: []any{}}
	if story == nil {
		b, _ := json.Marshal(out)
		return string(b)
	}
	lo, hi := parseRange(task)
	byName := registryByName(task)
	inRange := func(ch int) bool { return lo == 0 || (ch >= lo && ch <= hi) }
	for i, fact := range story.Scenes {
		if !inRange(fact.StartChapter) || !inRange(fact.EndChapter) ||
			!inSource(source, fact.StartQuote) || !inSource(source, fact.EndQuote) {
			continue
		}
		so := sceneOut{
			Key: fmt.Sprintf("s%d", i+1), Location: fact.Location,
			StartQuote: fact.StartQuote, StartChapter: fact.StartChapter,
			EndQuote: fact.EndQuote, EndChapter: fact.EndChapter,
			Participants: []partOut{},
		}
		ok := true
		for _, part := range fact.Participants {
			found := ""
			for _, variant := range part.Names {
				if ref, exists := byName[variant]; exists {
					found = ref
					break
				}
			}
			if found == "" {
				ok = false
				break
			}
			so.Participants = append(so.Participants, partOut{CharacterRef: found, Role: part.Role})
		}
		if !ok {
			continue
		}
		out.Scenes = append(out.Scenes, so)
		break
	}
	b, _ := json.Marshal(out)
	return string(b)
}

type recapStatementOut struct {
	Text          string   `json:"text"`
	Quote         string   `json:"quote"`
	Chapter       int      `json:"chapter"`
	Before        string   `json:"before"`
	After         string   `json:"after"`
	CharacterRefs []string `json:"character_refs"`
	ThreadRefs    []string `json:"thread_refs"`
	BeatRefs      []string `json:"beat_refs"`
}

func recapCandidate(story *StorySpec, source, task string) string {
	out := struct {
		RecentEvents    []recapStatementOut `json:"recent_events"`
		LastAppearances []recapStatementOut `json:"last_appearances"`
		OpenThreads     []recapStatementOut `json:"open_threads"`
	}{
		RecentEvents: []recapStatementOut{}, LastAppearances: []recapStatementOut{}, OpenThreads: []recapStatementOut{},
	}
	if story == nil {
		b, _ := json.Marshal(out)
		return string(b)
	}
	byName := registryByName(task)
	// Thread refs in a recap task are keyed by their evidence quote.
	threadRefByQuote := map[string]string{}
	for _, m := range recapThreadRe.FindAllStringSubmatch(task, -1) {
		if q, err := strconv.Unquote(`"` + m[2] + `"`); err == nil {
			threadRefByQuote[q] = m[1]
		}
	}
	charRefsFor := func(keys []string) []string {
		refs := []string{}
		for _, key := range keys {
			p, ok := story.PersonByKey(key)
			if !ok {
				continue
			}
			for _, variant := range p.Names() {
				if ref, exists := byName[variant]; exists {
					refs = append(refs, ref)
					break
				}
			}
		}
		return refs
	}
	statement := func(quote string, chapter int, charKeys []string, threadQuote string) recapStatementOut {
		st := recapStatementOut{
			Text: quote, Quote: quote, Chapter: chapter,
			CharacterRefs: charRefsFor(charKeys), ThreadRefs: []string{}, BeatRefs: []string{},
		}
		if threadQuote != "" {
			if ref, ok := threadRefByQuote[threadQuote]; ok {
				st.ThreadRefs = append(st.ThreadRefs, ref)
			}
		}
		return st
	}

	// Recent events: the latest spec beat present in the source.
	maxCh := maxChapterInSource(source)
	var recent *BeatSpec
	for i := range story.Beats {
		b := story.Beats[i]
		if inSource(source, b.Quote) && (maxCh == 0 || b.Chapter <= maxCh) && (recent == nil || b.Chapter > recent.Chapter) {
			bb := b
			recent = &bb
		}
	}
	if recent != nil {
		tq := ""
		if len(recent.ThreadKeys) > 0 {
			if t, ok := story.ThreadByKey(recent.ThreadKeys[0]); ok {
				tq = t.Quote
			}
		}
		out.RecentEvents = append(out.RecentEvents, statement(recent.Quote, recent.Chapter, recent.CharacterKeys, tq))
	}
	// Last appearances: first person (story order) present in source.
	for _, p := range story.Persons {
		whole := story.RevealQuote != "" && strings.Contains(source, story.RevealQuote)
		_, firstQuote, firstChapter, _ := personView(p, whole)
		if inSource(source, firstQuote) && len(charRefsFor([]string{p.Key})) > 0 {
			out.LastAppearances = append(out.LastAppearances, statement(firstQuote, firstChapter, []string{p.Key}, ""))
			break
		}
	}
	// Open threads: first spec thread present in the source.
	for _, t := range story.Threads {
		if inSource(source, t.Quote) && (maxCh == 0 || t.Chapter <= maxCh) {
			out.OpenThreads = append(out.OpenThreads, statement(t.Quote, t.Chapter, recentCharsForThread(story, t), t.Quote))
			break
		}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func recentCharsForThread(story *StorySpec, t ThreadSpec) []string {
	// Characters of the first beat citing this thread, if any.
	for _, beat := range story.Beats {
		for _, tk := range beat.ThreadKeys {
			if tk == t.Key {
				return beat.CharacterKeys
			}
		}
	}
	return nil
}
