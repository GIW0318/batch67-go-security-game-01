package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"sort"
	"strconv"
	"sync"
)

// Errors reported by the credential epoch gate.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrAccountUnknown     = errors.New("account is not enrolled")
	ErrAccountExists      = errors.New("account already exists")
	ErrAccountLimit       = errors.New("account capacity reached")
	ErrCredentialMismatch = errors.New("credential does not match")
	ErrCredentialExpired  = errors.New("credential generation has expired")
	ErrCredentialReuse    = errors.New("credential generation was already used")
	ErrTicketUnknown      = errors.New("change ticket is not known")
	ErrTicketStale        = errors.New("change ticket is no longer usable")
	ErrTicketLimit        = errors.New("pending change capacity reached")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Account states kept by the epoch gate.
const (
	CredentialActive  = "active"
	CredentialRetired = "retired"
)

// Verification reasons reported for one credential check.
const (
	CredentialAccepted = "accepted"
	CredentialExpired  = "expired"
	CredentialWrong    = "mismatch"
)

// CredentialConfig bounds one epoch gate. HistoryDepth is how many credential
// generations the gate retains for reuse checks, MaxAccounts how many active
// accounts it may hold, PendingCap how many two-phase changes may wait at once,
// ExpireBudget how many pending tickets one expire pass may inspect and
// ReclaimBudget how many retired records one reclaim pass may inspect.
type CredentialConfig struct {
	HistoryDepth  int
	MaxAccounts   int
	PendingCap    int
	ExpireBudget  int
	ReclaimBudget int
}

// CredentialAccount is the visible state of one enrolled account.
type CredentialAccount struct {
	AccountID     string
	State         string
	Generation    uint64 // current credential generation
	Verifications int64
	Changes       int64
}

// VerifyQuery is one credential check.
type VerifyQuery struct {
	AccountID  string
	Password   string
	Generation uint64
}

// VerifyVerdict is the outcome of one credential check. Generation is what the
// caller asked for and Current is the generation the account holds now.
type VerifyVerdict struct {
	AccountID  string
	Generation uint64
	Current    uint64
	Accepted   bool
	Reason     string
}

// CredentialChange is the outcome of one accepted credential replacement.
type CredentialChange struct {
	AccountID string
	Previous  uint64
	Current   uint64
}

// ChangeTicket is one open two-phase credential change. BaseGeneration is the
// account generation the ticket was opened against.
type ChangeTicket struct {
	TicketID       string
	AccountID      string
	BaseGeneration uint64
	Serial         uint64
}

// CredentialExpiry is the outcome of one bounded expire pass over pending
// tickets.
type CredentialExpiry struct {
	Examined   int // pending tickets inspected in this pass
	Expired    int // tickets dropped because their base generation is behind
	BudgetLeft int
	Generation uint64
}

// CredentialReclaim is the outcome of one bounded reclaim pass over retired
// records.
type CredentialReclaim struct {
	Examined   int
	Removed    int
	BudgetLeft int
	Generation uint64
}

// CredentialAudit is a consistency read of the gate.
type CredentialAudit struct {
	Accounts   int // records held, active and retired
	Active     int
	Retired    int
	Pending    int
	Orphans    int
	Agree      bool
	Generation uint64
}

// CredentialStats counts the activity of one epoch gate.
type CredentialStats struct {
	Accounts      int // records held, active and retired
	Active        int
	Retired       int
	Pending       int
	Enrollments   int64
	Verifications int64
	Changes       int64
	Expiries      int64
	Reclaims      int64
	Rejections    int64
	Generation    uint64
}

type credentialFact struct {
	generation uint64
	password   string
}

type accountRecord struct {
	id            string
	active        bool
	generation    uint64
	verifications int64
	changes       int64
	credentials   []credentialFact
	passwordIndex map[string]uint64
	retiredSerial uint64
	retiredPrev   *accountRecord
	retiredNext   *accountRecord
	ticketHead    *changeTicket
	ticketTail    *changeTicket
}

type changeTicket struct {
	id             string
	accountID      string
	baseGeneration uint64
	serial         uint64
	globalPrev     *changeTicket
	globalNext     *changeTicket
	accountPrev    *changeTicket
	accountNext    *changeTicket
}

// CredentialGate arbitrates account enrollment, credential generations,
// verification, two-phase changes and the retired-record ledger that
// maintenance passes share.
type CredentialGate struct {
	cfg CredentialConfig

	mu           sync.Mutex
	generation   uint64
	stats        CredentialStats
	accounts     map[string]*accountRecord
	activeCount  int
	pending      map[string]*changeTicket
	pendingHead  *changeTicket
	pendingTail  *changeTicket
	expireCursor *changeTicket
	ticketSeq    uint64
	retiredHead  *accountRecord
	retiredTail  *accountRecord
	retireSeq    uint64
}

// NewCredentialGate builds an empty gate with the given bounds. The gate starts
// at generation 1 with no accounts and no pending changes.
func NewCredentialGate(cfg CredentialConfig) *CredentialGate {
	return &CredentialGate{
		cfg:        cfg,
		generation: 1,
		stats:      CredentialStats{Generation: 1},
		accounts:   make(map[string]*accountRecord),
		pending:    make(map[string]*changeTicket),
	}
}

// Config returns the bounds the gate was built with.
func (g *CredentialGate) Config() CredentialConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// Generation reports the current gate generation.
func (g *CredentialGate) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// Stats returns the counters of the gate.
func (g *CredentialGate) Stats() CredentialStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// AccountCount reports how many active accounts the gate holds.
func (g *CredentialGate) AccountCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.activeCount
}

