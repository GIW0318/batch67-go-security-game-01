package task

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the pull consumer.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrWindowFull      = errors.New("unacknowledged window is full")
	ErrRecordLimit     = errors.New("delivery record limit reached")
	ErrAckAhead        = errors.New("acknowledgement exceeds the unacknowledged set")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Delivery states kept by the consumer.
const (
	DeliveryInflight = "inflight"
	DeliverySettled  = "settled"
)

// ConsumerConfig bounds one pull consumer.
type ConsumerConfig struct {
	Window      int // unacknowledged deliveries the consumer allows
	MaxRecords  int // delivery records the ledger may hold, settled ones included
	SweepBudget int // settled records one sweep pass may remove
}

// Delivery is the visible state of one delivery record.
type Delivery struct {
	Seq   uint64
	State string // inflight until acknowledged, settled afterwards
}

// FetchReceipt is the outcome of one accepted fetch.
type FetchReceipt struct {
	Delivered  int
	First      uint64 // first sequence number handed out, zero when nothing was delivered
	Last       uint64
	Inflight   int
	Records    int
	Generation uint64
}

// AckReceipt is the outcome of one accepted acknowledgement.
type AckReceipt struct {
	Acked      int
	Inflight   int
	Settled    int // settled records still held by the ledger
	Records    int
	Generation uint64
}

// SweepReport is the outcome of one bounded sweep pass.
type SweepReport struct {
	RecordsBefore int
	RecordsAfter  int
	Reclaimed     int // settled records removed by the pass
	Inflight      int
	BudgetLeft    int
	Generation    uint64
}

// WindowReconcile compares the delivery ledger with the prefetch window.
type WindowReconcile struct {
	Delivered  int // sequence numbers handed out so far
	Inflight   int
	Settled    int
	Records    int
	Window     int
	Overdrawn  bool // inflight exceeds the window, which a shrink may leave behind
	Consistent bool
	Generation uint64
}

// ConsumerStats counts the activity of one pull consumer.
type ConsumerStats struct {
	Delivered  int64
	Acked      int64
	Reclaimed  int64
	Sweeps     int64
	Rejected   int64
	Inflight   int
	Records    int
	Generation uint64
}

// PullConsumer arbitrates the prefetch window, the delivery ledger, the
// unacknowledged set and the sweep pass that keeps the ledger small.
//
// Three monotonic counters are the single source of truth. Sequence numbers
// are dense and handed out in order, every acknowledgement covers the oldest
// unacknowledged batch and every sweep removes the oldest settled prefix.
// For delivered D, acknowledged A and reclaimed R with R <= A <= D:
//
//   - the held ledger is exactly the sequence range [R+1, D];
//   - the unacknowledged set is exactly [A+1, D] in delivery order;
//   - the settled records still held are exactly [R+1, A].
//
// Every receipt, view, reconcile result and snapshot is derived from these
// counters inside the same critical section, so the unacknowledged set, its
// ordering, the ledger and the window bound always describe one fact.
type PullConsumer struct {
	cfg ConsumerConfig

	mu         sync.Mutex
	generation uint64

	delivered uint64 // D: sequence numbers handed out so far
	acked     uint64 // A: deliveries acknowledged from the oldest batch
	reclaimed uint64 // R: settled records removed by sweep passes

	stats ConsumerStats
}

// NewPullConsumer builds an empty consumer with the given bounds. The consumer
// starts at generation 1 with no delivery and no unacknowledged record.
func NewPullConsumer(cfg ConsumerConfig) *PullConsumer {
	return &PullConsumer{
		cfg:        cfg,
		generation: 1,
	}
}

func (c *PullConsumer) inflightLocked() uint64 { return c.delivered - c.acked }

func (c *PullConsumer) settledLocked() uint64 { return c.acked - c.reclaimed }

func (c *PullConsumer) recordsLocked() uint64 { return c.delivered - c.reclaimed }

// Config returns the bounds the consumer was built with.
func (c *PullConsumer) Config() ConsumerConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Generation reports the current generation. Every accepted fetch,
// acknowledgement, configuration change and changing sweep pass advances it by
// one step; a rejected call and a read-only query leave it unchanged.
func (c *PullConsumer) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Stats returns a copy of the counters.
func (c *PullConsumer) Stats() ConsumerStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Inflight = int(c.inflightLocked())
	stats.Records = int(c.recordsLocked())
	stats.Generation = c.generation
	return stats
}

// Window reports the current prefetch window.
func (c *PullConsumer) Window() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.Window
}

