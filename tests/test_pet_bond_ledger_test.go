package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-pet-bond-ledger"
)

func testBondConfig() impl.BondConfig {
	return impl.BondConfig{
		MaxPets:       64,
		MaxCages:      8,
		DailyFeed:     20,
		ReclaimBudget: 4,
		MaxTier:       3,
		TierStep:      2,
		LeaseDays:     2,
	}
}

func newPetLedger(t *testing.T) *impl.PetBondLedger {
	t.Helper()
	return impl.NewPetBondLedger(testBondConfig())
}

func recruitPet(t *testing.T, ledger *impl.PetBondLedger, petID, ownerID, species string) impl.Pet {
	t.Helper()
	pet, err := ledger.Recruit(impl.PetRequest{PetID: petID, OwnerID: ownerID, Species: species})
	if err != nil {
		t.Fatalf("Recruit(%s, %s, %s): %v", petID, ownerID, species, err)
	}
	return pet
}

func openCage(t *testing.T, ledger *impl.PetBondLedger, cageID, ownerID string) impl.Cage {
	t.Helper()
	cage, err := ledger.OpenCage(cageID, ownerID)
	if err != nil {
		t.Fatalf("OpenCage(%s, %s): %v", cageID, ownerID, err)
	}
	return cage
}

func feedPet(t *testing.T, ledger *impl.PetBondLedger, petID string, amount int) impl.Pet {
	t.Helper()
	pet, err := ledger.Feed(petID, amount)
	if err != nil {
		t.Fatalf("Feed(%s, %d): %v", petID, amount, err)
	}
	return pet
}

func promotePet(t *testing.T, ledger *impl.PetBondLedger, petID string) impl.Pet {
	t.Helper()
	pet, err := ledger.Promote(petID)
	if err != nil {
		t.Fatalf("Promote(%s): %v", petID, err)
	}
	return pet
}

func spendBond(t *testing.T, ledger *impl.PetBondLedger, petID string, amount int) impl.Pet {
	t.Helper()
	pet, err := ledger.Spend(petID, amount)
	if err != nil {
		t.Fatalf("Spend(%s, %d): %v", petID, amount, err)
	}
	return pet
}

func boardPet(t *testing.T, ledger *impl.PetBondLedger, petID, cageID string, day uint64) impl.Cage {
	t.Helper()
	cage, err := ledger.Board(petID, cageID, day)
	if err != nil {
		t.Fatalf("Board(%s, %s, %d): %v", petID, cageID, day, err)
	}
	return cage
}

func leasePet(t *testing.T, ledger *impl.PetBondLedger, petID, keeperID string, day uint64) impl.Pet {
	t.Helper()
	pet, err := ledger.Lease(petID, keeperID, day)
	if err != nil {
		t.Fatalf("Lease(%s, %s, %d): %v", petID, keeperID, day, err)
	}
	return pet
}

