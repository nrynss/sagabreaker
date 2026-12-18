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
- **Live measured runs** — none were performed for *this* (fixture)
  issue; no paid call was spent for the fixture numbers above. A
  separate live run was performed later for T8.6 and is recorded in
  "Live Savant runs (T8.6)" below, kept strictly apart from the
  fixture figures. No credential appears in any log or in this
  document.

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

## Live Savant runs (T8.6)

Executed 2026-12-13 against the production deployment on foleyflow.
First run: deployed image built from release `39c430e` (the T8.5
image; no code changed for T8.6 — `main` has since merged the T8.5
deploy record only). Second run (remediation, same day): after two
fixes described below, a new image
(`sha256:0a48aa5ebf4e65af463ec4e286538ebca4b80d821c8455b6b959d3eb42a1a5e0`,
tags `sagabreaker:t86-fix`/`sagabreaker:local`) was deployed and
the corpus precompute rerun exactly once. Every call below used
model `subq-savant-1.4` at the production `free` rate card
(input/cached/output rates all 0), so every settled charge is
**0 nanos actual**; token counts, not cost, are the measurement.
Questions were asked through the production HTTP API
(passcode-gated creation, `X-Passcode` read server-side on the host
only, cookie jar in memory only); no secret value appears here.
Charge accounting is from the store's `inference_charges` ledger:
first run baseline 0 rows → 5 rows (two questions plus three
stage-internal overview attempts; the ≤4-call target was exceeded
by the stage's own retries, and no further attempt was made in
that run). Remediation run: 5 → 6 rows (Δ=1, inside its ≤3-call
budget) and the overview **committed**.

The two fixes between the runs: (A) `evidence.Resolve` now falls
back from a miss in the hinted chapter to the whole permitted
range (hint narrows first; fallback requires a unique
anchor-matching occurrence within `chapters[:through]` and returns
the resolved chapter — never searches beyond the reader limit);
(B) output caps raised — analysis default 8192 → 32768 tokens
(the corpus estimator imports `analysis.DefaultMaxOutputTokens`,
so estimate and dispatch cannot drift) and recap 4096 → 16384.
Live reasoning had consumed ~7.4k of the 8k cap on a 1.3k-token
input, truncating two attempts; `prepare()` still bounds
input+output against the 4M-token context window.

| # | Surface | Latency (measured) | Input | Cached | Output | Reasoning | Actual | Outcome |
|---|---|---|---|---|---|---|---|---|
| 1 | Question, restricted `through=2`: "Who is Wren really?" | 2.0 s* | 573 | 0 | 22 | 15 | 0 nanos | complete; insufficient-evidence answer ("I couldn’t find enough evidence in the visible text to answer that."); 0 citations |
| 2 | Question, whole work: "Who is Wren really? …" | 18.0 s* | 829 | 0 | 794 | 737 | 0 nanos | complete; 1 citation, status `exact`, chapter 4, original bytes [1692, 1766), quote "My name is Lúcia Vale. I was the one who helped you onto the Heron." |
| 3 | Overview attempt 1 (corpus precompute, whole work) | (179 s for the 3-attempt run) | 1290 | 0 | 8192 | 7395 | 0 nanos | settled; output hit the 8192 cap, candidate truncated |
| 4 | Overview attempt 2 | (same run) | 1290 | 0 | 8192 | 8192 | 0 nanos | settled; output hit the 8192 cap, candidate truncated |
| 5 | Overview attempt 3 | (same run) | 1290 | 0 | 6174 | 4052 | 0 nanos | settled; complete candidate, rejected by validation (below) |
| 6 | Overview rerun, attempt 1 (remediation image, cap 32768) | 71 s (whole corpus run, one attempt) | 1290 | 1152 | 9301 | 7017 | 0 nanos | **committed**, revision 1, 3 characters; provider prefix-cache hit (1152 cached) on the identical input |

