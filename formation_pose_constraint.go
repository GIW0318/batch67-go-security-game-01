package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
)

// errNotImplemented marks operations that still have to be supplied. It is
// retained for compatibility with the original skeleton.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the formation pose solver.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrSquadUnknown      = errors.New("squad is not known")
	ErrSquadExists       = errors.New("squad already exists")
	ErrSquadLimit        = errors.New("squad capacity reached")
	ErrMemberUnknown     = errors.New("member is not in the squad")
	ErrMemberExists      = errors.New("member is already in the squad")
	ErrMemberLimit       = errors.New("squad member capacity reached")
	ErrAnchorMissing     = errors.New("squad anchor is not set")
	ErrConstraintMissing = errors.New("member constraint is not declared")
	ErrShapeUnknown      = errors.New("formation shape is not defined")
	ErrShapeExists       = errors.New("formation shape already exists")
	ErrShapeLimit        = errors.New("formation shape capacity reached")
	ErrDraftUnknown      = errors.New("formation draft is not known")
	ErrDraftStale        = errors.New("formation draft no longer matches the squad")
	ErrDraftUnvalidated  = errors.New("formation draft was not validated")
	ErrDraftCommitted    = errors.New("formation draft was already committed")
	ErrSpacingConflict   = errors.New("pairwise spacing constraint cannot be met")
	ErrConstraintGap     = errors.New("declared constraint differs from the assigned slot")
	ErrPoseMissing       = errors.New("member has no committed pose")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// FormationConfig bounds one pose solver.
type FormationConfig struct {
	MaxSquads     int // squads the solver may hold at once
	MaxMembers    int // members one squad may hold at once
	MinSpacing    int // smallest allowed gap between two committed poses
	MaxSpacing    int // largest allowed gap between two committed poses
	DistanceSlack int // tolerated difference between declared and assigned distance
	AngleSlack    int // tolerated difference between declared and assigned angle
	SweepBudget   int // committed poses one reconcile pass may inspect
}

// SquadView reports the visible state of one squad.
type SquadView struct {
	SquadID  string
	Members  int
	Capacity int
	Anchor   string
	Poses    int
	Revision uint64
}

// MemberView reports the visible state of one squad member. X and Y are the
// member's current position, not its committed formation pose.
type MemberView struct {
	SquadID  string
	MemberID string
	X        int
	Y        int
	Anchor   bool
	Revision uint64
}

// ConstraintView reports the pose one member declares relative to the anchor.
type ConstraintView struct {
	SquadID  string
	MemberID string
	Distance int // expected distance from the anchor
	Angle    int // expected heading from the anchor in degrees
}

// ShapeSlot is one slot of a formation shape.
type ShapeSlot struct {
	Distance int
	Angle    int
}

// ShapeDef is one registered formation shape. Slots are assigned to members in
// join order.
type ShapeDef struct {
	ShapeID string
	Slots   []ShapeSlot
}

// ShapeView reports one registered formation shape.
type ShapeView struct {
	ShapeID string
	Slots   int
	Span    int // largest slot distance
}

// DraftView identifies one prepared formation change. It is an opaque handle:
// the poses it carries are only visible after they are committed.
type DraftView struct {
	DraftID    string
	SquadID    string
	ShapeID    string
	Members    int
	Generation uint64
}

// FeasibilityReport is the outcome of one feasibility check of one draft.
type FeasibilityReport struct {
	DraftID    string
	Members    int
	MinGap     int // smallest pairwise gap among the candidate poses
	MaxGap     int // largest pairwise gap among the candidate poses
	Violations int // members whose declared constraint misses its slot
	Feasible   bool
	Generation uint64
}

// CommitReceipt is the outcome of one accepted formation commit.
type CommitReceipt struct {
	DraftID    string
	SquadID    string
	ShapeID    string
	Members    int
	Revision   uint64
	Generation uint64
}

// PoseView reports one committed pose.
type PoseView struct {
	SquadID  string
	MemberID string
	X        int
	Y        int
	Revision uint64
}

// SweepReport is the outcome of one bounded pose reconcile pass.
type SweepReport struct {
	Examined   int // committed poses inspected in this pass
	Mismatched int // poses that no longer agree with the declared constraint
	Remaining  int // poses the pass did not reach before the cursor wrapped
	BudgetLeft int // poses the pass was allowed to inspect but did not
	Generation uint64
}

// FormationStats counts the activity of one solver.
type FormationStats struct {
	Squads      int
	Members     int
	Constraints int
	Poses       int
	Drafts      int
	Commits     int64
	Leaves      int64
	Sweeps      int64
	Rejected    int64
	Revision    uint64
	Generation  uint64
}

// geoPoint is an integer planar point used by the geometry helpers.
type geoPoint struct {
	x int
	y int
}

// formationMember is one squad member plus the constraint it declared and the
// join sequence used by ordering.
type formationMember struct {
	view          MemberView
	constraint    ConstraintView
	hasConstraint bool
	seq           uint64
}

// formationSquad is one squad plus its member table, anchor and committed pose
// table. seq is the fingerprint of every bound squad state; a draft records the
// value it was computed from.
type formationSquad struct {
	view      SquadView
	capacity  int
	anchor    string
	members   map[string]*formationMember
	order     []string
	poses     map[string]PoseView
	poseOrder []string
	seq       uint64

	gapReady bool
	gapMinSq int64
	gapMaxSq int64
	minPairA string
	minPairB string
	maxPairA string
	maxPairB string
}

// formationShape caches the rigid geometry of a template so per-draft spacing
// verification never scans member pairs again.
type formationShape struct {
	def      ShapeDef
	points   []geoPoint
	span     int
	minGapSq int64
	maxGapSq int64
	minSlotI int
	minSlotJ int
	maxSlotI int
	maxSlotJ int
}

// formationDraft is one prepared formation change. It records the squad state
// it was computed from, the candidate poses and the validation outcome.
type formationDraft struct {
	view      DraftView
	squadSeq  uint64
	slots     []ShapeSlot
	validated bool
	feasible  bool
	committed bool
	report    FeasibilityReport
}

// FormationPoseSolver arbitrates squads, their members, the relative pose each
// member declares against the anchor, the formation shapes, the prepared
// formation drafts and the committed pose table shared by the validation and
// commit paths.
type FormationPoseSolver struct {
	cfg FormationConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	squads     map[string]*formationSquad
	shapes     map[string]*formationShape
	drafts     map[string]*formationDraft
	stats      FormationStats

	// posedSquads is the ascending-identifier list of squads that currently
	// hold committed poses. The sweep cursor walks this list and each squad's
	// poseOrder with index coordinates, so one pass costs O(S + budget).
	posedSquads    []string
	sweepNextSquad int
	sweepNextPose  int
	sweepTableVer  uint64
	tableVersion   uint64
}

// NewFormationPoseSolver builds a usable, empty solver with the given bounds.
// The solver starts at generation 1 and revision 0.
func NewFormationPoseSolver(cfg FormationConfig) *FormationPoseSolver {
	return &FormationPoseSolver{
		cfg:        cfg,
		generation: 1,
		squads:     make(map[string]*formationSquad),
		shapes:     make(map[string]*formationShape),
		drafts:     make(map[string]*formationDraft),
		stats:      FormationStats{Generation: 1},
	}
}

// rejectLocked bumps the rejection counter and returns err. The caller must
// hold s.mu.
func (s *FormationPoseSolver) rejectLocked(err error) error {
	s.stats.Rejected++
	return err
}

// Config returns the bounds the solver was built with.
func (s *FormationPoseSolver) Config() (FormationConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg, nil
}

