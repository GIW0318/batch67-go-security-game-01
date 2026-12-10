package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// Errors reported by the guild bank audit ledger.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrGuildMissing       = errors.New("guild not found")
	ErrGuildLimit         = errors.New("guild budget reached")
	ErrMemberExists       = errors.New("member already registered")
	ErrMemberMissing      = errors.New("member not found")
	ErrMemberLimit        = errors.New("member budget reached")
	ErrTransactionExists  = errors.New("transaction already recorded")
	ErrTransactionMissing = errors.New("transaction not found")
	ErrTransactionLimit   = errors.New("transaction budget reached")
	ErrAlreadyAudited     = errors.New("transaction already audited")
	ErrBatchBudget        = errors.New("audit batch exceeds the configured limit")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Transaction kinds and audit states kept by the ledger.
const (
	KindDeposit  = "deposit"
	KindWithdraw = "withdraw"
	StatePending = "pending"
	StateClean   = "clean"
	StateFlagged = "flagged"
)

// Config bounds one guild bank audit ledger.
type Config struct {
	// MaxGuilds caps the guilds with at least one member.
	MaxGuilds int
	// MaxMembers caps the registered members.
	MaxMembers int
	// MaxTransactions caps the live transaction records.
	MaxTransactions int
	// MaxAuditBatch caps the requests accepted by one audited batch.
	MaxAuditBatch int
	// SweepBudget caps the pending transactions one sweep may inspect.
	SweepBudget int
	// CompactBudget caps the audited transactions one compaction pass may remove.
	CompactBudget int
}

// Member is the externally visible state of one guild member. Sequence is the
// registration sequence.
type Member struct {
	MemberID     string
	GuildID      string
	Transactions int
	Audits       int
	Flagged      int
	Sequence     uint64
}

// Transaction is the externally visible state of one bank transaction.
// Sequence is the recording sequence and AuditSequence is the audit sequence
// once the transaction is audited.
type Transaction struct {
	TxID          string
	MemberID      string
	GuildID       string
	Kind          string
	Amount        int64
	State         string
	Sequence      uint64
	AuditSequence uint64
}

// AuditRecord is one immutable audit of one transaction. Sequence is the audit
// sequence and AuditOrder is the position in the audit ledger.
type AuditRecord struct {
	TxID       string
	MemberID   string
	GuildID    string
	Kind       string
	Amount     int64
	Flagged    bool
	Sequence   uint64
	AuditOrder uint64
}

// AuditRequest asks to audit one transaction with one verdict.
type AuditRequest struct {
	TxID    string
	Flagged bool
}

// AuditReceipt is the outcome of one accepted audit.
type AuditReceipt struct {
	TxID       string
	MemberID   string
	GuildID    string
	Flagged    bool
	Amount     int64
	Sequence   uint64
	AuditOrder uint64
}

// BatchAuditReport counts what one accepted audit batch did.
type BatchAuditReport struct {
	Applied int
	Clean   int
	Flagged int
	Amount  int64
}

// SweepReport is the outcome of one bounded sweep over a guild.
type SweepReport struct {
	GuildID    string
	Examined   int
	Audited    int
	Flagged    int
	Pending    int
	BudgetLeft int
	Generation uint64
}

// CompactionReport is the outcome of one compaction pass.
type CompactionReport struct {
	Removed    int
	Remaining  int
	Generation uint64
}

// AuditStats counts the activity of one guild bank audit ledger.
type AuditStats struct {
	Guilds        int
	Members       int
	Transactions  int
	Pending       int
	Audited       int
	Flagged       int
	AuditsTotal   int64
	FlaggedTotal  int64
	AmountAudited int64
	Rejected      int64
	Reclaimed     int64
	Generation    uint64
	Sequence      uint64
}

// guildState is the internal roll-up of one guild. Member and transaction order
// and the pending cursor stay inside the ledger.
type guildState struct {
	guildID       string
	members       []string
	transactions  []string
	pendingHead   string
	pendingTail   string
	pendingCount  int
	audits        []string
	auditCount    int
	flagCount     int
	auditedAmount int64
}

// memberState is one member plus the member-local transaction and audit order.
type memberState struct {
	info         Member
	transactions []string
	audits       []string
}

// transactionState is one transaction plus its audit markers.
type transactionState struct {
	tx          Transaction
	audited     bool
	flagged     bool
	removed     bool
	auditOrder  uint64
	pending     bool
	pendingPrev string
	pendingNext string
}

// auditState is one immutable audit record.
type auditState struct {
	record AuditRecord
}

// GuildBankAudit couples the transaction ledger with the audit ledger over one
// shared sequence, member and transaction budgets and generation.
type GuildBankAudit struct {
	cfg Config

	mu         sync.Mutex
	generation uint64
	sequence   uint64
	auditOrder uint64

	guilds     map[string]*guildState
	guildOrder []string

	members     map[string]*memberState
	memberOrder []string

	transactions map[string]*transactionState
	txOrder      []string

	audits      map[string]*auditState
	auditLedger []string

	compactCursor int
	lastCompact   CompactionReport
	stats         AuditStats
}

