package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"sync"
)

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

const (
	snapshotMagic = "GSB1\n"
	maxSealBatch  = 32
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

// scriptRecord is one stored script plus its subscriptions. epoch advances on
// every state change that can invalidate a prepared delivery.
type scriptRecord struct {
	script    Script
	subs      map[string]struct{}
	delivered int64
	epoch     uint64
}

// ticketRecord is one prepared delivery. scriptEpoch is intentionally not part
// of the public ticket: it lets a subscription change void the ticket even when
// the same type is removed and added again.
type ticketRecord struct {
	ticket      ConsumeTicket
	scriptEpoch uint64
	committed   bool
	aborted     bool
}

// ScriptEventBus arbitrates script loading, subscriptions, the append-only
// event log, per-script cursors, prepared deliveries and the sealed segment
// shared by the delivery, replay and seal paths.
type ScriptEventBus struct {
	cfg BusConfig

	mu           sync.Mutex
	generation   uint64
	revision     uint64
	sequence     uint64
	sealSeq      uint64
	scripts      map[string]*scriptRecord
	events       []EventRecord
	eventsByType map[string][]uint64
	tickets      map[string]*ticketRecord
	nextTicket   uint64
	stats        BusStats
}

// NewScriptEventBus builds a usable, empty bus with the given bounds. The bus
// starts at generation 1 and revision 0.
func NewScriptEventBus(cfg BusConfig) *ScriptEventBus {
	return &ScriptEventBus{
		cfg:          cfg,
		generation:   1,
		scripts:      make(map[string]*scriptRecord),
		eventsByType: make(map[string][]uint64),
		tickets:      make(map[string]*ticketRecord),
		stats:        BusStats{Generation: 1},
	}
}

func (b *ScriptEventBus) reject(err error) error {
	b.stats.Rejected++
	b.syncStats()
	return err
}

func (b *ScriptEventBus) syncStats() {
	b.stats.Events = len(b.events)
	b.stats.Sealed = int(b.sealSeq)
	b.stats.Publishes = int64(b.sequence)
	b.stats.Generation = b.generation
	b.stats.Revision = b.revision
}

func (b *ScriptEventBus) advanceRevision() {
	b.revision++
	b.syncStats()
}

func cloneSubscriptions(subs map[string]struct{}) []string {
	if len(subs) == 0 {
		return nil
	}
	out := make([]string, 0, len(subs))
	for eventType := range subs {
		out = append(out, eventType)
	}
	sort.Strings(out)
	return out
}

func (b *ScriptEventBus) scriptView(rec *scriptRecord) Script {
	out := rec.script
	out.Subscriptions = cloneSubscriptions(rec.subs)
	out.Revision = b.revision
	return out
}

func (b *ScriptEventBus) cursorView(rec *scriptRecord) CursorView {
	return CursorView{
		ScriptID:   rec.script.ScriptID,
		Cursor:     rec.script.Cursor,
		Delivered:  rec.delivered,
		Generation: rec.script.Generation,
		Revision:   b.revision,
	}
}

func (b *ScriptEventBus) nextEvent(eventType string, cursor uint64) (uint64, bool) {
	seqs := b.eventsByType[eventType]
	index := sort.Search(len(seqs), func(i int) bool {
		return seqs[i] > cursor
	})
	if index == len(seqs) {
		return 0, false
	}
	return seqs[index], true
}

func (b *ScriptEventBus) delivery(rec *scriptRecord, event EventRecord) Delivery {
	return Delivery{
		ScriptID:         rec.script.ScriptID,
		EventSeq:         event.Seq,
		EventType:        event.EventType,
		Payload:          event.Payload,
		Cursor:           event.Seq,
		ScriptGeneration: rec.script.Generation,
		Revision:         b.revision,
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
	return len(b.events) - int(b.sealSeq)
}

// Script reports one scripting subscriber. The returned subscription list is a
// detached copy.
func (b *ScriptEventBus) Script(scriptID string) (Script, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.scripts[scriptID]
	if !ok {
		return Script{}, false
	}
	return b.scriptView(rec), true
}

// Scripts reports every scripting subscriber in ascending identifier order,
// including unloaded records.
func (b *ScriptEventBus) Scripts() []Script {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.scripts) == 0 {
		return nil
	}
	out := make([]Script, 0, len(b.scripts))
	for _, rec := range b.scripts {
		out = append(out, b.scriptView(rec))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ScriptID < out[j].ScriptID
	})
	return out
}

