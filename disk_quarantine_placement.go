package task

import (
	"errors"
	"fmt"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Disk health values reported by the placer.
const (
	DiskHealthy     = "healthy"
	DiskDegraded    = "degraded"
	DiskQuarantined = "quarantined"
)

// Errors reported by the replica placer.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrDiskMissing        = errors.New("disk is not part of the placer")
	ErrDiskState          = errors.New("disk is not in a usable state")
	ErrDiskBusy           = errors.New("disk still holds placements")
	ErrDiskQuarantined    = errors.New("disk is quarantined")
	ErrReplicaExists      = errors.New("replica is already placed")
	ErrReplicaMissing     = errors.New("replica has no placement")
	ErrSlotLimit          = errors.New("disk has no free slot")
	ErrReplicaLimit       = errors.New("replica capacity reached")
	ErrTicketMissing      = errors.New("placement ticket is not known")
	ErrTicketStale        = errors.New("placement ticket no longer matches the disk")
	ErrNoCapacity         = errors.New("no disk can hold the replica")
	ErrGenerationRollback = errors.New("snapshot generation moves backwards")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// PlacementConfig bounds one replica placer. Disks is the number of disks,
// SlotsPerDisk the slots each disk exposes, MaxReplicas the number of replicas
// the placer may hold and EvictBudget the placements one eviction pass may
// examine.
type PlacementConfig struct {
	Disks        int
	SlotsPerDisk int
	MaxReplicas  int
	EvictBudget  int
}

// DiskState is the visible health and occupancy of one disk.
type DiskState struct {
	DiskID   string
	Health   string
	Slots    int
	Used     int
	Reserved int
	Epoch    uint64
	Revision uint64
}

// Placement is one replica bound to one disk slot.
type Placement struct {
	ReplicaID string
	DiskID    string
	Slot      int
	Epoch     uint64
	Revision  uint64
}

// PlaceTicket identifies one prepared placement. It captures the disk epoch
// and the slot the preparation reserved.
type PlaceTicket struct {
	ReplicaID string
	DiskID    string
	Slot      int
	Epoch     uint64
	Sequence  uint64
}

// PlaceReport is the outcome of one accepted placement.
type PlaceReport struct {
	Placement  Placement
	Moved      bool // true when an earlier placement was relocated
	Generation uint64
}

// HealthReport is the outcome of one health inspection.
type HealthReport struct {
	DiskID     string
	Health     string
	Used       int
	Slots      int
	Placements int
	Epoch      uint64
	Generation uint64
}

// EvictReport is the outcome of one bounded eviction pass over quarantined
// disks.
type EvictReport struct {
	Examined    int
	Moved       int
	Skipped     int // placements left in place because no destination had room
	Quarantined int // placements still on quarantined disks after the pass
	BudgetLeft  int
	Generation  uint64
}

// PlacementStats counts the activity of one replica placer.
type PlacementStats struct {
	Disks       int
	Replicas    int
	Quarantined int
	Degraded    int
	Places      int64
	Moves       int64
	Releases    int64
	Evictions   int64
	Rejected    int64
	Revision    uint64
	Generation  uint64
}

// AuditReport reconciles the disk table, the placement table and the slot
// reservations.
type AuditReport struct {
	Disks       int
	Replicas    int
	Healthy     int
	Degraded    int
	Quarantined int
	Consistent  bool
	Generation  uint64
}

// diskEntry is one disk plus its slot occupancy and pending reservations.
type diskEntry struct {
	id       string
	health   string
	epoch    uint64
	slots    []string // replica identifier per slot, "" while free
	reserved map[int]uint64
}

// ReplicaPlacer arbitrates disks, replica placements, disk health and the
// placement index shared by the placement, eviction and inspection paths.
type ReplicaPlacer struct {
	cfg PlacementConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	disks      []*diskEntry
	byDisk     map[string]*diskEntry
	placements map[string]*Placement
	pending    map[uint64]*PlaceTicket
	stats      PlacementStats
}

// NewReplicaPlacer builds a placer with the configured number of disks and
// slots. Every disk starts healthy at epoch 1; no replica is placed and no
// placement is prepared.
func NewReplicaPlacer(cfg PlacementConfig) *ReplicaPlacer {
	placer := &ReplicaPlacer{
		cfg:        cfg,
		generation: 1,
		byDisk:     make(map[string]*diskEntry),
		placements: make(map[string]*Placement),
		pending:    make(map[uint64]*PlaceTicket),
	}
	for index := 1; index <= cfg.Disks; index++ {
		disk := &diskEntry{
			id:       fmt.Sprintf("d%d", index),
			health:   DiskHealthy,
			epoch:    1,
			slots:    make([]string, cfg.SlotsPerDisk),
			reserved: make(map[int]uint64),
		}
		placer.disks = append(placer.disks, disk)
		placer.byDisk[disk.id] = disk
	}
	placer.stats = PlacementStats{
		Disks:      cfg.Disks,
		Generation: 1,
	}
	return placer
}

// Config returns the bounds the placer was built with.
func (p *ReplicaPlacer) Config() PlacementConfig {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg
}

// Generation reports the current state generation.
func (p *ReplicaPlacer) Generation() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.generation
}

// Revision reports the current placement revision.
func (p *ReplicaPlacer) Revision() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.revision
}

// DiskCount reports how many disks the placer holds.
func (p *ReplicaPlacer) DiskCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.disks)
}

