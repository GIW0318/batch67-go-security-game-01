package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	otp "gsb/batch67-go-safety-auth-12"
)

var fixedClock = time.Date(2026, 11, 4, 8, 30, 0, 0, time.UTC)
var auditKey = []byte("0123456789abcdef0123456789abcdef")

type throughputReport struct {
	Submissions        int     `json:"submissions"`
	ElapsedMS          float64 `json:"elapsed_ms"`
	OperationsPerSec   float64 `json:"operations_per_sec"`
	DecryptOperations  int64   `json:"decrypt_operations"`
	DecryptPerVerify   float64 `json:"decrypt_per_verify"`
	ThresholdOpsPerSec float64 `json:"threshold_ops_per_sec"`
	Pass               bool    `json:"pass"`
}

type mixedReport struct {
	Submissions        int   `json:"submissions"`
	Workers            int   `json:"workers"`
	WorkloadAccepts    int64 `json:"workload_accepts"`
	AttackFalseAccepts int64 `json:"attack_false_accepts"`
	Panics             int64 `json:"panics"`
	UnexpectedErrors   int64 `json:"unexpected_errors"`
	Rejected           int64 `json:"rejected"`
	Frozen             int64 `json:"frozen"`
	ResyncRequired     int64 `json:"resync_required"`
	DailyLimited       int64 `json:"daily_limited"`
	AcceptedCountersOK bool  `json:"accepted_counters_strictly_increasing"`
	TraceEvents        int   `json:"trace_events"`
	Pass               bool  `json:"pass"`
}

type stressReport struct {
	Submissions      int64   `json:"submissions"`
	Workers          int     `json:"workers"`
	Accepted         int64   `json:"accepted"`
	FalseAccepts     int64   `json:"false_accepts"`
	Panics           int64   `json:"panics"`
	UnexpectedErrors int64   `json:"unexpected_errors"`
	GoroutinesAfter  int     `json:"goroutines_after"`
	ElapsedMS        float64 `json:"elapsed_ms"`
	Pass             bool    `json:"pass"`
}

type report struct {
	StartedAt  time.Time         `json:"started_at"`
	FinishedAt time.Time         `json:"finished_at"`
	GoVersion  string            `json:"go_version"`
	NumCPU     int               `json:"num_cpu"`
	Phase      string            `json:"phase"`
	Throughput *throughputReport `json:"throughput,omitempty"`
	Mixed      *mixedReport      `json:"mixed,omitempty"`
	Stress     *stressReport     `json:"stress,omitempty"`
	Pass       bool              `json:"pass"`
	Failures   []string          `json:"failures"`
	TracePath  string            `json:"trace_path"`
	ReportPath string            `json:"report_path"`
}

type traceEvent struct {
	Time      time.Time `json:"time"`
	Sequence  int64     `json:"seq"`
	Phase     string    `json:"phase"`
	Worker    int       `json:"worker,omitempty"`
	Token     string    `json:"token,omitempty"`
	Kind      string    `json:"kind"`
	Attack    bool      `json:"attack"`
	Accepted  bool      `json:"accepted"`
	Error     string    `json:"error,omitempty"`
	ElapsedNS int64     `json:"elapsed_ns"`
}

type traceLogger struct {
	events chan traceEvent
	done   chan struct{}
	count  atomic.Int64
}

