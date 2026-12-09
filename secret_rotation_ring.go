package task

import (
	"errors"
	"sort"
	"sync"
	"time"
)

// Default limits applied by the constructor when a field is left at its zero
// value.
const (
	DefaultMaxKeys       = 64
	DefaultMaxBytes      = 8 << 20
	DefaultOverlapWindow = 30 * time.Second
)

// Errors returned by the rotation ring.
var (
	// ErrInvalidArgument is returned for empty identifiers, empty material,
	// non-positive limits and nil clocks.
	ErrInvalidArgument = errors.New("invalid argument")
	// ErrBadSnapshot is returned when a snapshot is internally inconsistent;
	// the live ring must stay untouched in that case.
	ErrBadSnapshot = errors.New("malformed snapshot")
	// ErrBudget is returned when the key ring cannot admit another key
	// without crossing its key-count or byte limits.
	ErrBudget = errors.New("budget exhausted")
	// ErrStaleGeneration is returned when a ciphertext carries a generation
	// that no longer matches the key it names.
	ErrStaleGeneration = errors.New("stale generation")
	// ErrKeyAbsent is returned for identifiers that are not in the ring.
	ErrKeyAbsent = errors.New("key is not present in the ring")
	// ErrKeyDecommissioned is returned for keys that have left the ring's
	// usable lifetime, including an overlap key whose window has elapsed.
	ErrKeyDecommissioned = errors.New("key is decommissioned")
	// ErrKeyNotEligible is returned when encryption names a key that is only
	// allowed to decrypt during its overlap window.
	ErrKeyNotEligible = errors.New("key is not eligible for encryption")
	// ErrKeyDuplicate is returned when an identifier is rotated in twice.
	ErrKeyDuplicate = errors.New("key identifier already registered")
	// ErrPrimaryProtected is returned when an explicit retirement targets the
	// one key currently allowed to encrypt.
	ErrPrimaryProtected = errors.New("primary key cannot be retired")
)

// Clock supplies the ring's notion of now; SetClock allows tests and callers
// to drive overlap windows without sleeping.
type Clock func() time.Time

// Config bounds the ring. MaxKeys limits the number of retained key records,
// MaxBytes limits the sum of key-material bytes, and OverlapWindow is the
// decrypt-only lifetime granted to a key that has just been demoted.
type Config struct {
	MaxKeys       int
	MaxBytes      int
	OverlapWindow time.Duration
}

// KeyState is the lifecycle position of one key.
type KeyState uint8

const (
	// KeyActive is the single key allowed to encrypt new ciphertext.
	KeyActive KeyState = iota + 1
	// KeyOverlap may decrypt ciphertexts produced by its own generation but
	// may not encrypt; it becomes retired when its window elapses.
	KeyOverlap
	// KeyRetired must never decrypt again.
	KeyRetired
)

// KeyInfo is a detached view of one key record.
type KeyInfo struct {
	KeyID       string
	State       KeyState
	Generation  uint64
	EffectiveAt time.Time
	RetireAt    time.Time
	Bytes       int
}

// Ciphertext names the key generation that produced it and carries the sealed
// payload.
type Ciphertext struct {
	KeyID      string
	Generation uint64
	Body       []byte
}

// Stats counts ring activity. RetiredDecrypts counts decryptions that
// succeeded with a retired key; a correct ring keeps it at zero forever.
type Stats struct {
	Encrypts        uint64
	Decrypts        uint64
	Rotations       uint64
	Retires         uint64
	Reencrypts      uint64
	RetiredDecrypts uint64
	Restores        uint64
	Rejected        uint64
}

// SnapshotKey is one key record captured in a snapshot.
type SnapshotKey struct {
	KeyID       string
	State       KeyState
	Generation  uint64
	EffectiveAt time.Time
	RetireAt    time.Time
	Bytes       int
}

// Snapshot is a detached point-in-time copy of the ring and its counters.
type Snapshot struct {
	Version     uint64
	Generation  uint64
	ActiveKeyID string
	Keys        []SnapshotKey
	Stats       Stats
}

