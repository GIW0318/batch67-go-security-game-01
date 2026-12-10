package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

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

// ballastTankState is one stored tank.
type ballastTankState struct {
	view TankView
}

// ballastSubState is one stored submarine plus the tank index it owns.
type ballastSubState struct {
	view  SubView
	tanks map[string]*ballastTankState
	order []string
	seq   uint64
}

// SubmarineBallastBoard arbitrates hull registration, per hull generations,
// tank water and compressed air, sealing, net buoyancy, depth manoeuvres and
// the fleet reconciliation queue.
type SubmarineBallastBoard struct {
	cfg BallastConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	subs       map[string]*ballastSubState
	stats      BallastStats
}

// NewSubmarineBallastBoard builds a usable, empty board with the given bounds.
// The board starts at generation 1 and revision 0.
func NewSubmarineBallastBoard(cfg BallastConfig) *SubmarineBallastBoard {
	return &SubmarineBallastBoard{
		cfg:        cfg,
		generation: 1,
		subs:       make(map[string]*ballastSubState),
		stats:      BallastStats{Generation: 1},
	}
}

// Config returns the bounds the board was built with.
func (b *SubmarineBallastBoard) Config() (BallastConfig, error) {
	return BallastConfig{}, errNotImplemented
}

// Configure replaces the bounds without touching hulls, tanks or water.
// Every bound must be positive, the initial water and air must not exceed the
// tank capacity and the deepest allowed depth must be positive. A successful
// configuration advances the revision and the generation; existing records are
// preserved even when a new bound is smaller than the current population.
func (b *SubmarineBallastBoard) Configure(cfg BallastConfig) error {
	return errNotImplemented
}

// Generation reports the current fleet index generation.
func (b *SubmarineBallastBoard) Generation() (uint64, error) {
	return 0, errNotImplemented
}

// Revision reports the current revision of the board.
func (b *SubmarineBallastBoard) Revision() (uint64, error) {
	return 0, errNotImplemented
}

// Stats returns the counters of the board.
func (b *SubmarineBallastBoard) Stats() (BallastStats, error) {
	return BallastStats{}, errNotImplemented
}

// AddSub registers one submarine with its tanks. The identifiers must not be
// empty or repeated, the tank list must not be empty or exceed MaxTanks, the
// displacement and the dry mass must be positive with the dry mass below the
// displacement, the tank capacity must accommodate the initial water and air
// and the board must stay within MaxSubs. A fresh hull starts at generation
// one, at depth zero, with every tank at the configured initial water and air.
// An accepted registration advances the revision and the generation.
func (b *SubmarineBallastBoard) AddSub(subID string, tankIDs []string, displacement, dryMass int) (SubView, error) {
	return SubView{}, errNotImplemented
}

// Retire removes one submarine together with its tanks and returns the hull as
// it stood at the time of the release. Unknown submarines are rejected. An
// accepted retirement advances the revision and the generation.
func (b *SubmarineBallastBoard) Retire(subID string) (SubView, error) {
	return SubView{}, errNotImplemented
}

// Sub reports one registered submarine.
func (b *SubmarineBallastBoard) Sub(subID string) (SubView, bool, error) {
	return SubView{}, false, errNotImplemented
}

// Subs reports every registered submarine in ascending identifier order.
func (b *SubmarineBallastBoard) Subs() ([]SubView, error) {
	return nil, errNotImplemented
}

// SubGeneration reports the current hull generation of one submarine.
func (b *SubmarineBallastBoard) SubGeneration(subID string) (uint64, error) {
	return 0, errNotImplemented
}

// Refit rebuilds the hull at the next generation with a fresh set of tanks at
// the configured initial water and air, and brings the hull back to depth
// zero. The tank list must be valid and fit MaxTanks. Handles from earlier
// generations no longer operate the valves. An accepted refit advances the
// revision and the generation.
func (b *SubmarineBallastBoard) Refit(subID string, tankIDs []string) (SubView, error) {
	return SubView{}, errNotImplemented
}

// Tank reports one ballast tank of one submarine. A tank the hull does not
// carry reports no tank.
func (b *SubmarineBallastBoard) Tank(subID, tankID string) (TankView, bool, error) {
	return TankView{}, false, errNotImplemented
}

