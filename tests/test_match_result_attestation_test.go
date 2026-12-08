package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-other-02"
)

func newAttestation(t *testing.T) *impl.MatchResultAttestation {
	t.Helper()
	a := impl.NewMatchResultAttestation(impl.AttestationConfig{
		MaxClockSkewSec: 5,
		ResultTTLSec:    30,
		MaxPending:      4,
		MinScore:        0,
		MaxScore:        100,
	})
	if _, err := a.RegisterServer("server-1", "secret-1"); err != nil {
		t.Fatalf("RegisterServer failed: %v", err)
	}
	return a
}

func signedResult(matchID string) impl.MatchResult {
	return impl.MatchResult{
		MatchID:    matchID,
		ServerID:   "server-1",
		KeyVersion: 1,
		IssuedAt:   1000,
		Players:    []string{"p1", "p2"},
		Scores:     map[string]int{"p1": 10, "p2": 20},
		Nonce:      "nonce-" + matchID,
	}
}

func submitSigned(t *testing.T, a *impl.MatchResultAttestation, result impl.MatchResult, secret string, now int64) impl.SettledResult {
	t.Helper()
	result.Signature = impl.SignResult(result, secret)
	settled, err := a.SubmitResult(result, now)
	if err != nil {
		t.Fatalf("SubmitResult(%s) failed: %v", result.MatchID, err)
	}
	return settled
}

func TestConfigAndRegisterServer(t *testing.T) {
	cfg := impl.AttestationConfig{MaxClockSkewSec: 5, ResultTTLSec: 30, MaxPending: 4, MinScore: 0, MaxScore: 100}
	a := impl.NewMatchResultAttestation(cfg)
	if got := a.Config(); got != cfg {
		t.Fatalf("Config = %+v, want %+v", got, cfg)
	}
	if _, err := a.RegisterServer("", "secret"); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank server error = %v, want ErrInvalidRequest", err)
	}
	if _, err := a.RegisterServer("server-1", ""); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank secret error = %v, want ErrInvalidRequest", err)
	}
	key, err := a.RegisterServer("server-1", "secret-1")
	if err != nil {
		t.Fatalf("RegisterServer failed: %v", err)
	}
	if key.ServerID != "server-1" || key.Version != 1 || !key.Active {
		t.Fatalf("key = %+v, want active version 1", key)
	}
	if _, ok := a.ServerInfo("server-ghost"); ok {
		t.Fatal("ServerInfo reported an unknown server")
	}
}

func TestDuplicateServerRejected(t *testing.T) {
	a := newAttestation(t)
	if _, err := a.RegisterServer("server-1", "other-secret"); !errors.Is(err, impl.ErrServerExists) {
		t.Fatalf("duplicate server error = %v, want ErrServerExists", err)
	}
}

func TestRotateKeyInvalidatesOldVersion(t *testing.T) {
	a := newAttestation(t)
	key, err := a.RotateKey("server-1", "secret-2")
	if err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	if key.Version != 2 || !key.Active {
		t.Fatalf("key = %+v, want active version 2", key)
	}
	if _, err := a.RotateKey("server-ghost", "secret"); !errors.Is(err, impl.ErrServerNotFound) {
		t.Fatalf("unknown rotate error = %v, want ErrServerNotFound", err)
	}
}

func TestSignAndSubmitResult(t *testing.T) {
	a := newAttestation(t)
	result := signedResult("match-1")
	settled := submitSigned(t, a, result, "secret-1", 1010)
	if settled.MatchID != "match-1" || settled.ServerID != "server-1" || settled.SettledAt != 1010 {
		t.Fatalf("settled = %+v, want match-1 settled at 1010", settled)
	}
	if len(settled.Players) != 2 || settled.Scores["p1"] != 10 || settled.Scores["p2"] != 20 {
		t.Fatalf("settled content = %+v, want both players and scores", settled)
	}
	stored, ok := a.Result("match-1")
	if !ok || stored.MatchID != "match-1" {
		t.Fatalf("Result = %+v/%v, want the settled match", stored, ok)
	}
}

func TestInvalidSignatureRejected(t *testing.T) {
	a := newAttestation(t)
	result := signedResult("match-1")
	result.Signature = "not-a-valid-signature"
	if _, err := a.SubmitResult(result, 1010); !errors.Is(err, impl.ErrSignatureMismatch) {
		t.Fatalf("invalid signature error = %v, want ErrSignatureMismatch", err)
	}
}

func TestPlayerSetMismatchRejected(t *testing.T) {
	a := newAttestation(t)
	missing := signedResult("match-1")
	missing.Scores = map[string]int{"p1": 10}
	missing.Signature = impl.SignResult(missing, "secret-1")
	if _, err := a.SubmitResult(missing, 1010); !errors.Is(err, impl.ErrPlayerSet) {
		t.Fatalf("missing score error = %v, want ErrPlayerSet", err)
	}
	extra := signedResult("match-2")
	extra.Scores = map[string]int{"p1": 10, "p2": 20, "p3": 30}
	extra.Signature = impl.SignResult(extra, "secret-1")
	if _, err := a.SubmitResult(extra, 1010); !errors.Is(err, impl.ErrPlayerSet) {
		t.Fatalf("extra score error = %v, want ErrPlayerSet", err)
	}
}