// PendingChanges reports how many two-phase changes are waiting.
func (g *CredentialGate) PendingChanges() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.pending)
}

// ResidentBytes reports the resident size of the account table.
func (g *CredentialGate) ResidentBytes() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.residentBytesLocked()
}

// Account reports one account, including retired records that have not been
// reclaimed yet.
func (g *CredentialGate) Account(accountID string) (CredentialAccount, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	account, ok := g.accounts[accountID]
	if !ok {
		return CredentialAccount{}, false
	}
	return visibleAccount(account), true
}

// Accounts reports every active account in ascending identifier order. Retired
// records are not listed.
func (g *CredentialGate) Accounts() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	ids := make([]string, 0, g.activeCount)
	for id, account := range g.accounts {
		if account.active {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// History reports the credential generations retained for one account in
// ascending order, including the current generation. Retired accounts report
// their retained generations until they are reclaimed.
func (g *CredentialGate) History(accountID string) []uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	account, ok := g.accounts[accountID]
	if !ok {
		return nil
	}
	history := make([]uint64, len(account.credentials))
	for i, credential := range account.credentials {
		history[i] = credential.generation
	}
	return history
}

// Enroll registers one account with its first credential generation. The
// identifier and the credential must not be empty, the identifier must not
// already be held by an active or retired record, and the number of active
// accounts must stay below MaxAccounts. A successful enrollment advances the
// gate generation and reports the new account at generation 1 in the active
// state.
func (g *CredentialGate) Enroll(accountID, password string) (CredentialAccount, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if accountID == "" || password == "" {
		g.rejectLocked()
		return CredentialAccount{}, ErrInvalidArgument
	}
	if _, exists := g.accounts[accountID]; exists {
		g.rejectLocked()
		return CredentialAccount{}, ErrAccountExists
	}
	if g.activeCount >= g.cfg.MaxAccounts {
		g.rejectLocked()
		return CredentialAccount{}, ErrAccountLimit
	}

	account := &accountRecord{
		id:          accountID,
		active:      true,
		generation:  1,
		credentials: []credentialFact{{generation: 1, password: password}},
	}
	g.accounts[accountID] = account
	g.activeCount++
	g.stats.Accounts++
	g.stats.Active++
	g.stats.Enrollments++
	g.advanceLocked()
	return visibleAccount(account), nil
}

// Verify checks one credential against the account. The supplied generation must
// equal the account's current generation; a check made against a generation that
// has already been replaced is reported as expired. Only the current credential
// generation authenticates: a credential that matches a retained older
// generation is reported as expired, and a credential that matches nothing is
// reported as a mismatch. An accepted check advances no generation. Empty
// identifiers or credentials are rejected as invalid, and an unknown or retired
// account is rejected as unknown.
func (g *CredentialGate) Verify(accountID, password string, generation uint64) (VerifyVerdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.verifyLocked(accountID, password, generation)
}

// VerifyBatch checks every query in order and stops at the first rejected
// query, returning the verdicts produced so far together with that error.
func (g *CredentialGate) VerifyBatch(queries []VerifyQuery) ([]VerifyVerdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	verdicts := make([]VerifyVerdict, 0, len(queries))
	for _, query := range queries {
		verdict, err := g.verifyLocked(query.AccountID, query.Password, query.Generation)
		if err != nil {
			return verdicts, err
		}
		verdicts = append(verdicts, verdict)
	}
	return verdicts, nil
}

// ChangePassword replaces the credential of one account in one step. The
// identifier must exist and be active, the current credential must match, the
// new credential must not be empty and must not equal any retained generation.
// An accepted change advances the account generation and the gate generation,
// retains the previous generation up to HistoryDepth and reports both
// generations. Empty identifiers or credentials are rejected as invalid, and an
// unknown or retired account is rejected as unknown.
func (g *CredentialGate) ChangePassword(accountID, currentPassword, newPassword string) (CredentialChange, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if accountID == "" || currentPassword == "" || newPassword == "" {
		g.rejectLocked()
		return CredentialChange{}, ErrInvalidArgument
	}
	account, ok := g.accounts[accountID]
	if !ok || !account.active {
		g.rejectLocked()
		return CredentialChange{}, ErrAccountUnknown
	}
	current := account.credentials[len(account.credentials)-1]
	if current.password != currentPassword {
		for _, credential := range account.credentials[:len(account.credentials)-1] {
			if credential.password == currentPassword {
				g.rejectLocked()
				return CredentialChange{}, ErrCredentialExpired
			}
		}
		g.rejectLocked()
		return CredentialChange{}, ErrCredentialMismatch
	}
	if credentialWasUsed(account, newPassword) {
		g.rejectLocked()
		return CredentialChange{}, ErrCredentialReuse
	}
	return g.applyChangeLocked(account, newPassword), nil
}

// BeginChange opens one two-phase credential change for an account and records
// the account generation it was opened against. The account must exist and be
// active, and the number of pending changes must stay below PendingCap. More
// than one ticket may be open for the same account. An empty or unknown
// identifier is rejected.
func (g *CredentialGate) BeginChange(accountID string) (ChangeTicket, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if accountID == "" {
		g.rejectLocked()
		return ChangeTicket{}, ErrInvalidArgument
	}
	account, ok := g.accounts[accountID]
	if !ok || !account.active {
		g.rejectLocked()
		return ChangeTicket{}, ErrAccountUnknown
	}
	if len(g.pending) >= g.cfg.PendingCap {
		g.rejectLocked()
		return ChangeTicket{}, ErrTicketLimit
	}

	g.ticketSeq++
	ticket := &changeTicket{
		id:             "ticket-" + strconv.FormatUint(g.ticketSeq, 10),
		accountID:      accountID,
		baseGeneration: account.generation,
		serial:         g.ticketSeq,
	}
	g.pending[ticket.id] = ticket
	if g.pendingTail == nil {
		g.pendingHead = ticket
		g.pendingTail = ticket
	} else {
		ticket.globalPrev = g.pendingTail
		g.pendingTail.globalNext = ticket
		g.pendingTail = ticket
	}
	if account.ticketTail == nil {
		account.ticketHead = ticket
		account.ticketTail = ticket
	} else {
		ticket.accountPrev = account.ticketTail
		account.ticketTail.accountNext = ticket
		account.ticketTail = ticket
	}
	g.stats.Pending++
	return ChangeTicket{
		TicketID:       ticket.id,
		AccountID:      ticket.accountID,
		BaseGeneration: ticket.baseGeneration,
		Serial:         ticket.serial,
	}, nil
}

// CommitChange applies one open ticket. The ticket must still be open and its
// base generation must equal the account's current generation; a ticket opened
// against a generation that has since moved on, a ticket that was already
// committed or aborted, and a replayed ticket are all rejected. The new
// credential must not be empty and must not equal any retained generation. An
// empty ticket identifier is rejected as invalid. An accepted commit advances
// the account generation and the gate generation.
func (g *CredentialGate) CommitChange(ticketID, newPassword string) (CredentialChange, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if ticketID == "" || newPassword == "" {
		g.rejectLocked()
		return CredentialChange{}, ErrInvalidArgument
	}
	ticket, ok := g.pending[ticketID]
	if !ok {
		g.rejectLocked()
		if g.ticketWasClosedLocked(ticketID) {
			return CredentialChange{}, ErrTicketStale
		}
		return CredentialChange{}, ErrTicketUnknown
	}
	account, ok := g.accounts[ticket.accountID]
	if !ok || !account.active || ticket.baseGeneration != account.generation {
		g.rejectLocked()
		return CredentialChange{}, ErrTicketStale
	}
	if credentialWasUsed(account, newPassword) {
		g.rejectLocked()
		return CredentialChange{}, ErrCredentialReuse
	}

	change := g.applyChangeLocked(account, newPassword)
	g.closeTicketLocked(ticket)
	return change, nil
}

// AbortChange closes one open ticket without touching the account. Closing an
// empty, unknown or already closed ticket is rejected.
func (g *CredentialGate) AbortChange(ticketID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if ticketID == "" {
		g.rejectLocked()
		return ErrInvalidArgument
	}
	ticket, ok := g.pending[ticketID]
	if !ok {
		g.rejectLocked()
		if g.ticketWasClosedLocked(ticketID) {
			return ErrTicketStale
		}
		return ErrTicketUnknown
	}
	g.closeTicketLocked(ticket)
	return nil
}

// Retire moves one active account to the retired state, drops its open tickets
// and releases its active slot immediately. The record stays visible, including
// its retained generations, until a reclaim pass removes it. An unknown or
// already retired account is rejected.
func (g *CredentialGate) Retire(accountID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if accountID == "" {
		g.rejectLocked()
		return ErrInvalidArgument
	}
	account, ok := g.accounts[accountID]
	if !ok || !account.active {
		g.rejectLocked()
		return ErrAccountUnknown
	}

	account.active = false
	g.activeCount--
	g.stats.Active--
	g.stats.Retired++
	for account.ticketHead != nil {
		g.closeTicketLocked(account.ticketHead)
	}
	g.retireSeq++
	account.retiredSerial = g.retireSeq
	account.retiredPrev = g.retiredTail
	account.retiredNext = nil
	if g.retiredTail == nil {
		g.retiredHead = account
	} else {
		g.retiredTail.retiredNext = account
	}
	g.retiredTail = account
	return nil
}

// Expire inspects at most ExpireBudget pending tickets, oldest serial first, and
// drops the ones whose base generation is behind the account's current
// generation. A pass that drops nothing leaves the generation unchanged.
func (g *CredentialGate) Expire() (CredentialExpiry, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	budget := g.cfg.ExpireBudget
	if budget < 0 {
		budget = 0
	}
	inspect := len(g.pending)
	if inspect > budget {
		inspect = budget
	}
	examined := 0
	expired := 0
	cursor := g.expireCursor
	if cursor == nil {
		cursor = g.pendingHead
	}
	for i := 0; i < inspect; i++ {
		if cursor == nil {
			break
		}
		ticket := cursor
		next := ticket.globalNext
		examined++
		account, ok := g.accounts[ticket.accountID]
		if !ok || !account.active || ticket.baseGeneration != account.generation {
			g.closeTicketLocked(ticket)
			expired++
		}
		if next == nil {
			cursor = g.pendingHead
		} else {
			cursor = next
		}
		g.expireCursor = cursor
	}
	budgetLeft := budget - examined
	if budgetLeft < 0 {
		budgetLeft = 0
	}
	if expired > 0 {
		g.stats.Expiries++
		g.advanceLocked()
	}
	return CredentialExpiry{
		Examined:   examined,
		Expired:    expired,
		BudgetLeft: budgetLeft,
		Generation: g.generation,
	}, nil
}

// Reclaim inspects at most ReclaimBudget retired records and removes them from
// the table. Active accounts are preserved. A pass that removes nothing leaves
// the generation unchanged.
func (g *CredentialGate) Reclaim() (CredentialReclaim, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	budget := g.cfg.ReclaimBudget
	if budget < 0 {
		budget = 0
	}
	examined := 0
	removed := 0
	for examined < budget && g.retiredHead != nil {
		account := g.retiredHead
		g.retiredHead = account.retiredNext
		if g.retiredHead == nil {
			g.retiredTail = nil
		} else {
			g.retiredHead.retiredPrev = nil
		}
		account.retiredPrev = nil
		account.retiredNext = nil
		delete(g.accounts, account.id)
		g.stats.Accounts--
		g.stats.Retired--
		examined++
		removed++
	}
	budgetLeft := budget - examined
	if budgetLeft < 0 {
		budgetLeft = 0
	}
	if removed > 0 {
		g.stats.Reclaims++
		g.advanceLocked()
	}
	return CredentialReclaim{
		Examined:   examined,
		Removed:    removed,
		BudgetLeft: budgetLeft,
		Generation: g.generation,
	}, nil
}

// Audit reports whether the active count, the retired records and the pending
// tickets agree with each other. Orphans counts tickets whose account is
// missing or retired.
func (g *CredentialGate) Audit() (CredentialAudit, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	active := 0
	retired := 0
	agree := true
	for id, account := range g.accounts {
		if id == "" || id != account.id || account.generation == 0 {
			agree = false
		}
		if len(account.credentials) == 0 {
			agree = false
		} else {
			if account.credentials[len(account.credentials)-1].generation != account.generation {
				agree = false
			}
			for i, credential := range account.credentials {
				if credential.password == "" || credential.generation == 0 {
					agree = false
				}
				if i > 0 && credential.generation <= account.credentials[i-1].generation {
					agree = false
				}
			}
			if len(account.credentials) > g.cfg.HistoryDepth {
				agree = false
			}
		}
		if account.active {
			active++
			if account.retiredSerial != 0 {
				agree = false
			}
		} else {
			retired++
			if account.retiredSerial == 0 {
				agree = false
			}
		}
	}
	orphans := 0
	for _, ticket := range g.pending {
		account, ok := g.accounts[ticket.accountID]
		if !ok || !account.active {
			orphans++
			agree = false
			continue
		}
		if ticket.baseGeneration > account.generation {
			agree = false
		}
	}
	listCount := 0
	for ticket := g.pendingHead; ticket != nil; ticket = ticket.globalNext {
		listCount++
		if listCount > len(g.pending)+1 {
			agree = false
			break
		}
	}
	if listCount != len(g.pending) {
		agree = false
	}
	retiredCount := 0
	for account := g.retiredHead; account != nil; account = account.retiredNext {
		retiredCount++
		if retiredCount > retired+1 {
			agree = false
			break
		}
	}
	if retiredCount != retired {
		agree = false
	}
	if g.activeCount != active || g.stats.Accounts != len(g.accounts) ||
		g.stats.Active != active || g.stats.Retired != retired ||
		g.stats.Pending != len(g.pending) || g.stats.Generation != g.generation {
		agree = false
	}
	return CredentialAudit{
		Accounts:   len(g.accounts),
		Active:     active,
		Retired:    retired,
		Pending:    len(g.pending),
		Orphans:    orphans,
		Agree:      agree,
		Generation: g.generation,
	}, nil
}

// Configure replaces the bounds without touching accounts, generations or
// pending tickets. Every bound must be positive, HistoryDepth must be at least
// one, and the new bounds must be able to hold the accounts and pending tickets
// already present. A successful configuration advances the generation.
func (g *CredentialGate) Configure(cfg CredentialConfig) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if cfg.HistoryDepth <= 0 || cfg.MaxAccounts <= 0 || cfg.PendingCap <= 0 ||
		cfg.ExpireBudget <= 0 || cfg.ReclaimBudget <= 0 ||
		cfg.MaxAccounts < g.activeCount || cfg.PendingCap < len(g.pending) {
		g.rejectLocked()
		return ErrInvalidArgument
	}
	g.cfg = cfg
	for _, account := range g.accounts {
		g.trimCredentialsLocked(account)
	}
	g.advanceLocked()
	return nil
}

