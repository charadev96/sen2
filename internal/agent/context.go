package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/zendev-sh/goai"
	"github.com/zendev-sh/goai/provider"

	"github.com/charadev96/sen2/internal/combat"
	"github.com/charadev96/sen2/internal/config"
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
	Turn    int              `json:"turn"`
	You     *actionDeltaJSON `json:"you,omitempty"`
	Foe     *actionDeltaJSON `json:"foe,omitempty"`
	Tick    *tickJSON        `json:"tick,omitempty"`
	Outcome string           `json:"outcome,omitempty"`
}

type jsonField struct {
	Key string
	Val any
}

func marshalOrderedObject(fields []jsonField) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)

	buf.WriteByte('{')
	for i, f := range fields {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := enc.Encode(f.Key); err != nil {
			return nil, err
		}
		// Strip trailing newline written by Encoder.Encode.
		buf.Truncate(buf.Len() - 1)
		buf.WriteByte(':')
		if err := enc.Encode(f.Val); err != nil {
			return nil, err
		}
		buf.Truncate(buf.Len() - 1)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

type narratorActionDeltaJSON struct {
	Action string
	Result sen.Result
	On     map[string]*sideEffectJSON
}

func (a narratorActionDeltaJSON) MarshalJSON() ([]byte, error) {
	fields := []jsonField{{Key: "action", Val: a.Action}}
	if a.Result != "" {
		fields = append(fields, jsonField{Key: "result", Val: a.Result})
	}
	for _, id := range sortedKeys(a.On) {
		fields = append(fields, jsonField{Key: "on_" + id, Val: a.On[id]})
	}
	return marshalOrderedObject(fields)
}

type narratorTurnDeltaJSON struct {
	Turn        int
	Actions     map[string]*narratorActionDeltaJSON
	Tick        map[string]map[string]string
	Combatants  map[string]profileJSON
	ActionDescs map[string]string
	TargetDescs map[string]map[string]string
	State       map[string]map[string]string
	Outcome     string
}

func (t narratorTurnDeltaJSON) MarshalJSON() ([]byte, error) {
	fields := []jsonField{{Key: "turn", Val: t.Turn}}
	for _, id := range sortedKeys(t.Actions) {
		fields = append(fields, jsonField{Key: id, Val: t.Actions[id]})
	}
	if len(t.Tick) > 0 {
		fields = append(fields, jsonField{Key: "tick", Val: t.Tick})
	}
	if len(t.Combatants) > 0 {
		fields = append(fields, jsonField{Key: "combatants", Val: t.Combatants})
	}
	if len(t.ActionDescs) > 0 {
		fields = append(fields, jsonField{Key: "action_descs", Val: t.ActionDescs})
	}
	if len(t.TargetDescs) > 0 {
		fields = append(fields, jsonField{Key: "target_descs", Val: t.TargetDescs})
	}
	if len(t.State) > 0 {
		fields = append(fields, jsonField{Key: "state", Val: t.State})
	}
	if t.Outcome != "" {
		fields = append(fields, jsonField{Key: "outcome", Val: t.Outcome})
	}
	return marshalOrderedObject(fields)
}

type narratorTurnStubJSON struct {
	Turn    int
	Actions map[string]string
}

func (s narratorTurnStubJSON) MarshalJSON() ([]byte, error) {
	fields := []jsonField{{Key: "turn", Val: s.Turn}}
	for _, id := range sortedKeys(s.Actions) {
		fields = append(fields, jsonField{Key: id, Val: s.Actions[id]})
	}
	return marshalOrderedObject(fields)
}

type openingJSON struct {
	Turn       int                          `json:"turn"`
	Event      string                       `json:"event"`
	Prompt     string                       `json:"prompt,omitempty"`
	Combatants map[string]profileJSON       `json:"combatants"`
	State      map[string]map[string]string `json:"state,omitempty"`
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
	Combatants  roleProfilesJSON  `json:"combatants"`
	RecentTurns []turnDeltaJSON   `json:"recent_turns,omitempty"`
	State       stateJSON         `json:"state"`
	Actions     []actorActionJSON `json:"actions"`
	Targets     *actorTargetsJSON `json:"targets,omitempty"`
}

func buildActorSystem(basePrompt string) string {
	var b strings.Builder
	b.WriteString("<role>\n")
	b.WriteString("You control `you` against `foe` in a simultaneous-turn duel.\n")
	b.WriteString("Choose one legal action from `actions`.\n")
	b.WriteString("</role>\n\n")
	if s := strings.TrimSpace(basePrompt); s != "" {
		b.WriteString(s)
		b.WriteString("\n\n")
	}
	b.WriteString("<output>\n")
	b.WriteString("If `target.kind` is \"none\", \"all\", or \"random\", return an empty `targets` array.\n")
	b.WriteString("If `target.kind` is \"choose\", pick between `target.min` and `target.max` IDs. No duplicates unless `target.duplicates` is true.\n")
	b.WriteString("If the chosen action lists `options`, pick target IDs from `options`. Otherwise pick from `targets.foe` (for `side:\"foe\"`) or `targets.self` (for `side:\"self\"`).\n")
	b.WriteString("</output>")
	return b.String()
}

func buildNarratorSystem(basePrompt string) string {
	var b strings.Builder
	b.WriteString("<role>\n")
	b.WriteString("You are narrating a simultaneous-turn duel.\n")
	b.WriteString("Narrate the latest given turn only.\n")
	b.WriteString("</role>")
	if s := strings.TrimSpace(basePrompt); s != "" {
		b.WriteString("\n\n")
		b.WriteString(s)
	}
	return b.String()
}

func buildOpeningSystem(basePrompt, openingPrompt string) string {
	var b strings.Builder
	b.WriteString("<role>\n")
	b.WriteString("You are narrating the opening of a simultaneous-turn duel.\n")
	b.WriteString("Establish the scene and combatants before the first exchange.\n")
	b.WriteString("</role>")
	if s := strings.TrimSpace(basePrompt); s != "" {
		b.WriteString("\n\n")
		b.WriteString(s)
	}
	if o := strings.TrimSpace(openingPrompt); o != "" {
		b.WriteString("\n\n")
		b.WriteString(o)
	}
	return b.String()
}

func appendPostMessages(msgs []provider.Message, post config.PostPrompt) []provider.Message {
	if s := strings.TrimSpace(post.System); s != "" {
		msgs = append(msgs, goai.SystemMessage(s))
	}
	if u := strings.TrimSpace(post.User); u != "" {
		msgs = append(msgs, goai.UserMessage(u))
	}
	if a := strings.TrimSpace(post.Assistant); a != "" {
		msgs = append(msgs, goai.AssistantMessage(a))
	}
	return msgs
}

func buildActorUserPrompt(m *combat.Match, youSide combat.Side, deltasWindow int) string {
	foeSide := combat.OtherSide(youSide)

	var recent []turnDeltaJSON
	if deltasWindow > 0 && len(m.History) > 0 {
		start := max(0, len(m.History)-deltasWindow)
		recent = make([]turnDeltaJSON, 0, len(m.History)-start)
		for _, d := range m.History[start:] {
			recent = append(recent, buildTurnDeltaJSON(d, youSide))
		}
	}

	usableActions := m.UsableActions(youSide)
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
					if !t.Disabled {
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
			for _, tgt := range m.UsableTargets(foeSide) {
				t.Foe = append(t.Foe, targetOptionJSON{ID: tgt.ID, Desc: tgt.Desc})
			}
		}
		if needSelfTargets {
			for _, tgt := range m.UsableTargets(youSide) {
				t.Self = append(t.Self, targetOptionJSON{ID: tgt.ID, Desc: tgt.Desc})
			}
		}
		if len(t.Foe) > 0 || len(t.Self) > 0 {
			targets = t
		}
	}

	youOpp := m.Opponent(youSide)
	foeOpp := m.Opponent(foeSide)

	payload := actorPromptJSON{
		Turn: m.Turn + 1,
		Combatants: roleProfilesJSON{
			You: profileJSON{Name: youOpp.Name(), Desc: youOpp.Desc()},
			Foe: profileJSON{Name: foeOpp.Name(), Desc: foeOpp.Desc()},
		},
		RecentTurns: recent,
		State: stateJSON{
			You: metersMap(youOpp),
			Foe: metersMap(foeOpp),
		},
		Actions: actions,
		Targets: targets,
	}
	return mustJSON(payload)
}

