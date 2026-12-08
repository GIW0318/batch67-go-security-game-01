package task

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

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

const (
	snapshotVersion  = 1
	hardPendingLimit = 4096
	canonicalDomain  = "match-result-attestation:v1"
	maxInt64Value    = int64(^uint64(0) >> 1)
	minInt64Value    = -maxInt64Value - 1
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

type serverState struct {
	key    AttestationKey
	secret string
}

type storedSettlement struct {
	result    SettledResult
	expiresAt int64
}

type seenResult struct {
	expiresAt int64
}

type deferredResult struct {
	signature string
}

// MatchResultAttestation owns server keys and settled match results.
type MatchResultAttestation struct {
	mu               sync.RWMutex
	cfg              AttestationConfig
	servers          map[string]serverState
	settlements      map[string]storedSettlement
	seen             map[string]seenResult
	deferred         map[string]deferredResult
	minSettlementAt  int64
	minSeenExpiresAt int64
	submittedCounter atomic.Uint64
	settledCounter   atomic.Uint64
	rejectedCounter  atomic.Uint64
	replayCounter    atomic.Uint64
	purgedCounter    atomic.Uint64
}

// NewMatchResultAttestation builds an empty attestation registry.
func NewMatchResultAttestation(cfg AttestationConfig) *MatchResultAttestation {
	a := &MatchResultAttestation{
		cfg:              cfg,
		servers:          make(map[string]serverState),
		settlements:      make(map[string]storedSettlement),
		seen:             make(map[string]seenResult),
		deferred:         make(map[string]deferredResult),
		minSettlementAt:  maxInt64Value,
		minSeenExpiresAt: maxInt64Value,
	}
	return a
}

// Config returns the configured window, score bounds and queue capacity.
func (a *MatchResultAttestation) Config() AttestationConfig {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg
}

// RegisterServer registers one match server and starts its key at version one.
func (a *MatchResultAttestation) RegisterServer(serverID, secret string) (AttestationKey, error) {
	if strings.TrimSpace(serverID) == "" || strings.TrimSpace(secret) == "" {
		return AttestationKey{}, ErrInvalidRequest
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureMapsLocked()
	if _, ok := a.servers[serverID]; ok {
		return AttestationKey{}, ErrServerExists
	}
	key := AttestationKey{ServerID: serverID, Version: 1, Active: true}
	a.servers[serverID] = serverState{key: key, secret: secret}
	return key, nil
}

// RotateKey replaces the server secret and increments the key version.
func (a *MatchResultAttestation) RotateKey(serverID, secret string) (AttestationKey, error) {
	if strings.TrimSpace(serverID) == "" || strings.TrimSpace(secret) == "" {
		return AttestationKey{}, ErrInvalidRequest
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	server, ok := a.servers[serverID]
	if !ok {
		return AttestationKey{}, ErrServerNotFound
	}
	if server.key.Version == int(^uint(0)>>1) {
		return AttestationKey{}, ErrInvalidRequest
	}
	server.key.Version++
	server.key.Active = true
	server.secret = secret
	a.servers[serverID] = server
	return server.key, nil
}

// ServerInfo returns the active key record of one server.
func (a *MatchResultAttestation) ServerInfo(serverID string) (AttestationKey, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	server, ok := a.servers[serverID]
	if !ok {
		return AttestationKey{}, false
	}
	return server.key, true
}

// CanonicalResult returns the deterministic byte form signed by the server.
func CanonicalResult(result MatchResult) string {
	players := append([]string(nil), result.Players...)
	sort.Strings(players)

	scorePlayers := make([]string, 0, len(result.Scores))
	for player := range result.Scores {
		scorePlayers = append(scorePlayers, player)
	}
	sort.Strings(scorePlayers)

	var builder strings.Builder
	writeToken(&builder, canonicalDomain)
	writeToken(&builder, result.MatchID)
	writeToken(&builder, result.ServerID)
	writeToken(&builder, strconv.Itoa(result.KeyVersion))
	writeToken(&builder, strconv.FormatInt(result.IssuedAt, 10))
	writeToken(&builder, strconv.Itoa(len(players)))
	for _, player := range players {
		writeToken(&builder, player)
	}
	writeToken(&builder, strconv.Itoa(len(scorePlayers)))
	for _, player := range scorePlayers {
		writeToken(&builder, player)
		writeToken(&builder, strconv.Itoa(result.Scores[player]))
	}
	writeToken(&builder, result.Nonce)
	return builder.String()
}

func writeToken(builder *strings.Builder, value string) {
	builder.WriteString(strconv.Itoa(len(value)))
	builder.WriteByte(':')
	builder.WriteString(value)
	builder.WriteByte('\n')
}

// SignResult returns the signature for one result using the server secret.
func SignResult(result MatchResult, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(CanonicalResult(result)))
	return hex.EncodeToString(mac.Sum(nil))
}

// SubmitResult verifies and settles one match result. A match identifier can
// settle at most once.
func (a *MatchResultAttestation) SubmitResult(result MatchResult, now int64) (SettledResult, error) {
	a.submittedCounter.Add(1)
	result = cloneMatchResult(result)

	if result.MatchID == "" || result.ServerID == "" || result.KeyVersion < 1 {
		return a.reject(ErrInvalidRequest)
	}

	a.mu.RLock()
	server, serverOK := a.servers[result.ServerID]
	cfg := a.cfg
	deferred, deferredOK := a.deferred[result.MatchID]
	a.mu.RUnlock()
	if !serverOK {
		return a.reject(ErrServerNotFound)
	}
	if result.KeyVersion != server.key.Version || !server.key.Active {
		return a.reject(ErrKeyVersion)
	}
	// A receipt that was already validated while inside the time window may be
	// retried after queue pressure clears. Fresh old receipts still fail.
	capacityRetry := deferredOK && deferred.signature == result.Signature
	if outsideResultWindow(result.IssuedAt, now, cfg) && !capacityRetry {
		return a.reject(ErrResultExpired)
	}
	if err := validatePlayerSet(result); err != nil {
		return a.reject(err)
	}
	if err := validateScoreRange(result, cfg); err != nil {
		return a.reject(err)
	}
	if !hmac.Equal([]byte(SignResult(result, server.secret)), []byte(result.Signature)) {
		return a.reject(ErrSignatureMismatch)
	}

	a.mu.Lock()
	a.ensureMapsLocked()

	current, ok := a.servers[result.ServerID]
	if !ok {
		a.mu.Unlock()
		return a.reject(ErrServerNotFound)
	}
	if current.key.Version != result.KeyVersion || !current.key.Active || current.secret != server.secret {
		a.mu.Unlock()
		return a.reject(ErrKeyVersion)
	}

	a.purgeDueLocked(now)
	if _, duplicate := a.seen[result.MatchID]; duplicate {
		a.replayCounter.Add(1)
		a.mu.Unlock()
		return a.reject(ErrDuplicateResult)
	}
	if len(a.settlements) >= a.pendingLimitLocked() {
		a.deferLocked(result)
		a.mu.Unlock()
		return a.reject(ErrPendingFull)
	}

	settled := SettledResult{
		MatchID:   result.MatchID,
		ServerID:  result.ServerID,
		Players:   result.Players,
		Scores:    result.Scores,
		SettledAt: now,
	}
	settlementExpiry := saturatingAdd(now, cfg.ResultTTLSec)
	a.settlements[result.MatchID] = storedSettlement{result: settled, expiresAt: settlementExpiry}
	if settlementExpiry < a.minSettlementAt {
		a.minSettlementAt = settlementExpiry
	}

	keepFor := saturatingAdd(cfg.ResultTTLSec, saturatingAdd(maxInt64(0, cfg.MaxClockSkewSec), 1))
	seenExpiry := saturatingAdd(now, keepFor)
	a.seen[result.MatchID] = seenResult{expiresAt: seenExpiry}
	if seenExpiry < a.minSeenExpiresAt {
		a.minSeenExpiresAt = seenExpiry
	}
	delete(a.deferred, result.MatchID)

	a.settledCounter.Add(1)
	a.mu.Unlock()
	return cloneSettledResult(settled), nil
}

func (a *MatchResultAttestation) reject(err error) (SettledResult, error) {
	a.rejectedCounter.Add(1)
	return SettledResult{}, err
}

func validatePlayerSet(result MatchResult) error {
	if len(result.Players) == 0 {
		return ErrInvalidRequest
	}
	players := make(map[string]struct{}, len(result.Players))
	for _, player := range result.Players {
		if player == "" {
			return ErrPlayerSet
		}
		if _, exists := players[player]; exists {
			return ErrPlayerSet
		}
		players[player] = struct{}{}
	}
	if len(result.Scores) != len(players) {
		return ErrPlayerSet
	}
	for player := range result.Scores {
		if _, ok := players[player]; !ok {
			return ErrPlayerSet
		}
	}
	return nil
}

func validateScoreRange(result MatchResult, cfg AttestationConfig) error {
	for _, score := range result.Scores {
		if score < cfg.MinScore || score > cfg.MaxScore {
			return ErrScoreRange
		}
	}
	return nil
}

func outsideResultWindow(issuedAt, now int64, cfg AttestationConfig) bool {
	if issuedAt <= now {
		if cfg.ResultTTLSec < 0 {
			return true
		}
		return uint64(now)-uint64(issuedAt) > uint64(cfg.ResultTTLSec)
	}
	if cfg.MaxClockSkewSec < 0 {
		return true
	}
	return uint64(issuedAt)-uint64(now) > uint64(cfg.MaxClockSkewSec)
}

// Result returns the stored settlement for one match.
func (a *MatchResultAttestation) Result(matchID string) (SettledResult, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	settlement, ok := a.settlements[matchID]
	if !ok {
		return SettledResult{}, false
	}
	return cloneSettledResult(settlement.result), true
}

// Pending reports how many settlement records are currently stored.
func (a *MatchResultAttestation) Pending() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return len(a.settlements)
}

// PurgeExpired removes settlement records past their retention window and
// reports how many were removed.
func (a *MatchResultAttestation) PurgeExpired(now int64) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureMapsLocked()
	return a.purgeDueLocked(now)
}

