package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while loading complete lists, merging deltas and reading
// revocation conclusions.
var (
	ErrInvalidList        = errors.New("invalid revocation list")
	ErrNoBaseline         = errors.New("complete revocation list not loaded")
	ErrNumberMismatch     = errors.New("revocation list numbers are not continuous")
	ErrRemoveWithoutBase  = errors.New("removeFromCRL entry has no baseline entry")
	ErrUnknownCriticalExt = errors.New("unknown critical extension")
	ErrLimitExceeded      = errors.New("revocation list budget exceeded")
	ErrViewExpired        = errors.New("revocation view expired")
	ErrIssuerNotFound     = errors.New("issuer not loaded")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// CrlConfig carries the hard limits of one revocation store.
type CrlConfig struct {
	MaxEntries    int
	MaxDeltaChain int
	MaxIssuers    int
}

// CrlEntry is one entry of a complete or delta revocation list. An entry level
// CertificateIssuer switches the scope of that entry on indirect lists.
type CrlEntry struct {
	Serial            string
	CertificateIssuer string
	Reason            string
}

// CrlList is one complete or delta revocation list.
type CrlList struct {
	Issuer             string
	Number             int
	BaseNumber         int
	Delta              bool
	Indirect           bool
	Entries            []CrlEntry
	CriticalExtensions []string
	ThisUpdate         int64
	NextUpdate         int64
}

// RevokedEntry is one effective revocation entry of an immutable view.
type RevokedEntry struct {
	Issuer string
	Serial string
	Reason string
}

// RevocationView is one immutable snapshot of a merged revocation state.
type RevocationView struct {
	Issuer         string
	CompleteNumber int
	DeltaNumbers   []int
	Entries        []RevokedEntry
	Scopes         []string
	UpdatedAt      int64
	ExpiresAt      int64
	Generation     int
}

// CrlStats reports list and merge counters.
type CrlStats struct {
	Lists    int
	Deltas   int
	Rejected int
	Merges   int
}

// DeltaCrlScope owns the complete lists, delta chains and immutable
// revocation views of every issuer.
type DeltaCrlScope struct {
	cfg CrlConfig
	now int64
	mu  sync.Mutex
}

// NewDeltaCrlScope builds an empty revocation store.
func NewDeltaCrlScope(cfg CrlConfig) *DeltaCrlScope {
	return &DeltaCrlScope{cfg: cfg}
}

// Config returns the entry, delta chain and issuer limits.
func (s *DeltaCrlScope) Config() CrlConfig {
	return s.cfg
}

// SetNow moves the logical clock used for freshness checks.
func (s *DeltaCrlScope) SetNow(now int64) {
	s.now = now
}

// LoadComplete validates a complete list and installs the first immutable
// view of its issuer.
func (s *DeltaCrlScope) LoadComplete(list CrlList) (RevocationView, error) {
	return RevocationView{}, errNotImplemented
}

// MergeDelta validates one delta against the current baseline and merges it
// into a new immutable view.
func (s *DeltaCrlScope) MergeDelta(list CrlList) (RevocationView, error) {
	return RevocationView{}, errNotImplemented
}

// View returns a copy of the current view of one issuer.
func (s *DeltaCrlScope) View(issuer string) (RevocationView, bool) {
	return RevocationView{}, false
}

// Revoked reports whether one certificate is revoked in the scope of the given
// certificate issuer.
func (s *DeltaCrlScope) Revoked(issuer, certificateIssuer, serial string) (bool, error) {
	return false, errNotImplemented
}

// Entry returns the effective revocation entry of one certificate.
func (s *DeltaCrlScope) Entry(issuer, certificateIssuer, serial string) (RevokedEntry, bool) {
	return RevokedEntry{}, false
}

// Scopes returns the certificate issuer scopes present in one view.
func (s *DeltaCrlScope) Scopes(issuer string) ([]string, bool) {
	return nil, false
}

// Rebuild drops every delta and rebuilds the view from the complete list.
func (s *DeltaCrlScope) Rebuild(issuer string) (RevocationView, error) {
	return RevocationView{}, errNotImplemented
}

// Stats reports complete lists, deltas, rejected lists and merges.
func (s *DeltaCrlScope) Stats() CrlStats {
	return CrlStats{}
}

// Snapshot exports the complete lists, delta chains and views.
func (s *DeltaCrlScope) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the store from a snapshot.
func (s *DeltaCrlScope) Restore(data []byte) error {
	return errNotImplemented
}

// Drop removes one issuer view and its baseline.
func (s *DeltaCrlScope) Drop(issuer string) error {
	return errNotImplemented
}
