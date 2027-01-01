package sim

import (
	"iter"
	"math/rand/v2"

	"github.com/charadev96/sen2/internal/state"
	"github.com/charadev96/sen2/sen"
)

// TickStep records the state changes and visible meters produced by one Tick.
type TickStep struct {
	Turn   int
	Alive  bool
	Diff   []Change
	Notes  []string
	Meters []sen.Meter
}

// Ticks runs opp's Tick method (if it implements sen.Ticker) for up to n turns
// using a deterministic RNG seeded with seed. Each step is yielded live after
// the tick mutates opp so callers can inspect opp's concrete fields directly or
// break early.
func Ticks(opp sen.Opponent, n int, seed uint64) iter.Seq[TickStep] {
	return func(yield func(TickStep) bool) {
		if opp == nil || n <= 0 {
			return
		}
		rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
		ticker, hasTick := opp.(sen.Ticker)

		for turn := 1; turn <= n; turn++ {
			var (
				diff  []Change
				notes []string
			)
			if hasTick {
				before, errB := state.PublicSnapshot(opp)
				ctx := sen.NewCtx(rng, turn)
				ticker.Tick(ctx)
				after, errA := state.PublicSnapshot(opp)
				if errB == nil && errA == nil {
					diff = state.Diff(before, after)
				}
				notes = ctx.TakeNotes()
			}
			step := TickStep{
				Turn:   turn,
				Alive:  opp.Alive(),
				Diff:   diff,
				Notes:  notes,
				Meters: opp.Meters(),
			}
			if !yield(step) {
				return
			}
		}
	}
}

// RunTicks executes Ticks for n turns and returns all recorded steps.
func RunTicks(opp sen.Opponent, n int, seed uint64) []TickStep {
	if opp == nil || n <= 0 {
		return nil
	}
	steps := make([]TickStep, 0, n)
	for step := range Ticks(opp, n, seed) {
		steps = append(steps, step)
	}
	return steps
}
