# Competition package and submission checklist (T6.4)

Status at preparation (2026-12-13): **draft only — nothing has been posted, submitted, published or recorded by this document.** The X post below is a draft with a placeholder demo URL, the entry form below is field drafts, and every publication step is an unchecked owner action. Deadline from the owner brief: **16 December 2026, 13:29 IST**.

Repository URL (known, used verbatim in the drafts): `https://github.com/nrynss/sagabreaker`

> **Demo URL placeholder:** `<DEMO_URL>` everywhere below. It is deliberately not a real URL. The owner replaces it only after publishing a demo, and re-checks the X post length and links at that moment. Do not invent or guess a demo URL.

This document explains Savant input scope, evidence verification, cache accounting, measured results and limitations, credits dependencies and corpus editions, records clean-build instructions and a licence review, and keeps the public-repository / demo / X-post / form checklist under owner control. Narrative sources: [implementation](implementation.md), [provider](provider.md), [evaluation](evaluation.md), [operations](operations.md), [atlas API](atlas-api.md), [privacy/erasure](privacy-erase.md), [corpus](corpus.md), and the [README](../README.md).

## 1. Draft X post (owner-gated — do not post from this draft as-is)

```text
Sagabreaker: a reader’s atlas built with @subquadratic Savant. Ask immediately, jump to verified passages, recap through your chapter — then deliberately open the whole work. Repo: https://github.com/nrynss/sagabreaker Demo: <DEMO_URL> #BuiltWithSavant #contest
```

Requirements this draft is built to satisfy (from the owner brief — a local brief not in this repository — checklist): repo link, demo link, `@subquadratic`, `#BuiltWithSavant`, `#contest`.

Before posting, the owner must:

- [ ] Replace `<DEMO_URL>` with the published demo URL and open it in a clean browser/profile to confirm it loads the reader (fixture mode or stored atlas — see [operations](operations.md)).
- [ ] Re-check the post **in X's own composer** after the URL swap (X counts links its own way; the placeholder length says nothing about the real URL's length).
- [ ] Confirm the repo is public (see §4 — it was private when checked for this package) and the demo does not require the owner's cookies, local data directory or a key.
- [ ] Post personally, then copy the live post URL into the entry form (§2). No agent posts this.

## 2. Entry-form field drafts (owner-gated)

The actual form's field names were not available to this package; the drafts below map onto the fields the brief requires (repo + demo links, separate form submission). Do not submit drafts verbatim without confirming the form's real fields, limits and eligibility wording.

| Field | Draft value | Owner action |
|---|---|---|
| Project / entry title | `Sagabreaker — a reader’s atlas for long stories` | Confirm against form limit |
| Repository URL | `https://github.com/nrynss/sagabreaker` | Make repo public first (§4) |
| Demo URL | `<DEMO_URL>` | **Owner-fill after publishing the demo** |
| X post URL | *(none yet — post does not exist)* | **Owner-fill after posting §1** |
| Short description | “Open a novel or series, ask a question immediately (before any atlas extraction finishes), and follow a character or thread from the whole work down to the verified passage. Reading scope is a hard boundary: through-chapter mode sends Savant only the permitted prefix, recaps and citations stay inside it, and the whole-work reveal happens only when the reader deliberately opens the whole work.” | Trim to form limit |
| How Savant is used | “Sagabreaker calls SubQ Savant (`subq-savant-1.4`) through the Responses API, statelessly: each call carries the whole permitted prefix for the selected scope (never a conversation/previous-response ID), with byte-identical instructions/edition/source prefix repeated and the task appended after it. Interactive questions stream separately from durable background atlas stages; admission reserves a priced upper bound before dispatch and settles input/cached/output from actual usage. Keel application-cache keys and provider prefix caching are separate mechanisms.” | Confirm runs/wording; do not add live numbers (§3) |
| Measured results | “Recorded **fixture** benchmark (deterministic offline provider, `go run ./scripts/benchmark`): 11 provider calls, 17160 nanos at fixture rates 10/2/30 (computed-fixture cost, not live charges), evidence exact=80 / ambiguous=2 / rejected=5 as a cross-scenario sum, and 9 planted dense-cast misses from the 20-character overview cap. No live Savant runs were measured for the submission package; live quality/latency/cost are unverified. See `docs/evaluation.md`.” | Keep the fixture label verbatim |
| Dependencies credited | “Keel v0.10.0 and Chaaya 0.7.0 (pinned), SubQ Savant; full Go/npm licence tables and corpus rights in `docs/submission.md`.” | Confirm licence decision (§5) |
| Corpus editions | “The Bell Book (original Sagabreaker fixture, tests/demonstrations) and A Study in Scarlet, Project Gutenberg #244, listed public domain in the USA — see §6.” | Confirm local-rights wording |
| Contact / account fields | *(not drafted — personal data must never be prepared by an agent)* | **Owner-fill only** |

