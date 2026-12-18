package atlas

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/store"
)

const illustrationTestSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 320 200"><rect width="320" height="200" fill="#eef3f6"/><circle cx="70" cy="70" r="30" fill="#b5651d"/><path d="M20 150 L160 60 L300 150" fill="none" stroke="#334"/><text x="10" y="190" font-size="12">The Heron</text></svg>`

func mustJSONIllustrations(t *testing.T, c candIllustrations) string {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func bellIllustrationsCandidate() candIllustrations {
	scene := func(key string, chapter int, caption, quote string, svg string) candIllustration {
		return candIllustration{Key: key, Chapter: chapter, Caption: caption, SVG: svg, Quote: quote}
	}
	return candIllustrations{
		Scenes: []candIllustration{
			scene("s1", 1, "Mina opens the ferry office",
				"At low tide, Mina opened the ferry office for the first time in eleven years.",
				strings.Replace(illustrationTestSVG, "<text", `<script>alert(1)</script><rect width="4" height="4" onload="alert(2)"/><text`, 1)),
			scene("s2", 2, "Wren lifts the bell book to the light",
				"Wren lifted the book to the light.", illustrationTestSVG),
			scene("s3", 3, "Mina remembers the crossing",
				"On the final crossing of the Heron, exactly seven passengers came home.", illustrationTestSVG),
			scene("s4", 4, "Wren nods",
				"Wren nodded.", illustrationTestSVG),
			scene("s5", 3, "This quote is not in the book",
				"Nobody said anything about a submarine.", illustrationTestSVG),
		},
		Portraits: []candIllustration{
			{
				Key: "p1", Chapter: 4, CharacterRef: "char1", Caption: "A portrait from the first describing passage",
				SVG:   illustrationTestSVG,
				Quote: "Wren nodded.",
			},
		},
	}
}

func illustrationsHandler(t *testing.T) func(int, []byte) string {
	t.Helper()
	ov := bellHandler(t)
	ill := mustJSONIllustrations(t, bellIllustrationsCandidate())
	return func(call int, body []byte) string {
		if bytes.Contains(body, []byte("Draw from the supplied source only")) {
			return ill
		}
		return ov(call, body)
	}
}

func TestIllustrationsWholeBookRunReplayAndRestricted(t *testing.T) {
	ft := &fakeTransport{handler: illustrationsHandler(t)}
	h := newHarness(t, ft)
	workID, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()

	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	callsAfterOverview := ft.count()
	res, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if res.CacheHit {
		t.Fatal("first illustrations run reported a cache hit")
	}
	if len(res.Scenes) != 4 {
		t.Fatalf("scenes = %d, want 4 (one per chapter; the unresolvable extra is dropped): %+v", len(res.Scenes), res.Scenes)
	}
	if len(res.Portraits) != 1 || res.Portraits[0].CharacterName == "" || res.Portraits[0].CharacterID == "" {
		t.Fatalf("portraits = %+v, want one portrait of a cast character", res.Portraits)
	}
	if res.EvidenceCounts.Exact < 5 || res.EvidenceCounts.Rejected != 0 {
		t.Fatalf("evidence counts = %+v, want at least 5 exact and no rejected in the published projection", res.EvidenceCounts)
	}
	for _, il := range append(append([]IllustrationView{}, res.Scenes...), res.Portraits...) {
		low := strings.ToLower(il.SVG)
		for _, bad := range []string{"<script", "onload", "onclick"} {
			if strings.Contains(low, bad) {
				t.Fatalf("stored SVG carries %q: %s", bad, il.SVG)
			}
		}
		if !strings.HasPrefix(il.SVG, "<svg") || il.Quote == "" || il.Passage == nil || il.EvidenceID == "" {
			t.Fatalf("illustration incomplete: %+v", il)
		}
	}
	// Reasoning effort is per stage: illustration calls ask for medium,
	// every other call keeps the low default.
	sawIllustration := false
	for i := 0; i < ft.count(); i++ {
		body := ft.body(i)
		want := `"reasoning":{"effort":"low"}`
		if strings.Contains(body, "Draw from the supplied source only") {
			want = `"reasoning":{"effort":"medium"}`
			sawIllustration = true
		}
		if !strings.Contains(body, want) {
			t.Fatalf("call %d missing %s: %s", i, want, body)
		}
	}
	if !sawIllustration {
		t.Fatal("no illustration call was dispatched")
	}

	// Read path is provider-free and returns the same drawings.
	beforeRead := ft.count()
	view, err := h.svc.ListIllustrations(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != beforeRead {
		t.Fatalf("ListIllustrations dispatched provider calls: %d -> %d", beforeRead, ft.count())
	}
	if len(view.Scenes) != 4 || len(view.Portraits) != 1 {
		t.Fatalf("listed = %+v, want the same two scenes and one portrait", view)
	}

	// Replay: no call, stable IDs, honest CacheHit.
	callsAfterRun := ft.count()
	replay, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != callsAfterRun || !replay.CacheHit {
		t.Fatalf("replay calls=%d cacheHit=%v, want no new call and a hit", ft.count()-callsAfterRun, replay.CacheHit)
	}
	if len(replay.Scenes) != 4 || replay.Scenes[0].ID != res.Scenes[0].ID {
		t.Fatalf("replay IDs drifted: %+v vs %+v", replay.Scenes, res.Scenes)
	}

	// A restricted reader gets the empty picture: the stage refuses to run
	// and the read never surfaces a whole-book drawing.
	restricted := h.sessionThrough(t, "alice", workID, 2)
	if _, err := h.svc.Run(ctx, "alice", analysisID, restricted); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunIllustrations(ctx, "alice", analysisID, restricted, IllustrationsRequest{}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("restricted RunIllustrations = %v, want store.ErrInvalid", err)
	}
	beforeRestrictedRead := ft.count()
	limited, err := h.svc.ListIllustrations(ctx, "alice", analysisID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != beforeRestrictedRead {
		t.Fatal("restricted ListIllustrations dispatched a provider call")
	}
	if len(limited.Scenes) != 0 || len(limited.Portraits) != 0 {
		t.Fatalf("restricted view leaked illustrations: %+v", limited)
	}
	if callsAfterOverview == 0 {
		t.Fatal("fixture transport was never called for the overview")
	}
}

// The part/book rule: over IllustrationLongBookChapters chapters the unit is
// the volume, so a 22-part book asks for 22 scenes, not 220.
func TestIllustrationUnitsPartRule(t *testing.T) {
	var b strings.Builder
	for part := 1; part <= 22; part++ {
		fmt.Fprintf(&b, "Part %d\n\n", part)
		for ch := 1; ch <= 10; ch++ {
			fmt.Fprintf(&b, "Chapter %d. A heading\n\nSentence %d of part %d has enough words to be a story.\n\n", (part-1)*10+ch, ch, part)
		}
	}
	doc, err := ingest.Paste(b.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Chapters) <= IllustrationLongBookChapters {
		t.Fatalf("test book has %d chapters, want more than the part-rule threshold", len(doc.Chapters))
	}
	units := illustrationUnits(doc)
	if len(units) != 22 {
		t.Fatalf("units = %d, want one per part (22)", len(units))
	}
	for i, u := range units {
		if u.Lo != i*10+1 || u.Hi != i*10+10 {
			t.Fatalf("unit %d = %+v, want chapters %d-%d", i, u, i*10+1, i*10+10)
		}
	}
	batches := illustrationBatches(units, illustrationBatchUnits)
	if len(batches) != 5 {
		t.Fatalf("batches = %d, want 5 for 22 units at 5 per call", len(batches))
	}
	last := batches[len(batches)-1]
	if last.RangeLo != 201 || last.RangeHi != 220 {
		t.Fatalf("last batch = %+v, want chapters 201-220", last)
	}

	// A short book stays per chapter.
	bell, err := ingest.Paste(string(bellSource(t)))
	if err != nil {
		t.Fatal(err)
	}
	short := illustrationUnits(bell)
	if len(short) != len(bell.Chapters) {
		t.Fatalf("short book units = %d, want one per chapter (%d)", len(short), len(bell.Chapters))
	}

	// A long book with no volume headings is one unit: the whole book is
	// the "book" of the part/book rule, and it gets one scene.
	var flat strings.Builder
	for n := 1; n <= IllustrationLongBookChapters+20; n++ {
		fmt.Fprintf(&flat, "Chapter %d. Part\n\nMina spoke sentence %d.\n\n", n, n)
	}
	flatDoc, err := ingest.Paste(flat.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(flatDoc.Chapters) <= IllustrationLongBookChapters {
		t.Fatalf("flat book has %d chapters, want more than the threshold", len(flatDoc.Chapters))
	}
	flatUnits := illustrationUnits(flatDoc)
	if len(flatUnits) != 1 || flatUnits[0].Lo != 1 || flatUnits[0].Hi != len(flatDoc.Chapters) {
		t.Fatalf("volume-less long book units = %+v, want one unit covering the book", flatUnits)
	}
}

// twoChapterSource is a minimal two-unit book: each chapter is long enough
// to be worth a drawing (a chapter under illustrationMinUnitBytes is
// deliberately skipped before dispatch).
var twoChapterSource = "Chapter 1. One\n\nMina spoke first. " +
	strings.Repeat("The ferry office was quiet and the bell book lay open. ", 5) +
	"\n\nChapter 2. Two\n\nMina spoke second. " +
	strings.Repeat("Wren turned the brass token over in the lamplight. ", 5) + "\n"

func twoChapterOverview() candidate {
	return candidate{
		Characters: []candCharacter{{
			Key: "c1", Name: "Mina", Aliases: []candAlias{},
			FirstQuote: "Mina spoke first.", FirstChapter: 1,
		}},
		Beats: []candBeat{}, Threads: []candThread{},
	}
}

func rangeOf(t *testing.T, body []byte) (int, int) {
	t.Helper()
	m := regexp.MustCompile(`range:(\d+)-(\d+)`).FindSubmatch(body)
	if m == nil {
		t.Fatalf("no range in request: %s", string(body))
	}
	lo, err := strconv.Atoi(string(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	hi, err := strconv.Atoi(string(m[2]))
	if err != nil {
		t.Fatal(err)
	}
	return lo, hi
}

func twoChapterHandler(t *testing.T, reply func(lo, hi int, body []byte) candIllustrations) func(int, []byte) string {
	t.Helper()
	ovJSON := mustJSON(t, twoChapterOverview())
	return func(_ int, body []byte) string {
		if !bytes.Contains(body, []byte("Draw from the supplied source only")) {
			return ovJSON
		}
		lo, hi := rangeOf(t, body)
		return mustJSONIllustrations(t, reply(lo, hi, body))
	}
}

func sceneFor(chapter int) candIllustration {
	return candIllustration{
		Key: fmt.Sprintf("s%d", chapter), Chapter: chapter, Caption: fmt.Sprintf("Scene %d", chapter),
		SVG: illustrationTestSVG, Quote: fmt.Sprintf("Mina spoke %s.", []string{"", "first", "second"}[chapter]),
	}
}

func portraitFor(chapter int) candIllustration {
	return candIllustration{
		Key: "p1", Chapter: chapter, CharacterRef: "char1", Caption: "Mina, drawn",
		SVG: illustrationTestSVG, Quote: "Mina spoke first.",
	}
}

// A short scene reply does not fail the batch: the missing unit is
// retried alone (range 2-2), and the completed layer is shown.
func TestIllustrationsShortReplyRetriesMissingUnits(t *testing.T) {
	ft := &fakeTransport{handler: twoChapterHandler(t, func(lo, hi int, body []byte) candIllustrations {
		switch {
		case bytes.Contains(body, []byte("Portraits-only retry")):
			return candIllustrations{Scenes: []candIllustration{}, Portraits: []candIllustration{portraitFor(1)}}
		case lo == 1 && hi == 2:
			return candIllustrations{Scenes: []candIllustration{sceneFor(1)}, Portraits: []candIllustration{portraitFor(1)}}
		default:
			return candIllustrations{Scenes: []candIllustration{sceneFor(2)}, Portraits: []candIllustration{}}
		}
	})}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(twoChapterSource))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 3 { // overview + initial batch + one missing-unit retry
		t.Fatalf("calls = %d, want overview + initial + one retry", ft.count())
	}
	if len(res.Scenes) != 2 || res.Scenes[0].Chapter != 1 || res.Scenes[1].Chapter != 2 {
		t.Fatalf("scenes = %+v, want both chapters after the retry", res.Scenes)
	}
	retrySeen := false
	for i := 0; i < ft.count(); i++ {
		body := ft.body(i)
		if strings.Contains(body, "A previous reply omitted these units") {
			retrySeen = true
			if !strings.Contains(body, "range:2-2") {
				t.Fatalf("retry did not narrow to the missing unit: %s", body)
			}
		}
	}
	if !retrySeen {
		t.Fatal("no missing-unit retry was dispatched")
	}
}

// A retry that still omits the unit records a skip: the book keeps its
// other drawing, the skipped chapter is listed, and the run does not fail.
func TestIllustrationsPersistentShortfallSkips(t *testing.T) {
	ft := &fakeTransport{handler: twoChapterHandler(t, func(lo, hi int, body []byte) candIllustrations {
		if bytes.Contains(body, []byte("Portraits-only retry")) {
			return candIllustrations{Scenes: []candIllustration{}, Portraits: []candIllustration{portraitFor(1)}}
		}
		return candIllustrations{Scenes: []candIllustration{sceneFor(1)}, Portraits: []candIllustration{portraitFor(1)}}
	})}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(twoChapterSource))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err != nil {
		t.Fatalf("a chapter that never comes back failed the book: %v", err)
	}
	if len(res.Scenes) != 1 || res.Scenes[0].Chapter != 1 {
		t.Fatalf("scenes = %+v, want chapter 1 only", res.Scenes)
	}
	if !slices.Equal(res.SkippedChapters, []int{2}) {
		t.Fatalf("skipped = %v, want [2]", res.SkippedChapters)
	}
	view, lerr := h.svc.ListIllustrations(ctx, "alice", analysisID, 0)
	if lerr != nil {
		t.Fatal(lerr)
	}
	if view.Complete || len(view.Scenes) != 1 || !slices.Equal(view.SkippedChapters, []int{2}) {
		t.Fatalf("listed = %+v, want one scene, skipped [2], complete false", view)
	}
}

// A retry that errors (not merely a reply without the scene) still leaves the
// skip recorded: the read path must show the skipped chapter beside the
// drawing that succeeded, never hide the whole layer.
func TestIllustrationsRetryErrorPersistsSkip(t *testing.T) {
	ft := &fakeTransport{handler: twoChapterHandler(t, func(lo, hi int, body []byte) candIllustrations {
		switch {
		case bytes.Contains(body, []byte("Portraits-only retry")):
			return candIllustrations{Scenes: []candIllustration{}, Portraits: []candIllustration{portraitFor(1)}}
		case lo == 1 && hi == 2:
			return candIllustrations{Scenes: []candIllustration{sceneFor(1)}, Portraits: []candIllustration{portraitFor(1)}}
		default:
			// The one-unit retry comes back malformed: a hard error.
			return candIllustrations{}
		}
	})}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(twoChapterSource))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err != nil {
		t.Fatalf("an errored retry failed the book: %v", err)
	}
	if len(res.Scenes) != 1 || res.Scenes[0].Chapter != 1 || !slices.Equal(res.SkippedChapters, []int{2}) {
		t.Fatalf("result = %d scenes, skipped %v, want chapter 1 and [2]", len(res.Scenes), res.SkippedChapters)
	}
	view, lerr := h.svc.ListIllustrations(ctx, "alice", analysisID, 0)
	if lerr != nil {
		t.Fatal(lerr)
	}
	if view.Complete || len(view.Scenes) != 1 || !slices.Equal(view.SkippedChapters, []int{2}) {
		t.Fatalf("listed = %+v, want the drawn chapter 1, skipped [2], complete false", view)
	}
	if !slices.Equal(res.SkippedChapters, view.SkippedChapters) {
		t.Fatalf("result skipped %v != view skipped %v", res.SkippedChapters, view.SkippedChapters)
	}
}

// The retry that never draws commits a skip projection, so a replay of the
// book costs no provider call and reports the same skipped chapter.
func TestIllustrationsSkipReplaysFree(t *testing.T) {
	ft := &fakeTransport{handler: twoChapterHandler(t, func(lo, hi int, body []byte) candIllustrations {
		if bytes.Contains(body, []byte("Portraits-only retry")) {
			return candIllustrations{Scenes: []candIllustration{}, Portraits: []candIllustration{portraitFor(1)}}
		}
		return candIllustrations{Scenes: []candIllustration{sceneFor(1)}, Portraits: []candIllustration{portraitFor(1)}}
	})}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(twoChapterSource))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{}); err != nil {
		t.Fatal(err)
	}
	calls := ft.count()
	replay, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != calls || !replay.CacheHit {
		t.Fatalf("replay calls=%d cacheHit=%v, want no new call and a hit", ft.count()-calls, replay.CacheHit)
	}
	if !slices.Equal(replay.SkippedChapters, []int{2}) || len(replay.Scenes) != 1 {
		t.Fatalf("replay = %d scenes, skipped %v, want the same one scene and [2]", len(replay.Scenes), replay.SkippedChapters)
	}
}

// A contents-style unit too short to hold a scene is skipped before dispatch:
// no retry call is made for it, and the rest of the book still draws.
func TestIllustrationsShortUnitSkippedWithoutACall(t *testing.T) {
	src := "Chapter 1. One\n\nMina spoke first. " +
		strings.Repeat("The ferry office was quiet and the bell book lay open. ", 5) +
		"\n\nChapter 2. Two\n\nTwo.\n"
	ft := &fakeTransport{handler: twoChapterHandler(t, func(lo, hi int, body []byte) candIllustrations {
		if bytes.Contains(body, []byte("Portraits-only retry")) {
			return candIllustrations{Scenes: []candIllustration{}, Portraits: []candIllustration{portraitFor(1)}}
		}
		return candIllustrations{Scenes: []candIllustration{sceneFor(1)}, Portraits: []candIllustration{portraitFor(1)}}
	})}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(src))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	// Overview + one scene batch: chapter 2 never earns a retry call.
	if ft.count() != 2 {
		t.Fatalf("calls = %d, want overview + one batch and no retry for the short unit", ft.count())
	}
	if len(res.Scenes) != 1 || !slices.Equal(res.SkippedChapters, []int{2}) {
		t.Fatalf("result = %d scenes, skipped %v, want one scene and [2]", len(res.Scenes), res.SkippedChapters)
	}
}

