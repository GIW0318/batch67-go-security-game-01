package task

import "math/rand"

// newDeterministicRNG returns a small deterministic *rand.Rand without
// depending on the acceptance driver's seed convention.
func newDeterministicRNG(seed int64) *rand.Rand {
	return rand.New(rand.NewSource(seed))
}
