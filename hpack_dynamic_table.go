package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the header table.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrEntryTooLarge   = errors.New("entry exceeds the table size")
	ErrIndexOutOfRange = errors.New("index out of range")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// HPACKConfig bounds one dynamic header table.
type HPACKConfig struct {
	MaxSize    int
	MaxEntries int
}

// HeaderField is one dynamic table entry.
type HeaderField struct {
	Name  string
	Value string
	Size  int
	Index int
}

// HPACKStats counts the activity of one table.
type HPACKStats struct {
	Inserts  int
	Evicted  int
	Removals int
	Searches int
	Rejected int
	Entries  int
	Size     int
}

// HPACKTable keeps header fields in insertion order with a byte sized budget
// and an entry count budget.
type HPACKTable struct {
	cfg    HPACKConfig
	mu     sync.Mutex
	fields []HeaderField
	size   int
	stats  HPACKStats
}

// NewHPACKTable builds an empty table with the given bounds.
func NewHPACKTable(cfg HPACKConfig) *HPACKTable {
	return &HPACKTable{cfg: cfg}
}

// Configure replaces the bounds of the table.
func (t *HPACKTable) Configure(cfg HPACKConfig) error {
	return errNotImplemented
}

// Config returns the bounds the table was built with.
func (t *HPACKTable) Config() HPACKConfig {
	return t.cfg
}

// Insert adds one field as the newest entry, evicting older entries as needed.
func (t *HPACKTable) Insert(name, value string) (HeaderField, error) {
	return HeaderField{}, errNotImplemented
}

// At returns the field at a one-based index, newest first.
func (t *HPACKTable) At(index int) (HeaderField, bool) {
	return HeaderField{}, false
}

// Search returns the fields whose name matches, newest first.
func (t *HPACKTable) Search(name string) []HeaderField {
	return nil
}

// Remove drops the field at a one-based index and renumbers the rest.
func (t *HPACKTable) Remove(index int) error {
	return errNotImplemented
}

// SetMaxSize replaces the byte budget, evicting oldest fields until it fits.
func (t *HPACKTable) SetMaxSize(n int) error {
	return errNotImplemented
}

// MaxSize returns the configured byte budget.
func (t *HPACKTable) MaxSize() int {
	return 0
}

// Size reports the bytes currently held by the table.
func (t *HPACKTable) Size() int {
	return 0
}

// Len reports how many fields the table holds.
func (t *HPACKTable) Len() int {
	return 0
}

// EvictOldest drops up to n oldest fields and reports how many were dropped.
func (t *HPACKTable) EvictOldest(n int) int {
	return 0
}

// Clear drops every field.
func (t *HPACKTable) Clear() error {
	return errNotImplemented
}

// Stats reports the counters of the table.
func (t *HPACKTable) Stats() HPACKStats {
	return HPACKStats{}
}

// Snapshot exports the fields and counters.
func (t *HPACKTable) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole table state with a snapshot.
func (t *HPACKTable) Restore(data []byte) error {
	return errNotImplemented
}

// Reset clears the table and its counters.
func (t *HPACKTable) Reset() error {
	return errNotImplemented
}

// Usage reports how many fields the table holds.
func (t *HPACKTable) Usage() int {
	return 0
}

// Entries returns every field, newest first.
func (t *HPACKTable) Entries() []HeaderField {
	return nil
}

// Oldest returns the oldest field still in the table.
func (t *HPACKTable) Oldest() (HeaderField, bool) {
	return HeaderField{}, false
}

// Newest returns the most recently inserted field.
func (t *HPACKTable) Newest() (HeaderField, bool) {
	return HeaderField{}, false
}

// Find reports the one-based index of an exact name and value pair.
func (t *HPACKTable) Find(name, value string) (int, bool) {
	return 0, false
}

// FieldSize reports the accounting size of one name and value pair.
func (t *HPACKTable) FieldSize(name, value string) int {
	return 0
}

// hpackSnapshot is the serialized form written by Snapshot.
type hpackSnapshot struct {
	Config HPACKConfig
	Fields []HeaderField
	Size   int
	Stats  HPACKStats
}

// marshalHPACKSnapshot encodes a snapshot.
func marshalHPACKSnapshot(snap hpackSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validHPACKConfig reports whether the bounds are usable.
func validHPACKConfig(cfg HPACKConfig) bool {
	return cfg.MaxSize > 0 && cfg.MaxEntries > 0
}
