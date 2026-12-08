package smimeaccept

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	task "gsb/batch67-go-safety-auth-08"
)

// StressOptions configures the online concurrency and snapshot interleaving probe.
type StressOptions struct {
	Workers             int
	IterationsPerWorker int
	Messages            int
	RefreshGenerations  int
}

// StressReport summarizes a high-parallel run.
type StressReport struct {
	Workers             int              `json:"workers"`
	IterationsPerWorker int              `json:"iterationsPerWorker"`
	Messages            int              `json:"messages"`
	Calls               int              `json:"calls"`
	WarmCalls           int              `json:"warmCalls"`
	Failures            int64            `json:"failures"`
	RefreshCalls        int              `json:"refreshCalls"`
	RefreshFailures     int64            `json:"refreshFailures"`
	Elapsed             time.Duration    `json:"elapsed"`
	GoroutinesAfter     int              `json:"goroutinesAfter"`
	Stats               task.VerifyStats `json:"stats"`
}

// RunStress drives concurrent Verify calls while a refresher installs generations.
func RunStress(options StressOptions) (*StressReport, error) {
	if options.Workers <= 0 {
		options.Workers = 256
	}
	if options.IterationsPerWorker <= 0 {
		options.IterationsPerWorker = 2000
	}
	if options.Messages <= 0 {
		options.Messages = 64
	}
	if options.RefreshGenerations <= 0 {
		options.RefreshGenerations = 500
	}

	report := &StressReport{
		Workers:             options.Workers,
		IterationsPerWorker: options.IterationsPerWorker,
		Messages:            options.Messages,
		Calls:               options.Workers * options.IterationsPerWorker,
	}
	verifier := task.NewSmimeSignatureVerify(task.VerifyConfig{
		MaxDepth:       4,
		MaxParts:       16,
		MaxPartBytes:   4096,
		MaxChainLength: 8,
	})
	cert := EmailCert("stress-cert")
	if err := verifier.AddCertificate(cert); err != nil {
		return report, err
	}
	for index := 0; index < options.Messages; index++ {
		messageID := fmt.Sprintf("stress-%03d", index)
		part := task.MailPart{
			PartID:           "s1",
			ContentType:      "text/plain",
			TransferEncoding: "7bit",
			Body:             []byte(fmt.Sprintf("stress message %03d body\n", index)),
		}
		message := SealMultipart(messageID, "alice@example.com", cert.Digest, "stress-boundary", 100, part, nil, nil)
		if err := verifier.AddMessage(message); err != nil {
			return report, err
		}
	}
	statusEntries := []task.CertificateStatus{KnownStatus(cert.Digest, 0)}
	if err := verifier.RefreshStatus(task.StatusSnapshot{Generation: 1, ExpiresAt: 2000, Entries: statusEntries}); err != nil {
		return report, err
	}
	if err := verifier.SetTick(400); err != nil {
		return report, err
	}

	var workerWaitGroup sync.WaitGroup
	var refreshWaitGroup sync.WaitGroup
	var failures atomic.Int64
	var refreshFailures atomic.Int64
	startBarrier := make(chan struct{})

	refreshWaitGroup.Add(1)
	go func() {
		defer refreshWaitGroup.Done()
		for generation := uint64(2); generation <= uint64(options.RefreshGenerations); generation++ {
			snapshot := task.StatusSnapshot{Generation: generation, ExpiresAt: 2000, Entries: statusEntries}
			if err := verifier.RefreshStatus(snapshot); err != nil {
				refreshFailures.Add(1)
				return
			}
			report.RefreshCalls++
			runtime.Gosched()
		}
	}()

	startedAt := time.Now()
	for worker := 0; worker < options.Workers; worker++ {
		workerWaitGroup.Add(1)
		go func(workerID int) {
			defer workerWaitGroup.Done()
			<-startBarrier
			for iteration := 0; iteration < options.IterationsPerWorker; iteration++ {
				messageIndex := (workerID + iteration) % options.Messages
				messageID := fmt.Sprintf("stress-%03d", messageIndex)
				if _, err := verifier.Verify(messageID); err != nil {
					failures.Add(1)
				}
			}
		}(worker)
	}
	close(startBarrier)
	workerWaitGroup.Wait()
	refreshWaitGroup.Wait()
	report.Elapsed = time.Since(startedAt)
	report.Failures = failures.Load()
	report.RefreshFailures = refreshFailures.Load()

	for index := 0; index < options.Messages; index++ {
		messageID := fmt.Sprintf("stress-%03d", index)
		if _, err := verifier.Verify(messageID); err == nil {
			report.WarmCalls++
		} else {
			report.Failures++
		}
	}
	report.GoroutinesAfter = runtime.NumGoroutine()
	report.Stats = verifier.Stats()
	return report, nil
}
