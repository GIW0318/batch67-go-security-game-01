package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the conditional object store.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrObjectNotFound  = errors.New("object not found")
	ErrObjectExists    = errors.New("object already exists")
	ErrVersionMismatch = errors.New("expected version does not match")
	ErrObjectDeleted   = errors.New("object is deleted")
	ErrObjectCap       = errors.New("object capacity exhausted")
	ErrVersionCap      = errors.New("version chain capacity exhausted")
	ErrByteCap         = errors.New("live object byte capacity exhausted")
	ErrSealed          = errors.New("store is sealed")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Object states kept by the store.
const (
	ObjectActive  = "active"
	ObjectDeleted = "deleted"
)

// ConditionalConfig bounds one store.
type ConditionalConfig struct {
	MaxObjects  int
	MaxVersions int
	MaxBytes    int64
}

// Object is the current view of one object.
type Object struct {
	Key     string
	Version int
	Bytes   int64
	ETag    string
	State   string
}

// WriteResult describes one accepted conditional write.
type WriteResult struct {
	Key      string
	Version  int
	Previous int
	Created  bool
	Deleted  bool
}

// Version is one retained version of an object.
type Version struct {
	Key     string
	Version int
	Bytes   int64
	ETag    string
}

// ConditionalStats counts the activity of one store.
type ConditionalStats struct {
	Objects    int
	Active     int
	Deleted    int
	Versions   int
	Writes     int
	Deletes    int
	Conflicts  int
	Rejections int
}

// ConditionalStore applies compare-and-swap writes against per-object version
// chains.
type ConditionalStore struct {
	cfg      ConditionalConfig
	mu       sync.Mutex
	seq      uint64
	gen      uint64
	objects  map[string]*Object
	versions map[string][]Version
	stats    ConditionalStats
	sealed   bool
}

// NewConditionalStore builds an empty store with the given bounds.
func NewConditionalStore(cfg ConditionalConfig) *ConditionalStore {
	return &ConditionalStore{
		cfg:      cfg,
		objects:  make(map[string]*Object),
		versions: make(map[string][]Version),
	}
}

// Configure replaces the bounds of the store.
func (s *ConditionalStore) Configure(cfg ConditionalConfig) error {
	return errNotImplemented
}

// Config returns the bounds the store was built with.
func (s *ConditionalStore) Config() ConditionalConfig {
	return s.cfg
}

// Create writes the first version of one object.
func (s *ConditionalStore) Create(key, payload, etag string) (WriteResult, error) {
	return WriteResult{}, errNotImplemented
}

// Put replaces one object only when expectedVersion equals its current
// version.
func (s *ConditionalStore) Put(key string, expectedVersion int, payload, etag string) (WriteResult, error) {
	return WriteResult{}, errNotImplemented
}

// Delete marks one object deleted only when expectedVersion matches.
func (s *ConditionalStore) Delete(key string, expectedVersion int) (WriteResult, error) {
	return WriteResult{}, errNotImplemented
}

// Get returns the current view of one live object.
func (s *ConditionalStore) Get(key string) (Object, bool) {
	return Object{}, false
}

// Head reports the current version of one object.
func (s *ConditionalStore) Head(key string) int {
	return 0
}

// ETag reports the etag of the current version.
func (s *ConditionalStore) ETag(key string) string {
	return ""
}

// VersionAt returns one retained version of an object.
func (s *ConditionalStore) VersionAt(key string, version int) (Version, bool) {
	return Version{}, false
}

// Versions returns every retained version in ascending order.
func (s *ConditionalStore) Versions(key string) []Version {
	return nil
}

// ObjectCount reports how many objects ever created remain registered.
func (s *ConditionalStore) ObjectCount() int {
	return 0
}

// ActiveCount reports how many objects are not deleted.
func (s *ConditionalStore) ActiveCount() int {
	return 0
}

// Stats reports the counters of the store.
func (s *ConditionalStore) Stats() ConditionalStats {
	return ConditionalStats{}
}

// Snapshot exports the objects, version chains and counters.
func (s *ConditionalStore) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole store state with a snapshot.
func (s *ConditionalStore) Restore(data []byte) error {
	return errNotImplemented
}

// SetMaxVersions replaces the per-object version chain limit.
func (s *ConditionalStore) SetMaxVersions(n int) error {
	return errNotImplemented
}

// SetMaxBytes replaces the live byte capacity.
func (s *ConditionalStore) SetMaxBytes(n int64) error {
	return errNotImplemented
}

// SetMaxObjects replaces the object capacity.
func (s *ConditionalStore) SetMaxObjects(n int) error {
	return errNotImplemented
}

// Seal stops the store from accepting new writes.
func (s *ConditionalStore) Seal() error {
	return errNotImplemented
}

// Sealed reports whether the store has been sealed.
func (s *ConditionalStore) Sealed() bool {
	return false
}

// Generation reports the snapshot generation.
func (s *ConditionalStore) Generation() uint64 {
	return 0
}

// Audit returns a stable copy of every object.
func (s *ConditionalStore) Audit() []Object {
	return nil
}

// conditionalSnapshot is the serialized form written by Snapshot.
type conditionalSnapshot struct {
	Config   ConditionalConfig
	Seq      uint64
	Gen      uint64
	Objects  []Object
	Versions map[string][]Version
	Stats    ConditionalStats
	Sealed   bool
}

// marshalConditionalSnapshot encodes a snapshot.
func marshalConditionalSnapshot(snap conditionalSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validConditionalConfig reports whether the bounds are usable.
func validConditionalConfig(cfg ConditionalConfig) bool {
	return cfg.MaxObjects > 0 && cfg.MaxVersions > 0 && cfg.MaxBytes > 0
}
