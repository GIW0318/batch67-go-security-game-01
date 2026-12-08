package validation

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	impl "gsb/batch67-go-game-dev-16"
)

const validationMaxInt = int(^uint(0) >> 1)

func validationConfig() impl.StyleConfig {
	return impl.StyleConfig{
		DecayPerFrame:   10,
		MaxScore:        1000,
		GainCap:         100,
		RepeatStep:      5,
		RepeatFloor:     8,
		DiversityBonus:  5,
		DiversityWindow: 3,
		FallLine:        80,
		FallFrames:      2,
		Thresholds:      []int{0, 50, 100},
	}
}

func cloneConfig(cfg impl.StyleConfig) impl.StyleConfig {
	cfg.Thresholds = append([]int(nil), cfg.Thresholds...)
	return cfg
}

func settleHit(t *testing.T, m *impl.ComboStyleMeter, move string, base, sequence int) impl.StyleResult {
	t.Helper()
	result, err := m.Hit(move, base, sequence)
	if err != nil {
		t.Fatalf("Hit(%q, %d, %d): %v", move, base, sequence, err)
	}
	return result
}

func registerMove(t *testing.T, m *impl.ComboStyleMeter, move, category string) {
	t.Helper()
	if err := m.RegisterMove(move, category); err != nil {
		t.Fatalf("RegisterMove(%q, %q): %v", move, category, err)
	}
}

// oracle is deliberately a full-recompute model. It keeps the complete
// accepted-hit category history and rescans it for every operation instead of
// sharing the meter's incremental bookkeeping.
type oracle struct {
	cfg     impl.StyleConfig
	moves   map[string]string
	score   int
	rating  int
	fall    int
	frame   int
	lastSeq int
	history []string
	last    string
	hasLast bool
	stats   impl.StyleStats
}

func newOracle(cfg impl.StyleConfig) *oracle {
	return &oracle{cfg: cloneConfig(cfg), moves: make(map[string]string)}
}

func (o *oracle) register(move, category string) error {
	move = strings.TrimSpace(move)
	category = strings.TrimSpace(category)
	if move == "" || category == "" {
		return impl.ErrInvalidRequest
	}
	if _, exists := o.moves[move]; exists {
		return impl.ErrMoveExists
	}
	o.moves[move] = category
	o.stats.Moves++
	return nil
}

func (o *oracle) hit(move string, base, sequence int) (impl.StyleResult, error) {
	move = strings.TrimSpace(move)
	category, ok := o.moves[move]
	if move == "" {
		o.stats.Rejected++
		return impl.StyleResult{}, impl.ErrInvalidRequest
	}
	if !ok {
		o.stats.Rejected++
		return impl.StyleResult{}, impl.ErrMoveUnknown
	}
	if base <= 0 || sequence <= 0 {
		o.stats.Rejected++
		return impl.StyleResult{}, impl.ErrInvalidRequest
	}
	if sequence <= o.lastSeq {
		o.stats.Rejected++
		return impl.StyleResult{}, impl.ErrHitOrder
	}

	first := len(o.history) == 0
	o.stats.Hits++
	o.lastSeq = sequence

	run := 0
	for index := len(o.history) - 1; index >= 0 && o.history[index] == category; index-- {
		run++
	}
	penalty := satMul(nonNegative(o.cfg.RepeatStep), run)
	baseGain := base - penalty
	if floor := nonNegative(o.cfg.RepeatFloor); baseGain < floor {
		baseGain = floor
	}
	if baseGain < 0 {
		baseGain = 0
	}

	bonus := 0
	if o.cfg.DiversityWindow > 0 && o.cfg.DiversityBonus > 0 && !first {
		start := len(o.history) - o.cfg.DiversityWindow
		if start < 0 {
			start = 0
		}
		present := false
		for _, prior := range o.history[start:] {
			if prior == category {
				present = true
				break
			}
		}
		if !present {
			bonus = nonNegative(o.cfg.DiversityBonus)
		}
	}

	gain := satAdd(baseGain, bonus)
	if gain > o.cfg.GainCap {
		gain = o.cfg.GainCap
	}
	if gain < 0 {
		gain = 0
	}
	o.score = clampScore(o.cfg, satAdd(o.score, gain))

	beforeRating := o.rating
	target := ratingAt(o.cfg.Thresholds, o.score)
	promoted := target > o.rating
	if promoted {
		o.rating = target
		o.stats.Promotions++
	}

	o.history = append(o.history, category)
	o.last = move
	o.hasLast = true
	_ = beforeRating
	return impl.StyleResult{
		Score:          o.score,
		Rating:         o.rating,
		Gain:           gain,
		RepeatPenalty:  penalty,
		DiversityBonus: bonus,
		Promoted:       promoted,
		FallCounter:    o.fall,
	}, nil
}

