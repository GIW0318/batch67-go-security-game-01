package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	rttrace "runtime/trace"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-auth-09"
)

const acceptanceSchema = "uid74275-cmp-enrollment-acceptance/v1"

type Check struct {
	Pass    bool           `json:"pass"`
	Detail  string         `json:"detail,omitempty"`
	Metrics map[string]any `json:"metrics,omitempty"`
}

type Report struct {
	Schema     string           `json:"schema"`
	StartedAt  time.Time        `json:"started_at"`
	FinishedAt time.Time        `json:"finished_at"`
	DurationMS int64            `json:"duration_ms"`
	Config     impl.CmpConfig   `json:"config"`
	Thresholds map[string]any   `json:"thresholds"`
	Checks     map[string]Check `json:"checks"`
	TracePath  string           `json:"trace_path,omitempty"`
	Snapshot   string           `json:"snapshot_path,omitempty"`
	Pass       bool             `json:"pass"`
}

type traceLogger struct {
	mu sync.Mutex
	f  *os.File
}

func newTraceLogger(path string) (*traceLogger, error) {
	if path == "" {
		return &traceLogger{}, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	return &traceLogger{f: f}, nil
}

func (t *traceLogger) Log(kind string, fields map[string]any) {
	if t == nil || t.f == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	record := map[string]any{"timestamp": time.Now().UTC().Format(time.RFC3339Nano), "kind": kind}
	for key, value := range fields {
		record[key] = value
	}
	_ = json.NewEncoder(t.f).Encode(record)
}

func (t *traceLogger) Close() {
	if t != nil && t.f != nil {
		_ = t.f.Close()
	}
}

func targetConfig() impl.CmpConfig {
	return impl.CmpConfig{
		TransactionTTL:      3600,
		NonceWindow:         65536,
		MaxOpenTransactions: 4096,
		TombstoneRetention:  600,
		MaxPolls:            64,
	}
}

func enrollmentRequest(s *impl.CmpEnrollmentTransaction, id, nonce, digest, subject string) impl.EnrollmentRequest {
	return impl.EnrollmentRequest{
		TransactionID:   id,
		SenderNonce:     nonce,
		ProtectedHeader: s.ProtectedHeader(id, nonce),
		RequestDigest:   digest,
		Subject:         subject,
	}
}

func pollRequest(s *impl.CmpEnrollmentTransaction, id, nonce string) impl.PollRequest {
	return impl.PollRequest{
		TransactionID:   id,
		SenderNonce:     nonce,
		ProtectedHeader: s.ProtectedHeader(id, nonce),
	}
}

func confirmRequest(s *impl.CmpEnrollmentTransaction, id, nonce, digest string) impl.ConfirmRequest {
	return impl.ConfirmRequest{
		TransactionID:     id,
		SenderNonce:       nonce,
		ProtectedHeader:   s.ProtectedHeader(id, nonce),
		CertificateDigest: digest,
	}
}

func failedCheck(detail string, metrics map[string]any) Check {
	return Check{Pass: false, Detail: detail, Metrics: metrics}
}

func passedCheck(metrics map[string]any) Check {
	return Check{Pass: true, Metrics: metrics}
}

func main() {
	flags := flag.NewFlagSet("cmpacceptance", flag.ContinueOnError)
	rounds := flags.Int("rounds", 1000, "number of repeated same-transaction concurrent rounds")
	stormWorkers := flags.Int("storm-workers", 1000, "concurrent workers in the one-shot same-transaction storm")
	pollLimit := flags.Int("poll-limit", 64, "per-transaction poll budget")
	slotLimit := flags.Int("slot-limit", 4096, "maximum unfinished transactions")
	registrations := flags.Int("registrations", 5000, "end-to-end registration throughput sample size")
	throughputWorkers := flags.Int("throughput-workers", 64, "worker count for throughput sample")
	chaosDuration := flags.Duration("chaos", 2*time.Second, "mixed concurrency chaos duration")
	reportPath := flags.String("report", "artifacts/cmp-acceptance-report.json", "JSON report output")
	tracePath := flags.String("trace", "artifacts/cmp-trace.jsonl", "JSONL trace output")
	snapshotPath := flags.String("snapshot", "artifacts/cmp-state.snapshot", "restart snapshot output")
	verifySnapshot := flags.String("verify-snapshot", "", "verify a snapshot in a fresh process and exit")
	cpuProfilePath := flags.String("cpu-profile", "", "write CPU pprof profile")
	runtimeTracePath := flags.String("runtime-trace", "", "write Go runtime trace")
	if err := flags.Parse(os.Args[1:]); err != nil {
		os.Exit(2)
	}

	if *verifySnapshot != "" {
		os.Exit(verifySnapshotProcess(*verifySnapshot))
	}

	trace, err := newTraceLogger(*tracePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create trace: %v\n", err)
		os.Exit(2)
	}
	defer trace.Close()

	var cpuFile *os.File
	if *cpuProfilePath != "" {
		if err := os.MkdirAll(filepath.Dir(*cpuProfilePath), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "create cpu profile directory: %v\n", err)
			os.Exit(2)
		}
		cpuFile, err = os.Create(*cpuProfilePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create cpu profile: %v\n", err)
			os.Exit(2)
		}
		if err := pprof.StartCPUProfile(cpuFile); err != nil {
			fmt.Fprintf(os.Stderr, "start cpu profile: %v\n", err)
			os.Exit(2)
		}
	}

	var runtimeTraceFile *os.File
	if *runtimeTracePath != "" {
		if err := os.MkdirAll(filepath.Dir(*runtimeTracePath), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "create runtime trace directory: %v\n", err)
			os.Exit(2)
		}
		runtimeTraceFile, err = os.Create(*runtimeTracePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "create runtime trace: %v\n", err)
			os.Exit(2)
		}
		if err := rttrace.Start(runtimeTraceFile); err != nil {
			fmt.Fprintf(os.Stderr, "start runtime trace: %v\n", err)
			os.Exit(2)
		}
	}

	started := time.Now()
	report := &Report{
		Schema:    acceptanceSchema,
		StartedAt: started.UTC(),
		Config:    targetConfig(),
		Thresholds: map[string]any{
			"same_transaction_concurrent_calls": *stormWorkers,
			"same_transaction_rounds":           *rounds,
			"certificates_per_transaction":      1,
			"false_release_confirm_mismatch":    0,
			"false_release_expired":             0,
			"max_polls_per_transaction":         *pollLimit,
			"max_open_transactions":             *slotLimit,
			"registrations_per_second":          500,
		},
		Checks:    make(map[string]Check),
		TracePath: *tracePath,
		Snapshot:  *snapshotPath,
	}

	trace.Log("acceptance_start", map[string]any{
		"rounds": *rounds, "storm_workers": *stormWorkers, "poll_limit": *pollLimit,
		"slot_limit": *slotLimit, "registrations": *registrations,
	})

	report.Checks["storm_one_shot_1000"] = runStormOneShot(*stormWorkers, trace)
	report.Checks["storm_1000_rounds_same_id"] = runStormRounds(*rounds, 16, trace)
	report.Checks["attack_mismatch_and_expiry_zero_release"] = runAttackZeroRelease(trace)
	report.Checks["poll_budget_monotonic_order"] = runPollBudgetAndOrder(*pollLimit, trace)
	report.Checks["open_slot_capacity_4096"] = runOpenSlotCapacity(*slotLimit, trace)
	report.Checks["throughput_500_registrations_per_second"] = runThroughput(*registrations, *throughputWorkers, trace)
	report.Checks["restart_snapshot_replay"] = runRestartReplay(*snapshotPath, trace)
	report.Checks["mixed_concurrency_chaos"] = runMixedChaos(*chaosDuration, trace)

	finished := time.Now()
	report.FinishedAt = finished.UTC()
	report.DurationMS = finished.Sub(started).Milliseconds()
	report.Pass = true
	for name, check := range report.Checks {
		if !check.Pass {
			report.Pass = false
			fmt.Printf("FAIL %s: %s\n", name, check.Detail)
		} else {
			fmt.Printf("PASS %s %s\n", name, formatMetrics(check.Metrics))
		}
	}

	if cpuFile != nil {
		pprof.StopCPUProfile()
		_ = cpuFile.Close()
	}
	if runtimeTraceFile != nil {
		rttrace.Stop()
		_ = runtimeTraceFile.Close()
	}

	reportBytes, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "encode report: %v\n", err)
		os.Exit(2)
	}
	if err := os.MkdirAll(filepath.Dir(*reportPath), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "create report directory: %v\n", err)
		os.Exit(2)
	}
	if err := os.WriteFile(*reportPath, reportBytes, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write report: %v\n", err)
		os.Exit(2)
	}

	trace.Log("acceptance_end", map[string]any{"pass": report.Pass, "duration_ms": report.DurationMS})
	fmt.Printf("CMP ACCEPTANCE %s duration=%dms report=%s trace=%s\n",
		map[bool]string{true: "PASS", false: "FAIL"}[report.Pass], report.DurationMS, *reportPath, *tracePath)
	if !report.Pass {
		os.Exit(1)
	}
}

