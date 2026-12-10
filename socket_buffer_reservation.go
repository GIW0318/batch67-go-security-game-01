package task

import (
	"errors"
	"sort"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the receive buffer broker.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrConnMissing     = errors.New("connection is not known")
	ErrConnLimit       = errors.New("connection capacity reached")
	ErrBudget          = errors.New("buffer budget exhausted")
	ErrPerConn         = errors.New("per-connection reservation limit reached")
	ErrOccupancy       = errors.New("occupancy does not match the reservation")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// BufferConfig bounds one receive buffer broker. TotalBytes is the reservation
// budget, PerConnBytes is the largest reservation one connection may hold,
// MaxConns is how many connections may hold a reservation and EvictBudget is
// how many idle connections one eviction pass may drop. TotalBytes and
// PerConnBytes may shrink below the current usage: existing reservations are
// kept and only new reservations are judged against the new bounds.
type BufferConfig struct {
	TotalBytes   int
	PerConnBytes int
	MaxConns     int
	EvictBudget  int
}

// ReservationInfo is the visible reservation of one connection.
type ReservationInfo struct {
	Conn       string
	Reserved   int
	Occupied   int
	Generation uint64
}

// OccupancyInfo is the outcome of one accepted occupancy change.
type OccupancyInfo struct {
	Conn       string
	Reserved   int
	Occupied   int
	Generation uint64
}

// SettleReport is the outcome of one settled connection.
type SettleReport struct {
	Conn       string
	Reserved   int
	Occupied   int
	Released   int
	Generation uint64
}

// EvictReport is the outcome of one bounded eviction pass.
type EvictReport struct {
	Evicted    int
	Freed      int
	Remaining  int
	Generation uint64
}

// BufferAudit reconciles the per-connection ledger with the aggregate usage.
type BufferAudit struct {
	Conns      int
	Reserved   int
	Occupied   int
	Usage      int
	Available  int
	Consistent bool
	Generation uint64
}

// BufferStats counts the activity of one broker. Conns, Reserved and Occupied
// are live aggregates; Reserves and Occupies count accepted calls, Settles
// counts settled connections and Evicted counts connections removed by a pass.
type BufferStats struct {
	Conns      int
	Reserved   int
	Occupied   int
	Reserves   int64
	Occupies   int64
	Releases   int64
	Settles    int64
	Evicted    int64
	Rejected   int64
	Generation uint64
}

// bufferConn is one connection and the bytes reserved and occupied for it.
type bufferConn struct {
	conn     string
	reserved int
	occupied int
}

// ReceiveBufferBroker arbitrates per-connection receive buffer reservations,
// occupancy settlement and the shared byte budget.
type ReceiveBufferBroker struct {
	cfg BufferConfig

	mu         sync.Mutex
	generation uint64
	conns      map[string]*bufferConn
	stats      BufferStats
}

// NewReceiveBufferBroker builds a broker with generation 1, no connections and
// the given bounds. A non-positive bound is treated as one.
func NewReceiveBufferBroker(cfg BufferConfig) *ReceiveBufferBroker {
	if cfg.TotalBytes < 1 {
		cfg.TotalBytes = 1
	}
	if cfg.PerConnBytes < 1 {
		cfg.PerConnBytes = 1
	}
	if cfg.MaxConns < 1 {
		cfg.MaxConns = 1
	}
	if cfg.EvictBudget < 1 {
		cfg.EvictBudget = 1
	}
	return &ReceiveBufferBroker{
		cfg:        cfg,
		generation: 1,
		conns:      make(map[string]*bufferConn),
		stats:      BufferStats{Generation: 1},
	}
}

// Config returns the bounds the broker was built with.
func (b *ReceiveBufferBroker) Config() BufferConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Generation reports the current broker generation.
func (b *ReceiveBufferBroker) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Connections reports how many connections hold a reservation.
func (b *ReceiveBufferBroker) Connections() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.conns)
}

// Reservation reports one connection and its reservation.
func (b *ReceiveBufferBroker) Reservation(conn string) (ReservationInfo, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.conns[conn]
	if !ok {
		return ReservationInfo{}, false
	}
	return ReservationInfo{
		Conn:       record.conn,
		Reserved:   record.reserved,
		Occupied:   record.occupied,
		Generation: b.generation,
	}, true
}

// Reservations reports every reservation in ascending connection order.
func (b *ReceiveBufferBroker) Reservations() []ReservationInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	names := make([]string, 0, len(b.conns))
	for name := range b.conns {
		names = append(names, name)
	}
	sort.Strings(names)
	infos := make([]ReservationInfo, 0, len(names))
	for _, name := range names {
		record := b.conns[name]
		infos = append(infos, ReservationInfo{
			Conn:       record.conn,
			Reserved:   record.reserved,
			Occupied:   record.occupied,
			Generation: b.generation,
		})
	}
	return infos
}

