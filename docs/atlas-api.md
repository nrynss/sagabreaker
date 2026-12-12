# Atlas API (T4.5)

Scoped, partial atlas projections plus idempotent selected-chapter
detail promotion, served by the existing single Go service
(`internal/httpapi/atlas.go`, promoted by
`internal/analysis/detail.go`). Routes are registered by
`RegisterReader` alongside the question routes — the works-only
`Register` entry point does not serve atlas paths. The UI in `web/`
does not consume these routes yet (T5).

## Scope model — read this first

Every atlas route lives under a reading session:

```
/works/{work}/sessions/{session}/atlas...
```

- **Owner** comes only from the `saga_reader` HttpOnly cookie
  (hashed, as elsewhere). **Work, session and through** come only
  from the stored reading session for that cookie. A `through`
  value in a query string is never read, and a `through` field in a
  JSON body is an unknown field and rejected (400). Widening the
  limit is exclusively `POST .../limit`.
- **`analysis_id`** (query parameter on reads, body field on POSTs)
  is a lookup key validated against the session: the analysis must
  exist, belong to the caller, and belong to the session's work.
  Unknown, foreign and cross-work analysis IDs are all
  `404 not_found`, indistinguishable. (Analysis provisioning is not
  an HTTP operation yet; analyses are created by the background
  pipeline.)
- **No inference on reads.** Every `GET` serves stored projections
  (atlas reads may heal recorded layers from committed stage
  projections — also provider-free) and makes **zero** provider
  calls, including scrolling, job snapshots, event subscriptions
  and reconnects. Subscribing never triggers a POST.
- Responses are `Cache-Control: private, no-store` JSON, matching
  the rest of the API. Errors reuse the shared mapping:
  `400 invalid`, `404 not_found`, `409 stale_scope`,
  `409 key_conflict`, `429 rate_limited`, `503 busy`,
  `503 disabled`, `415 unsupported`, `413 too_large`. The detail
  POST is additionally gate-limited (see Idempotency below): bursts
  beyond it answer `429 rate_limited` and create no job.

## Routes

| Method & path | Purpose |
|---|---|
| `GET /works/{work}/sessions/{session}/atlas?analysis_id=…` | Partial overview (below) |
| `GET …/atlas/characters/{id}?analysis_id=…` | One cast character |
| `GET …/atlas/characters/{id}/meetings?analysis_id=…` | Scenes where they are physically **present** (mentions/recollections excluded) |
| `GET …/atlas/beats/{id}?analysis_id=…` | One beat at either level (overview or detail) |
| `GET …/atlas/beats/{id}/expand?analysis_id=…` | Parent beat + direct detail children, telling order |
| `GET …/atlas/detail-beats?analysis_id=…` | Every recorded detail beat at the limit, incl. parentless chapter detail |
| `GET …/atlas/threads/{id}?analysis_id=…` | Thread with status at the limit |
| `GET …/atlas/threads/{id}/follow?analysis_id=…` | Thread beats + events in telling order |
| `GET …/atlas/scenes?analysis_id=…` | All recorded scenes at the limit (empty list when absent) |
| `GET …/atlas/scenes/{id}?analysis_id=…` | One scene |
| `GET …/atlas/relations?analysis_id=…[&as_of_scene={id}\|as_of_chapter={n}]` | Folded relationships as of a scene/chapter, or current |
| `POST …/atlas/resolve-mentions` | Resolve names in answer text to cast IDs (below) |
| `POST …/atlas/detail` | Promote selected-chapter detail (below) |
| `GET …/atlas/detail/{jobId}` | Detail job snapshot |
| `GET …/atlas/detail/{jobId}/events` | Job snapshot stream (SSE) |
| `POST …/atlas/detail/{jobId}/stop` | Cancel a running job (204) |

Entity IDs (`characters/…`, `beats/…`, etc.) are the atlas stable
IDs. An ID that is unknown, foreign, or exists only at a wider limit
is `404` — restricted readers cannot probe later-limit entities.

## Partial overview response

```jsonc
{
  "work_id": "…", "analysis_id": "…", "session_id": "…",
  "scope_revision": 2,            // session generation
  "through_chapter": 2,           // raw session limit (0 = whole work)
  "through_resolved_chapter": 2,  // explicit inclusive limit
  "revision": 4,                  // analysis snapshot revision
  "partial": true,                // any stage not committed
  "overview": {                   // null until the overview stage commits
    "through_chapter": 2,
    "characters": [/* … */], "beats": [/* … */], "threads": [/* … */]
  },
  "detail_beats": [/* … */],      // [] until detail commits
  "scenes": [/* … */],            // [] until scenes commit
  "relations": { /* current fold */ },  // null until a cast exists
  "stages": [/* stage status, below */]
}
```

