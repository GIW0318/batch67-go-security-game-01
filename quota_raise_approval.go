package task

import (
	"errors"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Approval states kept by the approvals ledger.
const (
	ApprovalPending   = "pending"
	ApprovalApproved  = "approved"
	ApprovalRejected  = "rejected"
	ApprovalWithdrawn = "withdrawn"
)

// Errors reported by the quota approvals ledger.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrTenantMissing      = errors.New("tenant is not known")
	ErrTenantLimit        = errors.New("tenant capacity reached")
	ErrQuotaUnchanged     = errors.New("quota did not change")
	ErrRequestMissing     = errors.New("approval request is not known")
	ErrRequestExists      = errors.New("approval request already exists")
	ErrRequestState       = errors.New("approval request is not in a usable state")
	ErrRequestLimit       = errors.New("approval request capacity reached")
	ErrPendingLimit       = errors.New("pending approval ceiling reached")
	ErrQuotaChanged       = errors.New("quota changed after the approval was prepared")
	ErrTicketMissing      = errors.New("approval ticket is not known")
	ErrTicketStale        = errors.New("approval ticket no longer matches the request")
	ErrSnapshotStale      = errors.New("snapshot no longer matches the approval ledger")
	ErrGenerationRollback = errors.New("snapshot generation moves backwards")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// ApprovalConfig bounds one approvals ledger. PendingLimit is the number of
// requests waiting for a decision, MaxTenants the number of tenants, MaxRequests
// the number of request records and CompactBudget the decided records one
// compaction pass may drop.
type ApprovalConfig struct {
	PendingLimit  int
	MaxTenants    int
	MaxRequests   int
	CompactBudget int
}

// QuotaState is the visible quota of one tenant.
type QuotaState struct {
	TenantID string
	Quota    int
	Version  uint64
	Revision uint64
}

// ApprovalRequest is one raise request and the quota version it was based on.
type ApprovalRequest struct {
	RequestID   string
	TenantID    string
	FromQuota   int
	ToQuota     int
	BaseVersion uint64
	State       string
	Revision    uint64
}

// SubmitReport is the outcome of one accepted submission.
type SubmitReport struct {
	Request    ApprovalRequest
	Pending    int
	Generation uint64
}

// ApproveTicket identifies one prepared approval. It captures the quota
// version, the base quota and the target quota the preparation observed.
type ApproveTicket struct {
	RequestID   string
	TenantID    string
	BaseVersion uint64
	FromQuota   int
	ToQuota     int
	Sequence    uint64
	Generation  uint64
}

// ApproveReport is the outcome of one accepted approval.
type ApproveReport struct {
	RequestID    string
	TenantID     string
	FromQuota    int
	ToQuota      int
	QuotaVersion uint64
	Revision     uint64
	Generation   uint64
}

// CompactReport is the outcome of one bounded pass over decided requests.
type CompactReport struct {
	Examined   int
	Dropped    int
	Remaining  int
	BudgetLeft int
	Generation uint64
}

// ApprovalStats counts the activity of one approvals ledger.
type ApprovalStats struct {
	Tenants          int
	Pending          int
	Approved         int
	RejectedRequests int
	Withdrawn        int
	Submissions      int64
	Approvals        int64
	Rejections       int64
	Compactions      int64
	Dropped          int64
	Rejected         int64
	Revision         uint64
	Generation       uint64
}

// AuditReport reconciles the tenant table, the quota versions and the approval
// requests.
type AuditReport struct {
	Tenants    int
	Pending    int
	Approved   int
	Rejected   int
	Withdrawn  int
	Orphaned   int
	Consistent bool
	Generation uint64
}

// tenantEntry is one tenant quota plus the revision that last changed it.
type tenantEntry struct {
	state QuotaState
}

// requestEntry is one approval request plus the flag that marks an in-flight
// approval preparation.
type requestEntry struct {
	request  ApprovalRequest
	prepared bool
}

// QuotaApprovals arbitrates tenant quotas, raise requests, prepared approvals,
// the quota version and the pending index shared by the approval and query
// paths.
type QuotaApprovals struct {
	cfg ApprovalConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	tenants    map[string]*tenantEntry
	requests   map[string]*requestEntry
	tickets    map[uint64]*ApproveTicket
	stats      ApprovalStats
}

// NewQuotaApprovals builds a usable, empty ledger. No tenant and no approval
// request exists.
func NewQuotaApprovals(cfg ApprovalConfig) *QuotaApprovals {
	return &QuotaApprovals{
		cfg:        cfg,
		generation: 1,
		tenants:    make(map[string]*tenantEntry),
		requests:   make(map[string]*requestEntry),
		tickets:    make(map[uint64]*ApproveTicket),
		stats: ApprovalStats{
			Generation: 1,
		},
	}
}

// Config returns the bounds the ledger was built with.
func (a *QuotaApprovals) Config() ApprovalConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// Generation reports the current state generation.
func (a *QuotaApprovals) Generation() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.generation
}

// Revision reports the current approval revision.
func (a *QuotaApprovals) Revision() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.revision
}

// TenantCount reports how many tenants the ledger holds.
func (a *QuotaApprovals) TenantCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.tenants)
}

// PendingCount reports how many requests wait for a decision.
func (a *QuotaApprovals) PendingCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	pending := 0
	for _, entry := range a.requests {
		if entry.request.State == ApprovalPending {
			pending++
		}
	}
	return pending
}

