package task

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
)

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

type vectorStatus int

const (
	vectorPending vectorStatus = iota + 1
	vectorConsumed
	vectorRevoked
)

type terminalState struct {
	Subscription     string
	HomeKey          string
	NextSequence     uint64
	AcceptedSequence uint64
	NextGeneration   int
	Resyncs          int
	Pending          int
	PendingTokens    map[string]struct{}
}

type vectorRecord struct {
	Vector AuthVector
	Status vectorStatus
}

type snapshotTerminal struct {
	Subscription     string   `json:"subscription"`
	HomeKey          string   `json:"home_key"`
	NextSequence     uint64   `json:"next_sequence"`
	AcceptedSequence uint64   `json:"accepted_sequence"`
	NextGeneration   int      `json:"next_generation"`
	Resyncs          int      `json:"resyncs"`
	Pending          int      `json:"pending"`
	PendingTokens    []string `json:"pending_tokens"`
}

type snapshotVector struct {
	Vector AuthVector   `json:"vector"`
	Status vectorStatus `json:"status"`
}

type snapshotEnvelope struct {
	Magic     string             `json:"magic"`
	Version   int                `json:"version"`
	Config    AkaConfig          `json:"config"`
	Now       int64              `json:"now"`
	Terminals []snapshotTerminal `json:"terminals"`
	Vectors   []snapshotVector   `json:"vectors"`
	Stats     AkaStats           `json:"stats"`
	Checksum  string             `json:"checksum"`
}

const (
	snapshotMagic         = "gsb-fiveg-aka-binding-snapshot"
	snapshotVersion       = 1
	authenticationCounter = uint64(1)
)

// FiveGAkaBinding owns terminal registrations, vectors and the derivation
// chain.
type FiveGAkaBinding struct {
	cfg           AkaConfig
	mu            sync.Mutex
	now           int64
	terminals     map[string]*terminalState
	vectors       map[string]*vectorRecord
	stats         AkaStats
	vectorLookups uint64
}

// NewFiveGAkaBinding builds an empty binding with the given limits.
func NewFiveGAkaBinding(cfg AkaConfig) *FiveGAkaBinding {
	return &FiveGAkaBinding{
		cfg:       cfg,
		terminals: make(map[string]*terminalState),
		vectors:   make(map[string]*vectorRecord),
	}
}

// Config returns the limits the binding was built with.
func (f *FiveGAkaBinding) Config() AkaConfig {
	return f.cfg
}

// SetNow moves the logical clock used for vector expiry.
func (f *FiveGAkaBinding) SetNow(now int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = now
}

