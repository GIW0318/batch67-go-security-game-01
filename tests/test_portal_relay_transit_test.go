package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-portal-relay-transit"
)

func testPortalConfig() impl.PortalConfig {
	return impl.PortalConfig{
		MaxPortals:     8,
		MaxEntities:    8,
		MaxCredentials: 16,
		SweepBudget:    4,
	}
}

func newPortalLedger(t *testing.T, cfg impl.PortalConfig) *impl.PortalRelayLedger {
	t.Helper()
	return impl.NewPortalRelayLedger(cfg)
}

func pairPortal(t *testing.T, ledger *impl.PortalRelayLedger, portalID, from, to string) impl.PortalLink {
	t.Helper()
	link, err := ledger.Pair(portalID, from, to)
	if err != nil {
		t.Fatalf("Pair(%s, %s, %s): %v", portalID, from, to, err)
	}
	return link
}

func relinkPortal(t *testing.T, ledger *impl.PortalRelayLedger, portalID, to string) impl.PortalLink {
	t.Helper()
	link, err := ledger.Relink(portalID, to)
	if err != nil {
		t.Fatalf("Relink(%s, %s): %v", portalID, to, err)
	}
	return link
}

func issueTransit(t *testing.T, ledger *impl.PortalRelayLedger, entityID, portalID string) impl.TransitCredential {
	t.Helper()
	cred, err := ledger.IssueTransit(entityID, portalID)
	if err != nil {
		t.Fatalf("IssueTransit(%s, %s): %v", entityID, portalID, err)
	}
	return cred
}

func transitEntity(t *testing.T, ledger *impl.PortalRelayLedger, entityID, portalID string, cred impl.TransitCredential) impl.PortalTransit {
	t.Helper()
	moved, err := ledger.Transit(entityID, portalID, cred)
	if err != nil {
		t.Fatalf("Transit(%s, %s): %v", entityID, portalID, err)
	}
	return moved
}

func endpointOf(t *testing.T, ledger *impl.PortalRelayLedger, entityID string) string {
	t.Helper()
	anchor, ok := ledger.Endpoint(entityID)
	if !ok {
		t.Fatalf("Endpoint(%s) reported an untracked body", entityID)
	}
	return anchor
}

func TestNewPortalLedgerStartsEmpty(t *testing.T) {
	cfg := testPortalConfig()
	ledger := newPortalLedger(t, cfg)
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh ledger", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh ledger", got)
	}
	stats := ledger.Stats()
	if stats.Portals != 0 || stats.Active != 0 || stats.Entities != 0 || stats.Credentials != 0 || stats.Transits != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	if got := ledger.Links(); len(got) != 0 {
		t.Fatalf("Links() = %+v, want no links", got)
	}
	if _, ok := ledger.Link("portal-a"); ok {
		t.Fatal("Link reported a portal that was never paired")
	}
	if _, ok := ledger.Entity("entity-a"); ok {
		t.Fatal("Entity reported a body that was never tracked")
	}
	if _, ok := ledger.Endpoint("entity-a"); ok {
		t.Fatal("Endpoint reported an anchor for an untracked body")
	}
	if got := ledger.CredentialCount(); got != 0 {
		t.Fatalf("CredentialCount() = %d, want 0", got)
	}
	if got := ledger.Credentials(); len(got) != 0 {
		t.Fatalf("Credentials() = %+v, want none", got)
	}
	if got := ledger.EntitiesAt("anchor-a"); len(got) != 0 {
		t.Fatalf("EntitiesAt(anchor-a) = %+v, want none", got)
	}
	link := pairPortal(t, ledger, "portal-a", "anchor-a", "anchor-b")
	if link.PortalID != "portal-a" || link.From != "anchor-a" || link.To != "anchor-b" || link.Generation != 1 || !link.Active {
		t.Fatalf("Pair = %+v, want an active link at generation 1", link)
	}
	if got := ledger.Revision(); got != 1 {
		t.Fatalf("Revision() after the first pairing = %d, want 1", got)
	}
	if got := ledger.Links(); len(got) != 1 || got[0].PortalID != "portal-a" {
		t.Fatalf("Links() = %+v, want portal-a only", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testPortalConfig()
	ledger := newPortalLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.PortalConfig
	}{
		{"zero portals", impl.PortalConfig{MaxPortals: 0, MaxEntities: 2, MaxCredentials: 2, SweepBudget: 2}},
		{"negative entities", impl.PortalConfig{MaxPortals: 2, MaxEntities: -1, MaxCredentials: 2, SweepBudget: 2}},
		{"zero credentials", impl.PortalConfig{MaxPortals: 2, MaxEntities: 2, MaxCredentials: 0, SweepBudget: 2}},
		{"negative sweep", impl.PortalConfig{MaxPortals: 2, MaxEntities: 2, MaxCredentials: 2, SweepBudget: -3}},
		{"all zero", impl.PortalConfig{}},
	}
	for _, testCase := range cases {
		if err := ledger.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := ledger.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want %+v", got, cfg)
	}
	if got := ledger.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	wider := cfg
	wider.MaxEntities = 12
	if err := ledger.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := ledger.Generation(); got != 2 {
		t.Fatalf("Generation() after one accepted configuration = %d, want 2", got)
	}
	if got := ledger.Revision(); got != 0 {
		t.Fatalf("Revision() after configuration = %d, want 0", got)
	}
}

