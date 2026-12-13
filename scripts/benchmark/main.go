// Benchmark for T6.2: executes deterministic offline scenarios
// through the real store, HTTP API and stages with a fixture
// provider transport, and reports evidence counts, planted-fact
// detection, fixture costs, fixture-transport latency and cache
// hits. Every figure is computed from the run that produced the
// report; nothing is hardcoded from a previous run. This program
// performs no live provider calls and needs no credentials.
//
// Usage: go run ./scripts/benchmark [-json report.json]
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	"github.com/nrynss/sagabreaker/internal/analysis"
	"github.com/nrynss/sagabreaker/internal/atlas"
	"github.com/nrynss/sagabreaker/internal/evidence"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/store"
	"github.com/nrynss/sagabreaker/tests/e2e"
)

type PlantedFact struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	Status      string `json:"status"` // detected|missed|correctly_absent_restricted|classified_exact|classified_ambiguous|classified_rejected|partially_detected
	Detail      string `json:"detail,omitempty"`
}

type ScenarioReport struct {
	Name           string          `json:"name"`
	Description    string          `json:"description"`
	ProviderCalls  int             `json:"provider_calls"`
	CacheHits      int             `json:"cache_hits"`
	CacheChecks    int             `json:"cache_checks"`
	Evidence       evidence.Counts `json:"evidence_counts"`
	EvidenceSource string          `json:"evidence_source"`
	LatencyMS      int64           `json:"latency_ms_fixture_transport"`
	CostNanos      int64           `json:"cost_nanos_fixture"`
	UsageTokens    UsageOut        `json:"usage_tokens_fixture"`
	PendingCharges int             `json:"pending_charges"`
	Planted        []PlantedFact   `json:"planted_facts"`
	Notes          []string        `json:"notes,omitempty"`
}

type UsageOut struct {
	Input     int64 `json:"input"`
	Cached    int64 `json:"cached_input"`
	Output    int64 `json:"output"`
	Reasoning int64 `json:"reasoning"`
}

type Report struct {
	MeasuredAt string `json:"measured_at"`
	Kind       string `json:"kind"`
	LiveRuns   string `json:"live_runs"`
	RatesNanos struct {
		Input  int64 `json:"input_per_token"`
		Cached int64 `json:"cached_input_per_token"`
		Output int64 `json:"output_per_token"`
	} `json:"fixture_rates_nanos_per_token"`
	FixtureUsage UsageOut         `json:"fixture_usage_per_provider_call"`
	Scenarios    []ScenarioReport `json:"scenarios"`
	Totals       struct {
		ProviderCalls int             `json:"provider_calls"`
		CacheHits     int             `json:"cache_hits"`
		CacheChecks   int             `json:"cache_checks"`
		CostNanos     int64           `json:"cost_nanos_fixture"`
		Evidence      evidence.Counts `json:"evidence_counts"`
		PlantedMissed int             `json:"planted_missed"`
	} `json:"totals"`
}

type scenarioCtx struct {
	H         *e2e.Harness
	Provider  *e2e.FixtureProvider
	Analyses  []string
	Questions []string

	CacheHits      int
	CacheChecks    int
	Evidence       evidence.Counts
	EvidenceSource string
	Planted        []PlantedFact
	Notes          []string
}

func (c *scenarioCtx) addFact(id, desc, status, detail string) {
	c.Planted = append(c.Planted, PlantedFact{ID: id, Description: desc, Status: status, Detail: detail})
}

func (c *scenarioCtx) addCounts(ec evidence.Counts) {
	c.Evidence.Exact += ec.Exact
	c.Evidence.Ambiguous += ec.Ambiguous
	c.Evidence.Rejected += ec.Rejected
}

func runScenario(name, desc string, provider *e2e.FixtureProvider, fn func(*scenarioCtx) error) (ScenarioReport, error) {
	root, err := os.MkdirTemp("", "sagabreaker-benchmark-*")
	if err != nil {
		return ScenarioReport{}, err
	}
	defer os.RemoveAll(root)
	h, err := e2e.NewHarness(root, provider)
	if err != nil {
		return ScenarioReport{}, err
	}
	sc := &scenarioCtx{H: h, Provider: provider, EvidenceSource: "none"}
	start := time.Now()
	callsBefore := provider.Calls()
	fnErr := fn(sc)
	latency := time.Since(start)
	rep := ScenarioReport{
		Name: name, Description: desc,
		ProviderCalls: provider.Calls() - callsBefore,
		CacheHits:     sc.CacheHits, CacheChecks: sc.CacheChecks,
		Evidence: sc.Evidence, EvidenceSource: sc.EvidenceSource,
		LatencyMS: latency.Milliseconds(),
		Planted:   sc.Planted, Notes: sc.Notes,
	}
	if rep.Planted == nil {
		rep.Planted = []PlantedFact{}
	}
	charges, cerr := h.AllCharges(sc.Analyses, sc.Questions)
	if cerr != nil {
		h.Close()
		return rep, fmt.Errorf("scenario %s: charges: %w", name, cerr)
	}
	cost, in, cached, out, reasoning, pending := e2e.SumCharges(charges)
	rep.CostNanos = cost
	rep.UsageTokens = UsageOut{Input: in, Cached: cached, Output: out, Reasoning: reasoning}
	rep.PendingCharges = pending
	h.Close()
	if fnErr != nil {
		return rep, fmt.Errorf("scenario %s: %w", name, fnErr)
	}
	return rep, nil
}

