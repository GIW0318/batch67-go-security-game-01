package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"sync"
)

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

const (
	snapshotFormat  = "gsb.android_pending_intent_gate"
	snapshotVersion = 1
)

// gateSnapshot is the serialized whole-gate state.
type gateSnapshot struct {
	Format        string           `json:"format"`
	Version       int              `json:"version"`
	Config        PendingConfig    `json:"config"`
	Stats         PendingStats     `json:"stats"`
	Records       []PendingRecord  `json:"records"`
	CreatorActive map[string]int   `json:"creator_active"`
	ReceiverCount map[string]int64 `json:"receiver_count"`
}

// recordEntry pairs one stored record with its own shard lock.
type recordEntry struct {
	mu  sync.Mutex
	rec PendingRecord
}

// AndroidPendingIntentGate owns pending intent records and decides every
// trigger against the creator identity.
//
// Locking model (acyclic order: mapMu -> budgetMu -> statsMu, and
// entry.mu -> budgetMu -> statsMu; statsMu is always a leaf):
//   - mapMu guards the identifier -> entry index and serializes Create and
//     Restore against map mutation.
//   - each recordEntry.mu shards one record's state transition, so triggers on
//     distinct records advance in parallel while the one-shot consume and the
//     cancel transition stay atomic for that record.
//   - budgetMu guards the O(1) per-creator active-record count and the
//     per-receiver success counters used by the quota checks.
//   - statsMu guards the cumulative counters.
type AndroidPendingIntentGate struct {
	cfg PendingConfig

	mapMu   sync.RWMutex
	records map[string]*recordEntry

	budgetMu      sync.Mutex
	creatorActive map[string]int
	receiverCount map[string]int64

	statsMu sync.Mutex
	stats   PendingStats
}

// NewAndroidPendingIntentGate builds an empty gate with the given bounds.
func NewAndroidPendingIntentGate(cfg PendingConfig) *AndroidPendingIntentGate {
	return &AndroidPendingIntentGate{
		cfg:           cfg,
		records:       make(map[string]*recordEntry),
		creatorActive: make(map[string]int),
		receiverCount: make(map[string]int64),
	}
}

// Config returns the bounds the gate was built with.
func (g *AndroidPendingIntentGate) Config() PendingConfig {
	return g.cfg
}

// identityKey collapses an identity to the stable app+uid principal used by
// budget counters and authorization comparisons. The privilege mark is a
// capability property, not part of the principal identity.
func identityKey(id Identity) string {
	return strconv.Itoa(id.UID) + "\x00" + id.App
}

func cloneFillFields(fields []string) []string {
	if len(fields) == 0 {
		return nil
	}
	out := make([]string, len(fields))
	copy(out, fields)
	return out
}

func cloneRecord(rec PendingRecord) PendingRecord {
	rec.AllowedFill = cloneFillFields(rec.AllowedFill)
	return rec
}

func (g *AndroidPendingIntentGate) addStats(mutate func(*PendingStats)) {
	g.statsMu.Lock()
	mutate(&g.stats)
	g.statsMu.Unlock()
}

