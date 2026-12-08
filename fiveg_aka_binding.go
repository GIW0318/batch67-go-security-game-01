package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while issuing and consuming authentication vectors.
var (
	ErrInvalidConfig          = errors.New("invalid aka config")
	ErrInvalidTerminal        = errors.New("invalid terminal registration")
	ErrTerminalExists         = errors.New("terminal already registered")
	ErrTerminalUnknown        = errors.New("terminal not registered")
	ErrInvalidNetwork         = errors.New("invalid serving network name")
	ErrVectorUnknown          = errors.New("authentication vector is unknown")
	ErrVectorConsumed         = errors.New("authentication vector already consumed")
	ErrVectorExpired          = errors.New("authentication vector expired")
	ErrNetworkBindingMismatch = errors.New("vector is not bound to this serving network")
	ErrResponseMismatch       = errors.New("authentication response mismatch")
	ErrResyncRequired         = errors.New("sequence number outside the terminal window")
	ErrResyncRejected         = errors.New("resync sequence number rejected")
	ErrResyncBudget           = errors.New("resync attempt budget exceeded")
	ErrDeriveParams           = errors.New("key derivation parameters mismatch")
	ErrOverBudget             = errors.New("vector or counter budget exceeded")
	ErrBadSnapshot            = errors.New("malformed aka snapshot")
)

// AuthVector is one home-network authentication vector.
type AuthVector struct {
	Subscription     string
	Sequence         uint64
	ServingNetwork   string
	Token            string
	ExpectedResponse string
	ExpiresAt        int64
	Generation       int
}

// AkaResult is the outcome of one accepted authentication.
type AkaResult struct {
	Subscription   string
	ServingNetwork string
	Sequence       uint64
	Keys           []string
	Generation     int
}

// AkaConfig carries the home network name and every hard limit.
type AkaConfig struct {
	HomeNetwork      string
	MaxSubscriptions int
	SequenceWindow   uint64
	MaxResyncs       int
	MaxVectors       int
	VectorLifetime   int64
	MaxDeriveLayers  int
	MaxCounter       uint64
}

// AkaStats reports vectors, resyncs and derived key totals.
type AkaStats struct {
	Subscriptions   int
	VectorsIssued   int
	VectorsConsumed int
	AuthOK          int
	AuthFailed      int
	Resyncs         int
	KeysDerived     int
}

// FiveGAkaBinding owns terminal registrations, vectors and the derivation
// chain.
type FiveGAkaBinding struct {
	cfg AkaConfig
	mu  sync.Mutex
}

// NewFiveGAkaBinding builds an empty binding with the given limits.
func NewFiveGAkaBinding(cfg AkaConfig) *FiveGAkaBinding {
	return &FiveGAkaBinding{cfg: cfg}
}

// Config returns the limits the binding was built with.
func (f *FiveGAkaBinding) Config() AkaConfig {
	return f.cfg
}

// SetNow moves the logical clock used for vector expiry.
func (f *FiveGAkaBinding) SetNow(now int64) {
}

// RegisterTerminal registers one subscription and its home-network key.
func (f *FiveGAkaBinding) RegisterTerminal(subscription, homeKey string) error {
	return errNotImplemented
}

// IssueVector derives a fresh vector for a registered terminal.
func (f *FiveGAkaBinding) IssueVector(subscription, servingNetwork string) (AuthVector, error) {
	return AuthVector{}, errNotImplemented
}

// VerifyAndConsume checks binding, freshness and response, then consumes the
// vector and returns the derived key chain.
func (f *FiveGAkaBinding) VerifyAndConsume(v AuthVector, servingNetwork, response string) (AkaResult, error) {
	return AkaResult{}, errNotImplemented
}

// Resync accepts the terminal sequence number and issues a fresh vector.
func (f *FiveGAkaBinding) Resync(subscription, servingNetwork string, terminalSequence uint64) (AuthVector, error) {
	return AuthVector{}, errNotImplemented
}

// DeriveKeys builds the two-layer key chain for one serving network and
// counter.
func (f *FiveGAkaBinding) DeriveKeys(v AuthVector, servingNetwork string, counter uint64) ([]string, error) {
	return nil, errNotImplemented
}

// TerminalSequence returns the highest sequence number the terminal accepted.
func (f *FiveGAkaBinding) TerminalSequence(subscription string) (uint64, error) {
	return 0, errNotImplemented
}

// PendingVectors reports how many issued vectors were not consumed yet.
func (f *FiveGAkaBinding) PendingVectors() int {
	return 0
}

// Stats reports vector, resync and derivation counters.
func (f *FiveGAkaBinding) Stats() AkaStats {
	return AkaStats{}
}

// Snapshot exports registrations, sequence state, consumed vectors and
// counters.
func (f *FiveGAkaBinding) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole binding state from a snapshot.
func (f *FiveGAkaBinding) Restore(data []byte) error {
	return errNotImplemented
}
