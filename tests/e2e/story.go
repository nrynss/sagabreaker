package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// This file holds the deterministic story specifications shared by the
// e2e tests and the benchmark program. A specification is not an
// answer key handed to the production code: the fixture provider
// only emits a quote when that quote is present verbatim in the
// permitted source it was actually sent, so a restricted request
// cannot produce a later-limit fact through this code either. Real
// grounding/validation still runs in the production stages.

type AliasSpec struct {
	Name    string
	Context string
	Quote   string
	Chapter int
}

type PersonSpec struct {
	Key string
	// WholeName/RestrictedName are the canonical names a reader may
	// learn at the whole-work limit and at a restricted limit (they
	// differ only for a late-reveal person).
	WholeName              string
	RestrictedName         string
	Appearance             int // first chapter the person appears in, by any name
	Priority               bool
	WholeFirstQuote        string
	WholeFirstChapter      int
	RestrictedFirstQuote   string
	RestrictedFirstChapter int
	WholeAliases           []AliasSpec
	RestrictedAliases      []AliasSpec
}

// Names returns every name form this person may be registered under.
func (p PersonSpec) Names() []string {
	out := []string{p.RestrictedName}
	if p.WholeName != p.RestrictedName && p.WholeName != "" {
		out = append(out, p.WholeName)
	}
	return out
}

type BeatSpec struct {
	Key           string
	Title         string
	Kind          string
	Chapter       int
	Reveal        int
	CharacterKeys []string
	ThreadKeys    []string
	Quote         string
}

type ThreadSpec struct {
	Key     string
	Title   string
	Quote   string
	Chapter int
}

type DetailFactSpec struct {
	Title      string
	Kind       string
	Chapter    int
	Quote      string
	Characters []string // acceptable registry names (any one per person slot is not used; each entry is one person, try its variants joined by "|")
	Threads    []string // thread titles
}

type SceneParticipantSpec struct {
	Names []string // acceptable registry names for this participant
	Role  string   // present|mention|recollection
}

type SceneFactSpec struct {
	StartQuote   string
	StartChapter int
	EndQuote     string
	EndChapter   int
	Location     string
	Participants []SceneParticipantSpec
}

type StorySpec struct {
	Name        string
	Text        string
	Signature   string // substring identifying this story in a request source
	Persons     []PersonSpec
	Beats       []BeatSpec
	Threads     []ThreadSpec
	DetailFacts []DetailFactSpec
	Scenes      []SceneFactSpec
	// RevealQuote, when present in a request source, selects the
	// whole-work naming for reveal persons.
	RevealQuote string
	// FutureMarkers are strings that must never appear in a
	// restricted view (through the chapter named by the caller).
	FutureMarkers []string
	// RepeatedQuote occurs more than once (ambiguity fixture).
	RepeatedQuote string
}

func (s *StorySpec) PersonByKey(key string) (PersonSpec, bool) {
	for _, p := range s.Persons {
		if p.Key == key {
			return p, true
		}
	}
	return PersonSpec{}, false
}

func (s *StorySpec) BeatByTitle(title string) (BeatSpec, bool) {
	for _, b := range s.Beats {
		if b.Title == title {
			return b, true
		}
	}
	return BeatSpec{}, false
}

// futureBeatTitles returns, in spec order, the titles of beats set
// in a chapter after afterChapter. Marker lists include these
// titles verbatim: a beat or recap title is a declarative
// paraphrase, so a restricted view leaking one leaks the future
// fact declaratively even when no quote or name is present.
func futureBeatTitles(beats []BeatSpec, afterChapter int) []string {
	var titles []string
	for _, b := range beats {
		if b.Chapter > afterChapter {
			titles = append(titles, b.Title)
		}
	}
	return titles
}

func (s *StorySpec) ThreadByKey(key string) (ThreadSpec, bool) {
	for _, t := range s.Threads {
		if t.Key == key {
			return t, true
		}
	}
	return ThreadSpec{}, false
}

