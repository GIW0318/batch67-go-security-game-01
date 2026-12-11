package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-pet-feeding-bond"
)

func testPetConfig() impl.PetConfig {
	return impl.PetConfig{
		MaxPets:      8,
		MaxSatiation: 10,
		MaxFeedUnits: 4,
		MaxBond:      20,
	}
}

func newTestLedger(t *testing.T, cfg impl.PetConfig) *impl.PetBondLedger {
	t.Helper()
	return impl.NewPetBondLedger(cfg)
}

func adoptPet(t *testing.T, l *impl.PetBondLedger, id, species string) impl.Pet {
	t.Helper()
	pet, err := l.AdoptPet(id, species)
	if err != nil {
		t.Fatalf("AdoptPet(%q) failed: %v", id, err)
	}
	return pet
}

func TestNewPetLedgerStartsEmpty(t *testing.T) {
	l := newTestLedger(t, testPetConfig())
	if got := l.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := l.MaxBond(); got != 20 {
		t.Fatalf("MaxBond() = %d, want 20", got)
	}
	pet := adoptPet(t, l, "pet-1", "cat")
	if pet.ID != "pet-1" || pet.Species != "cat" || pet.Satiation != 0 || pet.Bond != 0 || pet.State != impl.PetHungry || pet.Generation == 0 {
		t.Fatalf("pet = %+v, want a hungry cat with no bond", pet)
	}
	if stats := l.Stats(); stats.Pets != 1 || stats.Hungry != 1 || stats.Units != 0 {
		t.Fatalf("stats = %+v, want one hungry pet", stats)
	}
}

