package component

import (
	"fmt"
	"strings"
	"time"

	"github.com/charadev96/sen2/internal/combat"
	"github.com/charadev96/sen2/internal/save"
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
	HasPending  bool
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

// PendingView describes a persisted agent failure awaiting user recovery.
type PendingView struct {
	Kind    save.FailureKind
	Title   string
	Error   string
	CanSkip bool
}

// PageData holds everything needed to render the mobile combat view.
type PageData struct {
	MatchID         string
	Turn            int
	Outcome         combat.Outcome
	Opening         string
	NarratorEnabled bool
	Pending         *PendingView
	Player          SideView
	Foe             SideView
	Turns           []TurnView
	Actions         []ActionView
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

// TurnView wraps a TurnDelta with per-turn UI capabilities.
type TurnView struct {
	MatchID    string
	Delta      combat.TurnDelta
	CanRewrite bool
	CanRevert  bool
}

// TurnUpdateData holds fragments returned after a clean turn resolution via HTMX.
type TurnUpdateData struct {
	MatchID string
	Turn    int
	Outcome combat.Outcome
	NewTurn TurnView
	Player  SideView
	Foe     SideView
	Actions []ActionView
}

// BuildPendingView formats a save.PendingFailure for display.
func BuildPendingView(p *save.PendingFailure) *PendingView {
	if p == nil {
		return nil
	}
	var title string
	canSkip := false
	switch p.Kind {
	case save.FailureActor:
		title = "Actor failed"
		canSkip = false
	case save.FailureNarrator:
		title = fmt.Sprintf("Narrator failed · Turn %d", p.Turn)
		canSkip = true
	case save.FailureOpening:
		title = "Opening narration failed"
		canSkip = true
	case save.FailureRewrite:
		if p.Turn == 0 {
			title = "Rewrite failed · Opening"
		} else {
			title = fmt.Sprintf("Rewrite failed · Turn %d", p.Turn)
		}
		canSkip = true
	default:
		title = "Agent failed"
	}
	return &PendingView{
		Kind:    p.Kind,
		Title:   title,
		Error:   p.Error,
		CanSkip: canSkip,
	}
}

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

// FormatOutcome renders a combat.Outcome without underscores in uppercase.
func FormatOutcome(o combat.Outcome) string {
	return strings.ToUpper(strings.ReplaceAll(string(o), "_", " "))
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

// FormatDiff renders a state change cleanly.
func FormatDiff(c state.Change) string {
	return fmt.Sprintf("%s %v→%v", c.Path, c.From, c.To)
}

// SummarizeTurn produces a compact summary string.
func SummarizeTurn(d combat.TurnDelta) string {
	var parts []string
	if p := d.Actions.Player; p.Action != "" {
		parts = append(parts, p.Action)
	}
	if f := d.Actions.Foe; f.Action != "" {
		parts = append(parts, f.Action)
	}
	return strings.Join(parts, " | ")
}
