package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"encoding/hex"
	"errors"
	"sync"
)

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

// ChainStats counts the activity of one chain.
type ChainStats struct {
	Entries       int
	Appended      uint64
	Rejected      uint64
	Verifications uint64
	AppendHashes  uint64
	Restores      uint64
}

// checkpointPayload is the gob-encoded body of one checkpoint.
type checkpointPayload struct {
	Config  ChainConfig
	Entries []Entry
	Tail    string
}

const (
	checkpointMagic    = "AUDITCHN"
	checkpointHeader   = 8 + 8
	checkpointDigest   = sha256.Size
	checkpointOverhead = checkpointHeader + checkpointDigest
)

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
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds used by later appends.
func (c *AuditHashChain) Configure(cfg ChainConfig) error {
	if err := validateConfig(cfg); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	return nil
}

func validateConfig(cfg ChainConfig) error {
	if cfg.MaxEntries <= 0 || cfg.MaxPayloadBytes < 0 || cfg.MaxActorBytes < 0 {
		return ErrInvalidArgument
	}
	return nil
}

// computeEntryHash derives the digest of one record. It is the single hash
// computation an append is allowed to perform.
func computeEntryHash(entry Entry) string {
	hasher := sha256.New()
	writeHashField := func(value string) {
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(value)))
		hasher.Write(length[:])
		hasher.Write([]byte(value))
	}
	var seq [8]byte
	binary.BigEndian.PutUint64(seq[:], entry.Seq)
	hasher.Write(seq[:])
	writeHashField(entry.Actor)
	writeHashField(entry.Action)
	writeHashField(entry.Payload)
	writeHashField(entry.PrevHash)
	return hex.EncodeToString(hasher.Sum(nil))
}

// Append records one audited action and links it to the current chain tail.
func (c *AuditHashChain) Append(actor, action, payload string) (Entry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if actor == "" || action == "" {
		c.stats.Rejected++
		return Entry{}, ErrInvalidArgument
	}
	if len(actor) > c.cfg.MaxActorBytes {
		c.stats.Rejected++
		return Entry{}, ErrInvalidArgument
	}
	if len(payload) > c.cfg.MaxPayloadBytes {
		c.stats.Rejected++
		return Entry{}, ErrPayloadTooLarge
	}
	if len(c.entries) >= c.cfg.MaxEntries {
		c.stats.Rejected++
		return Entry{}, ErrEntryBudget
	}

	entry := Entry{
		Seq:      uint64(len(c.entries)) + 1,
		Actor:    actor,
		Action:   action,
		Payload:  payload,
		PrevHash: c.tail,
	}
	entry.Hash = computeEntryHash(entry)
	c.stats.AppendHashes++

	c.entries = append(c.entries, entry)
	c.tail = entry.Hash
	c.stats.Appended++
	c.stats.Entries = len(c.entries)
	return entry, nil
}

// relink verifies the links of the given entries and returns their tail hash.
// The empty chain verifies successfully with the empty genesis marker.
func relink(entries []Entry) (string, error) {
	prev := ""
	for index, entry := range entries {
		if entry.Seq != uint64(index)+1 {
			return "", ErrChainBroken
		}
		if entry.PrevHash != prev {
			return "", ErrChainBroken
		}
		if entry.Hash == "" || computeEntryHash(entry) != entry.Hash {
			return "", ErrChainBroken
		}
		prev = entry.Hash
	}
	return prev, nil
}

// VerifyChain checks every link from genesis to the current tail.
func (c *AuditHashChain) VerifyChain() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.stats.Verifications++
	tail, err := relink(c.entries)
	if err != nil {
		return err
	}
	if tail != c.tail {
		return ErrChainBroken
	}
	return nil
}

// Head returns the newest entry.
func (c *AuditHashChain) Head() (Entry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) == 0 {
		return Entry{}, false
	}
	return c.entries[len(c.entries)-1], true
}

// EntryAt returns the entry with one sequence number.
func (c *AuditHashChain) EntryAt(seq uint64) (Entry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if seq == 0 || seq > uint64(len(c.entries)) {
		return Entry{}, false
	}
	entry := c.entries[seq-1]
	if entry.Seq != seq {
		return Entry{}, false
	}
	return entry, true
}

// Len reports how many entries the chain holds.
func (c *AuditHashChain) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// ChainDigest returns the digest of the current tail.
func (c *AuditHashChain) ChainDigest() (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) == 0 {
		return "", false
	}
	return c.tail, true
}

// Stats reports the counters of the chain.
func (c *AuditHashChain) Stats() ChainStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Entries = len(c.entries)
	return stats
}

// Snapshot exports the chain as opaque bytes.
func (c *AuditHashChain) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	body := checkpointPayload{
		Config:  c.cfg,
		Entries: append([]Entry(nil), c.entries...),
		Tail:    c.tail,
	}
	var buffer bytes.Buffer
	if err := gob.NewEncoder(&buffer).Encode(&body); err != nil {
		return nil, err
	}

	data := make([]byte, checkpointOverhead+buffer.Len())
	copy(data, checkpointMagic)
	binary.BigEndian.PutUint64(data[8:16], uint64(buffer.Len()))
	digest := sha256.Sum256(buffer.Bytes())
	copy(data[checkpointHeader:checkpointHeader+checkpointDigest], digest[:])
	copy(data[checkpointOverhead:], buffer.Bytes())
	return data, nil
}

// Restore replaces the chain with one exported earlier. The supplied
// checkpoint is fully validated before any state is touched, so a rejected
// restore leaves the existing chain untouched.
func (c *AuditHashChain) Restore(data []byte) error {
	payload, err := parseCheckpoint(data)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.cfg = payload.Config
	c.entries = payload.Entries
	c.tail = payload.Tail
	c.stats = ChainStats{
		Entries:  len(payload.Entries),
		Restores: 1,
	}
	return nil
}

func parseCheckpoint(data []byte) (checkpointPayload, error) {
	var payload checkpointPayload
	if len(data) < checkpointOverhead {
		return payload, ErrBadSnapshot
	}
	if string(data[:8]) != checkpointMagic {
		return payload, ErrBadSnapshot
	}
	bodyLength := binary.BigEndian.Uint64(data[8:16])
	if uint64(len(data)) != checkpointOverhead+bodyLength {
		return payload, ErrBadSnapshot
	}
	body := data[checkpointOverhead:]
	recordedDigest := data[checkpointHeader : checkpointHeader+checkpointDigest]
	actualDigest := sha256.Sum256(body)
	if !bytes.Equal(recordedDigest, actualDigest[:]) {
		return payload, ErrBadSnapshot
	}

	decoder := gob.NewDecoder(bytes.NewReader(body))
	if err := decoder.Decode(&payload); err != nil {
		return checkpointPayload{}, ErrBadSnapshot
	}
	if err := validateConfig(payload.Config); err != nil {
		return checkpointPayload{}, ErrBadSnapshot
	}
	if len(payload.Entries) > payload.Config.MaxEntries {
		return checkpointPayload{}, ErrBadSnapshot
	}
	for _, entry := range payload.Entries {
		if entry.Actor == "" || entry.Action == "" ||
			len(entry.Actor) > payload.Config.MaxActorBytes ||
			len(entry.Payload) > payload.Config.MaxPayloadBytes {
			return checkpointPayload{}, ErrBadSnapshot
		}
	}
	tail, err := relink(payload.Entries)
	if err != nil {
		return checkpointPayload{}, ErrBadSnapshot
	}
	if tail != payload.Tail {
		return checkpointPayload{}, ErrBadSnapshot
	}
	return payload, nil
}
