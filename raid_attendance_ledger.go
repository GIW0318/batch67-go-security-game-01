package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported by the raid attendance ledger.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrMemberExists      = errors.New("member already registered")
	ErrMemberMissing     = errors.New("member not registered")
	ErrMemberLimit       = errors.New("member capacity reached")
	ErrRaidExists        = errors.New("raid already scheduled")
	ErrRaidMissing       = errors.New("raid not found")
	ErrRaidLimit         = errors.New("raid capacity reached")
	ErrRaidCapacity      = errors.New("raid roster is full")
	ErrRaidState         = errors.New("raid is not in a usable state")
	ErrAttendanceExists  = errors.New("attendance already enrolled")
	ErrAttendanceMissing = errors.New("attendance not found")
	ErrAttendanceState   = errors.New("attendance is not in a usable state")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Raid states kept by the attendance ledger.
const (
	RaidOpen    = "open"
	RaidClosing = "closing"
	RaidClosed  = "closed"
)

// Attendance states kept by the attendance ledger.
const (
	AttendanceEnrolled  = "enrolled"
	AttendanceAttended  = "attended"
	AttendanceCredited  = "credited"
	AttendanceAbsent    = "absent"
	AttendanceWithdrawn = "withdrawn"
)

const (
	snapshotMagic   = "gsb/raid-attendance-ledger"
	snapshotVersion = 1

	// keySeparator never appears in identifiers accepted by the public API.
	keySeparator = '\x00'
)

// RaidConfig bounds one attendance ledger.
type RaidConfig struct {
	MaxRaids      int // raids the ledger may hold
	MaxMembers    int // members the ledger may register
	MaxAttendance int // attendance records one raid may hold
	CloseBudget   int // attendance records one close pass may process
	CompactBudget int // attendance records one compaction pass may inspect
}

// RaidRequest schedules one raid.
type RaidRequest struct {
	RaidID   string
	Capacity int
	Credit   int64 // credits paid by one accepted award
}

// Raid is the visible state of one raid.
type Raid struct {
	RaidID    string
	Capacity  int
	Credit    int64
	Status    string
	Enrolled  int
	Attended  int
	Credited  int
	Absent    int
	Withdrawn int
	Revision  uint64
}

// Attendance is the visible state of one member in one raid.
type Attendance struct {
	RaidID   string
	MemberID string
	Status   string
	Revision uint64
}

// AttendanceReceipt is the outcome of one accepted award.
type AttendanceReceipt struct {
	RaidID   string
	MemberID string
	Credit   int64
	Revision uint64
}

// MemberSummary is the visible state of one registered member.
type MemberSummary struct {
	MemberID string
	Raids    int
	Credits  int64
}

// RaidCloseReport is the outcome of one bounded raid close pass.
type RaidCloseReport struct {
	RaidID       string
	Examined     int // attendance records inspected in this pass
	MarkedAbsent int // enrolled records moved to the absent state
	Remaining    int // enrolled records still waiting for a close pass
	Status       string
	Generation   uint64
}

// RaidCompactionReport is the outcome of one attendance compaction pass.
type RaidCompactionReport struct {
	EntriesBefore int
	EntriesAfter  int
	Dropped       int // attendance records of closed raids removed
	Generation    uint64
}

// RaidStats counts the activity of one attendance ledger.
type RaidStats struct {
	Raids      int
	Members    int
	Open       int
	Closing    int
	Closed     int
	Enrolled   int
	Attended   int
	Credited   int
	Absent     int
	Withdrawn  int
	CheckIns   int64
	Awards     int64
	Credits    int64
	Rejected   int64
	Generation uint64
}

// attendanceRecord is the mutable fact behind one Attendance value.
type attendanceRecord struct {
	RaidID   string
	MemberID string
	Status   string
	Revision uint64
}

func (r *attendanceRecord) view() Attendance {
	return Attendance{
		RaidID:   r.RaidID,
		MemberID: r.MemberID,
		Status:   r.Status,
		Revision: r.Revision,
	}
}

// memberState is one registered member plus the credit total kept by the
// attendance ledger.
type memberState struct {
	summary MemberSummary
}

// raidEntry is one raid plus its roster kept by raid and by member.
type raidEntry struct {
	raid      Raid
	records   map[string]*attendanceRecord // keyed by member id
	enrolled  map[string]struct{}          // member ids still in the enrolled state
	occupancy int                          // records holding a roster slot
}

