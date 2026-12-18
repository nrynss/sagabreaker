# Sagabreaker: the Contextmaxxing report

What Sagabreaker is, what is live, how hard it pushed SubQ Savant's 4M-token window, and how much of it Savant built. Every number here was read from a real source on **18 December 2026 at 16:11 UTC**: the production database (read-only) for the live site, and opencode's local session store for the coding work. Nothing is estimated unless it says so.

Live: **https://sagabreaker.nryn.dev** · Savant in numbers: **https://sagabreaker.nryn.dev/savant** · Architecture: **https://sagabreaker.nryn.dev/architecture**

## At a glance

| | |
|---|---:|
| Input tokens Savant read for the live site | **151,379,442** |
| Input tokens Savant read while building Sagabreaker in opencode | **1,192,016,240** |
| **Total input tokens through Savant** | **≈ 1.34 billion** |
| Savant calls from the live site | 417 |
| Largest single call | **3,630,042 tokens: 90.75% of the 4M window** |
| Calls over 3M tokens | 19 |
| Calls over 1M tokens | 47 |
| Public books, each read whole | 19, from 41k to 3.6M tokens |
| Passages Savant quoted that we found word for word in the book | 4,212 |
| Drawings Savant made, as SVG | 586 (386 chapter scenes, 200 portraits) |
| Opencode sessions Savant ran on this repository | 39: 16 writing features, 19 reviewing them |
| Cost | 0 (SubQ's free trial rate card) |

## What Sagabreaker does

A reader's atlas for long stories. You open a book, say how far you have read, and from then on everything Savant tells you stays inside that limit.

- **Ask the whole book.** Each question sends Savant every word you are allowed to see, up to the whole Mahabharata, in one call. The answer comes back with quotes. We look every quote up in the book, and only the ones found word for word become links that open the passage.
- **An atlas of the story.** Savant reads the whole book once per stage: the cast and main beats, then a drawing for every chapter and portraits of the main characters, the scenes and who was in them, detailed beats, and possible continuity slips. Every item carries a quote we check. Results are stored, so the next reader sees them at no cost.
- **Spoiler limits that hold.** Under *Through chapter N*, Savant is sent only chapters 1 to N, and the atlas, drawings, recap and suggestions are held to the same limit. Drawings are hidden entirely under a limit, because a drawing made from the whole book may show what you have not reached.
- **Books bigger than one call.** A text longer than one call is read in parts at volume boundaries, each part's quotes are checked against its own text, and the parts are combined. Two people are merged only if they share a real name, never a title such as "the King".
- **Find phrase** counts every match for a word or name and lists the first 50 with their chapters, searched locally with no Savant call.

## How hard we pushed the window

Savant's context window is 4,000,000 tokens. The Mahabharata (Kisari Mohan Ganguli's translation, 14.1 MB) is 3,627,709 tokens, so a question about it fills 91% of the window.

| Input size of a call | Calls | Input tokens |
|---|---:|---:|
| 3M or more | 19 | 68,948,716 |
| 1M–3M | 28 | 38,942,931 |
| 200k–1M | 43 | 21,012,555 |
| 50k–200k | 175 | 20,218,608 |
| under 50k | 112 | 2,256,632 |
| no usage reported | 40 | – |

**The largest calls.** 3,630,042 input tokens (a Mahabharata overview), 3,628,008 (each of three whole-Mahabharata questions on 14 December), 3,627,986 (a fourth question on 15 December). The other 40 calls ended without Savant reporting token counts, so their input is not counted anywhere in this report. Every one of the 19 calls over 3M is the whole Mahabharata in a single request.

### By book

Calls and input tokens for each book's atlas stages, largest first:

| Book | Atlas calls | Input tokens | Largest call |
|---|---:|---:|---:|
| The Mahabharata | 26 | 70,402,081 | 3,630,042 |
| The King James Version of the Bible | 14 | 16,944,977 | 1,212,775 |
| The Count of Monte Cristo | 26 | 16,769,955 | 701,465 |
| Pride and Prejudice | 36 | 5,446,348 | 183,429 |
| Adventures of Huckleberry Finn | 33 | 5,240,527 | 171,025 |
| Dracula | 18 | 3,575,386 | 224,788 |
| The Adventures of Sherlock Holmes | 15 | 1,939,662 | 151,603 |
| Treasure Island | 22 | 1,830,721 | 103,229 |
| Meditations | 13 | 1,219,251 | 103,258 |
| Faraday as a Discoverer | 21 | 1,109,888 | 57,838 |
| Frankenstein | 11 | 1,046,159 | 97,185 |
| Hamlet | 16 | 794,837 | 58,949 |
| The Great Gatsby | 10 | 736,874 | 75,474 |
| A Study in Scarlet | 26 | 555,327 | 64,457 |
| The Time Machine | 12 | 553,768 | 47,487 |
| A Christmas Carol | 15 | 512,144 | 47,095 |
| Alice's Adventures in Wonderland | 12 | 509,256 | 43,639 |
| The Song Celestial (Bhagavad Gita) | 11 | 347,611 | 40,192 |
| The Bell Book (our own test story) | 44 | 43,908 | 2,415 |

