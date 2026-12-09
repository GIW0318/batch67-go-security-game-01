package task

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while validating configuration, marking pages dirty,
// reserving writeback slots, running writeback batches and restoring snapshots.
var (
	ErrBadConfig            = errors.New("page writeback gate: invalid configuration")
	ErrBadPage              = errors.New("page writeback gate: invalid page identity")
	ErrBadSize              = errors.New("page writeback gate: invalid dirty size")
	ErrPageLimit            = errors.New("page writeback gate: page table limit reached")
	ErrPageNotFound         = errors.New("page writeback gate: page not tracked")
	ErrPageClean            = errors.New("page writeback gate: page is not dirty")
	ErrStaleGeneration      = errors.New("page writeback gate: stale page generation")
	ErrAlreadyReserved      = errors.New("page writeback gate: page already reserved")
	ErrReservationLimit     = errors.New("page writeback gate: reservation table limit reached")
	ErrReservationNotFound  = errors.New("page writeback gate: reservation not found")
	ErrReservationState     = errors.New("page writeback gate: reservation is not held")
	ErrBadBatch             = errors.New("page writeback gate: empty writeback batch")
	ErrBatchTooLarge        = errors.New("page writeback gate: batch exceeds the page cap")
	ErrDuplicateReservation = errors.New("page writeback gate: duplicate reservation in one batch")
	ErrBatchNotFound        = errors.New("page writeback gate: batch not found")
	ErrBatchClosed          = errors.New("page writeback gate: batch already finished")
	ErrBatchStale           = errors.New("page writeback gate: batch invalidated by a newer page generation")
	ErrStaleHandle          = errors.New("page writeback gate: handle issued before the last restore")
	ErrBadSnapshot          = errors.New("page writeback gate: snapshot rejected")
	ErrClockBackwards       = errors.New("page writeback gate: clock moved backwards")
)

const (
	MaxReservationTable = 4096
	MaxPageTable        = 65536
	MaxBatchPages       = 256
	SnapshotVersion     = 1
)

type PageID struct {
	File  string
	Index uint64
}

func (p PageID) String() string { return fmt.Sprintf("%s#%d", p.File, p.Index) }

type PageState uint8

const (
	PageUnknown PageState = iota
	PageClean
	PageDirty
	PageReserved
	PageWriting
)

func (s PageState) String() string {
	switch s {
	case PageClean:
		return "clean"
	case PageDirty:
		return "dirty"
	case PageReserved:
		return "reserved"
	case PageWriting:
		return "writing"
	default:
		return "unknown"
	}
}

type ReservationState uint8

const (
	ReservationUnknown ReservationState = iota
	ReservationHeld
	ReservationWriting
	ReservationReleased
)

func (s ReservationState) String() string {
	switch s {
	case ReservationHeld:
		return "held"
	case ReservationWriting:
		return "writing"
	case ReservationReleased:
		return "released"
	default:
		return "unknown"
	}
}

type BatchState uint8

const (
	BatchUnknown BatchState = iota
	BatchOpen
	BatchCompleted
	BatchFailed
	BatchStale
)

func (s BatchState) String() string {
	switch s {
	case BatchOpen:
		return "open"
	case BatchCompleted:
		return "completed"
	case BatchFailed:
		return "failed"
	case BatchStale:
		return "stale"
	default:
		return "unknown"
	}
}

type GateConfig struct {
	MaxReservations int
	MaxPages        int
	MaxBatchPages   int
}

type PageRecord struct {
	Page          PageID
	State         PageState
	Generation    uint64
	DirtyBytes    int64
	ReservationID uint64
	LastDirtyAt   int64
}

type Reservation struct {
	ID         uint64
	Page       PageID
	Generation uint64
	State      ReservationState
	Epoch      uint64
	ReservedAt int64
}

type WritebackBatch struct {
	ID             uint64
	Pages          []PageID
	ReservationIDs []uint64
	Generation     uint64
	Epoch          uint64
	StartedAt      int64
	State          BatchState
}

type BatchOutcome struct {
	BatchID    uint64
	Pages      int
	Cleaned    int
	Returned   int
	Generation uint64
	State      BatchState
}

type GateStats struct {
	Pages         int
	DirtyPages    int
	Reservations  int
	Batches       int
	Reserved      uint64
	Released      uint64
	Reclaimed     uint64
	Completed     uint64
	Failed        uint64
	CleanedPages  uint64
	Rejected      uint64
	StaleRejected uint64
	LateRejected  uint64
}

