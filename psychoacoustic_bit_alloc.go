package task

import (
	"bytes"
	"encoding/gob"
	"errors"
	"sync"
)

// Errors reported while analysing one frame and allocating its bit budget.
var (
	ErrInvalidConfig   = errors.New("invalid allocator config")
	ErrInvalidFrame    = errors.New("invalid audio frame")
	ErrFrameOrder      = errors.New("frame id out of order")
	ErrBandRange       = errors.New("band index out of range")
	ErrBadModelVersion = errors.New("unsupported masking model version")
	ErrBadSnapshot     = errors.New("malformed allocator snapshot")
)

// Hard limits of the allocator.
const (
	MaxBands     = 8
	MaxFrameBits = 4096
	MaxScale     = 7
	LinesPerBand = 2

	// defaultModelVersion is used until SetModelVersion picks another one.
	defaultModelVersion = 1
	// fineBitCost is spent by the two finest scalefactors; coarser scalefactors
	// cost one fewer bit per coarsening step beyond scalefactor one.
	fineBitCost = 10
	// snapshotMagic lets Restore reject payloads that were never produced by
	// Snapshot.
	snapshotMagic = "paba-snapshot-v1"
)

// AllocConfig bounds one allocator instance. BandCount is the number of
// critical bands, FrameBits the base per-frame budget, BorrowLimit the maximum
// bits a single frame may borrow from the reserve and ReserveCap the maximum
// size of that reserve.
type AllocConfig struct {
	BandCount   int
	FrameBits   int
	BorrowLimit int
	ReserveCap  int
}

// AudioFrame carries the spectral lines of one frame. Lines and Tonal have the
// same length, BandCount*LinesPerBand, and the two lines of a band are adjacent.
// A Tonal flag separates tonal line energy from noise line energy.
type AudioFrame struct {
	FrameID int
	Lines   []int64
	Tonal   []bool
}

// BandPlan is the per-band outcome: the merged energy, the allowed noise after
// masking and the absolute threshold, the chosen scalefactor and the bits spent.
type BandPlan struct {
	Band    int
	Energy  int64
	Allowed int64
	Scale   int
	Bits    int
	Zeroed  bool
}

// AllocResult reports the allocation of one frame together with the reserve and
// debt accounting that moves to the next frame.
type AllocResult struct {
	FrameID   int
	Bands     []BandPlan
	TotalBits int
	Budget    int
	Borrowed  int
	Debt      int
	Reserve   int
	Coarsened bool
}

// AllocStats reports how much work the allocator has done.
type AllocStats struct {
	Frames       int
	BandsZeroed  int
	TotalBits    int
	Coarsenings  int
	ModelVersion int
}

// snapshotState is the gob payload behind Snapshot/Restore.
type snapshotState struct {
	Magic        string
	Config       AllocConfig
	Reserve      int
	Debt         int
	LastFrameID  int
	Started      bool
	ModelVersion int
	Stats        AllocStats
	Last         AllocResult
}

// PsychoacousticBitAlloc owns the reserve, the outstanding debt and the last
// per-band plan of the frame stream.
type PsychoacousticBitAlloc struct {
	cfg          AllocConfig
	mu           sync.Mutex
	reserve      int
	debt         int
	lastFrameID  int
	started      bool
	modelVersion int
	stats        AllocStats
	last         AllocResult
}

// NewPsychoacousticBitAlloc builds an allocator for the given limits. The
// configuration is validated when the first frame is submitted.
func NewPsychoacousticBitAlloc(cfg AllocConfig) *PsychoacousticBitAlloc {
	return &PsychoacousticBitAlloc{cfg: cfg, modelVersion: defaultModelVersion}
}

// Config returns the limits the allocator was built with.
func (a *PsychoacousticBitAlloc) Config() AllocConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// validateConfig locks nothing and must be called while holding the mutex.
func (a *PsychoacousticBitAlloc) validateConfig() error {
	c := a.cfg
	if c.BandCount <= 0 || c.BandCount > MaxBands {
		return ErrInvalidConfig
	}
	if c.FrameBits <= 0 || c.FrameBits > MaxFrameBits {
		return ErrInvalidConfig
	}
	if c.BorrowLimit < 0 || c.BorrowLimit > c.ReserveCap {
		return ErrInvalidConfig
	}
	if c.ReserveCap < 0 {
		return ErrInvalidConfig
	}
	return nil
}

// SetModelVersion selects the masking model version, from 1 to 3. The version
// is stored in snapshots so a resumed stream keeps the same model.
func (a *PsychoacousticBitAlloc) SetModelVersion(version int) error {
	if version < 1 || version > 3 {
		return ErrBadModelVersion
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.modelVersion = version
	return nil
}

// ModelVersion returns the masking model version currently in use.
func (a *PsychoacousticBitAlloc) ModelVersion() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.modelVersion
}

