package task

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"hash/crc32"
	"io"
	"sort"
	"strings"
	"sync"
)

// Errors reported by the SCIM provisioning ledger.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrUserExists         = errors.New("user already provisioned")
	ErrExternalIDExists   = errors.New("external id already mapped")
	ErrUserNotFound       = errors.New("user not found")
	ErrUserCapacity       = errors.New("user capacity reached")
	ErrGroupExists        = errors.New("group already provisioned")
	ErrGroupNotFound      = errors.New("group not found")
	ErrGroupCapacity      = errors.New("group capacity reached")
	ErrMembershipExists   = errors.New("membership already exists")
	ErrMembershipNotFound = errors.New("membership not found")
	ErrMembershipCapacity = errors.New("membership capacity reached")
	ErrMembershipLimit    = errors.New("group membership limit reached")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Config bounds one provisioning ledger.
type Config struct {
	// MaxUsers caps the number of live users.
	MaxUsers int
	// MaxGroups caps the number of live groups.
	MaxGroups int
	// MaxMemberships caps the total number of live group memberships.
	MaxMemberships int
	// MaxGroupsPerUser caps how many live groups one user may join.
	MaxGroupsPerUser int
	// UserRetention is how many generations a removed user stays
	// authoritative before it may be reclaimed.
	UserRetention uint64
	// GroupRetention is how many generations a removed group stays
	// authoritative before it may be reclaimed.
	GroupRetention uint64
}

// UserSpec is the caller supplied definition of one provisioned user.
type UserSpec struct {
	UserID     string
	ExternalID string
	UserName   string
	Active     bool
}

// GroupSpec is the caller supplied definition of one provisioned group.
type GroupSpec struct {
	GroupID     string
	DisplayName string
}

// UserRecord is the externally visible state of one user. It carries the
// identifier, the external identifier, the group count and the lifecycle
// counters only.
type UserRecord struct {
	UserID     string
	ExternalID string
	UserName   string
	Active     bool
	GroupCount int
	Revision   uint64
	Generation uint64
}

// GroupRecord is the externally visible state of one group.
type GroupRecord struct {
	GroupID     string
	DisplayName string
	MemberCount int
	Revision    uint64
	Generation  uint64
}

// CompactReport reports the outcome of one compaction pass.
type CompactReport struct {
	ReclaimedUsers  int
	ReclaimedGroups int
	RemainingUsers  int
	RemainingGroups int
	Generation      uint64
}

// Stats counts the activity of one provisioning ledger.
type Stats struct {
	Users           int
	Active          int
	Groups          int
	Memberships     int
	Provisioned     uint64
	Updated         uint64
	RemovedUsers    uint64
	CreatedGroups   uint64
	RemovedGroups   uint64
	AddedMembers    uint64
	RemovedMembers  uint64
	Compactions     uint64
	ReclaimedUsers  uint64
	ReclaimedGroups uint64
	Generation      uint64
	Revision        uint64
}

// SCIMProvisionLedger keeps the user table, the external identifier index,
// the group table and the user to group index coupled through one revision and
// one generation; a group listing resolves through the index instead of
// walking every group.
type SCIMProvisionLedger struct {
	cfg            Config
	mu             sync.RWMutex
	generation     uint64
	revision       uint64
	users          map[string]*userEntry
	externalIndex  map[string]string
	groups         map[string]*groupEntry
	stats          Stats
	lastCompaction CompactReport
}

// userEntry is the private record of one user. Removed users stay as
// tombstones until the retention window is exhausted.
type userEntry struct {
	UserID     string
	ExternalID string
	UserName   string
	Active     bool
	Revision   uint64
	Generation uint64
	Removed    bool
	RemovedAt  uint64
	Groups     []*groupEntry
}

// groupEntry is the private record of one group. Removed groups stay as
// tombstones until the retention window is exhausted.
type groupEntry struct {
	GroupID     string
	DisplayName string
	Revision    uint64
	Generation  uint64
	Removed     bool
	RemovedAt   uint64
	Members     []*userEntry
}

// provisionSnapshot is the serialized form written by Snapshot.
type provisionSnapshot struct {
	Config         Config
	Generation     uint64
	Revision       uint64
	Users          []snapshotUser
	Groups         []snapshotGroup
	Memberships    []snapshotMembership
	Stats          Stats
	LastCompaction CompactReport
}

