package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-macsec-an-rotation"
)

func testMACsecConfig() impl.MACsecConfig {
	return impl.MACsecConfig{
		MaxPeers:     8,
		WindowsPerAN: 3,
		ReorderDepth: 32,
		ExpireBudget: 4,
	}
}

func newMACsecChannel(t *testing.T, cfg impl.MACsecConfig) *impl.MACsecChannel {
	t.Helper()
	return impl.NewMACsecChannel(cfg)
}

func installSA(t *testing.T, channel *impl.MACsecChannel, sci string, an uint8, keyID string) impl.MACsecSA {
	t.Helper()
	sa, err := channel.InstallSA(sci, an, keyID)
	if err != nil {
		t.Fatalf("InstallSA(%s, %d, %s): %v", sci, an, keyID, err)
	}
	return sa
}

func rotateAN(t *testing.T, channel *impl.MACsecChannel, sci, keyID string) impl.MACsecRotation {
	t.Helper()
	report, err := channel.RotateAN(sci, keyID)
	if err != nil {
		t.Fatalf("RotateAN(%s, %s): %v", sci, keyID, err)
	}
	return report
}

func decryptFrame(t *testing.T, channel *impl.MACsecChannel, sci string, an uint8, seq uint64) impl.MACsecVerdict {
	t.Helper()
	verdict, err := channel.Decrypt(sci, an, seq)
	if err != nil {
		t.Fatalf("Decrypt(%s, %d, %d): %v", sci, an, seq, err)
	}
	return verdict
}

func beginMACsecRotation(t *testing.T, channel *impl.MACsecChannel, sci, keyID string) impl.MACsecTicket {
	t.Helper()
	ticket, err := channel.BeginRotation(sci, keyID)
	if err != nil {
		t.Fatalf("BeginRotation(%s, %s): %v", sci, keyID, err)
	}
	return ticket
}

func commitMACsecRotation(t *testing.T, channel *impl.MACsecChannel, ticketID string) impl.MACsecRotation {
	t.Helper()
	report, err := channel.CommitRotation(ticketID)
	if err != nil {
		t.Fatalf("CommitRotation(%s): %v", ticketID, err)
	}
	return report
}

func TestNewMACsecChannelStartsEmpty(t *testing.T) {
	cfg := testMACsecConfig()
	channel := impl.NewMACsecChannel(cfg)
	if got := channel.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := channel.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh channel", got)
	}
	if got := channel.PeerCount(); got != 0 {
		t.Fatalf("PeerCount() = %d, want no secure channels", got)
	}
	if got := channel.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want an empty table", got)
	}
	if _, ok := channel.Peer("sci-1"); ok {
		t.Fatal("Peer reported a channel that was never installed")
	}
	if got := channel.Peers(); len(got) != 0 {
		t.Fatalf("Peers() = %+v, want none", got)
	}
	if _, ok := channel.SA("sci-1", 1); ok {
		t.Fatal("SA reported an association that was never installed")
	}
	if got := channel.SAs("sci-1"); len(got) != 0 {
		t.Fatalf("SAs(sci-1) = %+v, want none", got)
	}
	if _, ok := channel.Window("sci-1", 1); ok {
		t.Fatal("Window reported a window that was never opened")
	}
	if _, ok := channel.CurrentAN("sci-1"); ok {
		t.Fatal("CurrentAN reported a channel that was never installed")
	}
	stats := channel.Stats()
	if stats.Peers != 0 || stats.SAs != 0 || stats.Live != 0 || stats.Decrypted != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty channel at generation 1", stats)
	}
	sa := installSA(t, channel, "sci-1", 1, "key-1")
	if sa.SCI != "sci-1" || sa.AN != 1 || sa.KeyID != "key-1" || sa.Epoch != 1 || sa.State != impl.MACsecLive || sa.Highest != 0 || sa.Seen != 0 {
		t.Fatalf("InstallSA = %+v, want a live association at epoch 1", sa)
	}
	peer, ok := channel.Peer("sci-1")
	if !ok || peer.CurrentAN != 1 || peer.ANs != 1 || peer.Retired != 0 {
		t.Fatalf("Peer(sci-1) = %+v/%v, want one live association", peer, ok)
	}
	if got := channel.Generation(); got != 2 {
		t.Fatalf("Generation() after the first install = %d, want 2", got)
	}
}

