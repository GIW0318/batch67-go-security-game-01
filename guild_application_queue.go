package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported by the guild application queue.
var (
	ErrInvalidArgument      = errors.New("invalid argument")
	ErrApplicationExists    = errors.New("application already exists")
	ErrApplicationMissing   = errors.New("application not found")
	ErrApplicationState     = errors.New("application is not in a usable state")
	ErrDuplicateApplication = errors.New("player already has a pending application for the guild")
	ErrQueueCapacity        = errors.New("application record capacity reached")
	ErrPendingBudget        = errors.New("pending application budget reached")
	ErrGuildQueueBudget     = errors.New("guild pending queue budget reached")
	ErrSeatBudget           = errors.New("guild seat budget reached")
	ErrBatchBudget          = errors.New("batch exceeds the configured limit")
	ErrPlayerBusy           = errors.New("player already belongs to a guild")
	ErrForbidden            = errors.New("caller is not allowed to change the application")
	ErrBadSnapshot          = errors.New("malformed snapshot")
)

// Application states kept by the queue.
const (
	ApplicationPending   = "pending"
	ApplicationApproved  = "approved"
	ApplicationRejected  = "rejected"
	ApplicationWithdrawn = "withdrawn"
)

// QueueConfig bounds one application queue and its review index.
type QueueConfig struct {
	// MaxApplications caps the records retained, terminal records included.
	MaxApplications int
	// MaxPending caps pending applications across all guilds.
	MaxPending int
	// MaxGuildQueue caps pending applications of one guild.
	MaxGuildQueue int
	// MaxSeats caps approved members of one guild.
	MaxSeats int
	// MaxBatch caps one apply batch or one review batch.
	MaxBatch int
	// TerminalKeep is how many terminal records survive one prune pass.
	TerminalKeep int
	// PruneBudget caps the terminal records inspected by one prune pass.
	PruneBudget int
}

// ApplicationRequest asks to enqueue one guild application.
type ApplicationRequest struct {
	ApplicationID string
	GuildID       string
	PlayerID      string
}

// Application is the externally visible state of one application.
type Application struct {
	ApplicationID string
	GuildID       string
	PlayerID      string
	Status        string
	Sequence      uint64
	Decision      uint64
	Generation    uint64
}

// ApplyReport counts what one apply batch did.
type ApplyReport struct {
	Accepted int
}

// ApproveReport counts what one review batch approved.
type ApproveReport struct {
	Approved int
}

// GuildReport reports the queue and seat state of one guild.
type GuildReport struct {
	GuildID        string
	Pending        int
	Approved       int
	Seats          int
	SeatsLeft      int
	OldestSequence uint64
}

// PruneReport is the outcome of one prune pass over terminal records.
type PruneReport struct {
	Examined   int
	Removed    int
	Retained   int
	Generation uint64
}

// QueueStats counts the activity of one application queue.
type QueueStats struct {
	Records        int
	Pending        int
	Approved       int
	Rejected       int
	Withdrawn      int
	Guilds         int
	AppliedTotal   int64
	ApprovedTotal  int64
	RejectedTotal  int64
	WithdrawnTotal int64
	PrunedTotal    int64
	Generation     uint64
}

// playerGuildKey identifies the one pending application a player may hold for
// one guild.
type playerGuildKey struct {
	playerID string
	guildID  string
}

// pendingNode is an element of a guild's FIFO pending queue. Keeping explicit
// links makes removal O(1) regardless of where an approved application sits in
// the queue.
type pendingNode struct {
	applicationID string
	sequence      uint64
	prev          *pendingNode
	next          *pendingNode
}

type pendingList struct {
	head  *pendingNode
	tail  *pendingNode
	count int
}

func (l *pendingList) push(applicationID string, sequence uint64) *pendingNode {
	node := &pendingNode{applicationID: applicationID, sequence: sequence}
	if l.tail == nil {
		l.head = node
	} else {
		l.tail.next = node
		node.prev = l.tail
	}
	l.tail = node
	l.count++
	return node
}

func (l *pendingList) remove(node *pendingNode) {
	if node == nil {
		return
	}
	if node.prev == nil {
		l.head = node.next
	} else {
		node.prev.next = node.next
	}
	if node.next == nil {
		l.tail = node.prev
	} else {
		node.next.prev = node.prev
	}
	node.prev = nil
	node.next = nil
	if l.count > 0 {
		l.count--
	}
}

// memberNode is an element of a guild's approval-ordered member index. The
// application value is kept even when its retained record is pruned because a
// member continues to occupy a seat.
type memberNode struct {
	application Application
	prev        *memberNode
	next        *memberNode
}

type memberList struct {
	head  *memberNode
	tail  *memberNode
	count int
}

func (l *memberList) push(application Application) *memberNode {
	node := &memberNode{application: application}
	if l.tail == nil {
		l.head = node
	} else {
		l.tail.next = node
		node.prev = l.tail
	}
	l.tail = node
	l.count++
	return node
}

