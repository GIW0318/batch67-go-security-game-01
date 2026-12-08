package task

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported while driving one simultaneous authentication exchange.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrPeerNotFound    = errors.New("peer not found")
	ErrPeerBudget      = errors.New("peer budget exhausted")
	ErrGroupRejected   = errors.New("group not allowed")
	ErrInvalidScalar   = errors.New("invalid scalar")
	ErrInvalidElement  = errors.New("invalid element")
	ErrStateMismatch   = errors.New("exchange state does not allow the operation")
	ErrConfirmMismatch = errors.New("confirm value mismatch")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Exchange states kept per source address.
const (
	StateIdle           = "idle"
	StateTokenIssued    = "token-issued"
	StateCommitAccepted = "commit-accepted"
	StateAuthenticated  = "authenticated"
	StateAborted        = "aborted"
)

// Reasons recorded on commit and confirm verdicts.
const (
	ReasonTokenIssued  = "token-issued"
	ReasonTokenReplay  = "token-replay"
	ReasonAttemptLimit = "attempt-limit"
	ReasonCommitOK     = "commit-ok"
	ReasonConfirmOK    = "confirm-ok"
	ReasonConfirmFail  = "confirm-mismatch"
)

// SaeConfig bounds one gate.
type SaeConfig struct {
	MaxAttempts   int
	MaxPeers      int
	MaxPMKEntries int
	PMKLifetime   int
	ScalarSize    int
	ElementSize   int
	AllowedGroups []uint16
}

// AntiFloodToken is the one-time token handed to one source address.
type AntiFloodToken struct {
	Value      string
	Address    string
	Epoch      uint64
	Generation uint64
}

// CommitMessage is one commit frame carried by a source address.
type CommitMessage struct {
	Token   string
	Group   uint16
	Scalar  []byte
	Element []byte
}

// CommitVerdict is the disposition of one commit frame.
type CommitVerdict struct {
	Accepted      bool
	Computed      bool
	TokenReissued bool
	Token         AntiFloodToken
	Reason        string
	Attempts      int
}

// ConfirmVerdict is the disposition of one confirm frame.
type ConfirmVerdict struct {
	Authenticated bool
	Reason        string
	Generation    uint64
	PMKCached     bool
}

// PeerSnapshot is the externally visible state of one source address.
type PeerSnapshot struct {
	Address       string
	State         string
	Generation    uint64
	Attempts      int
	Group         uint16
	HasCommit     bool
	Authenticated bool
	ComputePasses int
	ScalarOps     uint64
	ElementOps    uint64
}

// PMKEntry is one cached pairwise master key record.
type PMKEntry struct {
	Address      string
	KeyID        string
	Generation   uint64
	CreatedEpoch uint64
	order        uint64
}

// SaeStats counts the activity of one gate.
type SaeStats struct {
	Peers          int
	TokensIssued   int
	Attempts       int
	Computed       int
	TokenReplays   int
	GroupRejects   int
	InvalidCommits int
	ConfirmSuccess int
	ConfirmFailure int
	PMKCached      int
	PMKExpired     int
	PMKEvicted     int
	ScalarOps      uint64
	ElementOps     uint64
}

// OperationCounters is the instrumented scalar/element work charged to one
// address or to the whole gate.
type OperationCounters struct {
	ComputePasses int
	ScalarOps     uint64
	ElementOps    uint64
}

// SaeCommitConfirmGate owns the exchange records of every source address and
// the pairwise master key cache.
type SaeCommitConfirmGate struct {
	cfg   SaeConfig
	mu    sync.Mutex
	epoch uint64
	peers map[string]*saePeer
	pmks  map[string]PMKEntry
	seq   uint64
	stats SaeStats
}