type GateSnapshot struct {
	Version           int
	Config            GateConfig
	Epoch             uint64
	Now               int64
	NextReservationID uint64
	NextBatchID       uint64
	Pages             []PageRecord
	Reservations      []Reservation
	Batches           []WritebackBatch
	Stats             GateStats
}

type PageWritebackReservationGate struct {
	cfg               GateConfig
	mu                sync.Mutex
	epoch             uint64
	now               int64
	nextReservationID uint64
	nextBatchID       uint64
	pages             map[PageID]PageRecord
	reservations      map[uint64]Reservation
	batches           map[uint64]WritebackBatch
	stats             GateStats
}

func normalizeGateConfig(cfg GateConfig) (GateConfig, error) {
	if cfg.MaxReservations == 0 {
		cfg.MaxReservations = MaxReservationTable
	} else if cfg.MaxReservations < 0 || cfg.MaxReservations > MaxReservationTable {
		return cfg, ErrBadConfig
	}
	if cfg.MaxPages == 0 {
		cfg.MaxPages = MaxPageTable
	} else if cfg.MaxPages < 0 || cfg.MaxPages > MaxPageTable {
		return cfg, ErrBadConfig
	}
	if cfg.MaxBatchPages == 0 {
		cfg.MaxBatchPages = MaxBatchPages
	} else if cfg.MaxBatchPages < 0 || cfg.MaxBatchPages > MaxBatchPages {
		return cfg, ErrBadConfig
	}
	return cfg, nil
}

func validPageID(id PageID) bool {
	return strings.TrimSpace(id.File) != ""
}

func comparePageID(left, right PageID) int {
	if left.File != right.File {
		if left.File < right.File {
			return -1
		}
		return 1
	}
	switch {
	case left.Index < right.Index:
		return -1
	case left.Index > right.Index:
		return 1
	default:
		return 0
	}
}

func cloneBatch(batch WritebackBatch) WritebackBatch {
	clone := batch
	clone.Pages = append([]PageID(nil), batch.Pages...)
	clone.ReservationIDs = append([]uint64(nil), batch.ReservationIDs...)
	return clone
}

func NewPageWritebackReservationGate(cfg GateConfig) (*PageWritebackReservationGate, error) {
	normalized, err := normalizeGateConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &PageWritebackReservationGate{
		cfg:               normalized,
		nextReservationID: 1,
		nextBatchID:       1,
		pages:             make(map[PageID]PageRecord),
		reservations:      make(map[uint64]Reservation),
		batches:           make(map[uint64]WritebackBatch),
	}, nil
}

func (g *PageWritebackReservationGate) Config() GateConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

func (g *PageWritebackReservationGate) Now() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now
}

func (g *PageWritebackReservationGate) Epoch() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.epoch
}

func (g *PageWritebackReservationGate) Advance(now int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now < g.now {
		return ErrClockBackwards
	}
	g.now = now
	return nil
}

func (g *PageWritebackReservationGate) liveReservationCountLocked() int {
	live := 0
	for _, reservation := range g.reservations {
		if reservation.State == ReservationHeld || reservation.State == ReservationWriting {
			live++
		}
	}
	return live
}

func (g *PageWritebackReservationGate) statsSnapshotLocked() GateStats {
	stats := g.stats
	stats.Pages = len(g.pages)
	stats.Reservations = g.liveReservationCountLocked()
	stats.Batches = len(g.batches)
	dirtyPages := 0
	for _, page := range g.pages {
		if page.State != PageClean {
			dirtyPages++
		}
	}
	stats.DirtyPages = dirtyPages
	return stats
}

func (g *PageWritebackReservationGate) reclaimReservationLocked(id uint64) bool {
	reservation, ok := g.reservations[id]
	if !ok {
		return false
	}
	if reservation.State != ReservationHeld && reservation.State != ReservationWriting {
		return false
	}
	reservation.State = ReservationReleased
	g.reservations[id] = reservation
	g.stats.Reclaimed++
	return true
}

func (g *PageWritebackReservationGate) findOpenBatchForReservationLocked(id uint64) (WritebackBatch, bool) {
	for _, batch := range g.batches {
		if batch.State != BatchOpen {
			continue
		}
		for _, reservationID := range batch.ReservationIDs {
			if reservationID == id {
				return batch, true
			}
		}
	}
	return WritebackBatch{}, false
}

