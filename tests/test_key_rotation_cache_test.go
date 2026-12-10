package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-api-key-rotation-cache"
)

func keyTestConfig() impl.KeyCacheConfig {
	return impl.KeyCacheConfig{
		MaxKeys:              8,
		MaxRotationsPerEpoch: 4,
		GraceGenerations:     1,
		RetentionEpochs:      1,
		MaxBatchVerify:       4,
	}
}

func mustRegisterKey(t *testing.T, c *impl.KeyRotationCache, keyID, owner, secret string) impl.KeyRecord {
	t.Helper()
	record, err := c.RegisterKey(impl.KeySpec{KeyID: keyID, Owner: owner, Secret: secret})
	if err != nil {
		t.Fatalf("RegisterKey(%q): %v", keyID, err)
	}
	return record
}

func mustRotateKey(t *testing.T, c *impl.KeyRotationCache, keyID string, expected uint64, secret string) impl.KeyRotation {
	t.Helper()
	rotation, err := c.RotateKey(keyID, expected, secret)
	if err != nil {
		t.Fatalf("RotateKey(%q, %d): %v", keyID, expected, err)
	}
	return rotation
}

func TestConfigureRejectsDegenerateKeyBounds(t *testing.T) {
	c := impl.NewKeyRotationCache(keyTestConfig())
	if err := c.Configure(impl.KeyCacheConfig{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	bad := keyTestConfig()
	bad.MaxRotationsPerEpoch = 0
	if err := c.Configure(bad); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(zero rotation budget) error = %v, want ErrInvalidArgument", err)
	}
	if got := c.Config(); got.MaxKeys != 8 || got.MaxRotationsPerEpoch != 4 || got.GraceGenerations != 1 || got.RetentionEpochs != 1 || got.MaxBatchVerify != 4 {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesNewBoundsAndKeepsKeys(t *testing.T) {
	c := impl.NewKeyRotationCache(keyTestConfig())
	mustRegisterKey(t, c, "key-a", "team-a", "secret-a")
	cfg := impl.KeyCacheConfig{
		MaxKeys:              3,
		MaxRotationsPerEpoch: 2,
		GraceGenerations:     2,
		RetentionEpochs:      0,
		MaxBatchVerify:       2,
	}
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := c.Config(); got.MaxKeys != 3 || got.MaxRotationsPerEpoch != 2 || got.GraceGenerations != 2 || got.RetentionEpochs != 0 || got.MaxBatchVerify != 2 {
		t.Fatalf("Config after configure = %+v, want the new bounds", got)
	}
	if got := c.RotationsRemaining(); got != 2 {
		t.Fatalf("RotationsRemaining after configure = %d, want 2", got)
	}
	record, ok := c.Key("key-a")
	if !ok || record.Owner != "team-a" || record.State != impl.KeyActive || record.Generation != 1 || record.Epoch != 1 {
		t.Fatalf("key-a after configure = %+v/%v, want the stored key untouched", record, ok)
	}
	mustRegisterKey(t, c, "key-b", "team-b", "secret-b")
	mustRegisterKey(t, c, "key-c", "team-c", "secret-c")
	if _, err := c.RegisterKey(impl.KeySpec{KeyID: "key-d", Owner: "team-d", Secret: "secret-d"}); !errors.Is(err, impl.ErrKeyCapacity) {
		t.Fatalf("register at new capacity error = %v, want ErrKeyCapacity", err)
	}
}

func TestRotateEpochResetsRotationBudget(t *testing.T) {
	c := impl.NewKeyRotationCache(keyTestConfig())
	mustRegisterKey(t, c, "key-a", "team-a", "secret-a")
	mustRegisterKey(t, c, "key-b", "team-b", "secret-b")
	if got := c.Epoch(); got != 1 {
		t.Fatalf("Epoch = %d, want 1", got)
	}
	if got := c.RotationsRemaining(); got != 4 {
		t.Fatalf("RotationsRemaining = %d, want 4", got)
	}
	mustRotateKey(t, c, "key-a", 1, "secret-a2")
	if got := c.RotationsRemaining(); got != 3 {
		t.Fatalf("RotationsRemaining after one rotation = %d, want 3", got)
	}
	mustRotateKey(t, c, "key-a", 2, "secret-a3")
	if got := c.RotationsRemaining(); got != 2 {
		t.Fatalf("RotationsRemaining after two rotations = %d, want 2", got)
	}
	if got := c.RotateEpoch(); got != 2 {
		t.Fatalf("RotateEpoch = %d, want 2", got)
	}
	if got := c.Epoch(); got != 2 {
		t.Fatalf("Epoch after rotation = %d, want 2", got)
	}
	if got := c.RotationsRemaining(); got != 4 {
		t.Fatalf("RotationsRemaining after epoch rotation = %d, want 4", got)
	}
	rotation, err := c.RotateKey("key-a", 3, "secret-a4")
	if err != nil {
		t.Fatalf("RotateKey after epoch rotation: %v", err)
	}
	if rotation.Generation != 4 || rotation.Epoch != 2 || rotation.Retired != 3 {
		t.Fatalf("rotation = %+v, want generation 4 at epoch 2 with three retired secrets", rotation)
	}
	record, ok := c.Key("key-a")
	if !ok || record.Generation != 4 || record.Epoch != 2 {
		t.Fatalf("key-a after epoch rotation = %+v/%v, want generation 4 at epoch 2", record, ok)
	}
}

func TestRegisterKeyStartsActiveAtGenerationOne(t *testing.T) {
	c := impl.NewKeyRotationCache(keyTestConfig())
	record := mustRegisterKey(t, c, "key-a", "team-a", "secret-a")
	if record.KeyID != "key-a" || record.Owner != "team-a" || record.State != impl.KeyActive || record.Generation != 1 || record.Epoch != 1 || record.Retired != 0 {
		t.Fatalf("registered record = %+v, want an active generation one key", record)
	}
	if got := c.KeyCount(); got != 1 {
		t.Fatalf("KeyCount = %d, want 1", got)
	}
	if got := c.RevokedCount(); got != 0 {
		t.Fatalf("RevokedCount = %d, want 0", got)
	}
	stored, ok := c.Key("key-a")
	if !ok || stored.Owner != "team-a" || stored.Generation != 1 {
		t.Fatalf("stored key = %+v/%v, want the registered key", stored, ok)
	}
	keys := c.Keys()
	if len(keys) != 1 || keys[0].KeyID != "key-a" {
		t.Fatalf("Keys = %+v, want the single registered key", keys)
	}
	if _, err := c.RegisterKey(impl.KeySpec{KeyID: "key-a", Owner: "team-b", Secret: "other-secret"}); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate register error = %v, want ErrKeyExists", err)
	}
	verdict, err := c.VerifyKey("key-a", "secret-a")
	if err != nil {
		t.Fatalf("VerifyKey: %v", err)
	}
	if !verdict.Valid || verdict.Reason != impl.ReasonCurrent || verdict.Generation != 1 || verdict.KeyID != "key-a" {
		t.Fatalf("verdict = %+v, want the current secret accepted at generation 1", verdict)
	}
	batch, err := c.VerifyBatch([]impl.VerifyRequest{{KeyID: "key-a", Secret: "secret-a"}})
	if err != nil {
		t.Fatalf("VerifyBatch: %v", err)
	}
	if batch.Checked != 1 || batch.Valid != 1 || batch.Rejected != 0 || len(batch.Verdicts) != 1 || !batch.Verdicts[0].Valid {
		t.Fatalf("batch verdict = %+v, want one valid request", batch)
	}
}

func TestRotateKeyAdvancesGenerationAndKeepsGraceMaterial(t *testing.T) {
	c := impl.NewKeyRotationCache(keyTestConfig())
	mustRegisterKey(t, c, "key-a", "team-a", "secret-a")
	rotation, err := c.RotateKey("key-a", 1, "secret-a2")
	if err != nil {
		t.Fatalf("RotateKey: %v", err)
	}
	if rotation.KeyID != "key-a" || rotation.Generation != 2 || rotation.Epoch != 1 || rotation.Retired != 1 {
		t.Fatalf("rotation = %+v, want generation 2 with one retired secret", rotation)
	}
	record, ok := c.Key("key-a")
	if !ok || record.State != impl.KeyActive || record.Generation != 2 || record.Epoch != 1 || record.Retired != 1 {
		t.Fatalf("record after rotation = %+v/%v, want generation 2 with one retired secret", record, ok)
	}
	if got, err := c.RetiredSecrets("key-a"); err != nil || got != 1 {
		t.Fatalf("RetiredSecrets = %d/%v, want 1", got, err)
	}
	if got, err := c.GenerationOf("key-a"); err != nil || got != 2 {
		t.Fatalf("GenerationOf = %d/%v, want 2", got, err)
	}
	current, err := c.VerifyKey("key-a", "secret-a2")
	if err != nil {
		t.Fatalf("verify current: %v", err)
	}
	if !current.Valid || current.Reason != impl.ReasonCurrent || current.Generation != 2 {
		t.Fatalf("current verdict = %+v, want the new secret accepted", current)
	}
	previous, err := c.VerifyKey("key-a", "secret-a")
	if err != nil {
		t.Fatalf("verify previous: %v", err)
	}
	if !previous.Valid || previous.Reason != impl.ReasonGrace || previous.Generation != 1 {
		t.Fatalf("previous verdict = %+v, want the old secret accepted in grace", previous)
	}
	stats := c.Stats()
	if stats.Rotations != 1 || stats.Verifications != 2 || stats.Valid != 2 {
		t.Fatalf("stats = %+v, want one rotation and two valid verifications", stats)
	}
}

func TestVerifyKeyHonorsGraceThenRejectsStaleSecrets(t *testing.T) {
	c := impl.NewKeyRotationCache(keyTestConfig())
	mustRegisterKey(t, c, "key-a", "team-a", "secret-a")
	mustRotateKey(t, c, "key-a", 1, "secret-a2")
	mustRotateKey(t, c, "key-a", 2, "secret-a3")
	current, err := c.VerifyKey("key-a", "secret-a3")
	if err != nil {
		t.Fatalf("verify current: %v", err)
	}
	if !current.Valid || current.Reason != impl.ReasonCurrent || current.Generation != 3 {
		t.Fatalf("current verdict = %+v, want generation 3 accepted as current", current)
	}
	inGrace, err := c.VerifyKey("key-a", "secret-a2")
	if err != nil {
		t.Fatalf("verify grace: %v", err)
	}
	if !inGrace.Valid || inGrace.Reason != impl.ReasonGrace || inGrace.Generation != 2 {
		t.Fatalf("grace verdict = %+v, want generation 2 accepted in grace", inGrace)
	}
	stale, err := c.VerifyKey("key-a", "secret-a")
	if err != nil {
		t.Fatalf("verify stale: %v", err)
	}
	if stale.Valid || stale.Reason != impl.ReasonGraceExpired {
		t.Fatalf("stale verdict = %+v, want generation 1 rejected as grace-expired", stale)
	}
	mismatch, err := c.VerifyKey("key-a", "secret-zzz")
	if err != nil {
		t.Fatalf("verify mismatch: %v", err)
	}
	if mismatch.Valid || mismatch.Reason != impl.ReasonMismatch {
		t.Fatalf("mismatch verdict = %+v, want a mismatch rejection", mismatch)
	}
	stats := c.Stats()
	if stats.Verifications != 4 || stats.Valid != 2 || stats.Rejected != 2 {
		t.Fatalf("stats = %+v, want four verifications with two accepted", stats)
	}
}

func TestRevokeKeyStopsVerificationAndRotation(t *testing.T) {
	c := impl.NewKeyRotationCache(keyTestConfig())
	mustRegisterKey(t, c, "key-a", "team-a", "secret-a")
	if err := c.RevokeKey("key-a"); err != nil {
		t.Fatalf("RevokeKey: %v", err)
	}
	record, ok := c.Key("key-a")
	if !ok || record.State != impl.KeyRevoked || record.Generation != 1 {
		t.Fatalf("revoked record = %+v/%v, want a revoked generation one key", record, ok)
	}
	if got := c.RevokedCount(); got != 1 {
		t.Fatalf("RevokedCount = %d, want 1", got)
	}
	verdict, err := c.VerifyKey("key-a", "secret-a")
	if err != nil {
		t.Fatalf("verify revoked: %v", err)
	}
	if verdict.Valid || verdict.Reason != impl.ReasonRevoked {
		t.Fatalf("revoked verdict = %+v, want the revoked secret rejected", verdict)
	}
	if _, err := c.RotateKey("key-a", 1, "secret-a2"); !errors.Is(err, impl.ErrKeyRevoked) {
		t.Fatalf("rotate revoked error = %v, want ErrKeyRevoked", err)
	}
	if err := c.RevokeKey("key-a"); !errors.Is(err, impl.ErrKeyRevoked) {
		t.Fatalf("second revoke error = %v, want ErrKeyRevoked", err)
	}
	if err := c.RevokeKey("key-ghost"); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("unknown revoke error = %v, want ErrKeyNotFound", err)
	}
	if got, err := c.GenerationOf("key-a"); err != nil || got != 1 {
		t.Fatalf("GenerationOf after rejected rotation = %d/%v, want 1", got, err)
	}
}

func TestCompactDropsRetiredMaterialAndReclaimsRevokedKeys(t *testing.T) {
	cfg := keyTestConfig()
	cfg.MaxKeys = 2
	c := impl.NewKeyRotationCache(cfg)
	mustRegisterKey(t, c, "key-1", "team-1", "secret-1")
	mustRegisterKey(t, c, "key-2", "team-2", "secret-2")
	for i := 0; i < 3; i++ {
		mustRotateKey(t, c, "key-1", uint64(i+1), fmt.Sprintf("secret-1-%d", i))
	}
	if got, err := c.RetiredSecrets("key-1"); err != nil || got != 3 {
		t.Fatalf("RetiredSecrets before compaction = %d/%v, want 3", got, err)
	}
	if err := c.RevokeKey("key-2"); err != nil {
		t.Fatalf("RevokeKey(key-2): %v", err)
	}
	if got := c.RotateEpoch(); got != 2 {
		t.Fatalf("first RotateEpoch = %d, want 2", got)
	}
	if got := c.RotateEpoch(); got != 3 {
		t.Fatalf("second RotateEpoch = %d, want 3", got)
	}
	status, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if status.RetiredDropped != 2 || status.KeysDropped != 1 || status.PendingRetired != 1 || status.Epoch != 3 {
		t.Fatalf("compaction status = %+v, want two retired secrets and one revoked key dropped", status)
	}
	if got, err := c.RetiredSecrets("key-1"); err != nil || got != 1 {
		t.Fatalf("RetiredSecrets after compaction = %d/%v, want 1", got, err)
	}
	if got := c.KeyCount(); got != 1 {
		t.Fatalf("KeyCount after compaction = %d, want 1", got)
	}
	if _, ok := c.Key("key-2"); ok {
		t.Fatal("Key returned a reclaimed revoked record")
	}
	last := c.Compaction()
	if last.RetiredDropped != 2 || last.KeysDropped != 1 || last.PendingRetired != 1 || last.Epoch != 3 {
		t.Fatalf("Compaction = %+v, want the latest pass", last)
	}
	if got := c.Stats().Compactions; got != 1 {
		t.Fatalf("Compactions = %d, want 1", got)
	}
	if _, err := c.RegisterKey(impl.KeySpec{KeyID: "key-3", Owner: "team-3", Secret: "secret-3"}); err != nil {
		t.Fatalf("RegisterKey after compaction: %v", err)
	}
	if got := c.KeyCount(); got != 2 {
		t.Fatalf("KeyCount after re-registering = %d, want 2", got)
	}
}

func TestRegisterKeyRejectsEmptyIdentityOwnerAndSecret(t *testing.T) {
	c := impl.NewKeyRotationCache(keyTestConfig())
	bad := []impl.KeySpec{
		{KeyID: "", Owner: "team-a", Secret: "secret-a"},
		{KeyID: "key-a", Owner: "", Secret: "secret-a"},
		{KeyID: "key-a", Owner: "team-a", Secret: ""},
	}
	for _, spec := range bad {
		if _, err := c.RegisterKey(spec); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("RegisterKey(%+v) error = %v, want ErrInvalidArgument", spec, err)
		}
	}
	if got := c.KeyCount(); got != 0 {
		t.Fatalf("KeyCount after rejected registrations = %d, want 0", got)
	}
	if got := c.Stats().Registered; got != 0 {
		t.Fatalf("Registered after rejected registrations = %d, want 0", got)
	}
	mustRegisterKey(t, c, "key-a", "team-a", "secret-a")
	if _, err := c.RegisterKey(impl.KeySpec{KeyID: "key-a", Owner: "team-b", Secret: "other-secret"}); !errors.Is(err, impl.ErrKeyExists) {
		t.Fatalf("duplicate register error = %v, want ErrKeyExists", err)
	}
	if got := c.KeyCount(); got != 1 {
		t.Fatalf("KeyCount after duplicate registration = %d, want 1", got)
	}
}

