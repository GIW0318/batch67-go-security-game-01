package task

import (
	"errors"
	"sync"
	"time"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while issuing and verifying age predicate credentials.
var (
	ErrInvalidRequest       = errors.New("invalid request")
	ErrIssuerExists         = errors.New("issuer already registered")
	ErrIssuerNotFound       = errors.New("issuer not registered")
	ErrTrustChainStale      = errors.New("issuer generation did not advance")
	ErrVerificationBudget   = errors.New("daily verification budget exhausted")
	ErrPurposeBudget        = errors.New("purpose budget exhausted")
	ErrPurposeMismatch      = errors.New("credential purpose does not match the request")
	ErrThresholdUnsatisfied = errors.New("credential threshold below the required threshold")
	ErrCredentialExpired    = errors.New("credential validity window ended")
	ErrCredentialNotValid   = errors.New("credential validity window has not started")
	ErrSignatureInvalid     = errors.New("issuer signature invalid")
	ErrHolderProofInvalid   = errors.New("holder challenge proof invalid")
	ErrChallengeReused      = errors.New("challenge already consumed")
	ErrChallengeExpired     = errors.New("challenge lifetime exhausted")
	ErrStatusRevoked        = errors.New("credential status revoked")
	ErrStatusIndex          = errors.New("status index outside the revocation bit string")
	ErrSessionNotFound      = errors.New("verification session not found")
	ErrBadSnapshot          = errors.New("malformed attestation snapshot")
)

// AgeConfig carries the purpose, revocation and verification budgets.
type AgeConfig struct {
	MaxPurposes           int
	MaxStatusBits         int
	ChallengeTTL          time.Duration
	MaxDailyVerifications int
}

// CredentialRequest describes one age predicate credential to issue. It never
// carries a birth date.
type CredentialRequest struct {
	Issuer      string
	Threshold   int
	Purpose     string
	NotBefore   time.Time
	NotAfter    time.Time
	HolderKey   []byte
	StatusIndex int
}

// AgeCredential is one issued predicate credential.
type AgeCredential struct {
	CredentialID string
	Issuer       string
	Threshold    int
	Purpose      string
	NotBefore    time.Time
	NotAfter     time.Time
	HolderKey    []byte
	StatusIndex  int
	Signature    []byte
}

// VerifySession is one verifier challenge.
type VerifySession struct {
	SessionID         string
	VerifierID        string
	RequiredThreshold int
	RequiredPurpose   string
	Challenge         []byte
	ExpiresAt         time.Time
	Consumed          bool
}

// VerifyResult is the conclusion recorded for one presentation.
type VerifyResult struct {
	Passed    bool
	Threshold int
	Issuer    string
	Pseudonym string
	Reason    string
}

// AgeStats reports credential and verification counters.
type AgeStats struct {
	Credentials   int
	Verifications int
	Passed        int
	Rejected      int
	Replays       int
}

// AgePredicateAttestation owns issuer trust chains, issued credentials,
// revocation status bits, consumed challenges and verification counters.
type AgePredicateAttestation struct {
	cfg AgeConfig
	now time.Time
	mu  sync.Mutex
}

// NewAgePredicateAttestation builds an empty attestation registry.
func NewAgePredicateAttestation(cfg AgeConfig) *AgePredicateAttestation {
	return &AgePredicateAttestation{cfg: cfg}
}

// Config returns the limits the registry was built with.
func (a *AgePredicateAttestation) Config() AgeConfig {
	return a.cfg
}

// SetNow moves the module clock used for validity windows and challenges.
func (a *AgePredicateAttestation) SetNow(now time.Time) {
	a.now = now
}

// RegisterIssuer binds one issuer identifier to a key and advances its trust
// chain generation.
func (a *AgePredicateAttestation) RegisterIssuer(issuerID string, publicKey []byte, generation uint64) error {
	return errNotImplemented
}

// IssueCredential issues one age predicate credential through a registered
// issuer.
func (a *AgePredicateAttestation) IssueCredential(req CredentialRequest) (AgeCredential, error) {
	return AgeCredential{}, errNotImplemented
}

// BeginVerification opens a fresh verifier challenge for one threshold and
// purpose.
func (a *AgePredicateAttestation) BeginVerification(verifierID string, requiredThreshold int, requiredPurpose string) (VerifySession, error) {
	return VerifySession{}, errNotImplemented
}

// ProveHolder produces the holder proof over one challenge with the holder key
// of a credential.
func (a *AgePredicateAttestation) ProveHolder(cred AgeCredential, challenge []byte) ([]byte, error) {
	return nil, errNotImplemented
}

// Present verifies a credential and holder proof against one session and
// consumes the challenge.
func (a *AgePredicateAttestation) Present(sessionID string, cred AgeCredential, holderProof []byte) (VerifyResult, error) {
	return VerifyResult{}, errNotImplemented
}

// RevokeStatus marks one status index as revoked.
func (a *AgePredicateAttestation) RevokeStatus(statusIndex int) error {
	return errNotImplemented
}

// IsRevoked reports whether one status index is revoked.
func (a *AgePredicateAttestation) IsRevoked(statusIndex int) bool {
	return false
}

// Pseudonym derives the verifier specific pseudonym of one credential.
func (a *AgePredicateAttestation) Pseudonym(cred AgeCredential, verifierID string) (string, error) {
	return "", errNotImplemented
}

// Stats reports credential and verification counters.
func (a *AgePredicateAttestation) Stats() AgeStats {
	return AgeStats{}
}

// Snapshot exports issuers, revocations, consumed challenges and counters.
func (a *AgePredicateAttestation) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole registry state from a snapshot.
func (a *AgePredicateAttestation) Restore(data []byte) error {
	return errNotImplemented
}
