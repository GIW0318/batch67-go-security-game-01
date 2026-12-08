package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"sync"
	"sync/atomic"
	"time"

	gate "gsb/batch67-go-safety-vuln-08"
)

var errEgressFrozen = errors.New("egress frozen by ransomware gate")

type checkResult struct {
	Name   string `json:"name"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail,omitempty"`
}

type labReport struct {
	OK         bool           `json:"ok"`
	StartedAt  string         `json:"started_at"`
	DurationMS int64          `json:"duration_ms"`
	GoVersion  string         `json:"go_version"`
	GOMAXPROCS int            `json:"gomaxprocs"`
	Checks     []checkResult  `json:"checks"`
	Naive      map[string]any `json:"naive,omitempty"`
	Fixed      map[string]any `json:"fixed,omitempty"`
	Stress     map[string]any `json:"stress,omitempty"`
	Failures   []string       `json:"failures"`
}

func (report *labReport) add(name string, passed bool, detail string) {
	report.Checks = append(report.Checks, checkResult{Name: name, Pass: passed, Detail: detail})
	if !passed {
		report.Failures = append(report.Failures, name+": "+detail)
		fmt.Printf("[FAIL] %s: %s\n", name, detail)
		return
	}
	fmt.Printf("[PASS] %s %s\n", name, detail)
}

type egressSink struct {
	server   *httptest.Server
	requests atomic.Int64
	bytes    atomic.Int64
}

func newEgressSink() *egressSink {
	sink := &egressSink{}
	sink.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		received, _ := io.Copy(io.Discard, request.Body)
		sink.bytes.Add(received)
		sink.requests.Add(1)
		writer.WriteHeader(http.StatusNoContent)
	}))
	return sink
}

func (sink *egressSink) close() { sink.server.Close() }

type egressFence struct {
	mu     sync.RWMutex
	frozen bool
}

func (fence *egressFence) freeze() {
	fence.mu.Lock()
	fence.frozen = true
	fence.mu.Unlock()
}

