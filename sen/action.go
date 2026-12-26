package sen

// TargetSide identifies whose targets an action selects from.
type TargetSide string

const (
	TargetSideNone TargetSide = ""
	TargetSideFoe  TargetSide = "foe"
	TargetSideSelf TargetSide = "self"
)

// TargetKind describes how targets are selected before execution.
type TargetKind string

const (
	TargetNone   TargetKind = ""
	TargetChoose TargetKind = "choose"
	TargetAll    TargetKind = "all"
	TargetRandom TargetKind = "random"
)

// TargetMode declares the targeting rule for an action.
type TargetMode struct {
	Side       TargetSide `yaml:"side,omitempty"`
	Kind       TargetKind `yaml:"kind,omitempty"`
	Min        int        `yaml:"min,omitempty"`
	Max        int        `yaml:"max,omitempty"`
	Duplicates bool       `yaml:"duplicates,omitempty"`
}

// WithDuplicates returns a copy of TargetMode that allows selecting the same
// target more than once.
func (m TargetMode) WithDuplicates() TargetMode {
	m.Duplicates = true
	return m
}

// NeedsChoice reports whether the player or actor must explicitly pick targets.
func (m TargetMode) NeedsChoice() bool {
	return m.Kind == TargetChoose
}

var (
	// Self indicates an action that affects only the acting opponent without
	// selecting individual targets.
	Self = TargetMode{Side: TargetSideNone, Kind: TargetNone}
	// AllFoe targets every usable target on the foe.
	AllFoe = TargetMode{Side: TargetSideFoe, Kind: TargetAll}
	// AllSelf targets every usable self target (Action.Targets or actor.Targets).
	AllSelf = TargetMode{Side: TargetSideSelf, Kind: TargetAll}
)

// ChooseFoe requires choosing n usable targets on the foe.
func ChooseFoe(n int) TargetMode {
	return ChooseFoeRange(n, n)
}

// ChooseFoeRange requires choosing between minCount and maxCount usable foe targets.
func ChooseFoeRange(minCount, maxCount int) TargetMode {
	return TargetMode{Side: TargetSideFoe, Kind: TargetChoose, Min: minCount, Max: maxCount}
}

// RandomFoe targets n random usable targets on the foe.
func RandomFoe(n int) TargetMode {
	return TargetMode{Side: TargetSideFoe, Kind: TargetRandom, Min: n, Max: n}
}

// ChooseSelf requires choosing n usable self targets.
func ChooseSelf(n int) TargetMode {
	return ChooseSelfRange(n, n)
}

// ChooseSelfRange requires choosing between minCount and maxCount usable self targets.
func ChooseSelfRange(minCount, maxCount int) TargetMode {
	return TargetMode{Side: TargetSideSelf, Kind: TargetChoose, Min: minCount, Max: maxCount}
}

// RandomSelf targets n random usable self targets.
func RandomSelf(n int) TargetMode {
	return TargetMode{Side: TargetSideSelf, Kind: TargetRandom, Min: n, Max: n}
}

// Action defines a move an opponent can select on a turn.
type Action struct {
	ID      string
	Desc    string
	Target  TargetMode
	Usable  func() bool
	Targets func() []Target
	Run     func(ctx *Ctx) (Effect, Result)
	Counter func(ctx *Ctx, e Effect) (Effect, Result)
}

// IsUsable reports whether the action can currently be selected.
func (a Action) IsUsable() bool {
	return a.Usable == nil || a.Usable()
}

// Target defines a selectable target exposed by an opponent or an action.
type Target struct {
	ID      string
	Desc    string
	Usable  func() bool
	Receive func(ctx *Ctx, e Effect) Result
}

// IsUsable reports whether the target can currently be targeted.
func (t Target) IsUsable() bool {
	return t.Usable == nil || t.Usable()
}
