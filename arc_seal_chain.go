package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxVerificationDepth = 20
	snapshotVersion      = 1
	bindingDomain        = "arc-seal-chain-binding-v1\x00"
)

// Errors reported while building and verifying an appended seal chain.
var (
	ErrInvalidRequest       = errors.New("invalid request")
	ErrChainNotFound        = errors.New("seal chain not found")
	ErrSealOrder            = errors.New("seal instance out of order")
	ErrDuplicateInstance    = errors.New("seal instance already present")
	ErrSealMissing          = errors.New("seal value missing")
	ErrAlgorithmUnsupported = errors.New("canonicalization algorithm not supported")
	ErrAlgorithmExists      = errors.New("canonicalization algorithm already registered")
	ErrAlgorithmBudget      = errors.New("canonicalization algorithm budget exhausted")
	ErrAuthBudget           = errors.New("authentication result budget exhausted")
	ErrSignatureBudget      = errors.New("message signature exceeds the byte budget")
	ErrDepthBudget          = errors.New("chain depth budget exhausted")
	ErrChainDigest          = errors.New("seal does not bind the previous seal digest")
	ErrChainEmpty           = errors.New("chain carries no seal instance")
	ErrStateViolation       = errors.New("chain state does not allow this operation")
	ErrBadSnapshot          = errors.New("malformed seal chain snapshot")
)

// ArcConfig carries the depth, entry and byte budgets of a seal chain.
type ArcConfig struct {
	MaxDepth          int
	MaxAuthResults    int
	MaxSignatureBytes int
	MaxAlgorithms     int
}

// ChainState describes how far one chain has progressed.
type ChainState int

const (
	// ChainOpen means seals may still be appended.
	ChainOpen ChainState = iota + 1
	// ChainVerified means every hop verified and the chain is trusted.
	ChainVerified
	// ChainBroken means at least one hop failed and results are untrusted.
	ChainBroken
)

// AuthResult is one authentication verdict carried by a seal instance.
type AuthResult struct {
	Method  string
	Verdict string
}

// SealInstance is one hop of an appended chain.
type SealInstance struct {
	Index            int
	InstanceID       string
	AuthResults      []AuthResult
	MessageSignature []byte
	Seal             []byte
	PrevSealDigest   []byte
	Algorithm        string
}

// ChainVerdict is the conclusion recorded for one chain.
type ChainVerdict struct {
	ChainID       string
	State         ChainState
	Trusted       bool
	Depth         int
	BrokenAt      int
	Reason        string
	MessageDigest string
	Generation    uint64
}

// ArcStats reports chain and seal counters.
type ArcStats struct {
	Chains   int
	Verified int
	Broken   int
	Appended int
	Rechecks int
}

type chainFailure struct {
	at     int
	reason string
}

type sealChain struct {
	id            string
	messageDigest string
	seals         []SealInstance
	instanceIDs   map[string]struct{}
	state         ChainState
	verdict       ChainVerdict
	hasVerdict    bool
	generation    uint64
	failure       *chainFailure
}

// ArcSealChain owns appended seal chains, supported algorithms and verdict
// caches.
type ArcSealChain struct {
	cfg    ArcConfig
	now    time.Time
	mu     sync.RWMutex
	nextID uint64

	algorithms map[string]struct{}
	chains     map[string]*sealChain

	verified int
	broken   int
	appended int
	rechecks int

	scans        int
	scanHops     int
	maxScanDepth int
}

// NewArcSealChain builds an empty chain registry.
func NewArcSealChain(cfg ArcConfig) *ArcSealChain {
	return &ArcSealChain{
		cfg:        cfg,
		algorithms: make(map[string]struct{}),
		chains:     make(map[string]*sealChain),
	}
}

// Config returns the limits the registry was built with.
func (a *ArcSealChain) Config() ArcConfig {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.cfg
}

// SetNow moves the module clock used for seal timestamps.
func (a *ArcSealChain) SetNow(now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.now = now
}

