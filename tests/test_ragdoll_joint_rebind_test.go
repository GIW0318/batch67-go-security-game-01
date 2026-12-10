package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-ragdoll-joint-rebind"
)

func testRagdollConfig() impl.RagdollConfig {
	return impl.RagdollConfig{MaxSkeletons: 4, MaxBones: 8, MaxRigs: 8, MaxJoints: 8, EvictBudget: 2}
}

func newRagdollBoard(t *testing.T, cfg impl.RagdollConfig) *impl.RagdollJointBoard {
	t.Helper()
	return impl.NewRagdollJointBoard(cfg)
}

func defineRagdollSkeleton(t *testing.T, board *impl.RagdollJointBoard, skeletonID string, bones ...string) impl.SkeletonView {
	t.Helper()
	view, err := board.DefineSkeleton(impl.SkeletonDef{ID: skeletonID, Bones: bones})
	if err != nil {
		t.Fatalf("DefineSkeleton(%s, %v): %v", skeletonID, bones, err)
	}
	return view
}

func spawnRagdoll(t *testing.T, board *impl.RagdollJointBoard, rigID, skeletonID string) impl.RigHandle {
	t.Helper()
	handle, err := board.Spawn(rigID, skeletonID)
	if err != nil {
		t.Fatalf("Spawn(%s, %s): %v", rigID, skeletonID, err)
	}
	return handle
}

func bindRagdollJoint(t *testing.T, board *impl.RagdollJointBoard, rigID string, handle impl.RigHandle, parent, child string, limit impl.JointLimit) impl.JointHandle {
	t.Helper()
	joint, err := board.BindJoint(rigID, handle, parent, child, limit)
	if err != nil {
		t.Fatalf("BindJoint(%s, %s, %s): %v", rigID, parent, child, err)
	}
	return joint
}

func lookupRagdoll(t *testing.T, board *impl.RagdollJointBoard, rigID string) impl.RagdollView {
	t.Helper()
	view, ok, err := board.Rig(rigID)
	if err != nil {
		t.Fatalf("Rig(%s): %v", rigID, err)
	}
	if !ok {
		t.Fatalf("Rig(%s) is not tracked", rigID)
	}
	return view
}

func TestNewRagdollBoardStartsEmpty(t *testing.T) {
	cfg := testRagdollConfig()
	board := newRagdollBoard(t, cfg)
	got, err := board.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	generation, err := board.Generation()
	if err != nil {
		t.Fatalf("Generation(): %v", err)
	}
	if generation != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", generation)
	}
	revision, err := board.Revision()
	if err != nil {
		t.Fatalf("Revision(): %v", err)
	}
	if revision != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", revision)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Skeletons != 0 || stats.Rigs != 0 || stats.Joints != 0 || stats.Spawns != 0 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	skeletons, err := board.Skeletons()
	if err != nil {
		t.Fatalf("Skeletons(): %v", err)
	}
	if len(skeletons) != 0 {
		t.Fatalf("Skeletons() = %+v, want none", skeletons)
	}
	if _, ok, err := board.Skeleton("skeleton-a"); err != nil || ok {
		t.Fatalf("Skeleton(skeleton-a) = %v/%v, want an unregistered skeleton", ok, err)
	}
	rigs, err := board.Rigs()
	if err != nil {
		t.Fatalf("Rigs(): %v", err)
	}
	if len(rigs) != 0 {
		t.Fatalf("Rigs() = %+v, want none", rigs)
	}
	if _, ok, err := board.Rig("rig-a"); err != nil || ok {
		t.Fatalf("Rig(rig-a) = %v/%v, want an untracked ragdoll", ok, err)
	}
	defineRagdollSkeleton(t, board, "skeleton-a", "root", "spine", "arm")
	handle := spawnRagdoll(t, board, "rig-a", "skeleton-a")
	if handle.RigID != "rig-a" || handle.SkeletonID != "skeleton-a" || handle.Generation != 1 {
		t.Fatalf("Spawn = %+v, want the first generation of rig-a", handle)
	}
	view := lookupRagdoll(t, board, "rig-a")
	if view.State != impl.RagdollAwake || view.Joints != 0 || view.Generation != 1 || view.Revision != 2 {
		t.Fatalf("Rig(rig-a) = %+v, want an awake jointless first generation ragdoll at revision 2", view)
	}
	joint := bindRagdollJoint(t, board, "rig-a", handle, "spine", "arm", impl.JointLimit{Min: -45, Max: 45})
	if joint.Parent != "spine" || joint.Child != "arm" || joint.Generation != 1 || joint.Epoch != 1 {
		t.Fatalf("BindJoint = %+v, want the first epoch of spine to arm", joint)
	}
	view = lookupRagdoll(t, board, "rig-a")
	if view.Joints != 1 || view.Revision != 3 {
		t.Fatalf("Rig(rig-a) after BindJoint = %+v, want one joint at revision 3", view)
	}
	stats, err = board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Skeletons != 1 || stats.Rigs != 1 || stats.Awake != 1 || stats.Joints != 1 || stats.Spawns != 1 || stats.Rejected != 0 || stats.Revision != 3 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want one skeleton and one bound ragdoll", stats)
	}
	if skeleton, ok, err := board.Skeleton("skeleton-a"); err != nil || !ok || skeleton.Bones != 3 || skeleton.Rigs != 1 {
		t.Fatalf("Skeleton(skeleton-a) = %+v/%v/%v, want three bones and one ragdoll", skeleton, ok, err)
	}
}

