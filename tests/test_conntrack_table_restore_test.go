package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-conntrack-table-restore"
)

func testConntrackConfig() impl.Config {
	return impl.Config{
		MaxEntries:       8,
		MaxExpectations:  4,
		ZoneCap:          4,
		CompactionBudget: 4,
	}
}

func newTestConntrack(t *testing.T, cfg impl.Config) *impl.ConntrackTable {
	t.Helper()
	return impl.NewConntrack(cfg)
}

func tcpFlow(src, dst string, srcPort, dstPort int) impl.Flow {
	return impl.Flow{Src: src, Dst: dst, SrcPort: srcPort, DstPort: dstPort, Proto: "tcp"}
}

func openConn(t *testing.T, table *impl.ConntrackTable, zone string, flow impl.Flow) impl.Conn {
	t.Helper()
	conn, err := table.Open(zone, flow)
	if err != nil {
		t.Fatalf("Open(%s, %+v): %v", zone, flow, err)
	}
	return conn
}

func TestNewConntrackStartsEmpty(t *testing.T) {
	cfg := testConntrackConfig()
	table := newTestConntrack(t, cfg)
	if got := table.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := table.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh table", got)
	}
	if got := table.ConnCount(); got != 0 {
		t.Fatalf("ConnCount() = %d, want no connections", got)
	}
	if got := table.ExpectationCount(); got != 0 {
		t.Fatalf("ExpectationCount() = %d, want no expectations", got)
	}
	if got := table.ZoneCount(); got != 0 {
		t.Fatalf("ZoneCount() = %d, want no zones", got)
	}
	flow := tcpFlow("10.0.0.1", "10.0.0.2", 41000, 443)
	if _, ok := table.Conn("z-1", flow); ok {
		t.Fatal("Conn(z-1) reported a connection that was never opened")
	}
	if got := table.Conns(); len(got) != 0 {
		t.Fatalf("Conns() = %+v, want no connections", got)
	}
	if got := table.Zones(); len(got) != 0 {
		t.Fatalf("Zones() = %+v, want no zones", got)
	}
	if got := table.Expectations(); len(got) != 0 {
		t.Fatalf("Expectations() = %+v, want no expectations", got)
	}
	if got := table.ZonePolicy("z-1"); got != impl.ZoneAllow {
		t.Fatalf("ZonePolicy(z-1) = %q, want the default allow policy", got)
	}
	if got := table.ZoneEpoch("z-1"); got != 1 {
		t.Fatalf("ZoneEpoch(z-1) = %d, want 1 for an untracked zone", got)
	}
	if stats := table.Stats(); stats.Conns != 0 || stats.Opens != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want a fresh table", stats)
	}
	audit, err := table.Audit()
	if err != nil {
		t.Fatalf("Audit: %v", err)
	}
	if audit.Conns != 0 || audit.Established != 0 || audit.Expectations != 0 || audit.Zones != 0 || audit.Denied != 0 {
		t.Fatalf("Audit() = %+v, want an empty table", audit)
	}
	conn := openConn(t, table, "z-1", flow)
	if conn.State != impl.ConnNew || conn.Revision != 1 || conn.Zone != "z-1" || conn.Flow != flow {
		t.Fatalf("Open = %+v, want a new connection at revision 1", conn)
	}
	if got := table.ConnCount(); got != 1 {
		t.Fatalf("ConnCount() = %d, want 1", got)
	}
	if got := table.ZoneCount(); got != 1 {
		t.Fatalf("ZoneCount() = %d, want 1", got)
	}
	stored, ok := table.Conn("z-1", flow)
	if !ok || stored.State != impl.ConnNew {
		t.Fatalf("Conn(z-1, flow) = %+v/%v, want the new connection", stored, ok)
	}
	if _, ok := table.Lookup("z-1", flow); !ok {
		t.Fatal("Lookup(z-1, flow) missed the new connection")
	}
	if got := table.Zones(); len(got) != 1 || got[0] != "z-1" {
		t.Fatalf("Zones() = %+v, want z-1", got)
	}
	if stats := table.Stats(); stats.Conns != 1 || stats.Opens != 1 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want one open connection", stats)
	}
}

