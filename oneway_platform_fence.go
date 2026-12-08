package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while resolving one-way contacts, drop windows and pushes.
var (
	ErrInvalidRequest   = errors.New("invalid fence request")
	ErrFrameRegression  = errors.New("frame regression")
	ErrPlatformExists   = errors.New("platform already registered")
	ErrPlatformNotFound = errors.New("platform not found")
	ErrEntityExists     = errors.New("entity already registered")
	ErrEntityNotFound   = errors.New("entity not found")
	ErrPlatformLimit    = errors.New("platform count limit reached")
	ErrDropBusy         = errors.New("drop window already open")
	ErrDropBudget       = errors.New("drop crosses more platforms than the frame budget")
	ErrBadSnapshot      = errors.New("bad fence snapshot")
)

// FenceConfig carries the window, budget and push bounds of one fence.
type FenceConfig struct {
	DropWindowFrames int
	MaxDropPerFrame  int
	MaxPushOut       int
	MaxPlatforms     int
}

// PlatformSpec registers one one-way platform slab.
type PlatformSpec struct {
	ID        string
	X         int
	Width     int
	TopY      int
	Thickness int
}

// PlatformState is one registered slab as seen by callers.
type PlatformState struct {
	ID        string
	X         int
	Width     int
	TopY      int
	Thickness int
}

// EntityState is one tracked body as seen by callers.
type EntityState struct {
	ID            string
	X             int
	Width         int
	FeetY         int
	Grounded      bool
	PlatformID    string
	DropRemaining int
	PushDir       int
}

// Contact reports how one MoveEntity call was resolved.
type Contact struct {
	EntityID    string
	Frame       int
	Landed      bool
	PlatformID  string
	Grounded    bool
	DropStarted bool
	Dropped     bool
	X           int
	FeetY       int
}

// FenceStats reports cumulative counters.
type FenceStats struct {
	Landings      int
	Drops         int
	PassThroughs  int
	Pushes        int
	PushClamps    int
	BudgetRejects int
}

type fencePlatform struct {
	id        string
	x         int
	width     int
	topY      int
	thickness int
}

type fenceEntity struct {
	id           string
	x            int
	width        int
	feetY        int
	grounded     bool
	platform     string
	dropDeadline int
	pushDir      int
}

// OneWayPlatformFence owns the one-way slab table, drop-through windows and
// side push resolution of one world.
type OneWayPlatformFence struct {
	cfg       FenceConfig
	frame     int
	platforms map[string]*fencePlatform
	entities  map[string]*fenceEntity
	stats     FenceStats
}

// NewOneWayPlatformFence builds an empty world at frame zero.
func NewOneWayPlatformFence(cfg FenceConfig) *OneWayPlatformFence {
	return &OneWayPlatformFence{
		cfg:       cfg,
		platforms: make(map[string]*fencePlatform),
		entities:  make(map[string]*fenceEntity),
	}
}

// Config returns the bounds the fence was built with.
func (f *OneWayPlatformFence) Config() FenceConfig {
	return f.cfg
}

// Frame returns the current logical frame.
func (f *OneWayPlatformFence) Frame() int {
	return f.frame
}

// AdvanceTo moves the logical frame forward and closes expired drop windows.
func (f *OneWayPlatformFence) AdvanceTo(frame int) error {
	return errNotImplemented
}

// AddPlatform registers one one-way slab.
func (f *OneWayPlatformFence) AddPlatform(spec PlatformSpec) error {
	return errNotImplemented
}

// MovePlatform repositions a slab and updates standing contacts against its
// current top.
func (f *OneWayPlatformFence) MovePlatform(id string, x, topY int) error {
	return errNotImplemented
}

// AddEntity registers one tracked body.
func (f *OneWayPlatformFence) AddEntity(id string, x, width, feetY int) error {
	return errNotImplemented
}

// MoveEntity advances one body and resolves its one-way contacts.
func (f *OneWayPlatformFence) MoveEntity(id string, dx, dy int, down bool) (Contact, error) {
	return Contact{}, errNotImplemented
}

// Entity returns one tracked body.
func (f *OneWayPlatformFence) Entity(id string) (EntityState, error) {
	return EntityState{}, errNotImplemented
}

// Platform returns one registered slab.
func (f *OneWayPlatformFence) Platform(id string) (PlatformState, error) {
	return PlatformState{}, errNotImplemented
}

// DropRemaining returns the frames left in the drop window of one body.
func (f *OneWayPlatformFence) DropRemaining(id string) (int, error) {
	return 0, errNotImplemented
}

// Stats reports cumulative counters.
func (f *OneWayPlatformFence) Stats() FenceStats {
	return f.stats
}

// Snapshot exports the full fence state.
func (f *OneWayPlatformFence) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the full fence state from a snapshot.
func (f *OneWayPlatformFence) Restore(data []byte) error {
	return errNotImplemented
}