func TestConfigureAppliesBoundsAndAdvancesGeneration(t *testing.T) {
	cfg := testRagdollConfig()
	board := newRagdollBoard(t, cfg)
	tight := impl.RagdollConfig{MaxSkeletons: 2, MaxBones: 4, MaxRigs: 2, MaxJoints: 2, EvictBudget: 1}
	if err := board.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	got, err := board.Config()
	if err != nil {
		t.Fatalf("Config(): %v", err)
	}
	if got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if generation, err := board.Generation(); err != nil || generation != 2 {
		t.Fatalf("Generation() = %d/%v, want 2 after one configuration", generation, err)
	}
	if revision, err := board.Revision(); err != nil || revision != 1 {
		t.Fatalf("Revision() = %d/%v, want 1 after one configuration", revision, err)
	}
	invalid := []impl.RagdollConfig{
		{MaxSkeletons: 0, MaxBones: 4, MaxRigs: 2, MaxJoints: 2, EvictBudget: 1},
		{MaxSkeletons: 2, MaxBones: 0, MaxRigs: 2, MaxJoints: 2, EvictBudget: 1},
		{MaxSkeletons: 2, MaxBones: 4, MaxRigs: -1, MaxJoints: 2, EvictBudget: 1},
		{MaxSkeletons: 2, MaxBones: 4, MaxRigs: 2, MaxJoints: 0, EvictBudget: 1},
		{MaxSkeletons: 2, MaxBones: 4, MaxRigs: 2, MaxJoints: 2, EvictBudget: 0},
	}
	for index, bad := range invalid {
		if err := board.Configure(bad); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", index, err)
		}
	}
	if got, err = board.Config(); err != nil || got != tight {
		t.Fatalf("Config() after rejected bounds = %+v/%v, want %+v", got, err, tight)
	}
	if generation, err := board.Generation(); err != nil || generation != 2 {
		t.Fatalf("Generation() after rejected bounds = %d/%v, want 2", generation, err)
	}
	if revision, err := board.Revision(); err != nil || revision != 1 {
		t.Fatalf("Revision() after rejected bounds = %d/%v, want 1", revision, err)
	}
	wider := impl.RagdollConfig{MaxSkeletons: 6, MaxBones: 8, MaxRigs: 6, MaxJoints: 6, EvictBudget: 3}
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure(wider): %v", err)
	}
	if generation, err := board.Generation(); err != nil || generation != 3 {
		t.Fatalf("Generation() = %d/%v, want 3", generation, err)
	}
	if revision, err := board.Revision(); err != nil || revision != 2 {
		t.Fatalf("Revision() = %d/%v, want 2", revision, err)
	}
}

