package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-housing-furniture-index"
)

func testHousingConfig() impl.HousingConfig {
	return impl.HousingConfig{
		MaxHouses:         64,
		MaxSlotsPerHouse:  4,
		MaxPiecesPerKind:  8,
		MaxPiecesPerOwner: 16,
		SweepBudget:       16,
		LeaseWindow:       3,
	}
}

func newHousingIndex(t *testing.T) *impl.HousingFurnitureIndex {
	t.Helper()
	return impl.NewHousingFurnitureIndex(testHousingConfig())
}

func mustRegisterHouse(t *testing.T, index *impl.HousingFurnitureIndex, houseID, ownerID, zoneID string, slots int) impl.House {
	t.Helper()
	house, err := index.RegisterHouse(impl.HouseRequest{
		HouseID: houseID,
		OwnerID: ownerID,
		ZoneID:  zoneID,
		Slots:   slots,
	})
	if err != nil {
		t.Fatalf("RegisterHouse(%s, %s, %s, %d): %v", houseID, ownerID, zoneID, slots, err)
	}
	return house
}

func mustPlacePiece(t *testing.T, index *impl.HousingFurnitureIndex, pieceID, houseID, kindID, name string) impl.Placement {
	t.Helper()
	placement, err := index.PlacePiece(impl.PieceSpec{
		PieceID: pieceID,
		HouseID: houseID,
		KindID:  kindID,
		Name:    name,
	})
	if err != nil {
		t.Fatalf("PlacePiece(%s, %s, %s, %s): %v", pieceID, houseID, kindID, name, err)
	}
	return placement
}

func TestNewHousingIndexReportsEmptyState(t *testing.T) {
	index := newHousingIndex(t)
	if got := index.Config(); got != testHousingConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testHousingConfig())
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh index", got)
	}
	if _, ok := index.House("house-1"); ok {
		t.Fatal("House reported a house that was never registered")
	}
	if got := index.Houses(); len(got) != 0 {
		t.Fatalf("Houses() = %+v, want no houses", got)
	}
	if _, ok := index.Piece("piece-1"); ok {
		t.Fatal("Piece reported a piece that was never placed")
	}
	if got := index.PiecesIn("house-1"); len(got) != 0 {
		t.Fatalf("PiecesIn(house-1) = %+v, want no pieces", got)
	}
	if got := index.PiecesOfKind("chair"); len(got) != 0 {
		t.Fatalf("PiecesOfKind(chair) = %+v, want no pieces", got)
	}
	if got := index.KindCount("chair"); got != 0 {
		t.Fatalf("KindCount(chair) = %d, want 0", got)
	}
	if got := index.Kinds(); len(got) != 0 {
		t.Fatalf("Kinds() = %+v, want no kinds", got)
	}
	if got := index.Occupancy("house-1"); got != 0 {
		t.Fatalf("Occupancy(house-1) = %d, want 0", got)
	}
	if got := index.Pending("owner-1"); got != 0 {
		t.Fatalf("Pending(owner-1) = %d, want 0", got)
	}
	if got := index.OwnerUsage("owner-1"); got != 0 {
		t.Fatalf("OwnerUsage(owner-1) = %d, want 0", got)
	}
	stats := index.Stats()
	if stats.Houses != 0 || stats.Pieces != 0 || stats.Owners != 0 || stats.Kinds != 0 || stats.Slots != 0 {
		t.Fatalf("Stats() = %+v, want an empty index", stats)
	}
	if stats.Registered != 0 || stats.Placed != 0 || stats.Removed != 0 || stats.Moved != 0 {
		t.Fatalf("Stats() = %+v, want zero activity counters", stats)
	}
	if stats.Renewed != 0 || stats.Evicted != 0 || stats.Released != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want zero lifecycle counters", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
	first := mustRegisterHouse(t, index, "house-1", "owner-1", "zone-1", 2)
	if first.HouseID != "house-1" || first.OwnerID != "owner-1" || first.ZoneID != "zone-1" {
		t.Fatalf("first house = %+v, want the registered identity", first)
	}
	if first.Slots != 2 || first.Occupied != 0 || first.Sequence != 1 || first.LeaseUntil != 4 || first.Generation != 1 {
		t.Fatalf("first house = %+v, want an empty house leased until generation 4", first)
	}
}

