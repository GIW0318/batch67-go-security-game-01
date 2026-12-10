package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the WebAuthn credential cache.
var (
	ErrInvalidArgument      = errors.New("invalid argument")
	ErrCredentialExists     = errors.New("credential already registered")
	ErrCredentialUnknown    = errors.New("credential not found")
	ErrCredentialRevoked    = errors.New("credential is revoked")
	ErrCredentialCapacity   = errors.New("credential capacity reached")
	ErrUserCredentialBudget = errors.New("user credential budget exhausted")
	ErrChallengeExists      = errors.New("challenge already issued")
	ErrChallengeUnknown     = errors.New("challenge not found")
	ErrChallengeExpired     = errors.New("challenge is expired")
	ErrChallengeConsumed    = errors.New("challenge already consumed")
	ErrChallengeRevoked     = errors.New("challenge is revoked")
	ErrChallengeCapacity    = errors.New("challenge capacity reached")
	ErrChallengeMismatch    = errors.New("challenge does not belong to the user")
	ErrBadSnapshot          = errors.New("malformed snapshot")
)

// Credential states kept by the cache.
const (
	// CredentialActive marks a credential that can authenticate.
	CredentialActive = "active"
	// CredentialRevoked marks a credential that has been withdrawn for good.
	CredentialRevoked = "revoked"
)

// Challenge states kept by the cache.
const (
	ChallengePending  = "pending"
	ChallengeConsumed = "consumed"
	ChallengeExpired  = "expired"
	ChallengeRevoked  = "revoked"
)

// Reasons recorded on authentication verdicts.
const (
	ReasonAccepted = "accepted"
	ReasonRevoked  = "revoked"
	ReasonReplay   = "sign-count-replay"
)

// Config bounds one credential cache.
type Config struct {
	// MaxCredentials caps the number of tracked credentials, revoked records
	// included until they are reclaimed.
	MaxCredentials int
	// MaxChallenges caps the number of tracked challenges, terminal records
	// included until they are reclaimed.
	MaxChallenges int
	// MaxCredentialsPerUser caps the number of active credentials one user may
	// hold.
	MaxCredentialsPerUser int
	// ChallengeLifetime is how many generations a challenge stays usable after
	// it was issued. A challenge is expired when the current generation is at
	// least the issued generation plus this value.
	ChallengeLifetime uint64
	// RetentionGenerations is how many generations a revoked credential or a
	// terminal challenge stays authoritative before it may be reclaimed.
	RetentionGenerations uint64
}

// CredentialSpec is the caller supplied identity of one credential.
type CredentialSpec struct {
	CredentialID string
	UserID       string
	Algorithm    string
	ChallengeID  string
}

// CredentialRecord is the externally visible state of one credential. It
// carries identifiers, the lifecycle state, the sign counter and counters
// only; no key material is exposed.
type CredentialRecord struct {
	CredentialID    string
	UserID          string
	Algorithm       string
	State           string
	SignCount       uint32
	Revision        uint64
	Generation      uint64
	Authentications int
}

// ChallengeRecord is the externally visible state of one challenge. It never
// carries the challenge material itself.
type ChallengeRecord struct {
	ChallengeID string
	UserID      string
	State       string
	Generation  uint64
}

// Registration is the outcome of one successful registration.
type Registration struct {
	Credential CredentialRecord
	Challenge  ChallengeRecord
}

// AuthVerdict is the disposition of one authentication attempt.
type AuthVerdict struct {
	CredentialID string
	UserID       string
	Accepted     bool
	Reason       string
	SignCount    uint32
	Revision     uint64
	Generation   uint64
}

// ExpireReport reports the outcome of one expiry pass.
type ExpireReport struct {
	ExpiredChallenges   int
	RemainingChallenges int
	Generation          uint64
}

// CompactReport reports the outcome of one compaction pass.
type CompactReport struct {
	ReclaimedCredentials int
	ReclaimedChallenges  int
	RemainingCredentials int
	RemainingChallenges  int
	Generation           uint64
}

// Stats counts the activity of one credential cache.
type Stats struct {
	Credentials           int
	ActiveCredentials     int
	RevokedCredentials    int
	Challenges            int
	PendingChallenges     int
	Registrations         int
	RegistrationsRejected int
	Authentications       int
	AuthRejected          int
	Revocations           int
	ChallengesIssued      int
	ChallengesConsumed    int
	ChallengesExpired     int
	Compactions           int
	ReclaimedCredentials  int
	ReclaimedChallenges   int
	Generation            uint64
	Revision              uint64
}

