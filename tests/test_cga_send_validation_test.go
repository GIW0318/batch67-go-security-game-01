package task

import (
	"errors"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-net-02"
)

func newCgaNode() *impl.CgaSendValidation {
	return impl.NewCgaSendValidation(impl.CgaConfig{
		MaxCollision:    8192,
		MaxCacheEntries: 4,
		TimestampWindow: 5,
		CacheLifetime:   100,
		MaxUnverified:   16,
	})
}

func configuredCga(t *testing.T, sec int) *impl.CgaSendValidation {
	t.Helper()
	ex := newCgaNode()
	if err := ex.ConfigureInterface("eth0", "2001:db8:1:2", sec); err != nil {
		t.Fatalf("configure eth0: %v", err)
	}
	return ex
}

func generateCga(t *testing.T, ex *impl.CgaSendValidation, iface, key, ext string) impl.CgaAddress {
	t.Helper()
	addr, err := ex.GenerateAddress(iface, key, ext)
	if err != nil {
		t.Fatalf("generate address for %s: %v", key, err)
	}
	return addr
}

func signedAdvertisement(t *testing.T, ex *impl.CgaSendValidation, addr impl.CgaAddress, timestamp int64, lladdr string, router bool, proof string) impl.Advertisement {
	t.Helper()
	adv, err := ex.SignAdvertisement(impl.Advertisement{
		Address:     addr,
		Timestamp:   timestamp,
		LLAddr:      lladdr,
		Router:      router,
		RouterProof: proof,
	})
	if err != nil {
		t.Fatalf("sign advertisement: %v", err)
	}
	return adv
}

func TestConfigureInterfaceValidatesParameters(t *testing.T) {
	ex := newCgaNode()
	if err := ex.ConfigureInterface("", "2001:db8:1:2", 8); !errors.Is(err, impl.ErrInvalidInterface) {
		t.Fatalf("empty interface err = %v, want ErrInvalidInterface", err)
	}
	if err := ex.ConfigureInterface("eth7", "", 8); !errors.Is(err, impl.ErrInvalidInterface) {
		t.Fatalf("empty prefix err = %v, want ErrInvalidInterface", err)
	}
	if err := ex.ConfigureInterface("eth7", "2001:db8:1:3", 0); !errors.Is(err, impl.ErrInvalidSec) {
		t.Fatalf("zero sec err = %v, want ErrInvalidSec", err)
	}
	if err := ex.ConfigureInterface("eth7", "2001:db8:1:3", 8); err != nil {
		t.Fatalf("configure valid interface: %v", err)
	}
	if err := ex.ConfigureInterface("eth7", "2001:db8:1:4", 8); !errors.Is(err, impl.ErrInterfaceExists) {
		t.Fatalf("duplicate interface err = %v, want ErrInterfaceExists", err)
	}
}

func TestGenerateAddressMeetsSecurityParameter(t *testing.T) {
	ex := configuredCga(t, 8)
	addr := generateCga(t, ex, "eth0", "pub-key-alpha", "ext-1")
	if addr.Prefix != "2001:db8:1:2" {
		t.Fatalf("prefix = %q", addr.Prefix)
	}
	if addr.Sec != 8 {
		t.Fatalf("sec = %d, want 8", addr.Sec)
	}
	if ex.LeadingZeros(addr) < 8 {
		t.Fatalf("leading zeros = %d, want at least 8", ex.LeadingZeros(addr))
	}
	if len(addr.InterfaceID) != 16 {
		t.Fatalf("interface id = %q, want 16 hex chars", addr.InterfaceID)
	}
	if len(ex.AddressHash(addr)) != 64 {
		t.Fatalf("address hash length = %d, want 64", len(ex.AddressHash(addr)))
	}
	if !strings.Contains(addr.AddressString(), addr.InterfaceID) {
		t.Fatalf("address string %q does not carry the interface id", addr.AddressString())
	}
	if ex.Stats().Addresses != 1 {
		t.Fatalf("generated address count = %d, want 1", ex.Stats().Addresses)
	}
}

