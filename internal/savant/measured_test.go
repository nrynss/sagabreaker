package savant

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"testing"
)

func TestMahabharataFitsOneCall(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/stories/mahabharata.txt")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	edition := hex.EncodeToString(sum[:])
	if m := measured[edition]; m.bytes != len(raw) {
		t.Fatal("the measured count is not for the checked-in edition")
	}
	req := Request{Instructions: "Answer.", Edition: edition, Source: string(raw), Task: "Who?", CacheKey: "k", MaxOutputTokens: 32768}
	b, err := Estimate(req)
	if err != nil {
		t.Fatal(err)
	}
	if b.EstimatedInputTokens < 3_627_709 || b.EstimatedInputTokens+b.OutputLimit > ContextTokens {
		t.Fatalf("estimate %d", b.EstimatedInputTokens)
	}
	// The same text without a measurement keeps the cautious estimate.
	req.Edition = "unknown"
	if _, err := Estimate(req); !errors.Is(err, ErrOversize) {
		t.Fatalf("unmeasured: %v", err)
	}
}
