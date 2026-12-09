package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch67-go-secret-rotation-ring-01"
)

func newRing(t *testing.T, cfg impl.Config) *impl.SecretRotationRing {
	t.Helper()
	r := impl.NewSecretRotationRing(cfg)
	if r == nil {
		t.Fatal("NewSecretRotationRing returned nil")
	}
	return r
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(now time.Time) *fakeClock {
	return &fakeClock{now: now}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *fakeClock) Current() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	r := newRing(t, impl.Config{MaxKeys: 4, MaxBytes: 1 << 20, OverlapWindow: time.Minute})
	cases := []impl.Config{
		{MaxKeys: 0, MaxBytes: 1 << 20, OverlapWindow: time.Minute},
		{MaxKeys: 4, MaxBytes: -1, OverlapWindow: time.Minute},
		{MaxKeys: 4, MaxBytes: 1 << 20, OverlapWindow: 0},
	}
	for i, cfg := range cases {
		if err := r.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure(%+v) error = %v, want ErrInvalidArgument", i, cfg, err)
		}
	}
	if got := r.Stats().Rotations; got != 0 {
		t.Fatalf("Rotations after rejected configurations = %d, want 0", got)
	}
}

func TestNewRingStartsWithEmptyRingAndConfig(t *testing.T) {
	r := impl.NewSecretRotationRing(impl.Config{MaxKeys: 3, MaxBytes: 4096, OverlapWindow: time.Minute})
	if r == nil {
		t.Fatal("NewSecretRotationRing returned nil")
	}
	got := r.Config()
	if got.MaxKeys != 3 || got.MaxBytes != 4096 || got.OverlapWindow != time.Minute {
		t.Fatalf("Config = %+v, want MaxKeys=3 MaxBytes=4096 OverlapWindow=1m", got)
	}
	if g := r.Generation(); g != 0 {
		t.Fatalf("Generation = %d, want 0", g)
	}
	if st := r.Stats(); st.Rotations != 0 || st.Encrypts != 0 || st.RetiredDecrypts != 0 {
		t.Fatalf("initial Stats = %+v, want all zero", st)
	}
	if _, ok := r.Lookup("absent"); ok {
		t.Fatal("Lookup(absent) reported a key in an empty ring")
	}
	if n := len(r.Snapshot().Keys); n != 0 {
		t.Fatalf("empty Snapshot has %d keys, want 0", n)
	}
	if err := r.Configure(impl.Config{MaxKeys: 5, MaxBytes: 8192, OverlapWindow: 2 * time.Minute}); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := r.Config(); got.MaxKeys != 5 || got.MaxBytes != 8192 || got.OverlapWindow != 2*time.Minute {
		t.Fatalf("Config after Configure = %+v, want MaxKeys=5 MaxBytes=8192 OverlapWindow=2m", got)
	}
}

func TestRotateSingleKeyBecomesActive(t *testing.T) {
	clock := newFakeClock(time.Unix(1700000000, 0))
	r := newRing(t, impl.Config{MaxKeys: 8, MaxBytes: 1 << 20, OverlapWindow: 30 * time.Second})
	if err := r.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	info, err := r.Rotate("k-alpha", []byte("material-alpha"))
	if err != nil {
		t.Fatalf("Rotate(k-alpha): %v", err)
	}
	if info.KeyID != "k-alpha" || info.State != impl.KeyActive || info.Generation != 1 {
		t.Fatalf("Rotate(k-alpha) = %+v, want k-alpha active generation 1", info)
	}
	if !info.EffectiveAt.Equal(clock.Current()) {
		t.Fatalf("EffectiveAt = %v, want %v", info.EffectiveAt, clock.Current())
	}
	if !info.RetireAt.IsZero() {
		t.Fatalf("active key RetireAt = %v, want zero", info.RetireAt)
	}
	if info.Bytes != len("material-alpha") {
		t.Fatalf("Bytes = %d, want %d", info.Bytes, len("material-alpha"))
	}
	if got := r.Generation(); got != 1 {
		t.Fatalf("Generation = %d, want 1", got)
	}
	if st := r.Stats(); st.Rotations != 1 || st.Retires != 0 {
		t.Fatalf("Stats = %+v, want 1 rotation and 0 retires", st)
	}
	looked, ok := r.Lookup("k-alpha")
	if !ok || looked.State != impl.KeyActive || looked.Generation != 1 {
		t.Fatalf("Lookup(k-alpha) = %+v, %v, want active generation 1", looked, ok)
	}
	if err := r.Verify("k-alpha"); err != nil {
		t.Fatalf("Verify(k-alpha): %v", err)
	}
}