// Snapshot exports the gate as opaque bytes.
func (g *CredentialGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.snapshotLocked(), nil
}

// Restore replaces the whole gate state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (g *CredentialGate) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg = restored.cfg
	g.generation = restored.generation
	g.stats = restored.stats
	g.accounts = restored.accounts
	g.activeCount = restored.activeCount
	g.pending = restored.pending
	g.pendingHead = restored.pendingHead
	g.pendingTail = restored.pendingTail
	g.expireCursor = restored.expireCursor
	g.ticketSeq = restored.ticketSeq
	g.retiredHead = restored.retiredHead
	g.retiredTail = restored.retiredTail
	g.retireSeq = restored.retireSeq
	return nil
}

func visibleAccount(account *accountRecord) CredentialAccount {
	state := CredentialRetired
	if account.active {
		state = CredentialActive
	}
	return CredentialAccount{
		AccountID:     account.id,
		State:         state,
		Generation:    account.generation,
		Verifications: account.verifications,
		Changes:       account.changes,
	}
}

func (g *CredentialGate) rejectLocked() {
	g.stats.Rejections++
}

func (g *CredentialGate) advanceLocked() {
	g.generation++
	g.stats.Generation = g.generation
}

func credentialWasUsed(account *accountRecord, password string) bool {
	if account.passwordIndex != nil {
		_, used := account.passwordIndex[password]
		return used
	}
	for _, credential := range account.credentials {
		if credential.password == password {
			return true
		}
	}
	return false
}

