package main

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	mathrand "math/rand"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"runtime/trace"
	"sync"
	"time"

	impl "gsb/batch67-go-safety-auth-01"
	"gsb/batch67-go-safety-auth-01/internal/srpwire"
)

//go:embed rfc3526_2048.hex
var rfc35262048Hex string

const (
	jobCorrect    = "correct"
	jobDropRetry  = "drop-retry"
	jobWrong      = "wrong-password"
	jobStale      = "stale-generation"
	jobReregister = "reregister"
)

type job struct {
	index   int
	kind    string
	account int
}

type pacer struct {
	interval time.Duration
	mu       sync.Mutex
	next     time.Time
}

func newPacer(perMinute int) *pacer {
	if perMinute <= 0 {
		return nil
	}
	return &pacer{interval: time.Minute / time.Duration(perMinute)}
}

func (p *pacer) wait(ctx context.Context) error {
	p.mu.Lock()
	now := time.Now()
	if p.next.IsZero() {
		p.next = now
	}
	wait := p.next.Sub(now)
	if wait < 0 {
		wait = 0
		p.next = now
	}
	p.next = p.next.Add(p.interval)
	p.mu.Unlock()

	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type accountState struct {
	mu         sync.RWMutex
	credential impl.Credential
	passwords  map[int]string
}

func (s *accountState) snapshot() (impl.Credential, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.credential, s.passwords[s.credential.Generation]
}

func (s *accountState) rememberCredential(credential impl.Credential, password string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.passwords[credential.Generation] = password
	if credential.Generation > s.credential.Generation {
		s.credential = credential
	}
}

func (s *accountState) adoptCredentialIfNewer(credential impl.Credential) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if credential.Generation > s.credential.Generation {
		s.credential = credential
	}
}

type runner struct {
	cfg      *Config
	exchange *impl.SrpVerifierExchange
	group    *srpwire.Group
	metrics  *metrics
	states   []*accountState
	pacers   []*pacer
}

type memoryMax struct {
	mu        sync.Mutex
	samples   int
	rss       uint64
	heapAlloc uint64
	heapSys   uint64
}

func (m *memoryMax) sample() {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	rss := readRSSBytes()
	m.mu.Lock()
	m.samples++
	if rss > m.rss {
		m.rss = rss
	}
	if stats.HeapAlloc > m.heapAlloc {
		m.heapAlloc = stats.HeapAlloc
	}
	if stats.Sys > m.heapSys {
		m.heapSys = stats.Sys
	}
	m.mu.Unlock()
}

func accountName(index int) string {
	return fmt.Sprintf("acct-%04d", index)
}

