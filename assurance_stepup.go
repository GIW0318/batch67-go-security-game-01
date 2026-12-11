package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the assurance ladder.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrFactorExists       = errors.New("factor already exists")
	ErrFactorNotFound     = errors.New("factor not found")
	ErrFactorRetired      = errors.New("factor retired")
	ErrFactorCap          = errors.New("factor capacity exhausted")
	ErrPermitNotFound     = errors.New("permit not found")
	ErrPermitConsumed     = errors.New("permit already consumed")
	ErrPermitFull         = errors.New("permit capacity exhausted")
	ErrInsufficientLevel  = errors.New("assurance level too low")
	ErrActionUnknown      = errors.New("action has no required level")
	ErrPrincipalSuspended = errors.New("principal suspended")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Factor, permit and principal states kept by the ladder.
const (
	FactorActive     = "active"
	FactorRetired    = "retired"
	PermitActive     = "active"
	PermitConsumed   = "consumed"
	PermitRevoked    = "revoked"
	SubjectActive    = "active"
	SubjectSuspended = "suspended"
)

// LadderConfig bounds one assurance ladder.
type LadderConfig struct {
	MaxFactors     int
	MaxPermits     int
	MaxLevel       int
	MaxComparisons int
}

// Factor is one authentication factor known to the ladder.
type Factor struct {
	ID     string
	Kind   string
	Weight int
	State  string
}

// Permit authorizes one action at the assurance level reached at issue time.
type Permit struct {
	ID        string
	Principal string
	Action    string
	Level     int
	State     string
}

// LadderStats counts the activity of one ladder.
type LadderStats struct {
	Factors       int
	ActiveFactors int
	Permits       int
	Consumed      int
	Rejected      int
	Comparisons   int
	HighestLevel  int
}

// AssuranceLadder tracks factors, the assurance level reached by each
// principal and the one-shot permits issued to them.
type AssuranceLadder struct {
	cfg       LadderConfig
	mu        sync.Mutex
	seq       uint64
	factors   map[string]*factorEntry
	levels    map[string]map[string]bool
	permitSeq uint64
	permits   map[string]*Permit
	actions   map[string]int
	frozen    map[string]bool
	stats     LadderStats
}

// factorEntry is one factor and the state that is not part of its public view.
type factorEntry struct {
	factor Factor
}

// NewAssuranceLadder builds an empty ladder with the given bounds.
func NewAssuranceLadder(cfg LadderConfig) *AssuranceLadder {
	return &AssuranceLadder{
		cfg:     cfg,
		factors: make(map[string]*factorEntry),
		levels:  make(map[string]map[string]bool),
		permits: make(map[string]*Permit),
		actions: make(map[string]int),
		frozen:  make(map[string]bool),
	}
}

// Configure replaces the bounds of the ladder.
func (l *AssuranceLadder) Configure(cfg LadderConfig) error {
	return errNotImplemented
}

// Config returns the bounds the ladder was built with.
func (l *AssuranceLadder) Config() LadderConfig {
	return l.cfg
}

// RegisterFactor records one authentication factor with its assurance weight.
func (l *AssuranceLadder) RegisterFactor(id, kind string, weight int) (Factor, error) {
	return Factor{}, errNotImplemented
}

// RetireFactor retires one factor so it can no longer raise a level.
func (l *AssuranceLadder) RetireFactor(id string) error {
	return errNotImplemented
}

// ReactivateFactor brings one retired factor back into service.
func (l *AssuranceLadder) ReactivateFactor(id string) error {
	return errNotImplemented
}

// Authenticate raises the assurance level of a principal by one factor and
// reports the resulting level.
func (l *AssuranceLadder) Authenticate(principal, factorID string) (int, error) {
	return 0, errNotImplemented
}

// CurrentLevel reports the assurance level a principal has reached.
func (l *AssuranceLadder) CurrentLevel(principal string) (int, error) {
	return 0, errNotImplemented
}

// RequireLevel issues one permit when the principal's level reaches the level
// required by an action.
func (l *AssuranceLadder) RequireLevel(principal, action string) (Permit, error) {
	return Permit{}, errNotImplemented
}

// Consume spends one permit.
func (l *AssuranceLadder) Consume(principal, permitID string) (Permit, error) {
	return Permit{}, errNotImplemented
}

// PermitView returns the public view of one permit.
func (l *AssuranceLadder) PermitView(permitID string) (Permit, bool) {
	return Permit{}, false
}

// FactorView returns the public view of one factor.
func (l *AssuranceLadder) FactorView(factorID string) (Factor, bool) {
	return Factor{}, false
}

// PrincipalPermits lists the permits issued to a principal.
func (l *AssuranceLadder) PrincipalPermits(principal string) ([]Permit, error) {
	return nil, errNotImplemented
}

// ResetPrincipal drops the level and every permit of a principal and reports
// how many permits were revoked.
func (l *AssuranceLadder) ResetPrincipal(principal string) (int, error) {
	return 0, errNotImplemented
}

// SetActionLevel declares the assurance level an action requires.
func (l *AssuranceLadder) SetActionLevel(action string, level int) error {
	return errNotImplemented
}

// ActionLevel reports the level an action requires.
func (l *AssuranceLadder) ActionLevel(action string) (int, error) {
	return 0, errNotImplemented
}

// SuspendPrincipal stops a suspended principal from authenticating.
func (l *AssuranceLadder) SuspendPrincipal(principal string) error {
	return errNotImplemented
}

// ResumePrincipal brings a suspended principal back into service.
func (l *AssuranceLadder) ResumePrincipal(principal string) error {
	return errNotImplemented
}

// PurgePrincipal removes the level and permits of a principal.
func (l *AssuranceLadder) PurgePrincipal(principal string) (int, error) {
	return 0, errNotImplemented
}

// Revision reports how many changes the ladder has accepted.
func (l *AssuranceLadder) Revision() uint64 {
	return 0
}

// Stats reports the counters of the ladder.
func (l *AssuranceLadder) Stats() LadderStats {
	return LadderStats{}
}

// Snapshot exports the factors, levels, action requirements and counters.
func (l *AssuranceLadder) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ladder state with a snapshot.
func (l *AssuranceLadder) Restore(data []byte) error {
	return errNotImplemented
}

// ladderSnapshot is the serialized form written by Snapshot.
type ladderSnapshot struct {
	Config  LadderConfig
	Seq     uint64
	Factors []Factor
	Levels  map[string][]string
	Actions map[string]int
	Permits []Permit
	Stats   LadderStats
}

// marshalLadderSnapshot encodes a snapshot.
func marshalLadderSnapshot(snap ladderSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validLadderConfig reports whether the bounds are usable.
func validLadderConfig(cfg LadderConfig) bool {
	return cfg.MaxFactors > 0 && cfg.MaxPermits > 0 && cfg.MaxLevel > 0 && cfg.MaxComparisons > 0
}