func formatMetrics(metrics map[string]any) string {
	if len(metrics) == 0 {
		return ""
	}
	keys := make([]string, 0, len(metrics))
	for key := range metrics {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := ""
	for _, key := range keys {
		out += fmt.Sprintf(" %s=%v", key, metrics[key])
	}
	return out
}

func runStormOneShot(workers int, trace *traceLogger) Check {
	service := impl.NewCmpEnrollmentTransaction(impl.CmpConfig{
		TransactionTTL:      3600,
		NonceWindow:         100000,
		MaxOpenTransactions: 4096,
		TombstoneRetention:  600,
		MaxPolls:            64,
	})
	request := enrollmentRequest(service, "same-tx-one-shot", "same-nonce-one-shot", "request-digest", "CN=Storm One Shot")

	barrier := make(chan struct{})
	var wg sync.WaitGroup
	var created, failed int64
	var errorMu sync.Mutex
	firstError := ""
	digestMu := sync.Mutex{}
	digests := make(map[string]struct{})
	start := time.Now()

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-barrier
			outcome, err := service.Submit(request)
			if err != nil {
				atomic.AddInt64(&failed, 1)
				errorMu.Lock()
				if firstError == "" {
					firstError = err.Error()
				}
				errorMu.Unlock()
				return
			}
			if outcome.Created {
				atomic.AddInt64(&created, 1)
			}
			digestMu.Lock()
			digests[outcome.Transaction.IssuedCertificate] = struct{}{}
			digestMu.Unlock()
		}()
	}
	close(barrier)
	wg.Wait()
	duration := time.Since(start)
	stats := service.Stats()

	metrics := map[string]any{
		"workers": workers, "created": created, "failed": failed,
		"distinct_certificates": len(digests), "stats_certificates": stats.Certificates,
		"duration_ms": duration.Milliseconds(), "first_error": firstError,
	}
	trace.Log("storm_one_shot", metrics)
	if created != 1 || failed != 0 || len(digests) != 1 || stats.Certificates != 1 {
		return failedCheck(fmt.Sprintf("one-shot storm created=%d failed=%d distinct=%d certs=%d first=%s",
			created, failed, len(digests), stats.Certificates, firstError), metrics)
	}
	return passedCheck(metrics)
}

