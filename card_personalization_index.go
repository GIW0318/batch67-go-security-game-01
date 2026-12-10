package task

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"unsafe"
)

// errNotImplemented is retained for compatibility with the initial skeleton.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the personalization index.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrBatchExists     = errors.New("batch already exists")
	ErrBatchUnknown    = errors.New("batch is not known")
	ErrBatchState      = errors.New("batch is not in a usable state")
	ErrBatchSealed     = fmt.Errorf("%w: batch is already sealed", ErrBatchState)
	ErrCardExists      = errors.New("card already exists")
	ErrCardMissing     = errors.New("card not found")
	ErrCardState       = errors.New("card is not in a usable state")
	ErrCardLimit       = errors.New("card capacity reached")
	ErrBatchCap        = errors.New("batch capacity reached")
	ErrKeySetStale     = errors.New("key set version is not current")
	ErrKeySetCurrent   = errors.New("key set version is already current")
	ErrTicketMissing   = errors.New("personalization ticket not found")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Card states kept by the index.
const (
	CardPersonalized = "personalized"
	CardActive       = "active"
	CardPending      = "pending"
	CardSuspended    = "suspended"
	CardRevoked      = "revoked"
)

// Batch states kept by the index.
const (
	BatchOpen   = "open"
	BatchSealed = "sealed"
)

const snapshotMagic = "gsb-card-personalization-index-v1"

// CardConfig bounds one personalization index. MaxCards is how many cards the
// index holds, BatchCap how many cards one batch may hold, KeySetVersions how
// many key set versions exist and SealBudget how many batches one sealing pass
// may inspect.
type CardConfig struct {
	MaxCards       int
	BatchCap       int
	KeySetVersions int
	SealBudget     int
}

// Batch is one personalization batch.
type Batch struct {
	BatchID    string
	KeySet     uint64
	State      string
	Members    int
	Revision   uint64
	Generation uint64
}

// Card is one personalized card.
type Card struct {
	CardID     string
	BatchID    string
	KeySet     uint64
	State      string
	Revision   uint64
	Generation uint64
}

// CardTicket is a staged personalization.
type CardTicket struct {
	TicketID string
	CardID   string
	BatchID  string
	KeySet   uint64
}

// RotationReport is the outcome of one batch key set rotation.
type RotationReport struct {
	BatchID       string
	Previous      uint64
	KeySet        uint64
	Repersonalize int
	Revision      uint64
	Generation    uint64
}

// SealReport is the outcome of one bounded sealing pass.
type SealReport struct {
	Examined   int
	Sealed     int
	Cards      int
	BudgetLeft int
	Generation uint64
}

// CardAudit is a consistency read of the index.
type CardAudit struct {
	Cards        int
	Batches      int
	Active       int
	Personalized int
	Pending      int
	Suspended    int
	Revoked      int
	Indexed      int
	Orphaned     int
	Revision     uint64
	Generation   uint64
}

// CardStats counts the activity of one index.
type CardStats struct {
	Cards            int
	Batches          int
	Active           int
	Personalized     int
	Pending          int
	Suspended        int
	Revoked          int
	Personalizations int64
	Activations      int64
	Rotations        int64
	Seals            int64
	Rejected         int64
	Generation       uint64
}

type activityCounters struct {
	Personalizations int64
	Activations      int64
	Rotations        int64
	Seals            int64
	Rejected         int64
}

// batchEntry is one batch plus the intrusive links of the oldest-first open
// batch queue used by bounded sealing.
type batchEntry struct {
	batch Batch
	prev  *batchEntry
	next  *batchEntry
}

// batchCardIndex keeps the cardStore indices of one batch in ascending card
// order plus the per-state aggregates needed for O(1) seal readiness.
type batchCardIndex struct {
	order  []int
	states map[string]int
}

type snapshotPayload struct {
	Magic      string
	Version    int
	Config     CardConfig
	Generation uint64
	Revision   uint64
	Counters   activityCounters
	Cards      []Card
}

// Personalizer arbitrates personalization batches, card states, key set
// versions and the batch index shared by every read path.
type Personalizer struct {
	cfg CardConfig

	mu          sync.Mutex
	generation  uint64
	revision    uint64
	ticketSeq   uint64
	batches     map[string]*batchEntry
	cards       map[string]int
	cardStore   []Card
	byBatch     map[string]*batchCardIndex
	tickets     map[string]CardTicket
	ticketCards map[string]string
	states      map[string]int
	activity    activityCounters
	batchHead   *batchEntry
	batchTail   *batchEntry
}

