package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-pet-breeding-pedigree"
)

func testBreedingConfig() impl.BreedingConfig {
	return impl.BreedingConfig{
		MaxPets:       8,
		MaxBreeds:     8,
		MaxLitter:     3,
		CooldownTicks: 100,
		MaxLineage:    3,
	}
}

func newTestRegistry(t *testing.T) *impl.PedigreeRegistry {
	t.Helper()
	r := impl.NewPedigreeRegistry(testBreedingConfig())
	if err := r.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	return r
}

func registerTestPet(t *testing.T, r *impl.PedigreeRegistry, id, species, sex string) impl.Pet {
	t.Helper()
	pet, err := r.RegisterPet(id, "alice", species, sex)
	if err != nil {
		t.Fatalf("RegisterPet(%q) failed: %v", id, err)
	}
	return pet
}

func TestRegisterPetStartsReady(t *testing.T) {
	r := impl.NewPedigreeRegistry(testBreedingConfig())
	pet := registerTestPet(t, r, "pet-1", "fox", "male")
	if pet.ID != "pet-1" || pet.Owner != "alice" || pet.Species != "fox" || pet.Sex != "male" ||
		pet.Generation != 0 || pet.Breeds != 0 || pet.CooldownUntil != 0 || pet.State != impl.PetReady {
		t.Fatalf("pet = %+v, want a fresh ready fox", pet)
	}
	stored, ok := r.Pet("pet-1")
	if !ok || stored.State != impl.PetReady || stored.Species != "fox" {
		t.Fatalf("stored pet = %+v/%v, want the ready fox", stored, ok)
	}
	if pets := r.Pets("alice"); len(pets) != 1 || pets[0] != "pet-1" {
		t.Fatalf("alice pets = %v, want only pet-1", pets)
	}
	if species := r.Species(); len(species) != 1 || species[0] != "fox" {
		t.Fatalf("species = %v, want only fox", species)
	}
	if stats := r.Stats(); stats.Pets != 1 || stats.Ready != 1 {
		t.Fatalf("stats = %+v, want one ready pet", stats)
	}
}

func TestConfigureReplacesBreedingBounds(t *testing.T) {
	r := impl.NewPedigreeRegistry(testBreedingConfig())
	cfg := impl.BreedingConfig{
		MaxPets:       12,
		MaxBreeds:     12,
		MaxLitter:     4,
		CooldownTicks: 200,
		MaxLineage:    4,
	}
	if err := r.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := r.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		registerTestPet(t, r, fmt.Sprintf("pet-cfg-%02d", i), "fox", "male")
	}
	if stats := r.Stats(); stats.Pets != 12 {
		t.Fatalf("stats = %+v, want twelve pets under the new bounds", stats)
	}
}

func TestRegisterPetRejectsEmptyAndDuplicate(t *testing.T) {
	r := impl.NewPedigreeRegistry(testBreedingConfig())
	if _, err := r.RegisterPet("", "alice", "fox", "male"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty identifier error = %v, want ErrInvalidArgument", err)
	}
	if _, err := r.RegisterPet("pet-bad", "", "fox", "male"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty owner error = %v, want ErrInvalidArgument", err)
	}
	if _, err := r.RegisterPet("pet-bad", "alice", "", "male"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty species error = %v, want ErrInvalidArgument", err)
	}
	if _, err := r.RegisterPet("pet-bad", "alice", "fox", "other"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("invalid sex error = %v, want ErrInvalidArgument", err)
	}
	registerTestPet(t, r, "pet-1", "fox", "male")
	if _, err := r.RegisterPet("pet-1", "bob", "fox", "female"); !errors.Is(err, impl.ErrPetExists) {
		t.Fatalf("duplicate pet error = %v, want ErrPetExists", err)
	}
	if stats := r.Stats(); stats.Pets != 1 {
		t.Fatalf("stats = %+v, want one pet after rejected registrations", stats)
	}
}