func runStormRounds(rounds, workersPerRound int, trace *traceLogger) Check {
	service := impl.NewCmpEnrollmentTransaction(impl.CmpConfig{
		TransactionTTL:      3600,
		NonceWindow:         100000,
		MaxOpenTransactions: 4096,
		TombstoneRetention:  600,
		MaxPolls:            64,
	})
	request := enrollmentRequest(service, "same-tx-1000-rounds", "same-nonce-1000-rounds", "request-digest", "CN=Storm Rounds")

	var totalCreated, totalFailed int64
	digestMu := sync.Mutex{}
	digests := make(map[string]struct{})
	start := time.Now()
	for round := 0; round < rounds; round++ {
		barrier := make(chan struct{})
		var wg sync.WaitGroup
		var roundCreated, roundFailed int64
		for worker := 0; worker < workersPerRound; worker++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-barrier
				outcome, err := service.Submit(request)
				if err != nil {
					atomic.AddInt64(&roundFailed, 1)
					return
				}
				if outcome.Created {
					atomic.AddInt64(&roundCreated, 1)
				}
				digestMu.Lock()
				digests[outcome.Transaction.IssuedCertificate] = struct{}{}
				digestMu.Unlock()
			}()
		}
		close(barrier)
		wg.Wait()
		atomic.AddInt64(&totalCreated, roundCreated)
		atomic.AddInt64(&totalFailed, roundFailed)
		if roundCreated > 1 || roundFailed != 0 {
			metrics := map[string]any{"round": round, "round_created": roundCreated, "round_failed": roundFailed}
			trace.Log("storm_round_violation", metrics)
			return failedCheck(fmt.Sprintf("round %d created=%d failed=%d", round, roundCreated, roundFailed), metrics)
		}
		if (round+1)%100 == 0 {
			trace.Log("storm_round_progress", map[string]any{
				"round": round + 1, "total_created": atomic.LoadInt64(&totalCreated),
				"distinct_certificates": len(digests),
			})
		}
	}
	duration := time.Since(start)
	stats := service.Stats()
	metrics := map[string]any{
		"rounds": rounds, "workers_per_round": workersPerRound,
		"calls": rounds * workersPerRound, "total_created": totalCreated,
		"total_failed": totalFailed, "distinct_certificates": len(digests),
		"stats_certificates": stats.Certificates, "duration_ms": duration.Milliseconds(),
	}
	trace.Log("storm_rounds_complete", metrics)
	if totalCreated != 1 || totalFailed != 0 || len(digests) != 1 || stats.Certificates != 1 {
		return failedCheck(fmt.Sprintf("round storm created=%d failed=%d distinct=%d certs=%d",
			totalCreated, totalFailed, len(digests), stats.Certificates), metrics)
	}
	return passedCheck(metrics)
}

type attackSeed struct {
	request impl.EnrollmentRequest
	digest  string
}

