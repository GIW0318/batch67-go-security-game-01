package task

import (
	"errors"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-sys-21"
)

func testConfig(maxSlots, maxCQEs int) impl.GateConfig {
	return impl.GateConfig{MaxSlots: maxSlots, MaxCQEs: maxCQEs, MaxBatch: 64}
}

func newGate(maxSlots, maxCQEs int) *impl.FixedFileGate {
	return impl.NewFixedFileGate(testConfig(maxSlots, maxCQEs))
}

func credential(id string, generation uint64) impl.Credential {
	return impl.Credential{PersonalityID: id, Generation: generation, Token: id + "-token"}
}

func mustBindPersonality(t *testing.T, g *impl.FixedFileGate, id string, generation uint64) impl.Personality {
	t.Helper()
	p, err := g.BindPersonality(impl.PersonalitySpec{
		ID:                   id,
		CredentialGeneration: generation,
		Token:                id + "-token",
	})
	if err != nil {
		t.Fatalf("BindPersonality(%q, %d) failed: %v", id, generation, err)
	}
	return p
}

func mustRegisterSlot(t *testing.T, g *impl.FixedFileGate, slot, fd int, fdEpoch uint64, personality string, generation uint64) impl.FixedFile {
	t.Helper()
	file, err := g.RegisterSlot(impl.RegisterRequest{
		Slot:       slot,
		FD:         fd,
		FDEpoch:    fdEpoch,
		Credential: credential(personality, generation),
	})
	if err != nil {
		t.Fatalf("RegisterSlot(slot=%d, fd=%d, epoch=%d) failed: %v", slot, fd, fdEpoch, err)
	}
	return file
}

func mustUpdateSlot(t *testing.T, g *impl.FixedFileGate, slot int, slotGeneration uint64, fd int, fdEpoch uint64, personality string, generation uint64) impl.FixedFile {
	t.Helper()
	file, err := g.UpdateSlot(impl.UpdateRequest{
		Slot:           slot,
		SlotGeneration: slotGeneration,
		FD:             fd,
		FDEpoch:        fdEpoch,
		Credential:     credential(personality, generation),
	})
	if err != nil {
		t.Fatalf("UpdateSlot(slot=%d, generation=%d, fd=%d, epoch=%d) failed: %v", slot, slotGeneration, fd, fdEpoch, err)
	}
	return file
}

func mustUnregisterSlot(t *testing.T, g *impl.FixedFileGate, slot int, slotGeneration uint64, personality string, generation uint64) impl.FixedFile {
	t.Helper()
	file, err := g.UnregisterSlot(impl.UnregisterRequest{
		Slot:           slot,
		SlotGeneration: slotGeneration,
		Credential:     credential(personality, generation),
	})
	if err != nil {
		t.Fatalf("UnregisterSlot(slot=%d, generation=%d) failed: %v", slot, slotGeneration, err)
	}
	return file
}

func mustLookupSlot(t *testing.T, g *impl.FixedFileGate, slot int, slotGeneration, fdEpoch uint64) impl.FixedFile {
	t.Helper()
	file, err := g.LookupSlot(slot, slotGeneration, fdEpoch)
	if err != nil {
		t.Fatalf("LookupSlot(slot=%d, generation=%d, epoch=%d) failed: %v", slot, slotGeneration, fdEpoch, err)
	}
	return file
}

func mustDrainCQEs(t *testing.T, g *impl.FixedFileGate, max int) []impl.CQE {
	t.Helper()
	cqes, err := g.DrainCQEs(max)
	if err != nil {
		t.Fatalf("DrainCQEs(%d) failed: %v", max, err)
	}
	return cqes
}

func mustSnapshot(t *testing.T, g *impl.FixedFileGate) []byte {
	t.Helper()
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot() failed: %v", err)
	}
	return data
}