// Subscriptions reports every event type one script subscribes to in ascending
// order.
func (b *ScriptEventBus) Subscriptions(scriptID string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.scripts[scriptID]
	if !ok {
		return nil
	}
	return cloneSubscriptions(rec.subs)
}

// Subscribers reports, in ascending script order, every loaded script that
// subscribes to one event type.
func (b *ScriptEventBus) Subscribers(eventType string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if eventType == "" {
		return nil
	}
	out := make([]string, 0)
	for scriptID, rec := range b.scripts {
		if !rec.script.Loaded {
			continue
		}
		if _, ok := rec.subs[eventType]; ok {
			out = append(out, scriptID)
		}
	}
	sort.Strings(out)
	return out
}

// Event reports one retained event by sequence number.
func (b *ScriptEventBus) Event(seq uint64) (EventRecord, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if seq == 0 || seq > uint64(len(b.events)) {
		return EventRecord{}, false
	}
	return b.events[seq-1], true
}

// Events reports every retained event in ascending sequence order, including
// sealed events.
func (b *ScriptEventBus) Events() []EventRecord {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.events) == 0 {
		return nil
	}
	return append([]EventRecord(nil), b.events...)
}

// Cursor reports the current delivery position of one loaded script. An unknown
// or unloaded script reports zero.
func (b *ScriptEventBus) Cursor(scriptID string) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.scripts[scriptID]
	if !ok || !rec.script.Loaded {
		return 0
	}
	return rec.script.Cursor
}

// ReadCursor reports the delivery position of one script. An unknown or
// unloaded script is reported as absent, even when it used to have a cursor.
func (b *ScriptEventBus) ReadCursor(scriptID string) (CursorView, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.scripts[scriptID]
	if !ok || !rec.script.Loaded {
		return CursorView{}, false
	}
	return b.cursorView(rec), true
}

// Pending reports how many events of one type are still ahead of one script
// cursor.
func (b *ScriptEventBus) Pending(scriptID, eventType string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if scriptID == "" || eventType == "" {
		return 0
	}
	rec, ok := b.scripts[scriptID]
	if !ok || !rec.script.Loaded {
		return 0
	}
	seqs := b.eventsByType[eventType]
	index := sort.Search(len(seqs), func(i int) bool {
		return seqs[i] > rec.script.Cursor
	})
	return len(seqs) - index
}

// Configure replaces the bounds without touching scripts, subscriptions, the
// event log or cursors. Every bound must be positive. MaxScripts and MaxEvents
// may become smaller than the current bus: existing records are preserved and
// only new loads and publishes are bounded. A successful configuration
// advances the generation and the revision.
func (b *ScriptEventBus) Configure(cfg BusConfig) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cfg.MaxScripts <= 0 || cfg.MaxSubscriptions <= 0 || cfg.MaxEvents <= 0 || cfg.SealBudget <= 0 {
		return b.reject(ErrInvalidArgument)
	}
	b.cfg = cfg
	b.generation++
	b.advanceRevision()
	return nil
}

