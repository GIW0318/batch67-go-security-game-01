package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-formation-pose-constraint"
)

func testFormationConfig() impl.FormationConfig {
	return impl.FormationConfig{
		MaxSquads:     8,
		MaxMembers:    8,
		MinSpacing:    4,
		MaxSpacing:    40,
		DistanceSlack: 3,
		AngleSlack:    3,
		SweepBudget:   4,
	}
}

func newFormationSolver(t *testing.T, cfg impl.FormationConfig) *impl.FormationPoseSolver {
	t.Helper()
	return impl.NewFormationPoseSolver(cfg)
}

func createFormationSquad(t *testing.T, solver *impl.FormationPoseSolver, squadID string, capacity int) impl.SquadView {
	t.Helper()
	view, err := solver.CreateSquad(squadID, capacity)
	if err != nil {
		t.Fatalf("CreateSquad(%s, %d): %v", squadID, capacity, err)
	}
	return view
}

func joinFormationMember(t *testing.T, solver *impl.FormationPoseSolver, squadID, memberID string, x, y int) impl.MemberView {
	t.Helper()
	view, err := solver.Join(squadID, memberID, x, y)
	if err != nil {
		t.Fatalf("Join(%s, %s, %d, %d): %v", squadID, memberID, x, y, err)
	}
	return view
}

func anchorFormationMember(t *testing.T, solver *impl.FormationPoseSolver, squadID, memberID string) impl.MemberView {
	t.Helper()
	view, err := solver.SetAnchor(squadID, memberID)
	if err != nil {
		t.Fatalf("SetAnchor(%s, %s): %v", squadID, memberID, err)
	}
	return view
}

func declareFormationPose(t *testing.T, solver *impl.FormationPoseSolver, squadID, memberID string, distance, angle int) impl.ConstraintView {
	t.Helper()
	view, err := solver.Declare(squadID, memberID, distance, angle)
	if err != nil {
		t.Fatalf("Declare(%s, %s, %d, %d): %v", squadID, memberID, distance, angle, err)
	}
	return view
}

func defineFormationShape(t *testing.T, solver *impl.FormationPoseSolver, shapeID string, slots ...impl.ShapeSlot) impl.ShapeView {
	t.Helper()
	view, err := solver.DefineShape(impl.ShapeDef{ShapeID: shapeID, Slots: slots})
	if err != nil {
		t.Fatalf("DefineShape(%s, %d slots): %v", shapeID, len(slots), err)
	}
	return view
}

func beginFormationDraft(t *testing.T, solver *impl.FormationPoseSolver, squadID, shapeID string) impl.DraftView {
	t.Helper()
	draft, err := solver.BeginFormation(squadID, shapeID)
	if err != nil {
		t.Fatalf("BeginFormation(%s, %s): %v", squadID, shapeID, err)
	}
	return draft
}

func validateFormationDraft(t *testing.T, solver *impl.FormationPoseSolver, draft impl.DraftView) impl.FeasibilityReport {
	t.Helper()
	report, err := solver.Validate(draft)
	if err != nil {
		t.Fatalf("Validate(%s): %v", draft.DraftID, err)
	}
	return report
}

func commitFormationDraft(t *testing.T, solver *impl.FormationPoseSolver, draft impl.DraftView) impl.CommitReceipt {
	t.Helper()
	receipt, err := solver.CommitFormation(draft)
	if err != nil {
		t.Fatalf("CommitFormation(%s): %v", draft.DraftID, err)
	}
	return receipt
}

func lookupFormationSquad(t *testing.T, solver *impl.FormationPoseSolver, squadID string) impl.SquadView {
	t.Helper()
	view, ok, err := solver.Squad(squadID)
	if err != nil {
		t.Fatalf("Squad(%s): %v", squadID, err)
	}
	if !ok {
		t.Fatalf("Squad(%s) is not registered", squadID)
	}
	return view
}

func formationStats(t *testing.T, solver *impl.FormationPoseSolver) impl.FormationStats {
	t.Helper()
	stats, err := solver.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	return stats
}

