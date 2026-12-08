package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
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

type pendingStart struct {
	RequestID string `json:"request_id"`
	Caller    string `json:"caller"`
}

type serviceEntry struct {
	record        ServiceRecord
	aces          []ServiceAce
	pending       []pendingStart
	configChanges int
}

type gateCounters struct {
	StartTransactions int `json:"start_transactions"`
	Coalesced         int `json:"coalesced"`
	Denied            int `json:"denied"`
	StartFailures     int `json:"start_failures"`
	ConfigChanges     int `json:"config_changes"`
	DescriptorChanges int `json:"descriptor_changes"`
}

type serviceSnapshot struct {
	Record        ServiceRecord  `json:"record"`
	Aces          []ServiceAce   `json:"aces"`
	Pending       []pendingStart `json:"pending,omitempty"`
	ConfigChanges int            `json:"config_changes"`
}

type gateSnapshot struct {
	Version  int               `json:"version"`
	Policy   ServiceGatePolicy `json:"policy"`
	Services []serviceSnapshot `json:"services"`
	Counters gateCounters      `json:"counters"`
}

// WindowsServiceControlGate owns service objects, their descriptors and start
// transactions.
type WindowsServiceControlGate struct {
	cfg ServiceGatePolicy
	mu  sync.Mutex

	services      map[string]*serviceEntry
	identityOwner map[string]string
	order         []string
	callerPending map[string]map[string]struct{}
	counters      gateCounters
}

// NewWindowsServiceControlGate builds an empty gate with fixed limits.
func NewWindowsServiceControlGate(policy ServiceGatePolicy) *WindowsServiceControlGate {
	return &WindowsServiceControlGate{
		cfg:           clonePolicy(policy),
		services:      make(map[string]*serviceEntry),
		identityOwner: make(map[string]string),
		callerPending: make(map[string]map[string]struct{}),
	}
}

// Policy returns the limits fixed at construction.
func (g *WindowsServiceControlGate) Policy() ServiceGatePolicy {
	g.mu.Lock()
	defer g.mu.Unlock()
	return clonePolicy(g.cfg)
}

// Register adds one service object with its identity and descriptor.
func (g *WindowsServiceControlGate) Register(name string, cfg ServiceConfig, identity string, aces []ServiceAce) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(identity) == "" {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if _, exists := g.services[name]; exists {
		return ErrServiceExists
	}
	if _, exists := g.identityOwner[identity]; exists {
		return ErrIdentityInUse
	}
	if !validAces(aces) {
		return ErrInvalidRequest
	}
	if !configAllowed(g.cfg, name, cfg) {
		return ErrConfigInvalid
	}

	cfg.Name = name
	entry := &serviceEntry{
		record: ServiceRecord{
			Name:              name,
			Identity:          identity,
			State:             ServiceRegistered,
			Config:            cfg,
			ConfigVersion:     1,
			DescriptorVersion: 1,
		},
		aces: cloneAces(aces),
	}
	g.services[name] = entry
	g.identityOwner[identity] = name
	g.order = append(g.order, name)
	return nil
}

// SetDescriptor replaces the descriptor after a permission change.
func (g *WindowsServiceControlGate) SetDescriptor(name, caller string, aces []ServiceAce, now uint64) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(caller) == "" {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.services[name]
	if !ok {
		return ErrServiceNotFound
	}
	if err := g.authorizeLocked(entry, caller, RightChangePermissions); err != nil {
		return err
	}
	if !validAces(aces) {
		entry.record.LastError = ErrInvalidRequest.Error()
		return ErrInvalidRequest
	}

	entry.aces = cloneAces(aces)
	incrementUint64(&entry.record.DescriptorVersion)
	entry.record.LastError = ""
	incrementInt(&g.counters.DescriptorChanges)
	return nil
}

