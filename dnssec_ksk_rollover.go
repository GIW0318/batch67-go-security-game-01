package task

import (
	"crypto/sha256"
	"crypto/sha384"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Errors reported while staging a key signing key rollover across the child
// zone DNSKEY set and the parent digest set.
var (
	ErrInvalidKey        = errors.New("invalid zone, key tag or public key")
	ErrDuplicateKey      = errors.New("key tag and algorithm already present in zone")
	ErrZoneInvalid       = errors.New("zone signature unusable")
	ErrKeyNotFound       = errors.New("key not found in zone")
	ErrKeyBudget         = errors.New("zone DNSKEY budget exhausted")
	ErrUnsupportedDigest = errors.New("digest algorithm not supported")
	ErrDigestBudget      = errors.New("distinct digest algorithm budget exhausted")
	ErrDigestNotFound    = errors.New("parent digest not found")
	ErrDigestExists      = errors.New("parent digest already published")
	ErrDigestOrphan      = errors.New("parent digest set does not map to current zone keys")
	ErrStateViolation    = errors.New("rollover stage transition not allowed")
	ErrTooEarly          = errors.New("key not published for a full TTL period")
	ErrCacheStillWarm    = errors.New("old digest may still be cached by validators")
	ErrDoubleSignExpired = errors.New("double signature period exceeded its budget")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

const (
	kskStagePrepublished = "prepublished"
	kskStageDoubleSigned = "double_signed"
	kskStageParentAdded  = "parent_added"
	kskStageParentRemove = "parent_removed"
	kskStageRetired      = "retired"

	kskSnapshotVersion = 1
)

// KskConfig carries the zone key budget, the supported digest algorithms and
// the TTL and double signing limits of a rollover.
type KskConfig struct {
	MaxDNSKEYs          int     `json:"max_dnskeys"`
	DigestAlgorithms    []uint8 `json:"digest_algorithms"`
	MaxDigestAlgorithms int     `json:"max_digest_algorithms"`
	TTL                 int64   `json:"ttl"`
	MaxDoubleSignTicks  int64   `json:"max_double_sign_ticks"`
}

// KskKey is one DNSKEY record of a zone.
type KskKey struct {
	Zone   string `json:"zone"`
	Tag    uint16 `json:"tag"`
	Algo   uint8  `json:"algo"`
	Public string `json:"public"`
}

// KskDigest is one parent side digest of a child zone key.
type KskDigest struct {
	Zone       string `json:"zone"`
	Tag        uint16 `json:"tag"`
	Algo       uint8  `json:"algo"`
	DigestAlgo uint8  `json:"digest_algo"`
	Value      string `json:"value"`
}

// KskRollover is the staged rollover of one zone from an old key to a new key.
type KskRollover struct {
	Zone               string  `json:"zone"`
	OldTag             uint16  `json:"old_tag"`
	OldAlgo            uint8   `json:"old_algo"`
	NewTag             uint16  `json:"new_tag"`
	NewAlgo            uint8   `json:"new_algo"`
	Stage              string  `json:"stage"`
	PrepublishedAt     int64   `json:"prepublished_at"`
	DoubleSignedAt     int64   `json:"double_signed_at"`
	NewDigestAddedAt   int64   `json:"new_digest_added_at"`
	OldDigestRemovedAt int64   `json:"old_digest_removed_at"`
	OldDigestAlgos     []uint8 `json:"old_digest_algos"`
}

// KskStats reports zone, key, digest and stage counters.
type KskStats struct {
	Zones         int `json:"zones"`
	Keys          int `json:"keys"`
	Rollovers     int `json:"rollovers"`
	ParentDigests int `json:"parent_digests"`
	Retired       int `json:"retired"`
	Rejected      int `json:"rejected"`
}

// kskZone is the per zone registry of DNSKEY records, parent digests and the
// staged rollover.
type kskZone struct {
	Keys       []KskKey
	ActiveTag  uint16
	ActiveAlgo uint8
	Digests    []KskDigest
	Roll       *KskRollover
	Invalid    bool
}

// DnssecKskRollover manages the four phase rollover of key signing keys: pre
// publication, double signatures, parent digest switch and old key retirement.
type DnssecKskRollover struct {
	cfg   KskConfig
	now   int64
	mu    sync.Mutex
	zones map[string]*kskZone

	rolloverTotal int
	retiredTotal  int
	rejectedTotal int
}

// NewDnssecKskRollover builds an empty rollover manager with the given limits.
func NewDnssecKskRollover(cfg KskConfig) *DnssecKskRollover {
	return &DnssecKskRollover{
		cfg:   cloneConfig(cfg),
		zones: make(map[string]*kskZone),
	}
}

// Config returns the limits the manager was built with.
func (d *DnssecKskRollover) Config() KskConfig {
	d.mu.Lock()
	defer d.mu.Unlock()
	return cloneConfig(d.cfg)
}

// SetNow moves the logical clock used for publication, cache and double signing
// windows.
func (d *DnssecKskRollover) SetNow(tick int64) {
	d.mu.Lock()
	d.now = tick
	d.mu.Unlock()
}

// RegisterKey adds one DNSKEY record to a zone.
func (d *DnssecKskRollover) RegisterKey(zone string, tag uint16, algo uint8, public string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !validZoneName(zone) || tag == 0 || algo == 0 || strings.TrimSpace(public) == "" {
		return d.rejectLocked(ErrInvalidKey)
	}

	z := d.zones[zone]
	if z == nil {
		z = &kskZone{}
	}
	if d.cfg.MaxDNSKEYs > 0 && len(z.Keys) >= d.cfg.MaxDNSKEYs {
		return d.rejectLocked(ErrKeyBudget)
	}
	if _, ok := findKey(z.Keys, tag, algo); ok {
		return d.rejectLocked(ErrDuplicateKey)
	}

	if d.zones[zone] == nil {
		d.zones[zone] = z
	}
	z.Keys = append(z.Keys, KskKey{Zone: zone, Tag: tag, Algo: algo, Public: public})
	sortKeys(z.Keys)
	if len(z.Keys) == 1 || (z.ActiveTag == 0 && z.ActiveAlgo == 0) {
		z.ActiveTag = tag
		z.ActiveAlgo = algo
	}
	return nil
}

// Keys returns the DNSKEY set of one zone ordered by tag and algorithm.
func (d *DnssecKskRollover) Keys(zone string) []KskKey {
	d.mu.Lock()
	defer d.mu.Unlock()

	z := d.zones[zone]
	if z == nil {
		return nil
	}
	out := make([]KskKey, len(z.Keys))
	copy(out, z.Keys)
	sortKeys(out)
	return out
}

// ZoneDigest computes the parent digest of one key for one digest algorithm.
func (d *DnssecKskRollover) ZoneDigest(zone string, tag uint16, algo uint8, digestAlgo uint8) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !validZoneName(zone) {
		return "", ErrInvalidKey
	}
	z := d.zones[zone]
	if z == nil {
		return "", ErrKeyNotFound
	}
	key, ok := findKey(z.Keys, tag, algo)
	if !ok {
		return "", ErrKeyNotFound
	}
	if !d.digestSupportedLocked(digestAlgo) {
		return "", ErrUnsupportedDigest
	}
	return computeZoneDigest(zone, key, digestAlgo), nil
}

// AddParentDigest publishes the digest of a key in the parent zone: the active
// key before the rollover and the new key during the double signature phase.
func (d *DnssecKskRollover) AddParentDigest(zone string, tag uint16, algo uint8, digestAlgo uint8) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !validZoneName(zone) {
		return d.rejectLocked(ErrInvalidKey)
	}
	z := d.zones[zone]
	if z == nil {
		return d.rejectLocked(ErrKeyNotFound)
	}
	if z.Invalid {
		return d.rejectLocked(ErrZoneInvalid)
	}
	key, ok := findKey(z.Keys, tag, algo)
	if !ok {
		return d.rejectLocked(ErrKeyNotFound)
	}
	if !d.digestSupportedLocked(digestAlgo) {
		return d.rejectLocked(ErrUnsupportedDigest)
	}
	if _, ok := findDigest(z.Digests, tag, algo, digestAlgo); ok {
		return d.rejectLocked(ErrDigestExists)
	}

	roll := z.Roll
	isOld, isNew := false, false
	if roll == nil {
		if tag != z.ActiveTag || algo != z.ActiveAlgo {
			return d.rejectLocked(ErrStateViolation)
		}
	} else {
		isOld = tag == roll.OldTag && algo == roll.OldAlgo
		isNew = tag == roll.NewTag && algo == roll.NewAlgo
		switch roll.Stage {
		case kskStagePrepublished:
			if !isOld {
				return d.rejectLocked(ErrStateViolation)
			}
		case kskStageDoubleSigned:
			if !isOld && !isNew {
				return d.rejectLocked(ErrStateViolation)
			}
			if isNew && d.doubleSignExpiredLocked(roll) {
				return d.rejectLocked(ErrDoubleSignExpired)
			}
		case kskStageParentAdded:
			if !isOld && !isNew {
				return d.rejectLocked(ErrStateViolation)
			}
		case kskStageParentRemove:
			if !isNew {
				return d.rejectLocked(ErrStateViolation)
			}
		case kskStageRetired:
			if !isNew {
				return d.rejectLocked(ErrStateViolation)
			}
		default:
			return d.rejectLocked(ErrStateViolation)
		}
	}

	if d.cfg.MaxDigestAlgorithms > 0 {
		algos := digestAlgosForZone(z.Digests)
		if _, present := algos[digestAlgo]; !present && len(algos) >= d.cfg.MaxDigestAlgorithms {
			return d.rejectLocked(ErrDigestBudget)
		}
	}

	value := computeZoneDigest(zone, key, digestAlgo)

	if roll != nil && roll.Stage == kskStageDoubleSigned && isNew {
		roll.OldDigestAlgos = digestAlgosForKey(z.Digests, roll.OldTag, roll.OldAlgo)
		roll.Stage = kskStageParentAdded
		roll.NewDigestAddedAt = d.now
	}

	z.Digests = append(z.Digests, KskDigest{
		Zone:       zone,
		Tag:        tag,
		Algo:       algo,
		DigestAlgo: digestAlgo,
		Value:      value,
	})
	sortDigests(z.Digests)

	if roll != nil && isOld {
		roll.OldDigestAlgos = addDigestAlgo(roll.OldDigestAlgos, digestAlgo)
	}
	return nil
}

