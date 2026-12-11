package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the keyring quota ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrKeyringExists   = errors.New("keyring already exists")
	ErrKeyringNotFound = errors.New("keyring not found")
	ErrKeyringRemoved  = errors.New("keyring is removed")
	ErrKeyringNotEmpty = errors.New("keyring still has linked keys")
	ErrKeyExists       = errors.New("key already exists")
	ErrKeyNotFound     = errors.New("key not found")
	ErrKeyRevoked      = errors.New("key is revoked")
	ErrOwnerMismatch   = errors.New("key owner does not match the keyring owner")
	ErrAlreadyLinked   = errors.New("key already linked to the keyring")
	ErrNotLinked       = errors.New("key is not linked to the keyring")
	ErrLinkCap         = errors.New("key link capacity exhausted")
	ErrKeyCap          = errors.New("key capacity exhausted")
	ErrKeyringCap      = errors.New("keyring capacity exhausted")
	ErrByteQuota       = errors.New("user key byte quota exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Keyring and key states kept by the ledger.
const (
	KeyringActive  = "active"
	KeyringRemoved = "removed"
	KeyActive      = "active"
	KeyRevoked     = "revoked"
)

// QuotaConfig bounds one ledger.
type QuotaConfig struct {
	MaxKeyrings     int
	MaxKeys         int
	MaxBytesPerUser int64
	MaxLinksPerKey  int
	MaxComparisons  int
}

// Keyring is one named container of linked keys.
type Keyring struct {
	ID    string
	Owner string
	Keys  int
	Bytes int64
	State string
}

// Key is one stored key and its payload accounting.
type Key struct {
	ID    string
	Owner string
	Bytes int64
	State string
	Links int
}

// QuotaStats counts the activity of one ledger.
type QuotaStats struct {
	Keyrings    int
	Keys        int
	Links       int
	Bytes       int64
	Revoked     int
	Rejected    int
	Comparisons int
}

// KeyringQuotaLedger tracks keyrings, keys and the per-user byte quota that
// both structures share.
type KeyringQuotaLedger struct {
	cfg      QuotaConfig
	mu       sync.Mutex
	seq      uint64
	keyrings map[string]*keyringEntry
	keys     map[string]*Key
	links    map[string]map[string]bool
	quotas   map[string]int64
	stats    QuotaStats
}

// keyringEntry is one keyring and the state that is not part of its public
// view.
type keyringEntry struct {
	view Keyring
}

// NewKeyringQuotaLedger builds an empty ledger with the given bounds.
func NewKeyringQuotaLedger(cfg QuotaConfig) *KeyringQuotaLedger {
	return &KeyringQuotaLedger{
		cfg:      cfg,
		keyrings: make(map[string]*keyringEntry),
		keys:     make(map[string]*Key),
		links:    make(map[string]map[string]bool),
		quotas:   make(map[string]int64),
	}
}

// Configure replaces the bounds of the ledger.
func (l *KeyringQuotaLedger) Configure(cfg QuotaConfig) error {
	return errNotImplemented
}

// Config returns the bounds the ledger was built with.
func (l *KeyringQuotaLedger) Config() QuotaConfig {
	return l.cfg
}

// CreateKeyring registers one empty keyring.
func (l *KeyringQuotaLedger) CreateKeyring(id, owner string) (Keyring, error) {
	return Keyring{}, errNotImplemented
}

// KeyringView returns the public view of one keyring.
func (l *KeyringQuotaLedger) KeyringView(id string) (Keyring, bool) {
	return Keyring{}, false
}

// DeleteKeyring removes one empty keyring.
func (l *KeyringQuotaLedger) DeleteKeyring(id string) (Keyring, error) {
	return Keyring{}, errNotImplemented
}

// AddKey registers one key and charges its payload to the owner.
func (l *KeyringQuotaLedger) AddKey(id, owner string, payloadBytes int64) (Key, error) {
	return Key{}, errNotImplemented
}

// KeyView returns the public view of one key.
func (l *KeyringQuotaLedger) KeyView(id string) (Key, bool) {
	return Key{}, false
}

// LinkKey links one key into a keyring owned by the same user.
func (l *KeyringQuotaLedger) LinkKey(keyringID, keyID string) (Key, error) {
	return Key{}, errNotImplemented
}

// UnlinkKey removes one key from a keyring.
func (l *KeyringQuotaLedger) UnlinkKey(keyringID, keyID string) (Key, error) {
	return Key{}, errNotImplemented
}

// RevokeKey revokes one key and releases every link it holds.
func (l *KeyringQuotaLedger) RevokeKey(keyID string) (Key, error) {
	return Key{}, errNotImplemented
}

// KeyringKeys lists the keys linked to one keyring.
func (l *KeyringQuotaLedger) KeyringKeys(keyringID string) ([]Key, error) {
	return nil, errNotImplemented
}

// UserUsage reports the active key count and payload bytes of one owner.
func (l *KeyringQuotaLedger) UserUsage(owner string) (int, int64, error) {
	return 0, 0, errNotImplemented
}

// SetUserQuota replaces the byte quota of one owner.
func (l *KeyringQuotaLedger) SetUserQuota(owner string, bytes int64) error {
	return errNotImplemented
}

// UserQuota reports the byte quota of one owner.
func (l *KeyringQuotaLedger) UserQuota(owner string) (int64, error) {
	return 0, errNotImplemented
}

// PurgeUser removes every keyring and key of one owner and reports how many
// keys were removed.
func (l *KeyringQuotaLedger) PurgeUser(owner string) (int, error) {
	return 0, errNotImplemented
}

// KeyringCount reports how many keyrings are registered.
func (l *KeyringQuotaLedger) KeyringCount() int {
	return 0
}

// KeyCount reports how many keys are registered.
func (l *KeyringQuotaLedger) KeyCount() int {
	return 0
}

// LinkCount reports how many links are currently held.
func (l *KeyringQuotaLedger) LinkCount() int {
	return 0
}

// Revision reports how many changes the ledger has accepted.
func (l *KeyringQuotaLedger) Revision() uint64 {
	return 0
}

// Stats reports the counters of the ledger.
func (l *KeyringQuotaLedger) Stats() QuotaStats {
	return QuotaStats{}
}

// Snapshot exports the keyrings, keys, links, quotas and counters.
func (l *KeyringQuotaLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state with a snapshot.
func (l *KeyringQuotaLedger) Restore(data []byte) error {
	return errNotImplemented
}

// ledgerSnapshot is the serialized form written by Snapshot.
type ledgerSnapshot struct {
	Config   QuotaConfig
	Seq      uint64
	Keyrings []Keyring
	Keys     []Key
	Links    map[string][]string
	Quotas   map[string]int64
	Stats    QuotaStats
}

// marshalLedgerSnapshot encodes a snapshot.
func marshalLedgerSnapshot(snap ledgerSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validQuotaConfig reports whether the bounds are usable.
func validQuotaConfig(cfg QuotaConfig) bool {
	return cfg.MaxKeyrings > 0 && cfg.MaxKeys > 0 && cfg.MaxBytesPerUser > 0 &&
		cfg.MaxLinksPerKey > 0 && cfg.MaxComparisons > 0
}
