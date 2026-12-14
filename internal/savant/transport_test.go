package savant

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// idleCutoff stands in for the 340 seconds of a real edge proxy.
const idleCutoff = 500 * time.Millisecond

// idleProxy forwards TCP bytes and closes both sides of a connection once no
// data has crossed it for idleCutoff, as AWS Global Accelerator documents.
func idleProxy(t *testing.T, backend string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() { ln.Close(); wg.Wait() })
	wg.Go(func() {
		for {
			front, err := ln.Accept()
			if err != nil {
				return
			}
			back, err := net.Dial("tcp", backend)
			if err != nil {
				front.Close()
				return
			}
			stop := func() { front.Close(); back.Close() }
			idle := time.AfterFunc(idleCutoff, stop)
			pipe := func(dst, src net.Conn) {
				defer stop()
				buf := make([]byte, 32<<10)
				for {
					n, err := src.Read(buf)
					if n > 0 {
						idle.Reset(idleCutoff)
						if _, err := dst.Write(buf[:n]); err != nil {
							return
						}
					}
					if err != nil {
						return
					}
				}
			}
			wg.Go(func() { pipe(front, back) })
			wg.Go(func() { pipe(back, front) })
		}
	})
	return ln.Addr().String()
}

type redirect struct {
	base  *http.Transport
	proxy string
}

func (d redirect) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL = &url.URL{Scheme: "https", Host: d.proxy, Path: r.URL.Path}
	return d.base.RoundTrip(r)
}

// serve runs handler on a local TLS server behind idleProxy and counts the
// requests that reach it.
func serve(t *testing.T, http2 bool, handler http.HandlerFunc) (*Client, *atomic.Int32) {
	t.Helper()
	return serveDial(t, http2, handler, nil)
}

// serveDial is serve with a hook on every TCP connection the client dials.
func serveDial(t *testing.T, http2 bool, handler http.HandlerFunc, wrap func(net.Conn) net.Conn) (*Client, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if want := map[bool]int{false: 1, true: 2}[http2]; r.ProtoMajor != want {
			t.Errorf("served over HTTP/%d, want %d", r.ProtoMajor, want)
		}
		_, _ = io.Copy(io.Discard, r.Body)
		handler(w, r)
	}))
	srv.EnableHTTP2 = http2
	srv.StartTLS()
	t.Cleanup(srv.Close)
	base := srv.Client().Transport.(*http.Transport).Clone()
	t.Cleanup(base.CloseIdleConnections)
	if wrap != nil {
		dial := (&net.Dialer{}).DialContext
		base.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dial(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return wrap(conn), nil
		}
	}
	c, err := New(Config{APIKey: "secret-key", Retries: 2, Transport: redirect{base, idleProxy(t, srv.Listener.Addr().String())}})
	if err != nil {
		t.Fatal(err)
	}
	return c, &calls
}

func write(w http.ResponseWriter, s string) {
	_, _ = io.WriteString(w, s)
	_ = http.NewResponseController(w).Flush()
}

func openStream(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Request-ID", "req_local")
	write(w, `data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_local","status":"in_progress"}}`+"\n\n")
}

func delta(seq int, text string) string {
	return fmt.Sprintf("data: {\"type\":\"response.output_text.delta\",\"sequence_number\":%d,\"delta\":%q}\n\n", seq, text)
}

func completed(seq int, text string) string {
	return fmt.Sprintf(`data: {"type":"response.completed","sequence_number":%d,"response":{"id":"resp_local","status":"completed","usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":80},"output_tokens":24,"output_tokens_details":{"reasoning_tokens":18},"total_tokens":124},"output":[{"type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":%q}]}]}}`+"\n\n", seq, text)
}

func bothProtocols(t *testing.T, f func(*testing.T, bool)) {
	t.Run("http1", func(t *testing.T) { f(t, false) })
	t.Run("http2", func(t *testing.T) { f(t, true) })
}

