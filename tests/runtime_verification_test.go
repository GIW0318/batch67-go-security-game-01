package task

import (
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-sys-04"
)

func runtimeInstall(t *testing.T, gate *impl.FirmwareAbAntirollbackGate, slotID string, version int, digest string) {
	t.Helper()
	if err := gate.InstallSlot(impl.SlotSpec{SlotID: slotID, Version: version, Digest: digest}); err != nil {
		t.Fatalf("InstallSlot(%s,%d): %v", slotID, version, err)
	}
}

func runtimeRestore(t *testing.T, data []byte) *impl.FirmwareAbAntirollbackGate {
	t.Helper()
	gate := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{})
	if err := gate.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	return gate
}

func runtimeRequireBootError(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("Boot error = %v, want %v", err, want)
	}
}

func TestRuntime1000UpgradeAndRollbackSweep(t *testing.T) {
	gate := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{
		MaxTrialFailures: 1,
		MaxRollbacks:     1000,
		MaxRecoveryTicks: 100,
	})
	runtimeInstall(t, gate, "A", 1, "digest-a1")

	decision, err := gate.Boot()
	if err != nil || decision.SlotID != "A" || !decision.Trial {
		t.Fatalf("initial boot = %+v, %v", decision, err)
	}
	if err := gate.ConfirmHealth("A"); err != nil {
		t.Fatalf("initial confirm: %v", err)
	}

	current, other := "A", "B"
	lowRejections := 0
	for cycle := 0; cycle < 1000; cycle++ {
		nextVersion := gate.Counter() + 1

		runtimeInstall(t, gate, other, nextVersion, fmt.Sprintf("digest-%s-%d", other, nextVersion))
		decision, err = gate.Boot()
		if err != nil || decision.SlotID != other || !decision.Trial {
			t.Fatalf("cycle %d trial boot = %+v, %v", cycle, decision, err)
		}

		// One unconfirmed reboot with MaxTrialFailures=1 must roll back to the
		// confirmed slot and must not advance the protected counter.
		decision, err = gate.Boot()
		if err != nil || decision.SlotID != current || decision.Trial || decision.Reason != impl.ReasonRollback {
			t.Fatalf("cycle %d rollback = %+v, %v", cycle, decision, err)
		}
		if gate.Counter() != nextVersion-1 {
			t.Fatalf("cycle %d counter = %d, want %d", cycle, gate.Counter(), nextVersion-1)
		}
		if failed, _ := gate.Slot(other); !failed.NeedsRepair || failed.Trial {
			t.Fatalf("cycle %d failed slot = %+v", cycle, failed)
		}

		// Write the previous image into the other slot. It is below the
		// protected counter and must never be selected.
		runtimeInstall(t, gate, other, gate.Counter()-1, fmt.Sprintf("old-%s-%d", other, cycle))
		decision, err = gate.Boot()
		if err != nil || decision.SlotID != current || decision.Trial {
			t.Fatalf("cycle %d low-version boot = %+v, %v", cycle, decision, err)
		}

		// Independent power-loss copy: make every installed slot older than
		// the protected counter and verify the gate refuses to boot.
		data, err := gate.Snapshot()
		if err != nil {
			t.Fatalf("cycle %d snapshot: %v", cycle, err)
		}
		low := runtimeRestore(t, data)
		runtimeInstall(t, low, current, gate.Counter()-1, fmt.Sprintf("old-%s-%d", current, cycle))
		decision, err = low.Boot()
		runtimeRequireBootError(t, err, impl.ErrNoBootableSlot)
		if decision.Recovery != true || decision.Trial || decision.SlotID != "" {
			t.Fatalf("cycle %d low-only decision = %+v", cycle, decision)
		}
		lowRejections++

		// Now perform the actual upgrade and explicitly confirm health.
		runtimeInstall(t, gate, other, nextVersion, fmt.Sprintf("digest-%s-%d", other, nextVersion))
		decision, err = gate.Boot()
		if err != nil || decision.SlotID != other || !decision.Trial {
			t.Fatalf("cycle %d upgrade trial = %+v, %v", cycle, decision, err)
		}
		if err := gate.ConfirmHealth(other); err != nil {
			t.Fatalf("cycle %d confirm: %v", cycle, err)
		}
		if gate.Counter() != nextVersion {
			t.Fatalf("cycle %d confirmed counter = %d, want %d", cycle, gate.Counter(), nextVersion)
		}
		current, other = other, current
	}

	if lowRejections != 1000 {
		t.Fatalf("low-version rejections = %d, want 1000", lowRejections)
	}
	if gate.Counter() != 1001 || gate.CounterGeneration() != 1001 {
		t.Fatalf("counter/gen = %d/%d, want 1001/1001", gate.Counter(), gate.CounterGeneration())
	}
	stats := gate.Stats()
	want := impl.AbStats{
		Boots:           4001,
		TrialBoots:      2001,
		Confirmed:       1001,
		Failures:        1000,
		Rollbacks:       1000,
		CounterAdvances: 1001,
	}
	if stats != want {
		t.Fatalf("stats = %+v, want %+v", stats, want)
	}
}

