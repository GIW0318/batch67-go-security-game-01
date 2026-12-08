package task

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"sync"
)

// Errors reported while running fast authentication cache lookups and full
// authentication fallbacks.
var (
	ErrInvalidRequest     = errors.New("invalid request")
	ErrAccountExists      = errors.New("account already registered")
	ErrAccountNotFound    = errors.New("account not registered")
	ErrChallengeNotFound  = errors.New("challenge not found")
	ErrChallengeReused    = errors.New("challenge already consumed")
	ErrChallengeExpired   = errors.New("challenge lifetime exhausted")
	ErrAddressMismatch    = errors.New("address prefix does not match the cache entry")
	ErrCacheMiss          = errors.New("fast authentication cache miss")
	ErrProofInvalid       = errors.New("password proof invalid")
	ErrInsecureChannel    = errors.New("full authentication requires a protected channel or server key")
	ErrServerKeyMismatch  = errors.New("server key not accepted")
	ErrGenerationMismatch = errors.New("credential generation mismatch")
	ErrFastAuthFrozen     = errors.New("fast authentication path frozen for this account")
	ErrPendingBudget      = errors.New("pending challenge budget exhausted")
	ErrBadSnapshot        = errors.New("malformed authentication cache snapshot")
)

// FastAuthConfig carries cache lifetime, pending budget, key overlap and
// failure freeze thresholds.
type FastAuthConfig struct {
	CacheTTL        time.Duration
	MaxPending      int
	KeyOverlap      time.Duration
	FreezeThreshold int
}

// FastAuthCacheEntry is one fast authentication cache record.
type FastAuthCacheEntry struct {
	Account              string
	CredentialGeneration uint64
	ChallengeDigest      []byte
	AddressPrefix        string
	ExpiresAt            time.Time
}

// FastAuthChallenge is one server challenge bound to an account, a credential
// generation and an address prefix.
type FastAuthChallenge struct {
	ChallengeID          string
	Account              string
	AddressPrefix        string
	CredentialGeneration uint64
	Nonce                []byte
	ExpiresAt            time.Time
}

// FastAuthSession is the public outcome of one authentication.
type FastAuthSession struct {
	SessionID            string
	Account              string
	Path                 string
	AddressPrefix        string
	CredentialGeneration uint64
	CreatedAt            time.Time
}

// FastAuthStats reports cache and authentication counters.
type FastAuthStats struct {
	Accounts      int
	FastHits      int
	FullAuths     int
	Rejections    int
	Freezes       int
	Invalidations int
}

type fastAccount struct {
	generation uint64
	verifier   []byte
	failures   int
	frozen     bool
}

// fastCacheKey is the complete cache identity. Generation, address prefix and
// the verifier-bound challenge digest are all part of the key, so an entry can
// never be selected on account name alone.
type fastCacheKey struct {
	account    string
	generation uint64
	prefix     string
	digest     [sha256.Size]byte
}

type fastCacheRecord struct {
	entry     FastAuthCacheEntry
	createdAt time.Time
}

type fastPending struct {
	challenge FastAuthChallenge
	digest    [sha256.Size]byte
	consumed  bool
	active    bool
}

type serverKeyState struct {
	hasCurrent      bool
	currentPublic   []byte
	currentPrivate  []byte
	hasPrevious     bool
	previousPublic  []byte
	previousPrivate []byte
	previousExpires time.Time
}

// MysqlFastAuthCache owns account credentials, cache entries, server keys,
// pending challenges and failure counters.
type MysqlFastAuthCache struct {
	cfg FastAuthConfig
	now time.Time
	mu  sync.Mutex

	accounts map[string]*fastAccount

	cache          map[fastCacheKey]fastCacheRecord
	cacheByAccount map[string]map[fastCacheKey]struct{}
	lastCacheKey   map[string]fastCacheKey

	pending          map[string]*fastPending
	pendingByAccount map[string]map[string]struct{}
	activePending    map[string]int

	server serverKeyState

	stats     FastAuthStats
	idCounter uint64
}

