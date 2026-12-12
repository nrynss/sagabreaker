package prompts

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

// Scenes is the extraction instruction for the bounded scenes stage
// (ordered scenes, participation roles and relationship changes).
//
//go:embed scenes.md
var Scenes string

// ScenesVersion versions the scenes prompt for stage cache keys. It
// is derived from a hash of the scenes.md text, so any edit to the
// prompt busts cached stage results automatically.
var ScenesVersion = "scenes-v" + func() string {
	sum := sha256.Sum256([]byte(Scenes))
	return hex.EncodeToString(sum[:])[:12]
}()
