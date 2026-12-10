package task

import (
	"encoding/json"
	"errors"
	"hash/fnv"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the outbox relay.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrDuplicateEvent  = errors.New("event identifier was already emitted")
	ErrEventLimit      = errors.New("outbox capacity reached")
	ErrEventMissing    = errors.New("event sequence is not known")
	ErrCursorOrder     = errors.New("relay cursor must not move backwards")
	ErrStaleEpoch      = errors.New("cursor epoch is no longer current")
	ErrStaleSnapshot   = errors.New("snapshot generation is older than the live relay")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

const (
	snapshotMagic        = "gsb/batch67-go-infra-outbox-relay-cursor"
	snapshotVersion      = 1
	sweepPassRecordLimit = 32
)

// RelayConfig bounds one outbox relay. BatchSize is the number of events one
// relay pass may publish; MaxEvents counts the events the outbox may retain;
// RetainWindow is how many delivered events stay behind the cursor;
// SweepBudget is how many delivered events one sweep pass may drop.
type RelayConfig struct {
	BatchSize    int
	MaxEvents    int
	RetainWindow uint64
	SweepBudget  int
}

// EventInfo is the visible state of one outbox event.
type EventInfo struct {
	EventID    string
	Sequence   uint64
	Payload    string
	Generation uint64
}

// EmitReceipt is the outcome of one accepted emit.
type EmitReceipt struct {
	EventID    string
	Sequence   uint64
	Pending    int
	Generation uint64
}

// RelayReport is the outcome of one relay pass.
type RelayReport struct {
	From       uint64
	To         uint64
	Relayed    int
	Remaining  int
	Cursor     uint64
	Generation uint64
}

// CursorView is the visible state of the relay cursor.
type CursorView struct {
	Cursor     uint64
	Pending    int
	Delivered  int
	Epoch      uint64
	Generation uint64
}

// SweepReport is the outcome of one bounded sweep over delivered events.
type SweepReport struct {
	Examined   int
	Dropped    int
	Retained   int
	BudgetLeft int
	Cursor     uint64
	Epoch      uint64
	Generation uint64
}

// RelayStats counts the activity of one relay.
type RelayStats struct {
	Emitted    int64
	Relayed    int64
	Sweeps     int64
	Dropped    int64
	Rejected   int64
	Pending    int
	Delivered  int
	Cursor     uint64
	Generation uint64
	Epoch      uint64
}

// RelayAudit reconciles the cursor with the delivered set.
type RelayAudit struct {
	Pending    int
	Delivered  int
	Retained   int
	Cursor     uint64
	Consistent bool
	Generation uint64
	Epoch      uint64
}

// relayEvent is one stored event plus its delivery flag.
type relayEvent struct {
	info      EventInfo
	delivered bool
}

// OutboxRelay arbitrates the outbox events, the relay cursor and the
// delivered set of a transactional outbox.
type OutboxRelay struct {
	cfg RelayConfig

	mu         sync.Mutex
	generation uint64
	epoch      uint64
	sequence   uint64
	cursor     uint64
	base       uint64
	events     []*relayEvent
	ids        map[string]uint64
	stats      RelayStats
}

// NewOutboxRelay builds an empty outbox at generation 1 and cursor epoch 1.
// No event is emitted, the cursor is at zero and no event is delivered.
func NewOutboxRelay(cfg RelayConfig) *OutboxRelay {
	return &OutboxRelay{
		cfg:        cfg,
		generation: 1,
		epoch:      1,
		base:       1,
		ids:        make(map[string]uint64),
		stats: RelayStats{
			Generation: 1,
			Epoch:      1,
		},
	}
}

// Config returns the bounds the relay was built with.
func (r *OutboxRelay) Config() RelayConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

// Generation reports the current state generation.
func (r *OutboxRelay) Generation() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.generation
}

// Epoch reports the current cursor epoch.
func (r *OutboxRelay) Epoch() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.epoch
}

// Cursor reports how far the relay has delivered.
func (r *OutboxRelay) Cursor() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cursor
}

// LastSequence reports the highest sequence the outbox has handed out.
func (r *OutboxRelay) LastSequence() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sequence
}

// Pending reports how many events are not delivered yet.
func (r *OutboxRelay) Pending() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pendingLocked()
}

// EventCount reports how many events the outbox retains, delivered or not.
func (r *OutboxRelay) EventCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.events)
}

// Events reports every retained event in ascending sequence order.
func (r *OutboxRelay) Events() []EventInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := make([]EventInfo, 0, len(r.events))
	for _, event := range r.events {
		events = append(events, event.info)
	}
	return events
}

