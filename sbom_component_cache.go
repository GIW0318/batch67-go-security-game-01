package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the component cache.
var (
	ErrInvalidArgument       = errors.New("invalid argument")
	ErrComponentExists       = errors.New("component already registered")
	ErrComponentNotFound     = errors.New("component not found")
	ErrComponentCapacity     = errors.New("component capacity reached")
	ErrVersionExists         = errors.New("component version already registered")
	ErrVersionCapacity       = errors.New("version capacity reached")
	ErrAdvisoryExists        = errors.New("advisory already recorded")
	ErrAdvisoryUnknown       = errors.New("advisory not recorded")
	ErrVulnerabilityCapacity = errors.New("vulnerability capacity reached")
	ErrBadSnapshot           = errors.New("malformed snapshot")
)

// Component states kept by the cache.
const (
	ComponentActive  = "active"
	ComponentRemoved = "removed"
)

// Config bounds one component cache.
type Config struct {
	// MaxComponents caps the number of live components. A deregistered
	// component releases its slot immediately while its tombstone stays on the
	// books.
	MaxComponents int
	// MaxVersionsPerName caps how many live versions one component name may
	// carry.
	MaxVersionsPerName int
	// MaxVulnerabilitiesPerComponent caps how many advisories one component may
	// record.
	MaxVulnerabilitiesPerComponent int
	// RetentionGenerations is how many generations a deregistered component
	// stays authoritative before it may be reclaimed.
	RetentionGenerations uint64
}

// ComponentSpec is the caller supplied identity of one component.
type ComponentSpec struct {
	ComponentID string
	Name        string
	Version     string
	License     string
}

// ComponentRecord is the externally visible state of one component. It
// carries identifiers, the lifecycle state, the version and counters only; the
// recorded advisory identifiers are not exposed.
type ComponentRecord struct {
	ComponentID     string
	Name            string
	Version         string
	License         string
	State           string
	Vulnerabilities int
	Revision        uint64
	Generation      uint64
}

// VersionRecord is one entry of the version index for a component name.
type VersionRecord struct {
	ComponentID string
	Name        string
	Version     string
	State       string
	Generation  uint64
}

// CompactReport reports the outcome of one compaction pass.
type CompactReport struct {
	ReclaimedComponents int
	RemainingComponents int
	RemainingNames      int
	Generation          uint64
}

// Stats counts the activity of one component cache.
type Stats struct {
	Components          int
	Names               int
	Registrations       int
	Updates             int
	Removals            int
	Marked              int
	Resolved            int
	Compactions         int
	ReclaimedComponents int
	Generation          uint64
	Revision            uint64
}

// SBOMComponentCache keeps the component table and the per-name version index
// coupled through one revision, one generation and one retention watermark; a
// registration updates both sides in the same critical section.
type SBOMComponentCache struct {
	cfg            Config
	mu             sync.RWMutex
	generation     uint64
	revision       uint64
	components     map[string]*componentEntry
	versionIndex   map[string][]string
	stats          Stats
	lastCompaction CompactReport
}

// componentEntry is the private record of one component. Deregistered
// components stay as tombstones until the retention window is exhausted and
// their advisory identifiers never leave the implementation except through an
// opaque snapshot.
type componentEntry struct {
	ComponentID string
	Name        string
	Version     string
	License     string
	State       string
	Revision    uint64
	Generation  uint64
	Advisories  []string
	Removed     bool
	RemovedAt   uint64
}

// componentCacheSnapshot is the serialized form written by Snapshot.
type componentCacheSnapshot struct {
	Config         Config
	Generation     uint64
	Revision       uint64
	Components     []componentEntry
	Stats          Stats
	LastCompaction CompactReport
}

// NewSBOMComponentCache builds an empty component cache with the given bounds.
func NewSBOMComponentCache(cfg Config) *SBOMComponentCache {
	return &SBOMComponentCache{
		cfg:          cfg,
		generation:   1,
		components:   make(map[string]*componentEntry),
		versionIndex: make(map[string][]string),
		stats:        Stats{Generation: 1},
	}
}