// Allowed reports whether the caller holds the requested right.
func (g *WindowsServiceControlGate) Allowed(name, caller string, right ServiceRight) (bool, error) {
	if strings.TrimSpace(name) == "" {
		return false, ErrInvalidRequest
	}
	if strings.TrimSpace(caller) == "" || right == 0 || right&^RightAll != 0 {
		return false, nil
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.services[name]
	if !ok {
		return false, ErrServiceNotFound
	}
	rights := g.rightsLocked(entry, caller)
	return rights&right == right, nil
}

// Start begins or joins one start transaction for the service.
func (g *WindowsServiceControlGate) Start(name, caller, requestID string, now uint64) (StartResult, error) {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(caller) == "" || strings.TrimSpace(requestID) == "" {
		return StartResult{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.services[name]
	if !ok {
		return StartResult{}, ErrServiceNotFound
	}

	// Authorization is intentionally before coalescing. A denied request must
	// never become a waiter or hide behind an already authorized transaction.
	if err := g.authorizeLocked(entry, caller, RightStart); err != nil {
		return StartResult{}, err
	}

	if entry.record.State == ServiceStartPending {
		duplicate := false
		for _, pending := range entry.pending {
			if pending.RequestID == requestID {
				if pending.Caller != caller {
					return StartResult{}, ErrInvalidRequest
				}
				duplicate = true
				break
			}
		}
		if !duplicate {
			if !g.callerCanStartLocked(caller, name) {
				entry.record.LastError = ErrStartBudget.Error()
				return StartResult{}, ErrStartBudget
			}
			entry.pending = append(entry.pending, pendingStart{RequestID: requestID, Caller: caller})
			g.addCallerPendingLocked(caller, name)
			incrementInt(&g.counters.Coalesced)
		}
		return StartResult{
			Service:   name,
			RequestID: requestID,
			Caller:    caller,
			Outcome:   "pending",
			Attempts:  entry.record.StartAttempts,
			Coalesced: true,
		}, nil
	}

	if entry.record.State != ServiceRegistered && entry.record.State != ServiceStopped {
		entry.record.LastError = ErrStateViolation.Error()
		return StartResult{}, ErrStateViolation
	}
	if entry.record.State == ServiceStopped && now < entry.record.StartDeadline {
		entry.record.LastError = ErrStartThrottled.Error()
		return StartResult{}, ErrStartThrottled
	}
	if !g.callerCanStartLocked(caller, name) || !g.roomForTransactionLocked() {
		entry.record.LastError = ErrStartBudget.Error()
		return StartResult{}, ErrStartBudget
	}

	entry.record.State = ServiceStartPending
	incrementInt(&entry.record.StartAttempts)
	entry.record.StartDeadline = 0
	entry.record.LastError = ""
	entry.pending = []pendingStart{{RequestID: requestID, Caller: caller}}
	g.addCallerPendingLocked(caller, name)
	incrementInt(&g.counters.StartTransactions)

	return StartResult{
		Service:   name,
		RequestID: requestID,
		Caller:    caller,
		Outcome:   "pending",
		Attempts:  entry.record.StartAttempts,
	}, nil
}

// CompleteStart finishes the pending start transaction.
func (g *WindowsServiceControlGate) CompleteStart(name string, ok bool, now uint64) (StartResult, error) {
	if strings.TrimSpace(name) == "" {
		return StartResult{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	entry, exists := g.services[name]
	if !exists {
		return StartResult{}, ErrServiceNotFound
	}
	if entry.record.State != ServiceStartPending || len(entry.pending) == 0 {
		entry.record.LastError = ErrStateViolation.Error()
		return StartResult{}, ErrStateViolation
	}

	first := entry.pending[0]
	result := StartResult{
		Service:   name,
		RequestID: first.RequestID,
		Caller:    first.Caller,
		Attempts:  entry.record.StartAttempts,
		Coalesced: len(entry.pending) > 1,
	}
	g.releaseCallersLocked(name, entry.pending)
	entry.pending = nil

	if ok {
		entry.record.State = ServiceRunning
		entry.record.LastError = ""
		entry.record.StartDeadline = 0
		result.Outcome = "running"
		return result, nil
	}

	entry.record.State = ServiceStopped
	entry.record.LastError = "start failed"
	entry.record.StartDeadline = addTicks(now, g.cfg.WaitLimitTicks)
	incrementInt(&g.counters.StartFailures)
	result.Outcome = "failed"
	return result, nil
}

// Stop stops a running or paused service.
func (g *WindowsServiceControlGate) Stop(name, caller string, now uint64) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(caller) == "" {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.services[name]
	if !ok {
		return ErrServiceNotFound
	}
	if err := g.authorizeLocked(entry, caller, RightStop); err != nil {
		return err
	}
	if entry.record.State != ServiceRunning && entry.record.State != ServicePaused {
		entry.record.LastError = ErrStateViolation.Error()
		return ErrStateViolation
	}

	entry.record.State = ServiceStopped
	entry.record.StartDeadline = 0
	entry.record.LastError = ""
	return nil
}

// Pause pauses a running service.
func (g *WindowsServiceControlGate) Pause(name, caller string, now uint64) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(caller) == "" {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.services[name]
	if !ok {
		return ErrServiceNotFound
	}
	if err := g.authorizeLocked(entry, caller, RightPause); err != nil {
		return err
	}
	if entry.record.State != ServiceRunning {
		entry.record.LastError = ErrStateViolation.Error()
		return ErrStateViolation
	}

	entry.record.State = ServicePaused
	entry.record.LastError = ""
	return nil
}

// Query returns the service record after a status right check.
func (g *WindowsServiceControlGate) Query(name, caller string) (ServiceRecord, error) {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(caller) == "" {
		return ServiceRecord{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.services[name]
	if !ok {
		return ServiceRecord{}, ErrServiceNotFound
	}
	if err := g.authorizeLocked(entry, caller, RightQueryStatus); err != nil {
		return ServiceRecord{}, err
	}
	return entry.record, nil
}

// Configure applies a new service configuration after the double right check.
func (g *WindowsServiceControlGate) Configure(name, caller string, cfg ServiceConfig, now uint64) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(caller) == "" {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.services[name]
	if !ok {
		return ErrServiceNotFound
	}

	// A configuration carries executable, account and signer privileges. It
	// therefore needs both independent change rights, not merely one of them.
	if err := g.authorizeLocked(entry, caller, RightChangeConfig|RightChangePermissions); err != nil {
		return err
	}
	if cfg.Name != "" && cfg.Name != name {
		entry.record.LastError = ErrConfigInvalid.Error()
		return ErrConfigInvalid
	}
	if !configAllowed(g.cfg, name, cfg) {
		entry.record.LastError = ErrConfigInvalid.Error()
		return ErrConfigInvalid
	}
	if entry.configChanges >= g.cfg.MaxConfigChanges {
		entry.record.LastError = ErrConfigBudget.Error()
		return ErrConfigBudget
	}

	cfg.Name = name
	entry.record.Config = cfg
	incrementUint64(&entry.record.ConfigVersion)
	entry.record.LastError = ""
	incrementInt(&entry.configChanges)
	incrementInt(&g.counters.ConfigChanges)
	return nil
}

// Service returns one service record.
func (g *WindowsServiceControlGate) Service(name string) (ServiceRecord, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.services[name]
	if !ok {
		return ServiceRecord{}, false
	}
	return entry.record, true
}

// Services returns every service record in registration order.
func (g *WindowsServiceControlGate) Services() []ServiceRecord {
	g.mu.Lock()
	defer g.mu.Unlock()

	records := make([]ServiceRecord, 0, len(g.order))
	for _, name := range g.order {
		if entry, ok := g.services[name]; ok {
			records = append(records, entry.record)
		}
	}
	return records
}

// Waiters returns the request identifiers joined to the pending start.
func (g *WindowsServiceControlGate) Waiters(name string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	entry, ok := g.services[name]
	if !ok || entry.record.State != ServiceStartPending {
		return nil
	}
	waiters := make([]string, 0, len(entry.pending))
	for _, pending := range entry.pending {
		waiters = append(waiters, pending.RequestID)
	}
	return waiters
}

// Stats reports service states and accumulated counters.
func (g *WindowsServiceControlGate) Stats() ServiceGateStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	stats := ServiceGateStats{
		Services:          len(g.services),
		StartTransactions: g.counters.StartTransactions,
		Coalesced:         g.counters.Coalesced,
		Denied:            g.counters.Denied,
		StartFailures:     g.counters.StartFailures,
		ConfigChanges:     g.counters.ConfigChanges,
		DescriptorChanges: g.counters.DescriptorChanges,
	}
	for _, entry := range g.services {
		switch entry.record.State {
		case ServiceRunning:
			stats.Running++
		case ServiceStartPending:
			stats.Pending++
		}
	}
	return stats
}

// Snapshot exports the policy, services, descriptors and counters.
func (g *WindowsServiceControlGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	snapshot := gateSnapshot{
		Version:  1,
		Policy:   clonePolicy(g.cfg),
		Services: make([]serviceSnapshot, 0, len(g.order)),
		Counters: g.counters,
	}
	for _, name := range g.order {
		entry, ok := g.services[name]
		if !ok {
			continue
		}
		snapshot.Services = append(snapshot.Services, serviceSnapshot{
			Record:        entry.record,
			Aces:          cloneAces(entry.aces),
			Pending:       clonePending(entry.pending),
			ConfigChanges: entry.configChanges,
		})
	}
	return json.Marshal(snapshot)
}

// Restore replaces the gate state from a snapshot.
func (g *WindowsServiceControlGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot gateSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	if snapshot.Version != 1 || !validSnapshot(snapshot) {
		return ErrBadSnapshot
	}

	services := make(map[string]*serviceEntry, len(snapshot.Services))
	identityOwner := make(map[string]string, len(snapshot.Services))
	callerPending := make(map[string]map[string]struct{})
	order := make([]string, 0, len(snapshot.Services))

	for _, saved := range snapshot.Services {
		entry := &serviceEntry{
			record:        saved.Record,
			aces:          cloneAces(saved.Aces),
			pending:       clonePending(saved.Pending),
			configChanges: saved.ConfigChanges,
		}
		services[entry.record.Name] = entry
		identityOwner[entry.record.Identity] = entry.record.Name
		order = append(order, entry.record.Name)
		for _, pending := range entry.pending {
			if callerPending[pending.Caller] == nil {
				callerPending[pending.Caller] = make(map[string]struct{})
			}
			callerPending[pending.Caller][entry.record.Name] = struct{}{}
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg = clonePolicy(snapshot.Policy)
	g.services = services
	g.identityOwner = identityOwner
	g.order = order
	g.callerPending = callerPending
	g.counters = snapshot.Counters
	return nil
}

func (g *WindowsServiceControlGate) authorizeLocked(entry *serviceEntry, caller string, required ServiceRight) error {
	if g.rightsLocked(entry, caller)&required != required {
		incrementInt(&g.counters.Denied)
		entry.record.LastError = ErrAccessDenied.Error()
		return ErrAccessDenied
	}
	return nil
}

func (g *WindowsServiceControlGate) rightsLocked(entry *serviceEntry, caller string) ServiceRight {
	if caller == "" {
		return 0
	}

	// A service identity is scoped to the object it belongs to. Treating such
	// an identity as a machine-wide administrator would let one service reach
	// another service's descriptor or configuration.
	if owner, registered := g.identityOwner[caller]; registered && owner != entry.record.Name {
		return 0
	}

	var rights ServiceRight
	for _, ace := range entry.aces {
		if ace.Principal == caller {
			rights |= ace.Rights
		}
	}
	return rights
}

func (g *WindowsServiceControlGate) callerCanStartLocked(caller, name string) bool {
	if g.cfg.MaxStartsPerCaller <= 0 {
		return false
	}
	pending := g.callerPending[caller]
	if _, ok := pending[name]; ok {
		return true
	}
	return len(pending) < g.cfg.MaxStartsPerCaller
}

func (g *WindowsServiceControlGate) roomForTransactionLocked() bool {
	if g.cfg.MaxConcurrentStarts <= 0 {
		return false
	}
	count := 0
	for _, entry := range g.services {
		if entry.record.State == ServiceStartPending {
			count++
		}
	}
	return count < g.cfg.MaxConcurrentStarts
}

func (g *WindowsServiceControlGate) addCallerPendingLocked(caller, name string) {
	if g.callerPending[caller] == nil {
		g.callerPending[caller] = make(map[string]struct{})
	}
	g.callerPending[caller][name] = struct{}{}
}

func (g *WindowsServiceControlGate) releaseCallersLocked(name string, pending []pendingStart) {
	for _, request := range pending {
		services := g.callerPending[request.Caller]
		delete(services, name)
		if len(services) == 0 {
			delete(g.callerPending, request.Caller)
		}
	}
}

func validAces(aces []ServiceAce) bool {
	for _, ace := range aces {
		if strings.TrimSpace(ace.Principal) == "" || ace.Rights&^RightAll != 0 {
			return false
		}
	}
	return true
}

func configAllowed(policy ServiceGatePolicy, serviceName string, cfg ServiceConfig) bool {
	if cfg.Name != "" && cfg.Name != serviceName {
		return false
	}
	if strings.TrimSpace(cfg.BinaryPath) == "" || strings.TrimSpace(cfg.Account) == "" || strings.TrimSpace(cfg.Signer) == "" {
		return false
	}
	return contains(policy.AllowedPaths, cfg.BinaryPath) &&
		contains(policy.AllowedAccounts, cfg.Account) &&
		contains(policy.AllowedSigners, cfg.Signer)
}

func contains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func validSnapshot(snapshot gateSnapshot) bool {
	if snapshot.Counters.StartTransactions < 0 ||
		snapshot.Counters.Coalesced < 0 ||
		snapshot.Counters.Denied < 0 ||
		snapshot.Counters.StartFailures < 0 ||
		snapshot.Counters.ConfigChanges < 0 ||
		snapshot.Counters.DescriptorChanges < 0 {
		return false
	}

	names := make(map[string]struct{}, len(snapshot.Services))
	identities := make(map[string]struct{}, len(snapshot.Services))
	for _, saved := range snapshot.Services {
		record := saved.Record
		if strings.TrimSpace(record.Name) == "" || strings.TrimSpace(record.Identity) == "" {
			return false
		}
		if _, exists := names[record.Name]; exists {
			return false
		}
		if _, exists := identities[record.Identity]; exists {
			return false
		}
		names[record.Name] = struct{}{}
		identities[record.Identity] = struct{}{}

		if record.ConfigVersion == 0 || record.DescriptorVersion == 0 || record.StartAttempts < 0 || saved.ConfigChanges < 0 {
			return false
		}
		if !configAllowed(snapshot.Policy, record.Name, record.Config) {
			return false
		}
		if !validAces(saved.Aces) {
			return false
		}

		switch record.State {
		case ServiceRegistered, ServiceRunning, ServicePaused, ServiceStopped:
			if len(saved.Pending) != 0 {
				return false
			}
		case ServiceStartPending:
			if len(saved.Pending) == 0 || record.StartAttempts < 1 {
				return false
			}
		default:
			return false
		}
		if record.State == ServiceStartPending {
			requestIDs := make(map[string]struct{}, len(saved.Pending))
			for _, pending := range saved.Pending {
				if strings.TrimSpace(pending.RequestID) == "" || strings.TrimSpace(pending.Caller) == "" {
					return false
				}
				if _, exists := requestIDs[pending.RequestID]; exists {
					return false
				}
				requestIDs[pending.RequestID] = struct{}{}
			}
		}
	}
	return true
}

func clonePolicy(policy ServiceGatePolicy) ServiceGatePolicy {
	policy.AllowedPaths = cloneStrings(policy.AllowedPaths)
	policy.AllowedAccounts = cloneStrings(policy.AllowedAccounts)
	policy.AllowedSigners = cloneStrings(policy.AllowedSigners)
	return policy
}

func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	return append([]string(nil), values...)
}

func cloneAces(aces []ServiceAce) []ServiceAce {
	if aces == nil {
		return nil
	}
	return append([]ServiceAce(nil), aces...)
}

func clonePending(pending []pendingStart) []pendingStart {
	if pending == nil {
		return nil
	}
	return append([]pendingStart(nil), pending...)
}

func addTicks(now, ticks uint64) uint64 {
	if ticks > ^uint64(0)-now {
		return ^uint64(0)
	}
	return now + ticks
}

func incrementInt(value *int) {
	if *value < int(^uint(0)>>1) {
		*value++
	}
}

func incrementUint64(value *uint64) {
	if *value < ^uint64(0) {
		*value++
	}
}