func TestNewFormationSolverStartsEmpty(t *testing.T) {
	cfg := testFormationConfig()
	solver := newFormationSolver(t, cfg)
	got, err := solver.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	generation, err := solver.Generation()
	if err != nil {
		t.Fatalf("Generation(): %v", err)
	}
	if generation != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh solver", generation)
	}
	revision, err := solver.Revision()
	if err != nil {
		t.Fatalf("Revision(): %v", err)
	}
	if revision != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh solver", revision)
	}
	stats := formationStats(t, solver)
	if stats.Squads != 0 || stats.Members != 0 || stats.Constraints != 0 || stats.Poses != 0 || stats.Commits != 0 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty solver at generation 1", stats)
	}
	squads, err := solver.Squads()
	if err != nil {
		t.Fatalf("Squads(): %v", err)
	}
	if len(squads) != 0 {
		t.Fatalf("Squads() = %+v, want no squads", squads)
	}
	shapes, err := solver.Shapes()
	if err != nil {
		t.Fatalf("Shapes(): %v", err)
	}
	if len(shapes) != 0 {
		t.Fatalf("Shapes() = %+v, want no shapes", shapes)
	}
	if _, ok, err := solver.Squad("squad-a"); err != nil || ok {
		t.Fatalf("Squad(squad-a) = %v/%v, want an unregistered squad", ok, err)
	}
	if _, ok, err := solver.Shape("wedge"); err != nil || ok {
		t.Fatalf("Shape(wedge) = %v/%v, want an unregistered shape", ok, err)
	}
	if _, err := solver.Poses("squad-a"); !errors.Is(err, impl.ErrSquadUnknown) {
		t.Fatalf("Poses on an unknown squad = %v, want ErrSquadUnknown", err)
	}
	if _, err := solver.Anchor("squad-a"); !errors.Is(err, impl.ErrSquadUnknown) {
		t.Fatalf("Anchor on an unknown squad = %v, want ErrSquadUnknown", err)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	cfg := testFormationConfig()
	solver := newFormationSolver(t, cfg)
	wider := cfg
	wider.MaxSquads = 12
	wider.MaxMembers = 12
	if err := solver.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	got, err := solver.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	generation, err := solver.Generation()
	if err != nil {
		t.Fatalf("Generation(): %v", err)
	}
	if generation != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", generation)
	}
	tighter := wider
	tighter.MinSpacing = 6
	tighter.MaxSpacing = 60
	if err := solver.Configure(tighter); err != nil {
		t.Fatalf("Configure tighter spacing: %v", err)
	}
	if got, err := solver.Config(); err != nil || got != tighter {
		t.Fatalf("Config() = %+v, %v, want %+v", got, err, tighter)
	}
	if generation, err := solver.Generation(); err != nil || generation != 3 {
		t.Fatalf("Generation() = %d, %v, want 3", generation, err)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testFormationConfig()
	solver := newFormationSolver(t, cfg)
	cases := []struct {
		name string
		cfg  impl.FormationConfig
	}{
		{"zero squads", impl.FormationConfig{MaxSquads: 0, MaxMembers: 4, MinSpacing: 4, MaxSpacing: 40, DistanceSlack: 1, AngleSlack: 1, SweepBudget: 2}},
		{"negative members", impl.FormationConfig{MaxSquads: 2, MaxMembers: -1, MinSpacing: 4, MaxSpacing: 40, DistanceSlack: 1, AngleSlack: 1, SweepBudget: 2}},
		{"one member", impl.FormationConfig{MaxSquads: 2, MaxMembers: 1, MinSpacing: 4, MaxSpacing: 40, DistanceSlack: 1, AngleSlack: 1, SweepBudget: 2}},
		{"zero min spacing", impl.FormationConfig{MaxSquads: 2, MaxMembers: 4, MinSpacing: 0, MaxSpacing: 40, DistanceSlack: 1, AngleSlack: 1, SweepBudget: 2}},
		{"reversed spacing", impl.FormationConfig{MaxSquads: 2, MaxMembers: 4, MinSpacing: 40, MaxSpacing: 20, DistanceSlack: 1, AngleSlack: 1, SweepBudget: 2}},
		{"equal spacing", impl.FormationConfig{MaxSquads: 2, MaxMembers: 4, MinSpacing: 8, MaxSpacing: 8, DistanceSlack: 1, AngleSlack: 1, SweepBudget: 2}},
		{"negative distance slack", impl.FormationConfig{MaxSquads: 2, MaxMembers: 4, MinSpacing: 4, MaxSpacing: 40, DistanceSlack: -1, AngleSlack: 1, SweepBudget: 2}},
		{"negative angle slack", impl.FormationConfig{MaxSquads: 2, MaxMembers: 4, MinSpacing: 4, MaxSpacing: 40, DistanceSlack: 1, AngleSlack: -1, SweepBudget: 2}},
		{"zero sweep budget", impl.FormationConfig{MaxSquads: 2, MaxMembers: 4, MinSpacing: 4, MaxSpacing: 40, DistanceSlack: 1, AngleSlack: 1, SweepBudget: 0}},
	}
	for _, testCase := range cases {
		if err := solver.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	got, err := solver.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if generation, err := solver.Generation(); err != nil || generation != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, %v, want 1", generation, err)
	}
	wider := cfg
	wider.MaxSquads = 10
	if err := solver.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if generation, err := solver.Generation(); err != nil || generation != 2 {
		t.Fatalf("Generation() = %d, %v, want 2 after one accepted configuration", generation, err)
	}
}

func TestCreateSquadAndJoinMembers(t *testing.T) {
	solver := newFormationSolver(t, testFormationConfig())
	squad := createFormationSquad(t, solver, "squad-a", 3)
	if squad.SquadID != "squad-a" || squad.Members != 0 || squad.Capacity != 3 || squad.Anchor != "" || squad.Poses != 0 || squad.Revision != 0 {
		t.Fatalf("CreateSquad = %+v, want an empty three member squad", squad)
	}
	if got := lookupFormationSquad(t, solver, "squad-a"); got.Capacity != 3 || got.Members != 0 {
		t.Fatalf("Squad(squad-a) = %+v, want the created squad", got)
	}
	squads, err := solver.Squads()
	if err != nil {
		t.Fatalf("Squads(): %v", err)
	}
	if len(squads) != 1 || squads[0].SquadID != "squad-a" {
		t.Fatalf("Squads() = %+v, want squad-a only", squads)
	}
	first := joinFormationMember(t, solver, "squad-a", "member-a", 10, 10)
	if first.MemberID != "member-a" || first.X != 10 || first.Y != 10 || first.Anchor {
		t.Fatalf("Join = %+v, want member-a at 10,10 without an anchor", first)
	}
	joinFormationMember(t, solver, "squad-a", "member-b", 20, 10)
	if _, err := solver.Join("squad-a", "member-b", 30, 10); !errors.Is(err, impl.ErrMemberExists) {
		t.Fatalf("duplicate Join = %v, want ErrMemberExists", err)
	}
	members, err := solver.Members("squad-a")
	if err != nil {
		t.Fatalf("Members(squad-a): %v", err)
	}
	if len(members) != 2 {
		t.Fatalf("Members(squad-a) = %+v, want two members", members)
	}
	seen := map[string]int{}
	for _, member := range members {
		seen[member.MemberID] = member.X
	}
	if seen["member-a"] != 10 || seen["member-b"] != 20 {
		t.Fatalf("Members(squad-a) = %+v, want member-a at 10 and member-b at 20", members)
	}
	if member, ok, err := solver.Member("squad-a", "member-a"); err != nil || !ok || member.X != 10 {
		t.Fatalf("Member(member-a) = %+v/%v/%v, want X 10", member, ok, err)
	}
	if _, ok, err := solver.Member("squad-a", "member-x"); err != nil || ok {
		t.Fatalf("Member(member-x) = %v/%v, want an unknown member", ok, err)
	}
	moved, err := solver.Move("squad-a", "member-b", 30, 12)
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	if moved.X != 30 || moved.Y != 12 {
		t.Fatalf("Move = %+v, want 30,12", moved)
	}
	joinFormationMember(t, solver, "squad-a", "member-c", 30, 20)
	if _, err := solver.Join("squad-a", "member-d", 40, 20); !errors.Is(err, impl.ErrMemberLimit) {
		t.Fatalf("Join beyond the squad capacity = %v, want ErrMemberLimit", err)
	}
	if got := lookupFormationSquad(t, solver, "squad-a"); got.Members != 3 {
		t.Fatalf("Squad(squad-a) = %+v, want three members", got)
	}
	stats := formationStats(t, solver)
	if stats.Squads != 1 || stats.Members != 3 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one squad and two rejections", stats)
	}
}

