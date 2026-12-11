package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the header budget.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrStreamNotFound   = errors.New("header stream not found")
	ErrDuplicateStream  = errors.New("header stream already exists")
	ErrHeadersCommitted = errors.New("headers already committed")
	ErrExchangeBytes    = errors.New("exchange header bytes exhausted")
	ErrByteBudget       = errors.New("shared header window exhausted")
	ErrFieldBudget      = errors.New("exchange header field budget exhausted")
	ErrStreamCap        = errors.New("header stream capacity exhausted")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Header stream states.
const (
	HeadersOpen      = "open"
	HeadersCommitted = "committed"
)

// BudgetConfig bounds one header budget.
type BudgetConfig struct {
	MaxStreams  int
	MaxBytes    int
	MaxFields   int
	WindowBytes int64
}

// HeaderExchange is the externally visible state of one stream's headers.
type HeaderExchange struct {
	StreamID string
	Bytes    int
	Fields   int
	State    string
}

// HeaderField is one accepted header field.
type HeaderField struct {
	Name  string
	Value string
	Bytes int
}

// HeaderStats counts the activity of one budget.
type HeaderStats struct {
	Streams   int
	Open      int
	Committed int
	Discarded int
	Bytes     int64
	Fields    int
	Rejected  int
}

// HeaderBudget enforces per-stream and window-wide header byte budgets.
type HeaderBudget struct {
	cfg       BudgetConfig
	mu        sync.Mutex
	exchanges map[string]*exchangeEntry
	order     []string
	used      int64
	stats     HeaderStats
}

// exchangeEntry is one header exchange and its accepted fields.
type exchangeEntry struct {
	exchange HeaderExchange
	fields   []HeaderField
}

// NewHeaderBudget builds an empty budget with the given bounds.
func NewHeaderBudget(cfg BudgetConfig) *HeaderBudget {
	return &HeaderBudget{
		cfg:       cfg,
		exchanges: make(map[string]*exchangeEntry),
	}
}

// Configure replaces the bounds of the budget.
func (b *HeaderBudget) Configure(cfg BudgetConfig) error {
	return errNotImplemented
}

// Config returns the bounds the budget was built with.
func (b *HeaderBudget) Config() BudgetConfig {
	return b.cfg
}

// Begin opens a header exchange for one stream.
func (b *HeaderBudget) Begin(streamID string) (HeaderExchange, error) {
	return HeaderExchange{}, errNotImplemented
}

// Append adds one header field to an open exchange.
func (b *HeaderBudget) Append(streamID, name, value string) (HeaderExchange, error) {
	return HeaderExchange{}, errNotImplemented
}

// Commit seals the headers of one exchange.
func (b *HeaderBudget) Commit(streamID string) (HeaderExchange, error) {
	return HeaderExchange{}, errNotImplemented
}

// Reset discards one exchange and returns its bytes to the window.
func (b *HeaderBudget) Reset(streamID string) error {
	return errNotImplemented
}

// ExchangeOf returns the public view of one exchange.
func (b *HeaderBudget) ExchangeOf(streamID string) (HeaderExchange, bool) {
	return HeaderExchange{}, false
}

// HeaderBytes reports the accepted header bytes of one exchange.
func (b *HeaderBudget) HeaderBytes(streamID string) int {
	return 0
}

// FieldCount reports the accepted header field count of one exchange.
func (b *HeaderBudget) FieldCount(streamID string) int {
	return 0
}

// Lookup returns the first value with the given name.
func (b *HeaderBudget) Lookup(streamID, name string) (string, bool) {
	return "", false
}

// Fields returns the accepted fields of one exchange.
func (b *HeaderBudget) Fields(streamID string) []HeaderField {
	return nil
}

// BytesUsed reports the header bytes held by all open exchanges.
func (b *HeaderBudget) BytesUsed() int64 {
	return 0
}

// WindowRemaining reports the uncharged part of the shared window.
func (b *HeaderBudget) WindowRemaining() int64 {
	return 0
}

// OpenCount reports how many exchanges are still open.
func (b *HeaderBudget) OpenCount() int {
	return 0
}

// CommittedCount reports how many exchanges have committed.
func (b *HeaderBudget) CommittedCount() int {
	return 0
}

// Usage reports the number of live exchanges.
func (b *HeaderBudget) Usage() int {
	return 0
}

// Stats reports the counters of the budget.
func (b *HeaderBudget) Stats() HeaderStats {
	return HeaderStats{}
}

// Snapshot exports the exchanges and counters.
func (b *HeaderBudget) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole budget state with a snapshot.
func (b *HeaderBudget) Restore(data []byte) error {
	return errNotImplemented
}

// ResetAll clears every exchange and releases the window.
func (b *HeaderBudget) ResetAll() error {
	return errNotImplemented
}

// SetLimits replaces the bounds of the budget.
func (b *HeaderBudget) SetLimits(cfg BudgetConfig) error {
	return errNotImplemented
}

// Order lists live stream identifiers in creation order.
func (b *HeaderBudget) Order() []string {
	return nil
}

// StateOf reports the state of one exchange.
func (b *HeaderBudget) StateOf(streamID string) (string, error) {
	return "", errNotImplemented
}

// headerSnapshot is the serialized form written by Snapshot.
type headerSnapshot struct {
	Config    BudgetConfig
	Exchanges []HeaderExchange
	Fields    map[string][]HeaderField
	Used      int64
	Stats     HeaderStats
}

// marshalHeaderSnapshot encodes a snapshot.
func marshalHeaderSnapshot(snap headerSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validBudgetConfig reports whether the bounds are usable.
func validBudgetConfig(cfg BudgetConfig) bool {
	return cfg.MaxStreams > 0 && cfg.MaxBytes > 0 &&
		cfg.MaxFields > 0 && cfg.WindowBytes > 0
}
