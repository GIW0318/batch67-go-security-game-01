package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-ipsec-sa-rekey"
)

func testIPsecConfig() impl.IPsecConfig {
	return impl.IPsecConfig{MaxSAs: 8, WindowSize: 64, LifetimeRounds: 8}
}

func newIPsecDomain(t *testing.T) *impl.IPsecDomain {
	t.Helper()
	return impl.NewIPsecDomain(testIPsecConfig())
}

func addSA(t *testing.T, domain *impl.IPsecDomain, spi, proto string, seqBase uint64) impl.SecurityAssociation {
	t.Helper()
	sa, err := domain.AddSA(spi, proto, seqBase)
	if err != nil {
		t.Fatalf("AddSA(%s, %s, %d): %v", spi, proto, seqBase, err)
	}
	return sa
}

func acceptPacket(t *testing.T, domain *impl.IPsecDomain, spi string, seq, epoch uint64) impl.PacketVerdict {
	t.Helper()
	verdict, err := domain.Accept(spi, seq, epoch)
	if err != nil {
		t.Fatalf("Accept(%s, %d, %d): %v", spi, seq, epoch, err)
	}
	return verdict
}

func TestNewIPsecDomainStartsEmpty(t *testing.T) {
	cfg := testIPsecConfig()
	domain := impl.NewIPsecDomain(cfg)
	if got := domain.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := domain.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh domain", got)
	}
	if got := domain.SACount(); got != 0 {
		t.Fatalf("SACount() = %d, want no associations", got)
	}
	if got := domain.LiveCount(); got != 0 {
		t.Fatalf("LiveCount() = %d, want no live associations", got)
	}
	if got := domain.SAs(); len(got) != 0 {
		t.Fatalf("SAs() = %+v, want none", got)
	}
	if _, ok := domain.SA("spi-100"); ok {
		t.Fatal("SA reported an association that was never installed")
	}
	if _, ok := domain.Window("spi-100"); ok {
		t.Fatal("Window reported a window that was never opened")
	}
	if _, ok := domain.Policy("spi-100"); ok {
		t.Fatal("Policy reported a binding that was never made")
	}
	if got := domain.Policies(); len(got) != 0 {
		t.Fatalf("Policies() = %+v, want none", got)
	}
	stats := domain.Stats()
	if stats.SAs != 0 || stats.Live != 0 || stats.Accepted != 0 || stats.Rekeys != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty domain at generation 1", stats)
	}
	sa := addSA(t, domain, "spi-100", "esp", 5)
	if sa.SPI != "spi-100" || sa.Proto != "esp" || sa.Epoch != 1 || sa.SeqBase != 5 || sa.State != impl.SAStateLive || sa.Lifetime != 0 {
		t.Fatalf("AddSA = %+v, want a live association at epoch 1 and base 5", sa)
	}
}

