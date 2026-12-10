package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-conveyor-surface-handoff"
)

func testConveyorConfig() impl.ConveyorConfig {
	return impl.ConveyorConfig{
		MaxBelts:    8,
		MaxEntities: 8,
		MaxHandoffs: 4,
		ScanBudget:  4,
	}
}

func newConveyorLedger(t *testing.T, cfg impl.ConveyorConfig) *impl.ConveyorSurfaceLedger {
	t.Helper()
	return impl.NewConveyorSurfaceLedger(cfg)
}

func addConveyorBelt(t *testing.T, ledger *impl.ConveyorSurfaceLedger, beltID, surface, direction string, speed int) impl.ConveyorBelt {
	t.Helper()
	belt, err := ledger.AddBelt(impl.ConveyorBelt{ID: beltID, Surface: surface, Direction: direction, Speed: speed})
	if err != nil {
		t.Fatalf("AddBelt(%s, %s, %s, %d): %v", beltID, surface, direction, speed, err)
	}
	return belt
}

func attachConveyorEntity(t *testing.T, ledger *impl.ConveyorSurfaceLedger, entityID, beltID string) impl.ConveyorHolder {
	t.Helper()
	holder, err := ledger.Attach(entityID, beltID)
	if err != nil {
		t.Fatalf("Attach(%s, %s): %v", entityID, beltID, err)
	}
	return holder
}

func beginConveyorHandoff(t *testing.T, ledger *impl.ConveyorSurfaceLedger, entityID, fromBelt, toBelt string) impl.HandoffTicket {
	t.Helper()
	ticket, err := ledger.BeginHandoff(entityID, fromBelt, toBelt)
	if err != nil {
		t.Fatalf("BeginHandoff(%s, %s, %s): %v", entityID, fromBelt, toBelt, err)
	}
	return ticket
}

func commitConveyorHandoff(t *testing.T, ledger *impl.ConveyorSurfaceLedger, entityID string) impl.HandoffReceipt {
	t.Helper()
	receipt, err := ledger.CommitHandoff(entityID)
	if err != nil {
		t.Fatalf("CommitHandoff(%s): %v", entityID, err)
	}
	return receipt
}