func TestDeclareConstraintsAndShapes(t *testing.T) {
	solver := newFormationSolver(t, testFormationConfig())
	createFormationSquad(t, solver, "squad-a", 4)
	joinFormationMember(t, solver, "squad-a", "member-a", 10, 10)
	joinFormationMember(t, solver, "squad-a", "member-b", 20, 10)
	joinFormationMember(t, solver, "squad-a", "member-c", 20, 20)
	anchorFormationMember(t, solver, "squad-a", "member-a")
	anchor := declareFormationPose(t, solver, "squad-a", "member-a", 0, 0)
	if anchor.Distance != 0 || anchor.Angle != 0 || anchor.MemberID != "member-a" {
		t.Fatalf("Declare(anchor) = %+v, want the zero pose", anchor)
	}
	second := declareFormationPose(t, solver, "squad-a", "member-b", 6, 0)
	if second.Distance != 6 || second.Angle != 0 {
		t.Fatalf("Declare(member-b) = %+v, want 6 at 0 degrees", second)
	}
	declareFormationPose(t, solver, "squad-a", "member-c", 6, 90)
	constraint, ok, err := solver.Constraint("squad-a", "member-b")
	if err != nil {
		t.Fatalf("Constraint(member-b): %v", err)
	}
	if !ok || constraint.Distance != 6 || constraint.Angle != 0 {
		t.Fatalf("Constraint(member-b) = %+v/%v, want 6 at 0 degrees", constraint, ok)
	}
	if _, ok, err := solver.Constraint("squad-a", "member-a"); err != nil || !ok {
		t.Fatalf("Constraint(member-a) = %v/%v, want the declared anchor constraint", ok, err)
	}
	shape := defineFormationShape(t, solver, "wedge",
		impl.ShapeSlot{Distance: 0, Angle: 0},
		impl.ShapeSlot{Distance: 6, Angle: 0},
		impl.ShapeSlot{Distance: 6, Angle: 90},
	)
	if shape.ShapeID != "wedge" || shape.Slots != 3 || shape.Span != 6 {
		t.Fatalf("DefineShape = %+v, want a three slot wedge with span 6", shape)
	}
	stored, ok, err := solver.Shape("wedge")
	if err != nil {
		t.Fatalf("Shape(wedge): %v", err)
	}
	if !ok || stored.Slots != 3 || stored.Span != 6 {
		t.Fatalf("Shape(wedge) = %+v/%v, want three slots", stored, ok)
	}
	shapes, err := solver.Shapes()
	if err != nil {
		t.Fatalf("Shapes(): %v", err)
	}
	if len(shapes) != 1 || shapes[0].ShapeID != "wedge" {
		t.Fatalf("Shapes() = %+v, want wedge only", shapes)
	}
	if err := solver.ClearConstraint("squad-a", "member-c"); err != nil {
		t.Fatalf("ClearConstraint(member-c): %v", err)
	}
	if _, ok, err := solver.Constraint("squad-a", "member-c"); err != nil || ok {
		t.Fatalf("Constraint(member-c) after clearing = %v/%v, want no constraint", ok, err)
	}
	if err := solver.ClearConstraint("squad-a", "member-c"); !errors.Is(err, impl.ErrConstraintMissing) {
		t.Fatalf("repeated ClearConstraint = %v, want ErrConstraintMissing", err)
	}
	stats := formationStats(t, solver)
	if stats.Members != 3 || stats.Constraints != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three members, two constraints and one rejection", stats)
	}
}

