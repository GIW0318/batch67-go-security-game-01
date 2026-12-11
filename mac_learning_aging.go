package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the forwarding table.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrMacNotFound     = errors.New("mac entry not found")
	ErrMacStatic       = errors.New("mac entry is pinned")
	ErrTableFull       = errors.New("forwarding table capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// MacConfig bounds one forwarding table.
type MacConfig struct {
	MaxEntries int
	AgingTicks int64
}

// MacEntry is the externally visible state of one learned address.
type MacEntry struct {
	MAC      string
	Port     string
	Static   bool
	LastSeen int64
	Moves    int
}

// MacStats counts the activity of one forwarding table.
type MacStats struct {
	Entries   int
	Static    int
	Dynamic   int
	Learned   int
	Refreshed int
	Moved     int
	Aged      int
	Flushed   int
	Rejected  int
}

// MacTable learns source addresses on ports, tracks moves and ages out idle
// dynamic entries while keeping pinned entries in place.
type MacTable struct {
	cfg     MacConfig
	mu      sync.Mutex
	entries map[string]*macEntry
	order   []string
	stats   MacStats
}

// macEntry is one address and the state kept next to its public view.
type macEntry struct {
	entry MacEntry
}

// NewMacTable builds an empty table with the given bounds.
func NewMacTable(cfg MacConfig) *MacTable {
	return &MacTable{
		cfg:     cfg,
		entries: make(map[string]*macEntry),
	}
}

// Configure replaces the bounds of the table.
func (m *MacTable) Configure(cfg MacConfig) error {
	return errNotImplemented
}

// Config returns the bounds the table was built with.
func (m *MacTable) Config() MacConfig {
	return m.cfg
}

// Learn records an address seen on a port at the given tick.
func (m *MacTable) Learn(mac, port string, tick int64) (MacEntry, error) {
	return MacEntry{}, errNotImplemented
}

// Pin protects one entry from aging and port moves.
func (m *MacTable) Pin(mac string) error {
	return errNotImplemented
}

// Unpin removes the protection from one entry.
func (m *MacTable) Unpin(mac string) error {
	return errNotImplemented
}

// Lookup returns the entry of one address.
func (m *MacTable) Lookup(mac string) (MacEntry, bool) {
	return MacEntry{}, false
}

// PortOf reports the port of one address.
func (m *MacTable) PortOf(mac string) (string, bool) {
	return "", false
}

// Forget removes one entry.
func (m *MacTable) Forget(mac string) error {
	return errNotImplemented
}

// Age drops dynamic entries idle beyond the aging window.
func (m *MacTable) Age(tick int64) int {
	return 0
}

// MovesOf reports how often one address changed ports.
func (m *MacTable) MovesOf(mac string) int {
	return 0
}

// Entries returns every entry in insertion order.
func (m *MacTable) Entries() []MacEntry {
	return nil
}

// Usage reports how many entries the table holds.
func (m *MacTable) Usage() int {
	return 0
}

// Stats reports the counters of the table.
func (m *MacTable) Stats() MacStats {
	return MacStats{}
}

// Snapshot exports the entries and counters.
func (m *MacTable) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole table state with a snapshot.
func (m *MacTable) Restore(data []byte) error {
	return errNotImplemented
}

// Reset clears the table and its counters.
func (m *MacTable) Reset() error {
	return errNotImplemented
}

// SetAging replaces the aging window.
func (m *MacTable) SetAging(ticks int64) error {
	return errNotImplemented
}

// Aging returns the configured aging window.
func (m *MacTable) Aging() int64 {
	return 0
}

// Order lists learned addresses in insertion order.
func (m *MacTable) Order() []string {
	return nil
}

// FlushPort removes the dynamic entries learned on one port.
func (m *MacTable) FlushPort(port string) int {
	return 0
}

// StaticCount reports how many entries are pinned.
func (m *MacTable) StaticCount() int {
	return 0
}

// IsStatic reports whether one entry is pinned.
func (m *MacTable) IsStatic(mac string) bool {
	return false
}

// macSnapshot is the serialized form written by Snapshot.
type macSnapshot struct {
	Config  MacConfig
	Entries []MacEntry
	Stats   MacStats
}

// marshalMacSnapshot encodes a snapshot.
func marshalMacSnapshot(snap macSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validMacConfig reports whether the bounds are usable.
func validMacConfig(cfg MacConfig) bool {
	return cfg.MaxEntries > 0 && cfg.AgingTicks > 0
}
