package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-sys-04"
)

func defaultGate() *impl.FirmwareAbAntirollbackGate {
	return impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{MaxTrialFailures: 3, MaxRollbacks: 4, MaxRecoveryTicks: 100})
}

func install(t *testing.T, g *impl.FirmwareAbAntirollbackGate, slotID string, version int, digest string) {
	t.Helper()
	if err := g.InstallSlot(impl.SlotSpec{SlotID: slotID, Version: version, Digest: digest}); err != nil {
		t.Fatalf("InstallSlot(%s, %d) failed: %v", slotID, version, err)
	}
}

func TestInstallSlotValidatesAndReplaces(t *testing.T) {
	g := defaultGate()
	if err := g.InstallSlot(impl.SlotSpec{SlotID: "C", Version: 1, Digest: "digest-c"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("unknown slot id error = %v, want ErrInvalidRequest", err)
	}
	if err := g.InstallSlot(impl.SlotSpec{SlotID: "A", Version: -1, Digest: "digest-a"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative version error = %v, want ErrInvalidRequest", err)
	}
	if err := g.InstallSlot(impl.SlotSpec{SlotID: "A", Version: 1}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty digest error = %v, want ErrInvalidRequest", err)
	}
	install(t, g, "A", 1, "digest-a1")
	slot, ok := g.Slot("A")
	if !ok || slot.Version != 1 || slot.Trial || slot.Good {
		t.Fatalf("Slot(A) = %+v/%v, want a fresh version 1 slot", slot, ok)
	}
	install(t, g, "A", 2, "digest-a2")
	slot, ok = g.Slot("A")
	if !ok || slot.Version != 2 || slot.Digest != "digest-a2" {
		t.Fatalf("Slot(A) = %+v/%v, want the replaced version 2 slot", slot, ok)
	}
	install(t, g, "B", 1, "digest-b1")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot failed: %v", err)
	}
	if err := g.InstallSlot(impl.SlotSpec{SlotID: "A", Version: 3, Digest: "digest-a3"}); !errors.Is(err, impl.ErrSlotBusy) {
		t.Fatalf("install into a trial slot error = %v, want ErrSlotBusy", err)
	}
	if err := g.ObserveDigest("A", ""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("empty observed digest error = %v, want ErrInvalidRequest", err)
	}
	if err := g.ObserveDigest("C", "digest-c"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("observed digest for an unknown slot error = %v, want ErrInvalidRequest", err)
	}
}

func TestBootRejectsSlotsBelowProtectedCounter(t *testing.T) {
	g := defaultGate()
	install(t, g, "A", 5, "digest-a5")
	decision, err := g.Boot()
	if err != nil {
		t.Fatalf("first Boot failed: %v", err)
	}
	if decision.SlotID != "A" || !decision.Trial {
		t.Fatalf("decision = %+v, want a trial boot of A", decision)
	}
	if err := g.ConfirmHealth("A"); err != nil {
		t.Fatalf("ConfirmHealth failed: %v", err)
	}
	if counter, generation := g.Counter(), g.CounterGeneration(); counter != 5 || generation != 1 {
		t.Fatalf("counter = %d generation = %d, want 5 and 1", counter, generation)
	}
	install(t, g, "A", 1, "digest-a1")
	install(t, g, "B", 2, "digest-b2")
	decision, err = g.Boot()
	if !errors.Is(err, impl.ErrNoBootableSlot) {
		t.Fatalf("boot with both slots below the counter error = %v, want ErrNoBootableSlot", err)
	}
	if !decision.Recovery || decision.Counter != 5 {
		t.Fatalf("decision = %+v, want a recovery decision at counter 5", decision)
	}
	if stats := g.Stats(); stats.RecoveryEnters != 1 || stats.Boots != 2 {
		t.Fatalf("stats = %+v, want one recovery entry and two boots", stats)
	}
}

func TestTrialBootRequiresExplicitConfirm(t *testing.T) {
	g := defaultGate()
	install(t, g, "A", 1, "digest-a1")
	decision, err := g.Boot()
	if err != nil {
		t.Fatalf("Boot failed: %v", err)
	}
	if decision.SlotID != "A" || !decision.Trial || decision.Reason != impl.ReasonTrialBoot {
		t.Fatalf("decision = %+v, want a trial boot of A", decision)
	}
	slot, ok := g.Slot("A")
	if !ok || !slot.Trial || slot.Good {
		t.Fatalf("Slot(A) = %+v/%v, want a trial slot not yet good", slot, ok)
	}
	decision, err = g.Boot()
	if err != nil {
		t.Fatalf("second Boot failed: %v", err)
	}
	slot, _ = g.Slot("A")
	if !decision.Trial || slot.Failed != 1 {
		t.Fatalf("decision = %+v slot = %+v, want the unconfirmed reboot counted as one failure", decision, slot)
	}
	if err := g.ConfirmHealth("B"); !errors.Is(err, impl.ErrNoTrial) {
		t.Fatalf("confirm of a non-trial slot error = %v, want ErrNoTrial", err)
	}
	if err := g.ConfirmHealth("A"); err != nil {
		t.Fatalf("ConfirmHealth failed: %v", err)
	}
	slot, _ = g.Slot("A")
	if !slot.Good || slot.Trial || slot.Failed != 0 || g.Counter() != 1 {
		t.Fatalf("slot = %+v counter = %d, want a confirmed good slot and counter 1", slot, g.Counter())
	}
	decision, err = g.Boot()
	if err != nil {
		t.Fatalf("Boot after confirm failed: %v", err)
	}
	if decision.SlotID != "A" || decision.Trial || decision.Reason != impl.ReasonBootGood {
		t.Fatalf("decision = %+v, want a normal boot of the confirmed slot", decision)
	}
}

func TestConfirmHealthAdvancesCounter(t *testing.T) {
	g := defaultGate()
	install(t, g, "A", 1, "digest-a1")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot failed: %v", err)
	}
	if err := g.ConfirmHealth("A"); err != nil {
		t.Fatalf("ConfirmHealth failed: %v", err)
	}
	install(t, g, "A", 2, "digest-a2")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot of the updated slot failed: %v", err)
	}
	if err := g.ConfirmHealth("A"); err != nil {
		t.Fatalf("ConfirmHealth of the updated slot failed: %v", err)
	}
	if counter, generation := g.Counter(), g.CounterGeneration(); counter != 2 || generation != 2 {
		t.Fatalf("counter = %d generation = %d, want 2 and 2", counter, generation)
	}
	if err := g.RecoverCounter(1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("counter repair outside recovery error = %v, want ErrInvalidRequest", err)
	}
	if g.Counter() != 2 {
		t.Fatalf("counter = %d, want 2 after the rejected repair", g.Counter())
	}
	if stats := g.Stats(); stats.Confirmed != 2 || stats.CounterAdvances != 2 {
		t.Fatalf("stats = %+v, want two confirmations and two advances", stats)
	}
}

