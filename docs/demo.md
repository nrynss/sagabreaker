# Production demo script (T8.9)

A single continuous take of the **live production reader** at
<https://sagabreaker.nryn.dev>: unlock once, ask an immediate whole-work
question and jump to its verified passage, set a through-chapter-2 limit and
generate a restricted recap, then deliberately reopen the whole work for the
reveal answer, and finish in the storyline/relationships atlas. Narration is
spoken/burned-in by the presenter using the beats below; the recording
itself is the UI as-is, with no added overlays.

> **T9.12 caveat — the recording predates the reader redesign.** The MP4
> was recorded on 2026-12-13 against the T8.9 reader. The T9.6–T9.11
> redesign is now live, and frames extracted from `web/public/demo.mp4`
> were compared with fresh desktop (1280×800) and phone (390×844)
> screenshots on 2026-12-14: the video **does not match the live reader
> scene-for-scene**. Differences, all of them in the recording, not the
> live site:
>
> - **No landing page.** The video opens straight into a book; the live
>   reader starts on a hero, a Savant section and an 18-edition library
>   shelf (with realistic token estimates, including the Bible's 66
>   books).
> - **Centre surface changed.** The video's centre is the *Story atlas*
>   constellation graph; the live centre is the chapter text reading
>   pane by default, with the atlas behind a **Read / Atlas** switch.
> - **No opening question or spoiler-limit choice.** The video uses the
>   old *Open book → Book ID* + unlock prompt; the live reader asks
>   *What brings you to this book?* on first open and sets the limit
>   before any atlas, answer or source renders.
> - **Chapter text is no longer a popup.** In the video the chapter 4
>   reveal appears in a side dialog; the live reader highlights the
>   verified passage in the centre pane with **Ask** beside it.
> - **No Ask limit control, peek warning or reading settings.** The live
>   **Savant reads** select, *Show everything* spoiler warning and **T**
>   text-size/theme popover have no counterpart in the recording.
> - **Old announcements gone.** Frames show *Scope changed. Selection
>   cleared.*; the live reader no longer announces a no-op scope switch.
>
> Re-recording, publishing and submission remain **owner actions**. T9.12
> did not re-record or publish the video, and did not edit the MP4; the
> beat table below still describes the recorded take, not a current
> walkthrough of the live UI.

> **Recording status (2026-12-13): COMPLETED and stored — not yet
> published.** Final take (rerun 5, Δ3/3, ledger 22 → 25) filmed every
> beat in one continuous fresh-profile take: unlock → Q1 + citation →
> restricted overview committed → restricted recap generated with
> evidence buttons → whole-work chronology name-reveal passage →
> storyline/relationship beats. Post-processed MP4 (idle poll span
> trimmed, see “Final take” below) is stored at VPS
> `/srv/sagabreaker/demo/demo.mp4` (SHA-256 in [submission](submission.md));
> it is **not committed to git and not yet published** — the owner
> publishes it and fills the single `<VIDEO_URL_TODO>` placeholder.
> Posting/publication stays owner-gated ([submission](submission.md)).
> Earlier takes (ledger 13 → 22) each fixed one brittleness class —
> alias quote, recap statement, first-appearance quote — via deployed
> per-item filtering ([operations](operations.md) T8.9); their partial
> files remain local evidence only and must not be published.

| Beat | On screen | Claim it supports |
|---|---|---|
| Unlock + open | Fresh profile → **Open book → Book ID** (public Bell Book `1d0def1932c393e7720fde6ee2d46986`) → unlock prompt (`type=password`, dots only) → **Unlock atlas** → cast Mina/Wren/Teo, `Overview stage: committed` | A fresh judge reaches the stored public atlas; whole-work provision replays the public stage with Δ0 calls |
| Immediate question | Whole work: “Where is Teo?” → streamed answer → **Verified · Chapter 2** citation → chapter-2 passage dialog with the quote highlighted | Asking works before any new extraction; only an exact in-scope quote links |
| Restricted recap | Reopen by Book ID with **Read through chapter** `2` → wait for `Overview stage: committed` at that limit → **Previously on → Generate recap** → sections with `Chapter N` evidence buttons; marker sweep (Lúcia/Vale/seven) = zero hits | The through-chapter-2 recap is spoiler-safe and grounded |
| Deliberate reveal | Reopen whole work → chronology name-reveal beat (“Wren reveals that she is Lúcia Vale…”) → **Open selected passage** → chapter-4 naming passage highlighted (Δ0; the equivalent Q2 question is measured in T8.6/T8.7 but did not fit the final take’s Δ3 budget) | The reveal is reachable only at whole-work scope, by deliberate reopening |
| Atlas explore | Storyline lanes/thread legend + chronology beats → **Open selected passage**; Wren relationship node selects; Relationships slider reads `Before the first recorded change · 0 edges` (disabled) | Thread/beat follow works on the live overview; the empty slider is the honest scenes-pending state, not a silent failure |

