package task

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/fnv"
	"sort"
	"sync"
	"time"
)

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
	if spec.Key == "" || len(spec.Key) > MaxFlagKeyLength {
		return FlagHandle{}, ErrInvalidArgument
	}
	if spec.Rollout < 0 || spec.Rollout > FullRollout {
		return FlagHandle{}, ErrInvalidRollout
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.flags[spec.Key]; ok {
		return FlagHandle{}, ErrFlagExists
	}
	if len(g.flags) >= g.cfg.MaxFlags {
		return FlagHandle{}, ErrFlagLimit
	}
	g.flags[spec.Key] = &flagRecord{
		key:        spec.Key,
		rollout:    spec.Rollout,
		generation: 1,
		overrides:  make(map[string]bool),
		createdAt:  g.clock,
	}
	return FlagHandle{Key: spec.Key, FlagGeneration: 1, GateGeneration: g.generation}, nil
}

// SetRollout changes the rollout of one flag, advances the flag generation and
// re-buckets every tracked user of that flag.
func (g *FlagRolloutGate) SetRollout(handle FlagHandle, rollout int) (FlagHandle, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	rec, err := g.resolveHandleLocked(handle)
	if err != nil {
		return FlagHandle{}, err
	}
	if rollout < 0 || rollout > FullRollout {
		return FlagHandle{}, ErrInvalidRollout
	}
	rec.rollout = rollout
	rec.generation++
	for bk := range g.buckets {
		if bk.key == handle.Key {
			delete(g.buckets, bk)
		}
	}
	g.rolloutChanges++
	return FlagHandle{Key: handle.Key, FlagGeneration: rec.generation, GateGeneration: g.generation}, nil
}

// Evaluate decides one user through one handle.
func (g *FlagRolloutGate) Evaluate(handle FlagHandle, userID string) (Decision, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	rec, err := g.resolveHandleLocked(handle)
	if err != nil {
		return Decision{}, err
	}
	if userID == "" {
		return Decision{}, ErrInvalidArgument
	}
	return g.decideLocked(handle.Key, userID, rec), nil
}

// EvaluateKey decides one user through the current generations of one flag.
func (g *FlagRolloutGate) EvaluateKey(key string, userID string) (Decision, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if userID == "" {
		return Decision{}, ErrInvalidArgument
	}
	rec, ok := g.flags[key]
	if !ok {
		return Decision{}, ErrFlagNotFound
	}
	return g.decideLocked(key, userID, rec), nil
}

// Override pins one user to a fixed answer.
func (g *FlagRolloutGate) Override(handle FlagHandle, userID string, enabled bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	rec, err := g.resolveHandleLocked(handle)
	if err != nil {
		return err
	}
	if userID == "" {
		return ErrInvalidArgument
	}
	if _, ok := rec.overrides[userID]; !ok && len(rec.overrides) >= g.cfg.MaxOverridesPerFlag {
		return ErrOverrideLimit
	}
	rec.overrides[userID] = enabled
	delete(g.buckets, bucketKey{key: handle.Key, userID: userID})
	return nil
}

// Revoke drops the override of one user so the rollout answer applies again.
func (g *FlagRolloutGate) Revoke(handle FlagHandle, userID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	rec, err := g.resolveHandleLocked(handle)
	if err != nil {
		return err
	}
	if userID == "" {
		return ErrInvalidArgument
	}
	if _, ok := rec.overrides[userID]; !ok {
		return ErrOverrideMissing
	}
	delete(rec.overrides, userID)
	delete(g.buckets, bucketKey{key: handle.Key, userID: userID})
	return nil
}

// Rotate advances the global generation, drops every cached bucket and returns
// the new generation.
func (g *FlagRolloutGate) Rotate() (uint64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.generation++
	g.buckets = make(map[bucketKey]bucketNote)
	g.rotations++
	return g.generation, nil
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
	g.mu.Lock()
	defer g.mu.Unlock()
	g.clock = now
	return nil
}

