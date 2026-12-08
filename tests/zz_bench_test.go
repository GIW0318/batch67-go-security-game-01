package task

import (
	impl "gsb/batch67-go-game-av-06"
	"testing"
)

func BenchmarkSubmit(b *testing.B) {
	a := impl.NewPsychoacousticBitAlloc(impl.AllocConfig{BandCount: 8, FrameBits: 200, BorrowLimit: 20, ReserveCap: 80})
	f := func(id int) impl.AudioFrame {
		l := make([]int64, 16)
		t := make([]bool, 16)
		for i := range l {
			l[i] = int64(1 + i*13)
			t[i] = i%2 == 0
		}
		return impl.AudioFrame{FrameID: id, Lines: l, Tonal: t}
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := a.SubmitFrame(f(i + 1)); err != nil {
			b.Fatal(err)
		}
	}
}
