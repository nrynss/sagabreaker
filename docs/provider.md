# SubQ Savant provider

Sagabreaker uses [SubQ’s Responses API](https://docs.subq.ai/endpoints/responses-api/) at `https://api.subq.ai/v1/responses` with `subq-savant-1.4`. Each call carries the whole permitted prefix. The client never sends a conversation or previous response ID. The provider can still retain turns under its [data retention policy](https://docs.subq.ai/using-the-api/data-retention/).

## Offline verification

Run `go test -race -count=1 ./internal/savant`. The [synthetic HTTP records](../testdata/savant/) follow the published wire shapes. They contain no captured account data. Use `savant.NewFixture(os.DirFS("testdata/savant"))` from the repository root for a deterministic question and a one-field extraction. Other fixture transports tell the two apart with `savant.IsExtraction` and wrap their answer with `savant.StreamFixture`. None of them has a network fallback.

`transport_test.go` runs a local TLS server behind a proxy that closes connections after 500 ms without data, over HTTP/1.1 and HTTP/2. It covers a silent call, a stream that outlives the cutoff, broken streams and replay.

## Live availability and cache check

**This check can incur charges.** Only run it with an authorized administrator key and budget. Set `SUBQ_API_KEY` securely outside the repository. Run this command once from the repository root.

```sh
SAGABREAKER_LIVE_CHECK=two-paid-requests go test -count=1 -v -run '^TestLiveModelAndCache$' ./internal/savant
```

The check first calls [List models](https://docs.subq.ai/endpoints/models-api/) and stops unless the key has access. It then sends two identical synthetic extraction requests using one cache key. They are streamed with a strict schema, so this is also the cheapest check that the provider accepts that combination. They run with at most 1,024 output tokens each. It prints token counts and never logs a key, story or output. Compare the two cached input counts. A zero count is a valid observation because the provider does not promise a cache hit. Unset the opt-in environment variable before other tests.

## Prompt cache on large prefixes

SubQ's documentation says only that a shared prefix is "more likely" to be served from cache. It promises no hit and publishes no size limit, minimum time between requests, or routing condition. Our measurements:

- **Production question charges, 17 December (read-only ledger).** Across all 36 question calls: 21.8M input tokens, 228k cached (1%). Large books got no hits at all:

  | Book (input tokens) | Questions | With cached tokens |
  |---|---:|---:|
  | Mahabharata (3.6M) | 4 | 0 |
  | King James Bible (1.2M) | 5 | 0 |
  | Sherlock Holmes (222k) | 2 | 0 |
  | ~61k-token book | 7 | 3 (61,312 cached) |
  | ~15k-token book | 6 | 2 |

- **One live hit on a small prefix.** An identical 1,290-token overview input cached 1,152 input tokens on a later rerun the same day ([evaluation](evaluation.md#live-savant-runs-t86)).

**Unverified / open question.** We do not know whether the cache has a size limit, a minimum interval between requests, or a routing condition that large prefixes miss. Our own large-prefix measurement has not run yet (no live call was made for this record), so no cached count for a 1M-token prefix is recorded here. Fill the table below from a run, and record SubQ's reply when it arrives.

### Measuring a 1M-token prefix

`TestLiveModelAndCache` (`internal/savant/live_test.go`) already sends two identical requests under one cache key and logs input/cached/output/reasoning for each. With `SAGABREAKER_LIVE_CACHE_TOKENS` set it also sizes a synthetic source to that many estimated input tokens (using the same `Estimate` as admission), sends it twice with the same cache key five seconds apart, and logs the same counts. The source is one repeated sentence; no book is sent.

**This check can incur charges: four requests in total when the second variable is set.** Use an authorized administrator key and budget, and run it once from the repository root:

```sh
SAGABREAKER_LIVE_CHECK=two-paid-requests SAGABREAKER_LIVE_CACHE_TOKENS=1000000 \
  go test -count=1 -v -run '^TestLiveModelAndCache$' ./internal/savant
```

Record both probes here. A zero cached count is a valid observation.

| Probe | Input tokens | Cached tokens | Output | Reasoning | Verdict |
|---|---:|---:|---:|---:|---|
| 1M prefix, first | _not run_ | _not run_ | _not run_ | _not run_ | unverified |
| 1M prefix, repeat after 5 s | _not run_ | _not run_ | _not run_ | _not run_ | unverified |

### Field report for SubQ (open)

Question for SubQ: **Does prompt caching on the Responses API have a size limit, a minimum interval between requests, or a routing condition that a large prefix (hundreds of thousands to millions of input tokens) misses?** We see cache hits on small books and none on large ones (table above), with the same stable prefix and `prompt_cache_key` per book and limit.

The report needs back-to-back King James Bible questions. They were collected read-only from the production database on 18 December 2026 with the query below (host `python3`; the image itself has no `sqlite3`):

```sh
# VOLUME is the host path of the sagabreaker data volume, e.g.
# /var/lib/docker/volumes/sagabreaker_sagabreaker-data/_data
VOLUME=/path/to/sagabreaker-data
python3 - "$VOLUME/sagabreaker/sagabreaker.db" <<'PY'
import sqlite3, sys
con = sqlite3.connect(f'file:{sys.argv[1]}?mode=ro', uri=True)
for row in con.execute("""
  SELECT q.id,
         json_extract(q.input, '$.question') AS question,
         coalesce(nullif(ch.response_id, ''), json_extract(CAST(q.raw_reply AS TEXT), '$.id')) AS response_id,
         ch.input, coalesce(ch.cached, 0), ch.http_status
  FROM questions q
  JOIN reading_sessions s ON s.id = q.session_id
  JOIN works w ON w.id = s.work_id
  LEFT JOIN inference_charges ch ON ch.ref = q.id
  WHERE w.title LIKE '%Bible%' AND q.raw_reply IS NOT NULL
  ORDER BY q.rowid DESC LIMIT 2
"""):
    print(row)
PY
```

The charge reference for a question that ran as one call is the question ID. Questions read in parts have per-part holds, so prefer pairs whose `http_status` is set and whose `input` is around 1.2M.

All five whole-Bible questions, asked on 14 December 2026 with the same stable prefix and `prompt_cache_key`:

| # | Response ID | Seconds after the previous question | Input | Cached |
|---|---|---:|---:|---:|
| 1 | `resp_01a2738a83877e8daa3e7cc5954a405c` | – | 1,209,002 | 0 |
| 2 | `resp_01a273baf68b7a94b06667b0e76423da` | 3,194 | 1,209,056 | 0 |
| 3 | `resp_01a273cec2bb7d7299465a69ac16af54` | 1,286 | 1,208,995 | 0 |
| 4 | `resp_01a273d8c58b77c2ae679bcdf9034cf8` | 653 | 1,208,995 | 0 |
| 5 | `resp_01a273dc20927283845fe68e0cb619f4` | 221 | 1,208,995 | 0 |

Questions 4 and 5 had identical input sizes 221 s apart and neither reported a cached token. For contrast, repeated drawings batches that send the same book prefix within seconds of each other did report cache hits: 26.2M cached input tokens across 153 drawings calls ([report](report.md#by-stage)).

### Field report for SubQ: detail quotes (open)

Two Mahabharata beats-part replies on 18 December returned the right structure but no usable quote, so every item was dropped and the stage failed with `detail candidate adds no beats, events or thread updates`. Both came from one 1.7M-token call. No book text is reproduced here beyond one short generic example.

| Response ID | Items | Shape |
|---|---:|---|
| `resp_01a286145d137c2a9e653075d971e537` | 41 beats and events | every `quote`, `before` and `after` is `","` |
| `resp_01a2863157f37886be0bab6512e96106` | 21 | every quote moved into `before`/`after` with a leading `:`, for example `before: ":\"Bhishma said,\""` |
| `resp_01a289b5b13f7325b0f5600df5295f8b` | retry, quote rule restated, at most 20 items | failed our checks again |
| `resp_01a289b9d21d7c748abf16eabe2f852b` | retry, quote rule restated, at most 10 items | **committed**: 10 beats and 5 events kept |

The same two shapes have been seen on other long books (Huckleberry Finn: 22 of 22 `,` quotes; Treasure Island: `:`-prefixed quotes). Question for SubQ: is this a known output-format fault of Savant on long extraction calls with a strict schema, and is there a request-side convention that avoids it?

## Request and response contract

- Start with the scoped reader prompt. Keep instructions, edition metadata, volume markers, source bytes and the opaque scope cache key stable. Append changing history, registry, question or extraction task in `Task`. The client serializes the input fields in edition, source, task order.
- Call `Estimate` for admission and `Client.Do` for execution. Both check the same encoded request. The [4M-token window](https://docs.subq.ai/using-the-api/faq/) includes output and reasoning. `Estimate` returns two separate figures. `InputUpperBound` is a hard cost bound of one token per encoded request byte plus 1,024 for framing. Only cost reservation uses it, capped at the input the window leaves after the output limit, so a hold never under-reserves. `EstimatedInputTokens` decides whether the request fits the window: Latin-script text counts at 3.0 bytes per token (live Savant counts for English prose were 3.66 to 4.14), text in other scripts at 1 byte per token, plus 1,024 for framing. A request is refused locally (`ErrOversize`) when that estimate plus the output cap passes 4,000,000. An edition with a live count (`internal/savant/measured.go`) uses its own measured ratio plus 2% instead. This is an estimate with a margin, not a tokenizer: a text that the real tokenizer would fit can still be declined, and one that the margin underrates can still be refused by the provider. The app also caps request bodies at 24 MiB (Savant accepted 14.6 MB on 2026-12-14) and responses at 16 MiB. These are local limits. Never clip input to make it fit. A permitted text that passes `Fits` (`internal/analysis/split.go`) always goes out as one call. Otherwise questions read it in two to four parts cut at volume or chapter breaks, check each quote against its own part, and let one last call combine the checked results. The cost of every part and of that last call is reserved before the first is sent. Chapter detail sends the one part that holds the chosen chapters. Overviews, recaps and text that four parts cannot hold are still refused as too large. Overviews in parts are built but switched off (`SplitPolicy.Overviews`), because they [did not finish live](evaluation.md#reading-in-parts-live-t915).
- SubQ's published documentation names no error code or status for a request that is too long. Only HTTP 413 is treated as that case and returns `ErrTooLong`, distinct from `ErrFailed` and `ErrOversize`; any other rejection stays a generic `ErrFailed`. A 413 is also what a proxy or gateway sends for an oversized body, so it does not prove the provider's window was the cause. Both too-long errors map to one reader-facing message through `savant.ReaderMessage`, worded "may be too long" for that reason. A 413 is never retried. The request reached the network, so `analysis.Admission` records the charge as **pending** (the reservation is kept, with the request id and status) instead of releasing it, and the billing reference is never replayed: a second `Do` with it returns `ErrConflict` without a provider call. It stays pending until it is resolved. `TestRequestTooLargeStaysPendingAndIsNotReplayed` pins this. Whether the provider bills such a request is not documented and has not been observed. A failed question carries the additive `reason: "too_long"` (see the interactive path in [implementation](implementation.md)).
- Every request is sent with `"stream": true`. Unstreamed extractions were lost after about 340 seconds, most likely to an idle timeout at the provider's network edge (see [T9.14](operations.md#long-extraction-cutoff-t914-98)). SubQ's [streaming reference](https://docs.subq.ai/endpoints/responses-api/#streaming) says a `: keepalive` comment is sent every 15 seconds while the model is slow.
- **Streaming with a strict schema is implied by SubQ's documentation, not stated.** SubQ accepted the pair in a live check on 2026-12-14 ([result](operations.md#live-result-2026-12-14)). The structured outputs page says to set `stream` to `false` or omit it for a single JSON response. The request reference lists `stream` and `text.format` as independent fields with no restriction. No published example combines them. If the provider rejects the pair, the call fails with its HTTP status recorded. The client does not fall back to an unstreamed request, because that would be a second call.
- Extraction takes a named [strict JSON schema](https://docs.subq.ai/using-the-api/structured-outputs/) and no callback. Use a closed object root with all fields required, including nested objects. The supported subset accepts strings, numbers, integers, booleans, arrays, objects, descriptions and enums. Deltas stay inside the client. Text is returned only after a completed event that matches the response ID and the accumulated deltas, has valid usage, and passes the local schema check. If the provider sent no `output_text` delta at all, the completed event's text is accepted instead, because the billed answer is whole in that event and every other check still applies. If any delta arrived, even an empty one, the text must match the deltas exactly. A plain JSON reply is rejected. Validate narrative relationships and quotations separately.
- For questions, omit the schema and pass a callback. Treat deltas as provisional until a matching completed event with valid usage. A question never takes the completed text on its own: it must equal the deltas that were shown, so a question with no deltas is rejected. Discard drafts on error. Never publish opaque reasoning, a partial output, or a stream closed without its terminal event.
- The 16 MiB response limit counts the whole event stream, including ignored events and comments.
- Keep `Result.Raw` in private storage only. It contains the terminal provider response when available, including potentially sensitive echoed inputs. The [request ID](https://docs.subq.ai/using-the-api/support/) and response ID are distinct. A valid usage report counts cached input within input and reasoning within output. Missing usage means unknown cost.
- The account's [limits for Savant](https://docs.subq.ai/using-the-api/rate-limits/) are 5,000,000 input tokens in flight and per minute, so two calls holding the whole Mahabharata cannot run together. `analysis.Admission` holds a call back until its estimated input fits beside the calls already running (`input_gate.go`). Shorter calls may pass a waiting long one, and background work waits while a reader does. The service and the corpus tool also resend a call refused with HTTP 429 up to three times, after about 20, 40 and 80 seconds.
- The client's own default retries are zero. At most two are configurable, only for HTTP 429 because [SubQ documents this rejection as uncharged](https://docs.subq.ai/using-the-api/rate-limits/). Use a caller deadline. A transport interruption, cancellation after sending, HTTP 5xx or malformed reply may require reconciliation. Never replay these automatically. A capped answer can still incur charges. Reserve separately for any narrower follow-up.
- A lost connection returns a `savant.TransportError`. Its text is safe to log. It gives the phase (`connect`, `sending_request`, `awaiting_headers` or `mid_stream`), a fixed error class, elapsed time, time since the last byte moved, body bytes, HTTP status and request ID. It never includes the underlying error text. Admission logs it with the billing reference, and an extraction stage also stores it in its `error` column. It matches `ErrTransport`. If a stalled connection hits `IdleTimeout` (5 minutes with no bytes moving), it returns a `TransportError` with class `idle_timeout`. If the caller's context or the client's 60-minute `CallTimeout` ceiling ended the call, it matches that context error instead. A stream that closes without a terminal event matches both `ErrTransport` and `ErrIncomplete`. None of these phases proves that a call was free, so the charge stays pending in every case.