// Inflight reports how many deliveries are still unacknowledged.
func (c *PullConsumer) Inflight() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return int(c.inflightLocked())
}

// SettledCount reports how many acknowledged records the ledger still holds.
func (c *PullConsumer) SettledCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return int(c.settledLocked())
}

// RecordCount reports how many delivery records the ledger holds, settled
// records included.
func (c *PullConsumer) RecordCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return int(c.recordsLocked())
}

// DeliveredCount reports how many deliveries were handed out so far.
func (c *PullConsumer) DeliveredCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return int(c.delivered)
}

// Overdrawn reports whether the unacknowledged set is larger than the current
// window. A shrink may leave the consumer overdrawn until enough deliveries are
// acknowledged.
func (c *PullConsumer) Overdrawn() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inflightLocked() > uint64(c.cfg.Window)
}

// Delivery reports one delivery record by its sequence number.
func (c *PullConsumer) Delivery(seq uint64) (Delivery, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if seq <= c.reclaimed || seq > c.delivered {
		return Delivery{}, false
	}
	state := DeliveryInflight
	if seq <= c.acked {
		state = DeliverySettled
	}
	return Delivery{Seq: seq, State: state}, true
}

// Deliveries reports every record the ledger holds in ascending sequence
// order, settled records included.
func (c *PullConsumer) Deliveries() []Delivery {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make([]Delivery, 0, c.recordsLocked())
	for seq := c.reclaimed + 1; seq <= c.delivered; seq++ {
		state := DeliveryInflight
		if seq <= c.acked {
			state = DeliverySettled
		}
		result = append(result, Delivery{Seq: seq, State: state})
	}
	return result
}

// Pending reports the unacknowledged deliveries in delivery order.
func (c *PullConsumer) Pending() []Delivery {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make([]Delivery, 0, c.inflightLocked())
	for seq := c.acked + 1; seq <= c.delivered; seq++ {
		result = append(result, Delivery{Seq: seq, State: DeliveryInflight})
	}
	return result
}

// PendingOrder reports the sequence numbers of the unacknowledged deliveries in
// delivery order. The order is stable and repeatable.
func (c *PullConsumer) PendingOrder() []uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make([]uint64, 0, c.inflightLocked())
	for seq := c.acked + 1; seq <= c.delivered; seq++ {
		result = append(result, seq)
	}
	return result
}

// Reconcile compares the ledger, the unacknowledged set and the window, and
// reports whether they agree. An overdrawn consumer is reported as such but is
// not inconsistent: a window shrink may legitimately leave more deliveries
// unacknowledged than the new window allows.
func (c *PullConsumer) Reconcile() WindowReconcile {
	c.mu.Lock()
	defer c.mu.Unlock()
	inflight := c.inflightLocked()
	settled := c.settledLocked()
	records := c.recordsLocked()
	consistent := records == inflight+settled &&
		c.reclaimed <= c.acked && c.acked <= c.delivered
	return WindowReconcile{
		Delivered:  int(c.delivered),
		Inflight:   int(inflight),
		Settled:    int(settled),
		Records:    int(records),
		Window:     c.cfg.Window,
		Overdrawn:  inflight > uint64(c.cfg.Window),
		Consistent: consistent,
		Generation: c.generation,
	}
}

// Configure replaces the bounds without touching the ledger, the unacknowledged
// set or the delivery counter. Every bound must be positive. Shrinking the
// window or the record ceiling is accepted even when the unacknowledged set or
// the ledger is already larger: the new bound only limits later fetches and
// nothing held is dropped. A successful configuration advances the generation.
func (c *PullConsumer) Configure(cfg ConsumerConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cfg.Window <= 0 || cfg.MaxRecords <= 0 || cfg.SweepBudget <= 0 {
		c.stats.Rejected++
		return ErrInvalidArgument
	}
	c.cfg = cfg
	c.generation++
	return nil
}

