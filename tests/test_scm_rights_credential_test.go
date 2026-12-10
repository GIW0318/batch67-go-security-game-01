package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-scm-rights-credential"
)

func testRightsConfig() impl.RightsConfig {
	return impl.RightsConfig{
		MaxInflight: 8,
		CredRounds:  4,
		PeerCap:     8,
		SweepBudget: 4,
	}
}

func newRightsGate(t *testing.T, cfg impl.RightsConfig) *impl.RightsGate {
	t.Helper()
	return impl.NewRightsGate(cfg)
}

func registerPeer(t *testing.T, gate *impl.RightsGate, pid string, uid int) impl.Peer {
	t.Helper()
	peer, err := gate.RegisterPeer(pid, uid)
	if err != nil {
		t.Fatalf("RegisterPeer(%s, %d): %v", pid, uid, err)
	}
	return peer
}

func grantPeer(t *testing.T, gate *impl.RightsGate, pid string) impl.Peer {
	t.Helper()
	peer, err := gate.GrantPeer(pid)
	if err != nil {
		t.Fatalf("GrantPeer(%s): %v", pid, err)
	}
	return peer
}

func registerSocket(t *testing.T, gate *impl.RightsGate, sockID, ownerPID string) impl.Socket {
	t.Helper()
	socket, err := gate.RegisterSocket(sockID, ownerPID)
	if err != nil {
		t.Fatalf("RegisterSocket(%s, %s): %v", sockID, ownerPID, err)
	}
	return socket
}

func checkPeer(t *testing.T, gate *impl.RightsGate, sockID, pid string) impl.Clearance {
	t.Helper()
	clearance, err := gate.CheckPeer(sockID, pid)
	if err != nil {
		t.Fatalf("CheckPeer(%s, %s): %v", sockID, pid, err)
	}
	return clearance
}

func sendFD(t *testing.T, gate *impl.RightsGate, sockID, senderPID, fdID string) impl.Handle {
	t.Helper()
	handle, err := gate.SendFD(sockID, senderPID, fdID)
	if err != nil {
		t.Fatalf("SendFD(%s, %s, %s): %v", sockID, senderPID, fdID, err)
	}
	return handle
}

func recvFD(t *testing.T, gate *impl.RightsGate, sockID, fdID string) impl.RecvReceipt {
	t.Helper()
	receipt, err := gate.RecvFD(sockID, fdID)
	if err != nil {
		t.Fatalf("RecvFD(%s, %s): %v", sockID, fdID, err)
	}
	return receipt
}

func TestNewRightsGateStartsEmpty(t *testing.T) {
	cfg := testRightsConfig()
	gate := impl.NewRightsGate(cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Round(); got != 0 {
		t.Fatalf("Round() = %d, want a fresh gate at round 0", got)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh gate", got)
	}
	if got := gate.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh gate", got)
	}
	if got := gate.PeerCount(); got != 0 {
		t.Fatalf("PeerCount() = %d, want no peers", got)
	}
	if got := gate.SocketCount(); got != 0 {
		t.Fatalf("SocketCount() = %d, want no sockets", got)
	}
	if got := gate.InflightCount(); got != 0 {
		t.Fatalf("InflightCount() = %d, want no handles", got)
	}
	if _, ok := gate.Peer("pid-7"); ok {
		t.Fatal("Peer reported a peer that was never registered")
	}
	if _, ok := gate.Socket("sock-5"); ok {
		t.Fatal("Socket reported a socket that was never registered")
	}
	if _, ok := gate.Clearance("sock-5", "pid-7"); ok {
		t.Fatal("Clearance reported a check that was never made")
	}
	if got := gate.Peers(); len(got) != 0 {
		t.Fatalf("Peers() = %+v, want none", got)
	}
	if got := gate.Sockets(); len(got) != 0 {
		t.Fatalf("Sockets() = %+v, want none", got)
	}
	if got := gate.Inflight("sock-5"); len(got) != 0 {
		t.Fatalf("Inflight(sock-5) = %+v, want none", got)
	}
	if got := gate.Handles(); len(got) != 0 {
		t.Fatalf("Handles() = %+v, want none", got)
	}
	stats := gate.Stats()
	if stats.Peers != 0 || stats.Inflight != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty gate at generation 1", stats)
	}
	peer := registerPeer(t, gate, "pid-7", 1000)
	if peer.PID != "pid-7" || peer.UID != 1000 || peer.Authorized || peer.Epoch != 1 || peer.Revision != 1 {
		t.Fatalf("RegisterPeer = %+v, want an unauthorized peer at epoch 1", peer)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted registration", got)
	}
	if got := gate.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted registration", got)
	}
	stats = gate.Stats()
	if stats.Peers != 1 || stats.Authorized != 0 || stats.Generation != 2 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one unauthorized peer", stats)
	}
}

