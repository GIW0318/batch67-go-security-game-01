package task

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported by the RBAC policy cache.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrRoleExists         = errors.New("role already defined")
	ErrRoleNotFound       = errors.New("role not found")
	ErrRoleCapacity       = errors.New("role capacity reached")
	ErrPermissionExists   = errors.New("permission already granted")
	ErrPermissionUnknown  = errors.New("permission not granted")
	ErrPermissionCapacity = errors.New("permission capacity reached")
	ErrBindingExists      = errors.New("binding already exists")
	ErrBindingNotFound    = errors.New("binding not found")
	ErrBindingCapacity    = errors.New("binding capacity reached")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Config bounds one policy cache.
type Config struct {
	// MaxRoles caps the number of live roles. A removed role releases its slot
	// immediately while its tombstone stays on the books.
	MaxRoles int
	// MaxBindings caps the number of live subject to role bindings.
	MaxBindings int
	// MaxPermissionsPerRole caps how many permissions one role may carry.
	MaxPermissionsPerRole int
	// RoleRetention is how many generations a removed role stays
	// authoritative before it may be reclaimed.
	RoleRetention uint64
	// BindingRetention is how many generations a removed binding stays
	// authoritative before it may be reclaimed.
	BindingRetention uint64
}

// RoleSpec is the caller supplied definition of one role.
type RoleSpec struct {
	RoleID      string
	Permissions []string
}

// RoleRecord is the externally visible state of one role. It carries the
// identifier, the permission count, the lifecycle flags and counters only.
type RoleRecord struct {
	RoleID          string
	PermissionCount int
	Enabled         bool
	Revision        uint64
	Generation      uint64
}

// BindingRecord is the externally visible state of one subject to role
// binding.
type BindingRecord struct {
	SubjectID  string
	RoleID     string
	Revision   uint64
	Generation uint64
}

// Decision is the outcome of one authorization check. MatchedRole is empty
// when the subject is denied.
type Decision struct {
	SubjectID   string
	Permission  string
	Allowed     bool
	MatchedRole string
	Revision    uint64
	Generation  uint64
}

// CompactReport reports the outcome of one compaction pass.
type CompactReport struct {
	ReclaimedRoles    int
	ReclaimedBindings int
	RemainingRoles    int
	RemainingBindings int
	Generation        uint64
}

// Stats counts the activity of one policy cache.
type Stats struct {
	Roles             int
	Enabled           int
	Disabled          int
	Bindings          int
	Defined           int
	Updates           int
	Removals          int
	Grants            int
	Revokes           int
	Bound             int
	Unbound           int
	Checks            int
	Allowed           int
	Denied            int
	Compactions       int
	ReclaimedRoles    int
	ReclaimedBindings int
	Generation        uint64
	Revision          uint64
}

// RBACPolicyCache keeps the role table, the subject bindings and the
// permission index coupled through one revision, one generation and two
// retention watermarks; a check resolves a permission through the index
// instead of walking every role.
type RBACPolicyCache struct {
	cfg             Config
	mu              sync.Mutex
	generation      uint64
	revision        uint64
	roles           map[string]*roleEntry
	bindings        map[string]map[string]*bindingEntry
	permissionIndex map[string][]string
	stats           Stats
	lastCompaction  CompactReport
}

// roleEntry is the private record of one role. Removed roles stay as
// tombstones until the retention window is exhausted.
type roleEntry struct {
	RoleID      string
	Permissions []string
	Enabled     bool
	Revision    uint64
	Generation  uint64
	Removed     bool
	RemovedAt   uint64
}

// bindingEntry is the private record of one binding. Removed bindings stay as
// tombstones until the retention window is exhausted.
type bindingEntry struct {
	SubjectID  string
	RoleID     string
	Revision   uint64
	Generation uint64
	Removed    bool
	RemovedAt  uint64
}

// policyCacheSnapshot is the serialized form written by Snapshot.
type policyCacheSnapshot struct {
	Config         Config
	Generation     uint64
	Revision       uint64
	Roles          []roleEntry
	Bindings       []bindingEntry
	Stats          Stats
	LastCompaction CompactReport
}