// NewGuildBankAudit builds an empty ledger with the given bounds. The ledger
// starts at generation 1 and sequence 0.
func NewGuildBankAudit(cfg Config) *GuildBankAudit {
	return &GuildBankAudit{
		cfg:          cfg,
		generation:   1,
		guilds:       make(map[string]*guildState),
		members:      make(map[string]*memberState),
		transactions: make(map[string]*transactionState),
		audits:       make(map[string]*auditState),
		stats:        AuditStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (b *GuildBankAudit) Config() Config {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// Configure replaces the bounds and advances the generation while keeping every
// guild, member, transaction and audit record. Invalid bounds are rejected
// unchanged.
func (b *GuildBankAudit) Configure(cfg Config) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !validGuildBankConfig(cfg) {
		return ErrInvalidArgument
	}
	b.cfg = cfg
	b.generation++
	b.stats.Generation = b.generation
	return nil
}

// Generation reports the current configuration generation.
func (b *GuildBankAudit) Generation() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation
}

// Sequence reports the latest accepted event sequence.
func (b *GuildBankAudit) Sequence() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sequence
}

// RegisterMember registers one member in one guild, creating the guild when it
// is new. The identifiers must be set, the member must be new and both the guild
// and member budgets must have room. Registration advances the sequence.
func (b *GuildBankAudit) RegisterMember(memberID, guildID string) (Member, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if memberID == "" || guildID == "" {
		return Member{}, b.reject(ErrInvalidArgument)
	}
	if _, exists := b.members[memberID]; exists {
		return Member{}, b.reject(ErrMemberExists)
	}

	guild, exists := b.guilds[guildID]
	if !exists && len(b.guilds) >= b.cfg.MaxGuilds {
		return Member{}, b.reject(ErrGuildLimit)
	}
	if len(b.members) >= b.cfg.MaxMembers {
		return Member{}, b.reject(ErrMemberLimit)
	}
	if !exists {
		guild = &guildState{guildID: guildID}
		b.guilds[guildID] = guild
		b.guildOrder = append(b.guildOrder, guildID)
		b.stats.Guilds++
	}

	sequence := b.nextSequence()
	member := &memberState{info: Member{
		MemberID: memberID,
		GuildID:  guildID,
		Sequence: sequence,
	}}
	b.members[memberID] = member
	b.memberOrder = append(b.memberOrder, memberID)
	guild.members = append(guild.members, memberID)
	b.stats.Members++
	return member.info, nil
}

// Member reports one registered member.
func (b *GuildBankAudit) Member(memberID string) (Member, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	member, ok := b.members[memberID]
	if !ok {
		return Member{}, false
	}
	return member.info, true
}

// GuildMembers reports every member of one guild in registration order.
func (b *GuildBankAudit) GuildMembers(guildID string) []Member {
	b.mu.Lock()
	defer b.mu.Unlock()
	guild, ok := b.guilds[guildID]
	if !ok {
		return nil
	}
	members := make([]Member, 0, len(guild.members))
	for _, memberID := range guild.members {
		if member, exists := b.members[memberID]; exists {
			members = append(members, member.info)
		}
	}
	return members
}

// MemberCount reports how many members one guild holds.
func (b *GuildBankAudit) MemberCount(guildID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	guild, ok := b.guilds[guildID]
	if !ok {
		return 0
	}
	return len(guild.members)
}

// GuildCount reports how many guilds hold at least one member.
func (b *GuildBankAudit) GuildCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.guilds)
}

// Guilds reports the guild identifiers in registration order.
func (b *GuildBankAudit) Guilds() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.guildOrder...)
}

// RecordTransaction appends one pending bank transaction. The identifier must
// be new and set, the member must exist, the kind must be a deposit or a
// withdrawal, the amount must be positive and the transaction budget must have
// room. Recording advances the sequence.
func (b *GuildBankAudit) RecordTransaction(txID, memberID, kind string, amount int64) (Transaction, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if txID == "" || memberID == "" || (kind != KindDeposit && kind != KindWithdraw) || amount <= 0 {
		return Transaction{}, b.reject(ErrInvalidArgument)
	}
	member, ok := b.members[memberID]
	if !ok {
		return Transaction{}, b.reject(ErrMemberMissing)
	}
	if _, exists := b.transactions[txID]; exists {
		return Transaction{}, b.reject(ErrTransactionExists)
	}
	if b.stats.Transactions >= b.cfg.MaxTransactions {
		return Transaction{}, b.reject(ErrTransactionLimit)
	}

	guild := b.guilds[member.info.GuildID]
	sequence := b.nextSequence()
	tx := &transactionState{tx: Transaction{
		TxID:     txID,
		MemberID: memberID,
		GuildID:  member.info.GuildID,
		Kind:     kind,
		Amount:   amount,
		State:    StatePending,
		Sequence: sequence,
	}}
	b.transactions[txID] = tx
	b.txOrder = append(b.txOrder, txID)
	member.transactions = append(member.transactions, txID)
	member.info.Transactions++
	guild.transactions = append(guild.transactions, txID)
	b.enqueuePending(guild, tx)
	b.stats.Transactions++
	b.stats.Pending++
	return tx.tx, nil
}

