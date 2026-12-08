package task

import (
	"errors"
	"sync"
	"time"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while issuing, redeeming and revoking credentials of the
// central authentication service credential chain.
var (
	ErrInvalidRequest     = errors.New("invalid credential request")
	ErrCredentialUnknown  = errors.New("credential not issued")
	ErrCredentialExpired  = errors.New("credential or an ancestor has expired")
	ErrCredentialRedeemed = errors.New("credential already redeemed")
	ErrCredentialRevoked  = errors.New("credential has been revoked")
	ErrServiceMismatch    = errors.New("credential is bound to another service")
	ErrProxyDepthExceeded = errors.New("proxy chain depth exceeds the limit")
	ErrCredentialBudget   = errors.New("unredeemed credential budget exhausted")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Credential kind values carried by Credential.
const (
	KindTGT           = "tgt"
	KindService       = "service"
	KindProxyGranting = "proxy-granting"
	KindProxy         = "proxy"
)

// CasConfig carries the credential lifetimes, proxy depth and per-user
// unredeemed credential bound.
type CasConfig struct {
	TGTLifetime          time.Duration
	ServiceLifetime      time.Duration
	ProxyLifetime        time.Duration
	MaxProxyDepth        int
	MaxUnredeemedPerUser int
}

// Credential is one link of the credential chain.
type Credential struct {
	ID        string
	Kind      string
	Subject   string
	Service   string
	Issuer    string
	Parent    string
	Depth     int
	IssuedAt  time.Time
	ExpiresAt time.Time
	Redeemed  bool
	Revoked   bool
}

// Redemption is the receipt returned by one successful redemption.
type Redemption struct {
	CredentialID string
	Subject      string
	Service      string
	RedeemedAt   time.Time
	Depth        int
}

// CasStats reports the counters kept by the credential chain.
type CasStats struct {
	Subjects    int
	Credentials int
	Issued      int
	Redeemed    int
	Revoked     int
	Rejected    int
}

// CasProxyGrant tracks credential granting credentials, service credentials
// and proxy credentials together with their redemption and revocation marks.
type CasProxyGrant struct {
	cfg         CasConfig
	mu          sync.Mutex
	now         time.Time
	credentials map[string]*Credential
	subjects    map[string]struct{}
	sequence    int
	stats       CasStats
}

// NewCasProxyGrant builds an empty credential chain.
func NewCasProxyGrant(cfg CasConfig) *CasProxyGrant {
	return &CasProxyGrant{
		cfg:         cfg,
		credentials: map[string]*Credential{},
		subjects:    map[string]struct{}{},
	}
}

// Config returns the limits the chain was built with.
func (c *CasProxyGrant) Config() CasConfig {
	return c.cfg
}

// SetNow moves the module clock used for issuance, expiry and redemption.
func (c *CasProxyGrant) SetNow(now time.Time) {
	c.now = now
}

// IssueTGT issues a credential granting credential for one subject.
func (c *CasProxyGrant) IssueTGT(subject string) (Credential, error) {
	return Credential{}, errNotImplemented
}

// IssueServiceCredential issues a service credential bound to one exact
// service address under a valid credential granting credential.
func (c *CasProxyGrant) IssueServiceCredential(tgt, service string) (Credential, error) {
	return Credential{}, errNotImplemented
}

// RedeemServiceCredential redeems a service credential at its exact service
// address exactly once.
func (c *CasProxyGrant) RedeemServiceCredential(credentialID, service string) (Redemption, error) {
	return Redemption{}, errNotImplemented
}

// IssueProxyGrantingCredential issues a proxy granting credential under a
// credential granting credential or an existing proxy credential.
func (c *CasProxyGrant) IssueProxyGrantingCredential(parentID, service string) (Credential, error) {
	return Credential{}, errNotImplemented
}

// IssueProxyCredential issues a proxy credential for one target service and
// records its issuer, parent and depth.
func (c *CasProxyGrant) IssueProxyCredential(pgcID, targetService string) (Credential, error) {
	return Credential{}, errNotImplemented
}

// RedeemProxyCredential redeems a proxy credential at its exact target service
// after checking every hop of the proxy chain.
func (c *CasProxyGrant) RedeemProxyCredential(credentialID, service string) (Redemption, error) {
	return Redemption{}, errNotImplemented
}

// Logout revokes a credential granting credential and every credential derived
// from it, returning the revoked count.
func (c *CasProxyGrant) Logout(tgt string) (int, error) {
	return 0, errNotImplemented
}

// Credential returns a copy of one tracked credential.
func (c *CasProxyGrant) Credential(id string) (Credential, bool) {
	return Credential{}, false
}

// Stats reports subject, credential, issuance, redemption and revocation
// counters.
func (c *CasProxyGrant) Stats() CasStats {
	return CasStats{}
}

// Snapshot exports the credential chain, redemption marks, revocation index
// and counters as one batch.
func (c *CasProxyGrant) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole credential chain from a snapshot.
func (c *CasProxyGrant) Restore(data []byte) error {
	return errNotImplemented
}
