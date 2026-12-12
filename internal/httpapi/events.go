package httpapi

import (
	"bytes"
	"context"
	"net/http"
	"time"

	"github.com/nrynss/keel/stream"
	"github.com/nrynss/sagabreaker/internal/reader"
	"github.com/nrynss/sagabreaker/internal/store"
)

func terminal(kind string) bool { return kind == "complete" || kind == "failed" }

func publish(b *stream.Broker, ref string, d store.QuestionDelta) {
	b.Publish(ref, stream.Event{Name: d.Kind, Data: d, Terminal: terminal(d.Kind)})
}

func (h *QuestionAPI) events(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	q, who, err := h.get(w, r)
	if err != nil {
		fail(w, err)
		return
	}
	v, err := h.reader.Open(r.Context(), who, q.Input.SessionID)
	if err != nil {
		fail(w, err)
		return
	}
	defer v.Close()
	if v.Scope().Revision != q.Input.ScopeRevision || v.Scope().WorkID != q.Input.WorkID {
		fail(w, store.ErrNotFound)
		return
	}
	detach := context.AfterFunc(h.ctx, v.Close)
	defer detach()
	b := h.broker
	if terminal(q.State) {
		// A restarted broker has no retained terminal. Seed an isolated stream
		// without duplicating the terminal for any still-connected listeners.
		b = stream.New(stream.Config{Retain: time.Minute, Replay: 1})
		publish(b, q.ID, store.QuestionDelta{Revision: q.Revision, Kind: q.State, Suggestions: q.Suggestions})
	}
	b.ServeTopicSnapshot(scopedWriter{w, v}, r.WithContext(v.Context()), q.ID)
}

// Re-check the durable generation even when consuming already buffered frames.
type scopedWriter struct {
	http.ResponseWriter
	view *reader.View
}

func (w scopedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w scopedWriter) Write(data []byte) (int, error) {
	if err := w.view.Check(); err != nil {
		return 0, err
	}
	n, err := w.ResponseWriter.Write(data)
	// Keel sends a frame per write. A live subscription remains open after a
	// terminal publish, unlike a late subscription. End it after this frame
	// so both clients receive the terminal flush and EOF without a heartbeat.
	if err == nil && (bytes.HasPrefix(data, []byte("event: complete\n")) || bytes.HasPrefix(data, []byte("event: failed\n"))) {
		w.view.Close()
	}
	return n, err
}
