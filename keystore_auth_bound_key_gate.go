package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
	"sync"
)

const keySnapshotVersion = 1

const lockScreenResetReason = "lock screen removed"

// Errors reported while generating, authenticating and using bound keys.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrKeyExists      = errors.New("key already exists")
	ErrKeyNotFound    = errors.New("key not found")
	ErrKeyBudget      = errors.New("key budget exhausted")
	ErrKeyInvalidated = errors.New("key permanently invalidated")
	ErrKeyLocked      = errors.New("key locked")
	ErrAuthRequired   = errors.New("re-authentication required")
	ErrAuthFailed     = errors.New("authentication failed")
	ErrBadSnapshot    = errors.New("malformed keystore snapshot")
)

// KeyPolicy carries the limits fixed when a key is generated.
type KeyPolicy struct {
	AuthWindowTicks  uint64
	UsesPerAuth      int
	FailureThreshold int
	BaseLockoutTicks uint64
	MaxLockoutTicks  uint64
	MaxKeys          int
}

// KeyStatus is the lifecycle state of one bound key.
type KeyStatus string

// Key lifecycle states.
const (
	KeyUsable      KeyStatus = "usable"
	KeyNeedsAuth   KeyStatus = "needs-auth"
	KeyLocked      KeyStatus = "locked"
	KeyInvalidated KeyStatus = "invalidated"
)

// KeyRecord is the observable state of one authentication bound key.
type KeyRecord struct {
	Alias         string
	ScreenID      string
	Status        KeyStatus
	LastAuthTick  uint64
	UsesLeft      int
	FailedAuth    int
	LockedUntil   uint64
	Invalidated   bool
	InvalidReason string
	TotalUses     int
	Generation    uint64
}

// KeyStats aggregates key states and gate counters.
type KeyStats struct {
	Keys               int
	Usable             int
	Locked             int
	NeedsAuth          int
	Invalidated        int
	AuthFailures       int
	DeniedOperations   int
	ResetInvalidations int
}

// KeystoreAuthBoundKeyGate owns the authentication bound keys and their
// authentication state.
type KeystoreAuthBoundKeyGate struct {
	cfg                KeyPolicy
	mu                 sync.Mutex
	keys               map[string]*KeyRecord
	order              []string
	saturatedLocks     map[string]bool
	authFailures       int
	deniedOperations   int
	resetInvalidations int
}

// NewKeystoreAuthBoundKeyGate builds an empty gate with fixed policy limits.
func NewKeystoreAuthBoundKeyGate(policy KeyPolicy) *KeystoreAuthBoundKeyGate {
	return &KeystoreAuthBoundKeyGate{
		cfg:            policy,
		keys:           make(map[string]*KeyRecord),
		saturatedLocks: make(map[string]bool),
	}
}

