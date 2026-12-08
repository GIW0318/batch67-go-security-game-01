package main

import (
	"errors"
	"hash/crc32"
	"sync"

	impl "gsb/batch67-go-game-other-03"
)

// naiveBuggyWarden is a deliberately defective reference that reproduces the
// four field symptoms described in the task brief:
//   - admission iterates maps (random order) and evicts already-admitted
//     items when the budget is tight;
//   - closure size is estimated from the root item only (budget overrun);
//   - Commit enables the verified subset even when another item fails
//     (partial switch, no rollback);
//   - Cancel releases enabled content together with staged content;
//   - Tick never abandons stale batches (staging leak).
//
// It exists only to prove the acceptance harness discriminates the defects;
// production code is impl.WorkshopSubscriptionWarden.
type naiveBuggyWarden struct {
	mu  sync.Mutex
	cfg impl.WorkshopConfig

	reserved   int64
	enabled    []string
	enabledSet map[string]bool
	subs       map[string]*naiveSub
	subOrder   []string

	evictions int
	commits   int
	rollbacks int
	abandoned int
}

type naiveSub struct {
	id            string
	items         map[string]impl.SubItem
	admitted      map[string]bool
	admittedBytes int64
	chunks        map[string]map[int][]byte
}

func newNaiveBuggyWarden(cfg impl.WorkshopConfig) *naiveBuggyWarden {
	return &naiveBuggyWarden{
		cfg:        cfg,
		enabledSet: map[string]bool{},
		subs:       map[string]*naiveSub{},
	}
}

func (n *naiveBuggyWarden) Evictions() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.evictions
}

func (n *naiveBuggyWarden) Subscribe(sub impl.Subscription) (impl.SubResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if sub.ID == "" || len(sub.Items) == 0 {
		return impl.SubResult{}, impl.ErrBadSubscription
	}
	if existing, ok := n.subs[sub.ID]; ok {
		_ = existing
		return impl.SubResult{ID: sub.ID, Generation: 1, AlreadySubscribed: true}, nil
	}
	s := &naiveSub{
		id:       sub.ID,
		items:    map[string]impl.SubItem{},
		admitted: map[string]bool{},
		chunks:   map[string]map[int][]byte{},
	}
	for _, item := range sub.Items {
		s.items[item.ItemID] = item
	}
	n.subs[sub.ID] = s
	n.subOrder = append(n.subOrder, sub.ID)
	return impl.SubResult{ID: sub.ID, Generation: 1}, nil
}

func (n *naiveBuggyWarden) Admit(id string, _ int) (impl.SubResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	s, ok := n.subs[id]
	if !ok {
		return impl.SubResult{}, impl.ErrSubscriptionGone
	}
	admitted := make([]string, 0)
	// BUG: range over a map => randomized admission/enable order.
	for itemID, item := range s.items {
		cost := item.Bytes // BUG: dependency closure is ignored entirely.
		if n.reserved+cost > n.cfg.DiskBudget {
			n.evictOneLocked() // BUG: squeeze out an already-admitted entry.
		}
		if n.reserved+cost > n.cfg.DiskBudget {
			continue
		}
		s.admitted[itemID] = true
		s.admittedBytes += cost
		n.reserved += cost
		admitted = append(admitted, itemID)
	}
	return impl.SubResult{ID: id, Generation: 1, Admitted: admitted}, nil
}

func (n *naiveBuggyWarden) evictOneLocked() {
	for _, sid := range n.subOrder {
		s := n.subs[sid]
		for itemID, _ := range s.admitted { // random victim
			item := s.items[itemID]
			delete(s.admitted, itemID)
			s.admittedBytes -= item.Bytes
			n.reserved -= item.Bytes
			n.evictions++
			return
		}
	}
}

func (n *naiveBuggyWarden) StageChunk(id, itemID string, chunk int, data []byte) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	s, ok := n.subs[id]
	if !ok {
		return impl.ErrSubscriptionGone
	}
	if !s.admitted[itemID] {
		return impl.ErrNotAdmitted
	}
	if chunk < 0 {
		return impl.ErrBadChunk
	}
	cm, ok := s.chunks[itemID]
	if !ok {
		cm = map[int][]byte{}
		s.chunks[itemID] = cm
	}
	if _, exists := cm[chunk]; exists {
		return nil
	}
	cp := append([]byte(nil), data...)
	cm[chunk] = cp
	return nil
}

