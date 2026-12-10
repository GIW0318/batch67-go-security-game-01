package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-component-query-cache"
)

func testWorldConfig() impl.WorldConfig {
	return impl.WorldConfig{
		MaxEntities:   8,
		MaxArchetypes: 8,
		MaxComponents: 8,
		CompactBudget: 4,
	}
}

func newWorld(t *testing.T, cfg impl.WorldConfig) *impl.ComponentWorld {
	t.Helper()
	return impl.NewComponentWorld(cfg)
}

func spawnEntity(t *testing.T, world *impl.ComponentWorld, entityID string) impl.Entity {
	t.Helper()
	entity, err := world.Spawn(entityID)
	if err != nil {
		t.Fatalf("Spawn(%s): %v", entityID, err)
	}
	return entity
}

func addComponent(t *testing.T, world *impl.ComponentWorld, entityID, componentID string) impl.Entity {
	t.Helper()
	entity, err := world.AddComponent(entityID, componentID)
	if err != nil {
		t.Fatalf("AddComponent(%s, %s): %v", entityID, componentID, err)
	}
	return entity
}

func removeComponent(t *testing.T, world *impl.ComponentWorld, entityID, componentID string) impl.Entity {
	t.Helper()
	entity, err := world.RemoveComponent(entityID, componentID)
	if err != nil {
		t.Fatalf("RemoveComponent(%s, %s): %v", entityID, componentID, err)
	}
	return entity
}

func TestNewWorldStartsEmpty(t *testing.T) {
	cfg := testWorldConfig()
	world := newWorld(t, cfg)
	if got := world.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := world.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh world", got)
	}
	if got := world.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh world", got)
	}
	if got := world.CompactPending(); got != 0 {
		t.Fatalf("CompactPending() = %d, want 0", got)
	}
	if got := world.Entities(); len(got) != 0 {
		t.Fatalf("Entities() = %+v, want no entities", got)
	}
	if got := world.Archetypes(); len(got) != 0 {
		t.Fatalf("Archetypes() = %+v, want no archetypes", got)
	}
	if got := world.Signatures(); len(got) != 0 {
		t.Fatalf("Signatures() = %+v, want no signatures", got)
	}
	if got := world.EntitiesWith("health"); len(got) != 0 {
		t.Fatalf("EntitiesWith(health) = %+v, want no entities", got)
	}
	if _, ok := world.Entity("entity-a"); ok {
		t.Fatal("Entity reported an entity that was never spawned")
	}
	if _, ok := world.Archetype("health"); ok {
		t.Fatal("Archetype reported a signature that was never created")
	}
	if _, ok := world.ArchetypeOf("entity-a"); ok {
		t.Fatal("ArchetypeOf reported an entity that was never spawned")
	}
	if _, ok := world.Results([]string{"health"}); ok {
		t.Fatal("Results reported an answer that was never cached")
	}
	stats := world.Stats()
	if stats.Entities != 0 || stats.Archetypes != 0 || stats.Queries != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty world at generation 1", stats)
	}
	entity := spawnEntity(t, world, "entity-a")
	if entity.EntityID != "entity-a" || len(entity.Components) != 0 || entity.Generation != 1 || entity.Revision != 1 {
		t.Fatalf("Spawn = %+v, want an untyped entity at generation 1", entity)
	}
	if got := world.Revision(); got != 1 {
		t.Fatalf("Revision() after Spawn = %d, want 1", got)
	}
	stored, ok := world.Entity("entity-a")
	if !ok || len(stored.Components) != 0 {
		t.Fatalf("Entity(entity-a) = %+v/%v, want the spawned entity", stored, ok)
	}
	stats = world.Stats()
	if stats.Entities != 1 || stats.Spawns != 1 || stats.Generation != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one entity at revision 1", stats)
	}
}