// NewPersonalizer builds an empty index at generation 1.
func NewPersonalizer(cfg CardConfig) *Personalizer {
	return &Personalizer{
		cfg:         cfg,
		generation:  1,
		batches:     make(map[string]*batchEntry),
		cards:       make(map[string]int),
		byBatch:     make(map[string]*batchCardIndex),
		tickets:     make(map[string]CardTicket),
		ticketCards: make(map[string]string),
		states:      make(map[string]int),
	}
}

// Config returns the bounds the index was built with.
func (p *Personalizer) Config() CardConfig {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg
}

// Generation reports the current index generation.
func (p *Personalizer) Generation() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.generation
}

// Revision reports the current card revision.
func (p *Personalizer) Revision() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.revision
}

// Stats returns the counters of the index.
func (p *Personalizer) Stats() CardStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return CardStats{
		Cards:            len(p.cards),
		Batches:          len(p.batches),
		Active:           p.states[CardActive],
		Personalized:     p.states[CardPersonalized],
		Pending:          p.states[CardPending],
		Suspended:        p.states[CardSuspended],
		Revoked:          p.states[CardRevoked],
		Personalizations: p.activity.Personalizations,
		Activations:      p.activity.Activations,
		Rotations:        p.activity.Rotations,
		Seals:            p.activity.Seals,
		Rejected:         p.activity.Rejected,
		Generation:       p.generation,
	}
}

// CardCount reports how many cards the index holds.
func (p *Personalizer) CardCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.cards)
}

// BatchCount reports how many batches the index holds.
func (p *Personalizer) BatchCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.batches)
}

// BatchCardCount reports how many cards one batch holds.
func (p *Personalizer) BatchCardCount(batchID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if batch, ok := p.batches[batchID]; ok {
		return batch.batch.Members
	}
	return 0
}

// BatchKeySet reports the current key set version of one batch; an unknown
// batch reports zero.
func (p *Personalizer) BatchKeySet(batchID string) uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if batch, ok := p.batches[batchID]; ok {
		return batch.batch.KeySet
	}
	return 0
}

// TicketCount reports how many personalization tickets are staged.
func (p *Personalizer) TicketCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.tickets)
}

// Card reports one card by identifier.
func (p *Personalizer) Card(cardID string) (Card, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	index, ok := p.cards[cardID]
	if !ok {
		return Card{}, false
	}
	return p.cardStore[index], true
}

// Cards reports every card in ascending identifier order.
func (p *Personalizer) Cards() []Card {
	p.mu.Lock()
	defer p.mu.Unlock()
	cards := make([]Card, len(p.cardStore))
	copy(cards, p.cardStore)
	sort.Slice(cards, func(i, j int) bool {
		return cards[i].CardID < cards[j].CardID
	})
	return cards
}

// Batch reports one batch by identifier.
func (p *Personalizer) Batch(batchID string) (Batch, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	entry, ok := p.batches[batchID]
	if !ok {
		return Batch{}, false
	}
	return entry.batch, true
}

// Batches reports every batch in ascending identifier order.
func (p *Personalizer) Batches() []Batch {
	p.mu.Lock()
	defer p.mu.Unlock()
	batches := make([]Batch, 0, len(p.batches))
	for _, entry := range p.batches {
		batches = append(batches, entry.batch)
	}
	sort.Slice(batches, func(i, j int) bool {
		return batches[i].BatchID < batches[j].BatchID
	})
	return batches
}

// CardsByBatch reports every card of one batch in ascending card order. The
// returned slice is an independent copy, so callers cannot mutate index state.
func (p *Personalizer) CardsByBatch(batchID string) []Card {
	p.mu.Lock()
	defer p.mu.Unlock()
	index := p.byBatch[batchID]
	if index == nil {
		return []Card{}
	}
	cards := make([]Card, len(index.order))
	for position, storeIndex := range index.order {
		cards[position] = p.cardStore[storeIndex]
	}
	return cards
}

