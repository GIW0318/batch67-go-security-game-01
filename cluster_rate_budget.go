package task

import (
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementer.
var errNotImplemented = errors.New("not implemented")

// Errors reported while admitting traffic and moving state between gates.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrKeyBudget       = errors.New("key budget exhausted")
	ErrClusterBudget   = errors.New("cluster budget exhausted")
	ErrKeyTableFull    = errors.New("key table is full")
	ErrKeyMissing      = errors.New("key is not tracked")
	ErrStaleWindow     = errors.New("grant belongs to an older window")
	ErrAlreadyRefunded = errors.New("grant already refunded")
	ErrUnknownGrant    = errors.New("grant is not outstanding")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Defaults and snapshot metadata applied by the constructor and the checks.
const (
	DefaultClusterLimit = 100000
	DefaultKeyLimit     = 1000
	DefaultMaxKeys      = 4096
	DefaultWindow       = time.Second
	SnapshotMagic       = "gsb.cluster-rate-budget"
	SnapshotVersion     = 1
)

// Config bounds one budget: the cluster ceiling, the default per-key ceiling,
// the length of one window and the number of tracked keys.
type Config struct {
	ClusterLimit int64
	KeyLimit     int64
	Window       time.Duration
	MaxKeys      int
}

// Grant is one admission together with everything needed to refund it.
type Grant struct {
	Key              string
	Amount           int64
	Window           uint64
	Seq              uint64
	KeyUsed          int64
	KeyLimit         int64
	ClusterUsed      int64
	ClusterLimit     int64
	ClusterRemaining int64
}

// ClusterState is the cluster-wide view of the current window.
type ClusterState struct {
	Window           uint64
	ClusterUsed      int64
	ClusterLimit     int64
	ClusterRemaining int64
	Keys             int
	Saturated        bool
}

// KeyState is the per-key view of the current window.
type KeyState struct {
	Key      string
	Used     int64
	Limit    int64
	Window   uint64
	Allowed  uint64
	Denied   uint64
	Refunded int64
}

// Stats reports the counters of a budget.
type Stats struct {
	Window           uint64
	Decisions        uint64
	Allowed          uint64
	Denied           uint64
	DeniedKeyBudget  uint64
	DeniedCluster    uint64
	Refunds          uint64
	RefundedAmount   int64
	RejectedRefunds  uint64
	Advancements     uint64
	Keys             int
	Outstanding      int
	SnapshotSaves    uint64
	SnapshotRestores uint64
	SnapshotFailures uint64
}

// KeyRecord is one key inside a snapshot.
type KeyRecord struct {
	Key      string
	Used     int64
	Limit    int64
	Window   uint64
	Allowed  uint64
	Denied   uint64
	Refunded int64
}

// GrantRecord is one outstanding grant inside a snapshot.
type GrantRecord struct {
	Key    string
	Amount int64
	Window uint64
	Seq    uint64
}

// ClusterSnapshot is the exported, self-describing form of the whole budget.
// It is what Snapshot serializes and what Restore validates.
type ClusterSnapshot struct {
	Magic        string
	Version      int
	Window       uint64
	ClusterUsed  int64
	ClusterLimit int64
	KeyLimit     int64
	WindowNanos  int64
	ClockNanos   int64
	Keys         []KeyRecord
	Outstanding  []GrantRecord
	Stats        Stats
}

// keyRecord is the live book of one key.
type keyRecord struct {
	key      string
	used     int64
	limit    int64
	window   uint64
	allowed  uint64
	denied   uint64
	refunded int64
}

// grantRecord is the live book of one outstanding grant.
type grantRecord struct {
	key    string
	amount int64
	window uint64
}

// ClusterRateBudget owns one key table, one cluster counter and one window
// epoch. Every window roll resets both levels together.
type ClusterRateBudget struct {
	mu              sync.Mutex
	cfg             Config
	epoch           time.Time
	clock           time.Time
	window          uint64
	clusterUsed     int64
	seq             uint64
	keys            map[string]*keyRecord
	outstanding     map[uint64]grantRecord
	settled         map[uint64]bool
	decisions       uint64
	allowed         uint64
	denied          uint64
	deniedKey       uint64
	deniedCluster   uint64
	refunds         uint64
	refundedAmount  int64
	rejectedRefunds uint64
	advancements    uint64
	snapshotSaves   uint64
	restores        uint64
	saveFailures    uint64
}

// NewClusterRateBudget builds an empty budget in the first window. Out-of-range
// bounds are folded onto the nearest accepted value.
func NewClusterRateBudget(cfg Config) *ClusterRateBudget {
	normalized := normalizeBudgetConfig(cfg)
	epoch := time.Unix(0, 0).UTC()
	return &ClusterRateBudget{
		cfg:         normalized,
		epoch:       epoch,
		clock:       epoch,
		window:      1,
		keys:        make(map[string]*keyRecord),
		outstanding: make(map[uint64]grantRecord),
		settled:     make(map[uint64]bool),
	}
}

// Config returns the bounds the budget runs with.
func (b *ClusterRateBudget) Config() Config {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Configure re-validates and applies new bounds. Limits that would sit below
// the usage already booked in the current window are rejected.
func (b *ClusterRateBudget) Configure(cfg Config) error {
	return errNotImplemented
}

// Allow admits one unit for one key.
func (b *ClusterRateBudget) Allow(key string) (Grant, error) {
	return Grant{}, errNotImplemented
}

// AllowN admits n units for one key. Either every unit is booked on both
// levels or nothing is.
func (b *ClusterRateBudget) AllowN(key string, n int64) (Grant, error) {
	return Grant{}, errNotImplemented
}

// Refund gives a grant back to the window it was issued in.
func (b *ClusterRateBudget) Refund(grant Grant) error {
	return errNotImplemented
}

// Advance rolls the window forward and resets both levels.
func (b *ClusterRateBudget) Advance() (uint64, error) {
	return 0, errNotImplemented
}

// ResetKey clears one key and returns its usage to the cluster.
func (b *ClusterRateBudget) ResetKey(key string) error {
	return errNotImplemented
}

// ClusterState returns the cluster-wide view of the current window.
func (b *ClusterRateBudget) ClusterState() ClusterState {
	b.mu.Lock()
	defer b.mu.Unlock()
	return ClusterState{
		Window:           b.window,
		ClusterUsed:      b.clusterUsed,
		ClusterLimit:     b.cfg.ClusterLimit,
		ClusterRemaining: b.cfg.ClusterLimit - b.clusterUsed,
		Keys:             len(b.keys),
		Saturated:        b.clusterUsed >= b.cfg.ClusterLimit,
	}
}

// Lookup returns the book of one key.
func (b *ClusterRateBudget) Lookup(key string) (KeyState, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.keys[key]
	if !ok {
		return KeyState{}, false
	}
	return KeyState{
		Key:      key,
		Used:     rec.used,
		Limit:    rec.limit,
		Window:   rec.window,
		Allowed:  rec.allowed,
		Denied:   rec.denied,
		Refunded: rec.refunded,
	}, true
}

// Stats returns the counters of the budget.
func (b *ClusterRateBudget) Stats() Stats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.statsLocked()
}

// Window returns the current window epoch.
func (b *ClusterRateBudget) Window() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.window
}

