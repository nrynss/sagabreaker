# Offline corpus

Run `go test ./corpus -count=1` from the repository root. No download, provider or API key is required. Use `corpus.Load(os.DirFS("."))` from that root to obtain model input by ID. Keep the [manifest](../corpus/manifest.json) and the answer key out of prompts.

The checked-in manifest is the list of approved editions. Review provenance, rights, permitted use, chapter boundaries and hashes before setting `verified` to true. Leave unreviewed text outside the repository. Package only entries returned by Load. It skips unverified entries and returns no books on a checksum failure. A new hash requires an edition review, even if the URL stayed the same.

All coordinates refer to the UTF-8 bytes of the local LF text. Chapter and part starts include the heading. Chapter ordinals begin at 1 and continue across parts. The manifest records the heading positions independently so that a part preamble can precede its first chapter.

## The Bell Book

[Original story](../testdata/stories/the-bell-book.txt) · [Evidence annotations](../testdata/stories/the-bell-book.json)

The four chapters test an alias, two identical warnings, a character mentioned while away, a flashback, a discrepancy in the passenger count and a final identity reveal. Each annotation gives an exact quote, its half-open byte interval [start, end), its chapter and the earliest chapter that supports the expectation. The warning first occurs in chapter 1 and becomes ambiguous in chapter 3. Keep the answer key separate even when testing a whole-work question.

## A Study in Scarlet