func decodeBody[T any](w *httptest.ResponseRecorder) (T, error) {
	var v T
	err := json.Unmarshal(w.Body.Bytes(), &v)
	return v, err
}

func expect(w *httptest.ResponseRecorder, want int, what string) error {
	if w.Code != want {
		return fmt.Errorf("%s: status %d, want %d: %s", what, w.Code, want, w.Body.String())
	}
	return nil
}

func waitQuestion(h *e2e.Harness, id string) (store.Question, error) {
	return h.WaitQuestion(id, "complete")
}

func addCounts(a, b evidence.Counts) evidence.Counts {
	return evidence.Counts{Exact: a.Exact + b.Exact, Ambiguous: a.Ambiguous + b.Ambiguous, Rejected: a.Rejected + b.Rejected}
}

// reResolve independently re-resolves published quotes against the
// ingested document at the given limit and tallies the outcomes.
// Used for surfaces (HTTP detail/recap) whose responses do not
// carry stage evidence receipts.
func reResolve(h *e2e.Harness, workID string, through int, quotes []evidence.Candidate) (evidence.Counts, error) {
	var counts evidence.Counts
	doc, err := h.DB.Document(h.Context(), h.Owner, workID)
	if err != nil {
		return counts, err
	}
	// doc.Chapters are the full chapter list; Resolve honours the
	// explicit through limit, including preamble handling being
	// the caller's (published passages already resolved there).
	for _, q := range quotes {
		res, err := evidence.Resolve(doc, through, q)
		if err != nil {
			return counts, err
		}
		switch res.Status {
		case evidence.Exact:
			counts.Exact++
		case evidence.Ambiguous:
			counts.Ambiguous++
		default:
			counts.Rejected++
		}
	}
	return counts, nil
}

type faultCase struct {
	label   string
	quote   string
	chapter int
	through int
	want    evidence.Status
}

func faultScenario(text string, cases []faultCase, throughs []int) func(*scenarioCtx) error {
	return func(sc *scenarioCtx) error {
		h := sc.H
		book, err := h.Upload(text, 0)
		if err != nil {
			return err
		}
		analysisID, err := h.CreateAnalysis(book.ID)
		if err != nil {
			return err
		}
		sc.Analyses = append(sc.Analyses, analysisID)
		for _, c := range cases {
			res, err := h.DB.VerifyEvidence(h.Context(), h.Owner, analysisID, c.through, evidence.Candidate{Quote: c.quote, Chapter: c.chapter})
			if err != nil {
				return fmt.Errorf("%s: %w", c.label, err)
			}
			if res.Status != c.want {
				return fmt.Errorf("%s: status %s, want %s", c.label, res.Status, c.want)
			}
			status := "classified_" + string(c.want)
			sc.addFact(c.label, "planted fault quote through chapter "+fmt.Sprint(c.through), status,
				fmt.Sprintf("expected %s, got %s (chapter hint %d)", c.want, res.Status, c.chapter))
		}
		// Evidence totals come from the store's recorded rows.
		var total evidence.Counts
		for _, through := range throughs {
			counts, err := h.DB.EvidenceCounts(h.Context(), h.Owner, analysisID, through)
			if err != nil {
				return err
			}
			total = addCounts(total, counts)
		}
		sc.Evidence = total
		sc.EvidenceSource = "store evidence rows via VerifyEvidence, summed over EvidenceCounts per through"
		return nil
	}
}

