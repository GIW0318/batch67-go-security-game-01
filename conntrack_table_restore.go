package task

import (
	"container/list"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"unsafe"
)

// Errors reported by the connection tracking table.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrEntryLimit        = errors.New("connection table capacity reached")
	ErrZoneLimit         = errors.New("zone capacity reached")
	ErrZoneUnknown       = errors.New("zone is not known")
	ErrPolicyDeny        = errors.New("zone policy does not allow new connections")
	ErrConnExists        = errors.New("connection already exists")
	ErrConnMissing       = errors.New("connection not found")
	ErrConnState         = errors.New("connection is not in a usable state")
	ErrEpochStale        = errors.New("zone epoch is not current")
	ErrExpectationExists = errors.New("expectation already exists")
	ErrExpectationLimit  = errors.New("expectation capacity reached")
	ErrBadSnapshot       = errors.New("malformed snapshot")
	ErrTicketUnknown     = errors.New("open ticket is unknown")
)

// Connection states and zone policies kept by the table.
const (
	ConnNew         = "new"
	ConnEstablished = "established"
	ConnClosed      = "closed"

	ZoneAllow = "allow"
	ZoneDeny  = "deny"

	snapshotFormat = "gsb-conntrack-table-restore/v1"
)

// Config bounds one connection tracking table.
type Config struct {
	MaxEntries       int
	MaxExpectations  int
	ZoneCap          int
	CompactionBudget int
}

// Flow is one directional transport tuple.
type Flow struct {
	Src     string
	Dst     string
	SrcPort int
	DstPort int
	Proto   string
}

// Conn is one tracked connection.
type Conn struct {
	Zone       string
	Flow       Flow
	State      string
	Revision   uint64
	Generation uint64
}

// Expectation is one expected inbound flow tied to a master connection.
type Expectation struct {
	Zone       string
	Flow       Flow
	Master     Flow
	Generation uint64
}

// OpenTicket is a staged new connection.
type OpenTicket struct {
	TicketID string
	Zone     string
	Flow     Flow
	Epoch    uint64
}

// ZonePolicyReport is the outcome of one zone policy change.
type ZonePolicyReport struct {
	Zone       string
	Policy     string
	Previous   string
	Epoch      uint64
	Cleared    int
	Revision   uint64
	Generation uint64
}

// CompactReport is the outcome of one bounded compaction pass.
type CompactReport struct {
	Examined   int
	Dropped    int
	Kept       int
	BudgetLeft int
	Generation uint64
}

// ConntrackAudit is a consistency read of the table.
type ConntrackAudit struct {
	Conns        int
	Established  int
	Expectations int
	Zones        int
	Denied       int
	Bytes        int
	Generation   uint64
}

// ConntrackStats counts the activity of one table.
type ConntrackStats struct {
	Conns        int
	Established  int
	Closed       int
	Expectations int
	Opens        int64
	Establishes  int64
	Lookups      int64
	Compactions  int64
	Rejected     int64
	Generation   uint64
}

type endpointKey struct {
	Host string
	Port int
}

// tupleKey is the zone-scoped, direction-independent identity of one
// bidirectional connection. Both orientations of a Flow normalize to it.
type tupleKey struct {
	Zone  string
	Proto string
	A     endpointKey
	B     endpointKey
}

type expectationKey struct {
	Zone string
	Flow Flow
}

// zoneState is one zone with its policy and epoch.
type zoneState struct {
	policy string
	epoch  uint64
}

// connEntry is one tracked connection plus the order it was inserted in.
type connEntry struct {
	conn Conn
	seq  uint64
}

type snapshotConnection struct {
	Sequence   uint64 `json:"sequence"`
	Connection Conn   `json:"connection"`
}

type snapshotFile struct {
	Format         string               `json:"format"`
	Config         Config               `json:"config"`
	Generation     uint64               `json:"generation"`
	Revision       uint64               `json:"revision"`
	Sequence       uint64               `json:"sequence"`
	TicketSequence uint64               `json:"ticket_sequence"`
	Stats          ConntrackStats       `json:"stats"`
	Connections    []snapshotConnection `json:"connections"`
	Expectations   []Expectation        `json:"expectations"`
	Tickets        []OpenTicket         `json:"tickets"`
}

