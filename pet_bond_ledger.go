package task

import (
	"container/heap"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

// errNotImplemented is retained from the starter for compatibility.
var errNotImplemented = errors.New("not implemented")

// Errors reported while recruiting, feeding, boarding and leasing pets.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrPetExists       = errors.New("pet already exists")
	ErrPetMissing      = errors.New("pet not found")
	ErrPetState        = errors.New("pet is not in a usable state")
	ErrPetLimit        = errors.New("pet limit reached")
	ErrPetBusy         = errors.New("pet is boarded or leased")
	ErrCageExists      = errors.New("cage already exists")
	ErrCageMissing     = errors.New("cage not found")
	ErrCageState       = errors.New("cage is not in a usable state")
	ErrCageFull        = errors.New("cage already holds a pet")
	ErrCageLimit       = errors.New("cage limit reached")
	ErrFeedBudget      = errors.New("daily feed budget exhausted")
	ErrBondShort       = errors.New("not enough bond points")
	ErrTierMax         = errors.New("bond tier is already at the maximum")
	ErrKeeperBusy      = errors.New("keeper already holds a lease")
	ErrDayBackwards    = errors.New("day does not move forward")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

const (
	PetKept     = "kept"
	PetBoarded  = "boarded"
	PetLeased   = "leased"
	PetReleased = "released"
)

const (
	CageOpen     = "open"
	CageOccupied = "occupied"
	CageClosed   = "closed"
)

const (
	snapshotVersion   = 1
	maxReclaimRecords = 32
)

type BondConfig struct {
	MaxPets       int
	MaxCages      int
	DailyFeed     int
	ReclaimBudget int
	MaxTier       int
	TierStep      int
	LeaseDays     int
}

type PetRequest struct {
	PetID   string
	OwnerID string
	Species string
}

type Pet struct {
	PetID      string
	OwnerID    string
	Species    string
	Bond       int
	Tier       int
	KeeperID   string
	CageID     string
	State      string
	LeaseUntil uint64
	Sequence   uint64
	Generation uint64
}

type Cage struct {
	CageID     string
	OwnerID    string
	PetID      string
	State      string
	Expires    uint64
	Sequence   uint64
	Generation uint64
}

type ReclaimReport struct {
	Day        uint64
	Examined   int
	Reclaimed  int
	Retained   int
	BudgetLeft int
	Generation uint64
}

type CompactionReport struct {
	PetsBefore   int
	PetsAfter    int
	CagesBefore  int
	CagesAfter   int
	PetsDropped  int
	CagesDropped int
	Generation   uint64
}

type PetBondStats struct {
	Live           int
	Kept           int
	Boarded        int
	Leased         int
	Cages          int
	BondTotal      int
	Recruited      int64
	Fed            int64
	Spent          int64
	Promoted       int64
	Released       int64
	LeasesStarted  int64
	LeasesReturned int64
	LeasesExpired  int64
	Rejected       int64
	Generation     uint64
}

type petRecord struct {
	pet         Pet
	order       uint64
	closed      bool
	custodyPrev *petRecord
	custodyNext *petRecord
	rankIndex   int
}

type cageRecord struct {
	cage   Cage
	order  uint64
	closed bool
}

type keeperLeaseKey struct {
	keeperID string
	ownerID  string
}

type PetBondLedger struct {
	cfg BondConfig

	mu         sync.Mutex
	day        uint64
	generation uint64
	sequence   uint64
	feedUsed   int
	cursor     uint64

	pets         map[string]*petRecord
	cages        map[string]*cageRecord
	byOwner      map[string][]string
	byCage       map[string]string
	keeperLeases map[keeperLeaseKey]string

	custodyHead  *petRecord
	custodyTail  *petRecord
	scanCursor   *petRecord
	custodyCount int
	rankHeap     rankHeap

	stats PetBondStats
}

func NewPetBondLedger(cfg BondConfig) *PetBondLedger {
	return &PetBondLedger{
		cfg:          cfg,
		generation:   1,
		pets:         make(map[string]*petRecord),
		cages:        make(map[string]*cageRecord),
		byOwner:      make(map[string][]string),
		byCage:       make(map[string]string),
		keeperLeases: make(map[keeperLeaseKey]string),
		rankHeap:     make(rankHeap, 0),
		stats:        PetBondStats{Generation: 1},
	}
}

func (l *PetBondLedger) Config() BondConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

func (l *PetBondLedger) Configure(cfg BondConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validBondConfig(cfg) {
		return l.rejectLocked(ErrInvalidArgument)
	}
	l.cfg = cfg
	l.generation++
	l.stats.Generation = l.generation
	return nil
}

func (l *PetBondLedger) Day() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.day
}

func (l *PetBondLedger) AdvanceDay(day uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if day < l.day {
		return ErrDayBackwards
	}
	l.day = day
	l.feedUsed = 0
	return nil
}

