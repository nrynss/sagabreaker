# Reader demonstration script (T6.4)

A timed, repeatable walkthrough for recording or presenting Sagabreaker. It uses only checked-in fixtures — **no live provider call, no API key, and no private data** — so it can be rehearsed offline in fixture mode. Timings below are suggested recording beats, not measured runtimes. No recording is claimed to exist yet; capture and publication are owner actions (see the checklist in [submission](submission.md), and [T7.4 in the task index](tasks.md)).

> **Read the mode table before recording.** The demo deliberately uses two surfaces, and the narration must say so. Conflating them would over-claim: the bundled web fixture has no spoiler limit, and imported books have no storyline atlas in the current demo wiring.

| Surface | How you get there | What it honestly shows | What it does **not** show |
|---|---|---|---|
| **Imported fixture-server book** | Embedded/fixture server (`SAGABREAKER_FIXTURE=true`) + **Open book** with [The Bell Book](../testdata/stories/the-bell-book.txt) | Immediate question before any atlas extraction, verified-citation jump, through-chapter recap, insufficient-evidence refusal, deliberate whole-work reveal | Storyline/relationship atlas for the imported copy (analysis provisioning is not an HTTP operation yet — [atlas API](atlas-api.md), [operations](operations.md)) |
| **Bundled Bell Book fixture** | Work selector (“Select work”) → *The Bell Book* in the embedded UI or Vite dev server | Hand-authored storyline, thread legend, relationship slider, recap fixture at each scope | Spoiler safety: its question panel searches the **whole work** with no spoiler limit ([web README](../web/README.md)) |
| **Scarlet evidence-only segment** | Terminal benchmark/test, or **Find phrase** on an imported whole-work *Scarlet* | Cross-volume `RACHE` evidence link resolved offline in the checked-in text ([evaluation](evaluation.md)) | Any live-model discovery — no model was involved in finding or verifying that link |

## Setup (before recording)

Prerequisites and the full build are in the [README](../README.md) and [operations](operations.md). The recording should use the embedded binary in fixture mode so the URL bar and host match the deployed shape:

```sh
(cd web && npm ci && npm run build)
cp -r web/dist/. internal/app/dist/
CGO_ENABLED=0 go build -o sagabreaker ./cmd/sagabreaker
SAGABREAKER_FIXTURE=true ./sagabreaker        # http://127.0.0.1:8080, data in ./data
curl http://127.0.0.1:8080/healthz            # expect {"provider":"fixture","status":"ok"}
```

Preflight checks (same commands recorded in [evaluation](evaluation.md) and [operations](operations.md)):

```sh
go test ./tests/e2e/ -count=1                  # full reader flow + evidence faults, offline
go run ./scripts/benchmark                     # fixture totals printed for the closing numbers
```

Fallback if anything live is slow: there is nothing live to be slow. Fixture mode constructs no network transport and ignores any key. If a question stream stalls in a live experiment instead, reconnect by snapshot/events only — reconnecting must never repeat the paid POST ([implementation](implementation.md), [question stream checks](../tests/stream/README.md)) — or abandon the live attempt and switch to this fixture script.

Suggested recording settings: 1080p capture, browser at 100% zoom in a clean profile, one theme chosen before the take and kept throughout (so text stays legible in compression), keyboard focus visible, and the on-screen caption lines below burned in or spoken. Put a caption card up at the start: **“Fixture demo — deterministic offline provider. Live results are unverified; see evaluation.”**

## Timed walkthrough (≈6 minutes)

### 0:00–0:45 — Returning-reader premise

On screen: the embedded reader, bundled *The Bell Book* selected, status line showing the work. Caption: **“You left this story months ago. Sagabreaker lets you ask before anything is extracted — and keeps later chapters out until you open them.”**

Say: “Imagine you are at the end of chapter 2. You remember a token, a missing ferryman’s son, and a woman who only gave a first name. Watch what the reader will — and will not — tell you at that stopping point.”

### 0:45–1:45 — Beat 1: immediate question and source jump (through chapter 2)

1. Click **Open book** (header). On the **Upload** tab choose `testdata/stories/the-bell-book.txt` (the Upload tab has no Title field — that field is only on the Paste tab).
2. Set **Read through chapter** to `2`.
3. Click **Start reading**. Confirm the header/status reads *Reading through chapter 2* and the Ask panel is headed *Ask the book* with the scope line *Through chapter 2*.
4. Press `/` (shortcut: ask a question) or click the **Ask a question…** box. Type exactly:

   ```text
   Where is Teo?
   ```

   Press Enter (or the **Send question** button).

   *Why this question:* it is one of the few questions the deterministic fixture provider is programmed to answer from the visible prefix ([question stream checks](../tests/stream/README.md)); an improvised name-the-token-owner question would correctly return insufficient evidence in fixture mode and makes a bad recording beat.