func TestConfigureAdoptsNewBounds(t *testing.T) {
	domain := newIPsecDomain(t)
	wider := testIPsecConfig()
	wider.MaxSAs = 16
	wider.WindowSize = 128
	wider.LifetimeRounds = 12
	if err := domain.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := domain.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := domain.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	sa := addSA(t, domain, "spi-100", "esp", 1)
	if sa.Epoch != 1 || sa.State != impl.SAStateLive {
		t.Fatalf("AddSA after configuration = %+v, want a live association at epoch 1", sa)
	}
	stats := domain.Stats()
	if stats.Generation != 2 || stats.SAs != 1 || stats.Live != 1 {
		t.Fatalf("Stats() = %+v, want generation 2 and one live association", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testIPsecConfig()
	domain := impl.NewIPsecDomain(cfg)
	cases := []struct {
		name string
		cfg  impl.IPsecConfig
	}{
		{"zero association cap", impl.IPsecConfig{MaxSAs: 0, WindowSize: 8, LifetimeRounds: 4}},
		{"negative association cap", impl.IPsecConfig{MaxSAs: -2, WindowSize: 8, LifetimeRounds: 4}},
		{"zero window", impl.IPsecConfig{MaxSAs: 4, WindowSize: 0, LifetimeRounds: 4}},
		{"zero lifetime", impl.IPsecConfig{MaxSAs: 4, WindowSize: 8, LifetimeRounds: 0}},
	}
	for _, testCase := range cases {
		if err := domain.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := domain.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := domain.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestAddAndAcceptInOrder(t *testing.T) {
	domain := newIPsecDomain(t)
	sa := addSA(t, domain, "spi-100", "esp", 1)
	if sa.SeqBase != 1 || sa.Epoch != 1 {
		t.Fatalf("AddSA = %+v, want base 1 at epoch 1", sa)
	}
	first := acceptPacket(t, domain, "spi-100", 5, 1)
	if !first.Accepted || first.Reason != impl.PacketAccepted || first.SPI != "spi-100" || first.Seq != 5 {
		t.Fatalf("Accept = %+v, want an acceptance of sequence 5", first)
	}
	if _, err := domain.Accept("spi-100", 5, 1); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("repeated Accept = %v, want ErrReplay", err)
	}
	second := acceptPacket(t, domain, "spi-100", 6, 1)
	if !second.Accepted {
		t.Fatalf("Accept of sequence 6 = %+v, want an acceptance", second)
	}
	window, ok := domain.Window("spi-100")
	if !ok || window.Base != 1 || window.Highest != 6 || window.Seen != 2 || window.Epoch != 1 {
		t.Fatalf("Window = %+v/%v, want base 1, highest 6 and two seen sequences", window, ok)
	}
	stored, ok := domain.SA("spi-100")
	if !ok || stored.Lifetime != 2 || stored.State != impl.SAStateLive {
		t.Fatalf("SA = %+v/%v, want two served rounds on a live association", stored, ok)
	}
	stats := domain.Stats()
	if stats.Accepted != 2 || stats.Replay != 1 || stats.Live != 1 || stats.SAs != 1 {
		t.Fatalf("Stats() = %+v, want two acceptances and one replay", stats)
	}
}

func TestRekeyStartsFreshAssociation(t *testing.T) {
	domain := newIPsecDomain(t)
	addSA(t, domain, "spi-100", "esp", 1)
	acceptPacket(t, domain, "spi-100", 5, 1)
	report, err := domain.Rekey("spi-100", "spi-200", 1, 100)
	if err != nil {
		t.Fatalf("Rekey: %v", err)
	}
	if report.PreviousSPI != "spi-100" || report.CurrentSPI != "spi-200" {
		t.Fatalf("Rekey = %+v, want spi-100 replaced by spi-200", report)
	}
	if report.PreviousEpoch != 1 || report.CurrentEpoch != 2 || report.SeqBase != 100 || report.Generation != 2 {
		t.Fatalf("Rekey = %+v, want epoch 1 to 2 at base 100 and generation 2", report)
	}
	fresh, ok := domain.SA("spi-200")
	if !ok || fresh.State != impl.SAStateLive || fresh.Epoch != 2 || fresh.SeqBase != 100 || fresh.Proto != "esp" {
		t.Fatalf("SA(spi-200) = %+v/%v, want the fresh association at epoch 2", fresh, ok)
	}
	first := acceptPacket(t, domain, "spi-200", 100, 2)
	if !first.Accepted || first.Epoch != 2 {
		t.Fatalf("Accept on the fresh association = %+v, want an acceptance at epoch 2", first)
	}
	second := acceptPacket(t, domain, "spi-200", 101, 2)
	if !second.Accepted {
		t.Fatalf("Accept of the next sequence = %+v, want an acceptance", second)
	}
	window, ok := domain.Window("spi-200")
	if !ok || window.Base != 100 || window.Highest != 101 || window.Seen != 2 {
		t.Fatalf("Window(spi-200) = %+v/%v, want base 100 and highest 101", window, ok)
	}
	if got := domain.SACount(); got != 2 {
		t.Fatalf("SACount() = %d, want the previous and the fresh association", got)
	}
	stats := domain.Stats()
	if stats.Rekeys != 1 || stats.Accepted != 3 || stats.SAs != 2 {
		t.Fatalf("Stats() = %+v, want one rekey and three acceptances", stats)
	}
}

func TestPolicyBindingAndCheck(t *testing.T) {
	domain := newIPsecDomain(t)
	addSA(t, domain, "spi-100", "esp", 1)
	if err := domain.BindPolicy("spi-100", "10.0.0.0/8", "allow"); err != nil {
		t.Fatalf("BindPolicy: %v", err)
	}
	binding, ok := domain.Policy("spi-100")
	if !ok || binding.Selector != "10.0.0.0/8" || binding.Action != "allow" {
		t.Fatalf("Policy = %+v/%v, want the allow binding for 10.0.0.0/8", binding, ok)
	}
	matched, err := domain.CheckPolicy("spi-100", "10.0.0.0/8")
	if err != nil || !matched {
		t.Fatalf("CheckPolicy(exact) = %v/%v, want a match", matched, err)
	}
	if _, err := domain.CheckPolicy("spi-100", "192.0.2.0/24"); !errors.Is(err, impl.ErrPolicyMismatch) {
		t.Fatalf("CheckPolicy(foreign selector) = %v, want ErrPolicyMismatch", err)
	}
	if err := domain.BindPolicy("spi-100", "192.0.2.0/24", "deny"); !errors.Is(err, impl.ErrPolicyMismatch) {
		t.Fatalf("BindPolicy(second selector) = %v, want ErrPolicyMismatch", err)
	}
	if err := domain.BindPolicy("spi-100", "", "allow"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BindPolicy(empty selector) = %v, want ErrInvalidArgument", err)
	}
	if err := domain.BindPolicy("spi-999", "10.0.0.0/8", "allow"); !errors.Is(err, impl.ErrSAUnknown) {
		t.Fatalf("BindPolicy(unknown association) = %v, want ErrSAUnknown", err)
	}
	policies := domain.Policies()
	if len(policies) != 1 || policies[0].Selector != "10.0.0.0/8" {
		t.Fatalf("Policies() = %+v, want the single allow binding", policies)
	}
}

func TestAcceptBatchAndWindow(t *testing.T) {
	domain := newIPsecDomain(t)
	addSA(t, domain, "spi-100", "esp", 1)
	addSA(t, domain, "spi-200", "ah", 10)
	queries := []impl.PacketQuery{
		{SPI: "spi-100", Seq: 5, Epoch: 1},
		{SPI: "spi-100", Seq: 6, Epoch: 1},
		{SPI: "spi-200", Seq: 10, Epoch: 1},
	}
	verdicts, err := domain.AcceptBatch(queries)
	if err != nil {
		t.Fatalf("AcceptBatch: %v", err)
	}
	if len(verdicts) != 3 {
		t.Fatalf("AcceptBatch returned %d verdicts, want 3", len(verdicts))
	}
	for i, verdict := range verdicts {
		if !verdict.Accepted || verdict.Epoch != 1 {
			t.Fatalf("AcceptBatch verdict %d = %+v, want an acceptance at epoch 1", i, verdict)
		}
	}
	first, ok := domain.Window("spi-100")
	if !ok || first.Highest != 6 || first.Seen != 2 {
		t.Fatalf("Window(spi-100) = %+v/%v, want highest 6 and two seen sequences", first, ok)
	}
	second, ok := domain.Window("spi-200")
	if !ok || second.Highest != 10 || second.Seen != 1 {
		t.Fatalf("Window(spi-200) = %+v/%v, want highest 10 and one seen sequence", second, ok)
	}
	stats := domain.Stats()
	if stats.Accepted != 3 || stats.Live != 2 || stats.SAs != 2 {
		t.Fatalf("Stats() = %+v, want three acceptances across two live associations", stats)
	}
}

func TestAddSARejectsInvalidInput(t *testing.T) {
	domain := newIPsecDomain(t)
	addSA(t, domain, "spi-100", "esp", 1)
	cases := []struct {
		name   string
		spi    string
		proto  string
		base   uint64
		expect error
	}{
		{"empty spi", "", "esp", 1, impl.ErrInvalidArgument},
		{"empty proto", "spi-101", "", 1, impl.ErrInvalidArgument},
		{"unsupported proto", "spi-102", "gre", 1, impl.ErrInvalidArgument},
		{"zero base", "spi-103", "esp", 0, impl.ErrInvalidArgument},
		{"duplicate spi", "spi-100", "ah", 1, impl.ErrSAExists},
	}
	for _, testCase := range cases {
		if _, err := domain.AddSA(testCase.spi, testCase.proto, testCase.base); !errors.Is(err, testCase.expect) {
			t.Fatalf("AddSA(%s) = %v, want %v", testCase.name, err, testCase.expect)
		}
	}
	if got := domain.SACount(); got != 1 {
		t.Fatalf("SACount() = %d, want the single accepted association", got)
	}
	stored, ok := domain.SA("spi-100")
	if !ok || stored.Proto != "esp" || stored.SeqBase != 1 {
		t.Fatalf("SA(spi-100) = %+v/%v, want the untouched association", stored, ok)
	}
}

func TestAcceptRejectsUnknownEpochAndWindow(t *testing.T) {
	cfg := testIPsecConfig()
	cfg.WindowSize = 4
	domain := impl.NewIPsecDomain(cfg)
	addSA(t, domain, "spi-100", "esp", 10)
	if _, err := domain.Accept("spi-999", 10, 1); !errors.Is(err, impl.ErrSAUnknown) {
		t.Fatalf("Accept(unknown association) = %v, want ErrSAUnknown", err)
	}
	if _, err := domain.Accept("spi-100", 10, 9); !errors.Is(err, impl.ErrEpochMismatch) {
		t.Fatalf("Accept(foreign epoch) = %v, want ErrEpochMismatch", err)
	}
	if _, err := domain.Accept("spi-100", 0, 1); !errors.Is(err, impl.ErrSeqOutOfWindow) {
		t.Fatalf("Accept(zero sequence) = %v, want ErrSeqOutOfWindow", err)
	}
	if _, err := domain.Accept("spi-100", 9, 1); !errors.Is(err, impl.ErrSeqOutOfWindow) {
		t.Fatalf("Accept(below base) = %v, want ErrSeqOutOfWindow", err)
	}
	for seq := uint64(10); seq <= 15; seq++ {
		if verdict := acceptPacket(t, domain, "spi-100", seq, 1); !verdict.Accepted {
			t.Fatalf("Accept(%d) = %+v, want an acceptance", seq, verdict)
		}
	}
	if _, err := domain.Accept("spi-100", 11, 1); !errors.Is(err, impl.ErrSeqOutOfWindow) {
		t.Fatalf("Accept(sequence behind the window) = %v, want ErrSeqOutOfWindow", err)
	}
	if _, err := domain.Accept("spi-100", 15, 1); !errors.Is(err, impl.ErrReplay) {
		t.Fatalf("Accept(replayed sequence) = %v, want ErrReplay", err)
	}
	stats := domain.Stats()
	if stats.Accepted != 6 || stats.Unknown != 1 || stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want six acceptances and six rejections", stats)
	}
}

func TestRekeyRejectsInvalidInput(t *testing.T) {
	domain := newIPsecDomain(t)
	addSA(t, domain, "spi-100", "esp", 1)
	addSA(t, domain, "spi-300", "esp", 1)
	if _, err := domain.Rekey("spi-999", "spi-200", 1, 10); !errors.Is(err, impl.ErrSAUnknown) {
		t.Fatalf("Rekey(unknown association) = %v, want ErrSAUnknown", err)
	}
	if _, err := domain.Rekey("spi-100", "spi-200", 9, 10); !errors.Is(err, impl.ErrEpochMismatch) {
		t.Fatalf("Rekey(foreign epoch) = %v, want ErrEpochMismatch", err)
	}
	if _, err := domain.Rekey("spi-100", "spi-300", 1, 10); !errors.Is(err, impl.ErrSAExists) {
		t.Fatalf("Rekey onto an existing association = %v, want ErrSAExists", err)
	}
	if _, err := domain.Rekey("spi-100", "", 1, 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Rekey with an empty association = %v, want ErrInvalidArgument", err)
	}
	if _, err := domain.Rekey("spi-100", "spi-200", 1, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Rekey with a zero base = %v, want ErrInvalidArgument", err)
	}
	stored, ok := domain.SA("spi-100")
	if !ok || stored.State != impl.SAStateLive || stored.Epoch != 1 {
		t.Fatalf("SA(spi-100) = %+v/%v, want the association still live at epoch 1", stored, ok)
	}
	if got := domain.LiveCount(); got != 2 {
		t.Fatalf("LiveCount() = %d, want two live associations", got)
	}
	if got := domain.Stats().Rekeys; got != 0 {
		t.Fatalf("Stats().Rekeys = %d, want no accepted rekey", got)
	}
}

func TestSACapacityRejectsOverflow(t *testing.T) {
	cfg := testIPsecConfig()
	cfg.MaxSAs = 3
	domain := impl.NewIPsecDomain(cfg)
	for i := 0; i < 3; i++ {
		addSA(t, domain, fmt.Sprintf("spi-%d", 100+i), "esp", 1)
	}
	if got := domain.SACount(); got != 3 {
		t.Fatalf("SACount() = %d, want 3", got)
	}
	if _, err := domain.AddSA("spi-200", "esp", 1); !errors.Is(err, impl.ErrSALimit) {
		t.Fatalf("AddSA beyond the capacity = %v, want ErrSALimit", err)
	}
	if got := domain.SACount(); got != 3 {
		t.Fatalf("SACount() after the rejected add = %d, want 3", got)
	}
	if _, err := domain.Accept("spi-100", 1, 1); err != nil {
		t.Fatalf("Accept after the rejected add: %v", err)
	}
	stats := domain.Stats()
	if stats.SAs != 3 || stats.Live != 3 || stats.Accepted != 1 {
		t.Fatalf("Stats() = %+v, want three live associations", stats)
	}
}

func TestSweepStaysWithinBudget(t *testing.T) {
	cfg := testIPsecConfig()
	cfg.MaxSAs = 8
	cfg.LifetimeRounds = 2
	domain := impl.NewIPsecDomain(cfg)
	spis := []string{"spi-100", "spi-101", "spi-102", "spi-103"}
	for _, spi := range spis {
		addSA(t, domain, spi, "esp", 1)
		for seq := uint64(1); seq <= 2; seq++ {
			acceptPacket(t, domain, spi, seq, 1)
		}
		if _, err := domain.Accept(spi, 3, 1); !errors.Is(err, impl.ErrSALifetime) {
			t.Fatalf("Accept beyond the lifetime of %s = %v, want ErrSALifetime", spi, err)
		}
	}
	report, err := domain.Sweep()
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if report.Examined < 1 || report.Examined > cfg.MaxSAs {
		t.Fatalf("Sweep examined %d associations, want between 1 and %d", report.Examined, cfg.MaxSAs)
	}
	if report.Retired != len(spis) {
		t.Fatalf("Sweep retired %d associations, want %d", report.Retired, len(spis))
	}
	if report.BudgetLeft != cfg.MaxSAs-report.Examined {
		t.Fatalf("Sweep budget left = %d, want %d", report.BudgetLeft, cfg.MaxSAs-report.Examined)
	}
	if report.Generation < 2 {
		t.Fatalf("Sweep generation = %d, want an advanced generation after a changing pass", report.Generation)
	}
	if got := domain.LiveCount(); got != 0 {
		t.Fatalf("LiveCount() = %d, want every exhausted association retired", got)
	}
	if got := domain.SACount(); got != len(spis) {
		t.Fatalf("SACount() = %d, want the retired associations retained", got)
	}
	for _, spi := range spis {
		stored, ok := domain.SA(spi)
		if !ok || stored.State != impl.SAStateRetired {
			t.Fatalf("SA(%s) = %+v/%v, want a retired association", spi, stored, ok)
		}
		if _, err := domain.Accept(spi, 4, 1); !errors.Is(err, impl.ErrSARetired) {
			t.Fatalf("Accept on retired %s = %v, want ErrSARetired", spi, err)
		}
		if removed, err := domain.Purge(spi); err != nil || !removed {
			t.Fatalf("Purge(%s) = %v/%v, want a removal", spi, removed, err)
		}
	}
	if got := domain.SACount(); got != 0 {
		t.Fatalf("SACount() after purging = %d, want 0", got)
	}
}

func TestSnapshotRoundTripKeepsAssociations(t *testing.T) {
	cfg := testIPsecConfig()
	cfg.LifetimeRounds = 4
	domain := impl.NewIPsecDomain(cfg)
	addSA(t, domain, "spi-100", "esp", 1)
	addSA(t, domain, "spi-200", "ah", 100)
	acceptPacket(t, domain, "spi-100", 5, 1)
	data, err := domain.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewIPsecDomain(impl.IPsecConfig{MaxSAs: 1, WindowSize: 1, LifetimeRounds: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.SACount(); got != 2 {
		t.Fatalf("SACount() after restore = %d, want 2", got)
	}
	stored, ok := fresh.SA("spi-100")
	if !ok || stored.Epoch != 1 || stored.Lifetime != 1 || stored.State != impl.SAStateLive {
		t.Fatalf("SA(spi-100) after restore = %+v/%v, want the association at epoch 1", stored, ok)
	}
	next := acceptPacket(t, fresh, "spi-100", 6, 1)
	if !next.Accepted {
		t.Fatalf("Accept after restore = %+v, want an acceptance", next)
	}
	report, err := fresh.Rekey("spi-100", "spi-300", 1, 50)
	if err != nil {
		t.Fatalf("Rekey after restore: %v", err)
	}
	if report.CurrentEpoch != 2 || report.Generation != 2 {
		t.Fatalf("Rekey after restore = %+v, want epoch 2 at generation 2", report)
	}
	after := acceptPacket(t, fresh, "spi-300", 50, 2)
	if !after.Accepted || after.Epoch != 2 {
		t.Fatalf("Accept on the rekeyed association = %+v, want an acceptance at epoch 2", after)
	}
	if got := fresh.SACount(); got != 3 {
		t.Fatalf("SACount() after restore and rekey = %d, want 3", got)
	}
	stats := fresh.Stats()
	if stats.Accepted != 3 || stats.Rekeys != 1 || stats.SAs != 3 {
		t.Fatalf("Stats() after restore = %+v, want three acceptances and one rekey", stats)
	}
}

func TestParallelAcceptsOnSeparateSPIs(t *testing.T) {
	cfg := testIPsecConfig()
	cfg.MaxSAs = 16
	domain := impl.NewIPsecDomain(cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			spi := fmt.Sprintf("spi-%d", 100+index)
			if _, err := domain.AddSA(spi, "esp", 1); err != nil {
				failures <- fmt.Errorf("AddSA(%s): %w", spi, err)
				return
			}
			verdict, err := domain.Accept(spi, 5, 1)
			if err != nil {
				failures <- fmt.Errorf("Accept(%s): %w", spi, err)
				return
			}
			if !verdict.Accepted {
				failures <- fmt.Errorf("Accept(%s) = %+v, want an acceptance", spi, verdict)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel association: %v", err)
	}
	if got := domain.SACount(); got != 6 {
		t.Fatalf("SACount() = %d, want six independent associations", got)
	}
	stats := domain.Stats()
	if stats.Accepted != 6 || stats.Live != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six acceptances and no rejections", stats)
	}
}

func TestStatsAndAuditAgree(t *testing.T) {
	domain := newIPsecDomain(t)
	addSA(t, domain, "spi-100", "esp", 1)
	addSA(t, domain, "spi-200", "ah", 100)
	if err := domain.BindPolicy("spi-100", "10.0.0.0/8", "allow"); err != nil {
		t.Fatalf("BindPolicy: %v", err)
	}
	acceptPacket(t, domain, "spi-100", 5, 1)
	acceptPacket(t, domain, "spi-100", 6, 1)
	acceptPacket(t, domain, "spi-200", 100, 1)
	stats := domain.Stats()
	if stats.SAs != 2 || stats.Live != 2 || stats.Retired != 0 || stats.Accepted != 3 {
		t.Fatalf("Stats() = %+v, want two live associations and three acceptances", stats)
	}
	if got := len(domain.Policies()); got != 1 {
		t.Fatalf("len(Policies()) = %d, want 1", got)
	}
	audit, err := domain.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.SAs != 2 || audit.Policies != 1 || audit.Inconsistent != 0 || audit.Dirty {
		t.Fatalf("Audit = %+v, want two associations and one consistent binding", audit)
	}
	if audit.Generation != domain.Generation() {
		t.Fatalf("Audit generation = %d, want %d", audit.Generation, domain.Generation())
	}
	if got := domain.MissingPolicies(); got != 0 {
		t.Fatalf("MissingPolicies() = %d, want 0", got)
	}
}
