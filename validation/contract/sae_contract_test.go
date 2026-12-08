// Package contract_test pins the edge-case and safety invariants demanded by
// the batch67-go-safety-net-01 task brief: null/empty inputs, duplicates,
// out-of-range encodings, degenerate subgroup elements, time-window
// switching, same-address commit replacement, cross-source token redemption,
// concurrent single-winner token consumption, snapshot corruption isolation
// and reconnect recovery after a peer restart. All cases are deterministic
// and safe to run under -race and repeated counts.
package contract_test

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-net-01"
)

func contractConfig() impl.SaeConfig {
	return impl.SaeConfig{
		Groups:             []impl.SaeGroup{{ID: "grp23", P: "23", Q: "11", G: "2"}},
		WeakGroups:         []string{"legacy-modp"},
		TokenWindow:        10,
		MaxTokensPerWindow: 100000,
		MaxPendingCommits:  100000,
		MaxFailures:        6,
		MaxGroupOps:        64,
	}
}

func newContractExchange() *impl.SaeCommitExchange {
	return impl.NewSaeCommitExchange(contractConfig())
}

// completeAssociation runs the full receive -> issue -> accept -> confirm
// sequence and returns the accepted membership.
func completeAssociation(t *testing.T, ex *impl.SaeCommitExchange, peer, element string) impl.SaeMembership {
	t.Helper()
	if _, err := ex.ReceiveCommit(peer, "grp23", element); err != nil {
		t.Fatalf("ReceiveCommit(%s,%s): %v", peer, element, err)
	}
	tok, err := ex.IssueAntiCloggingToken(peer)
	if err != nil {
		t.Fatalf("IssueAntiCloggingToken(%s): %v", peer, err)
	}
	m, err := ex.AcceptCommit(peer, tok.Value)
	if err != nil {
		t.Fatalf("AcceptCommit(%s): %v", peer, err)
	}
	sess, err := ex.ExchangeConfirm(peer, m.Confirm)
	if err != nil {
		t.Fatalf("ExchangeConfirm(%s): %v", peer, err)
	}
	if sess.State != "associated" || ex.State(peer) != "associated" {
		t.Fatalf("peer %s not associated: sess=%q state=%q", peer, sess.State, ex.State(peer))
	}
	return m
}

func TestContractPeerAddressBoundaries(t *testing.T) {
	ex := newContractExchange()
	for _, peer := range []string{"", "   ", "\t\n", "peer\x00bad", stringsRepeat("x", 129)} {
		if _, err := ex.ReceiveCommit(peer, "grp23", "2"); !errors.Is(err, impl.ErrInvalidPeer) {
			t.Fatalf("peer=%q err=%v, want ErrInvalidPeer", peer, err)
		}
		if ex.State(peer) != "" {
			t.Fatalf("invalid peer %q must not be tracked, state=%q", peer, ex.State(peer))
		}
	}
	if err := ex.Disconnect(""); !errors.Is(err, impl.ErrInvalidPeer) {
		t.Fatalf("Disconnect empty peer err=%v, want ErrInvalidPeer", err)
	}
}

func stringsRepeat(s string, n int) string {
	out := ""
	for i := 0; i < n; i++ {
		out += s
	}
	return out
}