// LoadScript loads one script record and gives it a fresh generation. The
// identifier must not be empty and the bus must stay within MaxScripts. A record
// that was unloaded may be loaded again and keeps its subscriptions and cursor.
// A record that is already loaded is rejected with ErrScriptExists. The errors
// are ErrInvalidArgument, ErrScriptExists and ErrScriptLimit. An accepted load
// advances the revision and leaves the cursor unchanged.
func (b *ScriptEventBus) LoadScript(scriptID string) (Script, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if scriptID == "" {
		return Script{}, b.reject(ErrInvalidArgument)
	}
	rec, exists := b.scripts[scriptID]
	if exists && rec.script.Loaded {
		return Script{}, b.reject(ErrScriptExists)
	}
	if b.stats.Scripts >= b.cfg.MaxScripts {
		return Script{}, b.reject(ErrScriptLimit)
	}
	if !exists {
		rec = &scriptRecord{
			script: Script{
				ScriptID:   scriptID,
				Generation: 1,
				Loaded:     true,
			},
			subs:  make(map[string]struct{}),
			epoch: 1,
		}
		b.scripts[scriptID] = rec
	} else {
		rec.script.Generation++
		rec.script.Loaded = true
		rec.epoch++
	}
	b.stats.Scripts++
	b.advanceRevision()
	return b.scriptView(rec), nil
}

// ReloadScript restarts one loaded script. The identifier must be loaded; an
// unknown script is rejected with ErrScriptUnknown and an unloaded one with
// ErrScriptUnloaded. Reloading keeps the cursor and subscriptions, advances the
// script generation, voids every open consume ticket of the script and advances
// the revision.
func (b *ScriptEventBus) ReloadScript(scriptID string) (Script, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if scriptID == "" {
		return Script{}, b.reject(ErrInvalidArgument)
	}
	rec, ok := b.scripts[scriptID]
	if !ok {
		return Script{}, b.reject(ErrScriptUnknown)
	}
	if !rec.script.Loaded {
		return Script{}, b.reject(ErrScriptUnloaded)
	}
	rec.script.Generation++
	rec.epoch++
	b.stats.Reloads++
	b.advanceRevision()
	return b.scriptView(rec), nil
}

// UnloadScript unloads one loaded script. The identifier must be loaded; the
// errors are ErrInvalidArgument, ErrScriptUnknown and ErrScriptUnloaded.
// Unloading keeps the record, its subscriptions and its cursor but voids every
// open consume ticket of the script, reports the cursor as absent and advances
// the revision.
func (b *ScriptEventBus) UnloadScript(scriptID string) (Script, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if scriptID == "" {
		return Script{}, b.reject(ErrInvalidArgument)
	}
	rec, ok := b.scripts[scriptID]
	if !ok {
		return Script{}, b.reject(ErrScriptUnknown)
	}
	if !rec.script.Loaded {
		return Script{}, b.reject(ErrScriptUnloaded)
	}
	rec.script.Loaded = false
	rec.epoch++
	b.stats.Scripts--
	b.stats.Unloads++
	b.advanceRevision()
	return b.scriptView(rec), nil
}

// Subscribe registers one event type for one loaded script. Both identifiers
// must not be empty, the script must be loaded, the type must not already be
// subscribed and the bus must stay within MaxSubscriptions. The errors are
// ErrInvalidArgument, ErrScriptUnknown, ErrScriptUnloaded, ErrSubscriptionExists
// and ErrSubscriptionLimit. An accepted subscription advances the revision.
func (b *ScriptEventBus) Subscribe(scriptID, eventType string) (Subscription, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if scriptID == "" || eventType == "" {
		return Subscription{}, b.reject(ErrInvalidArgument)
	}
	rec, ok := b.scripts[scriptID]
	if !ok {
		return Subscription{}, b.reject(ErrScriptUnknown)
	}
	if !rec.script.Loaded {
		return Subscription{}, b.reject(ErrScriptUnloaded)
	}
	if _, exists := rec.subs[eventType]; exists {
		return Subscription{}, b.reject(ErrSubscriptionExists)
	}
	if b.stats.Subscriptions >= b.cfg.MaxSubscriptions {
		return Subscription{}, b.reject(ErrSubscriptionLimit)
	}
	rec.subs[eventType] = struct{}{}
	rec.epoch++
	b.stats.Subscriptions++
	b.advanceRevision()
	return Subscription{
		ScriptID:   scriptID,
		EventType:  eventType,
		Generation: rec.script.Generation,
	}, nil
}

