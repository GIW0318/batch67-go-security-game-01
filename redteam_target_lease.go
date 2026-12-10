package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the target range ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTargetUnknown   = errors.New("target is not registered")
	ErrTargetExists    = errors.New("target is already registered")
	ErrTargetLimit     = errors.New("target capacity reached")
	ErrTargetBusy      = errors.New("target is already reserved or leased")
	ErrCampaignUnknown = errors.New("campaign is not registered")
	ErrCampaignExists  = errors.New("campaign is already registered")
	ErrCampaignLimit   = errors.New("campaign capacity reached")
	ErrCampaignState   = errors.New("campaign is not in a usable state")
	ErrLeaseMissing    = errors.New("lease is not known")
	ErrLeaseExpired    = errors.New("lease has expired")
	ErrStaleGeneration = errors.New("lease generation is stale")
	ErrRoundOrder      = errors.New("round must move forward")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Target states kept by the range ledger.
const (
	TargetFree     = "free"
	TargetReserved = "reserved"
	TargetLeased   = "leased"
)

// Campaign states kept by the range ledger.
const (
	CampaignIdle    = "idle"
	CampaignPending = "pending"
	CampaignActive  = "active"
)

// Lease states kept by the range ledger.
const (
	LeasePending = "pending"
	LeaseActive  = "active"
)

// RangeConfig bounds one target range ledger. MaxTargets is how many targets
// the ledger may hold, CampaignCap how many campaigns it may hold, LeaseRounds
// how many rounds one lease stays valid and ExpireBudget how many expired
// leases one expire pass may process.
type RangeConfig struct {
	MaxTargets   int
	CampaignCap  int
	LeaseRounds  uint64
	ExpireBudget int
}

// Target is the visible state of one exercise target.
type Target struct {
	TargetID string
	State    string
	Holder   string // campaign holding the reservation or lease
	Revision uint64
}

// Campaign is the visible state of one exercise campaign.
type Campaign struct {
	CampaignID string
	State      string
	TargetID   string
	Epoch      uint64 // lease generation of the current or last reservation
	Leases     int    // reservations taken by the campaign
	Revision   uint64
}

// Lease is one reservation of one target by one campaign.
type Lease struct {
	CampaignID string
	TargetID   string
	State      string
	Round      uint64 // round the lease was begun or last renewed
	ExpiresAt  uint64 // round at which the lease is expired
	Renewals   int
	Generation uint64 // reservation generation the caller must present
	Revision   uint64
}

// ExpireReport is the outcome of one bounded expire pass.
type ExpireReport struct {
	Examined   int
	Expired    int
	Targets    int // distinct targets released by the pass
	Campaigns  int // distinct campaigns returned to idle by the pass
	BudgetLeft int
	Round      uint64
	Generation uint64
	Revision   uint64
}

// RangeStats counts the activity of one range ledger.
type RangeStats struct {
	Targets    int
	Campaigns  int
	Free       int
	Reserved   int
	Leased     int
	Pending    int
	Active     int
	Begins     int64
	Commits    int64
	Renewals   int64
	Releases   int64
	Expired    int64
	Rejected   int64
	Round      uint64
	Generation uint64
	Revision   uint64
}

// RangeAudit reconciles the target table, the campaign table and the lease
// table.
type RangeAudit struct {
	Targets    int
	Campaigns  int
	Leases     int
	Reserved   int
	Leased     int
	Free       int
	Consistent bool
	Round      uint64
	Generation uint64
}

// rangeTarget is one target record.
type rangeTarget struct {
	target   Target
	revision uint64
}

// rangeCampaign is one campaign record.
type rangeCampaign struct {
	campaign Campaign
	revision uint64
}

// rangeLease is one reservation record.
type rangeLease struct {
	lease    Lease
	revision uint64
}

// RangeLedger arbitrates exercise targets, campaigns and the lease ledger that
// the two-phase reservation, release, expire and query paths share.
type RangeLedger struct {
	cfg RangeConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	round      uint64
	targets    map[string]*rangeTarget
	campaigns  map[string]*rangeCampaign
	leases     map[string]*rangeLease
	stats      RangeStats
}

// NewRange builds an empty ledger at round 0, generation 1 and revision 0.
func NewRange(cfg RangeConfig) *RangeLedger {
	return &RangeLedger{
		cfg:        cfg,
		generation: 1,
		targets:    make(map[string]*rangeTarget),
		campaigns:  make(map[string]*rangeCampaign),
		leases:     make(map[string]*rangeLease),
		stats:      RangeStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (r *RangeLedger) Config() RangeConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

// Round reports the current logical round.
func (r *RangeLedger) Round() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.round
}

// Generation reports the current index generation.
func (r *RangeLedger) Generation() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.generation
}

// Revision reports the current ledger revision.
func (r *RangeLedger) Revision() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.revision
}

// Stats returns the counters of the ledger.
func (r *RangeLedger) Stats() RangeStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stats
}

// TargetCount reports how many targets are registered.
func (r *RangeLedger) TargetCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return 0
}

// CampaignCount reports how many campaigns are registered.
func (r *RangeLedger) CampaignCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return 0
}

// ActiveLeaseCount reports how many leases are active.
func (r *RangeLedger) ActiveLeaseCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return 0
}

