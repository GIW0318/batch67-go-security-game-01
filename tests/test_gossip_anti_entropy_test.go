package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-infra-gossip-anti-entropy"
)

func testGossipConfig() impl.GossipConfig {
	return impl.GossipConfig{MaxPeers: 4, MaxKeys: 4, MaxTombstones: 2}
}

func mustRegisterPeer(t *testing.T, a *impl.AntiEntropy, id string) impl.Peer {
	t.Helper()
	peer, err := a.RegisterPeer(id)
	if err != nil {
		t.Fatalf("RegisterPeer(%q) failed: %v", id, err)
	}
	return peer
}

func mustSetKey(t *testing.T, a *impl.AntiEntropy, key string, version int, value string) impl.MergeResult {
	t.Helper()
	result, err := a.Set(key, version, value)
	if err != nil {
		t.Fatalf("Set(%q, %d) failed: %v", key, version, err)
	}
	return result
}

func TestNewExchangeStartsEmpty(t *testing.T) {
	a := impl.NewAntiEntropy(testGossipConfig())
	peer := mustRegisterPeer(t, a, "peer-1")
	if peer.ID != "peer-1" || peer.Known != 0 {
		t.Fatalf("peer = %+v, want a fresh peer", peer)
	}
	if stats := a.Stats(); stats.Peers != 1 || stats.Keys != 0 {
		t.Fatalf("stats = %+v, want one peer and no keys", stats)
	}
}

func TestConfigureReplacesGossipLimits(t *testing.T) {
	a := impl.NewAntiEntropy(testGossipConfig())
	cfg := impl.GossipConfig{MaxPeers: 8, MaxKeys: 16, MaxTombstones: 4}
	if err := a.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := a.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	mustSetKey(t, a, "cfg", 1, "value")
}

func TestConfigureRejectsInvalidLimits(t *testing.T) {
	a := impl.NewAntiEntropy(testGossipConfig())
	cases := []impl.GossipConfig{
		{MaxPeers: 0, MaxKeys: 4, MaxTombstones: 1},
		{MaxPeers: 2, MaxKeys: 0, MaxTombstones: 1},
		{MaxPeers: 2, MaxKeys: 4, MaxTombstones: -1},
	}
	for i, cfg := range cases {
		if err := a.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d error = %v, want ErrInvalidArgument", i, err)
		}
	}
}

func TestSetStoresFirstVersion(t *testing.T) {
	a := impl.NewAntiEntropy(testGossipConfig())
	result := mustSetKey(t, a, "alpha", 1, "one")
	if result.Key != "alpha" || result.Version != 1 || !result.Applied || result.Stale {
		t.Fatalf("result = %+v, want the first version applied", result)
	}
	state, ok := a.Key("alpha")
	if !ok || state.Version != 1 || state.Value != "one" || state.State != impl.KeyActive {
		t.Fatalf("key = %+v/%v, want the active first version", state, ok)
	}
	if got := a.Version("alpha"); got != 1 {
		t.Fatalf("Version = %d, want 1", got)
	}
}

func TestSetAppliesNewerVersion(t *testing.T) {
	a := impl.NewAntiEntropy(testGossipConfig())
	mustSetKey(t, a, "beta", 1, "one")
	result := mustSetKey(t, a, "beta", 2, "two")
	if result.Version != 2 || !result.Applied {
		t.Fatalf("result = %+v, want version 2 applied", result)
	}
	state, _ := a.Key("beta")
	if state.Value != "two" || state.Version != 2 {
		t.Fatalf("key = %+v, want the newer value", state)
	}
}

func TestSetRejectsStaleVersion(t *testing.T) {
	a := impl.NewAntiEntropy(testGossipConfig())
	mustSetKey(t, a, "gamma", 2, "two")
	if _, err := a.Set("gamma", 1, "old"); !errors.Is(err, impl.ErrStaleVersion) {
		t.Fatalf("stale set error = %v, want ErrStaleVersion", err)
	}
	state, _ := a.Key("gamma")
	if state.Value != "two" || state.Version != 2 {
		t.Fatalf("key = %+v, want the newer value retained", state)
	}
}

