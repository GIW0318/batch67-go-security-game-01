package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"sync"
)

// errNotImplemented is retained as the marker for any entry point that is
// intentionally unavailable. The warden below implements every entry point.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the workshop subscription warden.
var (
	ErrInvalidConfig        = errors.New("invalid warden config")
	ErrBadSubscription      = errors.New("invalid subscription")
	ErrDependencyCycle      = errors.New("dependency cycle in subscription")
	ErrSubscriptionGone     = errors.New("unknown subscription")
	ErrNotAdmitted          = errors.New("item was not admitted")
	ErrBadChunk             = errors.New("invalid chunk index")
	ErrVerifyFailed         = errors.New("item verification failed")
	ErrNoBatch              = errors.New("no admitted items to switch")
	ErrBatchVerification    = errors.New("batch verification failed")
	ErrSubscriptionCanceled = errors.New("subscription canceled")
	ErrBadSnapshot          = errors.New("malformed warden snapshot")
)

// WorkshopConfig bounds one warden instance.
type WorkshopConfig struct {
	DiskBudget    int64
	MaxBatchItems int
	RetainFrames  int
}

// SubItem is one locked manifest entry. Bytes is the estimated size used for
// admission, Checksum the CRC32 of the concatenated content chunks.
type SubItem struct {
	ItemID   string
	Version  int
	Bytes    int64
	Checksum uint32
	Deps     []string
}

// Subscription is one submitted manifest.
type Subscription struct {
	ID    string
	Items []SubItem
}

// SubResult reports the admitted and deferred items of one batch.
type SubResult struct {
	ID                string
	Generation        int
	Admitted          []string
	Deferred          []string
	AlreadySubscribed bool
}

// CommitResult reports the enabled set after an atomic batch switch.
type CommitResult struct {
	ID         string
	Generation int
	Enabled    []string
	Replaced   []string
}

// CancelResult reports which items were released and which stayed enabled.
type CancelResult struct {
	ID       string
	Released []string
	Retained []string
}

// WorkshopStats reports warden counters.
type WorkshopStats struct {
	Subscriptions int
	Admitted      int
	Deferred      int
	Commits       int
	Rollbacks     int
	Abandoned     int
}

const (
	snapshotMagic   = "gsb-workshop-subscription-warden"
	snapshotVersion = 1
	maxBatchItems   = 64
)

type subPhase int

const (
	phaseSubscribed subPhase = iota
	phaseActive
	phaseCommitted
	phaseRolledBack
	phaseCanceled
	phaseAbandoned
)

type chunkMap map[int][]byte

type subscriptionState struct {
	sub             Subscription
	gen             int
	phase           subPhase
	admitFrame      int
	commitFrame     int
	admitDone       bool
	admitted        []string
	admittedSet     map[string]bool
	deferred        []string
	admittedBytes   int64
	subscribeResult SubResult
	admitResult     SubResult
	chunks          map[string]chunkMap
}

// WorkshopSubscriptionWarden owns the manifests, staging chunks, enabled set
// and disk budget of one workshop client.
type WorkshopSubscriptionWarden struct {
	cfg WorkshopConfig
	mu  sync.Mutex

	seq          int
	subOrder     []string
	subs         map[string]*subscriptionState
	reserved     int64
	enabledOwner string
	enabledOrder []string
	enabledBytes int64
	stats        WorkshopStats
}

// NewWorkshopSubscriptionWarden builds a warden for the given limits.
func NewWorkshopSubscriptionWarden(cfg WorkshopConfig) *WorkshopSubscriptionWarden {
	return &WorkshopSubscriptionWarden{
		cfg:  cfg,
		subs: make(map[string]*subscriptionState),
	}
}

// Config returns the limits the warden was built with.
func (w *WorkshopSubscriptionWarden) Config() WorkshopConfig {
	return w.cfg
}