func TestConfigureReplacesPetLimits(t *testing.T) {
	l := newTestLedger(t, testPetConfig())
	cfg := impl.PetConfig{MaxPets: 12, MaxSatiation: 20, MaxFeedUnits: 6, MaxBond: 30}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 10; i++ {
		adoptPet(t, l, fmt.Sprintf("pet-cfg-%d", i), "cat")
	}
	if got := l.Usage(); got != 10 {
		t.Fatalf("Usage() = %d, want 10 pets under the new limits", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	l := newTestLedger(t, testPetConfig())
	cases := []impl.PetConfig{
		{MaxPets: 0, MaxSatiation: 10, MaxFeedUnits: 4, MaxBond: 20},
		{MaxPets: 8, MaxSatiation: 0, MaxFeedUnits: 4, MaxBond: 20},
		{MaxPets: 8, MaxSatiation: 10, MaxFeedUnits: 0, MaxBond: 20},
		{MaxPets: 8, MaxSatiation: 10, MaxFeedUnits: 4, MaxBond: 0},
	}
	for i, cfg := range cases {
		if err := l.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := l.Config(); got != testPetConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestAdoptPetRecordsSpecies(t *testing.T) {
	l := newTestLedger(t, testPetConfig())
	pet := adoptPet(t, l, "pet-a", "dog")
	if pet.Species != "dog" || pet.State != impl.PetHungry || pet.Satiation != 0 || pet.Bond != 0 {
		t.Fatalf("pet = %+v, want a hungry dog", pet)
	}
	if pets := l.Pets(); len(pets) != 1 || pets[0] != "pet-a" {
		t.Fatalf("Pets() = %v, want [pet-a]", pets)
	}
	if got := l.State("pet-a"); got != impl.PetHungry {
		t.Fatalf("State() = %q, want hungry", got)
	}
	if got := len(l.Species()); got != 1 {
		t.Fatalf("len(Species()) = %d, want 1", got)
	}
}

func TestFeedRaisesSatiationAndBond(t *testing.T) {
	l := newTestLedger(t, testPetConfig())
	adoptPet(t, l, "pet-a", "cat")
	pet, err := l.Feed("pet-a", 3)
	if err != nil {
		t.Fatalf("Feed failed: %v", err)
	}
	if pet.Satiation != 3 || pet.Bond != 1 || pet.State != impl.PetFed {
		t.Fatalf("pet = %+v, want satiation 3 and bond 1", pet)
	}
	if got := l.Satiation("pet-a"); got != 3 {
		t.Fatalf("Satiation() = %d, want 3", got)
	}
	if got := l.Bond("pet-a"); got != 1 {
		t.Fatalf("Bond() = %d, want 1", got)
	}
	if got := l.FeedTotal("pet-a"); got != 3 {
		t.Fatalf("FeedTotal() = %d, want 3", got)
	}
	if stats := l.Stats(); stats.Feeds != 1 || stats.Units != 3 || stats.Fed != 1 {
		t.Fatalf("stats = %+v, want one feed of three units", stats)
	}
}

func TestPlaySpendsSatiationAndRaisesBond(t *testing.T) {
	l := newTestLedger(t, testPetConfig())
	adoptPet(t, l, "pet-a", "cat")
	if _, err := l.Feed("pet-a", 4); err != nil {
		t.Fatalf("Feed failed: %v", err)
	}
	pet, err := l.Play("pet-a")
	if err != nil {
		t.Fatalf("Play failed: %v", err)
	}
	if pet.Satiation != 3 || pet.Bond != 3 {
		t.Fatalf("pet = %+v, want satiation 3 and bond 3", pet)
	}
	if got := l.PlayTotal("pet-a"); got != 1 {
		t.Fatalf("PlayTotal() = %d, want 1", got)
	}
	if stats := l.Stats(); stats.Plays != 1 || stats.Bond != 3 {
		t.Fatalf("stats = %+v, want one play and three bond points", stats)
	}
}

func TestDecayDrivesPetHungry(t *testing.T) {
	l := newTestLedger(t, testPetConfig())
	adoptPet(t, l, "pet-a", "cat")
	if _, err := l.Feed("pet-a", 4); err != nil {
		t.Fatalf("Feed failed: %v", err)
	}
	if got := l.Decay(2); got != 1 {
		t.Fatalf("Decay(2) = %d, want 1 decayed pet", got)
	}
	if got := l.Satiation("pet-a"); got != 2 {
		t.Fatalf("Satiation() = %d, want 2", got)
	}
	if got := l.Decay(10); got != 1 {
		t.Fatalf("Decay(10) = %d, want the pet to reach hungry", got)
	}
	if got := l.Satiation("pet-a"); got != 0 {
		t.Fatalf("Satiation() = %d, want 0 after full decay", got)
	}
	if got := l.State("pet-a"); got != impl.PetHungry {
		t.Fatalf("State() = %q, want hungry", got)
	}
	if got := l.HungryCount(); got != 1 {
		t.Fatalf("HungryCount() = %d, want 1", got)
	}
}

func TestAdoptPetRejectsDuplicateID(t *testing.T) {
	l := newTestLedger(t, testPetConfig())
	adoptPet(t, l, "pet-a", "cat")
	if _, err := l.AdoptPet("pet-a", "dog"); !errors.Is(err, impl.ErrPetExists) {
		t.Fatalf("duplicate pet error = %v, want ErrPetExists", err)
	}
	pet, ok := l.Pet("pet-a")
	if !ok || pet.Species != "cat" {
		t.Fatalf("pet = %+v/%v, want the original cat", pet, ok)
	}
}

func TestFeedRejectsUnknownPet(t *testing.T) {
	l := newTestLedger(t, testPetConfig())
	if _, err := l.Feed("pet-missing", 1); !errors.Is(err, impl.ErrPetNotFound) {
		t.Fatalf("unknown feed error = %v, want ErrPetNotFound", err)
	}
	if _, err := l.Play("pet-missing"); !errors.Is(err, impl.ErrPetNotFound) {
		t.Fatalf("unknown play error = %v, want ErrPetNotFound", err)
	}
	if got := l.Stats().Feeds; got != 0 {
		t.Fatalf("Stats().Feeds = %d, want 0", got)
	}
}

func TestFeedRejectsOverLimitOrFull(t *testing.T) {
	l := newTestLedger(t, testPetConfig())
	adoptPet(t, l, "pet-a", "cat")
	if _, err := l.Feed("pet-a", 5); !errors.Is(err, impl.ErrFeedCap) {
		t.Fatalf("over feed cap error = %v, want ErrFeedCap", err)
	}
	if _, err := l.Feed("pet-a", 4); err != nil {
		t.Fatalf("Feed failed: %v", err)
	}
	if _, err := l.Feed("pet-a", 4); err != nil {
		t.Fatalf("Feed failed: %v", err)
	}
	if _, err := l.Feed("pet-a", 3); !errors.Is(err, impl.ErrSatiationFull) {
		t.Fatalf("full satiation error = %v, want ErrSatiationFull", err)
	}
	if got := l.Satiation("pet-a"); got != 8 {
		t.Fatalf("Satiation() = %d, want 8", got)
	}
	if _, err := l.Play("pet-missing"); !errors.Is(err, impl.ErrPetNotFound) {
		t.Fatalf("unknown play error = %v, want ErrPetNotFound", err)
	}
}

func TestPetCapacityEnforcedAndReleased(t *testing.T) {
	cfg := testPetConfig()
	cfg.MaxPets = 2
	l := newTestLedger(t, cfg)
	adoptPet(t, l, "pet-a", "cat")
	adoptPet(t, l, "pet-b", "dog")
	if _, err := l.AdoptPet("pet-c", "bird"); !errors.Is(err, impl.ErrPetCap) {
		t.Fatalf("pet over capacity error = %v, want ErrPetCap", err)
	}
	if _, err := l.ReleasePet("pet-a"); err != nil {
		t.Fatalf("ReleasePet failed: %v", err)
	}
	adoptPet(t, l, "pet-c", "bird")
	if got := l.Usage(); got != 2 {
		t.Fatalf("Usage() = %d, want 2 after the slot was released", got)
	}
}

func TestSatiationCapEnforced(t *testing.T) {
	cfg := testPetConfig()
	cfg.MaxSatiation = 5
	l := newTestLedger(t, cfg)
	adoptPet(t, l, "pet-a", "cat")
	if _, err := l.Feed("pet-a", 4); err != nil {
		t.Fatalf("Feed failed: %v", err)
	}
	if _, err := l.Feed("pet-a", 2); !errors.Is(err, impl.ErrSatiationFull) {
		t.Fatalf("satiation cap error = %v, want ErrSatiationFull", err)
	}
	if got := l.Satiation("pet-a"); got != 4 {
		t.Fatalf("Satiation() = %d, want 4", got)
	}
	if got := l.Stats().Units; got != 4 {
		t.Fatalf("Stats().Units = %d, want 4", got)
	}
}

func TestSnapshotRestoresSatiationAndBond(t *testing.T) {
	l := newTestLedger(t, testPetConfig())
	adoptPet(t, l, "pet-a", "cat")
	adoptPet(t, l, "pet-b", "dog")
	if _, err := l.Feed("pet-a", 4); err != nil {
		t.Fatalf("Feed failed: %v", err)
	}
	if _, err := l.Play("pet-a"); err != nil {
		t.Fatalf("Play failed: %v", err)
	}
	if _, err := l.Feed("pet-b", 2); err != nil {
		t.Fatalf("Feed failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPetBondLedger(testPetConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.Satiation("pet-a"); got != 3 {
		t.Fatalf("restored satiation = %d, want 3", got)
	}
	if got := restored.Bond("pet-a"); got != 3 {
		t.Fatalf("restored bond = %d, want 3", got)
	}
	if got := restored.FeedTotal("pet-b"); got != 2 {
		t.Fatalf("restored feed total = %d, want 2", got)
	}
	if got := restored.HungryCount(); got != 0 {
		t.Fatalf("restored hungry count = %d, want 0", got)
	}
	if _, err := restored.Feed("pet-b", 3); err != nil {
		t.Fatalf("Feed after restore failed: %v", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := newTestLedger(t, testPetConfig())
	adoptPet(t, l, "pet-a", "cat")
	if _, err := l.Feed("pet-a", 3); err != nil {
		t.Fatalf("Feed failed: %v", err)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore([]byte("{not-pet")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := l.Satiation("pet-a"); got != 3 {
		t.Fatalf("satiation after rejected restore = %d, want 3", got)
	}
}

func TestConcurrentFeedDifferentPets(t *testing.T) {
	cfg := testPetConfig()
	cfg.MaxPets = 16
	l := newTestLedger(t, cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		adoptPet(t, l, fmt.Sprintf("pet-c%02d", i), "cat")
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.Feed(fmt.Sprintf("pet-c%02d", i), 2)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("feed %d failed: %v", i, err)
		}
	}
	if got := l.Stats().Units; got != int64(workers*2) {
		t.Fatalf("Stats().Units = %d, want %d", got, workers*2)
	}
	for i := 0; i < workers; i++ {
		if got := l.Satiation(fmt.Sprintf("pet-c%02d", i)); got != 2 {
			t.Fatalf("pet %d satiation = %d, want 2", i, got)
		}
	}
}