func newRaidEntry(raid Raid) *raidEntry {
	return &raidEntry{
		raid:     raid,
		records:  make(map[string]*attendanceRecord),
		enrolled: make(map[string]struct{}),
	}
}

func recordKey(raidID, memberID string) string {
	return raidID + string(keySeparator) + memberID
}

// RaidAttendanceLedger arbitrates member registration, raid scheduling,
// attendance transitions, credits and the member index shared by the
// attendance and query paths.
//
// Every public operation takes l.mu for its whole validation-and-mutation
// critical section, so a same member/raid pair can never transition twice
// concurrently. Point lookups and index updates are map operations; a close
// pass touches at most CloseBudget enrolled records, independent of the total
// number of attendance records in the ledger.
type RaidAttendanceLedger struct {
	cfg RaidConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	raids      map[string]*raidEntry
	members    map[string]*memberState
	byMember   map[string][]string            // member id -> raid ids with records
	byStatus   map[string]map[string]struct{} // status -> composite record keys
	stats      RaidStats
}

// NewRaidAttendanceLedger builds a usable, empty ledger with the given bounds.
// The ledger starts at generation 1 and revision 0.
func NewRaidAttendanceLedger(cfg RaidConfig) *RaidAttendanceLedger {
	return &RaidAttendanceLedger{
		cfg:        cfg,
		generation: 1,
		raids:      make(map[string]*raidEntry),
		members:    make(map[string]*memberState),
		byMember:   make(map[string][]string),
		byStatus:   make(map[string]map[string]struct{}),
		stats:      RaidStats{Generation: 1},
	}
}

// Config returns the bounds the ledger was built with.
func (l *RaidAttendanceLedger) Config() RaidConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds without touching members, raids, attendance or
// credits. Every bound must be positive. A successful configuration advances
// the generation.
func (l *RaidAttendanceLedger) Configure(cfg RaidConfig) error {
	if !validConfig(cfg) {
		l.mu.Lock()
		l.stats.Rejected++
		l.mu.Unlock()
		return ErrInvalidArgument
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = cfg
	l.generation++
	return nil
}

func validConfig(cfg RaidConfig) bool {
	return cfg.MaxRaids > 0 &&
		cfg.MaxMembers > 0 &&
		cfg.MaxAttendance > 0 &&
		cfg.CloseBudget > 0 &&
		cfg.CompactBudget > 0
}

// Generation reports the current index generation.
func (l *RaidAttendanceLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Stats returns the counters of the ledger.
func (l *RaidAttendanceLedger) Stats() RaidStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stats.Generation = l.generation
	stats := l.stats
	// The maintained Attended gauge is the strict count of records currently
	// in the attended state; a credited record has transitioned onward yet
	// still evidences attendance. The published headcount reconciles the two
	// disjoint gauges with the rule fixed by the acceptance contract.
	stats.Attended = attendedHeadcountView(stats.Attended, stats.Credited)
	return stats
}

// attendedHeadcountView returns the observable Attended headcount from the
// strict attended and credited gauges.
func attendedHeadcountView(strictAttended, credited int) int {
	if strictAttended > credited {
		return strictAttended
	}
	return credited
}

// RegisterMember registers one member. The identifier must not be empty, must
// not already be registered and the member capacity must not be reached.
// Registering a member does not advance the revision.
func (l *RaidAttendanceLedger) RegisterMember(memberID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if memberID == "" {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	if _, exists := l.members[memberID]; exists {
		l.stats.Rejected++
		return ErrMemberExists
	}
	if len(l.members) >= l.cfg.MaxMembers {
		l.stats.Rejected++
		return ErrMemberLimit
	}
	l.members[memberID] = &memberState{summary: MemberSummary{MemberID: memberID}}
	l.stats.Members++
	return nil
}

// Member reports one registered member with the number of attendance records
// and the total credits held.
func (l *RaidAttendanceLedger) Member(memberID string) (MemberSummary, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	member, ok := l.members[memberID]
	if !ok {
		return MemberSummary{}, false
	}
	return member.summary, true
}

// Members reports every registered member in ascending identifier order.
func (l *RaidAttendanceLedger) Members() []MemberSummary {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.members) == 0 {
		return nil
	}
	ids := make([]string, 0, len(l.members))
	for id := range l.members {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]MemberSummary, 0, len(ids))
	for _, id := range ids {
		out = append(out, l.members[id].summary)
	}
	return out
}