// RepoRoot locates the repository root from this file's location so
// fixtures load identically whatever the process working directory is.
func RepoRoot() (string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("e2e: cannot locate harness file")
	}
	// tests/e2e/story.go -> repo root is two directories up.
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..")), nil
}

func LoadBellText() (string, error) {
	root, err := RepoRoot()
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(root, "testdata", "stories", "the-bell-book.txt"))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func LoadScarletText() (string, error) {
	root, err := RepoRoot()
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(root, "testdata", "stories", "a-study-in-scarlet.txt"))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// BellBookSpec describes the checked-in Bell Book fixture for the
// fixture provider. Every quote below is a verbatim substring of
// testdata/stories/the-bell-book.txt (asserted by the tests).
func BellBookSpec(text string) *StorySpec {
	wrenQuote := "“Call me Wren,” she said."
	identityQuote := "My name is Lúcia Vale."
	sixQuote := "On the final crossing of the Heron, exactly six passengers came home."
	beats := []BeatSpec{
		{Key: "b1", Title: "The bell book records six passengers", Kind: "discovery", Chapter: 2, Reveal: 2, CharacterKeys: []string{"mina"}, ThreadKeys: []string{"t1"}, Quote: sixQuote},
		{Key: "b2", Title: "The crossing carried seven passengers", Kind: "discovery", Chapter: 3, Reveal: 3, CharacterKeys: []string{"mina"}, ThreadKeys: []string{"t1"}, Quote: "On the final crossing of the Heron, exactly seven passengers came home."},
		{Key: "b3", Title: "Wren reveals her name", Kind: "discovery", Chapter: 4, Reveal: 4, CharacterKeys: []string{"wren"}, ThreadKeys: []string{}, Quote: identityQuote},
	}
	// Future markers for the restricted limit used by the flows
	// and benchmark (through chapter 2): the reveal name in full
	// and bare form, the seven-passenger fact with and without
	// "exactly", and — derived from the spec beats above — every
	// future (chapter 3+) beat title, which states the seven
	// count and the identity reveal declaratively.
	markers := []string{"Lúcia Vale", "Lúcia", "exactly seven passengers", "seven passengers"}
	markers = append(markers, futureBeatTitles(beats, 2)...)
	return &StorySpec{
		Name:          "the-bell-book",
		Text:          text,
		Signature:     "Mina opened the ferry office",
		RevealQuote:   identityQuote,
		FutureMarkers: markers,
		RepeatedQuote: "“Mind the step.”",
		Persons: []PersonSpec{
			{
				Key: "mina", WholeName: "Mina", RestrictedName: "Mina", Appearance: 1,
				WholeFirstQuote: "Mina opened the ferry office for the first time in eleven years.", WholeFirstChapter: 1,
				RestrictedFirstQuote: "Mina opened the ferry office for the first time in eleven years.", RestrictedFirstChapter: 1,
				WholeAliases: []AliasSpec{}, RestrictedAliases: []AliasSpec{},
			},
			{
				Key: "wren", WholeName: "Lúcia Vale", RestrictedName: "Wren", Appearance: 1, Priority: true,
				WholeFirstQuote: identityQuote, WholeFirstChapter: 4,
				RestrictedFirstQuote: wrenQuote, RestrictedFirstChapter: 1,
				WholeAliases: []AliasSpec{{
					Name: "Wren", Context: "name she asks Mina to call her",
					Quote: wrenQuote, Chapter: 1,
				}},
				RestrictedAliases: []AliasSpec{},
			},
			{
				Key: "teo", WholeName: "Teo", RestrictedName: "Teo", Appearance: 2,
				WholeFirstQuote: "“Teo is still in Reykjavík,” Mina said.", WholeFirstChapter: 2,
				RestrictedFirstQuote: "“Teo is still in Reykjavík,” Mina said.", RestrictedFirstChapter: 2,
				WholeAliases: []AliasSpec{}, RestrictedAliases: []AliasSpec{},
			},
		},
		Beats: beats,
		Threads: []ThreadSpec{
			{Key: "t1", Title: "What happened on the final crossing of the Heron?", Quote: sixQuote, Chapter: 2},
		},
		DetailFacts: []DetailFactSpec{
			{
				Title: "Mina reads the last entry aloud", Kind: "discovery", Chapter: 2,
				Quote:      "Mina read the last entry aloud.",
				Characters: []string{"Mina"},
				Threads:    []string{"What happened on the final crossing of the Heron?"},
			},
		},
		Scenes: []SceneFactSpec{
			{
				StartQuote: "Wren lifted the book to the light.", StartChapter: 2,
				EndQuote: "“Teo is still in Reykjavík,” Mina said.", EndChapter: 2,
				Location: "",
				Participants: []SceneParticipantSpec{
					{Names: []string{"Wren", "Lúcia Vale"}, Role: "present"},
					{Names: []string{"Mina"}, Role: "present"},
					{Names: []string{"Teo"}, Role: "mention"},
				},
			},
		},
	}
}

