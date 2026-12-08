package task

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported while rotating master keys and decrypting protected data.
var (
	ErrInvalidRequest       = errors.New("invalid request")
	ErrTickRegression       = errors.New("clock tick regression")
	ErrKeyExists            = errors.New("master key already exists")
	ErrKeyNotFound          = errors.New("master key not found")
	ErrKeyRemoved           = errors.New("master key already removed")
	ErrKeyPreferred         = errors.New("master key is preferred")
	ErrKeyReferenced        = errors.New("master key still referenced")
	ErrKeyBudget            = errors.New("master key budget exceeded")
	ErrNoPreferredKey       = errors.New("no preferred master key")
	ErrScopeMismatch        = errors.New("key scope mismatch")
	ErrAlgorithmUnsupported = errors.New("cipher algorithm unsupported")
	ErrIntegrity            = errors.New("ciphertext integrity check failed")
	ErrBatchBudget          = errors.New("migration batch budget exceeded")
	ErrBadSnapshot          = errors.New("malformed key snapshot")
)

// KeyScope is the protection scope of a master key.
type KeyScope string

// Supported key scopes.
const (
	ScopeUser    KeyScope = "user"
	ScopeMachine KeyScope = "machine"
)

// CipherAlgorithm is the only algorithm this model produces and accepts.
const CipherAlgorithm = "gsb-envelope-v1"

const (
	keySecretSize      = 32
	contentSecretSize  = 32
	snapshotVersion    = 1
	snapshotEnvelopeV1 = "gsb-key-snapshot-v1"
	maxInt64           = int64(^uint64(0) >> 1)
)

func addTicks(base, delta int64) int64 {
	if delta <= 0 {
		return base
	}
	if base > maxInt64-delta {
		return maxInt64
	}
	return base + delta
}

// MasterKey is one master key entry.
type MasterKey struct {
	ID          string
	Scope       KeyScope
	Owner       string
	MachineID   string
	Generation  int
	Preferred   bool
	Historical  bool
	Removed     bool
	RemovedTick int64
	RetainUntil int64
	References  int
}

// CipherHeader is the header written next to a ciphertext.
type CipherHeader struct {
	KeyID     string
	Scope     KeyScope
	Algorithm string
	Checksum  string
}

// CipherEntry pairs a header with its ciphertext for migration.
type CipherEntry struct {
	Header     CipherHeader
	Ciphertext string
}

// DecryptContext is the login and machine context of one decrypt call.
type DecryptContext struct {
	User      string
	MachineID string
}

// KeyConfig carries the bounds used by the gate.
type KeyConfig struct {
	MaxKeysPerScope int
	RetainTicks     int64
	MaxBatch        int
	MachineID       string
}

// KeyStats reports master key counters.
type KeyStats struct {
	Keys             int
	Preferred        int
	Historical       int
	Removed          int
	Encryptions      int
	Decryptions      int
	HistoricalHits   int
	ScopeRejects     int
	IntegrityRejects int
	DelayedRemovals  int
	BudgetRejects    int
	Migrations       int
	MigratedHeaders  int
	Retired          int
}

type storedKey struct {
	MasterKey
	secret []byte
}

type keySnapshot struct {
	Key    MasterKey `json:"key"`
	Secret string    `json:"secret"`
}

type gateSnapshot struct {
	Version int           `json:"version"`
	Config  KeyConfig     `json:"config"`
	Tick    int64         `json:"tick"`
	Keys    []keySnapshot `json:"keys"`
	Stats   KeyStats      `json:"stats"`
}

type snapshotEnvelope struct {
	Format  string `json:"format"`
	Payload string `json:"payload"`
	SHA256  string `json:"sha256"`
}

// DpapiMasterKeyGate owns master keys per scope and answers encrypt, decrypt,
// migration and removal calls.
type DpapiMasterKeyGate struct {
	cfg KeyConfig
	mu  sync.Mutex

	tick  int64
	keys  map[string]*storedKey
	order []*storedKey
	stats KeyStats
}

// NewDpapiMasterKeyGate builds an empty gate with the given bounds.
func NewDpapiMasterKeyGate(cfg KeyConfig) *DpapiMasterKeyGate {
	return &DpapiMasterKeyGate{
		cfg:  cfg,
		keys: make(map[string]*storedKey),
	}
}

