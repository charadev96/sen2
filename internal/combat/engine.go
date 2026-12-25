package combat

import (
	"fmt"
	"math/rand/v2"
	"slices"

	"github.com/charadev96/sen2/internal/state"
	"github.com/charadev96/sen2/sen"
)

// Match drives simultaneous turn-based combat between two opponents and records
// a structured delta log for every turn.
type Match struct {
	Player  sen.Opponent
	Foe     sen.Opponent
	Turn    int
	Seed    uint64
	Outcome Outcome
	History []TurnDelta

	rng *rand.Rand
}

// NewMatch initializes a deterministic match between player and foe.
func NewMatch(player, foe sen.Opponent, seed uint64) *Match {
	return &Match{
		Player:  player,
		Foe:     foe,
		Seed:    seed,
		Outcome: evaluateOutcome(player.Alive(), foe.Alive()),
		rng:     rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
	}
}

// Opponent returns the combatant for the given side.
func (m *Match) Opponent(side Side) sen.Opponent {
	if side == SideFoe {
		return m.Foe
	}
	return m.Player
}

// UsableActions returns all actions currently usable by side.
func (m *Match) UsableActions(side Side) []sen.Action {
	all := m.Opponent(side).Actions()
	out := make([]sen.Action, 0, len(all))
	for _, a := range all {
		if a.IsUsable() {
			out = append(out, a)
		}
	}
	return out
}

// UsableTargets returns all targets currently targetable on side.
func (m *Match) UsableTargets(side Side) []sen.Target {
	all := m.Opponent(side).Targets()
	out := make([]sen.Target, 0, len(all))
	for _, t := range all {
		if t.IsUsable() {
			out = append(out, t)
		}
	}
	return out
}

// Step validates both sides' choices and resolves one simultaneous turn.
// If validation fails, neither combatant nor the match RNG is modified.
func (m *Match) Step(playerChoice, foeChoice Choice) (TurnDelta, error) {
	if m.Outcome != OutcomeOngoing {
		return TurnDelta{}, fmt.Errorf("match already finished: %s", m.Outcome)
	}

	pAction, pUsableTargets, err := validateChoice(SidePlayer, m.Player, m.Foe, playerChoice)
	if err != nil {
		return TurnDelta{}, err
	}
	fAction, fUsableTargets, err := validateChoice(SideFoe, m.Foe, m.Player, foeChoice)
	if err != nil {
		return TurnDelta{}, err
	}

	m.Turn++
	pTargets := m.resolveTargets(pAction.Target, playerChoice.Targets, pUsableTargets)
	fTargets := m.resolveTargets(fAction.Target, foeChoice.Targets, fUsableTargets)

	// Phase 1: Execute both actions before delivering any outgoing effects.
	pOut, pActionDelta, err := runAction(m.Player, pAction, pTargets, sen.NewCtx(m.rng, m.Turn))
	if err != nil {
		return TurnDelta{}, fmt.Errorf("player action %q: %w", pAction.ID, err)
	}
	fOut, fActionDelta, err := runAction(m.Foe, fAction, fTargets, sen.NewCtx(m.rng, m.Turn))
	if err != nil {
		return TurnDelta{}, fmt.Errorf("foe action %q: %w", fAction.ID, err)
	}

	delta := TurnDelta{
		Turn: m.Turn,
		Actions: ActionDeltas{
			Player: pActionDelta,
			Foe:    fActionDelta,
		},
	}

	// Phase 2: Deliver outgoing effects symmetrically.
	if !pOut.Empty() && len(pTargets) > 0 {
		d, err := deliver(SidePlayer, SideFoe, m.Foe, fAction, pOut, pTargets, sen.NewCtx(m.rng, m.Turn))
		if err != nil {
			return TurnDelta{}, fmt.Errorf("deliver player -> foe: %w", err)
		}
		delta.Deliveries = append(delta.Deliveries, d)
	}
	if !fOut.Empty() && len(fTargets) > 0 {
		d, err := deliver(SideFoe, SidePlayer, m.Player, pAction, fOut, fTargets, sen.NewCtx(m.rng, m.Turn))
		if err != nil {
			return TurnDelta{}, fmt.Errorf("deliver foe -> player: %w", err)
		}
		delta.Deliveries = append(delta.Deliveries, d)
	}

	// Phase 3: End-of-turn ticks.
	pTick, err := runTick(m.Player, sen.NewCtx(m.rng, m.Turn))
	if err != nil {
		return TurnDelta{}, fmt.Errorf("player tick: %w", err)
	}
	fTick, err := runTick(m.Foe, sen.NewCtx(m.rng, m.Turn))
	if err != nil {
		return TurnDelta{}, fmt.Errorf("foe tick: %w", err)
	}
	if pTick != nil || fTick != nil {
		delta.Ticks = &TickDeltas{
			Player: pTick,
			Foe:    fTick,
		}
	}

	// Phase 4: Evaluate match outcome.
	m.Outcome = evaluateOutcome(m.Player.Alive(), m.Foe.Alive())
	if m.Outcome != OutcomeOngoing {
		delta.Outcome = m.Outcome
	}

	m.History = append(m.History, delta)
	return delta, nil
}