// Transaction reports one live transaction.
func (b *GuildBankAudit) Transaction(txID string) (Transaction, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	tx, ok := b.transactions[txID]
	if !ok || tx.removed {
		return Transaction{}, false
	}
	return tx.tx, true
}

// TransactionsOf reports the live transactions of one member in recording
// order.
func (b *GuildBankAudit) TransactionsOf(memberID string) []Transaction {
	b.mu.Lock()
	defer b.mu.Unlock()
	member, ok := b.members[memberID]
	if !ok {
		return nil
	}
	transactions := make([]Transaction, 0, len(member.transactions))
	for _, txID := range member.transactions {
		if tx, exists := b.transactions[txID]; exists && !tx.removed {
			transactions = append(transactions, tx.tx)
		}
	}
	return transactions
}

// TransactionsInGuild reports the live transactions of one guild in recording
// order.
func (b *GuildBankAudit) TransactionsInGuild(guildID string) []Transaction {
	b.mu.Lock()
	defer b.mu.Unlock()
	guild, ok := b.guilds[guildID]
	if !ok {
		return nil
	}
	transactions := make([]Transaction, 0, len(guild.transactions))
	for _, txID := range guild.transactions {
		if tx, exists := b.transactions[txID]; exists && !tx.removed {
			transactions = append(transactions, tx.tx)
		}
	}
	return transactions
}

// PendingTransactions reports how many live transactions of one guild await
// audit.
func (b *GuildBankAudit) PendingTransactions(guildID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	guild, ok := b.guilds[guildID]
	if !ok {
		return 0
	}
	return guild.pendingCount
}

// Audit marks one pending transaction as clean or flagged exactly once. The
// transaction must exist and await audit. An accepted audit appends one
// immutable record, advances the transaction state, the member and guild
// counters, the audit order and the sequence.
func (b *GuildBankAudit) Audit(txID string, flagged bool) (AuditReceipt, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if txID == "" {
		return AuditReceipt{}, b.reject(ErrInvalidArgument)
	}
	tx, ok := b.transactions[txID]
	if !ok {
		return AuditReceipt{}, b.reject(ErrTransactionMissing)
	}
	if tx.audited {
		return AuditReceipt{}, b.reject(ErrAlreadyAudited)
	}
	return b.applyAudit(tx, flagged), nil
}

// AuditBatch validates and applies one batch atomically. An empty batch, more
// requests than the batch limit, a repeated transaction inside the batch, or
// any request whose transaction is unknown or already audited rejects the whole
// batch with the matching error and changes nothing.
func (b *GuildBankAudit) AuditBatch(requests []AuditRequest) (BatchAuditReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(requests) == 0 {
		return BatchAuditReport{}, b.reject(ErrInvalidArgument)
	}
	if len(requests) > b.cfg.MaxAuditBatch {
		return BatchAuditReport{}, b.reject(ErrBatchBudget)
	}

	seen := make(map[string]struct{}, len(requests))
	for _, request := range requests {
		if request.TxID == "" {
			return BatchAuditReport{}, b.reject(ErrInvalidArgument)
		}
		if _, duplicate := seen[request.TxID]; duplicate {
			return BatchAuditReport{}, b.reject(ErrInvalidArgument)
		}
		seen[request.TxID] = struct{}{}
		tx, ok := b.transactions[request.TxID]
		if !ok {
			return BatchAuditReport{}, b.reject(ErrTransactionMissing)
		}
		if tx.audited {
			return BatchAuditReport{}, b.reject(ErrAlreadyAudited)
		}
	}

	report := BatchAuditReport{}
	for _, request := range requests {
		receipt := b.applyAudit(b.transactions[request.TxID], request.Flagged)
		report.Applied++
		report.Amount += receipt.Amount
		if request.Flagged {
			report.Flagged++
		} else {
			report.Clean++
		}
	}
	return report, nil
}

// AuditOf reports the audit record of one transaction, including transactions
// whose live record was already compacted away.
func (b *GuildBankAudit) AuditOf(txID string) (AuditRecord, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	audit, ok := b.audits[txID]
	if !ok {
		return AuditRecord{}, false
	}
	return audit.record, true
}

