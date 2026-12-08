package verify

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-net-11"
)

// MixedReport captures a concurrent online workload with generation churn,
// rollback, snapshots and every read API.
type MixedReport struct {
	Workers      int
	OpsPerWorker int
	Ops          int64
	Panics       int64
	CheckBreach  int64
	Duration     time.Duration
	Goroutines   int
	FinalStats   impl.AspaStats
	EvidenceLine string
}

// RunMixedWorkload runs workers concurrent with a churner that publishes new
// generations and rolls back. Every worker recovers panics so the report can
// distinguish a crash from a failed assertion; the race detector is expected
// to be run separately via `go test -race`.
func RunMixedWorkload(workers, opsPerWorker int) *MixedReport {
	cfg := HeadlineConfig()
	cfg.MaxCandidates = 128
	gate := impl.NewAspaRouteLeakGate(cfg)
	relations := BaseRelations()
	if err := gate.LoadRelations(relations, 1); err != nil {
		panic(fmt.Sprintf("mixed load failed: %v", err))
	}

	report := &MixedReport{Workers: workers, OpsPerWorker: opsPerWorker}
	var ops, panics, checkBreach int64
	stop := make(chan struct{})
	var background sync.WaitGroup

	churnDone := make(chan struct{})
	background.Add(1)
	go func() {
		defer background.Done()
		defer close(churnDone)
		defer func() {
			if recovered := recover(); recovered != nil {
				atomic.AddInt64(&panics, 1)
			}
		}()
		generationID := uint64(1)
		ticker := time.NewTicker(2 * time.Millisecond)
		defer ticker.Stop()
		epoch := 0
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				generationID++
				epoch++
				if err := gate.LoadRelations(EpochRelations(epoch), generationID); err != nil {
					atomic.AddInt64(&ops, 0) // loads may race stale? ids are monotonic here
				}
				if epoch%4 == 0 {
					_ = gate.Rollback()
					generationID++
					_ = gate.LoadRelations(BaseRelations(), generationID)
				}
			}
		}
	}()

	start := time.Now()
	var workersWG sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		workersWG.Add(1)
		go func(id int) {
			defer workersWG.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&panics, 1)
				}
			}()
			// Per-worker deterministic path ring.
			ring := GenerateAdversarial(64, int64(74297+id))
			for iteration := 0; iteration < opsPerWorker; iteration++ {
				atomic.AddInt64(&ops, 1)
				switch iteration % 8 {
				case 0, 1, 2, 3:
					current := ring[iteration%len(ring)]
					_, checks, err := gate.EvaluatePathWithHopCount(current.Prefix, current.Path)
					if err == nil && checks > cfg.MaxHops {
						atomic.AddInt64(&checkBreach, 1)
					}
				case 4:
					_, _ = gate.EvaluateCandidates(fmt.Sprintf("mixed/prefix-%d", id%8),
						[][]uint32{{1, 2, 3}, {1, 2, 900, 70}, {30, 31, 1}})
				case 5:
					_ = gate.Stats()
					_ = gate.Generation()
					_ = gate.InFallback()
				case 6:
					_, _ = gate.Snapshot()
				case 7:
					_, _ = gate.PrefixVerdict(fmt.Sprintf("mixed/prefix-%d", id%8))
					_ = gate.Invalidate()
				}
			}
		}(worker)
	}
	workersWG.Wait()
	close(stop)
	<-churnDone
	background.Wait()

	report.Duration = time.Since(start)
	report.Ops = atomic.LoadInt64(&ops)
	report.Panics = atomic.LoadInt64(&panics)
	report.CheckBreach = atomic.LoadInt64(&checkBreach)
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	report.Goroutines = runtime.NumGoroutine()
	report.FinalStats = gate.Stats()
	report.EvidenceLine = fmt.Sprintf(
		"mixed_concurrency workers=%d ops=%d panics=%d check_breach=%d duration=%s goroutines=%d evaluations=%d rollbacks=%d",
		workers, report.Ops, report.Panics, report.CheckBreach, report.Duration,
		report.Goroutines, report.FinalStats.Evaluations, report.FinalStats.Rollbacks)
	return report
}
