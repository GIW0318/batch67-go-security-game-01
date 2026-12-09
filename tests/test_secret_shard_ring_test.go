package task

import (
	"bytes"
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-secret-shard-ring"
)

func ringTestConfig() impl.Config {
	return impl.Config{
		ShardCount:          5,
		Threshold:           3,
		RetainedGenerations: 4,
	}
}

func mustIssue(t *testing.T, r *impl.SecretShardRing, index int) impl.Shard {
	t.Helper()
	shard, err := r.IssueShard(index)
	if err != nil {
		t.Fatalf("IssueShard(%d) failed: %v", index, err)
	}
	return shard
}

func mustCombine(t *testing.T, r *impl.SecretShardRing, shards []impl.Shard) []byte {
	t.Helper()
	secret, err := r.Combine(shards)
	if err != nil {
		t.Fatalf("Combine(%d shards) failed: %v", len(shards), err)
	}
	return secret
}

func mustRotate(t *testing.T, r *impl.SecretShardRing) uint64 {
	t.Helper()
	generation, err := r.Rotate()
	if err != nil {
		t.Fatalf("Rotate() failed: %v", err)
	}
	return generation
}

func mustSnapshotRing(t *testing.T, r *impl.SecretShardRing) []byte {
	t.Helper()
	snapshot, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot() failed: %v", err)
	}
	return snapshot
}

func TestIssueShardBindsIndexGenerationAndMaterial(t *testing.T) {
	r := impl.NewSecretShardRing(ringTestConfig())

	first := mustIssue(t, r, 0)
	second := mustIssue(t, r, 1)
	if first.ID == "" || second.ID == "" || first.ID == second.ID {
		t.Fatalf("shard IDs = %q and %q, want two distinct non-empty identifiers", first.ID, second.ID)
	}
	if first.Index != 0 || second.Index != 1 {
		t.Fatalf("shard indices = %d and %d, want 0 and 1", first.Index, second.Index)
	}
	if first.Generation != 1 || second.Generation != 1 {
		t.Fatalf("shard generations = %d and %d, want 1", first.Generation, second.Generation)
	}
	if len(first.Fragment) != 32 || len(second.Fragment) != 32 {
		t.Fatalf("fragment sizes = %d and %d, want 32", len(first.Fragment), len(second.Fragment))
	}
	if r.Threshold() != 3 {
		t.Fatalf("Threshold() = %d, want 3", r.Threshold())
	}

	info, ok := r.ShardInfo(1)
	if !ok || info.Index != 1 || info.Generation != 1 || info.MaterialBytes != 32 {
		t.Fatalf("ShardInfo(1) = %+v/%v, want index 1 at generation 1 with 32 material bytes", info, ok)
	}
	if _, err := r.IssueShard(5); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("IssueShard(5) error = %v, want ErrInvalidArgument", err)
	}
	if _, err := r.IssueShard(-1); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("IssueShard(-1) error = %v, want ErrInvalidArgument", err)
	}
	if stats := r.Stats(); stats.Issues != 2 || stats.IssueRejected != 2 {
		t.Fatalf("stats = %+v, want two issues and two rejections", stats)
	}
}

func TestCombineWithThresholdSharesReturnsSecret(t *testing.T) {
	r := impl.NewSecretShardRing(ringTestConfig())

	shard0 := mustIssue(t, r, 0)
	shard2 := mustIssue(t, r, 2)
	shard4 := mustIssue(t, r, 4)
	first := mustCombine(t, r, []impl.Shard{shard0, shard2, shard4})
	if len(first) != 32 {
		t.Fatalf("combined secret length = %d, want 32", len(first))
	}

	shard1 := mustIssue(t, r, 1)
	second := mustCombine(t, r, []impl.Shard{shard0, shard1, shard2})
	if !bytes.Equal(first, second) {
		t.Fatalf("combining a different threshold set produced a different secret: %x vs %x", first, second)
	}
	reversed := mustCombine(t, r, []impl.Shard{shard4, shard2, shard0})
	if !bytes.Equal(first, reversed) {
		t.Fatalf("shard order changed the combined secret: %x vs %x", first, reversed)
	}
	if stats := r.Stats(); stats.Combines != 3 || stats.CombineRejected != 0 {
		t.Fatalf("stats = %+v, want three successful combines", stats)
	}
}

