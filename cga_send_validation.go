package task

import (
	"errors"
	"sync"
)

// Errors reported while generating cryptographically generated addresses and
// validating neighbor advertisements against the recorded address parameters.
var (
	ErrInvalidInterface     = errors.New("invalid interface or prefix")
	ErrInvalidSec           = errors.New("security parameter out of range")
	ErrInterfaceExists      = errors.New("interface already configured")
	ErrUnknownInterface     = errors.New("interface not configured")
	ErrInvalidKey           = errors.New("invalid address public key")
	ErrCollisionBudget      = errors.New("collision counter budget exhausted")
	ErrLeadingZeros         = errors.New("address hash misses required leading zeros")
	ErrBadSignature         = errors.New("advertisement signature invalid")
	ErrTimestampWindow      = errors.New("advertisement timestamp outside allowed skew")
	ErrTimestampReplay      = errors.New("advertisement timestamp not newer than watermark")
	ErrRouterUnauthorized   = errors.New("router advertisement not authorized")
	ErrInvalidRouter        = errors.New("invalid router authorization record")
	ErrCacheBudget          = errors.New("neighbor cache entry budget exhausted")
	ErrUnverifiedBudget     = errors.New("unverified advertisement budget exhausted")
	ErrBadSnapshot          = errors.New("malformed snapshot")
	ErrInvalidAdvertisement = errors.New("invalid neighbor advertisement")
)

// CgaConfig carries the collision counter bound, the cache and skew limits and
// the unverified advertisement budget of one node.
type CgaConfig struct {
	MaxCollision    int
	MaxCacheEntries int
	TimestampWindow int64
	CacheLifetime   int64
	MaxUnverified   int
}

// CgaAddress is one cryptographically generated address with the parameters
// that produced it. The interface identifier is derived from the hash chain.
type CgaAddress struct {
	Prefix      string
	PublicKey   string
	Ext         string
	Collision   int
	Sec         int
	InterfaceID string
}

// Advertisement is a signed neighbor advertisement carrying the address
// parameters, a timestamp, a link layer address and an optional router proof.
type Advertisement struct {
	Address     CgaAddress
	Timestamp   int64
	LLAddr      string
	Router      bool
	RouterProof string
	Signature   string
}

// NeighborEntry is one verified neighbor cache entry.
type NeighborEntry struct {
	Address   string
	LLAddr    string
	Timestamp int64
	Router    bool
	Verified  bool
}

// CgaStats reports generation, verification and eviction counters.
type CgaStats struct {
	Addresses  int
	Verified   int
	Dropped    int
	RouterOK   int
	Expired    int
	Unverified int
}

// CgaSendValidation generates cryptographically generated addresses and
// validates neighbor advertisements before they enter the neighbor cache.
type CgaSendValidation struct {
	cfg         CgaConfig
	mu          sync.Mutex
	now         int64
	interfaces  map[string]*cgaInterfaceState
	digestCache map[string]struct{}
	stats       CgaStats
}

// NewCgaSendValidation builds an empty node with the given limits.
func NewCgaSendValidation(cfg CgaConfig) *CgaSendValidation {
	return &CgaSendValidation{
		cfg:         cfg,
		interfaces:  make(map[string]*cgaInterfaceState),
		digestCache: make(map[string]struct{}),
	}
}

// Config returns the limits the node was built with.
func (s *CgaSendValidation) Config() CgaConfig {
	return s.cfg
}

// SetNow moves the logical clock used for skew and cache lifetime checks.
func (s *CgaSendValidation) SetNow(now int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

// Stats returns a consistent copy of the node counters.
func (s *CgaSendValidation) Stats() CgaStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}
