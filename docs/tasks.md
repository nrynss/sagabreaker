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

Measure long-context quality, test private deletion, deploy and prepare the entry.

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
