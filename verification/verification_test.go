package verification_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	impl "gsb/batch67-go-safety-net-12"
	"gsb/batch67-go-safety-net-12/verification"
)

func testGateConfig() impl.SaeConfig {
	return impl.SaeConfig{
		MaxAttempts:   4,
		MaxPeers:      64,
		MaxPMKEntries: 16,
		PMKLifetime:   3,
		ScalarSize:    4,
		ElementSize:   8,
		AllowedGroups: []uint16{19, 20},
	}
}

func beginToken(t *testing.T, g *impl.SaeCommitConfirmGate, address string) impl.AntiFloodToken {
	t.Helper()
	token, err := g.Begin(address)
	if err != nil {
		t.Fatalf("Begin(%q): %v", address, err)
	}
	return token
}

func tinyCommit(token string, group uint16, scalar, element []byte) impl.CommitMessage {
	return impl.CommitMessage{Token: token, Group: group, Scalar: scalar, Element: element}
}

func tinyValidCommit(token string, group uint16) impl.CommitMessage {
	return tinyCommit(token, group, []byte{1, 2, 3, 4}, []byte{1, 2, 3, 4, 5, 6, 7, 8})
}

// TestFixedGateMeetsAcceptanceThresholds runs the full attack matrix at real
// scale against the production gate and asserts both quantitative goals.
func TestFixedGateMeetsAcceptanceThresholds(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(verification.HarnessConfig(24))
	report := verification.RunMatrix(g, "fixed-unit", verification.RunOptions{
		Addresses: 24, Replays: 8, BadGroup: verification.DisallowedGroup,
	})

	t.Logf("REPLAY  inputs=%d rejected=%d rate=%.4f computeDelta=%d scalarOps=%d elemOps=%d pmkWrites=%d maxAddrPasses=%d",
		report.Replay.Inputs, report.Replay.Rejected, report.Replay.RejectionRate,
		report.Replay.ComputePassDelta, report.Replay.ScalarOpDelta, report.Replay.ElementOpDelta,
		report.Replay.PMKWrites, report.Replay.MaxAddrPasses)
	t.Logf("GROUP   inputs=%d rejected=%d rate=%.4f aborted=%d computeDelta=%d pmkWrites=%d",
		report.Group.Inputs, report.Group.Rejected, report.Group.RejectionRate,
		report.Group.Aborted, report.Group.ComputePassDelta, report.Group.PMKWrites)
	t.Logf("CONFIRM inputs=%d rejected=%d rate=%.4f aborted=%d reuse=%d/%d computeDelta=%d pmkWrites=%d",
		report.Confirm.Inputs, report.Confirm.Rejected, report.Confirm.RejectionRate,
		report.Confirm.Aborted, report.Confirm.ReuseBlocked, report.Confirm.ReuseChecks,
		report.Confirm.ComputePassDelta, report.Confirm.PMKWrites)
	t.Logf("BUDGET  K=%d addresses=%d submissions=%d stops=%d maxPasses=%d within=%v",
		report.Budget.MaxAttempts, report.Budget.Addresses, report.Budget.Submissions,
		report.Budget.StoppedEarly, report.Budget.MaxPasses, report.Budget.WithinBudget)
	t.Logf("HAPPY   successes=%d/%d pmkPresent=%d ok=%v",
		report.Happy.Successes, report.Happy.Addresses, report.Happy.PMKs, report.Happy.OK)

	if violations := report.Violations(); len(violations) != 0 {
		t.Fatalf("acceptance thresholds NOT met:\n - %s", strings.Join(violations, "\n - "))
	}

	if report.Replay.ComputePassDelta != 0 || report.Replay.ScalarOpDelta != 0 || report.Replay.ElementOpDelta != 0 {
		t.Fatal("threshold 1 violated: replay performed scalar/element operations")
	}
	if report.Replay.RejectionRate != 1 || report.Replay.PMKWrites != 0 {
		t.Fatal("threshold 2 violated: replay not 100% rejected or wrote a PMK")
	}
	if report.Group.RejectionRate != 1 || report.Group.ComputePassDelta != 0 || report.Group.PMKWrites != 0 {
		t.Fatal("threshold 2 violated: out-of-set group not fully rejected pre-computation")
	}
	if report.Confirm.RejectionRate != 1 || report.Confirm.PMKWrites != 0 ||
		report.Confirm.ReuseBlocked != report.Confirm.ReuseChecks {
		t.Fatal("threshold 2 violated: confirm mismatch / reuse path unsafe")
	}
	if !report.Budget.WithinBudget || report.Budget.MaxPasses > verification.BudgetMaxAttempts {
		t.Fatalf("threshold 1 violated: per-address passes %d > budget %d",
			report.Budget.MaxPasses, verification.BudgetMaxAttempts)
	}
	if !report.Happy.OK {
		t.Fatal("normal authentication regressed")
	}
}

