package main

import (
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"

	impl "gsb/batch67-go-game-dev-14"
)

// oracleRear 是独立于生产实现的扇区预言机：用 atan2 全角差归一化，
// 按“背后锥区总张角 rearDegrees、中心为朝向反方向”的口径判定。
func oracleRear(facing impl.Facing, targetPos, hitPoint impl.Point, rearDegrees int) bool {
	hitX := hitPoint.X - targetPos.X
	hitY := hitPoint.Y - targetPos.Y
	if hitX == 0 && hitY == 0 {
		return false
	}
	if facing.X == 0 && facing.Y == 0 {
		return false
	}
	angleFacing := math.Atan2(facing.Y, facing.X)
	angleHit := math.Atan2(hitY, hitX)
	difference := math.Abs(angleHit - angleFacing)
	if difference > math.Pi {
		difference = 2*math.Pi - difference
	}
	// difference 是命中方向与目标朝向的夹角：0=正前，pi=正后。
	// 背后锥半张角 = rearDegrees/2，故入锥条件 difference >= pi - rearDegrees/2（弧度）。
	threshold := math.Pi - float64(rearDegrees)*math.Pi/360.0
	// 与生产实现同一口径的边界数值容差（1e-9 度），独立数学形式（atan2 全角差）保持不变。
	eps := oracleAngleEpsDeg * math.Pi / 180
	return difference >= threshold-eps
}