// Configure replaces the bounds without touching squads, members, constraints
// or committed poses. Every bound must be positive, MinSpacing must be smaller
// than MaxSpacing, the slacks must not be negative and MaxMembers must allow at
// least two members. Existing records are preserved even when the new bounds
// are tighter than the current population. A successful configuration advances
// the generation.
func (s *FormationPoseSolver) Configure(cfg FormationConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validConfig(cfg) {
		return s.rejectLocked(fmt.Errorf("%w: invalid formation configuration", ErrInvalidArgument))
	}
	s.cfg = cfg
	s.generation++
	s.stats.Generation = s.generation
	return nil
}

func validConfig(cfg FormationConfig) bool {
	return cfg.MaxSquads > 0 &&
		cfg.MaxMembers >= 2 &&
		cfg.MinSpacing > 0 &&
		cfg.MaxSpacing > cfg.MinSpacing &&
		cfg.DistanceSlack >= 0 &&
		cfg.AngleSlack >= 0 &&
		cfg.SweepBudget > 0
}

// Generation reports the current pose generation. It advances on every
// accepted configuration and on every accepted commit.
func (s *FormationPoseSolver) Generation() (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation, nil
}

// Revision reports the current revision of the solver. It advances on every
// accepted commit; registering squads, members, anchors, constraints and
// shapes leaves it unchanged.
func (s *FormationPoseSolver) Revision() (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.revision, nil
}

// Stats returns the counters of the solver. Gauge fields are computed from the
// live tables so they can never drift from the roster and pose tables.
func (s *FormationPoseSolver) Stats() (FormationStats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stats := s.stats
	stats.Squads = len(s.squads)
	members := 0
	constraints := 0
	poses := 0
	for _, squad := range s.squads {
		members += len(squad.members)
		poses += len(squad.poses)
		for _, member := range squad.members {
			if member.hasConstraint {
				constraints++
			}
		}
	}
	stats.Members = members
	stats.Constraints = constraints
	stats.Poses = poses
	stats.Drafts = len(s.drafts)
	stats.Revision = s.revision
	stats.Generation = s.generation
	return stats, nil
}

// CreateSquad registers one empty squad with the given member capacity. The
// identifier must not be empty, the capacity must be positive and must not
// exceed MaxMembers, the identifier must be unused and the solver must stay
// within MaxSquads.
func (s *FormationPoseSolver) CreateSquad(squadID string, capacity int) (SquadView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if squadID == "" {
		return SquadView{}, fmt.Errorf("%w: squad identifier is empty", ErrInvalidArgument)
	}
	if capacity <= 0 || capacity > s.cfg.MaxMembers {
		return SquadView{}, fmt.Errorf("%w: squad capacity %d is out of range", ErrInvalidArgument, capacity)
	}
	if _, exists := s.squads[squadID]; exists {
		return SquadView{}, fmt.Errorf("%w: %s", ErrSquadExists, squadID)
	}
	if len(s.squads) >= s.cfg.MaxSquads {
		return SquadView{}, fmt.Errorf("%w: MaxSquads=%d", ErrSquadLimit, s.cfg.MaxSquads)
	}
	squad := &formationSquad{
		view: SquadView{
			SquadID:  squadID,
			Members:  0,
			Capacity: capacity,
			Anchor:   "",
			Poses:    0,
			Revision: 0,
		},
		capacity: capacity,
		members:  make(map[string]*formationMember),
		poses:    make(map[string]PoseView),
	}
	s.squads[squadID] = squad
	return squad.view, nil
}

// Squad reports one registered squad.
func (s *FormationPoseSolver) Squad(squadID string) (SquadView, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	squad, ok := s.squads[squadID]
	if !ok {
		return SquadView{}, false, nil
	}
	return squad.view, true, nil
}

// Squads reports every registered squad in ascending identifier order.
func (s *FormationPoseSolver) Squads() ([]SquadView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.squads))
	for squadID := range s.squads {
		ids = append(ids, squadID)
	}
	sort.Strings(ids)
	views := make([]SquadView, 0, len(ids))
	for _, squadID := range ids {
		views = append(views, s.squads[squadID].view)
	}
	return views, nil
}

// Join adds one member at one position to a squad.
func (s *FormationPoseSolver) Join(squadID, memberID string, x, y int) (MemberView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	squad, ok := s.squads[squadID]
	if !ok {
		return MemberView{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrSquadUnknown, squadID))
	}
	if memberID == "" {
		return MemberView{}, s.rejectLocked(fmt.Errorf("%w: member identifier is empty", ErrInvalidArgument))
	}
	if x < 0 || y < 0 {
		return MemberView{}, s.rejectLocked(fmt.Errorf("%w: negative position", ErrInvalidArgument))
	}
	if _, exists := squad.members[memberID]; exists {
		return MemberView{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrMemberExists, memberID))
	}
	if len(squad.members) >= squad.capacity {
		return MemberView{}, s.rejectLocked(fmt.Errorf("%w: capacity %d", ErrMemberLimit, squad.capacity))
	}
	member := &formationMember{
		view: MemberView{
			SquadID:  squadID,
			MemberID: memberID,
			X:        x,
			Y:        y,
			Anchor:   false,
			Revision: s.revision,
		},
		seq: s.sequence,
	}
	squad.members[memberID] = member
	squad.order = append(squad.order, memberID)
	squad.view.Members = len(squad.members)
	squad.seq++
	return member.view, nil
}

// Leave removes one member from a squad together with its constraint and its
// committed pose. Leaving the anchor clears the squad anchor. An unknown
// member is rejected.
func (s *FormationPoseSolver) Leave(squadID, memberID string) (MemberView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	squad, ok := s.squads[squadID]
	if !ok {
		return MemberView{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrSquadUnknown, squadID))
	}
	if memberID == "" {
		return MemberView{}, s.rejectLocked(fmt.Errorf("%w: member identifier is empty", ErrInvalidArgument))
	}
	member, ok := squad.members[memberID]
	if !ok {
		return MemberView{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrMemberUnknown, memberID))
	}
	removed := member.view
	delete(squad.members, memberID)
	squad.order = removeString(squad.order, memberID)
	delete(squad.poses, memberID)
	squad.poseOrder = removeString(squad.poseOrder, memberID)
	if squad.anchor == memberID {
		squad.anchor = ""
		squad.view.Anchor = ""
	}
	squad.view.Members = len(squad.members)
	squad.view.Poses = len(squad.poses)
	squad.seq++
	s.stats.Leaves++
	s.tableVersion++
	s.removePosedSquadIfEmptyLocked(squadID)
	return removed, nil
}

// Member reports one squad member.
func (s *FormationPoseSolver) Member(squadID, memberID string) (MemberView, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	squad, ok := s.squads[squadID]
	if !ok {
		return MemberView{}, false, s.rejectLocked(fmt.Errorf("%w: %s", ErrSquadUnknown, squadID))
	}
	member, ok := squad.members[memberID]
	if !ok {
		return MemberView{}, false, nil
	}
	return member.view, true, nil
}

// Members reports every member of one squad in ascending identifier order.
func (s *FormationPoseSolver) Members(squadID string) ([]MemberView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	squad, ok := s.squads[squadID]
	if !ok {
		return nil, s.rejectLocked(fmt.Errorf("%w: %s", ErrSquadUnknown, squadID))
	}
	ids := append([]string(nil), squad.order...)
	sort.Strings(ids)
	views := make([]MemberView, 0, len(ids))
	for _, memberID := range ids {
		views = append(views, squad.members[memberID].view)
	}
	return views, nil
}

// Move changes the current position of one member. Committed formation poses
// are not changed by a move; the next prepared formation is computed from the
// new position.
func (s *FormationPoseSolver) Move(squadID, memberID string, x, y int) (MemberView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	squad, ok := s.squads[squadID]
	if !ok {
		return MemberView{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrSquadUnknown, squadID))
	}
	member, ok := squad.members[memberID]
	if !ok {
		return MemberView{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrMemberUnknown, memberID))
	}
	if x < 0 || y < 0 {
		return MemberView{}, s.rejectLocked(fmt.Errorf("%w: negative position", ErrInvalidArgument))
	}
	member.view.X = x
	member.view.Y = y
	member.view.Revision = s.revision
	squad.seq++
	return member.view, nil
}