func TestConfigureAdoptsTighterBounds(t *testing.T) {
	channel := newMACsecChannel(t, testMACsecConfig())
	tight := impl.MACsecConfig{MaxPeers: 2, WindowsPerAN: 2, ReorderDepth: 8, ExpireBudget: 2}
	if err := channel.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := channel.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := channel.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	installSA(t, channel, "sci-1", 1, "key-1")
	verdict := decryptFrame(t, channel, "sci-1", 1, 5)
	if !verdict.Accepted || verdict.Reason != impl.FrameAccepted || verdict.SCI != "sci-1" || verdict.AN != 1 || verdict.Seq != 5 {
		t.Fatalf("Decrypt = %+v, want an acceptance of sequence 5", verdict)
	}
	window, ok := channel.Window("sci-1", 1)
	if !ok || window.Highest != 5 || window.Seen != 1 || window.Size != 8 {
		t.Fatalf("Window = %+v/%v, want highest 5 and one seen sequence", window, ok)
	}
	stats := channel.Stats()
	if stats.Peers != 1 || stats.SAs != 1 || stats.Live != 1 || stats.Decrypted != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one live association and one acceptance", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testMACsecConfig()
	channel := impl.NewMACsecChannel(cfg)
	cases := []struct {
		name string
		cfg  impl.MACsecConfig
	}{
		{"zero peers", impl.MACsecConfig{MaxPeers: 0, WindowsPerAN: 2, ReorderDepth: 8, ExpireBudget: 2}},
		{"negative peers", impl.MACsecConfig{MaxPeers: -2, WindowsPerAN: 2, ReorderDepth: 8, ExpireBudget: 2}},
		{"zero windows", impl.MACsecConfig{MaxPeers: 2, WindowsPerAN: 0, ReorderDepth: 8, ExpireBudget: 2}},
		{"zero depth", impl.MACsecConfig{MaxPeers: 2, WindowsPerAN: 2, ReorderDepth: 0, ExpireBudget: 2}},
		{"zero budget", impl.MACsecConfig{MaxPeers: 2, WindowsPerAN: 2, ReorderDepth: 8, ExpireBudget: 0}},
	}
	for _, testCase := range cases {
		if err := channel.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := channel.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := channel.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxPeers = 12
	if err := channel.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := channel.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := channel.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	installSA(t, channel, "sci-1", 1, "key-1")
	if got := channel.Generation(); got != 3 {
		t.Fatalf("Generation() after the first install = %d, want 3", got)
	}
}

func TestInstallAndDecryptInOrder(t *testing.T) {
	channel := newMACsecChannel(t, testMACsecConfig())
	installSA(t, channel, "sci-1", 1, "key-1")
	first := decryptFrame(t, channel, "sci-1", 1, 7)
	if !first.Accepted || first.Reason != impl.FrameAccepted {
		t.Fatalf("Decrypt(seq 7) = %+v, want an acceptance", first)
	}
	window, ok := channel.Window("sci-1", 1)
	if !ok || window.Highest != 7 || window.Seen != 1 || window.Base != 1 || window.Size != 32 {
		t.Fatalf("Window after the first frame = %+v/%v, want highest 7 and one seen", window, ok)
	}
	second := decryptFrame(t, channel, "sci-1", 1, 8)
	if !second.Accepted {
		t.Fatalf("Decrypt(seq 8) = %+v, want an acceptance", second)
	}
	window, ok = channel.Window("sci-1", 1)
	if !ok || window.Highest != 8 || window.Seen != 2 {
		t.Fatalf("Window after the second frame = %+v/%v, want highest 8 and two seen", window, ok)
	}
	if _, err := channel.Decrypt("sci-1", 1, 8); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("repeated Decrypt = %v, want ErrReplay", err)
	}
	stored, ok := channel.SA("sci-1", 1)
	if !ok || stored.Highest != 8 || stored.Seen != 2 || stored.State != impl.MACsecLive {
		t.Fatalf("SA(sci-1, 1) = %+v/%v, want the advanced live window", stored, ok)
	}
	stats := channel.Stats()
	if stats.Decrypted != 2 || stats.Replays != 1 || stats.Live != 1 || stats.SAs != 1 {
		t.Fatalf("Stats() = %+v, want two acceptances and one replay", stats)
	}
}