func (l *PetBondLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

func (l *PetBondLedger) Recruit(req PetRequest) (Pet, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if isBlankID(req.PetID) || isBlankID(req.OwnerID) || isBlankID(req.Species) {
		return Pet{}, l.rejectLocked(ErrInvalidArgument)
	}
	if !validBondConfig(l.cfg) {
		return Pet{}, l.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := l.pets[req.PetID]; exists {
		return Pet{}, l.rejectLocked(ErrPetExists)
	}
	if l.stats.Live >= l.cfg.MaxPets {
		return Pet{}, l.rejectLocked(ErrPetLimit)
	}

	l.sequence++
	pet := Pet{
		PetID:      req.PetID,
		OwnerID:    req.OwnerID,
		Species:    req.Species,
		State:      PetKept,
		Sequence:   l.sequence,
		Generation: l.generation,
	}
	record := &petRecord{pet: pet, order: pet.Sequence}
	l.pets[pet.PetID] = record
	l.byOwner[pet.OwnerID] = append(l.byOwner[pet.OwnerID], pet.PetID)
	heap.Push(&l.rankHeap, record)

	l.stats.Recruited++
	l.stats.Live++
	l.stats.Kept++
	return record.pet, nil
}

func (l *PetBondLedger) Feed(petID string, amount int) (Pet, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if isBlankID(petID) || amount <= 0 {
		return Pet{}, l.rejectLocked(ErrInvalidArgument)
	}
	record, exists := l.pets[petID]
	if !exists {
		return Pet{}, l.rejectLocked(ErrPetMissing)
	}
	if record.pet.State == PetReleased {
		return Pet{}, l.rejectLocked(ErrPetState)
	}
	if !validBondConfig(l.cfg) || l.cfg.DailyFeed <= 0 ||
		l.feedUsed >= l.cfg.DailyFeed || amount > l.cfg.DailyFeed-l.feedUsed {
		return Pet{}, l.rejectLocked(ErrFeedBudget)
	}

	record.pet.Bond += amount
	l.feedUsed += amount
	l.stats.Fed += int64(amount)
	l.stats.BondTotal += amount
	if record.rankIndex >= 0 {
		heap.Fix(&l.rankHeap, record.rankIndex)
	}
	return record.pet, nil
}

func (l *PetBondLedger) Spend(petID string, amount int) (Pet, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if isBlankID(petID) || amount <= 0 {
		return Pet{}, l.rejectLocked(ErrInvalidArgument)
	}
	record, exists := l.pets[petID]
	if !exists {
		return Pet{}, l.rejectLocked(ErrPetMissing)
	}
	if amount > record.pet.Bond {
		return Pet{}, l.rejectLocked(ErrBondShort)
	}

	record.pet.Bond -= amount
	l.stats.Spent += int64(amount)
	l.stats.BondTotal -= amount
	if record.rankIndex >= 0 {
		heap.Fix(&l.rankHeap, record.rankIndex)
	}
	return record.pet, nil
}

func (l *PetBondLedger) Promote(petID string) (Pet, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if isBlankID(petID) {
		return Pet{}, l.rejectLocked(ErrInvalidArgument)
	}
	record, exists := l.pets[petID]
	if !exists {
		return Pet{}, l.rejectLocked(ErrPetMissing)
	}
	if !validBondConfig(l.cfg) || record.pet.Tier >= l.cfg.MaxTier {
		return Pet{}, l.rejectLocked(ErrTierMax)
	}

	newTier := record.pet.Tier + 1
	if record.pet.Bond < l.cfg.TierStep*newTier {
		return Pet{}, l.rejectLocked(ErrBondShort)
	}

	record.pet.Tier = newTier
	l.stats.Promoted++
	return record.pet, nil
}

func (l *PetBondLedger) Release(petID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if isBlankID(petID) {
		return l.rejectLocked(ErrInvalidArgument)
	}
	record, exists := l.pets[petID]
	if !exists {
		return l.rejectLocked(ErrPetMissing)
	}
	if record.pet.State != PetKept {
		return l.rejectLocked(ErrPetState)
	}

	record.pet.State = PetReleased
	if record.rankIndex >= 0 {
		heap.Remove(&l.rankHeap, record.rankIndex)
	}
	l.stats.Kept--
	l.stats.Live--
	l.stats.Released++
	return nil
}

func (l *PetBondLedger) Pet(petID string) (Pet, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	record, exists := l.pets[petID]
	if !exists {
		return Pet{}, false
	}
	return record.pet, true
}

func (l *PetBondLedger) Bonds(ownerID string) []Pet {
	l.mu.Lock()
	defer l.mu.Unlock()

	ids := l.byOwner[ownerID]
	pets := make([]Pet, 0, len(ids))
	for _, petID := range ids {
		record := l.pets[petID]
		if record != nil && record.pet.OwnerID == ownerID && record.pet.State != PetReleased {
			pets = append(pets, record.pet)
		}
	}
	return pets
}

func (l *PetBondLedger) TopBond(limit int) []Pet {
	l.mu.Lock()
	defer l.mu.Unlock()

	if limit <= 0 {
		return []Pet{}
	}
	total := len(l.rankHeap)
	if total == 0 {
		return []Pet{}
	}
	if limit >= total {
		records := append(make([]*petRecord, 0, total), l.rankHeap...)
		sort.Slice(records, func(i, j int) bool {
			return comparePetRank(records[i].pet, records[j].pet) < 0
		})
		pets := make([]Pet, 0, len(records))
		for _, record := range records {
			pets = append(pets, record.pet)
		}
		return pets
	}

	frontier := &rankFrontierHeap{rank: l.rankHeap, indices: make([]int, 0, limit*2+1)}
	heap.Push(frontier, 0)
	result := make([]Pet, 0, limit)
	for len(result) < limit && frontier.Len() > 0 {
		index := heap.Pop(frontier).(int)
		result = append(result, l.rankHeap[index].pet)
		left := index*2 + 1
		if left < total {
			heap.Push(frontier, left)
		}
		right := left + 1
		if right < total {
			heap.Push(frontier, right)
		}
	}
	return result
}

func (l *PetBondLedger) OwnerBond(ownerID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	total := 0
	for _, petID := range l.byOwner[ownerID] {
		record := l.pets[petID]
		if record != nil && record.pet.OwnerID == ownerID && record.pet.State != PetReleased {
			total += record.pet.Bond
		}
	}
	return total
}

func (l *PetBondLedger) OpenCage(cageID, ownerID string) (Cage, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if isBlankID(cageID) || isBlankID(ownerID) {
		return Cage{}, l.rejectLocked(ErrInvalidArgument)
	}
	if !validBondConfig(l.cfg) {
		return Cage{}, l.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := l.cages[cageID]; exists {
		return Cage{}, l.rejectLocked(ErrCageExists)
	}
	if len(l.cages) >= l.cfg.MaxCages {
		return Cage{}, l.rejectLocked(ErrCageLimit)
	}

	l.sequence++
	cage := Cage{
		CageID:     cageID,
		OwnerID:    ownerID,
		State:      CageOpen,
		Sequence:   l.sequence,
		Generation: l.generation,
	}
	l.cages[cageID] = &cageRecord{cage: cage, order: cage.Sequence}
	l.stats.Cages = len(l.cages)
	return cage, nil
}

func (l *PetBondLedger) CloseCage(cageID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if isBlankID(cageID) {
		return l.rejectLocked(ErrInvalidArgument)
	}
	record, exists := l.cages[cageID]
	if !exists {
		return l.rejectLocked(ErrCageMissing)
	}
	if record.cage.State != CageOpen {
		return l.rejectLocked(ErrCageState)
	}

	record.cage.State = CageClosed
	return nil
}

func (l *PetBondLedger) Board(petID, cageID string, day uint64) (Cage, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if isBlankID(petID) || isBlankID(cageID) {
		return Cage{}, l.rejectLocked(ErrInvalidArgument)
	}
	if !validBondConfig(l.cfg) {
		return Cage{}, l.rejectLocked(ErrInvalidArgument)
	}

	cageRecord, exists := l.cages[cageID]
	if !exists {
		return Cage{}, l.rejectLocked(ErrCageMissing)
	}
	petRecord, exists := l.pets[petID]
	if !exists {
		return Cage{}, l.rejectLocked(ErrPetMissing)
	}
	if petRecord.pet.State != PetKept {
		return Cage{}, l.rejectLocked(ErrPetState)
	}
	if cageRecord.cage.State == CageClosed || cageRecord.cage.OwnerID != petRecord.pet.OwnerID {
		return Cage{}, l.rejectLocked(ErrCageState)
	}
	if cageRecord.cage.State == CageOccupied || cageRecord.cage.PetID != "" || l.byCage[cageID] != "" {
		return Cage{}, l.rejectLocked(ErrCageFull)
	}
	expires, valid := addDays(day, l.cfg.LeaseDays)
	if !valid {
		return Cage{}, l.rejectLocked(ErrInvalidArgument)
	}

	petRecord.pet.State = PetBoarded
	petRecord.pet.CageID = cageRecord.cage.CageID
	petRecord.pet.LeaseUntil = expires

	cageRecord.cage.State = CageOccupied
	cageRecord.cage.PetID = petRecord.pet.PetID
	cageRecord.cage.Expires = expires
	l.byCage[cageRecord.cage.CageID] = petRecord.pet.PetID

	l.appendCustodyLocked(petRecord)
	l.stats.Kept--
	l.stats.Boarded++
	return cageRecord.cage, nil
}

func (l *PetBondLedger) Unboard(petID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if isBlankID(petID) {
		return l.rejectLocked(ErrInvalidArgument)
	}
	petRecord, exists := l.pets[petID]
	if !exists {
		return l.rejectLocked(ErrPetMissing)
	}
	if petRecord.pet.State != PetBoarded {
		return l.rejectLocked(ErrPetState)
	}

	cageID := petRecord.pet.CageID
	if cageRecord, ok := l.cages[cageID]; ok {
		cageRecord.cage.State = CageOpen
		cageRecord.cage.PetID = ""
		cageRecord.cage.Expires = 0
		cageRecord.cage.Generation++
		delete(l.byCage, cageID)
	}

	petRecord.pet.State = PetKept
	petRecord.pet.CageID = ""
	petRecord.pet.LeaseUntil = 0
	l.removeCustodyLocked(petRecord)

	l.stats.Boarded--
	l.stats.Kept++
	return nil
}

func (l *PetBondLedger) Lease(petID, keeperID string, day uint64) (Pet, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if isBlankID(petID) || isBlankID(keeperID) {
		return Pet{}, l.rejectLocked(ErrInvalidArgument)
	}
	if !validBondConfig(l.cfg) {
		return Pet{}, l.rejectLocked(ErrInvalidArgument)
	}
	petRecord, exists := l.pets[petID]
	if !exists {
		return Pet{}, l.rejectLocked(ErrPetMissing)
	}
	if keeperID == petRecord.pet.OwnerID {
		return Pet{}, l.rejectLocked(ErrInvalidArgument)
	}
	if petRecord.pet.State != PetKept {
		return Pet{}, l.rejectLocked(ErrPetState)
	}

	key := keeperLeaseKey{keeperID: keeperID, ownerID: petRecord.pet.OwnerID}
	if _, busy := l.keeperLeases[key]; busy {
		return Pet{}, l.rejectLocked(ErrKeeperBusy)
	}
	expires, valid := addDays(day, l.cfg.LeaseDays)
	if !valid {
		return Pet{}, l.rejectLocked(ErrInvalidArgument)
	}

	petRecord.pet.State = PetLeased
	petRecord.pet.KeeperID = keeperID
	petRecord.pet.LeaseUntil = expires
	l.keeperLeases[key] = petRecord.pet.PetID
	l.appendCustodyLocked(petRecord)

	l.stats.Kept--
	l.stats.Leased++
	l.stats.LeasesStarted++
	return petRecord.pet, nil
}

func (l *PetBondLedger) ReturnLease(petID string, day uint64) (Pet, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = day

	if isBlankID(petID) {
		return Pet{}, l.rejectLocked(ErrInvalidArgument)
	}
	petRecord, exists := l.pets[petID]
	if !exists {
		return Pet{}, l.rejectLocked(ErrPetMissing)
	}
	if petRecord.pet.State != PetLeased {
		return Pet{}, l.rejectLocked(ErrPetState)
	}

	key := keeperLeaseKey{keeperID: petRecord.pet.KeeperID, ownerID: petRecord.pet.OwnerID}
	delete(l.keeperLeases, key)
	l.removeCustodyLocked(petRecord)

	petRecord.pet.State = PetKept
	petRecord.pet.KeeperID = ""
	petRecord.pet.LeaseUntil = 0

	l.stats.Leased--
	l.stats.Kept++
	l.stats.LeasesReturned++
	return petRecord.pet, nil
}

func (l *PetBondLedger) Cage(cageID string) (Cage, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	record, exists := l.cages[cageID]
	if !exists {
		return Cage{}, false
	}
	return record.cage, true
}

func (l *PetBondLedger) CageOf(petID string) (Cage, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	petRecord, exists := l.pets[petID]
	if !exists || petRecord.pet.CageID == "" {
		return Cage{}, false
	}
	cageRecord, exists := l.cages[petRecord.pet.CageID]
	if !exists {
		return Cage{}, false
	}
	return cageRecord.cage, true
}

func (l *PetBondLedger) Cages() []Cage {
	l.mu.Lock()
	defer l.mu.Unlock()

	records := make([]*cageRecord, 0, len(l.cages))
	for _, record := range l.cages {
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].cage.Sequence < records[j].cage.Sequence
	})
	cages := make([]Cage, 0, len(records))
	for _, record := range records {
		cages = append(cages, record.cage)
	}
	return cages
}

func (l *PetBondLedger) Reclaim(day uint64) (ReclaimReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	budget := boundedReclaimBudget(l.cfg.ReclaimBudget)
	if budget <= 0 {
		return ReclaimReport{}, l.rejectLocked(ErrInvalidArgument)
	}
	if day < l.day {
		return ReclaimReport{}, l.rejectLocked(ErrDayBackwards)
	}
	l.day = day

	report := ReclaimReport{Day: day, BudgetLeft: budget, Generation: l.generation}
	current := l.scanCursor
	if current == nil {
		current = l.custodyHead
	}

	for report.Examined < budget && current != nil {
		next := current.custodyNext
		report.Examined++

		if current.pet.LeaseUntil > day ||
			(current.pet.State != PetBoarded && current.pet.State != PetLeased) {
			report.Retained++
		} else {
			l.finishExpiredCustodyLocked(current)
			report.Reclaimed++
		}

		l.scanCursor = next
		if next != nil {
			l.cursor = next.pet.Sequence
		} else {
			l.scanCursor = l.custodyHead
			if l.scanCursor != nil {
				l.cursor = l.scanCursor.pet.Sequence
			} else {
				l.cursor = 0
			}
		}
		current = next
	}

	report.Retained = report.Examined - report.Reclaimed
	report.BudgetLeft = budget - report.Examined
	report.Generation = l.generation
	return report, nil
}

func (l *PetBondLedger) Compact() (CompactionReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	report := CompactionReport{
		PetsBefore:  len(l.pets),
		CagesBefore: len(l.cages),
		Generation:  l.generation,
	}

	droppedBond := 0
	for petID, record := range l.pets {
		if record.pet.State == PetReleased {
			droppedBond += record.pet.Bond
			delete(l.pets, petID)
			report.PetsDropped++
		}
	}
	for cageID, record := range l.cages {
		if record.cage.State == CageClosed {
			delete(l.cages, cageID)
			delete(l.byCage, cageID)
			report.CagesDropped++
		}
	}

	report.PetsAfter = len(l.pets)
	report.CagesAfter = len(l.cages)
	l.stats.BondTotal -= droppedBond
	l.stats.Cages = len(l.cages)
	l.rebuildOwnerIndexLocked()
	return report, nil
}

func (l *PetBondLedger) Stats() PetBondStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

func (l *PetBondLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	pets := make([]Pet, 0, len(l.pets))
	for _, record := range l.pets {
		pets = append(pets, record.pet)
	}
	sort.Slice(pets, func(i, j int) bool { return pets[i].Sequence < pets[j].Sequence })

	cages := make([]Cage, 0, len(l.cages))
	for _, record := range l.cages {
		cages = append(cages, record.cage)
	}
	sort.Slice(cages, func(i, j int) bool { return cages[i].Sequence < cages[j].Sequence })

	ownerIndex := make(map[string][]string, len(l.byOwner))
	for ownerID, petIDs := range l.byOwner {
		ownerIndex[ownerID] = append([]string(nil), petIDs...)
	}

	cageOccupants := make(map[string]string, len(l.byCage))
	for cageID, petID := range l.byCage {
		cageOccupants[cageID] = petID
	}

	custodyOrder := make([]string, 0, l.custodyCount)
	for record := l.custodyHead; record != nil; record = record.custodyNext {
		custodyOrder = append(custodyOrder, record.pet.PetID)
	}

	snapshot := petBondSnapshot{
		Version:      snapshotVersion,
		Config:       l.cfg,
		Day:          l.day,
		Generation:   l.generation,
		Sequence:     l.sequence,
		FeedUsed:     l.feedUsed,
		Cursor:       l.cursor,
		Pets:         pets,
		Cages:        cages,
		OwnerIndex:   ownerIndex,
		CageOwner:    cageOccupants,
		CustodyOrder: custodyOrder,
		Stats:        l.stats,
	}
	return marshalPetBondSnapshot(snapshot)
}

func (l *PetBondLedger) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snapshot petBondSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildPetLedgerFromSnapshot(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = restored.cfg
	l.day = restored.day
	l.generation = restored.generation
	l.sequence = restored.sequence
	l.feedUsed = restored.feedUsed
	l.cursor = restored.cursor
	l.pets = restored.pets
	l.cages = restored.cages
	l.byOwner = restored.byOwner
	l.byCage = restored.byCage
	l.keeperLeases = restored.keeperLeases
	l.custodyHead = restored.custodyHead
	l.custodyTail = restored.custodyTail
	l.scanCursor = restored.scanCursor
	l.custodyCount = restored.custodyCount
	l.rankHeap = restored.rankHeap
	l.stats = restored.stats
	return nil
}

type petBondSnapshot struct {
	Version      int
	Config       BondConfig
	Day          uint64
	Generation   uint64
	Sequence     uint64
	FeedUsed     int
	Cursor       uint64
	Pets         []Pet
	Cages        []Cage
	OwnerIndex   map[string][]string
	CageOwner    map[string]string
	CustodyOrder []string
	Stats        PetBondStats
}

func validBondConfig(cfg BondConfig) bool {
	return cfg.MaxPets > 0 &&
		cfg.MaxCages > 0 &&
		cfg.DailyFeed > 0 &&
		cfg.ReclaimBudget > 0 &&
		cfg.MaxTier > 0 &&
		cfg.TierStep > 0 &&
		cfg.LeaseDays > 0
}

func marshalPetBondSnapshot(snap petBondSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

func isBlankID(value string) bool {
	return strings.TrimSpace(value) == ""
}

// comparePetRank returns -1 when a ranks before b (higher bond, then earlier
// recruitment sequence), 1 when b ranks before a, and 0 only for equal keys.
func comparePetRank(a, b Pet) int {
	if a.Bond != b.Bond {
		if a.Bond > b.Bond {
			return -1
		}
		return 1
	}
	if a.Sequence < b.Sequence {
		return -1
	}
	if a.Sequence > b.Sequence {
		return 1
	}
	return 0
}

// rankHeap is the incremental global ranking by bond descending and
// recruitment sequence ascending. Its root is the current TopBond leader.
type rankHeap []*petRecord

func (h rankHeap) Len() int { return len(h) }

func (h rankHeap) Less(i, j int) bool {
	return comparePetRank(h[i].pet, h[j].pet) < 0
}

func (h rankHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].rankIndex = i
	h[j].rankIndex = j
}

func (h *rankHeap) Push(value any) {
	record := value.(*petRecord)
	record.rankIndex = len(*h)
	*h = append(*h, record)
}

func (h *rankHeap) Pop() any {
	old := *h
	last := len(old) - 1
	record := old[last]
	*h = old[:last]
	record.rankIndex = -1
	return record
}

// rankFrontierHeap enumerates the first entries of a valid rank heap without
// mutating the canonical heap or its index bookkeeping.
type rankFrontierHeap struct {
	indices []int
	rank    rankHeap
}

func (h *rankFrontierHeap) Len() int { return len(h.indices) }

func (h *rankFrontierHeap) Less(i, j int) bool {
	return comparePetRank(h.rank[h.indices[i]].pet, h.rank[h.indices[j]].pet) < 0
}

func (h *rankFrontierHeap) Swap(i, j int) {
	h.indices[i], h.indices[j] = h.indices[j], h.indices[i]
}

func (h *rankFrontierHeap) Push(value any) {
	h.indices = append(h.indices, value.(int))
}

func (h *rankFrontierHeap) Pop() any {
	old := h.indices
	last := len(old) - 1
	value := old[last]
	h.indices = old[:last]
	return value
}

func addDays(base uint64, days int) (uint64, bool) {
	if days <= 0 {
		return 0, false
	}
	offset := uint64(days)
	if base > ^uint64(0)-offset {
		return 0, false
	}
	return base + offset, true
}

func boundedReclaimBudget(configured int) int {
	if configured <= 0 {
		return 0
	}
	if configured > maxReclaimRecords {
		return maxReclaimRecords
	}
	return configured
}

func (l *PetBondLedger) rejectLocked(err error) error {
	l.stats.Rejected++
	return err
}

func (l *PetBondLedger) appendCustodyLocked(record *petRecord) {
	record.custodyPrev = l.custodyTail
	record.custodyNext = nil
	if l.custodyTail != nil {
		l.custodyTail.custodyNext = record
	} else {
		l.custodyHead = record
	}
	l.custodyTail = record
	l.custodyCount++
}

func (l *PetBondLedger) removeCustodyLocked(record *petRecord) {
	if record.custodyPrev != nil {
		record.custodyPrev.custodyNext = record.custodyNext
	} else if l.custodyHead == record {
		l.custodyHead = record.custodyNext
	}

	if record.custodyNext != nil {
		record.custodyNext.custodyPrev = record.custodyPrev
	} else if l.custodyTail == record {
		l.custodyTail = record.custodyPrev
	}

	if l.scanCursor == record {
		l.scanCursor = record.custodyNext
		if l.scanCursor != nil {
			l.cursor = l.scanCursor.pet.Sequence
		} else {
			l.cursor = 0
		}
	}

	record.custodyPrev = nil
	record.custodyNext = nil
	l.custodyCount--
}

func (l *PetBondLedger) finishExpiredCustodyLocked(record *petRecord) {
	switch record.pet.State {
	case PetBoarded:
		if cageRecord, exists := l.cages[record.pet.CageID]; exists {
			cageRecord.cage.State = CageOpen
			cageRecord.cage.PetID = ""
			cageRecord.cage.Expires = 0
			cageRecord.cage.Generation++
			delete(l.byCage, record.pet.CageID)
		}
		record.pet.State = PetKept
		record.pet.CageID = ""
		record.pet.LeaseUntil = 0
		l.stats.Boarded--
		l.stats.Kept++
	case PetLeased:
		key := keeperLeaseKey{keeperID: record.pet.KeeperID, ownerID: record.pet.OwnerID}
		delete(l.keeperLeases, key)
		record.pet.State = PetKept
		record.pet.KeeperID = ""
		record.pet.LeaseUntil = 0
		l.stats.Leased--
		l.stats.Kept++
		l.stats.LeasesExpired++
	}
	l.removeCustodyLocked(record)
}

func (l *PetBondLedger) rebuildOwnerIndexLocked() {
	owners := make(map[string][]string)
	records := make([]*petRecord, 0, len(l.pets))
	for _, record := range l.pets {
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].pet.Sequence < records[j].pet.Sequence
	})
	for _, record := range records {
		owners[record.pet.OwnerID] = append(owners[record.pet.OwnerID], record.pet.PetID)
	}
	l.byOwner = owners
}

