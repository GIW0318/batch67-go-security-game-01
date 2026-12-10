package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"sync"
)

// Errors reported by the ticket store.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrUserUnknown        = errors.New("user is not registered")
	ErrSessionUnknown     = errors.New("terminal session is not live")
	ErrSessionActive      = errors.New("terminal session is already live")
	ErrTicketUnknown      = errors.New("ticket is not known")
	ErrTicketExpired      = errors.New("ticket has expired")
	ErrTicketCrossSession = errors.New("ticket belongs to another session")
	ErrTicketRevoked      = errors.New("ticket has been revoked")
	ErrTicketLimit        = errors.New("per-user ticket limit reached")
	ErrTicketCap          = errors.New("ticket capacity reached")
	ErrGroupDenied        = errors.New("group is not held by the user")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Session and ticket states kept by the store.
const (
	SessionActive = "active"
	SessionClosed = "closed"
	TicketLive    = "live"
	TicketRevoked = "revoked"
	TicketExpired = "expired"
)

// Verification reasons reported for one ticket check.
const (
	TicketAccepted      = "accepted"
	TicketCrossSession  = "cross-session"
	TicketExpiredReason = "expired"
	TicketGroupDenied   = "group-denied"
	TicketRevokedReason = "revoked"
)

// TicketConfig bounds one store. TicketTTL is how many rounds a ticket stays
// usable, MaxTickets how many live tickets may exist, PerUserCap how many live
// tickets one user may hold and SweepBudget how many live tickets one sweep may
// inspect.
type TicketConfig struct {
	TicketTTL   int
	MaxTickets  int
	PerUserCap  int
	SweepBudget int
}

// UserRecord is the visible state of one registered user.
type UserRecord struct {
	UserID     string
	Groups     []string
	Generation uint64
}

// SessionRecord is one terminal login session. Generation is the membership
// generation of the user at login time.
type SessionRecord struct {
	SessionID  string
	UserID     string
	Terminal   string
	State      string
	Generation uint64
}

// TicketRecord is one timestamp ticket. IssuedRound and ExpiresRound are round
// numbers kept by the store, and Uses counts renewals.
type TicketRecord struct {
	TicketID     string
	UserID       string
	SessionID    string
	Terminal     string
	State        string
	IssuedRound  uint64
	ExpiresRound uint64
	Uses         int64
}

// TicketReceipt is the outcome of one issue or renewal.
type TicketReceipt struct {
	TicketID     string
	UserID       string
	SessionID    string
	ExpiresRound uint64
}

// TicketVerdict is the outcome of one ticket check.
type TicketVerdict struct {
	TicketID  string
	UserID    string
	SessionID string
	Group     string
	Reason    string
	Accepted  bool
	Round     uint64
}

// TicketSweep is the outcome of one bounded sweep over live tickets.
type TicketSweep struct {
	Round      uint64
	Examined   int
	Expired    int
	BudgetLeft int
	Generation uint64
}

// TicketAudit is a consistency read of the store.
type TicketAudit struct {
	Users      int
	Sessions   int
	Tickets    int
	Orphans    int
	Agree      bool
	Generation uint64
	Round      uint64
}

// TicketStats counts the activity of one store.
type TicketStats struct {
	Users        int
	Sessions     int
	Tickets      int // live tickets
	Issues       int64
	Checks       int64
	Accepted     int64
	Expired      int64
	CrossSession int64
	Denied       int64
	Revoked      int64
	GroupChanges int64
	Renewals     int64
	Sweeps       int64
	Generation   uint64
	Round        uint64
}

// RoundReport is the outcome of advancing the logical round counter.
type RoundReport struct {
	Round      uint64
	Generation uint64
}

// TicketStore arbitrates terminal sessions, group membership, timestamp tickets
// and the round counter that expiry, renewal and sweeping share.
type TicketStore struct {
	cfg TicketConfig

	mu         sync.Mutex
	generation uint64
	round      uint64
	stats      TicketStats

	users              map[string]*userState
	sessions           map[string]*sessionState
	sessionByTerminal  map[sessionKey]string
	liveSessionsByUser map[string]map[string]struct{}

	tickets           map[string]*ticketState
	liveTicketsByUser map[string]map[string]struct{}
	sweepActive       *ticketHeap
	sweepDeferred     *ticketHeap
	sweepSeq          uint64

	nextSessionID uint64
	nextTicketID  uint64
}

type sessionKey struct {
	userID   string
	terminal string
}

type userState struct {
	record   UserRecord
	groupSet map[string]struct{}
}

type sessionState struct {
	record SessionRecord
}