func TestVerifyRejectsEmptyArgumentsAndUnknownKey(t *testing.T) {
	c := impl.NewKeyRotationCache(keyTestConfig())
	if _, err := c.VerifyKey("", "secret-a"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("VerifyKey(empty identity) error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.VerifyKey("key-a", ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("VerifyKey(empty secret) error = %v, want ErrInvalidArgument", err)
	}
	unknown, err := c.VerifyKey("key-ghost", "secret-a")
	if err != nil {
		t.Fatalf("VerifyKey(unknown): %v", err)
	}
	if unknown.Valid || unknown.Reason != impl.ReasonUnknown || unknown.Generation != 0 || unknown.KeyID != "key-ghost" {
		t.Fatalf("unknown verdict = %+v, want an unknown rejection", unknown)
	}
	mustRegisterKey(t, c, "key-a", "team-a", "secret-a")
	if _, err := c.VerifyBatch(nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty batch error = %v, want ErrInvalidArgument", err)
	}
	tooMany := []impl.VerifyRequest{
		{KeyID: "key-a", Secret: "secret-a"},
		{KeyID: "key-b", Secret: "secret-b"},
		{KeyID: "key-c", Secret: "secret-c"},
		{KeyID: "key-d", Secret: "secret-d"},
		{KeyID: "key-e", Secret: "secret-e"},
	}
	if _, err := c.VerifyBatch(tooMany); !errors.Is(err, impl.ErrBatchBudget) {
		t.Fatalf("oversized batch error = %v, want ErrBatchBudget", err)
	}
	duplicated := []impl.VerifyRequest{
		{KeyID: "key-a", Secret: "secret-a"},
		{KeyID: "key-a", Secret: "secret-a"},
	}
	if _, err := c.VerifyBatch(duplicated); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("duplicate batch error = %v, want ErrInvalidArgument", err)
	}
	batch, err := c.VerifyBatch([]impl.VerifyRequest{
		{KeyID: "key-a", Secret: "secret-a"},
		{KeyID: "key-ghost", Secret: "secret-a"},
	})
	if err != nil {
		t.Fatalf("VerifyBatch(mixed): %v", err)
	}
	if batch.Checked != 2 || batch.Valid != 1 || batch.Rejected != 1 || len(batch.Verdicts) != 2 {
		t.Fatalf("mixed batch = %+v, want one valid and one rejected", batch)
	}
	if !batch.Verdicts[0].Valid || batch.Verdicts[1].Reason != impl.ReasonUnknown {
		t.Fatalf("mixed batch verdicts = %+v, want a valid key followed by an unknown key", batch.Verdicts)
	}
}