// RegisterAlgorithm adds one canonicalization algorithm to the supported set.
func (a *ArcSealChain) RegisterAlgorithm(name string) error {
	if strings.TrimSpace(name) == "" {
		return ErrInvalidRequest
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if a.algorithms == nil {
		a.algorithms = make(map[string]struct{})
	}
	if _, ok := a.algorithms[name]; ok {
		return ErrAlgorithmExists
	}
	if a.cfg.MaxAlgorithms > 0 && len(a.algorithms) >= a.cfg.MaxAlgorithms {
		return ErrAlgorithmBudget
	}
	a.algorithms[name] = struct{}{}
	return nil
}

// OpenChain starts an appendable chain for one canonical message digest.
func (a *ArcSealChain) OpenChain(messageDigest string) (string, error) {
	if strings.TrimSpace(messageDigest) == "" {
		return "", ErrInvalidRequest
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if a.chains == nil {
		a.chains = make(map[string]*sealChain)
	}

	var id string
	for {
		a.nextID++
		id = fmt.Sprintf("chain-%d", a.nextID)
		if _, exists := a.chains[id]; !exists {
			break
		}
	}

	a.chains[id] = &sealChain{
		id:            id,
		messageDigest: messageDigest,
		instanceIDs:   make(map[string]struct{}),
		state:         ChainOpen,
		generation:    1,
	}
	return id, nil
}

// Binding returns the digest the next seal of one chain must cover.
func (a *ArcSealChain) Binding(chainID string) ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	cs, ok := a.chains[chainID]
	if !ok {
		return nil, ErrChainNotFound
	}
	return bindingFor(cs.messageDigest, cs.seals, len(cs.seals)), nil
}

// AppendSeal appends one seal instance after checking order, identity and
// budgets.
func (a *ArcSealChain) AppendSeal(chainID string, inst SealInstance) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	cs, ok := a.chains[chainID]
	if !ok {
		return ErrChainNotFound
	}
	if cs.state != ChainOpen {
		return ErrStateViolation
	}

	expectedIndex := len(cs.seals) + 1
	if inst.Index != expectedIndex {
		return ErrSealOrder
	}

	if len(cs.seals) >= effectiveMaxDepth(a.cfg.MaxDepth) {
		a.failForDepthLocked(cs, expectedIndex)
		return ErrDepthBudget
	}

	if err := validateSealFields(a.cfg, a.algorithms, inst); err != nil {
		return err
	}
	if _, exists := cs.instanceIDs[inst.InstanceID]; exists {
		return ErrDuplicateInstance
	}

	expectedBinding := bindingFor(cs.messageDigest, cs.seals, len(cs.seals))
	if !bytes.Equal(inst.PrevSealDigest, expectedBinding) {
		return ErrChainDigest
	}

	cs.seals = append(cs.seals, copySealInstance(inst))
	cs.instanceIDs[inst.InstanceID] = struct{}{}
	cs.generation++
	a.appended++
	return nil
}

// Finalize verifies every hop of one chain and records the verdict.
func (a *ArcSealChain) Finalize(chainID string) (ChainVerdict, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	cs, ok := a.chains[chainID]
	if !ok {
		return ChainVerdict{}, ErrChainNotFound
	}
	if cs.hasVerdict {
		if cached, ok := cachedVerdict(cs, cs.messageDigest); ok {
			return cached, nil
		}
	}
	if len(cs.seals) == 0 {
		return ChainVerdict{}, ErrChainEmpty
	}

	verdict, hops := verifyChain(a.cfg, a.algorithms, cs, cs.messageDigest)
	a.recordScanLocked(hops)
	a.setVerdictLocked(cs, verdict)
	return verdict, nil
}

// Verdict returns the cached conclusion of one chain.
func (a *ArcSealChain) Verdict(chainID string) (ChainVerdict, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	cs, ok := a.chains[chainID]
	if !ok || !cs.hasVerdict {
		return ChainVerdict{}, false
	}
	return cs.verdict, true
}

// Chain returns a copy of the seal instances appended so far.
func (a *ArcSealChain) Chain(chainID string) ([]SealInstance, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	cs, ok := a.chains[chainID]
	if !ok {
		return nil, false
	}
	seals := make([]SealInstance, len(cs.seals))
	for i := range cs.seals {
		seals[i] = copySealInstance(cs.seals[i])
	}
	return seals, true
}

