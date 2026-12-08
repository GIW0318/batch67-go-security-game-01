// Command repro runs the scripted adversarial lifesteal scenario against the
// real production warden, the independent oracle and the defective naive
// baseline. It emits a per-event JSONL trace and a JSON acceptance report so
// the defect classes are reproduced at runtime and the fix is proven exact.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	impl "gsb/batch67-go-game-dev-18"
	"gsb/batch67-go-game-dev-18/verify"
)

type report struct {
	GeneratedAt        string         `json:"generated_at"`
	Goal1              goal1Report    `json:"goal1_step_budget"`
	Goal2              goal2Report    `json:"goal2_accuracy"`
	Scenarios          []scenarioRep  `json:"scenarios"`
	NaiveDefectClasses map[string]int `json:"naive_defect_classes"`
	Passed             bool           `json:"passed"`
}

type goal1Report struct {
	Events            int     `json:"events"`
	RuntimePhaseSteps uint64  `json:"runtime_phase_steps"`
	Budget            int     `json:"budget"`
	StepsPerEvent     float64 `json:"steps_per_event"`
	NaiveRescanSteps  uint64  `json:"naive_rescan_steps_quadratic"`
	Pass              bool    `json:"pass"`
}

type goal2Report struct {
	RealOracleMismatches int  `json:"real_oracle_mismatches"`
	DeviationPoints      int  `json:"deviation_points"`
	DroppedExact         bool `json:"dropped_exact"`
	Pass                 bool `json:"pass"`
}

type scenarioRep struct {
	Name               string            `json:"name"`
	Events             int               `json:"events"`
	RealOracleMismatch int               `json:"real_oracle_mismatches"`
	NaiveDivergentRows int               `json:"naive_divergent_rows"`
	DefectClasses      map[string]int    `json:"defect_classes"`
	Trace              []verify.TraceRow `json:"trace"`
}

type scriptedEvent struct {
	row     int
	ev      impl.DamageEvent
	advance int // frames to advance BEFORE this event (0 = none)
	note    string
}

func main() {
	outDir := flag.String("out", "artifacts/verification", "directory for trace/report artifacts")
	flag.Parse()
	if err := run(*outDir); err != nil {
		fmt.Fprintf(os.Stderr, "repro failed: %v\n", err)
		os.Exit(1)
	}
}

func run(outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	report := report{
		GeneratedAt:        time.Now().Format(time.RFC3339),
		NaiveDefectClasses: map[string]int{},
	}

	cfgA := impl.LifestealConfig{PerHitCap: 50, PerSecondCap: 60, WindowFrames: 3, MaxReductionPercent: 90}
	scA, rowsA, classesA, err := runScenario("adversarial-trace", cfgA, adversarialScript())
	if err != nil {
		return err
	}
	report.Scenarios = append(report.Scenarios, scA)
	for k, v := range classesA {
		report.NaiveDefectClasses[k] += v
	}

	cfgB := impl.LifestealConfig{PerHitCap: 100, PerSecondCap: 100000, WindowFrames: 3, MaxReductionPercent: 90}
	scB, rowsB, classesB, err := runScenario("ceiling-and-step-frame", cfgB, ceilingScript())
	if err != nil {
		return err
	}
	report.Scenarios = append(report.Scenarios, scB)
	for k, v := range classesB {
		report.NaiveDefectClasses[k] += v
	}

	// Goal 1: real runtime phase-step count on a fresh 64-event frame.
	w64 := impl.NewLifestealConversionWarden(cfgA)
	if err := w64.RegisterActor("hero", 1_000_000); err != nil {
		return err
	}
	if err := w64.RegisterSource("blade", 20); err != nil {
		return err
	}
	for i := 1; i <= 64; i++ {
		if _, err := w64.SettleDamage(impl.DamageEvent{
			EventID: fmt.Sprintf("g1-%d", i), AttackerID: "hero", SourceID: "blade",
			TargetID: "dummy", Amount: 100, LifeBefore: 1_000_000, Sequence: i,
		}); err != nil {
			return err
		}
	}
	steps := w64.StepTraceCount()
	naive64 := verify.NewNaiveBaseline(cfgA)
	_ = naive64.RegisterActor("hero", 1_000_000)
	naive64.RegisterSource("blade", 20)
	for i := 1; i <= 64; i++ {
		_, _ = naive64.SettleBuggy(impl.DamageEvent{
			EventID: fmt.Sprintf("n-%d", i), AttackerID: "hero", SourceID: "blade",
			TargetID: "dummy", Amount: 100, LifeBefore: 1_000_000, Sequence: i,
		})
	}
	report.Goal1 = goal1Report{
		Events: 64, RuntimePhaseSteps: steps, Budget: 128,
		StepsPerEvent: float64(steps) / 64.0, NaiveRescanSteps: naive64.ScanSteps,
		Pass: steps <= 128,
	}

	mismatches := scA.RealOracleMismatch + scB.RealOracleMismatch
	naiveDivergent := scA.NaiveDivergentRows + scB.NaiveDivergentRows
	report.Goal2 = goal2Report{
		RealOracleMismatches: mismatches,
		DeviationPoints:      mismatches,
		DroppedExact:         mismatches == 0,
		Pass:                 mismatches == 0,
	}
	report.Passed = report.Goal1.Pass && report.Goal2.Pass &&
		naiveDivergent > 0 && len(report.NaiveDefectClasses) >= 5

	tracePath := filepath.Join(outDir, "repro-trace.jsonl")
	tf, err := os.Create(tracePath)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(tf)
	for _, row := range append(append([]verify.TraceRow{}, rowsA...), rowsB...) {
		if err := enc.Encode(row); err != nil {
			tf.Close()
			return err
		}
	}
	if err := tf.Close(); err != nil {
		return err
	}

	repBytes, _ := json.MarshalIndent(report, "", "  ")
	repPath := filepath.Join(outDir, "repro-report.json")
	if err := os.WriteFile(repPath, repBytes, 0o644); err != nil {
		return err
	}

	fmt.Println("=== Lifesteal runtime reproduction trace (scenario A) ===")
	for _, row := range rowsA {
		fmt.Println(row.String())
	}
	fmt.Println()
	fmt.Printf("Goal1 steps: real=%d budget=128 (%.2f/event) | naive rescan steps=%d (quadratic)\n",
		steps, report.Goal1.StepsPerEvent, naive64.ScanSteps)
	fmt.Printf("Goal2 real-vs-oracle mismatches=%d deviation=%d points\n", mismatches, report.Goal2.DeviationPoints)
	fmt.Printf("Naive baseline divergent rows=%d defect classes=%v\n", naiveDivergent, report.NaiveDefectClasses)
	fmt.Printf("artifacts: %s , %s\n", tracePath, repPath)
	if !report.Passed {
		return fmt.Errorf("acceptance report failed")
	}
	fmt.Println("REPRO_ACCEPTANCE_PASS")
	return nil
}