func (a *MatchResultAttestation) purgeDueLocked(now int64) int {
	if (len(a.settlements) > 0 && now >= a.minSettlementAt) ||
		(len(a.seen) > 0 && now >= a.minSeenExpiresAt) {
		return a.purgeLocked(now)
	}
	return 0
}

func (a *MatchResultAttestation) purgeLocked(now int64) int {
	removed := 0
	minSettlementAt := maxInt64Value
	for matchID, settlement := range a.settlements {
		if now >= settlement.expiresAt {
			delete(a.settlements, matchID)
			removed++
			continue
		}
		if settlement.expiresAt < minSettlementAt {
			minSettlementAt = settlement.expiresAt
		}
	}
	a.minSettlementAt = minSettlementAt

	minSeenExpiresAt := maxInt64Value
	for matchID, seen := range a.seen {
		if now >= seen.expiresAt {
			delete(a.seen, matchID)
			continue
		}
		if seen.expiresAt < minSeenExpiresAt {
			minSeenExpiresAt = seen.expiresAt
		}
	}
	a.minSeenExpiresAt = minSeenExpiresAt

	if removed > 0 {
		a.purgedCounter.Add(uint64(removed))
	}
	return removed
}

// Stats reports server, submission and settlement counters.
func (a *MatchResultAttestation) Stats() AttestationStats {
	a.mu.RLock()
	servers := len(a.servers)
	a.mu.RUnlock()
	return AttestationStats{
		Servers:   servers,
		Submitted: int(a.submittedCounter.Load()),
		Settled:   int(a.settledCounter.Load()),
		Rejected:  int(a.rejectedCounter.Load()),
		Replays:   int(a.replayCounter.Load()),
		Purged:    int(a.purgedCounter.Load()),
	}
}