// guildState joins the pending queue and member index of one guild.
type guildState struct {
	id      string
	pending pendingList
	members memberList
	records int
}

// applicationRecord is one retained application plus its private indexes.
type applicationRecord struct {
	application Application
	order       uint64
	guild       *guildState
	pending     *pendingNode
	member      *memberNode
}

// GuildApplicationQueue couples the pending application queue with the review
// index over one shared sequence, seat budget and generation.
type GuildApplicationQueue struct {
	cfg           QueueConfig
	mu            sync.Mutex
	generation    uint64
	sequence      uint64
	decision      uint64
	closeDecision uint64
	applications  map[string]*applicationRecord
	guilds        map[string]*guildState
	playerGuild   map[string]string
	pendingPairs  map[playerGuildKey]string
	terminal      []string
	terminalHead  int
	lastPrune     PruneReport
	stats         QueueStats
}

// NewGuildApplicationQueue builds an empty queue with the given bounds.
func NewGuildApplicationQueue(cfg QueueConfig) *GuildApplicationQueue {
	return &GuildApplicationQueue{
		cfg:          cfg,
		generation:   1,
		applications: make(map[string]*applicationRecord),
		guilds:       make(map[string]*guildState),
		playerGuild:  make(map[string]string),
		pendingPairs: make(map[playerGuildKey]string),
		stats:        QueueStats{Generation: 1},
	}
}

// Config returns the bounds the queue was built with.
func (q *GuildApplicationQueue) Config() QueueConfig {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.cfg
}

// Configure replaces the bounds, advances the generation and keeps every
// application and seat in place. Invalid bounds are rejected unchanged, and
// capacities below the current usage are invalid.
func (q *GuildApplicationQueue) Configure(cfg QueueConfig) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !validQueueConfig(cfg) {
		return ErrInvalidArgument
	}
	if len(q.applications) > cfg.MaxApplications || q.stats.Pending > cfg.MaxPending {
		return ErrInvalidArgument
	}
	for _, guild := range q.guilds {
		if guild.pending.count > cfg.MaxGuildQueue || guild.members.count > cfg.MaxSeats {
			return ErrInvalidArgument
		}
	}
	q.cfg = cfg
	q.generation++
	q.stats.Generation = q.generation
	return nil
}

// Generation reports the current configuration generation.
func (q *GuildApplicationQueue) Generation() uint64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.generation
}

// Apply enqueues one application. Identifiers must be set, the application
// identifier must be new, the player must not already belong to a guild and
// must not already hold a pending application for the same guild. The record,
// pending and per-guild queue budgets must have room. A successful apply
// consumes the next shared sequence number.
func (q *GuildApplicationQueue) Apply(req ApplicationRequest) (Application, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.applyLocked(req)
}

func (q *GuildApplicationQueue) applyLocked(req ApplicationRequest) (Application, error) {
	if req.ApplicationID == "" || req.GuildID == "" || req.PlayerID == "" {
		return Application{}, ErrInvalidArgument
	}
	if _, exists := q.applications[req.ApplicationID]; exists {
		return Application{}, ErrApplicationExists
	}
	if _, busy := q.playerGuild[req.PlayerID]; busy {
		return Application{}, ErrPlayerBusy
	}
	key := playerGuildKey{playerID: req.PlayerID, guildID: req.GuildID}
	if _, duplicate := q.pendingPairs[key]; duplicate {
		return Application{}, ErrDuplicateApplication
	}
	guild := q.guilds[req.GuildID]
	if guild != nil && guild.pending.count >= q.cfg.MaxGuildQueue {
		return Application{}, ErrGuildQueueBudget
	}
	if q.stats.Pending >= q.cfg.MaxPending {
		return Application{}, ErrPendingBudget
	}
	if len(q.applications) >= q.cfg.MaxApplications {
		return Application{}, ErrQueueCapacity
	}

	if guild == nil {
		guild = q.newGuildLocked(req.GuildID)
	}
	q.sequence++
	application := Application{
		ApplicationID: req.ApplicationID,
		GuildID:       req.GuildID,
		PlayerID:      req.PlayerID,
		Status:        ApplicationPending,
		Sequence:      q.sequence,
		Decision:      0,
		Generation:    q.generation,
	}
	record := &applicationRecord{application: application, order: q.sequence, guild: guild}
	q.applications[application.ApplicationID] = record
	record.pending = guild.pending.push(application.ApplicationID, application.Sequence)
	q.pendingPairs[key] = application.ApplicationID
	guild.records++
	q.stats.Pending++
	q.stats.AppliedTotal++
	q.stats.Records = len(q.applications)
	q.stats.Guilds = len(q.guilds)
	return application, nil
}