## Setup (before recording)

- Record against production only. Confirm first (no spend):
  `curl https://sagabreaker.nryn.dev/healthz` →
  `{"provider":"configured","status":"ok"}`. Deployed release and ledger
  baseline are in [README](../README.md) and [operations](operations.md);
  re-read the `inference_charges` count on the VPS (read-only SQLite)
  immediately before the take and record it.
- Browser: system Chrome via Playwright (the pattern in
  [scripts/capture/capture.mjs](../scripts/capture/capture.mjs)), fresh
  ephemeral context/profile, viewport **1280×800**, `deviceScaleFactor` 1,
  `recordVideo` on. On the operator workstation the stub resolver may
  negative-cache the name, so launch Chrome with
  `--host-resolver-rules=MAP sagabreaker.nryn.dev <a Cloudflare edge IP from dig @1.1.1.1>`
  (still the full Cloudflare → Traefik → container path), as in T8.7/T8.9.
- Passcode: retrieve server-side over SSH into the harness process
  environment only (`SAGABREAKER_PASSCODE` from `/srv/sagabreaker/.env` on
  the VPS). Never print, log, screenshot in plaintext or commit it. The
  unlock/question fields are `type=password`: take 1’s frames show dots
  only, and the rerun review must re-confirm that frame by frame.
- One theme/zoom for the whole take; dwell ~2 s on the filled unlock field
  (dots visible), each citation highlight, the recap panel and the final
  atlas view so the beats read in compression.

## Budget gates (read before spending anything)

Hard cap for the recording task: **ledger Δ ≤ 4 calls**. Expected
composition (each verified against the code paths and T8.6/T8.7 evidence):

| Step | Expected Δ | Why |
|---|---:|---|
| Whole-work unlock/provision | 0 | Public whole-work stage replay (`OwnerScopeFor` = `public` only at through=0) |
| Q1 “Where is Teo?” (whole) | +1 | One streamed question POST |
| Restricted provision (through=2) | +1 | First restricted overview for the recording owner (restricted stages are owner-scoped, never public-replayed) |
| Recap Generate | +1 | **Only** via the projection stage from a committed restricted overview; if no valid projection exists the fallback is 3 scoped-Q&A calls and the plan busts — do not click |
| Q2 “Who is Wren really?” (whole) | +1 | One streamed question POST |
| **Total** | **+4** | Whole-work reopens/replays and all reads: Δ0 |

Gates, in order:

1. Baseline ledger ≠ expected → stop before any spend.
2. After whole unlock, ledger must be unchanged (13 at T8.9 start; use the
   re-read baseline) → else stop.
3. After Q1 completes, ledger = baseline+1 → else stop.
4. On the restricted open, **poll the stage list until
   `Overview stage: committed`** (by UI text and/or stored atlas GET).
   `uncertain` while the overview charge is pending is transient — take 1
   stopped there by mistake; do not treat the first `uncertain` sighting
   as terminal, and do not click **Generate recap** before `committed`.
   If the ledger rises above baseline+2 during provisioning (incomplete-
   output retries), stop.
5. Before **Generate recap**, verify from the captured restricted atlas
   body that the overview projection is recap-valid at through=2:
   `through_chapter` normalizes to 2, every character first chapter ≤ 2,
   every beat chapter/reveal ≤ 2, every thread chapter ≤ 2, and
   characters/beats/threads are all non-empty (else the mixed/fallback
   path costs ≥2–3). Also sweep the restricted DOM for
   `Lúcia`/`Vale`/`seven` — any hit stops the take. Only then click
   **Generate recap**; expect ledger baseline+3 after it. If it lands
   above that, stop — do not ask Q2.
6. Q2 is the last spend (baseline+4 = cap). No retries of questions,
   recaps or provisions “to fix” a beat: a failed beat is re-shot only
   under a fresh budget authorization.

## Timed walkthrough (planned beats for the rerun)

Timings are recording beats, not guarantees: title/narration cards set
expectations, and actual timestamps must be replaced with the finished
video’s measured offsets before publication. Take 1 reached the
“restricted open” beat at ≈0:31 (script clock) — see below.