func TestContractElementBoundariesAndSubgroup(t *testing.T) {
	ex := newContractExchange()

	illegal := []string{
		"", "   ", "not-a-number", "-1", "+2", "0x2", "2.0", " 2", "2 ",
		"0", "1", "23", "24", "100",
		"999999999999999999999999999999999999999999",
		"5", "7", "10", "11", "14", "15", "17", "19", "20", "21", "22",
	}
	for _, element := range illegal {
		peer := fmt.Sprintf("bad-elem-%d", len(element))
		_, err := ex.ReceiveCommit(peer, "grp23", element)
		if !errors.Is(err, impl.ErrBadElement) {
			t.Fatalf("element=%q err=%v, want ErrBadElement", element, err)
		}
		if got := ex.State(peer); got != "" {
			t.Fatalf("illegal element %q recorded state=%q", element, got)
		}
		if _, ok := ex.Commit(peer); ok {
			t.Fatalf("illegal element %q must not be committed", element)
		}
	}

	legal := []string{"2", "3", "4", "6", "8", "9", "12", "13", "16", "18"}
	for i, element := range legal {
		peer := fmt.Sprintf("legal-elem-%d", i)
		m := completeAssociation(t, ex, peer, element)
		if m.Element != element || m.State != "commit_accepted" {
			t.Fatalf("legal element %s membership=%+v", element, m)
		}
	}

	stats := ex.Stats()
	if stats.GroupOps > 32 {
		t.Fatalf("cold window group ops=%d, want <=32", stats.GroupOps)
	}
}
func TestContractGroupPolicyPrecedence(t *testing.T) {
	ex := newContractExchange()
	if _, err := ex.ReceiveCommit("p-weak", "legacy-modp", "2"); !errors.Is(err, impl.ErrWeakGroup) {
		t.Fatalf("weak group err=%v want ErrWeakGroup", err)
	}
	if _, err := ex.ReceiveCommit("p-unknown", "grp99", "2"); !errors.Is(err, impl.ErrUnknownGroup) {
		t.Fatalf("unknown group err=%v want ErrUnknownGroup", err)
	}
	if _, err := ex.ReceiveCommit("p-empty", "", "2"); !errors.Is(err, impl.ErrUnknownGroup) {
		t.Fatalf("empty group err=%v want ErrUnknownGroup", err)
	}
	if _, err := ex.ReceiveCommit("p-case", "LEGACY-MODP", "2"); !errors.Is(err, impl.ErrUnknownGroup) {
		t.Fatalf("case-sensitive group err=%v want ErrUnknownGroup", err)
	}

	mixed := impl.NewSaeCommitExchange(impl.SaeConfig{
		Groups:      []impl.SaeGroup{{ID: "grp-mixed", P: "23", Q: "11", G: "2"}},
		WeakGroups:  []string{"grp-mixed"},
		TokenWindow: 10,
	})
	if _, err := mixed.ReceiveCommit("p-mixed", "grp-mixed", "2"); !errors.Is(err, impl.ErrWeakGroup) {
		t.Fatalf("group on both lists err=%v want ErrWeakGroup (denylist wins)", err)
	}
}

func TestContractWindowBoundarySemantics(t *testing.T) {
	ex := newContractExchange()
	ex.SetNow(9) // window 0 (9/10)
	if _, err := ex.ReceiveCommit("win-edge", "grp23", "2"); err != nil {
		t.Fatal(err)
	}
	tok, err := ex.IssueAntiCloggingToken("win-edge")
	if err != nil {
		t.Fatal(err)
	}
	if tok.Window != 0 {
		t.Fatalf("token window=%d want 0", tok.Window)
	}
	ex.SetNow(10) // crosses into window 1
	if _, err := ex.AcceptCommit("win-edge", tok.Value); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("accept across boundary err=%v want ErrTokenExpired", err)
	}
	if got := ex.State("win-edge"); got != "token_issued" {
		t.Fatalf("state after expired accept=%q want token_issued", got)
	}

	ex.SetNow(10)
	if _, err := ex.ReceiveCommit("win-fresh", "grp23", "4"); err != nil {
		t.Fatal(err)
	}
	tok2, err := ex.IssueAntiCloggingToken("win-fresh")
	if err != nil {
		t.Fatal(err)
	}
	if tok2.Window != 1 {
		t.Fatalf("token window=%d want 1", tok2.Window)
	}
	ex.SetNow(19) // still window 1
	if _, err := ex.AcceptCommit("win-fresh", tok2.Value); err != nil {
		t.Fatalf("token inside window must redeem: %v", err)
	}
	ex.SetNow(20) // window 2
	if _, err := ex.AcceptCommit("win-fresh", tok2.Value); !errors.Is(err, impl.ErrTokenReused) {
		t.Fatalf("consumed token after rollover err=%v want ErrTokenReused", err)
	}
}