type ticketState struct {
	record    TicketRecord
	lastSwept uint64
	heap      *ticketHeap
	heapIndex int
}

type ticketHeap struct {
	items []*ticketState
}

func (h ticketHeap) less(i, j int) bool {
	left, right := h.items[i], h.items[j]
	if left.record.ExpiresRound != right.record.ExpiresRound {
		return left.record.ExpiresRound < right.record.ExpiresRound
	}
	if left.lastSwept != right.lastSwept {
		return left.lastSwept < right.lastSwept
	}
	return left.record.TicketID < right.record.TicketID
}

func (h *ticketHeap) swap(i, j int) {
	h.items[i], h.items[j] = h.items[j], h.items[i]
	h.items[i].heapIndex = i
	h.items[j].heapIndex = j
}

func (h *ticketHeap) up(index int) {
	for index > 0 {
		parent := (index - 1) / 2
		if !h.less(index, parent) {
			break
		}
		h.swap(index, parent)
		index = parent
	}
}

func (h *ticketHeap) down(index int) {
	size := len(h.items)
	for {
		left := index*2 + 1
		if left >= size {
			break
		}
		smallest := left
		right := left + 1
		if right < size && h.less(right, left) {
			smallest = right
		}
		if !h.less(smallest, index) {
			break
		}
		h.swap(index, smallest)
		index = smallest
	}
}

func (h *ticketHeap) push(ticket *ticketState) {
	ticket.heap = h
	ticket.heapIndex = len(h.items)
	h.items = append(h.items, ticket)
	h.up(ticket.heapIndex)
}

func (h *ticketHeap) remove(index int) {
	size := len(h.items)
	if index < 0 || index >= size {
		return
	}
	last := size - 1
	if index != last {
		h.swap(index, last)
	}
	removed := h.items[last]
	removed.heap = nil
	removed.heapIndex = -1
	h.items = h.items[:last]
	if index != last {
		moved := h.items[index]
		h.down(index)
		h.up(moved.heapIndex)
	}
}

func (h *ticketHeap) popRoot() *ticketState {
	if len(h.items) == 0 {
		return nil
	}
	root := h.items[0]
	h.remove(0)
	return root
}

func (h *ticketHeap) fix(ticket *ticketState) {
	index := ticket.heapIndex
	if index < 0 || index >= len(h.items) {
		return
	}
	h.down(index)
	h.up(ticket.heapIndex)
}

// NewTicketStore builds an empty store with the given bounds. It starts at
// generation 1 and round 0 with no users, sessions or tickets.
func NewTicketStore(cfg TicketConfig) *TicketStore {
	store := &TicketStore{
		cfg:                cfg,
		generation:         1,
		stats:              TicketStats{Generation: 1},
		users:              make(map[string]*userState),
		sessions:           make(map[string]*sessionState),
		sessionByTerminal:  make(map[sessionKey]string),
		liveSessionsByUser: make(map[string]map[string]struct{}),
		tickets:            make(map[string]*ticketState),
		liveTicketsByUser:  make(map[string]map[string]struct{}),
	}
	store.sweepActive = &ticketHeap{}
	store.sweepDeferred = &ticketHeap{}
	return store
}

func (s *TicketStore) bumpGeneration() {
	s.generation++
	s.stats.Generation = s.generation
}

func (s *TicketStore) nextSessionKey() string {
	s.nextSessionID++
	return "s-" + strconv.FormatUint(s.nextSessionID, 10)
}

func (s *TicketStore) nextTicketKey() string {
	s.nextTicketID++
	return "t-" + strconv.FormatUint(s.nextTicketID, 10)
}

func (s *TicketStore) addLiveSession(userID, sessionID string) {
	byUser := s.liveSessionsByUser[userID]
	if byUser == nil {
		byUser = make(map[string]struct{})
		s.liveSessionsByUser[userID] = byUser
	}
	byUser[sessionID] = struct{}{}
}

func (s *TicketStore) removeLiveSession(userID, sessionID string) {
	byUser := s.liveSessionsByUser[userID]
	if byUser == nil {
		return
	}
	delete(byUser, sessionID)
	if len(byUser) == 0 {
		delete(s.liveSessionsByUser, userID)
	}
}

func (s *TicketStore) addLiveTicket(userID string, ticket *ticketState) {
	s.rotateSweepHeaps()
	byUser := s.liveTicketsByUser[userID]
	if byUser == nil {
		byUser = make(map[string]struct{})
		s.liveTicketsByUser[userID] = byUser
	}
	byUser[ticket.record.TicketID] = struct{}{}
	s.sweepActive.push(ticket)
}