// SetAnchor makes one squad member the anchor. Replacing the anchor is allowed;
// the previously committed pose table is not changed until a new formation is
// committed.
func (s *FormationPoseSolver) SetAnchor(squadID, memberID string) (MemberView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	squad, ok := s.squads[squadID]
	if !ok {
		return MemberView{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrSquadUnknown, squadID))
	}
	member, ok := squad.members[memberID]
	if !ok {
		return MemberView{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrMemberUnknown, memberID))
	}
	if old := squad.members[squad.anchor]; old != nil && squad.anchor != memberID {
		old.view.Anchor = false
	}
	squad.anchor = memberID
	squad.view.Anchor = memberID
	member.view.Anchor = true
	squad.seq++
	return member.view, nil
}

// Anchor reports the current anchor of one squad, or an empty string when no
// anchor is set.
func (s *FormationPoseSolver) Anchor(squadID string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	squad, ok := s.squads[squadID]
	if !ok {
		return "", s.rejectLocked(fmt.Errorf("%w: %s", ErrSquadUnknown, squadID))
	}
	return squad.anchor, nil
}

// Declare records the pose one member declares relative to the anchor.
func (s *FormationPoseSolver) Declare(squadID, memberID string, distance, angle int) (ConstraintView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	squad, ok := s.squads[squadID]
	if !ok {
		return ConstraintView{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrSquadUnknown, squadID))
	}
	if squad.anchor == "" || squad.members[squad.anchor] == nil {
		return ConstraintView{}, s.rejectLocked(ErrAnchorMissing)
	}
	member, ok := squad.members[memberID]
	if !ok {
		return ConstraintView{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrMemberUnknown, memberID))
	}
	if distance < 0 || distance > s.cfg.MaxSpacing {
		return ConstraintView{}, s.rejectLocked(fmt.Errorf("%w: distance %d out of range", ErrInvalidArgument, distance))
	}
	if angle < -180 || angle > 180 {
		return ConstraintView{}, s.rejectLocked(fmt.Errorf("%w: angle %d out of range", ErrInvalidArgument, angle))
	}
	member.constraint = ConstraintView{
		SquadID:  squadID,
		MemberID: memberID,
		Distance: distance,
		Angle:    angle,
	}
	member.hasConstraint = true
	squad.seq++
	return member.constraint, nil
}

// Constraint reports the constraint one member declared.
func (s *FormationPoseSolver) Constraint(squadID, memberID string) (ConstraintView, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	squad, ok := s.squads[squadID]
	if !ok {
		return ConstraintView{}, false, s.rejectLocked(fmt.Errorf("%w: %s", ErrSquadUnknown, squadID))
	}
	member, ok := squad.members[memberID]
	if !ok || !member.hasConstraint {
		return ConstraintView{}, false, nil
	}
	return member.constraint, true, nil
}

// ClearConstraint drops the constraint one member declared. A member without a
// constraint is rejected.
func (s *FormationPoseSolver) ClearConstraint(squadID, memberID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	squad, ok := s.squads[squadID]
	if !ok {
		return s.rejectLocked(fmt.Errorf("%w: %s", ErrSquadUnknown, squadID))
	}
	member, ok := squad.members[memberID]
	if !ok {
		return s.rejectLocked(fmt.Errorf("%w: %s", ErrMemberUnknown, memberID))
	}
	if !member.hasConstraint {
		return s.rejectLocked(fmt.Errorf("%w: %s", ErrConstraintMissing, memberID))
	}
	member.hasConstraint = false
	member.constraint = ConstraintView{}
	squad.seq++
	return nil
}

// DefineShape registers one formation shape.
func (s *FormationPoseSolver) DefineShape(def ShapeDef) (ShapeView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if def.ShapeID == "" {
		return ShapeView{}, s.rejectLocked(fmt.Errorf("%w: shape identifier is empty", ErrInvalidArgument))
	}
	if _, exists := s.shapes[def.ShapeID]; exists {
		return ShapeView{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrShapeExists, def.ShapeID))
	}
	if len(def.Slots) < 2 {
		return ShapeView{}, s.rejectLocked(fmt.Errorf("%w: shape needs at least two slots", ErrInvalidArgument))
	}
	if len(def.Slots) > s.cfg.MaxMembers {
		return ShapeView{}, s.rejectLocked(fmt.Errorf("%w: shape has %d slots but MaxMembers=%d", ErrInvalidArgument, len(def.Slots), s.cfg.MaxMembers))
	}
	span := 0
	points := make([]geoPoint, len(def.Slots))
	for i, slot := range def.Slots {
		if slot.Distance < 0 || slot.Distance > s.cfg.MaxSpacing {
			return ShapeView{}, s.rejectLocked(fmt.Errorf("%w: slot distance %d out of range", ErrInvalidArgument, slot.Distance))
		}
		if slot.Angle < -180 || slot.Angle > 180 {
			return ShapeView{}, s.rejectLocked(fmt.Errorf("%w: slot angle %d out of range", ErrInvalidArgument, slot.Angle))
		}
		if slot.Distance > span {
			span = slot.Distance
		}
		points[i] = polarPoint(slot.Distance, slot.Angle)
	}
	minSq, minI, minJ := closestPairSq(points)
	maxSq, maxI, maxJ := farthestPairSq(points)
	s.shapes[def.ShapeID] = &formationShape{
		def:      def,
		points:   points,
		span:     span,
		minGapSq: minSq,
		maxGapSq: maxSq,
		minSlotI: minI,
		minSlotJ: minJ,
		maxSlotI: maxI,
		maxSlotJ: maxJ,
	}
	return ShapeView{ShapeID: def.ShapeID, Slots: len(def.Slots), Span: span}, nil
}

// Shape reports one registered formation shape.
func (s *FormationPoseSolver) Shape(shapeID string) (ShapeView, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	shape, ok := s.shapes[shapeID]
	if !ok {
		return ShapeView{}, false, nil
	}
	return ShapeView{ShapeID: shape.def.ShapeID, Slots: len(shape.def.Slots), Span: shape.span}, true, nil
}

// Shapes reports every registered formation shape in ascending identifier order.
func (s *FormationPoseSolver) Shapes() ([]ShapeView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.shapes))
	for shapeID := range s.shapes {
		ids = append(ids, shapeID)
	}
	sort.Strings(ids)
	views := make([]ShapeView, 0, len(ids))
	for _, shapeID := range ids {
		shape := s.shapes[shapeID]
		views = append(views, ShapeView{ShapeID: shape.def.ShapeID, Slots: len(shape.def.Slots), Span: shape.span})
	}
	return views, nil
}

// BeginFormation prepares one formation change for a squad and binds the exact
// squad state the candidate poses were computed from.
func (s *FormationPoseSolver) BeginFormation(squadID, shapeID string) (DraftView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if squadID == "" || shapeID == "" {
		return DraftView{}, s.rejectLocked(fmt.Errorf("%w: empty squad or shape identifier", ErrInvalidArgument))
	}
	squad, ok := s.squads[squadID]
	if !ok {
		return DraftView{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrSquadUnknown, squadID))
	}
	shape, ok := s.shapes[shapeID]
	if !ok {
		return DraftView{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrShapeUnknown, shapeID))
	}
	if squad.anchor == "" || squad.members[squad.anchor] == nil {
		return DraftView{}, s.rejectLocked(ErrAnchorMissing)
	}
	if len(squad.order) != len(shape.def.Slots) {
		return DraftView{}, s.rejectLocked(fmt.Errorf("%w: %d members but %d slots", ErrInvalidArgument, len(squad.order), len(shape.def.Slots)))
	}
	for _, memberID := range squad.order {
		member := squad.members[memberID]
		if member == nil || !member.hasConstraint {
			return DraftView{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrConstraintMissing, memberID))
		}
	}
	s.sequence++
	draftID := fmt.Sprintf("draft-%d", s.sequence)
	draft := &formationDraft{
		view: DraftView{
			DraftID:    draftID,
			SquadID:    squadID,
			ShapeID:    shapeID,
			Members:    len(squad.order),
			Generation: s.generation,
		},
		squadSeq: squad.seq,
		slots:    shape.def.Slots,
	}
	s.drafts[draftID] = draft
	return draft.view, nil
}