// A book whose every unit is too short still records the skips, so the read
// path can say why nothing was drawn; with one drawing already recorded the
// same run succeeds and only the undrawn chapter is reported.
func TestIllustrationsAllShortRecordsSkips(t *testing.T) {
	const shortSource = "Chapter 1. One\n\nMina spoke first.\n\nChapter 2. Two\n\nMina spoke second.\n"
	ft := &fakeTransport{handler: twoChapterHandler(t, func(lo, hi int, body []byte) candIllustrations {
		return candIllustrations{Scenes: []candIllustration{}, Portraits: []candIllustration{}}
	})}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(shortSource))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err == nil {
		t.Fatal("an all-short run reported success with nothing drawn")
	}
	if !slices.Equal(res.SkippedChapters, []int{1, 2}) {
		t.Fatalf("result skipped = %v, want [1 2]", res.SkippedChapters)
	}
	view, lerr := h.svc.ListIllustrations(ctx, "alice", analysisID, 0)
	if lerr != nil {
		t.Fatal(lerr)
	}
	if len(view.Scenes) != 0 || !slices.Equal(view.SkippedChapters, []int{1, 2}) {
		t.Fatalf("listed = %+v, want no scenes and skipped [1 2]", view)
	}
	if ft.count() != 1 {
		t.Fatalf("calls = %d, want only the overview: a short unit is never dispatched", ft.count())
	}

	// One recorded drawing makes the run a success; chapter 1 is no longer
	// reported as skipped because it is drawn.
	seed := store.IllustrationsRecord{StageRevision: 1, Illustrations: []store.IllustrationRecord{{
		StableID: "ill_seed", LocalKey: "s1", Ordinal: 0, Kind: store.IllustrationScene, Chapter: 1,
		Caption: "Mina speaks", SVG: illustrationTestSVG,
		Quote: evidence.Candidate{Quote: "Mina spoke first.", Chapter: 1},
	}}}
	if _, err := h.db.UpsertIllustrations(ctx, "alice", analysisID, 0, 2, seed); err != nil {
		t.Fatal(err)
	}
	res, err = h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err != nil {
		t.Fatalf("a recorded drawing did not save the run: %v", err)
	}
	view, err = h.svc.ListIllustrations(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Scenes) != 1 || !slices.Equal(view.SkippedChapters, []int{2}) || !slices.Equal(res.SkippedChapters, view.SkippedChapters) {
		t.Fatalf("result skipped %v, view = %d scenes skipped %v, want one scene and [2]", res.SkippedChapters, len(view.Scenes), view.SkippedChapters)
	}
}