func credentialIndex(credentials []credentialFact) map[string]uint64 {
	index := make(map[string]uint64, len(credentials))
	for _, credential := range credentials {
		index[credential.password] = credential.generation
	}
	return index
}

func (g *CredentialGate) trimCredentialsLocked(account *accountRecord) {
	depth := g.cfg.HistoryDepth
	if depth < 1 {
		depth = 1
	}
	if len(account.credentials) <= depth {
		needIndex := depth > 4 && len(account.credentials) > 4
		if needIndex && account.passwordIndex == nil {
			account.passwordIndex = credentialIndex(account.credentials)
		}
		if !needIndex {
			account.passwordIndex = nil
		}
		return
	}
	drop := len(account.credentials) - depth
	if account.passwordIndex != nil {
		for _, credential := range account.credentials[:drop] {
			delete(account.passwordIndex, credential.password)
		}
	}
	copy(account.credentials, account.credentials[drop:])
	for i := depth; i < len(account.credentials); i++ {
		account.credentials[i] = credentialFact{}
	}
	account.credentials = account.credentials[:depth]
	if depth > 4 && account.passwordIndex == nil {
		account.passwordIndex = credentialIndex(account.credentials)
	}
	if depth <= 4 {
		account.passwordIndex = nil
	}
}

func (g *CredentialGate) applyChangeLocked(account *accountRecord, password string) CredentialChange {
	previous := account.generation
	account.generation++
	account.credentials = append(account.credentials, credentialFact{
		generation: account.generation,
		password:   password,
	})
	if account.passwordIndex != nil {
		account.passwordIndex[password] = account.generation
	}
	g.trimCredentialsLocked(account)
	account.changes++
	g.stats.Changes++
	g.advanceLocked()
	return CredentialChange{
		AccountID: account.id,
		Previous:  previous,
		Current:   account.generation,
	}
}

