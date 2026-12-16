# Future work

What we know is missing or weak as of 15 December 2026, roughly in
order of how much a reader would notice. Each item says what is wrong now
and the shape of a fix. None of it is scheduled.

## Readers and uploaders

### Let uploaders say where chapters are

Five public books came in as one chapter each: A Christmas Carol, Hamlet,
Meditations, The Great Gatsby and The Time Machine. The ingester found no
headings it recognised, so the whole book is one chunk. The storyline then
draws every scene at "Ch 1", the reading limit has nothing to step through,
and a spoiler limit is all or nothing. A Christmas Carol now sits last on
the shelf for that reason.

- On upload, show the chapters the ingester found, with their first lines,
  before the book is saved.
- Let the uploader pick a heading pattern (Stave, Act, Scene, Book, a
  numbered line, a line in capitals), or mark split points by hand in a
  preview, and see the result before confirming.
- Let them merge chapters that were split wrongly, such as a table of
  contents read as chapters.
- Re-split the five public books this way. A new split is a new edition, so
  its atlas has to be built again: plan the Savant calls for that.

### Restore a clean order for single-chunk books

Until the books above are re-split, consider moving all one-chapter books
below the rest of the shelf, not only A Christmas Carol.

### Storyline readability

The lane names no longer overlap, and the chapter axis labels each chapter
once. Still weak:

- In a scene with many characters, lanes dive far down the chart and back,
  which reads as noise. Cap the drop, or bundle minor characters.
- Names sit in a left column, away from where their lanes begin. Labelling
  each lane where it enters, or highlighting a lane when its name is
  hovered, would tie them together.

### Relationship diagram

The Mermaid preview now draws at its natural size and scrolls. It is still
very wide: characters with no relationship are drawn in one long row (Alice
has 20 nodes but 4 edges, giving a 3,240 px diagram). Leave unconnected
characters out of the drawing or list them beneath it, and add zoom in,
zoom out and fit, as the storyline has.

### The 3D constellation

The three.js view is the weakest part of the atlas. Its spheres are all
the same grey with no names (names appear only in the 2D fallback and the
list beneath), nodes sit at seeded random points on a disc with depth by
first chapter, so connected characters are not placed near each other, and
the camera only follows a scripted flythrough: no drag, zoom or picking.
With 0 to 6 relationships per book it is mostly unconnected dots among 320
decorative stars. Either rebuild it (labels, a force layout over the
relationship graph, orbit controls, picking that selects the character in
the storyline) or remove it and put the effort into the 2D relationship
diagram.

### Sparse relationships

Books have between 0 and 6 relationship changes. Either the scenes prompt
under-asks, or the grounding rule (both names must appear in the quote or
its scene) is too strict. Measure which before changing either.

## The atlas

### The Mahabharata's later stages

Built in T9.18: scenes, beats and continuity now read a long book in 2 parts
(chapters 1–1223 and 1224–2108 for the Mahabharata), one at a time behind the
input gate, and combine the checked results. Six calls are planned, about
10.9M input tokens. What remains is the live run: open the deployed book as
two fresh readers and record output tokens, time and the unchanged charge
count.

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
hand. The server should retry a failed whole-book stage itself, a few times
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

`/savant` shows a snapshot written into the page on 15 December. Generate
it from the database with a script at release time, or serve the same
numbers from a cached endpoint.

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
