package combo

import (
	"fmt"
	"math"
	"strings"
)

type Counter interface {
	Count(model string) int64
}

type Pricer interface {
	PricePer1k(model string) (float64, bool)
}

type RandFloat64 func() float64

type PickState struct {
	RRIndex         uint64
	StickyRemaining int
	StickyModel     string
}

type PickDeps struct {
	Counter Counter
	Pricer  Pricer
	Rand    RandFloat64
}

func CanonicalStrategy(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case StrategyPriority:
		return StrategyPriority
	case StrategyRoundRobin, "roundrobin", "round_robin":
		return StrategyRoundRobin
	case StrategyWeighted:
		return StrategyWeighted
	case StrategyFailover, StrategyFillFirst, "fillfirst", "fill_first":
		return StrategyFillFirst
	case StrategyLeastUsed, "leastused", "least_used":
		return StrategyLeastUsed
	case StrategyCostOptimized, "costoptimized", "cost_optimized":
		return StrategyCostOptimized
	default:
		return strings.ToLower(strings.TrimSpace(s))
	}
}

func Pick(strategy string, members []Member, opts Options, state *PickState, deps PickDeps) (Member, error) {
	if len(members) == 0 {
		return Member{}, fmt.Errorf("combo has no members")
	}
	switch CanonicalStrategy(strategy) {
	case StrategyPriority:
		return pickPriority(members), nil
	case StrategyRoundRobin:
		return pickRoundRobin(members, opts, state), nil
	case StrategyWeighted:
		return pickWeighted(members, deps.Rand)
	case StrategyFillFirst:
		return members[0], nil
	case StrategyLeastUsed:
		return pickLeastUsed(members, deps.Counter), nil
	case StrategyCostOptimized:
		return pickCostOptimized(members, deps.Pricer), nil
	default:
		return Member{}, fmt.Errorf("unknown strategy %q", strategy)
	}
}

func pickPriority(members []Member) Member {
	best := members[0]
	for _, m := range members[1:] {
		if m.Priority < best.Priority {
			best = m
		}
	}
	return best
}

func pickRoundRobin(members []Member, opts Options, state *PickState) Member {
	if state == nil {
		return members[0]
	}
	if opts.StickyRoundRobinLimit > 0 && state.StickyRemaining > 0 && state.StickyModel != "" {
		for _, m := range members {
			if m.Model == state.StickyModel {
				state.StickyRemaining--
				return m
			}
		}
	}
	idx := int(state.RRIndex % uint64(len(members)))
	state.RRIndex++
	picked := members[idx]
	if opts.StickyRoundRobinLimit > 0 {
		state.StickyModel = picked.Model
		state.StickyRemaining = opts.StickyRoundRobinLimit - 1
	}
	return picked
}

func pickWeighted(members []Member, randFn RandFloat64) (Member, error) {
	var eligible []Member
	total := 0
	for _, m := range members {
		if m.Weight <= 0 {
			continue
		}
		eligible = append(eligible, m)
		total += m.Weight
	}
	if total == 0 || len(eligible) == 0 {
		return Member{}, fmt.Errorf("no members with positive weight")
	}
	r := 0.0
	if randFn != nil {
		r = randFn()
	}
	if r < 0 {
		r = 0
	}
	if r >= 1 {
		r = math.Nextafter(1, 0)
	}
	threshold := r * float64(total)
	cum := 0.0
	for _, m := range eligible {
		cum += float64(m.Weight)
		if threshold < cum {
			return m, nil
		}
	}
	return eligible[len(eligible)-1], nil
}

func pickLeastUsed(members []Member, counter Counter) Member {
	best := members[0]
	bestCount := int64(math.MaxInt64)
	if counter != nil {
		bestCount = counter.Count(best.Model)
	} else {
		bestCount = 0
	}
	for _, m := range members[1:] {
		var n int64
		if counter != nil {
			n = counter.Count(m.Model)
		}
		if n < bestCount {
			best = m
			bestCount = n
		}
	}
	return best
}

func pickCostOptimized(members []Member, pricer Pricer) Member {
	bestIdx := 0
	bestPrice := math.Inf(1)
	bestHas := false
	for i, m := range members {
		var price float64
		var ok bool
		if pricer != nil {
			price, ok = pricer.PricePer1k(m.Model)
		}
		if !ok {
			continue
		}
		if !bestHas || price < bestPrice {
			bestIdx = i
			bestPrice = price
			bestHas = true
		}
	}
	if bestHas {
		return members[bestIdx]
	}
	return members[0]
}
