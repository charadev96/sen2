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

// OtherSide returns the opposing side.
func OtherSide(side Side) Side {
	if side == SideFoe {
		return SidePlayer
	}
	return SideFoe
}

// Portrait returns the optional portrait path for the given side, or "".
func (m *Match) Portrait(side Side) string {
	if p, ok := m.Opponent(side).(sen.Portrait); ok {
		return p.Portrait()
	}
	return ""
}

// UsableActions returns all actions currently usable by side.
func (m *Match) UsableActions(side Side) []sen.Action {
	all := m.Opponent(side).Actions()
	out := make([]sen.Action, 0, len(all))
	for _, a := range all {
		if !a.Disabled {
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
		if !t.Disabled {
			out = append(out, t)
		}
	}
	return out
}

// ActionTargets returns the full target pool (usable and unusable) for action
// when performed by side.
func (m *Match) ActionTargets(side Side, action sen.Action) []sen.Target {
	return targetPool(m.Opponent(side), m.Opponent(OtherSide(side)), action)
}

// ValidateChoice verifies that choice is legal for side in the current match state.
func (m *Match) ValidateChoice(side Side, choice Choice) error {
	if m.Outcome != OutcomeOngoing {
		return fmt.Errorf("match already finished: %s", m.Outcome)
	}
	_, _, err := validateChoice(side, m.Opponent(side), m.Opponent(OtherSide(side)), choice)
	return err
}

// Restore replaces both combatants, turn counter, and history while keeping the
// match seed and re-seeding deterministic RNG for the restored turn.
func (m *Match) Restore(player, foe sen.Opponent, turn int, history []TurnDelta) {
	m.Player = player
	m.Foe = foe
	m.Turn = turn
	m.History = history
	m.Outcome = evaluateOutcome(player.Alive(), foe.Alive())
	s := m.Seed ^ (uint64(turn) * 0x9e3779b97f4a7c15)
	m.rng = rand.New(rand.NewPCG(s, s^0x9e3779b97f4a7c15))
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

	// Phase 2: Deliver effects symmetrically (to foe or self depending on TargetMode).
	if pDelivery, ok, err := m.maybeDeliver(SidePlayer, pAction, fAction, pOut, pActionDelta.Result, pTargets); err != nil {
		return TurnDelta{}, err
	} else if ok {
		delta.Deliveries = append(delta.Deliveries, pDelivery)
	}

	if fDelivery, ok, err := m.maybeDeliver(SideFoe, fAction, pAction, fOut, fActionDelta.Result, fTargets); err != nil {
		return TurnDelta{}, err
	} else if ok {
		delta.Deliveries = append(delta.Deliveries, fDelivery)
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

func (m *Match) maybeDeliver(
	actorSide Side,
	actorAction, defenderAction sen.Action,
	eff sen.Effect,
	runRes sen.Result,
	targetIDs []string,
) (DeliveryDelta, bool, error) {
	if len(targetIDs) == 0 || runRes == sen.Fail {
		return DeliveryDelta{}, false, nil
	}

	actor := m.Opponent(actorSide)
	foeSide := OtherSide(actorSide)
	foe := m.Opponent(foeSide)

	switch actorAction.Target.Side {
	case sen.TargetSideFoe:
		if eff.Empty() {
			return DeliveryDelta{}, false, nil
		}
		pool := targetPool(actor, foe, actorAction)
		d, err := deliverToFoe(actorSide, foeSide, foe, defenderAction, eff, targetIDs, pool, sen.NewCtx(m.rng, m.Turn))
		if err != nil {
			return DeliveryDelta{}, false, fmt.Errorf("deliver %s -> %s: %w", actorSide, foeSide, err)
		}
		return d, true, nil

	case sen.TargetSideSelf:
		if eff.Empty() && actorAction.Targets == nil {
			return DeliveryDelta{}, false, nil
		}
		pool := targetPool(actor, foe, actorAction)
		d, err := deliverToSelf(actorSide, actor, eff, targetIDs, pool, sen.NewCtx(m.rng, m.Turn))
		if err != nil {
			return DeliveryDelta{}, false, fmt.Errorf("deliver %s -> %s: %w", actorSide, actorSide, err)
		}
		return d, true, nil

	default:
		return DeliveryDelta{}, false, nil
	}
}

func targetPool(actor, defender sen.Opponent, action sen.Action) []sen.Target {
	if action.Targets != nil {
		return action.Targets()
	}
	switch action.Target.Side {
	case sen.TargetSideSelf:
		return actor.Targets()
	case sen.TargetSideFoe:
		return defender.Targets()
	default:
		return nil
	}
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
	if found.Disabled {
		return sen.Action{}, nil, fmt.Errorf("%s: action %q is not usable", side, choice.Action)
	}

	mode := found.Target
	if mode.Kind == sen.TargetNone || mode.Side == sen.TargetSideNone {
		if len(choice.Targets) > 0 {
			return sen.Action{}, nil, fmt.Errorf("%s: action %q does not accept targets", side, found.ID)
		}
		return *found, nil, nil
	}

	if mode.Side != sen.TargetSideFoe && mode.Side != sen.TargetSideSelf {
		return sen.Action{}, nil, fmt.Errorf("%s: unsupported target side %q", side, mode.Side)
	}

	pool := targetPool(actor, defender, *found)
	usable := make([]sen.Target, 0, len(pool))
	usableIDs := make(map[string]struct{}, len(pool))
	for _, t := range pool {
		if !t.Disabled {
			usable = append(usable, t)
			usableIDs[t.ID] = struct{}{}
		}
	}

	switch mode.Kind {
	case sen.TargetAll:
		if len(choice.Targets) > 0 {
			return sen.Action{}, nil, fmt.Errorf("%s: action %q does not accept explicit targets", side, found.ID)
		}
	case sen.TargetRandom:
		if len(choice.Targets) > 0 {
			return sen.Action{}, nil, fmt.Errorf("%s: action %q does not accept explicit targets", side, found.ID)
		}
		if mode.Max <= 0 && mode.Min <= 0 {
			return sen.Action{}, nil, fmt.Errorf("%s: action %q has invalid random target count", side, found.ID)
		}
	case sen.TargetChoose:
		if mode.Min <= 0 || mode.Max < mode.Min {
			return sen.Action{}, nil, fmt.Errorf("%s: action %q has invalid target range %d..%d", side, found.ID, mode.Min, mode.Max)
		}

		minWant, maxWant := mode.Min, mode.Max
		if len(usable) == 0 {
			minWant, maxWant = 0, 0
		} else if !mode.Duplicates {
			minWant = min(minWant, len(usable))
			maxWant = min(maxWant, len(usable))
		}

		if len(choice.Targets) < minWant || len(choice.Targets) > maxWant {
			if minWant == maxWant {
				return sen.Action{}, nil, fmt.Errorf("%s: action %q requires %d target(s), got %d", side, found.ID, minWant, len(choice.Targets))
			}
			return sen.Action{}, nil, fmt.Errorf("%s: action %q requires %d..%d target(s), got %d", side, found.ID, minWant, maxWant, len(choice.Targets))
		}

		seen := make(map[string]struct{}, len(choice.Targets))
		for _, tid := range choice.Targets {
			if _, ok := usableIDs[tid]; !ok {
				return sen.Action{}, nil, fmt.Errorf("%s: target %q is not available", side, tid)
			}
			if !mode.Duplicates {
				if _, dup := seen[tid]; dup {
					return sen.Action{}, nil, fmt.Errorf("%s: duplicate target %q", side, tid)
				}
				seen[tid] = struct{}{}
			}
		}
	default:
		return sen.Action{}, nil, fmt.Errorf("%s: unsupported target kind %q", side, mode.Kind)
	}

	return *found, usable, nil
}

func (m *Match) resolveTargets(mode sen.TargetMode, chosen []string, usable []sen.Target) []string {
	if mode.Kind == sen.TargetNone || mode.Side == sen.TargetSideNone {
		return nil
	}

	switch mode.Kind {
	case sen.TargetChoose:
		return slices.Clone(chosen)
	case sen.TargetAll:
		out := make([]string, len(usable))
		for i, t := range usable {
			out[i] = t.ID
		}
		return out
	case sen.TargetRandom:
		if len(usable) == 0 {
			return nil
		}
		count := mode.Max
		if count <= 0 {
			count = mode.Min
		}
		if mode.Duplicates {
			out := make([]string, count)
			for i := range count {
				out[i] = usable[m.rng.IntN(len(usable))].ID
			}
			return out
		}
		count = min(count, len(usable))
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
	before, err := state.PublicSnapshot(opp)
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

	after, err := state.PublicSnapshot(opp)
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

func deliverToFoe(
	from, to Side,
	defender sen.Opponent,
	defAction sen.Action,
	eff sen.Effect,
	targetIDs []string,
	pool []sen.Target,
	ctx *sen.Ctx,
) (DeliveryDelta, error) {
	delta := DeliveryDelta{
		From:   from,
		To:     to,
		Effect: eff,
	}

	// 1. Active same-turn counter on defender's chosen action.
	if defAction.Counter != nil {
		before, err := state.PublicSnapshot(defender)
		if err != nil {
			return DeliveryDelta{}, err
		}
		nextEff, res := defAction.Counter(ctx, eff)
		after, err := state.PublicSnapshot(defender)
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
		before, err := state.PublicSnapshot(defender)
		if err != nil {
			return DeliveryDelta{}, err
		}
		prevEff := eff
		nextEff, res := ic.Intercept(ctx, eff)
		after, err := state.PublicSnapshot(defender)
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
	targets, err := deliverTargets(defender, eff, targetIDs, pool, ctx)
	if err != nil {
		return DeliveryDelta{}, err
	}
	delta.Targets = targets
	return delta, nil
}

func deliverToSelf(
	side Side,
	actor sen.Opponent,
	eff sen.Effect,
	targetIDs []string,
	pool []sen.Target,
	ctx *sen.Ctx,
) (DeliveryDelta, error) {
	targets, err := deliverTargets(actor, eff, targetIDs, pool, ctx)
	if err != nil {
		return DeliveryDelta{}, err
	}
	return DeliveryDelta{
		From:    side,
		To:      side,
		Effect:  eff,
		Targets: targets,
	}, nil
}

func deliverTargets(
	recipient sen.Opponent,
	eff sen.Effect,
	targetIDs []string,
	pool []sen.Target,
	ctx *sen.Ctx,
) ([]TargetDelta, error) {
	targetsByID := make(map[string]sen.Target, len(pool))
	for _, t := range pool {
		targetsByID[t.ID] = t
	}

	out := make([]TargetDelta, 0, len(targetIDs))
	for _, tid := range targetIDs {
		target, ok := targetsByID[tid]
		if !ok || target.Receive == nil {
			continue
		}
		before, err := state.PublicSnapshot(recipient)
		if err != nil {
			return nil, err
		}
		res := target.Receive(ctx, eff)
		after, err := state.PublicSnapshot(recipient)
		if err != nil {
			return nil, err
		}
		out = append(out, TargetDelta{
			ID:     tid,
			Result: res,
			Diff:   state.Diff(before, after),
			Notes:  ctx.TakeNotes(),
		})
	}
	return out, nil
}

func runTick(opp sen.Opponent, ctx *sen.Ctx) (*TickDelta, error) {
	ticker, ok := opp.(sen.Ticker)
	if !ok {
		return nil, nil
	}

	before, err := state.PublicSnapshot(opp)
	if err != nil {
		return nil, err
	}
	ticker.Tick(ctx)
	after, err := state.PublicSnapshot(opp)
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