// Unsubscribe removes one event type from one loaded script. Both identifiers
// must not be empty, the script must be loaded and the type must be subscribed.
// The errors are ErrInvalidArgument, ErrScriptUnknown, ErrScriptUnloaded and
// ErrSubscriptionUnknown. An accepted removal advances the revision.
func (b *ScriptEventBus) Unsubscribe(scriptID, eventType string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if scriptID == "" || eventType == "" {
		return b.reject(ErrInvalidArgument)
	}
	rec, ok := b.scripts[scriptID]
	if !ok {
		return b.reject(ErrScriptUnknown)
	}
	if !rec.script.Loaded {
		return b.reject(ErrScriptUnloaded)
	}
	if _, exists := rec.subs[eventType]; !exists {
		return b.reject(ErrSubscriptionUnknown)
	}
	delete(rec.subs, eventType)
	rec.epoch++
	b.stats.Subscriptions--
	b.advanceRevision()
	return nil
}

// Publish appends one event to the log. The event type must not be empty and
// the log must stay within MaxEvents. The errors are ErrInvalidArgument and
// ErrEventLimit. An accepted publish assigns the next sequence number, advances
// the revision and leaves every cursor and script generation unchanged.
func (b *ScriptEventBus) Publish(eventType, payload string) (EventRecord, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if eventType == "" {
		return EventRecord{}, b.reject(ErrInvalidArgument)
	}
	if len(b.events) >= b.cfg.MaxEvents {
		return EventRecord{}, b.reject(ErrEventLimit)
	}
	seq := b.sequence + 1
	b.sequence = seq
	b.revision++
	event := EventRecord{
		Seq:       seq,
		EventType: eventType,
		Payload:   payload,
		Revision:  b.revision,
	}
	b.events = append(b.events, event)
	b.eventsByType[eventType] = append(b.eventsByType[eventType], seq)
	b.syncStats()
	return event, nil
}

// BeginConsume prepares one delivery for one loaded script. The script must be
// loaded and subscribed, and the log must hold a matching event after the
// cursor. The errors are ErrInvalidArgument, ErrScriptUnknown,
// ErrScriptUnloaded, ErrSubscriptionUnknown and ErrNoEvent. The ticket records
// the script generation, the sealed point and the event sequence. Staging
// changes neither the cursor, the counters, the revision nor the generation.
func (b *ScriptEventBus) BeginConsume(scriptID, eventType string) (ConsumeTicket, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if scriptID == "" || eventType == "" {
		return ConsumeTicket{}, b.reject(ErrInvalidArgument)
	}
	rec, ok := b.scripts[scriptID]
	if !ok {
		return ConsumeTicket{}, b.reject(ErrScriptUnknown)
	}
	if !rec.script.Loaded {
		return ConsumeTicket{}, b.reject(ErrScriptUnloaded)
	}
	if _, subscribed := rec.subs[eventType]; !subscribed {
		return ConsumeTicket{}, b.reject(ErrSubscriptionUnknown)
	}
	eventSeq, ok := b.nextEvent(eventType, rec.script.Cursor)
	if !ok {
		return ConsumeTicket{}, b.reject(ErrNoEvent)
	}
	ticketID := strconv.FormatUint(b.nextTicket, 10)
	b.nextTicket++
	ticket := ConsumeTicket{
		TicketID:         ticketID,
		ScriptID:         scriptID,
		EventType:        eventType,
		EventSeq:         eventSeq,
		ScriptGeneration: rec.script.Generation,
		SealSeq:          b.sealSeq,
		Revision:         b.revision,
	}
	b.tickets[ticketID] = &ticketRecord{
		ticket:      ticket,
		scriptEpoch: rec.epoch,
	}
	return ticket, nil
}

func ticketEqual(a, c ConsumeTicket) bool {
	return a.TicketID == c.TicketID &&
		a.ScriptID == c.ScriptID &&
		a.EventType == c.EventType &&
		a.EventSeq == c.EventSeq &&
		a.ScriptGeneration == c.ScriptGeneration &&
		a.SealSeq == c.SealSeq &&
		a.Revision == c.Revision
}

