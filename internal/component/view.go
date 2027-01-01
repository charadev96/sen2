package component

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charadev96/sen2/internal/combat"
	"github.com/charadev96/sen2/internal/save"
	"github.com/charadev96/sen2/internal/state"
	"github.com/charadev96/sen2/sen"
)

// MatchListData holds data for the match selection screen.
type MatchListData struct {
	Matches        []MatchCardView
	SkippedSaves   int
	MissingPlugins []string
}

// FormatIgnoredSaves formats the heading for saves ignored due to missing plugins.
func FormatIgnoredSaves(saves, plugins int) string {
	saveWord := "saves"
	if saves == 1 {
		saveWord = "save"
	}
	pluginWord := "plugins"
	if plugins == 1 {
		pluginWord = "plugin"
	}
	return fmt.Sprintf("Missing %d %s, %d %s ignored", plugins, pluginWord, saves, saveWord)
}

// MatchCardView describes one saved match on the match selection screen.
type MatchCardView struct {
	ID          string
	Controller  save.ControllerMode
	PlayerName  string
	FoeName     string
	FoePortrait string
	Turn        int
	Outcome     combat.Outcome
	Date        time.Time
	HasPending  bool
}

// FormatControllerShort returns a concise label for non-default controller modes,
// or an empty string for the default Human vs Agent mode.
func FormatControllerShort(c save.ControllerMode) string {
	switch c {
	case save.ControllerHumanVsHuman:
		return "2P"
	case save.ControllerAgentVsAgent:
		return "AI vs AI"
	default:
		return ""
	}
}

func defaultModelLabel(model string) string {
	if m := strings.TrimSpace(model); m != "" {
		return "Default (" + m + ")"
	}
	return "Default (none)"
}

func actingTabKey(side combat.Side) string {
	if side == combat.SideFoe {
		return "foe"
	}
	return "you"
}

func sideSlotLabel(side combat.Side) string {
	if side == combat.SideFoe {
		return "P2"
	}
	return "P1"
}

// OpponentOptionView describes a selectable opponent on the new match screen.
type OpponentOptionView struct {
	ID       string
	Name     string
	Portrait string
}

// NewMatchData holds data for the new match creation screen.
type NewMatchData struct {
	Opponents    []OpponentOptionView
	Controller   save.ControllerMode
	ActorEnabled bool
	Error        string
}

// ModelOptionView describes a selectable LLM model profile in the options modal.
type ModelOptionView struct {
	ID    string
	Label string
}

// OptionsModalData holds data for the save-local match options modal.
type OptionsModalData struct {
	MatchID              string
	Controller           save.ControllerMode
	ActorEnabled         bool
	ActorModel           string
	ActorDefaultModel    string
	NarratorEnabled      bool
	NarratorModel        string
	NarratorDefaultModel string
	Models               []ModelOptionView
}

// ActionListData holds data for rendering the action sheet body.
type ActionListData struct {
	MatchID         string
	Controller      save.ControllerMode
	ActingSide      combat.Side
	ActingName      string
	HasStagedChoice bool
	Actions         []ActionView
	Ended           bool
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
	Controller      save.ControllerMode
	ActingSide      combat.Side
	HasStagedChoice bool
	Opening         string
	OpeningPrompt   string
	OpeningAllowed  bool
	NarratorEnabled bool
	Pending         *PendingView
	Player          SideView
	Foe             SideView
	Turns           []TurnView
	ActionList      ActionListData
}

// SideView describes one combatant's portrait and meter panel.
type SideView struct {
	Side      combat.Side
	TabKey    string // "foe" or "you"
	Label     string // "FOE" or "YOU"
	Name      string
	Portrait  string
	Meters    []MeterView
	MeterCols [2][]MeterCardView
}

// MeterView is a single meter entry.
type MeterView struct {
	ID      string
	Display string
	Group   string
	Changed bool
}

// MeterCardView is either a standalone meter (Group == "", one item, Span 1)
// or a grouped card of 2+ meters stacked top-to-bottom within one column and
// sized to an exact integer multiple of the standalone meter row height.
type MeterCardView struct {
	Group      string
	Items      []MeterView
	Span       int
	HasChanged bool
	AllChanged bool
}