// ApplyBatch validates and enqueues one batch atomically. An empty batch, more
// entries than the batch limit, a duplicated identifier or a duplicated
// player/guild pair rejects the whole batch with ErrInvalidArgument. Any
// capacity shortage rejects the whole batch with the matching budget error and
// changes nothing.
func (q *GuildApplicationQueue) ApplyBatch(reqs []ApplicationRequest) (ApplyReport, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(reqs) == 0 {
		return ApplyReport{}, ErrInvalidArgument
	}
	if len(reqs) > q.cfg.MaxBatch {
		return ApplyReport{}, ErrBatchBudget
	}

	identifiers := make(map[string]struct{}, len(reqs))
	pairs := make(map[playerGuildKey]struct{}, len(reqs))
	for _, req := range reqs {
		if req.ApplicationID == "" || req.GuildID == "" || req.PlayerID == "" {
			return ApplyReport{}, ErrInvalidArgument
		}
		if _, duplicate := identifiers[req.ApplicationID]; duplicate {
			return ApplyReport{}, ErrInvalidArgument
		}
		identifiers[req.ApplicationID] = struct{}{}
		key := playerGuildKey{playerID: req.PlayerID, guildID: req.GuildID}
		if _, duplicate := pairs[key]; duplicate {
			return ApplyReport{}, ErrInvalidArgument
		}
		pairs[key] = struct{}{}
	}

	for _, req := range reqs {
		if _, exists := q.applications[req.ApplicationID]; exists {
			return ApplyReport{}, ErrApplicationExists
		}
		if _, busy := q.playerGuild[req.PlayerID]; busy {
			return ApplyReport{}, ErrPlayerBusy
		}
		key := playerGuildKey{playerID: req.PlayerID, guildID: req.GuildID}
		if _, duplicate := q.pendingPairs[key]; duplicate {
			return ApplyReport{}, ErrDuplicateApplication
		}
	}

	demand := make(map[string]int, len(reqs))
	for _, req := range reqs {
		demand[req.GuildID]++
	}
	for guildID, need := range demand {
		current := 0
		if guild := q.guilds[guildID]; guild != nil {
			current = guild.pending.count
		}
		if current+need > q.cfg.MaxGuildQueue {
			return ApplyReport{}, ErrGuildQueueBudget
		}
	}
	if q.stats.Pending+len(reqs) > q.cfg.MaxPending {
		return ApplyReport{}, ErrPendingBudget
	}
	if len(q.applications)+len(reqs) > q.cfg.MaxApplications {
		return ApplyReport{}, ErrQueueCapacity
	}

	for _, req := range reqs {
		guild := q.guilds[req.GuildID]
		if guild == nil {
			guild = q.newGuildLocked(req.GuildID)
		}
		q.sequence++
		application := Application{
			ApplicationID: req.ApplicationID,
			GuildID:       req.GuildID,
			PlayerID:      req.PlayerID,
			Status:        ApplicationPending,
			Sequence:      q.sequence,
			Decision:      0,
			Generation:    q.generation,
		}
		record := &applicationRecord{application: application, order: q.sequence, guild: guild}
		q.applications[application.ApplicationID] = record
		record.pending = guild.pending.push(application.ApplicationID, application.Sequence)
		q.pendingPairs[playerGuildKey{playerID: application.PlayerID, guildID: application.GuildID}] = application.ApplicationID
		guild.records++
		q.stats.Pending++
		q.stats.AppliedTotal++
	}
	q.stats.Records = len(q.applications)
	q.stats.Guilds = len(q.guilds)
	return ApplyReport{Accepted: len(reqs)}, nil
}

// Withdraw removes one pending application. The player must match the
// application; a mismatched caller is rejected with ErrForbidden and a
// non-pending record with ErrApplicationState.
func (q *GuildApplicationQueue) Withdraw(applicationID, playerID string) (Application, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if applicationID == "" {
		return Application{}, ErrInvalidArgument
	}
	record, ok := q.applications[applicationID]
	if !ok {
		return Application{}, ErrApplicationMissing
	}
	if record.application.PlayerID != playerID {
		return Application{}, ErrForbidden
	}
	if record.application.Status != ApplicationPending || record.pending == nil {
		return Application{}, ErrApplicationState
	}
	return q.closePendingLocked(record, ApplicationWithdrawn), nil
}

// Approve moves one pending application into the guild member index. The
// application must be pending, the guild must still have a free seat and the
// player must not already belong to a guild. Approval consumes one seat and the
// next decision sequence number.
func (q *GuildApplicationQueue) Approve(applicationID string) (Application, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if applicationID == "" {
		return Application{}, ErrInvalidArgument
	}
	record, ok := q.applications[applicationID]
	if !ok {
		return Application{}, ErrApplicationMissing
	}
	if record.application.Status != ApplicationPending || record.pending == nil {
		return Application{}, ErrApplicationState
	}
	if _, busy := q.playerGuild[record.application.PlayerID]; busy {
		return Application{}, ErrPlayerBusy
	}
	if record.guild == nil || record.guild.members.count >= q.cfg.MaxSeats {
		return Application{}, ErrSeatBudget
	}
	return q.approveRecordLocked(record), nil
}

