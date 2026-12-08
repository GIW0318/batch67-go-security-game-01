// Package contract_test pins the edge-case and safety invariants demanded by
// the batch67-go-safety-net-02 task brief: null/empty inputs, duplicates,
// out-of-range parameters, time-window interleaving, the dual-key same-IID
// attribution attack, snapshot corruption isolation and concurrent single
// winner semantics. All cases are deterministic and safe to run under -race.
package contract_test

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-net-02"
)

func contractNode() *impl.CgaSendValidation {
	return impl.NewCgaSendValidation(impl.CgaConfig{
		MaxCollision:    8192,
		MaxCacheEntries: 4,
		TimestampWindow: 5,
		CacheLifetime:   100,
		MaxUnverified:   16,
	})
}

func configure(t *testing.T, node *impl.CgaSendValidation, iface, prefix string, sec int) {
	t.Helper()
	if err := node.ConfigureInterface(iface, prefix, sec); err != nil {
		t.Fatalf("ConfigureInterface(%q,%q,%d): %v", iface, prefix, sec, err)
	}
}

func generate(t *testing.T, node *impl.CgaSendValidation, iface, key, ext string) impl.CgaAddress {
	t.Helper()
	addr, err := node.GenerateAddress(iface, key, ext)
	if err != nil {
		t.Fatalf("GenerateAddress(key=%q ext=%q): %v", key, ext, err)
	}
	return addr
}

func signAdv(t *testing.T, node *impl.CgaSendValidation, adv impl.Advertisement) impl.Advertisement {
	t.Helper()
	signed, err := node.SignAdvertisement(adv)
	if err != nil {
		t.Fatalf("SignAdvertisement: %v", err)
	}
	return signed
}

func verify(t *testing.T, node *impl.CgaSendValidation, iface string, adv impl.Advertisement) (impl.NeighborEntry, error) {
	t.Helper()
	return node.VerifyAdvertisement(iface, adv)
}

func TestContractConfigureBoundary(t *testing.T) {
	node := contractNode()

	if err := node.ConfigureInterface("", "2001:db8:1:2", 8); !errors.Is(err, impl.ErrInvalidInterface) {
		t.Fatalf("empty iface err=%v, want ErrInvalidInterface", err)
	}
	if err := node.ConfigureInterface("eth0", "   ", 8); !errors.Is(err, impl.ErrInvalidInterface) {
		t.Fatalf("blank prefix err=%v, want ErrInvalidInterface", err)
	}
	if err := node.ConfigureInterface("   ", "2001:db8:1:2", 8); !errors.Is(err, impl.ErrInvalidInterface) {
		t.Fatalf("blank iface err=%v, want ErrInvalidInterface", err)
	}

	for _, sec := range []int{-1, 0, 65, 100} {
		if err := node.ConfigureInterface(fmt.Sprintf("eth-sec-%d", sec), "2001:db8:2:1", sec); !errors.Is(err, impl.ErrInvalidSec) {
			t.Fatalf("sec=%d err=%v, want ErrInvalidSec", sec, err)
		}
	}

	configure(t, node, "eth-min", "2001:db8:3:1", 1)
	configure(t, node, "eth-max", "2001:db8:3:2", 64)

	if err := node.ConfigureInterface("eth-min", "2001:db8:9:9", 8); !errors.Is(err, impl.ErrInterfaceExists) {
		t.Fatalf("duplicate iface err=%v, want ErrInterfaceExists", err)
	}
}