func TestConfigureAppliesBounds(t *testing.T) {
	table := newTestConntrack(t, testConntrackConfig())
	wider := impl.Config{MaxEntries: 8, MaxExpectations: 8, ZoneCap: 4, CompactionBudget: 4}
	if err := table.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := table.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := table.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	openConn(t, table, "z-1", tcpFlow("10.0.0.1", "10.0.0.2", 41000, 443))
	openConn(t, table, "z-2", tcpFlow("10.0.1.1", "10.0.1.2", 41001, 80))
	if got := table.ZoneCount(); got != 2 {
		t.Fatalf("ZoneCount() = %d, want 2", got)
	}
	tooFewZones := wider
	tooFewZones.ZoneCap = 1
	if err := table.Configure(tooFewZones); !errors.Is(err, impl.ErrZoneLimit) {
		t.Fatalf("Configure below the zone count = %v, want ErrZoneLimit", err)
	}
	tooFewEntries := wider
	tooFewEntries.MaxEntries = 1
	if err := table.Configure(tooFewEntries); !errors.Is(err, impl.ErrEntryLimit) {
		t.Fatalf("Configure below the connection count = %v, want ErrEntryLimit", err)
	}
	if got := table.Config(); got != wider {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, wider)
	}
	if got := table.Generation(); got != 2 {
		t.Fatalf("Generation() after rejected configurations = %d, want 2", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testConntrackConfig()
	table := newTestConntrack(t, cfg)
	cases := []struct {
		name string
		cfg  impl.Config
	}{
		{"zero entries", impl.Config{MaxEntries: 0, MaxExpectations: 4, ZoneCap: 4, CompactionBudget: 4}},
		{"negative entries", impl.Config{MaxEntries: -8, MaxExpectations: 4, ZoneCap: 4, CompactionBudget: 4}},
		{"zero expectations", impl.Config{MaxEntries: 4, MaxExpectations: 0, ZoneCap: 4, CompactionBudget: 4}},
		{"zero zones", impl.Config{MaxEntries: 4, MaxExpectations: 4, ZoneCap: 0, CompactionBudget: 4}},
		{"negative zones", impl.Config{MaxEntries: 4, MaxExpectations: 4, ZoneCap: -1, CompactionBudget: 4}},
		{"zero budget", impl.Config{MaxEntries: 4, MaxExpectations: 4, ZoneCap: 4, CompactionBudget: 0}},
	}
	for _, testCase := range cases {
		if err := table.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := table.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := table.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
}

func TestOpenEstablishAndClose(t *testing.T) {
	table := newTestConntrack(t, testConntrackConfig())
	flow := tcpFlow("10.0.0.1", "10.0.0.2", 41000, 443)
	opened := openConn(t, table, "z-1", flow)
	if opened.State != impl.ConnNew || opened.Revision != 1 {
		t.Fatalf("Open = %+v, want a new connection at revision 1", opened)
	}
	established, err := table.Establish("z-1", flow)
	if err != nil {
		t.Fatalf("Establish: %v", err)
	}
	if established.State != impl.ConnEstablished || established.Revision != 2 {
		t.Fatalf("Establish = %+v, want an established connection at revision 2", established)
	}
	stored, ok := table.Lookup("z-1", flow)
	if !ok || stored.State != impl.ConnEstablished {
		t.Fatalf("Lookup after Establish = %+v/%v, want the established connection", stored, ok)
	}
	closed, err := table.CloseConn("z-1", flow)
	if err != nil {
		t.Fatalf("CloseConn: %v", err)
	}
	if closed.State != impl.ConnClosed || closed.Revision != 3 {
		t.Fatalf("CloseConn = %+v, want a closed connection at revision 3", closed)
	}
	if stats := table.Stats(); stats.Conns != 1 || stats.Established != 0 || stats.Closed != 1 || stats.Opens != 1 || stats.Establishes != 1 {
		t.Fatalf("Stats() = %+v, want one closed connection", stats)
	}
	if _, err := table.Open("z-1", flow); !errors.Is(err, impl.ErrConnExists) {
		t.Fatalf("Open on an existing tuple = %v, want ErrConnExists", err)
	}
	report, err := table.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.Examined != 1 || report.Dropped != 1 || report.Kept != 0 || report.Generation != 2 {
		t.Fatalf("Compact = %+v, want the closed connection dropped at generation 2", report)
	}
	reopened := openConn(t, table, "z-1", flow)
	if reopened.State != impl.ConnNew || reopened.Revision != 4 {
		t.Fatalf("Open after compaction = %+v, want a new connection at revision 4", reopened)
	}
	staged := tcpFlow("10.0.0.1", "10.0.0.5", 41003, 22)
	ticket, err := table.BeginOpen("z-1", staged)
	if err != nil {
		t.Fatalf("BeginOpen: %v", err)
	}
	if ticket.TicketID == "" || ticket.Zone != "z-1" || ticket.Flow != staged || ticket.Epoch != 1 {
		t.Fatalf("BeginOpen = %+v, want a staged connection in z-1 at epoch 1", ticket)
	}
	if got := table.TicketCount(); got != 1 {
		t.Fatalf("TicketCount() = %d, want 1", got)
	}
	if _, ok := table.Lookup("z-1", staged); ok {
		t.Fatal("Lookup reported a connection that is only staged")
	}
	committed, err := table.CommitOpen(ticket.TicketID)
	if err != nil {
		t.Fatalf("CommitOpen: %v", err)
	}
	if committed.State != impl.ConnNew || committed.Revision != 5 {
		t.Fatalf("CommitOpen = %+v, want a new connection at revision 5", committed)
	}
	if got := table.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after the commit = %d, want 0", got)
	}
	abortedFlow := tcpFlow("10.0.0.1", "10.0.0.6", 41004, 22)
	aborted, err := table.BeginOpen("z-1", abortedFlow)
	if err != nil {
		t.Fatalf("BeginOpen for the abort: %v", err)
	}
	if err := table.AbortOpen(aborted.TicketID); err != nil {
		t.Fatalf("AbortOpen: %v", err)
	}
	if _, ok := table.Lookup("z-1", abortedFlow); ok {
		t.Fatal("Lookup reported a connection whose ticket was aborted")
	}
	if got := table.TicketCount(); got != 0 {
		t.Fatalf("TicketCount() after the abort = %d, want 0", got)
	}
}

func TestLookupMatchesEitherDirection(t *testing.T) {
	table := newTestConntrack(t, testConntrackConfig())
	forward := tcpFlow("10.0.0.1", "10.0.0.2", 41000, 443)
	backward := tcpFlow("10.0.0.2", "10.0.0.1", 443, 41000)
	opened, err := table.OpenAt("z-1", forward, table.ZoneEpoch("z-1"))
	if err != nil {
		t.Fatalf("OpenAt: %v", err)
	}
	if opened.State != impl.ConnNew || opened.Revision != 1 {
		t.Fatalf("OpenAt = %+v, want a new connection at revision 1", opened)
	}
	if _, err := table.Establish("z-1", forward); err != nil {
		t.Fatalf("Establish: %v", err)
	}
	reverse, ok := table.Lookup("z-1", backward)
	if !ok || reverse.State != impl.ConnEstablished || reverse.Flow != forward {
		t.Fatalf("Lookup(reverse) = %+v/%v, want the forward connection", reverse, ok)
	}
	atEpoch, ok, err := table.LookupAt("z-1", backward, table.ZoneEpoch("z-1"))
	if err != nil {
		t.Fatalf("LookupAt: %v", err)
	}
	if !ok || atEpoch.Flow != forward {
		t.Fatalf("LookupAt(reverse) = %+v/%v, want the forward connection", atEpoch, ok)
	}
	if _, ok := table.Conn("z-1", backward); ok {
		t.Fatal("Conn reported a connection for the reverse tuple")
	}
	if conns := table.Conns(); len(conns) != 1 || conns[0].Flow != forward {
		t.Fatalf("Conns() = %+v, want the forward tuple only", conns)
	}
	if stats := table.Stats(); stats.Lookups != 1 {
		t.Fatalf("Stats() = %+v, want one counted lookup", stats)
	}
}

func TestZonePolicyClosesConnections(t *testing.T) {
	table := newTestConntrack(t, testConntrackConfig())
	first := tcpFlow("10.0.0.1", "10.0.0.2", 41000, 443)
	second := tcpFlow("10.0.0.1", "10.0.0.3", 41001, 80)
	openConn(t, table, "z-1", first)
	openConn(t, table, "z-1", second)
	if _, err := table.Establish("z-1", second); err != nil {
		t.Fatalf("Establish: %v", err)
	}
	report, err := table.SetZonePolicy("z-1", impl.ZoneDeny)
	if err != nil {
		t.Fatalf("SetZonePolicy: %v", err)
	}
	if report.Previous != impl.ZoneAllow || report.Policy != impl.ZoneDeny || report.Epoch != 2 || report.Cleared != 2 {
		t.Fatalf("SetZonePolicy = %+v, want deny at epoch 2 with two cleared connections", report)
	}
	if report.Generation != 2 || report.Revision != 5 {
		t.Fatalf("SetZonePolicy generation/revision = %d/%d, want 2/5", report.Generation, report.Revision)
	}
	for _, flow := range []impl.Flow{first, second} {
		stored, ok := table.Lookup("z-1", flow)
		if !ok || stored.State != impl.ConnClosed {
			t.Fatalf("Lookup(%+v) after deny = %+v/%v, want a closed connection", flow, stored, ok)
		}
	}
	if _, err := table.Open("z-1", tcpFlow("10.0.0.1", "10.0.0.4", 41002, 22)); !errors.Is(err, impl.ErrPolicyDeny) {
		t.Fatalf("Open in a deny zone = %v, want ErrPolicyDeny", err)
	}
	if _, err := table.Establish("z-1", first); !errors.Is(err, impl.ErrConnState) {
		t.Fatalf("Establish on a closed connection = %v, want ErrConnState", err)
	}
	allow, err := table.SetZonePolicy("z-1", impl.ZoneAllow)
	if err != nil {
		t.Fatalf("SetZonePolicy(allow): %v", err)
	}
	if allow.Previous != impl.ZoneDeny || allow.Policy != impl.ZoneAllow || allow.Epoch != 3 || allow.Cleared != 0 || allow.Generation != 3 {
		t.Fatalf("SetZonePolicy(allow) = %+v, want allow at epoch 3 and generation 3", allow)
	}
	reopened := openConn(t, table, "z-1", tcpFlow("10.0.0.1", "10.0.0.4", 41002, 22))
	if reopened.State != impl.ConnNew || reopened.Revision != 6 {
		t.Fatalf("Open after allow = %+v, want a new connection at revision 6", reopened)
	}
}

func TestExpectationLifecycle(t *testing.T) {
	table := newTestConntrack(t, testConntrackConfig())
	master := tcpFlow("10.0.0.1", "10.0.0.2", 41000, 443)
	openConn(t, table, "z-1", master)
	if _, err := table.Establish("z-1", master); err != nil {
		t.Fatalf("Establish: %v", err)
	}
	expected := tcpFlow("10.0.0.2", "10.0.0.1", 443, 41001)
	expectation, err := table.Expect("z-1", expected, master)
	if err != nil {
		t.Fatalf("Expect: %v", err)
	}
	if expectation.Zone != "z-1" || expectation.Flow != expected || expectation.Master != master {
		t.Fatalf("Expect = %+v, want the expected flow tied to the master", expectation)
	}
	if got := table.ExpectationCount(); got != 1 {
		t.Fatalf("ExpectationCount() = %d, want 1", got)
	}
	if got := table.Expectations(); len(got) != 1 || got[0].Flow != expected {
		t.Fatalf("Expectations() = %+v, want the expected flow", got)
	}
	if _, err := table.Expect("z-1", expected, master); !errors.Is(err, impl.ErrExpectationExists) {
		t.Fatalf("duplicate Expect = %v, want ErrExpectationExists", err)
	}
	if _, err := table.Expect("z-1", tcpFlow("10.0.0.9", "10.0.0.1", 443, 41009), tcpFlow("10.0.0.7", "10.0.0.8", 1, 2)); !errors.Is(err, impl.ErrConnMissing) {
		t.Fatalf("Expect with an unknown master = %v, want ErrConnMissing", err)
	}
	dropped, err := table.DropExpectation("z-1", expected)
	if err != nil {
		t.Fatalf("DropExpectation: %v", err)
	}
	if !dropped {
		t.Fatal("DropExpectation reported no stored expectation")
	}
	if got := table.ExpectationCount(); got != 0 {
		t.Fatalf("ExpectationCount() after the drop = %d, want 0", got)
	}
	again, err := table.DropExpectation("z-1", expected)
	if err != nil {
		t.Fatalf("repeated DropExpectation: %v", err)
	}
	if again {
		t.Fatal("repeated DropExpectation reported a stored expectation")
	}
	if stats := table.Stats(); stats.Expectations != 0 {
		t.Fatalf("Stats() = %+v, want no expectations", stats)
	}
}

func TestOpenRejectsInvalidTuples(t *testing.T) {
	table := newTestConntrack(t, testConntrackConfig())
	cases := []struct {
		name string
		zone string
		flow impl.Flow
	}{
		{"empty zone", "", tcpFlow("10.0.0.1", "10.0.0.2", 41000, 443)},
		{"empty source", "z-1", impl.Flow{Src: "", Dst: "10.0.0.2", SrcPort: 41000, DstPort: 443, Proto: "tcp"}},
		{"zero source port", "z-1", impl.Flow{Src: "10.0.0.1", Dst: "10.0.0.2", SrcPort: 0, DstPort: 443, Proto: "tcp"}},
		{"destination port above the transport range", "z-1", impl.Flow{Src: "10.0.0.1", Dst: "10.0.0.2", SrcPort: 41000, DstPort: 65536, Proto: "tcp"}},
		{"empty protocol", "z-1", impl.Flow{Src: "10.0.0.1", Dst: "10.0.0.2", SrcPort: 41000, DstPort: 443, Proto: ""}},
	}
	for _, testCase := range cases {
		if _, err := table.Open(testCase.zone, testCase.flow); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Open(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if _, ok := table.Lookup("", tcpFlow("10.0.0.1", "10.0.0.2", 41000, 443)); ok {
		t.Fatal("Lookup with an empty zone reported a connection")
	}
	if _, err := table.Expect("z-1", impl.Flow{}, impl.Flow{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Expect with empty tuples = %v, want ErrInvalidArgument", err)
	}
	if got := table.ConnCount(); got != 0 {
		t.Fatalf("ConnCount() after rejected opens = %d, want 0", got)
	}
	if got := table.ZoneCount(); got != 0 {
		t.Fatalf("ZoneCount() after rejected opens = %d, want 0", got)
	}
	if got := table.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected opens = %d, want 1", got)
	}
	if stats := table.Stats(); stats.Rejected != 6 {
		t.Fatalf("Stats() = %+v, want six rejections", stats)
	}
}

func TestStateErrorsRejected(t *testing.T) {
	table := newTestConntrack(t, testConntrackConfig())
	flow := tcpFlow("10.0.0.1", "10.0.0.2", 41000, 443)
	missing := tcpFlow("10.0.0.1", "10.0.0.9", 41000, 443)
	openConn(t, table, "z-1", flow)
	if _, err := table.Establish("z-1", flow); err != nil {
		t.Fatalf("Establish: %v", err)
	}
	if _, err := table.Establish("z-1", flow); !errors.Is(err, impl.ErrConnState) {
		t.Fatalf("repeated Establish = %v, want ErrConnState", err)
	}
	if _, err := table.CloseConn("z-1", missing); !errors.Is(err, impl.ErrConnMissing) {
		t.Fatalf("CloseConn on a missing tuple = %v, want ErrConnMissing", err)
	}
	if _, err := table.CloseConn("z-1", flow); err != nil {
		t.Fatalf("CloseConn: %v", err)
	}
	if _, err := table.CloseConn("z-1", flow); !errors.Is(err, impl.ErrConnState) {
		t.Fatalf("repeated CloseConn = %v, want ErrConnState", err)
	}
	if _, err := table.Establish("z-1", missing); !errors.Is(err, impl.ErrConnMissing) {
		t.Fatalf("Establish on a missing tuple = %v, want ErrConnMissing", err)
	}
	stored, ok := table.Lookup("z-1", flow)
	if !ok || stored.State != impl.ConnClosed {
		t.Fatalf("Lookup = %+v/%v, want the closed connection", stored, ok)
	}
	if stats := table.Stats(); stats.Rejected != 4 {
		t.Fatalf("Stats() = %+v, want four rejections", stats)
	}
}

func TestEntryCapacityAndReuse(t *testing.T) {
	cfg := testConntrackConfig()
	cfg.MaxEntries = 2
	table := newTestConntrack(t, cfg)
	first := tcpFlow("10.0.0.1", "10.0.0.2", 41000, 443)
	second := tcpFlow("10.0.0.1", "10.0.0.3", 41001, 80)
	third := tcpFlow("10.0.0.1", "10.0.0.4", 41002, 22)
	openConn(t, table, "z-1", first)
	openConn(t, table, "z-1", second)
	if _, err := table.Open("z-1", third); !errors.Is(err, impl.ErrEntryLimit) {
		t.Fatalf("Open beyond the entry capacity = %v, want ErrEntryLimit", err)
	}
	if _, err := table.CloseConn("z-1", first); err != nil {
		t.Fatalf("CloseConn: %v", err)
	}
	if _, err := table.Open("z-1", third); !errors.Is(err, impl.ErrEntryLimit) {
		t.Fatalf("Open while a closed entry still occupies the table = %v, want ErrEntryLimit", err)
	}
	report, err := table.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.Examined != 2 || report.Dropped != 1 || report.Kept != 1 {
		t.Fatalf("Compact = %+v, want one closed entry dropped", report)
	}
	reopened := openConn(t, table, "z-1", third)
	if reopened.State != impl.ConnNew {
		t.Fatalf("Open after compaction = %+v, want a new connection", reopened)
	}
	if got := table.ConnCount(); got != 2 {
		t.Fatalf("ConnCount() = %d, want 2", got)
	}
	if stats := table.Stats(); stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two rejections", stats)
	}
}

func TestZoneAndExpectationCapacity(t *testing.T) {
	cfg := testConntrackConfig()
	cfg.ZoneCap = 2
	cfg.MaxExpectations = 2
	table := newTestConntrack(t, cfg)
	first := tcpFlow("10.0.0.1", "10.0.0.2", 41000, 443)
	second := tcpFlow("10.0.1.1", "10.0.1.2", 41001, 80)
	third := tcpFlow("10.0.2.1", "10.0.2.2", 41002, 22)
	openConn(t, table, "z-1", first)
	openConn(t, table, "z-2", second)
	if _, err := table.Open("z-3", third); !errors.Is(err, impl.ErrZoneLimit) {
		t.Fatalf("Open in a third zone = %v, want ErrZoneLimit", err)
	}
	if got := table.ZoneCount(); got != 2 {
		t.Fatalf("ZoneCount() = %d, want 2", got)
	}
	if _, err := table.Expect("z-1", tcpFlow("10.0.0.2", "10.0.0.1", 443, 41000), first); err != nil {
		t.Fatalf("Expect: %v", err)
	}
	if _, err := table.Expect("z-1", tcpFlow("10.0.0.3", "10.0.0.1", 443, 41003), first); err != nil {
		t.Fatalf("Expect second: %v", err)
	}
	if _, err := table.Expect("z-1", tcpFlow("10.0.0.4", "10.0.0.1", 443, 41004), first); !errors.Is(err, impl.ErrExpectationLimit) {
		t.Fatalf("Expect beyond the capacity = %v, want ErrExpectationLimit", err)
	}
	if got := table.ExpectationCount(); got != 2 {
		t.Fatalf("ExpectationCount() = %d, want 2", got)
	}
	if stats := table.Stats(); stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want two rejections", stats)
	}
}

func TestCompactStaysWithinBudget(t *testing.T) {
	cfg := testConntrackConfig()
	cfg.MaxEntries = 8
	cfg.CompactionBudget = 2
	table := newTestConntrack(t, cfg)
	for i := 0; i < 5; i++ {
		flow := tcpFlow("10.0.0.1", fmt.Sprintf("10.0.5.%d", i+1), 41100+i, 443)
		openConn(t, table, "z-1", flow)
		if _, err := table.CloseConn("z-1", flow); err != nil {
			t.Fatalf("CloseConn(%d): %v", i, err)
		}
	}
	first, err := table.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if first.Examined != 2 || first.Dropped != 2 || first.Kept != 3 || first.BudgetLeft != 0 || first.Generation != 2 {
		t.Fatalf("first Compact = %+v, want two dropped and three kept at generation 2", first)
	}
	second, err := table.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if second.Examined != 2 || second.Dropped != 2 || second.Kept != 1 || second.Generation != 3 {
		t.Fatalf("second Compact = %+v, want two dropped at generation 3", second)
	}
	third, err := table.Compact()
	if err != nil {
		t.Fatalf("third Compact: %v", err)
	}
	if third.Examined != 1 || third.Dropped != 1 || third.Kept != 0 || third.BudgetLeft != 1 || third.Generation != 4 {
		t.Fatalf("third Compact = %+v, want the last entry dropped at generation 4", third)
	}
	empty, err := table.Compact()
	if err != nil {
		t.Fatalf("empty Compact: %v", err)
	}
	if empty.Examined != 0 || empty.Dropped != 0 || empty.Kept != 0 || empty.BudgetLeft != cfg.CompactionBudget || empty.Generation != 4 {
		t.Fatalf("empty Compact = %+v, want no change at generation 4", empty)
	}
	if got := table.ConnCount(); got != 0 {
		t.Fatalf("ConnCount() after the passes = %d, want 0", got)
	}
	if stats := table.Stats(); stats.Compactions != 4 {
		t.Fatalf("Stats() = %+v, want four compaction passes", stats)
	}
}

func TestSnapshotRoundTripKeepsConnections(t *testing.T) {
	cfg := testConntrackConfig()
	table := newTestConntrack(t, cfg)
	master := tcpFlow("10.0.0.1", "10.0.0.2", 41000, 443)
	closed := tcpFlow("10.0.0.1", "10.0.0.3", 41001, 80)
	openConn(t, table, "z-1", master)
	if _, err := table.Establish("z-1", master); err != nil {
		t.Fatalf("Establish: %v", err)
	}
	openConn(t, table, "z-1", closed)
	if _, err := table.CloseConn("z-1", closed); err != nil {
		t.Fatalf("CloseConn: %v", err)
	}
	expected := tcpFlow("10.0.0.2", "10.0.0.1", 443, 41002)
	if _, err := table.Expect("z-1", expected, master); err != nil {
		t.Fatalf("Expect: %v", err)
	}
	data, err := table.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewConntrack(impl.Config{MaxEntries: 2, MaxExpectations: 1, ZoneCap: 1, CompactionBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want %+v", got, cfg)
	}
	if got := fresh.Generation(); got != table.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, table.Generation())
	}
	if got := fresh.ConnCount(); got != 2 {
		t.Fatalf("ConnCount() after restore = %d, want 2", got)
	}
	if got := fresh.ExpectationCount(); got != 1 {
		t.Fatalf("ExpectationCount() after restore = %d, want 1", got)
	}
	if got := fresh.ZoneCount(); got != 1 {
		t.Fatalf("ZoneCount() after restore = %d, want 1", got)
	}
	restoredMaster, ok := fresh.Lookup("z-1", master)
	if !ok || restoredMaster.State != impl.ConnEstablished {
		t.Fatalf("Lookup(master) after restore = %+v/%v, want the established connection", restoredMaster, ok)
	}
	restoredClosed, ok := fresh.Lookup("z-1", closed)
	if !ok || restoredClosed.State != impl.ConnClosed {
		t.Fatalf("Lookup(closed) after restore = %+v/%v, want the closed connection", restoredClosed, ok)
	}
	if got := fresh.Expectations(); len(got) != 1 || got[0].Flow != expected {
		t.Fatalf("Expectations() after restore = %+v, want the expected flow", got)
	}
	next := tcpFlow("10.0.0.1", "10.0.0.4", 41003, 22)
	opened := openConn(t, fresh, "z-1", next)
	if opened.Revision != 5 {
		t.Fatalf("Open after restore revision = %d, want 5", opened.Revision)
	}
	if _, err := fresh.Establish("z-1", next); err != nil {
		t.Fatalf("Establish after restore: %v", err)
	}
	report, err := fresh.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if report.Examined != 3 || report.Dropped != 1 || report.Kept != 2 || report.Generation != 2 {
		t.Fatalf("Compact after restore = %+v, want one closed connection dropped", report)
	}
	if got := fresh.ConnCount(); got != 2 {
		t.Fatalf("ConnCount() after the compaction = %d, want 2", got)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	table := newTestConntrack(t, testConntrackConfig())
	flow := tcpFlow("10.0.0.1", "10.0.0.2", 41000, 443)
	openConn(t, table, "z-1", flow)
	if _, err := table.Establish("z-1", flow); err != nil {
		t.Fatalf("Establish: %v", err)
	}
	good, err := table.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-connection-table"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	generation := table.Generation()
	for i, payload := range payloads {
		if err := table.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := table.ConnCount(); got != 1 {
			t.Fatalf("ConnCount() after rejected payload %d = %d, want 1", i, got)
		}
		stored, ok := table.Lookup("z-1", flow)
		if !ok || stored.State != impl.ConnEstablished {
			t.Fatalf("Lookup after rejected payload %d = %+v/%v, want the established connection", i, stored, ok)
		}
		if got := table.Generation(); got != generation {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, generation)
		}
	}
	openConn(t, table, "z-1", tcpFlow("10.0.0.1", "10.0.0.3", 41001, 80))
	if got := table.ConnCount(); got != 2 {
		t.Fatalf("ConnCount() after the rejected payloads = %d, want 2", got)
	}
	if stats := table.Stats(); stats.Rejected != 0 || stats.Conns != 2 {
		t.Fatalf("Stats() after the rejected payloads = %+v, want the live table untouched", stats)
	}
}

