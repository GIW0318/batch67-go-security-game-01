// Command bench samples single-list processing latency for a 5000-entry
// list and reports p50/p95/p99/max against the 5 ms P99 acceptance line.
// The primary number is the full public Resolve path (canonical marshal of
// the versioned body, digest, signature verify, parse, validation, chain
// replay and atomic index commit); pure marshal/digest units are reported
// as secondary diagnostics.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"time"

	impl "gsb/batch67-go-safety-auth-13"
)

const (
	entries     = 5000
	warmup      = 100
	sampleCount = 2001
	thresholdMS = 5.0
	reportPath  = "artifacts/my-bench-report.json"
)

var sink uint64

var (
	rootKey      = []byte("root-signing-key")
	benchIssuerK = []byte("bench-issuer-key")
)

type sampleSet struct {
	Name        string    `json:"name"`
	Entries     int       `json:"entries"`
	Samples     int       `json:"samples"`
	Warmup      int       `json:"warmup"`
	P50MS       float64   `json:"p50_ms"`
	P95MS       float64   `json:"p95_ms"`
	P99MS       float64   `json:"p99_ms"`
	MaxMS       float64   `json:"max_ms"`
	MeanMS      float64   `json:"mean_ms"`
	ThresholdMS float64   `json:"threshold_ms"`
	Pass        bool      `json:"pass"`
	SamplesMS   []float64 `json:"samples_ms"`
}

type benchReport struct {
	GeneratedAt string      `json:"generated_at"`
	GoVersion   string      `json:"go_version"`
	CPU         string      `json:"cpu"`
	GOMAXPROCS  int         `json:"gomaxprocs"`
	Entries     int         `json:"entries"`
	ThresholdMS float64     `json:"threshold_ms"`
	MaxP99MS    float64     `json:"max_p99_ms"`
	Pass        bool        `json:"pass"`
	Sets        []sampleSet `json:"sets"`
}

func main() {
	out := flag.String("out", reportPath, "report output path")
	flag.Parse()
	if err := run(*out); err != nil {
		fmt.Fprintln(os.Stderr, "bench fatal:", err)
		os.Exit(2)
	}
}