func TestRuntimeTrialAndRollbackBudgetsUnderRepeatedBoot(t *testing.T) {
	const maxFailures = 4
	const maxRollbacks = 7
	gate := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{
		MaxTrialFailures: maxFailures,
		MaxRollbacks:     maxRollbacks,
		MaxRecoveryTicks: 100,
	})
	runtimeInstall(t, gate, "A", 1, "digest-a1")
	if _, err := gate.Boot(); err != nil {
		t.Fatalf("initial trial: %v", err)
	}
	if err := gate.ConfirmHealth("A"); err != nil {
		t.Fatalf("initial confirm: %v", err)
	}

	for cycle := 0; cycle < maxRollbacks; cycle++ {
		version := gate.Counter() + 1
		runtimeInstall(t, gate, "B", version, fmt.Sprintf("digest-b-%d", version))
		if _, err := gate.Boot(); err != nil {
			t.Fatalf("cycle %d start trial: %v", cycle, err)
		}
		for failure := 1; failure < maxFailures; failure++ {
			decision, err := gate.Boot()
			if err != nil || !decision.Trial || decision.SlotID != "B" {
				t.Fatalf("cycle %d failure %d = %+v, %v", cycle, failure, decision, err)
			}
			if slot, _ := gate.Slot("B"); slot.Failed != failure {
				t.Fatalf("cycle %d failure count = %d, want %d", cycle, slot.Failed, failure)
			}
		}
		decision, err := gate.Boot()
		if err != nil || decision.Reason != impl.ReasonRollback || decision.SlotID != "A" {
			t.Fatalf("cycle %d rollback at limit = %+v, %v", cycle, decision, err)
		}
		if slot, _ := gate.Slot("B"); slot.Failed != maxFailures || slot.Trial || !slot.NeedsRepair {
			t.Fatalf("cycle %d rolled-back slot = %+v", cycle, slot)
		}
		if got := gate.Stats().Rollbacks; got != cycle+1 || got > maxRollbacks {
			t.Fatalf("cycle %d rollbacks = %d", cycle, got)
		}
	}

	version := gate.Counter() + 1
	runtimeInstall(t, gate, "B", version, fmt.Sprintf("digest-b-%d", version))
	if _, err := gate.Boot(); err != nil {
		t.Fatalf("final trial: %v", err)
	}
	for failure := 1; failure < maxFailures; failure++ {
		if _, err := gate.Boot(); err != nil {
			t.Fatalf("final failure %d: %v", failure, err)
		}
	}
	decision, err := gate.Boot()
	runtimeRequireBootError(t, err, impl.ErrRollbackBudget)
	if !decision.Stopped {
		t.Fatalf("rollback-budget decision = %+v, want stopped", decision)
	}
	if gate.Stats().Rollbacks != maxRollbacks {
		t.Fatalf("rollbacks = %d, want %d", gate.Stats().Rollbacks, maxRollbacks)
	}
	decision, err = gate.Boot()
	runtimeRequireBootError(t, err, impl.ErrBootStopped)
	if !decision.Stopped {
		t.Fatalf("stopped decision = %+v", decision)
	}
}