// If every unit is skipped nothing was drawn, so the run fails honestly
// instead of reporting an empty success.
func TestIllustrationsAllUnitsSkippedFails(t *testing.T) {
	ft := &fakeTransport{handler: twoChapterHandler(t, func(lo, hi int, body []byte) candIllustrations {
		return candIllustrations{Scenes: []candIllustration{}, Portraits: []candIllustration{}}
	})}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(twoChapterSource))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err == nil {
		t.Fatal("an all-skipped run reported success with nothing drawn")
	}
	if len(res.Scenes) != 0 || !slices.Equal(res.SkippedChapters, []int{1, 2}) {
		t.Fatalf("result = %d scenes, skipped %v, want none and [1 2]", len(res.Scenes), res.SkippedChapters)
	}
}

// A unit filtered as short can still be drawn inside a batch whose range
// spans it. The stored drawing wins: the result never reports a chapter the
// book actually has, and it always agrees with the read view.
func TestIllustrationsDrawnShortUnitNotReportedSkipped(t *testing.T) {
	src := "Chapter 1. One\n\nMina spoke first. " +
		strings.Repeat("The ferry office was quiet and the bell book lay open. ", 5) +
		"\n\nChapter 2. Two\n\nMina whispered the second name.\n\nChapter 3. Three\n\nMina spoke third. " +
		strings.Repeat("Wren turned the brass token over in the lamplight. ", 5) + "\n"
	quotes := map[int]string{1: "Mina spoke first.", 2: "Mina whispered the second name.", 3: "Mina spoke third."}
	ft := &fakeTransport{handler: func(_ int, body []byte) string {
		if !bytes.Contains(body, []byte("Draw from the supplied source only")) {
			return mustJSON(t, twoChapterOverview())
		}
		if bytes.Contains(body, []byte("Portraits-only retry")) {
			return mustJSONIllustrations(t, candIllustrations{Scenes: []candIllustration{}, Portraits: []candIllustration{portraitFor(1)}})
		}
		lo, hi := rangeOf(t, body)
		cand := candIllustrations{Scenes: []candIllustration{}, Portraits: []candIllustration{}}
		for n := lo; n <= hi; n++ {
			q, ok := quotes[n]
			if !ok {
				continue
			}
			// Draws every chapter in the range, including the short one
			// the batch was not asked for.
			cand.Scenes = append(cand.Scenes, candIllustration{
				Key: fmt.Sprintf("s%d", n), Chapter: n, Caption: fmt.Sprintf("Scene %d", n),
				SVG: illustrationTestSVG, Quote: q,
			})
		}
		if bytes.Contains(body, []byte("Also draw portraits")) {
			cand.Portraits = append(cand.Portraits, portraitFor(1))
		}
		return mustJSONIllustrations(t, cand)
	}}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(src))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Scenes) != 3 || len(res.SkippedChapters) != 0 {
		t.Fatalf("result = %d scenes, skipped %v, want all three drawn and no skip", len(res.Scenes), res.SkippedChapters)
	}
	view, err := h.svc.ListIllustrations(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Scenes) != 3 || !slices.Equal(res.SkippedChapters, view.SkippedChapters) {
		t.Fatalf("result skipped %v vs view skipped %v (%d scenes)", res.SkippedChapters, view.SkippedChapters, len(view.Scenes))
	}
}

