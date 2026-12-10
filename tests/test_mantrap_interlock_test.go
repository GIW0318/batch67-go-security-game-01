package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-mantrap-interlock"
)

func testMantrapConfig() impl.MantrapConfig {
	return impl.MantrapConfig{
		MaxOccupants: 4,
		OpenRounds:   4,
		EventCap:     4,
		BadgeCap:     8,
	}
}

func newMantrap(t *testing.T, cfg impl.MantrapConfig) *impl.Mantrap {
	t.Helper()
	return impl.NewMantrap(cfg)
}

func registerDoor(t *testing.T, mantrap *impl.Mantrap, doorID string) impl.Door {
	t.Helper()
	door, err := mantrap.RegisterDoor(doorID)
	if err != nil {
		t.Fatalf("RegisterDoor(%s): %v", doorID, err)
	}
	return door
}

func registerBadge(t *testing.T, mantrap *impl.Mantrap, badgeID, holderID string) impl.Badge {
	t.Helper()
	badge, err := mantrap.RegisterBadge(badgeID, holderID)
	if err != nil {
		t.Fatalf("RegisterBadge(%s, %s): %v", badgeID, holderID, err)
	}
	return badge
}

func admitPerson(t *testing.T, mantrap *impl.Mantrap, personID, badgeID string) impl.Occupant {
	t.Helper()
	occupant, err := mantrap.Admit(personID, badgeID)
	if err != nil {
		t.Fatalf("Admit(%s, %s): %v", personID, badgeID, err)
	}
	return occupant
}

func requestDoor(t *testing.T, mantrap *impl.Mantrap, doorID, badgeID string) impl.Ticket {
	t.Helper()
	ticket, err := mantrap.RequestDoor(doorID, badgeID)
	if err != nil {
		t.Fatalf("RequestDoor(%s, %s): %v", doorID, badgeID, err)
	}
	return ticket
}

func commitDoor(t *testing.T, mantrap *impl.Mantrap, doorID string, generation uint64) impl.Ticket {
	t.Helper()
	ticket, err := mantrap.CommitDoor(doorID, generation)
	if err != nil {
		t.Fatalf("CommitDoor(%s, %d): %v", doorID, generation, err)
	}
	return ticket
}

func TestNewMantrapStartsEmpty(t *testing.T) {
	cfg := testMantrapConfig()
	mantrap := impl.NewMantrap(cfg)
	if got := mantrap.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	if got := mantrap.Round(); got != 0 {
		t.Fatalf("Round() = %d, want a fresh mantrap at round 0", got)
	}
	if got := mantrap.Generation(); got != 1 {
		t.Fatalf("Generation() = %d, want 1 for a fresh mantrap", got)
	}
	if got := mantrap.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 for a fresh mantrap", got)
	}
	if got := mantrap.Segment(); got != 0 {
		t.Fatalf("Segment() = %d, want 0 before any seal", got)
	}
	if got := mantrap.DoorCount(); got != 0 {
		t.Fatalf("DoorCount() = %d, want no doors", got)
	}
	if got := mantrap.OpenDoorCount(); got != 0 {
		t.Fatalf("OpenDoorCount() = %d, want no open doors", got)
	}
	if got := mantrap.BadgeCount(); got != 0 {
		t.Fatalf("BadgeCount() = %d, want no badges", got)
	}
	if got := mantrap.OccupantCount(); got != 0 {
		t.Fatalf("OccupantCount() = %d, want no occupants", got)
	}
	if got := mantrap.EventCount(); got != 0 {
		t.Fatalf("EventCount() = %d, want no events", got)
	}
	if _, ok := mantrap.Door("door-a"); ok {
		t.Fatal("Door reported a door that was never registered")
	}
	if _, ok := mantrap.Badge("badge-1"); ok {
		t.Fatal("Badge reported a badge that was never registered")
	}
	if _, ok := mantrap.Occupant("alice"); ok {
		t.Fatal("Occupant reported a person that was never admitted")
	}
	if _, ok := mantrap.Ticket("door-a"); ok {
		t.Fatal("Ticket reported a request that was never made")
	}
	if got := mantrap.Doors(); len(got) != 0 {
		t.Fatalf("Doors() = %+v, want none", got)
	}
	if got := mantrap.Badges(); len(got) != 0 {
		t.Fatalf("Badges() = %+v, want none", got)
	}
	if got := mantrap.Occupants(); len(got) != 0 {
		t.Fatalf("Occupants() = %+v, want none", got)
	}
	if got := mantrap.Events(); len(got) != 0 {
		t.Fatalf("Events() = %+v, want none", got)
	}
	stats := mantrap.Stats()
	if stats.Doors != 0 || stats.Occupants != 0 || stats.Segment != 0 || stats.Generation != 1 || stats.Revision != 0 {
		t.Fatalf("Stats() = %+v, want an empty mantrap at generation 1", stats)
	}
	door := registerDoor(t, mantrap, "door-a")
	if door.DoorID != "door-a" || door.State != impl.DoorClosed || door.Holder != "" || door.Epoch != 0 || door.Revision != 1 {
		t.Fatalf("RegisterDoor = %+v, want a closed door at revision 1", door)
	}
	if got := mantrap.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted registration", got)
	}
	if got := mantrap.Revision(); got != 1 {
		t.Fatalf("Revision() = %d, want 1 after one accepted registration", got)
	}
	stats = mantrap.Stats()
	if stats.Doors != 1 || stats.OpenDoors != 0 || stats.Revision != 1 || stats.Generation != 2 {
		t.Fatalf("Stats() = %+v, want one closed door", stats)
	}
}

