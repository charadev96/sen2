package sim

import (
	"math/rand/v2"
	"slices"

	"github.com/charadev96/sen2/internal/combat"
	"github.com/charadev96/sen2/sen"
)

// Match wraps the combat engine for deterministic scripting and profiling.
type Match struct {
	inner *combat.Match
	rng   *rand.Rand
}

// NewMatch initializes a deterministic simulated match between a (SideA) and b (SideB).
func NewMatch(a, b sen.Opponent, seed uint64) *Match {
	return &Match{
		inner: combat.NewMatch(a, b, seed),
		rng:   rand.New(rand.NewPCG(seed^0x517cc1b727220a95, seed)),
	}
}

func (m *Match) Turn() int                            { return m.inner.Turn }
func (m *Match) Outcome() Outcome                     { return m.inner.Outcome }
func (m *Match) History() []TurnDelta                 { return m.inner.History }
func (m *Match) Opponent(side Side) sen.Opponent      { return m.inner.Opponent(side) }
func (m *Match) UsableActions(side Side) []sen.Action { return m.inner.UsableActions(side) }
func (m *Match) UsableTargets(side Side) []sen.Target { return m.inner.UsableTargets(side) }

// ValidateChoice reports whether c is legal for side in the current state.
func (m *Match) ValidateChoice(side Side, c Choice) error {
	return m.inner.ValidateChoice(side, c)
}

// Step validates and resolves one simultaneous turn.
func (m *Match) Step(a, b Choice) (TurnDelta, error) {
	return m.inner.Step(a, b)
}

// LegalChoices enumerates legal choices for side in the current match state.
// When actionLevel is true, at most one representative target selection is
// produced per usable action; when false, all legal target combinations are
// enumerated.
func (m *Match) LegalChoices(side Side, actionLevel bool) []Choice {
	usableActions := m.inner.UsableActions(side)
	var out []Choice

	for _, a := range usableActions {
		if !a.Target.NeedsChoice() {
			out = append(out, Choice{Action: a.ID})
			continue
		}

		pool := m.inner.ActionTargets(side, a)
		var usableIDs []string
		for _, t := range pool {
			if t.IsUsable() {
				usableIDs = append(usableIDs, t.ID)
			}
		}

		minWant, maxWant := a.Target.Min, a.Target.Max
		if len(usableIDs) == 0 {
			minWant, maxWant = 0, 0
		} else if !a.Target.Duplicates {
			minWant = min(minWant, len(usableIDs))
			maxWant = min(maxWant, len(usableIDs))
		}

		if minWant == 0 && maxWant == 0 {
			out = append(out, Choice{Action: a.ID})
			continue
		}

		if actionLevel {
			picked := make([]string, minWant)
			for i := range minWant {
				if i < len(usableIDs) {
					picked[i] = usableIDs[i]
				} else {
					picked[i] = usableIDs[0]
				}
			}
			out = append(out, Choice{Action: a.ID, Targets: picked})
			continue
		}

		for count := minWant; count <= maxWant; count++ {
			for _, combo := range targetCombos(usableIDs, count, a.Target.Duplicates) {
				out = append(out, Choice{Action: a.ID, Targets: combo})
			}
		}
	}

	return out
}

func targetCombos(ids []string, count int, duplicates bool) [][]string {
	if count <= 0 || len(ids) == 0 {
		return nil
	}
	var out [][]string
	cur := make([]string, 0, count)

	var dfs func(start int)
	dfs = func(start int) {
		if len(cur) == count {
			out = append(out, slices.Clone(cur))
			return
		}
		for i := start; i < len(ids); i++ {
			cur = append(cur, ids[i])
			next := i + 1
			if duplicates {
				next = i
			}
			dfs(next)
			cur = cur[:len(cur)-1]
		}
	}
	dfs(0)
	return out
}

// Policy selects a Choice for side on the current turn. Returning ok == false
// stops Match.Run cleanly.
type Policy func(m *Match, side Side, rng *rand.Rand) (Choice, bool)

// RandomPolicy picks uniformly among all legal choices for side.
func RandomPolicy() Policy {
	return func(m *Match, side Side, rng *rand.Rand) (Choice, bool) {
		choices := m.LegalChoices(side, false)
		if len(choices) == 0 {
			return Choice{}, false
		}
		return choices[rng.IntN(len(choices))], true
	}
}

// ScriptPolicy replays choices in order and stops when exhausted.
func ScriptPolicy(choices ...Choice) Policy {
	idx := 0
	return func(_ *Match, _ Side, _ *rand.Rand) (Choice, bool) {
		if idx >= len(choices) {
			return Choice{}, false
		}
		c := choices[idx]
		idx++
		return c, true
	}
}

// FirstUsablePolicy chooses the first currently usable action from actionIDs
// (picking the first legal target selection for that action). If no listed
// action is usable, it falls back to the first usable action on side.
func FirstUsablePolicy(actionIDs ...string) Policy {
	return func(m *Match, side Side, _ *rand.Rand) (Choice, bool) {
		choices := m.LegalChoices(side, true)
		if len(choices) == 0 {
			return Choice{}, false
		}
		byAction := make(map[string]Choice, len(choices))
		for _, c := range choices {
			if _, exists := byAction[c.Action]; !exists {
				byAction[c.Action] = c
			}
		}
		for _, id := range actionIDs {
			if c, ok := byAction[id]; ok {
				return c, true
			}
		}
		return choices[0], true
	}
}

// Run steps the match for up to maxTurns while Outcome is ongoing and both
// policies return a choice.
func (m *Match) Run(maxTurns int, policyA, policyB Policy) ([]TurnDelta, error) {
	if maxTurns <= 0 {
		return nil, nil
	}
	var deltas []TurnDelta
	for range maxTurns {
		if m.Outcome() != OutcomeOngoing {
			break
		}
		ca, okA := policyA(m, SideA, m.rng)
		cb, okB := policyB(m, SideB, m.rng)
		if !okA || !okB {
			break
		}
		d, err := m.Step(ca, cb)
		if err != nil {
			return deltas, err
		}
		deltas = append(deltas, d)
	}
	return deltas, nil
}
