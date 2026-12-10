package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"sync"
)

// Errors reported by the key rotation cache.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrKeyExists          = errors.New("key already exists")
	ErrKeyNotFound        = errors.New("key not found")
	ErrKeyRevoked         = errors.New("key is revoked")
	ErrKeyCapacity        = errors.New("key capacity reached")
	ErrGenerationConflict = errors.New("rotation generation conflict")
	ErrRotationBudget     = errors.New("rotation budget exhausted for this epoch")
	ErrBatchBudget        = errors.New("verification batch exceeds the configured limit")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Key states kept by the cache.
const (
	// KeyActive marks a key that can verify and rotate.
	KeyActive = "active"
	// KeyRevoked marks a key that has been withdrawn for good.
	KeyRevoked = "revoked"
)

// Reasons recorded on verification verdicts.
const (
	ReasonCurrent      = "current"
	ReasonGrace        = "grace"
	ReasonGraceExpired = "grace-expired"
	ReasonRevoked      = "revoked"
	ReasonUnknown      = "unknown"
	ReasonMismatch     = "mismatch"
)

// KeyCacheConfig bounds one key rotation cache.
type KeyCacheConfig struct {
	// MaxKeys caps the number of key records, revoked records included until
	// they are reclaimed.
	MaxKeys int
	// MaxRotationsPerEpoch caps how many rotations may happen between two
	// epoch advances; the budget is shared by all keys.
	MaxRotationsPerEpoch int
	// GraceGenerations is how many superseded generations still verify after
	// a rotation.
	GraceGenerations uint64
	// RetentionEpochs is how many epochs a revoked record stays on the books
	// before it may be reclaimed.
	RetentionEpochs uint64
	// MaxBatchVerify caps the entries accepted by one verification batch.
	MaxBatchVerify int
}

// KeySpec is the caller supplied identity of one key.
type KeySpec struct {
	KeyID  string
	Owner  string
	Secret string
}

// KeyRecord is the externally visible state of one key.
type KeyRecord struct {
	KeyID         string
	Owner         string
	Generation    uint64
	Epoch         uint64
	State         string
	Retired       int
	Verifications int64
}

// KeyRotation reports the outcome of one rotation.
type KeyRotation struct {
	KeyID      string
	Generation uint64
	Epoch      uint64
	Retired    int
}

// VerifyRequest is one caller supplied verification attempt.
type VerifyRequest struct {
	KeyID  string
	Secret string
}

// VerifyVerdict is the disposition of one verification attempt.
type VerifyVerdict struct {
	KeyID      string
	Valid      bool
	Generation uint64
	Reason     string
}

// BatchVerdict counts what one verification batch did.
type BatchVerdict struct {
	Checked  int
	Valid    int
	Rejected int
	Verdicts []VerifyVerdict
}

// CompactionStatus reports the outcome of one compaction pass.
type CompactionStatus struct {
	RetiredDropped int
	KeysDropped    int
	PendingRetired int
	Epoch          uint64
}

// KeyCacheStats counts the activity of one cache.
type KeyCacheStats struct {
	Keys           int
	Active         int
	Revoked        int
	Registered     int
	Rotations      int
	Revocations    int
	Verifications  int64
	Valid          int64
	Rejected       int64
	Compactions    int
	RetiredDropped int
	KeysDropped    int
	Epoch          uint64
	RotationsUsed  int
}

// KeyRotationCache keeps the key records, their rotation generations and the
// epoch that couples them.
type KeyRotationCache struct {
	cfg   KeyCacheConfig
	mu    sync.Mutex
	epoch uint64
	used  int
	keys  map[string]*keyState
	last  CompactionStatus
	stats KeyCacheStats
}

// maxLinearRetired is the largest retired set searched sequentially. Larger
// sets get an index so verification never compares more than eight candidates:
// the current secret plus at most seven retained secrets.
const maxLinearRetired = 7

// keyState is the private record of one key.
type keyState struct {
	spec          KeySpec
	state         string
	generation    uint64
	epoch         uint64
	revokedEpoch  uint64
	retired       []retiredMaterial
	retiredIndex  map[string]uint64
	verifications int64
}

// retiredMaterial is one superseded secret kept for the grace window.
type retiredMaterial struct {
	generation uint64
	epoch      uint64
	secret     string
}