// Recheck revalidates one chain against a possibly changed message digest.
func (a *ArcSealChain) Recheck(chainID string, messageDigest string) (ChainVerdict, error) {
	if strings.TrimSpace(messageDigest) == "" {
		return ChainVerdict{}, ErrInvalidRequest
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	cs, ok := a.chains[chainID]
	if !ok {
		return ChainVerdict{}, ErrChainNotFound
	}
	a.rechecks++

	if cs.hasVerdict && cs.messageDigest == messageDigest {
		if cached, ok := cachedVerdict(cs, messageDigest); ok {
			return cached, nil
		}
	}
	if len(cs.seals) == 0 && cs.failure == nil {
		return ChainVerdict{}, ErrChainEmpty
	}

	cs.messageDigest = messageDigest
	verdict, hops := verifyChain(a.cfg, a.algorithms, cs, messageDigest)
	a.recordScanLocked(hops)
	a.setVerdictLocked(cs, verdict)
	return verdict, nil
}

// Stats reports chain and seal counters.
func (a *ArcSealChain) Stats() ArcStats {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return ArcStats{
		Chains:   len(a.chains),
		Verified: a.verified,
		Broken:   a.broken,
		Appended: a.appended,
		Rechecks: a.rechecks,
	}
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

type snapshotStats struct {
	Appended     int `json:"appended"`
	Rechecks     int `json:"rechecks"`
	Scans        int `json:"scans"`
	ScanHops     int `json:"scan_hops"`
	MaxScanDepth int `json:"max_scan_depth"`
}

type snapshotChain struct {
	ID            string           `json:"id"`
	MessageDigest string           `json:"message_digest"`
	Seals         []SealInstance   `json:"seals"`
	State         ChainState       `json:"state"`
	HasVerdict    bool             `json:"has_verdict"`
	Verdict       ChainVerdict     `json:"verdict"`
	Generation    uint64           `json:"generation"`
	Failure       *snapshotFailure `json:"failure,omitempty"`
}

type snapshotFailure struct {
	At     int    `json:"at"`
	Reason string `json:"reason"`
}

type snapshotPayload struct {
	Config     ArcConfig       `json:"config"`
	Now        time.Time       `json:"now"`
	NextID     uint64          `json:"next_id"`
	Algorithms []string        `json:"algorithms"`
	Chains     []snapshotChain `json:"chains"`
	Stats      snapshotStats   `json:"stats"`
}

// Snapshot exports chains, supported algorithms, verdicts and counters.
func (a *ArcSealChain) Snapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	payload := snapshotPayload{
		Config: a.cfg,
		Now:    a.now,
		NextID: a.nextID,
		Stats: snapshotStats{
			Appended:     a.appended,
			Rechecks:     a.rechecks,
			Scans:        a.scans,
			ScanHops:     a.scanHops,
			MaxScanDepth: a.maxScanDepth,
		},
	}
	payload.Algorithms = make([]string, 0, len(a.algorithms))
	for name := range a.algorithms {
		payload.Algorithms = append(payload.Algorithms, name)
	}
	sort.Strings(payload.Algorithms)

	payload.Chains = make([]snapshotChain, 0, len(a.chains))
	ids := make([]string, 0, len(a.chains))
	for id := range a.chains {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		cs := a.chains[id]
		sc := snapshotChain{
			ID:            cs.id,
			MessageDigest: cs.messageDigest,
			Seals:         make([]SealInstance, len(cs.seals)),
			State:         cs.state,
			HasVerdict:    cs.hasVerdict,
			Verdict:       cs.verdict,
			Generation:    cs.generation,
		}
		for i := range cs.seals {
			sc.Seals[i] = copySealInstance(cs.seals[i])
		}
		if cs.failure != nil {
			sc.Failure = &snapshotFailure{At: cs.failure.at, Reason: cs.failure.reason}
		}
		payload.Chains = append(payload.Chains, sc)
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	env := snapshotEnvelope{
		Version:  snapshotVersion,
		Payload:  json.RawMessage(raw),
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(env)
}

// Restore replaces the whole registry state from a snapshot.
func (a *ArcSealChain) Restore(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return fmt.Errorf("%w: empty snapshot", ErrBadSnapshot)
	}

	var env snapshotEnvelope
	if err := decodeStrict(data, &env); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if env.Version != snapshotVersion || len(env.Payload) == 0 {
		return fmt.Errorf("%w: unsupported or empty payload", ErrBadSnapshot)
	}
	sum := sha256.Sum256(env.Payload)
	if env.Checksum != hex.EncodeToString(sum[:]) {
		return fmt.Errorf("%w: checksum mismatch", ErrBadSnapshot)
	}

	var payload snapshotPayload
	if err := decodeStrict(env.Payload, &payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateConfig(payload.Config); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if payload.Stats.Appended < 0 || payload.Stats.Rechecks < 0 ||
		payload.Stats.Scans < 0 || payload.Stats.ScanHops < 0 || payload.Stats.MaxScanDepth < 0 ||
		payload.Stats.MaxScanDepth > maxVerificationDepth {
		return fmt.Errorf("%w: invalid counters", ErrBadSnapshot)
	}

	algorithms := make(map[string]struct{}, len(payload.Algorithms))
	for _, name := range payload.Algorithms {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("%w: blank algorithm", ErrBadSnapshot)
		}
		if _, exists := algorithms[name]; exists {
			return fmt.Errorf("%w: duplicate algorithm", ErrBadSnapshot)
		}
		algorithms[name] = struct{}{}
	}
	if payload.Config.MaxAlgorithms > 0 && len(algorithms) > payload.Config.MaxAlgorithms {
		return fmt.Errorf("%w: algorithm budget exceeded", ErrBadSnapshot)
	}

	chains := make(map[string]*sealChain, len(payload.Chains))
	totalSeals := 0
	for _, sc := range payload.Chains {
		if strings.TrimSpace(sc.ID) == "" || strings.TrimSpace(sc.MessageDigest) == "" {
			return fmt.Errorf("%w: blank chain identity", ErrBadSnapshot)
		}
		if _, exists := chains[sc.ID]; exists {
			return fmt.Errorf("%w: duplicate chain id", ErrBadSnapshot)
		}
		if sc.State < ChainOpen || sc.State > ChainBroken {
			return fmt.Errorf("%w: invalid chain state", ErrBadSnapshot)
		}
		if len(sc.Seals) > effectiveMaxDepth(payload.Config.MaxDepth) {
			return fmt.Errorf("%w: chain depth exceeds budget", ErrBadSnapshot)
		}
		if sc.HasVerdict {
			if sc.State == ChainOpen || sc.Verdict.State != sc.State {
				return fmt.Errorf("%w: verdict/state mismatch", ErrBadSnapshot)
			}
		} else if sc.State != ChainOpen {
			return fmt.Errorf("%w: closed chain has no verdict", ErrBadSnapshot)
		}
		if sc.Failure != nil && !sc.HasVerdict {
			return fmt.Errorf("%w: failure without verdict", ErrBadSnapshot)
		}

		cs := &sealChain{
			id:            sc.ID,
			messageDigest: sc.MessageDigest,
			seals:         make([]SealInstance, len(sc.Seals)),
			instanceIDs:   make(map[string]struct{}, len(sc.Seals)),
			state:         sc.State,
			verdict:       sc.Verdict,
			hasVerdict:    sc.HasVerdict,
			generation:    sc.Generation,
		}
		if sc.Failure != nil {
			if sc.Failure.At < 1 || strings.TrimSpace(sc.Failure.Reason) == "" {
				return fmt.Errorf("%w: invalid chain failure", ErrBadSnapshot)
			}
			cs.failure = &chainFailure{at: sc.Failure.At, reason: sc.Failure.Reason}
		}
		for i, inst := range sc.Seals {
			if err := validateSealFields(payload.Config, algorithms, inst); err != nil {
				return fmt.Errorf("%w: hop %d: %v", ErrBadSnapshot, i+1, err)
			}
			if inst.Index != i+1 {
				return fmt.Errorf("%w: hop %d: %v", ErrBadSnapshot, i+1, ErrSealOrder)
			}
			if _, exists := cs.instanceIDs[inst.InstanceID]; exists {
				return fmt.Errorf("%w: hop %d: %v", ErrBadSnapshot, i+1, ErrDuplicateInstance)
			}
			cs.instanceIDs[inst.InstanceID] = struct{}{}
			cs.seals[i] = copySealInstance(inst)
		}
		totalSeals += len(cs.seals)

		computed, _ := verifyChain(payload.Config, algorithms, cs, cs.messageDigest)
		if sc.HasVerdict {
			if !sameVerdict(sc.Verdict, computed) {
				return fmt.Errorf("%w: stored verdict does not match chain", ErrBadSnapshot)
			}
			cs.verdict = computed
		} else {
			if computed.State != ChainVerified {
				return fmt.Errorf("%w: open chain is not link-consistent", ErrBadSnapshot)
			}
		}
		chains[sc.ID] = cs
	}
	if payload.Stats.Appended != totalSeals {
		return fmt.Errorf("%w: append counter does not match chains", ErrBadSnapshot)
	}

	verified, broken := 0, 0
	for _, cs := range chains {
		if !cs.hasVerdict {
			continue
		}
		switch cs.verdict.State {
		case ChainVerified:
			verified++
		case ChainBroken:
			broken++
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = payload.Config
	a.now = payload.Now
	a.nextID = payload.NextID
	a.algorithms = algorithms
	a.chains = chains
	a.verified = verified
	a.broken = broken
	a.appended = payload.Stats.Appended
	a.rechecks = payload.Stats.Rechecks
	a.scans = payload.Stats.Scans
	a.scanHops = payload.Stats.ScanHops
	a.maxScanDepth = payload.Stats.MaxScanDepth
	return nil
}

func decodeStrict(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		if err == nil {
			return errors.New("trailing data")
		}
		return err
	}
	return nil
}

func validateConfig(cfg ArcConfig) error {
	if cfg.MaxDepth < 0 || cfg.MaxAuthResults < 0 || cfg.MaxSignatureBytes < 0 || cfg.MaxAlgorithms < 0 {
		return errors.New("negative budget")
	}
	return nil
}

func effectiveMaxDepth(configured int) int {
	if configured <= 0 || configured > maxVerificationDepth {
		return maxVerificationDepth
	}
	return configured
}

func validateSealFields(cfg ArcConfig, algorithms map[string]struct{}, inst SealInstance) error {
	if strings.TrimSpace(inst.InstanceID) == "" {
		return ErrInvalidRequest
	}
	if len(inst.Seal) == 0 {
		return ErrSealMissing
	}
	if strings.TrimSpace(inst.Algorithm) == "" {
		return ErrInvalidRequest
	}
	if _, ok := algorithms[inst.Algorithm]; !ok {
		return ErrAlgorithmUnsupported
	}
	if cfg.MaxAuthResults > 0 && len(inst.AuthResults) > cfg.MaxAuthResults {
		return ErrAuthBudget
	}
	for _, result := range inst.AuthResults {
		if strings.TrimSpace(result.Method) == "" || strings.TrimSpace(result.Verdict) == "" {
			return ErrInvalidRequest
		}
	}
	if cfg.MaxSignatureBytes > 0 && len(inst.MessageSignature)/2 > cfg.MaxSignatureBytes {
		return ErrSignatureBudget
	}
	if len(inst.MessageSignature) == 0 {
		return ErrInvalidRequest
	}
	return nil
}

func bindingFor(messageDigest string, previous []SealInstance, position int) []byte {
	h := sha256.New()
	h.Write([]byte(bindingDomain))
	writeString(h, messageDigest)
	writeUint64(h, uint64(position))
	if position > 0 {
		last := previous[position-1]
		writeBytes(h, last.PrevSealDigest)
		writeUint64(h, uint64(last.Index))
		writeString(h, last.InstanceID)
		writeString(h, last.Algorithm)
		writeUint64(h, uint64(len(last.AuthResults)))
		for _, result := range last.AuthResults {
			writeString(h, result.Method)
			writeString(h, result.Verdict)
		}
		writeBytes(h, last.MessageSignature)
		writeBytes(h, last.Seal)
	} else {
		h.Write([]byte("genesis"))
	}
	return h.Sum(nil)
}

func writeString(w io.Writer, value string) {
	writeBytes(w, []byte(value))
}

func writeBytes(w io.Writer, value []byte) {
	writeUint64(w, uint64(len(value)))
	_, _ = w.Write(value)
}

func writeUint64(w io.Writer, value uint64) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], value)
	_, _ = w.Write(buf[:])
}

