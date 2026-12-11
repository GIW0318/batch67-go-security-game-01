package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-build-construction-queue"
)

func testBuildConfig() impl.BuildConfig {
	return impl.BuildConfig{
		MaxProjects:  6,
		MaxSlots:     4,
		MaxLevel:     3,
		SpeedupCost:  15,
		SpeedupTicks: 10,
	}
}

func newTestQueue(t *testing.T) *impl.ConstructionQueue {
	t.Helper()
	return impl.NewConstructionQueue(testBuildConfig())
}

func depositTestMaterial(t *testing.T, q *impl.ConstructionQueue, amount int64) {
	t.Helper()
	if _, err := q.Deposit(amount); err != nil {
		t.Fatalf("Deposit(%d) failed: %v", amount, err)
	}
}

func submitTestProject(t *testing.T, q *impl.ConstructionQueue, id string, slot int, materials, ticks int64) impl.ProjectView {
	t.Helper()
	project, err := q.Submit(id, "barracks", 1, slot, materials, ticks)
	if err != nil {
		t.Fatalf("Submit(%q) failed: %v", id, err)
	}
	return project
}

func TestSubmitQueuesProjectAndHoldsMaterials(t *testing.T) {
	q := newTestQueue(t)
	depositTestMaterial(t, q, 500)
	project := submitTestProject(t, q, "proj-1", 0, 120, 30)
	if project.ID != "proj-1" || project.Blueprint != "barracks" || project.Level != 1 || project.Slot != 0 ||
		project.State != impl.ProjectQueued || project.Progress != 0 || project.Required != 30 || project.Materials != 120 {
		t.Fatalf("project = %+v, want a queued level-one project holding 120 materials", project)
	}
	if got := q.Material(); got != 380 {
		t.Fatalf("material = %d, want 380 after the project reserved 120", got)
	}
	if queue := q.Queue(); len(queue) != 1 || queue[0] != "proj-1" {
		t.Fatalf("queue = %+v, want the one queued project", queue)
	}
	if slot, ok := q.Slot(0); !ok || !slot.Busy || slot.ProjectID != "proj-1" {
		t.Fatalf("slot = %+v/%v, want slot 0 reserved by proj-1", slot, ok)
	}
	if stats := q.Stats(); stats.Projects != 1 || stats.Queued != 1 || stats.Occupied != 1 || stats.Deposited != 500 {
		t.Fatalf("stats = %+v, want one queued project holding a slot", stats)
	}
}

func TestConfigureReplacesBuildBounds(t *testing.T) {
	q := newTestQueue(t)
	cfg := impl.BuildConfig{
		MaxProjects:  10,
		MaxSlots:     10,
		MaxLevel:     4,
		SpeedupCost:  20,
		SpeedupTicks: 25,
	}
	if err := q.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := q.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	depositTestMaterial(t, q, 1000)
	for i := 0; i < 10; i++ {
		submitTestProject(t, q, fmt.Sprintf("proj-cfg-%02d", i), i, 10, 20)
	}
	if stats := q.Stats(); stats.Projects != 10 || stats.Queued != 10 || stats.Occupied != 10 {
		t.Fatalf("stats = %+v, want ten queued projects under the new limits", stats)
	}
}

