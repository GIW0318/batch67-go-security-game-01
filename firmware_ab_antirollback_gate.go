package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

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
}

// NewFirmwareAbAntirollbackGate builds an empty gate with the given bounds.
func NewFirmwareAbAntirollbackGate(cfg AbConfig) *FirmwareAbAntirollbackGate {
	return &FirmwareAbAntirollbackGate{cfg: cfg}
}

// Config returns the bounds the gate was built with.
func (g *FirmwareAbAntirollbackGate) Config() AbConfig {
	return g.cfg
}

// AdvanceTo moves the logical clock forward.
func (g *FirmwareAbAntirollbackGate) AdvanceTo(tick int64) error {
	return errNotImplemented
}

// InstallSlot registers or replaces one firmware slot description.
func (g *FirmwareAbAntirollbackGate) InstallSlot(spec SlotSpec) error {
	return errNotImplemented
}

// Slot returns one slot state.
func (g *FirmwareAbAntirollbackGate) Slot(slotID string) (SlotState, bool) {
	return SlotState{}, false
}

// Slots returns both slot states ordered by slot identifier.
func (g *FirmwareAbAntirollbackGate) Slots() []SlotState {
	return nil
}

// ObserveDigest records the digest observed for the next boot attempt.
func (g *FirmwareAbAntirollbackGate) ObserveDigest(slotID, digest string) error {
	return errNotImplemented
}

// Boot selects and starts one slot under the protected counter rules.
func (g *FirmwareAbAntirollbackGate) Boot() (BootDecision, error) {
	return BootDecision{}, errNotImplemented
}

// ConfirmHealth commits a trial boot and advances the counter.
func (g *FirmwareAbAntirollbackGate) ConfirmHealth(slotID string) error {
	return errNotImplemented
}

// ReportFailure records a failed trial boot and rolls back at the limit.
func (g *FirmwareAbAntirollbackGate) ReportFailure(slotID string) error {
	return errNotImplemented
}

// Counter returns the protected version counter.
func (g *FirmwareAbAntirollbackGate) Counter() int {
	return 0
}

// CounterGeneration returns the counter advance generation.
func (g *FirmwareAbAntirollbackGate) CounterGeneration() int {
	return 0
}

// InvalidateCounter models a failed read of the protected counter.
func (g *FirmwareAbAntirollbackGate) InvalidateCounter() error {
	return errNotImplemented
}

// RecoverCounter installs a repaired counter value and leaves recovery mode.
func (g *FirmwareAbAntirollbackGate) RecoverCounter(value int) error {
	return errNotImplemented
}

// Stats reports firmware gate counters.
func (g *FirmwareAbAntirollbackGate) Stats() AbStats {
	return AbStats{}
}

// Snapshot exports slots, counter state, recovery marks and clock state.
func (g *FirmwareAbAntirollbackGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state from a snapshot.
func (g *FirmwareAbAntirollbackGate) Restore(data []byte) error {
	return errNotImplemented
}