// BuildMeterCols groups meters by non-empty Group (at first appearance,
// preserving item order), demotes single-item groups to standalone meters,
// assigns each card an aligned row span, and splits cards into two columns
// flowing top-to-bottom first, then left-to-right.
func BuildMeterCols(meters []MeterView) [2][]MeterCardView {
	if len(meters) == 0 {
		return [2][]MeterCardView{}
	}

	cards := make([]MeterCardView, 0, len(meters))
	groupIdx := make(map[string]int)
	for _, m := range meters {
		g := strings.TrimSpace(m.Group)
		if g == "" {
			cards = append(cards, MeterCardView{
				Items:      []MeterView{m},
				HasChanged: m.Changed,
			})
			continue
		}
		if idx, ok := groupIdx[g]; ok {
			cards[idx].Items = append(cards[idx].Items, m)
			if m.Changed {
				cards[idx].HasChanged = true
			}
		} else {
			groupIdx[g] = len(cards)
			cards = append(cards, MeterCardView{
				Group:      g,
				Items:      []MeterView{m},
				HasChanged: m.Changed,
			})
		}
	}

	for i := range cards {
		c := &cards[i]
		if c.Group != "" && len(c.Items) < 2 {
			c.Group = ""
		}
		allChanged := len(c.Items) > 0
		for _, m := range c.Items {
			if !m.Changed {
				allChanged = false
				break
			}
		}
		c.AllChanged = allChanged
		if c.Group == "" {
			c.Span = 1
		} else {
			c.Span = groupSpan(len(c.Items))
		}
	}

	if len(cards) == 1 {
		return [2][]MeterCardView{cards, nil}
	}

	prefix := make([]int, len(cards)+1)
	for i, c := range cards {
		prefix[i+1] = prefix[i] + c.Span
	}
	total := prefix[len(cards)]

	bestSplit := 1
	bestMax := max(prefix[1], total-prefix[1])
	bestLeftHeavy := prefix[1] >= total-prefix[1]

	for split := 2; split < len(cards); split++ {
		ls := prefix[split]
		rs := total - ls
		m := max(ls, rs)
		leftHeavy := ls >= rs
		if m < bestMax || (m == bestMax && leftHeavy && !bestLeftHeavy) {
			bestSplit = split
			bestMax = m
			bestLeftHeavy = leftHeavy
		}
	}

	return [2][]MeterCardView{
		cards[:bestSplit],
		cards[bestSplit:],
	}
}

// groupSpan returns the grid row span for a grouped card with n >= 2 items so
// its total height matches an exact integer number of standalone meter rows
// (with --meter-unit: 2.25rem, --meter-gap: 0.4rem, header+borders ~1.36rem).
// Yields: 2 items -> 2 rows, 3-4 items -> 3 rows, 5-6 items -> 4 rows.
func groupSpan(n int) int {
	span := (145*n + 176 + 264) / 265
	return max(2, span)
}

func meterDOMID(tabKey string, m MeterView) string {
	if g := strings.TrimSpace(m.Group); g != "" {
		return "meter-" + tabKey + "-" + g + "-" + m.ID
	}
	return "meter-" + tabKey + "-" + m.ID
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
	MatchID     string
	Delta       combat.TurnDelta
	PlayerLabel string
	FoeLabel    string
	CanRewrite  bool
	CanRevert   bool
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
		switch p.Side {
		case combat.SidePlayer:
			title = "Actor failed · Player"
		case combat.SideFoe:
			title = "Actor failed · Foe"
		default:
			title = "Actor failed"
		}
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

func formatDiffVal(v any) string {
	if b, ok := v.(bool); ok {
		if b {
			return "y"
		}
		return "n"
	}
	return fmt.Sprint(v)
}

// FormatDiff renders a state change cleanly.
func FormatDiff(c state.Change) string {
	return fmt.Sprintf("%s %s→%s", c.Path, formatDiffVal(c.From), formatDiffVal(c.To))
}

// TextSpan is a segment of narration text, either plain prose or quoted dialogue.
type TextSpan struct {
	Text     string
	Dialogue bool
}

// SplitDialogue splits narration text into alternating plain and quoted
// dialogue spans. Both straight ("...") and curly (“...”) double quotes are
// matched within the same paragraph; an unclosed quote stays plain text.
func SplitDialogue(s string) []TextSpan {
	if s == "" {
		return nil
	}

	var spans []TextSpan
	plainStart := 0
	i := 0

	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		var closeRune rune
		switch r {
		case '"':
			closeRune = '"'
		case '\u201c': // “
			closeRune = '\u201d' // ”
		default:
			i += size
			continue
		}

		// Find matching closing quote before end of line/paragraph.
		j := i + size
		end := -1
		for j < len(s) {
			cr, csize := utf8.DecodeRuneInString(s[j:])
			if cr == '\n' {
				break
			}
			if cr == closeRune {
				end = j + csize
				break
			}
			j += csize
		}

		if end == -1 {
			i += size
			continue
		}

		if i > plainStart {
			spans = append(spans, TextSpan{Text: s[plainStart:i]})
		}
		spans = append(spans, TextSpan{Text: s[i:end], Dialogue: true})
		i = end
		plainStart = end
	}

	if plainStart < len(s) {
		spans = append(spans, TextSpan{Text: s[plainStart:]})
	}
	return spans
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
