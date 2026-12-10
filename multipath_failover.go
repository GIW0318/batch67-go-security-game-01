package task

import (
	"errors"
	"sort"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the multipath volume.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrPathMissing     = errors.New("path is not known")
	ErrPathFailed      = errors.New("path is not active")
	ErrPathActive      = errors.New("path is not failed")
	ErrIoMissing       = errors.New("io is not known")
	ErrIoExists        = errors.New("io is already recorded")
	ErrIoComplete      = errors.New("io is already complete")
	ErrIoCapacity      = errors.New("io capacity reached")
	ErrReplayActive    = errors.New("io already has a pending replay")
	ErrReplayLimit     = errors.New("replay budget reached")
	ErrTicketMissing   = errors.New("replay ticket is not pending")
	ErrStaleReplay     = errors.New("replay ticket no longer matches the path")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Path states kept by the volume.
const (
	PathActive = "active"
	PathFailed = "failed"
)

// Io states kept by the volume.
const (
	IoPending   = "pending"
	IoReplaying = "replaying"
	IoComplete  = "complete"
)

// IoConfig bounds one multipath volume. MaxIo counts io records that are not
// complete yet, ReplayBudget counts pending replay tickets and EvictBudget
// counts finished records one eviction pass may drop.
type IoConfig struct {
	MaxIo        int
	ReplayBudget int
	EvictBudget  int
}

// PathInfo is the visible state of one path.
type PathInfo struct {
	Path       int
	State      string
	Epoch      uint64
	InFlight   int
	Completed  int64
	Generation uint64
}

// IoInfo is the visible state of one io record.
type IoInfo struct {
	Io          string
	Path        int
	State       string
	Completions int
	Generation  uint64
}

// IoReceipt is the outcome of one accepted submit, complete or replay.
type IoReceipt struct {
	Io          string
	Path        int
	State       string
	Completions int
	Generation  uint64
}

// ReplayTicket is one replay that has been opened but not settled yet.
type ReplayTicket struct {
	Io         string
	Path       int
	Epoch      uint64
	Generation uint64
}

// EvictReport is the outcome of one bounded eviction pass.
type EvictReport struct {
	Removed    int
	Remaining  int
	Generation uint64
}

// IoAudit reconciles the io table with the per-path completion counters.
type IoAudit struct {
	Outstanding int
	Completed   int
	Paths       int
	Failed      int
	Replays     int
	Consistent  bool
	Generation  uint64
}

// IoStats counts the activity of one volume. Outstanding, Paths, Failed and
// Records are live aggregates; Completes counts accepted Complete calls,
// Replays counts accepted single-phase replays and Commits counts settled
// two-phase replays.
type IoStats struct {
	Outstanding int
	Paths       int
	Failed      int
	Records     int
	Submits     int64
	Completes   int64
	Replays     int64
	Recovered   int64
	Commits     int64
	Evicted     int64
	Rejected    int64
	Generation  uint64
}

// ioPath is one path record. Epoch advances when the path is recovered, which
// invalidates every replay opened while it was failed.
type ioPath struct {
	id        int
	state     string
	epoch     uint64
	completed int64
}

// ioRecord is one io number and its completion ledger.
type ioRecord struct {
	id          string
	origin      int
	current     int
	state       string
	completions int
	generation  uint64
}

// MultipathIo arbitrates paths, io records and replay tickets of a multipath
// volume.
type MultipathIo struct {
	cfg IoConfig

	mu         sync.Mutex
	generation uint64
	paths      map[int]*ioPath
	records    map[string]*ioRecord
	tickets    map[string]*ReplayTicket
	stats      IoStats
}

// NewMultipathIo builds a volume with pathCount active paths, generation 1, no
// io records and no replay tickets. A non-positive path count is treated as
// one path.
func NewMultipathIo(pathCount int, cfg IoConfig) *MultipathIo {
	if pathCount < 1 {
		pathCount = 1
	}
	volume := &MultipathIo{
		cfg:        cfg,
		generation: 1,
		paths:      make(map[int]*ioPath),
		records:    make(map[string]*ioRecord),
		tickets:    make(map[string]*ReplayTicket),
	}
	for id := 1; id <= pathCount; id++ {
		volume.paths[id] = &ioPath{id: id, state: PathActive, epoch: 1}
	}
	volume.stats = IoStats{Paths: pathCount, Generation: 1}
	return volume
}

// Config returns the bounds the volume was built with.
func (m *MultipathIo) Config() IoConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// Generation reports the current volume generation.
func (m *MultipathIo) Generation() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.generation
}