func buildPetLedgerFromSnapshot(snapshot petBondSnapshot) (*PetBondLedger, error) {
	if snapshot.Version != snapshotVersion || !validBondConfig(snapshot.Config) ||
		snapshot.Generation == 0 || snapshot.FeedUsed < 0 {
		return nil, ErrBadSnapshot
	}

	pets := make(map[string]*petRecord, len(snapshot.Pets))
	sequenceOwners := make(map[uint64]string)
	for _, pet := range snapshot.Pets {
		if isBlankID(pet.PetID) || isBlankID(pet.OwnerID) || isBlankID(pet.Species) ||
			pet.Sequence == 0 || pet.Generation == 0 || pet.Bond < 0 ||
			pet.Tier < 0 || pet.Tier > snapshot.Config.MaxTier || pet.Sequence > snapshot.Sequence {
			return nil, ErrBadSnapshot
		}
		if _, exists := pets[pet.PetID]; exists {
			return nil, ErrBadSnapshot
		}
		if owner, exists := sequenceOwners[pet.Sequence]; exists && owner != pet.PetID {
			return nil, ErrBadSnapshot
		}
		sequenceOwners[pet.Sequence] = pet.PetID

		switch pet.State {
		case PetKept:
			if pet.KeeperID != "" || pet.CageID != "" || pet.LeaseUntil != 0 {
				return nil, ErrBadSnapshot
			}
		case PetBoarded:
			if pet.CageID == "" || pet.KeeperID != "" || pet.LeaseUntil == 0 {
				return nil, ErrBadSnapshot
			}
		case PetLeased:
			if pet.KeeperID == "" || pet.CageID != "" || pet.LeaseUntil == 0 ||
				pet.KeeperID == pet.OwnerID {
				return nil, ErrBadSnapshot
			}
		case PetReleased:
			if pet.KeeperID != "" || pet.CageID != "" || pet.LeaseUntil != 0 {
				return nil, ErrBadSnapshot
			}
		default:
			return nil, ErrBadSnapshot
		}

		petCopy := pet
		pets[pet.PetID] = &petRecord{pet: petCopy, order: pet.Sequence}
	}

	cages := make(map[string]*cageRecord, len(snapshot.Cages))
	for _, cage := range snapshot.Cages {
		if isBlankID(cage.CageID) || isBlankID(cage.OwnerID) ||
			cage.Sequence == 0 || cage.Generation == 0 || cage.Sequence > snapshot.Sequence {
			return nil, ErrBadSnapshot
		}
		if _, exists := cages[cage.CageID]; exists {
			return nil, ErrBadSnapshot
		}
		if owner, exists := sequenceOwners[cage.Sequence]; exists && owner != cage.CageID {
			return nil, ErrBadSnapshot
		}
		sequenceOwners[cage.Sequence] = cage.CageID

		switch cage.State {
		case CageOpen:
			if cage.PetID != "" || cage.Expires != 0 {
				return nil, ErrBadSnapshot
			}
		case CageOccupied:
			if cage.PetID == "" || cage.Expires == 0 {
				return nil, ErrBadSnapshot
			}
		case CageClosed:
			if cage.PetID != "" || cage.Expires != 0 {
				return nil, ErrBadSnapshot
			}
		default:
			return nil, ErrBadSnapshot
		}

		cageCopy := cage
		cages[cage.CageID] = &cageRecord{cage: cageCopy, order: cage.Sequence}
	}

	for cageID, cageRecord := range cages {
		cage := cageRecord.cage
		if cage.State != CageOccupied {
			continue
		}
		petRecord, exists := pets[cage.PetID]
		if !exists || petRecord.pet.State != PetBoarded ||
			petRecord.pet.CageID != cageID || petRecord.pet.OwnerID != cage.OwnerID ||
			petRecord.pet.LeaseUntil != cage.Expires {
			return nil, ErrBadSnapshot
		}
	}
	for _, petRecord := range pets {
		if petRecord.pet.State != PetBoarded {
			continue
		}
		cageRecord, exists := cages[petRecord.pet.CageID]
		if !exists || cageRecord.cage.State != CageOccupied ||
			cageRecord.cage.PetID != petRecord.pet.PetID {
			return nil, ErrBadSnapshot
		}
	}

	groupedOwners := make(map[string][]string)
	for _, pet := range snapshot.Pets {
		groupedOwners[pet.OwnerID] = append(groupedOwners[pet.OwnerID], pet.PetID)
	}
	if len(snapshot.OwnerIndex) != len(groupedOwners) {
		return nil, ErrBadSnapshot
	}
	for ownerID, petIDs := range snapshot.OwnerIndex {
		if isBlankID(ownerID) || len(petIDs) != len(groupedOwners[ownerID]) {
			return nil, ErrBadSnapshot
		}
		seen := make(map[string]bool, len(petIDs))
		sequences := make([]uint64, 0, len(petIDs))
		for _, petID := range petIDs {
			petRecord, exists := pets[petID]
			if !exists || petRecord.pet.OwnerID != ownerID || seen[petID] {
				return nil, ErrBadSnapshot
			}
			seen[petID] = true
			sequences = append(sequences, petRecord.pet.Sequence)
		}
		if !sort.SliceIsSorted(sequences, func(i, j int) bool { return sequences[i] < sequences[j] }) {
			return nil, ErrBadSnapshot
		}
	}

	cageOccupants := make(map[string]string)
	for cageID, cageRecord := range cages {
		if cageRecord.cage.State == CageOccupied {
			cageOccupants[cageID] = cageRecord.cage.PetID
		}
	}
	if len(snapshot.CageOwner) != len(cageOccupants) {
		return nil, ErrBadSnapshot
	}
	for cageID, petID := range snapshot.CageOwner {
		if cageOccupants[cageID] != petID {
			return nil, ErrBadSnapshot
		}
	}

	keeperLeases := make(map[keeperLeaseKey]string)
	for _, petRecord := range pets {
		if petRecord.pet.State != PetLeased {
			continue
		}
		key := keeperLeaseKey{keeperID: petRecord.pet.KeeperID, ownerID: petRecord.pet.OwnerID}
		if _, exists := keeperLeases[key]; exists {
			return nil, ErrBadSnapshot
		}
		keeperLeases[key] = petRecord.pet.PetID
	}

	activeCustody := make(map[string]*petRecord)
	for _, petRecord := range pets {
		if petRecord.pet.State == PetBoarded || petRecord.pet.State == PetLeased {
			activeCustody[petRecord.pet.PetID] = petRecord
		}
	}

	custodyOrder := append([]string(nil), snapshot.CustodyOrder...)
	if len(custodyOrder) == 0 {
		custodyOrder = make([]string, 0, len(activeCustody))
		for _, record := range activeCustody {
			custodyOrder = append(custodyOrder, record.pet.PetID)
		}
		sort.Slice(custodyOrder, func(i, j int) bool {
			return activeCustody[custodyOrder[i]].pet.Sequence < activeCustody[custodyOrder[j]].pet.Sequence
		})
	}
	if len(custodyOrder) != len(activeCustody) {
		return nil, ErrBadSnapshot
	}

	var custodyHead, custodyTail, scanCursor *petRecord
	seenCustody := make(map[string]bool, len(custodyOrder))
	for _, petID := range custodyOrder {
		record, exists := activeCustody[petID]
		if !exists || seenCustody[petID] {
			return nil, ErrBadSnapshot
		}
		seenCustody[petID] = true
		record.custodyPrev = custodyTail
		record.custodyNext = nil
		if custodyTail != nil {
			custodyTail.custodyNext = record
		} else {
			custodyHead = record
		}
		custodyTail = record
	}
	if snapshot.Cursor != 0 {
		for _, record := range activeCustody {
			if record.pet.Sequence == snapshot.Cursor {
				scanCursor = record
				break
			}
		}
		if scanCursor == nil {
			return nil, ErrBadSnapshot
		}
	}

	stats := snapshot.Stats
	stats.Generation = snapshot.Generation
	var live, kept, boarded, leased, released, bondTotal int
	for _, record := range pets {
		bondTotal += record.pet.Bond
		switch record.pet.State {
		case PetKept:
			kept++
			live++
		case PetBoarded:
			boarded++
			live++
		case PetLeased:
			leased++
			live++
		case PetReleased:
			released++
		}
	}
	if stats.Live != live || stats.Kept != kept || stats.Boarded != boarded ||
		stats.Leased != leased || stats.Cages != len(cages) || stats.BondTotal != bondTotal ||
		stats.Released < int64(released) || stats.Recruited < int64(len(pets)) ||
		stats.LeasesStarted != stats.LeasesReturned+stats.LeasesExpired+int64(leased) {
		return nil, ErrBadSnapshot
	}

	rank := make(rankHeap, 0, len(pets))
	for _, record := range pets {
		if record.pet.State != PetReleased {
			record.rankIndex = len(rank)
			rank = append(rank, record)
		}
	}
	heap.Init(&rank)

	return &PetBondLedger{
		cfg:          snapshot.Config,
		day:          snapshot.Day,
		generation:   snapshot.Generation,
		sequence:     snapshot.Sequence,
		feedUsed:     snapshot.FeedUsed,
		cursor:       snapshot.Cursor,
		pets:         pets,
		cages:        cages,
		byOwner:      snapshot.OwnerIndex,
		byCage:       cageOccupants,
		keeperLeases: keeperLeases,
		custodyHead:  custodyHead,
		custodyTail:  custodyTail,
		scanCursor:   scanCursor,
		custodyCount: len(custodyOrder),
		rankHeap:     rank,
		stats:        stats,
	}, nil
}