func TestCombineRejectsBelowThreshold(t *testing.T) {
	r := impl.NewSecretShardRing(ringTestConfig())
	shard0 := mustIssue(t, r, 0)
	shard1 := mustIssue(t, r, 1)

	if _, err := r.Combine([]impl.Shard{shard0}); !errors.Is(err, impl.ErrThreshold) {
		t.Fatalf("Combine with one shard error = %v, want ErrThreshold", err)
	}
	if _, err := r.Combine([]impl.Shard{shard0, shard1}); !errors.Is(err, impl.ErrThreshold) {
		t.Fatalf("Combine with two shards error = %v, want ErrThreshold", err)
	}
	if _, err := r.Combine(nil); !errors.Is(err, impl.ErrThreshold) {
		t.Fatalf("Combine with no shards error = %v, want ErrThreshold", err)
	}
	if stats := r.Stats(); stats.CombineRejected != 3 || stats.Combines != 0 {
		t.Fatalf("stats = %+v, want three rejected combines", stats)
	}

	shard2 := mustIssue(t, r, 2)
	if secret := mustCombine(t, r, []impl.Shard{shard0, shard1, shard2}); len(secret) != 32 {
		t.Fatalf("combined secret length = %d, want 32", len(secret))
	}
}

func TestCombineRejectsDuplicateShards(t *testing.T) {
	r := impl.NewSecretShardRing(ringTestConfig())
	shard0 := mustIssue(t, r, 0)
	shard1 := mustIssue(t, r, 1)
	shard2 := mustIssue(t, r, 2)

	if _, err := r.Combine([]impl.Shard{shard0, shard0, shard1}); !errors.Is(err, impl.ErrDuplicateShard) {
		t.Fatalf("Combine with a repeated shard error = %v, want ErrDuplicateShard", err)
	}
	if stats := r.Stats(); stats.CombineRejected != 1 {
		t.Fatalf("stats = %+v, want one rejected combine", stats)
	}
	if secret := mustCombine(t, r, []impl.Shard{shard0, shard1, shard2}); len(secret) != 32 {
		t.Fatalf("combined secret length = %d, want 32", len(secret))
	}
}

func TestCombineRejectsTamperedFragment(t *testing.T) {
	r := impl.NewSecretShardRing(ringTestConfig())
	shard0 := mustIssue(t, r, 0)
	shard1 := mustIssue(t, r, 1)
	shard2 := mustIssue(t, r, 2)

	tampered := shard0
	tampered.Fragment = append([]byte(nil), shard0.Fragment...)
	tampered.Fragment[0] ^= 0x4d
	if _, err := r.Combine([]impl.Shard{tampered, shard1, shard2}); !errors.Is(err, impl.ErrBadShard) {
		t.Fatalf("Combine with a modified fragment error = %v, want ErrBadShard", err)
	}
	if err := r.Verify(tampered); !errors.Is(err, impl.ErrBadShard) {
		t.Fatalf("Verify of a modified fragment = %v, want ErrBadShard", err)
	}
	if secret := mustCombine(t, r, []impl.Shard{shard0, shard1, shard2}); len(secret) != 32 {
		t.Fatalf("valid shards no longer combine after a rejected fragment, secret length = %d", len(secret))
	}
}

func TestRotateAdvancesGenerationAndChangesSecret(t *testing.T) {
	r := impl.NewSecretShardRing(ringTestConfig())
	oldShards := []impl.Shard{mustIssue(t, r, 0), mustIssue(t, r, 1), mustIssue(t, r, 2)}
	oldSecret := mustCombine(t, r, oldShards)

	if generation := mustRotate(t, r); generation != 2 {
		t.Fatalf("Rotate() = %d, want 2", generation)
	}
	if generation := r.Generation(); generation != 2 {
		t.Fatalf("Generation() = %d, want 2", generation)
	}

	newShards := []impl.Shard{mustIssue(t, r, 0), mustIssue(t, r, 1), mustIssue(t, r, 2)}
	newSecret := mustCombine(t, r, newShards)
	if len(newSecret) != 32 {
		t.Fatalf("combined secret length = %d, want 32", len(newSecret))
	}
	if bytes.Equal(oldSecret, newSecret) {
		t.Fatal("rotation kept the previous secret")
	}
	if stats := r.Stats(); stats.Rotations != 1 {
		t.Fatalf("stats = %+v, want one rotation", stats)
	}
}

func TestRetiredShardStateVisible(t *testing.T) {
	r := impl.NewSecretShardRing(ringTestConfig())
	old := mustIssue(t, r, 0)
	mustRotate(t, r)
	current := mustIssue(t, r, 0)

	if old.Index != 0 || old.Generation != 1 {
		t.Fatalf("retired shard = %+v, want index 0 at generation 1", old)
	}
	if current.Index != 0 || current.Generation != 2 {
		t.Fatalf("current shard = %+v, want index 0 at generation 2", current)
	}
	if old.ID == current.ID {
		t.Fatalf("retired and current shard identifiers are both %q", old.ID)
	}
	info, ok := r.ShardInfo(0)
	if !ok || info.Index != 0 || info.Generation != 2 {
		t.Fatalf("ShardInfo(0) = %+v/%v, want index 0 at generation 2", info, ok)
	}
}

