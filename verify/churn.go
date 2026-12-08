package verify

import (
	"fmt"
	"math/rand"

	impl "gsb/batch67-go-safety-net-11"
)

// ChurnReport summarizes the cross-generation / rollback audit.
type ChurnReport struct {
	Epochs             int
	Cases              int
	Mismatches         int
	StaleGeneration    int
	PinSurvivedSwap    int
	FallbackViolations int
	Rollbacks          int
	Reloads            int
	Examples           []string
	EvidenceLine       string
}

// Pass requires every cross-generation decision to match the oracle and to be
// tagged with the generation actually used, plus correct pin invalidation and
// fail-closed fallback behaviour.
func (r *ChurnReport) Pass() bool {
	return r.Epochs > 0 && r.Cases > 0 && r.Mismatches == 0 &&
		r.StaleGeneration == 0 && r.PinSurvivedSwap == 0 && r.FallbackViolations == 0 &&
		r.Rollbacks > 0
}

func (r *ChurnReport) addExample(format string, args ...any) {
	if len(r.Examples) < 20 {
		r.Examples = append(r.Examples, fmt.Sprintf(format, args...))
	}
}

// EpochRelations returns deterministic generation variants derived from the
// base world: removals revoke intermediate authorizations, additions grant
// them, so the same path flips verdict across generations.
func EpochRelations(epoch int) []impl.AspaRelation {
	relations := BaseRelations()
	switch epoch % 4 {
	case 1:
		return removeRelation(relations, 2, 3)
	case 2:
		relations = append(relations, impl.AspaRelation{
			DownstreamAS: 2, UpstreamAS: badBaseAS, ProviderAS: 1002,
		})
		return relations
	case 3:
		return removeRelation(relations, badBaseAS, suffixAS)
	default:
		return relations
	}
}

func removeRelation(relations []impl.AspaRelation, downstream, upstream uint32) []impl.AspaRelation {
	out := relations[:0]
	for _, relation := range relations {
		if relation.DownstreamAS == downstream && relation.UpstreamAS == upstream {
			continue
		}
		out = append(out, relation)
	}
	return out
}

