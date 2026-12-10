package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"sort"
	"sync"
)

// Errors reported by the ballast control board.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrSubUnknown      = errors.New("submarine is not registered")
	ErrSubExists       = errors.New("submarine is already registered")
	ErrSubLimit        = errors.New("submarine capacity reached")
	ErrTankUnknown     = errors.New("ballast tank is not registered")
	ErrTankLimit       = errors.New("ballast tank count out of range")
	ErrTankSealed      = errors.New("ballast tank is sealed")
	ErrTankCapacity    = errors.New("ballast tank capacity exceeded")
	ErrTankWater       = errors.New("ballast tank holds less water than requested")
	ErrTankAir         = errors.New("ballast tank holds less air than requested")
	ErrStaleGeneration = errors.New("hull generation is out of date")
	ErrTrimInfeasible  = errors.New("the requested trim is out of reach")
	ErrBuoyancy        = errors.New("buoyancy cannot move the hull that far")
	ErrDepthRange      = errors.New("depth is outside the allowed range")
	ErrBadSnapshot     = errors.New("malformed snapshot")
	ErrInvariant       = errors.New("board invariant violated")
)

const (
	snapshotMagic   = "GSB-BATCH67-GO-SUBMARINE-BALLAST-CONTROL"
	snapshotVersion = 1
)

// BallastConfig bounds one ballast control board. TankCapacity bounds both the
// water and the air one tank may hold; InitialWater and InitialAir are the
// values every freshly built tank starts with.
type BallastConfig struct {
	MaxSubs         int // submarines the board may hold
	MaxTanks        int // tanks one submarine may carry
	TankCapacity    int // water and air capacity of one tank
	InitialWater    int // water every fresh tank starts with
	InitialAir      int // air every fresh tank starts with
	MaxDepth        int // deepest allowed hull depth
	ReconcileBudget int // submarines one reconcile pass may inspect
}

// TankView reports the visible state of one ballast tank.
type TankView struct {
	SubID      string
	TankID     string
	Capacity   int
	Water      int
	Air        int
	Sealed     bool
	Generation uint64
}

// SubView reports the visible state of one submarine.
type SubView struct {
	SubID        string
	Generation   uint64
	Depth        int
	Tanks        int
	Water        int
	Air          int
	Displacement int
	DryMass      int
	Buoyancy     int
	Revision     uint64
}

// BallastView reports the ballast picture of one submarine. TotalWater counts
// every tank, TrimmableWater counts the open tanks and SealedWater counts the
// sealed ones.
type BallastView struct {
	SubID          string
	Generation     uint64
	Depth          int
	Tanks          int
	OpenTanks      int
	TotalWater     int
	TrimmableWater int
	SealedWater    int
	Buoyancy       int
	Revision       uint64
}

// TrimReport is the outcome of one accepted trim.
type TrimReport struct {
	SubID       string
	WaterBefore int
	WaterAfter  int
	Flooded     int
	Blown       int
	Buoyancy    int
	Depth       int
	Generation  uint64
	Revision    uint64
}

// ReconcileReport is the outcome of one bounded fleet reconciliation pass.
type ReconcileReport struct {
	Examined   int // submarines inspected in this pass
	Adjusted   int // submarines whose derived ballast picture changed
	Remaining  int // submarines the pass did not reach
	BudgetLeft int // submarines the pass was allowed to inspect but did not
	Generation uint64
}

// BallastStats counts the activity of one ballast control board.
type BallastStats struct {
	Subs       int
	Tanks      int
	Sealed     int
	Water      int
	Air        int
	Flooded    int64
	Blown      int64
	Trims      int64
	Dives      int64
	Refits     int64
	Rejected   int64
	Revision   uint64
	Generation uint64
}

type ballastTank struct {
	id     string
	water  int
	air    int
	sealed bool
}

type ballastSub struct {
	id           string
	generation   uint64
	depth        int
	displacement int
	dryMass      int
	tanks        []ballastTank // sorted by tank identifier

	water       int
	air         int
	sealedWater int
	sealedTanks int

	trimFillable      []uint64
	trimNonEmpty      []uint64
	trimIndexCapacity int
}

type snapshotTank struct {
	ID     string `json:"id"`
	Water  int    `json:"water"`
	Air    int    `json:"air"`
	Sealed bool   `json:"sealed"`
}

type snapshotSub struct {
	ID           string         `json:"id"`
	Generation   uint64         `json:"generation"`
	Depth        int            `json:"depth"`
	Displacement int            `json:"displacement"`
	DryMass      int            `json:"dry_mass"`
	Tanks        []snapshotTank `json:"tanks"`
}

type snapshotDocument struct {
	Magic           string        `json:"magic"`
	Version         int           `json:"version"`
	Config          BallastConfig `json:"config"`
	BoardGeneration uint64        `json:"board_generation"`
	Revision        uint64        `json:"revision"`
	ReconcileCursor int           `json:"reconcile_cursor"`
	Stats           BallastStats  `json:"stats"`
	Subs            []snapshotSub `json:"subs"`
}

