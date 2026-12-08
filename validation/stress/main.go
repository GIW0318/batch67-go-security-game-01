// Command stress drives concurrent Lookup/Resolve/Snapshot/Restore traffic
// against one hierarchy for a fixed duration and reports throughput,
// unexpected errors, panics and deadlock detection. Version rollbacks on the
// shared hot list are expected interleaving outcomes and counted separately.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	impl "gsb/batch67-go-safety-auth-13"
)

var (
	base      = time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	rootKey   = []byte("root-signing-key")
	issuerKey = []byte("stress-issuer-key")
)

type stressReport struct {
	GeneratedAt       string   `json:"generated_at"`
	DurationMS        float64  `json:"duration_ms"`
	Workers           int      `json:"workers"`
	Lookups           int64    `json:"lookups"`
	Resolves          int64    `json:"resolves"`
	Snapshots         int64    `json:"snapshots"`
	Restores          int64    `json:"restores"`
	ExpectedRollbacks int64    `json:"expected_rollbacks"`
	UnexpectedErrors  int64    `json:"unexpected_errors"`
	Panics            int64    `json:"panics"`
	Deadlocked        bool     `json:"deadlocked"`
	GoroutinesAfter   int      `json:"goroutines_after"`
	UnexpectedSamples []string `json:"unexpected_samples,omitempty"`
	Pass              bool     `json:"pass"`
}

func main() {
	duration := flag.Duration("duration", 3*time.Second, "stress duration")
	workers := flag.Int("workers", 12, "worker count")
	out := flag.String("out", "artifacts/my-stress-report.json", "report path")
	flag.Parse()

	report, err := runStress(*duration, *workers)
	if err != nil {
		fmt.Fprintln(os.Stderr, "stress fatal:", err)
		os.Exit(2)
	}
	data, _ := json.MarshalIndent(report, "", "  ")
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write report:", err)
		os.Exit(2)
	}
	fmt.Printf("STRESS %s duration=%.0fms workers=%d lookups=%d resolves=%d snapshots=%d restores=%d rollbacks=%d unexpected=%d panics=%d deadlocked=%v goroutines=%d\n",
		map[bool]string{true: "PASS", false: "FAIL"}[report.Pass], report.DurationMS, report.Workers,
		report.Lookups, report.Resolves, report.Snapshots, report.Restores,
		report.ExpectedRollbacks, report.UnexpectedErrors, report.Panics, report.Deadlocked, report.GoroutinesAfter)
	if !report.Pass {
		os.Exit(1)
	}
}