func TestUnconfirmedRebootRollsBack(t *testing.T) {
	g := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{MaxTrialFailures: 1, MaxRollbacks: 3, MaxRecoveryTicks: 50})
	install(t, g, "A", 1, "digest-a1")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot of A failed: %v", err)
	}
	if err := g.ConfirmHealth("A"); err != nil {
		t.Fatalf("ConfirmHealth of A failed: %v", err)
	}
	install(t, g, "B", 2, "digest-b2")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot of B failed: %v", err)
	}
	decision, err := g.Boot()
	if err != nil {
		t.Fatalf("unconfirmed reboot of B failed: %v", err)
	}
	if decision.SlotID != "A" || decision.Trial || decision.Reason != impl.ReasonRollback {
		t.Fatalf("decision = %+v, want a rollback to the confirmed A slot", decision)
	}
	slot, ok := g.Slot("B")
	if !ok || !slot.NeedsRepair || slot.Trial {
		t.Fatalf("Slot(B) = %+v/%v, want it marked for repair after the rollback", slot, ok)
	}
	if g.Counter() != 1 {
		t.Fatalf("counter = %d, want the rollback to leave the counter at 1", g.Counter())
	}
	if stats := g.Stats(); stats.Rollbacks != 1 || stats.Failures != 1 {
		t.Fatalf("stats = %+v, want one rollback and one failure", stats)
	}
}

func TestReportFailureRollsBackAtLimit(t *testing.T) {
	g := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{MaxTrialFailures: 2, MaxRollbacks: 3, MaxRecoveryTicks: 50})
	install(t, g, "A", 1, "digest-a1")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot of A failed: %v", err)
	}
	if err := g.ConfirmHealth("A"); err != nil {
		t.Fatalf("ConfirmHealth of A failed: %v", err)
	}
	install(t, g, "B", 2, "digest-b2")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot of B failed: %v", err)
	}
	if err := g.ReportFailure("A"); !errors.Is(err, impl.ErrNoTrial) {
		t.Fatalf("failure report for a non-trial slot error = %v, want ErrNoTrial", err)
	}
	if err := g.ReportFailure("B"); err != nil {
		t.Fatalf("first failure report failed: %v", err)
	}
	slot, _ := g.Slot("B")
	if !slot.Trial || slot.Failed != 1 {
		t.Fatalf("Slot(B) = %+v, want it still trialing with one failure", slot)
	}
	if err := g.ReportFailure("B"); err != nil {
		t.Fatalf("second failure report failed: %v", err)
	}
	slot, _ = g.Slot("B")
	if slot.Trial || !slot.NeedsRepair {
		t.Fatalf("Slot(B) = %+v, want it rolled back and marked for repair", slot)
	}
	if stats := g.Stats(); stats.Rollbacks != 1 || stats.Failures != 2 {
		t.Fatalf("stats = %+v, want one rollback and two failures", stats)
	}
}

