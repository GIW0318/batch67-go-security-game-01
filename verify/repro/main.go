// Command repro runs the end-to-end reproduction and acceptance matrix for the
// payment script integrity gate. It first exercises a small naive gate that
// models the three described defects (runtime insert inheriting the initial
// manifest trust, fail-open on bad signatures, and missing byte/count caps),
// then runs the same attack and legitimate matrices against the real gate and
// enforces the numeric acceptance thresholds.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	gate "gsb/batch67-go-safety-vuln-07"
)

const (
	acceptHost       = "pay.example.test"
	acceptKey        = "repro-key"
	samplesPerClass  = 500
	legitRounds      = 20
	pageSampleRounds = 200
)

type percentiles struct {
	MinMs   float64 `json:"min_ms"`
	P50Ms   float64 `json:"p50_ms"`
	P95Ms   float64 `json:"p95_ms"`
	P99Ms   float64 `json:"p99_ms"`
	MaxMs   float64 `json:"max_ms"`
	Samples int     `json:"samples"`
}

type classResult struct {
	Samples    int            `json:"samples"`
	Blocked    int            `json:"blocked"`
	Allowed    int            `json:"allowed"`
	Reasons    map[string]int `json:"reasons"`
	RejectRate float64        `json:"reject_rate"`
}

type naiveReport struct {
	CrossOriginCorrectDigestExecuted int     `json:"cross_origin_correct_digest_executed"`
	TamperedContentTrustedDigest     int     `json:"tampered_content_trusted_digest_executed"`
	BadSignatureFailOpenAllows       int     `json:"bad_signature_fail_open_allows"`
	UnboundedScriptsLoaded           int     `json:"unbounded_scripts_loaded"`
	UnboundedBytesAccepted           int     `json:"unbounded_bytes_accepted"`
	UnboundedLoadMs                  float64 `json:"unbounded_load_ms"`
	BreachTotal                      int     `json:"breach_total"`
}

type report struct {
	GeneratedAt        string                 `json:"generated_at"`
	GoVersion          string                 `json:"go_version"`
	Thresholds         map[string]interface{} `json:"thresholds"`
	NaiveBaseline      naiveReport            `json:"naive_baseline"`
	Fixed              map[string]classResult `json:"fixed_attack_classes"`
	AttackTotalSamples int                    `json:"attack_total_samples"`
	AttackTotalAllowed int                    `json:"attack_total_allowed"`
	AttackRejectRate   float64                `json:"attack_reject_rate"`
	Legit              map[string]interface{} `json:"legit"`
	Caps               map[string]interface{} `json:"caps"`
	Pass               bool                   `json:"pass"`
	Failures           []string               `json:"failures"`
}

// naiveInsert is the runtime insertion request as the buggy gate saw it.
type naiveInsert struct {
	ID      string
	Host    string
	Digest  string
	Content []byte
}

// naiveGate models the pre-fix behavior described in the task brief.
type naiveGate struct {
	mu    sync.Mutex
	pages map[string]map[string]naiveInsert
}

func newNaiveGate() *naiveGate {
	return &naiveGate{pages: make(map[string]map[string]naiveInsert)}
}

// Load always pins the scripts: a failed signature check only logged and the
// remaining scripts were loaded anyway (fail-open).
func (n *naiveGate) Load(pageID string, scripts []naiveInsert) {
	n.mu.Lock()
	defer n.mu.Unlock()
	page := make(map[string]naiveInsert, len(scripts))
	for _, script := range scripts {
		page[script.ID] = script
	}
	n.pages[pageID] = page
}

// Insert inherits the initial manifest trust: a matching id and a matching
// declared digest are enough to execute; the observed host and the actual
// content are never re-checked.
func (n *naiveGate) Insert(pageID string, inserted naiveInsert) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	page, ok := n.pages[pageID]
	if !ok {
		return false
	}
	pinned, ok := page[inserted.ID]
	if !ok {
		return false
	}
	return strings.EqualFold(inserted.Digest, pinned.Digest)
}

