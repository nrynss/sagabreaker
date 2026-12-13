package atlas

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

// fakeTransport counts provider calls and delegates the reply text to a
// per-test handler, mirroring the T4.1 stage tests.
type fakeTransport struct {
	mu      sync.Mutex
	calls   int
	bodies  []string
	handler func(call int, body []byte) string
	raw     func(call int, body []byte) *http.Response
}

func (f *fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	f.mu.Lock()
	f.calls++
	call := f.calls
	f.bodies = append(f.bodies, string(body))
	handler := f.handler
	f.mu.Unlock()
	if f.raw != nil {
		return f.raw(call, body), nil
	}
	text := `{"characters":[],"beats":[],"threads":[]}`
	if handler != nil {
		text = handler(call, body)
	}
	return completedResponse(text), nil
}

func (f *fakeTransport) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeTransport) body(i int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bodies[i]
}

func completedResponse(text string) *http.Response {
	env := map[string]any{
		"id": "resp_local", "model": savant.Model, "status": "completed",
		"usage": map[string]any{
			"input_tokens": 100, "input_tokens_details": map[string]any{"cached_tokens": 80},
			"output_tokens": 24, "output_tokens_details": map[string]any{"reasoning_tokens": 18},
			"total_tokens": 124,
		},
		"output": []any{map[string]any{
			"type": "message", "status": "completed", "role": "assistant", "phase": "final_answer",
			"content": []any{map[string]any{"type": "output_text", "text": text}},
		}},
	}
	raw, _ := json.Marshal(env)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"req_local"}},
		Body:       io.NopCloser(strings.NewReader(string(raw))),
	}
}

type harness struct {
	db     *store.Store
	ft     *fakeTransport
	svc    *Service
	stages *analysis.Stages
}

