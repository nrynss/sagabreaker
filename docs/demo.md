# Demo film

`web/public/demo-mahabharata.mp4` plays on the landing page. It was recorded on
2026-12-14 against <https://sagabreaker.nryn.dev> in fresh browser profiles, with
no passcode and no sign-in. It replaces a silent film about the King James Bible;
that one and its notes are in git history.

1920×1080 H.264 and AAC, 120 s. SHA-256
`46dcfc61466729e458e75ec93f06dd53fa93475ba68f5d4cf2a2c5adde88c6ab`.
Captions are part of the picture. The sound is a song made for the film with
ElevenLabs (`music_v2_5`); nobody speaks.

| Time | On screen |
|---|---|
| 0:00 | Slides: 2,108 chapters, 18 books, all of it sent in one call |
| 0:16 | Landing page, the shelf, opening the Mahabharata, the chapter list |
| 0:32 | "How did Bhishma receive the boon of choosing the time of his own death, and when did he finally give up his life?" Answered in 126 s with three verified quotes (chapters 100, 1,019 and 1,476); two are opened in the book |
| 1:00 | The story atlas: 10 characters and 28 events, one opened at its passage in chapter 2,100 |
| 1:12 | *A Study in Scarlet*, stopped at chapter 3: "Who murdered Enoch Drebber?" finds no evidence, because only chapters 1 to 3 are sent |
| 1:28 | The architecture page |
| 1:36 | Slide of three facts, then the address |

## What was edited

Each scene is its own recording. The two waits for Savant (126 s and 14 s) are cut
and the real time is written on screen. Short page loads are cut without a note. A
mouse pointer was added, since a headless browser draws none. Every answer on screen
is Savant's own.

The opening, atlas and architecture scenes were filmed on t927, the two questions on
t926. The landing page in the film still shows the earlier film.

A limit controls what Savant is sent, not what it may already know about a
famous book. Don't describe the mystery scene as a guarantee.

## Record it again

The script, recorder, edit list and song for this film are kept outside this
repository, in the owner's `demo-shoot/sagabreaker` folder. `scripts/demo/record.mjs`
records the earlier King James Bible film, not this one.

Use a new file name for a new film: the site's edge cache keeps `demo-*.mp4` for four
hours.