func validConfig(cfg WorkshopConfig) bool {
	return cfg.DiskBudget > 0 &&
		cfg.MaxBatchItems >= 1 && cfg.MaxBatchItems <= maxBatchItems &&
		cfg.RetainFrames >= 1
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneSubResult(in SubResult) SubResult {
	in.Admitted = cloneStrings(in.Admitted)
	in.Deferred = cloneStrings(in.Deferred)
	return in
}

func addInt64(a, b int64) (int64, bool) {
	if b > 0 && a > math.MaxInt64-b {
		return 0, false
	}
	return a + b, true
}

func indexItems(items []SubItem) map[string]*SubItem {
	idx := make(map[string]*SubItem, len(items))
	for i := range items {
		idx[items[i].ItemID] = &items[i]
	}
	return idx
}

func hasDependencyCycle(items []SubItem, idx map[string]*SubItem) bool {
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := make(map[string]int, len(items))
	var visit func(string) bool
	visit = func(id string) bool {
		color[id] = gray
		for _, dep := range idx[id].Deps {
			switch color[dep] {
			case gray:
				return true
			case white:
				if visit(dep) {
					return true
				}
			}
		}
		color[id] = black
		return false
	}
	for _, item := range items {
		if color[item.ItemID] == white {
			if visit(item.ItemID) {
				return true
			}
		}
	}
	return false
}

func validateSubscription(sub Subscription) error {
	if sub.ID == "" || len(sub.Items) == 0 {
		return ErrBadSubscription
	}
	seen := make(map[string]bool, len(sub.Items))
	for i := range sub.Items {
		item := &sub.Items[i]
		if item.ItemID == "" || seen[item.ItemID] {
			return ErrBadSubscription
		}
		seen[item.ItemID] = true
		if item.Version <= 0 || item.Bytes <= 0 {
			return ErrBadSubscription
		}
	}
	idx := indexItems(sub.Items)
	for _, item := range sub.Items {
		for _, dep := range item.Deps {
			if dep == "" {
				return ErrBadSubscription
			}
			if _, ok := idx[dep]; !ok {
				return ErrBadSubscription
			}
		}
	}
	if hasDependencyCycle(sub.Items, idx) {
		return ErrDependencyCycle
	}
	return nil
}

// closureOrder returns the deterministic root-first dependency closure of
// root: the root id first, then transitive dependencies in listed order via
// depth-first pre-order, each id emitted once.
func closureOrder(idx map[string]*SubItem, root string) []string {
	out := []string{root}
	seen := map[string]bool{root: true}
	var walk func(string)
	walk = func(id string) {
		for _, dep := range idx[id].Deps {
			if seen[dep] {
				continue
			}
			seen[dep] = true
			out = append(out, dep)
			walk(dep)
		}
	}
	walk(root)
	return out
}

func verifyStagedItem(item *SubItem, chunks chunkMap) error {
	if len(chunks) == 0 {
		return ErrVerifyFailed
	}
	maxIndex := -1
	for index := range chunks {
		if index > maxIndex {
			maxIndex = index
		}
	}
	for index := 0; index <= maxIndex; index++ {
		if _, ok := chunks[index]; !ok {
			return ErrVerifyFailed
		}
	}
	checksum := uint32(0)
	for index := 0; index <= maxIndex; index++ {
		checksum = crc32.Update(checksum, crc32.IEEETable, chunks[index])
	}
	if checksum != item.Checksum {
		return ErrVerifyFailed
	}
	return nil
}

func (w *WorkshopSubscriptionWarden) itemOf(st *subscriptionState, itemID string) *SubItem {
	for i := range st.sub.Items {
		if st.sub.Items[i].ItemID == itemID {
			return &st.sub.Items[i]
		}
	}
	return nil
}

func (w *WorkshopSubscriptionWarden) releaseBatchLocked(st *subscriptionState) {
	w.reserved -= st.admittedBytes
	st.phase = phaseRolledBack
	st.chunks = make(map[string]chunkMap)
	st.admitted = nil
	st.admittedSet = make(map[string]bool)
	st.admittedBytes = 0
}

// Subscribe locks one manifest by item id and version. Repeating the same
// subscription returns the first result without reserving budget twice.
func (w *WorkshopSubscriptionWarden) Subscribe(sub Subscription) (SubResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !validConfig(w.cfg) {
		return SubResult{}, ErrInvalidConfig
	}
	if err := validateSubscription(sub); err != nil {
		return SubResult{}, err
	}
	if existing, ok := w.subs[sub.ID]; ok {
		result := cloneSubResult(existing.subscribeResult)
		result.AlreadySubscribed = true
		return result, nil
	}

	w.seq++
	st := &subscriptionState{
		sub:             sub,
		gen:             w.seq,
		phase:           phaseSubscribed,
		admittedSet:     make(map[string]bool),
		chunks:          make(map[string]chunkMap),
		subscribeResult: SubResult{ID: sub.ID, Generation: w.seq},
	}
	w.subs[sub.ID] = st
	w.subOrder = append(w.subOrder, sub.ID)
	w.stats.Subscriptions++

	return cloneSubResult(st.subscribeResult), nil
}

// Admit estimates the dependency closure of every pending item and reserves
// the items that fit the remaining disk budget. The selection is deterministic
// in manifest order: a closure is reserved as one atomic unit when its full
// estimated size and the batch item cap fit; roots that do not fit are
// deferred and later manifest entries are still considered. A repeated Admit
// for the same subscription returns the first selection.
func (w *WorkshopSubscriptionWarden) Admit(id string, frame int) (SubResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !validConfig(w.cfg) {
		return SubResult{}, ErrInvalidConfig
	}
	st, ok := w.subs[id]
	if !ok {
		return SubResult{}, ErrSubscriptionGone
	}
	if st.admitDone {
		return cloneSubResult(st.admitResult), nil
	}

	st.admitDone = true
	st.admitFrame = frame
	st.phase = phaseActive

	idx := indexItems(st.sub.Items)
	remaining := w.cfg.DiskBudget - w.reserved
	admitted := make([]string, 0)
	deferred := make([]string, 0)
	admittedBytes := int64(0)

	for _, root := range st.sub.Items {
		if st.admittedSet[root.ItemID] {
			continue
		}
		closure := closureOrder(idx, root.ItemID)
		fresh := make([]string, 0, len(closure))
		closureBytes := int64(0)
		overflow := false
		for _, itemID := range closure {
			if st.admittedSet[itemID] {
				continue
			}
			fresh = append(fresh, itemID)
			total, ok := addInt64(closureBytes, idx[itemID].Bytes)
			if !ok {
				overflow = true
				break
			}
			closureBytes = total
		}
		if overflow || len(fresh) == 0 {
			if overflow {
				deferred = append(deferred, root.ItemID)
			}
			continue
		}
		if len(admitted)+len(fresh) > w.cfg.MaxBatchItems {
			deferred = append(deferred, root.ItemID)
			continue
		}
		if closureBytes > remaining {
			deferred = append(deferred, root.ItemID)
			continue
		}

		for _, itemID := range fresh {
			st.admittedSet[itemID] = true
			admitted = append(admitted, itemID)
		}
		st.admitted = append(st.admitted, fresh...)
		admittedBytes += closureBytes
		remaining -= closureBytes
		w.reserved += closureBytes
		w.stats.Admitted += len(fresh)
	}

	st.deferred = deferred
	st.admittedBytes = admittedBytes
	st.admitResult = SubResult{
		ID:         id,
		Generation: st.gen,
		Admitted:   cloneStrings(admitted),
		Deferred:   cloneStrings(deferred),
	}
	w.stats.Deferred += len(deferred)

	return cloneSubResult(st.admitResult), nil
}

// StageChunk stores one downloaded chunk of an admitted item. Repeating a
// chunk keeps the first copy.
func (w *WorkshopSubscriptionWarden) StageChunk(id, itemID string, chunk int, data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !validConfig(w.cfg) {
		return ErrInvalidConfig
	}
	st, ok := w.subs[id]
	if !ok {
		return ErrSubscriptionGone
	}
	if st.phase != phaseActive || !st.admittedSet[itemID] {
		return ErrNotAdmitted
	}
	if chunk < 0 {
		return ErrBadChunk
	}
	chunks, ok := st.chunks[itemID]
	if !ok {
		chunks = make(chunkMap)
		st.chunks[itemID] = chunks
	}
	if _, exists := chunks[chunk]; exists {
		return nil
	}
	copied := make([]byte, len(data))
	copy(copied, data)
	chunks[chunk] = copied
	return nil
}

// VerifyItem checks that the staged chunks are contiguous and match the locked
// checksum.
func (w *WorkshopSubscriptionWarden) VerifyItem(id, itemID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !validConfig(w.cfg) {
		return ErrInvalidConfig
	}
	st, ok := w.subs[id]
	if !ok {
		return ErrSubscriptionGone
	}
	if st.phase != phaseActive || !st.admittedSet[itemID] {
		return ErrNotAdmitted
	}
	item := w.itemOf(st, itemID)
	if item == nil {
		return ErrNotAdmitted
	}
	return verifyStagedItem(item, st.chunks[itemID])
}

// Commit switches the whole verified batch into the enabled set atomically, or
// rolls the whole batch back when any item failed.
func (w *WorkshopSubscriptionWarden) Commit(id string, frame int) (CommitResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !validConfig(w.cfg) {
		return CommitResult{}, ErrInvalidConfig
	}
	st, ok := w.subs[id]
	if !ok {
		return CommitResult{}, ErrSubscriptionGone
	}
	if st.phase != phaseActive || len(st.admitted) == 0 {
		return CommitResult{}, ErrNoBatch
	}

	for _, itemID := range st.admitted {
		item := w.itemOf(st, itemID)
		if item == nil {
			w.releaseBatchLocked(st)
			w.stats.Rollbacks++
			return CommitResult{}, ErrBatchVerification
		}
		if err := verifyStagedItem(item, st.chunks[itemID]); err != nil {
			w.releaseBatchLocked(st)
			w.stats.Rollbacks++
			return CommitResult{}, ErrBatchVerification
		}
	}

	replaced := cloneStrings(w.enabledOrder)
	if w.enabledBytes > 0 {
		w.reserved -= w.enabledBytes
	}
	enabled := cloneStrings(st.admitted)
	w.enabledOwner = id
	w.enabledOrder = enabled
	w.enabledBytes = st.admittedBytes

	st.phase = phaseCommitted
	st.commitFrame = frame
	st.chunks = make(map[string]chunkMap)
	w.stats.Commits++

	return CommitResult{
		ID:         id,
		Generation: st.gen,
		Enabled:    enabled,
		Replaced:   replaced,
	}, nil
}

// Cancel releases the unenabled items of a subscription and keeps the enabled
// ones in place.
func (w *WorkshopSubscriptionWarden) Cancel(id string) (CancelResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !validConfig(w.cfg) {
		return CancelResult{}, ErrInvalidConfig
	}
	st, ok := w.subs[id]
	if !ok {
		return CancelResult{}, ErrSubscriptionGone
	}

	result := CancelResult{ID: id}
	if st.phase == phaseActive {
		result.Released = cloneStrings(st.admitted)
		w.reserved -= st.admittedBytes
		st.phase = phaseCanceled
		st.chunks = make(map[string]chunkMap)
		st.admitted = nil
		st.admittedSet = make(map[string]bool)
		st.admittedBytes = 0
		return result, nil
	}

	if w.enabledOwner == id {
		result.Retained = cloneStrings(w.enabledOrder)
	}
	return result, nil
}

// Enabled returns the currently enabled item ids.
func (w *WorkshopSubscriptionWarden) Enabled() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return cloneStrings(w.enabledOrder)
}