func TestGenerateAddressIsDeterministic(t *testing.T) {
	ex := configuredCga(t, 8)
	first := generateCga(t, ex, "eth0", "pub-key-beta", "ext-a")
	second := generateCga(t, ex, "eth0", "pub-key-beta", "ext-a")
	if first.InterfaceID != second.InterfaceID || first.Collision != second.Collision {
		t.Fatalf("same parameters produced %q and %q", first.InterfaceID, second.InterfaceID)
	}
	other := generateCga(t, ex, "eth0", "pub-key-beta", "ext-b")
	if other.AddressString() == first.AddressString() {
		t.Fatalf("different extension parameters produced the same address %q", other.AddressString())
	}
}

func TestGenerateAddressHonorsCollisionLimit(t *testing.T) {
	ex := impl.NewCgaSendValidation(impl.CgaConfig{
		MaxCollision:    1,
		MaxCacheEntries: 4,
		TimestampWindow: 5,
		CacheLifetime:   100,
		MaxUnverified:   16,
	})
	if err := ex.ConfigureInterface("eth1", "2001:db8:2:1", 24); err != nil {
		t.Fatalf("configure eth1: %v", err)
	}
	if _, err := ex.GenerateAddress("eth1", "pub-key-gamma", "ext-c"); !errors.Is(err, impl.ErrCollisionBudget) {
		t.Fatalf("collision budget err = %v, want ErrCollisionBudget", err)
	}
}

func TestVerifyAddressRejectsTamperedIdentifier(t *testing.T) {
	ex := configuredCga(t, 8)
	addr := generateCga(t, ex, "eth0", "pub-key-delta", "ext-d")
	original := addr.InterfaceID
	addr.InterfaceID = "0000000000000000"
	if err := ex.VerifyAddress(addr); !errors.Is(err, impl.ErrLeadingZeros) {
		t.Fatalf("tampered address err = %v, want ErrLeadingZeros", err)
	}
	addr.InterfaceID = original
	if err := ex.VerifyAddress(addr); err != nil {
		t.Fatalf("restored address must verify: %v", err)
	}
}

func TestVerifyAdvertisementCachesVerifiedNeighbor(t *testing.T) {
	ex := configuredCga(t, 8)
	addr := generateCga(t, ex, "eth0", "pub-key-epsilon", "ext-e")
	adv := signedAdvertisement(t, ex, addr, 3, "aa:bb:cc:00:01", false, "")
	entry, err := ex.VerifyAdvertisement("eth0", adv)
	if err != nil {
		t.Fatalf("verify advertisement: %v", err)
	}
	if !entry.Verified || entry.LLAddr != "aa:bb:cc:00:01" || entry.Timestamp != 3 {
		t.Fatalf("entry fields not bound to advertisement: %+v", entry)
	}
	cached, ok := ex.Lookup("eth0", addr.AddressString())
	if !ok || cached.LLAddr != "aa:bb:cc:00:01" {
		t.Fatalf("neighbor cache miss after verification: %+v %v", cached, ok)
	}
	if ex.Stats().Verified != 1 {
		t.Fatalf("verified count = %d, want 1", ex.Stats().Verified)
	}
}

func TestVerifyAdvertisementRejectsTamperedSignature(t *testing.T) {
	ex := configuredCga(t, 8)
	addr := generateCga(t, ex, "eth0", "pub-key-zeta", "ext-f")
	adv := signedAdvertisement(t, ex, addr, 2, "aa:bb:cc:00:02", false, "")
	adv.LLAddr = "aa:bb:cc:00:99"
	if _, err := ex.VerifyAdvertisement("eth0", adv); !errors.Is(err, impl.ErrBadSignature) {
		t.Fatalf("tampered advertisement err = %v, want ErrBadSignature", err)
	}
	if _, ok := ex.Lookup("eth0", addr.AddressString()); ok {
		t.Fatal("tampered advertisement must not enter the neighbor cache")
	}
	if ex.Stats().Dropped != 1 {
		t.Fatalf("dropped count = %d, want 1", ex.Stats().Dropped)
	}
}