// Config returns the bounds the cache was built with.
func (c *SBOMComponentCache) Config() Config {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg
}

// Configure replaces the bounds of the cache. A degenerate configuration is
// rejected without changing the cache or its existing records. A new bound
// below the current usage never evicts a record.
func (c *SBOMComponentCache) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	c.cfg = cfg
	c.mu.Unlock()
	return nil
}

// RegisterComponent installs one active component at the current generation
// and inserts it into the version index. Empty fields, a version that is not
// three canonical numeric segments, a duplicate identifier, a duplicate
// name-and-version pair, a full version budget and a full component table are
// rejected; a rejected registration changes nothing.
func (c *SBOMComponentCache) RegisterComponent(spec ComponentSpec) (ComponentRecord, error) {
	if spec.ComponentID == "" || spec.Name == "" || spec.Version == "" || spec.License == "" {
		return ComponentRecord{}, ErrInvalidArgument
	}
	if _, ok := parseVersion(spec.Version); !ok {
		return ComponentRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.components[spec.ComponentID]; exists {
		return ComponentRecord{}, ErrComponentExists
	}

	ids := c.versionIndex[spec.Name]
	if versionIndexContains(ids, spec.Version, c.components, "") {
		return ComponentRecord{}, ErrVersionExists
	}
	if len(ids) >= c.cfg.MaxVersionsPerName {
		return ComponentRecord{}, ErrVersionCapacity
	}
	if c.stats.Components >= c.cfg.MaxComponents {
		return ComponentRecord{}, ErrComponentCapacity
	}

	c.revision++
	entry := &componentEntry{
		ComponentID: spec.ComponentID,
		Name:        spec.Name,
		Version:     spec.Version,
		License:     spec.License,
		State:       ComponentActive,
		Revision:    c.revision,
		Generation:  c.generation,
	}
	c.components[entry.ComponentID] = entry
	c.versionIndex[entry.Name] = insertVersionID(ids, entry.ComponentID, c.components)

	c.stats.Registrations++
	c.stats.Components++
	c.stats.Names = len(c.versionIndex)
	c.stats.Revision = c.revision
	return componentRecord(entry), nil
}

// UpdateComponent replaces the version and licence of one live component and
// advances the revision. An update with the values the component already has
// is a no-op. A version that another live component of the same name already
// uses, an invalid version, an empty field, and unknown or removed components
// are rejected.
func (c *SBOMComponentCache) UpdateComponent(componentID, version, license string) (ComponentRecord, error) {
	if componentID == "" || version == "" || license == "" {
		return ComponentRecord{}, ErrInvalidArgument
	}
	if _, ok := parseVersion(version); !ok {
		return ComponentRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry := c.components[componentID]
	if entry == nil || entry.Removed {
		return ComponentRecord{}, ErrComponentNotFound
	}
	if entry.Version == version && entry.License == license {
		return componentRecord(entry), nil
	}

	ids := c.versionIndex[entry.Name]
	if versionIndexContains(ids, version, c.components, entry.ComponentID) {
		return ComponentRecord{}, ErrVersionExists
	}

	ids = removeVersionID(ids, entry.ComponentID)
	entry.Version = version
	entry.License = license
	c.revision++
	entry.Revision = c.revision
	entry.Generation = c.generation
	ids = insertVersionID(ids, entry.ComponentID, c.components)
	c.versionIndex[entry.Name] = ids

	c.stats.Updates++
	c.stats.Revision = c.revision
	return componentRecord(entry), nil
}

// DeregisterComponent marks one live component as removed, releases its slot
// and drops it from the version index at once. The tombstone stays
// authoritative until the retention window is exhausted. Unknown and already
// removed components are rejected.
func (c *SBOMComponentCache) DeregisterComponent(componentID string) error {
	if componentID == "" {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	entry := c.components[componentID]
	if entry == nil || entry.Removed {
		return ErrComponentNotFound
	}

	ids := removeVersionID(c.versionIndex[entry.Name], entry.ComponentID)
	if len(ids) == 0 {
		delete(c.versionIndex, entry.Name)
	} else {
		c.versionIndex[entry.Name] = ids
	}

	c.revision++
	entry.Removed = true
	entry.State = ComponentRemoved
	entry.RemovedAt = c.generation
	entry.Revision = c.revision
	entry.Generation = c.generation

	c.stats.Components--
	c.stats.Removals++
	c.stats.Names = len(c.versionIndex)
	c.stats.Revision = c.revision
	return nil
}

// Component reports one live component without exposing the private record.
func (c *SBOMComponentCache) Component(componentID string) (ComponentRecord, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	entry := c.components[componentID]
	if entry == nil || entry.Removed {
		return ComponentRecord{}, false
	}
	return componentRecord(entry), true
}

// Components reports every live component ordered by identifier.
func (c *SBOMComponentCache) Components() []ComponentRecord {
	c.mu.RLock()
	records := make([]ComponentRecord, 0, c.stats.Components)
	for _, entry := range c.components {
		if !entry.Removed {
			records = append(records, componentRecord(entry))
		}
	}
	c.mu.RUnlock()

	sort.Slice(records, func(left, right int) bool {
		return records[left].ComponentID < records[right].ComponentID
	})
	return records
}

// ComponentCount reports how many live components the cache holds.
func (c *SBOMComponentCache) ComponentCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.stats.Components
}

// NameCount reports how many distinct component names have at least one live
// component.
func (c *SBOMComponentCache) NameCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.versionIndex)
}

