package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	impl "gsb/batch67-go-game-render-10"
)

// CheckResult is one named acceptance check.
type CheckResult struct {
	Name   string `json:"name"`
	Pass   bool   `json:"pass"`
	Detail string `json:"detail"`
}

// AcceptanceReport aggregates all deterministic checks and measured budgets.
type AcceptanceReport struct {
	GeneratedAt string         `json:"generated_at"`
	Checks      []CheckResult  `json:"checks"`
	Scenes      []*SceneReport `json:"scenes"`
	Passed      bool           `json:"passed"`
}

func addCheck(report *AcceptanceReport, name string, pass bool, detail string) {
	report.Checks = append(report.Checks, CheckResult{Name: name, Pass: pass, Detail: detail})
}

func thresholdLine(ok bool, format string, args ...any) string {
	return fmt.Sprintf(format, args...)
}

// RunAcceptance executes the full deterministic contract + goal metrics.
func RunAcceptance(outDir string, strictTiming bool) (*AcceptanceReport, error) {
	report := &AcceptanceReport{GeneratedAt: time.Now().Format(time.RFC3339)}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}

	// ---- Goal 1: occlusion rejection on the railing scene ----------------
	rail := railingScene()
	railReport, err := runRealScene(rail, true)
	if err != nil {
		return nil, err
	}
	report.Scenes = append(report.Scenes, railReport)
	_ = writeJSONL(filepath.Join(outDir, "trace_railing.jsonl"), railReport.Traces)

	rejectRate := 1.0
	if railReport.BaseOccluderCases > 0 {
		rejectRate = float64(railReport.BaseOccluderRejected) / float64(railReport.BaseOccluderCases)
	}
	addCheck(report, "goal1-railing-wrong-pixels-zero", railReport.WrongPixels == 0 && railReport.WrongChannelSamples == 0 && railReport.DecodeErrors == 0,
		fmt.Sprintf("goalWrongPixels(anchorValid)=%d goalWrongCh=%d allSourceWrongPx=%d anchorOccludedPoints=%d anchorOccludedCorrect=%d decodeErrors=%d",
			railReport.WrongPixels, railReport.WrongChannelSamples, railReport.WrongPixelsAllSources,
			railReport.AnchorOccludedPoints, railReport.AnchorOccludedCorrect, railReport.DecodeErrors))
	addCheck(report, "goal1-occluder-rejection-100pct",
		railReport.BaseOccluderCases == 0 || railReport.BaseOccluderRejected == railReport.BaseOccluderCases,
		fmt.Sprintf("occluderBaseCases=%d rejected=%d rate=%.4f", railReport.BaseOccluderCases, railReport.BaseOccluderRejected, rejectRate))
	addCheck(report, "goal1-railing-retries<=4", railReport.MaxRetriesSeen <= 4,
		fmt.Sprintf("maxRetriesSeen=%d cfgMax=%d", railReport.MaxRetriesSeen, rail.Cfg.MaxRetries))
	addCheck(report, "goal2-railing-channel-samples<=10000", railReport.ChannelSamplesStat <= 10000,
		fmt.Sprintf("channelSamples=%d points=%d (3/point=%d)", railReport.ChannelSamplesStat, railReport.Points, railReport.Points*3))

	// ---- Screen edge seam scene ------------------------------------------
	edge := edgeSeamScene()
	edgeReport, err := runRealScene(edge, true)
	if err != nil {
		return nil, err
	}
	report.Scenes = append(report.Scenes, edgeReport)
	_ = writeJSONL(filepath.Join(outDir, "trace_edges.jsonl"), edgeReport.Traces)
	edgeOK, edgeDetail := checkEdgeSameSide(edge, edgeReport)
	addCheck(report, "edge-no-opposite-side-wrap", edgeOK, edgeDetail)
	addCheck(report, "edge-all-sources-in-bounds-or-env", edgeReport.DecodeErrors == 0 && edgeReport.WrongPixels == 0,
		fmt.Sprintf("decodeErrors=%d wrongPixels=%d", edgeReport.DecodeErrors, edgeReport.WrongPixels))

	// ---- Thin wall must not paint black ---------------------------------
	wall := thinWallScene()
	wallReport, err := runRealScene(wall, false)
	if err != nil {
		return nil, err
	}
	report.Scenes = append(report.Scenes, wallReport)
	addCheck(report, "thin-wall-background-not-black", wallReport.BlackPixels == 0 && wallReport.WrongPixels == 0,
		fmt.Sprintf("blackPixels=%d wrongPixels=%d", wallReport.BlackPixels, wallReport.WrongPixels))

	// ---- Harsh retry budget ---------------------------------------------
	harsh := harshBudgetScene(2000, 4)
	harshReport, err := runRealScene(harsh, false)
	if err != nil {
		return nil, err
	}
	report.Scenes = append(report.Scenes, harshReport)
	// Retries are reported per result; worst-case candidates = points*(max+1).
	candidateAttempts := len(harsh.Points) * (harsh.Cfg.MaxRetries + 1)
	addCheck(report, "goal2-harsh-retries<=4", harshReport.MaxRetriesSeen <= 4,
		fmt.Sprintf("maxRetriesSeen=%d", harshReport.MaxRetriesSeen))
	addCheck(report, "goal2-harsh-channel-samples<=10000", harshReport.ChannelSamplesStat <= 10000,
		fmt.Sprintf("channelSamples=%d", harshReport.ChannelSamplesStat))
	addCheck(report, "goal2-worst-candidate-attempts<=10000", candidateAttempts <= 10000,
		fmt.Sprintf("worstCaseOffsetCandidates=%d (points=%d x (retries+1)=%d)", candidateAttempts, len(harsh.Points), harsh.Cfg.MaxRetries+1))
	addCheck(report, "goal2-harsh-fallback-correct-anchor", harshReport.WrongPixels == 0 && harshReport.AnchorOccludedPoints == 0,
		fmt.Sprintf("goalWrongPixels=%d (all offsets reject depth-1 plane; far anchor fallback is depth-valid)", harshReport.WrongPixels))

	// ---- TIR / critical-angle contract anchors ---------------------------
	tirChecks := checkTIRAnchors(outDir)
	report.Checks = append(report.Checks, tirChecks...)

	// ---- Camera movement / generation atomicity ---------------------------
	camChecks := checkCameraMove()
	report.Checks = append(report.Checks, camChecks...)

	// ---- API edges: null/duplicate/OOB/interleaving -----------------------
	edgeChecks := checkAPIEdges()
	report.Checks = append(report.Checks, edgeChecks...)

	// ---- Timing budget on a representative frame --------------------------
	// The 2ms gate applies to the optimized (non-race) build; the race
	// instrumented build is deliberately ~5-10x slower and is used for race
	// detection rather than timing.
	timing := measureFrameBudget()
	timingPass := timing.P99MS < 2.0 && timing.P50MS < 0.5
	if !strictTiming {
		timingPass = true
	}
	addCheck(report, "goal2-frame-time-p99<2ms", timingPass,
		fmt.Sprintf("strict=%v rounds=%d min=%.4fms p50=%.4fms p99=%.4fms max=%.4fms (points=%d)",
			strictTiming, timing.Rounds, timing.MinMS, timing.P50MS, timing.P99MS, timing.MaxMS, timing.Points))
	addCheck(report, "goal2-frame-time-median<0.5ms", strictTiming && timing.P50MS < 0.5 || !strictTiming,
		fmt.Sprintf("strict=%v p50=%.4fms", strictTiming, timing.P50MS))

	report.Passed = true
	for _, c := range report.Checks {
		if !c.Pass {
			report.Passed = false
		}
	}
	if err := writeReportJSON(filepath.Join(outDir, "acceptance-report.json"), report); err != nil {
		return nil, err
	}
	return report, nil
}

