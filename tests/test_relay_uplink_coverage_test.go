package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-relay-uplink-coverage"
)

func testRelayConfig() impl.RelayConfig {
	return impl.RelayConfig{
		MaxRelays:   8,
		MaxLinks:    8,
		MaxZones:    8,
		SweepBudget: 4,
	}
}

func newRelayNetwork(t *testing.T, cfg impl.RelayConfig) *impl.RelayNetwork {
	t.Helper()
	return impl.NewRelayNetwork(cfg)
}

func addRelay(t *testing.T, network *impl.RelayNetwork, relayID string, radius int, band string) impl.Relay {
	t.Helper()
	relay, err := network.AddRelay(relayID, radius, band)
	if err != nil {
		t.Fatalf("AddRelay(%s, %d, %s): %v", relayID, radius, band, err)
	}
	return relay
}

func addZone(t *testing.T, network *impl.RelayNetwork, zoneID, band string, required int) impl.Zone {
	t.Helper()
	zone, err := network.AddZone(zoneID, band, required)
	if err != nil {
		t.Fatalf("AddZone(%s, %s, %d): %v", zoneID, band, required, err)
	}
	return zone
}

func linkRelays(t *testing.T, network *impl.RelayNetwork, linkID, a, b string) impl.RelayLink {
	t.Helper()
	link, err := network.Link(linkID, a, b, network.Generation())
	if err != nil {
		t.Fatalf("Link(%s, %s, %s): %v", linkID, a, b, err)
	}
	return link
}

func activateRelay(t *testing.T, network *impl.RelayNetwork, relayID string) impl.ActivationReport {
	t.Helper()
	report, err := network.Activate(relayID, network.Generation())
	if err != nil {
		t.Fatalf("Activate(%s): %v", relayID, err)
	}
	return report
}

func TestNewRelayNetworkStartsEmpty(t *testing.T) {
	cfg := testRelayConfig()
	network := newRelayNetwork(t, cfg)
	if got := network.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := network.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh network", got)
	}
	if got := network.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh network", got)
	}
	if got := network.SweepPending(); got != 0 {
		t.Fatalf("SweepPending() = %d, want 0", got)
	}
	if got := network.Relays(); len(got) != 0 {
		t.Fatalf("Relays() = %+v, want no relays", got)
	}
	if got := network.Links(); len(got) != 0 {
		t.Fatalf("Links() = %+v, want no links", got)
	}
	if got := network.Zones(); len(got) != 0 {
		t.Fatalf("Zones() = %+v, want no zones", got)
	}
	if _, ok := network.Relay("relay-a"); ok {
		t.Fatal("Relay reported a relay that was never registered")
	}
	if _, ok := network.LinkOf("link-a"); ok {
		t.Fatal("LinkOf reported a link that was never registered")
	}
	if _, ok := network.ZoneOf("zone-a"); ok {
		t.Fatal("ZoneOf reported a zone that was never registered")
	}
	if _, ok := network.Coverage("zone-a"); ok {
		t.Fatal("Coverage reported a zone that was never registered")
	}
	if got := network.ZonesCoveredBy("relay-a"); len(got) != 0 {
		t.Fatalf("ZonesCoveredBy(relay-a) = %+v, want no zones", got)
	}
	stats := network.Stats()
	if stats.Relays != 0 || stats.Links != 0 || stats.Zones != 0 || stats.Activations != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty network at generation 1", stats)
	}
	relay := addRelay(t, network, "relay-a", 20, "band-a")
	if relay.RelayID != "relay-a" || relay.Radius != 20 || relay.Band != "band-a" || relay.Active || relay.Generation != 1 {
		t.Fatalf("AddRelay = %+v, want a fresh relay at generation 1", relay)
	}
	if got := network.Revision(); got != 1 {
		t.Fatalf("Revision() after AddRelay = %d, want 1", got)
	}
	stored, ok := network.Relay("relay-a")
	if !ok || stored.Radius != 20 || stored.Band != "band-a" || len(stored.Links) != 0 {
		t.Fatalf("Relay(relay-a) = %+v/%v, want the registered relay", stored, ok)
	}
	stats = network.Stats()
	if stats.Relays != 1 || stats.Generation != 1 || stats.Revision != 1 {
		t.Fatalf("Stats() = %+v, want one relay at revision 1", stats)
	}
}

