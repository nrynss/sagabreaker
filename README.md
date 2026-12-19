# Sagabreaker

**A reader’s atlas for long stories.** Open a novel or series, ask a question immediately, then follow a character or unresolved thread from the whole work down to the passage that matters.

Built for SubQ's Contextmaxxing Competition with **SubQ Savant** (`subq-savant-1.4`, a 4M-token context window), and largely built **by** Savant too. **[Read the full report](docs/report.md)**: what is live, how much of the window it used, and what Savant wrote.

## Live production reader

The deployed reader is live at **https://sagabreaker.nryn.dev** (production, live since T8.8). The running image is `sha256:62af906d62d813826e7a626a4cc530e910ca4a1619daa411d466825c1002815a`, built from `main` at `09fe22a` and deployed on 2026-12-18. The library holds 19 public books, each with its whole-book atlas (cast, beats, scenes, detailed beats, continuity) and Savant's drawings; the gaps that remain are listed in the [report](docs/report.md#what-is-not-finished). Backup and rollback steps are in [operations](docs/operations.md#savant-page-storyline-and-diagram-fixes-t933t934-2026-12-15). Verify with `curl https://sagabreaker.nryn.dev/healthz` → `{"provider":"configured","status":"ok"}`.

Honest access note: a fresh visitor on desktop or phone can browse the public library, open a book, choose a spoiler limit, read, ask and open verified quotes **with no passcode prompt**: public works and their questions are passcode-free. The operator passcode is a break-glass for private books and other live actions. The [demo film](docs/demo.md) was recorded on the redesigned live site.

## Contextmaxxing in numbers

Read from the production database and opencode's session store on 18 December 2026 ([full report](docs/report.md)):

| | |
|---|---:|
| Input tokens Savant read for the live site | **151.4M** in 417 calls |
| Largest single call | **3,630,042 tokens, 90.75% of the 4M window** (the whole Mahabharata) |
| Calls over 3M / over 1M tokens | 19 / 47 |
| Passages Savant quoted, each found word for word in the book | 4,212 |
| SVG drawings by Savant | 586 (386 chapter scenes, 200 portraits) |
| Input tokens Savant read while **building** Sagabreaker in opencode | **1.19B** in 39 sessions (16 writing features, 19 reviewing them) |
| Cost | 0, on SubQ's free trial rate card |