// CommitConsume applies one prepared delivery atomically. The ticket must be
// known, must still be open and must still match the bus: the script must be
// loaded, must still carry the recorded generation and sealed point and must
// still subscribe to the event type, and the event must still lie ahead of the
// cursor. A ticket that no longer matches is rejected with ErrTicketVoid and
// changes nothing. An accepted delivery advances the cursor once and the
// revision once.
func (b *ScriptEventBus) CommitConsume(ticket ConsumeTicket) (Delivery, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.tickets[ticket.TicketID]
	if !ok || ticket.TicketID == "" {
		return Delivery{}, b.reject(ErrTicketUnknown)
	}
	if record.committed || record.aborted {
		return Delivery{}, b.reject(ErrTicketUsed)
	}
	if !ticketEqual(record.ticket, ticket) {
		return Delivery{}, b.reject(ErrTicketVoid)
	}
	rec, ok := b.scripts[ticket.ScriptID]
	if !ok || !rec.script.Loaded {
		return Delivery{}, b.reject(ErrTicketVoid)
	}
	if rec.script.Generation != ticket.ScriptGeneration ||
		rec.epoch != record.scriptEpoch ||
		b.sealSeq != ticket.SealSeq {
		return Delivery{}, b.reject(ErrTicketVoid)
	}
	if _, subscribed := rec.subs[ticket.EventType]; !subscribed {
		return Delivery{}, b.reject(ErrTicketVoid)
	}
	if ticket.EventSeq == 0 || ticket.EventSeq > b.sequence || ticket.EventSeq <= rec.script.Cursor {
		return Delivery{}, b.reject(ErrTicketVoid)
	}
	event := b.events[ticket.EventSeq-1]
	if event.EventType != ticket.EventType {
		return Delivery{}, b.reject(ErrTicketVoid)
	}
	record.committed = true
	rec.script.Cursor = event.Seq
	rec.delivered++
	b.stats.Deliveries++
	b.advanceRevision()
	return b.delivery(rec, event), nil
}

// AbortConsume drops one prepared delivery without touching the bus. An unknown
// ticket is rejected with ErrTicketUnknown and a ticket that was already
// committed or aborted with ErrTicketUsed.
func (b *ScriptEventBus) AbortConsume(ticket ConsumeTicket) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.tickets[ticket.TicketID]
	if !ok || ticket.TicketID == "" {
		return b.reject(ErrTicketUnknown)
	}
	if record.committed || record.aborted {
		return b.reject(ErrTicketUsed)
	}
	if !ticketEqual(record.ticket, ticket) {
		return b.reject(ErrTicketVoid)
	}
	record.aborted = true
	return nil
}

// Consume delivers the next matching event to one loaded script in a single
// step. It has the same checks and effects as preparing and immediately
// committing one delivery. The errors are the errors of BeginConsume.
func (b *ScriptEventBus) Consume(scriptID, eventType string) (Delivery, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if scriptID == "" || eventType == "" {
		return Delivery{}, b.reject(ErrInvalidArgument)
	}
	rec, ok := b.scripts[scriptID]
	if !ok {
		return Delivery{}, b.reject(ErrScriptUnknown)
	}
	if !rec.script.Loaded {
		return Delivery{}, b.reject(ErrScriptUnloaded)
	}
	if _, subscribed := rec.subs[eventType]; !subscribed {
		return Delivery{}, b.reject(ErrSubscriptionUnknown)
	}
	eventSeq, ok := b.nextEvent(eventType, rec.script.Cursor)
	if !ok {
		return Delivery{}, b.reject(ErrNoEvent)
	}
	event := b.events[eventSeq-1]
	rec.script.Cursor = event.Seq
	rec.delivered++
	b.stats.Deliveries++
	b.advanceRevision()
	return b.delivery(rec, event), nil
}

