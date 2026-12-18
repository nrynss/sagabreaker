# Atlas API (T4.5)

Scoped, partial atlas projections plus idempotent selected-chapter
detail promotion and session-bound analysis provisioning (T8.2),
served by the existing single Go service
(`internal/httpapi/atlas.go`, `internal/httpapi/provision.go`,
promoted by `internal/analysis/detail.go`). Routes are registered by
`RegisterReader` alongside the question routes — the works-only
`Register` entry point does not serve atlas paths. The UI in `web/`
provisions an analysis when a remote work is opened and reads the
stored atlas/recap/continuity endpoints with the returned id.

## Scope model — read this first

Every atlas route lives under a reading session:

```
/works/{work}/sessions/{session}/atlas...
```

- **Owner** comes only from the session cookies: a valid email
  account session (`__Host-saga_account`, T9.1 — see Authentication below)
  wins; otherwise the anonymous `__Host-saga_reader` HttpOnly cookie
  (hashed, as elsewhere). **Work, session and through** come only
  from the stored reading session for that owner. A `through`
  value in a query string is never read, and a `through` field in a
  JSON body is an unknown field and rejected (400). Widening the
  limit is exclusively `POST .../limit`.
- **`analysis_id`** (query parameter on reads, body field on POSTs)
  is a lookup key validated against the session: the analysis must
  exist, belong to the caller, and belong to the session's work.
  Unknown, foreign and cross-work analysis IDs are all
  `404 not_found`, indistinguishable. A host with an explicit id may
  still pass one this way (pre-existing hosts are unchanged); fresh
  browsers instead obtain one from provisioning (below).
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

## Analysis provisioning (T8.2)

```
POST /works/{work}/sessions/{session}/analyses
Content-Type: application/json   (body may also be empty)

{ "start": true }                // optional, default false
```

Get-or-create the analysis bound to this reading session, so a fresh
browser can open a stored public edition — or its own upload — and
immediately use a real `analysis_id` for every atlas/recap/
continuity read, with no operator-created analysis and no bundled
fixture id. Owner, session and work come from the cookie and the
stored session exactly like every other route (no `through` is read;
a `through` or any other unknown body field is `400 invalid`).
Provisioning a private work as a non-owner, or naming a foreign or
cross-work session, is the shared indistinguishable `404`.

Semantics are option (a) of the T8.2 design: migration
`0014_analysis_sessions.sql` adds `analyses.session_id` and a unique
partial index on `(owner, session_id, work_id)`. Repeated — and
concurrent — calls for the same session converge on exactly one row;
distinct sessions get distinct analyses (reopening a book mints a new
reading session, hence a new analysis; a public whole-work overview
then re-derives from the shared public stage cache, below), and
distinct reader cookies are distinct owners, so no reader ever sees
another's analysis. Legacy analyses created by the corpus pipeline
keep `session_id=''` and are outside the index.

Response `201` when this call created the row, `200` when it returned
the existing one:

```jsonc
{ "analysis_id": "…", "work_id": "…", "session_id": "…",
  "created": true,
  "extraction": "not_requested" }
```

**Provisioning alone never calls the provider.** Extraction starts
only with `"start": true`, and then only the *overview* stage, at
background (Extraction) admission priority — the same class corpus
precompute uses — so a running extraction never starves interactive
questions: production admission runs at `Slots: 4`, and the gate
reserves one slot for interactive classes (questions, recaps,
selected-chapter detail) whenever `Slots > 1` (at `Slots: 1` nothing
is reserved — the app wiring pins 4 in every mode, so three background calls can run at once). `extraction`
reports:

- `started` — a dispatch for this scope was accepted;
- `running` — a dispatch for this scope is already in flight *in
  this process* (concurrent starts coalesce; staging coalesces again
  per cache key, so two readers' fresh analyses for one public
  whole-work overview share one provider call, and a cache hit spends
  zero). A durable running/validated stage row with no live dispatch
  (crash residue) does **not** report `running`: the start
  redispatches and the stage machinery reconciles the residue
  (validated replay commits at zero provider calls; a pending-charge
  attempt reports `uncertain` without spending);
