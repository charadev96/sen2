package sen

// TargetKind describes how an action selects targets before execution.
type TargetKind string

const (
	TargetSelf      TargetKind = "self"
	TargetChoose    TargetKind = "choose"
	TargetAllFoe    TargetKind = "all_foe"
	TargetRandomFoe TargetKind = "random_foe"
)

// TargetMode declares the targeting rule for an action.
type TargetMode struct {
	Kind  TargetKind `yaml:"kind"`
	Count int        `yaml:"count,omitempty"`
}

var (
	// Self indicates an action that affects only the acting opponent.
	Self = TargetMode{Kind: TargetSelf}
	// AllFoe indicates an action that targets every usable foe target.
	AllFoe = TargetMode{Kind: TargetAllFoe}
)

// Choose indicates an action that requires choosing n usable foe targets.
func Choose(n int) TargetMode {
	return TargetMode{Kind: TargetChoose, Count: n}
}

// RandomFoe indicates an action that targets n random usable foe targets.
func RandomFoe(n int) TargetMode {
	return TargetMode{Kind: TargetRandomFoe, Count: n}
}

// Action defines a move an opponent can select on a turn.
type Action struct {
	ID      string
	Desc    string
	Target  TargetMode
	Usable  func() bool
	Run     func(ctx *Ctx) (Effect, Result)
	Counter func(ctx *Ctx, e Effect) (Effect, Result)
}

// IsUsable reports whether the action can currently be selected.
func (a Action) IsUsable() bool {
	return a.Usable == nil || a.Usable()
}

// Target defines a hittable part or surface exposed by an opponent.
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
