package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	impl "gsb/batch67-go-safety-auth-04"
)

const documentPassword = "mrz-secret"

type Scenario struct {
	Name    string         `json:"name"`
	Pass    bool           `json:"pass"`
	Detail  string         `json:"detail"`
	Metrics map[string]any `json:"metrics,omitempty"`
}

type PerfSize struct {
	Samples      int     `json:"samples"`
	PayloadBytes int     `json:"payloadBytes"`
	MinUs        float64 `json:"minUs"`
	P50Us        float64 `json:"p50Us"`
	P95Us        float64 `json:"p95Us"`
	P99Us        float64 `json:"p99Us"`
	MaxUs        float64 `json:"maxUs"`
	MeanUs       float64 `json:"meanUs"`
	P99LimitUs   float64 `json:"p99LimitUs"`
	Pass         bool    `json:"pass"`
}

type Report struct {
	StartedAt    time.Time        `json:"startedAt"`
	FinishedAt   time.Time        `json:"finishedAt,omitempty"`
	GoVersion    string           `json:"goVersion"`
	GoOS         string           `json:"goos"`
	GoArch       string           `json:"goarch"`
	GOMAXPROCS   int              `json:"gomaxprocs"`
	Mode         string           `json:"mode"`
	DurationFlag string           `json:"durationFlag"`
	Targets      map[string]int64 `json:"targets"`
	Scenarios    []Scenario       `json:"scenarios"`
	Perf         *PerfSize        `json:"perf,omitempty"`
	PerfSizes    []PerfSize       `json:"perfSizes,omitempty"`
	ReadBudget   map[string]any   `json:"readBudget,omitempty"`
	Lifetime     map[string]any   `json:"lifetime,omitempty"`
	Soak         map[string]any   `json:"soak,omitempty"`
	Repro        map[string]any   `json:"repro,omitempty"`
	AllPass      bool             `json:"allPass"`
}

var (
	report       Report
	artifactsDir string
	firstErrMu   sync.Mutex
	firstErrors  []string
)

func main() {
	mode := flag.String("mode", "all", "all|trace|functional|attacks|boundary|perf|budget|lifetime|repro|soak")
	duration := flag.Duration("duration", 6*time.Second, "soak duration")
	samples := flag.Int("samples", 20000, "latency samples per payload size")
	workers := flag.Int("workers", 12, "soak workers")
	artifacts := flag.String("artifacts", "artifacts", "artifact directory")
	flag.Parse()

	artifactsDir = *artifacts
	if err := os.MkdirAll(artifactsDir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "create artifacts directory: %v\n", err)
		os.Exit(2)
	}

	report = Report{
		StartedAt:    time.Now(),
		GoVersion:    goVersion(),
		GoOS:         goOS(),
		GoArch:       goArch(),
		GOMAXPROCS:   gomaxprocs(),
		Mode:         *mode,
		DurationFlag: duration.String(),
		Targets:      map[string]int64{},
	}

	switch *mode {
	case "trace":
		runTrace(artifactsDir)
		return
	case "functional":
		runFunctional()
	case "attacks":
		runAttacks()
		runConcurrentAttacks(16, 25)
	case "boundary":
		runBoundary()
	case "perf":
		runPerf(*samples, artifactsDir)
	case "budget":
		runReadBudget()
	case "lifetime":
		runLifetime()
	case "repro":
		runNegativeControl(0, 0, 0)
	case "soak":
		runSoak(*duration, *workers, artifactsDir)
	case "all":
		runFunctional()
		runAttacks()
		runConcurrentAttacks(16, 25)
		runBoundary()
		runPerf(*samples, artifactsDir)
		runReadBudget()
		runLifetime()
		runNegativeControl(
			report.Targets["replayAccepts"],
			report.Targets["orderAccepts"],
			report.Targets["blockedReleases"],
		)
		runSoak(*duration, *workers, artifactsDir)
	default:
		fmt.Fprintf(os.Stderr, "unknown mode %q\n", *mode)
		os.Exit(2)
	}

	writeReport()
}

func addScenario(name string, pass bool, detail string, metrics map[string]any) {
	report.Scenarios = append(report.Scenarios, Scenario{
		Name:    name,
		Pass:    pass,
		Detail:  detail,
		Metrics: metrics,
	})
	status := "PASS"
	if !pass {
		status = "FAIL"
	}
	fmt.Printf("[%s] %s: %s\n", status, name, detail)
}

func recordFirstError(format string, args ...any) {
	firstErrMu.Lock()
	defer firstErrMu.Unlock()
	if len(firstErrors) < 12 {
		firstErrors = append(firstErrors, fmt.Sprintf(format, args...))
	}
}

func firstErrorDetails() []string {
	firstErrMu.Lock()
	defer firstErrMu.Unlock()
	out := make([]string, len(firstErrors))
	copy(out, firstErrors)
	return out
}

