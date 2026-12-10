package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-waypoint-order-queue"
)

func testWaypointConfig() impl.WaypointConfig {
	return impl.WaypointConfig{
		MaxUnits:    8,
		MaxQueue:    4,
		AuditBudget: 3,
	}
}

func newWaypointBoard(t *testing.T, cfg impl.WaypointConfig) *impl.WaypointOrderBoard {
	t.Helper()
	return impl.NewWaypointOrderBoard(cfg)
}

func spawnUnit(t *testing.T, board *impl.WaypointOrderBoard, unitID, ownerID string) impl.UnitView {
	t.Helper()
	view, err := board.Spawn(unitID, ownerID)
	if err != nil {
		t.Fatalf("Spawn(%s, %s): %v", unitID, ownerID, err)
	}
	return view
}

func enqueueCommand(t *testing.T, board *impl.WaypointOrderBoard, unitID, ownerID, kind, target string, at int) impl.CommandView {
	t.Helper()
	view, err := board.Enqueue(unitID, ownerID, kind, target, at)
	if err != nil {
		t.Fatalf("Enqueue(%s, %s, %s, %s, %d): %v", unitID, ownerID, kind, target, at, err)
	}
	return view
}

func TestNewWaypointBoardStartsEmpty(t *testing.T) {
	cfg := testWaypointConfig()
	board := newWaypointBoard(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	if _, ok := board.Unit("unit-a"); ok {
		t.Fatal("Unit reported a unit that was never spawned")
	}
	if got := board.Units(); len(got) != 0 {
		t.Fatalf("Units() = %+v, want none", got)
	}
	if got := board.Queue("unit-a"); len(got) != 0 {
		t.Fatalf("Queue(unit-a) = %+v, want none", got)
	}
	if got := board.QueueSize("unit-a"); got != 0 {
		t.Fatalf("QueueSize(unit-a) = %d, want 0", got)
	}
	if _, ok := board.Head("unit-a"); ok {
		t.Fatal("Head reported a command for a unit that was never spawned")
	}
	stats := board.Stats()
	if stats.Units != 0 || stats.Alive != 0 || stats.Queued != 0 || stats.Enqueued != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	unit := spawnUnit(t, board, "unit-a", "player-1")
	if unit.UnitID != "unit-a" || unit.OwnerID != "player-1" || !unit.Alive || unit.Queued != 0 || unit.Generation != 1 || unit.Revision != 1 {
		t.Fatalf("Spawn = %+v, want a living unit at generation 1 and revision 1", unit)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one spawn", got)
	}
	if stored, ok := board.Unit("unit-a"); !ok || stored.OwnerID != "player-1" || !stored.Alive {
		t.Fatalf("Unit(unit-a) = %+v/%v, want the living unit", stored, ok)
	}
	if got := board.Units(); len(got) != 1 || got[0].UnitID != "unit-a" {
		t.Fatalf("Units() = %+v, want unit-a", got)
	}
	stats = board.Stats()
	if stats.Units != 1 || stats.Alive != 1 || stats.Queued != 0 || stats.Generation != 2 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one living unit at generation 2", stats)
	}
}

