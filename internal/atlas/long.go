package atlas

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/prompts"
)

// Asked for the ordinary overview of the Mahabharata, Savant made up every
// first-appearance quote. Very long texts therefore get a smaller request: no
// surrounding words, no chapter numbers, and no first appearances. Those are
// found here, by searching the text for the name. Everything else is checked
// as usual. The longest book read the ordinary way, the Bible, is 1.2M tokens.
const (
	longTextTokens   = 2_000_000
	longStageVersion = StageVersion + "-long"
	longSchemaName   = "overview_long"
	// mentionBytes bounds each side of a first mention in text without
	// sentence ends.
	mentionBytes = 300
)

func longSchema() *savant.Schema {
	return &savant.Schema{Name: longSchemaName, Definition: []byte(`{
  "type": "object",
  "properties": {
    "characters": {"type": "array", "items": {"type": "object", "properties": {
      "key": {"type": "string"},
      "name": {"type": "string"},
      "other_names": {"type": "array", "items": {"type": "object", "properties": {
        "name": {"type": "string"},
        "quote": {"type": "string"}
      }, "required": ["name", "quote"], "additionalProperties": false}}
    }, "required": ["key", "name", "other_names"], "additionalProperties": false}},
    "events": {"type": "array", "items": {"type": "object", "properties": {
      "character_keys": {"type": "array", "items": {"type": "string"}},
      "key": {"type": "string"},
      "kind": {"type": "string", "enum": ["introduction", "discovery", "choice", "reversal", "reunion", "resolution", "turning_point", "other"]},
      "quote": {"type": "string"},
      "title": {"type": "string"}
    }, "required": ["character_keys", "key", "kind", "quote", "title"], "additionalProperties": false}},
    "threads": {"type": "array", "items": {"type": "object", "properties": {
      "key": {"type": "string"},
      "quote": {"type": "string"},
      "title": {"type": "string"}
    }, "required": ["key", "quote", "title"], "additionalProperties": false}}
  },
  "required": ["characters", "events", "threads"],
  "additionalProperties": false
}`)}
}

type longReply struct {
	Characters []struct {
		Key        string `json:"key"`
		Name       string `json:"name"`
		OtherNames []struct {
			Name  string `json:"name"`
			Quote string `json:"quote"`
		} `json:"other_names"`
	} `json:"characters"`
	Events []struct {
		CharacterKeys []string `json:"character_keys"`
		Key           string   `json:"key"`
		Kind          string   `json:"kind"`
		Quote         string   `json:"quote"`
		Title         string   `json:"title"`
	} `json:"events"`
	Threads []struct {
		Key   string `json:"key"`
		Quote string `json:"quote"`
		Title string `json:"title"`
	} `json:"threads"`
}

// longSpec turns the ordinary overview stage into the one for very long texts.
// The published result has the same form, so its readers need no change.
func longSpec(spec analysis.Spec, doc *ingest.Document, through int) analysis.Spec {
	spec.StageVersion, spec.PromptVersion = longStageVersion, prompts.OverviewLongVersion
	spec.Instructions, spec.Schema = prompts.OverviewLong, longSchema()
	spec.TaskText = "Describe this story: at most 20 characters, at most 40 events and at most 10 threads. " +
		"Cover the whole source, not only its opening."
	transform := spec.Transform
	spec.Transform = func(raw json.RawMessage) (json.RawMessage, error) {
		if !isPublished(raw) {
			var err error
			if raw, err = fromLongReply(doc, through, raw); err != nil {
				return nil, err
			}
		}
		return transform(raw)
	}
	return spec
}

// fromLongReply rewrites a reply as an ordinary candidate.
func fromLongReply(doc *ingest.Document, through int, raw []byte) ([]byte, error) {
	var in longReply
	if err := jsonv2.Unmarshal(raw, &in, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, fieldErr("malformed long overview")
	}
	out := candidate{Characters: []candCharacter{}, Beats: []candBeat{}, Threads: []candThread{}}
	// A person listed twice under one name is kept once.
	keys, names := map[string]string{}, map[string]string{}
	for _, c := range in.Characters {
		name, err := normalizedMatch(strings.TrimSpace(c.Name))
		if err != nil {
			continue
		}
		if first, ok := names[name]; ok {
			keys[c.Key] = first
			continue
		}
		names[name], keys[c.Key] = c.Key, c.Key
		n := candCharacter{Key: c.Key, Name: c.Name, Aliases: []candAlias{}}
		// Without a mention the quote stays empty and the character is dropped
		// by the usual check.
		if m, ok := firstMention(doc, through, c.Name); ok {
			n.FirstQuote, n.FirstChapter, n.FirstBefore, n.FirstAfter = m.Quote, m.Chapter, m.Before, m.After
		}
		for _, a := range c.OtherNames {
			if len(n.Aliases) < maxAliases {
				n.Aliases = append(n.Aliases, candAlias{Name: a.Name, Quote: a.Quote})
			}
		}
		out.Characters = append(out.Characters, n)
	}
	// The model often leaves other_names empty. The text itself still
	// spells some names two ways, so join those deterministically.
	addSpellingVariants(doc, through, out.Characters)
	for _, e := range in.Events {
		b := candBeat{Key: e.Key, Title: e.Title, Kind: e.Kind, Quote: e.Quote, CharacterKeys: []string{}, ThreadKeys: []string{}}
		seen := map[string]bool{}
		for _, k := range e.CharacterKeys {
			// An unknown key is left in place, to be refused as usual.
			if to, ok := keys[k]; ok {
				k = to
			}
			if !seen[k] {
				seen[k] = true
				b.CharacterKeys = append(b.CharacterKeys, k)
			}
		}
		out.Beats = append(out.Beats, b)
	}
	for _, t := range in.Threads {
		out.Threads = append(out.Threads, candThread{Key: t.Key, Title: t.Title, Quote: t.Quote})
	}
	return json.Marshal(out)
}