// Validate checks one prepared draft against the declared constraints and the
// pairwise spacing bounds of the current configuration.
func (s *FormationPoseSolver) Validate(draft DraftView) (FeasibilityReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.drafts[draft.DraftID]
	if !ok {
		return FeasibilityReport{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrDraftUnknown, draft.DraftID))
	}
	if current.committed {
		return FeasibilityReport{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrDraftCommitted, draft.DraftID))
	}
	squad := s.squads[current.view.SquadID]
	if squad == nil {
		return FeasibilityReport{}, s.rejectLocked(fmt.Errorf("%w: squad vanished", ErrDraftUnknown))
	}
	if squad.seq != current.squadSeq {
		return FeasibilityReport{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrDraftStale, draft.DraftID))
	}
	report := s.evaluateDraftLocked(current)
	current.validated = true
	current.feasible = report.Feasible
	current.report = report
	return report, nil
}

// evaluateDraftLocked runs the item-by-item constraint check and the spacing
// verdict against the live configuration. Pairwise spacing of the rigid slot
// geometry is a cached shape fact, so verification stays linear in members
// with a constant pair footprint.
func (s *FormationPoseSolver) evaluateDraftLocked(draft *formationDraft) FeasibilityReport {
	cfg := s.cfg
	report := FeasibilityReport{
		DraftID:    draft.view.DraftID,
		Members:    draft.view.Members,
		Generation: s.generation,
	}
	squad := s.squads[draft.view.SquadID]
	violations := 0
	for i, memberID := range squad.order {
		member := squad.members[memberID]
		slot := draft.slots[i]
		if member == nil || !member.hasConstraint {
			violations++
			continue
		}
		constraint := member.constraint
		if absInt(constraint.Distance-slot.Distance) > cfg.DistanceSlack {
			violations++
		}
		if angleGap(constraint.Angle, slot.Angle) > cfg.AngleSlack {
			violations++
		}
	}
	report.Violations = violations

	minSq, maxSq := int64(0), int64(0)
	if shape := s.shapes[draft.view.ShapeID]; shape != nil && len(shape.points) == draft.view.Members {
		minSq, maxSq = shape.minGapSq, shape.maxGapSq
	} else {
		points := make([]geoPoint, len(draft.slots))
		for i, slot := range draft.slots {
			points[i] = polarPoint(slot.Distance, slot.Angle)
		}
		minSq, _, _, maxSq, _, _ = extremaGapSq(points)
	}
	report.MinGap = int(math.Sqrt(float64(minSq)))
	report.MaxGap = int(math.Sqrt(float64(maxSq)))

	minBound := int64(cfg.MinSpacing)
	maxBound := int64(cfg.MaxSpacing)
	spacingOK := minSq >= minBound*minBound && maxSq <= maxBound*maxBound
	report.Feasible = violations == 0 && spacingOK
	return report
}

// CommitFormation writes the poses of one validated draft atomically after
// re-checking the draft identity, lifecycle, squad fingerprint and the live
// constraints and spacing bounds.
func (s *FormationPoseSolver) CommitFormation(draft DraftView) (CommitReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.drafts[draft.DraftID]
	if !ok {
		return CommitReceipt{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrDraftUnknown, draft.DraftID))
	}
	if current.committed {
		return CommitReceipt{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrDraftCommitted, draft.DraftID))
	}
	if !current.validated {
		return CommitReceipt{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrDraftUnvalidated, draft.DraftID))
	}
	squad := s.squads[current.view.SquadID]
	if squad == nil {
		return CommitReceipt{}, s.rejectLocked(fmt.Errorf("%w: squad vanished", ErrDraftUnknown))
	}
	if squad.seq != current.squadSeq {
		return CommitReceipt{}, s.rejectLocked(fmt.Errorf("%w: %s", ErrDraftStale, draft.DraftID))
	}
	report := s.evaluateDraftLocked(current)
	if report.Violations > 0 {
		return CommitReceipt{}, s.rejectLocked(fmt.Errorf("%w: %d member(s)", ErrConstraintGap, report.Violations))
	}
	minBound := int64(s.cfg.MinSpacing)
	maxBound := int64(s.cfg.MaxSpacing)
	shape := s.shapes[current.view.ShapeID]
	if shape != nil {
		if shape.minGapSq < minBound*minBound || shape.maxGapSq > maxBound*maxBound {
			return CommitReceipt{}, s.rejectLocked(ErrSpacingConflict)
		}
	} else {
		if report.MinGap < s.cfg.MinSpacing || report.MaxGap > s.cfg.MaxSpacing {
			return CommitReceipt{}, s.rejectLocked(ErrSpacingConflict)
		}
	}

	newRevision := s.revision + 1
	anchorMember := squad.members[squad.anchor]
	anchorX, anchorY := 0, 0
	if anchorMember != nil {
		anchorX = anchorMember.view.X
		anchorY = anchorMember.view.Y
	}
	if squad.poses == nil {
		squad.poses = make(map[string]PoseView, len(squad.order))
	}
	for memberID := range squad.poses {
		if _, exists := squad.members[memberID]; !exists {
			delete(squad.poses, memberID)
		}
	}
	poseOrder := squad.poseOrder[:0]
	if cap(poseOrder) < len(squad.order) {
		poseOrder = make([]string, 0, len(squad.order))
	}
	for i, memberID := range squad.order {
		var offset geoPoint
		if shape != nil && i < len(shape.points) {
			offset = shape.points[i]
		} else {
			slot := current.slots[i]
			offset = polarPoint(slot.Distance, slot.Angle)
		}
		squad.poses[memberID] = PoseView{
			SquadID:  current.view.SquadID,
			MemberID: memberID,
			X:        anchorX + offset.x,
			Y:        anchorY + offset.y,
			Revision: newRevision,
		}
		poseOrder = append(poseOrder, memberID)
	}
	squad.poseOrder = poseOrder
	squad.view.Poses = len(squad.poses)
	squad.view.Revision = newRevision

	if shape := s.shapes[current.view.ShapeID]; shape != nil &&
		shape.minSlotI >= 0 && shape.minSlotJ >= 0 &&
		shape.maxSlotI >= 0 && shape.maxSlotJ >= 0 &&
		shape.minSlotI < len(poseOrder) && shape.minSlotJ < len(poseOrder) &&
		shape.maxSlotI < len(poseOrder) && shape.maxSlotJ < len(poseOrder) {
		squad.gapReady = true
		squad.gapMinSq = shape.minGapSq
		squad.gapMaxSq = shape.maxGapSq
		squad.minPairA = poseOrder[shape.minSlotI]
		squad.minPairB = poseOrder[shape.minSlotJ]
		squad.maxPairA = poseOrder[shape.maxSlotI]
		squad.maxPairB = poseOrder[shape.maxSlotJ]
	} else {
		s.recomputeSquadGapLocked(squad)
	}
	s.addPosedSquadLocked(squad.view.SquadID)

	s.revision = newRevision
	s.generation++
	s.stats.Commits++
	s.stats.Revision = s.revision
	s.stats.Generation = s.generation
	squad.view.Revision = s.revision

	current.committed = true
	current.feasible = true
	current.report = report
	current.slots = nil
	s.tableVersion++

	return CommitReceipt{
		DraftID:    current.view.DraftID,
		SquadID:    current.view.SquadID,
		ShapeID:    current.view.ShapeID,
		Members:    current.view.Members,
		Revision:   s.revision,
		Generation: s.generation,
	}, nil
}