// NewMysqlFastAuthCache builds an empty authentication cache.
func NewMysqlFastAuthCache(cfg FastAuthConfig) *MysqlFastAuthCache {
	return &MysqlFastAuthCache{
		cfg:              cfg,
		now:              time.Now(),
		accounts:         make(map[string]*fastAccount),
		cache:            make(map[fastCacheKey]fastCacheRecord),
		cacheByAccount:   make(map[string]map[fastCacheKey]struct{}),
		lastCacheKey:     make(map[string]fastCacheKey),
		pending:          make(map[string]*fastPending),
		pendingByAccount: make(map[string]map[string]struct{}),
		activePending:    make(map[string]int),
	}
}

// Config returns the limits the cache was built with.
func (m *MysqlFastAuthCache) Config() FastAuthConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// SetNow moves the module clock used for cache and challenge deadlines.
func (m *MysqlFastAuthCache) SetNow(now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = now
}

// SetServerKey installs a server key pair and keeps the previous key for the
// overlap window.
func (m *MysqlFastAuthCache) SetServerKey(publicKey []byte, privateKey []byte) error {
	if len(publicKey) == 0 || len(privateKey) == 0 {
		return ErrInvalidRequest
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.server.hasCurrent {
		if m.cfg.KeyOverlap > 0 {
			m.server.hasPrevious = true
			m.server.previousPublic = append([]byte(nil), m.server.currentPublic...)
			m.server.previousPrivate = append([]byte(nil), m.server.currentPrivate...)
			m.server.previousExpires = m.now.Add(m.cfg.KeyOverlap)
		} else {
			m.clearPreviousServerKeyLocked()
		}
	}

	m.server.hasCurrent = true
	m.server.currentPublic = append([]byte(nil), publicKey...)
	m.server.currentPrivate = append([]byte(nil), privateKey...)
	return nil
}

func (m *MysqlFastAuthCache) clearPreviousServerKeyLocked() {
	m.server.hasPrevious = false
	m.server.previousPublic = nil
	m.server.previousPrivate = nil
	m.server.previousExpires = time.Time{}
}

// RegisterAccount registers one account with its initial credential generation
// and verifier secret.
func (m *MysqlFastAuthCache) RegisterAccount(account string, generation uint64, verifier []byte) error {
	if account == "" || generation == 0 || len(verifier) == 0 {
		return ErrInvalidRequest
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.accounts[account]; exists {
		return ErrAccountExists
	}
	m.accounts[account] = &fastAccount{
		generation: generation,
		verifier:   append([]byte(nil), verifier...),
	}
	m.stats.Accounts = len(m.accounts)
	return nil
}

// RotateCredential advances the credential generation of one account and
// invalidates its cache entry.
func (m *MysqlFastAuthCache) RotateCredential(account string) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	acct, ok := m.accounts[account]
	if !ok {
		return 0, ErrAccountNotFound
	}
	if acct.generation == ^uint64(0) {
		return 0, ErrInvalidRequest
	}
	acct.generation++

	removed := m.removeAccountCacheLocked(account)
	m.stats.Invalidations += removed

	// Old challenges remain as tombstones so that a replay of a challenge
	// issued before rotation still yields ErrGenerationMismatch. They no
	// longer occupy the pending budget.
	if n := m.activePending[account]; n > 0 {
		m.activePending[account] = 0
	}
	return acct.generation, nil
}

// IssueChallenge produces one challenge bound to the account and address
// prefix.
func (m *MysqlFastAuthCache) IssueChallenge(account string, addressPrefix string) (FastAuthChallenge, error) {
	if account == "" || addressPrefix == "" {
		return FastAuthChallenge{}, ErrInvalidRequest
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	acct, ok := m.accounts[account]
	if !ok {
		return FastAuthChallenge{}, ErrAccountNotFound
	}

	m.purgeExpiredPendingLocked(account, m.now)

	if m.activePending[account] >= m.cfg.MaxPending {
		return FastAuthChallenge{}, ErrPendingBudget
	}

	for {
		id := m.newIDLocked()
		if _, exists := m.pending[id]; !exists {
			var nonce [32]byte
			if _, err := rand.Read(nonce[:]); err != nil {
				return FastAuthChallenge{}, ErrInvalidRequest
			}
			challenge := FastAuthChallenge{
				ChallengeID:          id,
				Account:              account,
				AddressPrefix:        addressPrefix,
				CredentialGeneration: acct.generation,
				Nonce:                nonce[:],
				ExpiresAt:            m.now.Add(m.cfg.CacheTTL),
			}
			rec := &fastPending{
				challenge: challenge,
				digest:    challengeDigest(challenge),
				active:    true,
			}
			m.pending[id] = rec
			if m.pendingByAccount[account] == nil {
				m.pendingByAccount[account] = make(map[string]struct{})
			}
			m.pendingByAccount[account][id] = struct{}{}
			m.activePending[account]++
			return copyChallenge(challenge), nil
		}
	}
}

// ProveChallenge produces the client proof over one challenge.
func (m *MysqlFastAuthCache) ProveChallenge(challenge FastAuthChallenge) ([]byte, error) {
	if challenge.Account == "" {
		return nil, ErrInvalidRequest
	}

	m.mu.Lock()
	acct, ok := m.accounts[challenge.Account]
	if !ok {
		m.mu.Unlock()
		return nil, ErrAccountNotFound
	}
	verifier := append([]byte(nil), acct.verifier...)
	m.mu.Unlock()

	return proofDigest(verifier, challenge), nil
}

// FastAuth attempts the cached fast path and falls back to a cache miss when
// the entry, generation or address prefix does not match.
func (m *MysqlFastAuthCache) FastAuth(challenge FastAuthChallenge, proof []byte) (FastAuthSession, error) {
	m.mu.Lock()

	rec, err := m.validateChallengeLocked(challenge)
	if err != nil {
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, err
	}
	if rec.consumed {
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, ErrChallengeReused
	}
	if !m.now.Before(rec.challenge.ExpiresAt) {
		m.expirePendingLocked(rec.challenge.ChallengeID)
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, ErrChallengeExpired
	}

	acct, ok := m.accounts[challenge.Account]
	if !ok {
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, ErrAccountNotFound
	}
	if acct.frozen {
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, ErrFastAuthFrozen
	}
	if acct.generation != challenge.CredentialGeneration {
		// The fast path is an optimization; a stale generation is a miss and
		// the caller can retry with full authentication.
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, ErrCacheMiss
	}

	digest := cacheBindingDigest(acct.verifier, challenge.Account, challenge.CredentialGeneration, challenge.AddressPrefix)
	key := fastCacheKey{
		account:    challenge.Account,
		generation: challenge.CredentialGeneration,
		prefix:     challenge.AddressPrefix,
		digest:     digest,
	}

	entry, hit := m.cache[key]
	if !hit {
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, ErrCacheMiss
	}
	if !m.now.Before(entry.entry.ExpiresAt) {
		m.removeCacheKeyLocked(key)
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, ErrCacheMiss
	}
	if entry.entry.Account != challenge.Account ||
		entry.entry.CredentialGeneration != challenge.CredentialGeneration ||
		entry.entry.AddressPrefix != challenge.AddressPrefix ||
		!bytes.Equal(entry.entry.ChallengeDigest, digest[:]) {
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, ErrCacheMiss
	}

	// Consume the challenge exactly once before releasing the lock. All other
	// concurrent attempts for this challenge observe ErrChallengeReused.
	rec.consumed = true
	if rec.active {
		rec.active = false
		if n := m.activePending[challenge.Account]; n > 1 {
			m.activePending[challenge.Account] = n - 1
		} else {
			m.activePending[challenge.Account] = 0
		}
	}
	verifier := append([]byte(nil), acct.verifier...)
	now := m.now
	m.mu.Unlock()

	if !hmac.Equal(proofDigest(verifier, challenge), proof) {
		m.mu.Lock()
		m.noteRejectionLocked()
		if a := m.accounts[challenge.Account]; a != nil {
			m.noteProofFailureLocked(a)
		}
		m.mu.Unlock()
		return FastAuthSession{}, ErrProofInvalid
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	acct, ok = m.accounts[challenge.Account]
	if !ok {
		m.noteRejectionLocked()
		return FastAuthSession{}, ErrAccountNotFound
	}
	if acct.generation != challenge.CredentialGeneration {
		m.noteRejectionLocked()
		return FastAuthSession{}, ErrGenerationMismatch
	}
	acct.failures = 0
	acct.frozen = false
	m.stats.FastHits++
	session := m.newSessionLocked(challenge, "fast", now)
	return session, nil
}

// FullAuth runs the full authentication path. It fails closed when the channel
// is not protected and no server public key is supplied.
func (m *MysqlFastAuthCache) FullAuth(challenge FastAuthChallenge, proof []byte, protected bool, serverPublicKey []byte) (FastAuthSession, error) {
	m.mu.Lock()

	rec, err := m.validateChallengeLocked(challenge)
	if err != nil {
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, err
	}
	if rec.consumed {
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, ErrChallengeReused
	}
	if !m.now.Before(rec.challenge.ExpiresAt) {
		m.expirePendingLocked(rec.challenge.ChallengeID)
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, ErrChallengeExpired
	}

	acct, ok := m.accounts[challenge.Account]
	if !ok {
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, ErrAccountNotFound
	}
	if acct.generation != challenge.CredentialGeneration {
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, ErrGenerationMismatch
	}

	if !protected && len(serverPublicKey) == 0 {
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, ErrInsecureChannel
	}
	if len(serverPublicKey) != 0 && !m.serverKeyAcceptedLocked(serverPublicKey) {
		m.noteRejectionLocked()
		m.mu.Unlock()
		return FastAuthSession{}, ErrServerKeyMismatch
	}

	// Consume only after every non-destructive precondition has passed. A
	// failed channel/key check therefore leaves the challenge usable for a
	// retry, while a successful consume makes concurrent replays lose.
	rec.consumed = true
	if rec.active {
		rec.active = false
		if n := m.activePending[challenge.Account]; n > 1 {
			m.activePending[challenge.Account] = n - 1
		} else {
			m.activePending[challenge.Account] = 0
		}
	}
	verifier := append([]byte(nil), acct.verifier...)
	now := m.now
	m.mu.Unlock()

	if !hmac.Equal(proofDigest(verifier, challenge), proof) {
		m.mu.Lock()
		m.noteRejectionLocked()
		if a := m.accounts[challenge.Account]; a != nil {
			m.noteProofFailureLocked(a)
		}
		m.mu.Unlock()
		return FastAuthSession{}, ErrProofInvalid
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	acct, ok = m.accounts[challenge.Account]
	if !ok {
		m.noteRejectionLocked()
		return FastAuthSession{}, ErrAccountNotFound
	}
	if acct.generation != challenge.CredentialGeneration {
		m.noteRejectionLocked()
		return FastAuthSession{}, ErrGenerationMismatch
	}

	acct.failures = 0
	acct.frozen = false
	m.stats.FullAuths++
	m.putCacheLocked(challenge, acct.verifier, now)
	session := m.newSessionLocked(challenge, "full", now)
	return session, nil
}

// CacheEntry returns the current cache record of one account.
func (m *MysqlFastAuthCache) CacheEntry(account string) (FastAuthCacheEntry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key, ok := m.lastCacheKey[account]
	if !ok {
		return FastAuthCacheEntry{}, false
	}
	rec, ok := m.cache[key]
	if !ok {
		delete(m.lastCacheKey, account)
		return FastAuthCacheEntry{}, false
	}
	if !m.now.Before(rec.entry.ExpiresAt) {
		m.removeCacheKeyLocked(key)
		return FastAuthCacheEntry{}, false
	}
	return copyCacheEntry(rec.entry), true
}

// Frozen reports whether the fast path of one account is frozen.
func (m *MysqlFastAuthCache) Frozen(account string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	acct, ok := m.accounts[account]
	return ok && acct.frozen
}

// Stats reports authentication and cache counters.
func (m *MysqlFastAuthCache) Stats() FastAuthStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	stats := m.stats
	stats.Accounts = len(m.accounts)
	return stats
}

func (m *MysqlFastAuthCache) validateChallengeLocked(challenge FastAuthChallenge) (*fastPending, error) {
	if challenge.ChallengeID == "" || challenge.Account == "" || challenge.AddressPrefix == "" {
		return nil, ErrChallengeNotFound
	}
	rec, ok := m.pending[challenge.ChallengeID]
	if !ok {
		return nil, ErrChallengeNotFound
	}
	if challenge.Account != rec.challenge.Account {
		return nil, ErrChallengeNotFound
	}
	if challenge.AddressPrefix != rec.challenge.AddressPrefix {
		return nil, ErrAddressMismatch
	}
	if challenge.CredentialGeneration != rec.challenge.CredentialGeneration {
		return nil, ErrGenerationMismatch
	}
	digest := challengeDigest(challenge)
	if !hmac.Equal(digest[:], rec.digest[:]) {
		return nil, ErrChallengeNotFound
	}
	return rec, nil
}

func (m *MysqlFastAuthCache) serverKeyAcceptedLocked(key []byte) bool {
	if m.server.hasCurrent && subtle.ConstantTimeCompare(key, m.server.currentPublic) == 1 {
		return true
	}
	if m.server.hasPrevious && m.now.Before(m.server.previousExpires) &&
		subtle.ConstantTimeCompare(key, m.server.previousPublic) == 1 {
		return true
	}
	return false
}

func (m *MysqlFastAuthCache) noteRejectionLocked() {
	m.stats.Rejections++
}

func (m *MysqlFastAuthCache) noteProofFailureLocked(acct *fastAccount) {
	if acct.failures < int(^uint(0)>>1) {
		acct.failures++
	}
	if m.cfg.FreezeThreshold > 0 && !acct.frozen && acct.failures >= m.cfg.FreezeThreshold {
		acct.frozen = true
		m.stats.Freezes++
	}
}

func (m *MysqlFastAuthCache) newSessionLocked(challenge FastAuthChallenge, path string, now time.Time) FastAuthSession {
	return FastAuthSession{
		SessionID:            m.newIDLocked(),
		Account:              challenge.Account,
		Path:                 path,
		AddressPrefix:        challenge.AddressPrefix,
		CredentialGeneration: challenge.CredentialGeneration,
		CreatedAt:            now,
	}
}

func (m *MysqlFastAuthCache) newIDLocked() string {
	m.idCounter++
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return fmt.Sprintf("%016x-%x", m.idCounter, raw[:])
	}
	return fmt.Sprintf("%016x-%d", m.idCounter, m.now.UnixNano())
}

func (m *MysqlFastAuthCache) purgeExpiredPendingLocked(account string, now time.Time) {
	ids := m.pendingByAccount[account]
	for id := range ids {
		rec, ok := m.pending[id]
		if !ok {
			delete(ids, id)
			continue
		}
		if !now.Before(rec.challenge.ExpiresAt) {
			if rec.active && m.activePending[account] > 0 {
				m.activePending[account]--
			}
			delete(m.pending, id)
			delete(ids, id)
		}
	}
	if len(ids) == 0 {
		delete(m.pendingByAccount, account)
	}
}

func (m *MysqlFastAuthCache) expirePendingLocked(id string) {
	rec, ok := m.pending[id]
	if !ok {
		return
	}
	account := rec.challenge.Account
	if rec.active && m.activePending[account] > 0 {
		m.activePending[account]--
	}
	delete(m.pending, id)
	if ids := m.pendingByAccount[account]; ids != nil {
		delete(ids, id)
		if len(ids) == 0 {
			delete(m.pendingByAccount, account)
		}
	}
}

func (m *MysqlFastAuthCache) putCacheLocked(challenge FastAuthChallenge, verifier []byte, now time.Time) {
	digest := cacheBindingDigest(verifier, challenge.Account, challenge.CredentialGeneration, challenge.AddressPrefix)
	key := fastCacheKey{
		account:    challenge.Account,
		generation: challenge.CredentialGeneration,
		prefix:     challenge.AddressPrefix,
		digest:     digest,
	}
	entry := FastAuthCacheEntry{
		Account:              challenge.Account,
		CredentialGeneration: challenge.CredentialGeneration,
		ChallengeDigest:      digest[:],
		AddressPrefix:        challenge.AddressPrefix,
		ExpiresAt:            now.Add(m.cfg.CacheTTL),
	}
	m.cache[key] = fastCacheRecord{entry: entry, createdAt: now}
	if m.cacheByAccount[challenge.Account] == nil {
		m.cacheByAccount[challenge.Account] = make(map[fastCacheKey]struct{})
	}
	m.cacheByAccount[challenge.Account][key] = struct{}{}
	m.lastCacheKey[challenge.Account] = key
}

func (m *MysqlFastAuthCache) removeCacheKeyLocked(key fastCacheKey) {
	rec, ok := m.cache[key]
	if !ok {
		return
	}
	delete(m.cache, key)
	if keys := m.cacheByAccount[rec.entry.Account]; keys != nil {
		delete(keys, key)
		if len(keys) == 0 {
			delete(m.cacheByAccount, rec.entry.Account)
		}
	}
	if last, ok := m.lastCacheKey[rec.entry.Account]; ok && last == key {
		delete(m.lastCacheKey, rec.entry.Account)
		if keys := m.cacheByAccount[rec.entry.Account]; len(keys) > 0 {
			// The public entry is the most recently written one. Recover the
			// newest remaining record without performing a second lookup on
			// the authentication fast path.
			var bestKey fastCacheKey
			var best time.Time
			for candidate := range keys {
				c := m.cache[candidate]
				if best.IsZero() || c.createdAt.After(best) {
					best = c.createdAt
					bestKey = candidate
				}
			}
			m.lastCacheKey[rec.entry.Account] = bestKey
		}
	}
}

func (m *MysqlFastAuthCache) removeAccountCacheLocked(account string) int {
	keys := m.cacheByAccount[account]
	removed := 0
	for key := range keys {
		delete(m.cache, key)
		removed++
	}
	delete(m.cacheByAccount, account)
	delete(m.lastCacheKey, account)
	return removed
}

func copyChallenge(c FastAuthChallenge) FastAuthChallenge {
	c.Nonce = append([]byte(nil), c.Nonce...)
	return c
}

func copyCacheEntry(e FastAuthCacheEntry) FastAuthCacheEntry {
	e.ChallengeDigest = append([]byte(nil), e.ChallengeDigest...)
	return e
}

func addField(dst []byte, field []byte) []byte {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(field)))
	dst = append(dst, size[:]...)
	return append(dst, field...)
}