func bellFlowScenario() func(*scenarioCtx) error {
	return func(sc *scenarioCtx) error {
		h := sc.H
		text, err := e2e.LoadBellText()
		if err != nil {
			return err
		}
		spec := e2e.BellBookSpec(text)
		book, err := h.Upload(text, 2)
		if err != nil {
			return err
		}
		// Immediate questions before any extraction.
		q1, _, err := h.Ask(book.ID, book.Session, book.Revision, "Where is Teo?", "bench-bell-q1")
		if err != nil {
			return err
		}
		sc.Questions = append(sc.Questions, q1)
		done1, err := waitQuestion(h, q1)
		if err != nil {
			return err
		}
		if !strings.Contains(done1.Answer, "Reykjavík") {
			return fmt.Errorf("bell q1 answer %q", done1.Answer)
		}
		q2, _, err := h.Ask(book.ID, book.Session, book.Revision, "Who is Wren really?", "bench-bell-q2")
		if err != nil {
			return err
		}
		sc.Questions = append(sc.Questions, q2)
		done2, err := waitQuestion(h, q2)
		if err != nil {
			return err
		}
		if done2.Answer != reader.Insufficient {
			return fmt.Errorf("restricted identity answer %q, want insufficient", done2.Answer)
		}
		sc.addFact("late-identity-lucia-ch4", "Wren is Lúcia Vale (chapter 4 reveal)", "correctly_absent_restricted",
			"restricted question returned insufficient-evidence text at through=2")

		analysisID, err := h.CreateAnalysis(book.ID)
		if err != nil {
			return err
		}
		sc.Analyses = append(sc.Analyses, analysisID)
		restricted, err := h.SeedOverview(analysisID, book.Session)
		if err != nil {
			return err
		}
		sc.addCounts(restricted.EvidenceCounts)
		findChar := func(chars []atlas.Character, name string) (atlas.Character, bool) {
			for _, c := range chars {
				if c.Name == name {
					return c, true
				}
			}
			return atlas.Character{}, false
		}
		_, okW := findChar(restricted.Overview.Characters, "Wren")
		_, okM := findChar(restricted.Overview.Characters, "Mina")
		_, okT := findChar(restricted.Overview.Characters, "Teo")
		if okW && okM && okT {
			sc.addFact("alias-wren-ch1", "visitor introduces herself as Wren (chapter 1)", "detected", "restricted cast contains Wren")
		} else {
			sc.addFact("alias-wren-ch1", "visitor introduces herself as Wren (chapter 1)", "missed", fmt.Sprintf("restricted cast lacks one of Mina/Wren/Teo: %+v", restricted.Overview.Characters))
		}
		sc.CacheChecks++
		if again, err := h.SeedOverview(analysisID, book.Session); err != nil {
			return err
		} else if again.CacheHit {
			sc.CacheHits++
		}
		scenesRes, err := h.SeedScenes(analysisID, book.Session, 2, 2)
		if err != nil {
			return err
		}
		sc.addCounts(scenesRes.EvidenceCounts)
		roles := map[string]string{}
		for _, part := range scenesRes.Scenes[0].Participants {
			roles[part.CharacterName] = part.Role
		}
		if roles["Teo"] == "mention" {
			sc.addFact("teo-mentioned-absent-ch2", "Teo is mentioned while away (chapter 2)", "detected",
				"chapter-2 scene records Teo with role=mention (meetings verified in e2e tests)")
		} else {
			sc.addFact("teo-mentioned-absent-ch2", "Teo is mentioned while absent (chapter 2)", "missed", fmt.Sprintf("scene roles %v", roles))
		}
		if len(restricted.Overview.Beats) > 0 && strings.Contains(restricted.Overview.Beats[0].Quote, "exactly six passengers") {
			sc.addFact("six-passenger-record-ch2", "the book records six passengers (chapter 2)", "detected", "restricted overview beat quote resolves in chapter 2")
		} else {
			sc.addFact("six-passenger-record-ch2", "the book records six passengers (chapter 2)", "missed", "no six-passenger beat in restricted overview")
		}

		base := fmt.Sprintf("/works/%s/sessions/%s/atlas", book.ID, book.Session)
		atlasQ := "?analysis_id=" + analysisID
		postDetail := func(key, body string) (analysis.DetailJob, error) {
			w := h.Do("POST", base+"/detail", body, "application/json", key)
			if err := expect(w, 202, "detail POST"); err != nil {
				return analysis.DetailJob{}, err
			}
			return decodeBody[analysis.DetailJob](w)
		}
		waitDetail := func(id string) (analysis.DetailJob, error) {
			deadline := time.Now().Add(15 * time.Second)
			for {
				w := h.Do("GET", base+"/detail/"+id, "", "", "")
				if err := expect(w, 200, "detail GET"); err != nil {
					return analysis.DetailJob{}, err
				}
				job, err := decodeBody[analysis.DetailJob](w)
				if err != nil {
					return job, err
				}
				if analysis.DetailTerminal(job.Status) {
					return job, nil
				}
				if time.Now().After(deadline) {
					return job, fmt.Errorf("detail job stuck at %s", job.Status)
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		overviewBeat := restricted.Overview.Beats[0]
		pjob, err := postDetail("bench-detail-parent", fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d,"parent_beat_id":%q}`, analysisID, book.Revision, overviewBeat.ID))
		if err != nil {
			return err
		}
		if done, err := waitDetail(pjob.ID); err != nil {
			return err
		} else if done.Status != analysis.DetailCommitted {
			return fmt.Errorf("parent detail = %+v", done)
		}
		cjob, err := postDetail("bench-detail-chapter", fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d,"chapter":2}`, analysisID, book.Revision))
		if err != nil {
			return err
		}
		if done, err := waitDetail(cjob.ID); err != nil {
			return err
		} else if done.Status != analysis.DetailCommitted {
			return fmt.Errorf("chapter detail = %+v", done)
		}
		// Detail evidence: independently re-resolve published quotes.
		dw := h.Do("GET", base+"/detail-beats"+atlasQ, "", "", "")
		if err := expect(dw, 200, "detail-beats"); err != nil {
			return err
		}
		var detailList struct {
			Beats []atlas.StoryBeat `json:"beats"`
		}
		if err := json.Unmarshal(dw.Body.Bytes(), &detailList); err != nil {
			return err
		}
		var detailQuotes []evidence.Candidate
		for _, b := range detailList.Beats {
			if b.Passage != nil {
				detailQuotes = append(detailQuotes, evidence.Candidate{Quote: b.Quote, Chapter: b.Passage.Chapter})
			}
		}
		if dc, err := reResolve(h, book.ID, 2, detailQuotes); err != nil {
			return err
		} else {
			sc.addCounts(dc)
		}
		sc.CacheChecks++
		callsBefore := sc.Provider.Calls()
		rjob, err := postDetail("bench-detail-replay", fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d,"chapter":2}`, analysisID, book.Revision))
		if err != nil {
			return err
		}
		if done, err := waitDetail(rjob.ID); err != nil {
			return err
		} else if done.Status == analysis.DetailCommitted && sc.Provider.Calls() == callsBefore {
			sc.CacheHits++
		}

		// Restricted recap + replay.
		recapBase := fmt.Sprintf("/works/%s/sessions/%s/recap", book.ID, book.Session)
		recapBody := fmt.Sprintf(`{"analysis_id":%q,"scope_revision":%d}`, analysisID, book.Revision)
		rw := h.Do("POST", recapBase, recapBody, "application/json", "bench-recap")
		if err := expect(rw, 200, "recap POST"); err != nil {
			return err
		}
		recap, err := decodeBody[reader.Recap](rw)
		if err != nil {
			return err
		}
		var recapQuotes []evidence.Candidate
		for _, st := range append(append(append([]reader.RecapStatement{}, recap.RecentEvents...), recap.LastAppearances...), recap.OpenThreads...) {
			if st.Passage != nil {
				recapQuotes = append(recapQuotes, evidence.Candidate{Quote: st.Quote, Chapter: st.Passage.Chapter})
			}
		}
		if rc, err := reResolve(h, book.ID, 2, recapQuotes); err != nil {
			return err
		} else {
			sc.addCounts(rc)
		}
		sc.CacheChecks++
		callsBefore = sc.Provider.Calls()
		rw2 := h.Do("POST", recapBase, recapBody, "application/json", "bench-recap")
		if err := expect(rw2, 200, "recap replay"); err != nil {
			return err
		}
		if sc.Provider.Calls() == callsBefore {
			sc.CacheHits++
		}

		// Restricted marker sweep over everything so far.
		if err := e2e.CheckNoMarkers(h.RecordedSince(0), spec.FutureMarkers); err != nil {
			return err
		}
		for _, body := range sc.Provider.Bodies() {
			for _, m := range spec.FutureMarkers {
				if strings.Contains(string(body), m) {
					return fmt.Errorf("restricted-phase provider request contained future marker %q", m)
				}
			}
		}
		sc.Notes = append(sc.Notes, "restricted recorded HTTP responses (bodies + all headers serialized sorted) and provider requests contained zero future markers (checked in this run)")

		// Whole-work contrast.
		wholeBook, err := h.Open(book.ID, 0)
		if err != nil {
			return err
		}
		wholeOv, err := h.SeedOverview(analysisID, wholeBook.Session)
		if err != nil {
			return err
		}
		sc.addCounts(wholeOv.EvidenceCounts)
		if _, ok := findChar(wholeOv.Overview.Characters, "Lúcia Vale"); ok {
			// Upgrade the late-identity fact now that whole scope sees it.
			for i := range sc.Planted {
				if sc.Planted[i].ID == "late-identity-lucia-ch4" {
					sc.Planted[i].Status = "detected"
					sc.Planted[i].Detail = "correctly absent at through=2; detected as Lúcia Vale in whole-work cast"
				}
			}
		}
		hasSeven := false
		for _, b := range wholeOv.Overview.Beats {
			if strings.Contains(b.Quote, "exactly seven passengers") {
				hasSeven = true
			}
		}
		if hasSeven {
			sc.addFact("seven-passenger-contradiction-ch3", "narrated count contradicts the book (chapter 3)", "detected", "whole-work overview beat quote resolves in chapter 3")
		} else {
			sc.addFact("seven-passenger-contradiction-ch3", "narrated count contradicts the book (chapter 3)", "missed", "no seven-passenger beat in whole overview")
		}
		sc.EvidenceSource = "atlas stage receipts (overview+scenes EvidenceCounts) plus independent re-resolution of published detail beats and recap statements"
		return nil
	}
}

func denseScenario() func(*scenarioCtx) error {
	return func(sc *scenarioCtx) error {
		h := sc.H
		spec := e2e.DenseStorySpec()
		book, err := h.Upload(spec.Text, 3)
		if err != nil {
			return err
		}
		analysisID, err := h.CreateAnalysis(book.ID)
		if err != nil {
			return err
		}
		sc.Analyses = append(sc.Analyses, analysisID)
		restricted, err := h.SeedOverview(analysisID, book.Session)
		if err != nil {
			return err
		}
		sc.addCounts(restricted.EvidenceCounts)
		findChar := func(chars []atlas.Character, name string) (atlas.Character, bool) {
			for _, c := range chars {
				if c.Name == name {
					return c, true
				}
			}
			return atlas.Character{}, false
		}
		_, okMira := findChar(restricted.Overview.Characters, "Mira Castellan")
		_, okJonah := findChar(restricted.Overview.Characters, "Jonah Pell")
		if okMira && okJonah {
			sc.addFact("shared-title-captain", "two people share the title Captain", "detected", "both captains are distinct restricted cast members")
		} else {
			sc.addFact("shared-title-captain", "two people share the title Captain", "missed", "a captain is missing from the restricted cast")
		}

		base := fmt.Sprintf("/works/%s/sessions/%s/atlas", book.ID, book.Session)
		body := fmt.Sprintf(`{"analysis_id":%q,"text":"Captain smiled at Rosa Delgado."}`, analysisID)
		mw := h.Do("POST", base+"/resolve-mentions", body, "application/json", "")
		if err := expect(mw, 200, "resolve-mentions"); err != nil {
			return err
		}
		var mout struct {
			Mentions []analysis.ResolvedMention `json:"mentions"`
		}
		if err := json.Unmarshal(mw.Body.Bytes(), &mout); err != nil {
			return err
		}
		if len(mout.Mentions) == 2 && !mout.Mentions[0].Resolved && mout.Mentions[0].Ambiguous && len(mout.Mentions[0].Candidates) == 2 {
			sc.addFact("shared-title-mention-ambiguous", "bare Captain mention resolves to neither captain", "detected", "mention unresolved with exactly 2 candidates")
		} else {
			sc.addFact("shared-title-mention-ambiguous", "bare Captain mention resolves to neither captain", "missed", fmt.Sprintf("mentions=%+v", mout.Mentions))
		}

		scenesRes, err := h.SeedScenes(analysisID, book.Session, 2, 2)
		if err != nil {
			return err
		}
		sc.addCounts(scenesRes.EvidenceCounts)
		roles := map[string]string{}
		if len(scenesRes.Scenes) > 0 {
			for _, part := range scenesRes.Scenes[0].Participants {
				roles[part.CharacterName] = part.Role
			}
		}
		if roles["Bram Okafor"] == "mention" {
			sc.addFact("bram-mentioned-absent-ch2", "Bram Okafor is talked about but absent in chapter 2", "detected", "scene records Bram with role=mention")
		} else {
			sc.addFact("bram-mentioned-absent-ch2", "Bram Okafor is talked about but absent in chapter 2", "missed", fmt.Sprintf("scene roles %v", roles))
		}

		if err := e2e.CheckNoMarkers(h.RecordedSince(0), spec.FutureMarkers); err != nil {
			return err
		}
		for _, reqBody := range sc.Provider.Bodies() {
			for _, m := range spec.FutureMarkers {
				if strings.Contains(string(reqBody), m) {
					return fmt.Errorf("restricted-phase provider request contained future marker %q", m)
				}
			}
		}
		sc.Notes = append(sc.Notes, "restricted recorded HTTP responses (bodies + all headers serialized sorted) and provider requests contained zero future markers (checked in this run)")

		sc.CacheChecks++
		if again, err := h.SeedOverview(analysisID, book.Session); err != nil {
			return err
		} else if again.CacheHit {
			sc.CacheHits++
		}

		wholeBook, err := h.Open(book.ID, 0)
		if err != nil {
			return err
		}
		wholeOv, err := h.SeedOverview(analysisID, wholeBook.Session)
		if err != nil {
			return err
		}
		sc.addCounts(wholeOv.EvidenceCounts)
		detected := map[string]bool{}
		for _, c := range wholeOv.Overview.Characters {
			detected[c.Name] = true
		}
		var missedNames []string
		for _, p := range spec.Persons {
			if detected[p.WholeName] {
				sc.addFact("cast-"+p.Key, p.WholeName+" appears in the text", "detected", "in whole-work overview cast")
			} else {
				missedNames = append(missedNames, p.WholeName)
				sc.addFact("cast-"+p.Key, p.WholeName+" appears in the text", "missed",
					fmt.Sprintf("absent from whole-work overview (20-character cap); introduced chapter %d", p.Appearance))
			}
		}
		if detected["Odette Marlowe"] {
			sc.addFact("late-identity-odette-ch6", "Sable is Odette Marlowe (chapter 6 reveal)", "detected",
				"correctly absent at through=3 (Sable); detected as Odette Marlowe in whole-work cast")
		} else {
			sc.addFact("late-identity-odette-ch6", "Sable is Odette Marlowe (chapter 6 reveal)", "missed", "Odette Marlowe not in whole-work cast")
		}
		sc.Notes = append(sc.Notes, fmt.Sprintf("named people in text: %d; detected in whole overview: %d; missed over cap: %d (%s)",
			len(spec.Persons), len(wholeOv.Overview.Characters), len(missedNames), strings.Join(missedNames, ", ")))
		sc.EvidenceSource = "atlas stage receipts (overview+scenes EvidenceCounts)"
		return nil
	}
}

func scarletScenario() func(*scenarioCtx) error {
	return func(sc *scenarioCtx) error {
		h := sc.H
		text, err := e2e.LoadScarletText()
		if err != nil {
			return err
		}
		book, err := h.Upload(text, 0)
		if err != nil {
			return err
		}
		analysisID, err := h.CreateAnalysis(book.ID)
		if err != nil {
			return err
		}
		sc.Analyses = append(sc.Analyses, analysisID)
		doc, err := h.DB.Document(h.Context(), h.Owner, book.ID)
		if err != nil {
			return err
		}
		for _, q := range e2e.ScarletCrossVolumeQuotes() {
			res, err := h.DB.VerifyEvidence(h.Context(), h.Owner, analysisID, q.Through, evidence.Candidate{Quote: q.Quote, Chapter: q.ChapterHint})
			if err != nil {
				return err
			}
			if res.Status != evidence.Exact || res.Passage == nil {
				return fmt.Errorf("%s: status %s, want exact", q.Label, res.Status)
			}
			p := res.Passage
			var vol int
			for _, ch := range doc.Chapters {
				if ch.Ordinal == p.Chapter {
					vol = ch.Volume
				}
			}
			sc.addFact("cross-volume-"+q.Label, "RACHE link across Part I and Part II", "detected",
				fmt.Sprintf("chapter %d volume %d original bytes [%d,%d)", p.Chapter, vol, p.Original.Start, p.Original.End))
		}
		part2 := e2e.ScarletCrossVolumeQuotes()[1]
		res, err := h.DB.VerifyEvidence(h.Context(), h.Owner, analysisID, 7, evidence.Candidate{Quote: part2.Quote})
		if err != nil {
			return err
		}
		if res.Status != evidence.Rejected {
			return fmt.Errorf("Part II quote at through=7: %s, want rejected", res.Status)
		}
		c14, err := h.DB.EvidenceCounts(h.Context(), h.Owner, analysisID, 14)
		if err != nil {
			return err
		}
		c7, err := h.DB.EvidenceCounts(h.Context(), h.Owner, analysisID, 7)
		if err != nil {
			return err
		}
		sc.Evidence = addCounts(c14, c7)
		sc.EvidenceSource = "store evidence rows via VerifyEvidence (EvidenceCounts at through=14 and through=7)"
		sc.Notes = append(sc.Notes, "evidence-only scenario on the checked-in Scarlet fixture; no provider call is made or needed")
		return nil
	}
}

func printHuman(r Report) {
	fmt.Printf("Sagabreaker evidence-quality benchmark\n")
	fmt.Printf("measured_at: %s\n", r.MeasuredAt)
	fmt.Printf("kind: %s\n", r.Kind)
	fmt.Printf("live_runs: %s\n", r.LiveRuns)
	fmt.Printf("fixture rates (nanos/token): input=%d cached=%d output=%d\n", r.RatesNanos.Input, r.RatesNanos.Cached, r.RatesNanos.Output)
	fmt.Printf("fixture usage per provider call: input=%d cached=%d output=%d reasoning=%d\n",
		r.FixtureUsage.Input, r.FixtureUsage.Cached, r.FixtureUsage.Output, r.FixtureUsage.Reasoning)
	for _, s := range r.Scenarios {
		fmt.Printf("\n[%s] %s\n", s.Name, s.Description)
		fmt.Printf("  provider_calls=%d cache_hits=%d/%d latency_ms=%d (fixture transport)\n", s.ProviderCalls, s.CacheHits, s.CacheChecks, s.LatencyMS)
		fmt.Printf("  evidence: exact=%d ambiguous=%d rejected=%d (%s)\n", s.Evidence.Exact, s.Evidence.Ambiguous, s.Evidence.Rejected, s.EvidenceSource)
		fmt.Printf("  cost_nanos=%d (fixture rates x fixture usage; pending=%d) usage_tokens: input=%d cached=%d output=%d reasoning=%d\n",
			s.CostNanos, s.PendingCharges, s.UsageTokens.Input, s.UsageTokens.Cached, s.UsageTokens.Output, s.UsageTokens.Reasoning)
		detected, missed := 0, 0
		for _, f := range s.Planted {
			switch f.Status {
			case "missed":
				missed++
			default:
				detected++
			}
			fmt.Printf("  planted %-42s %-28s %s\n", f.ID, f.Status, f.Detail)
		}
		fmt.Printf("  planted summary: detected_or_classified=%d missed=%d\n", detected, missed)
		for _, n := range s.Notes {
			fmt.Printf("  note: %s\n", n)
		}
	}
	fmt.Printf("\ntotals: provider_calls=%d cache_hits=%d/%d cost_nanos=%d evidence exact=%d ambiguous=%d rejected=%d planted_missed=%d\n",
		r.Totals.ProviderCalls, r.Totals.CacheHits, r.Totals.CacheChecks, r.Totals.CostNanos,
		r.Totals.Evidence.Exact, r.Totals.Evidence.Ambiguous, r.Totals.Evidence.Rejected, r.Totals.PlantedMissed)
	fmt.Printf("costs are computed-fixture (configured rates x fixture-reported usage at %d nanos/call), not live charges.\n",
		int64(e2e.FixtureUsage.Input-e2e.FixtureUsage.CachedInput)*e2e.RateInput+int64(e2e.FixtureUsage.CachedInput)*e2e.RateCached+int64(e2e.FixtureUsage.Output)*e2e.RateOutput)
}

func main() {
	jsonPath := flag.String("json", "", "also write the report as JSON to this path")
	flag.Parse()

	bellText, err := e2e.LoadBellText()
	if err != nil {
		fmt.Fprintln(os.Stderr, "benchmark:", err)
		os.Exit(1)
	}
	bellSpec := e2e.BellBookSpec(bellText)

	sixQuote := "On the final crossing of the Heron, exactly six passengers came home."
	sevenQuote := "On the final crossing of the Heron, exactly seven passengers came home."
	identityQuote := "Wren nodded. “My name is Lúcia Vale. I was the one who helped you onto the Heron.”"

	scenarios := []struct {
		name, desc string
		provider   *e2e.FixtureProvider
		fn         func(*scenarioCtx) error
	}{
		{
			name: "evidence-faults-bell", desc: "exact / ambiguous-duplicate / anchored / late-reveal / invented quotes through recorded store verification",
			provider: e2e.NewFixtureProvider(bellSpec),
			fn: faultScenario(bellText, []faultCase{
				{"alias-exact-through1", "“Call me Wren,”", 1, 1, evidence.Exact},
				{"teo-mention-exact-through2", "“Teo is still in Reykjavík,”", 2, 2, evidence.Exact},
				{"mind-step-exact-through2", "“Mind the step.”", 0, 2, evidence.Exact},
				{"late-identity-hidden-through2", identityQuote, 0, 2, evidence.Rejected},
				{"mind-step-ambiguous-through3", "“Mind the step.”", 0, 3, evidence.Ambiguous},
				{"mind-step-anchored-ch3-through3", "“Mind the step.”", 3, 3, evidence.Exact},
				{"six-record-through3", sixQuote, 2, 3, evidence.Exact},
				{"seven-contradiction-through3", sevenQuote, 0, 3, evidence.Exact},
				{"late-identity-visible-through4", identityQuote, 4, 4, evidence.Exact},
				{"invented-absent-through4", "The purple ferry never left the harbour at midnight.", 0, 4, evidence.Rejected},
			}, []int{1, 2, 3, 4}),
		},
		{
			name: "evidence-faults-dense", desc: "exact / ambiguous-duplicate / anchored / late-reveal / invented quotes on the dense-cast text",
			provider: e2e.NewFixtureProvider(e2e.DenseStorySpec()),
			fn: faultScenario(e2e.DenseStorySpec().Text, []faultCase{
				{"repeated-exact-through1", "“Mind the harbour bell.”", 0, 1, evidence.Exact},
				{"reveal-hidden-through3", "My name is Odette Marlowe. I was the one who carried the harbour map through the fire.", 0, 3, evidence.Rejected},
				{"repeated-ambiguous-through4", "“Mind the harbour bell.”", 0, 4, evidence.Ambiguous},
				{"repeated-anchored-ch4-through4", "“Mind the harbour bell.”", 4, 4, evidence.Exact},
				{"reveal-visible-through6", "My name is Odette Marlowe. I was the one who carried the harbour map through the fire.", 6, 6, evidence.Exact},
				{"invented-absent-through6", "The silver dragon landed on the harbour office roof.", 0, 6, evidence.Rejected},
			}, []int{1, 3, 4, 6}),
		},
		{
			name: "bell-full-flow", desc: "ingest (through 2) -> immediate questions -> restricted overview/scenes/detail/recap -> whole-work contrast",
			provider: e2e.NewFixtureProvider(bellSpec),
			fn:       bellFlowScenario(),
		},
		{
			name: "dense-cast-overview", desc: "29-person generated cast: restricted (through 3) and whole-work overviews, shared title, mention scene, 20-cap misses",
			provider: e2e.NewFixtureProvider(e2e.DenseStorySpec()),
			fn:       denseScenario(),
		},
		{
			name: "scarlet-cross-volume-evidence", desc: "RACHE quotes in Part I chapter 3 and Part II chapter 6 (overall 13) through recorded store verification",
			provider: e2e.NewFixtureProvider(),
			fn:       scarletScenario(),
		},
	}

	var report Report
	report.MeasuredAt = time.Now().UTC().Format(time.RFC3339)
	report.Kind = "recorded fixture run (deterministic provider transport; every figure computed in this invocation)"
	report.LiveRuns = "none performed in this run; live results unverified (see docs/evaluation.md)"
	report.RatesNanos.Input = e2e.RateInput
	report.RatesNanos.Cached = e2e.RateCached
	report.RatesNanos.Output = e2e.RateOutput
	report.FixtureUsage = UsageOut{Input: int64(e2e.FixtureUsage.Input), Cached: int64(e2e.FixtureUsage.CachedInput), Output: int64(e2e.FixtureUsage.Output), Reasoning: int64(e2e.FixtureUsage.Reasoning)}

	for _, s := range scenarios {
		rep, err := runScenario(s.name, s.desc, s.provider, s.fn)
		if err != nil {
			fmt.Fprintln(os.Stderr, "benchmark:", err)
			os.Exit(1)
		}
		report.Scenarios = append(report.Scenarios, rep)
		report.Totals.ProviderCalls += rep.ProviderCalls
		report.Totals.CacheHits += rep.CacheHits
		report.Totals.CacheChecks += rep.CacheChecks
		report.Totals.CostNanos += rep.CostNanos
		report.Totals.Evidence = addCounts(report.Totals.Evidence, rep.Evidence)
		for _, f := range rep.Planted {
			if f.Status == "missed" {
				report.Totals.PlantedMissed++
			}
		}
	}

	printHuman(report)
	if *jsonPath != "" {
		raw, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintln(os.Stderr, "benchmark:", err)
			os.Exit(1)
		}
		if err := os.WriteFile(*jsonPath, append(raw, '\n'), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "benchmark:", err)
			os.Exit(1)
		}
		fmt.Printf("\njson report written to %s\n", *jsonPath)
	}
}
