package atlas

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

func mustJSONScenes(t *testing.T, c candScenes) string {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// scenesHandler serves overview candidates from bellHandler and the
// given scenes candidate for scenes-stage requests (identified by
// the scenes instruction text, which the overview/beats prompts
// never contain).
func scenesHandler(t *testing.T, scenes string) func(int, []byte) string {
	t.Helper()
	ov := bellHandler(t)
	return func(call int, body []byte) string {
		switch {
		case bytes.Contains(body, []byte("Extract ordered scenes")):
			return scenes
		case bytes.Contains(body, []byte("Extract finer story detail")):
			return `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
		default:
			return ov(call, body)
		}
	}
}

// Whole-work registry refs (content order): char1=Lúcia Vale,
// char2=Mina, char3=Teo. Teo is mentioned in chapter 2 ("Has Teo
// seen this?" / "Teo is still in Reykjavík") but absent from the
// office; chapter 3 is Mina's recollection of the earlier crossing.
func wholeScenesCandidate() candScenes {
	return candScenes{
		Scenes: []candScene{
			{
				Key: "s1", Location: "ferry office",
				StartQuote: "At low tide, Mina opened the ferry office for the first time in eleven years.", StartChapter: 1,
				EndQuote: "Out beyond the windows, the river had begun to cover the road.", EndChapter: 1,
				Participants: []candParticipant{
					{CharacterRef: "char2", Role: "present"},
					{CharacterRef: "char1", Role: "present"},
				},
			},
			{
				Key: "s2", Location: "",
				StartQuote: "Wren lifted the book to the light.", StartChapter: 2,
				EndQuote: "Beside the line, someone had drawn six small circles and filled each with a dot of ink.", EndChapter: 2,
				Participants: []candParticipant{
					{CharacterRef: "char2", Role: "present"},
					{CharacterRef: "char1", Role: "present"},
					{CharacterRef: "char3", Role: "mention"},
				},
			},
			{
				// Chapter 3 never names Lúcia/Wren (only "the girl"),
				// so participant grounding admits Mina's
				// recollection only; an unnamed recollected
				// participant is omitted, not invented.
				Key: "s3", Location: "",
				StartQuote: "Eleven years earlier, Mina had been small enough to sit on the ferryman’s tool chest.", StartChapter: 3,
				EndQuote: "Mina remembered the small brass disc swinging from the girl’s wrist, and how it had rung against the rail.", EndChapter: 3,
				Participants: []candParticipant{
					{CharacterRef: "char2", Role: "recollection"},
				},
			},
			{
				Key: "s4", Location: "office",
				StartQuote: "Back in the office, Mina rubbed the token clean on her sleeve.", StartChapter: 4,
				EndQuote: "She left the old entry alone.", EndChapter: 4,
				Participants: []candParticipant{
					{CharacterRef: "char2", Role: "present"},
					{CharacterRef: "char1", Role: "present"},
				},
			},
		},
		Relations: []candRelation{
			{
				Key: "r1", FromRef: "char2", ToRef: "char1", Kind: "ally", Direction: "mutual", SceneKey: "s1",
				Chapter: 1, Quote: "Mina caught the woman’s elbow just before the rotten board gave way.",
			},
			{
				Key: "r2", FromRef: "char2", ToRef: "char1", Kind: "estranged", Direction: "mutual", SceneKey: "s2",
				Chapter: 2, Quote: "Mina read the last entry aloud.",
			},
			{
				Key: "r3", FromRef: "char2", ToRef: "char1", Kind: "ally", Direction: "mutual", SceneKey: "s4",
				Chapter: 4, Quote: "Wren nodded. “My name is Lúcia Vale. I was the one who helped you onto the Heron.”",
			},
		},
	}
}

// Restricted (through chapter 2) registry refs: char1=Mina,
// char2=Wren. Teo has no cast entry at this limit at all.
func restrictedScenesCandidate() candScenes {
	return candScenes{
		Scenes: []candScene{
			{
				Key: "s1", Location: "ferry office",
				StartQuote: "At low tide, Mina opened the ferry office for the first time in eleven years.", StartChapter: 1,
				EndQuote: "Out beyond the windows, the river had begun to cover the road.", EndChapter: 1,
				Participants: []candParticipant{
					{CharacterRef: "char1", Role: "present"},
					{CharacterRef: "char2", Role: "present"},
				},
			},
			{
				Key: "s2", Location: "",
				StartQuote: "Wren lifted the book to the light.", StartChapter: 2,
				EndQuote: "Beside the line, someone had drawn six small circles and filled each with a dot of ink.", EndChapter: 2,
				Participants: []candParticipant{
					{CharacterRef: "char1", Role: "present"},
					{CharacterRef: "char2", Role: "present"},
				},
			},
		},
		Relations: []candRelation{
			{
				Key: "r1", FromRef: "char1", ToRef: "char2", Kind: "ally", Direction: "mutual", SceneKey: "s1",
				Chapter: 1, Quote: "Mina caught the woman’s elbow just before the rotten board gave way.",
			},
		},
	}
}

func participantRole(t *testing.T, sc SceneView, name string) string {
	t.Helper()
	for _, p := range sc.Participants {
		if p.CharacterName == name {
			return p.Role
		}
	}
	t.Fatalf("scene %s has no participant %q: %+v", sc.LocalKey, name, sc.Participants)
	return ""
}

func sceneByLocalKey(t *testing.T, scenes []SceneView, key string) SceneView {
	t.Helper()
	for _, sc := range scenes {
		if sc.LocalKey == key {
			return sc
		}
	}
	t.Fatalf("missing scene %q in %+v", key, scenes)
	return SceneView{}
}

func singleEdgeKind(t *testing.T, view RelationsView) string {
	t.Helper()
	if len(view.Edges) != 1 {
		t.Fatalf("edges = %+v, want exactly one", view.Edges)
	}
	return view.Edges[0].Kind
}

func TestScenesSchemaCompiles(t *testing.T) {
	_, err := savant.Estimate(savant.Request{
		Instructions: "extract", Edition: "edition-1", Source: "source text",
		Task: "scenes", CacheKey: "test-key", MaxOutputTokens: 1024, Schema: ScenesSchema(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if ScenesSchema().Name != ScenesSchemaName {
		t.Fatal("schema name drift")
	}
}

// Done-when (1): the fixture's absent character never gains a
// meeting — Teo is mentioned in chapter 2 but present nowhere;
// present characters are present, recollected ones stay distinct.
// Done-when (2): moving a relationship query backwards restores
// earlier edges and excludes later changes, with no provider calls.
func TestScenesPresenceRolesAndRelationsAsOf(t *testing.T) {
	sceneText := mustJSONScenes(t, wholeScenesCandidate())
	ft := &fakeTransport{handler: scenesHandler(t, sceneText)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()

	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	minID := findCharID(t, ovRes.Overview, "Mina")
	luciaID := findCharID(t, ovRes.Overview, "Lúcia Vale")
	teoID := findCharID(t, ovRes.Overview, "Teo")

	res, err := h.svc.RunScenes(ctx, "alice", analysisID, session, ScenesRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 || res.CacheHit {
		t.Fatalf("calls=%d cacheHit=%v, want overview+scenes calls and a miss", ft.count(), res.CacheHit)
	}
	if len(res.Scenes) != 4 || len(res.Relations) != 3 {
		t.Fatalf("published scenes/relations = %+v / %+v", res.Scenes, res.Relations)
	}
	for i, want := range []string{"s1", "s2", "s3", "s4"} {
		if res.Scenes[i].LocalKey != want || res.Scenes[i].Chapter != i+1 {
			t.Fatalf("scene %d = %+v, want %s in chapter %d (telling order)", i, res.Scenes[i], want, i+1)
		}
		if !strings.HasPrefix(res.Scenes[i].ID, "scene_") {
			t.Fatalf("scene ID not Go-derived: %+v", res.Scenes[i])
		}
	}
	if res.Scenes[0].ID == res.Scenes[1].ID {
		t.Fatal("distinct scenes share an ID")
	}
	for _, r := range res.Relations {
		if !strings.HasPrefix(r.ID, "rel_") {
			t.Fatalf("relation ID not Go-derived: %+v", r)
		}
	}
	s1 := sceneByLocalKey(t, res.Scenes, "s1")
	s2 := sceneByLocalKey(t, res.Scenes, "s2")
	s3 := sceneByLocalKey(t, res.Scenes, "s3")
	if s1.Location != "ferry office" {
		t.Fatalf("s1 location = %q, want grounded %q", s1.Location, "ferry office")
	}
	// (1) Presence vs mention vs recollection.
	if got := participantRole(t, s2, "Teo"); got != RoleMention {
		t.Fatalf("Teo role in s2 = %q, want mention (he is talked about, absent in Reykjavík)", got)
	}
	if got := participantRole(t, s2, "Mina"); got != RolePresent {
		t.Fatalf("Mina role in s2 = %q, want present", got)
	}
	if got := participantRole(t, s3, "Mina"); got != RoleRecollection {
		t.Fatalf("Mina role in s3 = %q, want recollection", got)
	}
	// Lúcia is never named in chapter 3's span, so grounding admits
	// no s3 participant for her at all (documented residual: only
	// named participants are recorded).
	if len(s3.Participants) != 1 {
		t.Fatalf("s3 participants = %+v, want Mina only (Lúcia unnamed in span)", s3.Participants)
	}
	for _, sc := range res.Scenes {
		for _, p := range sc.Participants {
			if p.CharacterID == teoID && p.Role == RolePresent {
				t.Fatalf("absent Teo recorded as present in scene %s", sc.LocalKey)
			}
			if p.CharacterID == teoID && p.CharacterName != "Teo" {
				t.Fatalf("Teo participant lost its cast name: %+v", p)
			}
		}
	}
	if meetings, err := h.svc.Meetings(ctx, "alice", analysisID, 0, teoID); err != nil || len(meetings) != 0 {
		t.Fatalf("Teo gained a meeting from being mentioned: %+v %v", meetings, err)
	}
	wantPresent := map[string]bool{"s1": true, "s2": true, "s4": true}
	for _, tc := range []struct{ id, name string }{{minID, "Mina"}, {luciaID, "Lúcia Vale"}} {
		meetings, err := h.svc.Meetings(ctx, "alice", analysisID, 0, tc.id)
		if err != nil {
			t.Fatal(err)
		}
		if len(meetings) != 3 {
			t.Fatalf("%s meetings = %+v, want s1/s2/s4 only (never the recollection s3)", tc.name, meetings)
		}
		for _, m := range meetings {
			if !wantPresent[m.LocalKey] {
				t.Fatalf("%s has a present meeting in %s: %+v", tc.name, m.LocalKey, m)
			}
		}
	}
	// Evidence resolves for every scene anchor and transition.
	for _, sc := range res.Scenes {
		for _, tc := range []struct {
			id string
			p  *evidence.Passage
		}{
			{sc.StartEvidenceID, sc.StartPassage}, {sc.EndEvidenceID, sc.EndPassage},
		} {
			if tc.id == "" || tc.p == nil {
				t.Fatalf("scene %s anchor unverified: %+v", sc.LocalKey, sc)
			}
			got, err := h.db.Evidence(ctx, "alice", analysisID, 4, tc.id)
			if err != nil || got != *tc.p {
				t.Fatalf("scene %s evidence does not resolve: %v", sc.LocalKey, err)
			}
		}
	}

	// (2) As-of queries fold persisted transitions only. Snapshot
	// the provider count: no query below may dispatch a call.
	callsBefore := ft.count()
	check := func(name string, view RelationsView, err error, wantKind string, wantTransitions int) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := singleEdgeKind(t, view); got != wantKind {
			t.Fatalf("%s kind = %q, want %q (edges %+v)", name, got, wantKind, view.Edges)
		}
		if len(view.Transitions) != wantTransitions {
			t.Fatalf("%s transitions = %d, want %d", name, len(view.Transitions), wantTransitions)
		}
		e := view.Edges[0]
		pair := map[string]bool{e.FromCharacterID: true, e.ToCharacterID: true}
		if !pair[minID] || !pair[luciaID] || len(pair) != 2 {
			t.Fatalf("%s edge is not the Mina-Lúcia pair: %+v", name, e)
		}
		if e.EvidenceID == "" || e.Passage == nil {
			t.Fatalf("%s edge has no cited evidence: %+v", name, e)
		}
	}
	v, err := h.svc.RelationsAsOfScene(ctx, "alice", analysisID, 0, s1.ID)
	check("as-of s1", v, err, "ally", 1)
	v, err = h.svc.RelationsAsOfScene(ctx, "alice", analysisID, 0, s2.ID)
	check("as-of s2", v, err, "estranged", 2)
	v, err = h.svc.RelationsAsOfScene(ctx, "alice", analysisID, 0, s3.ID)
	check("as-of s3 (estranged still in force)", v, err, "estranged", 2)
	v, err = h.svc.RelationsAsOfScene(ctx, "alice", analysisID, 0, res.Scenes[3].ID)
	check("as-of s4 (restored ally)", v, err, "ally", 3)
	v, err = h.svc.RelationsAsOfChapter(ctx, "alice", analysisID, 0, 1)
	check("as-of chapter 1", v, err, "ally", 1)
	v, err = h.svc.RelationsAsOfChapter(ctx, "alice", analysisID, 0, 3)
	check("as-of chapter 3", v, err, "estranged", 2)
	v, err = h.svc.CurrentRelations(ctx, "alice", analysisID, 0)
	check("current", v, err, "ally", 3)

	// Reads (list/single/meetings) also make no provider calls.
	list, err := h.svc.ListScenes(ctx, "alice", analysisID, 0)
	if err != nil || len(list) != 4 {
		t.Fatalf("ListScenes = %+v %v", list, err)
	}
	if got, err := h.svc.Scene(ctx, "alice", analysisID, 0, s3.ID); err != nil || got.ID != s3.ID {
		t.Fatal("Scene does not resolve", got, err)
	}
	if ft.count() != callsBefore {
		t.Fatalf("queries dispatched provider calls: %d -> %d", callsBefore, ft.count())
	}
	// Foreign/unknown/other-owner are indistinguishable ErrNotFound.
	for _, tc := range []struct {
		name string
		fn   func() error
	}{
		{"foreign scene", func() error { _, err := h.svc.Scene(ctx, "bob", analysisID, 0, s1.ID); return err }},
		{"unknown scene", func() error { _, err := h.svc.Scene(ctx, "alice", analysisID, 0, "scene_unknown"); return err }},
		{"foreign as-of", func() error { _, err := h.svc.RelationsAsOfScene(ctx, "bob", analysisID, 0, s1.ID); return err }},
		{"unknown as-of", func() error {
			_, err := h.svc.RelationsAsOfScene(ctx, "alice", analysisID, 0, "scene_unknown")
			return err
		}},
		{"unknown meetings character", func() error { _, err := h.svc.Meetings(ctx, "alice", analysisID, 0, "char_unknown"); return err }},
		{"foreign meetings", func() error { _, err := h.svc.Meetings(ctx, "bob", analysisID, 0, teoID); return err }},
		{"as-of chapter zero", func() error { _, err := h.svc.RelationsAsOfChapter(ctx, "alice", analysisID, 0, 0); return err }},
		{"as-of chapter beyond work", func() error { _, err := h.svc.RelationsAsOfChapter(ctx, "alice", analysisID, 0, 99); return err }},
	} {
		if err := tc.fn(); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("%s: %v, want ErrNotFound", tc.name, err)
		}
	}
}

// Done-when replay: identical content replays with stable IDs, no
// new provider call, and no duplicated stored rows.
func TestScenesReplayPreservesIDs(t *testing.T) {
	sceneText := mustJSONScenes(t, wholeScenesCandidate())
	ft := &fakeTransport{handler: scenesHandler(t, sceneText)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	req := ScenesRequest{RangeLo: 1, RangeHi: 4}
	first, err := h.svc.RunScenes(ctx, "alice", analysisID, session, req)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 {
		t.Fatal(ft.count())
	}
	second, err := h.svc.RunScenes(ctx, "alice", analysisID, session, req)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 2 {
		t.Fatalf("replay dispatched a provider call: %d", ft.count())
	}
	if !second.CacheHit || second.ProviderUsage != nil {
		t.Fatalf("replay receipts wrong: %+v", second)
	}
	if second.JobID != first.JobID || second.Revision != first.Revision {
		t.Fatal("replay changed the stage identity")
	}
	if len(second.Scenes) != len(first.Scenes) || len(second.Relations) != len(first.Relations) {
		t.Fatal("replay changed the published scenes layer")
	}
	for i := range first.Scenes {
		if first.Scenes[i].ID != second.Scenes[i].ID ||
			first.Scenes[i].StartEvidenceID != second.Scenes[i].StartEvidenceID {
			t.Fatalf("replay changed scene %d identity/evidence", i)
		}
	}
	for i := range first.Relations {
		if first.Relations[i].ID != second.Relations[i].ID {
			t.Fatalf("replay changed relation %d identity", i)
		}
	}
	stored, err := h.db.Scenes(ctx, "alice", analysisID, 0)
	if err != nil || len(stored.Scenes) != 4 || len(stored.Relations) != 3 {
		t.Fatalf("replay duplicated rows: %+v %v", stored, err)
	}
}

// Done-when (5): restricted scenes are generated from the
// restricted prefix only; no future scene, character or transition
// surfaces under the restricted limit.
func TestRestrictedScenesContainNoFutureData(t *testing.T) {
	wholeText := mustJSONScenes(t, wholeScenesCandidate())
	restrictedText := mustJSONScenes(t, restrictedScenesCandidate())
	ov := bellHandler(t)
	ft := &fakeTransport{handler: func(call int, body []byte) string {
		if bytes.Contains(body, []byte("Extract ordered scenes")) {
			if bytes.Contains(body, []byte("Lúcia")) {
				return wholeText
			}
			return restrictedText
		}
		if bytes.Contains(body, []byte("Extract finer story detail")) {
			return `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
		}
		return ov(call, body)
	}}
	h := newHarness(t, ft)
	ctx := t.Context()
	workID, analysisID, wholeSession := h.book(t, "alice", bellSource(t))

	wholeOv, err := h.svc.Run(ctx, "alice", analysisID, wholeSession)
	if err != nil {
		t.Fatal(err)
	}
	teoID := findCharID(t, wholeOv.Overview, "Teo")
	wholeRes, err := h.svc.RunScenes(ctx, "alice", analysisID, wholeSession, ScenesRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatal(err)
	}
	s3ID := sceneByLocalKey(t, wholeRes.Scenes, "s3").ID

	limitedSession := h.sessionThrough(t, "alice", workID, 2)
	if _, err := h.svc.Run(ctx, "alice", analysisID, limitedSession); err != nil {
		t.Fatal(err)
	}
	callsBefore := ft.count()
	res, err := h.svc.RunScenes(ctx, "alice", analysisID, limitedSession, ScenesRequest{RangeLo: 1, RangeHi: 2})
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != callsBefore+1 {
		t.Fatalf("scenes calls = %d, want exactly one more", ft.count())
	}
	body := ft.body(ft.count() - 1)
	if strings.Contains(body, "Lúcia") || strings.Contains(body, "seven passengers") {
		t.Fatal("restricted scenes request leaked later source into the prompt")
	}
	if !strings.Contains(body, "six passengers") {
		t.Fatal("restricted scenes request lost the permitted prefix")
	}
	if len(res.Scenes) != 2 {
		t.Fatalf("restricted scenes = %+v, want s1/s2 only", res.Scenes)
	}
	for _, sc := range res.Scenes {
		if sc.Chapter > 2 || sc.EndChapter > 2 {
			t.Fatalf("restricted scene beyond limit: %+v", sc)
		}
		for _, p := range sc.Participants {
			if p.CharacterName == "Teo" || strings.Contains(p.CharacterName, "Lúcia") {
				t.Fatalf("restricted scene surfaced a later-limit character: %+v", p)
			}
		}
	}
	view, err := h.svc.CurrentRelations(ctx, "alice", analysisID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := singleEdgeKind(t, view); got != "ally" {
		t.Fatalf("restricted current kind = %q, want ally", got)
	}
	for _, tr := range view.Transitions {
		if tr.Chapter > 2 {
			t.Fatalf("restricted transition beyond limit: %+v", tr)
		}
	}
	// Whole-work-only IDs and chapters do not resolve here.
	if _, err := h.svc.Scene(ctx, "alice", analysisID, 2, s3ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("later-limit scene resolved under restriction", err)
	}
	if _, err := h.svc.RelationsAsOfScene(ctx, "alice", analysisID, 2, s3ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("later-limit as-of scene resolved under restriction", err)
	}
	if _, err := h.svc.RelationsAsOfChapter(ctx, "alice", analysisID, 2, 3); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("as-of beyond the restricted limit resolved", err)
	}
	if _, err := h.svc.Meetings(ctx, "alice", analysisID, 2, teoID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("whole-work-only Teo resolved under restriction", err)
	}
}