func validateChoice(side Side, actor, defender sen.Opponent, choice Choice) (sen.Action, []sen.Target, error) {
	var found *sen.Action
	for _, a := range actor.Actions() {
		if a.ID == choice.Action {
			aCopy := a
			found = &aCopy
			break
		}
	}
	if found == nil {
		return sen.Action{}, nil, fmt.Errorf("%s: unknown action %q", side, choice.Action)
	}
	if !found.IsUsable() {
		return sen.Action{}, nil, fmt.Errorf("%s: action %q is not usable", side, choice.Action)
	}

	usable := make([]sen.Target, 0)
	usableIDs := make(map[string]struct{})
	for _, t := range defender.Targets() {
		if t.IsUsable() {
			usable = append(usable, t)
			usableIDs[t.ID] = struct{}{}
		}
	}

	switch found.Target.Kind {
	case "", sen.TargetSelf, sen.TargetAllFoe, sen.TargetRandomFoe:
		if len(choice.Targets) > 0 {
			return sen.Action{}, nil, fmt.Errorf("%s: action %q does not accept explicit targets", side, found.ID)
		}
		if found.Target.Kind == sen.TargetRandomFoe && found.Target.Count <= 0 {
			return sen.Action{}, nil, fmt.Errorf("%s: action %q has invalid random target count %d", side, found.ID, found.Target.Count)
		}
	case sen.TargetChoose:
		if found.Target.Count <= 0 {
			return sen.Action{}, nil, fmt.Errorf("%s: action %q has invalid target count %d", side, found.ID, found.Target.Count)
		}
		want := min(found.Target.Count, len(usable))
		if len(choice.Targets) != want {
			return sen.Action{}, nil, fmt.Errorf("%s: action %q requires %d target(s), got %d", side, found.ID, want, len(choice.Targets))
		}
		seen := make(map[string]struct{}, len(choice.Targets))
		for _, tid := range choice.Targets {
			if _, ok := usableIDs[tid]; !ok {
				return sen.Action{}, nil, fmt.Errorf("%s: target %q is not available", side, tid)
			}
			if _, dup := seen[tid]; dup {
				return sen.Action{}, nil, fmt.Errorf("%s: duplicate target %q", side, tid)
			}
			seen[tid] = struct{}{}
		}
	default:
		return sen.Action{}, nil, fmt.Errorf("%s: unsupported target mode %q", side, found.Target.Kind)
	}

	return *found, usable, nil
}

func (m *Match) resolveTargets(mode sen.TargetMode, chosen []string, usable []sen.Target) []string {
	switch mode.Kind {
	case "", sen.TargetSelf:
		return nil
	case sen.TargetChoose:
		return slices.Clone(chosen)
	case sen.TargetAllFoe:
		out := make([]string, len(usable))
		for i, t := range usable {
			out[i] = t.ID
		}
		return out
	case sen.TargetRandomFoe:
		count := min(mode.Count, len(usable))
		if count <= 0 {
			return nil
		}
		perm := m.rng.Perm(len(usable))
		out := make([]string, count)
		for i := range count {
			out[i] = usable[perm[i]].ID
		}
		return out
	default:
		return nil
	}
}