func TestConfigureAppliesBoundsAndAdvancesGeneration(t *testing.T) {
	network := newRelayNetwork(t, testRelayConfig())
	addRelay(t, network, "relay-a", 20, "band-a")
	addRelay(t, network, "relay-b", 15, "band-a")
	wider := impl.RelayConfig{MaxRelays: 16, MaxLinks: 12, MaxZones: 10, SweepBudget: 8}
	if err := network.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := network.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := network.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := network.Revision(); got != 3 {
		t.Fatalf("Revision() = %d, want 3", got)
	}
	if got := network.Relays(); len(got) != 2 {
		t.Fatalf("Relays() = %+v, want the two relays preserved", got)
	}
	narrower := impl.RelayConfig{MaxRelays: 1, MaxLinks: 1, MaxZones: 1, SweepBudget: 2}
	if err := network.Configure(narrower); err != nil {
		t.Fatalf("Configure narrower: %v", err)
	}
	if got := network.Config(); got != narrower {
		t.Fatalf("Config() = %+v, want %+v", got, narrower)
	}
	if got := network.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3", got)
	}
	if _, err := network.AddRelay("relay-c", 10, "band-a"); !errors.Is(err, impl.ErrRelayLimit) {
		t.Fatalf("AddRelay beyond the narrowed relay bound = %v, want ErrRelayLimit", err)
	}
	if got := network.Relays(); len(got) != 2 {
		t.Fatalf("Relays() = %+v, want the two relays kept after the narrowed bound", got)
	}
	stats := network.Stats()
	if stats.Rejected != 1 || stats.Relays != 2 || stats.Generation != 3 {
		t.Fatalf("Stats() = %+v, want two relays and one rejection", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testRelayConfig()
	network := newRelayNetwork(t, cfg)
	cases := []struct {
		name string
		cfg  impl.RelayConfig
	}{
		{"zero relays", impl.RelayConfig{MaxRelays: 0, MaxLinks: 4, MaxZones: 4, SweepBudget: 2}},
		{"negative links", impl.RelayConfig{MaxRelays: 4, MaxLinks: -1, MaxZones: 4, SweepBudget: 2}},
		{"zero zones", impl.RelayConfig{MaxRelays: 4, MaxLinks: 4, MaxZones: 0, SweepBudget: 2}},
		{"zero sweep budget", impl.RelayConfig{MaxRelays: 4, MaxLinks: 4, MaxZones: 4, SweepBudget: 0}},
		{"negative sweep budget", impl.RelayConfig{MaxRelays: 4, MaxLinks: 4, MaxZones: 4, SweepBudget: -2}},
	}
	for _, testCase := range cases {
		if err := network.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := network.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := network.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if got := network.Revision(); got != 0 {
		t.Fatalf("Revision() after rejected configurations = %d, want 0", got)
	}
	wider := cfg
	wider.SweepBudget = 8
	if err := network.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := network.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := network.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	stats := network.Stats()
	if stats.Rejected != 5 {
		t.Fatalf("Stats().Rejected = %d, want five rejected configurations", stats.Rejected)
	}
}

func TestAddRelaysLinksAndZones(t *testing.T) {
	network := newRelayNetwork(t, testRelayConfig())
	first := addRelay(t, network, "relay-a", 20, "band-a")
	second := addRelay(t, network, "relay-b", 15, "band-a")
	third := addRelay(t, network, "relay-c", 10, "band-b")
	if first.Generation != 1 || second.Generation != 1 || third.Generation != 1 {
		t.Fatalf("relay generations = %d/%d/%d, want all at generation 1", first.Generation, second.Generation, third.Generation)
	}
	relays := network.Relays()
	if len(relays) != 3 || relays[0].RelayID != "relay-a" || relays[1].RelayID != "relay-b" || relays[2].RelayID != "relay-c" {
		t.Fatalf("Relays() = %+v, want ascending identifiers", relays)
	}
	zoneOne := addZone(t, network, "zone-1", "band-a", 10)
	zoneTwo := addZone(t, network, "zone-2", "band-a", 20)
	addZone(t, network, "zone-3", "band-b", 5)
	if zoneOne.Required != 10 || zoneTwo.Required != 20 || zoneOne.Generation != 1 {
		t.Fatalf("AddZone = %+v and %+v, want the registered requirements", zoneOne, zoneTwo)
	}
	if got := network.Zones(); len(got) != 3 || got[0].ZoneID != "zone-1" || got[2].ZoneID != "zone-3" {
		t.Fatalf("Zones() = %+v, want ascending identifiers", got)
	}
	link := linkRelays(t, network, "link-1", "relay-a", "relay-b")
	if link.LinkID != "link-1" || link.A != "relay-a" || link.B != "relay-b" || link.Generation != 1 {
		t.Fatalf("Link = %+v, want the first link at generation 1", link)
	}
	if got := network.Generation(); got != 2 {
		t.Fatalf("Generation() after the link = %d, want 2", got)
	}
	if got := network.Revision(); got != 7 {
		t.Fatalf("Revision() = %d, want 7 after three relays, three zones and one link", got)
	}
	if _, err := network.Link("link-2", "relay-b", "relay-c", network.Generation()); !errors.Is(err, impl.ErrBandConflict) {
		t.Fatalf("Link across bands = %v, want ErrBandConflict", err)
	}
	left, ok := network.Relay("relay-a")
	if !ok || len(left.Links) != 1 || left.Links[0] != "link-1" {
		t.Fatalf("Relay(relay-a) = %+v/%v, want link-1", left, ok)
	}
	right, ok := network.Relay("relay-b")
	if !ok || len(right.Links) != 1 || right.Links[0] != "link-1" {
		t.Fatalf("Relay(relay-b) = %+v/%v, want link-1", right, ok)
	}
	if got := network.Links(); len(got) != 1 || got[0].LinkID != "link-1" {
		t.Fatalf("Links() = %+v, want link-1 only", got)
	}
	coverage, ok := network.Coverage("zone-1")
	if !ok || coverage.Covered || len(coverage.Relays) != 0 || coverage.Required != 10 || coverage.Band != "band-a" {
		t.Fatalf("Coverage(zone-1) = %+v/%v, want an uncovered zone before activation", coverage, ok)
	}
	stats := network.Stats()
	if stats.Relays != 3 || stats.Links != 1 || stats.Zones != 3 || stats.Active != 0 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want three relays, one link and one rejection", stats)
	}
}

func TestActivatePowersChainAndCoverage(t *testing.T) {
	network := newRelayNetwork(t, testRelayConfig())
	addRelay(t, network, "relay-1", 20, "band-a")
	addRelay(t, network, "relay-2", 15, "band-a")
	addRelay(t, network, "relay-3", 10, "band-b")
	addZone(t, network, "zone-a", "band-a", 10)
	addZone(t, network, "zone-b", "band-a", 20)
	addZone(t, network, "zone-c", "band-b", 5)
	linkRelays(t, network, "link-1", "relay-1", "relay-2")
	root := activateRelay(t, network, "relay-1")
	if root.Uplink != "" || root.Zones != 2 || root.Generation != 2 || root.Revision != 8 {
		t.Fatalf("Activate(relay-1) = %+v, want a root relay covering two zones at revision 8", root)
	}
	first, ok := network.Coverage("zone-a")
	if !ok || !first.Covered || len(first.Relays) != 1 || first.Relays[0] != "relay-1" {
		t.Fatalf("Coverage(zone-a) = %+v/%v, want relay-1", first, ok)
	}
	if got := network.ZonesCoveredBy("relay-1"); len(got) != 2 || got[0] != "zone-a" || got[1] != "zone-b" {
		t.Fatalf("ZonesCoveredBy(relay-1) = %+v, want zone-a and zone-b", got)
	}
	ticket, err := network.BeginActivate("relay-2", network.Generation())
	if err != nil {
		t.Fatalf("BeginActivate(relay-2): %v", err)
	}
	if ticket.RelayID != "relay-2" || ticket.Uplink != "relay-1" || ticket.Generation != 2 {
		t.Fatalf("BeginActivate(relay-2) = %+v, want an uplink to relay-1 at generation 2", ticket)
	}
	report, err := network.CommitActivate(ticket)
	if err != nil {
		t.Fatalf("CommitActivate: %v", err)
	}
	if report.Uplink != "relay-1" || report.Zones != 1 || report.Revision != 9 || report.Generation != 2 {
		t.Fatalf("CommitActivate = %+v, want one covered zone at revision 9", report)
	}
	shared, ok := network.Coverage("zone-a")
	if !ok || len(shared.Relays) != 2 || shared.Relays[0] != "relay-1" || shared.Relays[1] != "relay-2" {
		t.Fatalf("Coverage(zone-a) = %+v/%v, want both active relays", shared, ok)
	}
	third := activateRelay(t, network, "relay-3")
	if third.Revision != 10 || third.Zones != 1 {
		t.Fatalf("Activate(relay-3) = %+v, want revision 10 and one zone", third)
	}
	cBand, ok := network.Coverage("zone-c")
	if !ok || !cBand.Covered || len(cBand.Relays) != 1 || cBand.Relays[0] != "relay-3" {
		t.Fatalf("Coverage(zone-c) = %+v/%v, want relay-3", cBand, ok)
	}
	deactivated, err := network.Deactivate("relay-2", network.Generation())
	if err != nil {
		t.Fatalf("Deactivate(relay-2): %v", err)
	}
	if deactivated.Zones != 1 || deactivated.Revision != 11 {
		t.Fatalf("Deactivate(relay-2) = %+v, want one zone released at revision 11", deactivated)
	}
	back, ok := network.Coverage("zone-a")
	if !ok || len(back.Relays) != 1 || back.Relays[0] != "relay-1" {
		t.Fatalf("Coverage(zone-a) after deactivation = %+v/%v, want relay-1 only", back, ok)
	}
	if got := network.ZonesCoveredBy("relay-2"); len(got) != 0 {
		t.Fatalf("ZonesCoveredBy(relay-2) = %+v, want no zones", got)
	}
	stats := network.Stats()
	if stats.Activations != 3 || stats.Deactivations != 1 || stats.Active != 2 || stats.CoveredZones != 3 {
		t.Fatalf("Stats() = %+v, want three activations and two active relays", stats)
	}
}

func TestTwoPhaseActivationCommitsAtomically(t *testing.T) {
	network := newRelayNetwork(t, testRelayConfig())
	addRelay(t, network, "relay-9", 10, "band-a")
	addZone(t, network, "zone-1", "band-a", 10)
	ticket, err := network.BeginActivate("relay-9", network.Generation())
	if err != nil {
		t.Fatalf("BeginActivate: %v", err)
	}
	if ticket.Generation != 1 || ticket.Uplink != "" || ticket.Revision != 2 {
		t.Fatalf("BeginActivate = %+v, want generation 1 at revision 2", ticket)
	}
	staged, ok := network.Relay("relay-9")
	if !ok || staged.Active {
		t.Fatalf("Relay(relay-9) after staging = %+v/%v, want an inactive relay", staged, ok)
	}
	if got := network.Revision(); got != 2 {
		t.Fatalf("Revision() after staging = %d, want 2", got)
	}
	report, err := network.CommitActivate(ticket)
	if err != nil {
		t.Fatalf("CommitActivate: %v", err)
	}
	if report.RelayID != "relay-9" || report.Revision != 3 || report.Zones != 1 {
		t.Fatalf("CommitActivate = %+v, want one covered zone at revision 3", report)
	}
	if err := network.AbortActivate(ticket); !errors.Is(err, impl.ErrTicketUsed) {
		t.Fatalf("AbortActivate after commit = %v, want ErrTicketUsed", err)
	}
	if _, err := network.BeginActivate("relay-9", network.Generation()); !errors.Is(err, impl.ErrAlreadyActive) {
		t.Fatalf("BeginActivate on an active relay = %v, want ErrAlreadyActive", err)
	}
	if _, err := network.Deactivate("relay-9", network.Generation()); err != nil {
		t.Fatalf("Deactivate: %v", err)
	}
	second, err := network.BeginActivate("relay-9", network.Generation())
	if err != nil {
		t.Fatalf("BeginActivate second: %v", err)
	}
	if err := network.AbortActivate(second); err != nil {
		t.Fatalf("AbortActivate: %v", err)
	}
	if _, err := network.CommitActivate(second); !errors.Is(err, impl.ErrTicketUsed) {
		t.Fatalf("CommitActivate after abort = %v, want ErrTicketUsed", err)
	}
	third, err := network.BeginActivate("relay-9", network.Generation())
	if err != nil {
		t.Fatalf("BeginActivate third: %v", err)
	}
	if _, err := network.CommitActivate(third); err != nil {
		t.Fatalf("CommitActivate third: %v", err)
	}
	stats := network.Stats()
	if stats.Activations != 2 || stats.Deactivations != 1 || stats.Rejected != 3 || stats.Revision != 5 {
		t.Fatalf("Stats() = %+v, want two activations, one deactivation and three rejections", stats)
	}
}

func TestDestroyRelayRemovesChain(t *testing.T) {
	network := newRelayNetwork(t, testRelayConfig())
	addRelay(t, network, "relay-1", 20, "band-a")
	addRelay(t, network, "relay-2", 15, "band-a")
	addRelay(t, network, "relay-3", 10, "band-a")
	linkRelays(t, network, "link-1", "relay-1", "relay-2")
	linkRelays(t, network, "link-2", "relay-2", "relay-3")
	activateRelay(t, network, "relay-1")
	activateRelay(t, network, "relay-2")
	activateRelay(t, network, "relay-3")
	removed, err := network.DestroyRelay("relay-2", network.Generation())
	if err != nil {
		t.Fatalf("DestroyRelay(relay-2): %v", err)
	}
	if removed.RelayID != "relay-2" || !removed.Active {
		t.Fatalf("DestroyRelay = %+v, want the active relay that was removed", removed)
	}
	if _, ok := network.Relay("relay-2"); ok {
		t.Fatal("Relay(relay-2) reported a destroyed relay")
	}
	if _, ok := network.LinkOf("link-1"); ok {
		t.Fatal("LinkOf(link-1) reported a link of the destroyed relay")
	}
	if _, ok := network.LinkOf("link-2"); ok {
		t.Fatal("LinkOf(link-2) reported a link of the destroyed relay")
	}
	if got := network.Relays(); len(got) != 2 || got[0].RelayID != "relay-1" || got[1].RelayID != "relay-3" {
		t.Fatalf("Relays() = %+v, want relay-1 and relay-3", got)
	}
	if got := network.Links(); len(got) != 0 {
		t.Fatalf("Links() = %+v, want no links", got)
	}
	survivor, ok := network.Relay("relay-3")
	if !ok || !survivor.Active {
		t.Fatalf("Relay(relay-3) = %+v/%v, want the latched active relay", survivor, ok)
	}
	if _, err := network.DestroyRelay("relay-x", network.Generation()); !errors.Is(err, impl.ErrRelayUnknown) {
		t.Fatalf("DestroyRelay on an unknown relay = %v, want ErrRelayUnknown", err)
	}
	if _, err := network.DestroyRelay("relay-1", 3); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("DestroyRelay with a stale generation = %v, want ErrStaleGeneration", err)
	}
	stats := network.Stats()
	if stats.Destroys != 1 || stats.Links != 0 || stats.Relays != 2 || stats.Activations != 3 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one destruction, two relays and two rejections", stats)
	}
}