## 3. Claims inventory (every public claim traced to its source)

| Claim used in README/demo/drafts | Source in this repo | Kind |
|---|---|---|
| Whole permitted prefix per Savant call; stateless (no conversation/previous-response ID); model `subq-savant-1.4` via Responses API | [provider](provider.md) (“Each call carries the whole permitted prefix”); [implementation](implementation.md) (long-context extraction) | Design + client contract; live availability per account not re-verified here |
| Stable byte-identical prefix (instructions, edition metadata, volume markers, source), task appended after it | [provider](provider.md) request contract; [implementation](implementation.md) | Design + contract |
| Interactive questions usable before atlas extraction; reconnect by snapshot/events never repeats a paid POST | [implementation](implementation.md) (interactive path); [question stream checks](../tests/stream/README.md) | Implemented path, fixture-tested |
| Background stages: overview → cast → beats/relationships → scenes (known stages in the atlas API doc); partial atlas reads with zero inference on reads. The priority-6 “optional audit” in the implementation doc is design/future work (T7.1 in the task index), not a running stage | [implementation](implementation.md) priority table; [atlas API](atlas-api.md) (no inference on reads; stage statuses; known stages overview/beats/scenes) | Implemented paths for known stages; **analysis provisioning is not an HTTP operation yet** ([operations](operations.md), [atlas API](atlas-api.md)) |
| Evidence: exact / ambiguous / rejected; duplicates need anchors; only verified quotes link; counts per run | [implementation](implementation.md) (verification); [evaluation](evaluation.md) (fault injection) | Implemented + fixture-measured |
| Spoiler boundary: only permitted prefix sent; summaries/aliases/suggestions/threads/relationships/recaps/prior messages inside the same limit; insufficient-evidence refusal | [implementation](implementation.md) (spoiler boundaries); `reader.Insufficient` (“I couldn’t find enough evidence in the visible text to answer that.”); [evaluation](evaluation.md) restricted flows | Implemented + fixture-tested; prior-model-knowledge caveat remains ([implementation](implementation.md)) |
| Keel cache keys including WorkID, SourceHash, owner-or-public scope, edition hash, model, stage + StageVersion, prompt version, SchemaName + SchemaHash, range, reader limit (`Through`) and registry hash (`StageKeyParts` in `internal/analysis/cache.go`; question/history for conversations) + coalescing | [implementation](implementation.md) (spend/caching); `internal/analysis/cache.go` (`StageKeyParts`); [privacy/erasure](privacy-erase.md) (stage-row key inventory, one-Cache-instance invalidation boundary) | Design + implemented stages |
| Provider prefix cache is separate; zero cached tokens is a valid observation | [provider](provider.md) (live cache check notes); [implementation](implementation.md) | Contract; **live cache behaviour unverified** ([evaluation](evaluation.md)) |
| Reserve upper bound before dispatch; settle input/cached/output from actual usage; reasoning within output; block unpriced calls; missing usage = unknown cost; no silent replay of uncertain outcomes | [implementation](implementation.md); [provider](provider.md); [operations](operations.md) (429/5xx/budget behaviour) | Implemented admission/accounting |
| Recorded fixture totals: 11 calls; 17160 nanos at 10/2/30 fixture rates (1560/call); exact=80 ambiguous=2 rejected=5; 9 misses | [evaluation](evaluation.md) recorded run + totals-line footnote (cross-scenario sum, not distinct quotes) | **Fixture only — reproduced by re-running `go run ./scripts/benchmark` for this package (see §7)** |
| Dense-cast 20-of-29 detected, 9 missed by the 20-character cap (Marco Bianchi … Umar Farouk) | [evaluation](evaluation.md) dense-cast scenario | Fixture result; cap is the measured constraint, selection is the fixture's |
| Scarlet `RACHE` cross-volume link: Part I ch.3 bytes `[52862, 52917)`, Part II ch.13 bytes `[227400, 227477)`; Part I limit rejects the Part II quote | [evaluation](evaluation.md) (cross-volume section, evidence-only scenario) | Verified offline against checked-in text; **no model involved** |
| Fixture demo questions: `Where is Teo?` (through ch.2), `Who is Wren really?` (refused at through=2, answered whole-work) | [question stream checks](../tests/stream/README.md); [web README](../web/README.md); `internal/savant/question_fixture.go`; [evaluation](evaluation.md) Bell flow | Fixture-programmed — demo script uses exactly these |
| Erasure removes service-stored/cached data; provider retention out of scope | [privacy/erasure](privacy-erase.md); [provider](provider.md) retention link | Implemented; provider side excluded |
| Single binary, embedded UI, SQLite + private blobs, Docker/Compose/Traefik shape; health routes | [operations](operations.md) | Implemented/packaged (T6.3); Traefik routing itself not verified with a real Traefik ([operations](operations.md)) |