// LookupVersion reports the live component registered under one exact name and
// version through the version index.
func (c *SBOMComponentCache) LookupVersion(name, version string) (ComponentRecord, bool) {
	if _, ok := parseVersion(version); !ok {
		return ComponentRecord{}, false
	}

	c.mu.RLock()
	defer c.mu.RUnlock()

	ids := c.versionIndex[name]
	position := sort.Search(len(ids), func(index int) bool {
		return compareVersions(c.components[ids[index]].Version, version) >= 0
	})
	if position >= len(ids) {
		return ComponentRecord{}, false
	}
	entry := c.components[ids[position]]
	if entry == nil || entry.Removed || compareVersions(entry.Version, version) != 0 {
		return ComponentRecord{}, false
	}
	return componentRecord(entry), true
}

// Versions reports every live version of one name in ascending version order.
func (c *SBOMComponentCache) Versions(name string) []VersionRecord {
	c.mu.RLock()
	defer c.mu.RUnlock()

	ids := c.versionIndex[name]
	records := make([]VersionRecord, 0, len(ids))
	for _, componentID := range ids {
		entry := c.components[componentID]
		if entry != nil && !entry.Removed {
			records = append(records, versionRecord(entry))
		}
	}
	return records
}

// LatestVersion reports the greatest live version of one name.
func (c *SBOMComponentCache) LatestVersion(name string) (ComponentRecord, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	ids := c.versionIndex[name]
	if len(ids) == 0 {
		return ComponentRecord{}, false
	}
	entry := c.components[ids[len(ids)-1]]
	if entry == nil || entry.Removed {
		return ComponentRecord{}, false
	}
	return componentRecord(entry), true
}

// VersionCount reports how many live versions one name carries.
func (c *SBOMComponentCache) VersionCount(name string) int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.versionIndex[name])
}