func (g *PageWritebackReservationGate) invalidateBatchLocked(batch WritebackBatch) {
	batch.State = BatchStale
	g.batches[batch.ID] = batch

	for _, reservationID := range batch.ReservationIDs {
		g.reclaimReservationLocked(reservationID)
	}
	for _, pageID := range batch.Pages {
		page := g.pages[pageID]
		page.State = PageDirty
		page.ReservationID = 0
		g.pages[pageID] = page
	}
}

func (g *PageWritebackReservationGate) MarkDirty(id PageID, size int64) (PageRecord, error) {
	if !validPageID(id) {
		return PageRecord{}, ErrBadPage
	}
	if size <= 0 {
		return PageRecord{}, ErrBadSize
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	page, exists := g.pages[id]
	if !exists {
		if len(g.pages) >= g.cfg.MaxPages {
			g.stats.Rejected++
			return PageRecord{}, ErrPageLimit
		}
		page = PageRecord{
			Page:        id,
			State:       PageDirty,
			Generation:  1,
			DirtyBytes:  size,
			LastDirtyAt: g.now,
		}
		g.pages[id] = page
		return page, nil
	}

	oldReservationID := page.ReservationID
	page.Generation++
	page.DirtyBytes = size
	page.LastDirtyAt = g.now
	page.State = PageDirty
	page.ReservationID = 0
	g.pages[id] = page

	if oldReservationID != 0 {
		reservation, ok := g.reservations[oldReservationID]
		if ok && (reservation.State == ReservationHeld || reservation.State == ReservationWriting) {
			if reservation.State == ReservationWriting {
				if batch, found := g.findOpenBatchForReservationLocked(oldReservationID); found {
					g.invalidateBatchLocked(batch)
				} else {
					g.reclaimReservationLocked(oldReservationID)
				}
			} else {
				g.reclaimReservationLocked(oldReservationID)
			}
		}
	}

	return g.pages[id], nil
}

func (g *PageWritebackReservationGate) Reserve(id PageID, generation uint64) (Reservation, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	page, ok := g.pages[id]
	if !ok {
		g.stats.Rejected++
		return Reservation{}, ErrPageNotFound
	}
	if generation != page.Generation {
		g.stats.Rejected++
		g.stats.StaleRejected++
		return Reservation{}, ErrStaleGeneration
	}
	if page.State == PageClean {
		g.stats.Rejected++
		return Reservation{}, ErrPageClean
	}
	if page.ReservationID != 0 || page.State == PageReserved || page.State == PageWriting {
		g.stats.Rejected++
		return Reservation{}, ErrAlreadyReserved
	}
	if g.liveReservationCountLocked() >= g.cfg.MaxReservations {
		g.stats.Rejected++
		return Reservation{}, ErrReservationLimit
	}

	idValue := g.nextReservationID
	g.nextReservationID++
	reservation := Reservation{
		ID:         idValue,
		Page:       id,
		Generation: page.Generation,
		State:      ReservationHeld,
		Epoch:      g.epoch,
		ReservedAt: g.now,
	}
	g.reservations[idValue] = reservation

	page.State = PageReserved
	page.ReservationID = idValue
	g.pages[id] = page
	g.stats.Reserved++
	return reservation, nil
}

func (g *PageWritebackReservationGate) ReleaseReservation(handle Reservation) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if handle.Epoch != g.epoch {
		g.stats.Rejected++
		g.stats.StaleRejected++
		return ErrStaleHandle
	}

	reservation, ok := g.reservations[handle.ID]
	if !ok {
		g.stats.Rejected++
		return ErrReservationNotFound
	}
	if reservation.State != ReservationHeld {
		g.stats.Rejected++
		return ErrReservationState
	}

	reservation.State = ReservationReleased
	g.reservations[reservation.ID] = reservation
	g.stats.Released++

	page := g.pages[reservation.Page]
	page.State = PageDirty
	page.ReservationID = 0
	g.pages[reservation.Page] = page
	return nil
}

type batchStartEntry struct {
	handle      Reservation
	reservation Reservation
	page        PageRecord
}