func TestVerifyAdvertisementRejectsTimestampOutsideWindow(t *testing.T) {
	ex := configuredCga(t, 8)
	addr := generateCga(t, ex, "eth0", "pub-key-eta", "ext-g")
	adv := signedAdvertisement(t, ex, addr, 11, "aa:bb:cc:00:03", false, "")
	if _, err := ex.VerifyAdvertisement("eth0", adv); !errors.Is(err, impl.ErrTimestampWindow) {
		t.Fatalf("future timestamp err = %v, want ErrTimestampWindow", err)
	}
	ex.SetNow(20)
	if _, err := ex.VerifyAdvertisement("eth0", adv); !errors.Is(err, impl.ErrTimestampWindow) {
		t.Fatalf("stale timestamp err = %v, want ErrTimestampWindow", err)
	}
}

func TestVerifyAdvertisementRejectsReplayedTimestamp(t *testing.T) {
	ex := configuredCga(t, 8)
	addr := generateCga(t, ex, "eth0", "pub-key-theta", "ext-h")
	adv := signedAdvertisement(t, ex, addr, 0, "aa:bb:cc:00:04", false, "")
	if _, err := ex.VerifyAdvertisement("eth0", adv); err != nil {
		t.Fatalf("first advertisement: %v", err)
	}
	if _, err := ex.VerifyAdvertisement("eth0", adv); !errors.Is(err, impl.ErrTimestampReplay) {
		t.Fatalf("replayed advertisement err = %v, want ErrTimestampReplay", err)
	}
}

func TestVerifyAdvertisementRejectsUnauthorizedRouter(t *testing.T) {
	ex := configuredCga(t, 8)
	addr := generateCga(t, ex, "eth0", "pub-key-iota", "ext-i")
	adv := signedAdvertisement(t, ex, addr, 1, "aa:bb:cc:00:05", true, "router-proof-1")
	if _, err := ex.VerifyAdvertisement("eth0", adv); !errors.Is(err, impl.ErrRouterUnauthorized) {
		t.Fatalf("unauthorized router err = %v, want ErrRouterUnauthorized", err)
	}
	if err := ex.AuthorizeRouter("eth0", "aa:bb:cc:00:05", "router-proof-1"); err != nil {
		t.Fatalf("authorize router: %v", err)
	}
	entry, err := ex.VerifyAdvertisement("eth0", adv)
	if err != nil {
		t.Fatalf("authorized router advertisement: %v", err)
	}
	if !entry.Router {
		t.Fatal("router flag not recorded on the neighbor entry")
	}
	if ex.Stats().RouterOK != 1 {
		t.Fatalf("router verified count = %d, want 1", ex.Stats().RouterOK)
	}
}

func TestVerifyAdvertisementRejectsUnknownInterface(t *testing.T) {
	ex := configuredCga(t, 8)
	addr := generateCga(t, ex, "eth0", "pub-key-kappa", "ext-j")
	adv := signedAdvertisement(t, ex, addr, 0, "aa:bb:cc:00:06", false, "")
	if _, err := ex.VerifyAdvertisement("eth9", adv); !errors.Is(err, impl.ErrUnknownInterface) {
		t.Fatalf("unknown interface err = %v, want ErrUnknownInterface", err)
	}
	if _, err := ex.GenerateAddress("eth9", "pub-key-kappa", "ext-j"); !errors.Is(err, impl.ErrUnknownInterface) {
		t.Fatalf("unknown interface generation err = %v, want ErrUnknownInterface", err)
	}
}