func TestConfigureShrinkKeepsRecords(t *testing.T) {
	cfg := testPortalConfig()
	cfg.MaxPortals = 2
	cfg.MaxEntities = 4
	cfg.MaxCredentials = 4
	ledger := newPortalLedger(t, cfg)
	pairPortal(t, ledger, "portal-a", "anchor-a", "anchor-b")
	pairPortal(t, ledger, "portal-b", "anchor-c", "anchor-d")
	first := issueTransit(t, ledger, "entity-a", "portal-a")
	issueTransit(t, ledger, "entity-b", "portal-b")
	tight := cfg
	tight.MaxPortals = 1
	tight.MaxCredentials = 1
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Links(); len(got) != 2 {
		t.Fatalf("Links() after shrinking = %+v, want both links preserved", got)
	}
	if got := ledger.CredentialCount(); got != 2 {
		t.Fatalf("CredentialCount() after shrinking = %d, want 2", got)
	}
	if got := ledger.Stats().Entities; got != 2 {
		t.Fatalf("Stats().Entities after shrinking = %d, want 2", got)
	}
	if _, err := ledger.Pair("portal-c", "anchor-e", "anchor-f"); !errors.Is(err, impl.ErrPortalLimit) {
		t.Fatalf("Pair beyond the shrunk portal bound = %v, want ErrPortalLimit", err)
	}
	if _, err := ledger.IssueTransit("entity-c", "portal-c"); !errors.Is(err, impl.ErrPortalUnknown) {
		t.Fatalf("IssueTransit on an unregistered portal = %v, want ErrPortalUnknown", err)
	}
	if _, err := ledger.IssueTransit("entity-b", "portal-b"); !errors.Is(err, impl.ErrCredentialLimit) {
		t.Fatalf("IssueTransit beyond the shrunk credential bound = %v, want ErrCredentialLimit", err)
	}
	moved := transitEntity(t, ledger, "entity-a", "portal-a", first)
	if moved.To != "anchor-b" {
		t.Fatalf("Transit after shrinking = %+v, want the preserved link", moved)
	}
	stats := ledger.Stats()
	if stats.Portals != 2 || stats.Rejected != 3 || stats.Transits != 1 {
		t.Fatalf("Stats() = %+v, want two portals and one crossing", stats)
	}
}