func (o *oracle) damage(amount int) (impl.StyleResult, error) {
	if amount < 0 {
		return impl.StyleResult{}, impl.ErrInvalidRequest
	}
	o.stats.DamageEvents++
	if amount > 0 {
		o.score = clampScore(o.cfg, o.score-amount)
	}
	return o.result(false), nil
}

func (o *oracle) advance(frames int) (impl.StyleResult, error) {
	if frames < 0 {
		return impl.StyleResult{}, impl.ErrInvalidRequest
	}
	decay := nonNegative(o.cfg.DecayPerFrame)
	demoted := false
	for index := 0; index < frames; index++ {
		o.frame++
		o.stats.Frames++
		o.score = clampScore(o.cfg, o.score-decay)

		demoted = false
		if o.score < o.cfg.FallLine {
			o.fall++
			if o.cfg.FallFrames <= 0 || o.fall >= o.cfg.FallFrames {
				target := ratingAt(o.cfg.Thresholds, o.score)
				if target < o.rating {
					o.rating = target
					o.stats.Demotions++
					demoted = true
				}
				o.fall = 0
			}
		} else {
			o.fall = 0
		}
		o.lastSeq = 0
	}
	return o.result(demoted), nil
}

func (o *oracle) result(demoted bool) impl.StyleResult {
	return impl.StyleResult{
		Score:       o.score,
		Rating:      o.rating,
		Demoted:     demoted,
		FallCounter: o.fall,
	}
}

func clampScore(cfg impl.StyleConfig, candidate int) int {
	if candidate < 0 {
		candidate = 0
	}
	if cfg.MaxScore > 0 && candidate > cfg.MaxScore {
		return cfg.MaxScore
	}
	if cfg.MaxScore <= 0 {
		return 0
	}
	return candidate
}

func ratingAt(thresholds []int, score int) int {
	rating := 0
	for index, threshold := range thresholds {
		if threshold <= score && index > rating {
			rating = index
		}
	}
	return rating
}

func nonNegative(value int) int {
	if value < 0 {
		return 0
	}
	return value
}

func satAdd(left, right int) int {
	if right > validationMaxInt-left {
		return validationMaxInt
	}
	return left + right
}

func satMul(left, right int) int {
	if left <= 0 || right <= 0 {
		return 0
	}
	if left > validationMaxInt/right {
		return validationMaxInt
	}
	return left * right
}

func compareResults(t *testing.T, context string, real, brute impl.StyleResult) {
	t.Helper()
	if real != brute {
		t.Fatalf("%s result mismatch:\n real=%+v\n brute=%+v", context, real, brute)
	}
}

type trigger struct {
	Kind  string
	Frame int
	From  int
	To    int
	Score int
	Step  int
}

func recordTrigger(triggers *[]trigger, result impl.StyleResult, frame, from, step int) {
	if result.Promoted {
		*triggers = append(*triggers, trigger{Kind: "promote", Frame: frame, From: from, To: result.Rating, Score: result.Score, Step: step})
	}
	if result.Demoted {
		*triggers = append(*triggers, trigger{Kind: "demote", Frame: frame, From: from, To: result.Rating, Score: result.Score, Step: step})
	}
}

