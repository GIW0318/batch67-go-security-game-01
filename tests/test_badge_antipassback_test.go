package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-badge-antipassback"
)

func testBadgeConfig() impl.BadgeConfig {
	return impl.BadgeConfig{
		MaxZones:       8,
		BadgeCap:       8,
		PassbackWindow: 4,
		EvictBudget:    4,
	}
}

func newTurnstile(t *testing.T, cfg impl.BadgeConfig) *impl.Turnstile {
	t.Helper()
	return impl.NewTurnstile(cfg)
}

func openZone(t *testing.T, gate *impl.Turnstile, zoneID string) impl.ZoneRecord {
	t.Helper()
	zone, err := gate.OpenZone(zoneID)
	if err != nil {
		t.Fatalf("OpenZone(%s): %v", zoneID, err)
	}
	return zone
}

func enrollBadge(t *testing.T, gate *impl.Turnstile, badgeID, holderID string) impl.BadgeReceipt {
	t.Helper()
	receipt, err := gate.Enroll(badgeID, holderID)
	if err != nil {
		t.Fatalf("Enroll(%s, %s): %v", badgeID, holderID, err)
	}
	return receipt
}

func enterZone(t *testing.T, gate *impl.Turnstile, badgeID, zoneID string) impl.BadgeDecision {
	t.Helper()
	decision, err := gate.Enter(badgeID, zoneID)
	if err != nil {
		t.Fatalf("Enter(%s, %s): %v", badgeID, zoneID, err)
	}
	return decision
}

func exitZone(t *testing.T, gate *impl.Turnstile, badgeID string) impl.BadgeDecision {
	t.Helper()
	decision, err := gate.Exit(badgeID)
	if err != nil {
		t.Fatalf("Exit(%s): %v", badgeID, err)
	}
	return decision
}

func TestNewTurnstileStartsEmpty(t *testing.T) {
	cfg := testBadgeConfig()
	gate := newTurnstile(t, cfg)
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := gate.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh turnstile", got)
	}
	if got := gate.BadgeCount(); got != 0 {
		t.Fatalf("BadgeCount() = %d, want no active badges", got)
	}
	if got := gate.ZoneCount(); got != 0 {
		t.Fatalf("ZoneCount() = %d, want no open zones", got)
	}
	if got := gate.ResidentBytes(); got != 0 {
		t.Fatalf("ResidentBytes() = %d, want empty tables", got)
	}
	if _, ok := gate.Badge("badge-1"); ok {
		t.Fatal("Badge reported a badge that was never enrolled")
	}
	if got := gate.Badges(); len(got) != 0 {
		t.Fatalf("Badges() = %+v, want no badges", got)
	}
	if _, ok := gate.Zone("zone-a"); ok {
		t.Fatal("Zone reported a zone that was never opened")
	}
	if got := gate.Zones(); len(got) != 0 {
		t.Fatalf("Zones() = %+v, want no zones", got)
	}
	if got := gate.Occupants("zone-a"); len(got) != 0 {
		t.Fatalf("Occupants(zone-a) = %+v, want nobody", got)
	}
	stats := gate.Stats()
	if stats.Badges != 0 || stats.Zones != 0 || stats.Inside != 0 || stats.Entries != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty turnstile at generation 1", stats)
	}
	zone := openZone(t, gate, "zone-a")
	if zone.ZoneID != "zone-a" || zone.Occupants != 0 {
		t.Fatalf("OpenZone = %+v, want an empty zone", zone)
	}
	if got := gate.ZoneCount(); got != 1 {
		t.Fatalf("ZoneCount() = %d, want 1", got)
	}
	if got := gate.Zones(); len(got) != 1 || got[0] != "zone-a" {
		t.Fatalf("Zones() = %+v, want zone-a", got)
	}
	receipt := enrollBadge(t, gate, "badge-1", "alice")
	if receipt.BadgeID != "badge-1" || receipt.HolderID != "alice" || receipt.Generation != 1 {
		t.Fatalf("Enroll = %+v, want the first badge of alice", receipt)
	}
	stored, ok := gate.Badge("badge-1")
	if !ok || stored.State != impl.BadgeOutside || stored.Zone != "" || stored.HolderID != "alice" {
		t.Fatalf("Badge(badge-1) = %+v/%v, want a badge outside", stored, ok)
	}
	if got := gate.BadgeCount(); got != 1 {
		t.Fatalf("BadgeCount() = %d, want 1", got)
	}
	if got := gate.Badges(); len(got) != 1 || got[0] != "badge-1" {
		t.Fatalf("Badges() = %+v, want badge-1", got)
	}
	if stats := gate.Stats(); stats.Badges != 1 || stats.Zones != 1 || stats.Enrollments != 1 {
		t.Fatalf("Stats() = %+v, want one badge and one zone", stats)
	}
}

