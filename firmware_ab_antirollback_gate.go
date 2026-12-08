package task

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
)

// Errors reported while evaluating firmware slots and the protected version
// counter.
var (
	ErrInvalidRequest     = errors.New("invalid request")
	ErrTickRegression     = errors.New("clock tick regression")
	ErrSlotBusy           = errors.New("slot is in a trial boot")
	ErrNoBootableSlot     = errors.New("no bootable slot")
	ErrCounterUnavailable = errors.New("protected counter unreadable")
	ErrRecoveryMode       = errors.New("gate is in recovery mode")
	ErrBootStopped        = errors.New("boot is stopped")
	ErrNoTrial            = errors.New("no trial boot is active")
	ErrCounterRegression  = errors.New("counter regression rejected")
	ErrPolicyAmbiguous    = errors.New("slot policy is ambiguous")
	ErrRollbackBudget     = errors.New("rollback budget exhausted")
	ErrBadSnapshot        = errors.New("malformed firmware snapshot")
)

// Boot decision reasons.
const (
	ReasonBootGood  = "booted_confirmed_slot"
	ReasonTrialBoot = "trial_boot"
	ReasonRollback  = "rolled_back"
	ReasonRecovery  = "recovery_mode"
	ReasonStopped   = "boot_stopped"
)

const (
	slotA = "A"
	slotB = "B"

	snapshotMagic  = "firmware-ab-antirollback-gate"
	snapshotFormat = 1
)

// SlotSpec is one installed firmware slot description.
type SlotSpec struct {
	SlotID  string
	Version int
	Digest  string
}

// SlotState is the mutable state of one firmware slot.
type SlotState struct {
	SlotID        string
	Version       int
	Digest        string
	Trial         bool
	Failed        int
	NeedsRepair   bool
	Good          bool
	InstalledTick int64
}

// BootDecision is the answer for one boot attempt.
type BootDecision struct {
	SlotID   string
	Version  int
	Trial    bool
	Recovery bool
	Stopped  bool
	Reason   string
	Counter  int
}

// AbConfig carries the bounds used by the gate.
type AbConfig struct {
	MaxTrialFailures int
	MaxRollbacks     int
	MaxRecoveryTicks int64
}

// AbStats reports firmware gate counters.
type AbStats struct {
	Boots            int
	TrialBoots       int
	Confirmed        int
	Failures         int
	Rollbacks        int
	DigestMismatches int
	CounterAdvances  int
	RecoveryEnters   int
	RecoveryExits    int
	StoppedBoots     int
}

// FirmwareAbAntirollbackGate owns two firmware slots and the protected version
// counter that decides which of them may boot.
type FirmwareAbAntirollbackGate struct {
	cfg AbConfig
	mu  sync.Mutex

	slots     [2]SlotState
	installed [2]bool
	observed  [2]string

	counter           int
	counterGeneration int
	tick              int64

	recovery           bool
	recoveryStartedAt  int64
	counterUnavailable bool
	stopped            bool

	stats AbStats
}

// NewFirmwareAbAntirollbackGate builds an empty gate with the given bounds.
func NewFirmwareAbAntirollbackGate(cfg AbConfig) *FirmwareAbAntirollbackGate {
	return &FirmwareAbAntirollbackGate{cfg: cfg}
}

