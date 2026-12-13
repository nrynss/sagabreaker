package atlas

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
	"github.com/nrynss/sagabreaker/prompts"
)

// M1: the committed stage projection is the published overview with Go
// IDs, retained local keys and resolvable evidence anchors.
func TestPublishedProjectionCarriesResolvedIDs(t *testing.T) {
	ft := &fakeTransport{handler: bellHandler(t)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()

	res, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || len(snap.Stages) != 1 {
		t.Fatal(snap, err)
	}
	raw := snap.Stages[0].Projection
	if strings.Contains(string(raw), `"key"`) || strings.Contains(string(raw), "character_keys") {
		t.Fatal("committed projection still carries raw candidate keys", string(raw))
	}
	var pub PublishedOverview
	if err := json.Unmarshal(raw, &pub); err != nil {
		t.Fatal(err)
	}
	if len(pub.Characters) != len(res.Overview.Characters) ||
		len(pub.Beats) != len(res.Overview.Beats) || len(pub.Threads) != len(res.Overview.Threads) {
		t.Fatal("published projection size mismatch", pub)
	}
	for i, pc := range pub.Characters {
		if !strings.HasPrefix(pc.ID, "char_") || pc.ID != res.Overview.Characters[i].ID {
			t.Fatalf("character %d published id %q want %q", i, pc.ID, res.Overview.Characters[i].ID)
		}
		if pc.LocalKey == "" || pc.LocalKey != res.Overview.Characters[i].LocalKey {
			t.Fatalf("character %d local key not retained", i)
		}
		a := pc.FirstAnchor
		eid, err := h.db.EvidenceByPassage(ctx, "alice", analysisID, 4,
			a.Chapter, a.OriginalStart, a.OriginalEnd, a.NormalizedStart, a.NormalizedEnd)
		if err != nil || eid != res.Overview.Characters[i].FirstEvidenceID {
			t.Fatalf("anchor for %s resolves to %q, %v; want recorded evidence", pc.ID, eid, err)
		}
	}
	for i, pb := range pub.Beats {
		if !strings.HasPrefix(pb.ID, "beat_") || pb.ID != res.Overview.Beats[i].ID {
			t.Fatalf("beat %d published id %q", i, pb.ID)
		}
		for _, cid := range pb.CharacterIDs {
			if !strings.HasPrefix(cid, "char_") {
				t.Fatalf("beat %s carries non-Go character ref %q", pb.ID, cid)
			}
			if _, err := h.svc.Character(ctx, "alice", analysisID, 0, cid); err != nil {
				t.Fatal("published beat ref does not resolve", err)
			}
		}
	}
	for i, pt := range pub.Threads {
		if !strings.HasPrefix(pt.ID, "thread_") || pt.ID != res.Overview.Threads[i].ID {
			t.Fatalf("thread %d published id %q", i, pt.ID)
		}
	}
	// Replay: committed bytes are identical published form again.
	again, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil || again.Revision != res.Revision {
		t.Fatal(again, err)
	}
	snap2, err := h.db.Snapshot(ctx, "alice", analysisID)
	if err != nil || string(snap2.Stages[0].Projection) != string(raw) {
		t.Fatal("replay changed published projection bytes")
	}
	if ft.count() != 1 {
		t.Fatal("replay dispatched provider call", ft.count())
	}
}

func deleteCastRows(t *testing.T, h *harness, analysisID string) {
	t.Helper()
	ctx := t.Context()
	for _, q := range []string{
		`DELETE FROM beats WHERE analysis_id=?`,
		`DELETE FROM threads WHERE analysis_id=?`,
		`DELETE FROM characters WHERE analysis_id=?`,
	} {
		if _, err := h.db.DB().Writer().ExecContext(ctx, q, analysisID); err != nil {
			t.Fatal(err)
		}
	}
}

// M1: a crash between stage commit and cast recording heals via Get
// and via Run replay, with no provider call. Reconcile over the
// committed stage likewise leaves a healable projection.
func TestGetHealsMissingCastWithoutProviderCall(t *testing.T) {
	ft := &fakeTransport{handler: bellHandler(t)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()

	res, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	wantID := res.Overview.Characters[0].ID

	deleteCastRows(t, h, analysisID)
	if _, err := h.svc.Get(ctx, "alice", analysisID, 0); err != nil {
		t.Fatal("Get did not heal missing cast", err)
	}
	if ft.count() != 1 {
		t.Fatal("heal dispatched a provider call", ft.count())
	}
	got, err := h.svc.Get(ctx, "alice", analysisID, 0)
	if err != nil || !reflect.DeepEqual(got, res.Overview) {
		t.Fatal("healed overview differs", got, err)
	}

	// Character-level heal after a second deletion.
	deleteCastRows(t, h, analysisID)
	c, err := h.svc.Character(ctx, "alice", analysisID, 0, wantID)
	if err != nil || c.ID != wantID {
		t.Fatal("Character did not heal", c, err)
	}
	if ft.count() != 1 {
		t.Fatal("character heal dispatched a provider call", ft.count())
	}

	// Run replay heals as well.
	deleteCastRows(t, h, analysisID)
	again, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil || !again.CacheHit {
		t.Fatal("replay heal failed", again, err)
	}
	if ft.count() != 1 {
		t.Fatal("run heal dispatched a provider call", ft.count())
	}

	// Reconcile over the committed stage, then delete + Get: the
	// reconcile-published (already committed) projection heals too.
	deleteCastRows(t, h, analysisID)
	rep, err := h.stages.Reconcile(ctx, "alice", res.JobID, func(raw json.RawMessage) error {
		_, _, _, err := parsePublished(analysisID, mustDoc(t, h, "alice", analysisID), 4, 0, raw)
		return err
	})
	if err != nil || rep.State != "committed" {
		t.Fatal(rep, err)
	}
	if _, err := h.svc.Get(ctx, "alice", analysisID, 0); err != nil {
		t.Fatal("Get after reconcile did not heal", err)
	}
	if ft.count() != 1 {
		t.Fatal("reconcile heal dispatched a provider call", ft.count())
	}
}

func mustDoc(t *testing.T, h *harness, owner, analysisID string) *ingest.Document {
	t.Helper()
	snap, err := h.db.Snapshot(t.Context(), owner, analysisID)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := h.db.Document(t.Context(), owner, snap.WorkID)
	if err != nil {
		t.Fatal(err)
	}
	start := doc.Body.Start
	for i := range doc.Chapters {
		doc.Chapters[i].Start = start
		start = doc.Chapters[i].End
	}
	return doc
}

// M3: stable empty registry hash — limited → whole → limited replays
// cost two provider calls total, and an explicit last-chapter limit
// shares the whole-work stage.
func TestRegistryStableAcrossLimitRoundTrip(t *testing.T) {
	ft := &fakeTransport{handler: bellHandler(t)}
	h := newHarness(t, ft)
	workID, analysisID, wholeSession := h.book(t, "alice", bellSource(t))
	limitedSession := h.sessionThrough(t, "alice", workID, 2)
	ctx := t.Context()

	limited1, err := h.svc.Run(ctx, "alice", analysisID, limitedSession)
	if err != nil {
		t.Fatal(err)
	}
	whole1, err := h.svc.Run(ctx, "alice", analysisID, wholeSession)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 {
		t.Fatal("want two provider calls for two limits", ft.count())
	}
	limited2, err := h.svc.Run(ctx, "alice", analysisID, limitedSession)
	if err != nil {
		t.Fatal(err)
	}
	whole2, err := h.svc.Run(ctx, "alice", analysisID, wholeSession)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 {
		t.Fatalf("replays dispatched provider calls: %d", ft.count())
	}
	if !limited2.CacheHit || !whole2.CacheHit {
		t.Fatal("replays not cache hits", limited2.CacheHit, whole2.CacheHit)
	}
	if !reflect.DeepEqual(limited1.Overview, limited2.Overview) ||
		limited1.JobID != limited2.JobID {
		t.Fatal("limited replay changed identities/projection")
	}
	if !reflect.DeepEqual(whole1.Overview, whole2.Overview) ||
		whole1.JobID != whole2.JobID {
		t.Fatal("whole replay changed identities/projection")
	}
	// M5 join property: Wren (restricted) and Lúcia Vale (whole) share
	// the anchor passage, hence the same stable ID within the analysis.
	wren, ok1 := findChar(limited1.Overview, "Wren")
	lucia, ok2 := findChar(whole1.Overview, "Lúcia Vale")
	if !ok1 || !ok2 || wren.ID != lucia.ID {
		t.Fatalf("shared anchor did not yield shared ID: %q vs %q", wren.ID, lucia.ID)
	}
	// Visibility stays per-limit: the restricted cast must not resolve
	// whole-only Teo, and vice versa for the restricted-only view.
	if _, ok := findChar(limited1.Overview, "Teo"); ok {
		t.Fatal("restricted cast contains whole-only Teo")
	}
	if _, err := h.svc.Character(ctx, "alice", analysisID, 2, lucia.ID); err == nil {
		// Same ID as Wren, so it resolves as the restricted person —
		// that is the join property, not a leak: name is Wren there.
		c, _ := h.svc.Character(ctx, "alice", analysisID, 2, lucia.ID)
		if c.Name != "Wren" {
			t.Fatal("restricted limit resolved whole-work name", c)
		}
	}
	teo, ok := findChar(whole1.Overview, "Teo")
	if !ok {
		t.Fatal("whole cast missing Teo")
	}
	if _, err := h.svc.Character(ctx, "alice", analysisID, 2, teo.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("whole-only Teo resolved under restricted limit", err)
	}

	// Explicit last chapter ≡ whole work.
	explicitSession := h.sessionThrough(t, "alice", workID, 4)
	explicit, err := h.svc.Run(ctx, "alice", analysisID, explicitSession)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 || !explicit.CacheHit {
		t.Fatalf("explicit last chapter did not share whole-work stage: calls=%d hit=%v", ft.count(), explicit.CacheHit)
	}
	if explicit.JobID != whole1.JobID || !reflect.DeepEqual(explicit.Overview, whole1.Overview) {
		t.Fatal("explicit last chapter changed the whole-work projection")
	}
	got4, err := h.svc.Get(ctx, "alice", analysisID, 4)
	if err != nil || !reflect.DeepEqual(got4, whole1.Overview) {
		t.Fatal("Get(4) did not normalize to whole work", err)
	}
}

// M2: canonical names must be grounded word-boundary occurrences in
// the permitted source; aliases likewise inside their quotes. Ungrounded
// canonical names drop their character (T8.9 per-character filtering)
// instead of rejecting the whole candidate.
func TestUngroundedNamesDroppedNotFatal(t *testing.T) {
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	// Lúcia Vale named, Wren anchored, under restriction: the name
	// does not occur in chapters 1-2, so that character is dropped and
	// the Mina-only restricted overview publishes.
	cand := bellCandidate(2)
	cand.Characters[1].Name = "Lúcia Vale"
	cand.Characters[1].Aliases = []candAlias{{
		Name: "Wren", Context: "introduced name", Quote: "“Call me Wren,” she said.", Chapter: 1,
	}}
	ov, _, _, err := parseCandidate("a1", doc, 2, mustRaw(t, cand))
	if err != nil {
		t.Fatal("ungrounded character rejected the whole candidate", err)
	}
	if len(ov.Characters) != 1 || ov.Characters[0].Name != "Mina" {
		t.Fatalf("surviving cast = %+v, want Mina only", ov.Characters)
	}
	if len(ov.Beats) != 1 || ov.Beats[0].Title != "The bell book records six passengers" {
		t.Fatalf("surviving beats = %+v, want only the six-passenger beat (c2 beat cascaded)", ov.Beats)
	}
	// Invented Zebedee anchored through the Mina alias: Zebedee's
	// character drops; the rest of the whole-work cast publishes.
	zeb := bellCandidate(0)
	zeb.Characters[0] = candCharacter{
		Key: "c1", Name: "Zebedee",
		Aliases: []candAlias{{
			Name: "Mina", Context: "alias she answers to", Quote: zeb.Characters[0].FirstQuote, Chapter: 1,
		}},
		FirstQuote: zeb.Characters[0].FirstQuote, FirstChapter: 1,
	}
	ov, _, _, err = parseCandidate("a1", doc, 4, mustRaw(t, zeb))
	if err != nil {
		t.Fatal("invented canonical name rejected the whole candidate", err)
	}
	for _, c := range ov.Characters {
		if c.Name == "Zebedee" || c.Name == "Mina" {
			t.Fatalf("ungrounded character published: %+v", ov.Characters)
		}
	}
	foundLucia := false
	for _, c := range ov.Characters {
		if c.Name == "Lúcia Vale" {
			foundLucia = true
		}
	}
	if !foundLucia {
		t.Fatalf("surviving whole-work cast missing Lúcia Vale: %+v", ov.Characters)
	}
	// Substring is not a word: "ana" must not match inside "banana".
	ok, _, err := containsWords("A banana split sat there.", "Ana")
	if err != nil || ok {
		t.Fatal("substring matched as word", ok, err)
	}
	ok, off, err := containsWords("Captain Ana Ruiz locked the door.", "Ana Ruiz")
	if err != nil || !ok || off <= 0 {
		t.Fatal("word-boundary name not found", ok, off, err)
	}
	ok, _, err = containsWords("split the log", "plit")
	if err != nil || ok {
		t.Fatal("substring token matched", ok, err)
	}
}

// T8.9: a bad alias quote drops only the alias (character kept on its
// first-appearance evidence); a bad first-appearance quote stays fatal.
func TestBadAliasQuoteDropsAliasNotCandidate(t *testing.T) {
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	findChar := func(ov Overview, name string) *Character {
		for i := range ov.Characters {
			if ov.Characters[i].Name == name {
				return &ov.Characters[i]
			}
		}
		return nil
	}
	// Restricted live-shaped case: Wren with an invented alias quote
	// under through=2 publishes Wren without the alias, and the dropped
	// quote is tallied rejected.
	cand := bellCandidate(2)
	cand.Characters[1].Aliases = []candAlias{{
		Name: "Wrenny", Context: "name she invents", Quote: "“Call me Wrenny,” she laughed.", Chapter: 1,
	}}
	ov, _, counts, err := parseCandidate("a1", doc, 2, mustRaw(t, cand))
	if err != nil {
		t.Fatal("invented alias quote rejected the whole candidate", err)
	}
	if w := findChar(ov, "Wren"); w == nil || len(w.Aliases) != 0 {
		t.Fatalf("Wren should publish without the dropped alias: %+v", w)
	}
	if counts.Rejected < 1 {
		t.Fatalf("dropped alias quote not tallied rejected: %+v", counts)
	}
	// Exact quote that does not contain the alias token: alias dropped.
	cand = bellCandidate(2)
	cand.Characters[1].Aliases = []candAlias{{
		Name: "Green", Context: "coat colour", Quote: "“Call me Wren,” she said.", Chapter: 1,
	}}
	ov, _, _, err = parseCandidate("a1", doc, 2, mustRaw(t, cand))
	if err != nil {
		t.Fatal("alias-token mismatch rejected the whole candidate", err)
	}
	if w := findChar(ov, "Wren"); w == nil || len(w.Aliases) != 0 {
		t.Fatalf("Wren should publish without the mismatched alias: %+v", w)
	}
	// Structurally malformed alias entry: dropped, candidate publishes.
	cand = bellCandidate(2)
	cand.Characters[1].Aliases = []candAlias{{
		Name: "", Context: "blank", Quote: "“Call me Wren,” she said.", Chapter: 1,
	}, {
		Name: "Wrenny", Context: "invented again", Quote: "“Call me Wrenny,” she laughed.", Chapter: 1,
	}}
	ov, _, _, err = parseCandidate("a1", doc, 2, mustRaw(t, cand))
	if err != nil {
		t.Fatal("malformed alias entries rejected the whole candidate", err)
	}
	if w := findChar(ov, "Wren"); w == nil || len(w.Aliases) != 0 {
		t.Fatalf("Wren should publish with no aliases: %+v", w)
	}
	// Bad FIRST-appearance quote drops only that character (T8.9
	// per-character filtering; core-evidence fatality now applies at
	// the all-characters-dropped boundary, tested separately).
	cand = bellCandidate(2)
	cand.Characters[1].FirstQuote = "“Call me Wrenny,” she laughed."
	ov, _, counts, err = parseCandidate("a1", doc, 2, mustRaw(t, cand))
	if err != nil {
		t.Fatal("bad first quote rejected the whole candidate", err)
	}
	if w := findChar(ov, "Wren"); w != nil {
		t.Fatalf("character with bad first quote published: %+v", w)
	}
	if counts.Rejected < 1 {
		t.Fatalf("dropped first quote not tallied rejected: %+v", counts)
	}
	// Wrong-hint alias quote with a unique fallback resolution is kept
	// at its resolved chapter (existing hint-fallback semantics).
	whole := bellCandidate(0)
	whole.Characters[1].Aliases[0].Chapter = 4 // quote actually in chapter 1
	ov, _, _, err = parseCandidate("a1", doc, 4, mustRaw(t, whole))
	if err != nil {
		t.Fatal("wrong-hint alias rejected", err)
	}
	lc := findChar(ov, "Lúcia Vale")
	if lc == nil || len(lc.Aliases) != 1 || lc.Aliases[0].Name != "Wren" || lc.Aliases[0].Chapter != 1 {
		t.Fatalf("wrong-hint alias not kept at resolved chapter: %+v", lc)
	}
}

// T8.9: per-character filtering with beat/thread cascade.
func TestBadFirstQuoteDropsCharacterCascade(t *testing.T) {
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	names := func(ov Overview) []string {
		out := []string{}
		for _, c := range ov.Characters {
			out = append(out, c.Name)
		}
		return out
	}
	// Wren (c2) first quote invented: Wren drops, the beat referencing
	// her drops, the six-passenger beat + its thread survive.
	cand := bellCandidate(2)
	cand.Characters[1].FirstQuote = "“Call me Wrenny,” she laughed."
	ov, _, counts, err := parseCandidate("a1", doc, 2, mustRaw(t, cand))
	if err != nil {
		t.Fatal(err)
	}
	if got := names(ov); len(got) != 1 || got[0] != "Mina" {
		t.Fatalf("cast = %v, want [Mina]", got)
	}
	if len(ov.Beats) != 1 || ov.Beats[0].Title != "The bell book records six passengers" {
		t.Fatalf("beats = %+v, want only six-passenger beat", ov.Beats)
	}
	if len(ov.Threads) != 1 {
		t.Fatalf("threads = %+v, want the Heron thread to survive", ov.Threads)
	}
	if counts.Rejected < 1 {
		t.Fatalf("dropped first quote not tallied rejected: %+v", counts)
	}
	// The only beat referencing the Heron thread drops (bad quote):
	// the thread cascades away with it.
	cand = bellCandidate(2)
	cand.Beats[1].Quote = "Mina sailed beneath a silver moon."
	ov, _, _, err = parseCandidate("a1", doc, 2, mustRaw(t, cand))
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Threads) != 0 {
		t.Fatalf("thread with no surviving beats published: %+v", ov.Threads)
	}
	if len(ov.Beats) != 1 {
		t.Fatalf("beats = %+v, want only the surviving introduction beat", ov.Beats)
	}
	// Thread quote bad: thread drops, referencing beat survives with
	// its thread ref filtered out.
	cand = bellCandidate(2)
	cand.Threads[0].Quote = "Mina sailed beneath a silver moon."
	ov, _, _, err = parseCandidate("a1", doc, 2, mustRaw(t, cand))
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Threads) != 0 {
		t.Fatalf("bad-quote thread published: %+v", ov.Threads)
	}
	foundSix := false
	for _, b := range ov.Beats {
		if b.Title == "The bell book records six passengers" {
			foundSix = true
			if len(b.ThreadIDs) != 0 {
				t.Fatalf("surviving beat kept dangling thread ref: %+v", b.ThreadIDs)
			}
		}
	}
	if !foundSix {
		t.Fatal("six-passenger beat missing after thread drop")
	}
	// All characters bad: cast empty after drops -> rejected whole.
	cand = bellCandidate(2)
	cand.Characters[0].FirstQuote = "Mina sailed beneath a silver moon."
	cand.Characters[1].FirstQuote = "“Call me Wrenny,” she laughed."
	if _, _, _, err := parseCandidate("a1", doc, 2, mustRaw(t, cand)); !errors.Is(err, ErrInvalid) {
		t.Fatal("all-characters-bad candidate accepted", err)
	}
	// Reference to a never-existent key in a surviving beat stays fatal
	// (distinct from the known dropped set).
	cand = bellCandidate(2)
	cand.Beats[1].CharacterKeys = []string{"c9"}
	if _, _, _, err := parseCandidate("a1", doc, 2, mustRaw(t, cand)); !errors.Is(err, ErrInvalid) {
		t.Fatal("unknown character reference accepted", err)
	}
	cand = bellCandidate(2)
	cand.Beats[1].ThreadKeys = []string{"t9"}
	if _, _, _, err := parseCandidate("a1", doc, 2, mustRaw(t, cand)); !errors.Is(err, ErrInvalid) {
		t.Fatal("unknown thread reference accepted", err)
	}
}

