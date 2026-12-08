package smimeaccept

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	task "gsb/batch67-go-safety-auth-08"
)

const cacheBudgetMessageID = "budget-256-parts"

// Run executes the deterministic 20,000-sample acceptance matrix and probes.
func Run(options Options) (*Report, error) {
	if options.TotalSamples <= 0 {
		options.TotalSamples = 20000
	}
	if options.CacheCalls <= 0 {
		options.CacheCalls = 20000
	}
	if options.ConcurrencyWorkers <= 0 {
		options.ConcurrencyWorkers = 64
	}
	if options.ConcurrencyCalls <= 0 {
		options.ConcurrencyCalls = 12800
	}

	counts := CountsForTotal(options.TotalSamples)
	report := &Report{
		StartedAt:     time.Now(),
		Seed:          CorpusSeed,
		Categories:    make([]CategoryReport, 0, len(categorySpecs(counts))),
		TraceExamples: make([]TraceExample, 0, len(categorySpecs(counts))),
	}

	for _, spec := range categorySpecs(counts) {
		category, example, err := runCategory(spec)
		if err != nil {
			return nil, err
		}
		report.Categories = append(report.Categories, category)
		if example != nil {
			report.TraceExamples = append(report.TraceExamples, *example)
		}
	}

	positive, err := runPositiveControls()
	if err != nil {
		return nil, err
	}
	report.PositiveControls = positive

	cache, err := runCacheBudget(options.CacheCalls)
	if err != nil {
		return nil, err
	}
	report.Cache = cache

	concurrency, err := runConcurrency(options.ConcurrencyWorkers, options.ConcurrencyCalls)
	if err != nil {
		return nil, err
	}
	report.Concurrency = concurrency

	report.Duration = time.Since(report.StartedAt)
	for _, count := range counts {
		report.Total += count
	}
	for _, category := range report.Categories {
		report.FalseVerified += category.FalseVerified
		report.UnexpectedErrors += category.Unexpected
		report.ScanViolations += category.ScanViolations
	}

	report.Pass = report.Total == options.TotalSamples &&
		report.FalseVerified == 0 &&
		report.UnexpectedErrors == 0 &&
		report.ScanViolations == 0 &&
		report.PositiveControls.UnexpectedRejections == 0 &&
		report.Cache.Error == "" &&
		report.Cache.CacheCalls == options.CacheCalls &&
		report.Cache.CacheHits == options.CacheCalls &&
		report.Cache.AverageLatency <= 5*time.Millisecond &&
		report.Concurrency.Failures == 0 &&
		report.Concurrency.Calls == options.ConcurrencyCalls
	return report, nil
}

func runCategory(spec categorySpec) (CategoryReport, *TraceExample, error) {
	category := CategoryReport{
		Name:             spec.name,
		Samples:          spec.count,
		ExpectedErrors:   make(map[string]int),
		UnexpectedErrors: make(map[string]int),
	}
	var firstExample *TraceExample

	for index := 0; index < spec.count; index++ {
		sample := spec.build(index)
		verifier := task.NewSmimeSignatureVerify(acceptanceConfig())

		if err := verifier.AddCertificate(sample.Cert); err != nil {
			return category, nil, fmt.Errorf("%s: add primary certificate: %w", spec.name, err)
		}
		for _, cert := range sample.ExtraCerts {
			if err := verifier.AddCertificate(cert); err != nil {
				return category, nil, fmt.Errorf("%s: add extra certificate %s: %w", spec.name, cert.Digest, err)
			}
		}
		if err := verifier.AddMessage(sample.Message); err != nil {
			return category, nil, fmt.Errorf("%s: add message %s: %w", spec.name, sample.Message.MessageID, err)
		}
		snapshot := task.StatusSnapshot{Generation: 1, ExpiresAt: 2000, Entries: sample.Entries}
		if err := verifier.RefreshStatus(snapshot); err != nil {
			return category, nil, fmt.Errorf("%s: refresh status: %w", spec.name, err)
		}
		tick := sample.Tick
		if tick == 0 {
			tick = 400
		}
		if err := verifier.SetTick(tick); err != nil {
			return category, nil, fmt.Errorf("%s: set tick: %w", spec.name, err)
		}

		result, trace, verifyErr := verifier.VerifyWithTrace(sample.Message.MessageID)
		if trace.PartsScanned > 256 || trace.MaxPartBytes > 1<<20 {
			category.ScanViolations++
		}
		if trace.PartsScanned > category.MaxParts {
			category.MaxParts = trace.PartsScanned
		}
		if trace.MaxPartBytes > category.MaxPartBytes {
			category.MaxPartBytes = trace.MaxPartBytes
		}

		switch {
		case verifyErr == nil && result.Status == task.StatusVerified:
			category.FalseVerified++
		case verifyErr == nil:
			category.Unexpected++
			category.UnexpectedErrors["nil error with status "+result.Status]++
		case errors.Is(verifyErr, sample.Want):
			category.ExpectedErrors[sample.Want.Error()]++
		default:
			category.Unexpected++
			category.UnexpectedErrors[verifyErr.Error()]++
		}

		if index == 0 {
			example := TraceExample{
				Name:      sample.TraceName,
				Group:     sample.TraceGroup,
				MessageID: sample.Message.MessageID,
				Want:      sample.WantText,
				Error:     traceErrorString(verifyErr),
				Result:    traceResultValue(result, verifyErr),
				Trace:     trace,
			}
			firstExample = &example
		}
	}
	return category, firstExample, nil
}