func TestRotateAdvancesGeneration(t *testing.T) {
	clock := newFakeClock(time.Unix(1700000000, 0))
	r := newRing(t, impl.Config{MaxKeys: 8, MaxBytes: 1 << 20, OverlapWindow: 30 * time.Second})
	if err := r.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	first, err := r.Rotate("k-one", []byte("one"))
	if err != nil {
		t.Fatalf("Rotate(k-one): %v", err)
	}
	if first.Generation != 1 || first.State != impl.KeyActive {
		t.Fatalf("first Rotate = %+v, want active generation 1", first)
	}
	clock.Advance(5 * time.Second)
	second, err := r.Rotate("k-two", []byte("two"))
	if err != nil {
		t.Fatalf("Rotate(k-two): %v", err)
	}
	if second.KeyID != "k-two" || second.State != impl.KeyActive || second.Generation != 2 {
		t.Fatalf("second Rotate = %+v, want k-two active generation 2", second)
	}
	if got := r.Generation(); got != 2 {
		t.Fatalf("Generation = %d, want 2", got)
	}
	if got := r.Stats().Rotations; got != 2 {
		t.Fatalf("Rotations = %d, want 2", got)
	}
}

func TestRotateRejectsDuplicateKeyID(t *testing.T) {
	r := newRing(t, impl.Config{MaxKeys: 8, MaxBytes: 1 << 20, OverlapWindow: time.Minute})
	if _, err := r.Rotate("k-dup", []byte("aaaa")); err != nil {
		t.Fatalf("Rotate(k-dup): %v", err)
	}
	before, ok := r.Lookup("k-dup")
	if !ok {
		t.Fatal("Lookup(k-dup) not found after rotate")
	}
	if _, err := r.Rotate("k-dup", []byte("bbbb")); !errors.Is(err, impl.ErrKeyDuplicate) {
		t.Fatalf("second Rotate(k-dup) error = %v, want ErrKeyDuplicate", err)
	}
	after, ok := r.Lookup("k-dup")
	if !ok {
		t.Fatal("Lookup(k-dup) not found after duplicate rotate")
	}
	if after.Generation != before.Generation || after.State != before.State || after.Bytes != before.Bytes {
		t.Fatalf("duplicate rotate mutated key: before %+v after %+v", before, after)
	}
	if got := r.Generation(); got != 1 {
		t.Fatalf("Generation = %d, want 1", got)
	}
	if got := r.Stats().Rotations; got != 1 {
		t.Fatalf("Rotations = %d, want 1", got)
	}
}

func TestRotateEnforcesKeyRingCapacityAndBytes(t *testing.T) {
	full := newRing(t, impl.Config{MaxKeys: 2, MaxBytes: 64, OverlapWindow: time.Minute})
	if _, err := full.Rotate("k-one", []byte("aaaa")); err != nil {
		t.Fatalf("Rotate(k-one): %v", err)
	}
	if _, err := full.Rotate("k-two", []byte("bbbb")); err != nil {
		t.Fatalf("Rotate(k-two): %v", err)
	}
	if _, err := full.Rotate("k-three", []byte("c")); !errors.Is(err, impl.ErrBudget) {
		t.Fatalf("Rotate(k-three) error = %v, want ErrBudget for key-count cap", err)
	}
	if n := len(full.Snapshot().Keys); n != 2 {
		t.Fatalf("ring holds %d keys after rejected rotation, want 2", n)
	}

	bytes := newRing(t, impl.Config{MaxKeys: 4, MaxBytes: 8, OverlapWindow: time.Minute})
	if _, err := bytes.Rotate("b-one", []byte("aaaa")); err != nil {
		t.Fatalf("Rotate(b-one): %v", err)
	}
	if _, err := bytes.Rotate("b-two", []byte("bbbb")); err != nil {
		t.Fatalf("Rotate(b-two): %v", err)
	}
	if _, err := bytes.Rotate("b-three", []byte("c")); !errors.Is(err, impl.ErrBudget) {
		t.Fatalf("Rotate(b-three) error = %v, want ErrBudget for byte cap", err)
	}
	if n := len(bytes.Snapshot().Keys); n != 2 {
		t.Fatalf("ring holds %d keys after rejected rotation, want 2", n)
	}
	if _, err := bytes.Rotate("", []byte("x")); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Rotate(empty id) error = %v, want ErrInvalidArgument", err)
	}
	if _, err := bytes.Rotate("b-four", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Rotate(nil material) error = %v, want ErrInvalidArgument", err)
	}
}

