package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while moving platforms, carrying riders and transferring
// snapshots between worlds.
var (
	ErrInvalidRequest    = errors.New("invalid carry request")
	ErrFrameRegression   = errors.New("frame regression")
	ErrPlatformExists    = errors.New("platform already registered")
	ErrPlatformNotFound  = errors.New("platform not found")
	ErrPassengerExists   = errors.New("passenger already registered")
	ErrPassengerNotFound = errors.New("passenger not found")
	ErrPassengerLimit    = errors.New("platform passenger limit reached")
	ErrCarriedElsewhere  = errors.New("passenger already carried by another platform")
	ErrShiftTooLarge     = errors.New("single frame shift exceeds limit")
	ErrBatchAborted      = errors.New("carry batch aborted")
	ErrDuplicateShift    = errors.New("platform already shifted this frame")
	ErrBadSnapshot       = errors.New("bad carry snapshot")
)

// CarryConfig carries the passenger, shift and ejection bounds of one world.
type CarryConfig struct {
	MaxPassengersPerPlatform int
	MaxFrameShift            int
	EjectFallSpeed           int
}

// PlatformState is one registered platform as seen by callers.
type PlatformState struct {
	ID         string
	Priority   int
	X          int
	Y          int
	Width      int
	Height     int
	LastDX     int
	LastDY     int
	Passengers int
}

// PassengerState is one registered passenger as seen by callers.
type PassengerState struct {
	ID         string
	WorldX     int
	WorldY     int
	LocalX     int
	LocalY     int
	PlatformID string
	Carried    bool
	VX         int
	VY         int
	Pinned     bool
	EnterSeq   int
}

// CarryStats reports cumulative counters.
type CarryStats struct {
	Boards         int
	Disembarks     int
	Migrations     int
	Ejected        int
	AbortedBatches int
	FrameShifts    int
}

type platformRecord struct {
	id       string
	priority int
	x        int
	y        int
	width    int
	height   int
	lastDX   int
	lastDY   int
	shifted  int
}

type passengerRecord struct {
	id       string
	worldX   int
	worldY   int
	localX   int
	localY   int
	platform string
	carried  bool
	vx       int
	vy       int
	pinned   bool
	enterSeq int
}

// MovingPlatformCarry owns the platform displacement table, the passenger
// carry table and the enter sequence used to arbitrate overlapping platforms.
type MovingPlatformCarry struct {
	cfg        CarryConfig
	frame      int
	platforms  map[string]*platformRecord
	passengers map[string]*passengerRecord
	seq        int
	stats      CarryStats
}

// NewMovingPlatformCarry builds an empty world at frame zero.
func NewMovingPlatformCarry(cfg CarryConfig) *MovingPlatformCarry {
	return &MovingPlatformCarry{
		cfg:        cfg,
		platforms:  make(map[string]*platformRecord),
		passengers: make(map[string]*passengerRecord),
	}
}

// Config returns the bounds the world was built with.
func (c *MovingPlatformCarry) Config() CarryConfig {
	return c.cfg
}

// Frame returns the current logical frame.
func (c *MovingPlatformCarry) Frame() int {
	return c.frame
}

// AdvanceTo moves the logical frame forward.
func (c *MovingPlatformCarry) AdvanceTo(frame int) error {
	return errNotImplemented
}

// AddPlatform registers one platform with its rectangle and priority.
func (c *MovingPlatformCarry) AddPlatform(id string, priority, x, y, width, height int) error {
	return errNotImplemented
}

// RemovePlatform destroys a platform and ejects every rider once.
func (c *MovingPlatformCarry) RemovePlatform(id string) ([]PassengerState, error) {
	return nil, errNotImplemented
}

// MovePlatform applies one frame shift to the platform and all riders as a
// single committed batch.
func (c *MovingPlatformCarry) MovePlatform(id string, dx, dy int) ([]PassengerState, error) {
	return nil, errNotImplemented
}

// AddPassenger registers one passenger at a world position.
func (c *MovingPlatformCarry) AddPassenger(id string, x, y int) error {
	return errNotImplemented
}

// Board puts a passenger on a platform at a local offset.
func (c *MovingPlatformCarry) Board(platformID, passengerID string, localX, localY int) (PassengerState, error) {
	return PassengerState{}, errNotImplemented
}

// Leave removes a passenger from its platform and keeps the platform frame
// velocity as the initial velocity.
func (c *MovingPlatformCarry) Leave(passengerID string) (PassengerState, error) {
	return PassengerState{}, errNotImplemented
}

// JumpOff removes a passenger from its platform with an upward jump velocity
// on top of the inherited frame velocity.
func (c *MovingPlatformCarry) JumpOff(passengerID string, upVelocity int) (PassengerState, error) {
	return PassengerState{}, errNotImplemented
}

// Walk moves a passenger by a local offset and dismounts it when the offset
// leaves the platform rectangle.
func (c *MovingPlatformCarry) Walk(passengerID string, dLocalX, dLocalY int) (PassengerState, error) {
	return PassengerState{}, errNotImplemented
}

// PinPassenger marks a passenger as unable to move, which aborts whole carry
// batches.
func (c *MovingPlatformCarry) PinPassenger(passengerID string, pinned bool) error {
	return errNotImplemented
}

// Passenger returns one passenger record.
func (c *MovingPlatformCarry) Passenger(id string) (PassengerState, error) {
	return PassengerState{}, errNotImplemented
}

// Carrier returns the platform currently carrying the passenger.
func (c *MovingPlatformCarry) Carrier(passengerID string) (string, bool) {
	return "", false
}

// Platform returns one platform record.
func (c *MovingPlatformCarry) Platform(id string) (PlatformState, error) {
	return PlatformState{}, errNotImplemented
}

// Passengers lists the passengers currently carried by a platform.
func (c *MovingPlatformCarry) Passengers(platformID string) ([]PassengerState, error) {
	return nil, errNotImplemented
}

// Stats reports cumulative counters.
func (c *MovingPlatformCarry) Stats() CarryStats {
	return c.stats
}

// Snapshot exports the full world state.
func (c *MovingPlatformCarry) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the full world state from a snapshot.
func (c *MovingPlatformCarry) Restore(data []byte) error {
	return errNotImplemented
}
