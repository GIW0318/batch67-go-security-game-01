package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-image-signature-cache"
)

func imageTestConfig() impl.Config {
	return impl.Config{
		MaxImages:             8,
		MaxSignaturesPerImage: 4,
		MaxSignerBytes:        32,
		ImageRetention:        1,
	}
}

func mustAddSignature(t *testing.T, c *impl.ImageSignatureCache, digest, imageRef, signer, signature string) impl.SignatureRecord {
	t.Helper()
	record, err := c.AddSignature(impl.SignatureSpec{
		Digest:    digest,
		ImageRef:  imageRef,
		Signer:    signer,
		Signature: signature,
	})
	if err != nil {
		t.Fatalf("AddSignature(%q, %q): %v", digest, signer, err)
	}
	return record
}

func TestConfigureRejectsDegenerateBounds(t *testing.T) {
	c := impl.NewImageSignatureCache(imageTestConfig())
	if err := c.Configure(impl.Config{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := c.Config(); got != imageTestConfig() {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesImageAndSignatureCaps(t *testing.T) {
	cfg := impl.Config{
		MaxImages:             1,
		MaxSignaturesPerImage: 1,
		MaxSignerBytes:        8,
		ImageRetention:        1,
	}
	c := impl.NewImageSignatureCache(imageTestConfig())
	if err := c.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := c.Config(); got != cfg {
		t.Fatalf("Config after configure = %+v, want %+v", got, cfg)
	}
	mustAddSignature(t, c, "digest-one", "registry/app:one", "alice", "sig-alice")
	if _, err := c.AddSignature(impl.SignatureSpec{Digest: "digest-one", ImageRef: "registry/app:one", Signer: "bob", Signature: "sig-bob"}); !errors.Is(err, impl.ErrSignatureCapacity) {
		t.Fatalf("over-capacity signature error = %v, want ErrSignatureCapacity", err)
	}
	if _, err := c.AddSignature(impl.SignatureSpec{Digest: "digest-two", ImageRef: "registry/app:two", Signer: "alice", Signature: "sig-alice"}); !errors.Is(err, impl.ErrImageCapacity) {
		t.Fatalf("over-capacity image error = %v, want ErrImageCapacity", err)
	}
	if got := c.ImageCount(); got != 1 {
		t.Fatalf("ImageCount = %d, want 1", got)
	}
	if got := c.SignatureCount(); got != 1 {
		t.Fatalf("SignatureCount = %d, want 1", got)
	}
	stats := c.Stats()
	if stats.Images != 1 || stats.Signatures != 1 || stats.Added != 1 {
		t.Fatalf("stats = %+v, want one image with one signature", stats)
	}
}

func TestAddSignatureCreatesDigestEntry(t *testing.T) {
	c := impl.NewImageSignatureCache(imageTestConfig())
	record := mustAddSignature(t, c, "digest-main", "registry/app:main", "alice", "sig-alice")
	if record.Digest != "digest-main" || record.ImageRef != "registry/app:main" || record.Signer != "alice" || !record.Active {
		t.Fatalf("added signature = %+v, want the recorded fields", record)
	}
	if record.Revision != 1 || record.Generation != 1 {
		t.Fatalf("added signature = %+v, want revision 1 at generation 1", record)
	}
	if !c.HasSignature("digest-main", "alice") {
		t.Fatal("HasSignature reported no live signature")
	}
	stored, ok := c.Signature("digest-main", "alice")
	if !ok || stored.Signer != "alice" || stored.Digest != "digest-main" {
		t.Fatalf("Signature = %+v/%v, want the added signature", stored, ok)
	}
	image, ok := c.Image("digest-main")
	if !ok || image.SignatureCount != 1 || image.Verified || image.Cached {
		t.Fatalf("image = %+v/%v, want one live signature and no verification", image, ok)
	}
	if got := c.ImageCount(); got != 1 {
		t.Fatalf("ImageCount = %d, want 1", got)
	}
	if got := c.SignatureCount(); got != 1 {
		t.Fatalf("SignatureCount = %d, want 1", got)
	}
	stats := c.Stats()
	if stats.Added != 1 || stats.Images != 1 || stats.Signatures != 1 {
		t.Fatalf("stats = %+v, want one added signature", stats)
	}
}

func TestVerifyCachesTrustedOutcome(t *testing.T) {
	c := impl.NewImageSignatureCache(imageTestConfig())
	mustAddSignature(t, c, "digest-verify", "registry/app:verify", "alice", "sig-alice")
	verification, err := c.Verify("digest-verify")
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !verification.Trusted || verification.Digest != "digest-verify" || verification.SignerCount != 1 {
		t.Fatalf("verification = %+v, want a trusted digest with one signer", verification)
	}
	if verification.Revision != 1 || verification.Generation != 1 {
		t.Fatalf("verification = %+v, want revision 1 at generation 1", verification)
	}
	cached, ok := c.Verification("digest-verify")
	if !ok || !cached.Trusted {
		t.Fatalf("Verification = %+v/%v, want the cached trusted outcome", cached, ok)
	}
	image, ok := c.Image("digest-verify")
	if !ok || !image.Verified || !image.Cached {
		t.Fatalf("image after verification = %+v/%v, want a verified cached image", image, ok)
	}
	if got := c.CachedDigestCount(); got != 1 {
		t.Fatalf("CachedDigestCount = %d, want 1", got)
	}
	if got := c.VerifiedImageCount(); got != 1 {
		t.Fatalf("VerifiedImageCount = %d, want 1", got)
	}
	again, err := c.Verify("digest-verify")
	if err != nil {
		t.Fatalf("Verify(cached): %v", err)
	}
	if !again.Trusted || again.Revision != 1 {
		t.Fatalf("cached verification = %+v, want the first outcome", again)
	}
	stats := c.Stats()
	if stats.Verifications != 2 || stats.Computations != 1 || stats.CacheHits != 1 {
		t.Fatalf("stats = %+v, want one computation and one cache hit", stats)
	}
}

func TestVerifyWithoutActiveSignatureIsUntrusted(t *testing.T) {
	c := impl.NewImageSignatureCache(imageTestConfig())
	mustAddSignature(t, c, "digest-empty", "registry/app:empty", "alice", "sig-alice")
	if _, err := c.RevokeSignature("digest-empty", "alice"); err != nil {
		t.Fatalf("RevokeSignature: %v", err)
	}
	verification, err := c.Verify("digest-empty")
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if verification.Trusted || verification.SignerCount != 0 || verification.Reason == "" {
		t.Fatalf("verification = %+v, want an untrusted digest with a reason", verification)
	}
	image, ok := c.Image("digest-empty")
	if !ok || image.SignatureCount != 0 || image.Verified || !image.Cached {
		t.Fatalf("image = %+v/%v, want an empty cached image without trust", image, ok)
	}
	if got := c.CachedDigestCount(); got != 1 {
		t.Fatalf("CachedDigestCount = %d, want 1", got)
	}
	if got := c.VerifiedImageCount(); got != 0 {
		t.Fatalf("VerifiedImageCount = %d, want 0", got)
	}
	stats := c.Stats()
	if stats.Computations != 1 || stats.Verifications != 1 || stats.Revoked != 1 {
		t.Fatalf("stats = %+v, want one untrusted computation after one revocation", stats)
	}
}

func TestRevokeSignatureInvalidatesCachedOutcome(t *testing.T) {
	c := impl.NewImageSignatureCache(imageTestConfig())
	mustAddSignature(t, c, "digest-revoke", "registry/app:revoke", "alice", "sig-alice")
	if _, err := c.Verify("digest-revoke"); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got := c.CachedDigestCount(); got != 1 {
		t.Fatalf("CachedDigestCount before revocation = %d, want 1", got)
	}
	revoked, err := c.RevokeSignature("digest-revoke", "alice")
	if err != nil {
		t.Fatalf("RevokeSignature: %v", err)
	}
	if revoked.Active || revoked.Revision != 2 {
		t.Fatalf("revoked signature = %+v, want an inactive record at revision 2", revoked)
	}
	if c.HasSignature("digest-revoke", "alice") {
		t.Fatal("revoked signature is still reported as live")
	}
	stored, ok := c.Signature("digest-revoke", "alice")
	if !ok || stored.Active {
		t.Fatalf("Signature after revocation = %+v/%v, want the inactive record", stored, ok)
	}
	if _, ok := c.Verification("digest-revoke"); ok {
		t.Fatal("revocation left the cached outcome in place")
	}
	if got := c.CachedDigestCount(); got != 0 {
		t.Fatalf("CachedDigestCount after revocation = %d, want 0", got)
	}
	image, ok := c.Image("digest-revoke")
	if !ok || image.SignatureCount != 0 || image.Verified || image.Cached {
		t.Fatalf("image after revocation = %+v/%v, want no live signature or cache", image, ok)
	}
	if _, err := c.RevokeSignature("digest-revoke", "alice"); !errors.Is(err, impl.ErrSignatureNotFound) {
		t.Fatalf("repeated revocation error = %v, want ErrSignatureNotFound", err)
	}
	stats := c.Stats()
	if stats.Revoked != 1 || stats.Invalidations != 1 || stats.Signatures != 0 {
		t.Fatalf("stats = %+v, want one revocation and one invalidation", stats)
	}
}

func TestRejectEmptyDuplicateAndUnknownInputs(t *testing.T) {
	c := impl.NewImageSignatureCache(imageTestConfig())
	if _, err := c.AddSignature(impl.SignatureSpec{ImageRef: "registry/app:one", Signer: "alice", Signature: "sig"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty digest error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.AddSignature(impl.SignatureSpec{Digest: "digest-one", Signer: "alice", Signature: "sig"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty image reference error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.AddSignature(impl.SignatureSpec{Digest: "digest-one", ImageRef: "registry/app:one", Signature: "sig"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty signer error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.AddSignature(impl.SignatureSpec{Digest: "digest-one", ImageRef: "registry/app:one", Signer: "alice"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty signature error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.AddSignature(impl.SignatureSpec{Digest: "digest-one", ImageRef: "registry/app:one", Signer: "signer-identifier-that-is-far-too-long", Signature: "sig"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("oversized signer error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.Verify(""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty verify digest error = %v, want ErrInvalidArgument", err)
	}
	if _, err := c.Verify("digest-missing"); !errors.Is(err, impl.ErrImageNotFound) {
		t.Fatalf("unknown verify digest error = %v, want ErrImageNotFound", err)
	}
	mustAddSignature(t, c, "digest-one", "registry/app:one", "alice", "sig-alice")
	if _, err := c.AddSignature(impl.SignatureSpec{Digest: "digest-one", ImageRef: "registry/app:one", Signer: "alice", Signature: "sig-other"}); !errors.Is(err, impl.ErrSignatureExists) {
		t.Fatalf("duplicate signature error = %v, want ErrSignatureExists", err)
	}
	if _, err := c.AddSignature(impl.SignatureSpec{Digest: "digest-one", ImageRef: "registry/app:other", Signer: "bob", Signature: "sig-bob"}); !errors.Is(err, impl.ErrImageConflict) {
		t.Fatalf("conflicting image reference error = %v, want ErrImageConflict", err)
	}
	if _, err := c.RevokeSignature("digest-missing", "alice"); !errors.Is(err, impl.ErrImageNotFound) {
		t.Fatalf("unknown revoke digest error = %v, want ErrImageNotFound", err)
	}
	if _, err := c.RevokeSignature("digest-one", "bob"); !errors.Is(err, impl.ErrSignatureNotFound) {
		t.Fatalf("unknown revoke signer error = %v, want ErrSignatureNotFound", err)
	}
	if err := c.InvalidateVerification("digest-missing"); !errors.Is(err, impl.ErrImageNotFound) {
		t.Fatalf("unknown invalidation error = %v, want ErrImageNotFound", err)
	}
	if err := c.InvalidateVerification("digest-one"); err != nil {
		t.Fatalf("InvalidateVerification without a cached outcome: %v", err)
	}
	if got := c.ImageCount(); got != 1 {
		t.Fatalf("ImageCount after rejected inputs = %d, want 1", got)
	}
	if got := c.SignatureCount(); got != 1 {
		t.Fatalf("SignatureCount after rejected inputs = %d, want 1", got)
	}
	stats := c.Stats()
	if stats.Added != 1 || stats.Revoked != 0 || stats.Images != 1 || stats.Signatures != 1 {
		t.Fatalf("stats = %+v, want one added signature", stats)
	}
}

func TestImageCapacityReleasesAfterCompaction(t *testing.T) {
	cfg := imageTestConfig()
	cfg.MaxImages = 2
	c := impl.NewImageSignatureCache(cfg)
	mustAddSignature(t, c, "digest-cap-one", "registry/app:one", "alice", "sig-one")
	mustAddSignature(t, c, "digest-cap-two", "registry/app:two", "bob", "sig-two")
	if _, err := c.AddSignature(impl.SignatureSpec{Digest: "digest-cap-three", ImageRef: "registry/app:three", Signer: "carol", Signature: "sig-three"}); !errors.Is(err, impl.ErrImageCapacity) {
		t.Fatalf("over-capacity image error = %v, want ErrImageCapacity", err)
	}
	if _, err := c.RevokeSignature("digest-cap-one", "alice"); err != nil {
		t.Fatalf("RevokeSignature: %v", err)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact at the retention boundary: %v", err)
	}
	if report.ReclaimedSignatures != 0 || report.ReclaimedImages != 0 || report.RemainingImages != 2 || report.Generation != 2 {
		t.Fatalf("compaction report at the boundary = %+v, want nothing reclaimed", report)
	}
	if got := c.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = c.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedSignatures != 1 || report.ReclaimedImages != 1 || report.RemainingImages != 1 || report.Generation != 3 {
		t.Fatalf("compaction report past the window = %+v, want the empty image reclaimed", report)
	}
	if _, ok := c.Image("digest-cap-one"); ok {
		t.Fatal("reclaimed image is still stored")
	}
	mustAddSignature(t, c, "digest-cap-three", "registry/app:three", "carol", "sig-three")
	if got := c.ImageCount(); got != 2 {
		t.Fatalf("ImageCount after reuse = %d, want 2", got)
	}
	stats := c.Stats()
	if stats.Compactions != 2 || stats.ReclaimedSignatures != 1 || stats.ReclaimedImages != 1 || stats.Added != 3 {
		t.Fatalf("stats = %+v, want two compactions and three added signatures", stats)
	}
	if last := c.LastCompaction(); last.ReclaimedImages != 1 || last.Generation != 3 {
		t.Fatalf("LastCompaction = %+v, want the latest pass", last)
	}
}

func TestSignatureCapacityPerImage(t *testing.T) {
	cfg := imageTestConfig()
	cfg.MaxSignaturesPerImage = 2
	c := impl.NewImageSignatureCache(cfg)
	mustAddSignature(t, c, "digest-sig", "registry/app:sig", "alice", "sig-alice")
	mustAddSignature(t, c, "digest-sig", "registry/app:sig", "bob", "sig-bob")
	if _, err := c.AddSignature(impl.SignatureSpec{Digest: "digest-sig", ImageRef: "registry/app:sig", Signer: "carol", Signature: "sig-carol"}); !errors.Is(err, impl.ErrSignatureCapacity) {
		t.Fatalf("over-capacity signature error = %v, want ErrSignatureCapacity", err)
	}
	if _, err := c.RevokeSignature("digest-sig", "bob"); err != nil {
		t.Fatalf("RevokeSignature: %v", err)
	}
	mustAddSignature(t, c, "digest-sig", "registry/app:sig", "carol", "sig-carol")
	if _, err := c.AddSignature(impl.SignatureSpec{Digest: "digest-sig", ImageRef: "registry/app:sig", Signer: "dave", Signature: "sig-dave"}); !errors.Is(err, impl.ErrSignatureCapacity) {
		t.Fatalf("over-capacity after replacement error = %v, want ErrSignatureCapacity", err)
	}
	if got := c.SignatureCount(); got != 2 {
		t.Fatalf("SignatureCount = %d, want 2", got)
	}
	image, ok := c.Image("digest-sig")
	if !ok || image.SignatureCount != 2 {
		t.Fatalf("image = %+v/%v, want two live signatures", image, ok)
	}
	stats := c.Stats()
	if stats.Added != 3 || stats.Revoked != 1 || stats.Signatures != 2 {
		t.Fatalf("stats = %+v, want three additions and one revocation", stats)
	}
}

func TestAddSignatureRejectsImageReferenceConflict(t *testing.T) {
	c := impl.NewImageSignatureCache(imageTestConfig())
	mustAddSignature(t, c, "digest-conflict", "registry/app:one", "alice", "sig-alice")
	if _, err := c.AddSignature(impl.SignatureSpec{Digest: "digest-conflict", ImageRef: "registry/app:two", Signer: "bob", Signature: "sig-bob"}); !errors.Is(err, impl.ErrImageConflict) {
		t.Fatalf("conflicting image reference error = %v, want ErrImageConflict", err)
	}
	added := mustAddSignature(t, c, "digest-conflict", "registry/app:one", "bob", "sig-bob")
	if added.ImageRef != "registry/app:one" || added.Revision != 2 {
		t.Fatalf("added signature = %+v, want the existing image reference at revision 2", added)
	}
	if got := c.SignatureCount(); got != 2 {
		t.Fatalf("SignatureCount = %d, want 2", got)
	}
	stats := c.Stats()
	if stats.Added != 2 || stats.Images != 1 || stats.Signatures != 2 {
		t.Fatalf("stats = %+v, want one image with two signatures", stats)
	}
}

func TestSignaturesAndImagesAreOrdered(t *testing.T) {
	c := impl.NewImageSignatureCache(imageTestConfig())
	mustAddSignature(t, c, "digest-b", "registry/app:b", "bob", "sig-bob")
	mustAddSignature(t, c, "digest-a", "registry/app:a", "carol", "sig-carol")
	mustAddSignature(t, c, "digest-a", "registry/app:a", "alice", "sig-alice")
	signatures := c.Signatures("digest-a")
	if len(signatures) != 2 || signatures[0].Signer != "alice" || signatures[1].Signer != "carol" {
		t.Fatalf("Signatures = %+v, want signer order", signatures)
	}
	images := c.Images()
	if len(images) != 2 || images[0].Digest != "digest-a" || images[1].Digest != "digest-b" {
		t.Fatalf("Images = %+v, want digest order", images)
	}
	if got := c.SignatureCount(); got != 3 {
		t.Fatalf("SignatureCount = %d, want 3", got)
	}
	if got := c.ImageCount(); got != 2 {
		t.Fatalf("ImageCount = %d, want 2", got)
	}
	stats := c.Stats()
	if stats.Added != 3 || stats.Revision != 3 {
		t.Fatalf("stats = %+v, want three additions at revision 3", stats)
	}
}

func TestCompactReclaimsRevokedSignaturesAndEmptyImages(t *testing.T) {
	c := impl.NewImageSignatureCache(imageTestConfig())
	mustAddSignature(t, c, "digest-compact", "registry/app:compact", "alice", "sig-alice")
	mustAddSignature(t, c, "digest-compact", "registry/app:compact", "bob", "sig-bob")
	if _, err := c.RevokeSignature("digest-compact", "alice"); err != nil {
		t.Fatalf("RevokeSignature(alice): %v", err)
	}
	if _, err := c.RevokeSignature("digest-compact", "bob"); err != nil {
		t.Fatalf("RevokeSignature(bob): %v", err)
	}
	if got := c.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := c.Compact()
	if err != nil {
		t.Fatalf("Compact at the retention boundary: %v", err)
	}
	if report.ReclaimedSignatures != 0 || report.ReclaimedImages != 0 || report.RemainingImages != 1 || report.Generation != 2 {
		t.Fatalf("compaction report at the boundary = %+v, want nothing reclaimed", report)
	}
	if got := c.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = c.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedSignatures != 2 || report.ReclaimedImages != 1 || report.RemainingImages != 0 || report.Generation != 3 {
		t.Fatalf("compaction report past the window = %+v, want both signatures and the image reclaimed", report)
	}
	if _, ok := c.Image("digest-compact"); ok {
		t.Fatal("reclaimed image is still stored")
	}
	if got := c.ImageCount(); got != 0 {
		t.Fatalf("ImageCount after compaction = %d, want 0", got)
	}
	stats := c.Stats()
	if stats.Compactions != 2 || stats.ReclaimedSignatures != 2 || stats.ReclaimedImages != 1 || stats.Signatures != 0 {
		t.Fatalf("stats = %+v, want two reclaimed signatures and one reclaimed image", stats)
	}
}

func TestSnapshotRestorePreservesCache(t *testing.T) {
	c := impl.NewImageSignatureCache(imageTestConfig())
	mustAddSignature(t, c, "digest-snap-one", "registry/app:one", "alice", "sig-alice")
	mustAddSignature(t, c, "digest-snap-two", "registry/app:two", "bob", "sig-bob")
	if _, err := c.Verify("digest-snap-one"); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if _, err := c.RevokeSignature("digest-snap-two", "bob"); err != nil {
		t.Fatalf("RevokeSignature: %v", err)
	}
	data, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewImageSignatureCache(imageTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.ImageCount(); got != 2 {
		t.Fatalf("restored ImageCount = %d, want 2", got)
	}
	if got := restored.SignatureCount(); got != 1 {
		t.Fatalf("restored SignatureCount = %d, want 1", got)
	}
	if got := restored.CachedDigestCount(); got != 1 {
		t.Fatalf("restored CachedDigestCount = %d, want 1", got)
	}
	cached, ok := restored.Verification("digest-snap-one")
	if !ok || !cached.Trusted {
		t.Fatalf("restored verification = %+v/%v, want the trusted outcome", cached, ok)
	}
	one, ok := restored.Image("digest-snap-one")
	if !ok || one.SignatureCount != 1 || !one.Verified || !one.Cached {
		t.Fatalf("restored image one = %+v/%v, want a verified cached image", one, ok)
	}
	two, ok := restored.Image("digest-snap-two")
	if !ok || two.SignatureCount != 0 || two.Verified || two.Cached {
		t.Fatalf("restored image two = %+v/%v, want an empty image without cache", two, ok)
	}
	added, err := restored.AddSignature(impl.SignatureSpec{Digest: "digest-snap-three", ImageRef: "registry/app:three", Signer: "carol", Signature: "sig-carol"})
	if err != nil {
		t.Fatalf("AddSignature after restore: %v", err)
	}
	if added.Revision != 4 || added.Generation != 1 {
		t.Fatalf("added signature after restore = %+v, want revision 4 at generation 1", added)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.ImageCount(); got != 3 {
		t.Fatalf("ImageCount after rejected restore = %d, want 3", got)
	}
	if got := restored.Revision(); got != 4 {
		t.Fatalf("Revision after rejected restore = %d, want 4", got)
	}
	stats := restored.Stats()
	if stats.Added != 3 || stats.Revoked != 1 || stats.Verifications != 1 || stats.Computations != 1 {
		t.Fatalf("restored stats = %+v, want the snapshotted counters plus one addition", stats)
	}
}

func TestConcurrentVerifyDistinctDigests(t *testing.T) {
	c := impl.NewImageSignatureCache(imageTestConfig())
	const workerCount = 8
	for i := 0; i < workerCount; i++ {
		mustAddSignature(t, c, fmt.Sprintf("digest-concurrent-%02d", i), fmt.Sprintf("registry/app:%02d", i), fmt.Sprintf("signer-%02d", i), fmt.Sprintf("sig-%02d", i))
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	failures := make(chan error, workerCount)
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			record, err := c.Verify(fmt.Sprintf("digest-concurrent-%02d", index))
			if err != nil {
				failures <- fmt.Errorf("Verify(%d): %w", index, err)
				return
			}
			if !record.Trusted || record.SignerCount != 1 {
				failures <- fmt.Errorf("verification %d = %+v", index, record)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent verification: %v", err)
	}
	if got := c.CachedDigestCount(); got != workerCount {
		t.Fatalf("CachedDigestCount = %d, want %d", got, workerCount)
	}
	if got := c.VerifiedImageCount(); got != workerCount {
		t.Fatalf("VerifiedImageCount = %d, want %d", got, workerCount)
	}
	stats := c.Stats()
	if stats.Verifications != workerCount || stats.Computations != workerCount || stats.CacheHits != 0 {
		t.Fatalf("stats = %+v, want %d computed verifications", stats, workerCount)
	}
}

func TestInvalidateVerificationForcesRecomputation(t *testing.T) {
	c := impl.NewImageSignatureCache(imageTestConfig())
	mustAddSignature(t, c, "digest-invalidate", "registry/app:invalidate", "alice", "sig-alice")
	if _, err := c.Verify("digest-invalidate"); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got := c.CachedDigestCount(); got != 1 {
		t.Fatalf("CachedDigestCount before invalidation = %d, want 1", got)
	}
	if err := c.InvalidateVerification("digest-invalidate"); err != nil {
		t.Fatalf("InvalidateVerification: %v", err)
	}
	if _, ok := c.Verification("digest-invalidate"); ok {
		t.Fatal("invalidated digest still reports a cached outcome")
	}
	if got := c.CachedDigestCount(); got != 0 {
		t.Fatalf("CachedDigestCount after invalidation = %d, want 0", got)
	}
	image, ok := c.Image("digest-invalidate")
	if !ok || image.Verified || image.Cached {
		t.Fatalf("image after invalidation = %+v/%v, want no verified cache", image, ok)
	}
	recomputed, err := c.Verify("digest-invalidate")
	if err != nil {
		t.Fatalf("Verify after invalidation: %v", err)
	}
	if !recomputed.Trusted {
		t.Fatalf("recomputed verification = %+v, want a trusted outcome", recomputed)
	}
	stats := c.Stats()
	if stats.Invalidations != 1 || stats.Verifications != 2 || stats.Computations != 2 || stats.CacheHits != 0 {
		t.Fatalf("stats = %+v, want two computations around one invalidation", stats)
	}
}