type keyRecord struct {
	info     KeyInfo
	material []byte
}

// SecretRotationRing owns the key ring, the single active generation and the
// encryption/decryption counters that every mutating operation shares.
type SecretRotationRing struct {
	mu      sync.Mutex
	cfg     Config
	clock   Clock
	version uint64

	generation uint64
	activeID   string
	keys       map[string]*keyRecord
	totalBytes int

	stats Stats
}

// NewSecretRotationRing builds an empty ring. Zero-valued limits fall back to
// the package defaults; the returned object is always usable.
func NewSecretRotationRing(cfg Config) *SecretRotationRing {
	if cfg.MaxKeys <= 0 {
		cfg.MaxKeys = DefaultMaxKeys
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultMaxBytes
	}
	if cfg.OverlapWindow <= 0 {
		cfg.OverlapWindow = DefaultOverlapWindow
	}
	return &SecretRotationRing{
		cfg:   cfg,
		clock: time.Now,
		keys:  make(map[string]*keyRecord),
	}
}

// Config returns the current limits.
func (r *SecretRotationRing) Config() Config {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

// Generation returns the newest key generation admitted by the ring.
func (r *SecretRotationRing) Generation() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.generation
}

// refreshLocked lazily retires overlap keys whose window has elapsed. It must_fn
// be called with the mutex held on every access path.
func (r *SecretRotationRing) refreshLocked(now time.Time) {
	for _, rec := range r.keys {
		if rec.info.State == KeyOverlap && !rec.info.RetireAt.After(now) {
			rec.info.State = KeyRetired
		}
	}
}

// Configure validates and replaces the limits. Invalid limits, or limits that
// the existing ring cannot fit into, must leave the ring unchanged.
func (r *SecretRotationRing) Configure(cfg Config) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cfg.MaxKeys <= 0 || cfg.MaxBytes <= 0 || cfg.OverlapWindow <= 0 {
		r.stats.Rejected++
		return ErrInvalidArgument
	}
	if len(r.keys) > cfg.MaxKeys || r.totalBytes > cfg.MaxBytes {
		r.stats.Rejected++
		return ErrBudget
	}
	r.cfg = cfg
	return nil
}

// SetClock replaces the time source; a nil clock is rejected.
func (r *SecretRotationRing) SetClock(clock Clock) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if clock == nil {
		r.stats.Rejected++
		return ErrInvalidArgument
	}
	r.clock = clock
	return nil
}

// Rotate admits keyID with the supplied material as the new active key. The
// previous active key becomes an overlap key whose retire instant is now plus
// the configured overlap window; its effective instant is preserved.
func (r *SecretRotationRing) Rotate(keyID string, material []byte) (KeyInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if keyID == "" || len(material) == 0 {
		r.stats.Rejected++
		return KeyInfo{}, ErrInvalidArgument
	}
	if _, exists := r.keys[keyID]; exists {
		r.stats.Rejected++
		return KeyInfo{}, ErrKeyDuplicate
	}
	if len(r.keys) >= r.cfg.MaxKeys || r.totalBytes+len(material) > r.cfg.MaxBytes {
		r.stats.Rejected++
		return KeyInfo{}, ErrBudget
	}
	now := r.clock()
	r.refreshLocked(now)
	if prev, ok := r.keys[r.activeID]; ok && prev.info.State == KeyActive {
		prev.info.State = KeyOverlap
		prev.info.RetireAt = now.Add(r.cfg.OverlapWindow)
	}
	r.generation++
	rec := &keyRecord{
		info: KeyInfo{
			KeyID:       keyID,
			State:       KeyActive,
			Generation:  r.generation,
			EffectiveAt: now,
			Bytes:       len(material),
		},
		material: append([]byte(nil), material...),
	}
	r.keys[keyID] = rec
	r.activeID = keyID
	r.totalBytes += len(material)
	r.version++
	r.stats.Rotations++
	return rec.info, nil
}