// TestNaiveReferenceReproducesThreeDefects proves the harness has teeth: the
// vulnerable reference must exhibit every described defect at runtime.
func TestNaiveReferenceReproducesThreeDefects(t *testing.T) {
	naive := verification.NewNaiveGate(verification.HarnessConfig(12))
	report := verification.RunMatrix(naive, "naive-reproduction", verification.RunOptions{
		Addresses: 12, Replays: 6, BadGroup: verification.DisallowedGroup,
	})

	t.Logf("NAIVE replay computeDelta=%d rejected=%d illegalPassed=%d",
		report.Replay.ComputePassDelta, report.Replay.Rejected, report.Replay.IllegalPassed)
	t.Logf("NAIVE group rejected=%d illegalPassed=%d rate=%.3f",
		report.Group.Rejected, report.Group.IllegalPassed, report.Group.RejectionRate)
	t.Logf("NAIVE confirm rejected=%d pmkWrites=%d reuseBlocked=%d/%d",
		report.Confirm.Rejected, report.Confirm.PMKWrites,
		report.Confirm.ReuseBlocked, report.Confirm.ReuseChecks)

	if report.Replay.ComputePassDelta == 0 || report.Replay.MaxAddrPasses == 0 {
		t.Fatal("reproduction failed: naive replay did not repeat scalar/element computation")
	}
	if report.Group.IllegalPassed == 0 || report.Group.RejectionRate == 1 {
		t.Fatal("reproduction failed: naive gate did not silently accept the out-of-set group")
	}
	if report.Confirm.PMKWrites == 0 {
		t.Fatal("reproduction failed: naive stale commitment was not reusable after confirm mismatch")
	}
}

// TestOperationCountersZeroOnReplay checks per-address instrumentation
// directly: one legitimate pass, then any number of replays add zero work.
func TestOperationCountersZeroOnReplay(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(verification.HarnessConfig(2))
	address := "cost-probe"
	token := beginToken(t, g, address)
	frame := verification.CommitFrame(token.Value, verification.HarnessAllowedGroup)
	verdict, err := g.SubmitCommit(address, frame)
	if err != nil || !verdict.Accepted || !verdict.Computed {
		t.Fatalf("setup commit failed: %v %+v", err, verdict)
	}
	before, ok := g.OperationCounters(address)
	if !ok || before.ComputePasses != 1 ||
		before.ScalarOps != verification.HarnessScalarSize ||
		before.ElementOps != verification.HarnessElementSize {
		t.Fatalf("unexpected initial counters: %+v ok=%v", before, ok)
	}
	for i := 0; i < 10; i++ {
		replay, err := g.SubmitCommit(address, frame)
		if err != nil {
			t.Fatalf("replay %d returned error: %v", i, err)
		}
		if replay.Computed || replay.Accepted {
			t.Fatalf("replay %d computed/accepted: %+v", i, replay)
		}
	}
	after, _ := g.OperationCounters(address)
	if after != before {
		t.Fatalf("replays charged work: before=%+v after=%+v", before, after)
	}
	if total := g.OperationTotals(); total.ComputePasses != 1 {
		t.Fatalf("gate-wide compute passes = %d, want 1", total.ComputePasses)
	}
}

// TestSampledReplayStorm prepares committed exchanges, then runs concurrent
// replays under a background sampler so the sample series covers only the
// replay traffic; every sampled window must show zero new compute passes.
func TestSampledReplayStorm(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(verification.HarnessConfig(32))
	prep := verification.PrepareReplayStorm(g, 24)
	sampler := verification.StartSampler(g, 100*time.Microsecond)
	storm := verification.RunReplayTraffic(g, prep, 12, 4)
	samples := sampler.Stop()
	storm.Samples = len(samples)
	storm.MaxWindowCompute = verification.MaxWindowComputeDelta(samples)

	t.Logf("storm targets=%d calls=%d rejected=%d computeDelta=%d samples=%d maxWindowCompute=%d",
		len(prep.Targets), storm.ReplayCalls, storm.ReplayRejected, storm.ComputeDelta,
		storm.Samples, storm.MaxWindowCompute)

	if len(prep.Targets) != 24 {
		t.Fatalf("prepared targets=%d, want 24", len(prep.Targets))
	}
	if storm.ReplayCalls != int64(24*12) {
		t.Fatalf("storm calls=%d, want %d", storm.ReplayCalls, 24*12)
	}
	if storm.ReplayRejected != storm.ReplayCalls {
		t.Fatalf("storm rejected %d/%d replays", storm.ReplayRejected, storm.ReplayCalls)
	}
	if storm.ComputeDelta != 0 || storm.ScalarOpDelta != 0 || storm.ElementOpDelta != 0 {
		t.Fatalf("storm replay charged computation: %+v", storm)
	}
	if storm.MaxWindowCompute != 0 {
		t.Fatalf("sampled windows observed %d new compute passes", storm.MaxWindowCompute)
	}
	if len(samples) == 0 {
		t.Fatal("sampler collected no samples")
	}
}

