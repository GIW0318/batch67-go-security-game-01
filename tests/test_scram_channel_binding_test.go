package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-scram-channel-binding"
)

func testSCRAMConfig() impl.SCRAMConfig {
	return impl.SCRAMConfig{
		MaxCredentials: 4,
		MaxExchanges:   8,
		MinIterations:  4096,
		MaxComparisons: 2,
	}
}

func registerTestSCRAMCredential(t *testing.T, g *impl.SCRAMGate, user, password string, iterations uint64) impl.SCRAMCredential {
	t.Helper()
	credential, err := g.RegisterCredential(user, password, iterations)
	if err != nil {
		t.Fatalf("RegisterCredential(%q) failed: %v", user, err)
	}
	return credential
}

func beginTestExchange(t *testing.T, g *impl.SCRAMGate, user, binding string, round uint64) impl.SCRAMExchange {
	t.Helper()
	exchange, err := g.BeginExchange(user, binding, round)
	if err != nil {
		t.Fatalf("BeginExchange(%q) failed: %v", user, err)
	}
	return exchange
}

func clientTestProof(t *testing.T, g *impl.SCRAMGate, user, exchangeID, password, binding string) string {
	t.Helper()
	proof, err := g.ClientProof(user, exchangeID, password, binding)
	if err != nil {
		t.Fatalf("ClientProof(%q) failed: %v", user, err)
	}
	return proof
}

func TestRegisterCredentialRecordsIterations(t *testing.T) {
	g := impl.NewSCRAMGate(testSCRAMConfig())
	credential := registerTestSCRAMCredential(t, g, "alice", "secret-a", 4096)
	if credential.User != "alice" || credential.Iterations != 4096 || credential.Generation != 1 || credential.State != impl.SCRAMCredentialActive {
		t.Fatalf("credential = %+v, want an active generation-one credential with 4096 iterations", credential)
	}
	view, ok := g.CredentialView("alice")
	if !ok || view.Iterations != 4096 || view.State != impl.SCRAMCredentialActive {
		t.Fatalf("CredentialView = %+v/%v, want the registered credential", view, ok)
	}
	if stats := g.Stats(); stats.Credentials != 1 || stats.ActiveCredentials != 1 {
		t.Fatalf("stats = %+v, want one active credential", stats)
	}
}

func TestConfigureReplacesGateLimits(t *testing.T) {
	g := impl.NewSCRAMGate(testSCRAMConfig())
	cfg := impl.SCRAMConfig{
		MaxCredentials: 6,
		MaxExchanges:   12,
		MinIterations:  2048,
		MaxComparisons: 4,
	}
	if err := g.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := g.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 6; i++ {
		registerTestSCRAMCredential(t, g, fmt.Sprintf("user-%02d", i), "secret", 2048)
	}
	if stats := g.Stats(); stats.Credentials != 6 || stats.ActiveCredentials != 6 {
		t.Fatalf("stats = %+v, want six active credentials under the new limits", stats)
	}
}

func TestBeginExchangeIsPending(t *testing.T) {
	g := impl.NewSCRAMGate(testSCRAMConfig())
	registerTestSCRAMCredential(t, g, "alice", "secret-a", 4096)
	exchange := beginTestExchange(t, g, "alice", "tls-a", 10)
	if exchange.ID == "" || exchange.User != "alice" || exchange.Round != 10 || exchange.State != impl.ExchangePending {
		t.Fatalf("exchange = %+v, want a pending exchange for alice", exchange)
	}
	view, ok := g.ExchangeView(exchange.ID)
	if !ok || view.State != impl.ExchangePending {
		t.Fatalf("ExchangeView = %+v/%v, want the pending exchange", view, ok)
	}
	if stats := g.Stats(); stats.Exchanges != 1 {
		t.Fatalf("stats = %+v, want one exchange", stats)
	}
}