// CardsByState reports, in ascending card order, every card in the given state.
func (p *Personalizer) CardsByState(state string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cardIDsByStateLocked(state)
}

// PendingRepersonalization reports, in ascending card order, every card that has
// to be personalized again under a newer key set version.
func (p *Personalizer) PendingRepersonalization() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cardIDsByStateLocked(CardPending)
}

// ResidentBytes reports a deterministic accounting estimate of the resident
// size of the card index. It excludes the Go runtime.
func (p *Personalizer) ResidentBytes() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	total := 0
	for _, card := range p.cardStore {
		total += int(unsafe.Sizeof(card)) + 96
		total += len(card.CardID) + len(card.BatchID) + len(card.State)
	}
	total += len(p.cards) * 64
	for batchID, entry := range p.batches {
		total += int(unsafe.Sizeof(*entry)) + 96
		total += len(batchID) + len(entry.batch.BatchID) + len(entry.batch.State)
	}
	for _, index := range p.byBatch {
		total += cap(index.order) * int(unsafe.Sizeof(int(0)))
		total += len(index.states) * 48
	}
	total += len(p.tickets) * (int(unsafe.Sizeof(CardTicket{})) + 64)
	total += len(p.ticketCards) * 64
	return total
}

// OpenBatch opens one personalization batch bound to one key set version. The
// identifier must not be empty, the key set version must exist and the
// identifier must not already be used.
func (p *Personalizer) OpenBatch(batchID string, keySet uint64) (Batch, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if batchID == "" {
		return Batch{}, p.rejectLocked(ErrInvalidArgument)
	}
	if !keyVersionExists(p.cfg.KeySetVersions, keySet) {
		return Batch{}, p.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := p.batches[batchID]; exists {
		return Batch{}, p.rejectLocked(ErrBatchExists)
	}

	revision := p.nextRevisionLocked()
	entry := &batchEntry{
		batch: Batch{
			BatchID:    batchID,
			KeySet:     keySet,
			State:      BatchOpen,
			Members:    0,
			Revision:   revision,
			Generation: p.generation,
		},
	}
	p.batches[batchID] = entry
	p.byBatch[batchID] = newBatchCardIndex()
	p.enqueueOpenBatchLocked(entry)
	return entry.batch, nil
}

// SealBatch seals one open batch. A sealed batch accepts no new cards or
// repersonalization.
func (p *Personalizer) SealBatch(batchID string) (Batch, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if batchID == "" {
		return Batch{}, p.rejectLocked(ErrInvalidArgument)
	}
	batch, ok := p.batches[batchID]
	if !ok {
		return Batch{}, p.rejectLocked(ErrBatchUnknown)
	}
	if batch.batch.State == BatchSealed {
		return Batch{}, p.rejectLocked(ErrBatchState)
	}

	p.sealOpenBatchLocked(batch)
	revision := p.nextRevisionLocked()
	p.generation++
	batch.batch.Revision = revision
	batch.batch.Generation = p.generation
	p.activity.Seals++
	return batch.batch, nil
}

// Personalize personalizes one card into one open batch under the batch key set
// version. The identifiers must not be empty, the batch must be open, the card
// must not exist, the index must be below MaxCards and the batch must be below
// BatchCap. An accepted personalization advances the revision and enters the
// batch index.
func (p *Personalizer) Personalize(cardID, batchID string) (Card, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if cardID == "" || batchID == "" {
		return Card{}, p.rejectLocked(ErrInvalidArgument)
	}
	batch, ok := p.batches[batchID]
	if !ok {
		return Card{}, p.rejectLocked(ErrBatchUnknown)
	}
	if batch.batch.State == BatchSealed {
		return Card{}, p.rejectLocked(ErrBatchSealed)
	}
	if _, exists := p.cards[cardID]; exists {
		return Card{}, p.rejectLocked(ErrCardExists)
	}
	if len(p.cards) >= p.cfg.MaxCards {
		return Card{}, p.rejectLocked(ErrCardLimit)
	}
	if batch.batch.Members >= p.cfg.BatchCap {
		return Card{}, p.rejectLocked(ErrBatchCap)
	}

	return p.addPersonalizedLocked(cardID, batchID, batch.batch.KeySet), nil
}

// BeginPersonalize stages one personalization and records the batch key set
// version the caller observed. The same validity checks as Personalize apply;
// nothing is written until the ticket is committed.
func (p *Personalizer) BeginPersonalize(cardID, batchID string) (CardTicket, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if cardID == "" || batchID == "" {
		return CardTicket{}, p.rejectLocked(ErrInvalidArgument)
	}
	batch, ok := p.batches[batchID]
	if !ok {
		return CardTicket{}, p.rejectLocked(ErrBatchUnknown)
	}
	if batch.batch.State == BatchSealed {
		return CardTicket{}, p.rejectLocked(ErrBatchSealed)
	}
	if _, exists := p.cards[cardID]; exists {
		return CardTicket{}, p.rejectLocked(ErrCardExists)
	}
	if _, staged := p.ticketCards[cardID]; staged {
		return CardTicket{}, p.rejectLocked(ErrCardExists)
	}
	if len(p.cards) >= p.cfg.MaxCards {
		return CardTicket{}, p.rejectLocked(ErrCardLimit)
	}
	if batch.batch.Members >= p.cfg.BatchCap {
		return CardTicket{}, p.rejectLocked(ErrBatchCap)
	}

	p.ticketSeq++
	ticket := CardTicket{
		TicketID: fmt.Sprintf("ticket-%d", p.ticketSeq),
		CardID:   cardID,
		BatchID:  batchID,
		KeySet:   batch.batch.KeySet,
	}
	p.tickets[ticket.TicketID] = ticket
	p.ticketCards[cardID] = ticket.TicketID
	return ticket, nil
}

// CommitPersonalize personalizes the card of one staged ticket. The batch must
// still be open and its key set version must still be the one recorded in the
// ticket; otherwise the ticket fails without writing a card.
func (p *Personalizer) CommitPersonalize(ticketID string) (Card, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	ticket, ok := p.tickets[ticketID]
	if !ok {
		return Card{}, p.rejectLocked(ErrTicketMissing)
	}
	batch, ok := p.batches[ticket.BatchID]
	if !ok {
		return Card{}, p.rejectLocked(ErrBatchUnknown)
	}
	if batch.batch.State == BatchSealed {
		return Card{}, p.rejectLocked(ErrBatchSealed)
	}
	if batch.batch.KeySet != ticket.KeySet {
		return Card{}, p.rejectLocked(ErrKeySetStale)
	}
	if _, exists := p.cards[ticket.CardID]; exists {
		return Card{}, p.rejectLocked(ErrCardExists)
	}
	if len(p.cards) >= p.cfg.MaxCards {
		return Card{}, p.rejectLocked(ErrCardLimit)
	}
	if batch.batch.Members >= p.cfg.BatchCap {
		return Card{}, p.rejectLocked(ErrBatchCap)
	}

	delete(p.tickets, ticketID)
	delete(p.ticketCards, ticket.CardID)
	return p.addPersonalizedLocked(ticket.CardID, ticket.BatchID, ticket.KeySet), nil
}

// AbortPersonalize closes one staged ticket without writing a card.
func (p *Personalizer) AbortPersonalize(ticketID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	ticket, ok := p.tickets[ticketID]
	if !ok {
		return p.rejectLocked(ErrTicketMissing)
	}
	delete(p.tickets, ticketID)
	delete(p.ticketCards, ticket.CardID)
	return nil
}

// Activate moves one personalized card to the active state. The caller's key
// set version must equal the batch's current version and the version recorded
// on the card; only a personalized card may be activated.
func (p *Personalizer) Activate(cardID string, keySet uint64) (Card, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if cardID == "" {
		return Card{}, p.rejectLocked(ErrInvalidArgument)
	}
	storeIndex, ok := p.cards[cardID]
	if !ok {
		return Card{}, p.rejectLocked(ErrCardMissing)
	}
	card := &p.cardStore[storeIndex]
	batch, ok := p.batches[card.BatchID]
	if !ok {
		return Card{}, p.rejectLocked(ErrBatchUnknown)
	}
	if card.State != CardPersonalized {
		return Card{}, p.rejectLocked(ErrCardState)
	}
	if keySet != batch.batch.KeySet || keySet != card.KeySet {
		return Card{}, p.rejectLocked(ErrKeySetStale)
	}

	revision := p.nextRevisionLocked()
	p.changeCardStateLocked(card.BatchID, card, CardActive)
	card.Revision = revision
	card.Generation = p.generation
	p.activity.Activations++
	return *card, nil
}

// Suspend moves one active card to the suspended state.
func (p *Personalizer) Suspend(cardID string) (Card, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if cardID == "" {
		return Card{}, p.rejectLocked(ErrInvalidArgument)
	}
	storeIndex, ok := p.cards[cardID]
	if !ok {
		return Card{}, p.rejectLocked(ErrCardMissing)
	}
	card := &p.cardStore[storeIndex]
	if card.State != CardActive {
		return Card{}, p.rejectLocked(ErrCardState)
	}

	revision := p.nextRevisionLocked()
	p.changeCardStateLocked(card.BatchID, card, CardSuspended)
	card.Revision = revision
	card.Generation = p.generation
	return *card, nil
}

// Revoke moves one card that is not already revoked to the revoked state.
func (p *Personalizer) Revoke(cardID string) (Card, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if cardID == "" {
		return Card{}, p.rejectLocked(ErrInvalidArgument)
	}
	storeIndex, ok := p.cards[cardID]
	if !ok {
		return Card{}, p.rejectLocked(ErrCardMissing)
	}
	card := &p.cardStore[storeIndex]
	if card.State == CardRevoked {
		return Card{}, p.rejectLocked(ErrCardState)
	}

	revision := p.nextRevisionLocked()
	p.changeCardStateLocked(card.BatchID, card, CardRevoked)
	card.Revision = revision
	card.Generation = p.generation
	return *card, nil
}

// RotateKeySet replaces the key set version of one open batch, gives it a fresh
// version and marks usable cards bound to another version as pending
// repersonalization. A successful rotation advances the generation.
func (p *Personalizer) RotateKeySet(batchID string, keySet uint64) (RotationReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if batchID == "" {
		return RotationReport{}, p.rejectLocked(ErrInvalidArgument)
	}
	batch, ok := p.batches[batchID]
	if !ok {
		return RotationReport{}, p.rejectLocked(ErrBatchUnknown)
	}
	if batch.batch.State == BatchSealed {
		return RotationReport{}, p.rejectLocked(ErrBatchSealed)
	}
	if !keyVersionExists(p.cfg.KeySetVersions, keySet) {
		return RotationReport{}, p.rejectLocked(ErrInvalidArgument)
	}
	previous := batch.batch.KeySet
	if keySet == previous {
		return RotationReport{}, p.rejectLocked(ErrKeySetCurrent)
	}

	p.generation++
	revision := p.nextRevisionLocked()
	batch.batch.KeySet = keySet
	batch.batch.Revision = revision
	batch.batch.Generation = p.generation

	repersonalize := 0
	index := p.byBatch[batchID]
	if index != nil {
		for _, storeIndex := range index.order {
			card := &p.cardStore[storeIndex]
			if card.KeySet == keySet {
				continue
			}
			repersonalize++
			if card.State == CardPersonalized || card.State == CardActive {
				p.changeCardStateLocked(card.BatchID, card, CardPending)
			}
			card.Revision = revision
			card.Generation = p.generation
		}
	}
	p.activity.Rotations++

	return RotationReport{
		BatchID:       batchID,
		Previous:      previous,
		KeySet:        keySet,
		Repersonalize: repersonalize,
		Revision:      revision,
		Generation:    p.generation,
	}, nil
}

// Repersonalize personalizes one pending card again under the current key set
// version of its batch.
func (p *Personalizer) Repersonalize(cardID string) (Card, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if cardID == "" {
		return Card{}, p.rejectLocked(ErrInvalidArgument)
	}
	storeIndex, ok := p.cards[cardID]
	if !ok {
		return Card{}, p.rejectLocked(ErrCardMissing)
	}
	card := &p.cardStore[storeIndex]
	batch, ok := p.batches[card.BatchID]
	if !ok {
		return Card{}, p.rejectLocked(ErrBatchUnknown)
	}
	if batch.batch.State == BatchSealed {
		return Card{}, p.rejectLocked(ErrBatchSealed)
	}
	if card.State != CardPending {
		return Card{}, p.rejectLocked(ErrCardState)
	}

	revision := p.nextRevisionLocked()
	p.changeCardStateLocked(card.BatchID, card, CardPersonalized)
	card.KeySet = batch.batch.KeySet
	card.Revision = revision
	card.Generation = p.generation
	p.activity.Personalizations++
	return *card, nil
}

// SealCompleted inspects at most SealBudget open batches, oldest first, and
// seals the non-empty batches whose cards are all active. A pass that seals
// anything advances the generation. The scan cost is proportional to the
// budget, never to the total number of batches.
func (p *Personalizer) SealCompleted() (SealReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	budget := p.cfg.SealBudget
	if budget <= 0 {
		return SealReport{}, p.rejectLocked(ErrInvalidArgument)
	}

	report := SealReport{BudgetLeft: budget, Generation: p.generation}
	sealedBatches := make([]*batchEntry, 0, budget)
	for node := p.batchHead; node != nil && report.Examined < budget; {
		next := node.next
		report.Examined++

		index := p.byBatch[node.batch.BatchID]
		active := 0
		if index != nil {
			active = index.states[CardActive]
		}
		if node.batch.Members > 0 && active == node.batch.Members {
			p.sealOpenBatchLocked(node)
			sealedBatches = append(sealedBatches, node)
			report.Sealed++
			report.Cards += node.batch.Members
		}
		node = next
	}
	report.BudgetLeft = budget - report.Examined

	if report.Sealed > 0 {
		p.generation++
		revision := p.nextRevisionLocked()
		for _, batch := range sealedBatches {
			batch.batch.Revision = revision
			batch.batch.Generation = p.generation
		}
		p.activity.Seals++
		report.Generation = p.generation
	}
	return report, nil
}

// Configure replaces the bounds. Every bound must be positive, MaxCards must
// hold the cards already indexed, BatchCap must hold every batch and
// KeySetVersions must hold every key set version in use. A successful
// configuration advances the generation.
func (p *Personalizer) Configure(cfg CardConfig) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if cfg.MaxCards <= 0 || cfg.BatchCap <= 0 || cfg.KeySetVersions <= 0 || cfg.SealBudget <= 0 {
		return p.rejectLocked(ErrInvalidArgument)
	}
	if len(p.cards) > cfg.MaxCards {
		return p.rejectLocked(ErrCardLimit)
	}
	for _, batch := range p.batches {
		if batch.batch.Members > cfg.BatchCap {
			return p.rejectLocked(ErrBatchCap)
		}
		if !keyVersionExists(cfg.KeySetVersions, batch.batch.KeySet) {
			return p.rejectLocked(ErrInvalidArgument)
		}
	}
	for _, card := range p.cardStore {
		if !keyVersionExists(cfg.KeySetVersions, card.KeySet) {
			return p.rejectLocked(ErrInvalidArgument)
		}
	}

	p.cfg = cfg
	p.generation++
	return nil
}

