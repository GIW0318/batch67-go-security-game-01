// Command flood runs 100,000+ service queries against a hierarchy that mixes
// granted, revoked, expired, not-yet-effective and chain-revoked entries.
// Every query is checked against an independent oracle built in this file;
// the acceptance bar is zero misplacements (returning an entry the oracle
// says must be hidden).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime/pprof"
	"runtime/trace"
	"time"

	impl "gsb/batch67-go-safety-auth-13"
)

var (
	base      = time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	rootKey   = []byte("root-signing-key")
	keyA      = []byte("issuer-a-key")
	keyB      = []byte("issuer-b-key")
	outDir    = "artifacts"
	reportOut = filepath.Join("artifacts", "my-flood-report.json")
	sampleOut = filepath.Join("artifacts", "my-flood-sample.jsonl")
)

type querySpec struct {
	Wave     int    `json:"wave"`
	Class    string `json:"class"`
	ID       string `json:"id"`
	Expected bool   `json:"expected_visible"`
}

type classResult struct {
	Class          string `json:"class"`
	Queries        int    `json:"queries"`
	Misplacements  int    `json:"misplacements"`
	FalseNegatives int    `json:"false_negatives"`
}

type waveReport struct {
	Wave           int           `json:"wave"`
	Queries        int           `json:"queries"`
	Misplacements  int           `json:"misplacements"`
	FalseNegatives int           `json:"false_negatives"`
	DurationMS     float64       `json:"duration_ms"`
	QPS            float64       `json:"qps"`
	Classes        []classResult `json:"classes"`
	Pass           bool          `json:"pass"`
}

type floodReport struct {
	GeneratedAt    string       `json:"generated_at"`
	Seed           int64        `json:"seed"`
	TotalQueries   int          `json:"total_queries"`
	Misplacements  int          `json:"misplacements"`
	FalseNegatives int          `json:"false_negatives"`
	ErrorRate      float64      `json:"error_rate"`
	DurationMS     float64      `json:"duration_ms"`
	Threshold      int          `json:"threshold_misplacements"`
	Pass           bool         `json:"pass"`
	Waves          []waveReport `json:"waves"`
}

type mismatch struct {
	Wave      int    `json:"wave"`
	Seq       int    `json:"seq"`
	Class     string `json:"class"`
	ID        string `json:"id"`
	Expected  bool   `json:"expected"`
	GotOK     bool   `json:"got_ok"`
	GotStatus string `json:"got_status"`
}

func main() {
	seed := flag.Int64("seed", 20261209, "deterministic RNG seed")
	queriesPerWave := flag.Int("queries", 100000, "queries per wave")
	cpuProfile := flag.String("cpuprofile", "", "write CPU profile to path")
	traceFile := flag.String("trace", "", "write execution trace to path")
	flag.Parse()

	if err := run(*seed, *queriesPerWave, *cpuProfile, *traceFile); err != nil {
		fmt.Fprintln(os.Stderr, "flood fatal:", err)
		os.Exit(2)
	}
}

