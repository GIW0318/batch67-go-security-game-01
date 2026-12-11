package task

import (
	"container/heap"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"sync"
)

// Errors reported by the playbook runner.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrRevisionOrder    = errors.New("playbook revision must move forward")
	ErrRevisionStale    = errors.New("playbook revision is not current")
	ErrStepUnknown      = errors.New("playbook step is not defined")
	ErrStepLimit        = errors.New("playbook step capacity reached")
	ErrStepOrder        = errors.New("step is not the next one to complete")
	ErrIncidentExists   = errors.New("incident already exists")
	ErrIncidentMissing  = errors.New("incident not found")
	ErrIncidentState    = errors.New("incident is not in a usable state")
	ErrRunLimit         = errors.New("incident capacity reached")
	ErrCheckpointExists = errors.New("checkpoint already exists")
	ErrTicketMissing    = errors.New("step ticket not found")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Incident states kept by the runner.
const (
	IncidentOpen    = "open"
	IncidentSettled = "settled"
)

// PlaybookConfig bounds one runner. MaxSteps is how many steps one playbook
// revision may hold, RevisionWindow how many checkpoint entries one incident
// keeps visible, RunCap how many incidents may stay open and ConsolidateBudget
// how many checkpoints one consolidation pass may inspect.
type PlaybookConfig struct {
	MaxSteps          int
	RevisionWindow    int
	RunCap            int
	ConsolidateBudget int
}

// Step is one step of the current playbook revision.
type Step struct {
	StepID string
	Order  int
}

// Incident is one running response case.
type Incident struct {
	IncidentID       string
	PlaybookRevision uint64
	State            string
	Completed        int
	Revision         uint64
}

// Checkpoint is one accepted step completion.
type Checkpoint struct {
	IncidentID       string
	StepID           string
	Order            int
	PlaybookRevision uint64
	Revision         uint64
}

// StepTicket is a staged step completion.
type StepTicket struct {
	TicketID         string
	IncidentID       string
	StepID           string
	Order            int
	PlaybookRevision uint64
}

// PublishReport is the outcome of one playbook revision publication.
type PublishReport struct {
	Revision   uint64
	Added      int
	Removed    int
	Kept       int
	Purged     int
	Generation uint64
}

// ConsolidateReport is the outcome of one bounded checkpoint consolidation.
type ConsolidateReport struct {
	Examined   int
	Dropped    int
	Kept       int
	BudgetLeft int
	Generation uint64
}

// PlaybookAudit is a consistency read of the runner.
type PlaybookAudit struct {
	Incidents   int
	Open        int
	Settled     int
	Steps       int
	Checkpoints int
	Markers     int
	Orphaned    int
	Revision    uint64
	Generation  uint64
}

// PlaybookStats counts the activity of one runner.
type PlaybookStats struct {
	Incidents      int
	Open           int
	Settled        int
	Steps          int
	Checkpoints    int
	Completions    int64
	Publications   int64
	Consolidations int64
	Rejected       int64
	Generation     uint64
}

// incidentEntry is one incident plus the order it was started in.
type incidentEntry struct {
	incident Incident
	seq      uint64
	// nextOrder is the first current-playbook order without a marker. It stays
	// stable across revisions that remove or reorder already completed steps.
	nextOrder int
}

// checkpointRef is an entry in the global oldest-first consolidation queue.
// Checkpoint.Revision is a global incident clock, so it also orders checkpoint
// creation across incidents.
type checkpointRef struct {
	incidentID string
	stepID     string
	revision   uint64
}

type checkpointHeap []checkpointRef

func (h checkpointHeap) Len() int { return len(h) }
func (h checkpointHeap) Less(i, j int) bool {
	if h[i].revision != h[j].revision {
		return h[i].revision < h[j].revision
	}
	if h[i].incidentID != h[j].incidentID {
		return h[i].incidentID < h[j].incidentID
	}
	return h[i].stepID < h[j].stepID
}
func (h checkpointHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *checkpointHeap) Push(value any) {
	*h = append(*h, value.(checkpointRef))
}
func (h *checkpointHeap) Pop() any {
	old := *h
	last := len(old) - 1
	value := old[last]
	old[last] = checkpointRef{}
	*h = old[:last]
	return value
}

// PlaybookRun arbitrates playbook revisions, per-incident step completion, the
// hidden completion set and the checkpoint history bound.
type PlaybookRun struct {
	cfg PlaybookConfig

	mu          sync.Mutex
	generation  uint64
	clock       uint64
	sequence    uint64
	ticketSeq   uint64
	revision    uint64
	steps       []Step
	stepIndex   map[string]Step
	incidents   map[string]*incidentEntry
	completed   map[string]map[string]struct{}
	checkpoints map[string][]Checkpoint
	// checkpointHead is the first visible checkpoint in each creation-ordered
	// slice. Dropped entries are advanced rather than copied out.
	checkpointHead  map[string]int
	checkpointDirty map[string]bool
	checkpointView  map[string][]Checkpoint
	checkpointCount int
	pending         checkpointHeap
	scanPos         map[string]int
	scanQueued      map[string]bool
	byRevision      map[uint64]map[string]struct{}
	tickets         map[string]StepTicket
	stats           PlaybookStats
}

