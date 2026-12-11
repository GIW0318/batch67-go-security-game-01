package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the deficit scheduler.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTenantNotFound  = errors.New("tenant not found")
	ErrTenantExists    = errors.New("tenant already registered")
	ErrTenantCap       = errors.New("tenant capacity exhausted")
	ErrTenantPaused    = errors.New("tenant is paused")
	ErrItemNotFound    = errors.New("item not found")
	ErrItemExists      = errors.New("item already queued")
	ErrQueueCap        = errors.New("queued item capacity exhausted")
	ErrNoItem          = errors.New("no tenant has a queued item")
	ErrSealed          = errors.New("scheduler is sealed")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Tenant and item states.
const (
	TenantActive = "active"
	TenantPaused = "paused"

	ItemQueued = "queued"
	ItemServed = "served"
)

// DeficitConfig bounds one scheduler.
type DeficitConfig struct {
	MaxTenants int
	MaxQueued  int
	Quantum    int
}

// Tenant is one weighted tenant and its carried deficit.
type Tenant struct {
	ID      string
	Weight  int
	Deficit int
	Queued  int
	Sent    int
	State   string
}

// Item is one queued work item.
type Item struct {
	ID     string
	Tenant string
	State  string
}

// DeficitStats counts the activity of one scheduler.
type DeficitStats struct {
	Tenants    int
	Active     int
	Queued     int
	Served     int
	Rounds     int
	Rejections int
}

// DeficitScheduler serves tenants round robin while carrying unused quantum
// between rounds.
type DeficitScheduler struct {
	cfg     DeficitConfig
	mu      sync.Mutex
	seq     uint64
	gen     uint64
	tenants map[string]*Tenant
	order   []string
	queues  map[string][]*Item
	items   map[string]*Item
	cursor  int
	stats   DeficitStats
	sealed  bool
}

// NewDeficitScheduler builds an empty scheduler with the given bounds.
func NewDeficitScheduler(cfg DeficitConfig) *DeficitScheduler {
	return &DeficitScheduler{
		cfg:     cfg,
		tenants: make(map[string]*Tenant),
		queues:  make(map[string][]*Item),
		items:   make(map[string]*Item),
	}
}

// Configure replaces the bounds of the scheduler.
func (s *DeficitScheduler) Configure(cfg DeficitConfig) error {
	return errNotImplemented
}

// Config returns the bounds the scheduler was built with.
func (s *DeficitScheduler) Config() DeficitConfig {
	return s.cfg
}

// AddTenant registers one active tenant with a positive weight.
func (s *DeficitScheduler) AddTenant(id string, weight int) (Tenant, error) {
	return Tenant{}, errNotImplemented
}

// SetWeight replaces the weight of one tenant.
func (s *DeficitScheduler) SetWeight(id string, weight int) (Tenant, error) {
	return Tenant{}, errNotImplemented
}

// PauseTenant stops one tenant from being scheduled.
func (s *DeficitScheduler) PauseTenant(id string) (Tenant, error) {
	return Tenant{}, errNotImplemented
}

// ResumeTenant returns one tenant to scheduling.
func (s *DeficitScheduler) ResumeTenant(id string) (Tenant, error) {
	return Tenant{}, errNotImplemented
}

// Enqueue appends one item to a tenant queue.
func (s *DeficitScheduler) Enqueue(tenantID, itemID string) (Item, error) {
	return Item{}, errNotImplemented
}

// Schedule serves one item according to the carried deficit.
func (s *DeficitScheduler) Schedule() (Item, error) {
	return Item{}, errNotImplemented
}

// Tenant returns one tenant.
func (s *DeficitScheduler) Tenant(id string) (Tenant, bool) {
	return Tenant{}, false
}

// Tenants returns every tenant in registration order.
func (s *DeficitScheduler) Tenants() []Tenant {
	return nil
}

// Item returns one item.
func (s *DeficitScheduler) Item(id string) (Item, bool) {
	return Item{}, false
}

// Items returns every item.
func (s *DeficitScheduler) Items() []Item {
	return nil
}

// Pending reports how many items one tenant still has queued.
func (s *DeficitScheduler) Pending(tenantID string) int {
	return 0
}

// Stats reports the counters of the scheduler.
func (s *DeficitScheduler) Stats() DeficitStats {
	return DeficitStats{}
}

// Snapshot exports the tenants, queues, deficits and counters.
func (s *DeficitScheduler) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole scheduler state with a snapshot.
func (s *DeficitScheduler) Restore(data []byte) error {
	return errNotImplemented
}

// SetQuantum replaces the per-visit quantum.
func (s *DeficitScheduler) SetQuantum(n int) error {
	return errNotImplemented
}

// Seal stops the scheduler from accepting new items.
func (s *DeficitScheduler) Seal() error {
	return errNotImplemented
}

// Sealed reports whether the scheduler has been sealed.
func (s *DeficitScheduler) Sealed() bool {
	return false
}

// Generation reports the snapshot generation.
func (s *DeficitScheduler) Generation() uint64 {
	return 0
}

// Audit returns a stable copy of every tenant.
func (s *DeficitScheduler) Audit() []Tenant {
	return nil
}

// deficitSnapshot is the serialized form written by Snapshot.
type deficitSnapshot struct {
	Config  DeficitConfig
	Seq     uint64
	Gen     uint64
	Tenants []Tenant
	Queues  map[string][]string
	Items   []Item
	Cursor  int
	Stats   DeficitStats
	Sealed  bool
}

// marshalDeficitSnapshot encodes a snapshot.
func marshalDeficitSnapshot(snap deficitSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validDeficitConfig reports whether the bounds are usable.
func validDeficitConfig(cfg DeficitConfig) bool {
	return cfg.MaxTenants > 0 && cfg.MaxQueued > 0 && cfg.Quantum > 0
}
