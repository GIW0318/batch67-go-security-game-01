package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"
)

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
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rollLocked()
	normalized := normalizeBudgetConfig(cfg)
	if normalized.ClusterLimit < b.clusterUsed {
		return ErrInvalidArgument
	}
	var maxKeyUsed int64
	for _, rec := range b.keys {
		if rec.used > maxKeyUsed {
			maxKeyUsed = rec.used
		}
	}
	if normalized.KeyLimit < maxKeyUsed {
		return ErrInvalidArgument
	}
	if normalized.MaxKeys < len(b.keys) {
		return ErrInvalidArgument
	}
	b.cfg = normalized
	for _, rec := range b.keys {
		rec.limit = normalized.KeyLimit
	}
	return nil
}

// Allow admits one unit for one key.
func (b *ClusterRateBudget) Allow(key string) (Grant, error) {
	return b.AllowN(key, 1)
}

// AllowN admits n units for one key. Either every unit is booked on both
// levels or nothing is.
func (b *ClusterRateBudget) AllowN(key string, n int64) (Grant, error) {
	if key == "" || n <= 0 {
		return Grant{}, ErrInvalidArgument
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rollLocked()
	rec, ok := b.keys[key]
	if !ok {
		if len(b.keys) >= b.cfg.MaxKeys {
			return Grant{}, ErrKeyTableFull
		}
		rec = &keyRecord{key: key, limit: b.cfg.KeyLimit, window: b.window}
		b.keys[key] = rec
	}
	b.decisions++
	if n > rec.limit-rec.used {
		b.denied++
		b.deniedKey++
		rec.denied++
		return Grant{}, ErrKeyBudget
	}
	if n > b.cfg.ClusterLimit-b.clusterUsed {
		b.denied++
		b.deniedCluster++
		rec.denied++
		return Grant{}, ErrClusterBudget
	}
	rec.used += n
	b.clusterUsed += n
	b.seq++
	b.outstanding[b.seq] = grantRecord{key: key, amount: n, window: b.window}
	b.allowed++
	rec.allowed++
	return Grant{
		Key:              key,
		Amount:           n,
		Window:           b.window,
		Seq:              b.seq,
		KeyUsed:          rec.used,
		KeyLimit:         rec.limit,
		ClusterUsed:      b.clusterUsed,
		ClusterLimit:     b.cfg.ClusterLimit,
		ClusterRemaining: b.cfg.ClusterLimit - b.clusterUsed,
	}, nil
}

// Refund gives a grant back to the window it was issued in.
func (b *ClusterRateBudget) Refund(grant Grant) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if grant.Key == "" || grant.Amount <= 0 {
		b.rejectedRefunds++
		return ErrInvalidArgument
	}
	b.rollLocked()
	if grant.Window != b.window {
		b.rejectedRefunds++
		return ErrStaleWindow
	}
	rec, ok := b.outstanding[grant.Seq]
	if !ok {
		b.rejectedRefunds++
		if b.settled[grant.Seq] {
			return ErrAlreadyRefunded
		}
		return ErrUnknownGrant
	}
	if rec.key != grant.Key || rec.amount != grant.Amount {
		b.rejectedRefunds++
		return ErrUnknownGrant
	}
	delete(b.outstanding, grant.Seq)
	b.settled[grant.Seq] = true
	if keyRec, exists := b.keys[rec.key]; exists {
		keyRec.used -= rec.amount
		if keyRec.used < 0 {
			keyRec.used = 0
		}
		keyRec.refunded += rec.amount
	}
	b.clusterUsed -= rec.amount
	if b.clusterUsed < 0 {
		b.clusterUsed = 0
	}
	b.refunds++
	b.refundedAmount += rec.amount
	return nil
}

// Advance rolls the window forward and resets both levels.
func (b *ClusterRateBudget) Advance() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	target := b.windowIndex(b.clock)
	if target < b.window+1 {
		target = b.window + 1
	}
	b.resetWindowLocked(target)
	return b.window, nil
}