// edgeSameSideFailures replays the deterministic directed border probes (the
// first 2*H + 2*W points of edgeSeamScene) against recorded traces and returns
// any channel that landed on the opposite edge (wrap seam) instead of clamping.
func edgeSameSideFailures(scene *Scene, traces []PointTrace) (checked int, failures []string) {
	idx := 0
	for y := 0; y < scene.Height; y++ {
		pt := traces[idx]
		idx++
		for _, ct := range pt.Channels {
			if ct.IsEnv {
				continue
			}
			checked++
			if ct.SrcX != 0 {
				failures = append(failures, fmt.Sprintf("left edge y=%d ch=%d sampled x=%d", y, ct.Channel, ct.SrcX))
			}
		}
		pt = traces[idx]
		idx++
		for _, ct := range pt.Channels {
			if ct.IsEnv {
				continue
			}
			checked++
			if ct.SrcX != scene.Width-1 {
				failures = append(failures, fmt.Sprintf("right edge y=%d ch=%d sampled x=%d", y, ct.Channel, ct.SrcX))
			}
		}
	}
	for x := 0; x < scene.Width; x++ {
		pt := traces[idx]
		idx++
		for _, ct := range pt.Channels {
			if ct.IsEnv {
				continue
			}
			checked++
			if ct.SrcY != 0 {
				failures = append(failures, fmt.Sprintf("top edge x=%d ch=%d sampled y=%d", x, ct.Channel, ct.SrcY))
			}
		}
		pt = traces[idx]
		idx++
		for _, ct := range pt.Channels {
			if ct.IsEnv {
				continue
			}
			checked++
			if ct.SrcY != scene.Height-1 {
				failures = append(failures, fmt.Sprintf("bottom edge x=%d ch=%d sampled y=%d", x, ct.Channel, ct.SrcY))
			}
		}
	}
	return checked, failures
}