func addUint64(dst []byte, value uint64) []byte {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], value)
	return append(dst, buf[:]...)
}

func challengeCanonical(c FastAuthChallenge) []byte {
	var out []byte
	out = append(out, "fast-auth-challenge-v1"...)
	out = addField(out, []byte(c.ChallengeID))
	out = addField(out, []byte(c.Account))
	out = addField(out, []byte(c.AddressPrefix))
	out = addUint64(out, c.CredentialGeneration)
	out = addField(out, c.Nonce)
	out = addUint64(out, uint64(c.ExpiresAt.UnixNano()))
	return out
}

func challengeDigest(c FastAuthChallenge) [sha256.Size]byte {
	sum := sha256.Sum256(challengeCanonical(c))
	return sum
}

func proofDigest(verifier []byte, c FastAuthChallenge) []byte {
	mac := hmac.New(sha256.New, verifier)
	mac.Write([]byte("fast-auth-proof-v1"))
	mac.Write(challengeCanonical(c))
	return mac.Sum(nil)
}

func cacheBindingDigest(verifier []byte, account string, generation uint64, prefix string) [sha256.Size]byte {
	mac := hmac.New(sha256.New, verifier)
	mac.Write([]byte("fast-auth-cache-binding-v1"))
	mac.Write(addField(nil, []byte(account)))
	mac.Write(addUint64(nil, generation))
	mac.Write(addField(nil, []byte(prefix)))
	var out [sha256.Size]byte
	copy(out[:], mac.Sum(nil))
	return out
}