func TestObservedScoreWriteBudgetAndConstantHitSteps(t *testing.T) {
	tests := []struct {
		name       string
		hits       int
		frames     int
		categories bool
	}{
		{name: "single-category-64", hits: 64, frames: 1},
		{name: "multi-category-64", hits: 64, frames: 1, categories: true},
		{name: "decay-batch-four-frames", hits: 64, frames: 4, categories: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			m := impl.NewComboStyleMeter(validationConfig())
			registerMove(t, m, "jab", "strike")
			moves := []string{"jab"}
			if test.categories {
				registerMove(t, m, "kick", "kick")
				registerMove(t, m, "sweep", "sweep")
				registerMove(t, m, "throw", "throw")
				moves = []string{"jab", "kick", "sweep", "throw"}
			}
			for index := 0; index < test.hits; index++ {
				settleHit(t, m, moves[index%len(moves)], 20, index+1)
			}
			if _, err := m.AdvanceFrame(test.frames); err != nil {
				t.Fatalf("AdvanceFrame(%d): %v", test.frames, err)
			}
			metrics := m.RuntimeMetrics()
			wantWrites := uint64(test.hits + test.frames)
			if metrics.ScoreWrites != wantWrites {
				t.Fatalf("score writes=%d want=%d", metrics.ScoreWrites, wantWrites)
			}
			if metrics.ScoreWrites > 128 {
				t.Fatalf("score writes=%d exceed 128 budget", metrics.ScoreWrites)
			}
			if metrics.HitSettles != uint64(test.hits) {
				t.Fatalf("hit settles=%d want=%d", metrics.HitSettles, test.hits)
			}
			if metrics.FrameSettles != uint64(test.frames) {
				t.Fatalf("frame settles=%d want=%d", metrics.FrameSettles, test.frames)
			}
			t.Logf("RUNTIME_WRITES scenario=%s hits=%d frames=%d writes=%d hitSettles=%d frameSettles=%d budget=128", test.name, test.hits, test.frames, metrics.ScoreWrites, metrics.HitSettles, metrics.FrameSettles)
		})
	}

	for _, count := range []int{1, 64, 256, 1024} {
		t.Run(fmt.Sprintf("scale-%d", count), func(t *testing.T) {
			m := impl.NewComboStyleMeter(validationConfig())
			registerMove(t, m, "jab", "strike")
			for index := 0; index < count; index++ {
				settleHit(t, m, "jab", 20, index+1)
			}
			if _, err := m.AdvanceFrame(1); err != nil {
				t.Fatalf("AdvanceFrame: %v", err)
			}
			metrics := m.RuntimeMetrics()
			if metrics.ScoreWrites != uint64(count+1) {
				t.Fatalf("scale=%d writes=%d want=%d", count, metrics.ScoreWrites, count+1)
			}
			if metrics.HitSettles != uint64(count) {
				t.Fatalf("scale=%d hit settles=%d want=%d", count, metrics.HitSettles, count)
			}
			t.Logf("RUNTIME_SCALE n=%d writes=%d perHitWrites=1 hitSettles=%d", count, metrics.ScoreWrites, metrics.HitSettles)
		})
	}
}