func TestConfigureShrinksHousingHeadroom(t *testing.T) {
	index := newHousingIndex(t)
	tight := testHousingConfig()
	tight.MaxHouses = 2
	if err := index.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := index.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := index.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	first := mustRegisterHouse(t, index, "house-1", "owner-1", "zone-1", 2)
	mustRegisterHouse(t, index, "house-2", "owner-1", "zone-1", 2)
	if _, err := index.RegisterHouse(impl.HouseRequest{HouseID: "house-3", OwnerID: "owner-1", ZoneID: "zone-1", Slots: 2}); !errors.Is(err, impl.ErrHouseLimit) {
		t.Fatalf("RegisterHouse past the configured headroom = %v, want ErrHouseLimit", err)
	}
	if got := index.Pending("owner-1"); got != 2 {
		t.Fatalf("Pending(owner-1) = %d, want 2", got)
	}
	if stats := index.Stats(); stats.Houses != 2 || stats.Registered != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two houses and one rejection", stats)
	}
	if err := index.ExpireHouse("house-1"); err != nil {
		t.Fatalf("ExpireHouse: %v", err)
	}
	third := mustRegisterHouse(t, index, "house-3", "owner-1", "zone-1", 2)
	if third.HouseID != "house-3" || third.Sequence != 3 {
		t.Fatalf("third house = %+v, want house-3 at sequence 3", third)
	}
	if first.Sequence != 1 {
		t.Fatalf("first house sequence = %d, want 1", first.Sequence)
	}
	if got := index.HouseCount(); got != 2 {
		t.Fatalf("HouseCount() = %d, want the freed slot reused", got)
	}
	if got := index.Pending("owner-1"); got != 2 {
		t.Fatalf("Pending(owner-1) = %d, want 2 live houses", got)
	}
	stats := index.Stats()
	if stats.Houses != 2 || stats.Evicted != 1 || stats.Registered != 3 {
		t.Fatalf("Stats() = %+v, want two live houses after one eviction", stats)
	}
}

func TestConfigureRejectsInvalidHousingBounds(t *testing.T) {
	index := newHousingIndex(t)
	base := index.Config()
	invalid := []impl.HousingConfig{
		{MaxHouses: 0, MaxSlotsPerHouse: 4, MaxPiecesPerKind: 8, MaxPiecesPerOwner: 16, SweepBudget: 16, LeaseWindow: 3},
		{MaxHouses: 64, MaxSlotsPerHouse: 0, MaxPiecesPerKind: 8, MaxPiecesPerOwner: 16, SweepBudget: 16, LeaseWindow: 3},
		{MaxHouses: 64, MaxSlotsPerHouse: 4, MaxPiecesPerKind: 0, MaxPiecesPerOwner: 16, SweepBudget: 16, LeaseWindow: 3},
		{MaxHouses: 64, MaxSlotsPerHouse: 4, MaxPiecesPerKind: 8, MaxPiecesPerOwner: 0, SweepBudget: 16, LeaseWindow: 3},
		{MaxHouses: 64, MaxSlotsPerHouse: 4, MaxPiecesPerKind: 8, MaxPiecesPerOwner: 16, SweepBudget: 0, LeaseWindow: 3},
		{MaxHouses: 64, MaxSlotsPerHouse: 4, MaxPiecesPerKind: 8, MaxPiecesPerOwner: 16, SweepBudget: 16, LeaseWindow: 0},
	}
	for i, cfg := range invalid {
		if err := index.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := index.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := index.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if got := index.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration() = %d, want 2", got)
	}
	if got := index.Generation(); got != 2 {
		t.Fatalf("Generation() after rotation = %d, want 2", got)
	}
}

