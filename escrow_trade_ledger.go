package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported by the escrow ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrDuplicateEscrow = errors.New("escrow already exists")
	ErrEscrowNotFound  = errors.New("escrow not found")
	ErrEscrowNotFunded = errors.New("escrow is not funded")
	ErrEscrowClosed    = errors.New("escrow already closed")
	ErrSettlementCap   = errors.New("settlement amount exceeds cap")
	ErrLedgerFull      = errors.New("active escrow capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Escrow states kept by the ledger.
const (
	EscrowOpen      = "open"
	EscrowFunded    = "funded"
	EscrowSettled   = "settled"
	EscrowRefunded  = "refunded"
	EscrowCancelled = "cancelled"
)

// LedgerConfig bounds one ledger.
type LedgerConfig struct {
	MaxActiveEscrows int
	MaxAmount        int64
	MaxSettleAmount  int64
}

// Escrow is the externally visible state of one trade escrow.
type Escrow struct {
	ID     string
	Payer  string
	Payee  string
	Amount int64
	State  string
}

// Settlement is the disposition of one settle or refund operation.
type Settlement struct {
	EscrowID string
	Receiver string
	Amount   int64
	Refund   bool
}

// LedgerStats counts the activity of one ledger.
type LedgerStats struct {
	Escrows       int
	Active        int
	Funded        int
	Settled       int
	Refunded      int
	Cancelled     int
	Assignments   int
	TotalHeld     int64
	TotalSettled  int64
	TotalRefunded int64
}

// EscrowLedger tracks trade escrows, the receiver assigned to each escrow and
// the credited balance of every party.
type EscrowLedger struct {
	cfg     LedgerConfig
	mu      sync.Mutex
	seq     uint64
	escrows map[string]*escrowEntry
	credits map[string]int64
	stats   LedgerStats
}

// escrowEntry is one escrow and the state that is not part of its public view.
// The assigned receiver lives only here so that assignment, settlement and
// snapshot restore can never disagree about who owns the funds.
type escrowEntry struct {
	escrow Escrow
	owner  string
}

// NewEscrowLedger builds an empty ledger with the given bounds.
func NewEscrowLedger(cfg LedgerConfig) *EscrowLedger {
	return &EscrowLedger{
		cfg:     cfg,
		escrows: make(map[string]*escrowEntry),
		credits: make(map[string]int64),
	}
}

// Configure replaces the bounds of the ledger.
func (l *EscrowLedger) Configure(cfg LedgerConfig) error {
	if !validLedgerConfig(cfg) {
		return ErrInvalidArgument
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = cfg
	return nil
}

// Config returns the bounds the ledger was built with.
func (l *EscrowLedger) Config() LedgerConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Open records a new escrow between two parties.
func (l *EscrowLedger) Open(id, payer, payee string, amount int64) (Escrow, error) {
	if id == "" || payer == "" || payee == "" || amount <= 0 {
		return Escrow{}, ErrInvalidArgument
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if amount > l.cfg.MaxAmount {
		return Escrow{}, ErrInvalidArgument
	}
	if _, exists := l.escrows[id]; exists {
		return Escrow{}, ErrDuplicateEscrow
	}
	if l.stats.Active >= l.cfg.MaxActiveEscrows {
		return Escrow{}, ErrLedgerFull
	}
	entry := &escrowEntry{
		escrow: Escrow{ID: id, Payer: payer, Payee: payee, Amount: amount, State: EscrowOpen},
	}
	l.escrows[id] = entry
	l.seq++
	l.stats.Escrows++
	l.stats.Active++
	return entry.escrow, nil
}

// Assign names the party that receives the funds when the escrow settles.
func (l *EscrowLedger) Assign(id, beneficiary string) (Escrow, error) {
	if beneficiary == "" {
		return Escrow{}, ErrInvalidArgument
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.escrows[id]
	if !ok {
		return Escrow{}, ErrEscrowNotFound
	}
	if isTerminalState(entry.escrow.State) {
		return Escrow{}, ErrEscrowClosed
	}
	entry.owner = beneficiary
	l.seq++
	l.stats.Assignments++
	return entry.escrow, nil
}

// Fund marks one escrow as funded by its payer. Only an escrow still in the
// open state can be funded, so cancelled or finished escrows never return to
// the funded state.
func (l *EscrowLedger) Fund(id string) (Escrow, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.escrows[id]
	if !ok {
		return Escrow{}, ErrEscrowNotFound
	}
	if entry.escrow.State != EscrowOpen {
		return Escrow{}, ErrEscrowClosed
	}
	entry.escrow.State = EscrowFunded
	l.seq++
	l.stats.Funded++
	l.stats.TotalHeld += entry.escrow.Amount
	return entry.escrow, nil
}

// Settle releases one funded escrow to its assigned receiver. The state check
// and the bookkeeping happen in one critical section, so a second concurrent
// settlement observes the terminal state and is rejected.
func (l *EscrowLedger) Settle(id string) (Settlement, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.escrows[id]
	if !ok {
		return Settlement{}, ErrEscrowNotFound
	}
	switch entry.escrow.State {
	case EscrowOpen:
		return Settlement{}, ErrEscrowNotFunded
	case EscrowFunded:
	default:
		return Settlement{}, ErrEscrowClosed
	}
	amount := entry.escrow.Amount
	if amount > l.cfg.MaxSettleAmount {
		return Settlement{}, ErrSettlementCap
	}
	receiver := entry.owner
	if receiver == "" {
		receiver = entry.escrow.Payee
	}
	l.credits[receiver] += amount
	entry.escrow.State = EscrowSettled
	l.seq++
	l.stats.Settled++
	l.stats.TotalSettled += amount
	l.stats.TotalHeld -= amount
	l.stats.Active--
	return Settlement{EscrowID: id, Receiver: receiver, Amount: amount}, nil
}

// Refund returns one funded escrow to its payer.
func (l *EscrowLedger) Refund(id string) (Settlement, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.escrows[id]
	if !ok {
		return Settlement{}, ErrEscrowNotFound
	}
	switch entry.escrow.State {
	case EscrowOpen:
		return Settlement{}, ErrEscrowNotFunded
	case EscrowFunded:
	default:
		return Settlement{}, ErrEscrowClosed
	}
	amount := entry.escrow.Amount
	payer := entry.escrow.Payer
	l.credits[payer] += amount
	entry.escrow.State = EscrowRefunded
	l.seq++
	l.stats.Refunded++
	l.stats.TotalRefunded += amount
	l.stats.TotalHeld -= amount
	l.stats.Active--
	return Settlement{EscrowID: id, Receiver: payer, Amount: amount, Refund: true}, nil
}

// Cancel closes one escrow that has not been funded yet.
func (l *EscrowLedger) Cancel(id string) (Escrow, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.escrows[id]
	if !ok {
		return Escrow{}, ErrEscrowNotFound
	}
	if entry.escrow.State != EscrowOpen {
		return Escrow{}, ErrEscrowClosed
	}
	entry.escrow.State = EscrowCancelled
	l.seq++
	l.stats.Cancelled++
	l.stats.Active--
	return entry.escrow, nil
}

// Escrow returns the public view of one escrow.
func (l *EscrowLedger) Escrow(id string) (Escrow, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.escrows[id]
	if !ok {
		return Escrow{}, false
	}
	return entry.escrow, true
}

// Credit reports how much has been credited to one party.
func (l *EscrowLedger) Credit(party string) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.credits[party]
}

// Stats reports the counters of the ledger.
func (l *EscrowLedger) Stats() LedgerStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

// Snapshot exports the escrows, assigned receivers, credits and counters.
func (l *EscrowLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ids := make([]string, 0, len(l.escrows))
	for id := range l.escrows {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	escrows := make([]Escrow, 0, len(ids))
	owners := make(map[string]string, len(ids))
	for _, id := range ids {
		entry := l.escrows[id]
		escrows = append(escrows, entry.escrow)
		if entry.owner != "" {
			owners[id] = entry.owner
		}
	}
	credits := make(map[string]int64, len(l.credits))
	for party, amount := range l.credits {
		credits[party] = amount
	}
	return marshalLedgerSnapshot(ledgerSnapshot{
		Config:  l.cfg,
		Seq:     l.seq,
		Escrows: escrows,
		Owners:  owners,
		Credits: credits,
		Stats:   l.stats,
	})
}

// Restore replaces the whole ledger state with a snapshot. The snapshot is
// fully decoded and validated before any live field is touched, so a rejected
// restore leaves the current ledger untouched.
func (l *EscrowLedger) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snap ledgerSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if !validLedgerConfig(snap.Config) {
		return ErrBadSnapshot
	}
	entries := make(map[string]*escrowEntry, len(snap.Escrows))
	for _, escrow := range snap.Escrows {
		if escrow.ID == "" || !validEscrowState(escrow.State) || escrow.Amount < 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := entries[escrow.ID]; duplicate {
			return ErrBadSnapshot
		}
		entry := &escrowEntry{escrow: escrow}
		if owner, ok := snap.Owners[escrow.ID]; ok && owner != "" {
			entry.owner = owner
		}
		entries[escrow.ID] = entry
	}
	credits := make(map[string]int64, len(snap.Credits))
	for party, amount := range snap.Credits {
		if party == "" || amount < 0 {
			return ErrBadSnapshot
		}
		credits[party] = amount
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = snap.Config
	l.seq = snap.Seq
	l.escrows = entries
	l.credits = credits
	l.stats = snap.Stats
	return nil
}

// ledgerSnapshot is the serialized form written by Snapshot.
type ledgerSnapshot struct {
	Config  LedgerConfig
	Seq     uint64
	Escrows []Escrow
	Owners  map[string]string
	Credits map[string]int64
	Stats   LedgerStats
}

// marshalLedgerSnapshot encodes a snapshot.
func marshalLedgerSnapshot(snap ledgerSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validLedgerConfig reports whether the bounds are usable.
func validLedgerConfig(cfg LedgerConfig) bool {
	return cfg.MaxActiveEscrows > 0 && cfg.MaxAmount > 0 && cfg.MaxSettleAmount > 0
}

// isTerminalState reports whether an escrow can no longer change state.
func isTerminalState(state string) bool {
	return state == EscrowSettled || state == EscrowRefunded || state == EscrowCancelled
}

// validEscrowState reports whether a restored state is one of the known states.
func validEscrowState(state string) bool {
	switch state {
	case EscrowOpen, EscrowFunded, EscrowSettled, EscrowRefunded, EscrowCancelled:
		return true
	default:
		return false
	}
}
