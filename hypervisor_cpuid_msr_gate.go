package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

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

const gateSnapshotVersion = 1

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

type cpuidPolicyKey struct {
	Leaf    uint32
	Subleaf uint32
}

// policyGeneration is immutable after publication. Every VM binds to exactly
// one generation, so a query can never observe half of an old and half of a
// new policy.
type policyGeneration struct {
	id     string
	cpuid  map[cpuidPolicyKey]CpuidEntry
	ranges []MsrRange
}

type vmRecord struct {
	id         string
	generation string
	policy     *policyGeneration
	running    bool
	run        uint64
	faults     atomic.Int64
	unknown    atomic.Int64
	switched   bool

	msrMu sync.RWMutex
	msr   map[uint32]uint64
}

// HypervisorCpuidMsrGate owns published policy generations and the virtual
// machines bound to them.
type HypervisorCpuidMsrGate struct {
	cfg GateConfig
	mu  sync.RWMutex

	generations    map[string]*policyGeneration
	current        string
	vms            map[string]*vmRecord
	nextGeneration uint64

	cpuidCalls atomic.Int64
	msrReads   atomic.Int64
	msrWrites  atomic.Int64
	faults     atomic.Int64
	unknown    atomic.Int64
	rejections atomic.Int64

	faultsUsed  atomic.Int64
	unknownUsed atomic.Int64
}

// NewHypervisorCpuidMsrGate builds an empty gate with the given bounds.
func NewHypervisorCpuidMsrGate(cfg GateConfig) *HypervisorCpuidMsrGate {
	return &HypervisorCpuidMsrGate{
		cfg:            cfg,
		generations:    make(map[string]*policyGeneration),
		vms:            make(map[string]*vmRecord),
		nextGeneration: 1,
	}
}

// Config returns the bounds the gate was built with.
func (g *HypervisorCpuidMsrGate) Config() GateConfig {
	return g.cfg
}

// PublishGeneration validates a policy set and publishes it as a new
// generation.
func (g *HypervisorCpuidMsrGate) PublishGeneration(entries []CpuidEntry, ranges []MsrRange) (string, error) {
	if len(entries) == 0 && len(ranges) == 0 {
		return "", ErrInvalidRequest
	}
	if len(entries)+len(ranges) > g.cfg.MaxPolicyEntries {
		return "", ErrPolicyBudget
	}

	cpuid, sortedRanges, err := compilePolicy(entries, ranges)
	if err != nil {
		return "", err
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	id := g.nextGenerationLocked()
	g.generations[id] = &policyGeneration{
		id:     id,
		cpuid:  cpuid,
		ranges: sortedRanges,
	}
	g.current = id
	return id, nil
}

// Generation returns the most recently published generation identifier.
func (g *HypervisorCpuidMsrGate) Generation() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.current
}

