package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the quote verifier.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrAKExists        = errors.New("attestation key already exists")
	ErrAKNotFound      = errors.New("attestation key not found")
	ErrAKRevoked       = errors.New("attestation key revoked")
	ErrAKCap           = errors.New("attestation key capacity exhausted")
	ErrAKGeneration    = errors.New("attestation key generation mismatch")
	ErrPolicyExists    = errors.New("pcr policy already exists")
	ErrPolicyNotFound  = errors.New("pcr policy not found")
	ErrPolicyRetired   = errors.New("pcr policy retired")
	ErrPolicyCap       = errors.New("pcr policy capacity exhausted")
	ErrPCRMismatch     = errors.New("pcr digest does not match policy")
	ErrNonceNotFound   = errors.New("quote nonce not found")
	ErrNonceConsumed   = errors.New("quote nonce already consumed")
	ErrNonceExpired    = errors.New("quote nonce outside the skew window")
	ErrHostSuspended   = errors.New("host suspended")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Key, policy, nonce and host states kept by the verifier.
const (
	AKActive            = "active"
	AKRevoked           = "revoked"
	PCRPolicyActive     = "active"
	PCRPolicyRetired    = "retired"
	NoncePending        = "pending"
	NonceConsumed       = "consumed"
	NonceCancelled      = "cancelled"
	NonceExpired        = "expired"
	AttestHostActive    = "active"
	AttestHostSuspended = "suspended"
)

// QuoteConfig bounds one quote verifier.
type QuoteConfig struct {
	MaxAKs         int
	MaxPolicies    int
	MaxNonces      int
	MaxSkew        uint64
	MaxComparisons int
}

// AttestationKey is one registered attestation key.
type AttestationKey struct {
	ID         string
	Host       string
	Generation uint64
	State      string
}

// PCRPolicy is one published platform measurement policy.
type PCRPolicy struct {
	ID     string
	Digest string
	State  string
}

// QuoteNonce is one outstanding attestation nonce.
type QuoteNonce struct {
	ID    string
	AK    string
	Round uint64
	State string
}

// QuoteResult is the outcome of one accepted quote.
type QuoteResult struct {
	AK       string
	Policy   string
	Nonce    string
	Accepted bool
}

// QuoteStats counts the activity of one verifier.
type QuoteStats struct {
	AKs            int
	ActiveAKs      int
	Policies       int
	ActivePolicies int
	Nonces         int
	PendingNonces  int
	Accepted       int
	Rejected       int
	StaleNonces    int
	PCRMismatches  int
	RevokedAKs     int
	Comparisons    int
}

// QuoteVerifier tracks attestation keys, measurement policies and the
// one-shot nonces used to verify platform quotes.
type QuoteVerifier struct {
	cfg      QuoteConfig
	mu       sync.Mutex
	gen      uint64
	aks      map[string]*akEntry
	policies map[string]*PCRPolicy
	nonces   map[string]*QuoteNonce
	hosts    map[string]string
	stats    QuoteStats
}

// akEntry is one attestation key and the state that is not part of its public
// view.
type akEntry struct {
	key AttestationKey
}

// NewQuoteVerifier builds an empty verifier with the given bounds.
func NewQuoteVerifier(cfg QuoteConfig) *QuoteVerifier {
	return &QuoteVerifier{
		cfg:      cfg,
		aks:      make(map[string]*akEntry),
		policies: make(map[string]*PCRPolicy),
		nonces:   make(map[string]*QuoteNonce),
		hosts:    make(map[string]string),
	}
}

// Configure replaces the bounds of the verifier.
func (v *QuoteVerifier) Configure(cfg QuoteConfig) error {
	return errNotImplemented
}

// Config returns the bounds the verifier was built with.
func (v *QuoteVerifier) Config() QuoteConfig {
	return v.cfg
}

// RegisterAK records one attestation key for a host.
func (v *QuoteVerifier) RegisterAK(host, akID string, generation uint64) (AttestationKey, error) {
	return AttestationKey{}, errNotImplemented
}

