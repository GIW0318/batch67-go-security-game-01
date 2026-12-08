package task

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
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
	"time"
)

const (
	verifierAlgorithm = "hmac-sha256"
	snapshotVersion   = "pepper-generation-ring/v1"
	maxInt64          = int64(1<<63 - 1)
)

// Errors reported while rotating peppers and verifying passwords.
var (
	ErrInvalidRequest    = errors.New("invalid request")
	ErrAccountExists     = errors.New("account already registered")
	ErrVerifierMissing   = errors.New("password verifier not found")
	ErrPasswordMismatch  = errors.New("password mismatch")
	ErrPepperUnknown     = errors.New("pepper generation unknown")
	ErrPepperMissing     = errors.New("pepper material missing")
	ErrGenerationRetired = errors.New("pepper generation retired")
	ErrGenerationOrder   = errors.New("pepper generation order violated")
	ErrBudgetExceeded    = errors.New("budget exceeded")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// PepperState is the lifecycle state of one pepper generation.
type PepperState string

const (
	// PepperActive marks the generation used to seal new verifiers.
	PepperActive PepperState = "active"
	// PepperOverlap marks the previous generation that may still verify
	// registrations until its retirement instant.
	PepperOverlap PepperState = "overlap"
	// PepperRetired marks a generation that may no longer verify.
	PepperRetired PepperState = "retired"
	// PepperMissing marks a generation whose material was lost or damaged.
	PepperMissing PepperState = "missing"
)

// RingConfig bounds the overlap window and the rehash queue.
type RingConfig struct {
	OverlapTicks     int64
	MaxPendingRehash int
	MaxVerifiers     int
}

// PepperSpec is the registration form of one pepper generation.
type PepperSpec struct {
	ID     string
	Secret string
}

// PepperGeneration is the public view of one pepper generation.
type PepperGeneration struct {
	ID          string
	State       PepperState
	EffectiveAt int64
	RetireAt    int64
	Generation  uint64
}

// PasswordVerifier is the stored password verifier; the pepper itself is
// never stored here, only its identifier.
type PasswordVerifier struct {
	AccountID  string
	Algorithm  string
	Salt       string
	PepperID   string
	Digest     string
	Generation uint64
}

// LoginResult reports the outcome of one successful login.
type LoginResult struct {
	AccountID string
	PepperID  string
	SessionID string
	Rotated   bool
}

// RingStats reports generation, verifier and session counters.
type RingStats struct {
	Generations   int
	Verifiers     int
	PendingRehash int
	Sessions      int
	Rehashed      int
	Retired       int
	Missing       int
}

type pepperRecord struct {
	PepperGeneration
	Secret string
}

type ringSnapshot struct {
	Version        string               `json:"version"`
	Tick           int64                `json:"tick"`
	NextGeneration uint64               `json:"nextGeneration"`
	ActiveID       string               `json:"activeId"`
	Generations    []snapshotGeneration `json:"generations"`
	Verifiers      []PasswordVerifier   `json:"verifiers"`
	Sessions       int                  `json:"sessions"`
	Rehashed       int                  `json:"rehashed"`
	SessionSeq     uint64               `json:"sessionSeq"`
}

type snapshotGeneration struct {
	ID          string      `json:"id"`
	Secret      string      `json:"secret"`
	State       PepperState `json:"state"`
	EffectiveAt int64       `json:"effectiveAt"`
	RetireAt    int64       `json:"retireAt"`
	Generation  uint64      `json:"generation"`
}

var fallbackTokenCounter uint64

// PepperGenerationRing owns the pepper generations, the password verifiers
// sealed under them and the sessions created by successful logins.
type PepperGenerationRing struct {
	mu             sync.Mutex
	cfg            RingConfig
	tick           int64
	nextGeneration uint64
	activeID       string
	overlapID      string
	generations    map[string]*pepperRecord
	verifiers      map[string]PasswordVerifier
	pendingRehash  int
	sessions       int
	rehashed       int
	sessionSeq     uint64
}

// NewPepperGenerationRing builds an empty pepper ring.
func NewPepperGenerationRing(cfg RingConfig) *PepperGenerationRing {
	return &PepperGenerationRing{
		cfg:            cfg,
		nextGeneration: 1,
		generations:    make(map[string]*pepperRecord),
		verifiers:      make(map[string]PasswordVerifier),
	}
}

// Config returns the ring configuration.
func (r *PepperGenerationRing) Config() RingConfig {
	return r.cfg
}

func configValid(cfg RingConfig) bool {
	return cfg.OverlapTicks >= 0 && cfg.MaxPendingRehash >= 0 && cfg.MaxVerifiers >= 0
}

func (r *PepperGenerationRing) checkConfig() error {
	if !configValid(r.cfg) {
		return ErrInvalidRequest
	}
	return nil
}

func nonBlank(value string) bool {
	return strings.TrimSpace(value) != ""
}

func addTicks(tick, delta int64) int64 {
	if delta > 0 && tick > maxInt64-delta {
		return maxInt64
	}
	return tick + delta
}

func makeToken() string {
	var token [16]byte
	if _, err := rand.Read(token[:]); err == nil {
		return hex.EncodeToString(token[:])
	}
	sequence := atomic.AddUint64(&fallbackTokenCounter, 1)
	return hex.EncodeToString([]byte(strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + strconv.FormatUint(sequence, 10)))
}

func digestPassword(secret, salt, password string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(salt))
	mac.Write([]byte{0})
	mac.Write([]byte(password))
	return hex.EncodeToString(mac.Sum(nil))
}