func (g *PageWritebackReservationGate) StartBatch(handles []Reservation) (WritebackBatch, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if len(handles) == 0 {
		g.stats.Rejected++
		return WritebackBatch{}, ErrBadBatch
	}
	if len(handles) > g.cfg.MaxBatchPages {
		g.stats.Rejected++
		return WritebackBatch{}, ErrBatchTooLarge
	}

	seenIDs := make(map[uint64]struct{}, len(handles))
	entries := make([]batchStartEntry, 0, len(handles))
	for _, handle := range handles {
		if handle.Epoch != g.epoch {
			g.stats.Rejected++
			g.stats.StaleRejected++
			return WritebackBatch{}, ErrStaleHandle
		}
		if _, duplicate := seenIDs[handle.ID]; duplicate {
			g.stats.Rejected++
			return WritebackBatch{}, ErrDuplicateReservation
		}
		seenIDs[handle.ID] = struct{}{}

		reservation, ok := g.reservations[handle.ID]
		if !ok {
			g.stats.Rejected++
			return WritebackBatch{}, ErrReservationNotFound
		}
		if reservation.State != ReservationHeld {
			g.stats.Rejected++
			return WritebackBatch{}, ErrReservationState
		}

		page, ok := g.pages[handle.Page]
		if !ok || reservation.Page != handle.Page || page.Page != handle.Page {
			g.stats.Rejected++
			return WritebackBatch{}, ErrPageNotFound
		}
		if page.ReservationID != handle.ID || page.State != PageReserved {
			g.stats.Rejected++
			return WritebackBatch{}, ErrReservationState
		}
		if handle.Generation != page.Generation || reservation.Generation != page.Generation {
			g.stats.Rejected++
			g.stats.StaleRejected++
			return WritebackBatch{}, ErrStaleGeneration
		}

		entries = append(entries, batchStartEntry{
			handle:      handle,
			reservation: reservation,
			page:        page,
		})
	}

	batchID := g.nextBatchID
	g.nextBatchID++
	pages := make([]PageID, len(entries))
	reservationIDs := make([]uint64, len(entries))
	maxGeneration := uint64(0)
	for index, entry := range entries {
		pages[index] = entry.page.Page
		reservationIDs[index] = entry.reservation.ID
		if entry.page.Generation > maxGeneration {
			maxGeneration = entry.page.Generation
		}
	}

	batch := WritebackBatch{
		ID:             batchID,
		Pages:          pages,
		ReservationIDs: reservationIDs,
		Generation:     maxGeneration,
		Epoch:          g.epoch,
		StartedAt:      g.now,
		State:          BatchOpen,
	}
	g.batches[batchID] = batch

	for _, entry := range entries {
		reservation := g.reservations[entry.reservation.ID]
		reservation.State = ReservationWriting
		g.reservations[entry.reservation.ID] = reservation

		page := g.pages[entry.page.Page]
		page.State = PageWriting
		g.pages[entry.page.Page] = page
	}

	return cloneBatch(batch), nil
}

