package task

import (
	"bytes"
	"errors"
	"reflect"
	"testing"

	impl "gsb/batch67-go-game-av-06"
)

func allocConfig() impl.AllocConfig {
	return impl.AllocConfig{BandCount: 4, FrameBits: 100, BorrowLimit: 20, ReserveCap: 40}
}

func newAllocator(cfg impl.AllocConfig) *impl.PsychoacousticBitAlloc {
	return impl.NewPsychoacousticBitAlloc(cfg)
}

func audioFrame(id int, lines []int64, tonal []bool) impl.AudioFrame {
	return impl.AudioFrame{FrameID: id, Lines: lines, Tonal: tonal}
}

func mustSubmit(t *testing.T, a *impl.PsychoacousticBitAlloc, frame impl.AudioFrame) impl.AllocResult {
	t.Helper()
	res, err := a.SubmitFrame(frame)
	if err != nil {
		t.Fatalf("SubmitFrame(%d) failed: %v", frame.FrameID, err)
	}
	return res
}

func toneFrame(id int) impl.AudioFrame {
	return audioFrame(id,
		[]int64{0, 0, 40, 40, 0, 0, 0, 0},
		[]bool{false, false, true, true, false, false, false, false})
}

func TestConfigValidation(t *testing.T) {
	bad := []impl.AllocConfig{
		{BandCount: 0, FrameBits: 100, ReserveCap: 10},
		{BandCount: impl.MaxBands + 1, FrameBits: 100, ReserveCap: 10},
		{BandCount: 4, FrameBits: 0, ReserveCap: 10},
		{BandCount: 4, FrameBits: impl.MaxFrameBits + 1, ReserveCap: 10},
		{BandCount: 4, FrameBits: 100, BorrowLimit: 30, ReserveCap: 10},
		{BandCount: 4, FrameBits: 100, ReserveCap: -1},
	}
	frame := toneFrame(1)
	for i, cfg := range bad {
		_, err := newAllocator(cfg).SubmitFrame(frame)
		if !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("case %d config %+v error = %v, want ErrInvalidConfig", i, cfg, err)
		}
	}
	cfg := allocConfig()
	if got := newAllocator(cfg).Config(); got != cfg {
		t.Fatalf("Config = %+v, want %+v", got, cfg)
	}
}

func TestFrameValidation(t *testing.T) {
	a := newAllocator(allocConfig())
	cases := []impl.AudioFrame{
		audioFrame(1, []int64{1, 2, 3}, []bool{false, false, false}),
		audioFrame(1, []int64{1, 2, 3, 4, 5, 6, 7, 8}, []bool{false}),
		audioFrame(1, []int64{1, -2, 0, 0, 0, 0, 0, 0}, make([]bool, 8)),
	}
	for i, frame := range cases {
		if _, err := a.SubmitFrame(frame); !errors.Is(err, impl.ErrInvalidFrame) {
			t.Fatalf("case %d error = %v, want ErrInvalidFrame", i, err)
		}
	}
}

func TestFrameOrder(t *testing.T) {
	a := newAllocator(allocConfig())
	if _, err := a.SubmitFrame(toneFrame(5)); err != nil {
		t.Fatalf("SubmitFrame(5) failed: %v", err)
	}
	if _, err := a.SubmitFrame(toneFrame(5)); !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("repeated frame error = %v, want ErrFrameOrder", err)
	}
	if _, err := a.SubmitFrame(toneFrame(4)); !errors.Is(err, impl.ErrFrameOrder) {
		t.Fatalf("older frame error = %v, want ErrFrameOrder", err)
	}
	if _, err := a.SubmitFrame(toneFrame(6)); err != nil {
		t.Fatalf("SubmitFrame(6) failed: %v", err)
	}
}

func TestModelVersion(t *testing.T) {
	a := newAllocator(allocConfig())
	if err := a.SetModelVersion(0); !errors.Is(err, impl.ErrBadModelVersion) {
		t.Fatalf("version 0 error = %v, want ErrBadModelVersion", err)
	}
	if err := a.SetModelVersion(4); !errors.Is(err, impl.ErrBadModelVersion) {
		t.Fatalf("version 4 error = %v, want ErrBadModelVersion", err)
	}
	if err := a.SetModelVersion(2); err != nil {
		t.Fatalf("SetModelVersion(2) failed: %v", err)
	}
	if got := a.ModelVersion(); got != 2 {
		t.Fatalf("ModelVersion = %d, want 2", got)
	}
}