type snapshotServer struct {
	ServerID string `json:"server_id"`
	Version  int    `json:"version"`
	Active   bool   `json:"active"`
	Secret   string `json:"secret"`
}

type snapshotSeen struct {
	MatchID   string `json:"match_id"`
	ExpiresAt int64  `json:"expires_at"`
}

type snapshotDocument struct {
	Version     int               `json:"version"`
	Config      AttestationConfig `json:"config"`
	Servers     []snapshotServer  `json:"servers"`
	Settlements []SettledResult   `json:"settlements"`
	Seen        []snapshotSeen    `json:"seen"`
	Stats       AttestationStats  `json:"stats"`
}

// Snapshot exports server keys, settlement records and counters.
func (a *MatchResultAttestation) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	document := snapshotDocument{
		Version: snapshotVersion,
		Config:  a.cfg,
		Stats: AttestationStats{
			Servers:   len(a.servers),
			Submitted: int(a.submittedCounter.Load()),
			Settled:   int(a.settledCounter.Load()),
			Rejected:  int(a.rejectedCounter.Load()),
			Replays:   int(a.replayCounter.Load()),
			Purged:    int(a.purgedCounter.Load()),
		},
	}
	for _, server := range a.servers {
		document.Servers = append(document.Servers, snapshotServer{
			ServerID: server.key.ServerID,
			Version:  server.key.Version,
			Active:   server.key.Active,
			Secret:   server.secret,
		})
	}
	sort.Slice(document.Servers, func(i, j int) bool {
		return document.Servers[i].ServerID < document.Servers[j].ServerID
	})
	for _, settlement := range a.settlements {
		document.Settlements = append(document.Settlements, cloneSettledResult(settlement.result))
	}
	sort.Slice(document.Settlements, func(i, j int) bool {
		return document.Settlements[i].MatchID < document.Settlements[j].MatchID
	})
	for matchID, seen := range a.seen {
		document.Seen = append(document.Seen, snapshotSeen{MatchID: matchID, ExpiresAt: seen.expiresAt})
	}
	sort.Slice(document.Seen, func(i, j int) bool {
		return document.Seen[i].MatchID < document.Seen[j].MatchID
	})
	return json.Marshal(document)
}

