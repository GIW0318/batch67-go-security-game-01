package verify

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"testing"

	impl "gsb/batch67-go-game-inventory-slot-compaction"
)

func zzBuildForgedSnapshot(payload []byte) []byte {
	output := make([]byte, 20+len(payload))
	copy(output[0:8], "GSBINVC1")
	binary.LittleEndian.PutUint16(output[8:10], 1)
	binary.LittleEndian.PutUint16(output[10:12], 0)
	binary.LittleEndian.PutUint32(output[12:16], uint32(len(payload)))
	binary.LittleEndian.PutUint32(output[16:20], crc32.ChecksumIEEE(payload))
	copy(output[20:], payload)
	return output
}

func zzUint32Bytes(value uint32) []byte {
	result := make([]byte, 4)
	binary.LittleEndian.PutUint32(result, value)
	return result
}

func TestZZRestoreRejectsForgedSnapshotCountsBeforeAllocation(t *testing.T) {
	cfg := impl.InventoryConfig{MaxSlots: 8, MaxStack: 9, MaxPlayers: 1, CompactBudget: 2}
	c := impl.NewInventorySlotCompactor(cfg)
	if err := c.Open("alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Put("alice", "item-a", 1); err != nil {
		t.Fatal(err)
	}

	var prefix []byte
	appendU64 := func(value uint64) {
		var encoded [8]byte
		binary.LittleEndian.PutUint64(encoded[:], value)
		prefix = append(prefix, encoded[:]...)
	}
	appendU32 := func(value uint32) {
		prefix = append(prefix, zzUint32Bytes(value)...)
	}
	appendU64(1) // generation
	appendU64(1) // revision
	for i := 0; i < 7; i++ {
		appendU64(0) // activity counters
	}
	appendU32(0) // examined
	for _, value := range []uint32{8, 9, 1, 16, 2} {
		appendU32(value)
	}

	hugePlayers := append(append([]byte{}, prefix...), zzUint32Bytes(0xffffffff)...)
	hugeSlots := append([]byte{}, prefix...)
	hugeSlots = append(hugeSlots, zzUint32Bytes(1)...) // one player
	hugeSlots = append(hugeSlots, zzUint32Bytes(1)...) // player identifier length
	hugeSlots = append(hugeSlots, 'p')
	hugeSlots = append(hugeSlots, zzUint32Bytes(0xffffffff)...)

	for index, payload := range [][]byte{hugePlayers, hugeSlots} {
		err := c.Restore(zzBuildForgedSnapshot(payload))
		if !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("forged payload %d Restore = %v, want ErrBadSnapshot", index, err)
		}
		if state, ok := c.SlotAt("alice", 0); !ok || state.ItemID != "item-a" || state.Count != 1 {
			t.Fatalf("live state changed after forged payload %d: %+v/%v", index, state, ok)
		}
		if got := c.Revision(); got != 1 {
			t.Fatalf("Revision after forged payload %d = %d, want 1", index, got)
		}
	}
}

