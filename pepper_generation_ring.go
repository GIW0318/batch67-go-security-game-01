package task

import "errors"

var errNotImplemented = errors.New("not implemented")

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

// PepperGenerationRing owns the pepper generations, the password verifiers
// sealed under them and the sessions created by successful logins.
type PepperGenerationRing struct {
	cfg RingConfig
}

// NewPepperGenerationRing builds an empty pepper ring.
func NewPepperGenerationRing(cfg RingConfig) *PepperGenerationRing {
	return &PepperGenerationRing{cfg: cfg}
}

// Config returns the ring configuration.
func (r *PepperGenerationRing) Config() RingConfig {
	return r.cfg
}

// SetTick moves the logical clock forward. Moving it backwards is rejected.
func (r *PepperGenerationRing) SetTick(tick int64) error {
	return errNotImplemented
}

// Tick returns the current logical clock.
func (r *PepperGenerationRing) Tick() int64 {
	return 0
}

// RegisterPepper registers one new pepper generation and opens the overlap
// window for the previous one.
func (r *PepperGenerationRing) RegisterPepper(spec PepperSpec) error {
	return errNotImplemented
}

// RetirePepper retires an overlapping generation before its natural end.
func (r *PepperGenerationRing) RetirePepper(id string) error {
	return errNotImplemented
}

// RemovePepper drops the material of one generation, making it unavailable.
func (r *PepperGenerationRing) RemovePepper(id string) error {
	return errNotImplemented
}

// RegisterVerifier seals a new verifier under the active pepper.
func (r *PepperGenerationRing) RegisterVerifier(accountID, password string) error {
	return errNotImplemented
}

// ResetVerifier re-seals an existing verifier under the active pepper.
func (r *PepperGenerationRing) ResetVerifier(accountID, password string) error {
	return errNotImplemented
}

// Authenticate verifies a password and creates a login session.
func (r *PepperGenerationRing) Authenticate(accountID, password string) (LoginResult, error) {
	return LoginResult{}, errNotImplemented
}

// Verifier returns the stored verifier of one account.
func (r *PepperGenerationRing) Verifier(accountID string) (PasswordVerifier, error) {
	return PasswordVerifier{}, errNotImplemented
}

// Pepper returns the public view of one pepper generation.
func (r *PepperGenerationRing) Pepper(id string) (PepperGeneration, error) {
	return PepperGeneration{}, errNotImplemented
}

// PendingRehash returns the number of verifiers not sealed under the active
// pepper.
func (r *PepperGenerationRing) PendingRehash() int {
	return 0
}

// SessionCount returns the number of login sessions created so far.
func (r *PepperGenerationRing) SessionCount() int {
	return 0
}

// Stats reports generation, verifier and session counters.
func (r *PepperGenerationRing) Stats() RingStats {
	return RingStats{}
}

// Snapshot exports generations, verifiers, counters and the logical clock.
func (r *PepperGenerationRing) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ring state from a snapshot.
func (r *PepperGenerationRing) Restore(data []byte) error {
	return errNotImplemented
}
