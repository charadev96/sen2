package sen

// Result describes the outcome of an action, counter, intercept, or hit step.
type Result string

const (
	None    Result = ""
	Success Result = "success"
	Fail    Result = "fail"
	Hit     Result = "hit"
	Miss    Result = "miss"
	Dodged  Result = "dodged"
	Blocked Result = "blocked"
)

// Effect is the payload delivered from an acting opponent to a target.
type Effect struct {
	// Direct damage channels (non-negative magnitudes).
	Blunt  int `yaml:"blunt,omitempty"`
	Pierce int `yaml:"pierce,omitempty"`
	Cut    int `yaml:"cut,omitempty"`
	Toxic  int `yaml:"toxic,omitempty"`
	Shock  int `yaml:"shock,omitempty"`

	// Mutually exclusive signed axes.
	// Thermal: > 0 heat, < 0 cold.
	// Force:   > 0 push, < 0 pull.
	Thermal int `yaml:"thermal,omitempty"`
	Force   int `yaml:"force,omitempty"`

	// Non-damage channels and delivery properties (non-negative).
	Twist int `yaml:"twist,omitempty"`
	Heal  int `yaml:"heal,omitempty"`
	Speed int `yaml:"speed,omitempty"`
}

// Heat returns the positive heat magnitude of Thermal.
func (e Effect) Heat() int {
	return max(0, e.Thermal)
}

// Cold returns the positive cold magnitude of Thermal.
func (e Effect) Cold() int {
	return max(0, -e.Thermal)
}

// Push returns the positive push magnitude of Force.
func (e Effect) Push() int {
	return max(0, e.Force)
}

// Pull returns the positive pull magnitude of Force.
func (e Effect) Pull() int {
	return max(0, -e.Force)
}

// Damage returns the combined magnitude of all direct damage channels
// (Blunt, Pierce, Cut, Toxic, Shock, and Thermal heat/cold).
// Force, Twist, Heal, and Speed are excluded.
func (e Effect) Damage() int {
	return e.Blunt + e.Pierce + e.Cut + e.Toxic + e.Shock + e.Heat() + e.Cold()
}

// Empty reports whether all channels of the effect are zero.
func (e Effect) Empty() bool {
	return e == (Effect{})
}

// IsZero implements zero-value checks for YAML omitempty encoding.
func (e Effect) IsZero() bool {
	return e.Empty()
}
