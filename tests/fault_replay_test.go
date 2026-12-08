package task

import (
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"testing"
	"time"

	impl "gsb/batch67-go-game-av-01"
)

type faultOutput struct {
	Slot     int
	FrameNum uint64
	POC      int
}

type faultScenarioResult struct {
	Outputs      []faultOutput
	Recoveries   int
	MaxRecovery  time.Duration
	FinalStats   impl.DpbStats
	FinalSlots   []impl.SlotState
	FinalGaps    []impl.GapRecord
	FinalInvalid []int
	FinalWaiting bool
	FinalCursor  uint64
}

func faultConfig() impl.DpbConfig {
	return impl.DpbConfig{
		Slots:        12,
		FrameNumBits: 16,
		MaxGap:       3,
		MaxConceal:   3,
	}
}

func compareChainState(a, b *impl.DpbRefChain, context string) {
	if !reflect.DeepEqual(a.Slots(), b.Slots()) {
		panicf("%s slots diverged:\nA=%+v\nB=%+v", context, a.Slots(), b.Slots())
	}
	if !reflect.DeepEqual(a.Gaps(), b.Gaps()) {
		panicf("%s gaps diverged: %+v vs %+v", context, a.Gaps(), b.Gaps())
	}
	if !reflect.DeepEqual(a.InvalidSubtree(), b.InvalidSubtree()) {
		panicf("%s invalid subtree diverged: %v vs %v", context, a.InvalidSubtree(), b.InvalidSubtree())
	}
	if a.Stats() != b.Stats() {
		panicf("%s stats diverged: %+v vs %+v", context, a.Stats(), b.Stats())
	}
	if a.WaitingForKey() != b.WaitingForKey() || a.NextFrameNum() != b.NextFrameNum() {
		panicf("%s phase diverged waiting=%v/%v cursor=%d/%d",
			context, a.WaitingForKey(), b.WaitingForKey(), a.NextFrameNum(), b.NextFrameNum())
	}
}

func drainFaultPair(a, b *impl.DpbRefChain) []faultOutput {
	var outputs []faultOutput
	for {
		slotA, okA := a.NextOutput()
		slotB, okB := b.NextOutput()
		if okA != okB || slotA != slotB {
			panicf("NextOutput divergence: (%d,%v) vs (%d,%v)", slotA, okA, slotB, okB)
		}
		if !okA {
			break
		}
		stateA, ok := a.Slot(slotA)
		if !ok {
			panicf("chain A missing output slot %d", slotA)
		}
		stateB, ok := b.Slot(slotB)
		if !ok {
			panicf("chain B missing output slot %d", slotB)
		}
		if !reflect.DeepEqual(stateA, stateB) {
			panicf("output state divergence for slot %d: %+v vs %+v", slotA, stateA, stateB)
		}
		outputs = append(outputs, faultOutput{
			Slot: stateA.Slot, FrameNum: stateA.FrameNum, POC: stateA.POC,
		})
		if err := a.ReleaseOutput(slotA); err != nil {
			panicf("release A %d: %v", slotA, err)
		}
		if err := b.ReleaseOutput(slotB); err != nil {
			panicf("release B %d: %v", slotB, err)
		}
	}
	return outputs
}