// Audit reports whether the card table, the batch index, the batches and the
// counters agree.
func (p *Personalizer) Audit() (CardAudit, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	audit := CardAudit{
		Cards:        len(p.cards),
		Batches:      len(p.batches),
		Active:       p.states[CardActive],
		Personalized: p.states[CardPersonalized],
		Pending:      p.states[CardPending],
		Suspended:    p.states[CardSuspended],
		Revoked:      p.states[CardRevoked],
		Revision:     p.revision,
		Generation:   p.generation,
	}

	referenced := make(map[string]struct{}, len(p.cards))
	for batchID, batch := range p.batches {
		index := p.byBatch[batchID]
		members := 0
		if index != nil {
			members = len(index.order)
			for _, storeIndex := range index.order {
				referenced[p.cardStore[storeIndex].CardID] = struct{}{}
			}
		}
		audit.Indexed += members
		if batch.batch.Members != members {
			return audit, fmt.Errorf("%w: batch %s member count %d does not match index %d", ErrBadSnapshot, batchID, batch.batch.Members, members)
		}
	}

	for cardID, storeIndex := range p.cards {
		if _, ok := referenced[cardID]; !ok {
			audit.Orphaned++
		}
		if _, ok := p.batches[p.cardStore[storeIndex].BatchID]; !ok {
			audit.Orphaned++
		}
	}
	return audit, nil
}

