package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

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
	mu             sync.Mutex
	generation     uint64
	revision       uint64
	users          map[string]*userEntry
	externalIndex  map[string]string
	groups         map[string]*groupEntry
	memberships    map[membershipKey]*membershipEntry
	userGroups     map[string]map[string]bool
	groupMembers   map[string]map[string]bool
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
}

// membershipKey identifies one user to group membership.
type membershipKey struct {
	GroupID string
	UserID  string
}

// membershipEntry is the private record of one live membership.
type membershipEntry struct {
	GroupID    string
	UserID     string
	Revision   uint64
	Generation uint64
}

// provisionSnapshot is the serialized form written by Snapshot.
type provisionSnapshot struct {
	Config         Config
	Generation     uint64
	Revision       uint64
	Users          []userEntry
	Groups         []groupEntry
	Memberships    []membershipEntry
	Stats          Stats
	LastCompaction CompactReport
}

// NewSCIMProvisionLedger builds an empty ledger with the given bounds.
func NewSCIMProvisionLedger(cfg Config) *SCIMProvisionLedger {
	return &SCIMProvisionLedger{
		cfg:           cfg,
		generation:    1,
		users:         make(map[string]*userEntry),
		externalIndex: make(map[string]string),
		groups:        make(map[string]*groupEntry),
		memberships:   make(map[membershipKey]*membershipEntry),
		userGroups:    make(map[string]map[string]bool),
		groupMembers:  make(map[string]map[string]bool),
	}
}

// Config returns the bounds the ledger was built with.
func (l *SCIMProvisionLedger) Config() Config {
	return l.cfg
}

// Configure replaces the bounds of the ledger. A degenerate configuration is
// rejected without changing the ledger or its existing records. A new bound
// below the current usage never evicts a record.
func (l *SCIMProvisionLedger) Configure(cfg Config) error {
	return errNotImplemented
}

// ProvisionUser installs one user at the current generation. Empty
// identifiers or names, a duplicate user identifier, an external identifier
// already mapped to another user and a full user table are rejected; a
// rejected provisioning changes nothing.
func (l *SCIMProvisionLedger) ProvisionUser(spec UserSpec) (UserRecord, error) {
	return UserRecord{}, errNotImplemented
}

// UpdateUser replaces the visible fields of one live user and advances the
// revision. An empty identifier or name, an unknown user and an external
// identifier already mapped to another user are rejected.
func (l *SCIMProvisionLedger) UpdateUser(spec UserSpec) (UserRecord, error) {
	return UserRecord{}, errNotImplemented
}

// SetUserActive turns one live user on or off. Setting the value the user
// already has is a no-op and does not advance the revision. Unknown users are
// rejected.
func (l *SCIMProvisionLedger) SetUserActive(userID string, active bool) (UserRecord, error) {
	return UserRecord{}, errNotImplemented
}

// RemoveUser marks one live user as removed, drops every membership it held,
// updates the affected group member counts and releases its external
// identifier. The user stays as a tombstone until its retention window is
// exhausted. Unknown and already removed users are rejected.
func (l *SCIMProvisionLedger) RemoveUser(userID string) error {
	return errNotImplemented
}

// User reports one live user without exposing the private record.
func (l *SCIMProvisionLedger) User(userID string) (UserRecord, bool) {
	return UserRecord{}, false
}

// UserByExternalID reports the live user mapped to one external identifier.
func (l *SCIMProvisionLedger) UserByExternalID(externalID string) (UserRecord, bool) {
	return UserRecord{}, false
}

// Users reports every live user ordered by identifier.
func (l *SCIMProvisionLedger) Users() []UserRecord {
	return nil
}

// UserCount reports how many live users the ledger holds.
func (l *SCIMProvisionLedger) UserCount() int {
	return 0
}

// ActiveCount reports how many live users are active.
func (l *SCIMProvisionLedger) ActiveCount() int {
	return 0
}

// CreateGroup installs one group at the current generation. Empty
// identifiers or display names, a duplicate group identifier and a full group
// table are rejected.
func (l *SCIMProvisionLedger) CreateGroup(spec GroupSpec) (GroupRecord, error) {
	return GroupRecord{}, errNotImplemented
}

// RenameGroup replaces the display name of one live group and advances the
// revision. An empty name, an unknown group and an already removed group are
// rejected.
func (l *SCIMProvisionLedger) RenameGroup(groupID, displayName string) (GroupRecord, error) {
	return GroupRecord{}, errNotImplemented
}

// RemoveGroup marks one live group as removed, drops every membership it
// held and releases its slot. The group stays as a tombstone until its
// retention window is exhausted. Unknown and already removed groups are
// rejected.
func (l *SCIMProvisionLedger) RemoveGroup(groupID string) error {
	return errNotImplemented
}

// AddMember attaches one live user to one live group at the current
// generation. Empty identifiers, an unknown user or group, a duplicate
// membership, a full membership table and the per-user group limit are
// rejected.
func (l *SCIMProvisionLedger) AddMember(groupID, userID string) (GroupRecord, error) {
	return GroupRecord{}, errNotImplemented
}

// RemoveMember drops one live membership and advances the revision. Unknown
// memberships are rejected.
func (l *SCIMProvisionLedger) RemoveMember(groupID, userID string) error {
	return errNotImplemented
}

// Group reports one live group without exposing the private record.
func (l *SCIMProvisionLedger) Group(groupID string) (GroupRecord, bool) {
	return GroupRecord{}, false
}

// Groups reports every live group ordered by identifier.
func (l *SCIMProvisionLedger) Groups() []GroupRecord {
	return nil
}

// GroupsOf reports the live groups one user belongs to ordered by group
// identifier.
func (l *SCIMProvisionLedger) GroupsOf(userID string) []GroupRecord {
	return nil
}

// GroupCount reports how many live groups the ledger holds.
func (l *SCIMProvisionLedger) GroupCount() int {
	return 0
}

// MembershipCount reports how many live memberships the ledger holds.
func (l *SCIMProvisionLedger) MembershipCount() int {
	return 0
}

// HasMember reports whether one live membership exists.
func (l *SCIMProvisionLedger) HasMember(groupID, userID string) bool {
	return false
}

// RotateGeneration advances the ledger generation and returns the new value.
func (l *SCIMProvisionLedger) RotateGeneration() uint64 {
	return 0
}

// Generation returns the current ledger generation.
func (l *SCIMProvisionLedger) Generation() uint64 {
	return 0
}

// Revision returns the ledger wide revision that records are stamped with.
func (l *SCIMProvisionLedger) Revision() uint64 {
	return 0
}

// Compact reclaims user and group tombstones whose retention window is
// exhausted and rebuilds the membership indexes from the live records.
// Records inside their window must not be touched.
func (l *SCIMProvisionLedger) Compact() (CompactReport, error) {
	return CompactReport{}, errNotImplemented
}

// LastCompaction reports the outcome of the latest compaction pass.
func (l *SCIMProvisionLedger) LastCompaction() CompactReport {
	return CompactReport{}
}

// Stats reports the counters of the ledger.
func (l *SCIMProvisionLedger) Stats() Stats {
	return l.stats
}

// Snapshot exports the whole ledger as opaque bytes.
func (l *SCIMProvisionLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger with an opaque snapshot. A malformed,
// truncated or empty snapshot is rejected as a whole; the current users,
// groups, memberships, revision, generation and counters stay untouched.
func (l *SCIMProvisionLedger) Restore(data []byte) error {
	return errNotImplemented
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