// saePeer is the internal exchange record of one source address.
type saePeer struct {
	address       string
	state         string
	generation    uint64
	token         string
	tokenUsed     bool
	tokenEpoch    uint64
	attempts      int
	group         uint16
	scalar        []byte
	element       []byte
	authenticated bool
	computePasses int
	scalarOps     uint64
	elementOps    uint64
}

// NewSaeCommitConfirmGate builds an empty gate with the given bounds.
func NewSaeCommitConfirmGate(cfg SaeConfig) *SaeCommitConfirmGate {
	return &SaeCommitConfirmGate{
		cfg:   cfg,
		peers: make(map[string]*saePeer),
		pmks:  make(map[string]PMKEntry),
	}
}

// Config returns the bounds the gate was built with.
func (g *SaeCommitConfirmGate) Config() SaeConfig { return g.cfg }

// AllowedGroups returns a copy of the groups the gate accepts.
func (g *SaeCommitConfirmGate) AllowedGroups() []uint16 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.cfg.AllowedGroups) == 0 {
		return nil
	}
	return append([]uint16(nil), g.cfg.AllowedGroups...)
}

// Begin starts a new exchange generation for one source address and issues
// its one-time token. The per-address attempt budget is cumulative across
// generations and is only cleared by ResetPeer.
func (g *SaeCommitConfirmGate) Begin(address string) (AntiFloodToken, error) {
	if !validAddress(address) {
		return AntiFloodToken{}, ErrInvalidArgument
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	peer := g.peers[address]
	if peer == nil {
		if g.cfg.MaxPeers > 0 && len(g.peers) >= g.cfg.MaxPeers {
			return AntiFloodToken{}, ErrPeerBudget
		}
		peer = &saePeer{address: address, state: StateTokenIssued}
		g.peers[address] = peer
	}

	token := g.rotateTokenLocked(peer)
	peer.state = StateTokenIssued
	peer.group = 0
	peer.scalar = nil
	peer.element = nil
	peer.authenticated = false
	return token, nil
}

// SubmitCommit takes one commit frame, first checking the anti-flood token
// generation and the group whitelist. Scalar/element computation is reached
// only after every pre-computation gate and every required validation passes.
func (g *SaeCommitConfirmGate) SubmitCommit(address string, msg CommitMessage) (CommitVerdict, error) {
	if !validAddress(address) {
		return CommitVerdict{}, ErrInvalidArgument
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	peer := g.peers[address]
	if peer == nil {
		return CommitVerdict{}, ErrPeerNotFound
	}

	peer.attempts++
	g.stats.Attempts++
	attempt := peer.attempts

	// Budget interception: the (MaxAttempts+1)-th consecutive frame for the
	// address is stopped before any token/crypto work.
	if g.cfg.MaxAttempts > 0 && attempt > g.cfg.MaxAttempts {
		token := g.rotateTokenLocked(peer)
		return CommitVerdict{
			TokenReissued: true,
			Token:         token,
			Reason:        ReasonAttemptLimit,
			Attempts:      attempt,
		}, nil
	}

	// Token generation / one-time interception. A replayed or superseded
	// token never reaches the scalar/element stage.
	if !g.activeTokenUsableLocked(peer, msg.Token) {
		g.stats.TokenReplays++
		token := g.tokenForRejectionLocked(peer, msg.Token)
		return CommitVerdict{
			TokenReissued: true,
			Token:         token,
			Reason:        ReasonTokenReplay,
			Attempts:      attempt,
		}, nil
	}
	peer.tokenUsed = true

	// Only a live (token-issued or commit-accepted) exchange accepts a
	// commit; aborted/authenticated records require a fresh Begin.
	if peer.state != StateTokenIssued && peer.state != StateCommitAccepted {
		return CommitVerdict{Attempts: attempt}, ErrStateMismatch
	}

	// Group whitelist interception: an out-of-set group aborts the exchange
	// instead of silently downgrading to a default strength.
	if !groupAllowed(g.cfg.AllowedGroups, msg.Group) {
		g.abortPeerLocked(peer)
		g.stats.GroupRejects++
		return CommitVerdict{Attempts: attempt}, ErrGroupRejected
	}

	// Required structural validation of the scalar and element. Early
	// interception must never skip these checks.
	if err := validateScalarFrame(msg.Scalar, g.cfg.ScalarSize); err != nil {
		g.abortPeerLocked(peer)
		g.stats.InvalidCommits++
		return CommitVerdict{Attempts: attempt}, err
	}
	if err := validateElementFrame(msg.Element, g.cfg.ElementSize); err != nil {
		g.abortPeerLocked(peer)
		g.stats.InvalidCommits++
		return CommitVerdict{Attempts: attempt}, err
	}

	// The single place scalar/element operations are charged.
	g.computeCommitLocked(peer, msg)

	peer.group = msg.Group
	peer.scalar = append([]byte(nil), msg.Scalar...)
	peer.element = append([]byte(nil), msg.Element...)
	peer.state = StateCommitAccepted
	g.stats.Computed++

	return CommitVerdict{
		Accepted: true,
		Computed: true,
		Reason:   ReasonCommitOK,
		Attempts: attempt,
	}, nil
}

// DeriveConfirm returns the confirm value the recorded commit must produce.
func (g *SaeCommitConfirmGate) DeriveConfirm(address string) ([]byte, error) {
	if !validAddress(address) {
		return nil, ErrInvalidArgument
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	peer := g.peers[address]
	if peer == nil {
		return nil, ErrPeerNotFound
	}
	if peer.state != StateCommitAccepted || len(peer.scalar) == 0 || len(peer.element) == 0 {
		return nil, ErrStateMismatch
	}
	return deriveConfirmValue(peer), nil
}

// Confirm takes the confirm frame and authenticates the exchange. A mismatch
// aborts the exchange and wipes every temporary commitment so the recorded
// scalar/element can never be reused by a later frame.
func (g *SaeCommitConfirmGate) Confirm(address string, value []byte) (ConfirmVerdict, error) {
	if !validAddress(address) {
		return ConfirmVerdict{}, ErrInvalidArgument
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	peer := g.peers[address]
	if peer == nil {
		return ConfirmVerdict{}, ErrPeerNotFound
	}
	if peer.state != StateCommitAccepted || len(peer.scalar) == 0 || len(peer.element) == 0 {
		return ConfirmVerdict{Reason: ReasonConfirmFail}, ErrStateMismatch
	}

	expected := deriveConfirmValue(peer)
	if subtle.ConstantTimeCompare(value, expected) != 1 {
		g.stats.ConfirmFailure++
		g.abortPeerLocked(peer)
		return ConfirmVerdict{Reason: ReasonConfirmFail}, ErrConfirmMismatch
	}

	g.stats.ConfirmSuccess++
	g.cachePMKLocked(peer)
	peer.state = StateAuthenticated
	peer.authenticated = true

	return ConfirmVerdict{
		Authenticated: true,
		Reason:        ReasonConfirmOK,
		Generation:    peer.generation,
		PMKCached:     true,
	}, nil
}

// PeerState reports the exchange record of one source address.
func (g *SaeCommitConfirmGate) PeerState(address string) (PeerSnapshot, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	peer, ok := g.peers[address]
	if !ok {
		return PeerSnapshot{}, false
	}
	return PeerSnapshot{
		Address:       peer.address,
		State:         peer.state,
		Generation:    peer.generation,
		Attempts:      peer.attempts,
		Group:         peer.group,
		HasCommit:     len(peer.scalar) > 0 && len(peer.element) > 0,
		Authenticated: peer.authenticated,
		ComputePasses: peer.computePasses,
		ScalarOps:     peer.scalarOps,
		ElementOps:    peer.elementOps,
	}, true
}

// OperationCounters returns the instrumented scalar/element cost charged to
// one address.
func (g *SaeCommitConfirmGate) OperationCounters(address string) (OperationCounters, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	peer, ok := g.peers[address]
	if !ok {
		return OperationCounters{}, false
	}
	return OperationCounters{
		ComputePasses: peer.computePasses,
		ScalarOps:     peer.scalarOps,
		ElementOps:    peer.elementOps,
	}, true
}

// OperationTotals returns the gate-wide instrumented scalar/element cost.
func (g *SaeCommitConfirmGate) OperationTotals() OperationCounters {
	g.mu.Lock()
	defer g.mu.Unlock()
	return OperationCounters{
		ComputePasses: g.stats.Computed,
		ScalarOps:     g.stats.ScalarOps,
		ElementOps:    g.stats.ElementOps,
	}
}

// ResetPeer drops the exchange record and attempt counter of one address.
// It is idempotent and does not remove an independently cached PMK.
func (g *SaeCommitConfirmGate) ResetPeer(address string) error {
	if !validAddress(address) {
		return ErrInvalidArgument
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.peers, address)
	return nil
}

// AdvanceEpoch moves the logical epoch forward and expires old PMK records.
func (g *SaeCommitConfirmGate) AdvanceEpoch() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.epoch++
	g.sweepPMKsLocked()
	return g.epoch
}

// Epoch returns the current logical epoch.
func (g *SaeCommitConfirmGate) Epoch() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.epoch
}

// PMK returns the cached pairwise master key of one address when it is still
// within its lifetime.
func (g *SaeCommitConfirmGate) PMK(address string) (PMKEntry, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepPMKsLocked()
	entry, ok := g.pmks[address]
	return entry, ok
}

// PMKCount reports how many unexpired cache entries exist.
func (g *SaeCommitConfirmGate) PMKCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepPMKsLocked()
	return len(g.pmks)
}

// Stats reports the counters of the gate.
func (g *SaeCommitConfirmGate) Stats() SaeStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepPMKsLocked()
	stats := g.stats
	stats.Peers = len(g.peers)
	return stats
}