func TestBeginValidateCommitFormation(t *testing.T) {
	cfg := testFormationConfig()
	solver := newFormationSolver(t, cfg)
	createFormationSquad(t, solver, "squad-a", 4)
	joinFormationMember(t, solver, "squad-a", "member-a", 10, 10)
	joinFormationMember(t, solver, "squad-a", "member-b", 20, 10)
	joinFormationMember(t, solver, "squad-a", "member-c", 20, 20)
	anchorFormationMember(t, solver, "squad-a", "member-a")
	declareFormationPose(t, solver, "squad-a", "member-a", 0, 0)
	declareFormationPose(t, solver, "squad-a", "member-b", 6, 0)
	declareFormationPose(t, solver, "squad-a", "member-c", 6, 90)
	defineFormationShape(t, solver, "wedge",
		impl.ShapeSlot{Distance: 0, Angle: 0},
		impl.ShapeSlot{Distance: 6, Angle: 0},
		impl.ShapeSlot{Distance: 6, Angle: 90},
	)
	draft := beginFormationDraft(t, solver, "squad-a", "wedge")
	if draft.SquadID != "squad-a" || draft.ShapeID != "wedge" || draft.Members != 3 || draft.DraftID == "" || draft.Generation != 1 {
		t.Fatalf("BeginFormation = %+v, want a three member draft at generation 1", draft)
	}
	report := validateFormationDraft(t, solver, draft)
	if !report.Feasible || report.Violations != 0 || report.Members != 3 || report.DraftID != draft.DraftID {
		t.Fatalf("Validate = %+v, want a feasible three member draft", report)
	}
	if report.MinGap < cfg.MinSpacing || report.MaxGap > cfg.MaxSpacing {
		t.Fatalf("Validate gaps = %d..%d, want them inside %d..%d", report.MinGap, report.MaxGap, cfg.MinSpacing, cfg.MaxSpacing)
	}
	if got := lookupFormationSquad(t, solver, "squad-a"); got.Poses != 0 {
		t.Fatalf("Squad(squad-a) after validation = %+v, want no committed poses before the commit", got)
	}
	receipt := commitFormationDraft(t, solver, draft)
	if receipt.SquadID != "squad-a" || receipt.ShapeID != "wedge" || receipt.Members != 3 || receipt.DraftID != draft.DraftID {
		t.Fatalf("CommitFormation = %+v, want a three member receipt", receipt)
	}
	if receipt.Revision != 1 || receipt.Generation != 2 {
		t.Fatalf("CommitFormation = %+v, want revision 1 at generation 2", receipt)
	}
	poses, err := solver.Poses("squad-a")
	if err != nil {
		t.Fatalf("Poses(squad-a): %v", err)
	}
	if len(poses) != 3 {
		t.Fatalf("Poses(squad-a) = %+v, want three committed poses", poses)
	}
	byMember := map[string]impl.PoseView{}
	for _, pose := range poses {
		byMember[pose.MemberID] = pose
	}
	if got := byMember["member-a"]; got.X != 10 || got.Y != 10 || got.Revision != receipt.Revision {
		t.Fatalf("Pose(member-a) = %+v, want the anchor at 10,10 and revision 1", got)
	}
	for _, memberID := range []string{"member-a", "member-b", "member-c"} {
		if _, ok := byMember[memberID]; !ok {
			t.Fatalf("Poses(squad-a) = %+v, want member %s", poses, memberID)
		}
	}
	pose, ok, err := solver.Pose("squad-a", "member-b")
	if err != nil {
		t.Fatalf("Pose(member-b): %v", err)
	}
	if !ok || pose.X != byMember["member-b"].X || pose.Y != byMember["member-b"].Y {
		t.Fatalf("Pose(member-b) = %+v/%v, want the committed pose", pose, ok)
	}
	squad := lookupFormationSquad(t, solver, "squad-a")
	if squad.Poses != 3 || squad.Anchor != "member-a" {
		t.Fatalf("Squad(squad-a) = %+v, want the committed poses and the anchor", squad)
	}
	stats := formationStats(t, solver)
	if stats.Squads != 1 || stats.Members != 3 || stats.Constraints != 3 || stats.Poses != 3 || stats.Commits != 1 || stats.Revision != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one commit over three members", stats)
	}
	second := beginFormationDraft(t, solver, "squad-a", "wedge")
	secondReport := validateFormationDraft(t, solver, second)
	if !secondReport.Feasible {
		t.Fatalf("second Validate = %+v, want a feasible draft", secondReport)
	}
	secondReceipt := commitFormationDraft(t, solver, second)
	if secondReceipt.Revision != 2 || secondReceipt.Generation != 3 {
		t.Fatalf("second CommitFormation = %+v, want revision 2 at generation 3", secondReceipt)
	}
}

func TestLeaveAndMoveUpdateSquadState(t *testing.T) {
	solver := newFormationSolver(t, testFormationConfig())
	createFormationSquad(t, solver, "squad-a", 4)
	joinFormationMember(t, solver, "squad-a", "member-a", 10, 10)
	joinFormationMember(t, solver, "squad-a", "member-b", 20, 10)
	joinFormationMember(t, solver, "squad-a", "member-c", 20, 20)
	anchorFormationMember(t, solver, "squad-a", "member-a")
	declareFormationPose(t, solver, "squad-a", "member-a", 0, 0)
	declareFormationPose(t, solver, "squad-a", "member-b", 6, 0)
	declareFormationPose(t, solver, "squad-a", "member-c", 6, 90)
	defineFormationShape(t, solver, "wedge",
		impl.ShapeSlot{Distance: 0, Angle: 0},
		impl.ShapeSlot{Distance: 6, Angle: 0},
		impl.ShapeSlot{Distance: 6, Angle: 90},
	)
	draft := beginFormationDraft(t, solver, "squad-a", "wedge")
	validateFormationDraft(t, solver, draft)
	commitFormationDraft(t, solver, draft)

	moved, err := solver.Move("squad-a", "member-b", 40, 40)
	if err != nil {
		t.Fatalf("Move(member-b): %v", err)
	}
	if moved.X != 40 || moved.Y != 40 {
		t.Fatalf("Move(member-b) = %+v, want 40,40", moved)
	}
	poses, err := solver.Poses("squad-a")
	if err != nil {
		t.Fatalf("Poses after Move: %v", err)
	}
	if len(poses) != 3 {
		t.Fatalf("Poses after Move = %+v, want the committed poses untouched", poses)
	}
	left, err := solver.Leave("squad-a", "member-c")
	if err != nil {
		t.Fatalf("Leave(member-c): %v", err)
	}
	if left.MemberID != "member-c" {
		t.Fatalf("Leave(member-c) = %+v, want the removed member", left)
	}
	if _, ok, err := solver.Member("squad-a", "member-c"); err != nil || ok {
		t.Fatalf("Member(member-c) after Leave = %v/%v, want it gone", ok, err)
	}
	if _, ok, err := solver.Pose("squad-a", "member-c"); err != nil || ok {
		t.Fatalf("Pose(member-c) after Leave = %v/%v, want it gone", ok, err)
	}
	if got := lookupFormationSquad(t, solver, "squad-a"); got.Members != 2 || got.Poses != 2 {
		t.Fatalf("Squad(squad-a) = %+v, want two members and two poses", got)
	}
	anchorFormationMember(t, solver, "squad-a", "member-b")
	anchor, err := solver.Anchor("squad-a")
	if err != nil {
		t.Fatalf("Anchor: %v", err)
	}
	if anchor != "member-b" {
		t.Fatalf("Anchor() = %q, want member-b", anchor)
	}
	if _, err := solver.Leave("squad-a", "member-b"); err != nil {
		t.Fatalf("Leave(anchor): %v", err)
	}
	anchor, err = solver.Anchor("squad-a")
	if err != nil {
		t.Fatalf("Anchor(): %v", err)
	}
	if anchor != "" {
		t.Fatalf("Anchor() after the anchor left = %q, want an empty anchor", anchor)
	}
	if _, err := solver.BeginFormation("squad-a", "wedge"); !errors.Is(err, impl.ErrAnchorMissing) {
		t.Fatalf("BeginFormation without an anchor = %v, want ErrAnchorMissing", err)
	}
	if got := formationStats(t, solver); got.Leaves != 2 || got.Members != 1 {
		t.Fatalf("Stats() = %+v, want two leaves and one remaining member", got)
	}
}

