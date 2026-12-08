package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering services and adjudicating access.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrServiceExists   = errors.New("service already registered")
	ErrServiceNotFound = errors.New("service not found")
	ErrIdentityInUse   = errors.New("service identity already in use")
	ErrAccessDenied    = errors.New("access denied")
	ErrStateViolation  = errors.New("service state does not allow the request")
	ErrStartThrottled  = errors.New("start retry wait not elapsed")
	ErrStartBudget     = errors.New("start budget exhausted")
	ErrConfigInvalid   = errors.New("service configuration rejected")
	ErrConfigBudget    = errors.New("configuration change budget exhausted")
	ErrBadSnapshot     = errors.New("malformed service snapshot")
)

// ServiceRight is one bit of the per service access mask.
type ServiceRight uint32

// Independent service rights.
const (
	RightStart ServiceRight = 1 << iota
	RightStop
	RightPause
	RightQueryStatus
	RightChangeConfig
	RightChangePermissions
)

// RightAll is the union of every service right.
const RightAll = RightStart | RightStop | RightPause | RightQueryStatus | RightChangeConfig | RightChangePermissions

// ServiceAce grants a right mask to one principal.
type ServiceAce struct {
	Principal string
	Rights    ServiceRight
}

// ServiceConfig is the executable and account a service runs with.
type ServiceConfig struct {
	Name       string
	BinaryPath string
	Account    string
	Signer     string
}

// Service states.
const (
	ServiceRegistered   = "registered"
	ServiceStartPending = "start-pending"
	ServiceRunning      = "running"
	ServicePaused       = "paused"
	ServiceStopped      = "stopped"
)

// ServiceRecord is the observable state of one service object.
type ServiceRecord struct {
	Name              string
	Identity          string
	State             string
	Config            ServiceConfig
	ConfigVersion     uint64
	DescriptorVersion uint64
	StartAttempts     int
	LastError         string
	StartDeadline     uint64
}

// StartResult reports one start request or start transaction outcome.
type StartResult struct {
	Service   string
	RequestID string
	Caller    string
	Outcome   string
	Attempts  int
	Coalesced bool
}

// ServiceGatePolicy carries the fixed limits and allowed configuration values.
type ServiceGatePolicy struct {
	MaxConcurrentStarts int
	MaxStartsPerCaller  int
	MaxConfigChanges    int
	WaitLimitTicks      uint64
	AllowedPaths        []string
	AllowedAccounts     []string
	AllowedSigners      []string
}

// ServiceGateStats aggregates service states and gate counters.
type ServiceGateStats struct {
	Services          int
	Running           int
	Pending           int
	StartTransactions int
	Coalesced         int
	Denied            int
	StartFailures     int
	ConfigChanges     int
	DescriptorChanges int
}

// WindowsServiceControlGate owns service objects, their descriptors and start
// transactions.
type WindowsServiceControlGate struct {
	cfg ServiceGatePolicy
	mu  sync.Mutex
}

// NewWindowsServiceControlGate builds an empty gate with fixed limits.
func NewWindowsServiceControlGate(policy ServiceGatePolicy) *WindowsServiceControlGate {
	return &WindowsServiceControlGate{cfg: policy}
}

// Policy returns the limits fixed at construction.
func (g *WindowsServiceControlGate) Policy() ServiceGatePolicy {
	return g.cfg
}

// Register adds one service object with its identity and descriptor.
func (g *WindowsServiceControlGate) Register(name string, cfg ServiceConfig, identity string, aces []ServiceAce) error {
	return errNotImplemented
}

// SetDescriptor replaces the descriptor after a permission change.
func (g *WindowsServiceControlGate) SetDescriptor(name, caller string, aces []ServiceAce, now uint64) error {
	return errNotImplemented
}

// Allowed reports whether the caller holds the requested right.
func (g *WindowsServiceControlGate) Allowed(name, caller string, right ServiceRight) (bool, error) {
	return false, errNotImplemented
}

// Start begins or joins one start transaction for the service.
func (g *WindowsServiceControlGate) Start(name, caller, requestID string, now uint64) (StartResult, error) {
	return StartResult{}, errNotImplemented
}

// CompleteStart finishes the pending start transaction.
func (g *WindowsServiceControlGate) CompleteStart(name string, ok bool, now uint64) (StartResult, error) {
	return StartResult{}, errNotImplemented
}

// Stop stops a running or paused service.
func (g *WindowsServiceControlGate) Stop(name, caller string, now uint64) error {
	return errNotImplemented
}

// Pause pauses a running service.
func (g *WindowsServiceControlGate) Pause(name, caller string, now uint64) error {
	return errNotImplemented
}

// Query returns the service record after a status right check.
func (g *WindowsServiceControlGate) Query(name, caller string) (ServiceRecord, error) {
	return ServiceRecord{}, errNotImplemented
}

// Configure applies a new service configuration after the double right check.
func (g *WindowsServiceControlGate) Configure(name, caller string, cfg ServiceConfig, now uint64) error {
	return errNotImplemented
}

// Service returns one service record.
func (g *WindowsServiceControlGate) Service(name string) (ServiceRecord, bool) {
	return ServiceRecord{}, false
}

// Services returns every service record in registration order.
func (g *WindowsServiceControlGate) Services() []ServiceRecord {
	return nil
}

// Waiters returns the request identifiers joined to the pending start.
func (g *WindowsServiceControlGate) Waiters(name string) []string {
	return nil
}

// Stats reports service states and accumulated counters.
func (g *WindowsServiceControlGate) Stats() ServiceGateStats {
	return ServiceGateStats{}
}

// Snapshot exports the policy, services, descriptors and counters.
func (g *WindowsServiceControlGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the gate state from a snapshot.
func (g *WindowsServiceControlGate) Restore(data []byte) error {
	return errNotImplemented
}
