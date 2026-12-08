package task

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported while building and verifying authenticated chunks.
var (
	ErrInvalidConfig     = errors.New("invalid auth config")
	ErrInvalidKey        = errors.New("invalid shared key")
	ErrKeyExists         = errors.New("shared key already registered")
	ErrKeyUnknown        = errors.New("shared key id is unknown")
	ErrKeyNotActive      = errors.New("shared key is not the active signing key")
	ErrKeyExpired        = errors.New("shared key lifetime elapsed")
	ErrInvalidPacket     = errors.New("invalid packet")
	ErrAuthMissing       = errors.New("packet has no auth chunk")
	ErrAlgorithmMismatch = errors.New("auth algorithm is not negotiated")
	ErrCoverageMismatch  = errors.New("auth coverage does not match the block order")
	ErrAuthFailed        = errors.New("auth chunk hmac mismatch")
	ErrOverBudget        = errors.New("packet or key budget exceeded")
	ErrBadSnapshot       = errors.New("malformed association snapshot")
)

// negotiatedAlgorithm is the only digest this association speaks.
const negotiatedAlgorithm = "hmac-sha256"

// maxCoverageBits bounds the block count a coverage bitmask can describe.
const maxCoverageBits = 32

// BlockType is the chunk type of one block inside a packet.
type BlockType uint8

// Block types understood by the association.
const (
	BlockData BlockType = iota + 1
	BlockControl
	BlockHeartbeat
)

// Block is one chunk carried inside a packet.
type Block struct {
	Type    BlockType
	Payload string
}

// AuthChunk authenticates the blocks that follow the declared start index.
type AuthChunk struct {
	KeyID      uint16
	Algorithm  string
	StartIndex int
	Coverage   uint32
	HMAC       string
}

// Packet is a block sequence with an optional leading auth chunk.
type Packet struct {
	Blocks []Block
	Auth   *AuthChunk
}

// SharedKey is one negotiated key with its identifier and generation.
type SharedKey struct {
	ID         uint16
	Secret     string
	Generation int
	Retired    bool
}

// VerifyResult reports what a successful verification delivered.
type VerifyResult struct {
	Delivered  int
	Covered    int
	KeyID      uint16
	Generation int
}

// AuthConfig carries the negotiated algorithm and every hard limit.
type AuthConfig struct {
	Algorithm       string
	MaxKeys         int
	MaxPacketBlocks int
	MaxUnauthBlocks int
	MaxAuthLength   int
	KeyLifetime     int64
}

// AuthStats reports key table size and packet counters.
type AuthStats struct {
	Keys            int
	PacketsSigned   int
	PacketsVerified int
	PacketsDropped  int
	Retransmits     int
	ActiveKey       uint16
}

func (c AuthConfig) check() error {
	if c.Algorithm != negotiatedAlgorithm {
		return ErrInvalidConfig
	}
	if c.MaxKeys <= 0 || c.MaxPacketBlocks <= 0 || c.MaxUnauthBlocks < 0 ||
		c.MaxAuthLength <= 0 || c.KeyLifetime <= 0 {
		return ErrInvalidConfig
	}
	return nil
}

// keyEntry is one table row: the shared key plus its registration time.
type keyEntry struct {
	key     SharedKey
	addedAt int64
}

// SctpAuthChunks owns the shared key table and authenticates block sequences.
type SctpAuthChunks struct {
	cfg AuthConfig
	mu  sync.Mutex

	now      int64
	keys     map[uint16]keyEntry
	activeID uint16
	nextGen  int

	signed   int
	verified int
	dropped  int
	retrans  int
}

// NewSctpAuthChunks builds an empty association with the given limits.
func NewSctpAuthChunks(cfg AuthConfig) *SctpAuthChunks {
	return &SctpAuthChunks{
		cfg:     cfg,
		keys:    make(map[uint16]keyEntry),
		nextGen: 1,
	}
}

// Config returns the limits the association was built with.
func (s *SctpAuthChunks) Config() AuthConfig {
	return s.cfg
}

