package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-safety-net-08"
)

const (
	sctpNow       = int64(1_800_000_000)
	sctpAlgorithm = "hmac-sha256"
)

func newAuthAssoc(t *testing.T, adjust func(*impl.AuthConfig)) *impl.SctpAuthChunks {
	t.Helper()
	cfg := impl.AuthConfig{
		Algorithm:       sctpAlgorithm,
		MaxKeys:         4,
		MaxPacketBlocks: 8,
		MaxUnauthBlocks: 2,
		MaxAuthLength:   128,
		KeyLifetime:     3600,
	}
	if adjust != nil {
		adjust(&cfg)
	}
	assoc := impl.NewSctpAuthChunks(cfg)
	assoc.SetNow(sctpNow)
	return assoc
}

func authBlocks() []impl.Block {
	return []impl.Block{
		{Type: impl.BlockData, Payload: "data-one"},
		{Type: impl.BlockHeartbeat, Payload: "beat"},
		{Type: impl.BlockControl, Payload: "control-one"},
	}
}

func mustAddKey(t *testing.T, assoc *impl.SctpAuthChunks, id uint16, secret string) {
	t.Helper()
	if err := assoc.AddKey(id, secret); err != nil {
		t.Fatalf("AddKey(%d) failed: %v", id, err)
	}
}

func mustBuild(t *testing.T, assoc *impl.SctpAuthChunks, blocks []impl.Block, keyID uint16) impl.Packet {
	t.Helper()
	packet, err := assoc.Build(blocks, keyID)
	if err != nil {
		t.Fatalf("Build(key=%d) failed: %v", keyID, err)
	}
	return packet
}

func TestConfigAndAddKeyValidation(t *testing.T) {
	badConfigs := []impl.AuthConfig{
		{Algorithm: "", MaxKeys: 4, MaxPacketBlocks: 8, MaxUnauthBlocks: 2, MaxAuthLength: 128, KeyLifetime: 3600},
		{Algorithm: "hmac-sha1", MaxKeys: 4, MaxPacketBlocks: 8, MaxUnauthBlocks: 2, MaxAuthLength: 128, KeyLifetime: 3600},
		{Algorithm: sctpAlgorithm, MaxKeys: 0, MaxPacketBlocks: 8, MaxUnauthBlocks: 2, MaxAuthLength: 128, KeyLifetime: 3600},
		{Algorithm: sctpAlgorithm, MaxKeys: 4, MaxPacketBlocks: 0, MaxUnauthBlocks: 2, MaxAuthLength: 128, KeyLifetime: 3600},
		{Algorithm: sctpAlgorithm, MaxKeys: 4, MaxPacketBlocks: 8, MaxUnauthBlocks: 2, MaxAuthLength: 0, KeyLifetime: 3600},
		{Algorithm: sctpAlgorithm, MaxKeys: 4, MaxPacketBlocks: 8, MaxUnauthBlocks: 2, MaxAuthLength: 128, KeyLifetime: 0},
	}
	for _, cfg := range badConfigs {
		assoc := impl.NewSctpAuthChunks(cfg)
		assoc.SetNow(sctpNow)
		if _, err := assoc.Build(authBlocks(), 1); !errors.Is(err, impl.ErrInvalidConfig) {
			t.Fatalf("Build(%+v) error = %v, want ErrInvalidConfig", cfg, err)
		}
	}
	assoc := newAuthAssoc(t, nil)
	if got := assoc.Config(); got.Algorithm != sctpAlgorithm || got.MaxKeys != 4 || got.MaxAuthLength != 128 {
		t.Fatalf("Config = %+v, want the configured limits", got)
	}
	if err := assoc.AddKey(0, "secret"); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("zero key id error = %v, want ErrInvalidKey", err)
	}
	if err := assoc.AddKey(1, ""); !errors.Is(err, impl.ErrInvalidKey) {
		t.Fatalf("blank secret error = %v, want ErrInvalidKey", err)
	}
	mustAddKey(t, assoc, 1, "secret-one")
	if err := assoc.AddKey(1, "secret-again"); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate key error = %v, want ErrKeyExists", err)
	}
	if got := assoc.ActiveKey(); got != 1 {
		t.Fatalf("ActiveKey = %d, want 1", got)
	}
}