Questions add 36 calls and 21,800,762 input tokens across 8 books.

### By stage

| Stage | Calls | Input | Cached | Output | Reasoning |
|---|---:|---:|---:|---:|---:|
| Drawings (scenes and portraits) | 153 | 83,143,357 | 26,184,960 | 3,349,466 | 2,278,285 |
| Questions | 36 | 21,800,762 | 228,224 | 55,464 | 46,430 |
| Overview (cast, beats, threads) | 102 | 16,092,311 | 468,736 | 1,184,258 | 888,095 |
| Detailed beats, whole book | 42 | 5,512,921 | 617,088 | 637,451 | 451,846 |
| Detailed beats, in parts | 5 | 8,690,596 | 1,682,816 | 79,118 | 67,866 |
| Scenes, whole book | 33 | 4,578,087 | 783,488 | 682,675 | 556,407 |
| Scenes, in parts | 2 | 3,631,510 | 0 | 58,263 | 47,526 |
| Continuity, whole book | 26 | 3,993,558 | 512 | 694,993 | 672,359 |
| Continuity, in parts | 2 | 3,630,805 | 512 | 66,688 | 64,449 |
| Recap | 16 | 305,535 | 214,656 | 36,024 | 32,389 |
| **All** | **417** | **151,379,442** | **30,180,992** | **6,844,400** | **5,105,652** |

The drawings stage read the most: it sends the whole book with every batch of ten chapters, and that repeated prefix is also where most of the 30.2M cached tokens came from.

### By day

| Day | Calls | Input tokens | Cached | Output |
|---|---:|---:|---:|---:|
| 13 Dec | 57 | 1,271,544 | 172,160 | 342,360 |
| 14 Dec | 98 | 35,693,509 | 693,248 | 1,285,685 |
| 15 Dec | 43 | 8,850,299 | 1,345,408 | 710,734 |
| 17 Dec | 81 | 65,260,842 | 20,343,296 | 1,939,096 |
| 18 Dec | 138 | 40,303,248 | 7,626,880 | 2,566,525 |

17 and 18 December are the full rebuild: five books re-split into real chapters, drawings for all 19 books, and the Mahabharata's complete atlas.

## What Savant made for readers

Each row is one whole-book reading, as a new visitor sees it.

| Book | Chapters | Characters | Beats | Detail beats | Scenes | Relationship changes | Continuity findings | Scene drawings | Portraits |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| A Christmas Carol | 5 | 19 | 34 | 15 | 23 | 5 | 4 | 5 | 10 |
| A Study in Scarlet | 14 | 17 | 30 | 20 | 17 | 3 | 5 | 14 | 10 |
| Adventures of Huckleberry Finn | 43 | 18 | 42 | 28 | 42 | 7 | 7 | 43 | 10 |
| Alice's Adventures in Wonderland | 12 | 20 | 30 | 15 | 33 | 4 | 4 | 12 | 10 |
| Dracula | 27 | 13 | 25 | 14 | 27 | 1 | 4 | 27 | 10 |
| Faraday as a Discoverer | 16 | 20 | 48 | 32 | 21 | 0 | 8 | 16 | 10 |
| Frankenstein | 24 | 18 | 44 | 14 | 22 | 6 | 1 | 24 | 10 |
| Hamlet | 20 | 20 | 40 | 12 | 20 | 8 | 2 | 20 | 10 |
| Meditations | 12 | 20 | 28 | 15 | 6 | 0 | 3 | 12 | 10 |
| Pride and Prejudice | 61 | 12 | 26 | 5 | 34 | 1 | 4 | 61 | 10 |
| The Adventures of Sherlock Holmes | 12 | 18 | 49 | 17 | 38 | 1 | 4 | 12 | 10 |
| The Bell Book | 4 | 3 | 16 | 7 | 4 | 1 | 1 | 4 | 3 |
| The Count of Monte Cristo | 117 | 16 | 49 | 15 | 29 | 0 | 7 | 54 | 10 |
| The Great Gatsby | 9 | 19 | 35 | 23 | 48 | 6 | 8 | 9 | 10 |
| The King James Version of the Bible | 66 | 18 | 50 | 12 | 36 | 4 | 0 | 1 | 10 |
| The Mahabharata | 2,108 | 20 | 29 | 21 | 52 | 2 | 10 | 18 (one per parva) | 9 |
| The Song Celestial (Bhagavad Gita) | 18 | 20 | 36 | 13 | 16 | 2 | 6 | 4 | 10 |
| The Time Machine | 16 | 8 | 29 | 22 | 12 | 1 | 6 | 16 | 8 |
| Treasure Island | 34 | 18 | 32 | 0 | 34 | 5 | 2 | 34 | 10 |

Across the site, 1,375 stage results are stored and only 274 of them needed a Savant call; the other 80% were replayed from a saved answer. 406 readings have been opened by 308 readers. The drawings and quotes above are distinct ones: each reading gets its own copy of a shared result, so the raw tables hold 1,251 drawing rows and 34,870 evidence links. The 200 distinct portraits include 20 from earlier readings; the table above shows the 180 in each book's current reading.