// SubmarineBallastBoard arbitrates hull registration, per hull generations,
// tank water and compressed air, sealing, net buoyancy, depth manoeuvres and
// the fleet reconciliation queue.
type SubmarineBallastBoard struct {
	cfg BallastConfig

	mu              sync.Mutex
	generation      uint64
	revision        uint64
	subs            map[string]*ballastSub
	order           []string // registration order used by reconciliation
	reconcileCursor int
	stats           BallastStats
}

// NewSubmarineBallastBoard builds a usable, empty board with the given bounds.
// The board starts at generation 1 and revision 0.
func NewSubmarineBallastBoard(cfg BallastConfig) *SubmarineBallastBoard {
	return &SubmarineBallastBoard{
		cfg:        cfg,
		generation: 1,
		subs:       make(map[string]*ballastSub),
		stats:      BallastStats{Generation: 1},
	}
}

func configValid(cfg BallastConfig) bool {
	return cfg.MaxSubs > 0 &&
		cfg.MaxTanks > 0 &&
		cfg.TankCapacity > 0 &&
		cfg.InitialWater >= 0 &&
		cfg.InitialWater <= cfg.TankCapacity &&
		cfg.InitialAir >= 0 &&
		cfg.InitialAir <= cfg.TankCapacity &&
		cfg.MaxDepth > 0 &&
		cfg.ReconcileBudget > 0
}

func validateTankIDs(tankIDs []string, maxTanks int) error {
	if len(tankIDs) == 0 {
		return ErrInvalidArgument
	}
	if len(tankIDs) > maxTanks {
		return ErrTankLimit
	}
	seen := make(map[string]struct{}, len(tankIDs))
	for _, tankID := range tankIDs {
		if tankID == "" {
			return ErrInvalidArgument
		}
		if _, exists := seen[tankID]; exists {
			return ErrInvalidArgument
		}
		seen[tankID] = struct{}{}
	}
	return nil
}

func (b *SubmarineBallastBoard) rejectLocked(err error) error {
	b.stats.Rejected++
	return err
}

func (b *SubmarineBallastBoard) advanceRevisionLocked() {
	b.revision++
	b.stats.Revision = b.revision
}

func (b *SubmarineBallastBoard) advanceGenerationLocked() {
	b.generation++
	b.stats.Generation = b.generation
}

func buoyancyLocked(s *ballastSub) int {
	return s.displacement - s.dryMass - s.water
}

func rebuildSubProjectionLocked(s *ballastSub) {
	var water, air, sealedWater, sealedTanks int
	for index := range s.tanks {
		tank := &s.tanks[index]
		water += tank.water
		air += tank.air
		if tank.sealed {
			sealedTanks++
			sealedWater += tank.water
		}
	}
	s.water = water
	s.air = air
	s.sealedWater = sealedWater
	s.sealedTanks = sealedTanks
}

func (b *SubmarineBallastBoard) recalcGaugesLocked() {
	var tanks, sealed, water, air int
	for _, subID := range b.order {
		s := b.subs[subID]
		tanks += len(s.tanks)
		sealed += s.sealedTanks
		water += s.water
		air += s.air
	}
	b.stats.Subs = len(b.order)
	b.stats.Tanks = tanks
	b.stats.Sealed = sealed
	b.stats.Water = water
	b.stats.Air = air
}

func (b *SubmarineBallastBoard) tankViewLocked(s *ballastSub, tank *ballastTank) TankView {
	return TankView{
		SubID:      s.id,
		TankID:     tank.id,
		Capacity:   b.cfg.TankCapacity,
		Water:      tank.water,
		Air:        tank.air,
		Sealed:     tank.sealed,
		Generation: s.generation,
	}
}

func (b *SubmarineBallastBoard) subViewLocked(s *ballastSub) SubView {
	return SubView{
		SubID:        s.id,
		Generation:   s.generation,
		Depth:        s.depth,
		Tanks:        len(s.tanks),
		Water:        s.water,
		Air:          s.air,
		Displacement: s.displacement,
		DryMass:      s.dryMass,
		Buoyancy:     buoyancyLocked(s),
		Revision:     b.revision,
	}
}

func (b *SubmarineBallastBoard) ballastViewLocked(s *ballastSub) BallastView {
	return BallastView{
		SubID:          s.id,
		Generation:     s.generation,
		Depth:          s.depth,
		Tanks:          len(s.tanks),
		OpenTanks:      len(s.tanks) - s.sealedTanks,
		TotalWater:     s.water,
		TrimmableWater: s.water - s.sealedWater,
		SealedWater:    s.sealedWater,
		Buoyancy:       buoyancyLocked(s),
		Revision:       b.revision,
	}
}

func findTankLocked(s *ballastSub, tankID string) (*ballastTank, int) {
	position := sort.Search(len(s.tanks), func(index int) bool {
		return s.tanks[index].id >= tankID
	})
	if position < len(s.tanks) && s.tanks[position].id == tankID {
		return &s.tanks[position], position
	}
	return nil, -1
}

