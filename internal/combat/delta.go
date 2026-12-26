package combat

import (
	"github.com/charadev96/sen2/internal/state"
	"github.com/charadev96/sen2/sen"
)

// Side identifies one of the two combatants in a match.
type Side string

const (
	SidePlayer Side = "player"
	SideFoe    Side = "foe"
)

// Outcome represents the terminal or ongoing state of a match.
type Outcome string

const (
	OutcomeOngoing   Outcome = "ongoing"
	OutcomePlayerWin Outcome = "player_win"
	OutcomeFoeWin    Outcome = "foe_win"
	OutcomeDraw      Outcome = "draw"
)

// Choice is the action and optional target selection submitted by one side
// before a simultaneous turn resolves.
type Choice struct {
	Action  string   `yaml:"action"`
	Targets []string `yaml:"targets,omitempty"`
}

// ActionDelta records the execution of a single side's chosen action.
type ActionDelta struct {
	Action  string         `yaml:"action"`
	Targets []string       `yaml:"targets,omitempty"`
	Result  sen.Result     `yaml:"result,omitempty"`
	Effect  sen.Effect     `yaml:"effect,omitempty"`
	Diff    []state.Change `yaml:"diff,omitempty"`
	Notes   []string       `yaml:"notes,omitempty"`
}

// ActionDeltas groups both sides' action executions for a turn.
type ActionDeltas struct {
	Player ActionDelta `yaml:"player"`
	Foe    ActionDelta `yaml:"foe"`
}

// StepDelta records a counter or passive intercept step during delivery.
type StepDelta struct {
	By     string         `yaml:"by,omitempty"`
	Result sen.Result     `yaml:"result,omitempty"`
	Effect sen.Effect     `yaml:"effect,omitempty"`
	Diff   []state.Change `yaml:"diff,omitempty"`
	Notes  []string       `yaml:"notes,omitempty"`
}

// TargetDelta records the delivery of an effect to a specific target.
type TargetDelta struct {
	ID     string         `yaml:"id"`
	Result sen.Result     `yaml:"result,omitempty"`
	Diff   []state.Change `yaml:"diff,omitempty"`
	Notes  []string       `yaml:"notes,omitempty"`
}

// DeliveryDelta records the full lifecycle of an outgoing effect from one
// combatant to the other.
type DeliveryDelta struct {
	From      Side          `yaml:"from"`
	To        Side          `yaml:"to"`
	Effect    sen.Effect    `yaml:"effect,omitempty"`
	Counter   *StepDelta    `yaml:"counter,omitempty"`
	Intercept *StepDelta    `yaml:"intercept,omitempty"`
	Targets   []TargetDelta `yaml:"targets,omitempty"`
}

// TickDelta records end-of-turn state updates for one combatant.
type TickDelta struct {
	Diff  []state.Change `yaml:"diff,omitempty"`
	Notes []string       `yaml:"notes,omitempty"`
}

// TickDeltas groups non-empty end-of-turn ticks for both combatants.
type TickDeltas struct {
	Player *TickDelta `yaml:"player,omitempty"`
	Foe    *TickDelta `yaml:"foe,omitempty"`
}

// TurnDelta is the complete causal and state-diff record of one turn.
type TurnDelta struct {
	Turn       int             `yaml:"turn"`
	Actions    ActionDeltas    `yaml:"actions"`
	Deliveries []DeliveryDelta `yaml:"deliveries,omitempty"`
	Ticks      *TickDeltas     `yaml:"ticks,omitempty"`
	Outcome    Outcome         `yaml:"outcome,omitempty"`
	Narration  string          `yaml:"narration,omitempty"`
}