// An undrawable chapter in an early batch must not stop the later batches:
// the 12-chapter book loses chapter 2 and still draws 3-12.
func TestIllustrationsSkipContinuesLaterBatches(t *testing.T) {
	var src strings.Builder
	for n := 1; n <= 12; n++ {
		fmt.Fprintf(&src, "Chapter %d. Part\n\nMina spoke sentence %d. %s\n\n", n, n,
			strings.Repeat("The bell book waited on the desk. ", 5))
	}
	ov := candidate{
		Characters: []candCharacter{{
			Key: "c1", Name: "Mina", Aliases: []candAlias{},
			FirstQuote: "Mina spoke sentence 1.", FirstChapter: 1,
		}},
		Beats: []candBeat{}, Threads: []candThread{},
	}
	ovJSON := mustJSON(t, ov)
	ft := &fakeTransport{handler: func(_ int, body []byte) string {
		if !bytes.Contains(body, []byte("Draw from the supplied source only")) {
			return ovJSON
		}
		lo, hi := rangeOf(t, body)
		cand := candIllustrations{Scenes: []candIllustration{}, Portraits: []candIllustration{}}
		for n := lo; n <= hi; n++ {
			if n == 2 {
				continue // never comes back, not even on its retry
			}
			cand.Scenes = append(cand.Scenes, candIllustration{
				Key: fmt.Sprintf("s%d", n), Chapter: n, Caption: fmt.Sprintf("Scene %d", n),
				SVG: illustrationTestSVG, Quote: fmt.Sprintf("Mina spoke sentence %d.", n),
			})
		}
		if bytes.Contains(body, []byte("Also draw portraits")) {
			cand.Portraits = append(cand.Portraits, candIllustration{
				Key: "p1", Chapter: 1, CharacterRef: "char1", Caption: "Mina, drawn",
				SVG: illustrationTestSVG, Quote: "Mina spoke sentence 1.",
			})
		}
		return mustJSONIllustrations(t, cand)
	}}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(src.String()))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err != nil {
		t.Fatalf("chapter 2 cost the rest of the book: %v", err)
	}
	if len(res.Scenes) != 11 || !slices.Equal(res.SkippedChapters, []int{2}) {
		t.Fatalf("result = %d scenes, skipped %v, want 11 scenes and [2]", len(res.Scenes), res.SkippedChapters)
	}
	for _, sc := range res.Scenes {
		if sc.Chapter == 2 {
			t.Fatalf("chapter 2 was drawn: %+v", sc)
		}
	}
	if res.Scenes[len(res.Scenes)-1].Chapter != 12 {
		t.Fatalf("last scene = chapter %d, want the final batch still drawn", res.Scenes[len(res.Scenes)-1].Chapter)
	}
}