// AuditsOf reports the audit records of one member in audit order.
func (b *GuildBankAudit) AuditsOf(memberID string) []AuditRecord {
	b.mu.Lock()
	defer b.mu.Unlock()
	member, ok := b.members[memberID]
	if !ok {
		return nil
	}
	records := make([]AuditRecord, 0, len(member.audits))
	for _, txID := range member.audits {
		if audit, exists := b.audits[txID]; exists {
			records = append(records, audit.record)
		}
	}
	return records
}

// AuditsInGuild reports the audit records of one guild in audit order.
func (b *GuildBankAudit) AuditsInGuild(guildID string) []AuditRecord {
	b.mu.Lock()
	defer b.mu.Unlock()
	guild, ok := b.guilds[guildID]
	if !ok {
		return nil
	}
	records := make([]AuditRecord, 0, len(guild.audits))
	for _, txID := range guild.audits {
		if audit, exists := b.audits[txID]; exists {
			records = append(records, audit.record)
		}
	}
	return records
}

// MemberAuditCount reports how many audits one member holds.
func (b *GuildBankAudit) MemberAuditCount(memberID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	member, ok := b.members[memberID]
	if !ok {
		return 0
	}
	return member.info.Audits
}

// MemberFlagCount reports how many flagged audits one member holds.
func (b *GuildBankAudit) MemberFlagCount(memberID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	member, ok := b.members[memberID]
	if !ok {
		return 0
	}
	return member.info.Flagged
}

// GuildAuditCount reports how many audits one guild holds.
func (b *GuildBankAudit) GuildAuditCount(guildID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	guild, ok := b.guilds[guildID]
	if !ok {
		return 0
	}
	return guild.auditCount
}

// GuildFlagCount reports how many flagged audits one guild holds.
func (b *GuildBankAudit) GuildFlagCount(guildID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	guild, ok := b.guilds[guildID]
	if !ok {
		return 0
	}
	return guild.flagCount
}

// GuildAuditedAmount reports the total amount audited in one guild.
func (b *GuildBankAudit) GuildAuditedAmount(guildID string) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	guild, ok := b.guilds[guildID]
	if !ok {
		return 0
	}
	return guild.auditedAmount
}

// Sweep audits up to SweepBudget pending transactions of one guild in recording
// order as clean. An unknown guild is rejected; a guild without pending
// transactions yields an empty pass.
func (b *GuildBankAudit) Sweep(guildID string) (SweepReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	guild, ok := b.guilds[guildID]
	if !ok {
		return SweepReport{}, b.reject(ErrGuildMissing)
	}
	budget := b.cfg.SweepBudget
	report := SweepReport{GuildID: guildID, Generation: b.generation}
	for report.Examined < budget && guild.pendingHead != "" {
		tx := b.transactions[guild.pendingHead]
		if tx == nil || tx.audited || tx.removed {
			b.removePending(guild, tx)
			continue
		}
		b.applyAudit(tx, false)
		report.Examined++
		report.Audited++
	}
	report.Pending = guild.pendingCount
	report.BudgetLeft = budget - report.Examined
	return report, nil
}

// Compact removes audited transactions up to CompactBudget per pass, oldest
// audit first. Audit records are preserved and stay queryable.
func (b *GuildBankAudit) Compact() (CompactionReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	budget := b.cfg.CompactBudget
	removed := 0
	for b.compactCursor < len(b.auditLedger) && removed < budget {
		txID := b.auditLedger[b.compactCursor]
		b.compactCursor++
		tx, ok := b.transactions[txID]
		if !ok || tx.removed {
			continue
		}
		tx.removed = true
		member := b.members[tx.tx.MemberID]
		if member != nil && member.info.Transactions > 0 {
			member.info.Transactions--
		}
		b.stats.Transactions--
		b.stats.Audited--
		if tx.flagged {
			b.stats.Flagged--
		}
		b.stats.Reclaimed++
		removed++
	}
	b.lastCompact = CompactionReport{
		Removed:    removed,
		Remaining:  b.stats.Audited,
		Generation: b.generation,
	}
	return b.lastCompact, nil
}

// LastCompact reports the outcome of the latest compaction pass.
func (b *GuildBankAudit) LastCompact() CompactionReport {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastCompact
}

// Stats reports the counters of the transaction and audit ledgers.
func (b *GuildBankAudit) Stats() AuditStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats
}

// Snapshot exports guilds, members, transactions, audits and counters as opaque
// bytes.
func (b *GuildBankAudit) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return marshalGuildBankSnapshot(b.snapshotPayload())
}

