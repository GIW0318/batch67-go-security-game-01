package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the mantrap.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrDoorUnknown      = errors.New("door is not registered")
	ErrDoorExists       = errors.New("door is already registered")
	ErrDoorLimit        = errors.New("door capacity reached")
	ErrDoorState        = errors.New("door is not in a usable state")
	ErrBadgeUnknown     = errors.New("badge is not registered")
	ErrBadgeExists      = errors.New("badge is already registered")
	ErrBadgeLimit       = errors.New("badge capacity reached")
	ErrBadgeState       = errors.New("badge is not in a usable state")
	ErrBadgeRevoked     = errors.New("badge authorization is not active")
	ErrBadgeHolder      = errors.New("badge belongs to another holder")
	ErrOccupantUnknown  = errors.New("person is not inside the mantrap")
	ErrOccupantExists   = errors.New("person is already inside the mantrap")
	ErrOccupantLimit    = errors.New("occupancy capacity reached")
	ErrOccupancyExpired = errors.New("occupancy state has expired")
	ErrTicketMissing    = errors.New("door request is not known")
	ErrTicketExpired    = errors.New("door request has expired")
	ErrInterlock        = errors.New("another door is open")
	ErrStaleGeneration  = errors.New("door request generation is stale")
	ErrSealStale        = errors.New("snapshot predates a sealed event segment")
	ErrRoundOrder       = errors.New("round must move forward")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Door states kept by the mantrap.
const (
	DoorClosed  = "closed"
	DoorPending = "pending"
	DoorOpen    = "open"
)

// Ticket states kept by the mantrap.
const (
	TicketPending = "pending"
	TicketUsed    = "used"
)

// MantrapConfig bounds one mantrap. MaxOccupants is how many people may be
// inside at once, OpenRounds how many rounds an occupancy, a door request or
// an open door stays valid, EventCap how many events one seal pass may seal
// and BadgeCap how many badges the mantrap may hold.
type MantrapConfig struct {
	MaxOccupants int
	OpenRounds   uint64
	EventCap     int
	BadgeCap     int
}

// Door is the visible state of one interlocked door. Revision is the ledger
// revision after the last accepted change to the door.
type Door struct {
	DoorID   string
	State    string
	Holder   string // person the current request or opening belongs to
	Epoch    uint64 // request generation of the current or last request
	Revision uint64
}

// Badge is the visible state of one badge.
type Badge struct {
	BadgeID    string
	HolderID   string
	Authorized bool
	Epoch      uint64
	Revision   uint64
}

// Occupant is the visible state of one person inside the mantrap. Revision is
// the ledger revision after the last accepted change to the occupancy.
type Occupant struct {
	PersonID  string
	BadgeID   string
	Round     uint64
	ExpiresAt uint64
	Revision  uint64
}

// Ticket is one two-phase door request.
type Ticket struct {
	DoorID     string
	BadgeID    string
	PersonID   string
	State      string
	Round      uint64
	ExpiresAt  uint64
	Generation uint64
	Revision   uint64
}

// Event is one sealed or unsealed door or occupancy event.
type Event struct {
	Seq      uint64
	Kind     string
	DoorID   string
	BadgeID  string
	PersonID string
	Round    uint64
	Sealed   bool
}

// SealReport is the outcome of one bounded seal pass.
type SealReport struct {
	Events     int
	Segment    uint64 // current event segment after the pass
	Occupants  int
	OpenDoors  int
	Dropped    int // expired occupancies removed by the pass
	BudgetLeft int
	Round      uint64
	Generation uint64
	Revision   uint64
}

// MantrapStats counts the activity of one mantrap. Expired counts occupancy
// expiry rejections and occupancies dropped by a seal pass.
type MantrapStats struct {
	Doors          int
	OpenDoors      int
	Badges         int
	Authorized     int
	Occupants      int
	PendingTickets int
	Events         int
	Sealed         int
	Segment        uint64
	Admits         int64
	Renews         int64
	Exits          int64
	Requests       int64
	Commits        int64
	Closes         int64
	Seals          int64
	Expired        int64
	Rejected       int64
	Round          uint64
	Generation     uint64
	Revision       uint64
}

// MantrapAudit reconciles the door table, the occupancy table, the ticket
// table and the event log.
type MantrapAudit struct {
	Doors          int
	OpenDoors      int
	Occupants      int
	PendingTickets int
	Events         int
	Segment        uint64
	Consistent     bool
	Round          uint64
	Generation     uint64
}

