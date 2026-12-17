package savant

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// This test deliberately bypasses normal admission to test an operator's
// account. Require explicit opt-in before even reading the key.
func TestLiveModelAndCache(t *testing.T) {
	if os.Getenv("SAGABREAKER_LIVE_CHECK") != "two-paid-requests" {
		t.Skip("offline by default")
	}
	key := os.Getenv("SUBQ_API_KEY")
	if key == "" {
		t.Fatal("SUBQ_API_KEY is required for this opt-in check")
	}
	client, err := New(Config{APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint+"models", nil)
	if err != nil {
		t.Fatal("could not construct models request")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.transport.RoundTrip(req)
	if err != nil {
		t.Fatal("model lookup failed")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	var list struct{ Data []struct{ ID string } }
	if err != nil || resp.StatusCode != 200 || json.Unmarshal(raw, &list) != nil {
		t.Fatalf("invalid models response, HTTP %d", resp.StatusCode)
	}
	found := false
	for _, item := range list.Data {
		if item.ID == Model {
			found = true
		}
	}
	if !found {
		t.Fatal("account does not advertise " + Model)
	}
	r := extraction()
	r.Source = strings.Repeat("Wren arrived at the ferry office. The river rose.\n", 256)
	r.Task = "Return the visitor's name as the name field."
	r.CacheKey = "sagabreaker-synthetic-check-v1"
	r.MaxOutputTokens = 1024
	for i := 1; i <= 2; i++ {
		got, err := client.Do(ctx, r, nil)
		if err != nil {
			t.Fatalf("probe %d, HTTP %d: %v", i, got.HTTPStatus, err)
		}
		t.Logf("probe %d: input=%d cached=%d output=%d reasoning=%d total=%d", i, got.Usage.Input, got.Usage.CachedInput, got.Usage.Output, got.Usage.Reasoning, got.Usage.Total)
	}
	// The large-prefix pair is opt-in separately from the two probes above:
	// it is far more input, and both calls stay paid. See docs/provider.md.
	size := os.Getenv("SAGABREAKER_LIVE_CACHE_TOKENS")
	if size == "" {
		return
	}
	target, err := strconv.Atoi(size)
	if err != nil || target < 100_000 || target > 3_000_000 {
		t.Fatalf("SAGABREAKER_LIVE_CACHE_TOKENS must be an integer from 100000 to 3000000, got %q", size)
	}
	large := extraction()
	large.Task = "Return the visitor's name as the name field."
	large.CacheKey = "sagabreaker-synthetic-check-v1"
	large.MaxOutputTokens = 1024
	large.Source = sourceOfEstimatedTokens(t, large, target)
	budget, err := Estimate(large)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("large source: bytes=%d estimated_input_tokens=%d", len(large.Source), budget.EstimatedInputTokens)
	largeCtx, cancelLarge := context.WithTimeout(t.Context(), 30*time.Minute)
	defer cancelLarge()
	for i := 1; i <= 2; i++ {
		got, err := client.Do(largeCtx, large, nil)
		if err != nil {
			t.Fatalf("large probe %d, HTTP %d: %v", i, got.HTTPStatus, err)
		}
		t.Logf("large probe %d: input=%d cached=%d output=%d reasoning=%d total=%d", i, got.Usage.Input, got.Usage.CachedInput, got.Usage.Output, got.Usage.Reasoning, got.Usage.Total)
		// Give the provider time to commit the prefix before the repeat.
		if i == 1 {
			time.Sleep(5 * time.Second)
		}
	}
}

// sourceOfEstimatedTokens repeats one sentence until Estimate (the same
// number admission uses) reaches target. The probe is sized by the estimate,
// not by an assumed bytes-per-token ratio.
func sourceOfEstimatedTokens(t *testing.T, base Request, target int) string {
	t.Helper()
	line := "Wren arrived at the ferry office. The river rose.\n"
	repeats := target * LatinBytesPerToken / len(line)
	for range 4 {
		base.Source = strings.Repeat(line, repeats)
		budget, err := Estimate(base)
		if err != nil {
			t.Fatal(err)
		}
		if budget.EstimatedInputTokens >= target {
			return base.Source
		}
		repeats = repeats*target/max(budget.EstimatedInputTokens, 1) + 1
	}
	t.Fatalf("could not size the source to %d estimated tokens", target)
	return ""
}
