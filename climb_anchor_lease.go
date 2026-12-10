package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the climbing anchor ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrWallExists      = errors.New("wall already registered")
	ErrWallMissing     = errors.New("wall not registered")
	ErrWallLimit       = errors.New("wall capacity reached")
	ErrAnchorExists    = errors.New("anchor already registered")
	ErrAnchorMissing   = errors.New("anchor not registered")
	ErrAnchorRetired   = errors.New("anchor has been retired")
	ErrAnchorLimit     = errors.New("anchor capacity reached")
	ErrHandBusy        = errors.New("hand already holds a lease")
	ErrPersonLimit     = errors.New("climber capacity reached")
	ErrLeaseMissing    = errors.New("grip lease not found")
	ErrLeaseStale      = errors.New("grip lease belongs to an older anchor generation")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Hands understood by the climbing ledger.
const (
	HandLeft  = "left"
	HandRight = "right"
)

// ClimbConfig bounds one climbing anchor ledger.
type ClimbConfig struct {
	MaxWalls     int // walls the ledger may hold
	MaxAnchors   int // anchors the ledger may hold
	MaxPeople    int // climbers that may hold leases at once
	ExpireBudget int // leases one expiry pass may examine
}

// WallView is the visible state of one climbing wall.
type WallView struct {
	ID      string
	Anchors int
	Epoch   uint64
}

// AnchorView is the visible state of one climbing anchor.
type AnchorView struct {
	ID         string
	WallID     string
	Level      int
	Generation uint64
	Retired    bool
	Held       int
}

// LeaseView is the visible state of one grip lease.
type LeaseView struct {
	PersonID    string
	Hand        string
	AnchorID    string
	AnchorEpoch uint64
	Sequence    uint64
	Renewals    int
	Revision    uint64
}

// SwapReport is the outcome of one two-handed swap.
type SwapReport struct {
	PersonID    string
	LeftAnchor  string
	RightAnchor string
	Generation  uint64
	Revision    uint64
}

// ExpireReport is the outcome of one bounded expiry pass.
type ExpireReport struct {
	Examined   int
	Expired    int
	BudgetLeft int
	Generation uint64
	Revision   uint64
}

// ClimbStats counts the activity of one climbing ledger.
type ClimbStats struct {
	Walls      int
	Anchors    int
	Retired    int
	People     int
	Leases     int
	Grabs      int64
	Transfers  int64
	Swaps      int64
	Renewals   int64
	Releases   int64
	Expired    int64
	Rejected   int64
	Generation uint64
	Revision   uint64
}

// ClimbAnchorLedger arbitrates walls, anchors, per-hand grip leases and the
// anchor index shared by the replacement and query paths.
type ClimbAnchorLedger struct {
	cfg ClimbConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	stats      ClimbStats
}

