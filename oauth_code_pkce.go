package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the authorization code ledger.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrClientExists     = errors.New("client already registered")
	ErrClientNotFound   = errors.New("client not found")
	ErrClientSuspended  = errors.New("client suspended")
	ErrRedirectExists   = errors.New("redirect already registered")
	ErrRedirectNotFound = errors.New("redirect not registered")
	ErrRedirectMismatch = errors.New("redirect does not match the code")
	ErrRedirectCap      = errors.New("redirect capacity exhausted")
	ErrCodeNotFound     = errors.New("authorization code not found")
	ErrCodeConsumed     = errors.New("authorization code already redeemed")
	ErrCodeReused       = errors.New("authorization code reused")
	ErrCodeExpired      = errors.New("authorization code expired")
	ErrCodeCap          = errors.New("authorization code capacity exhausted")
	ErrFamilyRevoked    = errors.New("authorization code family revoked")
	ErrPKCEMismatch     = errors.New("pkce verifier does not match the challenge")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Client, code and family states kept by the ledger.
const (
	ClientActive    = "active"
	ClientSuspended = "suspended"
	CodeActive      = "active"
	CodeRedeemed    = "redeemed"
	CodeRevoked     = "revoked"
	CodeExpired     = "expired"
	FamilyActive    = "active"
	FamilyRevoked   = "revoked"
)

// AuthCodeConfig bounds one authorization code ledger.
type AuthCodeConfig struct {
	MaxCodesPerClient     int
	MaxRedirectsPerClient int
	CodeRounds            uint64
	MaxComparisons        int
}

// OAuthClient is one registered public client.
type OAuthClient struct {
	ID        string
	State     string
	Redirects int
}

// AuthCode is one issued authorization code.
type AuthCode struct {
	ID          string
	Client      string
	Subject     string
	Redirect    string
	Family      uint64
	IssuedRound uint64
	State       string
}

// Redemption is the outcome of one successful code redemption.
type Redemption struct {
	CodeID   string
	Client   string
	Subject  string
	Redirect string
	Family   uint64
}

// CodeStats counts the activity of one ledger.
type CodeStats struct {
	Clients       int
	Codes         int
	ActiveCodes   int
	Redeemed      int
	Rejected      int
	ReuseDetected int
	Expired       int
	Comparisons   int
}

// AuthCodeLedger tracks clients, their redirect allowlists and the one-shot
// authorization codes issued to them.
type AuthCodeLedger struct {
	cfg      AuthCodeConfig
	mu       sync.Mutex
	gen      uint64
	clients  map[string]*clientEntry
	codes    map[string]*codeEntry
	families map[uint64]string
	stats    CodeStats
}

// clientEntry is one client and the state that is not part of its public view.
type clientEntry struct {
	client    OAuthClient
	redirects map[string]bool
}

// codeEntry is one code and the state that is not part of its public view.
type codeEntry struct {
	code      AuthCode
	challenge string
}

// NewAuthCodeLedger builds an empty ledger with the given bounds.
func NewAuthCodeLedger(cfg AuthCodeConfig) *AuthCodeLedger {
	return &AuthCodeLedger{
		cfg:      cfg,
		clients:  make(map[string]*clientEntry),
		codes:    make(map[string]*codeEntry),
		families: make(map[uint64]string),
	}
}

// Configure replaces the bounds of the ledger.
func (l *AuthCodeLedger) Configure(cfg AuthCodeConfig) error {
	return errNotImplemented
}

// Config returns the bounds the ledger was built with.
func (l *AuthCodeLedger) Config() AuthCodeConfig {
	return l.cfg
}

// RegisterClient records one public client.
func (l *AuthCodeLedger) RegisterClient(clientID string) (OAuthClient, error) {
	return OAuthClient{}, errNotImplemented
}

// SuspendClient stops a suspended client from issuing or redeeming codes.
func (l *AuthCodeLedger) SuspendClient(clientID string) error {
	return errNotImplemented
}