// ReserveView reports a detached map from connection to reserved bytes.
// Callers may keep or modify the returned map without changing the broker.
func (b *ReceiveBufferBroker) ReserveView() map[string]int {
	b.mu.Lock()
	defer b.mu.Unlock()
	view := make(map[string]int, len(b.conns))
	for name, record := range b.conns {
		view[name] = record.reserved
	}
	return view
}

// Occupancy reports how many bytes one connection currently occupies.
func (b *ReceiveBufferBroker) Occupancy(conn string) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.conns[conn]
	if !ok {
		return 0, false
	}
	return record.occupied, true
}

// Occupied reports how many bytes every connection occupies together.
func (b *ReceiveBufferBroker) Occupied() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	occupied := 0
	for _, record := range b.conns {
		occupied += record.occupied
	}
	return occupied
}

// Usage reports how many bytes every connection reserves together.
func (b *ReceiveBufferBroker) Usage() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	reserved := 0
	for _, record := range b.conns {
		reserved += record.reserved
	}
	return reserved
}

// Available reports how many bytes of the budget are not reserved, never below
// zero.
func (b *ReceiveBufferBroker) Available() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	reserved := 0
	for _, record := range b.conns {
		reserved += record.reserved
	}
	available := b.cfg.TotalBytes - reserved
	if available < 0 {
		return 0
	}
	return available
}

// Overcommitted reports whether the reservations exceed the current budget.
func (b *ReceiveBufferBroker) Overcommitted() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	reserved := 0
	for _, record := range b.conns {
		reserved += record.reserved
	}
	return reserved > b.cfg.TotalBytes
}

// Stats returns the counters of the broker.
func (b *ReceiveBufferBroker) Stats() BufferStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	stats := b.stats
	stats.Conns = len(b.conns)
	stats.Reserved = 0
	stats.Occupied = 0
	for _, record := range b.conns {
		stats.Reserved += record.reserved
		stats.Occupied += record.occupied
	}
	stats.Generation = b.generation
	return stats
}

// Configure replaces the bounds without touching reservations. Every bound must
// be positive and MaxConns must not be smaller than the number of connections
// that hold a reservation. Shrinking TotalBytes or PerConnBytes is accepted:
// existing reservations are kept even when they exceed the new bounds and only
// new reservations are judged against them. A successful configuration
// advances the generation.
func (b *ReceiveBufferBroker) Configure(cfg BufferConfig) error {
	return ErrNotImplemented
}

// Reserve adds reserved bytes to one connection. The connection identifier must
// not be empty, the amount must be positive, a new connection must stay within
// MaxConns, the connection must stay within PerConnBytes and the total usage
// must stay within TotalBytes. Existing reservations are never dropped to make
// room.
func (b *ReceiveBufferBroker) Reserve(conn string, bytes int) (ReservationInfo, error) {
	return ReservationInfo{}, ErrNotImplemented
}

// Occupy records actual receive buffer use on one connection. The amount must
// be positive and the occupancy must stay within the connection reservation.
func (b *ReceiveBufferBroker) Occupy(conn string, bytes int) (OccupancyInfo, error) {
	return OccupancyInfo{}, ErrNotImplemented
}

// Release returns occupied buffer bytes to the connection reservation. The
// amount must be positive and must not exceed the current occupancy.
func (b *ReceiveBufferBroker) Release(conn string, bytes int) (OccupancyInfo, error) {
	return OccupancyInfo{}, ErrNotImplemented
}

// Settle removes one connection entirely, releasing both its reservation and
// its occupancy in the same step.
func (b *ReceiveBufferBroker) Settle(conn string) (SettleReport, error) {
	return SettleReport{}, ErrNotImplemented
}

// Evict removes at most EvictBudget connections that occupy nothing, oldest
// connection name first, and frees their reservations. A pass that removes at
// least one connection advances the generation; an empty pass changes nothing.
func (b *ReceiveBufferBroker) Evict() (EvictReport, error) {
	return EvictReport{}, ErrNotImplemented
}

// Audit reconciles the per-connection ledger with the aggregate usage: every
// occupancy must stay within its reservation, the sum of reservations must
// equal Usage and the sum of occupancies must equal Occupied.
func (b *ReceiveBufferBroker) Audit() (BufferAudit, error) {
	return BufferAudit{}, ErrNotImplemented
}

// Snapshot exports the broker as opaque bytes.
func (b *ReceiveBufferBroker) Snapshot() ([]byte, error) {
	return nil, ErrNotImplemented
}

// Restore replaces the whole broker state with one snapshot atomically. A
// snapshot whose reservation ledger is older than the live one is rejected, a
// malformed payload is rejected and both leave the current state untouched.
func (b *ReceiveBufferBroker) Restore(data []byte) error {
	return ErrNotImplemented
}