// AbortFormation drops one prepared draft without touching the squad or its
// committed poses. An unknown or already committed draft is rejected.
func (s *FormationPoseSolver) AbortFormation(draft DraftView) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.drafts[draft.DraftID]
	if !ok {
		return s.rejectLocked(fmt.Errorf("%w: %s", ErrDraftUnknown, draft.DraftID))
	}
	if current.committed {
		return s.rejectLocked(fmt.Errorf("%w: %s", ErrDraftCommitted, draft.DraftID))
	}
	delete(s.drafts, draft.DraftID)
	return nil
}

// Poses returns a detached copy of the committed pose table of one squad in
// ascending member identifier order. Changing the returned slice must not
// change the solver.
func (s *FormationPoseSolver) Poses(squadID string) ([]PoseView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	squad, ok := s.squads[squadID]
	if !ok {
		return nil, s.rejectLocked(fmt.Errorf("%w: %s", ErrSquadUnknown, squadID))
	}
	ids := append([]string(nil), squad.poseOrder...)
	sort.Strings(ids)
	poses := make([]PoseView, 0, len(ids))
	for _, memberID := range ids {
		if pose, exists := squad.poses[memberID]; exists {
			poses = append(poses, pose)
		}
	}
	return poses, nil
}

// Pose reports the committed pose of one member. A member that left or never
// had a committed pose reports ok=false with a nil error.
func (s *FormationPoseSolver) Pose(squadID, memberID string) (PoseView, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	squad, ok := s.squads[squadID]
	if !ok {
		return PoseView{}, false, s.rejectLocked(fmt.Errorf("%w: %s", ErrSquadUnknown, squadID))
	}
	pose, exists := squad.poses[memberID]
	if !exists {
		return PoseView{}, false, nil
	}
	return pose, true, nil
}

// Sweep inspects at most SweepBudget committed poses per pass along the global
// (squad identifier, join order) sequence, continuing where the previous pass
// stopped and wrapping at the end of the table.
func (s *FormationPoseSolver) Sweep() (SweepReport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stats.Sweeps++
	budget := s.cfg.SweepBudget
	report := SweepReport{Generation: s.generation, BudgetLeft: budget}
	if len(s.posedSquads) == 0 || budget <= 0 {
		return report, nil
	}
	if s.sweepTableVer != s.tableVersion {
		s.sweepTableVer = s.tableVersion
		s.sweepNextSquad = 0
		s.sweepNextPose = 0
	}
	startSquad := s.sweepNextSquad
	startPose := s.sweepNextPose
	remaining := s.countTailLocked(startSquad, startPose)

	examined := 0
	mismatched := 0
	squadIdx := startSquad
	poseIdx := startPose
	for examined < budget {
		if squadIdx >= len(s.posedSquads) {
			break
		}
		squad := s.squads[s.posedSquads[squadIdx]]
		if squad == nil || len(squad.poseOrder) == 0 {
			squadIdx++
			poseIdx = 0
			continue
		}
		if poseIdx >= len(squad.poseOrder) {
			squadIdx++
			poseIdx = 0
			continue
		}
		memberID := squad.poseOrder[poseIdx]
		pose := squad.poses[memberID]
		if s.poseMismatchedLocked(squad, pose) {
			mismatched++
		}
		examined++
		poseIdx++
		if poseIdx >= len(squad.poseOrder) {
			squadIdx++
			poseIdx = 0
		}
	}
	report.Examined = examined
	report.Mismatched = mismatched
	report.BudgetLeft = budget - examined
	if remaining >= examined {
		report.Remaining = remaining - examined
	}
	if squadIdx >= len(s.posedSquads) {
		s.sweepNextSquad = 0
		s.sweepNextPose = 0
	} else {
		s.sweepNextSquad = squadIdx
		s.sweepNextPose = poseIdx
	}
	return report, nil
}

// poseMismatchedLocked decides whether one examined committed pose has drifted
// from the live declared constraint or the live spacing bounds. Small tables
// get an exact pairwise check; large tables use the cached geometry extrema so
// one pass stays proportional to its budget.
func (s *FormationPoseSolver) poseMismatchedLocked(squad *formationSquad, pose PoseView) bool {
	member := squad.members[pose.MemberID]
	if member == nil || !member.hasConstraint {
		return true
	}
	anchor := squad.members[squad.anchor]
	if anchor == nil {
		return true
	}
	dx := float64(pose.X - anchor.view.X)
	dy := float64(pose.Y - anchor.view.Y)
	distance := math.Hypot(dx, dy)
	constraint := member.constraint
	if math.Abs(distance-float64(constraint.Distance)) > float64(s.cfg.DistanceSlack)+1e-6 {
		return true
	}
	angle := math.Atan2(dy, dx) * 180.0 / math.Pi
	if angle > 180 {
		angle -= 360
	} else if angle < -180 {
		angle += 360
	}
	diff := math.Abs(angle - float64(constraint.Angle))
	if diff > 180 {
		diff = 360 - diff
	}
	if diff > float64(s.cfg.AngleSlack)+1e-6 {
		return true
	}

	minBoundSq := int64(s.cfg.MinSpacing) * int64(s.cfg.MinSpacing)
	maxBoundSq := int64(s.cfg.MaxSpacing) * int64(s.cfg.MaxSpacing)
	if len(squad.poseOrder) <= 32 {
		for _, memberID := range squad.poseOrder {
			other := squad.poses[memberID]
			if other.MemberID == pose.MemberID {
				continue
			}
			ddx := int64(other.X - pose.X)
			ddy := int64(other.Y - pose.Y)
			d2 := ddx*ddx + ddy*ddy
			if d2 < minBoundSq || d2 > maxBoundSq {
				return true
			}
		}
		return false
	}
	if !squad.gapReady {
		s.recomputeSquadGapLocked(squad)
	}
	if squad.gapMinSq < minBoundSq && (pose.MemberID == squad.minPairA || pose.MemberID == squad.minPairB) {
		return true
	}
	if squad.gapMaxSq > maxBoundSq && (pose.MemberID == squad.maxPairA || pose.MemberID == squad.maxPairB) {
		return true
	}
	return false
}

func (s *FormationPoseSolver) countTailLocked(squadIdx, poseIdx int) int {
	total := 0
	for i := squadIdx; i < len(s.posedSquads); i++ {
		squad := s.squads[s.posedSquads[i]]
		if squad == nil {
			continue
		}
		if i == squadIdx {
			total += len(squad.poseOrder) - poseIdx
			if total < 0 {
				total = len(squad.poseOrder)
			}
		} else {
			total += len(squad.poseOrder)
		}
	}
	return total
}

func (s *FormationPoseSolver) addPosedSquadLocked(squadID string) {
	idx := sort.SearchStrings(s.posedSquads, squadID)
	if idx < len(s.posedSquads) && s.posedSquads[idx] == squadID {
		return
	}
	s.posedSquads = append(s.posedSquads, "")
	copy(s.posedSquads[idx+1:], s.posedSquads[idx:])
	s.posedSquads[idx] = squadID
}

func (s *FormationPoseSolver) removePosedSquadIfEmptyLocked(squadID string) {
	squad := s.squads[squadID]
	if squad != nil && len(squad.poses) > 0 {
		return
	}
	idx := sort.SearchStrings(s.posedSquads, squadID)
	if idx < len(s.posedSquads) && s.posedSquads[idx] == squadID {
		s.posedSquads = append(s.posedSquads[:idx], s.posedSquads[idx+1:]...)
	}
}