func TestConfigureAppliesBoundsAndKeepsArchetypes(t *testing.T) {
	world := newWorld(t, testWorldConfig())
	spawnEntity(t, world, "entity-1")
	addComponent(t, world, "entity-1", "health")
	addComponent(t, world, "entity-1", "motion")
	spawnEntity(t, world, "entity-2")
	addComponent(t, world, "entity-2", "health")
	wider := impl.WorldConfig{MaxEntities: 16, MaxArchetypes: 16, MaxComponents: 16, CompactBudget: 8}
	if err := world.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := world.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := world.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := world.Revision(); got != 6 {
		t.Fatalf("Revision() = %d, want 6", got)
	}
	if got := world.Archetypes(); len(got) != 2 {
		t.Fatalf("Archetypes() = %+v, want the two archetypes preserved", got)
	}
	narrow := impl.WorldConfig{MaxEntities: 8, MaxArchetypes: 1, MaxComponents: 8, CompactBudget: 4}
	if err := world.Configure(narrow); err != nil {
		t.Fatalf("Configure narrow: %v", err)
	}
	if got := world.Archetypes(); len(got) != 2 {
		t.Fatalf("Archetypes() after shrinking = %+v, want both records kept", got)
	}
	if _, err := world.AddComponent("entity-1", "shield"); !errors.Is(err, impl.ErrArchetypeLimit) {
		t.Fatalf("AddComponent beyond the narrowed archetype bound = %v, want ErrArchetypeLimit", err)
	}
	stats := world.Stats()
	if stats.Entities != 2 || stats.Archetypes != 2 || stats.Rejected != 1 || stats.Generation != 3 || stats.Revision != 7 {
		t.Fatalf("Stats() = %+v, want two entities and one rejection", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testWorldConfig()
	world := newWorld(t, cfg)
	cases := []struct {
		name string
		cfg  impl.WorldConfig
	}{
		{"zero entities", impl.WorldConfig{MaxEntities: 0, MaxArchetypes: 4, MaxComponents: 4, CompactBudget: 2}},
		{"negative archetypes", impl.WorldConfig{MaxEntities: 4, MaxArchetypes: -1, MaxComponents: 4, CompactBudget: 2}},
		{"zero components", impl.WorldConfig{MaxEntities: 4, MaxArchetypes: 4, MaxComponents: 0, CompactBudget: 2}},
		{"zero compact budget", impl.WorldConfig{MaxEntities: 4, MaxArchetypes: 4, MaxComponents: 4, CompactBudget: 0}},
	}
	for _, testCase := range cases {
		if err := world.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := world.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := world.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if got := world.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	wider := cfg
	wider.CompactBudget = 8
	if err := world.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := world.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	stats := world.Stats()
	if stats.Rejected != 4 {
		t.Fatalf("Stats().Rejected = %d, want four rejected configurations", stats.Rejected)
	}
}

func TestSpawnAndAddComponents(t *testing.T) {
	world := newWorld(t, testWorldConfig())
	spawnEntity(t, world, "entity-1")
	addComponent(t, world, "entity-1", "health")
	addComponent(t, world, "entity-1", "motion")
	spawnEntity(t, world, "entity-2")
	addComponent(t, world, "entity-2", "health")
	first, ok := world.Entity("entity-1")
	if !ok || len(first.Components) != 2 || first.Components[0] != "health" || first.Components[1] != "motion" {
		t.Fatalf("Entity(entity-1) = %+v/%v, want health and motion", first, ok)
	}
	if got := world.Entities(); len(got) != 2 || got[0].EntityID != "entity-1" || got[1].EntityID != "entity-2" {
		t.Fatalf("Entities() = %+v, want ascending identifiers", got)
	}
	if got := world.EntitiesWith("health"); len(got) != 2 || got[0] != "entity-1" || got[1] != "entity-2" {
		t.Fatalf("EntitiesWith(health) = %+v, want both entities", got)
	}
	if got := world.EntitiesWith("motion"); len(got) != 1 || got[0] != "entity-1" {
		t.Fatalf("EntitiesWith(motion) = %+v, want entity-1", got)
	}
	if got := world.EntitiesWith("shield"); len(got) != 0 {
		t.Fatalf("EntitiesWith(shield) = %+v, want no entities", got)
	}
	archetypes := world.Archetypes()
	if len(archetypes) != 2 || archetypes[0].Label != "health" || archetypes[0].Count != 1 || archetypes[1].Label != "health+motion" || archetypes[1].Count != 1 {
		t.Fatalf("Archetypes() = %+v, want health and health+motion", archetypes)
	}
	ofFirst, ok := world.ArchetypeOf("entity-1")
	if !ok || ofFirst.Label != "health+motion" {
		t.Fatalf("ArchetypeOf(entity-1) = %+v/%v, want health+motion", ofFirst, ok)
	}
	ofSecond, ok := world.ArchetypeOf("entity-2")
	if !ok || ofSecond.Label != "health" {
		t.Fatalf("ArchetypeOf(entity-2) = %+v/%v, want health", ofSecond, ok)
	}
	if got := world.Signatures(); len(got) != 2 || got[0] != "health" || got[1] != "health+motion" {
		t.Fatalf("Signatures() = %+v, want ascending labels", got)
	}
	stats := world.Stats()
	if stats.Entities != 2 || stats.Archetypes != 2 || stats.Components != 2 || stats.ComponentAdds != 3 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want two entities and three component additions", stats)
	}
}

func TestQueryMatchesExactSignature(t *testing.T) {
	world := newWorld(t, testWorldConfig())
	spawnEntity(t, world, "entity-1")
	addComponent(t, world, "entity-1", "health")
	addComponent(t, world, "entity-1", "motion")
	spawnEntity(t, world, "entity-2")
	addComponent(t, world, "entity-2", "health")
	result, err := world.Query([]string{"motion", "health"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if result.Count != 1 || len(result.Entities) != 1 || result.Entities[0] != "entity-1" || result.Signature[0] != "health" || result.Signature[1] != "motion" {
		t.Fatalf("Query = %+v, want entity-1 under the canonical signature", result)
	}
	if result.Revision != 5 || result.Generation != 1 {
		t.Fatalf("Query result revision/generation = %d/%d, want 5/1", result.Revision, result.Generation)
	}
	cached, ok := world.Results([]string{"health", "motion"})
	if !ok || cached.Count != 1 || cached.Entities[0] != "entity-1" {
		t.Fatalf("Results(health, motion) = %+v/%v, want the cached answer", cached, ok)
	}
	health, err := world.Query([]string{"health"})
	if err != nil {
		t.Fatalf("Query(health): %v", err)
	}
	if health.Count != 2 || health.Entities[0] != "entity-1" || health.Entities[1] != "entity-2" {
		t.Fatalf("Query(health) = %+v, want both entities", health)
	}
	missing, err := world.Query([]string{"shield"})
	if err != nil {
		t.Fatalf("Query(shield): %v", err)
	}
	if missing.Count != 0 || len(missing.Entities) != 0 {
		t.Fatalf("Query(shield) = %+v, want no entities", missing)
	}
	if _, ok := world.Results([]string{"motion"}); ok {
		t.Fatal("Results(motion) reported an answer that was never cached")
	}
	stats := world.Stats()
	if stats.Queries != 3 || stats.Cached != 3 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want three cached answers", stats)
	}
}

func TestRemoveComponentMovesEntity(t *testing.T) {
	world := newWorld(t, testWorldConfig())
	spawnEntity(t, world, "entity-1")
	addComponent(t, world, "entity-1", "health")
	addComponent(t, world, "entity-1", "motion")
	spawnEntity(t, world, "entity-2")
	addComponent(t, world, "entity-2", "health")
	entity := removeComponent(t, world, "entity-1", "motion")
	if len(entity.Components) != 1 || entity.Components[0] != "health" {
		t.Fatalf("RemoveComponent = %+v, want health only", entity)
	}
	if got := world.EntitiesWith("motion"); len(got) != 0 {
		t.Fatalf("EntitiesWith(motion) = %+v, want no entities", got)
	}
	ofFirst, ok := world.ArchetypeOf("entity-1")
	if !ok || ofFirst.Label != "health" {
		t.Fatalf("ArchetypeOf(entity-1) = %+v/%v, want health", ofFirst, ok)
	}
	archetypes := world.Archetypes()
	if len(archetypes) != 2 || archetypes[0].Label != "health" || archetypes[0].Count != 2 || archetypes[1].Label != "health+motion" || archetypes[1].Count != 0 {
		t.Fatalf("Archetypes() = %+v, want health with two members and the empty record kept", archetypes)
	}
	addComponent(t, world, "entity-1", "shield")
	if got := world.Signatures(); len(got) != 3 || got[0] != "health" || got[1] != "health+motion" || got[2] != "health+shield" {
		t.Fatalf("Signatures() = %+v, want three ascending labels", got)
	}
	stats := world.Stats()
	if stats.Entities != 2 || stats.Archetypes != 3 || stats.ComponentAdds != 4 || stats.ComponentRemoves != 1 || stats.Revision != 7 {
		t.Fatalf("Stats() = %+v, want the moved entity and its new archetype", stats)
	}
}

func TestDespawnRemovesEntity(t *testing.T) {
	world := newWorld(t, testWorldConfig())
	spawnEntity(t, world, "entity-1")
	addComponent(t, world, "entity-1", "health")
	addComponent(t, world, "entity-1", "motion")
	spawnEntity(t, world, "entity-2")
	addComponent(t, world, "entity-2", "health")
	if _, err := world.Despawn("entity-1"); err != nil {
		t.Fatalf("Despawn(entity-1): %v", err)
	}
	if got := world.Entities(); len(got) != 1 || got[0].EntityID != "entity-2" {
		t.Fatalf("Entities() = %+v, want entity-2 only", got)
	}
	if got := world.EntitiesWith("health"); len(got) != 1 || got[0] != "entity-2" {
		t.Fatalf("EntitiesWith(health) = %+v, want entity-2", got)
	}
	if _, ok := world.ArchetypeOf("entity-1"); ok {
		t.Fatal("ArchetypeOf(entity-1) reported a despawned entity")
	}
	if record, ok := world.Archetype("health+motion"); !ok || record.Count != 0 {
		t.Fatalf("Archetype(health+motion) = %+v/%v, want the empty record kept", record, ok)
	}
	if _, err := world.Despawn("entity-2"); err != nil {
		t.Fatalf("Despawn(entity-2): %v", err)
	}
	if got := world.Entities(); len(got) != 0 {
		t.Fatalf("Entities() = %+v, want no entities", got)
	}
	if got := world.CompactPending(); got != 2 {
		t.Fatalf("CompactPending() = %d, want 2", got)
	}
	stats := world.Stats()
	if stats.Entities != 0 || stats.Despawns != 2 || stats.Archetypes != 2 || stats.Revision != 7 {
		t.Fatalf("Stats() = %+v, want two despawns and two empty records", stats)
	}
}

func TestAddComponentRejectsInvalidAndLimits(t *testing.T) {
	cfg := impl.WorldConfig{MaxEntities: 8, MaxArchetypes: 2, MaxComponents: 2, CompactBudget: 4}
	world := newWorld(t, cfg)
	spawnEntity(t, world, "entity-1")
	if _, err := world.AddComponent("", "health"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddComponent with an empty entity = %v, want ErrInvalidArgument", err)
	}
	if _, err := world.AddComponent("entity-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddComponent with an empty component = %v, want ErrInvalidArgument", err)
	}
	if _, err := world.AddComponent("entity-x", "health"); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("AddComponent on an unknown entity = %v, want ErrEntityUnknown", err)
	}
	addComponent(t, world, "entity-1", "health")
	if _, err := world.AddComponent("entity-1", "health"); !errors.Is(err, impl.ErrComponentExists) {
		t.Fatalf("duplicate AddComponent = %v, want ErrComponentExists", err)
	}
	addComponent(t, world, "entity-1", "motion")
	if _, err := world.AddComponent("entity-1", "shield"); !errors.Is(err, impl.ErrComponentLimit) {
		t.Fatalf("AddComponent beyond the component bound = %v, want ErrComponentLimit", err)
	}
	if _, err := world.Spawn("entity-1"); !errors.Is(err, impl.ErrEntityExists) {
		t.Fatalf("duplicate Spawn = %v, want ErrEntityExists", err)
	}
	stats := world.Stats()
	if stats.Rejected != 6 || stats.Entities != 1 || stats.Archetypes != 2 || stats.Components != 2 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want six rejections and two archetypes", stats)
	}
	limitCfg := impl.WorldConfig{MaxEntities: 8, MaxArchetypes: 2, MaxComponents: 8, CompactBudget: 4}
	limited := newWorld(t, limitCfg)
	spawnEntity(t, limited, "entity-1")
	addComponent(t, limited, "entity-1", "health")
	addComponent(t, limited, "entity-1", "motion")
	if _, err := limited.AddComponent("entity-1", "shield"); !errors.Is(err, impl.ErrArchetypeLimit) {
		t.Fatalf("AddComponent beyond the archetype bound = %v, want ErrArchetypeLimit", err)
	}
	if got := limited.Stats().Rejected; got != 1 {
		t.Fatalf("limited.Stats().Rejected = %d, want 1", got)
	}
}