func copySealInstance(inst SealInstance) SealInstance {
	out := inst
	out.AuthResults = append([]AuthResult(nil), inst.AuthResults...)
	out.MessageSignature = append([]byte(nil), inst.MessageSignature...)
	out.Seal = append([]byte(nil), inst.Seal...)
	out.PrevSealDigest = append([]byte(nil), inst.PrevSealDigest...)
	return out
}

func cachedVerdict(cs *sealChain, messageDigest string) (ChainVerdict, bool) {
	if !cs.hasVerdict || cs.verdict.State != cs.state {
		return ChainVerdict{}, false
	}
	if cs.verdict.Depth != len(cs.seals) || cs.verdict.Generation != cs.generation ||
		cs.verdict.MessageDigest != messageDigest {
		return ChainVerdict{}, false
	}
	return cs.verdict, true
}

func verifyChain(cfg ArcConfig, algorithms map[string]struct{}, cs *sealChain, messageDigest string) (ChainVerdict, int) {
	if cs.failure != nil {
		return makeVerdict(cs, messageDigest, ChainBroken, cs.failure.at, cs.failure.reason), 0
	}

	depth := len(cs.seals)
	maxDepth := effectiveMaxDepth(cfg.MaxDepth)
	if depth > maxDepth {
		return makeVerdict(cs, messageDigest, ChainBroken, maxDepth+1, ErrDepthBudget.Error()), 0
	}

	seen := make(map[string]struct{}, depth)
	for i := range cs.seals {
		inst := cs.seals[i]
		scanned := i + 1
		if inst.Index != i+1 {
			return makeVerdict(cs, messageDigest, ChainBroken, i+1, ErrSealOrder.Error()), scanned
		}
		if err := validateSealFields(cfg, algorithms, inst); err != nil {
			return makeVerdict(cs, messageDigest, ChainBroken, i+1, err.Error()), scanned
		}
		if _, exists := seen[inst.InstanceID]; exists {
			return makeVerdict(cs, messageDigest, ChainBroken, i+1, ErrDuplicateInstance.Error()), scanned
		}
		seen[inst.InstanceID] = struct{}{}

		expected := bindingFor(messageDigest, cs.seals, i)
		if !bytes.Equal(inst.PrevSealDigest, expected) {
			return makeVerdict(cs, messageDigest, ChainBroken, i+1, ErrChainDigest.Error()), scanned
		}
	}
	return makeVerdict(cs, messageDigest, ChainVerified, 0, ""), depth
}