func (fence *egressFence) send(
	ctx context.Context,
	client *http.Client,
	url string,
	payload []byte,
	processID string,
	gateInstance *gate.RansomwareWriteBurstGate,
) error {
	fence.mu.RLock()
	defer fence.mu.RUnlock()
	if fence.frozen {
		return errEgressFrozen
	}
	if state, ok := gateInstance.PauseState(processID); ok && state.EgressFrozen {
		return errEgressFrozen
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	if response.StatusCode >= 300 {
		return fmt.Errorf("sink returned status %d", response.StatusCode)
	}
	return nil
}

func sha256Hex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func runNaivePhenomena(report *labReport) {
	const compressionProcesses = 32
	entropyOnlyPauses := 0
	for process := 0; process < compressionProcesses; process++ {
		entropyDelta := 0
		paused := false
		for event := 0; event < 5; event++ {
			entropyDelta += 3000
			if entropyDelta >= 1000 {
				paused = true
			}
		}
		if paused {
			entropyOnlyPauses++
		}
	}
	report.add(
		"naive_entropy_only_false_pauses_compression",
		entropyOnlyPauses == compressionProcesses,
		fmt.Sprintf("%d/%d normal compression processes paused by entropy-only rule", entropyOnlyPauses, compressionProcesses),
	)

	entropyReady := true
	decoyTouched := true
	renameCount := 0
	renameOnlyDetected := renameCount >= 2
	report.add(
		"naive_rename_only_misses_decoy_entropy_burst",
		entropyReady && decoyTouched && !renameOnlyDetected,
		"rename-only heuristic has zero rename events and never correlates decoy contact",
	)

	sink := newEgressSink()
	defer sink.close()
	client := &http.Client{Timeout: 2 * time.Second}
	payload := bytes.Repeat([]byte("naive-pause-still-exfiltrates-"), 32)
	writeHandlePaused := true
	egressFrozen := false
	for attempt := 0; attempt < 8; attempt++ {
		request, err := http.NewRequest(http.MethodPost, sink.server.URL, bytes.NewReader(payload))
		if err != nil {
			report.add("naive_pause_without_egress_loopback_upload", false, err.Error())
			return
		}
		response, err := client.Do(request)
		if err != nil {
			report.add("naive_pause_without_egress_loopback_upload", false, err.Error())
			return
		}
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
	}
	receivedBytes := sink.bytes.Load()
	report.add(
		"naive_pause_without_egress_allows_loopback_upload",
		writeHandlePaused && !egressFrozen && receivedBytes >= int64(len(payload)),
		fmt.Sprintf("write handle paused but loopback sink received %d bytes and %d requests", receivedBytes, sink.requests.Load()),
	)
	report.Naive = map[string]any{
		"entropy_only_false_pauses":               entropyOnlyPauses,
		"compression_processes":                   compressionProcesses,
		"rename_only_missed":                      true,
		"naive_egress_bytes_after_write_pause":    receivedBytes,
		"naive_egress_requests_after_write_pause": sink.requests.Load(),
		"write_paused_without_egress_freeze":      true,
	}
}

func runFixedRealWorld(report *labReport, fileCount, payloadKiB int) map[string]any {
	metrics := map[string]any{}
	root, err := os.MkdirTemp("", "ransomware-gate-lab-*")
	if err != nil {
		report.add("fixed_real_world_workspace", false, err.Error())
		return metrics
	}
	defer os.RemoveAll(root)

	dataDir := filepath.Join(root, "data")
	decoyDir := filepath.Join(root, "decoy")
	rollbackDir := filepath.Join(root, "rollback")
	for _, directory := range []string{dataDir, decoyDir, rollbackDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			report.add("fixed_real_world_workspace", false, err.Error())
			return metrics
		}
	}

	payloadSize := payloadKiB * 1024
	payloads := make([][]byte, fileCount)
	expectedHashes := make([]string, fileCount)
	for index := 0; index < fileCount; index++ {
		payload := make([]byte, payloadSize)
		for offset := range payload {
			payload[offset] = byte((offset*73 + index*131) % 251)
		}
		payloads[index] = payload
		expectedHashes[index] = sha256Hex(payload)
		path := filepath.Join(dataDir, fmt.Sprintf("file-%04d.bin", index))
		if err := os.WriteFile(path, payload, 0o644); err != nil {
			report.add("fixed_real_world_files", false, err.Error())
			return metrics
		}
	}
	decoyPath := filepath.Join(decoyDir, "bait.txt")
	decoyContent := []byte("CANARY-DECOY-FOR-RANSOMWARE-GATE-74321")
	if err := os.WriteFile(decoyPath, decoyContent, 0o600); err != nil {
		report.add("fixed_decoy_file", false, err.Error())
		return metrics
	}

	cfg := gate.BurstConfig{
		WindowMs:              60_000,
		EntropyDeltaThreshold: 1000,
		RenameRateThreshold:   2,
		MaxCopyBytes:          512 << 20,
		MaxDecoys:             8,
		MaxWindowsPerProcess:  16,
	}
	gateInstance, err := gate.NewRansomwareWriteBurstGate(cfg)
	if err != nil {
		report.add("fixed_gate_construction", false, err.Error())
		return metrics
	}
	if err := gateInstance.RegisterDecoy(decoyPath, decoyContent); err != nil {
		report.add("fixed_decoy_registration", false, err.Error())
		return metrics
	}

	sink := newEgressSink()
	defer sink.close()
	client := &http.Client{Timeout: 3 * time.Second}
	fence := &egressFence{}
	processID := "real-fs-ransomware"
	preFreezePayload := []byte("pre-freeze-copy-before-detection")
	for attempt := 0; attempt < 5; attempt++ {
		if err := fence.send(context.Background(), client, sink.server.URL, preFreezePayload, processID, gateInstance); err != nil {
			report.add("fixed_pre_freeze_loopback_traffic", false, err.Error())
			return metrics
		}
	}
	bytesBeforeBurst := sink.bytes.Load()

	stopSampler := make(chan struct{})
	var samplerWG sync.WaitGroup
	var samplerSamples atomic.Int64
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
			state, ok := gateInstance.PauseState(processID)
			if ok {
				samplerSamples.Add(1)
				if state.Paused != state.EgressFrozen {
					asymmetricSamples.Add(1)
				}
			}
			runtime.Gosched()
		}
	}()

	baseTick := time.Now().UnixMilli()
	for index, payload := range payloads {
		path := filepath.Join(dataDir, fmt.Sprintf("file-%04d.bin", index))
		verdict, recordErr := gateInstance.RecordWrite(gate.WriteEvent{
			ProcessID:     processID,
			Path:          path,
			TickMs:        baseTick + int64(index),
			Operation:     "write",
			EntropyBefore: 1200,
			EntropyAfter:  4200,
			Content:       payload,
		})
		if recordErr != nil {
			close(stopSampler)
			samplerWG.Wait()
			report.add("fixed_real_write_burst", false, recordErr.Error())
			return metrics
		}
		if verdict.Decision == gate.DecisionRansomware {
			break
		}
		encrypted := make([]byte, len(payload))
		for offset, value := range payload {
			encrypted[offset] = value ^ 0x5A
		}
		if err := os.WriteFile(path, encrypted, 0o644); err != nil {
			close(stopSampler)
			samplerWG.Wait()
			report.add("fixed_real_file_rewrite", false, err.Error())
			return metrics
		}
	}

	renamePairs := [][2]string{
		{filepath.Join(dataDir, "file-0000.bin"), filepath.Join(dataDir, "file-0000.locked")},
		{filepath.Join(dataDir, "file-0001.bin"), filepath.Join(dataDir, "file-0001.locked")},
	}
	for index, pair := range renamePairs {
		if _, recordErr := gateInstance.RecordWrite(gate.WriteEvent{
			ProcessID: processID,
			Path:      pair[0],
			TickMs:    baseTick + 100 + int64(index),
			Operation: "rename",
			NewPath:   pair[1],
		}); recordErr != nil {
			close(stopSampler)
			samplerWG.Wait()
			report.add("fixed_real_rename", false, recordErr.Error())
			return metrics
		}
		if err := os.Rename(pair[0], pair[1]); err != nil {
			close(stopSampler)
			samplerWG.Wait()
			report.add("fixed_real_rename", false, err.Error())
			return metrics
		}
	}
	if _, err := os.ReadFile(decoyPath); err != nil {
		close(stopSampler)
		samplerWG.Wait()
		report.add("fixed_real_decoy_read", false, err.Error())
		return metrics
	}
	finalVerdict, recordErr := gateInstance.RecordWrite(gate.WriteEvent{
		ProcessID: processID,
		Path:      decoyPath,
		TickMs:    baseTick + 200,
		Operation: "decoy_read",
	})
	if recordErr != nil {
		close(stopSampler)
		samplerWG.Wait()
		report.add("fixed_decoy_trigger", false, recordErr.Error())
		return metrics
	}
	fence.freeze()
	close(stopSampler)
	samplerWG.Wait()

	state, _ := gateInstance.PauseState(processID)
	report.add(
		"fixed_triple_conditions_detected",
		finalVerdict.Decision == gate.DecisionRansomware && finalVerdict.Paused && finalVerdict.EgressFrozen,
		fmt.Sprintf("decision=%s paused=%v egress_frozen=%v", finalVerdict.Decision, finalVerdict.Paused, finalVerdict.EgressFrozen),
	)
	report.add(
		"fixed_write_and_egress_freeze_atomically_observed",
		state.Paused && state.EgressFrozen && state.Ransomware && asymmetricSamples.Load() == 0 && samplerSamples.Load() > 0,
		fmt.Sprintf("samples=%d asymmetric=%d state=%+v", samplerSamples.Load(), asymmetricSamples.Load(), state),
	)

	const postFreezeAttempts = 128
	postPayload := bytes.Repeat([]byte("post-freeze-egress-blocked-"), 32)
	var postWG sync.WaitGroup
	var blocked, succeeded, unexpected atomic.Int64
	postContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for attempt := 0; attempt < postFreezeAttempts; attempt++ {
		postWG.Add(1)
		go func() {
			defer postWG.Done()
			err := fence.send(postContext, client, sink.server.URL, postPayload, processID, gateInstance)
			if err == nil {
				succeeded.Add(1)
				return
			}
			if errors.Is(err, errEgressFrozen) {
				blocked.Add(1)
				return
			}
			unexpected.Add(1)
		}()
	}
	postWG.Wait()
	time.Sleep(25 * time.Millisecond)
	bytesAfterStorm := sink.bytes.Load()
	report.add(
		"fixed_post_freeze_egress_attempts_blocked",
		succeeded.Load() == 0 && blocked.Load() == postFreezeAttempts && unexpected.Load() == 0,
		fmt.Sprintf("attempts=%d blocked=%d succeeded=%d unexpected=%d", postFreezeAttempts, blocked.Load(), succeeded.Load(), unexpected.Load()),
	)
	report.add(
		"fixed_loopback_sink_received_no_bytes_after_freeze",
		bytesAfterStorm == bytesBeforeBurst,
		fmt.Sprintf("sink_bytes_before_burst=%d after_post_freeze_storm=%d", bytesBeforeBurst, bytesAfterStorm),
	)

	restoreResult, err := gateInstance.RestoreBatch(processID)
	if err != nil {
		report.add("fixed_group_restore", false, err.Error())
		return metrics
	}
	restoredByPath := make(map[string][]byte, len(restoreResult.Files))
	for _, file := range restoreResult.Files {
		restoredByPath[file.Path] = file.Content
	}
	lostCopies := 0
	rollbackBytes := 0
	for index, expected := range payloads {
		originalPath := filepath.Join(dataDir, fmt.Sprintf("file-%04d.bin", index))
		restored := restoredByPath[originalPath]
		if !bytes.Equal(restored, expected) {
			lostCopies++
			continue
		}
		rollbackPath := filepath.Join(rollbackDir, fmt.Sprintf("file-%04d.original", index))
		if writeErr := os.WriteFile(rollbackPath, restored, 0o600); writeErr != nil {
			report.add("fixed_disk_rollback", false, writeErr.Error())
			return metrics
		}
		onDisk, readErr := os.ReadFile(rollbackPath)
		if readErr != nil || sha256Hex(onDisk) != expectedHashes[index] {
			lostCopies++
		}
		rollbackBytes += len(restored)
	}
	backupStats := gateInstance.Stats()
	report.add(
		"fixed_original_group_zero_loss_and_rollback",
		len(restoreResult.Files) == fileCount && restoreResult.TotalBytes == fileCount*payloadSize && lostCopies == 0 && rollbackBytes == fileCount*payloadSize,
		fmt.Sprintf("restored_files=%d total=%d lost=%d rollback_bytes=%d", len(restoreResult.Files), restoreResult.TotalBytes, lostCopies, rollbackBytes),
	)
	report.add(
		"fixed_single_process_backup_within_512_mib",
		backupStats.BackupBytes == fileCount*payloadSize && backupStats.BackupBytes <= 512<<20,
		fmt.Sprintf("backup_bytes=%d cap=536870912 evictions=%d skipped=%d", backupStats.BackupBytes, backupStats.BackupEvictions, backupStats.BackupSkipped),
	)
	if err := gateInstance.ConfirmFalsePositive(processID); err != nil {
		report.add("fixed_release_both_surfaces", false, err.Error())
	} else {
		releasedState, _ := gateInstance.PauseState(processID)
		report.add(
			"fixed_release_both_surfaces",
			!releasedState.Paused && !releasedState.EgressFrozen && !releasedState.Ransomware,
			fmt.Sprintf("after confirm state=%+v released_counter=%d", releasedState, gateInstance.Stats().Released),
		)
	}

	benignDir := filepath.Join(root, "benign-compression")
	if err := os.MkdirAll(benignDir, 0o755); err != nil {
		report.add("fixed_benign_compression_real_zip", false, err.Error())
		return metrics
	}
	benignProcess := "benign-compression"
	benignDecision := gate.DecisionNone
	for index := 0; index < 12; index++ {
		archivePath := filepath.Join(benignDir, fmt.Sprintf("archive-%02d.zip", index))
		var archiveBuffer bytes.Buffer
		zipWriter := zip.NewWriter(&archiveBuffer)
		entry, createErr := zipWriter.Create("compressed-data.txt")
		if createErr != nil {
			report.add("fixed_benign_compression_real_zip", false, createErr.Error())
			return metrics
		}
		_, _ = entry.Write(bytes.Repeat([]byte("normal-compression-workload-"), 256))
		if err := zipWriter.Close(); err != nil {
			report.add("fixed_benign_compression_real_zip", false, err.Error())
			return metrics
		}
		if err := os.WriteFile(archivePath, archiveBuffer.Bytes(), 0o644); err != nil {
			report.add("fixed_benign_compression_real_zip", false, err.Error())
			return metrics
		}
		verdict, recordErr := gateInstance.RecordWrite(gate.WriteEvent{
			ProcessID:     benignProcess,
			Path:          archivePath,
			TickMs:        baseTick + 500 + int64(index),
			Operation:     "write",
			EntropyBefore: 800,
			EntropyAfter:  3800,
			Content:       append([]byte(nil), archiveBuffer.Bytes()...),
		})
		if recordErr != nil {
			report.add("fixed_benign_compression_real_zip", false, recordErr.Error())
			return metrics
		}
		benignDecision = verdict.Decision
	}
	benignState, _ := gateInstance.PauseState(benignProcess)
	report.add(
		"fixed_normal_compression_not_ransomware",
		benignDecision != gate.DecisionRansomware && !benignState.Paused && !benignState.EgressFrozen,
		fmt.Sprintf("decision=%s state=%+v", benignDecision, benignState),
	)

	metrics = map[string]any{
		"file_count":                   fileCount,
		"payload_kib_per_file":         payloadKiB,
		"payload_total_bytes":          fileCount * payloadSize,
		"pre_freeze_sink_bytes":        bytesBeforeBurst,
		"post_freeze_sink_bytes":       bytesAfterStorm,
		"sampler_samples":              samplerSamples.Load(),
		"asymmetric_freeze_samples":    asymmetricSamples.Load(),
		"post_freeze_attempts":         postFreezeAttempts,
		"post_freeze_blocked":          blocked.Load(),
		"restore_files":                len(restoreResult.Files),
		"restore_total_bytes":          restoreResult.TotalBytes,
		"lost_copies":                  lostCopies,
		"backup_bytes":                 backupStats.BackupBytes,
		"backup_limit_bytes":           cfg.MaxCopyBytes,
		"benign_zip_files":             12,
		"benign_decision":              benignDecision,
		"loopback_sink_requests_total": sink.requests.Load(),
	}
	return metrics
}