func TestObservedPerFrameRecomputeHasZeroTriggerFrameDrift(t *testing.T) {
	cfg := validationConfig()
	cfg.DecayPerFrame = 25
	cfg.GainCap = 200
	cfg.RepeatStep = 0
	cfg.Thresholds = []int{0, 50, 100}

	real := impl.NewComboStyleMeter(cfg)
	brute := newOracle(cfg)
	registerMove(t, real, "jab", "strike")
	_ = brute.register("jab", "strike")

	var realTriggers, bruteTriggers []trigger
	frame := 0
	first, err := real.Hit("jab", 120, 1)
	if err != nil {
		t.Fatal(err)
	}
	bruteFirst, _ := brute.hit("jab", 120, 1)
	compareResults(t, "big-hit", first, bruteFirst)
	recordTrigger(&realTriggers, first, frame, 0, 1)
	recordTrigger(&bruteTriggers, bruteFirst, frame, 0, 1)
	t.Logf("FRAME_SAMPLE frame=%d score=%d rating=%d fallCounter=%d promoted=%v demoted=%v", frame, first.Score, first.Rating, first.FallCounter, first.Promoted, first.Demoted)

	for index := 0; index < 3; index++ {
		frame++
		realResult, err := real.AdvanceFrame(1)
		if err != nil {
			t.Fatal(err)
		}
		bruteResult, _ := brute.advance(1)
		compareResults(t, fmt.Sprintf("frame-%d", frame), realResult, bruteResult)
		recordTrigger(&realTriggers, realResult, frame, 2, index+2)
		recordTrigger(&bruteTriggers, bruteResult, frame, 2, index+2)
		t.Logf("FRAME_SAMPLE frame=%d score=%d rating=%d fallCounter=%d promoted=%v demoted=%v", frame, realResult.Score, realResult.Rating, realResult.FallCounter, realResult.Promoted, realResult.Demoted)
	}
	if !reflect.DeepEqual(realTriggers, bruteTriggers) {
		t.Fatalf("trigger mismatch:\n real=%+v\n brute=%+v", realTriggers, bruteTriggers)
	}
	if len(realTriggers) != 2 || realTriggers[1].Frame != 3 {
		t.Fatalf("triggers=%+v want promotion frame0 and demotion frame3", realTriggers)
	}
	t.Logf("PER_FRAME_TRIGGERS promotionFrame=%d demotionFrame=%d", realTriggers[0].Frame, realTriggers[1].Frame)

	batch := impl.NewComboStyleMeter(cfg)
	registerMove(t, batch, "jab", "strike")
	settleHit(t, batch, "jab", 120, 1)
	batchResult, err := batch.AdvanceFrame(3)
	if err != nil {
		t.Fatal(err)
	}
	expected := impl.StyleResult{Score: 45, Rating: 0, Demoted: true, FallCounter: 0}
	compareResults(t, "batch-three", batchResult, expected)
	metrics := batch.RuntimeMetrics()
	if metrics.ScoreWrites != 4 || metrics.FrameSettles != 3 {
		t.Fatalf("batch metrics=%+v want 1 hit + 3 frame writes", metrics)
	}
	t.Logf("BATCH_CADENCE score=%d rating=%d demoted=%v writes=%d", batchResult.Score, batchResult.Rating, batchResult.Demoted, metrics.ScoreWrites)
}

type randomOp struct {
	kind     byte
	move     string
	base     int
	sequence int
	frames   int
	amount   int
}

