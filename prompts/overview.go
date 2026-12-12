package prompts

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

// Overview is the extraction instruction for the bounded overview stage.
//
//go:embed overview.md
var Overview string

// OverviewVersion versions the overview prompt for stage cache keys. It
// is derived from a hash of the overview.md text, so any edit to the
// prompt busts cached stage results automatically.
var OverviewVersion = "overview-v" + func() string {
	sum := sha256.Sum256([]byte(Overview))
	return hex.EncodeToString(sum[:])[:12]
}()
