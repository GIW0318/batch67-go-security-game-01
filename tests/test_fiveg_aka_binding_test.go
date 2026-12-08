package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-net-09"
)

const (
	akaNow  = int64(1_800_000_000)
	akaHome = "home.example"
)

func newAka(t *testing.T, adjust func(*impl.AkaConfig)) *impl.FiveGAkaBinding {
	t.Helper()
	cfg := impl.AkaConfig{
		HomeNetwork:      akaHome,
		MaxSubscriptions: 4,
		SequenceWindow:   4,
		MaxResyncs:       2,
		MaxVectors:       8,
		VectorLifetime:   600,
		MaxDeriveLayers:  2,
		MaxCounter:       8,
	}
	if adjust != nil {
		adjust(&cfg)
	}
	binding := impl.NewFiveGAkaBinding(cfg)
	binding.SetNow(akaNow)
	return binding
}

func mustRegisterAka(t *testing.T, binding *impl.FiveGAkaBinding, subscription, homeKey string) {
	t.Helper()
	if err := binding.RegisterTerminal(subscription, homeKey); err != nil {
		t.Fatalf("RegisterTerminal(%s) failed: %v", subscription, err)
	}
}

func mustIssueAka(t *testing.T, binding *impl.FiveGAkaBinding, subscription, servingNetwork string) impl.AuthVector {
	t.Helper()
	vector, err := binding.IssueVector(subscription, servingNetwork)
	if err != nil {
		t.Fatalf("IssueVector(%s) failed: %v", subscription, err)
	}
	return vector
}

func TestRegisterTerminalValidates(t *testing.T) {
	badConfigs := []impl.AkaConfig{
		{HomeNetwork: "", MaxSubscriptions: 4, SequenceWindow: 4, MaxResyncs: 2, MaxVectors: 8, VectorLifetime: 600, MaxDeriveLayers: 2, MaxCounter: 8},
		{HomeNetwork: akaHome, MaxSubscriptions: 0, SequenceWindow: 4, MaxResyncs: 2, MaxVectors: 8, VectorLifetime: 600, MaxDeriveLayers: 2, MaxCounter: 8},
		{HomeNetwork: akaHome, MaxSubscriptions: 4, SequenceWindow: 0, MaxResyncs: 2, MaxVectors: 8, VectorLifetime: 600, MaxDeriveLayers: 2, MaxCounter: 8},
		{HomeNetwork: akaHome, MaxSubscriptions: 4, SequenceWindow: 4, MaxResyncs: -1, MaxVectors: 8, VectorLifetime: 600, MaxDeriveLayers: 2, MaxCounter: 8},
		{HomeNetwork: akaHome, MaxSubscriptions: 4, SequenceWindow: 4, MaxResyncs: 2, MaxVectors: 0, VectorLifetime: 600, MaxDeriveLayers: 2, MaxCounter: 8},
		{HomeNetwork: akaHome, MaxSubscriptions: 4, SequenceWindow: 4, MaxResyncs: 2, MaxVectors: 8, VectorLifetime: 0, MaxDeriveLayers: 2, MaxCounter: 8},
		{HomeNetwork: akaHome, MaxSubscriptions: 4, SequenceWindow: 4, MaxResyncs: 2, MaxVectors: 8, VectorLifetime: 600, MaxDeriveLayers: 1, MaxCounter: 8},
		{HomeNetwork: akaHome, MaxSubscriptions: 4, SequenceWindow: 4, MaxResyncs: 2, MaxVectors: 8, VectorLifetime: 600, MaxDeriveLayers: 2, MaxCounter: 0},
	}
	for _, cfg := range badConfigs {
		binding := impl.NewFiveGAkaBinding(cfg)
		binding.SetNow(akaNow)
		if err := binding.RegisterTerminal("imsi-001", "key-001"); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("RegisterTerminal(%+v) error = %v, want ErrInvalidConfig", cfg, err)
		}
	}
	binding := newAka(t, nil)
	if got := binding.Config(); got.HomeNetwork != akaHome || got.SequenceWindow != 4 || got.MaxDeriveLayers != 2 {
		t.Fatalf("Config = %+v, want the configured limits", got)
	}
	if err := binding.RegisterTerminal("", "key-001"); !errors.Is(err, impl.ErrInvalidTerminal) {
		t.Fatalf("blank subscription error = %v, want ErrInvalidTerminal", err)
	}
	if err := binding.RegisterTerminal("imsi-001", ""); !errors.Is(err, impl.ErrInvalidTerminal) {
		t.Fatalf("blank home key error = %v, want ErrInvalidTerminal", err)
	}
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	if err := binding.RegisterTerminal("imsi-001", "key-002"); !errors.Is(err, impl.ErrTerminalExists) {
		t.Fatalf("duplicate terminal error = %v, want ErrTerminalExists", err)
	}
	if _, err := binding.TerminalSequence("imsi-001"); err != nil {
		t.Fatalf("TerminalSequence failed: %v", err)
	}
	if _, err := binding.TerminalSequence("imsi-404"); !errors.Is(err, impl.ErrTerminalUnknown) {
		t.Fatalf("unknown terminal sequence error = %v, want ErrTerminalUnknown", err)
	}
}