// Restore replaces the registry state from a snapshot.
func (a *MatchResultAttestation) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var document snapshotDocument
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&document); err != nil {
		return ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}
	if document.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(document); err != nil {
		return ErrBadSnapshot
	}

	servers := make(map[string]serverState, len(document.Servers))
	for _, server := range document.Servers {
		if server.ServerID == "" || server.Secret == "" || server.Version < 1 || !server.Active {
			return ErrBadSnapshot
		}
		if _, exists := servers[server.ServerID]; exists {
			return ErrBadSnapshot
		}
		servers[server.ServerID] = serverState{
			key:    AttestationKey{ServerID: server.ServerID, Version: server.Version, Active: true},
			secret: server.Secret,
		}
	}

	settlements := make(map[string]storedSettlement, len(document.Settlements))
	for _, settlement := range document.Settlements {
		if settlement.MatchID == "" || settlement.ServerID == "" || len(settlement.Players) == 0 {
			return ErrBadSnapshot
		}
		if _, ok := servers[settlement.ServerID]; !ok {
			return ErrBadSnapshot
		}
		check := MatchResult{
			MatchID:  settlement.MatchID,
			ServerID: settlement.ServerID,
			Players:  settlement.Players,
			Scores:   settlement.Scores,
		}
		if err := validatePlayerSet(check); err != nil {
			return ErrBadSnapshot
		}
		if err := validateScoreRange(check, document.Config); err != nil {
			return ErrBadSnapshot
		}
		if _, exists := settlements[settlement.MatchID]; exists {
			return ErrBadSnapshot
		}
		settlements[settlement.MatchID] = storedSettlement{
			result:    cloneSettledResult(settlement),
			expiresAt: saturatingAdd(settlement.SettledAt, document.Config.ResultTTLSec),
		}
	}
	if len(settlements) > effectivePendingLimit(document.Config) {
		return ErrBadSnapshot
	}

	seen := make(map[string]seenResult, len(document.Seen)+len(settlements))
	for _, record := range document.Seen {
		if record.MatchID == "" {
			return ErrBadSnapshot
		}
		if _, exists := seen[record.MatchID]; exists {
			return ErrBadSnapshot
		}
		seen[record.MatchID] = seenResult{expiresAt: record.ExpiresAt}
	}
	keepFor := saturatingAdd(document.Config.ResultTTLSec, saturatingAdd(maxInt64(0, document.Config.MaxClockSkewSec), 1))
	for matchID, settlement := range settlements {
		expiry := saturatingAdd(settlement.result.SettledAt, keepFor)
		if existing, ok := seen[matchID]; !ok || existing.expiresAt < expiry {
			seen[matchID] = seenResult{expiresAt: expiry}
		}
	}

	minSettlementAt := recomputeMinSettlement(settlements)
	minSeenExpiresAt := recomputeMinSeen(seen)

	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = document.Config
	a.servers = servers
	a.settlements = settlements
	a.seen = seen
	a.deferred = make(map[string]deferredResult)
	a.minSettlementAt = minSettlementAt
	a.minSeenExpiresAt = minSeenExpiresAt
	a.submittedCounter.Store(nonNegativeCounter(document.Stats.Submitted))
	a.settledCounter.Store(nonNegativeCounter(document.Stats.Settled))
	a.rejectedCounter.Store(nonNegativeCounter(document.Stats.Rejected))
	a.replayCounter.Store(nonNegativeCounter(document.Stats.Replays))
	a.purgedCounter.Store(nonNegativeCounter(document.Stats.Purged))
	return nil
}