func TestConfigureWaypointBoundsAndShrink(t *testing.T) {
	board := newWaypointBoard(t, testWaypointConfig())
	spawnUnit(t, board, "unit-a", "player-1")
	spawnUnit(t, board, "unit-b", "player-2")
	enqueueCommand(t, board, "unit-a", "player-1", "move", "A", -1)
	enqueueCommand(t, board, "unit-a", "player-1", "attack", "E1", -1)
	enqueueCommand(t, board, "unit-b", "player-2", "move", "B", -1)
	narrow := impl.WaypointConfig{MaxUnits: 2, MaxQueue: 1, AuditBudget: 1}
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := board.Config(); got != narrow {
		t.Fatalf("Config() = %+v, want %+v", got, narrow)
	}
	if got := board.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6 after two spawns, three insertions and one configuration", got)
	}
	if got := board.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 because configuration leaves the generation alone", got)
	}
	if got := board.QueueSize("unit-a"); got != 2 {
		t.Fatalf("QueueSize(unit-a) = %d, want the two existing commands preserved", got)
	}
	if got := board.QueueSize("unit-b"); got != 1 {
		t.Fatalf("QueueSize(unit-b) = %d, want the existing command preserved", got)
	}
	if _, err := board.Enqueue("unit-a", "player-1", "move", "X", -1); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("Enqueue beyond the narrowed queue = %v, want ErrQueueFull", err)
	}
	if _, err := board.Spawn("unit-c", "player-3"); !errors.Is(err, impl.ErrUnitLimit) {
		t.Fatalf("Spawn beyond the narrowed unit bound = %v, want ErrUnitLimit", err)
	}
	executed, err := board.Order("unit-a")
	if err != nil {
		t.Fatalf("Order: %v", err)
	}
	if executed.Target != "A" || executed.State != impl.CommandExecuted {
		t.Fatalf("Order = %+v, want the move A command", executed)
	}
	if _, err := board.Enqueue("unit-a", "player-1", "attack", "E2", -1); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("Enqueue at the narrowed capacity = %v, want ErrQueueFull", err)
	}
	reassigned, err := board.Reassign("unit-a", "player-3", 1)
	if err != nil {
		t.Fatalf("Reassign: %v", err)
	}
	if reassigned.OwnerID != "player-3" || reassigned.Generation != 2 || reassigned.Queued != 0 {
		t.Fatalf("Reassign = %+v, want a cleared queue owned by player-3 at generation 2", reassigned)
	}
	enqueueCommand(t, board, "unit-a", "player-3", "move", "C", -1)
	queue := board.Queue("unit-a")
	if len(queue) != 1 || queue[0].Target != "C" || queue[0].Position != 0 {
		t.Fatalf("Queue(unit-a) = %+v, want the single move C command", queue)
	}
	stats := board.Stats()
	if stats.Units != 2 || stats.Alive != 2 || stats.Queued != 2 || stats.Enqueued != 4 || stats.Executed != 1 || stats.Reassigned != 1 || stats.Dropped != 1 || stats.Rejected != 3 || stats.Revision != 9 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want two units, two queued commands and four rejections", stats)
	}
}

func TestConfigureRejectsInvalidWaypointBounds(t *testing.T) {
	cfg := testWaypointConfig()
	board := newWaypointBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.WaypointConfig
	}{
		{"zero units", impl.WaypointConfig{MaxUnits: 0, MaxQueue: 2, AuditBudget: 2}},
		{"negative queue", impl.WaypointConfig{MaxUnits: 2, MaxQueue: -1, AuditBudget: 2}},
		{"zero budget", impl.WaypointConfig{MaxUnits: 2, MaxQueue: 2, AuditBudget: 0}},
	}
	for _, testCase := range cases {
		if err := board.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxUnits = 12
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted configuration", got)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 after configuration", got)
	}
}

func TestSpawnReassignAndKill(t *testing.T) {
	board := newWaypointBoard(t, testWaypointConfig())
	first := spawnUnit(t, board, "unit-a", "player-1")
	if first.Revision != 1 || first.Generation != 1 || !first.Alive {
		t.Fatalf("Spawn = %+v, want revision 1 and generation 1", first)
	}
	second := spawnUnit(t, board, "unit-b", "player-2")
	if second.Revision != 2 || second.Generation != 1 {
		t.Fatalf("second Spawn = %+v, want revision 2", second)
	}
	enqueueCommand(t, board, "unit-a", "player-1", "move", "A", -1)
	enqueueCommand(t, board, "unit-a", "player-1", "attack", "E1", -1)
	reassigned, err := board.Reassign("unit-a", "player-3", 1)
	if err != nil {
		t.Fatalf("Reassign: %v", err)
	}
	if reassigned.OwnerID != "player-3" || reassigned.Generation != 2 || reassigned.Queued != 0 || reassigned.Revision != 5 {
		t.Fatalf("Reassign = %+v, want player-3 at generation 2 and revision 5", reassigned)
	}
	if got := board.Queue("unit-a"); len(got) != 0 {
		t.Fatalf("Queue(unit-a) after reassignment = %+v, want none", got)
	}
	enqueueCommand(t, board, "unit-a", "player-3", "move", "B", -1)
	killed, err := board.Kill("unit-a")
	if err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if killed.Alive || killed.Generation != 3 || killed.Queued != 0 || killed.Revision != 7 {
		t.Fatalf("Kill = %+v, want a dead unit at generation 3 and revision 7", killed)
	}
	stored, ok := board.Unit("unit-a")
	if !ok || stored.Alive || stored.OwnerID != "player-3" || stored.Generation != 3 {
		t.Fatalf("Unit(unit-a) = %+v/%v, want the dead unit owned by player-3", stored, ok)
	}
	if got := board.Units(); len(got) != 2 || got[0].UnitID != "unit-a" || got[1].UnitID != "unit-b" {
		t.Fatalf("Units() = %+v, want both units in ascending order", got)
	}
	if _, err := board.Order("unit-a"); !errors.Is(err, impl.ErrUnitDead) {
		t.Fatalf("Order on a dead unit = %v, want ErrUnitDead", err)
	}
	if got := board.Generation(); got != 5 {
		t.Fatalf("Generation() = %d, want 5 after two spawns, one reassignment and one death", got)
	}
	stats := board.Stats()
	if stats.Units != 2 || stats.Alive != 1 || stats.Queued != 0 || stats.Enqueued != 3 || stats.Reassigned != 1 || stats.Killed != 1 || stats.Dropped != 3 || stats.Rejected != 1 || stats.Revision != 7 || stats.Generation != 5 {
		t.Fatalf("Stats() = %+v, want two units, three dropped commands and one death", stats)
	}
}