// Policy returns the limits fixed at construction.
func (g *KeystoreAuthBoundKeyGate) Policy() KeyPolicy {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// Generate creates a key bound to one lock screen.
func (g *KeystoreAuthBoundKeyGate) Generate(alias, screenID string, now uint64) error {
	alias = strings.TrimSpace(alias)
	screenID = strings.TrimSpace(screenID)
	if alias == "" || screenID == "" {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if !validKeyPolicy(g.cfg) {
		return ErrInvalidRequest
	}

	if _, exists := g.keys[alias]; exists {
		return ErrKeyExists
	}
	if len(g.keys) >= g.cfg.MaxKeys {
		return ErrKeyBudget
	}
	record := &KeyRecord{
		Alias:    alias,
		ScreenID: screenID,
		Status:   KeyNeedsAuth,
		UsesLeft: g.cfg.UsesPerAuth,
	}
	g.keys[alias] = record
	g.order = append(g.order, alias)
	return nil
}

// Authenticate records one successful or failed user authentication.
func (g *KeystoreAuthBoundKeyGate) Authenticate(alias string, now uint64, ok bool) error {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if !validKeyPolicy(g.cfg) {
		return ErrInvalidRequest
	}

	record, exists := g.keys[alias]
	if !exists {
		return ErrKeyNotFound
	}
	if record.Invalidated {
		return ErrKeyInvalidated
	}
	g.expireEntryLocked(record, now)
	if record.Status == KeyLocked {
		return ErrKeyLocked
	}

	if ok {
		record.Status = KeyUsable
		record.LastAuthTick = now
		record.UsesLeft = g.cfg.UsesPerAuth
		record.FailedAuth = 0
		record.LockedUntil = 0
		delete(g.saturatedLocks, alias)
		if record.Generation != math.MaxUint64 {
			record.Generation++
		}
		return nil
	}

	record.FailedAuth++
	g.authFailures++
	if record.FailedAuth >= g.cfg.FailureThreshold {
		record.Status = KeyLocked
		record.LockedUntil, g.saturatedLocks[alias] = addTicks(now, g.lockTicksLocked(record.FailedAuth))
	}
	return ErrAuthFailed
}

// Sign produces a deterministic signature while the auth window is open.
func (g *KeystoreAuthBoundKeyGate) Sign(alias string, now uint64, payload []byte) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !validKeyPolicy(g.cfg) {
		g.deniedOperations++
		return nil, ErrInvalidRequest
	}

	record, err := g.consumeUseLocked(alias, now)
	if err != nil {
		g.deniedOperations++
		return nil, err
	}
	return signForKey(record, payload), nil
}

// Decrypt recovers plaintext while the auth window is open.
func (g *KeystoreAuthBoundKeyGate) Decrypt(alias string, now uint64, ciphertext []byte) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !validKeyPolicy(g.cfg) {
		g.deniedOperations++
		return nil, ErrInvalidRequest
	}

	if _, err := g.consumeUseLocked(alias, now); err != nil {
		g.deniedOperations++
		return nil, err
	}

	plaintext := make([]byte, len(ciphertext))
	copy(plaintext, ciphertext)
	return plaintext, nil
}

// LockRemaining reports how long the key stays locked at the given tick.
func (g *KeystoreAuthBoundKeyGate) LockRemaining(alias string, now uint64) uint64 {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return 0
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	record, exists := g.keys[alias]
	if !exists || record.Invalidated {
		return 0
	}
	g.expireEntryLocked(record, now)
	if record.Status != KeyLocked {
		return 0
	}
	if g.saturatedLocks[alias] {
		if now <= record.LockedUntil {
			return record.LockedUntil - now + 1
		}
		return 1
	}
	return record.LockedUntil - now
}