// NewPlaybookRun builds an empty runner at generation 1 and playbook revision
// 0.
func NewPlaybookRun(cfg PlaybookConfig) *PlaybookRun {
	return &PlaybookRun{
		cfg:             cfg,
		generation:      1,
		stepIndex:       make(map[string]Step),
		incidents:       make(map[string]*incidentEntry),
		completed:       make(map[string]map[string]struct{}),
		checkpoints:     make(map[string][]Checkpoint),
		checkpointHead:  make(map[string]int),
		checkpointDirty: make(map[string]bool),
		checkpointView:  make(map[string][]Checkpoint),
		scanPos:         make(map[string]int),
		scanQueued:      make(map[string]bool),
		byRevision:      make(map[uint64]map[string]struct{}),
		tickets:         make(map[string]StepTicket),
		stats:           PlaybookStats{Generation: 1},
	}
}

func (r *PlaybookRun) reject(err error) error {
	r.stats.Rejected++
	return err
}

func (r *PlaybookRun) refreshStatsLocked() {
	r.stats.Incidents = len(r.incidents)
	r.stats.Open = 0
	r.stats.Settled = 0
	for _, entry := range r.incidents {
		if entry.incident.State == IncidentSettled {
			r.stats.Settled++
		} else {
			r.stats.Open++
		}
	}
	r.stats.Steps = len(r.steps)
	r.stats.Checkpoints = r.checkpointCount
	r.stats.Generation = r.generation
}

// Config returns the bounds the runner was built with.
func (r *PlaybookRun) Config() PlaybookConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

// Generation reports the current runner generation.
func (r *PlaybookRun) Generation() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.generation
}

// Revision reports the current playbook revision.
func (r *PlaybookRun) Revision() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.revision
}

// Stats returns the counters of the runner.
func (r *PlaybookRun) Stats() PlaybookStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	stats := r.stats
	stats.Generation = r.generation
	return stats
}

// IncidentCount reports how many incidents the runner holds.
func (r *PlaybookRun) IncidentCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.incidents)
}

// StepCount reports how many steps the current playbook revision holds.
func (r *PlaybookRun) StepCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.steps)
}

// TicketCount reports how many step tickets are staged.
func (r *PlaybookRun) TicketCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tickets)
}

// CheckpointCount reports how many checkpoint entries are visible.
func (r *PlaybookRun) CheckpointCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.checkpointCount
}

// ResidentBytes reports the resident size of the runner.
func (r *PlaybookRun) ResidentBytes() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	// Keep the estimate close to the owned payload rather than the Go runtime
	// arena. Map buckets and headers are folded in with a small allowance.
	bytes := 4096
	bytes += cap(r.steps) * 40
	for _, step := range r.steps {
		bytes += len(step.StepID) + 32
	}
	for id, entry := range r.incidents {
		bytes += 56 + len(id) + 96 + len(entry.incident.State)
	}
	bytes += len(r.stepIndex) * 112
	for id, markers := range r.completed {
		bytes += 96 + len(id)
		for stepID := range markers {
			bytes += 56 + len(stepID)
		}
	}
	for id, history := range r.checkpoints {
		bytes += 96 + len(id) + cap(history)*56
	}
	for id, view := range r.checkpointView {
		bytes += 64 + len(id) + cap(view)*56
	}
	bytes += cap(r.pending) * 40
	bytes += (len(r.scanPos) + len(r.scanQueued)) * 32
	for id, ticket := range r.tickets {
		bytes += 80 + len(id) + len(ticket.IncidentID) + len(ticket.StepID)
	}
	for revision, ids := range r.byRevision {
		_ = revision
		bytes += 80 + len(ids)*24
		for id := range ids {
			bytes += len(id)
		}
	}
	// Account for allocation headers, map load factor and temporary growth.
	return bytes + bytes/5 + 1024
}

// Steps reports the steps of the current playbook revision in ascending order.
func (r *PlaybookRun) Steps() []Step {
	r.mu.Lock()
	defer r.mu.Unlock()
	steps := make([]Step, len(r.steps))
	copy(steps, r.steps)
	return steps
}

// Incident reports one incident by identifier.
func (r *PlaybookRun) Incident(incidentID string) (Incident, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.incidents[incidentID]
	if !ok {
		return Incident{}, false
	}
	return entry.incident, true
}

// Incidents reports every incident in ascending identifier order.
func (r *PlaybookRun) Incidents() []Incident {
	r.mu.Lock()
	defer r.mu.Unlock()
	incidents := make([]Incident, 0, len(r.incidents))
	for _, entry := range r.incidents {
		incidents = append(incidents, entry.incident)
	}
	sort.Slice(incidents, func(i, j int) bool {
		return incidents[i].IncidentID < incidents[j].IncidentID
	})
	return incidents
}