// Staged returns the admitted but not yet enabled item ids of a subscription.
func (w *WorkshopSubscriptionWarden) Staged(id string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	st, ok := w.subs[id]
	if !ok || st.phase != phaseActive {
		return nil
	}
	return cloneStrings(st.admitted)
}

// BudgetLeft returns how many disk bytes remain unreserved.
func (w *WorkshopSubscriptionWarden) BudgetLeft() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg.DiskBudget - w.reserved
}

// Tick abandons staged batches that stayed past the retention frames and
// returns their subscription ids.
func (w *WorkshopSubscriptionWarden) Tick(frame int) ([]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !validConfig(w.cfg) {
		return nil, ErrInvalidConfig
	}
	abandoned := make([]string, 0)
	for _, id := range w.subOrder {
		st := w.subs[id]
		if st.phase != phaseActive {
			continue
		}
		age := int64(frame) - int64(st.admitFrame)
		if age > int64(w.cfg.RetainFrames) {
			w.reserved -= st.admittedBytes
			st.phase = phaseAbandoned
			st.chunks = make(map[string]chunkMap)
			st.admitted = nil
			st.admittedSet = make(map[string]bool)
			st.admittedBytes = 0
			w.stats.Abandoned++
			abandoned = append(abandoned, id)
		}
	}
	return abandoned, nil
}