// PendingEvents reports every retained event beyond the cursor in ascending
// sequence order.
func (r *OutboxRelay) PendingEvents() []EventInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := make([]EventInfo, 0, len(r.events))
	for _, event := range r.events {
		if event.info.Sequence > r.cursor {
			events = append(events, event.info)
		}
	}
	return events
}

// DeliveredList reports every retained delivered event in ascending sequence
// order.
func (r *OutboxRelay) DeliveredList() []EventInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := make([]EventInfo, 0, len(r.events))
	for _, event := range r.events {
		if event.delivered {
			events = append(events, event.info)
		}
	}
	return events
}

// CursorOrder reports the delivered sequences in ascending order.
func (r *OutboxRelay) CursorOrder() []uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	order := make([]uint64, 0, r.deliveredCountLocked())
	for _, event := range r.events {
		if event.delivered {
			order = append(order, event.info.Sequence)
		}
	}
	return order
}

// CursorView reports the cursor together with the pending and delivered
// counts.
func (r *OutboxRelay) CursorView() CursorView {
	r.mu.Lock()
	defer r.mu.Unlock()
	return CursorView{
		Cursor:     r.cursor,
		Pending:    r.pendingLocked(),
		Delivered:  r.deliveredCountLocked(),
		Epoch:      r.epoch,
		Generation: r.generation,
	}
}

// Emitted reports one retained event by identifier.
func (r *OutboxRelay) Emitted(eventID string) (EventInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sequence, ok := r.ids[eventID]
	if !ok {
		return EventInfo{}, false
	}
	event, ok := r.recordBySequenceLocked(sequence)
	if !ok {
		return EventInfo{}, false
	}
	return event.info, true
}

// Sequence reports one retained event by sequence.
func (r *OutboxRelay) Sequence(sequence uint64) (EventInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	event, ok := r.recordBySequenceLocked(sequence)
	if !ok {
		return EventInfo{}, false
	}
	return event.info, true
}

// Delivered reports one delivered event by sequence. An event that has been
// swept reports false.
func (r *OutboxRelay) Delivered(sequence uint64) (EventInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	event, ok := r.recordBySequenceLocked(sequence)
	if !ok || !event.delivered {
		return EventInfo{}, false
	}
	return event.info, true
}

// Stats returns the counters of the relay.
func (r *OutboxRelay) Stats() RelayStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stats
}

// pendingLocked counts the retained events beyond the cursor. The caller holds
// r.mu.
func (r *OutboxRelay) pendingLocked() int {
	if r.sequence <= r.cursor {
		return 0
	}
	return int(r.sequence - r.cursor)
}

func validRelayConfig(cfg RelayConfig) bool {
	return cfg.BatchSize > 0 &&
		cfg.MaxEvents > 0 &&
		cfg.RetainWindow > 0 &&
		cfg.SweepBudget > 0
}

func (r *OutboxRelay) recordBySequenceLocked(sequence uint64) (*relayEvent, bool) {
	if sequence < r.base {
		return nil, false
	}
	index := sequence - r.base
	if index >= uint64(len(r.events)) {
		return nil, false
	}
	return r.events[index], true
}

func (r *OutboxRelay) deliveredCountLocked() int {
	if r.cursor < r.base {
		return 0
	}
	count := int(r.cursor - r.base + 1)
	if count > len(r.events) {
		count = len(r.events)
	}
	if count < 0 {
		return 0
	}
	return count
}

func (r *OutboxRelay) refreshStatsLocked() {
	r.stats.Pending = r.pendingLocked()
	r.stats.Delivered = r.deliveredCountLocked()
	r.stats.Cursor = r.cursor
	r.stats.Generation = r.generation
	r.stats.Epoch = r.epoch
}

// Configure replaces the bounds without touching the events, the cursor or the
// delivered set. Every bound must be positive and MaxEvents must not be
// smaller than the number of retained events. Growing or shrinking a bound is
// accepted. A successful configuration advances the state generation and the
// cursor epoch.
func (r *OutboxRelay) Configure(cfg RelayConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !validRelayConfig(cfg) || cfg.MaxEvents < len(r.events) {
		r.stats.Rejected++
		return ErrInvalidArgument
	}

	r.cfg = cfg
	r.generation++
	r.epoch++
	r.refreshStatsLocked()
	return nil
}