func (g *CredentialGate) verifyLocked(accountID, password string, generation uint64) (VerifyVerdict, error) {
	if accountID == "" || password == "" {
		g.rejectLocked()
		return VerifyVerdict{}, ErrInvalidArgument
	}
	account, ok := g.accounts[accountID]
	if !ok || !account.active {
		g.rejectLocked()
		return VerifyVerdict{}, ErrAccountUnknown
	}

	verdict := VerifyVerdict{
		AccountID:  accountID,
		Generation: generation,
		Current:    account.generation,
	}
	if generation != account.generation {
		verdict.Reason = CredentialExpired
		g.rejectLocked()
		return verdict, ErrCredentialExpired
	}
	current := account.credentials[len(account.credentials)-1]
	if password == current.password {
		verdict.Accepted = true
		verdict.Reason = CredentialAccepted
		account.verifications++
		g.stats.Verifications++
		return verdict, nil
	}
	if account.passwordIndex != nil {
		if _, used := account.passwordIndex[password]; used {
			verdict.Reason = CredentialExpired
			g.rejectLocked()
			return verdict, ErrCredentialExpired
		}
	} else {
		for _, credential := range account.credentials[:len(account.credentials)-1] {
			if password == credential.password {
				verdict.Reason = CredentialExpired
				g.rejectLocked()
				return verdict, ErrCredentialExpired
			}
		}
	}
	verdict.Reason = CredentialWrong
	g.rejectLocked()
	return verdict, ErrCredentialMismatch
}

func (g *CredentialGate) ticketWasClosedLocked(ticketID string) bool {
	const prefix = "ticket-"
	if len(ticketID) <= len(prefix) || ticketID[:len(prefix)] != prefix {
		return false
	}
	serial, err := strconv.ParseUint(ticketID[len(prefix):], 10, 64)
	return err == nil && serial > 0 && serial <= g.ticketSeq
}

func (g *CredentialGate) closeTicketLocked(ticket *changeTicket) {
	next := ticket.globalNext
	if ticket.globalPrev == nil {
		g.pendingHead = next
	} else {
		ticket.globalPrev.globalNext = next
	}
	if next == nil {
		g.pendingTail = ticket.globalPrev
	} else {
		next.globalPrev = ticket.globalPrev
	}

	account := g.accounts[ticket.accountID]
	if account != nil {
		if ticket.accountPrev == nil {
			account.ticketHead = ticket.accountNext
		} else {
			ticket.accountPrev.accountNext = ticket.accountNext
		}
		if ticket.accountNext == nil {
			account.ticketTail = ticket.accountPrev
		} else {
			ticket.accountNext.accountPrev = ticket.accountPrev
		}
	}
	delete(g.pending, ticket.id)
	g.stats.Pending--
	if g.expireCursor == ticket {
		g.expireCursor = next
		if g.expireCursor == nil {
			g.expireCursor = g.pendingHead
		}
	}
	ticket.globalPrev = nil
	ticket.globalNext = nil
	ticket.accountPrev = nil
	ticket.accountNext = nil
}

const (
	accountMapEntryBytes = 48
	accountRecordBytes   = 112
	credentialFactBytes  = 32
	ticketMapEntryBytes  = 48
	ticketRecordBytes    = 96
	passwordIndexBytes   = 64
)

