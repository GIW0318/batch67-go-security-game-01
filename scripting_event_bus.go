package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the scripting event bus.
var (
	ErrInvalidArgument     = errors.New("invalid argument")
	ErrScriptUnknown       = errors.New("script is not loaded")
	ErrScriptExists        = errors.New("script is already loaded")
	ErrScriptUnloaded      = errors.New("script is unloaded")
	ErrScriptLimit         = errors.New("script capacity reached")
	ErrSubscriptionExists  = errors.New("script already subscribes to that event type")
	ErrSubscriptionUnknown = errors.New("script does not subscribe to that event type")
	ErrSubscriptionLimit   = errors.New("subscription capacity reached")
	ErrEventLimit          = errors.New("event log capacity reached")
	ErrNoEvent             = errors.New("no matching event after the cursor")
	ErrTicketUnknown       = errors.New("consume ticket is not known")
	ErrTicketUsed          = errors.New("consume ticket was already closed")
	ErrTicketVoid          = errors.New("consume ticket no longer matches the bus")
	ErrCursorBack          = errors.New("the cursor may not move backwards")
	ErrCursorAhead         = errors.New("the cursor is past the log tail")
	ErrSealBarrier         = errors.New("the cursor may not cross the sealed point")
	ErrBadSnapshot         = errors.New("malformed snapshot")
)

// BusConfig bounds one event bus. MaxScripts counts loaded scripts and
// MaxEvents counts retained events; both may become smaller than the current
// bus after a configuration change. Existing records are never dropped by a
// configuration or by a restore.
type BusConfig struct {
	MaxScripts       int // scripts that may be loaded at once
	MaxSubscriptions int // subscriptions the bus may hold
	MaxEvents        int // events the log may retain
	SealBudget       int // events one seal pass may inspect
}

// Script reports one scripting subscriber. Subscriptions is ascending and is a
// detached copy. Generation advances on every reload.
type Script struct {
	ScriptID      string
	Generation    uint64
	Loaded        bool
	Cursor        uint64
	Subscriptions []string
	Revision      uint64
}

// Subscription reports one script subscription.
type Subscription struct {
	ScriptID   string
	EventType  string
	Generation uint64
}

// EventRecord reports one appended event.
type EventRecord struct {
	Seq       uint64
	EventType string
	Payload   string
	Sealed    bool
	Revision  uint64
}

// CursorView reports the delivery position of one loaded script.
type CursorView struct {
	ScriptID   string
	Cursor     uint64
	Delivered  int64
	Generation uint64
	Revision   uint64
}

// ConsumeTicket identifies one prepared delivery. It is an opaque handle:
// staging a delivery changes neither the cursor nor the counters.
type ConsumeTicket struct {
	TicketID         string
	ScriptID         string
	EventType        string
	EventSeq         uint64
	ScriptGeneration uint64
	SealSeq          uint64
	Revision         uint64
}

// Delivery reports one accepted delivery.
type Delivery struct {
	ScriptID         string
	EventSeq         uint64
	EventType        string
	Payload          string
	Cursor           uint64
	ScriptGeneration uint64
	Revision         uint64
}

// ReplayReport reports the events still ahead of one script cursor.
type ReplayReport struct {
	ScriptID   string
	Events     []Delivery
	From       uint64
	To         uint64
	Generation uint64
	Revision   uint64
}

// SealReport is the outcome of one bounded seal pass.
type SealReport struct {
	Examined   int // events inspected in this pass
	Sealed     int // events marked sealed in this pass
	Remaining  int // events still waiting for a seal
	BudgetLeft int // events the pass was allowed to inspect but did not
	SealSeq    uint64
	Generation uint64
	Revision   uint64
}

// BusStats counts the activity of one event bus.
type BusStats struct {
	Scripts       int
	Subscriptions int
	Events        int
	Sealed        int
	Publishes     int64
	Deliveries    int64
	Reloads       int64
	Unloads       int64
	Seals         int64
	Rejected      int64
	Generation    uint64
	Revision      uint64
}

// scriptRecord is one stored script plus its subscriptions.
type scriptRecord struct {
	script Script
	subs   map[string]struct{}
}

// ticketRecord is one prepared delivery.
type ticketRecord struct {
	ticket    ConsumeTicket
	committed bool
	aborted   bool
}

// ScriptEventBus arbitrates script loading, subscriptions, the append-only
// event log, per-script cursors, prepared deliveries and the sealed segment
// shared by the delivery, replay and seal paths.
type ScriptEventBus struct {
	cfg BusConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	head       uint64
	sealSeq    uint64
	scripts    map[string]*scriptRecord
	events     []EventRecord
	tickets    map[string]*ticketRecord
	cursors    map[string]uint64
	delivered  map[string]int64
	stats      BusStats
}