// Emit appends one event to the outbox. The identifier and the payload must
// not be empty, the identifier must not have been emitted before and the
// outbox must stay within MaxEvents. The identifier is validated and checked
// for repetition before the event ceiling. The event starts pending.
func (r *OutboxRelay) Emit(eventID, payload string) (EmitReceipt, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if eventID == "" || payload == "" {
		r.stats.Rejected++
		return EmitReceipt{}, ErrInvalidArgument
	}
	if _, exists := r.ids[eventID]; exists {
		r.stats.Rejected++
		return EmitReceipt{}, ErrDuplicateEvent
	}
	if len(r.events) >= r.cfg.MaxEvents {
		r.stats.Rejected++
		return EmitReceipt{}, ErrEventLimit
	}

	sequence := r.sequence + 1
	if len(r.events) == 0 {
		r.base = sequence
	}
	event := &relayEvent{
		info: EventInfo{
			EventID:    eventID,
			Sequence:   sequence,
			Payload:    payload,
			Generation: r.generation,
		},
	}
	r.events = append(r.events, event)
	r.ids[eventID] = sequence
	r.sequence = sequence
	r.generation++
	r.stats.Emitted++
	r.refreshStatsLocked()

	return EmitReceipt{
		EventID:    eventID,
		Sequence:   sequence,
		Pending:    r.pendingLocked(),
		Generation: r.generation,
	}, nil
}

// Relay publishes at most BatchSize pending events in ascending sequence
// order and moves the cursor to the last published sequence. A pass with no
// pending event changes nothing.
func (r *OutboxRelay) Relay() (RelayReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.cfg.BatchSize <= 0 {
		r.stats.Rejected++
		return RelayReport{}, ErrInvalidArgument
	}

	from := r.cursor
	if r.sequence <= r.cursor {
		return RelayReport{
			From:       from,
			To:         from,
			Relayed:    0,
			Remaining:  0,
			Cursor:     r.cursor,
			Generation: r.generation,
		}, nil
	}

	available := r.sequence - r.cursor
	limit := uint64(r.cfg.BatchSize)
	if limit > available {
		limit = available
	}
	startIndex := int(r.cursor + 1 - r.base)
	if startIndex < 0 || startIndex+int(limit) > len(r.events) {
		r.stats.Rejected++
		return RelayReport{}, ErrBadSnapshot
	}

	for offset := uint64(0); offset < limit; offset++ {
		r.events[startIndex+int(offset)].delivered = true
	}
	r.cursor += limit
	r.generation++
	r.stats.Relayed += int64(limit)
	r.refreshStatsLocked()

	return RelayReport{
		From:       from,
		To:         r.cursor,
		Relayed:    int(limit),
		Remaining:  r.pendingLocked(),
		Cursor:     r.cursor,
		Generation: r.generation,
	}, nil
}

// RelayThrough publishes every pending event up to and including the given
// sequence through the direct cursor path. The epoch must equal the current
// cursor epoch, the sequence must not fall behind the cursor and the sequence
// must be known. Every published event enters the delivered set.
func (r *OutboxRelay) RelayThrough(sequence uint64, epoch uint64) (RelayReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if epoch != r.epoch {
		r.stats.Rejected++
		return RelayReport{}, ErrStaleEpoch
	}
	if sequence < r.cursor {
		r.stats.Rejected++
		return RelayReport{}, ErrCursorOrder
	}
	if sequence > r.sequence {
		r.stats.Rejected++
		return RelayReport{}, ErrEventMissing
	}
	if _, ok := r.recordBySequenceLocked(sequence); !ok {
		r.stats.Rejected++
		return RelayReport{}, ErrEventMissing
	}

	from := r.cursor
	if sequence == r.cursor {
		return RelayReport{
			From:       from,
			To:         sequence,
			Relayed:    0,
			Remaining:  r.pendingLocked(),
			Cursor:     r.cursor,
			Generation: r.generation,
		}, nil
	}

	count := sequence - r.cursor
	startIndex := int(r.cursor + 1 - r.base)
	if startIndex < 0 || startIndex+int(count) > len(r.events) {
		r.stats.Rejected++
		return RelayReport{}, ErrEventMissing
	}
	for offset := uint64(0); offset < count; offset++ {
		r.events[startIndex+int(offset)].delivered = true
	}

	r.cursor = sequence
	r.generation++
	r.stats.Relayed += int64(count)
	r.refreshStatsLocked()

	return RelayReport{
		From:       from,
		To:         sequence,
		Relayed:    int(count),
		Remaining:  r.pendingLocked(),
		Cursor:     r.cursor,
		Generation: r.generation,
	}, nil
}