func TestLinkRejectsInvalidEndpoints(t *testing.T) {
	network := newRelayNetwork(t, testRelayConfig())
	addRelay(t, network, "relay-1", 20, "band-a")
	addRelay(t, network, "relay-2", 15, "band-a")
	addRelay(t, network, "relay-3", 10, "band-b")
	addRelay(t, network, "relay-4", 10, "band-a")
	linkRelays(t, network, "link-1", "relay-1", "relay-2")
	generation := network.Generation()
	if _, err := network.Link("", "relay-1", "relay-2", generation); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Link with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := network.Link("link-2", "", "relay-2", generation); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Link with an empty endpoint = %v, want ErrInvalidArgument", err)
	}
	if _, err := network.Link("link-2", "relay-1", "relay-1", generation); !errors.Is(err, impl.ErrLinkEndpoints) {
		t.Fatalf("Link from a relay to itself = %v, want ErrLinkEndpoints", err)
	}
	if _, err := network.Link("link-2", "relay-1", "relay-x", generation); !errors.Is(err, impl.ErrRelayUnknown) {
		t.Fatalf("Link to an unknown relay = %v, want ErrRelayUnknown", err)
	}
	if _, err := network.Link("link-1", "relay-1", "relay-2", generation); !errors.Is(err, impl.ErrLinkExists) {
		t.Fatalf("Link with a used identifier = %v, want ErrLinkExists", err)
	}
	if _, err := network.Link("link-2", "relay-1", "relay-2", generation); !errors.Is(err, impl.ErrLinkPair) {
		t.Fatalf("Link on an existing pair = %v, want ErrLinkPair", err)
	}
	if _, err := network.Link("link-2", "relay-1", "relay-3", generation); !errors.Is(err, impl.ErrBandConflict) {
		t.Fatalf("Link across bands = %v, want ErrBandConflict", err)
	}
	if _, err := network.Link("link-2", "relay-1", "relay-4", 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Link with a stale generation = %v, want ErrStaleGeneration", err)
	}
	if _, err := network.Link("link-2", "relay-1", "relay-4", generation); err != nil {
		t.Fatalf("Link within the bounds: %v", err)
	}
	if got := network.Links(); len(got) != 2 || got[0].LinkID != "link-1" || got[1].LinkID != "link-2" {
		t.Fatalf("Links() = %+v, want link-1 and link-2", got)
	}
	stats := network.Stats()
	if stats.Links != 2 || stats.Rejected != 8 || stats.LinksMade != 2 {
		t.Fatalf("Stats() = %+v, want two links and eight rejections", stats)
	}
}

