package savant

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

// The web app mirrors this table (web/src/lib/ingest/client.test.ts).
func TestEstimateMatchesSharedCases(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/tokens/estimate_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Latin int `json:"latin_bytes_per_token"`
		Other int `json:"other_bytes_per_token"`
		Cases []struct {
			Name       string
			Text       string
			LatinBytes int `json:"latin_bytes"`
			OtherBytes int `json:"other_bytes"`
			Tokens     int
		}
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if f.Latin != LatinBytesPerToken || f.Other != OtherBytesPerToken || len(f.Cases) < 5 {
		t.Fatalf("ratios drifted from shared cases: %+v", f)
	}
	for _, c := range f.Cases {
		l, o := ScriptBytes(c.Text)
		if l != c.LatinBytes || o != c.OtherBytes || EstimateTokens(l, o) != c.Tokens {
			t.Errorf("%s: got %d/%d/%d", c.Name, l, o, EstimateTokens(l, o))
		}
	}
}

func TestBibleSizedRequestFitsButCostStaysConservative(t *testing.T) {
	req := extraction()
	// 4.34M bytes of English: the King James Bible's size.
	req.Source = strings.Repeat("And God said, Let there be light.\n", 4_336_576/34)
	b, err := Estimate(req)
	if err != nil {
		t.Fatal(err)
	}
	if b.InputUpperBound != b.RequestBytes+1024 {
		t.Fatalf("cost bound must stay one token per byte: %+v", b)
	}
	if b.InputUpperBound <= ContextTokens {
		t.Fatalf("test needs a request whose byte bound exceeds the window: %+v", b)
	}
	if b.EstimatedInputTokens < b.RequestBytes/LatinBytesPerToken || b.EstimatedInputTokens > 1_600_000 {
		t.Fatalf("estimate: %+v", b)
	}
}

func TestFitBoundaries(t *testing.T) {
	// Two-byte Cyrillic letters cost one estimated token per byte, so the
	// window boundary is reachable below the 8 MiB body cap.
	with := func(n int) (Budget, error) {
		r := extraction()
		r.Source = strings.Repeat("я", n)
		return Estimate(r)
	}
	lo, hi := 1, 2_000_000 // lo fits, hi does not
	if _, err := with(lo); err != nil {
		t.Fatal(err)
	}
	if _, err := with(hi); !errors.Is(err, ErrOversize) {
		t.Fatalf("got %v", err)
	}
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		if _, err := with(mid); err == nil {
			lo = mid
		} else {
			hi = mid
		}
	}
	fit, err := with(lo)
	if err != nil {
		t.Fatal(err)
	}
	if fit.EstimatedInputTokens+fit.OutputLimit > ContextTokens {
		t.Fatalf("accepted a request past the window: %+v", fit)
	}
	// The next letter (two more bytes and estimated tokens) is refused.
	if _, err := with(lo + 1); !errors.Is(err, ErrOversize) || ContextTokens-(fit.EstimatedInputTokens+fit.OutputLimit) >= 2 {
		t.Fatalf("boundary not tight: %v %+v", err, fit)
	}
}

func TestNonLatinIsCountedCautiously(t *testing.T) {
	latin, cyr := extraction(), extraction()
	latin.Source = strings.Repeat("a", 3_000_000)
	cyr.Source = strings.Repeat("я", 1_500_000) // also 3,000,000 bytes
	bl, err := Estimate(latin)
	if err != nil {
		t.Fatal(err)
	}
	bc, err := Estimate(cyr)
	if err != nil {
		t.Fatal(err)
	}
	if bc.EstimatedInputTokens < 2*bl.EstimatedInputTokens {
		t.Fatalf("non-Latin text must cost more tokens per byte: latin %d, cyrillic %d", bl.EstimatedInputTokens, bc.EstimatedInputTokens)
	}
	// 4M bytes of Cyrillic would be fine as Latin (1.3M) but not here.
	cyr.Source = strings.Repeat("я", 2_100_000)
	if _, err := Estimate(cyr); !errors.Is(err, ErrOversize) {
		t.Fatalf("got %v", err)
	}
}

func TestBodyCapStillApplies(t *testing.T) {
	r := extraction()
	r.Source = strings.Repeat("a", MaxRequestBytes)
	if _, err := Estimate(r); !errors.Is(err, ErrOversize) {
		t.Fatalf("got %v", err)
	}
}

func TestProviderTooLongIsDistinct(t *testing.T) {
	c := &Client{transport: transport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 413, Header: http.Header{"Content-Type": {"application/json"}}, Body: http.NoBody, Request: r}, nil
	})}
	_, err := c.Do(t.Context(), extraction(), nil)
	if !errors.Is(err, ErrTooLong) || errors.Is(err, ErrFailed) || errors.Is(err, ErrOversize) {
		t.Fatalf("got %v", err)
	}
	for _, e := range []error{ErrTooLong, ErrOversize} {
		if m := ReaderMessage(e); !strings.Contains(m, "may be too long") || !strings.Contains(m, "Nothing was cut") || strings.Contains(m, "This book is too long") {
			t.Fatalf("message %q", m)
		}
	}
	if ReaderMessage(ErrFailed) != "" {
		t.Fatal("unrelated error got a too-long message")
	}
}

// ScriptBytes has an ASCII fast path; it must agree with a plain rune loop,
// invalid bytes included.
func TestScriptBytesFastPathMatchesRuneLoop(t *testing.T) {
	reference := func(s string) (latin, other int) {
		for _, r := range s {
			n := utf8.RuneLen(r)
			if n < 0 {
				n = 3
			}
			if isLatin(r) {
				latin += n
			} else {
				other += n
			}
		}
		return latin, other
	}
	for _, s := range []string{
		"", "plain ascii 1998", "café “quoted”", "Война 1812", "\xff\xfe broken \xc3", "emoji \U0001F30A 7",
		strings.Repeat("Ab1 é中", 50),
	} {
		l, o := ScriptBytes(s)
		rl, ro := reference(s)
		if l != rl || o != ro {
			t.Errorf("%q: got %d/%d, want %d/%d", s, l, o, rl, ro)
		}
	}
}
