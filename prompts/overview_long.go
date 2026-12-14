package prompts

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

// OverviewLong is the overview instruction for very long texts.
//
//go:embed overview_long.md
var OverviewLong string

// OverviewLongVersion changes with the prompt, as OverviewVersion does.
var OverviewLongVersion = "overview-long-v" + func() string {
	sum := sha256.Sum256([]byte(OverviewLong))
	return hex.EncodeToString(sum[:])[:12]
}()