// mantrapDoor is one door record.
type mantrapDoor struct {
	door     Door
	revision uint64
}

// mantrapBadge is one badge record.
type mantrapBadge struct {
	badge    Badge
	revision uint64
}

// mantrapOccupant is one occupancy record.
type mantrapOccupant struct {
	occupant Occupant
	revision uint64
}

// mantrapTicket is one door request record.
type mantrapTicket struct {
	ticket   Ticket
	revision uint64
}

// Mantrap arbitrates the two interlocked doors, badge authorizations,
// occupancies, two-phase door requests and the event segments that the
// request, commit, close, seal and query paths share.
type Mantrap struct {
	cfg MantrapConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	round      uint64
	segment    uint64
	seq        uint64
	doors      map[string]*mantrapDoor
	badges     map[string]*mantrapBadge
	occupants  map[string]*mantrapOccupant
	tickets    map[string]*mantrapTicket
	events     []Event
	stats      MantrapStats
}

// NewMantrap builds an empty mantrap at round 0, segment 0, generation 1 and
// revision 0.
func NewMantrap(cfg MantrapConfig) *Mantrap {
	return &Mantrap{
		cfg:        cfg,
		generation: 1,
		doors:      make(map[string]*mantrapDoor),
		badges:     make(map[string]*mantrapBadge),
		occupants:  make(map[string]*mantrapOccupant),
		tickets:    make(map[string]*mantrapTicket),
		stats:      MantrapStats{Generation: 1},
	}
}

// Config returns the bounds the mantrap was built with.
func (m *Mantrap) Config() MantrapConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// Round reports the current logical round.
func (m *Mantrap) Round() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.round
}

// Generation reports the current index generation.
func (m *Mantrap) Generation() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.generation
}

// Revision reports the current mantrap revision.
func (m *Mantrap) Revision() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.revision
}

// Segment reports the number of the latest sealed event segment.
func (m *Mantrap) Segment() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.segment
}

// Stats returns the counters of the mantrap.
func (m *Mantrap) Stats() MantrapStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stats
}

// DoorCount reports how many doors are registered.
func (m *Mantrap) DoorCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return 0
}

// OpenDoorCount reports how many doors are open.
func (m *Mantrap) OpenDoorCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return 0
}

// BadgeCount reports how many badges are registered.
func (m *Mantrap) BadgeCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return 0
}

// OccupantCount reports how many people are inside the mantrap.
func (m *Mantrap) OccupantCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return 0
}

// EventCount reports how many events are recorded.
func (m *Mantrap) EventCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return 0
}

// Door reports one door.
func (m *Mantrap) Door(doorID string) (Door, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return Door{}, false
}

// Doors reports every door in ascending identifier order.
func (m *Mantrap) Doors() []Door {
	m.mu.Lock()
	defer m.mu.Unlock()
	return nil
}

// Badge reports one badge.
func (m *Mantrap) Badge(badgeID string) (Badge, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return Badge{}, false
}

// Badges reports every badge in ascending identifier order.
func (m *Mantrap) Badges() []Badge {
	m.mu.Lock()
	defer m.mu.Unlock()
	return nil
}

// Occupant reports one occupancy.
func (m *Mantrap) Occupant(personID string) (Occupant, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return Occupant{}, false
}

// Occupants reports every occupancy in ascending person identifier order.
func (m *Mantrap) Occupants() []Occupant {
	m.mu.Lock()
	defer m.mu.Unlock()
	return nil
}

// Ticket reports the door request of one door.
func (m *Mantrap) Ticket(doorID string) (Ticket, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return Ticket{}, false
}

// Events reports every event in ascending sequence order, sealed or not.
func (m *Mantrap) Events() []Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	return nil
}

// ResidentBytes reports the resident size of the door, badge, occupancy,
// ticket and event tables.
func (m *Mantrap) ResidentBytes() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return 0
}

// Audit reports whether the door table, the occupancy table, the ticket table,
// the event log and the counters agree.
func (m *Mantrap) Audit() (MantrapAudit, error) {
	return MantrapAudit{}, errNotImplemented
}

// RegisterDoor registers one closed door. The identifier must not be empty,
// must not already be registered and the mantrap may hold at most two doors.
// An accepted registration advances the revision and the generation.
func (m *Mantrap) RegisterDoor(doorID string) (Door, error) {
	return Door{}, errNotImplemented
}