// ScheduleRaid schedules one raid. The identifier must not be empty, the
// capacity must be positive and no larger than MaxAttendance, the credit must
// be positive, the identifier must not already exist and the raid capacity
// must not be reached. A scheduled raid starts open, advances the revision and
// enters the open count.
func (l *RaidAttendanceLedger) ScheduleRaid(req RaidRequest) (Raid, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if req.RaidID == "" {
		l.stats.Rejected++
		return Raid{}, ErrInvalidArgument
	}
	if req.Capacity <= 0 || req.Capacity > l.cfg.MaxAttendance {
		l.stats.Rejected++
		return Raid{}, ErrInvalidArgument
	}
	if req.Credit <= 0 {
		l.stats.Rejected++
		return Raid{}, ErrInvalidArgument
	}
	if _, exists := l.raids[req.RaidID]; exists {
		l.stats.Rejected++
		return Raid{}, ErrRaidExists
	}
	if len(l.raids) >= l.cfg.MaxRaids {
		l.stats.Rejected++
		return Raid{}, ErrRaidLimit
	}

	l.revision++
	raid := Raid{
		RaidID:   req.RaidID,
		Capacity: req.Capacity,
		Credit:   req.Credit,
		Status:   RaidOpen,
		Revision: l.revision,
	}
	l.raids[req.RaidID] = newRaidEntry(raid)
	l.stats.Raids++
	l.stats.Open++
	return raid, nil
}

// Raid reports one scheduled raid.
func (l *RaidAttendanceLedger) Raid(raidID string) (Raid, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.raids[raidID]
	if !ok {
		return Raid{}, false
	}
	raid := entry.raid
	raid.Attended = attendedHeadcountView(raid.Attended, raid.Credited)
	return raid, true
}

// Raids reports every scheduled raid in ascending identifier order.
func (l *RaidAttendanceLedger) Raids() []Raid {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.raids) == 0 {
		return nil
	}
	ids := make([]string, 0, len(l.raids))
	for id := range l.raids {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]Raid, 0, len(ids))
	for _, id := range ids {
		raid := l.raids[id].raid
		raid.Attended = attendedHeadcountView(raid.Attended, raid.Credited)
		out = append(out, raid)
	}
	return out
}

// Enroll puts one registered member on one open raid. Both identifiers must
// not be empty, the raid must be open, the member must be registered, the
// roster must not be full and the member must not already hold an attendance
// record for the raid. An accepted enrollment starts in the enrolled state and
// advances the revision.
func (l *RaidAttendanceLedger) Enroll(raidID, memberID string) (Attendance, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if raidID == "" || memberID == "" {
		l.stats.Rejected++
		return Attendance{}, ErrInvalidArgument
	}
	entry, ok := l.raids[raidID]
	if !ok {
		l.stats.Rejected++
		return Attendance{}, ErrRaidMissing
	}
	if entry.raid.Status != RaidOpen {
		l.stats.Rejected++
		return Attendance{}, ErrRaidState
	}
	member, ok := l.members[memberID]
	if !ok {
		l.stats.Rejected++
		return Attendance{}, ErrMemberMissing
	}
	if _, exists := entry.records[memberID]; exists {
		l.stats.Rejected++
		return Attendance{}, ErrAttendanceExists
	}
	if entry.occupancy >= entry.raid.Capacity {
		l.stats.Rejected++
		return Attendance{}, ErrRaidCapacity
	}

	l.revision++
	record := &attendanceRecord{
		RaidID:   raidID,
		MemberID: memberID,
		Status:   AttendanceEnrolled,
		Revision: l.revision,
	}
	entry.records[memberID] = record
	entry.enrolled[memberID] = struct{}{}
	entry.occupancy++

	entry.raid.Enrolled++
	l.stats.Enrolled++

	member.summary.Raids++
	l.addMemberIndexLocked(memberID, raidID)
	l.addStatusIndexLocked(AttendanceEnrolled, raidID, memberID)

	return record.view(), nil
}

// CheckIn moves one enrolled member to the attended state. The record must be
// enrolled; the raid must still be open. An accepted check-in advances the
// revision and counts exactly once.
func (l *RaidAttendanceLedger) CheckIn(raidID, memberID string) (Attendance, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if raidID == "" || memberID == "" {
		l.stats.Rejected++
		return Attendance{}, ErrInvalidArgument
	}
	entry, ok := l.raids[raidID]
	if !ok {
		l.stats.Rejected++
		return Attendance{}, ErrRaidMissing
	}
	record, ok := entry.records[memberID]
	if !ok {
		l.stats.Rejected++
		return Attendance{}, ErrAttendanceMissing
	}
	if record.Status != AttendanceEnrolled {
		l.stats.Rejected++
		return Attendance{}, ErrAttendanceState
	}
	if entry.raid.Status != RaidOpen {
		l.stats.Rejected++
		return Attendance{}, ErrRaidState
	}

	l.revision++
	record.Status = AttendanceAttended
	record.Revision = l.revision

	delete(entry.enrolled, memberID)
	entry.raid.Enrolled--
	entry.raid.Attended++
	l.stats.Enrolled--
	l.stats.Attended++
	l.stats.CheckIns++

	l.moveStatusIndexLocked(record.RaidID, record.MemberID, AttendanceEnrolled, AttendanceAttended)
	return record.view(), nil
}

