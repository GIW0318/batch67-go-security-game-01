package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-housing-furniture-place"
)

func testHousingConfig() impl.HousingConfig {
	return impl.HousingConfig{
		MaxRooms:         6,
		MaxFurniture:     10,
		MaxPiecesPerRoom: 4,
		MaxWidth:         8,
		MaxHeight:        8,
	}
}

func newTestLayout(t *testing.T, cfg impl.HousingConfig) *impl.HousingLayout {
	t.Helper()
	return impl.NewHousingLayout(cfg)
}

func createRoom(t *testing.T, h *impl.HousingLayout, id string, width, height int) impl.Room {
	t.Helper()
	room, err := h.CreateRoom(id, width, height)
	if err != nil {
		t.Fatalf("CreateRoom(%q) failed: %v", id, err)
	}
	return room
}

func addFurniture(t *testing.T, h *impl.HousingLayout, id, kind string, width, height int) impl.Furniture {
	t.Helper()
	piece, err := h.AddFurniture(id, kind, width, height)
	if err != nil {
		t.Fatalf("AddFurniture(%q) failed: %v", id, err)
	}
	return piece
}

func TestNewHousingLayoutStartsEmpty(t *testing.T) {
	h := newTestLayout(t, testHousingConfig())
	if got := h.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := len(h.Rooms()); got != 0 {
		t.Fatalf("len(Rooms()) = %d, want 0", got)
	}
	room := createRoom(t, h, "room-1", 5, 4)
	if room.ID != "room-1" || room.Width != 5 || room.Height != 4 || room.Pieces != 0 || room.Generation == 0 {
		t.Fatalf("room = %+v, want an empty five-by-four room", room)
	}
	if got := h.FreeCells("room-1"); got != 20 {
		t.Fatalf("FreeCells() = %d, want 20", got)
	}
	if stats := h.Stats(); stats.Rooms != 1 || stats.Furniture != 0 || stats.Occupied != 0 {
		t.Fatalf("stats = %+v, want one empty room", stats)
	}
}

