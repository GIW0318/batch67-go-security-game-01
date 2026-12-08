package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while issuing, validating and redeeming retry tokens.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrTokenUnknown    = errors.New("retry token not found")
	ErrTokenExpired    = errors.New("retry token expired")
	ErrAddressMismatch = errors.New("retry token bound to another address")
	ErrDCIDMismatch    = errors.New("retry token bound to another connection identifier")
	ErrTokenReused     = errors.New("retry token already redeemed")
	ErrTokenRevoked    = errors.New("retry token revoked")
	ErrTokenTableFull  = errors.New("retry token table is full")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// QUICConfig carries the token lifetime, clock skew and table capacity.
type QUICConfig struct {
	TokenTTLSec  int64
	ClockSkewSec int64
	MaxTokens    int
}

// QUICRetryToken is one issued retry token bound to a client address and the
// original destination connection identifier.
type QUICRetryToken struct {
	Value        string
	ClientAddr   string
	OriginalDCID string
	IssuedAt     int64
	ExpiresAt    int64
	Uses         int
	Revoked      bool
}

// QUICRetryStats reports issuance, validation, redemption and purge counters.
type QUICRetryStats struct {
	Issued    int
	Validated int
	Redeemed  int
	Rejected  int
	Purged    int
}

// QUICRetryTokenGate owns issued retry tokens and enforces single redemption.
type QUICRetryTokenGate struct {
	cfg QUICConfig
	mu  sync.Mutex
}

// NewQUICRetryTokenGate builds an empty token gate with the supplied limits.
func NewQUICRetryTokenGate(cfg QUICConfig) *QUICRetryTokenGate {
	return &QUICRetryTokenGate{cfg: cfg}
}

// Config returns the configured lifetime, skew and capacity.
func (g *QUICRetryTokenGate) Config() QUICConfig {
	return g.cfg
}

// IssueToken creates a token bound to one client address and one original
// connection identifier. The token expires after the configured lifetime.
func (g *QUICRetryTokenGate) IssueToken(clientAddr, originalDCID string, now int64) (QUICRetryToken, error) {
	return QUICRetryToken{}, errNotImplemented
}

// ValidateToken checks token state, address binding, connection binding and
// expiry without consuming the token.
func (g *QUICRetryTokenGate) ValidateToken(value, clientAddr, originalDCID string, now int64) (QUICRetryToken, error) {
	return QUICRetryToken{}, errNotImplemented
}

// RedeemToken performs the same checks as ValidateToken and then consumes the
// token exactly once.
func (g *QUICRetryTokenGate) RedeemToken(value, clientAddr, originalDCID string, now int64) (QUICRetryToken, error) {
	return QUICRetryToken{}, errNotImplemented
}

// TokenInfo returns a copy of one issued token.
func (g *QUICRetryTokenGate) TokenInfo(value string) (QUICRetryToken, bool) {
	return QUICRetryToken{}, false
}

// RevokeToken marks one issued token as unusable.
func (g *QUICRetryTokenGate) RevokeToken(value string) error {
	return errNotImplemented
}

// PurgeExpired removes expired tokens and reports how many were removed.
func (g *QUICRetryTokenGate) PurgeExpired(now int64) int {
	return 0
}

// Stats reports issuance, validation, redemption and rejection counters.
func (g *QUICRetryTokenGate) Stats() QUICRetryStats {
	return QUICRetryStats{}
}

// Snapshot exports issued tokens and counters.
func (g *QUICRetryTokenGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the gate state from a snapshot.
func (g *QUICRetryTokenGate) Restore(data []byte) error {
	return errNotImplemented
}