func TestRegisterTerminalBudget(t *testing.T) {
	binding := newAka(t, func(cfg *impl.AkaConfig) { cfg.MaxSubscriptions = 2 })
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	mustRegisterAka(t, binding, "imsi-002", "key-002")
	if err := binding.RegisterTerminal("imsi-003", "key-003"); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("subscription budget error = %v, want ErrOverBudget", err)
	}
	if got := binding.Stats().Subscriptions; got != 2 {
		t.Fatalf("Subscriptions = %d, want 2", got)
	}
}

func TestIssueVectorRequiresTerminalAndAdvances(t *testing.T) {
	binding := newAka(t, nil)
	if _, err := binding.IssueVector("imsi-404", "sn-a"); !errors.Is(err, impl.ErrTerminalUnknown) {
		t.Fatalf("unknown terminal issue error = %v, want ErrTerminalUnknown", err)
	}
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	if _, err := binding.IssueVector("imsi-001", ""); !errors.Is(err, impl.ErrInvalidNetwork) {
		t.Fatalf("blank network error = %v, want ErrInvalidNetwork", err)
	}
	first := mustIssueAka(t, binding, "imsi-001", "sn-a")
	second := mustIssueAka(t, binding, "imsi-001", "sn-a")
	if first.Sequence != 1 || second.Sequence != 2 {
		t.Fatalf("sequences = %d and %d, want 1 and 2", first.Sequence, second.Sequence)
	}
	if first.Generation != 1 || second.Generation != 2 {
		t.Fatalf("generations = %d and %d, want 1 and 2", first.Generation, second.Generation)
	}
	if first.ServingNetwork != "sn-a" || first.Token == "" || first.ExpectedResponse == "" {
		t.Fatalf("vector = %+v, want a bound token and response", first)
	}
	if first.ExpiresAt != akaNow+600 {
		t.Fatalf("ExpiresAt = %d, want %d", first.ExpiresAt, akaNow+600)
	}
	if got := binding.PendingVectors(); got != 2 {
		t.Fatalf("PendingVectors = %d, want 2", got)
	}
	if got := binding.Stats().VectorsIssued; got != 2 {
		t.Fatalf("VectorsIssued = %d, want 2", got)
	}
}

func TestIssueVectorPendingBudget(t *testing.T) {
	binding := newAka(t, func(cfg *impl.AkaConfig) { cfg.MaxVectors = 2 })
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	first := mustIssueAka(t, binding, "imsi-001", "sn-a")
	mustIssueAka(t, binding, "imsi-001", "sn-a")
	if _, err := binding.IssueVector("imsi-001", "sn-a"); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("vector budget error = %v, want ErrOverBudget", err)
	}
	if _, err := binding.VerifyAndConsume(first, "sn-a", first.ExpectedResponse); err != nil {
		t.Fatalf("consuming the first vector failed: %v", err)
	}
	third := mustIssueAka(t, binding, "imsi-001", "sn-a")
	if third.Sequence != 3 {
		t.Fatalf("third sequence = %d, want 3", third.Sequence)
	}
	if got := binding.PendingVectors(); got != 2 {
		t.Fatalf("PendingVectors = %d, want 2", got)
	}
}