func TestBandEnergySplit(t *testing.T) {
	a := newAllocator(allocConfig())
	mustSubmit(t, a, audioFrame(1,
		[]int64{10, 20, 5, 7, 100, 0, 0, 0},
		[]bool{true, false, false, false, false, false, false, false}))
	if got := a.LastResult().Bands[0].Energy; got != 30 {
		t.Fatalf("band 0 energy = %d, want 30", got)
	}
	if got := a.LastResult().Bands[1].Energy; got != 12 {
		t.Fatalf("band 1 energy = %d, want 12", got)
	}
	plan, err := a.BandAlloc(2)
	if err != nil {
		t.Fatalf("BandAlloc(2) failed: %v", err)
	}
	if plan.Energy != 100 {
		t.Fatalf("BandAlloc(2) energy = %d, want 100", plan.Energy)
	}
}

func TestMaskingSpreadsFromTone(t *testing.T) {
	a := newAllocator(allocConfig())
	res := mustSubmit(t, a, toneFrame(1))
	if got := res.Bands[0].Allowed; got != 20 {
		t.Fatalf("band 0 allowed = %d, want 20", got)
	}
	if got := res.Bands[1].Allowed; got != 40 {
		t.Fatalf("band 1 allowed = %d, want 40", got)
	}
	if got := res.Bands[2].Allowed; got != 20 {
		t.Fatalf("band 2 allowed = %d, want 20", got)
	}
	if !res.Bands[3].Zeroed {
		t.Fatalf("band 3 = %+v, want a zero-energy band", res.Bands[3])
	}
}

func TestScaleFromAllowedNoise(t *testing.T) {
	a := newAllocator(impl.AllocConfig{BandCount: 2, FrameBits: 100})
	mustSubmit(t, a, audioFrame(1, []int64{500, 500, 0, 0}, make([]bool, 4)))
	plan, err := a.BandAlloc(0)
	if err != nil {
		t.Fatalf("BandAlloc(0) failed: %v", err)
	}
	if plan.Scale != 1 {
		t.Fatalf("band 0 scale = %d, want 1 for energy 1000 and allowed 500", plan.Scale)
	}
	if plan.Bits != 10 {
		t.Fatalf("band 0 bits = %d, want 10", plan.Bits)
	}
}

func TestBitCostPerBand(t *testing.T) {
	a := newAllocator(impl.AllocConfig{BandCount: 2, FrameBits: 100})
	res := mustSubmit(t, a, audioFrame(1, []int64{500, 500, 0, 0}, make([]bool, 4)))
	if res.Bands[0].Bits != 10 {
		t.Fatalf("band 0 bits = %d, want 10", res.Bands[0].Bits)
	}
	if res.Bands[1].Bits != 0 || !res.Bands[1].Zeroed {
		t.Fatalf("band 1 = %+v, want zero bits and zeroed", res.Bands[1])
	}
	if res.TotalBits != 10 {
		t.Fatalf("total bits = %d, want 10", res.TotalBits)
	}
}

func TestBudgetCoarsening(t *testing.T) {
	a := newAllocator(impl.AllocConfig{BandCount: 4, FrameBits: 6})
	res := mustSubmit(t, a, audioFrame(1, []int64{50, 50, 50, 50, 50, 50, 50, 50}, make([]bool, 8)))
	if !res.Coarsened {
		t.Fatalf("result = %+v, want a coarsened frame", res)
	}
	if res.TotalBits > 6 {
		t.Fatalf("total bits = %d, want at most 6", res.TotalBits)
	}
	for _, b := range res.Bands {
		if b.Bits != 0 && b.Scale != impl.MaxScale {
			t.Fatalf("band %d = %+v, want the coarsest scalefactor on every funded band", b.Band, b)
		}
	}
	if stats := a.Stats(); stats.Coarsenings != 1 || stats.Frames != 1 {
		t.Fatalf("stats = %+v, want one frame and one coarsening", stats)
	}
}

