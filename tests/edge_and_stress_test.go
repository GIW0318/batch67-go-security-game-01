package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-av-06"
)

func quietFrame(id, bands int) impl.AudioFrame {
	n := bands * impl.LinesPerBand
	return impl.AudioFrame{FrameID: id, Lines: make([]int64, n), Tonal: make([]bool, n)}
}

func fullFrame(id, bands int) impl.AudioFrame {
	n := bands * impl.LinesPerBand
	lines := make([]int64, n)
	tonal := make([]bool, n)
	for i := range lines {
		lines[i] = int64(30 + (i*37)%900)
		tonal[i] = i%2 == 0
	}
	return impl.AudioFrame{FrameID: id, Lines: lines, Tonal: tonal}
}

func TestBandRangeAndEmptyTail(t *testing.T) {
	a := newAllocator(allocConfig())
	res := mustSubmit(t, a, quietFrame(1, 4))
	for _, b := range res.Bands {
		if !b.Zeroed || b.Bits != 0 {
			t.Fatalf("silent band %+v must be zeroed and free", b)
		}
	}
	for _, band := range []int{-1, 4, 99} {
		if _, err := a.BandAlloc(band); !errors.Is(err, impl.ErrBandRange) {
			t.Fatalf("BandAlloc(%d) error = %v, want ErrBandRange", band, err)
		}
	}
	if got, err := a.BandAlloc(0); err != nil || got.Band != 0 {
		t.Fatalf("BandAlloc(0) = %+v, %v", got, err)
	}
}

func TestNilAndMismatchedSlicesRejected(t *testing.T) {
	a := newAllocator(allocConfig())
	if _, err := a.SubmitFrame(impl.AudioFrame{FrameID: 1}); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("nil slices error = %v, want ErrInvalidFrame", err)
	}
	good := quietFrame(1, 4)
	good.Tonal = make([]bool, 7)
	if _, err := a.SubmitFrame(good); !errors.Is(err, impl.ErrInvalidFrame) {
		t.Fatalf("mismatched tonal length error = %v, want ErrInvalidFrame", err)
	}
}

func TestMaxBoundaryConfigAndFrameBits(t *testing.T) {
	cfg := impl.AllocConfig{BandCount: impl.MaxBands, FrameBits: impl.MaxFrameBits, ReserveCap: 100}
	a := newAllocator(cfg)
	res := mustSubmit(t, a, fullFrame(1, impl.MaxBands))
	if res.TotalBits <= 0 || res.TotalBits > res.Budget {
		t.Fatalf("boundary frame total=%d budget=%d", res.TotalBits, res.Budget)
	}
}

func TestInterleavedSnapshotsKeepState(t *testing.T) {
	cfg := allocConfig()
	a := newAllocator(cfg)
	mustSubmit(t, a, toneFrame(1))
	snap1, err := a.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	mustSubmit(t, a, toneFrame(2))
	snap2, err := a.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	first := newAllocator(cfg)
	if err := first.Restore(snap1); err != nil {
		t.Fatalf("restore snap1: %v", err)
	}
	if first.LastResult().FrameID != 1 {
		t.Fatalf("snap1 frame = %d, want 1", first.LastResult().FrameID)
	}
	second := newAllocator(cfg)
	if err := second.Restore(snap2); err != nil {
		t.Fatalf("restore snap2: %v", err)
	}
	if second.LastResult().FrameID != 2 {
		t.Fatalf("snap2 frame = %d, want 2", second.LastResult().FrameID)
	}
	// Restoring an older snapshot onto a live allocator fully rewinds it.
	if err := a.Restore(snap1); err != nil {
		t.Fatalf("rewind: %v", err)
	}
	if a.LastResult().FrameID != 1 {
		t.Fatalf("rewound frame = %d, want 1", a.LastResult().FrameID)
	}
	next := mustSubmit(t, a, toneFrame(2))
	if next.FrameID != 2 {
		t.Fatalf("post-rewind frame = %d, want 2", next.FrameID)
	}
}

func TestRestoreRejectsForeignConfig(t *testing.T) {
	a := newAllocator(allocConfig())
	mustSubmit(t, a, toneFrame(1))
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	foreign := newAllocator(impl.AllocConfig{BandCount: 2, FrameBits: 100})
	if err := foreign.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("foreign restore error = %v, want ErrBadSnapshot", err)
	}
}

func TestModelVersionsAllValidAndDeterministic(t *testing.T) {
	for _, v := range []int{1, 2, 3} {
		a := newAllocator(allocConfig())
		if err := a.SetModelVersion(v); err != nil {
			t.Fatalf("version %d: %v", v, err)
		}
		if got := a.ModelVersion(); got != v {
			t.Fatalf("ModelVersion = %d, want %d", got, v)
		}
		r1 := mustSubmit(t, a, fullFrame(1, 4))
		other := newAllocator(allocConfig())
		if err := other.SetModelVersion(v); err != nil {
			t.Fatalf("version %d: %v", v, err)
		}
		r2 := mustSubmit(t, other, fullFrame(1, 4))
		if !equalResults(r1, r2) {
			t.Fatalf("version %d not deterministic:\n%+v\n%+v", v, r1, r2)
		}
	}
}

func equalResults(x, y impl.AllocResult) bool {
	if x.FrameID != y.FrameID || x.TotalBits != y.TotalBits || x.Budget != y.Budget ||
		x.Borrowed != y.Borrowed || x.Debt != y.Debt || x.Reserve != y.Reserve ||
		x.Coarsened != y.Coarsened || len(x.Bands) != len(y.Bands) {
		return false
	}
	for i := range x.Bands {
		if x.Bands[i] != y.Bands[i] {
			return false
		}
	}
	return true
}

func TestHalvedBudgetNeverOverruns(t *testing.T) {
	const bands = 4
	cfg := impl.AllocConfig{BandCount: bands, FrameBits: 8, BorrowLimit: 0, ReserveCap: 0}
	a := newAllocator(cfg)
	for id := 1; id <= 500; id++ {
		res := mustSubmit(t, a, fullFrame(id, bands))
		if res.TotalBits > res.Budget {
			t.Fatalf("frame %d overrun: total=%d budget=%d", id, res.TotalBits, res.Budget)
		}
		zeroedEnergetic, total := 0, 0
		for _, b := range res.Bands {
			if b.Energy == 0 {
				continue
			}
			total++
			if b.Zeroed {
				zeroedEnergetic++
			}
		}
		if zeroedEnergetic > total/2 {
			t.Fatalf("frame %d zeroed %d of %d energetic bands, cap %d", id, zeroedEnergetic, total, total/2)
		}
	}
}

func TestConcurrentAccessNoRace(t *testing.T) {
	a := newAllocator(allocConfig())
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(off int) {
			defer wg.Done()
			for id := off*1000 + 1; id <= off*1000+200; id++ {
				_, _ = a.SubmitFrame(toneFrame(id))
				_ = a.Stats()
				_ = a.Reserve()
				_, _ = a.Snapshot()
			}
		}(g)
	}
	wg.Wait()
	if got := a.Stats().Frames; got <= 0 {
		t.Fatalf("frames processed = %d, want > 0", got)
	}
}
