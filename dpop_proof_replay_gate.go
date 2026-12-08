package task

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
)

// DefaultReplayCacheLimit is the ceiling used when a gate is constructed with
// a non-positive CacheLimit. The operational acceptance ceiling for the
// proof-identifier replay cache is 4096 entries.
const DefaultReplayCacheLimit = 4096

// snapshotVersion marks the on-disk/exported snapshot encoding.
const snapshotVersion = 1

// nonceRandomBytes is the entropy of every server-issued nonce (256 bits).
const nonceRandomBytes = 32

// Errors reported while registering keys, issuing nonces and validating
// proofs of possession.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrKeyExists      = errors.New("key already registered")
	ErrKeyNotFound    = errors.New("key not registered")
	ErrKeyRevoked     = errors.New("key revoked")
	ErrProofFormat    = errors.New("malformed proof")
	ErrProofExpired   = errors.New("proof outside the accepted time window")
	ErrNonceUnknown   = errors.New("nonce was not issued")
	ErrNonceUsed      = errors.New("nonce already used")
	ErrNonceExpired   = errors.New("nonce expired")
	ErrMethodMismatch = errors.New("proof method does not match the request")
	ErrURLMismatch    = errors.New("proof target does not match the request")
	ErrTokenBinding   = errors.New("access token hash does not match")
	ErrProofReplay    = errors.New("proof identifier already used")
	ErrCacheFull      = errors.New("proof replay cache is full")
	ErrBadSnapshot    = errors.New("malformed snapshot")
)

// DPoPConfig carries the time windows and the bounded replay cache size.
type DPoPConfig struct {
	MaxProofAgeSec int64
	ClockSkewSec   int64
	NonceTTLSec    int64
	CacheLimit     int
}

// DPoPKey is one registered proof-of-possession key.
type DPoPKey struct {
	KeyID      string
	PublicKey  string
	Generation int
	Revoked    bool
}

// DPoPProof is one submitted proof. The signature covers the key identifier,
// request method, target, issue time, nonce, token hash and proof identifier.
type DPoPProof struct {
	KeyID           string
	JTI             string
	HTM             string
	HTU             string
	IAT             int64
	Nonce           string
	AccessTokenHash string
	Signature       string
}

// DPoPNonce is one server-issued single-use nonce.
type DPoPNonce struct {
	Value     string
	KeyID     string
	ExpiresAt int64
	Used      bool
}

// DPoPStats reports key, nonce and validation counters.
type DPoPStats struct {
	Keys         int
	IssuedNonces int
	Validated    int
	Rejected     int
	Replays      int
	PurgedNonces int
}

// jtiRecord is one retained proof-identifier entry. Its ExpiresAt is the last
// clock value at which the originating proof can still pass the age window;
// beyond it the identical proof is rejected as expired even if the record is
// still resident.
type jtiRecord struct {
	JTI       string `json:"jti"`
	KeyID     string `json:"key_id"`
	ExpiresAt int64  `json:"expires_at"`
}

// snapshotEnvelope is the versioned state encoding used by Snapshot/Restore.
type snapshotEnvelope struct {
	Version int         `json:"version"`
	Config  DPoPConfig  `json:"config"`
	Keys    []DPoPKey   `json:"keys"`
	Nonces  []DPoPNonce `json:"nonces"`
	JTIs    []jtiRecord `json:"jtis"`
	Stats   DPoPStats   `json:"stats"`
}

// CacheTrace is a point-in-time occupancy/counter view for sampling and
// cache-tracing tooling.
type CacheTrace struct {
	Keys         int `json:"keys"`
	Nonces       int `json:"nonces"`
	JTIs         int `json:"jtis"`
	CacheLimit   int `json:"cache_limit"`
	Validated    int `json:"validated"`
	Rejected     int `json:"rejected"`
	Replays      int `json:"replays"`
	PurgedNonces int `json:"purged_nonces"`
}

// DPoPProofGate owns registered keys, issued nonces and the bounded replay
// cache used to reject repeated proof identifiers.
//
// All mutable state is guarded by mu. ValidateProof performs stateless
// binding/time pre-checks without the lock and then runs the key/nonce/JTI
// check-and-commit as one atomic critical section, which makes concurrent
// submissions of the same proof linearizable: exactly one can win.
type DPoPProofGate struct {
	cfg DPoPConfig

	mu sync.Mutex

	keys   map[string]DPoPKey
	nonces map[string]DPoPNonce
	jtis   map[string]jtiRecord

	issuedNonces int
	validated    int
	rejected     int
	replays      int
	purgedNonces int
}