func runAttackZeroRelease(trace *traceLogger) Check {
	const attackCount = 1000

	mismatchService := impl.NewCmpEnrollmentTransaction(targetConfig())
	mismatchSeeds := make([]attackSeed, attackCount)
	for i := 0; i < attackCount; i++ {
		id := fmt.Sprintf("attack-mismatch-%04d", i)
		nonce := fmt.Sprintf("attack-submit-nonce-%04d", i)
		request := enrollmentRequest(mismatchService, id, nonce, fmt.Sprintf("request-digest-%04d", i), "CN=Attack Mismatch")
		outcome, err := mismatchService.Submit(request)
		if err != nil {
			return failedCheck(fmt.Sprintf("seed mismatch tx %d: %v", i, err), nil)
		}
		mismatchSeeds[i] = attackSeed{request: request, digest: outcome.Transaction.IssuedCertificate}
	}

	barrier := make(chan struct{})
	var wg sync.WaitGroup
	var mismatchAccepted, mismatchOther, nilConfirm int64
	var errorMu sync.Mutex
	firstError := ""
	for i := 0; i < attackCount; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-barrier
			id := fmt.Sprintf("attack-mismatch-%04d", index)
			nonce := fmt.Sprintf("attack-wrong-confirm-nonce-%04d", index)
			_, err := mismatchService.Confirm(confirmRequest(mismatchService, id, nonce, "definitely-wrong-digest"))
			switch {
			case errors.Is(err, impl.ErrConfirmationMismatch):
				atomic.AddInt64(&mismatchAccepted, 1)
			case err == nil:
				atomic.AddInt64(&nilConfirm, 1)
			default:
				atomic.AddInt64(&mismatchOther, 1)
				errorMu.Lock()
				if firstError == "" {
					firstError = err.Error()
				}
				errorMu.Unlock()
			}
		}(i)
	}
	close(barrier)
	wg.Wait()

	mismatchViolations := int64(0)
	for i, seed := range mismatchSeeds {
		id := fmt.Sprintf("attack-mismatch-%04d", i)
		tx, err := mismatchService.Transaction(id)
		if err != nil || tx.State != impl.TransactionTerminated {
			mismatchViolations++
			continue
		}
		certificate, ok := mismatchService.Certificate(id)
		if !ok || certificate.Usable || certificate.Digest != seed.digest {
			mismatchViolations++
		}
	}

	var replayCreated, replayFailed int64
	barrier = make(chan struct{})
	for i := 0; i < attackCount; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-barrier
			outcome, err := mismatchService.Submit(mismatchSeeds[index].request)
			if err != nil {
				atomic.AddInt64(&replayFailed, 1)
				return
			}
			if outcome.Created {
				atomic.AddInt64(&replayCreated, 1)
			}
		}(i)
	}
	close(barrier)
	wg.Wait()
	mismatchStats := mismatchService.Stats()

	expiredConfig := impl.CmpConfig{
		TransactionTTL:      10,
		NonceWindow:         100000,
		MaxOpenTransactions: 4096,
		TombstoneRetention:  1000,
		MaxPolls:            64,
	}
	expiredService := impl.NewCmpEnrollmentTransaction(expiredConfig)
	expiredSeeds := make([]attackSeed, attackCount)
	for i := 0; i < attackCount; i++ {
		id := fmt.Sprintf("attack-expired-%04d", i)
		nonce := fmt.Sprintf("expired-submit-nonce-%04d", i)
		request := enrollmentRequest(expiredService, id, nonce, fmt.Sprintf("expired-request-digest-%04d", i), "CN=Attack Expired")
		outcome, err := expiredService.Submit(request)
		if err != nil {
			return failedCheck(fmt.Sprintf("seed expired tx %d: %v", i, err), nil)
		}
		expiredSeeds[i] = attackSeed{request: request, digest: outcome.Transaction.IssuedCertificate}
	}
	if err := expiredService.SetTick(11); err != nil {
		return failedCheck(fmt.Sprintf("advance expiry clock: %v", err), nil)
	}

	var expiredPollExpected, expiredPollOther int64
	barrier = make(chan struct{})
	for i := 0; i < attackCount; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-barrier
			id := fmt.Sprintf("attack-expired-%04d", index)
			nonce := fmt.Sprintf("expired-poll-nonce-%04d", index)
			_, err := expiredService.Poll(pollRequest(expiredService, id, nonce))
			if errors.Is(err, impl.ErrTransactionExpired) {
				atomic.AddInt64(&expiredPollExpected, 1)
			} else {
				atomic.AddInt64(&expiredPollOther, 1)
			}
		}(i)
	}
	close(barrier)
	wg.Wait()

	var expiredReplayCreated, expiredReplayFailed int64
	barrier = make(chan struct{})
	for i := 0; i < attackCount; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-barrier
			outcome, err := expiredService.Submit(expiredSeeds[index].request)
			if err != nil {
				atomic.AddInt64(&expiredReplayFailed, 1)
				return
			}
			if outcome.Created {
				atomic.AddInt64(&expiredReplayCreated, 1)
			}
		}(i)
	}
	close(barrier)
	wg.Wait()

	expiredViolations := int64(0)
	for i, seed := range expiredSeeds {
		id := fmt.Sprintf("attack-expired-%04d", i)
		certificate, ok := expiredService.Certificate(id)
		if !ok || certificate.Usable || certificate.Digest != seed.digest {
			expiredViolations++
		}
	}

	if err := expiredService.SetTick(1012); err != nil {
		return failedCheck(fmt.Sprintf("advance retention clock: %v", err), nil)
	}
	lateAccepted := int64(0)
	for _, seed := range expiredSeeds {
		outcome, err := expiredService.Submit(seed.request)
		if err == nil || outcome.Created {
			atomic.AddInt64(&lateAccepted, 1)
		}
	}
	expiredStats := expiredService.Stats()

	metrics := map[string]any{
		"attack_count":                   attackCount,
		"mismatch_rejected":              mismatchAccepted,
		"mismatch_nil_accept":            nilConfirm,
		"mismatch_other_errors":          mismatchOther,
		"mismatch_state_cert_violations": mismatchViolations,
		"mismatch_replay_created":        replayCreated,
		"mismatch_replay_failed":         replayFailed,
		"mismatch_certificates":          mismatchStats.Certificates,
		"expired_poll_expected":          expiredPollExpected,
		"expired_poll_other":             expiredPollOther,
		"expired_replay_created":         expiredReplayCreated,
		"expired_replay_failed":          expiredReplayFailed,
		"expired_state_cert_violations":  expiredViolations,
		"post_retention_late_accepted":   lateAccepted,
		"expired_certificates":           expiredStats.Certificates,
	}
	trace.Log("attack_zero_release", metrics)

	pass := mismatchAccepted == attackCount && nilConfirm == 0 && mismatchOther == 0 &&
		mismatchViolations == 0 && replayCreated == 0 && replayFailed == 0 && mismatchStats.Certificates == attackCount &&
		expiredPollExpected == attackCount && expiredPollOther == 0 &&
		expiredReplayCreated == 0 && expiredReplayFailed == 0 && expiredViolations == 0 &&
		lateAccepted == 0 && expiredStats.Certificates == attackCount
	if !pass {
		return failedCheck("one or more mismatch/expired requests were released or reissued", metrics)
	}
	return passedCheck(metrics)
}

func pollStateRank(state impl.TransactionState) int {
	switch state {
	case impl.TransactionAwaitingConfirmation:
		return 0
	case impl.TransactionCompleted:
		return 1
	case impl.TransactionTerminated:
		return 2
	default:
		return -1
	}
}

