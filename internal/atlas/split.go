package atlas

import (
	"cmp"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/prompts"
)

// A permitted text too long for one call is read in parts. Each part is a
// stage of its own, stored and checked against that part only, so a retry
// never pays again for a finished one. A last call then works on the checked
// results, never on the book, and Go applies its choices. The outcome is an
// ordinary overview stage: every reader of it is unchanged.
const (
	combinedStageVersion = StageVersion + analysis.PartsSuffix
	combineSchemaName    = "overview_combine"
	combineOutputTokens  = 32768
	// recordQuoteBytes keeps long quotes from crowding the record. The full
	// quote stays in the part's result.
	recordQuoteBytes = 400
)

// partTimeout ends a part that runs on. Finished live parts took about four
// minutes, while one ran to the fifteen-minute limit without finishing.
const partTimeout = 8 * time.Minute

func combineSchema() *savant.Schema {
	return &savant.Schema{Name: combineSchemaName, Definition: []byte(`{
  "type": "object",
  "properties": {
    "characters": {"type": "array", "items": {"type": "object", "properties": {
      "keys": {"type": "array", "items": {"type": "string"}},
      "name": {"type": "string"}
    }, "required": ["keys", "name"], "additionalProperties": false}},
    "beats": {"type": "array", "items": {"type": "string"}},
    "threads": {"type": "array", "items": {"type": "object", "properties": {
      "keys": {"type": "array", "items": {"type": "string"}},
      "title": {"type": "string"}
    }, "required": ["keys", "title"], "additionalProperties": false}}
  },
  "required": ["characters", "beats", "threads"],
  "additionalProperties": false
}`)}
}

// partRecord holds one part's checked overview in whole-book coordinates.
// Keys carry the part number, so they are unique across parts.
type partRecord struct {
	candidate
	at map[string]int // beat key -> original byte offset, for telling order
}

// partsSpec runs the stage of every part and returns the overview stage that
// combines them. release must be called once that stage has run.
func (s *Service) partsSpec(ctx context.Context, v *reader.View, single analysis.Spec, doc *ingest.Document) (combined analysis.Spec, release func(), err error) {
	release = func() {}
	parts, err := v.Parts(s.stages.Split())
	if err != nil {
		return combined, release, err
	}
	through, effective := v.Through(), single.EffectiveThroughValue()
	spans := make([]analysis.Span, len(parts))
	for i, p := range parts {
		spans[i] = p.Span
	}
	plan, err := json.Marshal(spans)
	if err != nil {
		return combined, release, err
	}
	specs := make([]analysis.Spec, len(parts))
	sections := make([]*ingest.Document, len(parts))
	for i, p := range parts {
		section, err := doc.Section(p.From, p.To)
		if err != nil {
			return combined, release, err
		}
		sections[i] = section
		// Rules relax only when the reader has the whole work, exactly as for
		// a text read at once; the number itself is local to the part.
		count, local := len(section.Chapters), 0
		if effective != 0 {
			local = count
		}
		spec := single
		spec.Stage, spec.Source = analysis.OverviewPartStage, p.Source
		spec.RangeLo, spec.RangeHi = p.From, p.To
		spec.Timeout = partTimeout
		spec.RegistryHash = analysis.RegistryHashOf(plan)
		spec.TaskText = fmt.Sprintf("The source is part %d of %d of a longer text: chapters %d to %d. Number chapters "+
			"as in the whole text, so the first chapter in this source is chapter %d. When this source says that a person "+
			"is also known by another name, record that name as an alias. ", i+1, len(parts), p.From, p.To, p.From) + single.TaskText
		spec.Transform = func(raw json.RawMessage) (json.RawMessage, error) {
			return transformOverview(single.AnalysisID, section, count, local, localChapters(raw, p.From, count))
		}
		spec.Validate = func(raw json.RawMessage) error {
			_, _, _, err := parsePublished(single.AnalysisID, section, count, local, raw)
			return err
		}
		specs[i] = spec
	}
	hold, release, err := s.stages.HoldStages(ctx, specs, combineOutputTokens)
	if err != nil {
		return combined, release, err
	}

	records := make([]partRecord, len(parts))
	failures := make([]error, len(parts))
	var wg sync.WaitGroup
	for i := range specs {
		wg.Go(func() {
			out, err := s.stages.Run(ctx, specs[i])
			if err != nil {
				failures[i] = fmt.Errorf("chapters %d to %d: %w", parts[i].From, parts[i].To, err)
				return
			}
			count, local := len(sections[i].Chapters), 0
			if effective != 0 {
				local = count
			}
			ov, cand, _, err := parsePublished(single.AnalysisID, sections[i], count, local, out.Projection)
			if err != nil {
				failures[i] = err
				return
			}
			records[i], failures[i] = wholeBookRecord(doc, through, i+1, parts[i].From, ov, cand)
		})
	}
	wg.Wait()
	// Finished parts are stored. Nothing is combined unless all are there, so
	// an incomplete reading can never pass for the whole text.
	if err := errors.Join(failures...); err != nil {
		return combined, release, err
	}
	record, err := recordSource(records, spans)
	if err != nil {
		return combined, release, err
	}

	combined = single
	combined.StageVersion, combined.PromptVersion = combinedStageVersion, prompts.OverviewCombineVersion
	combined.Instructions, combined.Source = prompts.OverviewCombine, record
	combined.Schema, combined.MaxOutputTokens = combineSchema(), combineOutputTokens
	// A shortened range would mean nothing here.
	combined.MaxAttempts, combined.Timeout = 1, partTimeout
	combined.Hold = hold
	combined.RegistryHash = analysis.RegistryHashOf([]byte(record))
	combined.TaskText = fmt.Sprintf("Combine the %d parts of the record into one overview.", len(parts))
	combined.Transform = func(raw json.RawMessage) (json.RawMessage, error) {
		if !isPublished(raw) {
			var err error
			if raw, err = combine(records, effective == 0, raw); err != nil {
				return nil, err
			}
		}
		return transformOverview(single.AnalysisID, doc, through, effective, raw)
	}
	return combined, release, nil
}