func TestObservedRandomDifferentialTriggerMatrix(t *testing.T) {
	for seed := int64(1); seed <= 60; seed++ {
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			cfg := randomConfig(rng)
			real := impl.NewComboStyleMeter(cfg)
			brute := newOracle(cfg)

			names := []string{"a", "b", "c", "d", "e"}
			categories := []string{"alpha", "beta", "gamma"}
			for index, name := range names {
				category := categories[index%len(categories)]
				registerMove(t, real, name, category)
				if err := brute.register(name, category); err != nil {
					t.Fatal(err)
				}
			}

			var realTriggers, bruteTriggers []trigger
			frame := 0
			sequence := 0
			for step := 0; step < 80; step++ {
				switch rng.Intn(10) {
				case 0, 1, 2, 3, 4, 5:
					sequence++
					op := randomOp{
						kind:     'h',
						move:     names[rng.Intn(len(names))],
						base:     1 + rng.Intn(90),
						sequence: sequence,
					}
					before := real.Rating()
					realResult, realErr := real.Hit(op.move, op.base, op.sequence)
					bruteResult, bruteErr := brute.hit(op.move, op.base, op.sequence)
					compareErrors(t, fmt.Sprintf("seed=%d step=%d hit", seed, step), realErr, bruteErr)
					if realErr == nil {
						compareResults(t, fmt.Sprintf("seed=%d step=%d hit", seed, step), realResult, bruteResult)
						recordTrigger(&realTriggers, realResult, frame, before, step)
						recordTrigger(&bruteTriggers, bruteResult, frame, before, step)
					}
				case 6, 7:
					frames := 1 + rng.Intn(4)
					for index := 0; index < frames; index++ {
						frame++
						sequence = 0
						before := real.Rating()
						realResult, realErr := real.AdvanceFrame(1)
						bruteResult, bruteErr := brute.advance(1)
						compareErrors(t, fmt.Sprintf("seed=%d step=%d frame", seed, step), realErr, bruteErr)
						compareResults(t, fmt.Sprintf("seed=%d step=%d frame%d", seed, step, frame), realResult, bruteResult)
						recordTrigger(&realTriggers, realResult, frame, before, step)
						recordTrigger(&bruteTriggers, bruteResult, frame, before, step)
					}
				case 8:
					amount := rng.Intn(160)
					realResult, realErr := real.TakeDamage(amount)
					bruteResult, bruteErr := brute.damage(amount)
					compareErrors(t, fmt.Sprintf("seed=%d step=%d damage", seed, step), realErr, bruteErr)
					compareResults(t, fmt.Sprintf("seed=%d step=%d damage", seed, step), realResult, bruteResult)
				case 9:
					sequence++
					duplicate := randomOp{move: names[rng.Intn(len(names))], base: 1 + rng.Intn(90), sequence: sequence - rng.Intn(sequence+1)}
					realResult, realErr := real.Hit(duplicate.move, duplicate.base, duplicate.sequence)
					bruteResult, bruteErr := brute.hit(duplicate.move, duplicate.base, duplicate.sequence)
					compareErrors(t, fmt.Sprintf("seed=%d step=%d duplicate", seed, step), realErr, bruteErr)
					if realErr == nil {
						compareResults(t, fmt.Sprintf("seed=%d step=%d duplicate", seed, step), realResult, bruteResult)
					}
				}

				if real.Score() != brute.score || real.Rating() != brute.rating {
					t.Fatalf("seed=%d step=%d state mismatch real=%d/%d brute=%d/%d", seed, step, real.Score(), real.Rating(), brute.score, brute.rating)
				}
				if real.Stats() != brute.stats {
					t.Fatalf("seed=%d step=%d stats mismatch real=%+v brute=%+v", seed, step, real.Stats(), brute.stats)
				}
			}
			if !reflect.DeepEqual(realTriggers, bruteTriggers) {
				t.Fatalf("seed=%d trigger mismatch:\n real=%+v\n brute=%+v", seed, realTriggers, bruteTriggers)
			}
			t.Logf("RANDOM_DIFFERENTIAL seed=%d triggers=%d frameMismatch=0", seed, len(realTriggers))
		})
	}
}

func randomConfig(rng *rand.Rand) impl.StyleConfig {
	levels := 2 + rng.Intn(4)
	thresholds := make([]int, levels)
	next := 0
	for index := range thresholds {
		if index == 0 {
			thresholds[index] = 0
			continue
		}
		next += 20 + rng.Intn(80)
		thresholds[index] = next
	}
	return impl.StyleConfig{
		DecayPerFrame:   rng.Intn(35),
		MaxScore:        next + 100 + rng.Intn(400),
		GainCap:         10 + rng.Intn(160),
		RepeatStep:      rng.Intn(20),
		RepeatFloor:     rng.Intn(18),
		DiversityBonus:  rng.Intn(20),
		DiversityWindow: rng.Intn(7),
		FallLine:        30 + rng.Intn(220),
		FallFrames:      1 + rng.Intn(5),
		Thresholds:      thresholds,
	}
}

func compareErrors(t *testing.T, context string, real, brute error) {
	t.Helper()
	if real == nil && brute == nil {
		return
	}
	if real != nil && brute != nil {
		if errors.Is(real, brute) || errors.Is(brute, real) {
			return
		}
	}
	t.Fatalf("%s error mismatch real=%v brute=%v", context, real, brute)
}

