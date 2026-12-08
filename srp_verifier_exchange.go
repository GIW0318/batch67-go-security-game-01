package task

import (
	"errors"
	"math/big"
	"sync"
	"time"

	"gsb/batch67-go-safety-auth-01/internal/srpwire"
)

// Errors reported while registering verifiers and while carrying one
// handshake through public value validation, mutual proofs and session
// establishment. Verification failures share one error so the failing field
// is not disclosed.
var (
	ErrInvalidRequest     = errors.New("invalid request")
	ErrGroupParams        = errors.New("invalid group parameters")
	ErrAccountNotFound    = errors.New("account not registered")
	ErrGenerationStale    = errors.New("verifier generation is stale")
	ErrHandshakeNotFound  = errors.New("handshake not found")
	ErrStateViolation     = errors.New("handshake state does not allow this operation")
	ErrVerificationFailed = errors.New("handshake verification failed")
	ErrNotReady           = errors.New("session key is not ready")
	ErrBudgetExhausted    = errors.New("handshake budget exhausted")
	ErrPendingBudget      = errors.New("too many unfinished handshakes")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// SrpConfig binds the group parameters and the per-account budgets. A
// non-positive ModulusBits disables the bit-length cap; non-positive handshake
// and pending limits mean no bound.
type SrpConfig struct {
	Prime         string
	Generator     string
	ModulusBits   int
	MaxHandshakes int
	MaxPending    int
}

// Credential is the verifier record kept for one account and generation. Salt
// and Verifier are derived from the password at registration; the password
// itself is never stored.
type Credential struct {
	Account          string
	Salt             string
	Verifier         string
	GroupFingerprint string
	Generation       int
}

// SrpState describes how far one handshake has progressed.
type SrpState int

const (
	// SrpClientPublicAccepted means the terminal public value, the group
	// fingerprint and the generation were accepted.
	SrpClientPublicAccepted SrpState = iota + 1
	// SrpClientVerified means the terminal proof matched.
	SrpClientVerified
	// SrpReady means both proofs matched and the session key is readable.
	SrpReady
	// SrpFailed means a verification step failed; no session exists.
	SrpFailed
	// SrpAborted means the handshake was closed by its owner.
	SrpAborted
)

// Handshake is the transcript of one verifier exchange.
type Handshake struct {
	ID           string
	Account      string
	Generation   int
	ClientPublic string
	ServerPublic string
	Scrambling   string
	State        SrpState
	Epoch        int
	ClientProof  []byte
	ServerProof  []byte
}

// SrpStats reports registry, handshake and session counters.
type SrpStats struct {
	Accounts   int
	Handshakes int
	Sessions   int
	Failures   int
	Unlocks    int
}

type accountRecord struct {
	credential     Credential
	failedAttempts int
}

type handshakeRecord struct {
	handshake    Handshake
	serverSecret *big.Int
	sessionKey   []byte
	createdAt    time.Time
	finishedAt   time.Time
}

// SrpVerifierExchange owns registered verifiers, per-account attempt budgets
// and the handshakes that have not been closed.
type SrpVerifierExchange struct {
	cfg          SrpConfig
	group        *srpwire.Group
	groupErr     error
	mu           sync.Mutex
	epoch        int
	accounts     map[string]*accountRecord
	generations  map[string]map[int]Credential
	bindings     map[string]map[int][]byte
	attempts     map[string]map[int]int
	pending      map[string]int
	handshakes   map[string]*handshakeRecord
	aborted      map[string]time.Time
	abortedOrder []string
	abortedHead  int
	stats        SrpStats
}

// NewSrpVerifierExchange builds an empty verifier registry.
func NewSrpVerifierExchange(cfg SrpConfig) *SrpVerifierExchange {
	group, groupErr := srpwire.ParseGroup(cfg.Prime, cfg.Generator, cfg.ModulusBits)
	return &SrpVerifierExchange{
		cfg:          cfg,
		group:        group,
		groupErr:     groupErr,
		accounts:     make(map[string]*accountRecord),
		generations:  make(map[string]map[int]Credential),
		bindings:     make(map[string]map[int][]byte),
		attempts:     make(map[string]map[int]int),
		pending:      make(map[string]int),
		handshakes:   make(map[string]*handshakeRecord),
		aborted:      make(map[string]time.Time),
		abortedOrder: make([]string, 0),
	}
}

// Config returns the group parameters and budgets the registry was built with.
func (e *SrpVerifierExchange) Config() SrpConfig {
	return e.cfg
}

// FingerprintGroup derives the deterministic fingerprint of one group.
func FingerprintGroup(prime, generator string) (string, error) {
	group, err := srpwire.ParseGroup(prime, generator, 0)
	if err != nil {
		return "", ErrGroupParams
	}
	return group.Fingerprint, nil
}

// SetEpoch moves the logical time window used for attempt budgets.
func (e *SrpVerifierExchange) SetEpoch(epoch int) {
	e.mu.Lock()
	e.epoch = epoch
	e.mu.Unlock()
}

// Credential returns a copy of one account's current verifier record.
func (e *SrpVerifierExchange) Credential(account string) (Credential, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	record, ok := e.accounts[account]
	if !ok {
		return Credential{}, false
	}
	return record.credential, true
}

// Stats returns a consistent copy of all registry counters.
func (e *SrpVerifierExchange) Stats() SrpStats {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stats
}