func TestNewPetLedgerReportsEmptyState(t *testing.T) {
	ledger := newPetLedger(t)
	if got := ledger.Config(); got != testBondConfig() {
		t.Fatalf("Config() = %+v, want %+v", got, testBondConfig())
	}
	if got := ledger.Day(); got != 0 {
		t.Fatalf("Day() = %d, want 0 before any advance", got)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if _, ok := ledger.Pet("pet-1"); ok {
		t.Fatal("Pet reported a pet that was never recruited")
	}
	if got := ledger.Bonds("alice"); len(got) != 0 {
		t.Fatalf("Bonds(alice) = %+v, want no pets", got)
	}
	if _, ok := ledger.Cage("cage-1"); ok {
		t.Fatal("Cage reported a cage that was never opened")
	}
	if _, ok := ledger.CageOf("pet-1"); ok {
		t.Fatal("CageOf reported a pet that was never boarded")
	}
	if got := ledger.Cages(); len(got) != 0 {
		t.Fatalf("Cages() = %+v, want no cages", got)
	}
	if got := ledger.OwnerBond("alice"); got != 0 {
		t.Fatalf("OwnerBond(alice) = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Live != 0 || stats.Kept != 0 || stats.Boarded != 0 || stats.Leased != 0 || stats.Cages != 0 || stats.BondTotal != 0 {
		t.Fatalf("Stats() = %+v, want an empty ledger", stats)
	}
	if stats.Recruited != 0 || stats.Fed != 0 || stats.Spent != 0 || stats.Promoted != 0 || stats.Released != 0 {
		t.Fatalf("Stats() = %+v, want zero counters", stats)
	}
	if stats.LeasesStarted != 0 || stats.LeasesReturned != 0 || stats.LeasesExpired != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want zero activity", stats)
	}
	if stats.Generation != 1 {
		t.Fatalf("Stats().Generation = %d, want 1", stats.Generation)
	}
	first := recruitPet(t, ledger, "pet-1", "alice", "ember-fox")
	if first.PetID != "pet-1" || first.OwnerID != "alice" || first.Species != "ember-fox" {
		t.Fatalf("first pet = %+v, want pet-1 owned by alice", first)
	}
	if first.State != impl.PetKept || first.Bond != 0 || first.Tier != 0 || first.CageID != "" || first.KeeperID != "" {
		t.Fatalf("first pet = %+v, want a kept pet at bond tier zero", first)
	}
	if first.Sequence != 1 || first.Generation != 1 {
		t.Fatalf("first pet = %+v, want sequence 1 at generation 1", first)
	}
}

func TestConfigureReplacesBounds(t *testing.T) {
	ledger := newPetLedger(t)
	tight := testBondConfig()
	tight.MaxPets = 2
	tight.DailyFeed = 3
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after reconfiguration", got)
	}
	recruitPet(t, ledger, "pet-1", "alice", "ember-fox")
	recruitPet(t, ledger, "pet-2", "bob", "moss-owl")
	if _, err := ledger.Recruit(impl.PetRequest{PetID: "pet-3", OwnerID: "carol", Species: "dune-moth"}); !errors.Is(err, impl.ErrPetLimit) {
		t.Fatalf("Recruit past the configured headroom = %v, want ErrPetLimit", err)
	}
	if _, err := ledger.Feed("pet-1", 3); err != nil {
		t.Fatalf("Feed within the new budget: %v", err)
	}
	if _, err := ledger.Feed("pet-1", 1); !errors.Is(err, impl.ErrFeedBudget) {
		t.Fatalf("Feed past the new budget = %v, want ErrFeedBudget", err)
	}
	if got := ledger.OwnerBond("alice"); got != 3 {
		t.Fatalf("OwnerBond(alice) = %d, want 3", got)
	}
	stats := ledger.Stats()
	if stats.Live != 2 || stats.Kept != 2 || stats.Fed != 3 || stats.BondTotal != 3 {
		t.Fatalf("Stats() = %+v, want two kept pets holding three bond points", stats)
	}
	if stats.Recruited != 2 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two recruits and two rejections", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	ledger := newPetLedger(t)
	base := ledger.Config()
	invalid := []impl.BondConfig{
		{MaxPets: 0, MaxCages: 8, DailyFeed: 20, ReclaimBudget: 4, MaxTier: 3, TierStep: 2, LeaseDays: 2},
		{MaxPets: 64, MaxCages: 0, DailyFeed: 20, ReclaimBudget: 4, MaxTier: 3, TierStep: 2, LeaseDays: 2},
		{MaxPets: 64, MaxCages: 8, DailyFeed: 0, ReclaimBudget: 4, MaxTier: 3, TierStep: 2, LeaseDays: 2},
		{MaxPets: 64, MaxCages: 8, DailyFeed: 20, ReclaimBudget: 0, MaxTier: 3, TierStep: 2, LeaseDays: 2},
		{MaxPets: 64, MaxCages: 8, DailyFeed: 20, ReclaimBudget: 4, MaxTier: 0, TierStep: 2, LeaseDays: 2},
		{MaxPets: 64, MaxCages: 8, DailyFeed: 20, ReclaimBudget: 4, MaxTier: 3, TierStep: 0, LeaseDays: 2},
		{MaxPets: 64, MaxCages: 8, DailyFeed: 20, ReclaimBudget: 4, MaxTier: 3, TierStep: 2, LeaseDays: 0},
	}
	for i, cfg := range invalid {
		if err := ledger.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
		if got := ledger.Config(); got != base {
			t.Fatalf("Config() after invalid %d = %+v, want the original bounds", i, got)
		}
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected bounds = %d, want 1", got)
	}
	if err := ledger.AdvanceDay(1); err != nil {
		t.Fatalf("AdvanceDay(1): %v", err)
	}
	if got := ledger.Day(); got != 1 {
		t.Fatalf("Day() = %d, want 1", got)
	}
	if err := ledger.AdvanceDay(0); !errors.Is(err, impl.ErrDayBackwards) {
		t.Fatalf("AdvanceDay(0) = %v, want ErrDayBackwards", err)
	}
	if got := ledger.Day(); got != 1 {
		t.Fatalf("Day() after a backwards advance = %d, want 1", got)
	}
}