- `committed` — the overview is already committed at this scope;
  nothing was dispatched. Committed is reported (200) even when
  extraction is disabled or the API is shutting down — the disabled
  funnel below applies only to uncommitted starts;
- `uncertain` — the overview stage holds an unconfirmed attempt;
  nothing was dispatched and provisioning will not replay it —
  reconciliation must resolve it first;
- `disabled` — start was requested for an *uncommitted* overview but
  no admission-backed extraction is configured (live gates off), or
  the API is shutting down. The analysis is still provisioned and the response is `503`
  with the receipt above merged into the error body
  (`error.code: "disabled"`), so the client keeps the `analysis_id`
  and reads stay partial (`start: false` receipts remain available
  after close);
- `not_requested` — start was absent/false (the API default; the web
  client sends `false` for a private work when it is opened and
  starts extraction only from an explicit user action, T9.4;
  public works auto-start `true` on open, T9.5).

The POST is gate-limited like detail creation (per-client burst 8
per 5s, global burst 24 per second): a `start:true` spam loop against
a failed stage answers `429 rate_limited` instead of repaying a
provider attempt per POST, while the burst still admits the
concurrent legit starts that coalesce onto one dispatch. Gating
splits by intent (T9.4, see the paid-route gate table below):
`start:false` is rate-limited only and never needs a passcode or an
account; `start:true` follows the public/owner rule.

