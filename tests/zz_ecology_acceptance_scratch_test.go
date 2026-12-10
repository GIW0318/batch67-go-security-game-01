package task

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	impl "gsb/batch67-go-game-ecology-population-cap"
)

func zzRSSKB() uint64 {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			var value uint64
			fmt.Sscanf(line[len("VmRSS:"):], " %d kB", &value)
			return value
		}
	}
	return 0
}

func zzPercentile(durations []time.Duration, ratio float64) time.Duration {
	sorted := append([]time.Duration(nil), durations...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	index := int(float64(len(sorted)) * ratio)
	if index >= len(sorted) {
		index = len(sorted) - 1
	}
	return sorted[index]
}

func TestZZPairRestoreAndStaleGeneration(t *testing.T) {
	cfg := impl.EcoConfig{MaxSpecies: 8, Growth: 5, SettleBudget: 2}
	board := impl.NewEcologyBoard(cfg)

	wolf, err := board.AddSpecies("wolf", 20)
	if err != nil {
		t.Fatal(err)
	}
	deer, err := board.AddSpecies("deer", 50)
	if err != nil {
		t.Fatal(err)
	}
	if err := board.Bind("wolf", "deer"); err != nil {
		t.Fatal(err)
	}
	if _, err := board.Breed("deer", 10, deer.Generation); err != nil {
		t.Fatal(err)
	}
	report, err := board.Predate("wolf", "deer", 4, wolf.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if report.PredatorPopulation != 4 || report.PreyPopulation != 6 {
		t.Fatalf("unexpected predation report: %+v", report)
	}
	snapshot, err := board.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	restored := impl.NewEcologyBoard(cfg)
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("pair restore: %v", err)
	}
	if err := restored.Validate(); err != nil {
		t.Fatalf("restored validate: %v", err)
	}
	if diet := restored.Diet("wolf"); len(diet) != 1 || diet[0] != "deer" {
		t.Fatalf("restored diet = %v, want [deer]", diet)
	}
	if predators := restored.Predators("deer"); len(predators) != 1 || predators[0] != "wolf" {
		t.Fatalf("restored predators = %v, want [wolf]", predators)
	}
	wolfView, ok := restored.Species("wolf")
	if !ok || wolfView.Population != 4 || wolfView.Generation != 2 {
		t.Fatalf("restored wolf = %+v/%v", wolfView, ok)
	}
	if _, err := restored.Predate("wolf", "deer", 2, wolfView.Generation); err != nil {
		t.Fatalf("post-restore predation with paired relation: %v", err)
	}
	if !restored.Relation("wolf", "deer") {
		t.Fatal("relation disappeared after post-restore predation")
	}

	staleBoard := impl.NewEcologyBoard(cfg)
	predator, err := staleBoard.AddSpecies("wolf", 20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := staleBoard.AddSpecies("deer", 50); err != nil {
		t.Fatal(err)
	}
	if err := staleBoard.Bind("wolf", "deer"); err != nil {
		t.Fatal(err)
	}
	if _, err := staleBoard.Breed("wolf", 5, predator.Generation); err != nil {
		t.Fatal(err)
	}
	predatorBeforeAdvance, _ := staleBoard.Species("wolf")
	oldGeneration := predatorBeforeAdvance.Generation
	advance, err := staleBoard.Advance()
	if err != nil {
		t.Fatal(err)
	}
	if advance.Examined != 2 {
		t.Fatalf("advance examined = %d, want 2", advance.Examined)
	}
	beforeStale, _ := staleBoard.Species("wolf")
	if _, err := staleBoard.Breed("wolf", 1, oldGeneration); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale breed error = %v, want ErrStaleGeneration", err)
	}
	afterStale, _ := staleBoard.Species("wolf")
	if afterStale.Population != beforeStale.Population || afterStale.Generation != beforeStale.Generation {
		t.Fatalf("stale breed changed state: before=%+v after=%+v", beforeStale, afterStale)
	}
	if _, err := staleBoard.Predate("wolf", "deer", 1, oldGeneration); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("stale predate error = %v, want ErrStaleGeneration", err)
	}
}