func TestConfigureAdoptsNewBounds(t *testing.T) {
	cfg := testMantrapConfig()
	mantrap := newMantrap(t, cfg)
	wider := impl.MantrapConfig{MaxOccupants: 8, OpenRounds: 8, EventCap: 16, BadgeCap: 12}
	if err := mantrap.Configure(wider); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := mantrap.Config(); got != wider {
		t.Fatalf("Config() = %+v, want %+v", got, wider)
	}
	if got := mantrap.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
	if got := mantrap.Revision(); got != 0 {
		t.Fatalf("Revision() = %d, want 0 because configuration is not a mantrap revision", got)
	}
	registerDoor(t, mantrap, "door-a")
	if got := mantrap.Generation(); got != 3 {
		t.Fatalf("Generation() = %d, want 3 after one registration", got)
	}
	if got := mantrap.DoorCount(); got != 1 {
		t.Fatalf("DoorCount() = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testMantrapConfig()
	mantrap := newMantrap(t, cfg)
	cases := []struct {
		name string
		cfg  impl.MantrapConfig
	}{
		{"zero occupants", impl.MantrapConfig{MaxOccupants: 0, OpenRounds: 2, EventCap: 2, BadgeCap: 2}},
		{"negative occupants", impl.MantrapConfig{MaxOccupants: -1, OpenRounds: 2, EventCap: 2, BadgeCap: 2}},
		{"zero rounds", impl.MantrapConfig{MaxOccupants: 2, OpenRounds: 0, EventCap: 2, BadgeCap: 2}},
		{"zero event cap", impl.MantrapConfig{MaxOccupants: 2, OpenRounds: 2, EventCap: 0, BadgeCap: 2}},
		{"zero badge cap", impl.MantrapConfig{MaxOccupants: 2, OpenRounds: 2, EventCap: 2, BadgeCap: 0}},
	}
	for _, testCase := range cases {
		if err := mantrap.Configure(testCase.cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("Configure(%s) = %v, want ErrInvalidArgument", testCase.name, err)
		}
	}
	if got := mantrap.Config(); got != cfg {
		t.Fatalf("Config() after rejected configurations = %+v, want the original %+v", got, cfg)
	}
	if got := mantrap.Generation(); got != 1 {
		t.Fatalf("Generation() after rejected configurations = %d, want 1", got)
	}
	if err := mantrap.Configure(cfg); err != nil {
		t.Fatalf("Configure(original bounds): %v", err)
	}
	if got := mantrap.Generation(); got != 2 {
		t.Fatalf("Generation() = %d, want 2 after one accepted configuration", got)
	}
}

func TestRegisterBadgeAndAdmit(t *testing.T) {
	mantrap := newMantrap(t, testMantrapConfig())
	registerDoor(t, mantrap, "door-a")
	registerDoor(t, mantrap, "door-b")
	badge := registerBadge(t, mantrap, "badge-1", "alice")
	if badge.BadgeID != "badge-1" || badge.HolderID != "alice" || !badge.Authorized || badge.Epoch != 1 || badge.Revision != 3 {
		t.Fatalf("RegisterBadge = %+v, want an active badge at epoch 1", badge)
	}
	occupant := admitPerson(t, mantrap, "alice", "badge-1")
	if occupant.PersonID != "alice" || occupant.BadgeID != "badge-1" || occupant.Round != 0 || occupant.ExpiresAt != 4 || occupant.Revision != 4 {
		t.Fatalf("Admit = %+v, want alice inside until round 4", occupant)
	}
	if got := mantrap.OccupantCount(); got != 1 {
		t.Fatalf("OccupantCount() = %d, want 1", got)
	}
	if got := mantrap.OpenDoorCount(); got != 0 {
		t.Fatalf("OpenDoorCount() = %d, want 0", got)
	}
	if got := mantrap.EventCount(); got != 1 {
		t.Fatalf("EventCount() = %d, want the admit event", got)
	}
	events := mantrap.Events()
	if len(events) != 1 || events[0].Kind != "admit" || events[0].PersonID != "alice" || events[0].Sealed {
		t.Fatalf("Events() = %+v, want one unsealed admit event", events)
	}
	stats := mantrap.Stats()
	if stats.Doors != 2 || stats.Badges != 1 || stats.Authorized != 1 || stats.Occupants != 1 || stats.Admits != 1 {
		t.Fatalf("Stats() = %+v, want one occupant on two doors", stats)
	}
}

func TestRequestAndCommitDoor(t *testing.T) {
	mantrap := newMantrap(t, testMantrapConfig())
	registerDoor(t, mantrap, "door-a")
	registerDoor(t, mantrap, "door-b")
	registerBadge(t, mantrap, "badge-1", "alice")
	admitPerson(t, mantrap, "alice", "badge-1")
	ticket := requestDoor(t, mantrap, "door-a", "badge-1")
	if ticket.DoorID != "door-a" || ticket.BadgeID != "badge-1" || ticket.PersonID != "alice" {
		t.Fatalf("RequestDoor = %+v, want alice at door-a", ticket)
	}
	if ticket.State != impl.TicketPending || ticket.Round != 0 || ticket.ExpiresAt != 4 || ticket.Generation != 1 || ticket.Revision != 5 {
		t.Fatalf("RequestDoor = %+v, want a pending request at generation 1", ticket)
	}
	door, ok := mantrap.Door("door-a")
	if !ok || door.State != impl.DoorPending || door.Holder != "alice" || door.Epoch != 1 || door.Revision != 5 {
		t.Fatalf("Door(door-a) = %+v/%v, want a pending door held by alice", door, ok)
	}
	if got := mantrap.OpenDoorCount(); got != 0 {
		t.Fatalf("OpenDoorCount() = %d, want 0 before the commit", got)
	}
	committed := commitDoor(t, mantrap, "door-a", ticket.Generation)
	if committed.State != impl.TicketUsed || committed.Revision != 6 {
		t.Fatalf("CommitDoor = %+v, want a used ticket at revision 6", committed)
	}
	door, ok = mantrap.Door("door-a")
	if !ok || door.State != impl.DoorOpen || door.Revision != 6 {
		t.Fatalf("Door(door-a) = %+v/%v, want an open door at revision 6", door, ok)
	}
	if got := mantrap.OpenDoorCount(); got != 1 {
		t.Fatalf("OpenDoorCount() = %d, want 1", got)
	}
	events := mantrap.Events()
	if len(events) != 3 || events[1].Kind != "request" || events[2].Kind != "open" {
		t.Fatalf("Events() = %+v, want admit, request and open", events)
	}
	stats := mantrap.Stats()
	if stats.Requests != 1 || stats.Commits != 1 || stats.OpenDoors != 1 {
		t.Fatalf("Stats() = %+v, want one request and one commit", stats)
	}
}

func TestCloseDoorThenOpenOther(t *testing.T) {
	mantrap := newMantrap(t, testMantrapConfig())
	registerDoor(t, mantrap, "door-a")
	registerDoor(t, mantrap, "door-b")
	registerBadge(t, mantrap, "badge-1", "alice")
	admitPerson(t, mantrap, "alice", "badge-1")
	first := requestDoor(t, mantrap, "door-a", "badge-1")
	commitDoor(t, mantrap, "door-a", first.Generation)
	if err := mantrap.CloseDoor("door-a"); err != nil {
		t.Fatalf("CloseDoor: %v", err)
	}
	if got := mantrap.OpenDoorCount(); got != 0 {
		t.Fatalf("OpenDoorCount() after the close = %d, want 0", got)
	}
	second := requestDoor(t, mantrap, "door-b", "badge-1")
	if second.Generation != 1 || second.ExpiresAt != 4 {
		t.Fatalf("RequestDoor(door-b) = %+v, want generation 1 expiring at round 4", second)
	}
	commitDoor(t, mantrap, "door-b", second.Generation)
	doorB, ok := mantrap.Door("door-b")
	if !ok || doorB.State != impl.DoorOpen {
		t.Fatalf("Door(door-b) = %+v/%v, want an open door", doorB, ok)
	}
	doorA, ok := mantrap.Door("door-a")
	if !ok || doorA.State != impl.DoorClosed {
		t.Fatalf("Door(door-a) = %+v/%v, want a closed door", doorA, ok)
	}
	stats := mantrap.Stats()
	if stats.Commits != 2 || stats.Closes != 1 || stats.OpenDoors != 1 {
		t.Fatalf("Stats() = %+v, want two commits, one close and one open door", stats)
	}
}

func TestOccupancyExpiryAndRenewal(t *testing.T) {
	mantrap := newMantrap(t, testMantrapConfig())
	registerDoor(t, mantrap, "door-a")
	registerBadge(t, mantrap, "badge-1", "alice")
	admitPerson(t, mantrap, "alice", "badge-1")
	if err := mantrap.AdvanceRound(4); err != nil {
		t.Fatalf("AdvanceRound(4): %v", err)
	}
	if _, err := mantrap.RequestDoor("door-a", "badge-1"); !errors.Is(err, impl.ErrOccupancyExpired) {
		t.Fatalf("RequestDoor on an expired occupancy = %v, want ErrOccupancyExpired", err)
	}
	if _, err := mantrap.RenewOccupancy("alice"); !errors.Is(err, impl.ErrOccupancyExpired) {
		t.Fatalf("RenewOccupancy on an expired occupancy = %v, want ErrOccupancyExpired", err)
	}
	if err := mantrap.Exit("alice"); err != nil {
		t.Fatalf("Exit: %v", err)
	}
	if got := mantrap.OccupantCount(); got != 0 {
		t.Fatalf("OccupantCount() = %d, want 0 after the exit", got)
	}
	occupant := admitPerson(t, mantrap, "alice", "badge-1")
	if occupant.ExpiresAt != 8 {
		t.Fatalf("Admit at round 4 = %+v, want expiry at round 8", occupant)
	}
	ticket := requestDoor(t, mantrap, "door-a", "badge-1")
	committed := commitDoor(t, mantrap, "door-a", ticket.Generation)
	if committed.State != impl.TicketUsed {
		t.Fatalf("CommitDoor = %+v, want a used ticket", committed)
	}
	stats := mantrap.Stats()
	if stats.Rejected != 2 || stats.Expired != 2 || stats.Admits != 2 || stats.Exits != 1 {
		t.Fatalf("Stats() = %+v, want two expiry rejections and two admits", stats)
	}
}

func TestRegisterRejectsInvalid(t *testing.T) {
	mantrap := newMantrap(t, testMantrapConfig())
	if _, err := mantrap.RegisterDoor(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterDoor with an empty identifier = %v, want ErrInvalidArgument", err)
	}
	registerDoor(t, mantrap, "door-a")
	registerDoor(t, mantrap, "door-b")
	if _, err := mantrap.RegisterDoor("door-c"); !errors.Is(err, impl.ErrDoorLimit) {
		t.Fatalf("RegisterDoor beyond capacity = %v, want ErrDoorLimit", err)
	}
	if _, err := mantrap.RegisterBadge("", "alice"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterBadge with an empty badge = %v, want ErrInvalidArgument", err)
	}
	if _, err := mantrap.RegisterBadge("badge-1", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RegisterBadge with an empty holder = %v, want ErrInvalidArgument", err)
	}
	registerBadge(t, mantrap, "badge-1", "alice")
	if _, err := mantrap.RegisterBadge("badge-1", "alice"); !errors.Is(err, impl.ErrBadgeExists) {
		t.Fatalf("duplicate RegisterBadge = %v, want ErrBadgeExists", err)
	}
	if _, err := mantrap.Admit("bob", "badge-x"); !errors.Is(err, impl.ErrBadgeUnknown) {
		t.Fatalf("Admit with an unknown badge = %v, want ErrBadgeUnknown", err)
	}
	if _, err := mantrap.Admit("", "badge-1"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Admit with an empty person = %v, want ErrInvalidArgument", err)
	}
	if _, err := mantrap.Admit("bob", "badge-1"); !errors.Is(err, impl.ErrBadgeHolder) {
		t.Fatalf("Admit with another holder's badge = %v, want ErrBadgeHolder", err)
	}
	if got := mantrap.Stats().Rejected; got != 8 {
		t.Fatalf("Stats().Rejected = %d, want 8", got)
	}
	if got := mantrap.DoorCount(); got != 2 {
		t.Fatalf("DoorCount() = %d, want 2", got)
	}
	if got := mantrap.OccupantCount(); got != 0 {
		t.Fatalf("OccupantCount() = %d, want 0", got)
	}
}

func TestRequestDoorRejectsInvalid(t *testing.T) {
	mantrap := newMantrap(t, testMantrapConfig())
	registerDoor(t, mantrap, "door-a")
	registerDoor(t, mantrap, "door-b")
	registerBadge(t, mantrap, "badge-1", "alice")
	registerBadge(t, mantrap, "badge-2", "bob")
	admitPerson(t, mantrap, "alice", "badge-1")
	if _, err := mantrap.RequestDoor("door-x", "badge-1"); !errors.Is(err, impl.ErrDoorUnknown) {
		t.Fatalf("RequestDoor on an unknown door = %v, want ErrDoorUnknown", err)
	}
	if _, err := mantrap.RequestDoor("door-a", "badge-x"); !errors.Is(err, impl.ErrBadgeUnknown) {
		t.Fatalf("RequestDoor with an unknown badge = %v, want ErrBadgeUnknown", err)
	}
	if _, err := mantrap.RequestDoor("door-a", "badge-2"); !errors.Is(err, impl.ErrOccupantUnknown) {
		t.Fatalf("RequestDoor for a person outside = %v, want ErrOccupantUnknown", err)
	}
	ticket := requestDoor(t, mantrap, "door-a", "badge-1")
	if _, err := mantrap.RequestDoor("door-a", "badge-1"); !errors.Is(err, impl.ErrDoorState) {
		t.Fatalf("duplicate RequestDoor = %v, want ErrDoorState", err)
	}
	if _, err := mantrap.RevokeBadge("badge-1"); err != nil {
		t.Fatalf("RevokeBadge: %v", err)
	}
	if _, err := mantrap.RequestDoor("door-b", "badge-1"); !errors.Is(err, impl.ErrBadgeRevoked) {
		t.Fatalf("RequestDoor with a revoked badge = %v, want ErrBadgeRevoked", err)
	}
	if got := mantrap.Stats().Rejected; got != 5 {
		t.Fatalf("Stats().Rejected = %d, want 5", got)
	}
	if ticket.Generation != 1 || ticket.State != impl.TicketPending {
		t.Fatalf("first ticket = %+v, want an untouched pending request", ticket)
	}
}

func TestCommitAndCloseRejectInvalid(t *testing.T) {
	mantrap := newMantrap(t, testMantrapConfig())
	registerDoor(t, mantrap, "door-a")
	registerDoor(t, mantrap, "door-b")
	registerBadge(t, mantrap, "badge-1", "alice")
	admitPerson(t, mantrap, "alice", "badge-1")
	ticketA := requestDoor(t, mantrap, "door-a", "badge-1")
	if _, err := mantrap.CommitDoor("door-b", ticketA.Generation); !errors.Is(err, impl.ErrDoorState) {
		t.Fatalf("CommitDoor on a closed door without a request = %v, want ErrDoorState", err)
	}
	commitDoor(t, mantrap, "door-a", ticketA.Generation)
	if _, err := mantrap.CommitDoor("door-a", ticketA.Generation); !errors.Is(err, impl.ErrDoorState) {
		t.Fatalf("CommitDoor on an open door = %v, want ErrDoorState", err)
	}
	if err := mantrap.CloseDoor("door-a"); err != nil {
		t.Fatalf("CloseDoor: %v", err)
	}
	if err := mantrap.CloseDoor("door-a"); !errors.Is(err, impl.ErrDoorState) {
		t.Fatalf("repeated CloseDoor = %v, want ErrDoorState", err)
	}
	if err := mantrap.Exit("alice"); err != nil {
		t.Fatalf("Exit: %v", err)
	}
	admitPerson(t, mantrap, "alice", "badge-1")
	ticketB := requestDoor(t, mantrap, "door-b", "badge-1")
	if err := mantrap.AdvanceRound(4); err != nil {
		t.Fatalf("AdvanceRound(4): %v", err)
	}
	if _, err := mantrap.CommitDoor("door-b", ticketB.Generation); !errors.Is(err, impl.ErrTicketExpired) {
		t.Fatalf("CommitDoor of an expired request = %v, want ErrTicketExpired", err)
	}
	if err := mantrap.Exit("alice"); err != nil {
		t.Fatalf("Exit after the expired request: %v", err)
	}
	admitPerson(t, mantrap, "alice", "badge-1")
	fresh := requestDoor(t, mantrap, "door-b", "badge-1")
	if fresh.Generation != 2 || fresh.ExpiresAt != 8 {
		t.Fatalf("RequestDoor after the expired request = %+v, want generation 2 expiring at round 8", fresh)
	}
	commitDoor(t, mantrap, "door-b", fresh.Generation)
	if got := mantrap.Stats().Rejected; got != 4 {
		t.Fatalf("Stats().Rejected = %d, want 4", got)
	}
	if got := mantrap.OpenDoorCount(); got != 1 {
		t.Fatalf("OpenDoorCount() = %d, want 1", got)
	}
}

func TestOccupantAndBadgeCapacity(t *testing.T) {
	cfg := testMantrapConfig()
	cfg.MaxOccupants = 2
	cfg.BadgeCap = 3
	mantrap := newMantrap(t, cfg)
	registerBadge(t, mantrap, "badge-1", "alice")
	registerBadge(t, mantrap, "badge-2", "bob")
	registerBadge(t, mantrap, "badge-3", "carol")
	admitPerson(t, mantrap, "alice", "badge-1")
	admitPerson(t, mantrap, "bob", "badge-2")
	if _, err := mantrap.Admit("carol", "badge-3"); !errors.Is(err, impl.ErrOccupantLimit) {
		t.Fatalf("Admit beyond capacity = %v, want ErrOccupantLimit", err)
	}
	if _, err := mantrap.RegisterBadge("badge-4", "dave"); !errors.Is(err, impl.ErrBadgeLimit) {
		t.Fatalf("RegisterBadge beyond capacity = %v, want ErrBadgeLimit", err)
	}
	if got := mantrap.OccupantCount(); got != 2 {
		t.Fatalf("OccupantCount() = %d, want 2", got)
	}
	if got := mantrap.BadgeCount(); got != 3 {
		t.Fatalf("BadgeCount() = %d, want 3", got)
	}
	if got := mantrap.Stats().Rejected; got != 2 {
		t.Fatalf("Stats().Rejected = %d, want 2", got)
	}
}

func TestSealStaysWithinBudget(t *testing.T) {
	cfg := testMantrapConfig()
	cfg.EventCap = 2
	cfg.OpenRounds = 4
	mantrap := newMantrap(t, cfg)
	registerDoor(t, mantrap, "door-a")
	registerDoor(t, mantrap, "door-b")
	registerBadge(t, mantrap, "badge-1", "alice")
	admitPerson(t, mantrap, "alice", "badge-1")
	if err := mantrap.Exit("alice"); err != nil {
		t.Fatalf("Exit: %v", err)
	}
	admitPerson(t, mantrap, "alice", "badge-1")
	ticket := requestDoor(t, mantrap, "door-a", "badge-1")
	commitDoor(t, mantrap, "door-a", ticket.Generation)
	if got := mantrap.EventCount(); got != 5 {
		t.Fatalf("EventCount() = %d, want five events", got)
	}
	genBefore := mantrap.Generation()
	revBefore := mantrap.Revision()
	first, err := mantrap.Seal()
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if first.Events != 2 || first.Segment != 1 || first.Occupants != 1 || first.OpenDoors != 1 || first.Dropped != 0 {
		t.Fatalf("Seal = %+v, want two events sealed into segment 1", first)
	}
	if first.BudgetLeft != 0 || first.Round != 0 {
		t.Fatalf("Seal = %+v, want an exhausted budget at round 0", first)
	}
	if first.Generation != genBefore+1 || first.Revision != revBefore+1 {
		t.Fatalf("Seal = %+v, want one generation and revision step from %d/%d", first, genBefore, revBefore)
	}
	second, err := mantrap.Seal()
	if err != nil {
		t.Fatalf("second Seal: %v", err)
	}
	if second.Events != 2 || second.Segment != 2 || second.BudgetLeft != 0 {
		t.Fatalf("second Seal = %+v, want two more events in segment 2", second)
	}
	third, err := mantrap.Seal()
	if err != nil {
		t.Fatalf("third Seal: %v", err)
	}
	if third.Events != 1 || third.Segment != 3 || third.BudgetLeft != 1 {
		t.Fatalf("third Seal = %+v, want the last event in segment 3", third)
	}
	empty, err := mantrap.Seal()
	if err != nil {
		t.Fatalf("empty Seal: %v", err)
	}
	if empty.Events != 0 || empty.Dropped != 0 || empty.Segment != 3 || empty.BudgetLeft != cfg.EventCap {
		t.Fatalf("empty Seal = %+v, want no work at segment 3", empty)
	}
	if empty.Generation != genBefore+3 || empty.Revision != revBefore+3 {
		t.Fatalf("empty Seal = %+v, want no generation or revision change", empty)
	}
	if err := mantrap.AdvanceRound(4); err != nil {
		t.Fatalf("AdvanceRound(4): %v", err)
	}
	sealed := mantrap.Stats().Sealed
	dropped, err := mantrap.Seal()
	if err != nil {
		t.Fatalf("Seal with an expired occupancy: %v", err)
	}
	if dropped.Events != 0 || dropped.Dropped != 1 || dropped.Occupants != 0 || dropped.OpenDoors != 1 || dropped.Segment != 3 {
		t.Fatalf("Seal = %+v, want the expired occupancy dropped at segment 3", dropped)
	}
	if got := mantrap.Stats().Sealed; got != sealed {
		t.Fatalf("Stats().Sealed = %d, want %d because no event was sealed", got, sealed)
	}
	if got := mantrap.Stats().Expired; got != 1 {
		t.Fatalf("Stats().Expired = %d, want 1", got)
	}
}

func TestSnapshotRoundTripKeepsDoorState(t *testing.T) {
	cfg := testMantrapConfig()
	mantrap := newMantrap(t, cfg)
	registerDoor(t, mantrap, "door-a")
	registerDoor(t, mantrap, "door-b")
	registerBadge(t, mantrap, "badge-1", "alice")
	admitPerson(t, mantrap, "alice", "badge-1")
	first := requestDoor(t, mantrap, "door-a", "badge-1")
	commitDoor(t, mantrap, "door-a", first.Generation)
	pending := requestDoor(t, mantrap, "door-b", "badge-1")
	gen := mantrap.Generation()
	rev := mantrap.Revision()
	data, err := mantrap.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewMantrap(impl.MantrapConfig{MaxOccupants: 1, OpenRounds: 1, EventCap: 1, BadgeCap: 1})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Round(); got != 0 {
		t.Fatalf("Round() after restore = %d, want 0", got)
	}
	if got := fresh.Generation(); got != gen {
		t.Fatalf("Generation() after restore = %d, want %d", got, gen)
	}
	if got := fresh.Revision(); got != rev {
		t.Fatalf("Revision() after restore = %d, want %d", got, rev)
	}
	if got := fresh.Segment(); got != 0 {
		t.Fatalf("Segment() after restore = %d, want 0", got)
	}
	if got := fresh.DoorCount(); got != 2 {
		t.Fatalf("DoorCount() after restore = %d, want 2", got)
	}
	if got := fresh.OccupantCount(); got != 1 {
		t.Fatalf("OccupantCount() after restore = %d, want 1", got)
	}
	if got := fresh.OpenDoorCount(); got != 1 {
		t.Fatalf("OpenDoorCount() after restore = %d, want 1", got)
	}
	doorA, ok := fresh.Door("door-a")
	if !ok || doorA.State != impl.DoorOpen {
		t.Fatalf("Door(door-a) after restore = %+v/%v, want an open door", doorA, ok)
	}
	doorB, ok := fresh.Door("door-b")
	if !ok || doorB.State != impl.DoorPending || doorB.Epoch != 1 {
		t.Fatalf("Door(door-b) after restore = %+v/%v, want a pending door", doorB, ok)
	}
	ticket, ok := fresh.Ticket("door-b")
	if !ok || ticket.State != impl.TicketPending || ticket.Generation != pending.Generation || ticket.ExpiresAt != 4 {
		t.Fatalf("Ticket(door-b) after restore = %+v/%v, want the pending request", ticket, ok)
	}
	if got := fresh.EventCount(); got != 4 {
		t.Fatalf("EventCount() after restore = %d, want four events", got)
	}
	if err := fresh.CloseDoor("door-a"); err != nil {
		t.Fatalf("CloseDoor after restore: %v", err)
	}
	commitDoor(t, fresh, "door-b", ticket.Generation)
	if got := fresh.OpenDoorCount(); got != 1 {
		t.Fatalf("OpenDoorCount() after the commit = %d, want 1", got)
	}
	stats := fresh.Stats()
	if stats.Admits != 1 || stats.Requests != 2 || stats.Commits != 2 || stats.Closes != 1 {
		t.Fatalf("Stats() after restore = %+v, want the restored counters plus the new close and commit", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	mantrap := newMantrap(t, testMantrapConfig())
	registerDoor(t, mantrap, "door-a")
	registerBadge(t, mantrap, "badge-1", "alice")
	admitPerson(t, mantrap, "alice", "badge-1")
	gen := mantrap.Generation()
	rev := mantrap.Revision()
	good, err := mantrap.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(good) < 2 {
		t.Fatalf("Snapshot returned %d bytes, want a complete payload", len(good))
	}
	payloads := [][]byte{
		nil,
		[]byte("not-a-mantrap-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := mantrap.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		if got := mantrap.Generation(); got != gen {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, gen)
		}
		if got := mantrap.Revision(); got != rev {
			t.Fatalf("Revision() after rejected payload %d = %d, want %d", i, got, rev)
		}
		occupant, ok := mantrap.Occupant("alice")
		if !ok || occupant.BadgeID != "badge-1" {
			t.Fatalf("Occupant(alice) after rejected payload %d = %+v/%v, want the live occupancy", i, occupant, ok)
		}
	}
	if _, err := mantrap.RequestDoor("door-a", "badge-1"); err != nil {
		t.Fatalf("RequestDoor after rejected payloads: %v", err)
	}
}

func TestParallelOccupancies(t *testing.T) {
	cfg := testMantrapConfig()
	cfg.MaxOccupants = 8
	cfg.BadgeCap = 8
	mantrap := newMantrap(t, cfg)
	for i := 0; i < 6; i++ {
		registerBadge(t, mantrap, fmt.Sprintf("badge-%d", i), fmt.Sprintf("person-%d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			personID := fmt.Sprintf("person-%d", index)
			badgeID := fmt.Sprintf("badge-%d", index)
			if _, err := mantrap.Admit(personID, badgeID); err != nil {
				failures <- fmt.Errorf("Admit(%s): %w", personID, err)
				return
			}
			if _, err := mantrap.RenewOccupancy(personID); err != nil {
				failures <- fmt.Errorf("RenewOccupancy(%s): %w", personID, err)
				return
			}
			if err := mantrap.Exit(personID); err != nil {
				failures <- fmt.Errorf("Exit(%s): %w", personID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel occupancy: %v", err)
	}
	if got := mantrap.OccupantCount(); got != 0 {
		t.Fatalf("OccupantCount() = %d, want 0", got)
	}
	stats := mantrap.Stats()
	if stats.Admits != 6 || stats.Renews != 6 || stats.Exits != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six admits, renewals and exits", stats)
	}
}