func TestZoneRegistrationRejectsInvalidInput(t *testing.T) {
	network := newRelayNetwork(t, testRelayConfig())
	addZone(t, network, "zone-1", "band-a", 10)
	if _, err := network.AddZone("", "band-a", 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddZone with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := network.AddZone("zone-2", "", 10); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddZone with an empty band = %v, want ErrInvalidArgument", err)
	}
	if _, err := network.AddZone("zone-2", "band-a", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddZone with a zero requirement = %v, want ErrInvalidArgument", err)
	}
	if _, err := network.AddZone("zone-2", "band-a", -5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("AddZone with a negative requirement = %v, want ErrInvalidArgument", err)
	}
	if _, err := network.AddZone("zone-1", "band-a", 10); !errors.Is(err, impl.ErrZoneExists) {
		t.Fatalf("duplicate AddZone = %v, want ErrZoneExists", err)
	}
	if _, err := network.RemoveZone(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RemoveZone with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := network.RemoveZone("zone-x"); !errors.Is(err, impl.ErrZoneUnknown) {
		t.Fatalf("RemoveZone on an unknown zone = %v, want ErrZoneUnknown", err)
	}
	addZone(t, network, "zone-2", "band-b", 5)
	if _, err := network.RemoveZone("zone-1"); err != nil {
		t.Fatalf("RemoveZone(zone-1): %v", err)
	}
	if got := network.Zones(); len(got) != 1 || got[0].ZoneID != "zone-2" {
		t.Fatalf("Zones() = %+v, want zone-2 only", got)
	}
	stats := network.Stats()
	if stats.Zones != 1 || stats.Rejected != 7 {
		t.Fatalf("Stats() = %+v, want one zone and seven rejections", stats)
	}
}

func TestRelayAndZoneCapacity(t *testing.T) {
	cfg := impl.RelayConfig{MaxRelays: 3, MaxLinks: 1, MaxZones: 2, SweepBudget: 2}
	network := newRelayNetwork(t, cfg)
	addRelay(t, network, "relay-1", 20, "band-a")
	addRelay(t, network, "relay-2", 15, "band-a")
	addRelay(t, network, "relay-3", 10, "band-a")
	if _, err := network.AddRelay("relay-4", 10, "band-a"); !errors.Is(err, impl.ErrRelayLimit) {
		t.Fatalf("AddRelay beyond the relay bound = %v, want ErrRelayLimit", err)
	}
	addZone(t, network, "zone-1", "band-a", 10)
	addZone(t, network, "zone-2", "band-a", 15)
	if _, err := network.AddZone("zone-3", "band-a", 5); !errors.Is(err, impl.ErrZoneLimit) {
		t.Fatalf("AddZone beyond the zone bound = %v, want ErrZoneLimit", err)
	}
	linkRelays(t, network, "link-1", "relay-1", "relay-2")
	if _, err := network.Link("link-2", "relay-1", "relay-3", network.Generation()); !errors.Is(err, impl.ErrLinkLimit) {
		t.Fatalf("Link beyond the link bound = %v, want ErrLinkLimit", err)
	}
	if _, err := network.DestroyRelay("relay-2", network.Generation()); err != nil {
		t.Fatalf("DestroyRelay(relay-2): %v", err)
	}
	if _, err := network.AddRelay("relay-4", 10, "band-a"); err != nil {
		t.Fatalf("AddRelay after freeing a relay: %v", err)
	}
	if _, err := network.Link("link-2", "relay-1", "relay-3", network.Generation()); err != nil {
		t.Fatalf("Link after freeing a link: %v", err)
	}
	if got := network.Relays(); len(got) != 3 {
		t.Fatalf("Relays() = %+v, want three relays", got)
	}
	if got := network.Links(); len(got) != 1 || got[0].LinkID != "link-2" {
		t.Fatalf("Links() = %+v, want link-2", got)
	}
	stats := network.Stats()
	if stats.Relays != 3 || stats.Links != 1 || stats.Zones != 2 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want three relays, one link and three rejections", stats)
	}
}