// RemoveParentDigest withdraws one digest from the parent zone after the new
// digest is present.
func (d *DnssecKskRollover) RemoveParentDigest(zone string, tag uint16, algo uint8, digestAlgo uint8) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !validZoneName(zone) {
		return d.rejectLocked(ErrInvalidKey)
	}
	z := d.zones[zone]
	if z == nil {
		return d.rejectLocked(ErrKeyNotFound)
	}
	if z.Invalid {
		return d.rejectLocked(ErrZoneInvalid)
	}
	roll := z.Roll
	if roll == nil || roll.Stage != kskStageParentAdded {
		return d.rejectLocked(ErrStateViolation)
	}
	if _, ok := findKey(z.Keys, tag, algo); !ok {
		return d.rejectLocked(ErrKeyNotFound)
	}
	if tag != roll.OldTag || algo != roll.OldAlgo {
		return d.rejectLocked(ErrStateViolation)
	}
	if d.doubleSignExpiredLocked(roll) {
		return d.rejectLocked(ErrDoubleSignExpired)
	}
	if _, ok := findDigest(z.Digests, tag, algo, digestAlgo); !ok {
		return d.rejectLocked(ErrDigestNotFound)
	}

	for i := range z.Digests {
		if z.Digests[i].Tag == tag && z.Digests[i].Algo == algo && z.Digests[i].DigestAlgo == digestAlgo {
			z.Digests = append(z.Digests[:i], z.Digests[i+1:]...)
			break
		}
	}
	if len(digestsForKey(z.Digests, roll.OldTag, roll.OldAlgo)) == 0 {
		roll.Stage = kskStageParentRemove
		roll.OldDigestRemovedAt = d.now
	}
	return nil
}