// Sweep drops at most SweepBudget delivered events that fall behind the
// retention window, oldest first. Pending events are never dropped. A pass
// that drops nothing leaves the generation and the epoch unchanged.
func (r *OutboxRelay) Sweep() (SweepReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !validRelayConfig(r.cfg) {
		r.stats.Rejected++
		return SweepReport{}, ErrInvalidArgument
	}

	budget := r.cfg.SweepBudget
	if budget > sweepPassRecordLimit {
		budget = sweepPassRecordLimit
	}
	dropped := 0
	if r.cursor >= r.cfg.RetainWindow {
		dueThrough := r.cursor - r.cfg.RetainWindow
		if dueThrough >= r.base && len(r.events) > 0 {
			dueCount := int(dueThrough - r.base + 1)
			if dueCount > len(r.events) {
				dueCount = len(r.events)
			}
			limit := budget
			if dueCount < limit {
				limit = dueCount
			}
			dropped = limit
			for index := 0; index < dropped; index++ {
				r.events[index] = nil
			}
			r.events = r.events[dropped:]
			r.base += uint64(dropped)
			r.stats.Dropped += int64(dropped)
		}
	}

	r.stats.Sweeps++
	report := SweepReport{
		Examined:   dropped,
		Dropped:    dropped,
		Retained:   len(r.events),
		BudgetLeft: r.cfg.SweepBudget - dropped,
		Cursor:     r.cursor,
		Epoch:      r.epoch,
		Generation: r.generation,
	}

	if dropped > 0 {
		r.epoch++
		r.generation++
		r.refreshStatsLocked()
		report.Epoch = r.epoch
		report.Generation = r.generation
	}
	return report, nil
}

// Audit reconciles the cursor with the delivered set: every retained sequence
// at or below the cursor is delivered, every pending sequence is beyond the
// cursor and the cursor is the highest retained delivered sequence.
func (r *OutboxRelay) Audit() (RelayAudit, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	audit := RelayAudit{
		Retained:   len(r.events),
		Cursor:     r.cursor,
		Generation: r.generation,
		Epoch:      r.epoch,
		Consistent: true,
	}
	highestDelivered := uint64(0)
	expectedSequence := r.base
	for _, event := range r.events {
		if event.info.Sequence != expectedSequence {
			audit.Consistent = false
		}
		expectedSequence++

		if event.info.Sequence > r.cursor {
			audit.Pending++
			if event.delivered {
				audit.Consistent = false
			}
		} else {
			audit.Delivered++
			if !event.delivered {
				audit.Consistent = false
			}
			if event.info.Sequence > highestDelivered {
				highestDelivered = event.info.Sequence
			}
		}
	}
	if r.cursor > r.sequence {
		audit.Consistent = false
	}
	if len(r.events) > 0 && r.events[len(r.events)-1].info.Sequence != r.sequence {
		audit.Consistent = false
	}
	if r.cursor != 0 && highestDelivered != r.cursor {
		audit.Consistent = false
	}
	if audit.Pending != r.pendingLocked() || audit.Delivered != r.deliveredCountLocked() {
		audit.Consistent = false
	}
	return audit, nil
}

type snapshotRecord struct {
	Info      EventInfo `json:"info"`
	Delivered bool      `json:"delivered"`
}

type snapshotState struct {
	Config     RelayConfig       `json:"config"`
	Generation uint64            `json:"generation"`
	Epoch      uint64            `json:"epoch"`
	Sequence   uint64            `json:"sequence"`
	Cursor     uint64            `json:"cursor"`
	Base       uint64            `json:"base"`
	Records    []snapshotRecord  `json:"records"`
	Identities map[string]uint64 `json:"identities"`
	Stats      RelayStats        `json:"stats"`
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Checksum uint64          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

// Snapshot exports the relay as opaque bytes.
func (r *OutboxRelay) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	state := snapshotState{
		Config:     r.cfg,
		Generation: r.generation,
		Epoch:      r.epoch,
		Sequence:   r.sequence,
		Cursor:     r.cursor,
		Base:       r.base,
		Records:    make([]snapshotRecord, 0, len(r.events)),
		Identities: make(map[string]uint64, len(r.ids)),
		Stats:      r.stats,
	}
	for _, event := range r.events {
		state.Records = append(state.Records, snapshotRecord{
			Info:      event.info,
			Delivered: event.delivered,
		})
	}
	for eventID, sequence := range r.ids {
		state.Identities[eventID] = sequence
	}

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	checksum := fnv.New64a()
	_, _ = checksum.Write(payload)
	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Checksum: checksum.Sum64(),
		State:    payload,
	}
	return json.Marshal(envelope)
}