func TestConfigureAdoptsNewBounds(t *testing.T) {
	cfg := testRightsConfig()
	gate := newRightsGate(t, cfg)
	wider := impl.RightsConfig{MaxInflight: 16, CredRounds: 8, PeerCap: 12, SweepBudget: 8}
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := gate.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 because configuration is not a gate revision", got)
	}
	registerPeer(t, gate, "pid-7", 1000)
	if got := gate.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after one registration", got)
	}
	if got := gate.PeerCount(); got != 1 {
		t.Fatalf("PeerCount() = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testRightsConfig()
	gate := newRightsGate(t, cfg)
	cases := []struct {
		name string
		cfg  impl.RightsConfig
	}{
		{"zero inflight", impl.RightsConfig{MaxInflight: 0, CredRounds: 2, PeerCap: 4, SweepBudget: 2}},
		{"negative inflight", impl.RightsConfig{MaxInflight: -2, CredRounds: 2, PeerCap: 4, SweepBudget: 2}},
		{"zero rounds", impl.RightsConfig{MaxInflight: 4, CredRounds: 0, PeerCap: 4, SweepBudget: 2}},
		{"zero peers", impl.RightsConfig{MaxInflight: 4, CredRounds: 2, PeerCap: 0, SweepBudget: 2}},
		{"zero sweep budget", impl.RightsConfig{MaxInflight: 4, CredRounds: 2, PeerCap: 4, SweepBudget: 0}},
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
	if err := gate.Configure(cfg); err != nil {
		t.Fatalf("Configure(original bounds): %v", err)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestRegisterPeerAndSocket(t *testing.T) {
	gate := newRightsGate(t, testRightsConfig())
	registerPeer(t, gate, "pid-7", 1000)
	peer := grantPeer(t, gate, "pid-7")
	if !peer.Authorized || peer.Epoch != 2 || peer.Revision != 2 || peer.UID != 1000 {
		t.Fatalf("GrantPeer = %+v, want an active peer at epoch 2", peer)
	}
	socket := registerSocket(t, gate, "sock-5", "pid-7")
	if socket.SockID != "sock-5" || socket.OwnerPID != "pid-7" || socket.State != impl.SocketOpen {
		t.Fatalf("RegisterSocket = %+v, want an open socket owned by pid-7", socket)
	}
	if socket.Generation != 1 || socket.Inflight != 0 || socket.Revision != 3 {
		t.Fatalf("RegisterSocket = %+v, want generation 1 and no inflight handles", socket)
	}
	if got := gate.PeerCount(); got != 1 {
		t.Fatalf("PeerCount() = %d, want 1", got)
	}
	if got := gate.SocketCount(); got != 1 {
		t.Fatalf("SocketCount() = %d, want 1", got)
	}
	if got := gate.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4", got)
	}
	if got := gate.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	stats := gate.Stats()
	if stats.Peers != 1 || stats.Authorized != 1 || stats.Sockets != 1 || stats.OpenSockets != 1 || stats.Grants != 1 {
		t.Fatalf("Stats() = %+v, want one authorized peer on one open socket", stats)
	}
}

func TestCheckPeerIssuesClearance(t *testing.T) {
	gate := newRightsGate(t, testRightsConfig())
	registerPeer(t, gate, "pid-7", 1000)
	grantPeer(t, gate, "pid-7")
	registerSocket(t, gate, "sock-5", "pid-7")
	clearance := checkPeer(t, gate, "sock-5", "pid-7")
	if clearance.SockID != "sock-5" || clearance.PID != "pid-7" {
		t.Fatalf("CheckPeer = %+v, want a clearance for pid-7 on sock-5", clearance)
	}
	if clearance.SocketGeneration != 1 || clearance.PeerEpoch != 2 {
		t.Fatalf("CheckPeer = %+v, want socket generation 1 and peer epoch 2", clearance)
	}
	if clearance.Round != 0 || clearance.ExpiresAt != 4 || clearance.Revision != 4 {
		t.Fatalf("CheckPeer = %+v, want a clearance expiring at round 4", clearance)
	}
	if got := gate.Generation(); got != 4 {
		t.Fatalf("Generation() = %d, want 4 because a check is not an index change", got)
	}
	if got := gate.Revision(); got != 4 {
		t.Fatalf("Revision() = %d, want 4", got)
	}
	stored, ok := gate.Clearance("sock-5", "pid-7")
	if !ok || stored.PeerEpoch != 2 || stored.SocketGeneration != 1 {
		t.Fatalf("Clearance(sock-5, pid-7) = %+v/%v, want the issued clearance", stored, ok)
	}
	peer, ok := gate.Peer("pid-7")
	if !ok || peer.Clearances != 1 {
		t.Fatalf("Peer(pid-7) = %+v/%v, want one clearance", peer, ok)
	}
	if got := gate.Stats().Clearances; got != 1 {
		t.Fatalf("Stats().Clearances = %d, want 1", got)
	}
}

func TestSendAndRecvHandle(t *testing.T) {
	gate := newRightsGate(t, testRightsConfig())
	registerPeer(t, gate, "pid-7", 1000)
	grantPeer(t, gate, "pid-7")
	registerPeer(t, gate, "pid-8", 1000)
	registerSocket(t, gate, "sock-5", "pid-7")
	checkPeer(t, gate, "sock-5", "pid-7")
	handle := sendFD(t, gate, "sock-5", "pid-8", "fd-11")
	if handle.FDID != "fd-11" || handle.SockID != "sock-5" || handle.SenderPID != "pid-8" || handle.UID != 1000 {
		t.Fatalf("SendFD = %+v, want fd-11 from pid-8", handle)
	}
	if handle.Round != 0 || handle.ExpiresAt != 4 || handle.Revision != 6 {
		t.Fatalf("SendFD = %+v, want a handle expiring at round 4", handle)
	}
	if got := gate.InflightCount(); got != 1 {
		t.Fatalf("InflightCount() = %d, want 1", got)
	}
	if got := gate.Inflight("sock-5"); len(got) != 1 || got[0].FDID != "fd-11" {
		t.Fatalf("Inflight(sock-5) = %+v, want fd-11", got)
	}
	receipt := recvFD(t, gate, "sock-5", "fd-11")
	if receipt.FDID != "fd-11" || receipt.PID != "pid-7" || receipt.UID != 1000 {
		t.Fatalf("RecvFD = %+v, want fd-11 received by pid-7", receipt)
	}
	if receipt.SocketGeneration != 1 || receipt.PeerEpoch != 2 || receipt.Round != 0 || receipt.Revision != 7 {
		t.Fatalf("RecvFD = %+v, want the clearance generation and epoch at revision 7", receipt)
	}
	if got := gate.InflightCount(); got != 0 {
		t.Fatalf("InflightCount() = %d, want 0 after the receive", got)
	}
	if _, ok := gate.Clearance("sock-5", "pid-7"); ok {
		t.Fatal("Clearance(sock-5, pid-7) still reported a consumed clearance")
	}
	stats := gate.Stats()
	if stats.Sent != 1 || stats.Received != 1 || stats.Inflight != 0 || stats.Clearances != 0 {
		t.Fatalf("Stats() = %+v, want one send and one receive", stats)
	}
}

func TestSweepExpiresClearancesAndHandles(t *testing.T) {
	gate := newRightsGate(t, testRightsConfig())
	registerPeer(t, gate, "pid-7", 1000)
	grantPeer(t, gate, "pid-7")
	registerPeer(t, gate, "pid-8", 1000)
	registerSocket(t, gate, "sock-5", "pid-7")
	checkPeer(t, gate, "sock-5", "pid-7")
	sendFD(t, gate, "sock-5", "pid-8", "fd-11")
	if err := gate.AdvanceRound(4); err != nil {
		t.Fatalf("AdvanceRound(4): %v", err)
	}
	genBefore := gate.Generation()
	revBefore := gate.Revision()
	report, err := gate.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if report.Examined != 2 || report.Clearances != 1 || report.Handles != 1 || report.BudgetLeft != 2 {
		t.Fatalf("Sweep = %+v, want one clearance and one handle removed", report)
	}
	if report.Round != 4 || report.Generation != genBefore+1 || report.Revision != revBefore+1 {
		t.Fatalf("Sweep = %+v, want one generation and revision step from %d/%d", report, genBefore, revBefore)
	}
	if got := gate.InflightCount(); got != 0 {
		t.Fatalf("InflightCount() = %d, want 0", got)
	}
	if got := gate.Stats().Clearances; got != 0 {
		t.Fatalf("Stats().Clearances = %d, want 0", got)
	}
	checkPeer(t, gate, "sock-5", "pid-7")
	sendFD(t, gate, "sock-5", "pid-8", "fd-12")
	receipt := recvFD(t, gate, "sock-5", "fd-12")
	if receipt.FDID != "fd-12" || receipt.Round != 4 {
		t.Fatalf("RecvFD after the sweep = %+v, want fd-12 at round 4", receipt)
	}
}

func TestRegisterRejectsInvalid(t *testing.T) {
	gate := newRightsGate(t, testRightsConfig())
	if _, err := gate.RegisterPeer("", 1000); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterPeer with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	registerPeer(t, gate, "pid-7", 1000)
	registerSocket(t, gate, "sock-5", "pid-7")
	if _, err := gate.RegisterPeer("pid-7", 1000); !errors.Is(err, impl.ErrPeerExists) {
		t.Fatalf("duplicate RegisterPeer = %v, want ErrPeerExists", err)
	}
	if _, err := gate.RegisterSocket("sock-5", "pid-7"); !errors.Is(err, impl.ErrSocketExists) {
		t.Fatalf("duplicate RegisterSocket = %v, want ErrSocketExists", err)
	}
	if _, err := gate.RegisterSocket("sock-6", "pid-x"); !errors.Is(err, impl.ErrPeerUnknown) {
		t.Fatalf("RegisterSocket for an unknown owner = %v, want ErrPeerUnknown", err)
	}
	if _, err := gate.RegisterSocket("", "pid-7"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterSocket with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.CheckPeer("sock-x", "pid-7"); !errors.Is(err, impl.ErrSocketUnknown) {
		t.Fatalf("CheckPeer on an unknown socket = %v, want ErrSocketUnknown", err)
	}
	if _, err := gate.CheckPeer("sock-5", "pid-x"); !errors.Is(err, impl.ErrPeerUnknown) {
		t.Fatalf("CheckPeer for an unknown peer = %v, want ErrPeerUnknown", err)
	}
	registerPeer(t, gate, "pid-9", 1000)
	if _, err := gate.CheckPeer("sock-5", "pid-9"); !errors.Is(err, impl.ErrPeerRevoked) {
		t.Fatalf("CheckPeer for an unauthorized peer = %v, want ErrPeerRevoked", err)
	}
	if _, err := gate.GrantPeer("pid-x"); !errors.Is(err, impl.ErrPeerUnknown) {
		t.Fatalf("GrantPeer for an unknown peer = %v, want ErrPeerUnknown", err)
	}
	peer := grantPeer(t, gate, "pid-7")
	if !peer.Authorized || peer.Epoch != 2 {
		t.Fatalf("GrantPeer = %+v, want an active peer at epoch 2", peer)
	}
	if _, err := gate.GrantPeer("pid-7"); !errors.Is(err, impl.ErrPeerState) {
		t.Fatalf("duplicate GrantPeer = %v, want ErrPeerState", err)
	}
	if _, err := gate.RevokePeer("pid-x"); !errors.Is(err, impl.ErrPeerUnknown) {
		t.Fatalf("RevokePeer for an unknown peer = %v, want ErrPeerUnknown", err)
	}
	revoked, err := gate.RevokePeer("pid-7")
	if err != nil {
		t.Fatalf("RevokePeer: %v", err)
	}
	if revoked.Authorized || revoked.Epoch != 3 {
		t.Fatalf("RevokePeer = %+v, want an unauthorized peer at epoch 3", revoked)
	}
	if _, err := gate.RevokePeer("pid-7"); !errors.Is(err, impl.ErrPeerState) {
		t.Fatalf("repeated RevokePeer = %v, want ErrPeerState", err)
	}
	if got := gate.Stats().Rejected; got != 12 {
		t.Fatalf("Stats().Rejected = %d, want 12", got)
	}
	if got := gate.PeerCount(); got != 2 {
		t.Fatalf("PeerCount() = %d, want 2", got)
	}
	if got := gate.SocketCount(); got != 1 {
		t.Fatalf("SocketCount() = %d, want 1", got)
	}
	if got := gate.Stats().Revokes; got != 1 {
		t.Fatalf("Stats().Revokes = %d, want 1", got)
	}
}

func TestSendRejectsInvalid(t *testing.T) {
	cfg := testRightsConfig()
	cfg.MaxInflight = 2
	gate := newRightsGate(t, cfg)
	registerPeer(t, gate, "pid-7", 1000)
	grantPeer(t, gate, "pid-7")
	registerPeer(t, gate, "pid-8", 1000)
	registerSocket(t, gate, "sock-5", "pid-7")
	checkPeer(t, gate, "sock-5", "pid-7")
	if _, err := gate.SendFD("sock-x", "pid-8", "fd-1"); !errors.Is(err, impl.ErrSocketUnknown) {
		t.Fatalf("SendFD on an unknown socket = %v, want ErrSocketUnknown", err)
	}
	if _, err := gate.SendFD("sock-5", "pid-x", "fd-1"); !errors.Is(err, impl.ErrPeerUnknown) {
		t.Fatalf("SendFD from an unknown peer = %v, want ErrPeerUnknown", err)
	}
	if _, err := gate.SendFD("sock-5", "pid-8", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("SendFD with an empty handle = %v, want ErrInvalidArgument", err)
	}
	sendFD(t, gate, "sock-5", "pid-8", "fd-11")
	if _, err := gate.SendFD("sock-5", "pid-8", "fd-11"); !errors.Is(err, impl.ErrHandleExists) {
		t.Fatalf("duplicate SendFD = %v, want ErrHandleExists", err)
	}
	sendFD(t, gate, "sock-5", "pid-8", "fd-12")
	if _, err := gate.SendFD("sock-5", "pid-8", "fd-13"); !errors.Is(err, impl.ErrInflightLimit) {
		t.Fatalf("SendFD beyond the inflight ceiling = %v, want ErrInflightLimit", err)
	}
	if got := gate.Stats().Rejected; got != 5 {
		t.Fatalf("Stats().Rejected = %d, want 5", got)
	}
	if got := gate.InflightCount(); got != 2 {
		t.Fatalf("InflightCount() = %d, want 2", got)
	}
}

func TestRecvRejectsMissingClearanceAndHandle(t *testing.T) {
	gate := newRightsGate(t, testRightsConfig())
	registerPeer(t, gate, "pid-7", 1000)
	grantPeer(t, gate, "pid-7")
	registerPeer(t, gate, "pid-8", 1000)
	registerSocket(t, gate, "sock-5", "pid-7")
	sendFD(t, gate, "sock-5", "pid-8", "fd-11")
	if _, err := gate.RecvFD("sock-5", "fd-11"); !errors.Is(err, impl.ErrClearanceMissing) {
		t.Fatalf("RecvFD without a clearance = %v, want ErrClearanceMissing", err)
	}
	checkPeer(t, gate, "sock-5", "pid-7")
	if _, err := gate.RecvFD("sock-5", "fd-99"); !errors.Is(err, impl.ErrHandleUnknown) {
		t.Fatalf("RecvFD for an unknown handle = %v, want ErrHandleUnknown", err)
	}
	if err := gate.CloseSocket("sock-5"); err != nil {
		t.Fatalf("CloseSocket: %v", err)
	}
	if _, err := gate.RecvFD("sock-5", "fd-11"); !errors.Is(err, impl.ErrSocketClosed) {
		t.Fatalf("RecvFD on a closed socket = %v, want ErrSocketClosed", err)
	}
	if _, err := gate.RecvFD("sock-x", "fd-11"); !errors.Is(err, impl.ErrSocketUnknown) {
		t.Fatalf("RecvFD on an unknown socket = %v, want ErrSocketUnknown", err)
	}
	if got := gate.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
	if got := gate.InflightCount(); got != 0 {
		t.Fatalf("InflightCount() = %d, want 0 after the close", got)
	}
	socket, ok := gate.Socket("sock-5")
	if !ok || socket.State != impl.SocketClosed {
		t.Fatalf("Socket(sock-5) = %+v/%v, want a closed socket", socket, ok)
	}
}

func TestInflightAndPeerCapacity(t *testing.T) {
	cfg := testRightsConfig()
	cfg.MaxInflight = 2
	cfg.PeerCap = 2
	gate := newRightsGate(t, cfg)
	registerPeer(t, gate, "pid-1", 1000)
	registerPeer(t, gate, "pid-2", 1000)
	if _, err := gate.RegisterPeer("pid-3", 1000); !errors.Is(err, impl.ErrPeerLimit) {
		t.Fatalf("RegisterPeer beyond capacity = %v, want ErrPeerLimit", err)
	}
	grantPeer(t, gate, "pid-1")
	registerSocket(t, gate, "sock-1", "pid-1")
	checkPeer(t, gate, "sock-1", "pid-1")
	sendFD(t, gate, "sock-1", "pid-1", "fd-1")
	sendFD(t, gate, "sock-1", "pid-1", "fd-2")
	if _, err := gate.SendFD("sock-1", "pid-1", "fd-3"); !errors.Is(err, impl.ErrInflightLimit) {
		t.Fatalf("SendFD beyond capacity = %v, want ErrInflightLimit", err)
	}
	recvFD(t, gate, "sock-1", "fd-1")
	sendFD(t, gate, "sock-1", "pid-1", "fd-3")
	if got := gate.InflightCount(); got != 2 {
		t.Fatalf("InflightCount() = %d, want 2", got)
	}
	if got := gate.Stats().Rejected; got != 2 {
		t.Fatalf("Stats().Rejected = %d, want 2", got)
	}
}

func TestSweepStaysWithinBudget(t *testing.T) {
	cfg := testRightsConfig()
	cfg.MaxInflight = 8
	cfg.CredRounds = 2
	cfg.SweepBudget = 2
	gate := newRightsGate(t, cfg)
	registerPeer(t, gate, "pid-1", 1000)
	grantPeer(t, gate, "pid-1")
	for i := 1; i <= 3; i++ {
		registerSocket(t, gate, fmt.Sprintf("sock-%d", i), "pid-1")
		checkPeer(t, gate, fmt.Sprintf("sock-%d", i), "pid-1")
	}
	if err := gate.AdvanceRound(2); err != nil {
		t.Fatalf("AdvanceRound(2): %v", err)
	}
	genBefore := gate.Generation()
	revBefore := gate.Revision()
	first, err := gate.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if first.Examined != 2 || first.Clearances != 2 || first.Handles != 0 || first.BudgetLeft != 0 {
		t.Fatalf("Sweep = %+v, want two clearances removed", first)
	}
	if first.Round != 2 || first.Generation != genBefore+1 || first.Revision != revBefore+1 {
		t.Fatalf("Sweep = %+v, want one generation and revision step from %d/%d", first, genBefore, revBefore)
	}
	if got := gate.Stats().Clearances; got != 1 {
		t.Fatalf("Stats().Clearances = %d, want 1", got)
	}
	second, err := gate.Sweep()
	if err != nil {
		t.Fatalf("second Sweep: %v", err)
	}
	if second.Examined != 1 || second.Clearances != 1 || second.BudgetLeft != 1 {
		t.Fatalf("second Sweep = %+v, want the last clearance", second)
	}
	if got := gate.Stats().Clearances; got != 0 {
		t.Fatalf("Stats().Clearances = %d, want 0", got)
	}
	empty, err := gate.Sweep()
	if err != nil {
		t.Fatalf("empty Sweep: %v", err)
	}
	if empty.Examined != 0 || empty.Clearances != 0 || empty.Handles != 0 || empty.BudgetLeft != cfg.SweepBudget {
		t.Fatalf("empty Sweep = %+v, want no work and the full budget", empty)
	}
	if empty.Generation != genBefore+2 || empty.Revision != revBefore+2 {
		t.Fatalf("empty Sweep = %+v, want no generation or revision change", empty)
	}
}

func TestSnapshotRoundTripKeepsHandles(t *testing.T) {
	cfg := testRightsConfig()
	gate := newRightsGate(t, cfg)
	registerPeer(t, gate, "pid-7", 1000)
	grantPeer(t, gate, "pid-7")
	registerPeer(t, gate, "pid-8", 1000)
	registerSocket(t, gate, "sock-5", "pid-7")
	checkPeer(t, gate, "sock-5", "pid-7")
	sendFD(t, gate, "sock-5", "pid-8", "fd-11")
	if err := gate.AdvanceRound(1); err != nil {
		t.Fatalf("AdvanceRound(1): %v", err)
	}
	gen := gate.Generation()
	rev := gate.Revision()
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewRightsGate(impl.RightsConfig{MaxInflight: 1, CredRounds: 1, PeerCap: 1, SweepBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Round(); got != 1 {
		t.Fatalf("Round() after restore = %d, want 1", got)
	}
	if got := fresh.Generation(); got != gen {
		t.Fatalf("Generation() after restore = %d, want %d", got, gen)
	}
	if got := fresh.Revision(); got != rev {
		t.Fatalf("Revision() after restore = %d, want %d", got, rev)
	}
	if got := fresh.PeerCount(); got != 2 {
		t.Fatalf("PeerCount() after restore = %d, want 2", got)
	}
	if got := fresh.SocketCount(); got != 1 {
		t.Fatalf("SocketCount() after restore = %d, want 1", got)
	}
	if got := fresh.InflightCount(); got != 1 {
		t.Fatalf("InflightCount() after restore = %d, want 1", got)
	}
	socket, ok := fresh.Socket("sock-5")
	if !ok || socket.State != impl.SocketOpen || socket.Generation != 1 || socket.OwnerPID != "pid-7" {
		t.Fatalf("Socket(sock-5) after restore = %+v/%v, want the open socket", socket, ok)
	}
	clearance, ok := fresh.Clearance("sock-5", "pid-7")
	if !ok || clearance.SocketGeneration != 1 || clearance.PeerEpoch != 2 || clearance.ExpiresAt != 4 {
		t.Fatalf("Clearance(sock-5, pid-7) after restore = %+v/%v, want the restored clearance", clearance, ok)
	}
	handles := fresh.Handles()
	if len(handles) != 1 || handles[0].FDID != "fd-11" || handles[0].SenderPID != "pid-8" || handles[0].UID != 1000 {
		t.Fatalf("Handles() after restore = %+v, want fd-11 from pid-8", handles)
	}
	receipt := recvFD(t, fresh, "sock-5", "fd-11")
	if receipt.FDID != "fd-11" || receipt.PID != "pid-7" || receipt.Round != 1 {
		t.Fatalf("RecvFD after restore = %+v, want fd-11 at round 1", receipt)
	}
	checkPeer(t, fresh, "sock-5", "pid-7")
	sendFD(t, fresh, "sock-5", "pid-8", "fd-12")
	recvFD(t, fresh, "sock-5", "fd-12")
	stats := fresh.Stats()
	if stats.Received != 2 || stats.Sent != 2 || stats.Inflight != 0 {
		t.Fatalf("Stats() after restore = %+v, want two sends and two receives", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	gate := newRightsGate(t, testRightsConfig())
	registerPeer(t, gate, "pid-7", 1000)
	grantPeer(t, gate, "pid-7")
	registerSocket(t, gate, "sock-5", "pid-7")
	checkPeer(t, gate, "sock-5", "pid-7")
	gen := gate.Generation()
	rev := gate.Revision()
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-rights-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := gate.Generation(); got != gen {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, gen)
		}
		if got := gate.Revision(); got != rev {
			t.Fatalf("Revision() after rejected payload %d = %d, want %d", i, got, rev)
		}
		clearance, ok := gate.Clearance("sock-5", "pid-7")
		if !ok || clearance.PeerEpoch != 2 {
			t.Fatalf("Clearance(sock-5, pid-7) after rejected payload %d = %+v/%v, want the live clearance", i, clearance, ok)
		}
	}
	if err := gate.CloseSocket("sock-5"); err != nil {
		t.Fatalf("CloseSocket after rejected payloads: %v", err)
	}
}

func TestParallelPeersOnDistinctSockets(t *testing.T) {
	cfg := testRightsConfig()
	cfg.PeerCap = 8
	cfg.MaxInflight = 8
	gate := newRightsGate(t, cfg)
	for i := 0; i < 6; i++ {
		registerPeer(t, gate, fmt.Sprintf("pid-%d", i), 1000)
		grantPeer(t, gate, fmt.Sprintf("pid-%d", i))
		registerSocket(t, gate, fmt.Sprintf("sock-%d", i), fmt.Sprintf("pid-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			sockID := fmt.Sprintf("sock-%d", index)
			pid := fmt.Sprintf("pid-%d", index)
			fdID := fmt.Sprintf("fd-%d", index)
			if _, err := gate.CheckPeer(sockID, pid); err != nil {
				failures <- fmt.Errorf("CheckPeer(%s): %w", sockID, err)
				return
			}
			if _, err := gate.SendFD(sockID, pid, fdID); err != nil {
				failures <- fmt.Errorf("SendFD(%s): %w", sockID, err)
				return
			}
			if _, err := gate.RecvFD(sockID, fdID); err != nil {
				failures <- fmt.Errorf("RecvFD(%s): %w", sockID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel receive: %v", err)
	}
	if got := gate.InflightCount(); got != 0 {
		t.Fatalf("InflightCount() = %d, want 0", got)
	}
	stats := gate.Stats()
	if stats.Sent != 6 || stats.Received != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six sends and six receives", stats)
	}
	for i := 0; i < 6; i++ {
		clearance, ok := gate.Clearance(fmt.Sprintf("sock-%d", i), fmt.Sprintf("pid-%d", i))
		if ok {
			t.Fatalf("Clearance(sock-%d, pid-%d) = %+v, want it consumed", i, i, clearance)
		}
	}
}
