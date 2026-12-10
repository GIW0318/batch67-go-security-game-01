package task

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"sort"
	"sync"
)

// Errors reported by the custody ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrItemExists      = errors.New("evidence item already exists")
	ErrItemMissing     = errors.New("evidence item not found")
	ErrItemLimit       = errors.New("evidence capacity reached")
	ErrItemSealed      = errors.New("evidence item is sealed")
	ErrOfficerExists   = errors.New("officer already registered")
	ErrOfficerUnknown  = errors.New("officer is not registered")
	ErrOfficerInactive = errors.New("officer is retired")
	ErrOfficerLimit    = errors.New("officer capacity reached")
	ErrSameHolder      = errors.New("item is already held by that officer")
	ErrTicketUnknown   = errors.New("transfer ticket is not open")
	ErrTicketStale     = errors.New("transfer ticket no longer matches the item")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Transfer actions recorded in one custody chain.
const (
	CustodyIntake = "intake"
	CustodyMove   = "transfer"
	CustodyOrphan = "orphan"
)

const (
	actionIntake uint8 = iota + 1
	actionMove
	actionOrphan
)

const snapshotVersion = 1

var (
	snapshotMagic         = [4]byte{'E', 'C', 'L', '1'}
	errLedgerInconsistent = errors.New("custody ledger is inconsistent")
)

// Config bounds one custody ledger. MaxItems is how many evidence items the
// ledger holds, OfficerCap how many officers may be active at once, SealDepth
// how many recent chain steps a sealed item keeps and SealBudget how many items
// one sealing pass may inspect.
type Config struct {
	MaxItems   int
	OfficerCap int
	SealDepth  int
	SealBudget int
}

// Officer is one registered custodian.
type Officer struct {
	OfficerID  string
	Active     bool
	Generation uint64
}

// CustodyItem is one evidence item with its current custodian.
type CustodyItem struct {
	ItemID     string
	Holder     string
	Sealed     bool
	Orphaned   bool
	Revision   uint64
	Generation uint64
}

// ChainStep is one recorded custody event.
type ChainStep struct {
	ItemID   string
	Seq      uint64
	From     string
	To       string
	Action   string
	Revision uint64
}

// TransferReceipt is the outcome of one accepted transfer.
type TransferReceipt struct {
	ItemID   string
	From     string
	To       string
	Seq      uint64
	Revision uint64
}

// TransferTicket is an opened but not yet committed handover.
type TransferTicket struct {
	TicketID string
	ItemID   string
	From     string
	To       string
	Revision uint64
}

// SealReport is the outcome of one bounded sealing pass.
type SealReport struct {
	Examined   int
	Sealed     int
	Folded     int
	BudgetLeft int
	Generation uint64
}

// RetireReport is the outcome of one officer retirement.
type RetireReport struct {
	OfficerID  string
	Items      int
	Orphaned   int
	Revision   uint64
	Generation uint64
}

// CustodyAudit is a consistency read of the ledger.
type CustodyAudit struct {
	Items          int
	Officers       int
	ActiveOfficers int
	Sealed         int
	Orphaned       int
	ChainSteps     int
	Bytes          int
	Generation     uint64
}

// CustodyStats counts the activity of one ledger.
type CustodyStats struct {
	Items       int
	Officers    int
	Sealed      int
	Orphaned    int
	Transfers   int64
	Seals       int64
	Retirements int64
	Rejected    int64
	Generation  uint64
}

type chainStep struct {
	action   uint8
	from     string
	to       string
	seq      uint64
	revision uint64
}

// custodyEntry is one item plus the chain kept for it. nextSeq is maintained
// separately so folding an old prefix can never reuse or skip a sequence.
type custodyEntry struct {
	item    CustodyItem
	chain   []chainStep
	nextSeq uint64
}

// CustodyLedger arbitrates evidence items, officer records, custody chains and
// the sealing budget that intake, handover, retirement and restore share.
type CustodyLedger struct {
	cfg Config

	mu             sync.Mutex
	generation     uint64
	revision       uint64
	ticketSeq      uint64
	items          map[string]*custodyEntry
	officers       map[string]*Officer
	activeOfficers int
	held           map[string]map[string]struct{}
	pending        []string
	pendingAt      map[string]int
	tickets        map[string]TransferTicket
	stats          CustodyStats
}

// NewCustodyLedger builds an empty ledger at generation 1.
func NewCustodyLedger(cfg Config) *CustodyLedger {
	return &CustodyLedger{
		cfg:        cfg,
		generation: 1,
		items:      make(map[string]*custodyEntry),
		officers:   make(map[string]*Officer),
		held:       make(map[string]map[string]struct{}),
		pendingAt:  make(map[string]int),
		tickets:    make(map[string]TransferTicket),
		stats:      CustodyStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *CustodyLedger) Config() Config {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Generation reports the current ledger generation.
func (l *CustodyLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Revision reports the current custody revision that handover tickets observe.
func (l *CustodyLedger) Revision() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.revision
}

// Stats returns the counters of the ledger.
func (l *CustodyLedger) Stats() CustodyStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

// ItemCount reports how many evidence items the ledger holds.
func (l *CustodyLedger) ItemCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.items)
}

