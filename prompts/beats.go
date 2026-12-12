package prompts

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

// Beats is the extraction instruction for the bounded detail (beats)
// stage.
//
//go:embed beats.md
var Beats string

// BeatsVersion versions the beats prompt for stage cache keys. It is
// derived from a hash of the beats.md text, so any edit to the prompt
// busts cached stage results automatically.
var BeatsVersion = "beats-v" + func() string {
	sum := sha256.Sum256([]byte(Beats))
	return hex.EncodeToString(sum[:])[:12]
}()