// ConntrackTable arbitrates connections, zones, expectations and the
// compaction budget that the runtime and the restore path share.
type ConntrackTable struct {
	cfg Config

	mu          sync.Mutex
	generation  uint64
	revision    uint64
	sequence    uint64
	ticketSeq   uint64
	zones       map[string]*zoneState
	conns       map[tupleKey]*connEntry
	order       *list.List
	compactScan *list.Element
	expect      map[expectationKey]Expectation
	tickets     map[string]OpenTicket
	stats       ConntrackStats
}

// NewConntrack builds an empty table at generation 1.
func NewConntrack(cfg Config) *ConntrackTable {
	return &ConntrackTable{
		cfg:        cfg,
		generation: 1,
		zones:      make(map[string]*zoneState),
		conns:      make(map[tupleKey]*connEntry),
		order:      list.New(),
		expect:     make(map[expectationKey]Expectation),
		tickets:    make(map[string]OpenTicket),
		stats:      ConntrackStats{Generation: 1},
	}
}

// Config returns the bounds the table was built with.
func (t *ConntrackTable) Config() Config {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cfg
}

// Generation reports the current table generation.
func (t *ConntrackTable) Generation() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.generation
}

// Stats returns the counters of the table.
func (t *ConntrackTable) Stats() ConntrackStats {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stats
}

// ConnCount reports how many connections the table holds.
func (t *ConntrackTable) ConnCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.conns)
}

// ExpectationCount reports how many expectations the table holds.
func (t *ConntrackTable) ExpectationCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.expect)
}

// ZoneCount reports how many zones the table tracks.
func (t *ConntrackTable) ZoneCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.zones)
}

// TicketCount reports how many open tickets are staged.
func (t *ConntrackTable) TicketCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.tickets)
}

// ResidentBytes reports an estimate of the memory owned by the table.
func (t *ConntrackTable) ResidentBytes() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.residentBytesLocked()
}

// ZonePolicy reports the policy of one zone; an untracked zone reports the
// default allow policy.
func (t *ConntrackTable) ZonePolicy(zone string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if zone := t.zones[zone]; zone != nil {
		return zone.policy
	}
	return ZoneAllow
}

// ZoneEpoch reports the epoch of one zone; an untracked zone reports 1.
func (t *ConntrackTable) ZoneEpoch(zone string) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if zone := t.zones[zone]; zone != nil {
		return zone.epoch
	}
	return 1
}

// Conn reports one connection by its exact stored tuple.
func (t *ConntrackTable) Conn(zone string, flow Flow) (Conn, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	entry, ok := t.conns[tupleKeyFor(zone, flow)]
	if !ok || entry.conn.Zone != zone || entry.conn.Flow != flow {
		return Conn{}, false
	}
	return entry.conn, true
}

// Conns reports every connection in ascending zone then tuple order.
func (t *ConntrackTable) Conns() []Conn {
	t.mu.Lock()
	defer t.mu.Unlock()
	conns := make([]Conn, 0, len(t.conns))
	for _, entry := range t.conns {
		conns = append(conns, entry.conn)
	}
	sort.Slice(conns, func(i, j int) bool {
		return compareConn(conns[i], conns[j]) < 0
	})
	return conns
}

// Zones reports every tracked zone in ascending order.
func (t *ConntrackTable) Zones() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	zones := make([]string, 0, len(t.zones))
	for zone := range t.zones {
		zones = append(zones, zone)
	}
	sort.Strings(zones)
	return zones
}

// Expectations reports every expectation in ascending zone then tuple order.
func (t *ConntrackTable) Expectations() []Expectation {
	t.mu.Lock()
	defer t.mu.Unlock()
	expectations := make([]Expectation, 0, len(t.expect))
	for _, expectation := range t.expect {
		expectations = append(expectations, expectation)
	}
	sort.Slice(expectations, func(i, j int) bool {
		if comparison := compareStrings(expectations[i].Zone, expectations[j].Zone); comparison != 0 {
			return comparison < 0
		}
		return compareFlow(expectations[i].Flow, expectations[j].Flow) < 0
	})
	return expectations
}

// Open starts one new connection in one zone.
func (t *ConntrackTable) Open(zone string, flow Flow) (Conn, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !validZone(zone) || !validFlow(flow) {
		return Conn{}, t.rejectLocked(ErrInvalidArgument)
	}
	zoneState, err := t.prepareOpenLocked(zone, flow, 0, false)
	if err != nil {
		return Conn{}, t.rejectLocked(err)
	}
	return t.insertConnLocked(zone, flow, ConnNew, zoneState.epoch), nil
}

