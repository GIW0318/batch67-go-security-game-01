package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the user certificate authority.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrCAExists          = errors.New("signing ca already exists")
	ErrCANotFound        = errors.New("signing ca not found")
	ErrCARetired         = errors.New("signing ca retired")
	ErrCACap             = errors.New("signing ca capacity exhausted")
	ErrCAGeneration      = errors.New("signing ca generation mismatch")
	ErrCertExists        = errors.New("certificate serial already issued")
	ErrCertNotFound      = errors.New("certificate not found")
	ErrCertRevoked       = errors.New("certificate revoked")
	ErrCertExpired       = errors.New("certificate outside its validity window")
	ErrPrincipalMismatch = errors.New("certificate principal mismatch")
	ErrCertCap           = errors.New("certificate capacity exhausted")
	ErrPrincipalCap      = errors.New("principal capacity exhausted")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// CA and certificate states kept by the authority.
const (
	CAActive        = "active"
	CARetired       = "retired"
	UserCertActive  = "active"
	UserCertRevoked = "revoked"
	UserCertExpired = "expired"
)

// CertAuthorityConfig bounds one user certificate authority.
type CertAuthorityConfig struct {
	MaxCAs          int
	MaxCertificates int
	MaxPrincipals   int
	MaxComparisons  int
}

// SigningCA is one registered signing authority.
type SigningCA struct {
	ID         string
	Generation uint64
	State      string
}

// UserCertificate is one issued user certificate.
type UserCertificate struct {
	Serial       uint64
	CA           string
	CAGeneration uint64
	Principal    string
	ValidAfter   uint64
	ValidBefore  uint64
	State        string
}

// CertClaim is the outcome of one accepted certificate verification.
type CertClaim struct {
	Serial    uint64
	CA        string
	Principal string
}

// CertStats counts the activity of one authority.
type CertStats struct {
	CAs                int
	ActiveCAs          int
	Certificates       int
	ActiveCertificates int
	Issued             int
	Verified           int
	Rejected           int
	Revoked            int
	Expired            int
	Comparisons        int
}

// UserCertAuthority tracks signing authorities, issued user certificates and
// the serial index used for verification and revocation.
type UserCertAuthority struct {
	cfg        CertAuthorityConfig
	mu         sync.Mutex
	gen        uint64
	cas        map[string]*caEntry
	certs      map[uint64]*UserCertificate
	principals map[string]int
	stats      CertStats
}

// caEntry is one signing authority and the state that is not part of its
// public view.
type caEntry struct {
	ca SigningCA
}

// NewUserCertAuthority builds an empty authority with the given bounds.
func NewUserCertAuthority(cfg CertAuthorityConfig) *UserCertAuthority {
	return &UserCertAuthority{
		cfg:        cfg,
		cas:        make(map[string]*caEntry),
		certs:      make(map[uint64]*UserCertificate),
		principals: make(map[string]int),
	}
}

// Configure replaces the bounds of the authority.
func (a *UserCertAuthority) Configure(cfg CertAuthorityConfig) error {
	return errNotImplemented
}

// Config returns the bounds the authority was built with.
func (a *UserCertAuthority) Config() CertAuthorityConfig {
	return a.cfg
}

// AddCA records one signing authority with its key generation.
func (a *UserCertAuthority) AddCA(caID string, generation uint64) (SigningCA, error) {
	return SigningCA{}, errNotImplemented
}

// RetireCA retires one signing authority.
func (a *UserCertAuthority) RetireCA(caID string) error {
	return errNotImplemented
}

// ActivateCA brings one retired signing authority back into service.
func (a *UserCertAuthority) ActivateCA(caID string) error {
	return errNotImplemented
}

// RotateCA advances the key generation of one signing authority.
func (a *UserCertAuthority) RotateCA(caID string, generation uint64) (SigningCA, error) {
	return SigningCA{}, errNotImplemented
}

// CAView returns the public view of one signing authority.
func (a *UserCertAuthority) CAView(caID string) (SigningCA, bool) {
	return SigningCA{}, false
}

// Issue signs one user certificate for a principal.
func (a *UserCertAuthority) Issue(serial uint64, caID, principal string, validAfter, validBefore uint64) (UserCertificate, error) {
	return UserCertificate{}, errNotImplemented
}

// Revoke revokes one certificate serial.
func (a *UserCertAuthority) Revoke(serial uint64) error {
	return errNotImplemented
}

// Verify checks one certificate against its principal, authority and time.
func (a *UserCertAuthority) Verify(serial uint64, principal, caID string, now uint64) (CertClaim, error) {
	return CertClaim{}, errNotImplemented
}

// CertificateView returns the public view of one certificate.
func (a *UserCertAuthority) CertificateView(serial uint64) (UserCertificate, bool) {
	return UserCertificate{}, false
}

// CertsByPrincipal lists the certificates issued to a principal.
func (a *UserCertAuthority) CertsByPrincipal(principal string) ([]UserCertificate, error) {
	return nil, errNotImplemented
}

// IsRevoked reports whether a serial has been revoked.
func (a *UserCertAuthority) IsRevoked(serial uint64) bool {
	return false
}

// RevokedCount reports how many serials have been revoked.
func (a *UserCertAuthority) RevokedCount() int {
	return 0
}

// SweepExpired marks certificates outside their validity window as expired.
func (a *UserCertAuthority) SweepExpired(now uint64) (int, error) {
	return 0, errNotImplemented
}

// PurgeCA removes one signing authority and every certificate it signed.
func (a *UserCertAuthority) PurgeCA(caID string) (int, error) {
	return 0, errNotImplemented
}

// ActiveCertCount reports how many active certificates a principal has.
func (a *UserCertAuthority) ActiveCertCount(principal string) (int, error) {
	return 0, errNotImplemented
}

// PrincipalCount reports how many principals hold certificates.
func (a *UserCertAuthority) PrincipalCount() int {
	return 0
}

// Generation reports how many signing generations the authority has accepted.
func (a *UserCertAuthority) Generation() uint64 {
	return 0
}

// Stats reports the counters of the authority.
func (a *UserCertAuthority) Stats() CertStats {
	return CertStats{}
}

// Snapshot exports the authorities, certificates, principal index and counters.
func (a *UserCertAuthority) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole authority state with a snapshot.
func (a *UserCertAuthority) Restore(data []byte) error {
	return errNotImplemented
}

// certAuthoritySnapshot is the serialized form written by Snapshot.
type certAuthoritySnapshot struct {
	Config       CertAuthorityConfig
	Generation   uint64
	CAs          []SigningCA
	Certificates []UserCertificate
	Principals   map[string]int
	Stats        CertStats
}

// marshalCertAuthoritySnapshot encodes a snapshot.
func marshalCertAuthoritySnapshot(snap certAuthoritySnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validCertAuthorityConfig reports whether the bounds are usable.
func validCertAuthorityConfig(cfg CertAuthorityConfig) bool {
	return cfg.MaxCAs > 0 && cfg.MaxCertificates > 0 && cfg.MaxPrincipals > 0 && cfg.MaxComparisons > 0
}
