package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-net-05"
)

func newQUICGate(t *testing.T) *impl.QUICRetryTokenGate {
	t.Helper()
	return impl.NewQUICRetryTokenGate(impl.QUICConfig{TokenTTLSec: 30, ClockSkewSec: 1, MaxTokens: 4})
}

func issueQUIC(t *testing.T, g *impl.QUICRetryTokenGate, addr, dcid string, now int64) impl.QUICRetryToken {
	t.Helper()
	token, err := g.IssueToken(addr, dcid, now)
	if err != nil {
		t.Fatalf("IssueToken failed: %v", err)
	}
	return token
}

func TestConfigAndIssueToken(t *testing.T) {
	cfg := impl.QUICConfig{TokenTTLSec: 30, ClockSkewSec: 1, MaxTokens: 4}
	g := impl.NewQUICRetryTokenGate(cfg)
	if got := g.Config(); got != cfg {
		t.Fatalf("Config = %+v, want %+v", got, cfg)
	}
	token := issueQUIC(t, g, "10.0.0.1:4433", "dcid-1", 1000)
	if token.Value == "" || token.ClientAddr != "10.0.0.1:4433" || token.OriginalDCID != "dcid-1" {
		t.Fatalf("token = %+v, want value bound to address and dcid", token)
	}
	if token.ExpiresAt != 1030 || token.Uses != 0 || token.Revoked {
		t.Fatalf("token = %+v, want expiry 1030, zero uses and active", token)
	}
	if info, ok := g.TokenInfo(token.Value); !ok || info.Value != token.Value {
		t.Fatalf("TokenInfo = %+v/%v, want the issued token", info, ok)
	}
}

func TestIssueTokenRejectsBlankInput(t *testing.T) {
	g := newQUICGate(t)
	if _, err := g.IssueToken("", "dcid-1", 1000); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank address error = %v, want ErrInvalidRequest", err)
	}
	if _, err := g.IssueToken("10.0.0.1:4433", "", 1000); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank dcid error = %v, want ErrInvalidRequest", err)
	}
}

func TestValidateUnknownToken(t *testing.T) {
	g := newQUICGate(t)
	if _, err := g.ValidateToken("ghost", "10.0.0.1:4433", "dcid-1", 1000); !errors.Is(err, impl.ErrTokenUnknown) {
		t.Fatalf("unknown token error = %v, want ErrTokenUnknown", err)
	}
	if _, err := g.RedeemToken("ghost", "10.0.0.1:4433", "dcid-1", 1000); !errors.Is(err, impl.ErrTokenUnknown) {
		t.Fatalf("unknown redeem error = %v, want ErrTokenUnknown", err)
	}
}

func TestAddressBinding(t *testing.T) {
	g := newQUICGate(t)
	token := issueQUIC(t, g, "10.0.0.1:4433", "dcid-1", 1000)
	if _, err := g.RedeemToken(token.Value, "10.0.0.2:4433", "dcid-1", 1000); !errors.Is(err, impl.ErrAddressMismatch) {
		t.Fatalf("address mismatch error = %v, want ErrAddressMismatch", err)
	}
	if _, err := g.RedeemToken(token.Value, "10.0.0.1:4433", "dcid-1", 1000); err != nil {
		t.Fatalf("redeem after address rejection failed: %v", err)
	}
}

func TestConnectionBinding(t *testing.T) {
	g := newQUICGate(t)
	token := issueQUIC(t, g, "10.0.0.1:4433", "dcid-1", 1000)
	if _, err := g.RedeemToken(token.Value, "10.0.0.1:4433", "dcid-2", 1000); !errors.Is(err, impl.ErrDCIDMismatch) {
		t.Fatalf("dcid mismatch error = %v, want ErrDCIDMismatch", err)
	}
	if _, err := g.RedeemToken(token.Value, "10.0.0.1:4433", "dcid-1", 1000); err != nil {
		t.Fatalf("redeem after dcid rejection failed: %v", err)
	}
}