func trimBitmapWords(tankCount int) int {
	return (tankCount + 63) / 64
}

func setTrimBitmap(bitmap []uint64, index int) {
	bitmap[index>>6] |= 1 << uint(index&63)
}

func clearTrimBitmap(bitmap []uint64, index int) {
	bitmap[index>>6] &^= 1 << uint(index&63)
}

func ensureTrimIndexesLocked(capacity int, s *ballastSub) {
	words := trimBitmapWords(len(s.tanks))
	if s.trimIndexCapacity == capacity && len(s.trimFillable) == words && len(s.trimNonEmpty) == words {
		return
	}
	s.trimFillable = make([]uint64, words)
	s.trimNonEmpty = make([]uint64, words)
	for index := range s.tanks {
		tank := &s.tanks[index]
		if tank.sealed {
			continue
		}
		if tank.water < capacity {
			setTrimBitmap(s.trimFillable, index)
		}
		if tank.water > 0 {
			setTrimBitmap(s.trimNonEmpty, index)
		}
	}
	s.trimIndexCapacity = capacity
}

func updateTrimIndexAtLocked(capacity int, s *ballastSub, index int) {
	ensureTrimIndexesLocked(capacity, s)
	tank := &s.tanks[index]
	if tank.sealed {
		clearTrimBitmap(s.trimFillable, index)
		clearTrimBitmap(s.trimNonEmpty, index)
		return
	}
	if tank.water < capacity {
		setTrimBitmap(s.trimFillable, index)
	} else {
		clearTrimBitmap(s.trimFillable, index)
	}
	if tank.water > 0 {
		setTrimBitmap(s.trimNonEmpty, index)
	} else {
		clearTrimBitmap(s.trimNonEmpty, index)
	}
}

func nextTrimCandidate(bitmap []uint64, position int) int {
	if position < 0 {
		position = 0
	}
	word := position >> 6
	bitIndex := uint(position & 63)
	for word < len(bitmap) {
		value := bitmap[word] >> bitIndex
		if value != 0 {
			return word*64 + int(bitIndex) + bits.TrailingZeros64(value)
		}
		word++
		bitIndex = 0
	}
	return -1
}

func previousTrimCandidate(bitmap []uint64, position int) int {
	if position < 0 {
		return -1
	}
	word := position >> 6
	bitIndex := uint(position & 63)
	for word >= 0 {
		var mask uint64
		if bitIndex == 63 {
			mask = ^uint64(0)
		} else {
			mask = (uint64(1) << (bitIndex + 1)) - 1
		}
		value := bitmap[word] & mask
		if value != 0 {
			return word*64 + bits.Len64(value) - 1
		}
		word--
		bitIndex = 63
	}
	return -1
}

func (b *SubmarineBallastBoard) currentTankLocked(subID string, generation uint64, tankID string) (*ballastSub, *ballastTank, int, error) {
	s, exists := b.subs[subID]
	if !exists {
		return nil, nil, -1, ErrSubUnknown
	}
	if generation != s.generation {
		return nil, nil, -1, ErrStaleGeneration
	}
	tank, position := findTankLocked(s, tankID)
	if tank == nil {
		return nil, nil, -1, ErrTankUnknown
	}
	return s, tank, position, nil
}

// Config returns the bounds the board was built with.
func (b *SubmarineBallastBoard) Config() (BallastConfig, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg, nil
}

// Configure replaces the bounds without touching hulls, tanks or water.
func (b *SubmarineBallastBoard) Configure(cfg BallastConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !configValid(cfg) {
		return b.rejectLocked(ErrInvalidArgument)
	}
	b.cfg = cfg
	b.advanceRevisionLocked()
	b.advanceGenerationLocked()
	return nil
}

// Generation reports the current fleet index generation.
func (b *SubmarineBallastBoard) Generation() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation, nil
}

// Revision reports the current revision of the board.
func (b *SubmarineBallastBoard) Revision() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision, nil
}

// Stats returns the counters of the board.
func (b *SubmarineBallastBoard) Stats() (BallastStats, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats, nil
}