func TestSweepRespectsBudget(t *testing.T) {
	cfg := impl.RelayConfig{MaxRelays: 4, MaxLinks: 4, MaxZones: 40, SweepBudget: 4}
	network := newRelayNetwork(t, cfg)
	for i := 0; i < 24; i++ {
		addZone(t, network, fmt.Sprintf("zone-%02d", i), "band-a", 10)
	}
	if got := network.SweepPending(); got != 24 {
		t.Fatalf("SweepPending() = %d, want 24", got)
	}
	examined := 0
	passes := 0
	for network.SweepPending() > 0 && passes < 10 {
		report, err := network.Sweep()
		if err != nil {
			t.Fatalf("Sweep pass %d: %v", passes, err)
		}
		if report.Examined < 1 || report.Examined > cfg.SweepBudget {
			t.Fatalf("Sweep pass %d examined %d zones, want between 1 and %d", passes, report.Examined, cfg.SweepBudget)
		}
		if report.BudgetLeft != cfg.SweepBudget-report.Examined {
			t.Fatalf("Sweep pass %d budget left = %d, want %d", passes, report.BudgetLeft, cfg.SweepBudget-report.Examined)
		}
		if report.Remaining != network.SweepPending() {
			t.Fatalf("Sweep pass %d remaining = %d, want %d", passes, report.Remaining, network.SweepPending())
		}
		if report.Generation != 1 {
			t.Fatalf("Sweep pass %d generation = %d, want 1", passes, report.Generation)
		}
		examined += report.Examined
		passes++
	}
	if examined != 24 || passes != 6 || network.SweepPending() != 0 {
		t.Fatalf("swept %d zones over %d passes with %d pending, want 24 over 6 with none pending", examined, passes, network.SweepPending())
	}
	if got := network.Revision(); got != 24 {
		t.Fatalf("Revision() after sweeping = %d, want 24", got)
	}
	stats := network.Stats()
	if stats.Sweeps != 6 || stats.Zones != 24 {
		t.Fatalf("Stats() = %+v, want six sweep passes over 24 zones", stats)
	}
	empty, err := network.Sweep()
	if err != nil {
		t.Fatalf("empty Sweep: %v", err)
	}
	if empty.Examined != 0 || empty.Repaired != 0 || empty.Remaining != 0 || empty.BudgetLeft != cfg.SweepBudget {
		t.Fatalf("empty Sweep = %+v, want no work", empty)
	}
}

