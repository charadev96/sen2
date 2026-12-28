package sim

import (
	"fmt"
	"slices"

	"github.com/charadev96/sen2/sen"
)

// ExploreOpts configures exhaustive action-combination exploration.
type ExploreOpts struct {
	// Depth is the maximum number of turns to explore (defaults to 1).
	Depth int
	// ActionLevel explores one representative target set per action instead of
	// all target combinations, keeping deeper searches fast.
	ActionLevel bool
	// MaxStates caps the total number of stepped states (defaults to 10000;
	// set < 0 for unlimited).
	MaxStates int
	// Seed is the base RNG seed passed to each branch's Match.
	Seed uint64
}

// TraceStep records one turn's choices along an explored branch.
type TraceStep struct {
	Turn int
	A    Choice
	B    Choice
}

// ExploreIssue records a panic, step error, or zero-action deadlock encountered
// during exploration along with the exact choice sequence to reproduce it.
type ExploreIssue struct {
	Kind  string // "panic", "step_error", or "deadlock"
	Err   string
	Trace []TraceStep
}

// ExploreResult summarizes an Explore run.
type ExploreResult struct {
	States    int
	Truncated bool
	Outcomes  map[Outcome]int
	Issues    []ExploreIssue
}

// Explore exhaustively tries all legal action combinations between factoryA and
// factoryB up to opts.Depth turns, reporting panics, step errors, deadlocks,
// and reached outcomes.
func Explore(factoryA, factoryB sen.Factory, opts ExploreOpts) ExploreResult {
	depth := opts.Depth
	if depth <= 0 {
		depth = 1
	}
	maxStates := opts.MaxStates
	if maxStates == 0 {
		maxStates = 10000
	}

	res := ExploreResult{
		Outcomes: make(map[Outcome]int),
	}

	var walk func(a, b sen.Opponent, turn int, trace []TraceStep)
	walk = func(a, b sen.Opponent, turn int, trace []TraceStep) {
		if maxStates > 0 && res.States >= maxStates {
			res.Truncated = true
			return
		}

		m := NewMatch(a, b, opts.Seed)
		if m.Outcome() != OutcomeOngoing {
			res.Outcomes[m.Outcome()]++
			return
		}
		if turn > depth {
			res.Outcomes[OutcomeOngoing]++
			return
		}

		choicesA := m.LegalChoices(SideA, opts.ActionLevel)
		choicesB := m.LegalChoices(SideB, opts.ActionLevel)
		if len(choicesA) == 0 || len(choicesB) == 0 {
			side := "A"
			if len(choicesA) > 0 {
				side = "B"
			}
			res.Issues = append(res.Issues, ExploreIssue{
				Kind:  "deadlock",
				Err:   fmt.Sprintf("side %s is alive at turn %d with no usable actions", side, turn),
				Trace: slices.Clone(trace),
			})
			return
		}

		for _, ca := range choicesA {
			for _, cb := range choicesB {
				if maxStates > 0 && res.States >= maxStates {
					res.Truncated = true
					return
				}

				nextA, errA := Clone(a)
				nextB, errB := Clone(b)
				if errA != nil || errB != nil {
					err := errA
					if err == nil {
						err = errB
					}
					res.Issues = append(res.Issues, ExploreIssue{
						Kind:  "step_error",
						Err:   fmt.Sprintf("clone failed: %v", err),
						Trace: slices.Clone(trace),
					})
					return
				}

				stepTrace := append(slices.Clone(trace), TraceStep{
					Turn: turn,
					A:    ca,
					B:    cb,
				})
				res.States++

				branch := NewMatch(nextA, nextB, opts.Seed)
				branch.inner.Restore(nextA, nextB, turn-1, nil)
				stepErr, panicked := safeStep(branch, ca, cb)
				if panicked != "" {
					res.Issues = append(res.Issues, ExploreIssue{
						Kind:  "panic",
						Err:   panicked,
						Trace: stepTrace,
					})
					continue
				}
				if stepErr != nil {
					res.Issues = append(res.Issues, ExploreIssue{
						Kind:  "step_error",
						Err:   stepErr.Error(),
						Trace: stepTrace,
					})
					continue
				}

				if branch.Outcome() != OutcomeOngoing {
					res.Outcomes[branch.Outcome()]++
					continue
				}
				if turn == depth {
					res.Outcomes[OutcomeOngoing]++
					continue
				}
				walk(nextA, nextB, turn+1, stepTrace)
			}
		}
	}

	walk(factoryA(), factoryB(), 1, nil)
	return res
}

func safeStep(m *Match, a, b Choice) (err error, panicMsg string) {
	defer func() {
		if r := recover(); r != nil {
			panicMsg = fmt.Sprint(r)
		}
	}()
	_, err = m.Step(a, b)
	return err, ""
}