// Snapshot exports every exchange record, cache entry and counter.
func (g *SaeCommitConfirmGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweepPMKsLocked()

	peers := make([]saePeer, 0, len(g.peers))
	for _, peer := range g.peers {
		copied := *peer
		copied.scalar = append([]byte(nil), peer.scalar...)
		copied.element = append([]byte(nil), peer.element...)
		peers = append(peers, copied)
	}
	pmks := make([]PMKEntry, 0, len(g.pmks))
	for _, entry := range g.pmks {
		pmks = append(pmks, entry)
	}
	snapshot := saeSnapshot{
		Config: g.cfg,
		Epoch:  g.epoch,
		Peers:  peers,
		PMKs:   pmks,
		Seq:    g.seq,
		Stats:  g.stats,
	}
	return marshalSaeSnapshot(snapshot)
}

// Restore replaces the whole gate state with a snapshot. A malformed or
// inconsistent snapshot is rejected atomically and leaves the live gate
// untouched.
func (g *SaeCommitConfirmGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snapshot saeSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshot(snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}

	peers := make(map[string]*saePeer, len(snapshot.Peers))
	for i := range snapshot.Peers {
		peer := snapshot.Peers[i]
		peer.scalar = append([]byte(nil), snapshot.Peers[i].scalar...)
		peer.element = append([]byte(nil), snapshot.Peers[i].element...)
		peers[peer.address] = &peer
	}
	pmks := make(map[string]PMKEntry, len(snapshot.PMKs))
	for i, entry := range snapshot.PMKs {
		entry.order = uint64(i + 1)
		pmks[entry.Address] = entry
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg = snapshot.Config
	g.epoch = snapshot.Epoch
	g.peers = peers
	g.pmks = pmks
	g.seq = snapshot.Seq
	g.stats = snapshot.Stats
	return nil
}

// ---- internal helpers (callers hold g.mu) ----

func validAddress(address string) bool {
	return strings.TrimSpace(address) != ""
}

func groupAllowed(allowed []uint16, group uint16) bool {
	for _, candidate := range allowed {
		if candidate == group {
			return true
		}
	}
	return false
}

func validateScalarFrame(scalar []byte, size int) error {
	if size <= 0 || len(scalar) != size {
		return fmt.Errorf("%w: scalar length %d, want %d", ErrInvalidScalar, len(scalar), size)
	}
	for _, word := range scalar {
		if word != 0 {
			return nil
		}
	}
	return fmt.Errorf("%w: scalar is all zero", ErrInvalidScalar)
}

func validateElementFrame(element []byte, size int) error {
	if size <= 0 || len(element) != size {
		return fmt.Errorf("%w: element length %d, want %d", ErrInvalidElement, len(element), size)
	}
	for _, word := range element {
		if word != 0 {
			return nil
		}
	}
	return fmt.Errorf("%w: element is the degenerate zero element", ErrInvalidElement)
}

// activeTokenUsableLocked reports whether presented is the peer's current,
// unused token issued at the current epoch.
func (g *SaeCommitConfirmGate) activeTokenUsableLocked(peer *saePeer, presented string) bool {
	return presented != "" &&
		presented == peer.token &&
		!peer.tokenUsed &&
		peer.tokenEpoch == g.epoch
}

// rotateTokenLocked mints the next generation token for the peer and records
// the issued token in the gate counters.
func (g *SaeCommitConfirmGate) rotateTokenLocked(peer *saePeer) AntiFloodToken {
	peer.generation++
	peer.token = nextTokenValue(peer.address, peer.generation)
	peer.tokenEpoch = g.epoch
	peer.tokenUsed = false
	g.stats.TokensIssued++
	return AntiFloodToken{
		Value:      peer.token,
		Address:    peer.address,
		Epoch:      peer.tokenEpoch,
		Generation: peer.generation,
	}
}

// tokenForRejectionLocked selects the token returned on a failed token gate.
// A stale/unknown value is answered with the still-active token; replaying
// the burned active token or using an epoch-expired token rotates a fresh
// generation.
func (g *SaeCommitConfirmGate) tokenForRejectionLocked(peer *saePeer, presented string) AntiFloodToken {
	active := AntiFloodToken{
		Value:      peer.token,
		Address:    peer.address,
		Epoch:      peer.tokenEpoch,
		Generation: peer.generation,
	}
	if presented == peer.token {
		return g.rotateTokenLocked(peer)
	}
	if peer.tokenUsed || peer.tokenEpoch != g.epoch {
		return g.rotateTokenLocked(peer)
	}
	return active
}

// abortPeerLocked terminates the exchange and removes every temporary
// commitment material so a later frame cannot reuse it.
func (g *SaeCommitConfirmGate) abortPeerLocked(peer *saePeer) {
	peer.state = StateAborted
	peer.group = 0
	peer.scalar = nil
	peer.element = nil
}

// computeCommitLocked runs the instrumented scalar and element work. It is
// invoked only after token, group and frame validation have all passed.
func (g *SaeCommitConfirmGate) computeCommitLocked(peer *saePeer, msg CommitMessage) {
	acc := uint64(0x9e3779b97f4a7c15)
	for i := 0; i < g.cfg.ScalarSize; i++ {
		acc = scalarStep(acc, msg.Scalar[i], uint64(i))
		peer.scalarOps++
		g.stats.ScalarOps++
	}
	for i := 0; i < g.cfg.ElementSize; i++ {
		acc = elementStep(acc, msg.Element[i], uint64(i))
		peer.elementOps++
		g.stats.ElementOps++
	}
	_ = acc
	peer.computePasses++
}

func scalarStep(acc uint64, word byte, index uint64) uint64 {
	x := acc ^ uint64(word) ^ (index*0x9e3779b97f4a7c15 + 0x9e3779b97f4a7c15)
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

func elementStep(acc uint64, word byte, index uint64) uint64 {
	x := acc*0x100000001b3 ^ uint64(word) ^ (index<<8 + 0x1b3)
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	return x
}

// cachePMKLocked stores the PMK for an authenticated address, enforcing the
// entry bound by evicting the oldest record (epoch then insertion order).
func (g *SaeCommitConfirmGate) cachePMKLocked(peer *saePeer) PMKEntry {
	g.sweepPMKsLocked()
	if g.cfg.MaxPMKEntries > 0 {
		if _, exists := g.pmks[peer.address]; !exists && len(g.pmks) >= g.cfg.MaxPMKEntries {
			if oldest := g.oldestPMKAddressLocked(); oldest != "" {
				delete(g.pmks, oldest)
				g.stats.PMKEvicted++
			}
		}
	}

	g.seq++
	entry := PMKEntry{
		Address:      peer.address,
		KeyID:        fmt.Sprintf("pmk-e%d-s%d-g%d", g.epoch, g.seq, peer.generation),
		Generation:   peer.generation,
		CreatedEpoch: g.epoch,
		order:        g.seq,
	}
	g.pmks[peer.address] = entry
	g.stats.PMKCached++
	return entry
}

func (g *SaeCommitConfirmGate) oldestPMKAddressLocked() string {
	oldestAddress := ""
	var oldest PMKEntry
	for address, entry := range g.pmks {
		if oldestAddress == "" || pmkLess(entry, oldest) {
			oldestAddress = address
			oldest = entry
		}
	}
	return oldestAddress
}

func pmkLess(a, b PMKEntry) bool {
	if a.CreatedEpoch != b.CreatedEpoch {
		return a.CreatedEpoch < b.CreatedEpoch
	}
	if a.order != b.order {
		return a.order < b.order
	}
	return a.Address < b.Address
}

// sweepPMKsLocked removes PMK records past their configured lifetime.
func (g *SaeCommitConfirmGate) sweepPMKsLocked() {
	lifetime := g.cfg.PMKLifetime
	for address, entry := range g.pmks {
		if lifetime <= 0 || g.epoch-entry.CreatedEpoch >= uint64(lifetime) {
			delete(g.pmks, address)
			g.stats.PMKExpired++
		}
	}
}

// validateSnapshot checks a decoded snapshot before it replaces live state.
func validateSnapshot(snapshot saeSnapshot) error {
	cfg := snapshot.Config
	if cfg.MaxAttempts < 0 || cfg.MaxPeers < 0 || cfg.MaxPMKEntries < 0 ||
		cfg.PMKLifetime < 0 || cfg.ScalarSize <= 0 || cfg.ElementSize <= 0 {
		return errors.New("configuration bounds out of range")
	}
	if len(cfg.AllowedGroups) == 0 {
		return errors.New("allowed group set is empty")
	}
	seen := make(map[string]struct{}, len(snapshot.Peers))
	for _, peer := range snapshot.Peers {
		if !validAddress(peer.address) {
			return errors.New("peer with blank address")
		}
		if _, dup := seen[peer.address]; dup {
			return errors.New("duplicate peer record")
		}
		seen[peer.address] = struct{}{}
		switch peer.state {
		case StateIdle, StateTokenIssued, StateCommitAccepted, StateAuthenticated, StateAborted:
		default:
			return fmt.Errorf("unknown peer state %q", peer.state)
		}
		if len(peer.scalar) != 0 && len(peer.scalar) != cfg.ScalarSize {
			return errors.New("scalar size does not match configuration")
		}
		if len(peer.element) != 0 && len(peer.element) != cfg.ElementSize {
			return errors.New("element size does not match configuration")
		}
	}
	return nil
}

// saeSnapshot is the serialized form written by Snapshot.
type saeSnapshot struct {
	Config SaeConfig
	Epoch  uint64
	Peers  []saePeer
	PMKs   []PMKEntry
	Seq    uint64
	Stats  SaeStats
}

// deriveConfirmValue derives the confirm value of one recorded exchange.
func deriveConfirmValue(peer *saePeer) []byte {
	h := sha256.New()
	var header [8]byte
	binary.BigEndian.PutUint64(header[:], peer.generation)
	h.Write(header[:])
	h.Write([]byte(peer.address))
	h.Write(peer.scalar)
	h.Write(peer.element)
	var group [2]byte
	binary.BigEndian.PutUint16(group[:], peer.group)
	h.Write(group[:])
	return h.Sum(nil)
}

// marshalSaeSnapshot encodes a snapshot.
func marshalSaeSnapshot(snap saeSnapshot) ([]byte, error) {
	snap.Peers = append([]saePeer(nil), snap.Peers...)
	sort.Slice(snap.PMKs, func(i, j int) bool {
		if snap.PMKs[i].CreatedEpoch != snap.PMKs[j].CreatedEpoch {
			return snap.PMKs[i].CreatedEpoch < snap.PMKs[j].CreatedEpoch
		}
		return snap.PMKs[i].Address < snap.PMKs[j].Address
	})
	return json.Marshal(snap)
}

// nextTokenValue renders the token value of one exchange generation.
func nextTokenValue(address string, generation uint64) string {
	return fmt.Sprintf("%s:%d", address, generation)
}

// saePeerJSON is the serializable DTO for an exchange record. saePeer fields
// are unexported on purpose (internal state), so the snapshot encoder needs
// explicit JSON conversion; []byte fields use encoding/json's base64 form.
type saePeerJSON struct {
	Address       string `json:"address"`
	State         string `json:"state"`
	Generation    uint64 `json:"generation"`
	Token         string `json:"token"`
	TokenUsed     bool   `json:"tokenUsed"`
	TokenEpoch    uint64 `json:"tokenEpoch"`
	Attempts      int    `json:"attempts"`
	Group         uint16 `json:"group"`
	Scalar        []byte `json:"scalar"`
	Element       []byte `json:"element"`
	Authenticated bool   `json:"authenticated"`
	ComputePasses int    `json:"computePasses"`
	ScalarOps     uint64 `json:"scalarOps"`
	ElementOps    uint64 `json:"elementOps"`
}

// MarshalJSON encodes the internal peer record for Snapshot.
func (p saePeer) MarshalJSON() ([]byte, error) {
	return json.Marshal(saePeerJSON{
		Address:       p.address,
		State:         p.state,
		Generation:    p.generation,
		Token:         p.token,
		TokenUsed:     p.tokenUsed,
		TokenEpoch:    p.tokenEpoch,
		Attempts:      p.attempts,
		Group:         p.group,
		Scalar:        p.scalar,
		Element:       p.element,
		Authenticated: p.authenticated,
		ComputePasses: p.computePasses,
		ScalarOps:     p.scalarOps,
		ElementOps:    p.elementOps,
	})
}

// UnmarshalJSON restores an internal peer record from a snapshot.
func (p *saePeer) UnmarshalJSON(data []byte) error {
	var dto saePeerJSON
	if err := json.Unmarshal(data, &dto); err != nil {
		return err
	}
	p.address = dto.Address
	p.state = dto.State
	p.generation = dto.Generation
	p.token = dto.Token
	p.tokenUsed = dto.TokenUsed
	p.tokenEpoch = dto.TokenEpoch
	p.attempts = dto.Attempts
	p.group = dto.Group
	p.scalar = dto.Scalar
	p.element = dto.Element
	p.authenticated = dto.Authenticated
	p.computePasses = dto.ComputePasses
	p.scalarOps = dto.ScalarOps
	p.elementOps = dto.ElementOps
	return nil
}
