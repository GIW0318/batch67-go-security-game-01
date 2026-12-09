package task

import (
	"encoding/json"
	"errors"
	"sync"
	"time"
)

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

// snapshotVersion is the only MirrorSnapshot version Restore accepts.
const snapshotVersion = 1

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
	active     map[string]int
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
		active:     make(map[string]int),
		leases:     make(map[string]Lease),
	}
}

// Config returns the bounds the mirror was built with.
func (m *ArtifactLeaseMirror) Config() LeaseConfig {
	return m.cfg
}

// Configure replaces the bounds without touching active leases.
func (m *ArtifactLeaseMirror) Configure(cfg LeaseConfig) error {
	if cfg.DefaultRepoQuota < 0 || cfg.MaxLeases <= 0 ||
		cfg.DefaultTTL <= 0 || cfg.MaxTTL <= 0 || cfg.DefaultTTL > cfg.MaxTTL {
		return ErrInvalidConfig
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cfg = cfg
	return nil
}

// SetQuota overrides the byte quota of one repository.
func (m *ArtifactLeaseMirror) SetQuota(repo string, limit int64) error {
	if repo == "" || limit < 0 {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.limits[repo] = limit
	return nil
}

// SetClock sets the clock used for expiry decisions.
func (m *ArtifactLeaseMirror) SetClock(now time.Time) error {
	if now.IsZero() {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = now
	return nil
}

// Now reports the clock used for expiry decisions.
func (m *ArtifactLeaseMirror) Now() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.now
}

// Acquire reserves bytes for one holder and returns its lease handle.
func (m *ArtifactLeaseMirror) Acquire(req LeaseRequest) (Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if req.ID == "" || req.Repo == "" || req.Holder == "" || req.Bytes <= 0 {
		m.stats.Rejected++
		return Lease{}, ErrInvalidArgument
	}
	ttl := req.TTL
	if ttl == 0 {
		ttl = m.cfg.DefaultTTL
	}
	if ttl < 0 || ttl > m.cfg.MaxTTL {
		m.stats.Rejected++
		return Lease{}, ErrInvalidArgument
	}
	if _, ok := m.leases[req.ID]; ok {
		m.stats.Rejected++
		return Lease{}, ErrMirrorLeaseActive
	}
	if len(m.leases) >= m.cfg.MaxLeases {
		m.stats.Rejected++
		return Lease{}, ErrMirrorLeaseTableFull
	}
	if m.used[req.Repo]+req.Bytes > m.limitLocked(req.Repo) {
		m.stats.Rejected++
		return Lease{}, ErrRepoQuotaFull
	}
	lease := Lease{
		ID:         req.ID,
		Repo:       req.Repo,
		Holder:     req.Holder,
		Bytes:      req.Bytes,
		Generation: m.generation,
		Expires:    m.now.Add(ttl),
	}
	m.leases[lease.ID] = lease
	m.used[lease.Repo] += lease.Bytes
	m.active[lease.Repo]++
	m.stats.Acquired++
	m.stats.Active++
	m.stats.BytesHeld += lease.Bytes
	return lease, nil
}

// Renew extends one active lease and returns the refreshed handle.
func (m *ArtifactLeaseMirror) Renew(handle Lease, extend time.Duration) (Lease, error) {
	if extend <= 0 {
		return Lease{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if handle.Generation != m.generation {
		return Lease{}, ErrMirrorHandleStale
	}
	lease, ok := m.leases[handle.ID]
	if !ok {
		return Lease{}, ErrMirrorLeaseAbsent
	}
	if !lease.Expires.After(m.now) {
		return Lease{}, ErrMirrorLeaseDue
	}
	expires := lease.Expires.Add(extend)
	if expires.Sub(m.now) > m.cfg.MaxTTL {
		return Lease{}, ErrInvalidArgument
	}
	lease.Expires = expires
	m.leases[lease.ID] = lease
	m.stats.Renewed++
	return lease, nil
}

// Release drops one active lease and returns its bytes to the repository.
func (m *ArtifactLeaseMirror) Release(handle Lease) error {
	return m.settle(handle, true)
}

// Commit consumes one active lease and returns its bytes to the repository.
func (m *ArtifactLeaseMirror) Commit(handle Lease) error {
	return m.settle(handle, false)
}

// settle removes one active lease exactly once and refunds its bytes.
func (m *ArtifactLeaseMirror) settle(handle Lease, release bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if handle.Generation != m.generation {
		return ErrMirrorHandleStale
	}
	lease, ok := m.leases[handle.ID]
	if !ok {
		return ErrMirrorLeaseAbsent
	}
	if !lease.Expires.After(m.now) {
		return ErrMirrorLeaseDue
	}
	m.refundLocked(lease)
	if release {
		m.stats.Released++
	} else {
		m.stats.Committed++
	}
	return nil
}

// Expire sweeps every lease whose deadline has passed and reports how many
// reservations were reclaimed.
func (m *ArtifactLeaseMirror) Expire() (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.expireDueLocked(), nil
}

// Quota reports the quota view of one repository.
func (m *ArtifactLeaseMirror) Quota(repo string) QuotaInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	limit := m.limitLocked(repo)
	used := m.used[repo]
	return QuotaInfo{
		Repo:         repo,
		Limit:        limit,
		Used:         used,
		Available:    limit - used,
		ActiveLeases: m.active[repo],
	}
}

// Lookup returns the active lease with the given identifier.
func (m *ArtifactLeaseMirror) Lookup(id string) (Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lease, ok := m.leases[id]
	return lease, ok
}

// Stats reports the counters of the mirror.
func (m *ArtifactLeaseMirror) Stats() LeaseStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stats
}

// Generation reports the current handle generation.
func (m *ArtifactLeaseMirror) Generation() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.generation
}

// Snapshot serializes limits, usage, active leases and counters.
func (m *ArtifactLeaseMirror) Snapshot() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireDueLocked()
	limits := make(map[string]int64, len(m.limits))
	for repo, limit := range m.limits {
		limits[repo] = limit
	}
	for repo := range m.active {
		if _, ok := limits[repo]; !ok {
			limits[repo] = m.cfg.DefaultRepoQuota
		}
	}
	used := make(map[string]int64, len(limits))
	for repo := range limits {
		used[repo] = m.used[repo]
	}
	leases := make([]LeaseSnapshotEntry, 0, len(m.leases))
	for _, lease := range m.leases {
		leases = append(leases, LeaseSnapshotEntry{
			ID:          lease.ID,
			Repo:        lease.Repo,
			Holder:      lease.Holder,
			Bytes:       lease.Bytes,
			Generation:  lease.Generation,
			ExpiresNano: lease.Expires.UnixNano(),
		})
	}
	snapshot := MirrorSnapshot{
		Version:    snapshotVersion,
		Generation: m.generation,
		NowNano:    m.now.UnixNano(),
		Limits:     limits,
		Used:       used,
		Leases:     leases,
		Stats:      m.stats,
	}
	return json.Marshal(snapshot)
}

