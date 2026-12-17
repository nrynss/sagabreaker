package atlas

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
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
	person("lucia", "Lúcia Vale", "“My name is Lúcia Vale.", 4,
		candAlias{Name: "Wren", Context: "the name Mina knew her by", Quote: "Wren nodded.", Chapter: 4})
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
		ft := &fakeTransport{handler: splitHandler(t, []string{"Lúcia Vale", "Wren"})}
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
		// "The girl" is a description, not a name, so she stays separate.
		if !ok || len(ov.Characters) != 4 {
			t.Fatalf("%d parts: characters %+v", parts, ov.Characters)
		}
		var aliases []string
		for _, a := range lucia.Aliases {
			aliases = append(aliases, a.Name)
		}
		if lucia.FirstPassage.Chapter != 1 || !slices.Contains(aliases, "Wren") {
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

// A shared title is not a shared identity: two captains stay two people.
func TestCombineRejectsSharedTitleOnly(t *testing.T) {
	records := []partRecord{
		{candidate: candidate{Characters: []candCharacter{{
			Key: "p1c1", Name: "Ana Ruiz", FirstChapter: 1,
			FirstQuote: "Captain Ana Ruiz locked the harbour office at dawn.",
			Aliases:    []candAlias{{Name: "Captain", Quote: "Captain Ana Ruiz locked the harbour office at dawn.", Chapter: 1}},
		}}}},
		{candidate: candidate{Characters: []candCharacter{{
			Key: "p2c1", Name: "Tomas Vale", FirstChapter: 2,
			FirstQuote: "Captain Tomas Vale mended the harbour nets by the pier.",
			Aliases:    []candAlias{{Name: "Captain", Quote: "Captain Tomas Vale mended the harbour nets by the pier.", Chapter: 2}},
		}}}},
	}
	raw, err := combine(records, false, []byte(`{"characters":[{"keys":["p1c1","p2c1"],"name":"Captain"}],"beats":[],"threads":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	var out candidate
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Characters) != 2 || out.Characters[0].Name != "Ana Ruiz" || out.Characters[1].Name != "Tomas Vale" {
		t.Fatalf("a shared title merged two people: %+v", out.Characters)
	}
}

// The whole work being open does not make a shared title a shared identity.
func TestCombineWholeWorkStillRejectsSharedTitle(t *testing.T) {
	records := []partRecord{
		{candidate: candidate{Characters: []candCharacter{{
			Key: "p1c1", Name: "Ana Ruiz", FirstChapter: 1, FirstQuote: "Captain Ana Ruiz locked the office.",
			Aliases: []candAlias{{Name: "Captain", Quote: "Captain Ana Ruiz locked the office.", Chapter: 1}},
		}}}},
		{candidate: candidate{Characters: []candCharacter{{
			Key: "p2c1", Name: "Tomas Vale", FirstChapter: 2, FirstQuote: "Captain Tomas Vale mended the nets.",
			Aliases: []candAlias{{Name: "Captain", Quote: "Captain Tomas Vale mended the nets.", Chapter: 2}},
		}}}},
	}
	raw, err := combine(records, true, []byte(`{"characters":[{"keys":["p1c1","p2c1"],"name":"Captain"}],"beats":[],"threads":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	var out candidate
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Characters) != 2 {
		t.Fatalf("whole-work combine merged two captains: %+v", out.Characters)
	}
}

// Two entries that already resolved to the same stable cast ID are one person,
// even when their recorded names share nothing.
func TestCombineSameCastRefJoinsAcrossParts(t *testing.T) {
	records := []partRecord{
		{candidate: candidate{Characters: []candCharacter{{Key: "p1c1", Name: "Captain", FirstChapter: 1, FirstQuote: "Captain spoke."}}},
			cast: map[string]string{"p1c1": "char_stable"}},
		{candidate: candidate{Characters: []candCharacter{{Key: "p2c1", Name: "Skipper", FirstChapter: 2, FirstQuote: "Skipper spoke."}}},
			cast: map[string]string{"p2c1": "char_stable"}},
	}
	raw, err := combine(records, true, []byte(`{"characters":[{"keys":["p1c1","p2c1"],"name":"Captain"}],"beats":[],"threads":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	var out candidate
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Characters) != 1 {
		t.Fatalf("same cast ID stayed apart: %+v", out.Characters)
	}
	// Without the shared cast ID the same pair stays apart.
	delete(records[1].cast, "p2c1")
	raw, err = combine(records, true, []byte(`{"characters":[{"keys":["p1c1","p2c1"],"name":"Captain"}],"beats":[],"threads":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Characters) != 2 {
		t.Fatalf("no shared name or cast ID merged: %+v", out.Characters)
	}
}

// A character whose only recorded name is a title is displayed under a
// personal name from its aliases.
func TestCombineShowsNameNotTitle(t *testing.T) {
	records := []partRecord{{candidate: candidate{Characters: []candCharacter{{
		Key: "p1c1", Name: "Captain", FirstChapter: 1, FirstQuote: "Captain Ana Ruiz locked the office.",
		Aliases: []candAlias{{Name: "Ana Ruiz", Quote: "Captain Ana Ruiz locked the office.", Chapter: 1}},
	}}}}}
	raw, err := combine(records, false, []byte(`{"characters":[{"keys":["p1c1"],"name":"Captain"}],"beats":[],"threads":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	var out candidate
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Characters) != 1 || out.Characters[0].Name != "Ana Ruiz" {
		t.Fatalf("title shown as the character's name: %+v", out.Characters)
	}
}

// A name recorded as an alias in one part and as the name in another is one
// person; the merge is made through the alias, not the display name.
func TestCombineJoinsAliasAcrossParts(t *testing.T) {
	records := []partRecord{
		{candidate: candidate{Characters: []candCharacter{{
			Key: "p1c1", Name: "Wren", FirstChapter: 1, FirstQuote: "“Call me Wren,” she said.",
		}}}},
		{candidate: candidate{Characters: []candCharacter{{
			Key: "p2c1", Name: "Lúcia Vale", FirstChapter: 4, FirstQuote: "“My name is Lúcia Vale.",
			Aliases: []candAlias{{Name: "Wren", Quote: "“Call me Wren,” she said.", Chapter: 1}},
		}}}},
	}
	raw, err := combine(records, false, []byte(`{"characters":[{"keys":["p1c1","p2c1"],"name":"Lúcia Vale"}],"beats":[],"threads":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	var out candidate
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Characters) != 1 || out.Characters[0].Name != "Lúcia Vale" {
		t.Fatalf("alias across parts not joined: %+v", out.Characters)
	}
	found := false
	for _, a := range out.Characters[0].Aliases {
		if a.Name == "Wren" {
			found = true
		}
	}
	if !found {
		t.Fatalf("joined character lost the alias: %+v", out.Characters[0])
	}
}

// A chain of names (Wren, Wren Vale, Vale) must not merge its ends.
func TestCombineDoesNotChainNames(t *testing.T) {
	records := []partRecord{
		{candidate: candidate{Characters: []candCharacter{{Key: "p1c1", Name: "Wren", FirstChapter: 1, FirstQuote: "“Call me Wren,” she said."}}}},
		{candidate: candidate{Characters: []candCharacter{{Key: "p2c1", Name: "Wren Vale", FirstChapter: 2, FirstQuote: "Wren Vale nodded.",
			Aliases: []candAlias{{Name: "Wren", Quote: "Wren Vale nodded.", Chapter: 2}, {Name: "Vale", Quote: "Wren Vale nodded.", Chapter: 2}}}}}},
		{candidate: candidate{Characters: []candCharacter{{Key: "p3c1", Name: "Vale", FirstChapter: 3, FirstQuote: "Vale turned away."}}}},
	}
	raw, err := combine(records, false, []byte(`{"characters":[{"keys":["p1c1","p2c1","p3c1"],"name":"Wren Vale"}],"beats":[],"threads":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	var out candidate
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Characters) != 2 {
		t.Fatalf("a chain of names merged its ends: %+v", out.Characters)
	}
}

// Detail about chosen chapters of a long text sends the part holding them.
func TestDetailSendsOnePartOfLongText(t *testing.T) {
	overview := splitHandler(t, []string{"Lúcia Vale", "Wren"})
	quotes := map[int]string{
		1: "At low tide, Mina opened the ferry office for the first time in eleven years.",
		2: "Wren lifted the book to the light.",
		3: "Eleven years earlier, Mina had been small enough to sit on the ferryman’s tool chest.",
		4: "Back in the office, Mina rubbed the token clean on her sleeve.",
	}
	rangeIn := regexp.MustCompile(`chapters (\d+)-(\d+) only`)
	ft := &fakeTransport{handler: func(n int, body []byte) string {
		if !bytes.Contains(body, []byte("Extract finer story detail")) {
			return overview(n, body)
		}
		m := rangeIn.FindSubmatch(body)
		if m == nil {
			t.Error("detail request has no range")
			return "not json"
		}
		lo, _ := strconv.Atoi(string(m[1]))
		return mustJSONDetail(t, candDetail{
			Beats: []candDetailBeat{{
				Key: "db" + strconv.Itoa(lo), Title: "Detail of chapter " + strconv.Itoa(lo), Kind: "discovery",
				Importance: "major", Chapter: lo, RevealChapter: lo, ChronologyChapter: 0,
				CharacterRefs: []string{}, ThreadRefs: []string{}, Quote: quotes[lo],
			}},
			Events: []candDetailEvent{}, ThreadLinks: []candThreadLink{}, ThreadUpdates: []candThreadUpdate{},
		})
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
	// A range across parts is read in parts, one call each.
	before = ft.count()
	if _, err := h.svc.RunDetail(t.Context(), "reader", id, session, DetailRequest{RangeLo: 2, RangeHi: 3}); err != nil {
		t.Fatalf("range across parts: %v", err)
	}
	if n := ft.count() - before; n != 2 {
		t.Fatalf("range across parts made %d calls, want 2", n)
	}
}

// scenesPartHandler answers one scenes call with the scenes and relations of
// that part only, as a faithful reader limited to it would.
func scenesPartHandler(t *testing.T) func(int, []byte) string {
	t.Helper()
	whole := wholeScenesCandidate()
	rangeIn := regexp.MustCompile(`chapters (\d+)-(\d+) only`)
	overview := splitHandler(t)
	return func(call int, body []byte) string {
		if !bytes.Contains(body, []byte("Extract ordered scenes")) {
			return overview(call, body)
		}
		m := rangeIn.FindSubmatch(body)
		if m == nil {
			t.Error("scenes request has no range")
			return "not json"
		}
		lo, _ := strconv.Atoi(string(m[1]))
		hi, _ := strconv.Atoi(string(m[2]))
		out := candScenes{Scenes: []candScene{}, Relations: []candRelation{}}
		kept := map[string]bool{}
		for _, sc := range whole.Scenes {
			if sc.StartChapter >= lo && sc.EndChapter <= hi {
				out.Scenes = append(out.Scenes, sc)
				kept[sc.Key] = true
			}
		}
		for _, r := range whole.Relations {
			if kept[r.SceneKey] {
				out.Relations = append(out.Relations, r)
			}
		}
		return mustJSONScenes(t, out)
	}
}

func TestScenesReadInParts(t *testing.T) {
	for parts, tokens := range map[int]int{2: 400, 3: 314, 4: 1} {
		ft := &fakeTransport{handler: scenesPartHandler(t)}
		h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: tokens})
		_, id, session := h.book(t, "reader", bellSource(t))
		if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil {
			t.Fatalf("%d parts: overview: %v", parts, err)
		}
		before := ft.count()
		if _, err := h.svc.RunScenes(t.Context(), "reader", id, session, ScenesRequest{RangeLo: 1, RangeHi: 4}); err != nil {
			t.Fatalf("%d parts: %v", parts, err)
		}
		if n := ft.count() - before; n != parts {
			t.Fatalf("%d parts took %d calls", parts, n)
		}
		list, err := h.svc.ListScenes(t.Context(), "reader", id, 0)
		if err != nil || len(list) != 4 {
			t.Fatalf("%d parts: scenes = %d %v", parts, len(list), err)
		}
		for i, sc := range list {
			if sc.Ordinal != i {
				t.Fatalf("%d parts: scene %d ordinal %d", parts, i, sc.Ordinal)
			}
		}
		// Opening it again is free.
		if _, err := h.svc.RunScenes(t.Context(), "reader", id, session, ScenesRequest{RangeLo: 1, RangeHi: 4}); err != nil || ft.count() != before+parts {
			t.Fatalf("%d parts: second run: %v after %d calls", parts, err, ft.count()-before)
		}
		// Parts are folded under their stage, never listed as stages of their own.
		scope, err := h.db.Scope(t.Context(), "reader", session)
		if err != nil {
			t.Fatal(err)
		}
		stages, err := analysis.NewDetailService(h.db, nil).StageStatuses(t.Context(), "reader", id, scope)
		if err != nil {
			t.Fatal(err)
		}
		for _, st := range stages {
			if st.Stage == ScenesPartStage {
				t.Fatalf("%d parts: part stage listed: %+v", parts, st)
			}
			if st.Stage == ScenesStageName && len(st.Parts) != parts {
				t.Fatalf("%d parts: scenes status %+v", parts, st)
			}
		}
	}
}

// A part of a long book may return scenes whose quotes resolve but whose cast
// names all fail grounding. They are kept, shown without a cast, and stored.
func TestScenesPartKeepsParticipantlessScene(t *testing.T) {
	base := scenesPartHandler(t)
	rangeIn := regexp.MustCompile(`chapters (\d+)-(\d+) only`)
	ft := &fakeTransport{handler: func(n int, body []byte) string {
		if !bytes.Contains(body, []byte("Extract ordered scenes")) {
			return base(n, body)
		}
		m := rangeIn.FindSubmatch(body)
		if m == nil {
			t.Error("scenes request has no range")
			return "not json"
		}
		lo, _ := strconv.Atoi(string(m[1]))
		if lo != 1 {
			return base(n, body)
		}
		out := candScenes{Scenes: []candScene{}, Relations: []candRelation{}}
		for _, sc := range wholeScenesCandidate().Scenes {
			if sc.StartChapter >= 1 && sc.EndChapter <= 2 {
				sc.Participants = []candParticipant{}
				out.Scenes = append(out.Scenes, sc)
			}
		}
		return mustJSONScenes(t, out)
	}}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 400})
	_, id, session := h.book(t, "reader", bellSource(t))
	if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunScenes(t.Context(), "reader", id, session, ScenesRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Scenes) != 4 {
		t.Fatalf("scenes = %d, want all four: %+v", len(res.Scenes), res.Scenes)
	}
	castless := 0
	for _, sc := range res.Scenes {
		if sc.StartChapter <= 2 {
			castless++
			if len(sc.Participants) != 0 {
				t.Fatalf("part scene gained a cast: %+v", sc)
			}
		}
	}
	if castless != 2 {
		t.Fatalf("participant-less scenes = %d, want 2", castless)
	}
}

// A part that keeps fewer than half of what it returned is reported, not
// committed silently. Its kept work stays stored, and a retry replays it.
func TestScenesThinPartAlerts(t *testing.T) {
	base := scenesPartHandler(t)
	rangeIn := regexp.MustCompile(`chapters (\d+)-(\d+) only`)
	thin := false
	ft := &fakeTransport{handler: func(n int, body []byte) string {
		if !bytes.Contains(body, []byte("Extract ordered scenes")) {
			return base(n, body)
		}
		m := rangeIn.FindSubmatch(body)
		if m == nil {
			t.Error("scenes request has no range")
			return "not json"
		}
		lo, _ := strconv.Atoi(string(m[1]))
		if lo == 1 && !thin {
			thin = true
			good := wholeScenesCandidate().Scenes[0]
			bad1, bad2 := good, good
			bad1.Key, bad2.Key = "s1b", "s1c"
			bad1.StartQuote = "No such sentence stands anywhere in this book."
			bad2.StartQuote = "Another sentence that is not in this book."
			return mustJSONScenes(t, candScenes{
				Scenes: []candScene{good, bad1, bad2}, Relations: []candRelation{},
			})
		}
		return base(n, body)
	}}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 400})
	_, id, session := h.book(t, "reader", bellSource(t))
	if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil {
		t.Fatal(err)
	}
	before := ft.count()
	_, err := h.svc.RunScenes(t.Context(), "reader", id, session, ScenesRequest{RangeLo: 1, RangeHi: 4})
	if err == nil || !strings.Contains(err.Error(), "scenes: kept 1 of 3 returned in part 1") {
		t.Fatalf("thin part err = %v", err)
	}
	if n := ft.count() - before; n != 2 {
		t.Fatalf("two parts took %d calls", n)
	}
	// The thin answer is not re-sent: a retry replays both committed parts.
	if _, err := h.svc.RunScenes(t.Context(), "reader", id, session, ScenesRequest{RangeLo: 1, RangeHi: 4}); err != nil {
		t.Fatalf("retry after alert: %v", err)
	}
	if ft.count() != before+2 {
		t.Fatalf("retry dispatched: %d calls", ft.count()-before)
	}
}

// Part reading adds stage names; it never edits the ones already committed on
// other books. A change here would move every stored cache key.
func TestPartStagesDoNotChangeBaseKeys(t *testing.T) {
	for _, tt := range []struct{ name, version, part string }{
		{StageName, StageVersion, analysis.OverviewPartStage},
		{ScenesStageName, ScenesStageVersion, ScenesPartStage},
		{BeatsStageName, BeatsStageVersion, BeatsPartStage},
		{ContinuityStageName, ContinuityStageVersion, ContinuityPartStage},
	} {
		if tt.part == tt.name || !strings.HasSuffix(tt.part, "_part") {
			t.Fatalf("%s part stage %q", tt.name, tt.part)
		}
		if got := PartVersion(tt.version); got != tt.version+analysis.PartsSuffix {
			t.Fatalf("%s part version %q", tt.name, got)
		}
	}
	if StageName != "overview" || StageVersion != "v3" ||
		ScenesStageName != "scenes" || ScenesStageVersion != "v1" ||
		BeatsStageName != "beats" || BeatsStageVersion != "v1" ||
		ContinuityStageName != "continuity" || ContinuityStageVersion != "v1" {
		t.Fatal("a base stage name or version moved")
	}
}

// A text that fits keeps the base stage name and version: its committed key
// must not move when part reading exists.
func TestFittingScenesKeepsBaseStage(t *testing.T) {
	ft := &fakeTransport{handler: scenesHandler(t, mustJSONScenes(t, wholeScenesCandidate()))}
	h := newHarness(t, ft)
	_, id, session := h.book(t, "reader", bellSource(t))
	if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunScenes(t.Context(), "reader", id, session, ScenesRequest{RangeLo: 1, RangeHi: 4}); err != nil {
		t.Fatal(err)
	}
	rows, err := h.db.StageJobs(t.Context(), "reader", id, 0)
	if err != nil {
		t.Fatal(err)
	}
	var base, part int
	for _, row := range rows {
		switch row.Stage {
		case ScenesStageName:
			base++
			if row.StageVersion != ScenesStageVersion || row.RangeLo != 1 || row.RangeHi != 4 {
				t.Fatalf("base row moved: %+v", row)
			}
		case ScenesPartStage:
			part++
		}
	}
	if base != 1 || part != 0 {
		t.Fatalf("fitting text made %d base and %d part rows", base, part)
	}
}

func beatsPartHandler(t *testing.T) func(int, []byte) string {
	t.Helper()
	quotes := map[int]string{
		1: "At low tide, Mina opened the ferry office for the first time in eleven years.",
		2: "Wren lifted the book to the light.",
		3: "Eleven years earlier, Mina had been small enough to sit on the ferryman’s tool chest.",
		4: "Back in the office, Mina rubbed the token clean on her sleeve.",
	}
	rangeIn := regexp.MustCompile(`chapters (\d+)-(\d+) only`)
	overview := splitHandler(t)
	return func(n int, body []byte) string {
		if !bytes.Contains(body, []byte("Extract finer story detail")) {
			return overview(n, body)
		}
		m := rangeIn.FindSubmatch(body)
		if m == nil {
			t.Error("detail request has no range")
			return "not json"
		}
		lo, _ := strconv.Atoi(string(m[1]))
		return mustJSONDetail(t, candDetail{
			Beats: []candDetailBeat{{
				Key: "db" + strconv.Itoa(lo), Title: "Detail of chapter " + strconv.Itoa(lo), Kind: "discovery",
				Importance: "major", Chapter: lo, RevealChapter: lo, ChronologyChapter: 0,
				CharacterRefs: []string{}, ThreadRefs: []string{}, Quote: quotes[lo],
			}},
			Events: []candDetailEvent{}, ThreadLinks: []candThreadLink{}, ThreadUpdates: []candThreadUpdate{},
		})
	}
}

func TestBeatsReadInParts(t *testing.T) {
	for parts, tokens := range map[int]int{2: 400, 3: 314, 4: 1} {
		ft := &fakeTransport{handler: beatsPartHandler(t)}
		h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: tokens})
		_, id, session := h.book(t, "reader", bellSource(t))
		if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil {
			t.Fatalf("%d parts: overview: %v", parts, err)
		}
		before := ft.count()
		if _, err := h.svc.RunDetail(t.Context(), "reader", id, session, DetailRequest{RangeLo: 1, RangeHi: 4}); err != nil {
			t.Fatalf("%d parts: %v", parts, err)
		}
		if n := ft.count() - before; n != parts {
			t.Fatalf("%d parts took %d calls", parts, n)
		}
		list, err := h.svc.ListDetail(t.Context(), "reader", id, 0)
		if err != nil || len(list) != parts {
			t.Fatalf("%d parts: detail = %d %v", parts, len(list), err)
		}
		if _, err := h.svc.RunDetail(t.Context(), "reader", id, session, DetailRequest{RangeLo: 1, RangeHi: 4}); err != nil || ft.count() != before+parts {
			t.Fatalf("%d parts: second run: %v after %d calls", parts, err, ft.count()-before)
		}
	}
}

func continuityPartHandler(t *testing.T) func(int, []byte) string {
	t.Helper()
	pairs := map[int][2]string{
		1: {"At low tide, Mina opened the ferry office for the first time in eleven years.", "Mina caught the woman’s elbow just before the rotten board gave way."},
		2: {"Wren lifted the book to the light.", "Mina read the last entry aloud."},
		3: {"Eleven years earlier, Mina had been small enough to sit on the ferryman’s tool chest.", "The girl reached back to help her."},
		4: {"Back in the office, Mina rubbed the token clean on her sleeve.", "My name is Lúcia Vale."},
	}
	rangeIn := regexp.MustCompile(`chapters (\d+)-(\d+) only`)
	overview := splitHandler(t)
	return func(n int, body []byte) string {
		if !bytes.Contains(body, []byte("Audit the supplied source only")) {
			return overview(n, body)
		}
		m := rangeIn.FindSubmatch(body)
		if m == nil {
			t.Error("continuity request has no range")
			return "not json"
		}
		lo, _ := strconv.Atoi(string(m[1]))
		p := pairs[lo]
		return mustJSONContinuity(t, candContinuity{Findings: []candFinding{{
			Key: "k" + strconv.Itoa(lo), Kind: "timeline", Claim: p[0],
			CharacterRefs: []string{},
			QuoteA:        p[0], ChapterA: lo,
			QuoteB: p[1], ChapterB: lo,
		}}})
	}
}

func TestContinuityReadInParts(t *testing.T) {
	for parts, tokens := range map[int]int{2: 400, 3: 314, 4: 1} {
		ft := &fakeTransport{handler: continuityPartHandler(t)}
		h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: tokens})
		_, id, session := h.book(t, "reader", bellSource(t))
		if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil {
			t.Fatalf("%d parts: overview: %v", parts, err)
		}
		before := ft.count()
		if _, err := h.svc.RunContinuity(t.Context(), "reader", id, session, ContinuityRequest{RangeLo: 1, RangeHi: 4}); err != nil {
			t.Fatalf("%d parts: %v", parts, err)
		}
		if n := ft.count() - before; n != parts {
			t.Fatalf("%d parts took %d calls", parts, n)
		}
		list, err := h.svc.ListContinuity(t.Context(), "reader", id, 0)
		if err != nil || len(list) != parts {
			t.Fatalf("%d parts: continuity = %d %v", parts, len(list), err)
		}
		for i := 1; i < len(list); i++ {
			if list[i].EvidenceA.Chapter < list[i-1].EvidenceA.Chapter {
				t.Fatalf("%d parts: continuity out of telling order: %+v", parts, list)
			}
		}
		if _, err := h.svc.RunContinuity(t.Context(), "reader", id, session, ContinuityRequest{RangeLo: 1, RangeHi: 4}); err != nil || ft.count() != before+parts {
			t.Fatalf("%d parts: second run: %v after %d calls", parts, err, ft.count()-before)
		}
	}
}

// A failed part is not cached: the retry dispatches only that part.
func TestScenesPartsRetryOnlyFailedPart(t *testing.T) {
	var broken atomic.Bool
	broken.Store(true)
	good := scenesPartHandler(t)
	ft := &fakeTransport{handler: func(call int, body []byte) string {
		if broken.Load() && bytes.Contains(body, []byte("Extract ordered scenes")) &&
			bytes.Contains(body, []byte("Wren lifted the book")) {
			return "not json"
		}
		return good(call, body)
	}}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 1})
	_, id, session := h.book(t, "reader", bellSource(t))
	if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil {
		t.Fatal(err)
	}
	before := ft.count()
	_, err := h.svc.RunScenes(t.Context(), "reader", id, session, ScenesRequest{RangeLo: 1, RangeHi: 4})
	if err == nil || !strings.Contains(err.Error(), "chapters 2 to 2") {
		t.Fatalf("err = %v", err)
	}
	if n := ft.count() - before; n != 4 {
		t.Fatalf("first run made %d calls, want every part tried", n)
	}
	before = ft.count()
	broken.Store(false)
	if _, err := h.svc.RunScenes(t.Context(), "reader", id, session, ScenesRequest{RangeLo: 1, RangeHi: 4}); err != nil {
		t.Fatal(err)
	}
	if n := ft.count() - before; n != 1 {
		t.Fatalf("retry made %d calls, want only the failed part", n)
	}
}

// Parts run one at a time, so the input gate never sees more than one of them
// in flight.
func TestScenesPartsRunOneAtATime(t *testing.T) {
	var inFlight, peak atomic.Int32
	good := scenesPartHandler(t)
	ft := &fakeTransport{handler: func(call int, body []byte) string {
		if bytes.Contains(body, []byte("Extract ordered scenes")) {
			n := inFlight.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			defer inFlight.Add(-1)
		}
		return good(call, body)
	}}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 314})
	_, id, session := h.book(t, "reader", bellSource(t))
	if _, err := h.svc.Run(t.Context(), "reader", id, session); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunScenes(t.Context(), "reader", id, session, ScenesRequest{RangeLo: 1, RangeHi: 4}); err != nil {
		t.Fatal(err)
	}
	if got := peak.Load(); got != 1 {
		t.Fatalf("%d scenes calls ran together", got)
	}
}

// A crash between a part's commit and its recording is healed from the part
// projections themselves, with no provider call.
func TestScenesHealsFromPartProjections(t *testing.T) {
	ft := &fakeTransport{handler: scenesPartHandler(t)}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 314})
	_, id, session := h.book(t, "reader", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "reader", id, session); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunScenes(ctx, "reader", id, session, ScenesRequest{RangeLo: 1, RangeHi: 4}); err != nil {
		t.Fatal(err)
	}
	calls := ft.count()
	for _, stmt := range []string{
		`DELETE FROM scenes WHERE analysis_id=?`,
		`DELETE FROM relationship_changes WHERE analysis_id=?`,
	} {
		if _, err := h.db.DB().Writer().ExecContext(ctx, stmt, id); err != nil {
			t.Fatal(err)
		}
	}
	if stored, err := h.db.Scenes(ctx, "reader", id, 0); err != nil || len(stored.Scenes) != 0 {
		t.Fatalf("setup: rows not lost: %+v %v", stored, err)
	}
	list, err := h.svc.ListScenes(ctx, "reader", id, 0)
	if err != nil || len(list) != 4 {
		t.Fatalf("healed %d scenes: %v", len(list), err)
	}
	if ft.count() != calls {
		t.Fatalf("healing made %d provider calls", ft.count()-calls)
	}
}

func TestBeatsHealFromPartProjections(t *testing.T) {
	ft := &fakeTransport{handler: beatsPartHandler(t)}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 314})
	_, id, session := h.book(t, "reader", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "reader", id, session); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunDetail(ctx, "reader", id, session, DetailRequest{RangeLo: 1, RangeHi: 4}); err != nil {
		t.Fatal(err)
	}
	calls := ft.count()
	for _, table := range []string{"detail_beats", "detail_events", "beat_children", "thread_beats", "thread_status"} {
		if _, err := h.db.DB().Writer().ExecContext(ctx, `DELETE FROM `+table+` WHERE analysis_id=?`, id); err != nil {
			t.Fatal(err)
		}
	}
	list, err := h.svc.ListDetail(ctx, "reader", id, 0)
	if err != nil || len(list) != 3 {
		t.Fatalf("healed %d beats: %v", len(list), err)
	}
	if ft.count() != calls {
		t.Fatalf("healing made %d provider calls", ft.count()-calls)
	}
}

func TestContinuityHealsFromPartProjections(t *testing.T) {
	ft := &fakeTransport{handler: continuityPartHandler(t)}
	h := newSplitHarness(t, ft, analysis.SplitPolicy{CallTokens: 1, PartTokens: 314})
	_, id, session := h.book(t, "reader", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "reader", id, session); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunContinuity(ctx, "reader", id, session, ContinuityRequest{RangeLo: 1, RangeHi: 4}); err != nil {
		t.Fatal(err)
	}
	calls := ft.count()
	if _, err := h.db.DB().Writer().ExecContext(ctx, `DELETE FROM continuity_findings WHERE analysis_id=?`, id); err != nil {
		t.Fatal(err)
	}
	list, err := h.svc.ListContinuity(ctx, "reader", id, 0)
	if err != nil || len(list) != 3 {
		t.Fatalf("healed %d findings: %v", len(list), err)
	}
	if ft.count() != calls {
		t.Fatalf("healing made %d provider calls", ft.count()-calls)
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