func TestVerifyProofAccepts(t *testing.T) {
	g := impl.NewSCRAMGate(testSCRAMConfig())
	registerTestSCRAMCredential(t, g, "alice", "secret-a", 4096)
	exchange := beginTestExchange(t, g, "alice", "tls-a", 10)
	proof := clientTestProof(t, g, "alice", exchange.ID, "secret-a", "tls-a")
	claim, err := g.VerifyProof("alice", exchange.ID, 1, "tls-a", proof)
	if err != nil {
		t.Fatalf("VerifyProof failed: %v", err)
	}
	if claim.User != "alice" || claim.Generation != 1 || claim.Binding != "tls-a" {
		t.Fatalf("claim = %+v, want alice at generation one over tls-a", claim)
	}
	view, ok := g.ExchangeView(exchange.ID)
	if !ok || view.State != impl.ExchangeCompleted {
		t.Fatalf("exchange = %+v/%v, want the completed state", view, ok)
	}
	stats := g.Stats()
	if stats.Completed != 1 || stats.Comparisons == 0 || stats.Comparisons > g.Config().MaxComparisons {
		t.Fatalf("stats = %+v, want one completion within the comparison budget", stats)
	}
}

func TestSecondExchangeWorks(t *testing.T) {
	g := impl.NewSCRAMGate(testSCRAMConfig())
	registerTestSCRAMCredential(t, g, "alice", "secret-a", 4096)
	for round := uint64(10); round < 12; round++ {
		exchange := beginTestExchange(t, g, "alice", "tls-a", round)
		proof := clientTestProof(t, g, "alice", exchange.ID, "secret-a", "tls-a")
		if _, err := g.VerifyProof("alice", exchange.ID, 1, "tls-a", proof); err != nil {
			t.Fatalf("VerifyProof at round %d failed: %v", round, err)
		}
	}
	if stats := g.Stats(); stats.Completed != 2 || stats.Exchanges != 2 {
		t.Fatalf("stats = %+v, want two completed exchanges", stats)
	}
}

func TestRotateIterationsInvalidatesProof(t *testing.T) {
	g := impl.NewSCRAMGate(testSCRAMConfig())
	registerTestSCRAMCredential(t, g, "alice", "secret-a", 4096)
	exchange := beginTestExchange(t, g, "alice", "tls-a", 10)
	oldProof := clientTestProof(t, g, "alice", exchange.ID, "secret-a", "tls-a")
	rotated, err := g.RotateIterations("alice", 8192)
	if err != nil {
		t.Fatalf("RotateIterations failed: %v", err)
	}
	if rotated.Generation != 2 || rotated.Iterations != 8192 {
		t.Fatalf("rotated credential = %+v, want generation two with 8192 iterations", rotated)
	}
	if _, err := g.VerifyProof("alice", exchange.ID, 1, "tls-a", oldProof); !errors.Is(err, impl.ErrGenerationMismatch) {
		t.Fatalf("old generation proof error = %v, want ErrGenerationMismatch", err)
	}
	next := beginTestExchange(t, g, "alice", "tls-a", 11)
	proof := clientTestProof(t, g, "alice", next.ID, "secret-a", "tls-a")
	if _, err := g.VerifyProof("alice", next.ID, 2, "tls-a", proof); err != nil {
		t.Fatalf("proof at generation two failed: %v", err)
	}
}

func TestRevokeCredentialStops(t *testing.T) {
	g := impl.NewSCRAMGate(testSCRAMConfig())
	registerTestSCRAMCredential(t, g, "alice", "secret-a", 4096)
	if err := g.RevokeCredential("alice"); err != nil {
		t.Fatalf("RevokeCredential failed: %v", err)
	}
	view, ok := g.CredentialView("alice")
	if !ok || view.State != impl.SCRAMCredentialRevoked {
		t.Fatalf("credential = %+v/%v, want the revoked state", view, ok)
	}
	if _, err := g.BeginExchange("alice", "tls-a", 10); !errors.Is(err, impl.ErrCredentialRevoked) {
		t.Fatalf("exchange with revoked credential error = %v, want ErrCredentialRevoked", err)
	}
	if err := g.ActivateCredential("alice"); err != nil {
		t.Fatalf("ActivateCredential failed: %v", err)
	}
	beginTestExchange(t, g, "alice", "tls-a", 10)
}

