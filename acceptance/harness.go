package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	task "gsb/batch67-go-safety-auth-11"
)

const (
	TargetMixedRequests      = 100000
	CallsPerScenario         = 10
	DefaultScenarioCount     = TargetMixedRequests / CallsPerScenario
	DefaultWorkers           = 256
	P99Limit                 = 20 * time.Millisecond
	MixedClock               = "2026-12-09T12:00:00Z"
	AcceptanceAcquirer       = "acquirer-acceptance"
	FamilyFrictionlessReplay = "frictionless-replay"
	FamilyChallengeAttack    = "challenge-unfinished-binding"
	FamilyDuplicateChallenge = "duplicate-challenge"
	FamilyDuplicateConsume   = "duplicate-consume"
	FamilyConcurrentBinding  = "concurrent-binding-race"
	FamilyUnfinishedBudget   = "unfinished-attempt-budget"
	FamilyEdgeBoundary       = "edge-empty-duplicate-unknown"
	FamilySnapshot           = "snapshot-restore"
	FamilyExpiryBoundary     = "expiry-time-boundary"
	FamilyDeviceLimit        = "device-pending-limit"
)

const (
	CatValidIssue         = "valid-issue-consume"
	CatBinding            = "binding-mismatch"
	CatUnfinished         = "unfinished-challenge"
	CatEdge               = "edge-boundary"
	CatSnapshot           = "snapshot-restore"
	CatExpiry             = "expiry-boundary"
	CatDevice             = "device-limit"
	CatDuplicateChallenge = FamilyDuplicateChallenge
	CatDuplicateConsume   = FamilyDuplicateConsume
	FamilyBinding         = CatBinding
	FamilyUnfinished      = CatUnfinished
)

var mixedClock = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

type Options struct {
	Scenarios   int
	Workers     int
	Seed        int64
	EventWriter io.Writer
}

type Miss struct {
	Scenario int    `json:"scenario"`
	Family   string `json:"family"`
	Category string `json:"category"`
	Stage    string `json:"stage"`
	Detail   string `json:"detail"`
	Error    string `json:"error,omitempty"`
}

type Unexpected struct {
	Scenario int    `json:"scenario"`
	Family   string `json:"family"`
	Category string `json:"category"`
	Stage    string `json:"stage"`
	Detail   string `json:"detail"`
	Error    string `json:"error,omitempty"`
}

type CallEvent struct {
	Seq       int64  `json:"seq"`
	Timestamp string `json:"timestamp"`
	Scenario  int    `json:"scenario"`
	Family    string `json:"family"`
	Category  string `json:"category"`
	Stage     string `json:"stage"`
	Judge     bool   `json:"judge"`
	ExpectOK  bool   `json:"expect_ok"`
	OK        bool   `json:"ok"`
	Accepted  bool   `json:"accepted"`
	Error     string `json:"error,omitempty"`
	LatencyUS int64  `json:"latency_us"`
}

type StageSummary struct {
	Count int           `json:"count"`
	Mean  time.Duration `json:"mean"`
	P50   time.Duration `json:"p50"`
	P95   time.Duration `json:"p95"`
	P99   time.Duration `json:"p99"`
	P999  time.Duration `json:"p999"`
	Max   time.Duration `json:"max"`
}

type CategoryReport struct {
	Requests       int64 `json:"requests"`
	ExpectedOK     int64 `json:"expected_ok"`
	ExpectedReject int64 `json:"expected_reject"`
	ObservedOK     int64 `json:"observed_ok"`
	Rejected       int64 `json:"rejected"`
	Misses         int64 `json:"misses"`
}