// AddSub registers one submarine with its tanks.
func (b *SubmarineBallastBoard) AddSub(subID string, tankIDs []string, displacement, dryMass int) (SubView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if subID == "" {
		return SubView{}, b.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := b.subs[subID]; exists {
		return SubView{}, b.rejectLocked(ErrSubExists)
	}
	if err := validateTankIDs(tankIDs, b.cfg.MaxTanks); err != nil {
		return SubView{}, b.rejectLocked(err)
	}
	if displacement <= 0 || dryMass <= 0 || dryMass >= displacement {
		return SubView{}, b.rejectLocked(ErrInvalidArgument)
	}
	if !configValid(b.cfg) {
		return SubView{}, b.rejectLocked(ErrInvalidArgument)
	}
	if len(b.order) >= b.cfg.MaxSubs {
		return SubView{}, b.rejectLocked(ErrSubLimit)
	}

	ids := append([]string(nil), tankIDs...)
	sort.Strings(ids)
	tanks := make([]ballastTank, len(ids))
	for index, id := range ids {
		tanks[index] = ballastTank{
			id:    id,
			water: b.cfg.InitialWater,
			air:   b.cfg.InitialAir,
		}
	}
	s := &ballastSub{
		id:           subID,
		generation:   1,
		depth:        0,
		displacement: displacement,
		dryMass:      dryMass,
		tanks:        tanks,
		water:        len(ids) * b.cfg.InitialWater,
		air:          len(ids) * b.cfg.InitialAir,
	}
	b.subs[subID] = s
	b.order = append(b.order, subID)
	b.stats.Subs = len(b.order)
	b.stats.Tanks += len(tanks)
	b.stats.Water += s.water
	b.stats.Air += s.air

	b.advanceRevisionLocked()
	b.advanceGenerationLocked()
	return b.subViewLocked(s), nil
}

// Retire removes one submarine together with its tanks.
func (b *SubmarineBallastBoard) Retire(subID string) (SubView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	s, exists := b.subs[subID]
	if !exists {
		return SubView{}, b.rejectLocked(ErrSubUnknown)
	}
	view := b.subViewLocked(s)

	index := sort.Search(len(b.order), func(i int) bool { return b.order[i] >= subID })
	if index >= len(b.order) || b.order[index] != subID {
		for i, id := range b.order {
			if id == subID {
				index = i
				break
			}
		}
	}
	b.order = append(b.order[:index], b.order[index+1:]...)
	switch {
	case b.reconcileCursor > index:
		b.reconcileCursor--
	case b.reconcileCursor == index:
		b.reconcileCursor = index
	}
	if b.reconcileCursor > len(b.order) {
		b.reconcileCursor = 0
	}

	delete(b.subs, subID)
	b.recalcGaugesLocked()
	b.advanceRevisionLocked()
	b.advanceGenerationLocked()
	return view, nil
}

// Sub reports one registered submarine.
func (b *SubmarineBallastBoard) Sub(subID string) (SubView, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, exists := b.subs[subID]
	if !exists {
		return SubView{}, false, nil
	}
	return b.subViewLocked(s), true, nil
}

// Subs reports every registered submarine in ascending identifier order.
func (b *SubmarineBallastBoard) Subs() ([]SubView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ids := append([]string(nil), b.order...)
	sort.Strings(ids)
	views := make([]SubView, 0, len(ids))
	for _, id := range ids {
		views = append(views, b.subViewLocked(b.subs[id]))
	}
	return views, nil
}

// SubGeneration reports the current hull generation of one submarine.
func (b *SubmarineBallastBoard) SubGeneration(subID string) (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, exists := b.subs[subID]
	if !exists {
		return 0, ErrSubUnknown
	}
	return s.generation, nil
}

// Refit rebuilds the hull at the next generation with fresh tanks.
func (b *SubmarineBallastBoard) Refit(subID string, tankIDs []string) (SubView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	s, exists := b.subs[subID]
	if !exists {
		return SubView{}, b.rejectLocked(ErrSubUnknown)
	}
	if err := validateTankIDs(tankIDs, b.cfg.MaxTanks); err != nil {
		return SubView{}, b.rejectLocked(err)
	}
	if !configValid(b.cfg) {
		return SubView{}, b.rejectLocked(ErrInvalidArgument)
	}

	b.stats.Tanks -= len(s.tanks)
	b.stats.Water -= s.water
	b.stats.Air -= s.air
	b.stats.Sealed -= s.sealedTanks

	ids := append([]string(nil), tankIDs...)
	sort.Strings(ids)
	tanks := make([]ballastTank, len(ids))
	for index, id := range ids {
		tanks[index] = ballastTank{
			id:    id,
			water: b.cfg.InitialWater,
			air:   b.cfg.InitialAir,
		}
	}
	s.tanks = tanks
	s.trimFillable = nil
	s.trimNonEmpty = nil
	s.trimIndexCapacity = 0
	s.generation++
	s.depth = 0
	rebuildSubProjectionLocked(s)
	b.stats.Tanks += len(tanks)
	b.stats.Water += s.water
	b.stats.Air += s.air
	b.stats.Refits++

	b.advanceRevisionLocked()
	b.advanceGenerationLocked()
	return b.subViewLocked(s), nil
}

// Tank reports one ballast tank of one submarine.
func (b *SubmarineBallastBoard) Tank(subID, tankID string) (TankView, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, exists := b.subs[subID]
	if !exists {
		return TankView{}, false, ErrSubUnknown
	}
	tank, _ := findTankLocked(s, tankID)
	if tank == nil {
		return TankView{}, false, nil
	}
	return b.tankViewLocked(s, tank), true, nil
}

// Tanks reports every tank of one submarine in ascending identifier order.
func (b *SubmarineBallastBoard) Tanks(subID string) ([]TankView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, exists := b.subs[subID]
	if !exists {
		return nil, ErrSubUnknown
	}
	views := make([]TankView, len(s.tanks))
	for index := range s.tanks {
		views[index] = b.tankViewLocked(s, &s.tanks[index])
	}
	return views, nil
}

// Flood adds water to one open tank.
func (b *SubmarineBallastBoard) Flood(subID string, generation uint64, tankID string, amount int) (TankView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if amount <= 0 {
		return TankView{}, b.rejectLocked(ErrInvalidArgument)
	}
	s, tank, position, err := b.currentTankLocked(subID, generation, tankID)
	if err != nil {
		return TankView{}, b.rejectLocked(err)
	}
	if tank.sealed {
		return TankView{}, b.rejectLocked(ErrTankSealed)
	}
	if int64(tank.water)+int64(amount) > int64(b.cfg.TankCapacity) {
		return TankView{}, b.rejectLocked(ErrTankCapacity)
	}

	tank.water += amount
	s.water += amount
	b.stats.Water += amount
	b.stats.Flooded += int64(tank.water)
	updateTrimIndexAtLocked(b.cfg.TankCapacity, s, position)
	b.advanceRevisionLocked()
	return b.tankViewLocked(s, tank), nil
}

// Blow expels water from one open tank using compressed air.
func (b *SubmarineBallastBoard) Blow(subID string, generation uint64, tankID string, amount int) (TankView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if amount <= 0 {
		return TankView{}, b.rejectLocked(ErrInvalidArgument)
	}
	s, tank, position, err := b.currentTankLocked(subID, generation, tankID)
	if err != nil {
		return TankView{}, b.rejectLocked(err)
	}
	if tank.sealed {
		return TankView{}, b.rejectLocked(ErrTankSealed)
	}
	if amount > tank.water {
		return TankView{}, b.rejectLocked(ErrTankWater)
	}
	if amount > tank.air {
		return TankView{}, b.rejectLocked(ErrTankAir)
	}

	tank.water -= amount
	tank.air -= amount
	s.water -= amount
	s.air -= amount
	b.stats.Water -= amount
	b.stats.Air -= amount
	b.stats.Blown += int64(amount)
	updateTrimIndexAtLocked(b.cfg.TankCapacity, s, position)
	b.advanceRevisionLocked()
	return b.tankViewLocked(s, tank), nil
}

// ChargeAir tops up the compressed air of one open tank.
func (b *SubmarineBallastBoard) ChargeAir(subID string, generation uint64, tankID string, amount int) (TankView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if amount <= 0 {
		return TankView{}, b.rejectLocked(ErrInvalidArgument)
	}
	s, tank, _, err := b.currentTankLocked(subID, generation, tankID)
	if err != nil {
		return TankView{}, b.rejectLocked(err)
	}
	if tank.sealed {
		return TankView{}, b.rejectLocked(ErrTankSealed)
	}
	if int64(tank.air)+int64(amount) > int64(b.cfg.TankCapacity) {
		return TankView{}, b.rejectLocked(ErrTankCapacity)
	}

	tank.air += amount
	s.air += amount
	b.stats.Air += amount
	b.advanceRevisionLocked()
	return b.tankViewLocked(s, tank), nil
}

// SealTank closes the valve of one tank.
func (b *SubmarineBallastBoard) SealTank(subID string, generation uint64, tankID string) (TankView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	s, tank, position, err := b.currentTankLocked(subID, generation, tankID)
	if err != nil {
		return TankView{}, b.rejectLocked(err)
	}
	if tank.sealed {
		return TankView{}, b.rejectLocked(ErrTankSealed)
	}

	tank.sealed = true
	s.sealedTanks++
	s.sealedWater += tank.water
	b.stats.Sealed++
	updateTrimIndexAtLocked(b.cfg.TankCapacity, s, position)
	b.advanceRevisionLocked()
	b.advanceGenerationLocked()
	return b.tankViewLocked(s, tank), nil
}

type trimMove struct {
	index int
	water int
}

// Trim brings the total water of one hull to the neutral point.
func (b *SubmarineBallastBoard) Trim(subID string, generation uint64) (TrimReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	s, exists := b.subs[subID]
	if !exists {
		return TrimReport{}, b.rejectLocked(ErrSubUnknown)
	}
	if generation != s.generation {
		return TrimReport{}, b.rejectLocked(ErrStaleGeneration)
	}

	neutralWater := s.displacement - s.dryMass
	openTarget := neutralWater - s.sealedWater
	openTankCount := len(s.tanks) - s.sealedTanks
	openCapacity := openTankCount * b.cfg.TankCapacity
	if openTarget < 0 || openTarget > openCapacity {
		return TrimReport{}, b.rejectLocked(ErrTrimInfeasible)
	}

	currentOpenWater := s.water - s.sealedWater
	delta := openTarget - currentOpenWater
	report := TrimReport{
		SubID:       subID,
		WaterBefore: s.water,
		Depth:       s.depth,
		Generation:  b.generation,
	}

	var floods []trimMove
	var blows []trimMove
	flooded := 0
	blown := 0

	if delta > 0 {
		remaining := delta
		ensureTrimIndexesLocked(b.cfg.TankCapacity, s)
		position := 0
		for remaining > 0 {
			index := nextTrimCandidate(s.trimFillable, position)
			if index < 0 {
				return TrimReport{}, b.rejectLocked(ErrTrimInfeasible)
			}
			tank := &s.tanks[index]
			available := b.cfg.TankCapacity - tank.water
			move := remaining
			if move > available {
				move = available
			}
			if move <= 0 {
				return TrimReport{}, b.rejectLocked(ErrTrimInfeasible)
			}
			floods = append(floods, trimMove{index: index, water: move})
			flooded += move
			remaining -= move
			position = index + 1
		}
	} else if delta < 0 {
		remaining := -delta
		ensureTrimIndexesLocked(b.cfg.TankCapacity, s)
		position := len(s.tanks) - 1
		for remaining > 0 {
			index := previousTrimCandidate(s.trimNonEmpty, position)
			if index < 0 {
				return TrimReport{}, b.rejectLocked(ErrTrimInfeasible)
			}
			tank := &s.tanks[index]
			move := remaining
			if move > tank.water {
				move = tank.water
			}
			if move > tank.air {
				return TrimReport{}, b.rejectLocked(ErrTankAir)
			}
			if move <= 0 {
				return TrimReport{}, b.rejectLocked(ErrTrimInfeasible)
			}
			blows = append(blows, trimMove{index: index, water: move})
			blown += move
			remaining -= move
			position = index - 1
		}
	}

	for _, move := range floods {
		tank := &s.tanks[move.index]
		tank.water += move.water
		s.water += move.water
		b.stats.Water += move.water
		b.stats.Flooded += int64(move.water)
		updateTrimIndexAtLocked(b.cfg.TankCapacity, s, move.index)
	}
	for _, move := range blows {
		tank := &s.tanks[move.index]
		tank.water -= move.water
		tank.air -= move.water
		s.water -= move.water
		s.air -= move.water
		b.stats.Water -= move.water
		b.stats.Air -= move.water
		b.stats.Blown += int64(move.water)
		updateTrimIndexAtLocked(b.cfg.TankCapacity, s, move.index)
	}

	b.stats.Trims++
	if flooded+blown > 0 {
		b.advanceRevisionLocked()
	}
	report.WaterAfter = s.water
	report.Flooded = flooded
	report.Blown = blown
	report.Buoyancy = buoyancyLocked(s)
	report.Revision = b.revision
	return report, nil
}

// Ballast reports the ballast picture of one submarine.
func (b *SubmarineBallastBoard) Ballast(subID string) (BallastView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, exists := b.subs[subID]
	if !exists {
		return BallastView{}, ErrSubUnknown
	}
	return b.ballastViewLocked(s), nil
}

// Depth reports the current depth of one submarine.
func (b *SubmarineBallastBoard) Depth(subID string) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, exists := b.subs[subID]
	if !exists {
		return 0, ErrSubUnknown
	}
	return s.depth, nil
}