// OpenAt starts one new connection only when the zone epoch is current.
func (t *ConntrackTable) OpenAt(zone string, flow Flow, epoch uint64) (Conn, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !validZone(zone) || !validFlow(flow) {
		return Conn{}, t.rejectLocked(ErrInvalidArgument)
	}
	zoneState, err := t.prepareOpenLocked(zone, flow, epoch, true)
	if err != nil {
		return Conn{}, t.rejectLocked(err)
	}
	return t.insertConnLocked(zone, flow, ConnNew, zoneState.epoch), nil
}

func (t *ConntrackTable) prepareOpenLocked(zone string, flow Flow, epoch uint64, exactEpoch bool) (*zoneState, error) {
	currentZone := t.zones[zone]
	currentEpoch := uint64(1)
	if currentZone != nil {
		currentEpoch = currentZone.epoch
	}
	if exactEpoch && epoch != currentEpoch {
		return nil, ErrEpochStale
	}
	if currentZone == nil && len(t.zones) >= t.cfg.ZoneCap {
		return nil, ErrZoneLimit
	}
	key := tupleKeyFor(zone, flow)
	if _, exists := t.conns[key]; exists {
		return nil, ErrConnExists
	}
	if currentZone != nil && currentZone.policy != ZoneAllow {
		return nil, ErrPolicyDeny
	}
	if len(t.conns) >= t.cfg.MaxEntries {
		return nil, ErrEntryLimit
	}
	if currentZone == nil {
		currentZone = &zoneState{policy: ZoneAllow, epoch: 1}
		t.zones[zone] = currentZone
	}
	return currentZone, nil
}

// BeginOpen stages one new connection and records the zone epoch observed by
// the caller. No connection is inserted until the ticket is committed.
func (t *ConntrackTable) BeginOpen(zone string, flow Flow) (OpenTicket, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !validZone(zone) || !validFlow(flow) {
		return OpenTicket{}, t.rejectLocked(ErrInvalidArgument)
	}
	zoneState, err := t.requireZoneLocked(zone)
	if err != nil {
		return OpenTicket{}, t.rejectLocked(err)
	}
	key := tupleKeyFor(zone, flow)
	if _, exists := t.conns[key]; exists {
		return OpenTicket{}, t.rejectLocked(ErrConnExists)
	}
	if len(t.conns) >= t.cfg.MaxEntries {
		return OpenTicket{}, t.rejectLocked(ErrEntryLimit)
	}
	t.ticketSeq++
	ticket := OpenTicket{
		TicketID: fmt.Sprintf("open-ticket-%d", t.ticketSeq),
		Zone:     zone,
		Flow:     flow,
		Epoch:    zoneState.epoch,
	}
	t.tickets[ticket.TicketID] = ticket
	return ticket, nil
}

// CommitOpen inserts the connection of one open ticket after rechecking the
// ticket epoch, current policy, tuple uniqueness and entry capacity.
func (t *ConntrackTable) CommitOpen(ticketID string) (Conn, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ticketID == "" {
		return Conn{}, t.rejectLocked(ErrInvalidArgument)
	}
	ticket, exists := t.tickets[ticketID]
	if !exists {
		return Conn{}, t.rejectLocked(ErrTicketUnknown)
	}
	zoneState, err := t.requireZoneLocked(ticket.Zone)
	if err != nil {
		return Conn{}, t.rejectLocked(err)
	}
	if ticket.Epoch != zoneState.epoch {
		return Conn{}, t.rejectLocked(ErrEpochStale)
	}
	if zoneState.policy != ZoneAllow {
		return Conn{}, t.rejectLocked(ErrPolicyDeny)
	}
	key := tupleKeyFor(ticket.Zone, ticket.Flow)
	if _, exists := t.conns[key]; exists {
		return Conn{}, t.rejectLocked(ErrConnExists)
	}
	if len(t.conns) >= t.cfg.MaxEntries {
		return Conn{}, t.rejectLocked(ErrEntryLimit)
	}
	delete(t.tickets, ticketID)
	return t.insertConnLocked(ticket.Zone, ticket.Flow, ConnNew, ticket.Epoch), nil
}