func TestContractGenerateBoundaryAndBudget(t *testing.T) {
	node := contractNode()
	configure(t, node, "eth0", "2001:db8:1:2", 8)

	if _, err := node.GenerateAddress("eth0", "  ", "ext"); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("blank key err=%v, want ErrInvalidKey", err)
	}
	if _, err := node.GenerateAddress("eth-missing", "key", "ext"); !errors.Is(err, impl.ErrUnknownInterface) {
		t.Fatalf("unknown iface err=%v, want ErrUnknownInterface", err)
	}

	low := impl.NewCgaSendValidation(impl.CgaConfig{MaxCollision: 8192, MaxCacheEntries: 4, TimestampWindow: 5, CacheLifetime: 100, MaxUnverified: 16})
	configure(t, low, "eth1", "2001:db8:4:1", 1)
	addr := generate(t, low, "eth1", "sec1-key", "sec1-ext")
	if addr.Sec != 1 || node.LeadingZeros(addr) < 1 {
		t.Fatalf("sec=1 address not valid: sec=%d zeros=%d", addr.Sec, node.LeadingZeros(addr))
	}
	if err := low.VerifyAddress(addr); err != nil {
		t.Fatalf("sec=1 generated address must verify: %v", err)
	}

	budget := impl.NewCgaSendValidation(impl.CgaConfig{MaxCollision: 1, MaxCacheEntries: 4, TimestampWindow: 5, CacheLifetime: 100, MaxUnverified: 16})
	configure(t, budget, "eth2", "2001:db8:2:1", 24)
	if _, err := budget.GenerateAddress("eth2", "pub-key-gamma", "ext-c"); !errors.Is(err, impl.ErrCollisionBudget) {
		t.Fatalf("Sec=24 MaxCollision=1 err=%v, want ErrCollisionBudget", err)
	}
	if got := budget.Stats().Addresses; got != 0 {
		t.Fatalf("budget exhaustion must not count an address, got %d", got)
	}

	hardCap := impl.NewCgaSendValidation(impl.CgaConfig{MaxCollision: 0, MaxCacheEntries: 4, TimestampWindow: 5, CacheLifetime: 100, MaxUnverified: 16})
	configure(t, hardCap, "eth3", "2001:db8:64::", 64)
	if _, err := hardCap.GenerateAddress("eth3", "sec64-key", "sec64-ext"); !errors.Is(err, impl.ErrCollisionBudget) {
		t.Fatalf("Sec=64 single-attempt cap err=%v, want ErrCollisionBudget", err)
	}

	badID := impl.CgaAddress{Prefix: "2001:db8:1:2", PublicKey: "k", Sec: 8, InterfaceID: "zzzz"}
	if err := node.VerifyAddress(badID); !errors.Is(err, impl.ErrLeadingZeros) {
		t.Fatalf("non-hex IID err=%v, want ErrLeadingZeros", err)
	}
}

func TestContractEmptyLLAndBlankProof(t *testing.T) {
	node := contractNode()
	configure(t, node, "eth0", "2001:db8:1:2", 8)
	addr := generate(t, node, "eth0", "empty-ll-key", "empty-ll-ext")

	adv := signAdv(t, node, impl.Advertisement{Address: addr, Timestamp: 0, LLAddr: ""})
	if _, err := verify(t, node, "eth0", adv); !errors.Is(err, impl.ErrInvalidAdvertisement) {
		t.Fatalf("empty LL err=%v, want ErrInvalidAdvertisement", err)
	}
	if _, ok := node.Lookup("eth0", addr.AddressString()); ok {
		t.Fatal("empty-LL advertisement must not be cached")
	}

	adv = signAdv(t, node, impl.Advertisement{Address: addr, Timestamp: 0, LLAddr: "   "})
	if _, err := verify(t, node, "eth0", adv); !errors.Is(err, impl.ErrInvalidAdvertisement) {
		t.Fatalf("blank LL err=%v, want ErrInvalidAdvertisement", err)
	}

	if err := node.AuthorizeRouter("eth0", "aa:bb:cc:00:10", ""); !errors.Is(err, impl.ErrInvalidRouter) {
		t.Fatalf("blank proof authorize err=%v, want ErrInvalidRouter", err)
	}
	if err := node.AuthorizeRouter("eth0", "", "proof"); !errors.Is(err, impl.ErrInvalidRouter) {
		t.Fatalf("blank ll authorize err=%v, want ErrInvalidRouter", err)
	}

	routerAdv := signAdv(t, node, impl.Advertisement{
		Address: addr, Timestamp: 0, LLAddr: "aa:bb:cc:00:10", Router: true, RouterProof: "",
	})
	if _, err := verify(t, node, "eth0", routerAdv); !errors.Is(err, impl.ErrRouterUnauthorized) {
		t.Fatalf("blank router proof err=%v, want ErrRouterUnauthorized", err)
	}
	if got := node.Stats().Dropped; got != 3 {
		t.Fatalf("expected 3 dropped rejections, got %d", got)
	}
}

