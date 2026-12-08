package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-vuln-08"
)

func acceptanceLargeBudgetConfig() impl.BurstConfig {
	cfg := burstConfig()
	cfg.WindowMs = 60_000
	cfg.MaxCopyBytes = 512 << 20
	cfg.MaxDecoys = 8
	cfg.MaxWindowsPerProcess = 16
	return cfg
}

func recordAcceptanceEvent(t *testing.T, gate *impl.RansomwareWriteBurstGate, event impl.WriteEvent) impl.WriteVerdict {
	t.Helper()
	verdict, err := gate.RecordWrite(event)
	if err != nil && !errors.Is(err, impl.ErrProcessPaused) {
		t.Fatalf("RecordWrite(%s/%s): %v", event.ProcessID, event.Operation, err)
	}
	return verdict
}

func assertBothFrozen(t *testing.T, gate *impl.RansomwareWriteBurstGate, processID string, want bool) {
	t.Helper()
	pause, ok := gate.PauseState(processID)
	if !ok {
		t.Fatalf("PauseState(%s) missing", processID)
	}
	if pause.Paused != want || pause.EgressFrozen != want || pause.Ransomware != want {
		t.Fatalf("pause state for %s = %+v, want frozen=%v", processID, pause, want)
	}
	verdict, ok := gate.ProcessVerdict(processID)
	if !ok {
		t.Fatalf("ProcessVerdict(%s) missing", processID)
	}
	if verdict.Paused != want || verdict.EgressFrozen != want {
		t.Fatalf("verdict freeze flags for %s = %+v, want %v", processID, verdict, want)
	}
}