// Stats returns subscription, admission, commit and rollback counters.
func (w *WorkshopSubscriptionWarden) Stats() WorkshopStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stats
}

type snapshotData struct {
	Magic        string         `json:"magic"`
	Version      int            `json:"version"`
	Config       WorkshopConfig `json:"config"`
	Seq          int            `json:"seq"`
	Reserved     int64          `json:"reserved"`
	EnabledOwner string         `json:"enabled_owner"`
	EnabledOrder []string       `json:"enabled_order"`
	EnabledBytes int64          `json:"enabled_bytes"`
	Stats        WorkshopStats  `json:"stats"`
	SubOrder     []string       `json:"sub_order"`
	Subs         []snapshotSub  `json:"subs"`
}

type snapshotSub struct {
	ID              string                    `json:"id"`
	Generation      int                       `json:"generation"`
	Items           []SubItem                 `json:"items"`
	Phase           int                       `json:"phase"`
	AdmitFrame      int                       `json:"admit_frame"`
	CommitFrame     int                       `json:"commit_frame"`
	AdmitDone       bool                      `json:"admit_done"`
	Admitted        []string                  `json:"admitted"`
	Deferred        []string                  `json:"deferred"`
	AdmittedBytes   int64                     `json:"admitted_bytes"`
	SubscribeResult SubResult                 `json:"subscribe_result"`
	AdmitResult     SubResult                 `json:"admit_result"`
	Chunks          map[string]map[int][]byte `json:"chunks,omitempty"`
}