// CreateRecord registers a pending intent record for its creator.
func (g *AndroidPendingIntentGate) CreateRecord(id string, creator Identity, base BaseIntent, mutable, oneShot bool, allowedFill []string) (PendingRecord, error) {
	if id == "" || creator.App == "" || creator.UID == 0 || base.Component == "" || base.Package == "" {
		return PendingRecord{}, ErrInvalidRequest
	}

	allowed := make([]string, 0, len(allowedFill))
	seen := make(map[string]struct{}, len(allowedFill))
	for _, field := range allowedFill {
		if field != FillFieldData && field != FillFieldCategory {
			return PendingRecord{}, ErrInvalidRequest
		}
		if _, duplicate := seen[field]; duplicate {
			return PendingRecord{}, ErrInvalidRequest
		}
		seen[field] = struct{}{}
		allowed = append(allowed, field)
	}
	if !mutable && len(allowed) > 0 {
		return PendingRecord{}, ErrInvalidRequest
	}

	creatorKey := identityKey(creator)

	// The write lock makes duplicate-id detection and the creator budget
	// reservation one atomic decision.
	g.mapMu.Lock()
	defer g.mapMu.Unlock()

	if _, exists := g.records[id]; exists {
		return PendingRecord{}, ErrRecordExists
	}

	g.budgetMu.Lock()
	active := g.creatorActive[creatorKey]
	if active >= g.cfg.MaxUnconsumedPerCreator {
		g.budgetMu.Unlock()
		g.addStats(func(s *PendingStats) {
			s.CreatorBudgetDenied++
			s.Denied++
		})
		return PendingRecord{}, ErrCreatorBudget
	}
	g.creatorActive[creatorKey] = active + 1
	g.budgetMu.Unlock()

	rec := PendingRecord{
		ID:          id,
		Creator:     creator,
		Base:        base,
		Mutable:     mutable,
		AllowedFill: allowed,
		OneShot:     oneShot,
	}
	g.records[id] = &recordEntry{rec: rec}

	g.addStats(func(s *PendingStats) {
		s.Records++
		s.Unconsumed++
	})
	return cloneRecord(rec), nil
}

// Trigger fires a pending record on behalf of a receiver.
func (g *AndroidPendingIntentGate) Trigger(id string, trigger Identity, fill Fill) (TriggerResult, error) {
	g.mapMu.RLock()
	entry, known := g.records[id]
	g.mapMu.RUnlock()
	if !known {
		g.addStats(func(s *PendingStats) { s.Denied++ })
		return TriggerResult{}, ErrRecordNotFound
	}

	// The per-record shard serializes every state transition of this record so
	// the one-shot consume and the cancel verdict are linearizable.
	entry.mu.Lock()
	defer entry.mu.Unlock()
	rec := &entry.rec

	if rec.Canceled {
		g.addStats(func(s *PendingStats) { s.Denied++ })
		return TriggerResult{}, ErrRecordCanceled
	}
	if rec.Consumed {
		g.addStats(func(s *PendingStats) { s.Denied++ })
		return TriggerResult{}, ErrRecordConsumed
	}

	// Authorization is decided solely from the record creator. The trigger
	// identity is recorded on the result but never participates in the
	// privilege verdict.
	if rec.Base.Protected && !rec.Creator.Privileged {
		g.addStats(func(s *PendingStats) {
			s.PermissionDenied++
			s.Denied++
		})
		return TriggerResult{}, ErrPermissionDenied
	}

	// Merge into a value copy of the base intent; the stored base (and its
	// component/package/action slots) is never rewritten.
	merged := rec.Base
	providedData := fill.Data != ""
	providedCategory := fill.Category != ""
	rewritesFixedSlot := fill.Action != "" || fill.Component != "" || fill.Package != ""

	if !rec.Mutable {
		if rewritesFixedSlot || providedData || providedCategory {
			g.addStats(func(s *PendingStats) {
				s.FillRejected++
				s.Denied++
			})
			return TriggerResult{}, ErrFillNotAllowed
		}
	} else {
		allowedData := false
		allowedCategory := false
		for _, field := range rec.AllowedFill {
			switch field {
			case FillFieldData:
				allowedData = true
			case FillFieldCategory:
				allowedCategory = true
			}
		}
		if rewritesFixedSlot || (providedData && !allowedData) || (providedCategory && !allowedCategory) {
			g.addStats(func(s *PendingStats) {
				s.FillRejected++
				s.Denied++
			})
			return TriggerResult{}, ErrFillNotAllowed
		}

		fieldCount := 0
		if providedData {
			fieldCount++
		}
		if providedCategory {
			fieldCount++
		}
		if fieldCount > g.cfg.MaxFillFields || fill.Depth < 0 || fill.Depth > g.cfg.MaxFillDepth {
			g.addStats(func(s *PendingStats) {
				s.BudgetRejected++
				s.Denied++
			})
			return TriggerResult{}, ErrFillBudget
		}

		if providedData {
			merged.Data = fill.Data
		}
		if providedCategory {
			merged.Category = fill.Category
		}
	}

	receiverKey := identityKey(trigger)
	creatorKey := identityKey(rec.Creator)
	consuming := rec.OneShot

	// Quota reservation is atomic with respect to other triggers sharing a
	// receiver or creator. The record shard lock held above guarantees that a
	// one-shot record reaches this commit with Consumed == false for exactly
	// one caller; every later caller already observed Consumed and returned.
	g.budgetMu.Lock()
	if g.receiverCount[receiverKey] >= int64(g.cfg.MaxTriggersPerReceiver) {
		g.budgetMu.Unlock()
		g.addStats(func(s *PendingStats) {
			s.BudgetRejected++
			s.Denied++
		})
		return TriggerResult{}, ErrReceiverBudget
	}
	g.receiverCount[receiverKey]++
	if consuming {
		g.creatorActive[creatorKey]--
		if g.creatorActive[creatorKey] < 0 {
			g.creatorActive[creatorKey] = 0
		}
	}
	g.budgetMu.Unlock()

	result := TriggerResult{
		RecordID:  id,
		Creator:   rec.Creator,
		Trigger:   trigger,
		Action:    merged.Action,
		Component: merged.Component,
		Package:   merged.Package,
		Data:      merged.Data,
		Category:  merged.Category,
		Consumed:  consuming,
		Reason:    ReasonSent,
	}

	rec.TriggerCount++
	if consuming {
		rec.Consumed = true
	}
	rec.LastResult = result

	g.addStats(func(s *PendingStats) {
		s.Triggers++
		if consuming {
			s.Consumed++
			s.Unconsumed--
		}
	})
	return result, nil
}