func TestValidateDoesNotConsume(t *testing.T) {
	g := newQUICGate(t)
	token := issueQUIC(t, g, "10.0.0.1:4433", "dcid-1", 1000)
	for i := 0; i < 3; i += 1 {
		validated, err := g.ValidateToken(token.Value, "10.0.0.1:4433", "dcid-1", 1000)
		if err != nil {
			t.Fatalf("ValidateToken %d failed: %v", i, err)
		}
		if validated.Uses != 0 {
			t.Fatalf("validate reported uses = %d, want 0", validated.Uses)
		}
	}
	redeemed, err := g.RedeemToken(token.Value, "10.0.0.1:4433", "dcid-1", 1000)
	if err != nil {
		t.Fatalf("RedeemToken failed: %v", err)
	}
	if redeemed.Uses != 1 {
		t.Fatalf("redeemed uses = %d, want 1", redeemed.Uses)
	}
}

func TestRedeemSingleUse(t *testing.T) {
	g := newQUICGate(t)
	token := issueQUIC(t, g, "10.0.0.1:4433", "dcid-1", 1000)
	if _, err := g.RedeemToken(token.Value, "10.0.0.1:4433", "dcid-1", 1000); err != nil {
		t.Fatalf("first redeem failed: %v", err)
	}
	if _, err := g.RedeemToken(token.Value, "10.0.0.1:4433", "dcid-1", 1000); !errors.Is(err, impl.ErrTokenReused) {
		t.Fatalf("second redeem error = %v, want ErrTokenReused", err)
	}
}

func TestExpiredToken(t *testing.T) {
	g := newQUICGate(t)
	token := issueQUIC(t, g, "10.0.0.1:4433", "dcid-1", 1000)
	if _, err := g.RedeemToken(token.Value, "10.0.0.1:4433", "dcid-1", 1031); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("expired token error = %v, want ErrTokenExpired", err)
	}
}

func TestRevokeToken(t *testing.T) {
	g := newQUICGate(t)
	if err := g.RevokeToken("ghost"); !errors.Is(err, impl.ErrTokenUnknown) {
		t.Fatalf("unknown revoke error = %v, want ErrTokenUnknown", err)
	}
	token := issueQUIC(t, g, "10.0.0.1:4433", "dcid-1", 1000)
	if err := g.RevokeToken(token.Value); err != nil {
		t.Fatalf("RevokeToken failed: %v", err)
	}
	if info, ok := g.TokenInfo(token.Value); !ok || !info.Revoked {
		t.Fatalf("token = %+v/%v, want revoked", info, ok)
	}
	if _, err := g.RedeemToken(token.Value, "10.0.0.1:4433", "dcid-1", 1000); !errors.Is(err, impl.ErrTokenRevoked) {
		t.Fatalf("revoked redeem error = %v, want ErrTokenRevoked", err)
	}
}

func TestPurgeExpired(t *testing.T) {
	g := newQUICGate(t)
	token := issueQUIC(t, g, "10.0.0.1:4433", "dcid-1", 1000)
	if removed := g.PurgeExpired(1000); removed != 0 {
		t.Fatalf("early purge removed %d, want 0", removed)
	}
	if removed := g.PurgeExpired(1031); removed == 0 {
		t.Fatal("purge removed no expired token")
	}
	if _, ok := g.TokenInfo(token.Value); ok {
		t.Fatal("purged token is still stored")
	}
	if _, err := g.ValidateToken(token.Value, "10.0.0.1:4433", "dcid-1", 1031); !errors.Is(err, impl.ErrTokenUnknown) {
		t.Fatalf("purged validate error = %v, want ErrTokenUnknown", err)
	}
}

func TestTokenTableLimit(t *testing.T) {
	g := impl.NewQUICRetryTokenGate(impl.QUICConfig{TokenTTLSec: 30, ClockSkewSec: 1, MaxTokens: 1})
	issueQUIC(t, g, "10.0.0.1:4433", "dcid-1", 1000)
	if _, err := g.IssueToken("10.0.0.2:4433", "dcid-2", 1000); !errors.Is(err, impl.ErrTokenTableFull) {
		t.Fatalf("table full error = %v, want ErrTokenTableFull", err)
	}
	if removed := g.PurgeExpired(1031); removed != 1 {
		t.Fatalf("purge removed %d, want 1", removed)
	}
	if _, err := g.IssueToken("10.0.0.2:4433", "dcid-2", 2000); err != nil {
		t.Fatalf("issue after purge failed: %v", err)
	}
}

