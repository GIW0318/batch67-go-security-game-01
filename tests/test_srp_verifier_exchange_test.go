package task

import (
	"errors"
	"math/big"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-auth-01"
)

func newSRPExchange(t *testing.T, maxHandshakes, maxPending int) (*impl.SrpVerifierExchange, impl.Credential) {
	t.Helper()
	e := impl.NewSrpVerifierExchange(impl.SrpConfig{
		Prime:         "23",
		Generator:     "5",
		ModulusBits:   64,
		MaxHandshakes: maxHandshakes,
		MaxPending:    maxPending,
	})
	e.SetEpoch(1)
	cred, err := e.Register("alice", "correct horse")
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	return e, cred
}

func srpPublic(t *testing.T, secret int64) string {
	t.Helper()
	prime, ok := new(big.Int).SetString("23", 10)
	if !ok {
		t.Fatal("bad prime")
	}
	return new(big.Int).Exp(big.NewInt(5), big.NewInt(secret), prime).String()
}

func TestRegisterBuildsGenerationAndCredential(t *testing.T) {
	e, cred := newSRPExchange(t, 100, 4)
	if cred.Account != "alice" || cred.Generation != 1 {
		t.Fatalf("credential = %+v, want alice generation 1", cred)
	}
	if cred.Salt == "" || cred.Verifier == "" || cred.GroupFingerprint == "" {
		t.Fatalf("credential fields = %+v, want salt, verifier and fingerprint", cred)
	}
	fp, err := impl.FingerprintGroup("23", "5")
	if err != nil {
		t.Fatalf("FingerprintGroup failed: %v", err)
	}
	if fp != cred.GroupFingerprint {
		t.Fatalf("fingerprint = %q, want %q", cred.GroupFingerprint, fp)
	}
	other, err := impl.FingerprintGroup("47", "5")
	if err != nil {
		t.Fatalf("FingerprintGroup failed: %v", err)
	}
	if other == fp {
		t.Fatal("fingerprint does not depend on the group")
	}
	second, err := e.Register("alice", "second password")
	if err != nil {
		t.Fatalf("re-register failed: %v", err)
	}
	if second.Generation != 2 {
		t.Fatalf("re-registered generation = %d, want 2", second.Generation)
	}
	if _, ok := e.Credential("alice"); !ok {
		t.Fatal("registered account is not readable")
	}
}

func TestRegisterRejectsBlankInputsAndUnknownAccount(t *testing.T) {
	e := impl.NewSrpVerifierExchange(impl.SrpConfig{
		Prime: "23", Generator: "5", ModulusBits: 64, MaxHandshakes: 4, MaxPending: 2,
	})
	e.SetEpoch(1)
	if _, err := e.Register("", "password"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank account error = %v, want ErrInvalidRequest", err)
	}
	if _, err := e.Register("alice", ""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank password error = %v, want ErrInvalidRequest", err)
	}
	if _, err := e.BeginHandshake("ghost", 1, "8", "fingerprint"); !errors.Is(err, impl.ErrAccountNotFound) {
		t.Fatalf("unknown account error = %v, want ErrAccountNotFound", err)
	}
	if err := e.UnlockAccount("ghost"); !errors.Is(err, impl.ErrAccountNotFound) {
		t.Fatalf("unlock unknown account error = %v, want ErrAccountNotFound", err)
	}
}

func TestBeginHandshakeRejectsStaleGeneration(t *testing.T) {
	e, cred := newSRPExchange(t, 100, 4)
	public := srpPublic(t, 6)
	if _, err := e.BeginHandshake("alice", cred.Generation+1, public, cred.GroupFingerprint); !errors.Is(err, impl.ErrGenerationStale) {
		t.Fatalf("future generation error = %v, want ErrGenerationStale", err)
	}
	if _, err := e.Register("alice", "new password"); err != nil {
		t.Fatalf("re-register failed: %v", err)
	}
	if _, err := e.BeginHandshake("alice", cred.Generation, public, cred.GroupFingerprint); !errors.Is(err, impl.ErrGenerationStale) {
		t.Fatalf("retired generation error = %v, want ErrGenerationStale", err)
	}
	hs, err := e.BeginHandshake("alice", 2, public, cred.GroupFingerprint)
	if err != nil {
		t.Fatalf("current generation handshake failed: %v", err)
	}
	if hs.Generation != 2 || hs.State != impl.SrpClientPublicAccepted {
		t.Fatalf("handshake = %+v, want generation 2 accepted", hs)
	}
}