func TestCacheLimitRejectsNewAddress(t *testing.T) {
	ex := impl.NewCgaSendValidation(impl.CgaConfig{
		MaxCollision:    8192,
		MaxCacheEntries: 1,
		TimestampWindow: 5,
		CacheLifetime:   100,
		MaxUnverified:   16,
	})
	if err := ex.ConfigureInterface("eth0", "2001:db8:1:2", 8); err != nil {
		t.Fatalf("configure: %v", err)
	}
	first := generateCga(t, ex, "eth0", "pub-key-lambda", "ext-k")
	second := generateCga(t, ex, "eth0", "pub-key-mu", "ext-l")
	if _, err := ex.VerifyAdvertisement("eth0", signedAdvertisement(t, ex, first, 0, "aa:00:00:00:01", false, "")); err != nil {
		t.Fatalf("first neighbor: %v", err)
	}
	if _, err := ex.VerifyAdvertisement("eth0", signedAdvertisement(t, ex, second, 0, "aa:00:00:00:02", false, "")); !errors.Is(err, impl.ErrCacheBudget) {
		t.Fatalf("over capacity err = %v, want ErrCacheBudget", err)
	}
	if _, ok := ex.Lookup("eth0", first.AddressString()); !ok {
		t.Fatal("existing neighbor must stay cached when a new one is rejected")
	}
}

func TestExpireRemovesStaleEntries(t *testing.T) {
	ex := configuredCga(t, 8)
	addr := generateCga(t, ex, "eth0", "pub-key-nu", "ext-m")
	if _, err := ex.VerifyAdvertisement("eth0", signedAdvertisement(t, ex, addr, 0, "aa:00:00:00:03", false, "")); err != nil {
		t.Fatalf("verify: %v", err)
	}
	ex.SetNow(101)
	if removed := ex.Expire("eth0"); removed != 1 {
		t.Fatalf("expired entries = %d, want 1", removed)
	}
	if _, ok := ex.Lookup("eth0", addr.AddressString()); ok {
		t.Fatal("stale entry must be removed by expiry")
	}
	if ex.Stats().Expired != 1 {
		t.Fatalf("expired counter = %d, want 1", ex.Stats().Expired)
	}
}

func TestConcurrentVerifySingleWinner(t *testing.T) {
	ex := configuredCga(t, 8)
	addr := generateCga(t, ex, "eth0", "pub-key-xi", "ext-n")
	adv := signedAdvertisement(t, ex, addr, 0, "aa:00:00:00:04", false, "")
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			_, errs[slot] = ex.VerifyAdvertisement("eth0", adv)
		}(i)
	}
	wg.Wait()
	success, replay := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			success++
		case errors.Is(err, impl.ErrTimestampReplay):
			replay++
		}
	}
	if success != 1 || replay != 1 {
		t.Fatalf("success=%d replay=%d, want exactly one cache write", success, replay)
	}
	if ex.Stats().Verified != 1 {
		t.Fatalf("verified count = %d, want 1", ex.Stats().Verified)
	}
}

func TestSnapshotRestoreKeepsWatermarkAndCache(t *testing.T) {
	ex := configuredCga(t, 8)
	addr := generateCga(t, ex, "eth0", "pub-key-omicron", "ext-o")
	adv := signedAdvertisement(t, ex, addr, 4, "aa:00:00:00:05", false, "")
	if _, err := ex.VerifyAdvertisement("eth0", adv); err != nil {
		t.Fatalf("verify: %v", err)
	}
	data, err := ex.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	restored := configuredCga(t, 8)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if _, ok := restored.Lookup("eth0", addr.AddressString()); !ok {
		t.Fatal("restored node lost the verified neighbor entry")
	}
	if _, err := restored.VerifyAdvertisement("eth0", adv); !errors.Is(err, impl.ErrTimestampReplay) {
		t.Fatalf("replayed timestamp after restore err = %v, want ErrTimestampReplay", err)
	}
	if err := restored.Restore([]byte("[]")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot err = %v, want ErrBadSnapshot", err)
	}
	if _, ok := restored.Lookup("eth0", addr.AddressString()); !ok {
		t.Fatal("rejected restore must not disturb the current cache")
	}
}
