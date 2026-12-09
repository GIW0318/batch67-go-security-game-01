package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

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

type pinEntry struct {
	fingerprint string
	state       string
	generation  uint64
}

type hostPolicy struct {
	generation uint64
	entries    map[string]*pinEntry
	order      []string
}

// CertPinCache stores certificate pin material per host.
type CertPinCache struct {
	mu    sync.Mutex
	cfg   PinCacheConfig
	stats PinCacheStats
	hosts map[string]*hostPolicy
}

const (
	snapshotMagic   = "CPC1"
	snapshotVersion = 1
	snapshotHeader  = 16
	snapshotDigest  = 32
)

type snapshotPin struct {
	Fingerprint string `json:"fingerprint"`
	State       string `json:"state"`
	Generation  uint64 `json:"generation"`
}

type snapshotHost struct {
	Host       string        `json:"host"`
	Generation uint64        `json:"generation"`
	Order      []string      `json:"order"`
	Entries    []snapshotPin `json:"entries"`
}

type snapshotData struct {
	Version int            `json:"version"`
	Config  PinCacheConfig `json:"config"`
	Hosts   []snapshotHost `json:"hosts"`
	Stats   PinCacheStats  `json:"stats"`
}

func validConfig(cfg PinCacheConfig) bool {
	return cfg.MaxPins > 0 && cfg.MaxPinsPerHost > 0 && cfg.MaxPinBytes > 0 && cfg.MaxHosts > 0
}

func fingerprintMaterial(material string) string {
	digest := sha256.Sum256([]byte(material))
	return hex.EncodeToString(digest[:])
}

// NewCertPinCache builds an empty cache with the given bounds.
func NewCertPinCache(cfg PinCacheConfig) *CertPinCache {
	return &CertPinCache{cfg: cfg, hosts: make(map[string]*hostPolicy)}
}

// Config returns the bounds the cache was built with.
func (c *CertPinCache) Config() PinCacheConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds used by later operations.
func (c *CertPinCache) Configure(cfg PinCacheConfig) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	return nil
}

// AddPin stores one active pin for a host.
func (c *CertPinCache) AddPin(host, pin string) (PinInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !validConfig(c.cfg) {
		c.stats.Rejections++
		return PinInfo{}, ErrInvalidArgument
	}
	if host == "" || pin == "" || len(pin) > c.cfg.MaxPinBytes {
		c.stats.Rejections++
		return PinInfo{}, ErrInvalidArgument
	}
	if c.hosts == nil {
		c.hosts = make(map[string]*hostPolicy)
	}

	fingerprint := fingerprintMaterial(pin)
	policy := c.hosts[host]
	if policy != nil {
		if _, exists := policy.entries[fingerprint]; exists {
			c.stats.Rejections++
			return PinInfo{}, ErrPinExists
		}
	} else if len(c.hosts) >= c.cfg.MaxHosts {
		c.stats.Rejections++
		return PinInfo{}, ErrPinBudget
	}

	if policy != nil && len(policy.entries) >= c.cfg.MaxPinsPerHost {
		c.stats.Rejections++
		return PinInfo{}, ErrPinBudget
	}
	if c.totalPins() >= c.cfg.MaxPins {
		c.stats.Rejections++
		return PinInfo{}, ErrPinBudget
	}

	if policy == nil {
		policy = &hostPolicy{
			generation: 1,
			entries:    make(map[string]*pinEntry),
		}
		c.hosts[host] = policy
	}
	entry := &pinEntry{
		fingerprint: fingerprint,
		state:       PinActive,
		generation:  policy.generation,
	}
	policy.entries[fingerprint] = entry
	policy.order = append(policy.order, fingerprint)
	c.stats.Added++
	return PinInfo{Fingerprint: fingerprint, State: PinActive, Generation: policy.generation}, nil
}

// RetirePin stops accepting one pin for a host.
func (c *CertPinCache) RetirePin(host, pin string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !validConfig(c.cfg) {
		c.stats.Rejections++
		return ErrInvalidArgument
	}
	if host == "" || pin == "" || len(pin) > c.cfg.MaxPinBytes {
		c.stats.Rejections++
		return ErrInvalidArgument
	}

	policy := c.hosts[host]
	if policy == nil {
		return nil
	}
	entry := policy.entries[fingerprintMaterial(pin)]
	if entry == nil || entry.state != PinActive {
		return nil
	}
	entry.state = PinRetired
	entry.generation = policy.generation
	c.stats.Retired++
	return nil
}

