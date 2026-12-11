package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-causal-broadcast-buffer"
)

func testCausalConfig() impl.CausalConfig {
	return impl.CausalConfig{
		MaxPeers:    4,
		MaxBuffered: 4,
	}
}

func mustRegisterPeer(t *testing.T, b *impl.CausalBuffer, id string) impl.Peer {
	t.Helper()
	peer, err := b.RegisterPeer(id)
	if err != nil {
		t.Fatalf("RegisterPeer(%q) failed: %v", id, err)
	}
	return peer
}

func mustIngest(t *testing.T, b *impl.CausalBuffer, origin string, clock []int, payload string) []impl.Message {
	t.Helper()
	delivered, err := b.Ingest(origin, clock, payload)
	if err != nil {
		t.Fatalf("Ingest(%q) failed: %v", origin, err)
	}
	return delivered
}

func TestNewBufferStartsEmpty(t *testing.T) {
	b := impl.NewCausalBuffer(testCausalConfig())
	peer := mustRegisterPeer(t, b, "peer-a")
	if peer.ID != "peer-a" || peer.Index != 0 || peer.Delivered != 0 || peer.Pending != 0 {
		t.Fatalf("peer = %+v, want a fresh first peer", peer)
	}
	if clock := b.LocalClock(); len(clock) != 1 || clock[0] != 0 {
		t.Fatalf("LocalClock = %+v, want one zero counter", clock)
	}
	if stats := b.Stats(); stats.Peers != 1 || stats.Messages != 0 {
		t.Fatalf("stats = %+v, want one peer and no messages", stats)
	}
}