func TestRotateANInstallsNextAssociation(t *testing.T) {
	channel := newMACsecChannel(t, testMACsecConfig())
	installSA(t, channel, "sci-1", 1, "key-1")
	decryptFrame(t, channel, "sci-1", 1, 7)
	report := rotateAN(t, channel, "sci-1", "key-2")
	if report.SCI != "sci-1" || report.PreviousAN != 1 || report.CurrentAN != 2 {
		t.Fatalf("RotateAN = %+v, want association 1 replaced by 2", report)
	}
	if report.PreviousKey != "key-1" || report.CurrentKey != "key-2" || report.Retired != 1 || report.Generation != 3 {
		t.Fatalf("RotateAN = %+v, want key-1 retired under key-2 at generation 3", report)
	}
	old, ok := channel.SA("sci-1", 1)
	if !ok || old.State != impl.MACsecRetired {
		t.Fatalf("SA(sci-1, 1) = %+v/%v, want the retired association", old, ok)
	}
	fresh, ok := channel.SA("sci-1", 2)
	if !ok || fresh.State != impl.MACsecLive || fresh.Epoch != 2 || fresh.KeyID != "key-2" || fresh.Highest != 0 || fresh.Seen != 0 {
		t.Fatalf("SA(sci-1, 2) = %+v/%v, want a fresh live association at epoch 2", fresh, ok)
	}
	peer, ok := channel.Peer("sci-1")
	if !ok || peer.CurrentAN != 2 || peer.ANs != 2 || peer.Retired != 1 {
		t.Fatalf("Peer(sci-1) = %+v/%v, want the fresh association as current", peer, ok)
	}
	verdict := decryptFrame(t, channel, "sci-1", 2, 100)
	if !verdict.Accepted || verdict.AN != 2 {
		t.Fatalf("Decrypt on the fresh association = %+v, want an acceptance", verdict)
	}
	stats := channel.Stats()
	if stats.Rotations != 1 || stats.Decrypted != 2 || stats.Live != 1 || stats.Retired != 1 {
		t.Fatalf("Stats() = %+v, want one rotation and two acceptances", stats)
	}
}

func TestTwoPhaseRotationCommit(t *testing.T) {
	channel := newMACsecChannel(t, testMACsecConfig())
	installSA(t, channel, "sci-1", 1, "key-1")
	ticket := beginMACsecRotation(t, channel, "sci-1", "key-2")
	if ticket.TicketID == "" || ticket.SCI != "sci-1" || ticket.KeyID != "key-2" || ticket.BaseAN != 1 || ticket.BaseEpoch != 1 || ticket.Serial != 1 {
		t.Fatalf("BeginRotation = %+v, want a ticket against association 1 at epoch 1", ticket)
	}
	if got := channel.Generation(); got != 2 {
		t.Fatalf("Generation() after BeginRotation = %d, want 2", got)
	}
	report := commitMACsecRotation(t, channel, ticket.TicketID)
	if report.PreviousAN != 1 || report.CurrentAN != 2 || report.Generation != 3 {
		t.Fatalf("CommitRotation = %+v, want association 1 replaced by 2 at generation 3", report)
	}
	decryptFrame(t, channel, "sci-1", 2, 50)
	second := beginMACsecRotation(t, channel, "sci-1", "key-3")
	if second.BaseAN != 2 || second.BaseEpoch != 2 || second.Serial != 2 {
		t.Fatalf("second BeginRotation = %+v, want a ticket against association 2 at epoch 2", second)
	}
	if err := channel.AbortRotation(second.TicketID); err != nil {
		t.Fatalf("AbortRotation: %v", err)
	}
	associations := channel.SAs("sci-1")
	if len(associations) != 2 || associations[0].AN != 1 || associations[1].AN != 2 {
		t.Fatalf("SAs(sci-1) after the abort = %+v, want the committed associations only", associations)
	}
	stats := channel.Stats()
	if stats.Rotations != 1 || stats.Decrypted != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want one committed rotation", stats)
	}
}