// RotatePin retires the active set of a host and promotes one new pin.
func (c *CertPinCache) RotatePin(host, pin string) (PolicyState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !validConfig(c.cfg) {
		c.stats.Rejections++
		return PolicyState{}, ErrInvalidArgument
	}
	if host == "" || pin == "" || len(pin) > c.cfg.MaxPinBytes {
		c.stats.Rejections++
		return PolicyState{}, ErrInvalidArgument
	}
	if c.hosts == nil {
		c.hosts = make(map[string]*hostPolicy)
	}

	fingerprint := fingerprintMaterial(pin)
	policy := c.hosts[host]
	if policy == nil {
		if len(c.hosts) >= c.cfg.MaxHosts {
			c.stats.Rejections++
			return PolicyState{}, ErrPinBudget
		}
		if c.totalPins() >= c.cfg.MaxPins {
			c.stats.Rejections++
			return PolicyState{}, ErrPinBudget
		}
		policy = &hostPolicy{
			generation: 1,
			entries:    make(map[string]*pinEntry),
		}
		c.hosts[host] = policy
		entry := &pinEntry{
			fingerprint: fingerprint,
			state:       PinActive,
			generation:  1,
		}
		policy.entries[fingerprint] = entry
		policy.order = append(policy.order, fingerprint)
		c.stats.Added++
		c.stats.Rotations++
		return PolicyState{Host: host, Generation: 1, Active: 1}, nil
	}

	_, exists := policy.entries[fingerprint]
	if !exists && len(policy.entries) >= c.cfg.MaxPinsPerHost {
		c.stats.Rejections++
		return PolicyState{}, ErrPinBudget
	}
	if !exists && c.totalPins() >= c.cfg.MaxPins {
		c.stats.Rejections++
		return PolicyState{}, ErrPinBudget
	}

	nextGeneration := policy.generation + 1
	for _, entry := range policy.entries {
		if entry.state == PinActive {
			entry.state = PinRetired
			entry.generation = nextGeneration
			c.stats.Retired++
		}
	}
	if entry := policy.entries[fingerprint]; entry != nil {
		entry.state = PinActive
		entry.generation = nextGeneration
	} else {
		entry := &pinEntry{
			fingerprint: fingerprint,
			state:       PinActive,
			generation:  nextGeneration,
		}
		policy.entries[fingerprint] = entry
		policy.order = append(policy.order, fingerprint)
		c.stats.Added++
	}
	policy.generation = nextGeneration
	c.stats.Rotations++

	active, retired := policyCounts(policy)
	return PolicyState{
		Host:       host,
		Generation: nextGeneration,
		Active:     active,
		Retired:    retired,
	}, nil
}

// SwitchPolicy replaces the active pin set of a host.
func (c *CertPinCache) SwitchPolicy(host string, pins []string) (PolicyState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !validConfig(c.cfg) {
		c.stats.Rejections++
		return PolicyState{}, ErrInvalidArgument
	}
	if host == "" || len(pins) == 0 {
		c.stats.Rejections++
		return PolicyState{}, ErrInvalidArgument
	}
	if c.hosts == nil {
		c.hosts = make(map[string]*hostPolicy)
	}

	seen := make(map[string]bool, len(pins))
	for _, pin := range pins {
		if pin == "" || len(pin) > c.cfg.MaxPinBytes {
			c.stats.Rejections++
			return PolicyState{}, ErrInvalidArgument
		}
		fingerprint := fingerprintMaterial(pin)
		if seen[fingerprint] {
			c.stats.Rejections++
			return PolicyState{}, ErrPinExists
		}
		seen[fingerprint] = true
	}

	policy := c.hosts[host]
	newEntries := 0
	for fingerprint := range seen {
		if policy == nil || policy.entries[fingerprint] == nil {
			newEntries++
		}
	}

	if policy == nil && len(c.hosts) >= c.cfg.MaxHosts {
		c.stats.Rejections++
		return PolicyState{}, ErrPinBudget
	}
	if c.totalPins()+newEntries > c.cfg.MaxPins {
		c.stats.Rejections++
		return PolicyState{}, ErrPinBudget
	}
	existingEntries := 0
	if policy != nil {
		existingEntries = len(policy.entries)
	}
	if existingEntries+newEntries > c.cfg.MaxPinsPerHost {
		c.stats.Rejections++
		return PolicyState{}, ErrPinBudget
	}

	if policy == nil {
		policy = &hostPolicy{
			generation: 1,
			entries:    make(map[string]*pinEntry),
		}
		c.hosts[host] = policy
	} else {
		policy.generation++
	}
	generation := policy.generation

	for fingerprint, entry := range policy.entries {
		if seen[fingerprint] {
			continue
		}
		if entry.state == PinActive {
			entry.state = PinRetired
			entry.generation = generation
			c.stats.Retired++
		}
	}
	for _, pin := range pins {
		fingerprint := fingerprintMaterial(pin)
		if entry := policy.entries[fingerprint]; entry != nil {
			entry.state = PinActive
			entry.generation = generation
			continue
		}
		entry := &pinEntry{
			fingerprint: fingerprint,
			state:       PinActive,
			generation:  generation,
		}
		policy.entries[fingerprint] = entry
		policy.order = append(policy.order, fingerprint)
		c.stats.Added++
	}

	active, retired := policyCounts(policy)
	return PolicyState{
		Host:       host,
		Generation: generation,
		Active:     active,
		Retired:    retired,
	}, nil
}