// T8.9 round 6: a standalone thread (no beat references it in the
// candidate) survives when an unrelated character is dropped.
func TestStandaloneThreadSurvivesUnrelatedCharacterDrop(t *testing.T) {
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	cand := bellCandidate(2)
	cand.Threads = append(cand.Threads, candThread{
		Key: "t2", Title: "Why were there exactly six passengers?",
		Quote: sixPassengersQuoteForTest(), Chapter: 2,
	})
	cand.Characters[1].FirstQuote = "“Call me Wrenny,” she laughed." // Wren drops
	ov, _, _, err := parseCandidate("a1", doc, 2, mustRaw(t, cand))
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Characters) != 1 || ov.Characters[0].Name != "Mina" {
		t.Fatalf("cast = %+v, want Mina only", ov.Characters)
	}
	titles := map[string]bool{}
	for _, th := range ov.Threads {
		titles[th.Title] = true
	}
	if !titles["Why were there exactly six passengers?"] {
		t.Fatalf("standalone thread dropped with unrelated character: %+v", ov.Threads)
	}
	if !titles["What happened on the final crossing of the Heron?"] {
		t.Fatalf("beat-referenced thread missing: %+v", ov.Threads)
	}
}

func sixPassengersQuoteForTest() string {
	return "On the final crossing of the Heron, exactly six passengers came home."
}