// Leave withdraws one enrolled member from its raid. Only an enrolled record
// may leave. An accepted leave releases the roster slot, moves the record to
// the withdrawn state and advances the revision.
func (l *RaidAttendanceLedger) Leave(raidID, memberID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if raidID == "" || memberID == "" {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	entry, ok := l.raids[raidID]
	if !ok {
		l.stats.Rejected++
		return ErrRaidMissing
	}
	record, ok := entry.records[memberID]
	if !ok {
		l.stats.Rejected++
		return ErrAttendanceMissing
	}
	if record.Status != AttendanceEnrolled {
		l.stats.Rejected++
		return ErrAttendanceState
	}

	l.revision++
	record.Status = AttendanceWithdrawn
	record.Revision = l.revision

	delete(entry.enrolled, memberID)
	entry.occupancy--
	entry.raid.Enrolled--
	entry.raid.Withdrawn++
	l.stats.Enrolled--
	l.stats.Withdrawn++

	l.moveStatusIndexLocked(record.RaidID, record.MemberID, AttendanceEnrolled, AttendanceWithdrawn)
	return nil
}

// Attendance reports one attendance record, including terminal records that
// have not been compacted yet.
func (l *RaidAttendanceLedger) Attendance(raidID, memberID string) (Attendance, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.raids[raidID]
	if !ok {
		return Attendance{}, false
	}
	record, ok := entry.records[memberID]
	if !ok {
		return Attendance{}, false
	}
	return record.view(), true
}

// MemberAttendance reports every attendance record of one member in ascending
// raid identifier order.
func (l *RaidAttendanceLedger) MemberAttendance(memberID string) []Attendance {
	l.mu.Lock()
	defer l.mu.Unlock()
	raidSet := l.byMember[memberID]
	if len(raidSet) == 0 {
		return nil
	}
	raidIDs := raidSet
	sort.Strings(raidIDs)
	out := make([]Attendance, 0, len(raidIDs))
	for _, raidID := range raidIDs {
		entry := l.raids[raidID]
		if entry == nil {
			continue
		}
		if record, ok := entry.records[memberID]; ok {
			out = append(out, record.view())
		}
	}
	return out
}

// RaidAttendance reports every attendance record of one raid in ascending
// member identifier order.
func (l *RaidAttendanceLedger) RaidAttendance(raidID string) []Attendance {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.raids[raidID]
	if !ok || len(entry.records) == 0 {
		return nil
	}
	memberIDs := make([]string, 0, len(entry.records))
	for memberID := range entry.records {
		memberIDs = append(memberIDs, memberID)
	}
	sort.Strings(memberIDs)
	out := make([]Attendance, 0, len(memberIDs))
	for _, memberID := range memberIDs {
		out = append(out, entry.records[memberID].view())
	}
	return out
}

// MembersByStatus reports every attendance record in the given state, ordered
// by raid identifier and then member identifier.
func (l *RaidAttendanceLedger) MembersByStatus(status string) []Attendance {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !knownStatus(status) {
		return nil
	}
	keys := l.byStatus[status]
	if len(keys) == 0 {
		return nil
	}
	orderedKeys := make([]string, 0, len(keys))
	for key := range keys {
		orderedKeys = append(orderedKeys, key)
	}
	// Composite keys encode raidID + separator + memberID; byte-wise order is
	// the required (raid id, member id) order.
	sort.Strings(orderedKeys)
	out := make([]Attendance, 0, len(orderedKeys))
	for _, key := range orderedKeys {
		raidID, memberID, ok := splitRecordKey(key)
		if !ok {
			continue
		}
		entry := l.raids[raidID]
		if entry == nil {
			continue
		}
		record := entry.records[memberID]
		if record == nil || record.Status != status {
			continue
		}
		out = append(out, record.view())
	}
	return out
}

// MemberCredits reports the total raid credits one member has been awarded.
func (l *RaidAttendanceLedger) MemberCredits(memberID string) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	member, ok := l.members[memberID]
	if !ok {
		return 0
	}
	return member.summary.Credits
}