func TestSubmitRejectsInvalidBlueprint(t *testing.T) {
	q := newTestQueue(t)
	depositTestMaterial(t, q, 500)
	if _, err := q.Submit("", "barracks", 1, 0, 10, 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := q.Submit("proj-bad", "", 1, 0, 10, 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty blueprint error = %v, want ErrInvalidArgument", err)
	}
	if _, err := q.Submit("proj-bad", "barracks", 0, 0, 10, 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero level error = %v, want ErrInvalidArgument", err)
	}
	if _, err := q.Submit("proj-bad", "barracks", 1, 0, 10, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero work error = %v, want ErrInvalidArgument", err)
	}
	if stats := q.Stats(); stats.Projects != 0 || stats.Queued != 0 || stats.Occupied != 0 {
		t.Fatalf("stats = %+v, want no projects after rejected submissions", stats)
	}
	if got := q.Material(); got != 500 {
		t.Fatalf("material = %d, want the untouched 500", got)
	}
}

func TestStartAssignsReservedSlot(t *testing.T) {
	q := newTestQueue(t)
	depositTestMaterial(t, q, 500)
	submitTestProject(t, q, "proj-1", 2, 100, 40)
	started, err := q.Start("proj-1")
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if started.State != impl.ProjectBuilding || started.Progress != 0 || started.Slot != 2 {
		t.Fatalf("started project = %+v, want a building project in slot 2", started)
	}
	if slot, ok := q.Slot(2); !ok || !slot.Busy || slot.ProjectID != "proj-1" {
		t.Fatalf("slot = %+v/%v, want slot 2 reserved by the building project", slot, ok)
	}
	if stats := q.Stats(); stats.Queued != 0 || stats.Building != 1 {
		t.Fatalf("stats = %+v, want one building project", stats)
	}
}

func TestAdvanceCompletesProjectAndFreesSlot(t *testing.T) {
	q := newTestQueue(t)
	depositTestMaterial(t, q, 500)
	submitTestProject(t, q, "proj-1", 1, 100, 30)
	if _, err := q.Start("proj-1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	partial, err := q.Advance("proj-1", 12)
	if err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if partial.State != impl.ProjectBuilding || partial.Progress != 12 {
		t.Fatalf("partial project = %+v, want twelve ticks of progress", partial)
	}
	done, err := q.Advance("proj-1", 18)
	if err != nil {
		t.Fatalf("Advance to completion failed: %v", err)
	}
	if done.State != impl.ProjectCompleted || done.Progress != 30 {
		t.Fatalf("project = %+v, want a completed project at thirty ticks", done)
	}
	if slot, ok := q.Slot(1); !ok || slot.Busy {
		t.Fatalf("slot = %+v/%v, want slot 1 released", slot, ok)
	}
	if stats := q.Stats(); stats.Completed != 1 || stats.Spent != 100 || stats.Occupied != 0 || stats.Projects != 1 {
		t.Fatalf("stats = %+v, want one completed project spending 100", stats)
	}
}

func TestSpeedupConsumesMaterialBudget(t *testing.T) {
	q := newTestQueue(t)
	depositTestMaterial(t, q, 300)
	submitTestProject(t, q, "proj-1", 0, 100, 40)
	if _, err := q.Start("proj-1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	boosted, err := q.Speedup("proj-1")
	if err != nil {
		t.Fatalf("Speedup failed: %v", err)
	}
	if boosted.Progress != 10 || boosted.State != impl.ProjectBuilding {
		t.Fatalf("project = %+v, want ten ticks from the speedup", boosted)
	}
	if got := q.Material(); got != 185 {
		t.Fatalf("material = %d, want 185 after the 15 material speedup", got)
	}
	if stats := q.Stats(); stats.Speedups != 1 {
		t.Fatalf("stats = %+v, want one speedup", stats)
	}
	for i := 0; i < 3; i++ {
		if _, err := q.Speedup("proj-1"); err != nil {
			t.Fatalf("Speedup %d failed: %v", i, err)
		}
	}
	if project, ok := q.Project("proj-1"); !ok || project.State != impl.ProjectCompleted || project.Progress != 40 {
		t.Fatalf("project = %+v/%v, want the speedups to finish it", project, ok)
	}
}

func TestCancelRefundsQueuedMaterials(t *testing.T) {
	q := newTestQueue(t)
	depositTestMaterial(t, q, 300)
	submitTestProject(t, q, "proj-1", 0, 120, 30)
	cancelled, err := q.Cancel("proj-1")
	if err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if cancelled.State != impl.ProjectCancelled {
		t.Fatalf("project = %+v, want the cancelled state", cancelled)
	}
	if got := q.Material(); got != 300 {
		t.Fatalf("material = %d, want the full 120 refunded", got)
	}
	if slot, ok := q.Slot(0); !ok || slot.Busy {
		t.Fatalf("slot = %+v/%v, want slot 0 released", slot, ok)
	}
	stats := q.Stats()
	if stats.Cancelled != 1 || stats.Refunded != 120 || stats.Spent != 0 || stats.Occupied != 0 {
		t.Fatalf("stats = %+v, want one cancellation refunding 120", stats)
	}
}

func TestSubmitRejectsDuplicateProject(t *testing.T) {
	q := newTestQueue(t)
	depositTestMaterial(t, q, 500)
	submitTestProject(t, q, "proj-1", 0, 100, 20)
	if _, err := q.Submit("proj-1", "tower", 1, 1, 50, 20); !errors.Is(err, impl.ErrProjectExists) {
		t.Fatalf("duplicate project error = %v, want ErrProjectExists", err)
	}
	if stats := q.Stats(); stats.Projects != 1 {
		t.Fatalf("stats = %+v, want the original project only", stats)
	}
	project, ok := q.Project("proj-1")
	if !ok || project.Blueprint != "barracks" || project.Slot != 0 || project.Materials != 100 {
		t.Fatalf("project = %+v/%v, want the original project untouched", project, ok)
	}
	if got := q.Material(); got != 400 {
		t.Fatalf("material = %d, want 400", got)
	}
}

func TestStartRejectsCompletedProject(t *testing.T) {
	q := newTestQueue(t)
	depositTestMaterial(t, q, 500)
	submitTestProject(t, q, "proj-1", 0, 100, 10)
	if _, err := q.Start("proj-1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := q.Advance("proj-1", 10); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	if _, err := q.Start("proj-1"); !errors.Is(err, impl.ErrWrongState) {
		t.Fatalf("start of completed project error = %v, want ErrWrongState", err)
	}
	if _, err := q.Advance("proj-1", 1); !errors.Is(err, impl.ErrWrongState) {
		t.Fatalf("advance of completed project error = %v, want ErrWrongState", err)
	}
	if _, err := q.Start("proj-missing"); !errors.Is(err, impl.ErrProjectNotFound) {
		t.Fatalf("unknown project error = %v, want ErrProjectNotFound", err)
	}
	if stats := q.Stats(); stats.Completed != 1 || stats.Spent != 100 {
		t.Fatalf("stats = %+v, want the completed project to keep its outcome", stats)
	}
}

func TestSubmitRejectsInsufficientMaterial(t *testing.T) {
	q := newTestQueue(t)
	depositTestMaterial(t, q, 50)
	if _, err := q.Submit("proj-1", "barracks", 1, 0, 120, 30); !errors.Is(err, impl.ErrMaterialShort) {
		t.Fatalf("insufficient material error = %v, want ErrMaterialShort", err)
	}
	if stats := q.Stats(); stats.Projects != 0 || stats.Occupied != 0 {
		t.Fatalf("stats = %+v, want no project after the rejected submission", stats)
	}
	if got := q.Material(); got != 50 {
		t.Fatalf("material = %d, want the untouched 50", got)
	}
	if slot, ok := q.Slot(0); !ok || slot.Busy {
		t.Fatalf("slot = %+v/%v, want slot 0 still free", slot, ok)
	}
}

func TestSubmitEnforcesProjectCap(t *testing.T) {
	cfg := testBuildConfig()
	cfg.MaxProjects = 2
	q := impl.NewConstructionQueue(cfg)
	depositTestMaterial(t, q, 500)
	submitTestProject(t, q, "proj-1", 0, 50, 10)
	submitTestProject(t, q, "proj-2", 1, 50, 10)
	if _, err := q.Submit("proj-3", "barracks", 1, 2, 50, 10); !errors.Is(err, impl.ErrProjectCap) {
		t.Fatalf("project cap error = %v, want ErrProjectCap", err)
	}
	if _, err := q.Start("proj-1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := q.Advance("proj-1", 10); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	submitTestProject(t, q, "proj-3", 0, 50, 10)
	if stats := q.Stats(); stats.Projects != 3 || stats.Queued != 2 || stats.Building != 0 || stats.Completed != 1 {
		t.Fatalf("stats = %+v, want the completed project to release its capacity", stats)
	}
}

func TestSubmitEnforcesSlotLimits(t *testing.T) {
	cfg := testBuildConfig()
	cfg.MaxSlots = 2
	cfg.MaxProjects = 4
	q := impl.NewConstructionQueue(cfg)
	depositTestMaterial(t, q, 500)
	submitTestProject(t, q, "proj-1", 0, 50, 10)
	submitTestProject(t, q, "proj-2", 1, 50, 10)
	if _, err := q.Submit("proj-3", "barracks", 1, 0, 50, 10); !errors.Is(err, impl.ErrSlotOccupied) {
		t.Fatalf("occupied slot error = %v, want ErrSlotOccupied", err)
	}
	if _, err := q.Submit("proj-3", "barracks", 1, 2, 50, 10); !errors.Is(err, impl.ErrSlotInvalid) {
		t.Fatalf("out of range slot error = %v, want ErrSlotInvalid", err)
	}
	if stats := q.Stats(); stats.Projects != 2 || stats.Occupied != 2 {
		t.Fatalf("stats = %+v, want the two original projects", stats)
	}
}

func TestSnapshotRestoresBuildingProgress(t *testing.T) {
	q := newTestQueue(t)
	depositTestMaterial(t, q, 500)
	submitTestProject(t, q, "proj-1", 0, 120, 30)
	if _, err := q.Start("proj-1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if _, err := q.Advance("proj-1", 10); err != nil {
		t.Fatalf("Advance failed: %v", err)
	}
	submitTestProject(t, q, "proj-2", 1, 80, 20)
	data, err := q.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewConstructionQueue(testBuildConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	project, ok := restored.Project("proj-1")
	if !ok || project.State != impl.ProjectBuilding || project.Progress != 10 || project.Materials != 120 {
		t.Fatalf("restored project = %+v/%v, want the building project at progress 10", project, ok)
	}
	if queued, ok := restored.Project("proj-2"); !ok || queued.State != impl.ProjectQueued || queued.Progress != 0 {
		t.Fatalf("restored project = %+v/%v, want the untouched queued project", queued, ok)
	}
	if got := restored.Material(); got != 300 {
		t.Fatalf("material = %d, want 300 after restore", got)
	}
	if progress := restored.Progress("proj-1"); progress != 10 {
		t.Fatalf("progress = %d, want 10", progress)
	}
	if _, err := restored.Advance("proj-1", 20); err != nil {
		t.Fatalf("Advance after restore failed: %v", err)
	}
	if completed, ok := restored.Project("proj-1"); !ok || completed.State != impl.ProjectCompleted {
		t.Fatalf("project after restore = %+v/%v, want completed", completed, ok)
	}
	if _, err := restored.Start("proj-2"); err != nil {
		t.Fatalf("Start after restore failed: %v", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	q := newTestQueue(t)
	depositTestMaterial(t, q, 500)
	submitTestProject(t, q, "proj-1", 0, 120, 30)
	if _, err := q.Start("proj-1"); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	data, err := q.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := q.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := q.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := q.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	project, ok := q.Project("proj-1")
	if !ok || project.State != impl.ProjectBuilding || project.Materials != 120 {
		t.Fatalf("project after rejected restore = %+v/%v, want the untouched project", project, ok)
	}
	if got := q.Material(); got != 380 {
		t.Fatalf("material = %d, want the untouched 380", got)
	}
}

func TestConcurrentDistinctProjectsAreQueued(t *testing.T) {
	cfg := testBuildConfig()
	cfg.MaxProjects = 16
	cfg.MaxSlots = 16
	q := impl.NewConstructionQueue(cfg)
	depositTestMaterial(t, q, 1600)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = q.Submit(fmt.Sprintf("proj-%02d", i), "barracks", 1, i, 50, 10)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("submit %d failed: %v", i, err)
		}
	}
	if stats := q.Stats(); stats.Projects != workers || stats.Queued != workers || stats.Occupied != workers {
		t.Fatalf("stats = %+v, want %d queued projects", stats, workers)
	}
	for i := 0; i < workers; i++ {
		project, ok := q.Project(fmt.Sprintf("proj-%02d", i))
		if !ok || project.State != impl.ProjectQueued || project.Slot != i {
			t.Fatalf("project %d = %+v/%v, want a queued project in its own slot", i, project, ok)
		}
	}
	if got := q.Material(); got != 1200 {
		t.Fatalf("material = %d, want 1200 after eight reservations of 50", got)
	}
}
