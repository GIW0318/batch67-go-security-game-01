package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Errors reported by the revocation cache.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTokenNotFound   = errors.New("token not found")
	ErrTokenCap        = errors.New("token capacity exhausted")
	ErrRecallCap       = errors.New("recall capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Verdict reasons recorded during token verification.
const (
	ReasonValid       = "valid"
	ReasonRecalled    = "recalled"
	ReasonEpochClosed = "epoch-closed"
)

// RevocationConfig bounds one revocation cache.
type RevocationConfig struct {
	MaxTokens      int
	MaxRevocations int
	OverlapEpochs  uint64
	LifetimeEpochs uint64
}

// Token is one issued session token.
type Token struct {
	ID      string
	Subject string
	Epoch   uint64
}

// RevocationRecord is one recall record kept for a token.
type RevocationRecord struct {
	TokenID string
	Epoch   uint64
	Reason  string
}

// Verdict is the disposition of one verification.
type Verdict struct {
	Valid        bool
	Reason       string
	CurrentEpoch uint64
	TokenEpoch   uint64
}

// RevocationStats counts the activity of one cache.
type RevocationStats struct {
	Epoch    uint64
	Tokens   int
	Recalls  int
	Revoked  int
	Accepted int
	Rejected int
	Swept    int
}

// RevocationCache keeps issued tokens and the recall records of every epoch.
type RevocationCache struct {
	cfg      RevocationConfig
	mu       sync.Mutex
	epoch    uint64
	seq      uint64
	tokens   map[string]Token
	recalled map[string]RevocationRecord
	byEpoch  map[uint64]map[string]struct{}
	stats    RevocationStats
}

// NewRevocationCache builds an empty cache at the first epoch.
func NewRevocationCache(cfg RevocationConfig) *RevocationCache {
	return &RevocationCache{
		cfg:      cfg,
		epoch:    1,
		tokens:   make(map[string]Token),
		recalled: make(map[string]RevocationRecord),
		byEpoch:  make(map[uint64]map[string]struct{}),
	}
}

// Configure replaces the bounds of the cache.
func (c *RevocationCache) Configure(cfg RevocationConfig) error {
	if !validRevocationConfig(cfg) {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	return nil
}

// Config returns the bounds the cache was built with.
func (c *RevocationCache) Config() RevocationConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Mint issues one token for a subject in the current epoch.
func (c *RevocationCache) Mint(subject string) (Token, error) {
	if strings.TrimSpace(subject) == "" {
		return Token{}, ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.tokens) >= c.cfg.MaxTokens {
		return Token{}, ErrTokenCap
	}
	c.seq++
	token := Token{
		ID:      fmt.Sprintf("tok-%d-%d", c.epoch, c.seq),
		Subject: subject,
		Epoch:   c.epoch,
	}
	c.tokens[token.ID] = token
	if c.byEpoch[token.Epoch] == nil {
		c.byEpoch[token.Epoch] = make(map[string]struct{})
	}
	c.byEpoch[token.Epoch][token.ID] = struct{}{}
	return token, nil
}

// Recall records one token as revoked from the current epoch on.
func (c *RevocationCache) Recall(tokenID, reason string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.tokens[tokenID]; !ok {
		return ErrTokenNotFound
	}
	if _, ok := c.recalled[tokenID]; ok {
		return nil
	}
	if len(c.recalled) >= c.cfg.MaxRevocations {
		return ErrRecallCap
	}
	c.recalled[tokenID] = RevocationRecord{
		TokenID: tokenID,
		Epoch:   c.epoch,
		Reason:  reason,
	}
	c.stats.Recalls++
	return nil
}

// Admit reports whether one token may still be used.
func (c *RevocationCache) Admit(tokenID string) (Verdict, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	token, ok := c.tokens[tokenID]
	if !ok {
		return Verdict{}, ErrTokenNotFound
	}
	verdict := Verdict{CurrentEpoch: c.epoch, TokenEpoch: token.Epoch}
	if c.epoch > token.Epoch && c.epoch-token.Epoch > c.cfg.OverlapEpochs {
		verdict.Reason = ReasonEpochClosed
		c.stats.Rejected++
		return verdict, nil
	}
	if _, revoked := c.recalled[tokenID]; revoked {
		verdict.Reason = ReasonRecalled
		c.stats.Rejected++
		return verdict, nil
	}
	verdict.Valid = true
	verdict.Reason = ReasonValid
	c.stats.Accepted++
	return verdict, nil
}

// AdvanceEpoch moves the cache to the next epoch and returns it.
func (c *RevocationCache) AdvanceEpoch() (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epoch++
	return c.epoch, nil
}

// SweepExpired drops tokens and recalls that fell outside the retention window.
func (c *RevocationCache) SweepExpired() (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	swept := 0
	for id, token := range c.tokens {
		if c.epoch > token.Epoch && c.epoch-token.Epoch >= c.cfg.LifetimeEpochs {
			delete(c.tokens, id)
			delete(c.byEpoch[token.Epoch], id)
			if len(c.byEpoch[token.Epoch]) == 0 {
				delete(c.byEpoch, token.Epoch)
			}
			swept++
		}
	}
	for id, record := range c.recalled {
		_, tokenKept := c.tokens[id]
		expired := c.epoch > record.Epoch && c.epoch-record.Epoch >= c.cfg.LifetimeEpochs
		if !tokenKept || expired {
			delete(c.recalled, id)
			swept++
		}
	}
	c.stats.Swept += swept
	return swept, nil
}

// Token returns one issued token.
func (c *RevocationCache) Token(tokenID string) (Token, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	token, ok := c.tokens[tokenID]
	return token, ok
}

// RecallRecord returns the recall record of one token.
func (c *RevocationCache) RecallRecord(tokenID string) (RevocationRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, ok := c.recalled[tokenID]
	return record, ok
}

// RevokedCount reports how many tokens are currently revoked.
func (c *RevocationCache) RevokedCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.recalled)
}