Expected screen: the streamed answer “Teo is still in Reykjavík”, followed by a citation button labelled **Verified · Chapter 2** quoting “Teo is still in Reykjavík”. Caption: **“Asked before any atlas extraction. Only an exact, in-scope quote becomes a link.”**

5. Click the verified citation. Expected: the passage dialog opens at chapter 2, the quoted sentence is highlighted and scrolled into the centre of the dialog. Pause on the highlight. Close the dialog (Escape).

Narration: “The answer did not invent a location. The quote had to match the permitted text exactly, inside chapter 2, before it could link anywhere.”

### 1:45–3:00 — Beat 2: restricted recap, then the refused identity question

Stay in the **same through-chapter-2 copy. Do not widen it.**

1. In the **Previously on** panel (mode label *Through chapter 2*), click **Generate recap** if the panel shows “No recap yet for this stopping point.”
2. Expected screen: *Recent events*, *Last appearances* and *Open threads* containing only chapters 1–2 material — e.g. “A woman in a green coat set down a brass token.” (chapter 1) and the chapter-2 last-entry reading with **six** passengers as the open thread. Caption: **“Recap through chapter 2 — no future identity, no chapter 3–4 beats.”**

   Note for the presenter: in the demo wiring (no host-supplied `analysis_id`) the recap shown for an imported book is the deterministic fixture at that scope, discarded on scope change ([App.svelte](../web/src/App.svelte) demo wiring; [recap fixtures](../web/src/lib/recap/fixtures.ts)). Say “fixture recap at this scope” if precision matters on camera.

3. In **Ask the book**, type exactly and send:

   ```text
   Who is Wren really?
   ```

Expected screen: the answer is the insufficient-evidence sentence — “I couldn’t find enough evidence in the visible text to answer that.” — with no verified citation to a later name. Caption: **“At through-chapter-2, ‘Who is Wren really?’ is refused, not spoiled.”**

Narration: “The system had *seen* a woman called Wren set down a brass token. What it must not do at this stopping point is complete her identity from chapter 4. The refusal comes from the source boundary and evidence check, not from politeness.”

### 3:00–3:45 — Beat 3: deliberate full-work reveal (pause and warn)

1. Pause. Caption/say the spoiler warning out loud: **“Deliberate reveal — opening the whole work now.”**
2. Click **Open book** again. **Upload** the same `testdata/stories/the-bell-book.txt` file. This time **leave Read through chapter blank** (placeholder *Whole book*). Click **Start reading**.
3. Confirm the status reads *Whole book*. Ask again, exactly:

   ```text
   Who is Wren really?
   ```

Expected screen: the streamed answer now contains “My name is Lúcia Vale.” (the chapter-4 sentence: “My name is Lúcia Vale. I was the one who helped you onto the Heron.”) and a **Verified · Chapter 4** citation opens that passage. Caption: **“Whole work only: the reveal is answerable — because the reader chose to open it.”**

4. In **Previously on** for this whole-work copy, click **Generate recap**. Expected: the entire-work recap now includes the chapter-4 naming statement. Leave both the answer and the recap on screen together for the contrast shot.

Narration: “Same question, same book. The only thing that changed is the permitted prefix — and the reveal was a deliberate reopening, not a leak through a recap, suggestion or citation.”

### 3:45–5:00 — Beat 4: storyline thread follow and relationship slider (bundled atlas)

This beat uses the bundled fixture atlas; say so (“Now the hand-authored atlas for the same short story”).

1. Use the header work selector (**Select work**) and choose **The Bell Book** (the bundled copy, not your imported copies). The centre panel is the *Story atlas* for the four-chapter fixture.
2. Thread follow: click the legend button **The brass token** under the chapter map. Expected: that thread stays opaque while the other legend threads dim, and the shared explorer selection follows the token thread. Then select a beat in the **Storyline** section’s **Beats** list (the listbox labelled “Beats”, whose entries are `role="option"` items showing beat title + chapter — the SVG chart itself is display-only with `pointer-events: none`, so do not try to click chart points). Click a token/Wren beat there; the selected panel shows the beat title and chapter with an **Open selected passage** button. Click **Open selected passage** to jump to its source, then **Clear selection**.
   The Storyline toolbar above the chart also works once a beat is selected (**Zoom in**, **Zoom out**, **Reset zoom**, **Expand selected beat**, **Open selected beat source**) — exact labels are in the Storyline toolbar ([Storyline.svelte](../web/src/lib/atlas/storyline/Storyline.svelte)). Keyboard: arrow keys move in the Beats list, Enter opens a beat’s source, Esc clears the beat selection.
