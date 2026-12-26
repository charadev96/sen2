package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/zendev-sh/goai"
	"github.com/zendev-sh/goai/provider"

	"github.com/charadev96/sen2/internal/combat"
	"github.com/charadev96/sen2/internal/state"
	"github.com/charadev96/sen2/sen"
)

type profileJSON struct {
	Name string `json:"name"`
	Desc string `json:"desc,omitempty"`
}

type roleProfilesJSON struct {
	You profileJSON `json:"you"`
	Foe profileJSON `json:"foe"`
}

type effectJSON struct {
	Blunt  int `json:"blunt,omitempty"`
	Pierce int `json:"pierce,omitempty"`
	Cut    int `json:"cut,omitempty"`
	Toxic  int `json:"toxic,omitempty"`
	Shock  int `json:"shock,omitempty"`
	Heat   int `json:"heat,omitempty"`
	Cold   int `json:"cold,omitempty"`
	Push   int `json:"push,omitempty"`
	Pull   int `json:"pull,omitempty"`
	Twist  int `json:"twist,omitempty"`
	Heal   int `json:"heal,omitempty"`
	Speed  int `json:"speed,omitempty"`
}

type stepJSON struct {
	By      string            `json:"by,omitempty"`
	Result  sen.Result        `json:"result,omitempty"`
	Changed map[string]string `json:"changed,omitempty"`
	Notes   []string          `json:"notes,omitempty"`
}

type targetOutcomeJSON struct {
	ID      string            `json:"id"`
	Result  sen.Result        `json:"result,omitempty"`
	Changed map[string]string `json:"changed,omitempty"`
	Notes   []string          `json:"notes,omitempty"`
}

type sideEffectJSON struct {
	Changed     map[string]string   `json:"changed,omitempty"`
	Notes       []string            `json:"notes,omitempty"`
	Effect      *effectJSON         `json:"effect,omitempty"`
	Intended    []string            `json:"intended,omitempty"`
	Countered   *stepJSON           `json:"countered,omitempty"`
	Intercepted *stepJSON           `json:"intercepted,omitempty"`
	Targeted    []targetOutcomeJSON `json:"targeted,omitempty"`
}

func (s *sideEffectJSON) empty() bool {
	return s == nil || (len(s.Changed) == 0 &&
		len(s.Notes) == 0 &&
		s.Effect == nil &&
		len(s.Intended) == 0 &&
		s.Countered == nil &&
		s.Intercepted == nil &&
		len(s.Targeted) == 0)
}

type actionDeltaJSON struct {
	Action string          `json:"action"`
	Result sen.Result      `json:"result,omitempty"`
	OnYou  *sideEffectJSON `json:"on_you,omitempty"`
	OnFoe  *sideEffectJSON `json:"on_foe,omitempty"`
}

type tickJSON struct {
	You map[string]string `json:"you,omitempty"`
	Foe map[string]string `json:"foe,omitempty"`
}

type stateJSON struct {
	You map[string]string `json:"you"`
	Foe map[string]string `json:"foe"`
}

type turnDeltaJSON struct {
	Turn        int                          `json:"turn"`
	You         *actionDeltaJSON             `json:"you,omitempty"`
	Foe         *actionDeltaJSON             `json:"foe,omitempty"`
	Tick        *tickJSON                    `json:"tick,omitempty"`
	ActionDescs map[string]string            `json:"action_descs,omitempty"`
	TargetDescs map[string]map[string]string `json:"target_descs,omitempty"`
	State       *stateJSON                   `json:"state,omitempty"`
	Outcome     string                       `json:"outcome,omitempty"`
}

type turnStubJSON struct {
	Turn int    `json:"turn"`
	You  string `json:"you,omitempty"`
	Foe  string `json:"foe,omitempty"`
}

type openingJSON struct {
	Turn  int       `json:"turn"`
	Event string    `json:"event"`
	State stateJSON `json:"state"`
}

type targetOptionJSON struct {
	ID   string `json:"id"`
	Desc string `json:"desc,omitempty"`
}

type targetRuleJSON struct {
	Side       sen.TargetSide `json:"side,omitempty"`
	Kind       sen.TargetKind `json:"kind"`
	Min        int            `json:"min,omitempty"`
	Max        int            `json:"max,omitempty"`
	Duplicates bool           `json:"duplicates,omitempty"`
}

type actorActionJSON struct {
	ID      string             `json:"id"`
	Desc    string             `json:"desc,omitempty"`
	Target  targetRuleJSON     `json:"target"`
	Options []targetOptionJSON `json:"options,omitempty"`
}

type actorTargetsJSON struct {
	Foe  []targetOptionJSON `json:"foe,omitempty"`
	Self []targetOptionJSON `json:"self,omitempty"`
}