func newTraceLogger(path string) (*traceLogger, error) {
	if path == "" {
		return &traceLogger{}, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	file, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	logger := &traceLogger{events: make(chan traceEvent, 4096), done: make(chan struct{})}
	go func() {
		defer close(logger.done)
		encoder := json.NewEncoder(file)
		for event := range logger.events {
			_ = encoder.Encode(event)
			logger.count.Add(1)
		}
		_ = file.Close()
	}()
	return logger, nil
}

func (l *traceLogger) emit(event traceEvent) {
	if l == nil || l.events == nil {
		return
	}
	l.events <- event
}

func (l *traceLogger) close() int {
	if l == nil || l.events == nil {
		return 0
	}
	close(l.events)
	<-l.done
	return int(l.count.Load())
}

func sealAuditOTP(publicID, privateID string, counter, timestamp, session int, seed uint64) string {
	nonce := make([]byte, 12)
	binary.BigEndian.PutUint32(nonce[0:4], uint32(counter))
	binary.BigEndian.PutUint64(nonce[4:12], seed)
	otp, err := otp.SealOtp(auditKey, otp.OtpPayload{
		PublicID:       publicID,
		PrivateID:      privateID,
		Counter:        counter,
		Timestamp:      timestamp,
		SessionCounter: session,
	}, nonce)
	if err != nil {
		panic(err)
	}
	return otp
}

func runThroughput(submissions int) (*throughputReport, error) {
	verifier := otp.NewYubicoOtpCounter(otp.OtpConfig{ResyncWindow: 1000, DailyLimit: 0, MaxFailures: 0})
	verifier.SetNow(fixedClock)
	publicID := "perf-token"
	if _, err := verifier.Register(otp.TokenRegistration{
		PublicID:  publicID,
		Key:       auditKey,
		PrivateID: "private-perf-token",
		Counter:   0,
		Timestamp: 0,
	}); err != nil {
		return nil, err
	}

	passwords := make([]string, submissions)
	for index := 0; index < submissions; index++ {
		counter := index + 1
		passwords[index] = sealAuditOTP(publicID, "private-perf-token", counter, counter, counter%251, uint64(counter))
	}
	runtime.GC()

	beforeDecrypt := verifier.DecryptOperations()
	start := time.Now()
	for index, password := range passwords {
		result, err := verifier.Verify(password)
		if err != nil {
			return nil, fmt.Errorf("verify %d: %w", index+1, err)
		}
		if !result.Accepted || result.HighWater != index+1 {
			return nil, fmt.Errorf("verify %d result=%+v", index+1, result)
		}
	}
	elapsed := time.Since(start)
	decryptOperations := verifier.DecryptOperations() - beforeDecrypt
	opsPerSecond := float64(submissions) / elapsed.Seconds()
	decryptPerVerify := float64(decryptOperations) / float64(submissions)
	return &throughputReport{
		Submissions:        submissions,
		ElapsedMS:          float64(elapsed.Microseconds()) / 1000,
		OperationsPerSec:   opsPerSecond,
		DecryptOperations:  decryptOperations,
		DecryptPerVerify:   decryptPerVerify,
		ThresholdOpsPerSec: 20000,
		Pass:               opsPerSecond >= 20000 && decryptPerVerify <= 1,
	}, nil
}

type auditCase struct {
	Token  string
	OTP    string
	Kind   string
	Attack bool
}

func buildMixedCases(total, tokenCount int) ([]auditCase, map[string]string) {
	cases := make([]auditCase, 0, total)
	bases := make(map[string]string, tokenCount)

	type attacks struct {
		Base         string
		SameCounter  string
		RollbackFar  string
		RollbackNear string
		ForwardFar   string
		Malformed    string
		Tampered     string
	}
	all := make([]attacks, tokenCount)
	for tokenIndex := 0; tokenIndex < tokenCount; tokenIndex++ {
		publicID := fmt.Sprintf("mixed-token-%02d", tokenIndex)
		privateID := "private-" + publicID
		base := sealAuditOTP(publicID, privateID, 1001, 1001, 1, uint64(tokenIndex)*1000+1)
		encoded := base[strings.IndexByte(base, '.')+1:]
		mutated := []byte(encoded)
		if mutated[len(mutated)-1] == 'A' {
			mutated[len(mutated)-1] = 'B'
		} else {
			mutated[len(mutated)-1] = 'A'
		}
		all[tokenIndex] = attacks{
			Base:         base,
			SameCounter:  sealAuditOTP(publicID, privateID, 1001, 1001, 2, uint64(tokenIndex)*1000+2),
			RollbackFar:  sealAuditOTP(publicID, privateID, 1, 1, 10, uint64(tokenIndex)*1000+10),
			RollbackNear: sealAuditOTP(publicID, privateID, 999, 999, 11, uint64(tokenIndex)*1000+11),
			ForwardFar:   sealAuditOTP(publicID, privateID, 5000, 5000, 12, uint64(tokenIndex)*1000+12),
			Malformed:    publicID + ".not-a-valid-otp",
			Tampered:     publicID + "." + string(mutated),
		}
		bases[publicID] = base
	}
	unknown := sealAuditOTP("unknown-token", "private-unknown-token", 1001, 1001, 1, 999999)
	fresh := make([]int, tokenCount)

	for index := 0; index < total; index++ {
		tokenIndex := index % tokenCount
		publicID := fmt.Sprintf("mixed-token-%02d", tokenIndex)
		attack := all[tokenIndex]
		switch index % 12 {
		case 0:
			cases = append(cases, auditCase{Token: publicID, OTP: attack.Base, Kind: "exact-replay", Attack: true})
		case 1:
			cases = append(cases, auditCase{Token: publicID, OTP: attack.SameCounter, Kind: "same-counter-new-session", Attack: true})
		case 2:
			cases = append(cases, auditCase{Token: publicID, OTP: attack.RollbackFar, Kind: "counter-rollback-far", Attack: true})
		case 3:
			cases = append(cases, auditCase{Token: publicID, OTP: attack.RollbackNear, Kind: "counter-rollback-near", Attack: true})
		case 4:
			cases = append(cases, auditCase{Token: publicID, OTP: attack.ForwardFar, Kind: "counter-window-overflow", Attack: true})
		case 5:
			cases = append(cases, auditCase{Token: publicID, OTP: attack.Malformed, Kind: "malformed-known", Attack: true})
		case 6:
			cases = append(cases, auditCase{Token: publicID, OTP: "", Kind: "empty", Attack: true})
		case 7:
			cases = append(cases, auditCase{Token: publicID, OTP: unknown, Kind: "unknown-public-id", Attack: true})
		case 8:
			cases = append(cases, auditCase{Token: publicID, OTP: attack.Tampered, Kind: "tampered-ciphertext", Attack: true})
		default:
			counter := 1002 + fresh[tokenIndex]
			fresh[tokenIndex]++
			cases = append(cases, auditCase{
				Token:  publicID,
				OTP:    sealAuditOTP(publicID, "private-"+publicID, counter, 1000+counter, counter%251, uint64(counter)),
				Kind:   "fresh-sequential",
				Attack: false,
			})
		}
	}
	return cases, bases
}

type job struct {
	sequence int64
	caseItem auditCase
}

func runMixed(total, workers int, tracer *traceLogger) (*mixedReport, error) {
	cases, bases := buildMixedCases(total, 16)
	verifier := otp.NewYubicoOtpCounter(otp.OtpConfig{ResyncWindow: 64, DailyLimit: 0, MaxFailures: 0})
	verifier.SetNow(fixedClock)
	for publicID, base := range bases {
		if _, err := verifier.Register(otp.TokenRegistration{PublicID: publicID, Key: auditKey, PrivateID: "private-" + publicID, Counter: 1000, Timestamp: 1000}); err != nil {
			return nil, err
		}
		result, err := verifier.Verify(base)
		if err != nil || !result.Accepted {
			return nil, fmt.Errorf("setup base %s: %w", publicID, err)
		}
	}

	jobs := make(chan job)
	var wg sync.WaitGroup
	var falseAccepts, accepts, panics, unexpected, rejected, frozen, resync, daily atomic.Int64
	var acceptMu sync.Mutex
	acceptedCounters := map[string][]int{}
	var sequence atomic.Int64

	for workerID := 0; workerID < workers; workerID++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for item := range jobs {
				started := time.Now()
				var recovered any
				var result otp.OtpResult
				var err error
				func() {
					defer func() { recovered = recover() }()
					result, err = verifier.Verify(item.caseItem.OTP)
				}()
				elapsed := time.Since(started)
				accepted := err == nil && result.Accepted
				if recovered != nil {
					panics.Add(1)
					tracer.emit(traceEvent{Time: time.Now(), Sequence: item.sequence, Phase: "mixed", Worker: worker, Token: item.caseItem.Token, Kind: item.caseItem.Kind, Attack: item.caseItem.Attack, Error: fmt.Sprint(recovered), ElapsedNS: elapsed.Nanoseconds()})
					continue
				}
				if accepted {
					accepts.Add(1)
					if item.caseItem.Attack {
						falseAccepts.Add(1)
					}
					acceptMu.Lock()
					acceptedCounters[item.caseItem.Token] = append(acceptedCounters[item.caseItem.Token], result.Counter)
					acceptMu.Unlock()
				} else {
					switch {
					case errors.Is(err, otp.ErrTokenFrozen):
						frozen.Add(1)
					case errors.Is(err, otp.ErrResyncRequired):
						resync.Add(1)
					case errors.Is(err, otp.ErrDailyLimit):
						daily.Add(1)
					case errors.Is(err, otp.ErrOtpRejected):
						rejected.Add(1)
					default:
						unexpected.Add(1)
					}
				}
				tracer.emit(traceEvent{
					Time: time.Now(), Sequence: item.sequence, Phase: "mixed", Worker: worker,
					Token: item.caseItem.Token, Kind: item.caseItem.Kind, Attack: item.caseItem.Attack,
					Accepted: accepted, Error: errorString(err), ElapsedNS: elapsed.Nanoseconds(),
				})
			}
		}(workerID)
	}

	for _, item := range cases {
		jobs <- job{sequence: sequence.Add(1), caseItem: item}
	}
	close(jobs)
	wg.Wait()

	countersOK := true
	acceptMu.Lock()
	for publicID := range bases {
		counters := acceptedCounters[publicID]
		seen := make(map[int]struct{}, len(counters))
		maximum := 1001
		for _, counter := range counters {
			if _, duplicate := seen[counter]; duplicate {
				countersOK = false
			}
			seen[counter] = struct{}{}
			if counter > maximum {
				maximum = counter
			}
		}
		record, exists := verifier.Token(publicID)
		if !exists || record.Counter != maximum {
			countersOK = false
		}
	}
	acceptMu.Unlock()

	return &mixedReport{
		Submissions:        total,
		Workers:            workers,
		WorkloadAccepts:    accepts.Load(),
		AttackFalseAccepts: falseAccepts.Load(),
		Panics:             panics.Load(),
		UnexpectedErrors:   unexpected.Load(),
		Rejected:           rejected.Load(),
		Frozen:             frozen.Load(),
		ResyncRequired:     resync.Load(),
		DailyLimited:       daily.Load(),
		AcceptedCountersOK: countersOK,
		TraceEvents:        0,
		Pass:               falseAccepts.Load() == 0 && panics.Load() == 0 && unexpected.Load() == 0 && countersOK,
	}, nil
}

