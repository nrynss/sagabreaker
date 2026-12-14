package savant

// measurement is what Savant itself counted for one whole edition.
type measurement struct{ bytes, tokens int }

// measured holds live counts for editions whose margin matters, by edition
// hash. The general estimate is deliberately cautious and would call the
// Mahabharata 4.7M tokens, too long for the window it fits in.
//
// The count covers the whole request of docs/evaluation.md ("The full
// Mahabharata, live"), so it slightly overstates the text alone.
var measured = map[string]measurement{
	"b5530d607c0f9248636bc9542cf2d9277c21d09c8e59cd1b30f8f8df83141a46": {14_110_471, 3_627_709},
}

// MeasuredTokens returns Savant's own count for a whole edition, if known.
func MeasuredTokens(edition string) (int, bool) {
	m, ok := measured[edition]
	return m.tokens, ok
}

// EstimateText is the fit estimate for text from the given edition. A measured
// edition is counted at its own ratio plus 2%, any other by EstimateTokens.
func EstimateText(edition, text string) int {
	if m, ok := measured[edition]; ok {
		return int(int64(len(text))*int64(m.tokens)*102/(int64(m.bytes)*100)) + 1
	}
	return EstimateTokens(ScriptBytes(text))
}