func (s *FormationPoseSolver) recomputeSquadGapLocked(squad *formationSquad) {
	points := make([]geoPoint, 0, len(squad.poseOrder))
	ids := make([]string, 0, len(squad.poseOrder))
	for _, memberID := range squad.poseOrder {
		pose, ok := squad.poses[memberID]
		if !ok {
			continue
		}
		points = append(points, geoPoint{x: pose.X, y: pose.Y})
		ids = append(ids, memberID)
	}
	minSq, minI, minJ := closestPairSq(points)
	maxSq, maxI, maxJ := farthestPairSq(points)
	squad.gapReady = true
	squad.gapMinSq = minSq
	squad.gapMaxSq = maxSq
	if minI >= 0 && minJ >= 0 && minI < len(ids) && minJ < len(ids) {
		squad.minPairA = ids[minI]
		squad.minPairB = ids[minJ]
	}
	if maxI >= 0 && maxJ >= 0 && maxI < len(ids) && maxJ < len(ids) {
		squad.maxPairA = ids[maxI]
		squad.maxPairB = ids[maxJ]
	}
}

// ---- snapshot serialization -------------------------------------------------

type snapshotFile struct {
	Version    int             `json:"version"`
	Generation uint64          `json:"generation"`
	Revision   uint64          `json:"revision"`
	Sequence   uint64          `json:"sequence"`
	Stats      FormationStats  `json:"stats"`
	Shapes     []snapshotShape `json:"shapes"`
	Squads     []snapshotSquad `json:"squads"`
}

type snapshotShape struct {
	ShapeID string      `json:"shape_id"`
	Slots   []ShapeSlot `json:"slots"`
}

type snapshotMember struct {
	MemberID      string `json:"member_id"`
	X             int    `json:"x"`
	Y             int    `json:"y"`
	Anchor        bool   `json:"anchor"`
	HasConstraint bool   `json:"has_constraint"`
	Distance      int    `json:"distance"`
	Angle         int    `json:"angle"`
	Seq           uint64 `json:"seq"`
}

type snapshotPose struct {
	MemberID string `json:"member_id"`
	X        int    `json:"x"`
	Y        int    `json:"y"`
	Revision uint64 `json:"revision"`
}

type snapshotSquad struct {
	SquadID   string           `json:"squad_id"`
	Capacity  int              `json:"capacity"`
	Anchor    string           `json:"anchor"`
	Seq       uint64           `json:"seq"`
	Members   []snapshotMember `json:"members"`
	Order     []string         `json:"order"`
	Poses     []snapshotPose   `json:"poses"`
	PoseOrder []string         `json:"pose_order"`
}

// Snapshot exports the solver as opaque bytes. Prepared drafts are not part of
// the payload.
func (s *FormationPoseSolver) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	payload := snapshotFile{
		Version:    1,
		Generation: s.generation,
		Revision:   s.revision,
		Sequence:   s.sequence,
		Stats:      s.stats,
		Shapes:     make([]snapshotShape, 0, len(s.shapes)),
		Squads:     make([]snapshotSquad, 0, len(s.squads)),
	}
	shapeIDs := make([]string, 0, len(s.shapes))
	for shapeID := range s.shapes {
		shapeIDs = append(shapeIDs, shapeID)
	}
	sort.Strings(shapeIDs)
	for _, shapeID := range shapeIDs {
		shape := s.shapes[shapeID]
		slots := append([]ShapeSlot(nil), shape.def.Slots...)
		payload.Shapes = append(payload.Shapes, snapshotShape{ShapeID: shapeID, Slots: slots})
	}
	squadIDs := make([]string, 0, len(s.squads))
	for squadID := range s.squads {
		squadIDs = append(squadIDs, squadID)
	}
	sort.Strings(squadIDs)
	for _, squadID := range squadIDs {
		squad := s.squads[squadID]
		record := snapshotSquad{
			SquadID:   squadID,
			Capacity:  squad.capacity,
			Anchor:    squad.anchor,
			Seq:       squad.seq,
			Members:   make([]snapshotMember, 0, len(squad.members)),
			Order:     append([]string(nil), squad.order...),
			Poses:     make([]snapshotPose, 0, len(squad.poses)),
			PoseOrder: append([]string(nil), squad.poseOrder...),
		}
		for _, memberID := range squad.order {
			member := squad.members[memberID]
			if member == nil {
				continue
			}
			record.Members = append(record.Members, snapshotMember{
				MemberID:      member.view.MemberID,
				X:             member.view.X,
				Y:             member.view.Y,
				Anchor:        member.view.Anchor,
				HasConstraint: member.hasConstraint,
				Distance:      member.constraint.Distance,
				Angle:         member.constraint.Angle,
				Seq:           member.seq,
			})
		}
		for _, memberID := range squad.poseOrder {
			pose, ok := squad.poses[memberID]
			if !ok {
				continue
			}
			record.Poses = append(record.Poses, snapshotPose{
				MemberID: pose.MemberID,
				X:        pose.X,
				Y:        pose.Y,
				Revision: pose.Revision,
			})
		}
		payload.Squads = append(payload.Squads, record)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, s.rejectLocked(fmt.Errorf("%w: %v", ErrBadSnapshot, err))
	}
	return data, nil
}

// Restore replaces the squad, member, constraint and pose state with one
// snapshot atomically while keeping the bounds of the receiving solver. A
// payload whose committed poses violate the live spacing bounds or disagree
// with the declared constraints is rejected with ErrBadSnapshot and leaves
// the current state untouched.
func (s *FormationPoseSolver) Restore(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(data) == 0 {
		return s.rejectLocked(ErrBadSnapshot)
	}
	var payload snapshotFile
	if err := json.Unmarshal(data, &payload); err != nil {
		return s.rejectLocked(fmt.Errorf("%w: %v", ErrBadSnapshot, err))
	}
	if payload.Version != 1 {
		return s.rejectLocked(fmt.Errorf("%w: unknown version", ErrBadSnapshot))
	}
	newShapes, err := decodeSnapshotShapesLocked(payload.Shapes, s.cfg)
	if err != nil {
		return s.rejectLocked(err)
	}
	newSquads, posedSquads, err := decodeSnapshotSquadsLocked(payload.Squads, newShapes, s.cfg)
	if err != nil {
		return s.rejectLocked(err)
	}

	s.shapes = newShapes
	s.squads = newSquads
	s.drafts = make(map[string]*formationDraft)
	s.posedSquads = posedSquads
	s.generation = payload.Generation
	s.revision = payload.Revision
	s.sequence = payload.Sequence
	s.stats = payload.Stats
	s.stats.Generation = s.generation
	s.stats.Revision = s.revision
	s.tableVersion++
	s.sweepTableVer = s.tableVersion
	s.sweepNextSquad = 0
	s.sweepNextPose = 0
	return nil
}

func decodeSnapshotShapesLocked(records []snapshotShape, cfg FormationConfig) (map[string]*formationShape, error) {
	shapes := make(map[string]*formationShape, len(records))
	for _, record := range records {
		if record.ShapeID == "" {
			return nil, fmt.Errorf("%w: empty shape identifier", ErrBadSnapshot)
		}
		if _, exists := shapes[record.ShapeID]; exists {
			return nil, fmt.Errorf("%w: duplicate shape %s", ErrBadSnapshot, record.ShapeID)
		}
		if len(record.Slots) < 2 || len(record.Slots) > cfg.MaxMembers {
			return nil, fmt.Errorf("%w: shape %s slot count out of range", ErrBadSnapshot, record.ShapeID)
		}
		span := 0
		points := make([]geoPoint, len(record.Slots))
		for i, slot := range record.Slots {
			if slot.Distance < 0 || slot.Distance > cfg.MaxSpacing {
				return nil, fmt.Errorf("%w: shape %s slot distance invalid", ErrBadSnapshot, record.ShapeID)
			}
			if slot.Angle < -180 || slot.Angle > 180 {
				return nil, fmt.Errorf("%w: shape %s slot angle invalid", ErrBadSnapshot, record.ShapeID)
			}
			if slot.Distance > span {
				span = slot.Distance
			}
			points[i] = polarPoint(slot.Distance, slot.Angle)
		}
		minSq, minI, minJ := closestPairSq(points)
		maxSq, maxI, maxJ := farthestPairSq(points)
		shapes[record.ShapeID] = &formationShape{
			def:      ShapeDef{ShapeID: record.ShapeID, Slots: append([]ShapeSlot(nil), record.Slots...)},
			points:   points,
			span:     span,
			minGapSq: minSq,
			maxGapSq: maxSq,
			minSlotI: minI,
			minSlotJ: minJ,
			maxSlotI: maxI,
			maxSlotJ: maxJ,
		}
	}
	return shapes, nil
}