func TestConfigureReplacesCausalLimits(t *testing.T) {
	b := impl.NewCausalBuffer(testCausalConfig())
	cfg := impl.CausalConfig{MaxPeers: 8, MaxBuffered: 16}
	if err := b.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := b.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	mustRegisterPeer(t, b, "peer-cfg")
	if got := len(b.LocalClock()); got != 1 {
		t.Fatalf("clock length = %d, want 1", got)
	}
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	b := impl.NewCausalBuffer(testCausalConfig())
	cases := []impl.CausalConfig{
		{MaxPeers: 0, MaxBuffered: 4},
		{MaxPeers: 2, MaxBuffered: 0},
	}
	for i, cfg := range cases {
		if err := b.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
}

func TestRegisterPeerExtendsClock(t *testing.T) {
	b := impl.NewCausalBuffer(testCausalConfig())
	first := mustRegisterPeer(t, b, "peer-1")
	second := mustRegisterPeer(t, b, "peer-2")
	if first.Index != 0 || second.Index != 1 {
		t.Fatalf("peers = %+v/%+v, want indexes 0 and 1", first, second)
	}
	if clock := b.LocalClock(); len(clock) != 2 || clock[0] != 0 || clock[1] != 0 {
		t.Fatalf("LocalClock = %+v, want two zero counters", clock)
	}
	if peers := b.Peers(); len(peers) != 2 || peers[1].ID != "peer-2" {
		t.Fatalf("Peers = %+v, want both peers in order", peers)
	}
}

func TestIngestDeliversReadyMessage(t *testing.T) {
	b := impl.NewCausalBuffer(testCausalConfig())
	mustRegisterPeer(t, b, "peer-1")
	mustRegisterPeer(t, b, "peer-2")
	delivered := mustIngest(t, b, "peer-1", []int{1, 0}, "hello")
	if len(delivered) != 1 || delivered[0].Origin != "peer-1" || delivered[0].State != impl.MessageDelivered {
		t.Fatalf("delivered = %+v, want the ready message", delivered)
	}
	if clock := b.LocalClock(); len(clock) != 2 || clock[0] != 1 || clock[1] != 0 {
		t.Fatalf("LocalClock = %+v, want peer-1 advanced", clock)
	}
	if got := b.DeliveredCount("peer-1"); got != 1 {
		t.Fatalf("DeliveredCount = %d, want 1", got)
	}
}

func TestIngestBuffersThenCascadesGap(t *testing.T) {
	b := impl.NewCausalBuffer(testCausalConfig())
	mustRegisterPeer(t, b, "peer-1")
	mustRegisterPeer(t, b, "peer-2")
	if delivered := mustIngest(t, b, "peer-2", []int{1, 1}, "late"); len(delivered) != 0 {
		t.Fatalf("delivered = %+v, want the message buffered", delivered)
	}
	if got := b.PendingCount("peer-2"); got != 1 {
		t.Fatalf("PendingCount = %d, want 1", got)
	}
	if pending := b.Pending(); len(pending) != 1 || pending[0].State != impl.MessageBuffered {
		t.Fatalf("Pending = %+v, want the buffered message", pending)
	}
	delivered := mustIngest(t, b, "peer-1", []int{1, 0}, "first")
	if len(delivered) != 2 {
		t.Fatalf("delivered = %+v, want the gap filler and the buffered message", delivered)
	}
	if delivered[0].Origin != "peer-1" || delivered[1].Origin != "peer-2" {
		t.Fatalf("delivery order = %+v, want peer-1 then peer-2", delivered)
	}
	if clock := b.LocalClock(); clock[0] != 1 || clock[1] != 1 {
		t.Fatalf("LocalClock = %+v, want both counters advanced", clock)
	}
	if got := len(b.Delivered()); got != 2 {
		t.Fatalf("Delivered = %d, want 2", got)
	}
	if got := b.PendingCount("peer-2"); got != 0 {
		t.Fatalf("PendingCount = %d, want 0", got)
	}
}

func TestIngestRejectsDuplicateMessage(t *testing.T) {
	b := impl.NewCausalBuffer(testCausalConfig())
	mustRegisterPeer(t, b, "peer-1")
	mustIngest(t, b, "peer-1", []int{1}, "first")
	if _, err := b.Ingest("peer-1", []int{1}, "second"); !errors.Is(err, impl.ErrDuplicateMessage) {
		t.Fatalf("duplicate message error = %v, want ErrDuplicateMessage", err)
	}
	if got := b.DeliveredCount("peer-1"); got != 1 {
		t.Fatalf("DeliveredCount = %d, want 1", got)
	}
}

func TestIngestRejectsClockRegression(t *testing.T) {
	b := impl.NewCausalBuffer(testCausalConfig())
	mustRegisterPeer(t, b, "peer-1")
	mustIngest(t, b, "peer-1", []int{1}, "first")
	if _, err := b.Ingest("peer-1", []int{0}, "regress"); !errors.Is(err, impl.ErrClockRegression) {
		t.Fatalf("regression error = %v, want ErrClockRegression", err)
	}
	if clock := b.LocalClock(); len(clock) != 1 || clock[0] != 1 {
		t.Fatalf("LocalClock = %+v, want the clock untouched", clock)
	}
}

func TestIngestRejectsUnknownOriginAndBadShape(t *testing.T) {
	b := impl.NewCausalBuffer(testCausalConfig())
	mustRegisterPeer(t, b, "peer-1")
	mustRegisterPeer(t, b, "peer-2")
	if _, err := b.Ingest("peer-x", []int{1, 0}, "no"); !errors.Is(err, impl.ErrPeerNotFound) {
		t.Fatalf("unknown origin error = %v, want ErrPeerNotFound", err)
	}
	if _, err := b.Ingest("peer-1", []int{1}, "short"); !errors.Is(err, impl.ErrClockShape) {
		t.Fatalf("clock shape error = %v, want ErrClockShape", err)
	}
	if stats := b.Stats(); stats.Messages != 0 {
		t.Fatalf("stats = %+v, want no accepted messages", stats)
	}
}

func TestBufferCapEnforced(t *testing.T) {
	cfg := testCausalConfig()
	cfg.MaxBuffered = 1
	b := impl.NewCausalBuffer(cfg)
	mustRegisterPeer(t, b, "peer-1")
	mustRegisterPeer(t, b, "peer-2")
	mustRegisterPeer(t, b, "peer-3")
	mustIngest(t, b, "peer-2", []int{1, 1, 0}, "gap")
	if _, err := b.Ingest("peer-3", []int{0, 1, 1}, "extra"); !errors.Is(err, impl.ErrBufferCap) {
		t.Fatalf("buffer cap error = %v, want ErrBufferCap", err)
	}
	if got := len(b.Pending()); got != 1 {
		t.Fatalf("Pending = %d, want 1", got)
	}
}

func TestPeerCapEnforced(t *testing.T) {
	cfg := testCausalConfig()
	cfg.MaxPeers = 2
	b := impl.NewCausalBuffer(cfg)
	mustRegisterPeer(t, b, "peer-1")
	mustRegisterPeer(t, b, "peer-2")
	if _, err := b.RegisterPeer("peer-3"); !errors.Is(err, impl.ErrPeerCap) {
		t.Fatalf("peer cap error = %v, want ErrPeerCap", err)
	}
	if got := b.Stats().Peers; got != 2 {
		t.Fatalf("Peers = %d, want 2", got)
	}
}

func TestSealRejectsNewMessages(t *testing.T) {
	b := impl.NewCausalBuffer(testCausalConfig())
	mustRegisterPeer(t, b, "peer-1")
	if err := b.Seal(); err != nil {
		t.Fatalf("Seal failed: %v", err)
	}
	if !b.Sealed() {
		t.Fatalf("Sealed = false, want true")
	}
	if _, err := b.Ingest("peer-1", []int{1}, "late"); !errors.Is(err, impl.ErrSealed) {
		t.Fatalf("sealed ingest error = %v, want ErrSealed", err)
	}
	if stats := b.Stats(); stats.Messages != 0 {
		t.Fatalf("stats = %+v, want no messages", stats)
	}
}

func TestSnapshotRestoresClockAndPending(t *testing.T) {
	b := impl.NewCausalBuffer(testCausalConfig())
	mustRegisterPeer(t, b, "peer-1")
	mustRegisterPeer(t, b, "peer-2")
	mustIngest(t, b, "peer-1", []int{1, 0}, "first")
	mustIngest(t, b, "peer-2", []int{1, 1}, "waiting")
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewCausalBuffer(testCausalConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if clock := restored.LocalClock(); len(clock) != 2 || clock[0] != 1 || clock[1] != 0 {
		t.Fatalf("restored clock = %+v, want peer-1 advanced only", clock)
	}
	if got := restored.PendingCount("peer-2"); got != 1 {
		t.Fatalf("restored PendingCount = %d, want 1", got)
	}
	delivered := mustIngest(t, restored, "peer-1", []int{2, 0}, "second")
	if len(delivered) != 2 || delivered[1].Origin != "peer-2" {
		t.Fatalf("delivered after restore = %+v, want the buffered peer-2 message", delivered)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	b := impl.NewCausalBuffer(testCausalConfig())
	mustRegisterPeer(t, b, "peer-1")
	mustIngest(t, b, "peer-1", []int{1}, "keep")
	data, err := b.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := b.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := b.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if got := b.DeliveredCount("peer-1"); got != 1 {
		t.Fatalf("DeliveredCount after rejected restore = %d, want 1", got)
	}
}

func TestConcurrentIngestFromDifferentOrigins(t *testing.T) {
	cfg := impl.CausalConfig{MaxPeers: 16, MaxBuffered: 16}
	b := impl.NewCausalBuffer(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		mustRegisterPeer(t, b, fmt.Sprintf("peer-%02d", i))
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			clock := make([]int, workers)
			clock[i] = 1
			_, errs[i] = b.Ingest(fmt.Sprintf("peer-%02d", i), clock, fmt.Sprintf("payload-%d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("ingest %d failed: %v", i, err)
		}
	}
	if got := len(b.Delivered()); got != workers {
		t.Fatalf("Delivered = %d, want %d", got, workers)
	}
	clock := b.LocalClock()
	for i, value := range clock {
		if value != 1 {
			t.Fatalf("clock[%d] = %d, want 1", i, value)
		}
	}
}
