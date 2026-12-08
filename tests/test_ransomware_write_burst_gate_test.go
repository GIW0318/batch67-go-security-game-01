package task

import (
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-vuln-08"
)

func burstConfig() impl.BurstConfig {
	return impl.BurstConfig{
		WindowMs:              1000,
		EntropyDeltaThreshold: 1000,
		RenameRateThreshold:   2,
		MaxCopyBytes:          1024,
		MaxDecoys:             2,
		MaxWindowsPerProcess:  4,
	}
}

func newBurstGate(t *testing.T, cfg impl.BurstConfig) *impl.RansomwareWriteBurstGate {
	t.Helper()
	gate, err := impl.NewRansomwareWriteBurstGate(cfg)
	if err != nil {
		t.Fatalf("NewRansomwareWriteBurstGate: %v", err)
	}
	if gate == nil {
		t.Fatal("NewRansomwareWriteBurstGate returned nil")
	}
	return gate
}

func recordEvent(t *testing.T, gate *impl.RansomwareWriteBurstGate, event impl.WriteEvent) impl.WriteVerdict {
	t.Helper()
	verdict, err := gate.RecordWrite(event)
	if err != nil {
		t.Fatalf("RecordWrite(%s %s): %v", event.ProcessID, event.Operation, err)
	}
	return verdict
}

func highEntropyWrite(processID string, path string, tick int64, content string) impl.WriteEvent {
	return impl.WriteEvent{ProcessID: processID, Path: path, TickMs: tick, Operation: "write", EntropyBefore: 1000, EntropyAfter: 4000, Content: []byte(content)}
}

func renameFile(processID string, path string, newPath string, tick int64) impl.WriteEvent {
	return impl.WriteEvent{ProcessID: processID, Path: path, TickMs: tick, Operation: "rename", NewPath: newPath}
}

func decoyRead(processID string, path string, tick int64) impl.WriteEvent {
	return impl.WriteEvent{ProcessID: processID, Path: path, TickMs: tick, Operation: "decoy_read"}
}

func triggerRansomware(t *testing.T, gate *impl.RansomwareWriteBurstGate, processID string, base int64) {
	t.Helper()
	recordEvent(t, gate, highEntropyWrite(processID, "/data/a.txt", base, "AAAA"))
	recordEvent(t, gate, highEntropyWrite(processID, "/data/b.txt", base+10, "BBBB"))
	recordEvent(t, gate, renameFile(processID, "/data/a.txt", "/data/a.locked", base+20))
	recordEvent(t, gate, renameFile(processID, "/data/b.txt", "/data/b.locked", base+30))
	recordEvent(t, gate, decoyRead(processID, "/decoy/bait", base+40))
}

func TestBurstConfigValidation(t *testing.T) {
	if _, err := impl.NewRansomwareWriteBurstGate(burstConfig()); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	bad := burstConfig()
	bad.WindowMs = 0
	if _, err := impl.NewRansomwareWriteBurstGate(bad); !errors.Is(err, impl.ErrInvalidConfig) {
		t.Fatalf("zero window error = %v, want ErrInvalidConfig", err)
	}
}

func TestDecoyRegistrationBudgets(t *testing.T) {
	cfg := burstConfig()
	cfg.MaxDecoys = 1
	gate := newBurstGate(t, cfg)
	if err := gate.RegisterDecoy("/decoy/a", []byte("a")); err != nil {
		t.Fatalf("RegisterDecoy: %v", err)
	}
	if err := gate.RegisterDecoy("/decoy/a", []byte("a")); !errors.Is(err, impl.ErrDuplicateDecoy) {
		t.Fatalf("duplicate decoy error = %v, want ErrDuplicateDecoy", err)
	}
	if err := gate.RegisterDecoy("/decoy/b", []byte("b")); !errors.Is(err, impl.ErrDecoyBudget) {
		t.Fatalf("decoy budget error = %v, want ErrDecoyBudget", err)
	}
	decoys := gate.Decoys()
	if len(decoys) != 1 || decoys[0].Path != "/decoy/a" || decoys[0].Digest == "" {
		t.Fatalf("decoys = %+v", decoys)
	}
}