\* Question latency is POST→complete-snapshot wall time at 2 s poll
granularity. Totals over the first run's 5 calls: input 5272,
cached 0, output 23374, reasoning 20391 tokens. Including the
remediation rerun (6 calls): input 6562, cached 1152, output
32675, reasoning 27408; actual cost 0 nanos throughout (free
rates). Priced at the illustrative fixture rates (10/2/30) the
Bell overview upper bound was 330080 nanos in the first run
(8432 input-bound tokens, 8192 output cap) and is 1067370 nanos
after the cap raise (8433 input-bound tokens — the wider cap
field itself encodes one more byte — 32768 output cap): dry-run
bounds, not live charges.

Evidence (live, by source):

- **Questions:** exact=1, ambiguous=0, rejected=0 across the two
  answers (one citation total; the restricted answer cited
  nothing). The whole-work citation was then opened through the
  source endpoint (`chapter=4&start=1692&end=1766`) and returned a
  `highlight` identical to the citation quote.
- **Overview, first run:** no projection published; the publisher
  analysis had 0 evidence rows and its stage was `failed` (not
  `uncertain`; all charges settled at 0, none pending). Verbatim
  stage error: `savant: output failed schema validation:
  character "c1" first appearance: atlas: invalid overview
  candidate: quote is rejected inside the limit`. Offline recheck
  of the stored attempt-3 candidate against the Bell text: all 7
  character quotes and 12/12 beat quotes occur verbatim in the
  whole text, but character `c1` (Mina) carried chapter hint 4 for
  a chapter-1 first-appearance quote (its before/after anchors
  were the correct chapter-1 anchors). Production resolution was
  chapter-hint-scoped, so the quote was rejected inside the
  hinted chapter — a model hint error caught by validation
  working as designed, on a candidate whose first two attempts
  had also been truncated at the output cap.
- **Overview, remediation rerun:** stage `committed`, revision 1.
  Evidence rows recorded for the publisher analysis at
  `through=4`: **exact=16, ambiguous=0, rejected=0** (16 stored
  evidence rows; cast/beats/threads published after validation
  carry 22 exact-quote passages in total — 3 character
  first-appearances, 1 alias, 13 beat quotes and 5 thread
  quotes — evidence rows are deduplicated by passage, and all
  16 rows are stored at `through_chapter=4`). Published cast: Mina (first chapter 1),
  Wren (1), Teo (2). The rerun candidate completed within the
  raised 32768 cap in a single attempt (output 9301, reasoning
  7017 — well over the old 8192 cap, confirming the truncation
  diagnosis).

Spoiler checks (live):

- Restricted question answer and citations: zero reveal markers
  (`Lúcia`, `Vale`, `seven passengers`, `exactly seven`).
- Fresh restricted (`through=2`) session: atlas GET returned a
  200 partial projection and recap GET returned 404 (no recap
  generated at that scope; generation was not exercised, to spend
  no further calls) — both bodies contain zero markers.
- Positive control: the whole-work question at the same prompt
  shape did reveal Lúcia Vale with the exact chapter-4 citation
  above. After the remediation rerun the contrast also holds at
  the atlas surface: the committed whole-work atlas contains the
  Lúcia Vale reveal beat and the seven-passengers beats, while
  the fresh restricted (`through=2`) atlas body again contains
  zero markers (it is a partial projection — no restricted
  overview was generated, to spend no further calls).

Cache and repeat-browse behaviour:

- Provider prefix cache: `cached=0` on the first run's five calls
  (identical overview input, no hits), then **1152 cached input
  tokens** on the remediation rerun's identical input — a
  provider prefix-cache hit observed live.