// SetNow moves the logical clock used for key lifetime checks.
func (s *SctpAuthChunks) SetNow(now int64) {
	s.mu.Lock()
	s.now = now
	s.mu.Unlock()
}

// AddKey registers one shared key and makes the first key the active one.
func (s *SctpAuthChunks) AddKey(id uint16, secret string) error {
	if id == 0 || secret == "" {
		return ErrInvalidKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.cfg.check(); err != nil {
		return err
	}
	if _, ok := s.keys[id]; ok {
		return ErrKeyExists
	}
	if len(s.keys) >= s.cfg.MaxKeys {
		return ErrOverBudget
	}
	s.keys[id] = keyEntry{
		key:     SharedKey{ID: id, Secret: secret, Generation: s.nextGen},
		addedAt: s.now,
	}
	s.nextGen++
	if s.activeID == 0 {
		s.activeID = id
	}
	return nil
}

// RetireKey marks one key verify-only.
func (s *SctpAuthChunks) RetireKey(id uint16) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.keys[id]
	if !ok {
		return ErrKeyUnknown
	}
	entry.key.Retired = true
	s.keys[id] = entry
	if s.activeID == id {
		s.activeID = 0
	}
	return nil
}

// Keys returns the key table ordered by key id.
func (s *SctpAuthChunks) Keys() []SharedKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SharedKey, 0, len(s.keys))
	for _, entry := range s.keys {
		out = append(out, entry.key)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ActiveKey returns the id of the signing key, or zero when none is active.
func (s *SctpAuthChunks) ActiveKey() uint16 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeID
}

// RotateKey promotes one key to the active signing key.
func (s *SctpAuthChunks) RotateKey(id uint16) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.keys[id]; !ok {
		return ErrKeyUnknown
	}
	for keyID, entry := range s.keys {
		entry.key.Retired = keyID != id
		s.keys[keyID] = entry
	}
	s.activeID = id
	return nil
}

// coverageMask computes the bitmask of authenticated (non-heartbeat) blocks
// at or after start. ok is false when start falls outside the block sequence.
func coverageMask(blocks []Block, start int) (mask uint32, ok bool) {
	if start < 0 || start > len(blocks) || len(blocks)-start > maxCoverageBits {
		return 0, false
	}
	for i := start; i < len(blocks); i++ {
		if blocks[i].Type != BlockHeartbeat {
			mask |= 1 << uint(i-start)
		}
	}
	return mask, true
}

func countUnauth(blocks []Block) int {
	n := 0
	for _, b := range blocks {
		if b.Type == BlockHeartbeat {
			n++
		}
	}
	return n
}

func popcount(mask uint32) int {
	n := 0
	for mask != 0 {
		mask &= mask - 1
		n++
	}
	return n
}

// computeHMAC derives the auth chunk digest over the declared coverage window.
func computeHMAC(secret, algorithm string, startIndex int, coverage uint32, blocks []Block) string {
	mac := hmac.New(sha256.New, []byte(secret))
	var buf [8]byte
	binary.BigEndian.PutUint32(buf[:4], uint32(len(algorithm)))
	mac.Write(buf[:4])
	mac.Write([]byte(algorithm))
	binary.BigEndian.PutUint64(buf[:8], uint64(int64(startIndex)))
	mac.Write(buf[:8])
	binary.BigEndian.PutUint32(buf[:4], coverage)
	mac.Write(buf[:4])
	for i := startIndex; i < len(blocks) && i-startIndex < maxCoverageBits; i++ {
		if coverage&(1<<uint(i-startIndex)) == 0 {
			continue
		}
		buf[0] = byte(blocks[i].Type)
		mac.Write(buf[:1])
		binary.BigEndian.PutUint32(buf[:4], uint32(len(blocks[i].Payload)))
		mac.Write(buf[:4])
		mac.Write([]byte(blocks[i].Payload))
	}
	return hex.EncodeToString(mac.Sum(nil))
}