func TestVerifyConsumesVectorOnce(t *testing.T) {
	binding := newAka(t, nil)
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	vector := mustIssueAka(t, binding, "imsi-001", "sn-a")
	result, err := binding.VerifyAndConsume(vector, "sn-a", vector.ExpectedResponse)
	if err != nil {
		t.Fatalf("VerifyAndConsume failed: %v", err)
	}
	if result.Subscription != "imsi-001" || result.Sequence != 1 || result.Generation != 1 {
		t.Fatalf("result = %+v, want the first vector identity", result)
	}
	if len(result.Keys) != 2 {
		t.Fatalf("derived keys = %d, want 2 layers", len(result.Keys))
	}
	if sequence, err := binding.TerminalSequence("imsi-001"); err != nil || sequence != 1 {
		t.Fatalf("TerminalSequence = (%d, %v), want (1, nil)", sequence, err)
	}
	if _, err := binding.VerifyAndConsume(vector, "sn-a", vector.ExpectedResponse); !errors.Is(err, impl.ErrVectorConsumed) {
		t.Fatalf("second consumption error = %v, want ErrVectorConsumed", err)
	}
	stats := binding.Stats()
	if stats.VectorsConsumed != 1 || stats.AuthOK != 1 {
		t.Fatalf("stats = %+v, want one consumed vector", stats)
	}
}

func TestVerifyRejectsNetworkBinding(t *testing.T) {
	binding := newAka(t, nil)
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	vector := mustIssueAka(t, binding, "imsi-001", "sn-a")
	if _, err := binding.VerifyAndConsume(vector, "sn-b", vector.ExpectedResponse); !errors.Is(err, impl.ErrNetworkBindingMismatch) {
		t.Fatalf("foreign network error = %v, want ErrNetworkBindingMismatch", err)
	}
	if sequence, err := binding.TerminalSequence("imsi-001"); err != nil || sequence != 0 {
		t.Fatalf("TerminalSequence after binding failure = (%d, %v), want (0, nil)", sequence, err)
	}
	tampered := vector
	tampered.ServingNetwork = "sn-b"
	if _, err := binding.VerifyAndConsume(tampered, "sn-a", vector.ExpectedResponse); !errors.Is(err, impl.ErrNetworkBindingMismatch) {
		t.Fatalf("tampered vector error = %v, want ErrNetworkBindingMismatch", err)
	}
	if _, err := binding.VerifyAndConsume(vector, "sn-a", vector.ExpectedResponse); err != nil {
		t.Fatalf("correct binding failed: %v", err)
	}
	stats := binding.Stats()
	if stats.AuthFailed != 2 || stats.AuthOK != 1 {
		t.Fatalf("stats = %+v, want two failures and one success", stats)
	}
}

func TestVerifyRejectsResponseMismatch(t *testing.T) {
	binding := newAka(t, nil)
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	vector := mustIssueAka(t, binding, "imsi-001", "sn-a")
	if _, err := binding.VerifyAndConsume(vector, "sn-a", "deadbeef"); !errors.Is(err, impl.ErrResponseMismatch) {
		t.Fatalf("response mismatch error = %v, want ErrResponseMismatch", err)
	}
	if _, err := binding.VerifyAndConsume(vector, "sn-a", vector.ExpectedResponse); !errors.Is(err, impl.ErrVectorConsumed) {
		t.Fatalf("retry after failure error = %v, want ErrVectorConsumed", err)
	}
	if sequence, err := binding.TerminalSequence("imsi-001"); err != nil || sequence != 0 {
		t.Fatalf("TerminalSequence = (%d, %v), want (0, nil)", sequence, err)
	}
	second := mustIssueAka(t, binding, "imsi-001", "sn-a")
	if _, err := binding.VerifyAndConsume(second, "sn-a", second.ExpectedResponse); err != nil {
		t.Fatalf("second vector failed: %v", err)
	}
	if sequence, err := binding.TerminalSequence("imsi-001"); err != nil || sequence != 2 {
		t.Fatalf("TerminalSequence = (%d, %v), want (2, nil)", sequence, err)
	}
	if got := binding.Stats().AuthFailed; got != 1 {
		t.Fatalf("AuthFailed = %d, want 1", got)
	}
}