func TestObservedSnapshotRoundTripCorruptionAndFrameCursor(t *testing.T) {
	cfg := validationConfig()
	cfg.DecayPerFrame = 25
	cfg.FallFrames = 2
	cfg.RepeatStep = 0
	cfg.GainCap = 200
	m := impl.NewComboStyleMeter(cfg)
	registerMove(t, m, "jab", "strike")
	settleHit(t, m, "jab", 120, 1)
	if _, err := m.AdvanceFrame(2); err != nil {
		t.Fatal(err)
	}
	snapshot, err := m.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := impl.NewComboStyleMeter(cfg)
	if err := restored.Restore(snapshot); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if restored.Score() != m.Score() || restored.Rating() != m.Rating() || restored.Stats() != m.Stats() {
		t.Fatalf("snapshot state mismatch")
	}
	demote, err := restored.AdvanceFrame(1)
	if err != nil || !demote.Demoted {
		t.Fatalf("restored fall counter did not demote: result=%+v err=%v", demote, err)
	}

	cursor := impl.NewComboStyleMeter(cfg)
	registerMove(t, cursor, "jab", "strike")
	settleHit(t, cursor, "jab", 10, 5)
	cursorSnapshot, err := cursor.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	cursorRestored := impl.NewComboStyleMeter(cfg)
	if err := cursorRestored.Restore(cursorSnapshot); err != nil {
		t.Fatal(err)
	}
	if _, err := cursorRestored.Hit("jab", 10, 5); !errors.Is(err, impl.ErrHitOrder) {
		t.Fatalf("restored cursor duplicate error=%v want ErrHitOrder", err)
	}
	if _, err := cursorRestored.Hit("jab", 10, 6); err != nil {
		t.Fatalf("restored cursor should accept seq 6: %v", err)
	}

	invalid := map[string]any{}
	if err := json.Unmarshal(snapshot, &invalid); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(map[string]any){
		"bad-marker":           func(m map[string]any) { m["marker"] = "wrong" },
		"negative-fall":        func(m map[string]any) { m["fallCounter"] = -1 },
		"rating-out-of-bounds": func(m map[string]any) { m["rating"] = 99 },
		"moves-count":          func(m map[string]any) { m["stats"].(map[string]any)["Moves"] = 99 },
	} {
		payload := cloneAnyMap(invalid)
		mutate(payload)
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		live := impl.NewComboStyleMeter(cfg)
		registerMove(t, live, "jab", "strike")
		settleHit(t, live, "jab", 30, 1)
		if err := live.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("%s restore error=%v want ErrBadSnapshot", name, err)
		}
		if live.Score() != 30 || live.Stats().Hits != 1 {
			t.Fatalf("%s corrupted restore mutated live state: score=%d stats=%+v", name, live.Score(), live.Stats())
		}
	}
	for _, data := range [][]byte{nil, []byte{}, []byte(`not-json`), []byte(`{}`)} {
		live := impl.NewComboStyleMeter(cfg)
		if err := live.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%q) error=%v want ErrBadSnapshot", data, err)
		}
	}
}