The in-flight handle is process-local, like detail jobs: the stage
row and any committed projection are durable, a restart simply loses
the handle, and re-provisioning with `start` redispatches (stage
cache / validated-row replay make that free when the work landed).
Provisioned analyses read exactly like any other: reads derive
`through` from the session, so an analysis created whole-work still
reads only up to a narrowed limit (limit-keyed casts). The web flow
is: open work (session; the index/open response echoes `public` and an additive `estimated_tokens`, the server's script-aware estimate for the whole book: Latin text at 3 bytes per token, other scripts and ASCII digits at 1; an estimate, not a count, and absent from older servers)
→ provision (`start:true` for a public work — ungated, cache
replay Δ0 when precomputed — `start:false` for a private work,
browsing the stored atlas immediately) → use the returned
`analysis_id` for the storyline source, recap and continuity
clients; for private works extraction starts only from the
explicit "Start atlas extraction" action (`start:true`). A
host-supplied `?analysis_id=` keeps taking precedence in the web
client when present.

## Routes

| Method & path | Purpose |
|---|---|
| `POST /works/{work}/sessions/{session}/analyses` | Provision/get-or-create the session-bound analysis (above) |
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
| `GET …/atlas/illustrations?analysis_id=…` | Whole-book scene drawings and character portraits (empty under a limit) |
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
`scenes`, `continuity`, `illustrations`, in that order, plus any other
stage present in the store:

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

Optional beats request variations, for a retry after a reply whose quotes
were unusable. Both change the stage key, so the retry never replays the
failed answer from cache:

- `quote_rule_restated` (bool, default `false`) — restates the quote rule
  at the end of the task text: the quote must be a verbatim sentence from
  the visible text, never a bare separator, and never moved into
  `before`/`after`.
- `max_items` (int, 1..40) — asks for at most that many beats. Beats past
  the bound are cut together with their events and links. Omit it for the
  stage default.

The whole-book chain applies the same variations automatically when a part
fails: the default first (unless it already failed for the edition and prompt
version), then `quote_rule_restated` with `max_items` 20, then 10. It replays
a variation another reader already committed instead of calling again, and
stops retrying a part once every variation has failed (an operator reset
clears that record; see `operations.md`). A request that sets the fields
itself is honored exactly and does not enter the automatic chain.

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
  "quote_rule_restated": true, "max_items": 20, // only when the request set them
  "status": "queued",           // queued|running|committed|failed|uncertain
  "stage": "beats", "stage_job_id": "…", "stage_revision": 4,
  "failure_code": "…",          // only on failure: uncertain|stale_scope|not_found|incomplete|output|too_long|canceled|failed
                                // too_long: refused as too large (local estimate or HTTP 413; a proxy can send 413 too).
                                // The 413 case leaves its charge pending and is never replayed.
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

## Illustrations (T9.20)

`GET …/atlas/illustrations?analysis_id=…` serves the stored whole-book
drawings at the session's limit:

```jsonc
{ "through_chapter": 0, "complete": true,
  "scenes": [ { "id": "ill_…", "kind": "scene", "chapter": 2,
                "caption": "Mina reads the bell book aloud",
                "svg": "<svg …>", "quote": "…", "evidence_id": "…",
                "passage": { /* original/normalized range, highlight */ } } ],
  "portraits": [ { "id": "por_…", "kind": "portrait",
                   "character_id": "…", "character_name": "Mina", … } ] }
```

- **Whole-book only.** The layer is recorded and read only at
  `through_chapter = 0`. Under any limit both lists are empty (200,
  never an error): a scene drawn from the whole book may show something
  the reader has not reached, so there is no limit-safe version yet.
- **One scene per unit.** A unit is a chapter; for a document with more
  than 200 chapters it is the volume (Part/Book/Volume), so the
  Mahabharata or the Bible gets one scene per part instead of hundreds.
  If a long book has no volume headings, the whole book is one unit and
  gets one scene. Chapters are batched five units per stage call, each
  call receiving the whole book as its cached source prefix.
- **Illustrated, not icons.** Every drawing is a 320×200 SVG with a
  background, middle ground and foreground, at least one linear
  gradient for light and shadow, and a named 6–8 colour palette shared
  across the book. Characters carry posture and costume from their
  quoted passage. The prompt targets 4–16 KB per drawing, and the stage
  is the one stage that requests medium reasoning effort (see
  `docs/operations.md`); the cleaner still caps one stored SVG at
  64 KB, 512 elements and 32 levels of depth.
- **Short replies are completed, never published short.** When a batch
  omits a unit, that unit is retried alone (one bounded retry per
  missing unit, required in the retry's reply). If the retry also omits
  it, the run fails naming the unit and the incomplete scene set is
  hidden (`complete: false`) rather than served as if it were the
  book. Portraits get one portraits-only retry and are best effort
  after that.
- **Cleaned before stored.** Model SVG passes a Go allowlist cleaner
  (drawing elements only; no script/style/foreignObject/image/use,
  no event attributes, no external `href`, `url()` only to a gradient id
  in the same document; size, element, attribute and depth caps). The web
  client renders it through `<img src="data:image/svg+xml;base64,…">`,
  never `innerHTML`, with the caption as alt text.
- **Verified quotes.** Every drawing's quote resolves exact inside the
  whole book (same evidence rules as other stages); a drawing whose
  quote does not resolve is dropped and leaves no row.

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

## Authentication (T9.1)

Email sign-in with Resend one-time codes sits beside the anonymous
cookie identity; it is not required for any read, and anonymous
behaviour is unchanged. When no Resend key is configured the server
reports `email_enabled:false` and the start endpoint still answers
the generic 200 without sending.

```
GET  /auth/session                 → { "email_enabled": bool,
                                       "account": { "email": "…" } | null }
POST /auth/email/start  { "email": "…" }        → 200 { "ok": true }
POST /auth/email/verify { "email": "…", "code": "123456" }
                                              → 200 { "email": "…" } + Set-Cookie __Host-saga_account
POST /auth/logout                             → 200 { "ok": true }
```

- **Codes** are 6 digits, 10-minute expiry, single-use, burned after
  5 wrong attempts, and hashed at rest bound to the browser's
  `__Host-saga_reader` flow cookie (a token is minted on start/verify when
  absent, exactly like the works routes). A new start replaces the
  flow's pending code. Addresses are normalised (trimmed, NFC,
  domain lower-cased; malformed shapes are a generic `400 invalid`);
  the account id is `em-<first 32 hex of SHA-256 of the wholly
  lower-cased address>`, so case variants are one account.
- **Enumeration resistance:** every valid-shaped start answers the
  identical `200 {ok:true}` and stores a pending code — a random
  unmatchable hash when no email goes out (rate-limited: 3 sends per
  address per hour, 20 starts per IP per hour, 50 sends per UTC day
  server-wide, in memory; or email disabled). The email is sent in
  the background (15s timeout). Every verify refusal — wrong,
  expired, burned, or suppressed — is the identical
  `401 invalid_code`. Resend failures are logged by status only,
  never with the key, address or body.
- **Sessions:** a correct code sets an HttpOnly `__Host-saga_account`
  cookie (30 days; `Secure` always + `Path=/`, as the `__Host-`
  prefix requires; `SameSite=Lax`). Only its SHA-256 is stored.
  Legacy unprefixed names (`saga_account`, `saga_reader`) are still
  read as a fallback for continuity and rotated/cleared onto the
  prefixed names. `/auth/session` reports the account or clears an
  expired/revoked cookie (both names); `/auth/logout` deletes the
  session row and clears both names (the anonymous cookie is
  untouched).
- **Client identity (rate-limit keys):** start/verify limiters are
  keyed like the keel gate's client key — forwarded headers
  (`CF-Connecting-IP`, else rightmost `X-Forwarded-For`) are
  believed only from a trusted private/loopback peer (the Traefik
  docker proxy), IPv6 collapses to its /64. Verify additionally has
  a per-IP throttle (20/hour): over it, verify answers the same
  generic 401 without touching the pending code's attempt budget.
- **Migration:** on first sign-in from a browser, its anonymous
  footprint moves to the account in one transaction — `works`,
  `reading_sessions`, `analyses`, `questions`, `erase_operations`
  (plus the media blob owner, `owner_scope`/`scope_key` side
  columns); children keyed by session/analysis follow. The charge
  ledger's hashed references are untouched. A signed-in reader
  therefore sees the same private library from any browser signed
  in with the same address, and erasure runs under the account
  owner through the same paths.
- **Paid-route gate (final policy, T9.4):** zero-inference paths are
  never passcode-gated — browsing provisioning (`start:false`),
  committed recap/detail replays and every GET are rate-limited
  only. Actions that may dispatch NEW inference (provision
  `start:true`, question create, recap generate, detail dispatch)
  are allowed by rate limit alone when **(a)** the target work is
  public, **(b)** the caller holds a valid account session for
  their own (migrated) library, or **(c)** the caller is the work's
  owner via the anonymous `saga_reader` cookie. Everyone else —
  including a signed-in non-owner on a private work — needs the
  shared passcode (`X-Passcode` header or `passcode` cookie; the
  operator break-glass), else `403 passcode_required`. The limiter
  applies in every branch exactly once.

  | Route | Anonymous, no passcode/account |
  |---|---|
  | `POST …/analyses` `start:false` | allowed (limiter only) |
  | `POST …/analyses` `start:true` | allowed iff public or owner; else 403 |
  | `POST /works/{work}/questions` | allowed iff public or owner; else 403 |
  | `POST …/recap` (committed recap exists) | allowed — 200 replay, Δ0 |
  | `POST …/recap` (dispatch needed) | allowed iff public or owner; else 403 |
  | `POST …/atlas/detail` (selection committed) | allowed — 202 replay, Δ0 |
  | `POST …/atlas/detail` (new dispatch) | allowed iff public or owner; else 403 |
  | all atlas/recap/continuity GETs | allowed (stored projections) |

  Committed-replay ordering mirrors provision's
  committed-before-disabled rule: the replay check runs before the
  gate (owner/scope peeked read-only, never minting a cookie), and
  only a would-dispatch request reaches the passcode gate. Web
  clients send `X-Passcode` only when a passcode is set; the reader
  shows its single unlock prompt only for a refused live action on
  a non-owner private work.

## Operator publish (T9.2)

An operator — a signed-in account whose email is on the
server-side `SAGABREAKER_OPERATOR_EMAILS` allowlist (comma-separated
canonical emails: trimmed, NFC-normalised, wholly lower-cased;
empty/unset means nobody is an operator, and a malformed entry
fails startup) — can publish one of their own uploaded books:

```
POST /works/{work}/publish        (empty body, or {} as JSON)
  → 200 { "public": true, "already": bool, "work_id": "…" }
```

- **Authorization is account + allowlist only.** The caller must
  resolve to a valid `__Host-saga_account` session whose stored
  email is allowlisted. The anonymous `saga_reader` identity never
  qualifies — not with the shared passcode either: a passcode is
  not an identity an allowlist can name. An anonymous upload
  becomes publishable after its owner signs in from the same
  browser, because sign-in migration moves the work to the account.
- **Ownership is exact.** The work's stored `owner` must equal the
  caller's account id; the flip to `public=1` happens in the same
  write transaction that checks this.
- **Indistinguishable refusals.** Signed out, non-operator,
  foreign work, missing work and erasing/erased work all answer
  the shared `404 not_found` ("Book or session unavailable."),
  identical to every other works route — the endpoint reveals
  neither the allowlist nor a work's existence. Publishing is
  idempotent: an already-public own work answers
  `200 {public:true, already:true}`.
- **Session flag.** `GET /auth/session` reports the flag
  server-side (`account.operator`, mirrored as top-level
  `operator`; `false` when signed out), which only gates the web
  client's Publish button. The endpoint re-checks on every call.
- **No retroactive sharing.** Publishing flips visibility only: it
  does not share the publisher's analyses, sessions or stage rows.
  Other readers open the now-public work and provision their own
  analyses on it (T8.2) — a fresh reader gets `created:true`, and
  public whole-work stages still replay through the shared public
  stage cache exactly as for corpus editions.
- **Erasure afterwards is the public-edition rule.** The
  publisher's `DELETE /works/{id}` removes only their own
  footprint (analyses, sessions, caller-scoped cache keys) and
  preserves the works row, blob and every other reader — the same
  `public_reader` path corpus-imported editions take (see
  `docs/privacy-erase.md` and “Erasure interaction” in
  `docs/operations.md`). Removing a published edition itself
  remains an operator action on the data volume.

The relationship export panel's rendered diagram preview is
client-only: the exporter text (visible cast only, reader limits
enforced by the scoped inputs) is rendered locally by a
lazy-loaded Mermaid chunk under `securityLevel:'strict'`, with the
code preview always available below it.

## Fixture mode

With `SAGABREAKER_FIXTURE=true` no API key is required and no
network transport is constructed. Provisioning works identically
(row creation is local), and a `start` dispatch runs through the
fixture transport — for the overview that returns the empty
candidate the atlas layer rejects, so the stage reports `failed`
rather than fabricating data (see below). `GET` endpoints serve stored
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
- Provisioning with `start` runs only the *overview* stage. There is
  still no HTTP route to run the *scenes* stage; it is driven by the
  background pipeline. This API serves committed results and reports
  every stage's status.
- A fresh analysis for a stored public atlas re-derives its overview
  from the shared whole-work stage cache (Keel cache entries live
  seven days by default). Zero inference therefore holds while that
  cache entry is live — the normal fresh-browser case right after
  corpus precompute in the same deployment — but a cache-expired
  entry re-derives through the provider on `start`, exactly as a
  detail replay would. Reads of an already-committed analysis are
  always zero-inference regardless.
