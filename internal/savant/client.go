package savant

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"io"
	"math/rand/v2"
	"mime"
	"net/http"
	"strings"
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

// Do streams provisional question deltas to emit or returns a strict
// extraction (Schema set and emit nil). Discard drafts on any error.
// Transport failures, malformed outputs and incomplete responses are never
// replayed: each could already represent a charged request.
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
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	for attempt := 1; ; attempt++ {
		out := Result{Attempts: attempt}
		err := c.attempt(ctx, p, emit, &out)
		if ctx.Err() != nil {
			out.Text = ""
			return out, ctx.Err()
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

func (c *Client) attempt(ctx context.Context, p prepared, emit func(string) error, out *Result) error {
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint+"responses", bytes.NewReader(p.body))
	if err != nil {
		return ErrInvalid
	}
	req.GetBody = nil
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	req.Header.Set("Content-Type", "application/json")
	accept := "application/json"
	if emit != nil {
		accept = "text/event-stream"
	}
	req.Header.Set("Accept", accept)
	// RoundTrip never follows redirects or sends credentials to another host.
	reply, err := c.transport.RoundTrip(req)
	if err != nil {
		return ErrTransport
	}
	defer reply.Body.Close()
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
	if err != nil || kind != accept {
		return ErrMalformed
	}
	if reply.ContentLength > MaxResponseBytes {
		return ErrResponseSize
	}
	body := &io.LimitedReader{R: reply.Body, N: MaxResponseBytes + 1}
	if emit != nil {
		err = p.stream(ctx, out, body, emit)
		if body.N == 0 {
			out.Text = ""
			return ErrResponseSize
		}
		return err
	}
	raw, err := io.ReadAll(body)
	if err != nil {
		return ErrTransport
	}
	if body.N == 0 {
		return ErrResponseSize
	}
	return p.finish(out, raw, "", "")
}
