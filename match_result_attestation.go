package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering servers and settling match results.
var (
	ErrInvalidRequest    = errors.New("invalid request")
	ErrServerNotFound    = errors.New("server not registered")
	ErrServerExists      = errors.New("server already registered")
	ErrKeyVersion        = errors.New("result was signed with another key version")
	ErrSignatureMismatch = errors.New("result signature does not match")
	ErrResultExpired     = errors.New("match result is outside the accepted window")
	ErrDuplicateResult   = errors.New("match already settled")
	ErrScoreRange        = errors.New("score outside the allowed range")
	ErrPlayerSet         = errors.New("player set and score set do not match")
	ErrPendingFull       = errors.New("settlement queue is full")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// AttestationConfig carries the time window, score bounds and queue capacity.
type AttestationConfig struct {
	MaxClockSkewSec int64
	ResultTTLSec    int64
	MaxPending      int
	MinScore        int
	MaxScore        int
}

// AttestationKey is the active signing key of one match server.
type AttestationKey struct {
	ServerID string
	Version  int
	Active   bool
}

// MatchResult is one signed result submitted by a match server.
type MatchResult struct {
	MatchID    string
	ServerID   string
	KeyVersion int
	IssuedAt   int64
	Players    []string
	Scores     map[string]int
	Nonce      string
	Signature  string
}

// SettledResult is the stored settlement of one match.
type SettledResult struct {
	MatchID   string
	ServerID  string
	Players   []string
	Scores    map[string]int
	SettledAt int64
}

// AttestationStats reports server, submission and settlement counters.
type AttestationStats struct {
	Servers   int
	Submitted int
	Settled   int
	Rejected  int
	Replays   int
	Purged    int
}

// MatchResultAttestation owns server keys and settled match results.
type MatchResultAttestation struct {
	cfg AttestationConfig
	mu  sync.Mutex
}

// NewMatchResultAttestation builds an empty attestation registry.
func NewMatchResultAttestation(cfg AttestationConfig) *MatchResultAttestation {
	return &MatchResultAttestation{cfg: cfg}
}

// Config returns the configured window, score bounds and queue capacity.
func (a *MatchResultAttestation) Config() AttestationConfig {
	return a.cfg
}

// RegisterServer registers one match server and starts its key at version one.
func (a *MatchResultAttestation) RegisterServer(serverID, secret string) (AttestationKey, error) {
	return AttestationKey{}, errNotImplemented
}

// RotateKey replaces the server secret and increments the key version.
func (a *MatchResultAttestation) RotateKey(serverID, secret string) (AttestationKey, error) {
	return AttestationKey{}, errNotImplemented
}

// ServerInfo returns the active key record of one server.
func (a *MatchResultAttestation) ServerInfo(serverID string) (AttestationKey, bool) {
	return AttestationKey{}, false
}

// CanonicalResult returns the deterministic byte form signed by the server.
func CanonicalResult(result MatchResult) string {
	return ""
}

// SignResult returns the signature for one result using the server secret.
func SignResult(result MatchResult, secret string) string {
	return ""
}

// SubmitResult verifies and settles one match result. A match identifier can
// settle at most once.
func (a *MatchResultAttestation) SubmitResult(result MatchResult, now int64) (SettledResult, error) {
	return SettledResult{}, errNotImplemented
}

// Result returns the stored settlement for one match.
func (a *MatchResultAttestation) Result(matchID string) (SettledResult, bool) {
	return SettledResult{}, false
}

// Pending reports how many settlement records are currently stored.
func (a *MatchResultAttestation) Pending() int {
	return 0
}

// PurgeExpired removes settlement records past their retention window and
// reports how many were removed.
func (a *MatchResultAttestation) PurgeExpired(now int64) int {
	return 0
}

// Stats reports server, submission and settlement counters.
func (a *MatchResultAttestation) Stats() AttestationStats {
	return AttestationStats{}
}

// Snapshot exports server keys, settlement records and counters.
func (a *MatchResultAttestation) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the registry state from a snapshot.
func (a *MatchResultAttestation) Restore(data []byte) error {
	return errNotImplemented
}