// AbortOpen removes one staged ticket without inserting a connection.
func (t *ConntrackTable) AbortOpen(ticketID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ticketID == "" {
		return t.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := t.tickets[ticketID]; !exists {
		return t.rejectLocked(ErrTicketUnknown)
	}
	delete(t.tickets, ticketID)
	return nil
}

// Establish moves one new connection to established.
func (t *ConntrackTable) Establish(zone string, flow Flow) (Conn, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !validZone(zone) || !validFlow(flow) {
		return Conn{}, t.rejectLocked(ErrInvalidArgument)
	}
	if _, err := t.requireZoneLocked(zone); err != nil {
		return Conn{}, t.rejectLocked(err)
	}
	entry, exists := t.conns[tupleKeyFor(zone, flow)]
	if !exists {
		return Conn{}, t.rejectLocked(ErrConnMissing)
	}
	if entry.conn.State != ConnNew {
		return Conn{}, t.rejectLocked(ErrConnState)
	}
	t.revision++
	entry.conn.State = ConnEstablished
	entry.conn.Revision = t.revision
	t.stats.Established++
	t.stats.Establishes++
	return entry.conn, nil
}

// CloseConn moves one new or established connection to closed.
func (t *ConntrackTable) CloseConn(zone string, flow Flow) (Conn, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !validZone(zone) || !validFlow(flow) {
		return Conn{}, t.rejectLocked(ErrInvalidArgument)
	}
	if _, err := t.requireZoneLocked(zone); err != nil {
		return Conn{}, t.rejectLocked(err)
	}
	entry, exists := t.conns[tupleKeyFor(zone, flow)]
	if !exists {
		return Conn{}, t.rejectLocked(ErrConnMissing)
	}
	if entry.conn.State != ConnNew && entry.conn.State != ConnEstablished {
		return Conn{}, t.rejectLocked(ErrConnState)
	}
	if entry.conn.State == ConnEstablished {
		t.stats.Established--
	}
	t.revision++
	entry.conn.State = ConnClosed
	entry.conn.Revision = t.revision
	t.stats.Closed++
	return entry.conn, nil
}

// Lookup reports one connection by either direction of its tuple.
func (t *ConntrackTable) Lookup(zone string, flow Flow) (Conn, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stats.Lookups++
	if !validZone(zone) || !validFlow(flow) {
		return Conn{}, false
	}
	entry, exists := t.conns[tupleKeyFor(zone, flow)]
	if !exists {
		return Conn{}, false
	}
	return entry.conn, true
}

// LookupAt reports one connection by either direction only when the supplied
// zone epoch is current.
func (t *ConntrackTable) LookupAt(zone string, flow Flow, epoch uint64) (Conn, bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !validZone(zone) || !validFlow(flow) {
		return Conn{}, false, t.rejectLocked(ErrInvalidArgument)
	}
	currentZone := t.zones[zone]
	if currentZone == nil {
		return Conn{}, false, t.rejectLocked(ErrZoneUnknown)
	}
	if epoch != currentZone.epoch {
		return Conn{}, false, t.rejectLocked(ErrEpochStale)
	}
	entry, exists := t.conns[tupleKeyFor(zone, flow)]
	if !exists {
		return Conn{}, false, nil
	}
	return entry.conn, true, nil
}

// Expect registers one expected inbound flow for a tracked master connection.
func (t *ConntrackTable) Expect(zone string, flow, master Flow) (Expectation, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !validZone(zone) || !validFlow(flow) || !validFlow(master) {
		return Expectation{}, t.rejectLocked(ErrInvalidArgument)
	}
	zoneState, err := t.requireZoneLocked(zone)
	if err != nil {
		return Expectation{}, t.rejectLocked(err)
	}
	if _, exists := t.conns[tupleKeyFor(zone, master)]; !exists {
		return Expectation{}, t.rejectLocked(ErrConnMissing)
	}
	key := expectationKey{Zone: zone, Flow: flow}
	if _, exists := t.expect[key]; exists {
		return Expectation{}, t.rejectLocked(ErrExpectationExists)
	}
	if len(t.expect) >= t.cfg.MaxExpectations {
		return Expectation{}, t.rejectLocked(ErrExpectationLimit)
	}
	expectation := Expectation{
		Zone:       zone,
		Flow:       flow,
		Master:     master,
		Generation: zoneState.epoch,
	}
	t.expect[key] = expectation
	t.stats.Expectations++
	return expectation, nil
}

// DropExpectation removes one expectation and reports whether one was stored.
func (t *ConntrackTable) DropExpectation(zone string, flow Flow) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !validZone(zone) || !validFlow(flow) {
		return false, t.rejectLocked(ErrInvalidArgument)
	}
	key := expectationKey{Zone: zone, Flow: flow}
	if _, exists := t.expect[key]; !exists {
		return false, nil
	}
	delete(t.expect, key)
	t.stats.Expectations--
	return true, nil
}