// checkEdgeSameSide verifies the four directed border probes sample the same
// edge after clamping rather than wrapping to the opposite side.
func checkEdgeSameSide(scene *Scene, report *SceneReport) (bool, string) {
	checked, failures := edgeSameSideFailures(scene, report.Traces)
	if len(failures) > 0 {
		return false, fmt.Sprintf("same-edge checks=%d failures=%d first=%s", checked, len(failures), firstN(failures, 3))
	}
	return true, fmt.Sprintf("directed border channel samples checked=%d all clamped to the same edge", checked)
}

func firstN(items []string, n int) string {
	if len(items) <= n {
		return strings.Join(items, "; ")
	}
	return strings.Join(items[:n], "; ") + fmt.Sprintf(" (+%d more)", len(items)-n)
}

func checkTIRAnchors(outDir string) []CheckResult {
	checks := []CheckResult{}
	cfg := highIORTirCfg()
	cube := sentinelCube()

	// Anchor 1: X=0.9 with IOR[2]=2.5 -> Offset ErrTotalInternalReflection and
	// Refract returns the +X environment face (reflected direction dominant).
	g := impl.NewRefractionDepthGuard(cfg)
	if err := g.SetEnvironment(cube); err != nil {
		checks = append(checks, CheckResult{"tir-setenv", false, err.Error()})
		return checks
	}
	const w, h = 32, 32
	colors := encodedColors(w * h)
	depths := make([]float64, w*h)
	for i := range depths {
		depths[i] = 10
	}
	if err := g.BeginFrame(1, w, h, impl.Camera{ID: 1, Position: impl.Vec3{Z: 3}}, colors, depths); err != nil {
		checks = append(checks, CheckResult{"tir-begin", false, err.Error()})
		return checks
	}
	tirPoint := impl.RefractPoint{
		X: 8, Y: 12, Depth: 5, Normal: impl.Vec3{Z: 1},
		Incident:  impl.Vec3{X: 0.9, Z: -math.Sqrt(1 - 0.81)},
		Thickness: 6,
	}
	if _, _, err := g.Offset(tirPoint, 2); !strings.Contains(err.Error(), "total internal reflection") {
		checks = append(checks, CheckResult{"tir-offset-sentinel", false, fmt.Sprintf("err=%v", err)})
	} else {
		checks = append(checks, CheckResult{"tir-offset-sentinel", true, "Offset(p,2) returns ErrTotalInternalReflection at X=0.9/IOR=2.5"})
	}
	res, err := g.Refract(tirPoint)
	if err != nil {
		checks = append(checks, CheckResult{"tir-refract-env", false, err.Error()})
	} else if res.Source != impl.SourceEnvironment {
		checks = append(checks, CheckResult{"tir-refract-env", false, fmt.Sprintf("source=%v want environment", res.Source)})
	} else if _, face, isEnv := decodeComponent(res.Color.R); !isEnv || face != 0 {
		checks = append(checks, CheckResult{"tir-refract-env-face", false, fmt.Sprintf("color=%+v decodedFace=%d env=%v", res.Color, face, isEnv)})
	} else {
		checks = append(checks, CheckResult{"tir-refract-env-face", true, "TIR point returns cube[0] (+X face from reflected direction)"})
	}

	// Anchor 2: the same high IOR with the canonical X=0.6 incident stays on
	// screen. Mirror the shipped TestStatsCountsSamplesAndFallbacks first half
	// on a fresh guard: one clean point -> Points=1, ChannelSamples=3, Env=0.
	gCanon := impl.NewRefractionDepthGuard(cfg)
	if err := gCanon.BeginFrame(1, w, h, impl.Camera{ID: 1, Position: impl.Vec3{Z: 3}}, colors, depths); err != nil {
		checks = append(checks, CheckResult{"tir-canonical-0.6-stays-screen", false, err.Error()})
	} else {
		canonical := impl.RefractPoint{
			X: 8, Y: 12, Depth: 5, Normal: impl.Vec3{Z: 1},
			Incident:  impl.Vec3{X: 0.6, Z: -0.8},
			Thickness: 6,
		}
		res2, err := gCanon.Refract(canonical)
		stats := gCanon.Stats()
		ok2 := err == nil && res2.Source == impl.SourceOffset && res2.Retries == 0 &&
			stats.Environment == 0 && stats.Points == 1 && stats.ChannelSamples == 3
		checks = append(checks, CheckResult{"tir-canonical-0.6-stays-screen", ok2,
			fmt.Sprintf("source=%s retries=%d envPoints=%d points=%d channelSamples=%d clamped=%d err=%v",
				sourceName(res2.Source), res2.Retries, stats.Environment, stats.Points, stats.ChannelSamples, stats.ClampedOffsets, err)})
	}

	// Anchor 3: moderate X=0.2 stays offset.
	moderate := tirPoint
	moderate.Incident = impl.Vec3{X: 0.2, Z: -math.Sqrt(1 - 0.04)}
	res3, err := g.Refract(moderate)
	checks = append(checks, CheckResult{"tir-moderate-0.2-offset", err == nil && res3.Source == impl.SourceOffset,
		fmt.Sprintf("source=%s err=%v", sourceName(res3.Source), err)})

	// No-environment TIR degrades to the default black face (contract test).
	g2 := impl.NewRefractionDepthGuard(cfg)
	if err := g2.BeginFrame(1, w, h, impl.Camera{ID: 1}, colors, depths); err != nil {
		checks = append(checks, CheckResult{"tir-noenv-begin", false, err.Error()})
		return checks
	}
	res4, err := g2.Refract(tirPoint)
	checks = append(checks, CheckResult{"tir-no-env-black", err == nil && res4.Source == impl.SourceEnvironment && res4.Color == (impl.RGB{}),
		fmt.Sprintf("color=%+v source=%s err=%v", res4.Color, sourceName(res4.Source), err)})

	// Dense grazing sweep: no panics/NaN errors and every outcome is a valid
	// plane source or a traced environment face.
	sweepOK := true
	sweepDetail := ""
	for i := 0; i <= 200; i++ {
		x := -0.999 + float64(i)/200*1.998
		p := tirPoint
		p.Incident = impl.Vec3{X: x, Z: -math.Sqrt(math.Max(0, 1-x*x))}
		r, e := g.Refract(p)
		if e != nil {
			sweepOK = false
			sweepDetail = fmt.Sprintf("sweep x=%.3f err=%v", x, e)
			break
		}
		tr := traceColor(&Scene{Width: w, Height: h, Depths: depths}, r.Color, p.Depth)
		for _, ct := range tr {
			if !ct.IsEnv && (ct.SourceIndex < 0 || ct.SourceIndex >= len(depths)) {
				sweepOK = false
				sweepDetail = fmt.Sprintf("sweep x=%.3f bad source %+v", x, ct)
			}
		}
	}
	checks = append(checks, CheckResult{"tir-grazing-sweep-201", sweepOK, sweepDetail})
	_ = outDir
	return checks
}