// MarkVulnerable records one advisory on one live component and advances the
// revision. Empty identifiers, an advisory already recorded, an exhausted
// per-component budget and unknown or removed components are rejected.
func (c *SBOMComponentCache) MarkVulnerable(componentID, advisoryID string) (ComponentRecord, error) {
	if componentID == "" || advisoryID == "" {
		return ComponentRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry := c.components[componentID]
	if entry == nil || entry.Removed {
		return ComponentRecord{}, ErrComponentNotFound
	}
	for _, existing := range entry.Advisories {
		if existing == advisoryID {
			return ComponentRecord{}, ErrAdvisoryExists
		}
	}
	if len(entry.Advisories) >= c.cfg.MaxVulnerabilitiesPerComponent {
		return ComponentRecord{}, ErrVulnerabilityCapacity
	}

	entry.Advisories = append(entry.Advisories, advisoryID)
	c.revision++
	entry.Revision = c.revision
	entry.Generation = c.generation
	c.stats.Marked++
	c.stats.Revision = c.revision
	return componentRecord(entry), nil
}

// ResolveVulnerability removes one advisory from one live component and
// advances the revision. An advisory that is not recorded and unknown or
// removed components are rejected.
func (c *SBOMComponentCache) ResolveVulnerability(componentID, advisoryID string) (ComponentRecord, error) {
	if componentID == "" || advisoryID == "" {
		return ComponentRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry := c.components[componentID]
	if entry == nil || entry.Removed {
		return ComponentRecord{}, ErrComponentNotFound
	}

	position := -1
	for index, existing := range entry.Advisories {
		if existing == advisoryID {
			position = index
			break
		}
	}
	if position < 0 {
		return ComponentRecord{}, ErrAdvisoryUnknown
	}

	copy(entry.Advisories[position:], entry.Advisories[position+1:])
	last := len(entry.Advisories) - 1
	entry.Advisories[last] = ""
	entry.Advisories = entry.Advisories[:last]

	c.revision++
	entry.Revision = c.revision
	entry.Generation = c.generation
	c.stats.Resolved++
	c.stats.Revision = c.revision
	return componentRecord(entry), nil
}

// VulnerabilityCount reports how many advisories one live component records.
func (c *SBOMComponentCache) VulnerabilityCount(componentID string) int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	entry := c.components[componentID]
	if entry == nil || entry.Removed {
		return 0
	}
	return len(entry.Advisories)
}

// RotateGeneration advances the cache generation and returns the new value.
func (c *SBOMComponentCache) RotateGeneration() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.stats.Generation = c.generation
	return c.generation
}

// Generation returns the current cache generation.
func (c *SBOMComponentCache) Generation() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.generation
}

// Revision returns the cache wide component revision that records are stamped
// with.
func (c *SBOMComponentCache) Revision() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.revision
}

// Compact reclaims component tombstones whose retention window is exhausted
// and rebuilds the version index from the live components. Records inside the
// window must not be touched.
func (c *SBOMComponentCache) Compact() (CompactReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	retention := uint64(c.cfg.RetentionGenerations)
	reclaimed := 0
	for componentID, entry := range c.components {
		if !entry.Removed || c.generation < entry.RemovedAt {
			continue
		}
		if c.generation-entry.RemovedAt > retention {
			delete(c.components, componentID)
			reclaimed++
		}
	}

	index := make(map[string][]string, len(c.versionIndex))
	remainingComponents := 0
	for _, entry := range c.components {
		if entry.Removed {
			continue
		}
		remainingComponents++
		index[entry.Name] = append(index[entry.Name], entry.ComponentID)
	}
	for name, ids := range index {
		sort.Slice(ids, func(left, right int) bool {
			return compareVersions(c.components[ids[left]].Version, c.components[ids[right]].Version) < 0
		})
		index[name] = ids
	}
	c.versionIndex = index

	report := CompactReport{
		ReclaimedComponents: reclaimed,
		RemainingComponents: remainingComponents,
		RemainingNames:      len(index),
		Generation:          c.generation,
	}
	c.stats.Components = remainingComponents
	c.stats.Names = len(index)
	c.stats.Compactions++
	c.stats.ReclaimedComponents += reclaimed
	c.lastCompaction = report
	return report, nil
}

// LastCompaction reports the outcome of the latest compaction pass.
func (c *SBOMComponentCache) LastCompaction() CompactReport {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastCompaction
}

// Stats reports the counters of the cache.
func (c *SBOMComponentCache) Stats() Stats {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.stats
}