// Snapshot exports the cards, the configuration, the revision, the generation
// and the counters as opaque bytes. Batches and their current key set versions
// belong to the live provisioning state and are not part of the payload.
func (p *Personalizer) Snapshot() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	payload := snapshotPayload{
		Magic:      snapshotMagic,
		Version:    1,
		Config:     p.cfg,
		Generation: p.generation,
		Revision:   p.revision,
		Counters:   p.activity,
		Cards:      make([]Card, len(p.cardStore)),
	}
	copy(payload.Cards, p.cardStore)
	sort.Slice(payload.Cards, func(i, j int) bool {
		return payload.Cards[i].CardID < payload.Cards[j].CardID
	})

	var buffer bytes.Buffer
	encoder := gob.NewEncoder(&buffer)
	if err := encoder.Encode(payload); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// Restore replaces the cards, configuration and counters with one snapshot
// atomically. The batches and their key set versions stay as they are; restored
// usable cards that do not align with the current batch version are moved to
// pending repersonalization. A malformed or incompatible payload is rejected
// and leaves the current state untouched.
func (p *Personalizer) Restore(data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	snapshot, err := decodeSnapshot(data)
	if err != nil {
		return p.rejectLocked(ErrBadSnapshot)
	}
	if err := validateSnapshotLocked(snapshot, p); err != nil {
		return p.rejectLocked(ErrBadSnapshot)
	}

	newStore := make([]Card, 0, len(snapshot.Cards))
	newCards := make(map[string]int, len(snapshot.Cards))
	newIndexes := make(map[string]*batchCardIndex, len(p.batches))
	newStates := make(map[string]int)
	for i := range snapshot.Cards {
		card := snapshot.Cards[i]
		batch := p.batches[card.BatchID]

		// A restored usable card bound to a superseded key set can never be
		// activated under the batch's current version; park it for
		// repersonalization while preserving its historical key/state record.
		if card.KeySet != batch.batch.KeySet &&
			(card.State == CardPersonalized || card.State == CardActive) {
			card.State = CardPending
		}

		storeIndex := len(newStore)
		newStore = append(newStore, card)
		newCards[card.CardID] = storeIndex

		index := newIndexes[card.BatchID]
		if index == nil {
			index = newBatchCardIndex()
			newIndexes[card.BatchID] = index
		}
		index.order = append(index.order, storeIndex)
		index.states[card.State]++
		newStates[card.State]++
	}
	for _, index := range newIndexes {
		sort.Slice(index.order, func(i, j int) bool {
			return newStore[index.order[i]].CardID < newStore[index.order[j]].CardID
		})
	}
	for batchID, batch := range p.batches {
		index := newIndexes[batchID]
		if index == nil {
			index = newBatchCardIndex()
			newIndexes[batchID] = index
		}
		batch.batch.Members = len(index.order)
	}

	p.cardStore = newStore
	p.cards = newCards
	p.byBatch = newIndexes
	p.states = newStates
	p.cfg = snapshot.Config
	p.generation = snapshot.Generation
	p.revision = snapshot.Revision
	p.activity = snapshot.Counters
	p.tickets = make(map[string]CardTicket)
	p.ticketCards = make(map[string]string)
	p.ticketSeq = 0
	return nil
}

