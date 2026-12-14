package savant

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"io"
	"math/rand/v2"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"
)

const endpoint = "https://api.subq.ai/v1/"

type Config struct {
	APIKey    string
	Transport http.RoundTripper
	// Retries applies only to uncharged HTTP 429 responses. Default zero.
	Retries int
}

type Client struct {
	key       string
	transport http.RoundTripper
	retries   int
}

func New(c Config) (*Client, error) {
	if strings.TrimSpace(c.APIKey) == "" || strings.ContainsAny(c.APIKey, "\r\n") || c.Retries < 0 || c.Retries > 2 {
		return nil, ErrInvalid
	}
	if c.Transport == nil {
		c.Transport = http.DefaultTransport
	}
	return &Client{key: c.APIKey, transport: c.Transport, retries: c.Retries}, nil
}

// Do sends one request and waits for its terminal event. Every request is
// streamed, so a long answer does not leave the connection silent.
//
// A question (Schema nil, emit set) passes provisional deltas to emit.
// Discard them on any error. An extraction (Schema set, emit nil) publishes
// nothing provisional: its deltas stay private, and Result.Text is set only
// after a matching completed event with valid usage and a schema-valid answer.
//
// A TransportError means the outcome is unknown. Transport failures, provider
// failures, malformed outputs and incomplete responses are never replayed here,
// and callers must not replay them either: each could already be a charged
// request. Result.Usage confirms what an attempt cost, and only HTTP 429 is
// documented as free.
func (c *Client) Do(ctx context.Context, req Request, emit func(string) error) (Result, error) {
	if (req.Schema == nil) != (emit != nil) {
		return Result{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	p, err := prepare(req)
	if err != nil {
		return Result{}, err
	}
	limit := req.Timeout
	if limit <= 0 {
		limit = CallTimeout
	}
	idleLimit := req.IdleTimeout
	if idleLimit <= 0 {
		idleLimit = IdleTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for attempt := 1; ; attempt++ {
		out := Result{Attempts: attempt}
		err := c.attempt(ctx, p, idleLimit, emit, &out)
		if ctx.Err() != nil {
			out.Text = ""
			return out, endedBy(ctx, err)
		}
		if out.HTTPStatus != 429 || attempt > c.retries {
			return out, err
		}
		// Jitter and backoff only before a documented uncharged retry.
		delay := time.Second << uint(attempt-1)
		select {
		case <-time.After(delay + rand.N(delay/2)):
		case <-ctx.Done():
			return out, ctx.Err()
		}
	}
}

func (c *Client) attempt(ctx context.Context, p prepared, idleLimit time.Duration, emit func(string) error, out *Result) error {
	attemptCtx, cancelAttempt := context.WithCancelCause(ctx)
	defer cancelAttempt(nil)
	var timerMu sync.Mutex
	timerClosed := false
	idleTimer := time.AfterFunc(idleLimit, func() { cancelAttempt(errIdleTimeout) })
	defer func() {
		timerMu.Lock()
		timerClosed = true
		idleTimer.Stop()
		timerMu.Unlock()
	}()

	probe := newProbe()
	probe.onTouch = func() {
		timerMu.Lock()
		if !timerClosed {
			idleTimer.Reset(idleLimit)
		}
		timerMu.Unlock()
	}
	req, err := http.NewRequestWithContext(probe.trace(attemptCtx), "POST", endpoint+"responses", bytes.NewReader(p.body))
	if err != nil {
		return ErrInvalid
	}
	// Without GetBody, net/http cannot rewind and resend a written body.
	req.GetBody = nil
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	// RoundTrip never follows redirects or sends credentials to another host.
	reply, err := c.transport.RoundTrip(req)
	if err != nil {
		if ctx.Err() == nil && errors.Is(context.Cause(attemptCtx), errIdleTimeout) {
			return probe.fail(out, errIdleTimeout)
		}
		return probe.fail(out, err)
	}
	defer reply.Body.Close()
	probe.headers()
	out.HTTPStatus = reply.StatusCode
	out.RequestID = reply.Header.Get("X-Request-ID")
	if reply.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(reply.Body, 8192))
		var envelope struct {
			Error providerError `json:"error"`
		}
		if json.Unmarshal(raw, &envelope) == nil {
			out.ProviderCode = envelope.Error.Code
		}
		if reply.StatusCode == 429 {
			return ErrRateLimit
		}
		if reply.StatusCode == http.StatusRequestEntityTooLarge {
			return ErrTooLong
		}
		return ErrFailed
	}
	kind, _, err := mime.ParseMediaType(reply.Header.Get("Content-Type"))
	if err != nil || kind != "text/event-stream" {
		return ErrMalformed
	}
	if reply.ContentLength > MaxResponseBytes {
		return ErrResponseSize
	}
	body := &io.LimitedReader{R: probe.watch(reply.Body), N: MaxResponseBytes + 1}
	err = p.stream(attemptCtx, out, body, emit)
	if body.N == 0 {
		out.Text = ""
		return ErrResponseSize
	}
	broken, isReadErr := errors.AsType[*readError](err)
	if (isReadErr || errors.Is(err, context.Canceled)) && ctx.Err() == nil && errors.Is(context.Cause(attemptCtx), errIdleTimeout) {
		out.Text = ""
		return probe.fail(out, errIdleTimeout)
	}
	if isReadErr {
		if broken.err == errNoTerminal {
			return probe.fail(out, broken.err, ErrIncomplete)
		}
		return probe.fail(out, broken.err)
	}
	return err
}