func TestRuntimePowerCycleDecisionsAreDeterministic(t *testing.T) {
	gate := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{
		MaxTrialFailures: 3,
		MaxRollbacks:     3,
		MaxRecoveryTicks: 10,
	})
	runtimeInstall(t, gate, "A", 1, "digest-a1")
	if _, err := gate.Boot(); err != nil {
		t.Fatalf("A trial: %v", err)
	}
	if err := gate.ConfirmHealth("A"); err != nil {
		t.Fatalf("A confirm: %v", err)
	}
	runtimeInstall(t, gate, "B", 2, "digest-b2")
	if _, err := gate.Boot(); err != nil {
		t.Fatalf("B trial: %v", err)
	}

	for cycle := 0; cycle < 5; cycle++ {
		data, err := gate.Snapshot()
		if err != nil {
			t.Fatalf("cycle %d snapshot: %v", cycle, err)
		}
		clone := runtimeRestore(t, data)

		liveDecision, liveErr := gate.Boot()
		copyDecision, copyErr := clone.Boot()
		if !reflect.DeepEqual(liveDecision, copyDecision) {
			t.Fatalf("cycle %d decisions differ: live=%+v copy=%+v", cycle, liveDecision, copyDecision)
		}
		if (liveErr == nil) != (copyErr == nil) ||
			(liveErr != nil && copyErr != nil && !errors.Is(liveErr, copyErr)) {
			t.Fatalf("cycle %d errors differ: live=%v copy=%v", cycle, liveErr, copyErr)
		}
		if gate.Stats() != clone.Stats() || gate.Counter() != clone.Counter() {
			t.Fatalf("cycle %d state diverged", cycle)
		}
	}

	// A digest mismatch must also be deterministic across a power cycle and
	// must never make the tampered trial slot bootable.
	mismatch := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{
		MaxTrialFailures: 3,
		MaxRollbacks:     3,
		MaxRecoveryTicks: 10,
	})
	runtimeInstall(t, mismatch, "A", 1, "digest-a1")
	if _, err := mismatch.Boot(); err != nil {
		t.Fatalf("mismatch A trial: %v", err)
	}
	if err := mismatch.ConfirmHealth("A"); err != nil {
		t.Fatalf("mismatch A confirm: %v", err)
	}
	runtimeInstall(t, mismatch, "B", 2, "digest-b2")
	if _, err := mismatch.Boot(); err != nil {
		t.Fatalf("mismatch B trial: %v", err)
	}
	if err := mismatch.ObserveDigest("B", "tampered-b2"); err != nil {
		t.Fatalf("observe mismatch: %v", err)
	}
	data, err := mismatch.Snapshot()
	if err != nil {
		t.Fatalf("mismatch snapshot: %v", err)
	}
	a := runtimeRestore(t, data)
	b := runtimeRestore(t, data)
	aDecision, aErr := a.Boot()
	bDecision, bErr := b.Boot()
	if !reflect.DeepEqual(aDecision, bDecision) || aErr != nil || bErr != nil {
		t.Fatalf("mismatch decisions = %+v/%v and %+v/%v", aDecision, aErr, bDecision, bErr)
	}
	if aDecision.SlotID != "A" || aDecision.Trial || aDecision.Reason != impl.ReasonRollback {
		t.Fatalf("mismatch decision = %+v, want rollback to A", aDecision)
	}
}

func TestRuntimeRollbackNeverBootsTamperedTarget(t *testing.T) {
	gate := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{
		MaxTrialFailures: 1,
		MaxRollbacks:     4,
		MaxRecoveryTicks: 100,
	})
	runtimeInstall(t, gate, "A", 1, "digest-a1")
	if _, err := gate.Boot(); err != nil {
		t.Fatalf("A trial: %v", err)
	}
	if err := gate.ConfirmHealth("A"); err != nil {
		t.Fatalf("A confirm: %v", err)
	}
	runtimeInstall(t, gate, "B", 2, "digest-b2")
	if _, err := gate.Boot(); err != nil {
		t.Fatalf("B trial: %v", err)
	}
	if err := gate.ObserveDigest("A", "tampered-a1"); err != nil {
		t.Fatalf("tamper A observation: %v", err)
	}

	decision, err := gate.Boot()
	runtimeRequireBootError(t, err, impl.ErrNoBootableSlot)
	if !decision.Recovery || decision.SlotID != "" || decision.Trial {
		t.Fatalf("rollback decision with tampered target = %+v", decision)
	}
	if gate.Stats().DigestMismatches != 1 || gate.Stats().Rollbacks != 0 {
		t.Fatalf("stats = %+v, want one mismatch and no unsafe rollback", gate.Stats())
	}
}