func TestContractLLNormalizationAndProofBinding(t *testing.T) {
	node := contractNode()
	configure(t, node, "eth0", "2001:db8:1:2", 8)
	if err := node.AuthorizeRouter("eth0", "AA:BB:CC:00:01", "proof-x"); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if err := node.AuthorizeRouter("eth0", "aa:bb:cc:00:01", "proof-x"); err != nil {
		t.Fatalf("duplicate normalized authorization must be idempotent: %v", err)
	}

	compact := generate(t, node, "eth0", "norm-key-a", "norm-ext-a")
	compactAdv := signAdv(t, node, impl.Advertisement{
		Address: compact, Timestamp: 0, LLAddr: "aabbcc0001", Router: true, RouterProof: "proof-x",
	})
	entry, err := verify(t, node, "eth0", compactAdv)
	if err != nil {
		t.Fatalf("compact normalized LL must match authorization: %v", err)
	}
	if !entry.Router || node.Stats().RouterOK != 1 {
		t.Fatalf("router entry not recorded: %+v stats=%+v", entry, node.Stats())
	}

	dashed := generate(t, node, "eth0", "norm-key-b", "norm-ext-b")
	dashedAdv := signAdv(t, node, impl.Advertisement{
		Address: dashed, Timestamp: 1, LLAddr: "aa-bb-cc-00-01", Router: true, RouterProof: "proof-x",
	})
	if _, err := verify(t, node, "eth0", dashedAdv); err != nil {
		t.Fatalf("dashed normalized LL must match authorization: %v", err)
	}

	wrongProof := generate(t, node, "eth0", "norm-key-c", "norm-ext-c")
	wrongAdv := signAdv(t, node, impl.Advertisement{
		Address: wrongProof, Timestamp: 2, LLAddr: "AA:BB:CC:00:01", Router: true, RouterProof: "proof-y",
	})
	if _, err := verify(t, node, "eth0", wrongAdv); !errors.Is(err, impl.ErrRouterUnauthorized) {
		t.Fatalf("same LL different proof err=%v, want ErrRouterUnauthorized", err)
	}

	if _, ok := node.Lookup("eth0", wrongProof.AddressString()); ok {
		t.Fatal("unauthorized proof advertisement must not be cached")
	}
}

func TestContractHeadlineDualKeySameInterfaceID(t *testing.T) {
	// Reproduces the brief's attribution-misplacement scenario: one link
	// layer address, two public keys claiming the same interface identifier.
	// Address hash rebuild must bind the IID to the public key and reject the
	// second key before any cache write; the honest entry stays intact.
	node := contractNode()
	configure(t, node, "eth0", "2001:db8:1:2", 8)
	honest := generate(t, node, "eth0", "honest-public-key", "honest-ext")
	honestAddress := honest.AddressString()

	honestAdv := signAdv(t, node, impl.Advertisement{
		Address: honest, Timestamp: 0, LLAddr: "aa:bb:cc:att:01",
	})
	if entry, err := verify(t, node, "eth0", honestAdv); err != nil {
		t.Fatalf("honest advertisement: %v", err)
	} else if entry.LLAddr != "aa:bb:cc:att:01" {
		t.Fatalf("honest entry LL = %q", entry.LLAddr)
	}
	cached, ok := node.Lookup("eth0", honestAddress)
	if !ok || cached.LLAddr != "aa:bb:cc:att:01" {
		t.Fatalf("honest neighbor missing or poisoned: %+v ok=%v", cached, ok)
	}

	attacker := honest
	attacker.PublicKey = "attacker-public-key"
	attackAdv := signAdv(t, node, impl.Advertisement{
		Address: attacker, Timestamp: 0, LLAddr: "aa:bb:cc:att:01",
	})
	if _, err := verify(t, node, "eth0", attackAdv); !errors.Is(err, impl.ErrLeadingZeros) {
		t.Fatalf("dual-key same IID err=%v, want ErrLeadingZeros (hash rebuild must bind key)", err)
	}
	if cached, ok := node.Lookup("eth0", honestAddress); !ok || cached.LLAddr != "aa:bb:cc:att:01" || !cached.Verified {
		t.Fatalf("honest cache entry altered by attack: %+v ok=%v", cached, ok)
	}

	// A newer honest advertisement for the same address still updates normally.
	freshHonest := honest
	honestNewer := signAdv(t, node, impl.Advertisement{
		Address: freshHonest, Timestamp: 1, LLAddr: "aa:bb:cc:att:01",
	})
	if _, err := verify(t, node, "eth0", honestNewer); err != nil {
		t.Fatalf("newer honest advertisement after attack must succeed: %v", err)
	}

	// Reverse ordering on a clean node: attack first must not block the owner.
	clean := contractNode()
	configure(t, clean, "eth0", "2001:db8:1:2", 8)
	owner := generate(t, clean, "eth0", "owner-key", "owner-ext")
	rogue := owner
	rogue.PublicKey = "rogue-key"
	rogueAdv := signAdv(t, clean, impl.Advertisement{Address: rogue, Timestamp: 0, LLAddr: "aa:bb:cc:att:02"})
	if _, err := verify(t, clean, "eth0", rogueAdv); !errors.Is(err, impl.ErrLeadingZeros) {
		t.Fatalf("attack-first err=%v, want ErrLeadingZeros", err)
	}
	if _, ok := clean.Lookup("eth0", owner.AddressString()); ok {
		t.Fatal("attack-first must not create a cache entry")
	}
	ownerAdv := signAdv(t, clean, impl.Advertisement{Address: owner, Timestamp: 0, LLAddr: "aa:bb:cc:att:02"})
	if _, err := verify(t, clean, "eth0", ownerAdv); err != nil {
		t.Fatalf("owner advertisement after attack must succeed: %v", err)
	}
}