// AdvanceCursor moves one loaded script cursor forward. The script must be
// loaded; the target may not be behind the cursor (ErrCursorBack), may not be
// past the log tail (ErrCursorAhead) and, while the cursor sits before the
// sealed point, may not cross it (ErrSealBarrier). Moving to the current
// position is accepted without a revision change; moving forward advances the
// revision.
func (b *ScriptEventBus) AdvanceCursor(scriptID string, seq uint64) (CursorView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if scriptID == "" {
		return CursorView{}, b.reject(ErrInvalidArgument)
	}
	rec, ok := b.scripts[scriptID]
	if !ok {
		return CursorView{}, b.reject(ErrScriptUnknown)
	}
	if !rec.script.Loaded {
		return CursorView{}, b.reject(ErrScriptUnloaded)
	}
	if seq < rec.script.Cursor {
		return CursorView{}, b.reject(ErrCursorBack)
	}
	if seq > b.sequence {
		return CursorView{}, b.reject(ErrCursorAhead)
	}
	if rec.script.Cursor < b.sealSeq && seq > b.sealSeq {
		return CursorView{}, b.reject(ErrSealBarrier)
	}
	if seq > rec.script.Cursor {
		rec.script.Cursor = seq
		b.advanceRevision()
	}
	return b.cursorView(rec), nil
}

func (b *ScriptEventBus) replayEvents(rec *scriptRecord) []Delivery {
	if len(rec.subs) == 0 {
		return nil
	}
	if len(rec.subs) == 1 {
		for eventType := range rec.subs {
			seqs := b.eventsByType[eventType]
			start := sort.Search(len(seqs), func(i int) bool {
				return seqs[i] > rec.script.Cursor
			})
			if start == len(seqs) {
				return nil
			}
			out := make([]Delivery, len(seqs)-start)
			for i, seq := range seqs[start:] {
				out[i] = b.delivery(rec, b.events[seq-1])
			}
			return out
		}
	}

	// Multiple subscription types are merged by walking the already ordered log.
	// This keeps ordering deterministic without constructing a per-call heap.
	out := make([]Delivery, 0)
	for index := rec.script.Cursor; index < b.sequence; index++ {
		event := b.events[index]
		if _, subscribed := rec.subs[event.EventType]; subscribed {
			out = append(out, b.delivery(rec, event))
		}
	}
	return out
}

// Replay reports every event of a subscribed type that is still ahead of one
// loaded script cursor, in ascending sequence order. The returned events are a
// detached copy. Replaying changes neither the cursor nor the revision.
func (b *ScriptEventBus) Replay(scriptID string) (ReplayReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if scriptID == "" {
		return ReplayReport{}, b.reject(ErrInvalidArgument)
	}
	rec, ok := b.scripts[scriptID]
	if !ok {
		return ReplayReport{}, b.reject(ErrScriptUnknown)
	}
	if !rec.script.Loaded {
		return ReplayReport{}, b.reject(ErrScriptUnloaded)
	}
	return ReplayReport{
		ScriptID:   scriptID,
		Events:     b.replayEvents(rec),
		From:       rec.script.Cursor,
		To:         b.sequence,
		Generation: rec.script.Generation,
		Revision:   b.revision,
	}, nil
}

// Seal marks at most SealBudget retained events, continuing after the previous
// sealed point, as sealed. It reports how many events it examined, how many it
// sealed, how many remain, how much of the budget was left and the sealed
// point. Sealing advances the revision and leaves the generation unchanged.
func (b *ScriptEventBus) Seal() (SealReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	budget := b.cfg.SealBudget
	// A pass may not consume more than half of the current log. This keeps the
	// sealed frontier moving in bounded steps even when the configured budget is
	// larger than a small log. The hard batch cap is independent of the
	// configured budget so BudgetLeft continues to describe the configured value.
	passLimit := (len(b.events) + 1) / 2
	if passLimit > budget {
		passLimit = budget
	}
	if passLimit > maxSealBatch {
		passLimit = maxSealBatch
	}
	remaining := len(b.events) - int(b.sealSeq)
	examined := passLimit
	if examined > remaining {
		examined = remaining
	}
	if examined > 0 {
		for index := int(b.sealSeq); index < int(b.sealSeq)+examined; index++ {
			b.events[index].Sealed = true
		}
		b.sealSeq += uint64(examined)
		b.stats.Seals++
		b.stats.Sealed += examined
		b.advanceRevision()
	}
	return SealReport{
		Examined:   examined,
		Sealed:     examined,
		Remaining:  len(b.events) - int(b.sealSeq),
		BudgetLeft: budget - examined,
		SealSeq:    b.sealSeq,
		Generation: b.generation,
		Revision:   b.revision,
	}, nil
}