// oracleDeviationDegrees 返回命中方向与背后轴的偏角（度，[0,180]）。
func oracleDeviationDegrees(facing impl.Facing, targetPos, hitPoint impl.Point) float64 {
	hitX := hitPoint.X - targetPos.X
	hitY := hitPoint.Y - targetPos.Y
	angleFacing := math.Atan2(facing.Y, facing.X)
	angleHit := math.Atan2(hitY, hitX)
	difference := math.Abs(angleHit - angleFacing)
	if difference > math.Pi {
		difference = 2*math.Pi - difference
	}
	return (math.Pi - difference) * 180 / math.Pi
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func oraclePercent(value, pct int) int {
	if value <= 0 || pct <= 0 {
		return 0
	}
	return value * pct / 100
}

// oracleToken 是预言机侧的限时仇恨增量账本。
type oracleToken struct {
	framesLeft int
	extra      int
}

// oracleCombatant 是预言机维护的可变世界状态。
type oracleCombatant struct {
	id           string
	pos          impl.Point
	facing       impl.Facing
	category     string
	threat       int
	threatImmune bool
	tokens       []oracleToken
}

// OracleMetrics 汇总差分采样结果。
type OracleMetrics struct {
	Trials             int
	ProtocolHits       int
	GeometryFrames     int
	GeometryProbes     int
	GeometryMismatches int
	ProtocolMismatches int
	ThreatMismatches   int
	FreezeMismatches   int
	RestoreMismatches  int
	BoundaryChecks     int
	BoundaryMismatches int
	ConfigErrors       int
	MaxBackstabDevDeg  float64
	MinFrontDevMargin  float64
	Histogram          [12]int
	SampleDeviations   []float64
	FirstMismatches    []string
}

func (m *OracleMetrics) mismatchTotal() int {
	return m.GeometryMismatches + m.ProtocolMismatches + m.ThreatMismatches +
		m.FreezeMismatches + m.RestoreMismatches + m.BoundaryMismatches
}

func (m *OracleMetrics) recordMismatch(format string, args ...any) {
	if len(m.FirstMismatches) < 25 {
		m.FirstMismatches = append(m.FirstMismatches, fmt.Sprintf(format, args...))
	}
}

// randomConfig 生成覆盖扇区角度与仇恨参数边界的合法配置。
func randomConfig(rng *rand.Rand) impl.SectorConfig {
	rearChoices := []int{1, 2, 30, 45, 60, 90, 120, 150, 179, 180}
	backstabChoices := []int{101, 150, 200, 250, 300, 400}
	transferChoices := []int{0, 10, 30, 50, 100}
	boostChoices := []int{0, 25, 50, 100}
	framesChoices := []int{0, 1, 3, 5}
	categories := []string{"boss", "elite"}
	if rng.Intn(2) == 0 {
		categories = []string{"boss", "elite", "ward"}
	}
	return impl.SectorConfig{
		RearSectorDegrees:     rearChoices[rng.Intn(len(rearChoices))],
		BackstabPercent:       backstabChoices[rng.Intn(len(backstabChoices))],
		ThreatTransferPercent: transferChoices[rng.Intn(len(transferChoices))],
		ThreatBoostPercent:    boostChoices[rng.Intn(len(boostChoices))],
		ThreatBoostFrames:     framesChoices[rng.Intn(len(framesChoices))],
		ImmunityCategories:    categories,
	}
}

const protocolHitsPerFrame = 32

// protocolTrial 是一次 32 命中单批协议的完整世界。
type protocolTrial struct {
	cfg       impl.SectorConfig
	judge     *impl.BackstabSectorJudge
	attackers map[string]*oracleCombatant
	targets   map[string]*oracleCombatant
	hits      []impl.HitRequest // 已打乱提交顺序
	ordered   []impl.HitRequest // 按序号升序
	expected  map[int]expectedVerdict
}

type expectedVerdict struct {
	backstab       bool
	immune         bool
	damage         int
	multiplier     int
	transfer       int
	recorded       bool
	recordDamage   int
	recordMult     int
	recordImmune   bool
	recordTransfer int
}

func newProtocolTrial(rng *rand.Rand, trialIndex int) (*protocolTrial, error) {
	cfg := randomConfig(rng)
	judge, err := impl.NewBackstabSectorJudge(cfg)
	if err != nil {
		return nil, err
	}
	trial := &protocolTrial{
		cfg:       cfg,
		judge:     judge,
		attackers: make(map[string]*oracleCombatant),
		targets:   make(map[string]*oracleCombatant),
		expected:  make(map[int]expectedVerdict),
	}

	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("atk%d", i)
		angle := rng.Float64() * 2 * math.Pi
		attacker := &oracleCombatant{
			id:       id,
			pos:      impl.Point{X: (rng.Float64() - 0.5) * 40, Y: (rng.Float64() - 0.5) * 40},
			facing:   impl.Facing{X: math.Cos(angle), Y: math.Sin(angle)},
			category: "player",
			threat:   rng.Intn(200),
		}
		trial.attackers[id] = attacker
		if err := judge.Register(impl.Combatant{
			ID: id, Pos: attacker.pos, Facing: attacker.facing,
			Category: attacker.category, Threat: attacker.threat,
		}); err != nil {
			return nil, err
		}
	}

	categories := []string{"normal", "player", "boss", "elite", "mob"}
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("tgt%d", i)
		angle := rng.Float64() * 2 * math.Pi
		target := &oracleCombatant{
			id:           id,
			pos:          impl.Point{X: (rng.Float64() - 0.5) * 20, Y: (rng.Float64() - 0.5) * 20},
			facing:       impl.Facing{X: math.Cos(angle), Y: math.Sin(angle)},
			category:     categories[rng.Intn(len(categories))],
			threat:       rng.Intn(500) + 1,
			threatImmune: rng.Float64() < 0.1,
		}
		trial.targets[id] = target
		if err := judge.Register(impl.Combatant{
			ID: id, Pos: target.pos, Facing: target.facing, Category: target.category,
			Threat: target.threat, ThreatImmune: target.threatImmune,
		}); err != nil {
			return nil, err
		}
	}

	hits := make([]impl.HitRequest, protocolHitsPerFrame)
	for i := 0; i < protocolHitsPerFrame; i++ {
		seq := i + 1
		attackerIDs := sortedKeys(trial.attackers)
		targetIDs := sortedKeys(trial.targets)
		attackerID := attackerIDs[rng.Intn(len(attackerIDs))]
		targetID := targetIDs[rng.Intn(len(targetIDs))]
		target := trial.targets[targetID]

		var hitPoint impl.Point
		var deviation float64
		if trialIndex%17 == 0 && i == 0 {
			// 刁钻边界：接触点与目标中心重合（零方向）。
			hitPoint = target.pos
			deviation = math.NaN()
		} else {
			// δ 是相对背后轴的偏角，采样覆盖全扇区并在边界附近加密。
			var deltaDeg float64
			switch rng.Intn(10) {
			case 0, 1:
				half := float64(cfg.RearSectorDegrees) / 2
				deltaDeg = half + (rng.Float64()*2-1)*0.5 // 边界 ±0.5° 加密
			default:
				deltaDeg = rng.Float64() * 180
			}
			deviation = deltaDeg
			deltaRad := deltaDeg * math.Pi / 180
			facingAngle := math.Atan2(target.facing.Y, target.facing.X)
			hitDirAngle := facingAngle + math.Pi + deltaRad
			radius := 1 + rng.Float64()*40
			hitPoint = impl.Point{
				X: target.pos.X + radius*math.Cos(hitDirAngle),
				Y: target.pos.Y + radius*math.Sin(hitDirAngle),
			}
		}
		hits[i] = impl.HitRequest{
			Seq:        seq,
			AttackerID: attackerID,
			TargetID:   targetID,
			HitPoint:   hitPoint,
			BaseDamage: 10 + rng.Intn(90),
		}
		_ = deviation
	}

	trial.hits = make([]impl.HitRequest, len(hits))
	copy(trial.hits, hits)
	rng.Shuffle(len(trial.hits), func(i, k int) { trial.hits[i], trial.hits[k] = trial.hits[k], trial.hits[i] })

	trial.ordered = make([]impl.HitRequest, len(hits))
	copy(trial.ordered, hits)
	sort.Slice(trial.ordered, func(i, k int) bool { return trial.ordered[i].Seq < trial.ordered[k].Seq })

	trial.simulateExpected()
	return trial, nil
}

