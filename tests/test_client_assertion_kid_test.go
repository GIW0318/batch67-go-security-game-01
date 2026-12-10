package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-client-assertion-kid"
)

func testExchangeConfig() impl.ExchangeConfig {
	return impl.ExchangeConfig{KeysPerClient: 4, MaxClients: 32, TokenTTL: 8}
}

func newExchangeGate(t *testing.T) *impl.AssertionExchangeGate {
	t.Helper()
	return impl.NewAssertionExchangeGate(testExchangeConfig())
}

func registerKey(t *testing.T, gate *impl.AssertionExchangeGate, clientID, kid, public string) impl.ClientKey {
	t.Helper()
	key, err := gate.RegisterKey(clientID, kid, public)
	if err != nil {
		t.Fatalf("RegisterKey(%s, %s, %s): %v", clientID, kid, public, err)
	}
	return key
}

func exchangeAssertion(t *testing.T, gate *impl.AssertionExchangeGate, clientID, kid, audience, jti string, epoch uint64) impl.TokenGrant {
	t.Helper()
	grant, err := gate.Exchange(clientID, kid, audience, jti, epoch)
	if err != nil {
		t.Fatalf("Exchange(%s, %s, %s, %s, %d): %v", clientID, kid, audience, jti, epoch, err)
	}
	return grant
}

func TestNewGateStartsEmpty(t *testing.T) {
	cfg := testExchangeConfig()
	gate := impl.NewAssertionExchangeGate(cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.ClientCount(); got != 0 {
		t.Fatalf("ClientCount() = %d, want no clients", got)
	}
	if got := gate.KeyCount("cli-1"); got != 0 {
		t.Fatalf("KeyCount() = %d, want no keys", got)
	}
	if got := gate.TokenCount("cli-1"); got != 0 {
		t.Fatalf("TokenCount() = %d, want no tokens", got)
	}
	if _, ok := gate.Key("cli-1", "kid-1"); ok {
		t.Fatal("Key reported a key that was never registered")
	}
	if got := gate.Keys("cli-1"); len(got) != 0 {
		t.Fatalf("Keys() = %+v, want none", got)
	}
	if got := gate.Tokens("cli-1"); len(got) != 0 {
		t.Fatalf("Tokens() = %+v, want none", got)
	}
	stats := gate.Stats()
	if stats.Clients != 0 || stats.Keys != 0 || stats.Exchanges != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty gate at generation 1", stats)
	}
	key := registerKey(t, gate, "cli-1", "kid-1", "pub-a")
	if key.ClientID != "cli-1" || key.KID != "kid-1" || key.Public != "pub-a" || key.Epoch != 1 || key.State != impl.KeyActive || key.Exchanges != 0 {
		t.Fatalf("RegisterKey = %+v, want an active key at epoch 1", key)
	}
}