// Snapshot exports accounts, cache entries, key state and counters.
func (m *MysqlFastAuthCache) Snapshot() ([]byte, error) {
	m.mu.Lock()
	snap := cacheSnapshot{
		Magic:   snapshotMagic,
		Version: snapshotVersion,
		Config:  m.cfg,
		Now:     m.now,
		Stats:   m.stats,
	}
	snap.Stats.Accounts = len(m.accounts)

	for name, acct := range m.accounts {
		snap.Accounts = append(snap.Accounts, snapshotAccount{
			Account:    name,
			Generation: acct.generation,
			Verifier:   append([]byte(nil), acct.verifier...),
			Failures:   acct.failures,
			Frozen:     acct.frozen,
		})
	}
	for _, rec := range m.cache {
		snap.Cache = append(snap.Cache, snapshotCache{
			Account:              rec.entry.Account,
			CredentialGeneration: rec.entry.CredentialGeneration,
			ChallengeDigest:      append([]byte(nil), rec.entry.ChallengeDigest...),
			AddressPrefix:        rec.entry.AddressPrefix,
			ExpiresAt:            rec.entry.ExpiresAt,
			CreatedAt:            rec.createdAt,
		})
	}
	for _, rec := range m.pending {
		snap.Pending = append(snap.Pending, snapshotPending{
			Challenge: copyChallenge(rec.challenge),
			Digest:    append([]byte(nil), rec.digest[:]...),
			Consumed:  rec.consumed,
			Active:    rec.active,
		})
	}
	snap.Server = snapshotServerKeys{
		HasCurrent:      m.server.hasCurrent,
		CurrentPublic:   append([]byte(nil), m.server.currentPublic...),
		CurrentPrivate:  append([]byte(nil), m.server.currentPrivate...),
		HasPrevious:     m.server.hasPrevious,
		PreviousPublic:  append([]byte(nil), m.server.previousPublic...),
		PreviousPrivate: append([]byte(nil), m.server.previousPrivate...),
		PreviousExpires: m.server.previousExpires,
	}
	m.mu.Unlock()

	return json.Marshal(snap)
}

