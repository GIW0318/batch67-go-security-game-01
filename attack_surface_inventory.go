package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"unsafe"
)

var errNotImplemented = errors.New("not implemented")

var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrHostLimit       = errors.New("host capacity reached")
	ErrHostUnknown     = errors.New("host is not known")
	ErrServiceLimit    = errors.New("service capacity reached")
	ErrRuleExists      = errors.New("rule already exists")
	ErrRevisionStale   = errors.New("scan revision is older than the last applied one")
	ErrRevisionOrder   = errors.New("scan revision bound must move forward")
	ErrTicketUnknown   = errors.New("scan ticket is not open")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

const (
	ActionAllow   = "allow"
	ActionDeny    = "deny"
	SurfaceOpen   = "open"
	SurfaceClosed = "closed"
	ProtocolTCP   = "tcp"
)

const (
	snapshotFormat  = "attack-surface-inventory"
	snapshotVersion = 1
)

type Config struct {
	MaxHosts     int
	MaxServices  int
	ScanRevision int
	SealBudget   int
}

type SurfaceRule struct {
	Host       string
	Port       int
	Action     string
	Generation uint64
}

type SurfaceEntry struct {
	Host       string
	Port       int
	Protocol   string
	State      string
	Revision   int
	Generation uint64
}

type ScanReport struct {
	Host       string
	Revision   int
	Opened     int
	Closed     int
	Services   int
	Generation uint64
}

type ScanTicket struct {
	TicketID   string
	Host       string
	Revision   int
	Rules      int
	Generation uint64
}

type SealReport struct {
	Examined   int
	Sealed     int
	Open       int
	Mismatched int
	BudgetLeft int
	Generation uint64
}

type SurfaceAudit struct {
	Hosts      int
	Services   int
	Rules      int
	Open       int
	Mismatched int
	Bytes      int
	Revision   int
	Generation uint64
}

type SurfaceStats struct {
	Hosts      int
	Services   int
	Rules      int
	Open       int
	Closed     int
	Scans      int64
	Seals      int64
	Rejected   int64
	Revision   int
	Generation uint64
}

type ruleRecord struct {
	Action     string
	Generation uint64
}

type serviceRecord struct {
	Port       int
	Revision   int
	Generation uint64
	Closed     bool
}

type surfaceHost struct {
	name           string
	rules          map[int]ruleRecord
	ruleOrder      []int
	ruleOrderDirty bool
	services       []serviceRecord
	revision       int
	openCount      int
	closedCount    int
	mismatchCount  int
}

type snapshotHost struct {
	Name     string         `json:"name"`
	Revision int            `json:"revision"`
	Rules    []SurfaceRule  `json:"rules"`
	Services []SurfaceEntry `json:"services"`
}

type snapshotDocument struct {
	Format        string         `json:"format"`
	Version       int            `json:"version"`
	Config        Config         `json:"config"`
	Generation    uint64         `json:"generation"`
	Revision      int            `json:"revision"`
	TicketSeq     uint64         `json:"ticket_seq"`
	SealAfterHost string         `json:"seal_after_host"`
	SealAfterPort int            `json:"seal_after_port"`
	Stats         SurfaceStats   `json:"stats"`
	Hosts         []snapshotHost `json:"hosts"`
	Tickets       []ScanTicket   `json:"tickets"`
}

type Inventory struct {
	cfg Config

	mu            sync.Mutex
	generation    uint64
	revision      int
	ticketSeq     uint64
	hosts         map[string]*surfaceHost
	hostOrder     []string
	tickets       map[string]ScanTicket
	sealAfterHost string
	sealAfterPort int
	mismatched    int
	stats         SurfaceStats
}

func NewInventory(cfg Config) *Inventory {
	return &Inventory{
		cfg:        cfg,
		generation: 1,
		hosts:      make(map[string]*surfaceHost),
		tickets:    make(map[string]ScanTicket),
		stats:      SurfaceStats{Generation: 1},
	}
}

func (inv *Inventory) Config() Config {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	return inv.cfg
}

func (inv *Inventory) Generation() uint64 {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	return inv.generation
}

func (inv *Inventory) Revision() int {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	return inv.revision
}

func (inv *Inventory) Stats() SurfaceStats {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	return inv.stats
}

func (inv *Inventory) HostCount() int {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	return len(inv.hosts)
}

func (inv *Inventory) ServiceCount() int {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	return inv.stats.Services
}