// Snapshot exports the whole cache as opaque bytes.
func (c *SBOMComponentCache) Snapshot() ([]byte, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	snapshot := componentCacheSnapshot{
		Config:         c.cfg,
		Generation:     c.generation,
		Revision:       c.revision,
		Stats:          c.stats,
		LastCompaction: c.lastCompaction,
		Components:     make([]componentEntry, 0, len(c.components)),
	}
	for _, entry := range c.components {
		copied := *entry
		copied.Advisories = append([]string(nil), entry.Advisories...)
		snapshot.Components = append(snapshot.Components, copied)
	}
	sort.Slice(snapshot.Components, func(left, right int) bool {
		return snapshot.Components[left].ComponentID < snapshot.Components[right].ComponentID
	})
	return marshalComponentCacheSnapshot(snapshot)
}

// Restore replaces the whole cache with an opaque snapshot. A malformed,
// truncated or empty snapshot is rejected as a whole; the current components,
// version index, revision, generation and counters stay untouched.
func (c *SBOMComponentCache) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	var snapshot componentCacheSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if err := validateComponentSnapshot(&snapshot); err != nil {
		return ErrBadSnapshot
	}

	components := make(map[string]*componentEntry, len(snapshot.Components))
	index := make(map[string][]string, len(snapshot.Components))
	for indexInSnapshot := range snapshot.Components {
		entry := snapshot.Components[indexInSnapshot]
		if entry.Advisories == nil {
			entry.Advisories = []string{}
		} else {
			entry.Advisories = append([]string(nil), entry.Advisories...)
		}
		components[entry.ComponentID] = &entry
		if !entry.Removed {
			index[entry.Name] = append(index[entry.Name], entry.ComponentID)
		}
	}
	for name, ids := range index {
		sort.Slice(ids, func(left, right int) bool {
			return compareVersions(components[ids[left]].Version, components[ids[right]].Version) < 0
		})
		index[name] = ids
	}

	c.cfg = snapshot.Config
	c.generation = snapshot.Generation
	c.revision = snapshot.Revision
	c.components = components
	c.versionIndex = index
	c.stats = snapshot.Stats
	c.lastCompaction = snapshot.LastCompaction
	return nil
}

// validConfig reports whether the bounds are usable.
func validConfig(cfg Config) bool {
	return cfg.MaxComponents > 0 &&
		cfg.MaxVersionsPerName > 0 &&
		cfg.MaxVulnerabilitiesPerComponent > 0 &&
		cfg.RetentionGenerations > 0
}

// componentRecord renders the externally visible view of one component.
func componentRecord(entry *componentEntry) ComponentRecord {
	return ComponentRecord{
		ComponentID:     entry.ComponentID,
		Name:            entry.Name,
		Version:         entry.Version,
		License:         entry.License,
		State:           entry.State,
		Vulnerabilities: len(entry.Advisories),
		Revision:        entry.Revision,
		Generation:      entry.Generation,
	}
}

// versionRecord renders the externally visible view of one index entry.
func versionRecord(entry *componentEntry) VersionRecord {
	return VersionRecord{
		ComponentID: entry.ComponentID,
		Name:        entry.Name,
		Version:     entry.Version,
		State:       entry.State,
		Generation:  entry.Generation,
	}
}

// parseVersion validates one canonical three segment numeric version.
func parseVersion(version string) ([3]uint64, bool) {
	var out [3]uint64
	segments := strings.Split(version, ".")
	if len(segments) != 3 {
		return out, false
	}
	for index, segment := range segments {
		if segment == "" {
			return out, false
		}
		if len(segment) > 1 && segment[0] == '0' {
			return out, false
		}
		value, err := strconv.ParseUint(segment, 10, 64)
		if err != nil {
			return out, false
		}
		out[index] = value
	}
	return out, true
}

// compareVersions orders two canonical versions numerically.
func compareVersions(left, right string) int {
	leftParts, leftOK := parseVersion(left)
	rightParts, rightOK := parseVersion(right)
	if !leftOK || !rightOK {
		return strings.Compare(left, right)
	}
	for index := 0; index < 3; index++ {
		switch {
		case leftParts[index] < rightParts[index]:
			return -1
		case leftParts[index] > rightParts[index]:
			return 1
		}
	}
	return 0
}

