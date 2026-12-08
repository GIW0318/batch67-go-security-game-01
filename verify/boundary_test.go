package verify

import (
	"encoding/json"
	"errors"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	impl "gsb/batch67-go-game-dev-19"
)

// TestStrikeValidationBoundaries exercises empty/whitespace/zero/negative
// and unknown-entity inputs and checks rejection accounting plus zero steps.
func TestStrikeValidationBoundaries(t *testing.T) {
	r := impl.NewCriticalHitEntropy(DefaultConfig())
	if err := r.RegisterAttacker("hero"); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterTarget("dummy", false); err != nil {
		t.Fatal(err)
	}
	valid := impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 1, BaseDamage: 10}
	cases := []struct {
		name   string
		mutate func(*impl.CritHit)
		want   error
	}{
		{"empty attacker", func(h *impl.CritHit) { h.Attacker = "" }, impl.ErrInvalidRequest},
		{"whitespace attacker", func(h *impl.CritHit) { h.Attacker = " \t\n" }, impl.ErrInvalidRequest},
		{"empty target", func(h *impl.CritHit) { h.Target = "" }, impl.ErrInvalidRequest},
		{"whitespace target", func(h *impl.CritHit) { h.Target = "   " }, impl.ErrInvalidRequest},
		{"empty skill", func(h *impl.CritHit) { h.Skill = "" }, impl.ErrInvalidRequest},
		{"whitespace skill", func(h *impl.CritHit) { h.Skill = "  " }, impl.ErrInvalidRequest},
		{"zero sequence", func(h *impl.CritHit) { h.HitSeq = 0 }, impl.ErrInvalidRequest},
		{"negative sequence", func(h *impl.CritHit) { h.HitSeq = -1 }, impl.ErrInvalidRequest},
		{"zero damage", func(h *impl.CritHit) { h.BaseDamage = 0 }, impl.ErrInvalidRequest},
		{"negative damage", func(h *impl.CritHit) { h.BaseDamage = -100 }, impl.ErrInvalidRequest},
		{"unknown attacker", func(h *impl.CritHit) { h.Attacker = "ghost" }, impl.ErrAttackerUnknown},
		{"unknown target", func(h *impl.CritHit) { h.Target = "ghost" }, impl.ErrTargetUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hit := valid
			tc.mutate(&hit)
			_, err := r.Strike(hit)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Strike err=%v want %v", err, tc.want)
			}
		})
	}
	stats := r.Stats()
	if stats.Strikes != 0 || stats.Rejected != len(cases) {
		t.Fatalf("stats=%+v want Strikes=0 Rejected=%d", stats, len(cases))
	}
	if r.StepTraceCount() != 0 {
		t.Fatalf("rejected/ invalid requests added steps: %d", r.StepTraceCount())
	}

	if err := r.RegisterAttacker(""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("RegisterAttacker empty err=%v", err)
	}
	if err := r.RegisterAttacker("hero"); !errors.Is(err, impl.ErrAttackerExists) {
		t.Fatalf("RegisterAttacker duplicate err=%v", err)
	}
	if err := r.RegisterTarget(" ", false); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("RegisterTarget blank err=%v", err)
	}
	if err := r.RegisterTarget("dummy", false); !errors.Is(err, impl.ErrTargetExists) {
		t.Fatalf("RegisterTarget duplicate err=%v", err)
	}
	if err := r.SetTargetImmune("nobody", true); !errors.Is(err, impl.ErrTargetUnknown) {
		t.Fatalf("SetTargetImmune unknown err=%v", err)
	}
	if err := r.SetTargetImmune("", true); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("SetTargetImmune blank err=%v", err)
	}
	if _, err := r.EndSkill("", "cut"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("EndSkill blank attacker err=%v", err)
	}
	if _, err := r.EndSkill("ghost", "cut"); !errors.Is(err, impl.ErrAttackerUnknown) {
		t.Fatalf("EndSkill unknown attacker err=%v", err)
	}
	if _, err := r.EndSkill("hero", " "); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("EndSkill blank skill err=%v", err)
	}
	count, err := r.EndSkill("hero", "never-used")
	if err != nil || count != 0 {
		t.Fatalf("EndSkill missing session count=%d err=%v want 0,nil", count, err)
	}
}

