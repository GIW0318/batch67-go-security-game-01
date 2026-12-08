package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported while entering capability mode and while deriving or
// transferring descriptor rights.
var (
	ErrInvalidRequest         = errors.New("invalid request")
	ErrDescriptorExists       = errors.New("descriptor already registered")
	ErrDescriptorNotFound     = errors.New("descriptor not found")
	ErrDescriptorBudget       = errors.New("descriptor budget exceeded")
	ErrRightsInvalid          = errors.New("invalid rights set")
	ErrRightsExpansion        = errors.New("rights expansion rejected")
	ErrChainDepth             = errors.New("transfer chain depth exceeded")
	ErrAlreadyEntered         = errors.New("capability mode already entered")
	ErrCapabilityMode         = errors.New("global namespace blocked in capability mode")
	ErrGlobalNamespaceBlocked = errors.New("global namespace lookup blocked")
	ErrProcessTerminated      = errors.New("process terminated after violations")
	ErrBadSnapshot            = errors.New("malformed capability snapshot")
)

// Rights is a bit set of descriptor rights.
type Rights uint32

// Individual rights and the mask of all defined rights.
const (
	RightRead Rights = 1 << iota
	RightWrite
	RightSeek
	RightFcntl
	RightMmap
	RightAll Rights = RightRead | RightWrite | RightSeek | RightFcntl | RightMmap
)

// ModeConfig carries the bounds used by the gate.
type ModeConfig struct {
	MaxDescriptors int
	MaxChainDepth  int
	MaxViolations  int
}

// DescriptorRecord is one held descriptor and its rights.
type DescriptorRecord struct {
	FD         int
	Rights     Rights
	SourceFD   int
	ChainDepth int
	Inherited  bool
}

// ModeStats reports capability mode counters.
type ModeStats struct {
	Entered       bool
	Generation    int
	Descriptors   int
	RightsReduced int
	Violations    int
	GlobalBlocked int
	Transfers     int
	Derivatives   int
	Forks         int
	Execs         int
	Terminated    bool
}

// CapsicumRightsGate models irreversible capability mode entry and descriptor
// rights reduction over held descriptors.
type CapsicumRightsGate struct {
	cfg         ModeConfig
	mu          sync.Mutex
	descriptors map[int]DescriptorRecord
	stats       ModeStats
}

// NewCapsicumRightsGate builds an unconstrained gate with the given bounds.
func NewCapsicumRightsGate(cfg ModeConfig) *CapsicumRightsGate {
	return &CapsicumRightsGate{
		cfg:         cfg,
		descriptors: make(map[int]DescriptorRecord),
	}
}

// Config returns the bounds the gate was built with.
func (g *CapsicumRightsGate) Config() ModeConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// RegisterDescriptor records a descriptor held before capability mode.
func (g *CapsicumRightsGate) RegisterDescriptor(fd int, rights Rights) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureDescriptorsLocked()

	if g.stats.Terminated {
		return ErrProcessTerminated
	}
	if !validFD(fd) {
		return ErrInvalidRequest
	}
	if err := validateRights(rights); err != nil {
		return err
	}
	if g.stats.Entered {
		g.addViolationLocked()
		return ErrCapabilityMode
	}
	if _, exists := g.descriptors[fd]; exists {
		return ErrDescriptorExists
	}
	if len(g.descriptors) >= g.cfg.MaxDescriptors {
		return ErrDescriptorBudget
	}
	g.descriptors[fd] = DescriptorRecord{FD: fd, Rights: rights}
	return nil
}

// LimitDescriptor reduces the rights of an existing descriptor.
func (g *CapsicumRightsGate) LimitDescriptor(fd int, rights Rights) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.stats.Terminated {
		return ErrProcessTerminated
	}
	if !validFD(fd) {
		return ErrInvalidRequest
	}
	if err := validateRights(rights); err != nil {
		return err
	}
	record, exists := g.descriptors[fd]
	if !exists {
		return ErrDescriptorNotFound
	}
	if expands(record.Rights, rights) {
		g.addViolationLocked()
		return ErrRightsExpansion
	}
	if record.Rights != rights {
		record.Rights = rights
		g.descriptors[fd] = record
		g.stats.RightsReduced++
	}
	return nil
}

// RightsOf returns the current rights of one descriptor.
func (g *CapsicumRightsGate) RightsOf(fd int) (Rights, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	record, exists := g.descriptors[fd]
	if !exists {
		return 0, false
	}
	return record.Rights, true
}

// Descriptor returns one descriptor record.
func (g *CapsicumRightsGate) Descriptor(fd int) (DescriptorRecord, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	record, exists := g.descriptors[fd]
	return record, exists
}

// Descriptors returns all descriptor records ordered by descriptor number.
func (g *CapsicumRightsGate) Descriptors() []DescriptorRecord {
	g.mu.Lock()
	defer g.mu.Unlock()

	records := make([]DescriptorRecord, 0, len(g.descriptors))
	for _, record := range g.descriptors {
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].FD < records[j].FD
	})
	return records
}