// The T9.14 failure: nothing is sent until the answer is ready.
func TestSilentCallIsCutOffAndDiagnosed(t *testing.T) {
	bothProtocols(t, func(t *testing.T, http2 bool) {
		c, calls := serve(t, http2, func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(10 * idleCutoff):
			}
		})
		got, err := c.Do(t.Context(), extraction(), nil)
		broken, ok := errors.AsType[*TransportError](err)
		if !ok || !errors.Is(err, ErrTransport) || errors.Is(err, ErrIncomplete) {
			t.Fatal(err)
		}
		if broken.Phase != PhaseHeaders || broken.Class == "other" || broken.HTTPStatus != 0 || broken.BodyBytes != 0 ||
			broken.Elapsed < idleCutoff || broken.Silent < idleCutoff*9/10 || broken.Silent > broken.Elapsed {
			t.Fatalf("misleading diagnosis: %v", err)
		}
		if got.Text != "" || got.Usage != nil || got.Attempts != 1 || calls.Load() != 1 {
			t.Fatalf("replayed or published: %+v, %d calls", got, calls.Load())
		}
		t.Log(err)
	})
}

// The same wait survives when the provider's keepalive comments flow.
func TestStreamOutlivesIdleCutoff(t *testing.T) {
	bothProtocols(t, func(t *testing.T, http2 bool) {
		c, calls := serve(t, http2, func(w http.ResponseWriter, _ *http.Request) {
			openStream(w)
			for start := time.Now(); time.Since(start) < 3*idleCutoff; time.Sleep(idleCutoff / 10) {
				write(w, ": keepalive\n\n")
			}
			write(w, delta(1, `{"name":`)+delta(2, `"Wren"}`)+completed(3, `{"name":"Wren"}`))
		})
		start := time.Now()
		got, err := c.Do(t.Context(), extraction(), nil)
		if err != nil || got.Text != `{"name":"Wren"}` || got.Usage == nil || got.RequestID != "req_local" || calls.Load() != 1 {
			t.Fatal(err, got.Text, calls.Load())
		}
		if time.Since(start) < 3*idleCutoff {
			t.Fatal("did not outlive the cutoff")
		}
	})
}