func TestContractTimestampBoundaryInterleaving(t *testing.T) {
	node := impl.NewCgaSendValidation(impl.CgaConfig{
		MaxCollision: 8192, MaxCacheEntries: 100, TimestampWindow: 5, CacheLifetime: 1000, MaxUnverified: 100,
	})
	configure(t, node, "eth0", "2001:db8:1:2", 8)
	addr := generate(t, node, "eth0", "boundary-key", "boundary-ext")

	check := func(timestamp int64, want error) {
		t.Helper()
		adv := signAdv(t, node, impl.Advertisement{Address: addr, Timestamp: timestamp, LLAddr: "aa:bb:cc:bd:00:01"})
		_, err := verify(t, node, "eth0", adv)
		if want == nil {
			if err != nil {
				t.Fatalf("ts=%d unexpected err=%v", timestamp, err)
			}
			return
		}
		if !errors.Is(err, want) {
			t.Fatalf("ts=%d err=%v, want %v", timestamp, err, want)
		}
	}

	node.SetNow(0)
	check(-6, impl.ErrTimestampWindow)
	check(-5, nil)
	check(5, nil)
	check(6, impl.ErrTimestampWindow)
	check(5, impl.ErrTimestampReplay)
	check(4, impl.ErrTimestampReplay)

	node.SetNow(10)
	check(5, impl.ErrTimestampReplay)
	check(15, nil)
	check(16, impl.ErrTimestampWindow)

	entry, ok := node.Lookup("eth0", addr.AddressString())
	if !ok || entry.Timestamp != 15 {
		t.Fatalf("final entry = %+v ok=%v, want timestamp 15", entry, ok)
	}
}

func TestContractCacheBudgetAndExpiryWatermark(t *testing.T) {
	// Wide time window so the aged entry's original timestamp stays inside the
	// skew window after the logical clock jumps; cache lifetime still expires it.
	node := impl.NewCgaSendValidation(impl.CgaConfig{
		MaxCollision: 8192, MaxCacheEntries: 1, TimestampWindow: 1000, CacheLifetime: 100, MaxUnverified: 16,
	})
	configure(t, node, "eth0", "2001:db8:1:2", 8)
	first := generate(t, node, "eth0", "cache-first-key", "cache-first-ext")
	second := generate(t, node, "eth0", "cache-second-key", "cache-second-ext")

	firstAdv := signAdv(t, node, impl.Advertisement{Address: first, Timestamp: 0, LLAddr: "aa:00:00:00:01"})
	if _, err := verify(t, node, "eth0", firstAdv); err != nil {
		t.Fatalf("first entry: %v", err)
	}
	secondAdv := signAdv(t, node, impl.Advertisement{Address: second, Timestamp: 0, LLAddr: "aa:00:00:00:02"})
	if _, err := verify(t, node, "eth0", secondAdv); !errors.Is(err, impl.ErrCacheBudget) {
		t.Fatalf("capacity=1 second err=%v, want ErrCacheBudget", err)
	}
	if _, ok := node.Lookup("eth0", first.AddressString()); !ok {
		t.Fatal("existing entry must survive capacity rejection")
	}

	node.SetNow(200)
	if removed := node.Expire("eth0"); removed != 1 {
		t.Fatalf("expire removed=%d, want 1", removed)
	}
	if _, ok := node.Lookup("eth0", first.AddressString()); ok {
		t.Fatal("expired entry must be removed")
	}

	// Watermark survives expiry: the old timestamp is still a replay, while a
	// fresh in-window newer timestamp can re-create the entry in the freed slot.
	oldReplay := signAdv(t, node, impl.Advertisement{Address: first, Timestamp: 0, LLAddr: "aa:00:00:00:01"})
	if _, err := verify(t, node, "eth0", oldReplay); !errors.Is(err, impl.ErrTimestampReplay) {
		t.Fatalf("post-expiry old ts err=%v, want ErrTimestampReplay (watermark retained)", err)
	}
	refreshed := signAdv(t, node, impl.Advertisement{Address: first, Timestamp: 200, LLAddr: "aa:00:00:00:01"})
	if _, err := verify(t, node, "eth0", refreshed); err != nil {
		t.Fatalf("fresh in-window timestamp after expiry: %v", err)
	}
	if _, ok := node.Lookup("eth0", first.AddressString()); !ok {
		t.Fatal("refreshed entry must be cached again")
	}
}