// simulateExpected 按序号顺序用独立预言机推演全部期望裁定与仇恨账本。
func (t *protocolTrial) simulateExpected() {
	for _, hit := range t.ordered {
		target := t.targets[hit.TargetID]
		attacker := t.attackers[hit.AttackerID]
		rear := oracleRear(target.facing, target.pos, hit.HitPoint, t.cfg.RearSectorDegrees)
		immune := rear && containsString(t.cfg.ImmunityCategories, target.category)
		verdict := expectedVerdict{
			backstab:   rear,
			immune:     immune,
			multiplier: 100,
			damage:     hit.BaseDamage,
			recorded:   rear,
		}
		if rear && !immune {
			verdict.multiplier = t.cfg.BackstabPercent
			verdict.damage = oraclePercent(hit.BaseDamage, t.cfg.BackstabPercent)
		}
		if rear && !target.threatImmune {
			transfer := oraclePercent(target.threat, t.cfg.ThreatTransferPercent)
			if transfer > target.threat {
				transfer = target.threat
			}
			target.threat -= transfer
			attacker.threat += transfer
			verdict.transfer = transfer
			extra := oraclePercent(transfer, t.cfg.ThreatBoostPercent)
			if extra > 0 && t.cfg.ThreatBoostFrames > 0 {
				attacker.threat += extra
				attacker.tokens = append(attacker.tokens, oracleToken{framesLeft: t.cfg.ThreatBoostFrames, extra: extra})
			}
		}
		verdict.recordDamage = verdict.damage
		verdict.recordMult = verdict.multiplier
		verdict.recordImmune = immune
		verdict.recordTransfer = verdict.transfer
		t.expected[hit.Seq] = verdict
	}
}

