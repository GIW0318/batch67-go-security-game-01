package task

import (
	"errors"
	"sync"
)

// errNotImplemented is reported by every entry point whose admission, staging,
// verification or batch switch is still missing.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the workshop subscription warden.
var (
	ErrInvalidConfig        = errors.New("invalid warden config")
	ErrBadSubscription      = errors.New("invalid subscription")
	ErrDependencyCycle      = errors.New("dependency cycle in subscription")
	ErrSubscriptionGone     = errors.New("unknown subscription")
	ErrNotAdmitted          = errors.New("item was not admitted")
	ErrBadChunk             = errors.New("invalid chunk index")
	ErrVerifyFailed         = errors.New("item verification failed")
	ErrNoBatch              = errors.New("no admitted items to switch")
	ErrBatchVerification    = errors.New("batch verification failed")
	ErrSubscriptionCanceled = errors.New("subscription canceled")
	ErrBadSnapshot          = errors.New("malformed warden snapshot")
)

// WorkshopConfig bounds one warden instance.
type WorkshopConfig struct {
	DiskBudget    int64
	MaxBatchItems int
	RetainFrames  int
}

// SubItem is one locked manifest entry. Bytes is the estimated size used for
// admission, Checksum the CRC32 of the concatenated content chunks.
type SubItem struct {
	ItemID   string
	Version  int
	Bytes    int64
	Checksum uint32
	Deps     []string
}

// Subscription is one submitted manifest.
type Subscription struct {
	ID    string
	Items []SubItem
}

// SubResult reports the admitted and deferred items of one batch.
type SubResult struct {
	ID                string
	Generation        int
	Admitted          []string
	Deferred          []string
	AlreadySubscribed bool
}

// CommitResult reports the enabled set after an atomic batch switch.
type CommitResult struct {
	ID         string
	Generation int
	Enabled    []string
	Replaced   []string
}

// CancelResult reports which items were released and which stayed enabled.
type CancelResult struct {
	ID       string
	Released []string
	Retained []string
}

// WorkshopStats reports warden counters.
type WorkshopStats struct {
	Subscriptions int
	Admitted      int
	Deferred      int
	Commits       int
	Rollbacks     int
	Abandoned     int
}

// WorkshopSubscriptionWarden owns the manifests, staging chunks, enabled set
// and disk budget of one workshop client.
type WorkshopSubscriptionWarden struct {
	cfg WorkshopConfig
	mu  sync.Mutex
}

// NewWorkshopSubscriptionWarden builds a warden for the given limits.
func NewWorkshopSubscriptionWarden(cfg WorkshopConfig) *WorkshopSubscriptionWarden {
	return &WorkshopSubscriptionWarden{cfg: cfg}
}

// Config returns the limits the warden was built with.
func (w *WorkshopSubscriptionWarden) Config() WorkshopConfig {
	return w.cfg
}

// Subscribe locks one manifest by item id and version. Repeating the same
// subscription returns the first result without reserving budget twice.
func (w *WorkshopSubscriptionWarden) Subscribe(sub Subscription) (SubResult, error) {
	return SubResult{}, errNotImplemented
}

// Admit estimates the dependency closure of every pending item and reserves the
// items that fit the remaining disk budget.
func (w *WorkshopSubscriptionWarden) Admit(id string, frame int) (SubResult, error) {
	return SubResult{}, errNotImplemented
}

// StageChunk stores one downloaded chunk of an admitted item. Repeating a chunk
// keeps the first copy.
func (w *WorkshopSubscriptionWarden) StageChunk(id, itemID string, chunk int, data []byte) error {
	return errNotImplemented
}

// VerifyItem checks that the staged chunks are contiguous and match the locked
// checksum.
func (w *WorkshopSubscriptionWarden) VerifyItem(id, itemID string) error {
	return errNotImplemented
}

// Commit switches the whole verified batch into the enabled set atomically, or
// rolls the whole batch back when any item failed.
func (w *WorkshopSubscriptionWarden) Commit(id string, frame int) (CommitResult, error) {
	return CommitResult{}, errNotImplemented
}

// Cancel releases the unenabled items of a subscription and keeps the enabled
// ones in place.
func (w *WorkshopSubscriptionWarden) Cancel(id string) (CancelResult, error) {
	return CancelResult{}, errNotImplemented
}

// Enabled returns the currently enabled item ids.
func (w *WorkshopSubscriptionWarden) Enabled() []string {
	return nil
}

// Staged returns the admitted but not yet enabled item ids of a subscription.
func (w *WorkshopSubscriptionWarden) Staged(id string) []string {
	return nil
}

// BudgetLeft returns how many disk bytes remain unreserved.
func (w *WorkshopSubscriptionWarden) BudgetLeft() int64 {
	return 0
}

// Tick abandons staged batches that stayed past the retention frames and
// returns their subscription ids.
func (w *WorkshopSubscriptionWarden) Tick(frame int) ([]string, error) {
	return nil, errNotImplemented
}

// Stats returns subscription, admission, commit and rollback counters.
func (w *WorkshopSubscriptionWarden) Stats() WorkshopStats {
	return WorkshopStats{}
}

// Snapshot exports the generation, manifests, staged chunks, enabled set and
// budget reservations.
func (w *WorkshopSubscriptionWarden) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole warden state from a snapshot.
func (w *WorkshopSubscriptionWarden) Restore(data []byte) error {
	return errNotImplemented
}