func checkCameraMove() []CheckResult {
	checks := []CheckResult{}
	const w, h = 32, 32
	g := impl.NewRefractionDepthGuard(defaultAcceptCfg())
	rng := newRand(4242)
	frameCount := 60
	for frame := 1; frame <= frameCount; frame++ {
		// Each frame uses a distinct exact frame tag in the encoded colors and
		// a distinct camera; depths alternate between flat and striped.
		n := w * h
		colors := make([]impl.RGB, n)
		depths := make([]float64, n)
		for i := 0; i < n; i++ {
			code := float64(frame*n+i) / encodeScale
			colors[i] = impl.RGB{R: code, G: code, B: code}
			if (i/w+frame)%3 == 0 {
				depths[i] = 2
			} else {
				depths[i] = 20
			}
		}
		cam := impl.Camera{ID: 1000 + frame, Position: impl.Vec3{X: float64(frame) * 0.1, Y: 0, Z: 3 + float64(frame%5)}}
		if err := g.BeginFrame(frame*7, w, h, cam, colors, depths); err != nil {
			checks = append(checks, CheckResult{"camera-move-frame", false, fmt.Sprintf("frame %d: %v", frame, err)})
			return checks
		}
		if got := g.Generation(); got != frame {
			checks = append(checks, CheckResult{"camera-move-generation", false, fmt.Sprintf("frame %d generation=%d want %d", frame, got, frame)})
			return checks
		}
		if gotCam, ok := g.Camera(); !ok || gotCam != cam {
			checks = append(checks, CheckResult{"camera-move-camera-publish", false, fmt.Sprintf("frame %d cam=%+v ok=%v want %+v", frame, gotCam, ok, cam)})
			return checks
		}
		// Refract a fixed + random point set and prove every component traces
		// to the CURRENT frame encoding (frame tag decoded from the value).
		for q := 0; q < 24; q++ {
			p := impl.RefractPoint{
				X: 2 + rng.Intn(w-4), Y: 2 + rng.Intn(h-4), Depth: 5,
				Normal: impl.Vec3{Z: 1}, Incident: impl.Vec3{X: 0.6, Z: -0.8}, Thickness: 6,
			}
			res, err := g.Refract(p)
			if err != nil {
				checks = append(checks, CheckResult{"camera-move-refract", false, fmt.Sprintf("frame %d (%d,%d): %v", frame, p.X, p.Y, err)})
				return checks
			}
			for _, comp := range [3]float64{res.Color.R, res.Color.G, res.Color.B} {
				if comp >= 1.0 {
					continue // env not installed here; should not happen
				}
				codeInt := int(math.Round(comp * encodeScale))
				decodedFrame := codeInt / n
				if decodedFrame != frame {
					checks = append(checks, CheckResult{"camera-move-no-stale-flash", false,
						fmt.Sprintf("frame %d point(%d,%d) decodedFrame=%d (previous camera底色闪回)", frame, p.X, p.Y, decodedFrame)})
					return checks
				}
			}
			if px, ok := g.Pixel(p.X, p.Y); !ok || px != res.Color {
				checks = append(checks, CheckResult{"camera-move-pixel", false, fmt.Sprintf("frame %d pixel mismatch", frame)})
				return checks
			}
		}
	}
	checks = append(checks, CheckResult{"camera-move-60-frames-atomic", true,
		fmt.Sprintf("%d camera switches with %d refracts each; every sample traced to the current generation", frameCount, 24)})

	// A rejected BeginFrame after a good one must keep the published frame.
	goodColors := encodedColors(w * h)
	goodDepths := make([]float64, w*h)
	for i := range goodDepths {
		goodDepths[i] = 10
	}
	if err := g.BeginFrame(1000, w, h, impl.Camera{ID: 999}, goodColors, goodDepths); err != nil {
		checks = append(checks, CheckResult{"camera-move-rejected-setup", false, err.Error()})
		return checks
	}
	beforeGen := g.Generation()
	err := g.BeginFrame(1001, w, h, impl.Camera{ID: -1}, goodColors, goodDepths)
	if err == nil || !strings.Contains(err.Error(), "invalid refraction source") {
		checks = append(checks, CheckResult{"camera-move-rejected-keeps-state", false, fmt.Sprintf("err=%v", err)})
		return checks
	}
	if g.Generation() != beforeGen {
		checks = append(checks, CheckResult{"camera-move-rejected-keeps-state", false, fmt.Sprintf("generation changed %d->%d", beforeGen, g.Generation())})
		return checks
	}
	cam, _ := g.Camera()
	if cam.ID != 999 {
		checks = append(checks, CheckResult{"camera-move-rejected-keeps-state", false, fmt.Sprintf("camera id=%d want 999", cam.ID)})
		return checks
	}
	checks = append(checks, CheckResult{"camera-move-rejected-keeps-state", true, "failed BeginFrame leaves generation/camera/planes untouched"})
	return checks
}