func TestBeginHandshakeRejectsInvalidClientPublic(t *testing.T) {
	e, cred := newSRPExchange(t, 100, 4)
	for _, public := range []string{"", "abc", "-5", "23", "1000"} {
		if _, err := e.BeginHandshake("alice", 1, public, cred.GroupFingerprint); !errors.Is(err, impl.ErrVerificationFailed) {
			t.Fatalf("client public %q error = %v, want ErrVerificationFailed", public, err)
		}
	}
	if stats := e.Stats(); stats.Handshakes != 0 {
		t.Fatalf("handshakes after rejected publics = %d, want 0", stats.Handshakes)
	}
}

func TestBeginHandshakeRejectsGroupFingerprintMismatch(t *testing.T) {
	e, cred := newSRPExchange(t, 100, 4)
	public := srpPublic(t, 6)
	if _, err := e.BeginHandshake("alice", 1, public, "not-the-registered-fingerprint"); !errors.Is(err, impl.ErrVerificationFailed) {
		t.Fatalf("fingerprint mismatch error = %v, want ErrVerificationFailed", err)
	}
	if _, err := e.BeginHandshake("alice", 1, public, cred.GroupFingerprint); err != nil {
		t.Fatalf("valid handshake failed: %v", err)
	}
}

func TestPendingBudgetAndAbort(t *testing.T) {
	e, cred := newSRPExchange(t, 100, 1)
	public := srpPublic(t, 6)
	first, err := e.BeginHandshake("alice", 1, public, cred.GroupFingerprint)
	if err != nil {
		t.Fatalf("first handshake failed: %v", err)
	}
	if _, err := e.BeginHandshake("alice", 1, public, cred.GroupFingerprint); !errors.Is(err, impl.ErrPendingBudget) {
		t.Fatalf("second handshake error = %v, want ErrPendingBudget", err)
	}
	if err := e.Abort(first.ID); err != nil {
		t.Fatalf("Abort failed: %v", err)
	}
	if err := e.Abort(first.ID); err != nil {
		t.Fatalf("repeated Abort failed: %v", err)
	}
	second, err := e.BeginHandshake("alice", 1, public, cred.GroupFingerprint)
	if err != nil {
		t.Fatalf("handshake after abort failed: %v", err)
	}
	if second.ID == first.ID {
		t.Fatalf("handshake id reused: %q", second.ID)
	}
}

func TestClientProofAndServerProofFlow(t *testing.T) {
	e, cred := newSRPExchange(t, 100, 4)
	hs, err := e.BeginHandshake("alice", 1, srpPublic(t, 6), cred.GroupFingerprint)
	if err != nil {
		t.Fatalf("BeginHandshake failed: %v", err)
	}
	if hs.ServerPublic == "" || hs.Scrambling == "" {
		t.Fatalf("handshake transcript = %+v, want server public and scrambling", hs)
	}
	m1, err := e.ClientProof(hs.ID, "correct horse", "6")
	if err != nil {
		t.Fatalf("ClientProof failed: %v", err)
	}
	if len(m1) == 0 {
		t.Fatal("ClientProof returned an empty proof")
	}
	m2, err := e.VerifyClient(hs.ID, m1)
	if err != nil {
		t.Fatalf("VerifyClient failed: %v", err)
	}
	if len(m2) == 0 {
		t.Fatal("VerifyClient returned an empty server proof")
	}
	if _, err := e.SessionKey(hs.ID); !errors.Is(err, impl.ErrNotReady) {
		t.Fatalf("session key before server proof error = %v, want ErrNotReady", err)
	}
	if err := e.VerifyServer(hs.ID, m2); err != nil {
		t.Fatalf("VerifyServer failed: %v", err)
	}
	key, err := e.SessionKey(hs.ID)
	if err != nil {
		t.Fatalf("SessionKey failed: %v", err)
	}
	if len(key) == 0 {
		t.Fatal("SessionKey returned an empty key")
	}
	if ready, ok := e.Handshake(hs.ID); !ok || ready.State != impl.SrpReady {
		t.Fatalf("handshake = %+v/%v, want ready", ready, ok)
	}
}