func runPollBudgetAndOrder(limit int, trace *traceLogger) Check {
	service := impl.NewCmpEnrollmentTransaction(impl.CmpConfig{
		TransactionTTL:      3600,
		NonceWindow:         65536,
		MaxOpenTransactions: 4096,
		TombstoneRetention:  600,
		MaxPolls:            limit,
	})

	const singleID = "poll-budget-single"
	request := enrollmentRequest(service, singleID, "poll-submit-nonce", "poll-request-digest", "CN=Poll Budget")
	if _, err := service.Submit(request); err != nil {
		return failedCheck(fmt.Sprintf("seed poll tx: %v", err), nil)
	}
	maxPolls := 0
	for i := 1; i <= limit; i++ {
		transaction, err := service.Poll(pollRequest(service, singleID, fmt.Sprintf("poll-nonce-%03d", i)))
		if err != nil {
			return failedCheck(fmt.Sprintf("poll %d failed: %v", i, err), map[string]any{"poll": i})
		}
		if transaction.Polls != i {
			return failedCheck(fmt.Sprintf("polls after call %d = %d, want %d", i, transaction.Polls, i), nil)
		}
		if transaction.Polls > maxPolls {
			maxPolls = transaction.Polls
		}
	}
	_, err := service.Poll(pollRequest(service, singleID, "poll-nonce-over-budget"))
	if !errors.Is(err, impl.ErrPollBudgetExceeded) {
		return failedCheck(fmt.Sprintf("poll %d error = %v, want ErrPollBudgetExceeded", limit+1, err), nil)
	}
	current, err := service.Transaction(singleID)
	if err != nil || current.Polls != limit {
		return failedCheck(fmt.Sprintf("transaction polls after over-budget = %+v/%v, want %d", current, err, limit), nil)
	}

	const multiTransactions = 16
	for txIndex := 0; txIndex < multiTransactions; txIndex++ {
		id := fmt.Sprintf("poll-multi-%02d", txIndex)
		submit := enrollmentRequest(service, id, fmt.Sprintf("poll-multi-submit-%02d", txIndex), "multi-digest", "CN=Multi Poll")
		if _, err := service.Submit(submit); err != nil {
			return failedCheck(fmt.Sprintf("seed multi poll %s: %v", id, err), nil)
		}
		for pollIndex := 1; pollIndex <= limit; pollIndex++ {
			nonce := fmt.Sprintf("poll-multi-nonce-%02d-%03d", txIndex, pollIndex)
			if _, err := service.Poll(pollRequest(service, id, nonce)); err != nil {
				return failedCheck(fmt.Sprintf("%s poll %d: %v", id, pollIndex, err), nil)
			}
		}
		_, err := service.Poll(pollRequest(service, id, fmt.Sprintf("poll-multi-over-%02d", txIndex)))
		if !errors.Is(err, impl.ErrPollBudgetExceeded) {
			return failedCheck(fmt.Sprintf("%s over-budget error = %v", id, err), nil)
		}
	}

	orderID := "poll-order-lifecycle"
	orderRequest := enrollmentRequest(service, orderID, "order-submit-nonce", "order-digest", "CN=Order")
	orderOutcome, err := service.Submit(orderRequest)
	if err != nil {
		return failedCheck(fmt.Sprintf("seed order tx: %v", err), nil)
	}
	firstPoll, err := service.Poll(pollRequest(service, orderID, "order-poll-1"))
	if err != nil {
		return failedCheck(fmt.Sprintf("order first poll: %v", err), nil)
	}
	confirmed, err := service.Confirm(confirmRequest(service, orderID, "order-confirm-1", orderOutcome.Transaction.IssuedCertificate))
	if err != nil {
		return failedCheck(fmt.Sprintf("order confirm: %v", err), nil)
	}
	secondPoll, err := service.Poll(pollRequest(service, orderID, "order-poll-2"))
	if err != nil {
		return failedCheck(fmt.Sprintf("order completed poll: %v", err), nil)
	}
	sequence := []int{
		pollStateRank(firstPoll.State),
		pollStateRank(confirmed.State),
		pollStateRank(secondPoll.State),
	}
	for i := 1; i < len(sequence); i++ {
		if sequence[i] < sequence[i-1] {
			return failedCheck(fmt.Sprintf("state order regressed: %v", sequence), nil)
		}
	}

	var readsOK, readsBad int64
	var readWg sync.WaitGroup
	readBarrier := make(chan struct{})
	for i := 0; i < 1000; i++ {
		readWg.Add(1)
		go func() {
			defer readWg.Done()
			<-readBarrier
			certificate, ok := service.Certificate(orderID)
			if !ok || !certificate.Usable || certificate.Digest != orderOutcome.Transaction.IssuedCertificate {
				atomic.AddInt64(&readsBad, 1)
			} else {
				atomic.AddInt64(&readsOK, 1)
			}
		}()
	}
	close(readBarrier)
	readWg.Wait()

	metrics := map[string]any{
		"configured_limit": limit, "observed_max_polls": maxPolls,
		"multi_transactions": multiTransactions, "state_rank_sequence": sequence,
		"certificate_reads_ok": readsOK, "certificate_reads_bad": readsBad,
	}
	trace.Log("poll_budget_order", metrics)
	if maxPolls != limit || readsBad != 0 || readsOK != 1000 ||
		firstPoll.State != impl.TransactionAwaitingConfirmation ||
		confirmed.State != impl.TransactionCompleted || secondPoll.State != impl.TransactionCompleted {
		return failedCheck("poll budget or monotonic availability invariant failed", metrics)
	}
	return passedCheck(metrics)
}