// Cancel invalidates a pending record and every reference resolved through it.
// Only the creating principal may cancel; repeated cancellation is idempotent;
// a record already consumed by a one-shot trigger cannot be canceled.
func (g *AndroidPendingIntentGate) Cancel(id string, caller Identity) error {
	g.mapMu.RLock()
	entry, known := g.records[id]
	g.mapMu.RUnlock()
	if !known {
		g.addStats(func(s *PendingStats) { s.Denied++ })
		return ErrRecordNotFound
	}

	entry.mu.Lock()
	defer entry.mu.Unlock()
	rec := &entry.rec

	if caller.App != rec.Creator.App || caller.UID != rec.Creator.UID {
		g.addStats(func(s *PendingStats) {
			s.PermissionDenied++
			s.Denied++
		})
		return ErrPermissionDenied
	}
	if rec.Canceled {
		return nil
	}
	if rec.Consumed {
		g.addStats(func(s *PendingStats) { s.Denied++ })
		return ErrRecordConsumed
	}

	rec.Canceled = true

	creatorKey := identityKey(rec.Creator)
	g.budgetMu.Lock()
	g.creatorActive[creatorKey]--
	if g.creatorActive[creatorKey] < 0 {
		g.creatorActive[creatorKey] = 0
	}
	g.budgetMu.Unlock()

	g.addStats(func(s *PendingStats) {
		s.Canceled++
		s.Unconsumed--
	})
	return nil
}