func TestRotateKeyRejectsUnknownStaleGenerationAndEmptySecret(t *testing.T) {
	c := impl.NewKeyRotationCache(keyTestConfig())
	if _, err := c.RotateKey("key-ghost", 1, "secret-a"); !errors.Is(err, impl.ErrKeyNotFound) {
		t.Fatalf("unknown rotation error = %v, want ErrKeyNotFound", err)
	}
	mustRegisterKey(t, c, "key-a", "team-a", "secret-a")
	if _, err := c.RotateKey("key-a", 0, "secret-a2"); !errors.Is(err, impl.ErrGenerationConflict) {
		t.Fatalf("rotation from generation 0 error = %v, want ErrGenerationConflict", err)
	}
	if _, err := c.RotateKey("key-a", 2, "secret-a2"); !errors.Is(err, impl.ErrGenerationConflict) {
		t.Fatalf("rotation from generation 2 error = %v, want ErrGenerationConflict", err)
	}
	if _, err := c.RotateKey("key-a", 1, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("rotation with an empty secret error = %v, want ErrInvalidArgument", err)
	}
	if got, err := c.GenerationOf("key-a"); err != nil || got != 1 {
		t.Fatalf("GenerationOf after rejected rotations = %d/%v, want 1", got, err)
	}
	if got, err := c.RetiredSecrets("key-a"); err != nil || got != 0 {
		t.Fatalf("RetiredSecrets after rejected rotations = %d/%v, want 0", got, err)
	}
	verdict, err := c.VerifyKey("key-a", "secret-a")
	if err != nil {
		t.Fatalf("verify after rejected rotations: %v", err)
	}
	if !verdict.Valid || verdict.Reason != impl.ReasonCurrent {
		t.Fatalf("verdict after rejected rotations = %+v, want the original secret accepted", verdict)
	}
}

