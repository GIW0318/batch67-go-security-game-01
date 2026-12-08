// Package verify contains an independent stepwise oracle and the runtime
// acceptance harness for the critical-hit entropy resolver. The oracle is
// written from the task contract alone and re-derives every outcome one
// event at a time; it does not share production state or code paths.
package verify

import (
	"fmt"
	"math/rand"
	"reflect"

	impl "gsb/batch67-go-game-dev-19"
)

// OpKind enumerates the operations a generated script can perform.
type OpKind int

const (
	// OpStrike resolves one CritHit segment.
	OpStrike OpKind = iota
	// OpRegisterAttacker registers an attacker.
	OpRegisterAttacker
	// OpRegisterTarget registers a target with an immunity flag.
	OpRegisterTarget
	// OpSetImmune toggles one registered target's immunity.
	OpSetImmune
	// OpEndSkill closes one attacker/skill session.
	OpEndSkill
)

// String returns the stable operation name used in diagnostics.
func (k OpKind) String() string {
	switch k {
	case OpStrike:
		return "strike"
	case OpRegisterAttacker:
		return "register-attacker"
	case OpRegisterTarget:
		return "register-target"
	case OpSetImmune:
		return "set-immune"
	case OpEndSkill:
		return "end-skill"
	default:
		return "unknown"
	}
}

// Op is one deterministic scripted operation. The Hit fields carry strike
// data; A/B/Flag carry the registration, toggle and EndSkill arguments.
type Op struct {
	Kind OpKind
	Hit  impl.CritHit
	A    string
	B    string
	Flag bool
}

// Profile is one configuration matrix row.
type Profile struct {
	Name string
	Cfg  impl.CritConfig
}

// Cfg builds a CritConfig in the canonical field order.
func Cfg(baseRate, maxBase, entropyStep, maxEntropy, pityCount, bonusPercent, bonusCapPercent, maxSegments int) impl.CritConfig {
	return impl.CritConfig{
		BaseRatePercent:         baseRate,
		MaxBaseRatePercent:      maxBase,
		EntropyStep:             entropyStep,
		MaxEntropy:              maxEntropy,
		PityCount:               pityCount,
		CritBonusPercent:        bonusPercent,
		CritBonusCapPercent:     bonusCapPercent,
		MaxCritSegmentsPerSkill: maxSegments,
	}
}

// DefaultConfig returns the official rule set from tests/test_critical_hit_entropy_test.go.
func DefaultConfig() impl.CritConfig {
	return Cfg(0, 100, 5, 30, 3, 50, 100, 10)
}

// CanonicalProfiles are the twelve randomized configuration rows used by the
// dynamic acceptance gate (labels match the archived audit evidence).
func CanonicalProfiles() []Profile {
	return []Profile{
		{Name: "seed01", Cfg: Cfg(37, 62, 1, 3, 3, 121, 57, 2)},
		{Name: "seed02", Cfg: Cfg(82, 22, 3, 9, 4, 213, 50, 3)},
		{Name: "seed03", Cfg: Cfg(47, 38, 2, 28, 1, 203, 69, 4)},
		{Name: "seed04", Cfg: Cfg(99, 10, 9, 39, 2, 134, 4, 12)},
		{Name: "seed05", Cfg: Cfg(52, 29, 7, 24, 1, 75, 23, 2)},
		{Name: "seed06", Cfg: Cfg(85, 22, 2, 4, 4, 189, 34, 0)},
		{Name: "seed07", Cfg: Cfg(113, 32, 3, 9, 6, 23, 75, 9)},
		{Name: "seed08", Cfg: Cfg(109, 59, 6, 2, 4, 60, 53, 0)},
		{Name: "seed09", Cfg: Cfg(28, 83, 3, 0, 2, 20, 42, 9)},
		{Name: "seed10", Cfg: Cfg(36, 76, 12, 13, 5, 185, 6, 3)},
		{Name: "seed11", Cfg: Cfg(95, 37, 5, 37, 5, 26, 64, 4)},
		{Name: "seed12", Cfg: Cfg(112, 20, 2, 7, 4, 161, 95, 6)},
	}
}