func checkAPIEdges() []CheckResult {
	checks := []CheckResult{}
	cfg := defaultAcceptCfg()
	g := impl.NewRefractionDepthGuard(cfg)

	// No source.
	if _, err := g.Refract(impl.RefractPoint{X: 1, Y: 1}); !strings.Contains(err.Error(), "source not copied") {
		checks = append(checks, CheckResult{"edge-no-source-refract", false, fmt.Sprintf("err=%v", err)})
	} else {
		checks = append(checks, CheckResult{"edge-no-source-refract", true, "Refract before BeginFrame -> ErrNoSource"})
	}
	if _, _, err := g.Offset(impl.RefractPoint{X: 1, Y: 1}, 0); !strings.Contains(err.Error(), "source not copied") {
		checks = append(checks, CheckResult{"edge-no-source-offset", false, fmt.Sprintf("err=%v", err)})
	} else {
		checks = append(checks, CheckResult{"edge-no-source-offset", true, "Offset before BeginFrame -> ErrNoSource"})
	}
	if _, ok := g.Pixel(0, 0); ok {
		checks = append(checks, CheckResult{"edge-no-source-pixel", false, "Pixel reported before frame"})
	} else if _, ok := g.Depth(0, 0); ok {
		checks = append(checks, CheckResult{"edge-no-source-depth", false, "Depth reported before frame"})
	} else {
		checks = append(checks, CheckResult{"edge-no-source-accessors", true, "Pixel/Depth report !ok before frame"})
	}

	const w, h = 16, 16
	colors := encodedColors(w * h)
	depths := make([]float64, w*h)
	for i := range depths {
		depths[i] = 10
	}
	// Null / short / zero-dim / bad camera / NaN inputs must be rejected with
	// the classified sentinel and must not mutate the guard.
	nanDepths := append([]float64(nil), depths...)
	nanDepths[5] = math.NaN()
	badCamera := impl.Camera{ID: -1}
	type badBeginCase struct {
		name   string
		frame  int
		width  int
		height int
		camera impl.Camera
		col    []impl.RGB
		dep    []float64
		want   string
	}
	badCases := []badBeginCase{
		{"nil-planes", 1, w, h, impl.Camera{ID: 1}, nil, nil, "invalid refraction source"},
		{"short-color", 1, w, h, impl.Camera{ID: 1}, colors[:10], depths, "invalid refraction source"},
		{"short-depth", 1, w, h, impl.Camera{ID: 1}, colors, depths[:10], "invalid refraction source"},
		{"zero-width", 1, 0, h, impl.Camera{ID: 1}, colors, depths, "invalid refraction frame"},
		{"negative-height", 1, w, -2, impl.Camera{ID: 1}, colors, depths, "invalid refraction frame"},
		{"negative-frame", -1, w, h, impl.Camera{ID: 1}, colors, depths, "invalid refraction frame"},
		{"negative-camera", 1, w, h, badCamera, colors, depths, "invalid refraction source"},
		{"nan-depth", 1, w, h, impl.Camera{ID: 1}, colors, nanDepths, "invalid refraction source"},
		{"nan-color", 1, w, h, impl.Camera{ID: 1}, func() []impl.RGB {
			c := append([]impl.RGB(nil), colors...)
			c[3].G = math.NaN()
			return c
		}(), depths, "invalid refraction source"},
	}
	for _, tc := range badCases {
		err := g.BeginFrame(tc.frame, tc.width, tc.height, tc.camera, tc.col, tc.dep)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			checks = append(checks, CheckResult{"edge-begin-" + tc.name, false, fmt.Sprintf("err=%v want contains %q", err, tc.want)})
		} else {
			checks = append(checks, CheckResult{"edge-begin-" + tc.name, true, tc.name + " rejected"})
		}
	}
	// Bad config is validated by a fresh guard (the shared g already has a good
	// config and a successful frame later).
	badCfg := impl.RefractionConfig{MaxOffset: -1, MaxRetries: 2, Scale: 1, IOR: [3]float64{1, 1, 1}}
	badG := impl.NewRefractionDepthGuard(badCfg)
	if err := badG.BeginFrame(1, w, h, impl.Camera{ID: 1}, colors, depths); !strings.Contains(err.Error(), "invalid refraction config") {
		checks = append(checks, CheckResult{"edge-bad-config", false, fmt.Sprintf("err=%v", err)})
	} else {
		checks = append(checks, CheckResult{"edge-bad-config", true, "negative MaxOffset -> ErrInvalidConfig"})
	}

	// Successful frame for OOB / channel / duplicate checks.
	if err := g.BeginFrame(1, w, h, impl.Camera{ID: 1}, colors, depths); err != nil {
		checks = append(checks, CheckResult{"edge-begin-ok", false, err.Error()})
		return checks
	}
	if _, err := g.Refract(impl.RefractPoint{X: 999, Y: 1, Depth: 5, Normal: impl.Vec3{Z: 1}, Incident: impl.Vec3{X: 0.6, Z: -0.8}}); !strings.Contains(err.Error(), "invalid refraction point") {
		checks = append(checks, CheckResult{"edge-oob-refract", false, fmt.Sprintf("err=%v", err)})
	} else {
		checks = append(checks, CheckResult{"edge-oob-refract", true, "out-of-range Refract -> ErrInvalidPoint without panic"})
	}
	if _, _, err := g.Offset(impl.RefractPoint{X: 1, Y: 1}, 3); !strings.Contains(err.Error(), "invalid color channel") {
		checks = append(checks, CheckResult{"edge-bad-channel", false, fmt.Sprintf("err=%v", err)})
	} else {
		checks = append(checks, CheckResult{"edge-bad-channel", true, "channel 3 -> ErrInvalidChannel"})
	}
	if _, _, err := g.Offset(impl.RefractPoint{X: -1, Y: 1}, 0); !strings.Contains(err.Error(), "invalid refraction point") {
		checks = append(checks, CheckResult{"edge-oob-offset", false, fmt.Sprintf("err=%v", err)})
	} else {
		checks = append(checks, CheckResult{"edge-oob-offset", true, "negative Offset point -> ErrInvalidPoint"})
	}
	if _, ok := g.Pixel(99, 99); ok {
		checks = append(checks, CheckResult{"edge-oob-pixel", false, "OOB Pixel reported"})
	}
	if _, ok := g.Depth(-1, 0); ok {
		checks = append(checks, CheckResult{"edge-oob-depth", false, "OOB Depth reported"})
	} else {
		checks = append(checks, CheckResult{"edge-oob-accessors", true, "OOB Pixel/Depth -> !ok"})
	}

	// Duplicate points are deterministic and overwrite the same pixel.
	p := impl.RefractPoint{X: 5, Y: 7, Depth: 5, Normal: impl.Vec3{Z: 1}, Incident: impl.Vec3{X: 0.6, Z: -0.8}, Thickness: 6}
	r1, e1 := g.Refract(p)
	r2, e2 := g.Refract(p)
	if e1 != nil || e2 != nil || r1 != r2 {
		checks = append(checks, CheckResult{"edge-duplicate-deterministic", false, fmt.Sprintf("r1=%+v e1=%v r2=%+v e2=%v", r1, e1, r2, e2)})
	} else if px, ok := g.Pixel(5, 7); !ok || px != r1.Color {
		checks = append(checks, CheckResult{"edge-duplicate-deterministic", false, "Pixel mismatch after duplicate Refract"})
	} else {
		checks = append(checks, CheckResult{"edge-duplicate-deterministic", true, "duplicate Refract identical result + Pixel"})
	}

	// Snapshot / malformed restore / reset.
	data, err := g.Snapshot()
	if err != nil {
		checks = append(checks, CheckResult{"edge-snapshot", false, err.Error()})
	} else if err := g.Restore([]byte("not-a-snapshot")); !strings.Contains(err.Error(), "malformed refraction snapshot") {
		checks = append(checks, CheckResult{"edge-malformed-restore", false, fmt.Sprintf("err=%v", err)})
	} else if err := g.Restore(nil); !strings.Contains(err.Error(), "malformed refraction snapshot") {
		checks = append(checks, CheckResult{"edge-nil-restore", false, fmt.Sprintf("err=%v", err)})
	} else if px, ok := g.Pixel(5, 7); !ok || px != r1.Color {
		checks = append(checks, CheckResult{"edge-malformed-restore-keeps-state", false, "state changed after bad Restore"})
	} else {
		checks = append(checks, CheckResult{"edge-malformed-restore", true, "garbage/nil Restore -> ErrBadSnapshot and state preserved"})
	}
	restored := impl.NewRefractionDepthGuard(impl.RefractionConfig{})
	if err := restored.Restore(data); err != nil {
		checks = append(checks, CheckResult{"edge-restore-zero-cfg", false, err.Error()})
	} else if restored.Config() != cfg || restored.Generation() != g.Generation() {
		checks = append(checks, CheckResult{"edge-restore-zero-cfg", false, fmt.Sprintf("cfg=%+v gen=%d/%d", restored.Config(), restored.Generation(), g.Generation())})
	} else if px, ok := restored.Pixel(5, 7); !ok || px != r1.Color {
		checks = append(checks, CheckResult{"edge-restore-zero-cfg", false, "restored output pixel mismatch"})
	} else {
		checks = append(checks, CheckResult{"edge-restore-zero-cfg", true, "Restore into zero-config guard recovers cfg/generation/output"})
	}
	g.Reset()
	if g.Generation() != 0 {
		checks = append(checks, CheckResult{"edge-reset", false, "generation not zero"})
	} else if _, ok := g.Camera(); ok {
		checks = append(checks, CheckResult{"edge-reset", false, "camera still present"})
	} else if _, ok := g.Environment(); ok {
		checks = append(checks, CheckResult{"edge-reset", false, "env still present"})
	} else if g.Stats() != (impl.RefractStats{}) {
		checks = append(checks, CheckResult{"edge-reset", false, fmt.Sprintf("stats=%+v", g.Stats())})
	} else if g.Config() != cfg {
		checks = append(checks, CheckResult{"edge-reset", false, "config not preserved"})
	} else if _, err := g.Refract(p); !strings.Contains(err.Error(), "source not copied") {
		checks = append(checks, CheckResult{"edge-reset", false, fmt.Sprintf("after reset err=%v", err)})
	} else {
		checks = append(checks, CheckResult{"edge-reset", true, "Reset clears state/stats/env but keeps config and refuses Refract"})
	}
	return checks
}
