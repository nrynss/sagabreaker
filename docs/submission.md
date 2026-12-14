# Competition package and submission checklist (T6.4)

Status at preparation (2026-12-13, updated by T8.9): **draft only — nothing has been posted or submitted by this document.** The live reader is published at `https://sagabreaker.nryn.dev` (verified in a clean profile; see §7), the demo **video** is recorded and stored but not yet published: the fifth take completed every beat in one continuous take (MP4 stored at VPS `/srv/sagabreaker/demo/demo.mp4`, §4/§7) after the alias-drop, recap-filter and per-character remediations were deployed; the owner publishes it and fills the single video-URL placeholder ([demo](demo.md), [operations](operations.md) T8.9). The X post below is a draft whose only placeholder is the owner-filled video URL; the entry form below is field drafts, and every posting/submission step is an unchecked owner action. Deadline from the owner brief: **16 December 2026, 13:29 IST**.

Repository URL (known, used verbatim in the drafts): `https://github.com/nrynss/sagabreaker`

> **Demo URLs:** the live reader demo URL is `https://sagabreaker.nryn.dev` everywhere below. The single remaining placeholder is `<VIDEO_URL_TODO>` in the X post draft (§1) for the published recording URL. It is deliberately not a real URL: the recording has not been published (the finished take is stored at VPS `/srv/sagabreaker/demo/demo.mp4` — location, SHA-256, duration and size recorded in §4/§7), and the owner replaces it only after publishing the video, re-checking the X post length and links at that moment. Do not invent or guess a video URL.

> **T9.12 recording/presentation caveat (2026-12-14):** the stored 111.1 s MP4 was recorded against the **old** T8.9 reader. The live site now has a landing page with an 18-edition shelf, an opening spoiler-limit question, a centre chapter-text pane with Ask beside it, a **Savant reads** limit control, a whole-book peek warning and a reading-settings popover; extracted video frames show none of these and still show the old atlas-centred layout and chapter-text dialog. The video therefore does **not** match the live reader scene-for-scene (details and the exact scene list in [demo](demo.md)). T9.12 did not re-record, publish or alter the video. Before publishing, the **owner** must decide whether to re-record against the redesigned reader or present the older take with that caveat; publishing the video, filling `<VIDEO_URL_TODO>`, approving the X post, and filling and submitting the entry form all remain owner-gated actions — no agent posts or submits anything.

This document explains Savant input scope, evidence verification, cache accounting, measured results and limitations, credits dependencies and corpus editions, records clean-build instructions and a licence review, and keeps the public-repository / demo / X-post / form checklist under owner control. Narrative sources: [implementation](implementation.md), [provider](provider.md), [evaluation](evaluation.md), [operations](operations.md), [atlas API](atlas-api.md), [privacy/erasure](privacy-erase.md), [corpus](corpus.md), and the [README](../README.md).

## 1. Draft X post (owner-gated — do not post from this draft as-is)

```text
Sagabreaker: a reader’s atlas built with @subquadratic Savant. Ask immediately, jump to verified passages, recap through your chapter — then open the whole work. Live: https://sagabreaker.nryn.dev Repo: https://github.com/nrynss/sagabreaker Video: <VIDEO_URL_TODO> #BuiltWithSavant #contest
```

Length recount (2026-12-13, placeholder counted literally): **290 raw characters; 271 as X counts it** (each real URL counted as 23). Swapping the 16-character placeholder for a real https video URL (counted as 23 by X) keeps it at ≈278 — inside 280 either way. Still re-check **in X's own composer** after the swap, per the checklist below.

Requirements this draft is built to satisfy (from the owner brief — a local brief not in this repository — checklist): repo link, demo link, `@subquadratic`, `#BuiltWithSavant`, `#contest`.

Before posting, the owner must:

- [x] Live reader URL verified in a clean browser profile (2026-12-13, T8.9: fresh context loads the reader, opens the public Bell Book whole-work, unlocks with the operator-held passcode and renders the stored committed overview with Δ0 calls — see §7 and [demo](demo.md)). Note the remote-book gated actions require that passcode, which only the operator holds; the landing fixtures need none.
- [ ] **Owner-fill** `<VIDEO_URL_TODO>` with the published recording URL (recording complete and stored on the VPS, §4/§7 — final take completed, ledger 25), then re-check the post **in X's own composer** after the swap (X counts links its own way; the placeholder length says nothing about the real URL's length).
- [ ] Confirm the repo is public (see §4 — still private when last checked 2026-12-13) and the demo does not require the owner's cookies, local data directory or a key.
- [ ] Post personally, then copy the live post URL into the entry form (§2). No agent posts this.

## 2. Entry-form field drafts (owner-gated)

The actual form's field names were not available to this package; the drafts below map onto the fields the brief requires (repo + demo links, separate form submission). Do not submit drafts verbatim without confirming the form's real fields, limits and eligibility wording.

| Field | Draft value | Owner action |
|---|---|---|
| Project / entry title | `Sagabreaker — a reader’s atlas for long stories` | Confirm against form limit |
| Repository URL | `https://github.com/nrynss/sagabreaker` | Make repo public first (§4) |
| Demo URL | `https://sagabreaker.nryn.dev` | Verified live 2026-12-13 (clean profile, §7); confirm the form accepts a live-reader URL as the demo link alongside the video below |
| Demo video URL | `<VIDEO_URL_TODO>` | **Owner-fill after publishing the recording** — recording is complete and stored (VPS `/srv/sagabreaker/demo/demo.mp4`, SHA-256 `28d515ac…58156`, 111.1 s, 2,079,317 bytes; §4/§7); do not submit with the placeholder |
| X post URL | *(none yet — post does not exist)* | **Owner-fill after posting §1** |
| Short description | “Open a novel or series, ask a question immediately (before any atlas extraction finishes), and follow a character or thread from the whole work down to the verified passage. Reading scope is a hard boundary: through-chapter mode sends Savant only the permitted prefix, recaps and citations stay inside it, and the whole-work reveal happens only when the reader deliberately opens the whole work.” | Trim to form limit |
| How Savant is used | “Sagabreaker calls SubQ Savant (`subq-savant-1.4`) through the Responses API, statelessly: each call carries the whole permitted prefix for the selected scope (never a conversation/previous-response ID), with byte-identical instructions/edition/source prefix repeated and the task appended after it. Interactive questions stream separately from durable background atlas stages; admission reserves a priced upper bound before dispatch and settles input/cached/output from actual usage. Keel application-cache keys and provider prefix caching are separate mechanisms.” | Confirm runs/wording; do not add live numbers (§3) |
| Measured results | “Recorded **fixture** benchmark (deterministic offline provider, `go run ./scripts/benchmark`): 11 provider calls, 17160 nanos at fixture rates 10/2/30 (computed-fixture cost, not live charges), evidence exact=80 / ambiguous=2 / rejected=5 as a cross-scenario sum, and 9 planted dense-cast misses from the 20-character overview cap. Separately, **live** production runs (T8.6/T8.7, model `subq-savant-1.4` at the `free` rate card, 0 nanos actual): 13 settled charges through T8.7 verification (6 in T8.6 incl. a committed Bell overview with a 1152-token prefix-cache hit; +3 and +4 in T8.7 incl. a committed restricted overview/recap), plus 12 across five T8.9 demo recording attempts (25 total at writing). Live highlights: whole-work reveal cited exactly (ch.4), restricted answers/recaps marker-free. See `docs/evaluation.md` and `docs/operations.md` (T8.6/T8.7).” | Keep fixture and live numbers labelled separately, exactly as drafted |
| Dependencies credited | “Keel v0.10.0, Chaaya 0.7.0, three.js 0.187.0 and Playwright 1.66.0 (pinned), SubQ Savant; full Go/npm licence tables and corpus rights in `docs/submission.md`.” | Confirm licence decision (§5) |
| Corpus editions | “The Bell Book (original Sagabreaker fixture, tests/demonstrations) and A Study in Scarlet, Project Gutenberg #244, listed public domain in the USA — see §6.” | Confirm local-rights wording |
| Contact / account fields | *(not drafted — personal data must never be prepared by an agent)* | **Owner-fill only** |