func (g *PageWritebackReservationGate) CompleteBatch(handle WritebackBatch, success bool) (BatchOutcome, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if handle.Epoch != g.epoch {
		g.stats.Rejected++
		g.stats.StaleRejected++
		return BatchOutcome{}, ErrStaleHandle
	}

	batch, ok := g.batches[handle.ID]
	if !ok {
		g.stats.Rejected++
		return BatchOutcome{}, ErrBatchNotFound
	}
	if len(batch.Pages) == 0 || len(batch.Pages) != len(batch.ReservationIDs) {
		g.stats.Rejected++
		return BatchOutcome{}, ErrBatchNotFound
	}

	switch batch.State {
	case BatchCompleted, BatchFailed:
		g.stats.Rejected++
		return BatchOutcome{}, ErrBatchClosed
	case BatchStale:
		g.stats.Rejected++
		g.stats.LateRejected++
		return BatchOutcome{}, ErrBatchStale
	case BatchOpen:
	default:
		g.stats.Rejected++
		return BatchOutcome{}, ErrBatchClosed
	}

	for index, reservationID := range batch.ReservationIDs {
		reservation, ok := g.reservations[reservationID]
		pageID := batch.Pages[index]
		page, pageOK := g.pages[pageID]
		if !ok || !pageOK || reservation.Page != pageID ||
			page.ReservationID != reservationID || page.State != PageWriting ||
			reservation.State != ReservationWriting || reservation.Generation != page.Generation {
			g.invalidateBatchLocked(batch)
			g.stats.Rejected++
			g.stats.LateRejected++
			return BatchOutcome{}, ErrBatchStale
		}
	}

	outcome := BatchOutcome{
		BatchID:    batch.ID,
		Pages:      len(batch.Pages),
		Generation: batch.Generation,
	}

	if success {
		for index, reservationID := range batch.ReservationIDs {
			pageID := batch.Pages[index]
			page := g.pages[pageID]
			page.State = PageClean
			page.DirtyBytes = 0
			page.ReservationID = 0
			g.pages[pageID] = page

			reservation := g.reservations[reservationID]
			reservation.State = ReservationReleased
			g.reservations[reservationID] = reservation
			g.stats.CleanedPages++
		}
		batch.State = BatchCompleted
		g.batches[batch.ID] = batch
		g.stats.Completed++
		outcome.Cleaned = len(batch.Pages)
		outcome.State = BatchCompleted
		return outcome, nil
	}

	for index, reservationID := range batch.ReservationIDs {
		pageID := batch.Pages[index]
		page := g.pages[pageID]
		page.State = PageReserved
		page.ReservationID = reservationID
		g.pages[pageID] = page

		reservation := g.reservations[reservationID]
		reservation.State = ReservationHeld
		g.reservations[reservationID] = reservation
	}
	batch.State = BatchFailed
	g.batches[batch.ID] = batch
	g.stats.Failed++
	outcome.Returned = len(batch.Pages)
	outcome.State = BatchFailed
	return outcome, nil
}

func (g *PageWritebackReservationGate) Snapshot() (GateSnapshot, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	pages := make([]PageRecord, 0, len(g.pages))
	for _, page := range g.pages {
		pages = append(pages, page)
	}
	sort.Slice(pages, func(i, j int) bool {
		return comparePageID(pages[i].Page, pages[j].Page) < 0
	})

	reservations := make([]Reservation, 0, len(g.reservations))
	for _, reservation := range g.reservations {
		reservations = append(reservations, reservation)
	}
	sort.Slice(reservations, func(i, j int) bool {
		return reservations[i].ID < reservations[j].ID
	})

	batches := make([]WritebackBatch, 0, len(g.batches))
	for _, batch := range g.batches {
		batches = append(batches, cloneBatch(batch))
	}
	sort.Slice(batches, func(i, j int) bool {
		return batches[i].ID < batches[j].ID
	})

	return GateSnapshot{
		Version:           SnapshotVersion,
		Config:            g.cfg,
		Epoch:             g.epoch,
		Now:               g.now,
		NextReservationID: g.nextReservationID,
		NextBatchID:       g.nextBatchID,
		Pages:             pages,
		Reservations:      reservations,
		Batches:           batches,
		Stats:             g.statsSnapshotLocked(),
	}, nil
}

