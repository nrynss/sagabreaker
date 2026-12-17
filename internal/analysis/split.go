package analysis

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/nrynss/keel/id"
	"github.com/nrynss/sagabreaker/internal/ingest"
	"github.com/nrynss/sagabreaker/internal/savant"
	"github.com/nrynss/sagabreaker/internal/store"
)

const (
	// DefaultPartTokens keeps a part well below the 4M window, which leaves
	// room for reasoning and output and stays near the request byte limit.
	DefaultPartTokens = 2_000_000
	MaxParts          = 4
	// FinalInputBytes bounds the source of the final call that combines the
	// verified results of all parts. It only sizes the cost hold.
	FinalInputBytes = 1 << 20

	// OverviewPartStage is the stage of one part of an overview that needed
	// several calls. PartsSuffix marks the stage version of the overview that
	// combines them.
	OverviewPartStage = "overview_part"
	PartsSuffix       = "-parts"
)

// SplitPolicy decides when a text is read in several calls. Reading everything
// at once is the point of using Savant, so a split is only a fallback.
type SplitPolicy struct {
	// CallTokens lowers the size at which a request is split. Zero means only
	// the provider's own window and the request byte limit.
	CallTokens int
	// PartTokens is the estimated source size aimed at for one part. Zero
	// means DefaultPartTokens.
	PartTokens int
	// Overviews also reads an overview in parts. It is off in the app: two
	// live runs left three of six part calls unfinished at their time limit,
	// and the call that joins the parts has never run live (T9.15).
	Overviews bool
}

func (p SplitPolicy) partTokens() int {
	if p.PartTokens > 0 {
		return p.PartTokens
	}
	return DefaultPartTokens
}

// Fits reports whether one call can carry the request. Any error other than
// size is returned.
func (p SplitPolicy) Fits(req savant.Request) (bool, error) {
	bound, err := savant.Estimate(req)
	if errors.Is(err, savant.ErrOversize) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return p.CallTokens <= 0 || bound.EstimatedInputTokens <= p.CallTokens, nil
}

// Span is an inclusive range of chapter numbers.
type Span struct {
	From int `json:"from"`
	To   int `json:"to"`
}

// Plan cuts consecutive chapters into the fewest parts, two to MaxParts, that
// each stay within PartTokens, as evenly as possible. tokens holds the
// estimate of each chapter. For a given number of parts, cuts between volumes
// are preferred to cuts inside one. A single chapter larger than the target is
// read alone; whether it can be sent at all is decided by Fits. The result
// depends only on its inputs, so a retry finds the finished parts again.
func (p SplitPolicy) Plan(chapters []ingest.Chapter, tokens []int) ([]Span, error) {
	if len(chapters) == 0 || len(chapters) != len(tokens) {
		return nil, savant.ErrInvalid
	}
	target := max(p.partTokens(), slices.Max(tokens))
	var volumes [][2]int
	for i := range chapters {
		if i > 0 && chapters[i].Volume == chapters[i-1].Volume {
			volumes[len(volumes)-1][1] = i
		} else {
			volumes = append(volumes, [2]int{i, i})
		}
	}
	single := make([][2]int, len(chapters))
	for i := range chapters {
		single[i] = [2]int{i, i}
	}
	for parts := 2; parts <= MaxParts; parts++ {
		for _, units := range [][][2]int{volumes, single} {
			if cut := balance(units, tokens, parts, target); cut != nil {
				out := make([]Span, len(cut))
				for i, c := range cut {
					out[i] = Span{From: chapters[c[0]].Ordinal, To: chapters[c[1]].Ordinal}
				}
				return out, nil
			}
		}
	}
	return nil, savant.ErrOversize
}

// balance groups units into exactly parts groups whose largest is as small as
// possible, or returns nil when that largest would exceed target.
func balance(units [][2]int, tokens []int, parts, target int) [][2]int {
	if len(units) < parts {
		return nil
	}
	size := make([]int, len(units))
	low, high := 0, 0
	for i, u := range units {
		for _, n := range tokens[u[0] : u[1]+1] {
			size[i] += n
		}
		low = max(low, size[i])
		high += size[i]
	}
	if low > target {
		return nil
	}
	group := func(limit int) [][2]int {
		var out [][2]int
		sum := 0
		for i, u := range units {
			// Leave at least one unit for every part still to come.
			if i == 0 || sum+size[i] > limit || len(units)-i <= parts-len(out) && len(out) < parts {
				out = append(out, u)
				sum = 0
			}
			sum += size[i]
			out[len(out)-1][1] = u[1]
		}
		return out
	}
	for low < high {
		mid := low + (high-low)/2
		if len(group(mid)) <= parts {
			high = mid
		} else {
			low = mid + 1
		}
	}
	if low > target {
		return nil
	}
	out := group(low)
	if len(out) != parts {
		return nil
	}
	return out
}

// Split returns the configured policy.
func (a *Admission) Split() SplitPolicy {
	if a == nil {
		return SplitPolicy{}
	}
	return a.split
}

