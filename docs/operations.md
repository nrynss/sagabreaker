# Operations (T6.3)

How to build, deploy, back up and verify the single Sagabreaker
service: one static Go binary (embedded Vite UI) behind Traefik,
with SQLite and private blob storage in one persistent data
directory. No live provider call is needed to serve a stored
atlas.

## Topology

```
browser ──> Traefik (TLS) ──> sagabreaker container :8080 ──> /data volume
                                                              ├─ sagabreaker/sagabreaker.db (+ -wal/-shm)
                                                              ├─ sagabreaker/originals/   (private blobs)
                                                              └─ corpus-ledger.json     (corpus import state)
```

- The binary embeds the web build (`internal/app/static.go`,
  `//go:embed all:dist`); it never reads `web/` at runtime. Run it
  from any directory with any (or no) key set and it still serves
  the UI, `/healthz` and every stored projection.
- `Mode 0700` is enforced on the data root and its `sagabreaker/`
  subdirectory by the store (`privateDir`): the process refuses a
  group/world-writable data root. Originals are mediastore blobs
  with `Private` visibility; only a work lookup grants access.

## Build

### Docker (deployment image)

```sh
docker build -t sagabreaker:local .
```

Multi-stage `Dockerfile` (bases pinned by digest): `node:22-alpine`
runs `npm ci && npm run build` in `web/` (Vite reads the verified
`corpus/manifest.json` + `testdata/stories/*.txt`, which is why
those paths sit beside `web/` in the build stage), the Go stage
copies the result over `internal/app/dist/` and builds with
`CGO_ENABLED=0` (modernc SQLite is pure Go, so the binary is
static), and the final `alpine:3.22` image runs as non-root
`sagabreaker` (uid 10001) with `VOLUME /data`, CA certificates
(for the live provider) and a `HEALTHCHECK` on `/readyz` (so a
draining instance turns unhealthy). The
image also carries `sagabreaker-corpus` and the public-edition
sources under `/opt/corpus-root/` for in-container precompute
(below). The in-image defaults are `SAGABREAKER_ADDR=0.0.0.0:8080`
and `SAGABREAKER_DATA_DIR=/data`; the healthcheck assumes that
port — override both together if you change it.

**For a release, use the script instead**, so the image includes usage
events (PostHog):

```sh
deploy/build-image.sh t9-next   # tags sagabreaker:t9-next and sagabreaker:local
```

The project token is built into the page; the server's `.env` cannot add it
later, and the plain command above builds without it, which sends nothing. The
script reads the token and host from the repository's GitHub variables
(`VITE_PUBLIC_POSTHOG_PROJECT_TOKEN`, `VITE_PUBLIC_POSTHOG_HOST`), so it needs
a signed-in `gh`. Values set in the shell win, and it says so. It stops if the token is missing, and checks that it is in
the image before tagging it. The token is public, so it is a variable and not a
secret. To change it: `gh variable set VITE_PUBLIC_POSTHOG_PROJECT_TOKEN`.

`docker compose … up -d --build` reads both from `deploy/.env` instead. To
check a release, open the landing page: its footer mentions PostHog only when
the token is in the build.

CI builds this image on every push/PR without pushing
(`.github/workflows/ci.yml`, docker job). Publication still
requires explicit owner approval; nothing here publishes.

### Bare binary (local/admin machine)

```sh
(cd web && npm ci && npm run build)
cp -r web/dist/. internal/app/dist/
CGO_ENABLED=0 go build -o sagabreaker ./cmd/sagabreaker
SAGABREAKER_FIXTURE=true ./sagabreaker        # listens on 127.0.0.1:8080, data in ./data
```

Without the `cp` step the binary still runs but serves the
committed placeholder page at `/` (so `go build`/`go test` work
in a clean checkout with no web build). After experimenting,
restore the placeholder with
`rm -rf internal/app/dist/assets` and rewriting
`internal/app/dist/index.html` (built assets are git-ignored via
`internal/app/.gitignore`).

### Dev mode

`go run ./cmd/sagabreaker` plus `npm run dev` in `web/` (Vite
proxies `/works` and `/questions`; see `web/README.md`).

## Configuration

All configuration is environment variables
(`internal/app/app.go`, `internal/app/questions.go`):

| Variable | Default | Meaning |
|---|---|---|
| `SAGABREAKER_ADDR` | `127.0.0.1:8080` (image/compose: `0.0.0.0:8080`) | Listen address. |
| `SAGABREAKER_DATA_DIR` | `data` (image/compose: `/data`) | Store root: SQLite, originals, erase state, corpus ledger. Must not be group/other-writable. |
| `SAGABREAKER_FIXTURE` | `false` | Offline fixture provider: no network transport is constructed and any key is ignored. For demos/tests only. |
| `SAGABREAKER_LIVE_QUESTIONS` | `false` | Master switch for paid live questions. A key alone never enables paid submissions. |
| `SUBQ_API_KEY` | *(unset)* | SubQ Savant key. Secret; never commit, never logged (health reports only `provider: configured|fixture|disabled`). |
| `SAGABREAKER_PASSCODE` | *(unset)* | Passcode callers send as `X-Passcode` on question creation. Required with live questions. Secret. |
| `SAGABREAKER_RATES_NANOS` | *(unset = unpriced)* | `input,cached,output` nanodollars per token, or literal `free` only if the model is confirmed free for all three. Required for live questions; missing/invalid/all-zero blocks unpriced calls and fails startup when live questions are on. |
| `SAGABREAKER_PART_TOKENS` | `2000000` | Estimated size aimed at for one part of a text too long for a single call. Parts are cut at volume or chapter breaks, four at most. Questions only: a book this long gets no atlas. |
| `SAGABREAKER_CALL_TOKENS` | *(unset = Savant's 4M window and the 24 MiB request limit)* | Estimated request size above which a text is read in parts. Lower it only to test splitting with a small book. |
| `SAGABREAKER_RESEND_API_KEY` | *(unset = email sign-in disabled)* | Resend API key for sign-in codes. Secret; never commit or log. When `SAGABREAKER_RESEND_API_KEY_FILE` is set it wins (Keystone semantics). See “Email sign-in (T9.1)”. |
| `SAGABREAKER_RESEND_API_KEY_FILE` | *(unset)* | Path to a file holding the Resend key (container secret). The file is trimmed; an unreadable or empty file fails startup. |
| `SAGABREAKER_EMAIL_FROM` | `Sagabreaker <sign-in@send.nryn.dev>` | Sender for sign-in codes; an address or `Name <address>` on one line. Invalid values fail startup. The domain must be verified in Resend (shared with Keystone). |
| `SAGABREAKER_RESEND_API_BASE` | `https://api.resend.com` | Resend API base URL (tests point it at a fake Resend). |
| `SAGABREAKER_OPERATOR_EMAILS` | *(unset/empty = nobody is an operator)* | Comma-separated canonical emails allowed to publish their own uploads via `POST /works/{id}/publish` (T9.2). Entries are trimmed/NFC/lower-cased; a malformed entry fails startup. Publish requires an account session on this list — the passcode alone never qualifies. See “Operator publish (T9.2)” below. |
| `SAGABREAKER_LIVE_CHECK` | *(unset)* | One-off paid savant live check only (`docs/provider.md`); not a service setting. |
| `SAGABREAKER_PROXY` | `http://127.0.0.1:8080` | Vite dev-server proxy target only. |
| `SAGABREAKER_BIND` | `127.0.0.1:8080` | Compose only: host bind for the published port. |

Books up to 50 MB are accepted, as text or EPUB (an EPUB may expand to 100 MB).
Large ones take several times their size in memory, so up to three are received
at once, further ones get `503 busy`, and they are unpacked and stored one at a
time. Two 42 MB EPUBs and a 50 MB text sent together peaked at 701 MB. The
container limit is therefore 1 GB with `GOMEMLIMIT=850MiB`; at 512 MB two large
uploads stopped the service. Long books stay indexed in memory, 96 MB of text at
most, and erasing a work drops it.

Paid-feature gates default **OFF** (`deploy/.env.example`:
`SAGABREAKER_LIVE_QUESTIONS=false`, no key, no rates). With no
admission configured, paid POSTs answer `503 disabled` while
stored reads, uploads and erasure keep working.

Secrets live only in the operator's environment / `deploy/.env`
(git-ignored; `.env.example` holds placeholders). Check before
committing: no `sk-…` keys or real passcodes in tracked files.

There are **no budget-limit environment variables** (verified against
`internal/app.LoadSettings` and `internal/analysis`): the public
per-UTC-day cap defaults in code to USD 2 (`analysis.PublicDailyCap` when
`Limits.Public` is unset, which is how the app constructs admission),
the administrator allowance is unset/0 (administrator-billed calls
are disabled), and reader/work sub-limits are unset. Changing any
of these requires a code change and rebuild, not a `.env` edit.
Corpus precompute budgets are a per-run CLI flag (`-budget-nanos`),
not a service setting. The production values and rationale are in
“Production configuration (T8.3)” below.

### Email sign-in (T9.1)

Optional Resend one-time codes (`internal/httpapi/auth.go`, following
Keystone's `email.rs`): `POST /auth/email/start {email}` → generic
`200 {ok:true}` → `POST /auth/email/verify {email, code}` →
`200 {email}` + a 30-day `__Host-saga_account` session cookie;
`GET /auth/session` → `{email_enabled, account:{email}|null}`;
`POST /auth/logout` revokes the session. Codes are 6 digits, hashed
at rest bound to the browser's `__Host-saga_reader` flow cookie (legacy unprefixed names still read + rotated), single-use,
10-minute expiry, burned after 5 attempts; sends are rate-limited
(3/address/hour, 20 starts/IP/hour keyed by trusted-proxy client IP
— CF-Connecting-IP/rightmost XFF believed only from a private/
loopback peer, IPv6 collapsed to /64 — plus a 20/hour per-IP verify
throttle answering the same generic 401 without burning the code,
50/day server-wide — the Resend free quota is shared with Keystone,
and the counters are in-memory, so a restart resets them). Pending
codes carry no address (migration 0016) and expired codes/sessions
are swept opportunistically on start/sign-in. Every valid-shaped start answers the same
200 and stores a pending code (a random unmatchable hash when no
email goes out: disabled, capped, or a Resend failure), and the email
goes out in the background — failures log the Resend status only,
never the key, address or body. With no key configured email is
disabled: `/auth/session` reports `email_enabled:false` (the web UI
hides the sign-in form) and start still answers the generic 200 but
sends nothing. On first sign-in from a browser, that browser's
anonymous works/sessions/analyses/questions migrate to the account
in one transaction (see `store.MigrateAnonOwner`); a valid account
session satisfies the paid-route gate in place of the shared
passcode (server-side, through the same gate and its rate limits),
while the anonymous passcode flow is unchanged. Rotating the Resend
key follows “Rotating secrets” below; existing account sessions stay
valid across a key rotation (only new codes use the new key) and are
revoked only by sign-out or expiry.

### Operator publish (T9.2)

`SAGABREAKER_OPERATOR_EMAILS` lists the account emails allowed to
publish their own uploads (`POST /works/{id}/publish`, see
`docs/atlas-api.md` “Operator publish (T9.2)”): a signed-in
operator marks their own work public, idempotently; everyone else
gets the shared indistinguishable 404. To enable it on a host, put
the operator's sign-in email on that one line in
`/srv/sagabreaker/.env` and recreate the service — an empty value
is the safe default (nobody can publish) and is what
`deploy/.env.example` ships. Publishing flips only `works.public`:
it does not share the publisher's analyses (other readers
provision their own, T8.2), and erasure afterwards follows the
public-edition rule below — the publisher's DELETE removes only
their footprint and preserves the edition for other readers,
exactly like a corpus-imported public work.

## Run (Compose + Traefik)

```sh
cp deploy/.env.example deploy/.env    # edit privately
docker compose -f deploy/docker-compose.yml up -d --build
curl http://127.0.0.1:8080/healthz    # {"status":"ok","provider":"disabled"|"fixture"|"configured"}
```

Compose runs one service (`env_file` is `required: false`, so the
zero-config loopback defaults above run with no `.env` at all —
copy `.env.example` only to change gates/secrets): loopback host
bind by default, `sagabreaker-data` volume at `/data`, read-only rootfs (only
`/data` and a small `/tmp` tmpfs are writable), all capabilities
dropped, `no-new-privileges`, healthcheck, modest CPU/memory
limits, `restart: unless-stopped`. For public exposure put
Traefik in front — the service carries the reference labels
(commented) in `deploy/docker-compose.yml`: host rule,
`websecure` entrypoint, letsencrypt certresolver, port 8080;
join Traefik's network and drop the host `ports:` mapping
accordingly. Traefik itself is configured outside this repo.

Reload (browser) needs nothing: sessions and analyses are
server-side rows keyed by the `__Host-saga_reader` HttpOnly cookie; the
embedded UI is served from the binary with immutable caching
under `/assets/`.

## Health

| Route | Behaviour |
|---|---|
| `GET /healthz` | `200 {"status":"ok","provider":"disabled\|fixture\|configured"}` — provider is an enum only; no key, address or data path is exposed. Unauthenticated by design; safe for probes. |
| `GET /readyz` | Same as `/healthz`, except `503 draining` once shutdown begins (in-flight requests drain first, up to 10s). Docker/compose healthchecks probe this route. Unmatched API paths (`/works/{missing}`, `/healthz/`, …) answer the JSON `404 not_found`, never the SPA shell. |

A broken database fails startup before serving (the service
refuses to report healthy without usable persistence).

## Corpus import and precompute (operator flow)

`scripts/corpus` (also `sagabreaker-corpus` in the image) imports
**verified** editions from `corpus/manifest.json` as public works
and can precompute their whole-work overview so the atlas is
served from storage with no provider call.

```sh
# 1. Dry run (default: validates manifest + SHA-256 of local files,
#    prints provenance and a byte-based upper-bound estimate,
#    writes nothing, calls nobody):
go run ./scripts/corpus
SAGABREAKER_RATES_NANOS=10,2,30 go run ./scripts/corpus   # priced upper bounds
# in-container equivalents:
docker compose --profile corpus run --rm corpus -root /opt/corpus-root -data-dir /data

# 2a. Import only (no budget needed; makes no provider call):
go run ./scripts/corpus -execute -edition the-bell-book

# 2b. Import + fixture precompute (offline; only the-bell-book has
#     a fixture story spec, other editions fail the stage visibly):
docker compose --profile corpus run --rm corpus \
  -root /opt/corpus-root -data-dir /data -edition the-bell-book \
  -fixture -execute -precompute -budget-nanos 100000000

# 2c. Import + live precompute (explicit operator spend):
SUBQ_API_KEY=… SAGABREAKER_RATES_NANOS=input,cached,output \
  go run ./scripts/corpus -execute -precompute -budget-nanos <N>
```

Contract:

- **Verified only.** Manifest validation mirrors `corpus.Load`;
  a SHA-256 mismatch against `testdata/stories/<id>.txt` is a hard
  refusal, an unverified edition selected explicitly is refused,
  and unselected unverified editions are skipped.
- **Budget gate.** `-precompute` requires `-execute` **and**
  `-budget-nanos > 0`, checked before any write. The dry-run
  estimate prices `savant.Estimate`'s byte bound (whole-work
  overview request, output cap = `analysis.DefaultMaxOutputTokens`,
  32768 since the T8.6 remediation; the estimator imports the
  constant so it cannot drift from dispatch) at
  `max(input,cached)` per input token + output cap — the same
  upper bound `ReserveCharge` reserves. The priced upper bound
  is checked against the budget **before importing that
  edition**: an over-budget (or un-estimable/oversize) edition
  is refused unwritten — no work row, no ledger entry, no
  provider call. Editions are atomic per step within a run:
  earlier editions already done remain done when a later one is
  refused (the run then exits non-zero listing the failures).
  If **every** selected edition is refused, a preflight (from
  files + rates + ledger only) exits before the store is even
  opened, so the run literally writes nothing — no database
  skeleton, no ledger file (the ledger is also only saved when
  mutated). A dry run likewise writes nothing.
  The budget is the store's per-UTC-day public pool ceiling for
  the run, so charges already settled/held that day count toward
  it. Without a rate card a dry run reports `estimate_nanos=unpriced`
  and a live precompute is refused — prices are never invented.
  (Fixture runs price at the e2e fixture rates 10/2/30 and are
  labelled computed-fixture, not live charges.)
- **Resumable.** `<data-dir>/corpus-ledger.json` (mode 0600, in
  the data directory so backups carry it) records per edition:
  SHA-256, provenance/title, owner, work/analysis/session IDs,
  precompute state and errors. Re-runs skip imported editions
  whose ledger checksum matches and whose work still exists, and
  skip precomputed editions whose analysis still has a committed
  stage. A changed checksum or a different `-owner` is a hard
  refusal (no silent duplicate public copies). If the ledger
  file itself is lost, the next run looks the edition up by
  SHA-256 (`store.PublicEditionByHash`) and **adopts** the
  existing public work into a fresh ledger entry instead of
  creating a duplicate (a different `-owner` still refuses).
  The remaining narrow crash window is only inside a single
  edition step (work row created, ledger not yet written); the
  adoption lookup closes it on the next run.
- **Concurrency.** Stop the main service before running corpus
  against its data directory (`docker compose stop sagabreaker`
  first, as in the compose `corpus` profile comments and the
  smoke test): corpus opens the same SQLite database, and
  stop-first is the tested/documented mode. The compose `corpus`
  service has the same hardening as the main service
  (read-only rootfs, dropped capabilities, tmpfs `/tmp`,
  `no-new-privileges`); only `/data` is writable.
- **Provider modes.** `-fixture` (or `SAGABREAKER_FIXTURE=true`)
  constructs no network transport and ignores any key, exactly
  like the service. Live mode requires `SUBQ_API_KEY` in the
  environment (never printed) plus a priced rate card or the
  explicit `free` card.
- **Stored atlas sharing.** Precompute runs the whole-work
  overview as the publisher owner; for public editions the stage
  is shared (`OwnerScopeFor` → `public`), so another reader's
  overview run for their own analysis replays it from the stage
  cache with **no provider call** (`cache_hit=true`). Caveat
  (pre-existing, `docs/atlas-api.md`): analysis provisioning is
  not an HTTP operation yet, so HTTP atlas reads need a
  caller-owned analysis. The smoke test provisions the demo
  analysis under the demo reader's cookie-derived owner
  (`reader-<sha256(cookie)>`, see `deploy/smoke.sh`) and then
  serves the stored atlas over HTTP across restarts/restores.
  Removing a public edition itself is an operator action on the
  data volume; `DELETE /works/{id}` only erases the caller's
  footprint on it (next section).

## Illustrations drawing style and live comparison (T9.24)

The illustrations stage draws chapter/part scenes and character
portraits as SVG (`docs/atlas-api.md`). T9.24 makes the drawings
richer: the prompt asks for layered background/middle ground/
foreground, linear gradients for light and shadow, one named 6–8
colour palette across the book, posture and costume from the quoted
passage, one 320×200 canvas with a light parchment background
standard, and a 4–16 KB budget per drawing. Each call now draws
**five** units (was ten), so a reply has room for them.

**Reasoning effort.** `savant.Request.ReasoningEffort` sets the
provider's `reasoning.effort`; empty means `low` (every other stage)
and the illustrations stage alone asks for `medium`
(`atlas.IllustrationsReasoningEffort`), carried through
`analysis.Spec.ReasoningEffort`. Cost visibility is unchanged in
shape: reasoning is part of the output tokens the provider reports
(`Usage.Reasoning`, included in `output`), the request is still
bounded by the stage's output cap, and the reservation still prices
that cap. The settled charge shows the actual reasoning spend.

**Offline comparison harness** (no provider call):

```sh
# Renders old vs new request bodies (old prompt from git HEAD unless
# -old names a file) and cleans any SVG directories given.
go run ./scripts/illustrations-compare \
  -old-svg /tmp/sb-test-report/svg \
  -new-svg /tmp/sb-t924/svg \
  -write-bodies /tmp/sb-t924/requests
```

It prints prompt and request-body sizes, the reasoning effort in each
body, which style directives each prompt carries, and per-file cleaned
SVG stats (bytes, elements, gradients, groups, paths, colours, how many
drawings fall in 4–16 KB). `-new-svg` stays empty until the live run.

**Live side-by-side (owner; spends provider money).** The illustrations
stage runs in the whole-book chain after the overview
(`extraStageOrder`, `internal/httpapi/provision.go`), so opening the
book as a whole-book reading starts it; no throwaway wiring is needed.
`atlas.Service.RunIllustrations` can still be called from a Go harness
for a single stage.

1. Import and precompute the book's overview (stop the service first,
   as the corpus contract above requires):

   ```sh
   SUBQ_API_KEY=… SAGABREAKER_RATES_NANOS=input,cached,output \
     go run ./scripts/corpus -execute -precompute \
       -edition a-christmas-carol -budget-nanos <N>
   ```

2. Open the book as a reader and let the chain run the illustrations
   stage for that book's analysis and whole-book session. A
   reader-provisioned analysis for the same public edition replays the
   overview from the shared stage cache at no provider call. (The chain
   also runs the scenes, beats and continuity stages at their own cost;
   `RunIllustrations` from a harness runs only the drawings.)

3. Where the SVGs land: the `illustrations` table in
   `<data-dir>/sagabreaker/sagabreaker.db` (whole-book rows have
   `through_chapter = 0`), also served by
   `GET …/atlas/illustrations?analysis_id=…`. Dump them with:

   ```sh
   mkdir -p /tmp/sb-t924/svg
   sqlite3 -noheader <data-dir>/sagabreaker/sagabreaker.db \
     "select stable_id,hex(svg) from illustrations where through_chapter=0 and analysis_id='<analysis-id>'" |
   while IFS='|' read -r id hex; do printf '%s' "$hex" | xxd -r -p > "/tmp/sb-t924/svg/$id.svg"; done
   ```

4. Compare with the harness above. Look at: per-drawing cleaned bytes
   against 4–16 KB (the pre-T9.24 Carol samples were 0.6–1.0 KB),
   gradients and layer groups, the same palette across chapters, no
   dark/light flip between adjacent scenes, posture/costume matching
   each caption and quote, and the stage's evidence counts plus
   reported output/reasoning tokens. Record calls and tokens for the
   comparison, as the issue asks.

## Provider outage and budget exhaustion

Observed behaviour (from `internal/savant`, `internal/analysis`,
`internal/store/charges.go`; see also `docs/provider.md`):

- **HTTP 429 (rate limited).** Documented as uncharged. Admission
  resolves the reservation at zero (no pending hold is left) and
  the stage fails as retryable `failed` — no automatic replay
  (the app/corpus admission forces provider retries to 0; the
  `savant` client's ≤2 retries exist only up to that layer and
  only for uncharged 429s). Wait and retry deliberately with a
  fresh idempotency key; a retried POST after a 429 that created
  nothing still owns its key.