// Snapshot exports the generation, manifests, staged chunks, enabled set and
// budget reservations.
func (w *WorkshopSubscriptionWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	snap := snapshotData{
		Magic:        snapshotMagic,
		Version:      snapshotVersion,
		Config:       w.cfg,
		Seq:          w.seq,
		Reserved:     w.reserved,
		EnabledOwner: w.enabledOwner,
		EnabledOrder: cloneStrings(w.enabledOrder),
		EnabledBytes: w.enabledBytes,
		Stats:        w.stats,
		SubOrder:     cloneStrings(w.subOrder),
		Subs:         make([]snapshotSub, 0, len(w.subOrder)),
	}

	for _, id := range w.subOrder {
		st := w.subs[id]
		ss := snapshotSub{
			ID:              st.sub.ID,
			Generation:      st.gen,
			Items:           append([]SubItem(nil), st.sub.Items...),
			Phase:           int(st.phase),
			AdmitFrame:      st.admitFrame,
			CommitFrame:     st.commitFrame,
			AdmitDone:       st.admitDone,
			Admitted:        cloneStrings(st.admitted),
			Deferred:        cloneStrings(st.deferred),
			AdmittedBytes:   st.admittedBytes,
			SubscribeResult: cloneSubResult(st.subscribeResult),
			AdmitResult:     cloneSubResult(st.admitResult),
			Chunks:          make(map[string]map[int][]byte, len(st.chunks)),
		}
		for itemID, chunks := range st.chunks {
			encoded := make(map[int][]byte, len(chunks))
			for index, data := range chunks {
				encoded[index] = append([]byte(nil), data...)
			}
			ss.Chunks[itemID] = encoded
		}
		snap.Subs = append(snap.Subs, ss)
	}

	data, err := json.Marshal(snap)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore replaces the whole warden state from a snapshot. A malformed or
// inconsistent snapshot leaves the current state untouched.
func (w *WorkshopSubscriptionWarden) Restore(data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	var snap snapshotData
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Magic != snapshotMagic || snap.Version != snapshotVersion || !validConfig(snap.Config) {
		return ErrBadSnapshot
	}

	newSubs := make(map[string]*subscriptionState, len(snap.Subs))
	newOrder := make([]string, 0, len(snap.Subs))
	activeBytes := int64(0)

	for _, ss := range snap.Subs {
		if ss.ID == "" || len(ss.Items) == 0 {
			return ErrBadSnapshot
		}
		idx := indexItems(ss.Items)
		if len(idx) != len(ss.Items) {
			return ErrBadSnapshot
		}
		for _, item := range ss.Items {
			if item.ItemID == "" || item.Version <= 0 || item.Bytes <= 0 {
				return ErrBadSnapshot
			}
		}
		for _, item := range ss.Items {
			for _, dep := range item.Deps {
				if dep == "" {
					return ErrBadSnapshot
				}
				if _, ok := idx[dep]; !ok {
					return ErrBadSnapshot
				}
			}
		}
		phase := subPhase(ss.Phase)
		if phase < phaseSubscribed || phase > phaseAbandoned {
			return ErrBadSnapshot
		}
		if _, duplicated := newSubs[ss.ID]; duplicated {
			return ErrBadSnapshot
		}

		st := &subscriptionState{
			sub:             Subscription{ID: ss.ID, Items: append([]SubItem(nil), ss.Items...)},
			gen:             ss.Generation,
			phase:           phase,
			admitFrame:      ss.AdmitFrame,
			commitFrame:     ss.CommitFrame,
			admitDone:       ss.AdmitDone,
			admitted:        cloneStrings(ss.Admitted),
			admittedSet:     make(map[string]bool, len(ss.Admitted)),
			deferred:        cloneStrings(ss.Deferred),
			admittedBytes:   ss.AdmittedBytes,
			subscribeResult: cloneSubResult(ss.SubscribeResult),
			admitResult:     cloneSubResult(ss.AdmitResult),
			chunks:          make(map[string]chunkMap),
		}
		var admittedSum int64
		for _, itemID := range st.admitted {
			item, ok := idx[itemID]
			if !ok {
				return ErrBadSnapshot
			}
			st.admittedSet[itemID] = true
			admittedSum += item.Bytes
		}
		if admittedSum != st.admittedBytes {
			return ErrBadSnapshot
		}
		if phase == phaseActive {
			activeBytes += st.admittedBytes
		}
		for itemID, chunks := range ss.Chunks {
			if _, ok := idx[itemID]; !ok {
				return ErrBadSnapshot
			}
			restored := make(chunkMap, len(chunks))
			for index, payload := range chunks {
				if index < 0 {
					return ErrBadSnapshot
				}
				restored[index] = append([]byte(nil), payload...)
			}
			st.chunks[itemID] = restored
		}

		newSubs[ss.ID] = st
		newOrder = append(newOrder, ss.ID)
	}

	if snap.EnabledOwner != "" {
		owner, ok := newSubs[snap.EnabledOwner]
		if !ok {
			return ErrBadSnapshot
		}
		var enabledSum int64
		for _, itemID := range snap.EnabledOrder {
			item := w.itemOf(owner, itemID)
			if item == nil {
				return ErrBadSnapshot
			}
			enabledSum += item.Bytes
		}
		if enabledSum != snap.EnabledBytes {
			return ErrBadSnapshot
		}
	} else if len(snap.EnabledOrder) != 0 || snap.EnabledBytes != 0 {
		return ErrBadSnapshot
	}

	if activeBytes+snap.EnabledBytes != snap.Reserved {
		return ErrBadSnapshot
	}

	w.subs = newSubs
	w.subOrder = newOrder
	w.seq = snap.Seq
	w.reserved = snap.Reserved
	w.enabledOwner = snap.EnabledOwner
	w.enabledOrder = cloneStrings(snap.EnabledOrder)
	w.enabledBytes = snap.EnabledBytes
	w.stats = snap.Stats
	return nil
}
