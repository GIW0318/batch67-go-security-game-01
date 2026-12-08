package task

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering transactions, running challenges and
// consuming authentication values.
var (
	ErrInvalidTransaction   = errors.New("invalid transaction request")
	ErrDuplicateTransaction = errors.New("transaction already registered")
	ErrUnknownTransaction   = errors.New("unknown transaction")
	ErrDeviceLimit          = errors.New("device pending request limit reached")
	ErrTransactionExpired   = errors.New("transaction request expired")
	ErrChallengeNotFound    = errors.New("no challenge for transaction")
	ErrChallengeClosed      = errors.New("challenge already closed")
	ErrChallengeExpired     = errors.New("challenge expired")
	ErrWrongChallengeValue  = errors.New("challenge answer does not match")
	ErrAttemptsExhausted    = errors.New("challenge attempts exhausted")
	ErrNoAuthValue          = errors.New("no authentication value")
	ErrBindingMismatch      = errors.New("authentication value binding mismatch")
	ErrValueConsumed        = errors.New("authentication value already consumed")
	ErrBadSnapshot          = errors.New("malformed snapshot")
)

// Transaction status values carried by AuthTransaction.
const (
	StatusReceived          = "received"
	StatusChallengeRequired = "challenge-required"
	StatusAuthenticated     = "authenticated"
	StatusConsumed          = "consumed"
	StatusTerminated        = "terminated"
)

const (
	snapshotMagic        = "gsb-ds2-challenge-flow"
	snapshotVersion      = 1
	authTokenPrefix      = "ds2auth_"
	challengeTokenPrefix = "ds2ch_"
	deviceDigestPrefix   = "ds2-device-v1:"
	authTokenBytes       = 16
	challengeTokenBytes  = 16
)

// Ds2Config carries the challenge window, request lifetime, attempt budget,
// frictionless amount limit and per-device pending request bound.
type Ds2Config struct {
	ChallengeWindow     time.Duration
	RequestTTL          time.Duration
	MaxAttempts         int
	FrictionlessLimit   int64
	MaxPendingPerDevice int
}

// TransactionRequest is what the acquirer submits before authentication.
type TransactionRequest struct {
	TransactionID     string
	Amount            int64
	Currency          string
	Acquirer          string
	DeviceFingerprint string
}

// AuthTransaction is the authentication transaction tracked by the flow.
type AuthTransaction struct {
	TransactionID      string
	Amount             int64
	Currency           string
	Acquirer           string
	DeviceDigest       string
	ChallengeIndicated bool
	Status             string
	AuthValue          string
	AuthenticatedAt    time.Time
	ExpiresAt          time.Time
}

// Challenge is the one-time challenge issued to the access control server.
type Challenge struct {
	TransactionID string
	Value         string
	Attempts      int
	MaxAttempts   int
	IssuedAt      time.Time
	ExpiresAt     time.Time
	Completed     bool
	Failed        bool
}

// PresentRequest is one attempt to consume an authentication value for a
// transaction.
type PresentRequest struct {
	AuthValue     string
	TransactionID string
	Amount        int64
	Currency      string
	Acquirer      string
}

// PresentResult reports whether an authentication value was consumed.
type PresentResult struct {
	Accepted      bool
	TransactionID string
	ConsumedAt    time.Time
}

// Ds2Stats reports the counters kept by the flow.
type Ds2Stats struct {
	Transactions int
	Frictionless int
	Challenged   int
	Completed    int
	Failed       int
	Consumed     int
	Denied       int
}

// Ds2ChallengeFlow tracks payer authentication transactions from submission
// through device registration, frictionless or challenged authentication and
// authentication value consumption.
type Ds2ChallengeFlow struct {
	cfg       Ds2Config
	mu        sync.Mutex
	now       time.Time
	txByID    map[string]*transactionRecord
	byDevice  map[string]int
	byValue   map[string]string
	stats     Ds2Stats
	challenge int
}

type transactionRecord struct {
	tx        AuthTransaction
	challenge *Challenge
}

type snapshotRecord struct {
	Transaction AuthTransaction `json:"transaction"`
	Challenge   *Challenge      `json:"challenge,omitempty"`
}