// PendingLeaseCount reports how many reservations wait for a commit.
func (r *RangeLedger) PendingLeaseCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return 0
}

// Target reports one target.
func (r *RangeLedger) Target(targetID string) (Target, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return Target{}, false
}

// Targets reports every target in ascending identifier order.
func (r *RangeLedger) Targets() []Target {
	r.mu.Lock()
	defer r.mu.Unlock()
	return nil
}

// Campaign reports one campaign.
func (r *RangeLedger) Campaign(campaignID string) (Campaign, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return Campaign{}, false
}

// Campaigns reports every campaign in ascending identifier order.
func (r *RangeLedger) Campaigns() []Campaign {
	r.mu.Lock()
	defer r.mu.Unlock()
	return nil
}

// LeaseOf reports the reservation or lease held by one campaign.
func (r *RangeLedger) LeaseOf(campaignID string) (Lease, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return Lease{}, false
}

// LeasesOnTarget reports every lease on one target in ascending campaign
// identifier order.
func (r *RangeLedger) LeasesOnTarget(targetID string) []Lease {
	r.mu.Lock()
	defer r.mu.Unlock()
	return nil
}

// ActiveLeases reports every active lease in ascending campaign identifier
// order.
func (r *RangeLedger) ActiveLeases() []Lease {
	r.mu.Lock()
	defer r.mu.Unlock()
	return nil
}

// ResidentBytes reports the resident size of the target, campaign and lease
// tables.
func (r *RangeLedger) ResidentBytes() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return 0
}

// Audit reports whether the target table, the campaign table, the lease table
// and the counters agree.
func (r *RangeLedger) Audit() (RangeAudit, error) {
	return RangeAudit{}, errNotImplemented
}

// RegisterTarget registers one exercise target in the free state. The
// identifier must not be empty, must not already be registered and the target
// capacity must not be exceeded. An accepted registration advances the revision
// and the generation.
func (r *RangeLedger) RegisterTarget(targetID string) (Target, error) {
	return Target{}, errNotImplemented
}

// RegisterCampaign registers one idle campaign. The identifier must not be
// empty, must not already be registered and the campaign capacity must not be
// exceeded. An accepted registration advances the revision and the generation.
func (r *RangeLedger) RegisterCampaign(campaignID string) (Campaign, error) {
	return Campaign{}, errNotImplemented
}

// Begin reserves one target for one campaign and returns a pending lease. The
// campaign must exist and be idle, the target must exist and be free, and the
// target must not already carry a reservation or a lease. An accepted begin
// advances the campaign lease epoch, the revision and the generation; the
// returned lease carries the new epoch, which later phases must present.
func (r *RangeLedger) Begin(campaignID, targetID string) (Lease, error) {
	return Lease{}, errNotImplemented
}

// Commit turns one pending reservation into an active lease. The presented
// generation must still be the campaign lease epoch, the reservation must not
// have expired and the target must still be reserved by that same campaign; all
// of those checks belong to the same critical section as the state change. An
// accepted commit advances the revision and the generation.
func (r *RangeLedger) Commit(campaignID string, generation uint64) (Lease, error) {
	return Lease{}, errNotImplemented
}

// Renew extends one active lease by LeaseRounds from the current round. The
// presented generation must still be the campaign lease epoch and the lease
// must not have expired. An accepted renewal advances the revision and the
// generation.
func (r *RangeLedger) Renew(campaignID string, generation uint64) (Lease, error) {
	return Lease{}, errNotImplemented
}

// Release cancels a pending reservation or ends an active lease, freeing the
// target and returning the campaign to idle. The presented generation must
// still be the campaign lease epoch. An accepted release advances the revision
// and the generation.
func (r *RangeLedger) Release(campaignID string, generation uint64) (Lease, error) {
	return Lease{}, errNotImplemented
}

// AdvanceRound moves the ledger to a later logical round. The new round must be
// strictly greater than the current round. It does not expire any lease by
// itself. An accepted advance advances the revision.
func (r *RangeLedger) AdvanceRound(round uint64) error {
	return errNotImplemented
}

// Expire drops at most ExpireBudget expired leases, oldest expiry first and
// then ascending campaign identifier. Each dropped lease frees its target and
// returns its campaign to idle. A pass that drops anything advances the
// revision and the generation once; an empty pass changes nothing.
func (r *RangeLedger) Expire() (ExpireReport, error) {
	return ExpireReport{}, errNotImplemented
}

// Configure replaces the bounds. Every bound must be positive. A shrink below
// the current target or campaign count must be accepted; the new bounds gate
// later registrations only, and a snapshot taken after a shrink must still be
// accepted by the restore path. A successful configuration advances the
// generation and leaves the revision unchanged.
func (r *RangeLedger) Configure(cfg RangeConfig) error {
	return errNotImplemented
}

// Snapshot exports the ledger as opaque bytes.
func (r *RangeLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state with one snapshot atomically. The
// snapshot carries the bounds, the round, the generation, the revision, the
// target and campaign tables and the lease table. A malformed payload is
// rejected and leaves the current state untouched.
func (r *RangeLedger) Restore(data []byte) error {
	return errNotImplemented
}