// SetZonePolicy replaces one zone policy and advances the zone epoch and the
// table generation. A deny transition closes every non-closed connection.
func (t *ConntrackTable) SetZonePolicy(zone, policy string) (ZonePolicyReport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if zone == "" || (policy != ZoneAllow && policy != ZoneDeny) {
		return ZonePolicyReport{}, t.rejectLocked(ErrInvalidArgument)
	}
	currentZone := t.zones[zone]
	if currentZone == nil {
		return ZonePolicyReport{}, t.rejectLocked(ErrZoneUnknown)
	}
	previous := currentZone.policy
	if previous == policy {
		return ZonePolicyReport{
			Zone:       zone,
			Policy:     policy,
			Previous:   previous,
			Epoch:      currentZone.epoch,
			Revision:   t.revision,
			Generation: t.generation,
		}, nil
	}

	currentZone.policy = policy
	currentZone.epoch++
	t.generation++
	t.stats.Generation = t.generation
	cleared := 0
	for element := t.order.Front(); element != nil; element = element.Next() {
		entry := element.Value.(*connEntry)
		if entry.conn.Zone != zone {
			continue
		}
		if t.closeEntryLocked(entry) {
			cleared++
		}
	}
	return ZonePolicyReport{
		Zone:       zone,
		Policy:     policy,
		Previous:   previous,
		Epoch:      currentZone.epoch,
		Cleared:    cleared,
		Revision:   t.revision,
		Generation: t.generation,
	}, nil
}

// Compact inspects at most CompactionBudget connections from the persistent
// oldest-first scan cursor and drops closed entries.
func (t *ConntrackTable) Compact() (CompactReport, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	budget := t.cfg.CompactionBudget
	if budget < 0 {
		return CompactReport{}, t.rejectLocked(ErrInvalidArgument)
	}
	t.stats.Compactions++
	if budget == 0 {
		return CompactReport{Generation: t.generation}, nil
	}

	examined := 0
	dropped := 0
	cursor := t.compactScan
	if cursor == nil {
		cursor = t.order.Front()
	}
	for cursor != nil && examined < budget {
		examined++
		entry := cursor.Value.(*connEntry)
		next := cursor.Next()
		if entry.conn.State == ConnClosed {
			delete(t.conns, tupleKeyFor(entry.conn.Zone, entry.conn.Flow))
			t.order.Remove(cursor)
			t.stats.Closed--
			t.stats.Conns--
			dropped++
		}
		cursor = next
	}
	t.compactScan = cursor

	if dropped > 0 {
		t.generation++
		t.stats.Generation = t.generation
	}
	return CompactReport{
		Examined:   examined,
		Dropped:    dropped,
		Kept:       len(t.conns),
		BudgetLeft: budget - examined,
		Generation: t.generation,
	}, nil
}

// Configure replaces and validates all bounds.
func (t *ConntrackTable) Configure(cfg Config) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !validConfig(cfg) {
		return t.rejectLocked(ErrInvalidArgument)
	}
	if len(t.conns) > cfg.MaxEntries {
		return t.rejectLocked(ErrEntryLimit)
	}
	if len(t.expect) > cfg.MaxExpectations {
		return t.rejectLocked(ErrExpectationLimit)
	}
	if len(t.zones) > cfg.ZoneCap {
		return t.rejectLocked(ErrZoneLimit)
	}
	t.cfg = cfg
	t.generation++
	t.stats.Generation = t.generation
	return nil
}

// Audit reports whether the tables and counters agree.
func (t *ConntrackTable) Audit() (ConntrackAudit, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	established := 0
	denied := 0
	for _, entry := range t.conns {
		switch entry.conn.State {
		case ConnEstablished:
			established++
		case ConnNew, ConnClosed:
		default:
			return ConntrackAudit{}, fmt.Errorf("%w: unknown connection state", ErrBadSnapshot)
		}
		zoneState := t.zones[entry.conn.Zone]
		if zoneState != nil && zoneState.policy == ZoneDeny && entry.conn.State != ConnClosed {
			denied++
		}
	}
	return ConntrackAudit{
		Conns:        len(t.conns),
		Established:  established,
		Expectations: len(t.expect),
		Zones:        len(t.zones),
		Denied:       denied,
		Bytes:        t.residentBytesLocked(),
		Generation:   t.generation,
	}, nil
}