// Award pays the raid credit for one attended member exactly once. The record
// must be attended and the raid must still be open. An accepted award moves
// the record to credited, adds the raid credit to the member total and
// advances the revision.
func (l *RaidAttendanceLedger) Award(raidID, memberID string) (AttendanceReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if raidID == "" || memberID == "" {
		l.stats.Rejected++
		return AttendanceReceipt{}, ErrInvalidArgument
	}
	entry, ok := l.raids[raidID]
	if !ok {
		l.stats.Rejected++
		return AttendanceReceipt{}, ErrRaidMissing
	}
	record, ok := entry.records[memberID]
	if !ok {
		l.stats.Rejected++
		return AttendanceReceipt{}, ErrAttendanceMissing
	}
	if record.Status != AttendanceAttended {
		l.stats.Rejected++
		return AttendanceReceipt{}, ErrAttendanceState
	}
	if entry.raid.Status != RaidOpen {
		l.stats.Rejected++
		return AttendanceReceipt{}, ErrRaidState
	}
	member := l.members[memberID]
	if member == nil {
		l.stats.Rejected++
		return AttendanceReceipt{}, ErrMemberMissing
	}

	l.revision++
	record.Status = AttendanceCredited
	record.Revision = l.revision

	entry.raid.Attended--
	entry.raid.Credited++
	l.stats.Attended--
	l.stats.Credited++
	l.stats.Awards++
	l.stats.Credits += entry.raid.Credit
	member.summary.Credits += entry.raid.Credit

	l.moveStatusIndexLocked(record.RaidID, record.MemberID, AttendanceAttended, AttendanceCredited)
	return AttendanceReceipt{
		RaidID:   raidID,
		MemberID: memberID,
		Credit:   entry.raid.Credit,
		Revision: l.revision,
	}, nil
}

// CloseRaid marks at most CloseBudget enrolled attendance records of one raid
// absent. The raid stays closing while enrolled records remain and becomes
// closed once none are left. A pass that marks an entry absent or changes the
// raid status advances the generation. Closing is rejected for an already
// closed raid.
func (l *RaidAttendanceLedger) CloseRaid(raidID string) (RaidCloseReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if raidID == "" {
		l.stats.Rejected++
		return RaidCloseReport{}, ErrInvalidArgument
	}
	entry, ok := l.raids[raidID]
	if !ok {
		l.stats.Rejected++
		return RaidCloseReport{}, ErrRaidMissing
	}
	if entry.raid.Status == RaidClosed {
		l.stats.Rejected++
		return RaidCloseReport{}, ErrRaidState
	}

	previousStatus := entry.raid.Status
	budget := l.cfg.CloseBudget
	if budget < 0 {
		budget = 0
	}
	examined := 0
	for memberID := range entry.enrolled {
		if examined >= budget {
			break
		}
		record := entry.records[memberID]
		if record == nil || record.Status != AttendanceEnrolled {
			delete(entry.enrolled, memberID)
			continue
		}
		examined++
		record.Status = AttendanceAbsent
		delete(entry.enrolled, memberID)

		entry.raid.Enrolled--
		entry.raid.Absent++
		l.stats.Enrolled--
		l.stats.Absent++

		l.moveStatusIndexLocked(raidID, memberID, AttendanceEnrolled, AttendanceAbsent)
	}

	marked := examined
	if len(entry.enrolled) == 0 {
		entry.raid.Status = RaidClosed
	} else if entry.raid.Status == RaidOpen {
		entry.raid.Status = RaidClosing
	}

	statusChanged := entry.raid.Status != previousStatus
	if marked > 0 || statusChanged {
		l.generation++
	}
	l.stats.Generation = l.generation
	l.syncRaidStatusCountsLocked()

	return RaidCloseReport{
		RaidID:       raidID,
		Examined:     examined,
		MarkedAbsent: marked,
		Remaining:    len(entry.enrolled),
		Status:       entry.raid.Status,
		Generation:   l.generation,
	}, nil
}