// Config returns the bounds the gate was built with.
func (g *DpapiMasterKeyGate) Config() KeyConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// AdvanceTo moves the logical clock forward.
func (g *DpapiMasterKeyGate) AdvanceTo(tick int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if tick < g.tick {
		return ErrTickRegression
	}
	g.tick = tick
	return nil
}

func (g *DpapiMasterKeyGate) validScopeOwner(scope KeyScope, owner string) error {
	switch scope {
	case ScopeUser:
		if owner == "" {
			return ErrInvalidRequest
		}
	case ScopeMachine:
		if owner != "" || g.cfg.MachineID == "" {
			return ErrInvalidRequest
		}
	default:
		return ErrInvalidRequest
	}
	return nil
}

func (g *DpapiMasterKeyGate) sameGroup(key *storedKey, scope KeyScope, owner string) bool {
	if key.Scope != scope {
		return false
	}
	if scope == ScopeUser {
		return key.Owner == owner
	}
	return key.MachineID == g.cfg.MachineID
}

func (g *DpapiMasterKeyGate) preferredRecord(scope KeyScope, owner string) (*storedKey, bool) {
	for _, key := range g.order {
		if !key.Removed && key.Preferred && g.sameGroup(key, scope, owner) {
			return key, true
		}
	}
	return nil, false
}

func (g *DpapiMasterKeyGate) nextGeneration(scope KeyScope, owner string) int {
	generation := 0
	for _, key := range g.order {
		if g.sameGroup(key, scope, owner) && key.Generation > generation {
			generation = key.Generation
		}
	}
	return generation + 1
}

func (g *DpapiMasterKeyGate) liveKeyCount(scope KeyScope, owner string) int {
	count := 0
	for _, key := range g.order {
		if !key.Removed && g.sameGroup(key, scope, owner) {
			count++
		}
	}
	return count
}

func (g *DpapiMasterKeyGate) budgetAvailable(scope KeyScope, owner string) bool {
	return g.cfg.MaxKeysPerScope > 0 && g.liveKeyCount(scope, owner) < g.cfg.MaxKeysPerScope
}

func newSecret(size int) ([]byte, error) {
	secret := make([]byte, size)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	return secret, nil
}

func cloneKey(key *storedKey) MasterKey {
	return key.MasterKey
}

// GenerateKey creates the first preferred key for a scope and owner.
func (g *DpapiMasterKeyGate) GenerateKey(id string, scope KeyScope, owner string) (MasterKey, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if id == "" {
		return MasterKey{}, ErrInvalidRequest
	}
	if err := g.validScopeOwner(scope, owner); err != nil {
		return MasterKey{}, err
	}
	if _, exists := g.keys[id]; exists {
		return MasterKey{}, ErrKeyExists
	}
	if _, exists := g.preferredRecord(scope, owner); exists {
		return MasterKey{}, ErrKeyExists
	}
	if !g.budgetAvailable(scope, owner) {
		g.stats.BudgetRejects++
		return MasterKey{}, ErrKeyBudget
	}
	secret, err := newSecret(keySecretSize)
	if err != nil {
		return MasterKey{}, err
	}

	key := &storedKey{
		MasterKey: MasterKey{
			ID:         id,
			Scope:      scope,
			Owner:      owner,
			Generation: g.nextGeneration(scope, owner),
			Preferred:  true,
		},
		secret: secret,
	}
	if scope == ScopeMachine {
		key.MachineID = g.cfg.MachineID
		key.Owner = ""
	}
	g.keys[id] = key
	g.order = append(g.order, key)
	g.stats.Keys++
	g.stats.Preferred++
	return cloneKey(key), nil
}

// Rotate creates a new preferred key and moves the old one to history.
func (g *DpapiMasterKeyGate) Rotate(id string, scope KeyScope, owner string) (MasterKey, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if id == "" {
		return MasterKey{}, ErrInvalidRequest
	}
	if err := g.validScopeOwner(scope, owner); err != nil {
		return MasterKey{}, err
	}
	if _, exists := g.keys[id]; exists {
		return MasterKey{}, ErrKeyExists
	}
	if !g.budgetAvailable(scope, owner) {
		g.stats.BudgetRejects++
		return MasterKey{}, ErrKeyBudget
	}
	secret, err := newSecret(keySecretSize)
	if err != nil {
		return MasterKey{}, err
	}

	old, hasOld := g.preferredRecord(scope, owner)
	if hasOld {
		old.Preferred = false
		old.Historical = true
		old.RetainUntil = addTicks(g.tick, g.cfg.RetainTicks)
		g.stats.Preferred--
		g.stats.Historical++
	}

	key := &storedKey{
		MasterKey: MasterKey{
			ID:         id,
			Scope:      scope,
			Owner:      owner,
			Generation: g.nextGeneration(scope, owner),
			Preferred:  true,
		},
		secret: secret,
	}
	if scope == ScopeMachine {
		key.MachineID = g.cfg.MachineID
		key.Owner = ""
	}
	g.keys[id] = key
	g.order = append(g.order, key)
	g.stats.Keys++
	g.stats.Preferred++
	return cloneKey(key), nil
}