## 3. Claims inventory (every public claim traced to its source)

| Claim used in README/demo/drafts | Source in this repo | Kind |
|---|---|---|
| Whole permitted prefix per Savant call; stateless (no conversation/previous-response ID); model `subq-savant-1.4` via Responses API | [provider](provider.md) (“Each call carries the whole permitted prefix”); [implementation](implementation.md) (long-context extraction) | Design + client contract; live availability per account not re-verified here |
| Stable byte-identical prefix (instructions, edition metadata, volume markers, source), task appended after it | [provider](provider.md) request contract; [implementation](implementation.md) | Design + contract |
| Interactive questions usable before atlas extraction; reconnect by snapshot/events never repeats a paid POST | [implementation](implementation.md) (interactive path); [question stream checks](../tests/stream/README.md) | Implemented path, fixture-tested |
| Background stages: overview → cast → beats/relationships → scenes (known stages in the atlas API doc); partial atlas reads with zero inference on reads. The priority-6 “optional audit” in the implementation doc is design/future work (T7.1 in the task index), not a running stage | [implementation](implementation.md) priority table; [atlas API](atlas-api.md) (no inference on reads; stage statuses; known stages overview/beats/scenes) | Implemented paths for known stages; HTTP provisioning (`POST …/analyses`, passcode-gated in production) fixed and live-verified in T8.7 ([operations](operations.md) T8.7) |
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

