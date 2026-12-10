package task

import (
	"fmt"
	"sort"
)

func containsSortedString(values []string, wanted string) bool {
	position := sort.SearchStrings(values, wanted)
	return position < len(values) && values[position] == wanted
}

func railInvariantError(format string, args ...any) error {
	return fmt.Errorf("rail ledger invariant violation: "+format, args...)
}

// Validate checks the shared route facts against trains, tickets, saved routes,
// the reverse occupancy table and counters.
func (l *TrainBlockLedger) Validate() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.validateLocked()
}

func (l *TrainBlockLedger) validateLocked() error {
	if l.stats.Trains != len(l.trains) {
		return railInvariantError("train counter %d does not match %d trains", l.stats.Trains, len(l.trains))
	}
	if l.stats.Blocks != len(l.blocks) {
		return railInvariantError("block counter %d does not match %d blocks", l.stats.Blocks, len(l.blocks))
	}
	if l.stats.Generation != l.generation {
		return railInvariantError("stats generation %d does not match %d", l.stats.Generation, l.generation)
	}
	if l.stats.Revision != l.revision {
		return railInvariantError("stats revision %d does not match %d", l.stats.Revision, l.revision)
	}

	totalOccupied := 0
	for blockID, state := range l.blocks {
		if state.block.ID != blockID {
			return railInvariantError("block map key %q does not match record %q", blockID, state.block.ID)
		}
		occupants := l.occupancy[blockID]
		if state.block.Occupied != len(occupants) {
			return railInvariantError("block %s occupied count %d does not match %d reverse entries", blockID, state.block.Occupied, len(occupants))
		}
		if !sort.StringsAreSorted(occupants) {
			return railInvariantError("occupants of block %s are not sorted", blockID)
		}
		seen := make(map[string]struct{}, len(occupants))
		for _, trainID := range occupants {
			if trainID == "" {
				return railInvariantError("block %s has an empty occupant", blockID)
			}
			if _, duplicate := seen[trainID]; duplicate {
				return railInvariantError("block %s lists train %s more than once", blockID, trainID)
			}
			seen[trainID] = struct{}{}
			if _, ok := l.trains[trainID]; !ok {
				return railInvariantError("block %s occupied by unknown train %s", blockID, trainID)
			}
		}
		totalOccupied += state.block.Occupied
	}
	for blockID, occupants := range l.occupancy {
		if _, ok := l.blocks[blockID]; !ok {
			return railInvariantError("reverse occupancy references unknown block %s", blockID)
		}
		if len(occupants) == 0 {
			return railInvariantError("empty occupancy index remains for block %s", blockID)
		}
	}
	if l.stats.Occupied != totalOccupied {
		return railInvariantError("occupied counter %d does not match total %d", l.stats.Occupied, totalOccupied)
	}

	committedRoutes := 0
	pendingTickets := 0
	savedRoutes := 0
	for factID, fact := range l.facts {
		if fact.ID != factID {
			return railInvariantError("fact map key %q does not match fact %q", factID, fact.ID)
		}
		if fact.TrainID == "" || len(fact.Blocks) < 2 {
			return railInvariantError("fact %s has invalid identity or route length", factID)
		}
		train, ok := l.trains[fact.TrainID]
		if !ok {
			return railInvariantError("fact %s references unknown train %s", factID, fact.TrainID)
		}
		seenBlocks := make(map[string]struct{}, len(fact.Blocks))
		for _, blockID := range fact.Blocks {
			if blockID == "" {
				return railInvariantError("fact %s contains an empty block", factID)
			}
			if _, duplicate := seenBlocks[blockID]; duplicate {
				return railInvariantError("fact %s repeats block %s", factID, blockID)
			}
			seenBlocks[blockID] = struct{}{}
			if _, ok := l.blocks[blockID]; !ok {
				return railInvariantError("fact %s references unknown block %s", factID, blockID)
			}
		}

		switch fact.Status {
		case railRoutePending:
			pendingTickets++
			if l.tickets[fact.TrainID] != fact {
				return railInvariantError("pending fact %s is not the ticket for train %s", factID, fact.TrainID)
			}
			if train.Route != "" || train.Blocks != 0 {
				return railInvariantError("train %s has a pending ticket and committed route fields", fact.TrainID)
			}
			for _, blockID := range fact.Blocks {
				if containsSortedString(l.occupancy[blockID], fact.TrainID) {
					return railInvariantError("pending fact %s incorrectly occupies %s", factID, blockID)
				}
			}
		case railRouteCommitted:
			committedRoutes++
			if train.Route != fact.ID || train.Blocks != len(fact.Blocks) {
				return railInvariantError("train %s route fields do not match fact %s", fact.TrainID, factID)
			}
			if l.tickets[fact.TrainID] != nil || l.saved[fact.TrainID] != nil {
				return railInvariantError("committed fact %s coexists with another route state", factID)
			}
			for _, blockID := range fact.Blocks {
				if !containsSortedString(l.occupancy[blockID], fact.TrainID) {
					return railInvariantError("committed fact %s missing occupancy for %s", factID, blockID)
				}
			}
		case railRouteSuspended:
			savedRoutes++
			if l.saved[fact.TrainID] != fact {
				return railInvariantError("suspended fact %s is not saved for train %s", factID, fact.TrainID)
			}
			if train.Route != "" || train.Blocks != 0 {
				return railInvariantError("train %s has committed fields while route is suspended", fact.TrainID)
			}
			if l.tickets[fact.TrainID] != nil {
				return railInvariantError("suspended fact %s coexists with a pending ticket", factID)
			}
			for _, blockID := range fact.Blocks {
				if containsSortedString(l.occupancy[blockID], fact.TrainID) {
					return railInvariantError("suspended fact %s still occupies %s", factID, blockID)
				}
			}
		default:
			return railInvariantError("fact %s has unknown status %d", factID, fact.Status)
		}
	}

	if len(l.tickets) != pendingTickets {
		return railInvariantError("ticket map has %d entries but facts report %d pending", len(l.tickets), pendingTickets)
	}
	for trainID, fact := range l.tickets {
		if fact.TrainID != trainID || fact.Status != railRoutePending || l.facts[fact.ID] != fact {
			return railInvariantError("ticket map entry for %s is inconsistent", trainID)
		}
	}
	if len(l.saved) != savedRoutes {
		return railInvariantError("saved map has %d entries but facts report %d suspended", len(l.saved), savedRoutes)
	}
	for trainID, fact := range l.saved {
		if fact.TrainID != trainID || fact.Status != railRouteSuspended || l.facts[fact.ID] != fact {
			return railInvariantError("saved map entry for %s is inconsistent", trainID)
		}
	}
	if l.stats.Routes != committedRoutes {
		return railInvariantError("route counter %d does not match %d committed facts", l.stats.Routes, committedRoutes)
	}

	for trainID, record := range l.trains {
		if record.ID != trainID {
			return railInvariantError("train map key %q does not match record %q", trainID, record.ID)
		}
		stateCount := 0
		if record.Route != "" {
			stateCount++
			fact := l.facts[record.Route]
			if fact == nil || fact.Status != railRouteCommitted || fact.TrainID != trainID {
				return railInvariantError("train %s points at invalid route %q", trainID, record.Route)
			}
		}
		if _, ok := l.tickets[trainID]; ok {
			stateCount++
		}
		if _, ok := l.saved[trainID]; ok {
			stateCount++
		}
		if stateCount > 1 {
			return railInvariantError("train %s has %d simultaneous route states", trainID, stateCount)
		}
	}

	visitedTickets := make(map[string]struct{}, len(l.tickets))
	currentID := l.ticketHead
	previousID := ""
	steps := 0
	tailSeen := ""
	for currentID != "" {
		steps++
		if steps > len(l.tickets)+1 {
			return railInvariantError("ticket queue contains a cycle")
		}
		fact := l.tickets[currentID]
		if fact == nil {
			return railInvariantError("ticket queue references missing ticket %q", currentID)
		}
		if fact.QueuePrev != previousID {
			return railInvariantError("ticket queue previous link broken at %s", currentID)
		}
		if _, visited := visitedTickets[currentID]; visited {
			return railInvariantError("ticket queue repeats %s", currentID)
		}
		visitedTickets[currentID] = struct{}{}
		tailSeen = currentID
		previousID = currentID
		currentID = fact.QueueNext
	}
	if len(visitedTickets) != len(l.tickets) {
		return railInvariantError("ticket queue visits %d tickets but map has %d", len(visitedTickets), len(l.tickets))
	}
	if l.ticketTail != tailSeen {
		return railInvariantError("ticket tail %q does not match traversal tail %q", l.ticketTail, tailSeen)
	}
	if len(l.tickets) == 0 && (l.ticketHead != "" || l.ticketTail != "") {
		return railInvariantError("empty ticket map has nonempty queue endpoints")
	}
	return nil
}