// SetClock moves the clock used to pick the window.
func (b *ClusterRateBudget) SetClock(now time.Time) error {
	return errNotImplemented
}

// Snapshot exports the window, both levels, the key table, outstanding grants
// and counters.
func (b *ClusterRateBudget) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore validates a snapshot as a whole and replaces the budget state with
// it.
func (b *ClusterRateBudget) Restore(data []byte) error {
	return errNotImplemented
}

// statsLocked builds the counter view; the caller holds the lock.
func (b *ClusterRateBudget) statsLocked() Stats {
	return Stats{
		Window:           b.window,
		Decisions:        b.decisions,
		Allowed:          b.allowed,
		Denied:           b.denied,
		DeniedKeyBudget:  b.deniedKey,
		DeniedCluster:    b.deniedCluster,
		Refunds:          b.refunds,
		RefundedAmount:   b.refundedAmount,
		RejectedRefunds:  b.rejectedRefunds,
		Advancements:     b.advancements,
		Keys:             len(b.keys),
		Outstanding:      len(b.outstanding),
		SnapshotSaves:    b.snapshotSaves,
		SnapshotRestores: b.restores,
		SnapshotFailures: b.saveFailures,
	}
}

// windowIndex maps an instant to the one-based window it belongs to.
func (b *ClusterRateBudget) windowIndex(now time.Time) uint64 {
	delta := now.Sub(b.epoch)
	if delta < 0 {
		return 1
	}
	return uint64(delta/b.cfg.Window) + 1
}

// normalizeBudgetConfig folds every out-of-range bound onto an accepted value.
func normalizeBudgetConfig(cfg Config) Config {
	if cfg.ClusterLimit <= 0 {
		cfg.ClusterLimit = DefaultClusterLimit
	}
	if cfg.KeyLimit <= 0 {
		cfg.KeyLimit = DefaultKeyLimit
	}
	if cfg.Window <= 0 {
		cfg.Window = DefaultWindow
	}
	if cfg.MaxKeys <= 0 {
		cfg.MaxKeys = DefaultMaxKeys
	}
	return cfg
}

// encodeClusterSnapshot renders a snapshot as JSON.
func encodeClusterSnapshot(snap ClusterSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