func TestBindPersonalityRegistersActiveCredential(t *testing.T) {
	g := newGate(8, 64)
	p := mustBindPersonality(t, g, "alice", 1)
	if p.ID != "alice" || p.CredentialGeneration != 1 || !p.Active || p.Slots != 0 {
		t.Fatalf("personality = %+v, want alice generation 1 active with no slots", p)
	}
	if got := g.Stats().Personalities; got != 1 {
		t.Fatalf("Stats().Personalities = %d, want 1", got)
	}
	if _, err := g.BindPersonality(impl.PersonalitySpec{ID: "alice", CredentialGeneration: 2, Token: "alice-token"}); !errors.Is(err, impl.ErrPersonalityBusy) {
		t.Fatalf("duplicate BindPersonality error = %v, want ErrPersonalityBusy", err)
	}
	if _, err := g.BindPersonality(impl.PersonalitySpec{}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty BindPersonality error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.BindPersonality(impl.PersonalitySpec{ID: "bob", Token: "bob-token"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero generation BindPersonality error = %v, want ErrInvalidRequest", err)
	}
}

func TestPersonalityRevocationAdvancesGeneration(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	if err := g.RevokePersonality("alice", 2); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("revoke with future generation error = %v, want ErrStaleGeneration", err)
	}
	if err := g.RevokePersonality("alice", 1); err != nil {
		t.Fatalf("RevokePersonality(alice, 1) failed: %v", err)
	}
	if _, err := g.BindPersonality(impl.PersonalitySpec{ID: "alice", CredentialGeneration: 1, Token: "alice-token"}); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("re-bind with same generation error = %v, want ErrStaleGeneration", err)
	}
	p := mustBindPersonality(t, g, "alice", 2)
	if !p.Active || p.CredentialGeneration != 2 {
		t.Fatalf("re-bound personality = %+v, want active generation 2", p)
	}
	if _, err := g.RegisterSlot(impl.RegisterRequest{Slot: 0, FD: 10, FDEpoch: 100, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrCredentialMismatch) {
		t.Fatalf("register with revoked generation error = %v, want ErrCredentialMismatch", err)
	}
	file := mustRegisterSlot(t, g, 0, 10, 100, "alice", 2)
	if file.PersonalityID != "alice" || file.SlotGeneration != 1 {
		t.Fatalf("registered file = %+v, want alice generation 1", file)
	}
}

func TestRegisterSlotCreatesFirstGeneration(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	file := mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	if file.Slot != 0 || file.FD != 10 || file.FDEpoch != 100 || file.SlotGeneration != 1 || file.PersonalityID != "alice" || !file.Active {
		t.Fatalf("registered file = %+v, want slot 0 fd 10 epoch 100 generation 1 active", file)
	}
	stats := g.Stats()
	if stats.TableEpoch != 1 || stats.Registered != 1 || stats.Updated != 0 || stats.Unregistered != 0 {
		t.Fatalf("Stats() = %+v, want table epoch 1 with one registration", stats)
	}
	if stats.ActiveSlots != 1 || stats.CQEPending != 1 || stats.CQEEmitted != 0 {
		t.Fatalf("Stats() = %+v, want one active slot and one pending CQE", stats)
	}
	if got := g.PendingCQEs(); got != 1 {
		t.Fatalf("PendingCQEs() = %d, want 1", got)
	}
	cqes := mustDrainCQEs(t, g, 1)
	if len(cqes) != 1 {
		t.Fatalf("drained %d CQEs, want 1", len(cqes))
	}
	if cqes[0].Seq != 1 || cqes[0].Slot != 0 || cqes[0].SlotGeneration != 1 || cqes[0].FDEpoch != 100 {
		t.Fatalf("CQE = %+v, want seq 1 slot 0 generation 1 epoch 100", cqes[0])
	}
	if cqes[0].Op != impl.OpRegister || cqes[0].Result != impl.CQEResultOK || cqes[0].Code != "" {
		t.Fatalf("CQE = %+v, want successful register event", cqes[0])
	}
	if got := g.Stats().CQEEmitted; got != 1 {
		t.Fatalf("Stats().CQEEmitted = %d, want 1", got)
	}
	if got := g.PendingCQEs(); got != 0 {
		t.Fatalf("PendingCQEs() after drain = %d, want 0", got)
	}
}

func TestRegisterSlotRejectsDuplicateActiveSlot(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	first := mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	if _, err := g.RegisterSlot(impl.RegisterRequest{Slot: 0, FD: 11, FDEpoch: 101, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrSlotBusy) {
		t.Fatalf("duplicate RegisterSlot error = %v, want ErrSlotBusy", err)
	}
	stats := g.Stats()
	if stats.TableEpoch != 1 || stats.Registered != 1 || stats.ActiveSlots != 1 || stats.CQEPending != 1 {
		t.Fatalf("Stats() after rejected duplicate = %+v, want unchanged table state", stats)
	}
	if stats.Rejected != 1 {
		t.Fatalf("Stats().Rejected = %d, want 1", stats.Rejected)
	}
	looked := mustLookupSlot(t, g, 0, 1, 100)
	if looked.FD != first.FD || looked.FDEpoch != first.FDEpoch {
		t.Fatalf("lookup after rejected duplicate = %+v, want original binding %+v", looked, first)
	}
}

func TestRegisterSlotValidatesSlotAndFD(t *testing.T) {
	g := newGate(4, 64)
	mustBindPersonality(t, g, "alice", 1)
	cases := []struct {
		name string
		req  impl.RegisterRequest
		want error
	}{
		{"negative slot", impl.RegisterRequest{Slot: -1, FD: 10, FDEpoch: 1, Credential: credential("alice", 1)}, impl.ErrInvalidSlot},
		{"slot at budget", impl.RegisterRequest{Slot: 4, FD: 10, FDEpoch: 1, Credential: credential("alice", 1)}, impl.ErrSlotBudget},
		{"zero fd", impl.RegisterRequest{Slot: 0, FD: 0, FDEpoch: 1, Credential: credential("alice", 1)}, impl.ErrInvalidRequest},
		{"negative fd", impl.RegisterRequest{Slot: 0, FD: -1, FDEpoch: 1, Credential: credential("alice", 1)}, impl.ErrInvalidRequest},
		{"zero fd epoch", impl.RegisterRequest{Slot: 0, FD: 10, FDEpoch: 0, Credential: credential("alice", 1)}, impl.ErrInvalidRequest},
	}
	for _, tc := range cases {
		if _, err := g.RegisterSlot(tc.req); !errors.Is(err, tc.want) {
			t.Fatalf("%s error = %v, want %v", tc.name, err, tc.want)
		}
	}
	if g.TableEpoch() != 0 || len(g.Slots()) != 0 || g.PendingCQEs() != 0 {
		t.Fatalf("invalid registrations changed table: epoch=%d slots=%d pending=%d", g.TableEpoch(), len(g.Slots()), g.PendingCQEs())
	}
}

func TestRegisterSlotRequiresActivePersonality(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	if _, err := g.RegisterSlot(impl.RegisterRequest{Slot: 0, FD: 10, FDEpoch: 100, Credential: credential("bob", 1)}); !errors.Is(err, impl.ErrPersonalityNotFound) {
		t.Fatalf("unknown personality error = %v, want ErrPersonalityNotFound", err)
	}
	if _, err := g.RegisterSlot(impl.RegisterRequest{Slot: 0, FD: 10, FDEpoch: 100, Credential: credential("alice", 2)}); !errors.Is(err, impl.ErrCredentialMismatch) {
		t.Fatalf("future credential generation error = %v, want ErrCredentialMismatch", err)
	}
	badToken := credential("alice", 1)
	badToken.Token = "wrong-token"
	if _, err := g.RegisterSlot(impl.RegisterRequest{Slot: 0, FD: 10, FDEpoch: 100, Credential: badToken}); !errors.Is(err, impl.ErrCredentialMismatch) {
		t.Fatalf("wrong token error = %v, want ErrCredentialMismatch", err)
	}
	if err := g.RevokePersonality("alice", 1); err != nil {
		t.Fatalf("RevokePersonality(alice, 1) failed: %v", err)
	}
	if _, err := g.RegisterSlot(impl.RegisterRequest{Slot: 0, FD: 10, FDEpoch: 100, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrPersonalityRevoked) {
		t.Fatalf("revoked personality error = %v, want ErrPersonalityRevoked", err)
	}
	mustBindPersonality(t, g, "alice", 2)
	file := mustRegisterSlot(t, g, 0, 10, 100, "alice", 2)
	if file.SlotGeneration != 1 {
		t.Fatalf("registration after rebind generation = %d, want 1", file.SlotGeneration)
	}
}

func TestRegisterSlotFDEpochMustAdvanceOnReuse(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	first := mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	mustUnregisterSlot(t, g, 0, first.SlotGeneration, "alice", 1)
	if _, err := g.RegisterSlot(impl.RegisterRequest{Slot: 0, FD: 10, FDEpoch: 100, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrFDEpochMismatch) {
		t.Fatalf("reuse with equal fd epoch error = %v, want ErrFDEpochMismatch", err)
	}
	second := mustRegisterSlot(t, g, 0, 10, 101, "alice", 1)
	if second.SlotGeneration != 2 || second.FDEpoch != 101 {
		t.Fatalf("reused slot = %+v, want generation 2 epoch 101", second)
	}
	if got := g.TableEpoch(); got != 3 {
		t.Fatalf("TableEpoch() = %d, want 3 after register, unregister and reuse", got)
	}
}

func TestLookupSlotRequiresBothGenerations(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	mustRegisterSlot(t, g, 3, 30, 300, "alice", 1)
	file := mustLookupSlot(t, g, 3, 1, 300)
	if file.FD != 30 || file.PersonalityID != "alice" {
		t.Fatalf("lookup = %+v, want fd 30 bound to alice", file)
	}
	if _, err := g.LookupSlot(3, 0, 300); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale slot generation lookup error = %v, want ErrStaleGeneration", err)
	}
	if _, err := g.LookupSlot(3, 1, 299); !errors.Is(err, impl.ErrFDEpochMismatch) {
		t.Fatalf("stale fd epoch lookup error = %v, want ErrFDEpochMismatch", err)
	}
	if _, err := g.LookupSlot(4, 1, 300); !errors.Is(err, impl.ErrSlotNotFound) {
		t.Fatalf("unknown slot lookup error = %v, want ErrSlotNotFound", err)
	}
}

func TestOldSlotGenerationCannotHitNewFDEpoch(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	first := mustRegisterSlot(t, g, 1, 10, 100, "alice", 1)
	mustUnregisterSlot(t, g, 1, first.SlotGeneration, "alice", 1)
	second := mustRegisterSlot(t, g, 1, 11, 101, "alice", 1)
	if _, err := g.LookupSlot(1, first.SlotGeneration, second.FDEpoch); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("old slot generation lookup error = %v, want ErrStaleGeneration", err)
	}
	if _, err := g.LookupSlot(1, second.SlotGeneration, first.FDEpoch); !errors.Is(err, impl.ErrFDEpochMismatch) {
		t.Fatalf("old fd epoch lookup error = %v, want ErrFDEpochMismatch", err)
	}
	file := mustLookupSlot(t, g, 1, second.SlotGeneration, second.FDEpoch)
	if file.FD != 11 || file.SlotGeneration != 2 {
		t.Fatalf("current lookup = %+v, want fd 11 generation 2", file)
	}
}

func TestUpdateSlotAdvancesSlotAndFDEpoch(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	first := mustRegisterSlot(t, g, 2, 20, 200, "alice", 1)
	second := mustUpdateSlot(t, g, 2, first.SlotGeneration, 21, 201, "alice", 1)
	if second.SlotGeneration != 2 || second.FD != 21 || second.FDEpoch != 201 {
		t.Fatalf("updated file = %+v, want generation 2 fd 21 epoch 201", second)
	}
	stats := g.Stats()
	if stats.TableEpoch != 2 || stats.Registered != 1 || stats.Updated != 1 || stats.CQEPending != 2 {
		t.Fatalf("Stats() = %+v, want table epoch 2 with two pending CQEs", stats)
	}
	if _, err := g.UpdateSlot(impl.UpdateRequest{Slot: 2, SlotGeneration: 1, FD: 22, FDEpoch: 202, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale update generation error = %v, want ErrStaleGeneration", err)
	}
	if _, err := g.UpdateSlot(impl.UpdateRequest{Slot: 2, SlotGeneration: 2, FD: 22, FDEpoch: 201, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrFDEpochMismatch) {
		t.Fatalf("non-advancing fd epoch error = %v, want ErrFDEpochMismatch", err)
	}
	third := mustUpdateSlot(t, g, 2, 2, 22, 202, "alice", 1)
	if third.SlotGeneration != 3 || third.FDEpoch != 202 {
		t.Fatalf("third update = %+v, want generation 3 epoch 202", third)
	}
}

func TestUpdateSlotRequiresMatchingCredential(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	mustBindPersonality(t, g, "bob", 1)
	first := mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	if _, err := g.UpdateSlot(impl.UpdateRequest{Slot: 0, SlotGeneration: 1, FD: 11, FDEpoch: 101, Credential: credential("bob", 1)}); !errors.Is(err, impl.ErrCredentialMismatch) {
		t.Fatalf("update with another personality error = %v, want ErrCredentialMismatch", err)
	}
	badToken := credential("alice", 1)
	badToken.Token = "bad-token"
	if _, err := g.UpdateSlot(impl.UpdateRequest{Slot: 0, SlotGeneration: 1, FD: 11, FDEpoch: 101, Credential: badToken}); !errors.Is(err, impl.ErrCredentialMismatch) {
		t.Fatalf("update with wrong token error = %v, want ErrCredentialMismatch", err)
	}
	second := mustUpdateSlot(t, g, 0, first.SlotGeneration, 11, 101, "alice", 1)
	if second.PersonalityID != "alice" {
		t.Fatalf("updated personality = %q, want alice", second.PersonalityID)
	}
	if err := g.RevokePersonality("alice", 1); err != nil {
		t.Fatalf("RevokePersonality(alice, 1) failed: %v", err)
	}
	if _, err := g.UpdateSlot(impl.UpdateRequest{Slot: 0, SlotGeneration: second.SlotGeneration, FD: 12, FDEpoch: 102, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrPersonalityRevoked) {
		t.Fatalf("update with revoked personality error = %v, want ErrPersonalityRevoked", err)
	}
	mustBindPersonality(t, g, "alice", 2)
	third := mustUpdateSlot(t, g, 0, second.SlotGeneration, 12, 102, "alice", 2)
	if third.PersonalityID != "alice" || third.SlotGeneration != 3 {
		t.Fatalf("updated file = %+v, want alice generation 3", third)
	}
	stats := g.Stats()
	if stats.TableEpoch != 3 || stats.Updated != 2 {
		t.Fatalf("Stats() = %+v, want table epoch 3 with two updates", stats)
	}
}

func TestUpdateSlotRejectsUnknownOrInactiveSlot(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	if _, err := g.UpdateSlot(impl.UpdateRequest{Slot: 0, SlotGeneration: 1, FD: 10, FDEpoch: 100, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrSlotNotFound) {
		t.Fatalf("update unknown slot error = %v, want ErrSlotNotFound", err)
	}
	first := mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	mustUnregisterSlot(t, g, 0, first.SlotGeneration, "alice", 1)
	if _, err := g.UpdateSlot(impl.UpdateRequest{Slot: 0, SlotGeneration: first.SlotGeneration, FD: 11, FDEpoch: 101, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrSlotNotFound) {
		t.Fatalf("update inactive slot error = %v, want ErrSlotNotFound", err)
	}
	if got := g.Stats().Updated; got != 0 {
		t.Fatalf("Stats().Updated = %d, want 0", got)
	}
}

func TestUnregisterSlotValidatesGenerationAndCredential(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	mustBindPersonality(t, g, "bob", 1)
	first := mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	if _, err := g.UnregisterSlot(impl.UnregisterRequest{Slot: 0, SlotGeneration: 2, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("unregister stale generation error = %v, want ErrStaleGeneration", err)
	}
	if _, err := g.UnregisterSlot(impl.UnregisterRequest{Slot: 0, SlotGeneration: first.SlotGeneration, Credential: credential("bob", 1)}); !errors.Is(err, impl.ErrCredentialMismatch) {
		t.Fatalf("unregister wrong credential error = %v, want ErrCredentialMismatch", err)
	}
	released := mustUnregisterSlot(t, g, 0, first.SlotGeneration, "alice", 1)
	if released.Active || released.SlotGeneration != 1 {
		t.Fatalf("released file = %+v, want inactive generation 1", released)
	}
	if _, err := g.LookupSlot(0, 1, 100); !errors.Is(err, impl.ErrSlotNotFound) {
		t.Fatalf("lookup after release error = %v, want ErrSlotNotFound", err)
	}
	if _, err := g.UnregisterSlot(impl.UnregisterRequest{Slot: 0, SlotGeneration: 1, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrSlotNotFound) {
		t.Fatalf("second unregister error = %v, want ErrSlotNotFound", err)
	}
}

func TestSlotBudgetAt1024(t *testing.T) {
	g := newGate(1024, 4096)
	mustBindPersonality(t, g, "alice", 1)
	for i := 0; i < 1024; i++ {
		mustRegisterSlot(t, g, i, 1000+i, uint64(i+1), "alice", 1)
	}
	if got := len(g.Slots()); got != 1024 {
		t.Fatalf("len(Slots()) = %d, want 1024", got)
	}
	if got := g.Stats().ActiveSlots; got != 1024 {
		t.Fatalf("Stats().ActiveSlots = %d, want 1024", got)
	}
	if _, err := g.RegisterSlot(impl.RegisterRequest{Slot: 1024, FD: 9999, FDEpoch: 9999, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrSlotBudget) {
		t.Fatalf("registration above slot ceiling error = %v, want ErrSlotBudget", err)
	}
	if got := g.TableEpoch(); got != 1024 {
		t.Fatalf("TableEpoch() = %d, want 1024", got)
	}
}

func TestConcurrentRegisterLinearizes64Ways(t *testing.T) {
	g := newGate(128, 4096)
	mustBindPersonality(t, g, "alice", 1)
	const workers = 64
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := g.RegisterSlot(impl.RegisterRequest{
				Slot:       i,
				FD:         100 + i,
				FDEpoch:    uint64(i + 1),
				Credential: credential("alice", 1),
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent RegisterSlot failed: %v", err)
		}
	}
	stats := g.Stats()
	if stats.TableEpoch != workers || stats.Registered != workers || stats.ActiveSlots != workers {
		t.Fatalf("Stats() = %+v, want %d registrations and table epoch %d", stats, workers, workers)
	}
	if stats.CQEPending != workers {
		t.Fatalf("Stats().CQEPending = %d, want %d", stats.CQEPending, workers)
	}
	slots := g.Slots()
	if len(slots) != workers {
		t.Fatalf("len(Slots()) = %d, want %d", len(slots), workers)
	}
	for _, file := range slots {
		if file.SlotGeneration != 1 {
			t.Fatalf("slot %d generation = %d, want 1", file.Slot, file.SlotGeneration)
		}
	}
}

func TestConcurrentUpdateLinearizes64Ways(t *testing.T) {
	g := newGate(128, 4096)
	mustBindPersonality(t, g, "alice", 1)
	const workers = 64
	for i := 0; i < workers; i++ {
		mustRegisterSlot(t, g, i, 100+i, 10, "alice", 1)
	}
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := g.UpdateSlot(impl.UpdateRequest{
				Slot:           i,
				SlotGeneration: 1,
				FD:             200 + i,
				FDEpoch:        11,
				Credential:     credential("alice", 1),
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent UpdateSlot failed: %v", err)
		}
	}
	stats := g.Stats()
	if stats.TableEpoch != 2*workers || stats.Registered != workers || stats.Updated != workers {
		t.Fatalf("Stats() = %+v, want %d registrations and %d updates", stats, workers, workers)
	}
	if stats.CQEPending != 2*workers {
		t.Fatalf("Stats().CQEPending = %d, want %d", stats.CQEPending, 2*workers)
	}
	for i := 0; i < workers; i++ {
		file := mustLookupSlot(t, g, i, 2, 11)
		if file.FD != 200+i {
			t.Fatalf("slot %d fd = %d, want %d", i, file.FD, 200+i)
		}
	}
}

func TestConcurrentUpdateSameSlotOnlyOneWins(t *testing.T) {
	g := newGate(8, 4096)
	mustBindPersonality(t, g, "alice", 1)
	mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	const workers = 64
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := g.UpdateSlot(impl.UpdateRequest{
				Slot:           0,
				SlotGeneration: 1,
				FD:             100 + i,
				FDEpoch:        101,
				Credential:     credential("alice", 1),
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	success, stale, other := 0, 0, 0
	for err := range errs {
		switch {
		case err == nil:
			success++
		case errors.Is(err, impl.ErrStaleGeneration):
			stale++
		default:
			other++
		}
	}
	if success != 1 || stale != workers-1 || other != 0 {
		t.Fatalf("concurrent same-slot updates: success=%d stale=%d other=%d, want 1/%d/0", success, stale, other, workers-1)
	}
	stats := g.Stats()
	if stats.TableEpoch != 2 || stats.Updated != 1 {
		t.Fatalf("Stats() = %+v, want table epoch 2 with one update", stats)
	}
	mustLookupSlot(t, g, 0, 2, 101)
}

func TestDrainCQEsPreservesLinearizationOrder(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	mustRegisterSlot(t, g, 2, 20, 200, "alice", 1)
	mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	mustUpdateSlot(t, g, 2, 1, 21, 201, "alice", 1)
	mustUnregisterSlot(t, g, 0, 1, "alice", 1)
	cqes := mustDrainCQEs(t, g, 10)
	if len(cqes) != 4 {
		t.Fatalf("drained %d CQEs, want 4", len(cqes))
	}
	wantOps := []string{impl.OpRegister, impl.OpRegister, impl.OpUpdate, impl.OpUnregister}
	wantSlots := []int{2, 0, 2, 0}
	wantGenerations := []uint64{1, 1, 2, 1}
	for i, cqe := range cqes {
		if cqe.Seq != uint64(i+1) {
			t.Fatalf("CQE %d seq = %d, want %d", i, cqe.Seq, i+1)
		}
		if cqe.Op != wantOps[i] || cqe.Slot != wantSlots[i] || cqe.SlotGeneration != wantGenerations[i] {
			t.Fatalf("CQE %d = %+v, want op %s slot %d generation %d", i, cqe, wantOps[i], wantSlots[i], wantGenerations[i])
		}
		if cqe.Result != impl.CQEResultOK {
			t.Fatalf("CQE %d result = %q, want %q", i, cqe.Result, impl.CQEResultOK)
		}
	}
	if cqes[2].FDEpoch != 201 || cqes[3].FDEpoch != 100 {
		t.Fatalf("CQE fd epochs = %d/%d, want 201/100", cqes[2].FDEpoch, cqes[3].FDEpoch)
	}
	if got := g.PendingCQEs(); got != 0 {
		t.Fatalf("PendingCQEs() = %d, want 0", got)
	}
	if extra := mustDrainCQEs(t, g, 10); len(extra) != 0 {
		t.Fatalf("second drain returned %d CQEs, want 0", len(extra))
	}
}

func TestDrainCQEsRespectsMaxBatch(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	mustRegisterSlot(t, g, 1, 11, 101, "alice", 1)
	mustRegisterSlot(t, g, 2, 12, 102, "alice", 1)
	first := mustDrainCQEs(t, g, 2)
	if len(first) != 2 || first[0].Seq != 1 || first[1].Seq != 2 {
		t.Fatalf("first drain = %+v, want seq 1 and 2", first)
	}
	if got := g.PendingCQEs(); got != 1 {
		t.Fatalf("PendingCQEs() = %d, want 1", got)
	}
	second := mustDrainCQEs(t, g, 1)
	if len(second) != 1 || second[0].Seq != 3 {
		t.Fatalf("second drain = %+v, want seq 3", second)
	}
	if _, err := g.DrainCQEs(0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("DrainCQEs(0) error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.DrainCQEs(-1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("DrainCQEs(-1) error = %v, want ErrInvalidRequest", err)
	}
}

func TestCQEQuotaAppliesBackpressure(t *testing.T) {
	g := newGate(8, 2)
	mustBindPersonality(t, g, "alice", 1)
	mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	mustRegisterSlot(t, g, 1, 11, 101, "alice", 1)
	if got := g.PendingCQEs(); got != 2 {
		t.Fatalf("PendingCQEs() = %d, want 2", got)
	}
	if _, err := g.RegisterSlot(impl.RegisterRequest{Slot: 2, FD: 12, FDEpoch: 102, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrCQEBackpressure) {
		t.Fatalf("registration at CQE quota error = %v, want ErrCQEBackpressure", err)
	}
	if got := len(g.Slots()); got != 2 {
		t.Fatalf("len(Slots()) = %d, want 2 after backpressure", got)
	}
	if got := g.PendingCQEs(); got != 2 {
		t.Fatalf("PendingCQEs() = %d, want 2 after backpressure", got)
	}
	if got := g.Stats().Rejected; got == 0 {
		t.Fatalf("Stats().Rejected = %d, want non-zero", got)
	}
	drained := mustDrainCQEs(t, g, 1)
	if len(drained) != 1 {
		t.Fatalf("drained %d CQEs, want 1", len(drained))
	}
	mustRegisterSlot(t, g, 2, 12, 102, "alice", 1)
	if got := g.PendingCQEs(); got != 2 {
		t.Fatalf("PendingCQEs() = %d, want 2 after retry", got)
	}
}

func TestTeardownEmitsFailureCQEsInRegistrationOrder(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	mustRegisterSlot(t, g, 3, 30, 300, "alice", 1)
	mustRegisterSlot(t, g, 1, 10, 100, "alice", 1)
	mustRegisterSlot(t, g, 2, 20, 200, "alice", 1)
	if initial := mustDrainCQEs(t, g, 10); len(initial) != 3 {
		t.Fatalf("initial drain returned %d CQEs, want 3", len(initial))
	}
	report, err := g.Teardown()
	if err != nil {
		t.Fatalf("Teardown() failed: %v", err)
	}
	if !report.Closed || report.Invalidated != 3 || report.Emitted != 3 {
		t.Fatalf("TeardownReport = %+v, want closed with 3 invalidated and 3 emitted", report)
	}
	if got := g.PendingCQEs(); got != 3 {
		t.Fatalf("PendingCQEs() after teardown = %d, want 3", got)
	}
	cqes := mustDrainCQEs(t, g, 10)
	if len(cqes) != 3 {
		t.Fatalf("teardown drain returned %d CQEs, want 3", len(cqes))
	}
	wantSlots := []int{3, 1, 2}
	for i, cqe := range cqes {
		if cqe.Seq != uint64(4+i) {
			t.Fatalf("teardown CQE %d seq = %d, want %d", i, cqe.Seq, 4+i)
		}
		if cqe.Slot != wantSlots[i] || cqe.SlotGeneration != 1 {
			t.Fatalf("teardown CQE %d = %+v, want slot %d generation 1", i, cqe, wantSlots[i])
		}
		if cqe.Op != impl.OpTeardown || cqe.Result != impl.CQEResultFailed || cqe.Code != impl.CQECodeRingClosed {
			t.Fatalf("teardown CQE %d = %+v, want failed teardown with ring closed code", i, cqe)
		}
	}
	for _, file := range g.Slots() {
		if file.Active {
			t.Fatalf("slot %d still active after teardown", file.Slot)
		}
	}
}

func TestTeardownIsTerminalAndKeepsQueuedCQEsDrainable(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	mustDrainCQEs(t, g, 1)
	report, err := g.Teardown()
	if err != nil {
		t.Fatalf("Teardown() failed: %v", err)
	}
	if !report.Closed || report.Invalidated != 1 || report.Emitted != 1 {
		t.Fatalf("TeardownReport = %+v, want closed with one invalidated slot", report)
	}
	if _, err := g.Teardown(); !errors.Is(err, impl.ErrRingClosed) {
		t.Fatalf("second Teardown error = %v, want ErrRingClosed", err)
	}
	if _, err := g.RegisterSlot(impl.RegisterRequest{Slot: 1, FD: 11, FDEpoch: 101, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrRingClosed) {
		t.Fatalf("RegisterSlot after teardown error = %v, want ErrRingClosed", err)
	}
	if _, err := g.UpdateSlot(impl.UpdateRequest{Slot: 0, SlotGeneration: 1, FD: 11, FDEpoch: 101, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrRingClosed) {
		t.Fatalf("UpdateSlot after teardown error = %v, want ErrRingClosed", err)
	}
	if _, err := g.UnregisterSlot(impl.UnregisterRequest{Slot: 0, SlotGeneration: 1, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrRingClosed) {
		t.Fatalf("UnregisterSlot after teardown error = %v, want ErrRingClosed", err)
	}
	if _, err := g.LookupSlot(0, 1, 100); !errors.Is(err, impl.ErrRingClosed) {
		t.Fatalf("LookupSlot after teardown error = %v, want ErrRingClosed", err)
	}
	if _, err := g.BindPersonality(impl.PersonalitySpec{ID: "bob", CredentialGeneration: 1, Token: "bob-token"}); !errors.Is(err, impl.ErrRingClosed) {
		t.Fatalf("BindPersonality after teardown error = %v, want ErrRingClosed", err)
	}
	if got := g.PendingCQEs(); got != 1 {
		t.Fatalf("PendingCQEs() = %d, want 1", got)
	}
	cqes := mustDrainCQEs(t, g, 1)
	if len(cqes) != 1 || cqes[0].Op != impl.OpTeardown {
		t.Fatalf("drained after teardown = %+v, want one teardown event", cqes)
	}
}

func TestSnapshotRestorePreservesTableState(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 3)
	mustRegisterSlot(t, g, 1, 10, 100, "alice", 3)
	mustUpdateSlot(t, g, 1, 1, 11, 101, "alice", 3)
	mustRegisterSlot(t, g, 5, 50, 500, "alice", 3)
	beforeStats := g.Stats()
	beforeSlots := g.Slots()
	beforePersonalities := g.Personalities()
	beforePending := g.PendingCQEs()
	if beforePending != 3 {
		t.Fatalf("pending CQEs before snapshot = %d, want 3", beforePending)
	}
	data := mustSnapshot(t, g)
	restored := newGate(8, 64)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	if got := restored.Stats(); got != beforeStats {
		t.Fatalf("restored Stats() = %+v, want %+v", got, beforeStats)
	}
	if got := restored.TableEpoch(); got != g.TableEpoch() {
		t.Fatalf("restored TableEpoch() = %d, want %d", got, g.TableEpoch())
	}
	if got := restored.Slots(); !reflect.DeepEqual(got, beforeSlots) {
		t.Fatalf("restored Slots() = %+v, want %+v", got, beforeSlots)
	}
	if got := restored.Personalities(); !reflect.DeepEqual(got, beforePersonalities) {
		t.Fatalf("restored Personalities() = %+v, want %+v", got, beforePersonalities)
	}
	if got := restored.PendingCQEs(); got != beforePending {
		t.Fatalf("restored PendingCQEs() = %d, want %d", got, beforePending)
	}
	mustLookupSlot(t, restored, 1, 2, 101)
	if _, err := restored.LookupSlot(1, 1, 101); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale lookup after restore error = %v, want ErrStaleGeneration", err)
	}
	if _, err := restored.BindPersonality(impl.PersonalitySpec{ID: "alice", CredentialGeneration: 4, Token: "alice-token"}); !errors.Is(err, impl.ErrPersonalityBusy) {
		t.Fatalf("duplicate personality after restore error = %v, want ErrPersonalityBusy", err)
	}
	mustRegisterSlot(t, restored, 2, 20, 200, "alice", 3)
	all := mustDrainCQEs(t, restored, 10)
	if len(all) != 4 {
		t.Fatalf("restored drain returned %d CQEs, want 4", len(all))
	}
	if all[3].Seq != 4 {
		t.Fatalf("new event after restore seq = %d, want 4", all[3].Seq)
	}
}

func TestSnapshotRestorePreservesPendingCQEs(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	mustUpdateSlot(t, g, 0, 1, 11, 101, "alice", 1)
	if got := g.PendingCQEs(); got != 2 {
		t.Fatalf("PendingCQEs() = %d, want 2", got)
	}
	data := mustSnapshot(t, g)
	restored := newGate(8, 64)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	cqes := mustDrainCQEs(t, restored, 10)
	if len(cqes) != 2 {
		t.Fatalf("restored drain returned %d CQEs, want 2", len(cqes))
	}
	if cqes[0].Seq != 1 || cqes[0].Op != impl.OpRegister || cqes[1].Seq != 2 || cqes[1].Op != impl.OpUpdate {
		t.Fatalf("restored CQEs = %+v, want register then update with seq 1 and 2", cqes)
	}
	if got := restored.PendingCQEs(); got != 0 {
		t.Fatalf("restored PendingCQEs() = %d, want 0", got)
	}
	mustRegisterSlot(t, restored, 1, 20, 200, "alice", 1)
	next := mustDrainCQEs(t, restored, 10)
	if len(next) != 1 || next[0].Seq != 3 {
		t.Fatalf("event after restored drain = %+v, want seq 3", next)
	}
}

func TestRestoreFailureRollsBackAtomically(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	mustUpdateSlot(t, g, 0, 1, 11, 101, "alice", 1)
	good := mustSnapshot(t, g)
	if len(good) < 8 {
		t.Fatalf("snapshot length = %d, want at least 8 bytes", len(good))
	}
	snapshotStats := g.Stats()
	mustRegisterSlot(t, g, 1, 20, 200, "alice", 1)
	beforeStats := g.Stats()
	beforeSlots := g.Slots()
	beforePersonalities := g.Personalities()
	beforePending := g.PendingCQEs()
	truncated := good[:len(good)/2]
	flipped := append([]byte(nil), good...)
	flipped[len(flipped)/2] ^= 0xff
	wrongMagic := append([]byte("XXXX"), good...)
	bad := [][]byte{nil, {}, []byte("not-a-snapshot"), truncated, flipped, wrongMagic}
	for i, payload := range bad {
		if err := g.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore case %d error = %v, want ErrBadSnapshot", i, err)
		}
		if got := g.Stats(); got != beforeStats {
			t.Fatalf("case %d Stats() = %+v, want %+v", i, got, beforeStats)
		}
		if got := g.Slots(); !reflect.DeepEqual(got, beforeSlots) {
			t.Fatalf("case %d Slots() = %+v, want %+v", i, got, beforeSlots)
		}
		if got := g.Personalities(); !reflect.DeepEqual(got, beforePersonalities) {
			t.Fatalf("case %d Personalities() = %+v, want %+v", i, got, beforePersonalities)
		}
		if got := g.PendingCQEs(); got != beforePending {
			t.Fatalf("case %d PendingCQEs() = %d, want %d", i, got, beforePending)
		}
	}
	if err := g.Restore(good); err != nil {
		t.Fatalf("valid Restore() failed: %v", err)
	}
	if got := g.Stats(); got != snapshotStats {
		t.Fatalf("Stats() after valid restore = %+v, want %+v", got, snapshotStats)
	}
	if got := len(g.Slots()); got != 1 {
		t.Fatalf("len(Slots()) after valid restore = %d, want 1", got)
	}
	if got := g.PendingCQEs(); got != 2 {
		t.Fatalf("PendingCQEs() after valid restore = %d, want 2", got)
	}
}

func TestSnapshotPreservesPersonalityRevocation(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	if err := g.RevokePersonality("alice", 1); err != nil {
		t.Fatalf("RevokePersonality(alice, 1) failed: %v", err)
	}
	mustBindPersonality(t, g, "alice", 2)
	data := mustSnapshot(t, g)
	restored := newGate(8, 64)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	personalities := restored.Personalities()
	if len(personalities) != 1 {
		t.Fatalf("restored personalities = %+v, want one entry", personalities)
	}
	if personalities[0].ID != "alice" || personalities[0].CredentialGeneration != 2 || !personalities[0].Active {
		t.Fatalf("restored personality = %+v, want active alice generation 2", personalities[0])
	}
	if _, err := restored.RegisterSlot(impl.RegisterRequest{Slot: 1, FD: 20, FDEpoch: 200, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrCredentialMismatch) {
		t.Fatalf("old credential after restore error = %v, want ErrCredentialMismatch", err)
	}
	mustRegisterSlot(t, restored, 1, 20, 200, "alice", 2)
}

func TestInvalidMutationsDoNotChangeTable(t *testing.T) {
	g := newGate(4, 64)
	mustBindPersonality(t, g, "alice", 1)
	if _, err := g.RegisterSlot(impl.RegisterRequest{Slot: -1, FD: 10, FDEpoch: 100, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrInvalidSlot) {
		t.Fatalf("negative slot error = %v, want ErrInvalidSlot", err)
	}
	if _, err := g.RegisterSlot(impl.RegisterRequest{Slot: 4, FD: 10, FDEpoch: 100, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrSlotBudget) {
		t.Fatalf("slot above ceiling error = %v, want ErrSlotBudget", err)
	}
	if _, err := g.RegisterSlot(impl.RegisterRequest{Slot: 0, FD: 0, FDEpoch: 100, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero fd error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.UpdateSlot(impl.UpdateRequest{Slot: 0, SlotGeneration: 1, FD: 10, FDEpoch: 100, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrSlotNotFound) {
		t.Fatalf("update unknown slot error = %v, want ErrSlotNotFound", err)
	}
	if _, err := g.UnregisterSlot(impl.UnregisterRequest{Slot: 0, SlotGeneration: 1, Credential: credential("alice", 1)}); !errors.Is(err, impl.ErrSlotNotFound) {
		t.Fatalf("unregister unknown slot error = %v, want ErrSlotNotFound", err)
	}
	if _, err := g.LookupSlot(0, 1, 100); !errors.Is(err, impl.ErrSlotNotFound) {
		t.Fatalf("lookup unknown slot error = %v, want ErrSlotNotFound", err)
	}
	if _, err := g.BindPersonality(impl.PersonalitySpec{ID: "alice", CredentialGeneration: 2, Token: "alice-token"}); !errors.Is(err, impl.ErrPersonalityBusy) {
		t.Fatalf("duplicate personality error = %v, want ErrPersonalityBusy", err)
	}
	if err := g.RevokePersonality("bob", 1); !errors.Is(err, impl.ErrPersonalityNotFound) {
		t.Fatalf("revoke unknown personality error = %v, want ErrPersonalityNotFound", err)
	}
	if _, err := g.DrainCQEs(0); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("zero drain error = %v, want ErrInvalidRequest", err)
	}
	if got := g.TableEpoch(); got != 0 {
		t.Fatalf("TableEpoch() = %d, want 0", got)
	}
	if got := len(g.Slots()); got != 0 {
		t.Fatalf("len(Slots()) = %d, want 0", got)
	}
	if got := g.PendingCQEs(); got != 0 {
		t.Fatalf("PendingCQEs() = %d, want 0", got)
	}
	stats := g.Stats()
	if stats.Registered != 0 || stats.Updated != 0 || stats.Unregistered != 0 || stats.ActiveSlots != 0 || stats.CQEPending != 0 {
		t.Fatalf("Stats() = %+v, want no successful table work", stats)
	}
}

func TestRegistrationAndUpdateP99UnderFiveMilliseconds(t *testing.T) {
	g := newGate(8, 4096)
	mustBindPersonality(t, g, "alice", 1)
	file := mustRegisterSlot(t, g, 0, 10, 100, "alice", 1)
	const samples = 200
	durations := make([]time.Duration, 0, samples)
	for i := 0; i < samples; i++ {
		start := time.Now()
		updated, err := g.UpdateSlot(impl.UpdateRequest{
			Slot:           0,
			SlotGeneration: file.SlotGeneration,
			FD:             100 + i,
			FDEpoch:        uint64(101 + i),
			Credential:     credential("alice", 1),
		})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("update %d failed: %v", i, err)
		}
		file = updated
		durations = append(durations, elapsed)
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p99 := durations[(len(durations)*99)/100-1]
	if p99 > 5*time.Millisecond {
		t.Fatalf("p99 update latency = %v, want at most 5ms", p99)
	}
	if file.SlotGeneration != samples+1 {
		t.Fatalf("final slot generation = %d, want %d", file.SlotGeneration, samples+1)
	}
	if got := g.Stats().TableEpoch; got != samples+1 {
		t.Fatalf("TableEpoch() = %d, want %d", got, samples+1)
	}
}

func TestConcurrentDrainCQEsLosesNothing(t *testing.T) {
	g := newGate(64, 4096)
	mustBindPersonality(t, g, "alice", 1)
	const slots = 32
	for i := 0; i < slots; i++ {
		mustRegisterSlot(t, g, i, 100+i, uint64(i+1), "alice", 1)
	}
	var wg sync.WaitGroup
	out := make(chan []impl.CQE, 8)
	errs := make(chan error, 8)
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cqes, err := g.DrainCQEs(4)
			if err != nil {
				errs <- err
				return
			}
			out <- cqes
		}()
	}
	wg.Wait()
	close(out)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent DrainCQEs failed: %v", err)
		}
	}
	seen := make(map[uint64]bool, slots)
	total := 0
	for cqes := range out {
		for _, cqe := range cqes {
			if seen[cqe.Seq] {
				t.Fatalf("duplicate CQE seq %d", cqe.Seq)
			}
			seen[cqe.Seq] = true
			total++
		}
	}
	if total != slots || len(seen) != slots {
		t.Fatalf("drained %d unique %d CQEs, want %d", total, len(seen), slots)
	}
	if got := g.PendingCQEs(); got != 0 {
		t.Fatalf("PendingCQEs() = %d, want 0", got)
	}
}

func TestSlotGenerationHighWaterSurvivesRestore(t *testing.T) {
	g := newGate(8, 64)
	mustBindPersonality(t, g, "alice", 1)
	first := mustRegisterSlot(t, g, 1, 10, 100, "alice", 1)
	mustUnregisterSlot(t, g, 1, first.SlotGeneration, "alice", 1)
	second := mustRegisterSlot(t, g, 1, 11, 101, "alice", 1)
	mustUnregisterSlot(t, g, 1, second.SlotGeneration, "alice", 1)
	third := mustRegisterSlot(t, g, 1, 12, 102, "alice", 1)
	if third.SlotGeneration != 3 {
		t.Fatalf("third registration generation = %d, want 3", third.SlotGeneration)
	}
	data := mustSnapshot(t, g)
	restored := newGate(8, 64)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	if _, err := restored.LookupSlot(1, 2, 101); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("old generation after restore error = %v, want ErrStaleGeneration", err)
	}
	released := mustUnregisterSlot(t, restored, 1, 3, "alice", 1)
	if released.Active || released.SlotGeneration != 3 {
		t.Fatalf("released after restore = %+v, want inactive generation 3", released)
	}
	fourth := mustRegisterSlot(t, restored, 1, 13, 103, "alice", 1)
	if fourth.SlotGeneration != 4 {
		t.Fatalf("registration after restore generation = %d, want 4", fourth.SlotGeneration)
	}
	if _, err := restored.LookupSlot(1, 3, 103); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("previous generation after reuse error = %v, want ErrStaleGeneration", err)
	}
}