func newBatchCardIndex() *batchCardIndex {
	return &batchCardIndex{states: make(map[string]int)}
}

func keyVersionExists(versionCount int, version uint64) bool {
	return version != 0 && versionCount > 0 && version <= uint64(versionCount)
}

func validCardState(state string) bool {
	switch state {
	case CardPersonalized, CardActive, CardPending, CardSuspended, CardRevoked:
		return true
	default:
		return false
	}
}

func decodeSnapshot(data []byte) (snapshotPayload, error) {
	var snapshot snapshotPayload
	decoder := gob.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&snapshot); err != nil {
		return snapshotPayload{}, err
	}
	var trailing struct{}
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return snapshotPayload{}, errors.New("unexpected trailing snapshot bytes")
		}
		return snapshotPayload{}, err
	}
	return snapshot, nil
}

func validateSnapshotLocked(snapshot snapshotPayload, p *Personalizer) error {
	if snapshot.Magic != snapshotMagic || snapshot.Version != 1 {
		return ErrBadSnapshot
	}
	cfg := snapshot.Config
	if cfg.MaxCards <= 0 || cfg.BatchCap <= 0 || cfg.KeySetVersions <= 0 || cfg.SealBudget <= 0 {
		return ErrBadSnapshot
	}
	if snapshot.Generation == 0 {
		return ErrBadSnapshot
	}
	counters := snapshot.Counters
	if counters.Personalizations < 0 || counters.Activations < 0 || counters.Rotations < 0 ||
		counters.Seals < 0 || counters.Rejected < 0 {
		return ErrBadSnapshot
	}
	if len(snapshot.Cards) > cfg.MaxCards {
		return ErrBadSnapshot
	}

	seenCards := make(map[string]struct{}, len(snapshot.Cards))
	batchCounts := make(map[string]int)
	for _, card := range snapshot.Cards {
		if card.CardID == "" || card.BatchID == "" {
			return ErrBadSnapshot
		}
		if _, exists := seenCards[card.CardID]; exists {
			return ErrBadSnapshot
		}
		seenCards[card.CardID] = struct{}{}

		batch, exists := p.batches[card.BatchID]
		if !exists {
			return ErrBadSnapshot
		}
		if !keyVersionExists(cfg.KeySetVersions, card.KeySet) {
			return ErrBadSnapshot
		}
		if !validCardState(card.State) {
			return ErrBadSnapshot
		}
		batchCounts[card.BatchID]++
		if batchCounts[card.BatchID] > cfg.BatchCap {
			return ErrBadSnapshot
		}
		if !keyVersionExists(cfg.KeySetVersions, batch.batch.KeySet) {
			return ErrBadSnapshot
		}
	}
	return nil
}

