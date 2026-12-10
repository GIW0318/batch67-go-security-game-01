package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-oauth-state-ledger"
)

func oauthTestConfig() impl.LedgerConfig {
	return impl.LedgerConfig{
		MaxStates:       8,
		MaxClientStates: 8,
		StateLifetime:   2,
		NonceRetention:  1,
	}
}

func mustIssueOAuthState(t *testing.T, l *impl.OAuthStateLedger, stateID, clientID, nonce string) impl.StateRecord {
	t.Helper()
	record, err := l.IssueState(impl.StateSpec{
		StateID:  stateID,
		ClientID: clientID,
		Subject:  "subject-" + stateID,
	}, nonce)
	if err != nil {
		t.Fatalf("IssueState(%q, %q, %q): %v", stateID, clientID, nonce, err)
	}
	return record
}

func mustRedeemOAuthState(t *testing.T, l *impl.OAuthStateLedger, stateID, nonce string) impl.Redemption {
	t.Helper()
	record, err := l.Redeem(stateID, nonce)
	if err != nil {
		t.Fatalf("Redeem(%q, %q): %v", stateID, nonce, err)
	}
	return record
}

func TestConfigureRejectsDegenerateOAuthBounds(t *testing.T) {
	l := impl.NewOAuthStateLedger(oauthTestConfig())
	if err := l.Configure(impl.LedgerConfig{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := l.Config(); got != oauthTestConfig() {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesTighterClientBudget(t *testing.T) {
	l := impl.NewOAuthStateLedger(oauthTestConfig())
	cfg := impl.LedgerConfig{
		MaxStates:       4,
		MaxClientStates: 1,
		StateLifetime:   3,
		NonceRetention:  2,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config after configure = %+v, want %+v", got, cfg)
	}
	mustIssueOAuthState(t, l, "state-a1", "client-a", "nonce-a1")
	if _, err := l.IssueState(impl.StateSpec{StateID: "state-a2", ClientID: "client-a", Subject: "subject-a2"}, "nonce-a2"); !errors.Is(err, impl.ErrClientBudget) {
		t.Fatalf("second client-a issue error = %v, want ErrClientBudget", err)
	}
	mustIssueOAuthState(t, l, "state-b1", "client-b", "nonce-b1")
	if got := l.ClientUsage("client-a"); got != 1 {
		t.Fatalf("client-a usage = %d, want 1", got)
	}
	if got := l.StateCount(); got != 2 {
		t.Fatalf("StateCount = %d, want 2", got)
	}
	if stats := l.Stats(); stats.Issued != 2 || stats.States != 2 {
		t.Fatalf("stats = %+v, want two issued states", stats)
	}
}

func TestRotateGenerationStampsIssuedStates(t *testing.T) {
	l := impl.NewOAuthStateLedger(oauthTestConfig())
	first := mustIssueOAuthState(t, l, "state-first", "client-a", "nonce-first")
	if first.Generation != 1 || first.Status != impl.StatePending {
		t.Fatalf("first state = %+v, want a pending state at generation 1", first)
	}
	if got := l.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	if got := l.Generation(); got != 2 {
		t.Fatalf("Generation = %d, want 2", got)
	}
	second := mustIssueOAuthState(t, l, "state-second", "client-a", "nonce-second")
	if second.Generation != 2 {
		t.Fatalf("second state generation = %d, want 2", second.Generation)
	}
	if stored, ok := l.State("state-first"); !ok || stored.Generation != 1 {
		t.Fatalf("first state after rotation = %+v/%v, want generation 1", stored, ok)
	}
	if stats := l.Stats(); stats.Issued != 2 || stats.Generation != 2 {
		t.Fatalf("stats = %+v, want two issues at generation 2", stats)
	}
}

func TestIssueStateStartsPendingAndCounts(t *testing.T) {
	l := impl.NewOAuthStateLedger(oauthTestConfig())
	record := mustIssueOAuthState(t, l, "state-valid", "client-a", "nonce-valid")
	if record.StateID != "state-valid" || record.ClientID != "client-a" || record.Subject != "subject-state-valid" {
		t.Fatalf("issued state = %+v, want the issued identity", record)
	}
	if record.Status != impl.StatePending || record.Generation != 1 {
		t.Fatalf("issued state = %+v, want pending at generation 1", record)
	}
	if got := l.StateCount(); got != 1 {
		t.Fatalf("StateCount = %d, want 1", got)
	}
	if got := l.ClientUsage("client-a"); got != 1 {
		t.Fatalf("ClientUsage = %d, want 1", got)
	}
	stored, ok := l.State("state-valid")
	if !ok || stored.ClientID != "client-a" || stored.Subject != "subject-state-valid" || stored.Status != impl.StatePending {
		t.Fatalf("stored state = %+v/%v, want the pending state", stored, ok)
	}
	if states := l.States(); len(states) != 1 || states[0].StateID != "state-valid" {
		t.Fatalf("States = %+v, want the single state", states)
	}
	nonce, ok := l.Nonce("nonce-valid")
	if !ok || nonce.Nonce != "nonce-valid" || nonce.ClientID != "client-a" || nonce.Status != impl.NonceFresh || nonce.Generation != 1 {
		t.Fatalf("nonce = %+v/%v, want a fresh nonce at generation 1", nonce, ok)
	}
	if got := l.NonceCount(); got != 1 {
		t.Fatalf("NonceCount = %d, want 1", got)
	}
	if nonces := l.Nonces(); len(nonces) != 1 || nonces[0].Nonce != "nonce-valid" {
		t.Fatalf("Nonces = %+v, want the single nonce", nonces)
	}
	stats := l.Stats()
	if stats.States != 1 || stats.Pending != 1 || stats.Issued != 1 || stats.Nonces != 1 || stats.FreshNonces != 1 {
		t.Fatalf("stats = %+v, want one pending state and one fresh nonce", stats)
	}
}

func TestRedeemConsumesStateAndBurnsNonce(t *testing.T) {
	l := impl.NewOAuthStateLedger(oauthTestConfig())
	mustIssueOAuthState(t, l, "state-redeem", "client-a", "nonce-redeem")
	redemption := mustRedeemOAuthState(t, l, "state-redeem", "nonce-redeem")
	if redemption.StateID != "state-redeem" || redemption.ClientID != "client-a" || redemption.Subject != "subject-state-redeem" {
		t.Fatalf("redemption = %+v, want the state identity", redemption)
	}
	if redemption.Nonce != "nonce-redeem" || redemption.Generation != 1 {
		t.Fatalf("redemption = %+v, want the nonce at generation 1", redemption)
	}
	if stored, ok := l.State("state-redeem"); !ok || stored.Status != impl.StateRedeemed {
		t.Fatalf("state after redeem = %+v/%v, want redeemed", stored, ok)
	}
	nonce, ok := l.Nonce("nonce-redeem")
	if !ok || nonce.Status != impl.NonceBurned || nonce.Generation != 1 {
		t.Fatalf("nonce after redeem = %+v/%v, want burned", nonce, ok)
	}
	if got := l.RedemptionCount(); got != 1 {
		t.Fatalf("RedemptionCount = %d, want 1", got)
	}
	if stored, ok := l.Redemption("state-redeem"); !ok || stored.Nonce != "nonce-redeem" {
		t.Fatalf("stored redemption = %+v/%v, want the exchange", stored, ok)
	}
	if redemptions := l.Redemptions(); len(redemptions) != 1 || redemptions[0].StateID != "state-redeem" {
		t.Fatalf("Redemptions = %+v, want the single exchange", redemptions)
	}
	verdict, err := l.VerifyState("state-redeem")
	if err != nil {
		t.Fatalf("VerifyState: %v", err)
	}
	if verdict.Usable || verdict.Reason != impl.ReasonRedeemed || verdict.Generation != 1 {
		t.Fatalf("verdict = %+v, want an unusable redeemed state", verdict)
	}
	if _, err := l.Redeem("state-redeem", "nonce-redeem"); !errors.Is(err, impl.ErrStateConsumed) {
		t.Fatalf("repeated redeem error = %v, want ErrStateConsumed", err)
	}
	if got := l.RedemptionCount(); got != 1 {
		t.Fatalf("RedemptionCount after repeated redeem = %d, want 1", got)
	}
	stats := l.Stats()
	if stats.Redemptions != 1 || stats.Redeemed != 1 || stats.BurnedNonces != 1 || stats.FreshNonces != 0 {
		t.Fatalf("stats = %+v, want one redemption and one burned nonce", stats)
	}
}

func TestRedeemRejectsNonceOfAnotherState(t *testing.T) {
	l := impl.NewOAuthStateLedger(oauthTestConfig())
	mustIssueOAuthState(t, l, "state-one", "client-a", "nonce-one")
	mustIssueOAuthState(t, l, "state-two", "client-b", "nonce-two")
	if _, err := l.Redeem("state-one", "nonce-two"); !errors.Is(err, impl.ErrNonceMismatch) {
		t.Fatalf("mismatched nonce error = %v, want ErrNonceMismatch", err)
	}
	for _, stateID := range []string{"state-one", "state-two"} {
		if stored, ok := l.State(stateID); !ok || stored.Status != impl.StatePending {
			t.Fatalf("state %q after rejected redeem = %+v/%v, want pending", stateID, stored, ok)
		}
	}
	if got := l.RedemptionCount(); got != 0 {
		t.Fatalf("RedemptionCount after rejected redeem = %d, want 0", got)
	}
	redemption := mustRedeemOAuthState(t, l, "state-one", "nonce-one")
	if redemption.Nonce != "nonce-one" {
		t.Fatalf("redemption = %+v, want the matching nonce", redemption)
	}
}

func TestIssueStateRejectsReusedNonce(t *testing.T) {
	l := impl.NewOAuthStateLedger(oauthTestConfig())
	mustIssueOAuthState(t, l, "state-one", "client-a", "nonce-shared")
	if _, err := l.IssueState(impl.StateSpec{StateID: "state-two", ClientID: "client-b", Subject: "subject-two"}, "nonce-shared"); !errors.Is(err, impl.ErrNonceExists) {
		t.Fatalf("reused nonce error = %v, want ErrNonceExists", err)
	}
	if got := l.StateCount(); got != 1 {
		t.Fatalf("StateCount after rejected issue = %d, want 1", got)
	}
	if got := l.NonceCount(); got != 1 {
		t.Fatalf("NonceCount after rejected issue = %d, want 1", got)
	}
	if stats := l.Stats(); stats.Issued != 1 || stats.Nonces != 1 {
		t.Fatalf("stats = %+v, want one issue and one nonce", stats)
	}
}

func TestExpireAndRevokeRetireNonces(t *testing.T) {
	l := impl.NewOAuthStateLedger(oauthTestConfig())
	mustIssueOAuthState(t, l, "state-expire", "client-a", "nonce-expire")
	mustIssueOAuthState(t, l, "state-revoke", "client-b", "nonce-revoke")
	if err := l.Expire("state-expire"); err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if stored, ok := l.State("state-expire"); !ok || stored.Status != impl.StateExpired {
		t.Fatalf("expired state = %+v/%v, want expired", stored, ok)
	}
	if nonce, ok := l.Nonce("nonce-expire"); !ok || nonce.Status != impl.NonceRetired {
		t.Fatalf("expired nonce = %+v/%v, want retired", nonce, ok)
	}
	if err := l.Expire("state-expire"); !errors.Is(err, impl.ErrStateExpired) {
		t.Fatalf("repeated expire error = %v, want ErrStateExpired", err)
	}
	if _, err := l.Redeem("state-expire", "nonce-expire"); !errors.Is(err, impl.ErrStateExpired) {
		t.Fatalf("redeem expired state error = %v, want ErrStateExpired", err)
	}
	if err := l.RevokeState("state-revoke"); err != nil {
		t.Fatalf("RevokeState: %v", err)
	}
	if stored, ok := l.State("state-revoke"); !ok || stored.Status != impl.StateRevoked {
		t.Fatalf("revoked state = %+v/%v, want revoked", stored, ok)
	}
	if nonce, ok := l.Nonce("nonce-revoke"); !ok || nonce.Status != impl.NonceRetired {
		t.Fatalf("revoked nonce = %+v/%v, want retired", nonce, ok)
	}
	if _, err := l.Redeem("state-revoke", "nonce-revoke"); !errors.Is(err, impl.ErrStateRevoked) {
		t.Fatalf("redeem revoked state error = %v, want ErrStateRevoked", err)
	}
	mustIssueOAuthState(t, l, "state-retire", "client-c", "nonce-retire")
	if err := l.RetireNonce("nonce-retire"); err != nil {
		t.Fatalf("RetireNonce: %v", err)
	}
	if nonce, ok := l.Nonce("nonce-retire"); !ok || nonce.Status != impl.NonceRetired {
		t.Fatalf("retired nonce = %+v/%v, want retired", nonce, ok)
	}
	if _, err := l.Redeem("state-retire", "nonce-retire"); !errors.Is(err, impl.ErrNonceState) {
		t.Fatalf("redeem with a retired nonce error = %v, want ErrNonceState", err)
	}
	if stored, ok := l.State("state-retire"); !ok || stored.Status != impl.StatePending {
		t.Fatalf("state after rejected redeem = %+v/%v, want it still pending", stored, ok)
	}
	if err := l.RetireNonce("nonce-retire"); !errors.Is(err, impl.ErrNonceState) {
		t.Fatalf("repeated retire error = %v, want ErrNonceState", err)
	}
	if err := l.RetireNonce("nonce-missing"); !errors.Is(err, impl.ErrNonceNotFound) {
		t.Fatalf("unknown retire error = %v, want ErrNonceNotFound", err)
	}
	if err := l.RetireNonce(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty retire error = %v, want ErrInvalidArgument", err)
	}
	verdict, err := l.VerifyState("state-expire")
	if err != nil || verdict.Usable || verdict.Reason != impl.ReasonExpired {
		t.Fatalf("expired verdict = %+v/%v, want unusable expired", verdict, err)
	}
	verdict, err = l.VerifyState("state-revoke")
	if err != nil || verdict.Usable || verdict.Reason != impl.ReasonRevoked {
		t.Fatalf("revoked verdict = %+v/%v, want unusable revoked", verdict, err)
	}
	stats := l.Stats()
	if stats.Expirations != 1 || stats.Revocations != 1 || stats.RetiredNonces != 3 || stats.Expired != 1 || stats.Revoked != 1 {
		t.Fatalf("stats = %+v, want one expiry, one revocation and three retired nonces", stats)
	}
}

func TestVerifyStateReportsStaleGeneration(t *testing.T) {
	l := impl.NewOAuthStateLedger(oauthTestConfig())
	mustIssueOAuthState(t, l, "state-stale", "client-a", "nonce-stale")
	verdict, err := l.VerifyState("state-stale")
	if err != nil || !verdict.Usable || verdict.Reason != impl.ReasonUsable || verdict.Generation != 1 {
		t.Fatalf("verdict at generation 1 = %+v/%v, want usable", verdict, err)
	}
	l.RotateGeneration()
	verdict, err = l.VerifyState("state-stale")
	if err != nil || !verdict.Usable || verdict.Generation != 2 {
		t.Fatalf("verdict at generation 2 = %+v/%v, want usable", verdict, err)
	}
	l.RotateGeneration()
	verdict, err = l.VerifyState("state-stale")
	if err != nil || !verdict.Usable || verdict.Generation != 3 {
		t.Fatalf("verdict at the lifetime boundary = %+v/%v, want usable", verdict, err)
	}
	l.RotateGeneration()
	verdict, err = l.VerifyState("state-stale")
	if err != nil {
		t.Fatalf("VerifyState stale: %v", err)
	}
	if verdict.Usable || verdict.Reason != impl.ReasonStale || verdict.Generation != 4 {
		t.Fatalf("verdict past the lifetime = %+v, want a stale state at generation 4", verdict)
	}
	if _, err := l.Redeem("state-stale", "nonce-stale"); !errors.Is(err, impl.ErrStaleState) {
		t.Fatalf("stale redeem error = %v, want ErrStaleState", err)
	}
}

func TestSweepReclaimsRecordsOutsideWindows(t *testing.T) {
	l := impl.NewOAuthStateLedger(oauthTestConfig())
	mustIssueOAuthState(t, l, "state-sweep-redeemed", "client-a", "nonce-sweep-redeemed")
	mustIssueOAuthState(t, l, "state-sweep-expired", "client-b", "nonce-sweep-expired")
	mustIssueOAuthState(t, l, "state-sweep-revoked", "client-c", "nonce-sweep-revoked")
	mustIssueOAuthState(t, l, "state-sweep-pending", "client-d", "nonce-sweep-pending")
	mustRedeemOAuthState(t, l, "state-sweep-redeemed", "nonce-sweep-redeemed")
	if err := l.Expire("state-sweep-expired"); err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if err := l.RevokeState("state-sweep-revoked"); err != nil {
		t.Fatalf("RevokeState: %v", err)
	}
	if got := l.RotateGeneration(); got != 2 {
		t.Fatalf("first RotateGeneration = %d, want 2", got)
	}
	if got := l.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report := l.Sweep()
	if report.ReclaimedStates != 3 || report.ReclaimedNonces != 3 || report.Remaining != 1 || report.Generation != 3 {
		t.Fatalf("sweep report = %+v, want three states, three nonces and one remaining", report)
	}
	if got := l.StateCount(); got != 1 {
		t.Fatalf("StateCount after sweep = %d, want 1", got)
	}
	if got := l.NonceCount(); got != 1 {
		t.Fatalf("NonceCount after sweep = %d, want 1", got)
	}
	if _, ok := l.State("state-sweep-pending"); !ok {
		t.Fatal("sweep reclaimed a pending state that is still inside its lifetime")
	}
	if _, ok := l.State("state-sweep-redeemed"); ok {
		t.Fatal("sweep kept a terminal state outside the retention window")
	}
	if got := l.ClientUsage("client-a"); got != 0 {
		t.Fatalf("client-a usage after sweep = %d, want 0", got)
	}
	if got := l.ClientUsage("client-d"); got != 1 {
		t.Fatalf("client-d usage after sweep = %d, want 1", got)
	}
	if last := l.LastSweep(); last != report {
		t.Fatalf("LastSweep = %+v, want %+v", last, report)
	}
	stats := l.Stats()
	if stats.Sweeps != 1 || stats.ReclaimedStates != 3 || stats.ReclaimedNonces != 3 || stats.States != 1 || stats.Pending != 1 {
		t.Fatalf("stats = %+v, want one sweep reclaiming three states and three nonces", stats)
	}
	if got := l.RotateGeneration(); got != 4 {
		t.Fatalf("third RotateGeneration = %d, want 4", got)
	}
	report = l.Sweep()
	if report.ReclaimedStates != 1 || report.ReclaimedNonces != 1 || report.Remaining != 0 || report.Generation != 4 {
		t.Fatalf("second sweep report = %+v, want the last state and nonce reclaimed", report)
	}
	if got := l.StateCount(); got != 0 {
		t.Fatalf("StateCount after second sweep = %d, want 0", got)
	}
	if got := l.NonceCount(); got != 0 {
		t.Fatalf("NonceCount after second sweep = %d, want 0", got)
	}
	if last := l.LastSweep(); last.ReclaimedStates != 1 || last.Generation != 4 {
		t.Fatalf("LastSweep after second sweep = %+v, want the latest pass", last)
	}
	if stats := l.Stats(); stats.Sweeps != 2 || stats.ReclaimedStates != 4 || stats.ReclaimedNonces != 4 {
		t.Fatalf("stats after second sweep = %+v, want two sweeps reclaiming four records", stats)
	}
}

func TestRejectEmptyAndDuplicateStateSpecs(t *testing.T) {
	l := impl.NewOAuthStateLedger(oauthTestConfig())
	badSpecs := []impl.StateSpec{
		{StateID: "", ClientID: "client-a", Subject: "subject"},
		{StateID: "state-a", ClientID: "", Subject: "subject"},
		{StateID: "state-b", ClientID: "client-a", Subject: ""},
	}
	for _, spec := range badSpecs {
		if _, err := l.IssueState(spec, "nonce-empty"); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("IssueState(%+v) error = %v, want ErrInvalidArgument", spec, err)
		}
	}
	if _, err := l.IssueState(impl.StateSpec{StateID: "state-c", ClientID: "client-a", Subject: "subject"}, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty nonce error = %v, want ErrInvalidArgument", err)
	}
	mustIssueOAuthState(t, l, "state-dup", "client-a", "nonce-dup")
	if _, err := l.IssueState(impl.StateSpec{StateID: "state-dup", ClientID: "client-b", Subject: "subject"}, "nonce-other"); !errors.Is(err, impl.ErrStateExists) {
		t.Fatalf("duplicate state error = %v, want ErrStateExists", err)
	}
	if got := l.StateCount(); got != 1 {
		t.Fatalf("StateCount after rejected issues = %d, want 1", got)
	}
	if got := l.NonceCount(); got != 1 {
		t.Fatalf("NonceCount after rejected issues = %d, want 1", got)
	}
	if stats := l.Stats(); stats.Issued != 1 {
		t.Fatalf("stats = %+v, want one issue", stats)
	}
}

func TestClientBudgetStopsAtLimit(t *testing.T) {
	l := impl.NewOAuthStateLedger(oauthTestConfig())
	if err := l.SetClientLimit("client-a", 2); err != nil {
		t.Fatalf("SetClientLimit: %v", err)
	}
	mustIssueOAuthState(t, l, "state-a1", "client-a", "nonce-a1")
	mustIssueOAuthState(t, l, "state-a2", "client-a", "nonce-a2")
	if _, err := l.IssueState(impl.StateSpec{StateID: "state-a3", ClientID: "client-a", Subject: "subject-a3"}, "nonce-a3"); !errors.Is(err, impl.ErrClientBudget) {
		t.Fatalf("over-budget issue error = %v, want ErrClientBudget", err)
	}
	if got := l.ClientUsage("client-a"); got != 2 {
		t.Fatalf("client-a usage = %d, want 2", got)
	}
	mustIssueOAuthState(t, l, "state-b1", "client-b", "nonce-b1")
	if got := l.ClientUsage("client-b"); got != 1 {
		t.Fatalf("client-b usage = %d, want 1", got)
	}
	if err := l.SetClientLimit("", 1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty client limit error = %v, want ErrInvalidArgument", err)
	}
	if err := l.SetClientLimit("client-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero client limit error = %v, want ErrInvalidArgument", err)
	}
	if err := l.SetClientLimit("client-a", 3); err != nil {
		t.Fatalf("raise SetClientLimit: %v", err)
	}
	mustIssueOAuthState(t, l, "state-a3", "client-a", "nonce-a3")
	if got := l.ClientUsage("client-a"); got != 3 {
		t.Fatalf("client-a usage after raise = %d, want 3", got)
	}
	if err := l.SetClientLimit("client-a", 1); err != nil {
		t.Fatalf("lower SetClientLimit: %v", err)
	}
	if got := l.ClientUsage("client-a"); got != 3 {
		t.Fatalf("client-a usage after lowering the limit = %d, want 3", got)
	}
	if _, err := l.IssueState(impl.StateSpec{StateID: "state-a4", ClientID: "client-a", Subject: "subject-a4"}, "nonce-a4"); !errors.Is(err, impl.ErrClientBudget) {
		t.Fatalf("issue under lowered limit error = %v, want ErrClientBudget", err)
	}
	if got := l.StateCount(); got != 4 {
		t.Fatalf("StateCount = %d, want 4", got)
	}
}

func TestGlobalStateCapacityStopsAtLimit(t *testing.T) {
	cfg := oauthTestConfig()
	cfg.MaxStates = 3
	l := impl.NewOAuthStateLedger(cfg)
	mustIssueOAuthState(t, l, "state-cap-a", "client-a", "nonce-cap-a")
	mustIssueOAuthState(t, l, "state-cap-b", "client-b", "nonce-cap-b")
	mustIssueOAuthState(t, l, "state-cap-c", "client-c", "nonce-cap-c")
	if _, err := l.IssueState(impl.StateSpec{StateID: "state-cap-d", ClientID: "client-d", Subject: "subject-d"}, "nonce-cap-d"); !errors.Is(err, impl.ErrStateCapacity) {
		t.Fatalf("over-capacity issue error = %v, want ErrStateCapacity", err)
	}
	if got := l.StateCount(); got != 3 {
		t.Fatalf("StateCount = %d, want 3", got)
	}
	mustRedeemOAuthState(t, l, "state-cap-a", "nonce-cap-a")
	if _, err := l.IssueState(impl.StateSpec{StateID: "state-cap-d", ClientID: "client-d", Subject: "subject-d"}, "nonce-cap-d"); !errors.Is(err, impl.ErrStateCapacity) {
		t.Fatalf("issue after redeemed record error = %v, want ErrStateCapacity", err)
	}
	if got := l.StateCount(); got != 3 {
		t.Fatalf("StateCount after redeem = %d, want 3", got)
	}
	if stats := l.Stats(); stats.States != 3 || stats.Redeemed != 1 || stats.Issued != 3 {
		t.Fatalf("stats = %+v, want three live states and one redemption", stats)
	}
}

func TestSnapshotRestorePreservesLedgerProgress(t *testing.T) {
	l := impl.NewOAuthStateLedger(oauthTestConfig())
	mustIssueOAuthState(t, l, "state-snap-redeemed", "client-a", "nonce-snap-redeemed")
	mustIssueOAuthState(t, l, "state-snap-expired", "client-b", "nonce-snap-expired")
	mustIssueOAuthState(t, l, "state-snap-pending", "client-c", "nonce-snap-pending")
	mustRedeemOAuthState(t, l, "state-snap-redeemed", "nonce-snap-redeemed")
	if err := l.Expire("state-snap-expired"); err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if got := l.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	before := l.Stats()
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewOAuthStateLedger(oauthTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Generation(); got != 2 {
		t.Fatalf("restored generation = %d, want 2", got)
	}
	if got := restored.StateCount(); got != 3 {
		t.Fatalf("restored StateCount = %d, want 3", got)
	}
	if got := restored.NonceCount(); got != 3 {
		t.Fatalf("restored NonceCount = %d, want 3", got)
	}
	if got := restored.RedemptionCount(); got != 1 {
		t.Fatalf("restored RedemptionCount = %d, want 1", got)
	}
	if stored, ok := restored.Redemption("state-snap-redeemed"); !ok || stored.Nonce != "nonce-snap-redeemed" || stored.ClientID != "client-a" {
		t.Fatalf("restored redemption = %+v/%v, want the exchange", stored, ok)
	}
	verdict, err := restored.VerifyState("state-snap-redeemed")
	if err != nil || verdict.Usable || verdict.Reason != impl.ReasonRedeemed {
		t.Fatalf("restored verdict = %+v/%v, want an unusable redeemed state", verdict, err)
	}
	if _, err := restored.Redeem("state-snap-redeemed", "nonce-snap-redeemed"); !errors.Is(err, impl.ErrStateConsumed) {
		t.Fatalf("redeem after restore error = %v, want ErrStateConsumed", err)
	}
	if _, err := restored.Redeem("state-snap-pending", "nonce-snap-pending"); err != nil {
		t.Fatalf("Redeem pending state after restore: %v", err)
	}
	if stats := restored.Stats(); stats.Redemptions != before.Redemptions+1 || stats.Redeemed != 2 {
		t.Fatalf("restored stats = %+v, want the snapshotted counters plus one redemption", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.StateCount(); got != 3 {
		t.Fatalf("StateCount after rejected restore = %d, want 3", got)
	}
	if got := restored.Generation(); got != 2 {
		t.Fatalf("generation after rejected restore = %d, want 2", got)
	}
}

func TestConcurrentRedeemDistinctStates(t *testing.T) {
	l := impl.NewOAuthStateLedger(oauthTestConfig())
	const count = 8
	stateIDs := make([]string, count)
	nonces := make([]string, count)
	for i := 0; i < count; i++ {
		stateIDs[i] = fmt.Sprintf("state-concurrent-%d", i)
		nonces[i] = fmt.Sprintf("nonce-concurrent-%d", i)
		mustIssueOAuthState(t, l, stateIDs[i], "client-concurrent", nonces[i])
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(stateID, nonce string) {
			defer wg.Done()
			redemption, err := l.Redeem(stateID, nonce)
			if err != nil {
				failures <- fmt.Errorf("Redeem(%q, %q): %w", stateID, nonce, err)
				return
			}
			if redemption.StateID != stateID || redemption.Nonce != nonce {
				failures <- fmt.Errorf("Redeem(%q, %q) record = %+v", stateID, nonce, redemption)
			}
		}(stateIDs[i], nonces[i])
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent redeem: %v", err)
	}
	if got := l.RedemptionCount(); got != count {
		t.Fatalf("RedemptionCount = %d, want %d", got, count)
	}
	stats := l.Stats()
	if stats.Redemptions != count || stats.Redeemed != count || stats.Pending != 0 {
		t.Fatalf("stats = %+v, want %d redemptions and no pending state", stats, count)
	}
	for i := 0; i < count; i++ {
		if stored, ok := l.State(stateIDs[i]); !ok || stored.Status != impl.StateRedeemed {
			t.Fatalf("state %q = %+v/%v, want redeemed", stateIDs[i], stored, ok)
		}
		if nonce, ok := l.Nonce(nonces[i]); !ok || nonce.Status != impl.NonceBurned {
			t.Fatalf("nonce %q = %+v/%v, want burned", nonces[i], nonce, ok)
		}
	}
}