// Buoyancy reports the current net buoyancy of one submarine.
func (b *SubmarineBallastBoard) Buoyancy(subID string) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s, exists := b.subs[subID]
	if !exists {
		return 0, ErrSubUnknown
	}
	return buoyancyLocked(s), nil
}

// Dive changes the depth of one hull.
func (b *SubmarineBallastBoard) Dive(subID string, generation uint64, delta int) (SubView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if delta == 0 {
		return SubView{}, b.rejectLocked(ErrInvalidArgument)
	}
	s, exists := b.subs[subID]
	if !exists {
		return SubView{}, b.rejectLocked(ErrSubUnknown)
	}
	if generation != s.generation {
		return SubView{}, b.rejectLocked(ErrStaleGeneration)
	}

	nextDepth := int64(s.depth) + int64(delta)
	if nextDepth < 0 || nextDepth > int64(b.cfg.MaxDepth) {
		return SubView{}, b.rejectLocked(ErrDepthRange)
	}

	buoyancy := buoyancyLocked(s)
	if buoyancy == 0 || int64(absInt(delta)) > int64(absInt(buoyancy)) {
		return SubView{}, b.rejectLocked(ErrBuoyancy)
	}

	s.depth = int(nextDepth)
	b.stats.Dives++
	b.advanceRevisionLocked()
	return b.subViewLocked(s), nil
}

