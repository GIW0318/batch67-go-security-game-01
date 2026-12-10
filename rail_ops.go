package task

import (
	"fmt"
	"sort"
)

func (l *TrainBlockLedger) AddTrain(trainID, consistID string) (TrainRecord, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if trainID == "" || consistID == "" {
		return TrainRecord{}, l.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := l.trains[trainID]; exists {
		return TrainRecord{}, l.rejectLocked(ErrTrainExists)
	}
	if len(l.trains) >= l.cfg.MaxTrains {
		return TrainRecord{}, l.rejectLocked(ErrTrainLimit)
	}
	l.advanceRevisionLocked()
	record := &TrainRecord{
		ID:                trainID,
		Consist:           consistID,
		ConsistGeneration: 1,
		Revision:          l.revision,
	}
	l.trains[trainID] = record
	l.stats.Trains = len(l.trains)
	return *record, nil
}

func (l *TrainBlockLedger) Reconsist(trainID, consistID string) (TrainRecord, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if trainID == "" || consistID == "" {
		return TrainRecord{}, l.rejectLocked(ErrInvalidArgument)
	}
	train, ok := l.trains[trainID]
	if !ok {
		return TrainRecord{}, l.rejectLocked(ErrTrainUnknown)
	}
	if train.Consist == consistID {
		return TrainRecord{}, l.rejectLocked(ErrConsistSame)
	}
	train.Consist = consistID
	train.ConsistGeneration++
	l.advanceRevisionLocked()
	train.Revision = l.revision
	return *train, nil
}

func (l *TrainBlockLedger) Retire(trainID string) (TrainRecord, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	train, ok := l.trains[trainID]
	if !ok {
		return TrainRecord{}, l.rejectLocked(ErrTrainUnknown)
	}
	retired := *train

	if train.Route != "" {
		if fact := l.facts[train.Route]; fact != nil && fact.TrainID == train.ID {
			l.releaseFactOccupancyLocked(fact)
			delete(l.facts, fact.ID)
			l.stats.Routes--
			l.stats.Occupied -= len(fact.Blocks)
		}
		train.Route = ""
		train.Blocks = 0
	}
	if fact, ok := l.saved[train.ID]; ok {
		delete(l.saved, train.ID)
		delete(l.facts, fact.ID)
	}
	if fact, ok := l.tickets[train.ID]; ok {
		l.unlinkTicketLocked(fact)
		delete(l.tickets, train.ID)
		delete(l.facts, fact.ID)
	}

	delete(l.trains, trainID)
	l.stats.Trains = len(l.trains)
	l.advanceRevisionLocked()
	return retired, nil
}

func (l *TrainBlockLedger) AddBlock(block RailBlock) (RailBlock, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if block.ID == "" || block.From == "" || block.To == "" || block.From == block.To || block.Capacity <= 0 {
		return RailBlock{}, l.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := l.blocks[block.ID]; exists {
		return RailBlock{}, l.rejectLocked(ErrBlockExists)
	}
	if len(l.blocks) >= l.cfg.MaxBlocks {
		return RailBlock{}, l.rejectLocked(ErrBlockLimit)
	}
	stored := RailBlock{
		ID:         block.ID,
		From:       block.From,
		To:         block.To,
		Capacity:   block.Capacity,
		Occupied:   0,
		Active:     true,
		Generation: 1,
	}
	l.blocks[stored.ID] = &railBlockState{block: stored}
	l.stats.Blocks = len(l.blocks)
	l.advanceRevisionLocked()
	l.advanceGenerationLocked()
	return stored, nil
}

func (l *TrainBlockLedger) RelinkBlock(blockID, from, to string) (RailBlock, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if blockID == "" || from == "" || to == "" || from == to {
		return RailBlock{}, l.rejectLocked(ErrInvalidArgument)
	}
	state, ok := l.blocks[blockID]
	if !ok {
		return RailBlock{}, l.rejectLocked(ErrBlockUnknown)
	}
	if !state.block.Active {
		return RailBlock{}, l.rejectLocked(ErrBlockClosed)
	}
	if state.block.Occupied != 0 {
		return RailBlock{}, l.rejectLocked(ErrBlockOccupied)
	}
	state.block.From = from
	state.block.To = to
	state.block.Generation++
	l.advanceRevisionLocked()
	l.advanceGenerationLocked()
	return state.block, nil
}

func (l *TrainBlockLedger) CloseBlock(blockID string) (RailBlock, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	state, ok := l.blocks[blockID]
	if !ok {
		return RailBlock{}, l.rejectLocked(ErrBlockUnknown)
	}
	if !state.block.Active {
		return RailBlock{}, l.rejectLocked(ErrBlockClosed)
	}
	if state.block.Occupied != 0 {
		return RailBlock{}, l.rejectLocked(ErrBlockOccupied)
	}
	state.block.Active = false
	l.advanceRevisionLocked()
	l.advanceGenerationLocked()
	return state.block, nil
}

// inspectRouteLocked performs direct map checks for exactly the route blocks.
func (l *TrainBlockLedger) inspectRouteLocked(blocks []string, expectedFrom, expectedTo string, checkEnds bool) ([]*railBlockState, []string, string, string, error) {
	if len(blocks) < 2 {
		return nil, nil, "", "", ErrInvalidArgument
	}
	seen := make(map[string]struct{}, len(blocks))
	states := make([]*railBlockState, 0, len(blocks))
	canonical := make([]string, 0, len(blocks))
	for _, blockID := range blocks {
		if blockID == "" {
			return nil, nil, "", "", ErrBlockUnknown
		}
		if _, duplicate := seen[blockID]; duplicate {
			return nil, nil, "", "", ErrBlockDuplicate
		}
		seen[blockID] = struct{}{}
		state, ok := l.blocks[blockID]
		if !ok {
			return nil, nil, "", "", ErrBlockUnknown
		}
		if !state.block.Active {
			return nil, nil, "", "", ErrBlockClosed
		}
		if state.block.Occupied >= state.block.Capacity {
			return nil, nil, "", "", ErrBlockOccupied
		}
		states = append(states, state)
		canonical = append(canonical, state.block.ID)
	}
	for index := 0; index+1 < len(states); index++ {
		if states[index].block.To != states[index+1].block.From {
			return nil, nil, "", "", ErrBlockOrder
		}
	}
	from := states[0].block.From
	to := states[len(states)-1].block.To
	if checkEnds && (from != expectedFrom || to != expectedTo) {
		return nil, nil, "", "", ErrBlockOrder
	}
	return states, canonical, from, to, nil
}

func (l *TrainBlockLedger) linkTicketTailLocked(fact *routeFact) {
	fact.QueuePrev = l.ticketTail
	fact.QueueNext = ""
	if l.ticketTail == "" {
		l.ticketHead = fact.TrainID
		l.ticketTail = fact.TrainID
		return
	}
	if tail := l.tickets[l.ticketTail]; tail != nil {
		tail.QueueNext = fact.TrainID
	}
	l.ticketTail = fact.TrainID
}

func (l *TrainBlockLedger) unlinkTicketLocked(fact *routeFact) {
	if fact.QueuePrev != "" {
		if previous := l.tickets[fact.QueuePrev]; previous != nil {
			previous.QueueNext = fact.QueueNext
		}
	} else if l.ticketHead == fact.TrainID {
		l.ticketHead = fact.QueueNext
	}
	if fact.QueueNext != "" {
		if next := l.tickets[fact.QueueNext]; next != nil {
			next.QueuePrev = fact.QueuePrev
		}
	} else if l.ticketTail == fact.TrainID {
		l.ticketTail = fact.QueuePrev
	}
	fact.QueuePrev = ""
	fact.QueueNext = ""
}

func (l *TrainBlockLedger) addOccupantLocked(state *railBlockState, blockID, trainID string) {
	occupants := l.occupancy[blockID]
	position := sort.SearchStrings(occupants, trainID)
	if position == len(occupants) || occupants[position] != trainID {
		occupants = append(occupants, "")
		copy(occupants[position+1:], occupants[position:])
		occupants[position] = trainID
		l.occupancy[blockID] = occupants
	}
	state.block.Occupied++
}

func (l *TrainBlockLedger) removeOccupantLocked(blockID, trainID string) {
	occupants := l.occupancy[blockID]
	position := sort.SearchStrings(occupants, trainID)
	if position < len(occupants) && occupants[position] == trainID {
		occupants = append(occupants[:position], occupants[position+1:]...)
		if len(occupants) == 0 {
			delete(l.occupancy, blockID)
		} else {
			l.occupancy[blockID] = occupants
		}
	}
	if state := l.blocks[blockID]; state != nil && state.block.Occupied > 0 {
		state.block.Occupied--
	}
}

func (l *TrainBlockLedger) releaseFactOccupancyLocked(fact *routeFact) {
	for _, blockID := range fact.Blocks {
		l.removeOccupantLocked(blockID, fact.TrainID)
	}
}

func routeReceiptFromFact(fact *routeFact, revision uint64) RouteReceipt {
	return RouteReceipt{
		TrainID:           fact.TrainID,
		Route:             fact.ID,
		Blocks:            len(fact.Blocks),
		From:              fact.From,
		To:                fact.To,
		ConsistGeneration: fact.ConsistGeneration,
		Revision:          revision,
	}
}

func (l *TrainBlockLedger) BeginRoute(trainID string, blocks []string) (RouteTicket, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if trainID == "" || len(blocks) < 2 {
		return RouteTicket{}, l.rejectLocked(ErrInvalidArgument)
	}
	train, ok := l.trains[trainID]
	if !ok {
		return RouteTicket{}, l.rejectLocked(ErrTrainUnknown)
	}
	if _, pending := l.tickets[train.ID]; pending || train.Route != "" {
		return RouteTicket{}, l.rejectLocked(ErrTicketPending)
	}
	if l.stats.Routes >= l.cfg.MaxRoutes {
		return RouteTicket{}, l.rejectLocked(ErrRouteLimit)
	}
	_, canonicalBlocks, from, to, err := l.inspectRouteLocked(blocks, "", "", false)
	if err != nil {
		return RouteTicket{}, l.rejectLocked(err)
	}

	l.sequence++
	fact := &routeFact{
		ID:                fmt.Sprintf("route-%d", l.sequence),
		TrainID:           train.ID,
		ConsistGeneration: train.ConsistGeneration,
		Token:             l.sequence,
		Seq:               l.sequence,
		Status:            railRoutePending,
		Blocks:            canonicalBlocks,
		From:              from,
		To:                to,
	}
	l.facts[fact.ID] = fact
	l.tickets[train.ID] = fact
	l.linkTicketTailLocked(fact)
	l.advanceRevisionLocked()
	fact.Revision = l.revision

	return RouteTicket{
		TrainID:           fact.TrainID,
		ConsistGeneration: fact.ConsistGeneration,
		Token:             fact.Token,
		Blocks:            len(fact.Blocks),
		Revision:          fact.Revision,
	}, nil
}

func (l *TrainBlockLedger) CommitRoute(trainID string) (RouteReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fact, ok := l.tickets[trainID]
	if !ok {
		return RouteReceipt{}, l.rejectLocked(ErrTicketUnknown)
	}
	train := l.trains[fact.TrainID]
	if train == nil {
		return RouteReceipt{}, l.rejectLocked(ErrTrainUnknown)
	}
	if train.ConsistGeneration != fact.ConsistGeneration {
		return RouteReceipt{}, l.rejectLocked(fmt.Errorf("%w: consist generation changed", ErrInvalidArgument))
	}
	states, _, _, _, err := l.inspectRouteLocked(fact.Blocks, fact.From, fact.To, true)
	if err != nil {
		return RouteReceipt{}, l.rejectLocked(err)
	}

	for index, blockID := range fact.Blocks {
		l.addOccupantLocked(states[index], blockID, fact.TrainID)
	}
	fact.Status = railRouteCommitted
	l.unlinkTicketLocked(fact)
	delete(l.tickets, fact.TrainID)

	train.Route = fact.ID
	train.Blocks = len(fact.Blocks)
	l.stats.Routes++
	l.stats.Occupied += len(fact.Blocks)
	l.stats.Reservations++
	l.advanceRevisionLocked()
	fact.Revision = l.revision
	return routeReceiptFromFact(fact, l.revision), nil
}

func (l *TrainBlockLedger) AbortRoute(trainID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	fact, ok := l.tickets[trainID]
	if !ok {
		return l.rejectLocked(ErrTicketUnknown)
	}
	l.unlinkTicketLocked(fact)
	delete(l.tickets, fact.TrainID)
	delete(l.facts, fact.ID)
	l.advanceRevisionLocked()
	return nil
}

func (l *TrainBlockLedger) Suspend(trainID string) (RouteReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	train, ok := l.trains[trainID]
	if !ok {
		return RouteReceipt{}, l.rejectLocked(ErrTrainUnknown)
	}
	fact := l.facts[train.Route]
	if train.Route == "" || fact == nil || fact.Status != railRouteCommitted || fact.TrainID != train.ID {
		return RouteReceipt{}, l.rejectLocked(ErrRouteUnknown)
	}

	l.releaseFactOccupancyLocked(fact)
	fact.Status = railRouteSuspended
	l.saved[train.ID] = fact
	train.Route = ""
	train.Blocks = 0
	l.stats.Routes--
	l.stats.Occupied -= len(fact.Blocks)
	l.stats.Releases++
	l.advanceRevisionLocked()
	fact.Revision = l.revision
	return routeReceiptFromFact(fact, l.revision), nil
}

func (l *TrainBlockLedger) Resume(trainID string) (RouteReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	train, ok := l.trains[trainID]
	if !ok {
		return RouteReceipt{}, l.rejectLocked(ErrTrainUnknown)
	}
	fact, ok := l.saved[train.ID]
	if !ok || fact.Status != railRouteSuspended || fact.TrainID != train.ID {
		return RouteReceipt{}, l.rejectLocked(ErrRouteUnknown)
	}
	if l.stats.Routes >= l.cfg.MaxRoutes {
		return RouteReceipt{}, l.rejectLocked(ErrRouteLimit)
	}
	states, _, _, _, err := l.inspectRouteLocked(fact.Blocks, fact.From, fact.To, true)
	if err != nil {
		return RouteReceipt{}, l.rejectLocked(err)
	}

	for index, blockID := range fact.Blocks {
		l.addOccupantLocked(states[index], blockID, fact.TrainID)
	}
	fact.Status = railRouteCommitted
	delete(l.saved, train.ID)
	train.Route = fact.ID
	train.Blocks = len(fact.Blocks)
	l.stats.Routes++
	l.stats.Occupied += len(fact.Blocks)
	l.stats.Reservations++
	l.advanceRevisionLocked()
	fact.Revision = l.revision
	return routeReceiptFromFact(fact, l.revision), nil
}

func (l *TrainBlockLedger) Release(trainID string) (RouteReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	train, ok := l.trains[trainID]
	if !ok {
		return RouteReceipt{}, l.rejectLocked(ErrTrainUnknown)
	}
	if train.Route != "" {
		fact := l.facts[train.Route]
		if fact == nil || fact.Status != railRouteCommitted || fact.TrainID != train.ID {
			return RouteReceipt{}, l.rejectLocked(ErrRouteUnknown)
		}
		l.releaseFactOccupancyLocked(fact)
		delete(l.facts, fact.ID)
		train.Route = ""
		train.Blocks = 0
		l.stats.Routes--
		l.stats.Occupied -= len(fact.Blocks)
		l.stats.Releases++
		l.advanceRevisionLocked()
		return routeReceiptFromFact(fact, l.revision), nil
	}
	if fact, ok := l.tickets[train.ID]; ok {
		l.unlinkTicketLocked(fact)
		delete(l.tickets, train.ID)
		delete(l.facts, fact.ID)
		l.advanceRevisionLocked()
		return routeReceiptFromFact(fact, l.revision), nil
	}
	return RouteReceipt{}, l.rejectLocked(ErrRouteUnknown)
}

func (l *TrainBlockLedger) Seal() (SealReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	budget := l.cfg.SealBudget
	report := SealReport{Generation: l.generation, BudgetLeft: budget}
	currentID := l.ticketHead
	for currentID != "" && report.Examined < budget {
		fact := l.tickets[currentID]
		if fact == nil {
			break
		}
		report.Examined++
		nextID := fact.QueueNext
		train := l.trains[fact.TrainID]
		stale := train == nil || train.ConsistGeneration != fact.ConsistGeneration
		if stale {
			l.unlinkTicketLocked(fact)
			delete(l.tickets, fact.TrainID)
			delete(l.facts, fact.ID)
			l.stats.Seals++
			report.Sealed++
		}
		currentID = nextID
	}
	report.Remaining = len(l.tickets)
	if budget >= report.Examined {
		report.BudgetLeft = budget - report.Examined
	} else {
		report.BudgetLeft = 0
	}
	if report.Sealed > 0 {
		l.advanceGenerationLocked()
		l.advanceRevisionLocked()
		report.Generation = l.generation
	}
	return report, nil
}
