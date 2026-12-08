package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-net-04"
)

const (
	kskZone   = "example."
	kskOldTag = uint16(100)
	kskNewTag = uint16(200)
	kskAlgo   = uint8(8)
	kskDigest = uint8(1)
)

func newKskManager() *impl.DnssecKskRollover {
	return impl.NewDnssecKskRollover(impl.KskConfig{
		MaxDNSKEYs:          4,
		DigestAlgorithms:    []uint8{1},
		MaxDigestAlgorithms: 1,
		TTL:                 10,
		MaxDoubleSignTicks:  500,
	})
}

func publishOldKsk(t *testing.T, ex *impl.DnssecKskRollover) {
	t.Helper()
	if err := ex.RegisterKey(kskZone, kskOldTag, kskAlgo, "public-old"); err != nil {
		t.Fatalf("register old key: %v", err)
	}
	if err := ex.AddParentDigest(kskZone, kskOldTag, kskAlgo, kskDigest); err != nil {
		t.Fatalf("publish old digest: %v", err)
	}
}

func beginKskRollover(t *testing.T, ex *impl.DnssecKskRollover) {
	t.Helper()
	if err := ex.RegisterKey(kskZone, kskNewTag, kskAlgo, "public-new"); err != nil {
		t.Fatalf("register new key: %v", err)
	}
	if _, err := ex.BeginRollover(kskZone, kskNewTag, kskAlgo); err != nil {
		t.Fatalf("begin rollover: %v", err)
	}
}

func doubleSignKsk(t *testing.T, ex *impl.DnssecKskRollover) {
	t.Helper()
	ex.SetNow(10)
	if err := ex.DoubleSign(kskZone); err != nil {
		t.Fatalf("double sign: %v", err)
	}
}

func digestSwitchKsk(t *testing.T, ex *impl.DnssecKskRollover) {
	t.Helper()
	publishOldKsk(t, ex)
	beginKskRollover(t, ex)
	doubleSignKsk(t, ex)
	if err := ex.AddParentDigest(kskZone, kskNewTag, kskAlgo, kskDigest); err != nil {
		t.Fatalf("publish new digest: %v", err)
	}
	if err := ex.RemoveParentDigest(kskZone, kskOldTag, kskAlgo, kskDigest); err != nil {
		t.Fatalf("remove old digest: %v", err)
	}
}

func TestRegisterKeyValidatesFields(t *testing.T) {
	ex := newKskManager()
	if err := ex.RegisterKey("", kskOldTag, kskAlgo, "public-old"); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("empty zone err = %v, want ErrInvalidKey", err)
	}
	if err := ex.RegisterKey(kskZone, kskOldTag, kskAlgo, ""); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("empty public key err = %v, want ErrInvalidKey", err)
	}
	if err := ex.RegisterKey(kskZone, kskOldTag, kskAlgo, "public-old"); err != nil {
		t.Fatalf("register old key: %v", err)
	}
	if err := ex.RegisterKey(kskZone, kskNewTag, kskAlgo, "public-new"); err != nil {
		t.Fatalf("register new key: %v", err)
	}
	keys := ex.Keys(kskZone)
	if len(keys) != 2 {
		t.Fatalf("registered keys = %d, want 2", len(keys))
	}
	if keys[0].Tag != kskOldTag || keys[1].Tag != kskNewTag {
		t.Fatalf("keys not ordered by tag: %+v", keys)
	}
	if !ex.ZoneUsable(kskZone) {
		t.Fatal("zone with two distinct keys must be usable")
	}
}