func (s *TicketStore) rotateSweepHeaps() {
	if len(s.sweepActive.items) == 0 && len(s.sweepDeferred.items) > 0 {
		s.sweepActive, s.sweepDeferred = s.sweepDeferred, s.sweepActive
	}
}

func (s *TicketStore) removeLiveTicket(ticket *ticketState) {
	byUser := s.liveTicketsByUser[ticket.record.UserID]
	if byUser != nil {
		delete(byUser, ticket.record.TicketID)
		if len(byUser) == 0 {
			delete(s.liveTicketsByUser, ticket.record.UserID)
		}
	}
	if ticket.heap != nil {
		ticket.heap.remove(ticket.heapIndex)
	}
}

func (s *TicketStore) fixLiveTicket(ticket *ticketState) {
	if ticket.heap != nil {
		ticket.heap.fix(ticket)
	}
}

func (s *TicketStore) liveSessionCount() int {
	total := 0
	for _, byUser := range s.liveSessionsByUser {
		total += len(byUser)
	}
	return total
}

func copyUserRecord(record UserRecord) UserRecord {
	record.Groups = append([]string(nil), record.Groups...)
	return record
}

// Config returns the bounds the store was built with.
func (s *TicketStore) Config() TicketConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Generation reports the current store generation.
func (s *TicketStore) Generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation
}

// Round reports the current logical round.
func (s *TicketStore) Round() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.round
}

// Stats returns the counters of the store.
func (s *TicketStore) Stats() TicketStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// TicketCount reports how many live tickets the store holds.
func (s *TicketStore) TicketCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats.Tickets
}

// SessionCount reports how many live terminal sessions the store holds.
func (s *TicketStore) SessionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats.Sessions
}

// ResidentBytes reports the resident size of the user, session and ticket
// tables.
func (s *TicketStore) ResidentBytes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for userID, user := range s.users {
		total += 192 + len(userID)*2 + len(user.record.Groups)*48
		for _, group := range user.record.Groups {
			total += len(group) * 2
		}
	}
	for sessionID, session := range s.sessions {
		total += 256 + len(sessionID)*2 + len(session.record.UserID)*2 + len(session.record.Terminal)*2
	}
	for ticketID, ticket := range s.tickets {
		total += 320 + len(ticketID)*2 + len(ticket.record.UserID)*2 + len(ticket.record.SessionID)*2 + len(ticket.record.Terminal)*2
	}
	return total
}

// User reports one registered user.
func (s *TicketStore) User(userID string) (UserRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, ok := s.users[userID]
	if !ok {
		return UserRecord{}, false
	}
	return copyUserRecord(user.record), true
}

// Users reports every registered user in ascending identifier order.
func (s *TicketStore) Users() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	users := make([]string, 0, len(s.users))
	for userID := range s.users {
		users = append(users, userID)
	}
	sort.Strings(users)
	return users
}

// Ticket reports one ticket, including revoked and expired records that have
// not been reclaimed yet.
func (s *TicketStore) Ticket(ticketID string) (TicketRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ticket, ok := s.tickets[ticketID]
	if !ok {
		return TicketRecord{}, false
	}
	return ticket.record, true
}

// Tickets reports every live ticket of one user in ascending identifier order.
func (s *TicketStore) Tickets(userID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	byUser := s.liveTicketsByUser[userID]
	tickets := make([]string, 0, len(byUser))
	for ticketID := range byUser {
		tickets = append(tickets, ticketID)
	}
	sort.Strings(tickets)
	return tickets
}

// Session reports one session, including closed sessions.
func (s *TicketStore) Session(sessionID string) (SessionRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[sessionID]
	if !ok {
		return SessionRecord{}, false
	}
	return session.record, true
}

// Sessions reports every live session of one user in ascending identifier
// order.
func (s *TicketStore) Sessions(userID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	byUser := s.liveSessionsByUser[userID]
	sessions := make([]string, 0, len(byUser))
	for sessionID := range byUser {
		sessions = append(sessions, sessionID)
	}
	sort.Strings(sessions)
	return sessions
}

// Groups reports the groups one user holds in ascending order.
func (s *TicketStore) Groups(userID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	user, ok := s.users[userID]
	if !ok {
		return nil
	}
	return append([]string(nil), user.record.Groups...)
}