// ReplicaCount reports how many replicas carry a placement.
func (p *ReplicaPlacer) ReplicaCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.placements)
}

// Stats returns the counters of the placer.
func (p *ReplicaPlacer) Stats() PlacementStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}

// Audit reconciles the disk table, the slot occupancy and the placement table.
func (p *ReplicaPlacer) Audit() (AuditReport, error) {
	return AuditReport{}, ErrNotImplemented
}

// Configure replaces the bounds without touching disks, placements or health.
// Every bound must be positive, the disk count must equal the disk count the
// placer was built with, the slot count must not shrink below the highest
// occupied slot, the replica ceiling must not be smaller than the placed
// replica count and the eviction budget must stay positive. A successful
// configuration advances the generation.
func (p *ReplicaPlacer) Configure(cfg PlacementConfig) error {
	return ErrNotImplemented
}

// DiskState reports one disk.
func (p *ReplicaPlacer) DiskState(diskID string) (DiskState, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return DiskState{}, false
}

// Disks reports every disk in ascending disk identifier order.
func (p *ReplicaPlacer) Disks() []DiskState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return nil
}

// HealthOf reports the health and occupancy of one disk.
func (p *ReplicaPlacer) HealthOf(diskID string) (HealthReport, error) {
	return HealthReport{}, ErrNotImplemented
}

// Placement reports the placement of one replica.
func (p *ReplicaPlacer) Placement(replicaID string) (Placement, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return Placement{}, false
}

// Placements reports every placement in ascending replica identifier order.
func (p *ReplicaPlacer) Placements() []Placement {
	p.mu.Lock()
	defer p.mu.Unlock()
	return nil
}

// PlacementView reports every placement in ascending replica identifier
// order. The result is a view owned by the caller: changing it must not change
// the placer.
func (p *ReplicaPlacer) PlacementView() []Placement {
	p.mu.Lock()
	defer p.mu.Unlock()
	return nil
}

// Place chooses a disk for one replica. The replica must be non-empty, must not
// already be placed and the replica ceiling must hold one more placement. A
// healthy disk with a free slot is chosen in ascending disk order before any
// degraded disk; a quarantined disk is never chosen. An accepted placement
// advances the revision and the generation.
func (p *ReplicaPlacer) Place(replicaID string) (PlaceReport, error) {
	return PlaceReport{}, ErrNotImplemented
}

// BeginPlace prepares a placement of one replica on one named disk. The disk
// must hold a free slot and must not be quarantined; the replica must be
// non-empty, must not already be placed and must not already have a prepared
// placement (a repeated preparation reports ErrReplicaExists). A prepared
// placement reserves the slot and the disk epoch it observed.
func (p *ReplicaPlacer) BeginPlace(replicaID, diskID string) (PlaceTicket, error) {
	return PlaceTicket{}, ErrNotImplemented
}

// CommitPlace completes one prepared placement. The ticket must be known, the
// disk epoch must still be the epoch the preparation observed, the disk must
// still be usable, the slot must still be reserved for the ticket and the
// replica must still be unplaced. An accepted placement advances the revision
// and the generation.
func (p *ReplicaPlacer) CommitPlace(ticket PlaceTicket) (PlaceReport, error) {
	return PlaceReport{}, ErrNotImplemented
}

// AbortPlace releases the slot one prepared placement reserved. A prepared
// placement that is aborted leaves the disk and the replica count untouched.
func (p *ReplicaPlacer) AbortPlace(ticket PlaceTicket) error {
	return ErrNotImplemented
}

// MarkDegraded marks one healthy disk as degraded. A degraded disk keeps its
// placements but stops being the first choice for new placements. An accepted
// mark advances the disk epoch and the generation.
func (p *ReplicaPlacer) MarkDegraded(diskID string) (HealthReport, error) {
	return HealthReport{}, ErrNotImplemented
}

// Quarantine quarantines one healthy or degraded disk. A quarantined disk
// keeps no new placement: prepared placements against it stop being
// committable and automatic placement skips it. An accepted quarantine advances
// the disk epoch and the generation.
func (p *ReplicaPlacer) Quarantine(diskID string) (HealthReport, error) {
	return HealthReport{}, ErrNotImplemented
}

// Recover returns one degraded or quarantined disk to the healthy state. The
// disk must hold no placement and no prepared placement. An accepted recovery
// advances the disk epoch and the generation.
func (p *ReplicaPlacer) Recover(diskID string) (HealthReport, error) {
	return HealthReport{}, ErrNotImplemented
}

// Release removes the placement of one replica and frees its slot. An accepted
// release advances the revision and the generation.
func (p *ReplicaPlacer) Release(replicaID string) error {
	return ErrNotImplemented
}

// Evict examines at most EvictBudget placements on quarantined disks, oldest
// disk first, and moves each examined placement to a disk that still accepts
// placements. A placement with no destination stays where it is and is
// reported as skipped. A pass that moves something advances the generation.
func (p *ReplicaPlacer) Evict() (EvictReport, error) {
	return EvictReport{}, ErrNotImplemented
}

// Snapshot exports the whole placer state as opaque bytes.
func (p *ReplicaPlacer) Snapshot() ([]byte, error) {
	return nil, ErrNotImplemented
}

// Restore replaces the whole placer state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched, and a
// snapshot whose generation is older than the current one is rejected so the
// state never moves backwards.
func (p *ReplicaPlacer) Restore(data []byte) error {
	return ErrNotImplemented
}
