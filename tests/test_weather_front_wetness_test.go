package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-weather-front-wetness"
)

func testWeatherConfig() impl.WeatherConfig {
	return impl.WeatherConfig{
		MaxRegions:   8,
		MaxFronts:    4,
		MaxEntities:  8,
		MaxIntensity: 20,
		DryRate:      3,
		MaxWetness:   100,
		EvictBudget:  2,
	}
}

func newWeatherBoard(t *testing.T, cfg impl.WeatherConfig) *impl.WeatherBoard {
	t.Helper()
	return impl.NewWeatherBoard(cfg)
}

func addWeatherRegion(t *testing.T, board *impl.WeatherBoard, regionID string) impl.RegionView {
	t.Helper()
	view, err := board.AddRegion(regionID)
	if err != nil {
		t.Fatalf("AddRegion(%s): %v", regionID, err)
	}
	return view
}

func addWeatherFront(t *testing.T, board *impl.WeatherBoard, frontID, regionID string, intensity int) impl.FrontView {
	t.Helper()
	view, err := board.AddFront(frontID, regionID, intensity)
	if err != nil {
		t.Fatalf("AddFront(%s, %s, %d): %v", frontID, regionID, intensity, err)
	}
	return view
}

func addWeatherEntity(t *testing.T, board *impl.WeatherBoard, entityID, regionID string, shelter int) impl.EntityView {
	t.Helper()
	view, err := board.AddEntity(entityID, regionID, shelter)
	if err != nil {
		t.Fatalf("AddEntity(%s, %s, %d): %v", entityID, regionID, shelter, err)
	}
	return view
}

func tickWeather(t *testing.T, board *impl.WeatherBoard, ticks int) impl.TickReport {
	t.Helper()
	report, err := board.Tick(ticks)
	if err != nil {
		t.Fatalf("Tick(%d): %v", ticks, err)
	}
	return report
}

func TestNewWeatherBoardStartsEmpty(t *testing.T) {
	cfg := testWeatherConfig()
	board := newWeatherBoard(t, cfg)
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh board", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh board", got)
	}
	stats := board.Stats()
	if stats.Regions != 0 || stats.Fronts != 0 || stats.Entities != 0 || stats.Revision != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty board at generation 1", stats)
	}
	if _, ok := board.Region("region-a"); ok {
		t.Fatal("Region reported a region that was never registered")
	}
	if got := board.Regions(); len(got) != 0 {
		t.Fatalf("Regions() = %+v, want none", got)
	}
	if _, ok := board.Front("front-a"); ok {
		t.Fatal("Front reported a front that was never registered")
	}
	if got := board.Fronts(); len(got) != 0 {
		t.Fatalf("Fronts() = %+v, want none", got)
	}
	if got := board.FrontOf("region-a"); got != "" {
		t.Fatalf("FrontOf(region-a) = %q, want an empty front", got)
	}
	if _, ok := board.Entity("entity-a"); ok {
		t.Fatal("Entity reported an entity that was never tracked")
	}
	if got := board.Entities(); len(got) != 0 {
		t.Fatalf("Entities() = %+v, want none", got)
	}
	if _, ok := board.Wetness("entity-a"); ok {
		t.Fatal("Wetness reported an entity that was never tracked")
	}
	if got := board.WetnessList(); len(got) != 0 {
		t.Fatalf("WetnessList() = %+v, want none", got)
	}
	region := addWeatherRegion(t, board, "region-a")
	if region.RegionID != "region-a" || region.Rainfall != 0 || region.Front != "" || region.Generation != 1 || region.Revision != 1 {
		t.Fatalf("AddRegion = %+v, want a dry first generation region at revision 1", region)
	}
	front := addWeatherFront(t, board, "front-a", "region-a", 10)
	if front.FrontID != "front-a" || front.Region != "region-a" || front.Intensity != 10 || front.Generation != 1 || front.Revision != 2 {
		t.Fatalf("AddFront = %+v, want a first generation front at revision 2", front)
	}
	if cached, ok := board.Region("region-a"); !ok || cached.Rainfall != 10 || cached.Front != "front-a" || cached.Generation != 2 {
		t.Fatalf("Region(region-a) = %+v/%v, want rainfall 10 and front-a at region generation 2", cached, ok)
	}
	if got := board.FrontOf("region-a"); got != "front-a" {
		t.Fatalf("FrontOf(region-a) = %q, want front-a", got)
	}
	if got := board.FrontOf("region-b"); got != "" {
		t.Fatalf("FrontOf(region-b) = %q, want an empty front", got)
	}
	entity := addWeatherEntity(t, board, "entity-a", "region-a", 2)
	if entity.EntityID != "entity-a" || entity.Region != "region-a" || entity.Wetness != 0 || entity.Shelter != 2 || entity.Revision != 3 {
		t.Fatalf("AddEntity = %+v, want a dry entity at revision 3", entity)
	}
	if wetness, ok := board.Wetness("entity-a"); !ok || wetness != 0 {
		t.Fatalf("Wetness(entity-a) = %d/%v, want 0", wetness, ok)
	}
	rows := board.WetnessList()
	if len(rows) != 1 || rows[0].EntityID != "entity-a" || rows[0].Region != "region-a" || rows[0].Wetness != 0 || rows[0].Rainfall != 10 || rows[0].Shelter != 2 {
		t.Fatalf("WetnessList() = %+v, want one dry row under rainfall 10", rows)
	}
	if got := board.Regions(); len(got) != 1 || got[0].RegionID != "region-a" {
		t.Fatalf("Regions() = %+v, want region-a", got)
	}
	if got := board.Fronts(); len(got) != 1 || got[0].FrontID != "front-a" {
		t.Fatalf("Fronts() = %+v, want front-a", got)
	}
	if got := board.Entities(); len(got) != 1 || got[0].EntityID != "entity-a" {
		t.Fatalf("Entities() = %+v, want entity-a", got)
	}
	stats = board.Stats()
	if stats.Regions != 1 || stats.Fronts != 1 || stats.Entities != 1 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want one region, one front and one entity", stats)
	}
}