func TestScoreRangeRejected(t *testing.T) {
	a := newAttestation(t)
	result := signedResult("match-1")
	result.Scores = map[string]int{"p1": -1, "p2": 20}
	result.Signature = impl.SignResult(result, "secret-1")
	if _, err := a.SubmitResult(result, 1010); !errors.Is(err, impl.ErrScoreRange) {
		t.Fatalf("negative score error = %v, want ErrScoreRange", err)
	}
	high := signedResult("match-2")
	high.Scores = map[string]int{"p1": 101, "p2": 20}
	high.Signature = impl.SignResult(high, "secret-1")
	if _, err := a.SubmitResult(high, 1010); !errors.Is(err, impl.ErrScoreRange) {
		t.Fatalf("high score error = %v, want ErrScoreRange", err)
	}
}

func TestDuplicateResultRejected(t *testing.T) {
	a := newAttestation(t)
	result := signedResult("match-1")
	submitSigned(t, a, result, "secret-1", 1010)
	result.Signature = impl.SignResult(result, "secret-1")
	if _, err := a.SubmitResult(result, 1010); !errors.Is(err, impl.ErrDuplicateResult) {
		t.Fatalf("duplicate result error = %v, want ErrDuplicateResult", err)
	}
}

func TestExpiredResultRejected(t *testing.T) {
	a := newAttestation(t)
	result := signedResult("match-1")
	result.Signature = impl.SignResult(result, "secret-1")
	if _, err := a.SubmitResult(result, 1031); !errors.Is(err, impl.ErrResultExpired) {
		t.Fatalf("expired result error = %v, want ErrResultExpired", err)
	}
}

func TestOldKeyVersionRejected(t *testing.T) {
	a := newAttestation(t)
	result := signedResult("match-1")
	result.Signature = impl.SignResult(result, "secret-1")
	if _, err := a.RotateKey("server-1", "secret-2"); err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	if _, err := a.SubmitResult(result, 1010); !errors.Is(err, impl.ErrKeyVersion) {
		t.Fatalf("old key version error = %v, want ErrKeyVersion", err)
	}
}

func TestConcurrentSubmitOnlyOneWins(t *testing.T) {
	a := newAttestation(t)
	result := signedResult("match-1")
	result.Signature = impl.SignResult(result, "secret-1")
	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i += 1 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := a.SubmitResult(result, 1010)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	success := 0
	for err := range errs {
		if err == nil {
			success += 1
			continue
		}
		if !errors.Is(err, impl.ErrDuplicateResult) {
			t.Fatalf("unexpected concurrent error = %v", err)
		}
	}
	if success != 1 {
		t.Fatalf("success = %d, want exactly 1", success)
	}
}

func TestPendingLimit(t *testing.T) {
	a := impl.NewMatchResultAttestation(impl.AttestationConfig{MaxClockSkewSec: 5, ResultTTLSec: 30, MaxPending: 1, MinScore: 0, MaxScore: 100})
	if _, err := a.RegisterServer("server-1", "secret-1"); err != nil {
		t.Fatalf("RegisterServer failed: %v", err)
	}
	submitSigned(t, a, signedResult("match-1"), "secret-1", 1010)
	second := signedResult("match-2")
	second.Signature = impl.SignResult(second, "secret-1")
	if _, err := a.SubmitResult(second, 1010); !errors.Is(err, impl.ErrPendingFull) {
		t.Fatalf("pending full error = %v, want ErrPendingFull", err)
	}
	if removed := a.PurgeExpired(1100); removed != 1 {
		t.Fatalf("purge removed %d, want 1", removed)
	}
	if _, err := a.SubmitResult(second, 1100); err != nil {
		t.Fatalf("submit after purge failed: %v", err)
	}
}

func TestPurgeExpired(t *testing.T) {
	a := newAttestation(t)
	submitSigned(t, a, signedResult("match-1"), "secret-1", 1010)
	if removed := a.PurgeExpired(1010); removed != 0 {
		t.Fatalf("early purge removed %d, want 0", removed)
	}
	if removed := a.PurgeExpired(1041); removed == 0 {
		t.Fatal("purge removed no expired settlement")
	}
	if _, ok := a.Result("match-1"); ok {
		t.Fatal("expired settlement is still stored")
	}
	if pending := a.Pending(); pending != 0 {
		t.Fatalf("pending = %d, want 0", pending)
	}
}

func TestSnapshotRestore(t *testing.T) {
	a := newAttestation(t)
	submitSigned(t, a, signedResult("match-1"), "secret-1", 1010)
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no data")
	}
	restored := impl.NewMatchResultAttestation(impl.AttestationConfig{MaxClockSkewSec: 5, ResultTTLSec: 30, MaxPending: 4, MinScore: 0, MaxScore: 100})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if settled, ok := restored.Result("match-1"); !ok || settled.MatchID != "match-1" {
		t.Fatalf("restored result = %+v/%v, want match-1", settled, ok)
	}
	if pending := restored.Pending(); pending != 1 {
		t.Fatalf("restored pending = %d, want 1", pending)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.Result("match-1"); !ok {
		t.Fatal("failed restore dropped the existing state")
	}
}

func TestStatsAndServerInfo(t *testing.T) {
	a := newAttestation(t)
	submitSigned(t, a, signedResult("match-1"), "secret-1", 1010)
	bad := signedResult("match-2")
	bad.Signature = "bad"
	if _, err := a.SubmitResult(bad, 1010); !errors.Is(err, impl.ErrSignatureMismatch) {
		t.Fatalf("expected signature mismatch, got %v", err)
	}
	key, ok := a.ServerInfo("server-1")
	if !ok || key.Version != 1 {
		t.Fatalf("ServerInfo = %+v/%v, want version 1", key, ok)
	}
	stats := a.Stats()
	if stats.Servers != 1 || stats.Submitted != 2 || stats.Settled != 1 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want 1 server, 2 submitted, 1 settled, 1 rejected", stats)
	}
}