func (inv *Inventory) ResidentBytes() int {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	return inv.residentBytesLocked()
}

func (inv *Inventory) TicketCount() int {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	return len(inv.tickets)
}

func (inv *Inventory) Rule(host string, port int) (SurfaceRule, bool) {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	hostState, ok := inv.hosts[host]
	if !ok {
		return SurfaceRule{}, false
	}
	rule, ok := hostState.rules[port]
	if !ok {
		return SurfaceRule{}, false
	}
	return SurfaceRule{Host: host, Port: port, Action: rule.Action, Generation: rule.Generation}, true
}

func (inv *Inventory) Rules(host string) []SurfaceRule {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	hostState, ok := inv.hosts[host]
	if !ok {
		return nil
	}
	inv.ensureRuleOrderLocked(hostState)
	rules := make([]SurfaceRule, len(hostState.ruleOrder))
	for index, port := range hostState.ruleOrder {
		rule := hostState.rules[port]
		rules[index] = SurfaceRule{Host: hostState.name, Port: port, Action: rule.Action, Generation: rule.Generation}
	}
	return rules
}

func (inv *Inventory) Exposed(host string) []SurfaceEntry {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	hostState, ok := inv.hosts[host]
	if !ok {
		return nil
	}
	entries := make([]SurfaceEntry, hostState.openCount)
	write := 0
	for _, service := range hostState.services {
		if service.Closed {
			continue
		}
		entries[write] = inv.entryViewLocked(hostState.name, service)
		write++
	}
	return entries[:write]
}

func (inv *Inventory) Exposure() []SurfaceEntry {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	entries := make([]SurfaceEntry, inv.stats.Open)
	write := 0
	for _, hostName := range inv.hostOrder {
		hostState := inv.hosts[hostName]
		if hostState == nil {
			continue
		}
		for _, service := range hostState.services {
			if service.Closed {
				continue
			}
			entries[write] = inv.entryViewLocked(hostName, service)
			write++
		}
	}
	return entries[:write]
}

func (inv *Inventory) AddRule(host string, port int, action string) (SurfaceRule, error) {
	inv.mu.Lock()
	defer inv.mu.Unlock()

	if err := validateRuleInput(host, port, action); err != nil {
		return SurfaceRule{}, inv.rejectLocked(err)
	}
	hostState, exists := inv.hosts[host]
	if !exists {
		if len(inv.hosts) >= inv.cfg.MaxHosts {
			return SurfaceRule{}, inv.rejectLocked(ErrHostLimit)
		}
		hostState = newSurfaceHost(host)
		inv.hosts[host] = hostState
		inv.hostOrder = insertSortedString(inv.hostOrder, host)
	}
	if _, duplicate := hostState.rules[port]; duplicate {
		return SurfaceRule{}, inv.rejectLocked(ErrRuleExists)
	}

	generation := inv.advanceLocked()
	hostState.rules[port] = ruleRecord{Action: action, Generation: generation}
	hostState.ruleOrderDirty = true
	inv.stats.Rules++
	inv.stats.Hosts = len(inv.hosts)
	return SurfaceRule{Host: host, Port: port, Action: action, Generation: generation}, nil
}

func (inv *Inventory) AddRuleBatch(rules []SurfaceRule) ([]SurfaceRule, error) {
	inv.mu.Lock()
	defer inv.mu.Unlock()

	if len(rules) == 0 {
		return []SurfaceRule{}, nil
	}

	type ruleKey struct {
		host string
		port int
	}
	seenBatch := make(map[ruleKey]struct{}, len(rules))
	newHosts := make(map[string]struct{})
	for _, rule := range rules {
		if err := validateRuleInput(rule.Host, rule.Port, rule.Action); err != nil {
			return nil, inv.rejectLocked(err)
		}
		key := ruleKey{host: rule.Host, port: rule.Port}
		if _, duplicate := seenBatch[key]; duplicate {
			return nil, inv.rejectLocked(ErrRuleExists)
		}
		seenBatch[key] = struct{}{}
		if hostState, exists := inv.hosts[rule.Host]; exists {
			if _, duplicate := hostState.rules[rule.Port]; duplicate {
				return nil, inv.rejectLocked(ErrRuleExists)
			}
		} else {
			newHosts[rule.Host] = struct{}{}
		}
	}
	if len(inv.hosts)+len(newHosts) > inv.cfg.MaxHosts {
		return nil, inv.rejectLocked(ErrHostLimit)
	}

	generation := inv.advanceLocked()
	stored := make([]SurfaceRule, 0, len(rules))
	for _, ruleInput := range rules {
		hostState, exists := inv.hosts[ruleInput.Host]
		if !exists {
			hostState = newSurfaceHost(ruleInput.Host)
			inv.hosts[ruleInput.Host] = hostState
			inv.hostOrder = insertSortedString(inv.hostOrder, ruleInput.Host)
		}
		rule := SurfaceRule{
			Host:       ruleInput.Host,
			Port:       ruleInput.Port,
			Action:     ruleInput.Action,
			Generation: generation,
		}
		hostState.rules[rule.Port] = ruleRecord{Action: rule.Action, Generation: generation}
		hostState.ruleOrderDirty = true
		stored = append(stored, rule)
		inv.stats.Rules++
	}
	inv.stats.Hosts = len(inv.hosts)
	return stored, nil
}