// seal xors plaintext with the key material; it is its own inverse.
func seal(material, data []byte) []byte {
	out := make([]byte, len(data))
	for i := range data {
		out[i] = data[i] ^ material[i%len(material)]
	}
	return out
}

// Encrypt seals plaintext under the active key. A key in overlap or retired
// state must be rejected, and the returned ciphertext must carry the active
// key's identifier and generation.
func (r *SecretRotationRing) Encrypt(keyID string, plaintext []byte) (Ciphertext, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refreshLocked(r.clock())
	rec, ok := r.keys[keyID]
	if !ok {
		r.stats.Rejected++
		return Ciphertext{}, ErrKeyAbsent
	}
	if rec.info.State != KeyActive {
		r.stats.Rejected++
		return Ciphertext{}, ErrKeyNotEligible
	}
	r.stats.Encrypts++
	return Ciphertext{
		KeyID:      keyID,
		Generation: rec.info.Generation,
		Body:       seal(rec.material, plaintext),
	}, nil
}

// decryptLocked opens a ciphertext whose key is active or inside its overlap
// window. The caller must hold the mutex and must have refreshed the ring.
func (r *SecretRotationRing) decryptLocked(cipher Ciphertext) ([]byte, error) {
	rec, ok := r.keys[cipher.KeyID]
	if !ok {
		return nil, ErrKeyAbsent
	}
	if cipher.Generation != rec.info.Generation {
		return nil, ErrStaleGeneration
	}
	if rec.info.State == KeyRetired {
		return nil, ErrKeyDecommissioned
	}
	return seal(rec.material, cipher.Body), nil
}

// Decrypt opens a ciphertext whose key is active or inside its overlap
// window. Retired keys, unknown identifiers and generation mismatches must be
// rejected without ever counting a successful retired decryption.
func (r *SecretRotationRing) Decrypt(cipher Ciphertext) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refreshLocked(r.clock())
	plain, err := r.decryptLocked(cipher)
	if err != nil {
		r.stats.Rejected++
		return nil, err
	}
	r.stats.Decrypts++
	return plain, nil
}

// Retire moves one key to the retired state immediately. Retiring an already
// retired key is an idempotent no-op; retiring the active key is rejected.
func (r *SecretRotationRing) Retire(keyID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refreshLocked(r.clock())
	rec, ok := r.keys[keyID]
	if !ok {
		r.stats.Rejected++
		return ErrKeyAbsent
	}
	if rec.info.State == KeyActive {
		r.stats.Rejected++
		return ErrPrimaryProtected
	}
	if rec.info.State == KeyRetired {
		return nil
	}
	rec.info.State = KeyRetired
	r.version++
	r.stats.Retires++
	return nil
}

// Verify reports whether one key may still be used for decryption.
func (r *SecretRotationRing) Verify(keyID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refreshLocked(r.clock())
	rec, ok := r.keys[keyID]
	if !ok {
		return ErrKeyAbsent
	}
	if rec.info.State == KeyRetired {
		return ErrKeyDecommissioned
	}
	return nil
}

// Reencrypt opens a ciphertext and seals the same plaintext under the current
// active key, so old ciphertexts can be migrated before their overlap window
// closes.
func (r *SecretRotationRing) Reencrypt(cipher Ciphertext) (Ciphertext, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refreshLocked(r.clock())
	plain, err := r.decryptLocked(cipher)
	if err != nil {
		r.stats.Rejected++
		return Ciphertext{}, err
	}
	active, ok := r.keys[r.activeID]
	if !ok || active.info.State != KeyActive {
		r.stats.Rejected++
		return Ciphertext{}, ErrKeyAbsent
	}
	r.stats.Reencrypts++
	return Ciphertext{
		KeyID:      active.info.KeyID,
		Generation: active.info.Generation,
		Body:       seal(active.material, plain),
	}, nil
}

// Lookup returns a detached copy of one key record.
func (r *SecretRotationRing) Lookup(keyID string) (KeyInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refreshLocked(r.clock())
	rec, ok := r.keys[keyID]
	if !ok {
		return KeyInfo{}, false
	}
	return rec.info, true
}

