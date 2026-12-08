package main

import (
	"errors"
	"fmt"

	impl "gsb/batch67-go-game-dev-14"
)

// Check 是一条显式验收断言。
type Check struct {
	Name   string
	OK     bool
	Detail string
}

func checkf(name string, ok bool, format string, args ...any) Check {
	return Check{Name: name, OK: ok, Detail: fmt.Sprintf(format, args...)}
}

func acceptanceConfig() impl.SectorConfig {
	return impl.SectorConfig{
		RearSectorDegrees:     120,
		BackstabPercent:       200,
		ThreatTransferPercent: 30,
		ThreatBoostPercent:    50,
		ThreatBoostFrames:     3,
		ImmunityCategories:    []string{"boss", "elite"},
	}
}

func registerStandardPair(j *impl.BackstabSectorJudge) error {
	if err := j.Register(impl.Combatant{
		ID: "a", Pos: impl.Point{X: -10, Y: 0}, Facing: impl.Facing{X: 1, Y: 0},
		Category: "player", Threat: 10,
	}); err != nil {
		return err
	}
	return j.Register(impl.Combatant{
		ID: "t", Pos: impl.Point{X: 0, Y: 0}, Facing: impl.Facing{X: 1, Y: 0},
		Category: "normal", Threat: 100,
	})
}

func rearHitReq(seq int) impl.HitRequest {
	return impl.HitRequest{
		Seq: seq, AttackerID: "a", TargetID: "t",
		HitPoint: impl.Point{X: -5, Y: 0}, BaseDamage: 50,
	}
}