func TestRejectInvalidSquadAndMemberInputs(t *testing.T) {
	cfg := testFormationConfig()
	solver := newFormationSolver(t, cfg)
	if _, err := solver.CreateSquad("", 3); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreateSquad with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := solver.CreateSquad("squad-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreateSquad with zero capacity = %v, want ErrInvalidArgument", err)
	}
	if _, err := solver.CreateSquad("squad-a", cfg.MaxMembers+1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CreateSquad beyond MaxMembers = %v, want ErrInvalidArgument", err)
	}
	createFormationSquad(t, solver, "squad-a", 2)
	if _, err := solver.CreateSquad("squad-a", 2); !errors.Is(err, impl.ErrSquadExists) {
		t.Fatalf("duplicate CreateSquad = %v, want ErrSquadExists", err)
	}
	createFormationSquad(t, solver, "squad-b", 2)
	if _, ok, err := solver.Squad("squad-x"); err != nil || ok {
		t.Fatalf("Squad(squad-x) = %v/%v, want an unknown squad", ok, err)
	}
	if _, err := solver.Join("squad-x", "member-a", 0, 0); !errors.Is(err, impl.ErrSquadUnknown) {
		t.Fatalf("Join on an unknown squad = %v, want ErrSquadUnknown", err)
	}
	if _, err := solver.Join("squad-a", "", 0, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Join with an empty member = %v, want ErrInvalidArgument", err)
	}
	if _, err := solver.Join("squad-a", "member-a", -1, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Join with a negative position = %v, want ErrInvalidArgument", err)
	}
	joinFormationMember(t, solver, "squad-a", "member-a", 0, 0)
	if _, err := solver.Join("squad-a", "member-a", 1, 1); !errors.Is(err, impl.ErrMemberExists) {
		t.Fatalf("duplicate Join = %v, want ErrMemberExists", err)
	}
	joinFormationMember(t, solver, "squad-a", "member-b", 4, 0)
	if _, err := solver.Join("squad-a", "member-c", 8, 0); !errors.Is(err, impl.ErrMemberLimit) {
		t.Fatalf("Join beyond the squad capacity = %v, want ErrMemberLimit", err)
	}
	if _, err := solver.Leave("squad-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Leave with an empty member = %v, want ErrInvalidArgument", err)
	}
	if _, err := solver.Leave("squad-a", "member-x"); !errors.Is(err, impl.ErrMemberUnknown) {
		t.Fatalf("Leave an unknown member = %v, want ErrMemberUnknown", err)
	}
	if _, err := solver.Move("squad-a", "member-x", 1, 1); !errors.Is(err, impl.ErrMemberUnknown) {
		t.Fatalf("Move an unknown member = %v, want ErrMemberUnknown", err)
	}
	if _, err := solver.Move("squad-a", "member-a", -1, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Move to a negative position = %v, want ErrInvalidArgument", err)
	}
	if _, err := solver.SetAnchor("squad-a", "member-x"); !errors.Is(err, impl.ErrMemberUnknown) {
		t.Fatalf("SetAnchor on an unknown member = %v, want ErrMemberUnknown", err)
	}
	if _, err := solver.SetAnchor("squad-x", "member-a"); !errors.Is(err, impl.ErrSquadUnknown) {
		t.Fatalf("SetAnchor on an unknown squad = %v, want ErrSquadUnknown", err)
	}
	if _, err := solver.Anchor("squad-x"); !errors.Is(err, impl.ErrSquadUnknown) {
		t.Fatalf("Anchor on an unknown squad = %v, want ErrSquadUnknown", err)
	}
	if stats := formationStats(t, solver); stats.Rejected < 10 {
		t.Fatalf("Stats() = %+v, want every rejected operation counted", stats)
	}
	if got := lookupFormationSquad(t, solver, "squad-a"); got.Members != 2 || got.Anchor != "" {
		t.Fatalf("Squad(squad-a) after the rejections = %+v, want two members and no anchor", got)
	}
}

