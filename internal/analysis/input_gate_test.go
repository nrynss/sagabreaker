package analysis

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/nrynss/sagabreaker/internal/savant"
)

func TestInputGateKeepsLongBooksApart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newInputGate(100)
		take := func(ctx context.Context, background bool, n int, got *func()) {
			release, err := g.acquire(ctx, background, n)
			if err == nil {
				*got = release
			}
		}
		atlas, err := g.acquire(t.Context(), true, 70)
		if err != nil {
			t.Fatal(err)
		}
		var question, second, short func()
		go take(t.Context(), false, 70, &question)
		synctest.Wait()
		go take(t.Context(), true, 10, &second)
		go take(t.Context(), false, 10, &short)
		synctest.Wait()
		if question != nil || second != nil || short == nil {
			t.Fatal("only the short question fits beside the atlas")
		}
		atlas()
		synctest.Wait()
		if question == nil || second == nil {
			t.Fatal("waiting calls were not let in")
		}
		question()
		second()
		short()
		if g.used != 0 || g.readers != 0 {
			t.Fatalf("used %d, readers %d", g.used, g.readers)
		}
	})
}

func TestInputGateCancelledWaitLeavesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newInputGate(100)
		release, _ := g.acquire(t.Context(), true, 100)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { _, err := g.acquire(ctx, false, 1); done <- err }()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		release()
		if again, err := g.acquire(t.Context(), true, 100); err != nil || g.readers != 0 {
			t.Fatal(err, g.readers)
		} else {
			again()
		}
	})
}

// Only a 429 is sent again, and only as often as configured.
func TestRateLimitedCallIsSentAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, tt := range []struct{ status, retries, calls int }{{429, 3, 4}, {429, 0, 1}, {500, 3, 1}} {
			n := 0
			client, err := savant.New(savant.Config{APIKey: "fake", Transport: roundTrip(func(*http.Request) (*http.Response, error) {
				n++
				return &http.Response{StatusCode: tt.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			})})
			if err != nil {
				t.Fatal(err)
			}
			a := &Admission{client: client, again: tt.retries}
			if _, err := a.send(t.Context(), request(), emit); err == nil || n != tt.calls {
				t.Fatalf("%+v: %d calls, %v", tt, n, err)
			}
		}
	})
}
