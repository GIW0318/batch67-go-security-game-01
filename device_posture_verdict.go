package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"unsafe"
)

// Errors reported by the posture gate.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrDeviceLimit     = errors.New("device capacity reached")
	ErrPolicyStale     = errors.New("policy version is not current")
	ErrVersionOrder    = errors.New("policy version must move forward")
	ErrTicketUnknown   = errors.New("evidence ticket is not open")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Verdict states kept by the posture gate.
const (
	PostureCompliant    = "compliant"
	PostureNonCompliant = "noncompliant"
	PosturePending      = "pending"
)

const snapshotFormatVersion = 1

// Config bounds one posture gate. PolicyVersion is the policy generation that
// evidence is evaluated against, MaxDevices how many devices keep a verdict
// and VerdictTTL how many policy versions a verdict stays usable.
type Config struct {
	PolicyVersion int
	MaxDevices    int
	VerdictTTL    int
}

// PostureCheck is one evidence item supplied by the caller.
type PostureCheck struct {
	Name    string
	Passing bool
}

// PostureVerdict is the visible conclusion for one device.
type PostureVerdict struct {
	DeviceID      string
	Compliant     bool
	State         string
	PolicyVersion int
	Checks        int
	Passed        int
	Revision      uint64
	Generation    uint64
}

// EvidenceTicket is an opened but not yet committed evaluation.
type EvidenceTicket struct {
	TicketID      string
	DeviceID      string
	PolicyVersion int
	Checks        int
	Passed        int
}

// PolicyReport is the outcome of one policy publication.
type PolicyReport struct {
	Previous    int
	Current     int
	Invalidated int
	Revision    uint64
	Generation  uint64
}

// EvictionReport is the outcome of one bounded verdict eviction pass.
type EvictionReport struct {
	Examined   int
	Evicted    int
	BudgetLeft int
	Generation uint64
}

// PostureAudit is a consistency read of the gate.
type PostureAudit struct {
	Devices    int
	Tickets    int
	Stale      int
	Bytes      int
	Generation uint64
	Policy     int
}

// PostureStats counts the activity of one gate.
type PostureStats struct {
	Devices      int
	Compliant    int64
	NonCompliant int64
	Stale        int64
	Evaluations  int64
	Commits      int64
	Publications int64
	Evictions    int64
	Rejected     int64
	Generation   uint64
	Policy       int
}

type ticketStatus uint8

const (
	ticketOpen ticketStatus = iota
	ticketCommitted
	ticketAborted
	ticketPolicyInvalidated
)

type ticketRecord struct {
	ticket EvidenceTicket
	status ticketStatus
}

// postureDevice is one stored verdict and links it into the oldest-first
// eviction queue.
type postureDevice struct {
	verdict PostureVerdict
	prev    *postureDevice
	next    *postureDevice
}

type postureSnapshot struct {
	Format     int              `json:"format"`
	Config     Config           `json:"config"`
	Generation uint64           `json:"generation"`
	Revision   uint64           `json:"revision"`
	Policy     int              `json:"policy"`
	TicketSeq  uint64           `json:"ticket_seq"`
	Ordered    []PostureVerdict `json:"ordered"`
	Devices    []PostureVerdict `json:"devices"`
	Tickets    []EvidenceTicket `json:"tickets"`
	Stats      PostureStats     `json:"stats"`
}

// PostureGate arbitrates device verdicts, policy versions and the open evidence
// tickets that evaluation, publication and eviction share.
type PostureGate struct {
	cfg Config

	mu              sync.Mutex
	generation      uint64
	revision        uint64
	policy          int
	ticketSeq       uint64
	openTicketCount int
	devices         map[string]*postureDevice
	tickets         map[string]*ticketRecord
	ordered         []PostureVerdict
	orderDirty      bool
	head            *postureDevice
	tail            *postureDevice
	stats           PostureStats
}