func TestDeleteWritesTombstone(t *testing.T) {
	a := impl.NewAntiEntropy(testGossipConfig())
	mustSetKey(t, a, "delta", 1, "value")
	result, err := a.Delete("delta", 2)
	if err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if result.Version != 2 || !result.Applied {
		t.Fatalf("result = %+v, want tombstone version 2", result)
	}
	state, ok := a.Key("delta")
	if !ok || state.State != impl.KeyTombstone || state.Version != 2 {
		t.Fatalf("key = %+v/%v, want the tombstone", state, ok)
	}
	if got := a.Tombstones(); got != 1 {
		t.Fatalf("Tombstones = %d, want 1", got)
	}
}

func TestDeleteRejectsStaleAndDuplicate(t *testing.T) {
	a := impl.NewAntiEntropy(testGossipConfig())
	mustSetKey(t, a, "epsilon", 2, "value")
	if _, err := a.Delete("epsilon", 1); !errors.Is(err, impl.ErrStaleVersion) {
		t.Fatalf("stale delete error = %v, want ErrStaleVersion", err)
	}
	if _, err := a.Delete("epsilon", 2); err != nil {
		t.Fatalf("first delete failed: %v", err)
	}
	if _, err := a.Delete("epsilon", 3); !errors.Is(err, impl.ErrAlreadyDeleted) {
		t.Fatalf("second delete error = %v, want ErrAlreadyDeleted", err)
	}
}

func TestMergeResurrectsTombstoneAndAckRegresses(t *testing.T) {
	a := impl.NewAntiEntropy(testGossipConfig())
	mustRegisterPeer(t, a, "peer-2")
	mustSetKey(t, a, "zeta", 1, "value")
	if _, err := a.Delete("zeta", 2); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	result, err := a.Merge("peer-2", "zeta", 3, "fresh")
	if err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	if !result.Applied || result.Version != 3 {
		t.Fatalf("result = %+v, want the newer version applied", result)
	}
	state, _ := a.Key("zeta")
	if state.State != impl.KeyActive || state.Value != "fresh" {
		t.Fatalf("key = %+v, want the resurrected value", state)
	}
	if err := a.AckDigest("peer-2", "zeta", 3); err != nil {
		t.Fatalf("AckDigest failed: %v", err)
	}
	if err := a.AckDigest("peer-2", "zeta", 2); !errors.Is(err, impl.ErrDigestRegression) {
		t.Fatalf("regressing ack error = %v, want ErrDigestRegression", err)
	}
}

func TestPeerRegistrationRejectsDuplicatesAndUnknowns(t *testing.T) {
	a := impl.NewAntiEntropy(testGossipConfig())
	mustRegisterPeer(t, a, "peer-3")
	if _, err := a.RegisterPeer("peer-3"); !errors.Is(err, impl.ErrPeerExists) {
		t.Fatalf("duplicate peer error = %v, want ErrPeerExists", err)
	}
	if _, err := a.Merge("missing", "key", 1, "value"); !errors.Is(err, impl.ErrPeerNotFound) {
		t.Fatalf("unknown merge error = %v, want ErrPeerNotFound", err)
	}
	if _, err := a.Digest("missing", 4); !errors.Is(err, impl.ErrPeerNotFound) {
		t.Fatalf("unknown digest error = %v, want ErrPeerNotFound", err)
	}
}