func narratorIDs(playerID, foeID string) (string, string) {
	pID := strings.TrimSpace(playerID)
	fID := strings.TrimSpace(foeID)
	if pID == "" {
		pID = "a"
	}
	if fID == "" {
		fID = "b"
	}
	if pID == fID {
		return pID + "_1", fID + "_2"
	}
	return pID, fID
}

func narratorCombatants(m *combat.Match, pID, fID string) map[string]profileJSON {
	return map[string]profileJSON{
		pID: {Name: m.Player.Name(), Desc: m.Player.Desc()},
		fID: {Name: m.Foe.Name(), Desc: m.Foe.Desc()},
	}
}

func buildOpeningPayload(m *combat.Match, pID, fID, userPrompt string, includeState bool) openingJSON {
	out := openingJSON{
		Turn:       0,
		Event:      "opening",
		Prompt:     strings.TrimSpace(userPrompt),
		Combatants: narratorCombatants(m, pID, fID),
	}
	if includeState {
		out.State = map[string]map[string]string{
			pID: metersMap(m.Player),
			fID: metersMap(m.Foe),
		}
	}
	return out
}

func buildOpeningMessages(m *combat.Match, playerID, foeID, userPrompt string) []provider.Message {
	pID, fID := narratorIDs(playerID, foeID)
	return []provider.Message{goai.UserMessage(mustJSON(buildOpeningPayload(m, pID, fID, userPrompt, true)))}
}