func channelConfig(maxAttempts, maxAPDUs, maxChainBytes int, lifetime int64) impl.PaceConfig {
	return impl.PaceConfig{
		MappingAlgorithms: []string{"generic", "integrated"},
		MaxAttempts:       maxAttempts,
		MaxAPDUs:          maxAPDUs,
		MaxChainBytes:     maxChainBytes,
		SessionLifetime:   lifetime,
	}
}

func newChannel(maxAttempts, maxAPDUs, maxChainBytes int, lifetime int64) *impl.PaceDocumentChannel {
	d := impl.NewPaceDocumentChannel(channelConfig(maxAttempts, maxAPDUs, maxChainBytes, lifetime), impl.PacePassword{
		Reference: "MRZ",
		Value:     documentPassword,
	})
	d.SetNow(500)
	return d
}

func openSession(d *impl.PaceDocumentChannel) (impl.PaceSession, error) {
	return openSessionWithMapping(d, "generic")
}

func openSessionWithMapping(d *impl.PaceDocumentChannel, mapping string) (impl.PaceSession, error) {
	if err := d.SelectApplication("eMRTD"); err != nil {
		return impl.PaceSession{}, err
	}
	session, err := d.StartPace(mapping, documentPassword)
	if err != nil {
		return impl.PaceSession{}, err
	}
	if _, err := d.MapKeys(session.ID, "reader-public-"+session.ID); err != nil {
		return impl.PaceSession{}, err
	}
	documentToken, err := d.DocumentToken(session.ID)
	if err != nil {
		return impl.PaceSession{}, err
	}
	readerToken, err := d.ReaderToken(session.ID)
	if err != nil {
		return impl.PaceSession{}, err
	}
	established, err := d.VerifyTokens(session.ID, documentToken, readerToken)
	if err != nil {
		return impl.PaceSession{}, err
	}
	return established, nil
}

func writeReport() {
	report.FinishedAt = time.Now()
	allPass := true
	for _, scenario := range report.Scenarios {
		if !scenario.Pass {
			allPass = false
		}
	}
	for key, value := range report.Targets {
		if (strings.HasSuffix(key, "Accepts") || key == "blockedReleases") && value != 0 {
			allPass = false
		}
	}
	if report.Perf != nil && !report.Perf.Pass {
		allPass = false
	}
	if report.ReadBudget != nil {
		if pass, _ := report.ReadBudget["withinCap"].(bool); !pass {
			allPass = false
		}
	}
	if report.Lifetime != nil {
		if pass, _ := report.Lifetime["pass"].(bool); !pass {
			allPass = false
		}
	}
	if report.Soak != nil {
		if pass, _ := report.Soak["pass"].(bool); !pass {
			allPass = false
		}
	}
	if report.Repro != nil {
		if pass, _ := report.Repro["fixedAllZero"].(bool); !pass {
			allPass = false
		}
	}
	report.AllPass = allPass

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal report: %v\n", err)
		os.Exit(2)
	}
	stamp := time.Now().Format("20060102-150405")
	paths := []string{
		filepath.Join(artifactsDir, "uid74270-acceptance-latest.json"),
		filepath.Join(artifactsDir, "uid74270-acceptance-report.json"),
		filepath.Join(artifactsDir, "uid74270-acceptance-"+stamp+".json"),
	}
	for _, path := range paths {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "write %s: %v\n", path, err)
			os.Exit(2)
		}
	}

	fmt.Println("\n----------------------------------------")
	fmt.Printf("targets: %+v\n", report.Targets)
	if report.Perf != nil {
		fmt.Printf("seal p99=%.3fus (limit 1000000ns) pass=%v samples=%d payload=%dB\n",
			report.Perf.P99Us, report.Perf.Pass, report.Perf.Samples, report.Perf.PayloadBytes)
	}
	if report.ReadBudget != nil {
		fmt.Printf("read budget: %+v\n", report.ReadBudget)
	}
	if report.Lifetime != nil {
		fmt.Printf("lifetime: %+v\n", report.Lifetime)
	}
	if report.Soak != nil {
		fmt.Printf("soak: %+v\n", report.Soak)
	}
	if report.Repro != nil {
		fmt.Printf("repro: naive=%+v fixed=%+v\n",
			map[string]any{"replay": report.Repro["naiveReplayAccepts"], "order": report.Repro["naiveOrderAccepts"], "reboot": report.Repro["naiveRebootReleases"]},
			map[string]any{"replay": report.Repro["realReplayAccepts"], "order": report.Repro["realOrderAccepts"], "reboot": report.Repro["realRebootReleases"]})
	}
	fmt.Printf("overall: %s (elapsed=%s)\n", map[bool]string{true: "ACCEPTANCE-PASS", false: "ACCEPTANCE-FAIL"}[allPass], time.Since(report.StartedAt).Round(time.Millisecond))
	if !allPass {
		os.Exit(1)
	}
}