func TestVerifyRejectsRetiredShard(t *testing.T) {
	r := impl.NewSecretShardRing(ringTestConfig())
	old := mustIssue(t, r, 0)
	if err := r.Verify(old); err != nil {
		t.Fatalf("Verify of a current shard failed: %v", err)
	}

	mustRotate(t, r)
	if err := r.Verify(old); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Verify of a retired shard = %v, want ErrStaleGeneration", err)
	}

	current := mustIssue(t, r, 0)
	if err := r.Verify(current); err != nil {
		t.Fatalf("Verify of the current shard failed: %v", err)
	}
	tampered := current
	tampered.Fragment = append([]byte(nil), current.Fragment...)
	tampered.Fragment[7] ^= 0xa5
	if err := r.Verify(tampered); !errors.Is(err, impl.ErrBadShard) {
		t.Fatalf("Verify of a modified current shard = %v, want ErrBadShard", err)
	}
	if err := r.Verify(impl.Shard{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Verify of an empty shard = %v, want ErrInvalidArgument", err)
	}
	if stats := r.Stats(); stats.Verifies != 5 || stats.VerifyRejected != 3 {
		t.Fatalf("stats = %+v, want five verifications with three rejections", stats)
	}
}

func TestRestartKeepsGeneration(t *testing.T) {
	cfg := ringTestConfig()
	r := impl.NewSecretShardRing(cfg)
	mustIssue(t, r, 0)
	mustIssue(t, r, 2)
	snapshot := mustSnapshotRing(t, r)

	restarted := impl.NewSecretShardRing(cfg)
	if err := restarted.Restore(snapshot); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	if generation := restarted.Generation(); generation != 1 {
		t.Fatalf("restored generation = %d, want 1", generation)
	}
	info, ok := restarted.ShardInfo(2)
	if !ok || info.Index != 2 || info.Generation != 1 {
		t.Fatalf("restored ShardInfo(2) = %+v/%v, want index 2 at generation 1", info, ok)
	}
}

func TestRestartKeepsGenerationOnly(t *testing.T) {
	cfg := ringTestConfig()
	r := impl.NewSecretShardRing(cfg)
	mustRotate(t, r)
	snapshot := mustSnapshotRing(t, r)

	restarted := impl.NewSecretShardRing(cfg)
	if err := restarted.Restore(snapshot); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	if generation := restarted.Generation(); generation != 2 {
		t.Fatalf("restored generation = %d, want 2", generation)
	}
}

func TestShardRestartRejectsMalformedSnapshot(t *testing.T) {
	cfg := ringTestConfig()
	r := impl.NewSecretShardRing(cfg)
	mustRotate(t, r)
	shards := []impl.Shard{mustIssue(t, r, 0), mustIssue(t, r, 1), mustIssue(t, r, 2)}
	secret := mustCombine(t, r, shards)
	snapshot := mustSnapshotRing(t, r)

	malformed := [][]byte{nil, {}, []byte("{"), snapshot[:len(snapshot)/2]}
	for _, data := range malformed {
		if err := r.Restore(data); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%d bytes) error = %v, want ErrBadSnapshot", len(data), err)
		}
		if generation := r.Generation(); generation != 2 {
			t.Fatalf("generation after rejected restore = %d, want 2", generation)
		}
		if current := mustCombine(t, r, shards); !bytes.Equal(secret, current) {
			t.Fatalf("secret after rejected restore = %x, want %x", current, secret)
		}
	}
	if stats := r.Stats(); stats.Restores != 0 {
		t.Fatalf("stats = %+v, want no successful restore", stats)
	}
}