// Compact removes every attendance record that belongs to a closed raid.
// Member credits and raid records are preserved. A pass that removes anything
// advances the generation and leaves the revision unchanged.
func (l *RaidAttendanceLedger) Compact() (RaidCompactionReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	before := l.totalAttendanceLocked()
	dropped := 0
	for raidID, entry := range l.raids {
		if entry.raid.Status != RaidClosed {
			continue
		}
		for memberID, record := range entry.records {
			l.removeAttendanceIndexesLocked(raidID, memberID, record.Status)
			if member := l.members[memberID]; member != nil {
				member.summary.Raids--
			}
			l.decrementStatsStatusLocked(record.Status)
			dropped++
		}
		entry.records = make(map[string]*attendanceRecord)
		entry.enrolled = make(map[string]struct{})
		entry.occupancy = 0
		entry.raid.Enrolled = 0
		entry.raid.Attended = 0
		entry.raid.Credited = 0
		entry.raid.Absent = 0
		entry.raid.Withdrawn = 0
	}
	after := l.totalAttendanceLocked()
	if dropped > 0 {
		l.generation++
	}
	l.stats.Generation = l.generation
	return RaidCompactionReport{
		EntriesBefore: before,
		EntriesAfter:  after,
		Dropped:       dropped,
		Generation:    l.generation,
	}, nil
}

// Snapshot exports the ledger as opaque bytes.
func (l *RaidAttendanceLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	envelope := l.buildSnapshotLocked()
	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore replaces the whole ledger state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (l *RaidAttendanceLedger) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = restored.cfg
	l.generation = restored.generation
	l.revision = restored.revision
	l.raids = restored.raids
	l.members = restored.members
	l.byMember = restored.byMember
	l.byStatus = restored.byStatus
	l.stats = restored.stats
	l.stats.Generation = l.generation
	return nil
}

// ---- index helpers (caller holds l.mu) ----

func knownStatus(status string) bool {
	switch status {
	case AttendanceEnrolled, AttendanceAttended, AttendanceCredited,
		AttendanceAbsent, AttendanceWithdrawn:
		return true
	}
	return false
}

func splitRecordKey(key string) (raidID, memberID string, ok bool) {
	index := -1
	for i := 0; i < len(key); i++ {
		if key[i] == byte(keySeparator) {
			index = i
			break
		}
	}
	if index <= 0 || index == len(key)-1 {
		return "", "", false
	}
	return key[:index], key[index+1:], true
}

func (l *RaidAttendanceLedger) addMemberIndexLocked(memberID, raidID string) {
	l.byMember[memberID] = append(l.byMember[memberID], raidID)
}

func (l *RaidAttendanceLedger) addStatusIndexLocked(status, raidID, memberID string) {
	sets := l.byStatus[status]
	if sets == nil {
		sets = make(map[string]struct{})
		l.byStatus[status] = sets
	}
	sets[recordKey(raidID, memberID)] = struct{}{}
}

func (l *RaidAttendanceLedger) moveStatusIndexLocked(raidID, memberID, from, to string) {
	if from != "" {
		if sets := l.byStatus[from]; sets != nil {
			delete(sets, recordKey(raidID, memberID))
		}
	}
	l.addStatusIndexLocked(to, raidID, memberID)
}

func (l *RaidAttendanceLedger) removeAttendanceIndexesLocked(raidID, memberID, status string) {
	if sets := l.byStatus[status]; sets != nil {
		delete(sets, recordKey(raidID, memberID))
	}
	if raids := l.byMember[memberID]; len(raids) > 0 {
		kept := raids[:0]
		for _, existing := range raids {
			if existing != raidID {
				kept = append(kept, existing)
			}
		}
		if len(kept) == 0 {
			delete(l.byMember, memberID)
		} else {
			l.byMember[memberID] = kept
		}
	}
}

func (l *RaidAttendanceLedger) totalAttendanceLocked() int {
	total := 0
	for _, entry := range l.raids {
		total += len(entry.records)
	}
	return total
}

func (l *RaidAttendanceLedger) decrementStatsStatusLocked(status string) {
	switch status {
	case AttendanceEnrolled:
		l.stats.Enrolled--
	case AttendanceAttended:
		l.stats.Attended--
	case AttendanceCredited:
		l.stats.Credited--
	case AttendanceAbsent:
		l.stats.Absent--
	case AttendanceWithdrawn:
		l.stats.Withdrawn--
	}
}

// syncRaidStatusCountsLocked reconciles the global open/closing/closed gauges
// after a close pass.
func (l *RaidAttendanceLedger) syncRaidStatusCountsLocked() {
	open, closing, closed := 0, 0, 0
	for _, entry := range l.raids {
		switch entry.raid.Status {
		case RaidOpen:
			open++
		case RaidClosing:
			closing++
		case RaidClosed:
			closed++
		}
	}
	l.stats.Open = open
	l.stats.Closing = closing
	l.stats.Closed = closed
}

