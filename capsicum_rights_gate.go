package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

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
	cfg ModeConfig
	mu  sync.Mutex
}

// NewCapsicumRightsGate builds an unconstrained gate with the given bounds.
func NewCapsicumRightsGate(cfg ModeConfig) *CapsicumRightsGate {
	return &CapsicumRightsGate{cfg: cfg}
}

// Config returns the bounds the gate was built with.
func (g *CapsicumRightsGate) Config() ModeConfig {
	return g.cfg
}

// RegisterDescriptor records a descriptor held before capability mode.
func (g *CapsicumRightsGate) RegisterDescriptor(fd int, rights Rights) error {
	return errNotImplemented
}

// LimitDescriptor reduces the rights of an existing descriptor.
func (g *CapsicumRightsGate) LimitDescriptor(fd int, rights Rights) error {
	return errNotImplemented
}

// RightsOf returns the current rights of one descriptor.
func (g *CapsicumRightsGate) RightsOf(fd int) (Rights, bool) {
	return 0, false
}

// Descriptor returns one descriptor record.
func (g *CapsicumRightsGate) Descriptor(fd int) (DescriptorRecord, bool) {
	return DescriptorRecord{}, false
}

// Descriptors returns all descriptor records ordered by descriptor number.
func (g *CapsicumRightsGate) Descriptors() []DescriptorRecord {
	return nil
}

// Enter enters capability mode irreversibly for all threads.
func (g *CapsicumRightsGate) Enter() error {
	return errNotImplemented
}

// Entered reports whether capability mode has been entered.
func (g *CapsicumRightsGate) Entered() bool {
	return false
}

// Generation returns the capability mode generation.
func (g *CapsicumRightsGate) Generation() int {
	return 0
}

// RequestGlobal models a lookup through the global namespace.
func (g *CapsicumRightsGate) RequestGlobal(name string) error {
	return errNotImplemented
}

// DeriveDescriptor creates a new descriptor from a parent with a rights subset.
func (g *CapsicumRightsGate) DeriveDescriptor(parentFD, fd int, rights Rights) (DescriptorRecord, error) {
	return DescriptorRecord{}, errNotImplemented
}

// TransferDescriptor hands a declared rights subset to another descriptor.
func (g *CapsicumRightsGate) TransferDescriptor(fd, childFD int, rights Rights) (DescriptorRecord, error) {
	return DescriptorRecord{}, errNotImplemented
}

// Fork returns a child gate that inherits capability mode and descriptor
// rights.
func (g *CapsicumRightsGate) Fork() (*CapsicumRightsGate, error) {
	return nil, errNotImplemented
}

// Exec keeps the capability mode across an exec boundary.
func (g *CapsicumRightsGate) Exec() error {
	return errNotImplemented
}

// Stats reports the current capability mode counters.
func (g *CapsicumRightsGate) Stats() ModeStats {
	return ModeStats{}
}

// Snapshot exports mode state, descriptors and violation counters.
func (g *CapsicumRightsGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state from a snapshot.
func (g *CapsicumRightsGate) Restore(data []byte) error {
	return errNotImplemented
}