// ResetKey clears one key and returns its usage to the cluster.
func (b *ClusterRateBudget) ResetKey(key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.keys[key]
	if !ok {
		return ErrKeyMissing
	}
	b.clusterUsed -= rec.used
	if b.clusterUsed < 0 {
		b.clusterUsed = 0
	}
	rec.used = 0
	rec.window = b.window
	for seq, grant := range b.outstanding {
		if grant.key == key {
			delete(b.outstanding, seq)
		}
	}
	return nil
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
	if now.IsZero() {
		return ErrInvalidArgument
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.clock = now.UTC()
	return nil
}

// Snapshot exports the window, both levels, the key table, outstanding grants
// and counters.
func (b *ClusterRateBudget) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	keys := make([]KeyRecord, 0, len(b.keys))
	for _, rec := range b.keys {
		keys = append(keys, KeyRecord{
			Key:      rec.key,
			Used:     rec.used,
			Limit:    rec.limit,
			Window:   rec.window,
			Allowed:  rec.allowed,
			Denied:   rec.denied,
			Refunded: rec.refunded,
		})
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].Key < keys[j].Key })
	outstanding := make([]GrantRecord, 0, len(b.outstanding))
	for seq, grant := range b.outstanding {
		outstanding = append(outstanding, GrantRecord{
			Key:    grant.key,
			Amount: grant.amount,
			Window: grant.window,
			Seq:    seq,
		})
	}
	sort.Slice(outstanding, func(i, j int) bool { return outstanding[i].Seq < outstanding[j].Seq })
	snap := ClusterSnapshot{
		Magic:        SnapshotMagic,
		Version:      SnapshotVersion,
		Window:       b.window,
		ClusterUsed:  b.clusterUsed,
		ClusterLimit: b.cfg.ClusterLimit,
		KeyLimit:     b.cfg.KeyLimit,
		WindowNanos:  int64(b.cfg.Window),
		ClockNanos:   b.clock.UnixNano(),
		Keys:         keys,
		Outstanding:  outstanding,
		Stats:        b.statsLocked(),
	}
	data, err := encodeClusterSnapshot(snap)
	if err != nil {
		return nil, err
	}
	b.snapshotSaves++
	return data, nil
}

// Restore validates a snapshot as a whole and replaces the budget state with
// it.
func (b *ClusterRateBudget) Restore(data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var snap ClusterSnapshot
	if len(data) == 0 {
		b.saveFailures++
		return ErrBadSnapshot
	}
	if err := json.Unmarshal(data, &snap); err != nil {
		b.saveFailures++
		return ErrBadSnapshot
	}
	if err := b.validateSnapshotLocked(&snap); err != nil {
		b.saveFailures++
		return err
	}
	keys := make(map[string]*keyRecord, len(snap.Keys))
	for _, rec := range snap.Keys {
		keys[rec.Key] = &keyRecord{
			key:      rec.Key,
			used:     rec.Used,
			limit:    rec.Limit,
			window:   rec.Window,
			allowed:  rec.Allowed,
			denied:   rec.Denied,
			refunded: rec.Refunded,
		}
	}
	outstanding := make(map[uint64]grantRecord, len(snap.Outstanding))
	var maxSeq uint64
	for _, grant := range snap.Outstanding {
		outstanding[grant.Seq] = grantRecord{
			key:    grant.Key,
			amount: grant.Amount,
			window: grant.Window,
		}
		if grant.Seq > maxSeq {
			maxSeq = grant.Seq
		}
	}
	b.cfg.ClusterLimit = snap.ClusterLimit
	b.cfg.KeyLimit = snap.KeyLimit
	b.cfg.Window = time.Duration(snap.WindowNanos)
	b.window = snap.Window
	b.clusterUsed = snap.ClusterUsed
	b.clock = time.Unix(0, snap.ClockNanos).UTC()
	b.keys = keys
	b.outstanding = outstanding
	if maxSeq > b.seq {
		b.seq = maxSeq
	}
	b.decisions = snap.Stats.Decisions
	b.allowed = snap.Stats.Allowed
	b.denied = snap.Stats.Denied
	b.deniedKey = snap.Stats.DeniedKeyBudget
	b.deniedCluster = snap.Stats.DeniedCluster
	b.refunds = snap.Stats.Refunds
	b.refundedAmount = snap.Stats.RefundedAmount
	b.rejectedRefunds = snap.Stats.RejectedRefunds
	b.advancements = snap.Stats.Advancements
	b.snapshotSaves = snap.Stats.SnapshotSaves
	b.restores = snap.Stats.SnapshotRestores + 1
	b.saveFailures = snap.Stats.SnapshotFailures
	return nil
}