// Invalidate writes an irreversible invalidation mark with a reason.
func (g *KeystoreAuthBoundKeyGate) Invalidate(alias, reason string, now uint64) error {
	alias = strings.TrimSpace(alias)
	reason = strings.TrimSpace(reason)
	if alias == "" || reason == "" {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if !validKeyPolicy(g.cfg) {
		return ErrInvalidRequest
	}

	record, exists := g.keys[alias]
	if !exists {
		return ErrKeyNotFound
	}
	if record.Invalidated {
		return ErrKeyInvalidated
	}
	g.invalidateLocked(record, reason)
	return nil
}

// RemoveLockScreen invalidates every key bound to the removed lock screen.
func (g *KeystoreAuthBoundKeyGate) RemoveLockScreen(screenID string, now uint64) int {
	screenID = strings.TrimSpace(screenID)
	if screenID == "" {
		return 0
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	removed := 0
	for _, alias := range g.order {
		record := g.keys[alias]
		if record.Invalidated || record.ScreenID != screenID {
			continue
		}
		g.invalidateLocked(record, lockScreenResetReason+": "+screenID)
		g.resetInvalidations++
		removed++
	}
	return removed
}

// Key returns one key record.
func (g *KeystoreAuthBoundKeyGate) Key(alias string) (KeyRecord, bool) {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return KeyRecord{}, false
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	record, exists := g.keys[alias]
	if !exists {
		return KeyRecord{}, false
	}
	return *record, true
}

// Keys returns all keys in generation order.
func (g *KeystoreAuthBoundKeyGate) Keys() []KeyRecord {
	g.mu.Lock()
	defer g.mu.Unlock()

	records := make([]KeyRecord, 0, len(g.order))
	for _, alias := range g.order {
		records = append(records, *g.keys[alias])
	}
	return records
}

// Stats reports key states and accumulated counters.
func (g *KeystoreAuthBoundKeyGate) Stats() KeyStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	stats := KeyStats{
		Keys:               len(g.keys),
		AuthFailures:       g.authFailures,
		DeniedOperations:   g.deniedOperations,
		ResetInvalidations: g.resetInvalidations,
	}
	for _, alias := range g.order {
		switch g.keys[alias].Status {
		case KeyUsable:
			stats.Usable++
		case KeyLocked:
			stats.Locked++
		case KeyNeedsAuth:
			stats.NeedsAuth++
		case KeyInvalidated:
			stats.Invalidated++
		}
	}
	return stats
}

// Snapshot exports the policy, every key record and the counters.
func (g *KeystoreAuthBoundKeyGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	records := make([]KeyRecord, 0, len(g.order))
	for _, alias := range g.order {
		records = append(records, *g.keys[alias])
	}
	snapshot := keyGateSnapshot{
		Version:            keySnapshotVersion,
		Policy:             g.cfg,
		Keys:               records,
		SaturatedLocks:     g.saturatedAliasesLocked(),
		AuthFailures:       g.authFailures,
		DeniedOperations:   g.deniedOperations,
		ResetInvalidations: g.resetInvalidations,
	}
	return json.Marshal(snapshot)
}

// Restore replaces the gate state from a snapshot.
func (g *KeystoreAuthBoundKeyGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot keyGateSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}
	if snapshot.Version != keySnapshotVersion || !validKeyPolicy(snapshot.Policy) {
		return ErrBadSnapshot
	}
	if snapshot.AuthFailures < 0 || snapshot.DeniedOperations < 0 || snapshot.ResetInvalidations < 0 {
		return ErrBadSnapshot
	}
	if len(snapshot.Keys) > snapshot.Policy.MaxKeys {
		return ErrBadSnapshot
	}

	keys := make(map[string]*KeyRecord, len(snapshot.Keys))
	order := make([]string, 0, len(snapshot.Keys))
	saturated := make(map[string]bool, len(snapshot.SaturatedLocks))
	failuresOnKeys := 0
	invalidatedKeys := 0
	for i := range snapshot.Keys {
		record := snapshot.Keys[i]
		if record.Alias == "" || record.Alias != strings.TrimSpace(record.Alias) {
			return ErrBadSnapshot
		}
		if record.ScreenID == "" || record.ScreenID != strings.TrimSpace(record.ScreenID) {
			return ErrBadSnapshot
		}
		if _, exists := keys[record.Alias]; exists {
			return ErrBadSnapshot
		}
		if record.UsesLeft < 0 || record.UsesLeft > snapshot.Policy.UsesPerAuth ||
			record.FailedAuth < 0 || record.TotalUses < 0 {
			return ErrBadSnapshot
		}
		if record.Invalidated {
			if record.Status != KeyInvalidated || strings.TrimSpace(record.InvalidReason) == "" {
				return ErrBadSnapshot
			}
			invalidatedKeys++
		} else {
			if record.InvalidReason != "" {
				return ErrBadSnapshot
			}
			switch record.Status {
			case KeyUsable:
				if record.LockedUntil != 0 || record.UsesLeft == 0 || record.Generation == 0 {
					return ErrBadSnapshot
				}
			case KeyNeedsAuth:
				if record.LockedUntil != 0 {
					return ErrBadSnapshot
				}
			case KeyLocked:
				if record.LockedUntil == 0 || record.FailedAuth < snapshot.Policy.FailureThreshold {
					return ErrBadSnapshot
				}
			default:
				return ErrBadSnapshot
			}
		}
		failuresOnKeys += record.FailedAuth
		copied := record
		keys[record.Alias] = &copied
		order = append(order, record.Alias)
	}
	for _, alias := range snapshot.SaturatedLocks {
		if alias == "" || alias != strings.TrimSpace(alias) || saturated[alias] {
			return ErrBadSnapshot
		}
		record, exists := keys[alias]
		if !exists || record.Status != KeyLocked || record.LockedUntil != math.MaxUint64 {
			return ErrBadSnapshot
		}
		saturated[alias] = true
	}
	if snapshot.AuthFailures < failuresOnKeys ||
		snapshot.ResetInvalidations > invalidatedKeys {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	g.cfg = snapshot.Policy
	g.keys = keys
	g.order = order
	g.saturatedLocks = saturated
	g.authFailures = snapshot.AuthFailures
	g.deniedOperations = snapshot.DeniedOperations
	g.resetInvalidations = snapshot.ResetInvalidations
	g.mu.Unlock()
	return nil
}

type keyGateSnapshot struct {
	Version            int       `json:"version"`
	Policy             KeyPolicy `json:"policy"`
	Keys               []KeyRecord
	SaturatedLocks     []string `json:"saturated_locks,omitempty"`
	AuthFailures       int      `json:"auth_failures"`
	DeniedOperations   int      `json:"denied_operations"`
	ResetInvalidations int      `json:"reset_invalidations"`
}

func validKeyPolicy(policy KeyPolicy) bool {
	return policy.AuthWindowTicks > 0 &&
		policy.UsesPerAuth > 0 &&
		policy.FailureThreshold > 0 &&
		policy.BaseLockoutTicks > 0 &&
		policy.MaxLockoutTicks >= policy.BaseLockoutTicks &&
		policy.MaxKeys > 0
}

func (g *KeystoreAuthBoundKeyGate) expireEntryLocked(record *KeyRecord, now uint64) {
	if record.Invalidated {
		record.Status = KeyInvalidated
		return
	}
	if record.Status == KeyLocked && now >= record.LockedUntil {
		if !g.saturatedLocks[record.Alias] {
			record.Status = KeyNeedsAuth
			record.LockedUntil = 0
		}
	}
	if record.Status == KeyUsable && authWindowExpired(record, now, g.cfg.AuthWindowTicks) {
		record.Status = KeyNeedsAuth
	}
}

func (g *KeystoreAuthBoundKeyGate) consumeUseLocked(alias string, now uint64) (*KeyRecord, error) {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return nil, ErrInvalidRequest
	}
	record, exists := g.keys[alias]
	if !exists {
		return nil, ErrKeyNotFound
	}
	if record.Invalidated {
		return nil, ErrKeyInvalidated
	}
	g.expireEntryLocked(record, now)
	if record.Status == KeyLocked {
		return nil, ErrKeyLocked
	}
	if record.Status != KeyUsable || authWindowExpired(record, now, g.cfg.AuthWindowTicks) {
		record.Status = KeyNeedsAuth
		return nil, ErrAuthRequired
	}
	if record.UsesLeft <= 0 {
		record.Status = KeyNeedsAuth
		return nil, ErrAuthRequired
	}

	record.UsesLeft--
	record.TotalUses++
	if record.UsesLeft == 0 {
		record.Status = KeyNeedsAuth
	}
	return record, nil
}