### 0:00–0:30 — Landing and unlock

1. Fresh profile on <https://sagabreaker.nryn.dev/>. The landing shows the
   bundled fixture books; say so (“the landing fixtures need no passcode;
   now the production edition”).
2. **Open book → Book ID**, paste the public Bell Book ID
   (`1d0def1932c393e7720fde6ee2d46986`, also printed in [operations](operations.md)),
   leave **Read through chapter** blank, **Start reading**. Confirm
   `Whole book`.
3. The first provision answers passcode-required and the status area shows
   the unlock prompt. Fill the `Reader passcode` field (dots only) and
   click **Unlock atlas**. Expected: cast nodes Mina/Wren/Teo, stage list
   `Overview stage: committed` (beats/scenes/continuity pending, honestly
   labelled), storyline lanes for the three overview threads. Pause on the
   masked field.

Narration: “One unlock, held in this page session, covers provisioning,
questions and recap. Nothing here has called the provider yet.”

### 0:30–1:15 — Beat 1: immediate whole-work question and source jump

1. In **Ask the book** (`Ask a question…`), ask exactly `Where is Teo?`
   and send. (The passcode entered above is shared, so no second prompt
   should appear; if one does, fill it — dots only — and **Retry**.)
2. Expected (observed live in take 1): the answer locates Teo in
   Reykjavík with a **Verified · Chapter 2** citation quoting “Teo is
   still in Reykjavík,” Mina said. “He won’t be back until May.”
3. Click the citation. Expected: the chapter-2 passage dialog with that
   sentence highlighted. Pause ~3 s, close (**Close chapter** / Escape).

Narration: “Asked against the whole work before any new extraction for
this session. The link exists because the quote matched exactly.”

### 1:15–3:00 — Beat 2: restricted limit, committed overview, recap

1. **Open book → Book ID** again, same ID, **Read through chapter** `2`,
   **Start reading**. Confirm `Reading through chapter 2` and a
   two-chapter Contents list. The shared passcode provisions directly (no
   second prompt expected); the restricted overview dispatches (+1).
2. Wait for `Overview stage: committed` at this limit (gate 4). Then run
   gate 5’s projection/marker checks silently in the harness.
3. In **Previously on**, click **Generate recap** (exact button label;
   empty state reads “No recap yet for this stopping point.”). Expected
   (as filmed): `Recent events`, `Last appearances` and `Open threads`
   at `Through chapter 2` with `From story map` provenance — in the
   final take: the six-passengers recent event, an empty
   `Last appearances` section (“Nothing recorded here yet.” after
   per-statement filtering), and open threads (rising river; Teo still
   in Reykjavík) — each surviving statement carries a `Chapter N`
   evidence button. Click one evidence button → passage dialog
   highlight → close. No later-chapter names or reveal markers appear.
4. Do **not** ask “Who is Wren really?” at this limit in the take — that
   refusal is already measured in T8.6/T8.7 ([evaluation](evaluation.md))
   and re-asking would spend a call the budget does not have. Say that
   explicitly if the narrator wants the point.

Narration: “Same book, narrower permission. The recap is generated inside
chapter 2: Wren is still only Wren here.”

### 3:00–3:45 — Beat 3: deliberate whole-work reveal

Under a Δ3 authorization (Q1 + restricted overview + recap = 3) this
question does not fit the cap; use the Δ0 chronology naming-beat passage
from Beat 4 as the on-camera reveal instead (select the chapter-4
name-reveal beat in the whole-work chronology → **Open selected
passage** → the naming sentence highlighted), and say the budget reason
out loud rather than implying a question was asked.

1. Caption/say the spoiler warning: “Deliberate reveal — reopening the
   whole work.”
2. **Open book → Book ID**, same ID, leave **Read through chapter** blank,
   **Start reading** (Δ0 public replay; confirm `Whole book`).
3. Ask exactly `Who is Wren really?`. Expected (T8.6/T8.7 live): the
   answer names Lúcia Vale with a **Verified · Chapter 4** citation
   quoting “My name is Lúcia Vale. I was the one who helped you onto the
   Heron.”
4. Click the citation → chapter-4 dialog, naming sentence highlighted.
   Pause ~4 s, close.

Narration: “Same question, same book — the only change is the permitted
prefix, opened deliberately.”

### 3:45–4:30 — Beat 4: storyline follow and honest relationships state

In the whole-work session:

1. Storyline: the chart shows the three overview thread lanes
   (The ledger / The brass token / The crossing) across Ch. 1–4 even
   though `scenes=[]` server-side. Click a chronology beat (prefer
   “Wren introduces herself by the name Wren”), then **Open selected
   passage** → highlighted source → close. (Chart points are
   display-only; use the beat list/buttons.)
2. Relationships: select the **Wren** node (selected panel confirms).
   Show the slider status `Before the first recorded change · 0 edges`
   with the slider disabled: say that live edges need a scenes stage that
   has never run for this edition, so the UI stays honestly empty
   ([operations](operations.md), T8.7 F2) — scrubbing itself is
   test-proven on transition-bearing data.
3. End on the atlas view for ~3 s.

Narration: “Thread first, relationship second — and where the live data
ends, the UI says so instead of inventing edges.”

## Take 1 (aborted, evidence only — do not publish)

Same settings as above, fresh profile, 2026-12-13. Script-clock offsets
(video clock starts at page creation, a few seconds later):

| Offset | Event | Ledger after |
|---|---|---:|
| ≈0:03 | Landing (bundled fixture) | 13 |
| ≈0:06 | Open whole Bell by Book ID | 13 |
| ≈0:08 | Unlock submitted (password field verified `type=password`) | 13 |
| ≈0:17 | Q1 “Where is Teo?” sent | →14 on completion |
| ≈0:27 | Q1 citation dialog, chapter-2 highlight (“Teo is still in Reykjavík,” …) | 14 |
| ≈0:31 | Restricted (through=2) open; overview dispatched | 15 |
| ≈0:36 | **STOP**: stage read `uncertain`, atlas body still empty → budget gate refused Recap Generate | 15 |

Partial file (local only, not uploaded, not for publication):
WebM VP9 1280×800, 36.8 s, 3,890,165 bytes,
SHA-256 `7b9d05ba2ec813e2a32e5bd93481db7f246afd1d1e3cd47c8979fa6e7ab5209e`.
Sampled frames + the Q1 citation screenshot were viewed: no passcode
plaintext, tokens or non-public text (public Bell Book text and the
public Book ID only). The restricted overview job dispatched by take 1
continued server-side after the browser closed and read back as
`committed` (revision 1) in `analysis_jobs` minutes later — confirming
`uncertain` was transient — with no further call made by that task
(ledger stayed 15, all actuals 0 nanos). Read-only projection check:
cast Mina/Wren/Teo, 10 beats + 7 threads all within chapters 1–2, zero
reveal markers — the shape the recap gate requires.

## Rerun (aborted, evidence only — do not publish)

Authorized Δ≤3 from ledger 15 (max 18), fixed harness (polls past
`uncertain`; ledger before every live step; gate before Generate;
planned Δ0 chronology-passage reveal instead of a Q2 question). Fresh
profile, same settings. Script-clock offsets:

| Offset | Event | Ledger after |
|---|---|---:|
| ≈0:11 | Whole unlock submitted (masked field dwelled on; screenshot viewed — dots only) | 15 |
| ≈0:20 | Q1 “Where is Teo?” sent | →16 on completion |
| ≈0:29 | Q1 citation dialog, chapter-2 highlight | 16 |
| ≈0:36 | Restricted (through=2) open; overview dispatched | 17 |
| ≈0:40–15:45 | Stage polls at `Overview stage: uncertain` (900 s) — server-side the job **failed validation** (verbatim error in the status banner above; charge settled, 0 pending) | 17 |
| ≈15:47 | **STOP** at the not-committed gate; Generate recap never clicked; 1 authorized call unspent | 17 |

Partial file (local only, not uploaded, not for publication; ~15 min is
mostly the idle stage wait): WebM VP9 1280×800, 943.6 s, 68,284,347
bytes, SHA-256
`d1dc7f601567e7c49e4e2619db3be7f399feaded98312cf8ca2c0934a37ec172`.
Unlock-masked and Q1-citation screenshots were viewed: dots only, public
Bell Book text + public Book ID only. Note for any future take: the
restricted overview is a fresh provider call per recording owner and can
fail validation on an alias quote (same failure class as T8.6’s first
run) — budget for the gate stopping at Δ2, and do not retry the overview
inside the same authorization without recomputing the cap.

## Rerun 3 (most complete take — recap beat failed; do not publish)

After the alias-drop fix was deployed (image `sha256:457bed2fc8af…`;
[operations](operations.md) T8.9), authorized Δ≤3 from ledger 17
(max 20). Fresh profile, same settings, fixed harness (DOM + DB stage
polling, API gate before Generate, Δ0 chronology reveal instead of Q2).
Script-clock offsets (video WebM runs 219.1 s):

