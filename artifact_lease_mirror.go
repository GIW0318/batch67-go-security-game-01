package task

import (
	"errors"
	"sync"
	"time"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the artifact lease mirror.
var (
	ErrInvalidArgument      = errors.New("invalid argument")
	ErrInvalidConfig        = errors.New("invalid config")
	ErrBadSnapshot          = errors.New("malformed snapshot")
	ErrMirrorLeaseActive    = errors.New("lease already active")
	ErrMirrorLeaseTableFull = errors.New("lease table limit reached")
	ErrRepoQuotaFull        = errors.New("repo quota exceeded")
	ErrMirrorLeaseAbsent    = errors.New("lease not found")
	ErrMirrorLeaseDue       = errors.New("lease expired")
	ErrMirrorHandleStale    = errors.New("stale lease generation")
)

// LeaseConfig bounds one mirror.
type LeaseConfig struct {
	DefaultRepoQuota int64
	MaxLeases        int
	DefaultTTL       time.Duration
	MaxTTL           time.Duration
}

// LeaseRequest asks for one byte reservation in a repository.
type LeaseRequest struct {
	ID     string
	Repo   string
	Holder string
	Bytes  int64
	TTL    time.Duration
}

// Lease is the handle returned to the caller that owns a reservation.
type Lease struct {
	ID         string
	Repo       string
	Holder     string
	Bytes      int64
	Generation uint64
	Expires    time.Time
}

// QuotaInfo reports the quota view of one repository.
type QuotaInfo struct {
	Repo         string
	Limit        int64
	Used         int64
	Available    int64
	ActiveLeases int
}

// LeaseStats counts the activity of one mirror.
type LeaseStats struct {
	Acquired  int   `json:"acquired"`
	Renewed   int   `json:"renewed"`
	Released  int   `json:"released"`
	Committed int   `json:"committed"`
	Expired   int   `json:"expired"`
	Rejected  int   `json:"rejected"`
	Active    int   `json:"active"`
	BytesHeld int64 `json:"bytes_held"`
}

// LeaseSnapshotEntry is the serialized form of one active lease.
type LeaseSnapshotEntry struct {
	ID          string `json:"id"`
	Repo        string `json:"repo"`
	Holder      string `json:"holder"`
	Bytes       int64  `json:"bytes"`
	Generation  uint64 `json:"generation"`
	ExpiresNano int64  `json:"expires_nano"`
}

// MirrorSnapshot is the serialized form written by Snapshot and accepted by
// Restore.
type MirrorSnapshot struct {
	Version    int                  `json:"version"`
	Generation uint64               `json:"generation"`
	NowNano    int64                `json:"now_nano"`
	Limits     map[string]int64     `json:"limits"`
	Used       map[string]int64     `json:"used"`
	Leases     []LeaseSnapshotEntry `json:"leases"`
	Stats      LeaseStats           `json:"stats"`
}

// ArtifactLeaseMirror arbitrates artifact byte reservations per repository.
type ArtifactLeaseMirror struct {
	cfg        LeaseConfig
	mu         sync.Mutex
	now        time.Time
	generation uint64
	limits     map[string]int64
	used       map[string]int64
	leases     map[string]Lease
	stats      LeaseStats
}

// NewArtifactLeaseMirror builds a usable, empty mirror with the given bounds.
func NewArtifactLeaseMirror(cfg LeaseConfig) *ArtifactLeaseMirror {
	return &ArtifactLeaseMirror{
		cfg:        cfg,
		now:        time.Unix(0, 0),
		generation: 1,
		limits:     make(map[string]int64),
		used:       make(map[string]int64),
		leases:     make(map[string]Lease),
	}
}

// Config returns the bounds the mirror was built with.
func (m *ArtifactLeaseMirror) Config() LeaseConfig {
	return m.cfg
}

// Configure replaces the bounds without touching active leases.
func (m *ArtifactLeaseMirror) Configure(cfg LeaseConfig) error {
	return errNotImplemented
}

// SetQuota overrides the byte quota of one repository.
func (m *ArtifactLeaseMirror) SetQuota(repo string, limit int64) error {
	return errNotImplemented
}

// SetClock sets the clock used for expiry decisions.
func (m *ArtifactLeaseMirror) SetClock(now time.Time) error {
	return errNotImplemented
}

// Now reports the clock used for expiry decisions.
func (m *ArtifactLeaseMirror) Now() time.Time {
	return m.now
}

// Acquire reserves bytes for one holder and returns its lease handle.
func (m *ArtifactLeaseMirror) Acquire(req LeaseRequest) (Lease, error) {
	return Lease{}, errNotImplemented
}

// Renew extends one active lease and returns the refreshed handle.
func (m *ArtifactLeaseMirror) Renew(handle Lease, extend time.Duration) (Lease, error) {
	return Lease{}, errNotImplemented
}

// Release drops one active lease and returns its bytes to the repository.
func (m *ArtifactLeaseMirror) Release(handle Lease) error {
	return errNotImplemented
}

// Commit consumes one active lease and returns its bytes to the repository.
func (m *ArtifactLeaseMirror) Commit(handle Lease) error {
	return errNotImplemented
}

// Expire sweeps every lease whose deadline has passed and reports how many
// reservations were reclaimed.
func (m *ArtifactLeaseMirror) Expire() (int, error) {
	return 0, errNotImplemented
}

// Quota reports the quota view of one repository.
func (m *ArtifactLeaseMirror) Quota(repo string) QuotaInfo {
	return QuotaInfo{}
}

// Lookup returns the active lease with the given identifier.
func (m *ArtifactLeaseMirror) Lookup(id string) (Lease, bool) {
	return Lease{}, false
}

// Stats reports the counters of the mirror.
func (m *ArtifactLeaseMirror) Stats() LeaseStats {
	return LeaseStats{}
}

// Generation reports the current handle generation.
func (m *ArtifactLeaseMirror) Generation() uint64 {
	return 0
}

// Snapshot serializes limits, usage, active leases and counters.
func (m *ArtifactLeaseMirror) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole mirror state with one snapshot atomically.
func (m *ArtifactLeaseMirror) Restore(data []byte) error {
	return errNotImplemented
}