// VerifyPin checks one presented pin against the policy of a host.
func (c *CertPinCache) VerifyPin(host, pin string) (PinVerdict, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.stats.Verifications++
	if !validConfig(c.cfg) || host == "" || pin == "" || len(pin) > c.cfg.MaxPinBytes {
		c.stats.Rejections++
		return PinVerdict{}, ErrInvalidArgument
	}

	fingerprint := fingerprintMaterial(pin)
	policy := c.hosts[host]
	if policy == nil {
		c.stats.Rejections++
		return PinVerdict{
			Accepted:    false,
			Reason:      PinUnknown,
			Fingerprint: fingerprint,
		}, nil
	}

	entry := policy.entries[fingerprint]
	comparisons := 1
	c.stats.Comparisons += uint64(comparisons)
	if entry == nil {
		c.stats.Rejections++
		return PinVerdict{
			Accepted:         false,
			Reason:           PinUnknown,
			Fingerprint:      fingerprint,
			PolicyGeneration: policy.generation,
			Comparisons:      comparisons,
		}, nil
	}
	if entry.state != PinActive {
		c.stats.Rejections++
		return PinVerdict{
			Accepted:         false,
			Reason:           PinRetired,
			Fingerprint:      entry.fingerprint,
			PolicyGeneration: policy.generation,
			Comparisons:      comparisons,
		}, nil
	}
	return PinVerdict{
		Accepted:         true,
		Reason:           PinActive,
		Fingerprint:      entry.fingerprint,
		PolicyGeneration: policy.generation,
		Comparisons:      comparisons,
	}, nil
}

// Pins lists the stored pins of one host.
func (c *CertPinCache) Pins(host string) ([]PinInfo, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	policy := c.hosts[host]
	if policy == nil {
		return nil, false
	}
	pins := make([]PinInfo, 0, len(policy.order))
	for _, fingerprint := range policy.order {
		entry := policy.entries[fingerprint]
		if entry == nil {
			continue
		}
		pins = append(pins, PinInfo{
			Fingerprint: entry.fingerprint,
			State:       entry.state,
			Generation:  entry.generation,
		})
	}
	return pins, true
}

// PolicyGeneration returns the policy generation of one host.
func (c *CertPinCache) PolicyGeneration(host string) (uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	policy := c.hosts[host]
	if policy == nil {
		return 0, false
	}
	return policy.generation, true
}

// Stats reports the counters of the cache.
func (c *CertPinCache) Stats() PinCacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.statsSnapshot()
}

// Snapshot exports the cache as opaque bytes.
func (c *CertPinCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	data := snapshotData{
		Version: snapshotVersion,
		Config:  c.cfg,
		Stats:   c.statsSnapshot(),
	}
	hostNames := make([]string, 0, len(c.hosts))
	for host := range c.hosts {
		hostNames = append(hostNames, host)
	}
	sort.Strings(hostNames)
	for _, host := range hostNames {
		policy := c.hosts[host]
		entry := snapshotHost{
			Host:       host,
			Generation: policy.generation,
			Order:      append([]string(nil), policy.order...),
			Entries:    make([]snapshotPin, 0, len(policy.order)),
		}
		for _, fingerprint := range policy.order {
			stored := policy.entries[fingerprint]
			if stored == nil {
				continue
			}
			entry.Entries = append(entry.Entries, snapshotPin{
				Fingerprint: stored.fingerprint,
				State:       stored.state,
				Generation:  stored.generation,
			})
		}
		data.Hosts = append(data.Hosts, entry)
	}

	payload, err := json.Marshal(&data)
	if err != nil {
		return nil, err
	}
	out := make([]byte, snapshotHeader+len(payload)+snapshotDigest)
	copy(out[0:4], []byte(snapshotMagic))
	binary.BigEndian.PutUint32(out[4:8], snapshotVersion)
	binary.BigEndian.PutUint64(out[8:16], uint64(len(payload)))
	copy(out[snapshotHeader:snapshotHeader+len(payload)], payload)
	digest := sha256.Sum256(payload)
	copy(out[snapshotHeader+len(payload):], digest[:])
	return out, nil
}

