# Future work

What we know is missing or weak as of 15 December 2026, roughly in
order of how much a reader would notice. Each item says what is wrong now
and the shape of a fix. None of it is scheduled.

## Readers and uploaders

### Let uploaders say where chapters are

The ingester now recognises the stave, act, scene, book and bare-numeral
headings of the five public books that used to arrive as one chapter
(T9.19). A private upload with an unusual heading style can still arrive as
one long chapter: the storyline then draws every scene at "Ch 1", and a
spoiler limit is all or nothing.

- On upload, show the chapters the ingester found, with their first lines,
  before the book is saved.
- Let the uploader pick a heading pattern (Stave, Act, Scene, Book, a
  numbered line, a line in capitals), or mark split points by hand in a
  preview, and see the result before confirming.
- Let them merge chapters that were split wrongly, such as a table of
  contents read as chapters.

### Storyline readability

The lane names no longer overlap, and the chapter axis labels each chapter
once. Still weak:

- In a scene with many characters, lanes dive far down the chart and back,
  which reads as noise. Cap the drop, or bundle minor characters.
- Gutter names now sit level with their own lines (T9.25). Labelling each
  lane where it enters, or highlighting a lane when its name is hovered,
  would still tie them together.

### Relationship diagram

The Mermaid preview now draws at its natural size and scrolls. It is still
very wide: characters with no relationship are drawn in one long row (Alice
has 20 nodes but 4 edges, giving a 3,240 px diagram). Leave unconnected
characters out of the drawing or list them beneath it, and add zoom in,
zoom out and fit, as the storyline has.

### Illustrations under a reading limit

The 3D constellation is gone: T9.20 (#137) replaced it with Savant-drawn
SVG scenes, one per chapter (or part of a very long book), and portraits
of the main characters. Two gaps remain:

- The drawings are whole-book only, so the layer is hidden entirely under
  any reading limit: a scene drawn from the whole book may show what the
  reader has not reached. Cut each drawing to what its scene has revealed,
  so a limited reader sees a chapter's scene once they reach it and a
  portrait once its character appears.
- The drawings are richer now (layered background, gradients, one palette
  across the book, T9.24), but no live run has checked them yet. Verify
  the richness live, together with the limit-safe version.

### Sparse relationships

Books have between 0 and 6 relationship changes. Either the scenes prompt
under-asks, or the grounding rule (both names must appear in the quote or
its scene) is too strict. Measure which before changing either.

## The atlas

### The Mahabharata's later stages

Built in T9.18: scenes, beats and continuity now read a long book in 2 parts
(chapters 1–1223 and 1224–2108 for the Mahabharata), one at a time behind the
input gate, and combine the checked results. Done live on 17–18 December: 9
calls and 16.0M input tokens (six planned; the second beats half failed twice
and committed on a varied retry, #151), and later fresh readers replayed the
atlas with no new call ([evaluation](evaluation.md#the-mahabharatas-later-stages-in-parts-t918)).

### Spoiler-safe merging of parts

Built in T9.18: a merge now requires every pair in the group to share a
recorded personal name (or an already-resolved cast ID), even when the whole
book is open, so a chain of names cannot join its ends and a shared title
alone ("Captain", "the King") never merges two people. What remains is the
live check on the Mahabharata's combined cast.

### Scene coverage

A local Dracula run produced scenes for 11 of 27 chapters. The prompt asks
for at least one scene per chapter, but nothing checks it. Measure coverage
on every book, and retry or flag a book that falls below a threshold.

### Retry failed stages on the server

A failed or uncertain stage is retried only when a new reader opens the
book; on 15 December we filled all 18 books by reopening them in rounds by
hand. Since #151 a failed part of a long book is retried with a variation
inside the chain, but a failed whole-book stage still waits for a reader. The server should retry a failed whole-book stage itself, a few times
with a pause between, and stop after a cap so a book that always fails does
not keep calling Savant.

### Leftovers from the CodeRabbit review of #127

- The continuity panel says the check "hasn't run" when its outcome is
  unknown. Show an uncertain outcome as its own state.
- A stalled error response from Savant is logged as a plain failure. Keep
  the idle-timeout diagnosis for error responses too.
- A failed full-range parent expansion can stop whole-book beats from
  starting. Match only the whole-book request's own rows.
- The live stage label can move on to continuity while whole-book beats are
  still pending.

## Savant

### Report what Savant gets wrong

Answers our checks refused on 15 December: every quote a single comma or
`:{`, quotes wrapped in `{"text": ...}` or prefixed with `text:`, empty
scene lists after about 20,000 reasoning tokens, more items than the cap,
and an event with an empty beat key. Several whole-book overviews also ran
out of time after streaming 1.7 to 4.3 MB. These are worth sending to SubQ
with request IDs; the session transcript and the production `raw_replies`
table hold the evidence.

### Better short names in the cast

Sherlock Holmes is listed as "Sherlock Holmes" with no "Holmes" alias, so
scenes that only say "Holmes" cannot name him. Adding unique surnames as
aliases did not fix the empty scene lists in local trials, so it was
dropped. Asking the overview for the names a book actually uses is the
better fix.

### Keep the Savant page current

`/savant` shows a snapshot written into the page by hand (last on 18
December). Generate it from the database with a script at release time, or
serve the same numbers from a cached endpoint.

## Operations

### Back up without stopping the server

The daily backup at 03:15 UTC stops the container. On 15 December that
cancelled all 18 running stages. Use SQLite's online backup instead, so
the reader stays up and running stages are not cut off.

### Unverified

- A slow 50 MB upload through Traefik has not been tested end to end.

### Formatting

The web code has no formatter config, so running Prettier applies its
defaults (double quotes, semicolons) and rewrites whole files. Add a
config that matches the existing style, or stop running Prettier.