func (r *PepperGenerationRing) currentActiveLocked() *pepperRecord {
	if r.activeID == "" {
		return nil
	}
	return r.generations[r.activeID]
}

func (r *PepperGenerationRing) activeMaterialMissingLocked(active *pepperRecord) bool {
	return active == nil || active.State == PepperMissing || active.Secret == ""
}

func (r *PepperGenerationRing) advanceLocked() {
	if r.overlapID == "" {
		return
	}
	generation := r.generations[r.overlapID]
	if generation == nil || generation.State != PepperOverlap {
		r.overlapID = ""
		return
	}
	if r.tick >= generation.RetireAt {
		generation.State = PepperRetired
		r.overlapID = ""
	}
}

func (r *PepperGenerationRing) pendingRehashLocked() int {
	active := r.currentActiveLocked()
	if active == nil || active.State != PepperActive || active.Secret == "" {
		return len(r.verifiers)
	}
	return r.pendingRehash
}

func (r *PepperGenerationRing) sealVerifierLocked(accountID, password string, pepper *pepperRecord) PasswordVerifier {
	salt := makeToken()
	return PasswordVerifier{
		AccountID:  accountID,
		Algorithm:  verifierAlgorithm,
		Salt:       salt,
		PepperID:   pepper.ID,
		Digest:     digestPassword(pepper.Secret, salt, password),
		Generation: pepper.Generation,
	}
}

func (r *PepperGenerationRing) sessionIDLocked() string {
	r.sessionSeq++
	return strconv.FormatUint(r.sessionSeq, 10) + "-" + makeToken()
}

// SetTick moves the logical clock forward. Moving it backwards is rejected.
func (r *PepperGenerationRing) SetTick(tick int64) error {
	if err := r.checkConfig(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if tick < r.tick {
		return ErrInvalidRequest
	}
	r.tick = tick
	r.advanceLocked()
	return nil
}

// Tick returns the current logical clock.
func (r *PepperGenerationRing) Tick() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tick
}