// RevokeAK revokes one attestation key.
func (v *QuoteVerifier) RevokeAK(akID string) error {
	return errNotImplemented
}

// ActivateAK brings one revoked attestation key back into service.
func (v *QuoteVerifier) ActivateAK(akID string) error {
	return errNotImplemented
}

// AKView returns the public view of one attestation key.
func (v *QuoteVerifier) AKView(akID string) (AttestationKey, bool) {
	return AttestationKey{}, false
}

// HostAKs lists the attestation keys registered for a host.
func (v *QuoteVerifier) HostAKs(host string) ([]AttestationKey, error) {
	return nil, errNotImplemented
}

// PublishPCRPolicy records one measurement policy.
func (v *QuoteVerifier) PublishPCRPolicy(policyID, digest string) (PCRPolicy, error) {
	return PCRPolicy{}, errNotImplemented
}

// RetirePCRPolicy retires one measurement policy.
func (v *QuoteVerifier) RetirePCRPolicy(policyID string) error {
	return errNotImplemented
}

// PCRPolicyView returns the public view of one measurement policy.
func (v *QuoteVerifier) PCRPolicyView(policyID string) (PCRPolicy, bool) {
	return PCRPolicy{}, false
}

// PolicyCount reports how many measurement policies are retained.
func (v *QuoteVerifier) PolicyCount() int {
	return 0
}

// BeginNonce issues one pending quote nonce for an attestation key.
func (v *QuoteVerifier) BeginNonce(akID string, round uint64) (QuoteNonce, error) {
	return QuoteNonce{}, errNotImplemented
}

// CancelNonce cancels one pending quote nonce.
func (v *QuoteVerifier) CancelNonce(nonceID string) error {
	return errNotImplemented
}

// VerifyQuote consumes one nonce and checks the quote against a policy.
func (v *QuoteVerifier) VerifyQuote(akID, policyID, nonceID, digest string, generation, round uint64) (QuoteResult, error) {
	return QuoteResult{}, errNotImplemented
}

// NonceView returns the public view of one quote nonce.
func (v *QuoteVerifier) NonceView(nonceID string) (QuoteNonce, bool) {
	return QuoteNonce{}, false
}

// SweepNonces expires pending nonces outside the skew window.
func (v *QuoteVerifier) SweepNonces(round uint64) (int, error) {
	return 0, errNotImplemented
}

// SuspendHost stops a suspended host from verifying quotes.
func (v *QuoteVerifier) SuspendHost(host string) error {
	return errNotImplemented
}

// ResumeHost brings a suspended host back into service.
func (v *QuoteVerifier) ResumeHost(host string) error {
	return errNotImplemented
}

// PurgeHost removes every key and nonce of a host.
func (v *QuoteVerifier) PurgeHost(host string) (int, error) {
	return 0, errNotImplemented
}

// Generation reports how many key generations the verifier has advanced.
func (v *QuoteVerifier) Generation() uint64 {
	return 0
}

// Stats reports the counters of the verifier.
func (v *QuoteVerifier) Stats() QuoteStats {
	return QuoteStats{}
}

// Snapshot exports the keys, policies, nonces, host states and counters.
func (v *QuoteVerifier) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole verifier state with a snapshot.
func (v *QuoteVerifier) Restore(data []byte) error {
	return errNotImplemented
}

// quoteSnapshot is the serialized form written by Snapshot.
type quoteSnapshot struct {
	Config     QuoteConfig
	Generation uint64
	AKs        []AttestationKey
	Policies   []PCRPolicy
	Nonces     []QuoteNonce
	Hosts      map[string]string
	Stats      QuoteStats
}

// marshalQuoteSnapshot encodes a snapshot.
func marshalQuoteSnapshot(snap quoteSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validQuoteConfig reports whether the bounds are usable.
func validQuoteConfig(cfg QuoteConfig) bool {
	return cfg.MaxAKs > 0 && cfg.MaxPolicies > 0 && cfg.MaxNonces > 0 && cfg.MaxSkew > 0 && cfg.MaxComparisons > 0
}
