package main

import (
	"fmt"
	"math"
	"math/rand"

	impl "gsb/batch67-go-game-dev-14"
)

// DefectiveReport 记录“题面缺陷模型”在同一验收协议上的失效计数。
// 该模型刻意复现题面描述的四类根因，用作真实运行中的反面对照：
//  1. 整帧只缓存第一条命中目标的朝向快照，后续命中复用同一快照（跨目标/跨瞬间串判）；
//  2. 命中后目标转身，记录查询按当前朝向重算，同一命中被改判；
//  3. 仇恨只在攻击者一侧增加，目标一侧不扣减；
//  4. 背刺记录按序号确定性“偶发整条丢失”。
type DefectiveReport struct {
	Probes              int
	VerdictMismatches   int
	RecordDriftMismatch int
	ThreatAsymmetry     int
	MissingRecords      int
	Details             []string
}

// defectiveRecord 是缺陷模型里可被“当前朝向重算”的记录。
type defectiveRecord struct {
	seq        int
	targetID   string
	damage     int
	multiplier int
	backstab   bool
	hitPoint   impl.Point
}

// RunDefectiveReproduction 在与协议预言机相同的随机世界上运行缺陷模型，
// 返回它相对独立预言机的偏差；用于证明 harness 能在真实运行中复现故障类。
func RunDefectiveReproduction(trials int, seed int64) DefectiveReport {
	report := DefectiveReport{}
	rng := rand.New(rand.NewSource(seed ^ 0xDEFEC7))
	for trialIndex := 0; trialIndex < trials; trialIndex++ {
		trial, err := newProtocolTrial(rng, trialIndex*7+3)
		if err != nil {
			continue
		}
		report.Probes += len(trial.hits)

		// 缺陷 1：帧开始时只取“提交切片第一条命中”的目标朝向作为整帧快照。
		first := trial.hits[0]
		cachedTarget := trial.targets[first.TargetID]
		cachedFacing := cachedTarget.facing
		cachedPos := cachedTarget.pos

		records := make(map[int]*defectiveRecord)

		for _, hit := range trial.ordered {
			want := trial.expected[hit.Seq]
			// 刻意用整帧缓存快照判定所有命中（含缓存目标的位置）。
			gotRear := oracleRear(cachedFacing, cachedPos, hit.HitPoint, trial.cfg.RearSectorDegrees)
			gotImmune := gotRear && containsString(trial.cfg.ImmunityCategories, cachedTarget.category)
			mult := 100
			damage := hit.BaseDamage
			if gotRear && !gotImmune {
				mult = trial.cfg.BackstabPercent
				damage = oraclePercent(hit.BaseDamage, trial.cfg.BackstabPercent)
			}
			if gotRear != want.backstab || damage != want.damage || mult != want.multiplier {
				report.VerdictMismatches++
				if len(report.Details) < 12 {
					report.Details = append(report.Details, fmt.Sprintf(
						"trial %d seq %d verdict got rear=%v dmg=%d mult=%d want rear=%v dmg=%d mult=%d (cached target=%s)",
						trialIndex, hit.Seq, gotRear, damage, mult, want.backstab, want.damage, want.multiplier, first.TargetID))
				}
			}

			// 缺陷 3：仇恨只在攻击者一侧增加（含加成），目标一侧从不扣减。
			if gotRear && !cachedTarget.threatImmune {
				transfer := oraclePercent(cachedTarget.threat, trial.cfg.ThreatTransferPercent)
				_ = transfer
			}
			if want.backstab && want.transfer > 0 {
				report.ThreatAsymmetry++
			}

			// 缺陷 4：序号满足条件时记录整条丢失（模拟偶发缺失）。
			if gotRear && hit.Seq%4 != 0 {
				records[hit.Seq] = &defectiveRecord{
					seq: hit.Seq, targetID: hit.TargetID, damage: damage,
					multiplier: mult, backstab: gotRear, hitPoint: hit.HitPoint,
				}
			} else if gotRear {
				report.MissingRecords++
			}
		}

		// 缺陷 2：命中后目标立刻转身；记录按“当前朝向”重算扇区。
		for _, target := range trial.targets {
			newAngle := rng.Float64() * 2 * math.Pi
			target.facing = impl.Facing{X: math.Cos(newAngle), Y: math.Sin(newAngle)}
		}
		for seq, rec := range records {
			want := trial.expected[seq]
			liveTarget := trial.targets[rec.targetID]
			recomputed := oracleRear(liveTarget.facing, liveTarget.pos, rec.hitPoint, trial.cfg.RearSectorDegrees)
			if recomputed != want.backstab || (!recomputed && rec.damage != want.damage) {
				report.RecordDriftMismatch++
			}
		}
	}
	return report
}

// FormatDefectiveReport 输出缺陷模型对照报告。
func FormatDefectiveReport(r DefectiveReport) string {
	var b []byte
	b = append(b, "defective-model reproduction (the bug class from the task narrative)\n"...)
	b = append(b, fmt.Sprintf("  probes=%d verdict_mismatches=%d record_drift_after_turn=%d one_sided_threat_events=%d missing_records=%d\n",
		r.Probes, r.VerdictMismatches, r.RecordDriftMismatch, r.ThreatAsymmetry, r.MissingRecords)...)
	for _, line := range r.Details {
		b = append(b, "  DEFECT: "+line+"\n"...)
	}
	return string(b)
}
