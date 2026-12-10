package task

import (
	"bytes"
	"encoding/json"
	"sort"
)

const railSnapshotMagic = "gsb-batch67-go-game-train-rail-block-reservation-v1"
const railSnapshotVersion = 1

type railConfigDocument struct {
	MaxTrains  int `json:"max_trains"`
	MaxBlocks  int `json:"max_blocks"`
	MaxRoutes  int `json:"max_routes"`
	SealBudget int `json:"seal_budget"`
}

type railFactDocument struct {
	ID                string   `json:"id"`
	TrainID           string   `json:"train_id"`
	ConsistGeneration uint64   `json:"consist_generation"`
	Token             uint64   `json:"token"`
	Seq               uint64   `json:"seq"`
	Revision          uint64   `json:"revision"`
	Status            uint8    `json:"status"`
	Blocks            []string `json:"blocks"`
	From              string   `json:"from"`
	To                string   `json:"to"`
}

type railSnapshotDocument struct {
	Magic       string              `json:"magic"`
	Version     int                 `json:"version"`
	Config      railConfigDocument  `json:"config"`
	Generation  uint64              `json:"generation"`
	Revision    uint64              `json:"revision"`
	Sequence    uint64              `json:"sequence"`
	TicketOrder []string            `json:"ticket_order"`
	Stats       RailStats           `json:"stats"`
	Trains      []TrainRecord       `json:"trains"`
	Blocks      []RailBlock         `json:"blocks"`
	Facts       []railFactDocument  `json:"facts"`
	Tickets     map[string]string   `json:"tickets"`
	Saved       map[string]string   `json:"saved"`
	Occupancy   map[string][]string `json:"occupancy"`
}

func railConfigFromDocument(doc railConfigDocument) RailConfig {
	return RailConfig{
		MaxTrains:  doc.MaxTrains,
		MaxBlocks:  doc.MaxBlocks,
		MaxRoutes:  doc.MaxRoutes,
		SealBudget: doc.SealBudget,
	}
}

func railConfigToDocument(cfg RailConfig) railConfigDocument {
	return railConfigDocument{
		MaxTrains:  cfg.MaxTrains,
		MaxBlocks:  cfg.MaxBlocks,
		MaxRoutes:  cfg.MaxRoutes,
		SealBudget: cfg.SealBudget,
	}
}

func sortedMapKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Snapshot exports a consistent opaque payload containing every generation,
// pending ticket, committed route, suspended route and occupancy entry.
func (l *TrainBlockLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	doc := railSnapshotDocument{
		Magic:      railSnapshotMagic,
		Version:    railSnapshotVersion,
		Config:     railConfigToDocument(l.cfg),
		Generation: l.generation,
		Revision:   l.revision,
		Sequence:   l.sequence,
		Stats:      l.stats,
		Tickets:    make(map[string]string, len(l.tickets)),
		Saved:      make(map[string]string, len(l.saved)),
		Occupancy:  make(map[string][]string, len(l.occupancy)),
	}

	for _, trainID := range sortedMapKeys(l.trains) {
		doc.Trains = append(doc.Trains, *l.trains[trainID])
	}
	for _, blockID := range sortedMapKeys(l.blocks) {
		doc.Blocks = append(doc.Blocks, l.blocks[blockID].block)
	}
	for _, factID := range sortedMapKeys(l.facts) {
		fact := l.facts[factID]
		doc.Facts = append(doc.Facts, railFactDocument{
			ID:                fact.ID,
			TrainID:           fact.TrainID,
			ConsistGeneration: fact.ConsistGeneration,
			Token:             fact.Token,
			Seq:               fact.Seq,
			Revision:          fact.Revision,
			Status:            uint8(fact.Status),
			Blocks:            cloneStringSlice(fact.Blocks),
			From:              fact.From,
			To:                fact.To,
		})
	}
	for trainID, fact := range l.tickets {
		doc.Tickets[trainID] = fact.ID
	}
	for trainID, fact := range l.saved {
		doc.Saved[trainID] = fact.ID
	}
	for blockID, occupants := range l.occupancy {
		doc.Occupancy[blockID] = cloneStringSlice(occupants)
	}
	for currentID := l.ticketHead; currentID != ""; {
		fact := l.tickets[currentID]
		if fact == nil {
			break
		}
		doc.TicketOrder = append(doc.TicketOrder, currentID)
		currentID = fact.QueueNext
	}

	payload, err := json.Marshal(&doc)
	if err != nil {
		return nil, err
	}
	return append([]byte(railSnapshotMagic+"\n"), payload...), nil
}