// Restore replaces the whole ledger with an opaque snapshot atomically. A
// malformed snapshot is rejected without changing the current ledger.
func (b *GuildBankAudit) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	var payload guildBankSnapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	restored, err := buildLedgerFromSnapshot(payload)
	if err != nil {
		return ErrBadSnapshot
	}

	b.cfg = restored.cfg
	b.generation = restored.generation
	b.sequence = restored.sequence
	b.auditOrder = restored.auditOrder
	b.guilds = restored.guilds
	b.guildOrder = restored.guildOrder
	b.members = restored.members
	b.memberOrder = restored.memberOrder
	b.transactions = restored.transactions
	b.txOrder = restored.txOrder
	b.audits = restored.audits
	b.auditLedger = restored.auditLedger
	b.compactCursor = restored.compactCursor
	b.lastCompact = restored.lastCompact
	b.stats = restored.stats
	return nil
}

func (b *GuildBankAudit) nextSequence() uint64 {
	b.sequence++
	b.stats.Sequence = b.sequence
	return b.sequence
}

func (b *GuildBankAudit) reject(err error) error {
	b.stats.Rejected++
	return err
}

func (b *GuildBankAudit) enqueuePending(guild *guildState, tx *transactionState) {
	tx.pending = true
	tx.pendingPrev = guild.pendingTail
	tx.pendingNext = ""
	if guild.pendingTail != "" {
		if tail := b.transactions[guild.pendingTail]; tail != nil {
			tail.pendingNext = tx.tx.TxID
		}
	} else {
		guild.pendingHead = tx.tx.TxID
	}
	guild.pendingTail = tx.tx.TxID
	guild.pendingCount++
}

func (b *GuildBankAudit) removePending(guild *guildState, tx *transactionState) {
	if guild == nil || guild.pendingHead == "" {
		return
	}
	if tx == nil || !tx.pending {
		id := guild.pendingHead
		head := b.transactions[id]
		next := ""
		if head != nil {
			next = head.pendingNext
		}
		guild.pendingHead = next
		if next == "" {
			guild.pendingTail = ""
		} else if node := b.transactions[next]; node != nil {
			node.pendingPrev = ""
		}
		if guild.pendingCount > 0 {
			guild.pendingCount--
		}
		return
	}

	id := tx.tx.TxID
	if tx.pendingPrev != "" {
		if prev := b.transactions[tx.pendingPrev]; prev != nil {
			prev.pendingNext = tx.pendingNext
		}
	} else if guild.pendingHead == id {
		guild.pendingHead = tx.pendingNext
	}
	if tx.pendingNext != "" {
		if next := b.transactions[tx.pendingNext]; next != nil {
			next.pendingPrev = tx.pendingPrev
		}
	} else if guild.pendingTail == id {
		guild.pendingTail = tx.pendingPrev
	}
	tx.pending = false
	tx.pendingPrev = ""
	tx.pendingNext = ""
	if guild.pendingCount > 0 {
		guild.pendingCount--
	}
}

func (b *GuildBankAudit) applyAudit(tx *transactionState, flagged bool) AuditReceipt {
	sequence := b.nextSequence()
	b.auditOrder++
	order := b.auditOrder

	transaction := tx.tx
	transaction.AuditSequence = sequence
	if flagged {
		transaction.State = StateFlagged
	} else {
		transaction.State = StateClean
	}
	tx.tx = transaction
	tx.audited = true
	tx.flagged = flagged
	tx.auditOrder = order

	record := AuditRecord{
		TxID:       transaction.TxID,
		MemberID:   transaction.MemberID,
		GuildID:    transaction.GuildID,
		Kind:       transaction.Kind,
		Amount:     transaction.Amount,
		Flagged:    flagged,
		Sequence:   sequence,
		AuditOrder: order,
	}
	b.audits[transaction.TxID] = &auditState{record: record}
	b.auditLedger = append(b.auditLedger, transaction.TxID)

	if member := b.members[transaction.MemberID]; member != nil {
		member.audits = append(member.audits, transaction.TxID)
		member.info.Audits++
		if flagged {
			member.info.Flagged++
		}
	}
	if guild := b.guilds[transaction.GuildID]; guild != nil {
		b.removePending(guild, tx)
		guild.audits = append(guild.audits, transaction.TxID)
		guild.auditCount++
		if flagged {
			guild.flagCount++
		}
		guild.auditedAmount += transaction.Amount
	}

	if b.stats.Pending > 0 {
		b.stats.Pending--
	}
	b.stats.Audited++
	if flagged {
		b.stats.Flagged++
		b.stats.FlaggedTotal++
	}
	b.stats.AuditsTotal++
	b.stats.AmountAudited += transaction.Amount

	return AuditReceipt{
		TxID:       transaction.TxID,
		MemberID:   transaction.MemberID,
		GuildID:    transaction.GuildID,
		Flagged:    flagged,
		Amount:     transaction.Amount,
		Sequence:   sequence,
		AuditOrder: order,
	}
}