func TestEntropyOnlyIsSuspiciousNotPaused(t *testing.T) {
	gate := newBurstGate(t, burstConfig())
	verdict := recordEvent(t, gate, highEntropyWrite("p1", "/data/a.txt", 10, "AAAA"))
	if verdict.Decision != impl.DecisionSuspicious || verdict.Paused {
		t.Fatalf("verdict = %+v, want suspicious without pause", verdict)
	}
	if verdict.EntropyDelta != 3000 {
		t.Fatalf("entropy delta = %d, want 3000", verdict.EntropyDelta)
	}
}

func TestCompressionDoesNotBecomeRansomware(t *testing.T) {
	gate := newBurstGate(t, burstConfig())
	for index := 0; index < 3; index++ {
		recordEvent(t, gate, highEntropyWrite("p1", "/data/file"+string(rune('a'+index))+".zip", int64(10+index), "contents"))
	}
	verdict, ok := gate.ProcessVerdict("p1")
	if !ok {
		t.Fatal("profile missing")
	}
	if verdict.Decision == impl.DecisionRansomware || verdict.Paused {
		t.Fatalf("compression verdict = %+v, want no ransomware pause", verdict)
	}
	if pause, _ := gate.PauseState("p1"); pause.Paused || pause.EgressFrozen {
		t.Fatalf("compression pause state = %+v", pause)
	}
}

func TestEntropyAndRenamesHighConfidenceWithoutPause(t *testing.T) {
	gate := newBurstGate(t, burstConfig())
	recordEvent(t, gate, highEntropyWrite("p1", "/data/a.txt", 10, "AAAA"))
	recordEvent(t, gate, highEntropyWrite("p1", "/data/b.txt", 20, "BBBB"))
	recordEvent(t, gate, renameFile("p1", "/data/a.txt", "/data/a.locked", 30))
	recordEvent(t, gate, renameFile("p1", "/data/b.txt", "/data/b.locked", 40))
	verdict, _ := gate.ProcessVerdict("p1")
	if verdict.Decision != impl.DecisionHighConfidence || verdict.Paused {
		t.Fatalf("verdict = %+v, want high confidence without pause", verdict)
	}
}