func TestZZCorrectContractSequenceAndLegalMoveMerge(t *testing.T) {
	cfg := impl.InventoryConfig{
		MaxSlots:      64,
		MaxStack:      9,
		MaxPlayers:    1,
		MoveBudget:    16,
		CompactBudget: 16,
	}

	t.Run("template sequence follows conservation", func(t *testing.T) {
		c := impl.NewInventorySlotCompactor(cfg)
		if err := c.Open("alice"); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Put("alice", "item-a", 4); err != nil {
			t.Fatal(err)
		}
		second, err := c.Put("alice", "item-a", 3)
		if err != nil {
			t.Fatal(err)
		}
		if second.Slot != 0 || second.Count != 7 || second.Revision != 2 {
			t.Fatalf("merged Put = %+v, want slot 0 count 7 revision 2", second)
		}

		move, err := c.Move("alice", 0, 1)
		if err != nil {
			t.Fatal(err)
		}
		if move.Merged || move.To != 1 || move.Count != 7 || move.Revision != 3 {
			t.Fatalf("plain move = %+v, want seven units at slot 1", move)
		}
		if _, ok := c.SlotAt("alice", 0); ok {
			t.Fatal("source slot 0 remains occupied")
		}
		if got, ok := c.Lookup("alice", "item-a"); !ok || got.Slot != 1 || got.Count != 7 {
			t.Fatalf("Lookup = %+v/%v, want slot 1 count 7", got, ok)
		}

		added, err := c.Put("alice", "item-a", 3)
		if err != nil {
			t.Fatal(err)
		}
		if added.Slot != 0 || added.Count != 3 || added.Revision != 4 {
			t.Fatalf("new Put = %+v, want slot 0 count 3 revision 4", added)
		}
		if _, err := c.Move("alice", 0, 1); !errors.Is(err, impl.ErrStackLimit) {
			t.Fatalf("overflow move error = %v, want ErrStackLimit", err)
		}
		if source, ok := c.SlotAt("alice", 0); !ok || source.Count != 3 {
			t.Fatalf("source after rejection = %+v/%v, want 3", source, ok)
		}
		if destination, ok := c.SlotAt("alice", 1); !ok || destination.Count != 7 {
			t.Fatalf("destination after rejection = %+v/%v, want unchanged 7", destination, ok)
		}
		stats := c.Stats()
		if stats.Moves != 1 || stats.Merges != 0 || stats.Puts != 3 || stats.Rejected != 1 || stats.Revision != 4 {
			t.Fatalf("stats = %+v", stats)
		}
	})

	t.Run("legal move merge fills remaining capacity", func(t *testing.T) {
		c := impl.NewInventorySlotCompactor(cfg)
		if err := c.Open("alice"); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Put("alice", "item-a", 4); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Put("alice", "item-a", 3); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Put("alice", "item-a", 3); err != nil {
			t.Fatal(err)
		}
		if removed, err := c.Remove("alice", "item-a", 1); err != nil || removed.Count != 6 {
			t.Fatalf("Remove partial = %+v, %v; want lowest stack reduced to 6", removed, err)
		}

		merge, err := c.Move("alice", 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if !merge.Merged || merge.From != 1 || merge.To != 0 || merge.Count != 9 || merge.Revision != 5 {
			t.Fatalf("merge Move = %+v, want 9 units in slot 0 revision 5", merge)
		}
		if _, ok := c.SlotAt("alice", 1); ok {
			t.Fatal("merged source slot 1 remains occupied")
		}
		if got, ok := c.Lookup("alice", "item-a"); !ok || got.Slot != 0 || got.Count != 9 {
			t.Fatalf("Lookup after merge = %+v/%v, want slot 0 count 9", got, ok)
		}
		if got := c.Items("alice"); len(got) != 1 {
			t.Fatalf("Items = %+v, want one item kind", got)
		}
		stats := c.Stats()
		if stats.Moves != 1 || stats.Merges != 1 || stats.Puts != 3 || stats.Removed != 1 || stats.Revision != 5 {
			t.Fatalf("stats = %+v", stats)
		}
	})
}

func TestZZCompactAllAggregatesIndependentInventories(t *testing.T) {
	cfg := impl.InventoryConfig{
		MaxSlots:      10,
		MaxStack:      9,
		MaxPlayers:    3,
		MoveBudget:    16,
		CompactBudget: 2,
	}
	c := impl.NewInventorySlotCompactor(cfg)
	for _, player := range []string{"p0", "p1", "p2"} {
		if err := c.Open(player); err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range []string{"a", "b", "c", "d"} {
		if _, err := c.Put("p0", item, 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Remove("p0", "a", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Put("p1", "x", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Put("p1", "y", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Remove("p1", "x", 1); err != nil {
		t.Fatal(err)
	}

	first, err := c.CompactAll()
	if err != nil {
		t.Fatal(err)
	}
	if first.PlayerID != "" || first.Reclaimed != 3 || first.ItemsMoved != 3 || first.BudgetLeft != 3 || first.Done {
		t.Fatalf("first CompactAll = %+v, want 3 moves, budget left 3, incomplete", first)
	}

	second, err := c.CompactAll()
	if err != nil {
		t.Fatal(err)
	}
	if second.Reclaimed != 1 || second.ItemsMoved != 1 || second.BudgetLeft != 5 || !second.Done {
		t.Fatalf("second CompactAll = %+v, want one final move and complete", second)
	}

	for _, want := range []struct {
		player string
		item   string
		slot   int
	}{
		{"p0", "b", 0},
		{"p0", "c", 1},
		{"p0", "d", 2},
		{"p1", "y", 0},
	} {
		got, ok := c.Lookup(want.player, want.item)
		if !ok || got.Slot != want.slot || got.Count != 1 {
			t.Fatalf("Lookup(%s,%s)=%+v/%v, want slot %d", want.player, want.item, got, ok, want.slot)
		}
	}
	if got := c.FreeSlots("p0"); got != 7 {
		t.Fatalf("FreeSlots(p0)=%d, want 7", got)
	}
	if got := c.FreeSlots("p1"); got != 9 {
		t.Fatalf("FreeSlots(p1)=%d, want 9", got)
	}
	if stats := c.Stats(); stats.Reclaimed != 4 || stats.Slots != 4 || stats.Players != 3 {
		t.Fatalf("stats=%+v, want 4 reclaimed and 4 occupied slots", stats)
	}
}

func TestZZConfigureShrinkKeepsHistoricalSlotsWithinNewRange(t *testing.T) {
	cfg := impl.InventoryConfig{
		MaxSlots:      64,
		MaxStack:      9,
		MaxPlayers:    1,
		MoveBudget:    16,
		CompactBudget: 16,
	}
	c := impl.NewInventorySlotCompactor(cfg)
	if err := c.Open("p"); err != nil {
		t.Fatal(err)
	}
	for _, item := range []string{"a", "b", "c"} {
		if _, err := c.Put("p", item, 1); err != nil {
			t.Fatal(err)
		}
	}

	tight := cfg
	tight.MaxSlots = 2
	if err := c.Configure(tight); err != nil {
		t.Fatal(err)
	}
	if got := c.Occupied("p"); got != 3 {
		t.Fatalf("Occupied after shrink = %d, want retained historical stacks", got)
	}
	if got := c.FreeSlots("p"); got != 0 {
		t.Fatalf("FreeSlots after shrink = %d, want no free slot in range 0..1", got)
	}
	if _, err := c.Put("p", "d", 1); !errors.Is(err, impl.ErrSlotLimit) {
		t.Fatalf("Put beyond shrunk range = %v, want ErrSlotLimit", err)
	}

	removed, err := c.Remove("p", "c", 1)
	if err != nil {
		t.Fatal(err)
	}
	if removed.Slot != 2 || removed.Count != 0 {
		t.Fatalf("historical Remove = %+v, want slot 2 emptied", removed)
	}
	if _, ok := c.SlotAt("p", 2); ok {
		t.Fatal("SlotAt(2) still reports removed historical slot")
	}
	if got := c.FreeSlots("p"); got != 0 {
		t.Fatalf("FreeSlots after historical removal = %d, want active range still full", got)
	}
	if stats := c.Stats(); stats.Free != 0 || stats.Slots != 2 {
		t.Fatalf("stats after historical removal = %+v, want Free=0 Slots=2", stats)
	}
	if _, err := c.Put("p", "d", 1); !errors.Is(err, impl.ErrSlotLimit) {
		t.Fatalf("Put after removing historical slot = %v, want ErrSlotLimit", err)
	}

	wider := tight
	wider.MaxSlots = 4
	if err := c.Configure(wider); err != nil {
		t.Fatal(err)
	}
	if got := c.FreeSlots("p"); got != 2 {
		t.Fatalf("FreeSlots after widening = %d, want slots 2 and 3 free", got)
	}
	added, err := c.Put("p", "d", 1)
	if err != nil {
		t.Fatal(err)
	}
	if added.Slot != 2 || added.Count != 1 {
		t.Fatalf("Put after widening = %+v, want reused slot 2", added)
	}
	if got := c.Occupied("p"); got != 3 {
		t.Fatalf("Occupied after reuse = %d, want 3", got)
	}
}