func TestAcceptanceTripleRecallAndMissingItems(t *testing.T) {
	thresholdSets := []struct {
		entropy int
		rename  int
	}{
		{1000, 2},
		{250, 1},
		{5000, 5},
		{1, 12},
	}
	orders := [][]int{
		{0, 1, 2},
		{0, 2, 1},
		{1, 0, 2},
		{1, 2, 0},
		{2, 0, 1},
		{2, 1, 0},
	}

	ransomCases := 0
	missingCases := 0

	for thresholdIndex, thresholds := range thresholdSets {
		cfg := burstConfig()
		cfg.WindowMs = 100_000
		cfg.EntropyDeltaThreshold = thresholds.entropy
		cfg.RenameRateThreshold = thresholds.rename
		cfg.MaxDecoys = 4
		cfg.MaxWindowsPerProcess = 8
		gate := newBurstGate(t, cfg)
		if err := gate.RegisterDecoy("/decoy/bait", []byte("bait-canary")); err != nil {
			t.Fatal(err)
		}
		if err := gate.RegisterDecoy("/decoy/backup-bait", []byte("second-canary")); err != nil {
			t.Fatal(err)
		}

		for orderIndex, order := range orders {
			processID := fmt.Sprintf("ransom-e%d-o%d", thresholdIndex, orderIndex)
			clock := int64(10)
			stages := map[int][]impl.WriteEvent{
				0: make([]impl.WriteEvent, 0, 2),
				1: make([]impl.WriteEvent, 0, thresholds.rename),
				2: {
					decoyRead(processID, "/decoy/bait", 0),
					{ProcessID: processID, Path: "/decoy/backup-bait", Operation: "decoy_write", TickMs: 0, Content: []byte("touch")},
				},
			}
			for writeIndex := 0; writeIndex < 2; writeIndex++ {
				path := fmt.Sprintf("/accept/%s/write-%d.dat", processID, writeIndex)
				stages[0] = append(stages[0], impl.WriteEvent{
					ProcessID:     processID,
					Path:          path,
					Operation:     "write",
					EntropyBefore: 1000,
					EntropyAfter:  1000 + thresholds.entropy + 250,
					Content:       []byte(fmt.Sprintf("original-%d", writeIndex)),
				})
			}
			for renameIndex := 0; renameIndex < thresholds.rename; renameIndex++ {
				source := fmt.Sprintf("/accept/%s/rename-%d.txt", processID, renameIndex)
				destination := fmt.Sprintf("/accept/%s/rename-%d.locked", processID, renameIndex)
				stages[1] = append(stages[1], renameFile(processID, source, destination, 0))
			}

			for _, stageID := range order {
				for _, event := range stages[stageID] {
					event.TickMs = clock
					clock++
					recordAcceptanceEvent(t, gate, event)
				}
			}
			verdict, ok := gate.ProcessVerdict(processID)
			if !ok || verdict.Decision != impl.DecisionRansomware {
				t.Fatalf("triple case %s verdict=%+v ok=%v", processID, verdict, ok)
			}
			assertBothFrozen(t, gate, processID, true)
			ransomCases++
		}

		missingCategories := []string{
			"entropy_only_compression",
			"entropy_rename_without_decoy",
			"entropy_decoy_without_rename",
			"rename_decoy_without_entropy",
			"rename_only",
			"decoy_only",
		}
		for variant := 0; variant < 5; variant++ {
			for _, category := range missingCategories {
				processID := fmt.Sprintf("missing-e%d-v%d-%s", thresholdIndex, variant, category)
				clock := int64(10)
				record := func(event impl.WriteEvent) {
					event.ProcessID = processID
					event.TickMs = clock
					clock++
					recordAcceptanceEvent(t, gate, event)
				}

				switch category {
				case "entropy_only_compression":
					for index := 0; index < 5; index++ {
						record(impl.WriteEvent{
							Path:          fmt.Sprintf("/accept/%s/compressed-%d.zip", processID, index),
							Operation:     "write",
							EntropyBefore: 1000,
							EntropyAfter:  1000 + thresholds.entropy + 1000,
							Content:       []byte("compressed"),
						})
					}
				case "entropy_rename_without_decoy":
					for index := 0; index < 2; index++ {
						record(impl.WriteEvent{
							Path:          fmt.Sprintf("/accept/%s/data-%d.txt", processID, index),
							Operation:     "write",
							EntropyBefore: 1000,
							EntropyAfter:  1000 + thresholds.entropy + 1000,
							Content:       []byte("original"),
						})
					}
					for index := 0; index < thresholds.rename+1; index++ {
						record(renameFile(
							processID,
							fmt.Sprintf("/accept/%s/data-%d.txt", processID, index%2),
							fmt.Sprintf("/accept/%s/data-%d.locked", processID, index),
							0,
						))
					}
				case "entropy_decoy_without_rename":
					for index := 0; index < 2; index++ {
						record(impl.WriteEvent{
							Path:          fmt.Sprintf("/accept/%s/rewrite-%d.dat", processID, index),
							Operation:     "write",
							EntropyBefore: 1000,
							EntropyAfter:  1000 + thresholds.entropy + 1000,
							Content:       []byte("original"),
						})
					}
					record(decoyRead(processID, "/decoy/bait", 0))
				case "rename_decoy_without_entropy":
					for index := 0; index < 2; index++ {
						record(impl.WriteEvent{
							Path:          fmt.Sprintf("/accept/%s/plain-%d.txt", processID, index),
							Operation:     "write",
							EntropyBefore: 5000,
							EntropyAfter:  5000,
							Content:       []byte("plain"),
						})
					}
					for index := 0; index < thresholds.rename+1; index++ {
						record(renameFile(
							processID,
							fmt.Sprintf("/accept/%s/plain-%d.txt", processID, index%2),
							fmt.Sprintf("/accept/%s/plain-%d.locked", processID, index),
							0,
						))
					}
					record(decoyRead(processID, "/decoy/bait", 0))
				case "rename_only":
					for index := 0; index < thresholds.rename+2; index++ {
						record(renameFile(
							processID,
							fmt.Sprintf("/accept/%s/only-%d.txt", processID, index),
							fmt.Sprintf("/accept/%s/only-%d.locked", processID, index),
							0,
						))
					}
				case "decoy_only":
					record(decoyRead(processID, "/decoy/bait", 0))
					record(impl.WriteEvent{Path: "/decoy/backup-bait", Operation: "decoy_write", Content: []byte("touch")})
				}

				verdict, ok := gate.ProcessVerdict(processID)
				if !ok {
					t.Fatalf("missing case %s profile missing", processID)
				}
				if verdict.Decision == impl.DecisionRansomware || verdict.Paused || verdict.EgressFrozen {
					t.Fatalf("missing case %s falsely reached ransomware: %+v", processID, verdict)
				}
				assertBothFrozen(t, gate, processID, false)
				missingCases++
			}
		}
	}

	t.Logf("acceptance recall: triple_cases=%d all_ransomware=100%%; missing_cases=%d false_positives=0", ransomCases, missingCases)
	if ransomCases != 24 || missingCases != 120 {
		t.Fatalf("unexpected case counts ransom=%d missing=%d", ransomCases, missingCases)
	}
}