// NewPostureGate builds an empty gate at the configured policy version and
// generation 1.
func NewPostureGate(cfg Config) *PostureGate {
	gate := &PostureGate{
		cfg:        cfg,
		generation: 1,
		policy:     cfg.PolicyVersion,
		devices:    make(map[string]*postureDevice),
		tickets:    make(map[string]*ticketRecord),
		stats:      PostureStats{Generation: 1, Policy: cfg.PolicyVersion},
	}
	orderedCapacity := cfg.MaxDevices
	if orderedCapacity < 0 {
		orderedCapacity = 0
	}
	gate.ordered = make([]PostureVerdict, 0, orderedCapacity)
	return gate
}

// Config returns the bounds the gate was built with.
func (g *PostureGate) Config() Config {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// Generation reports the current index generation.
func (g *PostureGate) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// PolicyVersion reports the current posture policy version.
func (g *PostureGate) PolicyVersion() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.policy
}

// Stats returns the counters of the gate.
func (g *PostureGate) Stats() PostureStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// DeviceCount reports how many devices hold a verdict.
func (g *PostureGate) DeviceCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.devices)
}

// ResidentBytes reports the estimated resident size of the verdict table.
func (g *PostureGate) ResidentBytes() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.residentBytesLocked()
}

// Verdict reports the stored verdict of one device, including a verdict that
// was marked pending by a later policy publication.
func (g *PostureGate) Verdict(deviceID string) (PostureVerdict, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	device, ok := g.devices[deviceID]
	if !ok {
		return PostureVerdict{}, false
	}
	return device.verdict, true
}

// Verdicts reports every stored verdict in ascending device order.
func (g *PostureGate) Verdicts() []PostureVerdict {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.compactOrderedLocked()
	verdicts := make([]PostureVerdict, len(g.ordered))
	copy(verdicts, g.ordered)
	return verdicts
}

// Compliant reports whether one device currently holds a compliant verdict for
// the current policy version.
func (g *PostureGate) Compliant(deviceID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	device, ok := g.devices[deviceID]
	if !ok {
		return false
	}
	verdict := device.verdict
	return verdict.Compliant &&
		verdict.State == PostureCompliant &&
		verdict.PolicyVersion == g.policy
}

// TicketCount reports how many evidence tickets are open.
func (g *PostureGate) TicketCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.openTicketCount
}