func TestContractUnverifiedBudgetResetAndUnknownAccessors(t *testing.T) {
	node := impl.NewCgaSendValidation(impl.CgaConfig{
		MaxCollision: 8192, MaxCacheEntries: 4, TimestampWindow: 5, CacheLifetime: 100, MaxUnverified: 2,
	})
	configure(t, node, "eth0", "2001:db8:1:2", 8)
	bad := generate(t, node, "eth0", "bad-sig-key", "bad-sig-ext")

	for i := 0; i < 2; i++ {
		badAdv := signAdv(t, node, impl.Advertisement{
			Address: bad, Timestamp: int64(i), LLAddr: fmt.Sprintf("aa:bb:cc:bad:%02x", i),
		})
		badAdv.LLAddr = fmt.Sprintf("aa:bb:cc:bad:%02x", 0x99+i)
		if _, err := verify(t, node, "eth0", badAdv); !errors.Is(err, impl.ErrBadSignature) {
			t.Fatalf("tampered sig #%d err=%v, want ErrBadSignature", i, err)
		}
	}
	blocked := signAdv(t, node, impl.Advertisement{Address: bad, Timestamp: 2, LLAddr: "aa:bb:cc:bad:ff"})
	if _, err := verify(t, node, "eth0", blocked); !errors.Is(err, impl.ErrUnverifiedBudget) {
		t.Fatalf("unverified budget err=%v, want ErrUnverifiedBudget", err)
	}
	if err := node.ResetUnverified("eth0"); err != nil {
		t.Fatalf("ResetUnverified: %v", err)
	}
	if node.Stats().Unverified != 0 {
		t.Fatalf("Unverified counter after reset = %d, want 0", node.Stats().Unverified)
	}
	validAfterReset := signAdv(t, node, impl.Advertisement{Address: bad, Timestamp: 2, LLAddr: "aa:bb:cc:bad:ff"})
	if _, err := verify(t, node, "eth0", validAfterReset); err != nil {
		t.Fatalf("valid advertisement after reset must pass: %v", err)
	}

	if _, ok := node.Lookup("eth-missing", "anything"); ok {
		t.Fatal("Lookup on unknown interface must return false")
	}
	if removed := node.Expire("eth-missing"); removed != 0 {
		t.Fatalf("Expire unknown iface = %d, want 0", removed)
	}
	if err := node.ResetUnverified("eth-missing"); !errors.Is(err, impl.ErrUnknownInterface) {
		t.Fatalf("ResetUnverified unknown iface err=%v, want ErrUnknownInterface", err)
	}
	if _, err := node.VerifyAdvertisement("eth-missing", validAfterReset); !errors.Is(err, impl.ErrUnknownInterface) {
		t.Fatalf("Verify unknown iface err=%v, want ErrUnknownInterface", err)
	}
}