// Reconcile recomputes the ballast picture of at most ReconcileBudget
// submarines, oldest first, using a persistent circular cursor.
func (b *SubmarineBallastBoard) Reconcile() (ReconcileReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	budget := b.cfg.ReconcileBudget
	if budget < 0 {
		budget = 0
	}
	cursor := b.reconcileCursor
	if cursor < 0 || cursor > len(b.order) {
		cursor = 0
	}

	report := ReconcileReport{BudgetLeft: budget, Generation: b.generation}
	for report.Examined < budget && cursor < len(b.order) {
		subID := b.order[cursor]
		s := b.subs[subID]
		if b.reconcileSubLocked(s) {
			report.Adjusted++
		}
		report.Examined++
		cursor++
	}

	if cursor >= len(b.order) {
		b.reconcileCursor = 0
	} else {
		b.reconcileCursor = cursor
	}
	report.Remaining = len(b.order) - report.Examined
	report.BudgetLeft = budget - report.Examined

	if report.Adjusted > 0 {
		b.advanceGenerationLocked()
		report.Generation = b.generation
	}
	return report, nil
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// reconcileSubLocked recomputes one hull's ballast projection from its sorted
// tank table and repairs the maintained gauges when drift is found. A pass
// therefore costs one tank-table sweep per examined hull; Reconcile bounds the
// number of examined hulls by ReconcileBudget, so growing the fleet never
// raises the cost of one pass beyond the budget.
func (b *SubmarineBallastBoard) reconcileSubLocked(s *ballastSub) bool {
	beforeWater, beforeAir := s.water, s.air
	beforeSealedWater, beforeSealedCount := s.sealedWater, s.sealedTanks
	rebuildSubProjectionLocked(s)
	changed := s.water != beforeWater ||
		s.air != beforeAir ||
		s.sealedWater != beforeSealedWater ||
		s.sealedTanks != beforeSealedCount
	if changed {
		b.recalcGaugesLocked()
		s.trimFillable = nil
		s.trimNonEmpty = nil
		s.trimIndexCapacity = 0
	}
	return changed
}

// Validate checks that every tank total, seal, buoyancy, depth and counter
// agrees with the registered hulls and tanks.
func (b *SubmarineBallastBoard) Validate() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.validateLocked()
}

