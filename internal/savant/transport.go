package savant

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptrace"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Phase says how far a call got before its transport failed.
type Phase string

const (
	// PhaseConnect covers DNS, TCP and TLS, before a connection exists.
	PhaseConnect Phase = "connect"
	PhaseSend    Phase = "sending_request"
	// PhaseHeaders means the request was fully written and no response
	// headers arrived. The provider may well have done the work.
	PhaseHeaders Phase = "awaiting_headers"
	PhaseStream  Phase = "mid_stream"
)

// TransportError describes a call whose outcome is unknown. It matches
// ErrTransport, or the context error when the caller's context (or Do's own
// deadline) ended the call. A stream that closed cleanly without a terminal
// event also matches ErrIncomplete.
//
// Every field is safe to log and persist. The underlying error is reduced to
// Class because its text can carry addresses, headers or provider output.
type TransportError struct {
	Phase Phase
	Class string
	// Elapsed runs from the start of the attempt. Silent runs from the last
	// moment anything moved on the connection, so Silent close to a round
	// limit points at an idle timeout, and a small Silent rules one out.
	Elapsed, Silent time.Duration
	BodyBytes       int64 // response body received, SSE comments included
	HTTPStatus      int   // zero before headers
	RequestID       string
	causes          []error
}

func (e *TransportError) Error() string {
	id := e.RequestID
	if id == "" {
		id = "none"
	}
	return fmt.Sprintf("%v (phase=%s class=%s elapsed=%s silent=%s body_bytes=%d http_status=%d request_id=%s)",
		e.causes[0], e.Phase, e.Class, e.Elapsed.Round(time.Millisecond), e.Silent.Round(time.Millisecond), e.BodyBytes, e.HTTPStatus, id)
}

func (e *TransportError) Unwrap() []error { return e.causes }

var safeID = regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,256}$`)

var errIdleTimeout = errors.New("savant: stream idle timeout")

// probe times one attempt. httptrace may call back from other goroutines.
type probe struct {
	start   time.Time
	last    atomic.Int64 // offset from start of the last observed progress
	phase   atomic.Value // Phase
	bytes   int64
	onTouch func()
}

func newProbe() *probe {
	p := &probe{start: time.Now()}
	p.phase.Store(PhaseConnect)
	return p
}

func (p *probe) touch() {
	p.last.Store(int64(time.Since(p.start)))
	if p.onTouch != nil {
		p.onTouch()
	}
}

func (p *probe) trace(ctx context.Context) context.Context {
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) {
			p.phase.Store(PhaseSend)
			p.touch()
		},
		WroteRequest: func(i httptrace.WroteRequestInfo) {
			if i.Err == nil {
				// A fast server can answer before the last write returns.
				p.phase.CompareAndSwap(PhaseSend, PhaseHeaders)
				p.touch()
			}
		},
	})
}

func (p *probe) headers() {
	p.phase.Store(PhaseStream)
	p.touch()
}

// watch counts body bytes, so keepalive comments register as progress.
func (p *probe) watch(r io.Reader) io.Reader { return &watched{r, p} }

type watched struct {
	r io.Reader
	p *probe
}

func (w *watched) Read(b []byte) (int, error) {
	n, err := w.r.Read(b)
	if n > 0 {
		w.p.bytes += int64(n)
		w.p.touch()
	}
	return n, err
}

func (p *probe) fail(out *Result, err error, causes ...error) *TransportError {
	e := &TransportError{Phase: p.phase.Load().(Phase), Class: classify(err), Elapsed: time.Since(p.start),
		BodyBytes: p.bytes, HTTPStatus: out.HTTPStatus, causes: append([]error{ErrTransport}, causes...)}
	if last := time.Duration(p.last.Load()); e.Elapsed > last {
		e.Silent = e.Elapsed - last
	}
	if safeID.MatchString(out.RequestID) {
		e.RequestID = out.RequestID
	}
	return e
}

// classify maps an error to a fixed vocabulary and never returns its text.
func classify(err error) string {
	var dns *net.DNSError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	var verify *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var host x509.HostnameError
	var timeout net.Error
	switch {
	case errors.Is(err, errIdleTimeout):
		return "idle_timeout"
	case errors.Is(err, errNoTerminal):
		return "closed_without_terminal_event"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &record), errors.As(err, &alert), errors.As(err, &verify), errors.As(err, &authority), errors.As(err, &host):
		return "tls"
	case errors.Is(err, syscall.ECONNRESET):
		return "connection_reset"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection_refused"
	case errors.Is(err, syscall.EPIPE):
		return "broken_pipe"
	case errors.Is(err, syscall.ETIMEDOUT):
		return "tcp_timeout" // includes unanswered TCP keepalive probes
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "unexpected_eof"
	case errors.Is(err, io.EOF):
		return "eof"
	}
	// net/http keeps its HTTP/2 errors unexported, so match their text.
	text := err.Error()
	switch {
	case strings.Contains(text, "GOAWAY"):
		return "http2_goaway"
	case strings.Contains(text, "stream error:"):
		return "http2_stream_error"
	case strings.Contains(text, "client connection lost"):
		return "http2_connection_lost"
	case strings.Contains(text, "server closed idle connection"):
		return "server_closed_idle"
	case errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	}
	return "other"
}

// A cancelled or expired call is reported as such, with its diagnosis.
func endedBy(ctx context.Context, err error) error {
	if e, ok := errors.AsType[*TransportError](err); ok {
		// Our own hangup can surface as any read error, even a clean EOF.
		e.Class = classify(ctx.Err())
		e.causes = []error{ctx.Err()}
		return e
	}
	return ctx.Err()
}