func TestRegisterHouseValidatesRequest(t *testing.T) {
	index := newHousingIndex(t)
	invalid := []impl.HouseRequest{
		{HouseID: "", OwnerID: "owner-1", ZoneID: "zone-1", Slots: 2},
		{HouseID: "house-1", OwnerID: "", ZoneID: "zone-1", Slots: 2},
		{HouseID: "house-1", OwnerID: "owner-1", ZoneID: "", Slots: 2},
		{HouseID: "house-1", OwnerID: "owner-1", ZoneID: "zone-1", Slots: 0},
		{HouseID: "house-1", OwnerID: "owner-1", ZoneID: "zone-1", Slots: 5},
	}
	for i, req := range invalid {
		if _, err := index.RegisterHouse(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterHouse(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	house := mustRegisterHouse(t, index, "house-1", "owner-1", "zone-1", 2)
	if house.Slots != 2 {
		t.Fatalf("house slots = %d, want 2", house.Slots)
	}
	if _, err := index.RegisterHouse(impl.HouseRequest{HouseID: "house-1", OwnerID: "owner-2", ZoneID: "zone-1", Slots: 2}); !errors.Is(err, impl.ErrHouseExists) {
		t.Fatalf("duplicate RegisterHouse = %v, want ErrHouseExists", err)
	}
	stats := index.Stats()
	if stats.Registered != 1 || stats.Houses != 1 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want one house and six rejections", stats)
	}
}

func TestPlacePieceFillsSlotAndKindIndex(t *testing.T) {
	index := newHousingIndex(t)
	mustRegisterHouse(t, index, "house-1", "owner-1", "zone-1", 2)
	placement := mustPlacePiece(t, index, "piece-1", "house-1", "chair", "oak-chair")
	if placement.PieceID != "piece-1" || placement.HouseID != "house-1" || placement.KindID != "chair" || placement.Name != "oak-chair" {
		t.Fatalf("placement = %+v, want the placed identity", placement)
	}
	if placement.Slot != 0 || placement.Generation != 1 {
		t.Fatalf("placement = %+v, want slot 0 at generation 1", placement)
	}
	if got := index.Occupancy("house-1"); got != 1 {
		t.Fatalf("Occupancy(house-1) = %d, want 1", got)
	}
	if stored, ok := index.House("house-1"); !ok || stored.Occupied != 1 {
		t.Fatalf("House(house-1) = %+v/%v, want one occupied slot", stored, ok)
	}
	if stored, ok := index.Piece("piece-1"); !ok || stored.Slot != 0 {
		t.Fatalf("Piece(piece-1) = %+v/%v, want the stored placement", stored, ok)
	}
	if pieces := index.PiecesIn("house-1"); len(pieces) != 1 || pieces[0].PieceID != "piece-1" {
		t.Fatalf("PiecesIn(house-1) = %+v, want piece-1", pieces)
	}
	if pieces := index.PiecesOfKind("chair"); len(pieces) != 1 || pieces[0].PieceID != "piece-1" {
		t.Fatalf("PiecesOfKind(chair) = %+v, want piece-1", pieces)
	}
	if got := index.KindCount("chair"); got != 1 {
		t.Fatalf("KindCount(chair) = %d, want 1", got)
	}
	kinds := index.Kinds()
	if len(kinds) != 1 || kinds[0].KindID != "chair" || kinds[0].Pieces != 1 || kinds[0].Houses != 1 {
		t.Fatalf("Kinds() = %+v, want one chair kind in one house", kinds)
	}
	stats := index.Stats()
	if stats.Houses != 1 || stats.Pieces != 1 || stats.Kinds != 1 || stats.Slots != 2 || stats.Owners != 1 {
		t.Fatalf("Stats() = %+v, want one house with one piece over two slots", stats)
	}
	if stats.Placed != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one placement and no rejection", stats)
	}
}

func TestKindQuotaStopsFurtherPieces(t *testing.T) {
	cfg := testHousingConfig()
	cfg.MaxPiecesPerKind = 2
	index := impl.NewHousingFurnitureIndex(cfg)
	mustRegisterHouse(t, index, "house-1", "owner-1", "zone-1", 2)
	mustRegisterHouse(t, index, "house-2", "owner-1", "zone-1", 2)
	mustPlacePiece(t, index, "piece-1", "house-1", "chair", "oak-chair")
	mustPlacePiece(t, index, "piece-2", "house-2", "chair", "pine-chair")
	if _, err := index.PlacePiece(impl.PieceSpec{PieceID: "piece-3", HouseID: "house-2", KindID: "chair", Name: "steel-chair"}); !errors.Is(err, impl.ErrPieceLimit) {
		t.Fatalf("third chair placement = %v, want ErrPieceLimit", err)
	}
	if got := index.KindCount("chair"); got != 2 {
		t.Fatalf("KindCount(chair) = %d, want the two retained pieces", got)
	}
	table := mustPlacePiece(t, index, "piece-4", "house-2", "table", "round-table")
	if table.Slot != 1 || table.KindID != "table" {
		t.Fatalf("table placement = %+v, want slot 1 for a fresh kind", table)
	}
	if got := len(index.Kinds()); got != 2 {
		t.Fatalf("Kinds() length = %d, want 2", got)
	}
	if stats := index.Stats(); stats.Placed != 3 || stats.Rejected != 1 || stats.Pieces != 3 {
		t.Fatalf("Stats() = %+v, want three placements and one rejection", stats)
	}
}

func TestPlacePieceRejectsUnknownAndDuplicate(t *testing.T) {
	index := newHousingIndex(t)
	mustRegisterHouse(t, index, "house-1", "owner-1", "zone-1", 2)
	if _, err := index.PlacePiece(impl.PieceSpec{PieceID: "piece-0", HouseID: "house-9", KindID: "chair", Name: "lost-chair"}); !errors.Is(err, impl.ErrHouseMissing) {
		t.Fatalf("placement into an unknown house = %v, want ErrHouseMissing", err)
	}
	mustPlacePiece(t, index, "piece-1", "house-1", "chair", "oak-chair")
	if _, err := index.PlacePiece(impl.PieceSpec{PieceID: "piece-1", HouseID: "house-1", KindID: "table", Name: "second-table"}); !errors.Is(err, impl.ErrPieceExists) {
		t.Fatalf("duplicate piece placement = %v, want ErrPieceExists", err)
	}
	mustPlacePiece(t, index, "piece-2", "house-1", "table", "round-table")
	if _, err := index.PlacePiece(impl.PieceSpec{PieceID: "piece-3", HouseID: "house-1", KindID: "bench", Name: "spare-bench"}); !errors.Is(err, impl.ErrSlotLimit) {
		t.Fatalf("placement into a full house = %v, want ErrSlotLimit", err)
	}
	if got := index.Occupancy("house-1"); got != 2 {
		t.Fatalf("Occupancy(house-1) = %d, want 2", got)
	}
	if _, ok := index.Piece("piece-3"); ok {
		t.Fatal("Piece reported a placement that was rejected")
	}
	if got := index.KindCount("bench"); got != 0 {
		t.Fatalf("KindCount(bench) = %d, want 0", got)
	}
	if stats := index.Stats(); stats.Placed != 2 || stats.Rejected != 3 || stats.Pieces != 2 {
		t.Fatalf("Stats() = %+v, want two placements and three rejections", stats)
	}
}

func TestRemovePieceFreesSlotAndKind(t *testing.T) {
	index := newHousingIndex(t)
	mustRegisterHouse(t, index, "house-1", "owner-1", "zone-1", 2)
	mustPlacePiece(t, index, "piece-1", "house-1", "chair", "oak-chair")
	mustPlacePiece(t, index, "piece-2", "house-1", "chair", "pine-chair")
	if err := index.RemovePiece("piece-1"); err != nil {
		t.Fatalf("RemovePiece: %v", err)
	}
	if _, ok := index.Piece("piece-1"); ok {
		t.Fatal("Piece still reports a removed placement")
	}
	if got := index.Occupancy("house-1"); got != 1 {
		t.Fatalf("Occupancy(house-1) = %d, want 1", got)
	}
	if got := index.KindCount("chair"); got != 1 {
		t.Fatalf("KindCount(chair) = %d, want 1", got)
	}
	if err := index.RemovePiece("piece-1"); !errors.Is(err, impl.ErrPieceMissing) {
		t.Fatalf("repeated RemovePiece = %v, want ErrPieceMissing", err)
	}
	replacement := mustPlacePiece(t, index, "piece-3", "house-1", "chair", "steel-chair")
	if replacement.Slot != 0 {
		t.Fatalf("replacement slot = %d, want the freed slot 0", replacement.Slot)
	}
	stats := index.Stats()
	if stats.Pieces != 2 || stats.Removed != 1 || stats.Placed != 3 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two live pieces and one removal", stats)
	}
}

