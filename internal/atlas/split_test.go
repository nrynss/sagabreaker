package atlas

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

func newSplitHarness(t *testing.T, ft http.RoundTripper, policy analysis.SplitPolicy) *harness {
	t.Helper()
	policy.Overviews = true
	h := newHarness(t, nil)
	rates, err := store.NewRates(savant.Model, 10, 2, 30)
	if err != nil {
		t.Fatal(err)
	}
	admission, err := analysis.NewAdmission(h.db, analysis.AdmissionConfig{
		Provider: savant.Config{APIKey: "fixture", Transport: ft}, Rates: rates, Slots: 4, PerMinute: 60000, Split: policy,
	})
	if err != nil {
		t.Fatal(err)
	}
	cache, err := analysis.OpenCache(t.Context(), h.db)
	if err != nil {
		t.Fatal(err)
	}
	h.stages = analysis.NewStages(h.db, admission, cache, nil)
	h.svc = New(h.db, h.stages, reader.New(h.db))
	return h
}

// sentText returns the source of a request, or "" for the final call.
func sentText(t *testing.T, body []byte) (source string, final bool) {
	t.Helper()
	var envelope struct{ Input string }
	var input struct{ Source string }
	if err := errors.Join(json.Unmarshal(body, &envelope), json.Unmarshal([]byte(envelope.Input), &input)); err != nil {
		t.Error(err)
	}
	return input.Source, strings.HasPrefix(input.Source, `{"parts":`)
}

// partReply extracts what a faithful reader of just this source would find.
// Chapters are numbered as in the whole text, as the task asks.
func partReply(t *testing.T, source string) string {
	c := candidate{Characters: []candCharacter{}, Beats: []candBeat{}, Threads: []candThread{}}
	has := func(s string) bool { return strings.Contains(source, s) }
	person := func(key, name, quote string, chapter int, aliases ...candAlias) {
		if has(quote) {
			c.Characters = append(c.Characters, candCharacter{Key: key, Name: name, FirstQuote: quote, FirstChapter: chapter,
				Unresolved: strings.HasPrefix(name, "The "), Aliases: append([]candAlias{}, aliases...)})
		}
	}
	for _, m := range []struct {
		quote   string
		chapter int
	}{
		{"Mina opened the ferry office for the first time in eleven years.", 1},
		{"Mina read the last entry aloud.", 2},
		{"Mina was the seventh.", 3},
		{"Mina rubbed the token clean on her sleeve.", 4},
	} {
		if has(m.quote) {
			person("mina", "Mina", m.quote, m.chapter)
			break
		}
	}
	person("wren", "Wren", "“Call me Wren,” she said.", 1)
	person("teo", "Teo", "“Teo is still in Reykjavík,” Mina said.", 2)
	person("girl", "The girl", "The girl ahead of her wore a school blazer with a torn pocket.", 3)
	person("lucia", "Lúcia Vale", "“My name is Lúcia Vale.", 4)
	beat := func(key, title, quote string, chapter int, who ...string) {
		if has(quote) {
			c.Beats = append(c.Beats, candBeat{Key: key, Title: title, Kind: "discovery", Chapter: chapter, RevealChapter: chapter,
				CharacterKeys: append([]string{}, who...), ThreadKeys: []string{"count"}, Quote: quote})
		}
	}
	beat("six", "The book records six", "exactly six passengers came home.", 2, "mina")
	beat("seven", "Mina remembers seven", "exactly seven passengers came home.", 3, "mina", "girl")
	beat("name", "Wren gives her name", "“My name is Lúcia Vale.", 4, "lucia")
	if len(c.Beats) > 0 {
		c.Threads = append(c.Threads, candThread{Key: "count", Title: "Who came home?", Quote: c.Beats[0].Quote, Chapter: c.Beats[0].Chapter})
	}
	return mustJSON(t, c)
}