func TestContractTokenShapeAndRandomness(t *testing.T) {
	ex := newContractExchange()
	if _, err := ex.ReceiveCommit("tok-shape", "grp23", "2"); err != nil {
		t.Fatal(err)
	}
	t1, err := ex.IssueAntiCloggingToken("tok-shape")
	if err != nil {
		t.Fatal(err)
	}
	if len(t1.Value) != 32 {
		t.Fatalf("token length=%d want 32 hex", len(t1.Value))
	}
	for _, c := range t1.Value {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			t.Fatalf("token value %q not lowercase hex", t1.Value)
		}
	}
	t2, err := ex.IssueAntiCloggingToken("tok-shape")
	if err != nil {
		t.Fatal(err)
	}
	if t1.Value == t2.Value {
		t.Fatal("re-issued tokens must be distinct random credentials")
	}
}

func TestContractCommitPinningAgainstReplacement(t *testing.T) {
	ex := newContractExchange()
	const peer = "pin-peer"
	if _, err := ex.ReceiveCommit(peer, "grp23", "2"); err != nil {
		t.Fatalf("first commit: %v", err)
	}

	attacks := []struct {
		element string
		want    error
	}{
		{"1", impl.ErrBadElement},
		{"0", impl.ErrBadElement},
		{"24", impl.ErrBadElement},
		{"5", impl.ErrBadElement},
		{"bad", impl.ErrBadElement},
		{"4", impl.ErrCommitConflict},
		{"18", impl.ErrCommitConflict},
	}
	for _, attack := range attacks {
		if _, err := ex.ReceiveCommit(peer, "grp23", attack.element); !errors.Is(err, attack.want) {
			t.Fatalf("replacement element=%q err=%v want %v", attack.element, err, attack.want)
		}
	}

	commit, ok := ex.Commit(peer)
	if !ok || commit.Element != "2" || commit.Group != "grp23" {
		t.Fatalf("original commit displaced: %+v ok=%v", commit, ok)
	}
	if _, err := ex.ReceiveCommit(peer, "grp23", "2"); err != nil {
		t.Fatalf("identical duplicate commit must be idempotent: %v", err)
	}

	m := completeAssociation(t, ex, peer, "2")
	if m.Confirm == "" {
		t.Fatal("missing confirm")
	}

	control := completeAssociation(t, ex, "pin-control", "4")
	if m.Confirm == control.Confirm {
		t.Fatal("confirm for pinned element 2 equals confirm for element 4")
	}
}

func TestContractCrossSourceTokenNeverConsumesOwner(t *testing.T) {
	ex := newContractExchange()
	if _, err := ex.ReceiveCommit("owner", "grp23", "2"); err != nil {
		t.Fatal(err)
	}
	ownerTok, err := ex.IssueAntiCloggingToken("owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ex.ReceiveCommit("attacker", "grp23", "4"); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 50; i++ {
		if _, err := ex.AcceptCommit("attacker", ownerTok.Value); !errors.Is(err, impl.ErrTokenMismatch) {
			t.Fatalf("cross-source attempt %d err=%v want ErrTokenMismatch", i, err)
		}
	}
	if got := ex.State("attacker"); got != "commit_received" {
		t.Fatalf("attacker state=%q want commit_received", got)
	}
	if _, err := ex.AcceptCommit("stranger", ownerTok.Value); !errors.Is(err, impl.ErrCommitNotFound) {
		t.Fatalf("unknown attacker peer err=%v want ErrCommitNotFound", err)
	}

	m, err := ex.AcceptCommit("owner", ownerTok.Value)
	if err != nil {
		t.Fatalf("owner token must remain redeemable after cross-source attacks: %v", err)
	}
	if m.State != "commit_accepted" {
		t.Fatalf("owner membership state=%q", m.State)
	}
	if _, err := ex.AcceptCommit("owner", ownerTok.Value); !errors.Is(err, impl.ErrTokenReused) {
		t.Fatalf("owner token replay err=%v want ErrTokenReused", err)
	}
}