[Local text](../testdata/stories/a-study-in-scarlet.txt) · [Source edition #244](https://www.gutenberg.org/ebooks/244) · [Source licence](https://www.gutenberg.org/policy/license.html) · [Reuse guidance](https://www.gutenberg.org/policy/permission.html)

Arthur Conan Doyle’s novel is listed as public domain in the United States. Check local rights elsewhere. The manifest retains the source credit, edition date, licence reference and original download checksum. The distributed story contains the two parts and fourteen chapters, with the contents list and publisher notices excluded.

To reproduce the local text, verify the raw download against `source_sha256` before decoding it as UTF-8. Convert CRLF to LF, begin at the first unindented line equal to `PART I.`, and stop before the line beginning with `*** END OF THE PROJECT`. Trim trailing whitespace and append one LF. Compare the resulting bytes with `sha256`. Never refresh the pinned fixture automatically.

## Public library editions (T9.3)

Five further Project Gutenberg editions (all listed as public domain in the United States; check local rights elsewhere) ship as the server-side public library shelf: [Alice's Adventures in Wonderland](../testdata/stories/alice.txt) (#11, 12 chapters), [The Adventures of Sherlock Holmes](../testdata/stories/sherlock-adventures.txt) (#1661, 12 stories), [Frankenstein](../testdata/stories/frankenstein.txt) (#84, 24 chapters), [Dracula](../testdata/stories/dracula.txt) (#345, 27 chapters) and [The Count of Monte Cristo](../testdata/stories/monte-cristo.txt) (#1184, 117 chapters in five volumes). The manifest retains each source credit, edition date, licence reference and original download checksum (`source_sha256` of the raw `pg{id}.txt` bytes).

The local texts use the same derivation as Scarlet's: verify the raw download against `source_sha256`, decode as UTF-8, convert CRLF to LF, begin at the first narrative chapter heading (for Monte Cristo, the body `VOLUME ONE` heading that precedes its first chapter; contents lists and Project Gutenberg front/back matter are excluded), stop before the line beginning with `*** END OF THE PROJECT`, trim trailing whitespace and append one LF. Two book-specific notes, both reflected in the recorded `sha256`:

- *Frankenstein* begins at `Chapter 1`: the Walton letters preceding it are front matter for the chapter segmentation the reader uses, so they are not part of the local text. Its provenance credit includes Al Haines's HTML version, per the PG header.
- *Dracula* ends at the `THE END` line closing chapter 27 (the Grosset & Dunlap catalogue ads that follow it in the PG text are cut), and *The Count of Monte Cristo* ends at its final chapter line (the `FOOTNOTES:` endnotes that follow are cut). Monte Cristo's author credit follows the PG header (Alexandre Dumas and Auguste Maquet).
- *The Adventures of Sherlock Holmes* story headings are normalised from `I. A SCANDAL IN BOHEMIA` to `CHAPTER I. A SCANDAL IN BOHEMIA` (twelve headings, words unchanged) so the ingest heading grammar segments the twelve stories as chapters; the per-story `I.` subheading lines are left as in the source.

Chapter starts in the manifest are the byte offsets `ingest.Parse` reports for the stripped text (asserted by `TestOfflineEditions`), and Monte Cristo's `part_starts` are its five volume starts. Never refresh a pinned edition automatically; a changed download is a new edition review.

## The King James Bible (T9.13)

The Project Gutenberg Bible (#10, `holy-bible`) has no `Chapter N` headings. Its 66 books are found by a narrow rule in `internal/ingest/books.go`, not by loosening the general heading grammar: the text opens with an unlabelled list of at least 20 book titles, and each title is then repeated on a line of its own, in order, ahead of that book's verses (`1:1 ...`), optionally with an `Otherwise Called:` or `or` subtitle. The testament titles also appear in the list but run straight into the next book's title, so they are not chapters. The body starts at Genesis and the contents list is not segmented. The result is 66 chapters in one volume, titled by the book heading. Because `chapter_starts` records only CHAPTER-word offsets, the manifest still lists none for the Bible. `internal/ingest/testdata/chapters_pinned.json` pins the segmentation of every other edition.

## Staves, acts, scenes and bare numerals (T9.19)

Five editions number their sections without the word "chapter": *A Christmas Carol* (`STAVE I:  MARLEY'S GHOST`), *Hamlet* (`ACT I` with `SCENE I. ...` inside), *Meditations* (`THE FIRST BOOK`), *The Great Gatsby* and *The Time Machine* (a bare `I`/`I.` on a line of its own). They are recognised by `sectionHeadings` in `internal/ingest/headings.go`, which is consulted only when the general grammar finds no heading at all, so every edition that already splits is untouched.

- Each heading is a line of its own between blank lines. That keeps a line of running text that merely starts with "Act" or a number out, and it rejects an ordinary contents list, whose entries sit on consecutive lines. A bare numeral may instead be followed by one short title line and a blank (*The Time Machine* writes ` I.` then `Introduction`).
- A bare numeral must be uppercase Roman or Arabic, and the whole set must be one `1..N` sequence in order (at least two). A lone number, a year such as `1867.`, a sequence starting at `II` or one with a gap is not a heading. Lowercase `i.` is deliberately excluded: it is far more often a list item.
- A stave, scene, `THE <ordinal> BOOK` or bare numeral opens a chapter; an act opens a volume, so *Hamlet* is 5 acts and 20 scenes.
- If a contents list with blank lines between entries repeats the headings exactly, the first copy is dropped, before the bare-numeral sequence check.
- If the recognised headings do not run in order (a contents list that only partly matches), the chapters are still listed but marked uncertain, so a limit cannot fold an unparsed tail into the last chapter.

The resulting counts are *A Christmas Carol* 5, *Hamlet* 20 chapters in 5 volumes, *Meditations* 12, *The Great Gatsby* 9 and *The Time Machine* 16. None has a `Chapter` line, so their manifest `chapter_starts` stay empty, exactly as the Bible's do; only the precompute estimate falls back to one range for them (it reads the manifest), while the shelf reads the stored chapter count from the database. Their chapters are certain, so a spoiler limit can step through them. The five were refreshed in `chapters_pinned.json`, which now covers all nineteen manifest editions including the Bible and the Mahabharata; the other fourteen entries are byte-for-byte their previous segmentation.

Token figures shown for editions are estimates (3.0 bytes per token for Latin-script text, 1 byte per token for other scripts and ASCII digits), not counts. The library shelf only knows byte sizes and assumes Latin text with no digits: the Bible, 4,336,576 bytes, is shown as about 1.45M tokens (36% of the window) and *The Count of Monte Cristo* as about 0.90M (23%). Once a book is opened the server returns `estimated_tokens` from the text itself, which counts the Bible's verse numbers densely: about 1.51M (38%), and Monte Cristo about 0.90M. The Bible's real count is an extrapolation from the measured books (about 1.0M to 1.2M) and has not been measured.

## Contents lists that repeat the body (T9.31, #148)

Three editions kept their table of contents because it followed a title page, dedication or preface, so the `CONTENTS` label rules never saw it: *Huckleberry Finn* (41 extra chapters), *Faraday as a Discoverer* (16 extra) and *Treasure Island* (the six part headings twice). `dropContentsRun` in `internal/ingest/headings.go` now drops a leading heading run when all of the following hold, so ordinary books are untouched:

- the gaps between the headings are contents-like: at most 40 non-blank lines, and at most 3 of those are neither a numbered entry (`I.  THE OLD SEA-DOG`) nor a dotted leader ending in a page number (`. . . .  11`); each such line is at most 100 characters;
- at least 4 headings are in the run;
- the same heading labels repeat later in order, and the dropped prefix is exactly as long as that repeat, so the body copy is kept whole. The longest matching run is dropped, and the drop repeats if the list is printed twice.

A gap with real prose breaks the run after a few lines. The rule only drops a prefix, never a partial list.

*Treasure Island* also writes its chapters as a bare `I`, `II`, … line over a title line inside each `PART`. `numeralChapters` merges those in when the document has part headings but no chapter headings. The source misprints `XXVII` for `XVII`, so one break in the 1..N order is accepted. *Huckleberry Finn*'s closing `CHAPTER THE LAST` is now a heading too.

The counts are *Huckleberry Finn* 43, *Faraday as a Discoverer* 16 (its contents lists a Preface and Chapters 1 to 16) and *Treasure Island* 34 chapters in 6 parts. The body ranges are unchanged: Faraday's authorial Preface stays readable in volume 1's preamble before chapter 1, and the reader attaches a volume preamble to the chapter that follows it. A proven contents prefix no longer marks the chapters uncertain, so a spoiler limit can step through them. The manifest's `part_starts` for *Treasure Island* now records the six body part starts; the local text repeats them in the contents list.

## The Mahabharata (T9.16)

[Local text](../testdata/stories/mahabharata.txt), joined from the four Project Gutenberg volumes #15474 to #15477 of Kisari Mohan Ganguli's prose translation (1883 to 1896), listed as public domain in the United States; check local rights elsewhere. The manifest records each volume's address and checksum. At 14,110,471 bytes it is the longest edition here, and Savant counted 3,627,709 tokens for a request holding all of it.

The text keeps all 18 books (parvas) and all 2,108 sections. From each raw file the title pages and the `FOOTNOTES` blocks after a book's last section are cut (851,103 bytes in all); the note marks in the text stay. `BOOK n` and the name of the book become one line, and `SECTION IV`, or a bare `4` in books 8 to 11 and 16 to 18, becomes `CHAPTER IV. Adi Parva` with the number as printed. No other words change. The source misnumbers or skips a few sections (Adi 176 to 178, Sabha 67, Drona 54, 55 and 189, Santi 35 and 364), so the reader's own running chapter number is the reliable one.
