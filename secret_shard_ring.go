package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported while issuing, checking and combining secret shards.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrThreshold       = errors.New("threshold not met")
	ErrDuplicateShard  = errors.New("duplicate shard")
	ErrStaleGeneration = errors.New("stale generation")
	ErrBadShard        = errors.New("bad shard")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Config bounds one shard ring.
type Config struct {
	ShardCount          int
	Threshold           int
	RetainedGenerations int
}

// Shard is one issued fragment of the current generation.
type Shard struct {
	ID         string
	Index      int
	Generation uint64
	Fragment   []byte
}

// ShardInfo is the externally visible state of one shard slot.
type ShardInfo struct {
	Index         int
	Generation    uint64
	MaterialBytes int
}

// Stats counts the activity of one shard ring.
type Stats struct {
	Issues          int
	IssueRejected   int
	Combines        int
	CombineRejected int
	Verifies        int
	VerifyRejected  int
	Rotations       int
	Restores        int
}

// SecretShardRing keeps the shard material of the current generation and
// combines a threshold number of fragments into the shared secret.
type SecretShardRing struct {
	mu         sync.Mutex
	cfg        Config
	generation uint64
	material   [][]byte
	stats      Stats
}

// NewSecretShardRing builds a ring in its first generation.
func NewSecretShardRing(cfg Config) *SecretShardRing {
	return &SecretShardRing{
		cfg:        cfg,
		generation: 1,
		material:   nil,
	}
}

// Config returns the bounds the ring was built with.
func (r *SecretShardRing) Config() Config {
	return r.cfg
}

// Configure replaces the bounds used by subsequent operations.
func (r *SecretShardRing) Configure(cfg Config) error {
	return errNotImplemented
}

// Generation returns the current generation.
func (r *SecretShardRing) Generation() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.generation
}

// Threshold returns the number of shards needed to combine the secret.
func (r *SecretShardRing) Threshold() int {
	return r.cfg.Threshold
}

// Rotate advances the generation and replaces the shard material.
func (r *SecretShardRing) Rotate() (uint64, error) {
	return 0, errNotImplemented
}

// IssueShard returns one fragment of the current generation.
func (r *SecretShardRing) IssueShard(index int) (Shard, error) {
	return Shard{}, errNotImplemented
}

// ShardInfo reports the visible state of one shard slot.
func (r *SecretShardRing) ShardInfo(index int) (ShardInfo, bool) {
	return ShardInfo{}, false
}

// Combine rebuilds the shared secret from a threshold number of shards.
func (r *SecretShardRing) Combine(shards []Shard) ([]byte, error) {
	return nil, errNotImplemented
}

// Verify checks one shard against the current generation without combining
// it.
func (r *SecretShardRing) Verify(shard Shard) error {
	return errNotImplemented
}

// Stats reports the counters of the ring.
func (r *SecretShardRing) Stats() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stats
}

// Snapshot exports the whole ring, including shard material and counters.
func (r *SecretShardRing) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ring with a snapshot.
func (r *SecretShardRing) Restore(data []byte) error {
	return errNotImplemented
}

// shardRingSnapshot is the serialized form written by Snapshot.
type shardRingSnapshot struct {
	Config     Config
	Generation uint64
	Material   [][]byte
	Stats      Stats
}

// marshalShardRingSnapshot encodes a shard ring snapshot.
func marshalShardRingSnapshot(snap shardRingSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