func TestContractConcurrentTokenSingleWinnerFanout16(t *testing.T) {
	ex := newContractExchange()
	if _, err := ex.ReceiveCommit("race-winner", "grp23", "2"); err != nil {
		t.Fatal(err)
	}
	tok, err := ex.IssueAntiCloggingToken("race-winner")
	if err != nil {
		t.Fatal(err)
	}

	const fanout = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	var success, reused, other int64
	var panics int64
	for i := 0; i < fanout; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					atomic.AddInt64(&panics, 1)
				}
			}()
			<-start
			_, err := ex.AcceptCommit("race-winner", tok.Value)
			switch {
			case err == nil:
				atomic.AddInt64(&success, 1)
			case errors.Is(err, impl.ErrTokenReused):
				atomic.AddInt64(&reused, 1)
			default:
				atomic.AddInt64(&other, 1)
			}
		}()
	}
	close(start)
	wg.Wait()

	if success != 1 || reused != int64(fanout-1) || other != 0 || panics != 0 {
		t.Fatalf("fanout result success=%d reused=%d other=%d panics=%d", success, reused, other, panics)
	}
	if stats := ex.Stats(); stats.CommitsAccepted != 1 {
		t.Fatalf("CommitsAccepted=%d want 1", stats.CommitsAccepted)
	}

	// Two distinct unconsumed tokens for the same pinned commit: exactly one
	// redemption succeeds; the later attempt is a state violation.
	if _, err := ex.ReceiveCommit("race-two-tokens", "grp23", "2"); err != nil {
		t.Fatal(err)
	}
	tA, err := ex.IssueAntiCloggingToken("race-two-tokens")
	if err != nil {
		t.Fatal(err)
	}
	tB, err := ex.IssueAntiCloggingToken("race-two-tokens")
	if err != nil {
		t.Fatal(err)
	}
	if tA.Value == tB.Value {
		t.Fatal("distinct tokens expected")
	}
	if _, err := ex.AcceptCommit("race-two-tokens", tA.Value); err != nil {
		t.Fatalf("first of two tokens: %v", err)
	}
	if _, err := ex.AcceptCommit("race-two-tokens", tB.Value); !errors.Is(err, impl.ErrStateViolation) {
		t.Fatalf("second token after accepted err=%v want ErrStateViolation", err)
	}
}

func TestContractConfirmFailureBudgetSpansReconnect(t *testing.T) {
	cfg := contractConfig()
	cfg.MaxFailures = 3
	ex := impl.NewSaeCommitExchange(cfg)
	peer := "budget-peer"

	runBadConfirmSession := func(session int) error {
		if _, err := ex.ReceiveCommit(peer, "grp23", "2"); err != nil {
			return fmt.Errorf("session %d receive: %w", session, err)
		}
		tok, err := ex.IssueAntiCloggingToken(peer)
		if err != nil {
			return fmt.Errorf("session %d issue: %w", session, err)
		}
		m, err := ex.AcceptCommit(peer, tok.Value)
		if err != nil {
			return fmt.Errorf("session %d accept: %w", session, err)
		}
		_ = m
		_, err = ex.ExchangeConfirm(peer, "0000000000000000000000000000000000000000")
		return err
	}

	if err := runBadConfirmSession(1); !errors.Is(err, impl.ErrConfirmMismatch) {
		t.Fatalf("bad confirm #1 err=%v want ErrConfirmMismatch", err)
	}
	if got := ex.State(peer); got != "closed" {
		t.Fatalf("state after mismatch=%q want closed", got)
	}
	if _, ok := ex.Key(peer); ok {
		t.Fatal("key dropped after mismatch")
	}
	if err := runBadConfirmSession(2); !errors.Is(err, impl.ErrConfirmMismatch) {
		t.Fatalf("bad confirm #2 err=%v want ErrConfirmMismatch (history persists)", err)
	}
	err := runBadConfirmSession(3)
	if !errors.Is(err, impl.ErrFailureBudget) {
		t.Fatalf("bad confirm #3 err=%v want ErrFailureBudget", err)
	}
	if _, err := ex.ReceiveCommit(peer, "grp23", "2"); !errors.Is(err, impl.ErrFailureBudget) {
		t.Fatalf("blocked reconnect receive err=%v want ErrFailureBudget", err)
	}
	if _, err := ex.IssueAntiCloggingToken(peer); !errors.Is(err, impl.ErrFailureBudget) {
		t.Fatalf("blocked token issue err=%v want ErrFailureBudget", err)
	}
	if err := ex.ResetFailures(peer); err != nil {
		t.Fatalf("ResetFailures: %v", err)
	}
	if err := ex.ResetFailures("unknown-peer"); !errors.Is(err, impl.ErrPeerNotFound) {
		t.Fatalf("ResetFailures unknown err=%v want ErrPeerNotFound", err)
	}

	m := completeAssociation(t, ex, peer, "2")
	if m.State != "commit_accepted" {
		t.Fatalf("recovery membership=%+v", m)
	}
	sess, err := ex.ExchangeConfirm(peer, m.Confirm)
	if err != nil || sess.State != "associated" {
		t.Fatalf("recovery confirm err=%v sess=%+v", err, sess)
	}
}