// Restore replaces the whole cache state from a snapshot.
func (m *MysqlFastAuthCache) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snap cacheSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Magic != snapshotMagic || snap.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if snap.Config.CacheTTL < 0 || snap.Config.KeyOverlap < 0 ||
		snap.Config.MaxPending < 0 || snap.Config.FreezeThreshold < 0 {
		return ErrBadSnapshot
	}
	if snap.Stats.FastHits < 0 || snap.Stats.FullAuths < 0 || snap.Stats.Rejections < 0 ||
		snap.Stats.Freezes < 0 || snap.Stats.Invalidations < 0 {
		return ErrBadSnapshot
	}

	accounts := make(map[string]*fastAccount, len(snap.Accounts))
	for _, item := range snap.Accounts {
		if item.Account == "" || item.Generation == 0 || len(item.Verifier) == 0 ||
			item.Failures < 0 || item.Frozen && item.Failures == 0 {
			return ErrBadSnapshot
		}
		if _, exists := accounts[item.Account]; exists {
			return ErrBadSnapshot
		}
		accounts[item.Account] = &fastAccount{
			generation: item.Generation,
			verifier:   append([]byte(nil), item.Verifier...),
			failures:   item.Failures,
			frozen:     item.Frozen,
		}
	}

	cache := make(map[fastCacheKey]fastCacheRecord, len(snap.Cache))
	cacheByAccount := make(map[string]map[fastCacheKey]struct{})
	lastCacheKey := make(map[string]fastCacheKey)
	for _, item := range snap.Cache {
		acct, ok := accounts[item.Account]
		if !ok || item.CredentialGeneration == 0 || item.AddressPrefix == "" ||
			len(item.ChallengeDigest) != sha256.Size {
			return ErrBadSnapshot
		}
		var digest [sha256.Size]byte
		copy(digest[:], item.ChallengeDigest)
		key := fastCacheKey{
			account:    item.Account,
			generation: item.CredentialGeneration,
			prefix:     item.AddressPrefix,
			digest:     digest,
		}
		if _, exists := cache[key]; exists {
			return ErrBadSnapshot
		}
		rec := fastCacheRecord{
			entry: FastAuthCacheEntry{
				Account:              item.Account,
				CredentialGeneration: item.CredentialGeneration,
				ChallengeDigest:      append([]byte(nil), item.ChallengeDigest...),
				AddressPrefix:        item.AddressPrefix,
				ExpiresAt:            item.ExpiresAt,
			},
			createdAt: item.CreatedAt,
		}
		cache[key] = rec
		if cacheByAccount[item.Account] == nil {
			cacheByAccount[item.Account] = make(map[fastCacheKey]struct{})
		}
		cacheByAccount[item.Account][key] = struct{}{}
		old, ok := lastCacheKey[item.Account]
		if !ok || !cache[old].createdAt.After(item.CreatedAt) {
			lastCacheKey[item.Account] = key
		}
		_ = acct
	}

	pending := make(map[string]*fastPending, len(snap.Pending))
	pendingByAccount := make(map[string]map[string]struct{})
	activePending := make(map[string]int)
	for _, item := range snap.Pending {
		acct, ok := accounts[item.Challenge.Account]
		if !ok || item.Challenge.ChallengeID == "" || item.Challenge.Account == "" ||
			item.Challenge.AddressPrefix == "" || item.Challenge.CredentialGeneration == 0 ||
			len(item.Challenge.Nonce) == 0 || len(item.Digest) != sha256.Size {
			return ErrBadSnapshot
		}
		if _, exists := pending[item.Challenge.ChallengeID]; exists {
			return ErrBadSnapshot
		}
		var digest [sha256.Size]byte
		copy(digest[:], item.Digest)
		challenge := copyChallenge(item.Challenge)
		active := !item.Consumed &&
			challenge.CredentialGeneration == acct.generation &&
			snap.Now.Before(challenge.ExpiresAt)
		rec := &fastPending{
			challenge: challenge,
			digest:    digest,
			consumed:  item.Consumed,
			active:    active,
		}
		pending[challenge.ChallengeID] = rec
		if pendingByAccount[challenge.Account] == nil {
			pendingByAccount[challenge.Account] = make(map[string]struct{})
		}
		pendingByAccount[challenge.Account][challenge.ChallengeID] = struct{}{}
		if active {
			activePending[challenge.Account]++
		}
	}

	var server serverKeyState
	if snap.Server.HasCurrent {
		if len(snap.Server.CurrentPublic) == 0 || len(snap.Server.CurrentPrivate) == 0 {
			return ErrBadSnapshot
		}
		server.hasCurrent = true
		server.currentPublic = append([]byte(nil), snap.Server.CurrentPublic...)
		server.currentPrivate = append([]byte(nil), snap.Server.CurrentPrivate...)
	}
	if snap.Server.HasPrevious {
		if !server.hasCurrent || len(snap.Server.PreviousPublic) == 0 || len(snap.Server.PreviousPrivate) == 0 {
			return ErrBadSnapshot
		}
		server.hasPrevious = true
		server.previousPublic = append([]byte(nil), snap.Server.PreviousPublic...)
		server.previousPrivate = append([]byte(nil), snap.Server.PreviousPrivate...)
		server.previousExpires = snap.Server.PreviousExpires
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.cfg = snap.Config
	m.now = snap.Now
	m.accounts = accounts
	m.cache = cache
	m.cacheByAccount = cacheByAccount
	m.lastCacheKey = lastCacheKey
	m.pending = pending
	m.pendingByAccount = pendingByAccount
	m.activePending = activePending
	m.server = server
	m.stats = snap.Stats
	m.stats.Accounts = len(accounts)
	return nil
}