// CompletedSteps reports, in playbook order, every step one incident has
// completed. Completion markers survive consolidation even when the visible
// checkpoint history no longer shows them.
func (r *PlaybookRun) CompletedSteps(incidentID string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	markers, ok := r.completed[incidentID]
	if !ok {
		return nil
	}
	completed := make([]string, 0, len(markers))
	for _, step := range r.steps {
		if _, ok := markers[step.StepID]; ok {
			completed = append(completed, step.StepID)
		}
	}
	return completed
}

func (r *PlaybookRun) visibleCheckpointsLocked(incidentID string) []Checkpoint {
	history := r.checkpoints[incidentID]
	head := r.checkpointHead[incidentID]
	if head >= len(history) {
		return nil
	}
	return history[head:]
}

// Checkpoints reports the retained checkpoint history of one incident in
// ascending order.
func (r *PlaybookRun) Checkpoints(incidentID string) []Checkpoint {
	r.mu.Lock()
	defer r.mu.Unlock()
	visible := r.visibleCheckpointsLocked(incidentID)
	if len(visible) == 0 {
		return nil
	}
	if !r.checkpointDirty[incidentID] {
		// A full slice expression clamps capacity, so appending to the result
		// cannot write into the runner's retained history.
		return visible[0:len(visible):len(visible)]
	}
	if cached, ok := r.checkpointView[incidentID]; ok {
		return cached
	}
	checkpoints := make([]Checkpoint, len(visible))
	copy(checkpoints, visible)
	sort.SliceStable(checkpoints, func(i, j int) bool {
		return checkpoints[i].Order < checkpoints[j].Order
	})
	r.checkpointView[incidentID] = checkpoints
	return checkpoints
}

// LatestCheckpoint reports the most recent retained checkpoint of one incident.
func (r *PlaybookRun) LatestCheckpoint(incidentID string) (Checkpoint, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	visible := r.visibleCheckpointsLocked(incidentID)
	if len(visible) == 0 {
		return Checkpoint{}, false
	}
	if !r.checkpointDirty[incidentID] {
		return visible[len(visible)-1], true
	}
	latest := visible[0]
	for _, checkpoint := range visible[1:] {
		if checkpoint.Order > latest.Order {
			latest = checkpoint
		}
	}
	return latest, true
}

// IncidentsByRevision reports, in ascending incident order, every incident
// started against one playbook revision.
func (r *PlaybookRun) IncidentsByRevision(revision uint64) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	set := r.byRevision[revision]
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Start opens one incident against the current playbook revision. The incident
// identifier must not be empty, the revision must equal the current playbook
// revision, the identifier must not already exist and the open incident count
// must stay below RunCap. Starting advances the incident clock.
func (r *PlaybookRun) Start(incidentID string, revision uint64) (Incident, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if incidentID == "" {
		return Incident{}, r.reject(ErrInvalidArgument)
	}
	if revision != r.revision {
		return Incident{}, r.reject(ErrRevisionStale)
	}
	if _, exists := r.incidents[incidentID]; exists {
		return Incident{}, r.reject(ErrIncidentExists)
	}
	if r.stats.Open >= r.cfg.RunCap {
		return Incident{}, r.reject(ErrRunLimit)
	}

	r.clock++
	r.sequence++
	incident := Incident{
		IncidentID:       incidentID,
		PlaybookRevision: revision,
		State:            IncidentOpen,
		Completed:        0,
		Revision:         r.clock,
	}
	nextOrder := 0
	if len(r.steps) > 0 {
		nextOrder = 1
	}
	r.incidents[incidentID] = &incidentEntry{incident: incident, seq: r.sequence, nextOrder: nextOrder}
	r.completed[incidentID] = make(map[string]struct{})
	if r.byRevision[revision] == nil {
		r.byRevision[revision] = make(map[string]struct{})
	}
	r.byRevision[revision][incidentID] = struct{}{}
	r.stats.Incidents = len(r.incidents)
	r.stats.Open++
	return incident, nil
}

func (r *PlaybookRun) validateStepLocked(incidentID, stepID string) (*incidentEntry, Step, error) {
	if incidentID == "" || stepID == "" {
		return nil, Step{}, ErrInvalidArgument
	}
	entry, ok := r.incidents[incidentID]
	if !ok {
		return nil, Step{}, ErrIncidentMissing
	}
	step, ok := r.stepIndex[stepID]
	if !ok {
		return nil, Step{}, ErrStepUnknown
	}
	if entry.incident.State != IncidentOpen {
		return nil, Step{}, ErrIncidentState
	}
	if _, exists := r.completed[incidentID][stepID]; exists {
		return nil, Step{}, ErrCheckpointExists
	}
	if step.Order != entry.nextOrder {
		return nil, Step{}, ErrStepOrder
	}
	return entry, step, nil
}

func nextIncompleteOrder(markers map[string]struct{}, start int, steps []Step) int {
	if start < 1 {
		start = 1
	}
	for order := start; order <= len(steps); order++ {
		step := steps[order-1]
		if _, ok := markers[step.StepID]; !ok {
			return order
		}
	}
	return 0
}