// PreferredKey returns the preferred key for a scope and owner.
func (g *DpapiMasterKeyGate) PreferredKey(scope KeyScope, owner string) (MasterKey, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key, ok := g.preferredRecord(scope, owner)
	if !ok {
		return MasterKey{}, false
	}
	return cloneKey(key), true
}

// Key returns one master key by identifier.
func (g *DpapiMasterKeyGate) Key(id string) (MasterKey, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key, ok := g.keys[id]
	if !ok {
		return MasterKey{}, false
	}
	return cloneKey(key), true
}

// Keys returns the keys of a scope and owner in generation order.
func (g *DpapiMasterKeyGate) Keys(scope KeyScope, owner string) []MasterKey {
	g.mu.Lock()
	defer g.mu.Unlock()
	if scope != ScopeUser && scope != ScopeMachine {
		return nil
	}
	keys := make([]MasterKey, 0, len(g.order))
	for _, key := range g.order {
		if !key.Removed && g.sameGroup(key, scope, owner) {
			keys = append(keys, cloneKey(key))
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Generation == keys[j].Generation {
			return keys[i].ID < keys[j].ID
		}
		return keys[i].Generation < keys[j].Generation
	})
	return keys
}

func checksumAAD(header CipherHeader, ciphertext string) []byte {
	ciphertextDigest := sha256.Sum256([]byte(ciphertext))
	var buf bytes.Buffer
	buf.WriteString(snapshotEnvelopeV1)
	buf.WriteByte(0)
	buf.WriteString(header.KeyID)
	buf.WriteByte(0)
	buf.WriteString(string(header.Scope))
	buf.WriteByte(0)
	buf.WriteString(header.Algorithm)
	buf.WriteByte(0)
	buf.Write(ciphertextDigest[:])
	return buf.Bytes()
}

func payloadAAD(scope KeyScope, owner, machineID string) []byte {
	var buf bytes.Buffer
	buf.WriteString(CipherAlgorithm)
	buf.WriteByte(0)
	buf.WriteString(string(scope))
	buf.WriteByte(0)
	buf.WriteString(owner)
	buf.WriteByte(0)
	buf.WriteString(machineID)
	return buf.Bytes()
}

func seal(key, plain []byte, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce, err := newSecret(gcm.NonceSize())
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(nonce)+len(plain)+gcm.Overhead())
	out = append(out, nonce...)
	out = gcm.Seal(out, nonce, plain, aad)
	return out, nil
}

func open(key, sealed, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize()+gcm.Overhead() {
		return nil, ErrIntegrity
	}
	nonce := sealed[:gcm.NonceSize()]
	return gcm.Open(nil, nonce, sealed[gcm.NonceSize():], aad)
}

func wrapContentKey(key *storedKey, contentKey []byte, header CipherHeader, ciphertext string) (string, error) {
	sealed, err := seal(key.secret, contentKey, checksumAAD(header, ciphertext))
	if err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(sealed), nil
}

func unwrapContentKey(key *storedKey, header CipherHeader, ciphertext string) ([]byte, error) {
	wrapped, err := base64.RawStdEncoding.DecodeString(header.Checksum)
	if err != nil {
		return nil, ErrIntegrity
	}
	contentKey, err := open(key.secret, wrapped, checksumAAD(header, ciphertext))
	if err != nil || len(contentKey) != contentSecretSize {
		return nil, ErrIntegrity
	}
	return contentKey, nil
}