func runStress(duration time.Duration, workerCount int) (stressReport, error) {
	h := impl.NewTrustedListHierarchy(impl.ListConfig{
		MaxDepth: 2, MaxEntriesPerList: 256, MaxListBytes: 32 << 20, CacheTTL: time.Hour,
	}, "root-issuer", rootKey)
	h.SetNow(base)

	root := impl.TrustedList{
		ListID: "root-1", Issuer: "root-issuer", Version: 1, Level: 0, Location: "mem://root-1",
		IssuedAt: base.Add(-2 * time.Hour),
		Entries: []impl.ServiceEntry{{
			ServiceID: "stress-issuer", ServiceType: impl.EntryTypeIssuer, Status: impl.EntryStatusGranted,
			EffectiveAt: base.Add(-time.Hour), Key: issuerKey,
		}},
	}
	rootBody := impl.MarshalList(root)
	if _, err := h.RegisterRoot(rootBody, impl.SignList(rootKey, rootBody)); err != nil {
		return stressReport{}, fmt.Errorf("root register: %w", err)
	}

	const perWorkerServices = 24
	knownIDs := make([]string, 0, workerCount*perWorkerServices+64)
	// One private list per worker so its serial version stream always advances.
	for w := 0; w < workerCount; w++ {
		listID := fmt.Sprintf("w%d-list", w)
		list := impl.TrustedList{
			ListID: listID, Issuer: "stress-issuer", Version: 1, Level: 1,
			Location: "mem://" + listID, IssuedAt: base.Add(-time.Hour),
		}
		for i := 0; i < perWorkerServices; i++ {
			id := fmt.Sprintf("w%d-svc-%02d", w, i)
			knownIDs = append(knownIDs, id)
			list.Entries = append(list.Entries, impl.ServiceEntry{
				ServiceID: id, ServiceType: impl.EntryTypeService, Status: impl.EntryStatusGranted,
				EffectiveAt: base.Add(-time.Hour),
			})
		}
		body := impl.MarshalList(list)
		if _, err := h.Resolve(impl.ListPointer{ListID: listID, Location: list.Location, Digest: impl.DigestList(body)},
			body, impl.SignList(issuerKey, body)); err != nil {
			return stressReport{}, fmt.Errorf("worker %d setup resolve: %w", w, err)
		}
	}
	// Shared hot list contended by every worker with a shared version counter.
	hotIDs := make([]string, 32)
	hot := impl.TrustedList{ListID: "hot-list", Issuer: "stress-issuer", Version: 1, Level: 1,
		Location: "mem://hot-list", IssuedAt: base.Add(-time.Hour)}
	for i := range hotIDs {
		hotIDs[i] = fmt.Sprintf("hot-svc-%02d", i)
		hot.Entries = append(hot.Entries, impl.ServiceEntry{
			ServiceID: hotIDs[i], ServiceType: impl.EntryTypeService, Status: impl.EntryStatusGranted,
			EffectiveAt: base.Add(-time.Hour),
		})
		knownIDs = append(knownIDs, hotIDs[i])
	}
	hotBody := impl.MarshalList(hot)
	if _, err := h.Resolve(impl.ListPointer{ListID: hot.ListID, Location: hot.Location, Digest: impl.DigestList(hotBody)},
		hotBody, impl.SignList(issuerKey, hotBody)); err != nil {
		return stressReport{}, fmt.Errorf("hot setup: %w", err)
	}
	knownIDs = append(knownIDs, "missing-1", "missing-2", "", "w0-svc-00")

	var (
		lookups, resolves, snapshots, restores, rollbacks, unexpected, panics atomic.Int64
		hotVersion                                                            atomic.Uint64
		latestSnapshot                                                        atomic.Value // []byte
		sampleMu                                                              sync.Mutex
		samples                                                               []string
	)
	addSample := func(format string, args ...any) {
		sampleMu.Lock()
		if len(samples) < 20 {
			samples = append(samples, fmt.Sprintf(format, args...))
		}
		sampleMu.Unlock()
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	start := time.Now()
	for w := 0; w < workerCount; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					panics.Add(1)
					buf := make([]byte, 4096)
					n := runtime.Stack(buf, false)
					addSample("worker %d panic: %v\n%s", worker, r, string(buf[:n]))
				}
			}()
			localVersion := int64(1)
			listID := fmt.Sprintf("w%d-list", worker)
			rng := newStressRNG(uint64(worker + 1))
			for {
				select {
				case <-stop:
					return
				default:
				}
				switch rng.Intn(100) {
				case 0, 1, 2, 3, 4, 5, 6: // 70% lookups
					id := knownIDs[rng.Intn(len(knownIDs))]
					h.LookupService(id)
					lookups.Add(1)
				case 7, 8, 9, 10, 11, 12: // 6% private list resolve
					localVersion++
					list := impl.TrustedList{
						ListID: listID, Issuer: "stress-issuer", Version: int(localVersion), Level: 1,
						Location: "mem://" + listID, IssuedAt: base.Add(-time.Hour),
						Entries: privateEntries(worker, rng),
					}
					body := impl.MarshalList(list)
					_, err := h.Resolve(impl.ListPointer{ListID: listID, Location: list.Location, Digest: impl.DigestList(body)},
						body, impl.SignList(issuerKey, body))
					resolves.Add(1)
					if err != nil && !errors.Is(err, impl.ErrVersionRollback) {
						unexpected.Add(1)
						addSample("private resolve w%d v%d: %v", worker, localVersion, err)
					}
				case 13, 14, 15, 16, 17, 18, 19, 20, 21: // 9% hot list resolve (cross-worker ordering)
					v := int(hotVersion.Add(1)) + 1
					list := impl.TrustedList{
						ListID: "hot-list", Issuer: "stress-issuer", Version: v, Level: 1,
						Location: "mem://hot-list", IssuedAt: base.Add(-time.Hour),
						Entries: hotEntries(rng),
					}
					body := impl.MarshalList(list)
					_, err := h.Resolve(impl.ListPointer{ListID: "hot-list", Location: "mem://hot-list", Digest: impl.DigestList(body)},
						body, impl.SignList(issuerKey, body))
					resolves.Add(1)
					if err != nil {
						if errors.Is(err, impl.ErrVersionRollback) {
							rollbacks.Add(1)
						} else {
							unexpected.Add(1)
							addSample("hot resolve v%d: %v", v, err)
						}
					}
				case 22, 23, 24, 25: // 4% snapshot
					data, err := h.Snapshot()
					if err != nil {
						unexpected.Add(1)
						addSample("snapshot: %v", err)
					} else {
						snapshots.Add(1)
						latestSnapshot.Store(data)
					}
				case 26, 27: // 2% restore of the latest snapshot
					if data, ok := latestSnapshot.Load().([]byte); ok {
						if err := h.Restore(data); err != nil {
							unexpected.Add(1)
							addSample("restore: %v", err)
						} else {
							restores.Add(1)
						}
					}
				default: // remaining ~9%: extra lookups
					h.LookupService(hotIDs[rng.Intn(len(hotIDs))])
					lookups.Add(1)
				}
			}
		}(w)
	}

	time.Sleep(duration)
	close(stop)

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	deadlocked := false
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		deadlocked = true
		buf := make([]byte, 1<<20)
		n := runtime.Stack(buf, true)
		addSample("deadlock watchdog stacks:\n%s", string(buf[:n]))
	}

	elapsed := time.Since(start)
	rep := stressReport{
		GeneratedAt:       time.Now().UTC().Format(time.RFC3339Nano),
		DurationMS:        float64(elapsed.Milliseconds()),
		Workers:           workerCount,
		Lookups:           lookups.Load(),
		Resolves:          resolves.Load(),
		Snapshots:         snapshots.Load(),
		Restores:          restores.Load(),
		ExpectedRollbacks: rollbacks.Load(),
		UnexpectedErrors:  unexpected.Load(),
		Panics:            panics.Load(),
		Deadlocked:        deadlocked,
		GoroutinesAfter:   runtime.NumGoroutine(),
		UnexpectedSamples: samples,
		Pass:              !deadlocked && unexpected.Load() == 0 && panics.Load() == 0,
	}
	return rep, nil
}