func (r *PlaybookRun) recordCompletionLocked(incidentID string, step Step) Checkpoint {
	r.clock++
	checkpoint := Checkpoint{
		IncidentID:       incidentID,
		StepID:           step.StepID,
		Order:            step.Order,
		PlaybookRevision: r.revision,
		Revision:         r.clock,
	}
	entry := r.incidents[incidentID]
	entry.incident.Completed++
	entry.incident.Revision = r.clock
	r.completed[incidentID][step.StepID] = struct{}{}
	visible := r.visibleCheckpointsLocked(incidentID)
	if len(visible) > 0 && step.Order <= visible[len(visible)-1].Order {
		r.checkpointDirty[incidentID] = true
	}
	if len(visible)+1 > r.cfg.RevisionWindow {
		r.scanPos[incidentID] = r.checkpointHead[incidentID]
	}
	r.checkpoints[incidentID] = append(r.checkpoints[incidentID], checkpoint)
	delete(r.checkpointView, incidentID)
	r.checkpointCount++
	if !r.scanQueued[incidentID] {
		scan := r.scanPos[incidentID]
		if head := r.checkpointHead[incidentID]; scan < head {
			scan = head
			r.scanPos[incidentID] = scan
		}
		history := r.checkpoints[incidentID]
		if scan < len(history) {
			heap.Push(&r.pending, checkpointRef{
				incidentID: incidentID,
				stepID:     history[scan].StepID,
				revision:   history[scan].Revision,
			})
			r.scanQueued[incidentID] = true
		}
	}
	entry.nextOrder = nextIncompleteOrder(r.completed[incidentID], step.Order+1, r.steps)
	if entry.nextOrder == 0 {
		entry.incident.State = IncidentSettled
		r.stats.Open--
		r.stats.Settled++
	} else if entry.incident.State != IncidentOpen {
		entry.incident.State = IncidentOpen
		r.stats.Open++
		r.stats.Settled--
	}
	r.stats.Completions++
	r.stats.Checkpoints = r.checkpointCount
	return checkpoint
}

// Complete records one step completion for one incident. The incident and the
// step must exist, the incident must be open, the step must not be completed
// yet and the step must be the next one in playbook order. An accepted
// completion advances the incident clock and settles the incident once every
// step is done.
func (r *PlaybookRun) Complete(incidentID, stepID string) (Checkpoint, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, step, err := r.validateStepLocked(incidentID, stepID)
	if err != nil {
		return Checkpoint{}, r.reject(err)
	}
	return r.recordCompletionLocked(incidentID, step), nil
}

// BeginStep stages one step completion and records the order and playbook
// revision the caller observed. The same validity checks as Complete apply;
// nothing is written until the ticket is committed.
func (r *PlaybookRun) BeginStep(incidentID, stepID string) (StepTicket, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, step, err := r.validateStepLocked(incidentID, stepID)
	if err != nil {
		return StepTicket{}, r.reject(err)
	}
	r.ticketSeq++
	ticket := StepTicket{
		TicketID:         "ticket-" + strconv.FormatUint(r.ticketSeq, 10),
		IncidentID:       incidentID,
		StepID:           stepID,
		Order:            step.Order,
		PlaybookRevision: r.revision,
	}
	r.tickets[ticket.TicketID] = ticket
	return ticket, nil
}

// CommitStep records the step completion of one staged ticket. The ticket must
// still name the next open step of the current playbook revision; otherwise the
// ticket fails without writing a checkpoint.
func (r *PlaybookRun) CommitStep(ticketID string) (Checkpoint, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ticket, ok := r.tickets[ticketID]
	if !ok {
		return Checkpoint{}, r.reject(ErrTicketMissing)
	}
	entry, ok := r.incidents[ticket.IncidentID]
	if !ok {
		return Checkpoint{}, r.reject(ErrIncidentMissing)
	}
	step, ok := r.stepIndex[ticket.StepID]
	if !ok {
		return Checkpoint{}, r.reject(ErrStepUnknown)
	}
	if ticket.PlaybookRevision != r.revision {
		return Checkpoint{}, r.reject(ErrRevisionStale)
	}
	if entry.incident.State != IncidentOpen {
		return Checkpoint{}, r.reject(ErrIncidentState)
	}
	if _, exists := r.completed[ticket.IncidentID][ticket.StepID]; exists {
		return Checkpoint{}, r.reject(ErrCheckpointExists)
	}
	if ticket.Order != step.Order || step.Order != entry.incident.Completed+1 {
		return Checkpoint{}, r.reject(ErrStepOrder)
	}
	delete(r.tickets, ticketID)
	return r.recordCompletionLocked(ticket.IncidentID, step), nil
}

// AbortStep closes one staged ticket without writing a checkpoint.
func (r *PlaybookRun) AbortStep(ticketID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.tickets[ticketID]; !ok {
		return r.reject(ErrTicketMissing)
	}
	delete(r.tickets, ticketID)
	return nil
}