func naiveVerify(item impl.SubItem, cm map[int][]byte) error {
	if len(cm) == 0 {
		return impl.ErrVerifyFailed
	}
	maxIndex := -1
	for index := range cm {
		if index > maxIndex {
			maxIndex = index
		}
	}
	for index := 0; index <= maxIndex; index++ {
		if _, ok := cm[index]; !ok {
			return impl.ErrVerifyFailed
		}
	}
	h := crc32.NewIEEE()
	for index := 0; index <= maxIndex; index++ {
		_, _ = h.Write(cm[index])
	}
	if h.Sum32() != item.Checksum {
		return impl.ErrVerifyFailed
	}
	return nil
}

func (n *naiveBuggyWarden) VerifyItem(id, itemID string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	s, ok := n.subs[id]
	if !ok {
		return impl.ErrSubscriptionGone
	}
	if !s.admitted[itemID] {
		return impl.ErrNotAdmitted
	}
	return naiveVerify(s.items[itemID], s.chunks[itemID])
}

func (n *naiveBuggyWarden) Commit(id string, _ int) (impl.CommitResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	s, ok := n.subs[id]
	if !ok {
		return impl.CommitResult{}, impl.ErrSubscriptionGone
	}
	if len(s.admitted) == 0 {
		return impl.CommitResult{}, impl.ErrNoBatch
	}
	enabled := make([]string, 0)
	// BUG: verify each item independently and keep the good subset; a failure
	// neither aborts the switch nor rolls the batch back.
	for itemID := range s.admitted {
		item := s.items[itemID]
		if err := naiveVerify(item, s.chunks[itemID]); err != nil {
			n.rollbacks++
			continue
		}
		enabled = append(enabled, itemID)
		n.enabledSet[itemID] = true
	}
	n.enabled = enabled
	n.commits++
	return impl.CommitResult{ID: id, Generation: 1, Enabled: enabled}, nil
}

func (n *naiveBuggyWarden) Cancel(id string) (impl.CancelResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	s, ok := n.subs[id]
	if !ok {
		return impl.CancelResult{}, impl.ErrSubscriptionGone
	}
	released := make([]string, 0)
	for itemID, item := range s.items {
		if s.admitted[itemID] {
			released = append(released, itemID)
			delete(s.admitted, itemID)
			s.admittedBytes -= item.Bytes
			n.reserved -= item.Bytes
		}
		// BUG: enabled content of this subscription is released too.
		if n.enabledSet[itemID] {
			delete(n.enabledSet, itemID)
			for i, eid := range n.enabled {
				if eid == itemID {
					n.enabled = append(n.enabled[:i], n.enabled[i+1:]...)
					break
				}
			}
		}
	}
	return impl.CancelResult{ID: id, Released: released}, nil
}

func (n *naiveBuggyWarden) Enabled() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.enabled...)
}

func (n *naiveBuggyWarden) Staged(id string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	s, ok := n.subs[id]
	if !ok {
		return nil
	}
	out := make([]string, 0, len(s.admitted))
	for itemID := range s.admitted {
		out = append(out, itemID)
	}
	return out
}

func (n *naiveBuggyWarden) BudgetLeft() int64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.cfg.DiskBudget - n.reserved
}

func (n *naiveBuggyWarden) Tick(_ int) ([]string, error) {
	// BUG: retention is never enforced; stale staging stays on disk forever.
	return nil, nil
}

func (n *naiveBuggyWarden) Stats() impl.WorkshopStats {
	n.mu.Lock()
	defer n.mu.Unlock()
	return impl.WorkshopStats{
		Subscriptions: len(n.subs),
		Commits:       n.commits,
		Rollbacks:     n.rollbacks,
		Abandoned:     n.abandoned,
	}
}

func (n *naiveBuggyWarden) Snapshot() ([]byte, error) {
	return nil, errors.New("naive warden does not support snapshots")
}

func (n *naiveBuggyWarden) Restore([]byte) error {
	return errors.New("naive warden does not support snapshots")
}