func TestReplayExchangeRejected(t *testing.T) {
	g := impl.NewSCRAMGate(testSCRAMConfig())
	registerTestSCRAMCredential(t, g, "alice", "secret-a", 4096)
	exchange := beginTestExchange(t, g, "alice", "tls-a", 10)
	proof := clientTestProof(t, g, "alice", exchange.ID, "secret-a", "tls-a")
	if _, err := g.VerifyProof("alice", exchange.ID, 1, "tls-a", proof); err != nil {
		t.Fatalf("first verification failed: %v", err)
	}
	if _, err := g.VerifyProof("alice", exchange.ID, 1, "tls-a", proof); !errors.Is(err, impl.ErrExchangeConsumed) {
		t.Fatalf("replayed exchange error = %v, want ErrExchangeConsumed", err)
	}
	if stats := g.Stats(); stats.Replays != 1 || stats.Completed != 1 {
		t.Fatalf("stats = %+v, want one replay and one completion", stats)
	}
}

func TestWrongProofRejected(t *testing.T) {
	g := impl.NewSCRAMGate(testSCRAMConfig())
	registerTestSCRAMCredential(t, g, "alice", "secret-a", 4096)
	exchange := beginTestExchange(t, g, "alice", "tls-a", 10)
	wrongProof := clientTestProof(t, g, "alice", exchange.ID, "wrong-password", "tls-a")
	if _, err := g.VerifyProof("alice", exchange.ID, 1, "tls-a", wrongProof); !errors.Is(err, impl.ErrProofMismatch) {
		t.Fatalf("wrong proof error = %v, want ErrProofMismatch", err)
	}
	if !g.IsPending(exchange.ID) {
		t.Fatalf("exchange is no longer pending after a wrong proof")
	}
	proof := clientTestProof(t, g, "alice", exchange.ID, "secret-a", "tls-a")
	if _, err := g.VerifyProof("alice", exchange.ID, 1, "tls-a", proof); err != nil {
		t.Fatalf("correct proof after a failure failed: %v", err)
	}
}

func TestBindingMismatchRejected(t *testing.T) {
	g := impl.NewSCRAMGate(testSCRAMConfig())
	registerTestSCRAMCredential(t, g, "alice", "secret-a", 4096)
	exchange := beginTestExchange(t, g, "alice", "tls-a", 10)
	proof := clientTestProof(t, g, "alice", exchange.ID, "secret-a", "tls-a")
	if _, err := g.VerifyProof("alice", exchange.ID, 1, "tls-b", proof); !errors.Is(err, impl.ErrBindingMismatch) {
		t.Fatalf("binding mismatch error = %v, want ErrBindingMismatch", err)
	}
	if stats := g.Stats(); stats.BindingMismatches != 1 {
		t.Fatalf("stats = %+v, want one binding mismatch", stats)
	}
	if _, err := g.VerifyProof("alice", exchange.ID, 1, "tls-a", proof); err != nil {
		t.Fatalf("correct binding after a mismatch failed: %v", err)
	}
}

func TestRegisterRejectsDuplicateAndBadArgument(t *testing.T) {
	g := impl.NewSCRAMGate(testSCRAMConfig())
	if _, err := g.RegisterCredential("", "secret-a", 4096); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty user error = %v, want ErrInvalidArgument", err)
	}
	if _, err := g.RegisterCredential("alice", "", 4096); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty password error = %v, want ErrInvalidArgument", err)
	}
	if _, err := g.RegisterCredential("alice", "secret-a", 1024); !errors.Is(err, impl.ErrIterationTooLow) {
		t.Fatalf("low iteration error = %v, want ErrIterationTooLow", err)
	}
	registerTestSCRAMCredential(t, g, "alice", "secret-a", 4096)
	if _, err := g.RegisterCredential("alice", "secret-b", 4096); !errors.Is(err, impl.ErrCredentialExists) {
		t.Fatalf("duplicate credential error = %v, want ErrCredentialExists", err)
	}
	if _, err := g.BeginExchange("ghost", "tls-a", 10); !errors.Is(err, impl.ErrCredentialNotFound) {
		t.Fatalf("unknown user error = %v, want ErrCredentialNotFound", err)
	}
}

