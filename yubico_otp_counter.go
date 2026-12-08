package task

import (
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// Errors reported while registering tokens and verifying one-time passwords.
var (
	ErrInvalidRegistration = errors.New("invalid token registration")
	ErrTokenExists         = errors.New("token already registered")
	ErrTokenNotFound       = errors.New("token not registered")
	ErrOtpRejected         = errors.New("one-time password rejected")
	ErrTokenFrozen         = errors.New("token frozen after clone evidence")
	ErrDailyLimit          = errors.New("token daily verification limit reached")
	ErrResyncRequired      = errors.New("counter outside resync window")
	ErrReRegisterDenied    = errors.New("token is not eligible for re-registration")
	ErrBadSnapshot         = errors.New("malformed snapshot")
)

// OtpConfig carries the resync window, daily verification bound, failure bound
// and allowed timestamp drift.
type OtpConfig struct {
	ResyncWindow  int
	DailyLimit    int
	MaxFailures   int
	TimestampSkew int
}

// TokenRegistration is the server side record of one hardware token.
type TokenRegistration struct {
	PublicID  string
	Key       []byte
	PrivateID string
	Counter   int
	Timestamp int
}

// TokenRecord is the externally visible state of a registered token.
type TokenRecord struct {
	PublicID       string
	Counter        int
	Timestamp      int
	Frozen         bool
	ResyncRequired bool
	Accepted       int
	Failed         int
	LastAcceptedAt time.Time
}

// OtpPayload is the decrypted content of one one-time password.
type OtpPayload struct {
	PublicID       string
	PrivateID      string
	Counter        int
	Timestamp      int
	SessionCounter int
}

// OtpResult reports the accepted counter and the advanced high-water mark.
type OtpResult struct {
	PublicID       string
	Counter        int
	Timestamp      int
	SessionCounter int
	HighWater      int
	Accepted       bool
}

// OtpStats reports the counters kept by the verifier.
type OtpStats struct {
	Tokens         int
	Frozen         int
	ResyncRequired int
	Accepted       int
	Rejected       int
	Duplicates     int
}

type tokenState struct {
	mu             sync.Mutex
	record         TokenRecord
	key            []byte
	aead           cipher.AEAD
	privateID      string
	acceptedDay    string
	acceptedToday  int
	lastPayload    OtpPayload
	hasLastPayload bool
}

type snapshotDocument struct {
	Version int             `json:"version"`
	Stats   snapshotStats   `json:"stats"`
	Tokens  []snapshotToken `json:"tokens"`
}

type snapshotStats struct {
	Accepted   int64 `json:"accepted"`
	Rejected   int64 `json:"rejected"`
	Duplicates int64 `json:"duplicates"`
}

type snapshotToken struct {
	PublicID       string     `json:"public_id"`
	Key            []byte     `json:"key"`
	PrivateID      string     `json:"private_id"`
	Counter        int        `json:"counter"`
	Timestamp      int        `json:"timestamp"`
	Frozen         bool       `json:"frozen"`
	ResyncRequired bool       `json:"resync_required"`
	Accepted       int        `json:"accepted"`
	Failed         int        `json:"failed"`
	LastAcceptedAt time.Time  `json:"last_accepted_at"`
	AcceptedDay    string     `json:"accepted_day"`
	AcceptedToday  int        `json:"accepted_today"`
	LastPayload    OtpPayload `json:"last_payload"`
	HasLastPayload bool       `json:"has_last_payload"`
}

// YubicoOtpCounter verifies hardware one-time passwords against the registered
// public identifier, private identifier and monotonic usage counter.
type YubicoOtpCounter struct {
	cfg         OtpConfig
	mu          sync.RWMutex
	nowMu       sync.RWMutex
	now         time.Time
	tokens      map[string]*tokenState
	accepted    atomic.Int64
	rejected    atomic.Int64
	duplicates  atomic.Int64
	verifyCalls atomic.Int64
	decryptOps  atomic.Int64
}

const otpDayLayout = "2006-01-02"

// NewYubicoOtpCounter builds an empty verifier.
func NewYubicoOtpCounter(cfg OtpConfig) *YubicoOtpCounter {
	return &YubicoOtpCounter{
		cfg:    cfg,
		tokens: map[string]*tokenState{},
	}
}

// Config returns the limits the verifier was built with.
func (c *YubicoOtpCounter) Config() OtpConfig {
	return c.cfg
}

// SetNow moves the module clock used for daily counters and accepted-at marks.
func (c *YubicoOtpCounter) SetNow(now time.Time) {
	c.nowMu.Lock()
	c.now = now
	c.nowMu.Unlock()
}

func (c *YubicoOtpCounter) currentTime() time.Time {
	c.nowMu.RLock()
	now := c.now
	c.nowMu.RUnlock()
	if now.IsZero() {
		return time.Now()
	}
	return now
}

// VerifyCalls returns the total number of Verify invocations.
func (c *YubicoOtpCounter) VerifyCalls() int64 {
	return c.verifyCalls.Load()
}

// DecryptOperations returns the total number of authenticated OTP opens.
func (c *YubicoOtpCounter) DecryptOperations() int64 {
	return c.decryptOps.Load()
}

func validateRegistration(reg TokenRegistration) error {
	if reg.PublicID == "" || reg.PrivateID == "" {
		return ErrInvalidRegistration
	}
	if len(reg.PublicID) > maxIdentifierLength || len(reg.PrivateID) > maxIdentifierLength {
		return ErrInvalidRegistration
	}
	switch len(reg.Key) {
	case 16, 24, 32:
		return nil
	default:
		return ErrInvalidRegistration
	}
}

func (c *YubicoOtpCounter) tokenFor(publicID string) *tokenState {
	c.mu.RLock()
	state := c.tokens[publicID]
	c.mu.RUnlock()
	return state
}

// Register records one hardware token with its key, private identifier and
// initial counter high-water mark.
func (c *YubicoOtpCounter) Register(reg TokenRegistration) (TokenRecord, error) {
	if err := validateRegistration(reg); err != nil {
		return TokenRecord{}, err
	}
	aead, err := newOTPAEAD(reg.Key)
	if err != nil {
		return TokenRecord{}, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tokens == nil {
		c.tokens = map[string]*tokenState{}
	}
	if _, exists := c.tokens[reg.PublicID]; exists {
		return TokenRecord{}, ErrTokenExists
	}

	now := c.currentTime()
	state := &tokenState{
		record: TokenRecord{
			PublicID:  reg.PublicID,
			Counter:   reg.Counter,
			Timestamp: reg.Timestamp,
		},
		key:           append([]byte(nil), reg.Key...),
		aead:          aead,
		privateID:     reg.PrivateID,
		acceptedDay:   now.Format(otpDayLayout),
		acceptedToday: 0,
	}
	c.tokens[reg.PublicID] = state

	state.mu.Lock()
	record := state.record
	state.mu.Unlock()
	return record, nil
}

func sameOtpPayload(first, second OtpPayload) bool {
	return first.PublicID == second.PublicID &&
		first.PrivateID == second.PrivateID &&
		first.Counter == second.Counter &&
		first.Timestamp == second.Timestamp &&
		first.SessionCounter == second.SessionCounter
}

func counterDistance(higher, lower int) uint64 {
	return uint64(higher) - uint64(lower)
}

func (c *YubicoOtpCounter) recordAuthenticationFailureLocked(state *tokenState) {
	state.record.Failed++
	if c.cfg.MaxFailures > 0 && state.record.Failed >= c.cfg.MaxFailures && !state.record.Frozen {
		state.record.Frozen = true
	}
}

// markStaleCounterLocked records replay or clone evidence. The caller holds
// state.mu, so comparison and the freeze transition are one atomic decision.
func (c *YubicoOtpCounter) markStaleCounterLocked(state *tokenState, payload OtpPayload, incoming, highWater int) bool {
	if incoming == highWater && state.hasLastPayload && !sameOtpPayload(state.lastPayload, payload) {
		state.record.Frozen = true
		return true
	}
	if incoming < highWater && c.cfg.ResyncWindow > 0 &&
		counterDistance(highWater, incoming) > uint64(c.cfg.ResyncWindow) {
		state.record.Frozen = true
		return true
	}
	return false
}

// Verify parses one one-time password, checks the private identifier and
// advances the usage counter high-water mark on success.
func (c *YubicoOtpCounter) Verify(otp string) (result OtpResult, err error) {
	c.verifyCalls.Add(1)
	defer func() {
		if err != nil {
			c.rejected.Add(1)
		}
	}()

	publicID, nonce, sealed, parseErr := parseOTPEnvelope(otp)
	state := c.tokenFor(publicID)
	if state == nil {
		return OtpResult{}, ErrOtpRejected
	}

	state.mu.Lock()
	defer state.mu.Unlock()

	if state.record.Frozen {
		return OtpResult{}, ErrTokenFrozen
	}
	if state.record.ResyncRequired {
		return OtpResult{}, ErrResyncRequired
	}
	if parseErr != nil {
		c.recordAuthenticationFailureLocked(state)
		return OtpResult{}, ErrOtpRejected
	}

	payload, openErr := openOTPEnvelope(state.aead, nonce, sealed)
	c.decryptOps.Add(1)
	if openErr != nil {
		c.recordAuthenticationFailureLocked(state)
		return OtpResult{}, ErrOtpRejected
	}
	if payload.PublicID != publicID || payload.PrivateID != state.privateID {
		c.recordAuthenticationFailureLocked(state)
		return OtpResult{}, ErrOtpRejected
	}

	now := c.currentTime()
	day := now.Format(otpDayLayout)
	if state.acceptedDay != day {
		state.acceptedDay = day
		state.acceptedToday = 0
	}

	highWater := state.record.Counter
	incoming := payload.Counter
	if incoming <= highWater {
		c.duplicates.Add(1)
		if c.markStaleCounterLocked(state, payload, incoming, highWater) {
			return OtpResult{}, ErrTokenFrozen
		}
		return OtpResult{}, ErrOtpRejected
	}
	if c.cfg.ResyncWindow > 0 && counterDistance(incoming, highWater) > uint64(c.cfg.ResyncWindow) {
		state.record.ResyncRequired = true
		return OtpResult{}, ErrResyncRequired
	}
	if c.cfg.DailyLimit > 0 && state.acceptedToday >= c.cfg.DailyLimit {
		return OtpResult{}, ErrDailyLimit
	}

	state.record.Counter = incoming
	state.record.Timestamp = payload.Timestamp
	state.record.Accepted++
	state.record.LastAcceptedAt = now
	state.acceptedToday++
	state.lastPayload = payload
	state.hasLastPayload = true
	c.accepted.Add(1)

	return OtpResult{
		PublicID:       publicID,
		Counter:        incoming,
		Timestamp:      payload.Timestamp,
		SessionCounter: payload.SessionCounter,
		HighWater:      incoming,
		Accepted:       true,
	}, nil
}

// Token returns a copy of the registered token state.
func (c *YubicoOtpCounter) Token(publicID string) (TokenRecord, bool) {
	state := c.tokenFor(publicID)
	if state == nil {
		return TokenRecord{}, false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.record, true
}

// Freeze marks a token as cloned evidence and blocks every later verification.
func (c *YubicoOtpCounter) Freeze(publicID string) error {
	state := c.tokenFor(publicID)
	if state == nil {
		return ErrTokenNotFound
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	state.record.Frozen = true
	return nil
}

// ReRegister replaces the key, private identifier and counters of a frozen or
// resync-blocked token.
func (c *YubicoOtpCounter) ReRegister(reg TokenRegistration) (TokenRecord, error) {
	if err := validateRegistration(reg); err != nil {
		return TokenRecord{}, err
	}
	state := c.tokenFor(reg.PublicID)
	if state == nil {
		return TokenRecord{}, ErrTokenNotFound
	}
	aead, err := newOTPAEAD(reg.Key)
	if err != nil {
		return TokenRecord{}, err
	}

	state.mu.Lock()
	defer state.mu.Unlock()
	if !state.record.Frozen && !state.record.ResyncRequired {
		return TokenRecord{}, ErrReRegisterDenied
	}

	now := c.currentTime()
	state.key = append([]byte(nil), reg.Key...)
	state.aead = aead
	state.privateID = reg.PrivateID
	state.record = TokenRecord{
		PublicID:  reg.PublicID,
		Counter:   reg.Counter,
		Timestamp: reg.Timestamp,
	}
	state.acceptedDay = now.Format(otpDayLayout)
	state.acceptedToday = 0
	state.lastPayload = OtpPayload{}
	state.hasLastPayload = false
	return state.record, nil
}

// Stats reports token, freeze, acceptance and replay counters.
func (c *YubicoOtpCounter) Stats() OtpStats {
	c.mu.RLock()
	tokenCount := len(c.tokens)
	states := make([]*tokenState, 0, tokenCount)
	for _, state := range c.tokens {
		states = append(states, state)
	}
	c.mu.RUnlock()

	frozen := 0
	resyncRequired := 0
	for _, state := range states {
		state.mu.Lock()
		if state.record.Frozen {
			frozen++
		}
		if state.record.ResyncRequired {
			resyncRequired++
		}
		state.mu.Unlock()
	}

	return OtpStats{
		Tokens:         tokenCount,
		Frozen:         frozen,
		ResyncRequired: resyncRequired,
		Accepted:       int(c.accepted.Load()),
		Rejected:       int(c.rejected.Load()),
		Duplicates:     int(c.duplicates.Load()),
	}
}

// Snapshot exports token registrations, counters, freeze marks and statistics.
func (c *YubicoOtpCounter) Snapshot() ([]byte, error) {
	c.mu.RLock()
	states := make([]*tokenState, 0, len(c.tokens))
	for _, state := range c.tokens {
		states = append(states, state)
	}
	c.mu.RUnlock()

	doc := snapshotDocument{
		Version: 1,
		Stats: snapshotStats{
			Accepted:   c.accepted.Load(),
			Rejected:   c.rejected.Load(),
			Duplicates: c.duplicates.Load(),
		},
		Tokens: make([]snapshotToken, 0, len(states)),
	}

	for _, state := range states {
		state.mu.Lock()
		doc.Tokens = append(doc.Tokens, snapshotToken{
			PublicID:       state.record.PublicID,
			Key:            append([]byte(nil), state.key...),
			PrivateID:      state.privateID,
			Counter:        state.record.Counter,
			Timestamp:      state.record.Timestamp,
			Frozen:         state.record.Frozen,
			ResyncRequired: state.record.ResyncRequired,
			Accepted:       state.record.Accepted,
			Failed:         state.record.Failed,
			LastAcceptedAt: state.record.LastAcceptedAt,
			AcceptedDay:    state.acceptedDay,
			AcceptedToday:  state.acceptedToday,
			LastPayload:    state.lastPayload,
			HasLastPayload: state.hasLastPayload,
		})
		state.mu.Unlock()
	}

	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode snapshot: %w", err)
	}
	return data, nil
}

// Restore replaces the whole verifier state from a snapshot.
func (c *YubicoOtpCounter) Restore(data []byte) error {
	var doc snapshotDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if doc.Version != 1 {
		return fmt.Errorf("%w: unsupported version %d", ErrBadSnapshot, doc.Version)
	}

	tokens := make(map[string]*tokenState, len(doc.Tokens))
	for _, item := range doc.Tokens {
		if item.PublicID == "" || item.PrivateID == "" || len(item.Key) == 0 {
			return fmt.Errorf("%w: incomplete token record", ErrBadSnapshot)
		}
		if _, exists := tokens[item.PublicID]; exists {
			return fmt.Errorf("%w: duplicate token %q", ErrBadSnapshot, item.PublicID)
		}
		aead, err := newOTPAEAD(item.Key)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
		}
		key := append([]byte(nil), item.Key...)
		tokens[item.PublicID] = &tokenState{
			record: TokenRecord{
				PublicID:       item.PublicID,
				Counter:        item.Counter,
				Timestamp:      item.Timestamp,
				Frozen:         item.Frozen,
				ResyncRequired: item.ResyncRequired,
				Accepted:       item.Accepted,
				Failed:         item.Failed,
				LastAcceptedAt: item.LastAcceptedAt,
			},
			key:            key,
			aead:           aead,
			privateID:      item.PrivateID,
			acceptedDay:    item.AcceptedDay,
			acceptedToday:  item.AcceptedToday,
			lastPayload:    item.LastPayload,
			hasLastPayload: item.HasLastPayload,
		}
	}

	c.mu.Lock()
	c.tokens = tokens
	c.accepted.Store(doc.Stats.Accepted)
	c.rejected.Store(doc.Stats.Rejected)
	c.duplicates.Store(doc.Stats.Duplicates)
	c.mu.Unlock()
	return nil
}