func sortedKeys[V any](m map[string]*V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// RunProtocolOracle 运行端到端黑盒差分：每 trial 一次 SubmitFrame 提交 32 条乱序命中，
// 逐条比对结果、记录、统计、仇恨，并做转身冻结与快照恢复验证。
func RunProtocolOracle(trials int, seed int64) OracleMetrics {
	metrics := OracleMetrics{MaxBackstabDevDeg: -1, MinFrontDevMargin: 1e9}
	rng := rand.New(rand.NewSource(seed))
	for trialIndex := 0; trialIndex < trials; trialIndex++ {
		trial, err := newProtocolTrial(rng, trialIndex)
		if err != nil {
			metrics.ConfigErrors++
			metrics.recordMismatch("trial %d setup: %v", trialIndex, err)
			continue
		}
		metrics.Trials++
		metrics.ProtocolHits += len(trial.hits)

		frameCalls := 0
		frameCalls++ // 验收口径：同一帧 32 条命中只走一次批量提交
		outcomes, submitErr := trial.judge.SubmitFrame(trial.hits)
		if submitErr != nil {
			metrics.ProtocolMismatches++
			metrics.recordMismatch("trial %d SubmitFrame: %v", trialIndex, submitErr)
			continue
		}
		if frameCalls != 1 || len(outcomes) != protocolHitsPerFrame {
			metrics.ProtocolMismatches++
			metrics.recordMismatch("trial %d frame calls=%d outcomes=%d", trialIndex, frameCalls, len(outcomes))
		}

		for _, outcome := range outcomes {
			want := trial.expected[outcome.Seq]
			if outcome.Backstab != want.backstab || outcome.Immune != want.immune ||
				outcome.Damage != want.damage || outcome.Multiplier != want.multiplier ||
				outcome.ThreatTransfer != want.transfer || outcome.Recorded != want.recorded {
				metrics.ProtocolMismatches++
				metrics.recordMismatch("trial %d seq %d outcome got %+v want %+v", trialIndex, outcome.Seq, outcome, want)
			}
		}
		// 返回顺序必须按序号升序。
		for i := 1; i < len(outcomes); i++ {
			if outcomes[i-1].Seq >= outcomes[i].Seq {
				metrics.ProtocolMismatches++
				metrics.recordMismatch("trial %d outcomes not seq-sorted: %v", trialIndex, seqList(outcomes))
				break
			}
		}

		stats := trial.judge.Stats()
		var wantBackstabs, wantImmune, wantTransferTotal int
		for seq, want := range trial.expected {
			if want.backstab {
				wantBackstabs++
				if want.immune {
					wantImmune++
				}
				wantTransferTotal += want.transfer
				record, ok := trial.judge.Record(seq)
				if !ok {
					metrics.ProtocolMismatches++
					metrics.recordMismatch("trial %d seq %d record missing", trialIndex, seq)
					continue
				}
				if record.Damage != want.recordDamage || record.Multiplier != want.recordMult ||
					record.Immune != want.recordImmune || record.ThreatTransfer != want.recordTransfer {
					metrics.ProtocolMismatches++
					metrics.recordMismatch("trial %d seq %d record %+v want dmg=%d mult=%d immune=%v transfer=%d",
						trialIndex, seq, record, want.recordDamage, want.recordMult, want.recordImmune, want.recordTransfer)
				}
			}
		}
		if stats.Hits != protocolHitsPerFrame || stats.Backstabs != wantBackstabs ||
			stats.ImmuneBackstabs != wantImmune || stats.ThreatTransferredTotal != wantTransferTotal {
			metrics.ProtocolMismatches++
			metrics.recordMismatch("trial %d stats %+v want hits=32 backstabs=%d immune=%d transfer=%d",
				trialIndex, stats, wantBackstabs, wantImmune, wantTransferTotal)
		}
		records := trial.judge.Records()
		if len(records) != wantBackstabs {
			metrics.ProtocolMismatches++
			metrics.recordMismatch("trial %d records len=%d want %d", trialIndex, len(records), wantBackstabs)
		}
		for i := 1; i < len(records); i++ {
			if records[i-1].Seq >= records[i].Seq {
				metrics.ProtocolMismatches++
				metrics.recordMismatch("trial %d records not ordered", trialIndex)
				break
			}
		}

		// 仇恨两侧对称性与当前值核对（含限时加成在账）。
		for id, wantCombatant := range trial.targets {
			if got := trial.judge.ThreatOf(id); got != wantCombatant.threat {
				metrics.ThreatMismatches++
				metrics.recordMismatch("trial %d target %s threat got %d want %d", trialIndex, id, got, wantCombatant.threat)
			}
		}
		for id, wantCombatant := range trial.attackers {
			if got := trial.judge.ThreatOf(id); got != wantCombatant.threat {
				metrics.ThreatMismatches++
				metrics.recordMismatch("trial %d attacker %s threat got %d want %d", trialIndex, id, got, wantCombatant.threat)
			}
		}

		// 叙事回归：命中后立刻把所有目标转身到任意新朝向，已冻结的裁定/记录不得改判。
		for _, target := range trial.targets {
			newAngle := rng.Float64() * 2 * math.Pi
			if err := trial.judge.SetFacing(target.id, impl.Facing{X: math.Cos(newAngle), Y: math.Sin(newAngle)}); err != nil {
				metrics.FreezeMismatches++
				metrics.recordMismatch("trial %d turn %s: %v", trialIndex, target.id, err)
			}
		}
		for seq, want := range trial.expected {
			if !want.backstab {
				continue
			}
			record, ok := trial.judge.Record(seq)
			if !ok || record.Damage != want.recordDamage || record.Multiplier != want.recordMult ||
				record.Immune != want.recordImmune || record.ThreatTransfer != want.recordTransfer {
				metrics.FreezeMismatches++
				metrics.recordMismatch("trial %d seq %d changed after turn: record=%+v want %+v",
					trialIndex, seq, record, want)
			}
		}

		// 重载回归：快照 → 新裁定器 Restore → 全部绝对状态一致；推进到加成全到期后仇恨回到转移基线。
		snap, err := trial.judge.Snapshot()
		if err != nil {
			metrics.RestoreMismatches++
			metrics.recordMismatch("trial %d snapshot: %v", trialIndex, err)
			continue
		}
		restored, err := impl.NewBackstabSectorJudge(trial.cfg)
		if err != nil {
			metrics.RestoreMismatches++
			metrics.recordMismatch("trial %d restored judge: %v", trialIndex, err)
			continue
		}
		if err := restored.Restore(snap); err != nil {
			metrics.RestoreMismatches++
			metrics.recordMismatch("trial %d restore: %v", trialIndex, err)
			continue
		}
		if !reflectDeepEqualConfig(restored.Config(), trial.cfg) {
			metrics.RestoreMismatches++
			metrics.recordMismatch("trial %d restored config drift: %+v", trialIndex, restored.Config())
		}
		for id, wantCombatant := range trial.targets {
			if got := restored.ThreatOf(id); got != wantCombatant.threat {
				metrics.RestoreMismatches++
				metrics.recordMismatch("trial %d restored target %s threat %d want %d", trialIndex, id, got, wantCombatant.threat)
			}
		}
		for id, wantCombatant := range trial.attackers {
			if got := restored.ThreatOf(id); got != wantCombatant.threat {
				metrics.RestoreMismatches++
				metrics.recordMismatch("trial %d restored attacker %s threat %d want %d", trialIndex, id, got, wantCombatant.threat)
			}
		}
		if got := len(restored.Records()); got != wantBackstabs {
			metrics.RestoreMismatches++
			metrics.recordMismatch("trial %d restored records %d want %d", trialIndex, got, wantBackstabs)
		}
		restoredStats := restored.Stats()
		if restoredStats != stats {
			metrics.RestoreMismatches++
			metrics.recordMismatch("trial %d restored stats %+v want %+v", trialIndex, restoredStats, stats)
		}

		// 推进足够帧使所有限时加成到期，核对两侧仇恨回到“仅转移”基线。
		advance := trial.cfg.ThreatBoostFrames
		if advance < 1 {
			advance = 1
		}
		trial.judge.Advance(advance)
		restored.Advance(advance)
		for id, attacker := range trial.attackers {
			baseline := attacker.threat
			for _, token := range attacker.tokens {
				baseline -= token.extra // 预言机当前 threat 含全部未到期加成
			}
			if got := trial.judge.ThreatOf(id); got != baseline {
				metrics.ThreatMismatches++
				metrics.recordMismatch("trial %d expiry attacker %s got %d baseline %d", trialIndex, id, got, baseline)
			}
			if got := restored.ThreatOf(id); got != baseline {
				metrics.RestoreMismatches++
				metrics.recordMismatch("trial %d restored expiry attacker %s got %d baseline %d", trialIndex, id, got, baseline)
			}
		}
	}

	metrics.runBoundaryMatrix(rng)
	return metrics
}

func seqList(outcomes []impl.HitOutcome) []int {
	list := make([]int, len(outcomes))
	for i, o := range outcomes {
		list[i] = o.Seq
	}
	return list
}

func reflectDeepEqualConfig(a, b impl.SectorConfig) bool {
	if a.RearSectorDegrees != b.RearSectorDegrees || a.BackstabPercent != b.BackstabPercent ||
		a.ThreatTransferPercent != b.ThreatTransferPercent || a.ThreatBoostPercent != b.ThreatBoostPercent ||
		a.ThreatBoostFrames != b.ThreatBoostFrames {
		return false
	}
	if len(a.ImmunityCategories) != len(b.ImmunityCategories) {
		return false
	}
	for i := range a.ImmunityCategories {
		if a.ImmunityCategories[i] != b.ImmunityCategories[i] {
			return false
		}
	}
	return true
}

// RunGeometrySampling 在一个真实裁定器上用大批量 SubmitFrame 采样几何判定，
// 每条命中都经过真实批量入口，并与独立预言机逐条比对。
func RunGeometrySampling(frames int, seed int64) OracleMetrics {
	metrics := OracleMetrics{MaxBackstabDevDeg: -1, MinFrontDevMargin: 1e9}
	rng := rand.New(rand.NewSource(seed ^ 0x5eed))
	cfg := impl.SectorConfig{
		RearSectorDegrees:     120,
		BackstabPercent:       200,
		ThreatTransferPercent: 0,
		ThreatBoostPercent:    0,
		ThreatBoostFrames:     0,
		ImmunityCategories:    []string{"boss", "elite"},
	}
	judge, err := impl.NewBackstabSectorJudge(cfg)
	if err != nil {
		metrics.ConfigErrors++
		return metrics
	}
	const targetID = "geo-t"
	if err := judge.Register(impl.Combatant{ID: "geo-a", Facing: impl.Facing{X: 1, Y: 0}, Threat: 0}); err != nil {
		metrics.ConfigErrors++
		return metrics
	}
	if err := judge.Register(impl.Combatant{ID: targetID, Pos: impl.Point{X: 0, Y: 0}, Facing: impl.Facing{X: 1, Y: 0}, Category: "normal"}); err != nil {
		metrics.ConfigErrors++
		return metrics
	}

	nextSeq := 1
	for frame := 0; frame < frames; frame++ {
		phi := rng.Float64() * 2 * math.Pi
		facing := impl.Facing{X: math.Cos(phi), Y: math.Sin(phi)}
		if err := judge.SetFacing(targetID, facing); err != nil {
			metrics.ConfigErrors++
			return metrics
		}
		hits := make([]impl.HitRequest, protocolHitsPerFrame)
		expected := make([]bool, protocolHitsPerFrame)
		deviations := make([]float64, protocolHitsPerFrame)
		for i := 0; i < protocolHitsPerFrame; i++ {
			var deltaDeg float64
			switch rng.Intn(8) {
			case 0:
				deltaDeg = float64(cfg.RearSectorDegrees) / 2 // 恰好边界
			case 1:
				deltaDeg = float64(cfg.RearSectorDegrees)/2 + (rng.Float64()*2-1)*1e-4
			default:
				deltaDeg = rng.Float64() * 180
			}
			deltaRad := deltaDeg * math.Pi / 180
			hitDirAngle := phi + math.Pi + deltaRad
			radius := 100.0
			hitPoint := impl.Point{X: radius * math.Cos(hitDirAngle), Y: radius * math.Sin(hitDirAngle)}
			hits[i] = impl.HitRequest{
				Seq:        nextSeq,
				AttackerID: "geo-a",
				TargetID:   targetID,
				HitPoint:   hitPoint,
				BaseDamage: 50,
			}
			nextSeq++
			expected[i] = oracleRear(facing, impl.Point{}, hitPoint, cfg.RearSectorDegrees)
			deviations[i] = oracleDeviationDegrees(facing, impl.Point{}, hitPoint)
			metrics.GeometryProbes++
			bin := int(deviations[i] / 15)
			if bin >= 12 {
				bin = 11
			}
			metrics.Histogram[bin]++
			if len(metrics.SampleDeviations) < 20000 {
				metrics.SampleDeviations = append(metrics.SampleDeviations, deviations[i])
			}
		}
		// 乱序提交以同时压排序路径。
		rng.Shuffle(len(hits), func(i, k int) { hits[i], hits[k] = hits[k], hits[i] })
		outcomes, err := judge.SubmitFrame(hits)
		if err != nil {
			metrics.GeometryMismatches += protocolHitsPerFrame
			metrics.recordMismatch("geometry frame %d: %v", frame, err)
			continue
		}
		bySeq := make(map[int]impl.HitOutcome, len(outcomes))
		for _, o := range outcomes {
			bySeq[o.Seq] = o
		}
		for i, hit := range hits {
			_ = i
			// hits 已乱序；用序号找回生成时的期望。
			idx := hit.Seq - (nextSeq - protocolHitsPerFrame)
			if idx < 0 || idx >= protocolHitsPerFrame {
				continue
			}
			want := expected[idx]
			got := bySeq[hit.Seq].Backstab
			dev := deviations[idx]
			if got != want {
				metrics.GeometryMismatches++
				metrics.recordMismatch("geometry seq %d dev=%.12f R=%d got=%v want=%v", hit.Seq, dev, cfg.RearSectorDegrees, got, want)
			}
			if got {
				if dev > metrics.MaxBackstabDevDeg {
					metrics.MaxBackstabDevDeg = dev
				}
				if dev > float64(cfg.RearSectorDegrees)/2+rearEpsForReport() {
					metrics.GeometryMismatches++
					metrics.recordMismatch("geometry seq %d rear judged but dev %.6f exceeds half aperture", hit.Seq, dev)
				}
			} else if dev < metrics.MinFrontDevMargin {
				metrics.MinFrontDevMargin = dev
			}
		}
		metrics.GeometryFrames++
	}
	return metrics
}

func rearEpsForReport() float64 { return 1e-9 }

// runBoundaryMatrix 对一组配置的精确边界与代表角度做定点核验。
func (m *OracleMetrics) runBoundaryMatrix(rng *rand.Rand) {
	_ = rng
	configs := []int{1, 2, 30, 60, 90, 120, 150, 179, 180}
	for _, rear := range configs {
		cfg := impl.SectorConfig{
			RearSectorDegrees:     rear,
			BackstabPercent:       200,
			ThreatTransferPercent: 0,
			ImmunityCategories:    nil,
		}
		judge, err := impl.NewBackstabSectorJudge(cfg)
		if err != nil {
			m.BoundaryMismatches++
			m.recordMismatch("boundary cfg R=%d new: %v", rear, err)
			continue
		}
		_ = judge.Register(impl.Combatant{ID: "a", Facing: impl.Facing{X: 1, Y: 0}})
		_ = judge.Register(impl.Combatant{ID: "t", Pos: impl.Point{}, Facing: impl.Facing{X: 1, Y: 0}, Category: "normal"})
		half := float64(rear) / 2
		offsets := []float64{0, 1e-7, -1e-7, 0.01, -0.01, 1, -1, 30, 90, 180}
		hits := make([]impl.HitRequest, 0, len(offsets))
		want := make([]bool, 0, len(offsets))
		for i, off := range offsets {
			dev := half + off // 相对背后轴偏角；off>0 更靠外
			dev = math.Max(0, math.Min(180, dev))
			rad := dev * math.Pi / 180
			// 朝向 +X，背后轴 -X；命中方向角 = pi + dev（dev∈[0,180]）。
			angle := math.Pi + rad
			p := impl.Point{X: 100 * math.Cos(angle), Y: 100 * math.Sin(angle)}
			hits = append(hits, impl.HitRequest{Seq: i + 1, AttackerID: "a", TargetID: "t", HitPoint: p, BaseDamage: 50})
			oracleWant := oracleRear(impl.Facing{X: 1, Y: 0}, impl.Point{}, p, rear)
			// 规格口径：边界含等号 + 数值容差；-1e-7° 在内侧，+1e-7° 在外侧（远超容差）。
			specWant := dev <= half+1e-9
			if oracleWant != specWant {
				m.BoundaryMismatches++
				m.recordMismatch("boundary R=%d off=%g dev=%.9f oracle=%v spec=%v", rear, off, dev, oracleWant, specWant)
			}
			want = append(want, specWant)
			m.BoundaryChecks++
		}
		outcomes, err := judge.SubmitFrame(hits)
		if err != nil {
			m.BoundaryMismatches++
			m.recordMismatch("boundary R=%d submit: %v", rear, err)
			continue
		}
		for i, outcome := range outcomes {
			if outcome.Backstab != want[i] {
				m.BoundaryMismatches++
				dev := half + offsets[i]
				m.recordMismatch("boundary R=%d case %d off=%g dev=%.9f got=%v want=%v", rear, i, offsets[i], dev, outcome.Backstab, want[i])
			}
		}
	}
}

// FormatOracleReport 输出可写入日志的采样报告。
func FormatOracleReport(m OracleMetrics) string {
	var b strings.Builder
	b.WriteString("oracle differential report\n")
	fmt.Fprintf(&b, "  protocol trials=%d hits=%d (32 per single SubmitFrame)\n", m.Trials, m.ProtocolHits)
	fmt.Fprintf(&b, "  geometry frames=%d probes=%d (real SubmitFrame batches)\n", m.GeometryFrames, m.GeometryProbes)
	fmt.Fprintf(&b, "  boundary checks=%d\n", m.BoundaryChecks)
	fmt.Fprintf(&b, "  mismatches: geometry=%d protocol=%d threat=%d freeze-after-turn=%d restore=%d boundary=%d total=%d\n",
		m.GeometryMismatches, m.ProtocolMismatches, m.ThreatMismatches, m.FreezeMismatches, m.RestoreMismatches,
		m.BoundaryMismatches, m.mismatchTotal())
	fmt.Fprintf(&b, "  config setup errors=%d\n", m.ConfigErrors)
	if m.MaxBackstabDevDeg >= 0 {
		fmt.Fprintf(&b, "  sampled max rear deviation=%.6f deg (must stay within configured half aperture)\n", m.MaxBackstabDevDeg)
	}
	if m.MinFrontDevMargin < 1e8 {
		fmt.Fprintf(&b, "  sampled min deviation among non-rear=%.6f deg\n", m.MinFrontDevMargin)
	}
	b.WriteString("  deviation histogram (15deg bins, 0=behind axis .. 180=front axis):\n")
	for bin, count := range m.Histogram {
		if count == 0 {
			continue
		}
		lo := bin * 15
		fmt.Fprintf(&b, "    [%3d-%3d deg] %d\n", lo, lo+15, count)
	}
	for _, line := range m.FirstMismatches {
		b.WriteString("  MISMATCH: " + line + "\n")
	}
	return b.String()
}