func TestPairCreatesOffspring(t *testing.T) {
	r := newTestRegistry(t)
	registerTestPet(t, r, "sire", "fox", "male")
	registerTestPet(t, r, "dam", "fox", "female")
	breeding, err := r.Pair("sire", "dam", "pup", "female")
	if err != nil {
		t.Fatalf("Pair failed: %v", err)
	}
	if breeding.Sire != "sire" || breeding.Dam != "dam" || breeding.Offspring != "pup" || breeding.Generation != 1 {
		t.Fatalf("breeding = %+v, want the first-generation pup", breeding)
	}
	pup, ok := r.Pet("pup")
	if !ok || pup.Owner != "alice" || pup.Species != "fox" || pup.Sex != "female" ||
		pup.Generation != 1 || pup.State != impl.PetReady {
		t.Fatalf("pup = %+v/%v, want a ready first-generation fox", pup, ok)
	}
	sire, _ := r.Pet("sire")
	if sire.Breeds != 1 || sire.State != impl.PetCooldown || sire.CooldownUntil != 1100 {
		t.Fatalf("sire = %+v, want one breeding and cooldown until 1100", sire)
	}
	parentIDs := r.Pedigree("pup")
	if len(parentIDs) != 2 || parentIDs[0] != "sire" || parentIDs[1] != "dam" {
		t.Fatalf("pedigree = %v, want sire then dam", parentIDs)
	}
	if offspring := r.OffspringOf("sire"); len(offspring) != 1 || offspring[0] != "pup" {
		t.Fatalf("offspring = %v, want the pup", offspring)
	}
	if stats := r.Stats(); stats.Breedings != 1 || stats.Offspring != 1 {
		t.Fatalf("stats = %+v, want one breeding and one offspring", stats)
	}
}

func TestPairAdvancesGeneration(t *testing.T) {
	r := newTestRegistry(t)
	registerTestPet(t, r, "sire", "fox", "male")
	registerTestPet(t, r, "dam", "fox", "female")
	if _, err := r.Pair("sire", "dam", "child", "male"); err != nil {
		t.Fatalf("first Pair failed: %v", err)
	}
	registerTestPet(t, r, "mate", "fox", "female")
	if _, err := r.Pair("child", "mate", "grandchild", "female"); err != nil {
		t.Fatalf("second Pair failed: %v", err)
	}
	if generation := r.PetGeneration("child"); generation != 1 {
		t.Fatalf("child generation = %d, want 1", generation)
	}
	if generation := r.PetGeneration("grandchild"); generation != 2 {
		t.Fatalf("grandchild generation = %d, want 2", generation)
	}
	if ancestors := r.Ancestors("grandchild"); len(ancestors) != 4 {
		t.Fatalf("ancestors = %v, want child, mate, sire and dam", ancestors)
	}
}

func TestCooldownBlocksThenExpires(t *testing.T) {
	r := newTestRegistry(t)
	registerTestPet(t, r, "sire", "fox", "male")
	registerTestPet(t, r, "dam", "fox", "female")
	registerTestPet(t, r, "mate", "fox", "female")
	if _, err := r.Pair("sire", "dam", "pup", "male"); err != nil {
		t.Fatalf("first Pair failed: %v", err)
	}
	if _, err := r.Pair("sire", "mate", "pup-2", "female"); !errors.Is(err, impl.ErrCooldown) {
		t.Fatalf("cooldown error = %v, want ErrCooldown", err)
	}
	if ready := r.Advance(99); ready != 0 {
		t.Fatalf("ready after 99 ticks = %d, want 0", ready)
	}
	if ready := r.Advance(1); ready != 2 {
		t.Fatalf("ready after cooldown = %d, want sire and dam", ready)
	}
	if _, err := r.Pair("sire", "mate", "pup-2", "female"); err != nil {
		t.Fatalf("Pair after cooldown failed: %v", err)
	}
	if until := r.CooldownUntil("sire"); until != 1200 {
		t.Fatalf("sire cooldown = %d, want 1200", until)
	}
}

func TestSiblingsShareBothParents(t *testing.T) {
	r := newTestRegistry(t)
	registerTestPet(t, r, "sire", "fox", "male")
	registerTestPet(t, r, "dam", "fox", "female")
	if _, err := r.Pair("sire", "dam", "first", "male"); err != nil {
		t.Fatalf("first Pair failed: %v", err)
	}
	if ready := r.Advance(100); ready != 2 {
		t.Fatalf("advance readied %d pets, want both parents", ready)
	}
	if _, err := r.Pair("sire", "dam", "second", "female"); err != nil {
		t.Fatalf("second Pair failed: %v", err)
	}
	siblings := r.Siblings("first")
	if len(siblings) != 1 || siblings[0] != "second" {
		t.Fatalf("siblings = %v, want only second", siblings)
	}
	if offspring := r.OffspringOf("dam"); len(offspring) != 2 {
		t.Fatalf("dam offspring = %v, want two", offspring)
	}
}