// buildLocked assembles an authenticated packet; the caller holds s.mu.
func (s *SctpAuthChunks) buildLocked(blocks []Block, keyID uint16) (Packet, error) {
	if len(blocks) == 0 {
		return Packet{}, ErrInvalidPacket
	}
	unauth := countUnauth(blocks)
	if unauth == len(blocks) {
		return Packet{}, ErrInvalidPacket
	}
	if len(blocks) > s.cfg.MaxPacketBlocks || unauth > s.cfg.MaxUnauthBlocks ||
		len(blocks) > maxCoverageBits {
		return Packet{}, ErrOverBudget
	}
	entry, ok := s.keys[keyID]
	if !ok {
		return Packet{}, ErrKeyUnknown
	}
	if keyID != s.activeID || entry.key.Retired {
		return Packet{}, ErrKeyNotActive
	}
	if s.now-entry.addedAt >= s.cfg.KeyLifetime {
		return Packet{}, ErrKeyExpired
	}
	coverage, _ := coverageMask(blocks, 0)
	digest := computeHMAC(entry.key.Secret, s.cfg.Algorithm, 0, coverage, blocks)
	if len(digest) > s.cfg.MaxAuthLength {
		return Packet{}, ErrOverBudget
	}
	out := make([]Block, len(blocks))
	copy(out, blocks)
	return Packet{
		Blocks: out,
		Auth: &AuthChunk{
			KeyID:      keyID,
			Algorithm:  s.cfg.Algorithm,
			StartIndex: 0,
			Coverage:   coverage,
			HMAC:       digest,
		},
	}, nil
}

// Build constructs an authenticated packet for the given blocks.
func (s *SctpAuthChunks) Build(blocks []Block, keyID uint16) (Packet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.cfg.check(); err != nil {
		return Packet{}, err
	}
	packet, err := s.buildLocked(blocks, keyID)
	if err != nil {
		return Packet{}, err
	}
	s.signed++
	return packet, nil
}

// Verify checks the auth chunk and recomputes the hmac over the block order.
func (s *SctpAuthChunks) Verify(p Packet) (VerifyResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.cfg.check(); err != nil {
		return VerifyResult{}, err
	}
	drop := func(err error) (VerifyResult, error) {
		s.dropped++
		return VerifyResult{}, err
	}
	if p.Auth == nil {
		return drop(ErrAuthMissing)
	}
	if len(p.Blocks) > s.cfg.MaxPacketBlocks || len(p.Auth.HMAC) > s.cfg.MaxAuthLength {
		return drop(ErrOverBudget)
	}
	// Single key-table traversal: one map lookup per verification.
	entry, ok := s.keys[p.Auth.KeyID]
	if !ok {
		return drop(ErrKeyUnknown)
	}
	if p.Auth.Algorithm != s.cfg.Algorithm {
		return drop(ErrAlgorithmMismatch)
	}
	if countUnauth(p.Blocks) > s.cfg.MaxUnauthBlocks {
		return drop(ErrOverBudget)
	}
	mask, ok := coverageMask(p.Blocks, p.Auth.StartIndex)
	if !ok || mask == 0 || mask != p.Auth.Coverage {
		return drop(ErrCoverageMismatch)
	}
	expect := computeHMAC(entry.key.Secret, p.Auth.Algorithm, p.Auth.StartIndex, p.Auth.Coverage, p.Blocks)
	if !hmac.Equal([]byte(expect), []byte(p.Auth.HMAC)) {
		return drop(ErrAuthFailed)
	}
	s.verified++
	return VerifyResult{
		Delivered:  len(p.Blocks),
		Covered:    popcount(mask),
		KeyID:      entry.key.ID,
		Generation: entry.key.Generation,
	}, nil
}