func TestPairAndRelinkAdvanceLink(t *testing.T) {
	ledger := newPortalLedger(t, testPortalConfig())
	first := pairPortal(t, ledger, "portal-a", "anchor-a", "anchor-b")
	if first.Generation != 1 || !first.Active || first.From != "anchor-a" || first.To != "anchor-b" {
		t.Fatalf("Pair = %+v, want an active first generation link", first)
	}
	generation := ledger.Generation()
	revision := ledger.Revision()
	second := pairPortal(t, ledger, "portal-b", "anchor-c", "anchor-d")
	if second.Generation != 1 || second.To != "anchor-d" {
		t.Fatalf("second Pair = %+v, want a first generation link to anchor-d", second)
	}
	if got := ledger.Generation(); got != generation+1 {
		t.Fatalf("Generation() after the second pairing = %d, want %d", got, generation+1)
	}
	if got := ledger.Revision(); got != revision+1 {
		t.Fatalf("Revision() after the second pairing = %d, want %d", got, revision+1)
	}
	links := ledger.Links()
	if len(links) != 2 || links[0].PortalID != "portal-a" || links[1].PortalID != "portal-b" {
		t.Fatalf("Links() = %+v, want portal-a then portal-b", links)
	}
	generation = ledger.Generation()
	revision = ledger.Revision()
	relinked := relinkPortal(t, ledger, "portal-a", "anchor-e")
	if relinked.Generation != 2 || relinked.From != "anchor-a" || relinked.To != "anchor-e" || !relinked.Active {
		t.Fatalf("Relink = %+v, want generation 2 towards anchor-e", relinked)
	}
	if got := ledger.Generation(); got != generation+1 {
		t.Fatalf("Generation() after the relink = %d, want %d", got, generation+1)
	}
	if got := ledger.Revision(); got != revision+1 {
		t.Fatalf("Revision() after the relink = %d, want %d", got, revision+1)
	}
	stored, ok := ledger.Link("portal-a")
	if !ok || stored.To != "anchor-e" || stored.Generation != 2 {
		t.Fatalf("Link(portal-a) = %+v/%v, want the relinked destination", stored, ok)
	}
	stats := ledger.Stats()
	if stats.Portals != 2 || stats.Active != 2 || stats.Revision != 3 {
		t.Fatalf("Stats() = %+v, want two active portals at revision 3", stats)
	}
}

func TestIssueAndTransitMovesEntity(t *testing.T) {
	ledger := newPortalLedger(t, testPortalConfig())
	pairPortal(t, ledger, "portal-a", "anchor-a", "anchor-b")
	cred := issueTransit(t, ledger, "entity-a", "portal-a")
	if cred.EntityID != "entity-a" || cred.PortalID != "portal-a" || cred.Generation != 1 || cred.Token == 0 || cred.Revision != 2 {
		t.Fatalf("IssueTransit = %+v, want a first generation credential at revision 2", cred)
	}
	stored, ok := ledger.Entity("entity-a")
	if !ok || stored.Anchor != "anchor-a" || stored.Generation != 1 || stored.Transits != 0 {
		t.Fatalf("Entity after the issue = %+v/%v, want the body waiting on anchor-a", stored, ok)
	}
	if got := endpointOf(t, ledger, "entity-a"); got != "anchor-a" {
		t.Fatalf("Endpoint before the crossing = %q, want anchor-a", got)
	}
	moved := transitEntity(t, ledger, "entity-a", "portal-a", cred)
	if moved.From != "anchor-a" || moved.To != "anchor-b" || moved.Generation != 1 || moved.Token != cred.Token {
		t.Fatalf("Transit = %+v, want a crossing from anchor-a to anchor-b", moved)
	}
	if got := endpointOf(t, ledger, "entity-a"); got != "anchor-b" {
		t.Fatalf("Endpoint after the crossing = %q, want anchor-b", got)
	}
	stored, ok = ledger.Entity("entity-a")
	if !ok || stored.Anchor != "anchor-b" || stored.Transits != 1 || stored.PortalID != "portal-a" {
		t.Fatalf("Entity after the crossing = %+v/%v, want one crossing recorded", stored, ok)
	}
	link, ok := ledger.Link("portal-a")
	if !ok || link.Transits != 1 || link.Arrivals != 1 {
		t.Fatalf("Link after the crossing = %+v/%v, want one transit and one arrival", link, ok)
	}
	if got := ledger.CredentialCount(); got != 0 {
		t.Fatalf("CredentialCount() after the crossing = %d, want 0", got)
	}
	stats := ledger.Stats()
	if stats.Entities != 1 || stats.Transits != 1 || stats.Arrivals != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one body and one crossing", stats)
	}
}