func TestDigestMismatchEntersRecovery(t *testing.T) {
	g := defaultGate()
	install(t, g, "A", 1, "digest-shared")
	install(t, g, "B", 1, "digest-shared")
	if err := g.ObserveDigest("A", "digest-tampered-a"); err != nil {
		t.Fatalf("ObserveDigest(A) failed: %v", err)
	}
	if err := g.ObserveDigest("B", "digest-tampered-b"); err != nil {
		t.Fatalf("ObserveDigest(B) failed: %v", err)
	}
	decision, err := g.Boot()
	if !errors.Is(err, impl.ErrNoBootableSlot) {
		t.Fatalf("boot with both digests mismatched error = %v, want ErrNoBootableSlot", err)
	}
	if !decision.Recovery {
		t.Fatalf("decision = %+v, want recovery mode", decision)
	}
	if stats := g.Stats(); stats.DigestMismatches != 2 || stats.RecoveryEnters != 1 {
		t.Fatalf("stats = %+v, want two digest mismatches and one recovery entry", stats)
	}
	if _, err := g.Boot(); !errors.Is(err, impl.ErrRecoveryMode) {
		t.Fatalf("boot inside recovery error = %v, want ErrRecoveryMode", err)
	}
	if err := g.RecoverCounter(0); err != nil {
		t.Fatalf("RecoverCounter failed: %v", err)
	}
	decision, err = g.Boot()
	if err != nil {
		t.Fatalf("boot after recovery failed: %v", err)
	}
	if decision.SlotID != "A" || !decision.Trial {
		t.Fatalf("decision = %+v, want a fresh trial boot of A after recovery", decision)
	}
}

func TestCounterUnavailableEntersRecovery(t *testing.T) {
	g := defaultGate()
	install(t, g, "A", 1, "digest-a1")
	if err := g.InvalidateCounter(); err != nil {
		t.Fatalf("InvalidateCounter failed: %v", err)
	}
	decision, err := g.Boot()
	if !errors.Is(err, impl.ErrCounterUnavailable) {
		t.Fatalf("boot with an unreadable counter error = %v, want ErrCounterUnavailable", err)
	}
	if !decision.Recovery || decision.Stopped {
		t.Fatalf("decision = %+v, want recovery without a stop", decision)
	}
	if _, err := g.Boot(); !errors.Is(err, impl.ErrRecoveryMode) {
		t.Fatalf("second boot in recovery error = %v, want ErrRecoveryMode", err)
	}
	if stats := g.Stats(); stats.RecoveryEnters != 1 {
		t.Fatalf("stats = %+v, want one recovery entry", stats)
	}
	if err := g.RecoverCounter(0); err != nil {
		t.Fatalf("RecoverCounter failed: %v", err)
	}
	if _, err := g.Boot(); err != nil {
		t.Fatalf("boot after counter repair failed: %v", err)
	}
}

func TestRecoverCounterRejectsRegression(t *testing.T) {
	g := defaultGate()
	install(t, g, "A", 5, "digest-a5")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot of A failed: %v", err)
	}
	if err := g.ConfirmHealth("A"); err != nil {
		t.Fatalf("ConfirmHealth of A failed: %v", err)
	}
	install(t, g, "B", 6, "digest-b6")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot of B failed: %v", err)
	}
	if err := g.ConfirmHealth("B"); err != nil {
		t.Fatalf("ConfirmHealth of B failed: %v", err)
	}
	if counter, generation := g.Counter(), g.CounterGeneration(); counter != 6 || generation != 2 {
		t.Fatalf("counter = %d generation = %d, want 6 and 2", counter, generation)
	}
	if err := g.InvalidateCounter(); err != nil {
		t.Fatalf("InvalidateCounter failed: %v", err)
	}
	if _, err := g.Boot(); !errors.Is(err, impl.ErrCounterUnavailable) {
		t.Fatalf("boot with an unreadable counter error = %v, want ErrCounterUnavailable", err)
	}
	if err := g.RecoverCounter(5); !errors.Is(err, impl.ErrCounterRegression) {
		t.Fatalf("regressing counter repair error = %v, want ErrCounterRegression", err)
	}
	if g.Counter() != 6 {
		t.Fatalf("counter = %d, want it still 6", g.Counter())
	}
	if err := g.RecoverCounter(6); err != nil {
		t.Fatalf("equal counter repair failed: %v", err)
	}
	if g.Counter() != 6 || g.CounterGeneration() != 2 {
		t.Fatalf("counter = %d generation = %d, want 6 and 2", g.Counter(), g.CounterGeneration())
	}
	decision, err := g.Boot()
	if err != nil {
		t.Fatalf("boot after repair failed: %v", err)
	}
	if decision.SlotID != "B" || decision.Trial {
		t.Fatalf("decision = %+v, want the confirmed B slot", decision)
	}
	if stats := g.Stats(); stats.RecoveryExits != 1 {
		t.Fatalf("stats = %+v, want one recovery exit", stats)
	}
}