// Snapshot exports the shared connection facts, expectations, tickets and
// counters. Zone policies remain live firewall state and are not serialized.
func (t *ConntrackTable) Snapshot() ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	snapshot := snapshotFile{
		Format:         snapshotFormat,
		Config:         t.cfg,
		Generation:     t.generation,
		Revision:       t.revision,
		Sequence:       t.sequence,
		TicketSequence: t.ticketSeq,
		Stats:          t.stats,
		Connections:    make([]snapshotConnection, 0, len(t.conns)),
		Expectations:   make([]Expectation, 0, len(t.expect)),
		Tickets:        make([]OpenTicket, 0, len(t.tickets)),
	}
	for element := t.order.Front(); element != nil; element = element.Next() {
		entry := element.Value.(*connEntry)
		snapshot.Connections = append(snapshot.Connections, snapshotConnection{
			Sequence:   entry.seq,
			Connection: entry.conn,
		})
	}
	for _, expectation := range t.expect {
		snapshot.Expectations = append(snapshot.Expectations, expectation)
	}
	sort.Slice(snapshot.Expectations, func(i, j int) bool {
		if comparison := compareStrings(snapshot.Expectations[i].Zone, snapshot.Expectations[j].Zone); comparison != 0 {
			return comparison < 0
		}
		return compareFlow(snapshot.Expectations[i].Flow, snapshot.Expectations[j].Flow) < 0
	})
	for _, ticket := range t.tickets {
		snapshot.Tickets = append(snapshot.Tickets, ticket)
	}
	sort.Slice(snapshot.Tickets, func(i, j int) bool {
		return snapshot.Tickets[i].TicketID < snapshot.Tickets[j].TicketID
	})
	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore atomically replaces connection, expectation, ticket and counter
// state. Live zone policies and epochs are preserved. Active snapshot facts
// that violate a denied zone's current policy are omitted during restore;
// closed snapshot entries remain tombstones for bounded compaction.
func (t *ConntrackTable) Restore(data []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(data) == 0 {
		return fmt.Errorf("%w: empty payload", ErrBadSnapshot)
	}
	var snapshot snapshotFile
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshot(&snapshot); err != nil {
		return err
	}

	sort.SliceStable(snapshot.Connections, func(i, j int) bool {
		return snapshot.Connections[i].Sequence < snapshot.Connections[j].Sequence
	})

	newZones := make(map[string]*zoneState, len(t.zones)+len(snapshot.Connections)+len(snapshot.Expectations)+len(snapshot.Tickets))
	for zone, state := range t.zones {
		newZones[zone] = state
	}
	for _, connection := range snapshot.Connections {
		zone := connection.Connection.Zone
		if _, exists := newZones[zone]; !exists {
			newZones[zone] = &zoneState{policy: ZoneAllow, epoch: 1}
		}
	}
	for _, expectation := range snapshot.Expectations {
		if _, exists := newZones[expectation.Zone]; !exists {
			newZones[expectation.Zone] = &zoneState{policy: ZoneAllow, epoch: 1}
		}
	}
	for _, ticket := range snapshot.Tickets {
		if _, exists := newZones[ticket.Zone]; !exists {
			newZones[ticket.Zone] = &zoneState{policy: ZoneAllow, epoch: 1}
		}
	}

	newConns := make(map[tupleKey]*connEntry, len(snapshot.Connections))
	newOrder := list.New()
	restoredStats := snapshot.Stats
	retainedKeys := make(map[tupleKey]struct{}, len(snapshot.Connections))
	for _, item := range snapshot.Connections {
		connection := item.Connection
		zoneState := newZones[connection.Zone]
		if zoneState.policy == ZoneDeny && connection.State != ConnClosed {
			if connection.State == ConnEstablished {
				restoredStats.Established--
			}
			restoredStats.Conns--
			continue
		}
		entry := &connEntry{conn: connection, seq: item.Sequence}
		key := tupleKeyFor(connection.Zone, connection.Flow)
		newConns[key] = entry
		retainedKeys[key] = struct{}{}
		newOrder.PushBack(entry)
	}

	newExpectations := make(map[expectationKey]Expectation, len(snapshot.Expectations))
	for _, expectation := range snapshot.Expectations {
		masterKey := tupleKeyFor(expectation.Zone, expectation.Master)
		if _, exists := retainedKeys[masterKey]; !exists {
			restoredStats.Expectations--
			continue
		}
		newExpectations[expectationKey{Zone: expectation.Zone, Flow: expectation.Flow}] = expectation
	}
	newTickets := make(map[string]OpenTicket, len(snapshot.Tickets))
	for _, ticket := range snapshot.Tickets {
		newTickets[ticket.TicketID] = ticket
	}

	t.cfg = snapshot.Config
	t.generation = snapshot.Generation
	t.revision = snapshot.Revision
	t.sequence = snapshot.Sequence
	t.ticketSeq = snapshot.TicketSequence
	t.zones = newZones
	t.conns = newConns
	t.order = newOrder
	t.compactScan = nil
	t.expect = newExpectations
	t.tickets = newTickets
	restoredStats.Generation = t.generation
	t.stats = restoredStats
	return nil
}