// NewDPoPProofGate builds an empty gate with the supplied limits.
func NewDPoPProofGate(cfg DPoPConfig) *DPoPProofGate {
	return &DPoPProofGate{
		cfg:    cfg,
		keys:   make(map[string]DPoPKey),
		nonces: make(map[string]DPoPNonce),
		jtis:   make(map[string]jtiRecord),
	}
}

// ensureMapsLocked lazily initializes the maps so a zero-value gate
// (DPoPProofGate{}) is safe to use without NewDPoPProofGate. The caller
// must hold g.mu.
func (g *DPoPProofGate) ensureMapsLocked() {
	if g.keys == nil {
		g.keys = make(map[string]DPoPKey)
	}
	if g.nonces == nil {
		g.nonces = make(map[string]DPoPNonce)
	}
	if g.jtis == nil {
		g.jtis = make(map[string]jtiRecord)
	}
}

// Config returns the configured windows and cache limit.
func (g *DPoPProofGate) Config() DPoPConfig {
	return g.cfg
}

// CacheLimit returns the enforced proof-identifier cache capacity. A
// non-positive configured limit falls back to DefaultReplayCacheLimit so the
// cache can never grow unbounded.
func (g *DPoPProofGate) CacheLimit() int {
	if g.cfg.CacheLimit > 0 {
		return g.cfg.CacheLimit
	}
	return DefaultReplayCacheLimit
}

// CacheTrace samples the current cache occupancy and validation counters.
func (g *DPoPProofGate) CacheTrace() CacheTrace {
	g.mu.Lock()
	defer g.mu.Unlock()
	return CacheTrace{
		Keys:         len(g.keys),
		Nonces:       len(g.nonces),
		JTIs:         len(g.jtis),
		CacheLimit:   g.CacheLimit(),
		Validated:    g.validated,
		Rejected:     g.rejected,
		Replays:      g.replays,
		PurgedNonces: g.purgedNonces,
	}
}