// AdversarialProfiles cover defaults, zeros, negatives, clamping, tiny
// ceilings, huge pity and MaxInt overflow boundaries.
func AdversarialProfiles() []Profile {
	const maxInt = int(^uint(0) >> 1)
	return []Profile{
		{Name: "default", Cfg: DefaultConfig()},
		{Name: "zero", Cfg: Cfg(0, 0, 0, 0, 0, 0, 0, 0)},
		{Name: "negative", Cfg: Cfg(-5, -9, -3, -7, -2, -11, -13, -1)},
		{Name: "base-capped", Cfg: Cfg(150, 80, 10, 15, 2, 200, 50, 1)},
		{Name: "tiny-entropy", Cfg: Cfg(0, 100, 1, 1, 1, 1000, 100, 1)},
		{Name: "pity-huge", Cfg: Cfg(100, 100, 0, 0, 100000, 50, 100, 10)},
		{Name: "overflow-maxint", Cfg: Cfg(maxInt, maxInt, maxInt, maxInt, maxInt, maxInt, maxInt, 10)},
		{Name: "overflow-shift", Cfg: Cfg(1<<62, 1<<62, 1<<62, 1<<62, 1<<62, 1<<62, 1<<62, 10)},
	}
}

// Profiles returns every matrix row used by the in-repo differential tests.
func Profiles() []Profile {
	all := make([]Profile, 0, 20)
	all = append(all, CanonicalProfiles()...)
	all = append(all, AdversarialProfiles()...)
	return all
}

type sessionKey struct{ attacker, skill string }

// GenerateScript builds a deterministic adversarial operation script. The
// generator mixes normal monotonic segments, exact replays, stale/gap
// sequences, malformed and unknown identities, extreme damage, immunity
// toggles and EndSkill churn. Script-local sequence counters are reset when
// a session is closed, mirroring the contract's fresh-session rule.
func GenerateScript(seed int64, events int) []Op {
	rng := rand.New(rand.NewSource(seed))
	attackers := []string{"hero", "mage", "rogue"}
	targets := []string{"dummy", "warden", "ghost"}
	skills := []string{"cut", "kick", "spin", "blast"}
	ops := make([]Op, 0, events+40)

	for _, attackerID := range attackers {
		ops = append(ops, Op{Kind: OpRegisterAttacker, A: attackerID})
	}
	ops = append(ops,
		Op{Kind: OpRegisterAttacker, A: "hero"},
		Op{Kind: OpRegisterAttacker, A: "  "},
		Op{Kind: OpRegisterAttacker, A: ""},
	)
	for index, targetID := range targets {
		ops = append(ops, Op{Kind: OpRegisterTarget, A: targetID, Flag: index == 1})
	}
	ops = append(ops,
		Op{Kind: OpRegisterTarget, A: "dummy", Flag: false},
		Op{Kind: OpRegisterTarget, A: " "},
		Op{Kind: OpRegisterTarget, A: ""},
	)

	counter := map[sessionKey]int{}
	lastNormal := map[sessionKey]impl.CritHit{}
	pickAttacker := func() string { return attackers[rng.Intn(len(attackers))] }
	pickTarget := func() string { return targets[rng.Intn(len(targets))] }
	pickSkill := func() string { return skills[rng.Intn(len(skills))] }

	for event := 0; event < events; event++ {
		switch rng.Intn(100) {
		case 0, 1, 2, 3, 4:
			switch rng.Intn(3) {
			case 0:
				ops = append(ops, Op{Kind: OpSetImmune, A: pickTarget(), Flag: rng.Intn(2) == 0})
			case 1:
				attackerID, skill := pickAttacker(), pickSkill()
				ops = append(ops, Op{Kind: OpEndSkill, A: attackerID, B: skill})
				delete(counter, sessionKey{attackerID, skill})
				delete(lastNormal, sessionKey{attackerID, skill})
			case 2:
				ops = append(ops,
					Op{Kind: OpEndSkill, A: "ghost", B: "cut"},
					Op{Kind: OpEndSkill, A: "hero", B: ""},
				)
			}
		default:
			attackerID, targetID, skill := pickAttacker(), pickTarget(), pickSkill()
			key := sessionKey{attackerID, skill}
			mode := rng.Intn(100)
			hit := impl.CritHit{
				Attacker:   attackerID,
				Target:     targetID,
				Skill:      skill,
				BaseDamage: 1 + rng.Intn(2000),
			}
			switch {
			case mode < 55:
				counter[key]++
				hit.HitSeq = counter[key]
				lastNormal[key] = hit
			case mode < 70:
				if last, ok := lastNormal[key]; ok {
					hit = last
				} else {
					counter[key]++
					hit.HitSeq = counter[key]
					lastNormal[key] = hit
				}
			case mode < 82:
				base := counter[key]
				if base <= 1 {
					counter[key]++
					hit.HitSeq = counter[key]
					lastNormal[key] = hit
				} else {
					hit.HitSeq = 1 + rng.Intn(base-1)
				}
			case mode < 92:
				switch rng.Intn(8) {
				case 0:
					hit.Skill = ""
				case 1:
					hit.HitSeq = 0
				case 2:
					hit.HitSeq = -3
				case 3:
					hit.BaseDamage = 0
				case 4:
					hit.BaseDamage = -7
				case 5:
					hit.Attacker = ""
				case 6:
					hit.Target = "  "
				case 7:
					hit.Attacker = "unknown-" + fmt.Sprint(rng.Intn(5))
				}
			case mode < 97:
				hit.Target = "unknown-target"
			default:
				hit.BaseDamage = 1<<62 + rng.Intn(1000)
				counter[key]++
				hit.HitSeq = counter[key]
				lastNormal[key] = hit
			}
			ops = append(ops, Op{Kind: OpStrike, Hit: hit})
		}
	}
	return ops
}

