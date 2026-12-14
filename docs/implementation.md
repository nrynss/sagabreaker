# Sagabreaker implementation

[Reader experience and delivery checklist](../README.md)

## Single Go service

Build with Go 1.27.1 or compatible newer Go, net/http and Keel. Embed the Vite build of Svelte 5, TypeScript, Chaaya and D3. Serve one binary behind Traefik with a SQLite database and private blob storage. Pin [Keel v0.10.0](https://github.com/nrynss/keel/tree/v0.10.0) and [@nrynss/chaaya 0.7.0](https://www.npmjs.com/package/@nrynss/chaaya/v/0.7.0).

| Path | Responsibility |
|---|---|
| `cmd/sagabreaker`, `internal/app` | Configuration, routes, embedded UI and shutdown |
| `internal/ingest` | Plain text, volumes, chapters, Unicode normalization and offset maps |
| `internal/savant` | Responses API, structured schemas, streaming, token usage and errors |
| `internal/analysis` | Persisted stages, priority scheduling, bounded concurrency and retries |
| `internal/atlas` | Cast, aliases, beats, threads, scenes, relationships and optional continuity |
| `internal/evidence` | Exact matches, chapter resolution and original passage ranges |
| `internal/reader` | Reading limits, Q&A, recap, conversations and ownership |
| `internal/store`, `prompts/` | Namespaced migrations and versioned extraction instructions |
| `web/src/lib` | Reader state, atlas, charts, API and passages |
| `corpus/manifest.json` | Edition, provenance, rights, checksum and expected segmentation |

Use Keel sqlite, job, stream, wire, id, gate, cost, cache and throttle. Add upload and mediastore for private files, erase for deletion and flags for costly features. Use Chaaya's Keel adapter, JobStream, polling fallback, named events, upload progress, shortcuts, theme tokens and accessibility checks. Keep narrative layout in the app. Share generic improvements through the libraries.

## Two paths from ingestion

**Local ingest.** Decode and hash the source, separate publishing boilerplate, index volume and chapter boundaries, normalize punctuation and whitespace and keep a reversible range map. Use UTF-8 byte ranges in Go. Return source excerpts and highlights so JavaScript never interprets byte positions as UTF-16 indices. Check request bytes and token headroom for instructions, reasoning and output. Flag uncertain chapter boundaries. Decline or narrow oversized inputs explicitly. Never silently truncate a series.

**Interactive.** POST /works returns a work ID and chapter index. POST /works/{id}/questions creates a question once and returns its ID. Use an idempotency key for retries. GET /questions/{id}/events follows the existing generation and GET /questions/{id} returns its revisioned snapshot. Reconnecting must never repeat a paid POST. A failed question snapshot (and its `failed` delta) may carry an additive `reason` string. The only value is `"too_long"`: the request was refused as too large, by the local fit estimate or by an HTTP 413. It usually means the book does not fit Savant's window, but a proxy can also return 413, so the reader text says "may be". Any other failure leaves `reason` out. Clients that ignore the field keep working. Atlas and chapter-detail jobs report the same cause as `failure_code: "too_long"` (see [atlas API](atlas-api.md)).

Use [ServeTopicSnapshot](https://github.com/nrynss/keel/issues/110) and Chaaya’s [createEventStream with maxEvents set to zero](https://github.com/nrynss/chaaya/issues/117). Accumulate answer text in the view through onFrame. Fetch one snapshot per connection through catchUp, buffer deltas during the read and apply only newer revisions. The reset frame clears the transport cursor without starting another fetch. Include the question, selected entities and scoped history after the stable source prefix. No dependency on cast IDs, embeddings or completed analysis. Emit answer text, pending citations, verified links and completion separately. Resolve names to atlas entities as they become available.

**Background.** Start a durable overview job. GET /works/{id}/atlas returns available data, scope and stage status. GET /jobs/{id} plus its SSE stream lets the page recover after reload. Opening a chapter promotes its missing detail. Persist results before announcing availability. Apply ownership checks on every read, job stream and source jump.

### Spoiler boundaries

Use the selected chapter end as a hard source boundary. Chapter mode passes only the permitted prefix to Savant. Keep summaries, aliases, suggestions, thread titles, relationships, recaps and prior messages within the same limit. Generate restricted summaries from restricted text. Filtering whole-book summaries by chapter number alone can leak future knowledge. Hide later answers when the limit moves backwards. Invalidate in-flight results from the previous scope.

Require evidence within the visible range. If the text cannot support an answer, say so. Prior model knowledge can still introduce spoilers, so test familiar stories and an unpublished fixture with a late identity reveal.

## Long-context extraction

Use [SubQ Savant](https://docs.subq.ai/using-the-api/models/) through the [Responses API](https://docs.subq.ai/endpoints/responses-api/). Start with `subq-savant-1.4` and verify account availability. Keep instructions, edition metadata, volume markers and canonical text byte-identical for a given scope. Append the registry and task-specific request after that prefix. Whole-work tasks see the complete work on every pass that fits. Bound the requested output by entity or chapter range.

| Priority | Task | Result |
|---|---|---|
| 0 | Question | Answer with exact quotes and source anchors |
| 1 | Selected chapter or recap | Recent beats, active cast, last appearances and open threads |
| 2 | Overview | Try 20 central characters, 30–50 beats and 5–10 threads as initial targets |
| 3 | Cast reconciliation | Stable Go-assigned IDs, scoped aliases and first known appearances |
| 4 | Beats and relationships | Linked threads, changes over time and evidence |
| 5 | Chapter enrichment | Ordered scenes, participation and events |
| 6 | Optional audit | Possible contradictions with two passages and alternative readings |

Use one [throttle.NewPriorityGate](https://github.com/nrynss/keel/issues/115) for the provider. Send questions, recaps and requested chapters through throttle.Interactive and extraction through throttle.Background. Share one named pacer. Reserve a slot only when the provider allows more than one concurrent call. Running calls cannot be preempted. Keel runs the jobs. The application orders them. Use strict JSON Schema for extraction and validate references locally. Save raw replies and usage. When output is incomplete, keep diagnostics, shrink the requested range and retry within budget. Never publish partial JSON as a complete stage. On restart check interrupted jobs and existing results before replaying paid work.

## Story structure

Zoom from work or series to volume, part or chapter, scene and passage. An **event** records what happened. A **beat** captures what changed. A **thread** connects beats around an ongoing question, goal or conflict. For example, a gift of silver is an event, the recipient's change of direction is a beat, and redemption is the thread.

```json
{
  "id": "beat_014",
  "title": "The bishop’s mercy",
  "kind": "turning_point",
  "chapter_id": "ch_012",
  "character_ids": ["valjean", "bishop"],
  "thread_ids": ["redemption"],
  "evidence_ids": ["ev_018", "ev_019"],
  "revealed_at": "ch_012"
}
```

Illustrative IDs only. Allow introductions, discoveries, choices, reversals, reunions and resolutions. Connect parent beats to finer beats on zoom. Store narrative order separately from inferred story chronology and reader revelation. A scene distinguishes physical presence from mention or recollection. A character can have several aliases and a title can change hands.

### SQLite projections

- works, volumes, chapters, scenes and scene_participants hold edition and ordered text ranges.
- analyses group related jobs, model_calls and raw_answers. Version projections by analysis so stages share one character registry.
- characters, aliases, appearances, locations and relationship_changes describe the cast over time.
- events, beats, beat_children, threads and thread_beats support semantic zoom.
- evidence and citation links hold scope, exact quote, normalized and source ranges, verification status and provenance.
- reading_sessions, conversations, messages and citations carry ownership and reading limits. Store charge records and layout positions separately.

### Verification and charts

Match normalized quotes exactly within the permitted source. Resolve duplicates using chapter and surrounding anchors. A quote that occurs exactly once has one possible place, so anchors that do not match it are ignored. If a quote is absent as given but wrapped in one added pair of double quotation marks, the words inside are checked instead. Leave ambiguous matches unverified and reject absent ones. Only verified quotes link to the original. Count exact, ambiguous and rejected matches per run. A real passage can still be misinterpreted. Present continuity findings as hypotheses and search for contrary evidence.

Use [Chaaya timeline geometry](https://github.com/nrynss/chaaya/issues/118) for scene coordinates. Map with createAxis, unitsToPixels and pixelsToUnits. Zoom with zoomAxis and cull with visibleAxisRange. Start with 12–20 visible characters. Group scene participants, preserve prior order, sweep forward and backward to reduce crossings and draw smooth SVG paths. Pin a minor character, fade inactive lines and highlight an entire thread on selection. D3 computes layout, Svelte owns selection and SVG. Use stable graph positions and update relationships as the slider moves. If time permits, export a Three.js constellation flythrough with Playwright and ffmpeg.

## Spend, caching and acceptance

Precompute public editions. Start with a shared USD 1 daily cap for public inference, subdivided by reader and work, and separate administrator runs. Reserve a conservative upper bound before dispatch. Settle input, cached input and output from actual usage, counting reasoning once. Block unpriced calls. Browsing stored results incurs no inference.

Keel caches validated results and coalesces identical work. Key by owner or public corpus, edition hash, model, prompt and schema versions, task, range, reader limit and registry hash. Include question and relevant history for conversational reuse. Provider prefix caching is separate. Measure cache hits and costs. Index private cache keys by work. On deletion revoke access, block new makers and cancel work. Call [Cache.Invalidate](https://github.com/nrynss/keel/issues/114) for each key from outside its maker, then erase private blobs and projections. Retry incomplete cleanup. The invalidation guarantee covers one Cache instance.

- [ ] Ask before the first extraction finishes. Follow a citation after reload.
- [ ] Verify Unicode, repeated phrases, invented quotes and an alias shared by two people.
- [ ] Confirm a future identity stays hidden after switching from full to restricted mode.
- [ ] Try interrupted jobs, duplicate requests, incomplete output and concurrent budget reservations.
- [ ] Use an original fixture with planted contradictions and record misses as well as successes.
- [ ] Confirm a scene mention never draws a meeting. Compare repeated layouts for stability.