Limitations that must stay attached to any reuse of these claims: no live measured runs ([evaluation](evaluation.md)); fixture candidates are programmed, so “detected” measures plumbing, not model recall; fixed per-call fixture usage makes costs an arithmetic demonstration, not billing; latency in [evaluation](evaluation.md) is local in-process time; analysis provisioning is not HTTP; fixture precompute covers only `the-bell-book` ([operations](operations.md)).

## 4. Owner checklist — public repository, demo, X post, form, ledger

Publication/submission require explicit owner approval. Nothing below was executed by the documentation agent.

**Repository**

- [ ] **Decide and add a repository `LICENSE` (§5) — currently none exists.** This is a legal choice; the agent did not choose one.
- [ ] Make the repository public if the competition requires it. *(Checked read-only on 2026-12-13 via `gh repo view`: `nrynss/sagabreaker` reported `visibility: PRIVATE` at package-preparation time.)* Owner performs any visibility change.
- [ ] Re-run the §7 checks on the exact commit to be judged; confirm no `.env`, key, passcode, local data directory or private upload is tracked (`.gitignore` covers build output and `deploy/.env`; verify anyway).
- [ ] Confirm `.github/workflows/ci.yml` is green on that commit (GitHub-side execution; local equivalents are in §7).

**Demo**

- [ ] Record/capture the demo per [demo](demo.md) (capture is owner/T7.4 work — **no recording exists yet**).
- [ ] Publish the demo at a stable URL; test it logged-out, in a clean profile, with no cookies from development.
- [ ] Replace every `<DEMO_URL>` in §1–§2 with that URL. **Owner-gated.**

**X post**

- [ ] Approve/edit the §1 draft; replace `<DEMO_URL>`; recount in X's composer; post as owner. **Owner-gated.**
- [ ] Save the live post URL for the entry form. **Owner-gated.**

**Entry form & ledger**

- [ ] Map §2 drafts onto the real form fields; fill demo/post URLs and any personal/contact fields. **Owner-gated; submit before 16 December 2026, 13:29 IST.**
- [ ] Update the hackathon ledger in the owner’s workspace outside this repository (intentionally not linked here — it is not part of this repo). **Owner-gated; not edited here.**

## 5. Licence review

Method: for each dependency below, the licence was read from the `LICENSE` file in the published Go module archive (Go module cache) or from the npm package's `package.json`/`LICENSE` in `web/node_modules` (which `npm ci` reproduces from `web/package-lock.json`), checked 2026-12-13. This table is an inventory, **not legal advice**. Versions are the lockfile/go.mod resolutions, not merely the semver ranges in `web/package.json`.

> **Repository licence: MISSING — owner decision required.** No `LICENSE`, `COPYING` or `NOTICE` file exists at the repository root (checked before drafting; the only licence-like tracked files are dependency/corpus records). Adding one is a legal choice for the owner (checklist §4); until then, reuse terms for Sagabreaker itself — including The Bell Book fixture beyond “tests and demonstrations” — are unclear and must not be assumed from the tables below.

### Go dependencies — direct ([go.mod](../go.mod))

| Module | Version | Licence (from module `LICENSE`) |
|---|---|---|
| `github.com/nrynss/keel` | v0.10.0 | Apache-2.0 |
| `github.com/google/jsonschema-go` | v0.4.3 | MIT |
| `golang.org/x/text` | v0.42.0 | BSD-3-Clause (Go licence text) |

### Go dependencies — indirect, listed in [go.mod](../go.mod)