func (b *SubmarineBallastBoard) validateLocked() error {
	if b.revision != b.stats.Revision || b.generation != b.stats.Generation {
		return fmt.Errorf("%w: revision/generation counters are stale", ErrInvariant)
	}
	if len(b.subs) != len(b.order) || b.stats.Subs != len(b.order) {
		return fmt.Errorf("%w: submarine index count is inconsistent", ErrInvariant)
	}
	if b.reconcileCursor < 0 || b.reconcileCursor > len(b.order) {
		return fmt.Errorf("%w: reconcile cursor is out of range", ErrInvariant)
	}

	var totalTanks, totalSealed, totalWater, totalAir int
	for _, subID := range b.order {
		s, exists := b.subs[subID]
		if !exists || s.id != subID {
			return fmt.Errorf("%w: missing submarine %q", ErrInvariant, subID)
		}
		if s.generation == 0 {
			return fmt.Errorf("%w: submarine %q has no generation", ErrInvariant, subID)
		}
		if s.displacement <= 0 || s.dryMass <= 0 || s.dryMass >= s.displacement {
			return fmt.Errorf("%w: submarine %q has invalid mass", ErrInvariant, subID)
		}
		if s.depth < 0 || s.depth > b.cfg.MaxDepth {
			return fmt.Errorf("%w: submarine %q depth is out of range", ErrInvariant, subID)
		}
		if len(s.tanks) == 0 {
			return fmt.Errorf("%w: submarine %q has no tanks", ErrInvariant, subID)
		}

		var water, air, sealedWater, sealedCount int
		previousID := ""
		for index := range s.tanks {
			tank := &s.tanks[index]
			if tank.id == "" || tank.id <= previousID {
				return fmt.Errorf("%w: submarine %q has unsorted or duplicate tank %q", ErrInvariant, subID, tank.id)
			}
			previousID = tank.id
			if tank.water < 0 || tank.air < 0 {
				return fmt.Errorf("%w: tank %q has negative ballast", ErrInvariant, tank.id)
			}
			water += tank.water
			air += tank.air
			if tank.sealed {
				sealedCount++
				sealedWater += tank.water
			}
		}
		if s.water != water || s.air != air || s.sealedWater != sealedWater || s.sealedTanks != sealedCount {
			return fmt.Errorf("%w: submarine %q ballast projection is inconsistent", ErrInvariant, subID)
		}
		totalTanks += len(s.tanks)
		totalSealed += sealedCount
		totalWater += water
		totalAir += air
	}

	if b.stats.Tanks != totalTanks || b.stats.Sealed != totalSealed ||
		b.stats.Water != totalWater || b.stats.Air != totalAir {
		return fmt.Errorf("%w: board ballast counters are inconsistent", ErrInvariant)
	}
	return nil
}

// Snapshot exports the board as opaque bytes.
func (b *SubmarineBallastBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	doc := snapshotDocument{
		Magic:           snapshotMagic,
		Version:         snapshotVersion,
		Config:          b.cfg,
		BoardGeneration: b.generation,
		Revision:        b.revision,
		ReconcileCursor: b.reconcileCursor,
		Stats:           b.stats,
		Subs:            make([]snapshotSub, 0, len(b.order)),
	}
	for _, subID := range b.order {
		s := b.subs[subID]
		item := snapshotSub{
			ID:           s.id,
			Generation:   s.generation,
			Depth:        s.depth,
			Displacement: s.displacement,
			DryMass:      s.dryMass,
			Tanks:        make([]snapshotTank, 0, len(s.tanks)),
		}
		for _, tank := range s.tanks {
			item.Tanks = append(item.Tanks, snapshotTank{
				ID:     tank.id,
				Water:  tank.water,
				Air:    tank.air,
				Sealed: tank.sealed,
			})
		}
		doc.Subs = append(doc.Subs, item)
	}
	return json.Marshal(doc)
}