func TestBrokenExtractionStreams(t *testing.T) {
	drop := func(http.ResponseWriter) { panic(http.ErrAbortHandler) }
	for _, tc := range []struct {
		name  string
		tail  string
		end   func(http.ResponseWriter)
		want  []error
		not   error
		class string // set for transport failures
		usage bool
	}{
		{name: "disconnect", tail: delta(1, `{"name":"private`), end: drop, want: []error{ErrTransport}, not: ErrIncomplete, class: "any"},
		{name: "disconnect after a whole answer", tail: delta(1, `{"name":"private"}`), end: drop, want: []error{ErrTransport}, not: ErrIncomplete, class: "any"},
		{name: "no terminal event", tail: delta(1, `{"name":"private"}`), want: []error{ErrTransport, ErrIncomplete}, class: "closed_without_terminal_event"},
		{name: "unterminated terminal event", tail: delta(1, `{"name":"private"}`) + strings.TrimSuffix(completed(2, `{"name":"private"}`), "\n"),
			want: []error{ErrTransport, ErrIncomplete}, class: "closed_without_terminal_event"},
		{name: "schema invalid", tail: delta(1, `{"name":42}`) + completed(2, `{"name":42}`), want: []error{ErrOutput}, not: ErrTransport, usage: true},
		{name: "answer differs from deltas", tail: delta(1, `{"name":"private"}`) + completed(2, `{"name":"Wren"}`), want: []error{ErrMalformed}, usage: true},
		{name: "no deltas and schema invalid", tail: completed(1, `{"name":42}`), want: []error{ErrOutput}, not: ErrTransport, usage: true},
		{name: "partial deltas", tail: delta(1, `{"name":`) + completed(2, `{"name":"Wren"}`), want: []error{ErrMalformed}, usage: true},
		{name: "empty delta only", tail: delta(1, ``) + completed(2, `{"name":"Wren"}`), want: []error{ErrMalformed}, usage: true},
		{name: "sequence repeats", tail: delta(1, `{"name":`) + delta(1, `"private"}`) + completed(2, `{"name":"private"}`), want: []error{ErrMalformed}},
		{name: "other response", tail: delta(1, `{"name":"private"}`) + strings.Replace(completed(2, `{"name":"private"}`), "resp_local", "resp_other", 1), want: []error{ErrMalformed}},
		{name: "no usage", tail: delta(1, `{"name":"private"}`) + strings.Replace(completed(2, `{"name":"private"}`), `"usage"`, `"other"`, 1), want: []error{ErrMalformed}},
		{name: "refusal", tail: `data: {"type":"response.refusal.delta","sequence_number":1,"delta":"private"}` + "\n\n" +
			strings.Replace(completed(2, "private"), `"output_text","text"`, `"refusal","refusal"`, 1), want: []error{ErrFailed}, usage: true},
		{name: "failed", tail: `data: {"type":"response.failed","sequence_number":1,"response":{"id":"resp_local","status":"failed","error":{"code":"model_backend_error"}}}` + "\n\n", want: []error{ErrFailed}},
		{name: "oversize", tail: strings.Repeat(": "+strings.Repeat("x", 1<<20)+"\n", MaxResponseBytes>>20+1), want: []error{ErrResponseSize}, not: ErrTransport},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			bothProtocols(t, func(t *testing.T, http2 bool) {
				c, calls := serve(t, http2, func(w http.ResponseWriter, _ *http.Request) {
					openStream(w)
					write(w, tc.tail)
					if tc.end != nil {
						// Let the client read the delta before the reset.
						time.Sleep(50 * time.Millisecond)
						tc.end(w)
					}
				})
				got, err := c.Do(t.Context(), extraction(), nil)
				for _, want := range tc.want {
					if !errors.Is(err, want) {
						t.Fatalf("got %v, want %v", err, want)
					}
				}
				if tc.not != nil && errors.Is(err, tc.not) {
					t.Fatalf("%v also matches %v", err, tc.not)
				}
				if got.Text != "" || got.Attempts != 1 || calls.Load() != 1 || (got.Usage != nil) != tc.usage || got.RequestID != "req_local" || got.ResponseID != "resp_local" {
					t.Fatalf("%+v, %d calls", got, calls.Load())
				}
				broken, ok := errors.AsType[*TransportError](err)
				if ok != (tc.class != "") {
					t.Fatal(err)
				}
				if ok && (broken.Phase != PhaseStream || broken.BodyBytes == 0 || broken.HTTPStatus != 200 || broken.RequestID != "req_local" ||
					broken.Class == "other" || tc.class != "any" && broken.Class != tc.class) {
					t.Fatalf("weak diagnosis: %v", err)
				}
				if strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "secret-key") {
					t.Fatalf("leaked: %v", err)
				}
			})
		})
	}
}

// A provider may send the answer only in the completed event. For an
// extraction that is accepted when no delta came, and nothing else is relaxed.
func TestExtractionWithoutDeltasIsAccepted(t *testing.T) {
	bothProtocols(t, func(t *testing.T, http2 bool) {
		c, calls := serve(t, http2, func(w http.ResponseWriter, _ *http.Request) {
			openStream(w)
			write(w, completed(1, `{"name":"Wren"}`))
		})
		got, err := c.Do(t.Context(), extraction(), nil)
		if err != nil || got.Text != `{"name":"Wren"}` || got.Usage == nil || calls.Load() != 1 {
			t.Fatal(err, got.Text, calls.Load())
		}
	})
}