func TestRuntimeSnapshotCorruptionRejected(t *testing.T) {
	gate := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{
		MaxTrialFailures: 3,
		MaxRollbacks:     5,
		MaxRecoveryTicks: 50,
	})
	runtimeInstall(t, gate, "A", 7, "digest-a7")
	if _, err := gate.Boot(); err != nil {
		t.Fatalf("trial: %v", err)
	}
	if err := gate.ConfirmHealth("A"); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	for length := 0; length < len(data); length++ {
		probe := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{})
		if err := probe.Restore(data[:length]); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("truncation at %d: %v", length, err)
		}
	}
	for offset := 0; offset < len(data); offset += 13 {
		tampered := append([]byte(nil), data...)
		tampered[offset] ^= 1
		probe := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{})
		if err := probe.Restore(tampered); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("bit flip at %d: %v", offset, err)
		}
	}
	if err := gate.Restore(append(append([]byte(nil), data...), []byte("{}")...)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("trailing payload: %v", err)
	}
	if err := gate.Restore(make([]byte, (1<<20)+1)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("oversized snapshot: %v", err)
	}

	after, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("snapshot after rejected restores: %v", err)
	}
	if !reflect.DeepEqual(after, data) {
		t.Fatalf("rejected restores mutated gate state")
	}
}

func TestRuntimeConcurrentMixedOperations(t *testing.T) {
	gate := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{
		MaxTrialFailures: 3,
		MaxRollbacks:     1 << 20,
		MaxRecoveryTicks: 1 << 20,
	})
	runtimeInstall(t, gate, "A", 1, "digest-a1")
	runtimeInstall(t, gate, "B", 2, "digest-b2")

	const workers = 12
	const operations = 300
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(seed))
			for i := 0; i < operations; i++ {
				switch rng.Intn(10) {
				case 0:
					id := [...]string{"A", "B"}[rng.Intn(2)]
					version := gate.Counter() + rng.Intn(5)
					err := gate.InstallSlot(impl.SlotSpec{
						SlotID: id, Version: version, Digest: fmt.Sprintf("concurrent-%s-%d-%d", id, seed, i),
					})
					if err != nil && !errors.Is(err, impl.ErrSlotBusy) {
						errs <- fmt.Errorf("install: %w", err)
						return
					}
				case 1:
					_, err := gate.Boot()
					if err != nil && !errors.Is(err, impl.ErrNoBootableSlot) &&
						!errors.Is(err, impl.ErrCounterUnavailable) &&
						!errors.Is(err, impl.ErrRecoveryMode) &&
						!errors.Is(err, impl.ErrBootStopped) &&
						!errors.Is(err, impl.ErrPolicyAmbiguous) &&
						!errors.Is(err, impl.ErrRollbackBudget) {
						errs <- fmt.Errorf("boot: %w", err)
						return
					}
				case 2:
					id := [...]string{"A", "B"}[rng.Intn(2)]
					err := gate.ConfirmHealth(id)
					if err != nil && !errors.Is(err, impl.ErrNoTrial) &&
						!errors.Is(err, impl.ErrRecoveryMode) &&
						!errors.Is(err, impl.ErrCounterUnavailable) &&
						!errors.Is(err, impl.ErrBootStopped) &&
						!errors.Is(err, impl.ErrCounterRegression) {
						errs <- fmt.Errorf("confirm: %w", err)
						return
					}
				case 3:
					id := [...]string{"A", "B"}[rng.Intn(2)]
					err := gate.ReportFailure(id)
					if err != nil && !errors.Is(err, impl.ErrNoTrial) &&
						!errors.Is(err, impl.ErrBootStopped) &&
						!errors.Is(err, impl.ErrRollbackBudget) &&
						!errors.Is(err, impl.ErrNoBootableSlot) {
						errs <- fmt.Errorf("failure: %w", err)
						return
					}
				case 4:
					id := [...]string{"A", "B"}[rng.Intn(2)]
					digest := fmt.Sprintf("observed-%s-%d-%d", id, seed, i)
					if rng.Intn(5) == 0 {
						digest = "tampered"
					}
					if err := gate.ObserveDigest(id, digest); err != nil {
						errs <- fmt.Errorf("observe: %w", err)
						return
					}
				case 5:
					if err := gate.AdvanceTo(int64(rng.Intn(1 << 20))); err != nil &&
						!errors.Is(err, impl.ErrTickRegression) {
						errs <- fmt.Errorf("advance: %w", err)
						return
					}
				case 6:
					if err := gate.InvalidateCounter(); err != nil {
						errs <- fmt.Errorf("invalidate: %w", err)
						return
					}
				case 7:
					value := gate.Counter() + rng.Intn(2)
					err := gate.RecoverCounter(value)
					if err != nil && !errors.Is(err, impl.ErrInvalidRequest) &&
						!errors.Is(err, impl.ErrCounterRegression) &&
						!errors.Is(err, impl.ErrBootStopped) {
						errs <- fmt.Errorf("recover: %w", err)
						return
					}
				case 8:
					data, err := gate.Snapshot()
					if err != nil {
						errs <- fmt.Errorf("snapshot: %w", err)
						return
					}
					if err := gate.Restore(data); err != nil {
						errs <- fmt.Errorf("restore: %w", err)
						return
					}
				case 9:
					_ = gate.Slots()
					_, _ = gate.Slot("A")
					_ = gate.Stats()
					_ = gate.CounterGeneration()
				}
			}
		}(int64(worker + 1))
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("final snapshot: %v", err)
	}
	restored := runtimeRestore(t, data)
	if restored.Config() != gate.Config() || restored.Stats() != gate.Stats() {
		t.Fatalf("final roundtrip state differs")
	}
	if slots := restored.Slots(); len(slots) > 2 {
		t.Fatalf("restored slots = %d, want <= 2", len(slots))
	}
}

