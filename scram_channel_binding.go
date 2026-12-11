package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the scram gate.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrCredentialExists   = errors.New("credential already registered")
	ErrCredentialNotFound = errors.New("credential not found")
	ErrCredentialRevoked  = errors.New("credential revoked")
	ErrIterationTooLow    = errors.New("iteration count below the minimum")
	ErrIterationStale     = errors.New("iteration count did not advance")
	ErrExchangeNotFound   = errors.New("exchange not found")
	ErrExchangeConsumed   = errors.New("exchange already completed")
	ErrProofMismatch      = errors.New("client proof mismatch")
	ErrBindingMismatch    = errors.New("channel binding mismatch")
	ErrGenerationMismatch = errors.New("credential generation mismatch")
	ErrCredentialCap      = errors.New("credential capacity exhausted")
	ErrExchangeCap        = errors.New("exchange capacity exhausted")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Credential and exchange states kept by the gate.
const (
	SCRAMCredentialActive  = "active"
	SCRAMCredentialRevoked = "revoked"
	ExchangePending        = "pending"
	ExchangeCompleted      = "completed"
	ExchangeCancelled      = "cancelled"
)

// SCRAMConfig bounds one scram gate.
type SCRAMConfig struct {
	MaxCredentials int
	MaxExchanges   int
	MinIterations  uint64
	MaxComparisons int
}

// SCRAMCredential is the externally visible state of one scram credential.
type SCRAMCredential struct {
	User       string
	Iterations uint64
	Generation uint64
	State      string
}

// SCRAMExchange is one in-flight authentication exchange.
type SCRAMExchange struct {
	ID    string
	User  string
	Round uint64
	State string
}

// SCRAMClaim is the outcome of one accepted proof.
type SCRAMClaim struct {
	User       string
	Generation uint64
	Binding    string
}

// SCRAMStats counts the activity of one gate.
type SCRAMStats struct {
	Users                int
	Credentials          int
	ActiveCredentials    int
	Exchanges            int
	Completed            int
	Rejected             int
	Replays              int
	BindingMismatches    int
	GenerationMismatches int
	Comparisons          int
}

// SCRAMGate tracks scram credentials, their iteration generations and the
// one-shot exchanges used to verify client proofs.
type SCRAMGate struct {
	cfg         SCRAMConfig
	mu          sync.Mutex
	gen         uint64
	credentials map[string]*credentialEntry
	exchanges   map[string]*exchangeEntry
	stats       SCRAMStats
}

// credentialEntry is one credential and the state that is not part of its
// public view.
type credentialEntry struct {
	credential SCRAMCredential
	password   string
	salt       string
}

// exchangeEntry is one exchange and the state that is not part of its public
// view.
type exchangeEntry struct {
	exchange SCRAMExchange
	binding  string
}

// NewSCRAMGate builds an empty gate with the given bounds.
func NewSCRAMGate(cfg SCRAMConfig) *SCRAMGate {
	return &SCRAMGate{
		cfg:         cfg,
		credentials: make(map[string]*credentialEntry),
		exchanges:   make(map[string]*exchangeEntry),
	}
}

// Configure replaces the bounds of the gate.
func (g *SCRAMGate) Configure(cfg SCRAMConfig) error {
	return errNotImplemented
}

// Config returns the bounds the gate was built with.
func (g *SCRAMGate) Config() SCRAMConfig {
	return g.cfg
}

// RegisterCredential records one scram credential.
func (g *SCRAMGate) RegisterCredential(user, password string, iterations uint64) (SCRAMCredential, error) {
	return SCRAMCredential{}, errNotImplemented
}

// RotateIterations advances the iteration generation of one credential.
func (g *SCRAMGate) RotateIterations(user string, iterations uint64) (SCRAMCredential, error) {
	return SCRAMCredential{}, errNotImplemented
}

// RevokeCredential revokes one credential.
func (g *SCRAMGate) RevokeCredential(user string) error {
	return errNotImplemented
}

// ActivateCredential brings one revoked credential back into service.
func (g *SCRAMGate) ActivateCredential(user string) error {
	return errNotImplemented
}

// CredentialView returns the public view of one credential.
func (g *SCRAMGate) CredentialView(user string) (SCRAMCredential, bool) {
	return SCRAMCredential{}, false
}

// BeginExchange starts one authentication exchange with a channel binding.
func (g *SCRAMGate) BeginExchange(user, binding string, round uint64) (SCRAMExchange, error) {
	return SCRAMExchange{}, errNotImplemented
}

// CancelExchange cancels one pending exchange.
func (g *SCRAMGate) CancelExchange(exchangeID string) error {
	return errNotImplemented
}

// ClientProof derives the proof a client would send for one exchange.
func (g *SCRAMGate) ClientProof(user, exchangeID, password, binding string) (string, error) {
	return "", errNotImplemented
}

// VerifyProof checks one client proof and completes the exchange.
func (g *SCRAMGate) VerifyProof(user, exchangeID string, generation uint64, binding, proof string) (SCRAMClaim, error) {
	return SCRAMClaim{}, errNotImplemented
}

// ExchangeView returns the public view of one exchange.
func (g *SCRAMGate) ExchangeView(exchangeID string) (SCRAMExchange, bool) {
	return SCRAMExchange{}, false
}

// UserExchanges lists the exchanges started for one user.
func (g *SCRAMGate) UserExchanges(user string) ([]SCRAMExchange, error) {
	return nil, errNotImplemented
}

// PurgeUser removes one credential and every exchange of a user.
func (g *SCRAMGate) PurgeUser(user string) (int, error) {
	return 0, errNotImplemented
}

// UserCount reports how many credentials are retained.
func (g *SCRAMGate) UserCount() int {
	return 0
}

// ActiveCredentialCount reports how many credentials are active.
func (g *SCRAMGate) ActiveCredentialCount() int {
	return 0
}

// ExchangeCount reports how many exchanges are retained.
func (g *SCRAMGate) ExchangeCount() int {
	return 0
}

// IsPending reports whether one exchange is still pending.
func (g *SCRAMGate) IsPending(exchangeID string) bool {
	return false
}

// Generation reports how many iteration generations the gate has advanced.
func (g *SCRAMGate) Generation() uint64 {
	return 0
}

// Stats reports the counters of the gate.
func (g *SCRAMGate) Stats() SCRAMStats {
	return SCRAMStats{}
}

// Snapshot exports the credentials, exchanges, bindings and counters.
func (g *SCRAMGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state with a snapshot.
func (g *SCRAMGate) Restore(data []byte) error {
	return errNotImplemented
}

// scramSnapshot is the serialized form written by Snapshot.
type scramSnapshot struct {
	Config      SCRAMConfig
	Generation  uint64
	Credentials []SCRAMCredential
	Secrets     map[string]string
	Salts       map[string]string
	Exchanges   []SCRAMExchange
	Bindings    map[string]string
	Stats       SCRAMStats
}

// marshalSCRAMSnapshot encodes a snapshot.
func marshalSCRAMSnapshot(snap scramSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validSCRAMConfig reports whether the bounds are usable.
func validSCRAMConfig(cfg SCRAMConfig) bool {
	return cfg.MaxCredentials > 0 && cfg.MaxExchanges > 0 && cfg.MinIterations > 0 && cfg.MaxComparisons > 0
}
