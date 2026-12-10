package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-train-rail-block-reservation"
)

func testRailConfig() impl.RailConfig {
	return impl.RailConfig{
		MaxTrains:  8,
		MaxBlocks:  8,
		MaxRoutes:  4,
		SealBudget: 4,
	}
}

func newRailLedger(t *testing.T, cfg impl.RailConfig) *impl.TrainBlockLedger {
	t.Helper()
	return impl.NewTrainBlockLedger(cfg)
}

func addRailTrain(t *testing.T, ledger *impl.TrainBlockLedger, trainID, consistID string) impl.TrainRecord {
	t.Helper()
	record, err := ledger.AddTrain(trainID, consistID)
	if err != nil {
		t.Fatalf("AddTrain(%s, %s): %v", trainID, consistID, err)
	}
	return record
}

func addRailBlock(t *testing.T, ledger *impl.TrainBlockLedger, blockID, from, to string, capacity int) impl.RailBlock {
	t.Helper()
	block, err := ledger.AddBlock(impl.RailBlock{ID: blockID, From: from, To: to, Capacity: capacity})
	if err != nil {
		t.Fatalf("AddBlock(%s, %s, %s, %d): %v", blockID, from, to, capacity, err)
	}
	return block
}

func beginRailRoute(t *testing.T, ledger *impl.TrainBlockLedger, trainID string, blocks ...string) impl.RouteTicket {
	t.Helper()
	ticket, err := ledger.BeginRoute(trainID, blocks)
	if err != nil {
		t.Fatalf("BeginRoute(%s, %v): %v", trainID, blocks, err)
	}
	return ticket
}

func commitRailRoute(t *testing.T, ledger *impl.TrainBlockLedger, trainID string) impl.RouteReceipt {
	t.Helper()
	receipt, err := ledger.CommitRoute(trainID)
	if err != nil {
		t.Fatalf("CommitRoute(%s): %v", trainID, err)
	}
	return receipt
}