func TestConfigureWeatherBounds(t *testing.T) {
	cfg := testWeatherConfig()
	board := newWeatherBoard(t, cfg)
	wider := cfg
	wider.MaxRegions = 12
	wider.DryRate = 4
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := board.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 because configuration is not weather activity", got)
	}
	if err := board.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after two accepted configurations", got)
	}
	narrow := wider
	narrow.MaxEntities = 1
	if err := board.Configure(narrow); err != nil {
		t.Fatalf("Configure with a narrower entity bound: %v", err)
	}
	if got := board.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	addWeatherRegion(t, board, "region-a")
	addWeatherEntity(t, board, "entity-a", "region-a", 0)
	if _, err := board.AddEntity("entity-b", "region-a", 0); !errors.Is(err, impl.ErrEntityLimit) {
		t.Fatalf("AddEntity beyond the narrowed bound = %v, want ErrEntityLimit", err)
	}
}

func TestConfigureRejectsInvalidWeatherBounds(t *testing.T) {
	cfg := testWeatherConfig()
	board := newWeatherBoard(t, cfg)
	cases := []struct {
		name string
		cfg  impl.WeatherConfig
	}{
		{"zero regions", impl.WeatherConfig{MaxRegions: 0, MaxFronts: 4, MaxEntities: 8, MaxIntensity: 20, DryRate: 3, MaxWetness: 100, EvictBudget: 2}},
		{"negative fronts", impl.WeatherConfig{MaxRegions: 8, MaxFronts: -1, MaxEntities: 8, MaxIntensity: 20, DryRate: 3, MaxWetness: 100, EvictBudget: 2}},
		{"zero entities", impl.WeatherConfig{MaxRegions: 8, MaxFronts: 4, MaxEntities: 0, MaxIntensity: 20, DryRate: 3, MaxWetness: 100, EvictBudget: 2}},
		{"zero intensity", impl.WeatherConfig{MaxRegions: 8, MaxFronts: 4, MaxEntities: 8, MaxIntensity: 0, DryRate: 3, MaxWetness: 100, EvictBudget: 2}},
		{"zero dry rate", impl.WeatherConfig{MaxRegions: 8, MaxFronts: 4, MaxEntities: 8, MaxIntensity: 20, DryRate: 0, MaxWetness: 100, EvictBudget: 2}},
		{"zero wetness", impl.WeatherConfig{MaxRegions: 8, MaxFronts: 4, MaxEntities: 8, MaxIntensity: 20, DryRate: 3, MaxWetness: 0, EvictBudget: 2}},
		{"zero evict budget", impl.WeatherConfig{MaxRegions: 8, MaxFronts: 4, MaxEntities: 8, MaxIntensity: 20, DryRate: 3, MaxWetness: 100, EvictBudget: 0}},
	}
	for _, testCase := range cases {
		if err := board.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := board.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := board.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := board.Configure(cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := board.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2", got)
	}
}

func TestTickAccumulatesWetness(t *testing.T) {
	board := newWeatherBoard(t, testWeatherConfig())
	addWeatherRegion(t, board, "region-a")
	addWeatherRegion(t, board, "region-b")
	addWeatherFront(t, board, "front-a", "region-a", 10)
	addWeatherEntity(t, board, "entity-a", "region-a", 0)
	addWeatherEntity(t, board, "entity-b", "region-a", 4)
	addWeatherEntity(t, board, "entity-c", "region-b", 0)
	first := tickWeather(t, board, 3)
	if first.Ticks != 3 || first.Regions != 2 || first.Entities != 3 || first.Wetted != 2 || first.Dried != 0 || first.Revision != 7 {
		t.Fatalf("first Tick = %+v, want three ticks wetting two entities at revision 7", first)
	}
	if wetness, _ := board.Wetness("entity-a"); wetness != 30 {
		t.Fatalf("Wetness(entity-a) = %d, want 30", wetness)
	}
	if wetness, _ := board.Wetness("entity-b"); wetness != 18 {
		t.Fatalf("Wetness(entity-b) = %d, want 18 after the shelter", wetness)
	}
	if wetness, _ := board.Wetness("entity-c"); wetness != 0 {
		t.Fatalf("Wetness(entity-c) = %d, want 0 in the dry region", wetness)
	}
	second := tickWeather(t, board, 2)
	if second.Wetted != 2 || second.Dried != 0 {
		t.Fatalf("second Tick = %+v, want two wetted entities", second)
	}
	if wetness, _ := board.Wetness("entity-a"); wetness != 50 {
		t.Fatalf("Wetness(entity-a) = %d, want 50", wetness)
	}
	if wetness, _ := board.Wetness("entity-b"); wetness != 30 {
		t.Fatalf("Wetness(entity-b) = %d, want 30", wetness)
	}
	capped := tickWeather(t, board, 10)
	if capped.Wetted != 2 {
		t.Fatalf("capped Tick = %+v, want two wetted entities", capped)
	}
	if wetness, _ := board.Wetness("entity-a"); wetness != 100 {
		t.Fatalf("Wetness(entity-a) = %d, want the wetness ceiling", wetness)
	}
	if wetness, _ := board.Wetness("entity-b"); wetness != 90 {
		t.Fatalf("Wetness(entity-b) = %d, want 90", wetness)
	}
	stats := board.Stats()
	if stats.Ticks != 15 || stats.Entities != 3 || stats.Regions != 2 {
		t.Fatalf("Stats() = %+v, want fifteen ticks over three entities", stats)
	}
}

func TestEntityMoveKeepsWetnessAndDries(t *testing.T) {
	board := newWeatherBoard(t, testWeatherConfig())
	addWeatherRegion(t, board, "region-a")
	addWeatherRegion(t, board, "region-b")
	addWeatherFront(t, board, "front-b", "region-b", 8)
	addWeatherEntity(t, board, "entity-a", "region-b", 0)
	tickWeather(t, board, 3)
	if wetness, _ := board.Wetness("entity-a"); wetness != 24 {
		t.Fatalf("Wetness(entity-a) = %d, want 24 under the front", wetness)
	}
	moved, err := board.MoveEntity("entity-a", "region-a")
	if err != nil {
		t.Fatalf("MoveEntity: %v", err)
	}
	if moved.Region != "region-a" || moved.Wetness != 24 {
		t.Fatalf("MoveEntity = %+v, want the wetness preserved in the dry region", moved)
	}
	dried := tickWeather(t, board, 2)
	if dried.Dried != 1 || dried.Wetted != 0 {
		t.Fatalf("Tick after the move = %+v, want one dried entity", dried)
	}
	if wetness, _ := board.Wetness("entity-a"); wetness != 18 {
		t.Fatalf("Wetness(entity-a) = %d, want 18 after two dry ticks", wetness)
	}
	if _, err := board.MoveEntity("entity-a", "region-b"); err != nil {
		t.Fatalf("MoveEntity back: %v", err)
	}
	tickWeather(t, board, 1)
	if wetness, _ := board.Wetness("entity-a"); wetness != 26 {
		t.Fatalf("Wetness(entity-a) = %d, want 26 after one wet tick", wetness)
	}
	stats := board.Stats()
	if stats.Wetness != 32 || stats.Dried != 6 || stats.Entities != 1 {
		t.Fatalf("Stats() = %+v, want 32 wetness added and 6 dried", stats)
	}
}

func TestMoveFrontTwoPhase(t *testing.T) {
	board := newWeatherBoard(t, testWeatherConfig())
	addWeatherRegion(t, board, "region-a")
	addWeatherRegion(t, board, "region-b")
	addWeatherFront(t, board, "front-a", "region-a", 10)
	ticket, err := board.BeginMove("front-a", "region-b")
	if err != nil {
		t.Fatalf("BeginMove: %v", err)
	}
	if ticket.FrontID != "front-a" || ticket.From != "region-a" || ticket.To != "region-b" || ticket.FrontGeneration != 1 {
		t.Fatalf("BeginMove = %+v, want a first generation ticket from region-a to region-b", ticket)
	}
	if front, _ := board.Front("front-a"); front.Region != "region-a" {
		t.Fatalf("Front(front-a) after BeginMove = %+v, want it to stay in region-a", front)
	}
	moved, err := board.CommitMove(ticket.TicketID)
	if err != nil {
		t.Fatalf("CommitMove: %v", err)
	}
	if moved.Region != "region-b" || moved.Intensity != 10 || moved.Generation != 2 || moved.Revision != 4 {
		t.Fatalf("CommitMove = %+v, want the front in region-b at generation 2", moved)
	}
	if got := board.FrontOf("region-b"); got != "front-a" {
		t.Fatalf("FrontOf(region-b) = %q, want front-a", got)
	}
	target, ok := board.Region("region-b")
	if !ok || target.Rainfall != 10 || target.Front != "front-a" {
		t.Fatalf("Region(region-b) = %+v/%v, want rainfall 10 and front-a", target, ok)
	}
	stats := board.Stats()
	if stats.Moves != 1 || stats.Rejected != 0 || stats.Fronts != 1 {
		t.Fatalf("Stats() = %+v, want one accepted move", stats)
	}
}

func TestShelterAndWetnessCeiling(t *testing.T) {
	board := newWeatherBoard(t, testWeatherConfig())
	addWeatherRegion(t, board, "region-a")
	addWeatherFront(t, board, "front-a", "region-a", 10)
	addWeatherEntity(t, board, "entity-a", "region-a", 0)
	addWeatherEntity(t, board, "entity-b", "region-a", 25)
	addWeatherEntity(t, board, "entity-c", "region-a", 4)
	tickWeather(t, board, 5)
	if wetness, _ := board.Wetness("entity-a"); wetness != 50 {
		t.Fatalf("Wetness(entity-a) = %d, want 50", wetness)
	}
	if wetness, _ := board.Wetness("entity-b"); wetness != 0 {
		t.Fatalf("Wetness(entity-b) = %d, want 0 because the shelter covers the rainfall", wetness)
	}
	if wetness, _ := board.Wetness("entity-c"); wetness != 30 {
		t.Fatalf("Wetness(entity-c) = %d, want 30", wetness)
	}
	if _, err := board.SetShelter("entity-b", 2); err != nil {
		t.Fatalf("SetShelter: %v", err)
	}
	tickWeather(t, board, 3)
	if wetness, _ := board.Wetness("entity-b"); wetness != 24 {
		t.Fatalf("Wetness(entity-b) = %d, want 24 after the shelter was lowered", wetness)
	}
	if _, err := board.SetShelter("entity-a", 20); err != nil {
		t.Fatalf("SetShelter: %v", err)
	}
	tickWeather(t, board, 2)
	if wetness, _ := board.Wetness("entity-a"); wetness != 50 {
		t.Fatalf("Wetness(entity-a) = %d, want the shelter to stop the accumulation", wetness)
	}
	if _, err := board.SetShelter("entity-a", 0); err != nil {
		t.Fatalf("SetShelter: %v", err)
	}
	tickWeather(t, board, 10)
	if wetness, _ := board.Wetness("entity-a"); wetness != 100 {
		t.Fatalf("Wetness(entity-a) = %d, want the wetness ceiling", wetness)
	}
	stats := board.Stats()
	if stats.Entities != 3 || stats.Ticks != 20 {
		t.Fatalf("Stats() = %+v, want three entities over twenty ticks", stats)
	}
}

func TestAddFrontRejectsInvalidInput(t *testing.T) {
	board := newWeatherBoard(t, testWeatherConfig())
	addWeatherRegion(t, board, "region-a")
	addWeatherRegion(t, board, "region-b")
	if _, err := board.AddFront("", "region-a", 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddFront with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddFront("front-a", "region-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddFront with zero intensity = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddFront("front-a", "region-a", 25); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddFront beyond the intensity cap = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddFront("front-a", "region-x", 10); !errors.Is(err, impl.ErrRegionUnknown) {
		t.Fatalf("AddFront in an unknown region = %v, want ErrRegionUnknown", err)
	}
	addWeatherFront(t, board, "front-a", "region-a", 10)
	if _, err := board.AddFront("front-b", "region-a", 5); !errors.Is(err, impl.ErrRegionOccupied) {
		t.Fatalf("AddFront in an occupied region = %v, want ErrRegionOccupied", err)
	}
	if _, err := board.AddFront("front-a", "region-b", 5); !errors.Is(err, impl.ErrFrontExists) {
		t.Fatalf("duplicate AddFront = %v, want ErrFrontExists", err)
	}
	stats := board.Stats()
	if stats.Rejected != 6 || stats.Fronts != 1 {
		t.Fatalf("Stats() = %+v, want six rejections and one front", stats)
	}
}

func TestMoveFrontRejectsInvalidRequest(t *testing.T) {
	board := newWeatherBoard(t, testWeatherConfig())
	addWeatherRegion(t, board, "region-a")
	addWeatherRegion(t, board, "region-b")
	addWeatherRegion(t, board, "region-c")
	addWeatherFront(t, board, "front-a", "region-a", 10)
	addWeatherFront(t, board, "front-b", "region-b", 5)
	if _, err := board.BeginMove("front-a", "region-x"); !errors.Is(err, impl.ErrRegionUnknown) {
		t.Fatalf("BeginMove to an unknown region = %v, want ErrRegionUnknown", err)
	}
	if _, err := board.BeginMove("front-a", "region-a"); !errors.Is(err, impl.ErrSameRegion) {
		t.Fatalf("BeginMove to the current region = %v, want ErrSameRegion", err)
	}
	if _, err := board.BeginMove("front-x", "region-c"); !errors.Is(err, impl.ErrFrontUnknown) {
		t.Fatalf("BeginMove for an unknown front = %v, want ErrFrontUnknown", err)
	}
	if _, err := board.BeginMove("front-a", "region-b"); !errors.Is(err, impl.ErrRegionOccupied) {
		t.Fatalf("BeginMove into an occupied region = %v, want ErrRegionOccupied", err)
	}
	ticket, err := board.BeginMove("front-a", "region-c")
	if err != nil {
		t.Fatalf("BeginMove: %v", err)
	}
	if _, err := board.CommitMove(""); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitMove with an empty ticket = %v, want ErrTicketUnknown", err)
	}
	if _, err := board.CommitMove("ticket-404"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitMove with an unknown ticket = %v, want ErrTicketUnknown", err)
	}
	if err := board.AbortMove(ticket.TicketID); err != nil {
		t.Fatalf("AbortMove: %v", err)
	}
	if _, err := board.CommitMove(ticket.TicketID); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitMove after an abort = %v, want ErrTicketUnknown", err)
	}
	if err := board.AbortMove(ticket.TicketID); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("repeated AbortMove = %v, want ErrTicketUnknown", err)
	}
	if front, _ := board.Front("front-a"); front.Region != "region-a" {
		t.Fatalf("Front(front-a) after rejected moves = %+v, want it to stay in region-a", front)
	}
	stats := board.Stats()
	if stats.Rejected != 8 || stats.Moves != 0 {
		t.Fatalf("Stats() = %+v, want eight rejections and no move", stats)
	}
}