func TestConcurrentRedeemOnlyOneWins(t *testing.T) {
	g := newQUICGate(t)
	token := issueQUIC(t, g, "10.0.0.1:4433", "dcid-1", 1000)
	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i += 1 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := g.RedeemToken(token.Value, "10.0.0.1:4433", "dcid-1", 1000)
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
		if !errors.Is(err, impl.ErrTokenReused) {
			t.Fatalf("unexpected concurrent error = %v", err)
		}
	}
	if success != 1 {
		t.Fatalf("success = %d, want exactly 1", success)
	}
}

func TestTokensAreIndependent(t *testing.T) {
	g := newQUICGate(t)
	first := issueQUIC(t, g, "10.0.0.1:4433", "dcid-1", 1000)
	second := issueQUIC(t, g, "10.0.0.2:4433", "dcid-2", 1000)
	if _, err := g.RedeemToken(first.Value, "10.0.0.1:4433", "dcid-1", 1000); err != nil {
		t.Fatalf("first redeem failed: %v", err)
	}
	if _, err := g.ValidateToken(second.Value, "10.0.0.2:4433", "dcid-2", 1000); err != nil {
		t.Fatalf("second token was affected by the first redemption: %v", err)
	}
	if _, err := g.RedeemToken(second.Value, "10.0.0.1:4433", "dcid-2", 1000); !errors.Is(err, impl.ErrAddressMismatch) {
		t.Fatalf("second token address check error = %v, want ErrAddressMismatch", err)
	}
}

func TestSnapshotRestore(t *testing.T) {
	g := newQUICGate(t)
	token := issueQUIC(t, g, "10.0.0.1:4433", "dcid-1", 1000)
	if _, err := g.RedeemToken(token.Value, "10.0.0.1:4433", "dcid-1", 1000); err != nil {
		t.Fatalf("RedeemToken failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no data")
	}
	restored := impl.NewQUICRetryTokenGate(impl.QUICConfig{TokenTTLSec: 30, ClockSkewSec: 1, MaxTokens: 4})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	info, ok := restored.TokenInfo(token.Value)
	if !ok || info.Uses != 1 {
		t.Fatalf("restored token = %+v/%v, want one use", info, ok)
	}
	if _, err := restored.RedeemToken(token.Value, "10.0.0.1:4433", "dcid-1", 1000); !errors.Is(err, impl.ErrTokenReused) {
		t.Fatalf("restored redeem error = %v, want ErrTokenReused", err)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.TokenInfo(token.Value); !ok {
		t.Fatal("failed restore dropped the existing state")
	}
}

func TestStatsCounters(t *testing.T) {
	g := newQUICGate(t)
	first := issueQUIC(t, g, "10.0.0.1:4433", "dcid-1", 1000)
	issueQUIC(t, g, "10.0.0.2:4433", "dcid-2", 1000)
	if _, err := g.ValidateToken(first.Value, "10.0.0.1:4433", "dcid-1", 1000); err != nil {
		t.Fatalf("ValidateToken failed: %v", err)
	}
	if _, err := g.RedeemToken(first.Value, "10.0.0.1:4433", "dcid-1", 1000); err != nil {
		t.Fatalf("RedeemToken failed: %v", err)
	}
	if _, err := g.RedeemToken(first.Value, "10.0.0.1:4433", "dcid-1", 1000); !errors.Is(err, impl.ErrTokenReused) {
		t.Fatalf("expected reuse error, got %v", err)
	}
	stats := g.Stats()
	if stats.Issued != 2 || stats.Validated != 1 || stats.Redeemed != 1 || stats.Rejected == 0 {
		t.Fatalf("stats = %+v, want 2 issued, 1 validated, 1 redeemed and rejections", stats)
	}
}
