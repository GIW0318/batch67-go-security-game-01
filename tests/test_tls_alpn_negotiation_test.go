package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-tls-alpn-negotiation"
)

func testALPNConfig() impl.ALPNConfig {
	return impl.ALPNConfig{MaxBackends: 4, MaxProtocols: 4}
}

func mustRegisterProtocol(t *testing.T, n *impl.ALPNNegotiator, name string) impl.Protocol {
	t.Helper()
	protocol, err := n.RegisterProtocol(name)
	if err != nil {
		t.Fatalf("RegisterProtocol(%q) failed: %v", name, err)
	}
	return protocol
}

func mustRegisterBackend(t *testing.T, n *impl.ALPNNegotiator, id string, protocols []string) impl.Backend {
	t.Helper()
	backend, err := n.RegisterBackend(id, protocols)
	if err != nil {
		t.Fatalf("RegisterBackend(%q) failed: %v", id, err)
	}
	return backend
}

func TestNewNegotiatorStartsEmpty(t *testing.T) {
	n := impl.NewALPNNegotiator(testALPNConfig())
	protocol := mustRegisterProtocol(t, n, "h2")
	if protocol.Name != "h2" || protocol.State != impl.ProtocolActive || protocol.Selected != 0 {
		t.Fatalf("protocol = %+v, want the active h2 protocol", protocol)
	}
	if stats := n.Stats(); stats.Protocols != 1 || stats.Backends != 0 {
		t.Fatalf("stats = %+v, want one protocol", stats)
	}
}