// RunGenerationChurn drives one online gate through many publications and
// rollback cycles, auditing a deterministic battery against each generation's
// independent oracle.
func RunGenerationChurn(epochs, perEpoch int, seed int64) *ChurnReport {
	cfg := HeadlineConfig()
	gate := impl.NewAspaRouteLeakGate(cfg)
	report := &ChurnReport{Epochs: epochs}
	loadID := uint64(0)
	pinPrefix := "churn/pinned-prefix"

	load := func(relations []impl.AspaRelation) (uint64, *World) {
		loadID++
		if err := gate.LoadRelations(relations, loadID); err != nil {
			report.addExample("LoadRelations(id=%d) failed: %v", loadID, err)
		}
		return loadID, NewWorld(loadID, relations)
	}

	for epoch := 0; epoch < epochs; epoch++ {
		relations := EpochRelations(epoch)
		currentID, world := load(relations)
		// The publication must have dropped every conclusion pinned against
		// the previous generation.
		if _, ok := gate.PrefixVerdict(pinPrefix); ok {
			report.PinSurvivedSwap++
			report.addExample("pinned %s survived the epoch %d swap to gen=%d", pinPrefix, epoch, currentID)
		}

		battery := churnBattery(epoch, perEpoch, seed)
		for _, current := range battery {
			report.Cases++
			decision, checks, err := gate.EvaluatePathWithHopCount(current.Prefix, current.Path)
			spec := SpecJudge(cfg, world, false, current.Path)
			if err != nil {
				report.Mismatches++
				report.addExample("epoch %d path=%v err=%v", epoch, current.Path, err)
				continue
			}
			if decision.Accepted != spec.Accepted || decision.Reason != spec.Reason {
				report.Mismatches++
				report.addExample("epoch %d oracle mismatch path=%v real=(%v,%s,gen=%d) spec=(%v,%s)",
					epoch, current.Path, decision.Accepted, decision.Reason, decision.Generation,
					spec.Accepted, spec.Reason)
			}
			if decision.Generation != currentID {
				report.StaleGeneration++
				report.addExample("epoch %d decision generation=%d want %d path=%v",
					epoch, decision.Generation, currentID, current.Path)
			}
			if checks > cfg.MaxHops {
				report.Mismatches++
				report.addExample("epoch %d check budget %d>%d path=%v", epoch, checks, cfg.MaxHops, current.Path)
			}
		}

		// Pin a chain whose edges every epoch variant keeps, so the pin exists
		// in every epoch; the next publication/rollback must drop it.
		if _, err := gate.EvaluateCandidates(pinPrefix, [][]uint32{{prefixAAS, prefixBAS, 1}}); err != nil {
			report.Mismatches++
			report.addExample("epoch %d candidates failed: %v", epoch, err)
		}

		// Every third epoch exercises rollback: the gate restores the previous
		// generation and enters fail-closed fallback.
		if epoch%3 == 2 {
			before := gate.Generation()
			if err := gate.Rollback(); err != nil {
				report.Mismatches++
				report.addExample("epoch %d Rollback failed: %v", epoch, err)
				continue
			}
			report.Rollbacks++
			restoredGen := gate.Generation()
			if gate.InFallback() != true || restoredGen != before-1 {
				report.FallbackViolations++
				report.addExample("rollback state gen=%d fallback=%v want gen=%d fallback=true",
					restoredGen, gate.InFallback(), before-1)
			}
			fallbackDecision, err := gate.EvaluatePath("churn/fallback-probe", []uint32{1, 2, 3})
			if err != nil || fallbackDecision.Accepted || fallbackDecision.Reason != impl.ReasonFallback ||
				fallbackDecision.Generation != restoredGen {
				report.FallbackViolations++
				report.addExample("fallback probe = %+v err=%v", fallbackDecision, err)
			}
			if _, ok := gate.PrefixVerdict(pinPrefix); ok {
				report.PinSurvivedSwap++
				report.addExample("pin survived rollback at epoch %d", epoch)
			}
			// A newer publication clears fallback and restores normal judging.
			newRelations := EpochRelations(epoch + 100)
			newID, newWorld := load(newRelations)
			report.Reloads++
			if gate.InFallback() || gate.Generation() != newID {
				report.FallbackViolations++
				report.addExample("post-rollback reload state gen=%d fallback=%v want gen=%d",
					gate.Generation(), gate.InFallback(), newID)
			}
			probe := Case{Prefix: "churn/post-reload", Path: []uint32{1, 2, 3}, Kind: KindAuthorized}
			report.Cases++
			decision, _, err := gate.EvaluatePathWithHopCount(probe.Prefix, probe.Path)
			spec := SpecJudge(cfg, newWorld, false, probe.Path)
			if err != nil || decision.Accepted != spec.Accepted || decision.Reason != spec.Reason ||
				decision.Generation != newID {
				report.Mismatches++
				report.addExample("post-reload probe real=(%v,%s,gen=%d) spec=(%v,%s) err=%v",
					decision.Accepted, decision.Reason, decision.Generation, spec.Accepted, spec.Reason, err)
			}
		}
	}

	report.EvidenceLine = fmt.Sprintf(
		"generation_churn epochs=%d cases=%d mismatches=%d stale_generation=%d pin_survived_swap=%d "+
			"fallback_violations=%d rollbacks=%d reloads=%d pass=%v",
		report.Epochs, report.Cases, report.Mismatches, report.StaleGeneration,
		report.PinSurvivedSwap, report.FallbackViolations, report.Rollbacks, report.Reloads, report.Pass())
	return report
}

// churnBattery combines fixed narrative paths with a seeded sample of the
// generated corpora so every epoch sees both structured and random routes.
func churnBattery(epoch, perEpoch int, seed int64) []Case {
	rng := rand.New(rand.NewSource(seed + int64(epoch)*7919))
	battery := []Case{
		{Prefix: "churn/fixed-chain", Path: []uint32{1, 2, 3}, Kind: KindAuthorized},
		{Prefix: "churn/narrative", Path: []uint32{1, 2, badBaseAS, suffixAS, suffixAS + 1}, Kind: KindMiddleLeak},
		{Prefix: "churn/loop", Path: []uint32{1, 2, 1}, Kind: KindLoop},
		{Prefix: "churn/limit", Path: makeLongLimitPath(), Kind: KindHopLimit},
	}
	sample := GenerateAdversarial(perEpoch, seed+int64(epoch)*104729)
	battery = append(battery, sample...)
	for i := 0; i < perEpoch/4; i++ {
		path := []uint32{1 + uint32(rng.Intn(15)), 1 + uint32(rng.Intn(15))}
		battery = append(battery, Case{
			Prefix: fmt.Sprintf("churn/random-%d-%d", epoch, i),
			Path:   path,
			Kind:   KindUnknown,
		})
	}
	return battery
}

func makeLongLimitPath() []uint32 {
	path := make([]uint32, HeadlineMaxHops+3)
	for i := range path {
		path[i] = longBaseAS + uint32(i)
	}
	return path
}