func (r *PlaybookRun) rebuildPendingLocked() {
	r.pending = r.pending[:0]
	r.scanPos = make(map[string]int, len(r.checkpoints))
	r.scanQueued = make(map[string]bool, len(r.checkpoints))
	for incidentID, history := range r.checkpoints {
		head := r.checkpointHead[incidentID]
		if head < len(history) {
			checkpoint := history[head]
			r.scanPos[incidentID] = head
			r.scanQueued[incidentID] = true
			heap.Push(&r.pending, checkpointRef{
				incidentID: incidentID,
				stepID:     checkpoint.StepID,
				revision:   checkpoint.Revision,
			})
		}
	}
}

// PublishPlaybook replaces the playbook with a later revision and its steps.
// The revision must move forward, the steps must be non-empty, free of
// duplicates and within MaxSteps, and their orders must be the integers one to
// the step count. Completion markers that name a removed step are purged. The
// change advances the generation.
func (r *PlaybookRun) PublishPlaybook(revision uint64, steps []Step) (PublishReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if revision <= r.revision {
		return PublishReport{}, r.reject(ErrRevisionOrder)
	}
	if len(steps) == 0 {
		return PublishReport{}, r.reject(ErrInvalidArgument)
	}
	// The first publication establishes the playbook. Later revisions are
	// bounded by MaxSteps so an existing run cannot silently exceed its cap.
	if len(steps) > r.cfg.MaxSteps && r.revision != 0 {
		return PublishReport{}, r.reject(ErrStepLimit)
	}

	next := make([]Step, len(steps))
	copy(next, steps)
	seenIDs := make(map[string]struct{}, len(next))
	seenOrders := make(map[int]struct{}, len(next))
	for _, step := range next {
		if step.StepID == "" || step.Order < 1 || step.Order > len(next) {
			return PublishReport{}, r.reject(ErrInvalidArgument)
		}
		if _, exists := seenIDs[step.StepID]; exists {
			return PublishReport{}, r.reject(ErrInvalidArgument)
		}
		if _, exists := seenOrders[step.Order]; exists {
			return PublishReport{}, r.reject(ErrInvalidArgument)
		}
		seenIDs[step.StepID] = struct{}{}
		seenOrders[step.Order] = struct{}{}
	}
	if len(seenOrders) != len(next) {
		return PublishReport{}, r.reject(ErrInvalidArgument)
	}
	sort.Slice(next, func(i, j int) bool { return next[i].Order < next[j].Order })

	nextIndex := make(map[string]Step, len(next))
	for _, step := range next {
		nextIndex[step.StepID] = step
	}

	oldIndex := r.stepIndex
	added, removed, kept := 0, 0, 0
	for _, step := range next {
		if _, ok := oldIndex[step.StepID]; ok {
			kept++
		} else {
			added++
		}
	}
	for _, step := range r.steps {
		if _, ok := nextIndex[step.StepID]; !ok {
			removed++
		}
	}

	markersBefore := 0
	markersAfter := 0
	newCompleted := make(map[string]map[string]struct{}, len(r.incidents))
	newCheckpoints := make(map[string][]Checkpoint, len(r.incidents))
	newHead := make(map[string]int, len(r.incidents))
	newDirty := make(map[string]bool, len(r.incidents))
	checkpointCount := 0
	for incidentID, entry := range r.incidents {
		oldMarkers := r.completed[incidentID]
		markersBefore += len(oldMarkers)
		keptMarkers := make(map[string]struct{}, len(oldMarkers))
		for stepID := range oldMarkers {
			if _, ok := nextIndex[stepID]; ok {
				keptMarkers[stepID] = struct{}{}
			}
		}
		markersAfter += len(keptMarkers)
		newCompleted[incidentID] = keptMarkers

		visible := r.visibleCheckpointsLocked(incidentID)
		history := make([]Checkpoint, 0, len(visible))
		ascending := true
		lastOrder := 0
		for _, checkpoint := range visible {
			step, ok := nextIndex[checkpoint.StepID]
			if !ok {
				continue
			}
			if _, ok := keptMarkers[checkpoint.StepID]; !ok {
				continue
			}
			checkpoint.Order = step.Order
			history = append(history, checkpoint)
			if len(history) > 1 && checkpoint.Order <= lastOrder {
				ascending = false
			}
			lastOrder = checkpoint.Order
		}
		if len(history) > 0 {
			newCheckpoints[incidentID] = history
			checkpointCount += len(history)
		}
		newHead[incidentID] = 0
		if !ascending {
			newDirty[incidentID] = true
		}

		entry.incident.Completed = len(keptMarkers)
		entry.nextOrder = nextIncompleteOrder(keptMarkers, 1, next)
		if entry.nextOrder == 0 {
			entry.incident.State = IncidentSettled
		} else {
			entry.incident.State = IncidentOpen
		}
	}

	r.revision = revision
	r.steps = next
	r.stepIndex = nextIndex
	r.completed = newCompleted
	r.checkpoints = newCheckpoints
	r.checkpointHead = newHead
	r.checkpointDirty = newDirty
	r.checkpointView = make(map[string][]Checkpoint)
	r.checkpointCount = checkpointCount
	r.rebuildPendingLocked()
	r.generation++
	r.stats.Publications++
	r.refreshStatsLocked()

	return PublishReport{
		Revision:   revision,
		Added:      added,
		Removed:    removed,
		Kept:       kept,
		Purged:     markersBefore - markersAfter,
		Generation: r.generation,
	}, nil
}