// SetGroups registers one user or replaces the groups it holds. The identifier
// must not be empty and every group identifier must not be empty. A successful
// call advances the user generation and the store generation, and records the
// change in the counters.
func (s *TicketStore) SetGroups(userID string, groups []string) (UserRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if userID == "" {
		return UserRecord{}, ErrInvalidArgument
	}
	for _, group := range groups {
		if group == "" {
			return UserRecord{}, ErrInvalidArgument
		}
	}

	normalized := make([]string, 0, len(groups))
	seen := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		if _, ok := seen[group]; ok {
			continue
		}
		seen[group] = struct{}{}
		normalized = append(normalized, group)
	}
	sort.Strings(normalized)

	user, ok := s.users[userID]
	if !ok {
		user = &userState{
			record: UserRecord{UserID: userID},
		}
		s.users[userID] = user
	}
	user.record.Groups = append([]string(nil), normalized...)
	user.record.Generation = s.generation
	user.groupSet = seen

	s.stats.Users = len(s.users)
	s.stats.GroupChanges++
	s.bumpGeneration()
	return copyUserRecord(user.record), nil
}

// Login opens one terminal session for one user. The user must be registered,
// the terminal must not be empty and the same user must not already hold a live
// session on that terminal. The new session records the user membership
// generation and advances the store generation.
func (s *TicketStore) Login(userID, terminal string) (SessionRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if userID == "" || terminal == "" {
		return SessionRecord{}, ErrInvalidArgument
	}
	user, ok := s.users[userID]
	if !ok {
		return SessionRecord{}, ErrUserUnknown
	}
	key := sessionKey{userID: userID, terminal: terminal}
	if _, ok := s.sessionByTerminal[key]; ok {
		return SessionRecord{}, ErrSessionActive
	}

	sessionID := s.nextSessionKey()
	record := SessionRecord{
		SessionID:  sessionID,
		UserID:     userID,
		Terminal:   terminal,
		State:      SessionActive,
		Generation: user.record.Generation,
	}
	s.sessions[sessionID] = &sessionState{record: record}
	s.sessionByTerminal[key] = sessionID
	s.addLiveSession(userID, sessionID)
	s.stats.Sessions = s.liveSessionCount()
	s.bumpGeneration()
	return record, nil
}

// Logout closes one live session. Unknown and already closed sessions are
// rejected. A closed session no longer serves ticket checks.
func (s *TicketStore) Logout(sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if sessionID == "" {
		return ErrInvalidArgument
	}
	session, ok := s.sessions[sessionID]
	if !ok || session.record.State != SessionActive {
		return ErrSessionUnknown
	}
	session.record.State = SessionClosed
	key := sessionKey{userID: session.record.UserID, terminal: session.record.Terminal}
	if s.sessionByTerminal[key] == sessionID {
		delete(s.sessionByTerminal, key)
	}
	s.removeLiveSession(session.record.UserID, sessionID)
	s.stats.Sessions = s.liveSessionCount()
	s.bumpGeneration()
	return nil
}

// Issue mints one timestamp ticket for one live session of one user. The
// session must be live and belong to the user, the live ticket count of the
// user must stay below PerUserCap and the live ticket count of the store must
// stay below MaxTickets. The ticket records the round it was issued and the
// round it expires. An unknown user or an unknown session is rejected.
func (s *TicketStore) Issue(userID, sessionID string) (TicketReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if userID == "" || sessionID == "" {
		return TicketReceipt{}, ErrInvalidArgument
	}
	if s.cfg.TicketTTL <= 0 {
		return TicketReceipt{}, ErrInvalidArgument
	}
	if _, ok := s.users[userID]; !ok {
		return TicketReceipt{}, ErrUserUnknown
	}
	session, ok := s.sessions[sessionID]
	if !ok || session.record.State != SessionActive || session.record.UserID != userID {
		return TicketReceipt{}, ErrSessionUnknown
	}
	key := sessionKey{userID: userID, terminal: session.record.Terminal}
	if s.sessionByTerminal[key] != sessionID {
		return TicketReceipt{}, ErrSessionUnknown
	}
	if len(s.liveTicketsByUser[userID]) >= s.cfg.PerUserCap {
		return TicketReceipt{}, ErrTicketLimit
	}
	if s.stats.Tickets >= s.cfg.MaxTickets {
		return TicketReceipt{}, ErrTicketCap
	}

	ticketID := s.nextTicketKey()
	record := TicketRecord{
		TicketID:     ticketID,
		UserID:       userID,
		SessionID:    sessionID,
		Terminal:     session.record.Terminal,
		State:        TicketLive,
		IssuedRound:  s.round,
		ExpiresRound: s.round + uint64(s.cfg.TicketTTL),
	}
	ticket := &ticketState{record: record, heapIndex: -1}
	s.tickets[ticketID] = ticket
	s.addLiveTicket(userID, ticket)
	s.stats.Tickets++
	s.stats.Issues++
	s.bumpGeneration()
	receipt := TicketReceipt{
		TicketID:     ticketID,
		UserID:       userID,
		SessionID:    sessionID,
		ExpiresRound: record.ExpiresRound,
	}
	return receipt, nil
}