// Snapshot returns a detached copy of the ring, sorted by effective instant
// and then by identifier, together with the counters.
func (r *SecretRotationRing) Snapshot() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refreshLocked(r.clock())
	keys := make([]SnapshotKey, 0, len(r.keys))
	for _, rec := range r.keys {
		info := rec.info
		keys = append(keys, SnapshotKey{
			KeyID:       info.KeyID,
			State:       info.State,
			Generation:  info.Generation,
			EffectiveAt: info.EffectiveAt,
			RetireAt:    info.RetireAt,
			Bytes:       info.Bytes,
		})
	}
	sort.Slice(keys, func(i, j int) bool {
		if !keys[i].EffectiveAt.Equal(keys[j].EffectiveAt) {
			return keys[i].EffectiveAt.Before(keys[j].EffectiveAt)
		}
		return keys[i].KeyID < keys[j].KeyID
	})
	return Snapshot{
		Version:     r.version,
		Generation:  r.generation,
		ActiveKeyID: r.activeID,
		Keys:        keys,
		Stats:       r.stats,
	}
}

// Restore validates a whole snapshot and replaces the ring atomically. Any
// inconsistency must be rejected as ErrBadSnapshot with no state change.
func (r *SecretRotationRing) Restore(s Snapshot) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.clock()

	seen := make(map[string]struct{}, len(s.Keys))
	gens := make(map[uint64]struct{}, len(s.Keys))
	var active *SnapshotKey
	totalBytes := 0
	for i := range s.Keys {
		k := &s.Keys[i]
		if k.KeyID == "" || k.Bytes < 0 {
			r.stats.Rejected++
			return ErrBadSnapshot
		}
		if k.State != KeyActive && k.State != KeyOverlap && k.State != KeyRetired {
			r.stats.Rejected++
			return ErrBadSnapshot
		}
		if _, dup := seen[k.KeyID]; dup {
			r.stats.Rejected++
			return ErrBadSnapshot
		}
		seen[k.KeyID] = struct{}{}
		if _, dup := gens[k.Generation]; dup {
			r.stats.Rejected++
			return ErrBadSnapshot
		}
		gens[k.Generation] = struct{}{}
		if k.Generation == 0 || k.Generation > s.Generation {
			r.stats.Rejected++
			return ErrBadSnapshot
		}
		if k.State == KeyOverlap && (!k.RetireAt.After(k.EffectiveAt) || !k.RetireAt.After(now)) {
			r.stats.Rejected++
			return ErrBadSnapshot
		}
		if k.State == KeyActive {
			if active != nil {
				r.stats.Rejected++
				return ErrBadSnapshot
			}
			active = k
		}
		totalBytes += k.Bytes
	}
	if len(s.Keys) == 0 {
		if s.ActiveKeyID != "" || s.Generation != 0 {
			r.stats.Rejected++
			return ErrBadSnapshot
		}
	} else {
		if active == nil || active.KeyID != s.ActiveKeyID || active.Generation != s.Generation {
			r.stats.Rejected++
			return ErrBadSnapshot
		}
	}
	if len(s.Keys) > r.cfg.MaxKeys || totalBytes > r.cfg.MaxBytes {
		r.stats.Rejected++
		return ErrBudget
	}

	keys := make(map[string]*keyRecord, len(s.Keys))
	for i := range s.Keys {
		k := s.Keys[i]
		keys[k.KeyID] = &keyRecord{info: KeyInfo{
			KeyID:       k.KeyID,
			State:       k.State,
			Generation:  k.Generation,
			EffectiveAt: k.EffectiveAt,
			RetireAt:    k.RetireAt,
			Bytes:       k.Bytes,
		}}
	}
	r.keys = keys
	r.totalBytes = totalBytes
	if active != nil {
		r.activeID = active.KeyID
	} else {
		r.activeID = ""
	}
	r.generation = s.Generation
	r.version = s.Version
	r.stats = s.Stats
	r.stats.Restores++
	return nil
}

// Stats returns a copy of the counters.
func (r *SecretRotationRing) Stats() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stats
}