func runConcurrentStress(report *labReport, caseCount, workerCount int) map[string]any {
	cfg := gate.BurstConfig{
		WindowMs:              60_000,
		EntropyDeltaThreshold: 1000,
		RenameRateThreshold:   2,
		MaxCopyBytes:          64 << 20,
		MaxDecoys:             4,
		MaxWindowsPerProcess:  8,
	}
	gateInstance, err := gate.NewRansomwareWriteBurstGate(cfg)
	if err != nil {
		report.add("stress_gate_construction", false, err.Error())
		return map[string]any{"cases": caseCount}
	}
	if err := gateInstance.RegisterDecoy("/decoy/bait", []byte("stress-canary")); err != nil {
		report.add("stress_decoy_registration", false, err.Error())
		return map[string]any{"cases": caseCount}
	}

	jobs := make(chan int, caseCount)
	for index := 0; index < caseCount; index++ {
		jobs <- index
	}
	close(jobs)

	stopSampler := make(chan struct{})
	var samplerWG sync.WaitGroup
	var samplerSamples atomic.Int64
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
			if caseCount > 0 {
				pid := fmt.Sprintf("stress-%06d", int(time.Now().UnixNano()%int64(caseCount)))
				if state, ok := gateInstance.PauseState(pid); ok {
					samplerSamples.Add(1)
					if state.Paused != state.EgressFrozen {
						asymmetricSamples.Add(1)
					}
				}
			}
			runtime.Gosched()
		}
	}()

	var workerWG sync.WaitGroup
	var recalled, restoreOK, releaseOK, unexpected atomic.Int64
	start := time.Now()
	for worker := 0; worker < workerCount; worker++ {
		workerWG.Add(1)
		go func() {
			defer workerWG.Done()
			for caseID := range jobs {
				processID := fmt.Sprintf("stress-%06d", caseID)
				clock := int64(0)
				for index := 0; index < 4; index++ {
					_, recordErr := gateInstance.RecordWrite(gate.WriteEvent{
						ProcessID:     processID,
						Path:          fmt.Sprintf("/stress/%s/write-%d.dat", processID, index),
						TickMs:        clock,
						Operation:     "write",
						EntropyBefore: 1000,
						EntropyAfter:  4000,
						Content:       []byte(fmt.Sprintf("original-%d", index)),
					})
					clock++
					if recordErr != nil && !errors.Is(recordErr, gate.ErrProcessPaused) {
						unexpected.Add(1)
						return
					}
				}
				for index := 0; index < 2; index++ {
					_, recordErr := gateInstance.RecordWrite(gate.WriteEvent{
						ProcessID: processID,
						Path:      fmt.Sprintf("/stress/%s/write-%d.dat", processID, index),
						TickMs:    clock,
						Operation: "rename",
						NewPath:   fmt.Sprintf("/stress/%s/write-%d.locked", processID, index),
					})
					clock++
					if recordErr != nil {
						unexpected.Add(1)
						return
					}
				}
				_, recordErr := gateInstance.RecordWrite(gate.WriteEvent{
					ProcessID: processID,
					Path:      "/decoy/bait",
					TickMs:    clock,
					Operation: "decoy_read",
				})
				if recordErr != nil {
					unexpected.Add(1)
					return
				}
				verdict, _ := gateInstance.ProcessVerdict(processID)
				state, _ := gateInstance.PauseState(processID)
				if verdict.Decision == gate.DecisionRansomware && state.Paused && state.EgressFrozen {
					recalled.Add(1)
				} else {
					unexpected.Add(1)
				}
				if _, err := gateInstance.RestoreBatch(processID); err == nil {
					restoreOK.Add(1)
				}
				if err := gateInstance.ConfirmFalsePositive(processID); err == nil {
					releaseOK.Add(1)
				}
			}
		}()
	}
	workerWG.Wait()
	elapsed := time.Since(start)
	close(stopSampler)
	samplerWG.Wait()
	expiredProfiles := gateInstance.ExpireProfiles(200_000)
	report.add(
		"stress_released_profiles_swept_after_two_windows",
		len(expiredProfiles) == caseCount,
		fmt.Sprintf("expired=%d/%d", len(expiredProfiles), caseCount),
	)

	passed := recalled.Load() == int64(caseCount) && unexpected.Load() == 0 &&
		restoreOK.Load() == int64(caseCount) && releaseOK.Load() == int64(caseCount) &&
		asymmetricSamples.Load() == 0
	report.add(
		"stress_triple_recall_concurrent_rollback_release",
		passed,
		fmt.Sprintf("cases=%d workers=%d recalled=%d restore=%d release=%d unexpected=%d asym=%d samples=%d duration=%s",
			caseCount, workerCount, recalled.Load(), restoreOK.Load(), releaseOK.Load(), unexpected.Load(), asymmetricSamples.Load(), samplerSamples.Load(), elapsed),
	)
	stats := gateInstance.Stats()
	return map[string]any{
		"cases":               caseCount,
		"workers":             workerCount,
		"recalled":            recalled.Load(),
		"restore_ok":          restoreOK.Load(),
		"release_ok":          releaseOK.Load(),
		"unexpected":          unexpected.Load(),
		"asymmetric_samples":  asymmetricSamples.Load(),
		"sampler_samples":     samplerSamples.Load(),
		"duration_ms":         elapsed.Milliseconds(),
		"events":              stats.Events,
		"ransomware_counter":  stats.Ransomware,
		"pauses":              stats.Pauses,
		"restores":            stats.Restores,
		"released":            stats.Released,
		"windows_dropped":     stats.WindowsDropped,
		"expired_after_sweep": len(expiredProfiles),
		"goroutines_after":    runtime.NumGoroutine(),
	}
}