// CredentialCache keeps the credential table and the challenge table coupled
// through one generation, one cache revision and one retention watermark; a
// registration consumes its challenge and installs the credential in the same
// critical section.
type CredentialCache struct {
	cfg             Config
	mu              sync.Mutex
	generation      uint64
	revision        uint64
	seq             uint64
	credentials     map[string]*credentialEntry
	challenges      map[string]*challengeEntry
	userActive      map[string]int
	credentialIndex map[string][]string
	challengeIndex  map[string][]string
	stats           Stats
	lastCompaction  CompactReport
}

// credentialEntry is the private record of one credential.
type credentialEntry struct {
	CredentialID      string
	UserID            string
	Algorithm         string
	State             string
	SignCount         uint32
	Revision          uint64
	Generation        uint64
	RevokedGeneration uint64
	Authentications   int
}

// challengeEntry is the private record of one challenge. Nonce is the
// challenge material and never leaves the implementation except through an
// opaque snapshot.
type challengeEntry struct {
	ChallengeID        string
	UserID             string
	Nonce              string
	State              string
	Generation         uint64
	TerminalGeneration uint64
}

const (
	snapshotFormat  = "gsb/batch67-go-security-webauthn-credential-cache"
	snapshotVersion = 1
)

// credentialCacheSnapshot is the serialized form written by Snapshot.
type credentialCacheSnapshot struct {
	Format         string
	Version        int
	Config         Config
	Generation     uint64
	Revision       uint64
	Seq            uint64
	Credentials    []credentialEntry
	Challenges     []challengeEntry
	Stats          Stats
	LastCompaction CompactReport
}

// NewCredentialCache builds an empty credential cache with the given bounds.
func NewCredentialCache(cfg Config) *CredentialCache {
	return &CredentialCache{
		cfg:             cfg,
		generation:      1,
		credentials:     make(map[string]*credentialEntry),
		challenges:      make(map[string]*challengeEntry),
		userActive:      make(map[string]int),
		credentialIndex: make(map[string][]string),
		challengeIndex:  make(map[string][]string),
	}
}

// Config returns the bounds the cache was built with.
func (c *CredentialCache) Config() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds of the cache. A degenerate configuration is
// rejected without changing the cache or its existing records. A new bound
// below the current usage never evicts a record.
func (c *CredentialCache) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	return nil
}

// BeginChallenge issues one pending challenge for a user at the current
// generation. Empty identifiers, an identifier that is already tracked and a
// full challenge table are rejected.
func (c *CredentialCache) BeginChallenge(challengeID, userID string) (ChallengeRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if challengeID == "" || userID == "" {
		return ChallengeRecord{}, ErrInvalidArgument
	}
	if _, exists := c.challenges[challengeID]; exists {
		return ChallengeRecord{}, ErrChallengeExists
	}
	if len(c.challenges) >= c.cfg.MaxChallenges {
		return ChallengeRecord{}, ErrChallengeCapacity
	}

	c.seq++
	entry := &challengeEntry{
		ChallengeID: challengeID,
		UserID:      userID,
		Nonce:       challengeNonce(challengeID, userID, c.seq),
		State:       ChallengePending,
		Generation:  c.generation,
	}
	c.challenges[challengeID] = entry
	c.challengeIndex[userID] = append(c.challengeIndex[userID], challengeID)

	c.stats.ChallengesIssued++
	c.stats.Challenges = len(c.challenges)
	c.stats.PendingChallenges++
	c.stats.Generation = c.generation
	return challengeRecord(entry), nil
}

// Register validates the presented challenge and installs the credential in a
// single atomic step. The challenge is consumed only when the credential is
// installed: an empty field, an unknown, expired, consumed or revoked
// challenge, a user mismatch, a duplicate credential identifier, a full
// credential table or an exhausted user budget leaves both tables unchanged.
// Concurrent registrations that present different challenges for the same
// credential identifier succeed at most once.
func (c *CredentialCache) Register(spec CredentialSpec) (Registration, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	registration, err := c.registerLocked(spec)
	if err != nil {
		c.stats.RegistrationsRejected++
		return Registration{}, err
	}
	return registration, nil
}