func TestDigestTracksAcknowledgedVersions(t *testing.T) {
	a := impl.NewAntiEntropy(testGossipConfig())
	mustRegisterPeer(t, a, "peer-4")
	mustSetKey(t, a, "k1", 1, "one")
	mustSetKey(t, a, "k2", 2, "two")
	digest, err := a.Digest("peer-4", 10)
	if err != nil {
		t.Fatalf("Digest failed: %v", err)
	}
	if len(digest) != 2 {
		t.Fatalf("digest = %+v, want both keys", digest)
	}
	if err := a.AckDigest("peer-4", "k1", 1); err != nil {
		t.Fatalf("AckDigest failed: %v", err)
	}
	digest, err = a.Digest("peer-4", 10)
	if err != nil {
		t.Fatalf("Digest failed: %v", err)
	}
	if len(digest) != 1 || digest[0].Key != "k2" {
		t.Fatalf("digest = %+v, want only k2", digest)
	}
	if _, err := a.Digest("peer-4", 0); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero limit error = %v, want ErrInvalidArgument", err)
	}
}

func TestKeyCapEnforced(t *testing.T) {
	cfg := testGossipConfig()
	cfg.MaxKeys = 2
	a := impl.NewAntiEntropy(cfg)
	mustSetKey(t, a, "k1", 1, "one")
	mustSetKey(t, a, "k2", 1, "two")
	if _, err := a.Set("k3", 1, "three"); !errors.Is(err, impl.ErrKeyCap) {
		t.Fatalf("key cap error = %v, want ErrKeyCap", err)
	}
	if got := len(a.Keys()); got != 2 {
		t.Fatalf("Keys = %d, want 2", got)
	}
}

func TestTombstoneCapEnforced(t *testing.T) {
	cfg := testGossipConfig()
	cfg.MaxTombstones = 1
	a := impl.NewAntiEntropy(cfg)
	mustSetKey(t, a, "k1", 1, "one")
	mustSetKey(t, a, "k2", 1, "two")
	if _, err := a.Delete("k1", 2); err != nil {
		t.Fatalf("first delete failed: %v", err)
	}
	if _, err := a.Delete("k2", 2); !errors.Is(err, impl.ErrTombstoneCap) {
		t.Fatalf("tombstone cap error = %v, want ErrTombstoneCap", err)
	}
	if got := a.Tombstones(); got != 1 {
		t.Fatalf("Tombstones = %d, want 1", got)
	}
}

func TestSnapshotRestoresKeysAndDigests(t *testing.T) {
	a := impl.NewAntiEntropy(testGossipConfig())
	mustRegisterPeer(t, a, "peer-5")
	mustSetKey(t, a, "s1", 2, "two")
	mustSetKey(t, a, "s2", 1, "gone")
	if _, err := a.Delete("s2", 2); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if err := a.AckDigest("peer-5", "s1", 2); err != nil {
		t.Fatalf("AckDigest failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewAntiEntropy(testGossipConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	state, ok := restored.Key("s1")
	if !ok || state.Version != 2 || state.Value != "two" {
		t.Fatalf("restored key = %+v/%v, want s1 version 2", state, ok)
	}
	tomb, ok := restored.Key("s2")
	if !ok || tomb.State != impl.KeyTombstone || tomb.Version != 2 {
		t.Fatalf("restored key = %+v/%v, want the tombstone", tomb, ok)
	}
	digest, err := restored.Digest("peer-5", 10)
	if err != nil {
		t.Fatalf("Digest failed: %v", err)
	}
	if len(digest) != 1 || digest[0].Key != "s2" {
		t.Fatalf("digest = %+v, want only the unacknowledged tombstone", digest)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentSetsOnDifferentKeys(t *testing.T) {
	cfg := testGossipConfig()
	cfg.MaxKeys = 16
	a := impl.NewAntiEntropy(cfg)
	const workers = 8
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = a.Set(fmt.Sprintf("key-%02d", i), 1, fmt.Sprintf("value-%d", i))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("set %d failed: %v", i, err)
		}
	}
	if got := len(a.Keys()); got != workers {
		t.Fatalf("Keys = %d, want %d", got, workers)
	}
	if stats := a.Stats(); stats.Applied != workers {
		t.Fatalf("stats = %+v, want %d applied versions", stats, workers)
	}
}
