package task

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-secrets-rotation-schedule"
)

func testRotationConfig() impl.Config {
	return impl.Config{
		MaxSecrets:     16,
		MaxOwners:      8,
		MaxSecretBytes: 64,
		BatchLimit:     8,
		RetainRevoked:  4,
		ByteBudget:     4096,
	}
}

func registerSecret(t *testing.T, s *impl.SecretsRotationSchedule, owner, material string, interval uint64) impl.Registration {
	t.Helper()
	registration, err := s.Register(impl.SecretInput{
		Owner:    owner,
		Material: []byte(material),
		Interval: interval,
	})
	if err != nil {
		t.Fatalf("Register(%s) failed: %v", owner, err)
	}
	return registration
}

func TestNewRotationScheduleStartsEmptyAndPurgesNothing(t *testing.T) {
	s := impl.NewSecretsRotationSchedule(testRotationConfig())
	cfg := s.Config()
	if cfg.MaxSecrets != 16 || cfg.MaxOwners != 8 || cfg.BatchLimit != 8 || cfg.RetainRevoked != 4 {
		t.Fatalf("config = %+v, want the configured bounds", cfg)
	}
	if budget := s.Budget(); budget != 4096 {
		t.Fatalf("budget = %d, want 4096", budget)
	}
	if generation := s.Generation(); generation != 1 {
		t.Fatalf("generation = %d, want 1", generation)
	}
	if ids := s.SecretIDs(); len(ids) != 0 {
		t.Fatalf("secrets = %v, want none", ids)
	}
	if owners := s.Owners(); len(owners) != 0 {
		t.Fatalf("owners = %v, want none", owners)
	}
	if active, revoked := s.ActiveCount(), s.RevokedCount(); active != 0 || revoked != 0 {
		t.Fatalf("active/revoked = %d/%d, want 0/0", active, revoked)
	}
	if due := s.DueCount(1); due != 0 {
		t.Fatalf("due at generation one = %d, want 0", due)
	}
	if due := s.DueSecrets(1); len(due) != 0 {
		t.Fatalf("due secrets at generation one = %v, want none", due)
	}
	if _, ok := s.NextDue(); ok {
		t.Fatal("empty schedule reports a next due secret")
	}
	if stats := s.Stats(); stats.Secrets != 0 || stats.Bytes != 0 || stats.Registered != 0 {
		t.Fatalf("stats = %+v, want zero activity", stats)
	}
	result, err := s.PurgeRevoked(0)
	if err != nil {
		t.Fatalf("PurgeRevoked(0) on an empty schedule failed: %v", err)
	}
	if result.Dropped != 0 || result.Bytes != 0 {
		t.Fatalf("empty purge result = %+v, want nothing dropped", result)
	}
}

func TestConfigureRejectsNonPositiveBounds(t *testing.T) {
	s := impl.NewSecretsRotationSchedule(testRotationConfig())
	noSecrets := testRotationConfig()
	noSecrets.MaxSecrets = 0
	if err := s.Configure(noSecrets); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero secrets error = %v, want ErrInvalidInput", err)
	}
	noOwners := testRotationConfig()
	noOwners.MaxOwners = 0
	if err := s.Configure(noOwners); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero owners error = %v, want ErrInvalidInput", err)
	}
	noMaterial := testRotationConfig()
	noMaterial.MaxSecretBytes = 0
	if err := s.Configure(noMaterial); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero material limit error = %v, want ErrInvalidInput", err)
	}
	noBatch := testRotationConfig()
	noBatch.BatchLimit = 0
	if err := s.Configure(noBatch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero batch limit error = %v, want ErrInvalidInput", err)
	}
	noBudget := testRotationConfig()
	noBudget.ByteBudget = 0
	if err := s.Configure(noBudget); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if cfg := s.Config(); cfg.MaxSecrets != 16 || cfg.MaxOwners != 8 {
		t.Fatalf("config after rejected updates = %+v, want the original bounds", cfg)
	}
	good := testRotationConfig()
	good.MaxSecrets = 32
	good.MaxOwners = 16
	good.ByteBudget = 8192
	if err := s.Configure(good); err != nil {
		t.Fatalf("Configure(good) failed: %v", err)
	}
	if cfg := s.Config(); cfg.MaxSecrets != 32 || cfg.MaxOwners != 16 {
		t.Fatalf("config after accepted update = %+v, want 32 secrets and 16 owners", cfg)
	}
	if budget := s.Budget(); budget != 8192 {
		t.Fatalf("budget after accepted update = %d, want 8192", budget)
	}
}

