package main

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strings"

	impl "gsb/batch67-go-game-dev-14"
)

// RunEdgeMatrix 覆盖空值、重复、越界、损坏快照、副本隔离与时序交错相关的边界。
func RunEdgeMatrix() []Check {
	var checks []Check
	add := func(c Check) { checks = append(checks, c) }

	// 配置越界矩阵。
	badConfigs := []struct {
		name string
		cfg  impl.SectorConfig
		want error
	}{
		{"sector-200", func() impl.SectorConfig { c := acceptanceConfig(); c.RearSectorDegrees = 200; return c }(), impl.ErrInvalidConfig},
		{"sector-0", func() impl.SectorConfig { c := acceptanceConfig(); c.RearSectorDegrees = 0; return c }(), impl.ErrInvalidConfig},
		{"sector-negative", func() impl.SectorConfig { c := acceptanceConfig(); c.RearSectorDegrees = -10; return c }(), impl.ErrInvalidConfig},
		{"backstab-100", func() impl.SectorConfig { c := acceptanceConfig(); c.BackstabPercent = 100; return c }(), impl.ErrInvalidConfig},
		{"backstab-50", func() impl.SectorConfig { c := acceptanceConfig(); c.BackstabPercent = 50; return c }(), impl.ErrInvalidConfig},
	}
	for _, bc := range badConfigs {
		_, err := impl.NewBackstabSectorJudge(bc.cfg)
		add(checkf("edge-config-"+bc.name, errors.Is(err, bc.want), "err=%v want %v", err, bc.want))
	}
	for _, rear := range []int{1, 180} {
		cfg := acceptanceConfig()
		cfg.RearSectorDegrees = rear
		_, err := impl.NewBackstabSectorJudge(cfg)
		add(checkf("edge-config-boundary-R%d-ok", err == nil, "err=%v", err))
	}

	// 空值与零值。
	j, err := impl.NewBackstabSectorJudge(acceptanceConfig())
	add(checkf("edge-new", err == nil, "err=%v", err))
	if err == nil {
		emptyOut, err := j.SubmitFrame([]impl.HitRequest{})
		add(checkf("edge-empty-frame-non-nil", err == nil && emptyOut != nil && len(emptyOut) == 0, "out=%v err=%v", emptyOut, err))
		nilOut, err := j.SubmitFrame(nil)
		add(checkf("edge-nil-frame", err == nil && len(nilOut) == 0, "out=%v err=%v", nilOut, err))
		_, err = j.SubmitHit(impl.HitRequest{})
		add(checkf("edge-zero-hit-out-of-order", errors.Is(err, impl.ErrOutOfOrder), "err=%v", err))
		add(checkf("edge-threat-unknown-zero", j.ThreatOf("nobody") == 0, "threat=%d", j.ThreatOf("nobody")))
		_, ok := j.Record(999)
		add(checkf("edge-record-unknown", !ok, "ok=%v", ok))
		j.Advance(0)
		j.Advance(-5)
		add(checkf("edge-advance-nonpositive-noop", j.Stats().Hits == 0, "stats=%+v", j.Stats()))

		// 朝向空值/非有限值。
		err = j.Register(impl.Combatant{ID: "z", Facing: impl.Facing{}})
		add(checkf("edge-register-zero-facing", errors.Is(err, impl.ErrInvalidFacing), "err=%v", err))
		err = j.Register(impl.Combatant{ID: "znan", Facing: impl.Facing{X: math.NaN(), Y: 1}})
		add(checkf("edge-register-nan-facing", errors.Is(err, impl.ErrInvalidFacing), "err=%v", err))
		_ = j.Register(impl.Combatant{ID: "t", Facing: impl.Facing{X: 1, Y: 0}, Category: "normal"})
		err = j.SetFacing("t", impl.Facing{X: 0, Y: 0})
		add(checkf("edge-set-zero-facing", errors.Is(err, impl.ErrInvalidFacing), "err=%v", err))
		err = j.SetFacing("t", impl.Facing{X: math.Inf(1), Y: 0})
		add(checkf("edge-set-inf-facing", errors.Is(err, impl.ErrInvalidFacing), "err=%v", err))
	}

	// 登记与副本隔离。
	j2, _ := impl.NewBackstabSectorJudge(acceptanceConfig())
	cfg := acceptanceConfig()
	_ = j2.Register(impl.Combatant{ID: "a", Facing: impl.Facing{X: 3, Y: 4}, Category: "player", Threat: 10})
	_ = j2.Register(impl.Combatant{ID: "t", Facing: impl.Facing{X: 1, Y: 0}, Category: "normal", Threat: 100})
	gotCfg := j2.Config()
	gotCfg.ImmunityCategories[0] = "MUTATED"
	again := j2.Config()
	add(checkf("edge-config-deep-copy", again.ImmunityCategories[0] == "boss", "cfg=%+v", again.ImmunityCategories))
	_ = cfg

	// 非单位朝向与任意坐标半径不影响角度判定。
	out, err := j2.SubmitHit(impl.HitRequest{Seq: 1, AttackerID: "a", TargetID: "t", HitPoint: impl.Point{X: -100, Y: 0}, BaseDamage: 50})
	add(checkf("edge-unnormalized-facing-rear", err == nil && out.Backstab && out.Damage == 100, "out=%+v err=%v", out, err))

	// Records/Stats 返回副本，外部篡改不影响内部。
	recs := j2.Records()
	recs[0].Damage = -12345
	recs = append(recs, impl.BackstabRecord{Seq: 999})
	recsAgain := j2.Records()
	add(checkf("edge-records-copy-isolation", len(recsAgain) == 1 && recsAgain[0].Damage == 100, "records=%+v", recsAgain))
	st := j2.Stats()
	st.Hits = 9999
	add(checkf("edge-stats-copy", j2.Stats().Hits == 1, "stats=%+v", j2.Stats()))

	// 损坏快照矩阵：任何坏数据都返回 ErrBadSnapshot 且不破坏现状。
	j3, _ := impl.NewBackstabSectorJudge(acceptanceConfig())
	_ = registerStandardPair(j3)
	_, _ = j3.SubmitHit(rearHitReq(1))
	goodSnap, _ := j3.Snapshot()
	corruptPayloads := [][]byte{
		nil,
		[]byte("{"),
		[]byte("not json at all"),
		[]byte(`{"version":2}`),
		[]byte(`{"version":1,"config":{"rear_sector_degrees":200,"backstab_percent":200}}`),
		[]byte(`{"version":1,"config":{"rear_sector_degrees":120,"backstab_percent":100}}`),
		[]byte(`{"version":1,"combatants":{"t":null}}`),
		[]byte(`{"version":1,"combatants":{"t":{"id":"t","facing":{"x":0,"y":0}}}}`),
		[]byte(`{"version":1,"records":[{"seq":1},{"seq":1}]}`),
	}
	for i, payload := range corruptPayloads {
		before := len(j3.Records())
		err := j3.Restore(payload)
		after := len(j3.Records())
		add(checkf(fmt.Sprintf("edge-corrupt-snapshot-%02d", i), errors.Is(err, impl.ErrBadSnapshot) && after == before,
			"payload=%q err=%v before=%d after=%d", truncate(string(payload), 40), err, before, after))
	}
	// 合法快照仍可恢复。
	err = j3.Restore(goodSnap)
	add(checkf("edge-good-snapshot-still-restores", err == nil && len(j3.Records()) == 1, "err=%v", err))

	// 快照是 JSON 且包含冻结记录关键字段。
	add(checkf("edge-snapshot-json", bytes.HasPrefix(bytes.TrimSpace(goodSnap), []byte("{")), "prefix=%q", truncate(string(goodSnap), 20)))
	add(checkf("edge-snapshot-contains-record", strings.Contains(string(goodSnap), `"backstab_percent":200`) &&
		strings.Contains(string(goodSnap), `"damage":100`), "snap=%s", truncate(string(goodSnap), 400)))

	// 时序交错：同一序号在 SubmitHit 与 SubmitFrame 之间严格单调；批次失败不留序号空洞外的副作用。
	j4, _ := impl.NewBackstabSectorJudge(acceptanceConfig())
	_ = registerStandardPair(j4)
	if _, err := j4.SubmitHit(rearHitReq(1)); err != nil {
		add(checkf("edge-interleave-hit1", false, "%v", err))
	} else {
		_, err := j4.SubmitFrame([]impl.HitRequest{rearHitReq(3), rearHitReq(2)})
		add(checkf("edge-interleave-frame-seq2-3", err == nil, "err=%v", err))
		_, err = j4.SubmitFrame([]impl.HitRequest{rearHitReq(2)})
		add(checkf("edge-interleave-old-seq-rejected", errors.Is(err, impl.ErrOutOfOrder), "err=%v", err))
		_, err = j4.SubmitHit(rearHitReq(4))
		add(checkf("edge-interleave-next-seq-ok", err == nil, "err=%v", err))
		add(checkf("edge-interleave-record-count", len(j4.Records()) == 4, "records=%d", len(j4.Records())))
	}

	// 越界角度：极大坐标、负坐标、半径差异不改变角度结论。
	j5, _ := impl.NewBackstabSectorJudge(acceptanceConfig())
	_ = j5.Register(impl.Combatant{ID: "a", Facing: impl.Facing{X: 1, Y: 0}})
	_ = j5.Register(impl.Combatant{ID: "t", Facing: impl.Facing{X: 1, Y: 0}})
	bigFront, err := j5.SubmitHit(impl.HitRequest{Seq: 1, AttackerID: "a", TargetID: "t", HitPoint: impl.Point{X: 1e12, Y: 0}, BaseDamage: 1})
	add(checkf("edge-huge-positive-coord-front", err == nil && !bigFront.Backstab && bigFront.Damage == 1, "out=%+v err=%v", bigFront, err))
	bigRear, err := j5.SubmitHit(impl.HitRequest{Seq: 2, AttackerID: "a", TargetID: "t", HitPoint: impl.Point{X: -1e12, Y: 0}, BaseDamage: 1})
	add(checkf("edge-huge-negative-coord-rear", err == nil && bigRear.Backstab && bigRear.Damage == 2, "out=%+v err=%v", bigRear, err))

	return checks
}