func TestContractTokenWindowBudgetRollover(t *testing.T) {
	cfg := contractConfig()
	cfg.MaxTokensPerWindow = 2
	cfg.MaxPendingCommits = 10
	ex := impl.NewSaeCommitExchange(cfg)

	for _, peer := range []string{"tb-a", "tb-b"} {
		if _, err := ex.ReceiveCommit(peer, "grp23", "2"); err != nil {
			t.Fatal(err)
		}
		if _, err := ex.IssueAntiCloggingToken(peer); err != nil {
			t.Fatalf("issue for %s within budget: %v", peer, err)
		}
	}
	if _, err := ex.ReceiveCommit("tb-c", "grp23", "2"); err != nil {
		t.Fatal(err)
	}
	if _, err := ex.IssueAntiCloggingToken("tb-c"); !errors.Is(err, impl.ErrTokenBudget) {
		t.Fatalf("third token err=%v want ErrTokenBudget", err)
	}
	if stats := ex.Stats(); stats.TokensIssued != 2 {
		t.Fatalf("TokensIssued=%d want 2", stats.TokensIssued)
	}

	ex.SetNow(10) // new window
	if _, err := ex.IssueAntiCloggingToken("tb-c"); err != nil {
		t.Fatalf("token after window rollover must be allowed: %v", err)
	}
}

func TestContractPendingCommitBudgetAndDisconnectSlot(t *testing.T) {
	cfg := contractConfig()
	cfg.MaxPendingCommits = 2
	ex := impl.NewSaeCommitExchange(cfg)

	if _, err := ex.ReceiveCommit("pc-1", "grp23", "2"); err != nil {
		t.Fatal(err)
	}
	if _, err := ex.ReceiveCommit("pc-2", "grp23", "4"); err != nil {
		t.Fatal(err)
	}
	if _, err := ex.ReceiveCommit("pc-3", "grp23", "2"); !errors.Is(err, impl.ErrCommitBudget) {
		t.Fatalf("third pending commit err=%v want ErrCommitBudget", err)
	}
	if err := ex.Disconnect("pc-1"); err != nil {
		t.Fatal(err)
	}
	if got := ex.Stats().Pending; got != 1 {
		t.Fatalf("pending after disconnect=%d want 1", got)
	}
	if _, err := ex.ReceiveCommit("pc-4", "grp23", "2"); err != nil {
		t.Fatalf("new commit after slot release: %v", err)
	}
	if got := ex.Stats().Pending; got != 2 {
		t.Fatalf("pending after refill=%d want 2", got)
	}
}