func decodeSnapshotSquadsLocked(records []snapshotSquad, shapes map[string]*formationShape, cfg FormationConfig) (map[string]*formationSquad, []string, error) {
	squads := make(map[string]*formationSquad, len(records))
	posedSquads := make([]string, 0)
	minBoundSq := int64(cfg.MinSpacing) * int64(cfg.MinSpacing)
	maxBoundSq := int64(cfg.MaxSpacing) * int64(cfg.MaxSpacing)
	_ = shapes
	for _, record := range records {
		if record.SquadID == "" {
			return nil, nil, fmt.Errorf("%w: empty squad identifier", ErrBadSnapshot)
		}
		if _, exists := squads[record.SquadID]; exists {
			return nil, nil, fmt.Errorf("%w: duplicate squad %s", ErrBadSnapshot, record.SquadID)
		}
		if record.Capacity <= 0 || record.Capacity > cfg.MaxMembers {
			return nil, nil, fmt.Errorf("%w: squad %s capacity invalid", ErrBadSnapshot, record.SquadID)
		}
		squad := &formationSquad{
			view: SquadView{
				SquadID:  record.SquadID,
				Capacity: record.Capacity,
				Anchor:   record.Anchor,
			},
			capacity:  record.Capacity,
			anchor:    record.Anchor,
			members:   make(map[string]*formationMember, len(record.Members)),
			order:     append([]string(nil), record.Order...),
			poses:     make(map[string]PoseView, len(record.Poses)),
			poseOrder: append([]string(nil), record.PoseOrder...),
			seq:       record.Seq,
		}
		memberIDs := make(map[string]bool, len(record.Members))
		for _, memberRecord := range record.Members {
			if memberRecord.MemberID == "" {
				return nil, nil, fmt.Errorf("%w: empty member identifier", ErrBadSnapshot)
			}
			if memberIDs[memberRecord.MemberID] {
				return nil, nil, fmt.Errorf("%w: duplicate member %s", ErrBadSnapshot, memberRecord.MemberID)
			}
			memberIDs[memberRecord.MemberID] = true
			if memberRecord.X < 0 || memberRecord.Y < 0 {
				return nil, nil, fmt.Errorf("%w: member position negative", ErrBadSnapshot)
			}
			member := &formationMember{
				view: MemberView{
					SquadID:  record.SquadID,
					MemberID: memberRecord.MemberID,
					X:        memberRecord.X,
					Y:        memberRecord.Y,
					Anchor:   memberRecord.Anchor,
				},
				hasConstraint: memberRecord.HasConstraint,
				seq:           memberRecord.Seq,
			}
			if memberRecord.HasConstraint {
				if memberRecord.Distance < 0 || memberRecord.Distance > cfg.MaxSpacing {
					return nil, nil, fmt.Errorf("%w: constraint distance invalid", ErrBadSnapshot)
				}
				if memberRecord.Angle < -180 || memberRecord.Angle > 180 {
					return nil, nil, fmt.Errorf("%w: constraint angle invalid", ErrBadSnapshot)
				}
				member.constraint = ConstraintView{
					SquadID:  record.SquadID,
					MemberID: memberRecord.MemberID,
					Distance: memberRecord.Distance,
					Angle:    memberRecord.Angle,
				}
			}
			squad.members[memberRecord.MemberID] = member
		}
		if record.Anchor != "" {
			anchorMember, ok := squad.members[record.Anchor]
			if !ok {
				return nil, nil, fmt.Errorf("%w: anchor %s missing", ErrBadSnapshot, record.Anchor)
			}
			anchorMember.view.Anchor = true
		}
		for _, memberID := range squad.order {
			if _, ok := squad.members[memberID]; !ok {
				return nil, nil, fmt.Errorf("%w: join order references unknown member", ErrBadSnapshot)
			}
		}
		poseIDs := make(map[string]bool, len(record.Poses))
		points := make([]geoPoint, 0, len(record.Poses))
		for _, poseRecord := range record.Poses {
			if poseRecord.MemberID == "" {
				return nil, nil, fmt.Errorf("%w: empty pose member", ErrBadSnapshot)
			}
			if poseIDs[poseRecord.MemberID] {
				return nil, nil, fmt.Errorf("%w: duplicate pose", ErrBadSnapshot)
			}
			poseIDs[poseRecord.MemberID] = true
			member, ok := squad.members[poseRecord.MemberID]
			if !ok {
				return nil, nil, fmt.Errorf("%w: pose for unknown member %s", ErrBadSnapshot, poseRecord.MemberID)
			}
			pose := PoseView{
				SquadID:  record.SquadID,
				MemberID: poseRecord.MemberID,
				X:        poseRecord.X,
				Y:        poseRecord.Y,
				Revision: poseRecord.Revision,
			}
			squad.poses[poseRecord.MemberID] = pose
			points = append(points, geoPoint{x: pose.X, y: pose.Y})
			if member.hasConstraint {
				referenceX, referenceY := poseReferenceLocked(squad, poseRecord.MemberID)
				dx := float64(pose.X - referenceX)
				dy := float64(pose.Y - referenceY)
				distance := math.Hypot(dx, dy)
				if math.Abs(distance-float64(member.constraint.Distance)) > float64(cfg.DistanceSlack)+1e-6 {
					return nil, nil, fmt.Errorf("%w: pose of %s disagrees with constraint distance", ErrBadSnapshot, poseRecord.MemberID)
				}
				angle := math.Atan2(dy, dx) * 180 / math.Pi
				if angle > 180 {
					angle -= 360
				} else if angle < -180 {
					angle += 360
				}
				diff := math.Abs(angle - float64(member.constraint.Angle))
				if diff > 180 {
					diff = 360 - diff
				}
				if diff > float64(cfg.AngleSlack)+1e-6 {
					return nil, nil, fmt.Errorf("%w: pose of %s disagrees with constraint angle", ErrBadSnapshot, poseRecord.MemberID)
				}
			}
		}
		for _, memberID := range squad.poseOrder {
			if _, ok := squad.poses[memberID]; !ok {
				return nil, nil, fmt.Errorf("%w: pose order references missing pose", ErrBadSnapshot)
			}
		}
		if len(points) >= 2 {
			minSq, minI, minJ := closestPairSq(points)
			maxSq, maxI, maxJ := farthestPairSq(points)
			if minSq < minBoundSq || maxSq > maxBoundSq {
				return nil, nil, fmt.Errorf("%w: committed poses violate live spacing bounds", ErrBadSnapshot)
			}
			ids := make([]string, 0, len(record.Poses))
			for _, poseRecord := range record.Poses {
				ids = append(ids, poseRecord.MemberID)
			}
			squad.gapReady = true
			squad.gapMinSq = minSq
			squad.gapMaxSq = maxSq
			if minI >= 0 && minJ >= 0 && minI < len(ids) && minJ < len(ids) {
				squad.minPairA = ids[minI]
				squad.minPairB = ids[minJ]
			}
			if maxI >= 0 && maxJ >= 0 && maxI < len(ids) && maxJ < len(ids) {
				squad.maxPairA = ids[maxI]
				squad.maxPairB = ids[maxJ]
			}
		}
		squad.view.Members = len(squad.members)
		squad.view.Poses = len(squad.poses)
		if len(squad.poses) > 0 {
			posedSquads = append(posedSquads, record.SquadID)
		}
		squads[record.SquadID] = squad
	}
	sort.Strings(posedSquads)
	return squads, posedSquads, nil
}