// Check decides whether one ticket authorises one group on one terminal. The
// ticket must belong to the user, the terminal must hold a live session and the
// ticket must have been issued for that same session; a ticket from an earlier
// session on the same terminal is rejected as a cross-session reuse. A ticket
// whose age exceeds the configured lifetime is rejected as expired, a revoked
// ticket is rejected, and a group the user no longer holds is denied against the
// user's current membership. Empty identifiers are rejected as invalid, and an
// unknown ticket or a terminal without a live session is rejected as unknown.
func (s *TicketStore) Check(userID, terminal, ticketID, group string) (TicketVerdict, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if userID == "" || terminal == "" || ticketID == "" || group == "" {
		return TicketVerdict{}, ErrInvalidArgument
	}
	ticket, ok := s.tickets[ticketID]
	if !ok {
		return TicketVerdict{}, ErrTicketUnknown
	}
	verdict := TicketVerdict{
		TicketID:  ticket.record.TicketID,
		UserID:    ticket.record.UserID,
		SessionID: ticket.record.SessionID,
		Group:     group,
		Round:     s.round,
	}

	user, ok := s.users[userID]
	if !ok {
		return verdict, ErrUserUnknown
	}
	if ticket.record.UserID != userID {
		return s.denyCrossSession(verdict)
	}

	ticketSession, ok := s.sessions[ticket.record.SessionID]
	if !ok || ticketSession.record.State != SessionActive {
		return s.denyCrossSession(verdict)
	}

	currentSessionID, ok := s.sessionByTerminal[sessionKey{userID: userID, terminal: terminal}]
	if !ok {
		return verdict, ErrSessionUnknown
	}
	if currentSessionID != ticket.record.SessionID {
		return s.denyCrossSession(verdict)
	}

	if ticket.record.State == TicketRevoked {
		verdict.Reason = TicketRevokedReason
		return verdict, ErrTicketRevoked
	}
	if ticket.record.State == TicketExpired {
		s.stats.Checks++
		s.stats.Expired++
		verdict.Reason = TicketExpiredReason
		return verdict, ErrTicketExpired
	}

	if _, held := user.groupSet[group]; !held {
		s.stats.Checks++
		s.stats.Denied++
		verdict.Reason = TicketGroupDenied
		return verdict, ErrGroupDenied
	}
	if s.round >= ticket.record.ExpiresRound {
		s.stats.Checks++
		s.stats.Expired++
		verdict.Reason = TicketExpiredReason
		return verdict, ErrTicketExpired
	}

	verdict.SessionID = currentSessionID
	verdict.Reason = TicketAccepted
	verdict.Accepted = true
	s.stats.Checks++
	s.stats.Accepted++
	return verdict, nil
}

func (s *TicketStore) denyCrossSession(verdict TicketVerdict) (TicketVerdict, error) {
	s.stats.Checks++
	s.stats.CrossSession++
	verdict.Reason = TicketCrossSession
	return verdict, ErrTicketCrossSession
}

// Renew extends one live ticket of the session that is still live on its
// terminal and counts one use. A ticket from an earlier session, an expired
// ticket and an unknown ticket are rejected.
func (s *TicketStore) Renew(ticketID string) (TicketReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if ticketID == "" {
		return TicketReceipt{}, ErrInvalidArgument
	}
	if s.cfg.TicketTTL <= 0 {
		return TicketReceipt{}, ErrInvalidArgument
	}
	ticket, ok := s.tickets[ticketID]
	if !ok {
		return TicketReceipt{}, ErrTicketUnknown
	}

	session, ok := s.sessions[ticket.record.SessionID]
	if !ok || session.record.State != SessionActive {
		return TicketReceipt{}, ErrTicketCrossSession
	}
	key := sessionKey{userID: ticket.record.UserID, terminal: ticket.record.Terminal}
	if s.sessionByTerminal[key] != ticket.record.SessionID || session.record.UserID != ticket.record.UserID {
		return TicketReceipt{}, ErrTicketCrossSession
	}
	if ticket.record.State == TicketRevoked {
		return TicketReceipt{}, ErrTicketRevoked
	}
	if ticket.record.State == TicketExpired || s.round >= ticket.record.ExpiresRound {
		return TicketReceipt{}, ErrTicketExpired
	}

	ticket.record.ExpiresRound = s.round + uint64(s.cfg.TicketTTL)
	ticket.record.Uses++
	s.fixLiveTicket(ticket)
	s.stats.Renewals++
	s.bumpGeneration()
	receipt := TicketReceipt{
		TicketID:     ticket.record.TicketID,
		UserID:       ticket.record.UserID,
		SessionID:    ticket.record.SessionID,
		ExpiresRound: ticket.record.ExpiresRound,
	}
	return receipt, nil
}

