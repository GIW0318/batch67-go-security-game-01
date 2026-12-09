package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the audit chain.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrBadSnapshot     = errors.New("malformed checkpoint")
	ErrEntryBudget     = errors.New("entry budget exhausted")
	ErrPayloadTooLarge = errors.New("payload too large")
	ErrChainBroken     = errors.New("chain broken")
)

// ChainConfig bounds one audit chain.
type ChainConfig struct {
	MaxEntries      int
	MaxPayloadBytes int
	MaxActorBytes   int
}

// Entry is one append-only audit record.
type Entry struct {
	Seq      uint64
	Actor    string
	Action   string
	Payload  string
	PrevHash string
	Hash     string
}

// ChainStats counts the activity of one audit chain.
type ChainStats struct {
	Entries       int
	Appended      uint64
	Rejected      uint64
	Verifications uint64
	AppendHashes  uint64
	Restores      uint64
}

// AuditHashChain stores an append-only hash-linked audit log.
type AuditHashChain struct {
	mu      sync.Mutex
	cfg     ChainConfig
	entries []Entry
	tail    string
	stats   ChainStats
}

// NewAuditHashChain builds an empty chain with the given bounds.
func NewAuditHashChain(cfg ChainConfig) *AuditHashChain {
	return &AuditHashChain{cfg: cfg}
}

// Config returns the bounds the chain was built with.
func (c *AuditHashChain) Config() ChainConfig {
	return c.cfg
}

// Configure replaces the bounds used by later appends.
func (c *AuditHashChain) Configure(cfg ChainConfig) error {
	return errNotImplemented
}

// Append records one audited action and links it to the current chain tail.
func (c *AuditHashChain) Append(actor, action, payload string) (Entry, error) {
	return Entry{}, errNotImplemented
}

// VerifyChain checks every link from genesis to the current tail.
func (c *AuditHashChain) VerifyChain() error {
	return errNotImplemented
}

// Head returns the newest entry.
func (c *AuditHashChain) Head() (Entry, bool) {
	return Entry{}, false
}

// EntryAt returns the entry with one sequence number.
func (c *AuditHashChain) EntryAt(seq uint64) (Entry, bool) {
	return Entry{}, false
}

// Len reports how many entries the chain holds.
func (c *AuditHashChain) Len() int {
	return 0
}

// ChainDigest returns the digest of the current tail.
func (c *AuditHashChain) ChainDigest() (string, bool) {
	return "", false
}

// Stats reports the counters of the chain.
func (c *AuditHashChain) Stats() ChainStats {
	return ChainStats{}
}

// Snapshot exports the chain as opaque bytes.
func (c *AuditHashChain) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the chain with one exported earlier.
func (c *AuditHashChain) Restore(data []byte) error {
	return errNotImplemented
}