type actorPromptJSON struct {
	Turn        int               `json:"turn"`
	RecentTurns []turnDeltaJSON   `json:"recent_turns,omitempty"`
	State       stateJSON         `json:"state"`
	Actions     []actorActionJSON `json:"actions"`
	Targets     *actorTargetsJSON `json:"targets,omitempty"`
}

func buildActorSystem(basePrompt string, m *combat.Match) string {
	profiles := roleProfilesJSON{
		You: profileJSON{Name: m.Foe.Name(), Desc: m.Foe.Desc()},
		Foe: profileJSON{Name: m.Player.Name(), Desc: m.Player.Desc()},
	}

	var b strings.Builder
	if s := strings.TrimSpace(basePrompt); s != "" {
		b.WriteString(s)
		b.WriteString("\n\n")
	}
	b.WriteString("You control `you` against `foe`. Choose one legal action from `actions`.\n")
	b.WriteString("Target selection rules:\n")
	b.WriteString("- If `target.kind` is \"none\", \"all\", or \"random\", return an empty `targets` array.\n")
	b.WriteString("- If `target.kind` is \"choose\", pick between `target.min` and `target.max` IDs (no duplicates unless `target.duplicates` is true).\n")
	b.WriteString("- If the chosen action lists `options`, pick target IDs from `options`; otherwise pick from `targets.foe` (for `side:\"foe\"`) or `targets.self` (for `side:\"self\"`).\n\n")
	b.WriteString("Combatants: ")
	b.WriteString(mustJSON(profiles))
	return b.String()
}

func buildActorUserPrompt(m *combat.Match, deltasWindow int) string {
	var recent []turnDeltaJSON
	if deltasWindow > 0 && len(m.History) > 0 {
		start := max(0, len(m.History)-deltasWindow)
		recent = make([]turnDeltaJSON, 0, len(m.History)-start)
		for _, d := range m.History[start:] {
			recent = append(recent, buildTurnDeltaJSON(d, combat.SideFoe))
		}
	}

	usableActions := m.UsableActions(combat.SideFoe)
	actions := make([]actorActionJSON, 0, len(usableActions))
	needFoeTargets := false
	needSelfTargets := false

	for _, a := range usableActions {
		rule := targetRuleJSON{
			Side:       a.Target.Side,
			Kind:       a.Target.Kind,
			Min:        a.Target.Min,
			Max:        a.Target.Max,
			Duplicates: a.Target.Duplicates,
		}
		if rule.Kind == sen.TargetNone {
			rule.Kind = "none"
			rule.Side = ""
		}

		item := actorActionJSON{
			ID:     a.ID,
			Desc:   a.Desc,
			Target: rule,
		}

		if a.Target.NeedsChoice() {
			if a.Targets != nil {
				for _, t := range a.Targets() {
					if t.IsUsable() {
						item.Options = append(item.Options, targetOptionJSON{ID: t.ID, Desc: t.Desc})
					}
				}
			} else if a.Target.Side == sen.TargetSideFoe {
				needFoeTargets = true
			} else if a.Target.Side == sen.TargetSideSelf {
				needSelfTargets = true
			}
		}

		actions = append(actions, item)
	}

	var targets *actorTargetsJSON
	if needFoeTargets || needSelfTargets {
		t := &actorTargetsJSON{}
		if needFoeTargets {
			for _, tgt := range m.UsableTargets(combat.SidePlayer) {
				t.Foe = append(t.Foe, targetOptionJSON{ID: tgt.ID, Desc: tgt.Desc})
			}
		}
		if needSelfTargets {
			for _, tgt := range m.UsableTargets(combat.SideFoe) {
				t.Self = append(t.Self, targetOptionJSON{ID: tgt.ID, Desc: tgt.Desc})
			}
		}
		if len(t.Foe) > 0 || len(t.Self) > 0 {
			targets = t
		}
	}

	payload := actorPromptJSON{
		Turn:        m.Turn + 1,
		RecentTurns: recent,
		State: stateJSON{
			You: metersMap(m.Foe),
			Foe: metersMap(m.Player),
		},
		Actions: actions,
		Targets: targets,
	}
	return mustJSON(payload)
}

func buildNarratorSystem(basePrompt string, m *combat.Match) string {
	profiles := roleProfilesJSON{
		You: profileJSON{Name: m.Player.Name(), Desc: m.Player.Desc()},
		Foe: profileJSON{Name: m.Foe.Name(), Desc: m.Foe.Desc()},
	}

	var b strings.Builder
	if s := strings.TrimSpace(basePrompt); s != "" {
		b.WriteString(s)
		b.WriteString("\n\n")
	}
	b.WriteString("Each user message gives structured JSON for one combat turn (`you` is the player, `foe` is the enemy). Respond with narration prose only, without raw JSON or stat dumps.\n\n")
	b.WriteString("Combatants: ")
	b.WriteString(mustJSON(profiles))
	return b.String()
}