func TestSetBudgetAndRetentionValidateBounds(t *testing.T) {
	s := impl.NewSecretsRotationSchedule(testRotationConfig())
	if err := s.SetBudget(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero budget error = %v, want ErrInvalidInput", err)
	}
	if err := s.SetBudget(-8); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("negative budget error = %v, want ErrInvalidInput", err)
	}
	if err := s.SetBudget(2048); err != nil {
		t.Fatalf("SetBudget(2048) failed: %v", err)
	}
	if budget := s.Budget(); budget != 2048 {
		t.Fatalf("budget = %d, want 2048", budget)
	}
	if err := s.SetRetention(0); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("zero retention error = %v, want ErrInvalidInput", err)
	}
	if err := s.SetRetention(6); err != nil {
		t.Fatalf("SetRetention(6) failed: %v", err)
	}
	if cfg := s.Config(); cfg.RetainRevoked != 6 {
		t.Fatalf("retention = %d, want 6", cfg.RetainRevoked)
	}
	if stats := s.Stats(); stats.Bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0", stats.Bytes)
	}
}

func TestRegisterSchedulesSecret(t *testing.T) {
	s := impl.NewSecretsRotationSchedule(testRotationConfig())
	registration := registerSecret(t, s, "service-a", "secret-aa", 2)
	if registration.SecretID == "" {
		t.Fatal("registration carried no secret identifier")
	}
	if registration.Owner != "service-a" || registration.Version != 1 || registration.Due != 3 || registration.Status != impl.StatusActive {
		t.Fatalf("registration = %+v, want service-a version one due three active", registration)
	}
	if registration.Secrets != 1 || registration.Owners != 1 || registration.Bytes != 9 {
		t.Fatalf("registration = %+v, want one secret in one owner group with nine bytes", registration)
	}
	secret, ok := s.Secret(registration.SecretID)
	if !ok {
		t.Fatal("registered secret is not retrievable")
	}
	if secret.Owner != "service-a" || secret.Version != 1 || secret.Status != impl.StatusActive || secret.Due != 3 || secret.Rotations != 0 || secret.Bytes != 9 {
		t.Fatalf("secret = %+v, want service-a version one due three with nine bytes", secret)
	}
	if ids := s.SecretIDs(); len(ids) != 1 || ids[0] != registration.SecretID {
		t.Fatalf("secret ids = %v, want exactly %q", ids, registration.SecretID)
	}
	if owners := s.Owners(); len(owners) != 1 || owners[0] != "service-a" {
		t.Fatalf("owners = %v, want [service-a]", owners)
	}
	bucket, ok := s.OwnerBucket("service-a")
	if !ok || bucket.Secrets != 1 || bucket.Active != 1 || bucket.Revoked != 0 || bucket.Bytes != 9 {
		t.Fatalf("owner bucket = %+v/%v, want one active nine-byte secret", bucket, ok)
	}
	if due := s.DueCount(2); due != 0 {
		t.Fatalf("due at generation two = %d, want 0", due)
	}
	if due := s.DueCount(3); due != 1 {
		t.Fatalf("due at generation three = %d, want 1", due)
	}
	next, ok := s.NextDue()
	if !ok || next.ID != registration.SecretID || next.Due != 3 {
		t.Fatalf("next due = %+v/%v, want %q due three", next, ok, registration.SecretID)
	}
	if bytes := s.Bytes(); bytes != 9 {
		t.Fatalf("retained bytes = %d, want 9", bytes)
	}
	stats := s.Stats()
	if stats.Secrets != 1 || stats.Registered != 1 || stats.Owners != 1 || stats.Bytes != 9 {
		t.Fatalf("stats = %+v, want one registered nine-byte secret", stats)
	}
}