// Questions publish what they streamed, so the completed text must match it.
func TestQuestionWithoutDeltasIsRejected(t *testing.T) {
	c, calls := serve(t, false, func(w http.ResponseWriter, _ *http.Request) {
		openStream(w)
		write(w, completed(1, "Wren arrived."))
	})
	var emitted []string
	got, err := c.Do(t.Context(), request(), func(s string) error { emitted = append(emitted, s); return nil })
	if !errors.Is(err, ErrMalformed) || got.Text != "" || len(emitted) != 0 || calls.Load() != 1 {
		t.Fatal(err, got.Text, emitted)
	}
}

// A provider that ignores "stream" is not trusted to have completed.
func TestUnstreamedReplyIsRejected(t *testing.T) {
	c, calls := serve(t, false, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		write(w, `{"id":"resp_local","status":"completed"}`)
	})
	if got, err := c.Do(t.Context(), extraction(), nil); !errors.Is(err, ErrMalformed) || got.Text != "" || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

// staleConn models a pooled connection that the server closed while it sat
// idle: the client has not seen the close yet, so its next write fails with
// nothing written. Reads keep blocking until the real connection ends.
type staleConn struct {
	net.Conn
	stale  *atomic.Bool
	failed *atomic.Int32
}

func (c staleConn) Write(p []byte) (int, error) {
	if c.stale.Load() {
		c.failed.Add(1)
		return 0, syscall.ECONNRESET
	}
	return c.Conn.Write(p)
}

// net/http resends a request whose write failed on a reused connection with
// nothing written, but only when the request has GetBody. A dispatched POST
// must not be resent, because the provider may charge for each copy.
func TestReusedConnectionIsNotReplayed(t *testing.T) {
	bothProtocols(t, func(t *testing.T, http2 bool) {
		var stale atomic.Bool
		var failed, dials atomic.Int32
		c, calls := serveDial(t, http2, func(w http.ResponseWriter, _ *http.Request) {
			openStream(w)
			write(w, delta(1, `{"name":"Wren"}`)+completed(2, `{"name":"Wren"}`))
		}, func(conn net.Conn) net.Conn {
			dials.Add(1)
			return staleConn{conn, &stale, &failed}
		})
		if _, err := c.Do(t.Context(), extraction(), nil); err != nil {
			t.Fatal(err)
		}
		// Let the finished connection return to the pool, then kill it.
		time.Sleep(50 * time.Millisecond)
		stale.Store(true)
		got, err := c.Do(t.Context(), extraction(), nil)
		if failed.Load() == 0 {
			t.Fatalf("pooled connection was not reused: %d dials", dials.Load())
		}
		if !errors.Is(err, ErrTransport) || got.Attempts != 1 || got.Text != "" {
			t.Fatalf("got %v, %+v", err, got)
		}
		if calls.Load() != 1 || dials.Load() != 1 {
			t.Fatalf("replayed: server saw %d requests, %d dials", calls.Load(), dials.Load())
		}
	})
}