// Snapshot exports generations, flags, overrides, cached buckets and counters.
func (g *FlagRolloutGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	snap := GateSnapshot{
		Magic:          SnapshotMagic,
		Version:        SnapshotVersion,
		GateGeneration: g.generation,
		ClockNanos:     g.clock.UnixNano(),
		Stats:          g.statsLocked(),
	}
	keys := make([]string, 0, len(g.flags))
	for key := range g.flags {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		rec := g.flags[key]
		snap.Flags = append(snap.Flags, FlagRecord{
			Key:         key,
			Rollout:     rec.rollout,
			Generation:  rec.generation,
			Evaluations: rec.evaluations,
			Enabled:     rec.enabled,
			CreatedAt:   rec.createdAt,
		})
		users := make([]string, 0, len(rec.overrides))
		for userID := range rec.overrides {
			users = append(users, userID)
		}
		sort.Strings(users)
		for _, userID := range users {
			snap.Overrides = append(snap.Overrides, OverrideRecord{
				Key:     key,
				UserID:  userID,
				Enabled: rec.overrides[userID],
			})
		}
	}
	cached := make([]bucketKey, 0, len(g.buckets))
	for bk := range g.buckets {
		cached = append(cached, bk)
	}
	sort.Slice(cached, func(i, j int) bool {
		if cached[i].key != cached[j].key {
			return cached[i].key < cached[j].key
		}
		return cached[i].userID < cached[j].userID
	})
	for _, bk := range cached {
		note := g.buckets[bk]
		snap.Buckets = append(snap.Buckets, BucketRecord{
			Key:            bk.key,
			UserID:         bk.userID,
			GateGeneration: note.gateGeneration,
			FlagGeneration: note.flagGeneration,
			Bucket:         note.bucket,
		})
	}
	data, err := encodeGateSnapshot(snap)
	if err != nil {
		return nil, err
	}
	g.snapshotSaves++
	return data, nil
}

// Restore validates a snapshot as a whole and replaces the gate state with it.
func (g *FlagRolloutGate) Restore(data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(data) == 0 {
		g.saveFailures++
		return ErrBadSnapshot
	}
	var snap GateSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		g.saveFailures++
		return ErrBadSnapshot
	}
	if err := validateSnapshot(&snap, g.cfg); err != nil {
		g.saveFailures++
		return err
	}
	flags := make(map[string]*flagRecord, len(snap.Flags))
	for _, record := range snap.Flags {
		flags[record.Key] = &flagRecord{
			key:         record.Key,
			rollout:     record.Rollout,
			generation:  record.Generation,
			evaluations: record.Evaluations,
			enabled:     record.Enabled,
			overrides:   make(map[string]bool),
			createdAt:   record.CreatedAt,
		}
	}
	for _, override := range snap.Overrides {
		flags[override.Key].overrides[override.UserID] = override.Enabled
	}
	buckets := make(map[bucketKey]bucketNote, len(snap.Buckets))
	for _, cached := range snap.Buckets {
		buckets[bucketKey{key: cached.Key, userID: cached.UserID}] = bucketNote{
			gateGeneration: cached.GateGeneration,
			flagGeneration: cached.FlagGeneration,
			bucket:         cached.Bucket,
		}
	}
	g.generation = snap.GateGeneration
	g.clock = time.Unix(0, snap.ClockNanos).UTC()
	g.flags = flags
	g.buckets = buckets
	g.evaluations = snap.Stats.Evaluations
	g.enabled = snap.Stats.EnabledCount
	g.overrideHits = snap.Stats.OverrideHits
	g.staleRejects = snap.Stats.StaleRejections
	g.rotations = snap.Stats.Rotations
	g.rolloutChanges = snap.Stats.RolloutChanges
	g.snapshotSaves = snap.Stats.SnapshotSaves
	g.restores = snap.Stats.SnapshotRestores + 1
	g.saveFailures = snap.Stats.SnapshotFailures
	return nil
}

// resolveHandleLocked applies the fixed handle validation order; the caller
// holds the lock.
func (g *FlagRolloutGate) resolveHandleLocked(handle FlagHandle) (*flagRecord, error) {
	if handle.GateGeneration != g.generation {
		g.staleRejects++
		return nil, ErrStaleGeneration
	}
	rec, ok := g.flags[handle.Key]
	if !ok {
		return nil, ErrFlagNotFound
	}
	if handle.FlagGeneration != rec.generation {
		return nil, ErrFlagGeneration
	}
	return rec, nil
}