// --- Dense cast fixture (deterministic, generated) ---

type densePerson struct {
	key      string
	name     string // restricted/whole canonical except the reveal person
	chapter  int
	sentence string
	alias    string // shared title, if any
}

var denseChapterTitles = []string{
	"Chapter 1. The harbour office",
	"Chapter 2. The harbour map",
	"Chapter 3. The ferry deck",
	"Chapter 4. The quay",
	"Chapter 5. The passenger list",
	"Chapter 6. The token",
}

const denseRevealQuote = "My name is Odette Marlowe. I was the one who carried the harbour map through the fire."
const denseRepeatedQuote = "“Mind the harbour bell.”"

// densePersons is the fixed, ordered cast definition. Order is story
// order; appearance chapters are 1..6 with five new people in each
// of chapters 1-5 and four in chapter 6 (29 people total).
func densePersons() []densePerson {
	return []densePerson{
		{"mira", "Mira Castellan", 1, "Captain Mira Castellan locked the harbour office at dawn.", "Captain"},
		{"jonah", "Jonah Pell", 1, "Captain Jonah Pell mended the harbour nets by the pier.", "Captain"},
		{"bram", "Bram Okafor", 1, "Bram Okafor carried the ferry lantern along the quay.", ""},
		{"ingrid", "Ingrid Halvorsen", 1, "Ingrid Halvorsen sorted the tide charts in the ferry office.", ""},
		{"felix", "Felix Navarro", 1, "Felix Navarro repaired the ferry bell rope before noon.", ""},
		{"rosa", "Rosa Delgado", 2, "Rosa Delgado unfolded the harbour map on the counter.", ""},
		{"sable", "Sable", 2, "“Call me Sable,” she said.", ""},
		{"clara", "Clara Beaumont", 2, "Clara Beaumont copied the passenger list into the harbour ledger.", ""},
		{"henrik", "Henrik Lindqvist", 2, "Henrik Lindqvist oiled the ferry winch beside the pier.", ""},
		{"priya", "Priya Sharma", 2, "Priya Sharma folded the harbour timetable into her pocket.", ""},
		{"dmitri", "Dmitri Koval", 3, "Dmitri Koval counted the wet ropes on the ferry deck.", ""},
		{"esme", "Esme Laurent", 3, "Esme Laurent painted the ferry office door green.", ""},
		{"yusuf", "Yusuf Haddad", 3, "Yusuf Haddad stacked the ferry crates behind the office.", ""},
		{"noor", "Noor Aziz", 3, "Noor Aziz carried the harbour lantern into the ferry office.", ""},
		{"victor", "Victor Petrov", 3, "Victor Petrov checked the ferry bell at the harbour office.", ""},
		{"grace", "Grace Mwangi", 4, "Grace Mwangi mended the ferry sail beside the quay.", ""},
		{"hugo", "Hugo Santos", 4, "Hugo Santos loaded the ferry crates onto the cart.", ""},
		{"isla", "Isla Fitzgerald", 4, "Isla Fitzgerald read the harbour tide table aloud.", ""},
		{"karl", "Karl Brenner", 4, "Karl Brenner swept the ferry office step at dawn.", ""},
		{"lena", "Lena Fischer", 4, "Lena Fischer polished the brass ferry token on her sleeve.", ""},
		{"marco", "Marco Bianchi", 5, "Marco Bianchi tied the ferry boat beside the pier.", ""},
		{"nadia", "Nadia Sokolov", 5, "Nadia Sokolov sorted the harbour receipts at the counter.", ""},
		{"oscar", "Oscar Lindberg", 5, "Oscar Lindberg carried the ferry timetable to the office.", ""},
		{"paula", "Paula Herrero", 5, "Paula Herrero hung the harbour lantern by the ferry office door.", ""},
		{"quentin", "Quentin Roche", 5, "Quentin Roche mended the ferry bench outside the office.", ""},
		{"ruth", "Ruth Adler", 6, "Ruth Adler opened the harbour office window at dawn.", ""},
		{"stefan", "Stefan Weiss", 6, "Stefan Weiss counted the ferry tokens in the till.", ""},
		{"tessa", "Tessa Grant", 6, "Tessa Grant copied the ferry passenger list at the desk.", ""},
		{"umar", "Umar Farouk", 6, "Umar Farouk locked the harbour office door at dusk.", ""},
	}
}

