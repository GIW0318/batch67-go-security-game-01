package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while creating and firing pending intent records.
var (
	ErrInvalidRequest   = errors.New("invalid request")
	ErrRecordExists     = errors.New("pending record already exists")
	ErrRecordNotFound   = errors.New("pending record not found")
	ErrRecordCanceled   = errors.New("pending record canceled")
	ErrRecordConsumed   = errors.New("pending record already consumed")
	ErrPermissionDenied = errors.New("creator permission denied")
	ErrFillNotAllowed   = errors.New("fill field not allowed")
	ErrFillBudget       = errors.New("fill budget exceeded")
	ErrCreatorBudget    = errors.New("creator unconsumed record budget exceeded")
	ErrReceiverBudget   = errors.New("receiver trigger budget exceeded")
	ErrBadSnapshot      = errors.New("malformed pending record snapshot")
)

// Fill field names understood by the gate.
const (
	FillFieldData     = "data"
	FillFieldCategory = "category"
)

// Trigger reasons reported on one fire attempt.
const (
	ReasonSent           = "sent"
	ReasonConsumed       = "one_shot_consumed"
	ReasonPermission     = "creator_permission_denied"
	ReasonImmutable      = "immutable_record"
	ReasonFillField      = "fill_field_not_allowed"
	ReasonFillBudget     = "fill_budget_exceeded"
	ReasonCanceled       = "record_canceled"
	ReasonReceiverBudget = "receiver_budget_exceeded"
	ReasonCreatorBudget  = "creator_budget_exceeded"
)

// Identity is an application identity with a UID and a privilege mark.
type Identity struct {
	App        string
	UID        int
	Privileged bool
}

// BaseIntent is the immutable intent payload of a pending record.
type BaseIntent struct {
	Action    string
	Component string
	Package   string
	Data      string
	Category  string
	Protected bool
}

// Fill is the optional payload supplied at trigger time.
type Fill struct {
	Action    string
	Component string
	Package   string
	Data      string
	Category  string
	Depth     int
}

// PendingRecord is one stored pending intent record.
type PendingRecord struct {
	ID           string
	Creator      Identity
	Base         BaseIntent
	Mutable      bool
	AllowedFill  []string
	OneShot      bool
	Canceled     bool
	Consumed     bool
	TriggerCount int
	CreateTick   int64
	LastResult   TriggerResult
}

// TriggerResult is the delivered intent after the fill is merged.
type TriggerResult struct {
	RecordID  string
	Creator   Identity
	Trigger   Identity
	Action    string
	Component string
	Package   string
	Data      string
	Category  string
	Consumed  bool
	Reason    string
}

// PendingConfig carries the bounds used by the gate.
type PendingConfig struct {
	MaxUnconsumedPerCreator int
	MaxTriggersPerReceiver  int
	MaxFillFields           int
	MaxFillDepth            int
}

// PendingStats reports pending intent counters.
type PendingStats struct {
	Records             int
	Unconsumed          int
	Consumed            int
	Canceled            int
	Triggers            int
	Denied              int
	FillRejected        int
	BudgetRejected      int
	PermissionDenied    int
	CreatorBudgetDenied int
}

// AndroidPendingIntentGate owns pending intent records and decides every
// trigger against the creator identity.
type AndroidPendingIntentGate struct {
	cfg PendingConfig
	mu  sync.Mutex
}

// NewAndroidPendingIntentGate builds an empty gate with the given bounds.
func NewAndroidPendingIntentGate(cfg PendingConfig) *AndroidPendingIntentGate {
	return &AndroidPendingIntentGate{cfg: cfg}
}

// Config returns the bounds the gate was built with.
func (g *AndroidPendingIntentGate) Config() PendingConfig {
	return g.cfg
}

// CreateRecord registers a pending intent record for its creator.
func (g *AndroidPendingIntentGate) CreateRecord(id string, creator Identity, base BaseIntent, mutable, oneShot bool, allowedFill []string) (PendingRecord, error) {
	return PendingRecord{}, errNotImplemented
}

// Trigger fires a pending record on behalf of a receiver.
func (g *AndroidPendingIntentGate) Trigger(id string, trigger Identity, fill Fill) (TriggerResult, error) {
	return TriggerResult{}, errNotImplemented
}

// Cancel invalidates a pending record and every issued reference to it.
func (g *AndroidPendingIntentGate) Cancel(id string, caller Identity) error {
	return errNotImplemented
}

// Record returns one pending record.
func (g *AndroidPendingIntentGate) Record(id string) (PendingRecord, bool) {
	return PendingRecord{}, false
}

// Records returns every pending record ordered by identifier.
func (g *AndroidPendingIntentGate) Records() []PendingRecord {
	return nil
}

// Stats reports pending intent counters.
func (g *AndroidPendingIntentGate) Stats() PendingStats {
	return PendingStats{}
}

// Snapshot exports records, consumption marks and per-receiver counters.
func (g *AndroidPendingIntentGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state from a snapshot.
func (g *AndroidPendingIntentGate) Restore(data []byte) error {
	return errNotImplemented
}
