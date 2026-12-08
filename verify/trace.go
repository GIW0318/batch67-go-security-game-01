package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	impl "gsb/batch67-go-game-render-10"
)

// ChannelTrace records the exact source pixel decoded from one output channel.
type ChannelTrace struct {
	Channel      int     `json:"channel"`
	SourceIndex  int     `json:"source_index"`
	SrcX         int     `json:"src_x"`
	SrcY         int     `json:"src_y"`
	SrcDepth     float64 `json:"src_depth"`
	SurfaceDepth float64 `json:"surface_depth"`
	DepthValid   bool    `json:"depth_valid"`
	IsEnv        bool    `json:"is_env"`
	EnvFace      int     `json:"env_face"`
}

// PointTrace ties one Refract call to its decoded per-channel provenance.
type PointTrace struct {
	X          int             `json:"x"`
	Y          int             `json:"y"`
	Retries    int             `json:"retries"`
	Source     string          `json:"source"`
	EnvPoint   bool            `json:"env_point"`
	Wrong      bool            `json:"wrong"`
	WrongChans int             `json:"wrong_channels"`
	Channels   [3]ChannelTrace `json:"channels"`
}

// SceneReport is the measured outcome of running one scene through a sampler.
type SceneReport struct {
	Scene                  string       `json:"scene"`
	Sampler                string       `json:"sampler"`
	Points                 int          `json:"points"`
	WrongPixels            int          `json:"wrong_pixels_anchor_valid"`
	WrongChannelSamples    int          `json:"wrong_channel_samples_anchor_valid"`
	AnchorOccludedPoints   int          `json:"anchor_occluded_points"`
	AnchorOccludedCorrect  int          `json:"anchor_occluded_correct"`
	WrongPixelsAllSources  int          `json:"wrong_pixels_all_sources"`
	WrongChannelAllSources int          `json:"wrong_channel_all_sources"`
	EnvPoints              int          `json:"env_points"`
	BlackPixels            int          `json:"black_pixels"`
	MaxRetriesSeen         int          `json:"max_retries_seen"`
	ChannelSamplesStat     int          `json:"channel_samples_stat"`
	ClampedOffsetsStat     int          `json:"clamped_offsets_stat"`
	BaseOccluderCases      int          `json:"base_occluder_cases"`
	BaseOccluderRejected   int          `json:"base_occluder_rejected"`
	DecodeErrors           int          `json:"decode_errors"`
	DurationMS             float64      `json:"duration_ms"`
	Traces                 []PointTrace `json:"traces,omitempty"`
	Violations             []string     `json:"violations,omitempty"`
}

func clampCoord(value, extent int) int {
	if value < 0 {
		return 0
	}
	if value >= extent {
		return extent - 1
	}
	return value
}

// traceColor decodes an output RGB into per-channel provenance using the scene
// depth plane.
func traceColor(scene *Scene, color impl.RGB, surfaceDepth float64) [3]ChannelTrace {
	components := [3]float64{color.R, color.G, color.B}
	var traces [3]ChannelTrace
	for c, comp := range components {
		ct := ChannelTrace{Channel: c, SurfaceDepth: surfaceDepth, SourceIndex: -1}
		if idx, face, isEnv := decodeComponent(comp); isEnv {
			ct.IsEnv = true
			ct.EnvFace = face
			ct.DepthValid = true
		} else if idx < 0 || idx >= len(scene.Depths) {
			ct.SourceIndex = idx
			ct.DepthValid = false
		} else {
			ct.SourceIndex = idx
			ct.SrcX = idx % scene.Width
			ct.SrcY = idx / scene.Width
			ct.SrcDepth = scene.Depths[idx]
			ct.DepthValid = scene.Depths[idx] >= surfaceDepth
		}
		traces[c] = ct
	}
	return traces
}