// BeginRollover publishes a new key and enters the pre publication phase.
func (d *DnssecKskRollover) BeginRollover(zone string, newTag uint16, newAlgo uint8) (KskRollover, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !validZoneName(zone) {
		return KskRollover{}, d.rejectLocked(ErrInvalidKey)
	}
	z := d.zones[zone]
	if z == nil || len(z.Keys) == 0 || z.Invalid {
		return KskRollover{}, d.rejectLocked(ErrZoneInvalid)
	}
	if z.Roll != nil && z.Roll.Stage != kskStageRetired {
		return KskRollover{}, d.rejectLocked(ErrStateViolation)
	}
	if _, ok := findKey(z.Keys, newTag, newAlgo); !ok {
		return KskRollover{}, d.rejectLocked(ErrKeyNotFound)
	}
	oldKey, ok := findKey(z.Keys, z.ActiveTag, z.ActiveAlgo)
	if !ok {
		return KskRollover{}, d.rejectLocked(ErrZoneInvalid)
	}
	if newTag == z.ActiveTag && newAlgo == z.ActiveAlgo {
		return KskRollover{}, d.rejectLocked(ErrDuplicateKey)
	}
	for _, dg := range z.Digests {
		if _, ok := findKey(z.Keys, dg.Tag, dg.Algo); !ok {
			return KskRollover{}, d.rejectLocked(ErrDigestOrphan)
		}
	}
	if len(digestsForKey(z.Digests, oldKey.Tag, oldKey.Algo)) == 0 {
		return KskRollover{}, d.rejectLocked(ErrDigestOrphan)
	}

	roll := &KskRollover{
		Zone:           zone,
		OldTag:         z.ActiveTag,
		OldAlgo:        z.ActiveAlgo,
		NewTag:         newTag,
		NewAlgo:        newAlgo,
		Stage:          kskStagePrepublished,
		PrepublishedAt: d.now,
		OldDigestAlgos: digestAlgosForKey(z.Digests, z.ActiveTag, z.ActiveAlgo),
	}
	z.Roll = roll
	d.rolloverTotal++
	return copyRollover(roll), nil
}