func (inv *Inventory) RemoveRule(host string, port int) (bool, error) {
	inv.mu.Lock()
	defer inv.mu.Unlock()

	if host == "" || port < 1 || port > 65535 {
		return false, inv.rejectLocked(ErrInvalidArgument)
	}
	hostState, ok := inv.hosts[host]
	if !ok {
		return false, inv.rejectLocked(ErrHostUnknown)
	}
	if _, ok := hostState.rules[port]; !ok {
		return false, nil
	}

	generation := inv.advanceLocked()
	delete(hostState.rules, port)
	hostState.ruleOrderDirty = true
	inv.stats.Rules--

	if index := sort.Search(len(hostState.services), func(i int) bool {
		return hostState.services[i].Port >= port
	}); index < len(hostState.services) && hostState.services[index].Port == port {
		service := hostState.services[index]
		if !service.Closed {
			service.Closed = true
			hostState.openCount--
			inv.stats.Open--
			hostState.closedCount++
			inv.stats.Closed++
		}
		service.Generation = generation
		hostState.services[index] = service
	}
	return true, nil
}

func (inv *Inventory) RemoveHost(host string) (int, error) {
	inv.mu.Lock()
	defer inv.mu.Unlock()

	if host == "" {
		return 0, inv.rejectLocked(ErrInvalidArgument)
	}
	hostState, ok := inv.hosts[host]
	if !ok {
		return 0, inv.rejectLocked(ErrHostUnknown)
	}

	removedRules := len(hostState.rules)
	inv.stats.Rules -= removedRules
	inv.stats.Services -= len(hostState.services)
	inv.stats.Open -= hostState.openCount
	inv.stats.Closed -= hostState.closedCount
	inv.mismatched -= hostState.mismatchCount

	for ticketID, ticket := range inv.tickets {
		if ticket.Host == host {
			delete(inv.tickets, ticketID)
		}
	}

	delete(inv.hosts, host)
	inv.hostOrder = removeSortedString(inv.hostOrder, host)
	if inv.sealAfterHost == host {
		inv.sealAfterHost = ""
		inv.sealAfterPort = 0
	}
	inv.stats.Hosts = len(inv.hosts)
	inv.advanceLocked()
	return removedRules, nil
}

func (inv *Inventory) Scan(host string, revision int) (ScanReport, error) {
	inv.mu.Lock()
	defer inv.mu.Unlock()

	hostState, err := inv.checkScanLocked(host, revision)
	if err != nil {
		return ScanReport{}, inv.rejectLocked(err)
	}
	return inv.applyScanLocked(hostState, revision), nil
}

func (inv *Inventory) BeginScan(host string, revision int) (ScanTicket, error) {
	inv.mu.Lock()
	defer inv.mu.Unlock()

	hostState, err := inv.checkScanLocked(host, revision)
	if err != nil {
		return ScanTicket{}, inv.rejectLocked(err)
	}
	inv.ticketSeq++
	ticket := ScanTicket{
		TicketID:   fmt.Sprintf("scan-ticket-%d", inv.ticketSeq),
		Host:       host,
		Revision:   revision,
		Rules:      len(hostState.rules),
		Generation: inv.generation,
	}
	inv.tickets[ticket.TicketID] = ticket
	return ticket, nil
}

