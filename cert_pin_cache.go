package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the pin cache.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrBadSnapshot     = errors.New("malformed checkpoint")
	ErrPinExists       = errors.New("pin material already present")
	ErrPinBudget       = errors.New("pin budget exhausted")
)

// Pin states reported by the cache.
const (
	PinActive  = "active"
	PinRetired = "retired"
	PinUnknown = "unknown"
)

// PinCacheConfig bounds one pin cache.
type PinCacheConfig struct {
	MaxPins        int
	MaxPinsPerHost int
	MaxPinBytes    int
	MaxHosts       int
}

// PinInfo is the externally visible state of one stored pin.
type PinInfo struct {
	Fingerprint string
	State       string
	Generation  uint64
}

// PinVerdict is the disposition of one pin verification.
type PinVerdict struct {
	Accepted         bool
	Reason           string
	Fingerprint      string
	PolicyGeneration uint64
	Comparisons      int
}

// PolicyState is the visible state of one host policy after a change.
type PolicyState struct {
	Host       string
	Generation uint64
	Active     int
	Retired    int
}

// PinCacheStats counts the activity of one pin cache.
type PinCacheStats struct {
	Hosts         int
	Pins          int
	ActivePins    int
	Added         uint64
	Retired       uint64
	Rotations     uint64
	Verifications uint64
	Rejections    uint64
	Comparisons   uint64
	Restores      uint64
}

// CertPinCache stores certificate pin material per host.
type CertPinCache struct {
	mu    sync.Mutex
	cfg   PinCacheConfig
	stats PinCacheStats
}

// NewCertPinCache builds an empty cache with the given bounds.
func NewCertPinCache(cfg PinCacheConfig) *CertPinCache {
	return &CertPinCache{cfg: cfg}
}

// Config returns the bounds the cache was built with.
func (c *CertPinCache) Config() PinCacheConfig {
	return c.cfg
}

// Configure replaces the bounds used by later operations.
func (c *CertPinCache) Configure(cfg PinCacheConfig) error {
	return errNotImplemented
}

// AddPin stores one active pin for a host.
func (c *CertPinCache) AddPin(host, pin string) (PinInfo, error) {
	return PinInfo{}, errNotImplemented
}

// RetirePin stops accepting one pin for a host.
func (c *CertPinCache) RetirePin(host, pin string) error {
	return errNotImplemented
}

// RotatePin retires the active set of a host and promotes one new pin.
func (c *CertPinCache) RotatePin(host, pin string) (PolicyState, error) {
	return PolicyState{}, errNotImplemented
}

// SwitchPolicy replaces the active pin set of a host.
func (c *CertPinCache) SwitchPolicy(host string, pins []string) (PolicyState, error) {
	return PolicyState{}, errNotImplemented
}

// VerifyPin checks one presented pin against the policy of a host.
func (c *CertPinCache) VerifyPin(host, pin string) (PinVerdict, error) {
	return PinVerdict{}, errNotImplemented
}

// Pins lists the stored pins of one host.
func (c *CertPinCache) Pins(host string) ([]PinInfo, bool) {
	return nil, false
}

// PolicyGeneration returns the policy generation of one host.
func (c *CertPinCache) PolicyGeneration(host string) (uint64, bool) {
	return 0, false
}

// Stats reports the counters of the cache.
func (c *CertPinCache) Stats() PinCacheStats {
	return PinCacheStats{}
}

// Snapshot exports the cache as opaque bytes.
func (c *CertPinCache) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the cache with one exported earlier.
func (c *CertPinCache) Restore(data []byte) error {
	return errNotImplemented
}