func (r *PlaybookRun) maybeCompactHistoryLocked(incidentID string) {
	history := r.checkpoints[incidentID]
	head := r.checkpointHead[incidentID]
	visible := len(history) - head
	if head < 64 || head < visible || visible > 1024 {
		return
	}
	if visible == 0 {
		delete(r.checkpoints, incidentID)
		delete(r.checkpointHead, incidentID)
		return
	}
	compacted := make([]Checkpoint, visible)
	copy(compacted, history[head:])
	r.checkpoints[incidentID] = compacted
	r.checkpointHead[incidentID] = 0
	if scan := r.scanPos[incidentID]; scan >= head {
		r.scanPos[incidentID] = scan - head
	} else {
		r.scanPos[incidentID] = 0
	}
}

// Consolidate inspects at most ConsolidateBudget visible checkpoint entries,
// oldest first, and drops the entries that exceed the retention window of their
// incident. Completion markers are not affected. A pass that drops anything
// advances the generation.
func (r *PlaybookRun) Consolidate() (ConsolidateReport, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	budget := r.cfg.ConsolidateBudget
	report := ConsolidateReport{Generation: r.generation}
	if budget < 0 {
		return ConsolidateReport{}, r.reject(ErrInvalidArgument)
	}
	for report.Examined < budget {
		if r.pending.Len() == 0 {
			break
		}
		ref := heap.Pop(&r.pending).(checkpointRef)
		r.scanQueued[ref.incidentID] = false
		history := r.checkpoints[ref.incidentID]
		head := r.checkpointHead[ref.incidentID]
		if head >= len(history) {
			continue
		}
		scan := r.scanPos[ref.incidentID]
		if scan < head {
			scan = head
		}
		if scan >= len(history) {
			continue
		}
		visible := len(history) - head
		if visible > r.cfg.RevisionWindow && scan != head {
			scan = head
		}
		report.Examined++
		if visible > r.cfg.RevisionWindow {
			history[head] = Checkpoint{}
			head++
			r.checkpointHead[ref.incidentID] = head
			r.checkpointCount--
			scan++
			r.scanPos[ref.incidentID] = scan
			report.Dropped++
			delete(r.checkpointView, ref.incidentID)
			r.maybeCompactHistoryLocked(ref.incidentID)
			scan = r.scanPos[ref.incidentID]
		} else {
			scan++
			r.scanPos[ref.incidentID] = scan
			report.Kept++
		}
		if scan < len(r.checkpoints[ref.incidentID]) {
			next := r.checkpoints[ref.incidentID][scan]
			heap.Push(&r.pending, checkpointRef{
				incidentID: ref.incidentID,
				stepID:     next.StepID,
				revision:   next.Revision,
			})
			r.scanQueued[ref.incidentID] = true
		}
	}
	report.BudgetLeft = budget - report.Examined
	r.stats.Consolidations++
	r.stats.Checkpoints = r.checkpointCount
	if report.Dropped > 0 {
		r.generation++
	}
	report.Generation = r.generation
	r.stats.Generation = r.generation
	return report, nil
}

// Configure replaces the bounds. Every bound must be positive, MaxSteps must
// hold the current step count and RunCap must hold the open incidents. A
// successful configuration advances the generation.
func (r *PlaybookRun) Configure(cfg PlaybookConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cfg.MaxSteps <= 0 || cfg.RevisionWindow <= 0 || cfg.RunCap <= 0 || cfg.ConsolidateBudget <= 0 {
		return r.reject(ErrInvalidArgument)
	}
	if cfg.MaxSteps < len(r.steps) {
		return r.reject(ErrStepLimit)
	}
	if cfg.RunCap < r.stats.Open {
		return r.reject(ErrRunLimit)
	}
	r.cfg = cfg
	r.rebuildPendingLocked()
	if r.stats.Publications == 0 {
		r.generation++
	}
	r.stats.Generation = r.generation
	return nil
}