func (c *CredentialCache) registerLocked(spec CredentialSpec) (Registration, error) {
	if spec.CredentialID == "" || spec.UserID == "" || spec.Algorithm == "" || spec.ChallengeID == "" {
		return Registration{}, ErrInvalidArgument
	}

	challenge, exists := c.challenges[spec.ChallengeID]
	if !exists {
		return Registration{}, ErrChallengeUnknown
	}
	if challenge.UserID != spec.UserID {
		return Registration{}, ErrChallengeMismatch
	}
	if err := usableChallengeError(challenge, c.generation, c.cfg.ChallengeLifetime); err != nil {
		return Registration{}, err
	}
	if _, exists := c.credentials[spec.CredentialID]; exists {
		return Registration{}, ErrCredentialExists
	}
	if c.userActive[spec.UserID] >= c.cfg.MaxCredentialsPerUser {
		return Registration{}, ErrUserCredentialBudget
	}
	if len(c.credentials) >= c.cfg.MaxCredentials {
		return Registration{}, ErrCredentialCapacity
	}

	c.revision++
	revision := c.revision
	credential := &credentialEntry{
		CredentialID: spec.CredentialID,
		UserID:       spec.UserID,
		Algorithm:    spec.Algorithm,
		State:        CredentialActive,
		SignCount:    0,
		Revision:     revision,
		Generation:   c.generation,
	}

	c.credentials[spec.CredentialID] = credential
	c.userActive[spec.UserID]++
	c.credentialIndex[spec.UserID] = append(c.credentialIndex[spec.UserID], spec.CredentialID)

	challenge.State = ChallengeConsumed
	challenge.TerminalGeneration = c.generation
	c.challengeIndex[challenge.UserID] = removeStringID(c.challengeIndex[challenge.UserID], challenge.ChallengeID)

	c.stats.Registrations++
	c.stats.ChallengesConsumed++
	c.stats.Credentials = len(c.credentials)
	c.stats.ActiveCredentials++
	c.stats.PendingChallenges--
	c.stats.Revision = revision
	c.stats.Generation = c.generation

	return Registration{
		Credential: credentialRecord(credential),
		Challenge:  challengeRecord(challenge),
	}, nil
}

// Authenticate verifies one credential and advances its sign counter. An empty
// identifier or an unknown credential is an error. A revoked credential is
// rejected with ReasonRevoked; a sign counter that is not strictly greater
// than the stored one is rejected with ReasonReplay. A successful
// authentication advances the stored counter and the authentication count and
// leaves the credential revision untouched.
func (c *CredentialCache) Authenticate(credentialID string, signCount uint32) (AuthVerdict, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if credentialID == "" {
		c.stats.AuthRejected++
		return AuthVerdict{}, ErrInvalidArgument
	}
	credential, exists := c.credentials[credentialID]
	if !exists {
		c.stats.AuthRejected++
		return AuthVerdict{}, ErrCredentialUnknown
	}

	verdict := AuthVerdict{
		CredentialID: credential.CredentialID,
		UserID:       credential.UserID,
		SignCount:    credential.SignCount,
		Revision:     credential.Revision,
		Generation:   credential.Generation,
	}

	if credential.State == CredentialRevoked {
		c.stats.AuthRejected++
		verdict.Accepted = false
		verdict.Reason = ReasonRevoked
		return verdict, nil
	}
	if signCount <= credential.SignCount {
		c.stats.AuthRejected++
		verdict.Accepted = false
		verdict.Reason = ReasonReplay
		return verdict, nil
	}

	credential.SignCount = signCount
	credential.Authentications++
	c.stats.Authentications++

	verdict.Accepted = true
	verdict.Reason = ReasonAccepted
	verdict.SignCount = signCount
	return verdict, nil
}