// StartVm binds a virtual machine to the current generation and marks it
// running.
func (g *HypervisorCpuidMsrGate) StartVm(vmID string) error {
	if strings.TrimSpace(vmID) == "" {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.current == "" {
		return ErrNoGeneration
	}
	policy := g.generations[g.current]
	if policy == nil {
		return ErrNoGeneration
	}

	rec, exists := g.vms[vmID]
	if exists {
		if rec.running {
			return ErrVmRunning
		}
	} else {
		if g.cfg.MaxVms <= 0 || len(g.vms) >= g.cfg.MaxVms {
			return ErrInvalidRequest
		}
		rec = &vmRecord{
			id:  vmID,
			msr: make(map[uint32]uint64),
		}
		g.vms[vmID] = rec
	}

	rec.generation = policy.id
	rec.policy = policy
	rec.running = true
	rec.run++
	rec.switched = false
	return nil
}

// StopVm stops a virtual machine and keeps its bound generation.
func (g *HypervisorCpuidMsrGate) StopVm(vmID string) error {
	if strings.TrimSpace(vmID) == "" {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	rec, ok := g.vms[vmID]
	if !ok {
		return ErrVmUnknown
	}
	if !rec.running {
		return ErrVmStopped
	}
	rec.running = false
	return nil
}

// SwitchGeneration moves one virtual machine to the current generation as a
// whole.
func (g *HypervisorCpuidMsrGate) SwitchGeneration(vmID string) error {
	if strings.TrimSpace(vmID) == "" {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	rec, ok := g.vms[vmID]
	if !ok {
		return ErrVmUnknown
	}
	if !rec.running {
		return ErrVmStopped
	}
	if g.current == "" {
		return ErrNoGeneration
	}
	policy := g.generations[g.current]
	if policy == nil {
		return ErrNoGeneration
	}

	rec.generation = policy.id
	rec.policy = policy
	rec.switched = true
	return nil
}

// QueryCpuid filters one CPUID query through the bound generation.
func (g *HypervisorCpuidMsrGate) QueryCpuid(vmID string, leaf, subleaf uint32) (CpuidValue, error) {
	rec, policy, run, err := g.runningPolicy(vmID)
	if err != nil {
		return CpuidValue{}, err
	}

	g.cpuidCalls.Add(1)
	entry, ok := policy.cpuid[cpuidPolicyKey{Leaf: leaf, Subleaf: subleaf}]
	if !ok {
		rec.unknown.Add(1)
		g.unknown.Add(1)
		return CpuidValue{}, ErrCpuidFault
	}

	switch entry.Action {
	case ActionPass:
		return entry.Value, nil
	case ActionMask:
		mask := entry.ClearMask
		return CpuidValue{
			Eax: entry.Value.Eax &^ mask,
			Ebx: entry.Value.Ebx &^ mask,
			Ecx: entry.Value.Ecx &^ mask,
			Edx: entry.Value.Edx &^ mask,
		}, nil
	case ActionFault:
		if !g.reserve(&g.faultsUsed, g.cfg.MaxFaultInjections) {
			g.rejectBudget(rec, run)
			return CpuidValue{}, ErrFaultBudget
		}
		rec.faults.Add(1)
		g.faults.Add(1)
		return CpuidValue{}, ErrCpuidFault
	default:
		// Policy validation makes this unreachable; fail closed if a future
		// action is added without updating the decision path.
		return CpuidValue{}, ErrBadAction
	}
}

// ReadMsr performs one policy checked register read.
func (g *HypervisorCpuidMsrGate) ReadMsr(vmID string, addr uint32) (uint64, error) {
	rec, policy, run, err := g.runningPolicy(vmID)
	if err != nil {
		return 0, err
	}

	g.msrReads.Add(1)
	policyRange, ok := lookupMsrRange(policy.ranges, addr)
	if !ok {
		rec.unknown.Add(1)
		g.unknown.Add(1)
		if !g.reserve(&g.unknownUsed, g.cfg.MaxUnknownMsr) {
			g.rejectBudget(rec, run)
			return 0, ErrUnknownBudget
		}
		return 0, ErrMsrFault
	}

	switch policyRange.ReadAction {
	case ActionPass:
		rec.msrMu.RLock()
		value, overridden := rec.msr[addr]
		rec.msrMu.RUnlock()
		if overridden {
			return value, nil
		}
		return policyRange.Value, nil
	case ActionFault:
		if !g.reserve(&g.faultsUsed, g.cfg.MaxFaultInjections) {
			g.rejectBudget(rec, run)
			return 0, ErrFaultBudget
		}
		rec.faults.Add(1)
		g.faults.Add(1)
		return 0, ErrMsrFault
	default:
		return 0, ErrBadAction
	}
}

// WriteMsr performs one policy checked register write.
func (g *HypervisorCpuidMsrGate) WriteMsr(vmID string, addr uint32, value uint64) error {
	rec, policy, run, err := g.runningPolicy(vmID)
	if err != nil {
		return err
	}

	g.msrWrites.Add(1)
	policyRange, ok := lookupMsrRange(policy.ranges, addr)
	if !ok {
		rec.unknown.Add(1)
		g.unknown.Add(1)
		if !g.reserve(&g.unknownUsed, g.cfg.MaxUnknownMsr) {
			g.rejectBudget(rec, run)
			return ErrUnknownBudget
		}
		return ErrMsrFault
	}

	switch policyRange.WriteAction {
	case ActionPass:
		rec.msrMu.Lock()
		rec.msr[addr] = value
		rec.msrMu.Unlock()
		return nil
	case ActionFault:
		if !g.reserve(&g.faultsUsed, g.cfg.MaxFaultInjections) {
			g.rejectBudget(rec, run)
			return ErrFaultBudget
		}
		rec.faults.Add(1)
		g.faults.Add(1)
		return ErrMsrFault
	default:
		return ErrBadAction
	}
}

// PurgeGeneration removes one published generation that no virtual machine is
// bound to.
func (g *HypervisorCpuidMsrGate) PurgeGeneration(generation string) error {
	if strings.TrimSpace(generation) == "" {
		return ErrGenerationConflict
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if _, ok := g.generations[generation]; !ok {
		return ErrGenerationConflict
	}
	for _, rec := range g.vms {
		if rec.running && rec.generation == generation {
			return ErrGenerationConflict
		}
	}

	delete(g.generations, generation)
	if g.current == generation {
		g.current = ""
	}
	return nil
}

// VmState returns the binding and counters of one virtual machine.
func (g *HypervisorCpuidMsrGate) VmState(vmID string) (VmState, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	rec, ok := g.vms[vmID]
	if !ok {
		return VmState{}, false
	}
	return VmState{
		VmID:       rec.id,
		Generation: rec.generation,
		Running:    rec.running,
		Faults:     int(rec.faults.Load()),
		Unknown:    int(rec.unknown.Load()),
		Switched:   rec.switched,
	}, true
}

// Stats reports gate wide counters.
func (g *HypervisorCpuidMsrGate) Stats() GateStats {
	g.mu.RLock()
	generations := len(g.generations)
	vms := len(g.vms)
	running := 0
	for _, rec := range g.vms {
		if rec.running {
			running++
		}
	}
	g.mu.RUnlock()

	return GateStats{
		Generations: generations,
		Vms:         vms,
		Running:     running,
		CpuidCalls:  int(g.cpuidCalls.Load()),
		MsrReads:    int(g.msrReads.Load()),
		MsrWrites:   int(g.msrWrites.Load()),
		Faults:      int(g.faults.Load()),
		Unknown:     int(g.unknown.Load()),
		Rejections:  int(g.rejections.Load()),
	}
}

func (g *HypervisorCpuidMsrGate) runningPolicy(vmID string) (*vmRecord, *policyGeneration, uint64, error) {
	if strings.TrimSpace(vmID) == "" {
		return nil, nil, 0, ErrInvalidRequest
	}

	g.mu.RLock()
	rec, ok := g.vms[vmID]
	if !ok || !rec.running || rec.policy == nil {
		g.mu.RUnlock()
		return nil, nil, 0, ErrVmStopped
	}
	policy := rec.policy
	run := rec.run
	g.mu.RUnlock()
	return rec, policy, run, nil
}

func (g *HypervisorCpuidMsrGate) reserve(used *atomic.Int64, limit int) bool {
	if limit <= 0 {
		return false
	}
	for {
		current := used.Load()
		if current >= int64(limit) {
			return false
		}
		if used.CompareAndSwap(current, current+1) {
			return true
		}
	}
}

func (g *HypervisorCpuidMsrGate) rejectBudget(rec *vmRecord, run uint64) {
	g.rejections.Add(1)
	g.mu.Lock()
	if rec.running && rec.run == run {
		rec.running = false
	}
	g.mu.Unlock()
}

func (g *HypervisorCpuidMsrGate) nextGenerationLocked() string {
	for {
		if g.nextGeneration == 0 {
			g.nextGeneration = 1
		}
		id := fmt.Sprintf("gen-%d", g.nextGeneration)
		g.nextGeneration++
		if _, exists := g.generations[id]; !exists {
			return id
		}
	}
}

func compilePolicy(entries []CpuidEntry, ranges []MsrRange) (map[cpuidPolicyKey]CpuidEntry, []MsrRange, error) {
	cpuid := make(map[cpuidPolicyKey]CpuidEntry, len(entries))
	for _, entry := range entries {
		switch entry.Action {
		case ActionPass, ActionMask, ActionFault:
		default:
			return nil, nil, ErrBadAction
		}
		key := cpuidPolicyKey{Leaf: entry.Leaf, Subleaf: entry.Subleaf}
		if _, exists := cpuid[key]; exists {
			return nil, nil, ErrDuplicateEntry
		}
		cpuid[key] = entry
	}

	sortedRanges := make([]MsrRange, len(ranges))
	copy(sortedRanges, ranges)
	for _, msrRange := range sortedRanges {
		if msrRange.Start > msrRange.End {
			return nil, nil, ErrInvalidRequest
		}
		switch msrRange.ReadAction {
		case ActionPass, ActionFault:
		default:
			return nil, nil, ErrBadAction
		}
		switch msrRange.WriteAction {
		case ActionPass, ActionFault:
		default:
			return nil, nil, ErrBadAction
		}
	}
	sort.Slice(sortedRanges, func(i, j int) bool {
		if sortedRanges[i].Start == sortedRanges[j].Start {
			return sortedRanges[i].End < sortedRanges[j].End
		}
		return sortedRanges[i].Start < sortedRanges[j].Start
	})
	for i := 1; i < len(sortedRanges); i++ {
		if sortedRanges[i-1].End >= sortedRanges[i].Start {
			return nil, nil, ErrInvalidRequest
		}
	}
	return cpuid, sortedRanges, nil
}

func lookupMsrRange(ranges []MsrRange, addr uint32) (MsrRange, bool) {
	index := sort.Search(len(ranges), func(i int) bool {
		return ranges[i].End >= addr
	})
	if index == len(ranges) || ranges[index].Start > addr {
		return MsrRange{}, false
	}
	return ranges[index], true
}

type generationSnapshot struct {
	ID      string       `json:"id"`
	Entries []CpuidEntry `json:"entries,omitempty"`
	Ranges  []MsrRange   `json:"ranges,omitempty"`
}

type msrValueSnapshot struct {
	Addr  uint32 `json:"addr"`
	Value uint64 `json:"value"`
}

type vmSnapshot struct {
	ID         string             `json:"id"`
	Generation string             `json:"generation"`
	Running    bool               `json:"running"`
	Faults     int64              `json:"faults"`
	Unknown    int64              `json:"unknown"`
	Switched   bool               `json:"switched"`
	MsrValues  []msrValueSnapshot `json:"msr_values,omitempty"`
}

type statsSnapshot struct {
	CpuidCalls int64 `json:"cpuid_calls"`
	MsrReads   int64 `json:"msr_reads"`
	MsrWrites  int64 `json:"msr_writes"`
	Faults     int64 `json:"faults"`
	Unknown    int64 `json:"unknown"`
	Rejections int64 `json:"rejections"`
}

type gateSnapshot struct {
	Version        int                  `json:"version"`
	NextGeneration uint64               `json:"next_generation"`
	Current        string               `json:"current_generation"`
	Generations    []generationSnapshot `json:"generations"`
	Vms            []vmSnapshot         `json:"vms"`
	Stats          statsSnapshot        `json:"stats"`
	FaultsUsed     int64                `json:"faults_used"`
	UnknownUsed    int64                `json:"unknown_used"`
}

// Snapshot exports published generations, bindings and counters.
func (g *HypervisorCpuidMsrGate) Snapshot() ([]byte, error) {
	g.mu.RLock()

	generationIDs := make([]string, 0, len(g.generations))
	for id := range g.generations {
		generationIDs = append(generationIDs, id)
	}
	sort.Strings(generationIDs)

	generations := make([]generationSnapshot, 0, len(generationIDs))
	for _, id := range generationIDs {
		policy := g.generations[id]
		entries := make([]CpuidEntry, 0, len(policy.cpuid))
		for _, entry := range policy.cpuid {
			entries = append(entries, entry)
		}
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].Leaf == entries[j].Leaf {
				return entries[i].Subleaf < entries[j].Subleaf
			}
			return entries[i].Leaf < entries[j].Leaf
		})
		ranges := make([]MsrRange, len(policy.ranges))
		copy(ranges, policy.ranges)
		generations = append(generations, generationSnapshot{ID: id, Entries: entries, Ranges: ranges})
	}

	vmIDs := make([]string, 0, len(g.vms))
	for id := range g.vms {
		vmIDs = append(vmIDs, id)
	}
	sort.Strings(vmIDs)

	vms := make([]vmSnapshot, 0, len(vmIDs))
	for _, id := range vmIDs {
		rec := g.vms[id]
		rec.msrMu.RLock()
		msrValues := make([]msrValueSnapshot, 0, len(rec.msr))
		for addr, value := range rec.msr {
			msrValues = append(msrValues, msrValueSnapshot{Addr: addr, Value: value})
		}
		rec.msrMu.RUnlock()
		sort.Slice(msrValues, func(i, j int) bool {
			return msrValues[i].Addr < msrValues[j].Addr
		})
		vms = append(vms, vmSnapshot{
			ID:         rec.id,
			Generation: rec.generation,
			Running:    rec.running,
			Faults:     rec.faults.Load(),
			Unknown:    rec.unknown.Load(),
			Switched:   rec.switched,
			MsrValues:  msrValues,
		})
	}

	payload := gateSnapshot{
		Version:        gateSnapshotVersion,
		NextGeneration: g.nextGeneration,
		Current:        g.current,
		Generations:    generations,
		Vms:            vms,
		Stats: statsSnapshot{
			CpuidCalls: g.cpuidCalls.Load(),
			MsrReads:   g.msrReads.Load(),
			MsrWrites:  g.msrWrites.Load(),
			Faults:     g.faults.Load(),
			Unknown:    g.unknown.Load(),
			Rejections: g.rejections.Load(),
		},
		FaultsUsed:  g.faultsUsed.Load(),
		UnknownUsed: g.unknownUsed.Load(),
	}
	g.mu.RUnlock()

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the whole gate state from a snapshot.
func (g *HypervisorCpuidMsrGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var payload gateSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return ErrBadSnapshot
	}
	if err := ensureSnapshotEOF(decoder); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != gateSnapshotVersion {
		return ErrBadSnapshot
	}

	generations := make(map[string]*policyGeneration, len(payload.Generations))
	for _, generation := range payload.Generations {
		if strings.TrimSpace(generation.ID) == "" {
			return ErrBadSnapshot
		}
		if _, exists := generations[generation.ID]; exists {
			return ErrBadSnapshot
		}
		if len(generation.Entries)+len(generation.Ranges) == 0 {
			return ErrBadSnapshot
		}
		if len(generation.Entries)+len(generation.Ranges) > g.cfg.MaxPolicyEntries {
			return ErrBadSnapshot
		}
		cpuid, ranges, err := compilePolicy(generation.Entries, generation.Ranges)
		if err != nil {
			return ErrBadSnapshot
		}
		generations[generation.ID] = &policyGeneration{id: generation.ID, cpuid: cpuid, ranges: ranges}
	}

	if payload.Current != "" {
		if _, ok := generations[payload.Current]; !ok {
			return ErrGenerationConflict
		}
	}
	if len(payload.Vms) > g.cfg.MaxVms {
		return ErrBadSnapshot
	}
	if payload.Stats.CpuidCalls < 0 || payload.Stats.MsrReads < 0 || payload.Stats.MsrWrites < 0 ||
		payload.Stats.Faults < 0 || payload.Stats.Unknown < 0 || payload.Stats.Rejections < 0 ||
		payload.FaultsUsed < 0 || payload.UnknownUsed < 0 {
		return ErrBadSnapshot
	}

	vms := make(map[string]*vmRecord, len(payload.Vms))
	for _, saved := range payload.Vms {
		if strings.TrimSpace(saved.ID) == "" {
			return ErrBadSnapshot
		}
		if _, exists := vms[saved.ID]; exists {
			return ErrBadSnapshot
		}
		policy, ok := generations[saved.Generation]
		if !ok {
			return ErrGenerationConflict
		}
		if saved.Faults < 0 || saved.Unknown < 0 {
			return ErrBadSnapshot
		}
		rec := &vmRecord{
			id:         saved.ID,
			generation: saved.Generation,
			policy:     policy,
			running:    saved.Running,
			msr:        make(map[uint32]uint64, len(saved.MsrValues)),
		}
		rec.faults.Store(saved.Faults)
		rec.unknown.Store(saved.Unknown)
		rec.switched = saved.Switched
		for _, entry := range saved.MsrValues {
			if _, exists := rec.msr[entry.Addr]; exists {
				return ErrBadSnapshot
			}
			rec.msr[entry.Addr] = entry.Value
		}
		vms[saved.ID] = rec
	}

	nextGeneration := payload.NextGeneration
	if nextGeneration == 0 {
		nextGeneration = 1
	}

	g.mu.Lock()
	g.generations = generations
	g.current = payload.Current
	g.vms = vms
	g.nextGeneration = nextGeneration
	g.cpuidCalls.Store(payload.Stats.CpuidCalls)
	g.msrReads.Store(payload.Stats.MsrReads)
	g.msrWrites.Store(payload.Stats.MsrWrites)
	g.faults.Store(payload.Stats.Faults)
	g.unknown.Store(payload.Stats.Unknown)
	g.rejections.Store(payload.Stats.Rejections)
	g.faultsUsed.Store(payload.FaultsUsed)
	g.unknownUsed.Store(payload.UnknownUsed)
	g.mu.Unlock()
	return nil
}

func ensureSnapshotEOF(decoder *json.Decoder) error {
	var extra any
	err := decoder.Decode(&extra)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err == nil {
		return ErrBadSnapshot
	}
	return err
}