func TestDecryptBatchAcrossChannels(t *testing.T) {
	channel := newMACsecChannel(t, testMACsecConfig())
	installSA(t, channel, "sci-1", 1, "key-1")
	installSA(t, channel, "sci-2", 1, "key-2")
	frames := []impl.MACsecFrame{
		{SCI: "sci-1", AN: 1, Seq: 5},
		{SCI: "sci-1", AN: 1, Seq: 6},
		{SCI: "sci-2", AN: 1, Seq: 9},
	}
	verdicts, err := channel.DecryptBatch(frames)
	if err != nil {
		t.Fatalf("DecryptBatch: %v", err)
	}
	if len(verdicts) != 3 {
		t.Fatalf("DecryptBatch returned %d verdicts, want 3", len(verdicts))
	}
	for index, verdict := range verdicts {
		if !verdict.Accepted || verdict.Reason != impl.FrameAccepted {
			t.Fatalf("DecryptBatch verdict %d = %+v, want an acceptance", index, verdict)
		}
	}
	if got := channel.SAs("sci-1"); len(got) != 1 || got[0].Highest != 6 || got[0].Seen != 2 {
		t.Fatalf("SAs(sci-1) = %+v, want the first channel advanced to 6", got)
	}
	if got := channel.SAs("sci-2"); len(got) != 1 || got[0].Highest != 9 || got[0].Seen != 1 {
		t.Fatalf("SAs(sci-2) = %+v, want the second channel advanced to 9", got)
	}
	stats := channel.Stats()
	if stats.Decrypted != 3 || stats.Peers != 2 || stats.SAs != 2 || stats.Live != 2 {
		t.Fatalf("Stats() = %+v, want three acceptances across two channels", stats)
	}
}

func TestInstallRejectsInvalidInput(t *testing.T) {
	channel := newMACsecChannel(t, testMACsecConfig())
	installSA(t, channel, "sci-1", 1, "key-1")
	if _, err := channel.InstallSA("", 1, "key-2"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("InstallSA with an empty channel = %v, want ErrInvalidArgument", err)
	}
	if _, err := channel.InstallSA("sci-2", 1, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("InstallSA with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := channel.InstallSA("sci-2", 4, "key-2"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("InstallSA with association number 4 = %v, want ErrInvalidArgument", err)
	}
	if _, err := channel.InstallSA("sci-1", 1, "key-2"); !errors.Is(err, impl.ErrANExists) {
		t.Fatalf("InstallSA over an installed number = %v, want ErrANExists", err)
	}
	if _, err := channel.InstallSA("sci-1", 2, "key-2"); !errors.Is(err, impl.ErrANActive) {
		t.Fatalf("InstallSA while another association is live = %v, want ErrANActive", err)
	}
	installSA(t, channel, "sci-2", 2, "key-2")
	if got := channel.PeerCount(); got != 2 {
		t.Fatalf("PeerCount() = %d, want 2", got)
	}
	if got := channel.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after two installs", got)
	}
	stats := channel.Stats()
	if stats.Peers != 2 || stats.SAs != 2 || stats.Live != 2 {
		t.Fatalf("Stats() = %+v, want two live associations", stats)
	}
}