func (b *GuildBankAudit) snapshotPayload() guildBankSnapshotPayload {
	payload := guildBankSnapshotPayload{
		Version:     1,
		Config:      b.cfg,
		Generation:  b.generation,
		Sequence:    b.sequence,
		AuditOrder:  b.auditOrder,
		LastCompact: b.lastCompact,
		Stats:       b.stats,
	}

	payload.Guilds = make([]guildSnapshot, 0, len(b.guildOrder))
	for _, guildID := range b.guildOrder {
		guild := b.guilds[guildID]
		if guild == nil {
			continue
		}
		transactions := make([]string, 0, len(guild.transactions))
		for _, txID := range guild.transactions {
			if tx := b.transactions[txID]; tx != nil && !tx.removed {
				transactions = append(transactions, txID)
			}
		}
		pending := make([]string, 0, guild.pendingCount)
		for txID := guild.pendingHead; txID != ""; {
			tx := b.transactions[txID]
			if tx == nil {
				break
			}
			pending = append(pending, txID)
			txID = tx.pendingNext
		}
		payload.Guilds = append(payload.Guilds, guildSnapshot{
			GuildID:      guildID,
			Members:      append([]string(nil), guild.members...),
			Transactions: transactions,
			Pending:      pending,
			Audits:       append([]string(nil), guild.audits...),
		})
	}

	payload.Members = make([]memberSnapshot, 0, len(b.memberOrder))
	for _, memberID := range b.memberOrder {
		member := b.members[memberID]
		if member == nil {
			continue
		}
		transactions := make([]string, 0, len(member.transactions))
		for _, txID := range member.transactions {
			if tx := b.transactions[txID]; tx != nil && !tx.removed {
				transactions = append(transactions, txID)
			}
		}
		payload.Members = append(payload.Members, memberSnapshot{
			Info:         member.info,
			Transactions: transactions,
			Audits:       append([]string(nil), member.audits...),
		})
	}

	payload.Transactions = make([]transactionSnapshot, 0, len(b.txOrder))
	for _, txID := range b.txOrder {
		tx := b.transactions[txID]
		if tx == nil {
			continue
		}
		payload.Transactions = append(payload.Transactions, transactionSnapshot{
			Tx:         tx.tx,
			Audited:    tx.audited,
			Flagged:    tx.flagged,
			Removed:    tx.removed,
			AuditOrder: tx.auditOrder,
		})
	}

	payload.Audits = make([]auditSnapshot, 0, len(b.auditLedger))
	for _, txID := range b.auditLedger {
		if audit := b.audits[txID]; audit != nil {
			payload.Audits = append(payload.Audits, auditSnapshot{Record: audit.record})
		}
	}
	return payload
}