func TestEntityRejectsInvalidInput(t *testing.T) {
	board := newWeatherBoard(t, testWeatherConfig())
	addWeatherRegion(t, board, "region-a")
	if _, err := board.AddEntity("", "region-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddEntity with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.AddEntity("entity-a", "region-x", 0); !errors.Is(err, impl.ErrRegionUnknown) {
		t.Fatalf("AddEntity in an unknown region = %v, want ErrRegionUnknown", err)
	}
	if _, err := board.AddEntity("entity-a", "region-a", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddEntity with negative shelter = %v, want ErrInvalidArgument", err)
	}
	addWeatherEntity(t, board, "entity-a", "region-a", 0)
	if _, err := board.AddEntity("entity-a", "region-a", 0); !errors.Is(err, impl.ErrEntityExists) {
		t.Fatalf("duplicate AddEntity = %v, want ErrEntityExists", err)
	}
	if _, err := board.SetShelter("entity-a", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SetShelter with negative shelter = %v, want ErrInvalidArgument", err)
	}
	if _, err := board.SetShelter("entity-x", 1); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("SetShelter for an unknown entity = %v, want ErrEntityUnknown", err)
	}
	if _, err := board.MoveEntity("entity-a", "region-x"); !errors.Is(err, impl.ErrRegionUnknown) {
		t.Fatalf("MoveEntity to an unknown region = %v, want ErrRegionUnknown", err)
	}
	if _, err := board.MoveEntity("entity-x", "region-a"); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("MoveEntity for an unknown entity = %v, want ErrEntityUnknown", err)
	}
	if err := board.RemoveEntity("entity-x"); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("RemoveEntity for an unknown entity = %v, want ErrEntityUnknown", err)
	}
	stats := board.Stats()
	if stats.Rejected != 9 || stats.Entities != 1 {
		t.Fatalf("Stats() = %+v, want nine rejections and one entity", stats)
	}
}