func runStress(submissions int64, workers int) (*stressReport, error) {
	verifier := otp.NewYubicoOtpCounter(otp.OtpConfig{ResyncWindow: 10, DailyLimit: 0, MaxFailures: 3})
	verifier.SetNow(fixedClock)
	publicID := "stress-token"
	if _, err := verifier.Register(otp.TokenRegistration{PublicID: publicID, Key: auditKey, PrivateID: "private-stress-token", Counter: 0, Timestamp: 1000}); err != nil {
		return nil, err
	}
	password := sealAuditOTP(publicID, "private-stress-token", 1, 1001, 1, 1)

	stopSampler := make(chan struct{})
	var samplerWG sync.WaitGroup
	samplerWG.Add(1)
	go func() {
		defer samplerWG.Done()
		for {
			select {
			case <-stopSampler:
				return
			default:
				_ = verifier.Stats()
				_, _ = verifier.Token(publicID)
				_, _ = verifier.Snapshot()
				runtime.Gosched()
			}
		}
	}()

	jobs := make(chan struct{})
	var wg sync.WaitGroup
	var accepted, panics, unexpected atomic.Int64
	start := time.Now()
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range jobs {
				func() {
					defer func() {
						if recover() != nil {
							panics.Add(1)
						}
					}()
					_, err := verifier.Verify(password)
					if err == nil {
						accepted.Add(1)
					} else if !errors.Is(err, otp.ErrOtpRejected) && !errors.Is(err, otp.ErrTokenFrozen) {
						unexpected.Add(1)
					}
				}()
			}
		}()
	}
	for index := int64(0); index < submissions; index++ {
		jobs <- struct{}{}
	}
	close(jobs)
	wg.Wait()
	close(stopSampler)
	samplerWG.Wait()
	elapsed := time.Since(start)
	runtime.GC()

	return &stressReport{
		Submissions:      submissions,
		Workers:          workers,
		Accepted:         accepted.Load(),
		FalseAccepts:     accepted.Load() - 1,
		Panics:           panics.Load(),
		UnexpectedErrors: unexpected.Load(),
		GoroutinesAfter:  runtime.NumGoroutine(),
		ElapsedMS:        float64(elapsed.Microseconds()) / 1000,
		Pass:             accepted.Load() == 1 && panics.Load() == 0 && unexpected.Load() == 0,
	}, nil
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func main() {
	phase := flag.String("phase", "all", "phase: throughput, mixed, stress, all")
	throughputN := flag.Int("throughput-n", 200000, "prebuilt unique OTPs for throughput")
	mixedN := flag.Int("mixed-n", 100000, "mixed adversarial submissions")
	stressN := flag.Int64("stress-n", 100000, "repeated identical OTP submissions")
	workers := flag.Int("workers", 32, "concurrent workers")
	reportPath := flag.String("report", "artifacts/acceptance-report.json", "JSON report path")
	tracePath := flag.String("trace", "artifacts/replay-trace.jsonl", "JSONL trace path")
	flag.Parse()

	started := time.Now()
	rep := report{StartedAt: started, GoVersion: runtime.Version(), NumCPU: runtime.NumCPU(), Phase: *phase, TracePath: *tracePath, ReportPath: *reportPath}
	tracer, err := newTraceLogger(*tracePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create trace: %v\n", err)
		os.Exit(2)
	}

	runThroughputPhase := *phase == "all" || *phase == "throughput"
	runMixedPhase := *phase == "all" || *phase == "mixed"
	runStressPhase := *phase == "all" || *phase == "stress"

	if runThroughputPhase {
		throughput, err := runThroughput(*throughputN)
		if err != nil {
			rep.Failures = append(rep.Failures, "throughput: "+err.Error())
		} else {
			rep.Throughput = throughput
			fmt.Printf("throughput: n=%d %.0f ops/s (%.3f ms/op), decrypt=%.3f/op pass=%v\n", throughput.Submissions, throughput.OperationsPerSec, throughput.ElapsedMS/float64(throughput.Submissions)*1000, throughput.DecryptPerVerify, throughput.Pass)
			if !throughput.Pass {
				rep.Failures = append(rep.Failures, fmt.Sprintf("throughput threshold failed: %.0f ops/s, %.3f decrypt/op", throughput.OperationsPerSec, throughput.DecryptPerVerify))
			}
		}
	}
	if runMixedPhase {
		mixed, err := runMixed(*mixedN, *workers, tracer)
		if err != nil {
			rep.Failures = append(rep.Failures, "mixed: "+err.Error())
		} else {
			rep.Mixed = mixed
			fmt.Printf("mixed: n=%d workers=%d accepts=%d attack_false=%d panics=%d counters_ok=%v pass=%v\n", mixed.Submissions, mixed.Workers, mixed.WorkloadAccepts, mixed.AttackFalseAccepts, mixed.Panics, mixed.AcceptedCountersOK, mixed.Pass)
			if !mixed.Pass {
				rep.Failures = append(rep.Failures, fmt.Sprintf("mixed safety failed: false=%d panics=%d unexpected=%d counters_ok=%v", mixed.AttackFalseAccepts, mixed.Panics, mixed.UnexpectedErrors, mixed.AcceptedCountersOK))
			}
		}
	}
	if runStressPhase {
		stress, err := runStress(*stressN, *workers)
		if err != nil {
			rep.Failures = append(rep.Failures, "stress: "+err.Error())
		} else {
			rep.Stress = stress
			fmt.Printf("stress: n=%d workers=%d accepted=%d panics=%d goroutines=%d elapsed=%.1fms pass=%v\n", stress.Submissions, stress.Workers, stress.Accepted, stress.Panics, stress.GoroutinesAfter, stress.ElapsedMS, stress.Pass)
			if !stress.Pass {
				rep.Failures = append(rep.Failures, fmt.Sprintf("stress stability failed: accepted=%d panics=%d unexpected=%d", stress.Accepted, stress.Panics, stress.UnexpectedErrors))
			}
		}
	}

	traceCount := tracer.close()
	if rep.Mixed != nil {
		rep.Mixed.TraceEvents = traceCount
		fmt.Printf("trace: events=%d path=%s\n", traceCount, *tracePath)
	}
	rep.FinishedAt = time.Now()
	rep.Pass = len(rep.Failures) == 0
	if err := os.MkdirAll(filepath.Dir(*reportPath), 0o755); err == nil {
		data, marshalErr := json.MarshalIndent(rep, "", "  ")
		if marshalErr == nil {
			_ = os.WriteFile(*reportPath, data, 0o644)
		}
	}

	if !rep.Pass {
		for _, failure := range rep.Failures {
			fmt.Fprintln(os.Stderr, "FAIL:", failure)
		}
		os.Exit(1)
	}
	fmt.Println("ACCEPTANCE PASS")
}
