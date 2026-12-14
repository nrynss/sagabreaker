# Demo film

`web/public/demo.mp4` plays on the landing page. It was recorded on 2026-12-14
against <https://sagabreaker.nryn.dev> in a fresh browser profile, with no
passcode and no sign-in. It replaces the 2026-12-13 take, which showed the old
design; that script and its takes are in this file's git history.

1920×1080 H.264, 117.7 s, no sound, captions in the picture. SHA-256
`ac379bf912d3db97956ae0808fffbc838991788f6fa9651fffe2dfbf323f7d3a`.

| Time | On screen |
|---|---|
| 0:00 | Landing page and the shelf of 18 public books |
| 0:08 | The King James Bible, whole book: "What did the stone do to the image in Nebuchadnezzar’s dream?" Answered in 34 s with two verified quotes; clicking one opens the verse in Daniel |
| 0:38 | *A Study in Scarlet*, stopped at chapter 3: "Who murdered Enoch Drebber?" finds no evidence, because only chapters 1 to 3 are sent |
| 1:03 | The same question with the whole book names Jefferson Hope and opens the line in chapter 7 |
| 1:24 | *The Count of Monte Cristo*: 49 key moments in the story atlas, one opened at its passage |
| 1:53 | Landing page and address |

## What was edited

One browser session, filmed in order. Two waits for Savant are sped up, and the
caption gives the real time. A mouse pointer was added, since a headless browser
draws none. The landing page shows the new still, which ships with this film.
Every answer on screen is Savant's own from that session.

A limit controls what Savant is sent, not what it may already know about a
famous book. Don't describe the mystery scene as a guarantee.

## Record it again

Each run asks three real questions and opens one limited atlas, so it costs a few
Savant calls. Needs Chrome, ffmpeg and `npm ci` in `web/`.

```sh
node scripts/demo/record.mjs --still web/public/posters/demo-poster.png
```

The result is in `scripts/demo/out/`. The run stops if an answer isn't the
expected one. Watch it before copying `demo.mp4` and `demo-poster.png` into
`web/public/`.