func TestRegionFrontAndEntityCapacity(t *testing.T) {
	cfg := testWeatherConfig()
	cfg.MaxRegions = 2
	cfg.MaxFronts = 1
	cfg.MaxEntities = 2
	board := newWeatherBoard(t, cfg)
	addWeatherRegion(t, board, "region-a")
	addWeatherRegion(t, board, "region-b")
	if _, err := board.AddRegion("region-c"); !errors.Is(err, impl.ErrRegionLimit) {
		t.Fatalf("AddRegion beyond the region bound = %v, want ErrRegionLimit", err)
	}
	addWeatherFront(t, board, "front-a", "region-a", 10)
	if _, err := board.AddFront("front-b", "region-b", 5); !errors.Is(err, impl.ErrFrontLimit) {
		t.Fatalf("AddFront beyond the front bound = %v, want ErrFrontLimit", err)
	}
	addWeatherEntity(t, board, "entity-a", "region-a", 0)
	addWeatherEntity(t, board, "entity-b", "region-b", 0)
	if _, err := board.AddEntity("entity-c", "region-a", 0); !errors.Is(err, impl.ErrEntityLimit) {
		t.Fatalf("AddEntity beyond the entity bound = %v, want ErrEntityLimit", err)
	}
	stats := board.Stats()
	if stats.Regions != 2 || stats.Fronts != 1 || stats.Entities != 2 || stats.Rejected != 3 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want two regions, one front and two entities", stats)
	}
}