// Enter enters capability mode irreversibly for all threads.
func (g *CapsicumRightsGate) Enter() error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.stats.Terminated {
		return ErrProcessTerminated
	}
	if g.stats.Entered {
		return ErrAlreadyEntered
	}
	g.stats.Entered = true
	g.stats.Generation++
	return nil
}

// Entered reports whether capability mode has been entered.
func (g *CapsicumRightsGate) Entered() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats.Entered
}

// Generation returns the capability mode generation.
func (g *CapsicumRightsGate) Generation() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats.Generation
}

// RequestGlobal models a lookup through the global namespace.
func (g *CapsicumRightsGate) RequestGlobal(name string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.stats.Terminated {
		return ErrProcessTerminated
	}
	if name == "" {
		return ErrInvalidRequest
	}
	if !g.stats.Entered {
		return nil
	}
	g.stats.GlobalBlocked++
	g.addViolationLocked()
	return ErrGlobalNamespaceBlocked
}

// DeriveDescriptor creates a new descriptor from a parent with a rights subset.
func (g *CapsicumRightsGate) DeriveDescriptor(parentFD, fd int, rights Rights) (DescriptorRecord, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureDescriptorsLocked()

	if g.stats.Terminated {
		return DescriptorRecord{}, ErrProcessTerminated
	}
	if !validFD(parentFD) || !validFD(fd) {
		return DescriptorRecord{}, ErrInvalidRequest
	}
	if err := validateRights(rights); err != nil {
		return DescriptorRecord{}, err
	}
	parent, exists := g.descriptors[parentFD]
	if !exists {
		return DescriptorRecord{}, ErrDescriptorNotFound
	}
	if _, exists := g.descriptors[fd]; exists {
		return DescriptorRecord{}, ErrDescriptorExists
	}
	if expands(parent.Rights, rights) {
		g.addViolationLocked()
		return DescriptorRecord{}, ErrRightsExpansion
	}
	chainDepth := parent.ChainDepth + 1
	if chainDepth > g.cfg.MaxChainDepth {
		return DescriptorRecord{}, ErrChainDepth
	}
	if len(g.descriptors) >= g.cfg.MaxDescriptors {
		return DescriptorRecord{}, ErrDescriptorBudget
	}
	record := DescriptorRecord{
		FD:         fd,
		Rights:     rights,
		SourceFD:   parentFD,
		ChainDepth: chainDepth,
	}
	g.descriptors[fd] = record
	g.stats.Derivatives++
	return record, nil
}

// TransferDescriptor hands a declared rights subset to another descriptor.
func (g *CapsicumRightsGate) TransferDescriptor(fd, childFD int, rights Rights) (DescriptorRecord, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureDescriptorsLocked()

	if g.stats.Terminated {
		return DescriptorRecord{}, ErrProcessTerminated
	}
	if !validFD(fd) || !validFD(childFD) {
		return DescriptorRecord{}, ErrInvalidRequest
	}
	if err := validateRights(rights); err != nil {
		return DescriptorRecord{}, err
	}
	parent, exists := g.descriptors[fd]
	if !exists {
		return DescriptorRecord{}, ErrDescriptorNotFound
	}
	if _, exists := g.descriptors[childFD]; exists {
		return DescriptorRecord{}, ErrDescriptorExists
	}
	if expands(parent.Rights, rights) {
		g.addViolationLocked()
		return DescriptorRecord{}, ErrRightsExpansion
	}
	chainDepth := parent.ChainDepth + 1
	if chainDepth > g.cfg.MaxChainDepth {
		return DescriptorRecord{}, ErrChainDepth
	}
	if len(g.descriptors) >= g.cfg.MaxDescriptors {
		return DescriptorRecord{}, ErrDescriptorBudget
	}
	record := DescriptorRecord{
		FD:         childFD,
		Rights:     rights,
		SourceFD:   fd,
		ChainDepth: chainDepth,
	}
	g.descriptors[childFD] = record
	g.stats.Transfers++
	return record, nil
}

// Fork returns a child gate that inherits capability mode and descriptor
// rights.
func (g *CapsicumRightsGate) Fork() (*CapsicumRightsGate, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.stats.Terminated {
		return nil, ErrProcessTerminated
	}
	child := NewCapsicumRightsGate(g.cfg)
	child.stats.Entered = g.stats.Entered
	child.stats.Generation = g.stats.Generation
	for fd, record := range g.descriptors {
		record.Inherited = true
		child.descriptors[fd] = record
	}
	g.stats.Forks++
	return child, nil
}

// Exec keeps the capability mode across an exec boundary.
func (g *CapsicumRightsGate) Exec() error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.stats.Terminated {
		return ErrProcessTerminated
	}
	g.stats.Execs++
	return nil
}

// Stats reports the current capability mode counters.
func (g *CapsicumRightsGate) Stats() ModeStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.statsLocked()
}