// Restore replaces the cache with one exported earlier.
func (c *CertPinCache) Restore(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(data) < snapshotHeader+snapshotDigest {
		return ErrBadSnapshot
	}
	if string(data[0:4]) != snapshotMagic {
		return ErrBadSnapshot
	}
	if binary.BigEndian.Uint32(data[4:8]) != snapshotVersion {
		return ErrBadSnapshot
	}
	payloadLen := binary.BigEndian.Uint64(data[8:16])
	available := uint64(len(data) - snapshotHeader - snapshotDigest)
	if payloadLen != available {
		return ErrBadSnapshot
	}
	payload := data[snapshotHeader : snapshotHeader+int(payloadLen)]
	digest := sha256.Sum256(payload)
	if !bytes.Equal(digest[:], data[snapshotHeader+len(payload):]) {
		return ErrBadSnapshot
	}

	var decoded snapshotData
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return ErrBadSnapshot
	}
	if !validSnapshot(&decoded) {
		return ErrBadSnapshot
	}

	hosts := make(map[string]*hostPolicy, len(decoded.Hosts))
	for _, storedHost := range decoded.Hosts {
		policy := &hostPolicy{
			generation: storedHost.Generation,
			entries:    make(map[string]*pinEntry, len(storedHost.Entries)),
			order:      append([]string(nil), storedHost.Order...),
		}
		for _, storedPin := range storedHost.Entries {
			policy.entries[storedPin.Fingerprint] = &pinEntry{
				fingerprint: storedPin.Fingerprint,
				state:       storedPin.State,
				generation:  storedPin.Generation,
			}
		}
		hosts[storedHost.Host] = policy
	}

	c.cfg = decoded.Config
	c.hosts = hosts
	c.stats = PinCacheStats{
		Added:         decoded.Stats.Added,
		Retired:       decoded.Stats.Retired,
		Rotations:     decoded.Stats.Rotations,
		Verifications: decoded.Stats.Verifications,
		Rejections:    decoded.Stats.Rejections,
		Comparisons:   decoded.Stats.Comparisons,
		Restores:      decoded.Stats.Restores + 1,
	}
	return nil
}

func (c *CertPinCache) totalPins() int {
	total := 0
	for _, policy := range c.hosts {
		total += len(policy.entries)
	}
	return total
}

func (c *CertPinCache) statsSnapshot() PinCacheStats {
	stats := c.stats
	stats.Hosts = len(c.hosts)
	stats.Pins = 0
	stats.ActivePins = 0
	for _, policy := range c.hosts {
		stats.Pins += len(policy.entries)
		for _, entry := range policy.entries {
			if entry.state == PinActive {
				stats.ActivePins++
			}
		}
	}
	return stats
}

func policyCounts(policy *hostPolicy) (int, int) {
	active := 0
	for _, entry := range policy.entries {
		if entry.state == PinActive {
			active++
		}
	}
	return active, len(policy.entries) - active
}

func validSnapshot(data *snapshotData) bool {
	if data.Version != snapshotVersion || !validConfig(data.Config) {
		return false
	}
	seenHosts := make(map[string]bool, len(data.Hosts))
	for _, storedHost := range data.Hosts {
		if storedHost.Host == "" || seenHosts[storedHost.Host] {
			return false
		}
		seenHosts[storedHost.Host] = true
		if storedHost.Generation == 0 {
			return false
		}
		if len(storedHost.Order) == 0 || len(storedHost.Order) != len(storedHost.Entries) {
			return false
		}

		entries := make(map[string]snapshotPin, len(storedHost.Entries))
		for _, storedPin := range storedHost.Entries {
			if storedPin.Fingerprint == "" ||
				(storedPin.State != PinActive && storedPin.State != PinRetired) ||
				storedPin.Generation == 0 {
				return false
			}
			if _, exists := entries[storedPin.Fingerprint]; exists {
				return false
			}
			entries[storedPin.Fingerprint] = storedPin
		}
		seenOrder := make(map[string]bool, len(storedHost.Order))
		for _, fingerprint := range storedHost.Order {
			if seenOrder[fingerprint] {
				return false
			}
			seenOrder[fingerprint] = true
			if _, exists := entries[fingerprint]; !exists {
				return false
			}
		}
	}
	return true
}