// localChapters renumbers a raw candidate from whole-text chapters to those of
// its part. A number outside the part becomes "no hint": quotes are still
// checked inside the part. Published and malformed bytes pass through.
func localChapters(raw []byte, from, count int) []byte {
	var c candidate
	if isPublished(raw) || jsonv2.Unmarshal(raw, &c, jsonv2.RejectUnknownMembers(true)) != nil {
		return raw
	}
	c.renumber(func(chapter int) int {
		if chapter < from || chapter >= from+count {
			return 0
		}
		return chapter - from + 1
	})
	out, err := json.Marshal(c)
	if err != nil {
		return raw
	}
	return out
}

func (c *candidate) renumber(f func(int) int) {
	for i := range c.Characters {
		c.Characters[i].FirstChapter = f(c.Characters[i].FirstChapter)
		for j := range c.Characters[i].Aliases {
			a := &c.Characters[i].Aliases[j]
			a.Chapter = f(a.Chapter)
		}
	}
	for i := range c.Beats {
		c.Beats[i].Chapter, c.Beats[i].RevealChapter = f(c.Beats[i].Chapter), f(c.Beats[i].RevealChapter)
	}
	for i := range c.Threads {
		c.Threads[i].Chapter = f(c.Threads[i].Chapter)
	}
}

// wholeBookRecord moves a part's result to whole-book chapters. A quote unique
// in its part can repeat elsewhere, so each is pinned to the passage already
// found for it.
func wholeBookRecord(doc *ingest.Document, through, part, from int, ov Overview, cand candidate) (partRecord, error) {
	rec := partRecord{at: make(map[string]int)}
	key := func(k string) string { return fmt.Sprintf("p%d%s", part, k) }
	keys := func(in []string) []string {
		out := make([]string, len(in))
		for i, k := range in {
			out[i] = key(k)
		}
		return out
	}
	// Short keys of our own: the model's may be long, and must stay valid.
	short := make(map[string]string)
	for i, c := range cand.Characters {
		short["c"+c.Key] = fmt.Sprintf("c%d", i+1)
	}
	for i, t := range cand.Threads {
		short["t"+t.Key] = fmt.Sprintf("t%d", i+1)
	}
	rename := func(kind string, in []string) []string {
		out := make([]string, len(in))
		for i, k := range in {
			out[i] = short[kind+k]
		}
		return keys(out)
	}
	for i, c := range cand.Characters {
		pin, err := pinQuote(doc, through, from, c.FirstQuote, c.FirstBefore, c.FirstAfter, ov.Characters[i].FirstPassage)
		if err != nil {
			return rec, err
		}
		nc := candCharacter{Key: key(short["c"+c.Key]), Name: c.Name, Unresolved: c.Unresolved, Aliases: []candAlias{},
			FirstQuote: pin.Quote, FirstChapter: pin.Chapter, FirstBefore: pin.Before, FirstAfter: pin.After}
		for j, a := range c.Aliases {
			pin, err := pinQuote(doc, through, from, a.Quote, a.Before, a.After, ov.Characters[i].Aliases[j].Passage)
			if err != nil {
				return rec, err
			}
			nc.Aliases = append(nc.Aliases, candAlias{Name: a.Name, Context: a.Context, Quote: pin.Quote,
				Chapter: pin.Chapter, Before: pin.Before, After: pin.After})
		}
		rec.Characters = append(rec.Characters, nc)
	}
	for i, t := range cand.Threads {
		pin, err := pinQuote(doc, through, from, t.Quote, t.Before, t.After, ov.Threads[i].Passage)
		if err != nil {
			return rec, err
		}
		rec.Threads = append(rec.Threads, candThread{Key: key(short["t"+t.Key]), Title: t.Title, Quote: pin.Quote,
			Chapter: pin.Chapter, Before: pin.Before, After: pin.After})
	}
	alive := func(kind string, in []string) []string {
		var out []string
		for _, k := range in {
			if short[kind+k] != "" {
				out = append(out, k)
			}
		}
		return rename(kind, out)
	}
	for i, b := range cand.Beats {
		p := ov.Beats[i].Passage
		pin, err := pinQuote(doc, through, from, b.Quote, b.Before, b.After, p)
		if err != nil {
			return rec, err
		}
		k := key(fmt.Sprintf("b%d", i+1))
		rec.at[k] = p.Original.Start
		rec.Beats = append(rec.Beats, candBeat{Key: k, Title: b.Title, Kind: b.Kind, Chapter: pin.Chapter,
			RevealChapter: ov.Beats[i].RevealChapter + from - 1, CharacterKeys: alive("c", b.CharacterKeys),
			ThreadKeys: alive("t", b.ThreadKeys), Quote: pin.Quote, Before: pin.Before, After: pin.After})
	}
	return rec, nil
}