func TestRejectInvalidConstraintsAndShapes(t *testing.T) {
	solver := newFormationSolver(t, testFormationConfig())
	createFormationSquad(t, solver, "squad-a", 3)
	joinFormationMember(t, solver, "squad-a", "member-a", 10, 10)
	joinFormationMember(t, solver, "squad-a", "member-b", 20, 10)
	if _, err := solver.Declare("squad-a", "member-a", 0, 0); !errors.Is(err, impl.ErrAnchorMissing) {
		t.Fatalf("Declare without an anchor = %v, want ErrAnchorMissing", err)
	}
	anchorFormationMember(t, solver, "squad-a", "member-a")
	if _, err := solver.Declare("squad-a", "member-x", 4, 0); !errors.Is(err, impl.ErrMemberUnknown) {
		t.Fatalf("Declare on an unknown member = %v, want ErrMemberUnknown", err)
	}
	if _, err := solver.Declare("squad-a", "member-a", -1, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Declare with a negative distance = %v, want ErrInvalidArgument", err)
	}
	if _, err := solver.Declare("squad-a", "member-a", 41, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Declare beyond MaxSpacing = %v, want ErrInvalidArgument", err)
	}
	if _, err := solver.Declare("squad-a", "member-a", 4, 181); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Declare beyond one hundred eighty degrees = %v, want ErrInvalidArgument", err)
	}
	if _, err := solver.Declare("squad-a", "member-a", 4, -181); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Declare below minus one hundred eighty degrees = %v, want ErrInvalidArgument", err)
	}
	declareFormationPose(t, solver, "squad-a", "member-b", 6, 0)
	if _, err := solver.DefineShape(impl.ShapeDef{ShapeID: ""}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("DefineShape with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := solver.DefineShape(impl.ShapeDef{ShapeID: "wedge", Slots: []impl.ShapeSlot{{Distance: 4}}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("DefineShape with one slot = %v, want ErrInvalidArgument", err)
	}
	if _, err := solver.DefineShape(impl.ShapeDef{ShapeID: "wedge", Slots: []impl.ShapeSlot{{Distance: -1}, {Distance: 4}}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("DefineShape with a negative slot distance = %v, want ErrInvalidArgument", err)
	}
	if _, err := solver.DefineShape(impl.ShapeDef{ShapeID: "wedge", Slots: []impl.ShapeSlot{{Distance: 4, Angle: 181}, {Distance: 4}}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("DefineShape with an out of range slot angle = %v, want ErrInvalidArgument", err)
	}
	defineFormationShape(t, solver, "wedge", impl.ShapeSlot{Distance: 0, Angle: 0}, impl.ShapeSlot{Distance: 6, Angle: 0})
	if _, err := solver.DefineShape(impl.ShapeDef{ShapeID: "wedge", Slots: []impl.ShapeSlot{{Distance: 0}, {Distance: 6}}}); !errors.Is(err, impl.ErrShapeExists) {
		t.Fatalf("duplicate DefineShape = %v, want ErrShapeExists", err)
	}
	if _, ok, err := solver.Shape("line"); err != nil || ok {
		t.Fatalf("Shape(line) = %v/%v, want an unknown shape", ok, err)
	}
	shapes, err := solver.Shapes()
	if err != nil {
		t.Fatalf("Shapes(): %v", err)
	}
	if len(shapes) != 1 || shapes[0].ShapeID != "wedge" {
		t.Fatalf("Shapes() = %+v, want wedge only", shapes)
	}
	if _, err := solver.BeginFormation("squad-x", "wedge"); !errors.Is(err, impl.ErrSquadUnknown) {
		t.Fatalf("BeginFormation on an unknown squad = %v, want ErrSquadUnknown", err)
	}
	if _, err := solver.BeginFormation("squad-a", "line"); !errors.Is(err, impl.ErrShapeUnknown) {
		t.Fatalf("BeginFormation with an unknown shape = %v, want ErrShapeUnknown", err)
	}
	if stats := formationStats(t, solver); stats.Rejected < 9 || stats.Constraints != 1 {
		t.Fatalf("Stats() = %+v, want the rejected declarations and shapes counted", stats)
	}
}

func TestRejectUnknownDrafts(t *testing.T) {
	solver := newFormationSolver(t, testFormationConfig())
	createFormationSquad(t, solver, "squad-a", 3)
	joinFormationMember(t, solver, "squad-a", "member-a", 10, 10)
	joinFormationMember(t, solver, "squad-a", "member-b", 20, 10)
	anchorFormationMember(t, solver, "squad-a", "member-a")
	declareFormationPose(t, solver, "squad-a", "member-a", 0, 0)
	declareFormationPose(t, solver, "squad-a", "member-b", 6, 0)
	defineFormationShape(t, solver, "wedge", impl.ShapeSlot{Distance: 0, Angle: 0}, impl.ShapeSlot{Distance: 6, Angle: 0})
	unknown := impl.DraftView{DraftID: "draft-x", SquadID: "squad-a", ShapeID: "wedge"}
	if _, err := solver.Validate(unknown); !errors.Is(err, impl.ErrDraftUnknown) {
		t.Fatalf("Validate on an unknown draft = %v, want ErrDraftUnknown", err)
	}
	if _, err := solver.CommitFormation(unknown); !errors.Is(err, impl.ErrDraftUnknown) {
		t.Fatalf("CommitFormation on an unknown draft = %v, want ErrDraftUnknown", err)
	}
	if err := solver.AbortFormation(unknown); !errors.Is(err, impl.ErrDraftUnknown) {
		t.Fatalf("AbortFormation on an unknown draft = %v, want ErrDraftUnknown", err)
	}
	draft := beginFormationDraft(t, solver, "squad-a", "wedge")
	if _, err := solver.CommitFormation(draft); !errors.Is(err, impl.ErrDraftUnvalidated) {
		t.Fatalf("CommitFormation before Validate = %v, want ErrDraftUnvalidated", err)
	}
	validateFormationDraft(t, solver, draft)
	if err := solver.AbortFormation(draft); err != nil {
		t.Fatalf("AbortFormation: %v", err)
	}
	if _, err := solver.CommitFormation(draft); !errors.Is(err, impl.ErrDraftUnknown) {
		t.Fatalf("CommitFormation after AbortFormation = %v, want ErrDraftUnknown", err)
	}
	second := beginFormationDraft(t, solver, "squad-a", "wedge")
	validateFormationDraft(t, solver, second)
	commitFormationDraft(t, solver, second)
	if _, err := solver.CommitFormation(second); !errors.Is(err, impl.ErrDraftCommitted) {
		t.Fatalf("repeated CommitFormation = %v, want ErrDraftCommitted", err)
	}
	if err := solver.AbortFormation(second); !errors.Is(err, impl.ErrDraftCommitted) {
		t.Fatalf("AbortFormation on a committed draft = %v, want ErrDraftCommitted", err)
	}
	if stats := formationStats(t, solver); stats.Commits != 1 || stats.Rejected < 6 {
		t.Fatalf("Stats() = %+v, want one commit and the rejected drafts counted", stats)
	}
}

func TestSquadAndMemberCapacity(t *testing.T) {
	cfg := testFormationConfig()
	cfg.MaxSquads = 2
	cfg.MaxMembers = 3
	solver := newFormationSolver(t, cfg)
	createFormationSquad(t, solver, "squad-a", 3)
	full := createFormationSquad(t, solver, "squad-b", 2)
	if full.Capacity != 2 {
		t.Fatalf("CreateSquad(squad-b) = %+v, want capacity 2", full)
	}
	if _, err := solver.CreateSquad("squad-c", 2); !errors.Is(err, impl.ErrSquadLimit) {
		t.Fatalf("CreateSquad beyond MaxSquads = %v, want ErrSquadLimit", err)
	}
	for _, memberID := range []string{"member-a", "member-b", "member-c"} {
		joinFormationMember(t, solver, "squad-a", memberID, 10, 10)
	}
	if _, err := solver.Join("squad-a", "member-d", 10, 10); !errors.Is(err, impl.ErrMemberLimit) {
		t.Fatalf("Join beyond the squad capacity = %v, want ErrMemberLimit", err)
	}
	joinFormationMember(t, solver, "squad-b", "member-a", 20, 10)
	joinFormationMember(t, solver, "squad-b", "member-b", 20, 20)
	if _, err := solver.Join("squad-b", "member-c", 20, 30); !errors.Is(err, impl.ErrMemberLimit) {
		t.Fatalf("Join beyond the second squad capacity = %v, want ErrMemberLimit", err)
	}
	stats := formationStats(t, solver)
	if stats.Squads != 2 || stats.Members != 5 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two squads, five members and two rejections", stats)
	}
	if got := lookupFormationSquad(t, solver, "squad-a"); got.Members != 3 {
		t.Fatalf("Squad(squad-a) = %+v, want three members", got)
	}
	if got := lookupFormationSquad(t, solver, "squad-b"); got.Members != 2 {
		t.Fatalf("Squad(squad-b) = %+v, want two members", got)
	}
}

func TestSweepRespectsBudget(t *testing.T) {
	cfg := testFormationConfig()
	cfg.SweepBudget = 2
	solver := newFormationSolver(t, cfg)
	defineFormationShape(t, solver, "pair", impl.ShapeSlot{Distance: 0, Angle: 0}, impl.ShapeSlot{Distance: 6, Angle: 0})
	for _, squadID := range []string{"squad-a", "squad-b"} {
		createFormationSquad(t, solver, squadID, 2)
		joinFormationMember(t, solver, squadID, "member-a", 10, 10)
		joinFormationMember(t, solver, squadID, "member-b", 20, 10)
		anchorFormationMember(t, solver, squadID, "member-a")
		declareFormationPose(t, solver, squadID, "member-a", 0, 0)
		declareFormationPose(t, solver, squadID, "member-b", 6, 0)
		draft := beginFormationDraft(t, solver, squadID, "pair")
		validateFormationDraft(t, solver, draft)
		commitFormationDraft(t, solver, draft)
	}
	generation, err := solver.Generation()
	if err != nil {
		t.Fatalf("Generation(): %v", err)
	}
	examined := 0
	for pass := 0; pass < 2; pass++ {
		report, err := solver.Sweep()
		if err != nil {
			t.Fatalf("Sweep pass %d: %v", pass, err)
		}
		if report.Examined < 1 || report.Examined > cfg.SweepBudget {
			t.Fatalf("Sweep pass %d examined %d poses, want between 1 and %d", pass, report.Examined, cfg.SweepBudget)
		}
		if report.Mismatched != 0 {
			t.Fatalf("Sweep pass %d mismatched %d poses, want none", pass, report.Mismatched)
		}
		if report.BudgetLeft != cfg.SweepBudget-report.Examined {
			t.Fatalf("Sweep pass %d budget left = %d, want %d", pass, report.BudgetLeft, cfg.SweepBudget-report.Examined)
		}
		if report.Generation != generation {
			t.Fatalf("Sweep pass %d generation = %d, want %d", pass, report.Generation, generation)
		}
		examined += report.Examined
	}
	if examined != 4 {
		t.Fatalf("two sweeps examined %d poses, want every committed pose once", examined)
	}
	empty := newFormationSolver(t, cfg)
	report, err := empty.Sweep()
	if err != nil {
		t.Fatalf("Sweep on an empty solver: %v", err)
	}
	if report.Examined != 0 || report.Remaining != 0 || report.BudgetLeft != cfg.SweepBudget {
		t.Fatalf("empty Sweep = %+v, want no examined poses and the whole budget left", report)
	}
	stats := formationStats(t, solver)
	if stats.Commits != 2 || stats.Sweeps == 0 {
		t.Fatalf("Stats() = %+v, want two commits and the sweeps counted", stats)
	}
}

func TestSnapshotRoundTripKeepsFormation(t *testing.T) {
	cfg := testFormationConfig()
	solver := newFormationSolver(t, cfg)
	createFormationSquad(t, solver, "squad-a", 4)
	joinFormationMember(t, solver, "squad-a", "member-a", 10, 10)
	joinFormationMember(t, solver, "squad-a", "member-b", 20, 10)
	joinFormationMember(t, solver, "squad-a", "member-c", 20, 20)
	anchorFormationMember(t, solver, "squad-a", "member-a")
	declareFormationPose(t, solver, "squad-a", "member-a", 0, 0)
	declareFormationPose(t, solver, "squad-a", "member-b", 6, 0)
	declareFormationPose(t, solver, "squad-a", "member-c", 6, 90)
	defineFormationShape(t, solver, "wedge",
		impl.ShapeSlot{Distance: 0, Angle: 0},
		impl.ShapeSlot{Distance: 6, Angle: 0},
		impl.ShapeSlot{Distance: 6, Angle: 90},
	)
	draft := beginFormationDraft(t, solver, "squad-a", "wedge")
	validateFormationDraft(t, solver, draft)
	receipt := commitFormationDraft(t, solver, draft)
	data, err := solver.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewFormationPoseSolver(cfg)
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got, err := fresh.Config(); err != nil || got != cfg {
		t.Fatalf("Config() after Restore = %+v, %v, want the live bounds %+v", got, err, cfg)
	}
	if generation, err := fresh.Generation(); err != nil || generation != receipt.Generation {
		t.Fatalf("Generation() after Restore = %d, %v, want %d", generation, err, receipt.Generation)
	}
	if revision, err := fresh.Revision(); err != nil || revision != receipt.Revision {
		t.Fatalf("Revision() after Restore = %d, %v, want %d", revision, err, receipt.Revision)
	}
	squad := lookupFormationSquad(t, fresh, "squad-a")
	if squad.Members != 3 || squad.Poses != 3 || squad.Anchor != "member-a" {
		t.Fatalf("Squad(squad-a) after Restore = %+v, want three members, three poses and the anchor", squad)
	}
	members, err := fresh.Members("squad-a")
	if err != nil {
		t.Fatalf("Members(squad-a) after Restore: %v", err)
	}
	if len(members) != 3 {
		t.Fatalf("Members(squad-a) after Restore = %+v, want three members", members)
	}
	constraint, ok, err := fresh.Constraint("squad-a", "member-b")
	if err != nil {
		t.Fatalf("Constraint(member-b) after Restore: %v", err)
	}
	if !ok || constraint.Distance != 6 || constraint.Angle != 0 {
		t.Fatalf("Constraint(member-b) after Restore = %+v/%v, want 6 at 0 degrees", constraint, ok)
	}
	poses, err := fresh.Poses("squad-a")
	if err != nil {
		t.Fatalf("Poses(squad-a) after Restore: %v", err)
	}
	if len(poses) != 3 {
		t.Fatalf("Poses(squad-a) after Restore = %+v, want three poses", poses)
	}
	anchorPose, ok, err := fresh.Pose("squad-a", "member-a")
	if err != nil {
		t.Fatalf("Pose(member-a) after Restore: %v", err)
	}
	if !ok || anchorPose.X != 10 || anchorPose.Y != 10 {
		t.Fatalf("Pose(member-a) after Restore = %+v/%v, want 10,10", anchorPose, ok)
	}
	second := beginFormationDraft(t, fresh, "squad-a", "wedge")
	secondReport := validateFormationDraft(t, fresh, second)
	if !secondReport.Feasible {
		t.Fatalf("Validate after Restore = %+v, want a feasible draft", secondReport)
	}
	secondReceipt := commitFormationDraft(t, fresh, second)
	if secondReceipt.Revision != receipt.Revision+1 || secondReceipt.Generation != receipt.Generation+1 {
		t.Fatalf("CommitFormation after Restore = %+v, want the restored revision and generation to continue", secondReceipt)
	}
	stats := formationStats(t, fresh)
	if stats.Squads != 1 || stats.Members != 3 || stats.Constraints != 3 || stats.Poses != 3 || stats.Commits != 2 {
		t.Fatalf("Stats() after Restore = %+v, want the restored squad and the second commit", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	solver := newFormationSolver(t, testFormationConfig())
	createFormationSquad(t, solver, "squad-a", 3)
	joinFormationMember(t, solver, "squad-a", "member-a", 10, 10)
	joinFormationMember(t, solver, "squad-a", "member-b", 20, 10)
	anchorFormationMember(t, solver, "squad-a", "member-a")
	declareFormationPose(t, solver, "squad-a", "member-a", 0, 0)
	declareFormationPose(t, solver, "squad-a", "member-b", 6, 0)
	defineFormationShape(t, solver, "pair", impl.ShapeSlot{Distance: 0, Angle: 0}, impl.ShapeSlot{Distance: 6, Angle: 0})
	draft := beginFormationDraft(t, solver, "squad-a", "pair")
	validateFormationDraft(t, solver, draft)
	receipt := commitFormationDraft(t, solver, draft)
	good, err := solver.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-formation-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := solver.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		squad := lookupFormationSquad(t, solver, "squad-a")
		if squad.Members != 2 || squad.Poses != 2 {
			t.Fatalf("Squad after rejected payload %d = %+v, want the live squad untouched", i, squad)
		}
		if generation, err := solver.Generation(); err != nil || generation != receipt.Generation {
			t.Fatalf("Generation() after rejected payload %d = %d, %v, want %d", i, generation, err, receipt.Generation)
		}
		if revision, err := solver.Revision(); err != nil || revision != receipt.Revision {
			t.Fatalf("Revision() after rejected payload %d = %d, %v, want %d", i, revision, err, receipt.Revision)
		}
	}
	next := beginFormationDraft(t, solver, "squad-a", "pair")
	nextReport := validateFormationDraft(t, solver, next)
	if !nextReport.Feasible {
		t.Fatalf("Validate after the rejected payloads = %+v, want a feasible draft", nextReport)
	}
	nextReceipt := commitFormationDraft(t, solver, next)
	if nextReceipt.Revision != receipt.Revision+1 {
		t.Fatalf("CommitFormation after the rejected payloads = %+v, want revision %d", nextReceipt, receipt.Revision+1)
	}
}

func TestParallelSeparateSquads(t *testing.T) {
	cfg := testFormationConfig()
	cfg.MaxSquads = 8
	solver := newFormationSolver(t, cfg)
	defineFormationShape(t, solver, "pair", impl.ShapeSlot{Distance: 0, Angle: 0}, impl.ShapeSlot{Distance: 6, Angle: 0})
	squadIDs := []string{"squad-0", "squad-1", "squad-2", "squad-3", "squad-4"}
	for _, squadID := range squadIDs {
		createFormationSquad(t, solver, squadID, 2)
		joinFormationMember(t, solver, squadID, "member-a", 10, 10)
		joinFormationMember(t, solver, squadID, "member-b", 20, 10)
		anchorFormationMember(t, solver, squadID, "member-a")
		declareFormationPose(t, solver, squadID, "member-a", 0, 0)
		declareFormationPose(t, solver, squadID, "member-b", 6, 0)
	}
	var wg sync.WaitGroup
	failures := make(chan error, len(squadIDs))
	for _, squadID := range squadIDs {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			draft, err := solver.BeginFormation(id, "pair")
			if err != nil {
				failures <- fmt.Errorf("BeginFormation(%s): %w", id, err)
				return
			}
			report, err := solver.Validate(draft)
			if err != nil {
				failures <- fmt.Errorf("Validate(%s): %w", id, err)
				return
			}
			if !report.Feasible {
				failures <- fmt.Errorf("Validate(%s) = %+v, want a feasible draft", id, report)
				return
			}
			if _, err := solver.CommitFormation(draft); err != nil {
				failures <- fmt.Errorf("CommitFormation(%s): %w", id, err)
			}
		}(squadID)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel formation: %v", err)
	}
	for _, squadID := range squadIDs {
		poses, err := solver.Poses(squadID)
		if err != nil {
			t.Fatalf("Poses(%s): %v", squadID, err)
		}
		if len(poses) != 2 {
			t.Fatalf("Poses(%s) = %+v, want two committed poses", squadID, poses)
		}
	}
	stats := formationStats(t, solver)
	if stats.Commits != int64(len(squadIDs)) || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one commit per squad and no rejections", stats)
	}
	if generation, err := solver.Generation(); err != nil || generation != uint64(len(squadIDs)+1) {
		t.Fatalf("Generation() = %d, %v, want %d", generation, err, len(squadIDs)+1)
	}
	if revision, err := solver.Revision(); err != nil || revision != uint64(len(squadIDs)) {
		t.Fatalf("Revision() = %d, %v, want %d", revision, err, len(squadIDs))
	}
}