// decideLocked buckets one user and books the decision; the caller holds the
// lock.
func (g *FlagRolloutGate) decideLocked(key, userID string, rec *flagRecord) Decision {
	bk := bucketKey{key: key, userID: userID}
	note, ok := g.buckets[bk]
	if !ok || note.gateGeneration != g.generation || note.flagGeneration != rec.generation {
		note = bucketNote{
			gateGeneration: g.generation,
			flagGeneration: rec.generation,
			bucket:         bucketFor(key, userID, g.generation, rec.generation, g.cfg.BucketCount),
		}
		if !ok && len(g.buckets) >= g.cfg.MaxTrackedUsers {
			g.buckets = make(map[bucketKey]bucketNote)
		}
		g.buckets[bk] = note
	}
	source := SourceRollout
	enabled := note.bucket*FullRollout < rec.rollout*g.cfg.BucketCount
	if pinned, hit := rec.overrides[userID]; hit {
		enabled = pinned
		source = SourceOverride
		g.overrideHits++
	}
	g.evaluations++
	rec.evaluations++
	if enabled {
		g.enabled++
		rec.enabled++
	}
	return Decision{
		Key:            key,
		UserID:         userID,
		Enabled:        enabled,
		Bucket:         note.bucket,
		Rollout:        rec.rollout,
		FlagGeneration: rec.generation,
		GateGeneration: g.generation,
		Source:         source,
	}
}

// bucketFor derives the stable bucket of one user from the flag key and both
// generations.
func bucketFor(key, userID string, gateGeneration, flagGeneration uint64, bucketCount int) int {
	h := fnv.New64a()
	var buf [8]byte
	h.Write([]byte(key))
	h.Write([]byte{0xff})
	h.Write([]byte(userID))
	binary.LittleEndian.PutUint64(buf[:], gateGeneration)
	h.Write(buf[:])
	binary.LittleEndian.PutUint64(buf[:], flagGeneration)
	h.Write(buf[:])
	return int(splitmix64(h.Sum64()) % uint64(bucketCount))
}

// splitmix64 finalizes the hash so low bits are as uniform as high bits.
func splitmix64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

// validateSnapshot checks a decoded snapshot as a whole against the gate
// bounds; any single violation rejects the restore.
func validateSnapshot(snap *GateSnapshot, cfg Config) error {
	if snap.Magic != SnapshotMagic || snap.Version != SnapshotVersion {
		return ErrBadSnapshot
	}
	if snap.GateGeneration == 0 {
		return ErrBadSnapshot
	}
	if snap.Stats.GateGeneration != snap.GateGeneration {
		return ErrBadSnapshot
	}
	if len(snap.Flags) > cfg.MaxFlags {
		return ErrBadSnapshot
	}
	generations := make(map[string]uint64, len(snap.Flags))
	var evaluations, enabled uint64
	for _, record := range snap.Flags {
		if record.Key == "" || len(record.Key) > MaxFlagKeyLength {
			return ErrBadSnapshot
		}
		if _, dup := generations[record.Key]; dup {
			return ErrBadSnapshot
		}
		if record.Generation == 0 {
			return ErrBadSnapshot
		}
		if record.Rollout < 0 || record.Rollout > FullRollout {
			return ErrBadSnapshot
		}
		generations[record.Key] = record.Generation
		evaluations += record.Evaluations
		enabled += record.Enabled
	}
	type overrideKey struct {
		key    string
		userID string
	}
	seenOverrides := make(map[overrideKey]struct{}, len(snap.Overrides))
	for _, override := range snap.Overrides {
		if _, ok := generations[override.Key]; !ok {
			return ErrBadSnapshot
		}
		ok := overrideKey{key: override.Key, userID: override.UserID}
		if _, dup := seenOverrides[ok]; dup {
			return ErrBadSnapshot
		}
		seenOverrides[ok] = struct{}{}
	}
	if len(snap.Overrides) != snap.Stats.Overrides {
		return ErrBadSnapshot
	}
	if len(snap.Buckets) > cfg.MaxTrackedUsers {
		return ErrBadSnapshot
	}
	for _, cached := range snap.Buckets {
		generation, ok := generations[cached.Key]
		if !ok {
			return ErrBadSnapshot
		}
		if cached.GateGeneration != snap.GateGeneration || cached.FlagGeneration != generation {
			return ErrBadSnapshot
		}
		if cached.Bucket < 0 || cached.Bucket >= cfg.BucketCount {
			return ErrBadSnapshot
		}
	}
	if evaluations != snap.Stats.Evaluations {
		return ErrBadSnapshot
	}
	if enabled != snap.Stats.EnabledCount {
		return ErrBadSnapshot
	}
	if snap.Stats.EnabledCount+snap.Stats.DisabledCount != snap.Stats.Evaluations {
		return ErrBadSnapshot
	}
	return nil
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
