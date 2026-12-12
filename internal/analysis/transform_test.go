package analysis

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// Transform maps raw provider output to published bytes in publish for
// every caller; committed projections carry the transformed form.
func TestTransformAppliedOnPublishAndCacheHit(t *testing.T) {
	ctx := t.Context()
	ft := &fakeTransport{}
	h := newHarness(t, ft)
	scope, analysis1 := h.book(t, "alice")
	analysis2, err := h.db.CreateAnalysis(ctx, "alice", scope.WorkID)
	if err != nil {
		t.Fatal(err)
	}
	src := "FULLSOURCE transform me"
	transform := func(raw json.RawMessage) (json.RawMessage, error) {
		if strings.Contains(string(raw), `"Published"`) {
			return raw, nil // already transformed (recovery/cache path)
		}
		return json.RawMessage(strings.Replace(string(raw), `"Wren"`, `"Published"`, 1)), nil
	}
	validate := func(raw json.RawMessage) error {
		if !strings.Contains(string(raw), `"Published"`) {
			return errors.New("not published form")
		}
		return nil
	}
	spec1 := specFor(scope, analysis1, src)
	spec1.Transform = transform
	spec1.Validate = validate
	out1, err := h.st.Run(ctx, spec1)
	if err != nil {
		t.Fatal(err)
	}
	if string(out1.Projection) != `{"name":"Published"}` {
		t.Fatalf("maker projection = %s, want transformed", out1.Projection)
	}
	snap1, err := h.db.Snapshot(ctx, "alice", analysis1)
	if err != nil || len(snap1.Stages) != 1 || string(snap1.Stages[0].Projection) != `{"name":"Published"}` {
		t.Fatal("committed projection not transformed", snap1, err)
	}

	// Cache-hit caller (second analysis, same owner/key): its own
	// Transform+Validate run in publish over the maker's payload.
	spec2 := specFor(scope, analysis2, src)
	spec2.Transform = transform
	spec2.Validate = validate
	out2, err := h.st.Run(ctx, spec2)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 1 {
		t.Fatalf("provider calls = %d, want coalesced maker", ft.count())
	}
	if string(out2.Projection) != `{"name":"Published"}` {
		t.Fatal("cache-hit caller did not publish transformed form", out2)
	}

	// Replay of the first analysis returns the committed transformed
	// projection with no provider call.
	spec1b := specFor(scope, analysis1, src)
	spec1b.Transform = transform
	spec1b.Validate = validate
	out1b, err := h.st.Run(ctx, spec1b)
	if err != nil {
		t.Fatal(err)
	}
	if ft.count() != 1 || string(out1b.Projection) != `{"name":"Published"}` ||
		out1b.Revision != out1.Revision || out1b.JobID != out1.JobID {
		t.Fatal("transformed replay changed result", out1b, ft.count())
	}
	if _, err := h.db.Call(ctx, "alice", out1.ChargeRef); err != nil && out1.ChargeRef != "" {
		t.Fatal(err)
	}
}