func TestRecruitCreatesFirstPet(t *testing.T) {
	ledger := newPetLedger(t)
	first := recruitPet(t, ledger, "pet-1", "alice", "ember-fox")
	if first.PetID != "pet-1" || first.OwnerID != "alice" || first.Species != "ember-fox" {
		t.Fatalf("first pet = %+v, want pet-1 owned by alice", first)
	}
	if first.State != impl.PetKept || first.Bond != 0 || first.Tier != 0 {
		t.Fatalf("first pet = %+v, want a kept pet at bond tier zero", first)
	}
	if first.CageID != "" || first.KeeperID != "" || first.LeaseUntil != 0 {
		t.Fatalf("first pet = %+v, want no cage and no keeper", first)
	}
	if first.Sequence != 1 || first.Generation != 1 {
		t.Fatalf("first pet = %+v, want sequence 1 at generation 1", first)
	}
	second := recruitPet(t, ledger, "pet-2", "bob", "moss-owl")
	if second.PetID != "pet-2" || second.Sequence != 2 {
		t.Fatalf("second pet = %+v, want pet-2 at sequence 2", second)
	}
	if _, err := ledger.Recruit(impl.PetRequest{PetID: "pet-1", OwnerID: "carol", Species: "dune-moth"}); !errors.Is(err, impl.ErrPetExists) {
		t.Fatalf("duplicate Recruit = %v, want ErrPetExists", err)
	}
	if got := ledger.Bonds("alice"); len(got) != 1 || got[0].PetID != "pet-1" {
		t.Fatalf("Bonds(alice) = %+v, want only pet-1", got)
	}
	if got := ledger.Bonds("bob"); len(got) != 1 || got[0].PetID != "pet-2" {
		t.Fatalf("Bonds(bob) = %+v, want only pet-2", got)
	}
	if got := ledger.Bonds("carol"); len(got) != 0 {
		t.Fatalf("Bonds(carol) = %+v, want no pets", got)
	}
	if got := ledger.OwnerBond("alice"); got != 0 {
		t.Fatalf("OwnerBond(alice) = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Live != 2 || stats.Kept != 2 || stats.Recruited != 2 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two kept pets and one rejection", stats)
	}
	if stats.Cages != 0 || stats.BondTotal != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an unbound ledger at generation 1", stats)
	}
}

func TestFeedRaisesBondWithinBudget(t *testing.T) {
	ledger := newPetLedger(t)
	recruitPet(t, ledger, "pet-1", "alice", "ember-fox")
	fed := feedPet(t, ledger, "pet-1", 4)
	if fed.Bond != 4 || fed.Tier != 0 || fed.State != impl.PetKept {
		t.Fatalf("Feed(4) = %+v, want four bond points at tier zero", fed)
	}
	fed = feedPet(t, ledger, "pet-1", 2)
	if fed.Bond != 6 {
		t.Fatalf("Feed(2) = %+v, want six bond points", fed)
	}
	if _, err := ledger.Feed("pet-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Feed(0) = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Feed("pet-1", -1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Feed(-1) = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Feed("pet-9", 1); !errors.Is(err, impl.ErrPetMissing) {
		t.Fatalf("Feed of an unknown pet = %v, want ErrPetMissing", err)
	}
	if got := ledger.OwnerBond("alice"); got != 6 {
		t.Fatalf("OwnerBond(alice) = %d, want 6", got)
	}
	stats := ledger.Stats()
	if stats.BondTotal != 6 || stats.Fed != 6 || stats.Live != 1 || stats.Kept != 1 {
		t.Fatalf("Stats() = %+v, want six fed bond points on one kept pet", stats)
	}
	if stats.Rejected != 3 {
		t.Fatalf("Stats().Rejected = %d, want 3", stats.Rejected)
	}
}