func runOpenSlotCapacity(slots int, trace *traceLogger) Check {
	service := impl.NewCmpEnrollmentTransaction(impl.CmpConfig{
		TransactionTTL:      3600,
		NonceWindow:         slots * 4,
		MaxOpenTransactions: slots,
		TombstoneRetention:  600,
		MaxPolls:            64,
	})
	digests := make([]string, slots)
	start := time.Now()
	for i := 0; i < slots; i++ {
		id := fmt.Sprintf("slot-tx-%05d", i)
		request := enrollmentRequest(service, id, fmt.Sprintf("slot-nonce-%05d", i), fmt.Sprintf("slot-digest-%05d", i), "CN=Slot Capacity")
		outcome, err := service.Submit(request)
		if err != nil {
			return failedCheck(fmt.Sprintf("slot submit %d: %v", i, err), map[string]any{"slot": i})
		}
		digests[i] = outcome.Transaction.IssuedCertificate
	}
	submitDuration := time.Since(start)
	peakOpen := service.Stats().Open

	overflowRequest := enrollmentRequest(service, "slot-overflow", "slot-overflow-nonce", "slot-overflow-digest", "CN=Overflow")
	_, overflowErr := service.Submit(overflowRequest)
	if !errors.Is(overflowErr, impl.ErrBudgetExceeded) {
		return failedCheck(fmt.Sprintf("overflow error = %v, want ErrBudgetExceeded", overflowErr), nil)
	}
	openAfterOverflow := service.Stats().Open

	barrier := make(chan struct{})
	var wg sync.WaitGroup
	var confirmErrors int64
	var errorMu sync.Mutex
	firstError := ""
	for i := 0; i < slots; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-barrier
			id := fmt.Sprintf("slot-tx-%05d", index)
			_, err := service.Confirm(confirmRequest(service, id, fmt.Sprintf("slot-confirm-nonce-%05d", index), digests[index]))
			if err != nil {
				atomic.AddInt64(&confirmErrors, 1)
				errorMu.Lock()
				if firstError == "" {
					firstError = err.Error()
				}
				errorMu.Unlock()
			}
		}(i)
	}
	close(barrier)
	wg.Wait()

	certBad := 0
	for i, digest := range digests {
		certificate, ok := service.Certificate(fmt.Sprintf("slot-tx-%05d", i))
		if !ok || !certificate.Usable || certificate.Digest != digest {
			certBad++
		}
	}

	afterRelease := enrollmentRequest(service, "slot-after-release", "slot-after-release-nonce", "slot-after-release-digest", "CN=After Release")
	releasedOutcome, releaseErr := service.Submit(afterRelease)
	if releaseErr != nil || !releasedOutcome.Created {
		return failedCheck(fmt.Sprintf("submit after release failed: created=%v err=%v", releasedOutcome.Created, releaseErr), nil)
	}
	if _, err := service.Confirm(confirmRequest(service, "slot-after-release", "slot-after-release-confirm", releasedOutcome.Transaction.IssuedCertificate)); err != nil {
		return failedCheck(fmt.Sprintf("confirm after release: %v", err), nil)
	}
	stats := service.Stats()
	submitRate := float64(slots) / submitDuration.Seconds()
	metrics := map[string]any{
		"configured_slots": slots, "peak_open": peakOpen, "open_after_overflow": openAfterOverflow,
		"overflow_error": overflowErr.Error(), "confirm_errors": confirmErrors, "first_confirm_error": firstError,
		"certificate_availability_bad": certBad, "open_after_completion": stats.Open,
		"completed_total": stats.Completed, "certificates_total": stats.Certificates,
		"submit_batch_duration_ms": submitDuration.Milliseconds(), "submit_batch_rate_per_sec": int64(submitRate),
	}
	trace.Log("open_slot_capacity", metrics)
	if peakOpen != slots || openAfterOverflow != slots || !errors.Is(overflowErr, impl.ErrBudgetExceeded) ||
		confirmErrors != 0 || certBad != 0 || stats.Open != 0 {
		return failedCheck("slot occupancy or release invariant failed", metrics)
	}
	return passedCheck(metrics)
}

func runThroughput(count, workers int, trace *traceLogger) Check {
	service := impl.NewCmpEnrollmentTransaction(impl.CmpConfig{
		TransactionTTL:      3600,
		NonceWindow:         count * 4,
		MaxOpenTransactions: 4096,
		TombstoneRetention:  600,
		MaxPolls:            64,
	})

	var nextID int64
	var successes, failures int64
	var errorMu sync.Mutex
	firstError := ""
	latencyMu := sync.Mutex{}
	latencies := make([]time.Duration, 0, count)
	start := time.Now()

	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				index := atomic.AddInt64(&nextID, 1) - 1
				if index >= int64(count) {
					return
				}
				taskStart := time.Now()
				id := fmt.Sprintf("throughput-tx-%06d", index)
				request := enrollmentRequest(service, id, fmt.Sprintf("throughput-submit-nonce-%06d", index),
					fmt.Sprintf("throughput-digest-%06d", index), "CN=Throughput")
				outcome, err := service.Submit(request)
				if err != nil {
					atomic.AddInt64(&failures, 1)
					errorMu.Lock()
					if firstError == "" {
						firstError = fmt.Sprintf("submit %s: %v", id, err)
					}
					errorMu.Unlock()
					continue
				}
				confirm := confirmRequest(service, id, fmt.Sprintf("throughput-confirm-nonce-%06d", index),
					outcome.Transaction.IssuedCertificate)
				if _, err := service.Confirm(confirm); err != nil {
					atomic.AddInt64(&failures, 1)
					errorMu.Lock()
					if firstError == "" {
						firstError = fmt.Sprintf("confirm %s: %v", id, err)
					}
					errorMu.Unlock()
					continue
				}
				atomic.AddInt64(&successes, 1)
				latencyMu.Lock()
				latencies = append(latencies, time.Since(taskStart))
				latencyMu.Unlock()
			}
		}()
	}
	wg.Wait()
	duration := time.Since(start)
	rate := float64(successes) / duration.Seconds()

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	percentile := func(p float64) time.Duration {
		if len(latencies) == 0 {
			return 0
		}
		index := int(float64(len(latencies)-1) * p)
		return latencies[index]
	}
	stats := service.Stats()
	metrics := map[string]any{
		"requested": count, "workers": workers, "successes": successes, "failures": failures,
		"duration_ms": duration.Milliseconds(), "registrations_per_second": int64(rate),
		"p50_ms":     float64(percentile(0.50).Microseconds()) / 1000,
		"p99_ms":     float64(percentile(0.99).Microseconds()) / 1000,
		"max_ms":     float64(latencies[len(latencies)-1].Microseconds()) / 1000,
		"open_after": stats.Open, "completed": stats.Completed, "first_error": firstError,
	}
	trace.Log("throughput", metrics)
	if successes != int64(count) || failures != 0 || rate < 500 || stats.Open != 0 || stats.Completed != count {
		return failedCheck(fmt.Sprintf("throughput success=%d failure=%d rate=%.1f rps", successes, failures, rate), metrics)
	}
	return passedCheck(metrics)
}