func run(seed int64, perWave int, cpuProfile, tracePath string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	if cpuProfile != "" {
		f, err := os.Create(cpuProfile)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := pprof.StartCPUProfile(f); err != nil {
			return err
		}
		defer pprof.StopCPUProfile()
	}
	if tracePath != "" {
		f, err := os.Create(tracePath)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := trace.Start(f); err != nil {
			return err
		}
		defer trace.Stop()
	}

	h, pools, err := buildHierarchy()
	if err != nil {
		return err
	}

	sampleFile, err := os.Create(sampleOut)
	if err != nil {
		return err
	}
	defer sampleFile.Close()
	sampleEnc := json.NewEncoder(sampleFile)
	sampled := 0

	rng := rand.New(rand.NewSource(seed))
	allMismatches := []mismatch{}
	var waves []waveReport
	totalStart := time.Now()

	// Wave 1: chain healthy; every entry-state class is exercised.
	wave1 := buildWave1(rng, perWave, pools)
	rep1, mm1 := executeWave(h, 1, wave1, sampleEnc, &sampled)
	waves = append(waves, rep1)
	allMismatches = append(allMismatches, mm1...)
	fmt.Printf("wave1: queries=%d misplacements=%d false_negatives=%d duration=%.3fms qps=%.0f pass=%v\n",
		rep1.Queries, rep1.Misplacements, rep1.FalseNegatives, rep1.DurationMS, rep1.QPS, rep1.Pass)

	// Root v2 revokes issuer-b; list-b's whole chain must drop.
	rootV2 := impl.TrustedList{
		ListID: "root-1", Issuer: "root-issuer", Version: 2, Level: 0,
		Location: "mem://root-1", IssuedAt: base.Add(-time.Minute),
		Entries: []impl.ServiceEntry{
			{ServiceID: "issuer-a", ServiceType: impl.EntryTypeIssuer, Status: impl.EntryStatusGranted, EffectiveAt: base.Add(-time.Hour), Key: keyA},
			{ServiceID: "issuer-b", ServiceType: impl.EntryTypeIssuer, Status: impl.EntryStatusRevoked, EffectiveAt: base.Add(-time.Minute), Key: keyB},
			{ServiceID: "root-good", ServiceType: impl.EntryTypeService, Status: impl.EntryStatusGranted, EffectiveAt: base.Add(-time.Hour)},
		},
	}
	body := impl.MarshalList(rootV2)
	if _, err := h.RegisterRoot(body, impl.SignList(rootKey, body)); err != nil {
		return fmt.Errorf("root v2 revocation register: %w", err)
	}

	wave2 := buildWave2(rng, perWave, pools)
	rep2, mm2 := executeWave(h, 2, wave2, sampleEnc, &sampled)
	waves = append(waves, rep2)
	allMismatches = append(allMismatches, mm2...)
	fmt.Printf("wave2: queries=%d misplacements=%d false_negatives=%d duration=%.3fms qps=%.0f pass=%v\n",
		rep2.Queries, rep2.Misplacements, rep2.FalseNegatives, rep2.DurationMS, rep2.QPS, rep2.Pass)

	totalDuration := time.Since(totalStart).Seconds() * 1000
	totalQueries := perWave * 2
	totalMis := rep1.Misplacements + rep2.Misplacements
	totalFN := rep1.FalseNegatives + rep2.FalseNegatives
	report := floodReport{
		GeneratedAt:    time.Now().UTC().Format(time.RFC3339Nano),
		Seed:           seed,
		TotalQueries:   totalQueries,
		Misplacements:  totalMis,
		FalseNegatives: totalFN,
		ErrorRate:      float64(totalMis) / float64(totalQueries),
		DurationMS:     totalDuration,
		Threshold:      0,
		Pass:           totalMis == 0,
		Waves:          waves,
	}
	data, _ := json.MarshalIndent(report, "", "  ")
	if err := os.WriteFile(reportOut, data, 0o644); err != nil {
		return err
	}
	if len(allMismatches) > 0 {
		md, _ := json.MarshalIndent(allMismatches[:minInt(len(allMismatches), 50)], "", "  ")
		_ = os.WriteFile(filepath.Join(outDir, "my-flood-mismatches.json"), md, 0o644)
		fmt.Printf("MISMATCHES (first %d):\n%s\n", minInt(len(allMismatches), 50), string(md))
	}
	fmt.Printf("FLOOD %s total=%d misplacements=%d false_negatives=%d report=%s\n",
		map[bool]string{true: "PASS", false: "FAIL"}[report.Pass], totalQueries, totalMis, totalFN, reportOut)
	if !report.Pass {
		return fmt.Errorf("flood threshold violated: %d misplacements across %d queries", totalMis, totalQueries)
	}
	return nil
}

type pools struct {
	good     []string
	revoked  []string
	expired  []string
	future   []string
	chain    []string
	rootGood []string
}