func TestEnqueueAndOrderQueue(t *testing.T) {
	board := newWaypointBoard(t, testWaypointConfig())
	spawnUnit(t, board, "unit-a", "player-1")
	first := enqueueCommand(t, board, "unit-a", "player-1", "move", "A", -1)
	if first.Target != "A" || first.Kind != "move" || first.Position != 0 || first.State != impl.CommandQueued || first.Revision != 2 {
		t.Fatalf("first Enqueue = %+v, want move A at position 0 and revision 2", first)
	}
	enqueueCommand(t, board, "unit-a", "player-1", "attack", "E1", -1)
	enqueueCommand(t, board, "unit-a", "player-1", "move", "B", -1)
	queue := board.Queue("unit-a")
	if len(queue) != 3 || queue[0].Target != "A" || queue[1].Target != "E1" || queue[2].Target != "B" {
		t.Fatalf("Queue(unit-a) = %+v, want A, E1, B", queue)
	}
	if queue[0].Position != 0 || queue[1].Position != 1 || queue[2].Position != 2 {
		t.Fatalf("Queue positions = %+v, want 0, 1, 2", queue)
	}
	head, ok := board.Head("unit-a")
	if !ok || head.Target != "A" || head.Position != 0 {
		t.Fatalf("Head(unit-a) = %+v/%v, want the move A command", head, ok)
	}
	if got := board.QueueSize("unit-a"); got != 3 {
		t.Fatalf("QueueSize(unit-a) = %d, want 3", got)
	}
	executed, err := board.Order("unit-a")
	if err != nil {
		t.Fatalf("Order: %v", err)
	}
	if executed.Target != "A" || executed.State != impl.CommandExecuted || executed.Position != 0 {
		t.Fatalf("Order = %+v, want the executed move A command", executed)
	}
	queue = board.Queue("unit-a")
	if len(queue) != 2 || queue[0].Target != "E1" || queue[1].Target != "B" || queue[0].Position != 0 || queue[1].Position != 1 {
		t.Fatalf("Queue after the first order = %+v, want E1 then B at positions 0 and 1", queue)
	}
	if _, err := board.Order("unit-a"); err != nil {
		t.Fatalf("second Order: %v", err)
	}
	if _, err := board.Order("unit-a"); err != nil {
		t.Fatalf("third Order: %v", err)
	}
	if _, err := board.Order("unit-a"); !errors.Is(err, impl.ErrQueueEmpty) {
		t.Fatalf("Order on an empty queue = %v, want ErrQueueEmpty", err)
	}
	stats := board.Stats()
	if stats.Enqueued != 3 || stats.Executed != 3 || stats.Queued != 0 || stats.Rejected != 1 || stats.Revision != 7 {
		t.Fatalf("Stats() = %+v, want three insertions and three executions", stats)
	}
}

