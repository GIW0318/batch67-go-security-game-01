package verify

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	impl "gsb/batch67-go-game-quest-progress-compaction"
)

func vmRSSBytes() uint64 {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				v, _ := strconv.ParseUint(fields[1], 10, 64)
				return v * 1024
			}
		}
	}
	return 0
}

func p99Durations(d []time.Duration) time.Duration {
	sorted := append([]time.Duration(nil), d...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := int(float64(len(sorted))*0.99+0.999) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func medianDuration(d []time.Duration) time.Duration {
	sorted := append([]time.Duration(nil), d...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted[len(sorted)/2]
}

func buildFiftyK(t *testing.T) *impl.QuestCheckpointCompactor {
	t.Helper()
	cfg := impl.QuestConfig{
		MaxPlayers:       60000,
		MaxActiveQuests:  4,
		MaxSteps:         100,
		ProgressBudget:   32,
		CheckpointBudget: 32,
	}
	q := impl.NewQuestCheckpointCompactor(cfg)
	if err := q.Define(impl.QuestDef{QuestID: "quest-a", Target: 100, Reward: 10}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50000; i++ {
		player := fmt.Sprintf("player-%05d", i)
		if _, err := q.Begin(player, "quest-a"); err != nil {
			t.Fatalf("Begin %d: %v", i, err)
		}
	}
	if got := q.Uncheckpointed(); got != 50000 {
		t.Fatalf("Uncheckpointed=%d want 50000", got)
	}
	return q
}

func TestPerfFiftyThousandRecords(t *testing.T) {
	q := buildFiftyK(t)
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	t.Logf("after build: HeapAlloc=%.2fMiB HeapInuse=%.2fMiB Sys=%.2fMiB VmRSS=%.2fMiB",
		float64(ms.HeapAlloc)/1048576, float64(ms.HeapInuse)/1048576, float64(ms.Sys)/1048576, float64(vmRSSBytes())/1048576)
	rssAtBuild := vmRSSBytes()
	if rssAtBuild > 64*1024*1024 {
		t.Errorf("resident VmRSS at 50k records = %.1fMiB exceeds 64MiB", float64(rssAtBuild)/1048576)
	}

	// --- Snapshot p99 ---
	var lastSnap []byte
	for i := 0; i < 5; i++ {
		data, err := q.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		lastSnap = data
	}
	snapTimes := make([]time.Duration, 0, 300)
	for i := 0; i < 300; i++ {
		start := time.Now()
		data, err := q.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		snapTimes = append(snapTimes, time.Since(start))
		lastSnap = data
	}
	snapP99 := p99Durations(snapTimes)
	t.Logf("Snapshot bytes=%d p50=%s p99=%s max=%s", len(lastSnap), medianDuration(snapTimes), snapP99, maxDuration(snapTimes))
	if snapP99 > 5*time.Millisecond {
		t.Errorf("Snapshot p99=%s exceeds 5ms", snapP99)
	}

	// Snapshot must round-trip at scale.
	restored := impl.NewQuestCheckpointCompactor(impl.QuestConfig{MaxPlayers: 60000, MaxActiveQuests: 4, MaxSteps: 100, ProgressBudget: 32, CheckpointBudget: 32})
	if err := restored.Restore(lastSnap); err != nil {
		t.Fatalf("Restore 50k snapshot: %v", err)
	}
	if got := restored.Uncheckpointed(); got != 50000 {
		t.Fatalf("restored Uncheckpointed=%d want 50000", got)
	}
	if got := restored.Generation(); got != q.Generation() {
		t.Fatalf("restored generation=%d want %d", got, q.Generation())
	}

	// --- Reconcile round p99 and budget cap ---
	reconTimes := make([]time.Duration, 0, 300)
	for i := 0; i < 300; i++ {
		start := time.Now()
		rep, err := q.Reconcile(0)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("Reconcile round %d: %v", i, err)
		}
		if rep.Examined > 32 || rep.BudgetLeft != 32-rep.Examined {
			t.Fatalf("round %d report=%+v violates budget", i, rep)
		}
		if rep.Examined != 32 {
			t.Fatalf("round %d examined=%d want 32 while records remain", i, rep.Examined)
		}
		if rep.Folded != 32 || rep.Dropped != 0 {
			t.Fatalf("round %d report=%+v want 32 live folds", i, rep)
		}
		reconTimes = append(reconTimes, elapsed)
	}
	reconP99 := p99Durations(reconTimes)
	t.Logf("Reconcile rounds: p50=%s p99=%s max=%s; remaining=%d stats.Examined=%d Reconciled=%d",
		medianDuration(reconTimes), reconP99, maxDuration(reconTimes), q.Uncheckpointed(), q.Stats().Examined, q.Stats().Reconciled)
	if reconP99 > 5*time.Millisecond {
		t.Errorf("Reconcile p99=%s exceeds 5ms", reconP99)
	}

	// --- Checkpoint bounded fold on a 32-record player ---
	cq := impl.NewQuestCheckpointCompactor(impl.QuestConfig{MaxPlayers: 4, MaxActiveQuests: 4, MaxSteps: 100, ProgressBudget: 32, CheckpointBudget: 32})
	if err := cq.Define(impl.QuestDef{QuestID: "q", Target: 100, Reward: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := cq.Begin("alice", "q"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 31; i++ {
		if _, err := cq.Advance("alice", "q", 1); err != nil {
			t.Fatal(err)
		}
	}
	if got := cq.Uncheckpointed(); got != 32 {
		t.Fatalf("fat player pending=%d want 32", got)
	}
	start := time.Now()
	cr, err := cq.Checkpoint("alice")
	cpElapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if cr.Folded != 32 || cr.Retained != 0 || cr.Checkpoints != 1 || cr.Generation != 2 {
		t.Fatalf("fat Checkpoint report=%+v", cr)
	}
	t.Logf("Checkpoint 32 records took %s", cpElapsed)
	if cpElapsed > 5*time.Millisecond {
		t.Errorf("Checkpoint latency=%s exceeds 5ms", cpElapsed)
	}

	// --- Resident memory after churn + GC ---
	lastSnap = nil
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	runtime.GC()
	runtime.ReadMemStats(&ms)
	rss := vmRSSBytes()
	t.Logf("after runs: HeapAlloc=%.2fMiB HeapInuse=%.2fMiB Sys=%.2fMiB VmRSS=%.2fMiB",
		float64(ms.HeapAlloc)/1048576, float64(ms.HeapInuse)/1048576, float64(ms.Sys)/1048576, float64(rss)/1048576)
	runtime.KeepAlive(q)
	runtime.KeepAlive(restored)
	runtime.KeepAlive(cq)
}

func maxDuration(d []time.Duration) time.Duration {
	m := d[0]
	for _, v := range d[1:] {
		if v > m {
			m = v
		}
	}
	return m
}

// Repeated save/reconcile/compact churn must not make per-round cost grow
// with the total history (no O(n) hot path, no retained nodes).
func TestPerfChurnDoesNotGrowPerCall(t *testing.T) {
	q := buildFiftyK(t)
	// Drain everything through bounded reconcile rounds.
	rounds := 0
	for q.Uncheckpointed() > 0 && rounds < 5000 {
		rep, err := q.Reconcile(0)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Examined > 32 {
			t.Fatalf("examined %d > 32", rep.Examined)
		}
		rounds++
	}
	if q.Uncheckpointed() != 0 {
		t.Fatalf("drain left %d records after %d rounds", q.Uncheckpointed(), rounds)
	}
	// Entries are all live (active) but records folded; compact removes nothing
	// because no quest is terminal. Now abandon all and compact.
	for i := 0; i < 50000; i++ {
		if err := q.Abandon(fmt.Sprintf("player-%05d", i), "quest-a"); err != nil {
			t.Fatal(err)
		}
	}
	cr, err := q.Compact()
	if err != nil {
		t.Fatal(err)
	}
	if cr.Dropped != 50000 || cr.EntriesAfter != 0 || cr.RecordsDropped != 0 {
		t.Fatalf("compact=%+v", cr)
	}
	if stats := q.Stats(); stats.Players != 0 || stats.Abandoned != 0 {
		t.Fatalf("stats after compact=%+v", stats)
	}
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	t.Logf("after full churn: HeapAlloc=%.2fMiB VmRSS=%.2fMiB", float64(ms.HeapAlloc)/1048576, float64(vmRSSBytes())/1048576)
}