// RegisterPepper registers one new pepper generation and opens the overlap
// window for the previous one.
func (r *PepperGenerationRing) RegisterPepper(spec PepperSpec) error {
	if err := r.checkConfig(); err != nil {
		return err
	}
	if !nonBlank(spec.ID) || !nonBlank(spec.Secret) {
		return ErrInvalidRequest
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.generations[spec.ID]; exists {
		return ErrGenerationOrder
	}
	r.advanceLocked()
	if r.cfg.MaxPendingRehash > 0 && len(r.verifiers) > r.cfg.MaxPendingRehash {
		return ErrBudgetExceeded
	}
	if r.overlapID != "" {
		if generation := r.generations[r.overlapID]; generation != nil && generation.State == PepperOverlap {
			generation.State = PepperRetired
			generation.RetireAt = r.tick
		}
	}
	r.overlapID = ""
	if active := r.currentActiveLocked(); active != nil && active.State == PepperActive {
		active.State = PepperOverlap
		active.RetireAt = addTicks(r.tick, r.cfg.OverlapTicks)
		r.overlapID = active.ID
	}
	generationNumber := r.nextGeneration
	r.generations[spec.ID] = &pepperRecord{
		PepperGeneration: PepperGeneration{
			ID:          spec.ID,
			State:       PepperActive,
			EffectiveAt: r.tick,
			Generation:  generationNumber,
		},
		Secret: spec.Secret,
	}
	r.activeID = spec.ID
	r.pendingRehash = 0
	for _, verifier := range r.verifiers {
		if verifier.PepperID != spec.ID {
			r.pendingRehash++
		}
	}
	r.nextGeneration++
	r.advanceLocked()
	return nil
}

// RetirePepper retires an overlapping generation before its natural end.
func (r *PepperGenerationRing) RetirePepper(id string) error {
	if err := r.checkConfig(); err != nil {
		return err
	}
	if !nonBlank(id) {
		return ErrInvalidRequest
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.advanceLocked()
	generation, exists := r.generations[id]
	if !exists {
		return ErrPepperUnknown
	}
	switch generation.State {
	case PepperRetired:
		return ErrGenerationRetired
	case PepperActive:
		return ErrInvalidRequest
	case PepperMissing:
		return ErrPepperMissing
	case PepperOverlap:
		generation.State = PepperRetired
		generation.RetireAt = r.tick
		if r.overlapID == id {
			r.overlapID = ""
		}
		return nil
	default:
		return ErrInvalidRequest
	}
}

// RemovePepper drops the material of one generation, making it unavailable.
func (r *PepperGenerationRing) RemovePepper(id string) error {
	if err := r.checkConfig(); err != nil {
		return err
	}
	if !nonBlank(id) {
		return ErrInvalidRequest
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.advanceLocked()
	generation, exists := r.generations[id]
	if !exists {
		return ErrPepperUnknown
	}
	if generation.State == PepperMissing {
		return ErrPepperMissing
	}
	generation.State = PepperMissing
	generation.Secret = ""
	if r.activeID == id {
		r.pendingRehash = len(r.verifiers)
	}
	if r.overlapID == id {
		r.overlapID = ""
	}
	return nil
}

// RegisterVerifier seals a new verifier under the active pepper.
func (r *PepperGenerationRing) RegisterVerifier(accountID, password string) error {
	if err := r.checkConfig(); err != nil {
		return err
	}
	if !nonBlank(accountID) || !nonBlank(password) {
		return ErrInvalidRequest
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.advanceLocked()
	if _, exists := r.verifiers[accountID]; exists {
		return ErrAccountExists
	}
	active := r.currentActiveLocked()
	if r.activeMaterialMissingLocked(active) {
		return ErrPepperMissing
	}
	if active.State != PepperActive {
		if active.State == PepperRetired {
			return ErrGenerationRetired
		}
		return ErrPepperMissing
	}
	if r.cfg.MaxVerifiers > 0 && len(r.verifiers) >= r.cfg.MaxVerifiers {
		return ErrBudgetExceeded
	}
	r.verifiers[accountID] = r.sealVerifierLocked(accountID, password, active)
	return nil
}

// ResetVerifier re-seals an existing verifier under the active pepper.
func (r *PepperGenerationRing) ResetVerifier(accountID, password string) error {
	if err := r.checkConfig(); err != nil {
		return err
	}
	if !nonBlank(accountID) || !nonBlank(password) {
		return ErrInvalidRequest
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.advanceLocked()
	old, exists := r.verifiers[accountID]
	if !exists {
		return ErrVerifierMissing
	}
	active := r.currentActiveLocked()
	if r.activeMaterialMissingLocked(active) {
		return ErrPepperMissing
	}
	if active.State != PepperActive {
		if active.State == PepperRetired {
			return ErrGenerationRetired
		}
		return ErrPepperMissing
	}
	if old.PepperID != active.ID && r.pendingRehash > 0 {
		r.pendingRehash--
	}
	r.verifiers[accountID] = r.sealVerifierLocked(accountID, password, active)
	return nil
}

// Authenticate verifies a password and creates a login session.
func (r *PepperGenerationRing) Authenticate(accountID, password string) (LoginResult, error) {
	if err := r.checkConfig(); err != nil {
		return LoginResult{}, err
	}
	if !nonBlank(accountID) || !nonBlank(password) {
		return LoginResult{}, ErrInvalidRequest
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.advanceLocked()
	verifier, exists := r.verifiers[accountID]
	if !exists {
		return LoginResult{}, ErrVerifierMissing
	}
	verifierPepper, exists := r.generations[verifier.PepperID]
	if !exists {
		return LoginResult{}, ErrPepperUnknown
	}
	switch verifierPepper.State {
	case PepperMissing:
		return LoginResult{}, ErrPepperMissing
	case PepperRetired:
		return LoginResult{}, ErrGenerationRetired
	case PepperOverlap:
		if verifierPepper.Secret == "" {
			return LoginResult{}, ErrPepperMissing
		}
		if r.tick >= verifierPepper.RetireAt {
			verifierPepper.State = PepperRetired
			if r.overlapID == verifierPepper.ID {
				r.overlapID = ""
			}
			return LoginResult{}, ErrGenerationRetired
		}
	case PepperActive:
		if verifierPepper.Secret == "" {
			return LoginResult{}, ErrPepperMissing
		}
	default:
		return LoginResult{}, ErrPepperUnknown
	}
	active := r.currentActiveLocked()
	if r.activeMaterialMissingLocked(active) {
		return LoginResult{}, ErrPepperMissing
	}
	if active.State != PepperActive {
		if active.State == PepperRetired || active.State == PepperOverlap {
			return LoginResult{}, ErrGenerationRetired
		}
		return LoginResult{}, ErrPepperMissing
	}
	if !hmac.Equal([]byte(verifier.Digest), []byte(digestPassword(verifierPepper.Secret, verifier.Salt, password))) {
		return LoginResult{}, ErrPasswordMismatch
	}
	r.sessions++
	result := LoginResult{
		AccountID: accountID,
		PepperID:  active.ID,
		SessionID: r.sessionIDLocked(),
	}
	if verifier.PepperID != active.ID || verifier.Generation != active.Generation {
		if verifier.PepperID != active.ID && r.pendingRehash > 0 {
			r.pendingRehash--
		}
		r.verifiers[accountID] = r.sealVerifierLocked(accountID, password, active)
		r.rehashed++
		result.Rotated = true
	}
	return result, nil
}

// Verifier returns the stored verifier of one account.
func (r *PepperGenerationRing) Verifier(accountID string) (PasswordVerifier, error) {
	if err := r.checkConfig(); err != nil {
		return PasswordVerifier{}, err
	}
	if !nonBlank(accountID) {
		return PasswordVerifier{}, ErrInvalidRequest
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	verifier, exists := r.verifiers[accountID]
	if !exists {
		return PasswordVerifier{}, ErrVerifierMissing
	}
	return verifier, nil
}

// Pepper returns the public view of one pepper generation.
func (r *PepperGenerationRing) Pepper(id string) (PepperGeneration, error) {
	if err := r.checkConfig(); err != nil {
		return PepperGeneration{}, err
	}
	if !nonBlank(id) {
		return PepperGeneration{}, ErrInvalidRequest
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.advanceLocked()
	generation, exists := r.generations[id]
	if !exists {
		return PepperGeneration{}, ErrPepperUnknown
	}
	return generation.PepperGeneration, nil
}

// PendingRehash returns the number of verifiers not sealed under the active
// pepper.
func (r *PepperGenerationRing) PendingRehash() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.advanceLocked()
	return r.pendingRehashLocked()
}

// SessionCount returns the number of login sessions created so far.
func (r *PepperGenerationRing) SessionCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sessions
}

// Stats reports generation, verifier and session counters.
func (r *PepperGenerationRing) Stats() RingStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.advanceLocked()
	stats := RingStats{
		Generations:   len(r.generations),
		Verifiers:     len(r.verifiers),
		PendingRehash: r.pendingRehashLocked(),
		Sessions:      r.sessions,
		Rehashed:      r.rehashed,
	}
	for _, generation := range r.generations {
		switch generation.State {
		case PepperRetired:
			stats.Retired++
		case PepperMissing:
			stats.Missing++
		}
	}
	return stats
}

// Snapshot exports generations, verifiers, counters and the logical clock.
func (r *PepperGenerationRing) Snapshot() ([]byte, error) {
	if err := r.checkConfig(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.advanceLocked()
	snapshot := ringSnapshot{
		Version:        snapshotVersion,
		Tick:           r.tick,
		NextGeneration: r.nextGeneration,
		ActiveID:       r.activeID,
		Sessions:       r.sessions,
		Rehashed:       r.rehashed,
		SessionSeq:     r.sessionSeq,
		Generations:    make([]snapshotGeneration, 0, len(r.generations)),
		Verifiers:      make([]PasswordVerifier, 0, len(r.verifiers)),
	}
	for _, generation := range r.generations {
		snapshot.Generations = append(snapshot.Generations, snapshotGeneration{
			ID:          generation.ID,
			Secret:      generation.Secret,
			State:       generation.State,
			EffectiveAt: generation.EffectiveAt,
			RetireAt:    generation.RetireAt,
			Generation:  generation.Generation,
		})
	}
	sort.Slice(snapshot.Generations, func(i, j int) bool {
		if snapshot.Generations[i].Generation == snapshot.Generations[j].Generation {
			return snapshot.Generations[i].ID < snapshot.Generations[j].ID
		}
		return snapshot.Generations[i].Generation < snapshot.Generations[j].Generation
	})
	for _, verifier := range r.verifiers {
		snapshot.Verifiers = append(snapshot.Verifiers, verifier)
	}
	sort.Slice(snapshot.Verifiers, func(i, j int) bool {
		return snapshot.Verifiers[i].AccountID < snapshot.Verifiers[j].AccountID
	})
	return json.Marshal(snapshot)
}

// Restore replaces the whole ring state from a snapshot.
func (r *PepperGenerationRing) Restore(data []byte) error {
	if err := r.checkConfig(); err != nil {
		return err
	}
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snapshot ringSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}
	if snapshot.Version != snapshotVersion || snapshot.Tick < 0 || snapshot.NextGeneration == 0 ||
		snapshot.Sessions < 0 || snapshot.Rehashed < 0 {
		return ErrBadSnapshot
	}

	generations := make(map[string]*pepperRecord, len(snapshot.Generations))
	generationNumbers := make(map[uint64]struct{}, len(snapshot.Generations))
	var maxGeneration uint64
	activeCount := 0
	activeGenerationID := ""
	overlapCount := 0
	overlapID := ""
	for _, generation := range snapshot.Generations {
		if !nonBlank(generation.ID) || generation.Generation == 0 {
			return ErrBadSnapshot
		}
		if _, exists := generations[generation.ID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := generationNumbers[generation.Generation]; exists {
			return ErrBadSnapshot
		}
		if generation.EffectiveAt < 0 || generation.EffectiveAt > snapshot.Tick {
			return ErrBadSnapshot
		}
		switch generation.State {
		case PepperActive:
			activeCount++
			activeGenerationID = generation.ID
			if generation.RetireAt != 0 {
				return ErrBadSnapshot
			}
		case PepperOverlap:
			overlapCount++
			overlapID = generation.ID
			if generation.RetireAt < generation.EffectiveAt {
				return ErrBadSnapshot
			}
		case PepperRetired:
			if generation.RetireAt < generation.EffectiveAt || generation.RetireAt > snapshot.Tick {
				return ErrBadSnapshot
			}
		case PepperMissing:
			generation.Secret = ""
		default:
			return ErrBadSnapshot
		}
		if generation.State != PepperMissing && !nonBlank(generation.Secret) {
			return ErrBadSnapshot
		}
		if generation.Generation > maxGeneration {
			maxGeneration = generation.Generation
		}
		generationNumbers[generation.Generation] = struct{}{}
		generations[generation.ID] = &pepperRecord{
			PepperGeneration: PepperGeneration{
				ID:          generation.ID,
				State:       generation.State,
				EffectiveAt: generation.EffectiveAt,
				RetireAt:    generation.RetireAt,
				Generation:  generation.Generation,
			},
			Secret: generation.Secret,
		}
	}
	if activeCount > 1 || overlapCount > 1 || snapshot.NextGeneration <= maxGeneration {
		return ErrBadSnapshot
	}
	if activeCount == 1 {
		if snapshot.ActiveID != activeGenerationID {
			return ErrBadSnapshot
		}
	} else if snapshot.ActiveID != "" {
		generation, exists := generations[snapshot.ActiveID]
		if !exists || generation.State != PepperMissing {
			return ErrBadSnapshot
		}
	}
	ordered := make([]*pepperRecord, 0, len(generations))
	for _, generation := range generations {
		ordered = append(ordered, generation)
	}
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].Generation < ordered[j].Generation
	})
	for index := 1; index < len(ordered); index++ {
		if ordered[index].EffectiveAt < ordered[index-1].EffectiveAt {
			return ErrBadSnapshot
		}
	}

	verifiers := make(map[string]PasswordVerifier, len(snapshot.Verifiers))
	for _, verifier := range snapshot.Verifiers {
		if !nonBlank(verifier.AccountID) || !nonBlank(verifier.Algorithm) ||
			!nonBlank(verifier.Salt) || !nonBlank(verifier.Digest) || verifier.Generation == 0 {
			return ErrBadSnapshot
		}
		if _, exists := verifiers[verifier.AccountID]; exists {
			return ErrBadSnapshot
		}
		verifiers[verifier.AccountID] = verifier
	}
	if r.cfg.MaxVerifiers > 0 && len(verifiers) > r.cfg.MaxVerifiers {
		return ErrBadSnapshot
	}
	pending := len(verifiers)
	if activeCount == 1 {
		active := generations[activeGenerationID]
		if active.State == PepperActive && active.Secret != "" {
			pending = 0
			for _, verifier := range verifiers {
				if verifier.PepperID != active.ID {
					pending++
				}
			}
		}
	}
	if r.cfg.MaxPendingRehash > 0 && activeCount == 1 &&
		generations[activeGenerationID].State == PepperActive &&
		generations[activeGenerationID].Secret != "" &&
		pending > r.cfg.MaxPendingRehash {
		return ErrBadSnapshot
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.tick = snapshot.Tick
	r.nextGeneration = snapshot.NextGeneration
	r.activeID = snapshot.ActiveID
	r.overlapID = overlapID
	r.generations = generations
	r.verifiers = verifiers
	r.pendingRehash = pending
	r.sessions = snapshot.Sessions
	r.rehashed = snapshot.Rehashed
	r.sessionSeq = snapshot.SessionSeq
	r.advanceLocked()
	return nil
}