func TestNewRailLedgerStartsEmpty(t *testing.T) {
	cfg := testRailConfig()
	ledger := newRailLedger(t, cfg)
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
	if stats.Trains != 0 || stats.Blocks != 0 || stats.Occupied != 0 || stats.Routes != 0 || stats.Reservations != 0 || stats.Seals != 0 || stats.Rejected != 0 || stats.Generation != 1 {
		t.Fatalf("Stats() = %+v, want an empty ledger at generation 1", stats)
	}
	if got := ledger.Trains(); len(got) != 0 {
		t.Fatalf("Trains() = %+v, want no trains", got)
	}
	if _, ok := ledger.Train("train-a"); ok {
		t.Fatal("Train reported a train that was never registered")
	}
	if _, ok := ledger.Block("block-a"); ok {
		t.Fatal("Block reported a block that was never registered")
	}
	if got := ledger.Blocks("train-a"); len(got) != 0 {
		t.Fatalf("Blocks(train-a) = %+v, want none", got)
	}
	if got := ledger.Order("train-a"); len(got) != 0 {
		t.Fatalf("Order(train-a) = %+v, want none", got)
	}
	if got := ledger.Occupants("block-a"); len(got) != 0 {
		t.Fatalf("Occupants(block-a) = %+v, want none", got)
	}
	if _, ok := ledger.Pending("train-a"); ok {
		t.Fatal("Pending reported a ticket that was never started")
	}
	train := addRailTrain(t, ledger, "train-a", "consist-a")
	if train.ID != "train-a" || train.Consist != "consist-a" || train.ConsistGeneration != 1 || train.Blocks != 0 || train.Route != "" {
		t.Fatalf("AddTrain = %+v, want a fresh train with the first consist generation", train)
	}
	block := addRailBlock(t, ledger, "block-a", "anchor-a", "anchor-b", 2)
	if block.ID != "block-a" || block.From != "anchor-a" || block.To != "anchor-b" || block.Capacity != 2 || block.Occupied != 0 || !block.Active || block.Generation != 1 {
		t.Fatalf("AddBlock = %+v, want an active first generation block", block)
	}
	if got := ledger.Revision(); got != 2 {
		t.Fatalf("Revision() after one train and one block = %d, want 2", got)
	}
	stats = ledger.Stats()
	if stats.Trains != 1 || stats.Blocks != 1 || stats.Occupied != 0 {
		t.Fatalf("Stats() = %+v, want one train and one block", stats)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	cfg := testRailConfig()
	ledger := newRailLedger(t, cfg)
	cases := []struct {
		name string
		cfg  impl.RailConfig
	}{
		{"zero trains", impl.RailConfig{MaxTrains: 0, MaxBlocks: 2, MaxRoutes: 2, SealBudget: 2}},
		{"negative blocks", impl.RailConfig{MaxTrains: 2, MaxBlocks: -1, MaxRoutes: 2, SealBudget: 2}},
		{"zero routes", impl.RailConfig{MaxTrains: 2, MaxBlocks: 2, MaxRoutes: 0, SealBudget: 2}},
		{"negative seal", impl.RailConfig{MaxTrains: 2, MaxBlocks: 2, MaxRoutes: 2, SealBudget: -3}},
		{"all zero", impl.RailConfig{}},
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
	wider.MaxBlocks = 12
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

func TestConfigureShrinkKeepsRoute(t *testing.T) {
	cfg := testRailConfig()
	ledger := newRailLedger(t, cfg)
	addRailTrain(t, ledger, "train-a", "consist-a")
	addRailTrain(t, ledger, "train-b", "consist-b")
	addRailTrain(t, ledger, "train-c", "consist-c")
	addRailBlock(t, ledger, "block-a", "anchor-a", "anchor-b", 2)
	addRailBlock(t, ledger, "block-b", "anchor-b", "anchor-c", 2)
	addRailBlock(t, ledger, "block-c", "anchor-c", "anchor-d", 2)
	beginRailRoute(t, ledger, "train-a", "block-a", "block-b")
	commitRailRoute(t, ledger, "train-a")
	tight := cfg
	tight.MaxTrains = 2
	tight.MaxBlocks = 2
	tight.MaxRoutes = 1
	tight.SealBudget = 1
	if err := ledger.Configure(tight); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	if got := ledger.Trains(); len(got) != 3 {
		t.Fatalf("Trains() after shrinking = %+v, want all three trains preserved", got)
	}
	if got := ledger.Blocks("train-a"); len(got) != 2 || got[0] != "block-a" || got[1] != "block-b" {
		t.Fatalf("Blocks(train-a) after shrinking = %+v, want the committed route preserved", got)
	}
	first, ok := ledger.Block("block-a")
	if !ok || first.Occupied != 1 {
		t.Fatalf("Block(block-a) after shrinking = %+v/%v, want the occupancy preserved", first, ok)
	}
	if _, err := ledger.AddTrain("train-d", "consist-d"); !errors.Is(err, impl.ErrTrainLimit) {
		t.Fatalf("AddTrain beyond the shrunk train bound = %v, want ErrTrainLimit", err)
	}
	if _, err := ledger.AddBlock(impl.RailBlock{ID: "block-d", From: "anchor-d", To: "anchor-e", Capacity: 2}); !errors.Is(err, impl.ErrBlockLimit) {
		t.Fatalf("AddBlock beyond the shrunk block bound = %v, want ErrBlockLimit", err)
	}
	stats := ledger.Stats()
	if stats.Trains != 3 || stats.Blocks != 3 || stats.Routes != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want the preserved route", stats)
	}
}

func TestBeginAndCommitRoute(t *testing.T) {
	ledger := newRailLedger(t, testRailConfig())
	addRailBlock(t, ledger, "block-a", "anchor-a", "anchor-b", 2)
	addRailBlock(t, ledger, "block-b", "anchor-b", "anchor-c", 2)
	addRailBlock(t, ledger, "block-c", "anchor-c", "anchor-d", 2)
	addRailTrain(t, ledger, "train-a", "consist-a")
	ticket := beginRailRoute(t, ledger, "train-a", "block-a", "block-b")
	if ticket.TrainID != "train-a" || ticket.ConsistGeneration != 1 || ticket.Blocks != 2 || ticket.Token == 0 {
		t.Fatalf("BeginRoute = %+v, want a two block ticket for the first consist", ticket)
	}
	stored, ok := ledger.Pending("train-a")
	if !ok || stored.Token != ticket.Token || stored.Blocks != 2 {
		t.Fatalf("Pending(train-a) = %+v/%v, want the captured ticket", stored, ok)
	}
	train, ok := ledger.Train("train-a")
	if !ok || train.Blocks != 0 || train.Route != "" {
		t.Fatalf("Train after the begin = %+v/%v, want no committed route yet", train, ok)
	}
	receipt := commitRailRoute(t, ledger, "train-a")
	if receipt.TrainID != "train-a" || receipt.Blocks != 2 || receipt.From != "anchor-a" || receipt.To != "anchor-c" || receipt.ConsistGeneration != 1 || receipt.Route == "" {
		t.Fatalf("CommitRoute = %+v, want the route from anchor-a to anchor-c", receipt)
	}
	if _, ok := ledger.Pending("train-a"); ok {
		t.Fatal("Pending reported the ticket after the commit")
	}
	blocks := ledger.Blocks("train-a")
	if len(blocks) != 2 || blocks[0] != "block-a" || blocks[1] != "block-b" {
		t.Fatalf("Blocks(train-a) = %+v, want both route blocks", blocks)
	}
	order := ledger.Order("train-a")
	if len(order) != 2 || order[0] != "block-a" || order[1] != "block-b" {
		t.Fatalf("Order(train-a) = %+v, want the route order", order)
	}
	if got := ledger.Occupants("block-a"); len(got) != 1 || got[0] != "train-a" {
		t.Fatalf("Occupants(block-a) = %+v, want train-a", got)
	}
	if got := ledger.Occupants("block-c"); len(got) != 0 {
		t.Fatalf("Occupants(block-c) = %+v, want none", got)
	}
	for _, blockID := range []string{"block-a", "block-b"} {
		block, ok := ledger.Block(blockID)
		if !ok || block.Occupied != 1 {
			t.Fatalf("Block(%s) = %+v/%v, want one occupant", blockID, block, ok)
		}
	}
	if block, ok := ledger.Block("block-c"); !ok || block.Occupied != 0 {
		t.Fatalf("Block(block-c) = %+v/%v, want it free", block, ok)
	}
	train, ok = ledger.Train("train-a")
	if !ok || train.Blocks != 2 || train.Route != receipt.Route {
		t.Fatalf("Train after the commit = %+v/%v, want the committed route", train, ok)
	}
	stats := ledger.Stats()
	if stats.Reservations != 1 || stats.Routes != 1 || stats.Occupied != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want one route over two blocks", stats)
	}
}

func TestReconsistAdvancesConsist(t *testing.T) {
	ledger := newRailLedger(t, testRailConfig())
	addRailTrain(t, ledger, "train-a", "consist-a")
	reconsisted, err := ledger.Reconsist("train-a", "consist-b")
	if err != nil {
		t.Fatalf("Reconsist: %v", err)
	}
	if reconsisted.Consist != "consist-b" || reconsisted.ConsistGeneration != 2 {
		t.Fatalf("Reconsist = %+v, want the second consist generation", reconsisted)
	}
	if got := ledger.Revision(); got != 2 {
		t.Fatalf("Revision() after the reconsist = %d, want 2", got)
	}
	if _, err := ledger.Reconsist("train-a", "consist-b"); !errors.Is(err, impl.ErrConsistSame) {
		t.Fatalf("Reconsist onto the coupled consist = %v, want ErrConsistSame", err)
	}
	third, err := ledger.Reconsist("train-a", "consist-c")
	if err != nil {
		t.Fatalf("second Reconsist: %v", err)
	}
	if third.ConsistGeneration != 3 || third.Consist != "consist-c" {
		t.Fatalf("second Reconsist = %+v, want the third consist generation", third)
	}
	stats := ledger.Stats()
	if stats.Rejected != 1 || stats.Trains != 1 {
		t.Fatalf("Stats() = %+v, want one rejected reconsist", stats)
	}
}

func TestSuspendAndResumeRoute(t *testing.T) {
	ledger := newRailLedger(t, testRailConfig())
	addRailBlock(t, ledger, "block-a", "anchor-a", "anchor-b", 2)
	addRailBlock(t, ledger, "block-b", "anchor-b", "anchor-c", 2)
	addRailTrain(t, ledger, "train-a", "consist-a")
	beginRailRoute(t, ledger, "train-a", "block-a", "block-b")
	commitRailRoute(t, ledger, "train-a")
	suspended, err := ledger.Suspend("train-a")
	if err != nil {
		t.Fatalf("Suspend: %v", err)
	}
	if suspended.Blocks != 2 || suspended.From != "anchor-a" || suspended.To != "anchor-c" {
		t.Fatalf("Suspend = %+v, want the released route recorded", suspended)
	}
	if got := ledger.Blocks("train-a"); len(got) != 0 {
		t.Fatalf("Blocks(train-a) after the suspension = %+v, want none", got)
	}
	if got := ledger.Occupants("block-a"); len(got) != 0 {
		t.Fatalf("Occupants(block-a) after the suspension = %+v, want none", got)
	}
	resumed, err := ledger.Resume("train-a")
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if resumed.Blocks != 2 || resumed.From != "anchor-a" || resumed.To != "anchor-c" {
		t.Fatalf("Resume = %+v, want the saved route reserved again", resumed)
	}
	order := ledger.Order("train-a")
	if len(order) != 2 || order[0] != "block-a" || order[1] != "block-b" {
		t.Fatalf("Order(train-a) after the resume = %+v, want the saved order", order)
	}
	if got := ledger.Occupants("block-b"); len(got) != 1 || got[0] != "train-a" {
		t.Fatalf("Occupants(block-b) after the resume = %+v, want train-a", got)
	}
	if _, err := ledger.Resume("train-a"); !errors.Is(err, impl.ErrRouteUnknown) {
		t.Fatalf("repeated Resume = %v, want ErrRouteUnknown", err)
	}
	stats := ledger.Stats()
	if stats.Routes != 1 || stats.Reservations != 2 || stats.Releases != 1 || stats.Rejected != 1 {
		t.Fatalf("Stats() = %+v, want one suspension and one resume", stats)
	}
}

func TestReleaseAndRetireTrain(t *testing.T) {
	ledger := newRailLedger(t, testRailConfig())
	addRailBlock(t, ledger, "block-a", "anchor-a", "anchor-b", 2)
	addRailBlock(t, ledger, "block-b", "anchor-b", "anchor-c", 2)
	addRailTrain(t, ledger, "train-a", "consist-a")
	beginRailRoute(t, ledger, "train-a", "block-a", "block-b")
	commitRailRoute(t, ledger, "train-a")
	released, err := ledger.Release("train-a")
	if err != nil {
		t.Fatalf("Release: %v", err)
	}
	if released.Blocks != 2 || released.Route == "" {
		t.Fatalf("Release = %+v, want the released route recorded", released)
	}
	if got := ledger.Blocks("train-a"); len(got) != 0 {
		t.Fatalf("Blocks(train-a) after the release = %+v, want none", got)
	}
	if got := ledger.Occupants("block-a"); len(got) != 0 {
		t.Fatalf("Occupants(block-a) after the release = %+v, want none", got)
	}
	if _, err := ledger.Release("train-a"); !errors.Is(err, impl.ErrRouteUnknown) {
		t.Fatalf("repeated Release = %v, want ErrRouteUnknown", err)
	}
	retired, err := ledger.Retire("train-a")
	if err != nil {
		t.Fatalf("Retire: %v", err)
	}
	if retired.ID != "train-a" {
		t.Fatalf("Retire = %+v, want the retired train", retired)
	}
	if got := ledger.Trains(); len(got) != 0 {
		t.Fatalf("Trains() after the retirement = %+v, want none", got)
	}
	if _, err := ledger.Retire("train-a"); !errors.Is(err, impl.ErrTrainUnknown) {
		t.Fatalf("repeated Retire = %v, want ErrTrainUnknown", err)
	}
	stats := ledger.Stats()
	if stats.Trains != 0 || stats.Routes != 0 || stats.Occupied != 0 || stats.Releases != 1 || stats.Rejected != 2 {
		t.Fatalf("Stats() = %+v, want the route released and the train retired", stats)
	}
}

func TestBeginRouteRejectsBadOrder(t *testing.T) {
	ledger := newRailLedger(t, testRailConfig())
	addRailBlock(t, ledger, "block-a", "anchor-a", "anchor-b", 2)
	addRailBlock(t, ledger, "block-b", "anchor-b", "anchor-c", 2)
	addRailBlock(t, ledger, "block-x", "anchor-x", "anchor-y", 2)
	addRailBlock(t, ledger, "block-c", "anchor-c", "anchor-d", 2)
	if _, err := ledger.CloseBlock("block-c"); err != nil {
		t.Fatalf("CloseBlock: %v", err)
	}
	addRailTrain(t, ledger, "train-a", "consist-a")
	if _, err := ledger.BeginRoute("", []string{"block-a", "block-b"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginRoute with an empty train = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.BeginRoute("train-a", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginRoute without blocks = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.BeginRoute("train-a", []string{"block-a"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("BeginRoute with one block = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.BeginRoute("train-x", []string{"block-a", "block-b"}); !errors.Is(err, impl.ErrTrainUnknown) {
		t.Fatalf("BeginRoute for an unknown train = %v, want ErrTrainUnknown", err)
	}
	if _, err := ledger.BeginRoute("train-a", []string{"block-a", "block-z"}); !errors.Is(err, impl.ErrBlockUnknown) {
		t.Fatalf("BeginRoute with an unknown block = %v, want ErrBlockUnknown", err)
	}
	if _, err := ledger.BeginRoute("train-a", []string{"block-a", "block-a"}); !errors.Is(err, impl.ErrBlockDuplicate) {
		t.Fatalf("BeginRoute with a repeated block = %v, want ErrBlockDuplicate", err)
	}
	if _, err := ledger.BeginRoute("train-a", []string{"block-a", "block-c"}); !errors.Is(err, impl.ErrBlockClosed) {
		t.Fatalf("BeginRoute through a closed block = %v, want ErrBlockClosed", err)
	}
	if _, err := ledger.BeginRoute("train-a", []string{"block-a", "block-x"}); !errors.Is(err, impl.ErrBlockOrder) {
		t.Fatalf("BeginRoute across disconnected blocks = %v, want ErrBlockOrder", err)
	}
	addRailTrain(t, ledger, "train-b", "consist-b")
	beginRailRoute(t, ledger, "train-b", "block-a", "block-b")
	if _, err := ledger.BeginRoute("train-b", []string{"block-b", "block-x"}); !errors.Is(err, impl.ErrTicketPending) {
		t.Fatalf("second BeginRoute for the same train = %v, want ErrTicketPending", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 9 || stats.Trains != 2 {
		t.Fatalf("Stats() = %+v, want nine rejections", stats)
	}
}

func TestCommitAndAbortRejectMissingTicket(t *testing.T) {
	ledger := newRailLedger(t, testRailConfig())
	addRailBlock(t, ledger, "block-a", "anchor-a", "anchor-b", 2)
	addRailBlock(t, ledger, "block-b", "anchor-b", "anchor-c", 2)
	addRailTrain(t, ledger, "train-a", "consist-a")
	if _, err := ledger.CommitRoute("train-a"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitRoute without a ticket = %v, want ErrTicketUnknown", err)
	}
	if err := ledger.AbortRoute("train-a"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("AbortRoute without a ticket = %v, want ErrTicketUnknown", err)
	}
	beginRailRoute(t, ledger, "train-a", "block-a", "block-b")
	if err := ledger.AbortRoute("train-a"); err != nil {
		t.Fatalf("AbortRoute: %v", err)
	}
	if _, err := ledger.CommitRoute("train-a"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("CommitRoute after the abort = %v, want ErrTicketUnknown", err)
	}
	beginRailRoute(t, ledger, "train-a", "block-a", "block-b")
	commitRailRoute(t, ledger, "train-a")
	if _, err := ledger.CommitRoute("train-a"); !errors.Is(err, impl.ErrTicketUnknown) {
		t.Fatalf("repeated CommitRoute = %v, want ErrTicketUnknown", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 4 || stats.Reservations != 1 || stats.Routes != 1 {
		t.Fatalf("Stats() = %+v, want one reservation and four rejections", stats)
	}
}

func TestBlockAndTrainStateRejects(t *testing.T) {
	ledger := newRailLedger(t, testRailConfig())
	addRailTrain(t, ledger, "train-a", "consist-a")
	addRailBlock(t, ledger, "block-a", "anchor-a", "anchor-b", 1)
	addRailBlock(t, ledger, "block-b", "anchor-b", "anchor-c", 1)
	bad := []impl.RailBlock{
		{ID: "", From: "anchor-a", To: "anchor-b", Capacity: 2},
		{ID: "block-new", From: "", To: "anchor-b", Capacity: 2},
		{ID: "block-new", From: "anchor-a", To: "", Capacity: 2},
		{ID: "block-new", From: "anchor-a", To: "anchor-a", Capacity: 2},
		{ID: "block-new", From: "anchor-a", To: "anchor-b", Capacity: 0},
	}
	for i, block := range bad {
		if _, err := ledger.AddBlock(block); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("AddBlock(case %d) = %v, want ErrInvalidArgument", i, err)
		}
	}
	if _, err := ledger.AddBlock(impl.RailBlock{ID: "block-a", From: "anchor-c", To: "anchor-d", Capacity: 2}); !errors.Is(err, impl.ErrBlockExists) {
		t.Fatalf("duplicate AddBlock = %v, want ErrBlockExists", err)
	}
	if _, err := ledger.RelinkBlock("block-x", "anchor-c", "anchor-d"); !errors.Is(err, impl.ErrBlockUnknown) {
		t.Fatalf("RelinkBlock on an unknown block = %v, want ErrBlockUnknown", err)
	}
	if _, err := ledger.RelinkBlock("block-a", "anchor-a", "anchor-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("RelinkBlock onto the same anchor = %v, want ErrInvalidArgument", err)
	}
	beginRailRoute(t, ledger, "train-a", "block-a", "block-b")
	commitRailRoute(t, ledger, "train-a")
	if _, err := ledger.RelinkBlock("block-a", "anchor-c", "anchor-d"); !errors.Is(err, impl.ErrBlockOccupied) {
		t.Fatalf("RelinkBlock on an occupied block = %v, want ErrBlockOccupied", err)
	}
	if _, err := ledger.CloseBlock("block-a"); !errors.Is(err, impl.ErrBlockOccupied) {
		t.Fatalf("CloseBlock on an occupied block = %v, want ErrBlockOccupied", err)
	}
	if _, err := ledger.CloseBlock("block-x"); !errors.Is(err, impl.ErrBlockUnknown) {
		t.Fatalf("CloseBlock on an unknown block = %v, want ErrBlockUnknown", err)
	}
	if _, err := ledger.Reconsist("train-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Reconsist with an empty consist = %v, want ErrInvalidArgument", err)
	}
	if _, err := ledger.Reconsist("train-a", "consist-a"); !errors.Is(err, impl.ErrConsistSame) {
		t.Fatalf("Reconsist onto the coupled consist = %v, want ErrConsistSame", err)
	}
	if _, err := ledger.Retire("train-x"); !errors.Is(err, impl.ErrTrainUnknown) {
		t.Fatalf("Retire of an unknown train = %v, want ErrTrainUnknown", err)
	}
	stats := ledger.Stats()
	if stats.Rejected != 14 || stats.Trains != 1 || stats.Blocks != 2 {
		t.Fatalf("Stats() = %+v, want fourteen rejections", stats)
	}
}

func TestTrainAndBlockCapacity(t *testing.T) {
	cfg := testRailConfig()
	cfg.MaxTrains = 2
	cfg.MaxBlocks = 4
	cfg.MaxRoutes = 1
	ledger := newRailLedger(t, cfg)
	addRailTrain(t, ledger, "train-a", "consist-a")
	addRailTrain(t, ledger, "train-b", "consist-b")
	if _, err := ledger.AddTrain("train-c", "consist-c"); !errors.Is(err, impl.ErrTrainLimit) {
		t.Fatalf("AddTrain at the train bound = %v, want ErrTrainLimit", err)
	}
	addRailBlock(t, ledger, "block-a", "anchor-a", "anchor-b", 2)
	addRailBlock(t, ledger, "block-b", "anchor-b", "anchor-c", 2)
	addRailBlock(t, ledger, "block-c", "anchor-c", "anchor-d", 2)
	addRailBlock(t, ledger, "block-d", "anchor-d", "anchor-e", 2)
	if _, err := ledger.AddBlock(impl.RailBlock{ID: "block-e", From: "anchor-e", To: "anchor-f", Capacity: 2}); !errors.Is(err, impl.ErrBlockLimit) {
		t.Fatalf("AddBlock at the block bound = %v, want ErrBlockLimit", err)
	}
	beginRailRoute(t, ledger, "train-a", "block-a", "block-b")
	commitRailRoute(t, ledger, "train-a")
	if _, err := ledger.BeginRoute("train-b", []string{"block-c", "block-d"}); !errors.Is(err, impl.ErrRouteLimit) {
		t.Fatalf("BeginRoute at the route bound = %v, want ErrRouteLimit", err)
	}
	stats := ledger.Stats()
	if stats.Trains != 2 || stats.Blocks != 4 || stats.Routes != 1 || stats.Occupied != 2 || stats.Rejected != 3 {
		t.Fatalf("Stats() = %+v, want two trains over four blocks and one route", stats)
	}
}

func TestSealRespectsBudget(t *testing.T) {
	cfg := testRailConfig()
	cfg.MaxTrains = 32
	cfg.MaxBlocks = 64
	cfg.MaxRoutes = 32
	cfg.SealBudget = 4
	ledger := newRailLedger(t, cfg)
	for i := 0; i < 40; i++ {
		addRailBlock(t, ledger, fmt.Sprintf("block-%02d", i), fmt.Sprintf("anchor-%02d", i), fmt.Sprintf("anchor-%02d", i+1), 1)
	}
	for i := 0; i < 20; i++ {
		trainID := fmt.Sprintf("train-%02d", i)
		addRailTrain(t, ledger, trainID, "consist-a")
		beginRailRoute(t, ledger, trainID, fmt.Sprintf("block-%02d", 2*i), fmt.Sprintf("block-%02d", 2*i+1))
	}
	for i := 0; i < 20; i++ {
		if _, err := ledger.Reconsist(fmt.Sprintf("train-%02d", i), "consist-b"); err != nil {
			t.Fatalf("Reconsist(train-%02d): %v", i, err)
		}
	}
	priorGeneration := ledger.Generation()
	expectedRemaining := []int{16, 12, 8, 4, 0}
	for round := 0; round < 5; round++ {
		report, err := ledger.Seal()
		if err != nil {
			t.Fatalf("Seal round %d: %v", round, err)
		}
		if report.Examined != 4 || report.Sealed != 4 {
			t.Fatalf("Seal round %d = %+v, want four tickets sealed", round, report)
		}
		if report.Remaining != expectedRemaining[round] {
			t.Fatalf("Seal round %d remaining = %d, want %d", round, report.Remaining, expectedRemaining[round])
		}
		if report.BudgetLeft != 0 {
			t.Fatalf("Seal round %d budget left = %d, want 0", round, report.BudgetLeft)
		}
		if report.Generation != ledger.Generation() {
			t.Fatalf("Seal round %d generation = %d, want the current %d", round, report.Generation, ledger.Generation())
		}
	}
	if got := ledger.Generation(); got != priorGeneration+5 {
		t.Fatalf("Generation() after five changing seal passes = %d, want %d", got, priorGeneration+5)
	}
	for i := 0; i < 20; i++ {
		if _, ok := ledger.Pending(fmt.Sprintf("train-%02d", i)); ok {
			t.Fatalf("Pending(train-%02d) reported a stale ticket after the seal passes", i)
		}
	}
	idle, err := ledger.Seal()
	if err != nil {
		t.Fatalf("idle Seal: %v", err)
	}
	if idle.Examined != 0 || idle.Sealed != 0 || idle.Remaining != 0 || idle.BudgetLeft != cfg.SealBudget {
		t.Fatalf("idle Seal = %+v, want an empty pass within budget", idle)
	}
	if idle.Generation != ledger.Generation() {
		t.Fatalf("idle Seal generation = %d, want it unchanged at %d", idle.Generation, ledger.Generation())
	}
	stats := ledger.Stats()
	if stats.Seals != 20 || stats.Trains != 20 || stats.Blocks != 40 {
		t.Fatalf("Stats() = %+v, want twenty stale tickets sealed", stats)
	}
}

func TestSnapshotRoundTripKeepsTicket(t *testing.T) {
	cfg := testRailConfig()
	ledger := newRailLedger(t, cfg)
	addRailBlock(t, ledger, "block-a", "anchor-a", "anchor-b", 2)
	addRailBlock(t, ledger, "block-b", "anchor-b", "anchor-c", 2)
	addRailBlock(t, ledger, "block-c", "anchor-c", "anchor-d", 2)
	addRailTrain(t, ledger, "train-a", "consist-a")
	ticket := beginRailRoute(t, ledger, "train-a", "block-a", "block-b")
	data, err := ledger.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	fresh := impl.NewTrainBlockLedger(impl.RailConfig{
		MaxTrains:  1,
		MaxBlocks:  1,
		MaxRoutes:  1,
		SealBudget: 1,
	})
	if err := fresh.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := fresh.Config(); got != cfg {
		t.Fatalf("Config() after restore = %+v, want the snapshot bounds %+v", got, cfg)
	}
	if got := fresh.Trains(); len(got) != 1 || got[0].ConsistGeneration != 1 {
		t.Fatalf("Trains() after restore = %+v, want the train with the first consist generation", got)
	}
	if got := fresh.Blocks("train-a"); len(got) != 0 {
		t.Fatalf("Blocks(train-a) after restore = %+v, want no committed route", got)
	}
	pending, ok := fresh.Pending("train-a")
	if !ok || pending.Token != ticket.Token || pending.Blocks != 2 || pending.ConsistGeneration != 1 {
		t.Fatalf("Pending(train-a) after restore = %+v/%v, want the captured ticket", pending, ok)
	}
	receipt := commitRailRoute(t, fresh, "train-a")
	if receipt.From != "anchor-a" || receipt.To != "anchor-c" || receipt.Blocks != 2 {
		t.Fatalf("CommitRoute after restore = %+v, want the restored route", receipt)
	}
	order := fresh.Order("train-a")
	if len(order) != 2 || order[0] != "block-a" || order[1] != "block-b" {
		t.Fatalf("Order(train-a) after restore = %+v, want the route order", order)
	}
	if got := fresh.Occupants("block-b"); len(got) != 1 || got[0] != "train-a" {
		t.Fatalf("Occupants(block-b) after restore = %+v, want train-a", got)
	}
	stats := fresh.Stats()
	if stats.Reservations != 1 || stats.Routes != 1 || stats.Occupied != 2 || stats.Rejected != 0 {
		t.Fatalf("Stats() after restore = %+v, want the committed route", stats)
	}
}

func TestRestoreRejectsUnreadablePayload(t *testing.T) {
	ledger := newRailLedger(t, testRailConfig())
	addRailBlock(t, ledger, "block-a", "anchor-a", "anchor-b", 2)
	addRailBlock(t, ledger, "block-b", "anchor-b", "anchor-c", 2)
	addRailTrain(t, ledger, "train-a", "consist-a")
	beginRailRoute(t, ledger, "train-a", "block-a", "block-b")
	commitRailRoute(t, ledger, "train-a")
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
		[]byte("not-a-rail-snapshot"),
		good[:len(good)/2],
		good[:len(good)-1],
	}
	for i, payload := range payloads {
		if err := ledger.Restore(payload); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(payload %d, %d bytes) = %v, want ErrBadSnapshot", i, len(payload), err)
		}
		blocks := ledger.Blocks("train-a")
		if len(blocks) != 2 || blocks[0] != "block-a" || blocks[1] != "block-b" {
			t.Fatalf("Blocks(train-a) after rejected payload %d = %+v, want the live route", i, blocks)
		}
		if got := ledger.Occupants("block-a"); len(got) != 1 || got[0] != "train-a" {
			t.Fatalf("Occupants(block-a) after rejected payload %d = %+v, want train-a", i, got)
		}
		if got := ledger.Revision(); got != revision {
			t.Fatalf("Revision() after rejected payload %d = %d, want %d", i, got, revision)
		}
		if got := ledger.Generation(); got != generation {
			t.Fatalf("Generation() after rejected payload %d = %d, want %d", i, got, generation)
		}
	}
	released, err := ledger.Release("train-a")
	if err != nil {
		t.Fatalf("Release after rejected payloads: %v", err)
	}
	if released.Blocks != 2 {
		t.Fatalf("Release after rejected payloads = %+v, want the live route released", released)
	}
	stats := ledger.Stats()
	if stats.Rejected != 0 || stats.Routes != 0 || stats.Occupied != 0 {
		t.Fatalf("Stats() = %+v, want the live records untouched", stats)
	}
}

func TestParallelTrainsReserveSeparateBlocks(t *testing.T) {
	cfg := testRailConfig()
	cfg.MaxTrains = 6
	cfg.MaxBlocks = 12
	cfg.MaxRoutes = 6
	cfg.SealBudget = 4
	ledger := newRailLedger(t, cfg)
	for i := 0; i < 6; i++ {
		addRailTrain(t, ledger, fmt.Sprintf("train-%d", i), fmt.Sprintf("consist-%d", i))
		addRailBlock(t, ledger, fmt.Sprintf("block-%da", i), fmt.Sprintf("anchor-%da", i), fmt.Sprintf("anchor-%db", i), 2)
		addRailBlock(t, ledger, fmt.Sprintf("block-%db", i), fmt.Sprintf("anchor-%db", i), fmt.Sprintf("anchor-%dc", i), 2)
	}
	var wg sync.WaitGroup
	failures := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			trainID := fmt.Sprintf("train-%d", index)
			first := fmt.Sprintf("block-%da", index)
			second := fmt.Sprintf("block-%db", index)
			if _, err := ledger.BeginRoute(trainID, []string{first, second}); err != nil {
				failures <- fmt.Errorf("BeginRoute(%s): %w", trainID, err)
				return
			}
			if _, err := ledger.CommitRoute(trainID); err != nil {
				failures <- fmt.Errorf("CommitRoute(%s): %w", trainID, err)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("parallel route: %v", err)
	}
	for i := 0; i < 6; i++ {
		trainID := fmt.Sprintf("train-%d", i)
		order := ledger.Order(trainID)
		if len(order) != 2 || order[0] != fmt.Sprintf("block-%da", i) || order[1] != fmt.Sprintf("block-%db", i) {
			t.Fatalf("Order(%s) = %+v, want the two reserved blocks", trainID, order)
		}
		if got := ledger.Occupants(fmt.Sprintf("block-%da", i)); len(got) != 1 || got[0] != trainID {
			t.Fatalf("Occupants(block-%da) = %+v, want %s", i, got, trainID)
		}
	}
	stats := ledger.Stats()
	if stats.Trains != 6 || stats.Blocks != 12 || stats.Routes != 6 || stats.Occupied != 12 || stats.Reservations != 6 || stats.Rejected != 0 {
		t.Fatalf("Stats() = %+v, want six independent routes", stats)
	}
}