// joinReply joins entries whose names are in the same group and keeps the
// rest, like a model that knows who everyone is.
func joinReply(t *testing.T, source string, groups ...[]string) string {
	var record struct {
		Parts []struct {
			Characters []struct{ Key, Name string }
			Beats      []struct{ Key string }
			Threads    []struct{ Key, Title string }
		}
	}
	if err := json.Unmarshal([]byte(source), &record); err != nil {
		t.Error(err)
	}
	type group struct {
		Keys  []string `json:"keys"`
		Name  string   `json:"name,omitempty"`
		Title string   `json:"title,omitempty"`
	}
	people, beats, threads := []*group{}, []string{}, []*group{}
	by := map[string]*group{}
	for _, p := range record.Parts {
		for _, c := range p.Characters {
			id := c.Name
			for _, g := range groups {
				if slices.Contains(g, c.Name) {
					id = g[0]
				}
			}
			if by[id] == nil {
				by[id] = &group{Name: id}
				people = append(people, by[id])
			}
			by[id].Keys = append(by[id].Keys, c.Key)
		}
		for _, b := range p.Beats {
			beats = append(beats, b.Key)
		}
		for _, th := range p.Threads {
			if len(threads) == 0 {
				threads = append(threads, &group{Title: th.Title})
			}
			threads[0].Keys = append(threads[0].Keys, th.Key)
		}
	}
	slices.Reverse(beats) // Telling order is not the model's to decide.
	raw, err := json.Marshal(map[string]any{"characters": people, "beats": beats, "threads": threads})
	if err != nil {
		t.Error(err)
	}
	return string(raw)
}

func splitHandler(t *testing.T, groups ...[]string) func(int, []byte) string {
	return func(_ int, body []byte) string {
		source, final := sentText(t, body)
		if final {
			return joinReply(t, source, groups...)
		}
		return partReply(t, source)
	}
}

// checkOpens follows every passage of an overview back into the source.
func checkOpens(t *testing.T, ov Overview) {
	t.Helper()
	src := string(bellSource(t))
	open := func(p *evidence.Passage) {
		t.Helper()
		if p == nil {
			t.Fatal("missing passage")
		}
		text := src[p.Original.Start:p.Original.End]
		heading := strings.Index(src, "Chapter "+string(rune('0'+p.Chapter))+".")
		next := strings.Index(src, "Chapter "+string(rune('1'+p.Chapter))+".")
		if next < 0 {
			next = len(src)
		}
		if text != p.Highlight || p.Original.Start < heading || p.Original.End > next {
			t.Fatalf("%q in chapter %d opens %q", p.Highlight, p.Chapter, text)
		}
	}
	for _, c := range ov.Characters {
		open(c.FirstPassage)
		for _, a := range c.Aliases {
			open(a.Passage)
		}
	}
	for _, b := range ov.Beats {
		open(b.Passage)
	}
	for _, th := range ov.Threads {
		open(th.Passage)
	}
}

func TestSplitOverview(t *testing.T) {
	for parts, tokens := range map[int]int{2: 400, 3: 314, 4: 1} {
		ft := &fakeTransport{handler: splitHandler(t, []string{"Lúcia Vale", "Wren", "The girl"})}
		h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: tokens})
		_, id, session := h.book(t, "reader", bellSource(t))
		if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil {
			t.Fatalf("%d parts: %v", parts, err)
		}
		if ft.count() != parts+1 {
			t.Fatalf("%d parts took %d calls", parts, ft.count())
		}
		ov, err := h.svc.Get(t.Context(), "reader", id, 0)
		if err != nil {
			t.Fatal(err)
		}
		checkOpens(t, ov)
		lucia, ok := findChar(ov, "Lúcia Vale")
		if !ok || len(ov.Characters) != 3 {
			t.Fatalf("%d parts: characters %+v", parts, ov.Characters)
		}
		var aliases []string
		for _, a := range lucia.Aliases {
			aliases = append(aliases, a.Name)
		}
		if lucia.FirstPassage.Chapter != 1 || !slices.Contains(aliases, "Wren") || !slices.Contains(aliases, "The girl") {
			t.Fatalf("%d parts: %+v aliases %v", parts, lucia, aliases)
		}
		if len(ov.Beats) != 3 || len(ov.Threads) != 1 {
			t.Fatalf("%d parts: %d beats, %d threads", parts, len(ov.Beats), len(ov.Threads))
		}
		for i, b := range ov.Beats {
			if b.Passage.Chapter != i+2 {
				t.Fatalf("beat %d is from chapter %d", i, b.Passage.Chapter)
			}
		}
		// Opening it again is free.
		if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil || ft.count() != parts+1 {
			t.Fatalf("second run: %v after %d calls", err, ft.count())
		}
		scope, err := h.db.Scope(t.Context(), "reader", session)
		if err != nil {
			t.Fatal(err)
		}
		stages, err := analysis.NewDetailService(h.db, nil).StageStatuses(t.Context(), "reader", id, scope)
		if err != nil {
			t.Fatal(err)
		}
		for _, st := range stages {
			if st.Stage == analysis.OverviewPartStage {
				t.Fatal("parts are listed as a stage of their own")
			}
			if st.Stage == StageName && (st.Status != store.StageCommitted || len(st.Parts) != parts) {
				t.Fatalf("overview status %+v", st)
			}
		}
	}
}