// Revoke retires one live ticket. An unknown or already closed ticket is
// rejected.
func (s *TicketStore) Revoke(ticketID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if ticketID == "" {
		return ErrInvalidArgument
	}
	ticket, ok := s.tickets[ticketID]
	if !ok || ticket.record.State != TicketLive {
		return ErrTicketUnknown
	}
	ticket.record.State = TicketRevoked
	s.removeLiveTicket(ticket)
	s.stats.Tickets--
	s.stats.Revoked++
	s.bumpGeneration()
	return nil
}

// RevokeAll retires every live ticket of one user and reports how many were
// retired. An unknown user is rejected.
func (s *TicketStore) RevokeAll(userID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if userID == "" {
		return 0, ErrInvalidArgument
	}
	if _, ok := s.users[userID]; !ok {
		return 0, ErrUserUnknown
	}

	byUser := s.liveTicketsByUser[userID]
	retired := 0
	for ticketID := range byUser {
		ticket := s.tickets[ticketID]
		ticket.record.State = TicketRevoked
		s.removeLiveTicket(ticket)
		s.stats.Tickets--
		s.stats.Revoked++
		retired++
	}
	if retired > 0 {
		s.bumpGeneration()
	}
	return retired, nil
}

// AdvanceRound moves the logical round forward by a positive number of rounds.
// It advances the store generation and reports the new round.
func (s *TicketStore) AdvanceRound(rounds int) (RoundReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if rounds <= 0 {
		return RoundReport{}, ErrInvalidArgument
	}
	s.round += uint64(rounds)
	s.stats.Round = s.round
	s.bumpGeneration()
	return RoundReport{Round: s.round, Generation: s.generation}, nil
}

// Sweep inspects at most SweepBudget live tickets in ascending expiry order and
// expires the ones whose age exceeds the configured lifetime. A pass that
// expires nothing leaves the generation unchanged.
func (s *TicketStore) Sweep() (TicketSweep, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cfg.SweepBudget <= 0 {
		return TicketSweep{}, ErrInvalidArgument
	}
	s.rotateSweepHeaps()
	s.sweepSeq++
	examined := 0
	expired := 0
	for examined < s.cfg.SweepBudget && len(s.sweepActive.items) > 0 {
		ticket := s.sweepActive.popRoot()
		if ticket == nil || ticket.record.State != TicketLive {
			continue
		}
		examined++
		if ticket.record.ExpiresRound <= s.round {
			ticket.record.State = TicketExpired
			s.removeLiveTicket(ticket)
			s.stats.Tickets--
			s.stats.Expired++
			expired++
			continue
		}
		ticket.lastSwept = s.sweepSeq
		s.sweepDeferred.push(ticket)
	}

	s.stats.Sweeps++
	if expired > 0 {
		s.bumpGeneration()
	}
	return TicketSweep{
		Round:      s.round,
		Examined:   examined,
		Expired:    expired,
		BudgetLeft: s.cfg.SweepBudget - examined,
		Generation: s.generation,
	}, nil
}

// Audit reports whether the session table, the live ticket table and the
// counters agree. Orphans counts live tickets whose session is missing or
// closed.
func (s *TicketStore) Audit() (TicketAudit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	liveSessions := s.liveSessionCount()
	liveTickets := 0
	orphans := 0
	for _, byUser := range s.liveTicketsByUser {
		for ticketID := range byUser {
			ticket, ok := s.tickets[ticketID]
			if !ok || ticket.record.State != TicketLive {
				continue
			}
			liveTickets++
			session, ok := s.sessions[ticket.record.SessionID]
			if !ok || session.record.State != SessionActive ||
				session.record.UserID != ticket.record.UserID ||
				session.record.Terminal != ticket.record.Terminal {
				orphans++
			}
		}
	}
	agree := liveSessions == s.stats.Sessions &&
		liveTickets == s.stats.Tickets &&
		len(s.users) == s.stats.Users &&
		orphans == 0 &&
		s.generation == s.stats.Generation &&
		s.round == s.stats.Round
	return TicketAudit{
		Users:      len(s.users),
		Sessions:   liveSessions,
		Tickets:    liveTickets,
		Orphans:    orphans,
		Agree:      agree,
		Generation: s.generation,
		Round:      s.round,
	}, nil
}