func TestContractGroupOpsCacheAndCap(t *testing.T) {
	cfg := contractConfig()
	cfg.MaxGroupOps = 1
	ex := impl.NewSaeCommitExchange(cfg)

	if _, err := ex.ReceiveCommit("go-1", "grp23", "2"); err != nil {
		t.Fatalf("first distinct element: %v", err)
	}
	if stats := ex.Stats(); stats.GroupOps != 1 {
		t.Fatalf("GroupOps=%d want 1", stats.GroupOps)
	}
	// Same residue via another peer is a cache hit: no new group op.
	if _, err := ex.ReceiveCommit("go-2", "grp23", "2"); err != nil {
		t.Fatalf("cached element: %v", err)
	}
	// A fresh residue hits the per-window cap.
	if _, err := ex.ReceiveCommit("go-3", "grp23", "3"); !errors.Is(err, impl.ErrGroupBudget) {
		t.Fatalf("second distinct residue err=%v want ErrGroupBudget", err)
	}
	if stats := ex.Stats(); stats.GroupOps != 1 {
		t.Fatalf("GroupOps=%d want still 1", stats.GroupOps)
	}

	// The acceptance threshold shape: cap 32 per window, probe every in-range
	// residue in one cold window; the toy subgroup needs at most 21 exponentiations.
	cold := impl.NewSaeCommitExchange(func() impl.SaeConfig {
		c := contractConfig()
		c.MaxGroupOps = 32
		return c
	}())
	for element := 1; element <= 22; element++ {
		_, _ = cold.ReceiveCommit(fmt.Sprintf("cold-%d", element), "grp23", fmt.Sprintf("%d", element))
	}
	if ops := cold.Stats().GroupOps; ops > 32 {
		t.Fatalf("cold single-window group ops=%d exceed 32", ops)
	} else {
		t.Logf("cold single-window group ops across residues 1..22 = %d", ops)
	}
}

func TestContractSnapshotClockAndUnconsumedToken(t *testing.T) {
	ex := newContractExchange()
	ex.SetNow(25) // window 2
	if _, err := ex.ReceiveCommit("snap-clock", "grp23", "2"); err != nil {
		t.Fatal(err)
	}
	tok, err := ex.IssueAntiCloggingToken("snap-clock")
	if err != nil {
		t.Fatal(err)
	}
	data, err := ex.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	restored := newContractExchange()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := restored.State("snap-clock"); got != "token_issued" {
		t.Fatalf("restored state=%q want token_issued", got)
	}
	restoredTok, err := restored.IssueAntiCloggingToken("snap-clock")
	if err != nil {
		t.Fatalf("re-issue after restore: %v", err)
	}
	_ = restoredTok
	if _, err := restored.AcceptCommit("snap-clock", tok.Value); err != nil {
		t.Fatalf("token issued in restored window must redeem: %v", err)
	}

	for _, bad := range [][]byte{[]byte("{"), []byte("{}"), []byte(`{"version":99}`), []byte(`not json`)} {
		if err := restored.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("bad snapshot %q err=%v want ErrBadSnapshot", string(bad), err)
		}
	}
	if got := restored.State("snap-clock"); got != "commit_accepted" {
		t.Fatalf("state changed after rejected restores: %q", got)
	}
}

func TestContractReconnectAfterRestartWithNewCommit(t *testing.T) {
	ex := newContractExchange()
	m1 := completeAssociation(t, ex, "restart-peer", "2")
	key1, _ := ex.Key("restart-peer")
	if err := ex.Disconnect("restart-peer"); err != nil {
		t.Fatal(err)
	}
	if _, ok := ex.Key("restart-peer"); ok {
		t.Fatal("key must be gone after disconnect")
	}

	// Peer restarts and presents a fresh ephemeral commit (different element).
	m2 := completeAssociation(t, ex, "restart-peer", "16")
	key2, ok := ex.Key("restart-peer")
	if !ok || key2 == key1 {
		t.Fatalf("restart key not fresh: key1=%q key2=%q ok=%v", key1, key2, ok)
	}
	if m2.Confirm == m1.Confirm {
		t.Fatal("restarted session reused the old confirmation")
	}
	if got := ex.State("restart-peer"); got != "associated" {
		t.Fatalf("restart state=%q want associated", got)
	}
}