// TestConfigNormalizationBoundaries pins the clamping rules.
func TestConfigNormalizationBoundaries(t *testing.T) {
	r := impl.NewCriticalHitEntropy(Cfg(-10, -5, -1, -1, -1, -1, -1, -1))
	if got, want := r.Config(), Cfg(0, 0, 0, 0, 0, 0, 0, 0); !reflect.DeepEqual(got, want) {
		t.Fatalf("negative normalization = %+v want %+v", got, want)
	}
	r = impl.NewCriticalHitEntropy(Cfg(150, 80, 10, 15, 2, 200, 50, 1))
	got := r.Config()
	if got.BaseRatePercent != 80 || got.MaxBaseRatePercent != 80 {
		t.Fatalf("base clamp = %+v want Base=80 Max=80", got)
	}
	if got.EntropyStep != 10 || got.MaxEntropy != 15 || got.PityCount != 2 ||
		got.CritBonusPercent != 200 || got.CritBonusCapPercent != 50 || got.MaxCritSegmentsPerSkill != 1 {
		t.Fatalf("non-base fields altered: %+v", got)
	}
}

// TestOverflowArithmetic guarantees extreme int values never panic or yield
// negative bonuses/damage via saturating arithmetic.
func TestOverflowArithmetic(t *testing.T) {
	const maxInt = int(^uint(0) >> 1)
	r := impl.NewCriticalHitEntropy(Cfg(maxInt, maxInt, maxInt, maxInt, maxInt, maxInt, maxInt, 10))
	_ = r.RegisterAttacker("hero")
	_ = r.RegisterTarget("dummy", false)
	result, err := r.Strike(impl.CritHit{
		Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 1, BaseDamage: maxInt,
	})
	if err != nil {
		t.Fatalf("overflow strike error: %v", err)
	}
	if !result.Crit {
		t.Fatalf("max-rate config must crit: %+v", result)
	}
	if result.Bonus != maxInt || result.Damage != maxInt {
		t.Fatalf("overflow result bonus=%d damage=%d want saturated %d", result.Bonus, result.Damage, maxInt)
	}
	if result.Bonus < 0 || result.Damage < 0 {
		t.Fatalf("negative overflow output: %+v", result)
	}

	// 2^62 base and percent also saturate cleanly.
	r2 := impl.NewCriticalHitEntropy(Cfg(100, 100, 0, 0, 0, 1<<62, 1<<62, 10))
	_ = r2.RegisterAttacker("hero")
	_ = r2.RegisterTarget("dummy", false)
	second, err := r2.Strike(impl.CritHit{
		Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 1, BaseDamage: 1 << 62,
	})
	if err != nil {
		t.Fatal(err)
	}
	if second.Bonus != maxInt || second.Damage != maxInt {
		t.Fatalf("shift overflow bonus=%d damage=%d want %d", second.Bonus, second.Damage, maxInt)
	}
}