func TestExchangeCapacityAndComparisonBudget(t *testing.T) {
	cfg := testSCRAMConfig()
	cfg.MaxExchanges = 2
	g := impl.NewSCRAMGate(cfg)
	registerTestSCRAMCredential(t, g, "alice", "secret-a", 4096)
	first := beginTestExchange(t, g, "alice", "tls-a", 10)
	beginTestExchange(t, g, "alice", "tls-a", 11)
	if _, err := g.BeginExchange("alice", "tls-a", 12); !errors.Is(err, impl.ErrExchangeCap) {
		t.Fatalf("exchange over capacity error = %v, want ErrExchangeCap", err)
	}
	if err := g.CancelExchange(first.ID); err != nil {
		t.Fatalf("CancelExchange failed: %v", err)
	}
	third := beginTestExchange(t, g, "alice", "tls-a", 12)
	proof := clientTestProof(t, g, "alice", third.ID, "secret-a", "tls-a")
	if _, err := g.VerifyProof("alice", third.ID, 1, "tls-a", proof); err != nil {
		t.Fatalf("verification failed: %v", err)
	}
	if stats := g.Stats(); stats.Comparisons == 0 || stats.Comparisons > cfg.MaxComparisons {
		t.Fatalf("comparisons = %d, want 1..%d", stats.Comparisons, cfg.MaxComparisons)
	}
}

func TestIterationStaleRejected(t *testing.T) {
	g := impl.NewSCRAMGate(testSCRAMConfig())
	registerTestSCRAMCredential(t, g, "alice", "secret-a", 4096)
	if _, err := g.RotateIterations("alice", 8192); err != nil {
		t.Fatalf("first RotateIterations failed: %v", err)
	}
	if _, err := g.RotateIterations("alice", 4096); !errors.Is(err, impl.ErrIterationStale) {
		t.Fatalf("stale iteration error = %v, want ErrIterationStale", err)
	}
	if _, err := g.RotateIterations("alice", 8192); !errors.Is(err, impl.ErrIterationStale) {
		t.Fatalf("equal iteration error = %v, want ErrIterationStale", err)
	}
	view, ok := g.CredentialView("alice")
	if !ok || view.Iterations != 8192 || view.Generation != 2 {
		t.Fatalf("credential = %+v/%v, want generation two with 8192 iterations", view, ok)
	}
}

func TestSnapshotRestoresExchangeState(t *testing.T) {
	g := impl.NewSCRAMGate(testSCRAMConfig())
	registerTestSCRAMCredential(t, g, "alice", "secret-a", 4096)
	exchange := beginTestExchange(t, g, "alice", "tls-a", 10)
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewSCRAMGate(testSCRAMConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	view, ok := restored.CredentialView("alice")
	if !ok || view.Iterations != 4096 || view.Generation != 1 {
		t.Fatalf("restored credential = %+v/%v, want generation one", view, ok)
	}
	proof := clientTestProof(t, restored, "alice", exchange.ID, "secret-a", "tls-a")
	if _, err := restored.VerifyProof("alice", exchange.ID, 1, "tls-a", proof); err != nil {
		t.Fatalf("verification after restore failed: %v", err)
	}
	if _, err := restored.VerifyProof("alice", exchange.ID, 1, "tls-a", proof); !errors.Is(err, impl.ErrExchangeConsumed) {
		t.Fatalf("replayed exchange after restore error = %v, want ErrExchangeConsumed", err)
	}
}

func TestConcurrentExchangesOnDistinctUsers(t *testing.T) {
	cfg := testSCRAMConfig()
	cfg.MaxCredentials = 16
	cfg.MaxExchanges = 16
	g := impl.NewSCRAMGate(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			user := fmt.Sprintf("user-%02d", i)
			if _, err := g.RegisterCredential(user, "secret", 4096); err != nil {
				errs[i] = err
				return
			}
			exchange, err := g.BeginExchange(user, "tls-a", uint64(10+i))
			if err != nil {
				errs[i] = err
				return
			}
			proof, err := g.ClientProof(user, exchange.ID, "secret", "tls-a")
			if err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = g.VerifyProof(user, exchange.ID, 1, "tls-a", proof)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("exchange %d failed: %v", i, err)
		}
	}
	if stats := g.Stats(); stats.Completed != workers || stats.Credentials != workers {
		t.Fatalf("stats = %+v, want %d completed exchanges", stats, workers)
	}
}