func TestRegisterBatchCreatesDistinctSecrets(t *testing.T) {
	s := impl.NewSecretsRotationSchedule(testRotationConfig())
	result, err := s.RegisterBatch([]impl.SecretInput{
		{Owner: "service-a", Material: []byte("aaaa"), Interval: 2},
		{Owner: "service-b", Material: []byte("bb"), Interval: 3},
		{Owner: "service-a", Material: []byte("c"), Interval: 4},
	})
	if err != nil {
		t.Fatalf("RegisterBatch failed: %v", err)
	}
	if result.Submitted != 3 || result.Created != 3 || result.Rejected != 0 {
		t.Fatalf("batch result = %+v, want three created secrets", result)
	}
	if result.Secrets != 3 || len(result.Registrations) != 3 {
		t.Fatalf("batch result = %+v, want three registrations for three secrets", result)
	}
	if ids := s.SecretIDs(); len(ids) != 3 {
		t.Fatalf("secret ids = %v, want three entries", ids)
	}
	if owners := s.Owners(); len(owners) != 2 || owners[0] != "service-a" || owners[1] != "service-b" {
		t.Fatalf("owners = %v, want [service-a service-b]", owners)
	}
	bucket, ok := s.OwnerBucket("service-a")
	if !ok || bucket.Secrets != 2 || bucket.Active != 2 || bucket.Revoked != 0 || bucket.Bytes != 5 {
		t.Fatalf("owner bucket = %+v/%v, want two active secrets with five bytes", bucket, ok)
	}
	if due := s.DueCount(3); due != 1 {
		t.Fatalf("due at generation three = %d, want 1", due)
	}
	if due := s.DueSecrets(3); len(due) != 1 || due[0] != result.Registrations[0].SecretID {
		t.Fatalf("due secrets at generation three = %v, want the first secret", due)
	}
	if bytes := s.Bytes(); bytes != 7 {
		t.Fatalf("retained bytes = %d, want 7", bytes)
	}
	stats := s.Stats()
	if stats.Batches != 1 || stats.Secrets != 3 || stats.Registered != 3 {
		t.Fatalf("stats = %+v, want one batch with three registered secrets", stats)
	}
}

func TestRotateSecretAdvancesVersion(t *testing.T) {
	s := impl.NewSecretsRotationSchedule(testRotationConfig())
	registration := registerSecret(t, s, "service-a", "aaaa", 2)
	rotation, err := s.Rotate(registration.SecretID, 1, []byte("bbbbbb"))
	if err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	if !rotation.Rotated || rotation.PriorVersion != 1 || rotation.Version != 2 || rotation.Due != 3 || rotation.Status != impl.StatusActive || rotation.Bytes != 6 {
		t.Fatalf("rotation = %+v, want version two active due three with six bytes", rotation)
	}
	secret, ok := s.Secret(registration.SecretID)
	if !ok || secret.Version != 2 || secret.Rotations != 1 || secret.Bytes != 6 || secret.Due != 3 {
		t.Fatalf("secret after rotation = %+v/%v, want version two with one rotation", secret, ok)
	}
	if bytes := s.Bytes(); bytes != 6 {
		t.Fatalf("retained bytes = %d, want 6", bytes)
	}
	if _, err := s.Rotate(registration.SecretID, 1, []byte("cccc")); !errors.Is(err, impl.ErrVersionConflict) {
		t.Fatalf("stale version rotation error = %v, want ErrVersionConflict", err)
	}
	secret, ok = s.Secret(registration.SecretID)
	if !ok || secret.Version != 2 || secret.Bytes != 6 {
		t.Fatalf("secret after rejected rotation = %+v/%v, want unchanged version two", secret, ok)
	}
	if stats := s.Stats(); stats.Rotated != 1 {
		t.Fatalf("rotated count = %d, want 1", stats.Rotated)
	}
}

