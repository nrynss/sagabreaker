# Sagabreaker reader

Use Node 24 or newer. From this directory, run `npm ci`, then `npm run dev`. The reader works without Go, credentials or live inference. Vite checks each source against the repository corpus manifest before bundling it. Restart Vite after updating fixtures.

The Bell Book opens with a complete, hand-authored atlas. Each curve follows one thread through four chapters. Select a thread for a chapter note. Its height is for layout only. Try `?state=loading`, `?state=partial`, `?state=empty` and `?state=failed` to exercise fixed analysis states. A Study in Scarlet always opens without analysis.

The question panel searches the **whole work**, including later chapters. Suggested questions use curated source excerpts. Other queries return a literal paragraph ranked by matching words, preferring nearby chapters. This fixture has no spoiler limit.

With focus outside controls, press `[` or `]` to navigate, `r` to read, or `/` to ask. Escape closes a dialog. Mobile tabs accept Left, Right, Home and End.

Run `npm test` for component and fixture tests, then `npm run build` for the type check and production bundle.

## Open your own text

Start `go run ./cmd/sagabreaker` in the repository root, then run `npm run dev` in this directory. Vite forwards `/works` to `http://127.0.0.1:8080` by default. Set `SAGABREAKER_PROXY` to use another local service. The standalone fixtures still work with the service stopped.

Choose **Open book** to paste or upload UTF-8 plain text up to 5 MiB. A chapter limit is optional. Use **Book ID** to open an indexed public work or reopen your own upload with the same browser cookie. Copy the ID from the reader before switching books. Clearing cookies loses access to private uploads. The service stores the original privately. It never sends the text to a model during import or passage search.

For imported books, search for an exact phrase, then select its chapter link. The server supplies the original highlighted text. Repeated phrases need more context. The client discards old requests when switching books.