func TestPartialAllocationZeroesBands(t *testing.T) {
	a := newAllocator(impl.AllocConfig{BandCount: 4, FrameBits: 6})
	res := mustSubmit(t, a, audioFrame(1, []int64{50, 50, 50, 50, 50, 50, 50, 50}, make([]bool, 8)))
	zeroed := 0
	for _, b := range res.Bands {
		if b.Zeroed {
			zeroed++
			if b.Bits != 0 {
				t.Fatalf("zeroed band %d still spends %d bits", b.Band, b.Bits)
			}
		}
	}
	if zeroed != 3 {
		t.Fatalf("zeroed bands = %d, want 3", zeroed)
	}
	if res.Bands[0].Zeroed {
		t.Fatal("the lowest band index won the tie and must be funded first")
	}
}

func TestDeterministicResult(t *testing.T) {
	frame := audioFrame(3,
		[]int64{10, 40, 80, 30, 5, 0, 60, 20},
		[]bool{false, true, true, false, false, false, true, false})
	first := mustSubmit(t, newAllocator(allocConfig()), frame)
	second := mustSubmit(t, newAllocator(allocConfig()), frame)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("two runs of the same frame differ:\n%+v\n%+v", first, second)
	}
}

func TestReserveAccumulates(t *testing.T) {
	a := newAllocator(allocConfig())
	res := mustSubmit(t, a, toneFrame(1))
	if res.TotalBits != 10 {
		t.Fatalf("total bits = %d, want 10", res.TotalBits)
	}
	if got := a.Reserve(); got != 40 {
		t.Fatalf("reserve = %d, want the 40 bit cap", got)
	}
	if got := a.Debt(); got != 0 {
		t.Fatalf("debt = %d, want 0", got)
	}
	if stats := a.Stats(); stats.TotalBits != 10 || stats.Frames != 1 {
		t.Fatalf("stats = %+v, want one frame with 10 bits", stats)
	}
}

func TestDebtDeductedNextFrame(t *testing.T) {
	a := newAllocator(allocConfig())
	mustSubmit(t, a, toneFrame(1))
	second := mustSubmit(t, a, toneFrame(2))
	if second.Borrowed != 20 || second.Budget != 120 {
		t.Fatalf("second frame borrowed %d with budget %d, want 20/120", second.Borrowed, second.Budget)
	}
	if got := a.Debt(); got != 20 {
		t.Fatalf("debt after borrowing = %d, want 20", got)
	}
	third := mustSubmit(t, a, toneFrame(3))
	if third.Borrowed != 0 || third.Budget != 80 {
		t.Fatalf("third frame borrowed %d with budget %d, want 0/80 while the debt is owed", third.Borrowed, third.Budget)
	}
	if got := a.Debt(); got != 0 {
		t.Fatalf("debt after repayment = %d, want 0", got)
	}
}

func TestSnapshotRestoreReserve(t *testing.T) {
	cfg := allocConfig()
	first := newAllocator(cfg)
	mustSubmit(t, first, toneFrame(1))
	data, err := first.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := newAllocator(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Reserve() != first.Reserve() {
		t.Fatalf("restored reserve = %d, want %d", restored.Reserve(), first.Reserve())
	}
	want := mustSubmit(t, first, toneFrame(2))
	got := mustSubmit(t, restored, toneFrame(2))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resumed frame differs:\n%+v\n%+v", got, want)
	}
}

func TestRestoreRejectsMalformed(t *testing.T) {
	a := newAllocator(allocConfig())
	mustSubmit(t, a, toneFrame(1))
	for _, payload := range [][]byte{nil, []byte("not-a-snapshot"), bytes.Repeat([]byte{0xff}, 8)} {
		if err := a.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%d bytes) error = %v, want ErrBadSnapshot", len(payload), err)
		}
	}
	if got := a.LastResult().FrameID; got != 1 {
		t.Fatalf("last frame after bad restore = %d, want 1", got)
	}
}