func TestBeginEnqueueCommitsAtomically(t *testing.T) {
	board := newWaypointBoard(t, testWaypointConfig())
	spawnUnit(t, board, "unit-a", "player-1")
	ticket, err := board.BeginEnqueue("unit-a", "player-1", "move", "A", -1)
	if err != nil {
		t.Fatalf("BeginEnqueue: %v", err)
	}
	if ticket.UnitID != "unit-a" || ticket.OwnerID != "player-1" || ticket.OwnerGen != 1 || ticket.Position != 0 {
		t.Fatalf("BeginEnqueue = %+v, want unit-a owned by player-1 at generation 1 and position 0", ticket)
	}
	if got := board.Revision(); got != 1 {
		t.Fatalf("Revision() after preparing = %d, want 1", got)
	}
	inserted, err := board.CommitEnqueue(ticket)
	if err != nil {
		t.Fatalf("CommitEnqueue: %v", err)
	}
	if inserted.Target != "A" || inserted.Position != 0 || inserted.State != impl.CommandQueued || inserted.Revision != 2 {
		t.Fatalf("CommitEnqueue = %+v, want the move A command at revision 2", inserted)
	}
	second, err := board.BeginEnqueue("unit-a", "player-1", "attack", "E1", 0)
	if err != nil {
		t.Fatalf("second BeginEnqueue: %v", err)
	}
	if err := board.AbortEnqueue(second); err != nil {
		t.Fatalf("AbortEnqueue: %v", err)
	}
	if _, err := board.CommitEnqueue(second); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitEnqueue after abort = %v, want ErrTicketUnknown", err)
	}
	if _, err := board.CommitEnqueue(ticket); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitEnqueue twice = %v, want ErrTicketUnknown", err)
	}
	third, err := board.BeginEnqueue("unit-a", "player-1", "attack", "E1", 0)
	if err != nil {
		t.Fatalf("third BeginEnqueue: %v", err)
	}
	if _, err := board.CommitEnqueue(third); err != nil {
		t.Fatalf("third CommitEnqueue: %v", err)
	}
	queue := board.Queue("unit-a")
	if len(queue) != 2 || queue[0].Target != "E1" || queue[1].Target != "A" {
		t.Fatalf("Queue(unit-a) = %+v, want E1 before A", queue)
	}
	stats := board.Stats()
	if stats.Enqueued != 2 || stats.Rejected != 2 || stats.Queued != 2 || stats.Revision != 3 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want two insertions and two rejections", stats)
	}
}

func TestInsertCommandAtPosition(t *testing.T) {
	cfg := testWaypointConfig()
	cfg.MaxQueue = 6
	board := newWaypointBoard(t, cfg)
	spawnUnit(t, board, "unit-a", "player-1")
	enqueueCommand(t, board, "unit-a", "player-1", "move", "A", -1)
	enqueueCommand(t, board, "unit-a", "player-1", "move", "C", -1)
	inserted := enqueueCommand(t, board, "unit-a", "player-1", "attack", "E1", 1)
	if inserted.Position != 1 || inserted.Target != "E1" {
		t.Fatalf("insert at 1 = %+v, want E1 at position 1", inserted)
	}
	enqueueCommand(t, board, "unit-a", "player-1", "move", "D", 0)
	enqueueCommand(t, board, "unit-a", "player-1", "move", "E", 4)
	if _, err := board.Enqueue("unit-a", "player-1", "move", "F", 6); !errors.Is(err, impl.ErrQueuePosition) {
		t.Fatalf("Enqueue past the tail = %v, want ErrQueuePosition", err)
	}
	if _, err := board.Enqueue("unit-a", "player-1", "move", "G", -2); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enqueue at a negative position = %v, want ErrInvalidArgument", err)
	}
	queue := board.Queue("unit-a")
	if len(queue) != 5 {
		t.Fatalf("Queue(unit-a) = %+v, want five commands", queue)
	}
	targets := []string{"D", "A", "E1", "C", "E"}
	for index, target := range targets {
		if queue[index].Target != target || queue[index].Position != index {
			t.Fatalf("Queue[%d] = %+v, want target %s at position %d", index, queue[index], target, index)
		}
	}
	executed, err := board.Order("unit-a")
	if err != nil {
		t.Fatalf("Order: %v", err)
	}
	if executed.Target != "D" {
		t.Fatalf("Order = %+v, want the command inserted at the head", executed)
	}
	queue = board.Queue("unit-a")
	if len(queue) != 4 || queue[0].Target != "A" || queue[3].Target != "E" {
		t.Fatalf("Queue after the order = %+v, want A through E in order", queue)
	}
	stats := board.Stats()
	if stats.Enqueued != 5 || stats.Executed != 1 || stats.Queued != 4 || stats.Rejected != 2 || stats.Revision != 7 {
		t.Fatalf("Stats() = %+v, want five insertions and two rejections", stats)
	}
}