func TestVerifyRejectsSequenceBelowWindow(t *testing.T) {
	binding := newAka(t, func(cfg *impl.AkaConfig) { cfg.SequenceWindow = 2 })
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	first := mustIssueAka(t, binding, "imsi-001", "sn-a")
	second := mustIssueAka(t, binding, "imsi-001", "sn-a")
	if _, err := binding.VerifyAndConsume(second, "sn-a", second.ExpectedResponse); err != nil {
		t.Fatalf("consuming the second vector failed: %v", err)
	}
	if _, err := binding.VerifyAndConsume(first, "sn-a", first.ExpectedResponse); !errors.Is(err, impl.ErrResyncRequired) {
		t.Fatalf("stale sequence error = %v, want ErrResyncRequired", err)
	}
	if sequence, err := binding.TerminalSequence("imsi-001"); err != nil || sequence != 2 {
		t.Fatalf("TerminalSequence = (%d, %v), want (2, nil)", sequence, err)
	}
}

func TestVerifyRejectsSequenceAboveWindow(t *testing.T) {
	binding := newAka(t, func(cfg *impl.AkaConfig) { cfg.SequenceWindow = 2 })
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	first := mustIssueAka(t, binding, "imsi-001", "sn-a")
	if _, err := binding.VerifyAndConsume(first, "sn-a", first.ExpectedResponse); err != nil {
		t.Fatalf("consuming the first vector failed: %v", err)
	}
	second := mustIssueAka(t, binding, "imsi-001", "sn-a")
	third := mustIssueAka(t, binding, "imsi-001", "sn-a")
	fourth := mustIssueAka(t, binding, "imsi-001", "sn-a")
	if fourth.Sequence != 4 {
		t.Fatalf("fourth sequence = %d, want 4", fourth.Sequence)
	}
	if _, err := binding.VerifyAndConsume(fourth, "sn-a", fourth.ExpectedResponse); !errors.Is(err, impl.ErrResyncRequired) {
		t.Fatalf("future sequence error = %v, want ErrResyncRequired", err)
	}
	if _, err := binding.VerifyAndConsume(second, "sn-a", second.ExpectedResponse); err != nil {
		t.Fatalf("in-window sequence failed: %v", err)
	}
	if _, err := binding.VerifyAndConsume(third, "sn-a", third.ExpectedResponse); err != nil {
		t.Fatalf("third sequence failed: %v", err)
	}
	if sequence, err := binding.TerminalSequence("imsi-001"); err != nil || sequence != 3 {
		t.Fatalf("TerminalSequence = (%d, %v), want (3, nil)", sequence, err)
	}
}

func TestResyncIssuesFreshVectorAndBudget(t *testing.T) {
	binding := newAka(t, func(cfg *impl.AkaConfig) {
		cfg.SequenceWindow = 2
		cfg.MaxResyncs = 1
	})
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	first := mustIssueAka(t, binding, "imsi-001", "sn-a")
	second := mustIssueAka(t, binding, "imsi-001", "sn-a")
	if _, err := binding.VerifyAndConsume(second, "sn-a", second.ExpectedResponse); err != nil {
		t.Fatalf("consuming the second vector failed: %v", err)
	}
	if _, err := binding.Resync("imsi-001", "sn-a", 1); !errors.Is(err, impl.ErrResyncRejected) {
		t.Fatalf("backwards resync error = %v, want ErrResyncRejected", err)
	}
	if _, err := binding.Resync("imsi-001", "sn-a", 9); !errors.Is(err, impl.ErrResyncRejected) {
		t.Fatalf("oversized resync error = %v, want ErrResyncRejected", err)
	}
	fresh, err := binding.Resync("imsi-001", "sn-a", 4)
	if err != nil {
		t.Fatalf("Resync failed: %v", err)
	}
	if fresh.Sequence != 5 || fresh.ServingNetwork != "sn-a" {
		t.Fatalf("fresh vector = %+v, want sequence 5 on sn-a", fresh)
	}
	if _, err := binding.VerifyAndConsume(fresh, "sn-a", fresh.ExpectedResponse); err != nil {
		t.Fatalf("consuming the fresh vector failed: %v", err)
	}
	if sequence, err := binding.TerminalSequence("imsi-001"); err != nil || sequence != 5 {
		t.Fatalf("TerminalSequence = (%d, %v), want (5, nil)", sequence, err)
	}
	if _, err := binding.Resync("imsi-001", "sn-a", 6); !errors.Is(err, impl.ErrResyncBudget) {
		t.Fatalf("resync budget error = %v, want ErrResyncBudget", err)
	}
	if _, err := binding.VerifyAndConsume(first, "sn-a", first.ExpectedResponse); !errors.Is(err, impl.ErrVectorConsumed) {
		t.Fatalf("old vector error = %v, want ErrVectorConsumed", err)
	}
	if got := binding.Stats().Resyncs; got != 1 {
		t.Fatalf("Resyncs = %d, want 1", got)
	}
}

