package prompts

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

// AskPart and AskCombine answer a question about a text that needs several
// calls: one per part, then one that picks from the checked passages.
//
//go:embed ask_part.md
var AskPart string

//go:embed ask_combine.md
var AskCombine string

// OverviewCombine joins the checked overviews of the parts of a long text.
//
//go:embed overview_combine.md
var OverviewCombine string

// OverviewCombineVersion versions the prompt for stage cache keys.
var OverviewCombineVersion = "overview-combine-v" + func() string {
	sum := sha256.Sum256([]byte(OverviewCombine))
	return hex.EncodeToString(sum[:])[:12]
}()