func TestMovePieceBetweenOwnedHouses(t *testing.T) {
	index := newHousingIndex(t)
	mustRegisterHouse(t, index, "house-1", "owner-1", "zone-1", 2)
	mustRegisterHouse(t, index, "house-2", "owner-1", "zone-1", 2)
	mustRegisterHouse(t, index, "house-3", "owner-2", "zone-2", 2)
	mustPlacePiece(t, index, "piece-1", "house-1", "chair", "oak-chair")
	mustPlacePiece(t, index, "piece-2", "house-1", "chair", "pine-chair")
	moved, err := index.MovePiece("piece-1", "house-2")
	if err != nil {
		t.Fatalf("MovePiece: %v", err)
	}
	if moved.HouseID != "house-2" || moved.Slot != 0 || moved.KindID != "chair" {
		t.Fatalf("moved piece = %+v, want the chair in house-2 slot 0", moved)
	}
	if got := index.Occupancy("house-1"); got != 1 {
		t.Fatalf("Occupancy(house-1) = %d, want 1", got)
	}
	if got := index.Occupancy("house-2"); got != 1 {
		t.Fatalf("Occupancy(house-2) = %d, want 1", got)
	}
	if got := index.KindCount("chair"); got != 2 {
		t.Fatalf("KindCount(chair) = %d, want 2 after a move", got)
	}
	kinds := index.Kinds()
	if len(kinds) != 1 || kinds[0].Houses != 2 {
		t.Fatalf("Kinds() = %+v, want one chair kind spread over two houses", kinds)
	}
	if _, err := index.MovePiece("piece-1", "house-3"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("move to another owner's house = %v, want ErrInvalidArgument", err)
	}
	if _, err := index.MovePiece("piece-1", "house-9"); !errors.Is(err, impl.ErrHouseMissing) {
		t.Fatalf("move to an unknown house = %v, want ErrHouseMissing", err)
	}
	if stats := index.Stats(); stats.Moved != 1 || stats.Pieces != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one move and two rejections", stats)
	}
}