func validateSnapshotState(state *snapshotState) error {
	if !validRelayConfig(state.Config) {
		return ErrBadSnapshot
	}
	if state.Generation == 0 || state.Epoch == 0 || state.Cursor > state.Sequence {
		return ErrBadSnapshot
	}
	if state.Stats.Generation != state.Generation || state.Stats.Epoch != state.Epoch {
		return ErrBadSnapshot
	}
	expectedPending := int(state.Sequence - state.Cursor)
	if state.Stats.Cursor != state.Cursor || state.Stats.Pending != expectedPending {
		return ErrBadSnapshot
	}
	if state.Stats.Emitted != int64(state.Sequence) || state.Stats.Relayed != int64(state.Cursor) {
		return ErrBadSnapshot
	}
	if state.Stats.Rejected < 0 || state.Stats.Dropped < 0 || state.Stats.Sweeps < 0 {
		return ErrBadSnapshot
	}

	identities := state.Identities
	if uint64(len(identities)) != state.Sequence {
		return ErrBadSnapshot
	}
	sequenceOwners := make(map[uint64]string, len(identities))
	for eventID, sequence := range identities {
		if eventID == "" || sequence == 0 || sequence > state.Sequence {
			return ErrBadSnapshot
		}
		if owner, exists := sequenceOwners[sequence]; exists && owner != eventID {
			return ErrBadSnapshot
		}
		sequenceOwners[sequence] = eventID
	}
	for sequence := uint64(1); sequence <= state.Sequence; sequence++ {
		if _, ok := sequenceOwners[sequence]; !ok {
			return ErrBadSnapshot
		}
	}

	if len(state.Records) == 0 {
		if state.Sequence != 0 || state.Cursor != 0 || state.Base != 1 {
			return ErrBadSnapshot
		}
	} else {
		if state.Config.MaxEvents < len(state.Records) {
			return ErrBadSnapshot
		}
		expectedDelivered := len(state.Records) - expectedPending
		if expectedDelivered < 0 || state.Stats.Delivered != expectedDelivered {
			return ErrBadSnapshot
		}
		expectedSequence := state.Base
		for _, record := range state.Records {
			info := record.Info
			if info.Sequence != expectedSequence || info.EventID == "" || info.Payload == "" || info.Generation == 0 {
				return ErrBadSnapshot
			}
			owner, ok := identities[info.EventID]
			if !ok || owner != info.Sequence {
				return ErrBadSnapshot
			}
			if info.Sequence <= state.Cursor && !record.Delivered {
				return ErrBadSnapshot
			}
			if info.Sequence > state.Cursor && record.Delivered {
				return ErrBadSnapshot
			}
			expectedSequence++
		}
		if state.Records[len(state.Records)-1].Info.Sequence != state.Sequence {
			return ErrBadSnapshot
		}
		if len(state.Records)+int(state.Stats.Dropped) != int(state.Sequence) {
			return ErrBadSnapshot
		}
	}
	return nil
}

// Restore replaces the whole relay state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. A
// snapshot whose generation is older than the live generation is rejected, so
// a restored relay never moves its cursor backwards.
func (r *OutboxRelay) Restore(data []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		r.stats.Rejected++
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.State) == 0 {
		r.stats.Rejected++
		return ErrBadSnapshot
	}
	checksum := fnv.New64a()
	_, _ = checksum.Write(envelope.State)
	if checksum.Sum64() != envelope.Checksum {
		r.stats.Rejected++
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(envelope.State, &state); err != nil {
		r.stats.Rejected++
		return ErrBadSnapshot
	}
	if err := validateSnapshotState(&state); err != nil {
		r.stats.Rejected++
		return ErrBadSnapshot
	}
	if state.Generation < r.generation {
		r.stats.Rejected++
		return ErrStaleSnapshot
	}

	events := make([]*relayEvent, len(state.Records))
	for index, record := range state.Records {
		events[index] = &relayEvent{info: record.Info, delivered: record.Delivered}
	}
	identities := make(map[string]uint64, len(state.Identities))
	for eventID, sequence := range state.Identities {
		identities[eventID] = sequence
	}

	r.cfg = state.Config
	r.generation = state.Generation
	r.epoch = state.Epoch
	r.sequence = state.Sequence
	r.cursor = state.Cursor
	r.base = state.Base
	r.events = events
	r.ids = identities
	r.stats = state.Stats
	r.refreshStatsLocked()
	return nil
}
