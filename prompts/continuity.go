package prompts

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

// Continuity is the extraction instruction for the optional continuity
// audit stage (possible contradictions with two passages and
// alternative readings).
//
//go:embed continuity.md
var Continuity string

// ContinuityVersion versions the continuity prompt for stage cache
// keys. It is derived from a hash of the continuity.md text, so any
// edit to the prompt busts cached stage results automatically.
var ContinuityVersion = "continuity-v" + func() string {
	sum := sha256.Sum256([]byte(Continuity))
	return hex.EncodeToString(sum[:])[:12]
}()