// NewClimbAnchorLedger builds a usable, empty ledger with the given bounds.
func NewClimbAnchorLedger(cfg ClimbConfig) *ClimbAnchorLedger {
	return &ClimbAnchorLedger{
		cfg:        cfg,
		generation: 1,
		stats:      ClimbStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (c *ClimbAnchorLedger) Config() ClimbConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds without touching walls, anchors or leases.
// Every bound must be positive. A successful configuration advances the
// generation.
func (c *ClimbAnchorLedger) Configure(cfg ClimbConfig) error {
	return errNotImplemented
}

// Generation reports the current ledger generation.
func (c *ClimbAnchorLedger) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Revision reports the current global revision.
func (c *ClimbAnchorLedger) Revision() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revision
}

// Stats returns the counters of the ledger.
func (c *ClimbAnchorLedger) Stats() ClimbStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// PlaceWall registers one climbing wall. The identifier must not be empty,
// must not already be registered and the wall budget must not be reached.
func (c *ClimbAnchorLedger) PlaceWall(wallID string) (WallView, error) {
	return WallView{}, errNotImplemented
}

// Wall reports one registered wall and how many live anchors it carries.
func (c *ClimbAnchorLedger) Wall(wallID string) (WallView, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return WallView{}, false
}

// Walls reports every registered wall in ascending identifier order.
func (c *ClimbAnchorLedger) Walls() []WallView {
	c.mu.Lock()
	defer c.mu.Unlock()
	return nil
}

// PlaceAnchor registers one anchor on a registered wall at a positive level.
// The anchor identifier must not be empty, must not already be registered and
// the anchor budget must not be reached.
func (c *ClimbAnchorLedger) PlaceAnchor(anchorID, wallID string, level int) (AnchorView, error) {
	return AnchorView{}, errNotImplemented
}

// ReplaceAnchor puts a successor anchor in place of a retired one. The
// successor keeps the wall and the level, advances the anchor generation and
// inherits every grip lease of the retired anchor; the retired anchor leaves
// the wall index.
func (c *ClimbAnchorLedger) ReplaceAnchor(oldAnchorID, newAnchorID string) (AnchorView, error) {
	return AnchorView{}, errNotImplemented
}

// RetireAnchor retires one anchor without a successor. Its leases stay in the
// ledger until an expiry pass releases them and the anchor leaves the wall
// index.
func (c *ClimbAnchorLedger) RetireAnchor(anchorID string) (AnchorView, error) {
	return AnchorView{}, errNotImplemented
}

// Anchor reports one registered anchor and how many leases it carries.
func (c *ClimbAnchorLedger) Anchor(anchorID string) (AnchorView, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return AnchorView{}, false
}

// Anchors reports the ascending identifiers of every live anchor on one wall.
func (c *ClimbAnchorLedger) Anchors(wallID string) []AnchorView {
	c.mu.Lock()
	defer c.mu.Unlock()
	return nil
}

// Grab grants one grip lease binding one hand to one live anchor. The climber
// must not already hold a lease with that hand and the climber capacity must
// not be reached.
func (c *ClimbAnchorLedger) Grab(personID, anchorID, hand string) (LeaseView, error) {
	return LeaseView{}, errNotImplemented
}

// Transfer moves the grip lease of one hand to another live anchor. The hand
// must hold a lease and the target anchor must differ from the current one.
func (c *ClimbAnchorLedger) Transfer(personID, hand, anchorID string) (LeaseView, error) {
	return LeaseView{}, errNotImplemented
}

// SwapHands exchanges the two grip leases of one climber atomically. Both
// hands must hold a lease.
func (c *ClimbAnchorLedger) SwapHands(personID string) (SwapReport, error) {
	return SwapReport{}, errNotImplemented
}

// Release drops the grip lease of one hand.
func (c *ClimbAnchorLedger) Release(personID, hand string) error {
	return errNotImplemented
}

// Renew renews one grip lease against the current anchor generation. A lease
// whose anchor generation moved on must be rejected.
func (c *ClimbAnchorLedger) Renew(personID, hand string) (LeaseView, error) {
	return LeaseView{}, errNotImplemented
}

// Hand reports one grip lease by climber and hand.
func (c *ClimbAnchorLedger) Hand(personID, hand string) (LeaseView, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return LeaseView{}, false
}

// Hands reports the grip leases of one climber in hand order.
func (c *ClimbAnchorLedger) Hands(personID string) []LeaseView {
	c.mu.Lock()
	defer c.mu.Unlock()
	return nil
}

// Leases reports every grip lease in climber and hand order.
func (c *ClimbAnchorLedger) Leases() []LeaseView {
	c.mu.Lock()
	defer c.mu.Unlock()
	return nil
}

// Occupied reports the ascending climbers holding a lease on one anchor.
func (c *ClimbAnchorLedger) Occupied(anchorID string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return nil
}

// Expire releases at most ExpireBudget leases whose anchor has been retired.
// A pass that releases nothing leaves the generation unchanged.
func (c *ClimbAnchorLedger) Expire() (ExpireReport, error) {
	return ExpireReport{}, errNotImplemented
}

// Validate reports whether the per-wall anchor index agrees with the anchor
// table and the lease table.
func (c *ClimbAnchorLedger) Validate() error {
	return errNotImplemented
}

// Snapshot exports the ledger as opaque bytes.
func (c *ClimbAnchorLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (c *ClimbAnchorLedger) Restore(data []byte) error {
	return errNotImplemented
}