func prepareRailSnapshot(doc *railSnapshotDocument) (*TrainBlockLedger, error) {
	if doc == nil || doc.Magic != railSnapshotMagic || doc.Version != railSnapshotVersion {
		return nil, ErrBadSnapshot
	}
	ledger := NewTrainBlockLedger(railConfigFromDocument(doc.Config))
	ledger.generation = doc.Generation
	ledger.revision = doc.Revision
	ledger.sequence = doc.Sequence
	ledger.stats = doc.Stats
	ledger.stats.Generation = doc.Generation
	ledger.stats.Revision = doc.Revision

	for _, record := range doc.Trains {
		if record.ID == "" {
			return nil, ErrBadSnapshot
		}
		train := record
		if _, exists := ledger.trains[train.ID]; exists {
			return nil, ErrBadSnapshot
		}
		ledger.trains[train.ID] = &train
	}
	for _, block := range doc.Blocks {
		if block.ID == "" {
			return nil, ErrBadSnapshot
		}
		stored := block
		if _, exists := ledger.blocks[stored.ID]; exists {
			return nil, ErrBadSnapshot
		}
		ledger.blocks[stored.ID] = &railBlockState{block: stored}
	}
	for _, item := range doc.Facts {
		if item.ID == "" || item.TrainID == "" || len(item.Blocks) < 2 {
			return nil, ErrBadSnapshot
		}
		if item.Status > uint8(railRouteSuspended) {
			return nil, ErrBadSnapshot
		}
		fact := &routeFact{
			ID:                item.ID,
			TrainID:           item.TrainID,
			ConsistGeneration: item.ConsistGeneration,
			Token:             item.Token,
			Seq:               item.Seq,
			Revision:          item.Revision,
			Status:            railRouteStatus(item.Status),
			Blocks:            cloneStringSlice(item.Blocks),
			From:              item.From,
			To:                item.To,
		}
		if _, exists := ledger.facts[fact.ID]; exists {
			return nil, ErrBadSnapshot
		}
		ledger.facts[fact.ID] = fact
	}
	for blockID, occupants := range doc.Occupancy {
		if blockID == "" {
			return nil, ErrBadSnapshot
		}
		ledger.occupancy[blockID] = sortedStringSlice(occupants)
	}
	for trainID, factID := range doc.Tickets {
		fact := ledger.facts[factID]
		if trainID == "" || fact == nil || fact.TrainID != trainID || fact.Status != railRoutePending {
			return nil, ErrBadSnapshot
		}
		if _, exists := ledger.tickets[trainID]; exists {
			return nil, ErrBadSnapshot
		}
		ledger.tickets[trainID] = fact
	}
	for trainID, factID := range doc.Saved {
		fact := ledger.facts[factID]
		if trainID == "" || fact == nil || fact.TrainID != trainID || fact.Status != railRouteSuspended {
			return nil, ErrBadSnapshot
		}
		if _, exists := ledger.saved[trainID]; exists {
			return nil, ErrBadSnapshot
		}
		ledger.saved[trainID] = fact
	}

	if len(doc.TicketOrder) > 0 {
		for _, trainID := range doc.TicketOrder {
			fact := ledger.tickets[trainID]
			if fact == nil {
				return nil, ErrBadSnapshot
			}
			ledger.linkTicketTailLocked(fact)
		}
	} else {
		for _, fact := range ledger.tickets {
			ledger.linkTicketTailLocked(fact)
		}
	}
	return ledger, nil
}

// Restore validates the complete payload before atomically replacing state.
func (l *TrainBlockLedger) Restore(data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	prefix := []byte(railSnapshotMagic + "\n")
	if len(data) < len(prefix) || !bytes.Equal(data[:len(prefix)], prefix) {
		return ErrBadSnapshot
	}
	var document railSnapshotDocument
	if err := json.Unmarshal(data[len(prefix):], &document); err != nil {
		return ErrBadSnapshot
	}
	restored, err := prepareRailSnapshot(&document)
	if err != nil {
		return ErrBadSnapshot
	}
	if err := restored.Validate(); err != nil {
		return ErrBadSnapshot
	}

	l.cfg = restored.cfg
	l.generation = restored.generation
	l.revision = restored.revision
	l.sequence = restored.sequence
	l.ticketHead = restored.ticketHead
	l.ticketTail = restored.ticketTail
	l.trains = restored.trains
	l.blocks = restored.blocks
	l.facts = restored.facts
	l.tickets = restored.tickets
	l.saved = restored.saved
	l.occupancy = restored.occupancy
	l.stats = restored.stats
	return nil
}