func cloneAnyMap(source map[string]any) map[string]any {
	cloned := make(map[string]any, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}

func TestObservedBoundaryCases(t *testing.T) {
	t.Run("zero-config", func(t *testing.T) {
		m := impl.NewComboStyleMeter(impl.StyleConfig{})
		registerMove(t, m, "jab", "strike")
		result := settleHit(t, m, "jab", 1, 1)
		if result.Score != 0 || result.Rating != 0 {
			t.Fatalf("zero config hit=%+v want score/rating zero", result)
		}
		if _, err := m.AdvanceFrame(2); err != nil {
			t.Fatalf("zero config advance: %v", err)
		}
		data, err := m.Snapshot()
		if err != nil {
			t.Fatalf("zero config snapshot: %v", err)
		}
		if err := impl.NewComboStyleMeter(impl.StyleConfig{}).Restore(data); err != nil {
			t.Fatalf("zero config restore: %v", err)
		}
	})

	t.Run("max-int-arithmetic", func(t *testing.T) {
		cfg := impl.StyleConfig{
			DecayPerFrame:   validationMaxInt,
			MaxScore:        validationMaxInt,
			GainCap:         validationMaxInt,
			RepeatStep:      validationMaxInt,
			RepeatFloor:     0,
			DiversityBonus:  validationMaxInt,
			DiversityWindow: 1,
			FallLine:        0,
			FallFrames:      1,
			Thresholds:      []int{0, validationMaxInt},
		}
		m := impl.NewComboStyleMeter(cfg)
		registerMove(t, m, "jab", "strike")
		first := settleHit(t, m, "jab", validationMaxInt, 1)
		if first.Score != validationMaxInt {
			t.Fatalf("maxint first score=%d want MaxInt", first.Score)
		}
		second := settleHit(t, m, "jab", validationMaxInt, 2)
		if second.Score < 0 {
			t.Fatalf("maxint second score overflowed: %d", second.Score)
		}
		if _, err := m.TakeDamage(validationMaxInt); err != nil {
			t.Fatalf("maxint damage: %v", err)
		}
		if _, err := m.AdvanceFrame(1); err != nil {
			t.Fatalf("maxint advance: %v", err)
		}
	})

	t.Run("registration-and-damage-edges", func(t *testing.T) {
		m := impl.NewComboStyleMeter(validationConfig())
		if err := m.RegisterMove(" ", "strike"); !errors.Is(err, impl.ErrInvalidRequest) {
			t.Fatalf("blank move error=%v", err)
		}
		registerMove(t, m, "  jab  ", " strike ")
		if category, ok := m.LookupMove("jab"); !ok || category != "strike" {
			t.Fatalf("trimmed lookup=%q/%v", category, ok)
		}
		if err := m.RegisterMove("jab", "kick"); !errors.Is(err, impl.ErrMoveExists) {
			t.Fatalf("duplicate error=%v", err)
		}
		settleHit(t, m, "jab", 50, 1)
		zero, err := m.TakeDamage(0)
		if err != nil || zero.Score != 50 {
			t.Fatalf("zero damage result=%+v err=%v", zero, err)
		}
		before := m.Stats()
		if _, err := m.TakeDamage(-1); !errors.Is(err, impl.ErrInvalidRequest) {
			t.Fatalf("negative damage error=%v", err)
		}
		if m.Stats().DamageEvents != before.DamageEvents {
			t.Fatalf("negative damage changed counter: %+v -> %+v", before, m.Stats())
		}
	})

	t.Run("frame-sequence-reset", func(t *testing.T) {
		m := impl.NewComboStyleMeter(validationConfig())
		registerMove(t, m, "jab", "strike")
		settleHit(t, m, "jab", 10, 5)
		if _, err := m.Hit("jab", 10, 4); !errors.Is(err, impl.ErrHitOrder) {
			t.Fatalf("out-of-order error=%v", err)
		}
		if _, err := m.AdvanceFrame(1); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Hit("jab", 10, 1); err != nil {
			t.Fatalf("new frame seq=1 rejected: %v", err)
		}
	})

	t.Run("config-copy", func(t *testing.T) {
		cfg := validationConfig()
		m := impl.NewComboStyleMeter(cfg)
		cfg.Thresholds[0] = 999
		got := m.Config()
		if got.Thresholds[0] != 0 {
			t.Fatalf("constructor retained caller thresholds: %v", got.Thresholds)
		}
		got.Thresholds[1] = 777
		if m.Config().Thresholds[1] != 50 {
			t.Fatalf("Config exposed mutable thresholds: %v", m.Config().Thresholds)
		}
	})
}

func TestObservedConcurrentStressAndLeak(t *testing.T) {
	cfg := validationConfig()
	cfg.MaxScore = 10000
	cfg.GainCap = 200
	cfg.FallFrames = 100
	cfg.Thresholds = []int{0, 100000}
	m := impl.NewComboStyleMeter(cfg)
	for index, category := range []string{"strike", "kick", "sweep", "throw"} {
		registerMove(t, m, fmt.Sprintf("move-%d", index), category)
	}
	seedSnapshot, err := m.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	beforeGoroutines := runtime.NumGoroutine()
	var stop atomic.Bool
	var accepted atomic.Uint64
	var rejected atomic.Uint64
	var snapshots atomic.Uint64
	errCh := make(chan error, 32)
	var wg sync.WaitGroup
	workerID := 0

	spawn := func(worker func(seed int)) {
		workerID++
		seed := workerID
		wg.Add(1)
		go func() {
			defer wg.Done()
			worker(seed)
		}()
	}

	for worker := 0; worker < 12; worker++ {
		spawn(func(seed int) {
			rng := rand.New(rand.NewSource(int64(seed + 1)))
			for index := 0; !stop.Load(); index++ {
				result, err := m.Hit(fmt.Sprintf("move-%d", rng.Intn(4)), 5+rng.Intn(40), index+1)
				switch {
				case err == nil:
					if result.Score < 0 || result.Score > cfg.MaxScore {
						errCh <- fmt.Errorf("score invariant result=%+v", result)
						return
					}
					accepted.Add(1)
				case errors.Is(err, impl.ErrHitOrder):
					rejected.Add(1)
				default:
					errCh <- fmt.Errorf("unexpected hit error: %w", err)
					return
				}
			}
		})
	}
	for worker := 0; worker < 8; worker++ {
		spawn(func(seed int) {
			for !stop.Load() {
				if _, err := m.AdvanceFrame(1 + seed%2); err != nil {
					errCh <- fmt.Errorf("advance: %w", err)
					return
				}
			}
		})
	}
	for worker := 0; worker < 4; worker++ {
		spawn(func(seed int) {
			for !stop.Load() {
				if _, err := m.TakeDamage(1 + seed%25); err != nil {
					errCh <- fmt.Errorf("damage: %w", err)
					return
				}
			}
		})
	}
	for worker := 0; worker < 4; worker++ {
		spawn(func(seed int) {
			for !stop.Load() {
				data, err := m.Snapshot()
				if err != nil {
					errCh <- fmt.Errorf("snapshot: %w", err)
					return
				}
				if len(data) == 0 {
					errCh <- fmt.Errorf("empty snapshot")
					return
				}
				if seed == 0 && snapshots.Load()%20 == 0 {
					if err := m.Restore(seedSnapshot); err != nil {
						errCh <- fmt.Errorf("restore: %w", err)
						return
					}
				}
				snapshots.Add(1)
			}
		})
	}
	for worker := 0; worker < 4; worker++ {
		spawn(func(seed int) {
			for !stop.Load() {
				_ = m.Score()
				_ = m.Rating()
				_ = m.Stats()
				_, _ = m.RecentMove()
			}
		})
	}

	time.Sleep(300 * time.Millisecond)
	stop.Store(true)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	if m.Score() < 0 || m.Score() > cfg.MaxScore {
		t.Fatalf("final score invariant failed: %d", m.Score())
	}
	if rating := m.Rating(); rating < 0 || rating >= len(cfg.Thresholds) {
		t.Fatalf("final rating invariant failed: %d", rating)
	}
	stats := m.Stats()
	if stats.Frames <= 0 || stats.DamageEvents <= 0 {
		t.Fatalf("stress did not exercise all paths: %+v", stats)
	}
	if accepted.Load() == 0 || rejected.Load() == 0 || snapshots.Load() == 0 {
		t.Fatalf("stress counters accepted=%d rejected=%d snapshots=%d", accepted.Load(), rejected.Load(), snapshots.Load())
	}

	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	afterGoroutines := runtime.NumGoroutine()
	if afterGoroutines > beforeGoroutines+2 {
		t.Fatalf("goroutine leak before=%d after=%d", beforeGoroutines, afterGoroutines)
	}
	t.Logf("CONCURRENCY_STRESS accepted=%d rejected=%d snapshots=%d frames=%d damage=%d goroutines=%d->%d", accepted.Load(), rejected.Load(), snapshots.Load(), stats.Frames, stats.DamageEvents, beforeGoroutines, afterGoroutines)
}

func BenchmarkObservedHit64(b *testing.B) {
	cfg := validationConfig()
	for iteration := 0; iteration < b.N; iteration++ {
		m := impl.NewComboStyleMeter(cfg)
		_ = m.RegisterMove("jab", "strike")
		for index := 0; index < 64; index++ {
			_, _ = m.Hit("jab", 20, index+1)
		}
	}
}

func BenchmarkObservedFrame64(b *testing.B) {
	cfg := validationConfig()
	m := impl.NewComboStyleMeter(cfg)
	_ = m.RegisterMove("jab", "strike")
	for index := 0; index < 64; index++ {
		_, _ = m.Hit("jab", 20, index+1)
	}
	b.ResetTimer()
	for iteration := 0; iteration < b.N; iteration++ {
		_, _ = m.AdvanceFrame(64)
	}
}