func TestRenewLeaseExtendsDeadline(t *testing.T) {
	index := newHousingIndex(t)
	house := mustRegisterHouse(t, index, "house-1", "owner-1", "zone-1", 2)
	if house.LeaseUntil != 4 {
		t.Fatalf("initial LeaseUntil = %d, want 4", house.LeaseUntil)
	}
	if got := index.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration() = %d, want 2", got)
	}
	renewed, err := index.RenewLease("house-1")
	if err != nil {
		t.Fatalf("RenewLease: %v", err)
	}
	if renewed.LeaseUntil != 5 || renewed.Generation != 2 {
		t.Fatalf("renewed house = %+v, want a lease until generation 5", renewed)
	}
	if _, err := index.RenewLease("house-9"); !errors.Is(err, impl.ErrHouseMissing) {
		t.Fatalf("renewal of an unknown house = %v, want ErrHouseMissing", err)
	}
	if got := index.RotateGeneration(); got != 3 {
		t.Fatalf("RotateGeneration() = %d, want 3", got)
	}
	if got := index.RotateGeneration(); got != 4 {
		t.Fatalf("RotateGeneration() = %d, want 4", got)
	}
	if got := index.RotateGeneration(); got != 5 {
		t.Fatalf("RotateGeneration() = %d, want 5", got)
	}
	if _, err := index.RenewLease("house-1"); !errors.Is(err, impl.ErrHouseExpired) {
		t.Fatalf("renewal after the lease ran out = %v, want ErrHouseExpired", err)
	}
	if stats := index.Stats(); stats.Renewed != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one renewal and two rejections", stats)
	}
}

func TestOwnerBudgetLimitsPlacements(t *testing.T) {
	cfg := testHousingConfig()
	cfg.MaxPiecesPerOwner = 2
	index := impl.NewHousingFurnitureIndex(cfg)
	mustRegisterHouse(t, index, "house-1", "owner-1", "zone-1", 4)
	mustPlacePiece(t, index, "piece-1", "house-1", "chair", "oak-chair")
	mustPlacePiece(t, index, "piece-2", "house-1", "table", "round-table")
	if _, err := index.PlacePiece(impl.PieceSpec{PieceID: "piece-3", HouseID: "house-1", KindID: "bench", Name: "spare-bench"}); !errors.Is(err, impl.ErrOwnerLimit) {
		t.Fatalf("placement past the owner budget = %v, want ErrOwnerLimit", err)
	}
	if got := index.OwnerUsage("owner-1"); got != 2 {
		t.Fatalf("OwnerUsage(owner-1) = %d, want 2", got)
	}
	if err := index.SetOwnerLimit("owner-1", 3); err != nil {
		t.Fatalf("SetOwnerLimit: %v", err)
	}
	mustPlacePiece(t, index, "piece-3", "house-1", "bench", "spare-bench")
	if got := index.OwnerUsage("owner-1"); got != 3 {
		t.Fatalf("OwnerUsage(owner-1) = %d, want 3", got)
	}
	if err := index.SetOwnerLimit("owner-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetOwnerLimit(0) = %v, want ErrInvalidArgument", err)
	}
	if stats := index.Stats(); stats.Placed != 3 || stats.Rejected != 2 || stats.Pieces != 3 {
		t.Fatalf("Stats() = %+v, want three placements and two rejections", stats)
	}
}

