package verification

import "runtime/debug"

// randSource is a dependency-free deterministic xorshift64* generator used by
// the interleaving drivers so stress runs are reproducible.
type randSource struct {
	state uint64
}

func newRand(seed int) *randSource {
	state := uint64(seed)*0x9e3779b97f4a7c15 + 0x9e3779b97f4a7c15
	if state == 0 {
		state = 1
	}
	return &randSource{state: state}
}

func (r *randSource) Intn(n int) int {
	if n <= 0 {
		return 0
	}
	x := r.state
	x ^= x >> 12
	x ^= x << 25
	x ^= x >> 27
	r.state = x
	return int((x*0x2545F4914F6CDD1D)>>58) % n
}

func debugStack() []byte {
	return debug.Stack()
}