func TestPromoteAndSpendBond(t *testing.T) {
	ledger := newPetLedger(t)
	recruitPet(t, ledger, "pet-1", "alice", "ember-fox")
	feedPet(t, ledger, "pet-1", 6)
	promoted := promotePet(t, ledger, "pet-1")
	if promoted.Tier != 1 || promoted.Bond != 6 {
		t.Fatalf("first Promote = %+v, want tier 1 holding six bond points", promoted)
	}
	promoted = promotePet(t, ledger, "pet-1")
	if promoted.Tier != 2 || promoted.Bond != 6 {
		t.Fatalf("second Promote = %+v, want tier 2 holding six bond points", promoted)
	}
	promoted = promotePet(t, ledger, "pet-1")
	if promoted.Tier != 3 || promoted.Bond != 6 {
		t.Fatalf("third Promote = %+v, want the highest tier holding six bond points", promoted)
	}
	if _, err := ledger.Promote("pet-1"); !errors.Is(err, impl.ErrTierMax) {
		t.Fatalf("Promote past the highest tier = %v, want ErrTierMax", err)
	}
	spent := spendBond(t, ledger, "pet-1", 2)
	if spent.Bond != 4 || spent.Tier != 3 {
		t.Fatalf("Spend(2) = %+v, want four bond points and the tier untouched", spent)
	}
	if _, err := ledger.Spend("pet-1", 5); !errors.Is(err, impl.ErrBondShort) {
		t.Fatalf("Spend past the bond balance = %v, want ErrBondShort", err)
	}
	if _, err := ledger.Spend("pet-1", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Spend(0) = %v, want ErrInvalidArgument", err)
	}
	if got := ledger.OwnerBond("alice"); got != 4 {
		t.Fatalf("OwnerBond(alice) = %d, want 4", got)
	}
	stats := ledger.Stats()
	if stats.Promoted != 3 || stats.Spent != 2 || stats.BondTotal != 4 {
		t.Fatalf("Stats() = %+v, want three promotions and two spent points", stats)
	}
	if stats.Rejected != 3 || stats.Fed != 6 {
		t.Fatalf("Stats() = %+v, want three rejections and six fed points", stats)
	}
}

func TestBoardAndUnboardPet(t *testing.T) {
	ledger := newPetLedger(t)
	openCage(t, ledger, "cage-1", "alice")
	recruitPet(t, ledger, "pet-1", "alice", "ember-fox")
	boarded := boardPet(t, ledger, "pet-1", "cage-1", 0)
	if boarded.CageID != "cage-1" || boarded.OwnerID != "alice" || boarded.PetID != "pet-1" {
		t.Fatalf("Board = %+v, want cage-1 holding pet-1 for alice", boarded)
	}
	if boarded.State != impl.CageOccupied || boarded.Expires != 2 {
		t.Fatalf("Board = %+v, want an occupied cage until day 2", boarded)
	}
	if boarded.Sequence != 1 || boarded.Generation != 1 {
		t.Fatalf("Board = %+v, want creation sequence 1 at generation 1", boarded)
	}
	stored, ok := ledger.Pet("pet-1")
	if !ok || stored.State != impl.PetBoarded || stored.CageID != "cage-1" || stored.LeaseUntil != 2 {
		t.Fatalf("Pet(pet-1) = %+v/%v, want a boarded pet until day 2", stored, ok)
	}
	located, ok := ledger.CageOf("pet-1")
	if !ok || located.CageID != "cage-1" {
		t.Fatalf("CageOf(pet-1) = %+v/%v, want cage-1", located, ok)
	}
	openCage(t, ledger, "cage-2", "alice")
	recruitPet(t, ledger, "pet-2", "bob", "moss-owl")
	if _, err := ledger.Board("pet-2", "cage-2", 0); !errors.Is(err, impl.ErrCageState) {
		t.Fatalf("Board into another owner's cage = %v, want ErrCageState", err)
	}
	if _, err := ledger.Board("pet-1", "cage-2", 0); !errors.Is(err, impl.ErrPetState) {
		t.Fatalf("Board of an already boarded pet = %v, want ErrPetState", err)
	}
	if err := ledger.Unboard("pet-1"); err != nil {
		t.Fatalf("Unboard: %v", err)
	}
	stored, ok = ledger.Pet("pet-1")
	if !ok || stored.State != impl.PetKept || stored.CageID != "" || stored.LeaseUntil != 0 {
		t.Fatalf("Pet(pet-1) after Unboard = %+v/%v, want a kept pet", stored, ok)
	}
	freed, ok := ledger.Cage("cage-1")
	if !ok || freed.State != impl.CageOpen || freed.PetID != "" {
		t.Fatalf("Cage(cage-1) after Unboard = %+v/%v, want an open cage", freed, ok)
	}
	if freed.Generation != 2 {
		t.Fatalf("Cage(cage-1).Generation = %d, want 2 after being freed", freed.Generation)
	}
	if err := ledger.CloseCage("cage-1"); err != nil {
		t.Fatalf("CloseCage: %v", err)
	}
	if err := ledger.CloseCage("cage-1"); !errors.Is(err, impl.ErrCageState) {
		t.Fatalf("repeated CloseCage = %v, want ErrCageState", err)
	}
	if _, err := ledger.OpenCage("cage-1", "alice"); !errors.Is(err, impl.ErrCageExists) {
		t.Fatalf("duplicate OpenCage = %v, want ErrCageExists", err)
	}
	stats := ledger.Stats()
	if stats.Cages != 2 || stats.Live != 2 || stats.Kept != 2 || stats.Boarded != 0 {
		t.Fatalf("Stats() = %+v, want two kept pets and two cages", stats)
	}
	if stats.Rejected != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", stats.Rejected)
	}
}