// buildNarratorMessages constructs multi-turn user/assistant history for
// narrating turnNum (1-indexed). postPlayer/postFoe provide post-turn meters
// for turnNum (falling back to current match meters if nil).
func buildNarratorMessages(
	m *combat.Match,
	playerID, foeID string,
	opening, openingPrompt string,
	turnNum int,
	messagesWindow, deltasWindow int,
	postPlayer, postFoe sen.Opponent,
) []provider.Message {
	pID, fID := narratorIDs(playerID, foeID)
	var msgs []provider.Message

	priorCount := turnNum - 1
	startTurn := 1
	if messagesWindow > 0 && priorCount > messagesWindow {
		startTurn = priorCount - messagesWindow + 1
	}

	// Include opening narration when it fits within the message window.
	if strings.TrimSpace(opening) != "" && (messagesWindow <= 0 || priorCount < messagesWindow) {
		msgs = append(msgs,
			goai.UserMessage(mustJSON(buildOpeningPayload(m, pID, fID, openingPrompt, false))),
			goai.AssistantMessage(strings.TrimSpace(opening)),
		)
	}

	for k := startTurn; k <= priorCount; k++ {
		d := m.History[k-1]
		var userContent string
		if deltasWindow > 0 && (turnNum-k) <= deltasWindow {
			userContent = mustJSON(buildNarratorTurnDeltaJSON(d, pID, fID))
		} else {
			acts := make(map[string]string, 2)
			if d.Actions.Player.Action != "" {
				acts[pID] = d.Actions.Player.Action
			}
			if d.Actions.Foe.Action != "" {
				acts[fID] = d.Actions.Foe.Action
			}
			userContent = mustJSON(narratorTurnStubJSON{
				Turn:    d.Turn,
				Actions: acts,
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
	cur := buildNarratorTurnDeltaJSON(curDelta, pID, fID)

	pOpp := postPlayer
	if pOpp == nil {
		pOpp = m.Player
	}
	fOpp := postFoe
	if fOpp == nil {
		fOpp = m.Foe
	}

	cur.Combatants = narratorCombatants(m, pID, fID)
	cur.ActionDescs = collectActionDescs(pID, fID, pOpp, fOpp, curDelta)
	cur.TargetDescs = collectTargetDescs(pID, fID, pOpp, fOpp, curDelta)
	cur.State = map[string]map[string]string{
		pID: metersMap(pOpp),
		fID: metersMap(fOpp),
	}

	msgs = append(msgs, goai.UserMessage(mustJSON(cur)))
	return msgs
}

func buildNarratorTurnDeltaJSON(d combat.TurnDelta, pKey, fKey string) narratorTurnDeltaJSON {
	actions := make(map[string]*narratorActionDeltaJSON, 2)
	if pa := buildNarratorActionDeltaJSON(d.Actions.Player, combat.SidePlayer, pKey, fKey, d.Deliveries); pa != nil {
		actions[pKey] = pa
	}
	if fa := buildNarratorActionDeltaJSON(d.Actions.Foe, combat.SideFoe, pKey, fKey, d.Deliveries); fa != nil {
		actions[fKey] = fa
	}

	out := narratorTurnDeltaJSON{
		Turn:    d.Turn,
		Outcome: mapNarratorOutcome(d.Outcome, pKey, fKey),
	}
	if len(actions) > 0 {
		out.Actions = actions
	}

	if d.Ticks != nil {
		tk := make(map[string]map[string]string, 2)
		if d.Ticks.Player != nil {
			if cm := changesMap(d.Ticks.Player.Diff); len(cm) > 0 {
				tk[pKey] = cm
			}
		}
		if d.Ticks.Foe != nil {
			if cm := changesMap(d.Ticks.Foe.Diff); len(cm) > 0 {
				tk[fKey] = cm
			}
		}
		if len(tk) > 0 {
			out.Tick = tk
		}
	}

	return out
}

func buildNarratorActionDeltaJSON(
	a combat.ActionDelta,
	actorSide combat.Side,
	pKey, fKey string,
	deliveries []combat.DeliveryDelta,
) *narratorActionDeltaJSON {
	if a.Action == "" {
		return nil
	}

	onPlayer := &sideEffectJSON{}
	onFoe := &sideEffectJSON{}

	selfTarget := onPlayer
	if actorSide == combat.SideFoe {
		selfTarget = onFoe
	}
	selfTarget.Changed = changesMap(a.Diff)
	selfTarget.Notes = a.Notes

	for _, del := range deliveries {
		if del.From != actorSide {
			continue
		}
		dst := onFoe
		if del.To == combat.SidePlayer {
			dst = onPlayer
		}
		applyDeliveryEffect(dst, del, a.Targets)
	}

	on := make(map[string]*sideEffectJSON, 2)
	if !onPlayer.empty() {
		on[pKey] = onPlayer
	}
	if !onFoe.empty() {
		on[fKey] = onFoe
	}

	res := &narratorActionDeltaJSON{
		Action: a.Action,
		Result: a.Result,
	}
	if len(on) > 0 {
		res.On = on
	}
	return res
}

func applyDeliveryEffect(dst *sideEffectJSON, del combat.DeliveryDelta, intended []string) {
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
	} else if len(intended) > 0 {
		dst.Intended = intended
	}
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
		applyDeliveryEffect(dst, del, a.Targets)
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

func collectActionDescs(pKey, fKey string, pOpp, fOpp sen.Opponent, d combat.TurnDelta) map[string]string {
	out := make(map[string]string)
	if id := d.Actions.Player.Action; id != "" {
		for _, a := range pOpp.Actions() {
			if a.ID == id && a.Desc != "" {
				out[pKey] = a.Desc
				break
			}
		}
	}
	if id := d.Actions.Foe.Action; id != "" {
		for _, a := range fOpp.Actions() {
			if a.ID == id && a.Desc != "" {
				out[fKey] = a.Desc
				break
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func collectTargetDescs(pKey, fKey string, pOpp, fOpp sen.Opponent, d combat.TurnDelta) map[string]map[string]string {
	pIDs := make(map[string]bool)
	fIDs := make(map[string]bool)

	for _, del := range d.Deliveries {
		set := fIDs
		if del.To == combat.SidePlayer {
			set = pIDs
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
	if pd := lookup(pOpp, pIDs); len(pd) > 0 {
		res[pKey] = pd
	}
	if fd := lookup(fOpp, fIDs); len(fd) > 0 {
		res[fKey] = fd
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
		key := m.ID
		if g := strings.TrimSpace(m.Group); g != "" {
			key = g + "." + m.ID
		}
		out[key] = m.Display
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

func mapNarratorOutcome(o combat.Outcome, pID, fID string) string {
	switch o {
	case combat.OutcomeDraw:
		return "draw"
	case combat.OutcomePlayerWin:
		return pID + "_win"
	case combat.OutcomeFoeWin:
		return fID + "_win"
	default:
		return ""
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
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