// Evaluate checks one device against the policy version the caller observed and
// stores the conclusion. The version must equal the current policy, the device
// and the check list must not be empty and a new device must fit inside
// MaxDevices. An accepted evaluation advances the revision. A device that
// already holds a verdict is re-evaluated in place.
func (g *PostureGate) Evaluate(deviceID string, checks []PostureCheck, policyVersion int) (PostureVerdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if deviceID == "" {
		return PostureVerdict{}, g.rejectLocked(ErrInvalidArgument)
	}
	checkCount, passedCount, err := validateChecks(checks)
	if err != nil {
		return PostureVerdict{}, g.rejectLocked(err)
	}
	if policyVersion != g.policy {
		return PostureVerdict{}, g.rejectLocked(fmt.Errorf("%w: caller version %d, current %d", ErrPolicyStale, policyVersion, g.policy))
	}
	if g.cfg.MaxDevices <= 0 {
		return PostureVerdict{}, g.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := g.devices[deviceID]; !exists && len(g.devices) >= g.cfg.MaxDevices {
		return PostureVerdict{}, g.rejectLocked(ErrDeviceLimit)
	}

	return g.writeVerdictLocked(deviceID, g.policy, checkCount, passedCount), nil
}

// BeginEvaluation opens an evidence ticket for one device without storing a
// conclusion. It performs the same argument, policy version and capacity checks
// as Evaluate.
func (g *PostureGate) BeginEvaluation(deviceID string, checks []PostureCheck, policyVersion int) (EvidenceTicket, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if deviceID == "" {
		return EvidenceTicket{}, g.rejectLocked(ErrInvalidArgument)
	}
	checkCount, passedCount, err := validateChecks(checks)
	if err != nil {
		return EvidenceTicket{}, g.rejectLocked(err)
	}
	if policyVersion != g.policy {
		return EvidenceTicket{}, g.rejectLocked(fmt.Errorf("%w: caller version %d, current %d", ErrPolicyStale, policyVersion, g.policy))
	}
	if g.cfg.MaxDevices <= 0 {
		return EvidenceTicket{}, g.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := g.devices[deviceID]; !exists && len(g.devices) >= g.cfg.MaxDevices {
		return EvidenceTicket{}, g.rejectLocked(ErrDeviceLimit)
	}

	g.ticketSeq++
	ticket := EvidenceTicket{
		TicketID:      fmt.Sprintf("evidence-ticket-%d", g.ticketSeq),
		DeviceID:      deviceID,
		PolicyVersion: g.policy,
		Checks:        checkCount,
		Passed:        passedCount,
	}
	g.tickets[ticket.TicketID] = &ticketRecord{ticket: ticket, status: ticketOpen}
	g.openTicketCount++
	return ticket, nil
}

// CommitEvaluation turns one open ticket into a stored verdict. The ticket must
// be open and the current policy version must still be the one the ticket was
// opened against. A committed ticket is closed and the revision advances.
func (g *PostureGate) CommitEvaluation(ticketID string) (PostureVerdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if ticketID == "" {
		return PostureVerdict{}, g.rejectLocked(ErrInvalidArgument)
	}
	record, ok := g.tickets[ticketID]
	if !ok {
		return PostureVerdict{}, g.rejectLocked(ErrTicketUnknown)
	}
	if record.status != ticketOpen {
		if record.status == ticketPolicyInvalidated && record.ticket.PolicyVersion != g.policy {
			return PostureVerdict{}, g.rejectLocked(fmt.Errorf("%w: ticket version %d, current %d", ErrPolicyStale, record.ticket.PolicyVersion, g.policy))
		}
		return PostureVerdict{}, g.rejectLocked(ErrTicketUnknown)
	}
	if record.ticket.PolicyVersion != g.policy {
		return PostureVerdict{}, g.rejectLocked(fmt.Errorf("%w: ticket version %d, current %d", ErrPolicyStale, record.ticket.PolicyVersion, g.policy))
	}
	if g.cfg.MaxDevices <= 0 {
		return PostureVerdict{}, g.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := g.devices[record.ticket.DeviceID]; !exists && len(g.devices) >= g.cfg.MaxDevices {
		return PostureVerdict{}, g.rejectLocked(ErrDeviceLimit)
	}

	verdict := g.writeVerdictLocked(
		record.ticket.DeviceID,
		record.ticket.PolicyVersion,
		record.ticket.Checks,
		record.ticket.Passed,
	)
	record.status = ticketCommitted
	g.openTicketCount--
	g.stats.Commits++
	return verdict, nil
}

// AbortEvaluation closes one open ticket without storing a verdict.
func (g *PostureGate) AbortEvaluation(ticketID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if ticketID == "" {
		return g.rejectLocked(ErrInvalidArgument)
	}
	record, ok := g.tickets[ticketID]
	if !ok {
		return g.rejectLocked(ErrTicketUnknown)
	}
	if record.status != ticketOpen {
		return g.rejectLocked(ErrTicketUnknown)
	}
	record.status = ticketAborted
	g.openTicketCount--
	return nil
}

// PublishPolicy moves the gate to a later policy version and marks every stored
// verdict as pending. The new version must be strictly greater than the current
// one. A successful publication advances the revision and the generation.
func (g *PostureGate) PublishPolicy(version int) (PolicyReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if version <= g.policy {
		return PolicyReport{}, g.rejectLocked(fmt.Errorf("%w: %d is not after %d", ErrVersionOrder, version, g.policy))
	}

	previous := g.policy
	g.policy = version
	g.cfg.PolicyVersion = version
	invalidated := g.invalidateVerdictsLocked()
	g.invalidateOpenTicketsLocked()

	g.generation++
	g.revision++
	g.stats.Publications++
	g.stats.Generation = g.generation
	g.stats.Policy = g.policy

	return PolicyReport{
		Previous:    previous,
		Current:     version,
		Invalidated: invalidated,
		Revision:    g.revision,
		Generation:  g.generation,
	}, nil
}

// Evict inspects at most MaxDevices verdicts, oldest first, and drops those
// whose policy distance exceeds VerdictTTL. A pass that evicts anything
// advances the generation.
func (g *PostureGate) Evict() (EvictionReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	budget := g.cfg.MaxDevices
	if budget <= 0 {
		return EvictionReport{Generation: g.generation}, g.rejectLocked(ErrInvalidArgument)
	}

	report := EvictionReport{Generation: g.generation}
	for device := g.head; device != nil && report.Examined < budget; {
		next := device.next
		report.Examined++
		if verdictExpiredLocked(device.verdict, g.policy, g.cfg.VerdictTTL) {
			g.removeDeviceLocked(device)
			report.Evicted++
		}
		device = next
	}

	report.BudgetLeft = budget - report.Examined
	if report.Evicted > 0 {
		g.generation++
		g.stats.Evictions += int64(report.Evicted)
		g.stats.Generation = g.generation
		report.Generation = g.generation
	}
	return report, nil
}

// Forget drops the verdict of one device and reports whether one was stored.
func (g *PostureGate) Forget(deviceID string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if deviceID == "" {
		return false, g.rejectLocked(ErrInvalidArgument)
	}
	device, ok := g.devices[deviceID]
	if !ok {
		return false, nil
	}
	g.removeDeviceLocked(device)
	return true, nil
}

// ForgetBatch drops the verdicts of every listed device and reports how many
// were stored.
func (g *PostureGate) ForgetBatch(deviceIDs []string) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	for _, deviceID := range deviceIDs {
		if deviceID == "" {
			return 0, g.rejectLocked(ErrInvalidArgument)
		}
	}

	removed := 0
	for _, deviceID := range deviceIDs {
		if device, ok := g.devices[deviceID]; ok {
			g.removeDeviceLocked(device)
			removed++
		}
	}
	return removed, nil
}

// Configure replaces the bounds. MaxDevices and VerdictTTL must be positive,
// the policy version must not move backwards and MaxDevices must be able to
// hold the devices that already hold a verdict. A successful configuration
// advances the generation; a policy version above the current one also marks
// every stored verdict pending.
func (g *PostureGate) Configure(cfg Config) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !validConfig(cfg) {
		return g.rejectLocked(ErrInvalidArgument)
	}
	if cfg.PolicyVersion < g.policy {
		return g.rejectLocked(fmt.Errorf("%w: %d is before %d", ErrVersionOrder, cfg.PolicyVersion, g.policy))
	}
	if len(g.devices) > cfg.MaxDevices {
		return g.rejectLocked(ErrDeviceLimit)
	}

	policyAdvanced := cfg.PolicyVersion > g.policy
	g.cfg = cfg
	if policyAdvanced {
		g.policy = cfg.PolicyVersion
		g.invalidateVerdictsLocked()
		g.invalidateOpenTicketsLocked()
	}
	g.generation++
	g.stats.Generation = g.generation
	g.stats.Policy = g.policy
	return nil
}

// Audit reports whether the verdict table, the open tickets, the policy version
// and the counters agree.
func (g *PostureGate) Audit() (PostureAudit, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.compactOrderedLocked()
	audit := PostureAudit{
		Devices:    len(g.devices),
		Tickets:    g.openTicketCount,
		Bytes:      g.residentBytesLocked(),
		Generation: g.generation,
		Policy:     g.policy,
	}
	for device := g.head; device != nil; device = device.next {
		verdict := device.verdict
		if verdict.State == PosturePending || verdict.PolicyVersion != g.policy {
			audit.Stale++
		}
	}
	return audit, nil
}

// Snapshot exports the gate as opaque bytes.
func (g *PostureGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.compactOrderedLocked()
	snapshot := postureSnapshot{
		Format:     snapshotFormatVersion,
		Config:     g.cfg,
		Generation: g.generation,
		Revision:   g.revision,
		Policy:     g.policy,
		TicketSeq:  g.ticketSeq,
		Ordered:    append([]PostureVerdict(nil), g.ordered...),
		Stats:      g.stats,
	}
	for device := g.head; device != nil; device = device.next {
		snapshot.Devices = append(snapshot.Devices, device.verdict)
	}
	for _, record := range g.tickets {
		if record.status == ticketOpen {
			snapshot.Tickets = append(snapshot.Tickets, record.ticket)
		}
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore replaces the whole gate state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (g *PostureGate) Restore(data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	var snapshot postureSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validatePostureSnapshot(&snapshot); err != nil {
		return err
	}

	devices := make(map[string]*postureDevice, len(snapshot.Devices))
	var head, tail *postureDevice
	for _, verdict := range snapshot.Devices {
		device := &postureDevice{verdict: verdict}
		devices[verdict.DeviceID] = device
		if head == nil {
			head = device
		} else {
			tail.next = device
			device.prev = tail
		}
		tail = device
	}

	tickets := make(map[string]*ticketRecord, len(snapshot.Tickets))
	for _, ticket := range snapshot.Tickets {
		tickets[ticket.TicketID] = &ticketRecord{ticket: ticket, status: ticketOpen}
	}

	g.cfg = snapshot.Config
	g.generation = snapshot.Generation
	g.revision = snapshot.Revision
	g.policy = snapshot.Policy
	g.ticketSeq = snapshot.TicketSeq
	g.openTicketCount = len(snapshot.Tickets)
	g.devices = devices
	g.tickets = tickets
	g.ordered = append([]PostureVerdict(nil), snapshot.Ordered...)
	g.orderDirty = false
	g.head = head
	g.tail = tail
	g.stats = snapshot.Stats
	g.stats.Generation = g.generation
	g.stats.Policy = g.policy
	return nil
}

func validateChecks(checks []PostureCheck) (int, int, error) {
	if len(checks) == 0 {
		return 0, 0, ErrInvalidArgument
	}
	passed := 0
	for _, check := range checks {
		if check.Name == "" {
			return 0, 0, ErrInvalidArgument
		}
		if check.Passing {
			passed++
		}
	}
	return len(checks), passed, nil
}

func validConfig(cfg Config) bool {
	return cfg.PolicyVersion > 0 && cfg.MaxDevices > 0 && cfg.VerdictTTL > 0
}

func verdictExpiredLocked(verdict PostureVerdict, currentPolicy, ttl int) bool {
	return currentPolicy-verdict.PolicyVersion > ttl
}

func (g *PostureGate) rejectLocked(err error) error {
	g.stats.Rejected++
	return err
}

func (g *PostureGate) writeVerdictLocked(deviceID string, policyVersion int, checkCount, passedCount int) PostureVerdict {
	g.revision++
	compliant := passedCount == checkCount
	state := PostureNonCompliant
	if compliant {
		state = PostureCompliant
	}
	verdict := PostureVerdict{
		DeviceID:      deviceID,
		Compliant:     compliant,
		State:         state,
		PolicyVersion: policyVersion,
		Checks:        checkCount,
		Passed:        passedCount,
		Revision:      g.revision,
		Generation:    g.generation,
	}

	if device, exists := g.devices[deviceID]; exists {
		g.adjustCategoryLocked(device.verdict, -1)
		device.verdict = verdict
		g.adjustCategoryLocked(verdict, +1)
		g.moveToTailLocked(device)
		g.upsertOrderedLocked(verdict)
		g.stats.Evaluations++
		return verdict
	}

	device := &postureDevice{verdict: verdict}
	g.devices[deviceID] = device
	g.appendTailLocked(device)
	g.upsertOrderedLocked(verdict)
	g.stats.Devices++
	g.adjustCategoryLocked(verdict, +1)
	g.stats.Evaluations++
	return verdict
}

func (g *PostureGate) adjustCategoryLocked(verdict PostureVerdict, direction int64) {
	switch verdict.State {
	case PostureCompliant:
		g.stats.Compliant += direction
	case PostureNonCompliant:
		g.stats.NonCompliant += direction
	case PosturePending:
		g.stats.Stale += direction
	}
}

func (g *PostureGate) invalidateVerdictsLocked() int {
	invalidated := 0
	for device := g.head; device != nil; device = device.next {
		device.verdict.State = PosturePending
		device.verdict.Compliant = false
		invalidated++
	}
	g.orderDirty = true
	g.stats.Compliant = 0
	g.stats.NonCompliant = 0
	g.stats.Stale = int64(invalidated)
	return invalidated
}

func (g *PostureGate) invalidateOpenTicketsLocked() {
	for _, record := range g.tickets {
		if record.status == ticketOpen {
			record.status = ticketPolicyInvalidated
		}
	}
	g.openTicketCount = 0
}

func (g *PostureGate) removeDeviceLocked(device *postureDevice) {
	verdict := device.verdict
	g.adjustCategoryLocked(verdict, -1)
	delete(g.devices, verdict.DeviceID)
	g.unlinkLocked(device)
	g.stats.Devices--
	g.orderDirty = true
}

func (g *PostureGate) appendTailLocked(device *postureDevice) {
	device.prev = g.tail
	device.next = nil
	if g.tail != nil {
		g.tail.next = device
	} else {
		g.head = device
	}
	g.tail = device
}

func (g *PostureGate) unlinkLocked(device *postureDevice) {
	if device.prev != nil {
		device.prev.next = device.next
	} else if g.head == device {
		g.head = device.next
	}
	if device.next != nil {
		device.next.prev = device.prev
	} else if g.tail == device {
		g.tail = device.prev
	}
	device.prev = nil
	device.next = nil
}

func (g *PostureGate) moveToTailLocked(device *postureDevice) {
	if g.tail == device {
		return
	}
	g.unlinkLocked(device)
	g.appendTailLocked(device)
}

func (g *PostureGate) upsertOrderedLocked(verdict PostureVerdict) {
	position := sort.Search(len(g.ordered), func(index int) bool {
		return g.ordered[index].DeviceID >= verdict.DeviceID
	})
	if position < len(g.ordered) && g.ordered[position].DeviceID == verdict.DeviceID {
		g.ordered[position] = verdict
		return
	}
	g.ordered = append(g.ordered, PostureVerdict{})
	copy(g.ordered[position+1:], g.ordered[position:])
	g.ordered[position] = verdict
}

func (g *PostureGate) compactOrderedLocked() {
	if !g.orderDirty {
		return
	}
	write := 0
	for _, cachedVerdict := range g.ordered {
		device, exists := g.devices[cachedVerdict.DeviceID]
		if !exists {
			continue
		}
		g.ordered[write] = device.verdict
		write++
	}
	g.ordered = g.ordered[:write]
	g.orderDirty = false
}

func (g *PostureGate) residentBytesLocked() int {
	var emptyVerdict PostureVerdict
	total := int(unsafe.Sizeof(PostureGate{})) + cap(g.ordered)*int(unsafe.Sizeof(emptyVerdict))
	total += len(g.devices) * (int(unsafe.Sizeof(postureDevice{})) + 128)
	for deviceID := range g.devices {
		total += len(deviceID)
	}
	for ticketID, record := range g.tickets {
		total += int(unsafe.Sizeof(ticketRecord{}))
		total += len(ticketID)
		total += len(record.ticket.TicketID)
		total += len(record.ticket.DeviceID)
	}
	return total
}

func validatePostureSnapshot(snapshot *postureSnapshot) error {
	if snapshot.Format != snapshotFormatVersion || !validConfig(snapshot.Config) {
		return fmt.Errorf("%w: unsupported snapshot format or configuration", ErrBadSnapshot)
	}
	if snapshot.Policy <= 0 || snapshot.Policy != snapshot.Config.PolicyVersion || snapshot.Generation == 0 {
		return fmt.Errorf("%w: inconsistent policy or generation", ErrBadSnapshot)
	}
	if len(snapshot.Ordered) != len(snapshot.Devices) || snapshot.Stats.Devices != len(snapshot.Devices) {
		return fmt.Errorf("%w: device index count mismatch", ErrBadSnapshot)
	}

	deviceByID := make(map[string]PostureVerdict, len(snapshot.Devices))
	var compliant, nonCompliant, stale int64
	for _, verdict := range snapshot.Devices {
		if verdict.DeviceID == "" {
			return fmt.Errorf("%w: empty verdict device id", ErrBadSnapshot)
		}
		if _, duplicate := deviceByID[verdict.DeviceID]; duplicate {
			return fmt.Errorf("%w: duplicate verdict device", ErrBadSnapshot)
		}
		deviceByID[verdict.DeviceID] = verdict
		if verdict.Checks <= 0 || verdict.Passed < 0 || verdict.Passed > verdict.Checks {
			return fmt.Errorf("%w: invalid check counts", ErrBadSnapshot)
		}
		if verdict.PolicyVersion <= 0 || verdict.PolicyVersion > snapshot.Policy {
			return fmt.Errorf("%w: verdict policy version outside snapshot", ErrBadSnapshot)
		}
		switch verdict.State {
		case PostureCompliant:
			compliant++
			if !verdict.Compliant || verdict.PolicyVersion != snapshot.Policy {
				return fmt.Errorf("%w: compliant verdict is not current", ErrBadSnapshot)
			}
		case PostureNonCompliant:
			nonCompliant++
			if verdict.Compliant || verdict.PolicyVersion != snapshot.Policy {
				return fmt.Errorf("%w: noncompliant verdict is not current", ErrBadSnapshot)
			}
		case PosturePending:
			stale++
			if verdict.Compliant {
				return fmt.Errorf("%w: pending verdict is marked compliant", ErrBadSnapshot)
			}
		default:
			return fmt.Errorf("%w: unknown verdict state", ErrBadSnapshot)
		}
	}

	orderedSet := make(map[string]struct{}, len(snapshot.Ordered))
	for index, orderedVerdict := range snapshot.Ordered {
		deviceID := orderedVerdict.DeviceID
		if deviceID == "" {
			return fmt.Errorf("%w: empty sorted device id", ErrBadSnapshot)
		}
		if index > 0 && snapshot.Ordered[index-1].DeviceID >= deviceID {
			return fmt.Errorf("%w: sorted device ids are not unique and ascending", ErrBadSnapshot)
		}
		expected, exists := deviceByID[deviceID]
		if !exists {
			return fmt.Errorf("%w: ordered verdict missing from verdict table", ErrBadSnapshot)
		}
		if orderedVerdict != expected {
			return fmt.Errorf("%w: ordered verdict does not match stored verdict", ErrBadSnapshot)
		}
		orderedSet[deviceID] = struct{}{}
	}
	if len(orderedSet) != len(deviceByID) {
		return fmt.Errorf("%w: sorted index and verdict table differ", ErrBadSnapshot)
	}
	if snapshot.Stats.Compliant != compliant ||
		snapshot.Stats.NonCompliant != nonCompliant ||
		snapshot.Stats.Stale != stale ||
		snapshot.Stats.Generation != snapshot.Generation ||
		snapshot.Stats.Policy != snapshot.Policy {
		return fmt.Errorf("%w: stored counters disagree with verdicts", ErrBadSnapshot)
	}

	ticketSet := make(map[string]struct{}, len(snapshot.Tickets))
	for _, ticket := range snapshot.Tickets {
		if ticket.TicketID == "" || ticket.DeviceID == "" {
			return fmt.Errorf("%w: empty ticket identity", ErrBadSnapshot)
		}
		if _, duplicate := ticketSet[ticket.TicketID]; duplicate {
			return fmt.Errorf("%w: duplicate ticket", ErrBadSnapshot)
		}
		ticketSet[ticket.TicketID] = struct{}{}
		if ticket.Checks <= 0 || ticket.Passed < 0 || ticket.Passed > ticket.Checks {
			return fmt.Errorf("%w: invalid ticket check counts", ErrBadSnapshot)
		}
		if ticket.PolicyVersion <= 0 || ticket.PolicyVersion > snapshot.Policy {
			return fmt.Errorf("%w: ticket policy version outside snapshot", ErrBadSnapshot)
		}
	}
	if snapshot.TicketSeq < uint64(len(snapshot.Tickets)) {
		return fmt.Errorf("%w: ticket sequence below open ticket count", ErrBadSnapshot)
	}
	return nil
}