type snapshotEnvelope struct {
	Magic        string           `json:"magic"`
	Version      int              `json:"version"`
	Now          time.Time        `json:"now"`
	Config       Ds2Config        `json:"config"`
	Stats        Ds2Stats         `json:"stats"`
	ChallengeSeq int              `json:"challengeSeq"`
	Records      []snapshotRecord `json:"records"`
}

// NewDs2ChallengeFlow builds an empty authentication flow.
func NewDs2ChallengeFlow(cfg Ds2Config) *Ds2ChallengeFlow {
	return &Ds2ChallengeFlow{
		cfg:      cfg,
		now:      time.Now().UTC(),
		txByID:   map[string]*transactionRecord{},
		byDevice: map[string]int{},
		byValue:  map[string]string{},
	}
}

// Config returns the limits the flow was built with.
func (c *Ds2ChallengeFlow) Config() Ds2Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// SetNow moves the module clock used for transaction and challenge timestamps.
func (c *Ds2ChallengeFlow) SetNow(now time.Time) {
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

func (c *Ds2ChallengeFlow) currentTimeLocked() time.Time {
	if c.now.IsZero() {
		return time.Now().UTC()
	}
	return c.now
}

func isExpired(expiresAt, now time.Time) bool {
	return !now.Before(expiresAt)
}

func isTerminalStatus(status string) bool {
	return status == StatusConsumed || status == StatusTerminated
}

func hasRequiredText(value string) bool {
	return strings.TrimSpace(value) != ""
}

func validateTransactionRequest(req TransactionRequest) error {
	if !hasRequiredText(req.TransactionID) || req.Amount <= 0 ||
		!hasRequiredText(req.Currency) || !hasRequiredText(req.Acquirer) ||
		!hasRequiredText(req.DeviceFingerprint) {
		return ErrInvalidTransaction
	}
	return nil
}

func deviceDigest(fingerprint string) string {
	sum := sha256.Sum256([]byte(deviceDigestPrefix + fingerprint))
	return hex.EncodeToString(sum[:])
}

func randomToken(prefix string, byteCount int) (string, error) {
	raw := make([]byte, byteCount)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	return prefix + hex.EncodeToString(raw), nil
}

func (c *Ds2ChallengeFlow) uniqueAuthValueLocked() (string, error) {
	for attempt := 0; attempt < 8; attempt++ {
		value, err := randomToken(authTokenPrefix, authTokenBytes)
		if err != nil {
			return "", err
		}
		if _, exists := c.byValue[value]; !exists {
			return value, nil
		}
	}
	return "", fmt.Errorf("generate unique authentication value")
}

func (c *Ds2ChallengeFlow) releaseDeviceSlotLocked(record *transactionRecord) {
	key := record.tx.DeviceDigest
	if key == "" {
		return
	}
	if c.byDevice[key] > 0 {
		c.byDevice[key]--
	}
	if c.byDevice[key] <= 0 {
		delete(c.byDevice, key)
	}
}

// terminateRecordLocked moves an active record to Terminated and invalidates
// any unconsumed authentication value. The caller must hold c.mu.
func (c *Ds2ChallengeFlow) terminateRecordLocked(record *transactionRecord, markChallengeFailed, countFailure bool) {
	if record.tx.Status == StatusTerminated {
		return
	}
	if oldValue := record.tx.AuthValue; oldValue != "" {
		delete(c.byValue, oldValue)
		record.tx.AuthValue = ""
	}
	record.tx.Status = StatusTerminated
	if record.challenge != nil && markChallengeFailed {
		record.challenge.Completed = false
		record.challenge.Failed = true
	}
	c.releaseDeviceSlotLocked(record)
	if countFailure {
		c.stats.Failed++
	}
}

func (c *Ds2ChallengeFlow) terminalErrorLocked(record *transactionRecord, now time.Time) error {
	if isExpired(record.tx.ExpiresAt, now) {
		return ErrTransactionExpired
	}
	if record.challenge != nil {
		if isExpired(record.challenge.ExpiresAt, now) {
			return ErrChallengeExpired
		}
		if record.challenge.Failed && record.challenge.Attempts >= record.challenge.MaxAttempts {
			return ErrAttemptsExhausted
		}
	}
	return ErrChallengeClosed
}

// SubmitTransaction registers a transaction, computes the device fingerprint
// digest and applies the per-device pending request bound.
func (c *Ds2ChallengeFlow) SubmitTransaction(req TransactionRequest) (AuthTransaction, error) {
	if err := validateTransactionRequest(req); err != nil {
		return AuthTransaction{}, err
	}
	deviceKey := deviceDigest(req.DeviceFingerprint)

	c.mu.Lock()
	defer c.mu.Unlock()

	c.stats.Transactions++

	if _, exists := c.txByID[req.TransactionID]; exists {
		return AuthTransaction{}, ErrDuplicateTransaction
	}

	if c.cfg.MaxPendingPerDevice > 0 && c.byDevice[deviceKey] >= c.cfg.MaxPendingPerDevice {
		c.stats.Denied++
		return AuthTransaction{}, ErrDeviceLimit
	}

	now := c.currentTimeLocked()
	transaction := AuthTransaction{
		TransactionID:      req.TransactionID,
		Amount:             req.Amount,
		Currency:           req.Currency,
		Acquirer:           req.Acquirer,
		DeviceDigest:       deviceKey,
		ChallengeIndicated: false,
		Status:             StatusReceived,
		ExpiresAt:          now.Add(c.cfg.RequestTTL),
	}
	record := &transactionRecord{tx: transaction}
	c.txByID[req.TransactionID] = record
	c.byDevice[deviceKey]++
	return record.tx, nil
}

// RequestAuthentication decides between frictionless authentication and a
// challenge indication for one transaction.
func (c *Ds2ChallengeFlow) RequestAuthentication(transactionID string) (AuthTransaction, error) {
	frictionlessValue, err := randomToken(authTokenPrefix, authTokenBytes)
	if err != nil {
		return AuthTransaction{}, err
	}
	challengeAnswer, err := randomToken(challengeTokenPrefix, challengeTokenBytes)
	if err != nil {
		return AuthTransaction{}, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	record, ok := c.txByID[transactionID]
	if !ok {
		return AuthTransaction{}, ErrUnknownTransaction
	}
	now := c.currentTimeLocked()

	if isExpired(record.tx.ExpiresAt, now) {
		c.terminateRecordLocked(record, false, false)
		c.stats.Denied++
		return AuthTransaction{}, ErrTransactionExpired
	}

	switch record.tx.Status {
	case StatusAuthenticated, StatusConsumed:
		return record.tx, nil
	case StatusTerminated:
		return AuthTransaction{}, c.terminalErrorLocked(record, now)
	case StatusChallengeRequired:
		if record.challenge != nil && !record.challenge.Completed && !record.challenge.Failed {
			if isExpired(record.challenge.ExpiresAt, now) {
				c.terminateRecordLocked(record, true, true)
				c.stats.Denied++
				return AuthTransaction{}, ErrChallengeExpired
			}
			return record.tx, nil
		}
		return AuthTransaction{}, c.terminalErrorLocked(record, now)
	case StatusReceived:
		// Continue with the initial risk decision.
	default:
		return AuthTransaction{}, ErrChallengeClosed
	}

	if record.tx.Amount <= c.cfg.FrictionlessLimit {
		authValue := frictionlessValue
		if _, exists := c.byValue[authValue]; exists {
			var uniqueErr error
			authValue, uniqueErr = c.uniqueAuthValueLocked()
			if uniqueErr != nil {
				return AuthTransaction{}, uniqueErr
			}
		}
		record.tx.Status = StatusAuthenticated
		record.tx.ChallengeIndicated = false
		record.tx.AuthValue = authValue
		record.tx.AuthenticatedAt = now
		c.byValue[authValue] = transactionID
		c.stats.Frictionless++
		return record.tx, nil
	}

	challenge := &Challenge{
		TransactionID: transactionID,
		Value:         challengeAnswer,
		Attempts:      0,
		MaxAttempts:   c.cfg.MaxAttempts,
		IssuedAt:      now,
		ExpiresAt:     now.Add(c.cfg.ChallengeWindow),
		Completed:     false,
		Failed:        false,
	}
	record.challenge = challenge
	record.tx.Status = StatusChallengeRequired
	record.tx.ChallengeIndicated = true
	record.tx.AuthValue = ""
	c.challenge++
	c.stats.Challenged++
	return record.tx, nil
}

// BeginChallenge returns the pending one-time challenge of a transaction.
func (c *Ds2ChallengeFlow) BeginChallenge(transactionID string) (Challenge, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	record, ok := c.txByID[transactionID]
	if !ok {
		return Challenge{}, ErrUnknownTransaction
	}
	now := c.currentTimeLocked()
	if isExpired(record.tx.ExpiresAt, now) {
		c.terminateRecordLocked(record, false, false)
		c.stats.Denied++
		return Challenge{}, ErrTransactionExpired
	}
	if record.challenge == nil {
		return Challenge{}, ErrChallengeNotFound
	}
	challenge := record.challenge
	if challenge.Completed || challenge.Failed {
		return Challenge{}, ErrChallengeClosed
	}
	if isExpired(challenge.ExpiresAt, now) {
		c.terminateRecordLocked(record, true, true)
		c.stats.Denied++
		return Challenge{}, ErrChallengeExpired
	}
	return *challenge, nil
}

// CompleteChallenge consumes one challenge answer and, on success, produces
// the authentication value in the same atomic step.
func (c *Ds2ChallengeFlow) CompleteChallenge(transactionID, answer string) (AuthTransaction, error) {
	authCandidate, err := randomToken(authTokenPrefix, authTokenBytes)
	if err != nil {
		return AuthTransaction{}, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	record, ok := c.txByID[transactionID]
	if !ok {
		return AuthTransaction{}, ErrUnknownTransaction
	}
	now := c.currentTimeLocked()

	if isExpired(record.tx.ExpiresAt, now) {
		c.terminateRecordLocked(record, false, false)
		c.stats.Denied++
		return AuthTransaction{}, ErrTransactionExpired
	}
	if record.tx.Status == StatusTerminated {
		return AuthTransaction{}, c.terminalErrorLocked(record, now)
	}
	if record.challenge == nil {
		return AuthTransaction{}, ErrChallengeNotFound
	}
	challenge := record.challenge
	if challenge.Completed {
		return AuthTransaction{}, ErrChallengeClosed
	}
	if isExpired(challenge.ExpiresAt, now) {
		c.terminateRecordLocked(record, true, true)
		c.stats.Denied++
		return AuthTransaction{}, ErrChallengeExpired
	}

	if subtle.ConstantTimeCompare([]byte(answer), []byte(challenge.Value)) != 1 {
		challenge.Attempts++
		c.stats.Denied++
		if challenge.MaxAttempts > 0 && challenge.Attempts >= challenge.MaxAttempts {
			c.terminateRecordLocked(record, true, true)
			return AuthTransaction{}, ErrAttemptsExhausted
		}
		return AuthTransaction{}, ErrWrongChallengeValue
	}

	authValue := authCandidate
	if _, exists := c.byValue[authValue]; exists {
		var uniqueErr error
		authValue, uniqueErr = c.uniqueAuthValueLocked()
		if uniqueErr != nil {
			return AuthTransaction{}, uniqueErr
		}
	}

	challenge.Completed = true
	challenge.Failed = false
	record.tx.Status = StatusAuthenticated
	record.tx.ChallengeIndicated = true
	record.tx.AuthValue = authValue
	record.tx.AuthenticatedAt = now
	c.byValue[authValue] = transactionID
	c.stats.Completed++
	return record.tx, nil
}

// FailChallenge terminates a challenge and voids any authentication value.
func (c *Ds2ChallengeFlow) FailChallenge(transactionID, reason string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	record, ok := c.txByID[transactionID]
	if !ok {
		return ErrUnknownTransaction
	}
	if record.tx.Status == StatusTerminated {
		return nil
	}
	if record.tx.Status == StatusConsumed {
		return ErrChallengeClosed
	}
	if record.challenge == nil {
		return ErrChallengeNotFound
	}
	_ = reason
	c.terminateRecordLocked(record, true, true)
	return nil
}

// Present checks the transaction binding and consumes an authentication value
// exactly once. Lookup, binding comparison, expiry/state checks and the
// consumed transition are one critical section and one credential index walk.
func (c *Ds2ChallengeFlow) Present(req PresentRequest) (PresentResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if req.AuthValue == "" {
		c.stats.Denied++
		return PresentResult{}, ErrNoAuthValue
	}
	transactionID, known := c.byValue[req.AuthValue]
	if !known {
		c.stats.Denied++
		return PresentResult{}, ErrNoAuthValue
	}
	record := c.txByID[transactionID]
	if record == nil {
		delete(c.byValue, req.AuthValue)
		c.stats.Denied++
		return PresentResult{}, ErrNoAuthValue
	}

	transaction := record.tx
	if req.TransactionID != transaction.TransactionID ||
		req.Amount != transaction.Amount ||
		req.Currency != transaction.Currency ||
		req.Acquirer != transaction.Acquirer {
		c.stats.Denied++
		return PresentResult{}, ErrBindingMismatch
	}

	if transaction.Status == StatusConsumed {
		c.stats.Denied++
		return PresentResult{}, ErrValueConsumed
	}

	now := c.currentTimeLocked()
	if isExpired(transaction.ExpiresAt, now) {
		c.terminateRecordLocked(record, false, false)
		c.stats.Denied++
		return PresentResult{}, ErrTransactionExpired
	}
	if transaction.Status != StatusAuthenticated {
		c.stats.Denied++
		return PresentResult{}, ErrNoAuthValue
	}

	record.tx.Status = StatusConsumed
	c.stats.Consumed++
	c.releaseDeviceSlotLocked(record)
	return PresentResult{
		Accepted:      true,
		TransactionID: transaction.TransactionID,
		ConsumedAt:    now,
	}, nil
}

// Transaction returns a copy of the tracked transaction.
func (c *Ds2ChallengeFlow) Transaction(transactionID string) (AuthTransaction, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, ok := c.txByID[transactionID]
	if !ok {
		return AuthTransaction{}, false
	}
	return record.tx, true
}

// ChallengeOf returns a copy of the challenge tracked for a transaction.
func (c *Ds2ChallengeFlow) ChallengeOf(transactionID string) (Challenge, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, ok := c.txByID[transactionID]
	if !ok || record.challenge == nil {
		return Challenge{}, false
	}
	return *record.challenge, true
}

// Stats reports submission, challenge, completion and consumption counters.
func (c *Ds2ChallengeFlow) Stats() Ds2Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// AuditInvariants checks the internal index and state-machine consistency. It
// is intended for concurrent acceptance and soak verification.
func (c *Ds2ChallengeFlow) AuditInvariants() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	deviceActive := make(map[string]int)
	for transactionID, record := range c.txByID {
		if record == nil {
			return fmt.Errorf("nil transaction record for %q", transactionID)
		}
		if record.tx.TransactionID != transactionID {
			return fmt.Errorf("record key %q does not match transaction id %q", transactionID, record.tx.TransactionID)
		}
		if record.tx.AuthValue != "" {
			owner, exists := c.byValue[record.tx.AuthValue]
			if !exists {
				return fmt.Errorf("auth value for %q is missing from value index", transactionID)
			}
			if owner != transactionID {
				return fmt.Errorf("auth value for %q maps to %q", transactionID, owner)
			}
		}
		if record.tx.Status == StatusTerminated && record.tx.AuthValue != "" {
			return fmt.Errorf("terminated transaction %q still carries an auth value", transactionID)
		}
		if !isTerminalStatus(record.tx.Status) && record.tx.DeviceDigest != "" {
			deviceActive[record.tx.DeviceDigest]++
		}
		if record.challenge != nil && record.challenge.TransactionID != transactionID {
			return fmt.Errorf("challenge for %q is bound to %q", transactionID, record.challenge.TransactionID)
		}
	}
	for value, transactionID := range c.byValue {
		record, exists := c.txByID[transactionID]
		if !exists {
			return fmt.Errorf("value index entry %q points to missing transaction %q", value, transactionID)
		}
		if record.tx.AuthValue != value {
			return fmt.Errorf("value index %q is not the current auth value of %q", value, transactionID)
		}
	}
	for device, count := range c.byDevice {
		if deviceActive[device] != count {
			return fmt.Errorf("device count for %q is %d, want %d", device, count, deviceActive[device])
		}
	}
	return nil
}

// Snapshot exports transactions, challenges, authentication values, expiry
// marks and counters as one batch.
func (c *Ds2ChallengeFlow) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	records := make([]snapshotRecord, 0, len(c.txByID))
	for _, record := range c.txByID {
		item := snapshotRecord{Transaction: record.tx}
		if record.challenge != nil {
			challenge := *record.challenge
			item.Challenge = &challenge
		}
		records = append(records, item)
	}
	sortSnapshotRecords(records)

	return json.Marshal(snapshotEnvelope{
		Magic:        snapshotMagic,
		Version:      snapshotVersion,
		Now:          c.currentTimeLocked(),
		Config:       c.cfg,
		Stats:        c.stats,
		ChallengeSeq: c.challenge,
		Records:      records,
	})
}

func sortSnapshotRecords(records []snapshotRecord) {
	for i := 1; i < len(records); i++ {
		for j := i; j > 0 && records[j-1].Transaction.TransactionID > records[j].Transaction.TransactionID; j-- {
			records[j-1], records[j] = records[j], records[j-1]
		}
	}
}

func decodeSnapshot(data []byte) (snapshotEnvelope, error) {
	var snapshot snapshotEnvelope
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return snapshotEnvelope{}, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if snapshot.Magic != snapshotMagic || snapshot.Version != snapshotVersion {
		return snapshotEnvelope{}, fmt.Errorf("%w: unsupported magic or version", ErrBadSnapshot)
	}
	seenTransactions := make(map[string]struct{}, len(snapshot.Records))
	seenAuthValues := make(map[string]struct{})
	for _, item := range snapshot.Records {
		transaction := item.Transaction
		if !hasRequiredText(transaction.TransactionID) || !isKnownStatus(transaction.Status) {
			return snapshotEnvelope{}, fmt.Errorf("%w: invalid transaction record", ErrBadSnapshot)
		}
		if _, exists := seenTransactions[transaction.TransactionID]; exists {
			return snapshotEnvelope{}, fmt.Errorf("%w: duplicate transaction record", ErrBadSnapshot)
		}
		seenTransactions[transaction.TransactionID] = struct{}{}
		if transaction.AuthValue != "" {
			if _, exists := seenAuthValues[transaction.AuthValue]; exists {
				return snapshotEnvelope{}, fmt.Errorf("%w: duplicate authentication value", ErrBadSnapshot)
			}
			seenAuthValues[transaction.AuthValue] = struct{}{}
		}
		if item.Challenge != nil && item.Challenge.TransactionID != transaction.TransactionID {
			return snapshotEnvelope{}, fmt.Errorf("%w: challenge transaction binding mismatch", ErrBadSnapshot)
		}
	}
	return snapshot, nil
}

func isKnownStatus(status string) bool {
	switch status {
	case StatusReceived, StatusChallengeRequired, StatusAuthenticated, StatusConsumed, StatusTerminated:
		return true
	default:
		return false
	}
}

// Restore replaces the whole flow state from a snapshot. The snapshot is fully
// decoded and validated before the live maps are replaced, so a bad snapshot
// leaves the current flow unchanged.
func (c *Ds2ChallengeFlow) Restore(data []byte) error {
	snapshot, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	nextTransactions := make(map[string]*transactionRecord, len(snapshot.Records))
	nextValues := make(map[string]string)
	nextDevices := make(map[string]int)
	for _, item := range snapshot.Records {
		transaction := item.Transaction
		record := &transactionRecord{tx: transaction}
		if item.Challenge != nil {
			challenge := *item.Challenge
			record.challenge = &challenge
		}
		nextTransactions[transaction.TransactionID] = record
		if transaction.AuthValue != "" {
			nextValues[transaction.AuthValue] = transaction.TransactionID
		}
		if !isTerminalStatus(transaction.Status) && transaction.DeviceDigest != "" {
			nextDevices[transaction.DeviceDigest]++
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = snapshot.Config
	if snapshot.Now.IsZero() {
		c.now = time.Now().UTC()
	} else {
		c.now = snapshot.Now
	}
	c.stats = snapshot.Stats
	c.challenge = snapshot.ChallengeSeq
	c.txByID = nextTransactions
	c.byValue = nextValues
	c.byDevice = nextDevices
	return nil
}

var _ = errNotImplemented