// TestSnapshotRoundTripContinuation snapshots a mid-stream resolver,
// restores it into a fresh instance and then requires the same follow-up
// script to produce identical records on both.
func TestSnapshotRoundTripContinuation(t *testing.T) {
	cfg := Profiles()[0].Cfg
	primary := impl.NewCriticalHitEntropy(cfg)
	firstScript := GenerateScript(424242, 600)
	for _, op := range firstScript {
		ApplyReal(primary, op)
	}
	data, err := primary.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "gsb-critical-hit-entropy") {
		t.Fatalf("snapshot missing magic: %s", data[:min(120, len(data))])
	}
	restored := impl.NewCriticalHitEntropy(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Stats() != primary.Stats() {
		t.Fatalf("stats after restore = %+v want %+v", restored.Stats(), primary.Stats())
	}
	if restored.StepTraceCount() != primary.StepTraceCount() {
		t.Fatalf("steps after restore = %d want %d", restored.StepTraceCount(), primary.StepTraceCount())
	}

	secondScript := GenerateScript(989898, 800)
	primaryRecords := RunScriptOn(primary, secondScript)
	restoredRecords := RunScriptOn(restored, secondScript)
	mismatches := CompareRecordSlices(secondScript, primaryRecords, restoredRecords)
	if len(mismatches) != 0 {
		m := mismatches[0]
		t.Fatalf("post-restore divergence at op %d field=%s real=%q restored=%q", m.Index, m.Field, m.Real, m.Oracle)
	}

	// The restored snapshot itself must be re-exportable and parseable.
	reExported, err := restored.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(reExported, &wire); err != nil {
		t.Fatalf("re-exported snapshot invalid JSON: %v", err)
	}
}

// TestRestoreRejectsMalformedSnapshot verifies every malformed or
// incompatible payload is rejected with ErrBadSnapshot and leaves the live
// state untouched.
func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	r := impl.NewCriticalHitEntropy(DefaultConfig())
	_ = r.RegisterAttacker("hero")
	_ = r.RegisterTarget("dummy", false)
	if _, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 1, BaseDamage: 100}); err != nil {
		t.Fatal(err)
	}
	originalStats := r.Stats()
	originalSteps := r.StepTraceCount()
	originalPity, _ := r.PityOf("hero")

	badPayloads := [][]byte{
		nil,
		{},
		[]byte("not-a-snapshot"),
		[]byte("{"),
		[]byte(`{"format":"something-else","version":1}`),
		[]byte(`{"format":"gsb-critical-hit-entropy","version":2}`),
		[]byte(`{"format":"gsb-critical-hit-entropy","version":1,"targets":[{"id":" ","immune":false}]}`),
		[]byte(`{"format":"gsb-critical-hit-entropy","version":1,"targets":[{"id":"dummy"},{"id":"dummy"}]}`),
		[]byte(`{"format":"gsb-critical-hit-entropy","version":1,"attackers":[{"id":"hero"},{"id":"hero"}]}`),
		[]byte(`{"format":"gsb-critical-hit-entropy","version":1,"attackers":[{"id":"hero","skills":[{"skill":" "}'}]}`),
		[]byte(`{"format":"gsb-critical-hit-entropy","version":1,"attackers":[{"id":"hero","entropy":"not-int"}]}`),
	}
	rng := rand.New(rand.NewSource(1234))
	for i := 0; i < 20; i++ {
		blob := make([]byte, 64)
		_, _ = rng.Read(blob)
		badPayloads = append(badPayloads, blob)
	}
	for index, payload := range badPayloads {
		if err := r.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Errorf("payload %d (%q): Restore err=%v want ErrBadSnapshot", index, truncateBytes(payload), err)
		}
		if stats := r.Stats(); stats != originalStats {
			t.Fatalf("payload %d mutated stats: %+v want %+v", index, stats, originalStats)
		}
		if steps := r.StepTraceCount(); steps != originalSteps {
			t.Fatalf("payload %d mutated steps: %d want %d", index, steps, originalSteps)
		}
		if pity, _ := r.PityOf("hero"); pity != originalPity {
			t.Fatalf("payload %d mutated pity: %d want %d", index, pity, originalPity)
		}
	}
	// Live resolver still resolves after the rejection storm.
	if _, err := r.Strike(impl.CritHit{Attacker: "hero", Target: "dummy", Skill: "cut", HitSeq: 2, BaseDamage: 10}); err != nil {
		t.Fatalf("strike after bad restores failed: %v", err)
	}
}

func truncateBytes(b []byte) string {
	if len(b) <= 80 {
		return string(b)
	}
	return string(b[:80]) + "..."
}