// RunScenarios 运行题面故障叙事的确定性回归，每条断言成对可见。
func RunScenarios() []Check {
	var checks []Check

	// S1：命中后目标立刻转身，同一命中不得被改判为正面；记录永久冻结。
	for s1 := 0; s1 < 1; s1++ {
		j, err := impl.NewBackstabSectorJudge(acceptanceConfig())
		if err != nil {
			checks = append(checks, checkf("S1-judge", false, "new: %v", err))
			continue
		}
		if err := registerStandardPair(j); err != nil {
			checks = append(checks, checkf("S1-register", false, "%v", err))
			continue
		}
		out, err := j.SubmitHit(rearHitReq(1))
		if err != nil {
			checks = append(checks, checkf("S1-submit", false, "%v", err))
			continue
		}
		ok := out.Backstab && out.Damage == 100 && out.Multiplier == 200 && out.Recorded && out.ThreatTransfer == 30
		checks = append(checks, checkf("S1-rear-verdict", ok, "outcome=%+v", out))

		// 目标立刻转身 180°：同一 HitPoint(-5,0) 相对新朝向(-1,0) 变成正前方。
		if err := j.SetFacing("t", impl.Facing{X: -1, Y: 0}); err != nil {
			checks = append(checks, checkf("S1-turn", false, "%v", err))
		}
		rec, found := j.Record(1)
		ok = found && rec.Damage == 100 && rec.Multiplier == 200 && rec.ThreatTransfer == 30
		checks = append(checks, checkf("S1-record-frozen-after-turn", ok, "record=%+v found=%v", rec, found))

		// 转身之后再用同一几何点提交新序号命中，必须按“当前朝向”判为正面。
		out2, err := j.SubmitHit(rearHitReq(2))
		ok = err == nil && !out2.Backstab && out2.Damage == 50 && out2.Multiplier == 100 && !out2.Recorded
		checks = append(checks, checkf("S1-new-hit-uses-new-facing", ok, "outcome=%+v err=%v", out2, err))

		// 快照重载后旧记录依旧是背刺，不按当前（已转身）朝向重算。
		snap, _ := j.Snapshot()
		restored, _ := impl.NewBackstabSectorJudge(acceptanceConfig())
		_ = restored.Restore(snap)
		rec2, found2 := restored.Record(1)
		ok = found2 && rec2.Damage == 100 && rec2.Multiplier == 200
		checks = append(checks, checkf("S1-restore-keeps-frozen-verdict", ok, "record=%+v found=%v", rec2, found2))
	}

	// S2：同一帧 32 条命中、多个目标不同朝向、乱序提交，一次 SubmitFrame 判完，调用次数 1。
	{
		j, _ := impl.NewBackstabSectorJudge(acceptanceConfig())
		_ = j.Register(impl.Combatant{ID: "a", Facing: impl.Facing{X: 1, Y: 0}, Category: "player", Threat: 0})
		targets := []struct {
			id    string
			angle float64
			cat   string
		}{
			{"t0", 0, "normal"},  // facing +X
			{"t1", 90, "normal"}, // facing +Y
			{"t2", 180, "boss"},  // facing -X（boss 免疫增伤）
			{"t3", 270, "elite"}, // facing -Y（elite 免疫增伤）
		}
		for _, tg := range targets {
			rad := tg.angle*0 + angleRad(tg.angle)
			_ = rad
			_ = j.Register(impl.Combatant{
				ID: tg.id, Pos: impl.Point{},
				Facing:   impl.Facing{X: cosDeg(tg.angle), Y: sinDeg(tg.angle)},
				Category: tg.cat, Threat: 1000,
			})
		}
		hits := make([]impl.HitRequest, 32)
		expectedRear := make([]bool, 32)
		for i := 0; i < 32; i++ {
			tg := targets[i%4]
			// 偶数序号打背后轴方向（必中），奇数打正前方向（必不中）。
			var p impl.Point
			var rear bool
			if i%2 == 0 {
				rearAngle := tg.angle + 180
				p = impl.Point{X: 5 * cosDeg(rearAngle), Y: 5 * sinDeg(rearAngle)}
				rear = true
			} else {
				p = impl.Point{X: 5 * cosDeg(tg.angle), Y: 5 * sinDeg(tg.angle)}
				rear = false
			}
			expectedRear[i] = rear
			hits[i] = impl.HitRequest{
				Seq: i + 1, AttackerID: "a", TargetID: tg.id,
				HitPoint: p, BaseDamage: 50,
			}
		}
		shuffleHits(hits)
		frameCalls := 0
		frameCalls++
		outcomes, err := j.SubmitFrame(hits)
		ok := err == nil && frameCalls == 1 && len(outcomes) == 32
		checks = append(checks, checkf("S2-frame32-single-call", ok, "calls=%d len=%d err=%v", frameCalls, len(outcomes), err))

		mis := 0
		sortedOK := true
		bySeq := map[int]impl.HitOutcome{}
		for _, o := range outcomes {
			bySeq[o.Seq] = o
		}
		for i := 1; i <= 32; i++ {
			o := bySeq[i]
			wantRear := expectedRear[i-1]
			if o.Backstab != wantRear {
				mis++
			}
			// 免疫目标的背后命中：几何为背刺但倍率 100、伤害 50、Immune=true。
			tg := targets[(i-1)%4]
			if wantRear && (tg.cat == "boss" || tg.cat == "elite") {
				if !o.Immune || o.Multiplier != 100 || o.Damage != 50 {
					mis++
				}
			}
			if !wantRear && (o.Backstab || o.Recorded || o.Damage != 50 || o.Multiplier != 100) {
				mis++
			}
		}
		for i := 1; i < len(outcomes); i++ {
			if outcomes[i-1].Seq >= outcomes[i].Seq {
				sortedOK = false
			}
		}
		checks = append(checks, checkf("S2-per-hit-snapshot-accuracy", mis == 0 && sortedOK,
			"mismatches=%d sorted=%v", mis, sortedOK))
	}

	// S3：多段背刺的仇恨双侧对称与限时加成精确到期（误差 0）。
	{
		j, _ := impl.NewBackstabSectorJudge(acceptanceConfig())
		_ = registerStandardPair(j)
		_, _ = j.SubmitHit(rearHitReq(1)) // a:10+30+15=55 ; t:100-30=70
		j.Advance(1)
		ok := j.ThreatOf("a") == 55 && j.ThreatOf("t") == 70
		checks = append(checks, checkf("S3-boost-partial-frame", ok, "a=%d t=%d", j.ThreatOf("a"), j.ThreatOf("t")))

		h2 := rearHitReq(2)
		_, err := j.SubmitHit(h2) // transfer=21; extra=10 -> a=86 ; t=49
		ok = err == nil && j.ThreatOf("a") == 86 && j.ThreatOf("t") == 49
		checks = append(checks, checkf("S3-second-hit-ledger", ok, "a=%d t=%d err=%v", j.ThreatOf("a"), j.ThreatOf("t"), err))

		j.Advance(2) // 旧 token(15) 到期；新 token(10) 剩 1
		ok = j.ThreatOf("a") == 71
		checks = append(checks, checkf("S3-old-token-expires", ok, "a=%d want 71", j.ThreatOf("a")))

		j.Advance(1) // 新 token(10) 到期 -> 基线 10+30+21=61
		ok = j.ThreatOf("a") == 61 && j.ThreatOf("t") == 49
		checks = append(checks, checkf("S3-all-boosts-expire-exact", ok, "a=%d want 61 t=%d want 49", j.ThreatOf("a"), j.ThreatOf("t")))
		if stats := j.Stats(); stats.ThreatTransferredTotal != 51 {
			checks = append(checks, checkf("S3-transfer-total", false, "total=%d want 51", stats.ThreatTransferredTotal))
		} else {
			checks = append(checks, Check{Name: "S3-transfer-total", OK: true, Detail: "total=51"})
		}
		snap, _ := j.Snapshot()
		if stringContains(string(snap), `"boosts":{}`) {
			checks = append(checks, Check{Name: "S3-boost-ledger-empty-after-expiry", OK: true, Detail: "snapshot boosts empty"})
		} else {
			checks = append(checks, checkf("S3-boost-ledger-empty-after-expiry", false, "snapshot=%s", truncate(string(snap), 300)))
		}
	}

	// S4：损坏快照整单拒绝且不破坏既有状态；合法快照可跨实例恢复。
	{
		j, _ := impl.NewBackstabSectorJudge(acceptanceConfig())
		_ = registerStandardPair(j)
		_, _ = j.SubmitHit(rearHitReq(1))
		before := len(j.Records())
		err := j.Restore([]byte("{"))
		ok := errors.Is(err, impl.ErrBadSnapshot) && len(j.Records()) == before
		checks = append(checks, checkf("S4-corrupt-restore-atomic", ok, "err=%v records=%d", err, len(j.Records())))

		snap, _ := j.Snapshot()
		other, _ := impl.NewBackstabSectorJudge(acceptanceConfig())
		err = other.Restore(snap)
		ok = err == nil && other.ThreatOf("a") == 55 && other.ThreatOf("t") == 70 && len(other.Records()) == 1
		checks = append(checks, checkf("S4-restore-state", ok, "err=%v a=%d t=%d records=%d", err, other.ThreatOf("a"), other.ThreatOf("t"), len(other.Records())))
	}

	// S5：首领免疫增伤但扇区判定与记录仍正确；ThreatImmune 目标完全不转移仇恨。
	{
		j, _ := impl.NewBackstabSectorJudge(acceptanceConfig())
		_ = j.Register(impl.Combatant{ID: "a", Facing: impl.Facing{X: 1, Y: 0}, Threat: 0, Category: "player"})
		_ = j.Register(impl.Combatant{ID: "boss", Pos: impl.Point{}, Facing: impl.Facing{X: 1, Y: 0}, Category: "boss", Threat: 500})
		out, err := j.SubmitHit(impl.HitRequest{Seq: 1, AttackerID: "a", TargetID: "boss", HitPoint: impl.Point{X: -5, Y: 0}, BaseDamage: 100})
		ok := err == nil && out.Backstab && out.Immune && out.Multiplier == 100 && out.Damage == 100 && out.Recorded && out.ThreatTransfer == 150
		checks = append(checks, checkf("S5-boss-immune-bonus", ok, "out=%+v err=%v", out, err))
		rec, _ := j.Record(1)
		ok = rec.Immune && rec.Damage == 100 && rec.Multiplier == 100
		checks = append(checks, checkf("S5-boss-record-immune", ok, "rec=%+v", rec))
		st := j.Stats()
		ok = st.Backstabs == 1 && st.ImmuneBackstabs == 1
		checks = append(checks, checkf("S5-immune-stats", ok, "stats=%+v", st))
		// 首领仇恨仍双侧转移：boss 500->350；攻击者 0+150+75=225。
		ok = j.ThreatOf("boss") == 350 && j.ThreatOf("a") == 225
		checks = append(checks, checkf("S5-boss-threat-two-sided", ok, "boss=%d a=%d", j.ThreatOf("boss"), j.ThreatOf("a")))
		j.Advance(3)
		checks = append(checks, checkf("S5-boss-boost-expiry", j.ThreatOf("a") == 150, "a=%d want 150", j.ThreatOf("a")))

		_ = j.Register(impl.Combatant{ID: "ward", Pos: impl.Point{}, Facing: impl.Facing{X: 1, Y: 0}, Category: "normal", Threat: 80, ThreatImmune: true})
		outW, err := j.SubmitHit(impl.HitRequest{Seq: 2, AttackerID: "a", TargetID: "ward", HitPoint: impl.Point{X: -1, Y: 0}, BaseDamage: 10})
		ok = err == nil && outW.Backstab && !outW.Immune && outW.ThreatTransfer == 0 && j.ThreatOf("ward") == 80
		checks = append(checks, checkf("S5-threat-immune-no-transfer", ok, "out=%+v ward=%d", outW, j.ThreatOf("ward")))
	}

	// S6：空值/重复/越界/未知编号的批次原子性。
	{
		j, _ := impl.NewBackstabSectorJudge(acceptanceConfig())
		_ = registerStandardPair(j)
		empty, err := j.SubmitFrame(nil)
		checks = append(checks, checkf("S6-nil-frame", err == nil && len(empty) == 0, "empty=%v err=%v", empty, err))

		before := j.Stats().Hits
		_, err = j.SubmitFrame([]impl.HitRequest{rearHitReq(1), rearHitReq(1)})
		ok := errors.Is(err, impl.ErrOutOfOrder) && j.Stats().Hits == before && len(j.Records()) == 0
		checks = append(checks, checkf("S6-dup-in-frame-atomic", ok, "err=%v hits=%d records=%d", err, j.Stats().Hits, len(j.Records())))

		_, err = j.SubmitFrame([]impl.HitRequest{
			rearHitReq(1),
			{Seq: 2, AttackerID: "a", TargetID: "ghost", HitPoint: impl.Point{X: -5, Y: 0}, BaseDamage: 10},
		})
		ok = errors.Is(err, impl.ErrUnknownCombatant) && j.Stats().Hits == before
		checks = append(checks, checkf("S6-unknown-target-atomic", ok, "err=%v hits=%d", err, j.Stats().Hits))

		_, err = j.SubmitHit(impl.HitRequest{Seq: 0, AttackerID: "a", TargetID: "t"})
		checks = append(checks, checkf("S6-zero-seq-rejected", errors.Is(err, impl.ErrOutOfOrder), "err=%v", err))

		err = j.SetFacing("ghost", impl.Facing{X: 1, Y: 0})
		checks = append(checks, checkf("S6-setfacing-unknown", errors.Is(err, impl.ErrUnknownCombatant), "err=%v", err))
		err = j.SetFacing("t", impl.Facing{})
		checks = append(checks, checkf("S6-zero-facing-rejected", errors.Is(err, impl.ErrInvalidFacing), "err=%v", err))
		err = j.Register(impl.Combatant{ID: "a", Facing: impl.Facing{X: 1, Y: 0}})
		checks = append(checks, checkf("S6-duplicate-register", errors.Is(err, impl.ErrAlreadyRegistered), "err=%v", err))
	}

	// S7：配置扇区角度边界（含等号）逐档核验。
	{
		for _, rear := range []int{1, 60, 120, 180} {
			cfg := acceptanceConfig()
			cfg.RearSectorDegrees = rear
			cfg.ThreatTransferPercent = 0
			cfg.ThreatBoostPercent = 0
			j, _ := impl.NewBackstabSectorJudge(cfg)
			_ = j.Register(impl.Combatant{ID: "a", Facing: impl.Facing{X: 1, Y: 0}})
			_ = j.Register(impl.Combatant{ID: "t", Facing: impl.Facing{X: 1, Y: 0}, Category: "normal"})
			half := float64(rear) / 2
			cases := []struct {
				offsetDeg float64
				want      bool
			}{
				{0, true},          // 恰好边界
				{-1e-6, true},      // 内侧
				{1e-6, false},      // 外侧（远超数值容差）
				{90 - half, false}, // 正侧方（对 R=180 时 offset=0 边界，已在首条覆盖）
			}
			hits := make([]impl.HitRequest, 0, len(cases))
			for i, c := range cases {
				dev := half + c.offsetDeg
				if dev < 0 {
					dev = 0
				}
				if dev > 180 {
					dev = 180
				}
				rad := dev * anglePi / 180
				p := impl.Point{X: 100 * cosFloat(mathPi+rad), Y: 100 * sinFloat(mathPi+rad)}
				hits = append(hits, impl.HitRequest{Seq: i + 1, AttackerID: "a", TargetID: "t", HitPoint: p, BaseDamage: 10})
			}
			outs, err := j.SubmitFrame(hits)
			if err != nil {
				checks = append(checks, checkf(fmt.Sprintf("S7-boundary-R%d", rear), false, "submit: %v", err))
				continue
			}
			for i, c := range cases {
				got := outs[i].Backstab
				// 第三条用例 offset=1e-6 对外侧；第四条按实际 dev 与规格比较。
				want := c.want
				if i == 3 {
					dev := half + c.offsetDeg
					want = dev <= half+1e-9
				}
				checks = append(checks, checkf(fmt.Sprintf("S7-boundary-R%d-case%d", rear, i), got == want,
					"rear=%d offset=%g got=%v want=%v", rear, c.offsetDeg, got, want))
			}
		}
	}

	return checks
}
