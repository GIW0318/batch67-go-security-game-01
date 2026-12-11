package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the verify budget.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrProgramExists   = errors.New("program already exists")
	ErrHashExists      = errors.New("program hash already registered")
	ErrProgramNotFound = errors.New("program not found")
	ErrProgramState    = errors.New("program is not in a verifiable state")
	ErrAlreadyLoaded   = errors.New("program already loaded")
	ErrProgramRevoked  = errors.New("program is revoked")
	ErrComplexity      = errors.New("program exceeds the verification budget")
	ErrPrivilege       = errors.New("privileged program type is not allowed")
	ErrHelperUnknown   = errors.New("helper is not allowed for this program type")
	ErrHelperExists    = errors.New("helper already allowed")
	ErrHelperNotFound  = errors.New("helper not found")
	ErrHelperCap       = errors.New("helper capacity exhausted")
	ErrStaleVerdict    = errors.New("verdict belongs to an older generation")
	ErrProgramCap      = errors.New("program capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Program states kept by the budget.
const (
	ProgSubmitted = "submitted"
	ProgVerified  = "verified"
	ProgLoaded    = "loaded"
	ProgRejected  = "rejected"
	ProgRevoked   = "revoked"
)

// VerifyConfig bounds one verify budget.
type VerifyConfig struct {
	MaxPrograms     int
	MaxInstructions int
	MaxComplexity   int
	MaxHelpers      int
	MaxComparisons  int
	AllowPrivileged bool
}

// Program is one submitted program and its resource declaration.
type Program struct {
	ID           string
	Hash         string
	Type         string
	Instructions int
	Complexity   int
	Privileged   bool
	Helpers      []string
	State        string
	Generation   uint64
}

// Verdict is the outcome of one verification pass.
type Verdict struct {
	ProgramID  string
	Allowed    bool
	Reason     string
	Checks     int
	Generation uint64
}

// VerifyStats counts the activity of one budget.
type VerifyStats struct {
	Programs         int
	Verified         int
	RejectedPrograms int
	Loaded           int
	Revoked          int
	Rejected         int
	Comparisons      int
}

// VerifyBudget tracks submitted programs, their declared helpers and the
// generation that every verdict is bound to.
type VerifyBudget struct {
	cfg        VerifyConfig
	mu         sync.Mutex
	seq        uint64
	generation uint64
	programs   map[string]*Program
	hashes     map[string]string
	verdicts   map[string]*Verdict
	helpers    map[string]map[string]bool
	stats      VerifyStats
}

// NewVerifyBudget builds an empty budget with the given bounds.
func NewVerifyBudget(cfg VerifyConfig) *VerifyBudget {
	return &VerifyBudget{
		cfg:        cfg,
		generation: 1,
		programs:   make(map[string]*Program),
		hashes:     make(map[string]string),
		verdicts:   make(map[string]*Verdict),
		helpers:    make(map[string]map[string]bool),
	}
}

// Configure replaces the bounds of the budget.
func (b *VerifyBudget) Configure(cfg VerifyConfig) error {
	return errNotImplemented
}

// Config returns the bounds the budget was built with.
func (b *VerifyBudget) Config() VerifyConfig {
	return b.cfg
}

// SubmitProgram records one program and its declared resource usage.
func (b *VerifyBudget) SubmitProgram(id, hash, progType string, instructions, complexity int, privileged bool, helpers []string) (Program, error) {
	return Program{}, errNotImplemented
}

// ProgramView returns the public view of one program.
func (b *VerifyBudget) ProgramView(id string) (Program, bool) {
	return Program{}, false
}

// Verify runs the verification checks for one program and binds the verdict to
// the current generation.
func (b *VerifyBudget) Verify(id string) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

// Load marks one verified program as loaded exactly once.
func (b *VerifyBudget) Load(id string) (Program, error) {
	return Program{}, errNotImplemented
}

// Revoke retires one program and releases its loaded slot.
func (b *VerifyBudget) Revoke(id string) (Program, error) {
	return Program{}, errNotImplemented
}

// VerdictView returns the latest verdict of one program.
func (b *VerifyBudget) VerdictView(id string) (Verdict, bool) {
	return Verdict{}, false
}

// AllowHelper admits one helper for one program type.
func (b *VerifyBudget) AllowHelper(progType, helper string) error {
	return errNotImplemented
}

// RevokeHelper removes one helper from one program type.
func (b *VerifyBudget) RevokeHelper(progType, helper string) error {
	return errNotImplemented
}

// Helpers lists the helpers allowed for one program type.
func (b *VerifyBudget) Helpers(progType string) ([]string, error) {
	return nil, errNotImplemented
}

// HelperAllowed reports whether one helper may be used by a program type.
func (b *VerifyBudget) HelperAllowed(progType, helper string) (bool, error) {
	return false, errNotImplemented
}

// BumpGeneration advances the verdict generation and reports the new value.
func (b *VerifyBudget) BumpGeneration() uint64 {
	return 0
}

// Generation reports the current verdict generation.
func (b *VerifyBudget) Generation() uint64 {
	return 0
}

// ListPrograms returns the public view of every program.
func (b *VerifyBudget) ListPrograms() []Program {
	return nil
}

// ProgramCount reports how many programs are registered.
func (b *VerifyBudget) ProgramCount() int {
	return 0
}

// VerifiedCount reports how many programs currently hold a fresh verdict.
func (b *VerifyBudget) VerifiedCount() int {
	return 0
}

// LoadedCount reports how many programs are loaded.
func (b *VerifyBudget) LoadedCount() int {
	return 0
}

// Revision reports how many changes the budget has accepted.
func (b *VerifyBudget) Revision() uint64 {
	return 0
}

// Stats reports the counters of the budget.
func (b *VerifyBudget) Stats() VerifyStats {
	return VerifyStats{}
}

// Snapshot exports the programs, verdicts, helper tables, generation and
// counters.
func (b *VerifyBudget) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole budget state with a snapshot.
func (b *VerifyBudget) Restore(data []byte) error {
	return errNotImplemented
}

// budgetSnapshot is the serialized form written by Snapshot.
type budgetSnapshot struct {
	Config     VerifyConfig
	Seq        uint64
	Generation uint64
	Programs   []Program
	Verdicts   []Verdict
	Helpers    map[string][]string
	Stats      VerifyStats
}

// marshalBudgetSnapshot encodes a snapshot.
func marshalBudgetSnapshot(snap budgetSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validVerifyConfig reports whether the bounds are usable.
func validVerifyConfig(cfg VerifyConfig) bool {
	return cfg.MaxPrograms > 0 && cfg.MaxInstructions > 0 && cfg.MaxComplexity > 0 &&
		cfg.MaxHelpers > 0 && cfg.MaxComparisons > 0
}

// validProgramInput reports whether the identity fields of a program are
// usable.
func validProgramInput(id, hash, progType string, instructions, complexity int) bool {
	return id != "" && hash != "" && progType != "" && instructions > 0 && complexity > 0
}
