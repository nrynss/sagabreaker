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

## Request and response contract

- Start with the scoped reader prompt. Keep instructions, edition metadata, volume markers, source bytes and the opaque scope cache key stable. Append changing history, registry, question or extraction task in `Task`. The client serializes the input fields in edition, source, task order.
- Call `Estimate` for admission and `Client.Do` for execution. Both check the same encoded request. The [4M-token window](https://docs.subq.ai/using-the-api/faq/) includes output and reasoning. The local estimate reserves one token per encoded request byte plus 1,024 for framing and the requested output cap. It may decline text that a provider tokenizer could fit. The app also caps request bodies at 8 MiB and responses at 16 MiB. These are local limits. Never clip input to make it fit.
- Every request is sent with `"stream": true`. Unstreamed extractions were lost after about 340 seconds, most likely to an idle timeout at the provider's network edge (see [T9.14](operations.md#long-extraction-cutoff-t914-98)). SubQ's [streaming reference](https://docs.subq.ai/endpoints/responses-api/#streaming) says a `: keepalive` comment is sent every 15 seconds while the model is slow.
- **Streaming with a strict schema is implied by SubQ's documentation, not stated.** The structured outputs page says to set `stream` to `false` or omit it for a single JSON response. The request reference lists `stream` and `text.format` as independent fields with no restriction. No published example combines them. If the provider rejects the pair, the call fails with its HTTP status recorded. The client does not fall back to an unstreamed request, because that would be a second call.
- Extraction takes a named [strict JSON schema](https://docs.subq.ai/using-the-api/structured-outputs/) and no callback. Use a closed object root with all fields required, including nested objects. The supported subset accepts strings, numbers, integers, booleans, arrays, objects, descriptions and enums. Deltas stay inside the client. Text is returned only after a completed event that matches the response ID and the accumulated deltas, has valid usage, and passes the local schema check. A plain JSON reply is rejected. Validate narrative relationships and quotations separately.
- For questions, omit the schema and pass a callback. Treat deltas as provisional until a matching completed event with valid usage. Discard drafts on error. Never publish opaque reasoning, a partial output, or a stream closed without its terminal event.
- The 16 MiB response limit counts the whole event stream, including ignored events and comments.
- Keep `Result.Raw` in private storage only. It contains the terminal provider response when available, including potentially sensitive echoed inputs. The [request ID](https://docs.subq.ai/using-the-api/support/) and response ID are distinct. A valid usage report counts cached input within input and reasoning within output. Missing usage means unknown cost.
- Default retries are zero. At most two are configurable, only for HTTP 429 because [SubQ documents this rejection as uncharged](https://docs.subq.ai/using-the-api/rate-limits/). Use a caller deadline. A transport interruption, cancellation after sending, HTTP 5xx or malformed reply may require reconciliation. Never replay these automatically. A capped answer can still incur charges. Reserve separately for any narrower follow-up.
- A lost connection returns a `savant.TransportError`. Its text is safe to log. It gives the phase (`connect`, `sending_request`, `awaiting_headers` or `mid_stream`), a fixed error class, elapsed time, time since the last byte moved, body bytes, HTTP status and request ID. It never includes the underlying error text. Admission logs it with the billing reference, and an extraction stage also stores it in its `error` column. It matches `ErrTransport`. If the caller's context or the client's 15-minute deadline ended the call, it matches that context error instead. A stream that closes without a terminal event matches both `ErrTransport` and `ErrIncomplete`. None of these phases proves that a call was free, so the charge stays pending in every case.