func TestAcceptanceBackupBudget512MiBAndGroupRollback(t *testing.T) {
	if testing.Short() {
		t.Skip("large 512 MiB budget rollback check skipped in -short repeated runs")
	}
	cfg := acceptanceLargeBudgetConfig()
	gate := newBurstGate(t, cfg)
	if err := gate.RegisterDecoy("/decoy/bait", []byte("bait")); err != nil {
		t.Fatal(err)
	}

	const fileCount = 32
	const payloadSize = 2 << 20
	payloads := make([][]byte, fileCount)
	for index := range payloads {
		payloads[index] = bytes.Repeat([]byte{byte(index + 1)}, payloadSize)
		path := fmt.Sprintf("/acceptance/512mb/data/file-%03d.dat", index)
		recordEvent(t, gate, impl.WriteEvent{
			ProcessID:     "big-backup-pid",
			Path:          path,
			TickMs:        int64(10 + index),
			Operation:     "write",
			EntropyBefore: 1000,
			EntropyAfter:  4000,
			Content:       payloads[index],
		})
	}
	if stats := gate.Stats(); stats.BackupBytes != fileCount*payloadSize || stats.BackupBytes > cfg.MaxCopyBytes {
		t.Fatalf("backup gauge = %d, want %d and cap %d; stats=%+v", stats.BackupBytes, fileCount*payloadSize, cfg.MaxCopyBytes, stats)
	}
	if backups := gate.Backups("big-backup-pid"); len(backups) != fileCount {
		t.Fatalf("backup count = %d, want %d", len(backups), fileCount)
	}

	recordEvent(t, gate, renameFile("big-backup-pid", "/acceptance/512mb/data/file-000.dat", "/acceptance/512mb/data/file-000.locked", 100))
	recordEvent(t, gate, renameFile("big-backup-pid", "/acceptance/512mb/data/file-001.dat", "/acceptance/512mb/data/file-001.locked", 101))
	recordEvent(t, gate, decoyRead("big-backup-pid", "/decoy/bait", 200))
	assertBothFrozen(t, gate, "big-backup-pid", true)

	result, err := gate.RestoreBatch("big-backup-pid")
	if err != nil {
		t.Fatalf("RestoreBatch: %v", err)
	}
	if len(result.Files) != fileCount || result.TotalBytes != fileCount*payloadSize {
		t.Fatalf("restore group files=%d bytes=%d, want %d/%d", len(result.Files), result.TotalBytes, fileCount, fileCount*payloadSize)
	}
	restoredByPath := make(map[string][]byte, len(result.Files))
	rollbackDir := filepath.Join(t.TempDir(), "rollback")
	if err := os.MkdirAll(rollbackDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, file := range result.Files {
		restoredByPath[file.Path] = file.Content
		realPath := filepath.Join(rollbackDir, filepath.Base(file.Path))
		if err := os.WriteFile(realPath, file.Content, 0o600); err != nil {
			t.Fatalf("write rollback %s: %v", realPath, err)
		}
	}
	for index, expected := range payloads {
		path := fmt.Sprintf("/acceptance/512mb/data/file-%03d.dat", index)
		actual := restoredByPath[path]
		if !bytes.Equal(actual, expected) {
			t.Fatalf("restored payload mismatch for %s: len=%d want=%d", path, len(actual), len(expected))
		}
		realPath := filepath.Join(rollbackDir, fmt.Sprintf("file-%03d.dat", index))
		onDisk, err := os.ReadFile(realPath)
		if err != nil {
			t.Fatalf("read rolled-back file %s: %v", realPath, err)
		}
		if !bytes.Equal(onDisk, expected) {
			t.Fatalf("disk rollback mismatch for %s", realPath)
		}
	}
	if err := gate.ConfirmFalsePositive("big-backup-pid"); err != nil {
		t.Fatalf("ConfirmFalsePositive with complete group: %v", err)
	}
	assertBothFrozen(t, gate, "big-backup-pid", false)
}

func TestAcceptanceConcurrentWorkloadAndSampling(t *testing.T) {
	cfg := burstConfig()
	cfg.MaxCopyBytes = 1 << 20
	gate := newBurstGate(t, cfg)
	if err := gate.RegisterDecoy("/decoy/bait", []byte("bait")); err != nil {
		t.Fatal(err)
	}

	const workers = 64
	const rounds = 4
	pids := make([]string, 0, workers*rounds)
	for worker := 0; worker < workers; worker++ {
		for round := 0; round < rounds; round++ {
			pids = append(pids, fmt.Sprintf("concurrent-%03d-%02d", worker, round))
		}
	}

	stopSampler := make(chan struct{})
	var samplerWG sync.WaitGroup
	var asymmetricSamples atomic.Int64
	samplerWG.Add(1)
	go func() {
		defer samplerWG.Done()
		for {
			select {
			case <-stopSampler:
				return
			default:
			}
			for _, processID := range pids {
				state, ok := gate.PauseState(processID)
				if ok && state.Paused != state.EgressFrozen {
					asymmetricSamples.Add(1)
				}
				_, _ = gate.ProcessVerdict(processID)
				_ = gate.Backups(processID)
				_ = gate.Stats()
			}
		}
	}()

	var workerWG sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		workerWG.Add(1)
		go func(worker int) {
			defer workerWG.Done()
			for round := 0; round < rounds; round++ {
				processID := fmt.Sprintf("concurrent-%03d-%02d", worker, round)
				clock := int64(0)
				for index := 0; index < 6; index++ {
					verdict := recordAcceptanceEvent(t, gate, impl.WriteEvent{
						ProcessID:     processID,
						Path:          fmt.Sprintf("/concurrent/%s/write-%d.dat", processID, index),
						TickMs:        clock,
						Operation:     "write",
						EntropyBefore: 1000,
						EntropyAfter:  4000,
						Content:       []byte(fmt.Sprintf("original-%d", index)),
					})
					clock++
					if verdict.Decision == impl.DecisionRansomware {
						break
					}
				}
				for index := 0; index < 3; index++ {
					recordAcceptanceEvent(t, gate, renameFile(
						processID,
						fmt.Sprintf("/concurrent/%s/write-%d.dat", processID, index),
						fmt.Sprintf("/concurrent/%s/write-%d.locked", processID, index),
						clock,
					))
					clock++
				}
				recordAcceptanceEvent(t, gate, decoyRead(processID, "/decoy/bait", clock))

				verdict, ok := gate.ProcessVerdict(processID)
				if !ok || verdict.Decision != impl.DecisionRansomware {
					t.Errorf("concurrent process %s verdict=%+v ok=%v", processID, verdict, ok)
					continue
				}
				state, _ := gate.PauseState(processID)
				if !state.Paused || !state.EgressFrozen {
					t.Errorf("concurrent process %s freeze=%+v", processID, state)
				}
				result, err := gate.RestoreBatch(processID)
				if err != nil {
					t.Errorf("RestoreBatch %s: %v", processID, err)
					continue
				}
				if len(result.Files) != 6 {
					t.Errorf("RestoreBatch %s files=%d want 6", processID, len(result.Files))
				}
				if err := gate.ConfirmFalsePositive(processID); err != nil {
					t.Errorf("ConfirmFalsePositive %s: %v", processID, err)
				}
			}
		}(worker)
	}
	workerWG.Wait()
	close(stopSampler)
	samplerWG.Wait()

	if asymmetricSamples.Load() != 0 {
		t.Fatalf("observed %d asymmetric write/egress freeze samples", asymmetricSamples.Load())
	}
	stats := gate.Stats()
	if stats.Ransomware != len(pids) || stats.Pauses != len(pids) || stats.Released != len(pids) || stats.Restores != len(pids) {
		t.Fatalf("concurrent stats=%+v want ransom/pauses/released/restores=%d", stats, len(pids))
	}
}