func runScenario(name string, cfg impl.LifestealConfig, script []scriptedEvent) (scenarioRep, []verify.TraceRow, map[string]int, error) {
	w := impl.NewLifestealConversionWarden(cfg)
	o := verify.NewOracle(cfg)
	n := verify.NewNaiveBaseline(cfg)

	maxHealth := map[string]int{"hero": 200, "veteran": 10000, "cap": 100}
	for id, max := range maxHealth {
		if err := w.RegisterActor(id, max); err != nil {
			return scenarioRep{}, nil, nil, err
		}
		if err := o.RegisterActor(id, max); err != nil {
			return scenarioRep{}, nil, nil, err
		}
		_ = n.RegisterActor(id, max)
	}
	if err := w.SetHealth("hero", 50); err != nil {
		return scenarioRep{}, nil, nil, err
	}
	if err := o.SetHealth("hero", 50); err != nil {
		return scenarioRep{}, nil, nil, err
	}
	n.SetHealth("hero", 50)
	n.SetHealth("veteran", 9000)
	n.SetHealth("cap", 90)

	if err := w.RegisterSource("blade", 50); err != nil {
		return scenarioRep{}, nil, nil, err
	}
	if err := o.RegisterSource("blade", 50); err != nil {
		return scenarioRep{}, nil, nil, err
	}
	n.RegisterSource("blade", 50)

	if err := w.SetHealReduction("hero", 95); err != nil { // clamps to MaxReduction 90
		return scenarioRep{}, nil, nil, err
	}
	if err := o.SetHealReduction("hero", 95); err != nil {
		return scenarioRep{}, nil, nil, err
	}
	n.SetReduction("hero", 95)
	if err := w.SetTargetImmune("warden", true); err != nil {
		return scenarioRep{}, nil, nil, err
	}
	if err := o.SetTargetImmune("warden", true); err != nil {
		return scenarioRep{}, nil, nil, err
	}
	n.SetImmune("warden", true)

	rows := []verify.TraceRow{}
	classes := map[string]int{}
	seenIDs := map[string]bool{}
	rep := scenarioRep{Name: name, DefectClasses: map[string]int{}, Trace: []verify.TraceRow{}}
	ordinal := 0
	for _, step := range script {
		if step.advance > 0 {
			if _, err := w.AdvanceFrame(step.advance); err != nil {
				return rep, rows, classes, err
			}
			if _, err := o.AdvanceFrame(step.advance); err != nil {
				return rep, rows, classes, err
			}
		}
		ordinal++
		real, errW := w.SettleDamage(step.ev)
		oracle, errO := o.Settle(step.ev)
		if errW != nil || errO != nil {
			return rep, rows, classes, fmt.Errorf("event %s errors real=%v oracle=%v", step.ev.EventID, errW, errO)
		}
		naive, returnedDefect := n.SettleBuggy(step.ev)

		var tags []string
		if naive.Base != oracle.Base {
			tags = append(tags, "base-includes-shield-or-overflow")
		}
		if naive.Reduced != oracle.Reduced {
			tags = append(tags, "reduction-coefficient-floor-missing")
		}
		if naive.Applied != oracle.Applied || naive.Dropped != oracle.Dropped {
			tags = append(tags, "hit-or-window-cap-accounting")
		}
		if step.ev.TargetID == "warden" && naive.Healing != 0 {
			tags = append(tags, "immune-target-still-healed")
		}
		if seenIDs[step.ev.EventID] {
			tags = append(tags, "duplicate-reprocessed")
		}
		if h := n.Actors[step.ev.AttackerID].Health; h > maxHealth[step.ev.AttackerID] {
			tags = append(tags, "attacker-health-over-max")
		}
		if n.Carryover > 0 {
			tags = append(tags, "window-excess-carried-to-next-second")
		}
		if returnedDefect != "" {
			tags = append(tags, returnedDefect)
		}
		for _, tag := range tags {
			classes[tag]++
			rep.DefectClasses[tag]++
		}
		seenIDs[step.ev.EventID] = true

		rh, _ := w.Health(step.ev.AttackerID)
		oh, _ := o.Health(step.ev.AttackerID)
		match := real == oracle && rh == oh
		if real != oracle {
			rep.RealOracleMismatch++
		}
		if naive != oracle || n.Actors[step.ev.AttackerID].Health != oh {
			rep.NaiveDivergentRows++
		}
		row := verify.TraceRow{
			Ordinal: ordinal, EventID: step.ev.EventID, Sequence: step.ev.Sequence,
			Oracle: oracle, Real: real, Naive: naive,
			RealHealth: rh, OracleHealth: oh, Match: match,
			NaiveDefect: strings.Join(tags, ","),
		}
		rows = append(rows, row)
		rep.Trace = append(rep.Trace, row)
	}
	rep.Events = len(script)
	return rep, rows, classes, nil
}