type snapshotUser struct {
	UserID     string
	ExternalID string
	UserName   string
	Active     bool
	Revision   uint64
	Generation uint64
	Removed    bool
	RemovedAt  uint64
}

type snapshotGroup struct {
	GroupID     string
	DisplayName string
	Revision    uint64
	Generation  uint64
	Removed     bool
	RemovedAt   uint64
}

type snapshotMembership struct {
	GroupID string
	UserID  string
}

const snapshotMagic = "SCIM-PROVISION-LEDGER-v1"

// NewSCIMProvisionLedger builds an empty ledger with the given bounds.
func NewSCIMProvisionLedger(cfg Config) *SCIMProvisionLedger {
	return &SCIMProvisionLedger{
		cfg:           cfg,
		generation:    1,
		users:         make(map[string]*userEntry),
		externalIndex: make(map[string]string),
		groups:        make(map[string]*groupEntry),
		stats:         Stats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *SCIMProvisionLedger) Config() Config {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.cfg
}

// Configure replaces the bounds of the ledger. A degenerate configuration is
// rejected without changing the ledger or its existing records. A new bound
// below the current usage never evicts a record.
func (l *SCIMProvisionLedger) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = cfg
	return nil
}

// ProvisionUser installs one user at the current generation. Empty
// identifiers or names, a duplicate user identifier, an external identifier
// already mapped to another user and a full user table are rejected; a
// rejected provisioning changes nothing.
func (l *SCIMProvisionLedger) ProvisionUser(spec UserSpec) (UserRecord, error) {
	if !requiredString(spec.UserID) || !requiredString(spec.UserName) || !optionalString(spec.ExternalID) {
		return UserRecord{}, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if _, exists := l.users[spec.UserID]; exists {
		return UserRecord{}, ErrUserExists
	}
	if spec.ExternalID != "" {
		if _, exists := l.externalIndex[spec.ExternalID]; exists {
			return UserRecord{}, ErrExternalIDExists
		}
	}
	if l.stats.Users >= l.cfg.MaxUsers {
		return UserRecord{}, ErrUserCapacity
	}

	l.revision++
	entry := &userEntry{
		UserID:     spec.UserID,
		ExternalID: spec.ExternalID,
		UserName:   spec.UserName,
		Active:     spec.Active,
		Revision:   l.revision,
		Generation: l.generation,
	}
	l.users[spec.UserID] = entry
	if spec.ExternalID != "" {
		l.externalIndex[spec.ExternalID] = spec.UserID
	}
	l.stats.Users++
	if spec.Active {
		l.stats.Active++
	}
	l.stats.Provisioned++
	l.stats.Revision = l.revision
	return l.userRecordLocked(entry), nil
}

// UpdateUser replaces the visible fields of one live user and advances the
// revision. An empty identifier or name, an unknown user and an external
// identifier already mapped to another user are rejected.
func (l *SCIMProvisionLedger) UpdateUser(spec UserSpec) (UserRecord, error) {
	if !requiredString(spec.UserID) || !requiredString(spec.UserName) || !optionalString(spec.ExternalID) {
		return UserRecord{}, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	entry := l.users[spec.UserID]
	if entry == nil || entry.Removed {
		return UserRecord{}, ErrUserNotFound
	}
	if spec.ExternalID != "" {
		if mapped, exists := l.externalIndex[spec.ExternalID]; exists && mapped != spec.UserID {
			return UserRecord{}, ErrExternalIDExists
		}
	}

	l.revision++
	oldExternalID := entry.ExternalID
	if oldExternalID != "" && oldExternalID != spec.ExternalID {
		delete(l.externalIndex, oldExternalID)
	}
	if spec.ExternalID != "" {
		l.externalIndex[spec.ExternalID] = spec.UserID
	}
	if entry.Active != spec.Active {
		if spec.Active {
			l.stats.Active++
		} else {
			l.stats.Active--
		}
	}
	entry.ExternalID = spec.ExternalID
	entry.UserName = spec.UserName
	entry.Active = spec.Active
	entry.Revision = l.revision
	l.stats.Updated++
	l.stats.Revision = l.revision
	return l.userRecordLocked(entry), nil
}

// SetUserActive turns one live user on or off. Setting the value the user
// already has is a no-op and does not advance the revision. Unknown users are
// rejected.
func (l *SCIMProvisionLedger) SetUserActive(userID string, active bool) (UserRecord, error) {
	if !requiredString(userID) {
		return UserRecord{}, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	entry := l.users[userID]
	if entry == nil || entry.Removed {
		return UserRecord{}, ErrUserNotFound
	}
	if entry.Active == active {
		return l.userRecordLocked(entry), nil
	}

	l.revision++
	entry.Active = active
	entry.Revision = l.revision
	if active {
		l.stats.Active++
	} else {
		l.stats.Active--
	}
	l.stats.Updated++
	l.stats.Revision = l.revision
	return l.userRecordLocked(entry), nil
}

// RemoveUser marks one live user as removed, drops every membership it held,
// updates the affected group member counts and releases its external
// identifier. The user stays as a tombstone until its retention window is
// exhausted. Unknown and already removed users are rejected.
func (l *SCIMProvisionLedger) RemoveUser(userID string) error {
	if !requiredString(userID) {
		return ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	entry := l.users[userID]
	if entry == nil || entry.Removed {
		return ErrUserNotFound
	}

	l.revision++
	removedMemberships := 0
	for _, group := range entry.Groups {
		if group == nil {
			continue
		}
		var removed bool
		group.Members, removed = removeUserRef(group.Members, entry)
		if removed {
			removedMemberships++
			if len(group.Members) == 0 {
				group.Members = nil
			}
		}
		if !group.Removed {
			group.Revision = l.revision
		}
	}
	entry.Groups = nil
	if entry.ExternalID != "" {
		if mapped, exists := l.externalIndex[entry.ExternalID]; exists && mapped == userID {
			delete(l.externalIndex, entry.ExternalID)
		}
		entry.ExternalID = ""
	}
	if entry.Active {
		l.stats.Active--
	}
	entry.Removed = true
	entry.RemovedAt = l.generation
	entry.Revision = l.revision
	l.stats.Users--
	l.stats.RemovedUsers++
	l.stats.Memberships -= removedMemberships
	l.stats.RemovedMembers += uint64(removedMemberships)
	l.stats.Revision = l.revision
	return nil
}

// User reports one live user without exposing the private record.
func (l *SCIMProvisionLedger) User(userID string) (UserRecord, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	entry := l.users[userID]
	if entry == nil || entry.Removed {
		return UserRecord{}, false
	}
	return l.userRecordLocked(entry), true
}

// UserByExternalID reports the live user mapped to one external identifier.
func (l *SCIMProvisionLedger) UserByExternalID(externalID string) (UserRecord, bool) {
	if externalID == "" {
		return UserRecord{}, false
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	userID, exists := l.externalIndex[externalID]
	if !exists {
		return UserRecord{}, false
	}
	entry := l.users[userID]
	if entry == nil || entry.Removed {
		return UserRecord{}, false
	}
	return l.userRecordLocked(entry), true
}

// Users reports every live user ordered by identifier.
func (l *SCIMProvisionLedger) Users() []UserRecord {
	l.mu.RLock()
	records := make([]UserRecord, 0, l.stats.Users)
	for _, entry := range l.users {
		if !entry.Removed {
			records = append(records, l.userRecordLocked(entry))
		}
	}
	l.mu.RUnlock()
	sort.Slice(records, func(i, j int) bool { return records[i].UserID < records[j].UserID })
	return records
}

// UserCount reports how many live users the ledger holds.
func (l *SCIMProvisionLedger) UserCount() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stats.Users
}

// ActiveCount reports how many live users are active.
func (l *SCIMProvisionLedger) ActiveCount() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stats.Active
}

// CreateGroup installs one group at the current generation. Empty
// identifiers or display names, a duplicate group identifier and a full group
// table are rejected.
func (l *SCIMProvisionLedger) CreateGroup(spec GroupSpec) (GroupRecord, error) {
	if !requiredString(spec.GroupID) || !requiredString(spec.DisplayName) {
		return GroupRecord{}, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if _, exists := l.groups[spec.GroupID]; exists {
		return GroupRecord{}, ErrGroupExists
	}
	if l.stats.Groups >= l.cfg.MaxGroups {
		return GroupRecord{}, ErrGroupCapacity
	}

	l.revision++
	entry := &groupEntry{
		GroupID:     spec.GroupID,
		DisplayName: spec.DisplayName,
		Revision:    l.revision,
		Generation:  l.generation,
	}
	l.groups[spec.GroupID] = entry
	l.stats.Groups++
	l.stats.CreatedGroups++
	l.stats.Revision = l.revision
	return l.groupRecordLocked(entry), nil
}

// RenameGroup replaces the display name of one live group and advances the
// revision. An empty name, an unknown group and an already removed group are
// rejected.
func (l *SCIMProvisionLedger) RenameGroup(groupID, displayName string) (GroupRecord, error) {
	if !requiredString(groupID) || !requiredString(displayName) {
		return GroupRecord{}, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	entry := l.groups[groupID]
	if entry == nil || entry.Removed {
		return GroupRecord{}, ErrGroupNotFound
	}

	l.revision++
	entry.DisplayName = displayName
	entry.Revision = l.revision
	l.stats.Updated++
	l.stats.Revision = l.revision
	return l.groupRecordLocked(entry), nil
}

// RemoveGroup marks one live group as removed, drops every membership it
// held and releases its slot. The group stays as a tombstone until its
// retention window is exhausted. Unknown and already removed groups are
// rejected.
func (l *SCIMProvisionLedger) RemoveGroup(groupID string) error {
	if !requiredString(groupID) {
		return ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	entry := l.groups[groupID]
	if entry == nil || entry.Removed {
		return ErrGroupNotFound
	}

	l.revision++
	removedMemberships := 0
	for _, user := range entry.Members {
		var removed bool
		user.Groups, removed = removeGroupRef(user.Groups, entry)
		if removed {
			removedMemberships++
			if len(user.Groups) == 0 {
				user.Groups = nil
			}
		}
	}
	entry.Members = nil
	entry.Removed = true
	entry.RemovedAt = l.generation
	entry.Revision = l.revision
	l.stats.Groups--
	l.stats.RemovedGroups++
	l.stats.Memberships -= removedMemberships
	l.stats.RemovedMembers += uint64(removedMemberships)
	l.stats.Revision = l.revision
	return nil
}

// AddMember attaches one live user to one live group at the current
// generation. Empty identifiers, an unknown user or group, a duplicate
// membership, a full membership table and the per-user group limit are
// rejected.
func (l *SCIMProvisionLedger) AddMember(groupID, userID string) (GroupRecord, error) {
	if !requiredString(groupID) || !requiredString(userID) {
		return GroupRecord{}, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	group := l.groups[groupID]
	if group == nil || group.Removed {
		return GroupRecord{}, ErrGroupNotFound
	}
	user := l.users[userID]
	if user == nil || user.Removed {
		return GroupRecord{}, ErrUserNotFound
	}
	if containsGroup(user.Groups, group) {
		return GroupRecord{}, ErrMembershipExists
	}
	if l.stats.Memberships >= l.cfg.MaxMemberships {
		return GroupRecord{}, ErrMembershipCapacity
	}
	if len(user.Groups) >= l.cfg.MaxGroupsPerUser {
		return GroupRecord{}, ErrMembershipLimit
	}

	l.revision++
	group.Members = append(group.Members, user)
	user.Groups = append(user.Groups, group)
	group.Revision = l.revision
	l.stats.AddedMembers++
	l.stats.Memberships++
	l.stats.Revision = l.revision
	return l.groupRecordLocked(group), nil
}

// RemoveMember drops one live membership and advances the revision. Unknown
// memberships are rejected.
func (l *SCIMProvisionLedger) RemoveMember(groupID, userID string) error {
	if !requiredString(groupID) || !requiredString(userID) {
		return ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	group := l.groups[groupID]
	if group == nil || group.Removed {
		return ErrMembershipNotFound
	}
	user := l.users[userID]
	if user == nil || user.Removed || !containsGroup(user.Groups, group) {
		return ErrMembershipNotFound
	}

	l.revision++
	group.Members, _ = removeUserRef(group.Members, user)
	if len(group.Members) == 0 {
		group.Members = nil
	}
	group.Revision = l.revision
	user.Groups, _ = removeGroupRef(user.Groups, group)
	if len(user.Groups) == 0 {
		user.Groups = nil
	}
	l.stats.Memberships--
	l.stats.RemovedMembers++
	l.stats.Revision = l.revision
	return nil
}

// Group reports one live group without exposing the private record.
func (l *SCIMProvisionLedger) Group(groupID string) (GroupRecord, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	entry := l.groups[groupID]
	if entry == nil || entry.Removed {
		return GroupRecord{}, false
	}
	return l.groupRecordLocked(entry), true
}

// Groups reports every live group ordered by identifier.
func (l *SCIMProvisionLedger) Groups() []GroupRecord {
	l.mu.RLock()
	records := make([]GroupRecord, 0, l.stats.Groups)
	for _, entry := range l.groups {
		if !entry.Removed {
			records = append(records, l.groupRecordLocked(entry))
		}
	}
	l.mu.RUnlock()
	sort.Slice(records, func(i, j int) bool { return records[i].GroupID < records[j].GroupID })
	return records
}

// GroupsOf reports the live groups one user belongs to ordered by group
// identifier.
func (l *SCIMProvisionLedger) GroupsOf(userID string) []GroupRecord {
	l.mu.RLock()
	user := l.users[userID]
	if user == nil || user.Removed || len(user.Groups) == 0 {
		l.mu.RUnlock()
		return nil
	}
	records := make([]GroupRecord, 0, len(user.Groups))
	for _, group := range user.Groups {
		if group != nil && !group.Removed {
			records = append(records, l.groupRecordLocked(group))
		}
	}
	l.mu.RUnlock()
	sort.Slice(records, func(i, j int) bool { return records[i].GroupID < records[j].GroupID })
	return records
}

// GroupCount reports how many live groups the ledger holds.
func (l *SCIMProvisionLedger) GroupCount() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stats.Groups
}

// MembershipCount reports how many live memberships the ledger holds.
func (l *SCIMProvisionLedger) MembershipCount() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stats.Memberships
}

// HasMember reports whether one live membership exists.
func (l *SCIMProvisionLedger) HasMember(groupID, userID string) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	group := l.groups[groupID]
	if group == nil || group.Removed {
		return false
	}
	user := l.users[userID]
	return user != nil && !user.Removed && containsGroup(user.Groups, group)
}

// RotateGeneration advances the ledger generation and returns the new value.
func (l *SCIMProvisionLedger) RotateGeneration() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.generation++
	l.stats.Generation = l.generation
	return l.generation
}

// Generation returns the current ledger generation.
func (l *SCIMProvisionLedger) Generation() uint64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.generation
}

// Revision returns the ledger wide revision that records are stamped with.
func (l *SCIMProvisionLedger) Revision() uint64 {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.revision
}

// Compact reclaims user and group tombstones whose retention window is
// exhausted and rebuilds the membership indexes from the live records.
// Records inside their window must not be touched.
func (l *SCIMProvisionLedger) Compact() (CompactReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	reclaimedUsers := 0
	for userID, user := range l.users {
		if user.Removed && retentionExpired(l.generation, user.RemovedAt, l.cfg.UserRetention) {
			delete(l.users, userID)
			reclaimedUsers++
		}
	}
	reclaimedGroups := 0
	for groupID, group := range l.groups {
		if group.Removed && retentionExpired(l.generation, group.RemovedAt, l.cfg.GroupRetention) {
			delete(l.groups, groupID)
			reclaimedGroups++
		}
	}

	for _, user := range l.users {
		if !user.Removed {
			user.Groups = nil
		}
	}
	memberships := 0
	for _, group := range l.groups {
		if group.Removed {
			continue
		}
		if len(group.Members) == 0 {
			group.Members = nil
			continue
		}
		members := group.Members[:0]
		for _, user := range group.Members {
			if user == nil || user.Removed {
				continue
			}
			members = append(members, user)
			user.Groups = append(user.Groups, group)
			memberships++
		}
		for i := len(members); i < len(group.Members); i++ {
			group.Members[i] = nil
		}
		group.Members = members
		if len(group.Members) == 0 {
			group.Members = nil
		}
	}

	l.stats.ReclaimedUsers += uint64(reclaimedUsers)
	l.stats.ReclaimedGroups += uint64(reclaimedGroups)
	l.stats.Compactions++
	l.stats.Memberships = memberships
	l.stats.Generation = l.generation
	l.stats.Revision = l.revision
	l.recountLocked()

	report := CompactReport{
		ReclaimedUsers:  reclaimedUsers,
		ReclaimedGroups: reclaimedGroups,
		RemainingUsers:  l.stats.Users,
		RemainingGroups: l.stats.Groups,
		Generation:      l.generation,
	}
	l.lastCompaction = report
	return report, nil
}

// LastCompaction reports the outcome of the latest compaction pass.
func (l *SCIMProvisionLedger) LastCompaction() CompactReport {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.lastCompaction
}

// Stats reports the counters of the ledger.
func (l *SCIMProvisionLedger) Stats() Stats {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.stats
}

// Snapshot exports the whole ledger as opaque bytes.
func (l *SCIMProvisionLedger) Snapshot() ([]byte, error) {
	l.mu.RLock()
	snapshot := provisionSnapshot{
		Config:         l.cfg,
		Generation:     l.generation,
		Revision:       l.revision,
		Users:          make([]snapshotUser, 0, len(l.users)),
		Groups:         make([]snapshotGroup, 0, len(l.groups)),
		Stats:          l.stats,
		LastCompaction: l.lastCompaction,
	}
	for _, user := range l.users {
		snapshot.Users = append(snapshot.Users, snapshotUser{
			UserID:     user.UserID,
			ExternalID: user.ExternalID,
			UserName:   user.UserName,
			Active:     user.Active,
			Revision:   user.Revision,
			Generation: user.Generation,
			Removed:    user.Removed,
			RemovedAt:  user.RemovedAt,
		})
	}
	for _, group := range l.groups {
		snapshot.Groups = append(snapshot.Groups, snapshotGroup{
			GroupID:     group.GroupID,
			DisplayName: group.DisplayName,
			Revision:    group.Revision,
			Generation:  group.Generation,
			Removed:     group.Removed,
			RemovedAt:   group.RemovedAt,
		})
		if !group.Removed {
			for _, user := range group.Members {
				if user != nil && !user.Removed {
					snapshot.Memberships = append(snapshot.Memberships, snapshotMembership{
						GroupID: group.GroupID,
						UserID:  user.UserID,
					})
				}
			}
		}
	}
	l.mu.RUnlock()

	sort.Slice(snapshot.Users, func(i, j int) bool { return snapshot.Users[i].UserID < snapshot.Users[j].UserID })
	sort.Slice(snapshot.Groups, func(i, j int) bool { return snapshot.Groups[i].GroupID < snapshot.Groups[j].GroupID })
	sort.Slice(snapshot.Memberships, func(i, j int) bool {
		if snapshot.Memberships[i].GroupID == snapshot.Memberships[j].GroupID {
			return snapshot.Memberships[i].UserID < snapshot.Memberships[j].UserID
		}
		return snapshot.Memberships[i].GroupID < snapshot.Memberships[j].GroupID
	})

	var payload bytes.Buffer
	if err := gob.NewEncoder(&payload).Encode(&snapshot); err != nil {
		return nil, err
	}
	body := payload.Bytes()
	headerLength := len(snapshotMagic) + 8
	data := make([]byte, headerLength+len(body))
	copy(data, snapshotMagic)
	binary.BigEndian.PutUint32(data[len(snapshotMagic):], uint32(len(body)))
	binary.BigEndian.PutUint32(data[len(snapshotMagic)+4:], crc32.ChecksumIEEE(body))
	copy(data[headerLength:], body)
	return data, nil
}

// Restore replaces the whole ledger with an opaque snapshot. A malformed,
// truncated or empty snapshot is rejected as a whole; the current users,
// groups, memberships, revision, generation and counters stay untouched.
func (l *SCIMProvisionLedger) Restore(data []byte) error {
	snapshot, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	if !validConfig(snapshot.Config) || snapshot.Generation == 0 {
		return ErrBadSnapshot
	}

	users := make(map[string]*userEntry, len(snapshot.Users))
	externalIndex := make(map[string]string)
	liveUsers := 0
	activeUsers := 0
	for _, snapshotUser := range snapshot.Users {
		if !requiredString(snapshotUser.UserID) || !requiredString(snapshotUser.UserName) || !optionalString(snapshotUser.ExternalID) {
			return ErrBadSnapshot
		}
		if _, exists := users[snapshotUser.UserID]; exists {
			return ErrBadSnapshot
		}
		if snapshotUser.Generation == 0 || snapshotUser.Generation > snapshot.Generation {
			return ErrBadSnapshot
		}
		if snapshotUser.Revision > snapshot.Revision {
			return ErrBadSnapshot
		}
		if snapshotUser.Removed {
			if snapshotUser.RemovedAt == 0 || snapshotUser.RemovedAt > snapshot.Generation {
				return ErrBadSnapshot
			}
		} else {
			liveUsers++
			if snapshotUser.Active {
				activeUsers++
			}
			if snapshotUser.ExternalID != "" {
				if _, exists := externalIndex[snapshotUser.ExternalID]; exists {
					return ErrBadSnapshot
				}
				externalIndex[snapshotUser.ExternalID] = snapshotUser.UserID
			}
		}
		users[snapshotUser.UserID] = &userEntry{
			UserID:     snapshotUser.UserID,
			ExternalID: snapshotUser.ExternalID,
			UserName:   snapshotUser.UserName,
			Active:     snapshotUser.Active,
			Revision:   snapshotUser.Revision,
			Generation: snapshotUser.Generation,
			Removed:    snapshotUser.Removed,
			RemovedAt:  snapshotUser.RemovedAt,
		}
	}

	groups := make(map[string]*groupEntry, len(snapshot.Groups))
	liveGroups := 0
	for _, snapshotGroup := range snapshot.Groups {
		if !requiredString(snapshotGroup.GroupID) || !requiredString(snapshotGroup.DisplayName) {
			return ErrBadSnapshot
		}
		if _, exists := groups[snapshotGroup.GroupID]; exists {
			return ErrBadSnapshot
		}
		if snapshotGroup.Generation == 0 || snapshotGroup.Generation > snapshot.Generation {
			return ErrBadSnapshot
		}
		if snapshotGroup.Revision > snapshot.Revision {
			return ErrBadSnapshot
		}
		if snapshotGroup.Removed {
			if snapshotGroup.RemovedAt == 0 || snapshotGroup.RemovedAt > snapshot.Generation {
				return ErrBadSnapshot
			}
		} else {
			liveGroups++
		}
		groups[snapshotGroup.GroupID] = &groupEntry{
			GroupID:     snapshotGroup.GroupID,
			DisplayName: snapshotGroup.DisplayName,
			Revision:    snapshotGroup.Revision,
			Generation:  snapshotGroup.Generation,
			Removed:     snapshotGroup.Removed,
			RemovedAt:   snapshotGroup.RemovedAt,
		}
	}

	sort.Slice(snapshot.Memberships, func(i, j int) bool {
		if snapshot.Memberships[i].GroupID == snapshot.Memberships[j].GroupID {
			return snapshot.Memberships[i].UserID < snapshot.Memberships[j].UserID
		}
		return snapshot.Memberships[i].GroupID < snapshot.Memberships[j].GroupID
	})
	memberships := 0
	for index, membership := range snapshot.Memberships {
		if !requiredString(membership.GroupID) || !requiredString(membership.UserID) {
			return ErrBadSnapshot
		}
		if index > 0 && membership == snapshot.Memberships[index-1] {
			return ErrBadSnapshot
		}
		group := groups[membership.GroupID]
		user := users[membership.UserID]
		if group == nil || group.Removed || user == nil || user.Removed {
			return ErrBadSnapshot
		}
		group.Members = append(group.Members, user)
		user.Groups = append(user.Groups, group)
		memberships++
	}

	stats := snapshot.Stats
	stats.Users = liveUsers
	stats.Active = activeUsers
	stats.Groups = liveGroups
	stats.Memberships = memberships
	stats.Generation = snapshot.Generation
	stats.Revision = snapshot.Revision

	l.mu.Lock()
	l.cfg = snapshot.Config
	l.generation = snapshot.Generation
	l.revision = snapshot.Revision
	l.users = users
	l.externalIndex = externalIndex
	l.groups = groups
	l.stats = stats
	l.lastCompaction = snapshot.LastCompaction
	l.mu.Unlock()
	return nil
}

func decodeSnapshot(data []byte) (provisionSnapshot, error) {
	var snapshot provisionSnapshot
	headerLength := len(snapshotMagic) + 8
	if len(data) < headerLength || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return snapshot, ErrBadSnapshot
	}
	payloadLength := uint64(binary.BigEndian.Uint32(data[len(snapshotMagic) : len(snapshotMagic)+4]))
	if payloadLength == 0 || uint64(len(data)-headerLength) != payloadLength {
		return snapshot, ErrBadSnapshot
	}
	payload := data[headerLength:]
	if crc32.ChecksumIEEE(payload) != binary.BigEndian.Uint32(data[len(snapshotMagic)+4:headerLength]) {
		return snapshot, ErrBadSnapshot
	}
	decoder := gob.NewDecoder(bytes.NewReader(payload))
	if err := decoder.Decode(&snapshot); err != nil {
		return snapshot, ErrBadSnapshot
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return snapshot, ErrBadSnapshot
	}
	return snapshot, nil
}

func (l *SCIMProvisionLedger) userRecordLocked(entry *userEntry) UserRecord {
	return UserRecord{
		UserID:     entry.UserID,
		ExternalID: entry.ExternalID,
		UserName:   entry.UserName,
		Active:     entry.Active,
		GroupCount: len(entry.Groups),
		Revision:   entry.Revision,
		Generation: entry.Generation,
	}
}

func (l *SCIMProvisionLedger) groupRecordLocked(entry *groupEntry) GroupRecord {
	return GroupRecord{
		GroupID:     entry.GroupID,
		DisplayName: entry.DisplayName,
		MemberCount: len(entry.Members),
		Revision:    entry.Revision,
		Generation:  entry.Generation,
	}
}

func (l *SCIMProvisionLedger) recountLocked() {
	users := 0
	active := 0
	for _, user := range l.users {
		if !user.Removed {
			users++
			if user.Active {
				active++
			}
		}
	}
	groups := 0
	memberships := 0
	for _, group := range l.groups {
		if !group.Removed {
			groups++
			memberships += len(group.Members)
		}
	}
	l.stats.Users = users
	l.stats.Active = active
	l.stats.Groups = groups
	l.stats.Memberships = memberships
}

func containsGroup(groups []*groupEntry, target *groupEntry) bool {
	for _, group := range groups {
		if group == target {
			return true
		}
	}
	return false
}

func removeGroupRef(groups []*groupEntry, target *groupEntry) ([]*groupEntry, bool) {
	for index, group := range groups {
		if group != target {
			continue
		}
		last := len(groups) - 1
		groups[index] = groups[last]
		groups[last] = nil
		groups = groups[:last]
		if len(groups) == 0 {
			return nil, true
		}
		return groups, true
	}
	return groups, false
}

func removeUserRef(users []*userEntry, target *userEntry) ([]*userEntry, bool) {
	for index, user := range users {
		if user != target {
			continue
		}
		last := len(users) - 1
		users[index] = users[last]
		users[last] = nil
		users = users[:last]
		if len(users) == 0 {
			return nil, true
		}
		return users, true
	}
	return users, false
}

func retentionExpired(generation, removedAt, retention uint64) bool {
	return generation > removedAt && generation-removedAt > retention
}

func requiredString(value string) bool {
	return strings.TrimSpace(value) != ""
}

func optionalString(value string) bool {
	return value == "" || requiredString(value)
}

// validConfig reports whether the bounds are usable.
func validConfig(cfg Config) bool {
	return cfg.MaxUsers > 0 &&
		cfg.MaxGroups > 0 &&
		cfg.MaxMemberships > 0 &&
		cfg.MaxGroupsPerUser > 0 &&
		cfg.UserRetention > 0 &&
		cfg.GroupRetention > 0
}