func TestAddKeyBudgetAndRetire(t *testing.T) {
	assoc := newAuthAssoc(t, func(cfg *impl.AuthConfig) { cfg.MaxKeys = 2 })
	mustAddKey(t, assoc, 1, "secret-one")
	mustAddKey(t, assoc, 2, "secret-two")
	if err := assoc.AddKey(3, "secret-three"); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("key budget error = %v, want ErrOverBudget", err)
	}
	keys := assoc.Keys()
	if len(keys) != 2 || keys[0].ID != 1 || keys[1].ID != 2 {
		t.Fatalf("Keys = %+v, want ids 1 and 2 in order", keys)
	}
	if err := assoc.RetireKey(9); !errors.Is(err, impl.ErrKeyUnknown) {
		t.Fatalf("unknown retire error = %v, want ErrKeyUnknown", err)
	}
	if err := assoc.RetireKey(1); err != nil {
		t.Fatalf("RetireKey failed: %v", err)
	}
	keys = assoc.Keys()
	if len(keys) != 2 || !keys[0].Retired || keys[1].Retired {
		t.Fatalf("Keys after retire = %+v, want only key 1 retired", keys)
	}
	if got := assoc.Stats().Keys; got != 2 {
		t.Fatalf("Stats.Keys = %d, want 2", got)
	}
}

func TestBuildRequiresActiveKey(t *testing.T) {
	assoc := newAuthAssoc(t, nil)
	if _, err := assoc.Build(authBlocks(), 1); !errors.Is(err, impl.ErrKeyUnknown) {
		t.Fatalf("build without keys error = %v, want ErrKeyUnknown", err)
	}
	mustAddKey(t, assoc, 1, "secret-one")
	if _, err := assoc.Build(authBlocks(), 1); err != nil {
		t.Fatalf("Build with the first key failed: %v", err)
	}
	if err := assoc.RetireKey(1); err != nil {
		t.Fatalf("RetireKey failed: %v", err)
	}
	if _, err := assoc.Build(authBlocks(), 1); !errors.Is(err, impl.ErrKeyNotActive) {
		t.Fatalf("retired key build error = %v, want ErrKeyNotActive", err)
	}
	mustAddKey(t, assoc, 2, "secret-two")
	if got := assoc.ActiveKey(); got != 2 {
		t.Fatalf("ActiveKey after replacement = %d, want 2", got)
	}
	if _, err := assoc.Build(authBlocks(), 1); !errors.Is(err, impl.ErrKeyNotActive) {
		t.Fatalf("retired build error = %v, want ErrKeyNotActive", err)
	}
	if _, err := assoc.Build(authBlocks(), 2); err != nil {
		t.Fatalf("Build with the new active key failed: %v", err)
	}
	expiring := newAuthAssoc(t, func(cfg *impl.AuthConfig) { cfg.KeyLifetime = 10 })
	mustAddKey(t, expiring, 1, "secret-one")
	expiring.SetNow(sctpNow + 10)
	if _, err := expiring.Build(authBlocks(), 1); !errors.Is(err, impl.ErrKeyExpired) {
		t.Fatalf("expired key build error = %v, want ErrKeyExpired", err)
	}
}

func TestBuildPlacesAuthChunkAndCoverage(t *testing.T) {
	assoc := newAuthAssoc(t, nil)
	mustAddKey(t, assoc, 1, "secret-one")
	blocks := authBlocks()
	packet := mustBuild(t, assoc, blocks, 1)
	if packet.Auth == nil {
		t.Fatalf("packet has no auth chunk")
	}
	if packet.Auth.KeyID != 1 || packet.Auth.Algorithm != sctpAlgorithm {
		t.Fatalf("auth chunk = %+v, want key 1 with the negotiated algorithm", packet.Auth)
	}
	if packet.Auth.StartIndex != 0 {
		t.Fatalf("StartIndex = %d, want 0", packet.Auth.StartIndex)
	}
	if packet.Auth.Coverage != 5 {
		t.Fatalf("Coverage = %d, want 5 (data and control covered, heartbeat excluded)", packet.Auth.Coverage)
	}
	if len(packet.Blocks) != len(blocks) {
		t.Fatalf("blocks = %d, want %d", len(packet.Blocks), len(blocks))
	}
	for i := range blocks {
		if packet.Blocks[i] != blocks[i] {
			t.Fatalf("block %d = %+v, want %+v", i, packet.Blocks[i], blocks[i])
		}
	}
	if got := assoc.Stats().PacketsSigned; got != 1 {
		t.Fatalf("PacketsSigned = %d, want 1", got)
	}
	if got := assoc.ActiveKey(); got != 1 {
		t.Fatalf("ActiveKey = %d, want 1", got)
	}
}

