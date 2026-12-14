package analysis

import (
	"context"
	"sync"
)

// InputTokensInFlight is how many input tokens Savant allows an account to have
// in flight at once (docs.subq.ai, rate limits, 2026-12-14). It refuses a call
// that would pass it, and one long book can take most of it.
const InputTokensInFlight = 5_000_000

// inputGate holds a call back until its input fits beside the calls already
// running. Any call that fits may go, so a short question never queues behind a
// long book. Background work also waits while a reader is waiting.
type inputGate struct {
	mu      sync.Mutex
	limit   int
	used    int
	readers int           // Reader calls waiting for room.
	changed chan struct{} // Closed and replaced whenever room may have appeared.
}

func newInputGate(limit int) *inputGate {
	return &inputGate{limit: limit, changed: make(chan struct{})}
}

func (g *inputGate) acquire(ctx context.Context, background bool, tokens int) (release func(), err error) {
	tokens = min(tokens, g.limit) // Larger than the whole limit: let it run alone.
	g.mu.Lock()
	defer g.mu.Unlock()
	waiting := false
	for g.used+tokens > g.limit || (background && g.readers > 0) {
		if !background && !waiting {
			waiting = true
			g.readers++
		}
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			err = ctx.Err()
		}
		g.mu.Lock()
		if err != nil {
			break
		}
	}
	if waiting {
		g.readers--
		g.signal()
	}
	if err != nil {
		return nil, err
	}
	g.used += tokens
	return sync.OnceFunc(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.used -= tokens
		g.signal()
	}), nil
}

func (g *inputGate) signal() {
	close(g.changed)
	g.changed = make(chan struct{})
}