// pinQuote finds the hint and neighbouring words that lead the whole-book
// check to exactly the passage the part check found.
func pinQuote(doc *ingest.Document, through, from int, quote, before, after string, p *evidence.Passage) (evidence.Candidate, error) {
	if p == nil {
		return evidence.Candidate{}, fieldErr("part passage")
	}
	chapter := p.Chapter + from - 1
	for _, c := range []evidence.Candidate{
		{Quote: quote, Chapter: chapter},
		{Quote: quote, Chapter: chapter, Before: before, After: after},
		{Quote: quote, Chapter: chapter, Before: p.Before, After: p.After},
	} {
		res, err := evidence.Resolve(doc, through, c)
		if err == nil && res.Passage != nil && res.Passage.Original == p.Original {
			return c, nil
		}
	}
	return evidence.Candidate{}, fieldErr("part quote has no single place in the text")
}

// recordSource renders the checked results as the source of the final call. It
// holds no IDs, so it is the same for every reader of a public edition.
func recordSource(records []partRecord, spans []analysis.Span) (string, error) {
	type alias struct {
		Name    string `json:"name"`
		Context string `json:"context"`
		Quote   string `json:"quote"`
	}
	type character struct {
		Key        string  `json:"key"`
		Name       string  `json:"name"`
		Unresolved bool    `json:"unresolved,omitempty"`
		Aliases    []alias `json:"aliases,omitempty"`
		Chapter    int     `json:"chapter"`
		Quote      string  `json:"quote"`
	}
	type beat struct {
		Key        string   `json:"key"`
		Title      string   `json:"title"`
		Kind       string   `json:"kind"`
		Chapter    int      `json:"chapter"`
		Characters []string `json:"characters"`
		Threads    []string `json:"threads"`
		Quote      string   `json:"quote"`
	}
	type thread struct {
		Key     string `json:"key"`
		Title   string `json:"title"`
		Chapter int    `json:"chapter"`
		Quote   string `json:"quote"`
	}
	type part struct {
		analysis.Span
		Characters []character `json:"characters"`
		Beats      []beat      `json:"beats"`
		Threads    []thread    `json:"threads"`
	}
	clip := func(s string) string {
		if len(s) <= recordQuoteBytes {
			return s
		}
		return strings.ToValidUTF8(s[:recordQuoteBytes], "") + "…"
	}
	out := make([]part, len(records))
	for i, r := range records {
		p := part{Span: spans[i], Characters: []character{}, Beats: []beat{}, Threads: []thread{}}
		for _, c := range r.Characters {
			nc := character{Key: c.Key, Name: c.Name, Unresolved: c.Unresolved, Chapter: c.FirstChapter, Quote: clip(c.FirstQuote)}
			for _, a := range c.Aliases {
				nc.Aliases = append(nc.Aliases, alias{a.Name, a.Context, clip(a.Quote)})
			}
			p.Characters = append(p.Characters, nc)
		}
		for _, b := range r.Beats {
			p.Beats = append(p.Beats, beat{b.Key, b.Title, b.Kind, b.Chapter, b.CharacterKeys, b.ThreadKeys, clip(b.Quote)})
		}
		for _, t := range r.Threads {
			p.Threads = append(p.Threads, thread{t.Key, t.Title, t.Chapter, clip(t.Quote)})
		}
		out[i] = p
	}
	raw, err := json.Marshal(map[string]any{"parts": out})
	return string(raw), err
}

