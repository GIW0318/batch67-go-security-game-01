package task

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
)

// Errors reported while receiving commits, redeeming anti-clogging tokens and
// exchanging confirmations for simultaneous authentication of equals.
var (
	ErrInvalidPeer       = errors.New("invalid peer address")
	ErrUnknownGroup      = errors.New("group not in allowed set")
	ErrWeakGroup         = errors.New("weak group proposal rejected")
	ErrBadElement        = errors.New("group element outside legal subgroup")
	ErrCommitNotFound    = errors.New("commit not received for peer")
	ErrCommitConflict    = errors.New("different commit already recorded for peer")
	ErrCommitBudget      = errors.New("pending commit budget exhausted")
	ErrGroupBudget       = errors.New("group element budget exhausted")
	ErrTokenBudget       = errors.New("token budget for window exhausted")
	ErrTokenMismatch     = errors.New("anti-clogging token does not match source")
	ErrTokenExpired      = errors.New("anti-clogging token outside current window")
	ErrTokenReused       = errors.New("anti-clogging token already redeemed")
	ErrStateViolation    = errors.New("state transition not allowed")
	ErrConfirmMismatch   = errors.New("confirm value does not cover both commits")
	ErrFailureBudget     = errors.New("failure budget exhausted for peer")
	ErrAlreadyAssociated = errors.New("peer already associated")
	ErrPeerNotFound      = errors.New("peer not tracked")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Peer lifecycle states surfaced through State and SaeCommit.State.
const (
	stateCommitReceived = "commit_received"
	stateTokenIssued    = "token_issued"
	stateCommitAccepted = "commit_accepted"
	stateAssociated     = "associated"
	stateClosed         = "closed"
)

// SaeGroup describes one allowed group with decimal encoded parameters.
type SaeGroup struct {
	ID string
	P  string
	Q  string
	G  string
}

// SaeConfig carries the allowed group set, the weak group denylist and the
// hard limits applied to pending commits, tokens, failures and group work.
type SaeConfig struct {
	Groups             []SaeGroup
	WeakGroups         []string
	TokenWindow        int64
	MaxTokensPerWindow int
	MaxPendingCommits  int
	MaxFailures        int
	MaxGroupOps        int
}

// SaeCommit is the commit frame recorded for one peer.
type SaeCommit struct {
	Peer    string
	Group   string
	Element string
	State   string
}

// SaeToken is an anti-clogging token derived from the peer address and the
// current time window.
type SaeToken struct {
	Peer   string
	Value  string
	Window int64
}

// SaeMembership is the association record produced by this side.
type SaeMembership struct {
	Peer    string
	Group   string
	Element string
	Key     string
	Confirm string
	State   string
}

// SaeStats reports association and rejection counters.
type SaeStats struct {
	Associations    int
	TokensIssued    int
	TokensRejected  int
	CommitsAccepted int
	GroupOps        int
	Pending         int
	Failures        int
}

type peerRecord struct {
	Peer     string `json:"peer"`
	Group    string `json:"group"`
	Element  string `json:"element"`
	State    string `json:"state"`
	Key      string `json:"key,omitempty"`
	Confirm  string `json:"confirm,omitempty"`
	Failures int    `json:"failures"`
	Blocked  bool   `json:"blocked"`
}

type tokenRecord struct {
	Value    string `json:"value"`
	Peer     string `json:"peer"`
	Window   int64  `json:"window"`
	Commit   string `json:"commit"`
	Consumed bool   `json:"consumed"`
}

type snapshotData struct {
	Version      int                     `json:"version"`
	Now          int64                   `json:"now"`
	Stats        SaeStats                `json:"stats"`
	Peers        map[string]*peerRecord  `json:"peers"`
	Tokens       map[string]*tokenRecord `json:"tokens"`
	TokenWindows map[int64]int           `json:"token_windows"`
	GroupWindows map[int64]int           `json:"group_windows"`
	ElementCache map[string]bool         `json:"element_cache"`
}

// SaeCommitExchange runs simultaneous authentication of equals: it records
// commits, hands out anti-clogging tokens, validates group elements and
// advances peers to a confirmed association.
//
// All exported operations are serialized by a single mutex so that token
// redemption, commit pinning and the confirm transition are atomic even under
// concurrent reconnects and clock-window switches.
type SaeCommitExchange struct {
	cfg    SaeConfig
	now    int64
	mu     sync.Mutex
	groups map[string]SaeGroup

	peers  map[string]*peerRecord
	tokens map[string]*tokenRecord

	tokenWindows map[int64]int
	groupWindows map[int64]int
	elementCache map[string]bool

	pendingGauge int
	stats        SaeStats
}

// NewSaeCommitExchange builds an exchange with the permitted groups and limits.
func NewSaeCommitExchange(cfg SaeConfig) *SaeCommitExchange {
	groups := make(map[string]SaeGroup, len(cfg.Groups))
	for _, group := range cfg.Groups {
		groups[group.ID] = group
	}
	return &SaeCommitExchange{
		cfg:          cfg,
		groups:       groups,
		peers:        make(map[string]*peerRecord),
		tokens:       make(map[string]*tokenRecord),
		tokenWindows: make(map[int64]int),
		groupWindows: make(map[int64]int),
		elementCache: make(map[string]bool),
	}
}

// Config returns the group set and limits the exchange was built with.
func (s *SaeCommitExchange) Config() SaeConfig {
	return s.cfg
}

// SetNow moves the logical clock used for token windows.
func (s *SaeCommitExchange) SetNow(now int64) {
	s.mu.Lock()
	s.now = now
	s.mu.Unlock()
}

// windowOf maps a logical clock reading to the anti-clogging time window.
func windowOf(now, windowSize int64) int64 {
	if windowSize <= 0 {
		return 0
	}
	if now >= 0 {
		return now / windowSize
	}
	quotient := now / windowSize
	if now%windowSize != 0 {
		quotient--
	}
	return quotient
}

func validPeerAddress(peer string) bool {
	if peer == "" || len(peer) > 128 {
		return false
	}
	if strings.TrimSpace(peer) == "" {
		return false
	}
	for i := 0; i < len(peer); i++ {
		c := peer[i]
		if c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

func isDecimalDigits(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func commitFingerprint(groupID, element string) string {
	return groupID + "\x00" + element
}

func constantTimeEqual(left, right string) bool {
	return subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

// deriveKey is the deterministic key derivation both peers can run once the
// commit frame and the anti-clogging token are known. It is a hash KDF and
// performs no group-element arithmetic.
func deriveKey(groupID, element, token string) string {
	h := sha256.New()
	h.Write([]byte("gsb/batch67-go-safety-net-01/SAE/key/v1\x00"))
	h.Write([]byte(groupID))
	h.Write([]byte{0})
	h.Write([]byte(element))
	h.Write([]byte{0})
	h.Write([]byte(token))
	return hex.EncodeToString(h.Sum(nil))
}

// computeConfirm returns the confirmation value covering the peer identity,
// the pinned commit and the derived key.
func computeConfirm(peer, groupID, element, key string) string {
	h := sha256.New()
	h.Write([]byte("gsb/batch67-go-safety-net-01/SAE/confirm/v1\x00"))
	h.Write([]byte(peer))
	h.Write([]byte{0})
	h.Write([]byte(groupID))
	h.Write([]byte{0})
	h.Write([]byte(element))
	h.Write([]byte{0})
	h.Write([]byte(key))
	return hex.EncodeToString(h.Sum(nil))
}

func randomTokenValue() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate anti-clogging token: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

func isPendingState(state string) bool {
	switch state {
	case stateCommitReceived, stateTokenIssued, stateCommitAccepted:
		return true
	default:
		return false
	}
}

func (s *SaeCommitExchange) pendingCountLocked() int {
	pending := 0
	for _, peer := range s.peers {
		if isPendingState(peer.State) {
			pending++
		}
	}
	return pending
}

func (s *SaeCommitExchange) commitViewLocked(rec *peerRecord) SaeCommit {
	return SaeCommit{Peer: rec.Peer, Group: rec.Group, Element: rec.Element, State: rec.State}
}

func (s *SaeCommitExchange) membershipViewLocked(rec *peerRecord, state string) SaeMembership {
	return SaeMembership{
		Peer:    rec.Peer,
		Group:   rec.Group,
		Element: rec.Element,
		Key:     rec.Key,
		Confirm: rec.Confirm,
		State:   state,
	}
}

// validateElementLocked enforces decimal encoding, the [1,P-1] range, the
// explicit identity rejection and membership in the order-Q subgroup via
// e^Q == 1 (mod P). A verdict is cached per group and canonical residue so
// repeated or concurrent commits for the same element spend at most one
// group-element operation per distinct residue in a window. The caller must
// hold s.mu.
func (s *SaeCommitExchange) validateElementLocked(group SaeGroup, element string, window int64) error {
	if !isDecimalDigits(element) {
		return ErrBadElement
	}
	value, ok := new(big.Int).SetString(element, 10)
	if !ok {
		return ErrBadElement
	}
	modulus, okP := new(big.Int).SetString(strings.TrimSpace(group.P), 10)
	order, okQ := new(big.Int).SetString(strings.TrimSpace(group.Q), 10)
	if !okP || !okQ || modulus.Sign() <= 0 || order.Sign() <= 0 {
		return ErrBadElement
	}
	if value.Sign() <= 0 || value.Cmp(modulus) >= 0 {
		return ErrBadElement
	}
	if value.Cmp(big.NewInt(1)) == 0 {
		return ErrBadElement
	}

	cacheKey := group.ID + "\x00" + value.Text(10)
	if verdict, cached := s.elementCache[cacheKey]; cached {
		if !verdict {
			return ErrBadElement
		}
		return nil
	}

	if s.cfg.MaxGroupOps > 0 && s.groupWindows[window] >= s.cfg.MaxGroupOps {
		return ErrGroupBudget
	}

	member := new(big.Int).Exp(value, order, modulus).Cmp(big.NewInt(1)) == 0
	s.groupWindows[window]++
	s.stats.GroupOps++
	s.elementCache[cacheKey] = member
	if !member {
		return ErrBadElement
	}
	return nil
}

// ReceiveCommit records the commit frame of one peer after checking the group
// set and the subgroup membership of the carried element.
//
// The first valid commit for an active peer is pinned: a later frame carrying
// a different commit is rejected with ErrCommitConflict and can never replace
// it. A frame carrying a degenerate or otherwise illegal element is rejected
// with ErrBadElement before any record is written. A peer that reached a
// terminal closed state may start a fresh session after a restart/reconnect.
func (s *SaeCommitExchange) ReceiveCommit(peer, groupID, element string) (SaeCommit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validPeerAddress(peer) {
		return SaeCommit{}, ErrInvalidPeer
	}
	if containsString(s.cfg.WeakGroups, groupID) {
		return SaeCommit{}, ErrWeakGroup
	}
	group, ok := s.groups[groupID]
	if !ok {
		return SaeCommit{}, ErrUnknownGroup
	}

	window := windowOf(s.now, s.cfg.TokenWindow)
	if err := s.validateElementLocked(group, element, window); err != nil {
		return SaeCommit{}, err
	}

	if existing, tracked := s.peers[peer]; tracked {
		if existing.Blocked {
			return SaeCommit{}, ErrFailureBudget
		}
		switch existing.State {
		case stateAssociated:
			return SaeCommit{}, ErrAlreadyAssociated
		case stateClosed:
			if s.cfg.MaxPendingCommits > 0 && s.pendingGauge >= s.cfg.MaxPendingCommits {
				return SaeCommit{}, ErrCommitBudget
			}
			existing.Group = groupID
			existing.Element = element
			existing.State = stateCommitReceived
			existing.Key = ""
			existing.Confirm = ""
			s.pendingGauge++
			s.stats.Pending = s.pendingGauge
			return s.commitViewLocked(existing), nil
		default:
			if existing.Group == groupID && existing.Element == element {
				return s.commitViewLocked(existing), nil
			}
			return SaeCommit{}, ErrCommitConflict
		}
	}

	if s.cfg.MaxPendingCommits > 0 && s.pendingGauge >= s.cfg.MaxPendingCommits {
		return SaeCommit{}, ErrCommitBudget
	}
	rec := &peerRecord{Peer: peer, Group: groupID, Element: element, State: stateCommitReceived}
	s.peers[peer] = rec
	s.pendingGauge++
	s.stats.Pending = s.pendingGauge
	return s.commitViewLocked(rec), nil
}

// IssueAntiCloggingToken returns a one-time random token bound to the peer
// address, the pinned commit and the current window without running any
// expensive group computation.
func (s *SaeCommitExchange) IssueAntiCloggingToken(peer string) (SaeToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validPeerAddress(peer) {
		return SaeToken{}, ErrInvalidPeer
	}
	rec, ok := s.peers[peer]
	if !ok {
		return SaeToken{}, ErrCommitNotFound
	}
	if rec.Blocked {
		return SaeToken{}, ErrFailureBudget
	}
	switch rec.State {
	case stateCommitReceived, stateTokenIssued:
	default:
		if rec.State == stateAssociated {
			return SaeToken{}, ErrAlreadyAssociated
		}
		return SaeToken{}, ErrStateViolation
	}

	window := windowOf(s.now, s.cfg.TokenWindow)
	if s.cfg.MaxTokensPerWindow > 0 && s.tokenWindows[window] >= s.cfg.MaxTokensPerWindow {
		s.stats.TokensRejected++
		return SaeToken{}, ErrTokenBudget
	}

	value, err := randomTokenValue()
	if err != nil {
		return SaeToken{}, err
	}
	for {
		if _, taken := s.tokens[value]; !taken {
			break
		}
		value, err = randomTokenValue()
		if err != nil {
			return SaeToken{}, err
		}
	}

	s.tokens[value] = &tokenRecord{
		Value:  value,
		Peer:   peer,
		Window: window,
		Commit: commitFingerprint(rec.Group, rec.Element),
	}
	s.tokenWindows[window]++
	s.stats.TokensIssued++
	rec.State = stateTokenIssued
	s.stats.Pending = s.pendingGauge
	return SaeToken{Peer: peer, Value: value, Window: window}, nil
}

// AcceptCommit redeems the token, re-checks the pinned element verdict and
// derives the shared key in one atomic step. Every token predicate (source
// binding, window freshness, one-time consumption and commit binding) is
// evaluated before any state mutation, so a rejected cross-source, stale or
// reused token neither consumes the credential nor advances the peer.
func (s *SaeCommitExchange) AcceptCommit(peer, tokenValue string) (SaeMembership, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validPeerAddress(peer) {
		return SaeMembership{}, ErrInvalidPeer
	}
	rec, ok := s.peers[peer]
	if !ok {
		return SaeMembership{}, ErrCommitNotFound
	}
	tok, ok := s.tokens[tokenValue]
	if !ok {
		s.stats.TokensRejected++
		return SaeMembership{}, ErrTokenMismatch
	}
	if tok.Peer != peer {
		s.stats.TokensRejected++
		return SaeMembership{}, ErrTokenMismatch
	}
	if tok.Consumed {
		s.stats.TokensRejected++
		return SaeMembership{}, ErrTokenReused
	}
	window := windowOf(s.now, s.cfg.TokenWindow)
	if tok.Window != window {
		s.stats.TokensRejected++
		return SaeMembership{}, ErrTokenExpired
	}
	if tok.Commit != commitFingerprint(rec.Group, rec.Element) {
		s.stats.TokensRejected++
		return SaeMembership{}, ErrCommitConflict
	}
	if rec.Blocked {
		return SaeMembership{}, ErrFailureBudget
	}
	switch rec.State {
	case stateCommitReceived, stateTokenIssued:
	default:
		return SaeMembership{}, ErrStateViolation
	}

	if group, ok := s.groups[rec.Group]; ok {
		if err := s.validateElementLocked(group, rec.Element, window); err != nil {
			return SaeMembership{}, err
		}
	}

	tok.Consumed = true
	s.stats.CommitsAccepted++

	key := deriveKey(rec.Group, rec.Element, tokenValue)
	confirm := computeConfirm(peer, rec.Group, rec.Element, key)
	rec.Key = key
	rec.Confirm = confirm
	rec.State = stateCommitAccepted
	s.stats.Pending = s.pendingGauge

	return s.membershipViewLocked(rec, stateCommitAccepted), nil
}

// DeriveKey is the deterministic key derivation both peers can run once the
// commit frame and the anti-clogging token are known.
func (s *SaeCommitExchange) DeriveKey(groupID, element, token string) string {
	return deriveKey(groupID, element, token)
}

// ConfirmValue returns the confirmation value this side expects for the peer.
func (s *SaeCommitExchange) ConfirmValue(peer string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.peers[peer]
	if !ok {
		return "", ErrPeerNotFound
	}
	if rec.Confirm == "" || (rec.State != stateCommitAccepted && rec.State != stateAssociated) {
		return "", ErrStateViolation
	}
	return rec.Confirm, nil
}

// ExchangeConfirm checks the confirmation frame and moves the peer to the
// associated state. A mismatch closes the session and drops the shared key;
// repeated mismatches across reconnects exhaust the per-peer failure budget.
func (s *SaeCommitExchange) ExchangeConfirm(peer, confirm string) (SaeMembership, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validPeerAddress(peer) {
		return SaeMembership{}, ErrInvalidPeer
	}
	rec, ok := s.peers[peer]
	if !ok {
		return SaeMembership{}, ErrPeerNotFound
	}

	switch rec.State {
	case stateAssociated:
		if constantTimeEqual(confirm, rec.Confirm) {
			return s.membershipViewLocked(rec, stateAssociated), nil
		}
		return SaeMembership{}, ErrConfirmMismatch
	case stateCommitAccepted:
		if constantTimeEqual(confirm, rec.Confirm) {
			rec.State = stateAssociated
			s.stats.Associations++
			s.pendingGauge--
			s.stats.Pending = s.pendingGauge
			return s.membershipViewLocked(rec, stateAssociated), nil
		}

		rec.Failures++
		s.stats.Failures++
		rec.State = stateClosed
		rec.Key = ""
		rec.Confirm = ""
		s.pendingGauge--
		s.stats.Pending = s.pendingGauge

		if s.cfg.MaxFailures > 0 && rec.Failures >= s.cfg.MaxFailures {
			rec.Blocked = true
			return SaeMembership{}, ErrFailureBudget
		}
		return SaeMembership{}, ErrConfirmMismatch
	default:
		return SaeMembership{}, ErrStateViolation
	}
}

// Disconnect closes the association of one peer and drops the shared key.
// Repeated disconnects of a tracked peer are idempotent; an unknown peer is
// reported with ErrPeerNotFound.
func (s *SaeCommitExchange) Disconnect(peer string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !validPeerAddress(peer) {
		return ErrInvalidPeer
	}
	rec, ok := s.peers[peer]
	if !ok {
		return ErrPeerNotFound
	}
	wasPending := isPendingState(rec.State)
	rec.State = stateClosed
	rec.Key = ""
	rec.Confirm = ""
	if wasPending {
		s.pendingGauge--
	}
	s.stats.Pending = s.pendingGauge
	return nil
}

// State returns the current state of one peer, or an empty string when the
// peer is not tracked.
func (s *SaeCommitExchange) State(peer string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec, ok := s.peers[peer]; ok {
		return rec.State
	}
	return ""
}

// Key returns the derived key of one accepted association.
func (s *SaeCommitExchange) Key(peer string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.peers[peer]
	if !ok || rec.Key == "" {
		return "", false
	}
	return rec.Key, true
}

// Commit returns the recorded commit frame of one peer.
func (s *SaeCommitExchange) Commit(peer string) (SaeCommit, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.peers[peer]
	if !ok {
		return SaeCommit{}, false
	}
	return s.commitViewLocked(rec), true
}

// Stats returns association and rejection counters.
func (s *SaeCommitExchange) Stats() SaeStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	stats := s.stats
	stats.Pending = s.pendingGauge
	return stats
}

// Snapshot serialises commits, tokens, counters, window accounting, the
// element verdict cache and the logical clock.
func (s *SaeCommitExchange) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	snap := snapshotData{
		Version:      1,
		Now:          s.now,
		Stats:        s.stats,
		Peers:        make(map[string]*peerRecord, len(s.peers)),
		Tokens:       make(map[string]*tokenRecord, len(s.tokens)),
		TokenWindows: make(map[int64]int, len(s.tokenWindows)),
		GroupWindows: make(map[int64]int, len(s.groupWindows)),
		ElementCache: make(map[string]bool, len(s.elementCache)),
	}
	for peer, rec := range s.peers {
		copied := *rec
		snap.Peers[peer] = &copied
	}
	for value, tok := range s.tokens {
		copied := *tok
		snap.Tokens[value] = &copied
	}
	for window, count := range s.tokenWindows {
		snap.TokenWindows[window] = count
	}
	for window, count := range s.groupWindows {
		snap.GroupWindows[window] = count
	}
	for key, verdict := range s.elementCache {
		snap.ElementCache[key] = verdict
	}
	return json.Marshal(snap)
}

// Restore replaces the state from a snapshot and rejects unrecognised or
// malformed loads without mutating the current state.
func (s *SaeCommitExchange) Restore(data []byte) error {
	var snap snapshotData
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if snap.Version != 1 || snap.Peers == nil || snap.Tokens == nil {
		return fmt.Errorf("%w: unsupported snapshot version or payload", ErrBadSnapshot)
	}
	for peer, rec := range snap.Peers {
		if rec == nil || rec.Peer != peer {
			return fmt.Errorf("%w: peer record mismatch", ErrBadSnapshot)
		}
	}
	for value, tok := range snap.Tokens {
		if tok == nil || tok.Value != value {
			return fmt.Errorf("%w: token record mismatch", ErrBadSnapshot)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.now = snap.Now
	s.stats = snap.Stats
	s.peers = snap.Peers
	s.tokens = snap.Tokens
	s.tokenWindows = snap.TokenWindows
	if s.tokenWindows == nil {
		s.tokenWindows = make(map[int64]int)
	}
	s.groupWindows = snap.GroupWindows
	if s.groupWindows == nil {
		s.groupWindows = make(map[int64]int)
	}
	s.elementCache = snap.ElementCache
	if s.elementCache == nil {
		s.elementCache = make(map[string]bool)
	}
	s.pendingGauge = s.pendingCountLocked()
	s.stats.Pending = s.pendingGauge
	return nil
}

// ResetFailures clears the failure counter of one peer without touching its
// association state.
func (s *SaeCommitExchange) ResetFailures(peer string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.peers[peer]
	if !ok {
		return ErrPeerNotFound
	}
	rec.Failures = 0
	rec.Blocked = false
	return nil
}
