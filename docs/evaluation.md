# Evaluation: evidence quality and the full reader flow (T6.2)

This document reports two different kinds of result, kept strictly
separate:

- **Recorded fixture runs** — deterministic, offline executions
  through the real store, HTTP API, admission, stages and evidence
  validation, with a fixture provider transport (`tests/e2e/`).
  The numbers in the recorded run below were produced by executing
  `go run ./scripts/benchmark` for this document; every figure is
  computed in that invocation from the charges table, stage
  receipts, recorded evidence rows and provider call counts.
- **Live measured runs** — none were performed for this issue.
  Live provider quality, live latency and live cost are
  **unverified** here (see "Live runs" below). No paid call was
  spent, and no credential appears in any log or in this document.

## Methodology

### Harness

`tests/e2e/` contains a shared harness (`harness.go`, `provider.go`,
`story.go`, package `e2e`) used by both the tests and the benchmark
program:

- **Real service, in-process.** `httptest` against the production
  mux (`httpapi.RegisterReader`), a real SQLite store in a temp
  directory, real admission/stages/atlas/recap/detail code paths.
  One test also replaces `http.DefaultTransport` with a failing
  transport to prove no network path is taken.
- **Fixture provider transport.** `FixtureProvider` parses the
  exact request the production code built (permitted source prefix
  plus task), identifies the story by a signature substring present
  in that source, and returns schema-shaped candidates whose
  quotes are verbatim substrings of the supplied source. A quote
  outside the supplied source is never emitted, so a restricted
  request cannot smuggle later text through the fixture; the
  production grounding and evidence validation still decide what
  publishes. Streaming questions are answered extractively for the
  planted questions, otherwise delegated to `savant.QuestionFixture`.
- **Response recording and the marker-sweep surface.** Every HTTP
  response served through the harness mux is recorded as method,
  path, status, body and the *complete* response header map,
  serialized with sorted keys (`Key: value` lines). Requests made
  through `Harness.Do` are recorded automatically. The one
  response served outside `Do` — the manually served SSE stream
  whose listener disconnects mid-answer in the Bell flow test —
  is recorded into the same list via `Harness.RecordResponse`
  after serving finishes (the test asserts it is the most recently
  recorded response at that point), so it is swept exactly like
  the others. The sweep itself (`CheckNoMarkers`) scans each
  recorded response's body **and** its serialized headers (which
  include `Location`, `Set-Cookie`, `Content-Type` and every
  other header set), and separately scans every raw provider
  request body received during the restricted phase against the
  same marker list. Overview/scene *seeds* are service calls, not
  HTTP responses: their results are asserted directly in the
  tests and are not part of the recorded-response sweep, though
  the provider requests they dispatch are swept. The benchmark
  scenarios serve all HTTP through `Do`, so their sweeps cover
  the same recorded surface minus the manual SSE case.
- **Fixture usage and rates.** Every provider call reports the
  same fixed usage (input 100, cached input 20, output 24,
  reasoning 8 tokens). The harness configures rates of 10/2/30
  nanos per token (input/cached/output). Reported costs are sums
  of the `actual` column of the store's charges table for the
  calls the scenario made — at these rates and this usage that is
  1560 nanos per call — i.e. **computed-fixture costs**, not live
  charges. Latency is the wall time of the scenario's local
  fixture execution (in-process transport plus SQLite), labelled
  as such everywhere it appears.

### What "detected" means here

A planted fact is *detected* when a candidate asserting it
survived the production validation for that surface: exact
evidence resolution inside the reader limit, grounded cast names,
scene participation grounding, recap token grounding, stage
schema validation, and so on. It is *missed* when the fact is
present in the text but no published projection contains it (for
example the dense-cast people omitted by the 20-character overview
cap, counted by name below).

This measures the plumbing — scope enforcement, grounding,
evidence classification, cache/replay behaviour and caps — under a
programmed fixture provider. It does **not** measure model recall:
the fixture provider's candidates are built from the story
specifications in `story.go`, so a live model's tendency to miss
or invent facts in the same texts remains unmeasured (see
Limitations).

### Evidence count sources

Counts are never invented; each scenario names its source:

| Scenario | Source |
|---|---|
| `evidence-faults-bell`, `evidence-faults-dense` | Store evidence rows recorded by `VerifyEvidence`, read back with `EvidenceCounts` per reader limit and summed (each planted quote is recorded at exactly one limit). |
| `bell-full-flow` | Atlas stage receipts (`Result.EvidenceCounts` for overview and scenes seeds) plus independent re-resolution, with the production resolver, of every published detail-beat and recap-statement quote. |
| `dense-cast-overview` | Atlas stage receipts (`Result.EvidenceCounts` for overview and scenes seeds). |
| `scarlet-cross-volume-evidence` | Store evidence rows via `VerifyEvidence` (`EvidenceCounts` at through=14 and through=7). |

### Restricted marker lists

The exact marker lists swept in the restricted phases (Bell at
`through=2`, dense cast at `through=3`), matching
`StorySpec.FutureMarkers` in `tests/e2e/story.go`:

- **Bell Book:** `Lúcia Vale`, `Lúcia`, `exactly seven passengers`,
  `seven passengers`, `The crossing carried seven passengers`
  (chapter-3 beat title), `Wren reveals her name` (chapter-4 beat
  title). The two beat titles are derived from the spec's future
  beats (chapter > 2) via `futureBeatTitles`: a title states the
  future fact declaratively, so leaking one leaks the reveal even
  with no quote or name present.
- **Dense cast:** `Odette Marlowe`, `Odette`, `Marlowe`,
  `Grace Mwangi`, `Hugo Santos`, `Isla Fitzgerald`, `Karl Brenner`,
  `Lena Fischer`, `Marco Bianchi`, `Nadia Sokolov`,
  `Oscar Lindberg`, `Paula Herrero`, `Quentin Roche`,
  `Ruth Adler`, `Stefan Weiss`, `Tessa Grant`, `Umar Farouk`,
  `The harbour bell warning is repeated` (chapter-4 beat title),
  `Sable reveals her name` (chapter-6 beat title). The first
  three are the reveal-name variants; the next fourteen are the
  people introduced in chapters 4–6; the last two are derived
  from the spec's future beats (chapter > 3) the same way.

## Scenarios

End-to-end tests (`go test ./tests/e2e/`) cover, in order:

1. **Bell Book full flow** (`TestFullReaderFlowBellBook`): ingest
   at `through=2`; an immediate question ("Where is Teo?") asked
   before any extraction exists, with the SSE listener
   disconnected mid-answer (provider blocked, listener cancelled)
   and reconnected by snapshot/events with exactly one provider
   call for the generation; the citation opens via the source
   endpoint at the restricted revision; the chapter-4 identity
   question at `through=2` returns the insufficient-evidence text;
   restricted overview seed and cache-hit replay; chapter-2 scenes
   (Teo recorded as *mention*, and Teo's meetings list is empty
   while Mina's contains the scene); interactive detail POSTs
   (parent-beat expansion and chapter promotion) with a free
   committed replay; thread follow in telling order; restricted
   recap with free replay and stored GET; a marker sweep over
   every recorded HTTP response of the restricted phase — body
   and complete serialized headers, including the manually
   served and disconnected SSE stream recorded via
   `RecordResponse` — **and** every provider request body,
   asserting zero Bell future markers (exact list above);
   whole-work contrast (the reveal
   is present, answerable and recap-visible at the whole limit);
   then deletion — every read surface answers 404, a repeat
   DELETE answers 204, and no provider call is dispatched
   (exhaustive erasure semantics remain in the T6.1 suites).
2. **Dense cast flow** (`TestDenseCastFlow`): a generated,
   deterministic 29-person, 6-chapter story with two captains
   sharing the title "Captain", a repeated warning, an absent
   character talked about in chapter 2, and a chapter-6 identity
   reveal (`Sable` → `Odette Marlowe`). At `through=3` the cast
   has the 15 people introduced so far, a bare "Captain" mention
   stays unresolved with both captains as candidates, Bram
   Okafor's scene role is *mention* with no meetings, and the
   restricted sweep (recorded bodies + headers, and provider
   request bodies) finds zero dense-cast future markers (exact
   list above: reveal-name variants, chapter 4–6 people, and the
   chapter-4/6 future beat titles). At the whole-work limit the
   overview detects 20 of 29 people and misses 9 by name (the
   production 20-character cap; see the recorded run).
3. **Evidence fault injection** (`TestEvidenceFaultInjectionBell`,
   `TestEvidenceFaultInjectionDense`): exact, ambiguous-duplicate
   (unanchored), anchored-exact, hidden-late-reveal and
   invented-absent quotes through recorded store verification,
   with per-limit `EvidenceCounts` assertions. Zero provider calls.
4. **Annotation grounding** (`TestBellAnnotationsResolveAtRevealChapter`):
   all eight checked-in Bell Book annotations resolve exact at
   their reveal chapter with the annotated byte ranges.
5. **Dense fixture determinism** (`TestDenseFixtureDeterministicAndGrounded`):
   byte-identical rebuilds; every spec quote is a verbatim
   substring of the generated text.
6. **Scarlet cross-volume evidence**
   (`TestScarletCrossVolumeEvidence`): see below.
7. **Sweep-surface regression** (`TestMarkerSweepCoversHeaders`):
   a marker present only in a header or `Location` is caught
   exactly like a body marker, and harness-recorded headers are
   serialized with sorted keys.

The benchmark program (`scripts/benchmark/main.go`) executes
scenario counterparts of 1–3 and 6 (no mid-stream disconnect and
no deletion; those are covered by the e2e tests above, and
deletion is excluded from benchmark cost totals because charge
enumeration requires the pre-delete stage rows), and prints the
report recorded next.

## Recorded fixture run (deterministic provider)

Captured from `go run ./scripts/benchmark` (stdout; the store's
sqlite INFO logging goes to stderr and is omitted). Counts and
costs are reproducible; `measured_at` and `latency_ms` are from
this execution and will differ on a re-run.

```text
Sagabreaker evidence-quality benchmark
measured_at: 2026-12-13T01:55:19Z
kind: recorded fixture run (deterministic provider transport; every figure computed in this invocation)
live_runs: none performed in this run; live results unverified (see docs/evaluation.md)
fixture rates (nanos/token): input=10 cached=2 output=30
fixture usage per provider call: input=100 cached=20 output=24 reasoning=8

[evidence-faults-bell] exact / ambiguous-duplicate / anchored / late-reveal / invented quotes through recorded store verification
  provider_calls=0 cache_hits=0/0 latency_ms=5 (fixture transport)
  evidence: exact=7 ambiguous=1 rejected=2 (store evidence rows via VerifyEvidence, summed over EvidenceCounts per through)
  cost_nanos=0 (fixture rates x fixture usage; pending=0) usage_tokens: input=0 cached=0 output=0 reasoning=0
  planted alias-exact-through1                       classified_exact             expected exact, got exact (chapter hint 1)
  planted teo-mention-exact-through2                 classified_exact             expected exact, got exact (chapter hint 2)
  planted mind-step-exact-through2                   classified_exact             expected exact, got exact (chapter hint 0)
  planted late-identity-hidden-through2              classified_rejected          expected rejected, got rejected (chapter hint 0)
  planted mind-step-ambiguous-through3               classified_ambiguous         expected ambiguous, got ambiguous (chapter hint 0)
  planted mind-step-anchored-ch3-through3            classified_exact             expected exact, got exact (chapter hint 3)
  planted six-record-through3                        classified_exact             expected exact, got exact (chapter hint 2)
  planted seven-contradiction-through3               classified_exact             expected exact, got exact (chapter hint 0)
  planted late-identity-visible-through4             classified_exact             expected exact, got exact (chapter hint 4)
  planted invented-absent-through4                   classified_rejected          expected rejected, got rejected (chapter hint 0)
  planted summary: detected_or_classified=10 missed=0

[evidence-faults-dense] exact / ambiguous-duplicate / anchored / late-reveal / invented quotes on the dense-cast text
  provider_calls=0 cache_hits=0/0 latency_ms=3 (fixture transport)
  evidence: exact=3 ambiguous=1 rejected=2 (store evidence rows via VerifyEvidence, summed over EvidenceCounts per through)
  cost_nanos=0 (fixture rates x fixture usage; pending=0) usage_tokens: input=0 cached=0 output=0 reasoning=0
  planted repeated-exact-through1                    classified_exact             expected exact, got exact (chapter hint 0)
  planted reveal-hidden-through3                     classified_rejected          expected rejected, got rejected (chapter hint 0)
  planted repeated-ambiguous-through4                classified_ambiguous         expected ambiguous, got ambiguous (chapter hint 0)
  planted repeated-anchored-ch4-through4             classified_exact             expected exact, got exact (chapter hint 4)
  planted reveal-visible-through6                    classified_exact             expected exact, got exact (chapter hint 6)
  planted invented-absent-through6                   classified_rejected          expected rejected, got rejected (chapter hint 0)
  planted summary: detected_or_classified=6 missed=0

[bell-full-flow] ingest (through 2) -> immediate questions -> restricted overview/scenes/detail/recap -> whole-work contrast
  provider_calls=8 cache_hits=3/3 latency_ms=122 (fixture transport)
  evidence: exact=20 ambiguous=0 rejected=0 (atlas stage receipts (overview+scenes EvidenceCounts) plus independent re-resolution of published detail beats and recap statements)
  cost_nanos=12480 (fixture rates x fixture usage; pending=0) usage_tokens: input=800 cached=160 output=192 reasoning=64
  planted late-identity-lucia-ch4                    detected                     correctly absent at through=2; detected as Lúcia Vale in whole-work cast
  planted alias-wren-ch1                             detected                     restricted cast contains Wren
  planted teo-mentioned-absent-ch2                   detected                     chapter-2 scene records Teo with role=mention (meetings verified in e2e tests)
  planted six-passenger-record-ch2                   detected                     restricted overview beat quote resolves in chapter 2
  planted seven-passenger-contradiction-ch3          detected                     whole-work overview beat quote resolves in chapter 3
  planted summary: detected_or_classified=5 missed=0
  note: restricted recorded HTTP responses (bodies + all headers serialized sorted) and provider requests contained zero future markers (checked in this run)

[dense-cast-overview] 29-person generated cast: restricted (through 3) and whole-work overviews, shared title, mention scene, 20-cap misses
  provider_calls=3 cache_hits=1/1 latency_ms=51 (fixture transport)
  evidence: exact=48 ambiguous=0 rejected=0 (atlas stage receipts (overview+scenes EvidenceCounts))
  cost_nanos=4680 (fixture rates x fixture usage; pending=0) usage_tokens: input=300 cached=60 output=72 reasoning=24
  planted shared-title-captain                       detected                     both captains are distinct restricted cast members
  planted shared-title-mention-ambiguous             detected                     mention unresolved with exactly 2 candidates
  planted bram-mentioned-absent-ch2                  detected                     scene records Bram with role=mention
  planted cast-mira                                  detected                     in whole-work overview cast
  planted cast-jonah                                 detected                     in whole-work overview cast
  planted cast-bram                                  detected                     in whole-work overview cast
  planted cast-ingrid                                detected                     in whole-work overview cast
  planted cast-felix                                 detected                     in whole-work overview cast
  planted cast-rosa                                  detected                     in whole-work overview cast
  planted cast-sable                                 detected                     in whole-work overview cast
  planted cast-clara                                 detected                     in whole-work overview cast
  planted cast-henrik                                detected                     in whole-work overview cast
  planted cast-priya                                 detected                     in whole-work overview cast
  planted cast-dmitri                                detected                     in whole-work overview cast
  planted cast-esme                                  detected                     in whole-work overview cast
  planted cast-yusuf                                 detected                     in whole-work overview cast
  planted cast-noor                                  detected                     in whole-work overview cast
  planted cast-victor                                detected                     in whole-work overview cast
  planted cast-grace                                 detected                     in whole-work overview cast
  planted cast-hugo                                  detected                     in whole-work overview cast
  planted cast-isla                                  detected                     in whole-work overview cast
  planted cast-karl                                  detected                     in whole-work overview cast
  planted cast-lena                                  detected                     in whole-work overview cast
  planted cast-marco                                 missed                       absent from whole-work overview (20-character cap); introduced chapter 5
  planted cast-nadia                                 missed                       absent from whole-work overview (20-character cap); introduced chapter 5
  planted cast-oscar                                 missed                       absent from whole-work overview (20-character cap); introduced chapter 5
  planted cast-paula                                 missed                       absent from whole-work overview (20-character cap); introduced chapter 5
  planted cast-quentin                               missed                       absent from whole-work overview (20-character cap); introduced chapter 5
  planted cast-ruth                                  missed                       absent from whole-work overview (20-character cap); introduced chapter 6
  planted cast-stefan                                missed                       absent from whole-work overview (20-character cap); introduced chapter 6
  planted cast-tessa                                 missed                       absent from whole-work overview (20-character cap); introduced chapter 6
  planted cast-umar                                  missed                       absent from whole-work overview (20-character cap); introduced chapter 6
  planted late-identity-odette-ch6                   detected                     correctly absent at through=3 (Sable); detected as Odette Marlowe in whole-work cast
  planted summary: detected_or_classified=24 missed=9
  note: restricted recorded HTTP responses (bodies + all headers serialized sorted) and provider requests contained zero future markers (checked in this run)
  note: named people in text: 29; detected in whole overview: 20; missed over cap: 9 (Marco Bianchi, Nadia Sokolov, Oscar Lindberg, Paula Herrero, Quentin Roche, Ruth Adler, Stefan Weiss, Tessa Grant, Umar Farouk)

[scarlet-cross-volume-evidence] RACHE quotes in Part I chapter 3 and Part II chapter 6 (overall 13) through recorded store verification
  provider_calls=0 cache_hits=0/0 latency_ms=26 (fixture transport)
  evidence: exact=2 ambiguous=0 rejected=1 (store evidence rows via VerifyEvidence (EvidenceCounts at through=14 and through=7))
  cost_nanos=0 (fixture rates x fixture usage; pending=0) usage_tokens: input=0 cached=0 output=0 reasoning=0
  planted cross-volume-part1-rache-scrawled-on-wall  detected                     chapter 3 volume 1 original bytes [52862,52917)
  planted cross-volume-part2-hope-remembered-a-german-with-rache detected                     chapter 13 volume 2 original bytes [227400,227477)
  planted summary: detected_or_classified=2 missed=0
  note: evidence-only scenario on the checked-in Scarlet fixture; no provider call is made or needed

totals: provider_calls=11 cache_hits=4/4 cost_nanos=17160 evidence exact=80 ambiguous=2 rejected=5 planted_missed=9
costs are computed-fixture (configured rates x fixture-reported usage at 1560 nanos/call), not live charges.
```

> **Footnote — the `totals:` evidence line.** `exact=80` (and
> likewise the ambiguous/rejected totals on that line) is a
> cross-scenario arithmetic sum of differently-sourced counts,
> not a count of distinct quotes. The fault-injection and
> Scarlet scenarios contribute *distinct-quote* counts: each
> planted quote is recorded once, at one reader limit, via
> `VerifyEvidence`. The Bell and dense scenarios contribute
> *cross-surface verification-event* counts: stage receipts tally
> every evidence resolution attempted inside a candidate, and the
> Bell scenario additionally re-resolves every published detail
> beat and recap statement, so the same underlying quote can be
> counted on several surfaces, stages or ranges. The per-scenario
> `evidence_source` labels above and the provenance table in
> Methodology govern; read the totals line only as their sum.

## Cross-volume discovery (verified offline)

One real cross-volume discovery is verified by the evidence-only
Scarlet scenario, with the production resolver against the
ingested fixture text (`testdata/stories/a-study-in-scarlet.txt`,
UTF-8 byte offsets in that file):

- **Part I, chapter 3 (volume 1), original bytes [52862, 52917):**
  "scrawled in blood-red letters a single word— RACHE." — Holmes
  finds the word written in blood on the wall of the Lauriston
  Gardens room.
- **Part II, chapter VI — overall chapter 13 (volume 2), original
  bytes [227400, 227477):** "I remembered a German being found in
  New York with RACHE written up above him" — in Jefferson Hope's
  first-person account in Part II, the origin of the copied
  signature.

The discovery: the unexplained `RACHE` signature that opens the
Part I investigation is the same signature Hope's Part II account
says he remembered from the New York killing — a link that only
exists across the volume boundary (Part II begins at byte 123297;
chapter 13 begins at byte 207957 in the manifest's segmentation).
At a Part I limit (`through=7`) the Part II quote is rejected as
out of scope, which the same scenario also verifies. No model was
involved in finding or verifying this link; it is an
evidence-resolution result over the checked-in text.

## Live runs: none performed (unverified)

No live provider call was made for this issue. Accordingly:

- Live evidence quality (exact/ambiguous/rejected rates for real
  model output), live token usage and cost, live latency, and
  provider-side prefix-cache behaviour on these texts are
  **unverified**.
- Extraction quality on the large Scarlet text (243,514 bytes,
  14 chapters, 2 volumes) is unverified; only evidence resolution
  was exercised against it.
- Running a live check is opt-in and can incur charges; use the
  procedure in [provider.md](provider.md) with an authorized
  administrator key and budget, and record live figures in a
  separate, clearly-labelled section rather than editing the
  fixture numbers above.

## Limitations

- **Fixture candidates are programmed.** "Detected" means a
  planted fact survived real grounding, evidence validation,
  scope checks and caps. It does not estimate how often a live
  model would propose that fact, nor how often it would propose
  wrong facts that still pass quote grounding (a verified quote
  certifies provenance, not interpretation — the existing caveat
  in `internal/evidence`).
- **Usage is fixed per call** regardless of input or output size,
  so costs demonstrate the charging arithmetic (rates × settled
  usage from the charges table), not provider billing for real
  workloads.
- **Latency is local and single-sample** per scenario: in-process
  fixture transport plus SQLite on the machine that ran it. It
  says nothing about network or model latency.
- **The dense-cast misses are cap misses under this provider.**
  The fixture overview emits priority people first, then story
  order, up to the production 20-character cap; the 9 missed
  people are exactly those introduced in chapters 5–6. A live
  model choosing a different central 20 would miss a different
  set — the cap itself, not this selection, is the measured
  constraint.
- **Restricted-marker sweeps cover the exercised surfaces**
  exactly as implemented: every recorded HTTP response of the
  restricted phases (body plus complete serialized headers,
  including the manually served disconnected SSE stream recorded
  via `RecordResponse`) and every provider request body received
  in those phases, swept against the exact marker lists above.
  Service-call stage seeds are asserted directly rather than
  swept as responses, and the sweeps do not re-prove every read
  surface in the codebase; those are covered by the per-package
  suites.
- The whole-work contrast in the Bell flow uses a second session
  at the whole-work limit after the restricted checks, rather
  than narrowing an existing session backwards in place; limit
  narrowing itself is covered by the reader/atlas/privacy suites.

## Reproduction

```sh
# End-to-end and evidence suites (offline, no credentials):
go test ./tests/e2e/ -count=1

# Benchmark (human report on stdout; sqlite logs on stderr):
go run ./scripts/benchmark

# Benchmark with machine-readable JSON:
go run ./scripts/benchmark -json report.json

# Full repository suite:
go test ./...
```

The benchmark exits non-zero only on harness/consistency errors
(for example a fault quote classified differently than expected,
or a restricted marker leak). Planted-fact misses — currently
the 9 over-cap dense-cast people — are reported, not fatal.

## Files

| Path | Contents |
|---|---|
| `tests/e2e/harness.go` | Offline service harness (store, mux, admission, stages, HTTP helpers, header-recording marker sweep, charge enumeration). |
| `tests/e2e/provider.go` | Deterministic fixture provider transport and candidate builders. |
| `tests/e2e/story.go` | Bell Book spec, generated dense-cast spec, Scarlet cross-volume quotes, marker lists. |
| `tests/e2e/flow_test.go` | Full Bell Book flow; dense-cast flow. |
| `tests/e2e/evidence_test.go` | Fault injection, annotation grounding, determinism, Scarlet cross-volume, header-sweep regression. |
| `scripts/benchmark/main.go` | Benchmark program (`go run ./scripts/benchmark [-json path]`). |
| `docs/evaluation.md` | This document. |
