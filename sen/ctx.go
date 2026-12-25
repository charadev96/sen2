package sen

import "math/rand/v2"

// Ctx carries deterministic turn-scoped randomness and step notes into
// opponent callbacks.
type Ctx struct {
	rng   *rand.Rand
	turn  int
	notes []string
}

// NewCtx creates a turn context backed by rng.
func NewCtx(rng *rand.Rand, turn int) *Ctx {
	if rng == nil {
		rng = rand.New(rand.NewPCG(0, 0))
	}
	return &Ctx{
		rng:  rng,
		turn: turn,
	}
}

// Turn returns the current 1-indexed turn number.
func (c *Ctx) Turn() int {
	return c.turn
}

// Chance returns true with the given percentage probability (0..100).
func (c *Ctx) Chance(percent int) bool {
	if percent <= 0 {
		return false
	}
	if percent >= 100 {
		return true
	}
	return c.rng.IntN(100) < percent
}

// Dist returns a uniformly distributed integer in the inclusive range [a, b].
// Arguments may be passed in either order.
func (c *Ctx) Dist(a, b int) int {
	if a > b {
		a, b = b, a
	}
	if a == b {
		return a
	}
	return a + c.rng.IntN(b-a+1)
}

// IntN returns a pseudo-random integer in [0, n).
func (c *Ctx) IntN(n int) int {
	return c.rng.IntN(n)
}

// Note records a short contextual note for the current resolution step.
func (c *Ctx) Note(msg string) {
	if msg != "" {
		c.notes = append(c.notes, msg)
	}
}

// TakeNotes returns and clears accumulated notes for the current step.
func (c *Ctx) TakeNotes() []string {
	if len(c.notes) == 0 {
		return nil
	}
	out := c.notes
	c.notes = nil
	return out
}