func TestNewConveyorLedgerStartsEmpty(t *testing.T) {
	cfg := testConveyorConfig()
	ledger := newConveyorLedger(t, cfg)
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
	if stats.Belts != 0 || stats.Active != 0 || stats.Entities != 0 || stats.Handoffs != 0 || stats.Detaches != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	if got := ledger.Belts(); len(got) != 0 {
		t.Fatalf("Belts() = %+v, want no belts", got)
	}
	if _, ok := ledger.Belt("belt-a"); ok {
		t.Fatal("Belt reported a belt that was never registered")
	}
	if _, ok := ledger.Direction("belt-a"); ok {
		t.Fatal("Direction reported a belt that was never registered")
	}
	if _, ok := ledger.Speed("belt-a"); ok {
		t.Fatal("Speed reported a belt that was never registered")
	}
	if _, ok := ledger.Holder("entity-a"); ok {
		t.Fatal("Holder reported an entity that was never carried")
	}
	if got := ledger.Holders("belt-a"); len(got) != 0 {
		t.Fatalf("Holders(belt-a) = %+v, want none", got)
	}
	if got := ledger.SurfaceHolders("surface-a"); len(got) != 0 {
		t.Fatalf("SurfaceHolders(surface-a) = %+v, want none", got)
	}
	if _, ok := ledger.Pending("entity-a"); ok {
		t.Fatal("Pending reported a handoff that was never started")
	}
	belt := addConveyorBelt(t, ledger, "belt-a", "surface-a", impl.DirectionForward, 2)
	if belt.ID != "belt-a" || belt.Surface != "surface-a" || belt.Direction != impl.DirectionForward || belt.Speed != 2 || belt.Generation != 1 || !belt.Active || belt.Holders != 0 {
		t.Fatalf("AddBelt = %+v, want an active first generation belt", belt)
	}
	if got := ledger.Revision(); got != 1 {
		t.Fatalf("Revision() after the first belt = %d, want 1", got)
	}
	stats = ledger.Stats()
	if stats.Belts != 1 || stats.Active != 1 {
		t.Fatalf("Stats() = %+v, want one active belt", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testConveyorConfig()
	ledger := newConveyorLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.ConveyorConfig
	}{
		{"zero belts", impl.ConveyorConfig{MaxBelts: 0, MaxEntities: 2, MaxHandoffs: 2, ScanBudget: 2}},
		{"negative entities", impl.ConveyorConfig{MaxBelts: 2, MaxEntities: -1, MaxHandoffs: 2, ScanBudget: 2}},
		{"zero handoffs", impl.ConveyorConfig{MaxBelts: 2, MaxEntities: 2, MaxHandoffs: 0, ScanBudget: 2}},
		{"negative scan", impl.ConveyorConfig{MaxBelts: 2, MaxEntities: 2, MaxHandoffs: 2, ScanBudget: -4}},
		{"all zero", impl.ConveyorConfig{}},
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
	wider.MaxBelts = 12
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
	cfg := testConveyorConfig()
	ledger := newConveyorLedger(t, cfg)
	addConveyorBelt(t, ledger, "belt-a", "surface-a", impl.DirectionForward, 2)
	addConveyorBelt(t, ledger, "belt-b", "surface-b", impl.DirectionForward, 3)
	addConveyorBelt(t, ledger, "belt-c", "surface-c", impl.DirectionForward, 4)
	attachConveyorEntity(t, ledger, "entity-a", "belt-a")
	attachConveyorEntity(t, ledger, "entity-b", "belt-a")
	tight := cfg
	tight.MaxBelts = 2
	tight.MaxEntities = 1
	tight.MaxHandoffs = 1
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Belts(); len(got) != 3 {
		t.Fatalf("Belts() after shrinking = %+v, want all three belts preserved", got)
	}
	if got := ledger.Holders("belt-a"); len(got) != 2 {
		t.Fatalf("Holders(belt-a) after shrinking = %+v, want both entities preserved", got)
	}
	if _, err := ledger.AddBelt(impl.ConveyorBelt{ID: "belt-d", Surface: "surface-d", Direction: impl.DirectionForward, Speed: 2}); !errors.Is(err, impl.ErrBeltLimit) {
		t.Fatalf("AddBelt beyond the shrunk belt bound = %v, want ErrBeltLimit", err)
	}
	if _, err := ledger.Attach("entity-c", "belt-b"); !errors.Is(err, impl.ErrEntityLimit) {
		t.Fatalf("Attach beyond the shrunk entity bound = %v, want ErrEntityLimit", err)
	}
	pending := beginConveyorHandoff(t, ledger, "entity-a", "belt-a", "belt-b")
	if pending.FromBelt != "belt-a" || pending.ToBelt != "belt-b" {
		t.Fatalf("BeginHandoff after shrinking = %+v, want the preserved belts", pending)
	}
	if _, err := ledger.BeginHandoff("entity-b", "belt-a", "belt-b"); !errors.Is(err, impl.ErrHandoffLimit) {
		t.Fatalf("BeginHandoff beyond the shrunk handoff bound = %v, want ErrHandoffLimit", err)
	}
	receipt := commitConveyorHandoff(t, ledger, "entity-a")
	if receipt.ToBelt != "belt-b" || receipt.Surface != "surface-b" {
		t.Fatalf("CommitHandoff after shrinking = %+v, want the preserved arrival surface", receipt)
	}
	stats := ledger.Stats()
	if stats.Belts != 3 || stats.Entities != 2 || stats.Handoffs != 1 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want three belts and one handoff", stats)
	}
}

func TestAttachAndHandoffMovesHolder(t *testing.T) {
	ledger := newConveyorLedger(t, testConveyorConfig())
	addConveyorBelt(t, ledger, "belt-a", "surface-a", impl.DirectionForward, 2)
	addConveyorBelt(t, ledger, "belt-b", "surface-b", impl.DirectionForward, 3)
	holder := attachConveyorEntity(t, ledger, "entity-a", "belt-a")
	if holder.EntityID != "entity-a" || holder.BeltID != "belt-a" || holder.Surface != "surface-a" || holder.Generation != 1 {
		t.Fatalf("Attach = %+v, want the entity on the first generation surface", holder)
	}
	ticket := beginConveyorHandoff(t, ledger, "entity-a", "belt-a", "belt-b")
	if ticket.EntityID != "entity-a" || ticket.FromBelt != "belt-a" || ticket.ToBelt != "belt-b" || ticket.FromGeneration != 1 || ticket.ToGeneration != 1 || ticket.Token == 0 {
		t.Fatalf("BeginHandoff = %+v, want both first generation surfaces captured", ticket)
	}
	stored, ok := ledger.Pending("entity-a")
	if !ok || stored.Token != ticket.Token {
		t.Fatalf("Pending(entity-a) = %+v/%v, want the captured ticket", stored, ok)
	}
	receipt := commitConveyorHandoff(t, ledger, "entity-a")
	if receipt.FromBelt != "belt-a" || receipt.ToBelt != "belt-b" || receipt.Surface != "surface-b" || receipt.Generation != 1 || receipt.Token != ticket.Token {
		t.Fatalf("CommitHandoff = %+v, want the entity moved to surface-b", receipt)
	}
	if _, ok := ledger.Pending("entity-a"); ok {
		t.Fatal("Pending reported the ticket after the commit")
	}
	holder, ok = ledger.Holder("entity-a")
	if !ok || holder.BeltID != "belt-b" || holder.Surface != "surface-b" || holder.Generation != 1 {
		t.Fatalf("Holder after the handoff = %+v/%v, want the entity on surface-b", holder, ok)
	}
	from, ok := ledger.Belt("belt-a")
	if !ok || from.Holders != 0 {
		t.Fatalf("Belt(belt-a) after the handoff = %+v/%v, want no holders", from, ok)
	}
	to, ok := ledger.Belt("belt-b")
	if !ok || to.Holders != 1 {
		t.Fatalf("Belt(belt-b) after the handoff = %+v/%v, want one holder", to, ok)
	}
	stats := ledger.Stats()
	if stats.Handoffs != 1 || stats.Detaches != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one handoff", stats)
	}
}