// DoubleSign signs the DNSKEY record set with both the old and the new key.
func (d *DnssecKskRollover) DoubleSign(zone string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !validZoneName(zone) {
		return d.rejectLocked(ErrInvalidKey)
	}
	z := d.zones[zone]
	if z == nil || z.Invalid {
		return d.rejectLocked(ErrZoneInvalid)
	}
	roll := z.Roll
	if roll == nil || roll.Stage != kskStagePrepublished {
		return d.rejectLocked(ErrStateViolation)
	}
	if _, ok := findKey(z.Keys, roll.OldTag, roll.OldAlgo); !ok {
		return d.rejectLocked(ErrKeyNotFound)
	}
	if _, ok := findKey(z.Keys, roll.NewTag, roll.NewAlgo); !ok {
		return d.rejectLocked(ErrKeyNotFound)
	}
	if !elapsedAtLeast(d.now, roll.PrepublishedAt, d.cfg.TTL) {
		return d.rejectLocked(ErrTooEarly)
	}
	roll.Stage = kskStageDoubleSigned
	roll.DoubleSignedAt = d.now
	return nil
}

// RetireOldKey removes the old key after the old digest is gone and the cache
// lifetime has passed.
func (d *DnssecKskRollover) RetireOldKey(zone string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !validZoneName(zone) {
		return d.rejectLocked(ErrInvalidKey)
	}
	z := d.zones[zone]
	if z == nil || z.Invalid {
		return d.rejectLocked(ErrZoneInvalid)
	}
	roll := z.Roll
	if roll == nil || roll.Stage != kskStageParentRemove {
		return d.rejectLocked(ErrStateViolation)
	}
	if !elapsedAtLeast(d.now, roll.OldDigestRemovedAt, d.cfg.TTL) {
		return d.rejectLocked(ErrCacheStillWarm)
	}
	if len(digestsForKey(z.Digests, roll.OldTag, roll.OldAlgo)) != 0 {
		return d.rejectLocked(ErrDigestOrphan)
	}
	if _, ok := findKey(z.Keys, roll.NewTag, roll.NewAlgo); !ok {
		return d.rejectLocked(ErrKeyNotFound)
	}
	if len(digestsForKey(z.Digests, roll.NewTag, roll.NewAlgo)) == 0 {
		return d.rejectLocked(ErrDigestOrphan)
	}
	for _, dg := range z.Digests {
		if _, ok := findKey(z.Keys, dg.Tag, dg.Algo); !ok {
			return d.rejectLocked(ErrDigestOrphan)
		}
	}

	idx := -1
	for i := range z.Keys {
		if z.Keys[i].Tag == roll.OldTag && z.Keys[i].Algo == roll.OldAlgo {
			idx = i
			break
		}
	}
	if idx < 0 {
		return d.rejectLocked(ErrStateViolation)
	}
	z.Keys = append(z.Keys[:idx], z.Keys[idx+1:]...)
	z.ActiveTag = roll.NewTag
	z.ActiveAlgo = roll.NewAlgo
	roll.Stage = kskStageRetired
	d.retiredTotal++
	return nil
}