func validateSnapshot(snapshot GateSnapshot, currentConfig GateConfig) (map[PageID]PageRecord, map[uint64]Reservation, map[uint64]WritebackBatch, error) {
	if snapshot.Version != SnapshotVersion || snapshot.Config != currentConfig {
		return nil, nil, nil, ErrBadSnapshot
	}
	if snapshot.Now < 0 || snapshot.NextReservationID == 0 || snapshot.NextBatchID == 0 {
		return nil, nil, nil, ErrBadSnapshot
	}
	if len(snapshot.Pages) > currentConfig.MaxPages {
		return nil, nil, nil, ErrBadSnapshot
	}

	pages := make(map[PageID]PageRecord, len(snapshot.Pages))
	for _, page := range snapshot.Pages {
		if !validPageID(page.Page) || page.Generation == 0 || page.State < PageUnknown || page.State > PageWriting {
			return nil, nil, nil, ErrBadSnapshot
		}
		if page.LastDirtyAt < 0 {
			return nil, nil, nil, ErrBadSnapshot
		}
		switch page.State {
		case PageClean:
			if page.DirtyBytes != 0 || page.ReservationID != 0 {
				return nil, nil, nil, ErrBadSnapshot
			}
		case PageDirty:
			if page.DirtyBytes <= 0 || page.ReservationID != 0 {
				return nil, nil, nil, ErrBadSnapshot
			}
		case PageReserved, PageWriting:
			if page.DirtyBytes <= 0 || page.ReservationID == 0 {
				return nil, nil, nil, ErrBadSnapshot
			}
		}
		if _, exists := pages[page.Page]; exists {
			return nil, nil, nil, ErrBadSnapshot
		}
		pages[page.Page] = page
	}
	if snapshot.NextReservationID <= maxReservationID(snapshot.Reservations) || snapshot.NextBatchID <= maxBatchID(snapshot.Batches) {
		return nil, nil, nil, ErrBadSnapshot
	}

	reservations := make(map[uint64]Reservation, len(snapshot.Reservations))
	liveReservations := 0
	for _, reservation := range snapshot.Reservations {
		if reservation.ID == 0 || reservation.State < ReservationUnknown || reservation.State > ReservationReleased {
			return nil, nil, nil, ErrBadSnapshot
		}
		if reservation.Generation == 0 || reservation.Epoch != snapshot.Epoch {
			return nil, nil, nil, ErrBadSnapshot
		}
		page, exists := pages[reservation.Page]
		if !exists {
			return nil, nil, nil, ErrBadSnapshot
		}
		if reservation.State == ReservationHeld || reservation.State == ReservationWriting {
			if reservation.Generation != page.Generation {
				return nil, nil, nil, ErrBadSnapshot
			}
		} else if reservation.Generation > page.Generation {
			return nil, nil, nil, ErrBadSnapshot
		}
		switch reservation.State {
		case ReservationHeld:
			liveReservations++
			if page.State != PageReserved || page.ReservationID != reservation.ID {
				return nil, nil, nil, ErrBadSnapshot
			}
		case ReservationWriting:
			liveReservations++
			if page.State != PageWriting || page.ReservationID != reservation.ID {
				return nil, nil, nil, ErrBadSnapshot
			}
		case ReservationReleased:
			if page.ReservationID == reservation.ID {
				return nil, nil, nil, ErrBadSnapshot
			}
		}
		if _, exists := reservations[reservation.ID]; exists {
			return nil, nil, nil, ErrBadSnapshot
		}
		reservations[reservation.ID] = reservation
	}
	if liveReservations > currentConfig.MaxReservations {
		return nil, nil, nil, ErrBadSnapshot
	}

	batches := make(map[uint64]WritebackBatch, len(snapshot.Batches))
	openReservationBatches := make(map[uint64]uint64)
	for _, batch := range snapshot.Batches {
		if batch.ID == 0 || batch.State < BatchUnknown || batch.State > BatchStale || batch.Epoch != snapshot.Epoch {
			return nil, nil, nil, ErrBadSnapshot
		}
		if len(batch.Pages) == 0 || len(batch.Pages) != len(batch.ReservationIDs) || len(batch.Pages) > currentConfig.MaxBatchPages {
			return nil, nil, nil, ErrBadSnapshot
		}
		if _, exists := batches[batch.ID]; exists {
			return nil, nil, nil, ErrBadSnapshot
		}

		seenPages := make(map[PageID]struct{}, len(batch.Pages))
		seenReservations := make(map[uint64]struct{}, len(batch.ReservationIDs))
		maxGeneration := uint64(0)
		for index, pageID := range batch.Pages {
			reservationID := batch.ReservationIDs[index]
			if _, duplicatePage := seenPages[pageID]; duplicatePage {
				return nil, nil, nil, ErrBadSnapshot
			}
			seenPages[pageID] = struct{}{}
			if _, duplicateReservation := seenReservations[reservationID]; duplicateReservation {
				return nil, nil, nil, ErrBadSnapshot
			}
			seenReservations[reservationID] = struct{}{}

			page, pageExists := pages[pageID]
			reservation, reservationExists := reservations[reservationID]
			if !pageExists || !reservationExists || reservation.Page != pageID {
				return nil, nil, nil, ErrBadSnapshot
			}
			if reservation.Generation > maxGeneration {
				maxGeneration = reservation.Generation
			}
			if batch.State == BatchOpen {
				if reservation.State != ReservationWriting || page.State != PageWriting || page.ReservationID != reservationID {
					return nil, nil, nil, ErrBadSnapshot
				}
				if previousBatch, reused := openReservationBatches[reservationID]; reused && previousBatch != batch.ID {
					return nil, nil, nil, ErrBadSnapshot
				}
				openReservationBatches[reservationID] = batch.ID
			}
		}
		if batch.Generation != maxGeneration {
			return nil, nil, nil, ErrBadSnapshot
		}

		copied := cloneBatch(batch)
		batches[batch.ID] = copied
	}

	for id, reservation := range reservations {
		if reservation.State != ReservationWriting {
			continue
		}
		batchID, ok := openReservationBatches[id]
		if !ok {
			return nil, nil, nil, ErrBadSnapshot
		}
		batch := batches[batchID]
		found := false
		for _, reservationID := range batch.ReservationIDs {
			if reservationID == id {
				found = true
				break
			}
		}
		if !found {
			return nil, nil, nil, ErrBadSnapshot
		}
	}

	return pages, reservations, batches, nil
}