func TestRevokeSecretBlocksRotation(t *testing.T) {
	s := impl.NewSecretsRotationSchedule(testRotationConfig())
	registration := registerSecret(t, s, "service-a", "aaaa", 2)
	revocation, err := s.Revoke(registration.SecretID)
	if err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if !revocation.Revoked || revocation.Status != impl.StatusRevoked || revocation.Version != 1 || revocation.Bytes != 4 {
		t.Fatalf("revocation = %+v, want a revoked version one four-byte secret", revocation)
	}
	if active, revoked := s.ActiveCount(), s.RevokedCount(); active != 0 || revoked != 1 {
		t.Fatalf("active/revoked = %d/%d, want 0/1", active, revoked)
	}
	bucket, ok := s.OwnerBucket("service-a")
	if !ok || bucket.Active != 0 || bucket.Revoked != 1 || bucket.Bytes != 4 {
		t.Fatalf("owner bucket = %+v/%v, want one revoked four-byte secret", bucket, ok)
	}
	if _, err := s.Rotate(registration.SecretID, 1, []byte("bbbb")); !errors.Is(err, impl.ErrSecretRevoked) {
		t.Fatalf("revoked rotation error = %v, want ErrSecretRevoked", err)
	}
	if _, err := s.Revoke(registration.SecretID); !errors.Is(err, impl.ErrSecretRevoked) {
		t.Fatalf("second revoke error = %v, want ErrSecretRevoked", err)
	}
	if stats := s.Stats(); stats.Revoked != 1 {
		t.Fatalf("revoked count = %d, want 1", stats.Revoked)
	}
}

func TestDueIndexReportsDueSecrets(t *testing.T) {
	s := impl.NewSecretsRotationSchedule(testRotationConfig())
	first := registerSecret(t, s, "service-a", "aaaa", 1)
	second := registerSecret(t, s, "service-b", "bb", 2)
	if due := s.DueCount(1); due != 0 {
		t.Fatalf("due at generation one = %d, want 0", due)
	}
	if due := s.DueCount(2); due != 1 {
		t.Fatalf("due at generation two = %d, want 1", due)
	}
	if due := s.DueSecrets(2); len(due) != 1 || due[0] != first.SecretID {
		t.Fatalf("due secrets at generation two = %v, want the first secret", due)
	}
	if due := s.DueCount(3); due != 2 {
		t.Fatalf("due at generation three = %d, want 2", due)
	}
	next, ok := s.NextDue()
	if !ok || next.ID != first.SecretID || next.Due != 2 {
		t.Fatalf("next due = %+v/%v, want %q due two", next, ok, first.SecretID)
	}
	if _, err := s.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	rotation, err := s.Rotate(first.SecretID, 1, []byte("cc"))
	if err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	if rotation.Due != 3 || rotation.Version != 2 {
		t.Fatalf("rotation = %+v, want version two due three", rotation)
	}
	if due := s.DueCount(2); due != 0 {
		t.Fatalf("due at generation two after rotation = %d, want 0", due)
	}
	if due := s.DueCount(3); due != 2 {
		t.Fatalf("due at generation three after rotation = %d, want 2", due)
	}
	if s.Generation() != 2 {
		t.Fatalf("generation = %d, want 2", s.Generation())
	}
	if _, ok := s.Secret(second.SecretID); !ok {
		t.Fatal("the second secret disappeared")
	}
}