// mention is one verified occurrence of a name: the evidence candidate that
// leads the checker to it, and the source's own spelling of the name.
type mention struct {
	evidence.Candidate
	Name string
}

// firstMention returns the first sentence inside the limit that holds name,
// with whatever is needed to lead the evidence check to that very place.
// Chapter headings do not count.
func firstMention(doc *ingest.Document, through int, name string) (evidence.Candidate, bool) {
	m, ok := firstMentionIn(doc, through, name, false)
	return m.Candidate, ok
}

// firstMentionFold is firstMention with case folded: the name matches
// whatever its case, and the source's spelling of it is returned. A chapter
// whose lowercased text changes length is skipped, so offsets stay original.
func firstMentionFold(doc *ingest.Document, through int, name string) (evidence.Candidate, string, bool) {
	m, ok := firstMentionIn(doc, through, name, true)
	return m.Candidate, m.Name, ok
}

func firstMentionIn(doc *ingest.Document, through int, name string, foldText bool) (mention, bool) {
	needle, err := ingest.Normalize(strings.TrimSpace(name))
	if err != nil || needle.Value == "" {
		return mention{}, false
	}
	fold := func(s string) string {
		if foldText {
			return strings.ToLower(s)
		}
		return s
	}
	needle.Value = fold(needle.Value)
	for _, ch := range doc.Chapters[:through] {
		text, err := doc.Normalize(ch.Range)
		if err != nil {
			return mention{}, false
		}
		hay := fold(text.Value)
		if len(hay) != len(text.Value) {
			continue
		}
		body := 0
		if title, err := ingest.Normalize(ch.Title); err == nil && title.Value != "" {
			heading := fold(title.Value)
			if i := strings.Index(hay, heading); i >= 0 && i <= mentionBytes {
				body = i + len(heading)
			}
		}
		for from := body; ; {
			i := strings.Index(hay[from:], needle.Value)
			if i < 0 {
				break
			}
			at := from + i
			from = at + len(needle.Value)
			if !wholeWord(hay, at, from) {
				continue
			}
			start, end := sentence(hay, body, at, from)
			quote := text.Value[start:end]
			before := strings.TrimSpace(text.Value[wordStart(hay, max(body, start-100), start):start])
			after := strings.TrimSpace(text.Value[end:wordEnd(hay, min(len(hay), end+100), end)])
			for _, c := range []evidence.Candidate{
				{Quote: quote, Chapter: ch.Ordinal},
				{Quote: quote, Chapter: ch.Ordinal, Before: before, After: after},
			} {
				res, err := evidence.Resolve(doc, through, c)
				if err == nil && res.Status == evidence.Exact && res.Passage.Chapter == ch.Ordinal && res.Passage.Normalized.Start == start {
					return mention{Candidate: c, Name: text.Value[at:from]}, true
				}
			}
		}
	}
	return mention{}, false
}

// maxSpellingVariants bounds the variants tried for one name.
const maxSpellingVariants = 24

// spellingPairs are the conservative romanization swaps tried one at a
// time: s written with or without a following h (or as a doubled h plus
// s), aspirated consonants written with or without h, and long vowels
// written doubled or single. Each row is applied at every occurrence of
// its first form.
var spellingPairs = [][2]string{
	{"hsh", "ss"}, {"ss", "hsh"},
	{"sh", "s"}, {"s", "sh"},
	{"ch", "c"}, {"th", "t"}, {"ph", "p"}, {"bh", "b"},
	{"dh", "d"}, {"kh", "k"}, {"gh", "g"}, {"jh", "j"},
	{"aa", "a"}, {"a", "aa"}, {"ii", "i"}, {"i", "ii"},
	{"uu", "u"}, {"u", "uu"},
}