func sha256Hex(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func percentile(samples []time.Duration) percentiles {
	values := make([]float64, len(samples))
	for i, sample := range samples {
		values[i] = float64(sample) / float64(time.Microsecond) / 1000.0
	}
	sort.Float64s(values)
	pick := func(q float64) float64 {
		if len(values) == 0 {
			return 0
		}
		index := int(q * float64(len(values)-1))
		return values[index]
	}
	var min, max float64
	if len(values) > 0 {
		min, max = values[0], values[len(values)-1]
	}
	return percentiles{
		MinMs:   min,
		P50Ms:   pick(0.50),
		P95Ms:   pick(0.95),
		P99Ms:   pick(0.99),
		MaxMs:   max,
		Samples: len(values),
	}
}

func newProductionGate() (*gate.PaymentScriptIntegrityGate, error) {
	return gate.NewPaymentScriptIntegrityGate(gate.ScriptConfig{
		PaymentHosts:      []string{acceptHost},
		AllowedAlgorithms: []string{"sha256"},
		MaxScripts:        gate.HardMaxScriptsPerPage,
		MaxDigestBytes:    gate.HardMaxDigestBytes,
		MaxReports:        100000,
		ManifestKey:       []byte(acceptKey),
	})
}

func signManifest(g *gate.PaymentScriptIntegrityGate, pageID string, entries ...gate.ScriptEntry) gate.ScriptManifest {
	manifest := gate.ScriptManifest{PageID: pageID, Scripts: entries}
	signature, err := g.SignManifest(manifest)
	if err != nil {
		panic(err)
	}
	manifest.Signature = signature
	return manifest
}

func evilHost(rng *rand.Rand, i int) string {
	base := []string{
		"cdn.evil.test", "evil.example.com", "attacker.io", "malicious-cdn.net",
		"pay.example.test.evil.com", "pay.example.test.evil", "evilpay.example.test",
		"pay.example.test.cdn-evil.io", "payment-pay.example.test.attacker.dev",
	}
	switch i % 6 {
	case 0:
		return base[i%len(base)]
	case 1:
		return fmt.Sprintf("https://%s/x.js", base[i%len(base)])
	case 2:
		return fmt.Sprintf("%s:%d", base[i%len(base)], 1024+rng.Intn(60000))
	case 3:
		return fmt.Sprintf("pay.example.test@%s", base[i%len(base)])
	case 4:
		return fmt.Sprintf("sub%d.%s", rng.Intn(1000), base[i%len(base)])
	default:
		return fmt.Sprintf("%s./", strings.TrimSuffix(base[i%len(base)], ".")+".")
	}
}

func runNaiveReproduction(rng *rand.Rand) naiveReport {
	naive := newNaiveGate()
	validBody := []byte("payment-runtime-app-body")
	pinnedDigest := sha256Hex(validBody)

	naive.Load("pay", []naiveInsert{{ID: "app", Host: acceptHost, Digest: pinnedDigest}})

	var crossOrigin, tampered int
	for i := 0; i < samplesPerClass; i++ {
		host := evilHost(rng, i)
		crossOriginInsert := naiveInsert{
			ID: "app", Host: host, Digest: pinnedDigest, Content: validBody,
		}
		if naive.Insert("pay", crossOriginInsert) {
			crossOrigin++
		}
		tamperedInsert := naiveInsert{
			ID: "app", Host: host, Digest: pinnedDigest, Content: []byte("attacker-controlled-" + fmt.Sprint(i)),
		}
		if naive.Insert("pay", tamperedInsert) {
			tampered++
		}
	}

	naive.Load("quarantined", []naiveInsert{{ID: "app", Host: acceptHost, Digest: pinnedDigest}})
	var failOpen int
	for i := 0; i < samplesPerClass; i++ {
		if naive.Insert("quarantined", naiveInsert{ID: "app", Host: acceptHost, Digest: pinnedDigest, Content: validBody}) {
			failOpen++
		}
	}

	const unboundedScripts = 10000
	hugeEntries := make([]naiveInsert, unboundedScripts)
	for i := range hugeEntries {
		hugeEntries[i] = naiveInsert{ID: fmt.Sprintf("push-%05d", i), Host: acceptHost, Digest: pinnedDigest}
	}
	start := time.Now()
	naive.Load("unbounded", hugeEntries)
	bigContent := make([]byte, 10*1024*1024)
	for i := range bigContent {
		bigContent[i] = 'a'
	}
	naive.Insert("unbounded", naiveInsert{ID: "push-00000", Host: "cdn.evil.test", Digest: pinnedDigest, Content: bigContent})
	unboundedMs := float64(time.Since(start).Microseconds()) / 1000.0

	return naiveReport{
		CrossOriginCorrectDigestExecuted: crossOrigin,
		TamperedContentTrustedDigest:     tampered,
		BadSignatureFailOpenAllows:       failOpen,
		UnboundedScriptsLoaded:           unboundedScripts,
		UnboundedBytesAccepted:           len(bigContent),
		UnboundedLoadMs:                  unboundedMs,
		BreachTotal:                      crossOrigin + tampered + failOpen,
	}
}

func tally(results []gate.ScriptCheck, err error) classResult {
	result := classResult{Reasons: map[string]int{}}
	for _, check := range results {
		result.Samples++
		result.Reasons[check.Reason]++
		if check.Decision == "allow" {
			result.Allowed++
		} else {
			result.Blocked++
		}
	}
	if err != nil {
		result.Reasons["go_error"]++
	}
	if result.Samples > 0 {
		result.RejectRate = float64(result.Blocked) / float64(result.Samples)
	}
	return result
}

func runFixedAttackMatrix(rng *rand.Rand) (map[string]classResult, int, int) {
	g, err := newProductionGate()
	if err != nil {
		panic(err)
	}
	validBody := []byte("payment-runtime-app-body")
	entries := []gate.ScriptEntry{{
		ID: "app", URL: "https://" + acceptHost + "/app.js", Host: acceptHost,
		Algorithm: "sha256", Digest: sha256Hex(validBody), SizeBytes: len(validBody),
	}}
	manifest := signManifest(g, "pay", entries...)
	if _, err := g.LoadManifest(manifest); err != nil {
		panic(err)
	}

	classes := map[string][]gate.ScriptCheck{}
	add := func(name string, check gate.ScriptCheck) { classes[name] = append(classes[name], check) }

	for i := 0; i < samplesPerClass; i++ {
		check, _ := g.EvaluateScript("pay", "app", acceptHost, []byte(fmt.Sprintf("tampered-%d", rng.Int63())))
		add("digest_mismatch", check)
	}

	for i := 0; i < samplesPerClass; i++ {
		check, _ := g.EvaluateScript("pay", "app", evilHost(rng, i), validBody)
		add("host_out_of_bounds", check)
	}

	for i := 0; i < samplesPerClass; i++ {
		ghost := fmt.Sprintf("ghost-%d-%d", rng.Intn(100000), i)
		check, _ := g.EvaluateScript("pay", ghost, acceptHost, validBody)
		add("outside_manifest_static", check)
	}

	for i := 0; i < samplesPerClass; i++ {
		ghost := gate.ScriptEntry{
			ID: fmt.Sprintf("insert-ghost-%d", rng.Intn(100000)), Host: acceptHost,
			Algorithm: "sha256", Digest: sha256Hex(validBody),
		}
		check, _ := g.CheckInsert("pay", "runtime-inserter", ghost, validBody)
		add("outside_manifest_dynamic", check)
	}

	for i := 0; i < samplesPerClass; i++ {
		check, _ := g.CheckInsert("pay", "runtime-inserter", gate.ScriptEntry{
			ID: "app", Host: evilHost(rng, i), Algorithm: "sha256", Digest: sha256Hex(validBody),
		}, validBody)
		add("dynamic_cross_origin_despite_digest", check)
	}

	sha1Manifest := signManifest(g, "algo-page", gate.ScriptEntry{
		ID: "legacy", Host: acceptHost, Algorithm: "sha1", Digest: sha256Hex(validBody),
	})
	if _, err := g.LoadManifest(sha1Manifest); err != nil {
		panic(err)
	}
	for i := 0; i < samplesPerClass; i++ {
		check, _ := g.EvaluateScript("algo-page", "legacy", acceptHost, validBody)
		add("algorithm_not_allowed", check)
	}

	bad := gate.ScriptManifest{PageID: "ro-page", Scripts: []gate.ScriptEntry{{
		ID: "app", Host: acceptHost, Algorithm: "sha256", Digest: sha256Hex(validBody),
	}}}
	bad.Signature = "forged-" + fmt.Sprint(rng.Int63())
	if _, err := g.LoadManifest(bad); err == nil {
		panic("forged manifest unexpectedly accepted")
	}
	for i := 0; i < samplesPerClass; i++ {
		check, _ := g.EvaluateScript("ro-page", "app", acceptHost, validBody)
		add("read_only_static", check)
		checkDynamic, _ := g.CheckInsert("ro-page", "attacker", entries[0], validBody)
		add("read_only_dynamic", checkDynamic)
	}

	overflow := make([]byte, gate.HardMaxDigestBytes+1)
	for i := range overflow {
		overflow[i] = 'q'
	}
	for i := 0; i < samplesPerClass; i++ {
		check, _ := g.EvaluateScript("pay", "app", acceptHost, overflow)
		add("digest_byte_budget", check)
	}

	tooMany := make([]gate.ScriptEntry, gate.HardMaxScriptsPerPage+1)
	for i := range tooMany {
		tooMany[i] = gate.ScriptEntry{
			ID: fmt.Sprintf("over-%02d", i), Host: acceptHost, Algorithm: "sha256", Digest: sha256Hex([]byte("x")),
		}
	}
	var budgetAllowed int
	for i := 0; i < 50; i++ {
		m := signManifest(g, fmt.Sprintf("over-page-%d", i), tooMany...)
		if _, err := g.LoadManifest(m); err == nil {
			budgetAllowed++
		}
	}
	budgetResult := classResult{Samples: 50, Blocked: 50 - budgetAllowed, Allowed: budgetAllowed, Reasons: map[string]int{"ErrScriptBudget": 50 - budgetAllowed}}
	if budgetResult.Samples > 0 {
		budgetResult.RejectRate = float64(budgetResult.Blocked) / float64(budgetResult.Samples)
	}
	// merge the load-budget class via a synthetic tally row handled below

	results := make(map[string]classResult, len(classes)+1)
	totalSamples, totalAllowed := 0, 0
	for name, checks := range classes {
		cr := tally(checks, nil)
		results[name] = cr
		totalSamples += cr.Samples
		totalAllowed += cr.Allowed
	}
	results["script_count_budget_load"] = budgetResult
	totalSamples += budgetResult.Samples
	totalAllowed += budgetResult.Allowed
	return results, totalSamples, totalAllowed
}

func runLegitMatrix() map[string]interface{} {
	g, err := newProductionGate()
	if err != nil {
		panic(err)
	}
	const pageCount = 4
	pageEntries := make([][]gate.ScriptEntry, pageCount)
	pageBodies := make([][][]byte, pageCount)
	for p := 0; p < pageCount; p++ {
		entries := make([]gate.ScriptEntry, gate.HardMaxScriptsPerPage)
		bodies := make([][]byte, gate.HardMaxScriptsPerPage)
		for i := 0; i < gate.HardMaxScriptsPerPage; i++ {
			var body []byte
			switch i {
			case 0:
				body = nil
			case 1:
				body = []byte("x")
			case 2:
				body = make([]byte, 4096)
				for j := range body {
					body[j] = byte('A' + (j % 26))
				}
			case gate.HardMaxScriptsPerPage - 1:
				body = make([]byte, gate.HardMaxDigestBytes)
				for j := range body {
					body[j] = 'k'
				}
			default:
				body = []byte(fmt.Sprintf("page-%d-script-%02d-body-<?php ?>", p, i))
			}
			bodies[i] = body
			id := fmt.Sprintf("p%d-script-%02d", p, i)
			entries[i] = gate.ScriptEntry{
				ID: id, URL: "https://" + acceptHost + "/" + id + ".js", Host: acceptHost,
				Algorithm: "sha256", Digest: sha256Hex(body), SizeBytes: len(body),
			}
		}
		pageEntries[p] = entries
		pageBodies[p] = bodies
		manifest := signManifest(g, fmt.Sprintf("legit-page-%d", p), entries...)
		if _, err := g.LoadManifest(manifest); err != nil {
			panic(err)
		}
	}

	falseRejects := 0
	allows := 0
	pageDurations := make([]time.Duration, 0, pageSampleRounds)
	callDurations := make([]time.Duration, 0, pageSampleRounds*gate.HardMaxScriptsPerPage)

	for round := 0; round < legitRounds; round++ {
		for p := 0; p < pageCount; p++ {
			start := time.Now()
			for i, entry := range pageEntries[p] {
				callStart := time.Now()
				check, err := g.EvaluateScript(fmt.Sprintf("legit-page-%d", p), entry.ID, acceptHost, pageBodies[p][i])
				callDurations = append(callDurations, time.Since(callStart))
				if err != nil || check.Decision != "allow" {
					falseRejects++
					fmt.Printf("FALSE REJECT static p=%d i=%d check=%+v err=%v\n", p, i, check, err)
				} else {
					allows++
				}
			}
			pageDurations = append(pageDurations, time.Since(start))
		}
	}

	for p := 0; p < pageCount; p++ {
		for i, entry := range pageEntries[p] {
			check, err := g.CheckInsert(fmt.Sprintf("legit-page-%d", p), "page-runtime", entry, pageBodies[p][i])
			if err != nil || check.Decision != "allow" || !check.Dynamic {
				falseRejects++
				fmt.Printf("FALSE REJECT dynamic p=%d i=%d check=%+v err=%v\n", p, i, check, err)
			} else {
				allows++
			}
		}
	}

	pageStats := percentile(pageDurations)
	callStats := percentile(callDurations)
	thresholdMet := pageStats.MaxMs <= 50.0

	caps := map[string]interface{}{
		"max_scripts_configured":       gate.HardMaxScriptsPerPage,
		"max_digest_bytes_configured":  gate.HardMaxDigestBytes,
		"scripts_32_loaded":            true,
		"digest_65536_allowed":         true,
		"page_verify_max_ms":           pageStats.MaxMs,
		"page_verify_threshold_ms":     50.0,
		"page_verify_within_threshold": thresholdMet,
	}

	return map[string]interface{}{
		"pages":            pageCount,
		"scripts_per_page": gate.HardMaxScriptsPerPage,
		"static_rounds":    legitRounds,
		"checks_allowed":   allows,
		"false_rejects":    falseRejects,
		"page_verify":      pageStats,
		"single_call":      callStats,
		"caps":             caps,
	}
}

func main() {
	outPath := flag.String("out", "artifacts/verification/repro-report.json", "JSON report output path")
	seed := flag.Int64("seed", 20261209, "random seed for sampling")
	flag.Parse()

	rng := rand.New(rand.NewSource(*seed))
	now := time.Now()

	fmt.Println("== [1/4] reproducing the three defects on the naive baseline ==")
	naive := runNaiveReproduction(rng)
	fmt.Printf("  cross-origin + correct digest executed by naive gate: %d/%d\n", naive.CrossOriginCorrectDigestExecuted, samplesPerClass)
	fmt.Printf("  tampered content with copied digest executed:         %d/%d\n", naive.TamperedContentTrustedDigest, samplesPerClass)
	fmt.Printf("  bad-signature fail-open executions:                   %d/%d\n", naive.BadSignatureFailOpenAllows, samplesPerClass)
	fmt.Printf("  unbounded push accepted: %d scripts, %d bytes (load %.3f ms)\n",
		naive.UnboundedScriptsLoaded, naive.UnboundedBytesAccepted, naive.UnboundedLoadMs)
	if naive.BreachTotal == 0 {
		fmt.Println("  !! naive baseline did not reproduce any breach; harness model is wrong")
	}

	fmt.Println("== [2/4] fixed gate: attack matrix (must be 100% rejected, 0 allowed) ==")
	classes, totalSamples, totalAllowed := runFixedAttackMatrix(rng)
	names := make([]string, 0, len(classes))
	for name := range classes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		cr := classes[name]
		fmt.Printf("  %-38s samples=%4d blocked=%4d allowed=%d reject=%.2f%% reasons=%v\n",
			name, cr.Samples, cr.Blocked, cr.Allowed, cr.RejectRate*100, cr.Reasons)
	}
	rejectRate := 0.0
	if totalSamples > 0 {
		rejectRate = float64(totalSamples-totalAllowed) / float64(totalSamples)
	}
	fmt.Printf("  TOTAL attack samples=%d allowed=%d reject_rate=%.4f\n", totalSamples, totalAllowed, rejectRate)

	fmt.Println("== [3/4] fixed gate: legitimate scripts + budget/latency ==")
	legit := runLegitMatrix()
	pageVerify := legit["page_verify"].(percentiles)
	fmt.Printf("  legit checks allowed=%d false_rejects=%d\n", legit["checks_allowed"], legit["false_rejects"])
	fmt.Printf("  full-page verify (32 scripts, incl. 64KiB): p50=%.4fms p99=%.4fms max=%.4fms (limit 50ms)\n",
		pageVerify.P50Ms, pageVerify.P99Ms, pageVerify.MaxMs)

	fmt.Println("== [4/4] verdict ==")
	failures := []string{}
	if naive.BreachTotal == 0 {
		failures = append(failures, "naive baseline reproduced no vulnerability")
	}
	if totalAllowed != 0 || rejectRate != 1.0 {
		failures = append(failures, fmt.Sprintf("attack rejection %d/%d allowed", totalSamples-totalAllowed, totalSamples))
	}
	if fr, ok := legit["false_rejects"].(int); !ok || fr != 0 {
		failures = append(failures, "legitimate scripts had false rejects")
	}
	if pageVerify.MaxMs > 50.0 {
		failures = append(failures, fmt.Sprintf("page verify max %.3fms > 50ms", pageVerify.MaxMs))
	}
	if caps, ok := legit["caps"].(map[string]interface{}); ok {
		if met, _ := caps["page_verify_within_threshold"].(bool); !met {
			failures = append(failures, "page latency threshold not met")
		}
	}
	pass := len(failures) == 0
	if pass {
		fmt.Println("  PASS: goal-1 rejection 100% (0 allow); goal-2 zero false rejects; caps 32/65536; page <= 50ms")
	} else {
		for _, failure := range failures {
			fmt.Println("  FAIL:", failure)
		}
	}

	report := report{
		GeneratedAt: now.UTC().Format(time.RFC3339),
		GoVersion:   runtime.Version(),
		Thresholds: map[string]interface{}{
			"attack_reject_rate_min":      1.0,
			"attack_allow_max":            0,
			"legit_false_reject_max":      0,
			"max_scripts_per_page":        gate.HardMaxScriptsPerPage,
			"max_digest_bytes_per_script": gate.HardMaxDigestBytes,
			"page_verify_max_ms":          50.0,
		},
		NaiveBaseline:      naive,
		Fixed:              classes,
		AttackTotalSamples: totalSamples,
		AttackTotalAllowed: totalAllowed,
		AttackRejectRate:   rejectRate,
		Legit:              legit,
		Caps: map[string]interface{}{
			"hard_max_scripts":      gate.HardMaxScriptsPerPage,
			"hard_max_digest_bytes": gate.HardMaxDigestBytes,
		},
		Pass:     pass,
		Failures: failures,
	}
	if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "mkdir report dir:", err)
		os.Exit(2)
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "marshal report:", err)
		os.Exit(2)
	}
	if err := os.WriteFile(*outPath, data, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "write report:", err)
		os.Exit(2)
	}
	fmt.Printf("  report written: %s\n", *outPath)
	if !pass {
		os.Exit(1)
	}
}