func TestRegisterRejectsIncompleteSecret(t *testing.T) {
	s := impl.NewSecretsRotationSchedule(testRotationConfig())
	inputs := []impl.SecretInput{
		{Owner: "", Material: []byte("x"), Interval: 1},
		{Owner: "service-a", Material: nil, Interval: 1},
		{Owner: "service-a", Material: []byte{}, Interval: 1},
		{Owner: "service-a", Material: []byte("x"), Interval: 0},
	}
	for _, input := range inputs {
		if _, err := s.Register(input); !errors.Is(err, impl.ErrInvalidInput) {
			t.Fatalf("incomplete secret %+v error = %v, want ErrInvalidInput", input, err)
		}
	}
	if ids := s.SecretIDs(); len(ids) != 0 {
		t.Fatalf("secret ids = %v, want none after rejected secrets", ids)
	}
	if stats := s.Stats(); stats.Registered != 0 || stats.Secrets != 0 || stats.Bytes != 0 {
		t.Fatalf("stats = %+v, want no activity after rejected secrets", stats)
	}
}

func TestRegisterRejectsOversizedMaterialAndBatch(t *testing.T) {
	s := impl.NewSecretsRotationSchedule(testRotationConfig())
	oversized := make([]byte, 65)
	if _, err := s.Register(impl.SecretInput{
		Owner: "service-a", Material: oversized, Interval: 1,
	}); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized material error = %v, want ErrInvalidInput", err)
	}
	if bytes := s.Bytes(); bytes != 0 {
		t.Fatalf("retained bytes = %d, want 0 after oversized material", bytes)
	}
	batch := make([]impl.SecretInput, 9)
	for i := range batch {
		batch[i] = impl.SecretInput{
			Owner:    fmt.Sprintf("service-%02d", i),
			Material: []byte("x"),
			Interval: 1,
		}
	}
	if _, err := s.RegisterBatch(batch); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("oversized batch error = %v, want ErrInvalidInput", err)
	}
	if stats := s.Stats(); stats.Batches != 0 || stats.Registered != 0 {
		t.Fatalf("stats = %+v, want no batch activity after rejection", stats)
	}
	exact := make([]byte, 64)
	registration, err := s.Register(impl.SecretInput{
		Owner: "service-a", Material: exact, Interval: 1,
	})
	if err != nil {
		t.Fatalf("Register with exactly the material limit failed: %v", err)
	}
	if registration.Bytes != 64 || s.Bytes() != 64 {
		t.Fatalf("registration/bytes = %d/%d, want 64/64", registration.Bytes, s.Bytes())
	}
}

func TestUnknownSecretOperationsRejected(t *testing.T) {
	s := impl.NewSecretsRotationSchedule(testRotationConfig())
	if _, ok := s.Secret("S-missing"); ok {
		t.Fatal("missing secret is retrievable")
	}
	if _, ok := s.OwnerBucket("owner-ghost"); ok {
		t.Fatal("unknown owner bucket is visible")
	}
	if _, err := s.Rotate("", 1, []byte("x")); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty rotate error = %v, want ErrInvalidInput", err)
	}
	if _, err := s.Rotate("S-missing", 1, []byte("x")); !errors.Is(err, impl.ErrSecretMissing) {
		t.Fatalf("missing rotate error = %v, want ErrSecretMissing", err)
	}
	if _, err := s.Revoke(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty revoke error = %v, want ErrInvalidInput", err)
	}
	if _, err := s.Revoke("S-missing"); !errors.Is(err, impl.ErrSecretMissing) {
		t.Fatalf("missing revoke error = %v, want ErrSecretMissing", err)
	}
	if _, err := s.DropOwner(""); !errors.Is(err, impl.ErrInvalidInput) {
		t.Fatalf("empty owner drop error = %v, want ErrInvalidInput", err)
	}
	if _, err := s.DropOwner("owner-ghost"); !errors.Is(err, impl.ErrOwnerMissing) {
		t.Fatalf("unknown owner drop error = %v, want ErrOwnerMissing", err)
	}
	if due := s.DueCount(1); due != 0 {
		t.Fatalf("due count = %d, want 0 after rejected operations", due)
	}
	if _, ok := s.NextDue(); ok {
		t.Fatal("schedule reports a next due secret after rejected operations")
	}
	if active, revoked := s.ActiveCount(), s.RevokedCount(); active != 0 || revoked != 0 {
		t.Fatalf("active/revoked = %d/%d, want 0/0", active, revoked)
	}
}