func TestConcurrentIssueDuringRotateYieldsOneGeneration(t *testing.T) {
	r := impl.NewSecretShardRing(ringTestConfig())
	const workers = 8

	shards := make([]impl.Shard, workers)
	issueErrs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			shards[i], issueErrs[i] = r.IssueShard(i % 5)
		}()
	}
	var rotated uint64
	var rotateErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		rotated, rotateErr = r.Rotate()
	}()
	close(start)
	wg.Wait()

	if rotateErr != nil {
		t.Fatalf("Rotate() failed: %v", rotateErr)
	}
	if rotated != 2 {
		t.Fatalf("Rotate() = %d, want 2", rotated)
	}
	if generation := r.Generation(); generation != 2 {
		t.Fatalf("Generation() = %d, want 2", generation)
	}
	for i, err := range issueErrs {
		if err != nil {
			t.Fatalf("IssueShard(%d) during rotation failed: %v", i%5, err)
		}
		shard := shards[i]
		if shard.ID == "" || len(shard.Fragment) != 32 {
			t.Fatalf("shard %d = %+v, want an identifier and a 32-byte fragment", i, shard)
		}
		if shard.Generation == r.Generation() {
			if err := r.Verify(shard); err != nil {
				t.Fatalf("Shard %d reports the current generation but failed verification: %v", i, err)
			}
		} else {
			if shard.Generation != 1 {
				t.Fatalf("shard %d generation = %d, want 1 or 2", i, shard.Generation)
			}
			if err := r.Verify(shard); !errors.Is(err, impl.ErrStaleGeneration) {
				t.Fatalf("Shard %d from generation 1 verification = %v, want ErrStaleGeneration", i, err)
			}
		}
	}
}

func TestConcurrentCombineWithRotateDoesNotPanic(t *testing.T) {
	r := impl.NewSecretShardRing(ringTestConfig())
	shards := []impl.Shard{mustIssue(t, r, 0), mustIssue(t, r, 1), mustIssue(t, r, 2)}

	const workers = 32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _ = r.Combine(shards)
		}()
	}
	var rotateErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		_, rotateErr = r.Rotate()
	}()
	close(start)
	wg.Wait()

	if rotateErr != nil {
		t.Fatalf("Rotate() failed: %v", rotateErr)
	}
}

func TestIssueShardRejectsOutOfRangeIndex(t *testing.T) {
	r := impl.NewSecretShardRing(ringTestConfig())

	for _, index := range []int{-1, 5, 99} {
		if _, err := r.IssueShard(index); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("IssueShard(%d) error = %v, want ErrInvalidArgument", index, err)
		}
	}
	if generation := r.Generation(); generation != 1 {
		t.Fatalf("generation after rejected issues = %d, want 1", generation)
	}
	if stats := r.Stats(); stats.IssueRejected != 3 || stats.Issues != 0 {
		t.Fatalf("stats = %+v, want three rejected issues", stats)
	}

	if shard := mustIssue(t, r, 0); shard.Generation != 1 {
		t.Fatalf("valid issue generation = %d, want 1", shard.Generation)
	}
	if stats := r.Stats(); stats.Issues != 1 {
		t.Fatalf("stats = %+v, want one successful issue", stats)
	}
}

func TestStatsReportIssuesCombinesRotationsAndRejects(t *testing.T) {
	cfg := ringTestConfig()
	r := impl.NewSecretShardRing(cfg)
	shard0 := mustIssue(t, r, 0)
	shard1 := mustIssue(t, r, 1)
	shard2 := mustIssue(t, r, 2)
	mustCombine(t, r, []impl.Shard{shard0, shard1, shard2})
	if _, err := r.Combine([]impl.Shard{shard0}); !errors.Is(err, impl.ErrThreshold) {
		t.Fatalf("Combine below threshold error = %v, want ErrThreshold", err)
	}
	if err := r.Verify(shard0); err != nil {
		t.Fatalf("Verify of a current shard failed: %v", err)
	}
	mustRotate(t, r)
	if err := r.Verify(shard0); !errors.Is(err, impl.ErrStaleGeneration) {
		t.Fatalf("Verify of a retired shard = %v, want ErrStaleGeneration", err)
	}
	mustIssue(t, r, 0)

	before := r.Stats()
	if before.Issues != 4 || before.IssueRejected != 0 || before.Combines != 1 || before.CombineRejected != 1 ||
		before.Verifies != 2 || before.VerifyRejected != 1 || before.Rotations != 1 || before.Restores != 0 {
		t.Fatalf("stats before restart = %+v, want 4 issues, 1 combine, 1 rejected combine, 2 verifies, 1 rejected verify and 1 rotation", before)
	}

	snapshot := mustSnapshotRing(t, r)
	restarted := impl.NewSecretShardRing(cfg)
	if err := restarted.Restore(snapshot); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	after := restarted.Stats()
	if after.Issues != 4 || after.IssueRejected != 0 || after.Combines != 1 || after.CombineRejected != 1 ||
		after.Verifies != 2 || after.VerifyRejected != 1 || after.Rotations != 1 || after.Restores != 1 {
		t.Fatalf("stats after restart = %+v, want the previous counters plus one restore", after)
	}
	if generation := restarted.Generation(); generation != 2 {
		t.Fatalf("restored generation = %d, want 2", generation)
	}
}