func TestConfigureReplacesALPNLimits(t *testing.T) {
	n := impl.NewALPNNegotiator(testALPNConfig())
	cfg := impl.ALPNConfig{MaxBackends: 8, MaxProtocols: 6}
	if err := n.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := n.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	mustRegisterProtocol(t, n, "http/1.1")
	mustRegisterBackend(t, n, "backend-cfg", []string{"http/1.1"})
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	n := impl.NewALPNNegotiator(testALPNConfig())
	cases := []impl.ALPNConfig{
		{MaxBackends: 0, MaxProtocols: 2},
		{MaxBackends: 2, MaxProtocols: 0},
	}
	for i, cfg := range cases {
		if err := n.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
}

func TestRegisterProtocolRejectsDuplicate(t *testing.T) {
	n := impl.NewALPNNegotiator(testALPNConfig())
	mustRegisterProtocol(t, n, "h2")
	if _, err := n.RegisterProtocol("h2"); !errors.Is(err, impl.ErrProtocolExists) {
		t.Fatalf("duplicate protocol error = %v, want ErrProtocolExists", err)
	}
	if protocols := n.Protocols(); len(protocols) != 1 {
		t.Fatalf("Protocols = %+v, want one protocol", protocols)
	}
}

func TestRegisterBackendStoresPreferenceOrder(t *testing.T) {
	n := impl.NewALPNNegotiator(testALPNConfig())
	mustRegisterProtocol(t, n, "h2")
	mustRegisterProtocol(t, n, "http/1.1")
	backend := mustRegisterBackend(t, n, "backend-1", []string{"h2", "http/1.1"})
	if backend.ID != "backend-1" || backend.State != impl.BackendActive || len(backend.Protocols) != 2 {
		t.Fatalf("backend = %+v, want two preferred protocols", backend)
	}
	stored, ok := n.Backend("backend-1")
	if !ok || len(stored.Protocols) != 2 || stored.Protocols[0] != "h2" {
		t.Fatalf("backend = %+v/%v, want the stored preference order", stored, ok)
	}
	if _, err := n.RegisterBackend("backend-bad", []string{"missing"}); !errors.Is(err, impl.ErrProtocolNotFound) {
		t.Fatalf("unknown protocol error = %v, want ErrProtocolNotFound", err)
	}
}

func TestNegotiateUsesServerPreference(t *testing.T) {
	n := impl.NewALPNNegotiator(testALPNConfig())
	mustRegisterProtocol(t, n, "h2")
	mustRegisterProtocol(t, n, "http/1.1")
	mustRegisterBackend(t, n, "backend-2", []string{"h2", "http/1.1"})
	result, err := n.Negotiate("backend-2", []string{"http/1.1", "h2"})
	if err != nil {
		t.Fatalf("Negotiate failed: %v", err)
	}
	if result.Backend != "backend-2" || result.Protocol != "h2" || result.Offered != 2 {
		t.Fatalf("result = %+v, want h2 chosen by server preference", result)
	}
	protocol, ok := n.Protocol("h2")
	if !ok || protocol.Selected != 1 {
		t.Fatalf("protocol = %+v/%v, want one selection", protocol, ok)
	}
	if got := n.SelectCount("h2"); got != 1 {
		t.Fatalf("SelectCount = %d, want 1", got)
	}
}

func TestNegotiateFallsBackToCommonProtocol(t *testing.T) {
	n := impl.NewALPNNegotiator(testALPNConfig())
	mustRegisterProtocol(t, n, "h2")
	mustRegisterProtocol(t, n, "http/1.1")
	mustRegisterBackend(t, n, "backend-3", []string{"h2", "http/1.1"})
	result, err := n.Negotiate("backend-3", []string{"http/1.1"})
	if err != nil {
		t.Fatalf("Negotiate failed: %v", err)
	}
	if result.Protocol != "http/1.1" {
		t.Fatalf("result = %+v, want http/1.1", result)
	}
}

func TestDisableProtocolRemovesFromNegotiation(t *testing.T) {
	n := impl.NewALPNNegotiator(testALPNConfig())
	mustRegisterProtocol(t, n, "h2")
	mustRegisterProtocol(t, n, "http/1.1")
	mustRegisterBackend(t, n, "backend-4", []string{"h2", "http/1.1"})
	if _, err := n.DisableProtocol("h2"); err != nil {
		t.Fatalf("DisableProtocol failed: %v", err)
	}
	result, err := n.Negotiate("backend-4", []string{"h2", "http/1.1"})
	if err != nil {
		t.Fatalf("Negotiate failed: %v", err)
	}
	if result.Protocol != "http/1.1" {
		t.Fatalf("result = %+v, want the next enabled protocol", result)
	}
	if _, err := n.EnableProtocol("h2"); err != nil {
		t.Fatalf("EnableProtocol failed: %v", err)
	}
	result, err = n.Negotiate("backend-4", []string{"h2", "http/1.1"})
	if err != nil {
		t.Fatalf("Negotiate failed: %v", err)
	}
	if result.Protocol != "h2" {
		t.Fatalf("result = %+v, want h2 after enabling", result)
	}
}

func TestDisabledBackendRejectsNegotiation(t *testing.T) {
	n := impl.NewALPNNegotiator(testALPNConfig())
	mustRegisterProtocol(t, n, "h2")
	mustRegisterBackend(t, n, "backend-5", []string{"h2"})
	disabled, err := n.DisableBackend("backend-5")
	if err != nil {
		t.Fatalf("DisableBackend failed: %v", err)
	}
	if disabled.State != impl.BackendDisabled {
		t.Fatalf("backend = %+v, want the disabled state", disabled)
	}
	if _, err := n.Negotiate("backend-5", []string{"h2"}); !errors.Is(err, impl.ErrBackendDisabled) {
		t.Fatalf("disabled backend error = %v, want ErrBackendDisabled", err)
	}
	if _, err := n.EnableBackend("backend-5"); err != nil {
		t.Fatalf("EnableBackend failed: %v", err)
	}
	if _, err := n.Negotiate("backend-5", []string{"h2"}); err != nil {
		t.Fatalf("negotiation after enable failed: %v", err)
	}
}

func TestNegotiateRejectsNoCommonProtocol(t *testing.T) {
	n := impl.NewALPNNegotiator(testALPNConfig())
	mustRegisterProtocol(t, n, "h2")
	mustRegisterBackend(t, n, "backend-6", []string{"h2"})
	if _, err := n.Negotiate("backend-6", []string{"spdy"}); !errors.Is(err, impl.ErrNoCommonProtocol) {
		t.Fatalf("no common error = %v, want ErrNoCommonProtocol", err)
	}
	if _, err := n.Negotiate("backend-6", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty offer error = %v, want ErrInvalidArgument", err)
	}
	if stats := n.Stats(); stats.Selected != 0 {
		t.Fatalf("stats = %+v, want no selections", stats)
	}
}

func TestDuplicateBackendRejected(t *testing.T) {
	n := impl.NewALPNNegotiator(testALPNConfig())
	mustRegisterProtocol(t, n, "h2")
	mustRegisterBackend(t, n, "backend-7", []string{"h2"})
	if _, err := n.RegisterBackend("backend-7", []string{"h2"}); !errors.Is(err, impl.ErrBackendExists) {
		t.Fatalf("duplicate backend error = %v, want ErrBackendExists", err)
	}
	if got := n.Stats().Backends; got != 1 {
		t.Fatalf("Backends = %d, want 1", got)
	}
}

func TestUnknownBackendRejected(t *testing.T) {
	n := impl.NewALPNNegotiator(testALPNConfig())
	if _, err := n.Negotiate("missing", []string{"h2"}); !errors.Is(err, impl.ErrBackendNotFound) {
		t.Fatalf("unknown backend error = %v, want ErrBackendNotFound", err)
	}
	if _, err := n.SetBackendProtocols("missing", nil); !errors.Is(err, impl.ErrBackendNotFound) {
		t.Fatalf("unknown set protocols error = %v, want ErrBackendNotFound", err)
	}
}

func TestBackendAndProtocolCapsEnforced(t *testing.T) {
	cfg := testALPNConfig()
	cfg.MaxBackends = 2
	n := impl.NewALPNNegotiator(cfg)
	mustRegisterProtocol(t, n, "h2")
	mustRegisterBackend(t, n, "cap-1", []string{"h2"})
	mustRegisterBackend(t, n, "cap-2", []string{"h2"})
	if _, err := n.RegisterBackend("cap-3", []string{"h2"}); !errors.Is(err, impl.ErrBackendCap) {
		t.Fatalf("backend cap error = %v, want ErrBackendCap", err)
	}
	protoCfg := testALPNConfig()
	protoCfg.MaxProtocols = 2
	other := impl.NewALPNNegotiator(protoCfg)
	mustRegisterProtocol(t, other, "h1")
	mustRegisterProtocol(t, other, "h2")
	if _, err := other.RegisterProtocol("h3"); !errors.Is(err, impl.ErrProtocolCap) {
		t.Fatalf("protocol cap error = %v, want ErrProtocolCap", err)
	}
}

func TestSnapshotRestoresProtocolsAndBackends(t *testing.T) {
	n := impl.NewALPNNegotiator(testALPNConfig())
	mustRegisterProtocol(t, n, "h2")
	mustRegisterProtocol(t, n, "http/1.1")
	mustRegisterBackend(t, n, "snap-1", []string{"h2", "http/1.1"})
	mustRegisterBackend(t, n, "snap-2", []string{"http/1.1"})
	if _, err := n.Negotiate("snap-1", []string{"h2"}); err != nil {
		t.Fatalf("Negotiate failed: %v", err)
	}
	if _, err := n.DisableProtocol("h2"); err != nil {
		t.Fatalf("DisableProtocol failed: %v", err)
	}
	data, err := n.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewALPNNegotiator(testALPNConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	backend, ok := restored.Backend("snap-1")
	if !ok || len(backend.Protocols) != 2 || backend.Negotiations != 1 {
		t.Fatalf("restored backend = %+v/%v, want the negotiation count", backend, ok)
	}
	protocol, ok := restored.Protocol("h2")
	if !ok || protocol.State != impl.ProtocolDisabled || protocol.Selected != 1 {
		t.Fatalf("restored protocol = %+v/%v, want disabled with one selection", protocol, ok)
	}
	result, err := restored.Negotiate("snap-1", []string{"h2", "http/1.1"})
	if err != nil {
		t.Fatalf("Negotiate after restore failed: %v", err)
	}
	if result.Protocol != "http/1.1" {
		t.Fatalf("result = %+v, want the disabled protocol skipped", result)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentNegotiationsOnDifferentBackends(t *testing.T) {
	cfg := impl.ALPNConfig{MaxBackends: 16, MaxProtocols: 16}
	n := impl.NewALPNNegotiator(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		protocol := fmt.Sprintf("proto-%02d", i)
		mustRegisterProtocol(t, n, protocol)
		mustRegisterBackend(t, n, fmt.Sprintf("backend-%02d", i), []string{protocol})
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = n.Negotiate(fmt.Sprintf("backend-%02d", i), []string{fmt.Sprintf("proto-%02d", i)})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("negotiation %d failed: %v", i, err)
		}
	}
	if stats := n.Stats(); stats.Selected != workers {
		t.Fatalf("stats = %+v, want %d selections", stats, workers)
	}
}