func TestReverseAndStopAffectHolders(t *testing.T) {
	ledger := newConveyorLedger(t, testConveyorConfig())
	addConveyorBelt(t, ledger, "belt-a", "surface-a", impl.DirectionForward, 2)
	addConveyorBelt(t, ledger, "belt-b", "surface-b", impl.DirectionForward, 3)
	attachConveyorEntity(t, ledger, "entity-a", "belt-a")
	reversed, err := ledger.Reverse("belt-a")
	if err != nil {
		t.Fatalf("Reverse: %v", err)
	}
	if reversed.Direction != impl.DirectionReverse || reversed.Generation != 2 || !reversed.Active || reversed.Holders != 1 {
		t.Fatalf("Reverse = %+v, want the second generation belt still carrying the entity", reversed)
	}
	holder, ok := ledger.Holder("entity-a")
	if !ok || holder.BeltID != "belt-a" || holder.Generation != 2 {
		t.Fatalf("Holder after the reversal = %+v/%v, want the new belt generation", holder, ok)
	}
	stopped, err := ledger.Stop("belt-a")
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if stopped.Active || stopped.Holders != 0 {
		t.Fatalf("Stop = %+v, want a stopped belt without holders", stopped)
	}
	if _, ok := ledger.Holder("entity-a"); ok {
		t.Fatal("Holder still reported the entity after the belt was stopped")
	}
	if got := ledger.Holders("belt-a"); len(got) != 0 {
		t.Fatalf("Holders(belt-a) = %+v, want none", got)
	}
	if got := ledger.SurfaceHolders("surface-a"); len(got) != 0 {
		t.Fatalf("SurfaceHolders(surface-a) = %+v, want none", got)
	}
	again := attachConveyorEntity(t, ledger, "entity-a", "belt-b")
	if again.BeltID != "belt-b" || again.Generation != 1 {
		t.Fatalf("Attach after the stop = %+v, want the released entity on belt-b", again)
	}
	stats := ledger.Stats()
	if stats.Entities != 1 || stats.Detaches != 1 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one detachment", stats)
	}
}

