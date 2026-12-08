package task

import (
	"bytes"
	"errors"
	"testing"

	impl "gsb/batch67-go-safety-net-12"
)

func testSaeConfig() impl.SaeConfig {
	return impl.SaeConfig{
		MaxAttempts:   4,
		MaxPeers:      4,
		MaxPMKEntries: 2,
		PMKLifetime:   3,
		ScalarSize:    4,
		ElementSize:   8,
		AllowedGroups: []uint16{19, 20},
	}
}

func beginPeer(t *testing.T, g *impl.SaeCommitConfirmGate, address string) impl.AntiFloodToken {
	t.Helper()
	token, err := g.Begin(address)
	if err != nil {
		t.Fatalf("Begin(%q) failed: %v", address, err)
	}
	return token
}

func validCommit(token impl.AntiFloodToken) impl.CommitMessage {
	return impl.CommitMessage{
		Token:   token.Value,
		Group:   19,
		Scalar:  []byte{1, 2, 3, 4},
		Element: []byte{1, 2, 3, 4, 5, 6, 7, 8},
	}
}

func TestBeginIssuesTokenAndReplacesGeneration(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(testSaeConfig())
	first := beginPeer(t, g, "192.0.2.10")
	if first.Value == "" || first.Address != "192.0.2.10" || first.Generation != 1 {
		t.Fatalf("first token = %+v, want a valued token for the address at generation 1", first)
	}
	peer, ok := g.PeerState("192.0.2.10")
	if !ok || peer.State != impl.StateTokenIssued || peer.Attempts != 0 {
		t.Fatalf("peer after Begin = %+v/%v, want token-issued with zero attempts", peer, ok)
	}
	second := beginPeer(t, g, "192.0.2.10")
	if second.Generation != 2 || second.Value == first.Value {
		t.Fatalf("second token = %+v, want a new generation and value", second)
	}
	verdict, err := g.SubmitCommit("192.0.2.10", validCommit(first))
	if err != nil {
		t.Fatalf("stale-token SubmitCommit failed: %v", err)
	}
	if verdict.Computed || verdict.Accepted || !verdict.TokenReissued || verdict.Reason != impl.ReasonTokenReplay {
		t.Fatalf("stale-token verdict = %+v, want only a token reissue", verdict)
	}
	if verdict.Token.Value != second.Value {
		t.Fatalf("reissued token = %q, want the active token %q", verdict.Token.Value, second.Value)
	}
}

func TestBeginValidatesAddressAndPeerBudget(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(testSaeConfig())
	if _, err := g.Begin(" "); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("blank address error = %v, want ErrInvalidArgument", err)
	}
	cfg := testSaeConfig()
	cfg.MaxPeers = 1
	small := impl.NewSaeCommitConfirmGate(cfg)
	beginPeer(t, small, "192.0.2.11")
	if _, err := small.Begin("192.0.2.12"); !errors.Is(err, impl.ErrPeerBudget) {
		t.Fatalf("peer budget error = %v, want ErrPeerBudget", err)
	}
}

func TestSubmitCommitAcceptsValidFrame(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(testSaeConfig())
	token := beginPeer(t, g, "192.0.2.20")
	verdict, err := g.SubmitCommit("192.0.2.20", validCommit(token))
	if err != nil {
		t.Fatalf("SubmitCommit failed: %v", err)
	}
	if !verdict.Accepted || !verdict.Computed || verdict.Reason != impl.ReasonCommitOK {
		t.Fatalf("verdict = %+v, want an accepted and computed commit", verdict)
	}
	if verdict.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", verdict.Attempts)
	}
	peer, ok := g.PeerState("192.0.2.20")
	if !ok || peer.State != impl.StateCommitAccepted || !peer.HasCommit || peer.Group != 19 {
		t.Fatalf("peer = %+v/%v, want a recorded commit in group 19", peer, ok)
	}
	if stats := g.Stats(); stats.Computed != 1 || stats.Attempts != 1 {
		t.Fatalf("stats = %+v, want one computed attempt", stats)
	}
}