// runRealScene drives the shipped implementation through the scene and measures
// every acceptance metric from observable behavior plus encoded-color tracing.
func runRealScene(scene *Scene, keepTraces bool) (*SceneReport, error) {
	g := impl.NewRefractionDepthGuard(scene.Cfg)
	if scene.EnvSet {
		if err := g.SetEnvironment(scene.Env); err != nil {
			return nil, err
		}
	}
	camera := impl.Camera{ID: 74356, Position: impl.Vec3{Z: 3}}
	if err := g.BeginFrame(1, scene.Width, scene.Height, camera, scene.Colors, scene.Depths); err != nil {
		return nil, fmt.Errorf("BeginFrame: %w", err)
	}

	report := &SceneReport{Scene: scene.Name, Sampler: "RefractionDepthGuard"}
	start := time.Now()
	results := make([]impl.RefractResult, len(scene.Points))
	for i, p := range scene.Points {
		result, err := g.Refract(p)
		if err != nil {
			return nil, fmt.Errorf("Refract(%d,%d): %w", p.X, p.Y, err)
		}
		results[i] = result
		if result.Retries > report.MaxRetriesSeen {
			report.MaxRetriesSeen = result.Retries
		}
		if result.Color == (impl.RGB{}) {
			report.BlackPixels++
		}
	}
	report.DurationMS = float64(time.Since(start).Microseconds()) / 1000.0
	stats := g.Stats()
	report.ChannelSamplesStat = stats.ChannelSamples
	report.ClampedOffsetsStat = stats.ClampedOffsets

	for i, p := range scene.Points {
		result := results[i]
		traces := traceColor(scene, result.Color, p.Depth)
		pt := PointTrace{X: p.X, Y: p.Y, Retries: result.Retries, Source: sourceName(result.Source), Channels: traces}
		envPoint := result.Source == impl.SourceEnvironment
		pt.EnvPoint = envPoint
		if envPoint {
			report.EnvPoints++
		}
		anchorIndex := p.Y*scene.Width + p.X
		anchorValid := scene.Depths[anchorIndex] >= p.Depth
		if !anchorValid {
			report.AnchorOccludedPoints++
			if result.Color == scene.Colors[anchorIndex] {
				report.AnchorOccludedCorrect++
			}
		}
		wrongAll := 0
		wrongGoal := 0
		for _, ct := range traces {
			if ct.IsEnv {
				continue
			}
			if ct.SourceIndex < 0 || ct.SourceIndex >= len(scene.Depths) {
				report.DecodeErrors++
				wrongAll++
				if anchorValid {
					wrongGoal++
				}
				continue
			}
			if !ct.DepthValid {
				wrongAll++
				report.WrongChannelAllSources++
				if anchorValid {
					wrongGoal++
					report.WrongChannelSamples++
				}
			}
		}
		pt.Wrong = wrongGoal > 0
		pt.WrongChans = wrongGoal
		if wrongAll > 0 {
			report.WrongPixelsAllSources++
		}
		if wrongGoal > 0 {
			report.WrongPixels++
			if len(report.Violations) < 24 {
				report.Violations = append(report.Violations, fmt.Sprintf(
					"goal1 wrong-color pixel (%d,%d) anchorValid=%v retries=%d source=%s chans=%s",
					p.X, p.Y, anchorValid, result.Retries, sourceName(result.Source), formatWrongChans(traces)))
			}
		}
		if keepTraces {
			report.Traces = append(report.Traces, pt)
		}

		// Independent base-candidate rejection accounting via the public Offset
		// contract plus the same screen-edge clamping the sampler applies.
		for c := 0; c < 3; c++ {
			ox, oy, err := g.Offset(p, c)
			if err != nil {
				if isTIR(err) {
					continue
				}
				return nil, fmt.Errorf("Offset(%d,%d,%d): %w", p.X, p.Y, c, err)
			}
			tx := clampCoord(p.X+ox, scene.Width)
			ty := clampCoord(p.Y+oy, scene.Height)
			baseIndex := ty*scene.Width + tx
			if scene.Depths[baseIndex] >= p.Depth {
				continue
			}
			report.BaseOccluderCases++
			finalIndex := traces[c].SourceIndex
			if finalIndex == baseIndex {
				if len(report.Violations) < 64 {
					report.Violations = append(report.Violations, fmt.Sprintf(
						"occluder not rejected at (%d,%d) ch=%d base=(%d,%d) idx=%d depth=%v surface=%v final=%d",
						p.X, p.Y, c, tx, ty, baseIndex, scene.Depths[baseIndex], p.Depth, finalIndex))
				}
			} else {
				report.BaseOccluderRejected++
			}
		}
	}
	report.Points = len(scene.Points)
	return report, nil
}

func sourceName(s impl.RefractSource) string {
	switch s {
	case impl.SourceOffset:
		return "offset"
	case impl.SourceUnoffset:
		return "unoffset"
	case impl.SourceEnvironment:
		return "environment"
	default:
		return "unknown"
	}
}

func isTIR(err error) bool {
	return err != nil && strings.Contains(err.Error(), "total internal reflection")
}

func formatWrongChans(t [3]ChannelTrace) string {
	out := ""
	for _, ct := range t {
		if ct.IsEnv {
			out += fmt.Sprintf("c%d=env(%d) ", ct.Channel, ct.EnvFace)
			continue
		}
		out += fmt.Sprintf("c%d=idx%d@(%d,%d)d%.2f ", ct.Channel, ct.SourceIndex, ct.SrcX, ct.SrcY, ct.SrcDepth)
	}
	return out
}

// writeJSONL appends trace records to a file for terminal inspection.
func writeJSONL(path string, records []PointTrace) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, rec := range records {
		if err := enc.Encode(rec); err != nil {
			return err
		}
	}
	return nil
}

// writeReportJSON writes a compact JSON summary.
func writeReportJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