// Done-when (2)+(3) at the atlas layer: contradictory or
// overlapping scene ranges, out-of-order anchors, dangling
// participant/relation refs, ungrounded locations and cross-range
// evidence publish nothing.
func TestInvalidScenesCandidatesRejected(t *testing.T) {
	cases := []struct {
		name    string
		rangeHi int // 0 means 4.
		mutate  func(c *candScenes)
	}{
		{"overlapping scenes", 0, func(c *candScenes) {
			c.Scenes[1].StartQuote = "They both laughed."
			c.Scenes[1].StartChapter = 1
			c.Scenes[1].EndQuote = "Out beyond the windows, the river had begun to cover the road."
			c.Scenes[1].EndChapter = 1
		}},
		{"out-of-order anchors", 0, func(c *candScenes) {
			c.Scenes[0].StartQuote, c.Scenes[0].EndQuote = c.Scenes[0].EndQuote, c.Scenes[0].StartQuote
		}},
		{"dangling participant ref", 0, func(c *candScenes) {
			c.Scenes[0].Participants[0].CharacterRef = "char9"
		}},
		{"duplicate participant", 0, func(c *candScenes) {
			c.Scenes[0].Participants = append(c.Scenes[0].Participants,
				candParticipant{CharacterRef: "char2", Role: "mention"})
		}},
		{"invalid role", 0, func(c *candScenes) {
			c.Scenes[0].Participants[0].Role = "attending"
		}},
		{"ungrounded location", 0, func(c *candScenes) {
			c.Scenes[0].Location = "moonlit castle"
		}},
		{"present participant not named in scene", 0, func(c *candScenes) {
			// Teo as present in the chapter-1 office scene: his
			// name never occurs in that span (zero-support
			// presence), so grounding rejects it even though the
			// same span legitimately grounds Mina and Wren.
			c.Scenes[0].Participants = append(c.Scenes[0].Participants,
				candParticipant{CharacterRef: "char3", Role: "present"})
		}},
		{"overlapping anchor passages", 0, func(c *candScenes) {
			// End anchor is a prefix inside the start anchor's
			// passage (different passages, overlapping ranges).
			c.Scenes[0].EndQuote = "Mina opened the ferry office"
			c.Scenes[0].EndChapter = 1
		}},
		{"relation endpoint not named in evidence or scene", 0, func(c *candScenes) {
			// Teo->Mina on Mina's chapter-1 elbow quote inside s1:
			// Teo is named nowhere in the quote or the s1 span.
			c.Relations[0].FromRef = "char3"
		}},
		{"scene-less relation endpoint not in quote", 0, func(c *candScenes) {
			// No linked scene to fall back on: Lúcia/Wren is not
			// named in the elbow quote at all.
			c.Relations[0].SceneKey = ""
		}},
		{"no participants", 0, func(c *candScenes) {
			c.Scenes[0].Participants = []candParticipant{}
		}},
		{"dangling relation ref", 0, func(c *candScenes) {
			c.Relations[0].FromRef = "char9"
		}},
		{"relation to self", 0, func(c *candScenes) {
			c.Relations[0].ToRef = c.Relations[0].FromRef
		}},
		{"invalid relation kind", 0, func(c *candScenes) {
			c.Relations[0].Kind = "bosses"
		}},
		{"mutual kind directed", 0, func(c *candScenes) {
			c.Relations[0].Direction = "directed"
		}},
		{"unknown relation scene", 0, func(c *candScenes) {
			c.Relations[0].SceneKey = "s9"
		}},
		{"relation evidence outside its scene", 0, func(c *candScenes) {
			c.Relations[0].Quote = "My name is Lúcia Vale."
			c.Relations[0].Chapter = 4
		}},
		{"unverified start quote", 0, func(c *candScenes) {
			c.Scenes[0].StartQuote = "Mina sailed beneath a silver moon."
		}},
		{"evidence beyond requested range", 3, func(c *candScenes) {
			// Whole candidate requested with RangeHi=3: chapter 4
			// scenes/evidence lie outside the bounded request.
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cand := wholeScenesCandidate()
			tc.mutate(&cand)
			sceneText := mustJSONScenes(t, cand)
			ft := &fakeTransport{handler: scenesHandler(t, sceneText)}
			h := newHarness(t, ft)
			_, analysisID, session := h.book(t, "alice", bellSource(t))
			ctx := t.Context()
			ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
			if err != nil {
				t.Fatal(err)
			}
			hi := tc.rangeHi
			if hi == 0 {
				hi = 4
			}
			res, err := h.svc.RunScenes(ctx, "alice", analysisID, session, ScenesRequest{RangeLo: 1, RangeHi: hi})
			// A faulty scene, participant or relation is dropped on its
			// own; what remains must still be grounded and in range.
			if err == nil {
				assertSafeScenes(t, res, ovRes.Overview, hi, string(bellSource(t)))
				return
			}
			if !errors.Is(err, savant.ErrOutput) {
				t.Fatalf("run err = %v, want savant.ErrOutput", err)
			}
			projections, err := h.db.StageProjections(ctx, "alice", analysisID, ScenesStageName, 0)
			if err != nil || len(projections) != 0 {
				t.Fatalf("invalid candidate published a scenes stage: %v %v", projections, err)
			}
			list, err := h.svc.ListScenes(ctx, "alice", analysisID, 0)
			if err != nil || len(list) != 0 {
				t.Fatalf("invalid candidate left scenes: %+v %v", list, err)
			}
			view, err := h.svc.CurrentRelations(ctx, "alice", analysisID, 0)
			if err != nil || len(view.Edges) != 0 || len(view.Transitions) != 0 {
				t.Fatalf("invalid candidate left relations: %+v %v", view, err)
			}
		})
	}
}