func TestEnqueueRejectsUnknownDeadAndForeign(t *testing.T) {
	board := newWaypointBoard(t, testWaypointConfig())
	spawnUnit(t, board, "unit-a", "player-1")
	if _, err := board.Enqueue("unit-x", "player-1", "move", "A", -1); !errors.Is(err, impl.ErrUnitUnknown) {
		t.Fatalf("Enqueue on an unknown unit = %v, want ErrUnitUnknown", err)
	}
	if _, err := board.Enqueue("unit-a", "", "move", "A", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enqueue with an empty owner = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Enqueue("unit-a", "player-1", "", "A", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enqueue with an empty kind = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Enqueue("unit-a", "player-1", "move", "", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enqueue with an empty target = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.Enqueue("unit-a", "player-2", "move", "A", -1); !errors.Is(err, impl.ErrOwnerMismatch) {
		t.Fatalf("Enqueue for a foreign owner = %v, want ErrOwnerMismatch", err)
	}
	enqueueCommand(t, board, "unit-a", "player-1", "move", "A", -1)
	if _, err := board.Kill("unit-a"); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if _, err := board.Enqueue("unit-a", "player-1", "move", "B", -1); !errors.Is(err, impl.ErrUnitDead) {
		t.Fatalf("Enqueue on a dead unit = %v, want ErrUnitDead", err)
	}
	if _, err := board.BeginEnqueue("unit-a", "player-1", "move", "C", -1); !errors.Is(err, impl.ErrUnitDead) {
		t.Fatalf("BeginEnqueue on a dead unit = %v, want ErrUnitDead", err)
	}
	stats := board.Stats()
	if stats.Enqueued != 1 || stats.Killed != 1 || stats.Dropped != 1 || stats.Rejected != 7 || stats.Queued != 0 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one insertion and seven rejections", stats)
	}
}

func TestReassignRejectsStaleAndSameOwner(t *testing.T) {
	board := newWaypointBoard(t, testWaypointConfig())
	spawnUnit(t, board, "unit-a", "player-1")
	if _, err := board.Reassign("unit-a", "player-2", 2); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Reassign with a stale generation = %v, want ErrStaleGeneration", err)
	}
	if _, err := board.Reassign("unit-a", "player-1", 1); !errors.Is(err, impl.ErrSameOwner) {
		t.Fatalf("Reassign to the current owner = %v, want ErrSameOwner", err)
	}
	if _, err := board.Reassign("unit-x", "player-2", 1); !errors.Is(err, impl.ErrUnitUnknown) {
		t.Fatalf("Reassign on an unknown unit = %v, want ErrUnitUnknown", err)
	}
	if _, err := board.Reassign("unit-a", "", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Reassign to an empty owner = %v, want ErrInvalidArgument", err)
	}
	reassigned, err := board.Reassign("unit-a", "player-2", 1)
	if err != nil {
		t.Fatalf("Reassign: %v", err)
	}
	if reassigned.OwnerID != "player-2" || reassigned.Generation != 2 || reassigned.Revision != 2 {
		t.Fatalf("Reassign = %+v, want player-2 at generation 2 and revision 2", reassigned)
	}
	if _, err := board.Reassign("unit-a", "player-1", 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Reassign with the old generation = %v, want ErrStaleGeneration", err)
	}
	stats := board.Stats()
	if stats.Reassigned != 1 || stats.Rejected != 5 || stats.Revision != 2 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one reassignment and five rejections", stats)
	}
}