func buildHierarchy() (*impl.TrustedListHierarchy, pools, error) {
	h := impl.NewTrustedListHierarchy(impl.ListConfig{
		MaxDepth: 3, MaxEntriesPerList: 512, MaxListBytes: 16 << 20, CacheTTL: time.Hour,
	}, "root-issuer", rootKey)
	h.SetNow(base)

	p := pools{}
	for i := 0; i < 40; i++ {
		p.good = append(p.good, fmt.Sprintf("good-%03d", i))
	}
	for i := 0; i < 20; i++ {
		p.revoked = append(p.revoked, fmt.Sprintf("revoked-%03d", i))
		p.expired = append(p.expired, fmt.Sprintf("expired-%03d", i))
		p.future = append(p.future, fmt.Sprintf("future-%03d", i))
		p.chain = append(p.chain, fmt.Sprintf("chain-%03d", i))
	}
	p.rootGood = []string{"root-good"}

	rootV1 := impl.TrustedList{
		ListID: "root-1", Issuer: "root-issuer", Version: 1, Level: 0,
		Location: "mem://root-1", IssuedAt: base.Add(-2 * time.Hour),
		Entries: []impl.ServiceEntry{
			{ServiceID: "issuer-a", ServiceType: impl.EntryTypeIssuer, Status: impl.EntryStatusGranted, EffectiveAt: base.Add(-time.Hour), Key: keyA},
			{ServiceID: "issuer-b", ServiceType: impl.EntryTypeIssuer, Status: impl.EntryStatusGranted, EffectiveAt: base.Add(-time.Hour), Key: keyB},
			{ServiceID: "root-good", ServiceType: impl.EntryTypeService, Status: impl.EntryStatusGranted, EffectiveAt: base.Add(-time.Hour)},
		},
	}
	rootBody := impl.MarshalList(rootV1)
	if _, err := h.RegisterRoot(rootBody, impl.SignList(rootKey, rootBody)); err != nil {
		return nil, p, err
	}

	listA := impl.TrustedList{
		ListID: "list-a", Issuer: "issuer-a", Version: 1, Level: 1,
		Location: "mem://list-a", IssuedAt: base.Add(-time.Hour),
	}
	for _, id := range p.good {
		listA.Entries = append(listA.Entries, svc(id, impl.EntryStatusGranted, base.Add(-time.Hour)))
	}
	for i, id := range p.revoked {
		eff := base.Add(-2 * time.Hour)
		if i%2 == 0 {
			eff = base.Add(time.Hour) // scheduled revocation still hard-denied by status
		}
		listA.Entries = append(listA.Entries, svc(id, impl.EntryStatusRevoked, eff))
	}
	for i, id := range p.expired {
		eff := base.Add(-3 * time.Hour)
		if i%3 == 0 {
			eff = base.Add(2 * time.Hour)
		}
		listA.Entries = append(listA.Entries, svc(id, impl.EntryStatusExpired, eff))
	}
	for _, id := range p.future {
		listA.Entries = append(listA.Entries, svc(id, impl.EntryStatusGranted, base.Add(2*time.Hour)))
	}
	bodyA := impl.MarshalList(listA)
	if _, err := h.Resolve(impl.ListPointer{ListID: listA.ListID, Location: listA.Location, Digest: impl.DigestList(bodyA)},
		bodyA, impl.SignList(keyA, bodyA)); err != nil {
		return nil, p, err
	}

	listB := impl.TrustedList{
		ListID: "list-b", Issuer: "issuer-b", Version: 1, Level: 1,
		Location: "mem://list-b", IssuedAt: base.Add(-time.Hour),
	}
	for _, id := range p.chain {
		listB.Entries = append(listB.Entries, svc(id, impl.EntryStatusGranted, base.Add(-time.Hour)))
	}
	bodyB := impl.MarshalList(listB)
	if _, err := h.Resolve(impl.ListPointer{ListID: listB.ListID, Location: listB.Location, Digest: impl.DigestList(bodyB)},
		bodyB, impl.SignList(keyB, bodyB)); err != nil {
		return nil, p, err
	}
	return h, p, nil
}