func TestReplayedTokenOnlyReissuesToken(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(testSaeConfig())
	token := beginPeer(t, g, "192.0.2.21")
	frame := validCommit(token)
	if _, err := g.SubmitCommit("192.0.2.21", frame); err != nil {
		t.Fatalf("first SubmitCommit failed: %v", err)
	}
	replay, err := g.SubmitCommit("192.0.2.21", frame)
	if err != nil {
		t.Fatalf("replayed SubmitCommit failed: %v", err)
	}
	if replay.Accepted || replay.Computed || !replay.TokenReissued {
		t.Fatalf("replay verdict = %+v, want no computation and a token reissue", replay)
	}
	if replay.Reason != impl.ReasonTokenReplay || replay.Attempts != 2 {
		t.Fatalf("replay verdict = %+v, want token-replay at attempt 2", replay)
	}
	if replay.Token.Value == "" || replay.Token.Value == token.Value {
		t.Fatalf("replay token = %q, want a fresh token", replay.Token.Value)
	}
}

func TestAttemptBudgetStopsComputation(t *testing.T) {
	cfg := testSaeConfig()
	cfg.MaxAttempts = 2
	g := impl.NewSaeCommitConfirmGate(cfg)
	token := beginPeer(t, g, "192.0.2.22")

	bad := validCommit(token)
	bad.Token = "unknown-token"
	first, err := g.SubmitCommit("192.0.2.22", bad)
	if err != nil {
		t.Fatalf("unknown-token SubmitCommit failed: %v", err)
	}
	if first.Computed || !first.TokenReissued || first.Attempts != 1 {
		t.Fatalf("unknown-token verdict = %+v, want a token reissue at attempt 1", first)
	}

	grouped := validCommit(first.Token)
	grouped.Group = 21
	if _, err := g.SubmitCommit("192.0.2.22", grouped); !errors.Is(err, impl.ErrGroupRejected) {
		t.Fatalf("group rejection error = %v, want ErrGroupRejected", err)
	}

	retry := beginPeer(t, g, "192.0.2.22")
	exhausted, err := g.SubmitCommit("192.0.2.22", validCommit(retry))
	if err != nil {
		t.Fatalf("exhausted SubmitCommit failed: %v", err)
	}
	if exhausted.Computed || exhausted.Accepted || !exhausted.TokenReissued {
		t.Fatalf("exhausted verdict = %+v, want only a token reissue", exhausted)
	}
	if exhausted.Reason != impl.ReasonAttemptLimit || exhausted.Attempts != 3 {
		t.Fatalf("exhausted verdict = %+v, want attempt-limit at attempt 3", exhausted)
	}
}

func TestGroupOutsideAllowedSetAbortsExchange(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(testSaeConfig())
	token := beginPeer(t, g, "192.0.2.23")
	frame := validCommit(token)
	frame.Group = 21
	if _, err := g.SubmitCommit("192.0.2.23", frame); !errors.Is(err, impl.ErrGroupRejected) {
		t.Fatalf("group error = %v, want ErrGroupRejected", err)
	}
	peer, ok := g.PeerState("192.0.2.23")
	if !ok || peer.State != impl.StateAborted {
		t.Fatalf("peer = %+v/%v, want an aborted exchange", peer, ok)
	}
	if _, err := g.DeriveConfirm("192.0.2.23"); !errors.Is(err, impl.ErrStateMismatch) {
		t.Fatalf("DeriveConfirm after abort error = %v, want ErrStateMismatch", err)
	}
	if _, ok := g.PMK("192.0.2.23"); ok {
		t.Fatal("aborted group negotiation wrote a pairwise master key")
	}
}