// spellingVariants returns conservative spelling variants of an already
// normalized name: the same name without diacritics, with one romanization
// swap, or with one doubled consonant collapsed. Nothing else is changed.
func spellingVariants(name string) []string {
	seen := map[string]bool{name: true}
	var out []string
	add := func(v string) {
		if v == "" || seen[v] || len(out) >= maxSpellingVariants {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	add(stripMarks(name))
	for _, pair := range spellingPairs {
		from, to := pair[0], pair[1]
		for i := 0; i < len(name); {
			j := strings.Index(name[i:], from)
			if j < 0 {
				break
			}
			at := i + j
			add(name[:at] + to + name[at+len(from):])
			i = at + len(from)
		}
	}
	runes := []rune(name)
	for i := 0; i+1 < len(runes); i++ {
		if runes[i] == runes[i+1] {
			add(string(runes[:i]) + string(runes[i+1:]))
		}
	}
	return out
}

// stripMarks removes combining marks (accents, dots, macrons) after
// canonical decomposition, so a name written with diacritics can meet the
// source's plain spelling.
func stripMarks(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(r)
	}
	return norm.NFC.String(b.String())
}

// addSpellingVariants joins each cast member to the spelling variants of
// its name that the source itself uses. A variant is added only when it
// occurs in the permitted text, when exactly one cast member could own it,
// and when it is a personal name rather than a shared title. Its quote is
// the first sentence holding it, verified exact like any other alias.
func addSpellingVariants(doc *ingest.Document, through int, chars []candCharacter) {
	owners := make(map[string]map[int]bool)
	variants := make(map[string]map[int]bool)
	perChar := make([][]string, len(chars))
	for i, c := range chars {
		// A character with no verified first mention is dropped later;
		// it must not claim a variant from one that survives.
		if c.FirstQuote == "" {
			continue
		}
		for _, n := range append([]string{c.Name}, aliasNames(c)...) {
			norm, err := normalizedMatch(n)
			if err != nil || norm == "" {
				continue
			}
			if owners[norm] == nil {
				owners[norm] = map[int]bool{}
			}
			owners[norm][i] = true
		}
		if !personalName(c.Name) {
			continue
		}
		base, err := normalizedMatch(c.Name)
		if err != nil || base == "" {
			continue
		}
		for _, v := range spellingVariants(base) {
			if !personalName(v) {
				continue
			}
			perChar[i] = append(perChar[i], v)
			if variants[v] == nil {
				variants[v] = map[int]bool{}
			}
			variants[v][i] = true
		}
	}
	for i := range chars {
		c := &chars[i]
		for _, v := range perChar[i] {
			if len(c.Aliases) >= maxAliases {
				break
			}
			// A variant two members could own is never merged; one that
			// is already a recorded name belongs to that record.
			if len(variants[v]) != 1 || len(owners[v]) != 0 {
				continue
			}
			m, display, ok := firstMentionFold(doc, through, v)
			if !ok || display == "" {
				continue
			}
			c.Aliases = append(c.Aliases, candAlias{
				Name: display, Quote: m.Quote, Chapter: m.Chapter, Before: m.Before, After: m.After,
			})
			owners[v] = map[int]bool{i: true}
		}
	}
}

func wholeWord(s string, start, end int) bool {
	l, _ := utf8.DecodeLastRuneInString(s[:start])
	r, _ := utf8.DecodeRuneInString(s[end:])
	return !isWordRune(l) && !isWordRune(r)
}

// sentence widens [at, end) to the sentence around it, never past low and at
// most mentionBytes to either side.
func sentence(s string, low, at, end int) (int, int) {
	start := max(low, at-mentionBytes)
	cut := start > low
	for i := at - 1; i > start; i-- {
		if s[i] == ' ' && sentenceEnd(s[:i]) {
			start, cut = i, false
			break
		}
	}
	if cut {
		start = wordStart(s, start, at)
	}
	for start < at && s[start] == ' ' {
		start++
	}
	stop := min(len(s), end+mentionBytes)
	for i := end; i <= stop; i++ {
		if (i == len(s) || s[i] == ' ') && sentenceEnd(s[:i]) {
			return start, i
		}
	}
	if stop < len(s) {
		stop = wordEnd(s, stop, end)
	}
	return start, stop
}

func sentenceEnd(s string) bool {
	s = strings.TrimRight(s, `"')`)
	return s != "" && strings.ContainsRune(".!?", rune(s[len(s)-1]))
}

// wordStart moves i forward to just after a space, and wordEnd moves i back to
// a space, so that no word is cut.
func wordStart(s string, i, limit int) int {
	if i == 0 || s[i-1] == ' ' {
		return i
	}
	if j := strings.IndexByte(s[i:limit], ' '); j >= 0 {
		return i + j + 1
	}
	return limit
}

func wordEnd(s string, i, limit int) int {
	if i == len(s) || s[i] == ' ' {
		return i
	}
	if j := strings.LastIndexByte(s[limit:i], ' '); j >= 0 {
		return limit + j
	}
	return limit
}