type snapshotScript struct {
	ScriptID      string
	Generation    uint64
	Loaded        bool
	Cursor        uint64
	Delivered     int64
	Epoch         uint64
	Subscriptions []string
}

type snapshotData struct {
	Config     BusConfig
	Generation uint64
	Revision   uint64
	Sequence   uint64
	SealSeq    uint64
	NextTicket uint64
	Scripts    []snapshotScript
	Events     []EventRecord
	Stats      BusStats
}

// Snapshot exports the bus as opaque bytes. The payload carries the bounds, the
// bus generation, the revision, every script record, every subscription, the
// event log, every cursor, the sealed point and the operation counters.
func (b *ScriptEventBus) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	scripts := make([]snapshotScript, 0, len(b.scripts))
	for _, rec := range b.scripts {
		scripts = append(scripts, snapshotScript{
			ScriptID:      rec.script.ScriptID,
			Generation:    rec.script.Generation,
			Loaded:        rec.script.Loaded,
			Cursor:        rec.script.Cursor,
			Delivered:     rec.delivered,
			Epoch:         rec.epoch,
			Subscriptions: cloneSubscriptions(rec.subs),
		})
	}
	sort.Slice(scripts, func(i, j int) bool {
		return scripts[i].ScriptID < scripts[j].ScriptID
	})
	payload := snapshotData{
		Config:     b.cfg,
		Generation: b.generation,
		Revision:   b.revision,
		Sequence:   b.sequence,
		SealSeq:    b.sealSeq,
		NextTicket: b.nextTicket,
		Scripts:    scripts,
		Events:     append([]EventRecord(nil), b.events...),
		Stats:      b.stats,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	payloadStart := len(snapshotMagic) + sha256.Size
	data := make([]byte, payloadStart+len(encoded))
	copy(data, snapshotMagic)
	digest := sha256.Sum256(encoded)
	copy(data[len(snapshotMagic):payloadStart], digest[:])
	copy(data[payloadStart:], encoded)
	return data, nil
}

func validConfig(cfg BusConfig) bool {
	return cfg.MaxScripts > 0 && cfg.MaxSubscriptions > 0 && cfg.MaxEvents > 0 && cfg.SealBudget > 0
}