// Fetch hands out up to count deliveries. count must be positive. The call
// delivers at most the free window headroom and at most the free record
// headroom, so a fetch may deliver fewer deliveries than asked for. A fetch
// while the unacknowledged set already reached the current window is rejected
// with ErrWindowFull, and a fetch that cannot add a record because the ledger
// reached its ceiling is rejected with ErrRecordLimit. Delivered sequence
// numbers follow the previous ones without gaps. An accepted fetch advances
// the generation.
func (c *PullConsumer) Fetch(count int) (FetchReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if count <= 0 {
		c.stats.Rejected++
		return FetchReceipt{}, ErrInvalidArgument
	}
	inflight := c.inflightLocked()
	records := c.recordsLocked()
	if inflight >= uint64(c.cfg.Window) {
		c.stats.Rejected++
		return FetchReceipt{}, ErrWindowFull
	}
	if records >= uint64(c.cfg.MaxRecords) {
		c.stats.Rejected++
		return FetchReceipt{}, ErrRecordLimit
	}
	windowHeadroom := uint64(c.cfg.Window) - inflight
	recordHeadroom := uint64(c.cfg.MaxRecords) - records
	deliver := uint64(count)
	if deliver > windowHeadroom {
		deliver = windowHeadroom
	}
	if deliver > recordHeadroom {
		deliver = recordHeadroom
	}
	first := c.delivered + 1
	last := c.delivered + deliver
	c.delivered += deliver
	c.stats.Delivered += int64(deliver)
	c.generation++
	return FetchReceipt{
		Delivered:  int(deliver),
		First:      first,
		Last:       last,
		Inflight:   int(c.inflightLocked()),
		Records:    int(c.recordsLocked()),
		Generation: c.generation,
	}, nil
}

// Ack acknowledges the count oldest unacknowledged deliveries. count must be
// positive and must not exceed the unacknowledged set. The acknowledged records
// stay in the ledger as settled records until a sweep pass removes them. An
// accepted acknowledgement advances the generation.
func (c *PullConsumer) Ack(count int) (AckReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if count <= 0 {
		c.stats.Rejected++
		return AckReceipt{}, ErrInvalidArgument
	}
	inflight := c.inflightLocked()
	acknowledge := uint64(count)
	if acknowledge > inflight {
		c.stats.Rejected++
		return AckReceipt{}, ErrAckAhead
	}
	c.acked += acknowledge
	c.stats.Acked += int64(acknowledge)
	c.generation++
	return AckReceipt{
		Acked:      count,
		Inflight:   int(c.inflightLocked()),
		Settled:    int(c.settledLocked()),
		Records:    int(c.recordsLocked()),
		Generation: c.generation,
	}, nil
}

// Sweep removes at most SweepBudget settled records from the ledger, oldest
// first. Unacknowledged records are never removed. The generation advances when
// the pass removes anything.
func (c *PullConsumer) Sweep() (SweepReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	recordsBefore := c.recordsLocked()
	inflightBefore := c.inflightLocked()
	settledHeld := c.settledLocked()
	budget := uint64(c.cfg.SweepBudget)
	reclaim := settledHeld
	if reclaim > budget {
		reclaim = budget
	}
	c.reclaimed += reclaim
	c.stats.Reclaimed += int64(reclaim)
	c.stats.Sweeps++
	if reclaim > 0 {
		c.generation++
	}
	return SweepReport{
		RecordsBefore: int(recordsBefore),
		RecordsAfter:  int(c.recordsLocked()),
		Reclaimed:     int(reclaim),
		Inflight:      int(inflightBefore),
		BudgetLeft:    int(budget - reclaim),
		Generation:    c.generation,
	}, nil
}

// Snapshot exports the whole consumer as opaque bytes. The payload carries the
// bounds, the ledger state, the delivery counter and the counters.
func (c *PullConsumer) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return encodeSnapshot(c.cfg, c.generation, c.delivered, c.acked, c.reclaimed, c.stats), nil
}

// Restore replaces the whole consumer state with one snapshot atomically. A
// malformed payload is rejected with ErrBadSnapshot and leaves the current
// state untouched. The payload is accepted whatever window the receiver was
// built with, and every record it carries, unacknowledged ones included, is
// restored.
func (c *PullConsumer) Restore(data []byte) error {
	snapshot, err := decodeSnapshot(data)
	if err != nil {
		c.mu.Lock()
		c.stats.Rejected++
		c.mu.Unlock()
		return err
	}
	c.mu.Lock()
	c.cfg = snapshot.cfg
	c.generation = snapshot.generation
	c.delivered = snapshot.delivered
	c.acked = snapshot.acked
	c.reclaimed = snapshot.reclaimed
	c.stats = snapshot.stats
	c.mu.Unlock()
	return nil
}

const (
	snapshotMagic   = "GSBPWSN1" // eight opaque marker bytes
	snapshotVersion = uint16(1)
	snapshotBodyLen = uint32(12 * 8) // twelve big-endian uint64 fields
	snapshotCRCSize = 4
)