func TestAddParentDigestPublishesActiveKey(t *testing.T) {
	ex := newKskManager()
	publishOldKsk(t, ex)
	digests := ex.ParentDigests(kskZone)
	if len(digests) != 1 {
		t.Fatalf("parent digests = %d, want 1", len(digests))
	}
	if digests[0].Tag != kskOldTag || digests[0].DigestAlgo != kskDigest {
		t.Fatalf("digest not bound to old key: %+v", digests[0])
	}
	if len(digests[0].Value) != 64 {
		t.Fatalf("digest length = %d, want 64 hex chars", len(digests[0].Value))
	}
	computed, err := ex.ZoneDigest(kskZone, kskOldTag, kskAlgo, kskDigest)
	if err != nil {
		t.Fatalf("compute digest: %v", err)
	}
	if computed != digests[0].Value {
		t.Fatalf("published digest %q differs from computed %q", digests[0].Value, computed)
	}
}

func TestAddParentDigestRejectsUnsupportedAlgorithm(t *testing.T) {
	ex := newKskManager()
	if err := ex.RegisterKey(kskZone, kskOldTag, kskAlgo, "public-old"); err != nil {
		t.Fatalf("register old key: %v", err)
	}
	if err := ex.AddParentDigest(kskZone, kskOldTag, kskAlgo, 99); !errors.Is(err, impl.ErrUnsupportedDigest) {
		t.Fatalf("unsupported digest err = %v, want ErrUnsupportedDigest", err)
	}
	if len(ex.ParentDigests(kskZone)) != 0 {
		t.Fatal("unsupported digest must not be published")
	}
}

func TestBeginRolloverRequiresPublishedOldDigest(t *testing.T) {
	ex := newKskManager()
	if err := ex.RegisterKey(kskZone, kskOldTag, kskAlgo, "public-old"); err != nil {
		t.Fatalf("register old key: %v", err)
	}
	if err := ex.RegisterKey(kskZone, kskNewTag, kskAlgo, "public-new"); err != nil {
		t.Fatalf("register new key: %v", err)
	}
	if _, err := ex.BeginRollover(kskZone, kskNewTag, kskAlgo); !errors.Is(err, impl.ErrDigestOrphan) {
		t.Fatalf("begin without parent digest err = %v, want ErrDigestOrphan", err)
	}
	if _, ok := ex.Rollover(kskZone); ok {
		t.Fatal("rollover must not start without a published parent digest")
	}
}

func TestBeginRolloverRequiresRegisteredNewKey(t *testing.T) {
	ex := newKskManager()
	publishOldKsk(t, ex)
	if _, err := ex.BeginRollover(kskZone, kskNewTag, kskAlgo); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("unregistered new key err = %v, want ErrKeyNotFound", err)
	}
}

func TestBeginRolloverPublishesNewKey(t *testing.T) {
	ex := newKskManager()
	publishOldKsk(t, ex)
	ex.SetNow(3)
	if err := ex.RegisterKey(kskZone, kskNewTag, kskAlgo, "public-new"); err != nil {
		t.Fatalf("register new key: %v", err)
	}
	rollover, err := ex.BeginRollover(kskZone, kskNewTag, kskAlgo)
	if err != nil {
		t.Fatalf("begin rollover: %v", err)
	}
	if rollover.Stage != "prepublished" {
		t.Fatalf("stage = %q, want prepublished", rollover.Stage)
	}
	if rollover.OldTag != kskOldTag || rollover.NewTag != kskNewTag {
		t.Fatalf("rollover keys not bound: %+v", rollover)
	}
	if rollover.PrepublishedAt != 3 {
		t.Fatalf("prepublication tick = %d, want 3", rollover.PrepublishedAt)
	}
	if len(ex.Keys(kskZone)) != 2 {
		t.Fatalf("new key not published alongside the old key")
	}
}

func TestDoubleSignTooEarlyFailsClosed(t *testing.T) {
	ex := newKskManager()
	publishOldKsk(t, ex)
	beginKskRollover(t, ex)
	ex.SetNow(9)
	if err := ex.DoubleSign(kskZone); !errors.Is(err, impl.ErrTooEarly) {
		t.Fatalf("early double sign err = %v, want ErrTooEarly", err)
	}
	rollover, _ := ex.Rollover(kskZone)
	if rollover.Stage != "prepublished" {
		t.Fatalf("stage = %q, want prepublished", rollover.Stage)
	}
}