// Rollback returns to the double signature phase and restores the old parent
// digest set.
func (d *DnssecKskRollover) Rollback(zone string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !validZoneName(zone) {
		return d.rejectLocked(ErrInvalidKey)
	}
	z := d.zones[zone]
	if z == nil || z.Invalid {
		return d.rejectLocked(ErrZoneInvalid)
	}
	roll := z.Roll
	if roll == nil || (roll.Stage != kskStageParentAdded && roll.Stage != kskStageParentRemove) {
		return d.rejectLocked(ErrStateViolation)
	}
	oldKey, ok := findKey(z.Keys, roll.OldTag, roll.OldAlgo)
	if !ok {
		return d.rejectLocked(ErrKeyNotFound)
	}
	if _, ok := findKey(z.Keys, roll.NewTag, roll.NewAlgo); !ok {
		return d.rejectLocked(ErrKeyNotFound)
	}

	oldAlgos := append([]uint8(nil), roll.OldDigestAlgos...)
	if len(oldAlgos) == 0 {
		oldAlgos = digestAlgosForKey(z.Digests, roll.OldTag, roll.OldAlgo)
	}
	oldAlgos = sortUniqueBytes(oldAlgos)
	if len(oldAlgos) == 0 {
		return d.rejectLocked(ErrDigestOrphan)
	}

	restored := make([]KskDigest, 0, len(oldAlgos))
	for _, digestAlgo := range oldAlgos {
		if !d.digestSupportedLocked(digestAlgo) {
			return d.rejectLocked(ErrUnsupportedDigest)
		}
		restored = append(restored, KskDigest{
			Zone:       zone,
			Tag:        oldKey.Tag,
			Algo:       oldKey.Algo,
			DigestAlgo: digestAlgo,
			Value:      computeZoneDigest(zone, oldKey, digestAlgo),
		})
	}
	sortDigests(restored)

	z.Digests = restored
	roll.Stage = kskStageDoubleSigned
	roll.NewDigestAddedAt = 0
	roll.OldDigestRemovedAt = 0
	roll.OldDigestAlgos = append([]uint8(nil), oldAlgos...)
	return nil
}

// ParentDigests returns the parent digest set of one zone ordered by tag and
// digest algorithm.
func (d *DnssecKskRollover) ParentDigests(zone string) []KskDigest {
	d.mu.Lock()
	defer d.mu.Unlock()

	z := d.zones[zone]
	if z == nil {
		return nil
	}
	out := make([]KskDigest, len(z.Digests))
	copy(out, z.Digests)
	sortDigests(out)
	return out
}

// Rollover returns the current rollover record of one zone.
func (d *DnssecKskRollover) Rollover(zone string) (KskRollover, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	z := d.zones[zone]
	if z == nil || z.Roll == nil {
		return KskRollover{}, false
	}
	return copyRollover(z.Roll), true
}

// ZoneUsable reports whether the zone DNSKEY set can be used for signing.
func (d *DnssecKskRollover) ZoneUsable(zone string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	z := d.zones[zone]
	if z == nil || z.Invalid || len(z.Keys) == 0 {
		return false
	}
	if _, ok := findKey(z.Keys, z.ActiveTag, z.ActiveAlgo); !ok {
		return false
	}
	for _, dg := range z.Digests {
		if _, ok := findKey(z.Keys, dg.Tag, dg.Algo); !ok {
			return false
		}
	}
	return true
}

// Stats returns zone, key, digest and stage counters.
func (d *DnssecKskRollover) Stats() KskStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.statsLocked()
}

// Snapshot serialises zones, DNSKEY sets, parent digests and rollover stages.
func (d *DnssecKskRollover) Snapshot() ([]byte, error) {
	d.mu.Lock()
	snap := kskSnapshot{
		Version: kskSnapshotVersion,
		Config:  cloneConfig(d.cfg),
		Now:     d.now,
		Zones:   make([]kskZoneSnapshot, 0, len(d.zones)),
		Stats:   d.statsLocked(),
	}
	for name, z := range d.zones {
		zs := kskZoneSnapshot{
			Zone:       name,
			Keys:       append([]KskKey(nil), z.Keys...),
			ActiveTag:  z.ActiveTag,
			ActiveAlgo: z.ActiveAlgo,
			Digests:    append([]KskDigest(nil), z.Digests...),
			Invalid:    z.Invalid,
		}
		if z.Roll != nil {
			roll := copyRollover(z.Roll)
			zs.Roll = &roll
		}
		snap.Zones = append(snap.Zones, zs)
	}
	d.mu.Unlock()

	sort.Slice(snap.Zones, func(i, j int) bool { return snap.Zones[i].Zone < snap.Zones[j].Zone })
	return json.Marshal(snap)
}

