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

// Errors reported while defining flags, deciding for users and moving state
// between gates.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrInvalidRollout  = errors.New("rollout outside the accepted range")
	ErrFlagExists      = errors.New("flag already defined")
	ErrFlagNotFound    = errors.New("flag is not defined")
	ErrFlagLimit       = errors.New("flag table is full")
	ErrOverrideLimit   = errors.New("override table is full")
	ErrStaleGeneration = errors.New("stale gate generation")
	ErrFlagGeneration  = errors.New("stale flag generation")
	ErrOverrideMissing = errors.New("override is not present")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Sources recorded on an evaluation decision.
const (
	SourceOverride = "override"
	SourceRollout  = "rollout"
)

// Bounds applied by the constructor and re-checked while restoring.
const (
	DefaultMaxFlags        = 4096
	MaxAllowedFlags        = 65536
	DefaultBucketCount     = 10000
	MinBucketCount         = 100
	MaxBucketCount         = 1000000
	DefaultMaxTrackedUsers = 65536
	MaxAllowedTrackedUsers = 1048576
	DefaultMaxOverrides    = 1024
	MaxAllowedOverrides    = 65536
	FullRollout            = 10000
	MaxFlagKeyLength       = 128
	SnapshotMagic          = "gsb.flag-rollout"
	SnapshotVersion        = 1
)

// Config bounds one gate: the flag table, the bucket resolution, the size of
// the per-user bucket cache and the override table of a single flag.
type Config struct {
	MaxFlags            int
	BucketCount         int
	MaxTrackedUsers     int
	MaxOverridesPerFlag int
}

// FlagSpec describes a flag to publish.
type FlagSpec struct {
	Key     string
	Rollout int
}

// FlagHandle is the caller-visible reference to one flag at one pair of
// generations. It is the argument carried by every mutating call.
type FlagHandle struct {
	Key            string
	FlagGeneration uint64
	GateGeneration uint64
}

// Decision is the outcome of one evaluation.
type Decision struct {
	Key            string
	UserID         string
	Enabled        bool
	Bucket         int
	Rollout        int
	FlagGeneration uint64
	GateGeneration uint64
	Source         string
}

// FlagState is the externally visible book of one flag.
type FlagState struct {
	Key            string
	Rollout        int
	FlagGeneration uint64
	GateGeneration uint64
	Overrides      int
	Evaluations    uint64
	Enabled        uint64
	CreatedAt      time.Time
}

// GateStats reports the counters of a gate. BucketEntries is computed from
// the live cache when the value is read.
type GateStats struct {
	GateGeneration   uint64
	Flags            int
	Overrides        int
	Evaluations      uint64
	EnabledCount     uint64
	DisabledCount    uint64
	OverrideHits     uint64
	StaleRejections  uint64
	Rotations        uint64
	RolloutChanges   uint64
	BucketEntries    int
	SnapshotSaves    uint64
	SnapshotRestores uint64
	SnapshotFailures uint64
}

// FlagRecord is one flag inside a snapshot.
type FlagRecord struct {
	Key         string
	Rollout     int
	Generation  uint64
	Evaluations uint64
	Enabled     uint64
	CreatedAt   time.Time
}

// OverrideRecord is one per-user override inside a snapshot.
type OverrideRecord struct {
	Key     string
	UserID  string
	Enabled bool
}

// BucketRecord is one cached bucket inside a snapshot.
type BucketRecord struct {
	Key            string
	UserID         string
	GateGeneration uint64
	FlagGeneration uint64
	Bucket         int
}

// GateSnapshot is the exported, self-describing form of the whole gate. It is
// what Snapshot serializes and what Restore validates.
type GateSnapshot struct {
	Magic          string
	Version        int
	GateGeneration uint64
	ClockNanos     int64
	Flags          []FlagRecord
	Overrides      []OverrideRecord
	Buckets        []BucketRecord
	Stats          GateStats
}

// flagRecord is the live book of one flag.
type flagRecord struct {
	key         string
	rollout     int
	generation  uint64
	evaluations uint64
	enabled     uint64
	overrides   map[string]bool
	createdAt   time.Time
}

// bucketKey addresses one cached bucket.
type bucketKey struct {
	key    string
	userID string
}

// bucketNote is one cached bucket together with the generations it was
// computed for.
type bucketNote struct {
	gateGeneration uint64
	flagGeneration uint64
	bucket         int
}

// FlagRolloutGate owns one flag table, one global generation and the counters
// of every evaluation.
type FlagRolloutGate struct {
	mu             sync.Mutex
	cfg            Config
	generation     uint64
	flags          map[string]*flagRecord
	buckets        map[bucketKey]bucketNote
	clock          time.Time
	evaluations    uint64
	enabled        uint64
	overrideHits   uint64
	staleRejects   uint64
	rotations      uint64
	rolloutChanges uint64
	snapshotSaves  uint64
	restores       uint64
	saveFailures   uint64
}

// NewFlagRolloutGate builds an empty gate. Out-of-range bounds are folded onto
// the nearest accepted value so the returned gate is always usable.
func NewFlagRolloutGate(cfg Config) *FlagRolloutGate {
	return &FlagRolloutGate{
		cfg:        normalizeConfig(cfg),
		generation: 1,
		flags:      make(map[string]*flagRecord),
		buckets:    make(map[bucketKey]bucketNote),
		clock:      time.Unix(0, 0).UTC(),
	}
}