func TestSnapshotRoundTripKeepsCoverage(t *testing.T) {
	cfg := testRelayConfig()
	network := newRelayNetwork(t, cfg)
	addRelay(t, network, "relay-1", 20, "band-a")
	addRelay(t, network, "relay-2", 15, "band-a")
	addZone(t, network, "zone-1", "band-a", 10)
	addZone(t, network, "zone-2", "band-a", 20)
	linkRelays(t, network, "link-1", "relay-1", "relay-2")
	activateRelay(t, network, "relay-1")
	ticket, err := network.BeginActivate("relay-2", network.Generation())
	if err != nil {
		t.Fatalf("BeginActivate(relay-2): %v", err)
	}
	if _, err := network.CommitActivate(ticket); err != nil {
		t.Fatalf("CommitActivate: %v", err)
	}
	if got := network.Revision(); got != 7 {
		t.Fatalf("Revision() before snapshot = %d, want 7", got)
	}
	data, err := network.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewRelayNetwork(impl.RelayConfig{MaxRelays: 1, MaxLinks: 1, MaxZones: 1, SweepBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != 2 {
		t.Fatalf("Generation() after restore = %d, want 2", got)
	}
	if got := fresh.Revision(); got != 7 {
		t.Fatalf("Revision() after restore = %d, want 7", got)
	}
	if got := fresh.Relays(); len(got) != 2 || got[0].RelayID != "relay-1" || got[1].RelayID != "relay-2" {
		t.Fatalf("Relays() after restore = %+v, want the two relays", got)
	}
	if got := fresh.Links(); len(got) != 1 || got[0].LinkID != "link-1" {
		t.Fatalf("Links() after restore = %+v, want link-1", got)
	}
	if got := fresh.Zones(); len(got) != 2 {
		t.Fatalf("Zones() after restore = %+v, want the two zones", got)
	}
	if got := fresh.SweepPending(); got != 0 {
		t.Fatalf("SweepPending() after restore = %d, want 0", got)
	}
	shared, ok := fresh.Coverage("zone-1")
	if !ok || !shared.Covered || len(shared.Relays) != 2 || shared.Relays[0] != "relay-1" || shared.Relays[1] != "relay-2" {
		t.Fatalf("Coverage(zone-1) after restore = %+v/%v, want both relays", shared, ok)
	}
	exclusive, ok := fresh.Coverage("zone-2")
	if !ok || !exclusive.Covered || len(exclusive.Relays) != 1 || exclusive.Relays[0] != "relay-1" {
		t.Fatalf("Coverage(zone-2) after restore = %+v/%v, want relay-1", exclusive, ok)
	}
	if got := fresh.ZonesCoveredBy("relay-2"); len(got) != 1 || got[0] != "zone-1" {
		t.Fatalf("ZonesCoveredBy(relay-2) after restore = %+v, want zone-1", got)
	}
	if _, err := fresh.Deactivate("relay-2", fresh.Generation()); err != nil {
		t.Fatalf("Deactivate after restore: %v", err)
	}
	if _, err := fresh.Activate("relay-2", fresh.Generation()); err != nil {
		t.Fatalf("Activate after restore: %v", err)
	}
	stats := fresh.Stats()
	if stats.Activations != 3 || stats.Deactivations != 1 || stats.Relays != 2 || stats.CoveredZones != 2 {
		t.Fatalf("Stats() after restore = %+v, want three activations and one deactivation", stats)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	network := newRelayNetwork(t, testRelayConfig())
	addRelay(t, network, "relay-1", 10, "band-a")
	addZone(t, network, "zone-1", "band-a", 10)
	good, err := network.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-relay-network-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := network.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := network.Relays(); len(got) != 1 {
			t.Fatalf("Relays() after rejected payload %d = %+v, want the live relay", i, got)
		}
		if got := network.Zones(); len(got) != 1 {
			t.Fatalf("Zones() after rejected payload %d = %+v, want the live zone", i, got)
		}
		if got := network.Generation(); got != 1 {
			t.Fatalf("Generation() after rejected payload %d = %d, want 1", i, got)
		}
		if got := network.Revision(); got != 2 {
			t.Fatalf("Revision() after rejected payload %d = %d, want 2", i, got)
		}
	}
	next := addRelay(t, network, "relay-2", 10, "band-a")
	if next.RelayID != "relay-2" || next.Radius != 10 {
		t.Fatalf("AddRelay after rejected payloads = %+v, want a fresh relay", next)
	}
	stats := network.Stats()
	if stats.Relays != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() after rejected payloads = %+v, want the live network untouched", stats)
	}
}

func TestActivationRejectsBrokenChainAndStaleGeneration(t *testing.T) {
	network := newRelayNetwork(t, testRelayConfig())
	addRelay(t, network, "relay-1", 20, "band-a")
	addRelay(t, network, "relay-2", 15, "band-a")
	linkRelays(t, network, "link-1", "relay-1", "relay-2")
	if _, err := network.Activate("relay-2", network.Generation()); !errors.Is(err, impl.ErrChainUnpowered) {
		t.Fatalf("Activate(relay-2) before its uplink = %v, want ErrChainUnpowered", err)
	}
	if _, err := network.Activate("", network.Generation()); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Activate with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	if _, err := network.Activate("relay-x", network.Generation()); !errors.Is(err, impl.ErrRelayUnknown) {
		t.Fatalf("Activate on an unknown relay = %v, want ErrRelayUnknown", err)
	}
	if _, err := network.BeginActivate("relay-1", 1); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("BeginActivate with a stale generation = %v, want ErrStaleGeneration", err)
	}
	ticket, err := network.BeginActivate("relay-1", network.Generation())
	if err != nil {
		t.Fatalf("BeginActivate(relay-1): %v", err)
	}
	if _, err := network.CommitActivate(ticket); err != nil {
		t.Fatalf("CommitActivate(relay-1): %v", err)
	}
	if _, err := network.BeginActivate("relay-1", network.Generation()); !errors.Is(err, impl.ErrAlreadyActive) {
		t.Fatalf("BeginActivate on an active relay = %v, want ErrAlreadyActive", err)
	}
	second, err := network.BeginActivate("relay-2", network.Generation())
	if err != nil {
		t.Fatalf("BeginActivate(relay-2): %v", err)
	}
	if _, err := network.CommitActivate(second); err != nil {
		t.Fatalf("CommitActivate(relay-2): %v", err)
	}
	stats := network.Stats()
	if stats.Activations != 2 || stats.Rejected != 5 {
		t.Fatalf("Stats() = %+v, want two activations and five rejections", stats)
	}
}