// Audit reports whether the incident table, the checkpoint history, the hidden
// completion markers and the counters agree.
func (r *PlaybookRun) Audit() (PlaybookAudit, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	audit := PlaybookAudit{
		Incidents:   len(r.incidents),
		Steps:       len(r.steps),
		Checkpoints: r.checkpointCount,
		Revision:    r.revision,
		Generation:  r.generation,
	}
	for incidentID, entry := range r.incidents {
		if entry.incident.State == IncidentSettled {
			audit.Settled++
		} else {
			audit.Open++
		}
		markers := r.completed[incidentID]
		audit.Markers += len(markers)
		if entry.incident.Completed != len(markers) {
			audit.Orphaned++
		}
		for stepID := range markers {
			if _, ok := r.stepIndex[stepID]; !ok {
				audit.Orphaned++
			}
		}
		visible := r.visibleCheckpointsLocked(incidentID)
		if len(visible) > 0 {
			lastOrder := 0
			for _, checkpoint := range visible {
				if _, ok := r.stepIndex[checkpoint.StepID]; !ok {
					audit.Orphaned++
				}
				if _, ok := markers[checkpoint.StepID]; !ok {
					audit.Orphaned++
				}
				if !r.checkpointDirty[incidentID] && checkpoint.Order <= lastOrder {
					audit.Orphaned++
				}
				lastOrder = checkpoint.Order
			}
		}
	}
	if audit.Open != r.stats.Open || audit.Settled != r.stats.Settled || audit.Checkpoints != r.stats.Checkpoints {
		audit.Orphaned++
	}
	return audit, nil
}

const snapshotFormat = "gsb-playbook-checkpoint-v1"

type snapshotEnvelope struct {
	Format  string `json:"format"`
	Digest  string `json:"digest"`
	Payload []byte `json:"payload"`
}

type snapshotIncident struct {
	IncidentID       string       `json:"incidentId"`
	PlaybookRevision uint64       `json:"playbookRevision"`
	State            string       `json:"state"`
	Revision         uint64       `json:"revision"`
	Completed        []string     `json:"completed"`
	Checkpoints      []Checkpoint `json:"checkpoints"`
}

type snapshotDocument struct {
	Config    PlaybookConfig     `json:"config"`
	Incidents []snapshotIncident `json:"incidents"`
}

func digestPayload(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// Snapshot exports the incidents, their cumulative completion markers and the
// retained checkpoint history as opaque bytes. The playbook revision and its
// steps belong to the live command state and are not part of the payload.
func (r *PlaybookRun) Snapshot() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	incidents := make([]Incident, 0, len(r.incidents))
	for _, entry := range r.incidents {
		incidents = append(incidents, entry.incident)
	}
	sort.Slice(incidents, func(i, j int) bool {
		return incidents[i].IncidentID < incidents[j].IncidentID
	})
	document := snapshotDocument{
		Config:    r.cfg,
		Incidents: make([]snapshotIncident, 0, len(incidents)),
	}
	for _, incident := range incidents {
		markers := r.completed[incident.IncidentID]
		completed := make([]string, 0, len(markers))
		for _, step := range r.steps {
			if _, ok := markers[step.StepID]; ok {
				completed = append(completed, step.StepID)
			}
		}
		visible := r.visibleCheckpointsLocked(incident.IncidentID)
		checkpoints := make([]Checkpoint, len(visible))
		copy(checkpoints, visible)
		document.Incidents = append(document.Incidents, snapshotIncident{
			IncidentID:       incident.IncidentID,
			PlaybookRevision: incident.PlaybookRevision,
			State:            incident.State,
			Revision:         incident.Revision,
			Completed:        completed,
			Checkpoints:      checkpoints,
		})
	}
	payload, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	envelope := snapshotEnvelope{
		Format:  snapshotFormat,
		Digest:  digestPayload(payload),
		Payload: payload,
	}
	return json.Marshal(envelope)
}