func TestVerifyClientRejectsWrongProof(t *testing.T) {
	e, cred := newSRPExchange(t, 100, 4)
	hs, err := e.BeginHandshake("alice", 1, srpPublic(t, 6), cred.GroupFingerprint)
	if err != nil {
		t.Fatalf("BeginHandshake failed: %v", err)
	}
	wrong, err := e.ClientProof(hs.ID, "wrong password", "6")
	if err != nil {
		t.Fatalf("ClientProof failed: %v", err)
	}
	if _, err := e.VerifyClient(hs.ID, wrong); !errors.Is(err, impl.ErrVerificationFailed) {
		t.Fatalf("wrong proof error = %v, want ErrVerificationFailed", err)
	}
	if _, err := e.VerifyClient(hs.ID, nil); !errors.Is(err, impl.ErrVerificationFailed) {
		t.Fatalf("missing proof error = %v, want ErrVerificationFailed", err)
	}
	stats := e.Stats()
	if stats.Sessions != 0 || stats.Failures == 0 {
		t.Fatalf("stats after failed proofs = %+v, want no session and failures", stats)
	}
	if _, err := e.SessionKey(hs.ID); !errors.Is(err, impl.ErrNotReady) {
		t.Fatalf("session key after failure error = %v, want ErrNotReady", err)
	}
}

func TestVerifyServerRejectsMismatchedProof(t *testing.T) {
	e, cred := newSRPExchange(t, 100, 4)
	hs, err := e.BeginHandshake("alice", 1, srpPublic(t, 6), cred.GroupFingerprint)
	if err != nil {
		t.Fatalf("BeginHandshake failed: %v", err)
	}
	m1, err := e.ClientProof(hs.ID, "correct horse", "6")
	if err != nil {
		t.Fatalf("ClientProof failed: %v", err)
	}
	m2, err := e.VerifyClient(hs.ID, m1)
	if err != nil {
		t.Fatalf("VerifyClient failed: %v", err)
	}
	tampered := append([]byte(nil), m2...)
	if len(tampered) == 0 {
		t.Fatal("server proof is empty")
	}
	tampered[0] ^= 0xff
	if err := e.VerifyServer(hs.ID, tampered); !errors.Is(err, impl.ErrVerificationFailed) {
		t.Fatalf("tampered server proof error = %v, want ErrVerificationFailed", err)
	}
	if _, err := e.SessionKey(hs.ID); !errors.Is(err, impl.ErrNotReady) {
		t.Fatalf("session key after server mismatch error = %v, want ErrNotReady", err)
	}
}

func TestBudgetExhaustsAndEpochAdvances(t *testing.T) {
	e, cred := newSRPExchange(t, 2, 4)
	public := srpPublic(t, 6)
	if _, err := e.BeginHandshake("alice", 1, public, cred.GroupFingerprint); err != nil {
		t.Fatalf("first handshake failed: %v", err)
	}
	if _, err := e.BeginHandshake("alice", 1, public, cred.GroupFingerprint); err != nil {
		t.Fatalf("second handshake failed: %v", err)
	}
	if _, err := e.BeginHandshake("alice", 1, public, cred.GroupFingerprint); !errors.Is(err, impl.ErrBudgetExhausted) {
		t.Fatalf("over budget error = %v, want ErrBudgetExhausted", err)
	}
	e.SetEpoch(2)
	if _, err := e.BeginHandshake("alice", 1, public, cred.GroupFingerprint); err != nil {
		t.Fatalf("handshake after epoch advance failed: %v", err)
	}
}

func TestUnlockAccountResetsBudget(t *testing.T) {
	e, cred := newSRPExchange(t, 1, 4)
	public := srpPublic(t, 6)
	if _, err := e.BeginHandshake("alice", 1, public, cred.GroupFingerprint); err != nil {
		t.Fatalf("first handshake failed: %v", err)
	}
	if _, err := e.BeginHandshake("alice", 1, public, cred.GroupFingerprint); !errors.Is(err, impl.ErrBudgetExhausted) {
		t.Fatalf("over budget error = %v, want ErrBudgetExhausted", err)
	}
	if err := e.UnlockAccount("alice"); err != nil {
		t.Fatalf("UnlockAccount failed: %v", err)
	}
	if _, err := e.BeginHandshake("alice", 1, public, cred.GroupFingerprint); err != nil {
		t.Fatalf("handshake after unlock failed: %v", err)
	}
	if stats := e.Stats(); stats.Unlocks != 1 {
		t.Fatalf("unlocks = %d, want 1", stats.Unlocks)
	}
}

func TestConcurrentBeginHandshakeRespectsPendingBudget(t *testing.T) {
	e, cred := newSRPExchange(t, 100, 8)
	public := srpPublic(t, 6)

	const workers = 16
	var wg sync.WaitGroup
	results := make(chan impl.Handshake, workers)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hs, err := e.BeginHandshake("alice", 1, public, cred.GroupFingerprint)
			results <- hs
			errs <- err
		}()
	}
	wg.Wait()
	close(results)
	close(errs)

	successes := 0
	pending := 0
	seen := map[string]bool{}
	for err := range errs {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, impl.ErrPendingBudget):
			pending++
		default:
			t.Fatalf("unexpected concurrent error = %v", err)
		}
	}
	for hs := range results {
		if hs.ID == "" {
			continue
		}
		if seen[hs.ServerPublic] {
			t.Fatalf("server public value reused: %q", hs.ServerPublic)
		}
		seen[hs.ServerPublic] = true
	}
	if successes != 8 || pending != workers-8 {
		t.Fatalf("successes/pending = %d/%d, want 8/%d", successes, pending, workers-8)
	}
}