func TestSweepEvictsExpiredHousesWithinBudget(t *testing.T) {
	cfg := testHousingConfig()
	cfg.MaxHouses = 100
	cfg.LeaseWindow = 1
	cfg.SweepBudget = 16
	cfg.MaxPiecesPerKind = 40
	index := impl.NewHousingFurnitureIndex(cfg)
	for i := 0; i < 40; i++ {
		houseID := fmt.Sprintf("house-%02d", i)
		mustRegisterHouse(t, index, houseID, fmt.Sprintf("owner-%02d", i), "zone-1", 1)
		mustPlacePiece(t, index, fmt.Sprintf("piece-%02d", i), houseID, "bench", fmt.Sprintf("bench-%02d", i))
	}
	if got := index.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration() = %d, want 2", got)
	}
	evicted := 0
	released := 0
	rounds := 0
	for evicted < 40 && rounds < 8 {
		report, err := index.Sweep()
		if err != nil {
			t.Fatalf("Sweep round %d: %v", rounds, err)
		}
		if report.Examined < 0 || report.Examined > cfg.SweepBudget {
			t.Fatalf("Sweep round %d examined %d houses, want at most %d", rounds, report.Examined, cfg.SweepBudget)
		}
		if report.Retained != report.Examined-report.Evicted {
			t.Fatalf("Sweep round %d = %+v, want retained to match the inspected remainder", rounds, report)
		}
		if report.BudgetLeft != cfg.SweepBudget-report.Examined {
			t.Fatalf("Sweep round %d left %d of the budget, want %d", rounds, report.BudgetLeft, cfg.SweepBudget-report.Examined)
		}
		evicted += report.Evicted
		released += report.PiecesReleased
		rounds++
	}
	if evicted != 40 || released != 40 {
		t.Fatalf("sweep evicted %d houses and released %d pieces, want 40 and 40", evicted, released)
	}
	if rounds < 3 {
		t.Fatalf("40 houses were swept in %d passes, want at least 3 bounded passes", rounds)
	}
	if got := index.HouseCount(); got != 0 {
		t.Fatalf("HouseCount() = %d, want every expired house evicted", got)
	}
	if got := index.KindCount("bench"); got != 0 {
		t.Fatalf("KindCount(bench) = %d, want every piece released", got)
	}
	if got := index.OwnerUsage("owner-00"); got != 0 {
		t.Fatalf("OwnerUsage(owner-00) = %d, want 0 after eviction", got)
	}
	stats := index.Stats()
	if stats.Houses != 0 || stats.Pieces != 0 || stats.Evicted != 40 || stats.Released != 40 {
		t.Fatalf("Stats() = %+v, want 40 evicted houses and 40 released pieces", stats)
	}
}