func buildLedgerFromSnapshot(payload guildBankSnapshotPayload) (*GuildBankAudit, error) {
	if payload.Version != 1 || !validGuildBankConfig(payload.Config) || payload.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if payload.AuditOrder != uint64(len(payload.Audits)) {
		return nil, ErrBadSnapshot
	}
	if payload.Stats.Generation != payload.Generation || payload.Stats.Sequence != payload.Sequence ||
		payload.Stats.Guilds < 0 || payload.Stats.Members < 0 || payload.Stats.Transactions < 0 ||
		payload.Stats.Pending < 0 || payload.Stats.Audited < 0 || payload.Stats.Flagged < 0 ||
		payload.Stats.AuditsTotal < 0 || payload.Stats.FlaggedTotal < 0 || payload.Stats.AmountAudited < 0 ||
		payload.Stats.Rejected < 0 || payload.Stats.Reclaimed < 0 {
		return nil, ErrBadSnapshot
	}
	if payload.LastCompact.Removed < 0 || payload.LastCompact.Remaining < 0 ||
		payload.LastCompact.Generation > payload.Generation {
		return nil, ErrBadSnapshot
	}

	guilds := make(map[string]*guildState, len(payload.Guilds))
	guildOrder := make([]string, 0, len(payload.Guilds))
	for _, snapshot := range payload.Guilds {
		if snapshot.GuildID == "" {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := guilds[snapshot.GuildID]; duplicate {
			return nil, ErrBadSnapshot
		}
		guilds[snapshot.GuildID] = &guildState{guildID: snapshot.GuildID}
		guildOrder = append(guildOrder, snapshot.GuildID)
	}

	members := make(map[string]*memberState, len(payload.Members))
	memberOrder := make([]string, 0, len(payload.Members))
	memberOriginals := make(map[string]Member, len(payload.Members))
	for _, snapshot := range payload.Members {
		info := snapshot.Info
		if info.MemberID == "" || info.GuildID == "" || info.Transactions < 0 || info.Audits < 0 ||
			info.Flagged < 0 || info.Sequence == 0 || info.Sequence > payload.Sequence {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := members[info.MemberID]; duplicate {
			return nil, ErrBadSnapshot
		}
		if guilds[info.GuildID] == nil {
			return nil, ErrBadSnapshot
		}
		member := &memberState{info: info}
		members[info.MemberID] = member
		memberOrder = append(memberOrder, info.MemberID)
		memberOriginals[info.MemberID] = info
	}

	transactions := make(map[string]*transactionState, len(payload.Transactions))
	txOrder := make([]string, 0, len(payload.Transactions))
	for _, snapshot := range payload.Transactions {
		tx := snapshot.Tx
		if tx.TxID == "" || tx.MemberID == "" || tx.GuildID == "" ||
			(tx.Kind != KindDeposit && tx.Kind != KindWithdraw) || tx.Amount <= 0 ||
			tx.Sequence == 0 || tx.Sequence > payload.Sequence {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := transactions[tx.TxID]; duplicate {
			return nil, ErrBadSnapshot
		}
		member := members[tx.MemberID]
		guild := guilds[tx.GuildID]
		if member == nil || guild == nil || member.info.GuildID != tx.GuildID {
			return nil, ErrBadSnapshot
		}
		if snapshot.Removed && !snapshot.Audited {
			return nil, ErrBadSnapshot
		}
		if snapshot.Audited {
			if tx.AuditSequence == 0 || tx.AuditSequence > payload.Sequence || snapshot.AuditOrder == 0 ||
				snapshot.AuditOrder > payload.AuditOrder || snapshot.Flagged != (tx.State == StateFlagged) ||
				(tx.State != StateClean && tx.State != StateFlagged) {
				return nil, ErrBadSnapshot
			}
		} else if tx.State != StatePending || tx.AuditSequence != 0 || snapshot.Flagged || snapshot.Removed ||
			snapshot.AuditOrder != 0 {
			return nil, ErrBadSnapshot
		}
		transactions[tx.TxID] = &transactionState{
			tx:         tx,
			audited:    snapshot.Audited,
			flagged:    snapshot.Flagged,
			removed:    snapshot.Removed,
			auditOrder: snapshot.AuditOrder,
		}
		txOrder = append(txOrder, tx.TxID)
	}

	audits := make(map[string]*auditState, len(payload.Audits))
	auditLedger := make([]string, 0, len(payload.Audits))
	lastAuditSequence := uint64(0)
	for index, snapshot := range payload.Audits {
		record := snapshot.Record
		if record.TxID == "" || record.Sequence == 0 || record.Sequence > payload.Sequence ||
			record.Sequence <= lastAuditSequence || record.AuditOrder != uint64(index+1) {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := audits[record.TxID]; duplicate {
			return nil, ErrBadSnapshot
		}
		tx := transactions[record.TxID]
		if tx == nil || !tx.audited || record.MemberID != tx.tx.MemberID ||
			record.GuildID != tx.tx.GuildID || record.Kind != tx.tx.Kind ||
			record.Amount != tx.tx.Amount || record.Flagged != tx.flagged ||
			record.Sequence != tx.tx.AuditSequence || record.AuditOrder != tx.auditOrder {
			return nil, ErrBadSnapshot
		}
		audits[record.TxID] = &auditState{record: record}
		auditLedger = append(auditLedger, record.TxID)
		lastAuditSequence = record.Sequence
	}
	for _, tx := range transactions {
		if tx.audited && audits[tx.tx.TxID] == nil {
			return nil, ErrBadSnapshot
		}
	}

	for _, guild := range guilds {
		guild.members = nil
		guild.transactions = nil
		guild.pendingHead = ""
		guild.pendingTail = ""
		guild.pendingCount = 0
		guild.audits = nil
		guild.auditCount = 0
		guild.flagCount = 0
		guild.auditedAmount = 0
	}
	for _, member := range members {
		member.transactions = nil
		member.audits = nil
		member.info.Transactions = 0
		member.info.Audits = 0
		member.info.Flagged = 0
	}
	for _, memberID := range memberOrder {
		member := members[memberID]
		guilds[member.info.GuildID].members = append(guilds[member.info.GuildID].members, memberID)
	}

	pendingLists := make(map[string][]string, len(guilds))
	liveTransactions := 0
	liveAudited := 0
	liveFlagged := 0
	for _, txID := range txOrder {
		tx := transactions[txID]
		if tx.removed {
			continue
		}
		liveTransactions++
		member := members[tx.tx.MemberID]
		member.transactions = append(member.transactions, txID)
		member.info.Transactions++
		guild := guilds[tx.tx.GuildID]
		guild.transactions = append(guild.transactions, txID)
		if tx.audited {
			liveAudited++
			if tx.flagged {
				liveFlagged++
			}
			continue
		}
		tx.pending = true
		tx.pendingPrev = guild.pendingTail
		tx.pendingNext = ""
		if guild.pendingTail != "" {
			transactions[guild.pendingTail].pendingNext = txID
		} else {
			guild.pendingHead = txID
		}
		guild.pendingTail = txID
		guild.pendingCount++
		pendingLists[tx.tx.GuildID] = append(pendingLists[tx.tx.GuildID], txID)
	}

	var auditsTotal int64
	var flaggedTotal int64
	var amountAudited int64
	for _, txID := range auditLedger {
		record := audits[txID].record
		member := members[record.MemberID]
		member.audits = append(member.audits, txID)
		member.info.Audits++
		if record.Flagged {
			member.info.Flagged++
		}
		guild := guilds[record.GuildID]
		guild.audits = append(guild.audits, txID)
		guild.auditCount++
		if record.Flagged {
			guild.flagCount++
			flaggedTotal++
		}
		guild.auditedAmount += record.Amount
		auditsTotal++
		amountAudited += record.Amount
	}

	reclaimed := 0
	for _, txID := range txOrder {
		if transactions[txID].removed {
			reclaimed++
		}
	}
	pending := 0
	for _, guild := range guilds {
		pending += guild.pendingCount
	}
	computedStats := AuditStats{
		Guilds:        len(guilds),
		Members:       len(members),
		Transactions:  liveTransactions,
		Pending:       pending,
		Audited:       liveAudited,
		Flagged:       liveFlagged,
		AuditsTotal:   auditsTotal,
		FlaggedTotal:  flaggedTotal,
		AmountAudited: amountAudited,
		Rejected:      payload.Stats.Rejected,
		Reclaimed:     int64(reclaimed),
		Generation:    payload.Generation,
		Sequence:      payload.Sequence,
	}
	if computedStats != payload.Stats {
		return nil, ErrBadSnapshot
	}

	for _, snapshot := range payload.Members {
		member := members[snapshot.Info.MemberID]
		if member.info != snapshot.Info || !sameStrings(snapshot.Transactions, member.transactions) ||
			!sameStrings(snapshot.Audits, member.audits) {
			return nil, ErrBadSnapshot
		}
	}
	for _, snapshot := range payload.Guilds {
		guild := guilds[snapshot.GuildID]
		if !sameStrings(snapshot.Members, guild.members) ||
			!sameStrings(snapshot.Transactions, guild.transactions) ||
			!sameStrings(snapshot.Pending, pendingLists[snapshot.GuildID]) ||
			!sameStrings(snapshot.Audits, guild.audits) {
			return nil, ErrBadSnapshot
		}
	}

	compactCursor := 0
	for compactCursor < len(auditLedger) {
		if tx := transactions[auditLedger[compactCursor]]; tx == nil || !tx.removed {
			break
		}
		compactCursor++
	}

	return &GuildBankAudit{
		cfg:           payload.Config,
		generation:    payload.Generation,
		sequence:      payload.Sequence,
		auditOrder:    payload.AuditOrder,
		guilds:        guilds,
		guildOrder:    guildOrder,
		members:       members,
		memberOrder:   memberOrder,
		transactions:  transactions,
		txOrder:       txOrder,
		audits:        audits,
		auditLedger:   auditLedger,
		compactCursor: compactCursor,
		lastCompact:   payload.LastCompact,
		stats:         computedStats,
	}, nil
}

func sameStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// memberSnapshot is the serialized form of one member.
type memberSnapshot struct {
	Info         Member
	Transactions []string
	Audits       []string
}

// guildSnapshot is the serialized form of one guild.
type guildSnapshot struct {
	GuildID      string
	Members      []string
	Transactions []string
	Pending      []string
	Audits       []string
}

// transactionSnapshot is the serialized form of one transaction.
type transactionSnapshot struct {
	Tx         Transaction
	Audited    bool
	Flagged    bool
	Removed    bool
	AuditOrder uint64
}

// auditSnapshot is the serialized form of one audit record.
type auditSnapshot struct {
	Record AuditRecord
}

// guildBankSnapshotPayload is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the member or audit indexes directly.
type guildBankSnapshotPayload struct {
	Version      int
	Config       Config
	Generation   uint64
	Sequence     uint64
	AuditOrder   uint64
	Guilds       []guildSnapshot
	Members      []memberSnapshot
	Transactions []transactionSnapshot
	Audits       []auditSnapshot
	LastCompact  CompactionReport
	Stats        AuditStats
}

// validGuildBankConfig reports whether the bounds are usable.
func validGuildBankConfig(cfg Config) bool {
	return cfg.MaxGuilds > 0 &&
		cfg.MaxMembers > 0 &&
		cfg.MaxTransactions > 0 &&
		cfg.MaxAuditBatch > 0 &&
		cfg.SweepBudget > 0 &&
		cfg.CompactBudget > 0
}

// marshalGuildBankSnapshot encodes a snapshot.
func marshalGuildBankSnapshot(payload guildBankSnapshotPayload) ([]byte, error) {
	return json.Marshal(payload)
}
