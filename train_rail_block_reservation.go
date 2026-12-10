package task

import (
	"errors"
	"sort"
	"sync"
)

var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTrainUnknown    = errors.New("train is not registered")
	ErrTrainExists     = errors.New("train is already registered")
	ErrTrainLimit      = errors.New("train capacity reached")
	ErrConsistSame     = errors.New("consist is already coupled")
	ErrBlockUnknown    = errors.New("block is not registered")
	ErrBlockExists     = errors.New("block is already registered")
	ErrBlockClosed     = errors.New("block is closed")
	ErrBlockOccupied   = errors.New("block is still occupied")
	ErrBlockLimit      = errors.New("block capacity reached")
	ErrBlockDuplicate  = errors.New("block appears twice in one route")
	ErrBlockOrder      = errors.New("blocks do not connect in the given order")
	ErrRouteLimit      = errors.New("route capacity reached")
	ErrRouteUnknown    = errors.New("route is not recorded")
	ErrTicketUnknown   = errors.New("route ticket is not pending")
	ErrTicketPending   = errors.New("another route ticket is already pending")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

type RailConfig struct {
	MaxTrains  int
	MaxBlocks  int
	MaxRoutes  int
	SealBudget int
}

type RailBlock struct {
	ID         string
	From       string
	To         string
	Capacity   int
	Occupied   int
	Active     bool
	Generation uint64
}

type TrainRecord struct {
	ID                string
	Consist           string
	ConsistGeneration uint64
	Blocks            int
	Route             string
	Revision          uint64
}

type RouteTicket struct {
	TrainID           string
	ConsistGeneration uint64
	Token             uint64
	Blocks            int
	Revision          uint64
}

type RouteReceipt struct {
	TrainID           string
	Route             string
	Blocks            int
	From              string
	To                string
	ConsistGeneration uint64
	Revision          uint64
}

type SealReport struct {
	Examined   int
	Sealed     int
	Remaining  int
	BudgetLeft int
	Generation uint64
}

type RailStats struct {
	Trains       int
	Blocks       int
	Occupied     int
	Routes       int
	Reservations int64
	Releases     int64
	Seals        int64
	Rejected     int64
	Revision     uint64
	Generation   uint64
}

type railRouteStatus uint8

const (
	railRoutePending railRouteStatus = iota
	railRouteCommitted
	railRouteSuspended
)

type railBlockState struct {
	block RailBlock
}

type routeFact struct {
	ID                string
	TrainID           string
	ConsistGeneration uint64
	Token             uint64
	Seq               uint64
	Revision          uint64
	Status            railRouteStatus
	Blocks            []string
	From              string
	To                string
	QueuePrev         string
	QueueNext         string
}

type TrainBlockLedger struct {
	cfg        RailConfig
	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64

	ticketHead string
	ticketTail string

	trains    map[string]*TrainRecord
	blocks    map[string]*railBlockState
	facts     map[string]*routeFact
	tickets   map[string]*routeFact
	saved     map[string]*routeFact
	occupancy map[string][]string
	stats     RailStats
}

func NewTrainBlockLedger(cfg RailConfig) *TrainBlockLedger {
	return &TrainBlockLedger{
		cfg:        cfg,
		generation: 1,
		trains:     make(map[string]*TrainRecord),
		blocks:     make(map[string]*railBlockState),
		facts:      make(map[string]*routeFact),
		tickets:    make(map[string]*routeFact),
		saved:      make(map[string]*routeFact),
		occupancy:  make(map[string][]string),
		stats:      RailStats{Generation: 1},
	}
}

func validRailConfig(cfg RailConfig) bool {
	return cfg.MaxTrains > 0 && cfg.MaxBlocks > 0 && cfg.MaxRoutes > 0 && cfg.SealBudget > 0
}

func cloneStringSlice(values []string) []string {
	result := make([]string, len(values))
	copy(result, values)
	return result
}

func sortedStringSlice(values []string) []string {
	result := cloneStringSlice(values)
	sort.Strings(result)
	return result
}

func (l *TrainBlockLedger) rejectLocked(err error) error {
	l.stats.Rejected++
	return err
}

func (l *TrainBlockLedger) advanceRevisionLocked() {
	l.revision++
	l.stats.Revision = l.revision
}

func (l *TrainBlockLedger) advanceGenerationLocked() {
	l.generation++
	l.stats.Generation = l.generation
}

func (l *TrainBlockLedger) Config() RailConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

func (l *TrainBlockLedger) Configure(cfg RailConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validRailConfig(cfg) {
		return l.rejectLocked(ErrInvalidArgument)
	}
	l.cfg = cfg
	l.advanceGenerationLocked()
	return nil
}

func (l *TrainBlockLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

func (l *TrainBlockLedger) Revision() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.revision
}

func (l *TrainBlockLedger) Stats() RailStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

func (l *TrainBlockLedger) Train(trainID string) (TrainRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	record, ok := l.trains[trainID]
	if !ok {
		return TrainRecord{}, false
	}
	return *record, true
}

func (l *TrainBlockLedger) Trains() []TrainRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	ids := make([]string, 0, len(l.trains))
	for trainID := range l.trains {
		ids = append(ids, trainID)
	}
	sort.Strings(ids)
	result := make([]TrainRecord, 0, len(ids))
	for _, trainID := range ids {
		result = append(result, *l.trains[trainID])
	}
	return result
}

func (l *TrainBlockLedger) Block(blockID string) (RailBlock, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	state, ok := l.blocks[blockID]
	if !ok {
		return RailBlock{}, false
	}
	return state.block, true
}

func (l *TrainBlockLedger) Blocks(trainID string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	train := l.trains[trainID]
	if train == nil || train.Route == "" {
		return []string{}
	}
	fact := l.facts[train.Route]
	if fact == nil || fact.Status != railRouteCommitted {
		return []string{}
	}
	return sortedStringSlice(fact.Blocks)
}

func (l *TrainBlockLedger) Order(trainID string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	train := l.trains[trainID]
	if train == nil || train.Route == "" {
		return []string{}
	}
	fact := l.facts[train.Route]
	if fact == nil || fact.Status != railRouteCommitted {
		return []string{}
	}
	return cloneStringSlice(fact.Blocks)
}

func (l *TrainBlockLedger) Occupants(blockID string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	occupants := l.occupancy[blockID]
	if len(occupants) == 0 {
		return []string{}
	}
	return cloneStringSlice(occupants)
}

func (l *TrainBlockLedger) Pending(trainID string) (RouteTicket, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fact, ok := l.tickets[trainID]
	if !ok {
		return RouteTicket{}, false
	}
	return RouteTicket{
		TrainID:           fact.TrainID,
		ConsistGeneration: fact.ConsistGeneration,
		Token:             fact.Token,
		Blocks:            len(fact.Blocks),
		Revision:          fact.Revision,
	}, true
}