func TestRecoveryDwellLimitStopsBoot(t *testing.T) {
	g := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{MaxTrialFailures: 3, MaxRollbacks: 3, MaxRecoveryTicks: 5})
	install(t, g, "A", 1, "digest-a1")
	if err := g.InvalidateCounter(); err != nil {
		t.Fatalf("InvalidateCounter failed: %v", err)
	}
	if _, err := g.Boot(); !errors.Is(err, impl.ErrCounterUnavailable) {
		t.Fatalf("boot with an unreadable counter error = %v, want ErrCounterUnavailable", err)
	}
	if err := g.AdvanceTo(5); err != nil {
		t.Fatalf("AdvanceTo(5) failed: %v", err)
	}
	if _, err := g.Boot(); !errors.Is(err, impl.ErrRecoveryMode) {
		t.Fatalf("boot at the dwell limit error = %v, want ErrRecoveryMode", err)
	}
	if err := g.AdvanceTo(6); err != nil {
		t.Fatalf("AdvanceTo(6) failed: %v", err)
	}
	decision, err := g.Boot()
	if !errors.Is(err, impl.ErrBootStopped) {
		t.Fatalf("boot past the dwell limit error = %v, want ErrBootStopped", err)
	}
	if !decision.Stopped || !decision.Recovery {
		t.Fatalf("decision = %+v, want a stopped recovery decision", decision)
	}
	if stats := g.Stats(); stats.StoppedBoots != 1 {
		t.Fatalf("stats = %+v, want one stopped boot", stats)
	}
}

func TestEqualVersionUsesConfirmedGoodPolicy(t *testing.T) {
	g := defaultGate()
	install(t, g, "A", 2, "digest-a2")
	install(t, g, "B", 2, "digest-b2")
	if _, err := g.Boot(); !errors.Is(err, impl.ErrPolicyAmbiguous) {
		t.Fatalf("ambiguous equal-version boot error = %v, want ErrPolicyAmbiguous", err)
	}
	if err := g.RecoverCounter(0); err != nil {
		t.Fatalf("RecoverCounter failed: %v", err)
	}
	install(t, g, "B", 1, "digest-b1")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot of A failed: %v", err)
	}
	if err := g.ConfirmHealth("A"); err != nil {
		t.Fatalf("ConfirmHealth of A failed: %v", err)
	}
	install(t, g, "B", 2, "digest-b2")
	decision, err := g.Boot()
	if err != nil {
		t.Fatalf("equal-version boot with one confirmed slot failed: %v", err)
	}
	if decision.SlotID != "A" || decision.Trial || decision.Reason != impl.ReasonBootGood {
		t.Fatalf("decision = %+v, want the confirmed A slot at equal version", decision)
	}
	if slot, _ := g.Slot("B"); slot.Good {
		t.Fatalf("Slot(B) = %+v, want the unconfirmed slot left alone", slot)
	}
}