// RevokeCredential withdraws one active credential for good. The record stays
// as a tombstone until the retention window is exhausted. Unknown and already
// revoked credentials are rejected.
func (c *CredentialCache) RevokeCredential(credentialID string) (CredentialRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if credentialID == "" {
		return CredentialRecord{}, ErrInvalidArgument
	}
	credential, exists := c.credentials[credentialID]
	if !exists {
		return CredentialRecord{}, ErrCredentialUnknown
	}
	if credential.State == CredentialRevoked {
		return CredentialRecord{}, ErrCredentialRevoked
	}

	c.revision++
	credential.State = CredentialRevoked
	credential.RevokedGeneration = c.generation
	credential.Revision = c.revision

	c.userActive[credential.UserID]--
	c.stats.Revocations++
	c.stats.ActiveCredentials--
	c.stats.RevokedCredentials++
	c.stats.Revision = c.revision
	c.stats.Generation = c.generation
	return credentialRecord(credential), nil
}

// RevokeUser withdraws every active credential of one user and revokes the
// user's pending challenges, returning how many credentials were withdrawn.
func (c *CredentialCache) RevokeUser(userID string) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if userID == "" {
		return 0, ErrInvalidArgument
	}

	withdrawn := 0
	for _, credentialID := range c.credentialIndex[userID] {
		credential := c.credentials[credentialID]
		if credential == nil || credential.UserID != userID || credential.State != CredentialActive {
			continue
		}

		c.revision++
		credential.State = CredentialRevoked
		credential.RevokedGeneration = c.generation
		credential.Revision = c.revision

		c.userActive[userID]--
		c.stats.Revocations++
		c.stats.ActiveCredentials--
		c.stats.RevokedCredentials++
		withdrawn++
	}

	for _, challengeID := range c.challengeIndex[userID] {
		challenge := c.challenges[challengeID]
		if challenge == nil || challenge.UserID != userID || challenge.State != ChallengePending {
			continue
		}
		challenge.State = ChallengeRevoked
		challenge.TerminalGeneration = c.generation
		c.stats.PendingChallenges--
	}
	delete(c.challengeIndex, userID)

	if withdrawn > 0 {
		c.stats.Revision = c.revision
	}
	c.stats.Generation = c.generation
	return withdrawn, nil
}

// Credential reports one tracked credential without exposing private material.
func (c *CredentialCache) Credential(credentialID string) (CredentialRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	credential, exists := c.credentials[credentialID]
	if !exists {
		return CredentialRecord{}, false
	}
	return credentialRecord(credential), true
}

// Credentials reports every tracked credential ordered by identifier.
func (c *CredentialCache) Credentials() []CredentialRecord {
	c.mu.Lock()
	defer c.mu.Unlock()

	records := make([]CredentialRecord, 0, len(c.credentials))
	for _, credential := range c.credentials {
		records = append(records, credentialRecord(credential))
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].CredentialID < records[j].CredentialID
	})
	return records
}

// CredentialCount reports how many credential records are tracked, revoked
// tombstones included.
func (c *CredentialCache) CredentialCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.credentials)
}

// ActiveCredentialCount reports how many tracked credentials are active.
func (c *CredentialCache) ActiveCredentialCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.ActiveCredentials
}

// UserCredentialCount reports how many active credentials one user holds.
func (c *CredentialCache) UserCredentialCount(userID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.userActive[userID]
}

// Challenge reports one tracked challenge without exposing its material.
func (c *CredentialCache) Challenge(challengeID string) (ChallengeRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	challenge, exists := c.challenges[challengeID]
	if !exists {
		return ChallengeRecord{}, false
	}
	return challengeRecord(challenge), true
}

// ChallengesFor reports the pending challenges of one user ordered by
// challenge identifier.
func (c *CredentialCache) ChallengesFor(userID string) []ChallengeRecord {
	c.mu.Lock()
	defer c.mu.Unlock()

	records := make([]ChallengeRecord, 0, len(c.challengeIndex[userID]))
	for _, challengeID := range c.challengeIndex[userID] {
		challenge := c.challenges[challengeID]
		if challenge != nil && challenge.UserID == userID && challenge.State == ChallengePending {
			records = append(records, challengeRecord(challenge))
		}
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].ChallengeID < records[j].ChallengeID
	})
	return records
}