// Configure replaces the bounds without touching users, sessions, tickets or
// the current round. Every bound must be positive and the new bounds must be
// able to hold the live tickets and sessions already present. A successful
// configuration advances the generation.
func (s *TicketStore) Configure(cfg TicketConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if cfg.TicketTTL <= 0 || cfg.MaxTickets <= 0 || cfg.PerUserCap <= 0 || cfg.SweepBudget <= 0 {
		return ErrInvalidArgument
	}
	if s.stats.Tickets > cfg.MaxTickets {
		return ErrInvalidArgument
	}
	for _, byUser := range s.liveTicketsByUser {
		if len(byUser) > cfg.PerUserCap {
			return ErrInvalidArgument
		}
	}

	s.cfg = cfg
	s.bumpGeneration()
	return nil
}

// Snapshot exports the store as opaque bytes.
func (s *TicketStore) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	state := snapshotState{
		Config:        s.cfg,
		Generation:    s.generation,
		Round:         s.round,
		Stats:         s.stats,
		NextSessionID: s.nextSessionID,
		NextTicketID:  s.nextTicketID,
		SweepSeq:      s.sweepSeq,
	}

	for _, userID := range sortedUserIDs(s.users) {
		user := s.users[userID]
		state.Users = append(state.Users, snapshotUser{
			UserID:     user.record.UserID,
			Groups:     append([]string(nil), user.record.Groups...),
			Generation: user.record.Generation,
		})
	}
	for _, sessionID := range sortedSessionIDs(s.sessions) {
		state.Sessions = append(state.Sessions, s.sessions[sessionID].record)
	}
	for _, ticketID := range sortedTicketIDs(s.tickets) {
		ticket := s.tickets[ticketID]
		state.Tickets = append(state.Tickets, snapshotTicket{
			Record:    ticket.record,
			LastSwept: ticket.lastSwept,
			Deferred:  ticket.heap == s.sweepDeferred,
		})
	}

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Version: snapshotVersion,
		Digest:  hex.EncodeToString(digest[:]),
		State:   payload,
	}
	return json.Marshal(envelope)
}