// NewKeyRotationCache builds an empty cache at epoch one.
func NewKeyRotationCache(cfg KeyCacheConfig) *KeyRotationCache {
	return &KeyRotationCache{
		cfg:   cfg,
		epoch: 1,
		keys:  make(map[string]*keyState),
		stats: KeyCacheStats{Epoch: 1},
	}
}

// Config returns the bounds the cache was built with.
func (c *KeyRotationCache) Config() KeyCacheConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds of the cache. Invalid bounds are rejected
// without changing the cache or its records. Usage already spent in the
// current epoch is kept, clamped to the new rotation budget.
func (c *KeyRotationCache) Configure(cfg KeyCacheConfig) error {
	if !validKeyCacheConfig(cfg) {
		return ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.cfg = cfg
	if c.used > cfg.MaxRotationsPerEpoch {
		c.used = cfg.MaxRotationsPerEpoch
	}
	c.stats.RotationsUsed = c.used
	return nil
}

// RegisterKey adds one active key at generation one of the current epoch. An
// empty identity, owner or secret is rejected with ErrInvalidArgument, a
// duplicate identity with ErrKeyExists and a full cache with ErrKeyCapacity.
func (c *KeyRotationCache) RegisterKey(spec KeySpec) (KeyRecord, error) {
	if spec.KeyID == "" || spec.Owner == "" || spec.Secret == "" {
		return KeyRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.keys[spec.KeyID]; ok {
		return KeyRecord{}, ErrKeyExists
	}
	if len(c.keys) >= c.cfg.MaxKeys {
		return KeyRecord{}, ErrKeyCapacity
	}

	item := &keyState{
		spec:       spec,
		state:      KeyActive,
		generation: 1,
		epoch:      c.epoch,
	}
	c.keys[spec.KeyID] = item
	c.stats.Keys++
	c.stats.Active++
	c.stats.Registered++
	return c.recordLocked(item), nil
}

// RotateKey replaces the secret of one key and advances its generation by one.
// The caller must present the generation it observed: a mismatch is rejected
// with ErrGenerationConflict so only one of several concurrent rotations of the
// same key wins. Unknown keys are rejected with ErrKeyNotFound, revoked keys
// with ErrKeyRevoked, an empty replacement secret with ErrInvalidArgument and
// an exhausted per-epoch rotation budget with ErrRotationBudget. The superseded
// secret is retained for the configured grace generations.
func (c *KeyRotationCache) RotateKey(keyID string, expectedGeneration uint64, newSecret string) (KeyRotation, error) {
	if keyID == "" || newSecret == "" {
		return KeyRotation{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	item, ok := c.keys[keyID]
	if !ok {
		return KeyRotation{}, ErrKeyNotFound
	}
	if item.state == KeyRevoked {
		return KeyRotation{}, ErrKeyRevoked
	}
	if item.generation != expectedGeneration {
		return KeyRotation{}, ErrGenerationConflict
	}
	if c.used >= c.cfg.MaxRotationsPerEpoch {
		return KeyRotation{}, ErrRotationBudget
	}

	item.appendRetired(retiredMaterial{
		generation: item.generation,
		epoch:      item.epoch,
		secret:     item.spec.Secret,
	})
	item.spec.Secret = newSecret
	item.generation++
	item.epoch = c.epoch

	c.used++
	c.stats.Rotations++
	c.stats.RotationsUsed = c.used
	return KeyRotation{
		KeyID:      keyID,
		Generation: item.generation,
		Epoch:      item.epoch,
		Retired:    len(item.retired),
	}, nil
}

// VerifyKey checks one presented secret against one key. The current secret is
// accepted as ReasonCurrent; a superseded secret still inside the grace
// generations as ReasonGrace; older superseded material as ReasonGraceExpired;
// anything else as ReasonMismatch. Revoked and unknown keys report
// ReasonRevoked and ReasonUnknown without an error. Empty arguments are
// rejected with ErrInvalidArgument.
func (c *KeyRotationCache) VerifyKey(keyID string, secret string) (VerifyVerdict, error) {
	if keyID == "" || secret == "" {
		return VerifyVerdict{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	return c.verifyLocked(keyID, secret), nil
}

// VerifyBatch verifies several requests in one call. An empty batch, more
// entries than the configured batch limit or the same key twice is rejected
// with ErrInvalidArgument or ErrBatchBudget and nothing is verified.
func (c *KeyRotationCache) VerifyBatch(requests []VerifyRequest) (BatchVerdict, error) {
	if len(requests) == 0 {
		return BatchVerdict{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if len(requests) > c.cfg.MaxBatchVerify {
		return BatchVerdict{}, ErrBatchBudget
	}

	seen := make(map[string]struct{}, len(requests))
	for _, request := range requests {
		if request.KeyID == "" || request.Secret == "" {
			return BatchVerdict{}, ErrInvalidArgument
		}
		if _, ok := seen[request.KeyID]; ok {
			return BatchVerdict{}, ErrInvalidArgument
		}
		seen[request.KeyID] = struct{}{}
	}

	verdicts := make([]VerifyVerdict, len(requests))
	batch := BatchVerdict{Checked: len(requests), Verdicts: verdicts}
	for i, request := range requests {
		verdict := c.verifyLocked(request.KeyID, request.Secret)
		verdicts[i] = verdict
		if verdict.Valid {
			batch.Valid++
		} else {
			batch.Rejected++
		}
	}
	return batch, nil
}

// RevokeKey withdraws one key for good. Unknown keys are rejected with
// ErrKeyNotFound and an already revoked key with ErrKeyRevoked. The record
// keeps occupying a slot until it is reclaimed by compaction.
func (c *KeyRotationCache) RevokeKey(keyID string) error {
	if keyID == "" {
		return ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	item, ok := c.keys[keyID]
	if !ok {
		return ErrKeyNotFound
	}
	if item.state == KeyRevoked {
		return ErrKeyRevoked
	}
	item.state = KeyRevoked
	item.revokedEpoch = c.epoch
	c.stats.Active--
	c.stats.Revoked++
	c.stats.Revocations++
	return nil
}

// Key reports one record without exposing the material behind it.
func (c *KeyRotationCache) Key(keyID string) (KeyRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.keys[keyID]
	if !ok {
		return KeyRecord{}, false
	}
	return c.recordLocked(item), true
}

// Keys reports every record ordered by identity, revoked records included.
func (c *KeyRotationCache) Keys() []KeyRecord {
	c.mu.Lock()
	defer c.mu.Unlock()

	records := make([]KeyRecord, 0, len(c.keys))
	for _, item := range c.keys {
		records = append(records, c.recordLocked(item))
	}
	sort.Slice(records, func(i, j int) bool { return records[i].KeyID < records[j].KeyID })
	return records
}

// KeyCount reports how many key records the cache holds, revoked records
// included.
func (c *KeyRotationCache) KeyCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.keys)
}

// RevokedCount reports how many key records are revoked and not reclaimed yet.
func (c *KeyRotationCache) RevokedCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.Revoked
}

// RetiredSecrets reports how many superseded secrets one key still keeps.
func (c *KeyRotationCache) RetiredSecrets(keyID string) (int, error) {
	if keyID == "" {
		return 0, ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.keys[keyID]
	if !ok {
		return 0, ErrKeyNotFound
	}
	return len(item.retired), nil
}

// GenerationOf reports the current rotation generation of one key.
func (c *KeyRotationCache) GenerationOf(keyID string) (uint64, error) {
	if keyID == "" {
		return 0, ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.keys[keyID]
	if !ok {
		return 0, ErrKeyNotFound
	}
	return item.generation, nil
}

// RotateEpoch advances the epoch and resets the shared rotation budget. It
// returns the new epoch.
func (c *KeyRotationCache) RotateEpoch() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epoch++
	c.used = 0
	c.stats.Epoch = c.epoch
	c.stats.RotationsUsed = 0
	return c.epoch
}

// Epoch returns the current epoch.
func (c *KeyRotationCache) Epoch() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.epoch
}

// RotationsRemaining reports how many rotations the current epoch still
// allows.
func (c *KeyRotationCache) RotationsRemaining() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	remaining := c.cfg.MaxRotationsPerEpoch - c.used
	if remaining < 0 {
		return 0
	}
	return remaining
}

// Compact drops superseded material that lies outside the grace generations
// and reclaims revoked keys whose revocation epoch is more than
// RetentionEpochs behind the current epoch. PendingRetired reports material
// still inside the grace window.
func (c *KeyRotationCache) Compact() (CompactionStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	status := CompactionStatus{Epoch: c.epoch}
	for keyID, item := range c.keys {
		if item.state == KeyRevoked && c.epoch >= item.revokedEpoch &&
			c.epoch-item.revokedEpoch > c.cfg.RetentionEpochs {
			status.KeysDropped++
			status.RetiredDropped += len(item.retired)
			delete(c.keys, keyID)
			c.stats.Keys--
			c.stats.Revoked--
			c.stats.KeysDropped++
			c.stats.RetiredDropped += len(item.retired)
			continue
		}

		if len(item.retired) == 0 {
			continue
		}
		oldRetired := item.retired
		kept := oldRetired[:0]
		for _, material := range oldRetired {
			if item.generation > material.generation &&
				item.generation-material.generation > c.cfg.GraceGenerations {
				status.RetiredDropped++
				c.stats.RetiredDropped++
				continue
			}
			kept = append(kept, material)
		}
		// Clear the unused tail so dropped secret strings become collectible
		// even when the retained slice reuses its old backing array.
		for i := len(kept); i < len(oldRetired); i++ {
			oldRetired[i] = retiredMaterial{}
		}
		switch {
		case len(kept) == 0:
			item.retired = nil
		case cap(oldRetired) > 16 && cap(oldRetired) > 2*len(kept):
			item.retired = append([]retiredMaterial(nil), kept...)
		default:
			item.retired = kept
		}
		item.rebuildRetiredIndex()
	}

	for _, item := range c.keys {
		status.PendingRetired += len(item.retired)
	}
	c.last = status
	c.stats.Compactions++
	return status, nil
}

// Compaction reports the outcome of the latest compaction pass.
func (c *KeyRotationCache) Compaction() CompactionStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

// Stats reports the counters of the cache.
func (c *KeyRotationCache) Stats() KeyCacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

const snapshotMagic = "KRC1"

type snapshotData struct {
	Config KeyCacheConfig   `json:"config"`
	Epoch  uint64           `json:"epoch"`
	Used   int              `json:"used"`
	Keys   []snapshotKey    `json:"keys"`
	Last   CompactionStatus `json:"last"`
	Stats  KeyCacheStats    `json:"stats"`
}

type snapshotKey struct {
	KeyID         string            `json:"key_id"`
	Owner         string            `json:"owner"`
	Secret        string            `json:"secret"`
	State         string            `json:"state"`
	Generation    uint64            `json:"generation"`
	Epoch         uint64            `json:"epoch"`
	RevokedEpoch  uint64            `json:"revoked_epoch,omitempty"`
	Retired       []snapshotRetired `json:"retired"`
	Verifications int64             `json:"verifications"`
}

type snapshotRetired struct {
	Generation uint64 `json:"generation"`
	Epoch      uint64 `json:"epoch"`
	Secret     string `json:"secret"`
}

type parsedSnapshot struct {
	cfg   KeyCacheConfig
	epoch uint64
	used  int
	keys  map[string]*keyState
	last  CompactionStatus
	stats KeyCacheStats
}

// Snapshot exports the whole cache as opaque bytes.
func (c *KeyRotationCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	ids := make([]string, 0, len(c.keys))
	for keyID := range c.keys {
		ids = append(ids, keyID)
	}
	sort.Strings(ids)

	data := snapshotData{
		Config: c.cfg,
		Epoch:  c.epoch,
		Used:   c.used,
		Last:   c.last,
		Stats:  c.stats,
		Keys:   make([]snapshotKey, 0, len(ids)),
	}
	for _, keyID := range ids {
		item := c.keys[keyID]
		key := snapshotKey{
			KeyID:         item.spec.KeyID,
			Owner:         item.spec.Owner,
			Secret:        item.spec.Secret,
			State:         item.state,
			Generation:    item.generation,
			Epoch:         item.epoch,
			RevokedEpoch:  item.revokedEpoch,
			Verifications: item.verifications,
			Retired:       make([]snapshotRetired, len(item.retired)),
		}
		for i, material := range item.retired {
			key.Retired[i] = snapshotRetired{
				Generation: material.generation,
				Epoch:      material.epoch,
				Secret:     material.secret,
			}
		}
		data.Keys = append(data.Keys, key)
	}

	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(payload)
	out := make([]byte, len(snapshotMagic)+len(digest)+len(payload))
	copy(out, snapshotMagic)
	copy(out[len(snapshotMagic):], digest[:])
	copy(out[len(snapshotMagic)+len(digest):], payload)
	return out, nil
}

// Restore replaces the whole cache with an opaque snapshot. A malformed
// snapshot is rejected without changing the current cache.
func (c *KeyRotationCache) Restore(data []byte) error {
	parsed, err := parseSnapshot(data)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = parsed.cfg
	c.epoch = parsed.epoch
	c.used = parsed.used
	c.keys = parsed.keys
	c.last = parsed.last
	c.stats = parsed.stats
	return nil
}

func (c *KeyRotationCache) recordLocked(item *keyState) KeyRecord {
	return KeyRecord{
		KeyID:         item.spec.KeyID,
		Owner:         item.spec.Owner,
		Generation:    item.generation,
		Epoch:         item.epoch,
		State:         item.state,
		Retired:       len(item.retired),
		Verifications: item.verifications,
	}
}

func (c *KeyRotationCache) verifyLocked(keyID, secret string) VerifyVerdict {
	item, ok := c.keys[keyID]
	if !ok {
		c.stats.Verifications++
		c.stats.Rejected++
		return VerifyVerdict{KeyID: keyID, Reason: ReasonUnknown}
	}

	item.verifications++
	c.stats.Verifications++
	if item.state == KeyRevoked {
		c.stats.Rejected++
		return VerifyVerdict{
			KeyID:      keyID,
			Generation: item.generation,
			Reason:     ReasonRevoked,
		}
	}
	if item.spec.Secret == secret {
		c.stats.Valid++
		return VerifyVerdict{
			KeyID:      keyID,
			Valid:      true,
			Generation: item.generation,
			Reason:     ReasonCurrent,
		}
	}

	if generation, found := item.findRetired(secret); found {
		if item.generation >= generation && item.generation-generation <= c.cfg.GraceGenerations {
			c.stats.Valid++
			return VerifyVerdict{
				KeyID:      keyID,
				Valid:      true,
				Generation: generation,
				Reason:     ReasonGrace,
			}
		}
		c.stats.Rejected++
		return VerifyVerdict{
			KeyID:      keyID,
			Generation: generation,
			Reason:     ReasonGraceExpired,
		}
	}

	c.stats.Rejected++
	return VerifyVerdict{
		KeyID:      keyID,
		Generation: item.generation,
		Reason:     ReasonMismatch,
	}
}

func (item *keyState) appendRetired(material retiredMaterial) {
	item.retired = append(item.retired, material)
	if item.retiredIndex != nil {
		if previous, ok := item.retiredIndex[material.secret]; !ok || material.generation > previous {
			item.retiredIndex[material.secret] = material.generation
		}
		return
	}
	if len(item.retired) > maxLinearRetired {
		item.rebuildRetiredIndex()
	}
}

func (item *keyState) findRetired(secret string) (uint64, bool) {
	if item.retiredIndex != nil {
		generation, ok := item.retiredIndex[secret]
		return generation, ok
	}
	var generation uint64
	found := false
	for _, material := range item.retired {
		if material.secret == secret && (!found || material.generation > generation) {
			generation = material.generation
			found = true
		}
	}
	return generation, found
}

func (item *keyState) rebuildRetiredIndex() {
	if len(item.retired) <= maxLinearRetired {
		item.retiredIndex = nil
		return
	}
	index := make(map[string]uint64, len(item.retired))
	for _, material := range item.retired {
		if previous, ok := index[material.secret]; !ok || material.generation > previous {
			index[material.secret] = material.generation
		}
	}
	item.retiredIndex = index
}

func parseSnapshot(data []byte) (parsedSnapshot, error) {
	headerSize := len(snapshotMagic) + sha256.Size
	if len(data) < headerSize || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return parsedSnapshot{}, ErrBadSnapshot
	}
	payload := data[headerSize:]
	digest := sha256.Sum256(payload)
	if !bytes.Equal(data[len(snapshotMagic):headerSize], digest[:]) {
		return parsedSnapshot{}, ErrBadSnapshot
	}

	var dataValue snapshotData
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&dataValue); err != nil {
		return parsedSnapshot{}, ErrBadSnapshot
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return parsedSnapshot{}, ErrBadSnapshot
	}

	if !validKeyCacheConfig(dataValue.Config) || dataValue.Epoch == 0 ||
		dataValue.Used < 0 || dataValue.Used > dataValue.Config.MaxRotationsPerEpoch {
		return parsedSnapshot{}, ErrBadSnapshot
	}
	if dataValue.Last.Epoch > dataValue.Epoch ||
		dataValue.Last.RetiredDropped < 0 || dataValue.Last.KeysDropped < 0 ||
		dataValue.Last.PendingRetired < 0 {
		return parsedSnapshot{}, ErrBadSnapshot
	}

	stats := dataValue.Stats
	if stats.Epoch != dataValue.Epoch || stats.RotationsUsed != dataValue.Used ||
		stats.Keys < 0 || stats.Active < 0 || stats.Revoked < 0 ||
		stats.Registered < 0 || stats.Rotations < 0 || stats.Revocations < 0 ||
		stats.Verifications < 0 || stats.Valid < 0 || stats.Rejected < 0 ||
		stats.Compactions < 0 || stats.RetiredDropped < 0 || stats.KeysDropped < 0 ||
		stats.Valid+stats.Rejected != stats.Verifications {
		return parsedSnapshot{}, ErrBadSnapshot
	}

	keys := make(map[string]*keyState, len(dataValue.Keys))
	active := 0
	revoked := 0
	var verified int64
	for _, key := range dataValue.Keys {
		if key.KeyID == "" || key.Owner == "" || key.Secret == "" || key.Generation == 0 ||
			key.Epoch == 0 || key.Epoch > dataValue.Epoch || key.Verifications < 0 {
			return parsedSnapshot{}, ErrBadSnapshot
		}
		if _, exists := keys[key.KeyID]; exists {
			return parsedSnapshot{}, ErrBadSnapshot
		}
		switch key.State {
		case KeyActive:
			if key.RevokedEpoch != 0 {
				return parsedSnapshot{}, ErrBadSnapshot
			}
			active++
		case KeyRevoked:
			if key.RevokedEpoch == 0 || key.RevokedEpoch > dataValue.Epoch {
				return parsedSnapshot{}, ErrBadSnapshot
			}
			revoked++
		default:
			return parsedSnapshot{}, ErrBadSnapshot
		}

		retired := make([]retiredMaterial, len(key.Retired))
		var previousGeneration uint64
		for i, material := range key.Retired {
			if material.Secret == "" || material.Generation == 0 ||
				material.Generation >= key.Generation || material.Epoch == 0 ||
				material.Epoch > dataValue.Epoch ||
				(previousGeneration != 0 && material.Generation <= previousGeneration) {
				return parsedSnapshot{}, ErrBadSnapshot
			}
			previousGeneration = material.Generation
			retired[i] = retiredMaterial{
				generation: material.Generation,
				epoch:      material.Epoch,
				secret:     material.Secret,
			}
		}
		verified += key.Verifications
		item := &keyState{
			spec: KeySpec{
				KeyID:  key.KeyID,
				Owner:  key.Owner,
				Secret: key.Secret,
			},
			state:         key.State,
			generation:    key.Generation,
			epoch:         key.Epoch,
			revokedEpoch:  key.RevokedEpoch,
			retired:       retired,
			verifications: key.Verifications,
		}
		item.rebuildRetiredIndex()
		keys[key.KeyID] = item
	}

	if stats.Keys != len(keys) || stats.Active != active || stats.Revoked != revoked ||
		verified > stats.Verifications {
		return parsedSnapshot{}, ErrBadSnapshot
	}

	return parsedSnapshot{
		cfg:   dataValue.Config,
		epoch: dataValue.Epoch,
		used:  dataValue.Used,
		keys:  keys,
		last:  dataValue.Last,
		stats: stats,
	}, nil
}

// validKeyCacheConfig reports whether the bounds are usable.
func validKeyCacheConfig(cfg KeyCacheConfig) bool {
	return cfg.MaxKeys > 0 &&
		cfg.MaxRotationsPerEpoch > 0 &&
		cfg.MaxBatchVerify > 0
}