func TestDefineSkeletonRejectsInvalidAndDuplicate(t *testing.T) {
	cfg := impl.RagdollConfig{MaxSkeletons: 1, MaxBones: 4, MaxRigs: 4, MaxJoints: 4, EvictBudget: 2}
	board := newRagdollBoard(t, cfg)
	bad := []impl.SkeletonDef{
		{ID: "", Bones: []string{"root"}},
		{ID: "skeleton-x", Bones: nil},
		{ID: "skeleton-x", Bones: []string{"root", ""}},
		{ID: "skeleton-x", Bones: []string{"root", "root"}},
		{ID: "skeleton-x", Bones: []string{"a", "b", "c", "d", "e"}},
	}
	for index, def := range bad {
		if _, err := board.DefineSkeleton(def); !errors.Is(err, impl.ErrInvalidArgument) && !errors.Is(err, impl.ErrBoneLimit) {
			t.Fatalf("DefineSkeleton(invalid %d) = %v, want a shape error", index, err)
		}
	}
	defineRagdollSkeleton(t, board, "skeleton-a", "root", "spine", "arm", "tail")
	if _, err := board.DefineSkeleton(impl.SkeletonDef{ID: "skeleton-a", Bones: []string{"root"}}); !errors.Is(err, impl.ErrSkeletonExists) {
		t.Fatalf("duplicate DefineSkeleton = %v, want ErrSkeletonExists", err)
	}
	if _, err := board.DefineSkeleton(impl.SkeletonDef{ID: "skeleton-b", Bones: []string{"root"}}); !errors.Is(err, impl.ErrSkeletonLimit) {
		t.Fatalf("DefineSkeleton beyond the bound = %v, want ErrSkeletonLimit", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Skeletons != 1 || stats.Rejected != 7 || stats.Revision != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one skeleton and seven rejections", stats)
	}
}

func TestSpawnBindsAndReportsTopology(t *testing.T) {
	board := newRagdollBoard(t, testRagdollConfig())
	defineRagdollSkeleton(t, board, "skeleton-a", "root", "spine", "arm")
	handle := spawnRagdoll(t, board, "rig-a", "skeleton-a")
	spine := bindRagdollJoint(t, board, "rig-a", handle, "root", "spine", impl.JointLimit{Min: -30, Max: 30})
	arm := bindRagdollJoint(t, board, "rig-a", handle, "spine", "arm", impl.JointLimit{Min: -45, Max: 45})
	if spine.Child != "spine" || arm.Child != "arm" || arm.Epoch != 1 {
		t.Fatalf("joints = %+v/%+v, want spine and arm at epoch 1", spine, arm)
	}
	joints, err := board.Joints("rig-a")
	if err != nil {
		t.Fatalf("Joints: %v", err)
	}
	if len(joints) != 2 || joints[0].Child != "arm" || joints[0].Parent != "spine" || joints[1].Child != "spine" || joints[1].Parent != "root" {
		t.Fatalf("Joints(rig-a) = %+v, want arm below spine and spine below root", joints)
	}
	if joints[0].Min != -45 || joints[0].Max != 45 || joints[1].Min != -30 || joints[1].Max != 30 {
		t.Fatalf("Joints(rig-a) limits = %+v, want the requested ranges", joints)
	}
	children, err := board.Children("rig-a", "root")
	if err != nil {
		t.Fatalf("Children(root): %v", err)
	}
	if len(children) != 1 || children[0] != "spine" {
		t.Fatalf("Children(root) = %+v, want spine", children)
	}
	children, err = board.Children("rig-a", "spine")
	if err != nil {
		t.Fatalf("Children(spine): %v", err)
	}
	if len(children) != 1 || children[0] != "arm" {
		t.Fatalf("Children(spine) = %+v, want arm", children)
	}
	bones, err := board.Bones("rig-a")
	if err != nil {
		t.Fatalf("Bones: %v", err)
	}
	if len(bones) != 3 || bones[0] != "arm" || bones[1] != "root" || bones[2] != "spine" {
		t.Fatalf("Bones(rig-a) = %+v, want the three skeleton bones in order", bones)
	}
	stored, ok, err := board.Joint("rig-a", spine)
	if err != nil || !ok || stored.Parent != "root" || stored.Epoch != 1 {
		t.Fatalf("Joint(spine) = %+v/%v/%v, want the bound joint", stored, ok, err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rigs != 1 || stats.Joints != 2 || stats.Spawns != 1 || stats.Revision != 4 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want one ragdoll with two joints at revision 4", stats)
	}
}

func TestRebindChangesLimitsAndEpoch(t *testing.T) {
	board := newRagdollBoard(t, testRagdollConfig())
	defineRagdollSkeleton(t, board, "skeleton-a", "root", "spine", "arm")
	handle := spawnRagdoll(t, board, "rig-a", "skeleton-a")
	first := bindRagdollJoint(t, board, "rig-a", handle, "root", "spine", impl.JointLimit{Min: -10, Max: 10})
	second, err := board.Rebind("rig-a", handle, first, impl.JointLimit{Min: 0, Max: 30})
	if err != nil {
		t.Fatalf("Rebind: %v", err)
	}
	if second.Epoch != 2 || second.Parent != "root" || second.Child != "spine" || second.Generation != 1 {
		t.Fatalf("Rebind = %+v, want epoch 2 of root to spine", second)
	}
	stored, ok, err := board.Joint("rig-a", second)
	if err != nil || !ok || stored.Min != 0 || stored.Max != 30 || stored.Epoch != 2 {
		t.Fatalf("Joint after Rebind = %+v/%v/%v, want the new limit at epoch 2", stored, ok, err)
	}
	if _, ok, err = board.Joint("rig-a", first); err != nil || ok {
		t.Fatalf("Joint(superseded handle) = %v/%v, want no joint", ok, err)
	}
	third, err := board.Rebind("rig-a", handle, second, impl.JointLimit{Min: -5, Max: 5})
	if err != nil {
		t.Fatalf("second Rebind: %v", err)
	}
	if third.Epoch != 3 || third.Parent != "root" || third.Child != "spine" {
		t.Fatalf("second Rebind = %+v, want epoch 3 of root to spine", third)
	}
	stored, ok, err = board.Joint("rig-a", third)
	if err != nil || !ok || stored.Min != -5 || stored.Max != 5 {
		t.Fatalf("Joint after second Rebind = %+v/%v/%v, want the narrowed range", stored, ok, err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rebinds != 2 || stats.Joints != 1 || stats.Revision != 5 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want two rebinds of one joint at revision 5", stats)
	}
}

func TestSleepAndWakeWithCurrentHandle(t *testing.T) {
	board := newRagdollBoard(t, testRagdollConfig())
	defineRagdollSkeleton(t, board, "skeleton-a", "root", "spine", "arm")
	handle := spawnRagdoll(t, board, "rig-a", "skeleton-a")
	slept, err := board.Sleep("rig-a", handle)
	if err != nil {
		t.Fatalf("Sleep: %v", err)
	}
	if slept.State != impl.RagdollAsleep || slept.Revision != 3 {
		t.Fatalf("Sleep = %+v, want an asleep ragdoll at revision 3", slept)
	}
	if _, err := board.Sleep("rig-a", handle); !errors.Is(err, impl.ErrRigState) {
		t.Fatalf("repeated Sleep = %v, want ErrRigState", err)
	}
	woken, err := board.Wake("rig-a", handle)
	if err != nil {
		t.Fatalf("Wake: %v", err)
	}
	if woken.State != impl.RagdollAwake || woken.Revision != 4 {
		t.Fatalf("Wake = %+v, want an awake ragdoll at revision 4", woken)
	}
	if _, err := board.Wake("rig-a", handle); !errors.Is(err, impl.ErrRigState) {
		t.Fatalf("repeated Wake = %v, want ErrRigState", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Sleeps != 1 || stats.Wakes != 1 || stats.Awake != 1 || stats.Asleep != 0 || stats.Rejected != 2 || stats.Revision != 4 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one sleep, one wake and two rejections", stats)
	}
}

func TestRespawnBumpsGenerationForNewHandle(t *testing.T) {
	board := newRagdollBoard(t, testRagdollConfig())
	defineRagdollSkeleton(t, board, "skeleton-a", "root", "spine", "arm")
	handle := spawnRagdoll(t, board, "rig-a", "skeleton-a")
	bindRagdollJoint(t, board, "rig-a", handle, "root", "spine", impl.JointLimit{Min: -20, Max: 20})
	if _, err := board.Sleep("rig-a", handle); err != nil {
		t.Fatalf("Sleep: %v", err)
	}
	next, err := board.Respawn("rig-a", "skeleton-a")
	if err != nil {
		t.Fatalf("Respawn: %v", err)
	}
	if next.Generation != 2 || next.SkeletonID != "skeleton-a" || next.RigID != "rig-a" {
		t.Fatalf("Respawn = %+v, want the second generation of rig-a", next)
	}
	view := lookupRagdoll(t, board, "rig-a")
	if view.Generation != 2 || view.State != impl.RagdollAsleep || view.Joints != 0 || view.Revision != 5 {
		t.Fatalf("Rig after Respawn = %+v, want an asleep, jointless second generation at revision 5", view)
	}
	woken, err := board.Wake("rig-a", next)
	if err != nil {
		t.Fatalf("Wake after Respawn: %v", err)
	}
	if woken.Generation != 2 || woken.State != impl.RagdollAwake {
		t.Fatalf("Wake after Respawn = %+v, want the second generation awake", woken)
	}
	rebound := bindRagdollJoint(t, board, "rig-a", next, "root", "spine", impl.JointLimit{Min: -15, Max: 15})
	if rebound.Generation != 2 || rebound.Epoch != 1 {
		t.Fatalf("BindJoint after Respawn = %+v, want a fresh joint in generation 2", rebound)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Respawns != 1 || stats.Joints != 1 || stats.Spawns != 1 || stats.Sleeps != 1 || stats.Wakes != 1 || stats.Revision != 7 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want one respawn and one rejoined ragdoll", stats)
	}
}

func TestSpawnRejectsBadInput(t *testing.T) {
	cfg := impl.RagdollConfig{MaxSkeletons: 4, MaxBones: 8, MaxRigs: 1, MaxJoints: 4, EvictBudget: 2}
	board := newRagdollBoard(t, cfg)
	defineRagdollSkeleton(t, board, "skeleton-a", "root", "spine", "arm")
	if _, err := board.Spawn("", "skeleton-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Spawn with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Spawn("rig-a", "skeleton-x"); !errors.Is(err, impl.ErrSkeletonUnknown) {
		t.Fatalf("Spawn on an unknown skeleton = %v, want ErrSkeletonUnknown", err)
	}
	spawnRagdoll(t, board, "rig-a", "skeleton-a")
	if _, err := board.Spawn("rig-a", "skeleton-a"); !errors.Is(err, impl.ErrRigExists) {
		t.Fatalf("duplicate Spawn = %v, want ErrRigExists", err)
	}
	if _, err := board.Spawn("rig-b", "skeleton-a"); !errors.Is(err, impl.ErrRigLimit) {
		t.Fatalf("Spawn beyond the bound = %v, want ErrRigLimit", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 4 || stats.Rigs != 1 || stats.Spawns != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one ragdoll", stats)
	}
}

func TestBindJointRejectsDuplicateBoneAndCycle(t *testing.T) {
	board := newRagdollBoard(t, testRagdollConfig())
	defineRagdollSkeleton(t, board, "skeleton-a", "root", "spine", "arm", "tail")
	handle := spawnRagdoll(t, board, "rig-a", "skeleton-a")
	if _, err := board.BindJoint("rig-a", handle, "root", "leg", impl.JointLimit{Min: -10, Max: 10}); !errors.Is(err, impl.ErrBoneUnknown) {
		t.Fatalf("BindJoint with an unknown bone = %v, want ErrBoneUnknown", err)
	}
	if _, err := board.BindJoint("rig-a", handle, "spine", "spine", impl.JointLimit{Min: -10, Max: 10}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BindJoint of a bone onto itself = %v, want ErrInvalidArgument", err)
	}
	bindRagdollJoint(t, board, "rig-a", handle, "root", "spine", impl.JointLimit{Min: -10, Max: 10})
	if _, err := board.BindJoint("rig-a", handle, "root", "spine", impl.JointLimit{Min: -10, Max: 10}); !errors.Is(err, impl.ErrJointExists) {
		t.Fatalf("duplicate BindJoint = %v, want ErrJointExists", err)
	}
	bindRagdollJoint(t, board, "rig-a", handle, "spine", "arm", impl.JointLimit{Min: -10, Max: 10})
	if _, err := board.BindJoint("rig-a", handle, "arm", "root", impl.JointLimit{Min: -10, Max: 10}); !errors.Is(err, impl.ErrJointCycle) {
		t.Fatalf("cycle BindJoint = %v, want ErrJointCycle", err)
	}
	if _, err := board.BindJoint("rig-a", handle, "arm", "tail", impl.JointLimit{Min: 50, Max: 10}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BindJoint with an inverted limit = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.BindJoint("rig-a", handle, "root", "tail", impl.JointLimit{Min: -10, Max: 10}); !errors.Is(err, impl.ErrJointLimit) {
		t.Fatalf("BindJoint beyond the joint bound = %v, want ErrJointLimit", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Joints != 2 || stats.Rejected != 6 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want two joints and six rejections at revision 4", stats)
	}
}

func TestRebindAndDetachRejectSupersededHandles(t *testing.T) {
	board := newRagdollBoard(t, testRagdollConfig())
	defineRagdollSkeleton(t, board, "skeleton-a", "root", "spine", "arm")
	handle := spawnRagdoll(t, board, "rig-a", "skeleton-a")
	first := bindRagdollJoint(t, board, "rig-a", handle, "root", "spine", impl.JointLimit{Min: -10, Max: 10})
	second, err := board.Rebind("rig-a", handle, first, impl.JointLimit{Min: 0, Max: 20})
	if err != nil {
		t.Fatalf("Rebind: %v", err)
	}
	third, err := board.Rebind("rig-a", handle, second, impl.JointLimit{Min: 5, Max: 15})
	if err != nil {
		t.Fatalf("second Rebind: %v", err)
	}
	if _, err := board.Rebind("rig-a", handle, first, impl.JointLimit{Min: 0, Max: 5}); !errors.Is(err, impl.ErrStaleHandle) {
		t.Fatalf("Rebind with a superseded handle = %v, want ErrStaleHandle", err)
	}
	if err := board.Detach("rig-a", handle, first); !errors.Is(err, impl.ErrStaleHandle) {
		t.Fatalf("Detach with a superseded handle = %v, want ErrStaleHandle", err)
	}
	fabricated := impl.JointHandle{RigID: "rig-a", Parent: "root", Child: "arm", Generation: 1, Epoch: 1}
	if err := board.Detach("rig-a", handle, fabricated); !errors.Is(err, impl.ErrJointMissing) {
		t.Fatalf("Detach of an unbound joint = %v, want ErrJointMissing", err)
	}
	if err := board.Detach("rig-a", handle, third); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	joints, err := board.Joints("rig-a")
	if err != nil {
		t.Fatalf("Joints: %v", err)
	}
	if len(joints) != 0 {
		t.Fatalf("Joints after Detach = %+v, want none", joints)
	}
	fourth := bindRagdollJoint(t, board, "rig-a", handle, "root", "spine", impl.JointLimit{Min: -10, Max: 10})
	if _, err := board.Sleep("rig-a", handle); err != nil {
		t.Fatalf("Sleep: %v", err)
	}
	if _, err := board.Rebind("rig-a", handle, fourth, impl.JointLimit{Min: 0, Max: 10}); !errors.Is(err, impl.ErrRigState) {
		t.Fatalf("Rebind while asleep = %v, want ErrRigState", err)
	}
	if err := board.Detach("rig-a", handle, fourth); !errors.Is(err, impl.ErrRigState) {
		t.Fatalf("Detach while asleep = %v, want ErrRigState", err)
	}
	if _, err := board.BindJoint("rig-a", handle, "spine", "arm", impl.JointLimit{Min: -10, Max: 10}); !errors.Is(err, impl.ErrRigState) {
		t.Fatalf("BindJoint while asleep = %v, want ErrRigState", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rejected != 6 || stats.Rebinds != 2 || stats.Joints != 1 || stats.Revision != 8 {
		t.Fatalf("Stats() = %+v, want six rejections and one bound joint at revision 8", stats)
	}
}

func TestRigAndJointCapacity(t *testing.T) {
	cfg := impl.RagdollConfig{MaxSkeletons: 1, MaxBones: 4, MaxRigs: 2, MaxJoints: 2, EvictBudget: 2}
	board := newRagdollBoard(t, cfg)
	defineRagdollSkeleton(t, board, "skeleton-a", "root", "spine", "arm", "tail")
	if _, err := board.DefineSkeleton(impl.SkeletonDef{ID: "skeleton-b", Bones: []string{"root"}}); !errors.Is(err, impl.ErrSkeletonLimit) {
		t.Fatalf("second DefineSkeleton = %v, want ErrSkeletonLimit", err)
	}
	first := spawnRagdoll(t, board, "rig-a", "skeleton-a")
	spawnRagdoll(t, board, "rig-b", "skeleton-a")
	if _, err := board.Spawn("rig-c", "skeleton-a"); !errors.Is(err, impl.ErrRigLimit) {
		t.Fatalf("third Spawn = %v, want ErrRigLimit", err)
	}
	bindRagdollJoint(t, board, "rig-a", first, "root", "spine", impl.JointLimit{Min: -10, Max: 10})
	bindRagdollJoint(t, board, "rig-a", first, "spine", "arm", impl.JointLimit{Min: -10, Max: 10})
	if _, err := board.BindJoint("rig-a", first, "root", "tail", impl.JointLimit{Min: -10, Max: 10}); !errors.Is(err, impl.ErrJointLimit) {
		t.Fatalf("third BindJoint = %v, want ErrJointLimit", err)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rigs != 2 || stats.Joints != 2 || stats.Rejected != 3 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want two ragdolls and two joints at revision 5", stats)
	}
}

func TestEvictRespectsBudget(t *testing.T) {
	cfg := impl.RagdollConfig{MaxSkeletons: 2, MaxBones: 4, MaxRigs: 8, MaxJoints: 4, EvictBudget: 2}
	board := newRagdollBoard(t, cfg)
	defineRagdollSkeleton(t, board, "skeleton-a", "root", "spine")
	for index := 0; index < 5; index++ {
		spawnRagdoll(t, board, fmt.Sprintf("rig-%d", index), "skeleton-a")
	}
	for index := 0; index < 4; index++ {
		if _, err := board.Despawn(fmt.Sprintf("rig-%d", index)); err != nil {
			t.Fatalf("Despawn(rig-%d): %v", index, err)
		}
	}
	first, err := board.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if first.Examined != 2 || first.Evicted != 2 || first.Remaining != 2 || first.BudgetLeft != 0 {
		t.Fatalf("first Evict = %+v, want two of four despawning ragdolls", first)
	}
	second, err := board.Evict()
	if err != nil {
		t.Fatalf("second Evict: %v", err)
	}
	if second.Examined != 2 || second.Evicted != 2 || second.Remaining != 0 || second.BudgetLeft != 0 {
		t.Fatalf("second Evict = %+v, want the last two despawning ragdolls", second)
	}
	empty, err := board.Evict()
	if err != nil {
		t.Fatalf("empty Evict: %v", err)
	}
	if empty.Examined != 0 || empty.Evicted != 0 || empty.Remaining != 0 || empty.BudgetLeft != 2 || empty.Generation != second.Generation {
		t.Fatalf("empty Evict = %+v, want no change after the queue drained", empty)
	}
	if _, ok, err := board.Rig("rig-0"); err != nil || ok {
		t.Fatalf("Rig(rig-0) after eviction = %v/%v, want an untracked ragdoll", ok, err)
	}
	if view := lookupRagdoll(t, board, "rig-4"); view.State != impl.RagdollAwake || view.Joints != 0 {
		t.Fatalf("Rig(rig-4) = %+v, want the surviving awake ragdoll", view)
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rigs != 1 || stats.Awake != 1 || stats.Despawning != 0 || stats.Evicted != 4 || stats.Spawns != 5 || stats.Revision != 14 {
		t.Fatalf("Stats() = %+v, want four evicted ragdolls and one survivor", stats)
	}
}

func TestSnapshotRoundTripKeepsTopology(t *testing.T) {
	cfg := testRagdollConfig()
	board := newRagdollBoard(t, cfg)
	defineRagdollSkeleton(t, board, "skeleton-a", "root", "spine", "arm")
	defineRagdollSkeleton(t, board, "skeleton-b", "root", "spine")
	first := spawnRagdoll(t, board, "rig-a", "skeleton-a")
	second := spawnRagdoll(t, board, "rig-b", "skeleton-b")
	bindRagdollJoint(t, board, "rig-a", first, "root", "spine", impl.JointLimit{Min: -20, Max: 20})
	bindRagdollJoint(t, board, "rig-a", first, "spine", "arm", impl.JointLimit{Min: -40, Max: 40})
	bindRagdollJoint(t, board, "rig-b", second, "root", "spine", impl.JointLimit{Min: 0, Max: 10})
	if _, err := board.Sleep("rig-b", second); err != nil {
		t.Fatalf("Sleep: %v", err)
	}
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewRagdollJointBoard(impl.RagdollConfig{MaxSkeletons: 1, MaxBones: 1, MaxRigs: 1, MaxJoints: 1, EvictBudget: 1})
	if err := fresh.Restore(payload); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	got, err := fresh.Config()
	if err != nil {
		t.Fatalf("Config() after Restore: %v", err)
	}
	if got != cfg {
		t.Fatalf("Config() after Restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if generation, err := fresh.Generation(); err != nil || generation != 8 {
		t.Fatalf("Generation() after Restore = %d/%v, want 8", generation, err)
	}
	if revision, err := fresh.Revision(); err != nil || revision != 8 {
		t.Fatalf("Revision() after Restore = %d/%v, want 8", revision, err)
	}
	if view := lookupRagdoll(t, fresh, "rig-a"); view.Generation != 1 || view.State != impl.RagdollAwake || view.Joints != 2 {
		t.Fatalf("Rig(rig-a) after Restore = %+v, want the saved awake ragdoll with two joints", view)
	}
	if view := lookupRagdoll(t, fresh, "rig-b"); view.Generation != 1 || view.State != impl.RagdollAsleep || view.Joints != 1 {
		t.Fatalf("Rig(rig-b) after Restore = %+v, want the saved asleep ragdoll with one joint", view)
	}
	joints, err := fresh.Joints("rig-a")
	if err != nil {
		t.Fatalf("Joints(rig-a) after Restore: %v", err)
	}
	if len(joints) != 2 || joints[0].Child != "arm" || joints[0].Min != -40 || joints[0].Epoch != 1 {
		t.Fatalf("Joints(rig-a) after Restore = %+v, want the saved arm joint and limit", joints)
	}
	if skeleton, ok, err := fresh.Skeleton("skeleton-a"); err != nil || !ok || skeleton.Bones != 3 || skeleton.Rigs != 1 {
		t.Fatalf("Skeleton(skeleton-a) after Restore = %+v/%v/%v, want three bones and one ragdoll", skeleton, ok, err)
	}
	spineHandle := impl.JointHandle{RigID: "rig-a", Parent: joints[1].Parent, Child: joints[1].Child, Generation: joints[1].Generation, Epoch: joints[1].Epoch}
	rebound, err := fresh.Rebind("rig-a", first, spineHandle, impl.JointLimit{Min: 0, Max: 25})
	if err != nil {
		t.Fatalf("Rebind after Restore: %v", err)
	}
	if rebound.Epoch != 2 || rebound.Parent != "root" || rebound.Child != "spine" {
		t.Fatalf("Rebind after Restore = %+v, want epoch 2 of root to spine", rebound)
	}
	restored, ok, err := fresh.Joint("rig-a", rebound)
	if err != nil || !ok || restored.Min != 0 || restored.Max != 25 {
		t.Fatalf("Joint after Restore rebind = %+v/%v/%v, want the new limit", restored, ok, err)
	}
	if err := fresh.Detach("rig-a", first, rebound); err != nil {
		t.Fatalf("Detach after Restore: %v", err)
	}
	if _, err := fresh.Sleep("rig-a", first); err != nil {
		t.Fatalf("Sleep after Restore: %v", err)
	}
	stats, err := fresh.Stats()
	if err != nil {
		t.Fatalf("Stats() after Restore: %v", err)
	}
	if stats.Rigs != 2 || stats.Joints != 1 || stats.Sleeps != 2 || stats.Rebinds != 1 || stats.Revision != 11 || stats.Generation != 10 {
		t.Fatalf("Stats() after Restore = %+v, want the saved topology plus one rebind, one detach and one sleep", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	board := newRagdollBoard(t, testRagdollConfig())
	defineRagdollSkeleton(t, board, "skeleton-a", "root", "spine", "arm")
	handle := spawnRagdoll(t, board, "rig-a", "skeleton-a")
	bindRagdollJoint(t, board, "rig-a", handle, "root", "spine", impl.JointLimit{Min: -10, Max: 10})
	payload, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(payload) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(payload))
	}
	bad := [][]byte{
		nil,
		[]byte("not-a-ragdoll-snapshot"),
		payload[:len(payload)/2],
		payload[:len(payload)-1],
	}
	for index, data := range bad {
		if err := board.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(data), err)
		}
	}
	view := lookupRagdoll(t, board, "rig-a")
	if view.Generation != 1 || view.Joints != 1 || view.Revision != 3 {
		t.Fatalf("Rig after rejected payloads = %+v, want the live ragdoll untouched", view)
	}
	joints, err := board.Joints("rig-a")
	if err != nil {
		t.Fatalf("Joints(): %v", err)
	}
	if len(joints) != 1 || joints[0].Child != "spine" {
		t.Fatalf("Joints after rejected payloads = %+v, want the live joint", joints)
	}
	if _, err := board.Sleep("rig-a", handle); err != nil {
		t.Fatalf("Sleep after rejected payloads: %v", err)
	}
	if revision, err := board.Revision(); err != nil || revision != 4 {
		t.Fatalf("Revision() after rejected payloads = %d/%v, want 4", revision, err)
	}
}

func TestParallelSeparateRigs(t *testing.T) {
	cfg := impl.RagdollConfig{MaxSkeletons: 4, MaxBones: 8, MaxRigs: 16, MaxJoints: 8, EvictBudget: 2}
	board := newRagdollBoard(t, cfg)
	defineRagdollSkeleton(t, board, "skeleton-a", "root", "spine", "arm")
	handles := make([]impl.RigHandle, 6)
	for index := 0; index < 6; index++ {
		handles[index] = spawnRagdoll(t, board, fmt.Sprintf("rig-%d", index), "skeleton-a")
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			rigID := fmt.Sprintf("rig-%d", slot)
			handle := handles[slot]
			joint, err := board.BindJoint(rigID, handle, "root", "spine", impl.JointLimit{Min: -10, Max: 10})
			if err != nil {
				failures <- fmt.Errorf("BindJoint(%s): %w", rigID, err)
				return
			}
			joint, err = board.Rebind(rigID, handle, joint, impl.JointLimit{Min: 0, Max: 20})
			if err != nil {
				failures <- fmt.Errorf("Rebind(%s): %w", rigID, err)
				return
			}
			if _, err := board.Sleep(rigID, handle); err != nil {
				failures <- fmt.Errorf("Sleep(%s): %w", rigID, err)
				return
			}
			if _, err := board.Wake(rigID, handle); err != nil {
				failures <- fmt.Errorf("Wake(%s): %w", rigID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel ragdoll: %v", err)
	}
	for index := 0; index < 6; index++ {
		rigID := fmt.Sprintf("rig-%d", index)
		view := lookupRagdoll(t, board, rigID)
		if view.State != impl.RagdollAwake || view.Joints != 1 || view.Generation != 1 {
			t.Fatalf("Rig(%s) = %+v, want one awake ragdoll with one joint", rigID, view)
		}
		joints, err := board.Joints(rigID)
		if err != nil {
			t.Fatalf("Joints(%s): %v", rigID, err)
		}
		if len(joints) != 1 || joints[0].Epoch != 2 || joints[0].Min != 0 || joints[0].Max != 20 {
			t.Fatalf("Joints(%s) = %+v, want the rebound joint at epoch 2", rigID, joints)
		}
	}
	stats, err := board.Stats()
	if err != nil {
		t.Fatalf("Stats(): %v", err)
	}
	if stats.Rigs != 6 || stats.Joints != 6 || stats.Rebinds != 6 || stats.Sleeps != 6 || stats.Wakes != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independently rebound ragdolls", stats)
	}
	if stats.Revision != 31 {
		t.Fatalf("Revision() = %d, want 31 after one skeleton, six spawns and twenty-four ragdoll operations", stats.Revision)
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}