// TestConcurrentInterleavingStable drives mixed scripts from many goroutines
// over private and shared addresses; only panics or bound violations fail.
func TestConcurrentInterleavingStable(t *testing.T) {
	cfg := verification.HarnessConfig(64)
	g := impl.NewSaeCommitConfirmGate(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	before := runtime.NumGoroutine()
	own := verification.RunOwnAddressSoak(ctx, g, 16, 4, 300)
	if own.Panics != 0 {
		t.Fatalf("own-address soak panicked %d times:\n%s", own.Panics, strings.Join(own.PanicStacks, "\n"))
	}
	hot := verification.RunHotAddressSoak(ctx, g, 16, 300)
	if hot.Panics != 0 {
		t.Fatalf("hot-address soak panicked %d times:\n%s", hot.Panics, strings.Join(hot.PanicStacks, "\n"))
	}

	stats := g.Stats()
	t.Logf("own ops=%d panics=%d; hot ops=%d panics=%d; peers=%d/%d pmks=%d/%d; goroutines %d->%d (delta %d)",
		own.Operations, own.Panics, hot.Operations, hot.Panics,
		stats.Peers, cfg.MaxPeers, g.PMKCount(), cfg.MaxPMKEntries,
		before, runtime.NumGoroutine(), runtime.NumGoroutine()-before)

	if stats.Peers > cfg.MaxPeers {
		t.Fatalf("peer map %d exceeds MaxPeers %d", stats.Peers, cfg.MaxPeers)
	}
	if pmks := g.PMKCount(); pmks > cfg.MaxPMKEntries {
		t.Fatalf("PMK cache %d exceeds MaxPMKEntries %d", pmks, cfg.MaxPMKEntries)
	}
	_ = g.Stats() // responsiveness probe
}

// TestBoundaryInputs exercises empty values, duplicates, out-of-range groups
// and malformed snapshots; the gate must reject cleanly without panics or
// stray keys.
func TestBoundaryInputs(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(testGateConfig())

	t.Run("blank and empty address", func(t *testing.T) {
		for _, addr := range []string{"", " ", "\t\n"} {
			if _, err := g.Begin(addr); !errors.Is(err, impl.ErrInvalidArgument) {
				t.Fatalf("Begin(%q) err=%v want ErrInvalidArgument", addr, err)
			}
			if _, err := g.SubmitCommit(addr, impl.CommitMessage{}); !errors.Is(err, impl.ErrInvalidArgument) {
				t.Fatalf("SubmitCommit(%q) err=%v want ErrInvalidArgument", addr, err)
			}
		}
	})

	t.Run("unknown peer", func(t *testing.T) {
		if _, err := g.SubmitCommit("ghost", impl.CommitMessage{Token: "x"}); !errors.Is(err, impl.ErrPeerNotFound) {
			t.Fatalf("Submit unknown err=%v want ErrPeerNotFound", err)
		}
		if _, err := g.DeriveConfirm("ghost"); !errors.Is(err, impl.ErrPeerNotFound) {
			t.Fatalf("Derive unknown err=%v want ErrPeerNotFound", err)
		}
		if _, err := g.Confirm("ghost", []byte{1}); !errors.Is(err, impl.ErrPeerNotFound) {
			t.Fatalf("Confirm unknown err=%v want ErrPeerNotFound", err)
		}
		if err := g.ResetPeer("ghost"); err != nil {
			t.Fatalf("ResetPeer unknown should be idempotent, got %v", err)
		}
	})

	t.Run("empty token is a soft replay reissue", func(t *testing.T) {
		addr := "b-empty-token"
		beginToken(t, g, addr)
		verdict, err := g.SubmitCommit(addr, impl.CommitMessage{Token: ""})
		if err != nil || !verdict.TokenReissued || verdict.Computed || verdict.Accepted {
			t.Fatalf("empty-token verdict=%+v err=%v", verdict, err)
		}
		counters, _ := g.OperationCounters(addr)
		if counters.ComputePasses != 0 {
			t.Fatalf("empty token ran %d compute passes", counters.ComputePasses)
		}
	})

	t.Run("scalar and element boundaries", func(t *testing.T) {
		addr := "b-validation"
		token := beginToken(t, g, addr)
		if _, err := g.SubmitCommit(addr, tinyCommit(token.Value, 19, nil, []byte{1, 2, 3, 4, 5, 6, 7, 8})); !errors.Is(err, impl.ErrInvalidScalar) {
			t.Fatalf("nil scalar err=%v want ErrInvalidScalar", err)
		}
		if state, ok := g.PeerState(addr); !ok || state.State != impl.StateAborted || state.HasCommit {
			t.Fatalf("after nil scalar state=%+v ok=%v", state, ok)
		}

		token = beginToken(t, g, addr)
		if _, err := g.SubmitCommit(addr, tinyCommit(token.Value, 19, []byte{1, 2}, []byte{1, 2, 3, 4, 5, 6, 7, 8})); !errors.Is(err, impl.ErrInvalidScalar) {
			t.Fatalf("short scalar err=%v want ErrInvalidScalar", err)
		}

		token = beginToken(t, g, addr)
		if _, err := g.SubmitCommit(addr, tinyCommit(token.Value, 19, []byte{1, 2, 3, 4}, make([]byte, 8))); !errors.Is(err, impl.ErrInvalidElement) {
			t.Fatalf("zero element err=%v want ErrInvalidElement", err)
		}

		token = beginToken(t, g, addr)
		if _, err := g.SubmitCommit(addr, tinyCommit(token.Value, 19, make([]byte, 4), []byte{1, 2, 3, 4, 5, 6, 7, 8})); !errors.Is(err, impl.ErrInvalidScalar) {
			t.Fatalf("zero scalar err=%v want ErrInvalidScalar", err)
		}
	})

	t.Run("group boundary values", func(t *testing.T) {
		for _, group := range []uint16{0, 21, 99, 255, 256, 65535} {
			addr := fmt.Sprintf("b-group-%d", group)
			token := beginToken(t, g, addr)
			_, err := g.SubmitCommit(addr, tinyValidCommit(token.Value, group))
			if !errors.Is(err, impl.ErrGroupRejected) {
				t.Fatalf("group %d err=%v want ErrGroupRejected", group, err)
			}
			state, ok := g.PeerState(addr)
			if !ok || state.State != impl.StateAborted {
				t.Fatalf("group %d state=%+v ok=%v want aborted", group, state, ok)
			}
			if _, ok := g.PMK(addr); ok {
				t.Fatalf("group %d wrote a PMK", group)
			}
		}
	})

	t.Run("confirm empty and truncated", func(t *testing.T) {
		for _, value := range [][]byte{nil, {}, {1, 2, 3}, make([]byte, 32)} {
			addr := fmt.Sprintf("b-confirm-%d", len(value))
			token := beginToken(t, g, addr)
			if _, err := g.SubmitCommit(addr, tinyValidCommit(token.Value, 19)); err != nil {
				t.Fatalf("setup commit: %v", err)
			}
			if _, err := g.Confirm(addr, value); !errors.Is(err, impl.ErrConfirmMismatch) {
				t.Fatalf("confirm value len=%d err=%v want ErrConfirmMismatch", len(value), err)
			}
			if _, ok := g.PMK(addr); ok {
				t.Fatalf("mismatched confirm len=%d wrote PMK", len(value))
			}
			if _, err := g.DeriveConfirm(addr); !errors.Is(err, impl.ErrStateMismatch) {
				t.Fatalf("derive after mismatch len=%d err=%v want StateMismatch", len(value), err)
			}
		}
	})

	t.Run("duplicate begin advances generation and returns active token", func(t *testing.T) {
		addr := "b-dup"
		first := beginToken(t, g, addr)
		second := beginToken(t, g, addr)
		if second.Generation != first.Generation+1 || second.Value == first.Value {
			t.Fatalf("generations not advanced: first=%+v second=%+v", first, second)
		}
		verdict, err := g.SubmitCommit(addr, tinyValidCommit(first.Value, 19))
		if err != nil || !verdict.TokenReissued || verdict.Computed {
			t.Fatalf("stale token verdict=%+v err=%v", verdict, err)
		}
		if verdict.Token.Value != second.Value {
			t.Fatalf("stale token answer=%q want active %q", verdict.Token.Value, second.Value)
		}
	})

	t.Run("malformed snapshot is atomic", func(t *testing.T) {
		addr := "b-snapshot"
		beginToken(t, g, addr)
		if err := g.Restore([]byte("broken-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("broken restore err=%v want ErrBadSnapshot", err)
		}
		if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("nil restore err=%v want ErrBadSnapshot", err)
		}
		state, ok := g.PeerState(addr)
		if !ok || state.State != impl.StateTokenIssued {
			t.Fatalf("gate mutated by failed restore: %+v ok=%v", state, ok)
		}
	})
}