Missing scenes (or detail, or the overview itself) are **not**
errors: absent stages are `null`/`[]` with a stage entry saying so.
`partial` is true while any of `overview`/`beats`/`scenes` is not
committed at this limit.

Every field in one response describes **one generation**: assembly
is bracketed by snapshot+scope re-reads, and if a stage commits (or
the limit moves) mid-load the handler re-assembles against the new
generation instead of mixing revisions. After bounded retries it
answers `503 busy` ("Atlas changed while loading; retry.") rather
than serving a mixed-generation picture.

### Stage status

`stages` has one entry per stage name — always `overview`, `beats`,
`scenes`, in that order, plus any other stage present in the store:

```jsonc
{ "stage": "scenes", "status": "pending", "through_chapter": 2,
  "job_id": "…", "range_lo": 0, "range_hi": 0, "keel_job_id": "…" }
```

Status semantics, from the durable stage rows at the session's
effective limit (whole-work normalizes an explicit last-chapter
limit to 0):

- `pending` — no stage row at this limit yet.
- `running` — a maker is (or was) dispatched; attempt in flight.
- `validated` — provider output validated and persisted, awaiting
  publication by the runner. Its data is absent from reads until
  that publication commits; reads never publish it themselves.
- `committed` — published; `revision` is the analysis revision the
  commit produced and `job_id` the winning stage row.
- `failed` — a confirmed failure (output rejected, provider error
  with settled billing, …).
- `uncertain` — an attempt whose billing is unconfirmed (pending
  charge). It is reported, never silently replayed; a rerun can
  only occur after reconciliation resolves the hold.

When several rows exist for one stage, a committed row wins
(latest revision); otherwise the latest row describes the stage.

## Selected-chapter detail promotion

```
POST …/atlas/detail
Idempotency-Key: <1–256 chars, required>
Content-Type: application/json

{ "analysis_id": "…", "scope_revision": 2,
  "chapter": 2 }
```

Body fields: `analysis_id` (required), `scope_revision` (required,
must equal the session's current revision or `409 stale_scope`),
and a selection — exactly one of:

- `chapter` — promote that single chapter as range `[chapter, chapter]`;
- `range_lo` + `range_hi` (both, inclusive, within the session limit);
- `parent_beat_id` — expand that beat (range defaults are resolved
  by the atlas runner at the session limit).

Unknown fields (including any `through`) are rejected. The stage
runs under **interactive admission** (`analysis.SelectedChapter`),
so a reader opening a chapter jumps the extraction queue without
preempting a running call.

### Idempotency and coalescing

The `Idempotency-Key` binds the whole request, scope generation
included — the same pattern as question creation:

- Same key + same payload → the **same job**, whatever its state.
- Same key + different payload → `409 key_conflict`.
- Concurrent twins (different keys, same semantic request: owner,
  analysis, session scope, selection) **converge on one job and one
  maker** — one provider call. A later POST for an already-committed
  selection replays through the stage cache with no provider call.
- At most 24 distinct jobs run at once; a *new* job beyond that is
  `503 busy` (retries of existing jobs are never busy). When no
  provider/admission is configured the POST is `503 disabled`;
  reads remain available.
- The POST is also rate-gated like question creation: per-client
  burst 8 per 5s (global burst 24 per second). Beyond that the
  gate answers `429 rate_limited` before any job is created; wait
  and retry (with the same idempotency key — a retried POST after a
  429 created nothing, so the key is still unused).
- A job that ends `failed`/`uncertain` stays reachable by its
  original key, but a *new* key for the same selection starts a
  fresh job: failed stages are retryable and are only ever
  re-dispatched through the stage machinery's own rules (an
  unconfirmed attempt still refuses to replay until reconciled).
- A detail candidate that adds no beats, events or thread updates
  is rejected by the atlas layer **before commit** when no detail
  exists at the limit yet (job `failed` with `failure_code:
  "output"`, stage `failed`/retryable, snapshot revision
  unchanged) instead of committing an empty projection that
  materialization would reject. Once detail exists at the limit,
  an empty increment for another range/parent is legitimate: the
  stage commits as the record that the range was checked, and
  recording is a no-op.

Response `202` with a `Location` header pointing at the job, and a
job snapshot body:

