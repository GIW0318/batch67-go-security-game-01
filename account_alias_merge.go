package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the merge index.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrAccountExists    = errors.New("account already exists")
	ErrAccountNotFound  = errors.New("account not found")
	ErrAccountSuspended = errors.New("account suspended")
	ErrMergeSelf        = errors.New("cannot merge an account into itself")
	ErrMergeCycle       = errors.New("merge would create a cycle")
	ErrAlreadyMerged    = errors.New("account already merged")
	ErrMergeDepth       = errors.New("merge chain too deep")
	ErrAliasCap         = errors.New("merge alias capacity exhausted")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Account and alias states kept by the index.
const (
	AccountActive    = "active"
	AccountSuspended = "suspended"
	AliasActive      = "active"
)

// MergeConfig bounds one merge index.
type MergeConfig struct {
	MaxAccounts    int
	MaxAliases     int
	MaxMergeDepth  int
	MaxComparisons int
}

// Account is one local account.
type Account struct {
	ID    string
	State string
}

// AccountAlias points one merged account at the account that absorbed it.
type AccountAlias struct {
	From  string
	To    string
	State string
}

// MergeResult is the outcome of one merge.
type MergeResult struct {
	From  string
	To    string
	Moved int
}

// MergeStats counts the activity of one index.
type MergeStats struct {
	Accounts       int
	ActiveAccounts int
	Aliases        int
	ActiveAliases  int
	Merged         int
	Rejected       int
	Comparisons    int
}

// AccountMergeIndex tracks local accounts and the alias chains created when
// duplicate accounts are merged.
type AccountMergeIndex struct {
	cfg      MergeConfig
	mu       sync.Mutex
	seq      uint64
	accounts map[string]*Account
	aliases  map[string]*AccountAlias
	stats    MergeStats
}

// NewAccountMergeIndex builds an empty index with the given bounds.
func NewAccountMergeIndex(cfg MergeConfig) *AccountMergeIndex {
	return &AccountMergeIndex{
		cfg:      cfg,
		accounts: make(map[string]*Account),
		aliases:  make(map[string]*AccountAlias),
	}
}

// Configure replaces the bounds of the index.
func (x *AccountMergeIndex) Configure(cfg MergeConfig) error {
	return errNotImplemented
}

// Config returns the bounds the index was built with.
func (x *AccountMergeIndex) Config() MergeConfig {
	return x.cfg
}

// RegisterAccount records one local account.
func (x *AccountMergeIndex) RegisterAccount(id string) (Account, error) {
	return Account{}, errNotImplemented
}

// SuspendAccount stops one account from resolving as a canonical account.
func (x *AccountMergeIndex) SuspendAccount(id string) error {
	return errNotImplemented
}

// ResumeAccount brings a suspended account back into service.
func (x *AccountMergeIndex) ResumeAccount(id string) error {
	return errNotImplemented
}

// AccountView returns the public view of one account.
func (x *AccountMergeIndex) AccountView(id string) (Account, bool) {
	return Account{}, false
}

// HasAccount reports whether one account is registered.
func (x *AccountMergeIndex) HasAccount(id string) bool {
	return false
}

// Merge points one account at the account that absorbed it.
func (x *AccountMergeIndex) Merge(from, to string) (MergeResult, error) {
	return MergeResult{}, errNotImplemented
}

// Resolve follows the alias chain and returns the canonical account.
func (x *AccountMergeIndex) Resolve(id string) (Account, error) {
	return Account{}, errNotImplemented
}

// AliasView returns the public view of one alias.
func (x *AccountMergeIndex) AliasView(id string) (AccountAlias, bool) {
	return AccountAlias{}, false
}

// CanonicalOf returns the canonical account identifier of one account.
func (x *AccountMergeIndex) CanonicalOf(id string) (string, bool) {
	return "", false
}

// AccountAliases lists the aliases that point directly at one account.
func (x *AccountMergeIndex) AccountAliases(id string) ([]AccountAlias, error) {
	return nil, errNotImplemented
}

// AliasCount reports how many aliases point directly at one account.
func (x *AccountMergeIndex) AliasCount(id string) (int, error) {
	return 0, errNotImplemented
}

// PurgeAccount removes one account and every alias that points at it.
func (x *AccountMergeIndex) PurgeAccount(id string) (int, error) {
	return 0, errNotImplemented
}

// ActiveAccountCount reports how many accounts are active.
func (x *AccountMergeIndex) ActiveAccountCount() int {
	return 0
}

// AliasTotal reports how many aliases are active.
func (x *AccountMergeIndex) AliasTotal() int {
	return 0
}

// Generation reports how many merges the index has accepted.
func (x *AccountMergeIndex) Generation() uint64 {
	return 0
}

// Stats reports the counters of the index.
func (x *AccountMergeIndex) Stats() MergeStats {
	return MergeStats{}
}

// Snapshot exports the accounts, aliases and counters.
func (x *AccountMergeIndex) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole index state with a snapshot.
func (x *AccountMergeIndex) Restore(data []byte) error {
	return errNotImplemented
}

// ChainDepth reports how many aliases separate one account from its canonical
// account.
func (x *AccountMergeIndex) ChainDepth(id string) (int, error) {
	return 0, errNotImplemented
}

// mergeSnapshot is the serialized form written by Snapshot.
type mergeSnapshot struct {
	Config   MergeConfig
	Seq      uint64
	Accounts []Account
	Aliases  []AccountAlias
	Stats    MergeStats
}

// marshalMergeSnapshot encodes a snapshot.
func marshalMergeSnapshot(snap mergeSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validMergeConfig reports whether the bounds are usable.
func validMergeConfig(cfg MergeConfig) bool {
	return cfg.MaxAccounts > 0 && cfg.MaxAliases > 0 && cfg.MaxMergeDepth > 0 && cfg.MaxComparisons > 0
}