func TestContractConcurrentFullFlows(t *testing.T) {
	ex := newContractExchange()
	const workers = 16
	const perWorker = 50
	var wg sync.WaitGroup
	var failures, panics int64
	var associated int64
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					atomic.AddInt64(&panics, 1)
				}
			}()
			for i := 0; i < perWorker; i++ {
				peer := fmt.Sprintf("concurrent-%d-%d", worker, i)
				m := completeAssociationNoFatal(t, ex, peer, []string{"2", "4", "8", "16"}[i%4])
				if m.State == "" {
					atomic.AddInt64(&failures, 1)
					continue
				}
				atomic.AddInt64(&associated, 1)
				_ = ex.State(peer)
				_, _ = ex.Key(peer)
				_, _ = ex.Commit(peer)
				_ = ex.Stats()
			}
		}(w)
	}
	wg.Wait()
	if panics != 0 || failures != 0 {
		t.Fatalf("concurrent flows failures=%d panics=%d", failures, panics)
	}
	if stats := ex.Stats(); stats.Associations != workers*perWorker {
		t.Fatalf("Associations=%d want %d", stats.Associations, workers*perWorker)
	}
}

func completeAssociationNoFatal(t *testing.T, ex *impl.SaeCommitExchange, peer, element string) impl.SaeMembership {
	t.Helper()
	if _, err := ex.ReceiveCommit(peer, "grp23", element); err != nil {
		t.Errorf("receive %s: %v", peer, err)
		return impl.SaeMembership{}
	}
	tok, err := ex.IssueAntiCloggingToken(peer)
	if err != nil {
		t.Errorf("issue %s: %v", peer, err)
		return impl.SaeMembership{}
	}
	m, err := ex.AcceptCommit(peer, tok.Value)
	if err != nil {
		t.Errorf("accept %s: %v", peer, err)
		return impl.SaeMembership{}
	}
	sess, err := ex.ExchangeConfirm(peer, m.Confirm)
	if err != nil {
		t.Errorf("confirm %s: %v", peer, err)
		return impl.SaeMembership{}
	}
	if sess.State != "associated" {
		t.Errorf("peer %s state=%q", peer, sess.State)
		return impl.SaeMembership{}
	}
	return m
}

func TestContractStatsAccounting(t *testing.T) {
	ex := newContractExchange()
	completeAssociation(t, ex, "stats-ok", "2")

	if _, err := ex.ReceiveCommit("stats-bad", "grp23", "1"); !errors.Is(err, impl.ErrBadElement) {
		t.Fatal(err)
	}
	if _, err := ex.ReceiveCommit("stats-cross-owner", "grp23", "2"); err != nil {
		t.Fatal(err)
	}
	tok, err := ex.IssueAntiCloggingToken("stats-cross-owner")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ex.ReceiveCommit("stats-cross-attacker", "grp23", "4"); err != nil {
		t.Fatal(err)
	}
	if _, err := ex.AcceptCommit("stats-cross-attacker", tok.Value); !errors.Is(err, impl.ErrTokenMismatch) {
		t.Fatal(err)
	}
	if _, err := ex.ReceiveCommit("stats-confirm-bad", "grp23", "4"); err != nil {
		t.Fatal(err)
	}
	badTok, err := ex.IssueAntiCloggingToken("stats-confirm-bad")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ex.AcceptCommit("stats-confirm-bad", badTok.Value); err != nil {
		t.Fatal(err)
	}
	if _, err := ex.ExchangeConfirm("stats-confirm-bad", stringsRepeat("0", 64)); !errors.Is(err, impl.ErrConfirmMismatch) {
		t.Fatal(err)
	}

	stats := ex.Stats()
	if stats.Associations != 1 {
		t.Fatalf("Associations=%d want 1", stats.Associations)
	}
	if stats.CommitsAccepted != 2 {
		t.Fatalf("CommitsAccepted=%d want 2 (stats-ok + stats-confirm-bad)", stats.CommitsAccepted)
	}
	if stats.TokensIssued != 3 {
		t.Fatalf("TokensIssued=%d want 3", stats.TokensIssued)
	}
	if stats.TokensRejected < 1 {
		t.Fatalf("TokensRejected=%d want >=1", stats.TokensRejected)
	}
	if stats.Failures != 1 {
		t.Fatalf("Failures=%d want 1", stats.Failures)
	}
}