```jsonc
{ "id": "…", "analysis_id": "…", "work_id": "…", "session_id": "…",
  "scope_revision": 2, "through_chapter": 2,
  "chapter": 2, "range_lo": 2, "range_hi": 2,
  "status": "queued",           // queued|running|committed|failed|uncertain
  "stage": "beats", "stage_job_id": "…", "stage_revision": 4,
  "failure_code": "…",          // only on failure: uncertain|stale_scope|not_found|incomplete|output|canceled|failed
  "revision": 1 }               // job snapshot revision (stream ordering)
```

`GET …/atlas/detail/{id}` returns the same snapshot shape.
`GET …/atlas/detail/{id}/events` is the snapshot/SSE pattern used
for questions: event names are the job statuses, each frame carries
the full job snapshot, the stream ends after the terminal frame, and
a late subscriber to a terminal job immediately receives its
terminal snapshot. **Reconnecting never repeats the POST and costs
no inference.** Jobs are bound to the session generation that
created them: after a limit change they read as `404`, like
questions (the committed stage remains visible through the atlas
reads at the new limit's own partition).

`POST …/atlas/detail/{id}/stop` (204) signals the runner to stop;
it is idempotent, and the interrupted attempt is classified by the
stage machinery (typically `uncertain`), never replayed silently.

### Snapshot integrity

A stage can only publish into the snapshot it was created for. The
promotion pre-flight binds analysis→work and scope generation; the
stage machinery then commits through `CommitStageScoped`, which
re-validates the exact scope inside the write transaction. The
service-level guard (`analysis.DetailService.PublishStageScoped`)
enforces the same binding for direct callers: a stage row from a
different work, analysis, session or generation is rejected with
the snapshot revision unchanged.

## Mention resolution

```
POST …/atlas/resolve-mentions
{ "analysis_id": "…", "text": "Captain smiled at Mina." }
→ { "mentions": [
    { "text": "Captain", "resolved": false, "ambiguous": true,
      "candidates": ["<ana id>", "<tomas id>"] },
    { "text": "Mina", "resolved": true, "character_id": "<mina id>" }
] }
```

Rules (pure, deterministic, no provider call):

- Only the cast **visible at the session limit** is consulted, so a
  late alias cannot resolve — or leak an ID — under restriction.
- Matching is word-boundary token-sequence matching on normalized
  text, longest phrase first at each position (`Ana Ruiz` beats a
  bare `Ana`; `Mina` never matches inside `Admina`).
- An occurrence resolves to a registry ID only when **exactly one**
  visible character matches at the longest length. A shared title
  (`Captain` for two people) stays unresolved with both visible
  candidate IDs listed; the full name that follows it can still
  resolve.
- Unresolved registry entries participate normally: their stable ID
  is the registry's honest "unresolved identity" ID.
- Name/alias phrases longer than **8 tokens** are ignored by the
  resolver (`maxMentionPhraseTokens`): a cast member whose name or
  alias exceeds the cap never resolves by that phrase.

## Fixture mode

With `SAGABREAKER_FIXTURE=true` no API key is required and no
network transport is constructed. `GET` endpoints serve stored
projections offline (an analysis with no cast yet is a partial
overview, and an unknown analysis is still `404`). Streaming
questions use the existing `savant.QuestionFixture`; extraction
requests return deterministic fixture envelopes — for the beats
stage, one beat grounded in the requested range (first registry
character, first sentence naming them token-wise — "Tomas Vale" is
never attributed from a sentence about "Tomas Valencia"), so a
detail POST against a stored cast commits offline. When no
sentence names the character in the requested range the fixture
returns the empty candidate, which the atlas layer now rejects
pre-commit (see Idempotency above): the job fails with
`failure_code: "output"`, the stage is `failed`/retryable and the
snapshot revision is unchanged. Overview/scenes fixture candidates
are likewise empty and rejected (a fixture cannot invent
evidence-grounded people or scenes for arbitrary books) — those
stages report `failed` rather than fabricating data.

## Limitations

- Detail job handles are process-local (like the question worker
  registry): after a restart, `GET …/detail/{id}` is `404`, but the
  committed stage is durable — a retry POST re-creates a handle and
  replays from the stage cache with no provider call, and atlas
  reads show the committed detail.
- Terminal jobs are retained up to a bounded window (2048) and then
  evicted oldest-first; reads of committed stages are unaffected.
- `validated` is reported distinctly from `running` so clients can
  tell "provider done, awaiting publication" from "still
  extracting". A validated stage's data stays absent from reads
  until the runner publishes it.
- There is no HTTP route to run the *overview* or *scenes* stages
  yet; those stages are driven by the background pipeline. This API
  serves their committed results and reports their status.