func TestScalarAndElementValidation(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(testSaeConfig())
	token := beginPeer(t, g, "192.0.2.24")
	shortScalar := validCommit(token)
	shortScalar.Scalar = []byte{1, 2}
	if _, err := g.SubmitCommit("192.0.2.24", shortScalar); !errors.Is(err, impl.ErrInvalidScalar) {
		t.Fatalf("short scalar error = %v, want ErrInvalidScalar", err)
	}
	peer, ok := g.PeerState("192.0.2.24")
	if !ok || peer.State != impl.StateAborted {
		t.Fatalf("peer after short scalar = %+v/%v, want aborted", peer, ok)
	}

	second := beginPeer(t, g, "192.0.2.24")
	degenerate := validCommit(second)
	degenerate.Element = make([]byte, 8)
	if _, err := g.SubmitCommit("192.0.2.24", degenerate); !errors.Is(err, impl.ErrInvalidElement) {
		t.Fatalf("degenerate element error = %v, want ErrInvalidElement", err)
	}
}

func TestConfirmSuccessCachesPMK(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(testSaeConfig())
	token := beginPeer(t, g, "192.0.2.25")
	if _, err := g.SubmitCommit("192.0.2.25", validCommit(token)); err != nil {
		t.Fatalf("SubmitCommit failed: %v", err)
	}
	derived, err := g.DeriveConfirm("192.0.2.25")
	if err != nil {
		t.Fatalf("DeriveConfirm failed: %v", err)
	}
	if len(derived) != 32 {
		t.Fatalf("derived confirm length = %d, want 32", len(derived))
	}
	verdict, err := g.Confirm("192.0.2.25", derived)
	if err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	if !verdict.Authenticated || !verdict.PMKCached || verdict.Reason != impl.ReasonConfirmOK {
		t.Fatalf("confirm verdict = %+v, want an authenticated exchange with a cached key", verdict)
	}
	if verdict.Generation != 1 {
		t.Fatalf("confirm generation = %d, want 1", verdict.Generation)
	}
	entry, ok := g.PMK("192.0.2.25")
	if !ok || entry.KeyID == "" || entry.Generation != 1 || entry.CreatedEpoch != 0 {
		t.Fatalf("pmk entry = %+v/%v, want a cached key at the current epoch", entry, ok)
	}
	peer, ok := g.PeerState("192.0.2.25")
	if !ok || peer.State != impl.StateAuthenticated || !peer.Authenticated {
		t.Fatalf("peer = %+v/%v, want authenticated", peer, ok)
	}
	if _, err := g.DeriveConfirm("192.0.2.25"); !errors.Is(err, impl.ErrStateMismatch) {
		t.Fatalf("DeriveConfirm after success error = %v, want ErrStateMismatch", err)
	}
}

func TestConfirmMismatchAbortsAndSkipsPMK(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(testSaeConfig())
	token := beginPeer(t, g, "192.0.2.26")
	if _, err := g.SubmitCommit("192.0.2.26", validCommit(token)); err != nil {
		t.Fatalf("SubmitCommit failed: %v", err)
	}
	wrong := make([]byte, 32)
	wrong[0] = 9
	if _, err := g.Confirm("192.0.2.26", wrong); !errors.Is(err, impl.ErrConfirmMismatch) {
		t.Fatalf("confirm mismatch error = %v, want ErrConfirmMismatch", err)
	}
	if _, ok := g.PMK("192.0.2.26"); ok {
		t.Fatal("mismatched confirm wrote a pairwise master key")
	}
	peer, ok := g.PeerState("192.0.2.26")
	if !ok || peer.State != impl.StateAborted {
		t.Fatalf("peer = %+v/%v, want aborted", peer, ok)
	}
	if _, err := g.DeriveConfirm("192.0.2.26"); !errors.Is(err, impl.ErrStateMismatch) {
		t.Fatalf("DeriveConfirm after mismatch error = %v, want ErrStateMismatch and cleared temporaries", err)
	}
}

