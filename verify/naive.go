package main

import (
	"math"
	"time"

	impl "gsb/batch67-go-game-render-10"
)

// naiveBuggySampler is an independent reproduction of the pre-fix rendering
// anti-patterns described in the task prompt:
//   - per-channel linear screen offset with NO depth comparison,
//   - modulo wrap at screen borders (samples the opposite edge -> colored seam),
//   - grazing/high-IOR samples still taken from the screen (no TIR/env path),
//   - no retry / unoffset fallback.
//
// It runs on the same encoded scenes so the tracing oracle measures the same
// acceptance metrics against the defective behavior.
func naiveBuggySampler(scene *Scene) *SceneReport {
	report := &SceneReport{Scene: scene.Name, Sampler: "naive-buggy-baseline"}
	start := time.Now()
	for _, p := range scene.Points {
		var color impl.RGB
		for c := 0; c < 3; c++ {
			ior := scene.Cfg.IOR[c]
			ox := int(math.Round(p.Incident.X * p.Thickness * scene.Cfg.Scale * ior))
			oy := int(math.Round(p.Incident.Y * p.Thickness * scene.Cfg.Scale * ior))
			// Bug: modulo wrap around the screen instead of edge clamping.
			qx := ((p.X+ox)%scene.Width + scene.Width) % scene.Width
			qy := ((p.Y+oy)%scene.Height + scene.Height) % scene.Height
			sample := scene.Colors[qy*scene.Width+qx]
			switch c {
			case 0:
				color.R = sample.R
			case 1:
				color.G = sample.G
			case 2:
				color.B = sample.B
			}
		}
		report.Points++
		traces := traceColor(scene, color, p.Depth)
		pt := PointTrace{X: p.X, Y: p.Y, Source: "naive-wrap", Channels: traces}
		report.Traces = append(report.Traces, pt)
		anchorIndex := p.Y*scene.Width + p.X
		anchorValid := scene.Depths[anchorIndex] >= p.Depth
		wrongGoal := 0
		for _, ct := range traces {
			if ct.IsEnv {
				continue
			}
			bad := ct.SourceIndex < 0 || ct.SourceIndex >= len(scene.Depths) || !ct.DepthValid
			if bad {
				report.WrongChannelAllSources++
				if anchorValid {
					wrongGoal++
					report.WrongChannelSamples++
				}
			}
		}
		if wrongGoal > 0 {
			report.WrongPixels++
		}
		if !anchorValid {
			report.AnchorOccludedPoints++
			if color == scene.Colors[anchorIndex] {
				report.AnchorOccludedCorrect++
			}
		}
		if color == (impl.RGB{}) {
			report.BlackPixels++
		}
		for c := 0; c < 3; c++ {
			ior := scene.Cfg.IOR[c]
			ox := int(math.Round(p.Incident.X * p.Thickness * scene.Cfg.Scale * ior))
			oy := int(math.Round(p.Incident.Y * p.Thickness * scene.Cfg.Scale * ior))
			tx := ((p.X+ox)%scene.Width + scene.Width) % scene.Width
			ty := ((p.Y+oy)%scene.Height + scene.Height) % scene.Height
			baseIndex := ty*scene.Width + tx
			if scene.Depths[baseIndex] >= p.Depth {
				continue
			}
			report.BaseOccluderCases++
			if traces[c].SourceIndex == baseIndex {
				// The naive sampler always consumes its wrapped base target.
				continue
			}
			report.BaseOccluderRejected++
		}
	}
	report.DurationMS = float64(time.Since(start).Microseconds()) / 1000.0
	return report
}

// runRepro compares the naive buggy baseline against the shipped guard on the
// same scenes and returns both reports for evidence.
func runRepro(outDir string) ([]*SceneReport, error) {
	scenes := []*Scene{railingScene(), edgeSeamScene(), thinWallScene(), tirReproScene()}
	reports := make([]*SceneReport, 0, len(scenes)*2)
	for _, scene := range scenes {
		naive := naiveBuggySampler(scene)
		reports = append(reports, naive)
		real, err := runRealScene(scene, true)
		if err != nil {
			return nil, err
		}
		reports = append(reports, real)
		_ = writeJSONL(outDir+"/repro_"+scene.Name+"_real.jsonl", real.Traces)
	}
	if err := writeReportJSON(outDir+"/repro-report.json", reports); err != nil {
		return nil, err
	}
	return reports, nil
}