func run(outPath string) error {
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}

	big := buildBigList()
	body := impl.MarshalList(big)

	h := impl.NewTrustedListHierarchy(impl.ListConfig{
		MaxDepth: 2, MaxEntriesPerList: entries + 16, MaxListBytes: 32 << 20, CacheTTL: time.Hour,
	}, "root-issuer", rootKey)
	h.SetNow(time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC))
	root := impl.TrustedList{
		ListID: "root-1", Issuer: "root-issuer", Version: 1, Level: 0, Location: "mem://root-1",
		IssuedAt: time.Date(2026, 11, 5, 8, 0, 0, 0, time.UTC),
		Entries: []impl.ServiceEntry{{
			ServiceID: "bench-issuer", ServiceType: impl.EntryTypeIssuer, Status: impl.EntryStatusGranted,
			EffectiveAt: time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC), Key: benchIssuerK,
		}},
	}
	rootBody := impl.MarshalList(root)
	if _, err := h.RegisterRoot(rootBody, impl.SignList(rootKey, rootBody)); err != nil {
		return err
	}

	// warmup all units
	for i := 0; i < warmup; i++ {
		sink += uint64(len(impl.MarshalList(big)))
		sink += uint64(len(impl.DigestList(body)))
		big.Version = i + 1
		warmBody := impl.MarshalList(big)
		_, err := h.Resolve(impl.ListPointer{ListID: big.ListID, Location: big.Location, Digest: impl.DigestList(warmBody)},
			warmBody, impl.SignList(benchIssuerK, warmBody))
		if err != nil {
			return fmt.Errorf("warmup resolve %d: %w", i, err)
		}
	}
	big.Version = warmup + 1

	marshalSamples := timeSamples(sampleCount, func() {
		b := impl.MarshalList(big)
		sink += uint64(len(b))
	})
	digestSamples := timeSamples(sampleCount, func() {
		d := impl.DigestList(body)
		s := impl.SignList(benchIssuerK, body)
		sink += uint64(len(d) + len(s))
	})
	resolveSamples := make([]float64, 0, sampleCount)
	for i := 0; i < sampleCount; i++ {
		big.Version = warmup + 1 + i
		sampleBody := impl.MarshalList(big)
		ptr := impl.ListPointer{ListID: big.ListID, Location: big.Location, Digest: impl.DigestList(sampleBody)}
		signature := impl.SignList(benchIssuerK, sampleBody)
		start := time.Now()
		accepted, err := h.Resolve(ptr, sampleBody, signature)
		resolveSamples = append(resolveSamples, float64(time.Since(start).Nanoseconds())/1e6)
		if err != nil {
			return fmt.Errorf("sample resolve %d (version %d): %w", i, big.Version, err)
		}
		if accepted.Version != big.Version {
			return fmt.Errorf("accepted version %d != %d", accepted.Version, big.Version)
		}
	}

	sets := []sampleSet{
		summarize("marshal_5000", marshalSamples),
		summarize("digest_sign_5000", digestSamples),
		summarize("resolve_full_5000", resolveSamples),
	}
	maxP99 := 0.0
	allPass := true
	for _, set := range sets {
		fmt.Printf("%-22s n=%d p50=%.4fms p95=%.4fms p99=%.4fms max=%.4fms mean=%.4fms pass=%v\n",
			set.Name, set.Samples, set.P50MS, set.P95MS, set.P99MS, set.MaxMS, set.MeanMS, set.Pass)
		if set.P99MS > maxP99 {
			maxP99 = set.P99MS
		}
		if !set.Pass {
			allPass = false
		}
	}
	report := benchReport{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano),
		GoVersion:   runtime.Version(),
		CPU:         runtime.GOARCH,
		GOMAXPROCS:  runtime.GOMAXPROCS(0),
		Entries:     entries,
		ThresholdMS: thresholdMS,
		MaxP99MS:    maxP99,
		Pass:        allPass,
		Sets:        sets,
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		return err
	}
	fmt.Printf("BENCH %s max_p99=%.4fms threshold=%.2fms report=%s sink=%d\n",
		map[bool]string{true: "PASS", false: "FAIL"}[allPass], maxP99, thresholdMS, outPath, sink)
	if !allPass {
		return fmt.Errorf("p99 threshold violated")
	}
	return nil
}

func buildBigList() impl.TrustedList {
	now := time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)
	list := impl.TrustedList{
		ListID: "bench-list", Issuer: "bench-issuer", Version: 1, Level: 1,
		Location: "mem://bench-list", IssuedAt: now.Add(-time.Hour),
		Entries: make([]impl.ServiceEntry, entries),
	}
	for i := 0; i < entries; i++ {
		list.Entries[i] = impl.ServiceEntry{
			ServiceID:   fmt.Sprintf("bench-service-%05d", i),
			ServiceType: impl.EntryTypeService,
			Status:      impl.EntryStatusGranted,
			EffectiveAt: now.Add(-30 * time.Minute),
		}
	}
	return list
}

func timeSamples(n int, op func()) []float64 {
	out := make([]float64, 0, n)
	for i := 0; i < n; i++ {
		start := time.Now()
		op()
		out = append(out, float64(time.Since(start).Nanoseconds())/1e6)
	}
	return out
}

func summarize(name string, samples []float64) sampleSet {
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	var sum float64
	for _, v := range sorted {
		sum += v
	}
	p99 := percentileNearestRank(sorted, 0.99)
	set := sampleSet{
		Name: name, Entries: entries, Samples: len(samples), Warmup: warmup,
		P50MS:       percentileNearestRank(sorted, 0.50),
		P95MS:       percentileNearestRank(sorted, 0.95),
		P99MS:       p99,
		MaxMS:       sorted[len(sorted)-1],
		MeanMS:      sum / float64(len(sorted)),
		ThresholdMS: thresholdMS,
		SamplesMS:   samples,
	}
	set.Pass = p99 <= thresholdMS
	return set
}

func percentileNearestRank(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(p*float64(len(sorted))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}