// T8.9 round 6: dropping the FIRST character keeps published/candidate
// slices parallel (buildPublished indexes cand by overview position) —
// a beat bound only to the second character survives with aligned IDs.
func TestFirstCharacterDroppedIndicesAligned(t *testing.T) {
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	cand := bellCandidate(2)
	cand.Characters[0].FirstQuote = "Mina sailed beneath a silver moon." // Mina (c1) drops
	cand.Beats[1].CharacterKeys = []string{"c2"}                         // six beat bound to Wren only
	ov, cand2, _, err := parseCandidate("a1", doc, 2, mustRaw(t, cand))
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Characters) != 1 || ov.Characters[0].Name != "Wren" {
		t.Fatalf("cast = %+v, want Wren only", ov.Characters)
	}
	if len(cand2.Characters) != 1 || cand2.Characters[0].Key != "c2" {
		t.Fatalf("filtered candidate cast misaligned: %+v", cand2.Characters)
	}
	if len(ov.Beats) != 1 || ov.Beats[0].Title != "The bell book records six passengers" {
		t.Fatalf("beats = %+v, want only the six-passenger beat", ov.Beats)
	}
	if len(ov.Beats[0].CharacterIDs) != 1 || ov.Beats[0].CharacterIDs[0] != ov.Characters[0].ID {
		t.Fatalf("surviving beat IDs misaligned: %+v", ov.Beats[0].CharacterIDs)
	}
	pub := buildPublished(ov, cand2, 2)
	if len(pub.Characters) != 1 || pub.Characters[0].Name != "Wren" ||
		pub.Characters[0].FirstQuote != "“Call me Wren,” she said." {
		t.Fatalf("published character misaligned: %+v", pub.Characters)
	}
	if len(pub.Beats) != 1 || pub.Beats[0].Quote != sixPassengersQuoteForTest() {
		t.Fatalf("published beat misaligned: %+v", pub.Beats)
	}
}