func TestAcceptanceSnapshotRestoreConcurrent(t *testing.T) {
	cfg := burstConfig()
	gate := newBurstGate(t, cfg)
	if err := gate.RegisterDecoy("/decoy/bait", []byte("bait")); err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 16; index++ {
		triggerRansomware(t, gate, fmt.Sprintf("snapshot-concurrent-%02d", index), int64(index*100))
	}
	initialSnapshot, err := gate.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iteration := 0; iteration < 50; iteration++ {
				data, err := gate.Snapshot()
				if err != nil {
					t.Errorf("Snapshot: %v", err)
					return
				}
				if err := gate.Restore(data); err != nil {
					t.Errorf("Restore concurrent snapshot: %v", err)
					return
				}
			}
		}()
	}
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for iteration := 0; iteration < 100; iteration++ {
				_, _ = gate.ProcessVerdict("snapshot-concurrent-00")
				_, _ = gate.PauseState("snapshot-concurrent-00")
				_ = gate.Decoys()
				_ = gate.Stats()
			}
		}()
	}
	wg.Wait()

	if err := gate.Restore(initialSnapshot); err != nil {
		t.Fatalf("restore initial snapshot: %v", err)
	}
	assertBothFrozen(t, gate, "snapshot-concurrent-00", true)
	if decoys := gate.Decoys(); len(decoys) != 1 || decoys[0].ReadHits == 0 {
		t.Fatalf("decoy state after snapshot restore = %+v", decoys)
	}
}

