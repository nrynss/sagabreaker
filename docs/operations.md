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
| `SAGABREAKER_LIVE_CHECK` | *(unset)* | One-off paid savant live check only (`docs/provider.md`); not a service setting. |
| `SAGABREAKER_PROXY` | `http://127.0.0.1:8080` | Vite dev-server proxy target only. |
| `SAGABREAKER_BIND` | `127.0.0.1:8080` | Compose only: host bind for the published port. |

Paid-feature gates default **OFF** (`deploy/.env.example`:
`SAGABREAKER_LIVE_QUESTIONS=false`, no key, no rates). With no
admission configured, paid POSTs answer `503 disabled` while
stored reads, uploads and erasure keep working.

Secrets live only in the operator's environment / `deploy/.env`
(git-ignored; `.env.example` holds placeholders). Check before
committing: no `sk-…` keys or real passcodes in tracked files.

There are **no budget-limit environment variables** (verified against
`internal/app.LoadSettings` and `internal/analysis`): the public
per-UTC-day cap defaults in code to USD 1 (`cost.Dollar` when
`Limits.Public` is unset, which is how the app constructs admission),
the administrator allowance is unset/0 (administrator-billed calls
are disabled), and reader/work sub-limits are unset. Changing any
of these requires a code change and rebuild, not a `.env` edit.
Corpus precompute budgets are a per-run CLI flag (`-budget-nanos`),
not a service setting. The production values and rationale are in
“Production configuration (T8.3)” below.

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
server-side rows keyed by the `saga_reader` HttpOnly cookie; the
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
  overview request, 8192-token output cap) at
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
2. `docker compose up -d --build` (or rebuild the bare binary).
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
| `SAGABREAKER_RATES_NANOS` | `free` |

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
  is 0, so the hardcoded USD 1/day public cap (below) never binds:
  pacing (6/minute, 2 admission slots) is the only local brake.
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
public pool to USD 1 per UTC day (`cost.Dollar`); reader/work
sub-limits are unset and the administrator allowance is 0, which
`store.ReserveCharge` treats as “admin-billed calls disabled”.
There is no `.env` knob for any of these — changing them is a code
change plus rebuild. Corpus precompute spend is governed per run
by the operator's `-budget-nanos` flag, not by this file.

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
