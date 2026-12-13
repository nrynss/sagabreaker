package prompts

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

// Recap is the instruction for the spoiler-safe Previously-on recap stage.
//
//go:embed recap.md
var Recap string

// RecapVersion versions the recap prompt for stage cache keys. It is
// derived from a hash of the recap.md text, so any edit to the prompt
// busts cached stage results automatically.
var RecapVersion = "recap-v" + func() string {
	sum := sha256.Sum256([]byte(Recap))
	return hex.EncodeToString(sum[:])[:12]
}()