func buildOpeningMessages(m *combat.Match) []provider.Message {
	payload := openingJSON{
		Turn:  0,
		Event: "opening",
		State: stateJSON{
			You: metersMap(m.Player),
			Foe: metersMap(m.Foe),
		},
	}
	return []provider.Message{goai.UserMessage(mustJSON(payload))}
}

// buildNarratorMessages constructs multi-turn user/assistant history for
// narrating turnNum (1-indexed). postYou/postFoe provide post-turn meters for
// turnNum (falling back to current match meters if nil).
func buildNarratorMessages(
	m *combat.Match,
	opening string,
	turnNum int,
	messagesWindow, deltasWindow int,
	postYou, postFoe sen.Opponent,
) []provider.Message {
	var msgs []provider.Message

	priorCount := turnNum - 1
	startTurn := 1
	if messagesWindow > 0 && priorCount > messagesWindow {
		startTurn = priorCount - messagesWindow + 1
	}

	// Include opening narration when it fits within the message window.
	if strings.TrimSpace(opening) != "" && (messagesWindow <= 0 || priorCount < messagesWindow) {
		msgs = append(msgs,
			goai.UserMessage(mustJSON(openingJSON{
				Turn:  0,
				Event: "opening",
				State: stateJSON{
					You: metersMap(m.Player),
					Foe: metersMap(m.Foe),
				},
			})),
			goai.AssistantMessage(strings.TrimSpace(opening)),
		)
	}

	for k := startTurn; k <= priorCount; k++ {
		d := m.History[k-1]
		var userContent string
		if deltasWindow > 0 && (turnNum-k) <= deltasWindow {
			userContent = mustJSON(buildTurnDeltaJSON(d, combat.SidePlayer))
		} else {
			userContent = mustJSON(turnStubJSON{
				Turn: d.Turn,
				You:  d.Actions.Player.Action,
				Foe:  d.Actions.Foe.Action,
			})
		}

		narr := strings.TrimSpace(d.Narration)
		if narr == "" {
			narr = "(narration skipped)"
		}
		msgs = append(msgs,
			goai.UserMessage(userContent),
			goai.AssistantMessage(narr),
		)
	}

	// Current turn to narrate.
	curDelta := m.History[turnNum-1]
	cur := buildTurnDeltaJSON(curDelta, combat.SidePlayer)

	youOpp := postYou
	if youOpp == nil {
		youOpp = m.Player
	}
	foeOpp := postFoe
	if foeOpp == nil {
		foeOpp = m.Foe
	}

	cur.ActionDescs = collectActionDescs(youOpp, foeOpp, curDelta)
	cur.TargetDescs = collectTargetDescs(youOpp, foeOpp, curDelta)
	cur.State = &stateJSON{
		You: metersMap(youOpp),
		Foe: metersMap(foeOpp),
	}

	msgs = append(msgs, goai.UserMessage(mustJSON(cur)))
	return msgs
}

func buildTurnDeltaJSON(d combat.TurnDelta, youSide combat.Side) turnDeltaJSON {
	foeSide := combat.OtherSide(youSide)

	youAct := d.Actions.Player
	foeAct := d.Actions.Foe
	if youSide == combat.SideFoe {
		youAct, foeAct = d.Actions.Foe, d.Actions.Player
	}

	out := turnDeltaJSON{
		Turn:    d.Turn,
		You:     buildActionDeltaJSON(youAct, youSide, youSide, foeSide, d.Deliveries),
		Foe:     buildActionDeltaJSON(foeAct, foeSide, youSide, foeSide, d.Deliveries),
		Outcome: mapOutcome(d.Outcome, youSide),
	}

	if d.Ticks != nil {
		var yt, ft *combat.TickDelta
		if youSide == combat.SidePlayer {
			yt, ft = d.Ticks.Player, d.Ticks.Foe
		} else {
			yt, ft = d.Ticks.Foe, d.Ticks.Player
		}
		tk := &tickJSON{}
		if yt != nil {
			tk.You = changesMap(yt.Diff)
		}
		if ft != nil {
			tk.Foe = changesMap(ft.Diff)
		}
		if len(tk.You) > 0 || len(tk.Foe) > 0 {
			out.Tick = tk
		}
	}

	return out
}

