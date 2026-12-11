package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-security-proxy-header-trust"
)

func testProxyConfig() impl.ProxyConfig {
	return impl.ProxyConfig{
		MaxConnections:    8,
		MaxTrustedProxies: 4,
		MaxTLVs:           4,
		MaxComparisons:    8,
	}
}

func trustTestProxy(t *testing.T, g *impl.ProxyTrustGate, prefix, zone string) impl.ProxyRule {
	t.Helper()
	rule, err := g.TrustProxy(prefix, zone)
	if err != nil {
		t.Fatalf("TrustProxy(%q) failed: %v", prefix, err)
	}
	return rule
}

func openTestConn(t *testing.T, g *impl.ProxyTrustGate, id, peer string) impl.Connection {
	t.Helper()
	conn, err := g.OpenConnection(id, peer)
	if err != nil {
		t.Fatalf("OpenConnection(%q) failed: %v", id, err)
	}
	return conn
}

func submitTestHeader(t *testing.T, g *impl.ProxyTrustGate, connID string) impl.Header {
	t.Helper()
	header, err := g.SubmitHeader(connID, 2, "198.51.100.7", "10.0.0.1", 44321, 443, 1)
	if err != nil {
		t.Fatalf("SubmitHeader(%q) failed: %v", connID, err)
	}
	return header
}

func TestOpenConnectionStartsIdle(t *testing.T) {
	g := impl.NewProxyTrustGate(testProxyConfig())
	conn := openTestConn(t, g, "conn-1", "10.0.0.5")
	if conn.ID != "conn-1" || conn.Peer != "10.0.0.5" || conn.State != impl.ConnIdle || conn.ClientAddr != "" || conn.Version != 0 || conn.TLVs != 0 {
		t.Fatalf("connection = %+v, want an idle connection from the peer", conn)
	}
	view, ok := g.ConnectionView("conn-1")
	if !ok || view.State != impl.ConnIdle {
		t.Fatalf("ConnectionView = %+v/%v, want the idle connection", view, ok)
	}
	if stats := g.Stats(); stats.Connections != 1 || stats.Committed != 0 {
		t.Fatalf("stats = %+v, want one idle connection", stats)
	}
}

func TestConfigureReplacesProxyLimits(t *testing.T) {
	g := impl.NewProxyTrustGate(testProxyConfig())
	cfg := impl.ProxyConfig{
		MaxConnections:    6,
		MaxTrustedProxies: 5,
		MaxTLVs:           6,
		MaxComparisons:    10,
	}
	if err := g.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := g.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 5; i++ {
		trustTestProxy(t, g, fmt.Sprintf("10.%d.0.0/16", i), fmt.Sprintf("zone-%d", i))
	}
	if count := g.TrustedCount(); count != 5 {
		t.Fatalf("TrustedCount = %d, want 5", count)
	}
}