// Retransmit rebuilds the auth chunk with the active key for a resent block.
func (s *SctpAuthChunks) Retransmit(p Packet, index int) (Packet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.cfg.check(); err != nil {
		return Packet{}, err
	}
	if index < 0 || index >= len(p.Blocks) {
		return Packet{}, ErrInvalidPacket
	}
	if s.activeID == 0 {
		return Packet{}, ErrKeyNotActive
	}
	packet, err := s.buildLocked(p.Blocks, s.activeID)
	if err != nil {
		return Packet{}, err
	}
	s.retrans++
	return packet, nil
}

// FlushWindow clears the receive window and removes retired keys.
func (s *SctpAuthChunks) FlushWindow() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for id, entry := range s.keys {
		if entry.key.Retired {
			delete(s.keys, id)
			removed++
		}
	}
	return removed, nil
}

// Stats reports key table size and packet counters.
func (s *SctpAuthChunks) Stats() AuthStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return AuthStats{
		Keys:            len(s.keys),
		PacketsSigned:   s.signed,
		PacketsVerified: s.verified,
		PacketsDropped:  s.dropped,
		Retransmits:     s.retrans,
		ActiveKey:       s.activeID,
	}
}

type snapshotKey struct {
	ID         uint16 `json:"id"`
	Secret     string `json:"secret"`
	Generation int    `json:"generation"`
	Retired    bool   `json:"retired"`
	AddedAt    int64  `json:"added_at"`
}

type snapshot struct {
	Config      AuthConfig    `json:"config"`
	Keys        []snapshotKey `json:"keys"`
	ActiveID    uint16        `json:"active_id"`
	Now         int64         `json:"now"`
	NextGen     int           `json:"next_gen"`
	Signed      int           `json:"signed"`
	Verified    int           `json:"verified"`
	Dropped     int           `json:"dropped"`
	Retransmits int           `json:"retransmits"`
}

// Snapshot exports the key table, active key, logical clock and counters.
func (s *SctpAuthChunks) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := snapshot{
		Config:      s.cfg,
		ActiveID:    s.activeID,
		Now:         s.now,
		NextGen:     s.nextGen,
		Signed:      s.signed,
		Verified:    s.verified,
		Dropped:     s.dropped,
		Retransmits: s.retrans,
	}
	for _, entry := range s.keys {
		snap.Keys = append(snap.Keys, snapshotKey{
			ID:         entry.key.ID,
			Secret:     entry.key.Secret,
			Generation: entry.key.Generation,
			Retired:    entry.key.Retired,
			AddedAt:    entry.addedAt,
		})
	}
	sort.Slice(snap.Keys, func(i, j int) bool { return snap.Keys[i].ID < snap.Keys[j].ID })
	return json.Marshal(snap)
}

// Restore replaces the whole association state from a snapshot. A restarted
// association has no active signing key: every restored key is verify-only
// until an explicit RotateKey promotes one.
func (s *SctpAuthChunks) Restore(data []byte) error {
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if err := snap.Config.check(); err != nil {
		return ErrBadSnapshot
	}
	if len(snap.Keys) > snap.Config.MaxKeys {
		return ErrBadSnapshot
	}
	keys := make(map[uint16]keyEntry, len(snap.Keys))
	maxGen := 0
	for _, k := range snap.Keys {
		if k.ID == 0 || k.Secret == "" || k.Generation <= 0 {
			return ErrBadSnapshot
		}
		if _, dup := keys[k.ID]; dup {
			return ErrBadSnapshot
		}
		keys[k.ID] = keyEntry{
			key:     SharedKey{ID: k.ID, Secret: k.Secret, Generation: k.Generation, Retired: true},
			addedAt: k.AddedAt,
		}
		if k.Generation > maxGen {
			maxGen = k.Generation
		}
	}
	nextGen := snap.NextGen
	if nextGen < maxGen+1 {
		nextGen = maxGen + 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = snap.Config
	s.keys = keys
	s.activeID = 0
	s.now = snap.Now
	s.nextGen = nextGen
	s.signed = snap.Signed
	s.verified = snap.Verified
	s.dropped = snap.Dropped
	s.retrans = snap.Retransmits
	return nil
}