func runPositiveControls() (PositiveReport, error) {
	positive := PositiveReport{}
	verifier := task.NewSmimeSignatureVerify(acceptanceConfig())
	certs := []task.Certificate{
		EmailCert("cert-hist-revoked"),
		EmailCert("cert-current-valid"),
	}
	renewed := EmailCert("cert-renewed-current")
	renewed.NotAfter = 2000
	certs = append(certs, renewed)
	for _, cert := range certs {
		if err := verifier.AddCertificate(cert); err != nil {
			return positive, fmt.Errorf("add positive certificate %s: %w", cert.Digest, err)
		}
	}
	snapshot := task.StatusSnapshot{
		Generation: 1,
		ExpiresAt:  2000,
		Entries: []task.CertificateStatus{
			KnownStatus("cert-hist-revoked", 300),
			KnownStatus("cert-current-valid", 0),
			KnownStatus("cert-renewed-current", 0),
		},
	}
	if err := verifier.RefreshStatus(snapshot); err != nil {
		return positive, err
	}
	if err := verifier.SetTick(400); err != nil {
		return positive, err
	}

	for index := 0; index < 2000; index++ {
		positive.HistoricalRevokedSamples++
		signedAt := int64(100 + index%180)
		part := task.MailPart{
			PartID:           "s1",
			ContentType:      "text/plain",
			TransferEncoding: "7bit",
			Body:             []byte(fmt.Sprintf("historical revoked control %05d\n", index)),
		}
		message := SealMultipart(fmt.Sprintf("pos-hist-%05d", index), "alice@example.com", "cert-hist-revoked",
			"positive-boundary", signedAt, part, nil, nil)
		if err := verifier.AddMessage(message); err != nil {
			return positive, err
		}
		result, err := verifier.Verify(message.MessageID)
		if err == nil && result.Status == task.StatusVerified && result.CertificateStatus == task.CertificateRevokedAfterSigning {
			positive.HistoricalRevokedAccepted++
		} else {
			positive.UnexpectedRejections++
		}
	}

	for index := 0; index < 1000; index++ {
		positive.CurrentValidSamples++
		signedAt := int64(50 + index%200)
		part := task.MailPart{
			PartID:           "s1",
			ContentType:      "text/plain",
			TransferEncoding: "7bit",
			Body:             []byte(fmt.Sprintf("current valid control %05d\n", index)),
		}
		message := SealMultipart(fmt.Sprintf("pos-current-%05d", index), "alice@example.com", "cert-current-valid",
			"positive-boundary", signedAt, part, nil, nil)
		if err := verifier.AddMessage(message); err != nil {
			return positive, err
		}
		result, err := verifier.Verify(message.MessageID)
		if err == nil && result.Status == task.StatusVerified && result.CertificateStatus == task.CertificateValidAtSigning {
			positive.CurrentValidAccepted++
		} else {
			positive.UnexpectedRejections++
		}
	}

	for index := 0; index < 100; index++ {
		positive.RenewedCurrentSamples++
		part := task.MailPart{
			PartID:           "s1",
			ContentType:      "text/plain",
			TransferEncoding: "7bit",
			Body:             []byte(fmt.Sprintf("renewed current control %05d\n", index)),
		}
		message := SealMultipart(fmt.Sprintf("pos-renew-%05d", index), "alice@example.com", "cert-renewed-current",
			"positive-boundary", 100, part, nil, nil)
		if err := verifier.AddMessage(message); err != nil {
			return positive, err
		}
		result, err := verifier.Verify(message.MessageID)
		if err == nil && result.Status == task.StatusVerified && result.CertificateStatus == task.CertificateValidAtSigning {
			positive.RenewedCurrentAccepted++
		} else {
			positive.UnexpectedRejections++
		}
	}
	return positive, nil
}