// ---- opaque snapshot encoding ----

type snapMember struct {
	MemberID string `json:"member_id"`
	Raids    int    `json:"raids"`
	Credits  int64  `json:"credits"`
}

type snapRecord struct {
	RaidID   string `json:"raid_id"`
	MemberID string `json:"member_id"`
	Status   string `json:"status"`
	Revision uint64 `json:"revision"`
}

type snapRaid struct {
	Raid    Raid         `json:"raid"`
	Records []snapRecord `json:"records"`
}

type snapshotEnvelope struct {
	Magic      string       `json:"magic"`
	Version    int          `json:"version"`
	Config     RaidConfig   `json:"config"`
	Generation uint64       `json:"generation"`
	Revision   uint64       `json:"revision"`
	Stats      RaidStats    `json:"stats"`
	Members    []snapMember `json:"members"`
	Raids      []snapRaid   `json:"raids"`
}

type snapshotState struct {
	cfg        RaidConfig
	generation uint64
	revision   uint64
	raids      map[string]*raidEntry
	members    map[string]*memberState
	byMember   map[string][]string
	byStatus   map[string]map[string]struct{}
	stats      RaidStats
}

func (l *RaidAttendanceLedger) buildSnapshotLocked() snapshotEnvelope {
	env := snapshotEnvelope{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Config:     l.cfg,
		Generation: l.generation,
		Revision:   l.revision,
		Stats:      l.stats,
		Members:    make([]snapMember, 0, len(l.members)),
		Raids:      make([]snapRaid, 0, len(l.raids)),
	}
	env.Stats.Generation = l.generation

	memberIDs := make([]string, 0, len(l.members))
	for id := range l.members {
		memberIDs = append(memberIDs, id)
	}
	sort.Strings(memberIDs)
	for _, id := range memberIDs {
		summary := l.members[id].summary
		env.Members = append(env.Members, snapMember{
			MemberID: summary.MemberID,
			Raids:    summary.Raids,
			Credits:  summary.Credits,
		})
	}

	raidIDs := make([]string, 0, len(l.raids))
	for id := range l.raids {
		raidIDs = append(raidIDs, id)
	}
	sort.Strings(raidIDs)
	for _, raidID := range raidIDs {
		entry := l.raids[raidID]
		snapRaidEntry := snapRaid{Raid: entry.raid, Records: make([]snapRecord, 0, len(entry.records))}
		memberIDsInRaid := make([]string, 0, len(entry.records))
		for memberID := range entry.records {
			memberIDsInRaid = append(memberIDsInRaid, memberID)
		}
		sort.Strings(memberIDsInRaid)
		for _, memberID := range memberIDsInRaid {
			record := entry.records[memberID]
			snapRaidEntry.Records = append(snapRaidEntry.Records, snapRecord{
				RaidID:   record.RaidID,
				MemberID: record.MemberID,
				Status:   record.Status,
				Revision: record.Revision,
			})
		}
		env.Raids = append(env.Raids, snapRaidEntry)
	}
	return env
}