func (inv *Inventory) CommitScan(ticketID string) (ScanReport, error) {
	inv.mu.Lock()
	defer inv.mu.Unlock()

	if ticketID == "" {
		return ScanReport{}, inv.rejectLocked(ErrInvalidArgument)
	}
	ticket, ok := inv.tickets[ticketID]
	if !ok {
		return ScanReport{}, inv.rejectLocked(ErrTicketUnknown)
	}
	hostState, err := inv.checkScanLocked(ticket.Host, ticket.Revision)
	if err != nil {
		return ScanReport{}, inv.rejectLocked(err)
	}
	report := inv.applyScanLocked(hostState, ticket.Revision)
	delete(inv.tickets, ticketID)
	return report, nil
}

func (inv *Inventory) AbortScan(ticketID string) error {
	inv.mu.Lock()
	defer inv.mu.Unlock()

	if ticketID == "" {
		return inv.rejectLocked(ErrInvalidArgument)
	}
	if _, ok := inv.tickets[ticketID]; !ok {
		return inv.rejectLocked(ErrTicketUnknown)
	}
	delete(inv.tickets, ticketID)
	return nil
}

func (inv *Inventory) Seal() (SealReport, error) {
	inv.mu.Lock()
	defer inv.mu.Unlock()

	budget := inv.cfg.SealBudget
	report := SealReport{Generation: inv.generation, BudgetLeft: budget}
	inv.stats.Seals++
	if budget <= 0 {
		return report, nil
	}

	cursorHost := inv.sealAfterHost
	cursorPort := inv.sealAfterPort
	examined := 0
	sealed := 0
	var removalsByHost map[*surfaceHost][]int
	var affectedHosts []*surfaceHost

	for examined < budget {
		hostState, index, ok := inv.nextServiceAfterLocked(cursorHost, cursorPort)
		if !ok {
			cursorHost = ""
			cursorPort = 0
			break
		}
		service := hostState.services[index]
		cursorHost = hostState.name
		cursorPort = service.Port
		examined++

		if service.Closed {
			hostState.closedCount--
			inv.stats.Services--
			inv.stats.Closed--
			sealed++
			if removalsByHost == nil {
				removalsByHost = make(map[*surfaceHost][]int)
			}
			if _, exists := removalsByHost[hostState]; !exists {
				affectedHosts = append(affectedHosts, hostState)
			}
			removalsByHost[hostState] = append(removalsByHost[hostState], index)
		}
	}

	for _, hostState := range affectedHosts {
		removedIndexes := removalsByHost[hostState]
		sort.Ints(removedIndexes)
		hostState.services = compactServiceRecordsLocked(hostState.services, removedIndexes)
	}

	if cursorHost != "" {
		if _, _, ok := inv.nextServiceAfterLocked(cursorHost, cursorPort); !ok {
			cursorHost = ""
			cursorPort = 0
		}
	}

	inv.sealAfterHost = cursorHost
	inv.sealAfterPort = cursorPort
	report.Examined = examined
	report.Sealed = sealed
	report.Open = inv.stats.Open
	report.Mismatched = inv.mismatched
	report.BudgetLeft = budget - examined
	if sealed > 0 {
		inv.advanceLocked()
		report.Generation = inv.generation
	}
	return report, nil
}

func (inv *Inventory) Configure(cfg Config) error {
	inv.mu.Lock()
	defer inv.mu.Unlock()

	if !validConfig(cfg) {
		return inv.rejectLocked(ErrInvalidArgument)
	}
	if cfg.ScanRevision < inv.revision {
		return inv.rejectLocked(fmt.Errorf("%w: %d < %d", ErrRevisionOrder, cfg.ScanRevision, inv.revision))
	}
	if cfg.MaxHosts < len(inv.hosts) {
		return inv.rejectLocked(ErrHostLimit)
	}
	if cfg.MaxServices < inv.stats.Services {
		return inv.rejectLocked(ErrServiceLimit)
	}

	inv.cfg = cfg
	inv.advanceLocked()
	return nil
}

func (inv *Inventory) Audit() (SurfaceAudit, error) {
	inv.mu.Lock()
	defer inv.mu.Unlock()

	rules := 0
	services := 0
	open := 0
	mismatched := 0
	for _, hostName := range inv.hostOrder {
		hostState := inv.hosts[hostName]
		if hostState == nil {
			continue
		}
		rules += len(hostState.rules)
		for _, service := range hostState.services {
			services++
			if service.Closed {
				continue
			}
			open++
			rule, ok := hostState.rules[service.Port]
			if !ok || rule.Action != ActionAllow {
				mismatched++
			}
		}
	}

	return SurfaceAudit{
		Hosts:      len(inv.hosts),
		Services:   services,
		Rules:      rules,
		Open:       open,
		Mismatched: mismatched,
		Bytes:      inv.residentBytesLocked(),
		Revision:   inv.revision,
		Generation: inv.generation,
	}, nil
}