func TestSnapshotRestoresHousingIndex(t *testing.T) {
	index := newHousingIndex(t)
	mustRegisterHouse(t, index, "house-1", "owner-1", "zone-1", 2)
	mustRegisterHouse(t, index, "house-2", "owner-1", "zone-1", 2)
	mustPlacePiece(t, index, "piece-1", "house-1", "chair", "oak-chair")
	mustPlacePiece(t, index, "piece-2", "house-2", "table", "round-table")
	data, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewHousingFurnitureIndex(impl.HousingConfig{
		MaxHouses:         4,
		MaxSlotsPerHouse:  1,
		MaxPiecesPerKind:  1,
		MaxPiecesPerOwner: 1,
		SweepBudget:       2,
		LeaseWindow:       9,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testHousingConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.HouseCount(); got != 2 {
		t.Fatalf("HouseCount() after restore = %d, want 2", got)
	}
	if got := fresh.Occupancy("house-1"); got != 1 {
		t.Fatalf("Occupancy(house-1) after restore = %d, want 1", got)
	}
	if got := fresh.KindCount("chair"); got != 1 {
		t.Fatalf("KindCount(chair) after restore = %d, want 1", got)
	}
	if pieces := fresh.PiecesIn("house-2"); len(pieces) != 1 || pieces[0].PieceID != "piece-2" {
		t.Fatalf("PiecesIn(house-2) after restore = %+v, want piece-2", pieces)
	}
	if got := fresh.Pending("owner-1"); got != 2 {
		t.Fatalf("Pending(owner-1) after restore = %d, want 2", got)
	}
	if got := fresh.OwnerUsage("owner-1"); got != 2 {
		t.Fatalf("OwnerUsage(owner-1) after restore = %d, want 2", got)
	}
	added := mustPlacePiece(t, fresh, "piece-3", "house-1", "chair", "pine-chair")
	if added.Slot != 1 || added.Generation != 1 {
		t.Fatalf("placement after restore = %+v, want slot 1 at generation 1", added)
	}
	if got := fresh.KindCount("chair"); got != 2 {
		t.Fatalf("KindCount(chair) after restore and placement = %d, want 2", got)
	}
	stats := fresh.Stats()
	if stats.Houses != 2 || stats.Pieces != 3 || stats.Registered != 2 || stats.Placed != 3 {
		t.Fatalf("Stats() after restore = %+v, want the restored counters to continue", stats)
	}
}

func TestRestoreRejectsUnreadableHousingPayload(t *testing.T) {
	index := newHousingIndex(t)
	mustRegisterHouse(t, index, "house-1", "owner-1", "zone-1", 2)
	mustPlacePiece(t, index, "piece-1", "house-1", "chair", "oak-chair")
	good, err := index.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := index.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if house, ok := index.House("house-1"); !ok || house.Occupied != 1 {
			t.Fatalf("House(house-1) after rejected payload %d = %+v/%v, want the live house", i, house, ok)
		}
		if stored, ok := index.Piece("piece-1"); !ok || stored.Slot != 0 {
			t.Fatalf("Piece(piece-1) after rejected payload %d = %+v/%v, want the live placement", i, stored, ok)
		}
	}
	second := mustPlacePiece(t, index, "piece-2", "house-1", "table", "round-table")
	if second.Slot != 1 {
		t.Fatalf("placement after rejected payloads = %+v, want slot 1", second)
	}
	if stats := index.Stats(); stats.Houses != 1 || stats.Pieces != 2 || stats.Placed != 2 {
		t.Fatalf("Stats() = %+v, want the index still usable", stats)
	}
}

func TestParallelPlacementsForSeparateHouses(t *testing.T) {
	index := newHousingIndex(t)
	const houses = 6
	for i := 0; i < houses; i++ {
		mustRegisterHouse(t, index, fmt.Sprintf("house-%d", i), fmt.Sprintf("owner-%d", i), "zone-1", 1)
	}
	var wg sync.WaitGroup
	failures := make(chan error, houses)
	for i := 0; i < houses; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			_, err := index.PlacePiece(impl.PieceSpec{
				PieceID: fmt.Sprintf("piece-%d", worker),
				HouseID: fmt.Sprintf("house-%d", worker),
				KindID:  fmt.Sprintf("kind-%d", worker),
				Name:    fmt.Sprintf("lamp-%d", worker),
			})
			if err != nil {
				failures <- err
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("PlacePiece: %v", err)
	}
	for i := 0; i < houses; i++ {
		if got := index.Occupancy(fmt.Sprintf("house-%d", i)); got != 1 {
			t.Fatalf("Occupancy(house-%d) = %d, want 1", i, got)
		}
		if pieces := index.PiecesIn(fmt.Sprintf("house-%d", i)); len(pieces) != 1 {
			t.Fatalf("PiecesIn(house-%d) = %+v, want one piece", i, pieces)
		}
		if got := index.KindCount(fmt.Sprintf("kind-%d", i)); got != 1 {
			t.Fatalf("KindCount(kind-%d) = %d, want 1", i, got)
		}
	}
	if got := len(index.Kinds()); got != houses {
		t.Fatalf("Kinds() length = %d, want %d distinct kinds", got, houses)
	}
	for _, summary := range index.Kinds() {
		if summary.Pieces != 1 || summary.Houses != 1 {
			t.Fatalf("Kinds() = %+v, want one piece in one house per kind", summary)
		}
	}
	stats := index.Stats()
	if stats.Houses != houses || stats.Pieces != houses || stats.Placed != houses || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want %d houses with one piece each", stats, houses)
	}
}