// Restore replaces the whole mirror state with one snapshot atomically.
func (m *ArtifactLeaseMirror) Restore(data []byte) error {
	var snapshot MirrorSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	limits := snapshot.Limits
	if limits == nil {
		limits = map[string]int64{}
	}
	used := snapshot.Used
	if used == nil {
		used = map[string]int64{}
	}
	for repo, limit := range limits {
		if repo == "" || limit < 0 {
			return ErrBadSnapshot
		}
	}
	for repo, bytes := range used {
		limit, ok := limits[repo]
		if !ok || bytes < 0 || bytes > limit {
			return ErrBadSnapshot
		}
	}
	sums := make(map[string]int64)
	seen := make(map[string]struct{}, len(snapshot.Leases))
	for _, entry := range snapshot.Leases {
		if entry.ID == "" || entry.Repo == "" || entry.Holder == "" || entry.Bytes <= 0 {
			return ErrBadSnapshot
		}
		if _, dup := seen[entry.ID]; dup {
			return ErrBadSnapshot
		}
		seen[entry.ID] = struct{}{}
		if _, ok := limits[entry.Repo]; !ok {
			return ErrBadSnapshot
		}
		if entry.Generation > snapshot.Generation {
			return ErrBadSnapshot
		}
		if entry.ExpiresNano <= snapshot.NowNano {
			return ErrBadSnapshot
		}
		sums[entry.Repo] += entry.Bytes
	}
	for repo, sum := range sums {
		if used[repo] != sum {
			return ErrBadSnapshot
		}
	}
	for repo, bytes := range used {
		if sums[repo] != bytes {
			return ErrBadSnapshot
		}
	}
	generation := m.generation
	if snapshot.Generation > generation {
		generation = snapshot.Generation
	}
	generation++
	leases := make(map[string]Lease, len(snapshot.Leases))
	active := make(map[string]int)
	var held int64
	for _, entry := range snapshot.Leases {
		leases[entry.ID] = Lease{
			ID:         entry.ID,
			Repo:       entry.Repo,
			Holder:     entry.Holder,
			Bytes:      entry.Bytes,
			Generation: generation,
			Expires:    time.Unix(0, entry.ExpiresNano),
		}
		active[entry.Repo]++
		held += entry.Bytes
	}
	newLimits := make(map[string]int64, len(limits))
	for repo, limit := range limits {
		newLimits[repo] = limit
	}
	newUsed := make(map[string]int64, len(used))
	for repo, bytes := range used {
		if bytes > 0 {
			newUsed[repo] = bytes
		}
	}
	stats := snapshot.Stats
	stats.Active = len(leases)
	stats.BytesHeld = held
	m.now = time.Unix(0, snapshot.NowNano)
	m.generation = generation
	m.limits = newLimits
	m.used = newUsed
	m.active = active
	m.leases = leases
	m.stats = stats
	return nil
}

// limitLocked reports the quota of one repository, defaulting when unset.
func (m *ArtifactLeaseMirror) limitLocked(repo string) int64 {
	if limit, ok := m.limits[repo]; ok {
		return limit
	}
	return m.cfg.DefaultRepoQuota
}

// refundLocked deletes one lease and returns its bytes to its repository.
func (m *ArtifactLeaseMirror) refundLocked(lease Lease) {
	delete(m.leases, lease.ID)
	if remaining := m.used[lease.Repo] - lease.Bytes; remaining > 0 {
		m.used[lease.Repo] = remaining
	} else {
		delete(m.used, lease.Repo)
	}
	if remaining := m.active[lease.Repo] - 1; remaining > 0 {
		m.active[lease.Repo] = remaining
	} else {
		delete(m.active, lease.Repo)
	}
	m.stats.Active--
	m.stats.BytesHeld -= lease.Bytes
}

// expireDueLocked reclaims every lease whose deadline has been reached.
func (m *ArtifactLeaseMirror) expireDueLocked() int {
	count := 0
	for _, lease := range m.leases {
		if !lease.Expires.After(m.now) {
			m.refundLocked(lease)
			count++
		}
	}
	m.stats.Expired += count
	return count
}