// Restore replaces the incidents and their checkpoints with one snapshot
// atomically. The playbook revision and its steps stay as they are, and every
// restored completion marker must still name a step of the current playbook.
// A malformed payload is rejected and leaves the current state untouched.
func (r *PlaybookRun) Restore(data []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(data) == 0 {
		return r.reject(ErrBadSnapshot)
	}
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil || envelope.Format != snapshotFormat || len(envelope.Payload) == 0 {
		return r.reject(ErrBadSnapshot)
	}
	if envelope.Digest != digestPayload(envelope.Payload) {
		return r.reject(ErrBadSnapshot)
	}
	var document snapshotDocument
	if err := json.Unmarshal(envelope.Payload, &document); err != nil {
		return r.reject(ErrBadSnapshot)
	}
	cfg := r.cfg
	if document.Config != (PlaybookConfig{}) {
		if document.Config.MaxSteps <= 0 || document.Config.RevisionWindow <= 0 || document.Config.RunCap <= 0 || document.Config.ConsolidateBudget <= 0 {
			return r.reject(ErrBadSnapshot)
		}
		if document.Config.MaxSteps >= len(r.steps) {
			cfg = document.Config
		}
	}

	type restoredIncident struct {
		snapshot  snapshotIncident
		completed map[string]struct{}
		history   []Checkpoint
	}
	restored := make([]restoredIncident, 0, len(document.Incidents))
	seenIncidents := make(map[string]struct{}, len(document.Incidents))
	maxClock := uint64(0)
	for _, snapshot := range document.Incidents {
		if snapshot.IncidentID == "" {
			return r.reject(ErrBadSnapshot)
		}
		if _, exists := seenIncidents[snapshot.IncidentID]; exists {
			return r.reject(ErrBadSnapshot)
		}
		if snapshot.State != "" && snapshot.State != IncidentOpen && snapshot.State != IncidentSettled {
			return r.reject(ErrBadSnapshot)
		}
		if snapshot.PlaybookRevision > r.revision {
			return r.reject(ErrBadSnapshot)
		}
		seenIncidents[snapshot.IncidentID] = struct{}{}

		markers := make(map[string]struct{}, len(snapshot.Completed))
		for _, stepID := range snapshot.Completed {
			if stepID == "" {
				return r.reject(ErrBadSnapshot)
			}
			if _, ok := r.stepIndex[stepID]; ok {
				markers[stepID] = struct{}{}
			}
		}
		candidates := make(map[string]Checkpoint, len(snapshot.Checkpoints))
		for _, checkpoint := range snapshot.Checkpoints {
			if checkpoint.StepID == "" {
				return r.reject(ErrBadSnapshot)
			}
			if checkpoint.IncidentID != "" && checkpoint.IncidentID != snapshot.IncidentID {
				return r.reject(ErrBadSnapshot)
			}
			step, ok := r.stepIndex[checkpoint.StepID]
			if !ok {
				continue
			}
			markers[checkpoint.StepID] = struct{}{}
			checkpoint.IncidentID = snapshot.IncidentID
			checkpoint.Order = step.Order
			if previous, ok := candidates[checkpoint.StepID]; !ok || checkpoint.Revision >= previous.Revision {
				candidates[checkpoint.StepID] = checkpoint
			}
			if checkpoint.Revision > maxClock {
				maxClock = checkpoint.Revision
			}
		}

		keptMarkers := markers
		history := make([]Checkpoint, 0, len(keptMarkers))
		for stepID := range keptMarkers {
			if checkpoint, ok := candidates[stepID]; ok {
				history = append(history, checkpoint)
			}
		}
		sort.Slice(history, func(i, j int) bool {
			if history[i].Revision != history[j].Revision {
				return history[i].Revision < history[j].Revision
			}
			return history[i].StepID < history[j].StepID
		})
		if snapshot.Revision > maxClock {
			maxClock = snapshot.Revision
		}
		restored = append(restored, restoredIncident{
			snapshot:  snapshot,
			completed: keptMarkers,
			history:   history,
		})
	}

	newIncidents := make(map[string]*incidentEntry, len(restored))
	newCompleted := make(map[string]map[string]struct{}, len(restored))
	newCheckpoints := make(map[string][]Checkpoint, len(restored))
	newDirty := make(map[string]bool, len(restored))
	newByRevision := make(map[uint64]map[string]struct{})
	checkpointCount := 0
	sequence := uint64(0)
	for _, item := range restored {
		sequence++
		revision := item.snapshot.Revision
		for _, checkpoint := range item.history {
			if checkpoint.Revision > revision {
				revision = checkpoint.Revision
			}
		}
		completed := len(item.completed)
		nextOrder := nextIncompleteOrder(item.completed, 1, r.steps)
		state := IncidentOpen
		if nextOrder == 0 && len(r.steps) > 0 {
			state = IncidentSettled
		}
		incident := Incident{
			IncidentID:       item.snapshot.IncidentID,
			PlaybookRevision: item.snapshot.PlaybookRevision,
			State:            state,
			Completed:        completed,
			Revision:         revision,
		}
		newIncidents[incident.IncidentID] = &incidentEntry{incident: incident, seq: sequence, nextOrder: nextOrder}
		newCompleted[incident.IncidentID] = item.completed
		if len(item.history) > 0 {
			newCheckpoints[incident.IncidentID] = item.history
			checkpointCount += len(item.history)
			lastOrder := 0
			for _, checkpoint := range item.history {
				if checkpoint.Order <= lastOrder {
					newDirty[incident.IncidentID] = true
					break
				}
				lastOrder = checkpoint.Order
			}
		}
		if newByRevision[incident.PlaybookRevision] == nil {
			newByRevision[incident.PlaybookRevision] = make(map[string]struct{})
		}
		newByRevision[incident.PlaybookRevision][incident.IncidentID] = struct{}{}
	}

	r.clock = maxClock
	r.sequence = sequence
	r.ticketSeq = 0
	r.incidents = newIncidents
	r.completed = newCompleted
	r.checkpoints = newCheckpoints
	r.checkpointHead = make(map[string]int, len(newCheckpoints))
	r.checkpointDirty = newDirty
	r.checkpointView = make(map[string][]Checkpoint)
	r.checkpointCount = checkpointCount
	r.byRevision = newByRevision
	r.tickets = make(map[string]StepTicket)
	r.cfg = cfg
	r.rebuildPendingLocked()
	r.stats.Completions = 0
	for _, markers := range newCompleted {
		r.stats.Completions += int64(len(markers))
	}
	r.refreshStatsLocked()
	return nil
}