func TestEvictStaysWithinBudget(t *testing.T) {
	cfg := testWeatherConfig()
	cfg.MaxEntities = 8
	cfg.EvictBudget = 2
	board := newWeatherBoard(t, cfg)
	addWeatherRegion(t, board, "region-a")
	addWeatherFront(t, board, "front-a", "region-a", 10)
	for index := 1; index <= 5; index++ {
		addWeatherEntity(t, board, fmt.Sprintf("entity-%d", index), "region-a", 0)
	}
	tickWeather(t, board, 1)
	first, err := board.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if first.Examined != 2 || first.Evicted != 2 || first.Remaining != 3 || first.BudgetLeft != 0 || first.Cursor != 2 {
		t.Fatalf("first Evict = %+v, want two evicted and three remaining", first)
	}
	if wetness, _ := board.Wetness("entity-1"); wetness != 0 {
		t.Fatalf("Wetness(entity-1) = %d, want the row evicted", wetness)
	}
	if wetness, _ := board.Wetness("entity-3"); wetness != 10 {
		t.Fatalf("Wetness(entity-3) = %d, want the row preserved", wetness)
	}
	second, err := board.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if second.Examined != 2 || second.Evicted != 2 || second.Remaining != 1 || second.Cursor != 4 {
		t.Fatalf("second Evict = %+v, want two evicted and one remaining", second)
	}
	third, err := board.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if third.Examined != 1 || third.Evicted != 1 || third.Remaining != 0 || third.Cursor != 0 || third.BudgetLeft != 1 {
		t.Fatalf("third Evict = %+v, want the last row evicted and a wrapped cursor", third)
	}
	stats := board.Stats()
	if stats.Evicted != 5 || stats.Entities != 5 || stats.Generation != 6 {
		t.Fatalf("Stats() = %+v, want five evicted rows at generation 6", stats)
	}
}