func TestRemoveComponentRejectsInvalidInput(t *testing.T) {
	world := newWorld(t, testWorldConfig())
	spawnEntity(t, world, "entity-1")
	addComponent(t, world, "entity-1", "health")
	addComponent(t, world, "entity-1", "motion")
	if _, err := world.RemoveComponent("", "health"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RemoveComponent with an empty entity = %v, want ErrInvalidArgument", err)
	}
	if _, err := world.RemoveComponent("entity-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RemoveComponent with an empty component = %v, want ErrInvalidArgument", err)
	}
	if _, err := world.RemoveComponent("entity-x", "health"); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("RemoveComponent on an unknown entity = %v, want ErrEntityUnknown", err)
	}
	if _, err := world.RemoveComponent("entity-1", "shield"); !errors.Is(err, impl.ErrComponentMissing) {
		t.Fatalf("RemoveComponent of an absent component = %v, want ErrComponentMissing", err)
	}
	entity := removeComponent(t, world, "entity-1", "health")
	if len(entity.Components) != 1 || entity.Components[0] != "motion" {
		t.Fatalf("RemoveComponent = %+v, want motion only", entity)
	}
	stats := world.Stats()
	if stats.Rejected != 4 || stats.ComponentRemoves != 1 || stats.Revision != 4 {
		t.Fatalf("Stats() = %+v, want four rejections and one removal", stats)
	}
}