func TestDoubleSignAfterTTL(t *testing.T) {
	ex := newKskManager()
	publishOldKsk(t, ex)
	beginKskRollover(t, ex)
	ex.SetNow(10)
	if err := ex.DoubleSign(kskZone); err != nil {
		t.Fatalf("double sign after ttl: %v", err)
	}
	rollover, _ := ex.Rollover(kskZone)
	if rollover.Stage != "double_signed" {
		t.Fatalf("stage = %q, want double_signed", rollover.Stage)
	}
	if rollover.DoubleSignedAt != 10 {
		t.Fatalf("double signed tick = %d, want 10", rollover.DoubleSignedAt)
	}
}

func TestAddNewDigestBeforeDoubleSignRejected(t *testing.T) {
	ex := newKskManager()
	publishOldKsk(t, ex)
	beginKskRollover(t, ex)
	if err := ex.AddParentDigest(kskZone, kskNewTag, kskAlgo, kskDigest); !errors.Is(err, impl.ErrStateViolation) {
		t.Fatalf("digest before double sign err = %v, want ErrStateViolation", err)
	}
	if len(ex.ParentDigests(kskZone)) != 1 {
		t.Fatalf("parent digests = %d, want the old digest only", len(ex.ParentDigests(kskZone)))
	}
}

func TestDigestSwitchAddsNewBeforeRemovingOld(t *testing.T) {
	ex := newKskManager()
	publishOldKsk(t, ex)
	beginKskRollover(t, ex)
	doubleSignKsk(t, ex)
	if err := ex.AddParentDigest(kskZone, kskNewTag, kskAlgo, kskDigest); err != nil {
		t.Fatalf("publish new digest: %v", err)
	}
	rollover, _ := ex.Rollover(kskZone)
	if rollover.Stage != "parent_added" {
		t.Fatalf("stage = %q, want parent_added", rollover.Stage)
	}
	if len(ex.ParentDigests(kskZone)) != 2 {
		t.Fatalf("parent digests = %d, want both keys", len(ex.ParentDigests(kskZone)))
	}
	if err := ex.RemoveParentDigest(kskZone, kskOldTag, kskAlgo, kskDigest); err != nil {
		t.Fatalf("remove old digest: %v", err)
	}
	rollover, _ = ex.Rollover(kskZone)
	if rollover.Stage != "parent_removed" {
		t.Fatalf("stage = %q, want parent_removed", rollover.Stage)
	}
	digests := ex.ParentDigests(kskZone)
	if len(digests) != 1 || digests[0].Tag != kskNewTag {
		t.Fatalf("remaining digests = %+v, want the new key only", digests)
	}
	if err := ex.RemoveParentDigest(kskZone, kskNewTag, kskAlgo, kskDigest); !errors.Is(err, impl.ErrStateViolation) {
		t.Fatalf("second removal err = %v, want ErrStateViolation", err)
	}
}

func TestRetireOldKeyBeforeCacheExpiryRejected(t *testing.T) {
	ex := newKskManager()
	digestSwitchKsk(t, ex)
	ex.SetNow(15)
	if err := ex.RetireOldKey(kskZone); !errors.Is(err, impl.ErrCacheStillWarm) {
		t.Fatalf("early retirement err = %v, want ErrCacheStillWarm", err)
	}
	if len(ex.Keys(kskZone)) != 2 {
		t.Fatal("old key must stay while the old digest may still be cached")
	}
}

func TestRetireOldKeyAfterCacheExpiry(t *testing.T) {
	ex := newKskManager()
	digestSwitchKsk(t, ex)
	ex.SetNow(20)
	if err := ex.RetireOldKey(kskZone); err != nil {
		t.Fatalf("retire old key: %v", err)
	}
	keys := ex.Keys(kskZone)
	if len(keys) != 1 || keys[0].Tag != kskNewTag {
		t.Fatalf("keys after retirement = %+v, want the new key only", keys)
	}
	rollover, _ := ex.Rollover(kskZone)
	if rollover.Stage != "retired" {
		t.Fatalf("stage = %q, want retired", rollover.Stage)
	}
	if !ex.ZoneUsable(kskZone) {
		t.Fatal("zone must stay usable after a completed rollover")
	}
	if ex.Stats().Retired != 1 {
		t.Fatalf("retired counter = %d, want 1", ex.Stats().Retired)
	}
}