func mustRaw(t *testing.T, c candidate) []byte {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// M5 probes: name change at the same anchor, quote-length change, and
// thread earliest-anchor stability.
func TestAnchorIDStabilityProbes(t *testing.T) {
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	// Name change, same anchor passage: restricted Wren vs whole Lúcia.
	ovR, _, _, err := parseCandidate("a1", doc, 2, mustRaw(t, bellCandidate(2)))
	if err != nil {
		t.Fatal(err)
	}
	ovW, _, _, err := parseCandidate("a1", doc, 4, mustRaw(t, bellCandidate(0)))
	if err != nil {
		t.Fatal(err)
	}
	wren, _ := findChar(ovR, "Wren")
	lucia, _ := findChar(ovW, "Lúcia Vale")
	if wren.ID == "" || wren.ID != lucia.ID {
		t.Fatalf("name change at same anchor changed ID: %q vs %q", wren.ID, lucia.ID)
	}

	// Quote-length change with the same start and anchor: same ID.
	long := bellCandidate(2)
	long.Characters[0].FirstQuote = "Mina opened the ferry office for the first time in eleven years. She shook a nest of receipts out of the till."
	ovLong, _, _, err := parseCandidate("a1", doc, 2, mustRaw(t, long))
	if err != nil {
		t.Fatal(err)
	}
	minaShort, _ := findChar(ovR, "Mina")
	minaLong, _ := findChar(ovLong, "Mina")
	if minaShort.ID != minaLong.ID {
		t.Fatal("quote length change changed ID", minaShort.ID, minaLong.ID)
	}

	// Thread: citing the later (ch3) quote directly vs an earlier
	// (ch2) beat referencing the thread yields the earliest-anchor ID.
	early := candidate{
		Characters: []candCharacter{minaChar()},
		Beats:      []candBeat{},
		Threads: []candThread{{
			Key: "t1", Title: "Crossing count",
			Quote: "On the final crossing of the Heron, exactly six passengers came home.", Chapter: 2,
		}},
	}
	lateWithEarlyBeat := candidate{
		Characters: []candCharacter{minaChar()},
		Beats: []candBeat{{
			Key: "b1", Title: "Book entry", Kind: "discovery", Chapter: 2, RevealChapter: 2,
			CharacterKeys: []string{"c1"}, ThreadKeys: []string{"t1"},
			Quote: "On the final crossing of the Heron, exactly six passengers came home.",
		}},
		Threads: []candThread{{
			Key: "t1", Title: "Crossing count",
			Quote: "On the final crossing of the Heron, exactly seven passengers came home.", Chapter: 3,
		}},
	}
	ovE, _, _, err := parseCandidate("a1", doc, 4, mustRaw(t, early))
	if err != nil {
		t.Fatal(err)
	}
	ovL, _, _, err := parseCandidate("a1", doc, 4, mustRaw(t, lateWithEarlyBeat))
	if err != nil {
		t.Fatal(err)
	}
	if ovE.Threads[0].ID != ovL.Threads[0].ID {
		t.Fatal("earliest-anchor thread ID not stable", ovE.Threads[0].ID, ovL.Threads[0].ID)
	}
}

// M5 minor: collisions at the same anchor become deterministic
// occurrence ordinals instead of rejecting the whole candidate.
func TestSameAnchorOccurrenceOrdinals(t *testing.T) {
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	// Same normalized name + passage twice (two local entries).
	dup := bellCandidate(0)
	d := minaChar()
	d.Key = "c9"
	dup.Characters = append(dup.Characters, d)
	ov, _, _, err := parseCandidate("a1", doc, 4, mustRaw(t, dup))
	if err != nil {
		t.Fatal("same-anchor duplicate rejected instead of ordinalized", err)
	}
	minas := 0
	ids := map[string]bool{}
	for _, c := range ov.Characters {
		if c.Name == "Mina" {
			minas++
			ids[c.ID] = true
		}
	}
	if minas != 2 || len(ids) != 2 {
		t.Fatal("same-anchor Minas not distinct by ordinal", ov.Characters)
	}

	// Same-titled beats of different kinds at the same passage.
	two := candidate{
		Characters: []candCharacter{minaChar()},
		Beats: []candBeat{
			{
				Key: "b1", Title: "Same title", Kind: "discovery", Chapter: 2, RevealChapter: 2,
				CharacterKeys: []string{"c1"}, ThreadKeys: []string{},
				Quote: "On the final crossing of the Heron, exactly six passengers came home.",
			},
			{
				Key: "b2", Title: "Same title", Kind: "choice", Chapter: 2, RevealChapter: 2,
				CharacterKeys: []string{"c1"}, ThreadKeys: []string{},
				Quote: "On the final crossing of the Heron, exactly six passengers came home.",
			},
		},
		Threads: []candThread{},
	}
	ov2, _, _, err := parseCandidate("a1", doc, 4, mustRaw(t, two))
	if err != nil {
		t.Fatal(err)
	}
	if len(ov2.Beats) != 2 || ov2.Beats[0].ID == ov2.Beats[1].ID {
		t.Fatal("same-anchor beats conflated", ov2.Beats)
	}
}

func incompleteResponse() *http.Response {
	env := map[string]any{
		"id": "resp_local", "model": savant.Model, "status": "incomplete",
		"incomplete_details": map[string]any{"reason": "max_output_tokens"},
		"usage": map[string]any{
			"input_tokens": 100, "input_tokens_details": map[string]any{"cached_tokens": 80},
			"output_tokens": 24, "output_tokens_details": map[string]any{"reasoning_tokens": 18},
			"total_tokens": 124,
		},
		"output": []any{map[string]any{
			"type": "message", "status": "incomplete", "role": "assistant", "phase": "final_answer",
			"content": []any{map[string]any{"type": "output_text", "text": `{"characters":`}},
		}},
	}
	raw, _ := json.Marshal(env)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(raw))),
	}
}