// PathCount reports how many path records the volume holds, failed or active.
func (m *MultipathIo) PathCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.paths)
}

// PathState reports one path record.
func (m *MultipathIo) PathState(path int) (PathInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.paths[path]
	if !ok {
		return PathInfo{}, false
	}
	return m.pathInfoLocked(record), true
}

// PathStates reports every path in ascending path number order.
func (m *MultipathIo) PathStates() []PathInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]int, 0, len(m.paths))
	for id := range m.paths {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	states := make([]PathInfo, 0, len(ids))
	for _, id := range ids {
		states = append(states, m.pathInfoLocked(m.paths[id]))
	}
	return states
}

// PathView reports a detached view of every path. Callers may keep or modify
// the returned slice without changing the volume.
func (m *MultipathIo) PathView() []PathInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]int, 0, len(m.paths))
	for id := range m.paths {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	view := make([]PathInfo, 0, len(ids))
	for _, id := range ids {
		view = append(view, m.pathInfoLocked(m.paths[id]))
	}
	return view
}

// IoState reports one io record.
func (m *MultipathIo) IoState(io string) (IoInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.records[io]
	if !ok {
		return IoInfo{}, false
	}
	return IoInfo{
		Io:          record.id,
		Path:        record.current,
		State:       record.state,
		Completions: record.completions,
		Generation:  record.generation,
	}, true
}

// CompleteCount reports how many completions one io number has been credited
// with.
func (m *MultipathIo) CompleteCount(io string) (int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	record, ok := m.records[io]
	if !ok {
		return 0, false
	}
	return record.completions, true
}

// Outstanding reports how many io records are not complete yet.
func (m *MultipathIo) Outstanding() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	outstanding := 0
	for _, record := range m.records {
		if record.state != IoComplete {
			outstanding++
		}
	}
	return outstanding
}

// ReplayPending reports how many replay tickets are waiting for a commit or an
// abort.
func (m *MultipathIo) ReplayPending() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.tickets)
}

// FailedPaths reports every failed path in ascending order.
func (m *MultipathIo) FailedPaths() []int {
	m.mu.Lock()
	defer m.mu.Unlock()
	failed := make([]int, 0, len(m.paths))
	for id, record := range m.paths {
		if record.state == PathFailed {
			failed = append(failed, id)
		}
	}
	sort.Ints(failed)
	return failed
}

// Stats returns the counters of the volume.
func (m *MultipathIo) Stats() IoStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	stats := m.stats
	stats.Outstanding = 0
	for _, record := range m.records {
		if record.state != IoComplete {
			stats.Outstanding++
		}
	}
	stats.Paths = len(m.paths)
	stats.Failed = 0
	for _, record := range m.paths {
		if record.state == PathFailed {
			stats.Failed++
		}
	}
	stats.Records = len(m.records)
	stats.Generation = m.generation
	return stats
}

// pathInfoLocked builds the visible state of one path. The caller holds the
// lock.
func (m *MultipathIo) pathInfoLocked(record *ioPath) PathInfo {
	inFlight := 0
	for _, io := range m.records {
		if io.state != IoComplete && io.current == record.id {
			inFlight++
		}
	}
	return PathInfo{
		Path:       record.id,
		State:      record.state,
		Epoch:      record.epoch,
		InFlight:   inFlight,
		Completed:  record.completed,
		Generation: m.generation,
	}
}