type Report struct {
	Seed             int64                      `json:"seed"`
	Scenarios        int                        `json:"scenarios"`
	Workers          int                        `json:"workers"`
	Requests         int64                      `json:"requests"`
	StartedAt        time.Time                  `json:"started_at"`
	FinishedAt       time.Time                  `json:"finished_at"`
	Elapsed          time.Duration              `json:"elapsed"`
	Categories       map[string]*CategoryReport `json:"categories"`
	ErrorKinds       map[string]int64           `json:"error_kinds"`
	Stages           map[string]StageSummary    `json:"stages"`
	Misses           []Miss                     `json:"misses"`
	Unexpected       []Unexpected               `json:"unexpected"`
	FinalStats       task.Ds2Stats              `json:"final_stats"`
	AuditError       string                     `json:"audit_error,omitempty"`
	GoroutinesBefore int                        `json:"goroutines_before"`
	GoroutinesAfter  int                        `json:"goroutines_after"`
	GoroutineDelta   int                        `json:"goroutine_delta"`
	MixedMissCount   int                        `json:"mixed_miss_count"`
	UnexpectedCount  int                        `json:"unexpected_count"`
	P99WithinLimit   bool                       `json:"p99_within_limit"`
	Pass             bool                       `json:"pass"`
}

type LatencyReport struct {
	Workers          int                     `json:"workers"`
	SamplesPerWorker int                     `json:"samples_per_worker"`
	TotalSamples     int                     `json:"total_samples"`
	Elapsed          time.Duration           `json:"elapsed"`
	Paths            map[string]StageSummary `json:"paths"`
	IssueP99         time.Duration           `json:"issue_p99"`
	AuditError       string                  `json:"audit_error,omitempty"`
	Pass             bool                    `json:"pass"`
}

type SoakReport struct {
	Duration   time.Duration `json:"duration"`
	Batches    int64         `json:"batches"`
	Requests   int64         `json:"requests"`
	Workers    int           `json:"workers"`
	Pass       bool          `json:"pass"`
	LastReport *Report       `json:"last_report,omitempty"`
}

type groupOutcome struct {
	OK      bool
	Err     error
	Latency time.Duration
}

type runner struct {
	flow     *task.Ds2ChallengeFlow
	opts     Options
	requests atomic.Int64
	seq      atomic.Int64

	mu         sync.Mutex
	categories map[string]*CategoryReport
	errorKinds map[string]int64
	misses     []Miss
	unexpected []Unexpected
	stages     map[string][]time.Duration

	eventMu sync.Mutex
	events  io.Writer

	startedAt        time.Time
	goroutinesBefore int
	goroutinesAfter  int
	auditErr         error
}

func newRunner(opts Options) *runner {
	flow := task.NewDs2ChallengeFlow(task.Ds2Config{
		ChallengeWindow:     2 * time.Minute,
		RequestTTL:          5 * time.Minute,
		MaxAttempts:         3,
		FrictionlessLimit:   5000,
		MaxPendingPerDevice: 1_000_000,
	})
	flow.SetNow(mixedClock)
	return &runner{
		flow:       flow,
		opts:       opts,
		categories: map[string]*CategoryReport{},
		errorKinds: map[string]int64{},
		stages:     map[string][]time.Duration{},
		events:     opts.EventWriter,
		startedAt:  time.Now(),
	}
}

func Percentile(values []time.Duration, q float64) time.Duration {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	index := int(float64(len(sorted)-1) * q)
	if index < 0 {
		index = 0
	}
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}

func Summarize(values []time.Duration) StageSummary {
	if len(values) == 0 {
		return StageSummary{}
	}
	var total time.Duration
	max := values[0]
	for _, value := range values {
		total += value
		if value > max {
			max = value
		}
	}
	return StageSummary{
		Count: len(values),
		Mean:  total / time.Duration(len(values)),
		P50:   Percentile(values, 0.50),
		P95:   Percentile(values, 0.95),
		P99:   Percentile(values, 0.99),
		P999:  Percentile(values, 0.999),
		Max:   max,
	}
}