func TestListingTracksAnchorsAndBodies(t *testing.T) {
	ledger := newPortalLedger(t, testPortalConfig())
	pairPortal(t, ledger, "portal-a", "anchor-a", "anchor-b")
	pairPortal(t, ledger, "portal-b", "anchor-c", "anchor-d")
	first := issueTransit(t, ledger, "entity-a", "portal-a")
	issueTransit(t, ledger, "entity-b", "portal-b")
	transitEntity(t, ledger, "entity-a", "portal-a", first)
	atA := ledger.EntitiesAt("anchor-a")
	if len(atA) != 0 {
		t.Fatalf("EntitiesAt(anchor-a) = %+v, want the anchor emptied by the crossing", atA)
	}
	atB := ledger.EntitiesAt("anchor-b")
	if len(atB) != 1 || atB[0] != "entity-a" {
		t.Fatalf("EntitiesAt(anchor-b) = %+v, want entity-a", atB)
	}
	atC := ledger.EntitiesAt("anchor-c")
	if len(atC) != 1 || atC[0] != "entity-b" {
		t.Fatalf("EntitiesAt(anchor-c) = %+v, want the waiting body", atC)
	}
	if got := ledger.EntitiesAt("anchor-z"); len(got) != 0 {
		t.Fatalf("EntitiesAt(anchor-z) = %+v, want an unknown anchor to be empty", got)
	}
	entities := ledger.Entities()
	if len(entities) != 2 || entities[0].ID != "entity-a" || entities[1].ID != "entity-b" {
		t.Fatalf("Entities() = %+v, want entity-a then entity-b", entities)
	}
	if entities[0].Anchor != "anchor-b" || entities[1].Anchor != "anchor-c" {
		t.Fatalf("Entities() = %+v, want the anchors each body actually stands on", entities)
	}
	links := ledger.Links()
	if len(links) != 2 || links[0].Arrivals != 1 || links[1].Arrivals != 0 {
		t.Fatalf("Links() = %+v, want arrivals counted per link", links)
	}
	stats := ledger.Stats()
	if stats.Entities != 2 || stats.Credentials != 1 || stats.Transits != 1 {
		t.Fatalf("Stats() = %+v, want two bodies and one held credential", stats)
	}
}

func TestRetireStopsCrossing(t *testing.T) {
	ledger := newPortalLedger(t, testPortalConfig())
	pairPortal(t, ledger, "portal-a", "anchor-a", "anchor-b")
	cred := issueTransit(t, ledger, "entity-a", "portal-a")
	retired, err := ledger.Retire("portal-a")
	if err != nil {
		t.Fatalf("Retire: %v", err)
	}
	if retired.Active {
		t.Fatalf("Retire = %+v, want an inactive link", retired)
	}
	if _, err := ledger.IssueTransit("entity-b", "portal-a"); !errors.Is(err, impl.ErrPortalRetired) {
		t.Fatalf("IssueTransit on a retired portal = %v, want ErrPortalRetired", err)
	}
	if _, err := ledger.Transit("entity-a", "portal-a", cred); !errors.Is(err, impl.ErrPortalRetired) {
		t.Fatalf("Transit on a retired portal = %v, want ErrPortalRetired", err)
	}
	if got := endpointOf(t, ledger, "entity-a"); got != "anchor-a" {
		t.Fatalf("Endpoint after the rejected crossing = %q, want anchor-a", got)
	}
	if _, err := ledger.Pair("portal-a", "anchor-c", "anchor-d"); !errors.Is(err, impl.ErrPortalExists) {
		t.Fatalf("Pair over a retired identifier = %v, want ErrPortalExists", err)
	}
	if got := ledger.CredentialCount(); got != 1 {
		t.Fatalf("CredentialCount() = %d, want the rejected credential still held", got)
	}
	stats := ledger.Stats()
	if stats.Active != 0 || stats.Rejected != 3 || stats.Transits != 0 {
		t.Fatalf("Stats() = %+v, want no active portal and three rejections", stats)
	}
}