func runRestartReplay(snapshotPath string, trace *traceLogger) Check {
	service := impl.NewCmpEnrollmentTransaction(targetConfig())

	completedRequest := enrollmentRequest(service, "restart-completed-001", "restart-completed-nonce",
		"restart-completed-request-digest", "CN=Restart Completed")
	completedOutcome, err := service.Submit(completedRequest)
	if err != nil {
		return failedCheck(fmt.Sprintf("seed completed: %v", err), nil)
	}
	if _, err := service.Poll(pollRequest(service, "restart-completed-001", "restart-completed-poll-1")); err != nil {
		return failedCheck(fmt.Sprintf("seed completed poll: %v", err), nil)
	}
	if _, err := service.Confirm(confirmRequest(service, "restart-completed-001", "restart-completed-confirm-1",
		completedOutcome.Transaction.IssuedCertificate)); err != nil {
		return failedCheck(fmt.Sprintf("seed completed confirm: %v", err), nil)
	}

	terminatedRequest := enrollmentRequest(service, "restart-terminated-001", "restart-terminated-nonce",
		"restart-terminated-request-digest", "CN=Restart Terminated")
	if _, err := service.Submit(terminatedRequest); err != nil {
		return failedCheck(fmt.Sprintf("seed terminated: %v", err), nil)
	}
	_, err = service.Confirm(confirmRequest(service, "restart-terminated-001", "restart-terminated-wrong-confirm", "wrong-after-restart"))
	if !errors.Is(err, impl.ErrConfirmationMismatch) {
		return failedCheck(fmt.Sprintf("seed mismatch error = %v", err), nil)
	}

	data, err := service.Snapshot()
	if err != nil {
		return failedCheck(fmt.Sprintf("snapshot: %v", err), nil)
	}
	if snapshotPath != "" {
		if err := os.MkdirAll(filepath.Dir(snapshotPath), 0o755); err != nil {
			return failedCheck(fmt.Sprintf("snapshot directory: %v", err), nil)
		}
		if err := os.WriteFile(snapshotPath, data, 0o600); err != nil {
			return failedCheck(fmt.Sprintf("write snapshot: %v", err), nil)
		}
	}

	restarted := impl.NewCmpEnrollmentTransaction(targetConfig())
	if err := restarted.Restore(data); err != nil {
		return failedCheck(fmt.Sprintf("restore: %v", err), nil)
	}
	completedTx, err := restarted.Transaction("restart-completed-001")
	if err != nil || completedTx.State != impl.TransactionCompleted {
		return failedCheck(fmt.Sprintf("restored completed tx = %+v/%v", completedTx, err), nil)
	}
	certificate, ok := restarted.Certificate("restart-completed-001")
	if !ok || !certificate.Usable || certificate.Digest != completedOutcome.Transaction.IssuedCertificate {
		return failedCheck(fmt.Sprintf("restored certificate = %+v/%v", certificate, ok), nil)
	}
	replayedCompleted, err := restarted.Submit(completedRequest)
	if err != nil || replayedCompleted.Created || replayedCompleted.Transaction.State != impl.TransactionCompleted {
		return failedCheck(fmt.Sprintf("completed replay = %+v/%v", replayedCompleted, err), nil)
	}

	terminatedReplay, err := restarted.Submit(terminatedRequest)
	if err != nil || terminatedReplay.Created || terminatedReplay.Transaction.State != impl.TransactionTerminated {
		return failedCheck(fmt.Sprintf("terminated replay = %+v/%v", terminatedReplay, err), nil)
	}
	if err := restarted.Restore([]byte("broken-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		return failedCheck(fmt.Sprintf("malformed restore error = %v", err), nil)
	}
	if _, err := restarted.Transaction("restart-completed-001"); err != nil {
		return failedCheck(fmt.Sprintf("state changed after malformed restore: %v", err), nil)
	}

	metrics := map[string]any{
		"snapshot_bytes": len(data), "completed_digest_matches": true,
		"completed_replay_created":   replayedCompleted.Created,
		"terminated_replay_state":    string(terminatedReplay.Transaction.State),
		"malformed_restore_rejected": true, "snapshot_file": snapshotPath,
	}
	trace.Log("restart_replay", metrics)
	return passedCheck(metrics)
}

func verifySnapshotProcess(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Printf("VERIFY RESTART FAIL read %s: %v\n", path, err)
		return 1
	}
	service := impl.NewCmpEnrollmentTransaction(targetConfig())
	if err := service.Restore(data); err != nil {
		fmt.Printf("VERIFY RESTART FAIL restore: %v\n", err)
		return 1
	}
	completedRequest := enrollmentRequest(service, "restart-completed-001", "restart-completed-nonce",
		"restart-completed-request-digest", "CN=Restart Completed")
	outcome, err := service.Submit(completedRequest)
	if err != nil || outcome.Created || outcome.Transaction.State != impl.TransactionCompleted {
		fmt.Printf("VERIFY RESTART FAIL completed replay outcome=%+v err=%v\n", outcome, err)
		return 1
	}
	certificate, ok := service.Certificate("restart-completed-001")
	if !ok || !certificate.Usable || certificate.Digest == "" {
		fmt.Printf("VERIFY RESTART FAIL certificate=%+v ok=%v\n", certificate, ok)
		return 1
	}
	terminatedRequest := enrollmentRequest(service, "restart-terminated-001", "restart-terminated-nonce",
		"restart-terminated-request-digest", "CN=Restart Terminated")
	terminatedOutcome, err := service.Submit(terminatedRequest)
	if err != nil || terminatedOutcome.Created || terminatedOutcome.Transaction.State != impl.TransactionTerminated {
		fmt.Printf("VERIFY RESTART FAIL terminated replay outcome=%+v err=%v\n", terminatedOutcome, err)
		return 1
	}
	stats := service.Stats()
	fmt.Printf("VERIFY RESTART PASS path=%s completed=%s cert_usable=%v stats=%+v\n",
		path, outcome.Transaction.TransactionID, certificate.Usable, stats)
	return 0
}