// OfficerCount reports how many officers were ever registered.
func (l *CustodyLedger) OfficerCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.officers)
}

// TicketCount reports how many transfer tickets are open.
func (l *CustodyLedger) TicketCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.tickets)
}

// ResidentBytes reports the resident size of the item and chain tables.
func (l *CustodyLedger) ResidentBytes() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.residentBytesLocked()
}

// Item reports one evidence item.
func (l *CustodyLedger) Item(itemID string) (CustodyItem, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.items[itemID]
	if !ok {
		return CustodyItem{}, false
	}
	return entry.item, true
}

// Items reports every evidence item in ascending identifier order.
func (l *CustodyLedger) Items() []CustodyItem {
	l.mu.Lock()
	defer l.mu.Unlock()
	ids := make([]string, 0, len(l.items))
	for id := range l.items {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	items := make([]CustodyItem, 0, len(ids))
	for _, id := range ids {
		items = append(items, l.items[id].item)
	}
	return items
}

// Officer reports one registered officer, including a retired one.
func (l *CustodyLedger) Officer(officerID string) (Officer, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	officer, ok := l.officers[officerID]
	if !ok {
		return Officer{}, false
	}
	return *officer, true
}

// Officers reports every registered officer in ascending identifier order.
func (l *CustodyLedger) Officers() []Officer {
	l.mu.Lock()
	defer l.mu.Unlock()
	ids := make([]string, 0, len(l.officers))
	for id := range l.officers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	officers := make([]Officer, 0, len(ids))
	for _, id := range ids {
		officers = append(officers, *l.officers[id])
	}
	return officers
}

// Holders reports every officer currently recorded as holding one item.
func (l *CustodyLedger) Holders(itemID string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.items[itemID]
	if !ok || entry.item.Holder == "" {
		return nil
	}
	return []string{entry.item.Holder}
}

// Chain reports the custody chain of one item in ascending sequence order.
func (l *CustodyLedger) Chain(itemID string) ([]ChainStep, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if itemID == "" {
		return nil, ErrInvalidArgument
	}
	entry, ok := l.items[itemID]
	if !ok {
		return nil, ErrItemMissing
	}
	chain := make([]ChainStep, len(entry.chain))
	for i, step := range entry.chain {
		chain[i] = ChainStep{
			ItemID:   itemID,
			Seq:      step.seq,
			From:     step.from,
			To:       step.to,
			Action:   actionName(step.action),
			Revision: step.revision,
		}
	}
	return chain, nil
}

// RegisterOfficer registers one custodian. The identifier must not be empty,
// must not already be registered and the number of active officers must stay
// below OfficerCap. A successful registration advances the generation.
func (l *CustodyLedger) RegisterOfficer(officerID string) (Officer, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if officerID == "" {
		return Officer{}, l.reject(ErrInvalidArgument)
	}
	if _, ok := l.officers[officerID]; ok {
		return Officer{}, l.reject(ErrOfficerExists)
	}
	if l.activeOfficers >= l.cfg.OfficerCap {
		return Officer{}, l.reject(ErrOfficerLimit)
	}
	l.bumpGeneration()
	officer := &Officer{
		OfficerID:  officerID,
		Active:     true,
		Generation: l.generation,
	}
	l.officers[officerID] = officer
	l.activeOfficers++
	l.stats.Officers = len(l.officers)
	return *officer, nil
}

// RetireOfficer retires one active custodian. Every item that officer currently
// holds is orphaned: its holder is cleared and a chain step records the event.
// A successful retirement advances the revision and the generation.
func (l *CustodyLedger) RetireOfficer(officerID string) (RetireReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if officerID == "" {
		return RetireReport{}, l.reject(ErrInvalidArgument)
	}
	officer, ok := l.officers[officerID]
	if !ok {
		return RetireReport{}, l.reject(ErrOfficerUnknown)
	}
	if !officer.Active {
		return RetireReport{}, l.reject(ErrOfficerInactive)
	}

	heldSet := l.held[officerID]
	heldCount := len(heldSet)
	orphaned := 0
	revision := l.nextRevision()
	for itemID := range heldSet {
		entry, ok := l.items[itemID]
		if !ok || entry.item.Holder == "" {
			continue
		}
		from := entry.item.Holder
		entry.item.Holder = ""
		entry.item.Orphaned = true
		entry.item.Revision = revision
		l.appendChain(entry, from, "", actionOrphan, revision)
		if entry.item.Sealed {
			l.foldEntry(entry, l.cfg.SealDepth)
		}
		l.stats.Orphaned++
		orphaned++
	}
	delete(l.held, officerID)

	officer.Active = false
	l.activeOfficers--
	l.stats.Retirements++
	l.bumpGeneration()
	return RetireReport{
		OfficerID:  officerID,
		Items:      heldCount,
		Orphaned:   orphaned,
		Revision:   l.revision,
		Generation: l.generation,
	}, nil
}

// Intake registers one evidence item with an active custodian. Both identifiers
// must not be empty, the custodian must be active, the item must not already
// exist and the item count must stay below MaxItems. Intake records the first
// chain step and advances the revision.
func (l *CustodyLedger) Intake(itemID, officerID string) (CustodyItem, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if itemID == "" || officerID == "" {
		return CustodyItem{}, l.reject(ErrInvalidArgument)
	}
	officer, ok := l.officers[officerID]
	if !ok {
		return CustodyItem{}, l.reject(ErrOfficerUnknown)
	}
	if !officer.Active {
		return CustodyItem{}, l.reject(ErrOfficerInactive)
	}
	if _, ok := l.items[itemID]; ok {
		return CustodyItem{}, l.reject(ErrItemExists)
	}
	if len(l.items) >= l.cfg.MaxItems {
		return CustodyItem{}, l.reject(ErrItemLimit)
	}

	revision := l.nextRevision()
	item := CustodyItem{
		ItemID:     itemID,
		Holder:     officerID,
		Revision:   revision,
		Generation: l.generation,
	}
	entry := &custodyEntry{
		item:    item,
		chain:   make([]chainStep, 0, 1),
		nextSeq: 2,
	}
	entry.chain = append(entry.chain, chainStep{
		action:   actionIntake,
		to:       officerID,
		seq:      1,
		revision: revision,
	})
	l.items[itemID] = entry
	l.addHolder(officerID, itemID)
	l.addPending(itemID)
	l.stats.Items = len(l.items)
	return item, nil
}

// Transfer hands one unsealed item from its current custodian to another active
// custodian. The target must differ from the current holder, both officers must
// be active and the item must exist and not be sealed. Transfer replaces the
// current holder, appends the next chain step and advances the revision.
func (l *CustodyLedger) Transfer(itemID, toOfficer string) (TransferReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, err := l.validateTransferLocked(itemID, toOfficer)
	if err != nil {
		return TransferReceipt{}, l.reject(err)
	}
	receipt := l.moveLocked(entry, toOfficer)
	l.stats.Transfers++
	return receipt, nil
}

// BeginTransfer opens a handover ticket after performing the same checks as
// Transfer and records the holder and revision the caller observed. It does not
// move the item.
func (l *CustodyLedger) BeginTransfer(itemID, toOfficer string) (TransferTicket, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, err := l.validateTransferLocked(itemID, toOfficer)
	if err != nil {
		return TransferTicket{}, l.reject(err)
	}
	l.ticketSeq++
	ticket := TransferTicket{
		TicketID: fmt.Sprintf("ticket-%d", l.ticketSeq),
		ItemID:   itemID,
		From:     entry.item.Holder,
		To:       toOfficer,
		Revision: entry.item.Revision,
	}
	l.tickets[ticket.TicketID] = ticket
	return ticket, nil
}

// CommitTransfer applies one open ticket. The item must still be unsealed, must
// still be held by the officer the ticket recorded and must still carry the
// revision the ticket recorded; otherwise the ticket is stale and no handover
// happens.
func (l *CustodyLedger) CommitTransfer(ticketID string) (TransferReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if ticketID == "" {
		return TransferReceipt{}, l.reject(ErrInvalidArgument)
	}
	ticket, ok := l.tickets[ticketID]
	if !ok {
		return TransferReceipt{}, l.reject(ErrTicketUnknown)
	}
	entry, ok := l.items[ticket.ItemID]
	if !ok {
		return TransferReceipt{}, l.reject(ErrTicketStale)
	}
	if entry.item.Sealed {
		return TransferReceipt{}, l.reject(ErrTicketStale)
	}
	officer, ok := l.officers[ticket.To]
	if !ok {
		return TransferReceipt{}, l.reject(ErrOfficerUnknown)
	}
	if !officer.Active {
		return TransferReceipt{}, l.reject(ErrOfficerInactive)
	}
	if entry.item.Holder != ticket.From || entry.item.Revision != ticket.Revision {
		return TransferReceipt{}, l.reject(ErrTicketStale)
	}

	receipt := l.moveLocked(entry, ticket.To)
	delete(l.tickets, ticketID)
	l.stats.Transfers++
	return receipt, nil
}

// AbortTransfer closes one open ticket without moving the item.
func (l *CustodyLedger) AbortTransfer(ticketID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if ticketID == "" {
		return l.reject(ErrInvalidArgument)
	}
	if _, ok := l.tickets[ticketID]; !ok {
		return l.reject(ErrTicketUnknown)
	}
	delete(l.tickets, ticketID)
	return nil
}

// Seal seals one unsealed item and keeps at most SealDepth most recent chain
// steps for it, folding the older ones. Sealing prevents further transfers. The
// reported budget left is SealBudget minus the one inspected item.
func (l *CustodyLedger) Seal(itemID string) (SealReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if itemID == "" {
		return SealReport{}, l.reject(ErrInvalidArgument)
	}
	if l.cfg.SealBudget <= 0 {
		return SealReport{}, l.reject(ErrInvalidArgument)
	}
	entry, ok := l.items[itemID]
	if !ok {
		return SealReport{}, l.reject(ErrItemMissing)
	}
	if entry.item.Sealed {
		return SealReport{}, l.reject(ErrItemSealed)
	}

	folded := l.sealEntryLocked(itemID, entry)
	l.stats.Seals++
	l.bumpGeneration()
	return SealReport{
		Examined:   1,
		Sealed:     1,
		Folded:     folded,
		BudgetLeft: l.cfg.SealBudget - 1,
		Generation: l.generation,
	}, nil
}

// SealPending seals at most SealBudget unsealed items in ascending identifier
// order and folds their chains to SealDepth. A pass that seals or folds anything
// advances the generation.
func (l *CustodyLedger) SealPending() (SealReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cfg.SealBudget <= 0 {
		return SealReport{}, l.reject(ErrInvalidArgument)
	}

	examined := 0
	folded := 0
	for examined < l.cfg.SealBudget && len(l.pending) > 0 {
		itemID := l.popPending()
		entry, ok := l.items[itemID]
		if !ok || entry.item.Sealed {
			continue
		}
		folded += l.sealEntryLocked(itemID, entry)
		examined++
	}
	l.stats.Seals += int64(examined)
	if examined > 0 {
		l.bumpGeneration()
	}
	return SealReport{
		Examined:   examined,
		Sealed:     examined,
		Folded:     folded,
		BudgetLeft: l.cfg.SealBudget - examined,
		Generation: l.generation,
	}, nil
}

// Configure replaces the bounds. Every bound must be positive, MaxItems must
// hold the items already stored and OfficerCap must hold the officers that are
// still active. A successful configuration advances the generation.
func (l *CustodyLedger) Configure(cfg Config) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if cfg.MaxItems <= 0 || cfg.OfficerCap <= 0 || cfg.SealDepth <= 0 || cfg.SealBudget <= 0 {
		return l.reject(ErrInvalidArgument)
	}
	if cfg.MaxItems < len(l.items) {
		return l.reject(ErrItemLimit)
	}
	if cfg.OfficerCap < l.activeOfficers {
		return l.reject(ErrOfficerLimit)
	}
	l.cfg = cfg
	l.bumpGeneration()
	return nil
}