type snapshotState struct {
	cfg        ConsumerConfig
	generation uint64
	delivered  uint64
	acked      uint64
	reclaimed  uint64
	stats      ConsumerStats
}

func appendBigEndianUint64(payload []byte, value uint64) []byte {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], value)
	return append(payload, encoded[:]...)
}

func encodeSnapshot(cfg ConsumerConfig, generation, delivered, acked, reclaimed uint64, stats ConsumerStats) []byte {
	payload := make([]byte, 0, len(snapshotMagic)+2+4+int(snapshotBodyLen)+snapshotCRCSize)
	payload = append(payload, snapshotMagic...)
	payload = binary.BigEndian.AppendUint16(payload, snapshotVersion)
	payload = binary.BigEndian.AppendUint32(payload, snapshotBodyLen)
	payload = appendBigEndianUint64(payload, uint64(cfg.Window))
	payload = appendBigEndianUint64(payload, uint64(cfg.MaxRecords))
	payload = appendBigEndianUint64(payload, uint64(cfg.SweepBudget))
	payload = appendBigEndianUint64(payload, generation)
	payload = appendBigEndianUint64(payload, delivered)
	payload = appendBigEndianUint64(payload, acked)
	payload = appendBigEndianUint64(payload, reclaimed)
	payload = appendBigEndianUint64(payload, uint64(stats.Delivered))
	payload = appendBigEndianUint64(payload, uint64(stats.Acked))
	payload = appendBigEndianUint64(payload, uint64(stats.Reclaimed))
	payload = appendBigEndianUint64(payload, uint64(stats.Sweeps))
	payload = appendBigEndianUint64(payload, uint64(stats.Rejected))
	payload = binary.BigEndian.AppendUint32(payload, crc32.ChecksumIEEE(payload))
	return payload
}

func decodeSnapshot(data []byte) (snapshotState, error) {
	var snapshot snapshotState
	const headerLen = len(snapshotMagic) + 2 + 4
	if len(data) < headerLen+snapshotCRCSize {
		return snapshot, ErrBadSnapshot
	}
	if string(data[:len(snapshotMagic)]) != snapshotMagic {
		return snapshot, ErrBadSnapshot
	}
	if binary.BigEndian.Uint16(data[len(snapshotMagic):10]) != snapshotVersion {
		return snapshot, ErrBadSnapshot
	}
	bodyLen := binary.BigEndian.Uint32(data[10:14])
	if bodyLen != snapshotBodyLen {
		return snapshot, ErrBadSnapshot
	}
	expectedLen := headerLen + int(bodyLen) + snapshotCRCSize
	if len(data) != expectedLen {
		return snapshot, ErrBadSnapshot
	}
	checksum := binary.BigEndian.Uint32(data[expectedLen-snapshotCRCSize:])
	if crc32.ChecksumIEEE(data[:expectedLen-snapshotCRCSize]) != checksum {
		return snapshot, ErrBadSnapshot
	}
	body := data[headerLen : headerLen+int(bodyLen)]
	readField := func(offset int) uint64 {
		return binary.BigEndian.Uint64(body[offset : offset+8])
	}
	cfg := ConsumerConfig{
		Window:      int(readField(0)),
		MaxRecords:  int(readField(8)),
		SweepBudget: int(readField(16)),
	}
	generation := readField(24)
	delivered := readField(32)
	acked := readField(40)
	reclaimed := readField(48)
	stats := ConsumerStats{
		Delivered: int64(readField(56)),
		Acked:     int64(readField(64)),
		Reclaimed: int64(readField(72)),
		Sweeps:    int64(readField(80)),
		Rejected:  int64(readField(88)),
	}
	if cfg.Window <= 0 || cfg.MaxRecords <= 0 || cfg.SweepBudget <= 0 {
		return snapshot, ErrBadSnapshot
	}
	if generation == 0 || reclaimed > acked || acked > delivered {
		return snapshot, ErrBadSnapshot
	}
	if stats.Delivered < 0 || stats.Acked < 0 || stats.Reclaimed < 0 ||
		stats.Sweeps < 0 || stats.Rejected < 0 {
		return snapshot, ErrBadSnapshot
	}
	if uint64(stats.Delivered) != delivered ||
		uint64(stats.Acked) != acked ||
		uint64(stats.Reclaimed) != reclaimed {
		return snapshot, ErrBadSnapshot
	}
	return snapshotState{
		cfg:        cfg,
		generation: generation,
		delivered:  delivered,
		acked:      acked,
		reclaimed:  reclaimed,
		stats:      stats,
	}, nil
}