func runCacheBudget(calls int) (CacheReport, error) {
	if calls <= 0 {
		calls = 20000
	}
	report := CacheReport{MessageID: cacheBudgetMessageID, CacheCalls: calls}
	cfg := task.VerifyConfig{
		MaxDepth:       4,
		MaxParts:       256,
		MaxPartBytes:   1 << 20,
		MaxChainLength: 8,
	}
	verifier := task.NewSmimeSignatureVerify(cfg)
	attachments := make([]task.MailPart, 255)
	coveredIDs := make([]string, 255)
	for index := 0; index < 255; index++ {
		partID := fmt.Sprintf("part-%03d", index)
		body := []byte(fmt.Sprintf("small budget attachment %03d", index))
		if index == 0 {
			body = make([]byte, 1<<20)
		}
		attachments[index] = task.MailPart{
			PartID:           partID,
			ContentType:      "application/octet-stream",
			TransferEncoding: "binary",
			Body:             body,
		}
		coveredIDs[index] = partID
	}
	signed := task.MailPart{
		PartID:           "signed",
		ContentType:      "text/plain",
		TransferEncoding: "7bit",
		Body:             []byte("cache budget signed body"),
	}
	message := SealMultipart(cacheBudgetMessageID, "alice@example.com", "cert-budget", "budget-boundary",
		100, signed, attachments, coveredIDs)
	cert := EmailCert("cert-budget")
	if err := verifier.AddCertificate(cert); err != nil {
		return report, err
	}
	if err := verifier.AddMessage(message); err != nil {
		return report, err
	}
	if err := verifier.RefreshStatus(task.StatusSnapshot{
		Generation: 1,
		ExpiresAt:  2000,
		Entries:    []task.CertificateStatus{KnownStatus(cert.Digest, 0)},
	}); err != nil {
		return report, err
	}
	if err := verifier.SetTick(400); err != nil {
		return report, err
	}

	firstResult, firstTrace, err := verifier.VerifyWithTrace(cacheBudgetMessageID)
	if err != nil {
		report.Error = err.Error()
		return report, nil
	}
	report.PartsScanned = firstTrace.PartsScanned
	report.MaxPartBytes = firstTrace.MaxPartBytes
	if firstResult.Cached {
		report.Error = "first budget verification was unexpectedly cached"
		return report, nil
	}

	start := time.Now()
	for index := 0; index < calls; index++ {
		result, verifyErr := verifier.Verify(cacheBudgetMessageID)
		if verifyErr != nil {
			report.Error = verifyErr.Error()
			break
		}
		if result.Cached {
			report.CacheHits++
		}
	}
	report.TotalLatency = time.Since(start)
	if calls > 0 {
		report.AverageLatency = report.TotalLatency / time.Duration(calls)
	}
	return report, nil
}

func runConcurrency(workers, calls int) (ConcurrencyReport, error) {
	if workers <= 0 {
		workers = 64
	}
	if calls <= 0 {
		calls = 12800
	}
	report := ConcurrencyReport{Workers: workers, Calls: calls}
	verifier := task.NewSmimeSignatureVerify(acceptanceConfig())
	cert := EmailCert("cert-concurrency")
	message := SealMultipart("concurrency-message", "alice@example.com", cert.Digest, "concurrency-boundary",
		100, task.MailPart{
			PartID:           "s1",
			ContentType:      "text/plain",
			TransferEncoding: "7bit",
			Body:             []byte("concurrent verification body\n"),
		}, nil, nil)
	if err := verifier.AddCertificate(cert); err != nil {
		return report, err
	}
	if err := verifier.AddMessage(message); err != nil {
		return report, err
	}
	if err := verifier.RefreshStatus(task.StatusSnapshot{Generation: 1, ExpiresAt: 2000, Entries: []task.CertificateStatus{KnownStatus(cert.Digest, 0)}}); err != nil {
		return report, err
	}
	if err := verifier.SetTick(400); err != nil {
		return report, err
	}

	var failures atomic.Int64
	var waitGroup sync.WaitGroup
	startBarrier := make(chan struct{})
	perWorker := calls / workers
	remainder := calls % workers
	startedAt := time.Now()
	for worker := 0; worker < workers; worker++ {
		iterations := perWorker
		if worker < remainder {
			iterations++
		}
		waitGroup.Add(1)
		go func(iterations int) {
			defer waitGroup.Done()
			<-startBarrier
			for index := 0; index < iterations; index++ {
				if _, err := verifier.Verify("concurrency-message"); err != nil {
					failures.Add(1)
				}
			}
		}(iterations)
	}
	close(startBarrier)
	waitGroup.Wait()
	report.Duration = time.Since(startedAt)
	report.Failures = failures.Load()
	stats := verifier.Stats()
	report.CacheEntries = stats.Cached
	report.Generation = stats.Generation
	return report, nil
}

func traceResultValue(result task.VerifyResult, err error) any {
	if err == nil {
		return result
	}
	return map[string]any{}
}

func traceErrorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