func errorKind(err error) string {
	if err == nil {
		return "none"
	}
	switch {
	case errors.Is(err, task.ErrInvalidTransaction):
		return "invalid-transaction"
	case errors.Is(err, task.ErrDuplicateTransaction):
		return "duplicate-transaction"
	case errors.Is(err, task.ErrUnknownTransaction):
		return "unknown-transaction"
	case errors.Is(err, task.ErrDeviceLimit):
		return "device-limit"
	case errors.Is(err, task.ErrTransactionExpired):
		return "transaction-expired"
	case errors.Is(err, task.ErrChallengeNotFound):
		return "challenge-not-found"
	case errors.Is(err, task.ErrChallengeClosed):
		return "challenge-closed"
	case errors.Is(err, task.ErrChallengeExpired):
		return "challenge-expired"
	case errors.Is(err, task.ErrWrongChallengeValue):
		return "wrong-challenge-value"
	case errors.Is(err, task.ErrAttemptsExhausted):
		return "attempts-exhausted"
	case errors.Is(err, task.ErrNoAuthValue):
		return "no-auth-value"
	case errors.Is(err, task.ErrBindingMismatch):
		return "binding-mismatch"
	case errors.Is(err, task.ErrValueConsumed):
		return "value-consumed"
	case errors.Is(err, task.ErrBadSnapshot):
		return "bad-snapshot"
	default:
		return fmt.Sprintf("other:%T", err)
	}
}

func (r *runner) categoryLocked(name string) *CategoryReport {
	category := r.categories[name]
	if category == nil {
		category = &CategoryReport{}
		r.categories[name] = category
	}
	return category
}

type callFn func() (bool, error)

func (r *runner) call(scenario int, family, category, stage string, expectOK bool, fn callFn) bool {
	ok, _ := r.record(scenario, family, category, stage, true, expectOK, fn)
	return ok
}

func (r *runner) groupCall(scenario int, family, category, stage string, fn callFn) groupOutcome {
	ok, err := r.record(scenario, family, category, stage, false, false, fn)
	return groupOutcome{OK: ok, Err: err}
}

func (r *runner) record(scenario int, family, category, stage string, judge, expectOK bool, fn callFn) (bool, error) {
	started := time.Now()
	ok, err := fn()
	elapsed := time.Since(started)
	sequence := r.seq.Add(1)
	r.requests.Add(1)
	kind := errorKind(err)

	r.mu.Lock()
	r.stages[stage] = append(r.stages[stage], elapsed)
	categoryReport := r.categoryLocked(category)
	categoryReport.Requests++
	if judge {
		if expectOK {
			categoryReport.ExpectedOK++
		} else {
			categoryReport.ExpectedReject++
		}
	}
	if ok {
		categoryReport.ObservedOK++
	} else {
		categoryReport.Rejected++
	}
	r.errorKinds[kind]++

	if judge && expectOK != ok {
		detail := fmt.Sprintf("expected ok=%v but observed ok=%v", expectOK, ok)
		if expectOK {
			r.unexpected = append(r.unexpected, Unexpected{
				Scenario: scenario, Family: family, Category: category, Stage: stage,
				Detail: detail, Error: kind,
			})
		} else {
			r.misses = append(r.misses, Miss{
				Scenario: scenario, Family: family, Category: category, Stage: stage,
				Detail: detail, Error: kind,
			})
			categoryReport.Misses++
		}
	}
	r.mu.Unlock()

	r.writeEvent(CallEvent{
		Seq:       sequence,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Scenario:  scenario,
		Family:    family,
		Category:  category,
		Stage:     stage,
		Judge:     judge,
		ExpectOK:  expectOK,
		OK:        ok,
		Error:     kind,
		LatencyUS: elapsed.Microseconds(),
	})
	return ok, err
}

func (r *runner) writeEvent(event CallEvent) {
	if r.events == nil {
		return
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return
	}
	r.eventMu.Lock()
	defer r.eventMu.Unlock()
	_, _ = r.events.Write(append(payload, '\n'))
}

func (r *runner) addLatency(stage string, value time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stages[stage] = append(r.stages[stage], value)
}

func (r *runner) addMiss(scenario int, family, category, stage, detail string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.misses = append(r.misses, Miss{
		Scenario: scenario, Family: family, Category: category, Stage: stage,
		Detail: detail, Error: errorKind(err),
	})
	r.categoryLocked(category).Misses++
}

func (r *runner) addUnexpected(scenario int, family, category, stage, detail string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.unexpected = append(r.unexpected, Unexpected{
		Scenario: scenario, Family: family, Category: category, Stage: stage,
		Detail: detail, Error: errorKind(err),
	})
}