func TestZZNarrowedSnapshotRejectedAtomically(t *testing.T) {
	cfg := impl.EcoConfig{MaxSpecies: 8, Growth: 5, SettleBudget: 2}
	board := impl.NewEcologyBoard(cfg)
	if _, err := board.AddSpecies("wolf", 20); err != nil {
		t.Fatal(err)
	}
	if _, err := board.AddSpecies("deer", 50); err != nil {
		t.Fatal(err)
	}
	if _, err := board.AddSpecies("rabbit", 80); err != nil {
		t.Fatal(err)
	}
	if err := board.Bind("wolf", "deer"); err != nil {
		t.Fatal(err)
	}
	if err := board.Bind("wolf", "rabbit"); err != nil {
		t.Fatal(err)
	}
	deer, _ := board.Species("deer")
	if _, err := board.Breed("deer", 10, deer.Generation); err != nil {
		t.Fatal(err)
	}
	wolf, _ := board.Species("wolf")
	if _, err := board.Predate("wolf", "deer", 4, wolf.Generation); err != nil {
		t.Fatal(err)
	}
	oldSnapshot, err := board.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	if err := board.RemoveSpecies("rabbit"); err != nil {
		t.Fatal(err)
	}
	if err := board.Configure(impl.EcoConfig{MaxSpecies: 2, Growth: 5, SettleBudget: 2}); err != nil {
		t.Fatal(err)
	}
	beforeRevision := board.Revision()
	beforeGeneration := board.Generation()
	if err := board.Restore(oldSnapshot); !errors.Is(err, impl.ErrSnapshotBounds) {
		t.Fatalf("narrowed restore = %v, want ErrSnapshotBounds", err)
	}
	if board.Revision() != beforeRevision || board.Generation() != beforeGeneration {
		t.Fatalf("rejected restore changed revision/generation: %d/%d -> %d/%d",
			beforeRevision, beforeGeneration, board.Revision(), board.Generation())
	}
	list := board.SpeciesList()
	if len(list) != 2 || list[0].SpeciesID != "deer" || list[1].SpeciesID != "wolf" {
		t.Fatalf("species after rejected restore = %+v", list)
	}
	if got := board.Config(); got.MaxSpecies != 2 {
		t.Fatalf("MaxSpecies = %d, want 2", got.MaxSpecies)
	}
	if _, ok := board.Species("rabbit"); ok {
		t.Fatal("removed rabbit was resurrected by rejected restore")
	}
	if !board.Relation("wolf", "deer") || board.Relation("wolf", "rabbit") {
		t.Fatalf("relations after rejected restore wrong: deer=%v rabbit=%v",
			board.Relation("wolf", "deer"), board.Relation("wolf", "rabbit"))
	}
	deerView, _ := board.Species("deer")
	if deerView.Population != 6 || deerView.Capacity != 50 {
		t.Fatalf("deer after rejected restore = %+v", deerView)
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("validate after rejected restore: %v", err)
	}

	wide := impl.NewEcologyBoard(impl.EcoConfig{MaxSpecies: 3, Growth: 5, SettleBudget: 2})
	if err := wide.Restore(oldSnapshot); err != nil {
		t.Fatalf("old snapshot should fit wide board: %v", err)
	}
	if len(wide.SpeciesList()) != 3 || len(wide.Diet("wolf")) != 2 {
		t.Fatalf("wide restore did not recover paired chain/relations: %+v %v",
			wide.SpeciesList(), wide.Diet("wolf"))
	}
}

func TestZZScaleAdvanceBudgetAndMemory(t *testing.T) {
	const n = 100000
	const budget = 32
	cfg := impl.EcoConfig{MaxSpecies: n, Growth: 1, SettleBudget: budget}
	board := impl.NewEcologyBoard(cfg)
	for i := 0; i < n; i++ {
		if _, err := board.AddSpecies(fmt.Sprintf("species-%06d", i), 100); err != nil {
			t.Fatalf("AddSpecies %d: %v", i, err)
		}
	}
	runtime.GC()
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	for i := 0; i < 64; i++ {
		report, err := board.Advance()
		if err != nil {
			t.Fatal(err)
		}
		if report.Examined > budget {
			t.Fatalf("warmup examined %d > %d", report.Examined, budget)
		}
	}

	samples := make([]time.Duration, 1000)
	var maxExamined int
	for i := range samples {
		start := time.Now()
		report, err := board.Advance()
		samples[i] = time.Since(start)
		if err != nil {
			t.Fatal(err)
		}
		if report.Examined > maxExamined {
			maxExamined = report.Examined
		}
		if report.Examined > budget {
			t.Fatalf("Advance examined %d > budget %d", report.Examined, budget)
		}
	}
	runtime.GC()
	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	p99 := zzPercentile(samples, 0.99)
	max := zzPercentile(samples, 1.0)
	t.Logf("scale n=%d examinedMax=%d p99=%s max=%s HeapAlloc=%.2fMiB HeapInuse=%.2fMiB Sys=%.2fMiB RSS=%dKiB",
		n, maxExamined, p99, max,
		float64(after.HeapAlloc)/(1<<20), float64(after.HeapInuse)/(1<<20),
		float64(after.Sys)/(1<<20), zzRSSKB())
	if p99 > 5*time.Millisecond {
		t.Fatalf("Advance p99=%s exceeds 5ms", p99)
	}
	if after.HeapAlloc > 64<<20 {
		t.Fatalf("HeapAlloc=%.2fMiB exceeds 64MiB", float64(after.HeapAlloc)/(1<<20))
	}
	if err := board.Validate(); err != nil {
		t.Fatalf("scale validate: %v", err)
	}
}