// Record returns one pending record as a value copy.
func (g *AndroidPendingIntentGate) Record(id string) (PendingRecord, bool) {
	g.mapMu.RLock()
	entry, known := g.records[id]
	g.mapMu.RUnlock()
	if !known {
		return PendingRecord{}, false
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return cloneRecord(entry.rec), true
}

// Records returns every pending record ordered by identifier.
func (g *AndroidPendingIntentGate) Records() []PendingRecord {
	g.mapMu.RLock()
	defer g.mapMu.RUnlock()

	ids := make([]string, 0, len(g.records))
	for id := range g.records {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	records := make([]PendingRecord, 0, len(ids))
	for _, id := range ids {
		entry := g.records[id]
		entry.mu.Lock()
		records = append(records, cloneRecord(entry.rec))
		entry.mu.Unlock()
	}
	return records
}

// Stats reports pending intent counters.
func (g *AndroidPendingIntentGate) Stats() PendingStats {
	g.statsMu.Lock()
	defer g.statsMu.Unlock()
	return g.stats
}

// Snapshot exports records, consumption marks, counters and budgets.
func (g *AndroidPendingIntentGate) Snapshot() ([]byte, error) {
	g.mapMu.RLock()
	cfg := g.cfg
	ids := make([]string, 0, len(g.records))
	for id := range g.records {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	records := make([]PendingRecord, 0, len(ids))
	for _, id := range ids {
		entry := g.records[id]
		entry.mu.Lock()
		records = append(records, cloneRecord(entry.rec))
		entry.mu.Unlock()
	}
	g.mapMu.RUnlock()

	g.budgetMu.Lock()
	creatorActive := make(map[string]int, len(g.creatorActive))
	for key, value := range g.creatorActive {
		creatorActive[key] = value
	}
	receiverCount := make(map[string]int64, len(g.receiverCount))
	for key, value := range g.receiverCount {
		receiverCount[key] = value
	}
	g.budgetMu.Unlock()

	g.statsMu.Lock()
	stats := g.stats
	g.statsMu.Unlock()

	payload := gateSnapshot{
		Format:        snapshotFormat,
		Version:       snapshotVersion,
		Config:        cfg,
		Stats:         stats,
		Records:       records,
		CreatorActive: creatorActive,
		ReceiverCount: receiverCount,
	}
	return json.Marshal(payload)
}

// Restore replaces the whole gate state from a snapshot. A malformed payload
// is rejected before any live state is touched.
func (g *AndroidPendingIntentGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snap gateSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Format != snapshotFormat || snap.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	seenIDs := make(map[string]struct{}, len(snap.Records))
	for index := range snap.Records {
		rec := &snap.Records[index]
		if rec.ID == "" || rec.Creator.App == "" || rec.Creator.UID == 0 ||
			rec.Base.Component == "" || rec.Base.Package == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := seenIDs[rec.ID]; duplicate {
			return ErrBadSnapshot
		}
		seenIDs[rec.ID] = struct{}{}
		for _, field := range rec.AllowedFill {
			if field != FillFieldData && field != FillFieldCategory {
				return ErrBadSnapshot
			}
		}
		if !rec.Mutable && len(rec.AllowedFill) > 0 {
			return ErrBadSnapshot
		}
	}
	for key, value := range snap.ReceiverCount {
		if key == "" || value < 0 {
			return ErrBadSnapshot
		}
	}
	if snap.Stats.Records < 0 || snap.Stats.Unconsumed < 0 || snap.Stats.Consumed < 0 ||
		snap.Stats.Canceled < 0 || snap.Stats.Triggers < 0 || snap.Stats.Denied < 0 ||
		snap.Stats.FillRejected < 0 || snap.Stats.BudgetRejected < 0 ||
		snap.Stats.PermissionDenied < 0 || snap.Stats.CreatorBudgetDenied < 0 {
		return ErrBadSnapshot
	}

	newRecords := make(map[string]*recordEntry, len(snap.Records))
	newCreatorActive := make(map[string]int)
	for index := range snap.Records {
		rec := cloneRecord(snap.Records[index])
		newRecords[rec.ID] = &recordEntry{rec: rec}
		// Creator quota is rebuilt from authoritative record state so a
		// restored gate can never exceed the configured per-creator bound.
		if !rec.Consumed && !rec.Canceled {
			key := identityKey(rec.Creator)
			newCreatorActive[key]++
		}
	}
	newReceiverCount := make(map[string]int64, len(snap.ReceiverCount))
	for key, value := range snap.ReceiverCount {
		newReceiverCount[key] = value
	}

	g.mapMu.Lock()
	g.budgetMu.Lock()
	g.statsMu.Lock()
	g.cfg = snap.Config
	g.records = newRecords
	g.creatorActive = newCreatorActive
	g.receiverCount = newReceiverCount
	g.stats = snap.Stats
	g.statsMu.Unlock()
	g.budgetMu.Unlock()
	g.mapMu.Unlock()
	return nil
}