func TestSnapshotRestorePreservesGenerationAndBudget(t *testing.T) {
	e, cred := newSRPExchange(t, 3, 4)
	public := srpPublic(t, 6)
	if _, err := e.BeginHandshake("alice", 1, public, cred.GroupFingerprint); err != nil {
		t.Fatalf("first handshake failed: %v", err)
	}
	data, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewSrpVerifierExchange(impl.SrpConfig{
		Prime: "23", Generator: "5", ModulusBits: 64, MaxHandshakes: 3, MaxPending: 9,
	})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	got, ok := restored.Credential("alice")
	if !ok || got.Generation != cred.Generation || got.Salt != cred.Salt || got.Verifier != cred.Verifier {
		t.Fatalf("restored credential = %+v/%v, want generation %d", got, ok, cred.Generation)
	}
	if _, err := restored.BeginHandshake("alice", 1, public, cred.GroupFingerprint); err != nil {
		t.Fatalf("handshake after restore failed: %v", err)
	}
	if _, err := restored.BeginHandshake("alice", 1, public, cred.GroupFingerprint); err != nil {
		t.Fatalf("second handshake after restore failed: %v", err)
	}
	if _, err := restored.BeginHandshake("alice", 1, public, cred.GroupFingerprint); !errors.Is(err, impl.ErrBudgetExhausted) {
		t.Fatalf("restored budget error = %v, want ErrBudgetExhausted", err)
	}
	if _, err := restored.Register("alice", "another password"); err != nil {
		t.Fatalf("re-register after restore failed: %v", err)
	}
	if _, err := restored.BeginHandshake("alice", 1, public, cred.GroupFingerprint); !errors.Is(err, impl.ErrGenerationStale) {
		t.Fatalf("retired generation after restore error = %v, want ErrGenerationStale", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	e, _ := newSRPExchange(t, 4, 2)
	if err := e.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := e.Restore([]byte("definitely-not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("garbage snapshot error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := e.Credential("alice"); !ok {
		t.Fatal("failed restore dropped the registered account")
	}
}

func TestStatsAndUnknownHandshakeOperations(t *testing.T) {
	e, cred := newSRPExchange(t, 100, 4)
	if _, err := e.VerifyClient("handshake-ghost", []byte("proof")); !errors.Is(err, impl.ErrHandshakeNotFound) {
		t.Fatalf("verify unknown handshake error = %v, want ErrHandshakeNotFound", err)
	}
	if err := e.VerifyServer("handshake-ghost", []byte("proof")); !errors.Is(err, impl.ErrHandshakeNotFound) {
		t.Fatalf("server proof on unknown handshake error = %v, want ErrHandshakeNotFound", err)
	}
	if _, err := e.SessionKey("handshake-ghost"); !errors.Is(err, impl.ErrHandshakeNotFound) {
		t.Fatalf("session key on unknown handshake error = %v, want ErrHandshakeNotFound", err)
	}
	if err := e.Abort("handshake-ghost"); !errors.Is(err, impl.ErrHandshakeNotFound) {
		t.Fatalf("abort unknown handshake error = %v, want ErrHandshakeNotFound", err)
	}
	hs, err := e.BeginHandshake("alice", 1, srpPublic(t, 6), cred.GroupFingerprint)
	if err != nil {
		t.Fatalf("BeginHandshake failed: %v", err)
	}
	m1, err := e.ClientProof(hs.ID, "correct horse", "6")
	if err != nil {
		t.Fatalf("ClientProof failed: %v", err)
	}
	m2, err := e.VerifyClient(hs.ID, m1)
	if err != nil {
		t.Fatalf("VerifyClient failed: %v", err)
	}
	if err := e.VerifyServer(hs.ID, m2); err != nil {
		t.Fatalf("VerifyServer failed: %v", err)
	}
	stats := e.Stats()
	if stats.Accounts != 1 || stats.Handshakes != 1 || stats.Sessions != 1 || stats.Failures != 0 {
		t.Fatalf("stats = %+v, want one account, one handshake and one session", stats)
	}
}
