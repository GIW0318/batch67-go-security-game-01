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

	impl "gsb/batch67-go-game-parry-guard-posture"
)

const zzParryScaleRecords = 50_000

func zzParryPercentile(durations []time.Duration, percentile float64) time.Duration {
	ordered := append([]time.Duration(nil), durations...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	index := int(float64(len(ordered)) * percentile)
	if index >= len(ordered) {
		index = len(ordered) - 1
	}
	return ordered[index]
}

func zzParryRSSKiB() uint64 {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "VmRSS:" {
			value, _ := strconv.ParseUint(fields[1], 10, 64)
			return value
		}
	}
	return 0
}

func TestZZGoalFiftyThousandParryBudget(t *testing.T) {
	cfg := impl.GuardConfig{
		MaxCombatants: 4,
		MaxPosture:    100,
		ParryCost:     1,
		CostStep:      1,
		ParryWindow:   32,
		RegenAmount:   100,
		RecoverTicks:  1,
		MaxLog:        zzParryScaleRecords,
		SweepBudget:   32,
	}
	board := impl.NewParryGuardBoard(cfg)
	if _, err := board.Raise("hero", cfg.MaxPosture); err != nil {
		t.Fatal(err)
	}

	seeded := 0
	for seeded < zzParryScaleRecords {
		for batch := 0; batch < 10 && seeded < zzParryScaleRecords; batch++ {
			attackID := fmt.Sprintf("seed-%06d", seeded)
			ticket, err := board.BeginParry("hero", attackID)
			if err != nil {
				t.Fatalf("seed Begin %d: %v", seeded, err)
			}
			if _, err := board.CommitParry(ticket.TicketID); err != nil {
				t.Fatalf("seed Commit %d: %v", seeded, err)
			}
			seeded++
		}
		if seeded == zzParryScaleRecords {
			break
		}
		if _, err := board.BreakGuard("hero"); err != nil {
			t.Fatal(err)
		}
		if _, err := board.Recover("hero", 1); err != nil {
			t.Fatal(err)
		}
	}
	if entries := board.ParryLog("hero"); len(entries) != zzParryScaleRecords {
		t.Fatalf("seeded log length = %d, want %d", len(entries), zzParryScaleRecords)
	}

	runtime.GC()
	runtime.GC()
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	t.Logf("seeded records=%d HeapAlloc=%.2fMiB HeapSys=%.2fMiB Sys=%.2fMiB RSS=%dKiB",
		zzParryScaleRecords,
		float64(memory.HeapAlloc)/(1<<20), float64(memory.HeapSys)/(1<<20),
		float64(memory.Sys)/(1<<20), zzParryRSSKiB())
	if memory.HeapAlloc > 64<<20 {
		t.Fatalf("HeapAlloc = %.2fMiB, want <= 64MiB", float64(memory.HeapAlloc)/(1<<20))
	}

	const beginSamples = 2000
	for warmup := 0; warmup < 100; warmup++ {
		ticket, err := board.BeginParry("hero", fmt.Sprintf("judge-warm-%04d", warmup))
		if err != nil {
			t.Fatal(err)
		}
		if err := board.AbortParry(ticket.TicketID); err != nil {
			t.Fatal(err)
		}
	}
	beginDurations := make([]time.Duration, 0, beginSamples)
	for sample := 0; sample < beginSamples; sample++ {
		attackID := fmt.Sprintf("judge-%06d", sample)
		start := time.Now()
		ticket, err := board.BeginParry("hero", attackID)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("measured Begin %d: %v", sample, err)
		}
		beginDurations = append(beginDurations, elapsed)
		if err := board.AbortParry(ticket.TicketID); err != nil {
			t.Fatal(err)
		}
	}
	beginP99 := zzParryPercentile(beginDurations, 0.99)
	t.Logf("Begin judgment ns p50=%d p95=%d p99=%d max=%d",
		zzParryPercentile(beginDurations, .50).Nanoseconds(),
		zzParryPercentile(beginDurations, .95).Nanoseconds(),
		beginP99.Nanoseconds(), zzParryPercentile(beginDurations, 1.0).Nanoseconds())
	if beginP99 > 5*time.Millisecond {
		t.Fatalf("Begin p99 = %s, want <= 5ms", beginP99)
	}

	const settleSamples = 1000
	settleDurations := make([]time.Duration, 0, settleSamples)
	for sample := 0; sample < settleSamples; sample++ {
		if _, err := board.BreakGuard("hero"); err != nil {
			t.Fatal(err)
		}
		if _, err := board.Recover("hero", 1); err != nil {
			t.Fatal(err)
		}
		attackID := fmt.Sprintf("settle-%06d", sample)
		start := time.Now()
		ticket, err := board.BeginParry("hero", attackID)
		if err != nil {
			t.Fatalf("measured settle Begin %d: %v", sample, err)
		}
		if _, err := board.CommitParry(ticket.TicketID); err != nil {
			t.Fatalf("measured settle Commit %d: %v", sample, err)
		}
		settleDurations = append(settleDurations, time.Since(start))
	}
	settleP99 := zzParryPercentile(settleDurations, 0.99)
	t.Logf("Begin+Commit ns p50=%d p95=%d p99=%d max=%d",
		zzParryPercentile(settleDurations, .50).Nanoseconds(),
		zzParryPercentile(settleDurations, .95).Nanoseconds(),
		settleP99.Nanoseconds(), zzParryPercentile(settleDurations, 1.0).Nanoseconds())
	if settleP99 > 5*time.Millisecond {
		t.Fatalf("Begin+Commit p99 = %s, want <= 5ms", settleP99)
	}

	if entries := board.ParryLog("hero"); len(entries) != zzParryScaleRecords {
		t.Fatalf("final log length = %d, want %d", len(entries), zzParryScaleRecords)
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("Validate after scale budget probe: %v", err)
	}
}