const (
	snapshotMagic   = "batch67-fast-auth-cache-v1"
	snapshotVersion = 1
)

type cacheSnapshot struct {
	Magic    string             `json:"magic"`
	Version  int                `json:"version"`
	Config   FastAuthConfig     `json:"config"`
	Now      time.Time          `json:"now"`
	Accounts []snapshotAccount  `json:"accounts"`
	Cache    []snapshotCache    `json:"cache"`
	Pending  []snapshotPending  `json:"pending"`
	Server   snapshotServerKeys `json:"server"`
	Stats    FastAuthStats      `json:"stats"`
}

type snapshotAccount struct {
	Account    string `json:"account"`
	Generation uint64 `json:"generation"`
	Verifier   []byte `json:"verifier"`
	Failures   int    `json:"failures"`
	Frozen     bool   `json:"frozen"`
}

type snapshotCache struct {
	Account              string    `json:"account"`
	CredentialGeneration uint64    `json:"credential_generation"`
	ChallengeDigest      []byte    `json:"challenge_digest"`
	AddressPrefix        string    `json:"address_prefix"`
	ExpiresAt            time.Time `json:"expires_at"`
	CreatedAt            time.Time `json:"created_at"`
}

type snapshotPending struct {
	Challenge FastAuthChallenge `json:"challenge"`
	Digest    []byte            `json:"digest"`
	Consumed  bool              `json:"consumed"`
	Active    bool              `json:"active"`
}

type snapshotServerKeys struct {
	HasCurrent      bool      `json:"has_current"`
	CurrentPublic   []byte    `json:"current_public"`
	CurrentPrivate  []byte    `json:"current_private"`
	HasPrevious     bool      `json:"has_previous"`
	PreviousPublic  []byte    `json:"previous_public"`
	PreviousPrivate []byte    `json:"previous_private"`
	PreviousExpires time.Time `json:"previous_expires"`
}