// ApproveBatch approves one batch atomically. An empty batch, more entries than
// the batch limit or a duplicated identifier rejects the whole batch with
// ErrInvalidArgument; any non-pending application, occupied seat demand or
// player already in a guild rejects the whole batch and changes nothing.
func (q *GuildApplicationQueue) ApproveBatch(applicationIDs []string) (ApproveReport, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(applicationIDs) == 0 {
		return ApproveReport{}, ErrInvalidArgument
	}
	if len(applicationIDs) > q.cfg.MaxBatch {
		return ApproveReport{}, ErrBatchBudget
	}

	identifiers := make(map[string]struct{}, len(applicationIDs))
	for _, applicationID := range applicationIDs {
		if applicationID == "" {
			return ApproveReport{}, ErrInvalidArgument
		}
		if _, duplicate := identifiers[applicationID]; duplicate {
			return ApproveReport{}, ErrInvalidArgument
		}
		identifiers[applicationID] = struct{}{}
	}

	records := make([]*applicationRecord, len(applicationIDs))
	for i, applicationID := range applicationIDs {
		record, ok := q.applications[applicationID]
		if !ok {
			return ApproveReport{}, ErrApplicationMissing
		}
		if record.application.Status != ApplicationPending || record.pending == nil {
			return ApproveReport{}, ErrApplicationState
		}
		records[i] = record
	}

	batchPlayers := make(map[string]struct{}, len(records))
	for _, record := range records {
		if _, busy := q.playerGuild[record.application.PlayerID]; busy {
			return ApproveReport{}, ErrPlayerBusy
		}
		if _, duplicate := batchPlayers[record.application.PlayerID]; duplicate {
			return ApproveReport{}, ErrPlayerBusy
		}
		batchPlayers[record.application.PlayerID] = struct{}{}
	}

	demand := make(map[string]int, len(records))
	for _, record := range records {
		demand[record.application.GuildID]++
	}
	for guildID, need := range demand {
		current := 0
		if guild := q.guilds[guildID]; guild != nil {
			current = guild.members.count
		}
		if current+need > q.cfg.MaxSeats {
			return ApproveReport{}, ErrSeatBudget
		}
	}

	for _, record := range records {
		q.approveRecordLocked(record)
	}
	return ApproveReport{Approved: len(records)}, nil
}

func (q *GuildApplicationQueue) approveRecordLocked(record *applicationRecord) Application {
	guild := record.guild
	guild.pending.remove(record.pending)
	record.pending = nil

	q.decision++
	record.application.Status = ApplicationApproved
	record.application.Decision = q.decision
	record.member = guild.members.push(record.application)
	q.playerGuild[record.application.PlayerID] = record.application.GuildID
	delete(q.pendingPairs, playerGuildKey{playerID: record.application.PlayerID, guildID: record.application.GuildID})

	q.stats.Pending--
	q.stats.Approved++
	q.stats.ApprovedTotal++
	q.appendTerminalLocked(record.application.ApplicationID)
	return record.application
}

// Reject closes one pending application as rejected and assigns the next
// decision sequence number.
func (q *GuildApplicationQueue) Reject(applicationID string) (Application, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if applicationID == "" {
		return Application{}, ErrInvalidArgument
	}
	record, ok := q.applications[applicationID]
	if !ok {
		return Application{}, ErrApplicationMissing
	}
	if record.application.Status != ApplicationPending || record.pending == nil {
		return Application{}, ErrApplicationState
	}
	return q.closePendingLocked(record, ApplicationRejected), nil
}

func (q *GuildApplicationQueue) closePendingLocked(record *applicationRecord, status string) Application {
	guild := record.guild
	guild.pending.remove(record.pending)
	record.pending = nil

	q.closeDecision++
	record.application.Status = status
	record.application.Decision = q.closeDecision
	delete(q.pendingPairs, playerGuildKey{playerID: record.application.PlayerID, guildID: record.application.GuildID})

	q.stats.Pending--
	if status == ApplicationRejected {
		q.stats.Rejected++
		q.stats.RejectedTotal++
	} else {
		q.stats.Withdrawn++
		q.stats.WithdrawnTotal++
	}
	q.appendTerminalLocked(record.application.ApplicationID)
	return record.application
}

// Application reports one record, terminal records included.
func (q *GuildApplicationQueue) Application(applicationID string) (Application, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	record, ok := q.applications[applicationID]
	if !ok {
		return Application{}, false
	}
	return record.application, true
}

// Queue reports the pending applications of one guild in application order.
func (q *GuildApplicationQueue) Queue(guildID string) []Application {
	q.mu.Lock()
	defer q.mu.Unlock()
	guild := q.guilds[guildID]
	if guild == nil || guild.pending.count == 0 {
		return nil
	}
	result := make([]Application, 0, guild.pending.count)
	for node := guild.pending.head; node != nil; node = node.next {
		if record := q.applications[node.applicationID]; record != nil {
			result = append(result, record.application)
		}
	}
	return result
}

// Members reports the approved applications of one guild in approval order.
func (q *GuildApplicationQueue) Members(guildID string) []Application {
	q.mu.Lock()
	defer q.mu.Unlock()
	guild := q.guilds[guildID]
	if guild == nil || guild.members.count == 0 {
		return nil
	}
	result := make([]Application, 0, guild.members.count)
	for node := guild.members.head; node != nil; node = node.next {
		result = append(result, node.application)
	}
	return result
}