// Hold reserves the cost of several calls in one step, so a split read never
// starts unless all of it is affordable. Pass each returned reference as
// Billing.Hold of its call, which swaps the hold for that call's own
// reservation. Release the references afterwards; used ones are ignored.
func (a *Admission) Hold(ctx context.Context, b store.Billing, bounds []savant.Budget) ([]string, error) {
	refs := make([]string, len(bounds))
	for i := range refs {
		ref, err := id.New()
		if err != nil {
			return nil, err
		}
		refs[i] = store.HoldPrefix + ref
	}
	if err := a.db.ReserveHolds(ctx, b, refs, a.limits, a.rates, bounds); err != nil {
		return nil, err
	}
	return refs, nil
}

// Release gives back unused holds, even after the caller was cancelled.
func (a *Admission) Release(ctx context.Context, refs []string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = a.db.ReleaseHolds(cleanup, refs)
}

// FinalBudget is the hold for the call that combines the parts.
func FinalBudget(output int) savant.Budget {
	return savant.Budget{InputUpperBound: FinalInputBytes, OutputLimit: output}
}

// Split returns the policy of the shared admission.
func (s *Stages) Split() SplitPolicy { return s.admission.Split() }

// Fits reports whether a stage can be sent as one call.
func (s *Stages) Fits(spec Spec) (bool, error) {
	req, err := spec.request()
	if err != nil {
		return false, err
	}
	return s.Split().Fits(req)
}

// request mirrors the provider request built by make, for size checks.
func (spec Spec) request() (savant.Request, error) {
	spec, err := spec.normalize()
	if err != nil {
		return savant.Request{}, err
	}
	return savant.Request{
		Instructions: spec.Instructions, Edition: spec.Edition, Source: spec.Source,
		Task: spec.TaskText + spec.RegistryHash, CacheKey: "size", MaxOutputTokens: spec.MaxOutputTokens,
		Schema: spec.Schema, ReasoningEffort: spec.ReasoningEffort,
	}, nil
}

// HoldStages reserves the cost of the given stages plus one final call, and
// assigns each hold to its spec. Stages that already have a stored result cost
// nothing and are left out; when all do, nothing is held. The returned hold is
// for the final stage. Call release when the work ends.
func (s *Stages) HoldStages(ctx context.Context, specs []Spec, finalOutput int) (final string, release func(), err error) {
	finalBudget := FinalBudget(finalOutput)
	final, _, release, err = s.hold(ctx, specs, &finalBudget)
	return final, release, err
}

// HoldParts reserves the cost of the given stages in one step, with no final
// call, and reports how many of them still needed work. Stages that already
// have a stored result cost nothing and are left out. Call release when the
// work ends.
func (s *Stages) HoldParts(ctx context.Context, specs []Spec) (waiting int, release func(), err error) {
	_, waiting, release, err = s.hold(ctx, specs, nil)
	return waiting, release, err
}

// hold is the shared reservation: one hold per stage that still needs work,
// plus the final call's hold when final is not nil.
func (s *Stages) hold(ctx context.Context, specs []Spec, final *savant.Budget) (finalRef string, waiting int, release func(), err error) {
	release = func() {}
	if s.admission == nil || len(specs) == 0 {
		return "", 0, release, nil
	}
	var bounds []savant.Budget
	var at []int
	var rows []string
	first := specs[0]
	// A part that cannot start is recorded as failed, like any refused stage,
	// so readers are not left waiting for it.
	refuse := func(cause error) {
		for _, row := range rows {
			s.markFailed(ctx, first.Scope.Owner, row, cause.Error())
		}
	}
	for i := range specs {
		p, err := s.prepare(ctx, specs[i])
		if err != nil {
			return "", 0, release, err
		}
		row, err := s.db.StageJobByID(ctx, p.spec.Scope.Owner, p.job.ID)
		if err != nil {
			return "", 0, release, err
		}
		done := row.Revision > 0 || len(row.Validated) > 0
		if !done {
			if done, err = s.db.StageKeyCommitted(ctx, p.key); err != nil {
				return "", 0, release, err
			}
		}
		if done {
			continue
		}
		if row.Status != store.StageUncertain {
			rows = append(rows, row.ID)
		}
		req, err := specs[i].request()
		if err != nil {
			return "", 0, release, err
		}
		bound, err := savant.Estimate(req)
		if err != nil {
			refuse(err)
			return "", 0, release, err
		}
		at = append(at, i)
		bounds = append(bounds, bound)
	}
	if len(at) == 0 {
		return "", 0, release, nil
	}
	if final != nil {
		bounds = append(bounds, *final)
	}
	refs, err := s.admission.Hold(ctx, store.Billing{Reader: first.Scope.Owner, Work: first.Scope.WorkID, Admin: first.Admin}, bounds)
	if err != nil {
		refuse(err)
		return "", 0, release, err
	}
	for i, n := range at {
		specs[n].Hold = refs[i]
	}
	if final != nil {
		finalRef = refs[len(refs)-1]
	}
	return finalRef, len(at), func() { s.admission.Release(ctx, refs) }, nil
}