// Snapshot exports mode state, descriptors and violation counters.
func (g *CapsicumRightsGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	snapshot := capabilitySnapshot{
		Magic:       capabilitySnapshotMagic,
		Version:     capabilitySnapshotVersion,
		Config:      g.cfg,
		Stats:       g.statsLocked(),
		Descriptors: make([]DescriptorRecord, 0, len(g.descriptors)),
	}
	for _, record := range g.descriptors {
		snapshot.Descriptors = append(snapshot.Descriptors, record)
	}
	sort.Slice(snapshot.Descriptors, func(i, j int) bool {
		return snapshot.Descriptors[i].FD < snapshot.Descriptors[j].FD
	})
	return json.Marshal(snapshot)
}

// Restore replaces the whole gate state from a snapshot.
func (g *CapsicumRightsGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snapshot capabilitySnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Magic != capabilitySnapshotMagic || snapshot.Version != capabilitySnapshotVersion {
		return ErrBadSnapshot
	}
	if !validConfig(snapshot.Config) || !validSnapshot(&snapshot) {
		return ErrBadSnapshot
	}

	descriptors := make(map[int]DescriptorRecord, len(snapshot.Descriptors))
	for _, record := range snapshot.Descriptors {
		descriptors[record.FD] = record
	}

	g.mu.Lock()
	g.cfg = snapshot.Config
	g.descriptors = descriptors
	g.stats = snapshot.Stats
	g.mu.Unlock()
	return nil
}

const (
	capabilitySnapshotMagic   = "capsicum-rights-gate"
	capabilitySnapshotVersion = 1
)

type capabilitySnapshot struct {
	Magic       string             `json:"magic"`
	Version     int                `json:"version"`
	Config      ModeConfig         `json:"config"`
	Stats       ModeStats          `json:"stats"`
	Descriptors []DescriptorRecord `json:"descriptors"`
}

func validFD(fd int) bool {
	return fd > 0
}

func validateRights(rights Rights) error {
	if rights == 0 {
		return ErrInvalidRequest
	}
	if rights&^RightAll != 0 {
		return ErrRightsInvalid
	}
	return nil
}

func validRights(rights Rights) bool {
	return validateRights(rights) == nil
}

func expands(current, requested Rights) bool {
	return requested&^current != 0
}

func validConfig(cfg ModeConfig) bool {
	return cfg.MaxDescriptors >= 0 && cfg.MaxChainDepth >= 0 && cfg.MaxViolations >= 0
}

func (g *CapsicumRightsGate) statsLocked() ModeStats {
	stats := g.stats
	stats.Descriptors = len(g.descriptors)
	return stats
}

func (g *CapsicumRightsGate) ensureDescriptorsLocked() {
	if g.descriptors == nil {
		g.descriptors = make(map[int]DescriptorRecord)
	}
}

func (g *CapsicumRightsGate) addViolationLocked() {
	g.stats.Violations++
	if g.cfg.MaxViolations <= 0 || g.stats.Violations >= g.cfg.MaxViolations {
		g.stats.Terminated = true
	}
}

func validSnapshot(snapshot *capabilitySnapshot) bool {
	stats := snapshot.Stats
	if stats.Descriptors != len(snapshot.Descriptors) ||
		stats.Generation < 0 ||
		stats.RightsReduced < 0 ||
		stats.Violations < 0 ||
		stats.GlobalBlocked < 0 ||
		stats.Transfers < 0 ||
		stats.Derivatives < 0 ||
		stats.Forks < 0 ||
		stats.Execs < 0 {
		return false
	}
	if stats.Entered {
		if stats.Generation == 0 {
			return false
		}
	} else if stats.Generation != 0 {
		return false
	}
	if stats.GlobalBlocked > stats.Violations {
		return false
	}
	if snapshot.Config.MaxViolations > 0 {
		if stats.Terminated != (stats.Violations >= snapshot.Config.MaxViolations) {
			return false
		}
	} else {
		if stats.Terminated != (stats.Violations > 0) {
			return false
		}
	}

	descriptors := make(map[int]DescriptorRecord, len(snapshot.Descriptors))
	for _, record := range snapshot.Descriptors {
		if !validFD(record.FD) ||
			!validRights(record.Rights) ||
			record.ChainDepth < 0 ||
			record.ChainDepth > snapshot.Config.MaxChainDepth {
			return false
		}
		if _, exists := descriptors[record.FD]; exists {
			return false
		}
		descriptors[record.FD] = record
	}
	if len(descriptors) > snapshot.Config.MaxDescriptors {
		return false
	}
	for _, record := range snapshot.Descriptors {
		if record.ChainDepth == 0 {
			if record.SourceFD != 0 {
				return false
			}
			continue
		}
		parent, exists := descriptors[record.SourceFD]
		if !exists || parent.ChainDepth+1 != record.ChainDepth {
			return false
		}
	}
	return true
}