func TestAcceptanceBoundaryEdgesAndCorruptSnapshots(t *testing.T) {
	cfg := burstConfig()
	gate := newBurstGate(t, cfg)

	invalidEvents := []impl.WriteEvent{
		{},
		{ProcessID: "p", Path: ""},
		{ProcessID: "", Path: "/data/a"},
		{ProcessID: "p", Path: "/data/a", TickMs: -1, Operation: "write"},
		{ProcessID: "p", Path: "/data/a", TickMs: 1, Operation: "unknown-op"},
		{ProcessID: "p", Path: "/data/a", TickMs: 1, Operation: "rename"},
	}
	for index, event := range invalidEvents {
		if _, err := gate.RecordWrite(event); !errors.Is(err, impl.ErrInvalidEvent) {
			t.Fatalf("invalid event %d error=%v want ErrInvalidEvent", index, err)
		}
	}
	if err := gate.RegisterDecoy("", []byte("x")); !errors.Is(err, impl.ErrInvalidEvent) {
		t.Fatalf("empty decoy error=%v want ErrInvalidEvent", err)
	}
	if state, ok := gate.PauseState("missing"); ok {
		t.Fatalf("unknown PauseState=%+v ok=true", state)
	}
	if _, err := gate.RestoreBatch("missing"); !errors.Is(err, impl.ErrUnknownProcess) {
		t.Fatalf("RestoreBatch unknown error=%v", err)
	}
	if err := gate.ConfirmFalsePositive("missing"); !errors.Is(err, impl.ErrUnknownProcess) {
		t.Fatalf("Confirm unknown error=%v", err)
	}

	for _, mutate := range []func(*impl.BurstConfig){
		func(c *impl.BurstConfig) { c.WindowMs = 0 },
		func(c *impl.BurstConfig) { c.EntropyDeltaThreshold = -1 },
		func(c *impl.BurstConfig) { c.RenameRateThreshold = 0 },
		func(c *impl.BurstConfig) { c.MaxCopyBytes = 0 },
		func(c *impl.BurstConfig) { c.MaxDecoys = -1 },
		func(c *impl.BurstConfig) { c.MaxWindowsPerProcess = 0 },
	} {
		bad := burstConfig()
		mutate(&bad)
		if _, err := impl.NewRansomwareWriteBurstGate(bad); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("bad config %+v error=%v", bad, err)
		}
	}

	edgeGate := newBurstGate(t, burstConfig())
	recordEvent(t, edgeGate, impl.WriteEvent{
		ProcessID: "window-edge", Path: "/data/zero.txt", TickMs: 0, Operation: "write",
		EntropyBefore: 1000, EntropyAfter: 1800, Content: []byte("zero"),
	})
	if expired := edgeGate.ExpireProfiles(2000); len(expired) != 0 {
		t.Fatalf("expiry at exactly two windows = %v, want empty", expired)
	}
	if expired := edgeGate.ExpireProfiles(2001); len(expired) != 1 || expired[0] != "window-edge" {
		t.Fatalf("expiry after two windows = %v", expired)
	}

	orderGate := newBurstGate(t, func() impl.BurstConfig {
		cfg := burstConfig()
		cfg.WindowMs = 100
		return cfg
	}())
	first := recordEvent(t, orderGate, impl.WriteEvent{
		ProcessID: "order", Path: "/data/a", TickMs: 10, Operation: "write",
		EntropyBefore: 1000, EntropyAfter: 1800, Content: []byte("A"),
	})
	if first.WindowStart != 10 || first.EntropyDelta != 800 {
		t.Fatalf("first ordered verdict=%+v", first)
	}
	second := recordEvent(t, orderGate, impl.WriteEvent{
		ProcessID: "order", Path: "/data/b", TickMs: 250, Operation: "write",
		EntropyBefore: 1000, EntropyAfter: 1400, Content: []byte("B"),
	})
	if second.WindowStart != 210 || second.EntropyDelta != 400 {
		t.Fatalf("rotated verdict=%+v", second)
	}
	late := recordEvent(t, orderGate, impl.WriteEvent{
		ProcessID: "order", Path: "/data/a", TickMs: 20, Operation: "write",
		EntropyBefore: 1000, EntropyAfter: 1500, Content: []byte("A2"),
	})
	if late.WindowStart != 10 || late.EntropyDelta != 1300 {
		t.Fatalf("out-of-order late verdict=%+v, want bucket 10 and aggregate 1300", late)
	}

	setGate := newBurstGate(t, burstConfig())
	recordEvent(t, setGate, renameFile("sets", "/data/a.txt", "/data/a.locked", 1))
	recordEvent(t, setGate, renameFile("sets", "/data/a.txt", "/data/a.locked", 2))
	recordEvent(t, setGate, renameFile("sets", "/data/a.locked", "/data/a.lock", 3))
	verdict, _ := setGate.ProcessVerdict("sets")
	if verdict.RenameCount != 3 || verdict.ExtensionChanges != 2 {
		t.Fatalf("duplicate extension set verdict=%+v, want renames=3 extension set=2", verdict)
	}

	recreateGate := newBurstGate(t, burstConfig())
	recordEvent(t, recreateGate, impl.WriteEvent{ProcessID: "recreate", Path: "/data/x.txt", TickMs: 1, Operation: "delete"})
	recordEvent(t, recreateGate, impl.WriteEvent{
		ProcessID: "recreate", Path: "/data/x.txt", TickMs: 2, Operation: "write",
		EntropyBefore: 10, EntropyAfter: 9000, Content: []byte("rebuilt"),
	})
	verdict, _ = recreateGate.ProcessVerdict("recreate")
	if verdict.DeletesRecreated != 1 {
		t.Fatalf("delete/recreate count=%d want 1; verdict=%+v", verdict.DeletesRecreated, verdict)
	}

	nullGate := newBurstGate(t, burstConfig())
	recordEvent(t, nullGate, impl.WriteEvent{ProcessID: "null-content", Path: "/data/nil", TickMs: 1, Operation: "write"})
	if backups := nullGate.Backups("null-content"); len(backups) != 0 {
		t.Fatalf("nil content produced backups=%+v", backups)
	}
	recordEvent(t, nullGate, impl.WriteEvent{
		ProcessID: "empty-content", Path: "/data/empty", TickMs: 1, Operation: "write", Content: []byte{},
	})
	if backups := nullGate.Backups("empty-content"); len(backups) != 1 || backups[0].SizeBytes != 0 {
		t.Fatalf("empty content backups=%+v", backups)
	}

	oversizeCfg := burstConfig()
	oversizeCfg.MaxCopyBytes = 4
	oversizeGate := newBurstGate(t, oversizeCfg)
	recordEvent(t, oversizeGate, impl.WriteEvent{
		ProcessID: "oversize", Path: "/data/big", TickMs: 1, Operation: "write",
		EntropyBefore: 1, EntropyAfter: 5000, Content: bytes.Repeat([]byte("x"), 8),
	})
	if stats := oversizeGate.Stats(); stats.BackupSkipped != 1 || len(oversizeGate.Backups("oversize")) != 0 {
		t.Fatalf("oversize backup stats=%+v backups=%+v", stats, oversizeGate.Backups("oversize"))
	}

	emptyBackupGate := newBurstGate(t, burstConfig())
	if err := emptyBackupGate.RegisterDecoy("/decoy/bait", []byte("bait")); err != nil {
		t.Fatal(err)
	}
	recordEvent(t, emptyBackupGate, impl.WriteEvent{
		ProcessID: "no-backup", Path: "/data/a", TickMs: 10, Operation: "write",
		EntropyBefore: 1000, EntropyAfter: 4000,
	})
	recordEvent(t, emptyBackupGate, impl.WriteEvent{
		ProcessID: "no-backup", Path: "/data/b", TickMs: 20, Operation: "write",
		EntropyBefore: 1000, EntropyAfter: 4000,
	})
	recordEvent(t, emptyBackupGate, renameFile("no-backup", "/data/a", "/data/a.locked", 30))
	recordEvent(t, emptyBackupGate, renameFile("no-backup", "/data/b", "/data/b.locked", 40))
	recordEvent(t, emptyBackupGate, decoyRead("no-backup", "/decoy/bait", 50))
	assertBothFrozen(t, emptyBackupGate, "no-backup", true)
	if _, err := emptyBackupGate.RestoreBatch("no-backup"); !errors.Is(err, impl.ErrNoBackups) {
		t.Fatalf("RestoreBatch without backups error=%v want ErrNoBackups", err)
	}
	if err := emptyBackupGate.ConfirmFalsePositive("no-backup"); !errors.Is(err, impl.ErrBackupIncomplete) {
		t.Fatalf("Confirm without backups error=%v want ErrBackupIncomplete", err)
	}
	assertBothFrozen(t, emptyBackupGate, "no-backup", true)

	corruptGate := newBurstGate(t, burstConfig())
	if err := corruptGate.RegisterDecoy("/decoy/bait", []byte("bait")); err != nil {
		t.Fatal(err)
	}
	triggerRansomware(t, corruptGate, "corrupt", 10)
	snapshot, err := corruptGate.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(snapshot, &decoded); err != nil {
		t.Fatal(err)
	}
	decoded["version"] = 99
	corruptSnapshot, err := json.Marshal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	if err := corruptGate.Restore(corruptSnapshot); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("version mismatch restore error=%v want ErrBadSnapshot", err)
	}
	if err := corruptGate.Restore([]byte("{not-json")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error=%v want ErrBadSnapshot", err)
	}
	assertBothFrozen(t, corruptGate, "corrupt", true)
}