// Under a reading limit, joining two people without a shared name would tell
// the reader something their chapters do not.
func TestSplitOverviewKeepsReadingLimit(t *testing.T) {
	ft := &fakeTransport{handler: splitHandler(t, []string{"Wren", "The girl"})}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 1})
	work, id, _ := h.book(t, "reader", bellSource(t))
	session := h.sessionThrough(t, "reader", work, 3)
	if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil {
		t.Fatal(err)
	}
	for i := range ft.count() {
		if b := ft.body(i); strings.Contains(b, "Lúcia") || strings.Contains(b, "margin") {
			t.Fatal("text past the limit was sent")
		}
	}
	ov, err := h.svc.Get(t.Context(), "reader", id, 3)
	if err != nil {
		t.Fatal(err)
	}
	checkOpens(t, ov)
	wren, ok := findChar(ov, "Wren")
	if _, girl := findChar(ov, "The girl"); !ok || !girl || len(wren.Aliases) != 0 {
		t.Fatalf("people were joined: %+v", ov.Characters)
	}
	// Mina is in every part under one name, and is one person.
	if _, ok := findChar(ov, "Mina"); !ok || len(ov.Characters) != 4 {
		t.Fatalf("characters %+v", ov.Characters)
	}
}

func TestSplitOverviewRepeatsOnlyFailedPart(t *testing.T) {
	var broken atomic.Bool
	broken.Store(true)
	good := splitHandler(t, []string{"Lúcia Vale", "Wren", "The girl"})
	ft := &fakeTransport{handler: func(n int, body []byte) string {
		if source, final := sentText(t, body); !final && broken.Load() && strings.Contains(source, "exactly seven") {
			return "not json"
		}
		return good(n, body)
	}}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 1})
	_, id, session := h.book(t, "reader", bellSource(t))
	_, err := h.svc.Run(t.Context(), "reader", id, session)
	if err == nil || !strings.Contains(err.Error(), "chapters 3 to 3") {
		t.Fatalf("err = %v", err)
	}
	if _, err := h.svc.Get(t.Context(), "reader", id, 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a partial overview was published: %v", err)
	}
	scope, err := h.db.Scope(t.Context(), "reader", session)
	if err != nil {
		t.Fatal(err)
	}
	stages, err := analysis.NewDetailService(h.db, nil).StageStatuses(t.Context(), "reader", id, scope)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(stages, func(s analysis.StageStatus) bool { return s.Stage == StageName })
	if st := stages[i]; st.Status != store.StageFailed || len(st.Parts) != 4 || st.Parts[2].Status != store.StageFailed || st.Parts[3].Status != store.StageCommitted {
		t.Fatalf("status %+v", stages[i])
	}
	before := ft.count()
	broken.Store(false)
	if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil {
		t.Fatal(err)
	}
	if n := ft.count() - before; n != 2 {
		t.Fatalf("retry made %d calls, want the failed part and the final call", n)
	}
	var open int
	if err := h.db.DB().Reader().QueryRow(`SELECT count(*) FROM inference_charges WHERE actual IS NULL`).Scan(&open); err != nil || open != 0 {
		t.Fatalf("%d charges left open: %v", open, err)
	}
}

func TestSplitOverviewCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	ft := &fakeTransport{handler: func(_ int, body []byte) string {
		if _, final := sentText(t, body); final {
			t.Error("combined a cancelled run")
		}
		cancel()
		return "not json"
	}}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 1})
	_, id, session := h.book(t, "reader", bellSource(t))
	if _, err := h.svc.Run(ctx, "reader", id, session); err == nil {
		t.Fatal("cancelled run succeeded")
	}
	var open int
	if err := h.db.DB().Reader().QueryRow(`SELECT count(*) FROM inference_charges WHERE actual IS NULL AND ref LIKE 'hold_%'`).Scan(&open); err != nil || open != 0 {
		t.Fatalf("%d holds left open: %v", open, err)
	}
}

func TestFittingOverviewUsesOneCall(t *testing.T) {
	ft := &fakeTransport{handler: bellHandler(t)}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 100_000, PartTokens: 1})
	_, id, session := h.book(t, "reader", bellSource(t))
	if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil || ft.count() != 1 {
		t.Fatalf("%v after %d calls", err, ft.count())
	}
}