- Repeat browses cost nothing. First run (ledger 5): fresh
  readers provisioned (`start=false`), read partial atlases
  twice, restricted atlas/recap, and opened the question
  citation — Δ=0. Remediation run (ledger 6): a fresh whole-work
  reader provisioned with `start=true`, which replayed the
  committed **public** overview stage from cache (no provider
  call) and then served the full cast (3 characters, 13 beats,
  5 threads; 22 evidence passages in the body); a repeat GET
  returned an identical body; one citation was opened through
  the source endpoint and matched exactly (chapter 1, original
  bytes [26, 103)); restricted atlas/recap reads stayed
  marker-free — ledger 6 before and after (Δ=0). The
  publisher-owned analysis id read through a reader cookie
  correctly answered 404 (owner isolation). The served atlas is
  still `partial` overall (scenes/detail stages were never run),
  but the whole-work overview itself is committed and navigable.

Budget-limit exercise (no spend):

- Priced dry run at 10/2/30 nanos/token: Bell estimate
  `input_upper_bound_tokens=8432 estimate_nanos=330080`.
- With `-budget-nanos 1` at those rates the corpus run refused
  *before opening the store* — `the-bell-book: upper bound 330080
  > budget 1; nothing written` — leaving works=0/charges=0 at
  that point and making no provider call.
- Caveat (unchanged): at production `free` rates every estimate
  is 0, so neither the operator `-budget-nanos 1000000000` cap
  used for the live run nor the public USD 1/day cap can bind;
  admission pacing is the only local brake. Watch provider-side
  usage before any sustained live exposure.

Limitations and status:

- **Done-when met after remediation:** the Bell Book (work
  `1d0def1932c393e7720fde6ee2d46986`) now has a persisted,
  navigable live atlas overview (cast/beats/threads, revision
  1, served to a fresh reader with Δcharges=0 on repeat browse).
  The first run's failure is retained above as history, not
  edited away. Remaining gaps: the atlas projection is partial
  (no scenes/detail/recap stages generated for this edition),
  and no restricted-limit overview was generated live.
- One edition (Bell, 1873 bytes), one run, free tier, single
  latency sample per surface. Provider cache behaviour, live
  recall (missed/invented facts that pass grounding), and
  extraction quality on Scarlet (243,514 bytes, 14 chapters,
  2 volumes; not precomputed — quota unknown) remain unverified.
- Running further live checks is opt-in and can incur charges
  once rates are non-free; use the procedure in
  [provider.md](provider.md) with an authorized key and budget,
  and record figures here rather than editing the fixture
  numbers above.

## The King James Bible, live (T9.13)

Asked on the live site on 2026-12-14, with the whole Bible in one call: "Who
interpreted the dream of the great image for Nebuchadnezzar, and what did the
stone do to the image?"

- 1,209,002 input tokens, none cached: about 30% of the 4M window and 3.6 bytes
  per token. The answer took 31 s.
- The first run showed only "Daniel". The other two parts were refused: one
  changed a word ("it smote"), and one crossed a line break, which #111 fixed. The same
  question then returned three parts in 51 s, each with a quote found in Daniel.

## Reading in parts, live (T9.15)

*A Study in Scarlet* fits easily in one call, so on 2026-12-14 it was read both
ways: at once, and forced into three parts plus a final call. One run each.

| Question | One call | Three parts and a final call |
|---|---|---|
| What word was written in blood, and what does it mean? | 27 s | 36 s, same two passages |
| Why did Hope hunt the two men, and how did he die? | 95 s | 103 s, with a fuller motive |
| Who drove the cab to the empty house? | 50 s | 49 s, same answer |

All three answers were complete both ways, and every quote opened at the right
place. Each part took 18,784 to 22,200 input tokens and the final call 577 to
702, against about 61,370 for one call.

**The atlas did not work in parts.** One call finished in 372 s with 13
characters, 25 beats and 7 threads, and every quote opened correctly. In parts
it failed twice:

| Run | Finished | Stopped at the time limit |
|---|---|---|
| One part at a time, 15-minute limit | 2 of 3 | 1 (chapters 1 to 5) |
| All parts together, 8-minute limit | 1 of 3 (chapters 1 to 5) | 2 |

