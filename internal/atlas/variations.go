package atlas

import (
	"context"
	"fmt"

	"github.com/nrynss/sagabreaker/internal/analysis"
)

// partVariation is one optional request variation tried for a stage read in
// parts (#150 retry chain, T9.34). The zero value is the default request.
type partVariation struct {
	QuoteRuleRestated bool
	MaxItems          int
}

func (v partVariation) options() detailOptions {
	return detailOptions{quoteRuleRestated: v.QuoteRuleRestated, maxItems: v.MaxItems}
}

// partVariations lists the variations tried, in order, for a part stage.
// The first entry is always the default request. The table is data so another
// stage can add its own list later; a stage without an entry tries only the
// default.
var partVariations = map[string][]partVariation{
	BeatsPartStage: {
		{},
		{QuoteRuleRestated: true, MaxItems: 20},
		{QuoteRuleRestated: true, MaxItems: 10},
	},
}

func variationsFor(stage string) []partVariation {
	if list, ok := partVariations[stage]; ok {
		return list
	}
	return []partVariation{{}}
}

// variationKey scopes a variation marker to the work's current operator epoch,
// so a deliberate reset makes older failed rows stop matching without deleting
// any stage row, saved reply or billing record. At epoch 0 the bare marker is
// kept (the default is "", as rows written before variations existed).
func variationKey(marker string, epoch int64) string {
	if epoch == 0 {
		return marker
	}
	if marker == "" {
		marker = "default"
	}
	return fmt.Sprintf("%s#%d", marker, epoch)
}

// partAvailability is the preflight decision for one part: the absolute index
// of the variation spec to try, and whether a committed result already exists
// and only needs replaying. index -1 means every variation is recorded as
// failed for this edition and prompt version.
type partAvailability struct {
	index     int
	committed bool
}

// choosePartAttempt picks the first variation from start that is committed
// anywhere (to replay) or has never failed for this edition and prompt
// version (to dispatch). It never chooses an identical request that already
// failed.
func (s *Service) choosePartAttempt(ctx context.Context, specs []analysis.Spec, start int, workID string, epoch int64) (partAvailability, error) {
	keys := make([]string, len(specs))
	for i := start; i < len(specs); i++ {
		key, err := s.stages.StageKey(ctx, specs[i])
		if err != nil {
			return partAvailability{index: -1}, err
		}
		keys[i] = key
	}
	for i := start; i < len(specs); i++ {
		committed, err := s.db.StageKeyCommitted(ctx, keys[i])
		if err != nil {
			return partAvailability{index: -1}, err
		}
		if committed {
			return partAvailability{index: i, committed: true}, nil
		}
	}
	for i := start; i < len(specs); i++ {
		failed, err := s.db.StageVariationFailed(ctx, workID, specs[i].Stage, specs[i].StageVersion,
			specs[i].PromptVersion, specs[i].RangeLo, specs[i].RangeHi,
			variationKey(specs[i].Variation, epoch))
		if err != nil {
			return partAvailability{index: -1}, err
		}
		if !failed {
			return partAvailability{index: i}, nil
		}
	}
	return partAvailability{index: -1}, nil
}