// RegisterTerminal registers one subscription and its home-network key.
func (f *FiveGAkaBinding) RegisterTerminal(subscription, homeKey string) error {
	if !validConfig(f.cfg) {
		return ErrInvalidConfig
	}
	if isBlank(subscription) || isBlank(homeKey) {
		return ErrInvalidTerminal
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if _, exists := f.terminals[subscription]; exists {
		return ErrTerminalExists
	}
	if len(f.terminals) >= f.cfg.MaxSubscriptions {
		return ErrOverBudget
	}

	f.terminals[subscription] = &terminalState{
		Subscription:  subscription,
		HomeKey:       homeKey,
		PendingTokens: make(map[string]struct{}),
	}
	f.stats.Subscriptions = len(f.terminals)
	return nil
}

// IssueVector derives a fresh vector for a registered terminal.
func (f *FiveGAkaBinding) IssueVector(subscription, servingNetwork string) (AuthVector, error) {
	if !validConfig(f.cfg) {
		return AuthVector{}, ErrInvalidConfig
	}
	if isBlank(servingNetwork) {
		return AuthVector{}, ErrInvalidNetwork
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	terminal := f.terminals[subscription]
	if terminal == nil {
		return AuthVector{}, ErrTerminalUnknown
	}
	return f.issueVectorLocked(terminal, servingNetwork)
}

// VerifyAndConsume checks binding, freshness and response, then consumes the
// vector and returns the derived key chain.
func (f *FiveGAkaBinding) VerifyAndConsume(v AuthVector, servingNetwork, response string) (AkaResult, error) {
	if !validConfig(f.cfg) {
		return AkaResult{}, ErrInvalidConfig
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	record, found := f.lookupVectorLocked(v.Token)
	if !found {
		f.stats.AuthFailed++
		return AkaResult{}, ErrVectorUnknown
	}
	stored := record.Vector
	terminal := f.terminals[stored.Subscription]
	if terminal == nil {
		f.stats.AuthFailed++
		return AkaResult{}, ErrVectorUnknown
	}

	if record.Status != vectorPending {
		return AkaResult{}, ErrVectorConsumed
	}

	if v.ServingNetwork != servingNetwork || stored.ServingNetwork != servingNetwork {
		f.stats.AuthFailed++
		return AkaResult{}, ErrNetworkBindingMismatch
	}

	expectedToken := tokenFor(terminal.HomeKey, f.cfg.HomeNetwork, stored.Subscription, servingNetwork, stored.Sequence)
	if !constantEqual(v.Token, expectedToken) || !constantEqual(stored.Token, expectedToken) {
		f.stats.AuthFailed++
		return AkaResult{}, ErrNetworkBindingMismatch
	}
	if v.Subscription != stored.Subscription || v.Sequence != stored.Sequence ||
		v.Generation != stored.Generation || v.ExpiresAt != stored.ExpiresAt {
		f.stats.AuthFailed++
		return AkaResult{}, ErrVectorUnknown
	}

	if f.now >= stored.ExpiresAt {
		f.stats.AuthFailed++
		return AkaResult{}, ErrVectorExpired
	}

	upper := sequenceUpper(terminal.AcceptedSequence, f.cfg.SequenceWindow)
	if stored.Sequence <= terminal.AcceptedSequence || stored.Sequence > upper {
		f.stats.AuthFailed++
		return AkaResult{}, ErrResyncRequired
	}

	if !constantEqual(response, stored.ExpectedResponse) {
		record.Status = vectorRevoked
		f.removePendingLocked(terminal, stored.Token)
		f.stats.AuthFailed++
		return AkaResult{}, ErrResponseMismatch
	}

	keys, err := f.deriveKeysLocked(terminal, record, servingNetwork, authenticationCounter)
	if err != nil {
		return AkaResult{}, err
	}

	record.Status = vectorConsumed
	terminal.AcceptedSequence = stored.Sequence
	f.removePendingLocked(terminal, stored.Token)
	f.stats.VectorsConsumed++
	f.stats.AuthOK++
	f.stats.KeysDerived += len(keys)

	return AkaResult{
		Subscription:   stored.Subscription,
		ServingNetwork: servingNetwork,
		Sequence:       stored.Sequence,
		Keys:           keys,
		Generation:     stored.Generation,
	}, nil
}

// Resync accepts the terminal sequence number and issues a fresh vector.
func (f *FiveGAkaBinding) Resync(subscription, servingNetwork string, terminalSequence uint64) (AuthVector, error) {
	if !validConfig(f.cfg) {
		return AuthVector{}, ErrInvalidConfig
	}
	if isBlank(subscription) {
		return AuthVector{}, ErrInvalidTerminal
	}
	if isBlank(servingNetwork) {
		return AuthVector{}, ErrInvalidNetwork
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	terminal := f.terminals[subscription]
	if terminal == nil {
		return AuthVector{}, ErrTerminalUnknown
	}

	upper := sequenceUpper(terminal.AcceptedSequence, f.cfg.SequenceWindow)
	if terminalSequence <= terminal.AcceptedSequence || terminalSequence > upper {
		return AuthVector{}, ErrResyncRejected
	}
	if terminal.Resyncs >= f.cfg.MaxResyncs {
		return AuthVector{}, ErrResyncBudget
	}
	nextSequenceBase := maxUint64(terminal.NextSequence, terminalSequence)
	if nextSequenceBase == math.MaxUint64 {
		return AuthVector{}, ErrResyncRejected
	}

	terminal.Resyncs++
	f.stats.Resyncs++
	terminal.AcceptedSequence = terminalSequence
	if terminalSequence > terminal.NextSequence {
		terminal.NextSequence = terminalSequence
	}

	for token := range terminal.PendingTokens {
		record := f.vectors[token]
		if record != nil && record.Status == vectorPending {
			record.Status = vectorRevoked
		}
		delete(terminal.PendingTokens, token)
	}
	terminal.Pending = 0

	return f.issueVectorLocked(terminal, servingNetwork)
}

// DeriveKeys builds the two-layer key chain for one serving network and
// counter.
func (f *FiveGAkaBinding) DeriveKeys(v AuthVector, servingNetwork string, counter uint64) ([]string, error) {
	if !validConfig(f.cfg) {
		return nil, ErrInvalidConfig
	}
	if isBlank(servingNetwork) || v.ServingNetwork != servingNetwork {
		return nil, ErrDeriveParams
	}
	if counter == 0 {
		return nil, ErrDeriveParams
	}
	if counter > f.cfg.MaxCounter {
		return nil, ErrOverBudget
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	record, found := f.lookupVectorLocked(v.Token)
	if !found {
		return nil, ErrVectorUnknown
	}
	stored := record.Vector
	terminal := f.terminals[stored.Subscription]
	if terminal == nil {
		return nil, ErrVectorUnknown
	}
	if stored.ServingNetwork != servingNetwork {
		return nil, ErrDeriveParams
	}
	expectedToken := tokenFor(terminal.HomeKey, f.cfg.HomeNetwork, stored.Subscription, servingNetwork, stored.Sequence)
	if !constantEqual(v.Token, expectedToken) || !constantEqual(stored.Token, expectedToken) {
		return nil, ErrDeriveParams
	}

	keys, err := f.deriveKeysLocked(terminal, record, servingNetwork, counter)
	if err != nil {
		return nil, err
	}
	f.stats.KeysDerived += len(keys)
	return keys, nil
}

// TerminalSequence returns the highest sequence number the terminal accepted.
func (f *FiveGAkaBinding) TerminalSequence(subscription string) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	terminal := f.terminals[subscription]
	if terminal == nil {
		return 0, ErrTerminalUnknown
	}
	return terminal.AcceptedSequence, nil
}

// PendingVectors reports how many issued vectors were not consumed yet.
func (f *FiveGAkaBinding) PendingVectors() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	pending := 0
	for _, terminal := range f.terminals {
		pending += terminal.Pending
	}
	return pending
}

// Stats reports vector, resync and derivation counters.
func (f *FiveGAkaBinding) Stats() AkaStats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stats
}

// Snapshot exports registrations, sequence state, consumed vectors and
// counters.
func (f *FiveGAkaBinding) Snapshot() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	envelope := snapshotEnvelope{
		Magic:   snapshotMagic,
		Version: snapshotVersion,
		Config:  f.cfg,
		Now:     f.now,
		Stats:   f.stats,
	}
	for _, terminal := range f.terminals {
		item := snapshotTerminal{
			Subscription:     terminal.Subscription,
			HomeKey:          terminal.HomeKey,
			NextSequence:     terminal.NextSequence,
			AcceptedSequence: terminal.AcceptedSequence,
			NextGeneration:   terminal.NextGeneration,
			Resyncs:          terminal.Resyncs,
			Pending:          terminal.Pending,
			PendingTokens:    make([]string, 0, len(terminal.PendingTokens)),
		}
		for token := range terminal.PendingTokens {
			item.PendingTokens = append(item.PendingTokens, token)
		}
		sort.Strings(item.PendingTokens)
		envelope.Terminals = append(envelope.Terminals, item)
	}
	sort.Slice(envelope.Terminals, func(i, j int) bool {
		return envelope.Terminals[i].Subscription < envelope.Terminals[j].Subscription
	})

	for _, record := range f.vectors {
		envelope.Vectors = append(envelope.Vectors, snapshotVector{
			Vector: record.Vector,
			Status: record.Status,
		})
	}
	sort.Slice(envelope.Vectors, func(i, j int) bool {
		return envelope.Vectors[i].Vector.Token < envelope.Vectors[j].Vector.Token
	})

	return encodeSnapshot(envelope)
}

// Restore replaces the whole binding state from a snapshot while keeping
// monotonic sequence and replay protection ahead of the restored frontier.
func (f *FiveGAkaBinding) Restore(data []byte) error {
	envelope, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	terminals := make(map[string]*terminalState, len(envelope.Terminals)+len(f.terminals))
	for _, item := range envelope.Terminals {
		terminal := &terminalState{
			Subscription:     item.Subscription,
			HomeKey:          item.HomeKey,
			NextSequence:     item.NextSequence,
			AcceptedSequence: item.AcceptedSequence,
			NextGeneration:   item.NextGeneration,
			Resyncs:          item.Resyncs,
			PendingTokens:    make(map[string]struct{}, len(item.PendingTokens)),
		}
		for _, token := range item.PendingTokens {
			terminal.PendingTokens[token] = struct{}{}
		}
		terminals[item.Subscription] = terminal
	}

	vectors := make(map[string]*vectorRecord, len(envelope.Vectors)+len(f.vectors))
	for _, item := range envelope.Vectors {
		vectors[item.Vector.Token] = &vectorRecord{
			Vector: item.Vector,
			Status: item.Status,
		}
	}

	for subscription, current := range f.terminals {
		candidate, exists := terminals[subscription]
		if !exists {
			copied := *current
			copied.PendingTokens = make(map[string]struct{}, len(current.PendingTokens))
			for token := range current.PendingTokens {
				copied.PendingTokens[token] = struct{}{}
			}
			terminals[subscription] = &copied
			continue
		}
		candidate.NextSequence = maxUint64(candidate.NextSequence, current.NextSequence)
		candidate.AcceptedSequence = maxUint64(candidate.AcceptedSequence, current.AcceptedSequence)
		candidate.NextGeneration = maxInt(candidate.NextGeneration, current.NextGeneration)
		candidate.Resyncs = maxInt(candidate.Resyncs, current.Resyncs)
	}

	for token, currentRecord := range f.vectors {
		candidate, exists := vectors[token]
		if !exists {
			copiedRecord := *currentRecord
			vectors[token] = &copiedRecord
			continue
		}
		if currentRecord.Status != vectorPending && candidate.Status == vectorPending {
			candidate.Status = currentRecord.Status
		}
	}

	for _, terminal := range terminals {
		terminal.Pending = 0
		terminal.PendingTokens = make(map[string]struct{})
	}
	for token, record := range vectors {
		terminal := terminals[record.Vector.Subscription]
		if terminal == nil {
			continue
		}
		if record.Status == vectorPending {
			terminal.Pending++
			terminal.PendingTokens[token] = struct{}{}
		}
	}

	f.terminals = terminals
	f.vectors = vectors
	f.cfg = envelope.Config
	f.now = envelope.Now
	f.stats = envelope.Stats
	f.stats.Subscriptions = len(f.terminals)
	f.stats.Resyncs = 0
	for _, terminal := range f.terminals {
		f.stats.Resyncs += terminal.Resyncs
	}
	return nil
}

func (f *FiveGAkaBinding) issueVectorLocked(terminal *terminalState, servingNetwork string) (AuthVector, error) {
	if terminal.Pending >= f.cfg.MaxVectors {
		return AuthVector{}, ErrOverBudget
	}
	if terminal.NextSequence == math.MaxUint64 {
		return AuthVector{}, ErrOverBudget
	}

	terminal.NextSequence++
	terminal.NextGeneration++

	expiresAt := f.now + f.cfg.VectorLifetime
	if f.cfg.VectorLifetime > 0 && f.now > math.MaxInt64-int64(f.cfg.VectorLifetime) {
		expiresAt = math.MaxInt64
	}

	sequence := terminal.NextSequence
	generation := terminal.NextGeneration
	token := tokenFor(terminal.HomeKey, f.cfg.HomeNetwork, terminal.Subscription, servingNetwork, sequence)
	vector := AuthVector{
		Subscription:   terminal.Subscription,
		Sequence:       sequence,
		ServingNetwork: servingNetwork,
		Token:          token,
		ExpiresAt:      expiresAt,
		Generation:     generation,
	}
	vector.ExpectedResponse = responseFor(terminal.HomeKey, f.cfg.HomeNetwork, vector)

	f.vectors[token] = &vectorRecord{Vector: vector, Status: vectorPending}
	terminal.Pending++
	if terminal.PendingTokens == nil {
		terminal.PendingTokens = make(map[string]struct{})
	}
	terminal.PendingTokens[token] = struct{}{}
	f.stats.VectorsIssued++
	return vector, nil
}

func (f *FiveGAkaBinding) lookupVectorLocked(token string) (*vectorRecord, bool) {
	record, found := f.vectors[token]
	f.vectorLookups++
	return record, found
}

func (f *FiveGAkaBinding) removePendingLocked(terminal *terminalState, token string) {
	if terminal == nil {
		return
	}
	if _, exists := terminal.PendingTokens[token]; exists {
		delete(terminal.PendingTokens, token)
		if terminal.Pending > 0 {
			terminal.Pending--
		}
	}
}

func (f *FiveGAkaBinding) deriveKeysLocked(terminal *terminalState, record *vectorRecord, servingNetwork string, counter uint64) ([]string, error) {
	if terminal == nil || record == nil || isBlank(servingNetwork) || counter == 0 || counter > f.cfg.MaxCounter {
		return nil, ErrDeriveParams
	}
	return keyChainFor(terminal.HomeKey, f.cfg.HomeNetwork, record.Vector, servingNetwork, counter), nil
}

func validConfig(cfg AkaConfig) bool {
	return !isBlank(cfg.HomeNetwork) &&
		cfg.MaxSubscriptions > 0 &&
		cfg.SequenceWindow > 0 &&
		cfg.MaxResyncs >= 0 &&
		cfg.MaxVectors > 0 &&
		cfg.VectorLifetime > 0 &&
		cfg.MaxDeriveLayers >= 2 &&
		cfg.MaxCounter > 0
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func sequenceUpper(accepted, window uint64) uint64 {
	if window > math.MaxUint64-accepted {
		return math.MaxUint64
	}
	return accepted + window
}

func maxUint64(left, right uint64) uint64 {
	if left > right {
		return left
	}
	return right
}

func maxInt(left, right int) int {
	if left > right {
		return left
	}
	return right
}

func constantEqual(left, right string) bool {
	return subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

func macValue(key, domain string, fields ...string) string {
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte("gsb-fiveg-aka-v1\x00"))
	_, _ = mac.Write([]byte(domain))
	for _, field := range fields {
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(field)))
		_, _ = mac.Write(length[:])
		_, _ = mac.Write([]byte(field))
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func tokenFor(homeKey, homeNetwork, subscription, servingNetwork string, sequence uint64) string {
	return macValue(homeKey, "token", homeNetwork, subscription, servingNetwork, strconv.FormatUint(sequence, 10))
}

func responseFor(homeKey, homeNetwork string, vector AuthVector) string {
	return macValue(
		homeKey,
		"response",
		homeNetwork,
		vector.Token,
		vector.Subscription,
		vector.ServingNetwork,
		strconv.FormatUint(vector.Sequence, 10),
		strconv.Itoa(vector.Generation),
		strconv.FormatInt(vector.ExpiresAt, 10),
	)
}

func keyChainFor(homeKey, homeNetwork string, vector AuthVector, servingNetwork string, counter uint64) []string {
	master := macValue(
		homeKey,
		"derivation-master",
		homeNetwork,
		vector.Subscription,
		vector.Token,
		vector.ServingNetwork,
		strconv.FormatUint(vector.Sequence, 10),
		strconv.Itoa(vector.Generation),
		strconv.FormatUint(counter, 10),
	)
	serviceNetworkKey := macValue(master, "service-network-key", servingNetwork, strconv.FormatUint(counter, 10))
	accessKey := macValue(master, "access-key", servingNetwork, strconv.FormatUint(counter, 10))
	return []string{serviceNetworkKey, accessKey}
}

func encodeSnapshot(envelope snapshotEnvelope) ([]byte, error) {
	envelope.Checksum = ""
	payload, err := json.Marshal(envelope)
	if err != nil {
		return nil, err
	}
	checksum := sha256.Sum256(payload)
	envelope.Checksum = hex.EncodeToString(checksum[:])
	return json.Marshal(envelope)
}

func decodeSnapshot(data []byte) (snapshotEnvelope, error) {
	var envelope snapshotEnvelope
	if len(data) == 0 {
		return envelope, ErrBadSnapshot
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return envelope, ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || !validConfig(envelope.Config) {
		return envelope, ErrBadSnapshot
	}

	receivedChecksum := envelope.Checksum
	envelope.Checksum = ""
	canonical, err := json.Marshal(envelope)
	if err != nil {
		return envelope, ErrBadSnapshot
	}
	checksum := sha256.Sum256(canonical)
	if !constantEqual(receivedChecksum, hex.EncodeToString(checksum[:])) {
		return envelope, ErrBadSnapshot
	}

	terminals := make(map[string]snapshotTerminal, len(envelope.Terminals))
	for _, terminal := range envelope.Terminals {
		if isBlank(terminal.Subscription) || isBlank(terminal.HomeKey) ||
			terminal.NextSequence < terminal.AcceptedSequence || terminal.Resyncs < 0 || terminal.Pending < 0 {
			return envelope, ErrBadSnapshot
		}
		if _, exists := terminals[terminal.Subscription]; exists {
			return envelope, ErrBadSnapshot
		}
		terminals[terminal.Subscription] = terminal
	}

	vectors := make(map[string]snapshotVector, len(envelope.Vectors))
	for _, item := range envelope.Vectors {
		vector := item.Vector
		if isBlank(vector.Token) || isBlank(vector.Subscription) || isBlank(vector.ServingNetwork) || vector.Sequence == 0 {
			return envelope, ErrBadSnapshot
		}
		if item.Status < vectorPending || item.Status > vectorRevoked {
			return envelope, ErrBadSnapshot
		}
		terminal, exists := terminals[vector.Subscription]
		if !exists {
			return envelope, ErrBadSnapshot
		}
		expectedToken := tokenFor(terminal.HomeKey, envelope.Config.HomeNetwork, vector.Subscription, vector.ServingNetwork, vector.Sequence)
		if !constantEqual(vector.Token, expectedToken) {
			return envelope, ErrBadSnapshot
		}
		expectedResponse := responseFor(terminal.HomeKey, envelope.Config.HomeNetwork, vector)
		if !constantEqual(vector.ExpectedResponse, expectedResponse) {
			return envelope, ErrBadSnapshot
		}
		if _, exists := vectors[vector.Token]; exists {
			return envelope, ErrBadSnapshot
		}
		vectors[vector.Token] = item
	}

	for _, terminal := range envelope.Terminals {
		if len(terminal.PendingTokens) != terminal.Pending {
			return envelope, ErrBadSnapshot
		}
		seen := make(map[string]struct{}, len(terminal.PendingTokens))
		for _, token := range terminal.PendingTokens {
			if token == "" {
				return envelope, ErrBadSnapshot
			}
			if _, duplicate := seen[token]; duplicate {
				return envelope, ErrBadSnapshot
			}
			seen[token] = struct{}{}
			record, exists := vectors[token]
			if !exists || record.Status != vectorPending || record.Vector.Subscription != terminal.Subscription {
				return envelope, ErrBadSnapshot
			}
		}
	}

	return envelope, nil
}