// snapshotEnvelope protects the opaque payload from truncated or corrupted
// bytes while still carrying the whole policy cache.
type snapshotEnvelope struct {
	Magic    string
	Payload  json.RawMessage
	Checksum [sha256.Size]byte
}

const snapshotMagic = "rbac-policy-cache-v1"

// NewRBACPolicyCache builds an empty policy cache with the given bounds.
func NewRBACPolicyCache(cfg Config) *RBACPolicyCache {
	return &RBACPolicyCache{
		cfg:             cfg,
		generation:      1,
		roles:           make(map[string]*roleEntry),
		bindings:        make(map[string]map[string]*bindingEntry),
		permissionIndex: make(map[string][]string),
		stats:           Stats{Generation: 1},
	}
}

// Config returns the bounds the cache was built with.
func (c *RBACPolicyCache) Config() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds of the cache. A degenerate configuration is
// rejected without changing the cache or its existing records. A new bound
// below the current usage never evicts a record.
func (c *RBACPolicyCache) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	return nil
}

// DefineRole installs one enabled role with its initial permissions at the
// current generation. Empty identifiers, empty or duplicate permissions, an
// oversized permission list, a duplicate role identifier and a full role table
// are rejected; a rejected definition changes nothing.
func (c *RBACPolicyCache) DefineRole(spec RoleSpec) (RoleRecord, error) {
	if spec.RoleID == "" {
		return RoleRecord{}, ErrInvalidArgument
	}

	permissions := append([]string(nil), spec.Permissions...)
	sort.Strings(permissions)
	for i, permission := range permissions {
		if permission == "" {
			return RoleRecord{}, ErrInvalidArgument
		}
		if i > 0 && permissions[i-1] == permission {
			return RoleRecord{}, ErrInvalidArgument
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.roles[spec.RoleID]; exists {
		return RoleRecord{}, ErrRoleExists
	}
	if len(permissions) > c.cfg.MaxPermissionsPerRole {
		return RoleRecord{}, ErrPermissionCapacity
	}
	if c.stats.Roles >= c.cfg.MaxRoles {
		return RoleRecord{}, ErrRoleCapacity
	}

	c.revision++
	entry := &roleEntry{
		RoleID:      spec.RoleID,
		Permissions: permissions,
		Enabled:     true,
		Revision:    c.revision,
		Generation:  c.generation,
	}
	c.roles[spec.RoleID] = entry
	for _, permission := range permissions {
		c.addToIndex(permission, spec.RoleID)
	}

	c.stats.Defined++
	c.stats.Roles++
	c.stats.Enabled++
	c.stats.Revision = c.revision
	c.stats.Generation = c.generation
	return roleRecord(entry), nil
}

// GrantPermission adds one permission to a live role and advances the cache
// revision together with the role revision. A permission the role already
// carries, an empty permission, an unknown or removed role and an oversized
// permission list are rejected.
func (c *RBACPolicyCache) GrantPermission(roleID, permission string) (RoleRecord, error) {
	if roleID == "" || permission == "" {
		return RoleRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.liveRole(roleID)
	if !ok {
		return RoleRecord{}, ErrRoleNotFound
	}
	if containsSorted(entry.Permissions, permission) {
		return RoleRecord{}, ErrPermissionExists
	}
	if len(entry.Permissions) >= c.cfg.MaxPermissionsPerRole {
		return RoleRecord{}, ErrPermissionCapacity
	}

	entry.Permissions, _ = insertSorted(entry.Permissions, permission)
	c.revision++
	entry.Revision = c.revision
	c.addToIndex(permission, roleID)

	c.stats.Grants++
	c.stats.Revision = c.revision
	c.stats.Generation = c.generation
	return roleRecord(entry), nil
}

// RevokePermission removes one permission from a live role and advances the
// cache revision together with the role revision. A permission the role does
// not carry, an empty permission and an unknown or removed role are rejected.
func (c *RBACPolicyCache) RevokePermission(roleID, permission string) (RoleRecord, error) {
	if roleID == "" || permission == "" {
		return RoleRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.liveRole(roleID)
	if !ok {
		return RoleRecord{}, ErrRoleNotFound
	}
	var found bool
	entry.Permissions, found = removeSorted(entry.Permissions, permission)
	if !found {
		return RoleRecord{}, ErrPermissionUnknown
	}

	c.revision++
	entry.Revision = c.revision
	c.removeFromIndex(permission, roleID)

	c.stats.Revokes++
	c.stats.Revision = c.revision
	c.stats.Generation = c.generation
	return roleRecord(entry), nil
}

// SetRoleEnabled turns one live role on or off. Setting the value the role
// already has is a no-op and does not advance the revision. Unknown and
// removed roles are rejected.
func (c *RBACPolicyCache) SetRoleEnabled(roleID string, enabled bool) (RoleRecord, error) {
	if roleID == "" {
		return RoleRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.liveRole(roleID)
	if !ok {
		return RoleRecord{}, ErrRoleNotFound
	}
	if entry.Enabled == enabled {
		return roleRecord(entry), nil
	}

	entry.Enabled = enabled
	c.revision++
	entry.Revision = c.revision
	if enabled {
		c.stats.Enabled++
		c.stats.Disabled--
	} else {
		c.stats.Enabled--
		c.stats.Disabled++
	}
	c.stats.Updates++
	c.stats.Revision = c.revision
	c.stats.Generation = c.generation
	return roleRecord(entry), nil
}

// RemoveRole marks one live role as removed, drops every permission it carried
// from the index and removes every binding that pointed at it. The role and
// its bindings stay as tombstones until their retention windows are exhausted.
// Unknown and already removed roles are rejected.
func (c *RBACPolicyCache) RemoveRole(roleID string) error {
	if roleID == "" {
		return ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.liveRole(roleID)
	if !ok {
		return ErrRoleNotFound
	}

	c.revision++
	entry.Removed = true
	entry.RemovedAt = c.generation
	entry.Revision = c.revision
	for _, permission := range entry.Permissions {
		c.removeFromIndex(permission, roleID)
	}
	entry.Permissions = nil

	for _, subjectBindings := range c.bindings {
		binding, exists := subjectBindings[roleID]
		if !exists || binding.Removed {
			continue
		}
		binding.Removed = true
		binding.RemovedAt = c.generation
		binding.Revision = c.revision
		c.stats.Bindings--
	}

	c.stats.Roles--
	if entry.Enabled {
		c.stats.Enabled--
	} else {
		c.stats.Disabled--
	}
	c.stats.Removals++
	c.stats.Revision = c.revision
	c.stats.Generation = c.generation
	return nil
}

// Role reports one live role without exposing the private record.
func (c *RBACPolicyCache) Role(roleID string) (RoleRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.liveRole(roleID)
	if !ok {
		return RoleRecord{}, false
	}
	return roleRecord(entry), true
}

// Roles reports every live role ordered by identifier.
func (c *RBACPolicyCache) Roles() []RoleRecord {
	c.mu.Lock()
	defer c.mu.Unlock()

	records := make([]RoleRecord, 0, c.stats.Roles)
	for _, entry := range c.roles {
		if entry.Removed {
			continue
		}
		records = append(records, roleRecord(entry))
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].RoleID < records[j].RoleID
	})
	return records
}

// RoleCount reports how many live roles the cache holds.
func (c *RBACPolicyCache) RoleCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.Roles
}

// EnabledCount reports how many live roles are enabled.
func (c *RBACPolicyCache) EnabledCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.Enabled
}

// Revision returns the cache wide authorization revision that records are
// stamped with.
func (c *RBACPolicyCache) Revision() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revision
}

// Bind attaches one live role to one subject at the current generation. Empty
// identifiers, an unknown or removed role, a duplicate binding and a full
// binding table are rejected.
func (c *RBACPolicyCache) Bind(subjectID, roleID string) (BindingRecord, error) {
	if subjectID == "" || roleID == "" {
		return BindingRecord{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.liveRole(roleID); !ok {
		return BindingRecord{}, ErrRoleNotFound
	}
	if subjectBindings := c.bindings[subjectID]; subjectBindings != nil {
		if _, exists := subjectBindings[roleID]; exists {
			return BindingRecord{}, ErrBindingExists
		}
	}
	if c.stats.Bindings >= c.cfg.MaxBindings {
		return BindingRecord{}, ErrBindingCapacity
	}

	c.revision++
	entry := &bindingEntry{
		SubjectID:  subjectID,
		RoleID:     roleID,
		Revision:   c.revision,
		Generation: c.generation,
	}
	subjectBindings := c.bindings[subjectID]
	if subjectBindings == nil {
		subjectBindings = make(map[string]*bindingEntry)
		c.bindings[subjectID] = subjectBindings
	}
	subjectBindings[roleID] = entry

	c.stats.Bound++
	c.stats.Bindings++
	c.stats.Revision = c.revision
	c.stats.Generation = c.generation
	return bindingRecord(entry), nil
}

// Unbind removes one live binding and advances the cache revision. Unknown
// bindings are rejected.
func (c *RBACPolicyCache) Unbind(subjectID, roleID string) error {
	if subjectID == "" || roleID == "" {
		return ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	entry, ok := c.liveBinding(subjectID, roleID)
	if !ok {
		return ErrBindingNotFound
	}

	c.revision++
	entry.Removed = true
	entry.RemovedAt = c.generation
	entry.Revision = c.revision

	c.stats.Unbound++
	c.stats.Bindings--
	c.stats.Revision = c.revision
	c.stats.Generation = c.generation
	return nil
}

// Bindings reports the live roles of one subject ordered by role identifier.
func (c *RBACPolicyCache) Bindings(subjectID string) []BindingRecord {
	c.mu.Lock()
	defer c.mu.Unlock()

	subjectBindings := c.bindings[subjectID]
	records := make([]BindingRecord, 0, len(subjectBindings))
	for _, entry := range subjectBindings {
		if entry.Removed {
			continue
		}
		records = append(records, bindingRecord(entry))
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].RoleID < records[j].RoleID
	})
	return records
}

// BindingCount reports how many live roles one subject holds.
func (c *RBACPolicyCache) BindingCount(subjectID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()

	subjectBindings := c.bindings[subjectID]
	count := 0
	for _, entry := range subjectBindings {
		if !entry.Removed {
			count++
		}
	}
	return count
}

// HasBinding reports whether one live binding exists.
func (c *RBACPolicyCache) HasBinding(subjectID, roleID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.liveBinding(subjectID, roleID)
	return ok
}

// Check resolves one permission for one subject through the permission index.
// The subject is allowed when at least one live enabled role bound to the
// subject carries the permission; ties between several such roles go to the
// lexicographically smaller role identifier. Empty identifiers are rejected;
// an unknown subject or permission yields a denial.
func (c *RBACPolicyCache) Check(subjectID, permission string) (Decision, error) {
	if subjectID == "" || permission == "" {
		return Decision{}, ErrInvalidArgument
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	decision := Decision{
		SubjectID:  subjectID,
		Permission: permission,
		Revision:   c.revision,
		Generation: c.generation,
	}
	c.stats.Checks++

	subjectBindings := c.bindings[subjectID]
	candidates := c.permissionIndex[permission]
	for _, roleID := range candidates {
		role, ok := c.roles[roleID]
		if !ok || role.Removed || !role.Enabled {
			continue
		}
		binding, ok := subjectBindings[roleID]
		if !ok || binding.Removed {
			continue
		}
		decision.Allowed = true
		decision.MatchedRole = roleID
		break
	}

	c.stats.Revision = c.revision
	c.stats.Generation = c.generation
	if decision.Allowed {
		c.stats.Allowed++
	} else {
		c.stats.Denied++
	}
	return decision, nil
}

// RotateGeneration advances the cache generation and returns the new value.
func (c *RBACPolicyCache) RotateGeneration() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.stats.Generation = c.generation
	c.stats.Revision = c.revision
	return c.generation
}

// Generation returns the current cache generation.
func (c *RBACPolicyCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Compact reclaims role and binding tombstones whose retention window is
// exhausted and rebuilds the permission index from the live roles. Records
// inside their window must not be touched.
func (c *RBACPolicyCache) Compact() (CompactReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	reclaimedRoles := 0
	roles := make(map[string]*roleEntry, c.stats.Roles)
	for roleID, entry := range c.roles {
		if entry.Removed && c.generation-entry.RemovedAt > c.cfg.RoleRetention {
			reclaimedRoles++
			continue
		}
		roles[roleID] = entry
	}

	reclaimedBindings := 0
	bindings := make(map[string]map[string]*bindingEntry)
	for subjectID, subjectBindings := range c.bindings {
		kept := make(map[string]*bindingEntry, len(subjectBindings))
		for roleID, entry := range subjectBindings {
			if entry.Removed && c.generation-entry.RemovedAt > c.cfg.BindingRetention {
				reclaimedBindings++
				continue
			}
			kept[roleID] = entry
		}
		if len(kept) > 0 {
			bindings[subjectID] = kept
		}
	}

	c.roles = roles
	c.bindings = bindings
	c.rebuildIndex()

	c.stats.Compactions++
	c.stats.ReclaimedRoles += reclaimedRoles
	c.stats.ReclaimedBindings += reclaimedBindings
	c.stats.Revision = c.revision
	c.stats.Generation = c.generation

	report := CompactReport{
		ReclaimedRoles:    reclaimedRoles,
		ReclaimedBindings: reclaimedBindings,
		RemainingRoles:    c.stats.Roles,
		RemainingBindings: c.stats.Bindings,
		Generation:        c.generation,
	}
	c.lastCompaction = report
	return report, nil
}

// LastCompaction reports the outcome of the latest compaction pass.
func (c *RBACPolicyCache) LastCompaction() CompactReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastCompaction
}

// Stats reports the counters of the cache.
func (c *RBACPolicyCache) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// Snapshot exports the whole cache as opaque bytes.
func (c *RBACPolicyCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	roles := make([]roleEntry, 0, len(c.roles))
	for _, entry := range c.roles {
		roles = append(roles, *entry)
	}
	sort.Slice(roles, func(i, j int) bool {
		return roles[i].RoleID < roles[j].RoleID
	})

	bindings := make([]bindingEntry, 0, c.stats.Bindings)
	for _, subjectBindings := range c.bindings {
		for _, entry := range subjectBindings {
			bindings = append(bindings, *entry)
		}
	}
	sort.Slice(bindings, func(i, j int) bool {
		if bindings[i].SubjectID != bindings[j].SubjectID {
			return bindings[i].SubjectID < bindings[j].SubjectID
		}
		return bindings[i].RoleID < bindings[j].RoleID
	})

	snap := policyCacheSnapshot{
		Config:         c.cfg,
		Generation:     c.generation,
		Revision:       c.revision,
		Roles:          roles,
		Bindings:       bindings,
		Stats:          c.stats,
		LastCompaction: c.lastCompaction,
	}
	return marshalPolicyCacheSnapshot(snap)
}

// Restore replaces the whole cache with an opaque snapshot. A malformed,
// truncated or empty snapshot is rejected as a whole; the current roles,
// bindings, revision, generation and counters stay untouched.
func (c *RBACPolicyCache) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || len(envelope.Payload) == 0 ||
		sha256.Sum256(envelope.Payload) != envelope.Checksum {
		return ErrBadSnapshot
	}

	var snap policyCacheSnapshot
	if err := json.Unmarshal(envelope.Payload, &snap); err != nil {
		return ErrBadSnapshot
	}
	if !validConfig(snap.Config) || snap.Generation == 0 {
		return ErrBadSnapshot
	}

	roles := make(map[string]*roleEntry, len(snap.Roles))
	liveRoles := 0
	enabledRoles := 0
	disabledRoles := 0
	for i := range snap.Roles {
		stored := snap.Roles[i]
		if stored.RoleID == "" {
			return ErrBadSnapshot
		}
		if _, exists := roles[stored.RoleID]; exists {
			return ErrBadSnapshot
		}
		sort.Strings(stored.Permissions)
		for j, permission := range stored.Permissions {
			if permission == "" {
				return ErrBadSnapshot
			}
			if j > 0 && stored.Permissions[j-1] == permission {
				return ErrBadSnapshot
			}
		}
		if stored.Generation == 0 || stored.Generation > snap.Generation || stored.Revision > snap.Revision {
			return ErrBadSnapshot
		}
		if stored.Removed {
			if stored.RemovedAt == 0 || stored.RemovedAt > snap.Generation {
				return ErrBadSnapshot
			}
		} else {
			liveRoles++
			if stored.Enabled {
				enabledRoles++
			} else {
				disabledRoles++
			}
		}
		entry := stored
		roles[stored.RoleID] = &entry
	}

	bindings := make(map[string]map[string]*bindingEntry, len(snap.Bindings))
	liveBindings := 0
	for i := range snap.Bindings {
		stored := snap.Bindings[i]
		if stored.SubjectID == "" || stored.RoleID == "" {
			return ErrBadSnapshot
		}
		subjectBindings := bindings[stored.SubjectID]
		if subjectBindings == nil {
			subjectBindings = make(map[string]*bindingEntry)
			bindings[stored.SubjectID] = subjectBindings
		}
		if _, exists := subjectBindings[stored.RoleID]; exists {
			return ErrBadSnapshot
		}
		if stored.Generation == 0 || stored.Generation > snap.Generation || stored.Revision > snap.Revision {
			return ErrBadSnapshot
		}
		if stored.Removed {
			if stored.RemovedAt == 0 || stored.RemovedAt > snap.Generation {
				return ErrBadSnapshot
			}
		} else {
			role, ok := roles[stored.RoleID]
			if !ok || role.Removed {
				return ErrBadSnapshot
			}
			liveBindings++
		}
		entry := stored
		subjectBindings[stored.RoleID] = &entry
	}
	stats := snap.Stats
	if stats.Roles != liveRoles || stats.Enabled != enabledRoles || stats.Disabled != disabledRoles ||
		stats.Bindings != liveBindings || stats.Revision != snap.Revision || stats.Generation != snap.Generation {
		return ErrBadSnapshot
	}
	if stats.Defined < 0 || stats.Updates < 0 || stats.Removals < 0 || stats.Grants < 0 ||
		stats.Revokes < 0 || stats.Bound < 0 || stats.Unbound < 0 || stats.Checks < 0 ||
		stats.Allowed < 0 || stats.Denied < 0 || stats.Compactions < 0 ||
		stats.ReclaimedRoles < 0 || stats.ReclaimedBindings < 0 {
		return ErrBadSnapshot
	}

	index := make(map[string][]string)
	for roleID, entry := range roles {
		if entry.Removed {
			continue
		}
		for _, permission := range entry.Permissions {
			index[permission], _ = insertSorted(index[permission], roleID)
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = snap.Config
	c.generation = snap.Generation
	c.revision = snap.Revision
	c.roles = roles
	c.bindings = bindings
	c.permissionIndex = index
	c.stats = stats
	c.lastCompaction = snap.LastCompaction
	return nil
}

// validConfig reports whether the bounds are usable.
func validConfig(cfg Config) bool {
	return cfg.MaxRoles > 0 &&
		cfg.MaxBindings > 0 &&
		cfg.MaxPermissionsPerRole > 0 &&
		cfg.RoleRetention > 0 &&
		cfg.BindingRetention > 0
}

// roleRecord renders the externally visible view of one role.
func roleRecord(entry *roleEntry) RoleRecord {
	return RoleRecord{
		RoleID:          entry.RoleID,
		PermissionCount: len(entry.Permissions),
		Enabled:         entry.Enabled,
		Revision:        entry.Revision,
		Generation:      entry.Generation,
	}
}

// bindingRecord renders the externally visible view of one binding.
func bindingRecord(entry *bindingEntry) BindingRecord {
	return BindingRecord{
		SubjectID:  entry.SubjectID,
		RoleID:     entry.RoleID,
		Revision:   entry.Revision,
		Generation: entry.Generation,
	}
}

// sortedStrings returns a sorted copy of the given keys.
func sortedStrings(values []string) []string {
	out := append([]string(nil), values...)
	sort.Strings(out)
	return out
}

// liveRole returns one entry only when it is still part of the live role
// table. Callers must hold c.mu.
func (c *RBACPolicyCache) liveRole(roleID string) (*roleEntry, bool) {
	entry, ok := c.roles[roleID]
	if !ok || entry.Removed {
		return nil, false
	}
	return entry, true
}

// liveBinding returns one entry only when the binding is not a tombstone.
// Callers must hold c.mu.
func (c *RBACPolicyCache) liveBinding(subjectID, roleID string) (*bindingEntry, bool) {
	subjectBindings := c.bindings[subjectID]
	if subjectBindings == nil {
		return nil, false
	}
	entry, ok := subjectBindings[roleID]
	if !ok || entry.Removed {
		return nil, false
	}
	return entry, true
}

// addToIndex inserts a role into one permission's candidate list while
// keeping the list ordered. Callers must hold c.mu.
func (c *RBACPolicyCache) addToIndex(permission, roleID string) {
	c.permissionIndex[permission], _ = insertSorted(c.permissionIndex[permission], roleID)
}

// removeFromIndex removes a role from one permission's candidate list. An
// emptied list is deleted so unknown permissions stay inexpensive. Callers
// must hold c.mu.
func (c *RBACPolicyCache) removeFromIndex(permission, roleID string) {
	candidates, found := removeSorted(c.permissionIndex[permission], roleID)
	if !found {
		return
	}
	if len(candidates) == 0 {
		delete(c.permissionIndex, permission)
		return
	}
	c.permissionIndex[permission] = candidates
}

// rebuildIndex derives the whole permission index from live roles. Callers
// must hold c.mu.
func (c *RBACPolicyCache) rebuildIndex() {
	index := make(map[string][]string)
	for roleID, entry := range c.roles {
		if entry.Removed {
			continue
		}
		for _, permission := range entry.Permissions {
			index[permission], _ = insertSorted(index[permission], roleID)
		}
	}
	c.permissionIndex = index
}

// containsSorted reports whether a sorted slice contains one value.
func containsSorted(values []string, value string) bool {
	index := sort.SearchStrings(values, value)
	return index < len(values) && values[index] == value
}

// insertSorted inserts one value into a sorted slice and reports whether it
// was absent. The slice may be reallocated.
func insertSorted(values []string, value string) ([]string, bool) {
	index := sort.SearchStrings(values, value)
	if index < len(values) && values[index] == value {
		return values, false
	}
	values = append(values, "")
	copy(values[index+1:], values[index:])
	values[index] = value
	return values, true
}

// removeSorted removes one value from a sorted slice and reports whether it
// was present.
func removeSorted(values []string, value string) ([]string, bool) {
	index := sort.SearchStrings(values, value)
	if index >= len(values) || values[index] != value {
		return values, false
	}
	copy(values[index:], values[index+1:])
	last := len(values) - 1
	values[last] = ""
	values = values[:last]
	if len(values) == 0 {
		values = nil
	}
	return values, true
}

// marshalPolicyCacheSnapshot encodes a snapshot.
func marshalPolicyCacheSnapshot(snap policyCacheSnapshot) ([]byte, error) {
	payload, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	return json.Marshal(snapshotEnvelope{
		Magic:    snapshotMagic,
		Payload:  payload,
		Checksum: sha256.Sum256(payload),
	})
}