func TestRotationBudgetStopsAtConfiguredLimit(t *testing.T) {
	cfg := keyTestConfig()
	cfg.MaxRotationsPerEpoch = 2
	c := impl.NewKeyRotationCache(cfg)
	mustRegisterKey(t, c, "key-a", "team-a", "secret-a")
	mustRotateKey(t, c, "key-a", 1, "secret-a2")
	mustRotateKey(t, c, "key-a", 2, "secret-a3")
	if _, err := c.RotateKey("key-a", 3, "secret-a4"); !errors.Is(err, impl.ErrRotationBudget) {
		t.Fatalf("rotation above budget error = %v, want ErrRotationBudget", err)
	}
	if got, err := c.GenerationOf("key-a"); err != nil || got != 3 {
		t.Fatalf("GenerationOf after budget rejection = %d/%v, want 3", got, err)
	}
	if got := c.RotationsRemaining(); got != 0 {
		t.Fatalf("RotationsRemaining = %d, want 0", got)
	}
	if got := c.Epoch(); got != 1 {
		t.Fatalf("Epoch = %d, want 1", got)
	}
	if got := c.RotateEpoch(); got != 2 {
		t.Fatalf("RotateEpoch = %d, want 2", got)
	}
	if got := c.RotationsRemaining(); got != 2 {
		t.Fatalf("RotationsRemaining after epoch rotation = %d, want 2", got)
	}
	rotation, err := c.RotateKey("key-a", 3, "secret-a4")
	if err != nil {
		t.Fatalf("rotation after epoch rotation: %v", err)
	}
	if rotation.Generation != 4 || rotation.Epoch != 2 {
		t.Fatalf("rotation = %+v, want generation 4 at epoch 2", rotation)
	}
	stats := c.Stats()
	if stats.Rotations != 3 || stats.RotationsUsed != 1 || stats.Epoch != 2 {
		t.Fatalf("stats = %+v, want three rotations with one in the current epoch", stats)
	}
}