func TestVectorExpiry(t *testing.T) {
	binding := newAka(t, nil)
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	vector := mustIssueAka(t, binding, "imsi-001", "sn-a")
	binding.SetNow(vector.ExpiresAt)
	if _, err := binding.VerifyAndConsume(vector, "sn-a", vector.ExpectedResponse); !errors.Is(err, impl.ErrVectorExpired) {
		t.Fatalf("expired vector error = %v, want ErrVectorExpired", err)
	}
	if sequence, err := binding.TerminalSequence("imsi-001"); err != nil || sequence != 0 {
		t.Fatalf("TerminalSequence = (%d, %v), want (0, nil)", sequence, err)
	}
	if got := binding.Stats().AuthFailed; got != 1 {
		t.Fatalf("AuthFailed = %d, want 1", got)
	}
}

func TestDeriveKeysBindsNetworkAndCounter(t *testing.T) {
	binding := newAka(t, func(cfg *impl.AkaConfig) { cfg.MaxCounter = 4 })
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	vector := mustIssueAka(t, binding, "imsi-001", "sn-a")
	first, err := binding.DeriveKeys(vector, "sn-a", 1)
	if err != nil {
		t.Fatalf("DeriveKeys failed: %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("derived keys = %d, want 2 layers", len(first))
	}
	again, err := binding.DeriveKeys(vector, "sn-a", 1)
	if err != nil {
		t.Fatalf("repeated DeriveKeys failed: %v", err)
	}
	for i := range first {
		if first[i] != again[i] {
			t.Fatalf("derivation is not deterministic at layer %d", i)
		}
		if first[i] == "" {
			t.Fatalf("layer %d is empty", i)
		}
	}
	next, err := binding.DeriveKeys(vector, "sn-a", 2)
	if err != nil {
		t.Fatalf("counter derivation failed: %v", err)
	}
	if len(next) != 2 || next[0] == first[0] {
		t.Fatalf("counter did not narrow the derivation: %v", next)
	}
	if _, err := binding.DeriveKeys(vector, "sn-b", 1); !errors.Is(err, impl.ErrDeriveParams) {
		t.Fatalf("foreign network derivation error = %v, want ErrDeriveParams", err)
	}
	if _, err := binding.DeriveKeys(vector, "sn-a", 5); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("counter budget error = %v, want ErrOverBudget", err)
	}
	if got := binding.Stats().KeysDerived; got != 6 {
		t.Fatalf("KeysDerived = %d, want 6", got)
	}
}

func TestConcurrentConsumeSingleWinner(t *testing.T) {
	binding := newAka(t, nil)
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	vector := mustIssueAka(t, binding, "imsi-001", "sn-a")
	const workers = 16
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := binding.VerifyAndConsume(vector, "sn-a", vector.ExpectedResponse)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	accepted, consumed := 0, 0
	for err := range results {
		switch {
		case err == nil:
			accepted++
		case errors.Is(err, impl.ErrVectorConsumed):
			consumed++
		default:
			t.Fatalf("unexpected consume error: %v", err)
		}
	}
	if accepted != 1 || consumed != workers-1 {
		t.Fatalf("accepted = %d consumed = %d, want one winner", accepted, consumed)
	}
	stats := binding.Stats()
	if stats.VectorsConsumed != 1 || stats.AuthOK != 1 {
		t.Fatalf("stats = %+v, want a single consumption", stats)
	}
}