func TestCombineRejectsUnknownKeys(t *testing.T) {
	for _, raw := range []string{
		`{"characters":[{"keys":["p9c9"],"name":"X"}],"beats":[],"threads":[]}`,
		`{"characters":[],"beats":["p9b9"],"threads":[]}`,
		`{"characters":[],"beats":[],"threads":[{"keys":["p9t9"],"title":"X"}]}`,
		`{"characters":[]}`, `nonsense`,
	} {
		if out, err := combine(nil, true, []byte(raw)); err == nil || !bytes.Equal(out, nil) {
			t.Fatalf("%s: accepted as %s", raw, out)
		}
	}
}

// A model-written name that no part recorded never reaches the reader.
func TestCombineShowsOnlyRecordedNames(t *testing.T) {
	records := []partRecord{{candidate: candidate{Characters: []candCharacter{{Key: "p1c1", Name: "Wren", FirstQuote: "“Call me Wren,” she said.", FirstChapter: 1}}}}}
	raw, err := combine(records, true, []byte(`{"characters":[{"keys":["p1c1"],"name":"Lúcia Vale"}],"beats":[],"threads":[]}`))
	if err != nil || bytes.Contains(raw, []byte("Lúcia")) || !bytes.Contains(raw, []byte(`"Wren"`)) {
		t.Fatalf("%s %v", raw, err)
	}
}

// Detail about chosen chapters of a long text sends the part holding them.
func TestDetailSendsOnePartOfLongText(t *testing.T) {
	overview := splitHandler(t, []string{"Lúcia Vale", "Wren", "The girl"})
	ft := &fakeTransport{handler: func(n int, body []byte) string {
		if bytes.Contains(body, []byte("Extract finer story detail")) {
			return `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
		}
		return overview(n, body)
	}}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 400})
	_, id, session := h.book(t, "reader", bellSource(t))
	if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil {
		t.Fatal(err)
	}
	before := ft.count()
	_, err := h.svc.RunDetail(t.Context(), "reader", id, session, DetailRequest{RangeLo: 3, RangeHi: 3})
	if ft.count() != before+1 {
		t.Fatalf("%d calls: %v", ft.count()-before, err)
	}
	source, _ := sentText(t, []byte(ft.body(before)))
	if strings.Contains(source, "green coat") || !strings.Contains(source, "exactly seven") {
		t.Fatal("wrong part sent")
	}
	// Chapters of different parts cannot be sent together.
	if _, err := h.svc.RunDetail(t.Context(), "reader", id, session, DetailRequest{RangeLo: 2, RangeHi: 3}); !errors.Is(err, savant.ErrOversize) || ft.count() != before+1 {
		t.Fatalf("range across parts: %v", err)
	}
}

// meeting answers each part only once all of them have arrived.
type meeting struct {
	next    http.RoundTripper
	parts   int32
	arrived atomic.Int32
	all     chan struct{}
}

func (m *meeting) RoundTrip(r *http.Request) (*http.Response, error) {
	n := m.arrived.Add(1)
	if n == m.parts {
		close(m.all)
	}
	if n <= m.parts {
		select {
		case <-m.all:
		case <-time.After(5 * time.Second):
			return nil, errors.New("parts were sent one at a time")
		}
	}
	return m.next.RoundTrip(r)
}

func TestPartsAreReadTogether(t *testing.T) {
	m := &meeting{next: &fakeTransport{handler: splitHandler(t)}, parts: 3, all: make(chan struct{})}
	h := newSplitHarness(t, m, analysis.SplitPolicy{CallTokens: 1, PartTokens: 314})
	_, id, session := h.book(t, "reader", bellSource(t))
	if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil {
		t.Fatal(err)
	}
	if n := m.arrived.Load(); n != 4 {
		t.Fatalf("%d calls", n)
	}
}

// Overviews in parts are off in the app. A text that is really too long is
// refused before any call, with the reason recorded.
func TestOversizeOverviewIsRefusedWithoutCalls(t *testing.T) {
	ft := &fakeTransport{handler: func(int, []byte) string { t.Error("a call was sent"); return "" }}
	h := newHarness(t, ft)
	long := "Chapter 1. One\n\n" + strings.Repeat("words go on. ", savant.ContextTokens*savant.LatinBytesPerToken/26) +
		"\n\nChapter 2. Two\n\n" + strings.Repeat("words go on. ", savant.ContextTokens*savant.LatinBytesPerToken/26)
	_, id, session := h.book(t, "reader", []byte(long))
	if _, err := h.svc.Run(t.Context(), "reader", id, session); !errors.Is(err, savant.ErrOversize) || ft.count() != 0 {
		t.Fatalf("%v after %d calls", err, ft.count())
	}
}