func TestPairRejectsSameSex(t *testing.T) {
	r := newTestRegistry(t)
	registerTestPet(t, r, "male-a", "fox", "male")
	registerTestPet(t, r, "male-b", "fox", "male")
	if _, err := r.Pair("male-a", "male-b", "pup", "female"); !errors.Is(err, impl.ErrSameSex) {
		t.Fatalf("same sex error = %v, want ErrSameSex", err)
	}
	if _, ok := r.Pet("pup"); ok {
		t.Fatalf("pup must not exist after a rejected pairing")
	}
	if stats := r.Stats(); stats.Breedings != 0 {
		t.Fatalf("stats = %+v, want no breeding", stats)
	}
}

func TestPairRejectsInbreeding(t *testing.T) {
	r := newTestRegistry(t)
	registerTestPet(t, r, "sire", "fox", "male")
	registerTestPet(t, r, "dam", "fox", "female")
	if _, err := r.Pair("sire", "dam", "child", "female"); err != nil {
		t.Fatalf("first Pair failed: %v", err)
	}
	if ready := r.Advance(100); ready != 2 {
		t.Fatalf("advance readied %d pets, want both parents", ready)
	}
	if _, err := r.Pair("sire", "child", "incest", "male"); !errors.Is(err, impl.ErrInbred) {
		t.Fatalf("parent child error = %v, want ErrInbred", err)
	}
	if _, err := r.Pair("sire", "dam", "sibling", "male"); err != nil {
		t.Fatalf("second Pair failed: %v", err)
	}
	if _, err := r.Pair("child", "sibling", "incest-2", "female"); !errors.Is(err, impl.ErrInbred) {
		t.Fatalf("sibling error = %v, want ErrInbred", err)
	}
	if _, ok := r.Pet("incest"); ok {
		t.Fatalf("inbred offspring must not be registered")
	}
}

func TestPairRejectsUnknownAndRetired(t *testing.T) {
	r := newTestRegistry(t)
	registerTestPet(t, r, "sire", "fox", "male")
	registerTestPet(t, r, "dam", "fox", "female")
	if _, err := r.Pair("sire", "missing", "pup", "female"); !errors.Is(err, impl.ErrPetNotFound) {
		t.Fatalf("unknown pet error = %v, want ErrPetNotFound", err)
	}
	if _, err := r.RetirePet("sire"); err != nil {
		t.Fatalf("RetirePet failed: %v", err)
	}
	if _, err := r.Pair("sire", "dam", "pup", "female"); !errors.Is(err, impl.ErrPetRetired) {
		t.Fatalf("retired pet error = %v, want ErrPetRetired", err)
	}
	if stats := r.Stats(); stats.Rejections != 2 {
		t.Fatalf("stats = %+v, want two rejections", stats)
	}
}

func TestRegisterPetEnforcesPetCap(t *testing.T) {
	cfg := testBreedingConfig()
	cfg.MaxPets = 2
	r := impl.NewPedigreeRegistry(cfg)
	registerTestPet(t, r, "pet-1", "fox", "male")
	registerTestPet(t, r, "pet-2", "fox", "female")
	if _, err := r.RegisterPet("pet-3", "alice", "fox", "male"); !errors.Is(err, impl.ErrPetCap) {
		t.Fatalf("pet cap error = %v, want ErrPetCap", err)
	}
	if stats := r.Stats(); stats.Pets != 2 {
		t.Fatalf("stats = %+v, want two pets", stats)
	}
	if _, err := r.ReleasePet("pet-1"); err != nil {
		t.Fatalf("ReleasePet failed: %v", err)
	}
	registerTestPet(t, r, "pet-3", "fox", "male")
	if stats := r.Stats(); stats.Pets != 2 {
		t.Fatalf("stats after capacity was released = %+v, want two pets", stats)
	}
}