func TestSnapshotRestoreKeepsSequenceForward(t *testing.T) {
	binding := newAka(t, nil)
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	first := mustIssueAka(t, binding, "imsi-001", "sn-a")
	if _, err := binding.VerifyAndConsume(first, "sn-a", first.ExpectedResponse); err != nil {
		t.Fatalf("first consumption failed: %v", err)
	}
	data, err := binding.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	second := mustIssueAka(t, binding, "imsi-001", "sn-a")
	if _, err := binding.VerifyAndConsume(second, "sn-a", second.ExpectedResponse); err != nil {
		t.Fatalf("second consumption failed: %v", err)
	}
	if err := binding.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if binding.Config().HomeNetwork != akaHome || binding.Config().SequenceWindow != 4 {
		t.Fatalf("restored Config = %+v", binding.Config())
	}
	if sequence, err := binding.TerminalSequence("imsi-001"); err != nil || sequence != 2 {
		t.Fatalf("TerminalSequence after restore = (%d, %v), want (2, nil)", sequence, err)
	}
	if _, err := binding.VerifyAndConsume(first, "sn-a", first.ExpectedResponse); !errors.Is(err, impl.ErrVectorConsumed) {
		t.Fatalf("replayed vector error = %v, want ErrVectorConsumed", err)
	}
	if got := binding.Stats().VectorsConsumed; got != 1 {
		t.Fatalf("restored VectorsConsumed = %d, want 1", got)
	}
	if err := binding.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := binding.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if sequence, err := binding.TerminalSequence("imsi-001"); err != nil || sequence != 2 {
		t.Fatalf("TerminalSequence after rejected restores = (%d, %v), want (2, nil)", sequence, err)
	}
}

func TestStatsAndPendingVectors(t *testing.T) {
	binding := newAka(t, nil)
	mustRegisterAka(t, binding, "imsi-001", "key-001")
	mustRegisterAka(t, binding, "imsi-002", "key-002")
	first := mustIssueAka(t, binding, "imsi-001", "sn-a")
	second := mustIssueAka(t, binding, "imsi-001", "sn-a")
	other := mustIssueAka(t, binding, "imsi-002", "sn-b")
	if other.ServingNetwork != "sn-b" {
		t.Fatalf("second terminal vector network = %q, want sn-b", other.ServingNetwork)
	}
	if _, err := binding.VerifyAndConsume(first, "sn-a", first.ExpectedResponse); err != nil {
		t.Fatalf("first consumption failed: %v", err)
	}
	if _, err := binding.VerifyAndConsume(second, "sn-a", "wrong"); !errors.Is(err, impl.ErrResponseMismatch) {
		t.Fatalf("wrong response error = %v, want ErrResponseMismatch", err)
	}
	if got := binding.PendingVectors(); got != 1 {
		t.Fatalf("PendingVectors = %d, want 1", got)
	}
	stats := binding.Stats()
	if stats.Subscriptions != 2 || stats.VectorsIssued != 3 || stats.VectorsConsumed != 1 {
		t.Fatalf("stats = %+v, want two terminals and three vectors", stats)
	}
	if stats.AuthOK != 1 || stats.AuthFailed != 1 || stats.KeysDerived != 2 {
		t.Fatalf("auth stats = %+v, want one success, one failure and two keys", stats)
	}
	if sequence, err := binding.TerminalSequence("imsi-002"); err != nil || sequence != 0 {
		t.Fatalf("second terminal sequence = (%d, %v), want (0, nil)", sequence, err)
	}
	if _, err := binding.TerminalSequence("imsi-404"); !errors.Is(err, impl.ErrTerminalUnknown) {
		t.Fatalf("unknown terminal error = %v, want ErrTerminalUnknown", err)
	}
}