The stopped calls were still streaming. The cause is not known, and the calls
stopped at 8 minutes might have finished later. The finished part in the second
run used 18,456 output tokens, 15,787 of them reasoning. The call that joins the
parts was never reached, so it has only offline tests. Atlases in parts were
therefore switched off at the time: a text too long for one call got no atlas.
T9.18 later reads the detail stages of such a text in parts (see
[below](#the-mahabharatas-later-stages-in-parts-t918)).

## The full Mahabharata, live (T9.16)

Asked on 2026-12-14 with all 14.1 MB in one call: "How did Bhishma receive the
boon of choosing the time of his own death, and when did he finally give up his
life?"

- **3,627,709 input tokens**, none cached: 91% of the 4M window and 3.89 bytes per
  token. The request body was 14.6 MB. A bare API call took 101 s and answered
  correctly.
- The same question through the app took 144 s. It returned three passages, each
  checked against the book: the boon in chapter 100 (byte 633,744), and the
  sun's northward course and his death in chapters 1,959 and 1,960 (bytes
  13,324,324 and 13,329,279). They are 12.7 MB apart.
- One run each, on a development machine.

On the live site the same question took 142 s and 3,628,008 input tokens, and
returned two exact quotes (chapters 1,019 and 1,476).

### The Mahabharata's atlas, live

Two attempts on the live site failed on 2026-12-14:

1. Savant refused the first with HTTP 429, uncharged. A question holding the same
   3.6M tokens was running, and the account allows 5M in flight. #122 makes such
   calls wait for each other.
2. The second finished in about 6 minutes (3,628,465 input and 25,717 output
   tokens, 16,378 of them reasoning), but our checks refused it.

The refused reply, with its quotes searched for in the book's text:

| Part | Quotes | In the book |
|---|---|---|
| Characters | 20 | 0 |
| Other names | 36 | 16, of which 14 occur more than once |
| Beats | 30 | 14 |
| Threads | 10 | 3 |

An atlas needs at least one character with a real quote. This cast was also weak:
Krishna and Varuna were listed twice, and Bhishma, Karna and Duryodhana were
missing. Answering one question over the whole epic works; listing its cast
with exact quotes in the same size of call did not, in one finished try.

Texts over 2M estimated tokens now get a smaller request
(`internal/atlas/long.go`, `prompts/overview_long.md`). It asks for no chapter
numbers, no words around a quote and no first appearances. The first sentence
naming each character is found by searching the book. Two local calls on the same
day, with quotes checked the same way as before:

| | Trial | Final request, through the app |
|---|---|---|
| Time | 507 s | about 485 s |
| Input / output tokens | 3,628,011 / 28,270 | 3,628,118 / 29,155 |
| Characters kept | (5 of 18 had a real quote) | 20 of 20 |
| Events kept | 18 of 23 | 36 of 38 |
| Threads kept | 8 of 10 | 9 of 10 |
| Other names kept | 0 of 3 | 0 |

The trial still asked Savant for a quote per character, and most were made up. In
the final run the events reach from chapter 1 to chapter 2,105. Two new readers
then opened the stored atlas with no further call.

The live site then built its own with the same request, in about 6 minutes on
2026-12-14 (3,628,118 input and 18,842 output tokens). It is smaller, because each
run answers differently: 10 of 10 characters, 28 of 32 events and 8 of 9 threads
were kept. Its events run from chapter 61 to chapter 2,105. This cast leaves out
Bhishma.

The Bhishma question was asked twice more on the live site that evening. The
answers took 103 and 126 seconds, each with three exact quotes: from chapters 1,019
(two) and 1,476, then from chapters 100, 1,019 and 1,476.

Known limits: a first mention is where the name first occurs, which for this epic
is often a summary in chapter 1. An event is placed at the chapter of its quote, so
two deaths told in the opening summary stand at chapter 2. A quote in the book
does not prove that the event's title describes it well.

## The Mahabharata's later stages in parts (T9.18)

Scenes, detailed beats and continuity used to run only on whole-book readings
under about 2M estimated tokens, so the Mahabharata (3,627,709 tokens) had only
its overview. They now read a long book in the same parts questions use, one
part at a time behind the 5M in-flight input gate, verify every quote against
its own part, and combine the checked results.

Planned offline at the default 2M part size, then run live on 17–18 December
2026 (production database, read-only):

| | Planned | Live |
|---|---|---|
| Parts | 2: chapters 1–1223 and 1224–2108 | the same |
| Calls for scenes, detailed beats and continuity | 6 | 9: scenes 2, continuity 2, detailed beats 5 (part 2 failed twice and committed on the second retry variation; see below) |
| Input tokens for those stages | about 10.9M | 15,952,911 (scenes 3,631,510; continuity 3,630,805; detailed beats 8,690,596) |
| Every Mahabharata atlas call since 14 December, overviews and drawings included | not planned | 26 calls, 70,402,081 input tokens; the 17 December rebuild took 7,261 s (about 2 h) end to end, one call at a time |

The live atlas for a whole-book reading: 20 characters with 10 other names
across 7 of them, 29 main beats, 21 detailed beats, 52 scenes (30 in part 1, 22
in part 2), 2 relationship changes, 10 continuity findings, 18 scene drawings
(one per parva) and 9 portraits.

Each part is its own stage (`scenes_part`, `beats_part`, `continuity_part`)
with a key built from its own source, range and the same-limit cast, so a text
that fits keeps its old stage name and key. Finished parts are stored: a retry
after a failed part dispatches only the missing part, and a fresh reader
replays every committed part with no call.

Merging is spoiler-safe at every limit, whole work included: entries join only
when they share a personal name (or already resolved to the same cast ID),
checked pairwise across the merged group, and a shared title such as "Captain"
or "the King" never joins two people. A chain of names (Wren, then
Wren-and-Vale, then Vale) cannot merge its ends.

**18 December prebuild: the second beats part failed twice (provider fault),
then committed on a varied retry.** Part 1 (chapters 1–1223) is committed and stays in place; the
reader already shows it. Part 2 (chapters 1224–2108) was sent twice, and both
replies had the right structure but no usable quote, so every item was dropped
and the stage failed with `detail candidate adds no beats, events or thread
updates`:

| Response ID | Items | Shape |
|---|---:|---|
| `resp_01a286145d137c2a9e653075d971e537` | 41 beats and events | every `quote`, `before` and `after` is `","` |
| `resp_01a2863157f37886be0bab6512e96106` | 21 | every quote moved into `before`/`after` with a leading `:` |

This is a provider output fault, not a book or range fault: part 1 used the same
text and registry shape. The `:`-prefixed form is now repaired only when the
anchor's text verifies exactly in the book, and a bare separator is still
dropped.

**Retried with variations (#151, 18 December).** A failed part is now retried
by the whole-book chain with the quote rule restated and fewer items, never with
the identical request, and a result committed under any variation is replayed
for every later reader:

| Attempt | Variation | Input | Output | Reasoning | Result |
|---|---|---:|---:|---:|---|
| 3 | quote rule restated, at most 20 items | 1,685,410 | 15,702 | 15,552 | failed (`resp_01a289b5b13f7325b0f5600df5295f8b`) |
| 4 | quote rule restated, at most 10 items | 1,685,408 | 9,028 | 7,591 | **committed**: 10 beats and 5 events kept (`resp_01a289b9d21d7c748abf16eabe2f852b`) |

Five stored quotes from chapters 2092–2099 were checked against the text and
all five matched. A second fresh whole-book reader, and later ones, replayed
both halves with no Savant call (the call count stayed at 417).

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