func runFaultScenario(seed int64, steps int) faultScenarioResult {
	rng := rand.New(rand.NewSource(seed))
	a := impl.NewDpbRefChain(faultConfig())
	b := impl.NewDpbRefChain(faultConfig())
	result := faultScenarioResult{}
	var recoveryStart time.Time
	recoveryPending := false

	for step := 0; step < steps; step++ {
		if a.WaitingForKey() {
			keyNum := uint64(seed+int64(step)*17) & 0xffff
			spec := impl.FrameSpec{FrameNum: keyNum, POC: step, KeyFrame: true}
			start := time.Now()
			reportA, errA := a.Decode(spec)
			reportB, errB := b.Decode(spec)
			elapsed := time.Since(start)
			if errA != nil || errB != nil {
				panicf("seed %d step %d recovery key failed: %v / %v", seed, step, errA, errB)
			}
			if !reflect.DeepEqual(reportA, reportB) {
				panicf("seed %d recovery reports diverged: %+v vs %+v", seed, reportA, reportB)
			}
			if recoveryPending {
				wait := time.Since(recoveryStart)
				if wait > result.MaxRecovery {
					result.MaxRecovery = wait
				}
				result.Recoveries++
				recoveryPending = false
			}
			if elapsed > result.MaxRecovery {
				result.MaxRecovery = elapsed
			}
			result.Outputs = append(result.Outputs, drainFaultPair(a, b)...)
			compareChainState(a, b, "recovery")
			continue
		}

		command := rng.Intn(100)
		if command < 18 {
			slot := rng.Intn(16)
			reference := rng.Intn(2) == 0
			errA := a.MarkReference(slot, reference)
			errB := b.MarkReference(slot, reference)
			if (errA == nil) != (errB == nil) || (errA != nil && errB != nil && errA.Error() != errB.Error()) {
				panicf("seed %d step %d MarkReference divergence: %v / %v", seed, step, errA, errB)
			}
			compareChainState(a, b, "mark")
			continue
		}
		if command < 28 {
			_ = a.Stats()
			_ = b.Stats()
			_ = a.Slots()
			_ = b.Slots()
			_ = a.Gaps()
			_ = b.Gaps()
			_ = a.InvalidSubtree()
			_ = b.InvalidSubtree()
			continue
		}

		cursor := a.NextFrameNum()
		var frameNum uint64
		switch rng.Intn(10) {
		case 0:
			frameNum = cursor
		case 1:
			frameNum = (cursor + uint64(1+rng.Intn(2))) & 0xffff
		case 2:
			frameNum = (cursor + uint64(4+rng.Intn(8))) & 0xffff
		case 3:
			frameNum = (cursor + 0xffff) & 0xffff
		default:
			frameNum = (cursor + 1) & 0xffff
		}
		spec := impl.FrameSpec{
			FrameNum: frameNum,
			POC:      rng.Intn(41) - 20,
			KeyFrame: step == 0 || rng.Intn(37) == 0,
		}
		if spec.KeyFrame {
			spec.FrameNum = uint64(rng.Intn(65536))
		} else {
			switch rng.Intn(10) {
			case 0:
				spec.Refs = nil
			case 1:
				spec.Refs = []int{0}
			case 2:
				spec.Refs = []int{1}
			case 3:
				spec.Refs = []int{rng.Intn(32) - 1}
			case 4:
				spec.Refs = []int{99 + rng.Intn(8)}
			default:
				occupied := a.Slots()
				if len(occupied) > 0 {
					chosen := occupied[rng.Intn(len(occupied))]
					spec.Refs = []int{chosen.Slot}
				}
			}
		}

		reportA, errA := a.Decode(spec)
		reportB, errB := b.Decode(spec)
		if (errA == nil) != (errB == nil) {
			panicf("seed %d step %d error presence diverged: A=%v B=%v", seed, step, errA, errB)
		}
		if errA != nil && errB != nil && errA.Error() != errB.Error() {
			panicf("seed %d step %d error divergence: %v / %v", seed, step, errA, errB)
		}
		if !reflect.DeepEqual(reportA, reportB) {
			panicf("seed %d step %d report divergence: %+v vs %+v spec=%+v", seed, step, reportA, reportB, spec)
		}
		if isRecoveryFault(errA) {
			recoveryStart = time.Now()
			recoveryPending = true
		}
		result.Outputs = append(result.Outputs, drainFaultPair(a, b)...)
		compareChainState(a, b, "decode")
	}

	result.FinalStats = a.Stats()
	result.FinalSlots = a.Slots()
	result.FinalGaps = a.Gaps()
	result.FinalInvalid = a.InvalidSubtree()
	result.FinalWaiting = a.WaitingForKey()
	result.FinalCursor = a.NextFrameNum()
	return result
}

func isRecoveryFault(err error) bool {
	return errors.Is(err, impl.ErrGapTooLarge) ||
		errors.Is(err, impl.ErrConcealLimit) ||
		errors.Is(err, impl.ErrSlotsExhausted)
}

func panicf(format string, args ...any) {
	panic(fmt.Sprintf(format, args...))
}

func TestFaultInjectionReplayDeterministicAndRecovers(t *testing.T) {
	var maxRecovery time.Duration
	totalRecoveries := 0
	for seed := int64(1); seed <= 96; seed++ {
		first := runFaultScenario(seed, 180)
		second := runFaultScenario(seed, 180)
		if !reflect.DeepEqual(first.Outputs, second.Outputs) {
			panicf("seed %d replay outputs differ: first=%d records second=%d",
				seed, len(first.Outputs), len(second.Outputs))
		}
		if !reflect.DeepEqual(first.FinalSlots, second.FinalSlots) ||
			!reflect.DeepEqual(first.FinalGaps, second.FinalGaps) ||
			!reflect.DeepEqual(first.FinalInvalid, second.FinalInvalid) ||
			first.FinalStats != second.FinalStats ||
			first.FinalWaiting != second.FinalWaiting ||
			first.FinalCursor != second.FinalCursor {
			panicf("seed %d replay final state differs", seed)
		}
		totalRecoveries += first.Recoveries
		if first.MaxRecovery > maxRecovery {
			maxRecovery = first.MaxRecovery
		}
		if first.MaxRecovery > 2*time.Second {
			panicf("seed %d recovery wait %s exceeds 2s", seed, first.MaxRecovery)
		}
	}
	t.Logf("fault scenarios=96 replay pairs=192 recoveries=%d max_recovery=%s outputs_sample_ok",
		totalRecoveries, maxRecovery)
}