func TestRuntimeRandomizedInvariantSweep(t *testing.T) {
	cfg := impl.AbConfig{MaxTrialFailures: 4, MaxRollbacks: 1 << 20, MaxRecoveryTicks: 1 << 50}
	gate := impl.NewFirmwareAbAntirollbackGate(cfg)
	runtimeInstall(t, gate, "A", 1, "digest-a1")
	runtimeInstall(t, gate, "B", 1, "digest-b1")

	rng := rand.New(rand.NewSource(20261209))
	ticks := int64(0)
	lastCounter := gate.Counter()
	lastGeneration := gate.CounterGeneration()
	for step := 0; step < 20000; step++ {
		id := [...]string{"A", "B"}[rng.Intn(2)]
		switch rng.Intn(11) {
		case 0:
			version := rng.Intn(gate.Counter() + 6)
			err := gate.InstallSlot(impl.SlotSpec{SlotID: id, Version: version, Digest: fmt.Sprintf("digest-%s-%d-%d", id, version, step)})
			if err != nil && !errors.Is(err, impl.ErrSlotBusy) {
				t.Fatalf("step %d install: %v", step, err)
			}
		case 1:
			_, err := gate.Boot()
			if err != nil && !errors.Is(err, impl.ErrNoBootableSlot) &&
				!errors.Is(err, impl.ErrCounterUnavailable) &&
				!errors.Is(err, impl.ErrRecoveryMode) &&
				!errors.Is(err, impl.ErrBootStopped) &&
				!errors.Is(err, impl.ErrPolicyAmbiguous) &&
				!errors.Is(err, impl.ErrRollbackBudget) {
				t.Fatalf("step %d boot: %v", step, err)
			}
		case 2:
			err := gate.ConfirmHealth(id)
			if err != nil && !errors.Is(err, impl.ErrNoTrial) &&
				!errors.Is(err, impl.ErrRecoveryMode) &&
				!errors.Is(err, impl.ErrCounterUnavailable) &&
				!errors.Is(err, impl.ErrBootStopped) &&
				!errors.Is(err, impl.ErrCounterRegression) {
				t.Fatalf("step %d confirm: %v", step, err)
			}
		case 3:
			err := gate.ReportFailure(id)
			if err != nil && !errors.Is(err, impl.ErrNoTrial) &&
				!errors.Is(err, impl.ErrBootStopped) &&
				!errors.Is(err, impl.ErrRollbackBudget) &&
				!errors.Is(err, impl.ErrNoBootableSlot) {
				t.Fatalf("step %d failure: %v", step, err)
			}
		case 4:
			slot, _ := gate.Slot(id)
			digest := slot.Digest
			if rng.Intn(4) == 0 {
				digest = "tampered"
			}
			if err := gate.ObserveDigest(id, digest); err != nil {
				t.Fatalf("step %d observe: %v", step, err)
			}
		case 5:
			ticks += int64(rng.Intn(7))
			if err := gate.AdvanceTo(ticks); err != nil {
				t.Fatalf("step %d advance: %v", step, err)
			}
		case 6:
			if err := gate.InvalidateCounter(); err != nil {
				t.Fatalf("step %d invalidate: %v", step, err)
			}
		case 7:
			value := gate.Counter()
			if rng.Intn(3) == 0 {
				value += rng.Intn(3)
			} else {
				value -= rng.Intn(2)
			}
			if value < 0 {
				value = 0
			}
			err := gate.RecoverCounter(value)
			if err != nil && !errors.Is(err, impl.ErrInvalidRequest) &&
				!errors.Is(err, impl.ErrCounterRegression) &&
				!errors.Is(err, impl.ErrBootStopped) {
				t.Fatalf("step %d recover: %v", step, err)
			}
		case 8:
			data, err := gate.Snapshot()
			if err != nil {
				t.Fatalf("step %d snapshot: %v", step, err)
			}
			clone := runtimeRestore(t, data)
			if clone.Config() != gate.Config() || clone.Stats() != gate.Stats() ||
				clone.Counter() != gate.Counter() || clone.CounterGeneration() != gate.CounterGeneration() {
				t.Fatalf("step %d snapshot roundtrip differs", step)
			}
		case 9:
			if data, err := gate.Snapshot(); err != nil || len(data) == 0 {
				t.Fatalf("step %d snapshot boundary: %v", step, err)
			}
		case 10:
			_ = gate.Stats()
			_ = gate.CounterGeneration()
			_ = gate.Slots()
		}

		if gate.Counter() < lastCounter || gate.CounterGeneration() < lastGeneration {
			t.Fatalf("step %d protected counter regressed from %d/%d to %d/%d",
				step, lastCounter, lastGeneration, gate.Counter(), gate.CounterGeneration())
		}
		lastCounter = gate.Counter()
		lastGeneration = gate.CounterGeneration()

		slots := gate.Slots()
		if len(slots) > 2 {
			t.Fatalf("step %d returned %d slots", step, len(slots))
		}
		trials := 0
		for _, slot := range slots {
			if slot.Trial {
				trials++
				if slot.Good || slot.NeedsRepair {
					t.Fatalf("step %d invalid trial slot %+v", step, slot)
				}
				if slot.Failed >= cfg.MaxTrialFailures {
					t.Fatalf("step %d trial failures = %d, max %d", step, slot.Failed, cfg.MaxTrialFailures)
				}
			}
		}
		if trials > 1 {
			t.Fatalf("step %d has %d trials", step, trials)
		}
		stats := gate.Stats()
		if stats.Rollbacks > cfg.MaxRollbacks || stats.Boots < 0 || stats.TrialBoots < 0 ||
			stats.Confirmed < 0 || stats.Failures < 0 || stats.DigestMismatches < 0 ||
			stats.CounterAdvances < 0 || stats.RecoveryEnters < 0 || stats.RecoveryExits < 0 ||
			stats.StoppedBoots < 0 {
			t.Fatalf("step %d invalid stats %+v", step, stats)
		}
	}
}

func BenchmarkRuntimeConfirmedBoot(b *testing.B) {
	gate := impl.NewFirmwareAbAntirollbackGate(impl.AbConfig{
		MaxTrialFailures: 3,
		MaxRollbacks:     1000,
		MaxRecoveryTicks: 100,
	})
	if err := gate.InstallSlot(impl.SlotSpec{SlotID: "A", Version: 1, Digest: "digest-a1"}); err != nil {
		b.Fatal(err)
	}
	if _, err := gate.Boot(); err != nil {
		b.Fatal(err)
	}
	if err := gate.ConfirmHealth("A"); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		decision, err := gate.Boot()
		if err != nil || decision.SlotID != "A" || decision.Reason != impl.ReasonBootGood {
			b.Fatalf("boot = %+v, %v", decision, err)
		}
	}
}