func TestAllThreeConditionsPauseWritesAndEgress(t *testing.T) {
	gate := newBurstGate(t, burstConfig())
	if err := gate.RegisterDecoy("/decoy/bait", []byte("bait")); err != nil {
		t.Fatalf("RegisterDecoy: %v", err)
	}
	triggerRansomware(t, gate, "p1", 10)
	verdict, _ := gate.ProcessVerdict("p1")
	if verdict.Decision != impl.DecisionRansomware || !verdict.Paused || !verdict.EgressFrozen {
		t.Fatalf("verdict = %+v, want ransomware with pause", verdict)
	}
	pause, _ := gate.PauseState("p1")
	if !pause.Paused || !pause.EgressFrozen || !pause.Ransomware {
		t.Fatalf("pause state = %+v", pause)
	}
	if stats := gate.Stats(); stats.Pauses != 1 || stats.Ransomware != 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestDecoyReadAloneRaisesPrioritySignal(t *testing.T) {
	gate := newBurstGate(t, burstConfig())
	if err := gate.RegisterDecoy("/decoy/bait", []byte("bait")); err != nil {
		t.Fatalf("RegisterDecoy: %v", err)
	}
	verdict := recordEvent(t, gate, decoyRead("p1", "/decoy/bait", 10))
	if verdict.Signal != impl.SignalDecoyPriority || verdict.Decision != impl.DecisionNone {
		t.Fatalf("verdict = %+v, want decoy priority signal without ransomware", verdict)
	}
	if pause, _ := gate.PauseState("p1"); pause.Paused || pause.EgressFrozen {
		t.Fatalf("decoy read paused process: %+v", pause)
	}
}

func TestPausedProcessRejectsFurtherWrites(t *testing.T) {
	gate := newBurstGate(t, burstConfig())
	if err := gate.RegisterDecoy("/decoy/bait", []byte("bait")); err != nil {
		t.Fatalf("RegisterDecoy: %v", err)
	}
	triggerRansomware(t, gate, "p1", 10)
	_, err := gate.RecordWrite(highEntropyWrite("p1", "/data/c.txt", 100, "CCCC"))
	if !errors.Is(err, impl.ErrProcessPaused) {
		t.Fatalf("write after pause error = %v, want ErrProcessPaused", err)
	}
}

func TestRestoreBatchReturnsOriginalContents(t *testing.T) {
	gate := newBurstGate(t, burstConfig())
	if err := gate.RegisterDecoy("/decoy/bait", []byte("bait")); err != nil {
		t.Fatalf("RegisterDecoy: %v", err)
	}
	triggerRansomware(t, gate, "p1", 10)
	result, err := gate.RestoreBatch("p1")
	if err != nil {
		t.Fatalf("RestoreBatch: %v", err)
	}
	if len(result.Files) != 2 || result.TotalBytes != 8 {
		t.Fatalf("restore result = %+v", result)
	}
	contents := map[string]string{}
	for _, file := range result.Files {
		contents[file.Path] = string(file.Content)
	}
	if contents["/data/a.txt"] != "AAAA" || contents["/data/b.txt"] != "BBBB" {
		t.Fatalf("restored contents = %+v", contents)
	}
}

func TestConfirmFalsePositiveRequiresIntactBackups(t *testing.T) {
	cfg := burstConfig()
	cfg.MaxCopyBytes = 6
	gate := newBurstGate(t, cfg)
	if err := gate.RegisterDecoy("/decoy/bait", []byte("bait")); err != nil {
		t.Fatalf("RegisterDecoy: %v", err)
	}
	triggerRansomware(t, gate, "p1", 10)
	if err := gate.ConfirmFalsePositive("p1"); !errors.Is(err, impl.ErrBackupIncomplete) {
		t.Fatalf("confirm with evicted backup error = %v, want ErrBackupIncomplete", err)
	}
	if pause, _ := gate.PauseState("p1"); !pause.Paused {
		t.Fatal("incomplete confirm released the pause")
	}
}

func TestConfirmFalsePositiveReleasesBothFrozenSurfaces(t *testing.T) {
	gate := newBurstGate(t, burstConfig())
	if err := gate.RegisterDecoy("/decoy/bait", []byte("bait")); err != nil {
		t.Fatalf("RegisterDecoy: %v", err)
	}
	triggerRansomware(t, gate, "p1", 10)
	if err := gate.ConfirmFalsePositive("p1"); err != nil {
		t.Fatalf("ConfirmFalsePositive: %v", err)
	}
	pause, _ := gate.PauseState("p1")
	if pause.Paused || pause.EgressFrozen {
		t.Fatalf("pause state after release = %+v", pause)
	}
	if stats := gate.Stats(); stats.Released != 1 {
		t.Fatalf("released = %d, want 1", stats.Released)
	}
	if _, err := gate.RecordWrite(highEntropyWrite("p1", "/data/c.txt", 100, "CCCC")); err != nil {
		t.Fatalf("write after release: %v", err)
	}
}

func TestBackupBudgetEvictsOldestCopy(t *testing.T) {
	cfg := burstConfig()
	cfg.MaxCopyBytes = 6
	gate := newBurstGate(t, cfg)
	recordEvent(t, gate, highEntropyWrite("p1", "/data/a.txt", 10, "AAAA"))
	recordEvent(t, gate, highEntropyWrite("p1", "/data/b.txt", 20, "BBBB"))
	backups := gate.Backups("p1")
	if len(backups) != 1 || backups[0].Path != "/data/b.txt" {
		t.Fatalf("backups = %+v, want only the newest", backups)
	}
	if stats := gate.Stats(); stats.BackupEvictions != 1 || stats.BackupBytes != 4 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestWindowRotationResetsCounters(t *testing.T) {
	cfg := burstConfig()
	cfg.WindowMs = 100
	gate := newBurstGate(t, cfg)
	first := impl.WriteEvent{ProcessID: "p1", Path: "/data/a.txt", TickMs: 10, Operation: "write", EntropyBefore: 1000, EntropyAfter: 1800, Content: []byte("AAAA")}
	verdict := recordEvent(t, gate, first)
	if verdict.WindowStart != 10 || verdict.EntropyDelta != 800 {
		t.Fatalf("first verdict = %+v", verdict)
	}
	second := impl.WriteEvent{ProcessID: "p1", Path: "/data/b.txt", TickMs: 250, Operation: "write", EntropyBefore: 1000, EntropyAfter: 1400, Content: []byte("BBBB")}
	verdict = recordEvent(t, gate, second)
	if verdict.WindowStart != 210 || verdict.EntropyDelta != 400 {
		t.Fatalf("rotated verdict = %+v, want window 210 and delta 400", verdict)
	}
	if verdict.Decision != impl.DecisionNone {
		t.Fatalf("decision after rotation = %q, want none", verdict.Decision)
	}
}

func TestExpireProfilesSkipsPausedProcess(t *testing.T) {
	gate := newBurstGate(t, burstConfig())
	if err := gate.RegisterDecoy("/decoy/bait", []byte("bait")); err != nil {
		t.Fatalf("RegisterDecoy: %v", err)
	}
	recordEvent(t, gate, highEntropyWrite("idle", "/data/idle.txt", 10, "IDLE"))
	triggerRansomware(t, gate, "locked", 20)
	expired := gate.ExpireProfiles(5000)
	if len(expired) != 1 || expired[0] != "idle" {
		t.Fatalf("expired = %+v, want only idle", expired)
	}
	if _, ok := gate.ProcessVerdict("idle"); ok {
		t.Fatal("idle profile survived expiry")
	}
	if pause, ok := gate.PauseState("locked"); !ok || !pause.Paused {
		t.Fatalf("paused profile expired: %+v ok=%v", pause, ok)
	}
}

func TestSnapshotRestoreKeepsPauseAndDecoys(t *testing.T) {
	gate := newBurstGate(t, burstConfig())
	if err := gate.RegisterDecoy("/decoy/bait", []byte("bait")); err != nil {
		t.Fatalf("RegisterDecoy: %v", err)
	}
	triggerRansomware(t, gate, "p1", 10)
	snapshot, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if err := gate.Restore(snapshot); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	pause, ok := gate.PauseState("p1")
	if !ok || !pause.Paused || !pause.EgressFrozen {
		t.Fatalf("restored pause = %+v ok=%v", pause, ok)
	}
	if decoys := gate.Decoys(); len(decoys) != 1 || decoys[0].Path != "/decoy/bait" {
		t.Fatalf("restored decoys = %+v", decoys)
	}
	if verdict, _ := gate.ProcessVerdict("p1"); verdict.Decision != impl.DecisionRansomware {
		t.Fatalf("restored verdict = %+v", verdict)
	}
	if _, err := gate.RecordWrite(highEntropyWrite("p1", "/data/c.txt", 100, "CCCC")); !errors.Is(err, impl.ErrProcessPaused) {
		t.Fatalf("write after restore error = %v, want ErrProcessPaused", err)
	}
	if err := gate.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("empty restore error = %v, want ErrBadSnapshot", err)
	}
}