func newHarness(t *testing.T, ft *fakeTransport) *harness {
	t.Helper()
	db, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	rates, err := store.NewRates(savant.Model, 10, 2, 30)
	if err != nil {
		t.Fatal(err)
	}
	admission, err := analysis.NewAdmission(db, analysis.AdmissionConfig{
		Provider: savant.Config{APIKey: "fixture", Transport: ft},
		Rates:    rates, Slots: 2, PerMinute: 60000,
	})
	if err != nil {
		t.Fatal(err)
	}
	cache, err := analysis.OpenCache(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	stages := analysis.NewStages(db, admission, cache, nil)
	return &harness{db: db, ft: ft, svc: New(db, stages, reader.New(db)), stages: stages}
}

func (h *harness) book(t *testing.T, owner string, source []byte) (workID, analysisID, wholeSession string) {
	t.Helper()
	ctx := t.Context()
	w, err := h.db.CreateWork(ctx, owner, "book", source)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.IndexWork(ctx, owner, w.ID); err != nil {
		t.Fatal(err)
	}
	session, err := h.db.CreateSession(ctx, owner, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	analysisID, err = h.db.CreateAnalysis(ctx, owner, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	return w.ID, analysisID, session
}

func (h *harness) sessionThrough(t *testing.T, owner, workID string, through int) string {
	t.Helper()
	ctx := t.Context()
	session, err := h.db.CreateSession(ctx, owner, workID)
	if err != nil {
		t.Fatal(err)
	}
	if through > 0 {
		if _, err := h.db.ChangeLimit(ctx, owner, session, 1, through); err != nil {
			t.Fatal(err)
		}
	}
	return session
}

func bellSource(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/stories/the-bell-book.txt")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func mustJSON(t *testing.T, c candidate) string {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func minaChar() candCharacter {
	return candCharacter{
		Key: "c1", Name: "Mina", Aliases: []candAlias{},
		FirstQuote: "Mina opened the ferry office for the first time in eleven years.", FirstChapter: 1,
	}
}

func bellCandidate(through int) candidate {
	mina := minaChar()
	warnBeat := candBeat{
		Key: "b1", Title: "Wren steadies Mina at the ferry office", Kind: "introduction",
		Chapter: 1, RevealChapter: 1, CharacterKeys: []string{"c1", "c2"}, ThreadKeys: []string{},
		Quote: "“Mind the step.”", Before: "", After: "",
	}
	sixBeat := candBeat{
		Key: "b2", Title: "The bell book records six passengers", Kind: "discovery",
		Chapter: 2, RevealChapter: 2, CharacterKeys: []string{"c1"}, ThreadKeys: []string{"t1"},
		Quote: "On the final crossing of the Heron, exactly six passengers came home.",
	}
	sevenBeat := candBeat{
		Key: "b3", Title: "Mina remembers seven passengers", Kind: "discovery",
		Chapter: 3, RevealChapter: 3, CharacterKeys: []string{"c1"}, ThreadKeys: []string{"t1"},
		Quote: "On the final crossing of the Heron, exactly seven passengers came home.",
	}
	switch through {
	case 2:
		wren := candCharacter{
			Key: "c2", Name: "Wren", Aliases: []candAlias{},
			FirstQuote: "“Call me Wren,” she said.", FirstChapter: 1,
		}
		return candidate{
			Characters: []candCharacter{mina, wren},
			Beats:      []candBeat{warnBeat, sixBeat},
			Threads: []candThread{{
				Key: "t1", Title: "What happened on the final crossing of the Heron?",
				Quote: "On the final crossing of the Heron, exactly six passengers came home.", Chapter: 2,
			}},
		}
	case 3:
		wren := candCharacter{
			Key: "c2", Name: "Wren", Aliases: []candAlias{},
			FirstQuote: "“Call me Wren,” she said.", FirstChapter: 1,
		}
		girl := candCharacter{
			Key: "c3", Name: "The girl", Unresolved: true, Aliases: []candAlias{},
			FirstQuote: "The girl ahead of her wore a school blazer with a torn pocket.", FirstChapter: 3,
		}
		discBeat := candBeat{
			Key: "b4", Title: "Mina remembers the brass disc", Kind: "discovery",
			Chapter: 3, RevealChapter: 3, CharacterKeys: []string{"c1", "c3"}, ThreadKeys: []string{"t1"},
			Quote: "Mina remembered the small brass disc swinging from the girl’s wrist",
		}
		return candidate{
			Characters: []candCharacter{mina, wren, girl},
			Beats:      []candBeat{warnBeat, sixBeat, sevenBeat, discBeat},
			Threads: []candThread{{
				Key: "t1", Title: "What happened on the final crossing of the Heron?",
				Quote: "On the final crossing of the Heron, exactly seven passengers came home.", Chapter: 3,
			}},
		}
	default:
		lucia := candCharacter{
			Key: "c2", Name: "Lúcia Vale",
			Aliases: []candAlias{{
				Name: "Wren", Context: "name she asks Mina to call her",
				Quote: "“Call me Wren,” she said.", Chapter: 1,
			}},
			FirstQuote: "“Call me Wren,” she said.", FirstChapter: 1,
		}
		teo := candCharacter{
			Key: "c3", Name: "Teo", Aliases: []candAlias{},
			FirstQuote: "“Teo is still in Reykjavík,” Mina said.", FirstChapter: 2,
		}
		revealBeat := candBeat{
			Key: "b4", Title: "Wren reveals she is Lúcia Vale", Kind: "discovery",
			Chapter: 4, RevealChapter: 4, CharacterKeys: []string{"c2"}, ThreadKeys: []string{},
			Quote: "My name is Lúcia Vale.",
		}
		return candidate{
			Characters: []candCharacter{mina, lucia, teo},
			Beats:      []candBeat{warnBeat, sixBeat, sevenBeat, revealBeat},
			Threads: []candThread{{
				Key: "t1", Title: "What happened on the final crossing of the Heron?",
				Quote: "On the final crossing of the Heron, exactly seven passengers came home.", Chapter: 3,
			}},
		}
	}
}

func bellHandler(t *testing.T) func(int, []byte) string {
	t.Helper()
	whole := mustJSON(t, bellCandidate(0))
	three := mustJSON(t, bellCandidate(3))
	two := mustJSON(t, bellCandidate(2))
	return func(_ int, body []byte) string {
		switch {
		case bytes.Contains(body, []byte("Lúcia")):
			return whole
		case bytes.Contains(body, []byte("seven passengers")):
			return three
		default:
			return two
		}
	}
}

func findChar(ov Overview, name string) (Character, bool) {
	for _, c := range ov.Characters {
		if c.Name == name {
			return c, true
		}
	}
	return Character{}, false
}

func TestOverviewSchemaCompiles(t *testing.T) {
	_, err := savant.Estimate(savant.Request{
		Instructions: "extract", Edition: "edition-1", Source: "source text",
		Task: "overview", CacheKey: "test-key", MaxOutputTokens: 1024, Schema: OverviewSchema(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if OverviewSchema().Name != SchemaName {
		t.Fatal("schema name drift")
	}
}

// Done-when (1): a shared title does not collapse two people.
func TestSharedTitleKeepsTwoPeopleDistinct(t *testing.T) {
	const source = "Chapter 1. The harbour\n\n" +
		"Captain Ana Ruiz locked the harbour office at dawn. Captain Tomas Vale mended the harbour nets by the pier.\n\n" +
		"Chapter 2. The handover\n\n" +
		"Ana Ruiz took the brass key from Tomas Vale. “A captain keeps the key,” said Captain Tomas Vale.\n"
	cand := candidate{
		Characters: []candCharacter{
			{
				Key: "c1", Name: "Ana Ruiz",
				Aliases: []candAlias{{
					Name: "Captain", Context: "title while she holds the harbour office",
					Quote: "Captain Ana Ruiz locked the harbour office at dawn.", Chapter: 1,
				}},
				FirstQuote: "Captain Ana Ruiz locked the harbour office at dawn.", FirstChapter: 1,
			},
			{
				Key: "c2", Name: "Tomas Vale",
				Aliases: []candAlias{{
					Name: "Captain", Context: "former title holder",
					Quote: "“A captain keeps the key,” said Captain Tomas Vale.", Chapter: 2,
				}},
				FirstQuote: "Captain Tomas Vale mended the harbour nets by the pier.", FirstChapter: 1,
			},
		},
		Beats: []candBeat{{
			Key: "b1", Title: "Ana takes the brass key", Kind: "choice",
			Chapter: 2, RevealChapter: 2, CharacterKeys: []string{"c1", "c2"}, ThreadKeys: []string{},
			Quote: "Ana Ruiz took the brass key from Tomas Vale.",
		}},
		Threads: []candThread{},
	}
	text := mustJSON(t, cand)
	ft := &fakeTransport{handler: func(int, []byte) string { return text }}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(source))

	res, err := h.svc.Run(t.Context(), "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Overview.Characters) != 2 {
		t.Fatalf("shared title collapsed people: %+v", res.Overview.Characters)
	}
	ana, ok1 := findChar(res.Overview, "Ana Ruiz")
	tomas, ok2 := findChar(res.Overview, "Tomas Vale")
	if !ok1 || !ok2 || ana.ID == tomas.ID {
		t.Fatalf("distinct captains conflated: %+v", res.Overview.Characters)
	}
	for _, c := range []Character{ana, tomas} {
		if len(c.Aliases) != 1 || c.Aliases[0].Name != "Captain" {
			t.Fatalf("%s lost the shared title alias: %+v", c.Name, c.Aliases)
		}
		got, err := h.svc.Character(t.Context(), "alice", analysisID, 0, c.ID)
		if err != nil || got.Name != c.Name {
			t.Fatal(c.ID, got, err)
		}
	}
	if len(res.Overview.Beats) != 1 ||
		len(res.Overview.Beats[0].CharacterIDs) != 2 ||
		res.Overview.Beats[0].CharacterIDs[0] == res.Overview.Beats[0].CharacterIDs[1] {
		t.Fatal("beat did not keep both captains distinct", res.Overview.Beats)
	}
}

// Done-when (2): a late alias is absent from the restricted overview
// but present in the whole-work overview, generated from its own prefix.
func TestLateAliasAbsentFromRestrictedOverview(t *testing.T) {
	ft := &fakeTransport{handler: bellHandler(t)}
	h := newHarness(t, ft)
	workID, analysisID, wholeSession := h.book(t, "alice", bellSource(t))
	limitedSession := h.sessionThrough(t, "alice", workID, 2)

	limited, err := h.svc.Run(t.Context(), "alice", analysisID, limitedSession)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 1 {
		t.Fatal(ft.count())
	}
	if strings.Contains(ft.body(0), "Lúcia") || strings.Contains(ft.body(0), "seven passengers") {
		t.Fatal("restricted request leaked later source into the prompt")
	}
	if !strings.Contains(ft.body(0), "Call me Wren") {
		t.Fatal("restricted request lost the permitted prefix")
	}
	for _, c := range limited.Overview.Characters {
		if strings.Contains(c.Name, "Lúcia") {
			t.Fatalf("restricted cast leaked late identity: %+v", c)
		}
		for _, a := range c.Aliases {
			if strings.Contains(a.Name, "Lúcia") {
				t.Fatalf("restricted alias leaked late identity: %+v", a)
			}
		}
	}
	if _, ok := findChar(limited.Overview, "Wren"); !ok {
		t.Fatal("restricted cast missing Wren", limited.Overview.Characters)
	}

	whole, err := h.svc.Run(t.Context(), "alice", analysisID, wholeSession)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 {
		t.Fatal(ft.count())
	}
	lucia, ok := findChar(whole.Overview, "Lúcia Vale")
	if !ok {
		t.Fatal("whole cast missing late identity", whole.Overview.Characters)
	}
	found := false
	for _, a := range lucia.Aliases {
		if a.Name == "Wren" {
			found = true
		}
	}
	if !found {
		t.Fatal("whole cast lost the early alias", lucia)
	}
	// The restricted cast is still stored separately at its own limit.
	got, err := h.svc.Get(t.Context(), "alice", analysisID, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range got.Characters {
		if c.Name == "Lúcia Vale" {
			t.Fatal("restricted stored cast was overwritten by whole-work cast")
		}
	}
}

// Done-when (3): every published ID resolves within its analysis and
// evidence is verified within scope.
func TestEveryPublishedIDResolvesWithVerifiedEvidence(t *testing.T) {
	ft := &fakeTransport{handler: bellHandler(t)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()

	res, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	charIDs := map[string]bool{}
	for _, c := range res.Overview.Characters {
		charIDs[c.ID] = true
		got, err := h.svc.Character(ctx, "alice", analysisID, 0, c.ID)
		if err != nil || got.ID != c.ID {
			t.Fatalf("character %s does not resolve: %v", c.ID, err)
		}
		if c.FirstEvidenceID == "" || c.FirstPassage == nil {
			t.Fatalf("character %s has no recorded evidence", c.ID)
		}
		p, err := h.db.Evidence(ctx, "alice", analysisID, 4, c.FirstEvidenceID)
		if err != nil || p != *c.FirstPassage {
			t.Fatal("stored evidence differs", c.ID, err)
		}
		excerpt, err := doc.Excerpt(p.Original)
		if err != nil || excerpt != p.Highlight {
			t.Fatal("highlight is not the original passage", c.ID)
		}
		if p.Chapter != c.FirstChapter || p.Chapter < 1 || p.Chapter > 4 {
			t.Fatal("first passage outside scope", c.ID, p)
		}
		for _, a := range c.Aliases {
			if a.EvidenceID == "" || a.Passage == nil {
				t.Fatalf("alias %q of %s unverified", a.Name, c.ID)
			}
			if _, err := h.db.Evidence(ctx, "alice", analysisID, 4, a.EvidenceID); err != nil {
				t.Fatal("alias evidence does not resolve", err)
			}
		}
	}
	for _, b := range res.Overview.Beats {
		got, err := h.svc.Beat(ctx, "alice", analysisID, 0, b.ID)
		if err != nil || got.ID != b.ID {
			t.Fatalf("beat %s does not resolve: %v", b.ID, err)
		}
		for _, cid := range b.CharacterIDs {
			if !charIDs[cid] {
				t.Fatalf("beat %s references unpublished character %s", b.ID, cid)
			}
		}
		if b.EvidenceID == "" || b.Passage == nil {
			t.Fatalf("beat %s unverified", b.ID)
		}
	}
	threadIDs := map[string]bool{}
	for _, th := range res.Overview.Threads {
		threadIDs[th.ID] = true
		got, err := h.svc.Thread(ctx, "alice", analysisID, 0, th.ID)
		if err != nil || got.ID != th.ID {
			t.Fatalf("thread %s does not resolve: %v", th.ID, err)
		}
	}
	for _, b := range res.Overview.Beats {
		for _, tid := range b.ThreadIDs {
			if !threadIDs[tid] {
				t.Fatalf("beat %s references unpublished thread %s", b.ID, tid)
			}
		}
	}
	// Foreign owners, wrong limits and unknown IDs are indistinguishable.
	if _, err := h.svc.Character(ctx, "bob", analysisID, 0, res.Overview.Characters[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("foreign character resolved", err)
	}
	if _, err := h.svc.Get(ctx, "bob", analysisID, 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("foreign overview resolved", err)
	}
	if _, err := h.svc.Character(ctx, "alice", analysisID, 2, res.Overview.Characters[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("character resolved at the wrong limit", err)
	}
	if _, err := h.svc.Character(ctx, "alice", analysisID, 0, "char_unknown"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("unknown character resolved", err)
	}
}

// Done-when (4): replay preserves identities with no new provider call.
func TestReplayPreservesIdentitiesWithoutProviderCall(t *testing.T) {
	ft := &fakeTransport{handler: bellHandler(t)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()

	first, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 1 || first.CacheHit {
		t.Fatalf("first run calls=%d cacheHit=%v", ft.count(), first.CacheHit)
	}
	if first.ProviderUsage == nil || first.ProviderUsage.CachedInput != 80 || first.ProviderUsage.Input != 100 {
		t.Fatalf("provider usage not surfaced from stored charge: %+v", first.ProviderUsage)
	}
	if first.ChargeRef == "" {
		t.Fatal("maker run lost its charge ref")
	}
	snap1, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || len(snap1.Stages) != 1 {
		t.Fatal(snap1, err)
	}

	second, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 1 {
		t.Fatalf("replay dispatched a provider call: %d", ft.count())
	}
	// CacheHit is measured by provider attempts on this stage row; the
	// outcome charge ref may still name the historic attempt that paid
	// for the committed projection (Stages semantics for same-owner hits).
	if !second.CacheHit || second.ProviderUsage != nil {
		t.Fatalf("replay receipts wrong: %+v", second)
	}
	if second.ChargeRef != first.ChargeRef {
		t.Fatal("replay charge ref changed")
	}
	if second.JobID != first.JobID || second.Revision != first.Revision {
		t.Fatal("replay changed the stage identity")
	}
	if !reflect.DeepEqual(first.Overview, second.Overview) {
		t.Fatal("replay changed published identities or evidence")
	}
	snap2, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || len(snap2.Stages) != 1 ||
		!bytes.Equal(snap1.Stages[0].Projection, snap2.Stages[0].Projection) {
		t.Fatal("replay changed the committed projection")
	}
}

// Unresolved identities stay unresolved and unmerged.
func TestUnresolvedIdentityStaysUnresolved(t *testing.T) {
	ft := &fakeTransport{handler: bellHandler(t)}
	h := newHarness(t, ft)
	workID, analysisID, _ := h.book(t, "alice", bellSource(t))
	session := h.sessionThrough(t, "alice", workID, 3)

	res, err := h.svc.Run(t.Context(), "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	girl, ok := findChar(res.Overview, "The girl")
	wren, ok2 := findChar(res.Overview, "Wren")
	if !ok || !ok2 {
		t.Fatal("missing unresolved girl or Wren", res.Overview.Characters)
	}
	if !girl.Unresolved {
		t.Fatal("girl identity forced resolved/merged")
	}
	if girl.ID == wren.ID {
		t.Fatal("unresolved girl merged into Wren")
	}
	got, err := h.svc.Character(t.Context(), "alice", analysisID, 3, girl.ID)
	if err != nil || !got.Unresolved {
		t.Fatal("stored girl lost unresolved flag", got, err)
	}
}

// Invalid model output is rejected and nothing is published.
func TestInvalidCandidatesRejected(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(c *candidate)
	}{
		{"dangling character reference", func(c *candidate) {
			c.Beats[0].CharacterKeys = []string{"c9"}
		}},
		{"dangling thread reference", func(c *candidate) {
			c.Beats[0].ThreadKeys = []string{"t9"}
		}},
		{"duplicate local keys", func(c *candidate) {
			c.Characters[1].Key = c.Characters[0].Key
		}},
		{"over-cap cast", func(c *candidate) {
			for len(c.Characters) < MaxCharacters+1 {
				i := len(c.Characters)
				c.Characters = append(c.Characters, candCharacter{
					Key: fmt.Sprintf("cx%d", i), Name: fmt.Sprintf("Person %d", i),
					Aliases:    []candAlias{},
					FirstQuote: "Mina opened the ferry office for the first time in eleven years.",
				})
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cand := bellCandidate(0)
			tc.mutate(&cand)
			text := mustJSON(t, cand)
			ft := &fakeTransport{handler: func(int, []byte) string { return text }}
			h := newHarness(t, ft)
			_, analysisID, session := h.book(t, "alice", bellSource(t))

			_, err := h.svc.Run(t.Context(), "alice", analysisID, session)
			if !errors.Is(err, savant.ErrOutput) {
				t.Fatalf("run err = %v, want savant.ErrOutput", err)
			}
			if ft.count() != 1 {
				t.Fatalf("provider calls = %d", ft.count())
			}
			snap, err := h.db.Snapshot(t.Context(), "alice", analysisID)
			if err != nil || len(snap.Stages) != 0 || snap.Revision != 0 {
				t.Fatal("invalid candidate published a stage", snap, err)
			}
			if _, err := h.svc.Get(t.Context(), "alice", analysisID, 0); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("invalid candidate left a stored cast", err)
			}
		})
	}
}

// T8.9: per-character filtering at the service level — a candidate
// whose Mina first quote is unverified publishes the surviving cast
// instead of failing the whole overview stage.
func TestDroppedCharacterPublishesSurvivors(t *testing.T) {
	cand := bellCandidate(0)
	cand.Characters[0].FirstQuote = "Mina sailed beneath a silver moon."
	text := mustJSON(t, cand)
	ft := &fakeTransport{handler: func(int, []byte) string { return text }}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	if _, err := h.svc.Run(t.Context(), "alice", analysisID, session); err != nil {
		t.Fatal("candidate with one bad first quote rejected whole", err)
	}
	if ft.count() != 1 {
		t.Fatalf("provider calls = %d", ft.count())
	}
	ov, err := h.svc.Get(t.Context(), "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	names := make(map[string]bool)
	for _, c := range ov.Characters {
		names[c.Name] = true
	}
	if names["Mina"] {
		t.Fatal("dropped character Mina published")
	}
	if !names["Lúcia Vale"] {
		t.Fatalf("surviving cast missing Lúcia Vale: %v", names)
	}
}

// A candidate citing a late reveal is filtered to its in-limit subset
// when validated inside a restricted limit (late characters, beats and
// quotes are dropped, never published), even though the same candidate
// is valid whole-work.
func TestLateRevealCandidateFilteredUnderRestriction(t *testing.T) {
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	whole := mustJSON(t, bellCandidate(0))
	if _, _, _, err := parseCandidate("analysis-1", doc, 4, []byte(whole)); err != nil {
		t.Fatal("whole-work candidate rejected", err)
	}
	ov, _, _, err := parseCandidate("analysis-1", doc, 2, []byte(whole))
	if err != nil {
		t.Fatal("restricted parse of whole candidate failed", err)
	}
	raw, err := json.Marshal(ov)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "Lúcia") || strings.Contains(string(raw), "seven") {
		t.Fatalf("late reveal leaked under restriction: %s", raw)
	}
	foundMina := false
	for _, c := range ov.Characters {
		if c.Name == "Mina" {
			foundMina = true
		}
	}
	if !foundMina {
		t.Fatal("in-limit character Mina missing from filtered overview")
	}
}

func TestDeterministicIDDerivation(t *testing.T) {
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	res, err := evidence.Resolve(doc, 4, evidence.Candidate{
		Quote: "Mina opened the ferry office for the first time in eleven years.", Chapter: 1,
	})
	if err != nil || res.Passage == nil {
		t.Fatal(res, err)
	}
	a, err := CharacterID("analysis-1", "mina", res.Passage, 0, 0)
	if err != nil || a == "" {
		t.Fatal(a, err)
	}
	again, err := CharacterID("analysis-1", "mina", res.Passage, 0, 0)
	if err != nil || again != a {
		t.Fatal("character ID not deterministic", a, again)
	}
	other, err := CharacterID("analysis-2", "mina", res.Passage, 0, 0)
	if err != nil || a == other {
		t.Fatal("character ID leaked across analyses")
	}
	diffAnchor, err := CharacterID("analysis-1", "wren", res.Passage, 0, 0)
	if err != nil || a == diffAnchor {
		t.Fatal("different anchor tokens share an ID")
	}
	ordinal, err := CharacterID("analysis-1", "mina", res.Passage, 0, 1)
	if err != nil || a == ordinal {
		t.Fatal("occurrence ordinal did not distinguish")
	}
	if _, err := CharacterID("analysis-1", "\xff", res.Passage, 0, 0); err == nil {
		t.Fatal("invalid UTF-8 anchor token accepted")
	}
	if _, err := CharacterID("analysis-1", "mina", nil, 0, 0); err == nil {
		t.Fatal("nil passage accepted")
	}
}