// ResumeClient brings a suspended client back into service.
func (l *AuthCodeLedger) ResumeClient(clientID string) error {
	return errNotImplemented
}

// AddRedirect adds one redirect URI to a client allowlist.
func (l *AuthCodeLedger) AddRedirect(clientID, redirect string) error {
	return errNotImplemented
}

// RemoveRedirect removes one redirect URI from a client allowlist.
func (l *AuthCodeLedger) RemoveRedirect(clientID, redirect string) error {
	return errNotImplemented
}

// Redirects lists the redirect URIs of a client.
func (l *AuthCodeLedger) Redirects(clientID string) ([]string, error) {
	return nil, errNotImplemented
}

// IssueCode issues one authorization code bound to a client and redirect.
func (l *AuthCodeLedger) IssueCode(clientID, subject, redirect, challenge string, round uint64) (AuthCode, error) {
	return AuthCode{}, errNotImplemented
}

// DeriveChallenge turns one pkce verifier into the challenge stored with a
// code.
func (l *AuthCodeLedger) DeriveChallenge(verifier string) string {
	return ""
}

// Redeem spends one authorization code after checking the redirect and pkce
// verifier.
func (l *AuthCodeLedger) Redeem(clientID, codeID, redirect, verifier string, round uint64) (Redemption, error) {
	return Redemption{}, errNotImplemented
}

// CodeView returns the public view of one authorization code.
func (l *AuthCodeLedger) CodeView(codeID string) (AuthCode, bool) {
	return AuthCode{}, false
}

// ClientView returns the public view of one client.
func (l *AuthCodeLedger) ClientView(clientID string) (OAuthClient, bool) {
	return OAuthClient{}, false
}

// SubjectCodes lists the codes issued to one subject.
func (l *AuthCodeLedger) SubjectCodes(subject string) ([]AuthCode, error) {
	return nil, errNotImplemented
}

// RevokeCode revokes one code and its family.
func (l *AuthCodeLedger) RevokeCode(codeID string) error {
	return errNotImplemented
}

// RevokeClientCodes revokes every active code of a client and reports how many
// were revoked.
func (l *AuthCodeLedger) RevokeClientCodes(clientID string) (int, error) {
	return 0, errNotImplemented
}

// PurgeClient removes a client and every code issued to it.
func (l *AuthCodeLedger) PurgeClient(clientID string) (int, error) {
	return 0, errNotImplemented
}

// ActiveCodeCount reports how many active codes a client has.
func (l *AuthCodeLedger) ActiveCodeCount(clientID string) (int, error) {
	return 0, errNotImplemented
}

// FamilyState reports the state of one code family.
func (l *AuthCodeLedger) FamilyState(family uint64) (string, error) {
	return "", errNotImplemented
}

// Generation reports how many code families the ledger has created.
func (l *AuthCodeLedger) Generation() uint64 {
	return 0
}

// Stats reports the counters of the ledger.
func (l *AuthCodeLedger) Stats() CodeStats {
	return CodeStats{}
}

// Snapshot exports the clients, codes, family states and counters.
func (l *AuthCodeLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state with a snapshot.
func (l *AuthCodeLedger) Restore(data []byte) error {
	return errNotImplemented
}

// authCodeSnapshot is the serialized form written by Snapshot.
type authCodeSnapshot struct {
	Config     AuthCodeConfig
	Generation uint64
	Clients    []OAuthClient
	Redirects  map[string][]string
	Codes      []AuthCode
	Challenges map[string]string
	Families   map[uint64]string
	Stats      CodeStats
}

// marshalAuthCodeSnapshot encodes a snapshot.
func marshalAuthCodeSnapshot(snap authCodeSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validAuthCodeConfig reports whether the bounds are usable.
func validAuthCodeConfig(cfg AuthCodeConfig) bool {
	return cfg.MaxCodesPerClient > 0 && cfg.MaxRedirectsPerClient > 0 && cfg.CodeRounds > 0 && cfg.MaxComparisons > 0
}