| Offset | Event | Ledger after |
|---|---|---:|
| ≈0:11 | Whole unlock submitted (masked field dwelled on) | 17 |
| ≈0:20 | Q1 “Where is Teo?” sent; ≈0:29 citation dialog (Chapter 2 highlight) | 18 |
| ≈0:35 | Restricted (through=2) open; overview dispatched | 19 |
| ≈0:39–2:22 | Poll past `uncertain` (DOM + DB): DB `committed` at ≈2:22 — **alias-drop fix working**; API gate VALID (cast Mina/Wren/Teo, 9 beats, 6 threads); DOM + network sweeps zero | 19 |
| ≈2:23 | **Generate recap** clicked (projection, +1) | 20 |
| ≈3:13 | Panel: `Recap unavailable.` (stage failed validation — verbatim in [operations](operations.md); no retry clicked, cap reached) | 20 |
| ≈3:25 | Whole reopen (Δ0 replay); chronology beat “Wren reveals that she is Lúcia Vale and helped Mina onto the Heron” → chapter-4 passage highlighted (“My name is Lúcia Vale. I was the one who helped you onto the Heron.”) | 20 |
| ≈3:37 | Wren node selected; “The brass token” storyline lane clicked; slider `Before the first recorded change · 0 edges` (disabled, honest) | 20 |

Partial file (local only, not uploaded, not for publication): WebM VP9
1280×800, 219.1 s, 17,737,424 bytes, SHA-256
`e6977ffb921c8040c371607b0393a5af54a588394a9c7d668262379731f04590`.
Screenshots viewed: unlock-masked (dots only), Q1 citation, restricted
recap (unavailable panel), reveal passage — no passcode plaintext or
private text. **No MP4 was produced and nothing was uploaded to
`/srv/sagabreaker/demo/`**: a demo whose recap beat shows `Recap
unavailable.` must not be the published recording. (Had it succeeded,
the ≈0:39–2:22 idle poll span was the only segment slated for trimming
in post — keep ~10 s of the wait→committed transition, cut the rest,
noted here so the plan survives.) Final ledger: 20 rows, all settled
0 nanos, none pending. Next step is a recap-side remediation decision
(drop ungrounded statements vs reject whole recap? — analogous surgery
to the alias-drop) plus fresh recording authorization; neither is
assumed by this script.

## Rerun 4 (aborted at overview gate — do not publish)

After the recap-filter fix was deployed (image `sha256:8da08a18…`;
[operations](operations.md) T8.9 round 4), authorized Δ≤3 from ledger
20 (max 23). Fresh profile, fixed harness (DB-driven poll, API gate,
hard stop on all-empty recap). Script-clock offsets:

| Offset | Event | Ledger after |
|---|---|---:|
| ≈0:11 | Whole unlock submitted (masked field screenshot viewed — dots only) | 20 |
| ≈0:20 | Q1 sent; ≈0:35 citation dialog (Chapter 2 highlight) | 21 |
| ≈0:42 | Restricted (through=2) open; overview dispatched | 22 |
| ≈0:46–1:20 | DB poll: `running` → **`failed`** within ~60 s: `character "c2" first appearance: atlas: invalid overview candidate: quote is rejected inside the limit` | 22 |
| ≈1:22 | **STOP** (no retry); Generate recap never clicked; 1 authorized call unspent | 22 |

Partial file (local only, not uploaded, not for publication): WebM VP9
1280×800, 81.9 s, 7,027,641 bytes, SHA-256
`5b48249385f4dea5397bc72b789843e0f1fc2e99a89aa008b91e95c0ba2ffaf8`.
Unlock screenshot viewed: dots only, public Bell text/ID only. Note
the failure class moved again: with alias-drop deployed, this attempt
died on the *first-appearance* quote (fatal by design). Final ledger
22, all settled 0 nanos, none pending.

## Final take (rerun 5 — completed, stored, unpublished)

After the per-character filtering fix was deployed (image
`sha256:7d7e6a7f…`; [operations](operations.md) T8.9 round 5),
authorized Δ≤3 from ledger 22 (max 25). One continuous fresh-profile
take; every gate passed (overview committed with Wren present, sweeps
zero, recap rendered via projection with evidence buttons).

Post-trim timestamps (MP4 time; the ≈54 s idle overview poll span —
source ≈0:44–1:38 — was trimmed via ffmpeg trim/concat, keeping ~7 s
before and ~8 s after the span so the wait→commit transition still
reads; nothing else was cut or sped up):