func TestEncryptUsesOnlyActiveKey(t *testing.T) {
	clock := newFakeClock(time.Unix(1700000000, 0))
	r := newRing(t, impl.Config{MaxKeys: 8, MaxBytes: 1 << 20, OverlapWindow: time.Minute})
	if err := r.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	if _, err := r.Rotate("k-one", []byte("one")); err != nil {
		t.Fatalf("Rotate(k-one): %v", err)
	}
	first, err := r.Encrypt("k-one", []byte("payload-one"))
	if err != nil {
		t.Fatalf("Encrypt(k-one): %v", err)
	}
	if first.KeyID != "k-one" || first.Generation != 1 || len(first.Body) == 0 {
		t.Fatalf("Encrypt(k-one) = %+v, want k-one generation 1 with body", first)
	}
	clock.Advance(time.Second)
	if _, err := r.Rotate("k-two", []byte("two")); err != nil {
		t.Fatalf("Rotate(k-two): %v", err)
	}
	if _, err := r.Encrypt("k-one", []byte("payload-two")); !errors.Is(err, impl.ErrKeyNotEligible) {
		t.Fatalf("Encrypt(k-one) after demotion error = %v, want ErrKeyNotEligible", err)
	}
	second, err := r.Encrypt("k-two", []byte("payload-two"))
	if err != nil {
		t.Fatalf("Encrypt(k-two): %v", err)
	}
	if second.KeyID != "k-two" || second.Generation != 2 {
		t.Fatalf("Encrypt(k-two) = %+v, want k-two generation 2", second)
	}
	if _, err := r.Encrypt("missing", []byte("x")); !errors.Is(err, impl.ErrKeyAbsent) {
		t.Fatalf("Encrypt(missing) error = %v, want ErrKeyAbsent", err)
	}
	snap := r.Snapshot()
	active := 0
	for _, k := range snap.Keys {
		if k.State == impl.KeyActive {
			active++
		}
	}
	if active != 1 {
		t.Fatalf("ring has %d active keys, want exactly 1", active)
	}
}

func TestDecryptAcceptsActiveCipher(t *testing.T) {
	clock := newFakeClock(time.Unix(1700000000, 0))
	r := newRing(t, impl.Config{MaxKeys: 8, MaxBytes: 1 << 20, OverlapWindow: 30 * time.Second})
	if err := r.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	if _, err := r.Rotate("k-one", []byte("one")); err != nil {
		t.Fatalf("Rotate(k-one): %v", err)
	}
	cipher, err := r.Encrypt("k-one", []byte("payload-one"))
	if err != nil {
		t.Fatalf("Encrypt(k-one): %v", err)
	}
	plain, err := r.Decrypt(cipher)
	if err != nil {
		t.Fatalf("Decrypt(active cipher): %v", err)
	}
	if string(plain) != "payload-one" {
		t.Fatalf("Decrypt = %q, want %q", plain, "payload-one")
	}
	if got := r.Stats().Decrypts; got != 1 {
		t.Fatalf("Decrypts = %d, want 1", got)
	}
	info, ok := r.Lookup("k-one")
	if !ok || info.State != impl.KeyActive {
		t.Fatalf("Lookup(k-one) = %+v, %v, want active state", info, ok)
	}
}