func TestDecryptRejectsUnknownAndWindow(t *testing.T) {
	cfg := testMACsecConfig()
	cfg.ReorderDepth = 4
	channel := impl.NewMACsecChannel(cfg)
	installSA(t, channel, "sci-1", 1, "key-1")
	if _, err := channel.Decrypt("sci-9", 1, 10); !errors.Is(err, impl.ErrPeerUnknown) {
		t.Fatalf("Decrypt for an unknown channel = %v, want ErrPeerUnknown", err)
	}
	if _, err := channel.Decrypt("sci-1", 3, 10); !errors.Is(err, impl.ErrANUnknown) {
		t.Fatalf("Decrypt for an unknown association = %v, want ErrANUnknown", err)
	}
	if _, err := channel.Decrypt("sci-1", 1, 0); !errors.Is(err, impl.ErrSeqOutside) {
		t.Fatalf("Decrypt of sequence zero = %v, want ErrSeqOutside", err)
	}
	for seq := uint64(10); seq <= 15; seq++ {
		if verdict := decryptFrame(t, channel, "sci-1", 1, seq); !verdict.Accepted {
			t.Fatalf("Decrypt(%d) = %+v, want an acceptance", seq, verdict)
		}
	}
	window, ok := channel.Window("sci-1", 1)
	if !ok || window.Highest != 15 || window.Base != 12 || window.Seen != 4 || window.Size != 4 {
		t.Fatalf("Window = %+v/%v, want base 12, highest 15 and four seen", window, ok)
	}
	if _, err := channel.Decrypt("sci-1", 1, 11); !errors.Is(err, impl.ErrSeqOutside) {
		t.Fatalf("Decrypt behind the window = %v, want ErrSeqOutside", err)
	}
	if _, err := channel.Decrypt("sci-1", 1, 15); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("Decrypt of a seen sequence = %v, want ErrReplay", err)
	}
	next := decryptFrame(t, channel, "sci-1", 1, 16)
	if !next.Accepted {
		t.Fatalf("Decrypt of the next sequence = %+v, want an acceptance", next)
	}
	window, ok = channel.Window("sci-1", 1)
	if !ok || window.Highest != 16 || window.Base != 13 || window.Seen != 4 {
		t.Fatalf("Window after the next sequence = %+v/%v, want base 13 and highest 16", window, ok)
	}
	stats := channel.Stats()
	if stats.Decrypted != 7 || stats.Replays != 1 || stats.Outside != 2 || stats.Unknown != 2 {
		t.Fatalf("Stats() = %+v, want seven acceptances and the rejection counts", stats)
	}
}

func TestRotationAndPurgeRejectInvalidInput(t *testing.T) {
	channel := newMACsecChannel(t, testMACsecConfig())
	installSA(t, channel, "sci-1", 1, "key-1")
	installSA(t, channel, "sci-2", 1, "key-2")
	if _, err := channel.RotateAN("sci-9", "key-3"); !errors.Is(err, impl.ErrPeerUnknown) {
		t.Fatalf("RotateAN for an unknown channel = %v, want ErrPeerUnknown", err)
	}
	if _, err := channel.RotateAN("sci-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RotateAN with an empty key = %v, want ErrInvalidArgument", err)
	}
	if _, err := channel.PurgeAN("sci-1", 1); !errors.Is(err, impl.ErrANActive) {
		t.Fatalf("PurgeAN on a live association = %v, want ErrANActive", err)
	}
	if _, err := channel.PurgeAN("sci-1", 3); !errors.Is(err, impl.ErrANUnknown) {
		t.Fatalf("PurgeAN on an unknown association = %v, want ErrANUnknown", err)
	}
	if _, err := channel.BeginRotation("sci-9", "key-3"); !errors.Is(err, impl.ErrPeerUnknown) {
		t.Fatalf("BeginRotation for an unknown channel = %v, want ErrPeerUnknown", err)
	}
	if _, err := channel.CommitRotation(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("CommitRotation with an empty ticket = %v, want ErrInvalidArgument", err)
	}
	if _, err := channel.CommitRotation("ticket-x"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitRotation for an unknown ticket = %v, want ErrTicketUnknown", err)
	}
	if err := channel.AbortRotation("ticket-x"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("AbortRotation for an unknown ticket = %v, want ErrTicketUnknown", err)
	}
	if _, err := channel.ForgetPeer("sci-9"); !errors.Is(err, impl.ErrPeerUnknown) {
		t.Fatalf("ForgetPeer for an unknown channel = %v, want ErrPeerUnknown", err)
	}
	rotateAN(t, channel, "sci-1", "key-3")
	removed, err := channel.PurgeAN("sci-1", 1)
	if err != nil || !removed {
		t.Fatalf("PurgeAN on a retired association = %v/%v, want a removal", removed, err)
	}
	associations := channel.SAs("sci-1")
	if len(associations) != 1 || associations[0].AN != 2 || associations[0].State != impl.MACsecLive {
		t.Fatalf("SAs(sci-1) = %+v, want the live second association only", associations)
	}
	stats := channel.Stats()
	if stats.SAs != 2 || stats.Live != 2 || stats.Retired != 0 || stats.Rotations != 1 {
		t.Fatalf("Stats() = %+v, want two live associations after the purge", stats)
	}
}

