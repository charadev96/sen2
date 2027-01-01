package sen

import (
	"fmt"
	"io/fs"
)

// Meter is a display-oriented summary of an opponent's visible state.
// Meters sharing a non-empty Group are rendered together in a single card.
type Meter struct {
	ID      string `yaml:"id"`
	Display string `yaml:"display"`
	Group   string `yaml:"group,omitempty"`
}

// Display formats a value as a meter display string.
func Display(v any) string {
	return fmt.Sprint(v)
}

// Opponent is the core contract implemented by every combatant package.
// Implementations should use pointer receivers and store persistent combat
// state in exported struct fields so the engine can snapshot, diff, and
// serialize them automatically. Exported fields tagged `sen:"private"` are
// still persisted and cloned, but omitted from diffs shown to humans and
// agents.
type Opponent interface {
	Name() string
	Desc() string
	Alive() bool
	Meters() []Meter
	Actions() []Action
	Targets() []Target
}

// Interceptor is optionally implemented by opponents with passive or persistent
// defenses (such as armor, shields, or stances) that modify or negate incoming
// effects regardless of the action chosen on the turn.
type Interceptor interface {
	Intercept(ctx *Ctx, e Effect) (Effect, Result)
}

// Ticker is optionally implemented by opponents that update state at the end
// of each turn (such as regeneration, damage over time, or cooldowns).
type Ticker interface {
	Tick(ctx *Ctx)
}

// Portrait is optionally implemented by opponents that embed portrait images
// inside their own package. Portrait returns the relative path within
// AssetFS for the current combat state (or "" if none).
type Portrait interface {
	Portrait() string
	AssetFS() fs.FS
}