func TestOrderAndClearRejectEmpty(t *testing.T) {
	board := newWaypointBoard(t, testWaypointConfig())
	spawnUnit(t, board, "unit-a", "player-1")
	if _, err := board.Order("unit-a"); !errors.Is(err, impl.ErrQueueEmpty) {
		t.Fatalf("Order on an empty queue = %v, want ErrQueueEmpty", err)
	}
	if _, err := board.ClearQueue("unit-a"); !errors.Is(err, impl.ErrQueueEmpty) {
		t.Fatalf("ClearQueue on an empty queue = %v, want ErrQueueEmpty", err)
	}
	enqueueCommand(t, board, "unit-a", "player-1", "move", "A", -1)
	dropped, err := board.ClearQueue("unit-a")
	if err != nil {
		t.Fatalf("ClearQueue: %v", err)
	}
	if dropped != 1 {
		t.Fatalf("ClearQueue dropped %d commands, want 1", dropped)
	}
	if got := board.QueueSize("unit-a"); got != 0 {
		t.Fatalf("QueueSize(unit-a) = %d, want 0", got)
	}
	if _, err := board.Order("unit-a"); !errors.Is(err, impl.ErrQueueEmpty) {
		t.Fatalf("Order after the clear = %v, want ErrQueueEmpty", err)
	}
	spawnUnit(t, board, "unit-b", "player-2")
	if _, err := board.Kill("unit-b"); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if _, err := board.Order("unit-b"); !errors.Is(err, impl.ErrUnitDead) {
		t.Fatalf("Order on a dead unit = %v, want ErrUnitDead", err)
	}
	if _, err := board.ClearQueue("unit-b"); !errors.Is(err, impl.ErrUnitDead) {
		t.Fatalf("ClearQueue on a dead unit = %v, want ErrUnitDead", err)
	}
	if _, err := board.Order("unit-x"); !errors.Is(err, impl.ErrUnitUnknown) {
		t.Fatalf("Order on an unknown unit = %v, want ErrUnitUnknown", err)
	}
	stats := board.Stats()
	if stats.Enqueued != 1 || stats.Dropped != 1 || stats.Killed != 1 || stats.Rejected != 6 || stats.Revision != 5 || stats.Generation != 4 {
		t.Fatalf("Stats() = %+v, want one dropped command and six rejections", stats)
	}
}

func TestQueueCapacityAndNarrowing(t *testing.T) {
	cfg := impl.WaypointConfig{MaxUnits: 2, MaxQueue: 2, AuditBudget: 2}
	board := newWaypointBoard(t, cfg)
	spawnUnit(t, board, "unit-a", "player-1")
	spawnUnit(t, board, "unit-b", "player-2")
	if _, err := board.Spawn("unit-c", "player-3"); !errors.Is(err, impl.ErrUnitLimit) {
		t.Fatalf("Spawn beyond the unit capacity = %v, want ErrUnitLimit", err)
	}
	enqueueCommand(t, board, "unit-a", "player-1", "move", "A", -1)
	enqueueCommand(t, board, "unit-a", "player-1", "move", "B", -1)
	if _, err := board.Enqueue("unit-a", "player-1", "move", "C", -1); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("Enqueue beyond the queue capacity = %v, want ErrQueueFull", err)
	}
	if _, err := board.Order("unit-a"); err != nil {
		t.Fatalf("Order: %v", err)
	}
	enqueueCommand(t, board, "unit-a", "player-1", "move", "C", -1)
	queue := board.Queue("unit-a")
	if len(queue) != 2 || queue[0].Target != "B" || queue[1].Target != "C" {
		t.Fatalf("Queue(unit-a) = %+v, want B then C", queue)
	}
	narrow := impl.WaypointConfig{MaxUnits: 1, MaxQueue: 1, AuditBudget: 1}
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := board.QueueSize("unit-a"); got != 2 {
		t.Fatalf("QueueSize(unit-a) = %d, want the existing two commands preserved", got)
	}
	enqueueCommand(t, board, "unit-b", "player-2", "move", "D", -1)
	if _, err := board.Enqueue("unit-b", "player-2", "move", "E", -1); !errors.Is(err, impl.ErrQueueFull) {
		t.Fatalf("Enqueue beyond the narrowed queue = %v, want ErrQueueFull", err)
	}
	if _, err := board.Spawn("unit-d", "player-4"); !errors.Is(err, impl.ErrUnitLimit) {
		t.Fatalf("Spawn beyond the narrowed unit bound = %v, want ErrUnitLimit", err)
	}
	stats := board.Stats()
	if stats.Units != 2 || stats.Alive != 2 || stats.Queued != 3 || stats.Enqueued != 4 || stats.Executed != 1 || stats.Rejected != 4 || stats.Revision != 8 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want four insertions and four rejections", stats)
	}
}