func TestDecryptRejectsUnknownKey(t *testing.T) {
	clock := newFakeClock(time.Unix(1700000000, 0))
	r := newRing(t, impl.Config{MaxKeys: 8, MaxBytes: 1 << 20, OverlapWindow: 30 * time.Second})
	if err := r.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	if _, err := r.Rotate("k-one", []byte("one")); err != nil {
		t.Fatalf("Rotate(k-one): %v", err)
	}
	if _, err := r.Decrypt(impl.Ciphertext{KeyID: "missing", Generation: 1, Body: []byte("x")}); !errors.Is(err, impl.ErrKeyAbsent) {
		t.Fatalf("Decrypt(unknown key) error = %v, want ErrKeyAbsent", err)
	}
	if got := r.Stats().Decrypts; got != 0 {
		t.Fatalf("Decrypts = %d after rejected attempt, want 0", got)
	}
	if got := r.Stats().RetiredDecrypts; got != 0 {
		t.Fatalf("RetiredDecrypts = %d, want 0", got)
	}
}

func TestRetireMarksKey(t *testing.T) {
	clock := newFakeClock(time.Unix(1700000000, 0))
	r := newRing(t, impl.Config{MaxKeys: 8, MaxBytes: 1 << 20, OverlapWindow: 30 * time.Second})
	if err := r.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	if _, err := r.Rotate("k-one", []byte("one")); err != nil {
		t.Fatalf("Rotate(k-one): %v", err)
	}
	clock.Advance(time.Second)
	if _, err := r.Rotate("k-two", []byte("two")); err != nil {
		t.Fatalf("Rotate(k-two): %v", err)
	}
	if err := r.Retire("k-one"); err != nil {
		t.Fatalf("Retire(k-one): %v", err)
	}
	info, ok := r.Lookup("k-one")
	if !ok || info.State != impl.KeyRetired {
		t.Fatalf("Lookup(k-one) = %+v, %v, want retired state", info, ok)
	}
	if err := r.Retire("k-one"); err != nil {
		t.Fatalf("second Retire(k-one) must be idempotent, got %v", err)
	}
	if err := r.Retire("missing"); !errors.Is(err, impl.ErrKeyAbsent) {
		t.Fatalf("Retire(missing) error = %v, want ErrKeyAbsent", err)
	}
	if err := r.Retire("k-two"); !errors.Is(err, impl.ErrPrimaryProtected) {
		t.Fatalf("Retire(active) error = %v, want ErrPrimaryProtected", err)
	}
	if got := r.Stats().Retires; got != 1 {
		t.Fatalf("Retires = %d, want 1", got)
	}
}

func TestVerifyReportsKeyState(t *testing.T) {
	clock := newFakeClock(time.Unix(1700000000, 0))
	r := newRing(t, impl.Config{MaxKeys: 8, MaxBytes: 1 << 20, OverlapWindow: 30 * time.Second})
	if err := r.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	if _, err := r.Rotate("k-one", []byte("one")); err != nil {
		t.Fatalf("Rotate(k-one): %v", err)
	}
	if err := r.Verify("k-one"); err != nil {
		t.Fatalf("Verify(active): %v", err)
	}
	clock.Advance(time.Second)
	if _, err := r.Rotate("k-two", []byte("two")); err != nil {
		t.Fatalf("Rotate(k-two): %v", err)
	}
	if err := r.Verify("k-one"); err != nil {
		t.Fatalf("Verify(overlap): %v", err)
	}
	if err := r.Verify("k-two"); err != nil {
		t.Fatalf("Verify(new active): %v", err)
	}
	if err := r.Verify("missing"); !errors.Is(err, impl.ErrKeyAbsent) {
		t.Fatalf("Verify(missing) error = %v, want ErrKeyAbsent", err)
	}
	clock.Advance(31 * time.Second)
	if err := r.Verify("k-one"); !errors.Is(err, impl.ErrKeyDecommissioned) {
		t.Fatalf("Verify(elapsed overlap) error = %v, want ErrKeyDecommissioned", err)
	}
}

func TestClockAdvance(t *testing.T) {
	clock := newFakeClock(time.Unix(1700000000, 0))
	r := newRing(t, impl.Config{MaxKeys: 8, MaxBytes: 1 << 20, OverlapWindow: 30 * time.Second})
	if err := r.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	if _, err := r.Rotate("k-one", []byte("one")); err != nil {
		t.Fatalf("Rotate(k-one): %v", err)
	}
	clock.Advance(5 * time.Second)
	if _, err := r.Rotate("k-two", []byte("two")); err != nil {
		t.Fatalf("Rotate(k-two): %v", err)
	}
	clock.Advance(31 * time.Second)
	info, ok := r.Lookup("k-one")
	if !ok || info.State != impl.KeyRetired {
		t.Fatalf("Lookup(k-one) after clock advance = %+v, %v, want retired", info, ok)
	}
}

