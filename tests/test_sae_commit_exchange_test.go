package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-net-01"
)

func newSaeExchange() *impl.SaeCommitExchange {
	return impl.NewSaeCommitExchange(impl.SaeConfig{
		Groups:             []impl.SaeGroup{{ID: "grp23", P: "23", Q: "11", G: "2"}},
		WeakGroups:         []string{"legacy-modp"},
		TokenWindow:        10,
		MaxTokensPerWindow: 8,
		MaxPendingCommits:  4,
		MaxFailures:        6,
		MaxGroupOps:        64,
	})
}

func acceptPeer(t *testing.T, ex *impl.SaeCommitExchange, peer, element string) impl.SaeMembership {
	t.Helper()
	if _, err := ex.ReceiveCommit(peer, "grp23", element); err != nil {
		t.Fatalf("receive commit for %s: %v", peer, err)
	}
	tok, err := ex.IssueAntiCloggingToken(peer)
	if err != nil {
		t.Fatalf("issue token for %s: %v", peer, err)
	}
	m, err := ex.AcceptCommit(peer, tok.Value)
	if err != nil {
		t.Fatalf("accept commit for %s: %v", peer, err)
	}
	return m
}

func TestReceiveCommitRecordsValidElement(t *testing.T) {
	ex := newSaeExchange()
	c, err := ex.ReceiveCommit("fe80::1", "grp23", "2")
	if err != nil {
		t.Fatalf("receive valid commit: %v", err)
	}
	if c.Peer != "fe80::1" || c.Group != "grp23" || c.Element != "2" {
		t.Fatalf("commit fields not recorded: %+v", c)
	}
	if c.State != "commit_received" {
		t.Fatalf("commit state = %q, want commit_received", c.State)
	}
	if got := ex.State("fe80::1"); got != "commit_received" {
		t.Fatalf("peer state = %q, want commit_received", got)
	}
	if ex.Stats().Pending != 1 {
		t.Fatalf("pending = %d, want 1", ex.Stats().Pending)
	}
}

func TestReceiveCommitRejectsIdentityElement(t *testing.T) {
	ex := newSaeExchange()
	if _, err := ex.ReceiveCommit("fe80::2", "grp23", "1"); !errors.Is(err, impl.ErrBadElement) {
		t.Fatalf("identity element err = %v, want ErrBadElement", err)
	}
	if got := ex.State("fe80::2"); got != "" {
		t.Fatalf("peer state after rejected element = %q, want empty", got)
	}
	if _, ok := ex.Commit("fe80::2"); ok {
		t.Fatal("rejected commit must not be recorded")
	}
}

func TestReceiveCommitRejectsOutOfRangeEncoding(t *testing.T) {
	ex := newSaeExchange()
	if _, err := ex.ReceiveCommit("fe80::3", "grp23", "24"); !errors.Is(err, impl.ErrBadElement) {
		t.Fatalf("out of range element err = %v, want ErrBadElement", err)
	}
	if _, err := ex.ReceiveCommit("fe80::3", "grp23", "not-a-number"); !errors.Is(err, impl.ErrBadElement) {
		t.Fatalf("malformed element err = %v, want ErrBadElement", err)
	}
}

func TestReceiveCommitRejectsWeakGroup(t *testing.T) {
	ex := newSaeExchange()
	if _, err := ex.ReceiveCommit("fe80::4", "legacy-modp", "2"); !errors.Is(err, impl.ErrWeakGroup) {
		t.Fatalf("weak group err = %v, want ErrWeakGroup", err)
	}
	if got := ex.State("fe80::4"); got != "" {
		t.Fatalf("weak group proposal must not be recorded, state = %q", got)
	}
}

func TestReceiveCommitRejectsUnknownGroup(t *testing.T) {
	ex := newSaeExchange()
	if _, err := ex.ReceiveCommit("fe80::5", "grp99", "2"); !errors.Is(err, impl.ErrUnknownGroup) {
		t.Fatalf("unknown group err = %v, want ErrUnknownGroup", err)
	}
	if ex.Stats().Pending != 0 {
		t.Fatalf("pending = %d, want 0", ex.Stats().Pending)
	}
}

func TestIssueTokenDerivesWindowFromClock(t *testing.T) {
	ex := newSaeExchange()
	ex.SetNow(25)
	if _, err := ex.ReceiveCommit("fe80::6", "grp23", "2"); err != nil {
		t.Fatalf("receive commit: %v", err)
	}
	tok, err := ex.IssueAntiCloggingToken("fe80::6")
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	if tok.Window != 2 {
		t.Fatalf("token window = %d, want 2", tok.Window)
	}
	if tok.Peer != "fe80::6" {
		t.Fatalf("token peer = %q, want fe80::6", tok.Peer)
	}
	if len(tok.Value) != 32 {
		t.Fatalf("token length = %d, want 32 hex chars", len(tok.Value))
	}
	if got := ex.State("fe80::6"); got != "token_issued" {
		t.Fatalf("peer state = %q, want token_issued", got)
	}
}