func privateEntries(worker int, rng *stressRNG) []impl.ServiceEntry {
	entries := make([]impl.ServiceEntry, 24)
	for i := range entries {
		status := impl.EntryStatusGranted
		if rng.Intn(50) == 0 {
			status = impl.EntryStatusRevoked
		}
		entries[i] = impl.ServiceEntry{
			ServiceID: fmt.Sprintf("w%d-svc-%02d", worker, i), ServiceType: impl.EntryTypeService,
			Status: status, EffectiveAt: base.Add(-time.Hour),
		}
	}
	return entries
}

func hotEntries(rng *stressRNG) []impl.ServiceEntry {
	entries := make([]impl.ServiceEntry, 32)
	for i := range entries {
		entries[i] = impl.ServiceEntry{
			ServiceID: fmt.Sprintf("hot-svc-%02d", i), ServiceType: impl.EntryTypeService,
			Status: impl.EntryStatusGranted, EffectiveAt: base.Add(-time.Hour),
		}
	}
	return entries
}

// stressRNG is a tiny lock-free deterministic PRNG (the worker goroutines each
// own one instance).
type stressRNG struct{ state uint64 }

func newStressRNG(seed uint64) *stressRNG {
	return &stressRNG{state: seed*6364136223846793005 + 1442695040888963407}
}

func (r *stressRNG) Intn(n int) int {
	r.state = r.state*6364136223846793005 + 1442695040888963407
	return int((r.state >> 33) % uint64(n))
}