func (g *CredentialGate) residentBytesLocked() int {
	total := 0
	for id, account := range g.accounts {
		total += accountMapEntryBytes + accountRecordBytes + len(id)
		total += len(account.credentials) * credentialFactBytes
		for _, credential := range account.credentials {
			total += len(credential.password)
		}
		total += len(account.passwordIndex) * passwordIndexBytes
	}
	for id, ticket := range g.pending {
		total += ticketMapEntryBytes + ticketRecordBytes + len(id) + len(ticket.accountID)
	}
	return total
}

var snapshotMagic = [8]byte{'C', 'E', 'P', 'E', 'P', 'O', 'C', 'H'}

const (
	snapshotPrefixBytes = 12
	snapshotDigestBytes = 32
)

func (g *CredentialGate) snapshotLocked() []byte {
	payload := make([]byte, 0, 128+len(g.accounts)*160+len(g.pending)*80)
	appendUint64 := func(value uint64) {
		payload = binary.LittleEndian.AppendUint64(payload, value)
	}
	appendUint32 := func(value uint32) {
		payload = binary.LittleEndian.AppendUint32(payload, value)
	}
	appendString := func(value string) {
		appendUint32(uint32(len(value)))
		payload = append(payload, value...)
	}

	appendUint64(uint64(g.cfg.HistoryDepth))
	appendUint64(uint64(g.cfg.MaxAccounts))
	appendUint64(uint64(g.cfg.PendingCap))
	appendUint64(uint64(g.cfg.ExpireBudget))
	appendUint64(uint64(g.cfg.ReclaimBudget))
	appendUint64(g.generation)
	appendUint64(g.ticketSeq)
	appendUint64(g.retireSeq)
	cursorSerial := uint64(0)
	if g.expireCursor != nil {
		cursorSerial = g.expireCursor.serial
	}
	appendUint64(cursorSerial)
	appendUint64(uint64(g.stats.Accounts))
	appendUint64(uint64(g.stats.Active))
	appendUint64(uint64(g.stats.Retired))
	appendUint64(uint64(g.stats.Pending))
	appendUint64(uint64(g.stats.Enrollments))
	appendUint64(uint64(g.stats.Verifications))
	appendUint64(uint64(g.stats.Changes))
	appendUint64(uint64(g.stats.Expiries))
	appendUint64(uint64(g.stats.Reclaims))
	appendUint64(uint64(g.stats.Rejections))
	appendUint64(g.stats.Generation)

	accountIDs := make([]string, 0, len(g.accounts))
	for id := range g.accounts {
		accountIDs = append(accountIDs, id)
	}
	sort.Strings(accountIDs)
	appendUint32(uint32(len(accountIDs)))
	for _, id := range accountIDs {
		account := g.accounts[id]
		appendString(account.id)
		if account.active {
			payload = append(payload, 1)
		} else {
			payload = append(payload, 0)
		}
		appendUint64(account.generation)
		appendUint64(uint64(account.verifications))
		appendUint64(uint64(account.changes))
		appendUint64(account.retiredSerial)
		appendUint32(uint32(len(account.credentials)))
		for _, credential := range account.credentials {
			appendUint64(credential.generation)
			appendString(credential.password)
		}
	}

	tickets := make([]*changeTicket, 0, len(g.pending))
	for _, ticket := range g.pending {
		tickets = append(tickets, ticket)
	}
	sort.Slice(tickets, func(i, j int) bool { return tickets[i].serial < tickets[j].serial })
	appendUint32(uint32(len(tickets)))
	for _, ticket := range tickets {
		appendString(ticket.id)
		appendString(ticket.accountID)
		appendUint64(ticket.baseGeneration)
		appendUint64(ticket.serial)
	}

	digest := sha256.Sum256(payload)
	data := make([]byte, 0, snapshotPrefixBytes+len(payload)+snapshotDigestBytes)
	data = append(data, snapshotMagic[:]...)
	data = binary.LittleEndian.AppendUint32(data, uint32(len(payload)))
	data = append(data, payload...)
	data = append(data, digest[:]...)
	return data
}

type snapshotCursor struct {
	data []byte
	pos  int
}

func (c *snapshotCursor) remaining() int {
	return len(c.data) - c.pos
}

func (c *snapshotCursor) bytes(count int) ([]byte, error) {
	if count < 0 || count > c.remaining() {
		return nil, ErrBadSnapshot
	}
	value := c.data[c.pos : c.pos+count]
	c.pos += count
	return value, nil
}

func (c *snapshotCursor) uint8() (uint8, error) {
	value, err := c.bytes(1)
	if err != nil {
		return 0, err
	}
	return value[0], nil
}

