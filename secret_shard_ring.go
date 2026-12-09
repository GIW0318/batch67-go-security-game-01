package task

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

const (
	shardFragmentBytes  = 32
	secretBytes         = 32
	maxShardsPerCombine = 32
	snapshotVersion     = 1
	snapshotMagic       = "SSRING01"
	snapshotHeaderBytes = len(snapshotMagic) + 8 + sha256.Size
	maxSnapshotBytes    = 256 << 20
	maxShardSlots       = 4096
	maxShardIDAttempts  = 8
	randomShardIDBytes  = 18
)

// Errors reported while issuing, checking and combining secret shards.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrThreshold       = errors.New("threshold not met")
	ErrDuplicateShard  = errors.New("duplicate shard")
	ErrStaleGeneration = errors.New("stale generation")
	ErrBadShard        = errors.New("bad shard")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

var errEntropySource = errors.New("entropy source failed")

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

type issuedShard struct {
	index    int
	fragment []byte
}

// SecretShardRing keeps the shard material of the current generation and
// combines a threshold number of fragments into the shared secret.
type SecretShardRing struct {
	mu         sync.Mutex
	cfg        Config
	generation uint64
	secret     []byte
	material   [][]byte
	issued     map[string]issuedShard
	stats      Stats
}

// NewSecretShardRing builds a ring in its first generation.
func NewSecretShardRing(cfg Config) *SecretShardRing {
	r := &SecretShardRing{
		cfg:        cfg,
		generation: 1,
		issued:     make(map[string]issuedShard),
	}
	if validConfig(cfg) {
		secret, material, err := newGeneration(cfg.ShardCount)
		if err == nil {
			r.secret = secret
			r.material = material
		}
	}
	return r
}

// Config returns the bounds the ring was built with.
func (r *SecretShardRing) Config() Config {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

// Configure replaces the bounds used by subsequent operations. Existing
// slots and their material are preserved when they still fit the new bounds;
// newly visible slots receive fresh material.
func (r *SecretShardRing) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.secret) != secretBytes {
		secret, material, err := newGeneration(cfg.ShardCount)
		if err != nil {
			return errEntropySource
		}
		r.secret = secret
		r.material = material
		r.issued = make(map[string]issuedShard)
		r.cfg = cfg
		return nil
	}

	if cfg.ShardCount > len(r.material) {
		extra := cfg.ShardCount - len(r.material)
		newMaterial := make([][]byte, extra)
		for i := range newMaterial {
			buf := make([]byte, shardFragmentBytes)
			if _, err := rand.Read(buf); err != nil {
				return errEntropySource
			}
			newMaterial[i] = buf
		}
		r.material = append(r.material, newMaterial...)
	} else {
		r.material = r.material[:cfg.ShardCount]
	}

	r.cfg = cfg
	for id, shard := range r.issued {
		if shard.index >= cfg.ShardCount {
			delete(r.issued, id)
		}
	}
	return nil
}

// Generation returns the current generation.
func (r *SecretShardRing) Generation() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.generation
}

// Threshold returns the number of shards needed to combine the secret.
func (r *SecretShardRing) Threshold() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg.Threshold
}

// Rotate advances the generation and replaces the shard material.
func (r *SecretShardRing) Rotate() (uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !validConfig(r.cfg) {
		return 0, ErrInvalidArgument
	}
	if r.generation == ^uint64(0) {
		return 0, ErrInvalidArgument
	}

	secret, material, err := newGeneration(r.cfg.ShardCount)
	if err != nil {
		return 0, errEntropySource
	}

	r.generation++
	r.secret = secret
	r.material = material
	r.issued = make(map[string]issuedShard)
	r.stats.Rotations++
	return r.generation, nil
}

// IssueShard returns one fragment of the current generation.
func (r *SecretShardRing) IssueShard(index int) (Shard, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !validConfig(r.cfg) || len(r.secret) != secretBytes || len(r.material) != r.cfg.ShardCount ||
		index < 0 || index >= r.cfg.ShardCount {
		r.stats.IssueRejected++
		return Shard{}, ErrInvalidArgument
	}

	id, err := r.newShardID()
	if err != nil {
		r.stats.IssueRejected++
		return Shard{}, err
	}

	fragment := append([]byte(nil), r.material[index]...)
	r.issued[id] = issuedShard{index: index, fragment: fragment}
	r.stats.Issues++

	return Shard{
		ID:         id,
		Index:      index,
		Generation: r.generation,
		Fragment:   append([]byte(nil), fragment...),
	}, nil
}