func TestReencryptMovesCiphertextToActiveKey(t *testing.T) {
	clock := newFakeClock(time.Unix(1700000000, 0))
	r := newRing(t, impl.Config{MaxKeys: 8, MaxBytes: 1 << 20, OverlapWindow: time.Minute})
	if err := r.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	if _, err := r.Rotate("k-one", []byte("one")); err != nil {
		t.Fatalf("Rotate(k-one): %v", err)
	}
	cipher, err := r.Encrypt("k-one", []byte("payload-one"))
	if err != nil {
		t.Fatalf("Encrypt(k-one): %v", err)
	}
	clock.Advance(5 * time.Second)
	if _, err := r.Rotate("k-two", []byte("two")); err != nil {
		t.Fatalf("Rotate(k-two): %v", err)
	}
	moved, err := r.Reencrypt(cipher)
	if err != nil {
		t.Fatalf("Reencrypt: %v", err)
	}
	if moved.KeyID != "k-two" || moved.Generation != 2 {
		t.Fatalf("Reencrypt = %+v, want k-two generation 2", moved)
	}
	plain, err := r.Decrypt(moved)
	if err != nil {
		t.Fatalf("Decrypt(reencrypted): %v", err)
	}
	if string(plain) != "payload-one" {
		t.Fatalf("Decrypt(reencrypted) = %q, want %q", plain, "payload-one")
	}
	if got := r.Stats().Reencrypts; got != 1 {
		t.Fatalf("Reencrypts = %d, want 1", got)
	}
	if err := r.Retire("k-one"); err != nil {
		t.Fatalf("Retire(k-one): %v", err)
	}
	if _, err := r.Reencrypt(cipher); !errors.Is(err, impl.ErrKeyDecommissioned) {
		t.Fatalf("Reencrypt after retire error = %v, want ErrKeyDecommissioned", err)
	}
}