func (p *Personalizer) rejectLocked(err error) error {
	p.activity.Rejected++
	return err
}

func (p *Personalizer) nextRevisionLocked() uint64 {
	p.revision++
	return p.revision
}

func (p *Personalizer) enqueueOpenBatchLocked(batch *batchEntry) {
	batch.prev = p.batchTail
	batch.next = nil
	if p.batchTail != nil {
		p.batchTail.next = batch
	} else {
		p.batchHead = batch
	}
	p.batchTail = batch
}

func (p *Personalizer) removeOpenBatchLocked(batch *batchEntry) {
	if batch.prev != nil {
		batch.prev.next = batch.next
	} else {
		p.batchHead = batch.next
	}
	if batch.next != nil {
		batch.next.prev = batch.prev
	} else {
		p.batchTail = batch.prev
	}
	batch.prev = nil
	batch.next = nil
}

func (p *Personalizer) sealOpenBatchLocked(batch *batchEntry) {
	batch.batch.State = BatchSealed
	p.removeOpenBatchLocked(batch)
}

func (p *Personalizer) addPersonalizedLocked(cardID, batchID string, keySet uint64) Card {
	revision := p.nextRevisionLocked()
	card := Card{
		CardID:     cardID,
		BatchID:    batchID,
		KeySet:     keySet,
		State:      CardPersonalized,
		Revision:   revision,
		Generation: p.generation,
	}
	storeIndex := len(p.cardStore)
	p.cardStore = append(p.cardStore, card)
	p.cards[cardID] = storeIndex

	index := p.byBatch[batchID]
	if index == nil {
		index = newBatchCardIndex()
		p.byBatch[batchID] = index
	}
	position := sort.Search(len(index.order), func(i int) bool {
		return p.cardStore[index.order[i]].CardID >= cardID
	})
	index.order = append(index.order, 0)
	copy(index.order[position+1:], index.order[position:])
	index.order[position] = storeIndex

	index.states[CardPersonalized]++
	p.states[CardPersonalized]++
	p.batches[batchID].batch.Members++
	p.activity.Personalizations++
	return card
}

func (p *Personalizer) changeCardStateLocked(batchID string, card *Card, newState string) {
	oldState := card.State
	p.states[oldState]--
	p.states[newState]++

	index := p.byBatch[batchID]
	if index != nil {
		index.states[oldState]--
		index.states[newState]++
	}
	card.State = newState
}

func (p *Personalizer) cardIDsByStateLocked(state string) []string {
	ids := make([]string, 0, p.states[state])
	for cardID, storeIndex := range p.cards {
		if p.cardStore[storeIndex].State == state {
			ids = append(ids, cardID)
		}
	}
	sort.Strings(ids)
	return ids
}