// Stats reports the counters of the cache.
func (c *RevocationCache) Stats() RevocationStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Epoch = c.epoch
	stats.Tokens = len(c.tokens)
	stats.Revoked = len(c.recalled)
	return stats
}

// Snapshot exports tokens, recall records, epochs and counters.
func (c *RevocationCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	snap := revocationSnapshot{
		Config:   c.cfg,
		Epoch:    c.epoch,
		Seq:      c.seq,
		Tokens:   make([]Token, 0, len(c.tokens)),
		Recalled: make([]RevocationRecord, 0, len(c.recalled)),
		Index:    make(map[uint64][]string, len(c.byEpoch)),
		Stats: RevocationStats{
			Epoch:    c.epoch,
			Tokens:   len(c.tokens),
			Recalls:  c.stats.Recalls,
			Revoked:  len(c.recalled),
			Accepted: c.stats.Accepted,
			Rejected: c.stats.Rejected,
			Swept:    c.stats.Swept,
		},
	}
	for _, token := range c.tokens {
		snap.Tokens = append(snap.Tokens, token)
	}
	for _, record := range c.recalled {
		snap.Recalled = append(snap.Recalled, record)
	}
	for epoch, ids := range c.byEpoch {
		for id := range ids {
			snap.Index[epoch] = append(snap.Index[epoch], id)
		}
	}
	return marshalRevocationSnapshot(snap)
}

// Restore replaces the whole cache state with a snapshot.
func (c *RevocationCache) Restore(data []byte) error {
	var snap revocationSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if !validRevocationConfig(snap.Config) || snap.Epoch == 0 {
		return ErrBadSnapshot
	}
	tokens := make(map[string]Token, len(snap.Tokens))
	byEpoch := make(map[uint64]map[string]struct{})
	for _, token := range snap.Tokens {
		if token.ID == "" {
			return ErrBadSnapshot
		}
		tokens[token.ID] = token
		if byEpoch[token.Epoch] == nil {
			byEpoch[token.Epoch] = make(map[string]struct{})
		}
		byEpoch[token.Epoch][token.ID] = struct{}{}
	}
	recalled := make(map[string]RevocationRecord, len(snap.Recalled))
	for _, record := range snap.Recalled {
		if record.TokenID == "" {
			return ErrBadSnapshot
		}
		recalled[record.TokenID] = record
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = snap.Config
	c.epoch = snap.Epoch
	c.seq = snap.Seq
	c.tokens = tokens
	c.recalled = recalled
	c.byEpoch = byEpoch
	c.stats = snap.Stats
	return nil
}

// revocationSnapshot is the serialized form written by Snapshot.
type revocationSnapshot struct {
	Config   RevocationConfig
	Epoch    uint64
	Seq      uint64
	Tokens   []Token
	Recalled []RevocationRecord
	Index    map[uint64][]string
	Stats    RevocationStats
}

// marshalRevocationSnapshot encodes a snapshot.
func marshalRevocationSnapshot(snap revocationSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validRevocationConfig reports whether the bounds are usable.
func validRevocationConfig(cfg RevocationConfig) bool {
	return cfg.MaxTokens > 0 && cfg.MaxRevocations > 0 && cfg.LifetimeEpochs > 0
}
