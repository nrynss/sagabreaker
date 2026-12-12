package savant

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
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
}
