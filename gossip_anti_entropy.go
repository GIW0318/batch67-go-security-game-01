package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the anti-entropy exchange.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrPeerNotFound     = errors.New("peer not found")
	ErrPeerExists       = errors.New("peer already registered")
	ErrPeerCap          = errors.New("peer capacity exhausted")
	ErrUnknownKey       = errors.New("key not found")
	ErrStaleVersion     = errors.New("version is not newer than the local version")
	ErrAlreadyDeleted   = errors.New("key is already a tombstone")
	ErrDigestRegression = errors.New("digest acknowledgement moves backwards")
	ErrKeyCap           = errors.New("key capacity exhausted")
	ErrTombstoneCap     = errors.New("tombstone capacity exhausted")
	ErrSealed           = errors.New("exchange is sealed")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Key states kept by the exchange.
const (
	KeyActive    = "active"
	KeyTombstone = "tombstone"
)

// GossipConfig bounds one exchange.
type GossipConfig struct {
	MaxPeers      int
	MaxKeys       int
	MaxTombstones int
}

// Peer is one replica and the versions it already knows.
type Peer struct {
	ID    string
	Known int
}

// KeyState is one replicated key.
type KeyState struct {
	Key     string
	Version int
	Value   string
	State   string
}

// DigestEntry is one key version offered to a peer.
type DigestEntry struct {
	Key     string
	Version int
}

// MergeResult describes one applied merge.
type MergeResult struct {
	Key     string
	Version int
	Applied bool
	Stale   bool
}

// GossipStats counts the activity of one exchange.
type GossipStats struct {
	Keys       int
	Tombstones int
	Peers      int
	Merges     int
	Applied    int
	Stale      int
	Rejections int
}

// AntiEntropy exchanges digests between replicas and merges newer versions,
// keeping tombstones so deleted values cannot be refilled by older peers.
type AntiEntropy struct {
	cfg    GossipConfig
	mu     sync.Mutex
	seq    uint64
	gen    uint64
	keys   map[string]*KeyState
	peers  map[string]*Peer
	known  map[string]map[string]int
	stats  GossipStats
	sealed bool
}

// NewAntiEntropy builds an empty exchange with the given bounds.
func NewAntiEntropy(cfg GossipConfig) *AntiEntropy {
	return &AntiEntropy{
		cfg:   cfg,
		keys:  make(map[string]*KeyState),
		peers: make(map[string]*Peer),
		known: make(map[string]map[string]int),
	}
}

// Configure replaces the bounds of the exchange.
func (a *AntiEntropy) Configure(cfg GossipConfig) error {
	return errNotImplemented
}

// Config returns the bounds the exchange was built with.
func (a *AntiEntropy) Config() GossipConfig {
	return a.cfg
}

// RegisterPeer adds one replica and its known-version table.
func (a *AntiEntropy) RegisterPeer(id string) (Peer, error) {
	return Peer{}, errNotImplemented
}

// Set stores one key version when it is newer than the local version.
func (a *AntiEntropy) Set(key string, version int, value string) (MergeResult, error) {
	return MergeResult{}, errNotImplemented
}

// Delete writes a newer tombstone for one key.
func (a *AntiEntropy) Delete(key string, version int) (MergeResult, error) {
	return MergeResult{}, errNotImplemented
}

// Merge applies one peer version when it is newer than the local version.
func (a *AntiEntropy) Merge(peerID, key string, version int, value string) (MergeResult, error) {
	return MergeResult{}, errNotImplemented
}

// Digest returns the key versions one peer has not acknowledged.
func (a *AntiEntropy) Digest(peerID string, limit int) ([]DigestEntry, error) {
	return nil, errNotImplemented
}

// AckDigest records that one peer knows a key version.
func (a *AntiEntropy) AckDigest(peerID, key string, version int) error {
	return errNotImplemented
}

// Key returns one replicated key.
func (a *AntiEntropy) Key(key string) (KeyState, bool) {
	return KeyState{}, false
}

// Keys returns every replicated key ordered by name.
func (a *AntiEntropy) Keys() []KeyState {
	return nil
}

// Version reports the local version of one key.
func (a *AntiEntropy) Version(key string) int {
	return 0
}

// Peer returns one registered peer.
func (a *AntiEntropy) Peer(id string) (Peer, bool) {
	return Peer{}, false
}

// Peers returns every registered peer.
func (a *AntiEntropy) Peers() []Peer {
	return nil
}

// Tombstones reports how many tombstones are retained.
func (a *AntiEntropy) Tombstones() int {
	return 0
}

// Stats reports the counters of the exchange.
func (a *AntiEntropy) Stats() GossipStats {
	return GossipStats{}
}

// Snapshot exports the keys, peer digests and counters.
func (a *AntiEntropy) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole exchange state with a snapshot.
func (a *AntiEntropy) Restore(data []byte) error {
	return errNotImplemented
}

// SetMaxTombstones replaces the tombstone retention limit.
func (a *AntiEntropy) SetMaxTombstones(n int) error {
	return errNotImplemented
}

// SetMaxKeys replaces the key capacity.
func (a *AntiEntropy) SetMaxKeys(n int) error {
	return errNotImplemented
}

// Seal stops the exchange from accepting new keys.
func (a *AntiEntropy) Seal() error {
	return errNotImplemented
}

// Sealed reports whether the exchange has been sealed.
func (a *AntiEntropy) Sealed() bool {
	return false
}

// Generation reports the snapshot generation.
func (a *AntiEntropy) Generation() uint64 {
	return 0
}

// Audit returns a stable copy of every key.
func (a *AntiEntropy) Audit() []KeyState {
	return nil
}

// gossipSnapshot is the serialized form written by Snapshot.
type gossipSnapshot struct {
	Config GossipConfig
	Seq    uint64
	Gen    uint64
	Keys   []KeyState
	Peers  []Peer
	Known  map[string]map[string]int
	Stats  GossipStats
	Sealed bool
}

// marshalGossipSnapshot encodes a snapshot.
func marshalGossipSnapshot(snap gossipSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validGossipConfig reports whether the bounds are usable.
func validGossipConfig(cfg GossipConfig) bool {
	return cfg.MaxPeers > 0 && cfg.MaxKeys > 0 && cfg.MaxTombstones >= 0
}
