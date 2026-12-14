package savant

import (
	"errors"
	"unicode/utf8"
)

// Two different questions need two different numbers, and they must not be
// mixed up.
//
//   - Cost reservation (Budget.InputUpperBound) is a hard upper bound: one
//     token per encoded request byte plus framing. A token never spans less
//     than one byte, so the bound cannot be exceeded and a hold never
//     under-reserves.
//   - Fit (Budget.EstimatedInputTokens) asks whether the request is likely to
//     sit inside the 4M-token window. A byte bound would call the 4.3 MB King
//     James Bible oversize when it is roughly a million tokens, so this is a
//     calibrated estimate with a deliberate margin.
//
// Calibration comes from live Savant input counts for English prose
// (docs/operations.md, T9.3): Alice 3.66, Dracula 3.82 and Frankenstein 4.14
// bytes per token. Latin-script text is therefore counted at 3.0 bytes per
// token, which is at least 18% (3.66 / 3.0 = 1.22) more tokens than the worst
// measurement. That also leaves room for verse numbers, punctuation and other
// text that tokenizes denser than prose. Text outside Latin script has no
// measurement and tokenizers spend far more tokens per byte on it (a
// two-byte Cyrillic or Greek letter, or a three-byte CJK character, is often
// one token or more), so it is counted at the conservative 1 byte per token.
// ASCII digits are counted the same way: a tokenizer splits long digit runs
// into very short pieces, so a table of figures can approach one token per
// byte. The "other" count below therefore means "non-Latin script or ASCII
// digit". Remaining limit: other dense ASCII, such as base64 or hex blobs,
// can also tokenize near one token per byte and is still counted at 3 bytes
// per token, because telling it apart from prose is guesswork this estimate
// does not attempt. The 18% margin does not cover a book made mostly of it.
// Both ratios are mirrored by web/src/lib/ingest/client.ts and pinned to the
// shared cases in testdata/tokens/estimate_cases.json.
const (
	LatinBytesPerToken = 3
	OtherBytesPerToken = 1
	// FramingTokens covers the wrapper fields and instructions' framing.
	FramingTokens = 1024
)

// ErrTooLong is returned on an HTTP 413 after the local estimate allowed the
// request. A 413 is also what a proxy or gateway in front of the provider
// sends for an oversized body, so it does not prove the provider's window was
// the cause; the reader message is worded to match. The request still
// reached the network, so its charge stays pending and is never replayed
// (analysis.Admission). SubQ's published documentation
// (docs.subq.ai FAQ, rate limits and Responses API pages) names no error code
// or status for this case, so only the generic HTTP 413 Payload Too Large is
// recognised and every other rejection stays ErrFailed.
var ErrTooLong = errors.New("savant: provider rejected the request as too long")

// isLatin is the "mostly Latin script" classifier shared with the web app:
// Basic Latin through Latin Extended-B, Latin Extended Additional and general
// punctuation (curly quotes, dashes), except ASCII digits, which are counted
// at one byte per token.
func isLatin(r rune) bool {
	if r >= '0' && r <= '9' {
		return false
	}
	return r <= 0x24F || (r >= 0x1E00 && r <= 0x1EFF) || (r >= 0x2000 && r <= 0x206F)
}

// ScriptBytes splits the UTF-8 length of s into Latin-script bytes (counted
// at 3 per token) and other bytes: non-Latin script and ASCII digits.
func ScriptBytes(s string) (latin, other int) {
	for i := 0; i < len(s); {
		if c := s[i]; c < utf8.RuneSelf {
			// ASCII fast path: a book is mostly ASCII and this runs on
			// every open of a work.
			if isLatin(rune(c)) {
				latin++
			} else {
				other++
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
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

// EstimateTokens is the fit estimate for text of the given byte counts,
// without framing.
func EstimateTokens(latinBytes, otherBytes int) int {
	return (latinBytes+LatinBytesPerToken-1)/LatinBytesPerToken + (otherBytes+OtherBytesPerToken-1)/OtherBytesPerToken
}

// ReaderMessage is the text a reader sees when a request is refused as too
// large, by the local estimate or by a 413. It says "may be", because a 413
// can come from a proxy as well as from Savant. It returns "" for any other
// error.
func ReaderMessage(err error) string {
	if errors.Is(err, ErrOversize) || errors.Is(err, ErrTooLong) {
		return "The request was refused as too large. This book may be too long to read in one go: Savant reads up to about 4 million tokens at once, and the text, the question and the reply have to fit. Nothing was cut."
	}
	return ""
}