| Production live at `https://sagabreaker.nryn.dev`: image `sha256:7d7e6a7f…bf4bfa` (T8.9 alias-drop + recap-filter + per-character fixes on base `2749bb27…c34c2`, `main` merge of PR #76; rollbacks retained); `/healthz` → `configured` | [operations](operations.md) (T8.8 redeploy, T8.9 fixes+redeploys) | Live-verified; remote gated actions need the operator-held passcode (unlock prompt) — the landing fixtures need none |
| Live Savant results: 13 settled charges through T8.7 at the `free` rate card (0 nanos actual), then +12 across five T8.9 demo recording attempts (25 total); whole-work reveal citation exact (ch.4 `[1692,1766)`), restricted recap/overview committed marker-free (T8.7), provider prefix-cache hit 1152 observed | [evaluation](evaluation.md) “Live Savant runs (T8.6)”; [operations](operations.md) (T8.7 + remediation, T8.9) | **Live, one edition (Bell), free tier** — keep separate from fixture numbers |
| Demo recording: takes 1–4 aborted/failed at gates (13→22 ledger across them, each fixing one brittleness class); **take 5 completed** every beat in one take (22→25) — MP4 stored at VPS `/srv/sagabreaker/demo/demo.mp4` (SHA-256 `28d515ac…58156`, 111.1 s), posters in `docs/assets/t8.9/`; clean-profile verification Δ0 pass | [demo](demo.md) (final take + all takes + verification); §7 below | **Recorded + stored, not yet published** — owner publishes and fills `<VIDEO_URL_TODO>`; do not claim a live video URL yet |

Limitations that must stay attached to any reuse of these claims: live runs exist but are one free-tier edition with single-sample latencies ([evaluation](evaluation.md)); fixture candidates are programmed, so “detected” measures plumbing, not model recall; fixed per-call fixture usage makes fixture costs an arithmetic demonstration, not billing; fixture latency is local in-process time (live question latency is POST→complete wall time at poll granularity); the live Bell scenes stage has never run, so Relationships stays honestly empty and Storyline lanes derive from overview beats; fixture precompute covers only `the-bell-book` ([operations](operations.md)).

## 4. Owner checklist — public repository, demo, X post, form, ledger

Publication/submission require explicit owner approval. Nothing below was executed by the documentation agent.

**Repository**

- [ ] **Decide and add a repository `LICENSE` (§5) — currently none exists.** This is a legal choice; the agent did not choose one.
- [ ] Make the repository public if the competition requires it. *(Re-checked read-only on 2026-12-13 via `gh repo view`: `nrynss/sagabreaker` still reports `visibility: PRIVATE`.)* Owner performs any visibility change.
- [ ] Re-run the §7 checks on the exact commit to be judged; confirm no `.env`, key, passcode, local data directory or private upload is tracked (`.gitignore` covers build output and `deploy/.env`; verify anyway).
- [ ] Confirm `.github/workflows/ci.yml` is green on that commit (GitHub-side execution; local equivalents are in §7).

**Demo**

- [x] Live reader published at `https://sagabreaker.nryn.dev` and verified from a clean profile with no development cookies (2026-12-13, T8.9; Δ0 — §7). Re-verified 2026-12-14 (T9.12) from fresh Playwright profiles at 1280×800 and 390×844: landing hero/Savant/shelf, opening question, public-book chapter pane, Ask, spoiler limit, peek decline and reading settings, with no passcode header on any app request ([operations](operations.md) T9.12).
- [x] Record + post-process the production demo video per [demo](demo.md): final take completed (ledger 22 → 25, Δ3/3; earlier takes 1–4 each fixed one brittleness class — alias quote, recap statement, first-appearance quote). MP4 H.264 faststart, 1280×800, 111.1 s (idle poll span trimmed ≈54 s, documented in [demo](demo.md)), 2,079,317 bytes, SHA-256 `28d515ac1df8bde96be42453545ef0d4516f82a7fc62d14f3523a86a38c58156`, stored at VPS `/srv/sagabreaker/demo/demo.mp4` (0644, digest verified after upload) + local evidence copy; posters in `docs/assets/t8.9/` (363,525 bytes, viewed). Partial takes 1–4 remain local-only evidence and must not be published.
- [ ] **Owner decision:** re-record the demo against the redesigned reader, or publish the older T8.9 take with the caveat above. T9.12 only compared frames and screenshots; it did not re-record. **Owner-gated.**
- [ ] Publish the chosen video at a stable URL, then replace `<VIDEO_URL_TODO>` in §1 (and the §2 video row) with it. The live-reader URL needs no replacement. **Owner-gated.**

**X post**

- [ ] Approve/edit the §1 draft; replace `<VIDEO_URL_TODO>` once the video is published (live-reader URL already filled); recount in X's composer; post as owner. **Owner-gated.**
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
| `three` | `^0.187.0` → 0.187.0 | MIT (added in T7.4 constellation work, after the T6.4 table; re-checked by T8.9 from `web/node_modules/three/LICENSE`) |

### npm dependencies — dev/build-time only ([web/package.json](../web/package.json))

`@sveltejs/vite-plugin-svelte` 7.3.3 MIT · `@testing-library/svelte` 5.4.2 MIT · `@testing-library/user-event` 14.6.15 MIT · `@types/d3` 7.4.3 MIT · `@types/node` 24.19.5 MIT · `@types/three` 0.187.0 MIT · `jsdom` 28.1.0 MIT · `playwright` 1.66.0 Apache-2.0 (plus its `playwright-core` 1.66.0 Apache-2.0 dependency) · `svelte-check` 4.8.0 MIT · `typescript` 5.9.3 Apache-2.0 · `vite` 8.4.2 MIT · `vitest` 4.1.12 MIT. (`@types/three` and `playwright` were added after the T6.4 table — T7.4/tests — and are included here following the T8.9 re-check from `web/package-lock.json` and each package’s `LICENSE`.) These are not shipped as standalone runtime code in the binary, but the owner SBOM in §4 should still cover whatever the release process distributes.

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

### T8.9 production-finalize evidence (2026-12-13)

1. **Live release verified.** `GET https://sagabreaker.nryn.dev/healthz` →
   `{"provider":"configured","status":"ok"}`; VPS container image
   `sha256:f362868699e683e539358913838836b266cdb203c5c4520c3f74c9d470dcae0b`
   (matches [operations](operations.md) T8.8); source commit
   `2749bb27bc5f1b78583a2612d3ff911e9efc34c2`. Repo visibility re-checked
   read-only: still `PRIVATE`.
2. **Clean-profile verification (Δ0).** Fresh Playwright context
   (1280×800, system Chrome, host-resolver rule to a Cloudflare edge IP):
   landing → open public Bell Book whole-work by Book ID → unlock field
   verified `type=password` → atlas renders cast Mina/Wren/Teo,
   `Overview stage: committed`, 13 chronology beats, Wren selection and a
   beat→passage highlight; storyline scenes-pending state and disabled
   `0 edges` slider are the honest empty states. Ledger 13 → 13. No page
   errors; console resource errors were the expected passcode 403 and two
   404s. Network hosts: the site plus Cloudflare’s own
   `static.cloudflareinsights.com` beacon. Detail in [demo](demo.md).
3. **Recording take 1 aborted at the budget gate (Δ+2).** Ledger timeline:
   baseline 13 → whole unlock 13 → Q1 “Where is Teo?” complete **14**
   (Verified · Chapter 2 citation, highlight opened) → restricted
   provision dispatch **15** → **stop**: restricted stage read
   `uncertain` (transient while pending; the job committed server-side
   minutes later, DB read-back `committed` rev 1) and the pre-Generate
   projection gate correctly refused to click **Generate recap**. No Q2
   was asked. Partial take (local only, **not** for publication and not
   uploaded): WebM VP9 1280×800, 36.8 s, 3,890,165 bytes, SHA-256
   `7b9d05ba2ec813e2a32e5bd93481db7f246afd1d1e3cd47c8979fa6e7ab5209e`.
   Sampled frames, a contact sheet and the Q1 citation screenshot were
   viewed — passcode dots only (field is `type=password`), no keys or
   private text. Gates are in [demo](demo.md).
   **Rerun (authorized Δ≤3, aborted Δ2):** fixed polling (past
   `uncertain`, full 900 s) — ledger 15 → Q1 complete **16** (Verified ·
   Chapter 2 citation again) → restricted dispatch **17** → stage never
   committed: DB read-back `failed`, verbatim error
   `savant: output failed schema validation: character "c2" alias 0:
   atlas: invalid overview candidate: quote is rejected inside the limit`
   (charge settled, none pending). Gate refused **Generate recap** (the
   fallback would have cost +3); 1 authorized call unspent; no Q2/reveal
   filmed. Partial rerun take (local only, not uploaded): WebM VP9
   1280×800, 943.6 s, 68,284,347 bytes, SHA-256
   `d1dc7f601567e7c49e4e2619db3be7f399feaded98312cf8ca2c0934a37ec172`
   (~15 min is the idle stage wait). Unlock-masked screenshot viewed —
   dots only. Ledger total then **17**, all settled at 0 nanos.
   **Remediation + rerun 3 (same day):** alias-drop fix in
   `internal/atlas/cast.go` (bad alias quote/fields/token drops only the
   alias; first-quote failure stays fatal; new tests + race + full suite
   pass — see [operations](operations.md) T8.9), deployed as image
   `sha256:457bed2fc8afeca84a538e504e3ece0b7a156e9d470e39774d84483e480de418`
   after pre-deploy backup `sagabreaker-backup-pre-t89fix-20261213101759.tgz`
   (314,450 bytes, sha256 `f79b9798…765ca8f`); ledger still 17 after
   deploy. Rerun 3 (Δ3/3): Q1 → **18**, restricted overview → **19**
   committed in ~100 s (fix working; API gate VALID, sweeps zero),
   Recap Generate → **20** (one projection call) but the recap stage
   failed validation — verbatim: `reader: invalid recap candidate:
   recent_events statement 0 has words the permitted source does not` —
   panel `Recap unavailable.`, no retry (cap). Δ0 finish: whole-work
   chronology name-reveal passage, Wren selection, brass-token lane,
   honest `0 edges` slider. Take 3 retained locally only (WebM VP9
   1280×800, 219.1 s, 17,737,424 bytes, SHA-256
   `e6977ffb921c8040c371607b0393a5af54a588394a9c7d668262379731f04590`);
   **not** converted/uploaded and no posters committed, because the
   recap beat visibly fails. Final ledger **20**, all settled 0 nanos,
   none pending. Done-when (published demo recording) remains unmet
   pending a recap remediation decision + fresh authorization.
   **Round 4 (recap-filter fix + rerun 4):** per-statement filtering in
   `internal/reader/recap.go` (bad statements dropped, zero-survivor
   candidates rejected; tests repurposed/added, race + full suite pass),
   deployed as `sha256:8da08a18d8a161c0acb13ef54eb9e3ab0cd7dbe61643b2fcffca0aff7b0f437c`
   after backup `sagabreaker-backup-pre-t89recapfix-20261213102944.tgz`
   (368,002 bytes, sha256 `9c8d91c3…266e52`); ledger still 20 after
   deploy. Rerun 4 (Δ2/3): Q1 → **21**, restricted dispatch → **22**,
   DB stage `failed` within ~60 s — verbatim `character "c2" first
   appearance: atlas: invalid overview candidate: quote is rejected
   inside the limit` (alias-drop working; core quote fatal by design).
   Gate stopped the take (no recap attempt, 1 call unspent). Partial
   take 4 local only (WebM VP9 1280×800, 81.9 s, 7,027,641 bytes,
   SHA-256 `5b48249385f4dea5397bc72b789843e0f1fc2e99a89aa008b91e95c0ba2ffaf8`);
   unlock screenshot viewed (dots only). Final ledger **22**, all
   settled 0 nanos, none pending. Done-when remains unmet pending fresh
   authorization.
   **Round 5 (per-character fix + final take, completed):** in
   `internal/atlas/cast.go`, characters with bad first-appearance
   quotes/grounding now drop (with beat/thread cascade; unknown refs
   stay fatal; cast-empty still rejects) — tests updated/added, race +
   full suite pass. Deployed as
   `sha256:7d7e6a7fa494733bab41068bcde00aedb100fafdfeb9ef15a988135964bf4bfa`
   after backup `sagabreaker-backup-pre-t89castfix-20261213104001.tgz`
   (400,696 bytes, sha256 `29c3829e…7587c4`); ledger still 22 after
   deploy. Final take (Δ3/3): Q1 → **23**, restricted overview → **24**
   committed (gate VALID: Mina/Wren/Teo, 10 beats, 5 threads; sweeps
   zero), Recap Generate → **25** rendered via projection (`From story
   map`; Last appearances published empty after filtering; evidence
   button → passage highlight), Δ0 whole-work chronology name-reveal
   passage + storyline lane. MP4 H.264 faststart 1280×800, 111.1 s
   (idle poll trimmed ≈54 s), 2,079,317 bytes, SHA-256
   `28d515ac1df8bde96be42453545ef0d4516f82a7fc62d14f3523a86a38c58156`,
   stored VPS `/srv/sagabreaker/demo/demo.mp4` (0644, digest verified)
   + local copy; posters `docs/assets/t8.9/` (363,525 bytes, all
   viewed — dots only). Final ledger **25**, all settled 0 nanos.
   Recording done-when met **except publication**: owner publishes the
   stored video and fills `<VIDEO_URL_TODO>`.
4. **Credits re-check.** Every lockfile version in §5 was re-verified
   against `web/package-lock.json`; all T6.4 entries stand, and the three
   additions since (found missing by this re-check) are now tabled:
   `three` 0.187.0 MIT (runtime), `@types/three` 0.187.0 MIT and
   `playwright`/`playwright-core` 1.66.0 Apache-2.0 (dev).
5. **Link & secret scans (T8.9, clean tree).** Same clean-tree method as
   item 6 above (tracked files plus the three edited documents; untracked
   `docs/project.md` excluded and absent from the tree): **165 relative
   links checked, 0 missing files, 0 missing anchors**; 15 external
   Markdown links (the live site URL among them, verified by curl).
   Dynamic greps over the three documents confirmed the production
   passcode value and the VPS origin address do **not** appear in them
   (checked by value without printing either), and pattern greps found no
   key-shaped strings, topic ARNs, home paths or private IPs. No
   `<DEMO_URL>` placeholder remains.
6. **Scope.** Code + docs diff for T8.9: per-item filtering fixes in
   `internal/atlas/cast.go` (alias-drop, per-character cascade) and
   `internal/reader/recap.go` (per-statement filtering) with tests in
   `internal/atlas/remediation_test.go`, `internal/atlas/overview_test.go`
   and `internal/reader/recap_test.go`; docs in `README.md`,
   `docs/demo.md`, `docs/operations.md`, `docs/submission.md`; four
   poster screenshots in `docs/assets/t8.9/` (363,525 bytes total). The
   recorded MP4 is stored on the VPS (`/srv/sagabreaker/demo/demo.mp4`,
   §4/§7) and deliberately **not** committed to git. Nothing committed,
   pushed, posted or published by this task (publishing the stored
   video and submitting remain owner actions, §4).

## 8. Links, permissions and privacy attestation

- **Relative links (clean-tree checked, T8.9 recount):** every relative link in [README](../README.md), [demo](demo.md) and this file was script-checked in a clean copy of the tracked tree plus these three documents, excluding the untracked owner brief, `node_modules`, built `dist/` output and `.git` (§7 T8.9.5): **165 relative links, 0 missing files, 0 missing anchors**. (The T6.4 package-time count was 152; the current documents link slightly differently.) External links are limited to URLs already present in repository documents plus the verified live reader URL `https://sagabreaker.nryn.dev` — the SubQ docs/rules links in [implementation](implementation.md)/[provider](provider.md), the pinned Keel/Chaaya links, the Project Gutenberg links in [corpus/manifest.json](../corpus/manifest.json)/[corpus](corpus.md), the GitHub task-board/milestone/issue links carried over from the previous README and [task index](tasks.md), and the repository URL above. No video/demo URL was invented (the only placeholder is the owner-filled `<VIDEO_URL_TODO>`), and no relative link points at the untracked owner brief.
- **Permissions checked:** corpus manifest `verified` flags and SHA-256 values (§6); data-directory mode requirements and private-blob handling are the service's ([operations](operations.md)); this package grants nothing and changes no visibility (repo re-checked still `PRIVATE`, §7 T8.9.1).
- **Secrets/privacy:** the three delivered documents were grepped for key-shaped strings, credential assignments, absolute local home paths and non-loopback IP addresses, and — by value, without printing either — for the production passcode and the VPS origin address (§7 T8.9.5): none present. The only IP hits are the documented loopback default `127.0.0.1:8080`, and the only credential-shaped hits are environment-variable *names* in configuration instructions (as in [operations](operations.md) / `deploy/.env.example` placeholders) with no values. Four poster screenshots **are** included in the repo under `docs/assets/t8.9/` (`unlock-masked.png`, `q1-citation.png`, `restricted-recap.png`, `reveal-passage.png`; 363,525 bytes total) — every one viewed: passcode field shows dots only, and the only text shown is public Bell Book text plus the public Book ID; no keys, session material or private text appears in any poster or in the recorded video's reviewed frames ([demo](demo.md)). The untracked owner brief `docs/project.md` was not touched by T8.9 and is **not** part of this package.
- **Owner-gated actions stayed unexecuted:** no X post, no entry-form submission, no video publication or repo visibility change, no commit/push by this task. (Live reader publication itself was the already-deployed T8.5/T8.8 production state, verified read-only here.)