// OpRecord is the complete observable state after one operation.
type OpRecord struct {
	Index    int
	Kind     OpKind
	Err      string
	Result   impl.CritResult
	Entropy  int
	EntErr   string
	Pity     int
	PityErr  string
	EndCount int
	EndErr   string
	Stats    impl.CritStats
	Steps    uint64
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// ApplyReal executes one op against the production resolver and records every
// observable the acceptance gate compares.
func ApplyReal(r *impl.CriticalHitEntropy, op Op) OpRecord {
	rec := OpRecord{Kind: op.Kind}
	switch op.Kind {
	case OpStrike:
		result, err := r.Strike(op.Hit)
		rec.Err = errText(err)
		rec.Result = result
		entropy, entropyErr := r.EntropyOf(op.Hit.Attacker)
		pity, pityErr := r.PityOf(op.Hit.Attacker)
		rec.Entropy, rec.EntErr = entropy, errText(entropyErr)
		rec.Pity, rec.PityErr = pity, errText(pityErr)
	case OpRegisterAttacker:
		rec.Err = errText(r.RegisterAttacker(op.A))
	case OpRegisterTarget:
		rec.Err = errText(r.RegisterTarget(op.A, op.Flag))
	case OpSetImmune:
		rec.Err = errText(r.SetTargetImmune(op.A, op.Flag))
	case OpEndSkill:
		count, err := r.EndSkill(op.A, op.B)
		rec.EndCount = count
		rec.EndErr = errText(err)
	}
	rec.Stats = r.Stats()
	rec.Steps = r.StepTraceCount()
	return rec
}

// ApplyOracle executes one op against the independent stepwise oracle.
func ApplyOracle(o *Oracle, op Op) OpRecord {
	rec := OpRecord{Kind: op.Kind}
	switch op.Kind {
	case OpStrike:
		result, err := o.Strike(op.Hit)
		rec.Err = errText(err)
		rec.Result = result
		entropy, entropyErr := o.EntropyOf(op.Hit.Attacker)
		pity, pityErr := o.PityOf(op.Hit.Attacker)
		rec.Entropy, rec.EntErr = entropy, errText(entropyErr)
		rec.Pity, rec.PityErr = pity, errText(pityErr)
	case OpRegisterAttacker:
		rec.Err = errText(o.RegisterAttacker(op.A))
	case OpRegisterTarget:
		rec.Err = errText(o.RegisterTarget(op.A, op.Flag))
	case OpSetImmune:
		rec.Err = errText(o.SetTargetImmune(op.A, op.Flag))
	case OpEndSkill:
		count, err := o.EndSkill(op.A, op.B)
		rec.EndCount = count
		rec.EndErr = errText(err)
	}
	rec.Stats = o.Stats()
	rec.Steps = o.Steps
	return rec
}

// Mismatch captures the first divergent operation with both observations.
type Mismatch struct {
	Index        int
	Op           Op
	Field        string
	Real         string
	Oracle       string
	RealRecord   OpRecord
	OracleRecord OpRecord
}

func compareRecords(index int, op Op, real, oracle OpRecord) *Mismatch {
	mm := func(field, got, want string) *Mismatch {
		return &Mismatch{
			Index: index, Op: op, Field: field,
			Real: got, Oracle: want,
			RealRecord: real, OracleRecord: oracle,
		}
	}
	if real.Err != oracle.Err {
		return mm("error", real.Err, oracle.Err)
	}
	switch op.Kind {
	case OpStrike:
		if !reflect.DeepEqual(real.Result, oracle.Result) {
			return mm("CritResult", fmt.Sprintf("%+v", real.Result), fmt.Sprintf("%+v", oracle.Result))
		}
		if real.Entropy != oracle.Entropy || real.EntErr != oracle.EntErr {
			return mm("EntropyOf", fmt.Sprintf("%d/%s", real.Entropy, real.EntErr), fmt.Sprintf("%d/%s", oracle.Entropy, oracle.EntErr))
		}
		if real.Pity != oracle.Pity || real.PityErr != oracle.PityErr {
			return mm("PityOf", fmt.Sprintf("%d/%s", real.Pity, real.PityErr), fmt.Sprintf("%d/%s", oracle.Pity, oracle.PityErr))
		}
	case OpEndSkill:
		if real.EndCount != oracle.EndCount || real.EndErr != oracle.EndErr {
			return mm("EndSkill", fmt.Sprintf("%d/%s", real.EndCount, real.EndErr), fmt.Sprintf("%d/%s", oracle.EndCount, oracle.EndErr))
		}
	}
	if !reflect.DeepEqual(real.Stats, oracle.Stats) {
		return mm("Stats", fmt.Sprintf("%+v", real.Stats), fmt.Sprintf("%+v", oracle.Stats))
	}
	if real.Steps != oracle.Steps {
		return mm("StepTraceCount", fmt.Sprintf("%d", real.Steps), fmt.Sprintf("%d", oracle.Steps))
	}
	return nil
}

// DiffReport summarizes one script differential run.
type DiffReport struct {
	Ops        int
	Mismatches int
	First      *Mismatch
}

// RunDiff runs one script against a fresh production resolver and a fresh
// oracle with the same normalized configuration and compares every
// observable after every operation.
func RunDiff(cfg impl.CritConfig, ops []Op) DiffReport {
	real := impl.NewCriticalHitEntropy(cfg)
	oracle := NewOracle(cfg)
	report := DiffReport{Ops: len(ops)}
	for index, op := range ops {
		realRecord := ApplyReal(real, op)
		oracleRecord := ApplyOracle(oracle, op)
		if mismatch := compareRecords(index, op, realRecord, oracleRecord); mismatch != nil {
			report.Mismatches++
			if report.First == nil {
				report.First = mismatch
			}
		}
	}
	return report
}

// RunScriptOn executes a script on an existing resolver and returns the
// per-operation records (used for snapshot continuation checks).
func RunScriptOn(real *impl.CriticalHitEntropy, ops []Op) []OpRecord {
	records := make([]OpRecord, 0, len(ops))
	for index, op := range ops {
		record := ApplyReal(real, op)
		record.Index = index
		records = append(records, record)
	}
	return records
}

// CompareRecordSlices compares two record streams element by element.
func CompareRecordSlices(ops []Op, got, want []OpRecord) []Mismatch {
	var mismatches []Mismatch
	if len(got) != len(want) {
		mismatches = append(mismatches, Mismatch{Field: "length", Real: fmt.Sprint(len(got)), Oracle: fmt.Sprint(len(want))})
		return mismatches
	}
	for index := range ops {
		if mismatch := compareRecords(index, ops[index], got[index], want[index]); mismatch != nil {
			mismatches = append(mismatches, *mismatch)
		}
	}
	return mismatches
}

// MatrixRow is one profile/seed script result.
type MatrixRow struct {
	Profile    string
	Seed       int64
	Events     int
	Ops        int
	Mismatches int
}

// MatrixReport aggregates a profile × seed differential matrix.
type MatrixReport struct {
	Scripts    int
	Events     int
	Ops        int
	Mismatches int
	First      *Mismatch
	Rows       []MatrixRow
}

// RunMatrix executes every profile with every seed at the given event count
// per generated script.
func RunMatrix(profiles []Profile, seeds []int64, eventsPerScript int) *MatrixReport {
	report := &MatrixReport{}
	for _, profile := range profiles {
		for _, seed := range seeds {
			ops := GenerateScript(seed, eventsPerScript)
			diff := RunDiff(profile.Cfg, ops)
			row := MatrixRow{
				Profile:    profile.Name,
				Seed:       seed,
				Events:     eventsPerScript,
				Ops:        len(ops),
				Mismatches: diff.Mismatches,
			}
			report.Rows = append(report.Rows, row)
			report.Scripts++
			report.Events += eventsPerScript
			report.Ops += len(ops)
			report.Mismatches += diff.Mismatches
			if report.First == nil && diff.First != nil {
				report.First = diff.First
			}
		}
	}
	return report
}