func TestContractSnapshotCorruptionIsolationAndRestore(t *testing.T) {
	node := impl.NewCgaSendValidation(impl.CgaConfig{
		MaxCollision: 8192, MaxCacheEntries: 64, TimestampWindow: 5, CacheLifetime: 100, MaxUnverified: 16,
	})
	configure(t, node, "eth0", "2001:db8:1:2", 8)
	if err := node.AuthorizeRouter("eth0", "aa:bb:cc:00:05", "router-proof-1"); err != nil {
		t.Fatalf("authorize router: %v", err)
	}
	addr := generate(t, node, "eth0", "snapshot-key", "snapshot-ext")
	adv := signAdv(t, node, impl.Advertisement{Address: addr, Timestamp: 4, LLAddr: "aa:bb:cc:00:05"})
	if _, err := verify(t, node, "eth0", adv); err != nil {
		t.Fatalf("initial verify: %v", err)
	}
	data, err := node.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	corrupt := [][]byte{
		nil,
		[]byte(""),
		[]byte("{"),
		[]byte("[]"),
		[]byte(`{"version":99,"now":0,"interfaces":[]}`),
		[]byte(`{"version":1,"now":0,"stats":{},"interfaces":[{"name":"eth0","prefix":"p","sec":8,"routers":[],"entries":[],"watermarks":{},"bindings":[{"prefix":"p","public_key":"k","ext":"e","collision":0,"sec":8,"interface_id":"01234567"}],"unverified":0}]}`),
		[]byte(`{"version":1,"now":0,"stats":{},"interfaces":[{"name":"","prefix":"p","sec":8}]}`),
	}
	for i, bad := range corrupt {
		if err := node.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("corrupt snapshot #%d err=%v, want ErrBadSnapshot", i, err)
		}
		if _, ok := node.Lookup("eth0", addr.AddressString()); !ok {
			t.Fatalf("corrupt restore #%d disturbed live cache", i)
		}
		if _, err := verify(t, node, "eth0", adv); !errors.Is(err, impl.ErrTimestampReplay) {
			t.Fatalf("corrupt restore #%d disturbed watermark: err=%v", i, err)
		}
	}

	restored := contractNode()
	configure(t, restored, "eth0", "2001:db8:1:2", 8)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore valid snapshot: %v", err)
	}
	if _, ok := restored.Lookup("eth0", addr.AddressString()); !ok {
		t.Fatal("restored node lost cached entry")
	}
	if _, err := verify(t, restored, "eth0", adv); !errors.Is(err, impl.ErrTimestampReplay) {
		t.Fatalf("restored watermark not retained: %v", err)
	}

	// Router authorization is part of the snapshot and survives restore.
	routerAddr := generate(t, restored, "eth0", "restored-router-key", "restored-router-ext")
	routerAdv := signAdv(t, restored, impl.Advertisement{
		Address: routerAddr, Timestamp: 4, LLAddr: "aa:bb:cc:00:05", Router: true, RouterProof: "router-proof-1",
	})
	if entry, err := verify(t, restored, "eth0", routerAdv); err != nil {
		t.Fatalf("restored router authorization must work: %v", err)
	} else if !entry.Router {
		t.Fatal("restored router flag not recorded")
	}
}

func TestContractConcurrentSameAdvertisementSingleWinner(t *testing.T) {
	node := contractNode()
	configure(t, node, "eth0", "2001:db8:1:2", 8)
	addr := generate(t, node, "eth0", "concurrent-key", "concurrent-ext")
	adv := signAdv(t, node, impl.Advertisement{Address: addr, Timestamp: 0, LLAddr: "aa:bb:cc:cc:01"})

	const fanout = 16
	start := make(chan struct{})
	var wg sync.WaitGroup
	var winners, replays, others, panics int64
	for i := 0; i < fanout; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					atomic.AddInt64(&panics, 1)
					t.Errorf("concurrent verify panic: %v", recovered)
				}
			}()
			<-start
			_, err := node.VerifyAdvertisement("eth0", adv)
			switch {
			case err == nil:
				atomic.AddInt64(&winners, 1)
			case errors.Is(err, impl.ErrTimestampReplay):
				atomic.AddInt64(&replays, 1)
			default:
				atomic.AddInt64(&others, 1)
			}
		}()
	}
	close(start)
	wg.Wait()

	if panics != 0 {
		t.Fatalf("panics=%d", panics)
	}
	if winners != 1 || replays != fanout-1 || others != 0 {
		t.Fatalf("winners=%d replays=%d others=%d, want 1/%d/0", winners, replays, others, fanout-1)
	}
	if got := node.Stats().Verified; got != 1 {
		t.Fatalf("Verified counter=%d, want 1", got)
	}
}