func adversarialScript() []scriptedEvent {
	return []scriptedEvent{
		{ev: impl.DamageEvent{EventID: "a-e01", AttackerID: "hero", SourceID: "blade", TargetID: "dummy", Amount: 100, Shielded: 30, LifeBefore: 40, Sequence: 1}, note: "shield+overflow base; reduction clamp"},
		{ev: impl.DamageEvent{EventID: "a-e02", AttackerID: "hero", SourceID: "blade", TargetID: "dummy", Amount: 100, Shielded: 0, LifeBefore: 1000, Sequence: 2}, note: "reduction 95->90 floor"},
		{ev: impl.DamageEvent{EventID: "a-e03", AttackerID: "veteran", SourceID: "blade", TargetID: "dummy", Amount: 100, Shielded: 0, LifeBefore: 100000, Sequence: 3}, note: "full conversion, hit cap 50"},
		{ev: impl.DamageEvent{EventID: "a-e04", AttackerID: "veteran", SourceID: "blade", TargetID: "dummy", Amount: 100, Shielded: 20, LifeBefore: 100000, Sequence: 4}, note: "shielded base 80; window nearly full"},
		{ev: impl.DamageEvent{EventID: "a-e05", AttackerID: "veteran", SourceID: "blade", TargetID: "dummy", Amount: 100, Shielded: 0, LifeBefore: 50, Sequence: 5}, note: "overflow truncation; window exhausted"},
		{ev: impl.DamageEvent{EventID: "a-e06", AttackerID: "veteran", SourceID: "blade", TargetID: "warden", Amount: 100, LifeBefore: 100000, Sequence: 6}, note: "immune target"},
		{ev: impl.DamageEvent{EventID: "a-e03", AttackerID: "veteran", SourceID: "blade", TargetID: "dummy", Amount: 100, Shielded: 0, LifeBefore: 100000, Sequence: 3}, note: "duplicate replay of a-e03"},
		{ev: impl.DamageEvent{EventID: "a-e01", AttackerID: "hero", SourceID: "blade", TargetID: "dummy", Amount: 999, Shielded: 999, LifeBefore: 0, Sequence: 1}, note: "duplicate with mutated payload"},
		{advance: 2, ev: impl.DamageEvent{EventID: "a-e09", AttackerID: "veteran", SourceID: "blade", TargetID: "dummy", Amount: 100, LifeBefore: 100000, Sequence: 9}, note: "still window 0 after 2 frames"},
		{advance: 1, ev: impl.DamageEvent{EventID: "a-e10", AttackerID: "veteran", SourceID: "blade", TargetID: "dummy", Amount: 100, LifeBefore: 100000, Sequence: 10}, note: "rollover resets quota; no carry"},
	}
}

func ceilingScript() []scriptedEvent {
	return []scriptedEvent{
		{ev: impl.DamageEvent{EventID: "b-ceil-1", AttackerID: "cap", SourceID: "blade", TargetID: "dummy", Amount: 100, LifeBefore: 1000, Sequence: 1}, note: "health 90/100 +50 grant -> store clamps to 100"},
		{ev: impl.DamageEvent{EventID: "b-ceil-2", AttackerID: "cap", SourceID: "blade", TargetID: "dummy", Amount: 100, LifeBefore: 1000, Sequence: 2}, note: "already full -> pool stays 100"},
	}
}