func TestConfigureAdoptsNewBounds(t *testing.T) {
	gate := newExchangeGate(t)
	wider := testExchangeConfig()
	wider.KeysPerClient = 6
	wider.MaxClients = 64
	wider.TokenTTL = 12
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	key := registerKey(t, gate, "cli-1", "kid-1", "pub-a")
	if key.Epoch != 1 || key.State != impl.KeyActive {
		t.Fatalf("RegisterKey after configuration = %+v, want an active key at epoch 1", key)
	}
	stats := gate.Stats()
	if stats.Generation != 2 || stats.Clients != 1 || stats.Active != 1 {
		t.Fatalf("Stats() = %+v, want generation 2 and one active key", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testExchangeConfig()
	gate := impl.NewAssertionExchangeGate(cfg)
	cases := []struct {
		name string
		cfg  impl.ExchangeConfig
	}{
		{"zero keys", impl.ExchangeConfig{KeysPerClient: 0, MaxClients: 4, TokenTTL: 4}},
		{"negative keys", impl.ExchangeConfig{KeysPerClient: -2, MaxClients: 4, TokenTTL: 4}},
		{"zero clients", impl.ExchangeConfig{KeysPerClient: 2, MaxClients: 0, TokenTTL: 4}},
		{"zero ttl", impl.ExchangeConfig{KeysPerClient: 2, MaxClients: 4, TokenTTL: 0}},
	}
	for _, testCase := range cases {
		if err := gate.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestRegisterKeyAndExchange(t *testing.T) {
	gate := newExchangeGate(t)
	registerKey(t, gate, "cli-1", "kid-1", "pub-a")
	grant := exchangeAssertion(t, gate, "cli-1", "kid-1", "aud-api", "jti-1", 1)
	if grant.ClientID != "cli-1" || grant.KID != "kid-1" || grant.Audience != "aud-api" {
		t.Fatalf("Exchange = %+v, want a token for cli-1/kid-1 at aud-api", grant)
	}
	if len(grant.Token) == 0 || grant.Epoch != 1 || grant.ExpiresIn != testExchangeConfig().TokenTTL || grant.Serial != 1 {
		t.Fatalf("Exchange = %+v, want serial 1 at epoch 1 with the configured lifetime", grant)
	}
	if got := gate.TokenCount("cli-1"); got != 1 {
		t.Fatalf("TokenCount() = %d, want 1", got)
	}
	key, ok := gate.Key("cli-1", "kid-1")
	if !ok || key.Exchanges != 1 || key.State != impl.KeyActive {
		t.Fatalf("Key = %+v/%v, want one exchange on an active key", key, ok)
	}
	tokens := gate.Tokens("cli-1")
	if len(tokens) != 1 || tokens[0].Token != grant.Token {
		t.Fatalf("Tokens() = %+v, want the issued token", tokens)
	}
	stats := gate.Stats()
	if stats.Clients != 1 || stats.Keys != 1 || stats.Active != 1 || stats.Tokens != 1 || stats.Exchanges != 1 {
		t.Fatalf("Stats() = %+v, want one client with one token", stats)
	}
}

func TestCheckTokenValid(t *testing.T) {
	gate := newExchangeGate(t)
	registerKey(t, gate, "cli-1", "kid-1", "pub-a")
	grant := exchangeAssertion(t, gate, "cli-1", "kid-1", "aud-api", "jti-1", 1)
	verdict, err := gate.CheckToken(grant.Token, "aud-api")
	if err != nil {
		t.Fatalf("CheckToken: %v", err)
	}
	if !verdict.Valid || verdict.Reason != impl.ReasonValid {
		t.Fatalf("CheckToken = %+v, want a valid verdict", verdict)
	}
	if verdict.ClientID != "cli-1" || verdict.KID != "kid-1" || verdict.Audience != "aud-api" || verdict.Epoch != 1 {
		t.Fatalf("CheckToken = %+v, want the bound client, key, audience and epoch", verdict)
	}
	stats := gate.Stats()
	if stats.Checks != 1 || stats.Valid != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one valid check", stats)
	}
}

func TestRetireKeyReport(t *testing.T) {
	gate := newExchangeGate(t)
	registerKey(t, gate, "cli-1", "kid-1", "pub-a")
	exchangeAssertion(t, gate, "cli-1", "kid-1", "aud-api", "jti-1", 1)
	report, err := gate.RetireKey("cli-1", "kid-1", 1)
	if err != nil {
		t.Fatalf("RetireKey: %v", err)
	}
	if report.ClientID != "cli-1" || report.KID != "kid-1" || report.Epoch != 2 {
		t.Fatalf("RetireKey = %+v, want the key retired at generation 2", report)
	}
	if report.Tokens != 1 || report.Keys != 1 || report.Generation != 3 {
		t.Fatalf("RetireKey = %+v, want one token invalidated at generation 3", report)
	}
	key, ok := gate.Key("cli-1", "kid-1")
	if !ok || key.State != impl.KeyRetired || key.Epoch != 1 {
		t.Fatalf("Key = %+v/%v, want the retired key", key, ok)
	}
	if got := gate.TokenCount("cli-1"); got != 0 {
		t.Fatalf("TokenCount() = %d, want the tokens of the retired key invalidated", got)
	}
	stats := gate.Stats()
	if stats.Active != 0 || stats.Retired != 1 || stats.Tokens != 0 {
		t.Fatalf("Stats() = %+v, want one retired key and no live token", stats)
	}
}

func TestRevokeToken(t *testing.T) {
	gate := newExchangeGate(t)
	registerKey(t, gate, "cli-1", "kid-1", "pub-a")
	grant := exchangeAssertion(t, gate, "cli-1", "kid-1", "aud-api", "jti-1", 1)
	revoked, err := gate.RevokeToken(grant.Token)
	if err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	if !revoked {
		t.Fatal("RevokeToken reported that a live token was absent")
	}
	if _, err := gate.CheckToken(grant.Token, "aud-api"); !errors.Is(err, impl.ErrTokenRevoked) {
		t.Fatalf("CheckToken after revocation = %v, want ErrTokenRevoked", err)
	}
	again, err := gate.RevokeToken(grant.Token)
	if err != nil {
		t.Fatalf("repeated RevokeToken: %v", err)
	}
	if again {
		t.Fatal("repeated RevokeToken reported a second revocation")
	}
	if got := gate.TokenCount("cli-1"); got != 0 {
		t.Fatalf("TokenCount() = %d, want 0", got)
	}
	stats := gate.Stats()
	if stats.Tokens != 0 || stats.Checks != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one rejected check and no live token", stats)
	}
}

func TestRegisterKeyRejectsInvalidInput(t *testing.T) {
	cfg := testExchangeConfig()
	cfg.MaxClients = 2
	gate := impl.NewAssertionExchangeGate(cfg)
	registerKey(t, gate, "cli-1", "kid-1", "pub-a")
	registerKey(t, gate, "cli-2", "kid-1", "pub-b")
	if _, err := gate.RegisterKey("cli-3", "kid-1", "pub-c"); !errors.Is(err, impl.ErrClientLimit) {
		t.Fatalf("RegisterKey for a third client = %v, want ErrClientLimit", err)
	}
	if _, err := gate.RegisterKey("", "kid-1", "pub-c"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterKey with an empty client = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.RegisterKey("cli-1", "", "pub-c"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterKey with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.RegisterKey("cli-1", "kid-2", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterKey with an empty public reference = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.RegisterKey("cli-1", "kid-1", "pub-c"); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate RegisterKey = %v, want ErrKeyExists", err)
	}
	if got := gate.ClientCount(); got != 2 {
		t.Fatalf("ClientCount() = %d, want 2", got)
	}
	if got := gate.KeyCount("cli-1"); got != 1 {
		t.Fatalf("KeyCount(cli-1) = %d, want the single accepted key", got)
	}
}

func TestExchangeRejectsInvalidInput(t *testing.T) {
	gate := newExchangeGate(t)
	registerKey(t, gate, "cli-1", "kid-1", "pub-a")
	if _, err := gate.Exchange("cli-9", "kid-1", "aud-api", "jti-1", 1); !errors.Is(err, impl.ErrClientUnknown) {
		t.Fatalf("Exchange for an unknown client = %v, want ErrClientUnknown", err)
	}
	if _, err := gate.Exchange("cli-1", "kid-9", "aud-api", "jti-1", 1); !errors.Is(err, impl.ErrKeyUnknown) {
		t.Fatalf("Exchange with an unknown key = %v, want ErrKeyUnknown", err)
	}
	if _, err := gate.Exchange("cli-1", "kid-1", "", "jti-1", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Exchange with an empty audience = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Exchange("cli-1", "kid-1", "aud-api", "", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Exchange with an empty assertion identifier = %v, want ErrInvalidArgument", err)
	}
	if got := gate.TokenCount("cli-1"); got != 0 {
		t.Fatalf("TokenCount() = %d, want no token from a rejected exchange", got)
	}
	stats := gate.Stats()
	if stats.Exchanges != 0 || stats.Rejected != 4 || stats.Tokens != 0 {
		t.Fatalf("Stats() = %+v, want four rejections and no exchange", stats)
	}
}

func TestCheckTokenRejectsUnknown(t *testing.T) {
	gate := newExchangeGate(t)
	registerKey(t, gate, "cli-1", "kid-1", "pub-a")
	exchangeAssertion(t, gate, "cli-1", "kid-1", "aud-api", "jti-1", 1)
	if _, err := gate.CheckToken("token-unknown", "aud-api"); !errors.Is(err, impl.ErrTokenUnknown) {
		t.Fatalf("CheckToken of an unknown value = %v, want ErrTokenUnknown", err)
	}
	if _, err := gate.CheckToken("", "aud-api"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CheckToken with an empty value = %v, want ErrInvalidArgument", err)
	}
	if got := gate.TokenCount("cli-1"); got != 1 {
		t.Fatalf("TokenCount() = %d, want the live token untouched", got)
	}
	stats := gate.Stats()
	if stats.Unknown != 1 || stats.Checks != 0 {
		t.Fatalf("Stats() = %+v, want one unknown token and no valid check", stats)
	}
}

func TestKeyCapacityRejectsOverflow(t *testing.T) {
	cfg := testExchangeConfig()
	cfg.KeysPerClient = 2
	gate := impl.NewAssertionExchangeGate(cfg)
	registerKey(t, gate, "cli-1", "kid-1", "pub-a")
	registerKey(t, gate, "cli-1", "kid-2", "pub-b")
	if got := gate.KeyCount("cli-1"); got != 2 {
		t.Fatalf("KeyCount() = %d, want 2", got)
	}
	if _, err := gate.RegisterKey("cli-1", "kid-3", "pub-c"); !errors.Is(err, impl.ErrKeyLimit) {
		t.Fatalf("RegisterKey beyond the per-client capacity = %v, want ErrKeyLimit", err)
	}
	if got := gate.KeyCount("cli-1"); got != 2 {
		t.Fatalf("KeyCount() after the rejected key = %d, want 2", got)
	}
	if _, ok := gate.Key("cli-1", "kid-3"); ok {
		t.Fatal("Key reported a rejected key")
	}
}

func TestCompactStaysWithinBudget(t *testing.T) {
	cfg := testExchangeConfig()
	cfg.KeysPerClient = 2
	cfg.TokenTTL = 2
	gate := impl.NewAssertionExchangeGate(cfg)
	registerKey(t, gate, "cli-1", "kid-1", "pub-a")
	grant := exchangeAssertion(t, gate, "cli-1", "kid-1", "aud-api", "jti-1", 1)
	expired, err := gate.AdvanceRound(cfg.TokenTTL)
	if err != nil {
		t.Fatalf("AdvanceRound: %v", err)
	}
	if expired != 1 {
		t.Fatalf("AdvanceRound expired %d tokens, want 1", expired)
	}
	report, err := gate.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.Examined < 1 || report.Examined > cfg.KeysPerClient {
		t.Fatalf("Compact examined %d records, want between 1 and %d", report.Examined, cfg.KeysPerClient)
	}
	if report.KeysDropped != 0 || report.TokensDropped != 1 {
		t.Fatalf("Compact = %+v, want one expired token dropped", report)
	}
	if report.Generation < 2 {
		t.Fatalf("Compact generation = %d, want an advanced generation after a change", report.Generation)
	}
	if got := gate.TokenCount("cli-1"); got != 0 {
		t.Fatalf("TokenCount() = %d, want the expired token removed", got)
	}
	if _, err := gate.CheckToken(grant.Token, "aud-api"); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("CheckToken of the expired token = %v, want ErrTokenExpired", err)
	}
}

func TestSnapshotRoundTripKeepsKeysAndTokens(t *testing.T) {
	cfg := testExchangeConfig()
	gate := impl.NewAssertionExchangeGate(cfg)
	registerKey(t, gate, "cli-1", "kid-1", "pub-a")
	grant := exchangeAssertion(t, gate, "cli-1", "kid-1", "aud-api", "jti-1", 1)
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewAssertionExchangeGate(impl.ExchangeConfig{KeysPerClient: 1, MaxClients: 1, TokenTTL: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.ClientCount(); got != 1 {
		t.Fatalf("ClientCount() after restore = %d, want 1", got)
	}
	key, ok := fresh.Key("cli-1", "kid-1")
	if !ok || key.State != impl.KeyActive || key.Epoch != 1 {
		t.Fatalf("Key after restore = %+v/%v, want the active key at epoch 1", key, ok)
	}
	if got := fresh.TokenCount("cli-1"); got != 1 {
		t.Fatalf("TokenCount() after restore = %d, want 1", got)
	}
	verdict, err := fresh.CheckToken(grant.Token, "aud-api")
	if err != nil {
		t.Fatalf("CheckToken after restore: %v", err)
	}
	if !verdict.Valid || verdict.Audience != "aud-api" {
		t.Fatalf("CheckToken after restore = %+v, want the restored token accepted", verdict)
	}
	registerKey(t, fresh, "cli-1", "kid-2", "pub-b")
	second := exchangeAssertion(t, fresh, "cli-1", "kid-2", "aud-billing", "jti-2", 1)
	if second.Audience != "aud-billing" || second.Epoch != 1 {
		t.Fatalf("Exchange after restore = %+v, want a token at epoch 1", second)
	}
	stats := fresh.Stats()
	if stats.Clients != 1 || stats.Keys != 2 || stats.Active != 2 || stats.Tokens != 2 || stats.Exchanges != 2 {
		t.Fatalf("Stats() after restore = %+v, want two keys and two tokens", stats)
	}
}

func TestParallelExchangesForSeparateClients(t *testing.T) {
	cfg := testExchangeConfig()
	cfg.MaxClients = 16
	gate := impl.NewAssertionExchangeGate(cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			clientID := fmt.Sprintf("cli-%d", index+1)
			kid := fmt.Sprintf("kid-%d", index+1)
			if _, err := gate.RegisterKey(clientID, kid, fmt.Sprintf("pub-%d", index+1)); err != nil {
				failures <- fmt.Errorf("RegisterKey(%s): %w", clientID, err)
				return
			}
			grant, err := gate.Exchange(clientID, kid, "aud-api", fmt.Sprintf("jti-%d", index+1), 1)
			if err != nil {
				failures <- fmt.Errorf("Exchange(%s): %w", clientID, err)
				return
			}
			if len(grant.Token) == 0 || grant.ClientID != clientID {
				failures <- fmt.Errorf("Exchange(%s) = %+v, want a token for the client", clientID, grant)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel client: %v", err)
	}
	if got := gate.ClientCount(); got != 6 {
		t.Fatalf("ClientCount() = %d, want six independent clients", got)
	}
	for i := 0; i < 6; i++ {
		clientID := fmt.Sprintf("cli-%d", i+1)
		if got := gate.TokenCount(clientID); got != 1 {
			t.Fatalf("TokenCount(%s) = %d, want 1", clientID, got)
		}
	}
	stats := gate.Stats()
	if stats.Clients != 6 || stats.Keys != 6 || stats.Tokens != 6 || stats.Exchanges != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six clients with one token each", stats)
	}
}

func TestExchangeBatchIssuesInOrder(t *testing.T) {
	gate := newExchangeGate(t)
	registerKey(t, gate, "cli-1", "kid-1", "pub-a")
	registerKey(t, gate, "cli-2", "kid-2", "pub-b")
	assertions := []impl.ClientAssertion{
		{ClientID: "cli-1", KID: "kid-1", Audience: "aud-api", JTI: "jti-1", Epoch: 1},
		{ClientID: "cli-2", KID: "kid-2", Audience: "aud-billing", JTI: "jti-2", Epoch: 1},
	}
	grants, err := gate.ExchangeBatch(assertions)
	if err != nil {
		t.Fatalf("ExchangeBatch: %v", err)
	}
	if len(grants) != 2 {
		t.Fatalf("ExchangeBatch returned %d grants, want 2", len(grants))
	}
	if grants[0].ClientID != "cli-1" || grants[0].Audience != "aud-api" || grants[0].Serial != 1 {
		t.Fatalf("ExchangeBatch grant 0 = %+v, want the first client token", grants[0])
	}
	if grants[1].ClientID != "cli-2" || grants[1].Audience != "aud-billing" || grants[1].Serial != 1 {
		t.Fatalf("ExchangeBatch grant 1 = %+v, want the second client token", grants[1])
	}
	invalid := []impl.ClientAssertion{
		{ClientID: "cli-9", KID: "kid-9", Audience: "aud-api", JTI: "jti-4", Epoch: 1},
		{ClientID: "cli-1", KID: "kid-1", Audience: "aud-api", JTI: "jti-3", Epoch: 1},
	}
	if _, err := gate.ExchangeBatch(invalid); !errors.Is(err, impl.ErrClientUnknown) {
		t.Fatalf("ExchangeBatch with an unknown client = %v, want ErrClientUnknown", err)
	}
	if got := gate.TokenCount("cli-1"); got != 1 {
		t.Fatalf("TokenCount(cli-1) = %d, want the batch to stop before writing", got)
	}
	stats := gate.Stats()
	if stats.Exchanges != 2 || stats.Tokens != 2 || stats.Clients != 2 {
		t.Fatalf("Stats() = %+v, want two exchanges across two clients", stats)
	}
}