// combine applies the model's choices to the checked records and returns an
// ordinary candidate. The model can only select and join entries: every name,
// title and quote comes from the records.
//
// Joining two names for one person can itself be a spoiler, and the model may
// know the answer from outside the book. Under a reading limit (whole false)
// entries are therefore joined only when they share a recorded name. With the
// whole work open the model may also join entries of different parts.
func combine(records []partRecord, whole bool, raw []byte) ([]byte, error) {
	var choice struct {
		Characters []struct {
			Keys []string `json:"keys"`
			Name string   `json:"name"`
		} `json:"characters"`
		Beats   []string `json:"beats"`
		Threads []struct {
			Keys  []string `json:"keys"`
			Title string   `json:"title"`
		} `json:"threads"`
	}
	if jsonv2.Unmarshal(raw, &choice, jsonv2.RejectUnknownMembers(true)) != nil ||
		choice.Characters == nil || choice.Beats == nil || choice.Threads == nil {
		return nil, fieldErr("malformed combination")
	}
	type person struct {
		candCharacter
		part int
	}
	people, beats, threads := map[string]person{}, map[string]candBeat{}, map[string]candThread{}
	at := map[string]int{}
	for i, r := range records {
		for _, c := range r.Characters {
			people[c.Key] = person{c, i}
		}
		for _, b := range r.Beats {
			beats[b.Key], at[b.Key] = b, r.at[b.Key]
		}
		for _, t := range r.Threads {
			threads[t.Key] = t
		}
	}

	out := candidate{Characters: []candCharacter{}, Beats: []candBeat{}, Threads: []candThread{}}
	joined := make(map[string]string) // record key -> key in the result
	for _, g := range choice.Characters {
		var members []person
		for _, k := range g.Keys {
			p, ok := people[k]
			if !ok {
				return nil, fieldErr("combination names an unknown character")
			}
			if _, used := joined[k]; used || slices.ContainsFunc(members, func(m person) bool { return m.Key == k }) {
				continue
			}
			members = append(members, p)
		}
		for len(members) > 0 {
			// Grow one person from the first entry; whatever has no link to it
			// stays a separate person.
			same, rest := members[:1:1], members[1:]
			for grown := true; grown; {
				grown = false
				var left []person
				for _, p := range rest {
					if slices.ContainsFunc(same, func(m person) bool {
						return whole && m.part != p.part || sharedName(m.candCharacter, p.candCharacter)
					}) {
						same, grown = append(same, p), true
					} else {
						left = append(left, p)
					}
				}
				rest = left
			}
			members = rest
			if len(out.Characters) == MaxCharacters {
				continue
			}
			slices.SortStableFunc(same, func(a, b person) int { return cmp.Compare(a.part, b.part) })
			entries := make([]candCharacter, len(same))
			for i, p := range same {
				entries[i] = p.candCharacter
			}
			c := joinCharacters(entries, g.Name)
			c.Key = fmt.Sprintf("c%d", len(out.Characters)+1)
			for _, p := range same {
				joined[p.Key] = c.Key
			}
			out.Characters = append(out.Characters, c)
		}
	}

	joinedThreads := make(map[string]string)
	for _, g := range choice.Threads {
		var first *candThread
		key := fmt.Sprintf("t%d", len(out.Threads)+1)
		title := ""
		for _, k := range g.Keys {
			t, ok := threads[k]
			if !ok {
				return nil, fieldErr("combination names an unknown thread")
			}
			if _, used := joinedThreads[k]; used || len(out.Threads) == MaxThreads {
				continue
			}
			joinedThreads[k] = key
			if t.Title == strings.TrimSpace(g.Title) {
				title = t.Title
			}
			if first == nil || t.Chapter < first.Chapter {
				first = &t
			}
		}
		if first == nil {
			continue
		}
		t := *first
		t.Key = key
		if title != "" {
			t.Title = title
		}
		out.Threads = append(out.Threads, t)
	}

	remap := func(in []string, to map[string]string) []string {
		kept := []string{}
		for _, k := range in {
			if n := to[k]; n != "" && !slices.Contains(kept, n) {
				kept = append(kept, n)
			}
		}
		return kept
	}
	taken := make(map[string]bool)
	for _, k := range choice.Beats {
		b, ok := beats[k]
		if !ok {
			return nil, fieldErr("combination names an unknown beat")
		}
		if taken[k] || len(out.Beats) == MaxBeats {
			continue
		}
		taken[k] = true
		b.CharacterKeys, b.ThreadKeys = remap(b.CharacterKeys, joined), remap(b.ThreadKeys, joinedThreads)
		out.Beats = append(out.Beats, b)
	}
	slices.SortStableFunc(out.Beats, func(a, b candBeat) int { return cmp.Compare(at[a.Key], at[b.Key]) })
	return json.Marshal(out)
}