func TestNewExchangeRejectsOldConfirm(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(testSaeConfig())
	token := beginPeer(t, g, "192.0.2.27")
	if _, err := g.SubmitCommit("192.0.2.27", validCommit(token)); err != nil {
		t.Fatalf("SubmitCommit failed: %v", err)
	}
	derived, err := g.DeriveConfirm("192.0.2.27")
	if err != nil {
		t.Fatalf("DeriveConfirm failed: %v", err)
	}
	fresh := beginPeer(t, g, "192.0.2.27")
	if fresh.Generation == token.Generation {
		t.Fatalf("new exchange generation = %d, want a newer generation", fresh.Generation)
	}
	if _, err := g.Confirm("192.0.2.27", derived); !errors.Is(err, impl.ErrStateMismatch) {
		t.Fatalf("stale confirm error = %v, want ErrStateMismatch", err)
	}
	if _, ok := g.PMK("192.0.2.27"); ok {
		t.Fatal("stale confirm produced a cache entry")
	}
	peer, ok := g.PeerState("192.0.2.27")
	if !ok || peer.Generation != fresh.Generation || peer.State != impl.StateTokenIssued {
		t.Fatalf("peer = %+v/%v, want the new token-issued generation", peer, ok)
	}
}

func TestPMKCacheEvictsOldestEntry(t *testing.T) {
	cfg := testSaeConfig()
	cfg.MaxPMKEntries = 2
	cfg.MaxPeers = 4
	g := impl.NewSaeCommitConfirmGate(cfg)
	addresses := []string{"192.0.2.31", "192.0.2.32", "192.0.2.33"}
	for _, address := range addresses {
		token := beginPeer(t, g, address)
		if _, err := g.SubmitCommit(address, validCommit(token)); err != nil {
			t.Fatalf("SubmitCommit(%q) failed: %v", address, err)
		}
		derived, err := g.DeriveConfirm(address)
		if err != nil {
			t.Fatalf("DeriveConfirm(%q) failed: %v", address, err)
		}
		if _, err := g.Confirm(address, derived); err != nil {
			t.Fatalf("Confirm(%q) failed: %v", address, err)
		}
	}
	if got := g.PMKCount(); got != 2 {
		t.Fatalf("pmk count = %d, want 2", got)
	}
	if _, ok := g.PMK(addresses[0]); ok {
		t.Fatal("oldest cache entry survived eviction")
	}
	if _, ok := g.PMK(addresses[1]); !ok {
		t.Fatal("second cache entry was evicted")
	}
	if _, ok := g.PMK(addresses[2]); !ok {
		t.Fatal("newest cache entry is missing")
	}
	if stats := g.Stats(); stats.PMKEvicted != 1 {
		t.Fatalf("evictions = %d, want 1", stats.PMKEvicted)
	}
}

func TestEpochExpiresTokensAndPMK(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(testSaeConfig())
	old := beginPeer(t, g, "192.0.2.41")
	if epoch := g.AdvanceEpoch(); epoch != 1 {
		t.Fatalf("epoch = %d, want 1", epoch)
	}
	if g.Epoch() != 1 {
		t.Fatalf("Epoch() = %d, want 1", g.Epoch())
	}
	verdict, err := g.SubmitCommit("192.0.2.41", validCommit(old))
	if err != nil {
		t.Fatalf("expired-token SubmitCommit failed: %v", err)
	}
	if verdict.Computed || !verdict.TokenReissued {
		t.Fatalf("expired-token verdict = %+v, want only a token reissue", verdict)
	}

	token := beginPeer(t, g, "192.0.2.42")
	if _, err := g.SubmitCommit("192.0.2.42", validCommit(token)); err != nil {
		t.Fatalf("SubmitCommit failed: %v", err)
	}
	derived, err := g.DeriveConfirm("192.0.2.42")
	if err != nil {
		t.Fatalf("DeriveConfirm failed: %v", err)
	}
	if _, err := g.Confirm("192.0.2.42", derived); err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	g.AdvanceEpoch()
	g.AdvanceEpoch()
	if _, ok := g.PMK("192.0.2.42"); !ok {
		t.Fatal("cache entry expired before its lifetime")
	}
	g.AdvanceEpoch()
	if _, ok := g.PMK("192.0.2.42"); ok {
		t.Fatal("cache entry survived its lifetime")
	}
	if got := g.PMKCount(); got != 0 {
		t.Fatalf("pmk count = %d, want 0", got)
	}
	if stats := g.Stats(); stats.PMKExpired < 1 {
		t.Fatalf("expired entries = %d, want at least 1", stats.PMKExpired)
	}
}