func TestRollbackBudgetStopsGate(t *testing.T) {
	g := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{MaxTrialFailures: 1, MaxRollbacks: 1, MaxRecoveryTicks: 50})
	install(t, g, "A", 1, "digest-a1")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot of A failed: %v", err)
	}
	if err := g.ConfirmHealth("A"); err != nil {
		t.Fatalf("ConfirmHealth of A failed: %v", err)
	}
	install(t, g, "B", 2, "digest-b2")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot of B failed: %v", err)
	}
	if _, err := g.Boot(); err != nil {
		t.Fatalf("rollback boot failed: %v", err)
	}
	if stats := g.Stats(); stats.Rollbacks != 1 {
		t.Fatalf("stats = %+v, want one rollback", stats)
	}
	install(t, g, "B", 3, "digest-b3")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot of B version 3 failed: %v", err)
	}
	if err := g.ReportFailure("B"); !errors.Is(err, impl.ErrRollbackBudget) {
		t.Fatalf("failure past the rollback budget error = %v, want ErrRollbackBudget", err)
	}
	if _, err := g.Boot(); !errors.Is(err, impl.ErrBootStopped) {
		t.Fatalf("boot after the rollback budget stop error = %v, want ErrBootStopped", err)
	}
	if stats := g.Stats(); stats.Rollbacks != 1 {
		t.Fatalf("stats = %+v, want the rollback count to stay at one", stats)
	}
}

func TestConcurrentConfirmCommitsOnce(t *testing.T) {
	g := defaultGate()
	install(t, g, "A", 1, "digest-a1")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot failed: %v", err)
	}
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- g.ConfirmHealth("A")
		}()
	}
	wg.Wait()
	close(errs)
	succeeded := 0
	for err := range errs {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, impl.ErrNoTrial):
		default:
			t.Fatalf("concurrent ConfirmHealth error = %v, want nil or ErrNoTrial", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("successful confirms = %d, want exactly 1", succeeded)
	}
	if counter, generation := g.Counter(), g.CounterGeneration(); counter != 1 || generation != 1 {
		t.Fatalf("counter = %d generation = %d, want a single atomic advance", counter, generation)
	}
	if stats := g.Stats(); stats.Confirmed != 1 {
		t.Fatalf("stats = %+v, want one confirmation", stats)
	}
}

func TestSnapshotRestorePreservesTrialState(t *testing.T) {
	g := defaultGate()
	if err := g.AdvanceTo(4); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	install(t, g, "A", 1, "digest-a1")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot of A failed: %v", err)
	}
	if err := g.ConfirmHealth("A"); err != nil {
		t.Fatalf("ConfirmHealth of A failed: %v", err)
	}
	install(t, g, "B", 2, "digest-b2")
	if _, err := g.Boot(); err != nil {
		t.Fatalf("Boot of B failed: %v", err)
	}
	if err := g.ReportFailure("B"); err != nil {
		t.Fatalf("ReportFailure failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != g.Config() || restored.Stats() != g.Stats() {
		t.Fatalf("restored cfg %+v stats %+v, want %+v and %+v", restored.Config(), restored.Stats(), g.Config(), g.Stats())
	}
	if restored.Counter() != 1 || restored.CounterGeneration() != 1 {
		t.Fatalf("restored counter = %d generation = %d, want 1 and 1", restored.Counter(), restored.CounterGeneration())
	}
	bSlot, ok := restored.Slot("B")
	if !ok || !bSlot.Trial || bSlot.Failed != 1 {
		t.Fatalf("restored Slot(B) = %+v/%v, want the trial and failure preserved", bSlot, ok)
	}
	decision, err := restored.Boot()
	if err != nil {
		t.Fatalf("Boot after restore failed: %v", err)
	}
	if decision.SlotID != "B" || !decision.Trial {
		t.Fatalf("decision = %+v, want the trial of B to continue", decision)
	}
	bSlot, _ = restored.Slot("B")
	if bSlot.Failed != 2 {
		t.Fatalf("Slot(B) = %+v, want the second unconfirmed boot counted", bSlot)
	}
}

func TestRestoreRejectsMalformedAndClockRegression(t *testing.T) {
	g := defaultGate()
	if err := g.AdvanceTo(5); err != nil {
		t.Fatalf("AdvanceTo failed: %v", err)
	}
	install(t, g, "A", 1, "digest-a1")
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil Restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore([]byte("not a firmware snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed Restore error = %v, want ErrBadSnapshot", err)
	}
	slot, ok := g.Slot("A")
	if !ok || slot.Version != 1 {
		t.Fatalf("Slot(A) after failed restore = %+v/%v, want the original slot", slot, ok)
	}
	if err := g.AdvanceTo(-1); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("negative tick error = %v, want ErrInvalidRequest", err)
	}
	if err := g.AdvanceTo(3); !errors.Is(err, impl.ErrTickRegression) {
		t.Fatalf("regressing tick error = %v, want ErrTickRegression", err)
	}
	restored := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore of a valid snapshot failed: %v", err)
	}
	if slot, ok := restored.Slot("A"); !ok || slot.InstalledTick != 5 {
		t.Fatalf("restored Slot(A) = %+v/%v, want the install tick preserved", slot, ok)
	}
}