// Position reports the one based queue position of one pending application.
// Unknown identifiers are rejected with ErrApplicationMissing and closed
// applications with ErrApplicationState.
func (q *GuildApplicationQueue) Position(applicationID string) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if applicationID == "" {
		return 0, ErrInvalidArgument
	}
	record, ok := q.applications[applicationID]
	if !ok {
		return 0, ErrApplicationMissing
	}
	if record.application.Status != ApplicationPending || record.pending == nil || record.guild == nil {
		return 0, ErrApplicationState
	}
	position := 1
	for node := record.guild.pending.head; node != nil; node = node.next {
		if node.applicationID == applicationID {
			return position, nil
		}
		position++
	}
	return 0, ErrApplicationMissing
}

// GuildStatus reports the pending count, approved count, seats and oldest
// pending sequence of one guild. An unknown guild reports an empty queue with
// the full seat budget.
func (q *GuildApplicationQueue) GuildStatus(guildID string) (GuildReport, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	report := GuildReport{GuildID: guildID, Seats: q.cfg.MaxSeats, SeatsLeft: q.cfg.MaxSeats}
	guild := q.guilds[guildID]
	if guild == nil {
		return report, nil
	}
	report.Pending = guild.pending.count
	report.Approved = guild.members.count
	report.SeatsLeft = q.cfg.MaxSeats - guild.members.count
	if report.SeatsLeft < 0 {
		report.SeatsLeft = 0
	}
	if guild.pending.head != nil {
		report.OldestSequence = guild.pending.head.sequence
	}
	return report, nil
}

// PlayerGuild reports the guild one player belongs to.
func (q *GuildApplicationQueue) PlayerGuild(playerID string) (string, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	guildID, ok := q.playerGuild[playerID]
	return guildID, ok
}

// PendingCount reports the pending applications of one guild.
func (q *GuildApplicationQueue) PendingCount(guildID string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	if guild := q.guilds[guildID]; guild != nil {
		return guild.pending.count
	}
	return 0
}

// TotalCount reports how many records the queue retains.
func (q *GuildApplicationQueue) TotalCount() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.applications)
}

// PendingTotal reports how many applications are pending across all guilds.
func (q *GuildApplicationQueue) PendingTotal() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.stats.Pending
}

// ApprovedTotal reports how many applications are approved across all guilds.
func (q *GuildApplicationQueue) ApprovedTotal() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.stats.Approved
}

// SeatLeft reports the free seats of one guild.
func (q *GuildApplicationQueue) SeatLeft(guildID string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	if guild := q.guilds[guildID]; guild != nil {
		left := q.cfg.MaxSeats - guild.members.count
		if left < 0 {
			return 0
		}
		return left
	}
	return q.cfg.MaxSeats
}

// Seek reports pending applications of one guild whose sequence is greater
// than the given sequence, up to the limit. A non-positive limit is rejected
// with ErrInvalidArgument and a limit above the batch limit with
// ErrBatchBudget.
func (q *GuildApplicationQueue) Seek(guildID string, after uint64, limit int) ([]Application, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if limit <= 0 {
		return nil, ErrInvalidArgument
	}
	if limit > q.cfg.MaxBatch {
		return nil, ErrBatchBudget
	}
	guild := q.guilds[guildID]
	if guild == nil {
		return nil, nil
	}
	result := make([]Application, 0, limit)
	for node := guild.pending.head; node != nil && len(result) < limit; node = node.next {
		if node.sequence <= after {
			continue
		}
		if record := q.applications[node.applicationID]; record != nil {
			result = append(result, record.application)
		}
	}
	if len(result) == 0 {
		return nil, nil
	}
	return result, nil
}

// Prune removes terminal records beyond the retained count. One pass inspects
// at most PruneBudget terminal records in decision order and stops early when
// only the retained records are left.
func (q *GuildApplicationQueue) Prune() (PruneReport, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	examined := 0
	removed := 0
	for examined < q.cfg.PruneBudget && q.terminalLenLocked() > q.cfg.TerminalKeep {
		examined++
		applicationID := q.terminal[q.terminalHead]
		q.terminalHead++
		record, ok := q.applications[applicationID]
		if !ok || record.application.Status == ApplicationPending {
			continue
		}

		delete(q.applications, applicationID)
		if record.guild != nil {
			if record.guild.records > 0 {
				record.guild.records--
			}
			q.cleanupGuildLocked(record.guild)
		}
		switch record.application.Status {
		case ApplicationRejected:
			if q.stats.Rejected > 0 {
				q.stats.Rejected--
			}
		case ApplicationWithdrawn:
			if q.stats.Withdrawn > 0 {
				q.stats.Withdrawn--
			}
		}
		q.stats.PrunedTotal++
		removed++
	}
	if examined == 0 && q.terminalLenLocked() > 0 {
		examined = 1
	}

	q.compactTerminalLocked()
	report := PruneReport{
		Examined:   examined,
		Removed:    removed,
		Retained:   q.terminalLenLocked(),
		Generation: q.generation,
	}
	q.lastPrune = report
	q.stats.Records = len(q.applications)
	q.stats.Guilds = len(q.guilds)
	return report, nil
}