func TestPairEnforcesLitterLimit(t *testing.T) {
	cfg := testBreedingConfig()
	cfg.MaxLitter = 1
	r := impl.NewPedigreeRegistry(cfg)
	if err := r.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	registerTestPet(t, r, "sire", "fox", "male")
	registerTestPet(t, r, "dam", "fox", "female")
	registerTestPet(t, r, "mate", "fox", "female")
	if _, err := r.Pair("sire", "dam", "pup", "male"); err != nil {
		t.Fatalf("Pair failed: %v", err)
	}
	sire, _ := r.Pet("sire")
	if sire.State != impl.PetRetired || sire.Breeds != 1 {
		t.Fatalf("sire = %+v, want retired after one litter", sire)
	}
	if _, err := r.Pair("sire", "mate", "pup-2", "female"); !errors.Is(err, impl.ErrPetRetired) {
		t.Fatalf("second breeding error = %v, want ErrPetRetired", err)
	}
	if retired := r.RetiredPets(); len(retired) != 2 {
		t.Fatalf("retired = %v, want both parents", retired)
	}
	if stats := r.Stats(); stats.Retired != 2 || stats.Breedings != 1 {
		t.Fatalf("stats = %+v, want two retired pets and one breeding", stats)
	}
}

func TestSnapshotRestoresPedigreeAndCooldown(t *testing.T) {
	r := newTestRegistry(t)
	registerTestPet(t, r, "sire", "fox", "male")
	registerTestPet(t, r, "dam", "fox", "female")
	registerTestPet(t, r, "mate", "fox", "female")
	if _, err := r.Pair("sire", "dam", "pup", "male"); err != nil {
		t.Fatalf("Pair failed: %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPedigreeRegistry(testBreedingConfig())
	if err := restored.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	pup, ok := restored.Pet("pup")
	if !ok || pup.Generation != 1 || pup.State != impl.PetReady {
		t.Fatalf("restored pup = %+v/%v, want the ready first-generation fox", pup, ok)
	}
	if parents := restored.Pedigree("pup"); len(parents) != 2 || parents[0] != "sire" || parents[1] != "dam" {
		t.Fatalf("restored pedigree = %v, want sire and dam", parents)
	}
	if !restored.Related("sire", "pup") {
		t.Fatalf("restored ancestry must link sire and pup")
	}
	if until := restored.CooldownUntil("sire"); until != 1100 {
		t.Fatalf("restored cooldown = %d, want 1100", until)
	}
	if ready := restored.Advance(100); ready != 2 {
		t.Fatalf("advance after restore = %d, want both parents ready", ready)
	}
	if _, err := restored.Pair("sire", "mate", "pup-2", "female"); err != nil {
		t.Fatalf("Pair after restore failed: %v", err)
	}
	if ready := restored.Advance(100); ready != 2 {
		t.Fatalf("advance readied %d pets, want the parents ready again", ready)
	}
	if _, err := restored.Pair("sire", "pup", "incest", "female"); !errors.Is(err, impl.ErrInbred) {
		t.Fatalf("inbreeding after restore error = %v, want ErrInbred", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	r := newTestRegistry(t)
	registerTestPet(t, r, "sire", "fox", "male")
	registerTestPet(t, r, "dam", "fox", "female")
	if _, err := r.Pair("sire", "dam", "pup", "male"); err != nil {
		t.Fatalf("Pair failed: %v", err)
	}
	data, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := r.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := r.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := r.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	if pet, ok := r.Pet("pup"); !ok || pet.Generation != 1 {
		t.Fatalf("pup after rejected restore = %+v/%v, want the untouched pup", pet, ok)
	}
	if parents := r.Pedigree("pup"); len(parents) != 2 {
		t.Fatalf("pedigree after rejected restore = %v, want two parents", parents)
	}
}

func TestConcurrentDistinctPairsAreIsolated(t *testing.T) {
	cfg := testBreedingConfig()
	cfg.MaxPets = 16
	cfg.MaxBreeds = 8
	r := impl.NewPedigreeRegistry(cfg)
	if err := r.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	const workers = 8
	for i := 0; i < workers; i++ {
		registerTestPet(t, r, fmt.Sprintf("sire-%02d", i), "fox", "male")
		registerTestPet(t, r, fmt.Sprintf("dam-%02d", i), "fox", "female")
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = r.Pair(fmt.Sprintf("sire-%02d", i), fmt.Sprintf("dam-%02d", i), fmt.Sprintf("pup-%02d", i), "female")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("pair %d failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		pup, ok := r.Pet(fmt.Sprintf("pup-%02d", i))
		if !ok || pup.Generation != 1 {
			t.Fatalf("pup %d = %+v/%v, want a first-generation pup", i, pup, ok)
		}
	}
	if stats := r.Stats(); stats.Breedings != workers || stats.Offspring != workers {
		t.Fatalf("stats = %+v, want %d breedings and offspring", stats, workers)
	}
}
