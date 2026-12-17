# Sagabreaker reader

Use Node 24 or newer. From this directory, run `npm ci`, then `npm run dev`. The reader works without Go, credentials or live inference. Vite checks each source against the repository corpus manifest before bundling it. Restart Vite after updating fixtures.

The Bell Book opens with a complete, hand-authored atlas. Each curve follows one thread through four chapters. Select a thread for a chapter note. Its height is for layout only. Try `?state=loading`, `?state=partial`, `?state=empty` and `?state=failed` to exercise fixed analysis states. A Study in Scarlet always opens without analysis.

The question panel searches the **whole work**, including later chapters. Suggested questions use curated source excerpts. Other queries return a literal paragraph ranked by matching words, preferring nearby chapters. This fixture has no spoiler limit.

With focus outside controls, press `[` or `]` to navigate, `r` to read, or `/` to ask. Escape closes a dialog. Mobile tabs accept Left, Right, Home and End.

Run `npm test` for component and fixture tests, then `npm run build` for the type check and production bundle.

Run `npm run audit:layout` for the real-browser storyline layout audit. It starts a throwaway Vite harness, renders a dense storyline in Chromium at 1440, 641, 640 and 390 px (band collapsed and expanded), and fails if any SVG text overlaps or leaves the chart, or if the page or minor band overflows horizontally. It prints a JSON report; pass `--json out.json` to save it.

## Open your own text

Start `go run ./cmd/sagabreaker` in the repository root, then run `npm run dev` in this directory. Vite forwards `/works` and `/questions` to `http://127.0.0.1:8080` by default. Set `SAGABREAKER_PROXY` to use another local service. The standalone fixtures still work with the service stopped.

Choose **Open book** to paste or upload UTF-8 plain text up to 5 MiB. A chapter limit is optional. Use **Book ID** to open an indexed public work or reopen your own upload with the same browser cookie. Copy the ID from the reader before switching books. Clearing cookies loses access to private uploads. The service stores the original privately. It never sends the text to a model during import or passage search.

For imported books, choose **Find phrase**, search for an exact phrase, then select its chapter link. The server supplies the original highlighted text. A repeated phrase lists every match in book order (the list is capped at 50, while the total keeps counting), and occurrences beyond the reading limit are counted without being shown. The client discards old requests when switching books.


## Ask an imported book

Start the server with `SAGABREAKER_FIXTURE=true go run ./cmd/sagabreaker` to try the question stream offline. Import `testdata/stories/the-bell-book.txt` through chapter 2. Choose **Ask** and enter “Where is Teo?” Activate the verified quote to open its original passage. Try “Who is Wren really?” with this limit and again after reopening the book through chapter 4. The fixture knows only a few example questions.

**Reconnect** reads an existing answer. **Retry** after an uncertain submission repeats the original request key. **Stop** requests cancellation. **Retry as new question** submits a fresh request and can incur another charge if a live provider is enabled. Switching books detaches the view without canceling work. Live questions require [server configuration](../tests/stream/README.md) and send the permitted text, scoped conversation and question to the provider.