func TestStatsCountsExchangeActivity(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(testSaeConfig())
	token := beginPeer(t, g, "192.0.2.51")
	frame := validCommit(token)
	if _, err := g.SubmitCommit("192.0.2.51", frame); err != nil {
		t.Fatalf("SubmitCommit failed: %v", err)
	}
	if _, err := g.SubmitCommit("192.0.2.51", frame); err != nil {
		t.Fatalf("replayed SubmitCommit failed: %v", err)
	}
	derived, err := g.DeriveConfirm("192.0.2.51")
	if err != nil {
		t.Fatalf("DeriveConfirm failed: %v", err)
	}
	if _, err := g.Confirm("192.0.2.51", derived); err != nil {
		t.Fatalf("Confirm failed: %v", err)
	}
	stats := g.Stats()
	if stats.Peers != 1 || stats.TokensIssued != 2 || stats.Attempts != 2 {
		t.Fatalf("stats = %+v, want one peer, two tokens and two attempts", stats)
	}
	if stats.Computed != 1 || stats.TokenReplays != 1 {
		t.Fatalf("stats = %+v, want one computation and one replay", stats)
	}
	if stats.ConfirmSuccess != 1 || stats.PMKCached != 1 {
		t.Fatalf("stats = %+v, want one success and one cached key", stats)
	}
}

func TestSnapshotRestorePreservesExchange(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(testSaeConfig())
	token := beginPeer(t, g, "192.0.2.61")
	if _, err := g.SubmitCommit("192.0.2.61", validCommit(token)); err != nil {
		t.Fatalf("SubmitCommit failed: %v", err)
	}
	derived, err := g.DeriveConfirm("192.0.2.61")
	if err != nil {
		t.Fatalf("DeriveConfirm failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewSaeCommitConfirmGate(testSaeConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	peer, ok := restored.PeerState("192.0.2.61")
	if !ok || peer.State != impl.StateCommitAccepted || peer.Generation != 1 {
		t.Fatalf("restored peer = %+v/%v, want the commit-accepted generation", peer, ok)
	}
	restoredDerived, err := restored.DeriveConfirm("192.0.2.61")
	if err != nil {
		t.Fatalf("restored DeriveConfirm failed: %v", err)
	}
	if !bytes.Equal(restoredDerived, derived) {
		t.Fatalf("restored derived confirm = %x, want %x", restoredDerived, derived)
	}
	if _, err := restored.Confirm("192.0.2.61", restoredDerived); err != nil {
		t.Fatalf("restored Confirm failed: %v", err)
	}
	if _, ok := restored.PMK("192.0.2.61"); !ok {
		t.Fatal("restored gate did not cache the pairwise master key")
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	g := impl.NewSaeCommitConfirmGate(testSaeConfig())
	beginPeer(t, g, "192.0.2.71")
	if err := g.Restore([]byte("broken-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := g.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	peer, ok := g.PeerState("192.0.2.71")
	if !ok || peer.State != impl.StateTokenIssued {
		t.Fatalf("peer after rejected restore = %+v/%v, want the untouched token-issued state", peer, ok)
	}
}