func (g *DpapiMasterKeyGate) encryptCiphertext(key *storedKey, plain string) (CipherHeader, string, error) {
	contentKey, err := newSecret(contentSecretSize)
	if err != nil {
		return CipherHeader{}, "", err
	}
	aad := payloadAAD(key.Scope, key.Owner, key.MachineID)
	sealed, err := seal(contentKey, []byte(plain), aad)
	if err != nil {
		return CipherHeader{}, "", err
	}
	ciphertext := base64.RawStdEncoding.EncodeToString(sealed)
	header := CipherHeader{
		KeyID:     key.ID,
		Scope:     key.Scope,
		Algorithm: CipherAlgorithm,
	}
	header.Checksum, err = wrapContentKey(key, contentKey, header, ciphertext)
	if err != nil {
		return CipherHeader{}, "", err
	}
	return header, ciphertext, nil
}

// Encrypt protects data with the preferred key and returns its header.
func (g *DpapiMasterKeyGate) Encrypt(plain string, scope KeyScope, owner string) (CipherHeader, string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.validScopeOwner(scope, owner); err != nil {
		return CipherHeader{}, "", err
	}
	key, ok := g.preferredRecord(scope, owner)
	if !ok {
		return CipherHeader{}, "", ErrNoPreferredKey
	}
	header, ciphertext, err := g.encryptCiphertext(key, plain)
	if err != nil {
		return CipherHeader{}, "", err
	}
	key.References++
	g.stats.Encryptions++
	return header, ciphertext, nil
}

func (g *DpapiMasterKeyGate) decryptScopeMatches(key *storedKey, header CipherHeader, ctx DecryptContext) bool {
	if key.Scope != header.Scope {
		return false
	}
	switch header.Scope {
	case ScopeUser:
		return key.Owner != "" && ctx.User != "" && ctx.User == key.Owner
	case ScopeMachine:
		return key.MachineID != "" && ctx.MachineID != "" && ctx.MachineID == key.MachineID && g.cfg.MachineID == key.MachineID
	default:
		return false
	}
}

// Decrypt opens a ciphertext under the header key and the given context.
func (g *DpapiMasterKeyGate) Decrypt(header CipherHeader, ciphertext string, ctx DecryptContext) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if header.Algorithm != CipherAlgorithm {
		return "", ErrAlgorithmUnsupported
	}
	if header.Scope != ScopeUser && header.Scope != ScopeMachine {
		g.stats.ScopeRejects++
		return "", ErrScopeMismatch
	}
	if header.Scope == ScopeUser && ctx.User == "" {
		g.stats.ScopeRejects++
		return "", ErrScopeMismatch
	}
	if header.Scope == ScopeMachine && ctx.MachineID == "" {
		g.stats.ScopeRejects++
		return "", ErrScopeMismatch
	}
	key, ok := g.keys[header.KeyID]
	if !ok {
		return "", ErrKeyNotFound
	}
	if !g.decryptScopeMatches(key, header, ctx) {
		g.stats.ScopeRejects++
		return "", ErrScopeMismatch
	}
	if key.Removed {
		return "", ErrKeyRemoved
	}
	contentKey, err := unwrapContentKey(key, header, ciphertext)
	if err != nil {
		g.stats.IntegrityRejects++
		return "", ErrIntegrity
	}
	sealed, err := base64.RawStdEncoding.DecodeString(ciphertext)
	if err != nil {
		g.stats.IntegrityRejects++
		return "", ErrIntegrity
	}
	plain, err := open(contentKey, sealed, payloadAAD(key.Scope, key.Owner, key.MachineID))
	if err != nil {
		g.stats.IntegrityRejects++
		return "", ErrIntegrity
	}
	g.stats.Decryptions++
	if key.Historical {
		g.stats.HistoricalHits++
	}
	return string(plain), nil
}