func TestSecretQuotaStopsExtraSecrets(t *testing.T) {
	cfg := testRotationConfig()
	cfg.MaxSecrets = 3
	s := impl.NewSecretsRotationSchedule(cfg)
	for i := 0; i < 3; i++ {
		registerSecret(t, s, "service-a", "aa", 2)
	}
	if active := s.ActiveCount(); active != 3 {
		t.Fatalf("active count = %d, want 3", active)
	}
	_, err := s.Register(impl.SecretInput{
		Owner: "service-a", Material: []byte("aa"), Interval: 2,
	})
	if !errors.Is(err, impl.ErrSecretQuota) {
		t.Fatalf("over-quota register error = %v, want ErrSecretQuota", err)
	}
	if ids := s.SecretIDs(); len(ids) != 3 {
		t.Fatalf("secret ids = %v, want three entries", ids)
	}
	stats := s.Stats()
	if stats.Secrets != 3 || stats.Registered != 3 || stats.Bytes != 6 {
		t.Fatalf("stats = %+v, want three secrets with six bytes", stats)
	}
}

func TestMaterialBudgetStopsExtraMaterial(t *testing.T) {
	cfg := testRotationConfig()
	cfg.ByteBudget = 100
	s := impl.NewSecretsRotationSchedule(cfg)
	first := registerSecret(t, s, "service-a", strings.Repeat("a", 40), 2)
	if bytes := s.Bytes(); bytes != 40 {
		t.Fatalf("retained bytes = %d, want 40", bytes)
	}
	registerSecret(t, s, "service-b", strings.Repeat("b", 40), 2)
	if bytes := s.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes = %d, want 80", bytes)
	}
	_, err := s.Register(impl.SecretInput{
		Owner: "service-c", Material: []byte(strings.Repeat("c", 40)), Interval: 2,
	})
	if !errors.Is(err, impl.ErrMaterialBudget) {
		t.Fatalf("over-budget register error = %v, want ErrMaterialBudget", err)
	}
	if bytes := s.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after rejection = %d, want 80", bytes)
	}
	if _, err := s.Rotate(first.SecretID, 1, []byte(strings.Repeat("d", 64))); !errors.Is(err, impl.ErrMaterialBudget) {
		t.Fatalf("over-budget rotation error = %v, want ErrMaterialBudget", err)
	}
	secret, ok := s.Secret(first.SecretID)
	if !ok || secret.Version != 1 || secret.Bytes != 40 {
		t.Fatalf("secret after rejected rotation = %+v/%v, want unchanged version one", secret, ok)
	}
	if bytes := s.Bytes(); bytes != 80 {
		t.Fatalf("retained bytes after rejected rotation = %d, want 80", bytes)
	}
	stats := s.Stats()
	if stats.Secrets != 2 || stats.Rotated != 0 || stats.Bytes != 80 {
		t.Fatalf("stats = %+v, want two secrets and eighty bytes", stats)
	}
}