func TestAcceptCommitDerivesSharedKey(t *testing.T) {
	ex := newSaeExchange()
	if _, err := ex.ReceiveCommit("fe80::7", "grp23", "2"); err != nil {
		t.Fatalf("receive commit: %v", err)
	}
	tok, err := ex.IssueAntiCloggingToken("fe80::7")
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	m, err := ex.AcceptCommit("fe80::7", tok.Value)
	if err != nil {
		t.Fatalf("accept commit: %v", err)
	}
	want := ex.DeriveKey("grp23", "2", tok.Value)
	if m.Key != want {
		t.Fatalf("membership key = %q, want %q", m.Key, want)
	}
	key, ok := ex.Key("fe80::7")
	if !ok || key != want {
		t.Fatalf("current key = %q/%v, want %q", key, ok, want)
	}
	if m.State != "commit_accepted" {
		t.Fatalf("membership state = %q, want commit_accepted", m.State)
	}
	if m.Confirm == "" || m.Confirm != mustConfirm(t, ex, "fe80::7") {
		t.Fatalf("confirm value not derived from commit and key: %q", m.Confirm)
	}
}

func mustConfirm(t *testing.T, ex *impl.SaeCommitExchange, peer string) string {
	t.Helper()
	confirm, err := ex.ConfirmValue(peer)
	if err != nil {
		t.Fatalf("confirm value for %s: %v", peer, err)
	}
	return confirm
}

func TestAcceptCommitBindsTokenToSource(t *testing.T) {
	ex := newSaeExchange()
	if _, err := ex.ReceiveCommit("fe80::8", "grp23", "2"); err != nil {
		t.Fatalf("receive commit for sender: %v", err)
	}
	if _, err := ex.ReceiveCommit("fe80::9", "grp23", "4"); err != nil {
		t.Fatalf("receive commit for other peer: %v", err)
	}
	tok, err := ex.IssueAntiCloggingToken("fe80::8")
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	if _, err := ex.AcceptCommit("fe80::9", tok.Value); !errors.Is(err, impl.ErrTokenMismatch) {
		t.Fatalf("cross source accept err = %v, want ErrTokenMismatch", err)
	}
	if got := ex.State("fe80::9"); got != "commit_received" {
		t.Fatalf("other peer state = %q, want commit_received", got)
	}
	if _, err := ex.AcceptCommit("fe80::8", tok.Value); err != nil {
		t.Fatalf("token must stay usable for its source: %v", err)
	}
}

func TestAcceptCommitRejectsReusedToken(t *testing.T) {
	ex := newSaeExchange()
	if _, err := ex.ReceiveCommit("fe80::a", "grp23", "2"); err != nil {
		t.Fatalf("receive commit: %v", err)
	}
	tok, err := ex.IssueAntiCloggingToken("fe80::a")
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	if _, err := ex.AcceptCommit("fe80::a", tok.Value); err != nil {
		t.Fatalf("first accept: %v", err)
	}
	if _, err := ex.AcceptCommit("fe80::a", tok.Value); !errors.Is(err, impl.ErrTokenReused) {
		t.Fatalf("second accept err = %v, want ErrTokenReused", err)
	}
	if ex.Stats().CommitsAccepted != 1 {
		t.Fatalf("accepted commits = %d, want 1", ex.Stats().CommitsAccepted)
	}
}

func TestAcceptCommitRejectsStaleWindowToken(t *testing.T) {
	ex := newSaeExchange()
	ex.SetNow(3)
	if _, err := ex.ReceiveCommit("fe80::b", "grp23", "2"); err != nil {
		t.Fatalf("receive commit: %v", err)
	}
	tok, err := ex.IssueAntiCloggingToken("fe80::b")
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	ex.SetNow(42)
	if _, err := ex.AcceptCommit("fe80::b", tok.Value); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("stale token err = %v, want ErrTokenExpired", err)
	}
	if got := ex.State("fe80::b"); got != "token_issued" {
		t.Fatalf("state after expired token = %q, want token_issued", got)
	}
}