// MigrateBatch rewrites headers onto the preferred key of the scope.
func (g *DpapiMasterKeyGate) MigrateBatch(entries []CipherEntry, scope KeyScope, owner string) ([]CipherEntry, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.validScopeOwner(scope, owner); err != nil {
		return nil, ErrInvalidRequest
	}
	if len(entries) == 0 {
		return nil, nil
	}
	if g.cfg.MaxBatch <= 0 || len(entries) > g.cfg.MaxBatch {
		g.stats.BudgetRejects++
		return nil, ErrBatchBudget
	}
	preferred, ok := g.preferredRecord(scope, owner)
	if !ok {
		return nil, ErrNoPreferredKey
	}

	type migration struct {
		contentKey []byte
		source     *storedKey
		ciphertext string
		changed    bool
	}
	plans := make([]migration, len(entries))
	for i, entry := range entries {
		header := entry.Header
		if header.Algorithm != CipherAlgorithm {
			return nil, ErrAlgorithmUnsupported
		}
		if header.Scope != scope {
			g.stats.ScopeRejects++
			return nil, ErrScopeMismatch
		}
		source, ok := g.keys[header.KeyID]
		if !ok {
			return nil, ErrKeyNotFound
		}
		if source.Scope != scope || (scope == ScopeUser && source.Owner != owner) ||
			(scope == ScopeMachine && source.MachineID != g.cfg.MachineID) {
			g.stats.ScopeRejects++
			return nil, ErrScopeMismatch
		}
		if source.Removed {
			return nil, ErrKeyRemoved
		}
		contentKey, err := unwrapContentKey(source, header, entry.Ciphertext)
		if err != nil {
			g.stats.IntegrityRejects++
			return nil, ErrIntegrity
		}
		plans[i] = migration{
			contentKey: contentKey,
			source:     source,
			ciphertext: entry.Ciphertext,
			changed:    source.ID != preferred.ID,
		}
	}

	type referenceMove struct {
		source     *storedKey
		ciphertext string
	}
	required := make(map[*storedKey]int)
	seen := make(map[referenceMove]bool)
	for _, plan := range plans {
		if !plan.changed {
			continue
		}
		move := referenceMove{source: plan.source, ciphertext: plan.ciphertext}
		if seen[move] {
			continue
		}
		seen[move] = true
		required[plan.source]++
	}
	for source, count := range required {
		if count > source.References {
			return nil, ErrKeyReferenced
		}
	}

	migrated := make([]CipherEntry, len(entries))
	migratedHeaders := 0
	for i, entry := range entries {
		plan := plans[i]
		if !plan.changed {
			migrated[i] = entry
			continue
		}
		header := entry.Header
		header.KeyID = preferred.ID
		header.Scope = scope
		header.Algorithm = CipherAlgorithm
		checksum, err := wrapContentKey(preferred, plan.contentKey, header, entry.Ciphertext)
		if err != nil {
			return nil, err
		}
		header.Checksum = checksum
		migrated[i] = CipherEntry{Header: header, Ciphertext: entry.Ciphertext}
		migratedHeaders++
	}
	for source, count := range required {
		source.References -= count
		preferred.References += count
	}
	g.stats.Migrations++
	g.stats.MigratedHeaders += migratedHeaders
	return migrated, nil
}

// RemoveExpired removes expired historical keys without live references.
func (g *DpapiMasterKeyGate) RemoveExpired() (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	removed := 0
	for _, key := range g.order {
		if key.Removed || key.Preferred || !key.Historical || key.RetainUntil > g.tick {
			continue
		}
		if key.References > 0 {
			key.RetainUntil = addTicks(g.tick, g.cfg.RetainTicks)
			g.stats.DelayedRemovals++
			continue
		}
		key.Historical = false
		key.Removed = true
		key.RemovedTick = g.tick
		g.stats.Historical--
		g.stats.Removed++
		g.stats.Keys--
		removed++
	}
	return removed, nil
}

// RetireKey removes one unreferenced historical key immediately.
func (g *DpapiMasterKeyGate) RetireKey(id string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	key, ok := g.keys[id]
	if !ok {
		return ErrKeyNotFound
	}
	if key.Removed {
		return ErrKeyRemoved
	}
	if key.Preferred {
		return ErrKeyPreferred
	}
	if key.References > 0 {
		return ErrKeyReferenced
	}
	if key.Historical {
		g.stats.Historical--
	}
	key.Historical = false
	key.Removed = true
	key.RemovedTick = g.tick
	g.stats.Keys--
	g.stats.Removed++
	g.stats.Retired++
	return nil
}

// Stats reports master key counters.
func (g *DpapiMasterKeyGate) Stats() KeyStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

func (g *DpapiMasterKeyGate) snapshotData() gateSnapshot {
	keys := make([]keySnapshot, 0, len(g.order))
	for _, key := range g.order {
		keys = append(keys, keySnapshot{
			Key:    cloneKey(key),
			Secret: base64.RawStdEncoding.EncodeToString(key.secret),
		})
	}
	return gateSnapshot{
		Version: snapshotVersion,
		Config:  g.cfg,
		Tick:    g.tick,
		Keys:    keys,
		Stats:   g.stats,
	}
}