// ConsumeChallenge burns one pending challenge without registering a
// credential. Unknown, expired, consumed and revoked challenges are rejected.
func (c *CredentialCache) ConsumeChallenge(challengeID string) (ChallengeRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if challengeID == "" {
		return ChallengeRecord{}, ErrInvalidArgument
	}
	challenge, exists := c.challenges[challengeID]
	if !exists {
		return ChallengeRecord{}, ErrChallengeUnknown
	}
	if err := usableChallengeError(challenge, c.generation, c.cfg.ChallengeLifetime); err != nil {
		return ChallengeRecord{}, err
	}

	challenge.State = ChallengeConsumed
	challenge.TerminalGeneration = c.generation
	c.challengeIndex[challenge.UserID] = removeStringID(c.challengeIndex[challenge.UserID], challenge.ChallengeID)
	c.stats.ChallengesConsumed++
	c.stats.PendingChallenges--
	c.stats.Generation = c.generation
	return challengeRecord(challenge), nil
}

// ExpireChallenges marks every pending challenge that has outlived its
// lifetime as expired and reports how many were newly expired.
func (c *CredentialCache) ExpireChallenges() (ExpireReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	expired := 0
	for _, challenge := range c.challenges {
		if challenge.State != ChallengePending || !challengeExpired(challenge, c.generation, c.cfg.ChallengeLifetime) {
			continue
		}
		challenge.State = ChallengeExpired
		challenge.TerminalGeneration = c.generation
		expired++
		c.stats.ChallengesExpired++
		c.stats.PendingChallenges--
		c.challengeIndex[challenge.UserID] = removeStringID(c.challengeIndex[challenge.UserID], challenge.ChallengeID)
	}

	c.stats.Generation = c.generation
	return ExpireReport{
		ExpiredChallenges:   expired,
		RemainingChallenges: c.stats.PendingChallenges,
		Generation:          c.generation,
	}, nil
}

// RotateGeneration advances the cache generation and returns the new value.
func (c *CredentialCache) RotateGeneration() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.stats.Generation = c.generation
	return c.generation
}

// Generation returns the current cache generation.
func (c *CredentialCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Revision returns the cache wide credential revision that records are stamped
// with.
func (c *CredentialCache) Revision() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revision
}

// Compact reclaims revoked credentials and terminal challenges whose retention
// window is exhausted, then rebuilds the per-user challenge index from the
// pending challenges. Records inside the window must not be touched.
func (c *CredentialCache) Compact() (CompactReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	report := CompactReport{Generation: c.generation}
	for credentialID, credential := range c.credentials {
		if credential.State == CredentialRevoked && retentionReady(credential.RevokedGeneration, c.generation, c.cfg.RetentionGenerations) {
			delete(c.credentials, credentialID)
			report.ReclaimedCredentials++
		}
	}

	for challengeID, challenge := range c.challenges {
		if isTerminalChallenge(challenge.State) && retentionReady(challenge.TerminalGeneration, c.generation, c.cfg.RetentionGenerations) {
			delete(c.challenges, challengeID)
			report.ReclaimedChallenges++
		}
	}

	c.rebuildIndexesLocked()
	c.stats.Compactions++
	c.stats.ReclaimedCredentials += report.ReclaimedCredentials
	c.stats.ReclaimedChallenges += report.ReclaimedChallenges
	c.stats.Generation = c.generation

	report.RemainingCredentials = len(c.credentials)
	report.RemainingChallenges = len(c.challenges)
	c.lastCompaction = report
	return report, nil
}

// LastCompaction reports the outcome of the latest compaction pass.
func (c *CredentialCache) LastCompaction() CompactReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastCompaction
}

// Stats reports the counters of the cache.
func (c *CredentialCache) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Generation = c.generation
	stats.Revision = c.revision
	return stats
}