[Task Board](https://github.com/users/nrynss/projects/3/views/1) · [Issues Table](https://github.com/users/nrynss/projects/3/views/2) · [Implementation plan](docs/implementation.md) · [Task index](docs/tasks.md)

## Architecture

How the reader, the Go service and SubQ Savant fit together, in six drawn diagrams: **[sagabreaker.nryn.dev/architecture](https://sagabreaker.nryn.dev/architecture)**.

![The whole system: your browser, the Go service, SQLite and stored originals, with SubQ Savant at the centre](docs/assets/architecture-system.svg)

## The reader today

- **Landing:** hero, Savant explanation and a 19-edition public library shelf with realistic token estimates (the King James Bible shows its 66 books).
- **First open:** *What brings you to this book?* chooses the spoiler limit before any atlas, answer or source renders. *Starting it* restricts Savant to chapter 1; *Read it, or don't mind spoilers* opens the whole work; *Coming back to it* picks a chapter and a recap.
- **Centre pane:** chapter text is the main surface; the story atlas is one **Read / Atlas** switch away. **Ask the book** sits beside it, and a verified citation opens the exact passage highlighted in the centre pane, with no chapter-text popup.
- **Ask:** change the single limit at any time with **Savant reads**; raising it never happens silently. While a large book is being read, the reader shows the time so far and an estimate. **Find phrase** is a local, free search that counts every match and lists the first 50 with their chapters.
- **Peek:** a limited reader can ask to **Show everything**; a warning explains the spoiler and the decline path changes nothing. Nothing broadens on its own.
- **Reading settings:** the **T** control offers text size, line spacing, margins and page theme, and the reader's place is remembered.
- **Story atlas:** cast, story beats, a scene storyline with one lane per character, relationship changes with a Mermaid export, and possible continuity issues, all within the reader's spoiler limit.
- **Drawn by Savant:** an SVG drawing of the important scene in each chapter (one per parva for the Mahabharata) and portraits of the main characters, each captioned with a quote we found in the book. They are cleaned of anything but drawing elements, shown as images, and hidden under a spoiler limit.
- **More pages:** [Savant in numbers](https://sagabreaker.nryn.dev/savant) shows what the live site has asked Savant so far, and [What comes next](https://sagabreaker.nryn.dev/future) lists what Sagabreaker does not do yet.
- **Accessibility:** the reader targets WCAG 2.2 AA; the audit and fixes are tracked in [issue #92](https://github.com/nrynss/sagabreaker/issues/92).

## Try the fixture demo (no key, no network)

The fastest honest demo is the deterministic fixture mode: no API key is required, no network transport to the provider is constructed, and every source is a checked-in fixture. Full clean-build instructions are in [Operations](docs/operations.md); the short version is:

Prerequisites: Go `1.27.1` or newer (the version in [go.mod](go.mod); 1.27.x was used for the verification in [submission](docs/submission.md)), and Node 24 or newer for a local web build ([web/README.md](web/README.md); Docker and CI pin Node 22; see [Dockerfile](Dockerfile) and [ci.yml](.github/workflows/ci.yml)). Docker is an alternative that avoids host Node/Go setup beyond Docker itself.

```sh
# 1. Build the web UI, copy it where the Go embed expects it, build one binary.
#    Without the cp step go build/test still work, but / serves the committed
#    placeholder page instead of the reader (see docs/operations.md).
(cd web && npm ci && npm run build)
cp -r web/dist/. internal/app/dist/
CGO_ENABLED=0 go build -o sagabreaker ./cmd/sagabreaker

# 2. Run offline in fixture mode (listens on 127.0.0.1:8080, data in ./data).
SAGABREAKER_FIXTURE=true ./sagabreaker
# then open http://127.0.0.1:8080
```

In the reader, choose **Open book** and upload or paste [The Bell Book](testdata/stories/the-bell-book.txt). The first open asks *What brings you to this book?* Choose **Coming back to it → chapter 2** for the spoiler-safe path (or *Starting it* for chapter 1). The chapter text fills the centre reading pane and **Ask the book** sits beside it; change the limit later with **Savant reads** in Ask, open a verified citation to jump to the passage, and use the **T** button for text size and page theme. Then:

- Ask `Where is Teo?`: the fixture answers from the visible prefix and the verified quote opens the original passage in chapter 2.
- Ask `Who is Wren really?` at the same limit: the answer is the insufficient-evidence text, because chapter 4 is outside the permitted prefix.
- Reopen the same book choosing **Read it, or don't mind spoilers** (whole book) and ask again: only then does the answer reveal the chapter-4 identity. Do not present the bundled web-only fixture as spoiler-safe, because its question panel searches the whole work with no spoiler limit ([web/README.md](web/README.md)).

For a deployed shape instead of a bare binary, the Docker/Compose path, corpus precompute flow, backup/restore and health routes are documented in [Operations](docs/operations.md):

```sh
docker build -t sagabreaker:local .
# or, with the reference Compose service:
cp deploy/.env.example deploy/.env   # edit privately; never commit .env
docker compose -f deploy/docker-compose.yml up -d --build
curl http://127.0.0.1:8080/healthz   # {"status":"ok","provider":"fixture|disabled|configured"}
```

Corpus import/precompute is an operator command; its dry run writes nothing and calls nobody:

```sh
go run ./scripts/corpus   # validates corpus/manifest.json + SHA-256, prints estimates
```

Development mode is `go run ./cmd/sagabreaker` in the repository root plus `npm run dev` in `web/` (Vite proxies `/works` and `/questions`; see [web/README.md](web/README.md) and [question stream checks](tests/stream/README.md)).

## How it works: two paths from ingestion

**Local ingest first.** Plain text is decoded, hashed, split into volumes/chapters, Unicode-normalized with a reversible byte-range map, and indexed locally ([implementation plan](docs/implementation.md), [corpus](docs/corpus.md)). Import makes no provider call. The checked-in corpus is the 19 verified editions in [corpus/manifest.json](corpus/manifest.json); the public ones are listed live on the landing-page Library shelf (`GET /works/public`).

**Interactive path: ask before the atlas exists.** `POST /works` returns a work and chapter index; `POST /works/{id}/questions` creates a question once (idempotency key) and the answer streams by revisioned snapshot/events, so reconnecting never repeats a paid POST. A failed question may carry an additive `reason: "too_long"` (refused as too large; usually the book does not fit, but a proxy's 413 looks the same), and `POST /works/{id}/open` echoes an additive `estimated_tokens`. The question, selected entities and scoped history are appended after a stable source prefix; no cast IDs, embeddings or completed analysis are prerequisites. See [atlas API](docs/atlas-api.md) for the stored/read side and [provider](docs/provider.md) for the wire contract.

**Background path: the atlas fills in.** A durable job runs the staged extraction: the overview first (cast, threads and main beats), then illustrations, scenes, detailed beats and relationships, and continuity checks in the background. A whole-book text too long for one call is read in parts at volume or chapter boundaries, as questions are, one part at a time behind the 5M input gate, and the checked parts are combined. The Mahabharata is read in **2 parts** (chapters 1–1223 and 1224–2108). Its full atlas is live: 20 characters with their other names, 52 scenes across both halves, detailed beats for both halves, 10 continuity findings and 27 drawings. A part whose answer fails our checks is retried with a restated rule and fewer items, and the committed result is shared with every later reader ([evaluation](docs/evaluation.md#the-mahabharatas-later-stages-in-parts-t918), [report](docs/report.md)). `GET …/atlas` serves whatever stages have committed, with stage status, and opening a chapter promotes its missing detail. A failed part or stage is not cached, so a retry runs only what is missing. Reads of stored projections make zero provider calls. The known stages are overview, beats, scenes, continuity and illustrations ([atlas API](docs/atlas-api.md)); illustrations are whole-book only for now: Savant draws the important scene of each chapter (or part of a very long book) and portraits of the main characters as SVG, each anchored by a verified quote, and the layer is hidden entirely under a reading limit because a whole-book drawing may show what the reader has not reached.

The service is one Go binary with the Vite/Svelte UI embedded (`internal/app/static.go`), SQLite (modernc, pure Go) and private blob storage under one data directory, designed to sit behind Traefik ([operations](docs/operations.md)).

## Savant input scope, evidence and spoiler boundaries

- **Whole permitted prefix per call, stateless.** Each Savant call (`subq-savant-1.4` via the [Responses API](https://docs.subq.ai/endpoints/responses-api/)) carries the whole permitted prefix for the chosen scope. The client never sends a conversation ID or previous-response ID; the provider may still retain turns under its own [data retention policy](https://docs.subq.ai/using-the-api/data-retention/) ([provider](docs/provider.md)). Instructions, edition metadata, volume markers and canonical source bytes are kept byte-identical for a given scope so the stable prefix can repeat; the changing task/question/registry is appended after it.
- **Hard reading boundary.** In *Through chapter N* mode only the permitted prefix is sent to Savant, and summaries, aliases, suggestions, thread titles, relationships, recaps and prior messages are kept within the same limit. Evidence must resolve inside the visible range; if the text cannot support an answer, the reader says so (the fixture/server insufficient-evidence text is “I couldn’t find enough evidence in the visible text to answer that.”). Prior model knowledge can still introduce spoilers; the design note and tests therefore use an unpublished-fixture-style late reveal (The Bell Book) rather than relying on an unfamiliar-to-the-model trick alone ([implementation plan](docs/implementation.md)).
- **Verified quotes only link.** Model quotes are matched exactly (after normalization) within the permitted source, duplicates are resolved only with chapter/surrounding anchors (a quote that occurs once needs none, and wrong ones are ignored), ambiguous matches stay unverified, and absent quotes are rejected. Only *exact* verified quotes link to the original passage; ambiguous/rejected results are counted per run. A verified quote certifies provenance, not interpretation ([evaluation](docs/evaluation.md)).

## Cache and cost accounting

- **Keel cache (application level).** Validated stage results are cached and identical work is coalesced under keys built including WorkID, SourceHash, owner-or-public scope, edition hash, model, stage and StageVersion, prompt version, SchemaName + SchemaHash, range, reader limit (`Through`) and registry hash (`StageKeyParts` in `internal/analysis/cache.go`; plus question/history for conversational reuse) ([implementation plan](docs/implementation.md)). Question Q&A streams through admission rather than minting stage-cache entries; erasure inventories stage-row cache keys and invalidates them ([privacy/erasure](docs/privacy-erase.md)).
- **Provider prefix cache (separate).** Keeping the scoped source prefix byte-identical is what allows provider-side prefix reuse; it is not the same mechanism as the Keel cache, and a zero cached-token count is a valid observation because the provider does not promise a hit ([provider](docs/provider.md)).
- **Charges.** Admission reserves a conservative upper bound before dispatch and settles input / cached-input / output from actual usage (reasoning counted within output); unpriced calls are blocked and missing usage means unknown cost, never silently replayed. Browsing stored results incurs no inference ([implementation plan](docs/implementation.md), [provider](docs/provider.md), [operations](docs/operations.md)). Live operation requires explicit gates (`SAGABREAKER_LIVE_QUESTIONS`, a private `SUBQ_API_KEY`, `SAGABREAKER_PASSCODE`, and `SAGABREAKER_RATES_NANOS`); a key alone never enables paid questions.

## Measured results (live production runs first, offline fixture runs below)

### Measured live results (production, free rate card)

Live Savant runs against the production deployment were measured in T8.6/T8.7 ([evaluation](docs/evaluation.md), [operations](docs/operations.md)), with model `subq-savant-1.4` at the production `free` rate card, so every settled charge is **0 nanos actual** and token counts are the measurement. The charge ledger stood at 13 rows after T8.7 (T8.6: 6 calls: two questions plus overview attempts, remediation overview committed with a 1152-token provider prefix-cache hit; T8.7: +3, then remediation +4 for a committed restricted overview and recap); five T8.9 demo recording attempts added 12 rows (two aborted at budget gates, a third that committed the restricted overview but failed recap generation validation, a fourth whose restricted overview failed on a bad first-appearance quote, and a fifth, completed take after per-character filtering was deployed; see [demo](docs/demo.md) and [operations](docs/operations.md)), for 25 rows at that point, all settled at 0 nanos. Filling every atlas stage for the 19-book library, then the 17–18 December rebuild (real chapters for five books, drawings for every book, the Mahabharata's full atlas), brought the total to **417 Savant calls and 151.4M input tokens** by 18 December 2026, still at 0 nanos; the [Savant page](https://sagabreaker.nryn.dev/savant) and the [report](docs/report.md) break them down. Live highlights: the whole-work “Who is Wren really?” answer cites the exact chapter-4 naming sentence; the restricted (through-chapter-2) answer refuses with insufficient evidence and its recap/atlas contain no reveal markers.

### Offline fixture results (deterministic, no live calls)

Separate from the live numbers above, the recorded numbers in [evaluation](docs/evaluation.md) are from a deterministic **fixture** provider run (`go run ./scripts/benchmark`, reproducible offline), not live Savant runs. No live provider call was made for that evaluation, and live quality/latency/cost remain unverified there. The recorded totals are:

- `provider_calls=11`, `cost_nanos=17160` at the fixture rates (10/2/30 nanos per input/cached/output token; 1560 nanos per fixture call), **computed-fixture costs, not live charges**;
- evidence `exact=80 ambiguous=2 rejected=5`, a cross-scenario arithmetic sum of differently-sourced counts (see the footnote in [evaluation](docs/evaluation.md)), not 87 distinct quotes;
- `planted_missed=9`: the nine dense-cast people (introduced in chapters 5–6 of the generated 29-person fixture) absent from the whole-work overview because of the production 20-character cap.

The same evaluation verifies one real cross-volume evidence link offline, with no model involved: the `RACHE` signature in *A Study in Scarlet* Part I chapter 3 (original bytes `[52862, 52917)`) and its origin in Part II chapter 13 / chapter VI (`[227400, 227477)`). See [evaluation](docs/evaluation.md) for methodology, per-scenario sources and limitations.

## Credits and corpus editions

Runtime credit goes to [Keel v0.10.0](https://github.com/nrynss/keel/tree/v0.10.0) (Go service substrate: sqlite, job, stream, wire, cost, cache, throttle, gate, mediastore, erase) and [Chaaya 0.7.0](https://www.npmjs.com/package/@nrynss/chaaya/v/0.7.0) (Svelte reader behaviour: Keel adapter, JobStream/polling fallback, timeline geometry, shortcuts, theme/accessibility), plus SubQ Savant as the model provider. Full dependency and licence tables (Go modules from [go.mod](go.mod), npm packages from [web/package.json](web/package.json), and corpus rights) are in [submission](docs/submission.md). In short:

- **The Bell Book**: original Sagabreaker fixture (`edition: "Original fixture v1"`, `rights: "Original project fixture"`, `permitted_use: "Sagabreaker tests and demonstrations"` in [corpus/manifest.json](corpus/manifest.json)).
- **A Study in Scarlet** by Arthur Conan Doyle: Project Gutenberg #244 edition listed in the manifest as “Public domain in the USA” with provenance “Roger Squires and David Widger”; check local laws elsewhere ([corpus](docs/corpus.md), [manifest](corpus/manifest.json)).
- **Public library editions (T9.3)**: *Alice's Adventures in Wonderland* (PG #11), *The Adventures of Sherlock Holmes* (PG #1661), *Frankenstein* (PG #84), *Dracula* (PG #345) and *The Count of Monte Cristo* (PG #1184, the large-context showcase, an estimated 0.9M tokens with the app's safety margin and about 0.7M at the measured rate; the app shows estimates, not exact counts), each listed in the manifest as public domain in the USA with its source credit and checksums; check local laws elsewhere ([corpus](docs/corpus.md), [manifest](corpus/manifest.json)).
- **Later additions**, all Project Gutenberg editions listed in the manifest as public domain in the USA: *Pride and Prejudice* (#1342), *Hamlet* (#1524), *The Great Gatsby* (#64317), *Adventures of Huckleberry Finn* (#76), *A Christmas Carol* (#46), *The Time Machine* (#35), *Treasure Island* (#120), *Meditations* (#2680), *Faraday as a Discoverer* (#1225), *The Song Celestial, or Bhagavad-Gita* in Edwin Arnold's translation (#1807), *The King James Version of the Bible* (#10) and *The Mahabharata* in Kisari Mohan Ganguli's translation (#15474, about 3.6M tokens, the largest work on the shelf).

## Licence

Sagabreaker is licensed under the [Apache License 2.0](LICENSE). Dependencies keep their own licences, and the Project Gutenberg texts in the library are not covered by this one; both are listed in [submission](docs/submission.md).

## Status and limitations

- Fixture results measure plumbing (scope enforcement, grounding, evidence classification, cache/replay, caps) under a programmed provider; they do **not** measure live model recall, live latency or live cost ([evaluation](docs/evaluation.md)).
- HTTP analysis provisioning exists (`POST …/analyses` with `start:true`, passcode-gated on the production deployment since the T8.7 fix) and HTTP atlas reads need a caller-owned analysis; a clean deployment’s precomputed public stages are shared and replayed with no provider call once an analysis exists ([operations](docs/operations.md), [atlas API](docs/atlas-api.md)). The Mahabharata is too long for the later stages in one call, so they read it in 2 parts at a volume boundary and combine the checked results ([evaluation](docs/evaluation.md#the-mahabharatas-later-stages-in-parts-t918)).
- Fixture precompute covers only `the-bell-book`; other editions need live precompute or a real stage run. One process owns the data directory at a time (single SQLite service).
- Erasure (`DELETE /works/{id}`) removes everything the service itself stored or cached for a private book (or the caller’s footprint on a public edition); provider-side retention is out of scope ([privacy/erasure](docs/privacy-erase.md)).
- Some drawings are incomplete (the King James Bible, the Song Celestial and Monte Cristo), Treasure Island has no detailed beats, and Ask on a large book can take minutes; see [what is not finished](docs/report.md#what-is-not-finished).
- The entry was submitted on 15 December 2026 with the [X post](https://x.com/nrynssnryn/status/2132731917292458413); SubQ extended the deadline to 18 December, 11:59 p.m. PT, and work continued on the live site until then.