// Snapshot exports keys, flags, deadlines, references and clock state.
func (g *DpapiMasterKeyGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	payload, err := json.Marshal(g.snapshotData())
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Format:  snapshotEnvelopeV1,
		Payload: base64.RawStdEncoding.EncodeToString(payload),
		SHA256:  hex.EncodeToString(digest[:]),
	}
	return json.Marshal(envelope)
}

func nonNegativeStats(stats KeyStats) bool {
	return stats.Keys >= 0 && stats.Preferred >= 0 && stats.Historical >= 0 &&
		stats.Removed >= 0 && stats.Encryptions >= 0 && stats.Decryptions >= 0 &&
		stats.HistoricalHits >= 0 && stats.ScopeRejects >= 0 && stats.IntegrityRejects >= 0 &&
		stats.DelayedRemovals >= 0 && stats.BudgetRejects >= 0 && stats.Migrations >= 0 &&
		stats.MigratedHeaders >= 0 && stats.Retired >= 0
}

func (g *DpapiMasterKeyGate) validateSnapshot(snapshot gateSnapshot) (map[string]*storedKey, []*storedKey, error) {
	if snapshot.Version != snapshotVersion || snapshot.Tick < 0 || !nonNegativeStats(snapshot.Stats) {
		return nil, nil, ErrBadSnapshot
	}
	keys := make(map[string]*storedKey, len(snapshot.Keys))
	order := make([]*storedKey, 0, len(snapshot.Keys))
	preferred := 0
	historical := 0
	removed := 0
	generations := make(map[string]map[int]bool)
	for _, item := range snapshot.Keys {
		key := item.Key
		if key.ID == "" || key.Generation < 1 || key.References < 0 || key.RemovedTick < 0 {
			return nil, nil, ErrBadSnapshot
		}
		if _, exists := keys[key.ID]; exists {
			return nil, nil, ErrBadSnapshot
		}
		switch key.Scope {
		case ScopeUser:
			if key.Owner == "" || key.MachineID != "" {
				return nil, nil, ErrBadSnapshot
			}
		case ScopeMachine:
			if key.Owner != "" || key.MachineID == "" || key.MachineID != snapshot.Config.MachineID {
				return nil, nil, ErrBadSnapshot
			}
		default:
			return nil, nil, ErrBadSnapshot
		}
		if (key.Preferred && key.Historical) || (key.Removed && (key.Preferred || key.Historical)) ||
			(!key.Removed && !key.Preferred && !key.Historical) {
			return nil, nil, ErrBadSnapshot
		}
		secret, err := base64.RawStdEncoding.DecodeString(item.Secret)
		if err != nil || len(secret) != keySecretSize {
			return nil, nil, ErrBadSnapshot
		}
		group := string(key.Scope) + "\x00" + key.Owner + "\x00" + key.MachineID
		if generations[group] == nil {
			generations[group] = make(map[int]bool)
		}
		if generations[group][key.Generation] {
			return nil, nil, ErrBadSnapshot
		}
		generations[group][key.Generation] = true
		if key.Preferred {
			preferred++
		}
		if key.Historical {
			historical++
		}
		if key.Removed {
			removed++
		}
		record := &storedKey{MasterKey: key, secret: secret}
		keys[key.ID] = record
		order = append(order, record)
	}
	if snapshot.Stats.Keys != len(order)-removed || snapshot.Stats.Preferred != preferred ||
		snapshot.Stats.Historical != historical || snapshot.Stats.Removed != removed ||
		snapshot.Stats.Retired > snapshot.Stats.Removed {
		return nil, nil, ErrBadSnapshot
	}
	return keys, order, nil
}

// Restore replaces the whole gate state from a snapshot.
func (g *DpapiMasterKeyGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil ||
		envelope.Format != snapshotEnvelopeV1 || envelope.Payload == "" || envelope.SHA256 == "" {
		return ErrBadSnapshot
	}
	payload, err := base64.RawStdEncoding.DecodeString(envelope.Payload)
	if err != nil {
		return ErrBadSnapshot
	}
	digest := sha256.Sum256(payload)
	if hex.EncodeToString(digest[:]) != envelope.SHA256 {
		return ErrBadSnapshot
	}
	var snapshot gateSnapshot
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	keys, order, err := g.validateSnapshot(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}
	g.cfg = snapshot.Config
	g.tick = snapshot.Tick
	g.keys = keys
	g.order = order
	g.stats = snapshot.Stats
	return nil
}