func TestConfigureAdoptsTighterBounds(t *testing.T) {
	gate := newTurnstile(t, testBadgeConfig())
	tight := impl.BadgeConfig{MaxZones: 2, BadgeCap: 2, PassbackWindow: 2, EvictBudget: 1}
	if err := gate.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Config(); got != tight {
		t.Fatalf("Config() = %+v, want %+v", got, tight)
	}
	if got := gate.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	openZone(t, gate, "zone-a")
	openZone(t, gate, "zone-b")
	if _, err := gate.OpenZone("zone-c"); !errors.Is(err, impl.ErrZoneLimit) {
		t.Fatalf("OpenZone at the configured capacity = %v, want ErrZoneLimit", err)
	}
	enrollBadge(t, gate, "badge-1", "alice")
	enrollBadge(t, gate, "badge-2", "bob")
	if _, err := gate.Enroll("badge-3", "carol"); !errors.Is(err, impl.ErrBadgeLimit) {
		t.Fatalf("Enroll at the configured capacity = %v, want ErrBadgeLimit", err)
	}
	decision := enterZone(t, gate, "badge-1", "zone-a")
	if !decision.Accepted || decision.Occupants != 1 {
		t.Fatalf("Enter = %+v, want an acceptance with one occupant", decision)
	}
	if got := gate.BadgeCount(); got != 2 {
		t.Fatalf("BadgeCount() = %d, want the two accepted badges", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testBadgeConfig()
	gate := newTurnstile(t, cfg)
	cases := []struct {
		name string
		cfg  impl.BadgeConfig
	}{
		{"zero zones", impl.BadgeConfig{MaxZones: 0, BadgeCap: 2, PassbackWindow: 2, EvictBudget: 2}},
		{"negative badges", impl.BadgeConfig{MaxZones: 2, BadgeCap: -1, PassbackWindow: 2, EvictBudget: 2}},
		{"zero window", impl.BadgeConfig{MaxZones: 2, BadgeCap: 2, PassbackWindow: 0, EvictBudget: 2}},
		{"negative evict budget", impl.BadgeConfig{MaxZones: 2, BadgeCap: 2, PassbackWindow: 2, EvictBudget: -2}},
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
	openZone(t, gate, "zone-a")
	openZone(t, gate, "zone-b")
	shrunk := cfg
	shrunk.MaxZones = 1
	if err := gate.Configure(shrunk); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure below the open zone count = %v, want ErrInvalidArgument", err)
	}
	if got := gate.Config(); got != cfg {
		t.Fatalf("Config() after the rejected shrink = %+v, want %+v", got, cfg)
	}
	before := gate.Generation()
	wider := cfg
	wider.BadgeCap = 12
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := gate.Generation(); got != before+1 {
		t.Fatalf("Generation() = %d, want %d after one accepted configuration", got, before+1)
	}
}

func TestEnterZoneRecordsOccupancy(t *testing.T) {
	gate := newTurnstile(t, testBadgeConfig())
	openZone(t, gate, "zone-a")
	enrollBadge(t, gate, "badge-1", "alice")
	decision := enterZone(t, gate, "badge-1", "zone-a")
	if !decision.Accepted || decision.Reason != impl.BadgeAccepted {
		t.Fatalf("Enter = %+v, want an acceptance", decision)
	}
	if decision.BadgeID != "badge-1" || decision.Zone != "zone-a" || decision.Occupants != 1 {
		t.Fatalf("Enter = %+v, want badge-1 inside zone-a with one occupant", decision)
	}
	stored, ok := gate.Badge("badge-1")
	if !ok || stored.State != impl.BadgeInside || stored.Zone != "zone-a" || stored.Entries != 1 {
		t.Fatalf("Badge(badge-1) = %+v/%v, want an inside badge", stored, ok)
	}
	zone, ok := gate.Zone("zone-a")
	if !ok || zone.Occupants != 1 || zone.Entries != 1 {
		t.Fatalf("Zone(zone-a) = %+v/%v, want one occupant", zone, ok)
	}
	if got := gate.Occupants("zone-a"); len(got) != 1 || got[0] != "badge-1" {
		t.Fatalf("Occupants(zone-a) = %+v, want badge-1", got)
	}
	stats := gate.Stats()
	if stats.Entries != 1 || stats.Inside != 1 || stats.Badges != 1 || stats.Zones != 1 {
		t.Fatalf("Stats() = %+v, want one badge inside one zone", stats)
	}
}

func TestExitReleasesBadgeForAnotherZone(t *testing.T) {
	gate := newTurnstile(t, testBadgeConfig())
	openZone(t, gate, "zone-a")
	openZone(t, gate, "zone-b")
	enrollBadge(t, gate, "badge-1", "alice")
	enterZone(t, gate, "badge-1", "zone-a")
	decision := exitZone(t, gate, "badge-1")
	if !decision.Accepted || decision.Reason != impl.BadgeAccepted {
		t.Fatalf("Exit = %+v, want an acceptance", decision)
	}
	stored, ok := gate.Badge("badge-1")
	if !ok || stored.State != impl.BadgeOutside || stored.Zone != "" || stored.Exits != 1 {
		t.Fatalf("Badge(badge-1) after Exit = %+v/%v, want a badge outside", stored, ok)
	}
	if got := gate.Stats().Exits; got != 1 {
		t.Fatalf("Stats().Exits = %d, want 1", got)
	}
	next := enterZone(t, gate, "badge-1", "zone-b")
	if !next.Accepted || next.Zone != "zone-b" || next.Occupants != 1 {
		t.Fatalf("Enter after Exit = %+v, want the badge inside zone-b", next)
	}
	if got := gate.Occupants("zone-b"); len(got) != 1 || got[0] != "badge-1" {
		t.Fatalf("Occupants(zone-b) = %+v, want badge-1", got)
	}
	if stats := gate.Stats(); stats.Entries != 2 || stats.Exits != 1 || stats.Inside != 1 {
		t.Fatalf("Stats() = %+v, want two entries and one exit", stats)
	}
}

func TestReissueReplacesActiveBadge(t *testing.T) {
	gate := newTurnstile(t, testBadgeConfig())
	openZone(t, gate, "zone-a")
	enrollBadge(t, gate, "badge-1", "alice")
	receipt, err := gate.Reissue("alice", "badge-2")
	if err != nil {
		t.Fatalf("Reissue: %v", err)
	}
	if receipt.BadgeID != "badge-2" || receipt.HolderID != "alice" || receipt.Generation != 1 {
		t.Fatalf("Reissue = %+v, want the replacement badge of alice", receipt)
	}
	old, ok := gate.Badge("badge-1")
	if !ok || old.State != impl.BadgeRevokedState {
		t.Fatalf("Badge(badge-1) after Reissue = %+v/%v, want a revoked record", old, ok)
	}
	fresh, ok := gate.Badge("badge-2")
	if !ok || fresh.State != impl.BadgeOutside || fresh.HolderID != "alice" {
		t.Fatalf("Badge(badge-2) = %+v/%v, want a badge outside", fresh, ok)
	}
	if got := gate.BadgeCount(); got != 1 {
		t.Fatalf("BadgeCount() = %d, want the replacement only", got)
	}
	if got := gate.Badges(); len(got) != 1 || got[0] != "badge-2" {
		t.Fatalf("Badges() = %+v, want badge-2", got)
	}
	if got := gate.Stats().Reissues; got != 1 {
		t.Fatalf("Stats().Reissues = %d, want 1", got)
	}
	decision := enterZone(t, gate, "badge-2", "zone-a")
	if !decision.Accepted || decision.Occupants != 1 {
		t.Fatalf("Enter with the replacement = %+v, want an acceptance", decision)
	}
}

func TestPassbackWindowBlocksRecentZone(t *testing.T) {
	gate := newTurnstile(t, testBadgeConfig())
	for _, zoneID := range []string{"zone-a", "zone-b", "zone-c", "zone-d", "zone-e"} {
		openZone(t, gate, zoneID)
	}
	enrollBadge(t, gate, "badge-1", "alice")
	enterZone(t, gate, "badge-1", "zone-a")
	exitZone(t, gate, "badge-1")
	if _, err := gate.Enter("badge-1", "zone-a"); !errors.Is(err, impl.ErrZoneRepeat) {
		t.Fatalf("Enter into the just left zone = %v, want ErrZoneRepeat", err)
	}
	for _, zoneID := range []string{"zone-b", "zone-c", "zone-d"} {
		enterZone(t, gate, "badge-1", zoneID)
		exitZone(t, gate, "badge-1")
	}
	if _, err := gate.Enter("badge-1", "zone-a"); !errors.Is(err, impl.ErrZoneRepeat) {
		t.Fatalf("Enter into a zone still inside the window = %v, want ErrZoneRepeat", err)
	}
	enterZone(t, gate, "badge-1", "zone-e")
	exitZone(t, gate, "badge-1")
	decision := enterZone(t, gate, "badge-1", "zone-a")
	if !decision.Accepted {
		t.Fatalf("Enter after the window moved on = %+v, want an acceptance", decision)
	}
}

func TestEnterRejectsUnknownAndEmpty(t *testing.T) {
	gate := newTurnstile(t, testBadgeConfig())
	if _, err := gate.OpenZone(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("OpenZone with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	openZone(t, gate, "zone-a")
	if _, err := gate.OpenZone("zone-a"); !errors.Is(err, impl.ErrZoneExists) {
		t.Fatalf("duplicate OpenZone = %v, want ErrZoneExists", err)
	}
	if _, err := gate.Enroll("", "alice"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enroll with an empty badge = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Enroll("badge-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enroll with an empty holder = %v, want ErrInvalidArgument", err)
	}
	enrollBadge(t, gate, "badge-1", "alice")
	if _, err := gate.Enroll("badge-1", "bob"); !errors.Is(err, impl.ErrBadgeExists) {
		t.Fatalf("duplicate Enroll = %v, want ErrBadgeExists", err)
	}
	if _, err := gate.Enter("", "zone-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enter with an empty badge = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Enter("badge-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Enter with an empty zone = %v, want ErrInvalidArgument", err)
	}
	if _, err := gate.Enter("badge-x", "zone-a"); !errors.Is(err, impl.ErrBadgeUnknown) {
		t.Fatalf("Enter with an unknown badge = %v, want ErrBadgeUnknown", err)
	}
	if _, err := gate.Enter("badge-1", "zone-x"); !errors.Is(err, impl.ErrZoneUnknown) {
		t.Fatalf("Enter into an unknown zone = %v, want ErrZoneUnknown", err)
	}
	if got := gate.BadgeCount(); got != 1 {
		t.Fatalf("BadgeCount() = %d, want 1", got)
	}
}

func TestRevokedBadgeIsTurnedAway(t *testing.T) {
	gate := newTurnstile(t, testBadgeConfig())
	openZone(t, gate, "zone-a")
	enrollBadge(t, gate, "badge-1", "alice")
	if err := gate.Revoke("badge-1"); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, err := gate.Enter("badge-1", "zone-a"); !errors.Is(err, impl.ErrBadgeRevoked) {
		t.Fatalf("Enter with a revoked badge = %v, want ErrBadgeRevoked", err)
	}
	if err := gate.Revoke("badge-1"); !errors.Is(err, impl.ErrBadgeUnknown) {
		t.Fatalf("repeated Revoke = %v, want ErrBadgeUnknown", err)
	}
	if err := gate.Revoke("badge-x"); !errors.Is(err, impl.ErrBadgeUnknown) {
		t.Fatalf("Revoke of an unknown badge = %v, want ErrBadgeUnknown", err)
	}
	if got := gate.BadgeCount(); got != 0 {
		t.Fatalf("BadgeCount() = %d, want no active badge", got)
	}
	if got := gate.Badges(); len(got) != 0 {
		t.Fatalf("Badges() = %+v, want no active badge", got)
	}
	stored, ok := gate.Badge("badge-1")
	if !ok || stored.State != impl.BadgeRevokedState {
		t.Fatalf("Badge(badge-1) = %+v/%v, want the revoked record", stored, ok)
	}
	if stats := gate.Stats(); stats.Revocations != 1 || stats.Badges != 0 {
		t.Fatalf("Stats() = %+v, want one revocation", stats)
	}
}

func TestTransferAndBatchShortfalls(t *testing.T) {
	gate := newTurnstile(t, testBadgeConfig())
	openZone(t, gate, "zone-a")
	openZone(t, gate, "zone-b")
	enrollBadge(t, gate, "badge-1", "alice")
	if _, err := gate.Transfer("badge-1", "zone-b"); !errors.Is(err, impl.ErrBadgeOutside) {
		t.Fatalf("Transfer while outside = %v, want ErrBadgeOutside", err)
	}
	if _, err := gate.Exit("badge-1"); !errors.Is(err, impl.ErrBadgeOutside) {
		t.Fatalf("Exit while outside = %v, want ErrBadgeOutside", err)
	}
	enterZone(t, gate, "badge-1", "zone-a")
	if _, err := gate.Transfer("badge-1", "zone-b"); !errors.Is(err, impl.ErrZoneJump) {
		t.Fatalf("Transfer while inside = %v, want ErrZoneJump", err)
	}
	if _, err := gate.Transfer("badge-1", "zone-x"); !errors.Is(err, impl.ErrZoneUnknown) {
		t.Fatalf("Transfer into an unknown zone = %v, want ErrZoneUnknown", err)
	}
	exitZone(t, gate, "badge-1")
	decisions, err := gate.EnterBatch([]impl.BadgeRequest{
		{BadgeID: "badge-1", Zone: "zone-b"},
		{BadgeID: "badge-x", Zone: "zone-a"},
	})
	if !errors.Is(err, impl.ErrBadgeUnknown) {
		t.Fatalf("EnterBatch with an unknown badge = %v, want ErrBadgeUnknown", err)
	}
	if len(decisions) != 1 || !decisions[0].Accepted || decisions[0].Zone != "zone-b" {
		t.Fatalf("EnterBatch = %+v, want the accepted request before the rejection", decisions)
	}
	if got := gate.Occupants("zone-b"); len(got) != 1 || got[0] != "badge-1" {
		t.Fatalf("Occupants(zone-b) = %+v, want badge-1", got)
	}
	if decisions, err := gate.EnterBatch(nil); err != nil || len(decisions) != 0 {
		t.Fatalf("empty EnterBatch = %+v/%v, want no decisions and no error", decisions, err)
	}
}

func TestBadgeCapacityRejectsExtraEnrollment(t *testing.T) {
	cfg := testBadgeConfig()
	cfg.BadgeCap = 2
	gate := newTurnstile(t, cfg)
	openZone(t, gate, "zone-a")
	enrollBadge(t, gate, "badge-1", "alice")
	enrollBadge(t, gate, "badge-2", "bob")
	if _, err := gate.Enroll("badge-3", "carol"); !errors.Is(err, impl.ErrBadgeLimit) {
		t.Fatalf("Enroll beyond the badge capacity = %v, want ErrBadgeLimit", err)
	}
	if got := gate.BadgeCount(); got != 2 {
		t.Fatalf("BadgeCount() = %d, want 2", got)
	}
	enterZone(t, gate, "badge-2", "zone-a")
	wider := cfg
	wider.BadgeCap = 3
	if err := gate.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	enrollBadge(t, gate, "badge-3", "carol")
	if got := gate.BadgeCount(); got != 3 {
		t.Fatalf("BadgeCount() after widening = %d, want 3", got)
	}
}

func TestEvictBudgetRemovesRevokedRecords(t *testing.T) {
	cfg := testBadgeConfig()
	cfg.EvictBudget = 1
	gate := newTurnstile(t, cfg)
	openZone(t, gate, "zone-a")
	enrollBadge(t, gate, "badge-1", "alice")
	enrollBadge(t, gate, "badge-2", "bob")
	if err := gate.Revoke("badge-1"); err != nil {
		t.Fatalf("Revoke(badge-1): %v", err)
	}
	if err := gate.Revoke("badge-2"); err != nil {
		t.Fatalf("Revoke(badge-2): %v", err)
	}
	first, err := gate.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if first.Examined != 1 || first.Evicted != 1 || first.BudgetLeft != 0 {
		t.Fatalf("Evict = %+v, want one revoked record removed", first)
	}
	if _, ok := gate.Badge("badge-1"); ok {
		t.Fatal("Badge(badge-1) after Evict succeeded, want the first revoked record removed")
	}
	if _, ok := gate.Badge("badge-2"); !ok {
		t.Fatal("Badge(badge-2) after Evict failed, want the second record preserved")
	}
	second, err := gate.Evict()
	if err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if second.Examined != 1 || second.Evicted != 1 {
		t.Fatalf("Evict = %+v, want the second revoked record removed", second)
	}
	empty, err := gate.Evict()
	if err != nil {
		t.Fatalf("empty Evict: %v", err)
	}
	if empty.Examined != 0 || empty.Evicted != 0 || empty.BudgetLeft != 1 {
		t.Fatalf("empty Evict = %+v, want no change", empty)
	}
	if got := gate.Stats().Evictions; got != 2 {
		t.Fatalf("Stats().Evictions = %d, want 2", got)
	}
}

func TestSnapshotRoundTripKeepsOccupancy(t *testing.T) {
	cfg := testBadgeConfig()
	gate := newTurnstile(t, cfg)
	openZone(t, gate, "zone-a")
	openZone(t, gate, "zone-b")
	enrollBadge(t, gate, "badge-1", "alice")
	enrollBadge(t, gate, "badge-2", "bob")
	enterZone(t, gate, "badge-1", "zone-a")
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewTurnstile(impl.BadgeConfig{MaxZones: 2, BadgeCap: 2, PassbackWindow: 1, EvictBudget: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got, want := fresh.Generation(), gate.Generation(); got != want {
		t.Fatalf("Generation() after restore = %d, want %d", got, want)
	}
	if got := fresh.BadgeCount(); got != 2 {
		t.Fatalf("BadgeCount() after restore = %d, want 2", got)
	}
	if got := fresh.ZoneCount(); got != 2 {
		t.Fatalf("ZoneCount() after restore = %d, want 2", got)
	}
	stored, ok := fresh.Badge("badge-1")
	if !ok || stored.State != impl.BadgeInside || stored.Zone != "zone-a" {
		t.Fatalf("Badge(badge-1) after restore = %+v/%v, want it inside zone-a", stored, ok)
	}
	if got := fresh.Occupants("zone-a"); len(got) != 1 || got[0] != "badge-1" {
		t.Fatalf("Occupants(zone-a) after restore = %+v, want badge-1", got)
	}
	zone, ok := fresh.Zone("zone-a")
	if !ok || zone.Occupants != 1 || zone.Entries != 1 {
		t.Fatalf("Zone(zone-a) after restore = %+v/%v, want one occupant", zone, ok)
	}
	openZone(t, fresh, "zone-c")
	if got := fresh.ZoneCount(); got != 3 {
		t.Fatalf("ZoneCount() after opening another zone = %d, want 3", got)
	}
	enrollBadge(t, fresh, "badge-3", "carol")
	if got := fresh.BadgeCount(); got != 3 {
		t.Fatalf("BadgeCount() after another enrollment = %d, want 3", got)
	}
	stats := fresh.Stats()
	if stats.Badges != 3 || stats.Zones != 3 || stats.Inside != 1 || stats.Entries != 1 {
		t.Fatalf("Stats() after restore = %+v, want three badges and one occupant", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	gate := newTurnstile(t, testBadgeConfig())
	openZone(t, gate, "zone-a")
	enrollBadge(t, gate, "badge-1", "alice")
	enterZone(t, gate, "badge-1", "zone-a")
	good, err := gate.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	live := gate.Generation()
	payloads := [][]byte{
		nil,
		[]byte("not-a-turnstile-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := gate.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := gate.BadgeCount(); got != 1 {
			t.Fatalf("BadgeCount() after rejected payload %d = %d, want 1", i, got)
		}
		if got := gate.Generation(); got != live {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, live)
		}
		stored, ok := gate.Badge("badge-1")
		if !ok || stored.State != impl.BadgeInside || stored.Zone != "zone-a" {
			t.Fatalf("Badge(badge-1) after rejected payload %d = %+v/%v, want the live occupancy", i, stored, ok)
		}
		if got := gate.Occupants("zone-a"); len(got) != 1 || got[0] != "badge-1" {
			t.Fatalf("Occupants(zone-a) after rejected payload %d = %+v, want badge-1", i, got)
		}
	}
	enrollBadge(t, gate, "badge-2", "bob")
	if got := gate.BadgeCount(); got != 2 {
		t.Fatalf("BadgeCount() after rejected payloads = %d, want 2", got)
	}
}

func TestParallelBadgesEnterSeparateZones(t *testing.T) {
	cfg := testBadgeConfig()
	cfg.MaxZones = 16
	cfg.BadgeCap = 16
	gate := newTurnstile(t, cfg)
	for i := 0; i < 6; i++ {
		openZone(t, gate, fmt.Sprintf("zone-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		badgeID := fmt.Sprintf("badge-%d", i)
		holderID := fmt.Sprintf("holder-%d", i)
		if _, err := gate.Enroll(badgeID, holderID); err != nil {
			t.Fatalf("Enroll(%s): %v", badgeID, err)
		}
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			badge := fmt.Sprintf("badge-%d", index)
			zone := fmt.Sprintf("zone-%d", index)
			decision, err := gate.Enter(badge, zone)
			if err != nil {
				failures <- fmt.Errorf("Enter(%s, %s): %w", badge, zone, err)
				return
			}
			if !decision.Accepted || decision.Occupants != 1 {
				failures <- fmt.Errorf("Enter(%s, %s) = %+v, want one occupant", badge, zone, decision)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel entry: %v", err)
	}
	for i := 0; i < 6; i++ {
		zoneID := fmt.Sprintf("zone-%d", i)
		if got := gate.Occupants(zoneID); len(got) != 1 || got[0] != fmt.Sprintf("badge-%d", i) {
			t.Fatalf("Occupants(%s) = %+v, want its own badge", zoneID, got)
		}
	}
	stats := gate.Stats()
	if stats.Badges != 6 || stats.Zones != 6 || stats.Inside != 6 || stats.Entries != 6 {
		t.Fatalf("Stats() = %+v, want six badges inside six zones", stats)
	}
}
