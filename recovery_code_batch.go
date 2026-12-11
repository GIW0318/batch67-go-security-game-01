package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the recovery code book.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrBatchNotFound      = errors.New("batch not found")
	ErrBatchRetired       = errors.New("batch already retired")
	ErrCodeNotFound       = errors.New("recovery code not found")
	ErrCodeRedeemed       = errors.New("recovery code already redeemed")
	ErrCodeRetired        = errors.New("recovery code retired")
	ErrBatchFull          = errors.New("recovery code count exceeds batch limit")
	ErrBatchLimit         = errors.New("recovery batch limit exhausted")
	ErrPrincipalSuspended = errors.New("principal suspended")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Batch, code and principal states kept by the book.
const (
	BatchActive   = "active"
	BatchRetired  = "retired"
	CodeActive    = "active"
	CodeRedeemed  = "redeemed"
	CodeRetired   = "retired"
	SubjectActive = "active"
	SubjectFrozen = "suspended"
)

// CodeConfig bounds one recovery code book.
type CodeConfig struct {
	MaxCodesPerBatch       int
	MaxBatchesPerPrincipal int
	MaxComparisons         int
}

// CodeBatch is one generation of recovery codes for one principal.
type CodeBatch struct {
	ID        uint64
	Principal string
	Codes     int
	State     string
}

// RecoveryCode is the externally visible state of one code.
type RecoveryCode struct {
	ID        string
	Principal string
	Batch     uint64
	State     string
}

// Redemption is the outcome of one successful redemption.
type Redemption struct {
	CodeID    string
	Principal string
	Batch     uint64
}

// CodeStats counts the activity of one book.
type CodeStats struct {
	Batches       int
	ActiveBatches int
	Codes         int
	ActiveCodes   int
	Redeemed      int
	Retired       int
	Rejected      int
	Comparisons   int
}

// RecoveryCodeBook tracks recovery code batches, the codes inside them and
// which codes have already been spent.
type RecoveryCodeBook struct {
	cfg     CodeConfig
	mu      sync.Mutex
	seq     uint64
	batches map[uint64]*batchEntry
	codes   map[string]*codeEntry
	owners  map[string]string
	stats   CodeStats
}

// batchEntry is one batch and the state that is not part of its public view.
type batchEntry struct {
	batch CodeBatch
	codes []string
}

// codeEntry is one code and the state that is not part of its public view.
type codeEntry struct {
	code  RecoveryCode
	owner string
}

// NewRecoveryCodeBook builds an empty book with the given bounds.
func NewRecoveryCodeBook(cfg CodeConfig) *RecoveryCodeBook {
	return &RecoveryCodeBook{
		cfg:     cfg,
		batches: make(map[uint64]*batchEntry),
		codes:   make(map[string]*codeEntry),
		owners:  make(map[string]string),
	}
}

// Configure replaces the bounds of the book.
func (b *RecoveryCodeBook) Configure(cfg CodeConfig) error {
	return errNotImplemented
}

// Config returns the bounds the book was built with.
func (b *RecoveryCodeBook) Config() CodeConfig {
	return b.cfg
}

// IssueBatch creates one batch of recovery codes for a principal and returns
// the codes exactly once.
func (b *RecoveryCodeBook) IssueBatch(principal string, count int) (CodeBatch, []string, error) {
	return CodeBatch{}, nil, errNotImplemented
}

// Regenerate retires every earlier batch of a principal and issues a fresh
// one.
func (b *RecoveryCodeBook) Regenerate(principal string, count int) (CodeBatch, []string, error) {
	return CodeBatch{}, nil, errNotImplemented
}

// RetireBatch retires one batch and all of its unused codes.
func (b *RecoveryCodeBook) RetireBatch(batch uint64) (int, error) {
	return 0, errNotImplemented
}

// RevokeCode retires one unused code.
func (b *RecoveryCodeBook) RevokeCode(code string) error {
	return errNotImplemented
}

// Redeem spends one unused code of a principal.
func (b *RecoveryCodeBook) Redeem(principal, code string) (Redemption, error) {
	return Redemption{}, errNotImplemented
}

// BatchView returns the public view of one batch.
func (b *RecoveryCodeBook) BatchView(batch uint64) (CodeBatch, bool) {
	return CodeBatch{}, false
}

// CodeView returns the public view of one code.
func (b *RecoveryCodeBook) CodeView(code string) (RecoveryCode, bool) {
	return RecoveryCode{}, false
}

// PrincipalBatches lists the batches issued to a principal.
func (b *RecoveryCodeBook) PrincipalBatches(principal string) ([]CodeBatch, error) {
	return nil, errNotImplemented
}

// ActiveCodeCount reports how many unused codes a principal still has.
func (b *RecoveryCodeBook) ActiveCodeCount(principal string) (int, error) {
	return 0, errNotImplemented
}

// CodeState reports the state of one code, or the empty string when unknown.
func (b *RecoveryCodeBook) CodeState(code string) string {
	return ""
}

// HasActiveCodes reports whether a principal still has an unused code.
func (b *RecoveryCodeBook) HasActiveCodes(principal string) bool {
	return false
}

// BatchCount reports how many batches a principal has ever received.
func (b *RecoveryCodeBook) BatchCount(principal string) (int, error) {
	return 0, errNotImplemented
}

// PurgePrincipal removes every batch and code of a principal and reports how
// many codes were removed.
func (b *RecoveryCodeBook) PurgePrincipal(principal string) (int, error) {
	return 0, errNotImplemented
}

// SuspendPrincipal stops a principal from issuing or redeeming codes.
func (b *RecoveryCodeBook) SuspendPrincipal(principal string) error {
	return errNotImplemented
}

// ResumePrincipal brings a suspended principal back into service.
func (b *RecoveryCodeBook) ResumePrincipal(principal string) error {
	return errNotImplemented
}

// Generation reports how many batches the book has issued.
func (b *RecoveryCodeBook) Generation() uint64 {
	return 0
}

// Stats reports the counters of the book.
func (b *RecoveryCodeBook) Stats() CodeStats {
	return CodeStats{}
}

// Snapshot exports the batches, codes, owners and counters.
func (b *RecoveryCodeBook) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole book state with a snapshot.
func (b *RecoveryCodeBook) Restore(data []byte) error {
	return errNotImplemented
}

// codeSnapshot is the serialized form written by Snapshot.
type codeSnapshot struct {
	Config  CodeConfig
	Seq     uint64
	Batches []CodeBatch
	Codes   []RecoveryCode
	Owners  map[string]string
	Stats   CodeStats
}

// marshalCodeSnapshot encodes a snapshot.
func marshalCodeSnapshot(snap codeSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validCodeConfig reports whether the bounds are usable.
func validCodeConfig(cfg CodeConfig) bool {
	return cfg.MaxCodesPerBatch > 0 && cfg.MaxBatchesPerPrincipal > 0 && cfg.MaxComparisons > 0
}