func TestSnapshotRoundTripKeepsWetness(t *testing.T) {
	cfg := testWeatherConfig()
	board := newWeatherBoard(t, cfg)
	addWeatherRegion(t, board, "region-a")
	addWeatherRegion(t, board, "region-b")
	addWeatherFront(t, board, "front-a", "region-a", 10)
	addWeatherEntity(t, board, "entity-a", "region-a", 2)
	addWeatherEntity(t, board, "entity-b", "region-b", 0)
	tickWeather(t, board, 3)
	data, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewWeatherBoard(impl.WeatherConfig{
		MaxRegions:   2,
		MaxFronts:    1,
		MaxEntities:  2,
		MaxIntensity: 5,
		DryRate:      1,
		MaxWetness:   10,
		EvictBudget:  1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Revision(); got != 6 {
		t.Fatalf("Revision() after restore = %d, want 6", got)
	}
	if got := fresh.Generation(); got != 4 {
		t.Fatalf("Generation() after restore = %d, want 4", got)
	}
	if got := fresh.FrontOf("region-a"); got != "front-a" {
		t.Fatalf("FrontOf(region-a) after restore = %q, want front-a", got)
	}
	front, ok := fresh.Front("front-a")
	if !ok || front.Region != "region-a" || front.Intensity != 10 || front.Generation != 1 {
		t.Fatalf("Front(front-a) after restore = %+v/%v, want the stored front", front, ok)
	}
	region, ok := fresh.Region("region-a")
	if !ok || region.Rainfall != 10 || region.Front != "front-a" {
		t.Fatalf("Region(region-a) after restore = %+v/%v, want rainfall 10", region, ok)
	}
	if wetness, ok := fresh.Wetness("entity-a"); !ok || wetness != 24 {
		t.Fatalf("Wetness(entity-a) after restore = %d/%v, want 24", wetness, ok)
	}
	rows := fresh.WetnessList()
	if len(rows) != 2 || rows[0].EntityID != "entity-a" || rows[0].Wetness != 24 || rows[0].Rainfall != 10 || rows[0].Shelter != 2 {
		t.Fatalf("WetnessList() after restore = %+v, want entity-a wet at 24 under rainfall 10", rows)
	}
	tickWeather(t, fresh, 1)
	if wetness, _ := fresh.Wetness("entity-a"); wetness != 32 {
		t.Fatalf("Wetness(entity-a) after one tick = %d, want 32", wetness)
	}
	ticket, err := fresh.BeginMove("front-a", "region-b")
	if err != nil {
		t.Fatalf("BeginMove after restore: %v", err)
	}
	if _, err := fresh.CommitMove(ticket.TicketID); err != nil {
		t.Fatalf("CommitMove after restore: %v", err)
	}
	if got := fresh.FrontOf("region-b"); got != "front-a" {
		t.Fatalf("FrontOf(region-b) after the move = %q, want front-a", got)
	}
	target, ok := fresh.Region("region-b")
	if !ok || target.Rainfall != 10 || target.Front != "front-a" {
		t.Fatalf("Region(region-b) after the move = %+v/%v, want rainfall 10", target, ok)
	}
	stats := fresh.Stats()
	if stats.Regions != 2 || stats.Fronts != 1 || stats.Entities != 2 || stats.Moves != 1 {
		t.Fatalf("Stats() after restore = %+v, want two regions, one front and one move", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	board := newWeatherBoard(t, testWeatherConfig())
	addWeatherRegion(t, board, "region-a")
	addWeatherFront(t, board, "front-a", "region-a", 10)
	addWeatherEntity(t, board, "entity-a", "region-a", 0)
	tickWeather(t, board, 2)
	good, err := board.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-weather-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := board.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		if wetness, ok := board.Wetness("entity-a"); !ok || wetness != 20 {
			t.Fatalf("Wetness(entity-a) after rejected payload %d = %d/%v, want 20", index, wetness, ok)
		}
		if got := board.FrontOf("region-a"); got != "front-a" {
			t.Fatalf("FrontOf(region-a) after rejected payload %d = %q, want front-a", index, got)
		}
		if got := board.Revision(); got != 4 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 4", index, got)
		}
		if got := board.Generation(); got != 3 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 3", index, got)
		}
	}
	tickWeather(t, board, 1)
	if wetness, _ := board.Wetness("entity-a"); wetness != 30 {
		t.Fatalf("Wetness(entity-a) after rejected payloads = %d, want 30", wetness)
	}
	stats := board.Stats()
	if stats.Regions != 1 || stats.Fronts != 1 || stats.Entities != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live records untouched", stats)
	}
}

func TestParallelEntitiesTrackWetness(t *testing.T) {
	cfg := testWeatherConfig()
	cfg.MaxEntities = 6
	board := newWeatherBoard(t, cfg)
	addWeatherRegion(t, board, "region-a")
	addWeatherFront(t, board, "front-a", "region-a", 10)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(shelter int) {
			defer wg.Done()
			entityID := fmt.Sprintf("entity-%d", shelter)
			if _, err := board.AddEntity(entityID, "region-a", shelter); err != nil {
				failures <- fmt.Errorf("AddEntity(%s): %w", entityID, err)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel entity: %v", err)
	}
	tickWeather(t, board, 2)
	for index := 0; index < 6; index++ {
		entityID := fmt.Sprintf("entity-%d", index)
		wetness, ok := board.Wetness(entityID)
		if !ok || wetness != 2*(10-index) {
			t.Fatalf("Wetness(%s) = %d/%v, want %d", entityID, wetness, ok, 2*(10-index))
		}
	}
	stats := board.Stats()
	if stats.Regions != 1 || stats.Fronts != 1 || stats.Entities != 6 || stats.Rejected != 0 || stats.Revision != 9 {
		t.Fatalf("Stats() = %+v, want six entities at revision 9", stats)
	}
}