func (c *snapshotCursor) uint32() (uint32, error) {
	value, err := c.bytes(4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(value), nil
}

func (c *snapshotCursor) uint64() (uint64, error) {
	value, err := c.bytes(8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(value), nil
}

func (c *snapshotCursor) int64() (int64, error) {
	value, err := c.uint64()
	if err != nil {
		return 0, err
	}
	return int64(value), nil
}

func (c *snapshotCursor) string() (string, error) {
	length, err := c.uint32()
	if err != nil {
		return "", err
	}
	if uint64(length) > uint64(c.remaining()) {
		return "", ErrBadSnapshot
	}
	value, err := c.bytes(int(length))
	if err != nil {
		return "", err
	}
	return string(value), nil
}

func decodeSnapshot(data []byte) (*CredentialGate, error) {
	if len(data) < snapshotPrefixBytes+snapshotDigestBytes {
		return nil, ErrBadSnapshot
	}
	if !bytes.Equal(data[:len(snapshotMagic)], snapshotMagic[:]) {
		return nil, ErrBadSnapshot
	}
	payloadLength := int(binary.LittleEndian.Uint32(data[len(snapshotMagic):snapshotPrefixBytes]))
	if payloadLength < 0 || len(data) != snapshotPrefixBytes+payloadLength+snapshotDigestBytes {
		return nil, ErrBadSnapshot
	}
	payload := data[snapshotPrefixBytes : snapshotPrefixBytes+payloadLength]
	digest := sha256.Sum256(payload)
	if !bytes.Equal(data[snapshotPrefixBytes+payloadLength:], digest[:]) {
		return nil, ErrBadSnapshot
	}

	cursor := &snapshotCursor{data: payload}
	g := &CredentialGate{
		accounts: make(map[string]*accountRecord),
		pending:  make(map[string]*changeTicket),
	}
	readConfigInt := func() (int, error) {
		value, err := cursor.uint64()
		if err != nil {
			return 0, err
		}
		if value > uint64(maxInt()) {
			return 0, ErrBadSnapshot
		}
		return int(value), nil
	}
	readCount := func() (int, error) {
		value, err := cursor.int64()
		if err != nil || value < 0 || value > int64(maxInt()) {
			return 0, ErrBadSnapshot
		}
		return int(value), nil
	}

	var err error
	if g.cfg.HistoryDepth, err = readConfigInt(); err != nil {
		return nil, err
	}
	if g.cfg.MaxAccounts, err = readConfigInt(); err != nil {
		return nil, err
	}
	if g.cfg.PendingCap, err = readConfigInt(); err != nil {
		return nil, err
	}
	if g.cfg.ExpireBudget, err = readConfigInt(); err != nil {
		return nil, err
	}
	if g.cfg.ReclaimBudget, err = readConfigInt(); err != nil {
		return nil, err
	}
	if g.generation, err = cursor.uint64(); err != nil {
		return nil, err
	}
	if g.ticketSeq, err = cursor.uint64(); err != nil {
		return nil, err
	}
	if g.retireSeq, err = cursor.uint64(); err != nil {
		return nil, err
	}
	cursorSerial, err := cursor.uint64()
	if err != nil {
		return nil, err
	}
	if g.stats.Accounts, err = readCount(); err != nil {
		return nil, err
	}
	if g.stats.Active, err = readCount(); err != nil {
		return nil, err
	}
	if g.stats.Retired, err = readCount(); err != nil {
		return nil, err
	}
	if g.stats.Pending, err = readCount(); err != nil {
		return nil, err
	}
	if g.stats.Enrollments, err = cursor.int64(); err != nil || g.stats.Enrollments < 0 {
		return nil, ErrBadSnapshot
	}
	if g.stats.Verifications, err = cursor.int64(); err != nil || g.stats.Verifications < 0 {
		return nil, ErrBadSnapshot
	}
	if g.stats.Changes, err = cursor.int64(); err != nil || g.stats.Changes < 0 {
		return nil, ErrBadSnapshot
	}
	if g.stats.Expiries, err = cursor.int64(); err != nil || g.stats.Expiries < 0 {
		return nil, ErrBadSnapshot
	}
	if g.stats.Reclaims, err = cursor.int64(); err != nil || g.stats.Reclaims < 0 {
		return nil, ErrBadSnapshot
	}
	if g.stats.Rejections, err = cursor.int64(); err != nil || g.stats.Rejections < 0 {
		return nil, ErrBadSnapshot
	}
	if g.stats.Generation, err = cursor.uint64(); err != nil {
		return nil, err
	}

	accountCount, err := cursor.uint32()
	if err != nil || uint64(accountCount) > uint64(cursor.remaining()) {
		return nil, ErrBadSnapshot
	}
	for i := uint32(0); i < accountCount; i++ {
		account := &accountRecord{}
		if account.id, err = cursor.string(); err != nil {
			return nil, err
		}
		active, err := cursor.uint8()
		if err != nil || active > 1 {
			return nil, ErrBadSnapshot
		}
		account.active = active == 1
		if account.generation, err = cursor.uint64(); err != nil {
			return nil, err
		}
		if account.verifications, err = cursor.int64(); err != nil || account.verifications < 0 {
			return nil, ErrBadSnapshot
		}
		if account.changes, err = cursor.int64(); err != nil || account.changes < 0 {
			return nil, ErrBadSnapshot
		}
		if account.retiredSerial, err = cursor.uint64(); err != nil {
			return nil, err
		}
		historyCount, err := cursor.uint32()
		if err != nil || uint64(historyCount) > uint64(cursor.remaining()) {
			return nil, ErrBadSnapshot
		}
		account.credentials = make([]credentialFact, int(historyCount))
		for j := range account.credentials {
			if account.credentials[j].generation, err = cursor.uint64(); err != nil {
				return nil, err
			}
			if account.credentials[j].password, err = cursor.string(); err != nil {
				return nil, err
			}
		}
		if _, exists := g.accounts[account.id]; exists {
			return nil, ErrBadSnapshot
		}
		g.accounts[account.id] = account
	}

	pendingCount, err := cursor.uint32()
	if err != nil || uint64(pendingCount) > uint64(cursor.remaining()) {
		return nil, ErrBadSnapshot
	}
	for i := uint32(0); i < pendingCount; i++ {
		ticket := &changeTicket{}
		if ticket.id, err = cursor.string(); err != nil {
			return nil, err
		}
		if ticket.accountID, err = cursor.string(); err != nil {
			return nil, err
		}
		if ticket.baseGeneration, err = cursor.uint64(); err != nil {
			return nil, err
		}
		if ticket.serial, err = cursor.uint64(); err != nil {
			return nil, err
		}
		if _, exists := g.pending[ticket.id]; exists {
			return nil, ErrBadSnapshot
		}
		g.pending[ticket.id] = ticket
	}

	if cursor.remaining() != 0 {
		return nil, ErrBadSnapshot
	}
	if err := g.validateSnapshotState(cursorSerial); err != nil {
		return nil, err
	}
	g.linkSnapshotState(cursorSerial)
	return g, nil
}

func maxInt() int {
	return int(^uint(0) >> 1)
}

func (g *CredentialGate) validateSnapshotState(cursorSerial uint64) error {
	if g.cfg.HistoryDepth <= 0 || g.cfg.MaxAccounts <= 0 || g.cfg.PendingCap <= 0 ||
		g.cfg.ExpireBudget <= 0 || g.cfg.ReclaimBudget <= 0 || g.generation == 0 ||
		g.stats.Generation != g.generation || g.stats.Accounts != len(g.accounts) ||
		g.stats.Active+g.stats.Retired != g.stats.Accounts ||
		g.stats.Pending != len(g.pending) || g.stats.Active < 0 || g.stats.Retired < 0 ||
		g.stats.Pending < 0 {
		return ErrBadSnapshot
	}

	activeCount := 0
	serials := make(map[uint64]struct{}, len(g.pending))
	retiredSerials := make(map[uint64]struct{}, g.stats.Retired)
	for id, account := range g.accounts {
		if id == "" || account.id != id || account.generation == 0 || len(account.credentials) == 0 ||
			len(account.credentials) > g.cfg.HistoryDepth || account.verifications < 0 || account.changes < 0 {
			return ErrBadSnapshot
		}
		if account.credentials[len(account.credentials)-1].generation != account.generation {
			return ErrBadSnapshot
		}
		for i, credential := range account.credentials {
			if credential.password == "" || credential.generation == 0 ||
				(i > 0 && credential.generation <= account.credentials[i-1].generation) {
				return ErrBadSnapshot
			}
		}
		if account.active {
			activeCount++
			if account.retiredSerial != 0 {
				return ErrBadSnapshot
			}
		} else {
			if account.retiredSerial == 0 || account.retiredSerial > g.retireSeq {
				return ErrBadSnapshot
			}
			if _, exists := retiredSerials[account.retiredSerial]; exists {
				return ErrBadSnapshot
			}
			retiredSerials[account.retiredSerial] = struct{}{}
		}
	}
	if activeCount != g.stats.Active || activeCount > g.cfg.MaxAccounts {
		return ErrBadSnapshot
	}
	if len(g.pending) > g.cfg.PendingCap {
		return ErrBadSnapshot
	}
	for id, ticket := range g.pending {
		if id == "" || ticket.id != id || ticket.accountID == "" || ticket.serial == 0 ||
			ticket.serial > g.ticketSeq || ticket.baseGeneration == 0 {
			return ErrBadSnapshot
		}
		account, ok := g.accounts[ticket.accountID]
		if !ok || !account.active || ticket.baseGeneration > account.generation {
			return ErrBadSnapshot
		}
		if _, exists := serials[ticket.serial]; exists {
			return ErrBadSnapshot
		}
		serials[ticket.serial] = struct{}{}
	}
	if cursorSerial != 0 {
		if _, exists := serials[cursorSerial]; !exists {
			return ErrBadSnapshot
		}
	} else if len(g.pending) != 0 && g.expireCursor != nil {
		return ErrBadSnapshot
	}
	g.activeCount = activeCount
	return nil
}

func (g *CredentialGate) linkSnapshotState(cursorSerial uint64) {
	accountRecords := make([]*accountRecord, 0, len(g.accounts))
	for _, account := range g.accounts {
		account.ticketHead = nil
		account.ticketTail = nil
		account.retiredPrev = nil
		account.retiredNext = nil
		accountRecords = append(accountRecords, account)
	}
	sort.Slice(accountRecords, func(i, j int) bool {
		return accountRecords[i].retiredSerial < accountRecords[j].retiredSerial
	})
	for _, account := range accountRecords {
		g.trimCredentialsLocked(account)
		if account.active {
			continue
		}
		account.retiredPrev = g.retiredTail
		if g.retiredTail == nil {
			g.retiredHead = account
		} else {
			g.retiredTail.retiredNext = account
		}
		g.retiredTail = account
	}

	tickets := make([]*changeTicket, 0, len(g.pending))
	for _, ticket := range g.pending {
		ticket.globalPrev = nil
		ticket.globalNext = nil
		ticket.accountPrev = nil
		ticket.accountNext = nil
		tickets = append(tickets, ticket)
	}
	sort.Slice(tickets, func(i, j int) bool { return tickets[i].serial < tickets[j].serial })
	for _, ticket := range tickets {
		if g.pendingTail == nil {
			g.pendingHead = ticket
		} else {
			ticket.globalPrev = g.pendingTail
			g.pendingTail.globalNext = ticket
		}
		g.pendingTail = ticket
		account := g.accounts[ticket.accountID]
		if account.ticketTail == nil {
			account.ticketHead = ticket
		} else {
			ticket.accountPrev = account.ticketTail
			account.ticketTail.accountNext = ticket
		}
		account.ticketTail = ticket
	}
	if cursorSerial != 0 {
		for _, ticket := range tickets {
			if ticket.serial == cursorSerial {
				g.expireCursor = ticket
				break
			}
		}
	}
}
