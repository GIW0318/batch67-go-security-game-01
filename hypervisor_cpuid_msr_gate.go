package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while publishing, querying and restoring policy state.
var (
	ErrInvalidRequest     = errors.New("invalid request")
	ErrBadAction          = errors.New("unsupported policy action")
	ErrDuplicateEntry     = errors.New("duplicate cpuid leaf and subleaf")
	ErrPolicyBudget       = errors.New("policy entry budget exceeded")
	ErrNoGeneration       = errors.New("no published policy generation")
	ErrVmUnknown          = errors.New("virtual machine not known")
	ErrVmRunning          = errors.New("virtual machine already running")
	ErrVmStopped          = errors.New("virtual machine not running")
	ErrCpuidFault         = errors.New("cpuid access injected fault")
	ErrMsrFault           = errors.New("msr access injected fault")
	ErrFaultBudget        = errors.New("fault injection budget exhausted")
	ErrUnknownBudget      = errors.New("unknown access budget exhausted")
	ErrGenerationConflict = errors.New("policy generation missing on restore")
	ErrBadSnapshot        = errors.New("malformed gate snapshot")
)

// Policy actions applied to CPUID leaves and MSR ranges.
const (
	ActionPass  = "pass"
	ActionMask  = "mask"
	ActionFault = "fault"
)

// CpuidValue is the four-register result of one CPUID query.
type CpuidValue struct {
	Eax uint64
	Ebx uint64
	Ecx uint64
	Edx uint64
}

// CpuidEntry is one CPUID policy entry keyed by leaf and subleaf.
type CpuidEntry struct {
	Leaf      uint32
	Subleaf   uint32
	Value     CpuidValue
	ClearMask uint64
	Action    string
}

// MsrRange is one allowed or denied model specific register range.
type MsrRange struct {
	Start       uint32
	End         uint32
	Value       uint64
	ReadAction  string
	WriteAction string
}

// GateConfig bounds policy entries, fault injections, unknown accesses and
// tracked virtual machines.
type GateConfig struct {
	MaxPolicyEntries   int
	MaxFaultInjections int
	MaxUnknownMsr      int
	MaxVms             int
}

// VmState is the per virtual machine binding and counter view.
type VmState struct {
	VmID       string
	Generation string
	Running    bool
	Faults     int
	Unknown    int
	Switched   bool
}

// GateStats reports counters shared by every virtual machine.
type GateStats struct {
	Generations int
	Vms         int
	Running     int
	CpuidCalls  int
	MsrReads    int
	MsrWrites   int
	Faults      int
	Unknown     int
	Rejections  int
}

// HypervisorCpuidMsrGate owns published policy generations and the virtual
// machines bound to them.
type HypervisorCpuidMsrGate struct {
	cfg GateConfig
	mu  sync.Mutex
}

// NewHypervisorCpuidMsrGate builds an empty gate with the given bounds.
func NewHypervisorCpuidMsrGate(cfg GateConfig) *HypervisorCpuidMsrGate {
	return &HypervisorCpuidMsrGate{cfg: cfg}
}

// Config returns the bounds the gate was built with.
func (g *HypervisorCpuidMsrGate) Config() GateConfig {
	return g.cfg
}

// PublishGeneration validates a policy set and publishes it as a new
// generation.
func (g *HypervisorCpuidMsrGate) PublishGeneration(entries []CpuidEntry, ranges []MsrRange) (string, error) {
	return "", errNotImplemented
}

// Generation returns the most recently published generation identifier.
func (g *HypervisorCpuidMsrGate) Generation() string {
	return ""
}

// StartVm binds a virtual machine to the current generation and marks it
// running.
func (g *HypervisorCpuidMsrGate) StartVm(vmID string) error {
	return errNotImplemented
}

// StopVm stops a virtual machine and keeps its bound generation.
func (g *HypervisorCpuidMsrGate) StopVm(vmID string) error {
	return errNotImplemented
}

// SwitchGeneration moves one virtual machine to the current generation as a
// whole.
func (g *HypervisorCpuidMsrGate) SwitchGeneration(vmID string) error {
	return errNotImplemented
}

// QueryCpuid filters one CPUID query through the bound generation.
func (g *HypervisorCpuidMsrGate) QueryCpuid(vmID string, leaf, subleaf uint32) (CpuidValue, error) {
	return CpuidValue{}, errNotImplemented
}

// ReadMsr performs one policy checked register read.
func (g *HypervisorCpuidMsrGate) ReadMsr(vmID string, addr uint32) (uint64, error) {
	return 0, errNotImplemented
}

// WriteMsr performs one policy checked register write.
func (g *HypervisorCpuidMsrGate) WriteMsr(vmID string, addr uint32, value uint64) error {
	return errNotImplemented
}

// PurgeGeneration removes one published generation that no virtual machine is
// bound to.
func (g *HypervisorCpuidMsrGate) PurgeGeneration(generation string) error {
	return errNotImplemented
}

// VmState returns the binding and counters of one virtual machine.
func (g *HypervisorCpuidMsrGate) VmState(vmID string) (VmState, bool) {
	return VmState{}, false
}

// Stats reports gate wide counters.
func (g *HypervisorCpuidMsrGate) Stats() GateStats {
	return GateStats{}
}

// Snapshot exports published generations, bindings and counters.
func (g *HypervisorCpuidMsrGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state from a snapshot.
func (g *HypervisorCpuidMsrGate) Restore(data []byte) error {
	return errNotImplemented
}
