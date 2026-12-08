package verify

import (
	"fmt"
	"strings"

	impl "gsb/batch67-go-safety-net-11"
)

// HeadlineReport is the result of the 100k adversarial differential audit.
type HeadlineReport struct {
	AdversarialTotal      int
	FalseAccepts          int
	LeakCases             int
	LeakRejected          int
	OracleMismatches      int
	CheckBudgetViolations int
	SkippedHopChecks      int
	DefectiveFalseAccepts int
	ControlTotal          int
	ControlMismatches     int
	Evaluations           int
	Examples              []string
	EvidenceLine          string
}

// Pass reports whether every target-one threshold is met.
func (r *HeadlineReport) Pass() bool {
	return r.AdversarialTotal == HeadlineAdversarial &&
		r.FalseAccepts == 0 &&
		r.LeakCases > 0 && r.LeakCases == r.LeakRejected &&
		r.OracleMismatches == 0 &&
		r.CheckBudgetViolations == 0 &&
		r.SkippedHopChecks == 0 &&
		r.ControlMismatches == 0 &&
		r.DefectiveFalseAccepts >= HeadlineAdversarial*9/10
}

func (r *HeadlineReport) addExample(format string, args ...any) {
	if len(r.Examples) < 20 {
		r.Examples = append(r.Examples, fmt.Sprintf(format, args...))
	}
}

// RunHeadlineAudit drives exactly adversarialN adversarial paths through the
// real gate and the independent oracle, then audits the control corpus and the
// defective reproduction model.
func RunHeadlineAudit(adversarialN int, seed int64) *HeadlineReport {
	cfg := HeadlineConfig()
	gate := impl.NewAspaRouteLeakGate(cfg)
	relations := BaseRelations()
	world := NewWorld(1, relations)
	if err := gate.LoadRelations(relations, 1); err != nil {
		panic(fmt.Sprintf("headline load failed: %v", err))
	}
	defective := NewDefectiveGate()
	defective.Load(world, 1)

	report := &HeadlineReport{}
	for _, current := range GenerateAdversarial(adversarialN, seed) {
		report.AdversarialTotal++
		decision, checks, err := gate.EvaluatePathWithHopCount(current.Prefix, current.Path)
		spec := SpecJudge(cfg, world, false, current.Path)
		if err != nil {
			report.OracleMismatches++
			report.addExample("error on %s: %v", current.Note, err)
			continue
		}
		if checks > cfg.MaxHops {
			report.CheckBudgetViolations++
			report.addExample("checks=%d > MaxHops=%d path=%v", checks, cfg.MaxHops, current.Path)
		}
		switch decision.Reason {
		case impl.ReasonLoop, impl.ReasonHopLimit, impl.ReasonFallback:
			// structural prunes perform zero hop comparisons by design
		default:
			if len(current.Path) > 0 && checks != len(decision.Path)-1 {
				report.SkippedHopChecks++
				report.addExample("checks=%d but hops=%d reason=%s path=%v",
					checks, len(decision.Path)-1, decision.Reason, current.Path)
			}
		}
		if decision.Accepted != spec.Accepted || decision.Reason != spec.Reason {
			report.OracleMismatches++
			report.addExample("oracle mismatch kind=%d path=%v real=(accept=%v reason=%s) spec=(accept=%v reason=%s)",
				current.Kind, current.Path, decision.Accepted, decision.Reason, spec.Accepted, spec.Reason)
		}
		if spec.Reason == impl.ReasonLeak {
			report.LeakCases++
			if !decision.Accepted && decision.Reason == impl.ReasonLeak {
				report.LeakRejected++
			} else {
				report.addExample("leak not rejected as leak: path=%v decision=%+v", current.Path, decision)
			}
		}
		if decision.Accepted {
			report.FalseAccepts++
			report.addExample("FALSE ACCEPT kind=%d path=%v reason=%s", current.Kind, current.Path, decision.Reason)
		}
		if bugAccepted, _ := defective.Evaluate(current.Prefix, current.Path); bugAccepted {
			report.DefectiveFalseAccepts++
		}
	}

	for _, current := range GenerateControls(seed) {
		report.ControlTotal++
		decision, checks, err := gate.EvaluatePathWithHopCount(current.Prefix, current.Path)
		spec := SpecJudge(cfg, world, false, current.Path)
		if err != nil || decision.Accepted != spec.Accepted || decision.Reason != spec.Reason {
			report.ControlMismatches++
			report.addExample("control mismatch kind=%d path=%v err=%v real=(%v,%s) spec=(%v,%s)",
				current.Kind, current.Path, err, decision.Accepted, decision.Reason, spec.Accepted, spec.Reason)
		}
		if checks > cfg.MaxHops {
			report.CheckBudgetViolations++
		}
	}

	stats := gate.Stats()
	report.Evaluations = stats.Evaluations
	report.EvidenceLine = fmt.Sprintf(
		"headline adversarial=%d false_accept=%d leak_cases=%d leak_rejected=%d oracle_mismatch=%d "+
			"check_budget_violation=%d skipped_hop_checks=%d defective_false_accept=%d control=%d control_mismatch=%d evaluations=%d",
		report.AdversarialTotal, report.FalseAccepts, report.LeakCases, report.LeakRejected,
		report.OracleMismatches, report.CheckBudgetViolations, report.SkippedHopChecks,
		report.DefectiveFalseAccepts, report.ControlTotal, report.ControlMismatches, report.Evaluations)
	return report
}

// FormatExamples renders up to a few recorded mismatch examples.
func (r *HeadlineReport) FormatExamples() string {
	if len(r.Examples) == 0 {
		return "(no examples)"
	}
	return strings.Join(r.Examples, "\n  ")
}