3. Relationship slider: scroll to **Relationships**. Click/focus the **Relationship time** slider (`aria-label="Relationship time"`), press **Home** (status: *Before the first recorded change · 0 edges*, “No relationships recorded yet at this point.”), then step with **ArrowRight** / **ArrowLeft** (or drag). Expected: the live status text (`… · N edges`) and the edge list change as the slider passes each recorded transition; character node positions stay put while edges appear. Click a visible edge button (for example the chapter-1 ally edge entry for Mina) to open its chapter source, then return the slider to the end (**End**).
4. Caption: **“Thread first, relationship second: scrub time without the cast jumping around.”**

Narration: “Selecting a thread from an answer is the same motion as selecting it here — the storyline, the legend and the passage drawer share one selection, and changing scope clears it instead of showing you the old scope’s names.”

### 5:00–5:45 — Beat 5 (optional): cross-volume Scarlet `RACHE`

Use only if the cut has room; the reliable recording path is the terminal, because the bundled *Scarlet* opens **without analysis** ([web README](../web/README.md)).

Terminal path (deterministic, ~seconds):

```sh
go run ./scripts/benchmark 2>/dev/null | grep -A6 scarlet-cross-volume
# planted cross-volume-part1-rache-scrawled-on-wall   chapter 3 volume 1 original bytes [52862,52917)
# planted cross-volume-part2-hope-remembered-a-german-with-rache  chapter 13 volume 2 original bytes [227400,227477)
go test ./tests/e2e/ -run '^TestScarletCrossVolumeEvidence$' -count=1
```

Say: “One link needed both volumes: Holmes finds ‘RACHE’ scrawled on the wall in Part I, and Jefferson Hope’s Part II account remembers a German found in New York with RACHE written above him. Those byte ranges are in [evaluation](evaluation.md); at a Part I limit the Part II quote is rejected as out of scope. No model found this — it is an evidence-resolution result over the checked-in text.”

In-app improvisation (not the recorded path): import [A Study in Scarlet](../testdata/stories/a-study-in-scarlet.txt) whole via **Open book**, use **Find phrase**, and search the exact phrases from [evaluation](evaluation.md) — “scrawled in blood-red letters a single word— RACHE.” and “I remembered a German being found in New York with RACHE written up above him” — following each chapter link. If either exact-phrase search is slow on camera, cut back to the terminal lines above.

### 5:45–6:00 — Close on the numbers, labelled honestly

On screen: the benchmark totals line from [evaluation](evaluation.md), with the caption card still up.

Narration: “In the recorded fixture benchmark: 11 provider calls, 17160 nanos at fixture rates — computed-fixture cost, not a live bill — 80 exact, 2 ambiguous and 5 rejected evidence classifications across scenarios, and 9 planted people missed by the 20-character overview cap. Live Savant quality and cost on these texts are unverified; the method and the fixture numbers are in the evaluation document. Savant’s role here is the whole-permitted-prefix read on every call: the boundary, the evidence check and the caches are what make that breadth safe to expose to a reader mid-book.”

## Recording checklist (owner/T7.4 capture — not yet done)

- [ ] Machine built from a clean checkout per [operations](operations.md); `curl /healthz` shows `"provider":"fixture"`; no key in the environment and no `.env` committed.
- [ ] 1080p capture, browser zoom 100%, clean profile/cookie jar (a fresh jar per rehearsal; clearing cookies loses private-upload access — that is expected, not a bug to hide).
- [ ] Caption cards burned/spoken for: fixture disclaimer, *Through chapter 2*, *deliberate reveal*, *whole work*, and the closing fixture-numbers label.
- [ ] Rehearse Beat 1 with the exact programmed questions only (`Where is Teo?`, `Who is Wren really?`); improvised questions return insufficient evidence in fixture mode.
- [ ] Confirm the through-chapter-2 recap and refusal contain no “Lúcia Vale” before recording (search the recorded frames); confirm the whole-work copy is a *new* opening — never widen the restricted copy on camera as if the selector could do it.
- [ ] Confirm the bundled-atlas beat is introduced as the hand-authored fixture; do not claim the imported copy’s storyline exists.
- [ ] No demo URL, X post or entry-form submission is created by recording. Publication stays in [submission](submission.md) under owner control; capture itself is tracked as [T7.4](tasks.md).

## Fallbacks during the take

- **Provider slow (live experiment only):** stop, keep the question ID, and reconnect via the existing snapshot/events (GET only). Never re-POST to “speed it up” — that is a second charge risk ([question stream checks](../tests/stream/README.md)).
- **Citation stuck on “Checking quote…” / “Quote unverified”:** wait for completion; an unverified quote must never be clicked through as a source jump. Rehearse with fixture mode, where the programmed quotes resolve exact.
- **Atlas empty for an imported book:** expected in the current wiring (no HTTP analysis provisioning). Switch the work selector to the bundled *Bell Book* for Beat 4 and say why.
- **Wrong scope on screen:** reopen the book at the intended limit (through `2`, or blank for whole work). Scope changes remount the question/recap panels keyed by scope revision so previous-scope answers cannot render ([App.svelte](../web/src/App.svelte)).