func TestLeaseThenReclaimExpiredStay(t *testing.T) {
	ledger := newPetLedger(t)
	recruitPet(t, ledger, "pet-1", "alice", "ember-fox")
	recruitPet(t, ledger, "pet-2", "alice", "moss-owl")
	leased := leasePet(t, ledger, "pet-1", "keeper-1", 0)
	if leased.State != impl.PetLeased || leased.KeeperID != "keeper-1" || leased.LeaseUntil != 2 {
		t.Fatalf("Lease = %+v, want a lease to keeper-1 until day 2", leased)
	}
	if leased.CageID != "" {
		t.Fatalf("Lease = %+v, want no cage on a lease", leased)
	}
	if _, err := ledger.Lease("pet-1", "keeper-2", 0); !errors.Is(err, impl.ErrPetState) {
		t.Fatalf("second Lease of a leased pet = %v, want ErrPetState", err)
	}
	returned, err := ledger.ReturnLease("pet-1", 1)
	if err != nil {
		t.Fatalf("ReturnLease: %v", err)
	}
	if returned.State != impl.PetKept || returned.KeeperID != "" || returned.LeaseUntil != 0 {
		t.Fatalf("ReturnLease = %+v, want the pet back with its owner", returned)
	}
	leasePet(t, ledger, "pet-2", "keeper-2", 0)
	if err := ledger.AdvanceDay(1); err != nil {
		t.Fatalf("AdvanceDay(1): %v", err)
	}
	report, err := ledger.Reclaim(1)
	if err != nil {
		t.Fatalf("Reclaim(1): %v", err)
	}
	if report.Examined != 1 || report.Reclaimed != 0 || report.Retained != 1 {
		t.Fatalf("Reclaim(1) = %+v, want one inspected and retained lease", report)
	}
	if report.BudgetLeft != 3 {
		t.Fatalf("Reclaim(1).BudgetLeft = %d, want 3", report.BudgetLeft)
	}
	report, err = ledger.Reclaim(2)
	if err != nil {
		t.Fatalf("Reclaim(2): %v", err)
	}
	if report.Examined != 1 || report.Reclaimed != 1 || report.Retained != 0 {
		t.Fatalf("Reclaim(2) = %+v, want one reclaimed lease", report)
	}
	stored, ok := ledger.Pet("pet-2")
	if !ok || stored.State != impl.PetKept || stored.KeeperID != "" || stored.LeaseUntil != 0 {
		t.Fatalf("Pet(pet-2) after Reclaim = %+v/%v, want the pet back with its owner", stored, ok)
	}
	stats := ledger.Stats()
	if stats.LeasesStarted != 2 || stats.LeasesReturned != 1 || stats.LeasesExpired != 1 {
		t.Fatalf("Stats() = %+v, want two leases with one returned and one expired", stats)
	}
	if stats.Live != 2 || stats.Kept != 2 || stats.Leased != 0 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want two kept pets and one rejection", stats)
	}
}

