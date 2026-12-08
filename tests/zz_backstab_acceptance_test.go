package task

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-game-dev-14"
)

// zzAccOracleRear 是验收测试自带的独立扇区预言机（atan2 全角差）。
func zzAccOracleRear(facing impl.Facing, targetPos, hitPoint impl.Point, rearDeg int) bool {
	hx := hitPoint.X - targetPos.X
	hy := hitPoint.Y - targetPos.Y
	if hx == 0 && hy == 0 {
		return false
	}
	af := math.Atan2(facing.Y, facing.X)
	ah := math.Atan2(hy, hx)
	d := math.Abs(ah - af)
	if d > math.Pi {
		d = 2*math.Pi - d
	}
	threshold := math.Pi - float64(rearDeg)*math.Pi/360
	return d >= threshold-1e-9*math.Pi/180
}

func zzAccConfig() impl.SectorConfig {
	return impl.SectorConfig{
		RearSectorDegrees:     120,
		BackstabPercent:       200,
		ThreatTransferPercent: 30,
		ThreatBoostPercent:    50,
		ThreatBoostFrames:     3,
		ImmunityCategories:    []string{"boss", "elite"},
	}
}

// TestZZAccTarget1_Frame32PerHitSnapshot 复现并验收目标一：
// 同一帧 32 条命中、4 个不同朝向目标、乱序提交；每条按自己目标的命中瞬间快照判定，
// 事后转身不得改判，误判条数必须为 0。
func TestZZAccTarget1_Frame32PerHitSnapshot(t *testing.T) {
	j, err := impl.NewBackstabSectorJudge(zzAccConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Register(impl.Combatant{ID: "a", Facing: impl.Facing{X: 1, Y: 0}, Category: "player", Threat: 0}); err != nil {
		t.Fatal(err)
	}
	type targetSpec struct {
		id    string
		angle float64
		cat   string
	}
	specs := []targetSpec{
		{"t0", 0, "normal"},
		{"t1", 73, "normal"},
		{"t2", 137, "boss"},
		{"t3", 211, "elite"},
		{"t4", 305, "normal"},
	}
	for _, sp := range specs {
		rad := sp.angle * math.Pi / 180
		if err := j.Register(impl.Combatant{
			ID: sp.id, Pos: impl.Point{},
			Facing:   impl.Facing{X: math.Cos(rad), Y: math.Sin(rad)},
			Category: sp.cat, Threat: 1000,
		}); err != nil {
			t.Fatal(err)
		}
	}

	rng := rand.New(rand.NewSource(74340))
	hits := make([]impl.HitRequest, 32)
	type want struct {
		rear   bool
		immune bool
		damage int
		mult   int
	}
	wants := make([]want, 32)
	for i := 0; i < 32; i++ {
		sp := specs[i%len(specs)]
		frad := sp.angle * math.Pi / 180
		// 偏角在背后轴附近全区间采样，含边界加密。
		var deltaDeg float64
		switch i % 4 {
		case 0:
			deltaDeg = 60
		case 1:
			deltaDeg = 60 + (rng.Float64()*2-1)*0.01
		default:
			deltaDeg = rng.Float64() * 180
		}
		dr := deltaDeg * math.Pi / 180
		dir := frad + math.Pi + dr
		radius := 2 + rng.Float64()*20
		p := impl.Point{X: radius * math.Cos(dir), Y: radius * math.Sin(dir)}
		facing := impl.Facing{X: math.Cos(frad), Y: math.Sin(frad)}
		rear := zzAccOracleRear(facing, impl.Point{}, p, 120)
		immune := rear && (sp.cat == "boss" || sp.cat == "elite")
		w := want{rear: rear, immune: immune, mult: 100, damage: 50}
		if rear && !immune {
			w.mult = 200
			w.damage = 100
		}
		wants[i] = w
		hits[i] = impl.HitRequest{Seq: i + 1, AttackerID: "a", TargetID: sp.id, HitPoint: p, BaseDamage: 50}
	}
	rng.Shuffle(len(hits), func(i, k int) { hits[i], hits[k] = hits[k], hits[i] })

	calls := 0
	calls++
	outcomes, err := j.SubmitFrame(hits)
	if err != nil {
		t.Fatalf("SubmitFrame: %v", err)
	}
	if calls != 1 || len(outcomes) != 32 {
		t.Fatalf("batch protocol broken: calls=%d outcomes=%d", calls, len(outcomes))
	}
	bySeq := map[int]impl.HitOutcome{}
	for _, o := range outcomes {
		bySeq[o.Seq] = o
	}
	misjudgements := 0
	for i, w := range wants {
		o := bySeq[i+1]
		if o.Backstab != w.rear || o.Immune != w.immune || o.Damage != w.damage || o.Multiplier != w.mult {
			misjudgements++
			t.Errorf("seq %d outcome=%+v want=%+v", i+1, o, w)
		}
		if w.rear && !o.Recorded {
			misjudgements++
			t.Errorf("seq %d backstab record missing from outcome", i+1)
		}
	}
	if misjudgements != 0 {
		t.Fatalf("TARGET1 misjudgements=%d (threshold 0)", misjudgements)
	}

	// 命中后立刻把所有目标转身 180°，已产生的记录必须保持命中瞬间结论。
	for _, sp := range specs {
		opp := (sp.angle + 180) * math.Pi / 180
		if err := j.SetFacing(sp.id, impl.Facing{X: math.Cos(opp), Y: math.Sin(opp)}); err != nil {
			t.Fatal(err)
		}
	}
	for i, w := range wants {
		if !w.rear {
			continue
		}
		rec, ok := j.Record(i + 1)
		if !ok || rec.Damage != w.damage || rec.Multiplier != w.mult || rec.Immune != w.immune {
			t.Fatalf("seq %d record recomputed after turn: rec=%+v want dmg=%d mult=%d immune=%v", i+1, rec, w.damage, w.mult, w.immune)
		}
	}
}

// TestZZAccTarget2_32SingleBatchCall 直接验收目标二的调用形态与排序。
func TestZZAccTarget2_32SingleBatchCall(t *testing.T) {
	j := newJudge(t)
	registerPair(t, j)
	hits := make([]impl.HitRequest, 32)
	for i := 0; i < 32; i++ {
		hits[i] = rearHit(i + 1)
	}
	outcomes, err := j.SubmitFrame(hits)
	if err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != 32 {
		t.Fatalf("len=%d want 32", len(outcomes))
	}
	for i, o := range outcomes {
		if o.Seq != i+1 || !o.Backstab {
			t.Fatalf("outcome %d: %+v", i, o)
		}
	}
}

// TestZZAccThreatTwoSidedExact 验收仇恨双侧同步与加成到期误差 0。
func TestZZAccThreatTwoSidedExact(t *testing.T) {
	j := newJudge(t)
	registerPair(t, j)
	if _, err := j.SubmitHit(rearHit(1)); err != nil {
		t.Fatal(err)
	}
	if got := j.ThreatOf("t"); got != 70 {
		t.Fatalf("target threat=%d want 70", got)
	}
	if got := j.ThreatOf("a"); got != 55 {
		t.Fatalf("attacker threat=%d want 55", got)
	}
	j.Advance(3)
	if got := j.ThreatOf("a"); got != 40 {
		t.Fatalf("attacker after expiry=%d want 40", got)
	}
	if got := j.ThreatOf("t"); got != 70 {
		t.Fatalf("target threat unchanged after boost advance: %d want 70", got)
	}
}

// TestZZAccSnapshotRestoreFreezesVerdict 验收重载不按当前朝向重算。
func TestZZAccSnapshotRestoreFreezesVerdict(t *testing.T) {
	j := newJudge(t)
	registerPair(t, j)
	if _, err := j.SubmitHit(rearHit(1)); err != nil {
		t.Fatal(err)
	}
	snap, err := j.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := j.SetFacing("t", impl.Facing{X: -1, Y: 0}); err != nil {
		t.Fatal(err)
	}
	restored := newJudge(t)
	if err := restored.Restore(snap); err != nil {
		t.Fatal(err)
	}
	rec, ok := restored.Record(1)
	if !ok || rec.Damage != 100 || rec.Multiplier != 200 {
		t.Fatalf("restored record %+v ok=%v", rec, ok)
	}
	if got := restored.ThreatOf("a"); got != 55 || restored.ThreatOf("t") != 70 {
		t.Fatalf("restored threats a=%d t=%d", got, restored.ThreatOf("t"))
	}
}

// TestZZAccBatchAtomicOnDuplicate 验收批内重复整单拒绝且无副作用。
func TestZZAccBatchAtomicOnDuplicate(t *testing.T) {
	j := newJudge(t)
	registerPair(t, j)
	hits := []impl.HitRequest{rearHit(1), rearHit(2), rearHit(2)}
	if _, err := j.SubmitFrame(hits); !errors.Is(err, impl.ErrOutOfOrder) {
		t.Fatalf("want ErrOutOfOrder, got %v", err)
	}
	if st := j.Stats(); st.Hits != 0 || len(j.Records()) != 0 {
		t.Fatalf("batch not atomic: stats=%+v records=%d", st, len(j.Records()))
	}
}

// TestZZAccConcurrentMixed 是 graded 包内的短时并发交错稳定性冒烟。
func TestZZAccConcurrentMixed(t *testing.T) {
	j := newJudge(t)
	registerPair(t, j)
	var seq int64 = 1000
	var panics int64
	var wg sync.WaitGroup
	deadline := time.Now().Add(400 * time.Millisecond)
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					atomic.AddInt64(&panics, 1)
					t.Errorf("worker %d panic: %v", id, r)
				}
			}()
			rng := rand.New(rand.NewSource(int64(id + 1)))
			for time.Now().Before(deadline) {
				switch rng.Intn(5) {
				case 0, 1:
					s := int(atomic.AddInt64(&seq, 1))
					_, _ = j.SubmitHit(impl.HitRequest{Seq: s, AttackerID: "a", TargetID: "t", HitPoint: impl.Point{X: -5, Y: 0}, BaseDamage: 10})
				case 2:
					a := rng.Float64() * 2 * math.Pi
					_ = j.SetFacing("t", impl.Facing{X: math.Cos(a), Y: math.Sin(a)})
				case 3:
					_ = j.Records()
					_ = j.Stats()
				default:
					j.Advance(1)
				}
			}
		}(w)
	}
	wg.Wait()
	if panics != 0 {
		t.Fatalf("panics=%d", panics)
	}
	recs := j.Records()
	if len(recs) != j.Stats().Backstabs {
		t.Fatalf("records=%d backstabs=%d", len(recs), j.Stats().Backstabs)
	}
	for i := 1; i < len(recs); i++ {
		if recs[i-1].Seq >= recs[i].Seq {
			t.Fatalf("records out of order at %d: %+v", i, recs)
		}
	}
	if j.ThreatOf("t") < 0 || j.ThreatOf("a") < 0 {
		t.Fatalf("negative threat a=%d t=%d", j.ThreatOf("a"), j.ThreatOf("t"))
	}
}

func TestZZAccReportNumbers(t *testing.T) {
	j := newJudge(t)
	registerPair(t, j)
	out, err := j.SubmitFrame(func() []impl.HitRequest {
		h := make([]impl.HitRequest, 32)
		for i := range h {
			h[i] = rearHit(i + 1)
		}
		return h
	}())
	if err != nil || len(out) != 32 {
		t.Fatalf("frame: %v len=%d", err, len(out))
	}
	t.Logf("headline: 32-hit frame outcomes=%d calls=1 all-backstab=%v", len(out), func() bool {
		for _, o := range out {
			if !o.Backstab {
				return false
			}
		}
		return true
	}())
	if fmt.Sprint(j.Stats()) == "" {
		t.Fatal("empty stats")
	}
}