// insertVersionID inserts one component identifier into a sorted index.
func insertVersionID(ids []string, target string, components map[string]*componentEntry) []string {
	position := sort.Search(len(ids), func(index int) bool {
		return compareVersions(components[ids[index]].Version, components[target].Version) >= 0
	})
	ids = append(ids, "")
	copy(ids[position+1:], ids[position:])
	ids[position] = target
	return ids
}

func removeVersionID(ids []string, target string) []string {
	for position, componentID := range ids {
		if componentID != target {
			continue
		}
		copy(ids[position:], ids[position+1:])
		last := len(ids) - 1
		ids[last] = ""
		return ids[:last]
	}
	return ids
}

func versionIndexContains(ids []string, version string, components map[string]*componentEntry, excludedID string) bool {
	position := sort.Search(len(ids), func(index int) bool {
		return compareVersions(components[ids[index]].Version, version) >= 0
	})
	for index := position; index < len(ids); index++ {
		entry := components[ids[index]]
		if compareVersions(entry.Version, version) != 0 {
			break
		}
		if ids[index] != excludedID {
			return true
		}
	}
	return false
}

func validateComponentSnapshot(snapshot *componentCacheSnapshot) error {
	if !validConfig(snapshot.Config) || snapshot.Generation == 0 {
		return ErrBadSnapshot
	}

	seenComponentIDs := make(map[string]struct{}, len(snapshot.Components))
	liveNames := make(map[string]struct{})
	liveVersions := make(map[string]map[[3]uint64]struct{})
	liveComponents := 0
	maxRevision := uint64(0)

	for index := range snapshot.Components {
		entry := &snapshot.Components[index]
		if entry.ComponentID == "" || entry.Name == "" || entry.Version == "" || entry.License == "" {
			return ErrBadSnapshot
		}
		versionParts, ok := parseVersion(entry.Version)
		if !ok {
			return ErrBadSnapshot
		}
		if entry.Revision == 0 || entry.Generation == 0 || entry.Generation > snapshot.Generation {
			return ErrBadSnapshot
		}
		if entry.State != ComponentActive && entry.State != ComponentRemoved {
			return ErrBadSnapshot
		}
		if entry.Removed != (entry.State == ComponentRemoved) {
			return ErrBadSnapshot
		}
		if _, duplicated := seenComponentIDs[entry.ComponentID]; duplicated {
			return ErrBadSnapshot
		}
		seenComponentIDs[entry.ComponentID] = struct{}{}
		if entry.Revision > maxRevision {
			maxRevision = entry.Revision
		}

		seenAdvisories := make(map[string]struct{}, len(entry.Advisories))
		for _, advisoryID := range entry.Advisories {
			if advisoryID == "" {
				return ErrBadSnapshot
			}
			if _, duplicated := seenAdvisories[advisoryID]; duplicated {
				return ErrBadSnapshot
			}
			seenAdvisories[advisoryID] = struct{}{}
		}

		if entry.Removed {
			if entry.RemovedAt == 0 || entry.RemovedAt > snapshot.Generation {
				return ErrBadSnapshot
			}
			continue
		}
		if entry.RemovedAt != 0 {
			return ErrBadSnapshot
		}
		liveComponents++
		liveNames[entry.Name] = struct{}{}
		versions := liveVersions[entry.Name]
		if versions == nil {
			versions = make(map[[3]uint64]struct{})
			liveVersions[entry.Name] = versions
		}
		if _, duplicated := versions[versionParts]; duplicated {
			return ErrBadSnapshot
		}
		versions[versionParts] = struct{}{}
	}

	if snapshot.Stats.Components != liveComponents || snapshot.Stats.Names != len(liveNames) {
		return ErrBadSnapshot
	}
	if snapshot.Stats.Generation != snapshot.Generation || snapshot.Stats.Revision != snapshot.Revision {
		return ErrBadSnapshot
	}
	if snapshot.Revision < maxRevision || snapshot.LastCompaction.Generation > snapshot.Generation {
		return ErrBadSnapshot
	}
	return nil
}

// marshalComponentCacheSnapshot encodes a snapshot.
func marshalComponentCacheSnapshot(snap componentCacheSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