func TestRejectsInvalidProxyConfig(t *testing.T) {
	g := impl.NewProxyTrustGate(testProxyConfig())
	if err := g.Configure(impl.ProxyConfig{MaxConnections: 0, MaxTrustedProxies: 4, MaxTLVs: 4, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero connection limit error = %v, want ErrInvalidArgument", err)
	}
	if err := g.Configure(impl.ProxyConfig{MaxConnections: 4, MaxTrustedProxies: 4, MaxTLVs: 0, MaxComparisons: 8}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero TLV limit error = %v, want ErrInvalidArgument", err)
	}
	if _, err := g.TrustProxy("not-a-network", "zone"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("invalid prefix error = %v, want ErrInvalidArgument", err)
	}
	if got := g.Config(); got != testProxyConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestTrustedProxyUsesLongestPrefix(t *testing.T) {
	g := impl.NewProxyTrustGate(testProxyConfig())
	trustTestProxy(t, g, "10.0.0.0/8", "wide")
	trustTestProxy(t, g, "10.1.0.0/16", "narrow")
	rule, ok, err := g.TrustedProxy("10.1.2.3")
	if err != nil || !ok || rule.Zone != "narrow" {
		t.Fatalf("TrustedProxy = %+v/%v/%v, want the narrow rule", rule, ok, err)
	}
	rule, ok, err = g.TrustedProxy("10.9.2.3")
	if err != nil || !ok || rule.Zone != "wide" {
		t.Fatalf("TrustedProxy = %+v/%v/%v, want the wide rule", rule, ok, err)
	}
	if _, ok, err := g.TrustedProxy("203.0.113.7"); err != nil || ok {
		t.Fatalf("TrustedProxy of an outsider = %v/%v, want no rule", ok, err)
	}
	if stats := g.Stats(); stats.TrustedProxies != 2 {
		t.Fatalf("stats = %+v, want two trusted rules", stats)
	}
}

func TestSubmitHeaderParsesFromTrustedPeer(t *testing.T) {
	g := impl.NewProxyTrustGate(testProxyConfig())
	trustTestProxy(t, g, "10.0.0.0/8", "edge")
	openTestConn(t, g, "conn-parse", "10.0.0.5")
	header, err := g.SubmitHeader("conn-parse", 2, "198.51.100.7", "10.0.0.1", 44321, 443, 2)
	if err != nil {
		t.Fatalf("SubmitHeader failed: %v", err)
	}
	if header.Version != 2 || header.Source != "198.51.100.7" || header.Dest != "10.0.0.1" || header.SourcePort != 44321 || header.DestPort != 443 || header.TLVs != 2 {
		t.Fatalf("header = %+v, want the parsed proxy header", header)
	}
	conn, ok := g.ConnectionView("conn-parse")
	if !ok || conn.State != impl.ConnParsed || conn.ClientAddr != "" || conn.Version != 2 || conn.TLVs != 2 {
		t.Fatalf("connection = %+v/%v, want a parsed connection with no visible address yet", conn, ok)
	}
	if _, err := g.ClientAddress("conn-parse"); !errors.Is(err, impl.ErrNotCommitted) {
		t.Fatalf("address before commit error = %v, want ErrNotCommitted", err)
	}
}

func TestCommitHeaderExposesClientAddress(t *testing.T) {
	g := impl.NewProxyTrustGate(testProxyConfig())
	trustTestProxy(t, g, "10.0.0.0/8", "edge")
	openTestConn(t, g, "conn-commit", "10.0.0.5")
	submitTestHeader(t, g, "conn-commit")
	committed, err := g.CommitHeader("conn-commit")
	if err != nil {
		t.Fatalf("CommitHeader failed: %v", err)
	}
	if committed.State != impl.ConnCommitted || committed.ClientAddr != "198.51.100.7" {
		t.Fatalf("connection = %+v, want the committed client address", committed)
	}
	address, err := g.ClientAddress("conn-commit")
	if err != nil || address != "198.51.100.7" {
		t.Fatalf("ClientAddress = %q/%v, want 198.51.100.7", address, err)
	}
	if stats := g.Stats(); stats.Committed != 1 || stats.Headers != 1 {
		t.Fatalf("stats = %+v, want one committed header", stats)
	}
}

func TestCloseConnectionDropsDerivedAddress(t *testing.T) {
	g := impl.NewProxyTrustGate(testProxyConfig())
	trustTestProxy(t, g, "10.0.0.0/8", "edge")
	openTestConn(t, g, "conn-close", "10.0.0.5")
	submitTestHeader(t, g, "conn-close")
	if _, err := g.CommitHeader("conn-close"); err != nil {
		t.Fatalf("CommitHeader failed: %v", err)
	}
	closed, err := g.CloseConnection("conn-close")
	if err != nil {
		t.Fatalf("CloseConnection failed: %v", err)
	}
	if closed.State != impl.ConnClosed || closed.ClientAddr != "" {
		t.Fatalf("connection = %+v, want the closed state without an address", closed)
	}
	if _, err := g.ClientAddress("conn-close"); !errors.Is(err, impl.ErrConnectionClosed) {
		t.Fatalf("address of closed connection error = %v, want ErrConnectionClosed", err)
	}
	if _, err := g.SubmitHeader("conn-close", 1, "198.51.100.8", "10.0.0.1", 1000, 80, 0); !errors.Is(err, impl.ErrConnectionClosed) {
		t.Fatalf("header of closed connection error = %v, want ErrConnectionClosed", err)
	}
}

func TestRejectHeaderFromUntrustedPeer(t *testing.T) {
	g := impl.NewProxyTrustGate(testProxyConfig())
	trustTestProxy(t, g, "10.0.0.0/8", "edge")
	openTestConn(t, g, "conn-outside", "203.0.113.9")
	if _, err := g.SubmitHeader("conn-outside", 2, "198.51.100.7", "10.0.0.1", 1234, 443, 0); !errors.Is(err, impl.ErrPeerUntrusted) {
		t.Fatalf("untrusted peer error = %v, want ErrPeerUntrusted", err)
	}
	if conn, _ := g.ConnectionView("conn-outside"); conn.State != impl.ConnIdle {
		t.Fatalf("connection = %+v, want the idle state after rejection", conn)
	}
	if err := g.RevokeProxy("10.0.0.0/8"); err != nil {
		t.Fatalf("RevokeProxy failed: %v", err)
	}
	openTestConn(t, g, "conn-revoked", "10.0.0.5")
	if _, err := g.SubmitHeader("conn-revoked", 2, "198.51.100.7", "10.0.0.1", 1234, 443, 0); !errors.Is(err, impl.ErrPeerUntrusted) {
		t.Fatalf("revoked peer error = %v, want ErrPeerUntrusted", err)
	}
}

func TestRejectDuplicateHeader(t *testing.T) {
	g := impl.NewProxyTrustGate(testProxyConfig())
	trustTestProxy(t, g, "10.0.0.0/8", "edge")
	openTestConn(t, g, "conn-dup", "10.0.0.5")
	submitTestHeader(t, g, "conn-dup")
	if _, err := g.SubmitHeader("conn-dup", 2, "198.51.100.99", "10.0.0.1", 5555, 443, 0); !errors.Is(err, impl.ErrHeaderExists) {
		t.Fatalf("duplicate header error = %v, want ErrHeaderExists", err)
	}
	conn, _ := g.ConnectionView("conn-dup")
	if conn.State != impl.ConnParsed {
		t.Fatalf("connection = %+v, want the parsed state", conn)
	}
	if stats := g.Stats(); stats.Headers != 1 || stats.Rejected != 1 {
		t.Fatalf("stats = %+v, want one header and one rejection", stats)
	}
}

func TestRejectCommitWithoutHeaderAndSecondCommit(t *testing.T) {
	g := impl.NewProxyTrustGate(testProxyConfig())
	trustTestProxy(t, g, "10.0.0.0/8", "edge")
	openTestConn(t, g, "conn-commit-2", "10.0.0.5")
	if _, err := g.CommitHeader("conn-commit-2"); !errors.Is(err, impl.ErrHeaderMissing) {
		t.Fatalf("commit without header error = %v, want ErrHeaderMissing", err)
	}
	submitTestHeader(t, g, "conn-commit-2")
	if _, err := g.CommitHeader("conn-commit-2"); err != nil {
		t.Fatalf("CommitHeader failed: %v", err)
	}
	if _, err := g.CommitHeader("conn-commit-2"); !errors.Is(err, impl.ErrAlreadyCommitted) {
		t.Fatalf("second commit error = %v, want ErrAlreadyCommitted", err)
	}
	if stats := g.Stats(); stats.Committed != 1 {
		t.Fatalf("stats = %+v, want one commit", stats)
	}
}

func TestRejectUnknownConnectionAndInvalidHeader(t *testing.T) {
	g := impl.NewProxyTrustGate(testProxyConfig())
	trustTestProxy(t, g, "10.0.0.0/8", "edge")
	if _, err := g.SubmitHeader("ghost", 2, "198.51.100.7", "10.0.0.1", 1234, 443, 0); !errors.Is(err, impl.ErrConnectionNotFound) {
		t.Fatalf("unknown connection error = %v, want ErrConnectionNotFound", err)
	}
	openTestConn(t, g, "conn-invalid", "10.0.0.5")
	if _, err := g.SubmitHeader("conn-invalid", 3, "198.51.100.7", "10.0.0.1", 1234, 443, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("unsupported version error = %v, want ErrInvalidArgument", err)
	}
	if _, err := g.SubmitHeader("conn-invalid", 2, "", "10.0.0.1", 1234, 443, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty source error = %v, want ErrInvalidArgument", err)
	}
	if _, err := g.SubmitHeader("conn-invalid", 2, "198.51.100.7", "10.0.0.1", 0, 443, 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero port error = %v, want ErrInvalidArgument", err)
	}
	if conn, _ := g.ConnectionView("conn-invalid"); conn.State != impl.ConnIdle {
		t.Fatalf("connection = %+v, want the idle state after invalid headers", conn)
	}
}

func TestConnectionCapacityIsEnforced(t *testing.T) {
	cfg := testProxyConfig()
	cfg.MaxConnections = 2
	g := impl.NewProxyTrustGate(cfg)
	openTestConn(t, g, "conn-cap-1", "10.0.0.1")
	openTestConn(t, g, "conn-cap-2", "10.0.0.2")
	if _, err := g.OpenConnection("conn-cap-3", "10.0.0.3"); !errors.Is(err, impl.ErrConnectionCap) {
		t.Fatalf("connection over capacity error = %v, want ErrConnectionCap", err)
	}
	if _, err := g.CloseConnection("conn-cap-1"); err != nil {
		t.Fatalf("CloseConnection failed: %v", err)
	}
	if _, err := g.PurgeConnection("conn-cap-1"); err != nil {
		t.Fatalf("PurgeConnection failed: %v", err)
	}
	openTestConn(t, g, "conn-cap-3", "10.0.0.3")
	if count := g.ConnectionCount(); count != 2 {
		t.Fatalf("ConnectionCount = %d, want the released slot reused", count)
	}
}

func TestProxyAndTLVCapsAreEnforced(t *testing.T) {
	cfg := testProxyConfig()
	cfg.MaxTrustedProxies = 2
	cfg.MaxTLVs = 2
	g := impl.NewProxyTrustGate(cfg)
	trustTestProxy(t, g, "10.0.0.0/8", "one")
	trustTestProxy(t, g, "192.0.2.0/24", "two")
	if _, err := g.TrustProxy("198.51.100.0/24", "three"); !errors.Is(err, impl.ErrProxyCap) {
		t.Fatalf("proxy over capacity error = %v, want ErrProxyCap", err)
	}
	openTestConn(t, g, "conn-tlv", "10.0.0.5")
	if _, err := g.SubmitHeader("conn-tlv", 2, "198.51.100.7", "10.0.0.1", 1234, 443, 3); !errors.Is(err, impl.ErrTLVLimit) {
		t.Fatalf("TLV over budget error = %v, want ErrTLVLimit", err)
	}
	if _, err := g.SubmitHeader("conn-tlv", 2, "198.51.100.7", "10.0.0.1", 1234, 443, 2); err != nil {
		t.Fatalf("SubmitHeader at the TLV limit failed: %v", err)
	}
}

func TestSnapshotRestoresRulesAndConnections(t *testing.T) {
	g := impl.NewProxyTrustGate(testProxyConfig())
	trustTestProxy(t, g, "10.0.0.0/8", "edge")
	openTestConn(t, g, "conn-p1", "10.0.0.5")
	openTestConn(t, g, "conn-p2", "10.0.0.6")
	submitTestHeader(t, g, "conn-p1")
	if _, err := g.CommitHeader("conn-p1"); err != nil {
		t.Fatalf("CommitHeader failed: %v", err)
	}
	data, err := g.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewProxyTrustGate(testProxyConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if address, err := restored.ClientAddress("conn-p1"); err != nil || address != "198.51.100.7" {
		t.Fatalf("ClientAddress = %q/%v, want the restored address", address, err)
	}
	if conn, ok := restored.ConnectionView("conn-p2"); !ok || conn.State != impl.ConnIdle {
		t.Fatalf("connection = %+v/%v, want the idle second connection", conn, ok)
	}
	if _, ok, err := restored.TrustedProxy("10.1.2.3"); err != nil || !ok {
		t.Fatalf("TrustedProxy after restore = %v/%v, want a trusted rule", ok, err)
	}
	if _, err := restored.SubmitHeader("conn-p2", 2, "198.51.100.8", "10.0.0.1", 1235, 443, 0); err != nil {
		t.Fatalf("SubmitHeader after restore failed: %v", err)
	}
	if err := restored.Restore([]byte("{bad")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if address, err := restored.ClientAddress("conn-p1"); err != nil || address != "198.51.100.7" {
		t.Fatalf("ClientAddress after rejected restore = %q/%v, want the address intact", address, err)
	}
}

func TestConcurrentDistinctConnections(t *testing.T) {
	g := impl.NewProxyTrustGate(testProxyConfig())
	trustTestProxy(t, g, "10.0.0.0/8", "edge")
	const workers = 8
	for i := 0; i < workers; i++ {
		openTestConn(t, g, fmt.Sprintf("conn-c%02d", i), "10.0.0.5")
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			connID := fmt.Sprintf("conn-c%02d", i)
			source := fmt.Sprintf("198.51.100.%d", 10+i)
			if _, err := g.SubmitHeader(connID, 2, source, "10.0.0.1", 40000+i, 443, 1); err != nil {
				errs[i] = err
				return
			}
			_, errs[i] = g.CommitHeader(connID)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("connection %d failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		address, err := g.ClientAddress(fmt.Sprintf("conn-c%02d", i))
		if err != nil || address != fmt.Sprintf("198.51.100.%d", 10+i) {
			t.Fatalf("address of connection %d = %q/%v", i, address, err)
		}
	}
	if stats := g.Stats(); stats.Committed != workers || stats.Headers != workers {
		t.Fatalf("stats = %+v, want %d committed headers", stats, workers)
	}
}