// bitCost maps a scalefactor to its bit cost. Scalefactors 0 and 1 both spend
// fineBitCost bits; every coarser step beyond scalefactor one saves one bit.
// A zeroed band is handled separately by the caller and spends nothing.
func bitCost(scale int) int {
	if scale < 0 {
		scale = 0
	}
	if scale > MaxScale {
		scale = MaxScale
	}
	if scale <= 1 {
		return fineBitCost
	}
	return fineBitCost - (scale - 1)
}

// fineScale returns the finest scalefactor (smallest s) whose quantisation
// noise stays at or below allowed. A scalefactor of s coarsens the band by a
// factor of 2^s, so its noise floor is energy / 2^s.
func fineScale(energy, allowed int64) int {
	for s := 0; s <= MaxScale; s++ {
		if noiseFloor(energy, s) <= allowed {
			return s
		}
	}
	return MaxScale
}

// noiseFloor is the quantisation noise introduced by scalefactor s.
func noiseFloor(energy int64, scale int) int64 {
	return energy / int64(int64(1)<<uint(scale))
}

// SubmitFrame validates one frame, merges its lines into critical bands,
// spreads the masking thresholds, selects scalefactors and allocates the frame
// budget.
func (a *PsychoacousticBitAlloc) SubmitFrame(frame AudioFrame) (AllocResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if err := a.validateConfig(); err != nil {
		return AllocResult{}, err
	}
	wantLines := a.cfg.BandCount * LinesPerBand
	if len(frame.Lines) != wantLines || len(frame.Tonal) != wantLines {
		return AllocResult{}, ErrInvalidFrame
	}
	for _, v := range frame.Lines {
		if v < 0 {
			return AllocResult{}, ErrInvalidFrame
		}
	}
	if a.started && frame.FrameID <= a.lastFrameID {
		return AllocResult{}, ErrFrameOrder
	}

	bands := make([]BandPlan, a.cfg.BandCount)
	tonalBand := make([]bool, a.cfg.BandCount)
	for band := 0; band < a.cfg.BandCount; band++ {
		base := band * LinesPerBand
		bands[band].Band = band
		bands[band].Energy = frame.Lines[base] + frame.Lines[base+1]
		tonalBand[band] = frame.Tonal[base] || frame.Tonal[base+1]
		// Absolute threshold: a band without signal energy is inaudible and is
		// zeroed outright, so the quiet high-frequency tail never spends a
		// single bit and cannot raise an audible noise floor.
		bands[band].Allowed = bands[band].Energy / 2
	}

	// Masking spread. A masker raises the allowed noise floor of its
	// neighbours. Tonal maskers always spread (near = E/4, with a two-band tail
	// of E/8 under model 2+); model 3 also lets weaker noise maskers spread at
	// E/8. The model version therefore changes the spread reach and the masker
	// classes that contribute.
	spread := func(source int) {
		if bands[source].Energy == 0 {
			return
		}
		tonal := tonalBand[source]
		if !tonal && a.modelVersion < 3 {
			return
		}
		energy := bands[source].Energy
		near := energy / 4
		if !tonal {
			near = energy / 8
		}
		far := energy / 8
		add := func(target int, contribution int64) {
			if target < 0 || target >= a.cfg.BandCount {
				return
			}
			bands[target].Allowed += contribution
		}
		add(source-1, near)
		add(source+1, near)
		if a.modelVersion >= 2 {
			add(source-2, far)
			add(source+2, far)
		}
	}
	for band := 0; band < a.cfg.BandCount; band++ {
		spread(band)
	}

	active := 0
	idealBits := 0
	for band := range bands {
		if bands[band].Energy == 0 {
			// Inaudible band: spend nothing and keep the noise floor at zero.
			bands[band].Zeroed = true
			bands[band].Scale = MaxScale
			bands[band].Bits = 0
			continue
		}
		active++
		bands[band].Scale = fineScale(bands[band].Energy, bands[band].Allowed)
		bands[band].Bits = bitCost(bands[band].Scale)
		idealBits += bands[band].Bits
	}

	// Settle the debt owed by a previous borrow. Repayment is taken out of this
	// frame's base budget and returned to the reserve it was drawn from.
	debtRepaid := a.debt
	budget := a.cfg.FrameBits - debtRepaid
	a.debt = 0
	if budget < 0 {
		budget = 0
	}
	borrowed := 0
	if debtRepaid == 0 && a.cfg.BorrowLimit > 0 && a.reserve >= a.cfg.ReserveCap {
		// When the reserve is saturated and no debt is outstanding, a frame may
		// tap the full per-frame allowance. The draw creates matching debt,
		// repaid out of the next frame's settled budget, and pulls the reserve
		// down by the same amount so it has room to accumulate again.
		borrowed = a.cfg.BorrowLimit
		a.reserve -= borrowed
		a.debt = borrowed
		budget += borrowed
	}

	coarsened := false
	if idealBits > budget {
		// Emergency reallocation: fund the lowest, most perceptually important
		// bands at the coarsest scalefactor and zero the rest. This is
		// deterministic and guarantees the frame never overruns its budget.
		coarsened = true
		cost := bitCost(MaxScale)
		funded := 0
		if cost > 0 {
			funded = budget / cost
		}
		if funded > active {
			funded = active
		}
		activeSeen := 0
		for band := range bands {
			if bands[band].Zeroed {
				continue
			}
			if activeSeen < funded {
				bands[band].Scale = MaxScale
				bands[band].Bits = cost
			} else {
				bands[band].Zeroed = true
				bands[band].Scale = MaxScale
				bands[band].Bits = 0
			}
			activeSeen++
		}
	}

	totalBits := 0
	zeroedNow := 0
	for band := range bands {
		totalBits += bands[band].Bits
		if bands[band].Zeroed {
			zeroedNow++
		}
	}

	// Bank the unused portion of this frame's own base budget (and any debt
	// repayment that was not needed), capped at ReserveCap. Borrowed headroom is
	// never re-deposited: it is tracked as outstanding debt instead.
	ownBudget := a.cfg.FrameBits
	if ownBudget > budget {
		ownBudget = budget
	}
	spentOwn := totalBits
	if spentOwn > ownBudget {
		spentOwn = ownBudget
	}
	leftover := ownBudget - spentOwn
	a.reserve += leftover
	if a.reserve > a.cfg.ReserveCap {
		a.reserve = a.cfg.ReserveCap
	}

	result := AllocResult{
		FrameID:   frame.FrameID,
		Bands:     bands,
		TotalBits: totalBits,
		Budget:    budget,
		Borrowed:  borrowed,
		Debt:      a.debt,
		Reserve:   a.reserve,
		Coarsened: coarsened,
	}

	a.lastFrameID = frame.FrameID
	a.started = true
	a.last = result
	a.stats.Frames++
	a.stats.BandsZeroed += zeroedNow
	a.stats.TotalBits += totalBits
	if coarsened {
		a.stats.Coarsenings++
	}
	a.stats.ModelVersion = a.modelVersion

	return result, nil
}