// ShardInfo reports the visible state of one shard slot.
func (r *SecretShardRing) ShardInfo(index int) (ShardInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !validConfig(r.cfg) || index < 0 || index >= r.cfg.ShardCount ||
		index >= len(r.material) || len(r.material[index]) != shardFragmentBytes {
		return ShardInfo{}, false
	}
	return ShardInfo{
		Index:         index,
		Generation:    r.generation,
		MaterialBytes: len(r.material[index]),
	}, true
}

// Combine rebuilds the shared secret from a threshold number of shards.
func (r *SecretShardRing) Combine(shards []Shard) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	reject := func(err error) ([]byte, error) {
		r.stats.CombineRejected++
		return nil, err
	}

	if len(shards) > maxShardsPerCombine {
		return reject(ErrInvalidArgument)
	}
	if len(shards) < r.cfg.Threshold {
		return reject(ErrThreshold)
	}
	if !validConfig(r.cfg) || len(r.secret) != secretBytes {
		return reject(ErrInvalidArgument)
	}

	seen := make([]bool, r.cfg.ShardCount)
	for _, shard := range shards {
		if err := r.verifyShard(shard); err != nil {
			return reject(err)
		}
		if seen[shard.Index] {
			return reject(ErrDuplicateShard)
		}
		seen[shard.Index] = true
	}

	r.stats.Combines++
	return append([]byte(nil), r.secret...), nil
}

// Verify checks one shard against the current generation without combining
// it.
func (r *SecretShardRing) Verify(shard Shard) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.stats.Verifies++
	if err := r.verifyShard(shard); err != nil {
		r.stats.VerifyRejected++
		return err
	}
	return nil
}

func (r *SecretShardRing) verifyShard(shard Shard) error {
	if shard.Generation != r.generation {
		if shard.Generation == 0 {
			return ErrInvalidArgument
		}
		return ErrStaleGeneration
	}
	if !verifyShardBinding(shard) || shard.Index >= r.cfg.ShardCount {
		return ErrInvalidArgument
	}

	issued, ok := r.issued[shard.ID]
	if !ok || issued.index != shard.Index || !bytes.Equal(issued.fragment, shard.Fragment) {
		return ErrBadShard
	}
	return nil
}

func (r *SecretShardRing) newShardID() (string, error) {
	for attempt := 0; attempt < maxShardIDAttempts; attempt++ {
		random := make([]byte, randomShardIDBytes)
		if _, err := rand.Read(random); err != nil {
			return "", errEntropySource
		}
		id := fmt.Sprintf("%d.%s", r.generation, base64.RawURLEncoding.EncodeToString(random))
		if _, exists := r.issued[id]; !exists {
			return id, nil
		}
	}
	return "", errEntropySource
}

// Stats reports the counters of the ring.
func (r *SecretShardRing) Stats() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stats
}

// Snapshot exports the whole ring, including shard material and counters.
func (r *SecretShardRing) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	snap := shardRingSnapshot{
		Version:    snapshotVersion,
		Config:     r.cfg,
		Generation: r.generation,
		Secret:     append([]byte(nil), r.secret...),
		Material:   cloneMaterial(r.material),
		Issued:     make([]issuedShardSnapshot, 0, len(r.issued)),
		Stats:      r.stats,
	}
	for id, shard := range r.issued {
		snap.Issued = append(snap.Issued, issuedShardSnapshot{
			ID:       id,
			Index:    shard.index,
			Fragment: append([]byte(nil), shard.fragment...),
		})
	}
	sortIssuedSnapshots(snap.Issued)

	payload, err := marshalShardRingSnapshot(snap)
	if err != nil {
		return nil, err
	}
	return sealSnapshot(payload), nil
}