func TestDetachAndAbortHandoff(t *testing.T) {
	ledger := newConveyorLedger(t, testConveyorConfig())
	addConveyorBelt(t, ledger, "belt-a", "surface-a", impl.DirectionForward, 2)
	addConveyorBelt(t, ledger, "belt-b", "surface-b", impl.DirectionForward, 3)
	attachConveyorEntity(t, ledger, "entity-a", "belt-a")
	beginConveyorHandoff(t, ledger, "entity-a", "belt-a", "belt-b")
	if err := ledger.AbortHandoff("entity-a"); err != nil {
		t.Fatalf("AbortHandoff: %v", err)
	}
	if _, ok := ledger.Pending("entity-a"); ok {
		t.Fatal("Pending reported the ticket after the abort")
	}
	holder, ok := ledger.Holder("entity-a")
	if !ok || holder.BeltID != "belt-a" {
		t.Fatalf("Holder after the abort = %+v/%v, want the entity on belt-a", holder, ok)
	}
	if _, err := ledger.CommitHandoff("entity-a"); !errors.Is(err, impl.ErrHandoffUnknown) {
		t.Fatalf("CommitHandoff after the abort = %v, want ErrHandoffUnknown", err)
	}
	released, err := ledger.Detach("entity-a")
	if err != nil {
		t.Fatalf("Detach: %v", err)
	}
	if released.BeltID != "belt-a" || released.Surface != "surface-a" {
		t.Fatalf("Detach = %+v, want the entity released from belt-a", released)
	}
	if _, err := ledger.Detach("entity-a"); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("repeated Detach = %v, want ErrEntityUnknown", err)
	}
	line, ok := ledger.Belt("belt-a")
	if !ok || line.Holders != 0 {
		t.Fatalf("Belt(belt-a) after the release = %+v/%v, want no holders", line, ok)
	}
	stats := ledger.Stats()
	if stats.Entities != 0 || stats.Detaches != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want one detachment and two rejections", stats)
	}
}

func TestQueriesTrackSurfaceAndBelt(t *testing.T) {
	ledger := newConveyorLedger(t, testConveyorConfig())
	addConveyorBelt(t, ledger, "belt-a", "surface-a", impl.DirectionForward, 2)
	addConveyorBelt(t, ledger, "belt-b", "surface-b", impl.DirectionReverse, 3)
	if got, ok := ledger.Direction("belt-a"); !ok || got != impl.DirectionForward {
		t.Fatalf("Direction(belt-a) = %q/%v, want forward", got, ok)
	}
	if got, ok := ledger.Speed("belt-a"); !ok || got != 2 {
		t.Fatalf("Speed(belt-a) = %d/%v, want 2", got, ok)
	}
	if got, ok := ledger.Direction("belt-b"); !ok || got != impl.DirectionReverse {
		t.Fatalf("Direction(belt-b) = %q/%v, want reverse", got, ok)
	}
	if got, ok := ledger.Speed("belt-b"); !ok || got != 3 {
		t.Fatalf("Speed(belt-b) = %d/%v, want 3", got, ok)
	}
	attachConveyorEntity(t, ledger, "entity-a", "belt-a")
	attachConveyorEntity(t, ledger, "entity-b", "belt-a")
	attachConveyorEntity(t, ledger, "entity-c", "belt-b")
	first := ledger.Holders("belt-a")
	if len(first) != 2 || first[0] != "entity-a" || first[1] != "entity-b" {
		t.Fatalf("Holders(belt-a) = %+v, want entity-a then entity-b", first)
	}
	surfaceA := ledger.SurfaceHolders("surface-a")
	if len(surfaceA) != 2 || surfaceA[0] != "entity-a" || surfaceA[1] != "entity-b" {
		t.Fatalf("SurfaceHolders(surface-a) = %+v, want both entities", surfaceA)
	}
	surfaceB := ledger.SurfaceHolders("surface-b")
	if len(surfaceB) != 1 || surfaceB[0] != "entity-c" {
		t.Fatalf("SurfaceHolders(surface-b) = %+v, want entity-c", surfaceB)
	}
	if got := ledger.SurfaceHolders("surface-z"); len(got) != 0 {
		t.Fatalf("SurfaceHolders(surface-z) = %+v, want none", got)
	}
	holder, ok := ledger.Holder("entity-c")
	if !ok || holder.Surface != "surface-b" || holder.BeltID != "belt-b" {
		t.Fatalf("Holder(entity-c) = %+v/%v, want the reverse belt", holder, ok)
	}
	stats := ledger.Stats()
	if stats.Entities != 3 || stats.Handoffs != 0 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want three carried entities", stats)
	}
}