func runMixedChaos(duration time.Duration, trace *traceLogger) Check {
	config := impl.CmpConfig{
		TransactionTTL:      3600,
		NonceWindow:         100000,
		MaxOpenTransactions: 4096,
		TombstoneRetention:  600,
		MaxPolls:            100000,
	}
	service := impl.NewCmpEnrollmentTransaction(config)
	const pollTransactionCount = 16
	for i := 0; i < pollTransactionCount; i++ {
		request := enrollmentRequest(service, fmt.Sprintf("chaos-poll-%02d", i), fmt.Sprintf("chaos-poll-submit-%02d", i),
			"chaos-poll-digest", "CN=Chaos Poll")
		if _, err := service.Submit(request); err != nil {
			return failedCheck(fmt.Sprintf("seed chaos poll %d: %v", i, err), nil)
		}
	}
	duplicateRequest := enrollmentRequest(service, "chaos-dup-fixed", "chaos-dup-nonce", "chaos-dup-digest", "CN=Chaos Dup")
	if _, err := service.Submit(duplicateRequest); err != nil {
		return failedCheck(fmt.Sprintf("seed chaos duplicate: %v", err), nil)
	}

	var sequence int64
	var operations, unexpectedErrors, panics int64
	deadline := time.Now().Add(duration)
	var wg sync.WaitGroup

	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&panics, 1)
				}
			}()
			for time.Now().Before(deadline) {
				index := atomic.AddInt64(&sequence, 1)
				id := fmt.Sprintf("chaos-enroll-%d", index)
				request := enrollmentRequest(service, id, fmt.Sprintf("chaos-enroll-nonce-%d", index),
					fmt.Sprintf("chaos-enroll-digest-%d", index), "CN=Chaos Enroll")
				outcome, err := service.Submit(request)
				if err != nil {
					atomic.AddInt64(&unexpectedErrors, 1)
					continue
				}
				if _, err := service.Confirm(confirmRequest(service, id, fmt.Sprintf("chaos-enroll-confirm-%d", index),
					outcome.Transaction.IssuedCertificate)); err != nil {
					atomic.AddInt64(&unexpectedErrors, 1)
					continue
				}
				atomic.AddInt64(&operations, 1)
			}
		}()
	}

	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&panics, 1)
				}
			}()
			for time.Now().Before(deadline) {
				if _, err := service.Submit(duplicateRequest); err != nil {
					atomic.AddInt64(&unexpectedErrors, 1)
				} else {
					atomic.AddInt64(&operations, 1)
				}
				_ = workerID
			}
		}(worker)
	}

	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&panics, 1)
				}
			}()
			pollIndex := 0
			for time.Now().Before(deadline) {
				id := fmt.Sprintf("chaos-poll-%02d", pollIndex%pollTransactionCount)
				nonce := fmt.Sprintf("chaos-poll-nonce-w%d-i%d", workerID, pollIndex)
				if _, err := service.Poll(pollRequest(service, id, nonce)); err != nil {
					atomic.AddInt64(&unexpectedErrors, 1)
				} else {
					atomic.AddInt64(&operations, 1)
				}
				pollIndex++
			}
		}(worker)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer func() {
			if recovered := recover(); recovered != nil {
				atomic.AddInt64(&panics, 1)
			}
		}()
		for time.Now().Before(deadline) {
			data, err := service.Snapshot()
			if err != nil {
				atomic.AddInt64(&unexpectedErrors, 1)
			} else {
				replica := impl.NewCmpEnrollmentTransaction(service.Config())
				if err := replica.Restore(data); err != nil {
					atomic.AddInt64(&unexpectedErrors, 1)
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
	}()

	wg.Wait()
	runtime.GC()
	goroutines := runtime.NumGoroutine()
	stats := service.Stats()
	metrics := map[string]any{
		"duration_seconds": duration.Seconds(), "operations": operations,
		"unexpected_errors": unexpectedErrors, "panics": panics,
		"goroutines_after": goroutines, "open": stats.Open,
		"completed": stats.Completed, "certificates": stats.Certificates,
		"tombstones": stats.Tombstones, "polls": stats.Polls,
	}
	trace.Log("mixed_chaos_complete", metrics)
	if panics != 0 || unexpectedErrors != 0 || operations == 0 || stats.Open > config.MaxOpenTransactions {
		return failedCheck("chaos stability invariant failed", metrics)
	}
	return passedCheck(metrics)
}