func TestPairAndIssueRejectBadIdentifiers(t *testing.T) {
	ledger := newPortalLedger(t, testPortalConfig())
	if _, err := ledger.Pair("", "anchor-a", "anchor-b"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Pair with an empty portal = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Pair("portal-a", "", "anchor-b"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Pair with an empty departure anchor = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Pair("portal-a", "anchor-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Pair with an empty destination anchor = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Pair("portal-a", "anchor-a", "anchor-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Pair with both anchors equal = %v, want ErrInvalidArgument", err)
	}
	pairPortal(t, ledger, "portal-a", "anchor-a", "anchor-b")
	if _, err := ledger.Pair("portal-a", "anchor-a", "anchor-c"); !errors.Is(err, impl.ErrPortalExists) {
		t.Fatalf("duplicate Pair = %v, want ErrPortalExists", err)
	}
	if _, err := ledger.Relink("portal-x", "anchor-c"); !errors.Is(err, impl.ErrPortalUnknown) {
		t.Fatalf("Relink on an unknown portal = %v, want ErrPortalUnknown", err)
	}
	if _, err := ledger.Relink("portal-a", "anchor-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Relink onto the departure anchor = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.IssueTransit("", "portal-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("IssueTransit with an empty body = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.IssueTransit("entity-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("IssueTransit with an empty portal = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.IssueTransit("entity-a", "portal-x"); !errors.Is(err, impl.ErrPortalUnknown) {
		t.Fatalf("IssueTransit on an unknown portal = %v, want ErrPortalUnknown", err)
	}
	pairPortal(t, ledger, "portal-b", "anchor-c", "anchor-d")
	issueTransit(t, ledger, "entity-a", "portal-b")
	if _, err := ledger.IssueTransit("entity-a", "portal-a"); !errors.Is(err, impl.ErrEntityMisplaced) {
		t.Fatalf("IssueTransit for a body on another anchor = %v, want ErrEntityMisplaced", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 11 || stats.Portals != 2 || stats.Entities != 1 {
		t.Fatalf("Stats() = %+v, want eleven rejections and two portals", stats)
	}
}

func TestTransitRejectsForeignCredential(t *testing.T) {
	ledger := newPortalLedger(t, testPortalConfig())
	pairPortal(t, ledger, "portal-a", "anchor-a", "anchor-b")
	pairPortal(t, ledger, "portal-b", "anchor-c", "anchor-d")
	first := issueTransit(t, ledger, "entity-a", "portal-a")
	second := issueTransit(t, ledger, "entity-b", "portal-b")
	if _, err := ledger.Transit("entity-a", "portal-a", second); !errors.Is(err, impl.ErrCredentialUnknown) {
		t.Fatalf("Transit with another body's credential = %v, want ErrCredentialUnknown", err)
	}
	if _, err := ledger.Transit("entity-a", "portal-a", impl.TransitCredential{Token: 4242}); !errors.Is(err, impl.ErrCredentialUnknown) {
		t.Fatalf("Transit with an unknown token = %v, want ErrCredentialUnknown", err)
	}
	if _, err := ledger.Transit("entity-b", "portal-a", second); !errors.Is(err, impl.ErrCredentialUnknown) {
		t.Fatalf("Transit with a credential from another portal = %v, want ErrCredentialUnknown", err)
	}
	moved := transitEntity(t, ledger, "entity-a", "portal-a", first)
	if moved.To != "anchor-b" {
		t.Fatalf("Transit with the matching credential = %+v, want anchor-b", moved)
	}
	if got := endpointOf(t, ledger, "entity-b"); got != "anchor-c" {
		t.Fatalf("Endpoint of the untouched body = %q, want anchor-c", got)
	}
	stats := ledger.Stats()
	if stats.Rejected != 3 || stats.Transits != 1 || stats.Credentials != 1 {
		t.Fatalf("Stats() = %+v, want three rejections and one held credential", stats)
	}
}

func TestTransitRejectsReusedCredential(t *testing.T) {
	ledger := newPortalLedger(t, testPortalConfig())
	pairPortal(t, ledger, "portal-a", "anchor-a", "anchor-b")
	cred := issueTransit(t, ledger, "entity-a", "portal-a")
	first := transitEntity(t, ledger, "entity-a", "portal-a", cred)
	if first.To != "anchor-b" {
		t.Fatalf("first Transit = %+v, want anchor-b", first)
	}
	if _, err := ledger.Transit("entity-a", "portal-a", cred); !errors.Is(err, impl.ErrCredentialUsed) {
		t.Fatalf("repeated Transit = %v, want ErrCredentialUsed", err)
	}
	if got := endpointOf(t, ledger, "entity-a"); got != "anchor-b" {
		t.Fatalf("Endpoint after the repeated crossing = %q, want anchor-b", got)
	}
	link, ok := ledger.Link("portal-a")
	if !ok || link.Transits != 1 || link.Arrivals != 1 {
		t.Fatalf("Link after the repeated crossing = %+v/%v, want one crossing", link, ok)
	}
	stats := ledger.Stats()
	if stats.Transits != 1 || stats.Rejected != 1 || stats.Credentials != 0 {
		t.Fatalf("Stats() = %+v, want one crossing and one rejection", stats)
	}
}

func TestPortalAndEntityCapacity(t *testing.T) {
	cfg := testPortalConfig()
	cfg.MaxPortals = 3
	cfg.MaxEntities = 4
	ledger := newPortalLedger(t, cfg)
	pairPortal(t, ledger, "portal-a", "anchor-a", "anchor-b")
	pairPortal(t, ledger, "portal-b", "anchor-c", "anchor-d")
	pairPortal(t, ledger, "portal-c", "anchor-e", "anchor-f")
	if _, err := ledger.Pair("portal-d", "anchor-g", "anchor-h"); !errors.Is(err, impl.ErrPortalLimit) {
		t.Fatalf("Pair at the portal bound = %v, want ErrPortalLimit", err)
	}
	issueTransit(t, ledger, "entity-a", "portal-a")
	issueTransit(t, ledger, "entity-b", "portal-a")
	issueTransit(t, ledger, "entity-c", "portal-b")
	issueTransit(t, ledger, "entity-d", "portal-c")
	if _, err := ledger.IssueTransit("entity-e", "portal-b"); !errors.Is(err, impl.ErrEntityLimit) {
		t.Fatalf("IssueTransit at the body bound = %v, want ErrEntityLimit", err)
	}
	if _, err := ledger.IssueTransit("entity-c", "portal-a"); !errors.Is(err, impl.ErrEntityMisplaced) {
		t.Fatalf("IssueTransit for a body on another anchor = %v, want ErrEntityMisplaced", err)
	}
	stats := ledger.Stats()
	if stats.Portals != 3 || stats.Entities != 4 || stats.Credentials != 4 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want three portals and four bodies", stats)
	}
	if got := ledger.ActiveCount(); got != 3 {
		t.Fatalf("ActiveCount() = %d, want 3", got)
	}
}

func TestPurgeStaleRespectsBudget(t *testing.T) {
	cfg := testPortalConfig()
	cfg.MaxPortals = 16
	cfg.MaxEntities = 32
	cfg.MaxCredentials = 32
	cfg.SweepBudget = 4
	ledger := newPortalLedger(t, cfg)
	for i := 0; i < 10; i++ {
		pairPortal(t, ledger, fmt.Sprintf("portal-%02d", i), fmt.Sprintf("anchor-%02d", i), fmt.Sprintf("anchor-%02d", i+10))
	}
	for i := 0; i < 10; i++ {
		issueTransit(t, ledger, fmt.Sprintf("entity-%02d", i), fmt.Sprintf("portal-%02d", i))
	}
	for i := 0; i < 5; i++ {
		relinkPortal(t, ledger, fmt.Sprintf("portal-%02d", i), fmt.Sprintf("anchor-%02d", i+20))
	}
	first, err := ledger.PurgeStale()
	if err != nil {
		t.Fatalf("PurgeStale round 1: %v", err)
	}
	if first.Examined != 4 || first.Dropped != 4 || first.Remaining != 1 || first.BudgetLeft != 0 {
		t.Fatalf("PurgeStale round 1 = %+v, want four stale credentials dropped", first)
	}
	if first.Generation != ledger.Generation() {
		t.Fatalf("PurgeStale round 1 generation = %d, want the current %d", first.Generation, ledger.Generation())
	}
	second, err := ledger.PurgeStale()
	if err != nil {
		t.Fatalf("PurgeStale round 2: %v", err)
	}
	if second.Examined != 4 || second.Dropped != 1 || second.Remaining != 0 || second.BudgetLeft != 0 {
		t.Fatalf("PurgeStale round 2 = %+v, want one more stale credential dropped", second)
	}
	third, err := ledger.PurgeStale()
	if err != nil {
		t.Fatalf("PurgeStale round 3: %v", err)
	}
	if third.Examined != 2 || third.Dropped != 0 || third.Remaining != 0 || third.BudgetLeft != 2 {
		t.Fatalf("PurgeStale round 3 = %+v, want a pass over two live credentials", third)
	}
	if third.Generation != second.Generation {
		t.Fatalf("PurgeStale round 3 generation = %d, want it unchanged at %d", third.Generation, second.Generation)
	}
	fourth, err := ledger.PurgeStale()
	if err != nil {
		t.Fatalf("PurgeStale round 4: %v", err)
	}
	if fourth.Examined != 0 || fourth.Dropped != 0 || fourth.Remaining != 0 || fourth.BudgetLeft != cfg.SweepBudget {
		t.Fatalf("PurgeStale round 4 = %+v, want an empty pass within budget", fourth)
	}
	if got := ledger.CredentialCount(); got != 5 {
		t.Fatalf("CredentialCount() after the passes = %d, want 5", got)
	}
	stats := ledger.Stats()
	if stats.Credentials != 5 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want five live credentials", stats)
	}
}

func TestSnapshotRoundTripKeepsNetwork(t *testing.T) {
	cfg := testPortalConfig()
	ledger := newPortalLedger(t, cfg)
	pairPortal(t, ledger, "portal-a", "anchor-a", "anchor-b")
	pairPortal(t, ledger, "portal-b", "anchor-c", "anchor-d")
	first := issueTransit(t, ledger, "entity-a", "portal-a")
	transitEntity(t, ledger, "entity-a", "portal-a", first)
	pending := issueTransit(t, ledger, "entity-b", "portal-b")
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewPortalRelayLedger(impl.PortalConfig{
		MaxPortals:     2,
		MaxEntities:    2,
		MaxCredentials: 2,
		SweepBudget:    1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Generation(); got != ledger.Generation() {
		t.Fatalf("Generation() after restore = %d, want %d", got, ledger.Generation())
	}
	if got := fresh.Links(); len(got) != 2 || got[0].Transits != 1 {
		t.Fatalf("Links() after restore = %+v, want both links with the crossing counted", got)
	}
	if got := endpointOf(t, fresh, "entity-a"); got != "anchor-b" {
		t.Fatalf("Endpoint(entity-a) after restore = %q, want anchor-b", got)
	}
	if got := endpointOf(t, fresh, "entity-b"); got != "anchor-c" {
		t.Fatalf("Endpoint(entity-b) after restore = %q, want anchor-c", got)
	}
	held := fresh.Credentials()
	if len(held) != 1 || held[0].Token != pending.Token {
		t.Fatalf("Credentials() after restore = %+v, want the held credential %d", held, pending.Token)
	}
	moved := transitEntity(t, fresh, "entity-b", "portal-b", pending)
	if moved.To != "anchor-d" || moved.Token != pending.Token {
		t.Fatalf("Transit after restore = %+v, want the crossing to anchor-d", moved)
	}
	if got := endpointOf(t, fresh, "entity-b"); got != "anchor-d" {
		t.Fatalf("Endpoint(entity-b) after the crossing = %q, want anchor-d", got)
	}
	stats := fresh.Stats()
	if stats.Transits != 2 || stats.Entities != 2 || stats.Credentials != 0 {
		t.Fatalf("Stats() after restore = %+v, want two crossings", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newPortalLedger(t, testPortalConfig())
	pairPortal(t, ledger, "portal-a", "anchor-a", "anchor-b")
	issueTransit(t, ledger, "entity-a", "portal-a")
	good, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	revision := ledger.Revision()
	generation := ledger.Generation()
	payloads := [][]byte{
		nil,
		[]byte("not-a-relay-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := endpointOf(t, ledger, "entity-a"); got != "anchor-a" {
			t.Fatalf("Endpoint after rejected payload %d = %q, want anchor-a", i, got)
		}
		if got := ledger.Links(); len(got) != 1 || !got[0].Active {
			t.Fatalf("Links() after rejected payload %d = %+v, want the live link", i, got)
		}
		if got := ledger.CredentialCount(); got != 1 {
			t.Fatalf("CredentialCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := ledger.Revision(); got != revision {
			t.Fatalf("Revision() after rejected payload %d = %d, want %d", i, got, revision)
		}
		if got := ledger.Generation(); got != generation {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, generation)
		}
	}
	pairPortal(t, ledger, "portal-b", "anchor-c", "anchor-d")
	if got := ledger.Links(); len(got) != 2 {
		t.Fatalf("Links() after a rejected restore and a pairing = %+v, want two links", got)
	}
	stats := ledger.Stats()
	if stats.Rejected != 0 || stats.Portals != 2 || stats.Entities != 1 {
		t.Fatalf("Stats() = %+v, want the live records untouched", stats)
	}
}

func TestParallelEntitiesCrossSeparatePortals(t *testing.T) {
	cfg := testPortalConfig()
	cfg.MaxPortals = 6
	cfg.MaxEntities = 6
	cfg.MaxCredentials = 8
	ledger := newPortalLedger(t, cfg)
	for i := 0; i < 6; i++ {
		pairPortal(t, ledger, fmt.Sprintf("portal-%d", i), fmt.Sprintf("anchor-%da", i), fmt.Sprintf("anchor-%db", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			entityID := fmt.Sprintf("entity-%d", index)
			portalID := fmt.Sprintf("portal-%d", index)
			cred, err := ledger.IssueTransit(entityID, portalID)
			if err != nil {
				failures <- fmt.Errorf("IssueTransit(%s): %w", entityID, err)
				return
			}
			if _, err := ledger.Transit(entityID, portalID, cred); err != nil {
				failures <- fmt.Errorf("Transit(%s): %w", entityID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel crossing: %v", err)
	}
	for i := 0; i < 6; i++ {
		entityID := fmt.Sprintf("entity-%d", i)
		want := fmt.Sprintf("anchor-%db", i)
		if got := endpointOf(t, ledger, entityID); got != want {
			t.Fatalf("Endpoint(%s) = %q, want %q", entityID, got, want)
		}
	}
	stats := ledger.Stats()
	if stats.Portals != 6 || stats.Entities != 6 || stats.Transits != 6 || stats.Arrivals != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent crossings", stats)
	}
	if got := ledger.CredentialCount(); got != 0 {
		t.Fatalf("CredentialCount() = %d, want every credential consumed", got)
	}
}