func TestAttachRejectsBadState(t *testing.T) {
	ledger := newConveyorLedger(t, testConveyorConfig())
	addConveyorBelt(t, ledger, "belt-a", "surface-a", impl.DirectionForward, 2)
	addConveyorBelt(t, ledger, "belt-b", "surface-b", impl.DirectionForward, 3)
	if _, err := ledger.Stop("belt-b"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := ledger.Attach("", "belt-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Attach with an empty entity = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Attach("entity-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Attach with an empty belt = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Attach("entity-a", "belt-x"); !errors.Is(err, impl.ErrBeltUnknown) {
		t.Fatalf("Attach on an unknown belt = %v, want ErrBeltUnknown", err)
	}
	if _, err := ledger.Attach("entity-a", "belt-b"); !errors.Is(err, impl.ErrBeltInactive) {
		t.Fatalf("Attach on a stopped belt = %v, want ErrBeltInactive", err)
	}
	attachConveyorEntity(t, ledger, "entity-a", "belt-a")
	if _, err := ledger.Attach("entity-a", "belt-a"); !errors.Is(err, impl.ErrEntityExists) {
		t.Fatalf("duplicate Attach = %v, want ErrEntityExists", err)
	}
	if _, err := ledger.Detach("entity-x"); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("Detach of an unknown entity = %v, want ErrEntityUnknown", err)
	}
	stats := ledger.Stats()
	if stats.Entities != 1 || stats.Rejected != 6 || stats.Active != 1 {
		t.Fatalf("Stats() = %+v, want six rejections and one active belt", stats)
	}
}

func TestBeginHandoffRejectsConflict(t *testing.T) {
	ledger := newConveyorLedger(t, testConveyorConfig())
	addConveyorBelt(t, ledger, "belt-a", "surface-a", impl.DirectionForward, 2)
	addConveyorBelt(t, ledger, "belt-b", "surface-b", impl.DirectionForward, 3)
	addConveyorBelt(t, ledger, "belt-c", "surface-c", impl.DirectionReverse, 3)
	addConveyorBelt(t, ledger, "belt-d", "surface-d", impl.DirectionForward, 3)
	if _, err := ledger.Stop("belt-d"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := ledger.BeginHandoff("entity-a", "belt-a", "belt-x"); !errors.Is(err, impl.ErrBeltUnknown) {
		t.Fatalf("BeginHandoff with an unknown arrival belt = %v, want ErrBeltUnknown", err)
	}
	if _, err := ledger.BeginHandoff("entity-a", "belt-x", "belt-a"); !errors.Is(err, impl.ErrBeltUnknown) {
		t.Fatalf("BeginHandoff with an unknown departure belt = %v, want ErrBeltUnknown", err)
	}
	if _, err := ledger.BeginHandoff("entity-a", "belt-a", "belt-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginHandoff onto the same belt = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.BeginHandoff("entity-a", "belt-d", "belt-a"); !errors.Is(err, impl.ErrBeltInactive) {
		t.Fatalf("BeginHandoff from a stopped belt = %v, want ErrBeltInactive", err)
	}
	if _, err := ledger.BeginHandoff("entity-a", "belt-a", "belt-c"); !errors.Is(err, impl.ErrDirection) {
		t.Fatalf("BeginHandoff across directions = %v, want ErrDirection", err)
	}
	if _, err := ledger.BeginHandoff("entity-a", "belt-a", "belt-b"); !errors.Is(err, impl.ErrEntityUnknown) {
		t.Fatalf("BeginHandoff for an uncarried entity = %v, want ErrEntityUnknown", err)
	}
	attachConveyorEntity(t, ledger, "entity-a", "belt-a")
	first := beginConveyorHandoff(t, ledger, "entity-a", "belt-a", "belt-b")
	if first.Token == 0 {
		t.Fatal("BeginHandoff returned no ticket token")
	}
	if _, err := ledger.BeginHandoff("entity-a", "belt-a", "belt-b"); !errors.Is(err, impl.ErrHandoffPending) {
		t.Fatalf("second BeginHandoff for the same entity = %v, want ErrHandoffPending", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 7 || stats.Entities != 1 || stats.Active != 3 {
		t.Fatalf("Stats() = %+v, want seven rejections", stats)
	}
}

func TestCommitHandoffRejectsMissingTicket(t *testing.T) {
	ledger := newConveyorLedger(t, testConveyorConfig())
	addConveyorBelt(t, ledger, "belt-a", "surface-a", impl.DirectionForward, 2)
	addConveyorBelt(t, ledger, "belt-b", "surface-b", impl.DirectionForward, 3)
	if _, err := ledger.CommitHandoff("entity-a"); !errors.Is(err, impl.ErrHandoffUnknown) {
		t.Fatalf("CommitHandoff without a ticket = %v, want ErrHandoffUnknown", err)
	}
	if err := ledger.AbortHandoff("entity-a"); !errors.Is(err, impl.ErrHandoffUnknown) {
		t.Fatalf("AbortHandoff without a ticket = %v, want ErrHandoffUnknown", err)
	}
	attachConveyorEntity(t, ledger, "entity-a", "belt-a")
	beginConveyorHandoff(t, ledger, "entity-a", "belt-a", "belt-b")
	receipt := commitConveyorHandoff(t, ledger, "entity-a")
	if receipt.ToBelt != "belt-b" {
		t.Fatalf("CommitHandoff = %+v, want the entity moved", receipt)
	}
	if _, err := ledger.CommitHandoff("entity-a"); !errors.Is(err, impl.ErrHandoffUnknown) {
		t.Fatalf("repeated CommitHandoff = %v, want ErrHandoffUnknown", err)
	}
	if err := ledger.AbortHandoff("entity-a"); !errors.Is(err, impl.ErrHandoffUnknown) {
		t.Fatalf("AbortHandoff after the commit = %v, want ErrHandoffUnknown", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 4 || stats.Handoffs != 1 || stats.Entities != 1 {
		t.Fatalf("Stats() = %+v, want four rejections and one handoff", stats)
	}
}

func TestBeltAndEntityCapacity(t *testing.T) {
	cfg := testConveyorConfig()
	cfg.MaxBelts = 2
	cfg.MaxEntities = 2
	cfg.MaxHandoffs = 1
	ledger := newConveyorLedger(t, cfg)
	addConveyorBelt(t, ledger, "belt-a", "surface-a", impl.DirectionForward, 2)
	addConveyorBelt(t, ledger, "belt-b", "surface-b", impl.DirectionForward, 3)
	if _, err := ledger.AddBelt(impl.ConveyorBelt{ID: "belt-c", Surface: "surface-c", Direction: impl.DirectionForward, Speed: 2}); !errors.Is(err, impl.ErrBeltLimit) {
		t.Fatalf("AddBelt at the belt bound = %v, want ErrBeltLimit", err)
	}
	attachConveyorEntity(t, ledger, "entity-a", "belt-a")
	attachConveyorEntity(t, ledger, "entity-b", "belt-b")
	if _, err := ledger.Attach("entity-c", "belt-a"); !errors.Is(err, impl.ErrEntityLimit) {
		t.Fatalf("Attach at the entity bound = %v, want ErrEntityLimit", err)
	}
	beginConveyorHandoff(t, ledger, "entity-a", "belt-a", "belt-b")
	if _, err := ledger.BeginHandoff("entity-b", "belt-b", "belt-a"); !errors.Is(err, impl.ErrHandoffLimit) {
		t.Fatalf("BeginHandoff at the handoff bound = %v, want ErrHandoffLimit", err)
	}
	stats := ledger.Stats()
	if stats.Belts != 2 || stats.Entities != 2 || stats.Active != 2 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want two belts and one pending handoff", stats)
	}
}

func TestSweepRespectsScanBudget(t *testing.T) {
	cfg := testConveyorConfig()
	cfg.MaxBelts = 32
	cfg.ScanBudget = 8
	ledger := newConveyorLedger(t, cfg)
	for i := 0; i < 30; i++ {
		addConveyorBelt(t, ledger, fmt.Sprintf("belt-%02d", i), fmt.Sprintf("surface-%02d", i), impl.DirectionForward, 2)
	}
	expectedExamined := []int{8, 8, 8, 6}
	expectedRemaining := []int{22, 14, 6, 0}
	priorGeneration := ledger.Generation()
	for round := 0; round < 4; round++ {
		report, err := ledger.Sweep()
		if err != nil {
			t.Fatalf("Sweep round %d: %v", round, err)
		}
		if report.Examined != expectedExamined[round] {
			t.Fatalf("Sweep round %d examined %d belts, want %d", round, report.Examined, expectedExamined[round])
		}
		if report.Remaining != expectedRemaining[round] {
			t.Fatalf("Sweep round %d remaining = %d, want %d", round, report.Remaining, expectedRemaining[round])
		}
		if report.BudgetLeft != cfg.ScanBudget-report.Examined {
			t.Fatalf("Sweep round %d budget left = %d, want %d", round, report.BudgetLeft, cfg.ScanBudget-report.Examined)
		}
		if report.Repaired != 0 {
			t.Fatalf("Sweep round %d repaired %d belts, want a consistent index", round, report.Repaired)
		}
	}
	if got := ledger.Generation(); got != priorGeneration {
		t.Fatalf("Generation() after consistent scans = %d, want %d", got, priorGeneration)
	}
	if got := ledger.Revision(); got != 30 {
		t.Fatalf("Revision() after the scans = %d, want 30", got)
	}
	next, err := ledger.Sweep()
	if err != nil {
		t.Fatalf("Sweep after the full scan: %v", err)
	}
	if next.Examined != 8 || next.Remaining != 22 {
		t.Fatalf("Sweep after the full scan = %+v, want a new scan from the first belt", next)
	}
	stats := ledger.Stats()
	if stats.Sweeps != 5 || stats.Belts != 30 || stats.Active != 30 {
		t.Fatalf("Stats() = %+v, want five scan passes over thirty belts", stats)
	}
}

func TestSnapshotRoundTripKeepsHolders(t *testing.T) {
	cfg := testConveyorConfig()
	ledger := newConveyorLedger(t, cfg)
	addConveyorBelt(t, ledger, "belt-a", "surface-a", impl.DirectionForward, 2)
	addConveyorBelt(t, ledger, "belt-b", "surface-b", impl.DirectionForward, 3)
	attachConveyorEntity(t, ledger, "entity-a", "belt-a")
	attachConveyorEntity(t, ledger, "entity-b", "belt-a")
	ticket := beginConveyorHandoff(t, ledger, "entity-a", "belt-a", "belt-b")
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewConveyorSurfaceLedger(impl.ConveyorConfig{
		MaxBelts:    1,
		MaxEntities: 1,
		MaxHandoffs: 1,
		ScanBudget:  1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Belts(); len(got) != 2 || got[0].Holders != 2 {
		t.Fatalf("Belts() after restore = %+v, want both belts and two holders", got)
	}
	holders := fresh.Holders("belt-a")
	if len(holders) != 2 || holders[0] != "entity-a" || holders[1] != "entity-b" {
		t.Fatalf("Holders(belt-a) after restore = %+v, want both entities", holders)
	}
	pending, ok := fresh.Pending("entity-a")
	if !ok || pending.Token != ticket.Token || pending.ToBelt != "belt-b" {
		t.Fatalf("Pending(entity-a) after restore = %+v/%v, want the captured ticket", pending, ok)
	}
	if got, ok := fresh.Direction("belt-b"); !ok || got != impl.DirectionForward {
		t.Fatalf("Direction(belt-b) after restore = %q/%v, want forward", got, ok)
	}
	receipt := commitConveyorHandoff(t, fresh, "entity-a")
	if receipt.ToBelt != "belt-b" || receipt.Surface != "surface-b" {
		t.Fatalf("CommitHandoff after restore = %+v, want the crossing to surface-b", receipt)
	}
	holder, ok := fresh.Holder("entity-a")
	if !ok || holder.BeltID != "belt-b" || holder.Generation != 1 {
		t.Fatalf("Holder after restore = %+v/%v, want the entity on belt-b", holder, ok)
	}
	stats := fresh.Stats()
	if stats.Handoffs != 1 || stats.Entities != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() after restore = %+v, want one handoff", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newConveyorLedger(t, testConveyorConfig())
	addConveyorBelt(t, ledger, "belt-a", "surface-a", impl.DirectionForward, 2)
	addConveyorBelt(t, ledger, "belt-b", "surface-b", impl.DirectionForward, 3)
	attachConveyorEntity(t, ledger, "entity-a", "belt-a")
	beginConveyorHandoff(t, ledger, "entity-a", "belt-a", "belt-b")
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
		[]byte("not-a-conveyor-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		holder, ok := ledger.Holder("entity-a")
		if !ok || holder.BeltID != "belt-a" {
			t.Fatalf("Holder after rejected payload %d = %+v/%v, want the live holder", i, holder, ok)
		}
		if _, ok := ledger.Pending("entity-a"); !ok {
			t.Fatalf("Pending after rejected payload %d reported no ticket", i)
		}
		if got := ledger.Belts(); len(got) != 2 {
			t.Fatalf("Belts() after rejected payload %d = %+v, want both belts", i, got)
		}
		if got := ledger.Revision(); got != revision {
			t.Fatalf("Revision() after rejected payload %d = %d, want %d", i, got, revision)
		}
		if got := ledger.Generation(); got != generation {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, generation)
		}
	}
	receipt := commitConveyorHandoff(t, ledger, "entity-a")
	if receipt.ToBelt != "belt-b" {
		t.Fatalf("CommitHandoff after rejected payloads = %+v, want the live ticket to work", receipt)
	}
	stats := ledger.Stats()
	if stats.Rejected != 0 || stats.Handoffs != 1 {
		t.Fatalf("Stats() = %+v, want the live records untouched", stats)
	}
}

func TestParallelEntitiesHandoffSeparateBelts(t *testing.T) {
	cfg := testConveyorConfig()
	cfg.MaxBelts = 12
	cfg.MaxEntities = 6
	cfg.MaxHandoffs = 6
	ledger := newConveyorLedger(t, cfg)
	for i := 0; i < 6; i++ {
		addConveyorBelt(t, ledger, fmt.Sprintf("belt-%da", i), fmt.Sprintf("surface-%da", i), impl.DirectionForward, 2)
		addConveyorBelt(t, ledger, fmt.Sprintf("belt-%db", i), fmt.Sprintf("surface-%db", i), impl.DirectionForward, 3)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			entityID := fmt.Sprintf("entity-%d", index)
			fromBelt := fmt.Sprintf("belt-%da", index)
			toBelt := fmt.Sprintf("belt-%db", index)
			if _, err := ledger.Attach(entityID, fromBelt); err != nil {
				failures <- fmt.Errorf("Attach(%s): %w", entityID, err)
				return
			}
			if _, err := ledger.BeginHandoff(entityID, fromBelt, toBelt); err != nil {
				failures <- fmt.Errorf("BeginHandoff(%s): %w", entityID, err)
				return
			}
			if _, err := ledger.CommitHandoff(entityID); err != nil {
				failures <- fmt.Errorf("CommitHandoff(%s): %w", entityID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel handoff: %v", err)
	}
	for i := 0; i < 6; i++ {
		entityID := fmt.Sprintf("entity-%d", i)
		want := fmt.Sprintf("belt-%db", i)
		holder, ok := ledger.Holder(entityID)
		if !ok || holder.BeltID != want || holder.Surface != fmt.Sprintf("surface-%db", i) {
			t.Fatalf("Holder(%s) = %+v/%v, want the entity on %s", entityID, holder, ok, want)
		}
	}
	stats := ledger.Stats()
	if stats.Belts != 12 || stats.Entities != 6 || stats.Handoffs != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent handoffs", stats)
	}
}