// Configure replaces the bounds without touching paths or io records. Every
// bound must be positive, MaxIo must not be smaller than the number of
// outstanding io records and ReplayBudget must not be smaller than the number
// of pending replay tickets. A successful configuration advances the
// generation.
func (m *MultipathIo) Configure(cfg IoConfig) error {
	return ErrNotImplemented
}

// Fail marks one active path as failed. New submits, replays and replay
// reservations on the failed path are rejected. The failure does not change
// the path epoch; recovering the path does.
func (m *MultipathIo) Fail(path int) error {
	return ErrNotImplemented
}

// Recover marks one failed path as active again, advances the path epoch and
// the volume generation, and clears the failure marker so the path accepts new
// submits and replays. Recovering an active path is rejected.
func (m *MultipathIo) Recover(path int) error {
	return ErrNotImplemented
}

// Submit records one io number on one active path. The identifier must not be
// empty, must not be recorded yet, the path must be active and the outstanding
// record count must stay within MaxIo.
func (m *MultipathIo) Submit(io string, path int) (IoReceipt, error) {
	return IoReceipt{}, ErrNotImplemented
}

// Complete records the completion of one io number on one path. The io must be
// recorded, the path must be known and the io must not be complete yet. A
// completion that arrives after a replay was opened is still recorded once;
// the replay must then fail to settle.
func (m *MultipathIo) Complete(io string, path int) (IoReceipt, error) {
	return IoReceipt{}, ErrNotImplemented
}

// Replay completes one pending io on one active path in a single phase. The io
// must be recorded, must not be complete, the path must be active and must not
// carry a stale failure marker. A completed io can never be replayed again.
func (m *MultipathIo) Replay(io string, path int) (IoReceipt, error) {
	return IoReceipt{}, ErrNotImplemented
}

// BeginReplay opens a two-phase replay for one pending io on one active path.
// The io must not be complete, must not already hold a replay ticket, the path
// must be active and the pending ticket count must stay within ReplayBudget.
// The ticket records the path epoch and the volume generation.
func (m *MultipathIo) BeginReplay(io string, path int) (ReplayTicket, error) {
	return ReplayTicket{}, ErrNotImplemented
}

// CommitReplay settles one open replay. The ticket must still be pending, the
// io must still be incomplete, the path must still be active and both the path
// epoch and the volume generation must still match the ticket. A ticket whose
// io completed in the meantime, or whose path or generation changed, is
// dropped and rejected.
func (m *MultipathIo) CommitReplay(ticket ReplayTicket) (IoReceipt, error) {
	return IoReceipt{}, ErrNotImplemented
}

// AbortReplay drops one open replay and returns its io to the pending state. A
// ticket that is not pending is rejected.
func (m *MultipathIo) AbortReplay(ticket ReplayTicket) error {
	return ErrNotImplemented
}

// Evict drops at most EvictBudget complete io records, oldest identifier
// first, and leaves pending or replaying records untouched. A pass that drops
// at least one record advances the generation; an empty pass changes nothing.
func (m *MultipathIo) Evict() (EvictReport, error) {
	return EvictReport{}, ErrNotImplemented
}

// Audit reconciles the io table with the per-path completion counters: every
// complete io must be counted exactly once, every non-complete io must belong
// to a known path and every pending replay must point at an incomplete io.
func (m *MultipathIo) Audit() (IoAudit, error) {
	return IoAudit{}, ErrNotImplemented
}

// Snapshot exports the volume as opaque bytes.
func (m *MultipathIo) Snapshot() ([]byte, error) {
	return nil, ErrNotImplemented
}

// Restore replaces the whole volume state with one snapshot atomically. A
// snapshot that is older than the live completion ledger or generation is
// rejected, a malformed payload is rejected and both leave the current state
// untouched.
func (m *MultipathIo) Restore(data []byte) error {
	return ErrNotImplemented
}