func TestBuildEnforcesPacketBudgets(t *testing.T) {
	small := newAuthAssoc(t, func(cfg *impl.AuthConfig) { cfg.MaxPacketBlocks = 3 })
	mustAddKey(t, small, 1, "secret-one")
	if _, err := small.Build([]impl.Block{
		{Type: impl.BlockData, Payload: "a"},
		{Type: impl.BlockData, Payload: "b"},
		{Type: impl.BlockData, Payload: "c"},
		{Type: impl.BlockData, Payload: "d"},
	}, 1); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("packet budget error = %v, want ErrOverBudget", err)
	}
	few := newAuthAssoc(t, func(cfg *impl.AuthConfig) { cfg.MaxUnauthBlocks = 1 })
	mustAddKey(t, few, 1, "secret-one")
	if _, err := few.Build([]impl.Block{
		{Type: impl.BlockData, Payload: "a"},
		{Type: impl.BlockHeartbeat, Payload: "b"},
		{Type: impl.BlockHeartbeat, Payload: "c"},
	}, 1); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("unauthenticated budget error = %v, want ErrOverBudget", err)
	}
	short := newAuthAssoc(t, func(cfg *impl.AuthConfig) { cfg.MaxAuthLength = 8 })
	mustAddKey(t, short, 1, "secret-one")
	if _, err := short.Build(authBlocks(), 1); !errors.Is(err, impl.ErrOverBudget) {
		t.Fatalf("auth length budget error = %v, want ErrOverBudget", err)
	}
	if _, err := short.Build(nil, 1); !errors.Is(err, impl.ErrInvalidPacket) {
		t.Fatalf("empty packet error = %v, want ErrInvalidPacket", err)
	}
	if _, err := short.Build([]impl.Block{{Type: impl.BlockHeartbeat, Payload: "only"}}, 1); !errors.Is(err, impl.ErrInvalidPacket) {
		t.Fatalf("all-heartbeat packet error = %v, want ErrInvalidPacket", err)
	}
}

func TestVerifyAcceptsBuiltPacket(t *testing.T) {
	assoc := newAuthAssoc(t, nil)
	mustAddKey(t, assoc, 1, "secret-one")
	packet := mustBuild(t, assoc, authBlocks(), 1)
	result, err := assoc.Verify(packet)
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}
	if result.Delivered != 3 || result.Covered != 2 {
		t.Fatalf("result = %+v, want three blocks with two covered", result)
	}
	if result.KeyID != 1 || result.Generation != 1 {
		t.Fatalf("result = %+v, want key 1 at generation 1", result)
	}
	stats := assoc.Stats()
	if stats.PacketsVerified != 1 || stats.PacketsDropped != 0 || stats.PacketsSigned != 1 {
		t.Fatalf("stats = %+v, want one signed and one verified packet", stats)
	}
}

func TestVerifyRejectsMissingAuth(t *testing.T) {
	assoc := newAuthAssoc(t, nil)
	mustAddKey(t, assoc, 1, "secret-one")
	packet := mustBuild(t, assoc, authBlocks(), 1)
	packet.Auth = nil
	result, err := assoc.Verify(packet)
	if !errors.Is(err, impl.ErrAuthMissing) {
		t.Fatalf("missing auth error = %v, want ErrAuthMissing", err)
	}
	if result.Delivered != 0 {
		t.Fatalf("delivered = %d, want 0", result.Delivered)
	}
	stats := assoc.Stats()
	if stats.PacketsDropped != 1 || stats.PacketsVerified != 0 {
		t.Fatalf("stats = %+v, want one dropped packet", stats)
	}
}

func TestVerifyRejectsUnknownKey(t *testing.T) {
	assoc := newAuthAssoc(t, nil)
	mustAddKey(t, assoc, 1, "secret-one")
	packet := mustBuild(t, assoc, authBlocks(), 1)
	packet.Auth.KeyID = 99
	result, err := assoc.Verify(packet)
	if !errors.Is(err, impl.ErrKeyUnknown) {
		t.Fatalf("unknown key error = %v, want ErrKeyUnknown", err)
	}
	if result.Delivered != 0 {
		t.Fatalf("delivered = %d, want 0", result.Delivered)
	}
	if got := assoc.Stats().PacketsDropped; got != 1 {
		t.Fatalf("PacketsDropped = %d, want 1", got)
	}
}