func TestDeadlineKeepsDiagnosis(t *testing.T) {
	c, calls := serve(t, false, func(w http.ResponseWriter, r *http.Request) {
		openStream(w)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(t.Context(), idleCutoff/4)
	defer cancel()
	_, err := c.Do(ctx, extraction(), nil)
	broken, ok := errors.AsType[*TransportError](err)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrTransport) || !ok || broken.Phase != PhaseStream || broken.Class != "deadline" || calls.Load() != 1 {
		t.Fatal(err)
	}
}

func TestRequestTimeoutEndsCall(t *testing.T) {
	c, _ := serve(t, false, func(w http.ResponseWriter, r *http.Request) {
		openStream(w)
		<-r.Context().Done()
	})
	req := extraction()
	req.Timeout = idleCutoff / 4
	if _, err := c.Do(t.Context(), req, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestRequestIdleTimeoutOutlivesOnKeepalive(t *testing.T) {
	bothProtocols(t, func(t *testing.T, http2 bool) {
		c, calls := serve(t, http2, func(w http.ResponseWriter, _ *http.Request) {
			openStream(w)
			for range 9 {
				time.Sleep(40 * time.Millisecond)
				write(w, ": keepalive\n\n")
			}
			write(w, delta(1, `{"name":`)+delta(2, `"Wren"}`)+completed(3, `{"name":"Wren"}`))
		})
		req := extraction()
		req.IdleTimeout = 120 * time.Millisecond
		req.Timeout = 5 * time.Second
		got, err := c.Do(t.Context(), req, nil)
		if err != nil || got.Text != `{"name":"Wren"}` || got.Usage == nil || calls.Load() != 1 {
			t.Fatalf("got=(%q, %v) calls=%d", got.Text, err, calls.Load())
		}
	})
}

func TestRequestIdleTimeoutEndsStalledStream(t *testing.T) {
	bothProtocols(t, func(t *testing.T, http2 bool) {
		c, calls := serve(t, http2, func(w http.ResponseWriter, r *http.Request) {
			openStream(w)
			<-r.Context().Done()
		})
		req := extraction()
		req.IdleTimeout = 100 * time.Millisecond
		req.Timeout = 5 * time.Second
		_, err := c.Do(t.Context(), req, nil)
		broken, ok := errors.AsType[*TransportError](err)
		if !ok || !errors.Is(err, ErrTransport) || errors.Is(err, context.DeadlineExceeded) || broken.Class != "idle_timeout" || calls.Load() != 1 {
			t.Fatalf("err=%v broken=%+v calls=%d", err, broken, calls.Load())
		}
	})
}

func TestRequestIdleTimeoutInHeadersPhase(t *testing.T) {
	bothProtocols(t, func(t *testing.T, http2 bool) {
		c, calls := serve(t, http2, func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		})
		req := extraction()
		req.IdleTimeout = 100 * time.Millisecond
		req.Timeout = 5 * time.Second
		_, err := c.Do(t.Context(), req, nil)
		broken, ok := errors.AsType[*TransportError](err)
		if !ok || !errors.Is(err, ErrTransport) || broken.Phase != PhaseHeaders || broken.Class != "idle_timeout" || calls.Load() != 1 {
			t.Fatalf("err=%v broken=%+v calls=%d", err, broken, calls.Load())
		}
	})
}

func TestDiagnosisRedactsUntrustedText(t *testing.T) {
	c := &Client{transport: transport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"private book text"}},
			Body: io.NopCloser(io.MultiReader(strings.NewReader(": x\n"), failing{}))}, nil
	})}
	_, err := c.Do(t.Context(), extraction(), nil)
	broken, ok := errors.AsType[*TransportError](err)
	if !ok || broken.RequestID != "" || broken.Class != "other" || strings.Contains(err.Error(), "private") {
		t.Fatal(err)
	}
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, errors.New("private model output") }

func TestStreamFixtureFollowsContract(t *testing.T) {
	raw := `{"id":"resp_local","status":"completed","usage":{"input_tokens":1,"input_tokens_details":{"cached_tokens":0},"output_tokens":2,"output_tokens_details":{"reasoning_tokens":1},"total_tokens":3},"output":[{"type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"{\"name\":\"éééé\"}"}]}]}`
	c := &Client{transport: transport(func(*http.Request) (*http.Response, error) { return StreamFixture("req", []byte(raw)), nil })}
	if got, err := c.Do(t.Context(), extraction(), nil); err != nil || got.Text != `{"name":"éééé"}` || got.RequestID != "req" {
		t.Fatal(err, got.Text)
	}
	if !IsExtraction(mustBody(t, extraction())) || IsExtraction(mustBody(t, request())) {
		t.Fatal("misread request kind")
	}
}

func mustBody(t *testing.T, r Request) []byte {
	t.Helper()
	p, err := prepare(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(p.body), `"stream":true`) {
		t.Fatal("request not streamed")
	}
	return p.body
}
