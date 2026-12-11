package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the provisioning map.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrUserNameTaken     = errors.New("user name already maps to another external id")
	ErrUserNotFound      = errors.New("user not found")
	ErrUserDeprovisioned = errors.New("user already deprovisioned")
	ErrStaleVersion      = errors.New("version is not newer than the stored one")
	ErrUserCap           = errors.New("user capacity exhausted")
	ErrGroupExists       = errors.New("group already exists")
	ErrGroupNotFound     = errors.New("group not found")
	ErrGroupCap          = errors.New("group capacity exhausted")
	ErrMemberExists      = errors.New("member already belongs to the group")
	ErrMemberNotFound    = errors.New("member not found in the group")
	ErrMemberCap         = errors.New("group member capacity exhausted")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// User and group states kept by the map.
const (
	SCIMUserActive        = "active"
	SCIMUserDeprovisioned = "deprovisioned"
	SCIMGroupActive       = "active"
)

// ProvisionConfig bounds one provisioning map.
type ProvisionConfig struct {
	MaxUsers           int
	MaxGroups          int
	MaxMembersPerGroup int
	MaxComparisons     int
}

// ProvisionedUser is one user synchronized from an external directory.
type ProvisionedUser struct {
	ExternalID string
	UserName   string
	Version    uint64
	State      string
}

// ProvisionGroup is one synchronized group.
type ProvisionGroup struct {
	ID      string
	Version uint64
	Members int
	State   string
}

// ProvisionStats counts the activity of one map.
type ProvisionStats struct {
	Users         int
	ActiveUsers   int
	Deprovisioned int
	Groups        int
	Memberships   int
	Conflicts     int
	StaleRejects  int
	Rejected      int
	Comparisons   int
}

// ProvisionMap tracks external identity mappings, group membership and the
// tombstones left by deprovisioned users.
type ProvisionMap struct {
	cfg        ProvisionConfig
	mu         sync.Mutex
	gen        uint64
	users      map[string]*userEntry
	byName     map[string]string
	groups     map[string]*ProvisionGroup
	members    map[string]map[string]bool
	userGroups map[string]map[string]bool
	stats      ProvisionStats
}

// userEntry is one provisioned user and the state that is not part of its
// public view.
type userEntry struct {
	user ProvisionedUser
}

// NewProvisionMap builds an empty map with the given bounds.
func NewProvisionMap(cfg ProvisionConfig) *ProvisionMap {
	return &ProvisionMap{
		cfg:        cfg,
		users:      make(map[string]*userEntry),
		byName:     make(map[string]string),
		groups:     make(map[string]*ProvisionGroup),
		members:    make(map[string]map[string]bool),
		userGroups: make(map[string]map[string]bool),
	}
}

// Configure replaces the bounds of the map.
func (m *ProvisionMap) Configure(cfg ProvisionConfig) error {
	return errNotImplemented
}

// Config returns the bounds the map was built with.
func (m *ProvisionMap) Config() ProvisionConfig {
	return m.cfg
}

// UpsertUser creates or advances one external identity mapping.
func (m *ProvisionMap) UpsertUser(externalID, userName string, version uint64) (ProvisionedUser, error) {
	return ProvisionedUser{}, errNotImplemented
}

// DeprovisionUser marks one user as deprovisioned and removes its memberships.
func (m *ProvisionMap) DeprovisionUser(externalID string) (ProvisionedUser, error) {
	return ProvisionedUser{}, errNotImplemented
}

// ReactivateUser brings one deprovisioned user back into service.
func (m *ProvisionMap) ReactivateUser(externalID string) (ProvisionedUser, error) {
	return ProvisionedUser{}, errNotImplemented
}

// UserByExternalID returns the user mapped to one external identifier.
func (m *ProvisionMap) UserByExternalID(externalID string) (ProvisionedUser, bool) {
	return ProvisionedUser{}, false
}

// UserByName returns the user mapped to one user name.
func (m *ProvisionMap) UserByName(userName string) (ProvisionedUser, bool) {
	return ProvisionedUser{}, false
}

// CreateGroup records one synchronized group.
func (m *ProvisionMap) CreateGroup(groupID string) (ProvisionGroup, error) {
	return ProvisionGroup{}, errNotImplemented
}

// DeleteGroup removes one group and every membership in it.
func (m *ProvisionMap) DeleteGroup(groupID string) (int, error) {
	return 0, errNotImplemented
}

// AddMember adds one user to a group.
func (m *ProvisionMap) AddMember(groupID, externalID string) (ProvisionGroup, error) {
	return ProvisionGroup{}, errNotImplemented
}

// RemoveMember removes one user from a group.
func (m *ProvisionMap) RemoveMember(groupID, externalID string) (ProvisionGroup, error) {
	return ProvisionGroup{}, errNotImplemented
}

// GroupMembers lists the external identifiers in a group.
func (m *ProvisionMap) GroupMembers(groupID string) ([]string, error) {
	return nil, errNotImplemented
}

// GroupsOfUser lists the groups a user belongs to.
func (m *ProvisionMap) GroupsOfUser(externalID string) ([]string, error) {
	return nil, errNotImplemented
}

// GroupView returns the public view of one group.
func (m *ProvisionMap) GroupView(groupID string) (ProvisionGroup, bool) {
	return ProvisionGroup{}, false
}

// UserCount reports how many users are retained, including tombstones.
func (m *ProvisionMap) UserCount() int {
	return 0
}

// ActiveUserCount reports how many users are active.
func (m *ProvisionMap) ActiveUserCount() int {
	return 0
}

// MembershipCount reports how many group memberships are retained.
func (m *ProvisionMap) MembershipCount() int {
	return 0
}

// TombstoneCount reports how many deprovisioned users are retained.
func (m *ProvisionMap) TombstoneCount() int {
	return 0
}

// Generation reports how many synchronization generations the map accepted.
func (m *ProvisionMap) Generation() uint64 {
	return 0
}

// Stats reports the counters of the map.
func (m *ProvisionMap) Stats() ProvisionStats {
	return ProvisionStats{}
}

// Snapshot exports the users, groups, memberships and counters.
func (m *ProvisionMap) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole map state with a snapshot.
func (m *ProvisionMap) Restore(data []byte) error {
	return errNotImplemented
}

// provisionSnapshot is the serialized form written by Snapshot.
type provisionSnapshot struct {
	Config     ProvisionConfig
	Generation uint64
	Users      []ProvisionedUser
	Groups     []ProvisionGroup
	Members    map[string][]string
	UserGroups map[string][]string
	Stats      ProvisionStats
}

// marshalProvisionSnapshot encodes a snapshot.
func marshalProvisionSnapshot(snap provisionSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validProvisionConfig reports whether the bounds are usable.
func validProvisionConfig(cfg ProvisionConfig) bool {
	return cfg.MaxUsers > 0 && cfg.MaxGroups > 0 && cfg.MaxMembersPerGroup > 0 && cfg.MaxComparisons > 0
}