// Audit reports whether the item table, the officer table, the custody chains
// and the counters agree.
func (l *CustodyLedger) Audit() (CustodyAudit, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.auditLocked()
}

// Snapshot exports items, custody chains, the revision and the counters as
// opaque bytes. Officer records and their active flags stay with the live
// registry and are not part of the payload.
func (l *CustodyLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	ids := make([]string, 0, len(l.items))
	for id := range l.items {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	var buf bytes.Buffer
	buf.Write(snapshotMagic[:])
	buf.WriteByte(snapshotVersion)
	writeUint64(&buf, uint64(l.cfg.MaxItems))
	writeUint64(&buf, uint64(l.cfg.OfficerCap))
	writeUint64(&buf, uint64(l.cfg.SealDepth))
	writeUint64(&buf, uint64(l.cfg.SealBudget))
	writeUint64(&buf, l.revision)
	writeUint64(&buf, l.generation)
	writeUint64(&buf, uint64(l.stats.Items))
	writeUint64(&buf, uint64(l.stats.Officers))
	writeUint64(&buf, uint64(l.stats.Sealed))
	writeUint64(&buf, uint64(l.stats.Orphaned))
	writeUint64(&buf, uint64(l.stats.Transfers))
	writeUint64(&buf, uint64(l.stats.Seals))
	writeUint64(&buf, uint64(l.stats.Retirements))
	writeUint64(&buf, uint64(l.stats.Rejected))
	writeUint64(&buf, l.stats.Generation)
	writeUint64(&buf, uint64(len(ids)))
	for _, id := range ids {
		entry := l.items[id]
		writeString(&buf, entry.item.ItemID)
		writeString(&buf, entry.item.Holder)
		flags := byte(0)
		if entry.item.Sealed {
			flags |= 1
		}
		if entry.item.Orphaned {
			flags |= 2
		}
		buf.WriteByte(flags)
		writeUint64(&buf, entry.item.Revision)
		writeUint64(&buf, entry.item.Generation)
		writeUint64(&buf, entry.nextSeq)
		writeUint64(&buf, uint64(len(entry.chain)))
		for _, step := range entry.chain {
			writeUint64(&buf, step.seq)
			writeString(&buf, step.from)
			writeString(&buf, step.to)
			buf.WriteByte(step.action)
			writeUint64(&buf, step.revision)
		}
	}
	sum := crc32.ChecksumIEEE(buf.Bytes())
	writeUint32(&buf, sum)
	return buf.Bytes(), nil
}

// Restore replaces items, custody chains, the revision and the counters with one
// snapshot atomically. Officer records stay as they are, and every restored
// item must be held by an officer that is still active at restore time; an item
// whose holder is gone or retired becomes orphaned. A malformed payload is
// rejected and leaves the current state untouched.
func (l *CustodyLedger) Restore(data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	state, err := parseSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	if !validConfig(state.cfg) {
		return errors.Join(ErrBadSnapshot, ErrInvalidArgument)
	}
	if len(state.items) > state.cfg.MaxItems {
		return errors.Join(ErrBadSnapshot, ErrItemLimit)
	}
	if l.activeOfficers > state.cfg.OfficerCap {
		return errors.Join(ErrBadSnapshot, ErrOfficerLimit)
	}

	newEntries := make(map[string]*custodyEntry, len(state.items))
	revision := state.revision
	repairRevision := uint64(0)
	for id, entry := range state.items {
		if id == "" || id != entry.item.ItemID || len(entry.chain) == 0 {
			return ErrBadSnapshot
		}
		if entry.item.Revision > revision {
			revision = entry.item.Revision
		}
		for _, step := range entry.chain {
			if step.revision > revision {
				revision = step.revision
			}
		}
		normalizeChain(entry)
		if entry.item.Sealed && len(entry.chain) > state.cfg.SealDepth {
			l.foldEntry(entry, state.cfg.SealDepth)
		}

		last := entry.chain[len(entry.chain)-1]
		if entry.item.Holder == "" {
			entry.item.Orphaned = true
			if last.action != actionOrphan || last.to != "" {
				if repairRevision == 0 {
					revision++
					repairRevision = revision
				}
				entry.item.Revision = repairRevision
				l.appendChain(entry, last.to, "", actionOrphan, repairRevision)
				if entry.item.Sealed {
					l.foldEntry(entry, state.cfg.SealDepth)
				}
			}
		} else {
			officer, ok := l.officers[entry.item.Holder]
			if !ok || !officer.Active {
				from := entry.item.Holder
				if repairRevision == 0 {
					revision++
					repairRevision = revision
				}
				entry.item.Revision = repairRevision
				entry.item.Holder = ""
				entry.item.Orphaned = true
				l.appendChain(entry, from, "", actionOrphan, repairRevision)
				if entry.item.Sealed {
					l.foldEntry(entry, state.cfg.SealDepth)
				}
			} else {
				entry.item.Orphaned = false
				if last.action == actionOrphan || last.to != entry.item.Holder {
					return ErrBadSnapshot
				}
			}
		}
		newEntries[id] = entry
	}

	newHeld := make(map[string]map[string]struct{})
	pendingIDs := make([]string, 0, len(newEntries))
	sealedCount := 0
	orphanedCount := 0
	for id, entry := range newEntries {
		if entry.item.Holder != "" {
			set := newHeld[entry.item.Holder]
			if set == nil {
				set = make(map[string]struct{})
				newHeld[entry.item.Holder] = set
			}
			set[id] = struct{}{}
		}
		if entry.item.Sealed {
			sealedCount++
		} else {
			pendingIDs = append(pendingIDs, id)
		}
		if entry.item.Orphaned {
			orphanedCount++
		}
	}
	sort.Strings(pendingIDs)
	pendingAt := make(map[string]int, len(pendingIDs))
	for i, id := range pendingIDs {
		pendingAt[id] = i
	}

	stats := state.stats
	stats.Items = len(newEntries)
	stats.Officers = len(l.officers)
	stats.Sealed = sealedCount
	stats.Orphaned = orphanedCount
	stats.Generation = state.generation

	l.cfg = state.cfg
	l.generation = state.generation
	l.revision = revision
	l.items = newEntries
	l.held = newHeld
	l.pending = pendingIDs
	l.pendingAt = pendingAt
	l.tickets = make(map[string]TransferTicket)
	l.ticketSeq = 0
	l.stats = stats
	return nil
}

func (l *CustodyLedger) reject(err error) error {
	l.stats.Rejected++
	return err
}

func (l *CustodyLedger) bumpGeneration() {
	l.generation++
	l.stats.Generation = l.generation
}

func (l *CustodyLedger) nextRevision() uint64 {
	l.revision++
	return l.revision
}

func (l *CustodyLedger) addHolder(officerID, itemID string) {
	set := l.held[officerID]
	if set == nil {
		set = make(map[string]struct{})
		l.held[officerID] = set
	}
	set[itemID] = struct{}{}
}

func (l *CustodyLedger) removeHolder(officerID, itemID string) {
	set := l.held[officerID]
	if set == nil {
		return
	}
	delete(set, itemID)
	if len(set) == 0 {
		delete(l.held, officerID)
	}
}

func (l *CustodyLedger) validateTransferLocked(itemID, toOfficer string) (*custodyEntry, error) {
	if itemID == "" || toOfficer == "" {
		return nil, ErrInvalidArgument
	}
	entry, ok := l.items[itemID]
	if !ok {
		return nil, ErrItemMissing
	}
	if entry.item.Sealed {
		return nil, ErrItemSealed
	}
	officer, ok := l.officers[toOfficer]
	if !ok {
		return nil, ErrOfficerUnknown
	}
	if !officer.Active {
		return nil, ErrOfficerInactive
	}
	if entry.item.Holder == toOfficer {
		return nil, ErrSameHolder
	}
	return entry, nil
}

func (l *CustodyLedger) moveLocked(entry *custodyEntry, toOfficer string) TransferReceipt {
	from := entry.item.Holder
	revision := l.nextRevision()
	if from != "" {
		l.removeHolder(from, entry.item.ItemID)
	}
	if entry.item.Orphaned {
		l.stats.Orphaned--
	}
	entry.item.Holder = toOfficer
	entry.item.Orphaned = false
	entry.item.Revision = revision
	l.addHolder(toOfficer, entry.item.ItemID)
	seq := l.appendChain(entry, from, toOfficer, actionMove, revision)
	return TransferReceipt{
		ItemID:   entry.item.ItemID,
		From:     from,
		To:       toOfficer,
		Seq:      seq,
		Revision: revision,
	}
}

func (l *CustodyLedger) appendChain(entry *custodyEntry, from, to string, action uint8, revision uint64) uint64 {
	if entry.nextSeq == 0 {
		if len(entry.chain) == 0 {
			entry.nextSeq = 1
		} else {
			entry.nextSeq = entry.chain[len(entry.chain)-1].seq + 1
		}
	}
	seq := entry.nextSeq
	entry.chain = append(entry.chain, chainStep{
		action:   action,
		from:     from,
		to:       to,
		seq:      seq,
		revision: revision,
	})
	entry.nextSeq++
	return seq
}

func (l *CustodyLedger) foldEntry(entry *custodyEntry, depth int) int {
	if depth < 1 {
		depth = 1
	}
	if len(entry.chain) <= depth {
		return 0
	}
	removed := len(entry.chain) - depth
	kept := make([]chainStep, depth)
	copy(kept, entry.chain[len(entry.chain)-depth:])
	entry.chain = kept
	return removed
}

func (l *CustodyLedger) sealEntryLocked(itemID string, entry *custodyEntry) int {
	entry.item.Sealed = true
	l.stats.Sealed++
	l.removePending(itemID)
	return l.foldEntry(entry, l.cfg.SealDepth)
}

func (l *CustodyLedger) addPending(itemID string) {
	if _, ok := l.pendingAt[itemID]; ok {
		return
	}
	index := len(l.pending)
	l.pending = append(l.pending, itemID)
	l.pendingAt[itemID] = index
	l.pendingUp(index)
}

func (l *CustodyLedger) removePending(itemID string) {
	index, ok := l.pendingAt[itemID]
	if !ok {
		return
	}
	last := len(l.pending) - 1
	if index != last {
		l.pending[index] = l.pending[last]
		l.pendingAt[l.pending[index]] = index
	}
	l.pending = l.pending[:last]
	delete(l.pendingAt, itemID)
	if index < last {
		if index > 0 && l.pending[index] < l.pending[(index-1)/2] {
			l.pendingUp(index)
		} else {
			l.pendingDown(index, last)
		}
	}
}

func (l *CustodyLedger) popPending() string {
	last := len(l.pending) - 1
	itemID := l.pending[0]
	if last != 0 {
		l.pending[0] = l.pending[last]
		l.pendingAt[l.pending[0]] = 0
	}
	l.pending = l.pending[:last]
	delete(l.pendingAt, itemID)
	if last > 0 {
		l.pendingDown(0, last)
	}
	return itemID
}

func (l *CustodyLedger) pendingUp(index int) {
	for index > 0 {
		parent := (index - 1) / 2
		if l.pending[parent] <= l.pending[index] {
			break
		}
		l.pending[index], l.pending[parent] = l.pending[parent], l.pending[index]
		l.pendingAt[l.pending[index]] = index
		l.pendingAt[l.pending[parent]] = parent
		index = parent
	}
}

func (l *CustodyLedger) pendingDown(index, size int) {
	for {
		left := index*2 + 1
		if left >= size {
			return
		}
		smallest := left
		right := left + 1
		if right < size && l.pending[right] < l.pending[left] {
			smallest = right
		}
		if l.pending[index] <= l.pending[smallest] {
			return
		}
		l.pending[index], l.pending[smallest] = l.pending[smallest], l.pending[index]
		l.pendingAt[l.pending[index]] = index
		l.pendingAt[l.pending[smallest]] = smallest
		index = smallest
	}
}

func (l *CustodyLedger) auditLocked() (CustodyAudit, error) {
	audit := CustodyAudit{
		Items:      len(l.items),
		Officers:   len(l.officers),
		Generation: l.generation,
		Bytes:      l.residentBytesLocked(),
	}
	active := 0
	for _, officer := range l.officers {
		if officer.Active {
			active++
		}
	}
	if active != l.activeOfficers || audit.Officers != l.stats.Officers || audit.Items != l.stats.Items {
		return CustodyAudit{}, errLedgerInconsistent
	}
	audit.ActiveOfficers = active

	heldCount := 0
	for officerID, set := range l.held {
		for itemID := range set {
			entry, ok := l.items[itemID]
			if !ok || entry.item.Holder != officerID {
				return CustodyAudit{}, errLedgerInconsistent
			}
			heldCount++
		}
	}
	unsealed := 0
	for id, entry := range l.items {
		if id == "" || id != entry.item.ItemID || len(entry.chain) == 0 {
			return CustodyAudit{}, errLedgerInconsistent
		}
		if entry.item.Sealed {
			audit.Sealed++
			if _, ok := l.pendingAt[id]; ok {
				return CustodyAudit{}, errLedgerInconsistent
			}
		} else {
			unsealed++
			if _, ok := l.pendingAt[id]; !ok {
				return CustodyAudit{}, errLedgerInconsistent
			}
		}
		if entry.item.Orphaned != (entry.item.Holder == "") {
			return CustodyAudit{}, errLedgerInconsistent
		}
		if entry.item.Holder != "" {
			officer, ok := l.officers[entry.item.Holder]
			if !ok || !officer.Active {
				return CustodyAudit{}, errLedgerInconsistent
			}
			set := l.held[entry.item.Holder]
			if set == nil {
				return CustodyAudit{}, errLedgerInconsistent
			}
			if _, ok := set[id]; !ok {
				return CustodyAudit{}, errLedgerInconsistent
			}
		}

		prevSeq := uint64(0)
		for i, step := range entry.chain {
			if step.action < actionIntake || step.action > actionOrphan || step.seq == 0 {
				return CustodyAudit{}, errLedgerInconsistent
			}
			if i > 0 && step.seq != prevSeq+1 {
				return CustodyAudit{}, errLedgerInconsistent
			}
			prevSeq = step.seq
		}
		if entry.nextSeq <= prevSeq {
			return CustodyAudit{}, errLedgerInconsistent
		}
		last := entry.chain[len(entry.chain)-1]
		if entry.item.Holder == "" {
			if last.action != actionOrphan || last.to != "" {
				return CustodyAudit{}, errLedgerInconsistent
			}
			audit.Orphaned++
		} else if last.to != entry.item.Holder || last.action == actionOrphan {
			return CustodyAudit{}, errLedgerInconsistent
		}
		audit.ChainSteps += len(entry.chain)
	}
	if heldCount != audit.Items-audit.Orphaned || unsealed != len(l.pending) || audit.Sealed != l.stats.Sealed || audit.Orphaned != l.stats.Orphaned {
		return CustodyAudit{}, errLedgerInconsistent
	}
	return audit, nil
}

func (l *CustodyLedger) residentBytesLocked() int {
	total := 256
	total += len(l.items) * 64
	for _, entry := range l.items {
		total += 96
		total += len(entry.item.ItemID) + len(entry.item.Holder)
		total += len(entry.chain) * 56
		for _, step := range entry.chain {
			total += len(step.from) + len(step.to)
		}
	}
	total += len(l.officers) * 64
	for id := range l.officers {
		total += len(id)
	}
	for officerID, set := range l.held {
		total += 64 + len(officerID)
		total += len(set) * 48
	}
	for _, id := range l.pending {
		total += 32 + len(id)
	}
	total += len(l.pendingAt) * 32
	total += len(l.tickets) * 128
	return total
}

func normalizeChain(entry *custodyEntry) {
	if len(entry.chain) == 0 {
		entry.nextSeq = 1
		return
	}
	first := entry.chain[0].seq
	contiguous := true
	for i, step := range entry.chain {
		if step.seq != first+uint64(i) {
			contiguous = false
			break
		}
	}
	if !contiguous {
		for i := range entry.chain {
			entry.chain[i].seq = uint64(i + 1)
		}
		entry.nextSeq = uint64(len(entry.chain) + 1)
		return
	}
	last := entry.chain[len(entry.chain)-1].seq
	entry.nextSeq = last + 1
}

func validConfig(cfg Config) bool {
	return cfg.MaxItems > 0 && cfg.OfficerCap > 0 && cfg.SealDepth > 0 && cfg.SealBudget > 0
}

func actionName(action uint8) string {
	switch action {
	case actionIntake:
		return CustodyIntake
	case actionMove:
		return CustodyMove
	case actionOrphan:
		return CustodyOrphan
	default:
		return ""
	}
}

type snapshotState struct {
	cfg        Config
	revision   uint64
	generation uint64
	stats      CustodyStats
	items      map[string]*custodyEntry
}

type snapshotReader struct {
	data []byte
	off  int
	err  error
}

func parseSnapshot(data []byte) (*snapshotState, error) {
	if len(data) < len(snapshotMagic)+1+4 {
		return nil, ErrBadSnapshot
	}
	bodyEnd := len(data) - 4
	if !bytes.Equal(data[:len(snapshotMagic)], snapshotMagic[:]) || data[len(snapshotMagic)] != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	if crc32.ChecksumIEEE(data[:bodyEnd]) != binary.BigEndian.Uint32(data[bodyEnd:]) {
		return nil, ErrBadSnapshot
	}

	reader := &snapshotReader{data: data[:bodyEnd], off: len(snapshotMagic) + 1}
	maxItems, ok1 := uint64ToInt(reader.readUint64())
	officerCap, ok2 := uint64ToInt(reader.readUint64())
	sealDepth, ok3 := uint64ToInt(reader.readUint64())
	sealBudget, ok4 := uint64ToInt(reader.readUint64())
	if reader.err != nil || !ok1 || !ok2 || !ok3 || !ok4 {
		return nil, ErrBadSnapshot
	}
	state := &snapshotState{
		cfg: Config{
			MaxItems:   maxItems,
			OfficerCap: officerCap,
			SealDepth:  sealDepth,
			SealBudget: sealBudget,
		},
	}
	state.revision = reader.readUint64()
	state.generation = reader.readUint64()
	items, ok5 := uint64ToInt(reader.readUint64())
	officers, ok6 := uint64ToInt(reader.readUint64())
	sealed, ok7 := uint64ToInt(reader.readUint64())
	orphaned, ok8 := uint64ToInt(reader.readUint64())
	transfers, ok9 := uint64ToInt64(reader.readUint64())
	seals, ok10 := uint64ToInt64(reader.readUint64())
	retirements, ok11 := uint64ToInt64(reader.readUint64())
	rejected, ok12 := uint64ToInt64(reader.readUint64())
	statsGeneration := reader.readUint64()
	if reader.err != nil || !ok5 || !ok6 || !ok7 || !ok8 || !ok9 || !ok10 || !ok11 || !ok12 {
		return nil, ErrBadSnapshot
	}
	state.stats = CustodyStats{
		Items:       items,
		Officers:    officers,
		Sealed:      sealed,
		Orphaned:    orphaned,
		Transfers:   transfers,
		Seals:       seals,
		Retirements: retirements,
		Rejected:    rejected,
		Generation:  statsGeneration,
	}
	count := reader.readUint64()
	if reader.err != nil || count > uint64(len(data)) || state.generation == 0 {
		return nil, ErrBadSnapshot
	}
	state.items = make(map[string]*custodyEntry, int(count))
	for i := uint64(0); i < count; i++ {
		itemID := reader.readString()
		holder := reader.readString()
		flags := reader.readByte()
		revision := reader.readUint64()
		generation := reader.readUint64()
		nextSeq := reader.readUint64()
		chainCount := reader.readUint64()
		if reader.err != nil || itemID == "" || flags&^byte(3) != 0 || chainCount == 0 || chainCount > uint64(len(data)) {
			return nil, ErrBadSnapshot
		}
		if _, exists := state.items[itemID]; exists {
			return nil, ErrBadSnapshot
		}
		chain := make([]chainStep, 0, int(chainCount))
		for j := uint64(0); j < chainCount; j++ {
			seq := reader.readUint64()
			from := reader.readString()
			to := reader.readString()
			action := reader.readByte()
			stepRevision := reader.readUint64()
			if reader.err != nil || seq == 0 || action < actionIntake || action > actionOrphan {
				return nil, ErrBadSnapshot
			}
			chain = append(chain, chainStep{
				action:   action,
				from:     from,
				to:       to,
				seq:      seq,
				revision: stepRevision,
			})
		}
		state.items[itemID] = &custodyEntry{
			item: CustodyItem{
				ItemID:     itemID,
				Holder:     holder,
				Sealed:     flags&1 != 0,
				Orphaned:   flags&2 != 0,
				Revision:   revision,
				Generation: generation,
			},
			chain:   chain,
			nextSeq: nextSeq,
		}
	}
	if reader.err != nil || reader.off != bodyEnd {
		return nil, ErrBadSnapshot
	}
	return state, nil
}

func (r *snapshotReader) readUint64() uint64 {
	if r.err != nil {
		return 0
	}
	if len(r.data)-r.off < 8 {
		r.err = ErrBadSnapshot
		return 0
	}
	value := binary.BigEndian.Uint64(r.data[r.off : r.off+8])
	r.off += 8
	return value
}

func (r *snapshotReader) readByte() byte {
	if r.err != nil {
		return 0
	}
	if r.off >= len(r.data) {
		r.err = ErrBadSnapshot
		return 0
	}
	value := r.data[r.off]
	r.off++
	return value
}

func (r *snapshotReader) readString() string {
	if r.err != nil {
		return ""
	}
	if len(r.data)-r.off < 8 {
		r.err = ErrBadSnapshot
		return ""
	}
	length := binary.BigEndian.Uint64(r.data[r.off : r.off+8])
	r.off += 8
	if length > uint64(len(r.data)-r.off) {
		r.err = ErrBadSnapshot
		return ""
	}
	start := r.off
	r.off += int(length)
	return string(r.data[start:r.off])
}

func uint64ToInt(value uint64) (int, bool) {
	maxInt := uint64(^uint(0) >> 1)
	if value > maxInt {
		return 0, false
	}
	return int(value), true
}

func uint64ToInt64(value uint64) (int64, bool) {
	maxInt64 := uint64(^uint64(0) >> 1)
	if value > maxInt64 {
		return 0, false
	}
	return int64(value), true
}

func writeUint64(buf *bytes.Buffer, value uint64) {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], value)
	buf.Write(encoded[:])
}

func writeUint32(buf *bytes.Buffer, value uint32) {
	var encoded [4]byte
	binary.BigEndian.PutUint32(encoded[:], value)
	buf.Write(encoded[:])
}

func writeString(buf *bytes.Buffer, value string) {
	writeUint64(buf, uint64(len(value)))
	buf.WriteString(value)
}