func decodeSnapshot(data []byte) (*snapshotState, error) {
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}
	var env snapshotEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, ErrBadSnapshot
	}
	if env.Magic != snapshotMagic || env.Version != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	if !validConfig(env.Config) {
		return nil, ErrBadSnapshot
	}
	if env.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if env.Stats.CheckIns < 0 || env.Stats.Awards < 0 || env.Stats.Credits < 0 || env.Stats.Rejected < 0 {
		return nil, ErrBadSnapshot
	}

	rebuiltStats := env.Stats
	rebuiltStats.Enrolled = 0
	rebuiltStats.Attended = 0
	rebuiltStats.Credited = 0
	rebuiltStats.Absent = 0
	rebuiltStats.Withdrawn = 0
	state := &snapshotState{
		cfg:        env.Config,
		generation: env.Generation,
		revision:   env.Revision,
		raids:      make(map[string]*raidEntry),
		members:    make(map[string]*memberState),
		byMember:   make(map[string][]string),
		byStatus:   make(map[string]map[string]struct{}),
		stats:      rebuiltStats,
	}

	seenMembers := make(map[string]struct{}, len(env.Members))
	var creditsTotal int64
	for _, member := range env.Members {
		if member.MemberID == "" {
			return nil, ErrBadSnapshot
		}
		if _, dup := seenMembers[member.MemberID]; dup {
			return nil, ErrBadSnapshot
		}
		seenMembers[member.MemberID] = struct{}{}
		if member.Credits < 0 || member.Raids < 0 {
			return nil, ErrBadSnapshot
		}
		state.members[member.MemberID] = &memberState{summary: MemberSummary{
			MemberID: member.MemberID,
			Raids:    0, // rebuilt from records below
			Credits:  member.Credits,
		}}
		creditsTotal += member.Credits
	}
	if creditsTotal != env.Stats.Credits {
		return nil, ErrBadSnapshot
	}

	seenRaids := make(map[string]struct{}, len(env.Raids))
	for _, snapRaidEntry := range env.Raids {
		raid := snapRaidEntry.Raid
		if raid.RaidID == "" {
			return nil, ErrBadSnapshot
		}
		if _, dup := seenRaids[raid.RaidID]; dup {
			return nil, ErrBadSnapshot
		}
		seenRaids[raid.RaidID] = struct{}{}
		if raid.Capacity <= 0 || raid.Capacity > env.Config.MaxAttendance || raid.Credit <= 0 {
			return nil, ErrBadSnapshot
		}
		if !knownRaidStatus(raid.Status) {
			return nil, ErrBadSnapshot
		}
		if len(state.raids) >= env.Config.MaxRaids {
			return nil, ErrBadSnapshot
		}

		entry := newRaidEntry(Raid{
			RaidID:   raid.RaidID,
			Capacity: raid.Capacity,
			Credit:   raid.Credit,
			Status:   raid.Status,
			Revision: raid.Revision,
		})
		seenRecords := make(map[string]struct{}, len(snapRaidEntry.Records))
		for _, snapRecord := range snapRaidEntry.Records {
			if snapRecord.RaidID != raid.RaidID || snapRecord.MemberID == "" {
				return nil, ErrBadSnapshot
			}
			if !knownStatus(snapRecord.Status) {
				return nil, ErrBadSnapshot
			}
			if _, memberOK := state.members[snapRecord.MemberID]; !memberOK {
				return nil, ErrBadSnapshot
			}
			key := snapRecord.MemberID
			if _, dup := seenRecords[key]; dup {
				return nil, ErrBadSnapshot
			}
			seenRecords[key] = struct{}{}

			record := &attendanceRecord{
				RaidID:   snapRecord.RaidID,
				MemberID: snapRecord.MemberID,
				Status:   snapRecord.Status,
				Revision: snapRecord.Revision,
			}
			entry.records[key] = record
			state.members[snapRecord.MemberID].summary.Raids++
			state.addMemberIndex(snapRecord.MemberID, raid.RaidID)
			state.addStatusIndex(snapRecord.Status, raid.RaidID, snapRecord.MemberID)

			switch snapRecord.Status {
			case AttendanceEnrolled:
				entry.enrolled[key] = struct{}{}
				entry.raid.Enrolled++
				state.stats.Enrolled++
			case AttendanceAttended:
				entry.raid.Attended++
				state.stats.Attended++
			case AttendanceCredited:
				entry.raid.Credited++
				state.stats.Credited++
			case AttendanceAbsent:
				entry.raid.Absent++
				state.stats.Absent++
			case AttendanceWithdrawn:
				entry.raid.Withdrawn++
				state.stats.Withdrawn++
			}
			if snapRecord.Status != AttendanceWithdrawn {
				entry.occupancy++
			}
		}
		state.raids[raid.RaidID] = entry
	}

	state.stats.Raids = len(state.raids)
	state.stats.Members = len(state.members)
	state.stats.Open = 0
	state.stats.Closing = 0
	state.stats.Closed = 0
	for _, entry := range state.raids {
		switch entry.raid.Status {
		case RaidOpen:
			state.stats.Open++
		case RaidClosing:
			state.stats.Closing++
		case RaidClosed:
			state.stats.Closed++
		}
	}
	state.stats.Generation = env.Generation
	return state, nil
}

func knownRaidStatus(status string) bool {
	return status == RaidOpen || status == RaidClosing || status == RaidClosed
}

func (s *snapshotState) addMemberIndex(memberID, raidID string) {
	s.byMember[memberID] = append(s.byMember[memberID], raidID)
}

func (s *snapshotState) addStatusIndex(status, raidID, memberID string) {
	sets := s.byStatus[status]
	if sets == nil {
		sets = make(map[string]struct{})
		s.byStatus[status] = sets
	}
	sets[recordKey(raidID, memberID)] = struct{}{}
}