// Tanks reports every tank of one submarine in ascending identifier order.
func (b *SubmarineBallastBoard) Tanks(subID string) ([]TankView, error) {
	return nil, errNotImplemented
}

// Flood adds water to one open tank. The hull generation must be current, the
// amount must be positive and the tank must be open and hold the extra water
// within its capacity. An accepted flood advances the revision.
func (b *SubmarineBallastBoard) Flood(subID string, generation uint64, tankID string, amount int) (TankView, error) {
	return TankView{}, errNotImplemented
}

// Blow expels water from one open tank using compressed air. The hull
// generation must be current, the amount must be positive, the tank must be
// open and hold at least that much water and air. An accepted blow advances
// the revision.
func (b *SubmarineBallastBoard) Blow(subID string, generation uint64, tankID string, amount int) (TankView, error) {
	return TankView{}, errNotImplemented
}

// ChargeAir tops up the compressed air of one open tank. The hull generation
// must be current, the amount must be positive and the tank must stay within
// its capacity. An accepted charge advances the revision.
func (b *SubmarineBallastBoard) ChargeAir(subID string, generation uint64, tankID string, amount int) (TankView, error) {
	return TankView{}, errNotImplemented
}

// SealTank closes the valve of one tank. The hull generation must be current
// and the tank must still be open. A sealed tank keeps its water and air, is
// excluded from trimmable ballast and rejects every valve operation. An
// accepted seal advances the revision and the generation.
func (b *SubmarineBallastBoard) SealTank(subID string, generation uint64, tankID string) (TankView, error) {
	return TankView{}, errNotImplemented
}

// Trim brings the total water of one hull to the neutral point, which is the
// displacement minus the dry mass. The hull generation must be current. Water
// is only moved between open tanks: a shortfall floods open tanks in ascending
// identifier order, a surplus blows open tanks in descending identifier order.
// The pass is all or nothing; if sealed water or open capacity make the
// neutral point unreachable the call is rejected and nothing changes. An
// accepted trim that moves water advances the revision.
func (b *SubmarineBallastBoard) Trim(subID string, generation uint64) (TrimReport, error) {
	return TrimReport{}, errNotImplemented
}

// Ballast reports the ballast picture of one submarine, including the split
// between trimmable and sealed water and the net buoyancy.
func (b *SubmarineBallastBoard) Ballast(subID string) (BallastView, error) {
	return BallastView{}, errNotImplemented
}

// Depth reports the current depth of one submarine.
func (b *SubmarineBallastBoard) Depth(subID string) (int, error) {
	return 0, errNotImplemented
}

// Buoyancy reports the current net buoyancy of one submarine. A positive value
// lifts, a negative value sinks.
func (b *SubmarineBallastBoard) Buoyancy(subID string) (int, error) {
	return 0, errNotImplemented
}

// Dive changes the depth of one hull. The hull generation must be current and
// the step must be non zero. Descending needs a negative buoyancy and
// ascending needs a positive one, and the step may not exceed the buoyancy
// margin in absolute value. The resulting depth must stay between zero and
// MaxDepth; the depth bounds are checked before the buoyancy margin. An
// accepted dive advances the revision.
func (b *SubmarineBallastBoard) Dive(subID string, generation uint64, delta int) (SubView, error) {
	return SubView{}, errNotImplemented
}

// Reconcile recomputes the ballast picture of at most ReconcileBudget
// submarines, oldest first, and reports how many it inspected, how many it had
// to adjust, how many are left and how much of the budget was unused. The pass
// continues where the previous pass stopped and wraps around at the end of the
// fleet. A pass that adjusts anything advances the generation.
func (b *SubmarineBallastBoard) Reconcile() (ReconcileReport, error) {
	return ReconcileReport{}, errNotImplemented
}

// Validate checks that every tank total, seal, buoyancy, depth and counter
// agrees with the registered hulls and tanks.
func (b *SubmarineBallastBoard) Validate() error {
	return errNotImplemented
}

// Snapshot exports the board as opaque bytes.
func (b *SubmarineBallastBoard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole board state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. The
// generation never moves backwards and a tank that the live board has sealed
// stays sealed.
func (b *SubmarineBallastBoard) Restore(data []byte) error {
	return errNotImplemented
}