## Built with Savant

Sagabreaker was built with coding agents. From 16 December, its features were written and reviewed by **SubQ Savant itself, running as the coding model in opencode** (`subq/subq-savant-1.4`). Opencode's session store records 39 Savant sessions on this repository:

| | Sessions | Input tokens (of which from cache) | Output | Reasoning |
|---|---:|---:|---:|---:|
| Savant (`subq-savant-1.4`) | 39 | 1,192,016,240 (1,159,973,350) | 1,283,141 | 1,741,356 |
| Other models | 81 | 1,456,333,339 (1,438,576,388) | 2,930,664 | 2,555,398 |

What Savant built, one session writing each change and a separate session reviewing it:

- **T9.18–T9.21 (16 December):** reading the Mahabharata's later stages in parts, drawing chapter scenes and portraits in SVG, splitting books by Stave, Act, Scene and numbered headings, and the calmer storyline. Then a review of the merged result and fixes for what it found.
- **#139–#147 (17 December):** running the drawings stage in production, richer drawings, storyline names, the Mahabharata cast's other names, stage-named errors, progress while Ask waits, the Find match list, and the Ask-first right-hand column. Then an end-to-end review of the merged code and fixes for what it found.
- **#148–#150 (18 December):** skipping tables of contents when splitting chapters, carrying on when one chapter cannot be drawn, and repairing quotes Savant had moved into the wrong field.
- **#151 (18 December):** retrying a failed part of a long book with a variation, and sharing the result with every later reader.
- **The production rebuild (17–18 December):** re-splitting five books, building drawings for every book and the Mahabharata's full atlas, each step backed up and checked.

The other 81 sessions used other models, and earlier releases were built with other agents. The figures come from opencode's own counters (`~/.local/share/opencode/opencode.db`, sessions whose working directory is this repository); a session's input counts every token it sent, including the repeated prefix served from cache.

## What we learned about Savant

- **It reads the whole Mahabharata in one call and answers from it.** Four whole-book questions at 3.6M tokens each were answered on the live site.
- **Its quotes can be checked.** 4,212 distinct passages are stored as evidence, and a quote is stored only if we found it in the book. A reading gets its own copy of each link, so the site holds 34,870 links to them across 406 readings.
- **It sometimes breaks its own output format, all at once.** On a 1.7M-token Mahabharata beats call, every quote came back as a bare comma (`resp_01a286145d137c2a9e653075d971e537`, 41 of 41); on the retry, every quote was moved into the neighbouring fields behind a colon (`resp_01a2863157f37886be0bab6512e96106`, 21 of 21). We have seen the same shapes on smaller books. Sagabreaker now repairs the second shape only when the repaired text is found in the book, and retries with a restated rule and fewer items. The third attempt committed (#151).
- **Prompt caching does not hit on large books.** Five King James Bible questions, the last two 221 s apart with identical 1,208,995-token input, all report 0 cached tokens (`resp_01a273d8c58b77c2ae679bcdf9034cf8`, `resp_01a273dc20927283845fe68e0cb619f4`). Small books do hit. Repeated drawings batches, which send the same book prefix seconds apart, did get 26.2M cached tokens. This is open with SubQ ([provider](provider.md#field-report-for-subq-open)).

## Coming soon: read it in another voice

Savant will retell a chapter or a whole book in a voice the reader chooses, with every line linked back to its passage. As a first taste, the landing page and [What comes next](https://sagabreaker.nryn.dev/future#voices) show eight famous lines from the shelf retold by Savant as a caveman, next to the originals from our editions. The lines are Savant's, unedited, from one call (`resp_01a289faf9b67781b9862e69c16f2a82`, 602 input tokens) that asked for three versions of each; we chose one. An earlier call (`resp_01a289f74f2c72a4af495ce0c43544fe`) used a looser prompt and is not shown.

> *It is a truth universally acknowledged, that a single man in possession of a good fortune, must be in want of a wife.* (Pride and Prejudice)
>
> **All tribe know true thing: man alone with pile shiny stones want mate.**

## What is not finished

- **Some drawings are incomplete.** The King James Bible has 1 of 66 scene drawings, the Song Celestial 4 of 18, and Monte Cristo 54 of 117; their remaining batches failed validation. Every book has its portraits.
- **Treasure Island has no detailed beats** after its re-split; its beats stage failed once and has not been retried.
- **Ask on a large book is slow**, often minutes, because Savant reads the whole text again each time and the prompt cache does not hit. The reader now shows elapsed time and an estimate while it waits.
- A verified quote proves the words are in the book. It does not prove Savant read them correctly.

## How to check these numbers

Production figures come from the `inference_charges` table, leaving out rows whose `ref` starts with `hold_` (those reserve the cost of a part before it is sent and are not calls), joined to `model_calls` and `analysis_jobs` for the stage, and to `analyses` and `works` for the book. Read the database read-only, as [operations](operations.md) describes. The per-book atlas counts are the whole-book reading with the most complete set of stages for each book.