// Snapshot exports the whole cache as opaque bytes.
func (c *CredentialCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	snapshot := credentialCacheSnapshot{
		Format:         snapshotFormat,
		Version:        snapshotVersion,
		Config:         c.cfg,
		Generation:     c.generation,
		Revision:       c.revision,
		Seq:            c.seq,
		Credentials:    make([]credentialEntry, 0, len(c.credentials)),
		Challenges:     make([]challengeEntry, 0, len(c.challenges)),
		Stats:          c.stats,
		LastCompaction: c.lastCompaction,
	}
	snapshot.Stats.Generation = c.generation
	snapshot.Stats.Revision = c.revision

	for _, credential := range c.credentials {
		snapshot.Credentials = append(snapshot.Credentials, *credential)
	}
	sort.Slice(snapshot.Credentials, func(i, j int) bool {
		return snapshot.Credentials[i].CredentialID < snapshot.Credentials[j].CredentialID
	})

	for _, challenge := range c.challenges {
		snapshot.Challenges = append(snapshot.Challenges, *challenge)
	}
	sort.Slice(snapshot.Challenges, func(i, j int) bool {
		return snapshot.Challenges[i].ChallengeID < snapshot.Challenges[j].ChallengeID
	})

	data, err := marshalCredentialCacheSnapshot(snapshot)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore replaces the whole cache with an opaque snapshot. A malformed,
// truncated or empty snapshot is rejected as a whole; the current credentials,
// challenges, generation, revision and counters stay untouched.
func (c *CredentialCache) Restore(data []byte) error {
	var snapshot credentialCacheSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshot(&snapshot); err != nil {
		return err
	}

	credentials := make(map[string]*credentialEntry, len(snapshot.Credentials))
	for index := range snapshot.Credentials {
		entry := snapshot.Credentials[index]
		credentials[entry.CredentialID] = &entry
	}

	challenges := make(map[string]*challengeEntry, len(snapshot.Challenges))
	for index := range snapshot.Challenges {
		entry := snapshot.Challenges[index]
		challenges[entry.ChallengeID] = &entry
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.cfg = snapshot.Config
	c.generation = snapshot.Generation
	c.revision = snapshot.Revision
	c.seq = snapshot.Seq
	c.credentials = credentials
	c.challenges = challenges
	c.stats = snapshot.Stats
	c.lastCompaction = snapshot.LastCompaction
	c.rebuildIndexesLocked()
	c.stats.Generation = c.generation
	c.stats.Revision = c.revision
	return nil
}

func (c *CredentialCache) rebuildIndexesLocked() {
	userActive := make(map[string]int)
	credentialIndex := make(map[string][]string)
	challengeIndex := make(map[string][]string)

	activeCredentials := 0
	revokedCredentials := 0
	for credentialID, credential := range c.credentials {
		credentialIndex[credential.UserID] = append(credentialIndex[credential.UserID], credentialID)
		switch credential.State {
		case CredentialActive:
			activeCredentials++
			userActive[credential.UserID]++
		case CredentialRevoked:
			revokedCredentials++
		}
	}

	pendingChallenges := 0
	for challengeID, challenge := range c.challenges {
		if challenge.State == ChallengePending {
			pendingChallenges++
			challengeIndex[challenge.UserID] = append(challengeIndex[challenge.UserID], challengeID)
		}
	}

	c.userActive = userActive
	c.credentialIndex = credentialIndex
	c.challengeIndex = challengeIndex
	c.stats.Credentials = len(c.credentials)
	c.stats.ActiveCredentials = activeCredentials
	c.stats.RevokedCredentials = revokedCredentials
	c.stats.Challenges = len(c.challenges)
	c.stats.PendingChallenges = pendingChallenges
}

func validateSnapshot(snapshot *credentialCacheSnapshot) error {
	badSnapshot := func(detail string) error {
		return fmt.Errorf("%w: %s", ErrBadSnapshot, detail)
	}
	if snapshot.Format != snapshotFormat || snapshot.Version != snapshotVersion {
		return badSnapshot("unsupported snapshot format")
	}
	if !validConfig(snapshot.Config) {
		return badSnapshot("invalid configuration")
	}
	if snapshot.Generation == 0 {
		return badSnapshot("invalid generation")
	}
	if snapshot.Stats.Generation != snapshot.Generation || snapshot.Stats.Revision != snapshot.Revision {
		return badSnapshot("generation or revision counters are inconsistent")
	}

	credentialIDs := make(map[string]struct{}, len(snapshot.Credentials))
	activeCredentials := 0
	revokedCredentials := 0
	for index := range snapshot.Credentials {
		credential := &snapshot.Credentials[index]
		if credential.CredentialID == "" || credential.UserID == "" || credential.Algorithm == "" {
			return badSnapshot("empty credential identity")
		}
		if _, duplicate := credentialIDs[credential.CredentialID]; duplicate {
			return badSnapshot("duplicate credential")
		}
		credentialIDs[credential.CredentialID] = struct{}{}
		if credential.Generation == 0 || credential.Revision == 0 {
			return badSnapshot("missing credential version")
		}
		switch credential.State {
		case CredentialActive:
			activeCredentials++
		case CredentialRevoked:
			revokedCredentials++
			if credential.RevokedGeneration == 0 {
				return badSnapshot("missing revocation generation")
			}
		default:
			return badSnapshot("invalid credential state")
		}
	}

	challengeIDs := make(map[string]struct{}, len(snapshot.Challenges))
	pendingChallenges := 0
	for index := range snapshot.Challenges {
		challenge := &snapshot.Challenges[index]
		if challenge.ChallengeID == "" || challenge.UserID == "" || challenge.Nonce == "" {
			return badSnapshot("empty challenge identity or material")
		}
		if _, duplicate := challengeIDs[challenge.ChallengeID]; duplicate {
			return badSnapshot("duplicate challenge")
		}
		challengeIDs[challenge.ChallengeID] = struct{}{}
		if challenge.Generation == 0 {
			return badSnapshot("missing challenge generation")
		}
		switch challenge.State {
		case ChallengePending:
			pendingChallenges++
		case ChallengeConsumed, ChallengeExpired, ChallengeRevoked:
			if challenge.TerminalGeneration == 0 {
				return badSnapshot("missing terminal generation")
			}
		default:
			return badSnapshot("invalid challenge state")
		}
	}

	if snapshot.Stats.Credentials != len(snapshot.Credentials) ||
		snapshot.Stats.ActiveCredentials != activeCredentials ||
		snapshot.Stats.RevokedCredentials != revokedCredentials {
		return badSnapshot("credential counters are inconsistent")
	}
	if snapshot.Stats.Challenges != len(snapshot.Challenges) ||
		snapshot.Stats.PendingChallenges != pendingChallenges {
		return badSnapshot("challenge counters are inconsistent")
	}
	return nil
}

func usableChallengeError(challenge *challengeEntry, generation, lifetime uint64) error {
	switch challenge.State {
	case ChallengePending:
		if challengeExpired(challenge, generation, lifetime) {
			return ErrChallengeExpired
		}
		return nil
	case ChallengeConsumed:
		return ErrChallengeConsumed
	case ChallengeExpired:
		return ErrChallengeExpired
	case ChallengeRevoked:
		return ErrChallengeRevoked
	default:
		return ErrChallengeUnknown
	}
}

func isTerminalChallenge(state string) bool {
	return state == ChallengeConsumed || state == ChallengeExpired || state == ChallengeRevoked
}

func retentionReady(stamp, current, retention uint64) bool {
	return current > stamp && current-stamp > retention
}

func removeStringID(values []string, id string) []string {
	for index, value := range values {
		if value == id {
			return append(values[:index], values[index+1:]...)
		}
	}
	return values
}

// validConfig reports whether the bounds are usable.
func validConfig(cfg Config) bool {
	return cfg.MaxCredentials > 0 &&
		cfg.MaxChallenges > 0 &&
		cfg.MaxCredentialsPerUser > 0 &&
		cfg.ChallengeLifetime > 0 &&
		cfg.RetentionGenerations > 0
}

// credentialRecord renders the externally visible view of one entry.
func credentialRecord(entry *credentialEntry) CredentialRecord {
	return CredentialRecord{
		CredentialID:    entry.CredentialID,
		UserID:          entry.UserID,
		Algorithm:       entry.Algorithm,
		State:           entry.State,
		SignCount:       entry.SignCount,
		Revision:        entry.Revision,
		Generation:      entry.Generation,
		Authentications: entry.Authentications,
	}
}

// challengeRecord renders the externally visible view of one entry.
func challengeRecord(entry *challengeEntry) ChallengeRecord {
	return ChallengeRecord{
		ChallengeID: entry.ChallengeID,
		UserID:      entry.UserID,
		State:       entry.State,
		Generation:  entry.Generation,
	}
}

// challengeExpired reports whether a challenge has outlived its lifetime at
// the given generation.
func challengeExpired(entry *challengeEntry, generation, lifetime uint64) bool {
	return generation >= entry.Generation+lifetime
}

// marshalCredentialCacheSnapshot encodes a snapshot.
func marshalCredentialCacheSnapshot(snap credentialCacheSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// challengeNonce renders the private material of one challenge.
func challengeNonce(challengeID, userID string, seq uint64) string {
	return fmt.Sprintf("%s#%s#%d", challengeID, userID, seq)
}