func TestPeerCapacityRejectsExtraChannel(t *testing.T) {
	cfg := testMACsecConfig()
	cfg.MaxPeers = 2
	channel := impl.NewMACsecChannel(cfg)
	installSA(t, channel, "sci-1", 1, "key-1")
	installSA(t, channel, "sci-2", 1, "key-2")
	if _, err := channel.InstallSA("sci-3", 1, "key-3"); !errors.Is(err, impl.ErrPeerLimit) {
		t.Fatalf("InstallSA beyond the peer capacity = %v, want ErrPeerLimit", err)
	}
	if got := channel.PeerCount(); got != 2 {
		t.Fatalf("PeerCount() after the rejected install = %d, want 2", got)
	}
	verdict := decryptFrame(t, channel, "sci-1", 1, 5)
	if !verdict.Accepted {
		t.Fatalf("Decrypt after the rejected install = %+v, want an acceptance", verdict)
	}
	stats := channel.Stats()
	if stats.Peers != 2 || stats.SAs != 2 || stats.Live != 2 || stats.Decrypted != 1 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want the two accepted channels", stats)
	}
}

func TestExpireANStaysWithinBudgetAndRetention(t *testing.T) {
	cfg := impl.MACsecConfig{MaxPeers: 4, WindowsPerAN: 1, ReorderDepth: 8, ExpireBudget: 2}
	channel := impl.NewMACsecChannel(cfg)
	installSA(t, channel, "sci-1", 1, "key-1")
	rotateAN(t, channel, "sci-1", "key-2")
	rotateAN(t, channel, "sci-1", "key-3")
	decryptFrame(t, channel, "sci-1", 3, 1)
	report, err := channel.ExpireAN()
	if err != nil {
		t.Fatalf("ExpireAN: %v", err)
	}
	if report.Examined != 1 || report.Expired != 1 || report.BudgetLeft != 1 || report.Generation != 5 {
		t.Fatalf("ExpireAN = %+v, want the oldest retired association expired at generation 5", report)
	}
	if _, ok := channel.SA("sci-1", 1); ok {
		t.Fatal("SA(sci-1, 1) after the expiry succeeded, want the oldest association removed")
	}
	if _, ok := channel.SA("sci-1", 2); !ok {
		t.Fatal("SA(sci-1, 2) after the expiry failed, want the retained retired association")
	}
	empty, err := channel.ExpireAN()
	if err != nil {
		t.Fatalf("empty ExpireAN: %v", err)
	}
	if empty.Examined != 0 || empty.Expired != 0 || empty.BudgetLeft != 2 || empty.Generation != 5 {
		t.Fatalf("empty ExpireAN = %+v, want no change at generation 5", empty)
	}
	peer, ok := channel.Peer("sci-1")
	if !ok || peer.ANs != 2 || peer.Retired != 1 || peer.CurrentAN != 3 {
		t.Fatalf("Peer(sci-1) = %+v/%v, want the live third association and one retired", peer, ok)
	}
	stats := channel.Stats()
	if stats.SAs != 2 || stats.Live != 1 || stats.Retired != 1 || stats.Rotations != 2 || stats.Expiries != 1 {
		t.Fatalf("Stats() = %+v, want two rotations and one expiry", stats)
	}
}