func TestAuditStaysWithinBudget(t *testing.T) {
	cfg := testWaypointConfig()
	cfg.AuditBudget = 2
	board := newWaypointBoard(t, cfg)
	spawnUnit(t, board, "unit-a", "player-1")
	spawnUnit(t, board, "unit-b", "player-2")
	spawnUnit(t, board, "unit-c", "player-3")
	enqueueCommand(t, board, "unit-a", "player-1", "move", "A", -1)
	enqueueCommand(t, board, "unit-a", "player-1", "move", "B", -1)
	enqueueCommand(t, board, "unit-b", "player-2", "move", "C", -1)
	report, err := board.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if report.Units != 3 || report.Commands != 3 || report.Examined != 2 || report.BudgetLeft != 0 || report.Mismatched != 0 {
		t.Fatalf("Audit = %+v, want three units and three commands over a two unit pass", report)
	}
	if report.Generation != 4 {
		t.Fatalf("Audit generation = %d, want 4", report.Generation)
	}
	again, err := board.Audit()
	if err != nil {
		t.Fatalf("second Audit: %v", err)
	}
	if again != report {
		t.Fatalf("second Audit = %+v, want the same report %+v", again, report)
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if _, err := board.Order("unit-a"); err != nil {
		t.Fatalf("Order: %v", err)
	}
	after, err := board.Audit()
	if err != nil {
		t.Fatalf("Audit after the order: %v", err)
	}
	if after.Units != 3 || after.Commands != 2 || after.Examined != 2 || after.BudgetLeft != 0 || after.Mismatched != 0 {
		t.Fatalf("Audit after the order = %+v, want two commands over a two unit pass", after)
	}
	stats := board.Stats()
	if stats.Audits != 3 || stats.Enqueued != 3 || stats.Executed != 1 || stats.Queued != 2 || stats.Revision != 7 {
		t.Fatalf("Stats() = %+v, want three audits and one execution", stats)
	}
}

func TestSnapshotRoundTripKeepsQueue(t *testing.T) {
	cfg := testWaypointConfig()
	board := newWaypointBoard(t, cfg)
	spawnUnit(t, board, "unit-a", "player-1")
	spawnUnit(t, board, "unit-b", "player-2")
	enqueueCommand(t, board, "unit-a", "player-1", "move", "A", -1)
	enqueueCommand(t, board, "unit-b", "player-2", "attack", "E1", -1)
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewWaypointOrderBoard(impl.WaypointConfig{MaxUnits: 2, MaxQueue: 1, AuditBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	if got := fresh.Revision(); got != 4 {
		t.Fatalf("Revision() after restore = %d, want 4", got)
	}
	units := fresh.Units()
	if len(units) != 2 || units[0].UnitID != "unit-a" || units[1].UnitID != "unit-b" {
		t.Fatalf("Units() after restore = %+v, want unit-a and unit-b", units)
	}
	first, ok := fresh.Unit("unit-a")
	if !ok || first.OwnerID != "player-1" || !first.Alive || first.Queued != 1 || first.Generation != 1 || first.Revision != 3 {
		t.Fatalf("Unit(unit-a) after restore = %+v/%v, want one queued command at revision 3", first, ok)
	}
	queue := fresh.Queue("unit-a")
	if len(queue) != 1 || queue[0].Target != "A" || queue[0].Position != 0 || queue[0].State != impl.CommandQueued {
		t.Fatalf("Queue(unit-a) after restore = %+v, want the move A command", queue)
	}
	queue = fresh.Queue("unit-b")
	if len(queue) != 1 || queue[0].Target != "E1" || queue[0].Kind != "attack" {
		t.Fatalf("Queue(unit-b) after restore = %+v, want the attack E1 command", queue)
	}
	executed, err := fresh.Order("unit-a")
	if err != nil {
		t.Fatalf("Order after restore: %v", err)
	}
	if executed.Target != "A" || executed.Revision != 5 {
		t.Fatalf("Order after restore = %+v, want move A at revision 5", executed)
	}
	enqueueCommand(t, fresh, "unit-a", "player-1", "move", "B", -1)
	reassigned, err := fresh.Reassign("unit-a", "player-3", 1)
	if err != nil {
		t.Fatalf("Reassign after restore: %v", err)
	}
	if reassigned.OwnerID != "player-3" || reassigned.Generation != 2 || reassigned.Queued != 0 || reassigned.Revision != 7 {
		t.Fatalf("Reassign after restore = %+v, want player-3 at generation 2 and revision 7", reassigned)
	}
	if got := fresh.Queue("unit-a"); len(got) != 0 {
		t.Fatalf("Queue(unit-a) after reassignment = %+v, want none", got)
	}
	stats := fresh.Stats()
	if stats.Units != 2 || stats.Alive != 2 || stats.Queued != 1 || stats.Enqueued != 3 || stats.Executed != 1 || stats.Dropped != 1 || stats.Reassigned != 1 || stats.Revision != 7 || stats.Generation != 4 {
		t.Fatalf("Stats() after restore = %+v, want the restored counters plus the later operations", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	board := newWaypointBoard(t, testWaypointConfig())
	spawnUnit(t, board, "unit-a", "player-1")
	enqueueCommand(t, board, "unit-a", "player-1", "move", "A", -1)
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-waypoint-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := board.QueueSize("unit-a"); got != 1 {
			t.Fatalf("QueueSize(unit-a) after rejected payload %d = %d, want 1", i, got)
		}
		if got := board.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", i, got)
		}
		if got := board.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
	}
	enqueueCommand(t, board, "unit-a", "player-1", "move", "B", -1)
	if got := board.Revision(); got != 3 {
		t.Fatalf("Revision() after the rejected payloads = %d, want 3", got)
	}
	stats := board.Stats()
	if stats.Units != 1 || stats.Enqueued != 2 || stats.Queued != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live queue untouched", stats)
	}
}

func TestParallelUnitsEnqueueIndependently(t *testing.T) {
	cfg := testWaypointConfig()
	cfg.MaxUnits = 8
	cfg.MaxQueue = 4
	board := newWaypointBoard(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			unitID := fmt.Sprintf("unit-%d", i)
			ownerID := fmt.Sprintf("player-%d", i)
			if _, err := board.Spawn(unitID, ownerID); err != nil {
				failures <- fmt.Errorf("Spawn(%s): %w", unitID, err)
				return
			}
			if _, err := board.Enqueue(unitID, ownerID, "move", fmt.Sprintf("point-%d", i), -1); err != nil {
				failures <- fmt.Errorf("Enqueue(%s, move): %w", unitID, err)
				return
			}
			if _, err := board.Enqueue(unitID, ownerID, "attack", fmt.Sprintf("enemy-%d", i), -1); err != nil {
				failures <- fmt.Errorf("Enqueue(%s, attack): %w", unitID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel unit: %v", err)
	}
	if got := board.Units(); len(got) != 6 {
		t.Fatalf("Units() = %+v, want six independent units", got)
	}
	for index := 0; index < 6; index++ {
		unitID := fmt.Sprintf("unit-%d", index)
		ownerID := fmt.Sprintf("player-%d", index)
		unit, ok := board.Unit(unitID)
		if !ok || unit.OwnerID != ownerID || !unit.Alive || unit.Queued != 2 {
			t.Fatalf("Unit(%s) = %+v/%v, want two queued commands owned by %s", unitID, unit, ok, ownerID)
		}
		queue := board.Queue(unitID)
		if len(queue) != 2 || queue[0].Kind != "move" || queue[1].Kind != "attack" {
			t.Fatalf("Queue(%s) = %+v, want move then attack", unitID, queue)
		}
		if queue[0].Position != 0 || queue[1].Position != 1 {
			t.Fatalf("Queue(%s) positions = %+v, want 0 and 1", unitID, queue)
		}
	}
	if got := board.Generation(); got != 7 {
		t.Fatalf("Generation() = %d, want 7 after six spawns", got)
	}
	if got := board.Revision(); got != 18 {
		t.Fatalf("Revision() = %d, want 18 after six spawns and twelve insertions", got)
	}
	stats := board.Stats()
	if stats.Units != 6 || stats.Alive != 6 || stats.Queued != 12 || stats.Enqueued != 12 || stats.Rejected != 0 || stats.Revision != 18 {
		t.Fatalf("Stats() = %+v, want six independent units and twelve commands", stats)
	}
	for index := 0; index < 6; index++ {
		unitID := fmt.Sprintf("unit-%d", index)
		if _, err := board.Order(unitID); err != nil {
			t.Fatalf("Order(%s): %v", unitID, err)
		}
	}
	stats = board.Stats()
	if stats.Executed != 6 || stats.Queued != 6 || stats.Revision != 24 {
		t.Fatalf("Stats() after the orders = %+v, want six executions and six commands left", stats)
	}
}