func authWindowExpired(record *KeyRecord, now, window uint64) bool {
	if now < record.LastAuthTick {
		return true
	}
	return now-record.LastAuthTick >= window
}

func (g *KeystoreAuthBoundKeyGate) lockTicksLocked(failed int) uint64 {
	base := g.cfg.BaseLockoutTicks
	maximum := g.cfg.MaxLockoutTicks
	excess := failed - g.cfg.FailureThreshold
	if excess <= 0 {
		return base
	}
	if excess >= 64 || base > maximum>>uint(excess) {
		return maximum
	}
	waited := base << uint(excess)
	if waited > maximum {
		return maximum
	}
	return waited
}

func addTicks(now, duration uint64) (uint64, bool) {
	if duration > math.MaxUint64-now {
		return math.MaxUint64, true
	}
	return now + duration, false
}

func (g *KeystoreAuthBoundKeyGate) invalidateLocked(record *KeyRecord, reason string) {
	record.Invalidated = true
	record.Status = KeyInvalidated
	record.InvalidReason = reason
	record.LockedUntil = 0
	delete(g.saturatedLocks, record.Alias)
}

func (g *KeystoreAuthBoundKeyGate) saturatedAliasesLocked() []string {
	if len(g.saturatedLocks) == 0 {
		return nil
	}
	aliases := make([]string, 0, len(g.saturatedLocks))
	for _, alias := range g.order {
		if g.saturatedLocks[alias] {
			aliases = append(aliases, alias)
		}
	}
	return aliases
}

func signForKey(record *KeyRecord, payload []byte) []byte {
	digest := sha256.New()
	_, _ = io.WriteString(digest, "keystore-auth-bound-key-sign-v1\x00")
	_, _ = io.WriteString(digest, record.Alias)
	_, _ = digest.Write([]byte{0})
	_, _ = io.WriteString(digest, record.ScreenID)
	_, _ = digest.Write([]byte{0})
	_, _ = digest.Write(payload)
	return digest.Sum(nil)
}