// A first reply that skips portraits triggers exactly one portraits-only
// retry; its portrait is recorded and the scenes are untouched.
func TestIllustrationsPortraitRetry(t *testing.T) {
	oneChapter := "Chapter 1. One\n\nMina spoke first. " +
		strings.Repeat("The ferry office was quiet and the bell book lay open. ", 5) + "\n"
	ft := &fakeTransport{handler: func(_ int, body []byte) string {
		if !bytes.Contains(body, []byte("Draw from the supplied source only")) {
			return mustJSON(t, twoChapterOverview())
		}
		if bytes.Contains(body, []byte("Portraits-only retry")) {
			return mustJSONIllustrations(t, candIllustrations{Scenes: []candIllustration{}, Portraits: []candIllustration{portraitFor(1)}})
		}
		return mustJSONIllustrations(t, candIllustrations{Scenes: []candIllustration{sceneFor(1)}, Portraits: []candIllustration{}})
	}}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(oneChapter))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 3 { // overview + first batch + portrait retry
		t.Fatalf("calls = %d, want overview + first batch + one portrait retry", ft.count())
	}
	if len(res.Portraits) != 1 || len(res.Scenes) != 1 {
		t.Fatalf("result = %d scenes / %d portraits, want 1 / 1", len(res.Scenes), len(res.Portraits))
	}
}

