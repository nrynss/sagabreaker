package analysis

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

type droppedBody struct{ io.Reader }

func (b droppedBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}
func (droppedBody) Close() error { return nil }

// A stream that breaks off has no usage, so its charge stays pending and the
// stage uncertain. The clean-close case also matches ErrIncomplete, which
// must not start the shrink retry meant for confirmed, billed truncation.
func TestBrokenExtractionStreamStaysUncertain(t *testing.T) {
	partial := `data: {"type":"response.created","response":{"id":"resp_local","status":"in_progress"}}` + "\n\n" +
		`data: {"type":"response.output_text.delta","delta":"{\"name\":\"private"}` + "\n\n"
	for name, body := range map[string]io.ReadCloser{
		"disconnect":   droppedBody{strings.NewReader(partial)},
		"clean close":  io.NopCloser(strings.NewReader(partial)),
		"before bytes": droppedBody{strings.NewReader("")},
	} {
		t.Run(name, func(t *testing.T) {
			var logged bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
			defer slog.SetDefault(previous)

			ctx := t.Context()
			ft := &fakeTransport{handler: func(int, *http.Request, []byte) (*http.Response, error) {
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_local"}}, Body: body}, nil
			}}
			h := newHarness(t, ft)
			scope, analysisID := h.book(t, "alice")
			spec := specFor(scope, analysisID, "FULLSOURCE broken stream")
			spec.RangeHi = spec.RangeLo + 8

			if out, err := h.st.Run(ctx, spec); !errors.Is(err, ErrUncertain) || !errors.Is(err, savant.ErrTransport) || out.Projection != nil {
				t.Fatal(err)
			}
			list, err := h.st.Uncertain(ctx, "alice")
			if err != nil || len(list) != 1 {
				t.Fatal(list, err)
			}
			charge, err := h.db.Charge(ctx, list[0].CallID)
			if err != nil || charge.Actual != nil || charge.Usage != nil || charge.RequestID != "req_local" || charge.HTTPStatus != 200 {
				t.Fatalf("%+v %v", charge, err)
			}
			row, err := h.db.StageJobByID(ctx, "alice", list[0].JobID)
			if err != nil || row.Status != store.StageUncertain || len(row.Validated) != 0 {
				t.Fatalf("%+v %v", row, err)
			}
			for _, text := range []string{row.Error, logged.String()} {
				if !strings.Contains(text, "phase=mid_stream") || !strings.Contains(text, "request_id=req_local") || strings.Contains(text, "private") || strings.Contains(text, "FULLSOURCE") {
					t.Fatalf("diagnosis: %q", text)
				}
			}
			if !strings.Contains(logged.String(), list[0].CallID) {
				t.Fatal("log does not name the billing reference")
			}
			if _, err := h.st.Run(ctx, spec); !errors.Is(err, ErrUncertain) {
				t.Fatal(err)
			}
			if ft.count() != 1 {
				t.Fatalf("replayed: %d calls", ft.count())
			}
		})
	}
}