func validateSnapshot(payload snapshotData) error {
	if !validConfig(payload.Config) || payload.Generation == 0 {
		return ErrBadSnapshot
	}
	if payload.Sequence != uint64(len(payload.Events)) {
		return ErrBadSnapshot
	}
	if payload.SealSeq > payload.Sequence {
		return ErrBadSnapshot
	}
	if payload.Stats.Generation != payload.Generation ||
		payload.Stats.Revision != payload.Revision ||
		payload.Stats.Events != len(payload.Events) ||
		payload.Stats.Sealed != int(payload.SealSeq) ||
		payload.Stats.Publishes != int64(payload.Sequence) {
		return ErrBadSnapshot
	}
	if payload.Stats.Scripts < 0 ||
		payload.Stats.Subscriptions < 0 ||
		payload.Stats.Events < 0 ||
		payload.Stats.Sealed < 0 ||
		payload.Stats.Publishes < 0 ||
		payload.Stats.Deliveries < 0 ||
		payload.Stats.Reloads < 0 ||
		payload.Stats.Unloads < 0 ||
		payload.Stats.Seals < 0 ||
		payload.Stats.Rejected < 0 ||
		payload.Stats.Seals > int64(payload.Stats.Sealed) {
		return ErrBadSnapshot
	}

	for index, event := range payload.Events {
		if event.Seq != uint64(index+1) || event.EventType == "" {
			return ErrBadSnapshot
		}
		if event.Revision == 0 || event.Revision > payload.Revision {
			return ErrBadSnapshot
		}
		if event.Sealed != (uint64(index) < payload.SealSeq) {
			return ErrBadSnapshot
		}
	}

	loadedScripts := 0
	subscriptions := 0
	var deliveries int64
	seenScripts := make(map[string]struct{}, len(payload.Scripts))
	for _, stored := range payload.Scripts {
		if stored.ScriptID == "" || stored.Generation == 0 || stored.Epoch == 0 || stored.Cursor > payload.Sequence {
			return ErrBadSnapshot
		}
		if _, duplicate := seenScripts[stored.ScriptID]; duplicate {
			return ErrBadSnapshot
		}
		seenScripts[stored.ScriptID] = struct{}{}
		if stored.Loaded {
			loadedScripts++
		}
		if stored.Delivered < 0 || stored.Delivered > payload.Stats.Deliveries-deliveries {
			return ErrBadSnapshot
		}
		deliveries += stored.Delivered
		seenSubscriptions := make(map[string]struct{}, len(stored.Subscriptions))
		for _, eventType := range stored.Subscriptions {
			if eventType == "" {
				return ErrBadSnapshot
			}
			if _, duplicate := seenSubscriptions[eventType]; duplicate {
				return ErrBadSnapshot
			}
			seenSubscriptions[eventType] = struct{}{}
			subscriptions++
		}
	}
	if loadedScripts != payload.Stats.Scripts ||
		subscriptions != payload.Stats.Subscriptions ||
		deliveries != payload.Stats.Deliveries {
		return ErrBadSnapshot
	}
	return nil
}

// Restore replaces the whole bus state with one snapshot atomically. Open
// consume tickets are dropped, the event log and every cursor are restored as
// recorded and the replay view is rebuilt from the restored log. A malformed
// payload is rejected with ErrBadSnapshot and leaves the current state
// untouched.
func (b *ScriptEventBus) Restore(data []byte) error {
	payloadStart := len(snapshotMagic) + sha256.Size
	if len(data) < payloadStart || !bytes.HasPrefix(data, []byte(snapshotMagic)) {
		return ErrBadSnapshot
	}
	encoded := data[payloadStart:]
	expected := sha256.Sum256(encoded)
	if !bytes.Equal(data[len(snapshotMagic):payloadStart], expected[:]) {
		return ErrBadSnapshot
	}
	var payload snapshotData
	if err := json.Unmarshal(encoded, &payload); err != nil {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(payload); err != nil {
		return err
	}

	scripts := make(map[string]*scriptRecord, len(payload.Scripts))
	for _, stored := range payload.Scripts {
		subs := make(map[string]struct{}, len(stored.Subscriptions))
		for _, eventType := range stored.Subscriptions {
			subs[eventType] = struct{}{}
		}
		scripts[stored.ScriptID] = &scriptRecord{
			script: Script{
				ScriptID:   stored.ScriptID,
				Generation: stored.Generation,
				Loaded:     stored.Loaded,
				Cursor:     stored.Cursor,
			},
			subs:      subs,
			delivered: stored.Delivered,
			epoch:     stored.Epoch,
		}
	}
	events := append([]EventRecord(nil), payload.Events...)
	eventsByType := make(map[string][]uint64)
	for _, event := range events {
		eventsByType[event.EventType] = append(eventsByType[event.EventType], event.Seq)
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = payload.Config
	b.generation = payload.Generation
	b.revision = payload.Revision
	b.sequence = payload.Sequence
	b.sealSeq = payload.SealSeq
	b.scripts = scripts
	b.events = events
	b.eventsByType = eventsByType
	b.tickets = make(map[string]*ticketRecord)
	b.nextTicket = payload.NextTicket
	b.stats = payload.Stats
	b.syncStats()
	return nil
}