// Cross-analysis rebase maps a maker's portrait reference onto this
// caller's registry by content, never by the salted ID.
func TestIllustrationsPublishedRebaseByContent(t *testing.T) {
	pub := PublishedIllustrations{
		Through: 0, RangeLo: 1, RangeHi: 2, RequiredUnits: []PublishedUnit{},
		Scenes: []PublishedIllustration{{
			ID: "ill_maker", LocalKey: "s1", Kind: store.IllustrationScene, Chapter: 1,
			Caption: "Mina speaks", SVG: illustrationTestSVG,
			Quote: "Mina spoke first.", ChapterHint: 1, Anchor: EvidenceAnchor{Chapter: 1, OriginalStart: 0, OriginalEnd: 18},
		}},
		Portraits: []PublishedIllustration{{
			ID: "por_maker", LocalKey: "p1", Kind: store.IllustrationPortrait, Chapter: 1,
			Caption: "Mina, drawn", SVG: illustrationTestSVG, Quote: "Mina spoke first.",
			CharacterRef: "char9", CharacterID: "id_maker", CharacterName: "Mina", FirstChapter: 1,
			Anchor: EvidenceAnchor{Chapter: 1, OriginalStart: 0, OriginalEnd: 18},
		}},
	}
	reg := illustrationRegistry{
		chars:     []regChar{{Ref: "char1", ID: "id_caller", Name: "Mina", FirstChapter: 1}},
		charByRef: map[string]int{"char1": 0},
	}
	cand, err := publishedIllustrationsToCandidate(pub, reg)
	if err != nil {
		t.Fatal(err)
	}
	if cand.Portraits[0].CharacterRef != "char1" {
		t.Fatalf("rebased ref = %q, want char1 by content", cand.Portraits[0].CharacterRef)
	}
	// An unknowable character fails closed instead of guessing.
	reg.chars[0].Name = "Someone Else"
	if _, err := publishedIllustrationsToCandidate(pub, reg); err == nil {
		t.Fatal("foreign character rebased by salt")
	}
}

