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
	Blunt  int `yaml:"blunt,omitempty"`
	Pierce int `yaml:"pierce,omitempty"`
	Slash  int `yaml:"slash,omitempty"`
	Burn   int `yaml:"burn,omitempty"`
	Shock  int `yaml:"shock,omitempty"`
	Toxic  int `yaml:"toxic,omitempty"`
}

// Sum returns the combined magnitude of all effect channels.
func (e Effect) Sum() int {
	return e.Blunt + e.Pierce + e.Slash + e.Burn + e.Shock + e.Toxic
}

// Empty reports whether all channels of the effect are zero.
func (e Effect) Empty() bool {
	return e == (Effect{})
}

// IsZero implements zero-value checks for YAML omitempty encoding.
func (e Effect) IsZero() bool {
	return e.Empty()
}
