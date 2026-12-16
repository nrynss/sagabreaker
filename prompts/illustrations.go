package prompts

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

// Illustrations is the extraction instruction for the illustrations stage:
// SVG scene drawings per chapter/part and character portraits, each with a
// verbatim quote.
//
//go:embed illustrations.md
var Illustrations string

// IllustrationsVersion versions the illustrations prompt for stage cache
// keys. It is derived from a hash of illustrations.md, so any edit busts
// cached stage results automatically.
var IllustrationsVersion = "illustrations-v" + func() string {
	sum := sha256.Sum256([]byte(Illustrations))
	return hex.EncodeToString(sum[:])[:12]
}()