// Restore replaces the whole store state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (s *TicketStore) Restore(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Version != snapshotVersion || len(envelope.State) == 0 {
		return ErrBadSnapshot
	}
	digest := sha256.Sum256(envelope.State)
	if envelope.Digest != hex.EncodeToString(digest[:]) {
		return ErrBadSnapshot
	}
	var state snapshotState
	if err := json.Unmarshal(envelope.State, &state); err != nil {
		return ErrBadSnapshot
	}
	if state.Config.TicketTTL <= 0 || state.Config.MaxTickets <= 0 ||
		state.Config.PerUserCap <= 0 || state.Config.SweepBudget <= 0 ||
		state.Generation == 0 {
		return ErrBadSnapshot
	}

	users := make(map[string]*userState, len(state.Users))
	for _, stored := range state.Users {
		if stored.UserID == "" {
			return ErrBadSnapshot
		}
		if _, exists := users[stored.UserID]; exists {
			return ErrBadSnapshot
		}
		groupSet := make(map[string]struct{}, len(stored.Groups))
		for _, group := range stored.Groups {
			if group == "" {
				return ErrBadSnapshot
			}
			if _, exists := groupSet[group]; exists {
				return ErrBadSnapshot
			}
			groupSet[group] = struct{}{}
		}
		users[stored.UserID] = &userState{
			record: UserRecord{
				UserID:     stored.UserID,
				Groups:     append([]string(nil), stored.Groups...),
				Generation: stored.Generation,
			},
			groupSet: groupSet,
		}
	}

	sessions := make(map[string]*sessionState, len(state.Sessions))
	sessionByTerminal := make(map[sessionKey]string)
	liveSessionsByUser := make(map[string]map[string]struct{})
	for _, record := range state.Sessions {
		if record.SessionID == "" || record.UserID == "" || record.Terminal == "" {
			return ErrBadSnapshot
		}
		if record.State != SessionActive && record.State != SessionClosed {
			return ErrBadSnapshot
		}
		if _, exists := users[record.UserID]; !exists {
			return ErrBadSnapshot
		}
		if _, exists := sessions[record.SessionID]; exists {
			return ErrBadSnapshot
		}
		sessions[record.SessionID] = &sessionState{record: record}
		if record.State != SessionActive {
			continue
		}
		key := sessionKey{userID: record.UserID, terminal: record.Terminal}
		if _, exists := sessionByTerminal[key]; exists {
			return ErrBadSnapshot
		}
		sessionByTerminal[key] = record.SessionID
		byUser := liveSessionsByUser[record.UserID]
		if byUser == nil {
			byUser = make(map[string]struct{})
			liveSessionsByUser[record.UserID] = byUser
		}
		byUser[record.SessionID] = struct{}{}
	}

	tickets := make(map[string]*ticketState, len(state.Tickets))
	liveTicketsByUser := make(map[string]map[string]struct{})
	deferredTickets := make(map[string]struct{})
	liveTickets := 0
	for _, stored := range state.Tickets {
		record := stored.Record
		if record.TicketID == "" || record.UserID == "" || record.SessionID == "" || record.Terminal == "" {
			return ErrBadSnapshot
		}
		if record.State != TicketLive && record.State != TicketRevoked && record.State != TicketExpired {
			return ErrBadSnapshot
		}
		if _, exists := users[record.UserID]; !exists {
			return ErrBadSnapshot
		}
		session, exists := sessions[record.SessionID]
		if !exists || session.record.UserID != record.UserID || session.record.Terminal != record.Terminal {
			return ErrBadSnapshot
		}
		if _, exists := tickets[record.TicketID]; exists {
			return ErrBadSnapshot
		}
		ticket := &ticketState{
			record:    record,
			lastSwept: stored.LastSwept,
			heapIndex: -1,
		}
		tickets[record.TicketID] = ticket
		if record.State != TicketLive {
			continue
		}
		if stored.Deferred {
			deferredTickets[record.TicketID] = struct{}{}
		}
		liveTickets++
		byUser := liveTicketsByUser[record.UserID]
		if byUser == nil {
			byUser = make(map[string]struct{})
			liveTicketsByUser[record.UserID] = byUser
		}
		byUser[record.TicketID] = struct{}{}
	}

	liveSessions := 0
	for _, byUser := range liveSessionsByUser {
		liveSessions += len(byUser)
	}
	if state.Stats.Users != len(users) ||
		state.Stats.Sessions != liveSessions ||
		state.Stats.Tickets != liveTickets ||
		state.Stats.Generation != state.Generation ||
		state.Stats.Round != state.Round {
		return ErrBadSnapshot
	}
	if liveTickets > state.Config.MaxTickets {
		return ErrBadSnapshot
	}
	for _, byUser := range liveTicketsByUser {
		if len(byUser) > state.Config.PerUserCap {
			return ErrBadSnapshot
		}
	}

	activeHeap := &ticketHeap{items: make([]*ticketState, 0, liveTickets)}
	deferredHeap := &ticketHeap{items: make([]*ticketState, 0, liveTickets)}
	for _, ticketID := range sortedTicketIDs(tickets) {
		ticket := tickets[ticketID]
		if ticket.record.State == TicketLive {
			if _, deferred := deferredTickets[ticketID]; deferred {
				deferredHeap.push(ticket)
			} else {
				activeHeap.push(ticket)
			}
		}
	}

	s.cfg = state.Config
	s.generation = state.Generation
	s.round = state.Round
	s.stats = state.Stats
	s.users = users
	s.sessions = sessions
	s.sessionByTerminal = sessionByTerminal
	s.liveSessionsByUser = liveSessionsByUser
	s.tickets = tickets
	s.liveTicketsByUser = liveTicketsByUser
	s.sweepActive = activeHeap
	s.sweepDeferred = deferredHeap
	s.sweepSeq = state.SweepSeq
	s.nextSessionID = state.NextSessionID
	s.nextTicketID = state.NextTicketID
	return nil
}

const snapshotVersion = 1

type snapshotEnvelope struct {
	Version int             `json:"version"`
	Digest  string          `json:"digest"`
	State   json.RawMessage `json:"state"`
}

type snapshotState struct {
	Config        TicketConfig `json:"config"`
	Generation    uint64       `json:"generation"`
	Round         uint64       `json:"round"`
	Stats         TicketStats  `json:"stats"`
	NextSessionID uint64       `json:"nextSessionId"`
	NextTicketID  uint64       `json:"nextTicketId"`
	SweepSeq      uint64       `json:"sweepSeq"`
	Users         []snapshotUser
	Sessions      []SessionRecord
	Tickets       []snapshotTicket
}

type snapshotUser struct {
	UserID     string
	Groups     []string
	Generation uint64
}

type snapshotTicket struct {
	Record    TicketRecord
	LastSwept uint64
	Deferred  bool
}

func sortedUserIDs(users map[string]*userState) []string {
	ids := make([]string, 0, len(users))
	for id := range users {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func sortedSessionIDs(sessions map[string]*sessionState) []string {
	ids := make([]string, 0, len(sessions))
	for id := range sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func sortedTicketIDs(tickets map[string]*ticketState) []string {
	ids := make([]string, 0, len(tickets))
	for id := range tickets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