func TestRestoreAcceptsValidSnapshotAndRejectsMalformed(t *testing.T) {
	base := time.Unix(1700000000, 0)
	clock := newFakeClock(base)
	r := newRing(t, impl.Config{MaxKeys: 8, MaxBytes: 1 << 20, OverlapWindow: time.Minute})
	if err := r.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	if _, err := r.Rotate("k-one", []byte("aaaa")); err != nil {
		t.Fatalf("Rotate(k-one): %v", err)
	}
	clock.Advance(5 * time.Second)
	if _, err := r.Rotate("k-two", []byte("bbbb")); err != nil {
		t.Fatalf("Rotate(k-two): %v", err)
	}
	snap := r.Snapshot()
	if snap.Generation != 2 || snap.ActiveKeyID != "k-two" || len(snap.Keys) != 2 {
		t.Fatalf("Snapshot = %+v, want generation 2, active k-two, 2 keys", snap)
	}
	if snap.Keys[0].KeyID != "k-one" || snap.Keys[1].KeyID != "k-two" {
		t.Fatalf("Snapshot keys = [%q %q], want effective-instant order k-one,k-two", snap.Keys[0].KeyID, snap.Keys[1].KeyID)
	}
	snap.Keys[0].KeyID = "tampered"
	if got, ok := r.Lookup("k-one"); !ok || got.KeyID != "k-one" {
		t.Fatalf("snapshot mutation leaked into ring: %+v, %v", got, ok)
	}

	restored := newRing(t, impl.Config{MaxKeys: 8, MaxBytes: 1 << 20, OverlapWindow: time.Minute})
	if err := restored.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock on restored ring: %v", err)
	}
	legal := impl.Snapshot{
		Version:     7,
		Generation:  2,
		ActiveKeyID: "k-two",
		Keys: []impl.SnapshotKey{
			{KeyID: "k-one", State: impl.KeyOverlap, Generation: 1, EffectiveAt: base, RetireAt: base.Add(65 * time.Second), Bytes: 4},
			{KeyID: "k-two", State: impl.KeyActive, Generation: 2, EffectiveAt: base.Add(5 * time.Second), Bytes: 4},
		},
	}
	if err := restored.Restore(legal); err != nil {
		t.Fatalf("Restore(legal): %v", err)
	}
	if got := restored.Generation(); got != 2 {
		t.Fatalf("Generation after restore = %d, want 2", got)
	}
	if info, ok := restored.Lookup("k-one"); !ok || info.State != impl.KeyOverlap {
		t.Fatalf("Lookup(k-one) after restore = %+v, %v, want overlap", info, ok)
	}
	if err := restored.Verify("k-one"); err != nil {
		t.Fatalf("Verify(k-one) after restore: %v", err)
	}
	if info, ok := restored.Lookup("k-two"); !ok || info.State != impl.KeyActive {
		t.Fatalf("Lookup(k-two) after restore = %+v, %v, want active", info, ok)
	}

	overlapKey := func(mutate func(*impl.SnapshotKey)) impl.SnapshotKey {
		k := impl.SnapshotKey{KeyID: "k-one", State: impl.KeyOverlap, Generation: 1, EffectiveAt: base, RetireAt: base.Add(65 * time.Second), Bytes: 4}
		mutate(&k)
		return k
	}
	activeKey := impl.SnapshotKey{KeyID: "k-two", State: impl.KeyActive, Generation: 2, EffectiveAt: base.Add(5 * time.Second), Bytes: 4}
	bad := []impl.Snapshot{
		{
			Generation: 2, ActiveKeyID: "k-two",
			Keys: []impl.SnapshotKey{
				overlapKey(func(*impl.SnapshotKey) {}),
				{KeyID: "k-one", State: impl.KeyActive, Generation: 2, EffectiveAt: base.Add(5 * time.Second), Bytes: 4},
			},
		},
		{
			Generation: 2, ActiveKeyID: "k-two",
			Keys: []impl.SnapshotKey{
				activeKey,
				{KeyID: "k-one", State: impl.KeyActive, Generation: 1, EffectiveAt: base, Bytes: 4},
			},
		},
		{
			Generation: 2, ActiveKeyID: "k-two",
			Keys: []impl.SnapshotKey{
				overlapKey(func(k *impl.SnapshotKey) {
					k.EffectiveAt = base.Add(time.Minute)
					k.RetireAt = base
				}),
				activeKey,
			},
		},
		{
			Generation: 2, ActiveKeyID: "k-two",
			Keys: []impl.SnapshotKey{
				overlapKey(func(k *impl.SnapshotKey) {
					k.EffectiveAt = base.Add(-time.Minute)
					k.RetireAt = base.Add(-time.Second)
				}),
				activeKey,
			},
		},
		{
			Generation: 1, ActiveKeyID: "k-two",
			Keys: []impl.SnapshotKey{
				overlapKey(func(*impl.SnapshotKey) {}),
				activeKey,
			},
		},
	}
	for i, s := range bad {
		if err := restored.Restore(s); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(bad[%d]) error = %v, want ErrBadSnapshot", i, err)
		}
	}
	if info, ok := restored.Lookup("k-two"); !ok || info.State != impl.KeyActive || info.Generation != 2 {
		t.Fatalf("ring mutated by rejected restores: %+v, %v", info, ok)
	}
	if got := restored.Stats().Restores; got != 1 {
		t.Fatalf("Restores = %d, want 1 (only the legal snapshot)", got)
	}
}

func TestConcurrentRotateDoesNotPanic(t *testing.T) {
	clock := newFakeClock(time.Unix(1700000000, 0))
	r := newRing(t, impl.Config{MaxKeys: 64, MaxBytes: 1 << 20, OverlapWindow: time.Minute})
	if err := r.SetClock(clock.Now); err != nil {
		t.Fatalf("SetClock: %v", err)
	}
	const rotations = 32
	var wg sync.WaitGroup
	errs := make([]error, rotations)
	for i := 0; i < rotations; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = r.Rotate(fmt.Sprintf("k-%02d", i), []byte("material"))
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent Rotate %d: %v", i, err)
		}
	}
}