func (r *runner) evaluateOneWinner(scenario int, family, category, stage string, outcomes []groupOutcome) {
	winners := 0
	firstRejection := "none"
	for _, outcome := range outcomes {
		if outcome.OK {
			winners++
		} else if outcome.Err != nil && firstRejection == "none" {
			firstRejection = errorKind(outcome.Err)
		}
	}
	if winners > 1 {
		r.addMiss(scenario, family, category, stage,
			fmt.Sprintf("concurrent group produced %d accepted winners, want exactly 1; first rejection=%s", winners, firstRejection), nil)
		return
	}
	if winners == 0 {
		r.addUnexpected(scenario, family, category, stage,
			fmt.Sprintf("concurrent group produced 0 accepted winners, want exactly 1; first rejection=%s", firstRejection), nil)
	}
}

func RunMixed(ctx context.Context, options Options) (*Report, error) {
	if options.Scenarios <= 0 {
		options.Scenarios = DefaultScenarioCount
	}
	if options.Workers <= 0 {
		options.Workers = DefaultWorkers
	}
	runner := newRunner(options)
	runner.goroutinesBefore = runtime.NumGoroutine()

	jobs := make(chan int, options.Scenarios)
	for scenario := 0; scenario < options.Scenarios; scenario++ {
		select {
		case jobs <- scenario:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	close(jobs)

	var waitGroup sync.WaitGroup
	for worker := 0; worker < options.Workers; worker++ {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			for scenario := range jobs {
				runner.scenario(scenario)
			}
		}()
	}
	waitGroup.Wait()

	runtime.GC()
	runner.goroutinesAfter = runtime.NumGoroutine()
	if err := runner.flow.AuditInvariants(); err != nil {
		runner.auditErr = err
		runner.addUnexpected(-1, "audit", "audit", "invariants", err.Error(), err)
	}
	return runner.buildReport(options), nil
}

func (r *runner) buildReport(options Options) *Report {
	r.mu.Lock()
	defer r.mu.Unlock()

	categories := make(map[string]*CategoryReport, len(r.categories))
	for name, category := range r.categories {
		copy := *category
		categories[name] = &copy
	}
	errorKinds := make(map[string]int64, len(r.errorKinds))
	for name, count := range r.errorKinds {
		errorKinds[name] = count
	}
	stages := make(map[string]StageSummary, len(r.stages))
	for name, values := range r.stages {
		stages[name] = Summarize(values)
	}
	misses := append([]Miss(nil), r.misses...)
	unexpected := append([]Unexpected(nil), r.unexpected...)

	report := &Report{
		Seed:             options.Seed,
		Scenarios:        options.Scenarios,
		Workers:          options.Workers,
		Requests:         r.requests.Load(),
		StartedAt:        r.startedAt,
		FinishedAt:       time.Now(),
		Categories:       categories,
		ErrorKinds:       errorKinds,
		Stages:           stages,
		Misses:           misses,
		Unexpected:       unexpected,
		FinalStats:       r.flow.Stats(),
		GoroutinesBefore: r.goroutinesBefore,
		GoroutinesAfter:  r.goroutinesAfter,
		GoroutineDelta:   r.goroutinesAfter - r.goroutinesBefore,
		MixedMissCount:   len(misses),
		UnexpectedCount:  len(unexpected),
	}
	report.Elapsed = report.FinishedAt.Sub(report.StartedAt)
	if r.auditErr != nil {
		report.AuditError = r.auditErr.Error()
	}
	coreStages := []string{
		"request-authentication",
		"complete-challenge",
		"complete-same-challenge-200plus",
		"present-same-auth-concurrent",
	}
	report.P99WithinLimit = true
	for _, stageName := range coreStages {
		if summary, ok := stages[stageName]; ok && summary.P99 > P99Limit {
			report.P99WithinLimit = false
		}
	}
	report.Pass = report.Requests == int64(options.Scenarios*CallsPerScenario) &&
		len(misses) == 0 && len(unexpected) == 0 && report.AuditError == "" && report.P99WithinLimit
	return report
}

func RunLatency(ctx context.Context, samplesPerWorker, workers int) (*LatencyReport, error) {
	if workers <= 0 {
		workers = DefaultWorkers
	}
	if samplesPerWorker <= 0 {
		samplesPerWorker = 200
	}
	flow := task.NewDs2ChallengeFlow(task.Ds2Config{
		ChallengeWindow:     2 * time.Minute,
		RequestTTL:          5 * time.Minute,
		MaxAttempts:         3,
		FrictionlessLimit:   5000,
		MaxPendingPerDevice: 1_000_000,
	})
	flow.SetNow(mixedClock)

	var sequence atomic.Int64
	var waitGroup sync.WaitGroup
	var mergeMu sync.Mutex
	merged := map[string][]time.Duration{}
	started := time.Now()

	for worker := 0; worker < workers; worker++ {
		waitGroup.Add(1)
		go func(workerID int) {
			defer waitGroup.Done()
			local := map[string][]time.Duration{}
			for sample := 0; sample < samplesPerWorker; sample++ {
				index := sequence.Add(1)
				id := fmt.Sprintf("lat-%06d-%06d", workerID, sample)
				highAmount := index%2 == 1
				amount := int64(1000 + index%4000)
				if highAmount {
					amount = int64(5001 + index%5000)
				}
				currency := "EUR"
				if index%3 == 0 {
					currency = "USD"
				}
				request := task.TransactionRequest{
					TransactionID:     id,
					Amount:            amount,
					Currency:          currency,
					Acquirer:          AcceptanceAcquirer,
					DeviceFingerprint: "device-" + id,
				}

				issueStart := time.Now()
				stageStart := time.Now()
				if _, err := flow.SubmitTransaction(request); err != nil {
					continue
				}
				local["submit"] = append(local["submit"], time.Since(stageStart))

				stageStart = time.Now()
				transaction, err := flow.RequestAuthentication(id)
				if err != nil {
					continue
				}
				local["request-authentication"] = append(local["request-authentication"], time.Since(stageStart))

				authValue := transaction.AuthValue
				if transaction.Status == task.StatusChallengeRequired {
					challenge, challengeFound := flow.ChallengeOf(id)
					if challengeFound {
						stageStart = time.Now()
						completed, completeErr := flow.CompleteChallenge(id, challenge.Value)
						if completeErr == nil {
							authValue = completed.AuthValue
							local["complete-challenge"] = append(local["complete-challenge"], time.Since(stageStart))
						}
					}
				}
				local["issue-submit-to-auth"] = append(local["issue-submit-to-auth"], time.Since(issueStart))
				if authValue == "" {
					continue
				}
				_ = ctx
			}
			mergeMu.Lock()
			for stage, values := range local {
				merged[stage] = append(merged[stage], values...)
			}
			mergeMu.Unlock()
		}(worker)
	}
	waitGroup.Wait()
	elapsed := time.Since(started)

	paths := make(map[string]StageSummary, len(merged))
	for stage, values := range merged {
		paths[stage] = Summarize(values)
	}
	auditError := ""
	if err := flow.AuditInvariants(); err != nil {
		auditError = err.Error()
	}
	issueP99 := paths["issue-submit-to-auth"].P99
	return &LatencyReport{
		Workers:          workers,
		SamplesPerWorker: samplesPerWorker,
		TotalSamples:     workers * samplesPerWorker,
		Elapsed:          elapsed,
		Paths:            paths,
		IssueP99:         issueP99,
		AuditError:       auditError,
		Pass:             auditError == "" && issueP99 <= P99Limit,
	}, nil
}

func RunSoak(ctx context.Context, duration time.Duration, workers int) (*SoakReport, error) {
	if workers <= 0 {
		workers = DefaultWorkers
	}
	deadline := time.Now().Add(duration)
	report := &SoakReport{Duration: duration, Workers: workers}
	for batch := 1; time.Now().Before(deadline); batch++ {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		batchReport, err := RunMixed(ctx, Options{Scenarios: 500, Workers: workers})
		if err != nil {
			return report, err
		}
		report.Batches++
		report.Requests += batchReport.Requests
		report.LastReport = batchReport
		if !batchReport.Pass {
			report.Pass = false
			return report, fmt.Errorf("soak batch %d failed: misses=%d unexpected=%d audit=%q",
				batch, len(batchReport.Misses), len(batchReport.Unexpected), batchReport.AuditError)
		}
	}
	report.Pass = true
	return report, nil
}

var _ = json.Marshal