func TestSnapshotRoundTripKeepsSchedule(t *testing.T) {
	s := impl.NewSecretsRotationSchedule(testRotationConfig())
	a := registerSecret(t, s, "service-a", "aaaa", 2)
	b := registerSecret(t, s, "service-b", "bb", 2)
	if _, err := s.Rotate(b.SecretID, 1, []byte("bbbb")); err != nil {
		t.Fatalf("Rotate failed: %v", err)
	}
	if _, err := s.Revoke(a.SecretID); err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if _, err := s.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
	data, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	broken := impl.NewSecretsRotationSchedule(testRotationConfig())
	if err := broken.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrCorruptSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrCorruptSnapshot", err)
	}
	if ids := broken.SecretIDs(); len(ids) != 0 {
		t.Fatalf("secret ids after rejected snapshot = %v, want none", ids)
	}
	next := impl.NewSecretsRotationSchedule(testRotationConfig())
	if err := next.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if generation := next.Generation(); generation != 2 {
		t.Fatalf("generation after restore = %d, want 2", generation)
	}
	if cfg := next.Config(); cfg.MaxSecrets != 16 || cfg.RetainRevoked != 4 {
		t.Fatalf("config after restore = %+v, want the snapshot bounds", cfg)
	}
	if secrets, owners := len(next.SecretIDs()), len(next.Owners()); secrets != 2 || owners != 2 {
		t.Fatalf("secret/owner counts after restore = %d/%d, want 2/2", secrets, owners)
	}
	if active, revoked := next.ActiveCount(), next.RevokedCount(); active != 1 || revoked != 1 {
		t.Fatalf("active/revoked after restore = %d/%d, want 1/1", active, revoked)
	}
	if bytes := next.Bytes(); bytes != 8 {
		t.Fatalf("retained bytes after restore = %d, want 8", bytes)
	}
	restored, ok := next.Secret(a.SecretID)
	if !ok || restored.Owner != "service-a" || restored.Status != impl.StatusRevoked || restored.Bytes != 4 {
		t.Fatalf("restored revoked secret = %+v/%v, want service-a revoked", restored, ok)
	}
	rotated, ok := next.Secret(b.SecretID)
	if !ok || rotated.Status != impl.StatusActive || rotated.Version != 2 || rotated.Bytes != 4 {
		t.Fatalf("restored rotated secret = %+v/%v, want service-b version two", rotated, ok)
	}
	if _, err := next.Revoke(a.SecretID); !errors.Is(err, impl.ErrSecretRevoked) {
		t.Fatalf("second revoke after restore error = %v, want ErrSecretRevoked", err)
	}
	resumed, err := next.Rotate(b.SecretID, 2, []byte("cccc"))
	if err != nil {
		t.Fatalf("Rotate after restore failed: %v", err)
	}
	if resumed.Version != 3 || resumed.Due != 4 || resumed.Status != impl.StatusActive {
		t.Fatalf("resumed rotation = %+v, want version three due four active", resumed)
	}
	if due := next.DueCount(4); due != 1 {
		t.Fatalf("due at generation four after restore = %d, want 1", due)
	}
	nextDue, ok := next.NextDue()
	if !ok || nextDue.ID != b.SecretID || nextDue.Due != 4 {
		t.Fatalf("next due after restore = %+v/%v, want %q due four", nextDue, ok, b.SecretID)
	}
	if bytes := next.Bytes(); bytes != 8 {
		t.Fatalf("retained bytes after resume = %d, want 8", bytes)
	}
}

func TestConcurrentRotateDistinctSecrets(t *testing.T) {
	s := impl.NewSecretsRotationSchedule(testRotationConfig())
	const workers = 8
	ids := make([]string, workers)
	for i := 0; i < workers; i++ {
		registration := registerSecret(t, s, fmt.Sprintf("service-%02d", i), "seed", 2)
		ids[i] = registration.SecretID
	}
	rotations := make([]impl.Rotation, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rotations[idx], errs[idx] = s.Rotate(ids[idx], 1, []byte("probe"))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent rotate on secret %d failed: %v", i, err)
		}
	}
	for i, rotation := range rotations {
		if !rotation.Rotated || rotation.PriorVersion != 1 || rotation.Version != 2 || rotation.Bytes != 5 {
			t.Fatalf("rotation %d = %+v, want version two with five bytes", i, rotation)
		}
		if rotation.SecretID != ids[i] {
			t.Fatalf("rotation %d = %+v, want secret %q", i, rotation, ids[i])
		}
	}
	if active := s.ActiveCount(); active != workers {
		t.Fatalf("active count = %d, want %d", active, workers)
	}
	if bytes := s.Bytes(); bytes != 5*workers {
		t.Fatalf("retained bytes = %d, want %d", bytes, 5*workers)
	}
	stats := s.Stats()
	if stats.Rotated != workers || stats.Secrets != workers || stats.Registered != workers {
		t.Fatalf("stats = %+v, want %d independently rotated secrets", stats, workers)
	}
}