func TestConfigureReplacesHousingLimits(t *testing.T) {
	h := newTestLayout(t, testHousingConfig())
	cfg := impl.HousingConfig{MaxRooms: 10, MaxFurniture: 20, MaxPiecesPerRoom: 8, MaxWidth: 12, MaxHeight: 10}
	if err := h.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := h.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 8; i++ {
		addFurniture(t, h, fmt.Sprintf("piece-cfg-%d", i), "chair", 1, 1)
	}
	if got := h.Usage(); got != 8 {
		t.Fatalf("Usage() = %d, want 8 furniture entries", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	h := newTestLayout(t, testHousingConfig())
	cases := []impl.HousingConfig{
		{MaxRooms: 0, MaxFurniture: 10, MaxPiecesPerRoom: 4, MaxWidth: 8, MaxHeight: 8},
		{MaxRooms: 6, MaxFurniture: 0, MaxPiecesPerRoom: 4, MaxWidth: 8, MaxHeight: 8},
		{MaxRooms: 6, MaxFurniture: 10, MaxPiecesPerRoom: 0, MaxWidth: 8, MaxHeight: 8},
		{MaxRooms: 6, MaxFurniture: 10, MaxPiecesPerRoom: 4, MaxWidth: 0, MaxHeight: 8},
		{MaxRooms: 6, MaxFurniture: 10, MaxPiecesPerRoom: 4, MaxWidth: 8, MaxHeight: 0},
	}
	for i, cfg := range cases {
		if err := h.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := h.Config(); got != testHousingConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestCreateRoomRecordsDimensions(t *testing.T) {
	h := newTestLayout(t, testHousingConfig())
	createRoom(t, h, "room-a", 6, 4)
	room, ok := h.Room("room-a")
	if !ok || room.Width != 6 || room.Height != 4 || room.Generation == 0 {
		t.Fatalf("room = %+v/%v, want the six-by-four room", room, ok)
	}
	if rooms := h.Rooms(); len(rooms) != 1 || rooms[0] != "room-a" {
		t.Fatalf("Rooms() = %v, want [room-a]", rooms)
	}
	if got := h.RoomGeneration("room-a"); got == 0 {
		t.Fatalf("RoomGeneration() = 0, want a generation")
	}
}

func TestPlaceOccupiesCells(t *testing.T) {
	h := newTestLayout(t, testHousingConfig())
	createRoom(t, h, "room-a", 6, 4)
	addFurniture(t, h, "piece-a", "bed", 2, 1)
	piece, err := h.Place("piece-a", "room-a", 1, 1)
	if err != nil {
		t.Fatalf("Place failed: %v", err)
	}
	if piece.State != impl.FurniturePlaced || piece.Room != "room-a" || piece.X != 1 || piece.Y != 1 || piece.Generation == 0 {
		t.Fatalf("piece = %+v, want the bed placed at (1,1)", piece)
	}
	for _, cell := range [][2]int{{1, 1}, {2, 1}} {
		if id, ok := h.CellAt("room-a", cell[0], cell[1]); !ok || id != "piece-a" {
			t.Fatalf("cell %v = %q/%v, want piece-a", cell, id, ok)
		}
	}
	if got := h.Occupied("room-a"); got != 2 {
		t.Fatalf("Occupied() = %d, want 2", got)
	}
	if got := h.FreeCells("room-a"); got != 22 {
		t.Fatalf("FreeCells() = %d, want 22", got)
	}
	if got := h.RoomPieces("room-a"); got != 1 {
		t.Fatalf("RoomPieces() = %d, want 1", got)
	}
	if stats := h.Stats(); stats.Placed != 1 || stats.Occupied != 2 || stats.Places != 1 {
		t.Fatalf("stats = %+v, want one placed piece occupying two cells", stats)
	}
}

func TestMoveFreesOldCells(t *testing.T) {
	h := newTestLayout(t, testHousingConfig())
	createRoom(t, h, "room-a", 6, 4)
	addFurniture(t, h, "piece-a", "sofa", 2, 2)
	if _, err := h.Place("piece-a", "room-a", 0, 0); err != nil {
		t.Fatalf("Place failed: %v", err)
	}
	moved, err := h.Move("piece-a", "room-a", 3, 1)
	if err != nil {
		t.Fatalf("Move failed: %v", err)
	}
	if moved.X != 3 || moved.Y != 1 {
		t.Fatalf("piece = %+v, want the sofa at (3,1)", moved)
	}
	if id, ok := h.CellAt("room-a", 0, 0); !ok || id != "" {
		t.Fatalf("old cell (0,0) = %q/%v, want empty", id, ok)
	}
	if id, ok := h.CellAt("room-a", 3, 1); !ok || id != "piece-a" {
		t.Fatalf("new cell (3,1) = %q/%v, want piece-a", id, ok)
	}
	if got := h.Occupied("room-a"); got != 4 {
		t.Fatalf("Occupied() = %d, want 4", got)
	}
	if stats := h.Stats(); stats.Moves != 1 || stats.Placed != 1 {
		t.Fatalf("stats = %+v, want one move", stats)
	}
}

func TestStoreFreesCells(t *testing.T) {
	h := newTestLayout(t, testHousingConfig())
	createRoom(t, h, "room-a", 4, 4)
	addFurniture(t, h, "piece-a", "table", 1, 1)
	if _, err := h.Place("piece-a", "room-a", 2, 2); err != nil {
		t.Fatalf("Place failed: %v", err)
	}
	stored, err := h.Store("piece-a")
	if err != nil {
		t.Fatalf("Store failed: %v", err)
	}
	if stored.State != impl.FurnitureStored || stored.Room != "" {
		t.Fatalf("piece = %+v, want the stored state with no room", stored)
	}
	if got := h.Occupied("room-a"); got != 0 {
		t.Fatalf("Occupied() = %d, want 0", got)
	}
	if _, err := h.Place("piece-a", "room-a", 0, 0); err != nil {
		t.Fatalf("re-place after store failed: %v", err)
	}
	if stats := h.Stats(); stats.Stores != 1 || stats.Places != 2 {
		t.Fatalf("stats = %+v, want one store and two placements", stats)
	}
}

func TestCreateRejectsDuplicateIdentity(t *testing.T) {
	h := newTestLayout(t, testHousingConfig())
	createRoom(t, h, "room-a", 4, 4)
	if _, err := h.CreateRoom("room-a", 5, 5); !errors.Is(err, impl.ErrRoomExists) {
		t.Fatalf("duplicate room error = %v, want ErrRoomExists", err)
	}
	addFurniture(t, h, "piece-a", "chair", 1, 1)
	if _, err := h.AddFurniture("piece-a", "table", 2, 2); !errors.Is(err, impl.ErrFurnitureExists) {
		t.Fatalf("duplicate furniture error = %v, want ErrFurnitureExists", err)
	}
	if got := h.Usage(); got != 1 {
		t.Fatalf("Usage() = %d, want 1", got)
	}
}

func TestPlaceRejectsOutOfBounds(t *testing.T) {
	h := newTestLayout(t, testHousingConfig())
	createRoom(t, h, "room-a", 4, 4)
	addFurniture(t, h, "piece-a", "bed", 3, 2)
	if _, err := h.Place("piece-a", "room-a", 2, 0); !errors.Is(err, impl.ErrOutOfBounds) {
		t.Fatalf("right overflow error = %v, want ErrOutOfBounds", err)
	}
	if _, err := h.Place("piece-a", "room-a", 0, 3); !errors.Is(err, impl.ErrOutOfBounds) {
		t.Fatalf("bottom overflow error = %v, want ErrOutOfBounds", err)
	}
	if _, err := h.Place("piece-a", "room-a", -1, 0); !errors.Is(err, impl.ErrOutOfBounds) {
		t.Fatalf("negative coordinate error = %v, want ErrOutOfBounds", err)
	}
	if got := h.RoomPieces("room-a"); got != 0 {
		t.Fatalf("RoomPieces() = %d, want 0", got)
	}
}

func TestPlaceRejectsOccupiedCells(t *testing.T) {
	h := newTestLayout(t, testHousingConfig())
	createRoom(t, h, "room-a", 5, 5)
	addFurniture(t, h, "piece-a", "bed", 2, 2)
	addFurniture(t, h, "piece-b", "table", 2, 2)
	if _, err := h.Place("piece-a", "room-a", 1, 1); err != nil {
		t.Fatalf("Place failed: %v", err)
	}
	if _, err := h.Place("piece-b", "room-a", 2, 2); !errors.Is(err, impl.ErrCellOccupied) {
		t.Fatalf("overlap error = %v, want ErrCellOccupied", err)
	}
	if got := h.Occupied("room-a"); got != 4 {
		t.Fatalf("Occupied() = %d, want the first piece only", got)
	}
	if _, err := h.Move("piece-a", "room-a", 4, 4); !errors.Is(err, impl.ErrOutOfBounds) {
		t.Fatalf("move out of bounds error = %v, want ErrOutOfBounds", err)
	}
	if id, _ := h.CellAt("room-a", 1, 1); id != "piece-a" {
		t.Fatalf("cell (1,1) = %q, want the original piece", id)
	}
}

func TestFurnitureCapacityEnforcedAndReleased(t *testing.T) {
	cfg := testHousingConfig()
	cfg.MaxFurniture = 2
	h := newTestLayout(t, cfg)
	addFurniture(t, h, "piece-a", "chair", 1, 1)
	addFurniture(t, h, "piece-b", "chair", 1, 1)
	if _, err := h.AddFurniture("piece-c", "chair", 1, 1); !errors.Is(err, impl.ErrFurnitureCap) {
		t.Fatalf("furniture over capacity error = %v, want ErrFurnitureCap", err)
	}
	if err := h.RemoveFurniture("piece-a"); err != nil {
		t.Fatalf("RemoveFurniture failed: %v", err)
	}
	addFurniture(t, h, "piece-c", "chair", 1, 1)
	if got := h.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2", got)
	}
}

func TestRoomPieceCapEnforced(t *testing.T) {
	cfg := testHousingConfig()
	cfg.MaxPiecesPerRoom = 2
	h := newTestLayout(t, cfg)
	createRoom(t, h, "room-a", 6, 6)
	addFurniture(t, h, "piece-a", "chair", 1, 1)
	addFurniture(t, h, "piece-b", "chair", 1, 1)
	addFurniture(t, h, "piece-c", "chair", 1, 1)
	if _, err := h.Place("piece-a", "room-a", 0, 0); err != nil {
		t.Fatalf("Place failed: %v", err)
	}
	if _, err := h.Place("piece-b", "room-a", 1, 0); err != nil {
		t.Fatalf("Place failed: %v", err)
	}
	if _, err := h.Place("piece-c", "room-a", 2, 0); !errors.Is(err, impl.ErrRoomFull) {
		t.Fatalf("room piece cap error = %v, want ErrRoomFull", err)
	}
	if got := h.RoomPieces("room-a"); got != 2 {
		t.Fatalf("RoomPieces() = %d, want 2", got)
	}
}

func TestSnapshotRestoresPlacementAndOccupancy(t *testing.T) {
	h := newTestLayout(t, testHousingConfig())
	createRoom(t, h, "room-a", 6, 4)
	addFurniture(t, h, "piece-a", "bed", 2, 1)
	addFurniture(t, h, "piece-b", "chair", 1, 1)
	if _, err := h.Place("piece-a", "room-a", 1, 1); err != nil {
		t.Fatalf("Place failed: %v", err)
	}
	if _, err := h.Place("piece-b", "room-a", 4, 2); err != nil {
		t.Fatalf("Place failed: %v", err)
	}
	data, err := h.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewHousingLayout(testHousingConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if piece, ok := restored.Furniture("piece-a"); !ok || piece.X != 1 || piece.Y != 1 || piece.State != impl.FurniturePlaced {
		t.Fatalf("restored piece = %+v/%v, want the bed at (1,1)", piece, ok)
	}
	if id, ok := restored.CellAt("room-a", 2, 1); !ok || id != "piece-a" {
		t.Fatalf("restored cell = %q/%v, want piece-a", id, ok)
	}
	if got := restored.Occupied("room-a"); got != 3 {
		t.Fatalf("restored occupied = %d, want 3", got)
	}
	if _, err := restored.Move("piece-b", "room-a", 5, 3); err != nil {
		t.Fatalf("Move after restore failed: %v", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	h := newTestLayout(t, testHousingConfig())
	createRoom(t, h, "room-a", 4, 4)
	addFurniture(t, h, "piece-a", "chair", 1, 1)
	if _, err := h.Place("piece-a", "room-a", 0, 0); err != nil {
		t.Fatalf("Place failed: %v", err)
	}
	data, err := h.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := h.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := h.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := h.Restore([]byte("{not-housing")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if id, _ := h.CellAt("room-a", 0, 0); id != "piece-a" {
		t.Fatalf("cell after rejected restore = %q, want piece-a", id)
	}
}

func TestConcurrentPlaceDifferentRooms(t *testing.T) {
	cfg := testHousingConfig()
	cfg.MaxRooms = 16
	cfg.MaxFurniture = 16
	h := newTestLayout(t, cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		createRoom(t, h, fmt.Sprintf("room-c%02d", i), 4, 4)
		addFurniture(t, h, fmt.Sprintf("piece-c%02d", i), "chair", 1, 1)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = h.Place(fmt.Sprintf("piece-c%02d", i), fmt.Sprintf("room-c%02d", i), 1, 1)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("place %d failed: %v", i, err)
		}
	}
	if got := h.Stats().Placed; got != workers {
		t.Fatalf("Stats().Placed = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if id, ok := h.CellAt(fmt.Sprintf("room-c%02d", i), 1, 1); !ok || id != fmt.Sprintf("piece-c%02d", i) {
			t.Fatalf("room %d cell = %q/%v, want its own piece", i, id, ok)
		}
	}
}
