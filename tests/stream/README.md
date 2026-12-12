# Question stream checks

Run `go test -race -count=1 ./tests/stream ./internal/app`. The tests use a synthetic HTTP transport and the actual admission, storage, reader, gate, broker and server.

## Local fixture

From the repository root, start `SAGABREAKER_FIXTURE=true go run ./cmd/sagabreaker`. Use the same cookie jar for every request. The fixture never contacts SubQ. It answers a small set of examples from the visible prefix, including “Where is Teo?” in chapter 2 of The Bell Book. “Who is Wren really?” needs chapter 4.

1. POST `/works?through=2` with `Content-Type: text/plain` and the bytes of `testdata/stories/the-bell-book.txt`. Retain the returned work ID, session and revision.
2. POST `/works/{id}/questions` with `Content-Type: application/json`, an `Idempotency-Key` header and the following payload. Replace the session and revision with the returned values. The optional `selection` takes absolute byte offsets `start` and `end`.
   ```json
   {"session_id":"SESSION","scope_revision":2,"chapter":2,"question":"Where is Teo?"}
   ```
3. The 202 body gives the question ID. Open `GET /questions/{id}/events`, then fetch `GET /questions/{id}` once per connection. Buffer events during that read. Ignore revisions up to the snapshot revision. The reset event only clears the transport cursor. Append text, replace citations and stop on complete or failed. Failed clears partial text and citations. A reconnect uses GET only.
4. POST `/questions/{id}/stop` to cancel explicitly. This ends unfinished generation as failed. Disconnecting a listener leaves generation running. A canceled provider call can still incur a charge. A deliberate new attempt requires a new key.

## Live configuration

Live submissions can incur charges and send the visible text to SubQ. The server disables them by default, including when only a key is present. Outside fixture mode, enabling them requires all of the following.

- `SAGABREAKER_LIVE_QUESTIONS=true`
- `SUBQ_API_KEY` supplied privately to the server
- `SAGABREAKER_PASSCODE` supplied privately to the server and provided by the caller in `X-Passcode` on question creation
- `SAGABREAKER_RATES_NANOS` containing three comma-separated integer USD nanodollar rates per token for regular input, cached input and output, in that order. Confirm rates for the configured Savant model before enabling. If the configured model is confirmed free for all token categories, set `SAGABREAKER_RATES_NANOS=free` explicitly. This still requires the live opt-in, API key and passcode. Missing, negative or all-zero numeric rates are rejected.

Use one service per data directory. At startup, interrupted queued and running questions become failed with a new revision. Reconnect using the same snapshot and events endpoints. The server keeps idempotency keys and pending billing reservations intact. Check provider usage before reconciling a pending charge.

A full worker queue refuses new questions with HTTP 503. Retrying a previously accepted key with the original payload returns the same ID. Reusing it with different input returns HTTP 409.

The server uses a single live slot, six paced starts per minute and the shared USD 1 daily public budget. No automatic retries run.