// RegisterKey binds one key identifier to a public key and starts its
// generation at one.
func (g *DPoPProofGate) RegisterKey(keyID, publicKey string) (DPoPKey, error) {
	if keyID == "" || publicKey == "" {
		return DPoPKey{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.ensureMapsLocked()

	if _, exists := g.keys[keyID]; exists {
		return DPoPKey{}, ErrKeyExists
	}
	key := DPoPKey{
		KeyID:      keyID,
		PublicKey:  publicKey,
		Generation: 1,
		Revoked:    false,
	}
	g.keys[keyID] = key
	return key, nil
}

// RevokeKey marks a registered key as unusable for new proofs.
func (g *DPoPProofGate) RevokeKey(keyID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	key, ok := g.keys[keyID]
	if !ok {
		return ErrKeyNotFound
	}
	key.Revoked = true
	g.keys[keyID] = key
	return nil
}

// KeyInfo returns a copy of one key record.
func (g *DPoPProofGate) KeyInfo(keyID string) (DPoPKey, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key, ok := g.keys[keyID]
	return key, ok
}

// IssueNonce returns a fresh single-use nonce bound to one key and expiring
// after the configured nonce lifetime. Every value is drawn from crypto/rand
// and is unique in the store, so a re-issue never reproduces an earlier
// nonce (the failure that could extend a replay window).
func (g *DPoPProofGate) IssueNonce(keyID string, now int64) (DPoPNonce, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	key, ok := g.keys[keyID]
	if !ok {
		return DPoPNonce{}, ErrKeyNotFound
	}
	if key.Revoked {
		return DPoPNonce{}, ErrKeyRevoked
	}

	value, err := g.newNonceValueLocked()
	if err != nil {
		return DPoPNonce{}, err
	}
	nonce := DPoPNonce{
		Value:     value,
		KeyID:     keyID,
		ExpiresAt: safeAdd(now, clampWindow(g.cfg.NonceTTLSec)),
		Used:      false,
	}
	g.nonces[value] = nonce
	g.issuedNonces++
	return nonce, nil
}

// ConsumeNonce marks one issued nonce as used without validating a proof.
func (g *DPoPProofGate) ConsumeNonce(value string, now int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	nonce, ok := g.nonces[value]
	if !ok {
		return ErrNonceUnknown
	}
	if nonce.ExpiresAt < now {
		return ErrNonceExpired
	}
	if nonce.Used {
		return ErrNonceUsed
	}
	nonce.Used = true
	g.nonces[value] = nonce
	return nil
}

// ValidateProof checks key state, time window, request binding, token binding,
// nonce state and proof identifier replay before accepting one proof.
func (g *DPoPProofGate) ValidateProof(proof DPoPProof, method, targetURL, accessToken string, now int64) (DPoPKey, error) {
	// Phase 1: stateless checks. These never mutate gate state, so a proof
	// rejected for binding/time reasons can be corrected and retried with the
	// same nonce and JTI (as the contract requires).
	if err := prevalidateProof(proof, method, targetURL, accessToken, now, g.cfg); err != nil {
		g.recordRejected()
		return DPoPKey{}, err
	}

	// Phase 2: atomic check-and-commit over all mutable replay state.
	g.mu.Lock()
	defer g.mu.Unlock()

	key, ok := g.keys[proof.KeyID]
	if !ok {
		return g.rejectLocked(ErrKeyNotFound)
	}
	if key.Revoked {
		return g.rejectLocked(ErrKeyRevoked)
	}

	// A JTI is a globally unique proof identifier: a seen value is a replay
	// regardless of which nonce accompanies the resubmission.
	if _, seen := g.jtis[proof.JTI]; seen {
		g.replays++
		return g.rejectLocked(ErrProofReplay)
	}

	nonce, ok := g.nonces[proof.Nonce]
	if !ok || nonce.KeyID != proof.KeyID {
		return g.rejectLocked(ErrNonceUnknown)
	}
	if nonce.ExpiresAt < now {
		return g.rejectLocked(ErrNonceExpired)
	}
	if nonce.Used {
		return g.rejectLocked(ErrNonceUsed)
	}

	limit := g.CacheLimit()
	if len(g.jtis) >= limit {
		// Fail closed at capacity, but first reclaim identifiers whose
		// retention window has elapsed so normal purge-driven turnover works
		// even when PurgeExpired is invoked slightly later.
		g.reclaimExpiredJTIsLocked(now)
		if len(g.jtis) >= limit {
			return g.rejectLocked(ErrCacheFull)
		}
	}

	// Commit the one-time claims atomically with the dedup insertion.
	nonce.Used = true
	g.nonces[proof.Nonce] = nonce

	jtiExpiry := safeAdd(proof.IAT, proofRetentionWindow(g.cfg))
	g.jtis[proof.JTI] = jtiRecord{
		JTI:       proof.JTI,
		KeyID:     proof.KeyID,
		ExpiresAt: jtiExpiry,
	}

	g.validated++
	return key, nil
}

// PurgeExpired drops expired nonces and proof identifiers and reports how many
// records were removed. Expiry is evaluated against the caller-supplied clock
// coordinate, matching every other time check in the gate.
func (g *DPoPProofGate) PurgeExpired(now int64) int {
	g.mu.Lock()
	defer g.mu.Unlock()

	removed := 0
	for value, nonce := range g.nonces {
		if nonce.ExpiresAt < now {
			delete(g.nonces, value)
			removed++
			g.purgedNonces++
		}
	}
	for jti, record := range g.jtis {
		if record.ExpiresAt < now {
			delete(g.jtis, jti)
			removed++
		}
	}
	return removed
}

// Stats reports registered keys, issued nonces and validation outcomes.
func (g *DPoPProofGate) Stats() DPoPStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.statsLocked()
}

// Snapshot exports keys, nonces and replay cache state.
func (g *DPoPProofGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	snapshot := snapshotEnvelope{
		Version: snapshotVersion,
		Config:  g.cfg,
		Keys:    make([]DPoPKey, 0, len(g.keys)),
		Nonces:  make([]DPoPNonce, 0, len(g.nonces)),
		JTIs:    make([]jtiRecord, 0, len(g.jtis)),
		Stats:   g.statsLocked(),
	}
	for _, key := range g.keys {
		snapshot.Keys = append(snapshot.Keys, key)
	}
	for _, nonce := range g.nonces {
		snapshot.Nonces = append(snapshot.Nonces, nonce)
	}
	for _, record := range g.jtis {
		snapshot.JTIs = append(snapshot.JTIs, record)
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, fmt.Errorf("encode snapshot: %w", err)
	}
	return data, nil
}

// Restore replaces the gate state from a snapshot. The snapshot is fully
// decoded and validated before the live state is touched, so a failed
// restore (including nil or corrupt data) leaves the existing gate intact.
func (g *DPoPProofGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot snapshotEnvelope
	if err := json.Unmarshal(data, &snapshot); err != nil || snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	keys := make(map[string]DPoPKey, len(snapshot.Keys))
	for _, key := range snapshot.Keys {
		if key.KeyID == "" {
			return ErrBadSnapshot
		}
		keys[key.KeyID] = key
	}
	nonces := make(map[string]DPoPNonce, len(snapshot.Nonces))
	for _, nonce := range snapshot.Nonces {
		if nonce.Value == "" {
			return ErrBadSnapshot
		}
		nonces[nonce.Value] = nonce
	}
	jtis := make(map[string]jtiRecord, len(snapshot.JTIs))
	for _, record := range snapshot.JTIs {
		if record.JTI == "" {
			return ErrBadSnapshot
		}
		jtis[record.JTI] = record
	}

	g.mu.Lock()
	g.keys = keys
	g.nonces = nonces
	g.jtis = jtis
	g.issuedNonces = snapshot.Stats.IssuedNonces
	g.validated = snapshot.Stats.Validated
	g.rejected = snapshot.Stats.Rejected
	g.replays = snapshot.Stats.Replays
	g.purgedNonces = snapshot.Stats.PurgedNonces
	g.mu.Unlock()
	return nil
}

// HashAccessToken returns the stable digest used to bind a proof to an access
// token without storing the token itself.
func HashAccessToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (g *DPoPProofGate) statsLocked() DPoPStats {
	return DPoPStats{
		Keys:         len(g.keys),
		IssuedNonces: g.issuedNonces,
		Validated:    g.validated,
		Rejected:     g.rejected,
		Replays:      g.replays,
		PurgedNonces: g.purgedNonces,
	}
}

// recordRejected increments the rejection counter from the lock-free
// pre-validation phase.
func (g *DPoPProofGate) recordRejected() {
	g.mu.Lock()
	g.rejected++
	g.mu.Unlock()
}

// rejectLocked records a rejection while the caller holds g.mu.
func (g *DPoPProofGate) rejectLocked(err error) (DPoPKey, error) {
	g.rejected++
	return DPoPKey{}, err
}

// reclaimExpiredJTIsLocked removes proof identifiers past their retention
// endpoint. The caller must hold g.mu.
func (g *DPoPProofGate) reclaimExpiredJTIsLocked(now int64) int {
	removed := 0
	for jti, record := range g.jtis {
		if record.ExpiresAt < now {
			delete(g.jtis, jti)
			removed++
		}
	}
	return removed
}

// newNonceValueLocked generates a collision-free random nonce value. The
// caller must hold g.mu.
func (g *DPoPProofGate) newNonceValueLocked() (string, error) {
	for attempt := 0; attempt < 16; attempt++ {
		raw := make([]byte, nonceRandomBytes)
		if _, err := rand.Read(raw); err != nil {
			return "", fmt.Errorf("read random nonce: %w", err)
		}
		value := hex.EncodeToString(raw)
		if _, exists := g.nonces[value]; !exists {
			return value, nil
		}
	}
	return "", errors.New("could not allocate a unique nonce value")
}

// prevalidateProof runs all state-independent checks in the contract order:
// well-formed claims, accepted time window, exact method binding, exact
// target binding and access-token hash binding.
func prevalidateProof(proof DPoPProof, method, targetURL, accessToken string, now int64, cfg DPoPConfig) error {
	if proof.KeyID == "" || proof.JTI == "" || proof.HTM == "" || proof.HTU == "" || proof.Nonce == "" {
		return ErrProofFormat
	}
	if !proofTimeAcceptable(proof.IAT, now, cfg) {
		return ErrProofExpired
	}
	if proof.HTM != method {
		return ErrMethodMismatch
	}
	if proof.HTU != targetURL {
		return ErrURLMismatch
	}
	if proof.AccessTokenHash != HashAccessToken(accessToken) {
		return ErrTokenBinding
	}
	return nil
}

// proofRetentionWindow is the total age allowance (proof lifetime plus clock
// skew) used both for the accepted IAT window and for JTI retention.
func proofRetentionWindow(cfg DPoPConfig) int64 {
	return safeAdd(clampWindow(cfg.MaxProofAgeSec), clampWindow(cfg.ClockSkewSec))
}

// proofTimeAcceptable reports whether IAT falls inside
// [now-(MaxProofAge+ClockSkew), now+ClockSkew]. Boundaries are inclusive.
// All arithmetic is saturating so extreme clock values cannot overflow.
func proofTimeAcceptable(iat, now int64, cfg DPoPConfig) bool {
	window := proofRetentionWindow(cfg)
	lower := safeSub(now, window)
	upper := safeAdd(now, clampWindow(cfg.ClockSkewSec))
	return iat >= lower && iat <= upper
}

// clampWindow turns nonsensical negative windows into zero while leaving the
// configured value visible through Config().
func clampWindow(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

// safeAdd returns a+b saturated at the int64 range.
func safeAdd(a, b int64) int64 {
	switch {
	case b > 0 && a > math.MaxInt64-b:
		return math.MaxInt64
	case b < 0 && a < math.MinInt64-b:
		return math.MinInt64
	default:
		return a + b
	}
}

// safeSub returns a-b saturated at the int64 range.
func safeSub(a, b int64) int64 {
	switch {
	case b > 0 && a < math.MinInt64+b:
		return math.MinInt64
	case b < 0 && a > math.MaxInt64+b:
		return math.MaxInt64
	default:
		return a - b
	}
}