func randomToken(bytesLen int) string {
	raw := make([]byte, bytesLen)
	if _, err := rand.Read(raw); err != nil {
		return fmt.Sprintf("fallback-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(raw)
}

func publicFromScalar(group *srpwire.Group, scalar *big.Int) string {
	return new(big.Int).Exp(group.Generator, scalar, group.Prime).String()
}

func validClientPublic(group *srpwire.Group) (string, *big.Int, error) {
	for attempt := 0; attempt < 32; attempt++ {
		secret, err := srpwire.RandomScalar()
		if err != nil {
			return "", nil, err
		}
		public := new(big.Int).Exp(group.Generator, secret, group.Prime)
		if _, ok := srpwire.ParsePublic(public.String(), group.Prime); ok {
			return public.String(), secret, nil
		}
	}
	return "", nil, errors.New("failed to generate valid client public value")
}

func resolveSRPConfig(cfg *Config) (impl.SrpConfig, *srpwire.Group, error) {
	primeText := cfg.Prime
	generatorText := cfg.Generator
	modulusBits := cfg.ModulusBits

	switch cfg.Group {
	case "toy":
		if primeText == "" {
			primeText = "23"
		}
		if generatorText == "" {
			generatorText = "5"
		}
		if modulusBits < 0 {
			modulusBits = 64
		}
	case "rfc3526-2048":
		if primeText == "" {
			prime, ok := new(big.Int).SetString(rfc35262048Hex, 16)
			if !ok {
				return impl.SrpConfig{}, nil, errors.New("embedded RFC 3526 2048 prime is invalid")
			}
			primeText = prime.String()
		}
		if generatorText == "" {
			generatorText = "2"
		}
		if modulusBits < 0 {
			modulusBits = 2048
		}
	case "custom":
		if primeText == "" || generatorText == "" {
			return impl.SrpConfig{}, nil, errors.New("custom group requires --prime and --generator")
		}
		if modulusBits < 0 {
			modulusBits = 0
		}
	default:
		return impl.SrpConfig{}, nil, fmt.Errorf("unknown group %q", cfg.Group)
	}

	group, err := srpwire.ParseGroup(primeText, generatorText, modulusBits)
	if err != nil {
		return impl.SrpConfig{}, nil, fmt.Errorf("parse group: %w", err)
	}
	cfg.Prime = group.PrimeText
	cfg.Generator = group.GeneratorText
	cfg.ModulusBits = modulusBits

	srpConfig := impl.SrpConfig{
		Prime:         group.PrimeText,
		Generator:     group.GeneratorText,
		ModulusBits:   modulusBits,
		MaxHandshakes: cfg.MaxHandshakes,
		MaxPending:    cfg.MaxPending,
	}
	return srpConfig, group, nil
}

func buildJobs(total, accounts int, seed int64) []job {
	jobs := make([]job, total)
	accountSequence := make([]int, 0, total)
	for account := 0; account < accounts; account++ {
		for count := 0; count < total/accounts; count++ {
			accountSequence = append(accountSequence, account)
		}
	}
	for len(accountSequence) < total {
		accountSequence = append(accountSequence, len(accountSequence)%accounts)
	}
	rng := mathrand.New(mathrand.NewSource(seed))
	rng.Shuffle(len(accountSequence), func(i, j int) {
		accountSequence[i], accountSequence[j] = accountSequence[j], accountSequence[i]
	})
	for i := 0; i < total; i++ {
		kind := jobCorrect
		switch i % 100 {
		case 70, 71, 72, 73, 74:
			kind = jobDropRetry
		case 75, 76, 77, 78, 79, 80, 81, 82, 83, 84:
			kind = jobWrong
		case 85, 86, 87, 88, 89, 90, 91, 92, 93, 94:
			kind = jobStale
		case 95, 96, 97, 98, 99:
			kind = jobReregister
		}
		jobs[i] = job{index: i, kind: kind, account: accountSequence[i]}
	}
	return jobs
}

func executeLoad(cfg *Config) (*Report, error) {
	if cfg.Total <= 0 || cfg.Accounts <= 0 || cfg.Workers <= 0 {
		return nil, errors.New("total, accounts and workers must be positive")
	}
	srpConfig, group, err := resolveSRPConfig(cfg)
	if err != nil {
		return nil, err
	}

	if cfg.CPUProfilePath != "" {
		file, err := os.Create(cfg.CPUProfilePath)
		if err != nil {
			return nil, err
		}
		if err := pprof.StartCPUProfile(file); err != nil {
			_ = file.Close()
			return nil, err
		}
		defer func() {
			pprof.StopCPUProfile()
			_ = file.Close()
		}()
	}
	if cfg.TracePath != "" {
		file, err := os.Create(cfg.TracePath)
		if err != nil {
			return nil, err
		}
		if err := trace.Start(file); err != nil {
			_ = file.Close()
			return nil, err
		}
		defer func() {
			trace.Stop()
			_ = file.Close()
		}()
	}
	if cfg.MemoryProfilePath != "" {
		file, err := os.Create(cfg.MemoryProfilePath)
		if err != nil {
			return nil, err
		}
		defer func() {
			runtime.GC()
			_ = pprof.WriteHeapProfile(file)
			_ = file.Close()
		}()
	}

	exchange := impl.NewSrpVerifierExchange(srpConfig)
	exchange.SetEpoch(1)
	metrics := newMetrics()
	runner := &runner{
		cfg:      cfg,
		exchange: exchange,
		group:    group,
		metrics:  metrics,
		states:   make([]*accountState, cfg.Accounts),
		pacers:   make([]*pacer, cfg.Accounts),
	}

	for i := 0; i < cfg.Accounts; i++ {
		name := accountName(i)
		firstPassword := fmt.Sprintf("initial-password-%04d-%d", i, cfg.Seed)
		first, err := exchange.Register(name, firstPassword)
		if err != nil {
			return nil, fmt.Errorf("register initial account %s: %w", name, err)
		}
		secondPassword := fmt.Sprintf("setup-generation-password-%04d-%d", i, cfg.Seed)
		current, err := exchange.Register(name, secondPassword)
		if err != nil {
			return nil, fmt.Errorf("register setup generation %s: %w", name, err)
		}
		runner.states[i] = &accountState{
			credential: current,
			passwords: map[int]string{
				first.Generation:   firstPassword,
				current.Generation: secondPassword,
			},
		}
		runner.pacers[i] = newPacer(cfg.RatePerAccount)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	memoryMax := &memoryMax{}
	stopMemory := make(chan struct{})
	var memoryWg sync.WaitGroup
	memoryWg.Add(1)
	go func() {
		defer memoryWg.Done()
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				memoryMax.sample()
			case <-stopMemory:
				return
			}
		}
	}()

	jobs := buildJobs(cfg.Total, cfg.Accounts, cfg.Seed)
	startedAt := time.Now()
	jobCh := make(chan job, cfg.Workers*4)
	var workerWg sync.WaitGroup
	for worker := 0; worker < cfg.Workers; worker++ {
		workerWg.Add(1)
		go func() {
			defer workerWg.Done()
			for current := range jobCh {
				runner.runJob(ctx, current)
			}
		}()
	}
	for _, current := range jobs {
		jobCh <- current
	}
	close(jobCh)
	workerWg.Wait()
	finishedAt := time.Now()

	close(stopMemory)
	memoryWg.Wait()
	memoryMax.sample()

	stageSummaries := make(map[string]latencySummary)
	metrics.latencyMu.Lock()
	for name, samples := range metrics.stages {
		stageSummaries[name] = summarizeDurations(samples)
	}
	latencySummary := summarizeDurations(metrics.latencies)
	metrics.latencyMu.Unlock()
	rateSummary := metrics.rateSummary()
	serverStats := exchange.Stats()

	memoryMax.mu.Lock()
	memoryReport := MemoryReport{
		Samples:        memoryMax.samples,
		RSSMaxMB:       float64(memoryMax.rss) / (1024 * 1024),
		HeapAllocMaxMB: float64(memoryMax.heapAlloc) / (1024 * 1024),
		HeapSysMaxMB:   float64(memoryMax.heapSys) / (1024 * 1024),
	}
	memoryMax.mu.Unlock()

	counts := map[string]int64{
		"total":             metrics.total.Load(),
		"correctJobs":       metrics.correctJobs.Load(),
		"dropRetryJobs":     metrics.dropRetryJobs.Load(),
		"wrongPasswordJobs": metrics.wrongPasswordJobs.Load(),
		"staleJobs":         metrics.staleJobs.Load(),
		"reregisterJobs":    metrics.reregisterJobs.Load(),
		"successfulLogins":  metrics.successfulLogins.Load(),
		"mismatchKeys":      metrics.mismatchKeys.Load(),
		"proofMismatches":   metrics.proofMismatches.Load(),
		"staleAccepted":     metrics.staleAccepted.Load(),
		"falseReject":       metrics.falseReject.Load(),
		"duplicateFailures": metrics.duplicateFailures.Load(),
		"generationRetries": metrics.generationRetries.Load(),
		"budgetRejections":  metrics.budgetRejections.Load(),
		"pendingRejections": metrics.pendingRejections.Load(),
		"unexpected":        metrics.unexpected.Load(),
		"panics":            metrics.panics.Load(),
	}

	criteria := Criteria{
		ZeroKeyMismatch:     metrics.mismatchKeys.Load() == 0,
		ZeroStaleAccepted:   metrics.staleAccepted.Load() == 0,
		ZeroFalseReject:     metrics.falseReject.Load() == 0,
		ZeroUnexpected:      metrics.unexpected.Load() == 0,
		P99Under50Ms:        latencySummary.P99Ms <= 50,
		RateAtMost120PerMin: rateSummary.MaxSliding60sPerAcct <= 120,
		MemoryUnder256MB:    memoryReport.RSSMaxMB <= 256,
	}
	if !criteria.ZeroKeyMismatch {
		criteria.Failures = append(criteria.Failures, "session key mismatch detected")
	}
	if !criteria.ZeroStaleAccepted {
		criteria.Failures = append(criteria.Failures, "stale generation accepted")
	}
	if !criteria.ZeroFalseReject {
		criteria.Failures = append(criteria.Failures, "correct credential rejected")
	}
	if !criteria.ZeroUnexpected {
		criteria.Failures = append(criteria.Failures, "unexpected load errors or panics")
	}
	if !criteria.P99Under50Ms {
		criteria.Failures = append(criteria.Failures, fmt.Sprintf("p99 %.3fms > 50ms", latencySummary.P99Ms))
	}
	if !criteria.RateAtMost120PerMin {
		criteria.Failures = append(criteria.Failures, fmt.Sprintf("account %s exceeded 120 handshakes/60s", rateSummary.MaxSlidingAccount))
	}
	if !criteria.MemoryUnder256MB {
		criteria.Failures = append(criteria.Failures, fmt.Sprintf("RSS %.1fMB > 256MB", memoryReport.RSSMaxMB))
	}
	criteria.Pass = len(criteria.Failures) == 0

	report := &Report{
		GeneratedAt: time.Now(),
		DurationMs:  float64(finishedAt.Sub(startedAt).Microseconds()) / 1000,
		Config:      *cfg,
		ServerStats: serverStats,
		Counts:      counts,
		Latency:     latencySummary,
		Stages:      stageSummaries,
		Rate:        rateSummary,
		Memory:      memoryReport,
		Criteria:    criteria,
	}
	if err := writeReport(cfg.ReportPath, report); err != nil {
		return report, fmt.Errorf("write report: %w", err)
	}
	printReport(report)
	if !criteria.Pass {
		return report, fmt.Errorf("acceptance criteria failed: %s", errors.Join(criteriaFailures(criteria)...))
	}
	return report, nil
}

func criteriaFailures(criteria Criteria) []error {
	failures := make([]error, 0, len(criteria.Failures))
	for _, failure := range criteria.Failures {
		failures = append(failures, errors.New(failure))
	}
	return failures
}

func (r *runner) runJob(ctx context.Context, current job) {
	defer func() {
		if recovered := recover(); recovered != nil {
			r.metrics.panics.Inc()
			r.metrics.unexpected.Inc()
			fmt.Fprintf(os.Stderr, "panic in job %+v: %v\n%s\n", current, recovered, debug.Stack())
		}
	}()

	r.metrics.total.Inc()
	switch current.kind {
	case jobReregister:
		r.runReregister(current)
	case jobStale:
		r.runStale(ctx, current)
	case jobWrong:
		r.runLogin(ctx, current, true, false)
	case jobDropRetry:
		r.runLogin(ctx, current, false, true)
	case jobCorrect:
		r.runLogin(ctx, current, false, false)
	default:
		r.metrics.unexpected.Inc()
	}
}

func (r *runner) runReregister(current job) {
	name := accountName(current.account)
	password := "rotation-" + randomToken(12)
	credential, err := r.exchange.Register(name, password)
	if err != nil {
		r.metrics.unexpected.Inc()
		fmt.Fprintf(os.Stderr, "reregister %s failed: %v\n", name, err)
		return
	}
	state := r.states[current.account]
	state.rememberCredential(credential, password)
	r.metrics.reregisterJobs.Inc()
}

func (r *runner) waitPacer(ctx context.Context, account int) error {
	pacer := r.pacers[account]
	if pacer == nil {
		return nil
	}
	return pacer.wait(ctx)
}

func (r *runner) recordBegin(account int) time.Time {
	now := time.Now()
	r.metrics.addBegin(accountName(account), now)
	return now
}

func (r *runner) cleanupHandshake(id string) {
	if r.cfg.Cleanup {
		_ = r.exchange.Abort(id)
	}
}

func (r *runner) runStale(ctx context.Context, current job) {
	r.metrics.staleJobs.Inc()
	name := accountName(current.account)
	clientPublic, _, err := validClientPublic(r.group)
	if err != nil {
		r.metrics.unexpected.Inc()
		return
	}
	if err := r.waitPacer(ctx, current.account); err != nil {
		r.metrics.unexpected.Inc()
		return
	}
	r.recordBegin(current.account)

	handshake, err := r.exchange.BeginHandshake(name, 1, clientPublic, r.group.Fingerprint)
	if err == nil {
		r.metrics.staleAccepted.Inc()
		r.metrics.unexpected.Inc()
		_ = r.exchange.Abort(handshake.ID)
		fmt.Fprintf(os.Stderr, "stale generation accepted for %s\n", name)
		return
	}
	switch {
	case errors.Is(err, impl.ErrGenerationStale):
		return
	case errors.Is(err, impl.ErrBudgetExhausted):
		r.metrics.budgetRejections.Inc()
	case errors.Is(err, impl.ErrPendingBudget):
		r.metrics.pendingRejections.Inc()
	default:
		fmt.Fprintf(os.Stderr, "stale job %s unexpected error: %v\n", name, err)
	}
	r.metrics.unexpected.Inc()
}

func (r *runner) runLogin(ctx context.Context, current job, wrongPassword, simulateDrop bool) {
	if wrongPassword {
		r.metrics.wrongPasswordJobs.Inc()
	} else if simulateDrop {
		r.metrics.dropRetryJobs.Inc()
	} else {
		r.metrics.correctJobs.Inc()
	}

	name := accountName(current.account)
	for attempt := 0; attempt < 12; attempt++ {
		credential, password := r.states[current.account].snapshot()
		if wrongPassword {
			password = "wrong-password-" + randomToken(8)
		}

		clientPublic, secret, err := validClientPublic(r.group)
		if err != nil {
			r.metrics.unexpected.Inc()
			return
		}

		if err := r.waitPacer(ctx, current.account); err != nil {
			r.metrics.unexpected.Inc()
			return
		}
		r.recordBegin(current.account)
		handshakeStart := time.Now()

		handshake, err := r.exchange.BeginHandshake(
			name, credential.Generation, clientPublic, credential.GroupFingerprint,
		)
		r.metrics.addStage("begin", time.Since(handshakeStart))
		if err != nil {
			if errors.Is(err, impl.ErrGenerationStale) {
				r.metrics.generationRetries.Inc()
				if currentCredential, ok := r.exchange.Credential(name); ok {
					r.states[current.account].adoptCredentialIfNewer(currentCredential)
				}
				time.Sleep(time.Duration(attempt+1) * 2 * time.Millisecond)
				continue
			}
			if errors.Is(err, impl.ErrBudgetExhausted) {
				r.metrics.budgetRejections.Inc()
			} else if errors.Is(err, impl.ErrPendingBudget) {
				r.metrics.pendingRejections.Inc()
			} else {
				fmt.Fprintf(os.Stderr, "login %s begin error: %v\n", name, err)
			}
			r.metrics.unexpected.Inc()
			if !wrongPassword {
				r.metrics.falseReject.Inc()
			}
			return
		}

		if simulateDrop && attempt == 0 {
			r.cleanupHandshake(handshake.ID)
			continue
		}

		clientKey, clientM1, clientM2, err := srpwire.ClientMaterial(
			r.group,
			credential.Account,
			credential.Salt,
			credential.GroupFingerprint,
			handshake.ClientPublic,
			handshake.ServerPublic,
			handshake.Scrambling,
			password,
			secret.String(),
		)
		if err != nil {
			r.cleanupHandshake(handshake.ID)
			r.metrics.unexpected.Inc()
			if !wrongPassword {
				r.metrics.falseReject.Inc()
			}
			return
		}

		verifyStart := time.Now()
		serverM2, err := r.exchange.VerifyClient(handshake.ID, clientM1)
		r.metrics.addStage("verify-client", time.Since(verifyStart))
		if err != nil {
			r.cleanupHandshake(handshake.ID)
			if wrongPassword && errors.Is(err, impl.ErrVerificationFailed) {
				return
			}
			fmt.Fprintf(os.Stderr, "login %s verify-client error: %v\n", name, err)
			r.metrics.unexpected.Inc()
			if !wrongPassword {
				r.metrics.falseReject.Inc()
			}
			return
		}
		if wrongPassword {
			r.cleanupHandshake(handshake.ID)
			r.metrics.unexpected.Inc()
			fmt.Fprintf(os.Stderr, "wrong password was accepted for %s\n", name)
			return
		}

		duplicateStart := time.Now()
		duplicateM2, duplicateErr := r.exchange.VerifyClient(handshake.ID, clientM1)
		r.metrics.addStage("duplicate-verify-client", time.Since(duplicateStart))
		if duplicateErr != nil || !bytes.Equal(duplicateM2, serverM2) {
			r.metrics.duplicateFailures.Inc()
			r.metrics.unexpected.Inc()
		}
		if !bytes.Equal(serverM2, clientM2) {
			r.metrics.proofMismatches.Inc()
			r.metrics.unexpected.Inc()
			fmt.Fprintf(os.Stderr, "server proof differs from independent client proof for %s\n", name)
		}

		serverVerifyStart := time.Now()
		if err := r.exchange.VerifyServer(handshake.ID, clientM2); err != nil {
			r.metrics.addStage("verify-server", time.Since(serverVerifyStart))
			r.cleanupHandshake(handshake.ID)
			r.metrics.unexpected.Inc()
			r.metrics.falseReject.Inc()
			fmt.Fprintf(os.Stderr, "login %s verify-server error: %v\n", name, err)
			return
		}
		r.metrics.addStage("verify-server", time.Since(serverVerifyStart))

		serverKey, err := r.exchange.SessionKey(handshake.ID)
		if err != nil {
			r.cleanupHandshake(handshake.ID)
			r.metrics.unexpected.Inc()
			r.metrics.falseReject.Inc()
			fmt.Fprintf(os.Stderr, "login %s session key error: %v\n", name, err)
			return
		}
		if !bytes.Equal(serverKey, clientKey) {
			r.metrics.mismatchKeys.Inc()
			r.metrics.unexpected.Inc()
			fmt.Fprintf(os.Stderr, "session key mismatch for %s\n", name)
		}

		r.metrics.addLatency(time.Since(handshakeStart))
		r.metrics.successfulLogins.Inc()
		r.cleanupHandshake(handshake.ID)
		return
	}

	r.metrics.unexpected.Inc()
	if !wrongPassword {
		r.metrics.falseReject.Inc()
	}
	fmt.Fprintf(os.Stderr, "login %s exhausted generation retry loop\n", name)
}