// Config returns the bounds the gate runs with.
func (g *FlagRolloutGate) Config() Config {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// Generation returns the current global generation.
func (g *FlagRolloutGate) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// Define publishes a new flag at its first generation.
func (g *FlagRolloutGate) Define(spec FlagSpec) (FlagHandle, error) {
	return FlagHandle{}, errNotImplemented
}

// SetRollout changes the rollout of one flag, advances the flag generation and
// re-buckets every tracked user of that flag.
func (g *FlagRolloutGate) SetRollout(handle FlagHandle, rollout int) (FlagHandle, error) {
	return FlagHandle{}, errNotImplemented
}

// Evaluate decides one user through one handle.
func (g *FlagRolloutGate) Evaluate(handle FlagHandle, userID string) (Decision, error) {
	return Decision{}, errNotImplemented
}

// EvaluateKey decides one user through the current generations of one flag.
func (g *FlagRolloutGate) EvaluateKey(key string, userID string) (Decision, error) {
	return Decision{}, errNotImplemented
}

// Override pins one user to a fixed answer.
func (g *FlagRolloutGate) Override(handle FlagHandle, userID string, enabled bool) error {
	return errNotImplemented
}

// Revoke drops the override of one user so the rollout answer applies again.
func (g *FlagRolloutGate) Revoke(handle FlagHandle, userID string) error {
	return errNotImplemented
}

// Rotate advances the global generation, drops every cached bucket and returns
// the new generation.
func (g *FlagRolloutGate) Rotate() (uint64, error) {
	return 0, errNotImplemented
}

// Handle returns the current handle of one flag.
func (g *FlagRolloutGate) Handle(key string) (FlagHandle, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	rec, ok := g.flags[key]
	if !ok {
		return FlagHandle{}, false
	}
	return FlagHandle{Key: key, FlagGeneration: rec.generation, GateGeneration: g.generation}, true
}

// Lookup returns the book of one flag.
func (g *FlagRolloutGate) Lookup(key string) (FlagState, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	rec, ok := g.flags[key]
	if !ok {
		return FlagState{}, false
	}
	return FlagState{
		Key:            key,
		Rollout:        rec.rollout,
		FlagGeneration: rec.generation,
		GateGeneration: g.generation,
		Overrides:      len(rec.overrides),
		Evaluations:    rec.evaluations,
		Enabled:        rec.enabled,
		CreatedAt:      rec.createdAt,
	}, true
}

// Stats returns the counters of the gate.
func (g *FlagRolloutGate) Stats() GateStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.statsLocked()
}

// SetClock moves the clock used to stamp definitions and snapshots.
func (g *FlagRolloutGate) SetClock(now time.Time) error {
	return errNotImplemented
}

// Snapshot exports generations, flags, overrides, cached buckets and counters.
func (g *FlagRolloutGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore validates a snapshot as a whole and replaces the gate state with it.
func (g *FlagRolloutGate) Restore(data []byte) error {
	return errNotImplemented
}

// statsLocked builds the counter view; the caller holds the lock.
func (g *FlagRolloutGate) statsLocked() GateStats {
	overrides := 0
	for _, rec := range g.flags {
		overrides += len(rec.overrides)
	}
	return GateStats{
		GateGeneration:   g.generation,
		Flags:            len(g.flags),
		Overrides:        overrides,
		Evaluations:      g.evaluations,
		EnabledCount:     g.enabled,
		DisabledCount:    g.evaluations - g.enabled,
		OverrideHits:     g.overrideHits,
		StaleRejections:  g.staleRejects,
		Rotations:        g.rotations,
		RolloutChanges:   g.rolloutChanges,
		BucketEntries:    len(g.buckets),
		SnapshotSaves:    g.snapshotSaves,
		SnapshotRestores: g.restores,
		SnapshotFailures: g.saveFailures,
	}
}

// normalizeConfig folds every out-of-range bound onto an accepted value.
func normalizeConfig(cfg Config) Config {
	if cfg.MaxFlags <= 0 {
		cfg.MaxFlags = DefaultMaxFlags
	}
	if cfg.MaxFlags > MaxAllowedFlags {
		cfg.MaxFlags = MaxAllowedFlags
	}
	if cfg.BucketCount <= 0 {
		cfg.BucketCount = DefaultBucketCount
	}
	if cfg.BucketCount < MinBucketCount {
		cfg.BucketCount = MinBucketCount
	}
	if cfg.BucketCount > MaxBucketCount {
		cfg.BucketCount = MaxBucketCount
	}
	if cfg.MaxTrackedUsers <= 0 {
		cfg.MaxTrackedUsers = DefaultMaxTrackedUsers
	}
	if cfg.MaxTrackedUsers > MaxAllowedTrackedUsers {
		cfg.MaxTrackedUsers = MaxAllowedTrackedUsers
	}
	if cfg.MaxOverridesPerFlag <= 0 {
		cfg.MaxOverridesPerFlag = DefaultMaxOverrides
	}
	if cfg.MaxOverridesPerFlag > MaxAllowedOverrides {
		cfg.MaxOverridesPerFlag = MaxAllowedOverrides
	}
	return cfg
}

// encodeGateSnapshot renders a snapshot as JSON.
func encodeGateSnapshot(snap GateSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