| Module | Version | Licence |
|---|---|---|
| `github.com/dustin/go-humanize` | v1.0.1 | MIT |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause |
| `github.com/mattn/go-isatty` | v0.0.24 | MIT |
| `github.com/ncruces/go-strftime` | v1.0.0 | MIT |
| `github.com/remyoudompheng/bigfft` | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause |
| `golang.org/x/sync` | v0.23.0 | BSD-3-Clause (Go licence text) |
| `golang.org/x/sys` | v0.48.0 | BSD-3-Clause (Go licence text) |
| `modernc.org/libc` | v1.75.6 | BSD-3-Clause |
| `modernc.org/mathutil` | v1.7.1 | BSD-3-Clause |
| `modernc.org/memory` | v1.12.1 | BSD-3-Clause |
| `modernc.org/sqlite` | v1.58.0 | BSD-3-Clause |

### Go module graph beyond go.mod's list (via Keel / toolchains)

`go list -m all` resolves further modules that go.mod does not list directly (Keel's own graph and build/toolchain graph for modernc). Spot-checked licences from their module archives: `github.com/aws/aws-sdk-go-v2` (+ submodules) and `github.com/aws/smithy-go` — Apache-2.0; `github.com/go-pdf/fpdf` — MIT; `github.com/pelletier/go-toml/v2` — MIT; `github.com/hashicorp/golang-lru/v2` — MPL-2.0; `github.com/google/go-cmp` — BSD-3-Clause; `github.com/google/pprof` — Apache-2.0; `golang.org/x/image`, `golang.org/x/net` — BSD-3-Clause (Go licence text); the `modernc.org/cc*`/`gc*`/`fileutil`/`goabi0`/`opt`/`sortutil`/`strutil`/`token` build-graph modules carry BSD-3-Clause-style `LICENSE` files in the modules checked.

- [ ] **Owner action:** generate a complete SBOM/licence report for the exact release binary (e.g. over `go list -m all`) before redistributing it. The table above intentionally does not claim per-module terms for every transitive submodule (notably the AWS SDK subpackage set) beyond the spot-checks stated.

### npm dependencies — runtime ([web/package.json](../web/package.json))

| Package | Range → lockfile version | Licence |
|---|---|---|
| `@nrynss/chaaya` | `0.7.0` → 0.7.0 | Apache-2.0 (also declares `engines.node >=24`) |
| `@lucide/svelte` | `^0.555.0` → 0.555.0 | ISC |
| `@fontsource-variable/source-serif-4` | `^5.2.0` → 5.3.2 | OFL-1.1 (SIL Open Font License 1.1) |
| `@fontsource-variable/dm-sans` | `^5.2.0` → 5.3.1 | OFL-1.1 |
| `d3` | `^7.9.0` → 7.9.2 | ISC |
| `svelte` | `^5.50.0` → 5.60.2 | MIT |

### npm dependencies — dev/build-time only ([web/package.json](../web/package.json))

`@sveltejs/vite-plugin-svelte` 7.3.3 MIT · `@testing-library/svelte` 5.4.2 MIT · `@testing-library/user-event` 14.6.15 MIT · `@types/d3` 7.4.3 MIT · `@types/node` 24.19.5 MIT · `jsdom` 28.1.0 MIT · `svelte-check` 4.8.0 MIT · `typescript` 5.9.3 Apache-2.0 · `vite` 8.4.2 MIT · `vitest` 4.1.12 MIT. These are not shipped as standalone runtime code in the binary, but the owner SBOM in §4 should still cover whatever the release process distributes.

## 6. Corpus editions and rights

Source of truth: [corpus/manifest.json](../corpus/manifest.json) (`verified: true` for both entries; SHA-256 is re-checked by `corpus.Load`, the Vite build and the corpus import command — a mismatch is a hard refusal, see [corpus](corpus.md) and [operations](operations.md)).

| Edition | Rights / provenance (manifest fields, verbatim substance) | Permitted use (manifest) |
|---|---|---|
| **The Bell Book** (`the-bell-book`, “Original fixture v1”, author “Sagabreaker”, provenance “Written for Sagabreaker”) | `rights: "Original project fixture"`; `sha256: 03ebf7db…e983`; local text [the-bell-book.txt](../testdata/stories/the-bell-book.txt) | “Sagabreaker tests and demonstrations” |
| **A Study in Scarlet** (`a-study-in-scarlet`, Arthur Conan Doyle, “Project Gutenberg #244, updated 2026-09-06”, provenance “Roger Squires and David Widger”) | `rights: "Public domain in the USA"`; `source_license: "Project Gutenberg License"` ([licence](https://www.gutenberg.org/policy/license.html) — URL as recorded in the manifest/[corpus](corpus.md)); `source_sha256` retained for the raw download; local text is the derived LF text with contents/publisher notices excluded ([corpus](corpus.md)) | “US reuse and redistribution of the unbranded public-domain text. Check local laws elsewhere.” |

- [ ] **Owner action:** confirm the Scarlet wording for non-US judges/readers (“check local laws elsewhere”) wherever the entry form asks about rights; do not describe it as worldwide public domain.
- [ ] **Owner action:** decide whether The Bell Book may be shown/redistributed beyond tests and demonstrations once the repository licence (§5) is chosen; the manifest field alone does not settle demo-video or archive reuse.

## 7. Clean-build instructions and verification evidence

### Instructions (verified for this package; full detail in [operations](operations.md))

Prerequisites: Go `1.27.1`+ ([go.mod](../go.mod) `go 1.27.1`; environment used here reported a 1.27.x toolchain) and, for a local web build, Node 24+ ([web README](../web/README.md); Chaaya declares `>=24`, Vite 8 accepts `^20.19.0 || >=22.12.0`). Docker/CI pin Node 22 ([Dockerfile](../Dockerfile), [ci.yml](../.github/workflows/ci.yml)) — use the Docker path if host versions are uncertain. `npm ci` needs network access to the npm registry on a truly clean machine; the Go module proxy serves modules on a clean machine too. No example below needs a provider key in fixture mode.

```sh
# Bare binary (local/admin machine) — operations.md "Bare binary"
(cd web && npm ci && npm run build)
cp -r web/dist/. internal/app/dist/
CGO_ENABLED=0 go build -o sagabreaker ./cmd/sagabreaker
SAGABREAKER_FIXTURE=true ./sagabreaker
#   -> http://127.0.0.1:8080 , data in ./data ; health: /healthz

# Checks (offline; no credentials)
go vet ./...
go test ./...
go test ./tests/e2e/ -count=1
go run ./scripts/benchmark            # fixture report on stdout (sqlite logs on stderr)
go run ./scripts/corpus               # dry run: validates manifest + SHA-256, writes nothing

# Corpus import only (no budget needed; makes no provider call) — operations.md §2a
go run ./scripts/corpus -execute -edition the-bell-book
# Import + fixture precompute (offline; only the-bell-book has a fixture story spec) — operations.md §2b
go run ./scripts/corpus -edition the-bell-book -fixture -execute -precompute -budget-nanos 100000000
# live precompute is explicit paid spend and needs key + rates + budget — see operations.md; never run it from a demo script.

# Docker (deployment image; multi-stage, digest-pinned bases — operations.md)
docker build -t sagabreaker:local .
```

Without the `cp -r web/dist/. internal/app/dist/` step the binary still builds/runs (committed placeholder UI), which is why `go build`/`go test` pass in a clean checkout; restore the placeholder afterwards per [operations](operations.md) (`rm -rf internal/app/dist/assets` and restore `internal/app/dist/index.html`) so built assets do not leak into a commit — they are git-ignored (`internal/app/.gitignore`: `dist/*` except the placeholder).

Dev mode: `go run ./cmd/sagabreaker` plus `npm run dev` in `web/` (Vite proxies `/works` and `/questions`; `SAGABREAKER_PROXY` overrides the target — [web README](../web/README.md), [operations](operations.md)).

### Evidence recorded for this package (2026-12-13, local container)

No live provider call was made and no credential was present for any step below; fixture mode was used for the running server.

1. **Go vet/test** — `go vet ./...` clean; `go test ./...` passed for every package (`corpus`, `internal/{analysis,app,atlas,evidence,httpapi,ingest,reader,savant,store}`, `scripts/corpus`, `tests/{e2e,privacy,stream}`; `cmd`, `prompts`, `scripts/benchmark` have no test files). This matches the Go job in [ci.yml](../.github/workflows/ci.yml) (workflow execution itself is GitHub-side).
2. **Web build (existing `node_modules`, no reinstall)** — `npm --prefix web run build` passed: `svelte-check` reported 0 errors and 0 warnings, then `vite build` transformed 3750 modules and emitted `dist/index.html` plus hashed JS/CSS/font assets. Matches the web job in [ci.yml](../.github/workflows/ci.yml) (`npm ci`, check, test, build on Node 22) in commands, run here on the local Node.
3. **Embedded binary + fixture smoke** — after `cp -r web/dist/. internal/app/dist/` and `CGO_ENABLED=0 go build -o <temp-binary> ./cmd/sagabreaker`, the binary was run bounded by `timeout` with `SAGABREAKER_FIXTURE=true`, an alternate loopback port and a fresh temporary data directory: `GET /healthz` → `{"provider":"fixture","status":"ok"}`, `GET /` → 200 serving the real embedded UI (not the placeholder). The placeholder `internal/app/dist/index.html` was then restored (`git checkout`) and the copied assets removed; `git status` showed no tracked `dist` changes.
4. **Corpus dry run** — `go run ./scripts/corpus` (exit 0): both verified editions printed with `estimate_nanos=unpriced` (no rates configured), Bell Book `bytes=1873 input_upper_bound_tokens=8432`, Scarlet `bytes=243514 input_upper_bound_tokens=259401`, ending “dry-run: no writes, no provider calls.”
5. **Benchmark reproduction** — `go run ./scripts/benchmark` re-printed the [evaluation](evaluation.md) totals line verbatim in substance: `totals: provider_calls=11 cache_hits=4/4 cost_nanos=17160 evidence exact=80 ambiguous=2 rejected=5 planted_missed=9`, with the “computed-fixture … not live charges” note. Per-scenario latency/`measured_at` differ per run by design.
6. **Link & secret scans (clean tree, after drafting)** — the three documents were copied into a clean tree containing only tracked files (`git ls-files`) plus the edited `README.md`, `docs/demo.md` and `docs/submission.md`, **without** the untracked owner brief, `node_modules`, built `dist/` output or `.git` (the tracked placeholder `internal/app/dist/index.html` is part of the tracked tree). A script extracted every Markdown link from the three files in that clean tree: **152 relative links checked, 0 missing files, 0 missing anchors**; 14 external Markdown links, each verified to already exist in the pre-existing tree (`git grep HEAD`, including the previous README's board/milestone links) plus the known repository URL. No relative link in these documents points at the untracked owner brief. A grep over the three files for key-shaped strings, absolute home paths and IP addresses found **no secrets and no home paths** — the only hits were the documented loopback bind `127.0.0.1:8080` in run/health examples and environment-variable *names* (no values) in configuration prose.

## 8. Links, permissions and privacy attestation

- **Relative links (clean-tree checked):** every relative link in [README](../README.md), [demo](demo.md) and this file was script-checked in a clean copy of the tracked tree plus these three documents, excluding the untracked owner brief, `node_modules`, built `dist/` output and `.git` (§7.6): **152 relative links, 0 missing files, 0 missing anchors** (missing-file and missing-anchor detection). External links are limited to URLs already present in repository documents — the SubQ docs/rules links in [implementation](implementation.md)/[provider](provider.md), the pinned Keel/Chaaya links, the Project Gutenberg links in [corpus/manifest.json](../corpus/manifest.json)/[corpus](corpus.md), the GitHub task-board/milestone/issue links carried over from the previous README and [task index](tasks.md), and the repository URL above. No demo URL was invented, and no relative link points at the untracked owner brief (it is referred to in plain text only).
- **Permissions checked:** corpus manifest `verified` flags and SHA-256 values (§6); data-directory mode requirements and private-blob handling are the service's ([operations](operations.md)); this package grants nothing and changes no visibility.
- **Secrets/privacy:** the three delivered documents were grepped for key-shaped strings, credential assignments, absolute local home paths and non-loopback IP addresses (§7.6): no secrets, key values, passcodes or home paths were found. The only IP hits are the documented loopback default `127.0.0.1:8080`, and the only credential-shaped hits are environment-variable *names* in configuration instructions (as in [operations](operations.md) / `deploy/.env.example` placeholders) with no values. No screenshots are claimed or included; the demo script's screenshots-to-be are future owner captures ([demo](demo.md)). The untracked owner brief `docs/project.md` was read for context only and is **not** part of this package.
- **Owner-gated actions stayed unexecuted:** no X post, no entry-form submission, no demo/repo publication or visibility change, no ledger update, no commit/push by the documentation agent.