func TestSnapshotRoundTripKeepsAssociationState(t *testing.T) {
	cfg := testMACsecConfig()
	channel := impl.NewMACsecChannel(cfg)
	installSA(t, channel, "sci-1", 1, "key-1")
	decryptFrame(t, channel, "sci-1", 1, 7)
	rotateAN(t, channel, "sci-1", "key-2")
	decryptFrame(t, channel, "sci-1", 2, 50)
	data, err := channel.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewMACsecChannel(impl.MACsecConfig{MaxPeers: 1, WindowsPerAN: 1, ReorderDepth: 4, ExpireBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 3 {
		t.Fatalf("Generation() after restore = %d, want 3", got)
	}
	peer, ok := fresh.Peer("sci-1")
	if !ok || peer.CurrentAN != 2 || peer.ANs != 2 || peer.Retired != 1 || peer.Decrypted != 2 {
		t.Fatalf("Peer(sci-1) after restore = %+v/%v, want the rotated channel", peer, ok)
	}
	window, ok := fresh.Window("sci-1", 2)
	if !ok || window.Highest != 50 || window.Seen != 1 {
		t.Fatalf("Window(sci-1, 2) after restore = %+v/%v, want the restored window", window, ok)
	}
	verdict := decryptFrame(t, fresh, "sci-1", 2, 51)
	if !verdict.Accepted || verdict.AN != 2 {
		t.Fatalf("Decrypt after restore = %+v, want an acceptance on the second association", verdict)
	}
	report := rotateAN(t, fresh, "sci-1", "key-3")
	if report.CurrentAN != 3 || report.Generation != 4 {
		t.Fatalf("RotateAN after restore = %+v, want association 3 at generation 4", report)
	}
	stats := fresh.Stats()
	if stats.Peers != 1 || stats.SAs != 3 || stats.Live != 1 || stats.Retired != 2 || stats.Decrypted != 3 || stats.Rotations != 2 {
		t.Fatalf("Stats() after restore = %+v, want three acceptances and two rotations", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	channel := newMACsecChannel(t, testMACsecConfig())
	installSA(t, channel, "sci-1", 1, "key-1")
	decryptFrame(t, channel, "sci-1", 1, 7)
	good, err := channel.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-macsec-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for index, payload := range payloads {
		if err := channel.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", index, len(payload), err)
		}
		peer, ok := channel.Peer("sci-1")
		if !ok || peer.CurrentAN != 1 || peer.Decrypted != 1 {
			t.Fatalf("Peer(sci-1) after rejected payload %d = %+v/%v, want the live channel", index, peer, ok)
		}
		window, ok := channel.Window("sci-1", 1)
		if !ok || window.Highest != 7 || window.Seen != 1 {
			t.Fatalf("Window(sci-1) after rejected payload %d = %+v/%v, want the live window", index, window, ok)
		}
		if got := channel.Generation(); got != 2 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 2", index, got)
		}
	}
	next := decryptFrame(t, channel, "sci-1", 1, 8)
	if !next.Accepted {
		t.Fatalf("Decrypt after the rejected payloads = %+v, want an acceptance", next)
	}
	stats := channel.Stats()
	if stats.Decrypted != 2 || stats.Peers != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() after the rejected payloads = %+v, want the live state untouched", stats)
	}
}

func TestParallelChannelsInstallAndDecrypt(t *testing.T) {
	cfg := testMACsecConfig()
	cfg.MaxPeers = 16
	channel := impl.NewMACsecChannel(cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for index := 0; index < 6; index++ {
		wg.Add(1)
		go func(position int) {
			defer wg.Done()
			sci := fmt.Sprintf("sci-%d", position)
			if _, err := channel.InstallSA(sci, 1, fmt.Sprintf("key-%d", position)); err != nil {
				failures <- fmt.Errorf("InstallSA(%s): %w", sci, err)
				return
			}
			verdict, err := channel.Decrypt(sci, 1, uint64(20+position))
			if err != nil {
				failures <- fmt.Errorf("Decrypt(%s): %w", sci, err)
				return
			}
			if !verdict.Accepted {
				failures <- fmt.Errorf("Decrypt(%s) = %+v, want an acceptance", sci, verdict)
			}
		}(index)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel channel: %v", err)
	}
	if got := channel.PeerCount(); got != 6 {
		t.Fatalf("PeerCount() = %d, want six independent channels", got)
	}
	for index := 0; index < 6; index++ {
		sci := fmt.Sprintf("sci-%d", index)
		peer, ok := channel.Peer(sci)
		if !ok || peer.CurrentAN != 1 || peer.ANs != 1 || peer.Decrypted != 1 || peer.Rejected != 0 {
			t.Fatalf("Peer(%s) = %+v/%v, want one accepted frame", sci, peer, ok)
		}
	}
	stats := channel.Stats()
	if stats.Peers != 6 || stats.SAs != 6 || stats.Live != 6 || stats.Decrypted != 6 || stats.Generation != 7 {
		t.Fatalf("Stats() = %+v, want six independent channels and frames", stats)
	}
}
