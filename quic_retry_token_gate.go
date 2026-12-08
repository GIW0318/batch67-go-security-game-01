package task

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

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
	cfg    QUICConfig
	mu     sync.Mutex
	tokens map[string]QUICRetryToken
	stats  QUICRetryStats
	seq    uint64
}

// NewQUICRetryTokenGate builds an empty token gate with the supplied limits.
func NewQUICRetryTokenGate(cfg QUICConfig) *QUICRetryTokenGate {
	return &QUICRetryTokenGate{
		cfg:    cfg,
		tokens: make(map[string]QUICRetryToken),
	}
}

// Config returns the configured lifetime, skew and capacity.
func (g *QUICRetryTokenGate) Config() QUICConfig {
	return g.cfg
}

// IssueToken creates a token bound to one client address and one original
// connection identifier. The token expires after the configured lifetime.
func (g *QUICRetryTokenGate) IssueToken(clientAddr, originalDCID string, now int64) (QUICRetryToken, error) {
	if clientAddr == "" || originalDCID == "" {
		return QUICRetryToken{}, ErrInvalidRequest
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cfg.MaxTokens > 0 && len(g.tokens) >= g.cfg.MaxTokens {
		g.stats.Rejected++
		return QUICRetryToken{}, ErrTokenTableFull
	}
	value := g.nextTokenValueLocked()
	token := QUICRetryToken{
		Value:        value,
		ClientAddr:   clientAddr,
		OriginalDCID: originalDCID,
		IssuedAt:     now,
		ExpiresAt:    now + g.cfg.TokenTTLSec,
	}
	g.tokens[value] = token
	g.stats.Issued++
	return token, nil
}

// nextTokenValueLocked returns a random token value that is not present in
// the table. The caller must hold g.mu.
func (g *QUICRetryTokenGate) nextTokenValueLocked() string {
	for {
		buf := make([]byte, 16)
		if _, err := rand.Read(buf); err != nil {
			g.seq++
			return fmt.Sprintf("seq-%d", g.seq)
		}
		value := hex.EncodeToString(buf)
		if _, taken := g.tokens[value]; !taken {
			return value
		}
	}
}

// checkLocked verifies token state, address binding, connection binding and
// expiry. The caller must hold g.mu.
func (g *QUICRetryTokenGate) checkLocked(value, clientAddr, originalDCID string, now int64) (QUICRetryToken, error) {
	token, ok := g.tokens[value]
	if !ok {
		return QUICRetryToken{}, ErrTokenUnknown
	}
	if token.Revoked {
		return QUICRetryToken{}, ErrTokenRevoked
	}
	if now > token.ExpiresAt {
		return QUICRetryToken{}, ErrTokenExpired
	}
	if token.Uses > 0 {
		return QUICRetryToken{}, ErrTokenReused
	}
	if token.ClientAddr != clientAddr {
		return QUICRetryToken{}, ErrAddressMismatch
	}
	if token.OriginalDCID != originalDCID {
		return QUICRetryToken{}, ErrDCIDMismatch
	}
	return token, nil
}

// ValidateToken checks token state, address binding, connection binding and
// expiry without consuming the token.
func (g *QUICRetryTokenGate) ValidateToken(value, clientAddr, originalDCID string, now int64) (QUICRetryToken, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	token, err := g.checkLocked(value, clientAddr, originalDCID, now)
	if err != nil {
		g.stats.Rejected++
		return QUICRetryToken{}, err
	}
	g.stats.Validated++
	return token, nil
}

// RedeemToken performs the same checks as ValidateToken and then consumes the
// token exactly once.
func (g *QUICRetryTokenGate) RedeemToken(value, clientAddr, originalDCID string, now int64) (QUICRetryToken, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	token, err := g.checkLocked(value, clientAddr, originalDCID, now)
	if err != nil {
		g.stats.Rejected++
		return QUICRetryToken{}, err
	}
	token.Uses++
	g.tokens[value] = token
	g.stats.Redeemed++
	return token, nil
}

// TokenInfo returns a copy of one issued token.
func (g *QUICRetryTokenGate) TokenInfo(value string) (QUICRetryToken, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	token, ok := g.tokens[value]
	return token, ok
}

// RevokeToken marks one issued token as unusable.
func (g *QUICRetryTokenGate) RevokeToken(value string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	token, ok := g.tokens[value]
	if !ok {
		return ErrTokenUnknown
	}
	token.Revoked = true
	g.tokens[value] = token
	return nil
}

// PurgeExpired removes expired tokens and reports how many were removed.
func (g *QUICRetryTokenGate) PurgeExpired(now int64) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	removed := 0
	for value, token := range g.tokens {
		if now > token.ExpiresAt {
			delete(g.tokens, value)
			removed++
		}
	}
	g.stats.Purged += removed
	return removed
}

// Stats reports issuance, validation, redemption and rejection counters.
func (g *QUICRetryTokenGate) Stats() QUICRetryStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

type quicRetrySnapshot struct {
	Tokens []QUICRetryToken `json:"tokens"`
	Stats  QUICRetryStats   `json:"stats"`
}

// Snapshot exports issued tokens and counters.
func (g *QUICRetryTokenGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	snap := quicRetrySnapshot{
		Tokens: make([]QUICRetryToken, 0, len(g.tokens)),
		Stats:  g.stats,
	}
	for _, token := range g.tokens {
		snap.Tokens = append(snap.Tokens, token)
	}
	return json.Marshal(snap)
}

// Restore replaces the gate state from a snapshot.
func (g *QUICRetryTokenGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snap quicRetrySnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	tokens := make(map[string]QUICRetryToken, len(snap.Tokens))
	for _, token := range snap.Tokens {
		if token.Value == "" {
			return ErrBadSnapshot
		}
		tokens[token.Value] = token
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tokens = tokens
	g.stats = snap.Stats
	return nil
}