// sharedName reports whether two entries record the same name or alias.
func sharedName(a, b candCharacter) bool {
	names := make(map[string]bool)
	add := func(c candCharacter, f func(string)) {
		f(c.Name)
		for _, alias := range c.Aliases {
			f(alias.Name)
		}
	}
	add(a, func(s string) {
		if toks, err := tokensOf(s); err == nil && len(toks) > 0 {
			names[tokenText(toks)] = true
		}
	})
	found := false
	add(b, func(s string) {
		if toks, err := tokensOf(s); err == nil && len(toks) > 0 && names[tokenText(toks)] {
			found = true
		}
	})
	return found
}

// joinCharacters makes one entry from entries in reading order. It appears
// first where the earliest does, goes by a recorded name, and keeps every
// other recorded name that has a quote of its own, as far as there is room.
func joinCharacters(entries []candCharacter, wanted string) candCharacter {
	first := entries[0]
	out := candCharacter{Name: first.Name, Aliases: []candAlias{}, FirstQuote: first.FirstQuote,
		FirstChapter: first.FirstChapter, FirstBefore: first.FirstBefore, FirstAfter: first.FirstAfter}
	// One part knowing who this is settles it for the others.
	out.Unresolved = !slices.ContainsFunc(entries, func(c candCharacter) bool { return !c.Unresolved })
	same := func(a, b string) bool {
		x, errX := normalizedMatch(a)
		y, errY := normalizedMatch(b)
		return errX == nil && errY == nil && x == y
	}
	// Only a name recorded for one of the entries may be shown.
	for _, e := range entries {
		for _, n := range append([]string{e.Name}, aliasNames(e)...) {
			if same(n, wanted) {
				out.Name = n
			}
		}
	}
	add := func(a candAlias) {
		if len(out.Aliases) == maxAliases || same(a.Name, out.Name) ||
			slices.ContainsFunc(out.Aliases, func(b candAlias) bool { return same(a.Name, b.Name) }) {
			return
		}
		if ok, _, err := containsWords(a.Quote, a.Name); err != nil || !ok {
			return
		}
		out.Aliases = append(out.Aliases, a)
	}
	// The first quote must name the person, so the earliest entry's names come
	// first. Every entry's own name follows, then the remaining aliases.
	for _, a := range first.Aliases {
		if ok, _, err := containsWords(first.FirstQuote, a.Name); err == nil && ok {
			add(a)
		}
	}
	for _, e := range entries {
		add(candAlias{Name: e.Name, Context: fmt.Sprintf("name used in chapter %d", e.FirstChapter), Quote: e.FirstQuote,
			Chapter: e.FirstChapter, Before: e.FirstBefore, After: e.FirstAfter})
	}
	for _, e := range entries {
		for _, a := range e.Aliases {
			add(a)
		}
	}
	return out
}

func aliasNames(c candCharacter) []string {
	out := make([]string, len(c.Aliases))
	for i, a := range c.Aliases {
		out[i] = a.Name
	}
	return out
}

// sourceFor returns what a stage about chapters lo to hi can be sent: the
// whole permitted text, or, when that is too long, the one part holding them,
// with a note saying so.
func (s *Service) sourceFor(v *reader.View, spec *analysis.Spec) error {
	fits, err := s.stages.Fits(*spec)
	if err != nil || fits {
		return err
	}
	parts, err := v.Parts(s.stages.Split())
	if err != nil {
		return err
	}
	for _, p := range parts {
		if p.From <= spec.RangeLo && spec.RangeHi <= p.To {
			spec.Source = p.Source
			spec.TaskText = fmt.Sprintf("The source holds only chapters %d to %d of a longer text. Number chapters as in the whole "+
				"text, so the first chapter in this source is chapter %d.\n", p.From, p.To, p.From) + spec.TaskText
			return nil
		}
	}
	return savant.ErrOversize
}