// validateSnapshotLocked checks a decoded snapshot as a whole; the caller
// holds the lock. Any mismatch is reported as ErrBadSnapshot.
func (b *ClusterRateBudget) validateSnapshotLocked(snap *ClusterSnapshot) error {
	if snap.Magic != SnapshotMagic || snap.Version != SnapshotVersion {
		return ErrBadSnapshot
	}
	if snap.Window == 0 || snap.Stats.Window != snap.Window {
		return ErrBadSnapshot
	}
	if snap.ClusterLimit <= 0 || snap.KeyLimit <= 0 || snap.WindowNanos <= 0 {
		return ErrBadSnapshot
	}
	if snap.ClusterUsed < 0 || snap.ClusterUsed > snap.ClusterLimit {
		return ErrBadSnapshot
	}
	if len(snap.Keys) > b.cfg.MaxKeys {
		return ErrBadSnapshot
	}
	seenKeys := make(map[string]struct{}, len(snap.Keys))
	var usedSum int64
	var refundedSum int64
	for _, rec := range snap.Keys {
		if rec.Key == "" {
			return ErrBadSnapshot
		}
		if _, dup := seenKeys[rec.Key]; dup {
			return ErrBadSnapshot
		}
		seenKeys[rec.Key] = struct{}{}
		if rec.Limit <= 0 || rec.Used < 0 || rec.Used > rec.Limit {
			return ErrBadSnapshot
		}
		if rec.Window > snap.Window {
			return ErrBadSnapshot
		}
		usedSum += rec.Used
		refundedSum += rec.Refunded
	}
	if usedSum != snap.ClusterUsed {
		return ErrBadSnapshot
	}
	seenSeqs := make(map[uint64]struct{}, len(snap.Outstanding))
	for _, grant := range snap.Outstanding {
		if grant.Seq == 0 {
			return ErrBadSnapshot
		}
		if _, dup := seenSeqs[grant.Seq]; dup {
			return ErrBadSnapshot
		}
		seenSeqs[grant.Seq] = struct{}{}
		if _, known := seenKeys[grant.Key]; !known {
			return ErrBadSnapshot
		}
		if grant.Amount <= 0 || grant.Window != snap.Window {
			return ErrBadSnapshot
		}
	}
	if snap.Stats.Allowed+snap.Stats.Denied != snap.Stats.Decisions {
		return ErrBadSnapshot
	}
	if refundedSum != snap.Stats.RefundedAmount {
		return ErrBadSnapshot
	}
	return nil
}

// rollLocked lazily moves the window to the one the clock points at; the
// caller holds the lock.
func (b *ClusterRateBudget) rollLocked() {
	target := b.windowIndex(b.clock)
	if target <= b.window {
		return
	}
	b.resetWindowLocked(target)
}

// resetWindowLocked advances to the target window, clears both usage levels
// and voids every outstanding grant; the caller holds the lock.
func (b *ClusterRateBudget) resetWindowLocked(target uint64) {
	b.window = target
	b.clusterUsed = 0
	for _, rec := range b.keys {
		rec.used = 0
		rec.window = target
	}
	b.outstanding = make(map[uint64]grantRecord)
	b.settled = make(map[uint64]bool)
	b.advancements++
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