// A tampered published projection is rejected by strict revalidation:
// IDs, captions, drawings and required units are all re-derived.
func TestIllustrationsPublishedTamperRejected(t *testing.T) {
	ft := &fakeTransport{handler: illustrationsHandler(t)}
	h := newHarness(t, ft)
	workID, analysisID, session := h.book(t, "alice", bellSource(t))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{}); err != nil {
		t.Fatal(err)
	}
	ov, err := h.svc.Get(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	reg := buildIllustrationRegistry(ov)
	doc, err := h.db.Document(ctx, "alice", workID)
	if err != nil {
		t.Fatal(err)
	}
	start := doc.Body.Start
	for i := range doc.Chapters {
		doc.Chapters[i].Start = start
		start = doc.Chapters[i].End
	}
	projs, err := h.db.StageProjections(ctx, "alice", analysisID, IllustrationsStageName, 0)
	if err != nil || len(projs) == 0 {
		t.Fatalf("projections = %d err=%v", len(projs), err)
	}
	var pub PublishedIllustrations
	for _, pr := range projs {
		if err := json.Unmarshal(pr.Projection, &pub); err != nil {
			t.Fatal(err)
		}
		if len(pub.Scenes) > 0 {
			break
		}
	}
	check := func(p PublishedIllustrations) error {
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, err = parsePublishedIllustrations(analysisID, reg, doc, len(doc.Chapters), 0, p.RangeLo, p.RangeHi, len(p.Portraits) > 0, raw)
		return err
	}
	if err := check(pub); err != nil {
		t.Fatalf("untampered published projection rejected: %v", err)
	}
	cases := map[string]func(*PublishedIllustrations){
		"svg": func(p *PublishedIllustrations) {
			p.Scenes[0].SVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><script>alert(1)</script></svg>`
		},
		"id": func(p *PublishedIllustrations) { p.Scenes[0].ID = "ill_forged" },
		"anchor": func(p *PublishedIllustrations) {
			p.Scenes[0].Anchor.OriginalStart++
		},
		"required": func(p *PublishedIllustrations) {
			// A required unit the reply does not cover: strict parse
			// must fail rather than accept a forged requirement.
			p.RequiredUnits = append(p.RequiredUnits, PublishedUnit{Lo: p.RangeHi + 1, Hi: p.RangeHi + 1})
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			bad := pub
			bad.RequiredUnits = append([]PublishedUnit{}, pub.RequiredUnits...)
			bad.Scenes = append([]PublishedIllustration{}, pub.Scenes...)
			bad.Portraits = append([]PublishedIllustration{}, pub.Portraits...)
			mutate(&bad)
			if err := check(bad); err == nil {
				t.Fatalf("tampered %s accepted", name)
			}
		})
	}
}

func TestIllustrationsSchemaCompiles(t *testing.T) {
	if IllustrationsSchema().Name != IllustrationsSchemaName {
		t.Fatal("schema name drift")
	}
	if _, err := json.Marshal(illustrationsSchemaJSON); err != nil {
		t.Fatal(err)
	}
	if IllustrationLongBookChapters != 200 {
		t.Fatalf("part-rule threshold drifted to %d", IllustrationLongBookChapters)
	}
}

// A book over one batch runs the stage once per five chapters, shares the
// whole-book prefix, and replays every batch for free.
func TestIllustrationsBatchesAndReplays(t *testing.T) {
	var src strings.Builder
	for n := 1; n <= 12; n++ {
		fmt.Fprintf(&src, "Chapter %d. Part\n\nMina spoke sentence %d. %s\n\n", n, n,
			strings.Repeat("The bell book waited on the desk. ", 5))
	}
	ov := candidate{
		Characters: []candCharacter{{
			Key: "c1", Name: "Mina", Aliases: []candAlias{},
			FirstQuote: "Mina spoke sentence 1.", FirstChapter: 1,
		}},
		Beats: []candBeat{}, Threads: []candThread{},
	}
	ovJSON := mustJSON(t, ov)
	ft := &fakeTransport{handler: func(_ int, body []byte) string {
		if !bytes.Contains(body, []byte("Draw from the supplied source only")) {
			return ovJSON
		}
		m := regexp.MustCompile(`range:(\d+)-(\d+)`).FindSubmatch(body)
		if m == nil {
			t.Fatalf("illustration request has no range: %s", string(body))
		}
		lo, err := strconv.Atoi(string(m[1]))
		if err != nil {
			t.Fatal(err)
		}
		hi, err := strconv.Atoi(string(m[2]))
		if err != nil {
			t.Fatal(err)
		}
		cand := candIllustrations{Scenes: []candIllustration{}, Portraits: []candIllustration{}}
		for n := lo; n <= hi; n++ {
			cand.Scenes = append(cand.Scenes, candIllustration{
				Key: fmt.Sprintf("s%d", n), Chapter: n, Caption: fmt.Sprintf("Scene %d", n),
				SVG: illustrationTestSVG, Quote: fmt.Sprintf("Mina spoke sentence %d.", n),
			})
		}
		if bytes.Contains(body, []byte("Also draw portraits")) {
			cand.Portraits = append(cand.Portraits, candIllustration{
				Key: "p1", Chapter: 1, CharacterRef: "char1", Caption: "Mina, drawn",
				SVG: illustrationTestSVG, Quote: "Mina spoke sentence 1.",
			})
		}
		return mustJSONIllustrations(t, cand)
	}}
	h := newHarness(t, ft)
	_, analysisID, session := h.book(t, "alice", []byte(src.String()))
	ctx := t.Context()
	if _, err := h.svc.Run(ctx, "alice", analysisID, session); err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 4 { // overview + three batches of five chapters
		t.Fatalf("calls = %d, want overview + 3 illustration batches", ft.count())
	}
	if len(res.Scenes) != 12 || len(res.Portraits) != 1 {
		t.Fatalf("published = %d scenes / %d portraits, want 12 / 1", len(res.Scenes), len(res.Portraits))
	}
	if res.CacheHit {
		t.Fatal("first run reported a hit")
	}
	// Every batch carries the whole book as its source prefix.
	for i := 0; i < ft.count(); i++ {
		body := []byte(ft.body(i))
		if bytes.Contains(body, []byte("Mina spoke")) && !bytes.Contains(body, []byte("Mina spoke sentence 12.")) {
			t.Fatalf("call %d did not carry the whole book", i)
		}
	}
	replay, err := h.svc.RunIllustrations(ctx, "alice", analysisID, session, IllustrationsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 4 || !replay.CacheHit || len(replay.Scenes) != 12 {
		t.Fatalf("replay calls=%d cacheHit=%v scenes=%d, want no new call and 12 scenes", ft.count(), replay.CacheHit, len(replay.Scenes))
	}
	// Batch-local ordinals never order the read: the API list is strictly
	// chapter-ascending across all three batches.
	view, err := h.svc.ListIllustrations(ctx, "alice", analysisID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !view.Complete || len(view.Scenes) != 12 {
		t.Fatalf("listed = complete %v / %d scenes, want complete / 12", view.Complete, len(view.Scenes))
	}
	for i, sc := range view.Scenes {
		if sc.Chapter != i+1 || sc.Ordinal != i {
			t.Fatalf("scene %d = chapter %d ordinal %d, want chapter %d strictly ascending", i, sc.Chapter, sc.Ordinal, i+1)
		}
	}
}
