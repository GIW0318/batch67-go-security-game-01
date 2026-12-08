package task

import "math/rand"

func xwNewRand(seed int64) *rand.Rand { return rand.New(rand.NewSource(seed)) }

func xwCRCBytes(seed byte, n int) []byte {
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = seed + byte(i*7+3)
	}
	return buf
}