func TestRollbackReturnsToDoubleSign(t *testing.T) {
	ex := newKskManager()
	publishOldKsk(t, ex)
	beginKskRollover(t, ex)
	doubleSignKsk(t, ex)
	if err := ex.AddParentDigest(kskZone, kskNewTag, kskAlgo, kskDigest); err != nil {
		t.Fatalf("publish new digest: %v", err)
	}
	if err := ex.Rollback(kskZone); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	rollover, _ := ex.Rollover(kskZone)
	if rollover.Stage != "double_signed" {
		t.Fatalf("stage after rollback = %q, want double_signed", rollover.Stage)
	}
	digests := ex.ParentDigests(kskZone)
	if len(digests) != 1 || digests[0].Tag != kskOldTag {
		t.Fatalf("digests after rollback = %+v, want the old key only", digests)
	}
	if err := ex.Rollback(kskZone); !errors.Is(err, impl.ErrStateViolation) {
		t.Fatalf("rollback outside digest stages err = %v, want ErrStateViolation", err)
	}

	retired := newKskManager()
	digestSwitchKsk(t, retired)
	retired.SetNow(20)
	if err := retired.RetireOldKey(kskZone); err != nil {
		t.Fatalf("retire: %v", err)
	}
	if err := retired.Rollback(kskZone); !errors.Is(err, impl.ErrStateViolation) {
		t.Fatalf("rollback after retirement err = %v, want ErrStateViolation", err)
	}
}

func TestConcurrentRetireSingleWinner(t *testing.T) {
	ex := newKskManager()
	digestSwitchKsk(t, ex)
	ex.SetNow(20)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			errs[slot] = ex.RetireOldKey(kskZone)
		}(i)
	}
	wg.Wait()
	success, rejected := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			success++
		case errors.Is(err, impl.ErrStateViolation):
			rejected++
		}
	}
	if success != 1 || rejected != 1 {
		t.Fatalf("success=%d rejected=%d, want exactly one retirement", success, rejected)
	}
	if len(ex.Keys(kskZone)) != 1 {
		t.Fatalf("keys after concurrent retirement = %d, want 1", len(ex.Keys(kskZone)))
	}
}

func TestSnapshotRestoreKeepsStageAndDigests(t *testing.T) {
	ex := newKskManager()
	publishOldKsk(t, ex)
	beginKskRollover(t, ex)
	doubleSignKsk(t, ex)
	if err := ex.AddParentDigest(kskZone, kskNewTag, kskAlgo, kskDigest); err != nil {
		t.Fatalf("publish new digest: %v", err)
	}
	data, err := ex.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	restored := newKskManager()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore: %v", err)
	}
	rollover, ok := restored.Rollover(kskZone)
	if !ok || rollover.Stage != "parent_added" {
		t.Fatalf("restored stage = %+v/%v, want parent_added", rollover, ok)
	}
	if len(restored.ParentDigests(kskZone)) != 2 {
		t.Fatalf("restored digests = %d, want 2", len(restored.ParentDigests(kskZone)))
	}
	if err := restored.RemoveParentDigest(kskZone, kskOldTag, kskAlgo, kskDigest); err != nil {
		t.Fatalf("digest removal after restore: %v", err)
	}
	if err := restored.Restore([]byte(`{"version":7}`)); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot err = %v, want ErrBadSnapshot", err)
	}
	still, _ := restored.Rollover(kskZone)
	if still.Stage != "parent_removed" {
		t.Fatalf("stage changed after rejected restore: %q", still.Stage)
	}
}
