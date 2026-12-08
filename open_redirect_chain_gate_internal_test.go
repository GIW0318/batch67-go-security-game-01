package task

import (
	"errors"
	"sync"
	"testing"
)

func newInternalGate(t *testing.T) *OpenRedirectChainGate {
	t.Helper()
	gate, err := NewOpenRedirectChainGate(ChainConfig{
		SiteOrigin:    "https://shop.example.test",
		MaxHops:       7,
		MaxURLLength:  2048,
		MaxCandidates: 64,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gate.SetAllowRules("checkout", []AllowRule{{Host: "shop.example.test", Port: "443", Scheme: "https"}}); err != nil {
		t.Fatal(err)
	}
	return gate
}

func TestChainRecordsRemovedAfterTerminal(t *testing.T) {
	gate := newInternalGate(t)

	id, err := gate.BeginChain("checkout", "https://shop.example.test/pay")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gate.AppendHop(id, "/step"); err != nil {
		t.Fatal(err)
	}
	if _, err := gate.FinishChain(id); err != nil {
		t.Fatal(err)
	}
	gate.mu.RLock()
	_, present := gate.chains[id]
	gate.mu.RUnlock()
	if present {
		t.Fatal("finished chain record was not removed")
	}

	id2, err := gate.BeginChain("checkout", "/pay")
	if err != nil {
		t.Fatal(err)
	}
	if err := gate.DropChain(id2); err != nil {
		t.Fatal(err)
	}
	gate.mu.RLock()
	_, present = gate.chains[id2]
	gate.mu.RUnlock()
	if present {
		t.Fatal("dropped chain record was not removed")
	}
	if err := gate.DropChain(id2); !errors.Is(err, ErrUnknownChain) {
		t.Fatalf("double drop error=%v want ErrUnknownChain", err)
	}
}

func TestRestoreMarksChainsStaleAndDropClears(t *testing.T) {
	gate := newInternalGate(t)
	id, err := gate.BeginChain("checkout", "/pay")
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := gate.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := gate.Restore(snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err := gate.AppendHop(id, "/more"); !errors.Is(err, ErrChainStale) {
		t.Fatalf("append after restore err=%v want ErrChainStale", err)
	}
	if err := gate.DropChain(id); err != nil {
		t.Fatal(err)
	}
	gate.mu.RLock()
	if len(gate.chains) != 0 {
		t.Fatalf("chains map not empty after cleanup: %d", len(gate.chains))
	}
	gate.mu.RUnlock()
}

func TestConcurrentChainMapConverges(t *testing.T) {
	gate := newInternalGate(t)
	var wg sync.WaitGroup
	for worker := 0; worker < 32; worker++ {
		wg.Add(1)
		go func(seed int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				id, err := gate.BeginChain("checkout", "https://shop.example.test/pay")
				if err != nil {
					return
				}
				if (seed+i)%2 == 0 {
					_, _ = gate.AppendHop(id, "/step")
					_, _ = gate.FinishChain(id)
				} else {
					_ = gate.DropChain(id)
				}
			}
		}(worker)
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = gate.SetAllowRules("checkout", []AllowRule{{Host: "shop.example.test", Port: "443", Scheme: "https"}})
		}()
	}
	wg.Wait()
	gate.mu.RLock()
	remaining := len(gate.chains)
	purposes := len(gate.purposes)
	gate.mu.RUnlock()
	if remaining != 0 {
		t.Fatalf("chain map leaked %d records", remaining)
	}
	if purposes != 1 {
		t.Fatalf("purposes map size=%d want 1", purposes)
	}
}

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	gate := newInternalGate(t)
	data, err := gate.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	gen, err := gate.SetAllowRules("checkout", []AllowRule{{Host: "other.example.test", Port: "443", Scheme: "https"}})
	if err != nil || gen != 2 {
		t.Fatalf("gen=%d err=%v", gen, err)
	}
	if err := gate.Restore(data); err != nil {
		t.Fatal(err)
	}
	if gate.AllowGeneration() != 1 {
		t.Fatalf("generation after restore=%d want 1", gate.AllowGeneration())
	}
	snap, err := gate.AllowSnapshot("checkout")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Rules) != 1 || snap.Rules[0].Host != "shop.example.test" {
		t.Fatalf("restored rules=%+v", snap.Rules)
	}
	if err := gate.Restore([]byte("{not json")); err == nil {
		t.Fatal("corrupt snapshot must fail")
	}
	if err := gate.Restore([]byte(`{"version":99}`)); err == nil {
		t.Fatal("unknown snapshot version must fail")
	}
}
