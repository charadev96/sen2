package component

import (
	"fmt"
	"strings"
	"time"

	"github.com/charadev96/sen2/internal/combat"
	"github.com/charadev96/sen2/internal/state"
	"github.com/charadev96/sen2/sen"
)

// MatchCardView describes one saved match on the match selection screen.
type MatchCardView struct {
	ID          string
	PlayerName  string
	FoeName     string
	FoePortrait string
	Turn        int
	Outcome     combat.Outcome
	Date        time.Time
}

// OpponentOptionView describes a selectable opponent on the new match screen.
type OpponentOptionView struct {
	ID       string
	Name     string
	Portrait string
}

// NewMatchData holds data for the new match creation screen.
type NewMatchData struct {
	Opponents []OpponentOptionView
	Error     string
}

// PageData holds everything needed to render the mobile combat view.
type PageData struct {
	MatchID string
	Turn    int
	Outcome combat.Outcome
	Player  SideView
	Foe     SideView
	Turns   []TurnView
	Actions []ActionView
}

// SideView describes one combatant's portrait and meter panel.
type SideView struct {
	Side     combat.Side
	TabKey   string // "foe" or "you"
	Label    string // "FOE" or "YOU"
	Name     string
	Portrait string
	Meters   []MeterView
}

// MeterView is a single meter cell in the 2-column grid.
type MeterView struct {
	ID      string
	Display string
	Changed bool
}

// ActionView describes an action entry in the bottom action sheet.
type ActionView struct {
	ID         string
	Desc       string
	Usable     bool
	Target     sen.TargetMode
	Badge      string
	BadgeClass string
}

// TargetPickerData holds state for choosing self or foe targets.
type TargetPickerData struct {
	MatchID   string
	Action    ActionView
	FocusSide string // "foe" or "you"
	Targets   []TargetView
	Min       int
	Max       int
	Multi     bool
	Error     string
}

// TargetView describes a single selectable target row.
type TargetView struct {
	ID     string
	Desc   string
	Usable bool
}

// TurnView wraps a TurnDelta with a compact one-line summary for the collapsed delta bar.
type TurnView struct {
	Delta   combat.TurnDelta
	Summary string
}

// TurnUpdateData holds all fragments returned after committing a turn via HTMX.
type TurnUpdateData struct {
	MatchID string
	Turn    int
	Outcome combat.Outcome
	NewTurn TurnView
	Player  SideView
	Foe     SideView
	Actions []ActionView
}

// ActionDeltaAlias avoids repeating the combat package import in templ helpers.
type ActionDeltaAlias = combat.ActionDelta

func boolFlag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func targetRangeLabel(minCount, maxCount int) string {
	if minCount == maxCount {
		return fmt.Sprintf("%d", minCount)
	}
	return fmt.Sprintf("%d–%d", minCount, maxCount)
}

// FormatMatchDate formats a match timestamp concisely for a match card.
func FormatMatchDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04")
}

// TargetBadge returns a short badge label and CSS class for an action's TargetMode.
func TargetBadge(m sen.TargetMode) (string, string) {
	switch m.Side {
	case sen.TargetSideFoe:
		switch m.Kind {
		case sen.TargetAll:
			return "all foe", "is-foe"
		case sen.TargetRandom:
			return fmt.Sprintf("rnd %d foe", m.Max), "is-foe"
		case sen.TargetChoose:
			if m.Min == m.Max {
				return fmt.Sprintf("foe ×%d", m.Max), "is-foe"
			}
			return fmt.Sprintf("foe %d–%d", m.Min, m.Max), "is-foe"
		}
	case sen.TargetSideSelf:
		switch m.Kind {
		case sen.TargetAll:
			return "all self", "is-self"
		case sen.TargetRandom:
			return fmt.Sprintf("rnd %d self", m.Max), "is-self"
		case sen.TargetChoose:
			if m.Min == m.Max {
				return fmt.Sprintf("self ×%d", m.Max), "is-self"
			}
			return fmt.Sprintf("self %d–%d", m.Min, m.Max), "is-self"
		}
	}
	return "self", ""
}

// FormatEffect renders non-zero effect channels as a compact inline string.
func FormatEffect(e sen.Effect) string {
	var parts []string
	if e.Blunt != 0 {
		parts = append(parts, fmt.Sprintf("blunt %d", e.Blunt))
	}
	if e.Pierce != 0 {
		parts = append(parts, fmt.Sprintf("pierce %d", e.Pierce))
	}
	if e.Cut != 0 {
		parts = append(parts, fmt.Sprintf("cut %d", e.Cut))
	}
	if e.Toxic != 0 {
		parts = append(parts, fmt.Sprintf("toxic %d", e.Toxic))
	}
	if e.Shock != 0 {
		parts = append(parts, fmt.Sprintf("shock %d", e.Shock))
	}
	if e.Heat() > 0 {
		parts = append(parts, fmt.Sprintf("heat %d", e.Heat()))
	}
	if e.Cold() > 0 {
		parts = append(parts, fmt.Sprintf("cold %d", e.Cold()))
	}
	if e.Push() > 0 {
		parts = append(parts, fmt.Sprintf("push %d", e.Push()))
	}
	if e.Pull() > 0 {
		parts = append(parts, fmt.Sprintf("pull %d", e.Pull()))
	}
	if e.Twist != 0 {
		parts = append(parts, fmt.Sprintf("twist %d", e.Twist))
	}
	if e.Heal != 0 {
		parts = append(parts, fmt.Sprintf("heal +%d", e.Heal))
	}
	if e.Speed != 0 {
		parts = append(parts, fmt.Sprintf("spd %d", e.Speed))
	}
	return strings.Join(parts, " · ")
}

// FormatDiff renders a state change cleanly for the delta log.
func FormatDiff(c state.Change) string {
	return fmt.Sprintf("%s %v→%v", c.Path, c.From, c.To)
}

// SummarizeTurn produces a compact one-line summary for a TurnDelta.
func SummarizeTurn(d combat.TurnDelta) string {
	var parts []string
	if p := d.Actions.Player; p.Action != "" {
		s := "you: " + p.Action
		if len(p.Targets) > 0 {
			s += " → " + strings.Join(p.Targets, ", ")
		}
		parts = append(parts, s)
	}
	if f := d.Actions.Foe; f.Action != "" {
		s := "foe: " + f.Action
		if len(f.Targets) > 0 {
			s += " → " + strings.Join(f.Targets, ", ")
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "  |  ")
}