func TestExchangeConfirmMismatchClosesAssociation(t *testing.T) {
	ex := newSaeExchange()
	if _, err := ex.ReceiveCommit("fe80::c", "grp23", "2"); err != nil {
		t.Fatalf("receive commit: %v", err)
	}
	tok, err := ex.IssueAntiCloggingToken("fe80::c")
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	if _, err := ex.AcceptCommit("fe80::c", tok.Value); err != nil {
		t.Fatalf("accept commit: %v", err)
	}
	if _, err := ex.ExchangeConfirm("fe80::c", "0000000000000000000000000000000000000000"); !errors.Is(err, impl.ErrConfirmMismatch) {
		t.Fatalf("bad confirm err = %v, want ErrConfirmMismatch", err)
	}
	if got := ex.State("fe80::c"); got != "closed" {
		t.Fatalf("state after confirm mismatch = %q, want closed", got)
	}
	if _, ok := ex.Key("fe80::c"); ok {
		t.Fatal("key must be dropped after confirm mismatch")
	}

	fresh := newSaeExchange()
	m := acceptPeer(t, fresh, "fe80::d", "2")
	sess, err := fresh.ExchangeConfirm("fe80::d", m.Confirm)
	if err != nil {
		t.Fatalf("confirm with covering value: %v", err)
	}
	if sess.State != "associated" || fresh.State("fe80::d") != "associated" {
		t.Fatalf("association state = %q", sess.State)
	}
}

func TestConfirmValueDependsOnPeerCommit(t *testing.T) {
	ex := newSaeExchange()
	m1 := acceptPeer(t, ex, "fe80::e", "2")
	m2 := acceptPeer(t, ex, "fe80::f", "4")
	if m1.Confirm == m2.Confirm {
		t.Fatalf("confirm values for distinct commits match: %q", m1.Confirm)
	}
	if m1.Confirm != mustConfirm(t, ex, "fe80::e") || m2.Confirm != mustConfirm(t, ex, "fe80::f") {
		t.Fatal("confirm value must follow the recorded commit of that peer")
	}
}

func TestDisconnectClearsKeyAndIsIdempotent(t *testing.T) {
	ex := newSaeExchange()
	m := acceptPeer(t, ex, "fe80::10", "2")
	if _, err := ex.ExchangeConfirm("fe80::10", m.Confirm); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if err := ex.Disconnect("fe80::10"); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	if got := ex.State("fe80::10"); got != "closed" {
		t.Fatalf("state after disconnect = %q, want closed", got)
	}
	if _, ok := ex.Key("fe80::10"); ok {
		t.Fatal("key must be gone after disconnect")
	}
	if err := ex.Disconnect("fe80::10"); err != nil {
		t.Fatalf("repeated disconnect must succeed: %v", err)
	}
	if err := ex.Disconnect("fe80::99"); !errors.Is(err, impl.ErrPeerNotFound) {
		t.Fatalf("unknown peer disconnect err = %v, want ErrPeerNotFound", err)
	}
}

func TestConcurrentAcceptHasSingleWinner(t *testing.T) {
	ex := newSaeExchange()
	if _, err := ex.ReceiveCommit("fe80::11", "grp23", "2"); err != nil {
		t.Fatalf("receive commit: %v", err)
	}
	tok, err := ex.IssueAntiCloggingToken("fe80::11")
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			_, errs[slot] = ex.AcceptCommit("fe80::11", tok.Value)
		}(i)
	}
	wg.Wait()
	success, reused := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			success++
		case errors.Is(err, impl.ErrTokenReused):
			reused++
		}
	}
	if success != 1 || reused != 1 {
		t.Fatalf("success=%d reused=%d, want exactly one winner", success, reused)
	}
	if ex.Stats().CommitsAccepted != 1 {
		t.Fatalf("accepted commits = %d, want 1", ex.Stats().CommitsAccepted)
	}
}

func TestSnapshotRestoreKeepsConsumedTokenAndKey(t *testing.T) {
	ex := newSaeExchange()
	ex.SetNow(7)
	if _, err := ex.ReceiveCommit("fe80::12", "grp23", "2"); err != nil {
		t.Fatalf("receive commit: %v", err)
	}
	tok, err := ex.IssueAntiCloggingToken("fe80::12")
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	m, err := ex.AcceptCommit("fe80::12", tok.Value)
	if err != nil {
		t.Fatalf("accept commit: %v", err)
	}
	tokState := ex.State("fe80::12")
	data, err := ex.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("snapshot must not be empty")
	}

	restored := newSaeExchange()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := restored.State("fe80::12"); got != tokState {
		t.Fatalf("restored state = %q, want %q", got, tokState)
	}
	key, ok := restored.Key("fe80::12")
	if !ok || key != m.Key {
		t.Fatalf("restored key = %q/%v, want %q", key, ok, m.Key)
	}
	if _, err := restored.AcceptCommit("fe80::12", tok.Value); !errors.Is(err, impl.ErrTokenReused) {
		t.Fatalf("redeemed token after restore err = %v, want ErrTokenReused", err)
	}
	sess, err := restored.ExchangeConfirm("fe80::12", m.Confirm)
	if err != nil || sess.State != "associated" {
		t.Fatalf("confirm after restore = %q, %v", sess.State, err)
	}
	if err := restored.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot err = %v, want ErrBadSnapshot", err)
	}
	if got := restored.State("fe80::12"); got != "associated" {
		t.Fatalf("state changed after rejected restore: %q", got)
	}
}