func buildSnapshotBoard(doc snapshotDocument) (*SubmarineBallastBoard, error) {
	if doc.Magic != snapshotMagic || doc.Version != snapshotVersion ||
		doc.BoardGeneration == 0 || !configValid(doc.Config) {
		return nil, ErrBadSnapshot
	}
	if doc.ReconcileCursor < 0 {
		return nil, ErrBadSnapshot
	}

	restored := NewSubmarineBallastBoard(doc.Config)
	restored.generation = doc.BoardGeneration
	restored.revision = doc.Revision
	restored.reconcileCursor = doc.ReconcileCursor
	restored.stats = doc.Stats
	restored.stats.Generation = doc.BoardGeneration
	restored.stats.Revision = doc.Revision

	for _, item := range doc.Subs {
		if item.ID == "" || item.Generation == 0 ||
			item.Displacement <= 0 || item.DryMass <= 0 || item.DryMass >= item.Displacement ||
			item.Depth < 0 || item.Depth > doc.Config.MaxDepth || len(item.Tanks) == 0 {
			return nil, ErrBadSnapshot
		}
		s := &ballastSub{
			id:           item.ID,
			generation:   item.Generation,
			depth:        item.Depth,
			displacement: item.Displacement,
			dryMass:      item.DryMass,
			tanks:        make([]ballastTank, 0, len(item.Tanks)),
		}
		seen := make(map[string]struct{}, len(item.Tanks))
		for _, tank := range item.Tanks {
			if tank.ID == "" {
				return nil, ErrBadSnapshot
			}
			if _, exists := seen[tank.ID]; exists {
				return nil, ErrBadSnapshot
			}
			seen[tank.ID] = struct{}{}
			if tank.Water < 0 || tank.Air < 0 {
				return nil, ErrBadSnapshot
			}
			s.tanks = append(s.tanks, ballastTank{
				id:     tank.ID,
				water:  tank.Water,
				air:    tank.Air,
				sealed: tank.Sealed,
			})
		}
		sort.Slice(s.tanks, func(i, j int) bool { return s.tanks[i].id < s.tanks[j].id })
		rebuildSubProjectionLocked(s)
		restored.subs[s.id] = s
		restored.order = append(restored.order, s.id)
	}

	restored.recalcGaugesLocked()
	if restored.reconcileCursor > len(restored.order) {
		return nil, ErrBadSnapshot
	}
	if err := restored.validateLocked(); err != nil {
		return nil, ErrBadSnapshot
	}
	return restored, nil
}

// Restore replaces the whole board state with one snapshot atomically.
func (b *SubmarineBallastBoard) Restore(data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	var doc snapshotDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return b.rejectLocked(ErrBadSnapshot)
	}
	restored, err := buildSnapshotBoard(doc)
	if err != nil {
		return b.rejectLocked(err)
	}

	// Recovery is monotonic at both generation levels. Sealed valves are live
	// safety facts and must not be reopened by an older snapshot, and a hull
	// that has already been refitted at a higher generation must not roll back
	// to the generation carried by the archive (which would revive stale
	// pre-refit valve handles).
	liveSealed := make(map[string]map[string]struct{})
	liveGenerations := make(map[string]uint64, len(b.order))
	for _, subID := range b.order {
		s := b.subs[subID]
		liveGenerations[subID] = s.generation
		for index := range s.tanks {
			tank := &s.tanks[index]
			if !tank.sealed {
				continue
			}
			if liveSealed[subID] == nil {
				liveSealed[subID] = make(map[string]struct{})
			}
			liveSealed[subID][tank.id] = struct{}{}
		}
	}
	for _, subID := range restored.order {
		s := restored.subs[subID]
		liveTanks := liveSealed[subID]
		if liveGeneration := liveGenerations[subID]; liveGeneration > s.generation {
			s.generation = liveGeneration
		}
		for index := range s.tanks {
			tank := &s.tanks[index]
			if _, keepSealed := liveTanks[tank.id]; keepSealed {
				tank.sealed = true
			}
		}
		rebuildSubProjectionLocked(s)
	}

	mergedGeneration := b.generation
	if restored.generation > mergedGeneration {
		mergedGeneration = restored.generation
	}

	b.cfg = restored.cfg
	b.revision = restored.revision
	b.generation = mergedGeneration
	b.subs = restored.subs
	b.order = restored.order
	b.reconcileCursor = restored.reconcileCursor
	b.stats = restored.stats
	b.stats.Revision = b.revision
	b.stats.Generation = b.generation
	b.recalcGaugesLocked()
	return nil
}
