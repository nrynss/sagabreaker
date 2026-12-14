# SubQ Savant provider

Sagabreaker uses [SubQ’s Responses API](https://docs.subq.ai/endpoints/responses-api/) at `https://api.subq.ai/v1/responses` with `subq-savant-1.4`. Each call carries the whole permitted prefix. The client never sends a conversation or previous response ID. The provider can still retain turns under its [data retention policy](https://docs.subq.ai/using-the-api/data-retention/).

## Offline verification

Run `go test -race -count=1 ./internal/savant`. The [synthetic HTTP records](../testdata/savant/) follow the published wire shapes. They contain no captured account data. Use `savant.NewFixture(os.DirFS("testdata/savant"))` from the repository root for deterministic streaming and a one-field extraction fixture. This transport has no network fallback.

## Live availability and cache check

**This check can incur charges.** Only run it with an authorized administrator key and budget. Set `SUBQ_API_KEY` securely outside the repository. Run this command once from the repository root.

```sh
SAGABREAKER_LIVE_CHECK=two-paid-requests go test -count=1 -v -run '^TestLiveModelAndCache$' ./internal/savant
```

The check first calls [List models](https://docs.subq.ai/endpoints/models-api/) and stops unless the key has access. It then sends two identical synthetic requests using one cache key, with at most 1,024 output tokens each. It prints token counts and never logs a key, story or output. Compare the two cached input counts. A zero count is a valid observation because the provider does not promise a cache hit. Unset the opt-in environment variable before other tests.

## Request and response contract

- Start with the scoped reader prompt. Keep instructions, edition metadata, volume markers, source bytes and the opaque scope cache key stable. Append changing history, registry, question or extraction task in `Task`. The client serializes the input fields in edition, source, task order.
- Call `Estimate` for admission and `Client.Do` for execution. Both check the same encoded request. The [4M-token window](https://docs.subq.ai/using-the-api/faq/) includes output and reasoning. `Estimate` returns two separate figures. `InputUpperBound` is a hard cost bound of one token per encoded request byte plus 1,024 for framing. Only cost reservation uses it, so a hold never under-reserves. `EstimatedInputTokens` decides whether the request fits the window: Latin-script text counts at 3.0 bytes per token (live Savant counts for English prose were 3.66 to 4.14), text in other scripts at 1 byte per token, plus 1,024 for framing. A request is refused locally (`ErrOversize`) when that estimate plus the output cap passes 4,000,000. This is an estimate with a margin, not a tokenizer: a text that the real tokenizer would fit can still be declined, and one that the margin underrates can still be refused by the provider. The app also caps request bodies at 8 MiB and responses at 16 MiB. These are local limits. Never clip input to make it fit.
- SubQ's published documentation names no error code or status for a request that is too long. Only HTTP 413 is treated as that case and returns `ErrTooLong`, distinct from `ErrFailed` and `ErrOversize`; any other rejection stays a generic `ErrFailed`. Both too-long errors map to one reader-facing message through `savant.ReaderMessage`, and a failed question carries `reason: "too_long"`. The provider's behaviour, and whether it bills such a request, is not documented and has not been observed.
- Extraction takes a named [strict JSON schema](https://docs.subq.ai/using-the-api/structured-outputs/) and no callback. Use a closed object root with all fields required, including nested objects. The supported subset accepts strings, numbers, integers, booleans, arrays, objects, descriptions and enums. Only schema-valid assistant text is returned for publication. Validate narrative relationships and quotations separately.
- For streamed questions, omit the schema and pass a callback. Treat deltas as provisional until a matching completed event with valid usage. Discard drafts on error. Never publish opaque reasoning, a partial output, or a stream closed without its terminal event.
- Keep `Result.Raw` in private storage only. It contains the terminal provider response when available, including potentially sensitive echoed inputs. The [request ID](https://docs.subq.ai/using-the-api/support/) and response ID are distinct. A valid usage report counts cached input within input and reasoning within output. Missing usage means unknown cost.
- Default retries are zero. At most two are configurable, only for HTTP 429 because [SubQ documents this rejection as uncharged](https://docs.subq.ai/using-the-api/rate-limits/). Use a caller deadline. A transport interruption, cancellation after sending, HTTP 5xx or malformed reply may require reconciliation. Never replay these automatically. A capped answer can still incur charges. Reserve separately for any narrower follow-up.