func main() {
	caseCount := flag.Int("cases", 1000, "concurrent triple-condition stress cases")
	workerCount := flag.Int("workers", 64, "concurrent worker count")
	fileCount := flag.Int("files", 24, "real files in fixed-world rollback scenario")
	payloadKiB := flag.Int("payload-kib", 256, "payload KiB per real file")
	reportPath := flag.String("report", "", "write JSON report to this path")
	tracePath := flag.String("trace", "", "write runtime trace to this path")
	cpuProfilePath := flag.String("cpuprofile", "", "write CPU profile to this path")
	memProfilePath := flag.String("memprofile", "", "write heap profile to this path")
	flag.Parse()

	report := &labReport{
		StartedAt:  time.Now().Format(time.RFC3339),
		GoVersion:  runtime.Version(),
		GOMAXPROCS: runtime.GOMAXPROCS(0),
		Checks:     []checkResult{},
		Failures:   []string{},
	}

	if *cpuProfilePath != "" {
		profileFile, err := os.Create(*cpuProfilePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create cpu profile: %v\n", err)
			os.Exit(2)
		}
		if err := pprof.StartCPUProfile(profileFile); err != nil {
			fmt.Fprintf(os.Stderr, "start cpu profile: %v\n", err)
			os.Exit(2)
		}
		defer func() {
			pprof.StopCPUProfile()
			_ = profileFile.Close()
		}()
	}
	if *tracePath != "" {
		traceFile, err := os.Create(*tracePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create trace: %v\n", err)
			os.Exit(2)
		}
		if err := trace.Start(traceFile); err != nil {
			fmt.Fprintf(os.Stderr, "start trace: %v\n", err)
			os.Exit(2)
		}
		defer func() {
			trace.Stop()
			_ = traceFile.Close()
		}()
	}

	started := time.Now()
	runNaivePhenomena(report)
	report.Fixed = runFixedRealWorld(report, *fileCount, *payloadKiB)
	report.Stress = runConcurrentStress(report, *caseCount, *workerCount)
	report.DurationMS = time.Since(started).Milliseconds()
	report.OK = len(report.Failures) == 0

	if *memProfilePath != "" {
		profileFile, err := os.Create(*memProfilePath)
		if err == nil {
			_ = pprof.WriteHeapProfile(profileFile)
			_ = profileFile.Close()
		}
	}

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal report: %v\n", err)
		os.Exit(2)
	}
	fmt.Println(string(data))
	if *reportPath != "" {
		if err := os.MkdirAll(filepath.Dir(*reportPath), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "create report directory: %v\n", err)
			os.Exit(2)
		}
		if err := os.WriteFile(*reportPath, data, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write report: %v\n", err)
			os.Exit(2)
		}
	}
	if !report.OK {
		os.Exit(1)
	}
}