func runAction(opp sen.Opponent, action sen.Action, targetIDs []string, ctx *sen.Ctx) (sen.Effect, ActionDelta, error) {
	before, err := state.Snapshot(opp)
	if err != nil {
		return sen.Effect{}, ActionDelta{}, err
	}

	var (
		eff sen.Effect
		res sen.Result
	)
	if action.Run != nil {
		eff, res = action.Run(ctx)
	} else {
		res = sen.Success
	}

	after, err := state.Snapshot(opp)
	if err != nil {
		return sen.Effect{}, ActionDelta{}, err
	}

	return eff, ActionDelta{
		Action:  action.ID,
		Targets: targetIDs,
		Result:  res,
		Effect:  eff,
		Diff:    state.Diff(before, after),
		Notes:   ctx.TakeNotes(),
	}, nil
}

func deliver(
	from, to Side,
	defender sen.Opponent,
	defAction sen.Action,
	eff sen.Effect,
	targetIDs []string,
	ctx *sen.Ctx,
) (DeliveryDelta, error) {
	delta := DeliveryDelta{
		From:   from,
		To:     to,
		Effect: eff,
	}

	// 1. Active same-turn counter on defender's chosen action.
	if defAction.Counter != nil {
		before, err := state.Snapshot(defender)
		if err != nil {
			return DeliveryDelta{}, err
		}
		nextEff, res := defAction.Counter(ctx, eff)
		after, err := state.Snapshot(defender)
		if err != nil {
			return DeliveryDelta{}, err
		}
		eff = nextEff
		delta.Counter = &StepDelta{
			By:     defAction.ID,
			Result: res,
			Effect: eff,
			Diff:   state.Diff(before, after),
			Notes:  ctx.TakeNotes(),
		}
		if eff.Empty() {
			return delta, nil
		}
	}

	// 2. Passive or persistent intercept on defender.
	if ic, ok := defender.(sen.Interceptor); ok {
		before, err := state.Snapshot(defender)
		if err != nil {
			return DeliveryDelta{}, err
		}
		prevEff := eff
		nextEff, res := ic.Intercept(ctx, eff)
		after, err := state.Snapshot(defender)
		if err != nil {
			return DeliveryDelta{}, err
		}
		diff := state.Diff(before, after)
		notes := ctx.TakeNotes()
		eff = nextEff

		if res != sen.None || eff != prevEff || len(diff) > 0 || len(notes) > 0 {
			delta.Intercept = &StepDelta{
				Result: res,
				Effect: eff,
				Diff:   diff,
				Notes:  notes,
			}
		}
		if eff.Empty() {
			return delta, nil
		}
	}

	// 3. Deliver remaining effect to each selected target.
	targetsByID := make(map[string]sen.Target)
	for _, t := range defender.Targets() {
		targetsByID[t.ID] = t
	}

	for _, tid := range targetIDs {
		target, ok := targetsByID[tid]
		if !ok || target.Receive == nil {
			continue
		}
		before, err := state.Snapshot(defender)
		if err != nil {
			return DeliveryDelta{}, err
		}
		res := target.Receive(ctx, eff)
		after, err := state.Snapshot(defender)
		if err != nil {
			return DeliveryDelta{}, err
		}
		delta.Targets = append(delta.Targets, TargetDelta{
			ID:     tid,
			Result: res,
			Diff:   state.Diff(before, after),
			Notes:  ctx.TakeNotes(),
		})
	}

	return delta, nil
}

func runTick(opp sen.Opponent, ctx *sen.Ctx) (*TickDelta, error) {
	ticker, ok := opp.(sen.Ticker)
	if !ok {
		return nil, nil
	}

	before, err := state.Snapshot(opp)
	if err != nil {
		return nil, err
	}
	ticker.Tick(ctx)
	after, err := state.Snapshot(opp)
	if err != nil {
		return nil, err
	}

	diff := state.Diff(before, after)
	notes := ctx.TakeNotes()
	if len(diff) == 0 && len(notes) == 0 {
		return nil, nil
	}
	return &TickDelta{
		Diff:  diff,
		Notes: notes,
	}, nil
}

func evaluateOutcome(playerAlive, foeAlive bool) Outcome {
	switch {
	case !playerAlive && !foeAlive:
		return OutcomeDraw
	case playerAlive && !foeAlive:
		return OutcomePlayerWin
	case !playerAlive && foeAlive:
		return OutcomeFoeWin
	default:
		return OutcomeOngoing
	}
}
