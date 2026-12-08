package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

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

// KskConfig carries the zone key budget, the supported digest algorithms and
// the TTL and double signing limits of a rollover.
type KskConfig struct {
	MaxDNSKEYs          int
	DigestAlgorithms    []uint8
	MaxDigestAlgorithms int
	TTL                 int64
	MaxDoubleSignTicks  int64
}

// KskKey is one DNSKEY record of a zone.
type KskKey struct {
	Zone   string
	Tag    uint16
	Algo   uint8
	Public string
}

// KskDigest is one parent side digest of a child zone key.
type KskDigest struct {
	Zone       string
	Tag        uint16
	Algo       uint8
	DigestAlgo uint8
	Value      string
}

// KskRollover is the staged rollover of one zone from an old key to a new key.
type KskRollover struct {
	Zone               string
	OldTag             uint16
	OldAlgo            uint8
	NewTag             uint16
	NewAlgo            uint8
	Stage              string
	PrepublishedAt     int64
	DoubleSignedAt     int64
	NewDigestAddedAt   int64
	OldDigestRemovedAt int64
	OldDigestAlgos     []uint8
}

// KskStats reports zone, key, digest and stage counters.
type KskStats struct {
	Zones         int
	Keys          int
	Rollovers     int
	ParentDigests int
	Retired       int
	Rejected      int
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
	stats KskStats
}

// NewDnssecKskRollover builds an empty rollover manager with the given limits.
func NewDnssecKskRollover(cfg KskConfig) *DnssecKskRollover {
	return &DnssecKskRollover{cfg: cfg}
}

// Config returns the limits the manager was built with.
func (d *DnssecKskRollover) Config() KskConfig {
	return d.cfg
}

// SetNow moves the logical clock used for publication, cache and double signing
// windows.
func (d *DnssecKskRollover) SetNow(tick int64) {
	d.now = tick
}

// RegisterKey adds one DNSKEY record to a zone.
func (d *DnssecKskRollover) RegisterKey(zone string, tag uint16, algo uint8, public string) error {
	return errNotImplemented
}

// Keys returns the DNSKEY set of one zone ordered by tag and algorithm.
func (d *DnssecKskRollover) Keys(zone string) []KskKey {
	return nil
}

// ZoneDigest computes the parent digest of one key for one digest algorithm.
func (d *DnssecKskRollover) ZoneDigest(zone string, tag uint16, algo uint8, digestAlgo uint8) (string, error) {
	return "", errNotImplemented
}

// AddParentDigest publishes the digest of a key in the parent zone: the active
// key before the rollover and the new key during the double signature phase.
func (d *DnssecKskRollover) AddParentDigest(zone string, tag uint16, algo uint8, digestAlgo uint8) error {
	return errNotImplemented
}

// RemoveParentDigest withdraws one digest from the parent zone after the new
// digest is present.
func (d *DnssecKskRollover) RemoveParentDigest(zone string, tag uint16, algo uint8, digestAlgo uint8) error {
	return errNotImplemented
}

// BeginRollover publishes a new key and enters the pre publication phase.
func (d *DnssecKskRollover) BeginRollover(zone string, newTag uint16, newAlgo uint8) (KskRollover, error) {
	return KskRollover{}, errNotImplemented
}

// DoubleSign signs the DNSKEY record set with both the old and the new key.
func (d *DnssecKskRollover) DoubleSign(zone string) error {
	return errNotImplemented
}

// RetireOldKey removes the old key after the old digest is gone and the cache
// lifetime has passed.
func (d *DnssecKskRollover) RetireOldKey(zone string) error {
	return errNotImplemented
}

// Rollback returns to the double signature phase and restores the old parent
// digest set.
func (d *DnssecKskRollover) Rollback(zone string) error {
	return errNotImplemented
}

// ParentDigests returns the parent digest set of one zone ordered by tag and
// digest algorithm.
func (d *DnssecKskRollover) ParentDigests(zone string) []KskDigest {
	return nil
}

// Rollover returns the current rollover record of one zone.
func (d *DnssecKskRollover) Rollover(zone string) (KskRollover, bool) {
	return KskRollover{}, false
}

// ZoneUsable reports whether the zone DNSKEY set can be used for signing.
func (d *DnssecKskRollover) ZoneUsable(zone string) bool {
	return false
}

// Stats returns zone, key, digest and stage counters.
func (d *DnssecKskRollover) Stats() KskStats {
	return KskStats{}
}

// Snapshot serialises zones, DNSKEY sets, parent digests and rollover stages.
func (d *DnssecKskRollover) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the state from a snapshot and rejects unrecognised loads.
func (d *DnssecKskRollover) Restore(data []byte) error {
	return errNotImplemented
}
