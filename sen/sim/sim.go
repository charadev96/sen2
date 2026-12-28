// Package sim provides deterministic simulation, probing, exploration, and
// contract verification helpers for developing and profiling sen.Opponent
// implementations.
package sim

import (
	"fmt"
	"reflect"

	"github.com/charadev96/sen2/internal/combat"
	"github.com/charadev96/sen2/internal/state"
	"github.com/charadev96/sen2/sen"
)

// Side identifies one of the two combatants in a simulated match.
type Side = combat.Side

const (
	SideA Side = combat.SidePlayer
	SideB Side = combat.SideFoe
)

// Outcome represents the ongoing or terminal result of a simulated match.
type Outcome = combat.Outcome

const (
	OutcomeOngoing Outcome = combat.OutcomeOngoing
	OutcomeAWin    Outcome = combat.OutcomePlayerWin
	OutcomeBWin    Outcome = combat.OutcomeFoeWin
	OutcomeDraw    Outcome = combat.OutcomeDraw
)

type (
	Choice        = combat.Choice
	Change        = state.Change
	TurnDelta     = combat.TurnDelta
	ActionDelta   = combat.ActionDelta
	DeliveryDelta = combat.DeliveryDelta
	StepDelta     = combat.StepDelta
	TargetDelta   = combat.TargetDelta
	TickDelta     = combat.TickDelta
)

// Act constructs a Choice for action with optional target IDs.
func Act(action string, targets ...string) Choice {
	return Choice{
		Action:  action,
		Targets: targets,
	}
}

// Clone deep-copies an opponent pointer via YAML state serialization.
func Clone[T sen.Opponent](opp T) (T, error) {
	var zero T
	rv := reflect.ValueOf(opp)
	if !rv.IsValid() || (rv.Kind() == reflect.Ptr && rv.IsNil()) {
		return zero, fmt.Errorf("sim clone: nil opponent")
	}
	if rv.Kind() != reflect.Ptr {
		return zero, fmt.Errorf("sim clone: opponent %T must be a pointer", opp)
	}
	dst := reflect.New(rv.Type().Elem()).Interface()
	if err := state.Clone(opp, dst); err != nil {
		return zero, err
	}
	return dst.(T), nil
}

// Snapshot returns a flattened path-to-value snapshot of opp's exported state.
func Snapshot(opp sen.Opponent) (map[string]any, error) {
	return state.Snapshot(opp)
}

// Diff returns all sorted field transitions between two snapshots.
func Diff(before, after map[string]any) []Change {
	return state.Diff(before, after)
}