// RequestCount reports how many request records the ledger holds.
func (a *QuotaApprovals) RequestCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.requests)
}

// Stats returns the counters of the ledger.
func (a *QuotaApprovals) Stats() ApprovalStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stats
}

// Audit reconciles the tenant table, the quota versions and the approval
// requests.
func (a *QuotaApprovals) Audit() (AuditReport, error) {
	return AuditReport{}, ErrNotImplemented
}

// Configure replaces the bounds without touching tenants, requests or quotas.
// Every bound must be positive, the tenant ceiling must not be smaller than the
// current tenant count and the request ceiling must not be smaller than the
// current request count. Shrinking the pending ceiling is allowed: existing
// pending requests stay, but no new request is accepted while the pending count
// is at or above the new ceiling. A successful configuration advances the
// generation.
func (a *QuotaApprovals) Configure(cfg ApprovalConfig) error {
	return ErrNotImplemented
}

// SetQuota sets the quota of one tenant. The identifier must not be empty, the
// quota must be positive and the new quota must differ from the current one. A
// new tenant starts at quota version 1; an existing tenant advances its quota
// version. An accepted change advances the revision and the generation.
func (a *QuotaApprovals) SetQuota(tenantID string, quota int) (QuotaState, error) {
	return QuotaState{}, ErrNotImplemented
}

// Quota reports the quota of one tenant.
func (a *QuotaApprovals) Quota(tenantID string) (QuotaState, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return QuotaState{}, false
}

// Tenants reports every tenant in ascending identifier order.
func (a *QuotaApprovals) Tenants() []QuotaState {
	a.mu.Lock()
	defer a.mu.Unlock()
	return nil
}

// Submit records one raise request from the current quota to toQuota. The
// request identifier must not be empty and must not already exist, the tenant
// must exist, the target quota must be greater than the current quota, the
// pending ceiling must hold one more request and the request ceiling must hold
// one more record. The request captures the quota version it is based on. An
// accepted submission advances the revision and the generation but does not
// change the quota.
func (a *QuotaApprovals) Submit(requestID, tenantID string, toQuota int) (SubmitReport, error) {
	return SubmitReport{}, ErrNotImplemented
}

// Request reports one approval request.
func (a *QuotaApprovals) Request(requestID string) (ApprovalRequest, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return ApprovalRequest{}, false
}

// Requests reports every approval request in ascending identifier order.
func (a *QuotaApprovals) Requests() []ApprovalRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return nil
}

// PendingRequests reports the requests waiting for a decision in ascending
// identifier order.
func (a *QuotaApprovals) PendingRequests() []ApprovalRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return nil
}

// ApprovalView reports every approval request in ascending identifier order.
// The result is a view owned by the caller: changing it must not change the
// ledger.
func (a *QuotaApprovals) ApprovalView() []ApprovalRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return nil
}

// BeginApprove prepares the approval of one pending request. The request must
// exist, must be pending and must not already have a prepared approval. A
// prepared approval captures the quota version, the base quota and the target
// quota the preparation observed; it changes no quota and reserves no pending
// slot.
func (a *QuotaApprovals) BeginApprove(requestID string) (ApproveTicket, error) {
	return ApproveTicket{}, ErrNotImplemented
}

// CommitApprove completes one prepared approval. The ticket must be known, the
// request must still be pending, the tenant must still exist and the tenant
// quota version must still be the version the preparation observed. A stale
// preparation is rejected as a whole and leaves the current quota untouched. An
// accepted approval writes the target quota, advances the quota version, the
// revision and the generation.
func (a *QuotaApprovals) CommitApprove(ticket ApproveTicket) (ApproveReport, error) {
	return ApproveReport{}, ErrNotImplemented
}

// Approve approves one pending request in one step. The request must be
// pending and the tenant quota version must still be the version the request
// was based on. An accepted approval writes the target quota, advances the
// quota version, the revision and the generation.
func (a *QuotaApprovals) Approve(requestID string) (ApproveReport, error) {
	return ApproveReport{}, ErrNotImplemented
}

// Reject rejects one pending request. An accepted rejection advances the
// revision and the generation and releases the pending slot.
func (a *QuotaApprovals) Reject(requestID string) error {
	return ErrNotImplemented
}

// Withdraw withdraws one pending request. An accepted withdrawal advances the
// revision and the generation and releases the pending slot.
func (a *QuotaApprovals) Withdraw(requestID string) error {
	return ErrNotImplemented
}

// Compact drops at most CompactBudget decided requests, oldest first. Pending
// requests are preserved. A pass that drops nothing leaves the generation
// unchanged.
func (a *QuotaApprovals) Compact() (CompactReport, error) {
	return CompactReport{}, ErrNotImplemented
}

// Snapshot exports the whole ledger state as opaque bytes.
func (a *QuotaApprovals) Snapshot() ([]byte, error) {
	return nil, ErrNotImplemented
}

// Restore replaces the whole ledger state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched, a
// snapshot whose generation is older than the current one is rejected, and a
// snapshot that would move a quota version or a request state backwards, or
// drop a tenant or request that changed after the snapshot was taken, is
// rejected as a whole.
func (a *QuotaApprovals) Restore(data []byte) error {
	return ErrNotImplemented
}
