package sim

import (
	"fmt"
	"math/rand/v2"

	"github.com/charadev96/sen2/internal/state"
	"github.com/charadev96/sen2/sen"
)

// ProbeOpts configures an effect probe against an opponent.
type ProbeOpts struct {
	// Counter optionally names a defender action ID whose Counter runs before
	// Intercept and Target.Receive.
	Counter string
	// Targets restricts which target IDs are probed. Empty probes all usable targets.
	Targets []string
	// Seed seeds deterministic RNG for the probe.
	Seed uint64
	// Turn sets the 1-indexed turn number exposed via sen.Ctx (defaults to 1).
	Turn int
}

// TargetProbe records the isolated outcome of delivering an effect to one target.
type TargetProbe struct {
	ID     string
	Result sen.Result
	Diff   []Change
	Notes  []string
	Alive  bool
	Meters []sen.Meter
}

// ProbeResult captures the full Counter -> Intercept -> Targets resolution of
// an incoming effect against an opponent without mutating the caller's instance.
type ProbeResult struct {
	Effect    sen.Effect
	Counter   *StepDelta
	Intercept *StepDelta
	Remaining sen.Effect
	Targets   []TargetProbe
}

// Probe delivers e to a cloned copy of opp through the standard combat delivery
// pipeline (optional active Counter -> passive Intercept -> each target on an
// independent clone so targets do not interfere with one another).
func Probe(opp sen.Opponent, e sen.Effect, opts ProbeOpts) (ProbeResult, error) {
	base, err := Clone(opp)
	if err != nil {
		return ProbeResult{}, fmt.Errorf("probe: %w", err)
	}

	turn := opts.Turn
	if turn <= 0 {
		turn = 1
	}
	rng := rand.New(rand.NewPCG(opts.Seed, opts.Seed^0x9e3779b97f4a7c15))
	ctx := sen.NewCtx(rng, turn)

	res := ProbeResult{
		Effect:    e,
		Remaining: e,
	}

	// 1. Optional active Counter.
	if opts.Counter != "" {
		var found *sen.Action
		for _, a := range base.Actions() {
			if a.ID == opts.Counter {
				aCopy := a
				found = &aCopy
				break
			}
		}
		if found == nil {
			return ProbeResult{}, fmt.Errorf("probe: unknown counter action %q", opts.Counter)
		}
		if found.Counter == nil {
			return ProbeResult{}, fmt.Errorf("probe: action %q has no counter", opts.Counter)
		}

		before, err := state.PublicSnapshot(base)
		if err != nil {
			return ProbeResult{}, err
		}
		nextEff, cRes := found.Counter(ctx, res.Remaining)
		after, err := state.PublicSnapshot(base)
		if err != nil {
			return ProbeResult{}, err
		}
		res.Remaining = nextEff
		res.Counter = &StepDelta{
			By:     found.ID,
			Result: cRes,
			Effect: nextEff,
			Diff:   state.Diff(before, after),
			Notes:  ctx.TakeNotes(),
		}
		if res.Remaining.Empty() {
			return res, nil
		}
	}

	// 2. Passive Intercept.
	if ic, ok := base.(sen.Interceptor); ok {
		before, err := state.PublicSnapshot(base)
		if err != nil {
			return ProbeResult{}, err
		}
		prevEff := res.Remaining
		nextEff, iRes := ic.Intercept(ctx, res.Remaining)
		after, err := state.PublicSnapshot(base)
		if err != nil {
			return ProbeResult{}, err
		}
		diff := state.Diff(before, after)
		notes := ctx.TakeNotes()
		res.Remaining = nextEff

		if iRes != sen.None || nextEff != prevEff || len(diff) > 0 || len(notes) > 0 {
			res.Intercept = &StepDelta{
				Result: iRes,
				Effect: nextEff,
				Diff:   diff,
				Notes:  notes,
			}
		}
		if res.Remaining.Empty() {
			return res, nil
		}
	}

	// 3. Determine targets to probe.
	var targetIDs []string
	if len(opts.Targets) > 0 {
		known := make(map[string]bool)
		for _, t := range base.Targets() {
			known[t.ID] = true
		}
		for _, tid := range opts.Targets {
			if !known[tid] {
				return ProbeResult{}, fmt.Errorf("probe: unknown target %q", tid)
			}
		}
		targetIDs = opts.Targets
	} else {
		for _, t := range base.Targets() {
			if !t.Disabled {
				targetIDs = append(targetIDs, t.ID)
			}
		}
	}

	// 4. Probe each target on an independent clone of post-intercept base.
	res.Targets = make([]TargetProbe, 0, len(targetIDs))
	for _, tid := range targetIDs {
		tc, err := Clone(base)
		if err != nil {
			return ProbeResult{}, err
		}
		var target *sen.Target
		for _, t := range tc.Targets() {
			if t.ID == tid {
				tCopy := t
				target = &tCopy
				break
			}
		}
		if target == nil || target.Receive == nil {
			continue
		}

		before, err := state.PublicSnapshot(tc)
		if err != nil {
			return ProbeResult{}, err
		}
		tCtx := sen.NewCtx(rng, turn)
		tRes := target.Receive(tCtx, res.Remaining)
		after, err := state.PublicSnapshot(tc)
		if err != nil {
			return ProbeResult{}, err
		}

		res.Targets = append(res.Targets, TargetProbe{
			ID:     tid,
			Result: tRes,
			Diff:   state.Diff(before, after),
			Notes:  tCtx.TakeNotes(),
			Alive:  tc.Alive(),
			Meters: tc.Meters(),
		})
	}

	return res, nil
}

// TargetStats summarizes outcomes for one target across multiple ProbeTrials.
type TargetStats struct {
	ID       string
	Trials   int
	Results  map[sen.Result]int
	KillRate float64
}

// ProbeStats aggregates Counter, Intercept, and Target outcomes over N trials.
type ProbeStats struct {
	Trials      int
	Countered   int
	Intercepted int
	Targets     []TargetStats
}

// ProbeTrials runs Probe trials times with consecutive seeds starting at
// opts.Seed and aggregates outcome distributions.
func ProbeTrials(opp sen.Opponent, e sen.Effect, trials int, opts ProbeOpts) (ProbeStats, error) {
	if trials <= 0 {
		return ProbeStats{}, nil
	}

	stats := ProbeStats{Trials: trials}
	targetIdx := make(map[string]int)
	kills := make(map[string]int)

	for i := range trials {
		runOpts := opts
		runOpts.Seed = opts.Seed + uint64(i)
		res, err := Probe(opp, e, runOpts)
		if err != nil {
			return ProbeStats{}, err
		}

		if res.Counter != nil && res.Counter.Effect.Empty() {
			stats.Countered++
		}
		if res.Intercept != nil {
			stats.Intercepted++
		}
		for _, tp := range res.Targets {
			idx, ok := targetIdx[tp.ID]
			if !ok {
				idx = len(stats.Targets)
				targetIdx[tp.ID] = idx
				stats.Targets = append(stats.Targets, TargetStats{
					ID:      tp.ID,
					Results: make(map[sen.Result]int),
				})
			}
			stats.Targets[idx].Trials++
			stats.Targets[idx].Results[tp.Result]++
			if !tp.Alive {
				kills[tp.ID]++
			}
		}
	}

	for i := range stats.Targets {
		ts := &stats.Targets[i]
		if ts.Trials > 0 {
			ts.KillRate = float64(kills[ts.ID]) / float64(ts.Trials)
		}
	}
	return stats, nil
}