func makeVerdict(cs *sealChain, messageDigest string, state ChainState, brokenAt int, reason string) ChainVerdict {
	return ChainVerdict{
		ChainID:       cs.id,
		State:         state,
		Trusted:       state == ChainVerified,
		Depth:         len(cs.seals),
		BrokenAt:      brokenAt,
		Reason:        reason,
		MessageDigest: messageDigest,
		Generation:    cs.generation,
	}
}

func (a *ArcSealChain) setVerdictLocked(cs *sealChain, verdict ChainVerdict) {
	if cs.hasVerdict {
		switch cs.verdict.State {
		case ChainVerified:
			a.verified--
		case ChainBroken:
			a.broken--
		}
	}
	cs.verdict = verdict
	cs.hasVerdict = true
	cs.state = verdict.State
	switch verdict.State {
	case ChainVerified:
		a.verified++
	case ChainBroken:
		a.broken++
	}
}

func (a *ArcSealChain) failForDepthLocked(cs *sealChain, at int) {
	verdict := makeVerdict(cs, cs.messageDigest, ChainBroken, at, ErrDepthBudget.Error())
	cs.failure = &chainFailure{at: at, reason: ErrDepthBudget.Error()}
	a.setVerdictLocked(cs, verdict)
}

func (a *ArcSealChain) recordScanLocked(hops int) {
	a.scans++
	a.scanHops += hops
	if hops > a.maxScanDepth {
		a.maxScanDepth = hops
	}
}

func sameVerdict(a, b ChainVerdict) bool {
	return a.ChainID == b.ChainID &&
		a.State == b.State &&
		a.Trusted == b.Trusted &&
		a.Depth == b.Depth &&
		a.BrokenAt == b.BrokenAt &&
		a.Reason == b.Reason &&
		a.MessageDigest == b.MessageDigest &&
		a.Generation == b.Generation
}