func TestRecruitRejectsInvalidRequest(t *testing.T) {
	cfg := testBondConfig()
	cfg.MaxPets = 2
	ledger := impl.NewPetBondLedger(cfg)
	cases := []impl.PetRequest{
		{PetID: "", OwnerID: "alice", Species: "ember-fox"},
		{PetID: "pet-1", OwnerID: "", Species: "ember-fox"},
		{PetID: "pet-1", OwnerID: "alice", Species: ""},
	}
	for i, req := range cases {
		if _, err := ledger.Recruit(req); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Recruit(invalid %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	recruitPet(t, ledger, "pet-1", "alice", "ember-fox")
	recruitPet(t, ledger, "pet-2", "alice", "moss-owl")
	if _, err := ledger.Recruit(impl.PetRequest{PetID: "pet-1", OwnerID: "bob", Species: "dune-moth"}); !errors.Is(err, impl.ErrPetExists) {
		t.Fatalf("duplicate Recruit = %v, want ErrPetExists", err)
	}
	if _, err := ledger.Recruit(impl.PetRequest{PetID: "pet-3", OwnerID: "alice", Species: "dune-moth"}); !errors.Is(err, impl.ErrPetLimit) {
		t.Fatalf("Recruit past the pet headroom = %v, want ErrPetLimit", err)
	}
	stats := ledger.Stats()
	if stats.Live != 2 || stats.Recruited != 2 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want two recruits and five rejections", stats)
	}
	if got := ledger.Bonds("alice"); len(got) != 2 {
		t.Fatalf("Bonds(alice) has %d pets, want 2", len(got))
	}
}

func TestBoardRejectsUnknownAndOccupiedCage(t *testing.T) {
	ledger := newPetLedger(t)
	recruitPet(t, ledger, "pet-1", "alice", "ember-fox")
	recruitPet(t, ledger, "pet-2", "alice", "moss-owl")
	recruitPet(t, ledger, "pet-3", "alice", "dune-moth")
	if _, err := ledger.Board("pet-1", "cage-9", 0); !errors.Is(err, impl.ErrCageMissing) {
		t.Fatalf("Board into an unknown cage = %v, want ErrCageMissing", err)
	}
	openCage(t, ledger, "cage-1", "alice")
	openCage(t, ledger, "cage-2", "bob")
	if _, err := ledger.Board("pet-9", "cage-1", 0); !errors.Is(err, impl.ErrPetMissing) {
		t.Fatalf("Board of an unknown pet = %v, want ErrPetMissing", err)
	}
	if _, err := ledger.Board("pet-1", "cage-2", 0); !errors.Is(err, impl.ErrCageState) {
		t.Fatalf("Board into another owner's cage = %v, want ErrCageState", err)
	}
	boardPet(t, ledger, "pet-1", "cage-1", 0)
	if _, err := ledger.Board("pet-2", "cage-1", 0); !errors.Is(err, impl.ErrCageFull) {
		t.Fatalf("Board into an occupied cage = %v, want ErrCageFull", err)
	}
	leasePet(t, ledger, "pet-3", "keeper-1", 0)
	openCage(t, ledger, "cage-3", "alice")
	if _, err := ledger.Board("pet-3", "cage-3", 0); !errors.Is(err, impl.ErrPetState) {
		t.Fatalf("Board of a leased pet = %v, want ErrPetState", err)
	}
	stats := ledger.Stats()
	if stats.Live != 3 || stats.Boarded != 1 || stats.Leased != 1 || stats.Cages != 3 {
		t.Fatalf("Stats() = %+v, want three pets and three cages", stats)
	}
	if stats.Rejected != 5 {
		t.Fatalf("Stats().Rejected = %d, want 5", stats.Rejected)
	}
}

func TestLeaseRejectsInvalidKeeper(t *testing.T) {
	ledger := newPetLedger(t)
	recruitPet(t, ledger, "pet-1", "alice", "ember-fox")
	if _, err := ledger.Lease("pet-1", "", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Lease with an empty keeper = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Lease("pet-1", "alice", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Lease to the owner = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Lease("pet-9", "keeper-1", 0); !errors.Is(err, impl.ErrPetMissing) {
		t.Fatalf("Lease of an unknown pet = %v, want ErrPetMissing", err)
	}
	openCage(t, ledger, "cage-1", "alice")
	boardPet(t, ledger, "pet-1", "cage-1", 0)
	if _, err := ledger.Lease("pet-1", "keeper-1", 0); !errors.Is(err, impl.ErrPetState) {
		t.Fatalf("Lease of a boarded pet = %v, want ErrPetState", err)
	}
	if err := ledger.Unboard("pet-1"); err != nil {
		t.Fatalf("Unboard: %v", err)
	}
	if err := ledger.Release("pet-1"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if _, err := ledger.Lease("pet-1", "keeper-1", 0); !errors.Is(err, impl.ErrPetState) {
		t.Fatalf("Lease of a released pet = %v, want ErrPetState", err)
	}
	stats := ledger.Stats()
	if stats.Released != 1 || stats.Live != 0 || stats.Leased != 0 {
		t.Fatalf("Stats() = %+v, want one released pet and no live pets", stats)
	}
	if stats.Rejected != 5 {
		t.Fatalf("Stats().Rejected = %d, want 5", stats.Rejected)
	}
}

func TestFeedStopsAtDailyBudget(t *testing.T) {
	cfg := testBondConfig()
	cfg.DailyFeed = 5
	ledger := impl.NewPetBondLedger(cfg)
	recruitPet(t, ledger, "pet-1", "alice", "ember-fox")
	feedPet(t, ledger, "pet-1", 3)
	if _, err := ledger.Feed("pet-1", 3); !errors.Is(err, impl.ErrFeedBudget) {
		t.Fatalf("Feed past the daily budget = %v, want ErrFeedBudget", err)
	}
	stored, ok := ledger.Pet("pet-1")
	if !ok || stored.Bond != 3 {
		t.Fatalf("Pet(pet-1) after a rejected feed = %+v/%v, want three bond points", stored, ok)
	}
	if err := ledger.AdvanceDay(1); err != nil {
		t.Fatalf("AdvanceDay(1): %v", err)
	}
	feedPet(t, ledger, "pet-1", 5)
	if _, err := ledger.Feed("pet-1", 1); !errors.Is(err, impl.ErrFeedBudget) {
		t.Fatalf("Feed past the refreshed budget = %v, want ErrFeedBudget", err)
	}
	if err := ledger.AdvanceDay(0); !errors.Is(err, impl.ErrDayBackwards) {
		t.Fatalf("AdvanceDay(0) = %v, want ErrDayBackwards", err)
	}
	if got := ledger.Day(); got != 1 {
		t.Fatalf("Day() = %d, want 1", got)
	}
	if got := ledger.OwnerBond("alice"); got != 8 {
		t.Fatalf("OwnerBond(alice) = %d, want 8", got)
	}
	stats := ledger.Stats()
	if stats.Fed != 8 || stats.BondTotal != 8 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want eight fed points and two rejections", stats)
	}
}

func TestCompactDropsTerminalRecords(t *testing.T) {
	cfg := testBondConfig()
	cfg.MaxPets = 10
	cfg.MaxCages = 4
	ledger := impl.NewPetBondLedger(cfg)
	recruitPet(t, ledger, "pet-1", "alice", "ember-fox")
	recruitPet(t, ledger, "pet-2", "alice", "moss-owl")
	recruitPet(t, ledger, "pet-3", "alice", "dune-moth")
	openCage(t, ledger, "cage-1", "alice")
	openCage(t, ledger, "cage-2", "alice")
	if err := ledger.Release("pet-2"); err != nil {
		t.Fatalf("Release(pet-2): %v", err)
	}
	if err := ledger.Release("pet-3"); err != nil {
		t.Fatalf("Release(pet-3): %v", err)
	}
	boardPet(t, ledger, "pet-1", "cage-1", 0)
	if err := ledger.CloseCage("cage-2"); err != nil {
		t.Fatalf("CloseCage(cage-2): %v", err)
	}
	report, err := ledger.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.PetsBefore != 3 || report.PetsAfter != 1 || report.PetsDropped != 2 {
		t.Fatalf("Compact = %+v, want two released pets dropped of three", report)
	}
	if report.CagesBefore != 2 || report.CagesAfter != 1 || report.CagesDropped != 1 {
		t.Fatalf("Compact = %+v, want one closed cage dropped of two", report)
	}
	if report.Generation != 1 {
		t.Fatalf("Compact.Generation = %d, want 1", report.Generation)
	}
	if _, ok := ledger.Pet("pet-2"); ok {
		t.Fatal("Pet(pet-2) still reports a released record after compaction")
	}
	if _, ok := ledger.Pet("pet-3"); ok {
		t.Fatal("Pet(pet-3) still reports a released record after compaction")
	}
	stored, ok := ledger.Pet("pet-1")
	if !ok || stored.State != impl.PetBoarded || stored.CageID != "cage-1" {
		t.Fatalf("Pet(pet-1) after compaction = %+v/%v, want the boarded pet preserved", stored, ok)
	}
	if _, ok := ledger.Cage("cage-2"); ok {
		t.Fatal("Cage(cage-2) still reports a closed cage after compaction")
	}
	kept, ok := ledger.Cage("cage-1")
	if !ok || kept.State != impl.CageOccupied || kept.PetID != "pet-1" {
		t.Fatalf("Cage(cage-1) after compaction = %+v/%v, want the occupied cage preserved", kept, ok)
	}
	if got := ledger.Cages(); len(got) != 1 {
		t.Fatalf("Cages() has %d records, want 1", len(got))
	}
	stats := ledger.Stats()
	if stats.Live != 1 || stats.Boarded != 1 || stats.Released != 2 || stats.Cages != 1 {
		t.Fatalf("Stats() = %+v, want one boarded pet and one cage", stats)
	}
}

func TestCheckpointRestoresLedger(t *testing.T) {
	ledger := newPetLedger(t)
	recruitPet(t, ledger, "pet-1", "alice", "ember-fox")
	feedPet(t, ledger, "pet-1", 4)
	promotePet(t, ledger, "pet-1")
	promotePet(t, ledger, "pet-1")
	openCage(t, ledger, "cage-1", "alice")
	boardPet(t, ledger, "pet-1", "cage-1", 0)
	recruitPet(t, ledger, "pet-2", "alice", "moss-owl")
	leasePet(t, ledger, "pet-2", "keeper-1", 0)
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPetBondLedger(impl.BondConfig{
		MaxPets:       4,
		MaxCages:      2,
		DailyFeed:     9,
		ReclaimBudget: 1,
		MaxTier:       1,
		TierStep:      9,
		LeaseDays:     9,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != testBondConfig() {
		t.Fatalf("Config() after restore = %+v, want the checkpointed bounds", got)
	}
	if got := fresh.Day(); got != 0 {
		t.Fatalf("Day() after restore = %d, want 0", got)
	}
	if got := fresh.Generation(); got != 1 {
		t.Fatalf("Generation() after restore = %d, want 1", got)
	}
	stored, ok := fresh.Pet("pet-1")
	if !ok || stored.Bond != 4 || stored.Tier != 2 || stored.State != impl.PetBoarded || stored.CageID != "cage-1" || stored.LeaseUntil != 2 {
		t.Fatalf("Pet(pet-1) after restore = %+v/%v, want the boarded, promoted pet", stored, ok)
	}
	leased, ok := fresh.Pet("pet-2")
	if !ok || leased.State != impl.PetLeased || leased.KeeperID != "keeper-1" || leased.LeaseUntil != 2 {
		t.Fatalf("Pet(pet-2) after restore = %+v/%v, want the live lease", leased, ok)
	}
	cage, ok := fresh.Cage("cage-1")
	if !ok || cage.State != impl.CageOccupied || cage.PetID != "pet-1" {
		t.Fatalf("Cage(cage-1) after restore = %+v/%v, want the occupied cage", cage, ok)
	}
	if got := fresh.OwnerBond("alice"); got != 4 {
		t.Fatalf("OwnerBond(alice) after restore = %d, want 4", got)
	}
	stats := fresh.Stats()
	if stats.Live != 2 || stats.Boarded != 1 || stats.Leased != 1 || stats.BondTotal != 4 || stats.Cages != 1 {
		t.Fatalf("Stats() after restore = %+v, want one boarded and one leased pet", stats)
	}
	continued := feedPet(t, fresh, "pet-1", 1)
	if continued.Bond != 5 || continued.Tier != 2 {
		t.Fatalf("Feed after restore = %+v, want the bond ledger to continue", continued)
	}
}

func TestParallelFeedsForSeparatePets(t *testing.T) {
	cfg := testBondConfig()
	cfg.DailyFeed = 64
	ledger := impl.NewPetBondLedger(cfg)
	const pets = 6
	for i := 0; i < pets; i++ {
		recruitPet(t, ledger, fmt.Sprintf("pet-%d", i), fmt.Sprintf("owner-%d", i), "ember-fox")
	}
	var wg sync.WaitGroup
	results := make(chan impl.Pet, pets)
	failures := make(chan error, pets)
	for i := 0; i < pets; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			pet, err := ledger.Feed(fmt.Sprintf("pet-%d", index), 1)
			if err != nil {
				failures <- err
				return
			}
			results <- pet
		}(i)
	}
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Fatalf("Feed: %v", err)
	}
	seen := make(map[string]bool)
	for pet := range results {
		if pet.State != impl.PetKept || pet.Bond != 1 {
			t.Fatalf("parallel feed = %+v, want one kept pet with one bond point", pet)
		}
		if seen[pet.PetID] {
			t.Fatalf("duplicate pet identifier %s", pet.PetID)
		}
		seen[pet.PetID] = true
	}
	if len(seen) != pets {
		t.Fatalf("collected %d pets, want %d", len(seen), pets)
	}
	if got := ledger.OwnerBond("owner-0"); got != 1 {
		t.Fatalf("OwnerBond(owner-0) = %d, want 1", got)
	}
	stats := ledger.Stats()
	if stats.Live != pets || stats.Kept != pets || stats.Fed != pets || stats.BondTotal != pets {
		t.Fatalf("Stats() = %+v, want %d fed pets", stats, pets)
	}
	if stats.Rejected != 0 {
		t.Fatalf("Stats().Rejected = %d, want 0", stats.Rejected)
	}
}