func TestKeyCapacityCountsRevokedKeysUntilCompaction(t *testing.T) {
	cfg := keyTestConfig()
	cfg.MaxKeys = 2
	c := impl.NewKeyRotationCache(cfg)
	mustRegisterKey(t, c, "key-a", "team-a", "secret-a")
	mustRegisterKey(t, c, "key-b", "team-b", "secret-b")
	if _, err := c.RegisterKey(impl.KeySpec{KeyID: "key-c", Owner: "team-c", Secret: "secret-c"}); !errors.Is(err, impl.ErrKeyCapacity) {
		t.Fatalf("over-capacity register error = %v, want ErrKeyCapacity", err)
	}
	if err := c.RevokeKey("key-a"); err != nil {
		t.Fatalf("RevokeKey(key-a): %v", err)
	}
	if _, err := c.RegisterKey(impl.KeySpec{KeyID: "key-c", Owner: "team-c", Secret: "secret-c"}); !errors.Is(err, impl.ErrKeyCapacity) {
		t.Fatalf("register after revoke error = %v, want ErrKeyCapacity", err)
	}
	if got := c.RotateEpoch(); got != 2 {
		t.Fatalf("first RotateEpoch = %d, want 2", got)
	}
	status, err := c.Compact()
	if err != nil {
		t.Fatalf("first Compact: %v", err)
	}
	if status.KeysDropped != 0 || status.Epoch != 2 {
		t.Fatalf("first compaction = %+v, want the revoked key still inside retention", status)
	}
	if got := c.KeyCount(); got != 2 {
		t.Fatalf("KeyCount after first compaction = %d, want 2", got)
	}
	if _, err := c.RegisterKey(impl.KeySpec{KeyID: "key-c", Owner: "team-c", Secret: "secret-c"}); !errors.Is(err, impl.ErrKeyCapacity) {
		t.Fatalf("register inside retention error = %v, want ErrKeyCapacity", err)
	}
	if got := c.RotateEpoch(); got != 3 {
		t.Fatalf("second RotateEpoch = %d, want 3", got)
	}
	status, err = c.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if status.KeysDropped != 1 || status.Epoch != 3 {
		t.Fatalf("second compaction = %+v, want the revoked key reclaimed", status)
	}
	if got := c.KeyCount(); got != 1 {
		t.Fatalf("KeyCount after second compaction = %d, want 1", got)
	}
	if _, err := c.RegisterKey(impl.KeySpec{KeyID: "key-c", Owner: "team-c", Secret: "secret-c"}); err != nil {
		t.Fatalf("register after reclamation: %v", err)
	}
	if got := c.KeyCount(); got != 2 {
		t.Fatalf("KeyCount after re-registering = %d, want 2", got)
	}
	record, ok := c.Key("key-c")
	if !ok || record.State != impl.KeyActive || record.Generation != 1 {
		t.Fatalf("re-registered key = %+v/%v, want a fresh active key", record, ok)
	}
}