// Minor: ProviderUsage sums every attempt in the window (shrink retry).
func TestProviderUsageSumsAttempts(t *testing.T) {
	whole := mustJSON(t, bellCandidate(0))
	ft := &fakeTransport{raw: func(call int, _ []byte) *http.Response {
		if call == 1 {
			return incompleteResponse()
		}
		return completedResponse(whole)
	}}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	res, err := h.svc.Run(t.Context(), "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 || res.CacheHit {
		t.Fatalf("calls=%d cacheHit=%v, want shrink retry then success", ft.count(), res.CacheHit)
	}
	if res.ProviderUsage == nil || res.ProviderUsage.Input != 200 || res.ProviderUsage.CachedInput != 160 ||
		res.ProviderUsage.Output != 48 || res.ProviderUsage.Total != 248 {
		t.Fatalf("usage not summed across attempts: %+v", res.ProviderUsage)
	}
}

// Minor: prompt version is derived from the prompt text hash.
func TestOverviewVersionDerivedFromPrompt(t *testing.T) {
	sum := sha256.Sum256([]byte(prompts.Overview))
	want := "overview-v" + hex.EncodeToString(sum[:])[:12]
	if prompts.OverviewVersion != want {
		t.Fatalf("OverviewVersion = %q, want %q", prompts.OverviewVersion, want)
	}
}

// Evidence counts are surfaced per run.
func TestEvidenceCountsSurfaced(t *testing.T) {
	ft := &fakeTransport{handler: bellHandler(t)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	res, err := h.svc.Run(t.Context(), "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	// Whole candidate: 3 firsts + 1 alias + 4 beats + 1 thread.
	if res.EvidenceCounts.Exact != 9 || res.EvidenceCounts.Ambiguous != 0 || res.EvidenceCounts.Rejected != 0 {
		t.Fatalf("evidence counts = %+v, want 9 exact", res.EvidenceCounts)
	}
}