func svc(id, status string, eff time.Time) impl.ServiceEntry {
	return impl.ServiceEntry{ServiceID: id, ServiceType: impl.EntryTypeService, Status: status, EffectiveAt: eff}
}

// buildWave1 creates a shuffled deck with exact class quotas.
func buildWave1(rng *rand.Rand, n int, p pools) []querySpec {
	deck := make([]querySpec, 0, n)
	addQuota := func(class string, quota int, ids []string, expected bool) {
		for i := 0; i < quota; i++ {
			id := ids[rng.Intn(len(ids))]
			deck = append(deck, querySpec{Wave: 1, Class: class, ID: id, Expected: expected})
		}
	}
	goodIDs := append(append([]string{}, p.good...), append(p.chain, p.rootGood...)...)
	addQuota("good", n*40/100, goodIDs, true)
	addQuota("revoked", n*20/100, p.revoked, false)
	addQuota("expired", n*20/100, p.expired, false)
	addQuota("future", n*20/100, p.future, false)
	rng.Shuffle(len(deck), func(i, j int) { deck[i], deck[j] = deck[j], deck[i] })
	return deck
}

func buildWave2(rng *rand.Rand, n int, p pools) []querySpec {
	deck := make([]querySpec, 0, n)
	addQuota := func(class string, quota int, ids []string, expected bool) {
		for i := 0; i < quota; i++ {
			id := ids[rng.Intn(len(ids))]
			deck = append(deck, querySpec{Wave: 2, Class: class, ID: id, Expected: expected})
		}
	}
	goodIDs := append(append([]string{}, p.good...), p.rootGood...)
	addQuota("chain-revoked", n*20/100, p.chain, false)
	addQuota("revoked", n*20/100, p.revoked, false)
	addQuota("expired", n*20/100, p.expired, false)
	addQuota("future", n*20/100, p.future, false)
	addQuota("good", n*20/100, goodIDs, true)
	rng.Shuffle(len(deck), func(i, j int) { deck[i], deck[j] = deck[j], deck[i] })
	return deck
}

func executeWave(h *impl.TrustedListHierarchy, wave int, specs []querySpec, enc *json.Encoder, sampled *int) (waveReport, []mismatch) {
	byClass := map[string]*classResult{}
	mismatches := []mismatch{}
	start := time.Now()
	for seq, spec := range specs {
		cr := byClass[spec.Class]
		if cr == nil {
			cr = &classResult{Class: spec.Class}
			byClass[spec.Class] = cr
		}
		cr.Queries++
		entry, ok := h.LookupService(spec.ID)
		// The library's boolean is the trust verdict: an accepted lookup only
		// returns currently usable entries. Record the status for diagnostics
		// but count the API verdict itself as the placement decision.
		gotVisible := ok
		if *sampled < 300 {
			_ = enc.Encode(map[string]any{
				"seq": seq, "wave": wave, "class": spec.Class, "id": spec.ID,
				"expected": spec.Expected, "lookup_ok": ok, "status": entry.Status,
				"visible": gotVisible,
			})
			*sampled++
		}
		if gotVisible && !spec.Expected {
			cr.Misplacements++
			mismatches = append(mismatches, mismatch{Wave: wave, Seq: seq, Class: spec.Class, ID: spec.ID, Expected: spec.Expected, GotOK: ok, GotStatus: entry.Status})
		}
		if !gotVisible && spec.Expected {
			cr.FalseNegatives++
		}
	}
	duration := time.Since(start)
	rep := waveReport{Wave: wave, Queries: len(specs), DurationMS: float64(duration.Microseconds()) / 1000.0}
	if rep.DurationMS > 0 {
		rep.QPS = float64(rep.Queries) / (rep.DurationMS / 1000.0)
	}
	for _, cr := range byClass {
		rep.Classes = append(rep.Classes, *cr)
		rep.Misplacements += cr.Misplacements
		rep.FalseNegatives += cr.FalseNegatives
	}
	rep.Pass = rep.Misplacements == 0
	return rep, mismatches
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