func TestSnapshotRestorePreservesKeysEpochAndBudget(t *testing.T) {
	c := impl.NewKeyRotationCache(keyTestConfig())
	mustRegisterKey(t, c, "key-a", "team-a", "secret-a")
	mustRegisterKey(t, c, "key-b", "team-b", "secret-b")
	mustRotateKey(t, c, "key-a", 1, "secret-a2")
	before := c.Stats()
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewKeyRotationCache(keyTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.Epoch(); got != 1 {
		t.Fatalf("restored epoch = %d, want 1", got)
	}
	if got := restored.KeyCount(); got != 2 {
		t.Fatalf("restored KeyCount = %d, want 2", got)
	}
	if got := restored.RotationsRemaining(); got != 3 {
		t.Fatalf("restored RotationsRemaining = %d, want 3", got)
	}
	if got, err := restored.GenerationOf("key-a"); err != nil || got != 2 {
		t.Fatalf("restored GenerationOf(key-a) = %d/%v, want 2", got, err)
	}
	if got, err := restored.RetiredSecrets("key-a"); err != nil || got != 1 {
		t.Fatalf("restored RetiredSecrets(key-a) = %d/%v, want 1", got, err)
	}
	current, err := restored.VerifyKey("key-a", "secret-a2")
	if err != nil {
		t.Fatalf("restored verify current: %v", err)
	}
	if !current.Valid || current.Reason != impl.ReasonCurrent {
		t.Fatalf("restored current verdict = %+v, want the new secret accepted", current)
	}
	grace, err := restored.VerifyKey("key-a", "secret-a")
	if err != nil {
		t.Fatalf("restored verify grace: %v", err)
	}
	if !grace.Valid || grace.Reason != impl.ReasonGrace {
		t.Fatalf("restored grace verdict = %+v, want the old secret accepted in grace", grace)
	}
	rotation, err := restored.RotateKey("key-b", 1, "secret-b2")
	if err != nil {
		t.Fatalf("rotation after restore: %v", err)
	}
	if rotation.Generation != 2 || rotation.Retired != 1 {
		t.Fatalf("rotation after restore = %+v, want generation 2", rotation)
	}
	stats := restored.Stats()
	if stats.Rotations != before.Rotations+1 || stats.Verifications != before.Verifications+2 || stats.Keys != 2 {
		t.Fatalf("stats after restore = %+v, want the snapshotted counters plus one rotation and two verifications", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(corrupt) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.KeyCount(); got != 2 {
		t.Fatalf("KeyCount after rejected restore = %d, want 2", got)
	}
	if err := restored.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(nil) error = %v, want ErrBadSnapshot", err)
	}
	if got, err := restored.GenerationOf("key-a"); err != nil || got != 2 {
		t.Fatalf("GenerationOf after rejected restores = %d/%v, want 2", got, err)
	}
}

func TestConcurrentRotateAndVerifyDistinctKeys(t *testing.T) {
	cfg := keyTestConfig()
	cfg.MaxKeys = 12
	cfg.MaxRotationsPerEpoch = 12
	c := impl.NewKeyRotationCache(cfg)
	const count = 12
	for i := 0; i < count; i++ {
		keyID := fmt.Sprintf("key-%02d", i)
		mustRegisterKey(t, c, keyID, fmt.Sprintf("team-%d", i), fmt.Sprintf("secret-%02d", i))
	}
	var wg sync.WaitGroup
	failures := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			keyID := fmt.Sprintf("key-%02d", index)
			oldSecret := fmt.Sprintf("secret-%02d", index)
			newSecret := fmt.Sprintf("rotated-%02d", index)
			rotation, err := c.RotateKey(keyID, 1, newSecret)
			if err != nil {
				failures <- fmt.Errorf("RotateKey(%q): %w", keyID, err)
				return
			}
			if rotation.Generation != 2 || rotation.Retired != 1 {
				failures <- fmt.Errorf("RotateKey(%q) = %+v", keyID, rotation)
				return
			}
			current, err := c.VerifyKey(keyID, newSecret)
			if err != nil {
				failures <- fmt.Errorf("VerifyKey(%q, new): %w", keyID, err)
				return
			}
			if !current.Valid || current.Reason != impl.ReasonCurrent || current.Generation != 2 {
				failures <- fmt.Errorf("VerifyKey(%q, new) = %+v", keyID, current)
				return
			}
			grace, err := c.VerifyKey(keyID, oldSecret)
			if err != nil {
				failures <- fmt.Errorf("VerifyKey(%q, old): %w", keyID, err)
				return
			}
			if !grace.Valid || grace.Reason != impl.ReasonGrace || grace.Generation != 1 {
				failures <- fmt.Errorf("VerifyKey(%q, old) = %+v", keyID, grace)
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent rotation: %v", err)
	}
	if got := c.KeyCount(); got != count {
		t.Fatalf("KeyCount = %d, want %d", got, count)
	}
	if got := c.RotationsRemaining(); got != 0 {
		t.Fatalf("RotationsRemaining = %d, want 0", got)
	}
	stats := c.Stats()
	if stats.Rotations != count || stats.Valid != 2*count || stats.Rejected != 0 {
		t.Fatalf("stats = %+v, want %d rotations with %d valid verifications", stats, count, 2*count)
	}
	for i := 0; i < count; i++ {
		keyID := fmt.Sprintf("key-%02d", i)
		if got, err := c.GenerationOf(keyID); err != nil || got != 2 {
			t.Fatalf("GenerationOf(%q) = %d/%v, want 2", keyID, got, err)
		}
	}
}