func denseExtras(chapter int) []string {
	switch chapter {
	case 1:
		return []string{denseRepeatedQuote}
	case 2:
		return []string{
			"Rosa asked whether Bram Okafor had seen the harbour map.",
			"Sable traced the ferry route with one finger.",
		}
	case 4:
		return []string{denseRepeatedQuote}
	case 6:
		return []string{
			"Sable set the brass token on the counter.",
			denseRevealQuote,
		}
	}
	return nil
}

// DenseStorySpec builds the synthetic dense-cast story. The text is
// a pure function of the fixed tables above: no randomness, clock or
// map iteration, so repeated builds are byte-identical.
func DenseStorySpec() *StorySpec {
	persons := densePersons()
	var b strings.Builder
	for ch := 1; ch <= 6; ch++ {
		if ch > 1 {
			b.WriteString("\n")
		}
		b.WriteString(denseChapterTitles[ch-1] + "\n\n")
		for _, p := range persons {
			if p.chapter == ch {
				b.WriteString(p.sentence + "\n\n")
			}
		}
		for _, extra := range denseExtras(ch) {
			b.WriteString(extra + "\n\n")
		}
	}
	text := b.String()

	var specs []PersonSpec
	for _, p := range persons {
		sp := PersonSpec{
			Key: p.key, WholeName: p.name, RestrictedName: p.name, Appearance: p.chapter,
			WholeFirstQuote: p.sentence, WholeFirstChapter: p.chapter,
			RestrictedFirstQuote: p.sentence, RestrictedFirstChapter: p.chapter,
			WholeAliases: []AliasSpec{}, RestrictedAliases: []AliasSpec{},
		}
		if p.alias != "" {
			alias := AliasSpec{Name: p.alias, Context: "title while holding the harbour office", Quote: p.sentence, Chapter: p.chapter}
			sp.WholeAliases = []AliasSpec{alias}
			sp.RestrictedAliases = []AliasSpec{alias}
			sp.Priority = true
		}
		if p.key == "sable" {
			sp.WholeName = "Odette Marlowe"
			sp.Priority = true
			sp.WholeFirstQuote = denseRevealQuote
			sp.WholeFirstChapter = 6
			sp.WholeAliases = []AliasSpec{{
				Name: "Sable", Context: "name she asks Rosa to call her",
				Quote: "“Call me Sable,” she said.", Chapter: 2,
			}}
		}
		specs = append(specs, sp)
	}

	threadQuote := "Rosa asked whether Bram Okafor had seen the harbour map."
	beats := []BeatSpec{
		{Key: "b1", Title: "Rosa unfolds the harbour map", Kind: "discovery", Chapter: 2, Reveal: 2, CharacterKeys: []string{"rosa"}, ThreadKeys: []string{"t1"}, Quote: "Rosa Delgado unfolded the harbour map on the counter."},
		{Key: "b2", Title: "The harbour bell warning is repeated", Kind: "other", Chapter: 4, Reveal: 4, CharacterKeys: []string{}, ThreadKeys: []string{}, Quote: denseRepeatedQuote},
		{Key: "b3", Title: "Sable reveals her name", Kind: "discovery", Chapter: 6, Reveal: 6, CharacterKeys: []string{"sable"}, ThreadKeys: []string{}, Quote: denseRevealQuote},
	}
	// Future markers for the restricted limit used by the flows
	// and benchmark (through chapter 3): the reveal name in full
	// and in bare first/last-name forms, every person introduced
	// in chapters 4-6, and — derived from the spec beats above —
	// every future (chapter 4+) beat title, including the
	// declarative reveal title "Sable reveals her name".
	markers := []string{"Odette Marlowe", "Odette", "Marlowe"}
	for _, p := range persons {
		if p.chapter > 3 {
			markers = append(markers, p.name)
		}
	}
	markers = append(markers, futureBeatTitles(beats, 3)...)

	return &StorySpec{
		Name:          "dense-cast",
		Text:          text,
		Signature:     "Captain Mira Castellan locked the harbour office",
		RevealQuote:   denseRevealQuote,
		FutureMarkers: markers,
		RepeatedQuote: denseRepeatedQuote,
		Persons:       specs,
		Beats:         beats,
		Threads: []ThreadSpec{
			{Key: "t1", Title: "Who carried the harbour map through the fire?", Quote: threadQuote, Chapter: 2},
		},
		DetailFacts: nil, // generic fallback (first person sentence in range) plus parent-beat facts
		Scenes: []SceneFactSpec{
			{
				StartQuote: "Rosa Delgado unfolded the harbour map on the counter.", StartChapter: 2,
				EndQuote: "Sable traced the ferry route with one finger.", EndChapter: 2,
				Location: "",
				Participants: []SceneParticipantSpec{
					{Names: []string{"Rosa Delgado"}, Role: "present"},
					{Names: []string{"Sable", "Odette Marlowe"}, Role: "present"},
					{Names: []string{"Bram Okafor"}, Role: "mention"},
				},
			},
		},
	}
}