func (t *ConntrackTable) rejectLocked(err error) error {
	t.stats.Rejected++
	return err
}

func (t *ConntrackTable) requireZoneLocked(zone string) (*zoneState, error) {
	state := t.zones[zone]
	if state == nil {
		return nil, ErrZoneUnknown
	}
	return state, nil
}

func (t *ConntrackTable) insertConnLocked(zone string, flow Flow, state string, generation uint64) Conn {
	t.sequence++
	t.revision++
	connection := Conn{
		Zone:       zone,
		Flow:       flow,
		State:      state,
		Revision:   t.revision,
		Generation: generation,
	}
	entry := &connEntry{conn: connection, seq: t.sequence}
	t.conns[tupleKeyFor(zone, flow)] = entry
	t.order.PushBack(entry)
	t.stats.Conns++
	if state == ConnEstablished {
		t.stats.Established++
	}
	if state == ConnClosed {
		t.stats.Closed++
	}
	t.stats.Opens++
	return connection
}

func (t *ConntrackTable) closeEntryLocked(entry *connEntry) bool {
	connection := &entry.conn
	if connection.State != ConnNew && connection.State != ConnEstablished {
		return false
	}
	if connection.State == ConnEstablished {
		t.stats.Established--
	}
	connection.State = ConnClosed
	t.stats.Closed++
	t.revision++
	connection.Revision = t.revision
	return true
}

func (t *ConntrackTable) residentBytesLocked() int {
	total := int(unsafe.Sizeof(ConntrackTable{}))
	total += len(t.zones) * (int(unsafe.Sizeof(zoneState{})) + 96)
	total += len(t.conns) * (int(unsafe.Sizeof(connEntry{})) + int(unsafe.Sizeof(tupleKey{})) + 192)
	total += int(t.order.Len()) * int(unsafe.Sizeof(list.Element{}))
	total += len(t.expect) * (int(unsafe.Sizeof(Expectation{})) + int(unsafe.Sizeof(expectationKey{})) + 160)
	total += len(t.tickets) * (int(unsafe.Sizeof(OpenTicket{})) + 96)
	for _, entry := range t.conns {
		flow := entry.conn.Flow
		total += len(entry.conn.Zone) + len(flow.Src) + len(flow.Dst) + len(flow.Proto)
	}
	for _, expectation := range t.expect {
		total += len(expectation.Zone) + len(expectation.Flow.Src) + len(expectation.Flow.Dst) + len(expectation.Flow.Proto)
		total += len(expectation.Master.Src) + len(expectation.Master.Dst) + len(expectation.Master.Proto)
	}
	for ticketID, ticket := range t.tickets {
		total += len(ticketID) + len(ticket.Zone) + len(ticket.Flow.Src) + len(ticket.Flow.Dst) + len(ticket.Flow.Proto)
	}
	return total
}

func validZone(zone string) bool {
	return zone != ""
}

func validFlow(flow Flow) bool {
	return flow.Src != "" && flow.Dst != "" && flow.Proto != "" &&
		flow.SrcPort >= 1 && flow.SrcPort <= 65535 &&
		flow.DstPort >= 1 && flow.DstPort <= 65535
}

func validConfig(config Config) bool {
	return config.MaxEntries > 0 && config.MaxExpectations > 0 &&
		config.ZoneCap > 0 && config.CompactionBudget > 0
}

func endpointLess(left, right endpointKey) bool {
	if left.Host != right.Host {
		return left.Host < right.Host
	}
	return left.Port < right.Port
}

func tupleKeyFor(zone string, flow Flow) tupleKey {
	a := endpointKey{Host: flow.Src, Port: flow.SrcPort}
	b := endpointKey{Host: flow.Dst, Port: flow.DstPort}
	if endpointLess(b, a) {
		a, b = b, a
	}
	return tupleKey{Zone: zone, Proto: flow.Proto, A: a, B: b}
}