// NewScriptEventBus builds a usable, empty bus with the given bounds. The bus
// starts at generation 1 and revision 0.
func NewScriptEventBus(cfg BusConfig) *ScriptEventBus {
	return &ScriptEventBus{
		cfg:        cfg,
		generation: 1,
		scripts:    make(map[string]*scriptRecord),
		tickets:    make(map[string]*ticketRecord),
		cursors:    make(map[string]uint64),
		delivered:  make(map[string]int64),
		stats:      BusStats{Generation: 1},
	}
}

// Config returns the bounds the bus was built with.
func (b *ScriptEventBus) Config() BusConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Generation reports the current bus generation. It advances on every accepted
// configuration.
func (b *ScriptEventBus) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Revision reports the current revision of the bus. It advances on every
// accepted mutation.
func (b *ScriptEventBus) Revision() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision
}

// Stats returns the counters of the bus.
func (b *ScriptEventBus) Stats() BusStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats
}

// SealPending reports how many events are still waiting for a seal pass.
func (b *ScriptEventBus) SealPending() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return 0
}

// Script reports one scripting subscriber. The returned subscription list is a
// detached copy.
func (b *ScriptEventBus) Script(scriptID string) (Script, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Script{}, false
}

// Scripts reports every scripting subscriber in ascending identifier order,
// including unloaded records.
func (b *ScriptEventBus) Scripts() []Script {
	b.mu.Lock()
	defer b.mu.Unlock()
	return nil
}

// Subscriptions reports every event type one script subscribes to in ascending
// order.
func (b *ScriptEventBus) Subscriptions(scriptID string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return nil
}

// Subscribers reports, in ascending script order, every loaded script that
// subscribes to one event type.
func (b *ScriptEventBus) Subscribers(eventType string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return nil
}

// Event reports one retained event by sequence number.
func (b *ScriptEventBus) Event(seq uint64) (EventRecord, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return EventRecord{}, false
}

// Events reports every retained event in ascending sequence order, including
// sealed events.
func (b *ScriptEventBus) Events() []EventRecord {
	b.mu.Lock()
	defer b.mu.Unlock()
	return nil
}

// Cursor reports the current delivery position of one loaded script. An unknown
// or unloaded script reports zero.
func (b *ScriptEventBus) Cursor(scriptID string) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return 0
}

// ReadCursor reports the delivery position of one script. An unknown or
// unloaded script is reported as absent, even when it used to have a cursor.
func (b *ScriptEventBus) ReadCursor(scriptID string) (CursorView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return CursorView{}, false
}

// Pending reports how many events of one type are still ahead of one script
// cursor.
func (b *ScriptEventBus) Pending(scriptID, eventType string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return 0
}

// Configure replaces the bounds without touching scripts, subscriptions, the
// event log or cursors. Every bound must be positive. MaxScripts and MaxEvents
// may become smaller than the current bus: existing records are preserved and
// only new loads and publishes are bounded. A successful configuration
// advances the generation and the revision.
func (b *ScriptEventBus) Configure(cfg BusConfig) error {
	return errNotImplemented
}

// LoadScript loads one script record and gives it a fresh generation. The
// identifier must not be empty and the bus must stay within MaxScripts. A record
// that was unloaded may be loaded again and keeps its subscriptions and cursor.
// A record that is already loaded is rejected with ErrScriptExists. The errors
// are ErrInvalidArgument, ErrScriptExists and ErrScriptLimit. An accepted load
// advances the revision and leaves the cursor unchanged.
func (b *ScriptEventBus) LoadScript(scriptID string) (Script, error) {
	return Script{}, errNotImplemented
}

// ReloadScript restarts one loaded script. The identifier must be loaded; an
// unknown script is rejected with ErrScriptUnknown and an unloaded one with
// ErrScriptUnloaded. Reloading keeps the cursor and subscriptions, advances the
// script generation, voids every open consume ticket of the script and advances
// the revision.
func (b *ScriptEventBus) ReloadScript(scriptID string) (Script, error) {
	return Script{}, errNotImplemented
}

// UnloadScript unloads one loaded script. The identifier must be loaded; the
// errors are ErrInvalidArgument, ErrScriptUnknown and ErrScriptUnloaded.
// Unloading keeps the record, its subscriptions and its cursor but voids every
// open consume ticket of the script, reports the cursor as absent and advances
// the revision.
func (b *ScriptEventBus) UnloadScript(scriptID string) (Script, error) {
	return Script{}, errNotImplemented
}