func maxReservationID(reservations []Reservation) uint64 {
	var maximum uint64
	for _, reservation := range reservations {
		if reservation.ID > maximum {
			maximum = reservation.ID
		}
	}
	return maximum
}

func maxBatchID(batches []WritebackBatch) uint64 {
	var maximum uint64
	for _, batch := range batches {
		if batch.ID > maximum {
			maximum = batch.ID
		}
	}
	return maximum
}

func (g *PageWritebackReservationGate) Restore(snapshot GateSnapshot) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	pages, reservations, batches, err := validateSnapshot(snapshot, g.cfg)
	if err != nil {
		return err
	}

	newEpoch := g.epoch + 1
	g.cfg = snapshot.Config
	g.now = snapshot.Now
	g.epoch = newEpoch
	g.nextReservationID = snapshot.NextReservationID
	g.nextBatchID = snapshot.NextBatchID
	g.pages = pages
	g.reservations = reservations
	g.batches = batches
	g.stats = snapshot.Stats

	for id, reservation := range g.reservations {
		reservation.Epoch = newEpoch
		g.reservations[id] = reservation
	}
	for id, batch := range g.batches {
		batch.Epoch = newEpoch
		g.batches[id] = batch
	}
	return nil
}

func (g *PageWritebackReservationGate) PageFor(id PageID) (PageRecord, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	page, ok := g.pages[id]
	return page, ok
}

func (g *PageWritebackReservationGate) ReservationFor(id uint64) (Reservation, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	reservation, ok := g.reservations[id]
	return reservation, ok
}

func (g *PageWritebackReservationGate) BatchFor(id uint64) (WritebackBatch, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	batch, ok := g.batches[id]
	if !ok {
		return WritebackBatch{}, false
	}
	return cloneBatch(batch), true
}

func (g *PageWritebackReservationGate) Stats() GateStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.statsSnapshotLocked()
}

func (g *PageWritebackReservationGate) Usage() (used, capacity int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.liveReservationCountLocked(), g.cfg.MaxReservations
}

func (g *PageWritebackReservationGate) Pages() []PageRecord {
	g.mu.Lock()
	defer g.mu.Unlock()
	pages := make([]PageRecord, 0, len(g.pages))
	for _, page := range g.pages {
		pages = append(pages, page)
	}
	sort.Slice(pages, func(i, j int) bool {
		return comparePageID(pages[i].Page, pages[j].Page) < 0
	})
	return pages
}

func (g *PageWritebackReservationGate) DirtyPages() []PageRecord {
	g.mu.Lock()
	defer g.mu.Unlock()
	pages := make([]PageRecord, 0, len(g.pages))
	for _, page := range g.pages {
		if page.State != PageClean {
			pages = append(pages, page)
		}
	}
	sort.Slice(pages, func(i, j int) bool {
		return comparePageID(pages[i].Page, pages[j].Page) < 0
	})
	return pages
}

func (g *PageWritebackReservationGate) Reservations() []Reservation {
	g.mu.Lock()
	defer g.mu.Unlock()
	reservations := make([]Reservation, 0, len(g.reservations))
	for _, reservation := range g.reservations {
		reservations = append(reservations, reservation)
	}
	sort.Slice(reservations, func(i, j int) bool {
		return reservations[i].ID < reservations[j].ID
	})
	return reservations
}

func (g *PageWritebackReservationGate) Batches() []WritebackBatch {
	g.mu.Lock()
	defer g.mu.Unlock()
	batches := make([]WritebackBatch, 0, len(g.batches))
	for _, batch := range g.batches {
		batches = append(batches, cloneBatch(batch))
	}
	sort.Slice(batches, func(i, j int) bool {
		return batches[i].ID < batches[j].ID
	})
	return batches
}