func TestParallelOpensDistinctZones(t *testing.T) {
	cfg := testConntrackConfig()
	cfg.MaxEntries = 16
	cfg.ZoneCap = 8
	table := newTestConntrack(t, cfg)
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			zone := fmt.Sprintf("z-%d", index)
			flow := tcpFlow(fmt.Sprintf("10.1.%d.1", index), fmt.Sprintf("10.1.%d.2", index), 42000+index, 443)
			if _, err := table.Open(zone, flow); err != nil {
				failures <- fmt.Errorf("Open(%s): %w", zone, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel open: %v", err)
	}
	if got := table.ConnCount(); got != 6 {
		t.Fatalf("ConnCount() = %d, want 6", got)
	}
	if got := table.ZoneCount(); got != 6 {
		t.Fatalf("ZoneCount() = %d, want 6", got)
	}
	seen := make(map[uint64]bool, 6)
	highest := uint64(0)
	for i := 0; i < 6; i++ {
		zone := fmt.Sprintf("z-%d", i)
		flow := tcpFlow(fmt.Sprintf("10.1.%d.1", i), fmt.Sprintf("10.1.%d.2", i), 42000+i, 443)
		conn, ok := table.Lookup(zone, flow)
		if !ok || conn.State != impl.ConnNew {
			t.Fatalf("Lookup(%s) = %+v/%v, want a new connection", zone, conn, ok)
		}
		if seen[conn.Revision] {
			t.Fatalf("revision %d was handed out twice", conn.Revision)
		}
		seen[conn.Revision] = true
		if conn.Revision > highest {
			highest = conn.Revision
		}
	}
	if highest != 6 {
		t.Fatalf("highest revision = %d, want 6", highest)
	}
	if stats := table.Stats(); stats.Conns != 6 || stats.Opens != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent opens", stats)
	}
}