func TestVerifyRejectsAlgorithmMismatch(t *testing.T) {
	assoc := newAuthAssoc(t, nil)
	mustAddKey(t, assoc, 1, "secret-one")
	packet := mustBuild(t, assoc, authBlocks(), 1)
	packet.Auth.Algorithm = "hmac-sha1"
	if _, err := assoc.Verify(packet); !errors.Is(err, impl.ErrAlgorithmMismatch) {
		t.Fatalf("algorithm error = %v, want ErrAlgorithmMismatch", err)
	}
	if got := assoc.Stats().PacketsDropped; got != 1 {
		t.Fatalf("PacketsDropped = %d, want 1", got)
	}
}

func TestVerifyRejectsCoverageMismatch(t *testing.T) {
	assoc := newAuthAssoc(t, nil)
	mustAddKey(t, assoc, 1, "secret-one")
	packet := mustBuild(t, assoc, authBlocks(), 1)
	extra := packet
	extraCoverage := *packet.Auth
	extraCoverage.Coverage = 7
	extra.Auth = &extraCoverage
	if _, err := assoc.Verify(extra); !errors.Is(err, impl.ErrCoverageMismatch) {
		t.Fatalf("coverage error = %v, want ErrCoverageMismatch", err)
	}
	shifted := packet
	shiftedAuth := *packet.Auth
	shiftedAuth.StartIndex = 1
	shifted.Auth = &shiftedAuth
	if _, err := assoc.Verify(shifted); !errors.Is(err, impl.ErrCoverageMismatch) {
		t.Fatalf("start index error = %v, want ErrCoverageMismatch", err)
	}
	if got := assoc.Stats().PacketsDropped; got != 2 {
		t.Fatalf("PacketsDropped = %d, want 2", got)
	}
}

func TestVerifyRejectsTamperedPayload(t *testing.T) {
	assoc := newAuthAssoc(t, nil)
	mustAddKey(t, assoc, 1, "secret-one")
	packet := mustBuild(t, assoc, authBlocks(), 1)
	packet.Blocks[0].Payload = "tampered"
	if _, err := assoc.Verify(packet); !errors.Is(err, impl.ErrAuthFailed) {
		t.Fatalf("tampered payload error = %v, want ErrAuthFailed", err)
	}
	if got := assoc.Stats().PacketsDropped; got != 1 {
		t.Fatalf("PacketsDropped = %d, want 1", got)
	}
}

func TestRetransmitRebuildsAuthChunk(t *testing.T) {
	assoc := newAuthAssoc(t, nil)
	mustAddKey(t, assoc, 1, "secret-one")
	packet := mustBuild(t, assoc, authBlocks(), 1)
	mustAddKey(t, assoc, 2, "secret-two")
	if err := assoc.RotateKey(2); err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	resent, err := assoc.Retransmit(packet, 1)
	if err != nil {
		t.Fatalf("Retransmit failed: %v", err)
	}
	if resent.Auth == nil || resent.Auth.KeyID != 2 {
		t.Fatalf("retransmitted auth = %+v, want key 2", resent.Auth)
	}
	if resent.Auth.HMAC == packet.Auth.HMAC {
		t.Fatalf("retransmitted packet reused the old auth chunk")
	}
	if len(resent.Blocks) != len(packet.Blocks) || resent.Blocks[0] != packet.Blocks[0] {
		t.Fatalf("retransmit changed the block sequence")
	}
	if _, err := assoc.Verify(resent); err != nil {
		t.Fatalf("Verify(resent) failed: %v", err)
	}
	if got := assoc.Stats().Retransmits; got != 1 {
		t.Fatalf("Retransmits = %d, want 1", got)
	}
	if _, err := assoc.Retransmit(packet, -1); !errors.Is(err, impl.ErrInvalidPacket) {
		t.Fatalf("negative index error = %v, want ErrInvalidPacket", err)
	}
	if _, err := assoc.Retransmit(packet, len(packet.Blocks)); !errors.Is(err, impl.ErrInvalidPacket) {
		t.Fatalf("out of range index error = %v, want ErrInvalidPacket", err)
	}
}