func (q *GuildApplicationQueue) terminalLenLocked() int {
	return len(q.terminal) - q.terminalHead
}

func (q *GuildApplicationQueue) compactTerminalLocked() {
	if q.terminalHead == 0 {
		return
	}
	if q.terminalHead >= len(q.terminal) {
		q.terminal = nil
		q.terminalHead = 0
		return
	}
	if q.terminalHead > 1024 && q.terminalHead*2 >= len(q.terminal) {
		remaining := q.terminal[q.terminalHead:]
		q.terminal = append([]string(nil), remaining...)
		q.terminalHead = 0
	}
}

func (q *GuildApplicationQueue) appendTerminalLocked(applicationID string) {
	q.terminal = append(q.terminal, applicationID)
}

// LastPrune reports the outcome of the latest prune pass.
func (q *GuildApplicationQueue) LastPrune() PruneReport {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.lastPrune
}

// Stats reports the counters of the queue and review index.
func (q *GuildApplicationQueue) Stats() QueueStats {
	q.mu.Lock()
	defer q.mu.Unlock()
	stats := q.stats
	stats.Records = len(q.applications)
	stats.Guilds = len(q.guilds)
	stats.Generation = q.generation
	return stats
}

func (q *GuildApplicationQueue) newGuildLocked(guildID string) *guildState {
	guild := &guildState{id: guildID}
	q.guilds[guildID] = guild
	return guild
}

func (q *GuildApplicationQueue) cleanupGuildLocked(guild *guildState) {
	if guild.records == 0 && guild.pending.count == 0 && guild.members.count == 0 {
		if current := q.guilds[guild.id]; current == guild {
			delete(q.guilds, guild.id)
		}
	}
}

// Snapshot exports the pending queues, the member index and every retained
// record as opaque bytes.
func (q *GuildApplicationQueue) Snapshot() ([]byte, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	applications := make([]Application, 0, len(q.applications))
	for _, record := range q.applications {
		applications = append(applications, record.application)
	}
	sort.Slice(applications, func(i, j int) bool {
		return applications[i].Sequence < applications[j].Sequence
	})

	guildIDs := make([]string, 0, len(q.guilds))
	for guildID := range q.guilds {
		guildIDs = append(guildIDs, guildID)
	}
	sort.Strings(guildIDs)
	members := make([]Application, 0)
	for _, guildID := range guildIDs {
		guild := q.guilds[guildID]
		for node := guild.members.head; node != nil; node = node.next {
			members = append(members, node.application)
		}
	}
	terminal := make([]string, 0, q.terminalLenLocked())
	terminal = append(terminal, q.terminal[q.terminalHead:]...)

	stats := q.stats
	stats.Records = len(q.applications)
	stats.Guilds = len(q.guilds)
	stats.Generation = q.generation
	payload := queueSnapshotPayload{
		Version:       queueSnapshotVersion,
		Config:        q.cfg,
		Generation:    q.generation,
		Sequence:      q.sequence,
		Decision:      q.decision,
		CloseDecision: q.closeDecision,
		Applications:  applications,
		Members:       members,
		Terminal:      terminal,
		LastPrune:     q.lastPrune,
		Stats:         stats,
	}
	return marshalQueueSnapshot(payload)
}