func buildActionDeltaJSON(
	a combat.ActionDelta,
	actorSide, youSide, foeSide combat.Side,
	deliveries []combat.DeliveryDelta,
) *actionDeltaJSON {
	if a.Action == "" {
		return nil
	}

	onYou := &sideEffectJSON{}
	onFoe := &sideEffectJSON{}

	selfTarget := onYou
	if actorSide == foeSide {
		selfTarget = onFoe
	}
	selfTarget.Changed = changesMap(a.Diff)
	selfTarget.Notes = a.Notes

	for _, del := range deliveries {
		if del.From != actorSide {
			continue
		}
		dst := onFoe
		if del.To == youSide {
			dst = onYou
		}

		if eff := toEffectJSON(del.Effect); eff != nil {
			dst.Effect = eff
		}
		if del.Counter != nil {
			dst.Countered = &stepJSON{
				By:      del.Counter.By,
				Result:  del.Counter.Result,
				Changed: changesMap(del.Counter.Diff),
				Notes:   del.Counter.Notes,
			}
		}
		if del.Intercept != nil {
			dst.Intercepted = &stepJSON{
				Result:  del.Intercept.Result,
				Changed: changesMap(del.Intercept.Diff),
				Notes:   del.Intercept.Notes,
			}
		}
		if len(del.Targets) > 0 {
			dst.Targeted = make([]targetOutcomeJSON, len(del.Targets))
			for i, t := range del.Targets {
				dst.Targeted[i] = targetOutcomeJSON{
					ID:      t.ID,
					Result:  t.Result,
					Changed: changesMap(t.Diff),
					Notes:   t.Notes,
				}
			}
		} else if len(a.Targets) > 0 {
			dst.Intended = a.Targets
		}
	}

	res := &actionDeltaJSON{
		Action: a.Action,
		Result: a.Result,
	}
	if !onYou.empty() {
		res.OnYou = onYou
	}
	if !onFoe.empty() {
		res.OnFoe = onFoe
	}
	return res
}

func collectActionDescs(youOpp, foeOpp sen.Opponent, d combat.TurnDelta) map[string]string {
	out := make(map[string]string)
	if id := d.Actions.Player.Action; id != "" {
		for _, a := range youOpp.Actions() {
			if a.ID == id && a.Desc != "" {
				out["you"] = a.Desc
				break
			}
		}
	}
	if id := d.Actions.Foe.Action; id != "" {
		for _, a := range foeOpp.Actions() {
			if a.ID == id && a.Desc != "" {
				out["foe"] = a.Desc
				break
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func collectTargetDescs(youOpp, foeOpp sen.Opponent, d combat.TurnDelta) map[string]map[string]string {
	youIDs := make(map[string]bool)
	foeIDs := make(map[string]bool)

	for _, del := range d.Deliveries {
		set := foeIDs
		if del.To == combat.SidePlayer {
			set = youIDs
		}
		for _, t := range del.Targets {
			set[t.ID] = true
		}
	}

	lookup := func(opp sen.Opponent, wanted map[string]bool) map[string]string {
		if len(wanted) == 0 {
			return nil
		}
		m := make(map[string]string)
		for _, t := range opp.Targets() {
			if wanted[t.ID] && t.Desc != "" {
				m[t.ID] = t.Desc
			}
		}
		if len(m) == 0 {
			return nil
		}
		return m
	}

	res := make(map[string]map[string]string)
	if yd := lookup(youOpp, youIDs); len(yd) > 0 {
		res["you"] = yd
	}
	if fd := lookup(foeOpp, foeIDs); len(fd) > 0 {
		res["foe"] = fd
	}
	if len(res) == 0 {
		return nil
	}
	return res
}

func metersMap(opp sen.Opponent) map[string]string {
	ms := opp.Meters()
	out := make(map[string]string, len(ms))
	for _, m := range ms {
		out[m.ID] = m.Display
	}
	return out
}

func changesMap(diffs []state.Change) map[string]string {
	if len(diffs) == 0 {
		return nil
	}
	out := make(map[string]string, len(diffs))
	for _, c := range diffs {
		out[c.Path] = fmt.Sprintf("%v->%v", c.From, c.To)
	}
	return out
}

func toEffectJSON(e sen.Effect) *effectJSON {
	if e.Empty() {
		return nil
	}
	return &effectJSON{
		Blunt:  e.Blunt,
		Pierce: e.Pierce,
		Cut:    e.Cut,
		Toxic:  e.Toxic,
		Shock:  e.Shock,
		Heat:   e.Heat(),
		Cold:   e.Cold(),
		Push:   e.Push(),
		Pull:   e.Pull(),
		Twist:  e.Twist,
		Heal:   e.Heal,
		Speed:  e.Speed,
	}
}

func mapOutcome(o combat.Outcome, youSide combat.Side) string {
	switch o {
	case combat.OutcomeDraw:
		return "draw"
	case combat.OutcomePlayerWin:
		if youSide == combat.SidePlayer {
			return "you_win"
		}
		return "foe_win"
	case combat.OutcomeFoeWin:
		if youSide == combat.SideFoe {
			return "you_win"
		}
		return "foe_win"
	default:
		return ""
	}
}

func mustJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "{}"
	}
	return strings.TrimSuffix(buf.String(), "\n")
}