// Subscribe registers one event type for one loaded script. Both identifiers
// must not be empty, the script must be loaded, the type must not already be
// subscribed and the bus must stay within MaxSubscriptions. The errors are
// ErrInvalidArgument, ErrScriptUnknown, ErrScriptUnloaded, ErrSubscriptionExists
// and ErrSubscriptionLimit. An accepted subscription advances the revision.
func (b *ScriptEventBus) Subscribe(scriptID, eventType string) (Subscription, error) {
	return Subscription{}, errNotImplemented
}

// Unsubscribe removes one event type from one loaded script. Both identifiers
// must not be empty, the script must be loaded and the type must be subscribed.
// The errors are ErrInvalidArgument, ErrScriptUnknown, ErrScriptUnloaded and
// ErrSubscriptionUnknown. An accepted removal advances the revision.
func (b *ScriptEventBus) Unsubscribe(scriptID, eventType string) error {
	return errNotImplemented
}

// Publish appends one event to the log. The event type must not be empty and
// the log must stay within MaxEvents. The errors are ErrInvalidArgument and
// ErrEventLimit. An accepted publish assigns the next sequence number, advances
// the revision and leaves every cursor and script generation unchanged.
func (b *ScriptEventBus) Publish(eventType, payload string) (EventRecord, error) {
	return EventRecord{}, errNotImplemented
}

// BeginConsume prepares one delivery for one loaded script. The script must be
// loaded and subscribed, and the log must hold a matching event after the
// cursor. The errors are ErrInvalidArgument, ErrScriptUnknown,
// ErrScriptUnloaded, ErrSubscriptionUnknown and ErrNoEvent. The ticket records
// the script generation, the sealed point and the event sequence. Staging
// changes neither the cursor, the counters, the revision nor the generation.
func (b *ScriptEventBus) BeginConsume(scriptID, eventType string) (ConsumeTicket, error) {
	return ConsumeTicket{}, errNotImplemented
}

// CommitConsume applies one prepared delivery atomically. The ticket must be
// known, must still be open and must still match the bus: the script must be
// loaded, must still carry the recorded generation and sealed point and must
// still subscribe to the event type, and the event must still lie ahead of the
// cursor. A ticket that no longer matches is rejected with ErrTicketVoid and
// changes nothing. An accepted delivery advances the cursor once and the
// revision once.
func (b *ScriptEventBus) CommitConsume(ticket ConsumeTicket) (Delivery, error) {
	return Delivery{}, errNotImplemented
}

// AbortConsume drops one prepared delivery without touching the bus. An unknown
// ticket is rejected with ErrTicketUnknown and a ticket that was already
// committed or aborted with ErrTicketUsed.
func (b *ScriptEventBus) AbortConsume(ticket ConsumeTicket) error {
	return errNotImplemented
}

// Consume delivers the next matching event to one loaded script in a single
// step. It has the same checks and effects as preparing and immediately
// committing one delivery. The errors are the errors of BeginConsume.
func (b *ScriptEventBus) Consume(scriptID, eventType string) (Delivery, error) {
	return Delivery{}, errNotImplemented
}

// AdvanceCursor moves one loaded script cursor forward. The script must be
// loaded; the target may not be behind the cursor (ErrCursorBack), may not be
// past the log tail (ErrCursorAhead) and, while the cursor sits before the
// sealed point, may not cross it (ErrSealBarrier). Moving to the current
// position is accepted without a revision change; moving forward advances the
// revision.
func (b *ScriptEventBus) AdvanceCursor(scriptID string, seq uint64) (CursorView, error) {
	return CursorView{}, errNotImplemented
}

// Replay reports every event of a subscribed type that is still ahead of one
// loaded script cursor, in ascending sequence order. The returned events are a
// detached copy. Replaying changes neither the cursor nor the revision.
func (b *ScriptEventBus) Replay(scriptID string) (ReplayReport, error) {
	return ReplayReport{}, errNotImplemented
}

// Seal marks at most SealBudget retained events, continuing after the previous
// sealed point, as sealed. It reports how many events it examined, how many it
// sealed, how many remain, how much of the budget was left and the sealed
// point. Sealing advances the revision and leaves the generation unchanged.
func (b *ScriptEventBus) Seal() (SealReport, error) {
	return SealReport{}, errNotImplemented
}

// Snapshot exports the bus as opaque bytes. The payload carries the bounds, the
// bus generation, the revision, every script record, every subscription, the
// event log, every cursor, the sealed point and the operation counters.
func (b *ScriptEventBus) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole bus state with one snapshot atomically. Open
// consume tickets are dropped, the event log and every cursor are restored as
// recorded and the replay view is rebuilt from the restored log. A malformed
// payload is rejected with ErrBadSnapshot and leaves the current state
// untouched.
func (b *ScriptEventBus) Restore(data []byte) error {
	return errNotImplemented
}