func TestParallelActivateSeparateChains(t *testing.T) {
	cfg := impl.RelayConfig{MaxRelays: 12, MaxLinks: 6, MaxZones: 6, SweepBudget: 4}
	network := newRelayNetwork(t, cfg)
	for i := 0; i < 6; i++ {
		addRelay(t, network, fmt.Sprintf("relay-%d", i), 10, "band-a")
		addZone(t, network, fmt.Sprintf("zone-%d", i), "band-a", 10)
	}
	generation := network.Generation()
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			relayID := fmt.Sprintf("relay-%d", index)
			if _, err := network.Activate(relayID, generation); err != nil {
				failures <- fmt.Errorf("Activate(%s): %w", relayID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel activation: %v", err)
	}
	if got := network.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 after activations", got)
	}
	if got := network.Revision(); got != 18 {
		t.Fatalf("Revision() = %d, want 18 after six relays, six zones and six activations", got)
	}
	for i := 0; i < 6; i++ {
		relayID := fmt.Sprintf("relay-%d", i)
		relay, ok := network.Relay(relayID)
		if !ok || !relay.Active {
			t.Fatalf("Relay(%s) = %+v/%v, want an active relay", relayID, relay, ok)
		}
		coverage, ok := network.Coverage(fmt.Sprintf("zone-%d", i))
		if !ok || !coverage.Covered || len(coverage.Relays) != 1 || coverage.Relays[0] != relayID {
			t.Fatalf("Coverage(zone-%d) = %+v/%v, want %s", i, coverage, ok, relayID)
		}
	}
	stats := network.Stats()
	if stats.Activations != 6 || stats.Active != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six active relays and no rejections", stats)
	}
}