// Cast-replace invalidation: an identical-ID overview replay
// preserves the scenes layer; changing the character ID set
// (Teo relabelled) deletes it and supersedes its stage rows, and
// every read fails closed with ErrNotFound.
func TestScenesCastReplaceInvalidatesFailClosed(t *testing.T) {
	sceneText := mustJSONScenes(t, wholeScenesCandidate())
	ft := &fakeTransport{handler: scenesHandler(t, sceneText)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunScenes(ctx, "alice", analysisID, session, ScenesRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatal(err)
	}
	s1ID := res.Scenes[0].ID
	teoID := findCharID(t, ovRes.Overview, "Teo")

	// Identical overview replay preserves scenes.
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	if list, err := h.svc.ListScenes(ctx, "alice", analysisID, 0); err != nil || len(list) != 4 {
		t.Fatalf("identical replay lost scenes: %+v %v", list, err)
	}

	_, overviewRevision, err := h.db.StageProjection(ctx, "alice", analysisID, StageName, 0)
	if err != nil {
		t.Fatal(err)
	}
	rec := store.CastRecord{StageRevision: overviewRevision}
	for i, c := range ovRes.Overview.Characters {
		id := c.ID
		if c.Name == "Teo" {
			id = "char_teo_relabelled"
		}
		rec.Characters = append(rec.Characters, store.CastCharacterRecord{
			StableID: id, LocalKey: c.LocalKey, Ordinal: i, Name: c.Name, Unresolved: c.Unresolved,
			Evidence: evidence.Candidate{Quote: c.FirstQuote, Chapter: c.FirstChapter},
		})
	}
	for i, b := range ovRes.Overview.Beats {
		rec.Beats = append(rec.Beats, store.CastBeatRecord{
			StableID: b.ID, LocalKey: b.LocalKey, Ordinal: i, Title: b.Title, Kind: b.Kind,
			RevealChapter: b.RevealChapter, CharacterIDs: b.CharacterIDs, ThreadIDs: b.ThreadIDs,
			Evidence: evidence.Candidate{Quote: b.Quote, Chapter: b.Chapter},
		})
	}
	for i, th := range ovRes.Overview.Threads {
		rec.Threads = append(rec.Threads, store.CastThreadRecord{
			StableID: th.ID, LocalKey: th.LocalKey, Ordinal: i, Title: th.Title,
			Evidence: evidence.Candidate{Quote: th.Quote, Chapter: th.Chapter},
		})
	}
	if _, err := h.db.UpsertCast(ctx, "alice", analysisID, 0, 4, rec); err != nil {
		t.Fatal(err)
	}
	stored, err := h.db.Scenes(ctx, "alice", analysisID, 0)
	if err != nil || len(stored.Scenes) != 0 || len(stored.Relations) != 0 {
		t.Fatalf("cast ID change left scenes rows: %+v %v", stored, err)
	}
	if projections, err := h.db.StageProjections(ctx, "alice", analysisID, ScenesStageName, 0); err != nil || len(projections) != 0 {
		t.Fatalf("scenes projections after relabel = %d %v, want 0 (superseded)", len(projections), err)
	}
	if _, _, err := h.db.StageProjection(ctx, "alice", analysisID, StageName, 0); err != nil {
		t.Fatal("overview stage row was superseded by relabel: ", err)
	}
	if list, err := h.svc.ListScenes(ctx, "alice", analysisID, 0); err != nil || len(list) != 0 {
		t.Fatalf("invalidated scenes listed: %+v %v", list, err)
	}
	if _, err := h.svc.Scene(ctx, "alice", analysisID, 0, s1ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("invalidated scene resolved", err)
	}
	if _, err := h.svc.RelationsAsOfScene(ctx, "alice", analysisID, 0, s1ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("invalidated as-of scene resolved", err)
	}
	if _, err := h.svc.Meetings(ctx, "alice", analysisID, 0, teoID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("relabelled Teo ID resolved", err)
	}
	if view, err := h.svc.CurrentRelations(ctx, "alice", analysisID, 0); err != nil || len(view.Edges) != 0 {
		t.Fatalf("invalidated relations surfaced: %+v %v", view, err)
	}
}

// Read-path revalidation (the second belt): stored scenes whose
// participants, or transitions whose parties/scenes, no longer
// exist in the current cast are dropped, never surfaced.
func TestValidStoredScenesDropsDangling(t *testing.T) {
	mkPassage := func(chapter, start, end int) *evidence.Passage {
		return &evidence.Passage{
			Chapter:    chapter,
			Original:   ingest.Range{Start: start, End: end},
			Normalized: ingest.Range{Start: start, End: end},
		}
	}
	good := store.StoredScene{
		ID: "scene_good", StartChapter: 1, EndChapter: 1,
		StartPassage: mkPassage(1, 0, 10), EndPassage: mkPassage(1, 20, 30),
		Participants: []store.StoredSceneParticipant{{CharacterID: "char_mina", Role: "present"}},
	}
	dangling := store.StoredScene{
		ID: "scene_bad", StartChapter: 2, EndChapter: 2,
		StartPassage: mkPassage(2, 40, 50), EndPassage: mkPassage(2, 60, 70),
		Participants: []store.StoredSceneParticipant{{CharacterID: "char_teo", Role: "mention"}},
	}
	// A scene with no participants has nothing to dangle: it is a real
	// verified range that names nobody in the cast, and it stays.
	empty := store.StoredScene{
		ID: "scene_empty", StartChapter: 3, EndChapter: 3,
		StartPassage: mkPassage(3, 80, 90), EndPassage: mkPassage(3, 100, 110),
	}
	if len(validStoredScenes(Overview{Characters: []Character{{ID: "char_mina"}}}, store.StoredScenes{Scenes: []store.StoredScene{good}}).Scenes) != 1 {
		t.Fatal("valid scene rejected")
	}
	ov := Overview{Characters: []Character{{ID: "char_mina"}, {ID: "char_lucia"}}}
	if len(validStoredScenes(ov, store.StoredScenes{Scenes: []store.StoredScene{dangling}}).Scenes) != 0 {
		t.Fatal("scene with dangling participant accepted")
	}
	stored := store.StoredScenes{
		Scenes: []store.StoredScene{good, dangling, empty},
		Relations: []store.StoredRelation{
			{ID: "rel_ok", FromCharacterID: "char_mina", ToCharacterID: "char_lucia", Kind: "ally", Direction: "mutual", SceneID: "scene_good", Chapter: 1},
			{ID: "rel_dangling_party", FromCharacterID: "char_mina", ToCharacterID: "char_teo", Kind: "ally", Direction: "mutual", Chapter: 1},
			{ID: "rel_dangling_scene", FromCharacterID: "char_mina", ToCharacterID: "char_lucia", Kind: "enemy", Direction: "mutual", SceneID: "scene_bad", Chapter: 2},
			{ID: "rel_empty", FromCharacterID: "char_mina", ToCharacterID: "char_lucia", Kind: "kin", Direction: "mutual", SceneID: "scene_empty", Chapter: 3},
		},
	}
	filtered := validStoredScenes(ov, stored)
	if len(filtered.Scenes) != 2 || filtered.Scenes[0].ID != "scene_good" || filtered.Scenes[1].ID != "scene_empty" {
		t.Fatalf("filtered scenes = %+v, want scene_good and scene_empty", filtered.Scenes)
	}
	if len(filtered.Relations) != 2 || filtered.Relations[0].ID != "rel_ok" || filtered.Relations[1].ID != "rel_empty" {
		t.Fatalf("filtered relations = %+v, want rel_ok and rel_empty", filtered.Relations)
	}
	// Overlapping stored scenes: the later one drops.
	overlap := good
	overlap.ID = "scene_overlap"
	overlap.StartPassage = mkPassage(1, 25, 35)
	overlap.EndPassage = mkPassage(1, 40, 50)
	filtered = validStoredScenes(ov, store.StoredScenes{Scenes: []store.StoredScene{good, overlap}})
	if len(filtered.Scenes) != 1 || filtered.Scenes[0].ID != "scene_good" {
		t.Fatalf("overlapping scene kept: %+v", filtered.Scenes)
	}
}

// Crash healing: if scene rows are lost between stage commit and
// recording, a read re-materializes them from the committed scenes
// projection with no provider call.
func TestScenesHealAfterLostRows(t *testing.T) {
	sceneText := mustJSONScenes(t, wholeScenesCandidate())
	ft := &fakeTransport{handler: scenesHandler(t, sceneText)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunScenes(ctx, "alice", analysisID, session, ScenesRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatal(err)
	}
	wantIDs := make([]string, len(res.Scenes))
	for i, sc := range res.Scenes {
		wantIDs[i] = sc.ID
	}
	callsBefore := ft.count()
	if _, err := h.db.DB().Writer().ExecContext(ctx,
		`DELETE FROM scenes WHERE analysis_id=?`, analysisID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.DB().Writer().ExecContext(ctx,
		`DELETE FROM relationship_changes WHERE analysis_id=?`, analysisID); err != nil {
		t.Fatal(err)
	}
	if stored, err := h.db.Scenes(ctx, "alice", analysisID, 0); err != nil || len(stored.Scenes) != 0 {
		t.Fatalf("setup: scene rows not lost: %+v %v", stored, err)
	}
	list, err := h.svc.ListScenes(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != callsBefore {
		t.Fatal("healing dispatched a provider call")
	}
	if len(list) != len(wantIDs) {
		t.Fatalf("healed scenes = %+v, want %v", list, wantIDs)
	}
	for i, id := range wantIDs {
		if list[i].ID != id {
			t.Fatalf("healed scene %d = %s, want %s", i, list[i].ID, id)
		}
	}
	if view, err := h.svc.CurrentRelations(ctx, "alice", analysisID, 0); err != nil || singleEdgeKind(t, view) != "ally" {
		t.Fatalf("healed relations wrong: %+v %v", view, err)
	}
}

// Cross-analysis rebase: a second analysis of the same work/owner
// reuses the committed cache payload through the lenient Transform
// (content-only rebase, no provider call) and mints its own
// analysis-salted IDs; strict validation re-derives them.
func TestScenesCrossAnalysisRebase(t *testing.T) {
	sceneText := mustJSONScenes(t, wholeScenesCandidate())
	ft := &fakeTransport{handler: scenesHandler(t, sceneText)}
	h := newHarness(t, ft)
	ctx := t.Context()
	workID, analysis1, session := h.book(t, "alice", bellSource(t))
	if _, err := h.svc.Run(ctx, "alice", analysis1, session); err != nil {
		t.Fatal(err)
	}
	first, err := h.svc.RunScenes(ctx, "alice", analysis1, session, ScenesRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatal(err)
	}
	analysis2, err := h.db.CreateAnalysis(ctx, "alice", workID)
	if err != nil {
		t.Fatal(err)
	}
	callsBefore := ft.count()
	if _, err := h.svc.Run(ctx, "alice", analysis2, session); err != nil {
		t.Fatal(err)
	}
	second, err := h.svc.RunScenes(ctx, "alice", analysis2, session, ScenesRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatal("cross-analysis scenes run failed (rebase?): ", err)
	}
	if ft.count() != callsBefore {
		t.Fatalf("cross-analysis run dispatched provider calls: %d -> %d", callsBefore, ft.count())
	}
	if !second.CacheHit {
		t.Fatalf("cross-analysis run was not a cache rebase hit: %+v", second)
	}
	if len(second.Scenes) != len(first.Scenes) {
		t.Fatalf("rebased scenes = %+v, want %d", second.Scenes, len(first.Scenes))
	}
	for i := range first.Scenes {
		if second.Scenes[i].ID == first.Scenes[i].ID {
			t.Fatalf("scene %d kept the foreign analysis salt: %s", i, second.Scenes[i].ID)
		}
		if second.Scenes[i].LocalKey != first.Scenes[i].LocalKey ||
			second.Scenes[i].Chapter != first.Scenes[i].Chapter ||
			len(second.Scenes[i].Participants) != len(first.Scenes[i].Participants) {
			t.Fatalf("rebased scene %d content differs: %+v vs %+v", i, second.Scenes[i], first.Scenes[i])
		}
	}
	// Roles survive the rebase: Teo is still only a mention.
	s2 := sceneByLocalKey(t, second.Scenes, "s2")
	if got := participantRole(t, s2, "Teo"); got != RoleMention {
		t.Fatalf("rebased Teo role = %q, want mention", got)
	}
	if view, err := h.svc.CurrentRelations(ctx, "alice", analysis2, 0); err != nil || singleEdgeKind(t, view) != "ally" {
		t.Fatalf("rebased relations wrong: %+v %v", view, err)
	}
	// The first analysis layer is untouched.
	list1, err := h.svc.ListScenes(ctx, "alice", analysis1, 0)
	if err != nil || len(list1) != 4 || list1[0].ID != first.Scenes[0].ID {
		t.Fatalf("first analysis layer disturbed: %+v %v", list1, err)
	}
}

// Strict published validation rejects tampered committed bytes, and
// the lenient rebase rejects an invented name carrying a real ID.
func TestPublishedScenesTamperRejected(t *testing.T) {
	sceneText := mustJSONScenes(t, wholeScenesCandidate())
	ft := &fakeTransport{handler: scenesHandler(t, sceneText)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	ovRes, err := h.svc.Run(ctx, "alice", analysisID, session)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunScenes(ctx, "alice", analysisID, session, ScenesRequest{RangeLo: 1, RangeHi: 4}); err != nil {
		t.Fatal(err)
	}
	stored, err := h.db.Scenes(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	reg := buildSceneRegistry(ovRes.Overview, stored.Scenes, stored.Relations)
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	projections, err := h.db.StageProjections(ctx, "alice", analysisID, ScenesStageName, 0)
	if err != nil || len(projections) != 1 {
		t.Fatalf("projections = %d %v", len(projections), err)
	}
	good := projections[0].Projection
	if _, _, _, err := parsePublishedScenes(analysisID, reg, doc, 4, 0, 1, 4, false, good); err != nil {
		t.Fatal("untampered projection rejected: ", err)
	}
	mutatePub := func(mutate func(p *PublishedScenes)) []byte {
		var pub PublishedScenes
		if err := json.Unmarshal(good, &pub); err != nil {
			t.Fatal(err)
		}
		mutate(&pub)
		raw, err := json.Marshal(pub)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	tamperedKind := mutatePub(func(p *PublishedScenes) { p.Relations[0].Kind = "enemy" })
	if _, _, _, err := parsePublishedScenes(analysisID, reg, doc, 4, 0, 1, 4, false, tamperedKind); err == nil {
		t.Fatal("tampered relation kind accepted by strict validation")
	}
	tamperedSceneID := mutatePub(func(p *PublishedScenes) { p.Scenes[0].ID = "scene_forged" })
	if _, _, _, err := parsePublishedScenes(analysisID, reg, doc, 4, 0, 1, 4, false, tamperedSceneID); err == nil {
		t.Fatal("tampered scene ID accepted by strict validation")
	}
	invented := mutatePub(func(p *PublishedScenes) {
		p.Scenes[0].Participants[0].Name = "Invented Person"
	})
	if _, err := transformScenes(analysisID, reg, doc, 4, 1, 4, 0, false, invented); err == nil {
		t.Fatal("invented-name participant rebased via its salted ID")
	}
}

// F2: a later batch whose scene overlaps a previously recorded
// (non-identical) scene is rejected pre-commit in the stage
// Transform — no second committed projection ever appears, a retry
// fails the same way, and reads still show only batch A.
func TestScenesCrossBatchOverlapRejectedPreCommit(t *testing.T) {
	sceneText := mustJSONScenes(t, wholeScenesCandidate())
	ft := &fakeTransport{handler: scenesHandler(t, sceneText)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	batchA, err := h.svc.RunScenes(ctx, "alice", analysisID, session, ScenesRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatal(err)
	}
	projections, err := h.db.StageProjections(ctx, "alice", analysisID, ScenesStageName, 0)
	if err != nil || len(projections) != 1 {
		t.Fatalf("projections after A = %d %v, want 1", len(projections), err)
	}

	// Batch B: a sub-range entirely inside recorded s2 (different
	// start anchor, so no ID collision — only the interval check
	// can reject it), participants grounded in its own span.
	batchB := candScenes{
		Scenes: []candScene{{
			Key: "s9", Location: "",
			StartQuote: "“Has Teo seen this?” she asked.", StartChapter: 2,
			EndQuote: "Mina read the last entry aloud.", EndChapter: 2,
			Participants: []candParticipant{
				{CharacterRef: "char2", Role: "present"},
				{CharacterRef: "char3", Role: "mention"},
			},
		}},
		Relations: []candRelation{},
	}
	ft.handler = scenesHandler(t, mustJSONScenes(t, batchB))
	for attempt := 1; attempt <= 2; attempt++ {
		if _, err := h.svc.RunScenes(ctx, "alice", analysisID, session, ScenesRequest{RangeLo: 2, RangeHi: 2}); !errors.Is(err, savant.ErrOutput) {
			t.Fatalf("attempt %d: err = %v, want savant.ErrOutput (pre-commit rejection)", attempt, err)
		}
		projections, err := h.db.StageProjections(ctx, "alice", analysisID, ScenesStageName, 0)
		if err != nil || len(projections) != 1 {
			t.Fatalf("attempt %d: projections = %d %v, want still 1 (nothing published)", attempt, len(projections), err)
		}
	}
	list, err := h.svc.ListScenes(ctx, "alice", analysisID, 0)
	if err != nil || len(list) != 4 {
		t.Fatalf("reads after rejected B = %+v %v, want batch A only", list, err)
	}
	for i, sc := range list {
		if sc.ID != batchA.Scenes[i].ID {
			t.Fatalf("scene %d changed after rejected batch B: %+v", i, sc)
		}
	}
}

// F3: a corrupt latest transition (mentor+mutual, inserted past the
// SQL CHECK) is filtered, and the fold RECOMPUTES from the filtered
// transitions — the earlier estranged edge reappears instead of a
// hole where the corrupt winner was dropped.
func TestScenesCorruptLatestTransitionRestoresEarlierEdge(t *testing.T) {
	sceneText := mustJSONScenes(t, wholeScenesCandidate())
	ft := &fakeTransport{handler: scenesHandler(t, sceneText)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunScenes(ctx, "alice", analysisID, session, ScenesRequest{RangeLo: 1, RangeHi: 4})
	if err != nil {
		t.Fatal(err)
	}
	var r3ID string
	for _, r := range res.Relations {
		if r.LocalKey == "r3" {
			r3ID = r.ID
		}
	}
	if r3ID == "" {
		t.Fatalf("missing r3 in %+v", res.Relations)
	}
	wr := h.db.DB().Writer()
	if _, err := wr.ExecContext(ctx, `PRAGMA ignore_check_constraints=ON`); err != nil {
		t.Fatal(err)
	}
	if _, err := wr.ExecContext(ctx, `UPDATE relationship_changes SET kind='mentor', direction='mutual' WHERE analysis_id=? AND stable_id=?`, analysisID, r3ID); err != nil {
		t.Fatalf("corrupting update failed: %v", err)
	}
	if _, err := wr.ExecContext(ctx, `PRAGMA ignore_check_constraints=OFF`); err != nil {
		t.Fatal(err)
	}
	callsBefore := ft.count()
	view, err := h.svc.CurrentRelations(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != callsBefore {
		t.Fatal("query dispatched a provider call")
	}
	if got := singleEdgeKind(t, view); got != "estranged" {
		t.Fatalf("kind after corrupt-latest filter = %q, want earlier estranged restored (edges %+v)", got, view.Edges)
	}
	if len(view.Transitions) != 2 {
		t.Fatalf("transitions = %+v, want r1+r2 only", view.Transitions)
	}
	for _, tr := range view.Transitions {
		if tr.ID == r3ID {
			t.Fatalf("corrupt transition surfaced: %+v", tr)
		}
	}
}

// F6: scenes extracted over split ranges read back with global
// telling-order ordinals [0,1,2,3], not colliding batch ordinals.
func TestScenesSplitRangeGlobalOrdinals(t *testing.T) {
	whole := wholeScenesCandidate()
	batchA := candScenes{Scenes: whole.Scenes[:2], Relations: whole.Relations[:2]}
	batchB := candScenes{Scenes: whole.Scenes[2:], Relations: whole.Relations[2:]}
	textA := mustJSONScenes(t, batchA)
	textB := mustJSONScenes(t, batchB)
	ov := bellHandler(t)
	ft := &fakeTransport{handler: func(call int, body []byte) string {
		if bytes.Contains(body, []byte("Extract ordered scenes")) {
			if bytes.Contains(body, []byte("chapters 3-4")) {
				return textB
			}
			return textA
		}
		if bytes.Contains(body, []byte("Extract finer story detail")) {
			return `{"beats":[],"events":[],"thread_links":[],"thread_updates":[]}`
		}
		return ov(call, body)
	}}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	resA, err := h.svc.RunScenes(ctx, "alice", analysisID, session, ScenesRequest{RangeLo: 1, RangeHi: 2})
	if err != nil {
		t.Fatal(err)
	}
	resB, err := h.svc.RunScenes(ctx, "alice", analysisID, session, ScenesRequest{RangeLo: 3, RangeHi: 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(resA.Scenes) != 2 || len(resB.Scenes) != 2 {
		t.Fatalf("batch scenes wrong: A=%+v B=%+v", resA.Scenes, resB.Scenes)
	}
	if resB.Scenes[0].Ordinal != 2 || resB.Scenes[1].Ordinal != 3 {
		t.Fatalf("batch B result ordinals = %d,%d, want global 2,3", resB.Scenes[0].Ordinal, resB.Scenes[1].Ordinal)
	}
	list, err := h.svc.ListScenes(ctx, "alice", analysisID, 0)
	if err != nil || len(list) != 4 {
		t.Fatalf("ListScenes = %+v %v", list, err)
	}
	for i, want := range []string{"s1", "s2", "s3", "s4"} {
		if list[i].LocalKey != want || list[i].Ordinal != i {
			t.Fatalf("list[%d] = %s ordinal %d, want %s ordinal %d", i, list[i].LocalKey, list[i].Ordinal, want, i)
		}
	}
	got, err := h.svc.Scene(ctx, "alice", analysisID, 0, list[3].ID)
	if err != nil || got.Ordinal != 3 {
		t.Fatalf("Scene(s4) ordinal = %+v %v, want global 3", got, err)
	}
}

// Heal-from-projection-only: tampered committed bytes (invalid role
// or ungrounded location) must fail full candidate validation in
// the heal path and never be resurrected when stored rows are gone.
func TestScenesHealTamperedProjectionRejected(t *testing.T) {
	sceneText := mustJSONScenes(t, wholeScenesCandidate())
	ft := &fakeTransport{handler: scenesHandler(t, sceneText)}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunScenes(ctx, "alice", analysisID, session, ScenesRequest{RangeLo: 1, RangeHi: 4}); err != nil {
		t.Fatal(err)
	}
	projections, err := h.db.StageProjections(ctx, "alice", analysisID, ScenesStageName, 0)
	if err != nil || len(projections) != 1 {
		t.Fatalf("projections = %d %v", len(projections), err)
	}
	good := projections[0].Projection
	mutateGood := func(mutate func(p *PublishedScenes)) []byte {
		var pub PublishedScenes
		if err := json.Unmarshal(good, &pub); err != nil {
			t.Fatal(err)
		}
		mutate(&pub)
		raw, err := json.Marshal(pub)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	setProjection := func(raw []byte) {
		if _, err := h.db.DB().Writer().ExecContext(ctx,
			`UPDATE analysis_jobs SET projection=? WHERE analysis_id=? AND stage=? AND through_chapter=0 AND revision IS NOT NULL`,
			raw, analysisID, ScenesStageName); err != nil {
			t.Fatal(err)
		}
	}
	// Lose the stored rows (the heal-only path: no identical-replay
	// anchor exists in the registry).
	for _, q := range []string{
		`DELETE FROM scenes WHERE analysis_id=?`,
		`DELETE FROM relationship_changes WHERE analysis_id=?`,
	} {
		if _, err := h.db.DB().Writer().ExecContext(ctx, q, analysisID); err != nil {
			t.Fatal(err)
		}
	}
	callsBefore := ft.count()
	setProjection(mutateGood(func(p *PublishedScenes) {
		p.Scenes[0].Participants[0].Role = "attending"
	}))
	if list, err := h.svc.ListScenes(ctx, "alice", analysisID, 0); err != nil || len(list) != 0 {
		t.Fatalf("tampered-role projection healed into layer: %+v %v", list, err)
	}
	setProjection(mutateGood(func(p *PublishedScenes) {
		p.Scenes[0].Location = "moonlit castle"
	}))
	if list, err := h.svc.ListScenes(ctx, "alice", analysisID, 0); err != nil || len(list) != 0 {
		t.Fatalf("tampered-location projection healed into layer: %+v %v", list, err)
	}
	if ft.count() != callsBefore {
		t.Fatal("heal attempts dispatched provider calls")
	}
	// The untampered bytes still heal cleanly.
	setProjection(good)
	if list, err := h.svc.ListScenes(ctx, "alice", analysisID, 0); err != nil || len(list) != 4 {
		t.Fatalf("untampered projection failed to heal: %+v %v", list, err)
	}
}

// A late-scene candidate is rejected under a restricted limit even
// though the same candidate is valid whole-work (parse-level twin
// of the restricted run test, mirroring T4.2).
func TestLateSceneCandidateRejectedUnderRestriction(t *testing.T) {
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	whole := mustJSONScenes(t, wholeScenesCandidate())
	ov := Overview{Characters: []Character{
		{ID: "char_x1", Name: "Lúcia Vale", FirstChapter: 1, Aliases: []Alias{{Name: "Wren"}}},
		{ID: "char_x2", Name: "Mina", FirstChapter: 1},
		{ID: "char_x3", Name: "Teo", FirstChapter: 2},
	}}
	reg := buildSceneRegistry(ov, nil, nil)
	if _, _, _, err := parseScenesCandidate("analysis-1", reg, doc, 4, 1, 4, false, []byte(whole)); err != nil {
		t.Fatal("whole-work scenes candidate rejected", err)
	}
	// Under limit 2 the late scenes and relations are dropped (or the
	// whole answer is refused); nothing from chapters 3-4 survives.
	parsed, _, _, err := parseScenesCandidate("analysis-1", reg, doc, 2, 1, 2, false, []byte(whole))
	if err != nil {
		if !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
		return
	}
	for _, sc := range parsed.scenes {
		if sc.startPassage.Chapter > 2 || sc.endPassage.Chapter > 2 {
			t.Fatalf("late scene accepted under restriction: %+v", sc.cand)
		}
	}
	for _, r := range parsed.relations {
		if r.passage.Chapter > 2 || r.from.FirstChapter > 2 || r.to.FirstChapter > 2 {
			t.Fatalf("late relation accepted under restriction: %+v", r.cand)
		}
	}
}

// A scene whose quotes resolve but whose participants all fail grounding is
// dropped in a one-call reading and kept when a long book is read in parts.
func TestParticipantlessSceneKeptOnlyInParts(t *testing.T) {
	doc, err := ingest.Parse(bellSource(t))
	if err != nil {
		t.Fatal(err)
	}
	ov := Overview{Characters: []Character{
		{ID: "char_x1", Name: "Lúcia Vale", FirstChapter: 1, Aliases: []Alias{{Name: "Wren"}}},
		{ID: "char_x2", Name: "Mina", FirstChapter: 1},
		{ID: "char_x3", Name: "Teo", FirstChapter: 2},
	}}
	reg := buildSceneRegistry(ov, nil, nil)
	cand := wholeScenesCandidate()
	cand.Scenes[0].Participants = []candParticipant{}
	raw := mustJSONScenes(t, cand)
	for _, tt := range []struct {
		keep bool
		want bool
	}{{false, false}, {true, true}} {
		parsed, _, _, err := parseScenesCandidate("analysis-1", reg, doc, 4, 1, 4, tt.keep, []byte(raw))
		if err != nil {
			t.Fatalf("keep=%v: %v", tt.keep, err)
		}
		found := false
		for _, sc := range parsed.scenes {
			if sc.cand.Key != "s1" {
				continue
			}
			found = true
			if len(sc.participants) != 0 {
				t.Fatalf("keep=%v: participants = %+v", tt.keep, sc.participants)
			}
		}
		if found != tt.want {
			t.Fatalf("keep=%v: s1 kept = %v, want %v", tt.keep, found, tt.want)
		}
	}
}

// A scene names a character only by a spelling-variant alias; the
// participant is grounded through the alias, not dropped.
func TestSceneParticipantGroundedBySpellingVariantAlias(t *testing.T) {
	doc, err := ingest.Paste("Chapter I\nDuhshasana spoke to the court. The court was silent.\n")
	if err != nil {
		t.Fatal(err)
	}
	ov := Overview{Characters: []Character{{
		ID: "char_x", Name: "Dussasana", FirstChapter: 1,
		Aliases: []Alias{{Name: "Duhshasana"}},
	}}}
	reg := buildSceneRegistry(ov, nil, nil)
	cand := candScenes{
		Scenes: []candScene{{
			Key: "s1", Location: "",
			StartQuote: "Duhshasana spoke to the court.", StartChapter: 1,
			EndQuote: "The court was silent.", EndChapter: 1,
			Participants: []candParticipant{{CharacterRef: "char1", Role: "present"}},
		}},
		Relations: []candRelation{},
	}
	parsed, _, _, err := parseScenesCandidate("analysis-1", reg, doc, 1, 1, 1, false, []byte(mustJSONScenes(t, cand)))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.scenes) != 1 || len(parsed.scenes[0].participants) != 1 ||
		parsed.scenes[0].participants[0].char.ID != "char_x" {
		t.Fatalf("spelling-variant participant not grounded: %+v", parsed.scenes)
	}
}

// assertSafeScenes checks that published scenes and relations are
// grounded, ordered without overlap, inside 1..hi, and name only the
// caller's cast; a stated location must occur in the book.
func assertSafeScenes(t *testing.T, res ScenesResult, ov Overview, hi int, book string) {
	t.Helper()
	chars := map[string]bool{}
	for _, c := range ov.Characters {
		chars[c.ID] = true
	}
	ids := map[string]bool{}
	prevEnd := -1
	for _, sc := range res.Scenes {
		ids[sc.ID] = true
		if sc.StartPassage == nil || sc.EndPassage == nil || sc.StartPassage.Chapter < 1 || sc.EndPassage.Chapter > hi {
			t.Fatalf("scene ungrounded or outside 1..%d: %+v", hi, sc)
		}
		if sc.EndPassage.Original.Start < sc.StartPassage.Original.Start || sc.StartPassage.Original.Start < prevEnd {
			t.Fatalf("scene out of order or overlapping: %+v", sc)
		}
		prevEnd = sc.EndPassage.Original.End
		if sc.Location != "" && !strings.Contains(book, sc.Location) {
			t.Fatalf("scene location not in the book: %+v", sc)
		}
		if len(sc.Participants) == 0 {
			t.Fatalf("scene without participants: %+v", sc)
		}
		seen := map[string]bool{}
		for _, p := range sc.Participants {
			if !chars[p.CharacterID] || seen[p.CharacterID] {
				t.Fatalf("scene participant unknown or repeated: %+v", sc)
			}
			seen[p.CharacterID] = true
		}
	}
	for _, r := range res.Relations {
		if !chars[r.FromCharacterID] || !chars[r.ToCharacterID] || r.FromCharacterID == r.ToCharacterID {
			t.Fatalf("relation names an unknown or same character: %+v", r)
		}
		if !store.ValidRelationKindDirection(r.Kind, r.Direction) {
			t.Fatalf("relation kind or direction invalid: %+v", r)
		}
		if r.Passage == nil || r.Passage.Chapter > hi || (r.SceneID != "" && !ids[r.SceneID]) {
			t.Fatalf("relation ungrounded, outside 1..%d or tied to an unknown scene: %+v", hi, r)
		}
	}
}