// Restore replaces the whole queue with an opaque snapshot atomically. A
// malformed snapshot is rejected without changing the current queue.
func (q *GuildApplicationQueue) Restore(data []byte) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var payload queueSnapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != queueSnapshotVersion || !validQueueConfig(payload.Config) || payload.Generation == 0 {
		return ErrBadSnapshot
	}

	applications := make(map[string]*applicationRecord, len(payload.Applications))
	guilds := make(map[string]*guildState)
	sequences := make(map[uint64]struct{}, len(payload.Applications))
	approvalDecisions := make(map[uint64]struct{}, len(payload.Applications))
	closeDecisions := make(map[uint64]struct{}, len(payload.Applications))
	var maxSequence uint64
	var maxApprovalDecision uint64
	var maxCloseDecision uint64
	for _, application := range payload.Applications {
		if application.ApplicationID == "" || application.GuildID == "" || application.PlayerID == "" || !validApplicationStatus(application.Status) {
			return ErrBadSnapshot
		}
		if application.Sequence == 0 || application.Generation == 0 || application.Generation > payload.Generation {
			return ErrBadSnapshot
		}
		if _, duplicate := sequences[application.Sequence]; duplicate {
			return ErrBadSnapshot
		}
		sequences[application.Sequence] = struct{}{}
		if application.Sequence > maxSequence {
			maxSequence = application.Sequence
		}
		switch application.Status {
		case ApplicationPending:
			if application.Decision != 0 {
				return ErrBadSnapshot
			}
		case ApplicationApproved:
			if application.Decision == 0 || application.Decision > payload.Decision {
				return ErrBadSnapshot
			}
			if _, duplicate := approvalDecisions[application.Decision]; duplicate {
				return ErrBadSnapshot
			}
			approvalDecisions[application.Decision] = struct{}{}
			if application.Decision > maxApprovalDecision {
				maxApprovalDecision = application.Decision
			}
		case ApplicationRejected, ApplicationWithdrawn:
			if application.Decision == 0 || application.Decision > payload.CloseDecision {
				return ErrBadSnapshot
			}
			if _, duplicate := closeDecisions[application.Decision]; duplicate {
				return ErrBadSnapshot
			}
			closeDecisions[application.Decision] = struct{}{}
			if application.Decision > maxCloseDecision {
				maxCloseDecision = application.Decision
			}
		}
		if _, duplicate := applications[application.ApplicationID]; duplicate {
			return ErrBadSnapshot
		}
		guild := guilds[application.GuildID]
		if guild == nil {
			guild = &guildState{id: application.GuildID}
			guilds[application.GuildID] = guild
		}
		guild.records++
		applications[application.ApplicationID] = &applicationRecord{
			application: application,
			order:       application.Sequence,
			guild:       guild,
		}
	}
	if len(applications) > payload.Config.MaxApplications {
		return ErrBadSnapshot
	}

	var members []Application
	if payload.Members == nil {
		for _, record := range applications {
			if record.application.Status == ApplicationApproved {
				members = append(members, record.application)
			}
		}
	} else {
		members = append([]Application(nil), payload.Members...)
	}

	memberIDs := make(map[string]struct{}, len(members))
	players := make(map[string]string, len(members))
	for _, member := range members {
		if member.ApplicationID == "" || member.GuildID == "" || member.PlayerID == "" || member.Status != ApplicationApproved {
			return ErrBadSnapshot
		}
		if member.Sequence == 0 || member.Generation == 0 || member.Generation > payload.Generation {
			return ErrBadSnapshot
		}
		if member.Decision == 0 || member.Decision > payload.Decision {
			return ErrBadSnapshot
		}
		if _, duplicate := memberIDs[member.ApplicationID]; duplicate {
			return ErrBadSnapshot
		}
		memberIDs[member.ApplicationID] = struct{}{}
		if record, ok := applications[member.ApplicationID]; ok {
			if record.application.Status != ApplicationApproved ||
				record.application.GuildID != member.GuildID ||
				record.application.PlayerID != member.PlayerID ||
				record.application.Sequence != member.Sequence ||
				record.application.Decision != member.Decision ||
				record.application.Generation != member.Generation {
				return ErrBadSnapshot
			}
		} else {
			if _, duplicate := sequences[member.Sequence]; duplicate {
				return ErrBadSnapshot
			}
			sequences[member.Sequence] = struct{}{}
			if member.Sequence > maxSequence {
				maxSequence = member.Sequence
			}
			if _, duplicate := approvalDecisions[member.Decision]; duplicate {
				return ErrBadSnapshot
			}
			approvalDecisions[member.Decision] = struct{}{}
			if member.Decision > maxApprovalDecision {
				maxApprovalDecision = member.Decision
			}
		}
		if _, duplicate := players[member.PlayerID]; duplicate {
			return ErrBadSnapshot
		}
		players[member.PlayerID] = member.GuildID
	}
	for applicationID, record := range applications {
		if record.application.Status == ApplicationApproved {
			if _, ok := memberIDs[applicationID]; !ok {
				return ErrBadSnapshot
			}
		}
	}

	pendingApplications := make([]Application, 0)
	for _, record := range applications {
		if record.application.Status == ApplicationPending {
			pendingApplications = append(pendingApplications, record.application)
		}
	}
	sort.Slice(pendingApplications, func(i, j int) bool {
		return pendingApplications[i].Sequence < pendingApplications[j].Sequence
	})

	pendingPairs := make(map[playerGuildKey]string, len(pendingApplications))
	pendingTotal := 0
	pendingPerGuild := make(map[string]int, len(guilds))
	for _, application := range pendingApplications {
		if _, busy := players[application.PlayerID]; busy {
			return ErrBadSnapshot
		}
		key := playerGuildKey{playerID: application.PlayerID, guildID: application.GuildID}
		if _, duplicate := pendingPairs[key]; duplicate {
			return ErrBadSnapshot
		}
		pendingPairs[key] = application.ApplicationID
		guild := guilds[application.GuildID]
		if guild == nil {
			return ErrBadSnapshot
		}
		applications[application.ApplicationID].pending = guild.pending.push(application.ApplicationID, application.Sequence)
		pendingTotal++
		pendingPerGuild[application.GuildID]++
	}
	if pendingTotal > payload.Config.MaxPending {
		return ErrBadSnapshot
	}
	for _, count := range pendingPerGuild {
		if count > payload.Config.MaxGuildQueue {
			return ErrBadSnapshot
		}
	}

	sort.Slice(members, func(i, j int) bool {
		return members[i].Decision < members[j].Decision
	})
	membersPerGuild := make(map[string]int, len(guilds))
	for _, member := range members {
		guild := guilds[member.GuildID]
		if guild == nil {
			guild = &guildState{id: member.GuildID}
			guilds[member.GuildID] = guild
		}
		node := guild.members.push(member)
		if record, ok := applications[member.ApplicationID]; ok {
			record.member = node
		}
		membersPerGuild[member.GuildID]++
	}
	for _, count := range membersPerGuild {
		if count > payload.Config.MaxSeats {
			return ErrBadSnapshot
		}
	}

	terminal := make([]string, 0)
	if payload.Terminal != nil {
		seen := make(map[string]struct{}, len(payload.Terminal))
		for _, applicationID := range payload.Terminal {
			record, ok := applications[applicationID]
			if !ok || record.application.Status == ApplicationPending {
				return ErrBadSnapshot
			}
			if _, duplicate := seen[applicationID]; duplicate {
				return ErrBadSnapshot
			}
			seen[applicationID] = struct{}{}
			terminal = append(terminal, applicationID)
		}
		for applicationID, record := range applications {
			if record.application.Status != ApplicationPending {
				if _, ok := seen[applicationID]; !ok {
					return ErrBadSnapshot
				}
			}
		}
	} else {
		terminalApplications := make([]Application, 0, len(applications))
		for _, record := range applications {
			if record.application.Status != ApplicationPending {
				terminalApplications = append(terminalApplications, record.application)
			}
		}
		sort.Slice(terminalApplications, func(i, j int) bool {
			if terminalApplications[i].Decision == terminalApplications[j].Decision {
				return terminalApplications[i].Sequence < terminalApplications[j].Sequence
			}
			return terminalApplications[i].Decision < terminalApplications[j].Decision
		})
		for _, application := range terminalApplications {
			terminal = append(terminal, application.ApplicationID)
		}
	}

	if payload.Sequence < maxSequence || payload.Decision < maxApprovalDecision || payload.CloseDecision < maxCloseDecision {
		return ErrBadSnapshot
	}

	rejected := 0
	withdrawn := 0
	for _, record := range applications {
		switch record.application.Status {
		case ApplicationRejected:
			rejected++
		case ApplicationWithdrawn:
			withdrawn++
		}
	}
	stats := payload.Stats
	if stats.Records != len(applications) ||
		stats.Pending != pendingTotal ||
		stats.Approved != len(members) ||
		stats.Rejected != rejected ||
		stats.Withdrawn != withdrawn ||
		stats.Guilds != len(guilds) ||
		stats.Generation != payload.Generation {
		return ErrBadSnapshot
	}
	if stats.AppliedTotal < int64(len(applications)) ||
		stats.ApprovedTotal < int64(len(members)) ||
		stats.RejectedTotal < int64(rejected) ||
		stats.WithdrawnTotal < int64(withdrawn) ||
		stats.PrunedTotal < 0 {
		return ErrBadSnapshot
	}

	stats.Records = len(applications)
	stats.Pending = pendingTotal
	stats.Approved = len(members)
	stats.Rejected = rejected
	stats.Withdrawn = withdrawn
	stats.Guilds = len(guilds)
	stats.Generation = payload.Generation

	q.cfg = payload.Config
	q.generation = payload.Generation
	q.sequence = payload.Sequence
	q.decision = payload.Decision
	q.closeDecision = payload.CloseDecision
	q.applications = applications
	q.guilds = guilds
	q.playerGuild = players
	q.pendingPairs = pendingPairs
	q.terminal = terminal
	q.terminalHead = 0
	q.lastPrune = payload.LastPrune
	q.stats = stats
	return nil
}