- **HTTP 5xx / transport loss / malformed or usage-less reply.**
  The outcome is unconfirmed: a charge row is kept **pending**
  (request/response IDs recorded when available), the stage is
  reported `uncertain`, and it is **never silently replayed** —
  re-dispatching could double-charge. Reconcile against provider
  usage records first; only then resolve the pending charge.
  A capped output can still have incurred charges; narrower
  follow-ups reserve separately.
  For a lost connection, the service log (`provider call outcome
  unknown`) and the stage's `error` column give the phase, error
  class and timings; see
  [T9.14](#long-extraction-cutoff-t914-98) for how to read them.
- **Budget exhaustion.** `ReserveCharge` checks the day pool
  (public/reader/work/admin limits) and the priced upper bound
  *before* dispatch and refuses with `ErrOverBudget` — no
  provider call is made and no charge row is inserted for the
  refused attempt. Paid POSTs then fail (stages `failed`,
  questions unavailable/busy) while all stored reads — atlas,
  recap snapshots, source, questions already answered — keep
  serving with zero inference. Raising the daily limit or
  waiting for the next UTC day restores paid work; stored links
  are unaffected either way.
- **Provider down entirely.** Same split: new paid work fails
  or goes `uncertain` as above; browsing stored atlases,
  opening public editions and fixture mode are unaffected.
  `/healthz` keeps answering (it makes no provider call).

## Backup and restore

Back up the **whole data directory as one set** — database, WAL
sidecars (`sagabreaker.db-wal`/`-shm` when present), originals,
erase ledger state and `corpus-ledger.json`:

```sh
deploy/backup.sh [archive.tgz]          # stop → tar to temp → atomic mv → start
deploy/restore.sh [--force] archive.tgz # preflight → stop → staged swap → start
```

The scripts stop the service first so the copy is a frozen,
consistent set (never copy a live `.db` without its sidecars;
the image has no `sqlite3` CLI — stop-copy-start is the
supported mechanism), and a trap restarts the service on every
exit path after it stops. `backup.sh` writes its tarball to a
temp file in the target directory and atomically `mv`s it into
place only on success — a failed backup never truncates an
existing archive. `restore.sh` preflights **before touching the
volume or service**: the archive must pass `tar tzf`, every
entry must live under the top-level `data/` tree, a staged
extraction must contain `data/sagabreaker/sagabreaker.db`, and a
non-empty current volume requires explicit `--force` (otherwise
it refuses with the service untouched). The swap then
re-extracts into an in-volume staging directory, re-verifies
the database marker, and only then replaces the old contents —
so a corrupt or wrong-layout archive never destroys live data,
and file modes/ownership are restored faithfully (e.g.
`data/sagabreaker/` mode 0700, which the store requires).
Restore preserves every public work/analysis ID in the backup —
public links survive reload, restart and restore unchanged.
Manual equivalent: stop, tar the mounted volume directory,
start; restore by unpacking into an empty `/data` (mode 0700,
owned by uid 10001) while stopped.

Treat backups as sensitive as the live volume (they contain
private originals). **An erase is undone by restoring a
pre-erase backup** — expire old backups on the same schedule you
would the data itself.

## Upgrade

1. Back up (above).
2. Production: build with `deploy/build-image.sh <tag>`, copy the image
   over (`docker save` / `docker load`), tag it `sagabreaker:local` there,
   and run `docker compose up -d --no-build --force-recreate` with both
   Compose files. Elsewhere: `docker compose up -d --build`, which takes the
   PostHog token from `deploy/.env`, or rebuild the bare binary.
3. Migrations run automatically at startup
   (`sqlite.Migrate` in `store.Open`); check `/readyz`.

Downgrades are not migration-safe by construction: restore the
pre-upgrade backup instead of running an older binary against a
newer schema.

## Erasure interaction

`DELETE /works/{work}` (owner cookie only) erases a private book
whole, or only the caller's footprint on a public edition —
analyses, sessions, questions and caller-scoped cache keys —
while the edition and other readers remain (`docs/privacy-erase.md`).
A work an operator published from their own upload (T9.2) follows
the same public-edition rule: the publisher's erasure removes
only their footprint and preserves the edition and its blob for
every other reader.
Erasure is resumable across restarts (persisted ledger; startup
replays incomplete operations before serving) and access stays
revoked throughout. Corpus precompute artifacts for a public
edition are shared corpus data and survive a caller's erase, by
design. Provider-side retention is out of scope (provider
policy).

## Verification evidence (T6.3)

All steps below were executed in the development container on
2026-12-13; **no live provider call was made and no credential
was used** (`SUBQ_API_KEY` unset throughout; fixture transport
has no network path). IDs are per-run random; shapes and codes
are the reproducible part.

1. **Unit/integration tests** — `go test ./...` passes, including
   new `internal/app` static-serving tests (app shell, SPA
   fallback, missing-asset 404, health/API precedence, and
   `TestAPIPathsNeverFallBackToShell`: `/works/{missing}`,
   `/healthz/`, `/jobs/…` all answer JSON `404 not_found`, never
   the shell), `internal/store` `PublicEditionByHash`, and
   `scripts/corpus` tests (dry-run unpriced/priced writes
   nothing, SHA-256 mismatch refusal, unverified refusal,
   budget/live-gate refusals before any write, **budget=1
   precompute leaves no work row and no ledger entry**, mixed
   two-edition run where Bell completes and over-budget Scarlet
   is refused unwritten, **ledger-loss adoption reuses the same
   work ID** and refuses under a different owner, import resume,
   fixture precompute + resume skipping). `go vet ./...` clean;
   web `npm run check` (0 errors), `npm test` (143 passed),
   `npm run build` pass. (Remediation re-run 2026-12-13.)
2. **Dry-run estimates** (`go run ./scripts/corpus`, rates
   `10,2,30`): Bell Book `input_upper_bound_tokens=8432
   estimate_nanos=330080`; A Study in Scarlet
   `input_upper_bound_tokens=259401 estimate_nanos=2839770`;
   total `3169850` nanos upper bound for one whole-work overview
   per edition at those illustrative rates. Unpriced without
   rates: `estimate_nanos=unpriced`, no files written.
3. **Binary smoke** (`deploy/smoke.sh <binary>`, binary built
   with real `web/dist` copied into `internal/app/dist/`, run
   from an empty temp directory with no `web/` and no key):
   `GET /healthz → {"provider":"fixture","status":"ok"}`,
   embedded `assets/index-*.js` served, private upload as
   reader A, corpus fixture precompute
   (`imported work_id=…`, `precomputed … characters=3
   provider_mode=fixture`), stored atlas `GET` returns Mina,
   reader B gets `404` on A's private book and A's analysis
   but opens the public edition, second restart and
   restore-from-stopped-copy both serve the same
   work/analysis IDs. Ends `SMOKE OK`. Remediation hardening:
   the script spawns the binary via subshell `exec` (so `$!` is
   the binary pid), verifies `/proc/<pid>/cmdline` and the
   `ss -ltnp` listener owner at start, refuses a busy port
   before start, and `stop()` asserts the pid is dead **and**
   the port closed (loud failure otherwise, trap cleanup on any
   exit). Corrected full run 2026-12-13 printed
   `stopped pid … (dead, port 18084 closed)` at every stop and
   `SMOKE OK`; post-run `ps` showed no `sagabreaker-smoke`
   orphan and `ss` showed no listener on the port.
4. **Docker image** — `docker build` succeeds (digest-pinned
   `node:22-alpine`, `golang:1.27-alpine`, `alpine:3.22`);
   container reports `(healthy)` under the `/readyz`
   healthcheck, `uid=10001(sagabreaker)`, serves `/healthz` +
   `/readyz`, embedded UI and uploads. In-image corpus:
   `sagabreaker-corpus … -fixture -execute -precompute` against
   the container volume, then the restarted container serves
   the stored atlas (`"name":"Mina"`, whole-work) over HTTP.
5. **Compose + backup/restore (remediation re-run, unique
   project `t63remed1`, port 18083, no `.env`)** —
   `docker compose config -q` passes with zero-config defaults
   (`env_file required: false`); `up -d` serves
   `{"provider":"disabled","status":"ok"}` on `/readyz`.
   `backup.sh` produced a tarball containing `data/…` (db +
   originals, modes `700 data/sagabreaker`, `755 originals`
   preserved). After uploading a second book: restore without
   `--force` refused (`current volume is non-empty…`, exit 1,
   second book still opens `200`, service untouched); restore
   `--force` rolled the volume back (pre-backup work `200`,
   post-backup work `404`, `/data` modes `700/700/755` as
   archived). Corrupt garbage, truncated, wrong-layout
   (`file.txt` at top level) and no-database (`data/junk.txt`)
   archives were each refused at preflight with the live work
   still opening `200` afterwards. Backup atomicity: with a
   `docker` shim injecting a tar failure, the pre-existing
   target archive kept its sentinel content byte-for-byte, no
   temp file remained, and the trap restarted the service
   (`/readyz` ok immediately after). The hardened compose
   `corpus` profile (read-only rootfs et al.) was also run
   stop-first against its volume: fixture import + precompute
   succeeded (`characters=3`) and the restarted service
   answered `/readyz` ok.
6. **CI** — `.github/workflows/ci.yml` runs `go vet`/`go test`,
   web check/test/build (node cache) and a no-push `docker
   build` on push/PR. (Workflow execution itself is GitHub-side;
   every step's commands were run locally above.)

Not verified here: live precompute and live questions (require
an owner-supplied key, rates and budget approval), and Traefik
routing with a real Traefik instance (labels are reference
configuration; compose config validation only).

## Limitations

- Analysis provisioning is not an HTTP operation (see
  `docs/atlas-api.md`); a judge browsing a clean deployment uses
  the bundled fixture books and uploads today, while precomputed
  public stages are shared and replayed with no provider call
  once an analysis exists for the reader.
- Fixture precompute covers only `the-bell-book` (the e2e story
  spec); other editions need live precompute or a real stage run.
- The corpus ledger crash window (work created, ledger not yet
  written within one edition step) is closed on the next run by
  SHA-256 adoption (`PublicEditionByHash`); the ledger-owner and
  checksum guards make the remaining paths refuse loudly
  instead of duplicating.
- One process owns the data directory at a time (single SQLite
  service); scale-out is out of scope for this deployment shape.

## Production audit (T8.1)

Read-only inventory taken 2026-12-13 (issue #59). No host, Docker or
DNS state was changed. Evidence below is sanitized: public hostnames
and service shapes only — no origin address, internal addresses,
credentials, private-key material or config dumps.

- **Target.** The production VPS `foleyflow`: an Ubuntu host already
  serving the sibling `nryn.dev` subdomains below behind Cloudflare.
  It is the origin behind the existing proxied `nryn.dev` records
  (this document deliberately does not record the origin address —
  the repository may go public). The operator workstation
  (`cachyos-x8664`, CachyOS) is a development box only: no Traefik,
  not the target.
- **Operator access.** SSH as root with the operator's Ed25519 key
  held on the operator workstation (`PermitRootLogin
  prohibit-password`, publickey on). There is no non-root human
  account and the `docker` group is empty, so all Docker work is
  root-only today. T8.3 should add a non-root deploy user (sudo +
  docker group) and prefer key-only SSH before first deploy.
- **Deployment path.** `/srv/sagabreaker`, matching the sibling app
  layout (`/srv/<app>/` holds app checkouts/data; `/opt/<app>/`
  holds infrastructure such as Traefik). The path is currently
  free — no Sagabreaker container, image, volume or directory
  exists on the host. `deploy/docker-compose.yml` pins the project
  name (`name: sagabreaker`), so the data volume is always
  `sagabreaker_sagabreaker-data` (the `sagabreaker-data` volume,
  project-prefixed by Compose) regardless of invocation directory
  or `-f` path — verified by `docker compose config` from both the
  repo root (`-f deploy/docker-compose.yml`) and `deploy/`
  (plain); without the pin the default project would be the
  compose file's directory (`deploy`).
- **Storage capacity.** 38 GiB disk, 30 GiB free (17% used). Docker
  images 2.5 GiB (1.4 GiB reclaimable), volumes 15 MiB total. A
  Sagabreaker image plus SQLite/originals volume is trivial against
  this headroom; back the whole volume up as one set (above).
- **Network.** Join the existing **`proxy`** Docker bridge network
  (verified: Traefik and every sibling container are attached; it
  is Traefik's configured provider network). The backend port
  (`8080`) stays private to that network — siblings publish no host
  ports except Traefik's 80/443, and Sagabreaker must not either
  (drop the Compose `ports:` mapping when fronted, per “Run”
  above).
- **Rollback owner.** The operator (repository owner): stop the
  Compose project and remove its Traefik labels/reverse routing;
  retain the data volume for restore. Traefik itself needs no
  edit — routers are discovered from container labels.
- **Blockers/risks.** None blocking. Watch items for T8.3–T8.5:
  (1) RAM is 3.7 GiB with **no swap** and sibling limits sum above
  RAM on paper (actual use is low — § inventory); Sagabreaker's
  Compose limits (512 MiB / 1 CPU, 128 MiB reservation) fit, but
  monitor under shared load and consider swap.
  (2) No host port conflict: listeners are only 22/80/443 (80/443
  are Traefik's).
  (3) Root-only operations until a deploy user exists; SSH still
  permits password auth and there is no fail2ban — harden in T8.3
  scope, not by audit.
  (4) Cloudflare zone SSL is currently **Full** (not Full Strict):
  Full Strict would validate Traefik's Let's Encrypt origin
  certificate and is viable for this host, but it is a zone-wide
  setting affecting every proxied record (Pages/tunnel origins
  included), so treat any change as a separate, verified decision
  rather than a Sagabreaker prerequisite.
  (5) Recommend a **proxied** `A` record for
  `sagabreaker.nryn.dev` (Auto TTL) exactly like the sibling VPS
  records: hides the origin, keeps caching/protection, and
  matches the proven Traefik + DNS-01 path. DNS-only would expose
  the origin address for no benefit here.

### Sanitized inventory (evidence)

Host: Ubuntu 26.04.1 LTS (KVM, Hetzner vServer), 2 vCPU (Intel
Xeon Skylake), 3.7 GiB RAM (~1.0 GiB used, ~2.7 GiB available, no
swap), load near zero at audit time. Docker server 29.1.3,
Compose 2.40.3 (`docker.service` enabled/active; no custom
`daemon.json`). Firewall `ufw` active, default deny incoming;
allowed: 22/tcp, 80/tcp, 443/tcp (v4+v6). Host listeners: SSH 22,
Traefik 80/443, local resolver/containerd only.

Containers (name, Traefik router host → backend port; only
Traefik publishes host ports, all backends are `proxy`-only):

| Container | Image (short) | Router host | Backend |
|---|---|---|---|
| `traefik` | `traefik:v3` | — (entrypoint) | 80/443 host |
| `ripple-ripple-1` | `ripple@sha256:…` | `ripple.nryn.dev` | 8080 |
| `keystone` | `ghcr.io/nrynss/keystone@sha256:…` | `keystone.nryn.dev` | 7878 |
| `kindread` | `ghcr.io/nrynss/kindread@sha256:…` | `kindread.nryn.dev`, `aiville.nryn.dev` | 8080 |
| `serp-relay` | `caddy:2-alpine` | `serp.nryn.dev` | 8080 |
| `beforeyes` | `before-yes:…` | `beforeyes.nryn.dev` | 8080 |
| `reprise` | `ghcr.io/nrynss/reprise@sha256:…` | `reprise.nryn.dev` | 8080 |
| `thutapi` | `ghcr.io/nrynss/thutapi@sha256:…` | `thutapi.nryn.dev` | 8080 |

Sibling label pattern (verified on every router): `traefik.enable=true`,
router `Host(\`<name>.nryn.dev\`)`, entrypoints `websecure`,
`tls.certresolver=letsencrypt`, service port as above. All sibling
containers are attached only to the `proxy` network, which Traefik
uses as its provider-default network; an explicit
`traefik.docker.network=proxy` label is present only on `ripple`
(the rest inherit the provider default). No `sagabreaker` router
exists — the name is free.

Traefik (structure only; host static config mounted read-only,
ACME storage separate and mode-0600 — never copy it):
entrypoints `web` (:80, redirecting to `websecure`) and
`websecure` (:443); one resolver **`letsencrypt`** (ACME,
Cloudflare DNS-01, resolver storage on the host under the Traefik
directory); Docker provider with `exposedByDefault: false` and
default network `proxy` (explicit router labels required —
Sagabreaker must carry them and attach to `proxy`); Docker socket
mounted read-only; access log on.
The commented reference labels in `deploy/docker-compose.yml`
already match this verified shape (resolver `letsencrypt`, port
8080) — T8.3 only substitutes the real hostname and joins
`proxy` as an external network.

Cloudflare zone `nryn.dev` (read-only API audit, 31 records):
**no `sagabreaker.nryn.dev` record and no wildcard** — the name is
unassigned in DNS and publicly NXDOMAIN-equivalent (no answer).
Sibling VPS hostnames above are `A` records with `proxied=true`,
Auto TTL, pointing at the same origin. Zone SSL mode is `full`
(see risks). Proposed record for T8.4:
`sagabreaker.nryn.dev A proxied=true (Auto TTL) → same origin`,
after which Traefik's existing `letsencrypt` DNS-01 resolver
issues the origin certificate with no new credentials.

Sibling deployment shapes vary (one Compose project under
`/srv/ripple/`, the rest long-running containers with bind/volume
data under `/srv/<app>/` or `/opt/<app>/`); Sagabreaker's Compose
shape fits the `/srv/<app>/` precedent. Actual sibling memory use
at audit time totaled ~0.6 GiB across all eight containers
(largest single limit 1.5 GiB, actual ~21 MiB), i.e. comfortable
headroom for one more 512 MiB-capped service on this host.

## Production configuration (T8.3)

Prepared 2026-12-13 (issue #61) on the VPS `foleyflow` (see the T8.1
audit above; this document deliberately never records the origin
address). This task preps the host only: **no Sagabreaker container
runs yet** — the checkout/deploy is T8.5, DNS/Traefik routing is
T8.4, and live validation is T8.6. No secret values appear here.

### Runtime identity and operator access

- `sagabreaker` — a system user (uid 995, gid 983) with home
  `/srv/sagabreaker` and shell `/usr/sbin/nologin`. It owns the
  checkout directory and the secrets file, and nothing else. It is
  deliberately **not** in the `docker` group (`groups=983(sagabreaker)`
  only): a runtime identity never needs the Docker daemon — root
  operates Compose, and the container itself runs as the image user
  uid 10001, a distinct identity from this host account. (A
  `docker`-group membership added during initial provisioning was
  removed before first deploy; do not re-add it for this account.)
- Operator access is unchanged: SSH as root with the operator
  workstation's Ed25519 key (`PermitRootLogin prohibit-password`).
  **Decision vs. the T8.1 recommendation:** T8.3 deliberately did
  *not* create a second login account. One runtime identity plus
  the existing key-only root operator is the complete access model
  for T8.3; creating a non-root `deploy` user (sudo + docker group)
  and disabling SSH password authentication and root login are
  tracked follow-ups (they need a verified key login for the new
  account first, and must not be improvised during provisioning —
  T8.3 changed no `sshd` settings). Until then, only root and the
  `sagabreaker` account can read private configuration, and root
  alone operates Compose. The host `docker` group has no members,
  so no non-root host account has Docker access. (The future
  `deploy` operator account, if created, is the one that would
  receive sudo + `docker` group membership — as an operator, not
  as the runtime identity.)

### Persistent storage

- `/srv/sagabreaker/` — checkout placeholder directory, owned
  `sagabreaker:sagabreaker`, mode `0750` (stricter than the
  root-owned `0755` sibling directories because it holds the
  secrets file). At handoff it contains only `.env`; the repo
  checkout lands here in T8.5.
- Docker volume **`sagabreaker_sagabreaker-data`** (local driver),
  pre-created with labels `project=sagabreaker`, `app=sagabreaker`.
  Compose's project name is pinned (`name: sagabreaker` in
  `deploy/docker-compose.yml`), so the deployed service reuses
  exactly this volume mounted at `/data` regardless of invocation
  directory.
- The volume root was initialized to uid 10001 : gid 10001, mode
  `0700`, mirroring the image's `/data` (`Dockerfile`). That makes
  the empty volume writable by the image user on first mount and
  satisfies the store's checks (data root must not be
  group/other-writable; the `sagabreaker/` subdirectory is created
  mode `0700` by the store itself). The volume survives container
  recreation and removal; only an explicit `docker volume rm`
  destroys it. Back it up whole and stopped via `deploy/backup.sh`
  (see “Backup and restore”).

### Secrets and settings file

Canonical production file: **`/srv/sagabreaker/.env`**, owner
`sagabreaker:sagabreaker`, mode `0600`, exactly seven lines — only
the variables the binary actually reads
(`internal/app.LoadSettings` / `questions.go`), enumerated here in
full:

| Variable | Production value |
|---|---|
| `SAGABREAKER_ADDR` | `0.0.0.0:8080` (also pinned by Compose `environment:` and the image; container-internal only — production publishes no host port, Traefik reaches it over the `proxy` network) |
| `SAGABREAKER_DATA_DIR` | `/data` (likewise pinned by Compose/image) |
| `SAGABREAKER_FIXTURE` | `false` |
| `SAGABREAKER_LIVE_QUESTIONS` | `true` (**decision**, below) |
| `SUBQ_API_KEY` | set (operator's SubQ Savant key) |
| `SAGABREAKER_PASSCODE` | set (64 hex chars, generated on the host) |
| `SAGABREAKER_RATES_NANOS` | `100,10,500` since 2026-12-25 (`free` before), see [Savant prices](#savant-prices) |

Compose-only `SAGABREAKER_BIND` is intentionally **absent** from
the production file: it is not read by the binary, and the
production shape drops the host port mapping (T8.5). It remains in
`deploy/.env.example` for the local loopback flow. Likewise
`SAGABREAKER_LIVE_CHECK` (one-off test opt-in) and
`SAGABREAKER_PROXY` (Vite dev proxy) are not service settings and
are excluded. `deploy/.env.example` now lists all seven service
variables plus `SAGABREAKER_BIND`, with placeholders only.

**How the secrets got there (no value was printed, logged or
committed):** the SubQ key was piped from the operator
workstation's keyring (`secret-tool lookup service aiville key
savant-api-key`) over SSH stdin directly into a server-side script
that wrote the file; verification was by length (40) and SHA-256
fingerprint-prefix match computed independently at both ends
(values never printed). The passcode was generated on the host
with `openssl rand -hex 32` and written server-side; only its
length (64) is recorded anywhere. The temporary values existed
only in the provisioning processes' memory.

**Live-gate decision.** `SAGABREAKER_LIVE_QUESTIONS=true` was set
deliberately, together with explicit `SAGABREAKER_RATES_NANOS=free`
(SubQ Savant free-tier decision per the T3.2 design), because T8.6
live validation is imminent and the operator (root SSH) is the
only party who can read the passcode required on question POSTs.
Consequences to understand before T8.5/T8.6:

- `free` is accepted only as a complete set: live on **plus** key
  **plus** passcode **plus** the literal `free` card
  (`store.NewFreeRates` for the configured Savant model). Rates
  without live-on are ignored; a key alone never enables dispatch.
- With free rates the local price estimate for every reservation
  is 0, so the hardcoded daily public cap (below) never binds:
  pacing (6/minute, 4 admission slots) is the only local brake.
  Watch provider-side billing/usage during T8.6.
- **Disable immediately** if the model stops being free or live
  behaviour is unwanted: as root, set `SAGABREAKER_LIVE_QUESTIONS=false`
  in `/srv/sagabreaker/.env` (or remove the key/passcode/rates
  lines), then recreate the container (`docker compose up -d
  --force-recreate sagabreaker` from the checkout). Stored reads
  keep working; paid POSTs answer `503 disabled`. `.env` edits
  have no effect on a running container until recreation.

**Budgets (no env vars exist).** `internal/app` constructs
admission without limits, so `analysis.NewAdmission` defaults the
public pool to USD 2 per UTC day (`PublicDailyCap`); reader/work
sub-limits are unset and the administrator allowance is 0, which
`store.ReserveCharge` treats as “admin-billed calls disabled”.
There is no `.env` knob for any of these — changing them is a code
change plus rebuild. Corpus precompute spend is governed per run
by the operator's `-budget-nanos` flag, not by this file.

### Savant prices

SubQ charges for Savant 1.4: USD 0.10 per 1M input tokens, 0.01 for cached
input and 0.50 for output. In nanodollars per token that is

```
SAGABREAKER_RATES_NANOS=100,10,500
```

Under `free` every call counts as 0, so the USD 2 daily cap stops nothing and
only the SubQ credit balance limits spending. With these prices the cap works.

What to expect:

- Each call reserves its worst case first and is corrected when it finishes. A
  question on the Mahabharata reserves about USD 0.41. A second one asked at
  the same time waits its turn, and is refused only if too little of the day's
  cap is left by then.
- An uncached question on the Mahabharata really costs about USD 0.37, so
  about five use up a day. Repeat questions reuse SubQ's cache and cost a few cents.
- Past the cap, Ask, recaps, chapter detail and new atlases stop until 00:00
  UTC. Stored books and atlases keep working.
- A call with an unknown outcome keeps its reservation for the rest of the day.
- Rows already recorded keep the prices they were made with.

To switch, on the host as root: set the line in `/srv/sagabreaker/.env`, then
from `/srv/sagabreaker` recreate the container while no Savant call is running:

```sh
docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.prod.yml \
  up -d --force-recreate sagabreaker
```

No new image is needed. To check, ask one question and confirm its
`inference_charges` row has a non-zero `actual`. To stop spending, set
`SAGABREAKER_LIVE_QUESTIONS=false` and recreate again. Do not go back to `free`
while SubQ charges: the cap would stop working. When the model or its price
changes, update this line too.

Calls made under `free` earlier the same UTC day stay at 0, so on the day of a
switch real spending can pass the cap by that much.

**Wiring into Compose (T8.5).** Compose resolves the service
`env_file: .env` against `deploy/` (the project directory when
invoked as `-f deploy/docker-compose.yml` from the checkout root;
verified with `docker compose config`). The canonical host file
therefore bridges as a symlink at checkout time, in absolute-path
form (the canonical host layout; the checkout root is
`/srv/sagabreaker`):

```sh
ln -s /srv/sagabreaker/.env /srv/sagabreaker/deploy/.env
```

(The name is git-ignored and `.dockerignore` excludes `.env`, so
the secret cannot enter version control or the image build
context; the Dockerfile copies only named directories.) Do not
copy the file — a symlink keeps exactly one secret copy.

**Verify the wiring before starting the service (mandatory in
T8.5).** Because the service `env_file` is `required: false`, a
missing or dangling `deploy/.env` symlink does **not** error:
Compose silently supplies zero env vars and the service would run
with `provider=disabled` — fail-closed, but misleading. After
linking, prove the file is actually loaded, without printing
secret values into logs (raw `docker compose config` output
contains them; run checks in a private host terminal or mask):

```sh
# 1. The five env_file-only keys must be listed (ADDR/DATA_DIR are
#    pinned by Compose environment: so they appear either way):
docker compose -f deploy/docker-compose.yml config 2>/dev/null \
  | grep -E '^[[:space:]]+(SAGABREAKER_|SUBQ_)[A-Z_]+:' \
  | sed -E 's/^([[:space:]]*[A-Z_]+):.*/\1: <set>/'
#    expect: SAGABREAKER_FIXTURE, SAGABREAKER_LIVE_QUESTIONS,
#    SAGABREAKER_RATES_NANOS, SUBQ_API_KEY, SAGABREAKER_PASSCODE
# 2. After start, health must report the key reached the container
#    (production shape publishes no host port — check in-container):
docker compose -f deploy/docker-compose.yml exec sagabreaker \
  wget -qO- http://127.0.0.1:8080/healthz   # expect provider=configured
```

If both checks show `disabled`/missing keys, suspect the symlink
first (`ls -l deploy/.env`, `readlink deploy/.env`) — a dangling
link target looks exactly like “no configuration”, never like an
error.

### Rotating secrets

All rotations are: edit `/srv/sagabreaker/.env` as root (file stays
`0600 sagabreaker:sagabreaker`), then `docker compose up -d
--force-recreate sagabreaker` from the checkout, then confirm
`/healthz` still reports only the provider enum
(`configured|fixture|disabled`) — never any value.

- **SubQ key:** create the new key provider-side, update the
  workstation keyring entry, pipe it over SSH stdin into a
  server-side rewrite of the `SUBQ_API_KEY=` line (same method as
  provisioning; never type/echo the value), recreate, then revoke
  the old key provider-side.
- **Passcode:** run on the host over SSH (value never leaves the
  host or appears in local logs):
  `p=$(openssl rand -hex 32); sed -i "s/^SAGABREAKER_PASSCODE=.*/SAGABREAKER_PASSCODE=$p/" /srv/sagabreaker/.env; unset p`
  **Then assert the rotation actually happened, server-side,
  before recreating:** `grep -c '^SAGABREAKER_PASSCODE=' /srv/sagabreaker/.env`
  must print `1` and
  `awk -F= '/^SAGABREAKER_PASSCODE=/{print length($2)}' /srv/sagabreaker/.env`
  must print `64` (line count and length only — never the value).
  Health cannot detect a no-op `sed` (e.g. a missing/renamed line
  would leave the old passcode in force while `/healthz` still
  reports `configured`), so this check is the rotation proof; if
  it fails, stop and fix the file instead of recreating. Then
  recreate and hand the new passcode to authorized callers over a
  private channel. The old passcode stops working at recreation. To retrieve the current passcode for T8.6, root
  reads the file on the host over SSH — operator-side only, never
  in chat, tickets or the repo.
- **Rates/gates:** edit the non-secret lines directly; the same
  fail-closed rules in the next section apply.
- **Resend key:** pipe the new key over SSH stdin into a server-side
  rewrite of the `SAGABREAKER_RESEND_API_KEY=` line (never printed;
  verify by line count + length or a SHA-256 fingerprint prefix
  only), recreate, then confirm `GET /auth/session` reports
  `email_enabled:true` via the edge. Existing account sessions are
  unaffected; revoke the old key provider-side afterwards.

### Missing-settings behaviour (verified)

Partial live configuration fails closed, never dispatches:

- No key/rates/passcode (`env -i` local binary run): `/healthz`
  and `/readyz` report `{"provider":"disabled","status":"ok"}`;
  `POST /works/{id}/questions` answers `503` code `disabled` with
  no provider transport constructed (admission is nil).
- `SAGABREAKER_LIVE_QUESTIONS=true` without passcode or key:
  startup fails (`live questions require SUBQ_API_KEY and
  SAGABREAKER_PASSCODE`). With key+passcode but missing, invalid
  or all-zero rates: startup fails with `ErrUnpriced` (“missing or
  invalid Savant rate card”) before listening. Numeric
  `0,0,0` is rejected — `free` must be the deliberate literal.
- Key alone (live unset/false): health reports `configured`, but
  rates/passcode are not read and questions stay disabled
  (`TestQuestionOptIn`, `TestProbes` in `internal/app`).

### Verification evidence (T8.3)

Executed 2026-12-13; host changes were limited to the user, the
`/srv/sagabreaker` directory, the volume and `/srv/sagabreaker/.env`
listed above (remediation round 2 additionally removed the user's
initial `docker`-group membership — net effect: no membership).
Nothing else on the host was modified.

- **Identity/permissions:** `id sagabreaker` → system uid/gid,
  home `/srv/sagabreaker`, shell `/usr/sbin/nologin`, no
  supplementary groups (`groups=983(sagabreaker)` only — a
  provisioning-time `docker`-group membership was removed in
  remediation round 2, before first deploy, and the host `docker`
  group is empty); `stat` → directory `sagabreaker:sagabreaker 750`,
  `.env` `sagabreaker:sagabreaker 0600` with exactly one line per
  key above. `nologin` was honoured by proving access via
  root/`docker exec`-style throwaway containers rather than
  `sudo -u sagabreaker` login shells.
- **Volume persistence:** a throwaway `alpine:3.22` container as
  uid 10001 (the image user) wrote a probe file into
  `sagabreaker_sagabreaker-data:/data`; a second, recreated
  container read it back — the volume persists across recreation.
  The probe was then deleted, leaving the volume **empty** for
  T8.5, with root `10001:10001` mode `0700`.
- **Secret handling:** SubQ key length 40 and SHA-256
  fingerprint-prefix matched between the workstation keyring and
  the host file without printing the value; passcode present with
  length 64, generated on-host. `git check-ignore` confirms
  `deploy/.env` is ignored and the host file lives outside the
  repo; `.dockerignore` excludes `.env` from build contexts. A
  scan of the tracked diff shows no keys/passcodes (placeholders
  only in `deploy/.env.example`).
- **Missing settings:** local binary probes and `internal/app`
  tests as detailed in the previous section (disabled provider,
  `503` on POST, startup failures for live-without-rates/passcode
  and all-zero rates; focused tests pass).
- **Blast radius:** `docker ps` before and after shows the same
  eight sibling containers (including Traefik) untouched and
  running; no Sagabreaker container was started, and neither
  Traefik, DNS, `sshd` nor firewall state was changed.

### Explicit follow-ups (not done in T8.3)

- Non-root `deploy` operator account (sudo + docker group) with
  the workstation key; then disable SSH password auth (and
  consider `PermitRootLogin no`) and add fail2ban — sequence
  matters: prove key-only login for the new account before
  closing the others. The `sagabreaker` runtime account must not
  receive `docker` group membership as part of this (operator and
  runtime identities stay separate).
- Swap on foleyflow (T8.1 watch item) and the zone-wide
  Cloudflare Full → Full Strict decision remain untouched.
- T8.5 must keep the production shape port-free (proxy network
  only, Traefik labels per `deploy/docker-compose.yml`), use the
  `.env` symlink bridge above including its mandatory
  config/health verification, and keep runtime/operator identities
  separate; T8.6 must revisit the `free`
  rates decision against actual provider billing before any
  sustained live exposure.

## DNS, Traefik routing and TLS (T8.4)

Done 2026-12-13 (issue #62) on foleyflow: public DNS, the exact-host
Traefik router and a trusted origin certificate now exist for
`sagabreaker.nryn.dev`, and a temporary maintenance page answers
HTTPS there until the real service lands in T8.5. This document
deliberately does not record the origin address or the DNS record
ID (see the T8.1 policy above); rollback looks the record up by
name. No container other than the new maintenance container was
created or restarted, no other DNS record was touched, and Traefik
was not restarted.

### DNS record

- One record was created in the `nryn.dev` zone:
  **`sagabreaker.nryn.dev` `A`, `proxied=true`, TTL Auto** —
  matching the sibling VPS records (same origin, hidden behind
  Cloudflare). Verified absent before creation (zone read-back: no
  such record, 31 records total; public answer NXDOMAIN) and
  present after (32 records total; the only addition).
- Resolution (post-creation): `dig @1.1.1.1 +short
  sagabreaker.nryn.dev A` returns Cloudflare anycast addresses
  (`104.21.60.113`, `172.67.195.231` at verification time — these
  are Cloudflare's public edge addresses, not the origin). The
  operator workstation's stub resolver briefly served the
  pre-creation NXDOMAIN from its negative cache, so the external
  curls below used `--resolve` against a Cloudflare edge address
  returned by `1.1.1.1`; that still exercises the full Cloudflare
  → Traefik → backend path. Fresh resolvers see the record
  immediately.
- Zone SSL mode remains **Full** (unchanged in T8.4; Full Strict
  is still the separate zone-wide decision from T8.1).

### Maintenance response (until T8.5)

- Container **`sagabreaker-maintenance`** (`nginx:alpine`), serving
  the static file `/srv/sagabreaker/maintenance/index.html`
  ("Sagabreaker is coming soon … under maintenance") mounted
  read-only at `/usr/share/nginx/html`. The maintenance directory
  is mode `0755`, the file `0644`; the parent `/srv/sagabreaker`
  keeps its T8.3 `0750 sagabreaker:sagabreaker` mode (serving was
  verified end-to-end as-is).
- Attached **only** to the external `proxy` network, **no host
  ports** (`80/tcp` container-internal only), restart policy
  `unless-stopped` so it survives a host reboot until T8.5
  replaces it.
- Traefik labels (the verified sibling shape, backend port 80):
  `traefik.enable=true`,
  `traefik.http.routers.sagabreaker.rule=Host(\`sagabreaker.nryn.dev\`)`,
  `…entrypoints=websecure`,
  `…tls.certresolver=letsencrypt`,
  `traefik.http.services.sagabreaker.loadbalancer.server.port=80`.
  Traefik discovered the router from these labels alone
  (`sagabreaker@docker` in its access log); no Traefik config edit
  and no restart were needed.
- The existing `letsencrypt` resolver issued the origin
  certificate by Cloudflare DNS-01 within about a minute of the
  container starting (Traefik log: DNS-01 challenge validated,
  certificate issued for `sagabreaker.nryn.dev`). No new
  credential was created for this; the resolver's stored
  certificate is not copied anywhere.

### Production compose shape (for T8.5)

`deploy/docker-compose.prod.yml` is the production override,
layered as
`docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.prod.yml …`.
Verified locally with `docker compose … config -q` (passes with
no `deploy/.env`, zero-config defaults): the merged `sagabreaker`
service carries the five Traefik labels above (router
`sagabreaker`, `Host(\`sagabreaker.nryn.dev\`)`, `websecure`,
`letsencrypt`, backend port `8080`), **no published ports**
(`ports: !override []` drops the base loopback mapping), and is
attached only to the external `proxy` network. The base file's
loopback shape is unchanged for local development.

**T8.5 activation sequence (order matters):** (1) create the
`deploy/.env` symlink and run the mandatory T8.3 config/health
verification; (2) **stop and remove the maintenance container
first** — `docker stop sagabreaker-maintenance && docker rm
sagabreaker-maintenance` — because it carries the same
`Host(\`sagabreaker.nryn.dev\`)` rule (two backends on one rule
would conflict/route unpredictably); Traefik drops its router
automatically on removal; (3) only then start the real service
with the prod override above and verify `/healthz` in-container
(T8.3) plus the public HTTPS checks below against the real
service. The `sagabreaker-maintenance` name and the
`/srv/sagabreaker/maintenance/` directory are then inert leftovers
and may be removed at leisure — they hold no data the service
needs.

### Verification evidence (T8.4)

Executed 2026-12-13 from the operator workstation and on
foleyflow; the only state created was the DNS record and the
maintenance container above.

- **External HTTPS (through Cloudflare):** `GET
  https://sagabreaker.nryn.dev/` → `200`, `server: cloudflare`,
  body is the maintenance page. (Cloudflare injects its challenge
  script into proxied HTML responses; the page text itself is
  served unchanged.)
- **HTTP → HTTPS:** `GET http://sagabreaker.nryn.dev/` → `301`
  to `https://sagabreaker.nryn.dev/` (Traefik `web` entrypoint),
  both at the Cloudflare edge and direct at the origin.
- **Origin certificate (trusted, exact host):** from foleyflow,
  `curl --resolve sagabreaker.nryn.dev:443:127.0.0.1
  https://sagabreaker.nryn.dev/` → `200` maintenance body; and
  `openssl s_client -connect 127.0.0.1:443 -servername
  sagabreaker.nryn.dev` presents a certificate with
  `CN=sagabreaker.nryn.dev`, SAN `DNS:sagabreaker.nryn.dev`,
  issuer Let's Encrypt (`CN=YR1`), valid 2026-12-13 →
  **2027-03-13** (public certificate facts; renewal is Traefik's
  existing ACME automation). The Cloudflare edge certificate
  (wildcard `*.nryn.dev`, Google Trust Services) also verifies
  cleanly (`ssl_verify_result=0`, HTTP `200`) — visitors see a
  trusted certificate at both hops.
- **Router active:** Traefik access log shows
  `sagabreaker@docker` → the maintenance container on `proxy`
  answering `200` for `/`; the ACME log lines show the DNS-01
  validation succeeding for `sagabreaker.nryn.dev`.
- **Unrelated routes unaffected:** `https://kindread.nryn.dev/`
  still `200` and `https://ripple.nryn.dev/` still `401`, before
  and after; `docker ps` shows all eight sibling containers
  (including Traefik, uptime unchanged) running untouched, plus
  the new maintenance container.
- **Local compose validation:** `docker compose -f
  deploy/docker-compose.yml -f deploy/docker-compose.prod.yml
  config -q` passes; merged config shows the labels, `proxy`
  external network and no `sagabreaker` port mapping (above).

### Rollback (T8.4)

DNS and routing only — Traefik needs no edit and no restart in
either direction (routers come and go with container labels).

1. **Remove the maintenance container** (on foleyflow, root SSH):

   ```sh
   docker stop sagabreaker-maintenance
   docker rm sagabreaker-maintenance
   ```

   Traefik automatically drops the `sagabreaker` router when the
   container disappears. The hostname then has no backend.
2. **Delete the DNS record.** Look the zone and record up by name
   so no ID needs to be stored anywhere. With a DNS-edit-capable
   Cloudflare token in `$CF_API_TOKEN` (operator-side only; never
   commit or log it — note the operator shell's
   `CLOUDFLARE_API_TOKEN` may be a token scoped without DNS-record
   access, which returns 403 here; use the DNS token and export it
   under `$CF_API_TOKEN` explicitly):

   ```sh
   ZONE_ID=$(curl -s -H "Authorization: Bearer $CF_API_TOKEN" \
     "https://api.cloudflare.com/client/v4/zones?name=nryn.dev" \
     | python3 -c 'import json,sys; print(json.load(sys.stdin)["result"][0]["id"])')
   REC_ID=$(curl -s -H "Authorization: Bearer $CF_API_TOKEN" \
     "https://api.cloudflare.com/client/v4/zones/$ZONE_ID/dns_records?name=sagabreaker.nryn.dev" \
     | python3 -c 'import json,sys; print(json.load(sys.stdin)["result"][0]["id"])')
   curl -s -X DELETE -H "Authorization: Bearer $CF_API_TOKEN" \
     "https://api.cloudflare.com/client/v4/zones/$ZONE_ID/dns_records/$REC_ID"
   ```

   Confirm `success: true`, then verify
   `dig @1.1.1.1 sagabreaker.nryn.dev` answers NXDOMAIN (after any
   local negative cache expires) and the zone is back to its
   pre-T8.4 record count. Deleting the record does not revoke the
   already-issued origin certificate; Traefik simply has no
   router left to present it on, and ACME storage cleanup is
   unnecessary for rollback.
3. **Confirm siblings** still answer (`kindread.nryn.dev` `200`,
   `ripple.nryn.dev` `401`) — they were never touched.
4. To roll **forward** again, recreate the record (step “DNS
   record” above: `A`, proxied, TTL Auto, same origin as the
   sibling VPS records) and start the maintenance container or,
   in T8.5, the real service with `docker-compose.prod.yml`. DNS
   correction via Cloudflare's proxied records takes effect
   within seconds at the edge; resolvers holding a negative
   cache may lag until it expires.

## Production deployment (T8.5)

Done 2026-12-13 (issue #63) on foleyflow: the first real
Sagabreaker release now serves `sagabreaker.nryn.dev`, replacing
the T8.4 maintenance container. This document still deliberately
records no origin or internal addresses and no secret values.
No Traefik configuration was edited or restarted, no DNS record
was changed in T8.5, and no sibling container was restarted or
modified.

### Release identity

- **Source commit:** `39c430e09e74a965c52de276f504a953768c542b`
  (merge of PR #72 / T8.4; `main` HEAD at deploy time; the
  `codex/t8-5-deploy` branch was identical for all tracked
  source). The build worktree was tracked-clean (the only
  untracked file, `docs/project.md`, is outside every path the
  `Dockerfile` copies).
- **Image:** built locally with
  `docker build -t sagabreaker:39c430e -t sagabreaker:local .`
  (both tags on one image; Compose pins `sagabreaker:local`).
  **Image ID / digest:
  `sha256:38affb8ada05df986efb31dd72187684d7dfbf8e248981a012e6b29d576d5f57`**
  (a public image hash, not a secret). Transferred with
  `docker save sagabreaker:39c430e sagabreaker:local | gzip -1 |
  ssh … docker load`; the digest loaded on foleyflow was
  verified identical to the local build before any activation.
  No image tarball was left on either host.
- **Local pre-transfer verification:** the image run alone
  (fixture mode, no key) answered
  `GET /healthz → {"provider":"fixture","status":"ok"}`,
  `GET /readyz` the same, `GET / → 200` with the real embedded
  UI (`assets/index-chacqiK5.js`, itself `200`) — the embedded
  Vite build, not the committed placeholder.

### Host preparation and configuration verification

- `deploy/` was copied from the commit above to
  `/srv/sagabreaker/deploy/` by `scp` (base + prod Compose
  files, `backup.sh`/`restore.sh`/`smoke.sh`, `.env.example`,
  `README.md`; owned `sagabreaker:sagabreaker`, scripts
  executable). No git clone is maintained on the host; this
  section records the source commit the copies came from.
- The T8.3 symlink bridge was created in absolute form and
  verified to resolve to the canonical file:
  `deploy/.env → /srv/sagabreaker/.env` (target still
  `sagabreaker:sagabreaker` mode `0600`, seven lines).
- **Mandatory T8.3 verification (masked):** `docker compose
  -f deploy/docker-compose.yml -f deploy/docker-compose.prod.yml
  config -q` passes, and the masked `config` pipeline (key
  names only, values replaced by `<set>`) listed all seven
  keys — all seven `.env` keys (`SAGABREAKER_FIXTURE`,
  `SAGABREAKER_LIVE_QUESTIONS`, `SAGABREAKER_RATES_NANOS`,
  `SUBQ_API_KEY`, `SAGABREAKER_PASSCODE`, plus
  `SAGABREAKER_ADDR`/`SAGABREAKER_DATA_DIR`, which Compose also
  pins via `environment:` with identical values).
  Merged shape: image `sagabreaker:local`, the five Traefik
  labels for `sagabreaker.nryn.dev`, external `proxy` network
  only, no published ports, volume
  `sagabreaker_sagabreaker-data`.

### Backup of pre-deploy state

- The data volume was verified **empty** before first start
  (zero entries; root `10001:10001` mode `0700` from T8.3) —
  there was no pre-existing application state to lose.
- After first start (migrations had initialised the database),
  the supported backup was exercised against the production
  shape: from `deploy/`,
  `COMPOSE_FILE=docker-compose.yml:docker-compose.prod.yml
  ./backup.sh /srv/sagabreaker/deploy/sagabreaker-backup-initial-20261213073514.tgz`
  (`COMPOSE_FILE` is needed because the scripts `cd` to
  `deploy/` and call plain `docker compose`, which would
  otherwise discover only the base file). Result: `12K`
  archive, mode `0600` root, SHA-256
  `cc04f4197c36af69f5dead8b3cfc5a38d09f83208b3fd54371bf588b91cb3b17`,
  containing `data/sagabreaker/sagabreaker.db` and
  `data/sagabreaker/originals/`; the trap restarted the
  service, healthy again immediately after.

### Activation

1. **Maintenance removed first** (same `Host` rule conflict,
   per T8.4): `docker stop sagabreaker-maintenance &&
   docker rm sagabreaker-maintenance`. The `nginx:alpine`
   image and the `/srv/sagabreaker/maintenance/` directory
   were deliberately retained on the host for rollback
   recreation (below); the container is gone.
2. **Production started:** from `/srv/sagabreaker` as root,
   `docker compose -f deploy/docker-compose.yml
   -f deploy/docker-compose.prod.yml up -d`. Compose warned
   that volume `sagabreaker_sagabreaker-data` already existed
   and was not created by Compose — expected (pre-created in
   T8.3 with project labels); it was reused as `/data`.
3. First start applied all migrations (mediastore, sagabreaker
   `0001`–`0014`, cache, job namespaces) and reported
   listening on `8080`. Final container:
   `sagabreaker-sagabreaker-1`, image `sagabreaker:local` →
   the digest above, `Up (healthy)`, restart
   `unless-stopped`, attached only to `proxy`, no host ports
   (`8080/tcp` null), volume `sagabreaker_sagabreaker-data`
   at `/data`.

### Verification evidence (T8.5)

Executed 2026-12-13 UTC on the operator workstation and
foleyflow; no secret values appear here (health bodies are the
sanitized enum JSON).

- **Internal (in-container):** `exec wget …/healthz` →
  `{"provider":"configured","status":"ok"}` — the production
  key reached the container, proving the `.env` symlink +
  env_file wiring end-to-end (the T8.3 mandatory second
  check). `/readyz` identical; `GET /` `200` with the real UI
  (`<title>Sagabreaker · Story atlas</title>`,
  `assets/index-chacqiK5.js` `200`, 479225 bytes in-container);
  container healthcheck `(healthy)`.
- **Origin-direct (from foleyflow,
  `--resolve sagabreaker.nryn.dev:443:127.0.0.1`):**
  `/healthz` `200 {"provider":"configured","status":"ok"}`,
  `/` `200` real UI, embedded asset `200`, and
  `http://…/` `301` → `https://…/` at the Traefik `web`
  entrypoint. This exercises Traefik TLS routing to the real
  backend with the T8.4 certificate.
- **Through Cloudflare (from the workstation):** the
  workstation's system resolver still answered not-found for
  this new name while `dig @1.1.1.1` resolved (the T8.4
  negative-cache effect), so checks used `--resolve` to a
  `1.1.1.1`-returned Cloudflare edge address — still the full
  browser → Cloudflare → Traefik path. Results: `/healthz`
  `200` configured, `/` `200` real UI, asset `200`. A plain
  `curl` from the VPS itself to its own public name instead
  receives a Cloudflare bot-challenge `403` (non-browser
  datacenter client); the origin-direct and edge results
  above show the serving path itself is correct.
- **Siblings unaffected:** `kindread.nryn.dev` `200` and
  `ripple.nryn.dev` `401` before and after (origin and edge);
  `docker ps` throughout showed the same eight sibling
  containers (including Traefik) running untouched, plus the
  new `sagabreaker-sagabreaker-1`.
- **Persistence smoke (inside the container network):** note
  the work-creation API needs no passcode — `POST /works`
  issues the `saga_reader` cookie; the passcode gates only
  paid questions (`internal/httpapi/questions.go`). Using
  `docker exec … wget` against container loopback: created a
  disposable two-chapter private text work (`201`, cookie
  captured to a host temp file, never printed), opened it
  (`200`) and read chapter 1 source (`200`, marker sentence
  present). Then `docker compose restart sagabreaker` (prod
  files): healthy again, `/healthz` still `configured`,
  re-open with the same cookie returned the **same work ID**,
  and chapter 1 source still `200` with the marker — data
  survived the restart via
  `sagabreaker_sagabreaker-data` (db + originals present).
  The disposable work was then deleted (`DELETE /works/{id}`
  `204` on first attempt via a proper HTTP client — host
  `python3` to the container's `proxy`-network address;
  busybox `wget` has no DELETE and busybox `nc` closes the
  socket early enough to cancel the erase) and re-open
  answered `404`; its original blob is gone and the marker
  text is absent from the volume. All smoke temp files
  (host cookie jar and in-container `/tmp` files) were
  removed.
- **First smoke attempt (recovered):** an initial smoke run
  failed for script reasons, not service reasons — `/tmp` is
  a tmpfs cleared by the container restart (the empty POST
  file vanished), and the `nc`-based cleanup DELETE was
  cancelled mid-erase as described above; the disposable
  work's cookie was lost with the aborted attempt. The
  volume was rolled back to the clean initial backup with
  `restore.sh --force` (prod `COMPOSE_FILE` form above;
  verified restored skeleton, marker/work absent,
  `provider=configured`), the smoke was fixed as described,
  and the clean run above passed. This incidentally proves
  `restore.sh` in the production shape.

### Final host state

- `/srv/sagabreaker/` contains `.env` (canonical secrets),
  `deploy/` (the five files above, `.env.example`,
  `README.md`, the `.env` symlink, and the initial backup
  tarball `sagabreaker-backup-initial-20261213073514.tgz`),
  and `maintenance/` (inert rollback leftover). No other
  files were added; no save tarball remains anywhere.
- Containers: `sagabreaker-sagabreaker-1` Up (healthy) plus
  the eight unchanged siblings. Images retained on the host:
  `sagabreaker:39c430e` and `sagabreaker:local` (identical
  digest) and `nginx:alpine` (maintenance rollback).

### Rollback

**This was the first Sagabreaker release on the host** — no
previous `sagabreaker` image existed before this deploy, so
there is no prior application release to roll back to.
Rollback targets are (a) the pre-T8.5 maintenance page and
(b), for future releases, the retained immutable image tags.

1. **Back to maintenance (pre-T8.5 state).** Stop the real
   service first (it carries the same `Host` rule — never run
   both), then recreate the maintenance container exactly
   (on foleyflow, root SSH; DNS and Traefik need no change):

   ```sh
   docker compose -f deploy/docker-compose.yml \
     -f deploy/docker-compose.prod.yml stop sagabreaker
   docker run -d --name sagabreaker-maintenance \
     --network proxy --restart unless-stopped \
     -v /srv/sagabreaker/maintenance:/usr/share/nginx/html:ro \
     -l traefik.enable=true \
     -l 'traefik.http.routers.sagabreaker.rule=Host(`sagabreaker.nryn.dev`)' \
     -l traefik.http.routers.sagabreaker.entrypoints=websecure \
     -l traefik.http.routers.sagabreaker.tls.certresolver=letsencrypt \
     -l traefik.http.services.sagabreaker.loadbalancer.server.port=80 \
     nginx:alpine
   ```

   Traefik picks the router up from the labels; verify
   origin-direct `/` is the maintenance page and siblings
   still answer. The data volume is retained untouched stop-
   only (`stop`, not `down`/`volume rm`) — roll forward with
   step “Activation” (2) after removing the maintenance
   container again.
2. **Future release rollback (image).** Compose pins
   `image: sagabreaker:local` — there is **no**
   `SAGABREAKER_IMAGE` env override — so rollback is a retag
   of an immutable tag retained on the host (this release's
   `sagabreaker:39c430e` stays on foleyflow alongside
   `:local`). After a fresh backup (below):
   `docker tag sagabreaker:<prev-shortsha> sagabreaker:local`,
   then `docker compose -f deploy/docker-compose.yml
   -f deploy/docker-compose.prod.yml up -d --force-recreate
   sagabreaker`, then re-verify `/healthz` (`configured`),
   `/` UI and asset. Roll forward by retagging
   `sagabreaker:39c430e` back to `:local` the same way.
   Downgrades are not migration-safe (see “Upgrade” above):
   if the newer release already migrated the schema, restore
   the pre-upgrade backup instead of running the older image
   against it.
3. **Data rollback (backup/restore).** Back up before every
   deploy/retag, e.g. from `deploy/`:
   `COMPOSE_FILE=docker-compose.yml:docker-compose.prod.yml
   ./backup.sh /srv/sagabreaker/deploy/sagabreaker-backup-<stamp>.tgz`.
   Restore with the same `COMPOSE_FILE` form:
   `./restore.sh --force <archive>` (verified in production
   during the smoke recovery above; `--force` is required
   once the volume is non-empty). Treat backup tarballs as
   sensitive (private originals inside); the initial T8.5
   backup is
   `/srv/sagabreaker/deploy/sagabreaker-backup-initial-20261213073514.tgz`.
4. **Full site rollback** (backend + DNS) remains the T8.4
   procedure above; T8.5 changed no DNS.

## Live validation and precompute attempt (T8.6)

Done 2026-12-13 (issue #64) on foleyflow against the T8.5 image
(release `39c430e`): the first live Savant questions were asked
through the production API and one live corpus precompute was
attempted. **The precompute did not succeed** — see the verbatim
failure and accounting below; no retry was made. Measurements are
in `docs/evaluation.md` ("Live Savant runs (T8.6)"); this section
records only host state. No secret values, passcode or origin
address appear here.

### What ran (all inside the container network / corpus profile)

1. **Backups:** `sagabreaker-backup-pre-t86-20261213.tgz` before
   any change and `sagabreaker-backup-t86-20261213.tgz` (111560
   bytes, sha256
   `1c96aec89383775ea22bde3b503af06a454ccc6a2d66aff5ab7acea03b7bae80`)
   after verification, both via `deploy/backup.sh` in the
   production `COMPOSE_FILE` form; the service restarted healthy
   (provider `configured`) after each.
2. **Dry runs + budget refusal (no provider call, no writes):**
   in-image `sagabreaker-corpus` via the compose `corpus` profile
   with the service stopped. Free rates: Bell `estimate_nanos=free`
   (total 0). Priced 10/2/30: `input_upper_bound_tokens=8432
   estimate_nanos=330080`. With `-budget-nanos 1` at those rates:
   refused before opening the store (`upper bound 330080 >
   budget 1; nothing written`), verified works=0/charges=0
   afterwards. At production `free` rates the USD 1 operator cap
   (and the public USD 1/day cap) never binds — estimate is
   always 0; admission pacing is the only local brake.
3. **Import (no provider call):** `-execute -edition
   the-bell-book` created the public work
   `1d0def1932c393e7720fde6ee2d46986` (owner
   `corpus-publisher`, sha256 per the manifest) and the corpus
   ledger entry in `/data/corpus-ledger.json`. Scarlet was
   deliberately **not** imported or precomputed (provider quota
   unknown; Bell alone was to satisfy the done-when, and it did
   so only halfway — next item).
4. **Live questions (2 provider calls, passcode `X-Passcode` +
   `saga_reader` cookie, read server-side on the host only):** a
   restricted `through=2` question ("Who is Wren really?")
   completed with the insufficient-evidence answer and zero
   reveal markers; a whole-work question completed with one
   `exact` citation (chapter 4, original bytes [1692, 1766)).
   Both settled at 0 nanos under `free` rates. Token counts and
   latencies: `docs/evaluation.md`.
5. **Live precompute (1 corpus run, 3 stage-internal provider
   attempts, `-budget-nanos 1000000000`):** **failed**, 179 s
   wall. Verbatim corpus/stage error: `savant: output failed
   schema validation: character "c1" first appearance: atlas:
   invalid overview candidate: quote is rejected inside the
   limit`. The first two attempts truncated at the 8192 output
   cap; the third candidate's `c1` first-appearance quote was a
   true chapter-1 quote carrying the wrong chapter hint (4), so
   hint-scoped evidence resolution rejected it (diagnosis in
   `docs/evaluation.md`). The publisher analysis
   (`436eb17cb31decd896a6c8d1b45d80ae`, owner
   `corpus-publisher`) therefore has a `failed` overview stage,
   0 evidence rows and no committed atlas; the ledger records
   `precompute_error` verbatim. No session/caller can read that
   analysis except its owner (a reader cookie answers 404).
6. **Verification browses (0 provider calls):** fresh
   whole-work and restricted readers provisioned analyses with
   `start=false` and read atlas/recap/source — 200 partial
   projections, recap 404 (none generated), restricted bodies
   marker-free, citation source-open exact, and the charge
   ledger unchanged (5 rows before and after).

### Final host state

- Charge ledger: **5 rows, Δ=5 from the empty baseline** (2
  questions + 3 overview attempts), model `subq-savant-1.4` on
  every row, actual 0 nanos each (`free` rates: input/cached/
  output rates 0/0/0, estimates 0); cached-input tokens 0 on all
  five calls. No pending (`uncertain`) charges.
- Data volume: Bell public work imported and source/question
  navigable; no committed live atlas exists for any edition.
  Scarlet is absent (not imported). Reader analyses/sessions
  created by the verification probes are ordinary caller rows.
- Container `sagabreaker-sagabreaker-1` Up/healthy,
  `provider=configured`; siblings untouched throughout. The
  temporary client scripts used on the host were deleted after
  each run; no key/passcode value was printed or stored outside
  `/srv/sagabreaker/.env`.

### Status and next step

T8.6's done-when ("at least one approved public edition has a
persisted, navigable atlas") is **not met** for the live model:
the overview stage's validation rejected the candidate, and the
task's call budget (≤4 target; 5 consumed including stage
retries) forbids an immediate re-run. A further attempt needs an
explicit owner decision — e.g. authorising more calls, or a code
change (output cap / prompt) followed by redeploy — and should
first re-check provider-side usage, since at `free` rates the
local USD 1 caps never bind (see the caveat in step 2 above).
Fixture precompute behaviour is unaffected and remains as
documented under “Corpus import and precompute”.

*(Round-1 status above; superseded by the remediation subsection
below — the failure narrative is retained as history.)*

## Remediation: live precompute succeeds (T8.6)

Same day, 2026-12-13, after the round-1 failure above. Two code
fixes, one redeploy, one corpus rerun (Δ=1 provider call). No
secret values appear here.

### Code fixes (this branch, uncommitted at time of writing)

- **Evidence chapter-hint fallback** (`internal/evidence`):
  `Resolve` searches the hinted chapter first (unchanged
  narrowing: a unique in-hint occurrence is Exact even if the
  quote recurs elsewhere). Only a complete miss in the hinted
  chapter falls back to all permitted chapters: unique
  anchor-matching occurrence → Exact carrying the *resolved*
  chapter; several → Ambiguous; none → Rejected. Search never
  goes beyond the reader limit, so no spoiler surface widens.
  Callers checked: atlas cast/beats/scenes/continuity store the
  resolved passage chapter (beats additionally range-check it),
  recap and question claim verification use the resolved passage
  — none relied on hint-strict rejection. Tests:
  `TestChapterHintFallback` (wrong-hint-unique → Exact at
  resolved chapter, wrong-hint-duplicate → Ambiguous,
  hint-correct unchanged, anchors respected in fallback,
  beyond-limit rejected) plus the updated `TestFixtures`
  expectation.
- **Output caps raised:** analysis default
  `defaultMaxOutputTokens` 8192 → **32768** (exported as
  `analysis.DefaultMaxOutputTokens`; the corpus estimator now
  imports it, so the dry-run estimate and the dispatch/reserve
  bound cannot drift — the priced Bell bound moved 330080 →
  1067370 nanos at 10/2/30, including +1 input-bound token from
  the wider cap field encoding). Recap stage cap 4096 → **16384**.
  Rationale: live reasoning consumed ~7.4k tokens at the old cap
  on a 1.3k-token input and truncated two of three attempts;
  `prepare()` still bounds input+output ≤ the 4M context window.
- **Tests:** `gofmt` clean, `go vet ./...` clean, focused
  `go test -race -count=1` for evidence/atlas/analysis/reader/
  store/corpus and full `go test -count=1 ./...` all pass. One
  corpus test budget updated (mixed Bell-completes/Scarlet-refused
  run: budget 1000000 → 2000000, between the new ~1.07M/~3.58M
  fixture bounds).

### Redeploy

- Image built locally from this worktree (the `Dockerfile` copies
  only named paths — `docs/` is never copied, so the untracked
  `docs/project.md` cannot enter the image; verified absent in
  the built image): tags `sagabreaker:t86-fix` and
  `sagabreaker:local` on digest
  **`sha256:0a48aa5ebf4e65af463ec4e286538ebca4b80d821c8455b6b959d3eb42a1a5e0`**,
  transferred with `docker save | gzip | ssh docker load` and
  digest-verified identical on foleyflow. Local smoke before
  transfer: fixture `/healthz` ok, UI 200, corpus dry-run showed
  `output_limit_tokens=32768`.
- On foleyflow: pre-redeploy backup
  `sagabreaker-backup-pre-t86fix-20261213.tgz` (sha256
  `c1b48f157272cd654e4d6082df2547b1518c4eb3874ced55ae86f776b388edcc`),
  `docker tag sagabreaker:t86-fix sagabreaker:local`, then
  `docker compose -f deploy/docker-compose.yml
  -f deploy/docker-compose.prod.yml up -d --force-recreate
  sagabreaker`. The previous release image
  `sagabreaker:39c430e` (digest `sha256:38affb8a…`, T8.5 section)
  remains on the host for rollback (retag it to `:local` and
  force-recreate, exactly as in the T8.5 rollback steps).
  Post-redeploy: container healthy, `/healthz`
  `{"provider":"configured","status":"ok"}`, real UI served,
  all sibling containers untouched.

### Rerun and verification

- Stopped-first corpus flow (service stopped): dry-run recorded
  `status=imported ... input_upper_bound_tokens=8433
  output_limit_tokens=32768 estimate_nanos=free` (priced at
  10/2/30: `estimate_nanos=1067370`). Then exactly one execute:
  `-edition the-bell-book -execute -precompute -budget-nanos
  1000000000` resumed the ledger's failed edition (same work and
  publisher analysis ids), ran **one** provider attempt in 71 s
  and committed: `precomputed … revision=1 characters=3
  cache_hit=false provider_mode=live`, ledger `precomputed:
  true`. Charge ledger Δ this round: **+1 row** (5 → 6):
  input 1290, cached **1152** (provider prefix-cache hit on the
  identical input), output 9301, reasoning 7017, actual 0
  nanos. Stage `committed`; evidence rows for the publisher
  analysis at through=4: exact=16, ambiguous=0, rejected=0.
- Service restarted; verification with fresh in-memory cookie
  jars (passcode read server-side only): whole-work reader
  provision `start=true` replayed the public stage with **no
  provider call** (ledger 6 before and after, Δ=0), atlas served
  Mina/Wren/Teo (first chapters 1/1/2), 13 beats, 5 threads —
  repeat GET byte-identical. A citation from the atlas body
  opened via the source endpoint with an identical highlight
  (chapter 1, bytes [26, 103)). Publisher analysis via a reader
  cookie still 404. Fresh restricted (`through=2`) atlas/recap
  bodies contain zero reveal markers (partial projection; no
  restricted overview generated — that would have spent another
  call). Post-success backup:
  `sagabreaker-backup-t86fix-done-20261213.tgz` (162141 bytes,
  sha256
  `b4f8822d59fd1c2536abf6f89eb28358a7466c8de00b2e4efea8037864b662b5`).

### Final state

- **Done-when met for Bell:** work
  `1d0def1932c393e7720fde6ee2d46986` has a persisted, navigable
  live overview atlas (revision 1), served from storage with
  Δcharges=0 on repeat browse. The atlas projection overall
  remains `partial` (no scenes/detail/recap stages run for this
  edition). Scarlet remains unimported (quota unknown).
- Charge ledger: 6 rows total (Δ=6 from empty), all settled at
  0 nanos under `free` rates, none pending. Images on foleyflow:
  `sagabreaker:t86-fix` = `:local` (running), `sagabreaker:39c430e`
  retained for rollback. Container healthy, siblings untouched.
- The `free`-rates caveat from round 1 stands: local USD 1 caps
  never bind at zero estimates; check provider-side usage before
  any sustained live exposure or non-free rates.

## Public verification (T8.7)

Done 2026-12-13 (issue #65) against the live deployment: fresh
Playwright browser profiles (desktop 1280×800, mobile 390×844
touch) exercised `https://sagabreaker.nryn.dev` end to end. **The
public reader is not sign-off ready:** the top-line done-when
fails because a fresh browser cannot load any remote atlas in the
UI (finding F1 below). Questions, source reading, spoiler
isolation at browse level, private isolation, mobile fixture
tabs and restart survival were verified; one budgeted recap
attempt additionally failed server-side and overshot the task's
live-call cap (accounted precisely below). No production code
was changed for T8.7 — remediation is for the orchestrator to
schedule. No secret values, passcode, session IDs or origin
address appear here.

### Release identity (live, at verification time)

- **Source commit:**
  `f5934dc821e84c2445efa5323e22d9f5e665361e` (T8.6 remediation,
  merged as `fefc616`, PR #74; single-commit branch identical
  for all paths the `Dockerfile` copies).
- **Image (from VPS `docker inspect`, re-read after the T8.7
  restart):** `sagabreaker:local` →
  **`sha256:0a48aa5ebf4e65af463ec4e286538ebca4b80d821c8455b6b959d3eb42a1a5e0`**
  (the T8.6 `t86-fix` digest, superseding T8.5's `39c430e`);
  container `sagabreaker-sagabreaker-1` `running (healthy)`.
- **Tested URLs:** `https://sagabreaker.nryn.dev/` (fresh-profile
  loads, health `200 {"provider":"configured","status":"ok"}`
  via the Cloudflare edge; the workstation stub resolver still
  negative-caches the name, so Chromium used
  `--host-resolver-rules=MAP sagabreaker.nryn.dev 172.67.195.231`
  — one of the two `dig @1.1.1.1` edge addresses — which still
  exercises the full Cloudflare → Traefik → container path), and
  the in-app API paths exercised by the UI (`/works/{id}/open`,
  `…/sessions/{id}/analyses`, `…/atlas`, `…/source`,
  `…/recap`, `/works/{id}/questions`, `/questions/{id}` +
  `/events`). The public work is the T8.6 Bell Book edition
  `1d0def1932c393e7720fde6ee2d46986`, opened the way a judge
  must: **Open book → Book ID** (there is no works catalogue;
  the header selector lists only the bundled fixtures plus the
  just-opened remote work).

### Ledger accounting (hard budget was ≤2 live calls)

Baseline read **before any test** (host-side read-only SQLite
query on the volume; the image has no `python3`/`sqlite3`):
`inference_charges = 6` (matches the T8.6 final state).
Timeline: whole-work UI browse 6 → API atlas 6 → question
passcode-403 attempt 6 → whole-work question complete **7**
(Δ+1) → restricted browse 7 → UI recap generate 7 → API
restricted-recap generate **9** (Δ+2, see F3; the harness guard
stopped all further live-risk steps at 9) → private/mobile/
restart phases 9 → final **9**. Total Δ=+3 against a ≤2 cap —
**the cap was exceeded by the single recap attempt** because
that generation dispatches two provider calls (below), not one.
After the stop, only zero-inference phases ran, each guarded to
abort on any ledger increase; none moved (9→9). All 9 rows are
settled at 0 nanos (`free` rates), model `subq-savant-1.4`, no
pending/uncertain rows. The passcode was read server-side over
SSH into the harness process environment only (length-checked,
never printed, logged, screenshotted or committed); request
headers were never captured.

### Per-flow results

| Flow | Result | Evidence |
|---|---|---|
| HTTPS / health / readiness | PASS | Edge `/healthz` 200 `configured`; in-container `/healthz`+`/readyz` identical; fresh Chromium loads the real UI at `/` with no Cloudflare interstitial (desktop + mobile) |
| Fresh whole-work open → storyline cast lanes, Wren tap → beats → passage, relationships slider | **FAIL (F1/F2)** | Open succeeds and source renders, but provision answers `403` (below), status line shows `Atlas preparation unavailable.`, and no explorer/storyline/relationships DOM mounts — Mina/Wren/Teo are not reachable in the remote UI at all. Δ0 (403 precedes dispatch). The bundled-fixture Bell (default selection) renders its hand-authored storyline normally, which is fixture data, not the public edition |
| Stored atlas served with zero inference (API level) | PASS | Passcode-carrying `POST …/analyses {start:true}` → `201 extraction=started`, then `GET …/atlas` 200: cast Mina/Wren/Teo, 13 beats, `scenes=[]`, relations present, stages `overview=committed`, `beats/scenes/continuity=pending`; ledger Δ0 before/after (public stage replay) |
| Zero-inference browse (fresh open, source, recap empty state) | PASS | Ledger 6→6 across whole/restricted UI opens and source-dialog reads; recap panel shows the honest `No recap yet for this stopping point.` empty state (its GET never fires in UI — no `analysis_id` ever lands, F1) |
| Live Q&A + deliberate reveal (whole work) | PASS | Submit without passcode → 403 turn `Enter the reader passcode, then retry.` with a `type=password` field (masked; verified attribute + length only); Retry with passcode → streamed answer completes, token counts in/out/reasoning 812/378/333 at 0 nanos, answer with exact citation (ch.4, bytes [1692,1766)) to the naming sentence; citation opens the ch.4 passage dialog with the quote highlighted. Ledger Δ+1 only |
| Reconnect without duplicate charge | PASS (with caveats) | Snapshot GETs aborted mid-flight → UI `Connection lost. Reconnect to check this answer.`; clicking **Reconnect** (GET snapshot + events resubscribe, no POST) installs the completed answer; ledger stayed at exactly Δ+1 across the reconnect. Caveats: the harness's question-ID capture from the create response failed, so its mid-stream poll timed out and generation had already completed when Reconnect was clicked (server snapshot re-read afterwards: `complete`, revision 6, one exact citation — byte range above); and a full page reload does **not** restore the turn in the UI (in-memory state; reopening by Book ID creates a new session — server-side the completed answer persists and is GET-able by its owner) |
| Restricted (through=2) spoiler isolation | PARTIAL | Status `Reading through chapter 2`, 2 chapters listed, ch.1 source dialog reads correctly; marker sweep (`Lúcia`, `Vale`, `seven`/`seventh`) over the restricted DOM **and** every API body captured in that fresh profile: **zero hits**; recap empty state marker-free. Partial only because the restricted atlas UI is blocked by F1 like the whole-work one. Restricted UI open Δ0 (the 403 also meant no through=2 overview dispatch) |
| Restricted recap — UI Generate | **FAIL (F1)** | Clicking **Generate recap** yields the panel error `Recap unavailable.` with **zero** recap POSTs reaching the server and Δ0: with no `analysis_id` the demo wiring (correctly) refuses to fabricate the fixture recap, and the real `generateRecap` client sends no passcode in any case |
| Restricted recap — API generate (budgeted call) | **FAIL (F3, budget overrun)** | Passcode API chain (provision `start:false` → atlas GET 200 → recap POST) answered `503 {"code":"unavailable","message":"The recap could not be prepared from the visible text."}`; stored GET still 404. Server-side accounting: **one** `recap` stage job (`through_chapter=2`, status `failed`, error `recap fallback provider call failed`) made **two** provider calls — input/output 582/1482, then 578/4096 (truncated at the cap) — i.e. the scoped-Q&A fallback path (no committed overview to project from) spends ≥2 calls before failing. This is where Δ went 7→9 |
| Private isolation | PASS | Disposable two-chapter private work created by profile A (via the same `POST /works` endpoint the UI uses, deliberately not the UI open flow, whose auto-provision would dispatch extraction): A re-opens own work 200; fresh profile B gets `404 {"code":"not_found","message":"Book or session unavailable."}` by fetch **and** the same alert via the real Book-ID dialog; A `DELETE` → 204, re-open 404. Ledger Δ0; the disposable work was deleted and no screenshot shows its marker text |
| Mobile (390×844 touch) | PARTIAL | Tablist Contents/Atlas/Ask present; on the bundled fixture, tapping sidebar Wren selects it (`Lúcia Vale selected` — the fixture's own whole-work alias), Ask tab shows the question input, returning to Atlas preserves the selection exactly; no horizontal overflow (`scrollWidth=clientWidth=390`). Remote-work mobile open hits the same F1 provision 403 |
| Restart survival | PASS | One planned `docker compose restart sagabreaker` (prod files): healthy again, `/healthz` `configured`; fresh profile reopens the same public work ID, ch.1 source dialog serves post-restart, and the API atlas (passcode provision replay) serves the same cast/13 beats — all Δ0. The F1 UI error persists unchanged, i.e. pre-existing, not a restart regression |
| Secrets scan | PASS | Every screenshot below was viewed: no passcode/key/input values visible anywhere (the passcode field is `type=password` and was never screenshotted filled); no disposable-marker text; fixture screenshots contain only the checked-in fixture book's own text |

### Failures (verbatim, sanitized)

- **F1 (blocking) — remote atlas never loads in the live UI.**
  Fresh whole-work (and restricted, private, mobile) opens POST
  `…/analyses` and receive, verbatim:
  `403 {"error":{"code":"passcode_required","message":"a shared passcode is required"}}`.
  The status line then renders `Atlas preparation unavailable.`
  and no `analysis_id` ever reaches the app. Root cause, traced
  in code: the provision route is wrapped by the shared gate
  (`internal/httpapi/atlas.go`, `atlas-provision`
  `ProtectFunc`; gate built with the configured passcode in
  `internal/httpapi/questions.go`), and the keel gate requires
  the passcode on **every** protected route when one is set
  (`X-Passcode` header or `passcode` cookie). The web provision
  client (`web/src/lib/atlas/storyline/api.ts`,
  `provisionAnalysis`) sends neither — nor do `generateRecap`
  (`web/src/lib/recap/api.ts`) or `requestChapterDetail`
  (`web/src/lib/atlas/explorer/api.ts`); only question creation
  (`web/src/lib/reader/Questions.svelte`) sends `X-Passcode`,
  after its own 403 prompt. Tests never caught this because
  they run passcode-less (gate nil/empty), and T8.6 verified
  provisioning with passcode-carrying API scripts. Fix
  direction is an orchestrator decision (thread a passcode
  through those three clients + the auto-provision effect, or
  un-gate provision while keeping its rate limit); not changed
  here.
- **F2 (layered, would remain after F1) — overview-only public
  atlas has no scenes/transitions for the UI.** The API atlas
  above carries `scenes=[]` (scenes stage pending; only the
  publisher overview was precomputed) and the web layer drops
  the payload's `relations` (`normalizeOverview`) while
  `App.svelte` hard-wires remote `transitions: []`. So even
  with provisioning fixed, the live Storyline (scenes-driven)
  would render its empty state and the Relationships slider
  would stay inert (cast nodes only, 0 edges) for this edition
  until beats/scenes stages are precomputed or the UI derives
  lanes/edges from overview beats. The fixture storyline in
  the screenshots is hand-authored, not evidence otherwise.
- **F3 — restricted recap generation fails and costs 2 calls.**
  Verbatim: HTTP `503` code `unavailable`, message above;
  stage error `recap fallback provider call failed`; second
  fallback call truncated at 4096 output tokens. Consequences:
  (a) task budget Δ3 > ≤2 (disclosed above, stopped at 9);
  (b) a recap POST is not a 1-call worst case when no committed
  overview exists to project from (three scoped-Q&A fallback
  questions run sequentially). A through=2 recap therefore
  remains ungenerated (stored GET 404) until this is addressed.
- **F4 (design limitation, observed) — reload loses question
  history in the UI.** Turns live in memory; reopening after
  reload creates a new session, so there is no UI path to
  reattach to a pre-reload question ID (the designed
  **Reconnect** button covers connection loss within a page
  session, verified above). Server-side completed answers
  persist and are owner-GET-able.

### Screenshot inventory (`docs/assets/t8.7/`, 353,616 bytes total)

Downscaled to ≤1152px wide palette PNGs, each viewed after
capture (no secrets or private text in any frame; fixture
frames show only the checked-in fixture book):

| File | Shows | SHA-256 |
|---|---|---|
| `desktop-home.png` | Fresh profile landing (bundled fixture Bell + hand-authored atlas) | `db025766836dc1e2bf37837d6cbdaab4cbdc8a499e46955e3e5d1a46e68d5ab3` |
| `desktop-atlas.png` | Public whole-work open with F1 status line (`Atlas preparation unavailable.`) | `d58a98b0d1c03f80011b9ce137c8f5015f8107ddc33ec855cfce3aa42fce65eb` |
| `desktop-citation.png` | Deliberate-reveal citation: ch.4 passage dialog, naming sentence highlighted | `ed1dcf40021dff20ec08b62241d8a2dca78a39bfc6a3734b529fcfbf1afdef5a` |
| `desktop-restricted.png` | Through-chapter-2 restricted open (2 chapters, empty recap state, no later-chapter material) | `77aed28c3955dc50b10f8400e90d47d270473c2ec1600a1e9af092508b5d2d77` |
| `mobile-atlas-fixture.png` | Mobile fixture atlas with Wren selection preserved across tabs | `09efa87bd89e2f25824382c0900f656c5c1e80f1188a4b77da1152607716eedf` |
| `mobile-remote.png` | Mobile remote open showing the same F1 status line | `e270f868f778af56fe3016bef1784eea188ffa79ef2b3948ac060cb30bd3ad31` |

(Full-size originals were kept only in the operator's
`/tmp/opencode/t87-shots/`; the completed question panel
itself scrolled above the viewport in its capture — the
citation dialog frame above plus the server snapshot are the
evidence for the answer.)

### Final host state

- Container `sagabreaker-sagabreaker-1` Up (healthy) on the
  digest above after the one planned T8.7 restart;
  `provider=configured`; siblings untouched.
- Charge ledger **9 rows** (Δ+3 this task: 1 question + 2
  recap-fallback calls), all settled at 0 nanos, none pending.
- The disposable private work was deleted (`204`, re-open
  404). Reading sessions/analyses/questions created by the
  verification profiles are ordinary caller rows. No other
  host, DNS or Traefik state was changed; no code was changed.

### Sign-off status

The done-when (“a fresh session browses without inference.
Reconnects do not duplicate charges. Private uploads are
isolated, spoilers remain hidden, and stable links survive
restart. No secret or private text appears in public assets.”)
is met **except** the atlas browsing it presumes: a fresh
session *can* browse source text and ask questions with zero
inference, reconnects do not duplicate charges, private
isolation / spoiler sweeps / restart link stability / secret
scan all pass — but storyline, relationships, recap and
continuity for any remote book are unreachable in the live UI
(F1), the public edition's UI storyline would still be empty
after F1 (F2), and restricted recap generation fails (F3).
**Do not sign off the public demo task (#65, blocking #67)
until F1 (and preferably F2/F3) are remediated and re-verified
from a fresh browser.**

### Remediation (T8.7 fix round, same day)

The FAIL rows above are history; this subsection supersedes
them where the rerun says so. Fixes were made on
`codex/t8-7-verify-public` (uncommitted at time of writing, for
orchestrator review), redeployed, and re-verified from fresh
browser profiles. No secret values appear here.

**F1 — passcode propagation + unlock flow (fixed, verified).**
The gate-protected web POSTs now send `X-Passcode` when the app
holds one: `provisionAnalysis`
(`web/src/lib/atlas/storyline/api.ts`), `generateRecap`
(`web/src/lib/recap/api.ts`) and `requestChapterDetail`
(`web/src/lib/atlas/explorer/api.ts` — API-unit-verified only:
the app passes no `onRequestDetail`, so detail promotion has no
production caller yet), mirroring question creation. `AtlasApiError` gained a `code` field parsed from
`error.code` so clients can match `passcode_required`
precisely. In `App.svelte` the passcode became shared app
state (bound into `Questions`, which previously owned a private
copy): a first provision attempt that answers 403
`passcode_required` now shows an unlock prompt in the status
area (password field + **Unlock atlas**, with an honest
`Passcode not accepted — try again.` hint after a wrong entry)
and retries provisioning on submit — the permanent
`Atlas preparation unavailable.` now appears only for
non-passcode failures. A 403 from recap generation surfaces
the same prompt (the panel Retry then replays the identical
idempotency key with the passcode sent). The 503-disabled
receipt handling is unchanged.

**F2 — relations wiring (fixed; live Bell data honestly empty).**
`App.svelte` no longer hard-wires `transitions: []`: once the
overview cast exists it fetches the current relations fold
(`GET …/atlas/relations`, stored read, sequence+scope guarded)
and feeds those transitions to the explorer, so the
Relationships slider scrubs real transitions when they exist.
Verified in tests with a mock relations payload (edges render,
Home/ArrowRight/End scrub 0→1→2 edges). Live against the
public Bell edition the endpoint answers 200 with
`transitions=[] edges=[]` — the scenes stage has never run for
this edition (no HTTP route exists to run it) — so the panel
renders the cast nodes (Mina/Wren/Teo) with the slider
disabled at `0 edges`, and Storyline keeps its honest
“still building · Scene stage: pending” empty state while
cast/beats render via Relationships and Story chronology.
Populating live edges needs a scenes precompute decision
(above), not more wiring.

**F3 — recap fallback truncation (fixed, verified live).**
Diagnosis confirmed the cap: `internal/reader/ask.go`
`askRequest` (used by both streamed questions and the recap
fallback Q&A) capped output at 4096; the failed T8.7 second
fallback call recorded reasoning=output=4096 (budget spent
reasoning, JSON never emitted). Raised to **16384** (the recap
stage cap; claim-JSON reply bounds unchanged: ≤32768-byte text,
≤3 claims, ≤2048-char answer spans). New Go test
`TestAskRequestOutputCap` asserts the wire `max_output_tokens`
is 16384 on a live question-shaped request.

**Tests:** `gofmt` clean, `go vet ./...` clean,
`go test -race ./internal/reader/` pass, full
`go test ./... -count=1` pass; web `npm run check` 0 errors,
`npm test` 250 passed (incl. new header/code client tests, the
shared-passcode Questions test, an App test driving
403 → prompt → wrong passcode → Unlock → header retry → atlas,
and an App test driving fetched transitions through the
slider), `npm run build` chunks sane (`index` 481,548 B /
gzip 175 KB; the 742 KB three.js chunk is the pre-existing lazy
constellation chunk).

**Redeploy.** Image built locally:
`sha256:9951dc72a944c377fa0dfa6d6468163a4e20df1e33757b45ab4c78f2f12132b0`
(tags `sagabreaker:t87-fix` + `sagabreaker:local`; local smoke
in fixture mode served the new bundle with the unlock UI).
Pre-deploy backup
`sagabreaker-backup-pre-t87fix-20261213.tgz` (213,754 bytes,
sha256
`65c53d70a030145ff901b15cf1b920a7df371acea48c19c7d3bf714a0d9014ae`).
Transferred and digest-verified identical on foleyflow, retagged
`:local`, `docker compose … up -d --force-recreate sagabreaker`
(prod override). Rollback retained:
`sagabreaker:t86-fix` = `sha256:0a48aa5e…` on the host (retag to
`:local` + force-recreate, as in T8.5). Post-deploy: container
`(healthy)`, in-container and edge `/healthz`+`/readyz`
`configured`, new bundle `assets/index-BMKlGwVj.js` served,
all seven app-sibling containers + Traefik (eight others total)
untouched.

**Re-verification (fresh profiles; round ledger 9 → 13, Δ+4,
the authorized round cap; composition below).**

| Rerun flow | Result | Evidence |
|---|---|---|
| Whole-work unlock → atlas | PASS | Provision sequence `[403, 201]`; unlock prompt field verified `type=password` (filled value never logged/screenshotted); Relationships nodes Mina/Wren/Teo render, stages `Overview: committed` (others pending, honest), Storyline empty-state is the scenes-pending message; Wren node selects; chronology beat → **Open selected passage** → ch.1 dialog with highlight (77 chars). Ledger Δ0 across the whole flow (public replay) |
| Relationships slider (live Bell) | PARTIAL (data absent, F2) | Panel renders cast nodes, slider disabled at `Before the first recorded change · 0 edges`; relations GET 200 `transitions=[]` (above). Scrub behaviour itself is test-proven with transition-bearing payloads |
| Restricted (through=2) unlock + recap Generate | PASS | Unlock retry provisioned `start:true` at through=2: **+1 call** (restricted overview dispatch; interim UI stage read `uncertain` while the charge was pending; the job then **committed** and settled — input/output/reasoning 1051/5442/4097, actual 0). UI **Generate recap** then succeeded first try (POST 200, ~40 s): **+3 calls**, the fallback Q&A trio (582/726/646, 578/541/487, 580/1178/1061; all settled 0) under one **committed** recap job. Panel shows through-chapter-2 sections with `From a fresh answer` provenance; marker sweep (Lúcia/Vale/seven) over restricted DOM + API bodies: **zero hits**. No retry loop was needed or attempted |
| Mobile (390×844) | PASS | Tablist present; unlock prompt usable (password field + Unlock); cast nodes render, Wren tap selects, no horizontal overflow (390=390). Ledger Δ0 |
| Zero-inference browse | PASS | Whole-work and mobile flows Δ0 end-to-end (ledger stable at each checkpoint); the only round spend is the restricted overview (1) + recap (3) accounted above |
| Restart survival | carried | Not repeated this round per instructions; T8.7 restart evidence above stands (same volume/image lineage, redeploy itself was a force-recreate that preserved all IDs) |

Ledger timeline (appended): 9 (round start) → whole unlock 9 →
restricted unlock **10** (overview reserve) → restricted settle
10 → recap generate **13** → mobile 13 → final **13** (Δ+4;
13 rows total, none pending after the overview settled).

Remediation screenshots were reviewed (empty password field
only; no secrets/private text) and kept outside the tracked
assets budget above at `/tmp/opencode/t87-evidence/` (1152px
palette PNGs): `fixed-unlock-prompt.png`
sha256 `be7084c4d7d3739d4d5a4c50a75006e0664453531c310856421615a11bc8cfb5`,
`fixed-atlas.png`
`7e82de829287d1e2fb552100bf9cf9156a44b543394d12eac2b995ddea669f85`,
`fixed-passage.png`
`55b469cf3134b77587aa7b62c8efa0f60a5441d7db2fdf1cf4d3b004def2e293`,
`fixed-restricted-recap.png`
`1617b976e28101212fd8a73fa1625807ec03f68e274088b4ee6396d22f310fef`,
`fixed-mobile.png`
`8dfad25edb2883a8a45f71952c2deed2bcbee51a8d63c7870660a1fdcce5af99`.

**Updated sign-off status.** F1 and F3 are fixed and
live-verified: a fresh judge can now unlock once, browse the
public edition's cast/beats/source with zero inference,
ask questions, and generate a restricted recap. F2's wiring is
fixed and test-proven, but the live Bell relationships remain
honestly empty until a scenes precompute exists (no HTTP
route; an operator decision with its own call budget), and
Storyline lanes likewise stay in their scenes-pending empty
state for this edition. Subject to that recorded data gap —
which the UI now states honestly instead of hiding — the
remaining #65 done-when items hold. The orchestrator decides
whether scenes precompute blocks #67 sign-off.

**Round-3 minors (web/docs only, NOT deployed).** A sticky
unlock prompt was found by review: a recap-triggered 403 showed
the prompt, but in host-`?analysis_id=` / already-provisioned
modes the provision effect early-returns, so Unlock no-opped
and even a successful recap Retry never cleared it. Fixed in
`App.svelte`: recap success now clears `passcodeNeeded`/
`passcodeRejected` (a gated POST accepting the passcode is the
proof), recap 403 sets the rejected hint symmetrically, and
both provision early-return branches clear the prompt when a
retry lands there. Regression test: host-analysis mode,
recap POST 403 without passcode → prompt → Unlock with the
correct passcode → recap Retry succeeds → prompt gone. Also
corrected the sibling count above (seven app siblings +
Traefik) and the stale `Atlas.svelte` comment (relations are
now wired in App; detail promotion remains caller-less,
API-unit-verified only). **Production still runs the
`9951dc72…` image without this minor fix**; it rides the next
deploy whenever the reviewer schedules one. No live calls were
made for this round (ledger unchanged).

## Monitoring, scheduled backups and rollback rehearsal (T8.8)

Done 2026-12-13 (issue #66) on foleyflow: a host-side monitoring
checker and a daily scheduled backup now run under systemd, a
test alert was exercised end-to-end (delivered via ntfy and
logged, see below), and a
restore into an isolated throwaway target passed integrity,
public-link and private-control checks with production untouched
throughout. This section supersedes the round-3 note above:
current `main` (including that web/docs minor) was redeployed
first, before any monitoring work. No secret values, webhook
URLs, session material or origin address appear here.

### Release redeployed first (T8.8 prerequisite)

- Image built locally from this worktree (`main` + this branch):
  tags `sagabreaker:t88` + `sagabreaker:local`, digest
  **`sha256:f362868699e683e539358913838836b266cdb203c5c4520c3f74c9d470dcae0b`**;
  local fixture smoke served `/healthz`+`/readyz` ok and the new
  bundle `assets/index-DOvlDsLL.js`.
- Pre-deploy backup (production `COMPOSE_FILE` form):
  `sagabreaker-backup-pre-t88-20261213.tgz` (263,619 bytes,
  sha256
  `e797771dba9c39d7903d053d91f7c26dc742311b3b0b5cd3a3e1d7e0a20205ed`).
- Transferred digest-verified identical on foleyflow, retagged
  `:local`, `docker compose -f deploy/docker-compose.yml
  -f deploy/docker-compose.prod.yml up -d --force-recreate
  sagabreaker`. Rollback retained: `sagabreaker:t87-fix` =
  `sha256:9951dc72…` on the host (retag to `:local` +
  force-recreate, as in T8.5). Post-deploy: container
  `(healthy)`, in-container and edge `/healthz`+`/readyz`
  `configured`, UI 200, all sibling containers untouched.

### Architecture and schedule

Repo sources live in `deploy/monitoring/`; the host copies are
at `/srv/sagabreaker/deploy/monitoring/`, units at
`/etc/systemd/system/`. All units are additive (`sagabreaker-*`,
none pre-existed; the sibling `keystone-backup.timer` is a
different service and untouched). Both services run as root
(the checker needs Docker + the volume; the backup needs stop/
start via Compose) and are `Type=oneshot`.

| Unit | Schedule | Does |
|---|---|---|
| `sagabreaker-check.timer` → `sagabreaker-check.service` | `OnBootSec=2min`, then `OnUnitActiveSec=5min` | Runs `check.sh`: one timestamped PASS/FAIL line per check to the journal **and** `/var/log/sagabreaker-check.log` (appended; when >1 MiB at startup the last ~256 KiB are kept); exits non-zero on any failure, so `systemctl --failed` / the journal show it too. Readiness retries once after 3s (backup stop-window, below) |
| `sagabreaker-backup.timer` → `sagabreaker-backup.service` | Daily `03:15` local (host TZ is UTC), `Persistent=true` (catches up after downtime) | Runs `run-backup.sh` (see below), which calls the existing `deploy/backup.sh` in production form writing `/srv/sagabreaker/backups/sagabreaker-backup-<stamp>.tgz`, prints its SHA-256 to the journal, then `ExecStartPost` runs `prune-backups.sh` |

Host state created: `/srv/sagabreaker/backups/` (0700, root;
archives 0600 root), `/srv/sagabreaker/monitoring.env` (0600
root, holds the ntfy webhook URL — see Alerting), and
`/var/log/sagabreaker-check.log` (written by the checker).

### Monitoring checks and thresholds

`check.sh` (POSIX `sh`, `set -eu`) runs every check
independently, collects failures, and exits non-zero if any
fail. Thresholds are env-overridable via `monitoring.env`
(loaded by the service `EnvironmentFile`, optional `-` prefix
so a missing file is fine) — the *Current* column gives values
from live passes on 2026-12-13 (disk bytes are that run's
snapshot).

| Check | Signal | Fail condition | Override (default) | Current |
|---|---|---|---|---|
| `readiness` | in-container `wget /readyz` contains `"status":"ok"` (`/readyz` = `/healthz` except `503 draining` in shutdown, `internal/app`); **retried once after 3s** before failing | fetch fails (twice) or body is not ok (twice) | `SAGABREAKER_CHECK_URL` (unset = in-container; set = host `wget` that URL, test/debug only) | PASS, attempts=1 |
| `disk` | `df -P` on the volume mountpoint (`docker volume inspect sagabreaker_sagabreaker-data`) | free < 10% **or** free < 2 GiB | `SAGABREAKER_DISK_FREE_PCT_MIN` (10), `SAGABREAKER_DISK_FREE_BYTES_MIN` (2147483648) | PASS, 82% / 31,636,819,968 B free (09:33:34Z timer run) |
| `ledger` | host `python3` read-only SQLite (`mode=ro`) on `<volume>/sagabreaker/sagabreaker.db`: `inference_charges` where `day = date('now')` (UTC) — `count_today`, `sum(actual)`, pending = `actual IS NULL`, stale pending (below) | stale pending > 0, **or** `count_today > BUDGET_COUNT_ALERT`, **or** `actual_today > BUDGET_NANOS_ALERT` (only when that var is set) | `BUDGET_COUNT_ALERT` (200), `BUDGET_NANOS_ALERT` (unset); invalid values FAIL `config` (below) | PASS, count 13, actual 0, pending 0 |
| `health` | `docker inspect` Health.Status | not `healthy` | — | PASS |
| `config` | numeric override validation | any of disk/ledger/log thresholds is not a non-negative integer (fail-closed: FAIL recorded, documented default used for the remaining comparisons, exit non-zero regardless) | — | absent in normal runs |
| `forced` | synthetic | only when `SAGABREAKER_FORCE_FAIL=1` | test-only, never set permanently | absent in normal runs |

Backup-overlap note: the daily backup stops the container for
~2s (`backup.sh` stop-copy-start). A 5-minute check landing in
that window can FAIL readiness (and possibly health) once even
though nothing is wrong; it self-clears on the next run. The
readiness retry-once-after-3s makes this rarer (the backup
stop is normally shorter than the retry gap), but a single
FAIL confined to the 03:15 backup window with a PASS five
minutes later needs no action. The ntfy alert for such a
transient, if it fires, is expected noise of the same kind.

Free-rate reality (until 2026-12-25; see [Savant prices](#savant-prices)):
production ran `SAGABREAKER_RATES_NANOS=free`, so every settled `actual` was 0
and the hardcoded daily cap never bound (T8.3/T8.6).
With real prices the nanos check can fire once `BUDGET_NANOS_ALERT`
is set; until then **the operative budget signals are
the daily count and stale-pending** — a runaway loop shows up
as count, an unconfirmed provider outcome as stale pending
(reconcile per “Provider outage and budget exhaustion” above;
never blindly replay).

Pending staleness approximation: `inference_charges` has a UTC
`day` but **no timestamp column**, so “pending older than 1h”
is approximated as pending rows with `day < today` (UTC). A
charge reserved today is normally in flight for
seconds-to-minutes (T8.7 observed one settle within a check
interval) and is reported (`pending=`) without failing; a
still-pending charge from a previous UTC day is unambiguously
stale (at most minutes over-eager in the first minutes after
UTC midnight) and fails. A future migration adding a timestamp
should tighten this to a true 1h age.

### Alerting and ownership

- **Owner:** the operator / repository owner (the root-SSH
  holder on foleyflow — the institution named as rollback owner
  since T8.1). There is no second on-call identity on this host.
- **Webhook (ntfy, delivered + logged):**
  `SAGABREAKER_ALERT_WEBHOOK` in `/srv/sagabreaker/monitoring.env`
  (0600 root) holds an ntfy URL `https://ntfy.sh/<topic>` whose
  topic was generated server-side on the host
  (`openssl rand -hex 24`, topic `sagabreaker-<48 hex>`) and
  written without ever being printed. On failure the checker
  derives the topic from the URL's last path segment and POSTs
  ntfy JSON `{"topic":…,"title":"sagabreaker check failed",
  "message":"sagabreaker check failures=<n> checks:… <ts>"}`
  to the URL's base (`https://ntfy.sh/`; any self-hosted ntfy
  base works the same way), 5s timeout, and logs
  `INFO alert webhook_delivered mode=ntfy`. A URL whose topic
  does not parse falls back to a generic webhook POST of
  `{service,checks,failures}` JSON. Delivery never masks the
  check result: a failed POST logs `WARN alert webhook_failed`
  (no URL/topic in the log) and the exit code stays the check's.
  Passing runs send nothing. The journal, failed oneshot state
  and `/var/log/sagabreaker-check.log` remain the durable record.
- **Operator subscription:** the topic is a secret shared only
  between the host file and the operator. To subscribe, retrieve
  the webhook line **on the host** over SSH
  (`grep SAGABREAKER_ALERT_WEBHOOK /srv/sagabreaker/monitoring.env`
  — operator-side only, never in chat/tickets/repo), take the
  segment after `https://ntfy.sh/`, and subscribe to that topic
  in the ntfy app or at ntfy.sh. Never commit, print or share
  the topic; rotating it is the same server-side generation +
  file rewrite, then subscribe to the new topic.
- **Review cadence:** alerts are now push-delivered, but still
  review the log at least daily and after every deploy
  (`tail`/grep the log for `FAIL`) — ntfy.sh is an external
  best-effort relay, and the log is the record of delivery or
  of a `WARN alert` transport failure.

### Scheduled backups and retention

- `run-backup.sh` exists because an inline
  `ExecStart=/bin/sh -c '… $(date +%Y%m%d…) …'` failed on first
  manual trigger: systemd expands `%`-specifiers (`%Y`, `%m`, …)
  before the shell runs, mangling the archive name (the failure
  happened at `backup.sh`'s temp-file step, **before** the
  service was stopped — production untouched, verified healthy
  immediately after). The wrapper script (no `%` in the unit)
  is the fix; `systemd-analyze verify` passes for these units on
  the host (only unrelated pre-existing host warnings).
- Retention (`prune-backups.sh`, `ExecStartPost`): prints the
  `sagabreaker-backup-*.tgz` list before and after, keeps the
  newest `SAGABREAKER_BACKUP_KEEP` (7) files regardless of age,
  and deletes older files beyond those 7 that are more than
  `SAGABREAKER_BACKUP_RETENTION_DAYS` (7) days old. Only that
  pattern directly inside the backup directory is touched;
  pre-T8.8 manual backups in `deploy/*.tgz` are **not** pruned
  by it and remain until manually expired.
- Verified by manual trigger
  (`systemctl start sagabreaker-backup.service`): new archive
  `/srv/sagabreaker/backups/sagabreaker-backup-20261213091416.tgz`
  (263,624 bytes, 0600 root in the 0700 directory, sha256
  `2e679ca249afbeacfbca1ff1e54c91656c5a1e7f8bdd611f617739338f583a5d`,
  also printed to the journal by the service), prune listed
  before/after (1 kept), service restarted healthy, and
  `systemctl list-timers` shows the next run
  Mon 2026-12-14 03:15:00 UTC.
- Protection scope, honestly: same-host 0700/0600 storage
  protects against service accidents and casual reads, not host
  loss. Copying `/srv/sagabreaker/backups/` off-host (operator
  workstation or object storage) is the remaining follow-up for
  full disaster recovery; until then the manual `deploy/*.tgz`
  copies and the scheduled set share the host's fate.

### Restore and image-rollback runbook (consolidated)

1. **Back up first** (every deploy, retag or schema-risky
   change), production form from `deploy/`:
   `COMPOSE_FILE=docker-compose.yml:docker-compose.prod.yml
   ./backup.sh /srv/sagabreaker/backups/sagabreaker-backup-<stamp>.tgz`
   (or trigger `systemctl start sagabreaker-backup.service`).
2. **Image rollback:** retain every release tag on the host;
   Compose pins `sagabreaker:local` (no image env override), so
   `docker tag sagabreaker:<prev-tag> sagabreaker:local` then
   `docker compose -f deploy/docker-compose.yml
   -f deploy/docker-compose.prod.yml up -d --force-recreate
   sagabreaker`, then re-verify `/healthz` (`configured`), UI
   and asset. Current retained tags: `t88` (= `:local`, running,
   digest above), `t87-fix` (`9951dc72…`), `t86-fix`,
   `39c430e`. Roll forward by retagging `t88` back the same way.
3. **Data restore:** production form with `--force` (volume is
   non-empty in production; preflight refuses corrupt/wrong-
   layout archives before touching anything — see “Backup and
   restore” above):
   `COMPOSE_FILE=docker-compose.yml:docker-compose.prod.yml
   ./restore.sh --force <archive>`. Treat archives as sensitive
   (private originals inside); an erase is undone by restoring
   a pre-erase backup.
4. **Downgrades are not migration-safe:** if a newer release
   already migrated the schema, restore the pre-upgrade backup
   instead of running the older image against it.
5. **Rehearse safely first** whenever the risk warrants it:
   restore into an *isolated* target exactly as in the rehearsal
   below (unique `sagabreaker-rehearsal-*` container/volume/
   network, internal network, no key, `LIVE_QUESTIONS=false`),
   verify there, and only then touch production. Full site
   rollback (backend + DNS) remains the T8.4 procedure.

### Rollback rehearsal (isolated, production intact)

Executed 2026-12-13 on foleyflow against the scheduled backup
above. Production was not stopped, recreated or written to by
the rehearsal (ledger 13 before and after, same healthy digest
`f3628686…` throughout; siblings untouched).

- **Method.** Extract the backup to
  `/tmp/sagabreaker-restore-rehearsal-<suffix>/` (host-side
  copy for the integrity check); populate a throwaway volume
  `sagabreaker-rehearsal-data-<suffix>` by streaming the same
  tarball into a one-off `sagabreaker:t88` container
  (`--network none`, the `restore.sh` staging-swap pattern, so
  modes/ownership land as uid 10001 / 0700); run
  `sagabreaker-rehearsal-<suffix>` from `sagabreaker:t88` on an
  **internal-only** bridge network (no host ports, no external
  route), read-only rootfs + tmpfs `/tmp`, with **no API key or
  passcode passed** and `SAGABREAKER_LIVE_QUESTIONS=false`
  (`/healthz` confirms `provider=disabled` — no provider call
  is possible by construction, not just by policy). Duration
  measured from extract start to first `200 /readyz`:
  **1.1 s** (0.5 s poll granularity; the archive is ~258 KiB).
- **Integrity:** `PRAGMA integrity_check` on the extracted copy
  (host `python3`, read-only) = `ok`; copy ledger = 13 rows;
  the public Bell work row is present exactly once.
- **Public links:** a fresh reader cookie in the rehearsal
  container opens the Bell work by its production ID
  (`POST /works/{id}/open` → 200, same ID
  `1d0def1932c393e7720fde6ee2d46986`, “The Bell Book”);
  provision `{"start":false}` → 201 (rehearsal-only analysis
  `b9d276cf…`); atlas GET 200 as the honest partial projection
  (655 bytes — with extraction disabled there is no mode to
  replay the cast locally; see Limitations); stored source
  chapter 1 → 200 containing the chapter's Mina/Wren text.
  Unauthenticated `GET /works/{bell}` → 404 (cookie-scoped);
  a second reader opens the public work (200) but gets 404 on
  the first reader's analysis and on the publisher-owned
  analysis ID.
- **Private controls:** a disposable private work created
  (201, rehearsal-only ID) under reader A in the rehearsal copy
  opens 200 for A, and **404 for reader B**; B's foreign-atlas
  and publisher-analysis reads are likewise 404 (above).
- **Teardown:** rehearsal container, volume, network and scratch
  directory all removed (verified absent afterwards); the
  disposable work died with its volume. Production ledger
  unchanged (13 → 13) and container healthy on the same digest
  after teardown.

### Alert test (forced failure → ntfy delivery) and round-2 hardening

Round 1 exercised the alert path log-only (no webhook existed).
Round 2 configured the real ntfy webhook (above) and hardened
the checker; the delivery evidence below supersedes the
round-1 log-only claim. Exercised on the host (each failing
run: nonzero exit, timestamped FAIL line in stdout **and** the
log file, other checks still reporting independently):

- **Delivery proof:** baseline poll of the topic
  (`GET https://ntfy.sh/<topic>/json?poll=1`, topic read
  server-side from `monitoring.env`, never printed) showed
  **0 messages**. `SAGABREAKER_FORCE_FAIL=1 check.sh` then
  logged `INFO alert webhook_delivered mode=ntfy failures=1`
  (exit 1), and the re-poll showed **exactly 1 message** with
  title `sagabreaker check failed` and message
  `sagabreaker check failures=1 checks: forced …`.
- **Positive path sends nothing:** a passing run
  (`systemctl start sagabreaker-check.service`, manual trigger)
  re-polled at still **1 message** — the webhook fires on
  failure only. (A later timer-fired passing run likewise added
  none; see Verification evidence.)
- Threshold smokes (round 1, still valid): disk
  `SAGABREAKER_DISK_FREE_PCT_MIN=99` → `FAIL disk` only;
  `BUDGET_COUNT_ALERT=1` → `FAIL ledger` (count_today=13) only;
  dead `SAGABREAKER_CHECK_URL` → `FAIL readiness` only, now with
  `attempts=2` after the 3s retry (measured 3.1s locally).
- Dead-webhook smoke (round 1 form): a refused webhook URL +
  `FORCE_FAIL` logs `WARN alert webhook_failed`, exit still the
  check's 1 — alert transport failure never masks the result.
  Locally in round 2, a capture server proved both payload
  branches: ntfy JSON `{topic,title,message}` POSTed to `/`,
  and the generic `{service,checks,failures}` fallback for a
  URL whose topic does not parse.
- **Numeric fail-closed:** garbage overrides
  (`BUDGET_COUNT_ALERT=garbage`, `BUDGET_NANOS_ALERT=xyz`,
  `SAGABREAKER_DISK_FREE_BYTES_MIN=-5`, also `=1.5`/`=abc`
  locally) each record `FAIL config … not_a_non_negative_integer
  using_default=…`, the remaining checks run against the
  defaults (all PASS on the host), and the run exits 1 — never
  a silent disable.
- **Log tail retention:** local smoke with a 5027-byte temp log
  (max 1000, keep 200): the head marker was gone, the tail
  marker retained, `INFO log_truncated … kept_tail_bytes=200`;
  the copy-back preserves the log's inode/mode. (Round 1
  discarded the whole log at the cap; round 2 keeps the tail.)

### Verification evidence (T8.8) and final host state

- Checker via systemd: journal and `/var/log/sagabreaker-check.log`
  show all-PASS runs (readiness, disk 82% free, ledger
  13/0/0, health) with `status=0/SUCCESS`, including genuine
  timer-fired runs (09:18:57Z round 1; 09:33:34Z with the
  round-2 script, after which the ntfy poll still showed only
  the one forced-fail message); timer enabled, next runs every
  5 minutes.
- Backup timer enabled; manual `systemctl start
  sagabreaker-backup.service` produced the archive + journal
  SHA-256 above and pruned (kept 1); next scheduled run
  2026-12-14 03:15 UTC.
- Rehearsal: 17/17 checks PASS (integrity, ready in 1.1 s,
  public open/provision/source, unauthenticated 404,
  cross-reader/private/publisher 404s, prod unchanged), full
  teardown verified.
- Final state: `sagabreaker-sagabreaker-1` healthy on
  `f3628686…`, ledger 13 rows (no live calls made by T8.8),
  images `t88`/`:local` (running) + `t87-fix` retained, timers
  `sagabreaker-check` (5 min) and `sagabreaker-backup` (daily
  03:15) enabled, scheduled backup present in
  `/srv/sagabreaker/backups/`, siblings and Traefik untouched.
- Round 2 (ntfy): poll baseline 0 → forced-fail delivery
  exactly 1 message (title/message above) → passing manual run
  still 1; `monitoring.env` holds exactly one webhook line
  (verified by key count + URL/topic lengths only, 0600 root);
  garbage-threshold smoke on the host FAILed `config` x3 with
  all real checks PASS and exit 1.
- Local checks: `sh -n` clean on all the new scripts (plus a
  prune smoke: newest-7 kept regardless of age, >7d beyond
  those deleted, unrelated files untouched); checker smoke
  against a throwaway local container passed
  readiness/health/forced-fail collection (disk/ledger fail
  locally only because the rootless local Docker paths are not
  host-readable — both pass as root on foleyflow); round-2
  local smokes for the capture-server payload branches,
  garbage numerics, tail retention and retry timing (§ Alert
  test); compose config validation and `go vet` unaffected
  (no Go changes). No `shellcheck` binary is available locally
  or on the host, so `sh -n` plus the executed smokes above are
  the shell evidence.

### Limitations / follow-ups (T8.8)

- **Alert delivery depends on ntfy.sh** (external best-effort
  relay; messages are cached there only briefly). Failure of
  the POST is logged as `WARN alert` and never affects the
  check exit code; the daily log review remains the durable
  backstop. The topic is a host-only secret — anyone who learns
  it can subscribe or publish; rotate it server-side if exposed.
- **Backups share the host disk** — off-host copy of
  `/srv/sagabreaker/backups/` remains to be arranged.
- **Pending-age is a day-granularity approximation** (no
  timestamp column in `inference_charges`); tighten with a
  future migration if precise 1h alerting is ever required.
- **Rehearsal atlas is partial by design** in disabled mode
  (`start=false`, no admission): cast replay needs a
  `start=true` dispatch, which the isolated rehearsal
  deliberately cannot do. Stored-source + open/provision
  evidence covers the restore; a live-configured rehearsal
  would be needed to re-prove cast replay post-restore.
- Retention prunes only the scheduled-backup directory;
  hand-made `deploy/*.tgz` backups still expire manually.

## Demo recording remediation: alias-drop fix, redeploy, final attempt (T8.9)

Done 2026-12-13 (issue #67) on branch `codex/t8-9-demo-finalize`
(uncommitted at time of writing). No secret values appear here.

### Failure fixed (code)

The T8.9 rerun’s restricted overview failed whole-candidate on one bad
alias quote: `character "c2" alias 0: atlas: invalid overview
candidate: quote is rejected inside the limit`. Fix in
`internal/atlas/cast.go` (`parseCandidate`): an alias whose fields/name
are malformed, whose quote does not verify Exact inside the limit, or
whose quote does not contain the alias token is now **dropped**
(candidate order preserved minus dropped aliases; `c.Aliases` filtered
in place so all parallel alias indices stay aligned) and the character
publishes on its first-appearance evidence. First-appearance quote
failure stays fatal. Dropped alias quotes were already tallied by the
evidence resolver (rejected/ambiguous; exact when only the
contains-alias check fails); structurally dropped aliases never reach
resolution. The strict published-projection path stays fail-closed via
its alias-count mismatch check. No prompt edit: `prompts/overview.md`
already requires an exact quote containing the alias, and the prompt
version is hashed into stage cache keys — editing it would have busted
the whole-work public replay the recording budget relied on.

Tests: new `TestBadAliasQuoteDropsAliasNotCandidate` (invented alias
quote at through=2 → Wren publishes alias-free, rejected tallied;
exact-quote-without-alias-token → dropped; malformed alias entries →
dropped; bad first quote → still rejected; wrong-hint alias quote →
kept at resolved chapter 1). `go vet ./...` clean;
`go test ./internal/atlas/` pass, `-race` pass, full `go test ./...`
pass.

### Redeploy

- Image built locally: tags `sagabreaker:t89-fix` + `sagabreaker:local`,
  digest **`sha256:457bed2fc8afeca84a538e504e3ece0b7a156e9d470e39774d84483e480de418`**;
  local fixture smoke (healthz fixture, UI 200) before transfer.
- Pre-deploy backup (production `COMPOSE_FILE` form):
  `sagabreaker-backup-pre-t89fix-20261213101759.tgz` (314,450 bytes,
  sha256 `f79b9798bdd299eb541942720b3e8ac28ae89417155f496d113e3f205765ca8f`).
- Transferred digest-verified identical on foleyflow, retagged
  `:local`, `docker compose -f deploy/docker-compose.yml
  -f deploy/docker-compose.prod.yml up -d --force-recreate
  sagabreaker`. Rollback retained: `sagabreaker:t88` =
  `sha256:f3628686…` on the host. Post-deploy: container `(healthy)`,
  in-container and edge `/healthz` `configured`, UI 200 (bundle
  `assets/index-DOvlDsLL.js` unchanged), all eight sibling containers
  untouched, charge ledger still **17** at that point.

### Final recording attempt (ledger 17 → 20, Δ3/3 spent)

Single fresh-profile take, 1280×800: whole unlock (Δ0) → Q1 “Where is
Teo?” (+1 → 18, Verified · Chapter 2 citation opened) → restricted
overview dispatch (+1 → 19) polled past transient `uncertain` via DOM +
DB stage status — **committed in ~100 s** (the alias-drop fix working;
API gate VALID: cast Mina/Wren/Teo, 9 beats, 6 threads at through=2,
DOM + network marker sweeps zero) → **Generate recap** (+1 → 20,
projection path, exactly one call) → panel `Recap unavailable. Retry`:
the recap stage failed validation, verbatim (stored error text):
`savant: output failed schema validation: reader: invalid recap
candidate: recent_events statement 0 has words the permitted source does not`.
The take continued Δ0: whole reopen (replay, ledger 20) → chronology
name-reveal beat → chapter-4 passage with “My name is Lúcia Vale…”
highlighted → Wren node selection → “The brass token” storyline lane →
Relationships slider honestly disabled at `0 edges`.

The take is retained **locally only** as partial evidence (WebM VP9
1280×800, 219.1 s, 17,737,424 bytes, SHA-256
`e6977ffb921c8040c371607b0393a5af54a588394a9c7d668262379731f04590`);
it was **not** converted or uploaded to `/srv/sagabreaker/demo/` and no
poster screenshots were committed, because its central recap beat
visibly fails on camera. Final charge ledger: **20 rows**, all settled
at 0 nanos (`free` rates), none pending. The done-when for #67 (a
published demo recording) remains unmet; the analogous recap-side
brittleness (one ungrounded statement rejecting the whole recap
candidate) is the next remediation candidate, and any further recording
attempt needs fresh budget authorization. Detail in
[demo](demo.md) and [submission](submission.md) §7.

### Round 4: recap statement filtering, redeploy, final attempt

Same day, a recap-side remediation followed the alias-drop pattern:
in `internal/reader/recap.go`, `parseOneSection` now **drops
individual statements** failing fields, evidence (non-Exact in limit),
reference (character/thread/beat, including dangling thread refs and
not-open threads) or grounding (every-token, name-pair, canonical-name
rules) checks, publishing the survivors with provenance unchanged; a
candidate that proposed statements but has zero survivors is still
rejected whole, while a candidate that proposed none still publishes
empty as before. The fallback Q&A path shares `parseRecapCandidate`,
so its statements get the same filter, and strict published parsing is
unchanged (a dropped statement there surfaces as a section size
mismatch). The old whole-candidate rejection test was repurposed to
the new semantics (8 mutated-candidate cases now publish minus the bad
statement), plus new all-bad-rejected and fallback-filter tests:
`go vet ./...` clean, reader/atlas packages pass, `-race` pass, full
`go test ./...` pass.

Redeployed as image
`sha256:8da08a18d8a161c0acb13ef54eb9e3ab0cd7dbe61643b2fcffca0aff7b0f437c`
(tags `sagabreaker:t89-recapfix` + `:local`; local fixture smoke OK)
after pre-deploy backup
`sagabreaker-backup-pre-t89recapfix-20261213102944.tgz` (368,002 bytes,
sha256 `9c8d91c312ecef725ae38120d2dc6568f59695e0334a450df5884d7263266e52`),
transferred digest-verified, retagged, force-recreated; rollback
`t89-fix` (`457bed2fc8af…`) retained. Post-deploy healthy/`configured`,
siblings untouched, ledger still **20**.

Final recording attempt (authorized Δ≤3, spent Δ2): whole unlock (Δ0)
→ Q1 “Where is Teo?” (+1 → 21, Verified · Chapter 2 citation) →
restricted overview dispatch (+1 → 22) → DB stage **failed** within
~60 s, verbatim: `savant: output failed schema validation: character
"c2" first appearance: atlas: invalid overview candidate: quote is
rejected inside the limit`. Note the failure moved past aliases (the
alias-drop fix worked) to the core first-appearance quote, which stays
fatal by design — this is model-output nondeterminism, not the fixed
brittleness. Per instructions: no retry, **Generate recap** never
clicked, 1 authorized call unspent. Partial take retained locally only
(WebM VP9 1280×800, 81.9 s, 7,027,641 bytes, SHA-256
`5b48249385f4dea5397bc72b789843e0f1fc2e99a89aa008b91e95c0ba2ffaf8`);
not converted/uploaded, no posters committed. Final charge ledger:
**22 rows**, all settled at 0 nanos, none pending. The done-when for
#67 remains unmet: a further attempt needs fresh authorization
(expected Δ3 from the re-read baseline) and luck on the model’s
first-appearance quote — or a product decision to relax first-quote
fatalities, which this task deliberately did not assume. Detail in
[demo](demo.md) and [submission](submission.md) §7.


### Round 5: per-character filtering, redeploy, completed recording

Same day, per-character filtering completed the brittleness series:
in `internal/atlas/cast.go` (`parseCandidate`), a character whose
fields/name are malformed, whose canonical name is ungrounded, or
whose first-appearance quote fails Exact-in-limit (or does not name
them) is now **dropped with its aliases** instead of rejecting the
whole overview. Cascade: beats referencing a dropped character are
dropped; beats referencing dropped threads keep the beat with the ref
filtered; threads referenced only by dropped beats are dropped
(standalone threads survive on their own evidence). References to
never-existent keys in surviving items, duplicate entity keys, and
caps stay fatal — the dropped set is known, invented refs are schema
failures. The candidate publishes iff ≥1 character survives; dropped
quotes were already tallied by the resolver before the drop decision.
Candidate slices are filtered to survivors at return so every
parallel ov/cand index in the package stays aligned (an early version
panicked in `buildPublished` on misaligned indices — caught by tests
before deploy). Tests: new `TestBadFirstQuoteDropsCharacterCascade`
(c2 drop + beat/thread cascade both directions, all-bad rejected,
unknown-ref fatal), plus updated ungrounded/late-reveal/invalid
suites to the new semantics: vet clean, atlas+analysis+reader+store
pass, `-race` pass, full suite pass.

Redeployed as image
`sha256:7d7e6a7fa494733bab41068bcde00aedb100fafdfeb9ef15a988135964bf4bfa`
(tags `sagabreaker:t89-castfix` + `:local`; local fixture smoke OK)
after pre-deploy backup
`sagabreaker-backup-pre-t89castfix-20261213104001.tgz` (400,696 bytes,
sha256 `29c3829e89fd180ad698fde173e980e6f6381474240d0d7074587661167587c4`),
transferred digest-verified, retagged, force-recreated; rollbacks
`t89-recapfix`/`t89-fix`/`t88` retained. Post-deploy healthy/
`configured`, siblings untouched, ledger still **22**.

Final recording (authorized Δ≤3, spent Δ3): whole unlock (Δ0) → Q1
“Where is Teo?” (+1 → 23, Verified · Chapter 2) → restricted overview
(+1 → 24) **committed** (API gate VALID: Mina/Wren/Teo, 10 beats, 5
threads at through=2; DOM+network sweeps zero) → **Generate recap**
(+1 → 25, projection; rendered `From story map` with Recent
events/Open threads evidence buttons — Last appearances published
empty after filtering — evidence click → passage highlight; sweeps
zero) → whole reopen (Δ0 replay) → chronology name-reveal beat →
chapter-4 naming passage highlighted → Wren selection, brass-token
lane, honest `0 edges` slider. Post-processing: idle overview-poll
span trimmed via ffmpeg trim/concat (≈54 s cut, documented in
[demo](demo.md)), MP4 H.264 faststart 1280×800, 111.1 s, 2,079,317
bytes, SHA-256
`28d515ac1df8bde96be42453545ef0d4516f82a7fc62d14f3523a86a38c58156`,
stored at `/srv/sagabreaker/demo/demo.mp4` (0644, digest verified on
host) plus local evidence copy; posters in `docs/assets/t8.9/`
(363,525 bytes total, all viewed — passcode dots only). The video is
not committed to git and not yet published; the owner publishes it and
fills the video URL in [submission](submission.md). Final charge
ledger: **25 rows**, all settled at 0 nanos, none pending.

## Email accounts deploy (T9.1, #78)

Deployed 2026-12-13 on foleyflow: Resend one-time-code sign-in
(`internal/httpapi/auth.go`, migration `0015_accounts.sql`) with
anonymous-footprint migration on first sign-in and account-session
gate bypass on the paid routes. Image
`sha256:993edabe6dc60c16a198a55860ebb4a4ee42bc31eb2d6fd72661441dd4d72b29`
(tags `sagabreaker:t91-accounts` + `:local`; local fixture smoke OK:
session disabled without a key, generic start 200, migration 0015
applied) after pre-deploy backup
`sagabreaker-backup-pre-t91accounts-20261213.tgz` (460,491 bytes,
sha256 `a864917f6bfe449a1981fc0b0dbee2ffc167be7f1435250514e224aa12759487`),
transferred digest-verified, retagged, force-recreated; rollback
`t89-castfix` (`7d7e6a7fa494…`) retained. The Resend key was piped
from the operator keyring (`secret-tool service resend kind api`)
over SSH stdin into `/srv/sagabreaker/.env` server-side only —
verified by line count (1), length (36) and SHA-256 fingerprint
prefix match, never printed — alongside an explicit
`SAGABREAKER_EMAIL_FROM=Sagabreaker <sign-in@send.nryn.dev>` line.
Post-deploy: container healthy/`configured`, edge
`GET /auth/session` → `{"email_enabled":true,"account":null}`,
siblings untouched, charge ledger unchanged (**25 rows**, none
pending; no provider calls were made). One live acceptance send:
`POST /auth/email/start {delivered@resend.dev}` via the edge →
generic `200 {ok:true}`; the server log recorded
`email sign-in code sent status=200` (Resend accepted; log line
carries status only). `delivered@resend.dev` is Resend's simulated
inbox, so no code completion was possible from it — the full
round-trip (including migration, isolation, burn/expiry/rate limits)
is covered by the fake-Resend test suite instead. Note the schema
migration is not downgrade-safe: roll back by restoring the
pre-deploy backup, not by running `t89-castfix` against the migrated
database.

**Remediation redeploy (same day):** trusted-proxy client-IP keying
for the auth limiters (the single docker peer behind Traefik no
longer collapses every reader into one bucket; IPv6 /64), a per-IP
verify throttle (generic 401, no attempt burn), `__Host-` cookie
names with legacy fallback/rotation, pending codes no longer store
the address (`0016_account_code_retention.sql` drops the column —
applied cleanly on the already-migrated prod DB), opportunistic
expiry sweeps, and sign-out retaining local state until the server
confirms. Image
`sha256:b8e6e8e9e665256cf1a1d91386846ebb0ed21728533aa4f74fe7686c598e9e39`
(tags `sagabreaker:t91-fix` + `:local`) after pre-deploy backup
`sagabreaker-backup-pre-t91fix-20261213.tgz` (462,952 bytes, sha256
`62272992ef9c04a0ad7f73ef739399c2c9c1a865846dc893c2e36303681209b0`),
transferred digest-verified, retagged, force-recreated; rollbacks
`t91-accounts` (`993edabe…`, pre-0016 schema — restore the pre-fix
backup to use it) and `t89-castfix` retained. Post-deploy healthy/
`configured`, edge `/auth/session` `email_enabled:true`, `email`
column confirmed dropped, siblings untouched, ledger still **25**.

## Mermaid preview + operator publish deploy (T9.2, #80)

Deployed 2026-12-13 on foleyflow: lazy rendered Mermaid preview in
the relationship export panel (visibility-gated dynamic import,
strict security, sanitised SVG, code fallback) and operator
publish (`POST /works/{id}/publish` behind
`SAGABREAKER_OPERATOR_EMAILS`, `/auth/session` `operator` flag,
header Publish button for operators). Image
`sha256:63b0df8ef64667458155886b4e8d7c20bef5fb0362babb5b013b266c7a9c19be`
(tags `sagabreaker:t92-mermaid` + `:local`) after pre-deploy backup
`sagabreaker-backup-pre-t92mermaid-20261213.tgz` (693,407 bytes,
sha256 `f59a077d455fff41a262b13a4d30aeeae80b92002abcacba9c914d6f8de56f28`),
transferred digest-verified identical on the host, retagged,
force-recreated; rollback `t91-fix` (`b8e6e8e9…`) retained. An
empty `SAGABREAKER_OPERATOR_EMAILS=` line was added to
`/srv/sagabreaker/.env` (one line, value length 0, verified by
count/length only): **nobody is an operator in production yet** —
the repo owner must put their own sign-in email on that line and
recreate the service to enable publishing; until then every
publish attempt is the shared 404, and the mechanism itself is
covered by the fake-Resend Go suite plus the `operator:false`
session/manual checks below. Post-deploy: container healthy/
`configured`, edge `/auth/session` →
`{"email_enabled":true,"operator":false,"account":null}`,
siblings untouched (`kindread` 200, `ripple` 401, container
uptimes continuous), and a real-browser check on
`sagabreaker.nryn.dev` showed zero Mermaid-chunk requests before
the export panel scrolled into view, one `mermaid.core` chunk
after, and the rendered relationship diagram (Ana Ruiz/Ivo/Sana/
Tomas Vale/Mina/Rue/Lúcia Vale with mentor/estranged/kin edges)
above the unchanged code preview; the main index chunk contains
no `mermaidAPI` strings. Charge ledger: **26 rows before and
after this deploy** (unchanged by it; no provider calls were
made — note the count was already 26 when this deploy began, one
row above the 25 recorded at the T9.1 remediation).

**Remediation redeploy (same day, T9.2 round 2):** stale-preview
invalidation, rendered-diagram entity fix (decode exporter
entities for the render input only; the code preview is
unchanged), sanitizer `url()`/`<handler>` hardening, and reactive
theme re-rendering. Image
`sha256:b2c2eabb04a622bd18c6ebb0ec507fc1a071b27e9104cb64fc2287210123523b`
(tags `sagabreaker:t92-renderfix` + `:local`) after pre-deploy
backup `sagabreaker-backup-pre-t92renderfix-20261213.tgz`
(693,399 bytes, sha256
`add618797d28e08b86da5d2ad102683694ce2b8813c2cfbe0934de0431c695dc`),
transferred digest-verified, retagged, force-recreated; rollback
`t92-mermaid` (`63b0df8e…`) retained. Post-deploy healthy/
`configured`, edge `/auth/session` `operator:false`, main index
chunk has no `mermaidAPI` strings, real-browser check on
`sagabreaker.nryn.dev` rendered the relationship diagram with
zero Mermaid requests before scroll, siblings untouched, ledger
**26 before and after** (no provider calls this round).

## De-slop the reader + public library expansion (T9.3, #81)

Deployed 2026-12-13 on foleyflow from the
`codex/t9-3-deslop-library` working tree (uncommitted at time of
writing). Image
`sha256:523b8af14d4e86d3e56317e061084013ee192e5c23d4b2eea05a3c246a22dbed`
(tags `sagabreaker:t93-deslop` + `:local`, digest-verified
identical on the host after transfer) after pre-deploy backup
`sagabreaker-backup-pre-t93deslop-20261213153145.tgz` (sha256
`34a70bf6f83a6729d4df564dfe986179ff5a4af244c2ac51f1317419f5635679`),
retagged, force-recreated; rollback `t92-renderfix`
(`b2c2eabb…`) retained on the host. Post-deploy healthy/
`configured`, edge `/healthz` and `/works/public` answer, all
eight sibling containers untouched. Charge ledger **26 before
and after the deploy itself** (no provider calls were made by
the deploy; precompute accounting below).

### Changes

- **Fixture bleed removed.** The legacy Bell chart/legend in
  `Atlas.svelte` now renders only for the bundled demo (no
  `data` prop), with a "Bundled demo text — hand-authored atlas
  (not extracted)" chip; remote books never see another book's
  threads. Dead `thread`/`focusThread` props removed.
- **Public library shelf.** `GET /works/public` lists live
  public editions (`id,title,size_bytes,chapter_count`,
  title-ordered; `store.ListPublicWorks`) and the landing page
  renders them under "Library" as buttons opening the existing
  Book-ID flow — no edition ids are hardcoded in the web bundle.
  The bundled Scarlet demo entry is removed (Scarlet now comes
  from the shelf); the bundled Bell fixture stays, labelled.
- **Honest states + gates.** Scenes/relationships/continuity
  empty copy says extraction "hasn't run for this edition yet"
  when the stage has not committed (committed-but-empty keeps
  the plain copy); the `continuity` stage label exists;
  Relationships/Export panels are hidden entirely
  (one honest line) for remote scopes with no transitions;
  chronology disables Story mode with a reason when no beat
  asserts story-time and drops the duplicate unknown pill;
  Generate recap / Ask sends are disabled until provisioning
  lands ("Unlock the atlas first"; Find-phrase stays local and
  enabled); chapter detail is wired App → Atlas → Explorer
  (`requestChapterDetail`, passcode-gated, unlock prompt on
  refusal); scope-changed announcement is silent on first
  priming; recap selector hides for whole-work sessions;
  sidebar chapter numbers and the mobile header (wordmark text
  hidden <720px) fixed. Export node ids are now label slugs in
  Go and TypeScript (`n_ana_ruiz`), with `n_<sha256(id)[:8]>`
  fallback and `_2`/`_3` collision suffixes in sorted-ID order,
  byte-identical across both suites.
- **Token-aware uploads.** OpenBook shows
  `{name} · {bytes} bytes · ~{bytes} tokens (≈{%} of Savant's
  4M context — upper-bound estimate, 1 token ≈ 1 byte)` for a
  chosen file and (debounced) pasted text, an EPUB
  compressed-size caveat, and an oversize warning at
  ≥3,900,000 estimated tokens. The work index/open responses
  now echo `size_bytes` and the remote status line shows
  `· {bytes} bytes ≈ {tokens} tokens ({%} of 4M)`.

### Public editions imported + precompute (ledger Δ5 of ≤8)

Five Project Gutenberg editions join the shelf (derivation and
per-book notes in `docs/corpus.md`; stripped sizes/shas in
`corpus/manifest.json`). Precompute ran stop-first inside the
container via the corpus profile, one edition per run at
production `free` rates (`-budget-nanos 1000000000`; Monte
Cristo's priced-style input bound is 2,829,802 tokens, so
input + 32768 output fits the 4M `prepare()` bound):

| Edition | Work ID | Bytes | Chapters | Precompute outcome |
|---|---|---|---|---|
| Alice's Adventures in Wonderland (PG#11) | `5c11259eaa65bf0c7f48deec21165ca1` | 150503 | 12 | committed rev1, 20 chars; 1m51s; in 41104 / cached 0 / out 18581 / reasoning 14035 |
| The Adventures of Sherlock Holmes (PG#1661) | `58a06f6a657e530b5dd5cbef92f59b7c` | 575339 | 12 | **failed uncertain**, see below |
| Frankenstein (PG#84) | `1331efcc1270afcc1c048d1a6cd9c6f4` | 389867 | 24 | committed rev1, 18 chars; 1m33s; in 94167 /**cached 640** / out 20762 / reasoning 14598 |
| Dracula (PG#345) | `87b8956994eacebc3125c00abb06ef25` | 852816 | 27 | committed rev1, 11 chars; 5m04s; in 223004 / cached 0 / out 26444 / reasoning 20519 |
| The Count of Monte Cristo (PG#1184) | `a39ecad269d6e648f0e421493a5995de` | 2700727 | 117 (5 vols) | **failed uncertain**, see below |

Stripped-file SHA-256 (full values in the manifest): Alice
`93d669b4…`, Sherlock `cd033fef…`, Frankenstein `70e35b49…`,
Dracula `aeb04f29…`, Monte Cristo `027b4dd2…`. All five were
imported as public works regardless of precompute outcome and
appear on the shelf with correct chapter counts.

The two failures are **uncertain transport outcomes**, not
validation failures, and were not retried (an uncertain attempt
is never silently replayed — it may have been processed
provider-side). Verbatim corpus errors (also in the ledger's
`precompute_error`):

- Sherlock: `savant: unconfirmed transport outcome` /
  `analysis: uncertain attempt requires reconciliation: e61f3974e2d8207d7b1e4e720a73141b`
  (wall 5m41s; the ledger row carries null usage).
- Monte Cristo: `savant: unconfirmed transport outcome` /
  `analysis: uncertain attempt requires reconciliation: df6f1071492cc63383bc9f6b4d30c63d`
  (wall 5m41s; null usage). Both uncertain attempts stopped at
  the same ~5m41 wall time; Dracula committed at 5m04.

Ledger timeline: baseline **26** → deploy itself 26 → Alice
**27** (+1) → Sherlock uncertain **28** (+1) → Frankenstein
**29** (+1) → Dracula **30** (+1) → Monte Cristo uncertain
**31** (+1) → verification browses **31** (Δ0). Total spent
Δ5 of the ≤8 budget, all settled at 0 nanos except the two
uncertain rows (null usage/http_status 0, pending
reconciliation; never replayed). A fresh reader opening
Sherlock/Monte Cristo in the UI provisions `start:true`, which
dispatches interactive extraction for that reader's analysis —
the honest pending state shows until it commits.

### Probe-work deletion

The private junk work `probe` (`d055464efb25806850c6404e2ea1a0b4`,
21 bytes, anonymous owner) was deleted from the production
database with the service stopped, transactionally and with
foreign keys on: works row (cascading its volume/chapter/
session), its media row, and its blob file under
`originals/`. A dedicated pre-delete backup was taken first
(`sagabreaker-backup-pre-probe-delete-20261213153240.tgz`,
sha256 `4fcac8006cc934307fc1c8d0e191f6475355323abfecdde63cb6e329b61d6553`),
in addition to the pre-deploy backup above. Post-delete:
`pragma integrity_check = ok`, `foreign_key_check` empty,
works 3→2 (both public), originals hold only the two public
blobs, charges unchanged at that point (26). A post-success
backup was taken after corpus import:
`sagabreaker-backup-post-t93deslop-20261213155604.tgz` (sha256
`fc341b825818a4fdb2db357837269ce7ac28856fef9e90e6485a42ed245f2ce3`).

### Verification

- **Tests:** `gofmt` clean, `go vet ./...` clean, focused
  `-race -count=1` for httpapi/store/app/atlas/export/ingest/
  reader/corpus pass, full `go test ./...` pass; web
  `npm run check` 0 errors, `npm test` 291 passed (incl. new
  shelf/gates/detail-wiring, token-helper, slug-parity and
  priming tests), `npm run build` pass with `mermaidAPI` only
  in the lazy `mermaid.core` chunk and Three.js in its own
  lazy chunk (main index chunk clean).
- **Fresh-session API verification (host-side script, container
  network; passcode read server-side only):** ledger 31
  before/after. For each precomputed edition (Scarlet, Alice,
  Dracula, Frankenstein, Bell) a fresh session provisioning
  `start:true` replayed the shared public stage at **Δ0
  ledger** and the atlas served its cast (13/20/11/18/3
  characters, overview committed). Sherlock Holmes and Monte
  Cristo (start:false) served honest pending stages at Δ0.
  Every open response echoed the expected `size_bytes`.
- **Edge:** `https://sagabreaker.nryn.dev/healthz` →
  `configured`; `/works/public` returns all seven editions
  title-ordered with chapter counts 14/12/27/24/12/4/117; `/`
  serves the new UI. Container healthy, siblings untouched
  (uptimes continuous).

Done-when status: the shelf, de-slopped surfaces and
token-aware uploads are live, and Alice/Frankenstein/Dracula
(plus the pre-existing Scarlet/Bell) open at zero inference.
Sherlock Holmes and Monte Cristo are imported and shelved but
their precompute failed uncertain (above); per the task's
done-when those two failures are documented rather than
retried, and neither uncertain attempt was replayed.

### Remediation round 2 (same day, #81)

Deployed image `sagabreaker:t93-fix` =
`sha256:0ca4911cb4cc78ba2a46840fa3a0cd3b442e8782fdacacfeea23c3bad576b765`
(the previous `t93-deslop`/`523b8af1…` remains retained for
rollback) after pre-deploy backup
`sagabreaker-backup-pre-t93fix-20261213162711.tgz` (sha256
`2f575a68b194067dc0dad88b0259964bc86aef684d1a3cedd04f770a8c7dfc1c`),
digest-verified transfer, retag, force-recreate. Ledger was
**31 before and after this deploy** (no provider calls).

Code fixes this round:

- **Detail completion surfacing (major).** `POST …/atlas/detail`
  is async (202); App now polls the job snapshot
  (`GET …/atlas/detail/{id}`, new `fetchDetailJob` client) with
  1s→2s→5s-capped backoff under seq+scope guards (mirroring the
  storyline poll), refetching the atlas once on `committed`;
  the Explorer button stays busy until terminal
  (`committed|failed|uncertain`). Focused tests prove:
  POST 202 → running → committed surfaces detail beats with no
  remount, polling stops at terminal (counts stable), and a
  work switch mid-poll discards the poll.
- **Tail strips.** Dracula now ends at its `THE END` line
  (Grosset & Dunlap catalogue ads cut; 851,294 bytes, sha256
  `5d12b55f…`) and Monte Cristo at its final chapter line
  (`FOOTNOTES:` endnotes cut; 2,697,487 bytes, sha256
  `369c6cbd…`). Chapter starts unchanged (verified by
  `ingest.Parse`/corpus tests). Manifest metadata: Frankenstein
  provenance now includes “HTML version by Al Haines”; Monte
  Cristo author is “Alexandre Dumas and Auguste Maquet”.
- **Minors:** continuity never-ran copy when no committed stage
  is reported (incl. pre-provision `stageStatus` undefined);
  percent formatting `<0.1%` / one-decimal <10% / integer ≥10%
  shared by upload, status line and shelf; EPUB-origin imports
  label the status-line size “(archive bytes)” with no token
  segment (client-tracked upload format); `ListPublicWorks`
  no longer excludes editions for another owner's in-progress
  footprint erasure (only `erasing=0` + public), with a store
  test; relationships loading text while the relations GET is
  in flight instead of the hasn't-run line.
- **Tests:** `gofmt`/`go vet` clean; focused `-race` for
  httpapi/store/app/atlas/export/ingest/corpus pass; full
  `go test ./...` pass; web check 0 errors, 293 tests pass,
  build pass (mermaid/Three.js still lazy chunks only).

### Corpus redo (ledger 31 → 34, Δ3 of ≤3)

Stop-first, after pre-redo backup
`sagabreaker-backup-pre-t93redo-20261213162751.tgz` (sha256
`b3bac6f6492994c2ebb50d73db981b051ddb0cc8050a989638ac25fd0d214ad0`).
The old Dracula (`87b89569…`, with its committed atlas) and old
Monte Cristo (`a39ecad2…`) public works were deleted
transactionally on the host (works-row cascades, manual
`thread_beats`, Keel job-result scrub, media rows + blob files
removed, ledger entries removed in place; `integrity_check`
ok, `foreign_key_check` empty, charge rows kept). Sherlock's
round-1 pending charge was reconciled operator-side
(`actual=0`, mirroring `ResolveCharge(ref, nil)`) so its stage
could dispatch again. Then, one corpus run per book,
stop-on-fail, no second retries — **all three attempts ended
uncertain at a wall time of 5m41s** (the same cutoff as round
1; Dracula's round-1 success took 5m04s):

| Book | New work ID | Result (verbatim error) | Ledger |
|---|---|---|---|
| Dracula (new strip) | `cbfa13a43b00ca6a415ad242d72b3036` | `savant: unconfirmed transport outcome` / `analysis: uncertain attempt requires reconciliation: 0d6d1c52e6d8118d85cea8b0e8d76c8f` | 31→**32** |
| Sherlock Holmes (retry) | `58a06f6a657e530b5dd5cbef92f59b7c` (same work/analysis) | `savant: unconfirmed transport outcome` / `analysis: uncertain attempt requires reconciliation: eff7ffe418b6b2b5aaeafed3db593dfe` | 32→**33** |
| Monte Cristo (new strip) | `6460e2ba8251236c12001645a79b14b3` | `savant: unconfirmed transport outcome` / `analysis: uncertain attempt requires reconciliation: cde1b88170cfc32cf049177070d46689` | 33→**34** |

Final ledger: **34 rows** (31 + Δ3, budget exhausted exactly;
all settled 0 nanos except the new uncertain null-usage rows,
plus Monte Cristo's round-1 historical pending row — none
replayed). The three redo attempts are the only provider
calls this round; each consumed exactly one ledger row.

Post-redo state: the shelf lists all seven editions with the
new Dracula/Monte Cristo sizes and ids above. Fresh-session
verification (ledger 34 before/after, Δ0): Alice replayed its
committed cast (20 chars, overview committed) at zero
inference; Dracula/Sherlock/Monte Cristo serve honest pending
stages (`start:false`, no dispatch — the round budget was
spent). Note the redo traded Dracula's round-1 committed
atlas for the corrected strip: the new Dracula edition has no
committed atlas until a future precompute succeeds (its UI
`start:true` provisioning dispatches interactive extraction
for the reader). Post-success backup:
`sagabreaker-backup-post-t93redo-20261213164653.tgz` (sha256
`6b77d015e03113516240a4f99752b1f56beabeb18c683d607ab0f067b84912d3`).
Container healthy/`configured`, edge answers, siblings
untouched. The repeated identical 5m41s uncertain cutoff
(round 1: Sherlock + Monte Cristo; round 2: all three) is the
pattern to investigate before any further large-input
precompute spends — calls that finish faster (Alice 1m51s,
Frankenstein 1m33s, Dracula round 1 at 5m04s) commit.

### Remediation round 3 (same day, #81) — current release

Deployed image `sagabreaker:t93-fix2` =
`sha256:c6f64c85015305d6a73a55c1ddd881431a2a35175292c03233d63705d97527fb`,
superseding round 2's `0ca4911c…` as the current `:local`
(the older tags remain retained on the host for rollback, in
the usual retag-to-`:local` + force-recreate form). Pre-deploy
backup `sagabreaker-backup-pre-t93fix2-20261213171739.tgz`
(sha256
`d617cb40bc54d1cb286f46ea0d963a55b1a36fe1d69f80493f4a39bbf7bfe078`);
digest-verified transfer, retag, force-recreate. Ledger **34
before and after** (no provider calls this round). Post-deploy:
healthy/`configured`, `/works/public` shelf intact, UI asset
chunk changed (`index-WznHrF4f.js` → `index-DbRbB4fd.js`),
siblings untouched.

- **Detail-poll unmount leak (major).** The detail poll's
  `AbortController` is now hoisted to component scope;
  `onDestroy` bumps `detailSeq` and aborts it, the signal is
  passed into `fetchDetailJob`, and the sleep/fetch unwind
  promptly on abort. Regression test: unmount mid-poll → job
  GET count frozen. `App.test.ts` was run three consecutive
  times green (37 tests each) plus the full web suite (294).
- **Deterministic detail-key retry trap (minor, server).** In
  `DetailService.Promote`, a same-key retry landing on a
  terminally *failed* job now falls through and mints a fresh
  job (replacing the key mapping; via the byWork branch it
  converges on a committed twin when one exists) instead of
  replaying the failure forever — mirroring the existing new-key
  semantics. Committed, queued/running and uncertain jobs
  still replay identically; a different payload under the same
  key still conflicts (409). Tests cover failed→fresh dispatch,
  committed→replay Δ0, running→same job, and payload conflict;
  the two pre-existing assertions encoding the old
  replay-the-failure behaviour (analysis + HTTP suites) were
  updated to the new semantics.
- **Tests:** `gofmt`/`go vet` clean; focused `-race` for
  httpapi/app/atlas(+analysis) pass; full `go test ./...`
  pass; web check 0 errors, build pass (index chunk clean of
  `mermaidAPI`; lazy chunks unchanged).

### Landing page + zero-inference gating (T9.4, #84) — current release

Deployed image `sagabreaker:t94-landing` =
`sha256:06a88495658e205a918f239b0f8e93cd22be0e2e024c975294c521465a99b1a3`,
superseding `t93-fix2` (`c6f64c85…`) as the current `:local` (older
tags retained on the host for rollback, usual
retag-to-`:local` + force-recreate). Pre-deploy backup
`sagabreaker-backup-pre-t94landing-20261214013000.tgz` (5.8M,
sha256
`6261f715138ef1e7112da2552bd1cc30cae96231dfba21a3f459fde5e34e5131`);
digest-verified transfer (`Loaded image` ID identical on the
host), retag, force-recreate, healthy/`configured`.

- **Landing (no work open):** hero with stat strip computed from
  the `GET /works/public` shelf (18 public editions at deploy;
  hero showcase = largest edition within the 3.9M oversize
  threshold, Monte Cristo 2,697,487 bytes ≈ 2.7M tokens = 67%
  of the 4M context — the Bible at 4,336,576 bytes is larger
  overall and is labelled on its shelf card instead), three-step
  how-it-works, the recorded demo film
  (`/demo.mp4`, copied from the VPS recording, SHA-256
  `28d515ac…58156` matches `docs/submission.md`; poster from
  `docs/assets/t8.9/q1-citation.png`), server-fed shelf cards
  (size/≈tokens/% of 4M; loading/error-with-retry/empty states),
  the bundled Bell demo as a distinct labelled card, the existing
  Open Book dialog (upload/paste/Book ID with token estimates),
  an honest feature grid, and footer credits (SubQ Savant
  `subq-savant-1.4`, Keel, Chaaya; repo link). The header's
  one-item work `<select>` (only the bundled Bell Book since
  Scarlet moved to the server shelf in T9.3) is gone: the header
  shows the open work's title plus a Library button, and the
  brand returns to the landing. Reader behaviour after opening a
  book is unchanged, except the chapter/passage dialog is now a
  centred modal instead of a right-side drawer, and beat surfaces
  use plain language ("What happened", happens/told stated once,
  no duplicate movement/order-unknown pills).
- **Gate policy (final):** zero-inference paths — provision
  `start:false`, committed recap/detail replays, all GETs — are
  rate-limited only. Dispatch paths (provision `start:true`,
  question create, recap generate, detail dispatch) are allowed
  by rate limit alone when the work is public, the caller holds
  an account session for their own migrated library, or the
  caller owns the work via the anonymous `saga_reader` cookie;
  everyone else (including a signed-in non-owner on a private
  work) needs the shared passcode (`403 passcode_required`).
  The web reader provisions `start:false` on open (the stored
  atlas renders with no unlock prompt), starts extraction only
  via the explicit **Start atlas extraction** button, and shows
  its single unlock prompt only for a refused live action on a
  non-owner private work. See `docs/atlas-api.md` for the table.
- **Passcode location (operator note):** the shared passcode is
  now break-glass only (generated host-side in T8.3). The
  operator can read it on the host at `/srv/sagabreaker/.env`
  (`ssh root@167.233.247.107`) if the anonymous private path ever
  needs it — the env var is `SAGABREAKER_PASSCODE` (see
  `deploy/.env.example`). Public-book abuse bound is the keel
  rate limiter plus free-tier admission.
- **Live verification (fresh Playwright profile, edge IP via
  host-resolver):** landing hero rendered, no work dropdown,
  shelf loaded (18 cards); opening *A Study in Scarlet* sent
  provision `{start:false}` with **no** `X-Passcode` header and
  showed no unlock prompt (stages honestly pending, extraction
  not clicked); `HEAD /demo.mp4` via the edge returned 200.
  Ledger **41 → 46** across verification only: Bell recap
  generate +1 (committed), the whole-work recap replay POST +3
  (the pre-existing reader Generate/Get whole-work projection
  validity mismatch dispatched three fallback calls instead of
  replaying — the Δ0 replay mechanism itself is proven by the
  backend gate-matrix tests; no reader recap logic changed this
  round), and one Scarlet live question +1 (answer completed,
  no prompt ever). Sibling containers untouched (IDs unchanged).
- **Tests:** `gofmt`/`go vet` clean; `go test ./...` passes
  except the pre-existing `internal/ingest`
  `TestOfflineEditions` failure, reproduced identically at
  clean HEAD `7a95a59` (unrelated to this change); web suite
  301/301 (run with a 30s test timeout for verification under
  host load — three default-timeout flakes pass isolated);
  svelte-check 0 errors; production build pass with mermaid and
  three still lazy-loaded chunks.

#### Remediation round 2 (same day) — current release

Deployed image `sagabreaker:t94-fix` =
`sha256:54becd5daac43ab70531a97f4d37cb92f0a8f02885a0f1b90b421c79442ef6d6`,
superseding `t94-landing` (`06a88495…`) as `:local` (rollback
tags retained). Pre-deploy backup
`sagabreaker-backup-pre-t94fix-20261214014500.tgz` (5.8M,
sha256
`24125ffed78c72f65e0cd830bb2d95f4dd0a6780a9d497787d5f8e7420781108`);
digest-verified transfer, retag, force-recreate,
healthy/`configured`. Ledger **57 before and after** (GETs
only this round — no dispatching clicks).

- **Limiter proxy parity:** `limiterOnlyHandler` now builds its
  gate with `TrustedProxies: []netip.Prefix{}` like the main
  gate, instead of keel's nil default (loopback/RFC1918 peers
  trusted, X-Forwarded-For believed). Rotating XFF from a
  private peer no longer mints fresh per-client buckets on the
  ungated branches; per-request exactly-once limiting and
  per-rule bucket separation unchanged. Regression test in
  `TestProvisionGateSplitsStartFromBrowsing`.
- **Hero stat cap:** showcase = largest shelf edition at/below
  the 3.9M-token oversize threshold (Monte Cristo, 67%), never
  the 4.3M-token Bible at 108%; oversize shelf cards carry
  "larger than a single 4M call — read & search work, atlas
  building doesn't".
- **Verified live (fresh profile, edge):** landing screenshots
  (desktop + mobile, viewed) show `18 public editions · The
  Count of Monte Cristo ≈ 2.7M tokens · 67% of the 4M context`;
  `/auth/session` and the 18-edition shelf answer; zero app
  POSTs and zero provider calls (ledger 57 unchanged); sibling
  container IDs unchanged.
- **Tests:** `gofmt`/`go vet` clean; focused `-race`
  (httpapi+app) pass; full `go test ./...` pass (16 packages,
  including the corpus/ingest fix now on this branch); web
  check 0 errors, `App.test.ts` green twice consecutively,
  full web suite 301/301, production build pass.

### Public-book open auto-start + silent open-time scope switches (T9.5) — current release

Deployed image `sagabreaker:t95-autostart` =
`sha256:eb4f1b98a87bf5495849ac95b69aa7dfaaf48cc766fea1c13efe692e0ae5cb6b`,
superseding `t94-fix` (`54becd5d…`) as the current `:local`
(older tags retained on the host for rollback, usual
retag-to-`:local` + force-recreate). Pre-deploy backup
`sagabreaker-backup-pre-t95autostart-20261214024623.tgz` (5.8M,
sha256
`526ade058ab49a7d60e4a51a6a77fe05b2c4722338cb72e0a767a296be385de8`),
prod-Compose-form `backup.sh`; digest-verified transfer
(`Loaded image` ID identical on the host), retag,
force-recreate, healthy/`configured`, in-container
`/auth/session` → `email_enabled:true`, sibling container IDs
unchanged. Ledger **57 before and after the deploy itself**.

- **Root cause (production bug):** T9.4 changed App open to
  provision `start:false` for everyone (killing the unlock
  prompt). Stages are per-analysis, though: a fresh analysis
  has no committed stages until extraction dispatches, so a
  precomputed public book opened with `start:false` showed
  `Overview/Beats/Scenes/Continuity pending — not yet
  available` forever and the poll loop stopped on the
  `not_requested` receipt. For public works `start:true` is
  what replays the shared public stage cache at Δ0 (proven
  T8.2/T8.6). Separately, `store.setScope`'s T9.3 first-prime
  suppression covered only empty→first: the landing→open path
  mounts a transient fixture scope before the remote work
  lands (and demo→remote switches behave the same), so the
  switch announced `Scope changed. Selection cleared.` on
  open despite nothing being selected.
- **Fix:** the index/open response now echoes `public`
  (additive field on `internal/httpapi`'s `index`, from
  `store.Work.Public` — verified the field did **not** exist
  on the wire before; no gate or provisioning logic changed:
  public `start:true` was already ungated by rate limit alone
  under the T9.4 `protectProvision`/`protectPaid` policy,
  `anon public start:true` test-proven). The client `Work`
  type carries `public?`, and App's open provision now sends
  `start:true` when `work.public === true` (shelf, Book-ID
  and upload opens all flow through the same effect), staying
  `start:false` for private works with the existing explicit
  **Start atlas extraction** button; the host `?analysis_id=`
  path and signed-in behaviour are unchanged. The existing
  poll-to-committed on a `started`/`running` receipt now
  engages on open for public books. `setScope` announces only
  when a selection existed before the change **and** the
  work identity stays the same (`remote:<id>` /
  `fixture:<work>` segment of the scope key; bare test scopes
  share the empty identity) — state clearing is unchanged,
  only the announcement is honest.
- **Live verification (fresh Playwright profile, desktop,
  edge via host-resolver):** landing screenshot viewed (18
  public editions, hero intact). Opening *A Study in Scarlet*
  sent exactly one provision `{"start":true}` with no
  `X-Passcode`, showed **no** unlock prompt and **no**
  `Scope changed` announcement, and the atlas populated from
  cache — `Overview stage: committed`, beat cards with cast
  names visible (Watson/Stamford in chapter 1, scrolled beats
  naming Hope, Watson, Drebber, Stangerson, Brigham Young;
  screenshots viewed); Beats/Scenes/Continuity stage rows
  remain honestly pending for this edition (they are not part
  of the overview dispatch). Ledger **57 → 57 (Δ0)** across
  Scarlet, checked after the deploy and again after a second
  fresh-profile Scarlet open. Opening *The Count of Monte
  Cristo* (single attempt, no retries) likewise sent
  `{"start":true}` with no passcode/unlock/scope announcement
  and settled at the honest `Overview stage: uncertain —
  not yet available` state (screenshot viewed, Start button
  present for a later manual retry): ledger **57 → 58**
  (exactly one new charge row today, `actual` pending/NULL,
  no usage recorded — the round's single authorized call).
- **Tests:** `gofmt`/`go vet` clean; `go test ./...` passes;
  web check 0 errors (one pre-existing warning); full web
  suite 302/302, including new coverage — shelf open
  provisions `start:true` with no passcode and no scope
  announcement, private open provisions `start:false`,
  store cases for fresh/open-over-demo/wrong-work silence
  and same-work through-change announcing + clearing, and
  the Go index response echoing `public:true`/`false`.

## Realistic token estimate for fit checks (T9.13, #97)

No live provider call and no ledger change from the code. The next deploy
does re-index already-imported Bibles once (see "What happens on deploy"
below). Earlier entries above record the one-token-per-byte behaviour that
was current at the time and are left as written.

- **Two numbers.** `savant.Budget.InputUpperBound` stays the hard cost
  bound (encoded request bytes + 1,024) used by `store.ReserveCharge`,
  `analysis.Admission` and the corpus dry run. A new
  `Budget.EstimatedInputTokens` decides fit: Latin-script bytes at 3.0
  bytes per token, other-script bytes and ASCII digits at 1 byte per
  token (digit runs tokenize into very short pieces), plus 1,024
  framing, refused as `ErrOversize` when estimate + output cap exceeds
  4,000,000. The 8 MiB request-body cap is unchanged. Source is never
  clipped.
- **Calibration.** The 3.0 ratio is more cautious than every recorded
  live count for English prose (Alice 3.66, Dracula 3.82, Frankenstein
  4.14 bytes per token, T9.3). No figure here for the Bible is a
  measurement: its 1.0M to 1.2M tokens is an extrapolation, and its
  estimate is about 1.45M tokens of source text (36% of the window; the
  corpus dry run's full overview request, with instructions and JSON
  escaping, estimates 1.51M). Monte Cristo is estimated at about 0.9M
  (0.94M for its overview request). Digits are counted densely, so once
  the Bible is opened the server's `estimated_tokens` is about 1.51M
  (38%) against the shelf's byte-only 1.45M (36%); Monte Cristo is about
  0.90M either way. Remaining limit: other dense ASCII, such as base64 or
  hex, can also tokenize near one token per byte and is still counted at 3
  bytes per token. It is not detected. The live Bible question was asked on
  2026-12-14; see "The King James Bible, live" in [evaluation.md](evaluation.md).
- **Cost reservation.** The hold is the byte bound, capped at the most input
  the window leaves after the output limit. The Bible's byte bound (about
  4.5M with instructions and escaping) is above the window, and before the cap
  its hold was always refused. It now holds just under 4M input tokens at the
  dearer of the input and cached rates, roughly 3 to 4 times its likely real
  cost. It is settled from actual usage, but a tight budget could refuse it.
- **Provider "too long".** SubQ documents no error code for it. HTTP 413 maps
  to `savant.ErrTooLong`; everything else stays `ErrFailed`. A 413 is not
  retried, and the charge stays **pending** with its reservation (the
  request reached the network and may have been billed); the billing
  reference is never replayed. Resolve a pending charge by hand. A proxy can
  return 413 too, so the reader message says the book "may be" too long.
  Questions that fail this way carry the additive `reason: "too_long"`, and
  atlas jobs report `failure_code: "too_long"`. `POST /works/{id}/open`
  (and the create response) gained an additive `estimated_tokens`: the same
  script-aware estimate for the whole book, which the web status line shows
  in place of its byte-based figure. The shelf stays byte-based and assumes
  Latin text.
- **Bible chapters.** 66 books via a narrow ingest rule (see
  `docs/corpus.md`); every other edition's segmentation is pinned by
  `TestEditionsSegmentationPinned`.

### What happens on deploy: re-indexing Bibles imported before T9.13

A work imported before the Bible rule was added still has its original
one-chapter index in the `chapters` table (one uncertain "Full text" row),
although `store.Document` now parses 66 books. Left alone the shelf would say
1 chapter and "through chapter 2" would be refused.

- **When.** On start-up `app.New` calls `Store.UpgradeFallbackIndexes`, before
  the listener opens, so the public shelf count is right for the first request.
  It selects only public works whose whole stored index is that single
  uncertain "Full text" chapter (a query over two small tables), so
  start-up parses only those few works, not the library. A private copy is
  upgraded the first time its owner opens it (`POST /works/{id}/open`) or
  changes its limit, by `Store.UpgradeFallbackIndex`. Each work is parsed at
  most once per process (an in-memory memo keyed by work and edition hash), so
  a book with genuinely no headings is not re-parsed on every open.
- **Narrow.** It acts only if the stored index is exactly one uncertain
  "Full text" chapter and the current parse of the immutable original gives
  more than one chapter, at least one certain. An index with any real chapter
  is never touched. It runs in one write transaction that re-checks that state
  and the edition hash (and that the work is not being erased), so concurrent
  opens upgrade once and a repeat is a no-op. It replaces the work's
  `chapters` and `volumes` rows; no other table references them by key.
- **Sessions and history.** Reading sessions, messages, scope revisions, charges
  and questions are not touched, so every existing session stays valid at the
  same revision and keeps its history. A session can then be limited to a
  chapter, which used to be refused.
- **Works left as they were.** Derived data that records chapter ordinals of
  the old one-chapter index would otherwise be misread as "chapter 1" of the
  new one. If the work has any evidence rows, committed or validated stage
  projections, a stage job or session limited to a chapter, or a question
  with citations, or one that did not fail and has a chapter hint or a
  selection, the work is **kept as it is**
  (still one chapter) and the start-up log says so. Nothing is deleted or
  rewritten for it. Such a work needs an explicit decision (erase and
  re-import, or a deliberate cleanup); it is not expected for the Bible,
  which was refused for questions and atlas builds before T9.13.
- **How to check.** The start-up log prints
  `re-indexed N public works; kept as they were (they hold derived data): [ids]`
  when it did or skipped anything, and is silent when there was nothing to do.
  After deploy, `GET /works/public` should show `chapter_count: 66` for the
  Bible. In SQLite:
  `SELECT w.title, COUNT(*) FROM works w JOIN chapters c ON c.work_id=w.id WHERE w.public=1 GROUP BY w.id;`
  A public work still at 1 whose row is `Full text` with `uncertain=1` is
  either an edition with no headings (normal) or one listed as kept. Do not
  roll back to a binary older than the Bible rule after this runs: it would
  parse one chapter against 66 stored rows. Restore the database from the
  pre-deploy backup if that is ever needed.
- **Cost.** One parse of the Bible (about 0.1 s) on the first start after the
  deploy; later starts only run the candidate query.

### Re-splitting the five section-headed editions (T9.19, #136)

T9.19 taught the splitter staves, acts and scenes, `THE FIRST BOOK` and bare
numeral lines (see [corpus.md](corpus.md)). Five public works still carry the
old one-chapter index, and their stored atlas stages name chapter 1, so the
narrow start-up upgrade above deliberately **keeps them as they are**
(`IndexKeptForHistory`) instead of rewriting the index under the old
ordinals. They need the deliberate path:

1. Back up the database (and `corpus-ledger.json`) as for any deploy.
2. From the deployed checkout, with the production data directory, force the
   new index. `-reindex` requires `-execute`; while the stored index is still
   one chapter it replaces the stored volumes and chapters, deletes the
   materialized chapter-1 cast (characters, beats, threads, detail beats,
   scenes, relationships, continuity findings) and supersedes committed stage
   rows stored at `through_chapter=1` (their projections were made when
   chapter 1 was the whole book: revision, projection and validated bytes are
   cleared and they return to pending; whole-work rows at `through_chapter=0`
   stay). It also clears the ledger's precompute record so a combined
   `-precompute` run rebuilds the overview instead of skipping it:

   ```sh
   go run ./scripts/corpus -root . -data-dir "$SAGABREAKER_DATA_DIR" \
     -owner corpus-publisher \
     -edition a-christmas-carol -edition hamlet -edition meditations \
     -edition the-great-gatsby -edition the-time-machine \
     -execute -reindex
   ```

   Expected, per edition:
   `reindexed work_id=... volumes=... chapters=5|20|12|9|16 (its atlas stages must be rebuilt)`.
   *Hamlet* reports 5 volumes and 20 chapters; the other four report one
   volume.
3. Rebuild the five works' atlas stages. The old analyses still refer to the
   old chapter ordinals and are not deleted by `-reindex`; a new extraction
   replaces them in the reader. Opening each book as a reader runs its stages
   (public works auto-start), or run `-precompute` with `-budget-nanos` for
   the overview alone. This is a live provider step with the usual budget.
4. Check: `GET /works/public` and
   `SELECT w.title, COUNT(*) FROM works w JOIN chapters c ON c.work_id=w.id WHERE w.public=1 GROUP BY w.id;`
   should show 5 (*A Christmas Carol*), 20 (*Hamlet*), 12 (*Meditations*),
   9 (*The Great Gatsby*) and 16 (*The Time Machine*), with every other
   edition unchanged.
5. Open each book as a fresh reader: the storyline should span the chapters
   and the spoiler limit should step through them. Roll back to the previous
   image only with the pre-run database backup, as in the Bible note.

### Re-splitting the three contents-headed editions (T9.31, #148)

#148 corrected the split of *Huckleberry Finn* (84 stored chapters, 41 of them
contents lines, to 43), *Faraday as a Discoverer* (32 to 16) and *Treasure
Island* (12 one-line parts to 6 parts and 34 chapters). The stored indexes are
old and must be replaced with the documented reindex path, as for T9.19:

```sh
go run ./scripts/corpus -root . -data-dir "$SAGABREAKER_DATA_DIR" \
  -owner corpus-publisher \
  -edition huckleberry-finn -edition faraday-as-a-discoverer \
  -edition treasure-island \
  -execute -reindex
```

Then rebuild the three works' atlas stages and drawings; the old analyses name
the wrong chapter ordinals and are not deleted by `-reindex`. Check that the
public shelf shows 43, 16 and 34 chapters, that no chapter is a contents line,
and that a spoiler limit at chapter 2 is accepted (the chapters are no longer
uncertain). The rule is described in [corpus.md](corpus.md).

### Long extraction cutoff (T9.14, #98)

Deployed on 2026-12-14. Every public book, including the three that used to
fail, then committed an atlas in production (see "T9.13 and T9.14 in
production"). The sections below were written before that deploy. Four old
charge rows stay pending: nothing from the provider confirms their cost.

#### Cause

The most likely cause is the network edge in front of the SubQ API, AWS
Global Accelerator, closing connections that carry no data for 340 seconds.
Extraction requests were sent with `"stream": false`, so after the upload the
connection stayed silent until the whole answer was ready.

**Established**

- All five failed precompute runs stopped at a wall time of 5m41s (341 s).
  The book sizes differed by almost five times (575,339 to 2,700,727
  bytes). Every committed run with a recorded time took less than 340 s, the longest being
  Dracula at 5m04s (304 s).
- On 2026-12-14 `api.subq.ai` resolved, from a development machine, to
  `99.83.234.4` and `52.223.4.14`. Amazon's published
  [address ranges](https://ip-ranges.amazonaws.com/ip-ranges.json) list both
  under `GLOBALACCELERATOR`. This was a DNS lookup only.
- AWS [documents](https://docs.aws.amazon.com/global-accelerator/latest/dg/introduction-how-it-works.html)
  a 340-second TCP idle timeout for Global Accelerator. It cannot be changed,
  and TCP keepalive packets do not extend it. At least one byte of data must
  cross the connection within the window.
- Our client did not set the limit. `Client.Do` allows 15 minutes and reports
  its expiry as a deadline, not as `unconfirmed transport outcome`. Go's
  default transport has no response header timeout. Its 90-second
  `IdleConnTimeout` covers only pooled connections with no request in flight.
  It sends no HTTP/2 pings by default. It does send TCP keepalives every
  30 seconds, which is the kind of traffic AWS says does not count.
- The two round 1 failures recorded `http_status` 0, so the connection was
  lost before any response headers arrived. A provider timeout returned as
  HTTP 504 would have been recorded as a status.
- A local test reproduces the failure: a proxy that drops idle connections
  ends a silent call with the same error. A streamed call with keepalive
  comments runs to three times the cutoff and succeeds.

**Inferred**

- That Global Accelerator closed these particular connections. The match is
  close: 340 s of silence plus about a second for startup and upload is
  5m41s. No packet capture or error detail from the failed runs exists,
  because the client discarded the error.
- That production reaches the same edge. The containers use Docker bridge
  networking, and Traefik handles only inbound traffic. No outbound proxy
  appears in the documented settings. The host itself was not checked.

**Considered less likely**

- Docker or host NAT. The keepalives every 30 seconds should keep such an
  entry alive, and nothing documented there matches 340 s.
- Unanswered TCP keepalives. Go gives up about 300 s after the last reply, so
  the path would have had to fail about 40 s into every run.
- A fixed limit on total request time at the provider. SubQ's documentation
  gives no such limit. This is the main alternative that the offline evidence
  cannot exclude, and streaming would not fix it.

**Only a live run could show** (answered under "Live result")

- that SubQ accepts `stream: true` together with a strict `json_schema`
  (its documentation implies this but never states it);
- that the documented 15-second keepalive comments really arrive throughout a
  long extraction;
- that a request longer than 340 s completes and is saved.

#### Change

Every request is now streamed. Extraction deltas stay private, and nothing is
saved until the completed event, its usage and the schema check all pass. A
lost connection keeps its charge pending and its stage `uncertain`, as before,
and is never replayed. The failure text now records the phase, error class and
timings. The request contract is in [provider.md](provider.md).

#### Live confirmation (owner approval required)

Agree the number of paid calls and the budget first. Run one step at a time
and stop at the first failure. Never repeat a failed call without a new
approval.

1. Run the two-request check in [provider.md](provider.md#live-availability-and-cache-check)
   from this revision. It sends two small streamed extractions. If they fail
   with HTTP 400, the provider does not accept the combination: stop here.
2. Back up, deploy this revision, and stop the main service as described under
   "Corpus import and precompute".
3. Reconcile the edition you are about to run (next section).
4. Dry-run Sherlock Holmes, then run it alone with `-execute -precompute` and
   the approved `-budget-nanos`. Record the wall time and token usage.
5. If it commits, do the same for Dracula, then The Count of Monte Cristo.
6. Restart the service. Record every result here, including failures. The
   "longer than 6 minutes" condition in #98 is met only if one of these runs
   actually took that long.

If a run fails, read the stage `error`:

| What it shows | Meaning |
|---|---|
| `silent` near 340 s | Still an idle cutoff: the keepalives did not arrive |
| `elapsed` near 341 s with a small `silent` | A total time limit, so the idle explanation is wrong |
| `class=deadline`, `elapsed` near 15 m | Our own limit in `Client.Do` |
| `provider failure`, with a status in the charge row | Rejected or failed by the provider, not a lost connection |

#### Live result (2026-12-14)

Run with the owner's approval at revision `82487a1` from a development
machine, with a separate local data directory. Production was not involved.

| Call | Input | Cached | Output | Reasoning | Time | Outcome |
|---|---|---|---|---|---|---|
| Small streamed extraction 1 | 3388 | 0 | 98 | 90 | 14.1 s for both | passed the schema |
| Small streamed extraction 2 | 3388 | 3328 | 64 | 56 | (same run) | passed the schema |
| Sherlock Holmes overview, whole work | 148010 | 0 | 28609 | 21600 | 379 s | committed rev1, 20 characters, one call |

- SubQ accepts `stream: true` with a strict `json_schema`.
- A call longer than 341 s completed and was saved. Sherlock Holmes had failed
  at that point twice when unstreamed. This rules out a fixed total time limit
  near 341 s and fits the idle explanation. Keepalive arrival was not recorded
  separately, so the edge closing silent connections remains an inference.
- The 379 s covers the whole tool run, including a local import of under a
  second.
- The local charge closed at 0 under the `free` rate card, which says nothing
  about what SubQ billed.
- Not shown: the same result from the production host, or for a larger book.

#### Reconciling the uncertain runs (owner approval required)

Known attempts, by billing reference:

| Run | Reference | State recorded in this document |
|---|---|---|
| Sherlock, round 1 | `e61f3974e2d8207d7b1e4e720a73141b` | Closed as 0 by the operator. No provider confirmation is recorded |
| Monte Cristo, round 1 | `df6f1071492cc63383bc9f6b4d30c63d` | Pending; its work was deleted |
| Dracula, round 2 | `0d6d1c52e6d8118d85cea8b0e8d76c8f` | Pending |
| Sherlock, round 2 | `eff7ffe418b6b2b5aaeafed3db593dfe` | Pending |
| Monte Cristo, round 2 | `cde1b88170cfc32cf049177070d46689` | Pending |
| Monte Cristo, opened in the UI (T9.5) | not recorded | Pending |

1. Back up, stop the service, and list what is open:

   ```sql
   SELECT ref, day, http_status, request_id, response_id, estimate
   FROM inference_charges WHERE actual IS NULL ORDER BY day, ref;
   ```

2. Match each row to the usage in the SubQ console by time and model. These
   attempts have no request ID, so ask SubQ support if the console is not
   conclusive. Never send an API key or book text.
3. If the provider confirms that an attempt was not billed, close it at zero:

   ```sql
   UPDATE inference_charges SET actual = 0
   WHERE ref = '<ref>' AND actual IS NULL;
   ```

4. If it was billed, store the confirmed counts. `<in>` is the total input
   including the cached tokens, which is what `ResolveCharge` stores in
   `input`, and `<cached>` is the part of it served from cache. The price
   charges `<in> - <cached>` at the input rate. `actual` uses the rates saved
   in the row:

   ```sql
   UPDATE inference_charges
   SET input = <in>, cached = <cached>, output = <out>, reasoning = <reasoning>,
       actual = (<in> - <cached>) * input_rate + <cached> * cached_rate + <out> * output_rate
   WHERE ref = '<ref>' AND actual IS NULL;
   ```

5. If neither can be confirmed, leave the row pending. The free rate card sets
   the local price to 0, but that does not show what the provider charged.
   A pending row blocks its stage: `internal/analysis/jobs.go` refuses to
   dispatch a stage that has a pending attempt and reports it as uncertain,
   so the edition cannot be built while the row stays open. The run stays
   blocked unless the owner explicitly accepts the risk of a second charge.
   Only then close the row with the step 3 statement (`actual = 0`). That
   records the attempt as free although the provider never confirmed it, so
   write in this document that the owner accepted the risk, with the date and
   the reference. The stage then runs again under a new reference, and if the
   first attempt was in fact billed, the provider charges twice.
6. Check that each update changed exactly one row, then record the evidence
   here. Once its charge is closed, a stage can run again under a new
   reference, and that run is a new paid call.

#### Still open

Sherlock Holmes, Dracula and The Count of Monte Cristo still have no saved
atlas in production. #98 stays open until this is deployed, the pending runs
are reconciled and those atlases are built.

### Atlases that lost good answers (2026-12-14)

Production answers from Savant were mostly verbatim, but our checks threw much
of them away: Hamlet and Faraday kept no beats at all, Huckleberry Finn 2 of 50.

- A quote that occurs exactly once no longer needs matching anchors (#106), and
  one added pair of quotation marks around it is ignored (#108).
- For the whole work only, a chapter number past the last indexed chapter counts
  as no hint, and a beat keeps its place when one of its characters is dropped.
  Under a reader's limit both stay strict, because a name that is not in the
  permitted text may come from the model's own knowledge of the book.
- A stage that failed our checks, or one under a new stage version that has not
  been sent yet, first rechecks the saved answer to the same request
  (`Store.EarlierReplies`) and pays only if none passes. Answers are shared
  between readers only for a whole public edition, like its cache.
- The overview is stage version v3. Opening a public book rebuilds its atlas
  from the saved answer. A private book shows its atlas again after the reader
  presses Start, normally without a new call.
- The output cap is 65,536 tokens. At 32,768 Dracula and Pride and Prejudice were
  cut off, and the narrowed retry for Pride and Prejudice returned no beats.

## Ship the redesigned reader (T9.12, #93)

Done 2026-12-14 on foleyflow. This release ships the already-merged T9.6–
T9.11 reader work (opening question, centre reading pane, Ask, spoiler
limit, peek, reading settings, WCAG 2.2 AA fixes) with no Go schema
change and no deploy-script change. No credential value is recorded here.

### Release identity and transfer

- **Source commit:** `a537f557ca3e0d1384a9ccfde46ce2d588376cc8`
  (`main` HEAD: merge of PR #112 / T9.11 WCAG fixes, and every earlier
  T9.6–T9.11 merge; the build worktree was tracked-clean — only ignored
  build output and untracked docs were outside the build context).
- **Local build:** `docker build -t sagabreaker:t9-ship -t sagabreaker:local .`
  **Image ID / digest:
  `sha256:d203b15e2ba1e9acdf3e8346ffd5c7cf6bb652ab180c63b83b3490389e5eff48`**.
  Embedded Vite asset `assets/index-CVwyiRC2.js` (also
  `index-D7mOBNN9.css`).
- **Pre-deploy backup (BEFORE activation):** from
  `/srv/sagabreaker/deploy`,
  `COMPOSE_FILE=docker-compose.yml:docker-compose.prod.yml ./backup.sh
  /srv/sagabreaker/deploy/sagabreaker-backup-pre-t912-20261214083127.tgz`
  — 8,580,407 bytes, mode 0600, SHA-256
  `ce05a938372d36ce33a2622f676cdbf0b6a4120f1ac01e57a457eb955814b666`,
  containing `data/corpus-ledger.json`,
  `data/sagabreaker/sagabreaker.db` and `data/sagabreaker/originals/`.
  The trap restarted the service healthy; no schema change is in this
  batch, so an image rollback is sufficient (no restore needed).
- **Rollback tag:** the actual pre-deploy `:local` was
  `sha256:73f908727199f8d01f5956fc33f756e1aef97584a92c4dcc44b81b147a3e1e21`
  (`t920`); it was tagged `sagabreaker:t9-rollback` before transfer.
  The older known-good `sagabreaker:t95-autostart` =
  `sha256:eb4f1b98a87bf5495849ac95b69aa7dfaaf48cc766fea1c13efe692e0ae5cb6b`
  also remains retained on the host.
- **Transfer:** `docker save sagabreaker:t9-ship sagabreaker:local | gzip -1 |
  ssh … docker load`; the host reported `Loaded image: sagabreaker:t9-ship`
  and `:local`, and `docker image inspect` returned the identical digest
  `sha256:d203b15e…` for both before any activation. No tarball was
  left on either host.
- **Activation:** from `/srv/sagabreaker`,
  `docker tag sagabreaker:t9-ship sagabreaker:local` then
  `docker compose -f deploy/docker-compose.yml
  -f deploy/docker-compose.prod.yml up -d --force-recreate sagabreaker`.
  Container came up healthy; in-container `/healthz` and `/readyz` both
  `{"provider":"configured","status":"ok"}`, `/` served
  `assets/index-CVwyiRC2.js` (200), and the eight sibling container IDs
  (`traefik`, `ripple`, `keystone`, `kindread`, `serp-relay`,
  `beforeyes`, `reprise`, `thutapi`) were unchanged before and after.
- **Concurrent deployment note:** at 2026-12-14 08:45:47 UTC, while
  verification was running, another release (`sagabreaker:t922` =
  `sha256:8aacf10f55bb9f7601b21bf53168ca750ac0252c4f4735344cd98191dea2c8f8`)
  was deployed by a different actor and became `:local` / the running
  container. It embeds the **same UI asset** `index-CVwyiRC2.js` and was
  healthy/`configured`. T9.12 did not overwrite it; `t9-ship` remains a
  retained immutable image on the host. The first-open and question
  checks below ran against the exact T9.12 image; the later UI checks
  ran against `t922` with the identical UI build.

### Gates (recorded 2026-12-14)

- `gofmt -l .` empty, `go vet ./...` clean, `go test ./...` passed
  (16 packages; `cmd`, `prompts`, `scripts/benchmark` have no tests).
- Web `npm ci` clean (0 vulnerabilities), `npm run check`: **0 errors,
  1 pre-existing warning** (`App.svelte:139` `center` not `$state`),
  `npm test`: **31 files / 375 tests passed**, `npm run build`: passed
  (Vite 8.4.2, asset `index-CVwyiRC2.js`). No `--testTimeout=30000`
  override was needed — the suite passed at the default timeout on this
  runner (the earlier 60 s allowance in this document was for busy CI
  runners).

### Live check (fresh Playwright profiles, edge via `dig @1.1.1.1`)

Two isolated persistent profiles, desktop 1280×800 and phone 390×844,
loaded `https://sagabreaker.nryn.dev` through Cloudflare edge IP
`104.21.60.113` (`--host-resolver-rules`), with full request capture.
No passcode was retrieved or printed: public-work opens, provisions and
questions carried **no** `X-Passcode` header (0 of 29 requests per
profile), and no unlock input was ever rendered. Network bodies showed
18 shelf works, `public:true` on the Scarlet index, and source/atlas
reads all 200 (the only 404s are the expected no-recap placeholder).

- **Desktop (T9.12 image):** landing hero, Savant section and library
  shelf viewed; shelf → *A Study in Scarlet* → opening dialog
  *What brings you to this book?* with all four choices; **Starting it**
  produced one `/limit` POST (through 1, revision 2) and one ungated
  `/analyses` POST (`start:true`, receipt `started`), then the chapter-1
  text pane with no dialog and no `Scope changed` announcement —
  screenshots viewed.
- **One authorized live question:** `Who is Watson?` posted without a
  passcode (202), SSE completed at revision 6 with the honest answer
  “I couldn’t find enough evidence in the visible text to answer that.”
  and **2 rejected citations** (quotes contained source italics markers,
  so no verified citation was offered); verified server-side in
  `questions`/`question_deltas`. No verified quote from the answer was
  available, and the scoped atlas at chapter 2 offered no `Verified ·
  Chapter` button either, so the passage-highlight step could not be
  exercised on this edition — recorded as a gap, not a product failure.
- **Ask limit:** the scoped index only lists chapters ≤ the current
  limit, so at chapter 1 the Ask select offered only `0` and `1`;
  reaching **through chapter 2** required selecting Whole book first,
  then Through chapter 2. After the change: select `2`, Ask mode
  `Through chapter 2`, 2 chapters in the atlas, no chapter-4 row in
  Contents and no whole-book mode — screenshots viewed.
- **Peek:** *Show everything* opened the warning
  “Show the whole-book atlas? … only the atlas will change”; the decline
  (*Keep to chapter 2*) left no peek banner and made no extra `/limit`
  or provider call — screenshots viewed.
- **Reading settings:** the `T` popover opened; Large and Sepia applied
  (`data-text-size="large"`, `aria-pressed="true"`) — screenshots viewed.
- **Phone:** the same landing → shelf → opening dialog → chapter pane →
  Ask limit → peek decline → settings path plus the Read/Contents/Atlas/
  Ask tabs and the Ask panel (input, limit select, no passcode prompt)
  — screenshots viewed. The shelf reports the realistic estimate
  “18 public editions · The King James Version of the Bible ≈ 1.4M
  tokens (36% of the 4M context)”; `/works/public` confirms
  `chapter_count: 66` for the Bible.

**Charge ledger accounting (read-only SQLite on the volume):** baseline
**73 rows** (16 that UTC day, 4 pending) before deploy and before any
browser run. Final **79 rows** (4 pending at handoff), **Δ6** across four
fresh-profile runs: the chapter-1 overview dispatch (Δ1), the single
question (Δ1), and the fresh whole-book auto-start dispatch on each of
three later opens (Δ1 each; the first whole-book stage key had not been
cached at the then-current stage version). **Every browse/read/UI step
was Δ0**: after each open, the `/limit` toggle, the atlas/source/continuity
GETs, the peek decline and the settings popover all left the count
unchanged. No passcode or credential was used in any step.

### Rollback (T9.12)

Compose still pins `image: sagabreaker:local` (no image env override).
There is **no schema change in this batch**, so an image rollback is
enough; restore the pre-deploy backup only if a later release migrates
the schema. From `/srv/sagabreaker` as root:

```sh
docker tag sagabreaker:t9-rollback sagabreaker:local   # = 73f908727199 (pre-T9.12 t920)
# or the older known-good: docker tag sagabreaker:t95-autostart sagabreaker:local
docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.prod.yml \
  up -d --force-recreate sagabreaker
```

Then re-check in-container `/healthz` (`configured`), `/` and the
embedded asset, `docker ps` for the eight unchanged siblings, and — if
the newer image had changed the schema — stop and
`COMPOSE_FILE=docker-compose.yml:docker-compose.prod.yml ./restore.sh
--force /srv/sagabreaker/deploy/sagabreaker-backup-pre-t912-20261214083127.tgz`
from `deploy/` before rolling forward again. Roll forward by retagging
`sagabreaker:t9-ship` (or the currently desired release tag) to `:local`
and force-recreating the same way. As noted above, a later actor's
`t922` release is the running image at handoff; rolling back should be
a deliberate owner decision that accounts for that release too.

### T9.13 and T9.14 in production (2026-12-14)

Books were opened and started through the live site, as a visitor would. All 18
public books have a committed atlas, opened as a new visitor afterwards. Input
tokens for whole-book overviews, as reported by Savant:

| Book | Input tokens |
|---|---|
| The King James Bible | 1,209,460 |
| The Count of Monte Cristo | 697,942 |
| Dracula | 222,542 |
| Pride and Prejudice | 181,471 |
| Sherlock Holmes | 148,010 |
| Treasure Island | 100,724 |
| Meditations | 100,645 |
| The Song Celestial | 37,068 |

Sherlock Holmes, the Bible and Dracula first failed our own quote checks. They
were recovered from their saved answers, with no new call.

### Mahabharata releases (2026-12-14)

| | t924 | t925 | t926 |
|---|---|---|---|
| Brings | T9.15, T9.16, T9.17, the Mahabharata | #122: every chapter opens, very long calls kept apart | #124: a smaller atlas request for very long books |
| Commit | `02418db` | `60f1811` | `9714ecc` |
| Image | `sha256:cbb51a55564b39fbb3c7d70142b0395a195ba3c25fbcc31b091c5c287c44cd12` | `sha256:b729d601a77687e587061030d1c1dffea478e674d7ca33b3bc4b5ad713071793` | `sha256:27b5538719d77646224074828d83077d2da0ea7bbf3a67de64efdabada4f394b` |
| Down (UTC) | 16:46:38 to 16:46:47 | 17:01:31 to 17:01:39 | 17:38:27 to 17:38:34 |
| Backup before | `sagabreaker-backup-pre-t924-20261214164634.tgz` | `sagabreaker-backup-pre-t925-20261214170125.tgz` | `sagabreaker-backup-pre-t926-20261214173820.tgz` |

t924 raised the container's memory to 1 GB, set `GOMEMLIMIT=850MiB`, applied
migration 0017 and imported the 19th public book.

Checked after t925: healthy, 19 public books, other containers unchanged. At
1440 px and 390 px the Mahabharata, limited to chapter 1, listed all 2,108
chapters and opened chapter 701.

Checked after t926: healthy, 19 public books, `/architecture` answers, other
containers unchanged.

To go back to t925, on the server:

```sh
docker tag sagabreaker:t925 sagabreaker:local
cd /srv/sagabreaker && docker compose -f deploy/docker-compose.yml \
  -f deploy/docker-compose.prod.yml up -d --force-recreate sagabreaker
```

Since t926 the Mahabharata has a
[stored atlas](evaluation.md#the-mahabharatas-atlas-live), which every reader of the
whole book shares. t924 and t925 could not build one; they also cannot use this one,
so after going back, opening the whole book can start another call that sends the
whole text.

### Landing and architecture text (t927, 2026-12-14)

#125 put the Mahabharata on the architecture page, corrected
the upload limit on the landing page and removed em dashes from the site's text.

- Commit `91affde`, image `sha256:d8d19f88c2984955d44452d7e26be3a871131895de19efcd998e63d1123da86c`.
- Down from 18:14:02 to 18:14:10 UTC. Healthy, other containers unchanged.
- Backup before: `sagabreaker-backup-pre-t927-20261214181356.tgz`.
- Checked at 1440 px and 390 px: 19 public books on the landing page, and both
  pages without sideways scrolling or script errors.
- To go back, use the commands above with `sagabreaker:t926`. The stored
  Mahabharata atlas keeps working there.

### Mahabharata demo film (t928, 2026-12-14)

#126 added the Mahabharata demo film on the landing page.

- Commit `1aaba97`, image `sha256:255c6ede85df5f5b0b720fde1148f46460487e9c688576e8ad4faa58d5bd9126`.
- Down from 18:34:28 to 18:34:35 UTC on 14 December 2026. Healthy, other containers unchanged.
- Backup before: `sagabreaker-backup-pre-t928-20261214183421.tgz`.
- To go back, use the commands above with `sagabreaker:t927`.

### Background beats and continuity stages (t929, 2026-12-14)

#127 replaced the 15-minute wall-clock Savant cutoff with a 5-minute stream idle timeout (60-minute outer ceiling), enabled background `beats` and `continuity` stages for whole-book readings up to 2M estimated tokens with per-item quote filtering on beats, and removed scenes UI and claims for this release.

- Commit `2eebc81`, image `sha256:71a30bcc3b11a73d3c0295b5a34b0d25aa5a7ff076525a7592b579f870097153`.
- Down from 20:44:45 to 20:44:53 UTC on 14 December 2026. Healthy, other containers unchanged.
- Backup before: `sagabreaker-backup-pre-t929-20261214204411.tgz` (15,201,598 bytes, mode 0600).
- Warmed all 19 public books shortest first after deploy: 19/19 `overview` committed, 18/18 eligible `continuity` committed, 11/18 eligible `beats` committed (7 failed quote/schema checks without blocking continuity), and the Mahabharata (>2M tokens) kept `overview` committed and skipped extra stages by design.
- Verified live at 1440 px and 390 px: 19 public books on the landing page, `/architecture` and opened books free of scenes UI/claims, zero horizontal overflow or script errors, and instant second-reader cache replay on committed editions.
- To go back, use the commands above with `sagabreaker:t928`.

### Every atlas stage for every book (t930–t932, 2026-12-15)

#129 runs `scenes` in the background again, before `beats` and
`continuity`, for whole-book readings up to 2M estimated tokens. Each
stage parser now drops a faulty item on its own instead of rejecting the
whole answer, and the quote matcher ignores blank anchors and removes a
`text:` or `>` label or a `{"text": ...}` wrapper before matching. The
kept passage is always the book's own text. t934 is now the running release (see below).

| Release | Commit | Image | Down (UTC, 15 Dec) | Backup before |
|---|---|---|---|---|
| t930 | `9cce05f` | `sha256:cf8a1d292b07658b381b4eb162a8d66f7047e28333c196a64d93cf1989ab284d` | 03:01:50–03:01:57 | `sagabreaker-backup-pre-t930-20261215030143.tgz` (19,192,178 bytes) |
| t931 | `8ff81cc` | `sha256:58775ff10c9d4e706e7ed2bbd8a10cde4e2dfd00337c5ece07b29de5e6b61af0` | 04:27:09–04:27:17 | `sagabreaker-backup-pre-t931-20261215042701.tgz` (24,632,917 bytes) |
| t932 | `ad70f7b` | `sha256:67a96d41e357096638ee13ac3ce5345c199dae0bcf5b154b9b0719bad289b682` | 05:19:04–05:19:12 | `sagabreaker-backup-pre-t932-20261215051855.tgz` (27,887,202 bytes) |

- t931 added the `{"text": ...}` unwrapping; t932 added four CodeRabbit
  parser fixes. Neither changed a prompt or cache key, so no stage ran
  again after either deploy.
- The daily `sagabreaker-backup.timer` stops the container at 03:15 UTC
  (08:45 IST). On 15 December it canceled all 18 running stages;
  reopening the books afterwards retried them. Do not deploy or warm
  books across 03:15 UTC.
- Savant sometimes returns unusable answers: every quote `,` or `:{`,
  an empty scenes list, or more items than the cap. Failed stages are
  not cached, so a fresh reader retries them. Three rounds of reopening
  the failed books brought all 54 extra stages to committed.
- After t932, every eligible book opened as a fresh reader showed all
  four stages committed from the cache, with no new Savant calls
  (charge count unchanged at 193). The Mahabharata keeps only its
  overview; its later stages need split reading.
- To go back, use the commands above with `sagabreaker:t931`, or
  `sagabreaker:t929` to go back before #129.

### Savant page, storyline and diagram fixes (t933–t934, 2026-12-15)

| Release | Commit | Image | Down (UTC, 15 Dec) | Backup before |
|---|---|---|---|---|
| t933 | `6599551` (#131) | `sha256:d5dea26c911ec5ddc550b5c2efd13b2d06c30bb767f22fb96819c7c8cbdfcfa9` | 05:53:31–05:53:39 | `sagabreaker-backup-pre-t933-20261215055322.tgz` (29,508,138 bytes) |
| t934 | `d159149` (#132) | `sha256:c26e45d4de1ab39fec0d3d12009dfd465558278e0f6f1cc2efc08188d86c2593` | 06:18:34–06:18:42 | `sagabreaker-backup-pre-t934-20261215061825.tgz` (31,484,753 bytes) |

- t933 restored the scenes wording on the landing and architecture pages
  and added `/savant`, a page of Savant usage figures written into the
  page from the production database on 15 December.
- t934 keeps storyline lane names apart and colours them by lane, labels
  each chapter once on the storyline axis, draws the Mermaid relationship
  preview at its natural width (scrolling sideways), and lists
  *A Christmas Carol* last on the shelf.
- Neither changed a prompt or cache key. After each deploy every eligible
  book, opened as a fresh reader, showed 54 of 54 later stages committed,
  and the charge count stayed at 193. A Pride and Prejudice recap through
  chapter 30, made afterwards from the live site, took four more calls:
  one chapter-30 overview, refused because a character's anchor was not
  in its earliest evidence, then three calls for the recap, which
  committed. The total is 197, all at 0 nanos.
- Backups are in `/srv/sagabreaker/backups/`, mode 0600. To go back, use
  the commands above with `sagabreaker:t933`, or `sagabreaker:t932` to go
  back before #131.

### Recording Mahabharata rebuild costs

The Mahabharata is more than 3.6M tokens, so its atlas stages are read in
parts and a rebuild is the most expensive run we make. Record every rebuild
here when it finishes, from the run's reported usage, never from an
estimate. The first full build (2026-12-14) used **16.2M input tokens in
total**.

| Date | Stages rebuilt | Parts / calls | Input tokens | Output tokens | Notes |
|---|---|---|---|---|---|
| 2026-12-14 | all atlas stages | *(not recorded)* | 16.2M | *(not recorded)* | first full build |
|  |  |  |  |  |  |

The parts are stored as they finish, so a retry after a failed or reported
part dispatches only what is missing; a fresh reader replays committed
parts with no provider call. A rebuild after a cast change re-reads every
part once per stage, so its input is roughly the book's token count times
the number of stages rebuilt.

A failed beats part is retried with a request variation, never by repeating
the identical request. `quote_rule_restated` restates the quote rule at the
end of the task text, and `max_items` asks for fewer beats. Both change the
stage key, so the retry cannot replay the failed answer from cache:

```sh
# WORK, SESSION, ANALYSIS and REV come from the atlas page / session scope;
# 1224-2108 is the failed second beats part of 18 December.
curl -sS -X POST "http://127.0.0.1:8080/works/WORK/sessions/SESSION/atlas/detail" \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: beats-retry-1224-1' \
  -b '__Host-saga_reader=READER_TOKEN' \
  --data '{"analysis_id":"ANALYSIS","range_lo":1224,"range_hi":2108,
           "scope_revision":REV,"quote_rule_restated":true,"max_items":20}'
# The owner comes from the __Host-saga_reader (or account) cookie: without it
# the endpoint mints a fresh anonymous owner and the existing session is a 404.
```

`max_items` must be 1..40; omit either field for the default. If the app is
not running, a Go harness can call `atlas.Service.RunDetail` with
`DetailRequest{BeatsQuoteRuleRestated: true, BeatsMaxItems: 20}` directly.

#### Automatic variation chain and clearing it

The whole-book chain retries a failed part with those variations itself, in
this fixed order: the default request (only while it has never failed for that
edition and prompt version), then `quote_rule_restated` with `max_items: 20`,
then with `max_items: 10`. Before dispatching a part it looks for a committed
result under any of those variation keys for the same edition, scope, range,
stage version and prompt version and replays it, so once any reader has built
a part every later reader gets it with no call. An identical request that
already failed is never sent again.

When every variation has failed, readers stop retrying the part: it stays
`failed` in the atlas (shown as unavailable) and no provider call is made.
Clearing that state is a deliberate operator step. It advances the work's
epoch, which only makes older failure records stop matching; it deletes no
stage row, saved reply or billing record. Take a backup first, then, with the
service running:

```sh
docker exec sagabreaker-sagabreaker-1 sagabreaker-corpus \
  -root /opt/corpus-root -data-dir /data -owner corpus-publisher \
  -edition mahabharata -execute -reset-part-variations
# prints: edition=mahabharata cleared_part_variations work_id=… epoch=…
```

The next reader may then retry the chain (the default first, since the old
failure records no longer match). `-edition` is repeatable; without it every
edition in the manifest is reset and must already have an imported work in the
corpus ledger.

### Web checks run offline (2026-12-14)

CI no longer has a web job: `npm test` stalled on GitHub until the 10-minute
limit, cause unknown. Before merging web changes run, in `web/`:

```sh
npm ci && npm run check && npm test
```

The Docker check still builds the web app.

## Release 2026-12-17: nine-issue batch (#139-#147) and E2E remediation

- **Source:** `5a2d606` on `main` (issues #139 illustrations chain, #140 constellation notes, #141 richer drawings, #142 gutter names, #143 cast other names, #144 stage-named errors, #145 Ask progress, #146 Find match list, #147 Ask-first column, plus the E2E remediation commit).
- **Image:** `sagabreaker:t9-batch`, digest `sha256:bd82dbf1a293dcb6b1eb0140143457bf0b7549b9806e83afd316dfbdc1b214e3`, retagged `:local` and force-recreated with the production override.
- **Pre-deploy backup:** `/srv/sagabreaker/deploy/sagabreaker-backup-20261217172419.tgz` (prod compose form).
- **Rollback:** previous release `t935` = `sha256:5a16bf27…` is retained; retag it to `:local` and `up -d --force-recreate` (additive migrations only, so an image rollback suffices).
- **Verification:** container healthy, `/healthz` and `/readyz` report `configured`, landing and `/architecture` return 200 at the edge, `GET /works/public` lists 19 editions, and the eight sibling containers kept their uptimes.