// Restore replaces the state from a snapshot and rejects unrecognised loads.
func (d *DnssecKskRollover) Restore(data []byte) error {
	if len(data) == 0 {
		d.mu.Lock()
		err := d.rejectLocked(ErrBadSnapshot)
		d.mu.Unlock()
		return err
	}

	var snap kskSnapshot
	if err := json.Unmarshal(data, &snap); err != nil || snap.Version != kskSnapshotVersion {
		d.mu.Lock()
		err := d.rejectLocked(ErrBadSnapshot)
		d.mu.Unlock()
		return err
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	cfg := cloneConfig(d.cfg)
	if !isZeroConfig(snap.Config) {
		cfg = cloneConfig(snap.Config)
	}
	zones, err := buildZonesFromSnapshot(snap.Zones, cfg)
	if err != nil {
		return d.rejectLocked(ErrBadSnapshot)
	}

	rollovers := snap.Stats.Rollovers
	retired := snap.Stats.Retired
	rejected := snap.Stats.Rejected
	if rollovers < 0 || retired < 0 || rejected < 0 {
		return d.rejectLocked(ErrBadSnapshot)
	}
	liveRollovers := 0
	retiredZones := 0
	for _, z := range zones {
		if z.Roll != nil {
			liveRollovers++
			if z.Roll.Stage == kskStageRetired {
				retiredZones++
			}
		}
	}
	if rollovers < liveRollovers {
		rollovers = liveRollovers
	}
	if retired < retiredZones {
		retired = retiredZones
	}

	d.cfg = cfg
	d.zones = zones
	d.now = snap.Now
	d.rolloverTotal = rollovers
	d.retiredTotal = retired
	d.rejectedTotal = rejected
	return nil
}

// kskSnapshot is the wire representation used by Snapshot and Restore.
type kskSnapshot struct {
	Version int               `json:"version"`
	Config  KskConfig         `json:"config"`
	Now     int64             `json:"now"`
	Zones   []kskZoneSnapshot `json:"zones"`
	Stats   KskStats          `json:"stats"`
}

type kskZoneSnapshot struct {
	Zone       string       `json:"zone"`
	Keys       []KskKey     `json:"keys"`
	ActiveTag  uint16       `json:"active_tag"`
	ActiveAlgo uint8        `json:"active_algo"`
	Digests    []KskDigest  `json:"digests"`
	Roll       *KskRollover `json:"rollover,omitempty"`
	Invalid    bool         `json:"invalid,omitempty"`
}

func buildZonesFromSnapshot(zss []kskZoneSnapshot, cfg KskConfig) (map[string]*kskZone, error) {
	zones := make(map[string]*kskZone, len(zss))
	for _, zs := range zss {
		if !validZoneName(zs.Zone) {
			return nil, ErrBadSnapshot
		}
		if _, exists := zones[zs.Zone]; exists {
			return nil, ErrBadSnapshot
		}
		z := &kskZone{Invalid: zs.Invalid}
		seenKeys := make(map[[2]uint32]struct{}, len(zs.Keys))
		for _, key := range zs.Keys {
			if key.Zone == "" {
				key.Zone = zs.Zone
			}
			if key.Zone != zs.Zone || key.Tag == 0 || key.Algo == 0 || strings.TrimSpace(key.Public) == "" {
				return nil, ErrBadSnapshot
			}
			sig := [2]uint32{uint32(key.Tag), uint32(key.Algo)}
			if _, exists := seenKeys[sig]; exists {
				return nil, ErrBadSnapshot
			}
			seenKeys[sig] = struct{}{}
			z.Keys = append(z.Keys, key)
		}
		sortKeys(z.Keys)
		if cfg.MaxDNSKEYs > 0 && len(z.Keys) > cfg.MaxDNSKEYs {
			return nil, ErrBadSnapshot
		}
		if len(z.Keys) == 0 && zs.ActiveTag != 0 {
			return nil, ErrBadSnapshot
		}

		seenDigests := make(map[[3]uint32]struct{}, len(zs.Digests))
		digestAlgos := make(map[uint8]struct{}, len(zs.Digests))
		for _, dg := range zs.Digests {
			if dg.Zone == "" {
				dg.Zone = zs.Zone
			}
			if dg.Zone != zs.Zone || dg.Value == "" {
				return nil, ErrBadSnapshot
			}
			if !digestSupportedByConfig(cfg, dg.DigestAlgo) {
				return nil, ErrBadSnapshot
			}
			if _, ok := findKey(z.Keys, dg.Tag, dg.Algo); !ok {
				return nil, ErrBadSnapshot
			}
			sig := [3]uint32{uint32(dg.Tag), uint32(dg.Algo), uint32(dg.DigestAlgo)}
			if _, exists := seenDigests[sig]; exists {
				return nil, ErrBadSnapshot
			}
			seenDigests[sig] = struct{}{}
			digestAlgos[dg.DigestAlgo] = struct{}{}
			z.Digests = append(z.Digests, dg)
		}
		sortDigests(z.Digests)
		if cfg.MaxDigestAlgorithms > 0 && len(digestAlgos) > cfg.MaxDigestAlgorithms {
			return nil, ErrBadSnapshot
		}

		roll := zs.Roll
		if roll != nil {
			rollCopy := copyRollover(roll)
			if rollCopy.Zone == "" {
				rollCopy.Zone = zs.Zone
			}
			if rollCopy.Zone != zs.Zone {
				return nil, ErrBadSnapshot
			}
			switch rollCopy.Stage {
			case kskStagePrepublished, kskStageDoubleSigned, kskStageParentAdded, kskStageParentRemove:
				if _, ok := findKey(z.Keys, rollCopy.OldTag, rollCopy.OldAlgo); !ok {
					return nil, ErrBadSnapshot
				}
			case kskStageRetired:
				if _, ok := findKey(z.Keys, rollCopy.OldTag, rollCopy.OldAlgo); ok {
					return nil, ErrBadSnapshot
				}
			default:
				return nil, ErrBadSnapshot
			}
			if rollCopy.OldTag == 0 || rollCopy.OldAlgo == 0 || rollCopy.NewTag == 0 || rollCopy.NewAlgo == 0 {
				return nil, ErrBadSnapshot
			}
			if rollCopy.OldTag == rollCopy.NewTag && rollCopy.OldAlgo == rollCopy.NewAlgo {
				return nil, ErrBadSnapshot
			}
			if _, ok := findKey(z.Keys, rollCopy.NewTag, rollCopy.NewAlgo); !ok {
				return nil, ErrBadSnapshot
			}

			oldCount := len(digestsForKey(z.Digests, rollCopy.OldTag, rollCopy.OldAlgo))
			newCount := len(digestsForKey(z.Digests, rollCopy.NewTag, rollCopy.NewAlgo))
			switch rollCopy.Stage {
			case kskStagePrepublished, kskStageDoubleSigned:
				if oldCount == 0 || newCount != 0 {
					return nil, ErrBadSnapshot
				}
			case kskStageParentAdded:
				if oldCount == 0 || newCount == 0 {
					return nil, ErrBadSnapshot
				}
			case kskStageParentRemove, kskStageRetired:
				if oldCount != 0 || newCount == 0 {
					return nil, ErrBadSnapshot
				}
			}
			if len(rollCopy.OldDigestAlgos) > 0 {
				rollCopy.OldDigestAlgos = sortUniqueBytes(rollCopy.OldDigestAlgos)
			}
			z.Roll = &rollCopy
			if rollCopy.Stage == kskStageRetired {
				if zs.ActiveTag == 0 && zs.ActiveAlgo == 0 {
					z.ActiveTag = rollCopy.NewTag
					z.ActiveAlgo = rollCopy.NewAlgo
				} else if zs.ActiveTag != rollCopy.NewTag || zs.ActiveAlgo != rollCopy.NewAlgo {
					return nil, ErrBadSnapshot
				}
			} else {
				if zs.ActiveTag == 0 && zs.ActiveAlgo == 0 {
					z.ActiveTag = rollCopy.OldTag
					z.ActiveAlgo = rollCopy.OldAlgo
				} else if zs.ActiveTag != rollCopy.OldTag || zs.ActiveAlgo != rollCopy.OldAlgo {
					return nil, ErrBadSnapshot
				}
			}
		} else {
			if zs.ActiveTag == 0 && zs.ActiveAlgo == 0 {
				if len(z.Keys) > 0 {
					z.ActiveTag = z.Keys[0].Tag
					z.ActiveAlgo = z.Keys[0].Algo
				}
			}
		}
		if len(z.Keys) > 0 {
			if _, ok := findKey(z.Keys, z.ActiveTag, z.ActiveAlgo); !ok {
				return nil, ErrBadSnapshot
			}
		}
		zones[zs.Zone] = z
	}
	return zones, nil
}

func (d *DnssecKskRollover) statsLocked() KskStats {
	s := KskStats{
		Zones:     len(d.zones),
		Rollovers: d.rolloverTotal,
		Retired:   d.retiredTotal,
		Rejected:  d.rejectedTotal,
	}
	for _, z := range d.zones {
		s.Keys += len(z.Keys)
		s.ParentDigests += len(z.Digests)
	}
	return s
}

func (d *DnssecKskRollover) rejectLocked(err error) error {
	d.rejectedTotal++
	return err
}

func (d *DnssecKskRollover) digestSupportedLocked(digestAlgo uint8) bool {
	return digestSupportedByConfig(d.cfg, digestAlgo)
}

func (d *DnssecKskRollover) doubleSignExpiredLocked(roll *KskRollover) bool {
	if roll == nil || d.cfg.MaxDoubleSignTicks <= 0 || d.now < roll.DoubleSignedAt {
		return false
	}
	return uint64(d.now)-uint64(roll.DoubleSignedAt) > uint64(d.cfg.MaxDoubleSignTicks)
}

func digestSupportedByConfig(cfg KskConfig, digestAlgo uint8) bool {
	for _, a := range cfg.DigestAlgorithms {
		if a == digestAlgo {
			return true
		}
	}
	return false
}

func computeZoneDigest(zone string, key KskKey, digestAlgo uint8) string {
	canonical := fmt.Sprintf("%s\x00%d\x00%d\x00%s\x00%d", zone, key.Tag, key.Algo, key.Public, digestAlgo)
	var encoded string
	switch digestAlgo {
	case 2:
		sum := sha384.Sum384([]byte(canonical))
		encoded = hex.EncodeToString(sum[:])
	case 3:
		sum := sha512.Sum512([]byte(canonical))
		encoded = hex.EncodeToString(sum[:])
	default:
		sum := sha256.Sum256([]byte(canonical))
		encoded = hex.EncodeToString(sum[:])
	}
	return encoded
}

func cloneConfig(cfg KskConfig) KskConfig {
	out := cfg
	if cfg.DigestAlgorithms != nil {
		out.DigestAlgorithms = append([]uint8(nil), cfg.DigestAlgorithms...)
	}
	return out
}

func isZeroConfig(cfg KskConfig) bool {
	return cfg.MaxDNSKEYs == 0 && len(cfg.DigestAlgorithms) == 0 &&
		cfg.MaxDigestAlgorithms == 0 && cfg.TTL == 0 && cfg.MaxDoubleSignTicks == 0
}

func validZoneName(zone string) bool {
	return strings.TrimSpace(zone) != ""
}

func findKey(keys []KskKey, tag uint16, algo uint8) (KskKey, bool) {
	for _, key := range keys {
		if key.Tag == tag && key.Algo == algo {
			return key, true
		}
	}
	return KskKey{}, false
}

func findDigest(digests []KskDigest, tag uint16, algo uint8, digestAlgo uint8) (KskDigest, bool) {
	for _, dg := range digests {
		if dg.Tag == tag && dg.Algo == algo && dg.DigestAlgo == digestAlgo {
			return dg, true
		}
	}
	return KskDigest{}, false
}

func digestsForKey(digests []KskDigest, tag uint16, algo uint8) []KskDigest {
	var out []KskDigest
	for _, dg := range digests {
		if dg.Tag == tag && dg.Algo == algo {
			out = append(out, dg)
		}
	}
	return out
}

func digestAlgosForKey(digests []KskDigest, tag uint16, algo uint8) []uint8 {
	var out []uint8
	for _, dg := range digests {
		if dg.Tag == tag && dg.Algo == algo {
			out = append(out, dg.DigestAlgo)
		}
	}
	return sortUniqueBytes(out)
}

func digestAlgosForZone(digests []KskDigest) map[uint8]struct{} {
	out := make(map[uint8]struct{}, len(digests))
	for _, dg := range digests {
		out[dg.DigestAlgo] = struct{}{}
	}
	return out
}

func addDigestAlgo(algos []uint8, digestAlgo uint8) []uint8 {
	for _, a := range algos {
		if a == digestAlgo {
			return algos
		}
	}
	algos = append(algos, digestAlgo)
	return sortUniqueBytes(algos)
}

func sortUniqueBytes(values []uint8) []uint8 {
	if len(values) == 0 {
		return nil
	}
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	out := values[:0]
	var previous uint8
	first := true
	for _, v := range values {
		if first || v != previous {
			out = append(out, v)
			previous = v
			first = false
		}
	}
	return out
}

func sortKeys(keys []KskKey) {
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Tag != keys[j].Tag {
			return keys[i].Tag < keys[j].Tag
		}
		if keys[i].Algo != keys[j].Algo {
			return keys[i].Algo < keys[j].Algo
		}
		return keys[i].Public < keys[j].Public
	})
}

func sortDigests(digests []KskDigest) {
	sort.Slice(digests, func(i, j int) bool {
		if digests[i].Tag != digests[j].Tag {
			return digests[i].Tag < digests[j].Tag
		}
		if digests[i].Algo != digests[j].Algo {
			return digests[i].Algo < digests[j].Algo
		}
		if digests[i].DigestAlgo != digests[j].DigestAlgo {
			return digests[i].DigestAlgo < digests[j].DigestAlgo
		}
		return digests[i].Value < digests[j].Value
	})
}

func copyRollover(roll *KskRollover) KskRollover {
	out := *roll
	out.OldDigestAlgos = append([]uint8(nil), roll.OldDigestAlgos...)
	return out
}

func elapsedAtLeast(now, start, ticks int64) bool {
	if ticks <= 0 {
		return true
	}
	if now < start {
		return false
	}
	return uint64(now)-uint64(start) >= uint64(ticks)
}