// Config returns the bounds the gate was built with.
func (g *FirmwareAbAntirollbackGate) Config() AbConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// AdvanceTo moves the logical clock forward.
func (g *FirmwareAbAntirollbackGate) AdvanceTo(tick int64) error {
	if tick < 0 {
		return ErrInvalidRequest
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if tick < g.tick {
		return ErrTickRegression
	}
	g.tick = tick
	return nil
}

// InstallSlot registers or replaces one firmware slot description.
func (g *FirmwareAbAntirollbackGate) InstallSlot(spec SlotSpec) error {
	idx, ok := slotIndex(spec.SlotID)
	if !ok || spec.Version < 0 || strings.TrimSpace(spec.Digest) == "" {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.installed[idx] && g.slots[idx].Trial {
		return ErrSlotBusy
	}

	g.slots[idx] = SlotState{
		SlotID:        spec.SlotID,
		Version:       spec.Version,
		Digest:        spec.Digest,
		InstalledTick: g.tick,
	}
	g.installed[idx] = true
	g.observed[idx] = ""
	return nil
}

// Slot returns one slot state.
func (g *FirmwareAbAntirollbackGate) Slot(slotID string) (SlotState, bool) {
	idx, ok := slotIndex(slotID)
	if !ok {
		return SlotState{}, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.installed[idx] {
		return SlotState{}, false
	}
	return g.slots[idx], true
}

// Slots returns installed slot states ordered by slot identifier.
func (g *FirmwareAbAntirollbackGate) Slots() []SlotState {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]SlotState, 0, 2)
	for idx := 0; idx < len(g.slots); idx++ {
		if g.installed[idx] {
			out = append(out, g.slots[idx])
		}
	}
	return out
}

// ObserveDigest records the digest observed for the next boot attempt.
func (g *FirmwareAbAntirollbackGate) ObserveDigest(slotID, digest string) error {
	idx, ok := slotIndex(slotID)
	if !ok || strings.TrimSpace(digest) == "" {
		return ErrInvalidRequest
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.installed[idx] {
		return ErrInvalidRequest
	}
	g.observed[idx] = digest
	return nil
}

// Boot selects and starts one slot under the protected counter rules.
func (g *FirmwareAbAntirollbackGate) Boot() (BootDecision, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.stats.Boots++
	decision := g.decisionFor("", 0, false)
	if g.stopped {
		g.stats.StoppedBoots++
		decision.Recovery = g.recovery
		decision.Stopped = true
		decision.Reason = ReasonStopped
		return decision, ErrBootStopped
	}
	if g.recovery {
		if g.tick-g.recoveryStartedAt > g.cfg.MaxRecoveryTicks {
			g.stopped = true
			g.stats.StoppedBoots++
			decision.Recovery = true
			decision.Stopped = true
			decision.Reason = ReasonStopped
			return decision, ErrBootStopped
		}
		decision.Recovery = true
		decision.Reason = ReasonRecovery
		return decision, ErrRecoveryMode
	}
	if g.counterUnavailable {
		g.enterRecoveryLocked()
		decision.Recovery = true
		decision.Reason = ReasonRecovery
		return decision, ErrCounterUnavailable
	}

	eligible, activeTrial := g.scanSlotsLocked()

	if activeTrial >= 0 {
		slot := &g.slots[activeTrial]
		g.stats.Failures++
		slot.Failed++

		// A slot that can no longer be reconciled with the protected counter,
		// digest or repair marker must not be retried even if its failure budget
		// has not been exhausted.
		if !eligible[activeTrial] || slot.Version < g.counter || slot.NeedsRepair {
			return g.rollbackLocked(activeTrial, eligible, decision)
		}
		if slot.Failed >= g.cfg.MaxTrialFailures {
			return g.rollbackLocked(activeTrial, eligible, decision)
		}

		g.stats.TrialBoots++
		decision.SlotID = slot.SlotID
		decision.Version = slot.Version
		decision.Trial = true
		decision.Reason = ReasonTrialBoot
		return decision, nil
	}

	return g.selectAndBootLocked(eligible, decision)
}

// ConfirmHealth commits a trial boot and advances the counter.
func (g *FirmwareAbAntirollbackGate) ConfirmHealth(slotID string) error {
	idx, ok := slotIndex(slotID)
	if !ok {
		return ErrNoTrial
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.stopped {
		return ErrBootStopped
	}
	if g.recovery {
		return ErrRecoveryMode
	}
	if g.counterUnavailable {
		return ErrCounterUnavailable
	}
	if active := g.activeTrialLocked(); active < 0 || active != idx {
		return ErrNoTrial
	}

	slot := &g.slots[idx]
	if slot.Version < g.counter {
		return ErrCounterRegression
	}

	slot.Trial = false
	slot.Good = true
	slot.Failed = 0
	slot.NeedsRepair = false
	g.stats.Confirmed++

	if slot.Version > g.counter {
		g.counter = slot.Version
		g.counterGeneration++
		g.stats.CounterAdvances++
	}
	return nil
}

// ReportFailure records a failed trial boot and rolls back at the limit.
func (g *FirmwareAbAntirollbackGate) ReportFailure(slotID string) error {
	idx, ok := slotIndex(slotID)
	if !ok {
		return ErrNoTrial
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.stopped {
		return ErrBootStopped
	}
	if active := g.activeTrialLocked(); active < 0 || active != idx {
		return ErrNoTrial
	}

	slot := &g.slots[idx]
	g.stats.Failures++
	slot.Failed++
	if slot.Failed < g.cfg.MaxTrialFailures {
		return nil
	}

	eligible, _ := g.scanSlotsLocked()
	_, err := g.rollbackLocked(idx, eligible, g.decisionFor("", 0, false))
	return err
}

// Counter returns the protected version counter.
func (g *FirmwareAbAntirollbackGate) Counter() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.counter
}

// CounterGeneration returns the counter advance generation.
func (g *FirmwareAbAntirollbackGate) CounterGeneration() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.counterGeneration
}

// InvalidateCounter models a failed read of the protected counter.
func (g *FirmwareAbAntirollbackGate) InvalidateCounter() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.counterUnavailable = true
	return nil
}

// RecoverCounter installs a repaired counter value and leaves recovery mode.
func (g *FirmwareAbAntirollbackGate) RecoverCounter(value int) error {
	if value < 0 {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return ErrBootStopped
	}
	if !g.recovery {
		return ErrInvalidRequest
	}
	if value < g.counter {
		return ErrCounterRegression
	}

	advanced := value > g.counter
	g.counter = value
	g.counterGeneration += boolToInt(advanced)
	g.stats.CounterAdvances += boolToInt(advanced)
	g.counterUnavailable = false
	g.recovery = false
	g.recoveryStartedAt = 0
	g.stats.RecoveryExits++
	return nil
}

// Stats reports firmware gate counters.
func (g *FirmwareAbAntirollbackGate) Stats() AbStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

type snapshotSlot struct {
	State     SlotState `json:"state"`
	Observed  string    `json:"observed,omitempty"`
	Installed bool      `json:"installed"`
}

type snapshotPayload struct {
	Config             AbConfig       `json:"config"`
	Slots              []snapshotSlot `json:"slots"`
	Counter            int            `json:"counter"`
	CounterGeneration  int            `json:"counter_generation"`
	Tick               int64          `json:"tick"`
	Recovery           bool           `json:"recovery"`
	RecoveryStartedAt  int64          `json:"recovery_started_at"`
	CounterUnavailable bool           `json:"counter_unavailable"`
	Stopped            bool           `json:"stopped"`
	Stats              AbStats        `json:"stats"`
}

type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Format   int             `json:"format"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

// Snapshot exports slots, counter state, recovery marks and clock state.
func (g *FirmwareAbAntirollbackGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	slots := make([]snapshotSlot, 0, 2)
	for idx := 0; idx < len(g.slots); idx++ {
		if !g.installed[idx] {
			continue
		}
		slots = append(slots, snapshotSlot{
			State:     g.slots[idx],
			Observed:  g.observed[idx],
			Installed: true,
		})
	}

	payload, err := json.Marshal(snapshotPayload{
		Config:             g.cfg,
		Slots:              slots,
		Counter:            g.counter,
		CounterGeneration:  g.counterGeneration,
		Tick:               g.tick,
		Recovery:           g.recovery,
		RecoveryStartedAt:  g.recoveryStartedAt,
		CounterUnavailable: g.counterUnavailable,
		Stopped:            g.stopped,
		Stats:              g.stats,
	})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope, err := json.Marshal(snapshotEnvelope{
		Magic:    snapshotMagic,
		Format:   snapshotFormat,
		Payload:  payload,
		Checksum: hex.EncodeToString(sum[:]),
	})
	if err != nil {
		return nil, err
	}
	return envelope, nil
}

// Restore replaces the whole gate state from a snapshot.
func (g *FirmwareAbAntirollbackGate) Restore(data []byte) error {
	if len(data) == 0 || len(data) > 1<<20 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := decodeStrict(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Format != snapshotFormat || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	expected := sha256.Sum256(envelope.Payload)
	got, err := hex.DecodeString(envelope.Checksum)
	if err != nil || len(got) != len(expected) ||
		subtle.ConstantTimeCompare(got, expected[:]) != 1 {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := decodeStrict(envelope.Payload, &payload); err != nil {
		return ErrBadSnapshot
	}
	if err := validatePayload(payload); err != nil {
		return ErrBadSnapshot
	}

	var next FirmwareAbAntirollbackGate
	next.cfg = payload.Config
	next.counter = payload.Counter
	next.counterGeneration = payload.CounterGeneration
	next.tick = payload.Tick
	next.recovery = payload.Recovery
	next.recoveryStartedAt = payload.RecoveryStartedAt
	next.counterUnavailable = payload.CounterUnavailable
	next.stopped = payload.Stopped
	next.stats = payload.Stats
	for _, saved := range payload.Slots {
		idx, _ := slotIndex(saved.State.SlotID)
		next.slots[idx] = saved.State
		next.observed[idx] = saved.Observed
		next.installed[idx] = saved.Installed
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg = next.cfg
	g.slots = next.slots
	g.installed = next.installed
	g.observed = next.observed
	g.counter = next.counter
	g.counterGeneration = next.counterGeneration
	g.tick = next.tick
	g.recovery = next.recovery
	g.recoveryStartedAt = next.recoveryStartedAt
	g.counterUnavailable = next.counterUnavailable
	g.stopped = next.stopped
	g.stats = next.stats
	return nil
}

func slotIndex(slotID string) (int, bool) {
	switch slotID {
	case slotA:
		return 0, true
	case slotB:
		return 1, true
	default:
		return 0, false
	}
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func (g *FirmwareAbAntirollbackGate) decisionFor(slotID string, version int, trial bool) BootDecision {
	return BootDecision{
		SlotID:  slotID,
		Version: version,
		Trial:   trial,
		Counter: g.counter,
	}
}

func (g *FirmwareAbAntirollbackGate) enterRecoveryLocked() {
	if !g.recovery {
		g.recovery = true
		g.recoveryStartedAt = g.tick
		g.stats.RecoveryEnters++
	}
}

func (g *FirmwareAbAntirollbackGate) activeTrialLocked() int {
	for idx := 0; idx < len(g.slots); idx++ {
		if g.installed[idx] && g.slots[idx].Trial {
			return idx
		}
	}
	return -1
}

// scanSlotsLocked reads at most the two fixed slot records. Observations apply
// only to this boot attempt and are consumed here regardless of the outcome.
func (g *FirmwareAbAntirollbackGate) scanSlotsLocked() ([2]bool, int) {
	var eligible [2]bool
	activeTrial := -1
	for idx := 0; idx < len(g.slots); idx++ {
		if !g.installed[idx] {
			continue
		}
		slot := g.slots[idx]
		if slot.Trial {
			activeTrial = idx
		}

		digestOK := true
		if observed := g.observed[idx]; observed != "" {
			if observed != slot.Digest {
				g.stats.DigestMismatches++
				digestOK = false
			}
		}
		g.observed[idx] = ""

		if digestOK && slot.Version >= g.counter && !slot.NeedsRepair {
			eligible[idx] = true
		}
	}
	return eligible, activeTrial
}

func (g *FirmwareAbAntirollbackGate) selectAndBootLocked(eligible [2]bool, decision BootDecision) (BootDecision, error) {
	var candidates [2]int
	candidateCount := 0
	highest := -1
	for idx := 0; idx < len(g.slots); idx++ {
		if eligible[idx] {
			candidates[candidateCount] = idx
			candidateCount++
			if g.slots[idx].Version > highest {
				highest = g.slots[idx].Version
			}
		}
	}
	if candidateCount == 0 {
		g.enterRecoveryLocked()
		decision.Recovery = true
		decision.Reason = ReasonRecovery
		return decision, ErrNoBootableSlot
	}

	var highestCandidates [2]int
	highestCount := 0
	for pos := 0; pos < candidateCount; pos++ {
		idx := candidates[pos]
		if g.slots[idx].Version == highest {
			highestCandidates[highestCount] = idx
			highestCount++
		}
	}

	selected := highestCandidates[0]
	if highestCount > 1 {
		goodCount := 0
		goodIdx := -1
		for pos := 0; pos < highestCount; pos++ {
			idx := highestCandidates[pos]
			if g.slots[idx].Good {
				goodCount++
				goodIdx = idx
			}
		}
		if goodCount == 1 {
			selected = goodIdx
		} else if equivalentDigests(g.slots, highestCandidates, highestCount) {
			// Equal version and equal digest records describe the same image.
			// Ordering by slot ID keeps recovery boots deterministic across
			// power cycles instead of turning them into an ambiguity.
			selected = highestCandidates[0]
		} else {
			g.enterRecoveryLocked()
			decision.Recovery = true
			decision.Reason = ReasonRecovery
			return decision, ErrPolicyAmbiguous
		}
	}

	slot := &g.slots[selected]
	decision.SlotID = slot.SlotID
	decision.Version = slot.Version
	if slot.Good && slot.Version == g.counter {
		decision.Trial = false
		decision.Reason = ReasonBootGood
		return decision, nil
	}

	slot.Trial = true
	slot.Failed = 0
	slot.Good = false
	slot.NeedsRepair = false
	g.stats.TrialBoots++
	decision.Trial = true
	decision.Reason = ReasonTrialBoot
	return decision, nil
}

func (g *FirmwareAbAntirollbackGate) rollbackLocked(failedIdx int, eligible [2]bool, decision BootDecision) (BootDecision, error) {
	failed := &g.slots[failedIdx]
	failed.Trial = false
	failed.NeedsRepair = true

	if g.stats.Rollbacks >= g.cfg.MaxRollbacks {
		g.stopped = true
		decision.Recovery = g.recovery
		decision.Stopped = true
		decision.Reason = ReasonStopped
		return decision, ErrRollbackBudget
	}

	target := g.bestConfirmedSlotLocked(failedIdx, eligible)
	if target < 0 {
		g.enterRecoveryLocked()
		decision.Recovery = true
		decision.Reason = ReasonRecovery
		return decision, ErrNoBootableSlot
	}

	g.stats.Rollbacks++
	rollback := &g.slots[target]
	decision.SlotID = rollback.SlotID
	decision.Version = rollback.Version
	decision.Trial = false
	decision.Recovery = false
	decision.Stopped = false
	decision.Reason = ReasonRollback
	decision.Counter = g.counter
	return decision, nil
}

func (g *FirmwareAbAntirollbackGate) bestConfirmedSlotLocked(exclude int, eligible [2]bool) int {
	best := -1
	for idx := 0; idx < len(g.slots); idx++ {
		if idx == exclude || !g.installed[idx] || !eligible[idx] {
			continue
		}
		slot := g.slots[idx]
		if !slot.Good || slot.NeedsRepair || slot.Trial || slot.Version < g.counter {
			continue
		}
		if best < 0 ||
			slot.Version > g.slots[best].Version ||
			(slot.Version == g.slots[best].Version && slot.SlotID < g.slots[best].SlotID) {
			best = idx
		}
	}
	return best
}

func validatePayload(payload snapshotPayload) error {
	if payload.Counter < 0 || payload.CounterGeneration < 0 || payload.Tick < 0 ||
		payload.RecoveryStartedAt < 0 || payload.Slots == nil || len(payload.Slots) > 2 {
		return ErrBadSnapshot
	}
	if payload.RecoveryStartedAt > payload.Tick {
		return ErrBadSnapshot
	}
	if !statsNonNegative(payload.Stats) {
		return ErrBadSnapshot
	}

	var seen [2]bool
	trialCount := 0
	for _, saved := range payload.Slots {
		idx, ok := slotIndex(saved.State.SlotID)
		if !ok || seen[idx] || !saved.Installed {
			return ErrBadSnapshot
		}
		seen[idx] = true
		state := saved.State
		if state.Version < 0 || state.Failed < 0 || state.InstalledTick < 0 || state.InstalledTick > payload.Tick ||
			strings.TrimSpace(state.Digest) == "" {
			return ErrBadSnapshot
		}
		if state.Trial {
			trialCount++
		}
		if state.Trial && (state.Good || state.NeedsRepair) {
			return ErrBadSnapshot
		}
		if state.Good && state.NeedsRepair {
			return ErrBadSnapshot
		}
		if state.Good && state.Version > payload.Counter {
			return ErrBadSnapshot
		}
		if saved.Observed != "" && strings.TrimSpace(saved.Observed) == "" {
			return ErrBadSnapshot
		}
	}
	if trialCount > 1 {
		return ErrBadSnapshot
	}
	return nil
}

func statsNonNegative(stats AbStats) bool {
	values := []int{
		stats.Boots, stats.TrialBoots, stats.Confirmed, stats.Failures,
		stats.Rollbacks, stats.DigestMismatches, stats.CounterAdvances,
		stats.RecoveryEnters, stats.RecoveryExits, stats.StoppedBoots,
	}
	for _, value := range values {
		if value < 0 {
			return false
		}
	}
	return true
}

func equivalentDigests(slots [2]SlotState, indexes [2]int, count int) bool {
	if count == 0 {
		return false
	}
	digest := slots[indexes[0]].Digest
	for pos := 1; pos < count; pos++ {
		idx := indexes[pos]
		if slots[idx].Digest != digest {
			return false
		}
	}
	return true
}

func decodeStrict(data []byte, value any) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ErrBadSnapshot
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return ErrBadSnapshot
		}
		return err
	}
	return nil
}