func TestRotateKeepsOldKeyVerifyOnly(t *testing.T) {
	assoc := newAuthAssoc(t, nil)
	mustAddKey(t, assoc, 1, "secret-one")
	mustAddKey(t, assoc, 2, "secret-two")
	packet := mustBuild(t, assoc, authBlocks(), 1)
	if err := assoc.RotateKey(2); err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	if got := assoc.ActiveKey(); got != 2 {
		t.Fatalf("ActiveKey = %d, want 2", got)
	}
	if _, err := assoc.Build(authBlocks(), 1); !errors.Is(err, impl.ErrKeyNotActive) {
		t.Fatalf("old key build error = %v, want ErrKeyNotActive", err)
	}
	if _, err := assoc.Verify(packet); err != nil {
		t.Fatalf("old key verification failed: %v", err)
	}
	if _, err := assoc.Build(authBlocks(), 2); err != nil {
		t.Fatalf("new key build failed: %v", err)
	}
	if err := assoc.RotateKey(99); !errors.Is(err, impl.ErrKeyUnknown) {
		t.Fatalf("unknown rotate error = %v, want ErrKeyUnknown", err)
	}
	if err := assoc.RotateKey(2); err != nil {
		t.Fatalf("idempotent rotate failed: %v", err)
	}
	if got := assoc.Stats().Keys; got != 2 {
		t.Fatalf("Keys = %d, want 2", got)
	}
}

func TestFlushWindowRetiresOldKey(t *testing.T) {
	assoc := newAuthAssoc(t, nil)
	mustAddKey(t, assoc, 1, "secret-one")
	mustAddKey(t, assoc, 2, "secret-two")
	packet := mustBuild(t, assoc, authBlocks(), 1)
	if err := assoc.RotateKey(2); err != nil {
		t.Fatalf("RotateKey failed: %v", err)
	}
	removed, err := assoc.FlushWindow()
	if err != nil {
		t.Fatalf("FlushWindow failed: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	keys := assoc.Keys()
	if len(keys) != 1 || keys[0].ID != 2 || keys[0].Retired {
		t.Fatalf("Keys after flush = %+v, want only the active key 2", keys)
	}
	if _, err := assoc.Verify(packet); !errors.Is(err, impl.ErrKeyUnknown) {
		t.Fatalf("old packet verification error = %v, want ErrKeyUnknown", err)
	}
	if got, err := assoc.FlushWindow(); err != nil || got != 0 {
		t.Fatalf("second flush = (%d, %v), want (0, nil)", got, err)
	}
	if got := assoc.Stats().Keys; got != 1 {
		t.Fatalf("Stats.Keys = %d, want 1", got)
	}
}

func TestConcurrentVerifyAndSnapshotRestore(t *testing.T) {
	assoc := newAuthAssoc(t, nil)
	mustAddKey(t, assoc, 1, "secret-one")
	packet := mustBuild(t, assoc, authBlocks(), 1)
	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := assoc.Verify(packet)
			if err != nil {
				errs <- err
				return
			}
			if result.Delivered != 3 || result.Covered != 2 {
				errs <- errors.New("unexpected verify result")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent verify error: %v", err)
	}
	if got := assoc.Stats().PacketsVerified; got != workers {
		t.Fatalf("PacketsVerified = %d, want %d", got, workers)
	}
	data, err := assoc.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewSctpAuthChunks(impl.AuthConfig{})
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restored.Config() != assoc.Config() {
		t.Fatalf("restored Config = %+v, want %+v", restored.Config(), assoc.Config())
	}
	if got := restored.ActiveKey(); got != 0 {
		t.Fatalf("restored ActiveKey = %d, want 0 after restart", got)
	}
	keys := restored.Keys()
	if len(keys) != 1 || !keys[0].Retired {
		t.Fatalf("restored Keys = %+v, want the key verify-only", keys)
	}
	if _, err := restored.Build(authBlocks(), 1); !errors.Is(err, impl.ErrKeyNotActive) {
		t.Fatalf("restored build error = %v, want ErrKeyNotActive", err)
	}
	if _, err := restored.Verify(packet); err != nil {
		t.Fatalf("restored verify failed: %v", err)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil restore error = %v, want ErrBadSnapshot", err)
	}
	if _, err := restored.Verify(packet); err != nil {
		t.Fatalf("state after rejected restore is broken: %v", err)
	}
	if got := restored.Stats().Keys; got != 1 {
		t.Fatalf("restored Stats.Keys = %d, want 1", got)
	}
}