func (inv *Inventory) Snapshot() ([]byte, error) {
	inv.mu.Lock()
	defer inv.mu.Unlock()

	document := snapshotDocument{
		Format:        snapshotFormat,
		Version:       snapshotVersion,
		Config:        inv.cfg,
		Generation:    inv.generation,
		Revision:      inv.revision,
		TicketSeq:     inv.ticketSeq,
		SealAfterHost: inv.sealAfterHost,
		SealAfterPort: inv.sealAfterPort,
		Stats:         inv.stats,
		Hosts:         make([]snapshotHost, 0, len(inv.hostOrder)),
		Tickets:       make([]ScanTicket, 0, len(inv.tickets)),
	}

	for _, hostName := range inv.hostOrder {
		hostState := inv.hosts[hostName]
		if hostState == nil {
			continue
		}
		inv.ensureRuleOrderLocked(hostState)
		hostSnapshot := snapshotHost{
			Name:     hostName,
			Revision: hostState.revision,
			Rules:    make([]SurfaceRule, 0, len(hostState.ruleOrder)),
			Services: make([]SurfaceEntry, 0, len(hostState.services)),
		}
		for _, port := range hostState.ruleOrder {
			rule := hostState.rules[port]
			hostSnapshot.Rules = append(hostSnapshot.Rules, SurfaceRule{
				Host: hostName, Port: port, Action: rule.Action, Generation: rule.Generation,
			})
		}
		for _, service := range hostState.services {
			state := SurfaceOpen
			if service.Closed {
				state = SurfaceClosed
			}
			hostSnapshot.Services = append(hostSnapshot.Services, SurfaceEntry{
				Host:       hostName,
				Port:       service.Port,
				Protocol:   ProtocolTCP,
				State:      state,
				Revision:   service.Revision,
				Generation: service.Generation,
			})
		}
		document.Hosts = append(document.Hosts, hostSnapshot)
	}
	for _, ticket := range inv.tickets {
		document.Tickets = append(document.Tickets, ticket)
	}
	sort.Slice(document.Tickets, func(i, j int) bool {
		return document.Tickets[i].TicketID < document.Tickets[j].TicketID
	})

	data, err := json.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

func (inv *Inventory) Restore(data []byte) error {
	inv.mu.Lock()
	defer inv.mu.Unlock()

	var document snapshotDocument
	if err := json.Unmarshal(data, &document); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshotDocument(&document); err != nil {
		return err
	}

	nextHosts := make(map[string]*surfaceHost, len(document.Hosts))
	nextOrder := make([]string, 0, len(document.Hosts))
	mismatched := 0
	for _, hostSnapshot := range document.Hosts {
		hostState := newSurfaceHost(hostSnapshot.Name)
		hostState.revision = hostSnapshot.Revision
		for _, rule := range hostSnapshot.Rules {
			hostState.rules[rule.Port] = ruleRecord{Action: rule.Action, Generation: rule.Generation}
			hostState.ruleOrder = append(hostState.ruleOrder, rule.Port)
		}
		sort.Ints(hostState.ruleOrder)
		hostState.ruleOrderDirty = false
		for _, entry := range hostSnapshot.Services {
			service := serviceRecord{
				Port:       entry.Port,
				Revision:   entry.Revision,
				Generation: entry.Generation,
				Closed:     entry.State == SurfaceClosed,
			}
			hostState.services = append(hostState.services, service)
			switch entry.State {
			case SurfaceOpen:
				hostState.openCount++
				rule, ok := hostState.rules[entry.Port]
				if !ok || rule.Action != ActionAllow {
					hostState.mismatchCount++
					mismatched++
				}
			case SurfaceClosed:
				hostState.closedCount++
			}
		}
		sort.Slice(hostState.services, func(i, j int) bool {
			return hostState.services[i].Port < hostState.services[j].Port
		})
		nextHosts[hostSnapshot.Name] = hostState
		nextOrder = append(nextOrder, hostSnapshot.Name)
	}
	sort.Strings(nextOrder)

	nextTickets := make(map[string]ScanTicket, len(document.Tickets))
	for _, ticket := range document.Tickets {
		nextTickets[ticket.TicketID] = ticket
	}

	inv.cfg = document.Config
	inv.generation = document.Generation
	inv.revision = document.Revision
	inv.ticketSeq = document.TicketSeq
	inv.hosts = nextHosts
	inv.hostOrder = nextOrder
	inv.tickets = nextTickets
	inv.sealAfterHost = document.SealAfterHost
	inv.sealAfterPort = document.SealAfterPort
	inv.mismatched = mismatched
	inv.stats = document.Stats
	inv.stats.Generation = inv.generation
	inv.stats.Revision = inv.revision
	return nil
}

func (inv *Inventory) entryViewLocked(hostName string, service serviceRecord) SurfaceEntry {
	state := SurfaceOpen
	if service.Closed {
		state = SurfaceClosed
	}
	return SurfaceEntry{
		Host:       hostName,
		Port:       service.Port,
		Protocol:   ProtocolTCP,
		State:      state,
		Revision:   service.Revision,
		Generation: service.Generation,
	}
}

func newSurfaceHost(name string) *surfaceHost {
	return &surfaceHost{
		name:           name,
		rules:          make(map[int]ruleRecord),
		ruleOrder:      make([]int, 0),
		ruleOrderDirty: true,
		services:       make([]serviceRecord, 0),
	}
}

func validConfig(cfg Config) bool {
	return cfg.MaxHosts > 0 && cfg.MaxServices > 0 && cfg.ScanRevision > 0 && cfg.SealBudget > 0
}

func validateRuleInput(host string, port int, action string) error {
	if host == "" {
		return ErrInvalidArgument
	}
	if port < 1 || port > 65535 {
		return ErrInvalidArgument
	}
	if action != ActionAllow && action != ActionDeny {
		return ErrInvalidArgument
	}
	return nil
}

func (inv *Inventory) rejectLocked(err error) error {
	inv.stats.Rejected++
	return err
}

func (inv *Inventory) advanceLocked() uint64 {
	inv.generation++
	inv.stats.Generation = inv.generation
	return inv.generation
}

func (inv *Inventory) checkScanLocked(host string, revision int) (*surfaceHost, error) {
	if host == "" {
		return nil, ErrInvalidArgument
	}
	if revision <= 0 || revision > inv.cfg.ScanRevision {
		return nil, ErrInvalidArgument
	}
	hostState, ok := inv.hosts[host]
	if !ok {
		return nil, ErrHostUnknown
	}
	if revision < hostState.revision {
		return nil, ErrRevisionStale
	}
	projectedServices := inv.stats.Services - len(hostState.services) + len(hostState.rules)
	if projectedServices > inv.cfg.MaxServices {
		return nil, ErrServiceLimit
	}
	return hostState, nil
}

func (inv *Inventory) applyScanLocked(hostState *surfaceHost, revision int) ScanReport {
	inv.ensureRuleOrderLocked(hostState)
	generation := inv.advanceLocked()

	inv.stats.Services -= len(hostState.services)
	inv.stats.Open -= hostState.openCount
	inv.stats.Closed -= hostState.closedCount
	inv.mismatched -= hostState.mismatchCount

	services := hostState.services[:0]
	if cap(services) < len(hostState.ruleOrder) {
		services = make([]serviceRecord, 0, len(hostState.ruleOrder))
	}
	opened := 0
	closed := 0
	for _, port := range hostState.ruleOrder {
		rule := hostState.rules[port]
		isOpen := rule.Action == ActionAllow
		if isOpen {
			opened++
		} else {
			closed++
		}
		services = append(services, serviceRecord{
			Port:       port,
			Revision:   revision,
			Generation: generation,
			Closed:     !isOpen,
		})
	}

	hostState.services = services
	hostState.revision = revision
	hostState.openCount = opened
	hostState.closedCount = closed
	hostState.mismatchCount = 0

	inv.stats.Services += len(services)
	inv.stats.Open += opened
	inv.stats.Closed += closed
	inv.stats.Scans++
	if revision > inv.revision {
		inv.revision = revision
	}
	inv.stats.Revision = inv.revision

	return ScanReport{
		Host:       hostState.name,
		Revision:   revision,
		Opened:     opened,
		Closed:     closed,
		Services:   len(services),
		Generation: generation,
	}
}

func (inv *Inventory) ensureRuleOrderLocked(hostState *surfaceHost) {
	if !hostState.ruleOrderDirty {
		return
	}
	ports := make([]int, 0, len(hostState.rules))
	for port := range hostState.rules {
		ports = append(ports, port)
	}
	sort.Ints(ports)
	hostState.ruleOrder = ports
	hostState.ruleOrderDirty = false
}

func compactServiceRecordsLocked(services []serviceRecord, removedIndexes []int) []serviceRecord {
	if len(removedIndexes) == 0 {
		return services
	}
	write := 0
	removeAt := 0
	for read := 0; read < len(services); read++ {
		if removeAt < len(removedIndexes) && removedIndexes[removeAt] == read {
			removeAt++
			continue
		}
		services[write] = services[read]
		write++
	}
	for index := write; index < len(services); index++ {
		services[index] = serviceRecord{}
	}
	return services[:write]
}

func (inv *Inventory) nextServiceAfterLocked(afterHost string, afterPort int) (*surfaceHost, int, bool) {
	if afterHost == "" {
		for _, hostName := range inv.hostOrder {
			hostState := inv.hosts[hostName]
			if hostState != nil && len(hostState.services) > 0 {
				return hostState, 0, true
			}
		}
		return nil, 0, false
	}

	if hostState := inv.hosts[afterHost]; hostState != nil {
		index := sort.Search(len(hostState.services), func(i int) bool {
			return hostState.services[i].Port > afterPort
		})
		if index < len(hostState.services) {
			return hostState, index, true
		}
	}

	hostIndex := sort.SearchStrings(inv.hostOrder, afterHost)
	if hostIndex < len(inv.hostOrder) && inv.hostOrder[hostIndex] == afterHost {
		hostIndex++
	}
	for ; hostIndex < len(inv.hostOrder); hostIndex++ {
		hostState := inv.hosts[inv.hostOrder[hostIndex]]
		if hostState != nil && len(hostState.services) > 0 {
			return hostState, 0, true
		}
	}
	return nil, 0, false
}

func (inv *Inventory) residentBytesLocked() int {
	total := int(unsafe.Sizeof(Inventory{})) + cap(inv.hostOrder)*int(unsafe.Sizeof(string("")))
	for _, hostName := range inv.hostOrder {
		hostState := inv.hosts[hostName]
		if hostState == nil {
			continue
		}
		total += len(hostName)
		total += int(unsafe.Sizeof(*hostState))
		total += mapTableBytes(len(hostState.rules), int(unsafe.Sizeof(0)), int(unsafe.Sizeof(ruleRecord{})))
		total += cap(hostState.ruleOrder) * int(unsafe.Sizeof(0))
		total += cap(hostState.services) * int(unsafe.Sizeof(serviceRecord{}))
	}
	total += mapTableBytes(len(inv.tickets), int(unsafe.Sizeof(string(""))), int(unsafe.Sizeof(ScanTicket{})))
	for ticketID, ticket := range inv.tickets {
		total += len(ticketID) + len(ticket.Host) + len(ticket.TicketID)
	}
	return total
}

func mapTableBytes(count int, keySize, valueSize int) int {
	if count <= 0 {
		return 0
	}
	buckets := (count + 7) / 8
	return buckets*(keySize*8+valueSize*8+16) + count*(keySize+valueSize)
}

func insertSortedString(values []string, value string) []string {
	index := sort.SearchStrings(values, value)
	values = append(values, "")
	copy(values[index+1:], values[index:])
	values[index] = value
	return values
}

func removeSortedString(values []string, value string) []string {
	index := sort.SearchStrings(values, value)
	if index < len(values) && values[index] == value {
		return append(values[:index], values[index+1:]...)
	}
	return values
}

func validateSnapshotDocument(document *snapshotDocument) error {
	if document.Format != snapshotFormat || document.Version != snapshotVersion {
		return fmt.Errorf("%w: unsupported snapshot", ErrBadSnapshot)
	}
	if !validConfig(document.Config) || document.Generation == 0 {
		return fmt.Errorf("%w: invalid configuration or generation", ErrBadSnapshot)
	}
	if document.Stats.Generation != document.Generation {
		return fmt.Errorf("%w: generation counters disagree", ErrBadSnapshot)
	}
	if document.Revision < 0 || document.Stats.Revision != document.Revision {
		return fmt.Errorf("%w: revision counters disagree", ErrBadSnapshot)
	}

	seenHosts := make(map[string]struct{}, len(document.Hosts))
	totalRules := 0
	totalServices := 0
	totalOpen := 0
	totalClosed := 0
	newestRevision := 0
	for _, hostSnapshot := range document.Hosts {
		if hostSnapshot.Name == "" {
			return fmt.Errorf("%w: empty host", ErrBadSnapshot)
		}
		if _, duplicate := seenHosts[hostSnapshot.Name]; duplicate {
			return fmt.Errorf("%w: duplicate host", ErrBadSnapshot)
		}
		seenHosts[hostSnapshot.Name] = struct{}{}
		if hostSnapshot.Revision < 0 || hostSnapshot.Revision > document.Config.ScanRevision {
			return fmt.Errorf("%w: host revision outside bounds", ErrBadSnapshot)
		}
		if hostSnapshot.Revision > newestRevision {
			newestRevision = hostSnapshot.Revision
		}

		rulePorts := make(map[int]struct{}, len(hostSnapshot.Rules))
		rules := make(map[int]SurfaceRule, len(hostSnapshot.Rules))
		for _, rule := range hostSnapshot.Rules {
			if rule.Host != hostSnapshot.Name || validateRuleInput(rule.Host, rule.Port, rule.Action) != nil || rule.Generation == 0 {
				return fmt.Errorf("%w: invalid rule", ErrBadSnapshot)
			}
			if _, duplicate := rulePorts[rule.Port]; duplicate {
				return fmt.Errorf("%w: duplicate rule port", ErrBadSnapshot)
			}
			rulePorts[rule.Port] = struct{}{}
			rules[rule.Port] = rule
			totalRules++
		}

		servicePorts := make(map[int]struct{}, len(hostSnapshot.Services))
		for _, entry := range hostSnapshot.Services {
			if entry.Host != hostSnapshot.Name || entry.Port < 1 || entry.Port > 65535 {
				return fmt.Errorf("%w: invalid service identity", ErrBadSnapshot)
			}
			if _, duplicate := servicePorts[entry.Port]; duplicate {
				return fmt.Errorf("%w: duplicate service port", ErrBadSnapshot)
			}
			servicePorts[entry.Port] = struct{}{}
			if entry.Revision != hostSnapshot.Revision || entry.Generation == 0 {
				return fmt.Errorf("%w: service revision or generation mismatch", ErrBadSnapshot)
			}
			switch entry.State {
			case SurfaceOpen:
				totalOpen++
				rule, ok := rules[entry.Port]
				if !ok || rule.Action != ActionAllow {
					return fmt.Errorf("%w: open service without allow rule", ErrBadSnapshot)
				}
			case SurfaceClosed:
				totalClosed++
			default:
				return fmt.Errorf("%w: unknown service state", ErrBadSnapshot)
			}
			totalServices++
		}
	}

	if document.Revision != newestRevision {
		return fmt.Errorf("%w: newest revision mismatch", ErrBadSnapshot)
	}
	if document.Stats.Hosts != len(document.Hosts) ||
		document.Stats.Rules != totalRules ||
		document.Stats.Services != totalServices ||
		document.Stats.Open != totalOpen ||
		document.Stats.Closed != totalClosed {
		return fmt.Errorf("%w: stored counters disagree with tables", ErrBadSnapshot)
	}

	seenTickets := make(map[string]struct{}, len(document.Tickets))
	for _, ticket := range document.Tickets {
		if ticket.TicketID == "" || ticket.Host == "" || ticket.Generation == 0 {
			return fmt.Errorf("%w: invalid ticket identity", ErrBadSnapshot)
		}
		if _, duplicate := seenTickets[ticket.TicketID]; duplicate {
			return fmt.Errorf("%w: duplicate ticket", ErrBadSnapshot)
		}
		seenTickets[ticket.TicketID] = struct{}{}
		if _, ok := seenHosts[ticket.Host]; !ok {
			return fmt.Errorf("%w: ticket for unknown host", ErrBadSnapshot)
		}
		if ticket.Revision <= 0 || ticket.Revision > document.Config.ScanRevision {
			return fmt.Errorf("%w: ticket revision outside bounds", ErrBadSnapshot)
		}
	}
	if document.TicketSeq < uint64(len(document.Tickets)) {
		return fmt.Errorf("%w: ticket sequence below open tickets", ErrBadSnapshot)
	}
	if document.SealAfterHost != "" {
		if _, ok := seenHosts[document.SealAfterHost]; !ok {
			return fmt.Errorf("%w: seal cursor host missing", ErrBadSnapshot)
		}
		if document.SealAfterPort < 1 || document.SealAfterPort > 65535 {
			return fmt.Errorf("%w: seal cursor port invalid", ErrBadSnapshot)
		}
	}
	return nil
}