func validateSnapshot(document snapshotDocument) error {
	if document.Config.MaxPending < 0 {
		return ErrBadSnapshot
	}
	if document.Stats.Submitted < 0 || document.Stats.Settled < 0 || document.Stats.Rejected < 0 ||
		document.Stats.Replays < 0 || document.Stats.Purged < 0 {
		return ErrBadSnapshot
	}
	return nil
}

func nonNegativeCounter(value int) uint64 {
	if value < 0 {
		return 0
	}
	return uint64(value)
}

func recomputeMinSettlement(settlements map[string]storedSettlement) int64 {
	min := maxInt64Value
	for _, settlement := range settlements {
		if settlement.expiresAt < min {
			min = settlement.expiresAt
		}
	}
	return min
}

func recomputeMinSeen(seen map[string]seenResult) int64 {
	min := maxInt64Value
	for _, record := range seen {
		if record.expiresAt < min {
			min = record.expiresAt
		}
	}
	return min
}

func (a *MatchResultAttestation) pendingLimitLocked() int {
	return effectivePendingLimit(a.cfg)
}

func effectivePendingLimit(cfg AttestationConfig) int {
	if cfg.MaxPending <= 0 || cfg.MaxPending > hardPendingLimit {
		return hardPendingLimit
	}
	return cfg.MaxPending
}

func (a *MatchResultAttestation) ensureMapsLocked() {
	if a.servers == nil {
		a.servers = make(map[string]serverState)
	}
	if a.settlements == nil {
		a.settlements = make(map[string]storedSettlement)
	}
	if a.seen == nil {
		a.seen = make(map[string]seenResult)
	}
	if a.deferred == nil {
		a.deferred = make(map[string]deferredResult)
	}
	if a.minSettlementAt == 0 {
		a.minSettlementAt = maxInt64Value
	}
	if a.minSeenExpiresAt == 0 {
		a.minSeenExpiresAt = maxInt64Value
	}
}

func (a *MatchResultAttestation) deferLocked(result MatchResult) {
	if _, exists := a.deferred[result.MatchID]; !exists && len(a.deferred) >= hardPendingLimit {
		for matchID := range a.deferred {
			delete(a.deferred, matchID)
			break
		}
	}
	a.deferred[result.MatchID] = deferredResult{signature: result.Signature}
}

func cloneMatchResult(result MatchResult) MatchResult {
	result.Players = append([]string(nil), result.Players...)
	result.Scores = cloneScores(result.Scores)
	return result
}

func cloneSettledResult(result SettledResult) SettledResult {
	result.Players = append([]string(nil), result.Players...)
	result.Scores = cloneScores(result.Scores)
	return result
}

func cloneScores(scores map[string]int) map[string]int {
	if scores == nil {
		return nil
	}
	cloned := make(map[string]int, len(scores))
	for player, score := range scores {
		cloned[player] = score
	}
	return cloned
}

func maxInt64(left, right int64) int64 {
	if left > right {
		return left
	}
	return right
}

func saturatingAdd(left, right int64) int64 {
	if right > 0 && left > maxInt64Value-right {
		return maxInt64Value
	}
	if right < 0 && left < minInt64Value-right {
		return minInt64Value
	}
	return left + right
}