// poseReferenceLocked returns the origin a committed pose is measured from:
// the anchor member's committed pose when the table has one, otherwise the
// anchor's current position.
func poseReferenceLocked(squad *formationSquad, _ string) (int, int) {
	if squad.anchor != "" {
		if anchorPose, ok := squad.poses[squad.anchor]; ok {
			return anchorPose.X, anchorPose.Y
		}
		if anchorMember, ok := squad.members[squad.anchor]; ok {
			return anchorMember.view.X, anchorMember.view.Y
		}
	}
	return 0, 0
}

// ---- geometry ---------------------------------------------------------------

// polarPoint converts a declared distance/angle pair into integer offsets from
// the anchor origin. Cardinal angles round to exact axis offsets.
func polarPoint(distance, angle int) geoPoint {
	radians := float64(angle) * math.Pi / 180.0
	x := int(math.Round(float64(distance) * math.Cos(radians)))
	y := int(math.Round(float64(distance) * math.Sin(radians)))
	return geoPoint{x: x, y: y}
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// angleGap returns the circular difference between two angles expressed in
// [-180, 180] degrees.
func angleGap(a, b int) int {
	difference := a - b
	if difference < 0 {
		difference = -difference
	}
	if difference > 180 {
		difference = 360 - difference
	}
	return difference
}

func removeString(values []string, target string) []string {
	for i, value := range values {
		if value == target {
			return append(values[:i], values[i+1:]...)
		}
	}
	return values
}

type indexedPoint struct {
	x   int
	y   int
	idx int
}

func squaredDistancePoints(a, b geoPoint) int64 {
	dx := int64(a.x - b.x)
	dy := int64(a.y - b.y)
	return dx*dx + dy*dy
}

func squaredDistanceIndexed(a, b indexedPoint) int64 {
	dx := int64(a.x - b.x)
	dy := int64(a.y - b.y)
	return dx*dx + dy*dy
}

// extremaGapSq returns the minimum and maximum pairwise squared distances and
// the indices of one pair attaining each extreme.
func extremaGapSq(points []geoPoint) (minSq int64, minI int, minJ int, maxSq int64, maxI int, maxJ int) {
	minSq, minI, minJ = closestPairSq(points)
	maxSq, maxI, maxJ = farthestPairSq(points)
	return
}

// closestPairSq finds the closest pair in O(n log n) with divide and conquer.
func closestPairSq(points []geoPoint) (int64, int, int) {
	n := len(points)
	if n < 2 {
		return 0, -1, -1
	}
	sorted := make([]indexedPoint, n)
	for i, point := range points {
		sorted[i] = indexedPoint{x: point.x, y: point.y, idx: i}
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].x != sorted[j].x {
			return sorted[i].x < sorted[j].x
		}
		if sorted[i].y != sorted[j].y {
			return sorted[i].y < sorted[j].y
		}
		return sorted[i].idx < sorted[j].idx
	})
	return closestPairRec(sorted)
}

func closestPairRec(points []indexedPoint) (int64, int, int) {
	n := len(points)
	if n <= 3 {
		best := int64(math.MaxInt64)
		bestI, bestJ := -1, -1
		for i := 0; i < n; i++ {
			for j := i + 1; j < n; j++ {
				distanceSq := squaredDistanceIndexed(points[i], points[j])
				if distanceSq < best {
					best = distanceSq
					bestI = points[i].idx
					bestJ = points[j].idx
				}
			}
		}
		return best, bestI, bestJ
	}
	middle := n / 2
	middleX := points[middle].x
	leftBest, leftI, leftJ := closestPairRec(points[:middle])
	rightBest, rightI, rightJ := closestPairRec(points[middle:])
	best := leftBest
	bestI, bestJ := leftI, leftJ
	if rightBest < best {
		best = rightBest
		bestI, bestJ = rightI, rightJ
	}
	strip := make([]indexedPoint, 0, n)
	for _, point := range points {
		dx := int64(point.x - middleX)
		if dx*dx < best {
			strip = append(strip, point)
		}
	}
	sort.Slice(strip, func(i, j int) bool {
		if strip[i].y != strip[j].y {
			return strip[i].y < strip[j].y
		}
		if strip[i].x != strip[j].x {
			return strip[i].x < strip[j].x
		}
		return strip[i].idx < strip[j].idx
	})
	for i := 0; i < len(strip); i++ {
		for j := i + 1; j < len(strip); j++ {
			dy := int64(strip[j].y - strip[i].y)
			if dy*dy >= best {
				break
			}
			distanceSq := squaredDistanceIndexed(strip[i], strip[j])
			if distanceSq < best {
				best = distanceSq
				bestI = strip[i].idx
				bestJ = strip[j].idx
			}
		}
	}
	return best, bestI, bestJ
}

// farthestPairSq finds the diameter pair via the convex hull and rotating
// calipers in O(n log n).
func farthestPairSq(points []geoPoint) (int64, int, int) {
	n := len(points)
	if n < 2 {
		return 0, -1, -1
	}
	sorted := make([]indexedPoint, n)
	for i, point := range points {
		sorted[i] = indexedPoint{x: point.x, y: point.y, idx: i}
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].x != sorted[j].x {
			return sorted[i].x < sorted[j].x
		}
		if sorted[i].y != sorted[j].y {
			return sorted[i].y < sorted[j].y
		}
		return sorted[i].idx < sorted[j].idx
	})
	cross := func(o, a, b indexedPoint) int64 {
		return int64(a.x-o.x)*int64(b.y-o.y) - int64(a.y-o.y)*int64(b.x-o.x)
	}
	hull := make([]indexedPoint, 0, 2*n)
	for _, point := range sorted {
		for len(hull) >= 2 && cross(hull[len(hull)-2], hull[len(hull)-1], point) <= 0 {
			hull = hull[:len(hull)-1]
		}
		hull = append(hull, point)
	}
	lowerSize := len(hull)
	for i := n - 2; i >= 0; i-- {
		point := sorted[i]
		for len(hull) > lowerSize && cross(hull[len(hull)-2], hull[len(hull)-1], point) <= 0 {
			hull = hull[:len(hull)-1]
		}
		hull = append(hull, point)
	}
	if len(hull) > 1 {
		hull = hull[:len(hull)-1]
	}
	h := len(hull)
	if h == 0 {
		return 0, sorted[0].idx, sorted[0].idx
	}
	if h == 1 {
		return 0, hull[0].idx, hull[0].idx
	}
	best := int64(-1)
	bestI, bestJ := hull[0].idx, hull[1].idx
	j := 1
	for i := 0; i < h; i++ {
		nextI := (i + 1) % h
		for {
			nextJ := (j + 1) % h
			if nextJ == i {
				break
			}
			currentArea := cross(hull[i], hull[nextI], hull[j])
			nextArea := cross(hull[i], hull[nextI], hull[nextJ])
			if nextArea > currentArea {
				j = nextJ
			} else {
				break
			}
		}
		candidates := []int{j, (j + 1) % h}
		for _, k := range candidates {
			distanceSq := squaredDistanceIndexed(hull[i], hull[k])
			if distanceSq > best {
				best = distanceSq
				bestI = hull[i].idx
				bestJ = hull[k].idx
			}
			distanceSq = squaredDistanceIndexed(hull[nextI], hull[k])
			if distanceSq > best {
				best = distanceSq
				bestI = hull[nextI].idx
				bestJ = hull[k].idx
			}
		}
	}
	return best, bestI, bestJ
}