// ScarletQuote is one exact-quote check against A Study in Scarlet.
// Chapter/volume expectations are overall (1-based) ordinals in the
// local fixture file: chapters 1-7 are Part I (volume 1), chapters
// 8-14 are Part II (volume 2).
type ScarletQuote struct {
	Label         string
	Quote         string
	ChapterHint   int
	Through       int
	ExpectChapter int
	ExpectVolume  int
}

// ScarletCrossVolumeQuotes returns the two RACHE quotes verified in
// the offline cross-volume scenario:
//   - Part I, chapter 3: RACHE scrawled in blood-red letters on the
//     wall of the Lauriston Gardens room.
//   - Part II, chapter 6 (overall chapter 13): Jefferson Hope, in
//     his own account, remembers a German found in New York with
//     RACHE written up above him — the source he copied.
//
// Both quotes are resolved by the production evidence code against
// the ingested fixture text; nothing here asserts them by fiat.
func ScarletCrossVolumeQuotes() []ScarletQuote {
	return []ScarletQuote{
		{
			Label:         "part1-rache-scrawled-on-wall",
			Quote:         "scrawled in blood-red letters a single word- RACHE.",
			ChapterHint:   3,
			Through:       14,
			ExpectChapter: 3,
			ExpectVolume:  1,
		},
		{
			Label:         "part2-hope-remembered-a-german-with-rache",
			Quote:         "I remembered a German being found in New York with RACHE written up above him",
			ChapterHint:   13,
			Through:       14,
			ExpectChapter: 13,
			ExpectVolume:  2,
		},
	}
}