func compareStrings(left, right string) int {
	if left < right {
		return -1
	}
	if left > right {
		return 1
	}
	return 0
}

func compareInts(left, right int) int {
	if left < right {
		return -1
	}
	if left > right {
		return 1
	}
	return 0
}

func compareFlow(left, right Flow) int {
	if comparison := compareStrings(left.Src, right.Src); comparison != 0 {
		return comparison
	}
	if comparison := compareStrings(left.Dst, right.Dst); comparison != 0 {
		return comparison
	}
	if comparison := compareInts(left.SrcPort, right.SrcPort); comparison != 0 {
		return comparison
	}
	if comparison := compareInts(left.DstPort, right.DstPort); comparison != 0 {
		return comparison
	}
	return compareStrings(left.Proto, right.Proto)
}

func compareConn(left, right Conn) int {
	if comparison := compareStrings(left.Zone, right.Zone); comparison != 0 {
		return comparison
	}
	return compareFlow(left.Flow, right.Flow)
}

func badSnapshot(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadSnapshot, fmt.Sprintf(format, args...))
}

func validateSnapshot(snapshot *snapshotFile) error {
	if snapshot.Format != snapshotFormat {
		return badSnapshot("unsupported snapshot format")
	}
	if !validConfig(snapshot.Config) {
		return badSnapshot("invalid snapshot config")
	}
	if snapshot.Generation == 0 || snapshot.Stats.Generation != snapshot.Generation {
		return badSnapshot("inconsistent snapshot generation")
	}
	if len(snapshot.Connections) > snapshot.Config.MaxEntries {
		return badSnapshot("connection count exceeds config")
	}
	if len(snapshot.Expectations) > snapshot.Config.MaxExpectations {
		return badSnapshot("expectation count exceeds config")
	}

	connectionKeys := make(map[tupleKey]struct{}, len(snapshot.Connections))
	sequences := make(map[uint64]struct{}, len(snapshot.Connections))
	established := 0
	closed := 0
	for index := range snapshot.Connections {
		item := &snapshot.Connections[index]
		connection := item.Connection
		if item.Sequence == 0 || connection.Revision == 0 || connection.Generation == 0 {
			return badSnapshot("connection identity is incomplete")
		}
		if _, exists := sequences[item.Sequence]; exists {
			return badSnapshot("duplicate connection sequence")
		}
		sequences[item.Sequence] = struct{}{}
		if !validZone(connection.Zone) || !validFlow(connection.Flow) {
			return badSnapshot("invalid connection tuple")
		}
		switch connection.State {
		case ConnNew:
		case ConnEstablished:
			established++
		case ConnClosed:
			closed++
		default:
			return badSnapshot("unknown connection state")
		}
		key := tupleKeyFor(connection.Zone, connection.Flow)
		if _, exists := connectionKeys[key]; exists {
			return badSnapshot("duplicate connection tuple")
		}
		connectionKeys[key] = struct{}{}
	}
	if snapshot.Stats.Conns != len(snapshot.Connections) ||
		snapshot.Stats.Established != established ||
		snapshot.Stats.Closed != closed ||
		snapshot.Stats.Expectations != len(snapshot.Expectations) {
		return badSnapshot("snapshot counters disagree with connections")
	}

	expectationKeys := make(map[expectationKey]struct{}, len(snapshot.Expectations))
	for _, expectation := range snapshot.Expectations {
		if !validZone(expectation.Zone) || !validFlow(expectation.Flow) || !validFlow(expectation.Master) {
			return badSnapshot("invalid expectation tuple")
		}
		key := expectationKey{Zone: expectation.Zone, Flow: expectation.Flow}
		if _, exists := expectationKeys[key]; exists {
			return badSnapshot("duplicate expectation")
		}
		expectationKeys[key] = struct{}{}
		masterKey := tupleKeyFor(expectation.Zone, expectation.Master)
		if _, exists := connectionKeys[masterKey]; !exists {
			return badSnapshot("expectation master is missing")
		}
	}

	ticketIDs := make(map[string]struct{}, len(snapshot.Tickets))
	for _, ticket := range snapshot.Tickets {
		if ticket.TicketID == "" || ticket.Epoch == 0 || !validZone(ticket.Zone) || !validFlow(ticket.Flow) {
			return badSnapshot("invalid open ticket")
		}
		if _, exists := ticketIDs[ticket.TicketID]; exists {
			return badSnapshot("duplicate open ticket")
		}
		ticketIDs[ticket.TicketID] = struct{}{}
	}
	return nil
}
