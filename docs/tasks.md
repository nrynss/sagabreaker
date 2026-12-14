# Task index

[Board](https://github.com/users/nrynss/projects/3/views/1) · [Implementation plan](implementation.md) · [Overview](../README.md)

Dependencies are also recorded as GitHub issue relationships. Tasks without prerequisites can start independently.

## P1 Foundation and corpus

Set up the embedded reader, source fixtures, persistence and stable evidence coordinates.

| Issue | Requires | Size | Tier |
|---|---|---|---|
| [T1.1 Bootstrap the Go atlas service and health checks](https://github.com/nrynss/sagabreaker/issues/1) | None | M | mid |
| [T1.2 Build a deterministic story fixture and corpus manifest](https://github.com/nrynss/sagabreaker/issues/2) | None | M | mid |
| [T1.3 Build the Svelte reader shell and fixture adapter](https://github.com/nrynss/sagabreaker/issues/3) | None | M | mid |
| [T1.4 Persist works, analyses, jobs and ownership](https://github.com/nrynss/sagabreaker/issues/4) | T1.1 | M | frontier |

## P2 Ingest and evidence

Normalize and index books locally, verify quotes and enforce reading boundaries.

| Issue | Requires | Size | Tier |
|---|---|---|---|
| [T2.1 Normalize text and preserve original passage coordinates](https://github.com/nrynss/sagabreaker/issues/5) | T1.2, T1.4 | M | frontier |
| [T2.2 Resolve and verify exact quotations](https://github.com/nrynss/sagabreaker/issues/6) | T2.1 | M | frontier |
| [T2.3 Enforce whole-work and through-chapter reading scopes](https://github.com/nrynss/sagabreaker/issues/7) | T2.1 | M | frontier |
| [T2.4 Expose local ingest and passage navigation](https://github.com/nrynss/sagabreaker/issues/8) | T2.1, T2.3 | M | mid |

## P3 Savant and interactive reading

Answer questions before atlas extraction, recover streams and bound paid inference.

| Issue | Requires | Size | Tier |
|---|---|---|---|
| [T3.1 Build a SubQ Savant Responses client with fixture streaming](https://github.com/nrynss/sagabreaker/issues/9) | T1.1, T1.2 | M | frontier |
| [T3.2 Meter calls and reserve capacity for interactive work](https://github.com/nrynss/sagabreaker/issues/10) | T1.4, T3.1 | M | frontier |
| [T3.3 Answer scoped questions independently of atlas jobs](https://github.com/nrynss/sagabreaker/issues/11) | T2.2, T2.3, T3.2 | M | frontier |
| [T3.4 Separate question creation from reconnectable delivery](https://github.com/nrynss/sagabreaker/issues/12) | T2.4, T3.3 | M | frontier |
| [T3.5 Stream reader answers and open verified passages](https://github.com/nrynss/sagabreaker/issues/13) | T1.3, T3.4 | M | mid |

## P4 Atlas extraction

Produce a scoped overview, cast, threads, scenes and relationship changes from a whole work.

| Issue | Requires | Size | Tier |
|---|---|---|---|
| [T4.1 Persist extraction stages and coalesce identical work](https://github.com/nrynss/sagabreaker/issues/14) | T2.3, T3.2 | M | frontier |
| [T4.2 Extract an overview and reconcile character identity](https://github.com/nrynss/sagabreaker/issues/15) | T4.1, T2.2 | M | frontier |
| [T4.3 Link hierarchical beats, events and story threads](https://github.com/nrynss/sagabreaker/issues/16) | T4.2 | M | frontier |
| [T4.4 Extract scenes, presence and relationship changes](https://github.com/nrynss/sagabreaker/issues/17) | T4.2 | M | frontier |
| [T4.5 Serve partial atlas projections and promote selected detail](https://github.com/nrynss/sagabreaker/issues/18) | T4.3, T4.4, T3.4 | M | mid |

## P5 Reader experience

Connect a navigable storyline, answer panel, evidence drawer and chapter-safe recaps.

| Issue | Requires | Size | Tier |
|---|---|---|---|
| [T5.1 Draw the storyline and semantic zoom controls](https://github.com/nrynss/sagabreaker/issues/19) | T1.3, T4.5 | L | frontier |
| [T5.2 Connect threads, answers, relationships and evidence](https://github.com/nrynss/sagabreaker/issues/20) | T5.1, T3.5 | M | mid |
| [T5.3 Generate a spoiler-safe Previously on recap](https://github.com/nrynss/sagabreaker/issues/21) | T4.3, T3.5 | M | mid |

## P6 Scale and release

Measure long-context quality, test private deletion, package the service and prepare the entry.

| Issue | Requires | Size | Tier |
|---|---|---|---|
| [T6.1 Erase private books and prevent stale cache resurrection](https://github.com/nrynss/sagabreaker/issues/22) | T4.5, T3.5 | M | frontier |
| [T6.2 Measure evidence quality and exercise the full reader flow](https://github.com/nrynss/sagabreaker/issues/23) | T5.2, T5.3, T6.1 | M | frontier |
| [T6.3 Package the service and precompute public editions](https://github.com/nrynss/sagabreaker/issues/24) | T4.5, T3.5 | M | mid |
| [T6.4 Prepare the competition package and reader demonstration](https://github.com/nrynss/sagabreaker/issues/25) | T6.2, T6.3 | S | mid |

## P7 Optional extensions

Extend the atlas with additional formats, continuity analysis, chronology and exports independently of the core release.

| Issue | Requires | Size | Tier |
|---|---|---|---|
| [T7.1 Audit possible continuity issues against two passages](https://github.com/nrynss/sagabreaker/issues/26) | T4.5 | M | frontier |
| [T7.2 Import EPUB files through the existing ingestion contract](https://github.com/nrynss/sagabreaker/issues/27) | T2.4 | M | mid |
| [T7.3 Compare telling order with story chronology and export small graphs](https://github.com/nrynss/sagabreaker/issues/28) | T5.2 | M | mid |
| [T7.4 Optional constellation and reproducible demo capture](https://github.com/nrynss/sagabreaker/issues/29) | T5.2 | M | mid |

## P8 Production deployment

Deploy the reader at `sagabreaker.nryn.dev`, verify the public atlas from a fresh browser and record the production demo. Track release evidence in [Operations](operations.md).

| Issue | Requires | Size | Tier |
|---|---|---|---|
| [T8.1 Audit production infrastructure and confirm the deployment target](https://github.com/nrynss/sagabreaker/issues/59) | T6.3 | S | mid |
| [T8.2 Provision analyses over HTTP and open public atlases](https://github.com/nrynss/sagabreaker/issues/60) | T4.5, T3.5 | L | frontier |
| [T8.3 Configure production storage, secrets and service settings](https://github.com/nrynss/sagabreaker/issues/61) | T8.1 | M | frontier |
| [T8.4 Configure DNS, Traefik routing and TLS for sagabreaker.nryn.dev](https://github.com/nrynss/sagabreaker/issues/62) | T8.1 | M | mid |
| [T8.5 Build and deploy the production container](https://github.com/nrynss/sagabreaker/issues/63) | T8.2, T8.3 | M | frontier |
| [T8.6 Validate live Savant and precompute public editions](https://github.com/nrynss/sagabreaker/issues/64) | T8.5 | L | frontier |
| [T8.7 Verify the public reader end to end](https://github.com/nrynss/sagabreaker/issues/65) | T8.4, T8.6 | M | frontier |
| [T8.8 Set up production monitoring, scheduled backups and rollback](https://github.com/nrynss/sagabreaker/issues/66) | T8.5 | M | mid |
| [T8.9 Record the production demo and finalize submission materials](https://github.com/nrynss/sagabreaker/issues/67) | T8.7 | M | mid |

## P9 Reader redesign

Turn the reader into a comfortable e-reader, let readers choose their spoiler limit and put Savant front and centre. Earlier T9 tasks (T9.1 to T9.5) are tracked as GitHub issues.

| Issue | Requires | Size | Tier |
|---|---|---|---|
| [T9.6 Make the book text the main reading pane on desktop and phone](https://github.com/nrynss/sagabreaker/issues/87) | T9.5 | L | frontier |
| [T9.7 Ask what brings the reader here and let them set the spoiler limit](https://github.com/nrynss/sagabreaker/issues/88) | T9.6 | M | frontier |
| [T9.8 Warn before a whole-book atlas peek](https://github.com/nrynss/sagabreaker/issues/89) | T9.7 | M | frontier |
| [T9.9 Put Savant front and centre on the landing page and beside answers](https://github.com/nrynss/sagabreaker/issues/90) | None | M | mid |
| [T9.10 Add reading settings and remember the reader's place](https://github.com/nrynss/sagabreaker/issues/91) | T9.6 | M | mid |
| [T9.11 Report accessibility against WCAG 2.2 AA](https://github.com/nrynss/sagabreaker/issues/92) | T9.6, T9.7, T9.8, T9.9, T9.10 | S | mid |
| [T9.12 Ship the redesigned reader](https://github.com/nrynss/sagabreaker/issues/93) | T9.6, T9.7, T9.8, T9.9, T9.10, T9.11, T9.13, T9.14 | M | mid |
| [T9.13 Count tokens realistically so the Bible fits in one call](https://github.com/nrynss/sagabreaker/issues/97) | None | M | frontier |
| [T9.14 Stop long atlas builds failing at 5m41s](https://github.com/nrynss/sagabreaker/issues/98) | None | M | frontier |
| [T9.15 Split works beyond one Savant call and combine the results](https://github.com/nrynss/sagabreaker/issues/99) | T9.13, T9.14 | L | frontier |
| [T9.16 Accept books over 5 MB and add a work of more than 3M tokens](https://github.com/nrynss/sagabreaker/issues/100) | T9.13, T9.14 | L | frontier |
| [T9.17 Add an architecture page with diagrams that put Savant centre stage](https://github.com/nrynss/sagabreaker/issues/118) | None | M | frontier |
