//go:build !race

package task

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	impl "gsb/batch67-go-infra-job-lease-reaper"
)

func zzJLRP99(durations []time.Duration) time.Duration {
	values := append([]time.Duration(nil), durations...)
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	return values[int(float64(len(values)-1)*0.99)]
}

func zzJLRRSSMiB(t *testing.T) uint64 {
	t.Helper()
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Skip("proc status is unavailable")
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			value, err := strconv.ParseUint(fields[1], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			return value / 1024
		}
	}
	return 0
}

func TestZZJLRFiftyThousandLeasePerformance(t *testing.T) {
	cfg := impl.LeaseConfig{
		MaxLeased:   50000,
		MaxJobs:     50000,
		LeaseEpochs: 1,
		SweepBudget: 32,
	}
	q := impl.NewJobLeaseQueue(cfg)
	for i := 0; i < 50000; i++ {
		if _, err := q.Enqueue(fmt.Sprintf("job-%05d", i)); err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	if rss := zzJLRRSSMiB(t); rss > 64 {
		t.Fatalf("RSS after enqueue=%dMiB > 64MiB", rss)
	}

	latencies := make([]time.Duration, 0, 50000)
	for i := 0; i < 50000; i++ {
		start := time.Now()
		if _, err := q.Lease(fmt.Sprintf("worker-%05d", i), fmt.Sprintf("job-%05d", i)); err != nil {
			t.Fatal(err)
		}
		latencies = append(latencies, time.Since(start))
	}
	runtime.GC()
	runtime.GC()
	p99 := zzJLRP99(latencies)
	rss := zzJLRRSSMiB(t)
	t.Logf("50k lease p99=%s p50=%s RSS=%dMiB", p99, latencies[len(latencies)/2], rss)
	if p99 > 5*time.Millisecond {
		t.Fatalf("lease p99=%s exceeds 5ms", p99)
	}
	if rss > 64 {
		t.Fatalf("RSS after leases=%dMiB exceeds 64MiB", rss)
	}
	if audit, err := q.Audit(); err != nil || !audit.Consistent || audit.Jobs != 50000 || audit.Leases != 50000 {
		t.Fatalf("audit=%+v err=%v", audit, err)
	}

	if err := q.Advance(3); err != nil {
		t.Fatal(err)
	}
	maxExamined := 0
	reclaimed := 0
	for round := 0; round < 5000; round++ {
		report, err := q.Sweep()
		if err != nil {
			t.Fatal(err)
		}
		if report.Examined > 32 || report.Reclaimed > 32 || report.BudgetLeft < 0 || report.BudgetLeft > 32 {
			t.Fatalf("round %d violates batch budget: %+v", round, report)
		}
		if report.Examined > maxExamined {
			maxExamined = report.Examined
		}
		reclaimed += report.Reclaimed
		if report.Reclaimed == 0 {
			break
		}
	}
	runtime.GC()
	t.Logf("50k sweep maxExamined=%d reclaimed=%d leased=%d RSS=%dMiB", maxExamined, reclaimed, q.LeasedCount(), zzJLRRSSMiB(t))
	if maxExamined != 32 || reclaimed != 50000 || q.LeasedCount() != 0 {
		t.Fatalf("sweep result maxExamined=%d reclaimed=%d leased=%d", maxExamined, reclaimed, q.LeasedCount())
	}
	if rss := zzJLRRSSMiB(t); rss > 64 {
		t.Fatalf("RSS after sweep=%dMiB exceeds 64MiB", rss)
	}
	if audit, err := q.Audit(); err != nil || !audit.Consistent || audit.Queued != 50000 || audit.Leases != 0 {
		t.Fatalf("final audit=%+v err=%v", audit, err)
	}
}