func TestQueryRejectsInvalidSignature(t *testing.T) {
	world := newWorld(t, testWorldConfig())
	spawnEntity(t, world, "entity-1")
	addComponent(t, world, "entity-1", "health")
	if _, err := world.Query(nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Query with a nil signature = %v, want ErrInvalidArgument", err)
	}
	if _, err := world.Query([]string{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Query with an empty signature = %v, want ErrInvalidArgument", err)
	}
	if _, err := world.Query([]string{"health", "health"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Query with a duplicate component = %v, want ErrInvalidArgument", err)
	}
	if _, err := world.Query([]string{"health", ""}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Query with an empty component = %v, want ErrInvalidArgument", err)
	}
	result, err := world.Query([]string{"health"})
	if err != nil {
		t.Fatalf("Query(health): %v", err)
	}
	if result.Count != 1 || result.Entities[0] != "entity-1" {
		t.Fatalf("Query(health) = %+v, want entity-1", result)
	}
	if _, ok := world.Results([]string{"health", "health"}); ok {
		t.Fatal("Results accepted a duplicate component")
	}
	stats := world.Stats()
	if stats.Rejected != 4 || stats.Queries != 1 || stats.Cached != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one cached answer", stats)
	}
}

func TestEntityAndArchetypeCapacity(t *testing.T) {
	cfg := impl.WorldConfig{MaxEntities: 3, MaxArchetypes: 3, MaxComponents: 3, CompactBudget: 2}
	world := newWorld(t, cfg)
	spawnEntity(t, world, "entity-1")
	spawnEntity(t, world, "entity-2")
	spawnEntity(t, world, "entity-3")
	if _, err := world.Spawn("entity-4"); !errors.Is(err, impl.ErrEntityLimit) {
		t.Fatalf("Spawn beyond the entity bound = %v, want ErrEntityLimit", err)
	}
	addComponent(t, world, "entity-1", "health")
	addComponent(t, world, "entity-2", "motion")
	addComponent(t, world, "entity-3", "shield")
	if _, err := world.AddComponent("entity-1", "shock"); !errors.Is(err, impl.ErrComponentLimit) {
		t.Fatalf("AddComponent beyond the component bound = %v, want ErrComponentLimit", err)
	}
	if _, err := world.AddComponent("entity-1", "motion"); !errors.Is(err, impl.ErrArchetypeLimit) {
		t.Fatalf("AddComponent beyond the archetype bound = %v, want ErrArchetypeLimit", err)
	}
	if _, err := world.Despawn("entity-1"); err != nil {
		t.Fatalf("Despawn: %v", err)
	}
	report, err := world.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.EntriesBefore != 3 || report.EntriesAfter != 2 || report.Dropped != 1 || report.Remaining != 0 || report.BudgetLeft != 1 {
		t.Fatalf("Compact = %+v, want the empty health archetype dropped", report)
	}
	addComponent(t, world, "entity-2", "health")
	spawnEntity(t, world, "entity-4")
	if got := world.Entities(); len(got) != 3 {
		t.Fatalf("Entities() = %+v, want three entities", got)
	}
	stats := world.Stats()
	if stats.Entities != 3 || stats.Archetypes != 3 || stats.Rejected != 3 || stats.Revision != 9 {
		t.Fatalf("Stats() = %+v, want three entities and three archetypes", stats)
	}
}

func TestCompactRespectsBudget(t *testing.T) {
	cfg := impl.WorldConfig{MaxEntities: 24, MaxArchetypes: 24, MaxComponents: 24, CompactBudget: 4}
	world := newWorld(t, cfg)
	for i := 0; i < 24; i++ {
		entityID := fmt.Sprintf("entity-%02d", i)
		spawnEntity(t, world, entityID)
		addComponent(t, world, entityID, fmt.Sprintf("component-%02d", i))
	}
	for i := 0; i < 24; i++ {
		removeComponent(t, world, fmt.Sprintf("entity-%02d", i), fmt.Sprintf("component-%02d", i))
	}
	if got := world.CompactPending(); got != 24 {
		t.Fatalf("CompactPending() = %d, want 24", got)
	}
	dropped := 0
	passes := 0
	for world.CompactPending() > 0 && passes < 10 {
		report, err := world.Compact()
		if err != nil {
			t.Fatalf("Compact pass %d: %v", passes, err)
		}
		if report.Examined < 1 || report.Examined > cfg.CompactBudget {
			t.Fatalf("Compact pass %d examined %d records, want between 1 and %d", passes, report.Examined, cfg.CompactBudget)
		}
		if report.Dropped != report.Examined {
			t.Fatalf("Compact pass %d dropped %d of %d examined", passes, report.Dropped, report.Examined)
		}
		if report.BudgetLeft != cfg.CompactBudget-report.Examined {
			t.Fatalf("Compact pass %d budget left = %d, want %d", passes, report.BudgetLeft, cfg.CompactBudget-report.Examined)
		}
		if report.Remaining != world.CompactPending() {
			t.Fatalf("Compact pass %d remaining = %d, want %d", passes, report.Remaining, world.CompactPending())
		}
		dropped += report.Dropped
		passes++
	}
	if dropped != 24 || passes != 6 || world.CompactPending() != 0 {
		t.Fatalf("dropped %d records over %d passes with %d pending, want 24 over 6 with none pending", dropped, passes, world.CompactPending())
	}
	if got := world.Revision(); got != 72 {
		t.Fatalf("Revision() after compaction = %d, want 72", got)
	}
	if got := world.Archetypes(); len(got) != 0 {
		t.Fatalf("Archetypes() = %+v, want no archetype records", got)
	}
	empty, err := world.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if empty.EntriesBefore != 0 || empty.EntriesAfter != 0 || empty.Dropped != 0 || empty.Remaining != 0 || empty.BudgetLeft != cfg.CompactBudget {
		t.Fatalf("empty Compact = %+v, want no work", empty)
	}
	stats := world.Stats()
	if stats.Compacts != 6 || stats.Archetypes != 0 || stats.Entities != 24 || stats.Revision != 72 {
		t.Fatalf("Stats() = %+v, want six compaction passes over 24 records", stats)
	}
}

func TestSnapshotRoundTripKeepsArchetypes(t *testing.T) {
	cfg := testWorldConfig()
	world := newWorld(t, cfg)
	spawnEntity(t, world, "entity-1")
	addComponent(t, world, "entity-1", "health")
	addComponent(t, world, "entity-1", "motion")
	spawnEntity(t, world, "entity-2")
	addComponent(t, world, "entity-2", "health")
	if _, err := world.Query([]string{"health", "motion"}); err != nil {
		t.Fatalf("Query: %v", err)
	}
	data, err := world.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewComponentWorld(impl.WorldConfig{MaxEntities: 1, MaxArchetypes: 1, MaxComponents: 1, CompactBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	if got := fresh.Revision(); got != 5 {
		t.Fatalf("Revision() after restore = %d, want 5", got)
	}
	if got := fresh.Entities(); len(got) != 2 {
		t.Fatalf("Entities() after restore = %+v, want two entities", got)
	}
	if got := fresh.Archetypes(); len(got) != 2 {
		t.Fatalf("Archetypes() after restore = %+v, want two records", got)
	}
	health, err := fresh.Query([]string{"health"})
	if err != nil {
		t.Fatalf("Query(health) after restore: %v", err)
	}
	if health.Count != 2 || health.Entities[0] != "entity-1" || health.Entities[1] != "entity-2" {
		t.Fatalf("Query(health) after restore = %+v, want both entities", health)
	}
	both, err := fresh.Query([]string{"health", "motion"})
	if err != nil {
		t.Fatalf("Query(health, motion) after restore: %v", err)
	}
	if both.Count != 1 || both.Entities[0] != "entity-1" {
		t.Fatalf("Query(health, motion) after restore = %+v, want entity-1", both)
	}
	addComponent(t, fresh, "entity-2", "motion")
	shared, err := fresh.Query([]string{"health", "motion"})
	if err != nil {
		t.Fatalf("Query after restore and change: %v", err)
	}
	if shared.Count != 2 || shared.Entities[0] != "entity-1" || shared.Entities[1] != "entity-2" {
		t.Fatalf("Query after restore and change = %+v, want both entities", shared)
	}
	stats := fresh.Stats()
	if stats.Entities != 2 || stats.Archetypes != 2 || stats.ComponentAdds != 4 || stats.Queries != 4 || stats.Revision != 6 {
		t.Fatalf("Stats() after restore = %+v, want the restored world plus one addition", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	world := newWorld(t, testWorldConfig())
	spawnEntity(t, world, "entity-1")
	addComponent(t, world, "entity-1", "health")
	good, err := world.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-component-world-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := world.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := world.Entities(); len(got) != 1 || got[0].EntityID != "entity-1" {
			t.Fatalf("Entities() after rejected payload %d = %+v, want the live entity", i, got)
		}
		if got := world.Archetypes(); len(got) != 1 || got[0].Label != "health" {
			t.Fatalf("Archetypes() after rejected payload %d = %+v, want health", i, got)
		}
		if got := world.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
		if got := world.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
	}
	spawnEntity(t, world, "entity-2")
	stats := world.Stats()
	if stats.Rejected != 0 || stats.Entities != 2 || stats.Revision != 3 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live world untouched", stats)
	}
}

func TestParallelQueriesSeparateSignatures(t *testing.T) {
	cfg := impl.WorldConfig{MaxEntities: 8, MaxArchetypes: 8, MaxComponents: 8, CompactBudget: 4}
	world := newWorld(t, cfg)
	for i := 0; i < 6; i++ {
		entityID := fmt.Sprintf("entity-%d", i)
		spawnEntity(t, world, entityID)
		addComponent(t, world, entityID, fmt.Sprintf("component-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			componentID := fmt.Sprintf("component-%d", index)
			result, err := world.Query([]string{componentID})
			if err != nil {
				failures <- fmt.Errorf("Query(%s): %w", componentID, err)
				return
			}
			if result.Count != 1 || len(result.Entities) != 1 || result.Entities[0] != fmt.Sprintf("entity-%d", index) {
				failures <- fmt.Errorf("Query(%s) = %+v, want entity-%d", componentID, result, index)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel query: %v", err)
	}
	if got := world.Revision(); got != 12 {
		t.Fatalf("Revision() = %d, want 12 after six spawns and six component additions", got)
	}
	stats := world.Stats()
	if stats.Entities != 6 || stats.Archetypes != 6 || stats.Queries != 6 || stats.Rejected != 0 || stats.Cached != 6 {
		t.Fatalf("Stats() = %+v, want six cached answers", stats)
	}
}