func validApplicationStatus(status string) bool {
	switch status {
	case ApplicationPending, ApplicationApproved, ApplicationRejected, ApplicationWithdrawn:
		return true
	default:
		return false
	}
}

const queueSnapshotVersion = 1

// queueSnapshotPayload is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the queue slices, member index or prune
// cursor directly.
type queueSnapshotPayload struct {
	Version       int
	Config        QueueConfig
	Generation    uint64
	Sequence      uint64
	Decision      uint64
	CloseDecision uint64
	Applications  []Application
	Members       []Application
	Terminal      []string
	LastPrune     PruneReport
	Stats         QueueStats
}

// validQueueConfig reports whether the bounds are usable.
func validQueueConfig(cfg QueueConfig) bool {
	return cfg.MaxApplications > 0 &&
		cfg.MaxPending > 0 &&
		cfg.MaxGuildQueue > 0 &&
		cfg.MaxGuildQueue <= cfg.MaxPending &&
		cfg.MaxSeats > 0 &&
		cfg.MaxBatch > 0 &&
		cfg.TerminalKeep >= 0 &&
		cfg.PruneBudget > 0
}

// marshalQueueSnapshot encodes a snapshot.
func marshalQueueSnapshot(payload queueSnapshotPayload) ([]byte, error) {
	return json.Marshal(payload)
}