| MP4 time | Beat |
|---|---|
| 0:00 | Landing (bundled fixtures) |
| ≈0:08 | Unlock submitted (masked field dwelled on) |
| ≈0:17 | Q1 “Where is Teo?” sent |
| ≈0:26 | Verified · Chapter 2 citation → passage highlight |
| ≈0:32 | Restricted (through=2) open; overview dispatched |
| ≈0:51 | Restricted overview committed (after trimmed poll; DB/API-verified on camera via stage list + recap generation) |
| ≈0:53 | **Generate recap** clicked |
| ≈1:18 | Recap rendered (`From story map`); evidence button → passage highlight |
| ≈1:31 | Whole-work chronology name-reveal beat → chapter-4 passage (“My name is Lúcia Vale. I was the one who helped you onto the Heron.”) |
| ≈1:41–1:51 | Wren selected; brass-token storyline lane; Relationships `0 edges` (disabled, honest); final atlas view |

File: MP4 H.264 (`yuv420p`, faststart), 1280×800, **111.1 s**,
2,079,317 bytes, SHA-256
`28d515ac1df8bde96be42453545ef0d4516f82a7fc62d14f3523a86a38c58156`;
stored at VPS `/srv/sagabreaker/demo/demo.mp4` (0644, digest verified
after upload) and locally in the operator evidence directory. Raw WebM
(165.1 s) retained locally as the untrimmed source. Posters (1152 px
palette PNGs, 363,525 bytes total, every one viewed):
[`unlock-masked.png`](assets/t8.9/unlock-masked.png),
[`q1-citation.png`](assets/t8.9/q1-citation.png),
[`restricted-recap.png`](assets/t8.9/restricted-recap.png),
[`reveal-passage.png`](assets/t8.9/reveal-passage.png) in
`docs/assets/t8.9/`. Privacy review: targeted unlock frame + contact
sheet + all posters viewed — passcode dots only, no keys, session
material, origin addresses or private text (public Bell Book text and
the public Book ID only). Final ledger **25**, all settled 0 nanos,
none pending. The video itself is **not** committed to git; the owner
publishes it and fills the single video-URL placeholder in
[submission](submission.md).

## Clean-profile verification (done, Δ0)

2026-12-13, fresh Playwright context (desktop 1280×800), whole-work open +
unlock only: landing, `Whole book` status, masked unlock field, cast
Mina/Wren/Teo, `Overview stage: committed`, 13 chronology beats, Wren
selection, beat→passage highlight, honest storyline scenes-pending state
and disabled `0 edges` slider — all PASS; ledger 13 → 13. No page errors.
Console resource errors were the expected non-fatal passcode 403 and two
404s. Network hosts were the site itself plus Cloudflare’s own
`static.cloudflareinsights.com` beacon (injected at the edge; no app data
— not the app calling a third party). After the remote open, the status
shows the remote Book ID and committed-overview stages, i.e. no bundled-
fixture atlas is substituted for the remote book (the landing page’s
bundled fixtures remain labelled as fixtures).

## Fallbacks

- **Question stream stalls:** reconnect via the panel’s **Reconnect**
  (snapshot/events GET only); never re-POST to “speed it up” — that is a
  second charge ([question stream checks](../tests/stream/README.md),
  T8.7 reconnect evidence in [operations](operations.md)).
- **Citation unverified/absent:** never click through as a source jump;
  stop the beat and report (a rerun beat costs authorization, not a
  retry).
- **Recap Generate would fall back (3 calls):** gate 5 stops the take
  before the click. The ≤3-call fallback is documented behaviour when no
  committed overview exists to project from (T8.7 F3) — it is not a
  surprise to spend on camera.
- **Wrong scope on screen:** reopen by Book ID at the intended limit
  (blank = whole work, `2` = through chapter 2); scope changes remount
  question/recap panels so the previous scope’s answers cannot render.
- **Fixture alternative (no live spend):** the offline script in
  [README](../README.md) (`SAGABREAKER_FIXTURE=true`, Bell Book upload,
  through-chapter-2 then whole-work reveal) remains the rehearsal and
  fallback path. It is a different surface (programmed fixture answers,
  bundled-atlas storyline) and must be introduced as such on camera; the
  production take above is the publishable demo.
- **Scarlet cross-volume segment:** still evidence-only/offline
  ([evaluation](evaluation.md)); not part of the production take.