// RegisterBadge registers one active badge for one holder. Both identifiers
// must not be empty, the badge must not already be registered and the badge
// capacity must not be exceeded. An accepted registration advances the
// revision and the generation.
func (m *Mantrap) RegisterBadge(badgeID, holderID string) (Badge, error) {
	return Badge{}, errNotImplemented
}

// GrantBadge reauthorizes one registered badge and advances its epoch. A badge
// that is already active is rejected. An accepted grant advances the revision
// and the generation.
func (m *Mantrap) GrantBadge(badgeID string) (Badge, error) {
	return Badge{}, errNotImplemented
}

// RevokeBadge deauthorizes one active badge and advances its epoch. A badge
// that is not active is rejected. An accepted revocation advances the revision
// and the generation.
func (m *Mantrap) RevokeBadge(badgeID string) (Badge, error) {
	return Badge{}, errNotImplemented
}

// Admit places one badge holder inside the mantrap for OpenRounds rounds. The
// badge must exist, be active and belong to that person; the person must not
// already be inside and the occupancy capacity must not be exceeded. An
// accepted admit advances the revision and the generation and records an
// admit event.
func (m *Mantrap) Admit(personID, badgeID string) (Occupant, error) {
	return Occupant{}, errNotImplemented
}

// RenewOccupancy extends one occupancy by OpenRounds rounds from the current
// round. The person must be inside and the occupancy must not have expired. An
// accepted renewal advances the revision and the generation.
func (m *Mantrap) RenewOccupancy(personID string) (Occupant, error) {
	return Occupant{}, errNotImplemented
}

// Exit removes one occupancy and records an exit event. The person must be
// inside; an expired occupancy may still leave. An accepted exit advances the
// revision and the generation.
func (m *Mantrap) Exit(personID string) error {
	return errNotImplemented
}

// RequestDoor records one pending door request for one active badge. The door
// must be registered and closed; a pending request whose expiry has been
// reached may be replaced by a new request. The badge must exist, be active
// and belong to a person currently inside the mantrap with an unexpired
// occupancy. A request advances the door request epoch and returns a ticket
// carrying that epoch. An accepted request advances the revision and the
// generation and records a request event.
func (m *Mantrap) RequestDoor(doorID, badgeID string) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

// CommitDoor opens one door. The door must be pending and the presented
// generation must still be the door request epoch, the request must not have
// expired, the badge must still be active and the person must still be inside
// with an unexpired occupancy. At commit time the other door must be closed;
// that interlock check belongs to the same critical section as the opening, so
// two requests can never turn into two open doors. An accepted commit
// advances the revision and the generation and records an open event.
func (m *Mantrap) CommitDoor(doorID string, generation uint64) (Ticket, error) {
	return Ticket{}, errNotImplemented
}

// CloseDoor closes one open door and records a close event. The door must be
// open. An accepted close advances the revision and the generation.
func (m *Mantrap) CloseDoor(doorID string) error {
	return errNotImplemented
}

// Seal seals at most EventCap unsealed events, oldest first, into the next
// event segment, and drops every occupancy whose expiry has been reached. A
// pass that seals or drops anything advances the revision and the generation
// once and starts a new segment when it sealed events; an empty pass changes
// nothing. The report carries the current segment number after the pass.
func (m *Mantrap) Seal() (SealReport, error) {
	return SealReport{}, errNotImplemented
}

// AdvanceRound moves the mantrap to a later logical round. The new round must
// be strictly greater than the current round. It does not expire any occupancy
// or request by itself. An accepted advance advances the revision.
func (m *Mantrap) AdvanceRound(round uint64) error {
	return errNotImplemented
}

// Configure replaces the bounds. Every bound must be positive. A shrink below
// the current door, badge or occupancy count must be accepted; the new bounds
// gate later registrations and admits only, and a snapshot taken after a
// shrink must still be accepted by the restore path. A successful
// configuration advances the generation and leaves the revision unchanged.
func (m *Mantrap) Configure(cfg MantrapConfig) error {
	return errNotImplemented
}

// Snapshot exports the mantrap as opaque bytes, including the latest sealed
// event segment.
func (m *Mantrap) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole mantrap state with one snapshot atomically. A
// snapshot whose sealed event segment is older than the segment already sealed
// by this mantrap is stale and must be rejected, because the event log cannot
// roll back across a seal. A malformed payload is rejected as well. Both
// rejections leave the current state untouched.
func (m *Mantrap) Restore(data []byte) error {
	return errNotImplemented
}