// LastResult returns the allocation produced for the most recent accepted
// frame.
func (a *PsychoacousticBitAlloc) LastResult() AllocResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	return cloneResult(a.last)
}

// BandAlloc returns the plan of a single band of the most recent frame.
func (a *PsychoacousticBitAlloc) BandAlloc(band int) (BandPlan, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if band < 0 || band >= a.cfg.BandCount {
		return BandPlan{}, ErrBandRange
	}
	if !a.started || band >= len(a.last.Bands) {
		return BandPlan{}, ErrBandRange
	}
	return a.last.Bands[band], nil
}

// Reserve returns the bits currently held in the reserve.
func (a *PsychoacousticBitAlloc) Reserve() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reserve
}

// Debt returns the bits borrowed by the previous frame that are still owed.
func (a *PsychoacousticBitAlloc) Debt() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.debt
}

// Stats returns frame, zeroed-band, bit and coarsening counters.
func (a *PsychoacousticBitAlloc) Stats() AllocStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stats
}

func cloneResult(in AllocResult) AllocResult {
	out := in
	if in.Bands != nil {
		out.Bands = append([]BandPlan(nil), in.Bands...)
	}
	return out
}

// Snapshot exports the reserve, debt, last scalefactors, frame cursor, model
// version and counters.
func (a *PsychoacousticBitAlloc) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	state := snapshotState{
		Magic:        snapshotMagic,
		Config:       a.cfg,
		Reserve:      a.reserve,
		Debt:         a.debt,
		LastFrameID:  a.lastFrameID,
		Started:      a.started,
		ModelVersion: a.modelVersion,
		Stats:        a.stats,
		Last:         cloneResult(a.last),
	}
	var buf bytes.Buffer
	enc := gob.NewEncoder(&buf)
	if err := enc.Encode(state); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Restore replaces the whole allocator state from a snapshot.
func (a *PsychoacousticBitAlloc) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var state snapshotState
	dec := gob.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&state); err != nil {
		return ErrBadSnapshot
	}
	if state.Magic != snapshotMagic || state.Config != a.cfg {
		return ErrBadSnapshot
	}
	if state.ModelVersion < 1 || state.ModelVersion > 3 {
		return ErrBadSnapshot
	}
	if state.Started && len(state.Last.Bands) != state.Config.BandCount {
		return ErrBadSnapshot
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.reserve = state.Reserve
	a.debt = state.Debt
	a.lastFrameID = state.LastFrameID
	a.started = state.Started
	a.modelVersion = state.ModelVersion
	a.stats = state.Stats
	a.last = cloneResult(state.Last)
	return nil
}