// Restore replaces the whole ring with a snapshot.
func (r *SecretShardRing) Restore(data []byte) error {
	payload, err := openSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	var snap shardRingSnapshot
	if err := json.Unmarshal(payload, &snap); err != nil || !validSnapshot(snap) {
		return ErrBadSnapshot
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.cfg = snap.Config
	r.generation = snap.Generation
	r.secret = append([]byte(nil), snap.Secret...)
	r.material = cloneMaterial(snap.Material)
	r.issued = make(map[string]issuedShard, len(snap.Issued))
	for _, shard := range snap.Issued {
		r.issued[shard.ID] = issuedShard{
			index:    shard.Index,
			fragment: append([]byte(nil), shard.Fragment...),
		}
	}
	r.stats = snap.Stats
	r.stats.Restores++
	return nil
}

type issuedShardSnapshot struct {
	ID       string
	Index    int
	Fragment []byte
}

// shardRingSnapshot is the serialized form written by Snapshot.
type shardRingSnapshot struct {
	Version    int
	Config     Config
	Generation uint64
	Secret     []byte
	Material   [][]byte
	Issued     []issuedShardSnapshot
	Stats      Stats
}

// marshalShardRingSnapshot encodes a shard ring snapshot.
func marshalShardRingSnapshot(snap shardRingSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

func validConfig(cfg Config) bool {
	return cfg.ShardCount > 0 &&
		cfg.ShardCount <= maxShardSlots &&
		cfg.Threshold > 0 &&
		cfg.Threshold <= cfg.ShardCount &&
		cfg.RetainedGenerations >= 0
}

func newGeneration(shardCount int) ([]byte, [][]byte, error) {
	secret := make([]byte, secretBytes)
	if _, err := rand.Read(secret); err != nil {
		return nil, nil, errEntropySource
	}

	material := make([][]byte, shardCount)
	for i := range material {
		buf := make([]byte, shardFragmentBytes)
		if _, err := rand.Read(buf); err != nil {
			return nil, nil, errEntropySource
		}
		material[i] = buf
	}
	return secret, material, nil
}

func verifyShardBinding(shard Shard) bool {
	return shard.ID != "" &&
		shard.Index >= 0 &&
		len(shard.Fragment) == shardFragmentBytes
}

func cloneMaterial(material [][]byte) [][]byte {
	cloned := make([][]byte, len(material))
	for i := range material {
		cloned[i] = append([]byte(nil), material[i]...)
	}
	return cloned
}

func sealSnapshot(payload []byte) []byte {
	out := make([]byte, snapshotHeaderBytes+len(payload))
	copy(out, snapshotMagic)
	binary.BigEndian.PutUint64(out[len(snapshotMagic):], uint64(len(payload)))
	sum := sha256.Sum256(payload)
	copy(out[len(snapshotMagic)+8:], sum[:])
	copy(out[snapshotHeaderBytes:], payload)
	return out
}

func openSnapshot(data []byte) ([]byte, error) {
	if len(data) < snapshotHeaderBytes || len(data) > snapshotHeaderBytes+maxSnapshotBytes {
		return nil, ErrBadSnapshot
	}
	if !bytes.Equal(data[:len(snapshotMagic)], []byte(snapshotMagic)) {
		return nil, ErrBadSnapshot
	}
	payloadLen := binary.BigEndian.Uint64(data[len(snapshotMagic) : len(snapshotMagic)+8])
	if payloadLen != uint64(len(data)-snapshotHeaderBytes) {
		return nil, ErrBadSnapshot
	}
	payload := data[snapshotHeaderBytes:]
	sum := sha256.Sum256(payload)
	if subtle.ConstantTimeCompare(data[len(snapshotMagic)+8:snapshotHeaderBytes], sum[:]) != 1 {
		return nil, ErrBadSnapshot
	}
	return payload, nil
}

func validSnapshot(snap shardRingSnapshot) bool {
	if snap.Version != snapshotVersion || !validConfig(snap.Config) ||
		snap.Generation == 0 ||
		len(snap.Secret) != secretBytes ||
		len(snap.Material) != snap.Config.ShardCount ||
		!validStats(snap.Stats) {
		return false
	}

	for _, material := range snap.Material {
		if len(material) != shardFragmentBytes {
			return false
		}
	}

	issuedIDs := make(map[string]struct{}, len(snap.Issued))
	for _, shard := range snap.Issued {
		if shard.ID == "" || shard.Index < 0 || shard.Index >= snap.Config.ShardCount ||
			len(shard.Fragment) != shardFragmentBytes {
			return false
		}
		if _, duplicate := issuedIDs[shard.ID]; duplicate {
			return false
		}
		issuedIDs[shard.ID] = struct{}{}
		if !bytes.Equal(shard.Fragment, snap.Material[shard.Index]) {
			return false
		}
	}
	return true
}

func validStats(stats Stats) bool {
	return stats.Issues >= 0 &&
		stats.IssueRejected >= 0 &&
		stats.Combines >= 0 &&
		stats.CombineRejected >= 0 &&
		stats.Verifies >= 0 &&
		stats.VerifyRejected >= 0 &&
		stats.Rotations >= 0 &&
		stats.Restores >= 0
}

func sortIssuedSnapshots(shards []issuedShardSnapshot) {
	sort.Slice(shards, func(i, j int) bool {
		return shards[i].ID < shards[j].ID
	})
}
