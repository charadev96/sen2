package sim

import (
	"fmt"
	"io/fs"
	"reflect"
	"strings"

	"github.com/charadev96/sen2/internal/state"
	"github.com/charadev96/sen2/sen"
)

// Check verifies structural and runtime invariants for an opponent factory:
// pointer receiver, metadata, unique meter/action/target IDs, valid TargetModes,
// embedded portrait presence, YAML state round-trip fidelity, determinism, and
// panic-free handling of ticks and basic effect probes.
func Check(factory sen.Factory) []error {
	if factory == nil {
		return []error{fmt.Errorf("nil opponent factory")}
	}
	opp := factory()
	if opp == nil {
		return []error{fmt.Errorf("factory returned nil opponent")}
	}

	var errs []error
	addErr := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}

	if rv := reflect.ValueOf(opp); rv.Kind() != reflect.Ptr {
		addErr("opponent %T must use a pointer receiver", opp)
	}
	if strings.TrimSpace(opp.Name()) == "" {
		addErr("Name() returned empty string")
	}
	if !opp.Alive() {
		addErr("fresh opponent is not Alive()")
	}

	// Meters: non-empty IDs, unique within each group.
	seenMeters := make(map[string]bool)
	for i, mt := range opp.Meters() {
		id := strings.TrimSpace(mt.ID)
		if id == "" {
			addErr("Meters()[%d] has empty ID", i)
			continue
		}
		key := strings.TrimSpace(mt.Group) + "\x00" + id
		if seenMeters[key] {
			if mt.Group != "" {
				addErr("duplicate meter ID %q in group %q", mt.ID, mt.Group)
			} else {
				addErr("duplicate meter ID %q", mt.ID)
			}
		}
		seenMeters[key] = true
	}

	// Actions: non-empty unique IDs, valid target modes, >= 1 usable action.
	seenActions := make(map[string]bool)
	usableCount := 0
	for i, a := range opp.Actions() {
		if strings.TrimSpace(a.ID) == "" {
			addErr("Actions()[%d] has empty ID", i)
			continue
		}
		if seenActions[a.ID] {
			addErr("duplicate action ID %q", a.ID)
		}
		seenActions[a.ID] = true
		if a.IsUsable() {
			usableCount++
		}
		switch a.Target.Kind {
		case sen.TargetNone, sen.TargetAll:
		case sen.TargetChoose:
			if a.Target.Min <= 0 || a.Target.Max < a.Target.Min {
				addErr("action %q has invalid Choose target range %d..%d", a.ID, a.Target.Min, a.Target.Max)
			}
		case sen.TargetRandom:
			if a.Target.Min <= 0 && a.Target.Max <= 0 {
				addErr("action %q has invalid Random target count", a.ID)
			}
		default:
			addErr("action %q has unsupported target kind %q", a.ID, a.Target.Kind)
		}
	}
	if usableCount == 0 {
		addErr("fresh opponent has no usable actions")
	}

	// Targets: non-empty unique IDs, non-nil Receive.
	seenTargets := make(map[string]bool)
	for i, t := range opp.Targets() {
		if strings.TrimSpace(t.ID) == "" {
			addErr("Targets()[%d] has empty ID", i)
			continue
		}
		if seenTargets[t.ID] {
			addErr("duplicate target ID %q", t.ID)
		}
		seenTargets[t.ID] = true
		if t.Receive == nil {
			addErr("target %q has nil Receive func", t.ID)
		}
	}

	// Portrait: if Portrait() returns a path, it must exist in PortraitFS().
	if p, ok := opp.(sen.Portrait); ok {
		if rel := strings.TrimSpace(p.Portrait()); rel != "" {
			fsys := p.PortraitFS()
			if fsys == nil {
				addErr("Portrait() returned %q but PortraitFS() is nil", rel)
			} else if _, err := fs.Stat(fsys, rel); err != nil {
				addErr("Portrait() %q not found in PortraitFS(): %v", rel, err)
			}
		}
	}

	// Serialization round-trip check (decode into a zero-valued struct so
	// ignored or mis-tagged exported fields are caught).
	if rv := reflect.ValueOf(opp); rv.Kind() == reflect.Ptr {
		if before, err := state.Snapshot(opp); err != nil {
			addErr("state snapshot failed: %v", err)
		} else if raw, err := state.EncodeWithID("check", opp); err != nil {
			addErr("state encode failed: %v", err)
		} else {
			restored := reflect.New(rv.Type().Elem()).Interface()
			if err := state.Decode(raw, restored); err != nil {
				addErr("state decode failed: %v", err)
			} else if after, err := state.Snapshot(restored); err != nil {
				addErr("restored state snapshot failed: %v", err)
			} else if diff := state.Diff(before, after); len(diff) > 0 {
				addErr("state round-trip mismatch: %v", diff)
			}
		}
	}

	// Smoke tests: ticks and effect probes must not panic, and ticks must be deterministic.
	if msg := safeRun(func() {
		a := factory()
		b := factory()
		RunTicks(a, 5, 42)
		RunTicks(b, 5, 42)
		sa, errA := state.Snapshot(a)
		sb, errB := state.Snapshot(b)
		if errA == nil && errB == nil {
			if diff := state.Diff(sa, sb); len(diff) > 0 {
				addErr("non-deterministic Tick under same seed: %v", diff)
			}
		}
	}); msg != "" {
		addErr("Tick panicked: %s", msg)
	}

	probeCases := []struct {
		name string
		eff  sen.Effect
	}{
		{"empty", sen.Effect{}},
		{"damage", sen.Effect{Blunt: 3, Pierce: 3, Cut: 3, Toxic: 2, Shock: 2, Thermal: 2, Force: 2, Twist: 2, Speed: 5}},
		{"cold_pull", sen.Effect{Thermal: -4, Force: -3, Speed: 5}},
		{"heal", sen.Effect{Heal: 5}},
	}
	for _, tc := range probeCases {
		if msg := safeRun(func() {
			if _, err := Probe(factory(), tc.eff, ProbeOpts{Seed: 42}); err != nil {
				addErr("probe %s failed: %v", tc.name, err)
			}
		}); msg != "" {
			addErr("probe %s panicked: %s", tc.name, msg)
		}
	}

	return errs
}

func safeRun(fn func()) (panicMsg string) {
	defer func() {
		if r := recover(); r != nil {
			panicMsg = fmt.Sprint(r)
		}
	}()
	fn()
	return ""
}
