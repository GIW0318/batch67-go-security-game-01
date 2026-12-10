package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch67-go-security-image-sbom-attach"
)

func sbomAttachTestConfig() impl.Config {
	return impl.Config{
		MaxImages:             8,
		MaxComponentsPerImage: 4,
		MaxComponentLinks:     16,
		MaxUniqueComponents:   16,
		RetentionGenerations:  1,
	}
}

func mustRegisterImage(t *testing.T, l *impl.ImageSBOMAttachLedger, imageID, repository, digest string) impl.ImageRecord {
	t.Helper()
	record, err := l.RegisterImage(impl.ImageSpec{ImageID: imageID, Repository: repository, Digest: digest})
	if err != nil {
		t.Fatalf("RegisterImage(%q): %v", imageID, err)
	}
	return record
}

func mustAttachSBOM(t *testing.T, l *impl.ImageSBOMAttachLedger, imageID string, components ...impl.ComponentSpec) impl.ImageRecord {
	t.Helper()
	record, err := l.AttachSBOM(imageID, components)
	if err != nil {
		t.Fatalf("AttachSBOM(%q): %v", imageID, err)
	}
	return record
}

func TestConfigureRejectsDegenerateBounds(t *testing.T) {
	l := impl.NewImageSBOMAttachLedger(sbomAttachTestConfig())
	if err := l.Configure(impl.Config{}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("Configure(empty) error = %v, want ErrInvalidArgument", err)
	}
	if got := l.Config(); got != sbomAttachTestConfig() {
		t.Fatalf("Config after rejected configure = %+v, want the original bounds", got)
	}
}

func TestConfigureAppliesTighterCaps(t *testing.T) {
	cfg := impl.Config{
		MaxImages:             3,
		MaxComponentsPerImage: 2,
		MaxComponentLinks:     4,
		MaxUniqueComponents:   3,
		RetentionGenerations:  1,
	}
	l := impl.NewImageSBOMAttachLedger(sbomAttachTestConfig())
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure(valid): %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config after configure = %+v, want %+v", got, cfg)
	}
	mustRegisterImage(t, l, "image-one", "registry/app", "sha256:one")
	mustRegisterImage(t, l, "image-two", "registry/app", "sha256:two")
	mustRegisterImage(t, l, "image-three", "registry/other", "sha256:three")
	if _, err := l.RegisterImage(impl.ImageSpec{ImageID: "image-four", Repository: "registry/app", Digest: "sha256:four"}); !errors.Is(err, impl.ErrImageCapacity) {
		t.Fatalf("over-capacity image error = %v, want ErrImageCapacity", err)
	}
	mustAttachSBOM(t, l, "image-one",
		impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"},
		impl.ComponentSpec{Name: "beta", Version: "1.0.0", License: "MIT"},
	)
	mustAttachSBOM(t, l, "image-two", impl.ComponentSpec{Name: "gamma", Version: "1.0.0", License: "MIT"})
	mustAttachSBOM(t, l, "image-three", impl.ComponentSpec{Name: "gamma", Version: "1.0.0", License: "MIT"})
	if _, err := l.AttachSBOM("image-three", []impl.ComponentSpec{{Name: "alpha", Version: "1.0.0", License: "MIT"}}); !errors.Is(err, impl.ErrSBOMAttached) {
		t.Fatalf("duplicate attach error = %v, want ErrSBOMAttached", err)
	}
	if _, err := l.DetachSBOM("image-three"); err != nil {
		t.Fatalf("DetachSBOM: %v", err)
	}
	if _, err := l.AttachSBOM("image-three", []impl.ComponentSpec{{Name: "delta", Version: "1.0.0", License: "MIT"}}); !errors.Is(err, impl.ErrComponentCapacity) {
		t.Fatalf("over-capacity unique component error = %v, want ErrComponentCapacity", err)
	}
	if got := l.ImageCount(); got != 3 {
		t.Fatalf("ImageCount = %d, want 3", got)
	}
	if got := l.UniqueComponentCount(); got != 3 {
		t.Fatalf("UniqueComponentCount = %d, want 3", got)
	}
	if got := l.ComponentLinkCount(); got != 3 {
		t.Fatalf("ComponentLinkCount = %d, want 3", got)
	}
	if got := l.RepositoryCount(); got != 2 {
		t.Fatalf("RepositoryCount = %d, want 2", got)
	}
	stats := l.Stats()
	if stats.Images != 3 || stats.PendingImages != 1 || stats.AttachedImages != 2 || stats.Repositories != 2 {
		t.Fatalf("stats = %+v, want two attached and one pending image over two repositories", stats)
	}
	if stats.Components != 3 || stats.ComponentLinks != 3 || stats.RegisteredImages != 3 || stats.Attached != 3 || stats.Detached != 1 || stats.Revision != 7 {
		t.Fatalf("stats = %+v, want three registered images at revision 7", stats)
	}
}

func TestRotateGenerationStampsImagesAndComponents(t *testing.T) {
	l := impl.NewImageSBOMAttachLedger(sbomAttachTestConfig())
	first := mustRegisterImage(t, l, "image-first", "registry/app", "sha256:first")
	if first.State != impl.ImagePending || first.ComponentCount != 0 || first.Revision != 1 || first.Generation != 1 {
		t.Fatalf("first image = %+v, want a pending image at revision 1 generation 1", first)
	}
	attached := mustAttachSBOM(t, l, "image-first", impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"})
	if attached.State != impl.ImageAttached || attached.ComponentCount != 1 || attached.Revision != 2 || attached.Generation != 1 {
		t.Fatalf("first attached image = %+v, want one component at revision 2 generation 1", attached)
	}
	if got := l.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	if got := l.Generation(); got != 2 {
		t.Fatalf("Generation = %d, want 2", got)
	}
	second := mustRegisterImage(t, l, "image-second", "registry/other", "sha256:second")
	if second.Revision != 3 || second.Generation != 2 {
		t.Fatalf("second image = %+v, want revision 3 at generation 2", second)
	}
	secondAttached := mustAttachSBOM(t, l, "image-second", impl.ComponentSpec{Name: "beta", Version: "1.0.0", License: "Apache-2.0"})
	if secondAttached.Revision != 4 || secondAttached.Generation != 2 || secondAttached.ComponentCount != 1 {
		t.Fatalf("second attached image = %+v, want revision 4 at generation 2", secondAttached)
	}
	stored, ok := l.Image("image-first")
	if !ok || stored.State != impl.ImageAttached || stored.Revision != 2 || stored.Generation != 1 || stored.ComponentCount != 1 {
		t.Fatalf("first image after rotation = %+v/%v, want generation 1 with one component", stored, ok)
	}
	if got := l.Revision(); got != 4 {
		t.Fatalf("Revision = %d, want 4", got)
	}
	stats := l.Stats()
	if stats.Images != 2 || stats.AttachedImages != 2 || stats.Components != 2 || stats.ComponentLinks != 2 || stats.Attached != 2 {
		t.Fatalf("stats = %+v, want two attached images with one component each", stats)
	}
	if stats.Generation != 2 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want generation 2 at revision 4", stats)
	}
}

func TestRegisterImageAndAttachSBOM(t *testing.T) {
	l := impl.NewImageSBOMAttachLedger(sbomAttachTestConfig())
	image := mustRegisterImage(t, l, "image-main", "registry/app", "sha256:main")
	if image.ImageID != "image-main" || image.Repository != "registry/app" || image.Digest != "sha256:main" {
		t.Fatalf("image = %+v, want the submitted identity", image)
	}
	if image.State != impl.ImagePending || image.ComponentCount != 0 || image.Revision != 1 || image.Generation != 1 {
		t.Fatalf("image = %+v, want a fresh pending image", image)
	}
	attached := mustAttachSBOM(t, l, "image-main", impl.ComponentSpec{Name: "lib", Version: "1.0.0", License: "MIT"})
	if attached.State != impl.ImageAttached || attached.ComponentCount != 1 || attached.Revision != 2 {
		t.Fatalf("attached image = %+v, want one component at revision 2", attached)
	}
	components := l.ComponentsOfImage("image-main")
	if len(components) != 1 || components[0].Name != "lib" || components[0].Version != "1.0.0" || components[0].License != "MIT" || components[0].ImageCount != 1 {
		t.Fatalf("ComponentsOfImage = %+v, want the attached component", components)
	}
	if got := l.ComponentImageCount("lib", "1.0.0"); got != 1 {
		t.Fatalf("ComponentImageCount = %d, want 1", got)
	}
	if got := l.ImageCount(); got != 1 {
		t.Fatalf("ImageCount = %d, want 1", got)
	}
	if got := l.UniqueComponentCount(); got != 1 {
		t.Fatalf("UniqueComponentCount = %d, want 1", got)
	}
	if got := l.ComponentLinkCount(); got != 1 {
		t.Fatalf("ComponentLinkCount = %d, want 1", got)
	}
	stats := l.Stats()
	if stats.Images != 1 || stats.AttachedImages != 1 || stats.PendingImages != 0 || stats.Components != 1 || stats.ComponentLinks != 1 {
		t.Fatalf("stats = %+v, want one attached image with one component", stats)
	}
	if stats.RegisteredImages != 1 || stats.Attached != 1 || stats.Revision != 2 {
		t.Fatalf("stats = %+v, want one registration and one attach at revision 2", stats)
	}
}

func TestComponentIndexSharedAcrossImages(t *testing.T) {
	l := impl.NewImageSBOMAttachLedger(sbomAttachTestConfig())
	mustRegisterImage(t, l, "image-one", "registry/app", "sha256:one")
	mustRegisterImage(t, l, "image-two", "registry/app", "sha256:two")
	mustAttachSBOM(t, l, "image-one",
		impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"},
		impl.ComponentSpec{Name: "beta", Version: "2.0.0", License: "Apache-2.0"},
	)
	mustAttachSBOM(t, l, "image-two",
		impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"},
		impl.ComponentSpec{Name: "gamma", Version: "3.0.0", License: "BSD-3-Clause"},
	)
	if got := l.ComponentImageCount("alpha", "1.0.0"); got != 2 {
		t.Fatalf("ComponentImageCount(alpha) = %d, want 2", got)
	}
	if got := l.ComponentImageCount("beta", "2.0.0"); got != 1 {
		t.Fatalf("ComponentImageCount(beta) = %d, want 1", got)
	}
	if got := l.ComponentImageCount("missing", "1.0.0"); got != 0 {
		t.Fatalf("ComponentImageCount(missing) = %d, want 0", got)
	}
	alphaImages := l.ImagesWithComponent("alpha", "1.0.0")
	if len(alphaImages) != 2 || alphaImages[0].ImageID != "image-one" || alphaImages[1].ImageID != "image-two" {
		t.Fatalf("ImagesWithComponent(alpha) = %+v, want both images ordered", alphaImages)
	}
	if got := l.ImagesWithComponent("missing", "1.0.0"); len(got) != 0 {
		t.Fatalf("ImagesWithComponent(missing) = %+v, want none", got)
	}
	oneComponents := l.ComponentsOfImage("image-one")
	if len(oneComponents) != 2 || oneComponents[0].Name != "alpha" || oneComponents[1].Name != "beta" {
		t.Fatalf("ComponentsOfImage(image-one) = %+v, want alpha then beta", oneComponents)
	}
	if oneComponents[0].ImageCount != 2 || oneComponents[1].ImageCount != 1 {
		t.Fatalf("ComponentsOfImage counts = %+v, want two and one", oneComponents)
	}
	if got := l.UniqueComponentCount(); got != 3 {
		t.Fatalf("UniqueComponentCount = %d, want 3", got)
	}
	if got := l.ComponentLinkCount(); got != 4 {
		t.Fatalf("ComponentLinkCount = %d, want 4", got)
	}
	stats := l.Stats()
	if stats.Components != 3 || stats.ComponentLinks != 4 || stats.AttachedImages != 2 || stats.Attached != 2 {
		t.Fatalf("stats = %+v, want three components over four links", stats)
	}
}

func TestDetachAndReattachReleasesIndex(t *testing.T) {
	l := impl.NewImageSBOMAttachLedger(sbomAttachTestConfig())
	mustRegisterImage(t, l, "image-one", "registry/app", "sha256:one")
	mustRegisterImage(t, l, "image-two", "registry/app", "sha256:two")
	mustAttachSBOM(t, l, "image-one", impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"})
	mustAttachSBOM(t, l, "image-two",
		impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"},
		impl.ComponentSpec{Name: "beta", Version: "1.0.0", License: "MIT"},
	)
	detached, err := l.DetachSBOM("image-one")
	if err != nil {
		t.Fatalf("DetachSBOM: %v", err)
	}
	if detached.State != impl.ImagePending || detached.ComponentCount != 0 || detached.Revision != 5 {
		t.Fatalf("detached image = %+v, want a pending image with no components at revision 5", detached)
	}
	if got := l.ComponentImageCount("alpha", "1.0.0"); got != 1 {
		t.Fatalf("ComponentImageCount(alpha) after detach = %d, want 1", got)
	}
	if got := l.ComponentImageCount("beta", "1.0.0"); got != 1 {
		t.Fatalf("ComponentImageCount(beta) = %d, want 1", got)
	}
	if got := l.ComponentLinkCount(); got != 2 {
		t.Fatalf("ComponentLinkCount after detach = %d, want 2", got)
	}
	if got := l.ComponentsOfImage("image-one"); len(got) != 0 {
		t.Fatalf("ComponentsOfImage(detached) = %+v, want none", got)
	}
	reattached := mustAttachSBOM(t, l, "image-one", impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"})
	if reattached.State != impl.ImageAttached || reattached.ComponentCount != 1 || reattached.Revision != 6 {
		t.Fatalf("reattached image = %+v, want one component at revision 6", reattached)
	}
	if got := l.ComponentImageCount("alpha", "1.0.0"); got != 2 {
		t.Fatalf("ComponentImageCount(alpha) after reattach = %d, want 2", got)
	}
	if got := l.ComponentLinkCount(); got != 3 {
		t.Fatalf("ComponentLinkCount after reattach = %d, want 3", got)
	}
	stats := l.Stats()
	if stats.Images != 2 || stats.PendingImages != 0 || stats.AttachedImages != 2 || stats.Components != 2 || stats.ComponentLinks != 3 {
		t.Fatalf("stats = %+v, want two attached images over three links", stats)
	}
	if stats.Attached != 3 || stats.Detached != 1 || stats.Revision != 6 {
		t.Fatalf("stats = %+v, want three attaches and one detach at revision 6", stats)
	}
}

func TestRemoveImageDropsAttachment(t *testing.T) {
	l := impl.NewImageSBOMAttachLedger(sbomAttachTestConfig())
	mustRegisterImage(t, l, "image-drop", "registry/app", "sha256:drop")
	mustAttachSBOM(t, l, "image-drop",
		impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"},
		impl.ComponentSpec{Name: "beta", Version: "1.0.0", License: "MIT"},
	)
	if err := l.RemoveImage("image-drop"); err != nil {
		t.Fatalf("RemoveImage: %v", err)
	}
	if _, ok := l.Image("image-drop"); ok {
		t.Fatal("removed image is still reported as live")
	}
	if got := l.ComponentImageCount("alpha", "1.0.0"); got != 0 {
		t.Fatalf("ComponentImageCount(alpha) = %d, want 0", got)
	}
	if got := l.ComponentImageCount("beta", "1.0.0"); got != 0 {
		t.Fatalf("ComponentImageCount(beta) = %d, want 0", got)
	}
	if got := l.UniqueComponentCount(); got != 0 {
		t.Fatalf("UniqueComponentCount = %d, want 0", got)
	}
	if got := l.ComponentLinkCount(); got != 0 {
		t.Fatalf("ComponentLinkCount = %d, want 0", got)
	}
	if got := l.ImageCount(); got != 0 {
		t.Fatalf("ImageCount = %d, want 0", got)
	}
	if got := l.RepositoryCount(); got != 0 {
		t.Fatalf("RepositoryCount = %d, want 0", got)
	}
	if _, err := l.RegisterImage(impl.ImageSpec{ImageID: "image-drop", Repository: "registry/app", Digest: "sha256:again"}); !errors.Is(err, impl.ErrImageExists) {
		t.Fatalf("re-register over a tombstone error = %v, want ErrImageExists", err)
	}
	mustRegisterImage(t, l, "image-replacement", "registry/app", "sha256:replacement")
	mustAttachSBOM(t, l, "image-replacement", impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"})
	if got := l.ImageCount(); got != 1 {
		t.Fatalf("ImageCount after replacement = %d, want 1", got)
	}
	if got := l.ComponentImageCount("alpha", "1.0.0"); got != 1 {
		t.Fatalf("ComponentImageCount(alpha) after replacement = %d, want 1", got)
	}
	stats := l.Stats()
	if stats.RegisteredImages != 2 || stats.RemovedImages != 1 || stats.Attached != 2 || stats.Images != 1 || stats.Components != 1 || stats.ComponentLinks != 1 || stats.Revision != 5 {
		t.Fatalf("stats = %+v, want one live image with one component at revision 5", stats)
	}
}

func TestRejectEmptyAndDuplicateInputs(t *testing.T) {
	l := impl.NewImageSBOMAttachLedger(sbomAttachTestConfig())
	if _, err := l.RegisterImage(impl.ImageSpec{Repository: "registry/app", Digest: "sha256:x"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty image id error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.RegisterImage(impl.ImageSpec{ImageID: "image-no-repo", Digest: "sha256:x"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty repository error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.RegisterImage(impl.ImageSpec{ImageID: "image-no-digest", Repository: "registry/app"}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty digest error = %v, want ErrInvalidArgument", err)
	}
	mustRegisterImage(t, l, "image-dup", "registry/app", "sha256:dup")
	if _, err := l.RegisterImage(impl.ImageSpec{ImageID: "image-dup", Repository: "registry/other", Digest: "sha256:again"}); !errors.Is(err, impl.ErrImageExists) {
		t.Fatalf("duplicate image error = %v, want ErrImageExists", err)
	}
	if _, err := l.AttachSBOM("image-missing", []impl.ComponentSpec{{Name: "alpha", Version: "1.0.0", License: "MIT"}}); !errors.Is(err, impl.ErrImageNotFound) {
		t.Fatalf("unknown image attach error = %v, want ErrImageNotFound", err)
	}
	if _, err := l.AttachSBOM("image-dup", nil); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty sbom error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.AttachSBOM("image-dup", []impl.ComponentSpec{{Version: "1.0.0", License: "MIT"}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty component name error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.AttachSBOM("image-dup", []impl.ComponentSpec{{Name: "alpha", License: "MIT"}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty component version error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.AttachSBOM("image-dup", []impl.ComponentSpec{{Name: "alpha", Version: "1.0.0"}}); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty component licence error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.AttachSBOM("image-dup", []impl.ComponentSpec{
		{Name: "alpha", Version: "1.0.0", License: "MIT"},
		{Name: "alpha", Version: "1.0.0", License: "MIT"},
	}); !errors.Is(err, impl.ErrComponentDuplicate) {
		t.Fatalf("duplicate component error = %v, want ErrComponentDuplicate", err)
	}
	mustAttachSBOM(t, l, "image-dup", impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"})
	if _, err := l.AttachSBOM("image-dup", []impl.ComponentSpec{{Name: "beta", Version: "1.0.0", License: "MIT"}}); !errors.Is(err, impl.ErrSBOMAttached) {
		t.Fatalf("repeated attach error = %v, want ErrSBOMAttached", err)
	}
	mustRegisterImage(t, l, "image-second", "registry/app", "sha256:second")
	if _, err := l.AttachSBOM("image-second", []impl.ComponentSpec{{Name: "alpha", Version: "1.0.0", License: "Apache-2.0"}}); !errors.Is(err, impl.ErrComponentConflict) {
		t.Fatalf("licence conflict error = %v, want ErrComponentConflict", err)
	}
	if _, err := l.DetachSBOM("image-second"); !errors.Is(err, impl.ErrSBOMNotAttached) {
		t.Fatalf("detach pending image error = %v, want ErrSBOMNotAttached", err)
	}
	if err := l.RemoveImage("image-missing"); !errors.Is(err, impl.ErrImageNotFound) {
		t.Fatalf("unknown image removal error = %v, want ErrImageNotFound", err)
	}
	if got := l.ImageCount(); got != 2 {
		t.Fatalf("ImageCount after rejected inputs = %d, want 2", got)
	}
	if got := l.ComponentLinkCount(); got != 1 {
		t.Fatalf("ComponentLinkCount after rejected inputs = %d, want 1", got)
	}
	if got := l.UniqueComponentCount(); got != 1 {
		t.Fatalf("UniqueComponentCount after rejected inputs = %d, want 1", got)
	}
	stats := l.Stats()
	if stats.RegisteredImages != 2 || stats.Attached != 1 || stats.Detached != 0 || stats.Revision != 3 {
		t.Fatalf("stats = %+v, want one attachment at revision 3", stats)
	}
}

func TestImageCapacityStopsAtLimit(t *testing.T) {
	cfg := sbomAttachTestConfig()
	cfg.MaxImages = 2
	l := impl.NewImageSBOMAttachLedger(cfg)
	mustRegisterImage(t, l, "image-cap-one", "registry/app", "sha256:one")
	mustRegisterImage(t, l, "image-cap-two", "registry/app", "sha256:two")
	if _, err := l.RegisterImage(impl.ImageSpec{ImageID: "image-cap-three", Repository: "registry/app", Digest: "sha256:three"}); !errors.Is(err, impl.ErrImageCapacity) {
		t.Fatalf("over-capacity image error = %v, want ErrImageCapacity", err)
	}
	if err := l.RemoveImage("image-cap-one"); err != nil {
		t.Fatalf("RemoveImage: %v", err)
	}
	mustRegisterImage(t, l, "image-cap-three", "registry/app", "sha256:three")
	if got := l.ImageCount(); got != 2 {
		t.Fatalf("ImageCount after replacement = %d, want 2", got)
	}
	if got := l.ImageCountByRepository("registry/app"); got != 2 {
		t.Fatalf("ImageCountByRepository = %d, want 2", got)
	}
	stats := l.Stats()
	if stats.RegisteredImages != 3 || stats.RemovedImages != 1 || stats.Images != 2 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want three registrations and one removal at revision 4", stats)
	}
}

func TestComponentPerImageCapacityStopsAtLimit(t *testing.T) {
	cfg := sbomAttachTestConfig()
	cfg.MaxComponentsPerImage = 2
	l := impl.NewImageSBOMAttachLedger(cfg)
	mustRegisterImage(t, l, "image-limit", "registry/app", "sha256:limit")
	if _, err := l.AttachSBOM("image-limit", []impl.ComponentSpec{
		{Name: "alpha", Version: "1.0.0", License: "MIT"},
		{Name: "beta", Version: "1.0.0", License: "MIT"},
		{Name: "gamma", Version: "1.0.0", License: "MIT"},
	}); !errors.Is(err, impl.ErrComponentCapacity) {
		t.Fatalf("over-capacity component error = %v, want ErrComponentCapacity", err)
	}
	mustAttachSBOM(t, l, "image-limit",
		impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"},
		impl.ComponentSpec{Name: "beta", Version: "1.0.0", License: "MIT"},
	)
	if _, err := l.DetachSBOM("image-limit"); err != nil {
		t.Fatalf("DetachSBOM: %v", err)
	}
	mustAttachSBOM(t, l, "image-limit",
		impl.ComponentSpec{Name: "gamma", Version: "1.0.0", License: "MIT"},
		impl.ComponentSpec{Name: "delta", Version: "1.0.0", License: "MIT"},
	)
	if got := l.ImageCount(); got != 1 {
		t.Fatalf("ImageCount = %d, want 1", got)
	}
	if got := l.ComponentLinkCount(); got != 2 {
		t.Fatalf("ComponentLinkCount = %d, want 2", got)
	}
	if got := l.UniqueComponentCount(); got != 2 {
		t.Fatalf("UniqueComponentCount = %d, want 2", got)
	}
	stats := l.Stats()
	if stats.Attached != 2 || stats.Detached != 1 || stats.ComponentLinks != 2 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want two attaches and one detach at revision 4", stats)
	}
}

func TestComponentLinkAndUniqueCapacityStopsAtLimit(t *testing.T) {
	linkCfg := sbomAttachTestConfig()
	linkCfg.MaxComponentLinks = 2
	linkCfg.MaxUniqueComponents = 5
	linkCfg.MaxComponentsPerImage = 3
	linkLimited := impl.NewImageSBOMAttachLedger(linkCfg)
	mustRegisterImage(t, linkLimited, "image-link", "registry/app", "sha256:link")
	if _, err := linkLimited.AttachSBOM("image-link", []impl.ComponentSpec{
		{Name: "alpha", Version: "1.0.0", License: "MIT"},
		{Name: "beta", Version: "1.0.0", License: "MIT"},
		{Name: "gamma", Version: "1.0.0", License: "MIT"},
	}); !errors.Is(err, impl.ErrComponentLinkCapacity) {
		t.Fatalf("over-capacity link error = %v, want ErrComponentLinkCapacity", err)
	}
	if got := linkLimited.ImageCount(); got != 1 {
		t.Fatalf("ImageCount after rejected link = %d, want 1", got)
	}
	if got := linkLimited.ComponentLinkCount(); got != 0 {
		t.Fatalf("ComponentLinkCount after rejected link = %d, want 0", got)
	}

	uniqueCfg := sbomAttachTestConfig()
	uniqueCfg.MaxComponentLinks = 5
	uniqueCfg.MaxUniqueComponents = 2
	uniqueCfg.MaxComponentsPerImage = 3
	uniqueLimited := impl.NewImageSBOMAttachLedger(uniqueCfg)
	mustRegisterImage(t, uniqueLimited, "image-unique", "registry/app", "sha256:unique")
	if _, err := uniqueLimited.AttachSBOM("image-unique", []impl.ComponentSpec{
		{Name: "alpha", Version: "1.0.0", License: "MIT"},
		{Name: "beta", Version: "1.0.0", License: "MIT"},
		{Name: "gamma", Version: "1.0.0", License: "MIT"},
	}); !errors.Is(err, impl.ErrComponentCapacity) {
		t.Fatalf("over-capacity unique component error = %v, want ErrComponentCapacity", err)
	}
	mustAttachSBOM(t, uniqueLimited, "image-unique",
		impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"},
		impl.ComponentSpec{Name: "beta", Version: "1.0.0", License: "MIT"},
	)
	if _, err := uniqueLimited.DetachSBOM("image-unique"); err != nil {
		t.Fatalf("DetachSBOM: %v", err)
	}
	mustAttachSBOM(t, uniqueLimited, "image-unique", impl.ComponentSpec{Name: "gamma", Version: "1.0.0", License: "MIT"})
	if got := uniqueLimited.UniqueComponentCount(); got != 1 {
		t.Fatalf("UniqueComponentCount = %d, want 1", got)
	}
	stats := uniqueLimited.Stats()
	if stats.Attached != 2 || stats.Detached != 1 || stats.Components != 1 || stats.ComponentLinks != 1 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want one live component at revision 4", stats)
	}
}

func TestRepositoryIndex(t *testing.T) {
	l := impl.NewImageSBOMAttachLedger(sbomAttachTestConfig())
	mustRegisterImage(t, l, "image-app-one", "registry/app", "sha256:app-one")
	mustRegisterImage(t, l, "image-app-two", "registry/app", "sha256:app-two")
	mustRegisterImage(t, l, "image-other", "registry/other", "sha256:other")
	app := l.ImagesByRepository("registry/app")
	if len(app) != 2 || app[0].ImageID != "image-app-one" || app[1].ImageID != "image-app-two" {
		t.Fatalf("ImagesByRepository(app) = %+v, want both app images ordered", app)
	}
	other := l.ImagesByRepository("registry/other")
	if len(other) != 1 || other[0].ImageID != "image-other" {
		t.Fatalf("ImagesByRepository(other) = %+v, want image-other", other)
	}
	if got := l.ImagesByRepository("registry/missing"); len(got) != 0 {
		t.Fatalf("ImagesByRepository(missing) = %+v, want none", got)
	}
	if got := l.ImageCountByRepository("registry/app"); got != 2 {
		t.Fatalf("ImageCountByRepository(app) = %d, want 2", got)
	}
	if got := l.ImageCountByRepository("registry/missing"); got != 0 {
		t.Fatalf("ImageCountByRepository(missing) = %d, want 0", got)
	}
	if got := l.RepositoryCount(); got != 2 {
		t.Fatalf("RepositoryCount = %d, want 2", got)
	}
	if err := l.RemoveImage("image-app-one"); err != nil {
		t.Fatalf("RemoveImage: %v", err)
	}
	if got := l.ImagesByRepository("registry/app"); len(got) != 1 || got[0].ImageID != "image-app-two" {
		t.Fatalf("ImagesByRepository(app) after removal = %+v, want image-app-two", got)
	}
	if got := l.ImageCountByRepository("registry/app"); got != 1 {
		t.Fatalf("ImageCountByRepository(app) after removal = %d, want 1", got)
	}
	stats := l.Stats()
	if stats.Images != 2 || stats.Repositories != 2 || stats.RemovedImages != 1 || stats.Revision != 4 {
		t.Fatalf("stats = %+v, want two live images over two repositories at revision 4", stats)
	}
}

func TestCompactReclaimsRemovedImages(t *testing.T) {
	l := impl.NewImageSBOMAttachLedger(sbomAttachTestConfig())
	mustRegisterImage(t, l, "image-compact", "registry/app", "sha256:compact")
	mustAttachSBOM(t, l, "image-compact", impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"})
	if err := l.RemoveImage("image-compact"); err != nil {
		t.Fatalf("RemoveImage: %v", err)
	}
	mustRegisterImage(t, l, "image-keep", "registry/other", "sha256:keep")
	mustAttachSBOM(t, l, "image-keep", impl.ComponentSpec{Name: "beta", Version: "1.0.0", License: "MIT"})
	if got := l.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	report, err := l.Compact()
	if err != nil {
		t.Fatalf("Compact at the retention boundary: %v", err)
	}
	if report.ReclaimedImages != 0 || report.RemainingImages != 1 || report.RemainingRepositories != 1 || report.RemainingComponents != 1 || report.Generation != 2 {
		t.Fatalf("compaction report at the boundary = %+v, want nothing reclaimed", report)
	}
	if got := l.RotateGeneration(); got != 3 {
		t.Fatalf("second RotateGeneration = %d, want 3", got)
	}
	report, err = l.Compact()
	if err != nil {
		t.Fatalf("second Compact: %v", err)
	}
	if report.ReclaimedImages != 1 || report.RemainingImages != 1 || report.RemainingRepositories != 1 || report.RemainingComponents != 1 || report.Generation != 3 {
		t.Fatalf("compaction report past the window = %+v, want one image reclaimed", report)
	}
	if _, ok := l.Image("image-compact"); ok {
		t.Fatal("reclaimed image is still reported as live")
	}
	reinstalled := mustRegisterImage(t, l, "image-compact", "registry/app", "sha256:again")
	if reinstalled.Revision != 6 || reinstalled.Generation != 3 {
		t.Fatalf("reinstalled image = %+v, want revision 6 at generation 3", reinstalled)
	}
	mustAttachSBOM(t, l, "image-compact", impl.ComponentSpec{Name: "gamma", Version: "1.0.0", License: "MIT"})
	if got := l.ImageCount(); got != 2 {
		t.Fatalf("ImageCount after reinstall = %d, want 2", got)
	}
	if got := l.UniqueComponentCount(); got != 2 {
		t.Fatalf("UniqueComponentCount after reinstall = %d, want 2", got)
	}
	if got := l.ComponentLinkCount(); got != 2 {
		t.Fatalf("ComponentLinkCount after reinstall = %d, want 2", got)
	}
	stats := l.Stats()
	if stats.RegisteredImages != 3 || stats.RemovedImages != 1 || stats.Attached != 3 || stats.Compactions != 2 || stats.ReclaimedImages != 1 {
		t.Fatalf("stats = %+v, want three registrations and two compactions", stats)
	}
	if stats.Images != 2 || stats.Components != 2 || stats.ComponentLinks != 2 || stats.Revision != 7 {
		t.Fatalf("stats = %+v, want two live images at revision 7", stats)
	}
	if last := l.LastCompaction(); last.ReclaimedImages != 1 || last.Generation != 3 {
		t.Fatalf("LastCompaction = %+v, want the latest pass", last)
	}
}

func TestSnapshotRestorePreservesLedger(t *testing.T) {
	l := impl.NewImageSBOMAttachLedger(sbomAttachTestConfig())
	mustRegisterImage(t, l, "image-snap-one", "registry/app", "sha256:snap-one")
	mustAttachSBOM(t, l, "image-snap-one",
		impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"},
		impl.ComponentSpec{Name: "beta", Version: "1.0.0", License: "MIT"},
	)
	mustRegisterImage(t, l, "image-snap-two", "registry/other", "sha256:snap-two")
	mustAttachSBOM(t, l, "image-snap-two", impl.ComponentSpec{Name: "alpha", Version: "1.0.0", License: "MIT"})
	mustRegisterImage(t, l, "image-snap-three", "registry/other", "sha256:snap-three")
	mustAttachSBOM(t, l, "image-snap-three", impl.ComponentSpec{Name: "gamma", Version: "1.0.0", License: "Apache-2.0"})
	if _, err := l.DetachSBOM("image-snap-one"); err != nil {
		t.Fatalf("DetachSBOM: %v", err)
	}
	if err := l.RemoveImage("image-snap-two"); err != nil {
		t.Fatalf("RemoveImage: %v", err)
	}
	if got := l.RotateGeneration(); got != 2 {
		t.Fatalf("RotateGeneration = %d, want 2", got)
	}
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned no bytes")
	}
	restored := impl.NewImageSBOMAttachLedger(sbomAttachTestConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := restored.ImageCount(); got != 2 {
		t.Fatalf("restored ImageCount = %d, want 2", got)
	}
	if got := restored.UniqueComponentCount(); got != 1 {
		t.Fatalf("restored UniqueComponentCount = %d, want 1", got)
	}
	if got := restored.ComponentLinkCount(); got != 1 {
		t.Fatalf("restored ComponentLinkCount = %d, want 1", got)
	}
	if got := restored.RepositoryCount(); got != 2 {
		t.Fatalf("restored RepositoryCount = %d, want 2", got)
	}
	if got := restored.Revision(); got != 8 {
		t.Fatalf("restored Revision = %d, want 8", got)
	}
	if got := restored.Generation(); got != 2 {
		t.Fatalf("restored Generation = %d, want 2", got)
	}
	image, ok := restored.Image("image-snap-three")
	if !ok || image.State != impl.ImageAttached || image.ComponentCount != 1 || image.Revision != 6 || image.Generation != 1 {
		t.Fatalf("restored image = %+v/%v, want the snapshotted attached image", image, ok)
	}
	components := restored.ComponentsOfImage("image-snap-three")
	if len(components) != 1 || components[0].Name != "gamma" || components[0].ImageCount != 1 {
		t.Fatalf("restored ComponentsOfImage = %+v, want gamma", components)
	}
	detached, ok := restored.Image("image-snap-one")
	if !ok || detached.State != impl.ImagePending || detached.ComponentCount != 0 {
		t.Fatalf("restored detached image = %+v/%v, want a pending image", detached, ok)
	}
	if _, ok := restored.Image("image-snap-two"); ok {
		t.Fatal("restored ledger reports the removed image as live")
	}
	if got := restored.ImagesByRepository("registry/other"); len(got) != 1 || got[0].ImageID != "image-snap-three" {
		t.Fatalf("restored ImagesByRepository = %+v, want image-snap-three", got)
	}
	added := mustRegisterImage(t, restored, "image-snap-four", "registry/app", "sha256:snap-four")
	if added.Revision != 9 || added.Generation != 2 {
		t.Fatalf("image after restore = %+v, want revision 9 at generation 2", added)
	}
	attached := mustAttachSBOM(t, restored, "image-snap-four",
		impl.ComponentSpec{Name: "gamma", Version: "1.0.0", License: "Apache-2.0"},
		impl.ComponentSpec{Name: "delta", Version: "1.0.0", License: "MIT"},
	)
	if attached.Revision != 10 || attached.Generation != 2 || attached.ComponentCount != 2 {
		t.Fatalf("attached image after restore = %+v, want two components at revision 10 generation 2", attached)
	}
	if got := restored.ComponentImageCount("gamma", "1.0.0"); got != 2 {
		t.Fatalf("restored ComponentImageCount(gamma) = %d, want 2", got)
	}
	if got := restored.UniqueComponentCount(); got != 2 {
		t.Fatalf("restored UniqueComponentCount after attach = %d, want 2", got)
	}
	if got := restored.ComponentLinkCount(); got != 3 {
		t.Fatalf("restored ComponentLinkCount after attach = %d, want 3", got)
	}
	if _, err := restored.RegisterImage(impl.ImageSpec{ImageID: "image-snap-one", Repository: "registry/app", Digest: "sha256:again"}); !errors.Is(err, impl.ErrImageExists) {
		t.Fatalf("restored tombstone error = %v, want ErrImageExists", err)
	}
	stats := restored.Stats()
	if stats.RegisteredImages != 4 || stats.Attached != 4 || stats.Detached != 1 || stats.RemovedImages != 1 {
		t.Fatalf("restored stats = %+v, want the snapshotted counters plus one image and one attach", stats)
	}
	if stats.Images != 3 || stats.PendingImages != 1 || stats.AttachedImages != 2 || stats.Repositories != 2 || stats.Components != 2 || stats.ComponentLinks != 3 || stats.Revision != 10 {
		t.Fatalf("restored stats = %+v, want two attached images and one pending over three links at revision 10", stats)
	}
	if err := restored.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("Restore(garbage) error = %v, want ErrBadSnapshot", err)
	}
	if got := restored.ImageCount(); got != 3 {
		t.Fatalf("ImageCount after rejected restore = %d, want 3", got)
	}
	if got := restored.Revision(); got != 10 {
		t.Fatalf("Revision after rejected restore = %d, want 10", got)
	}
	if got := restored.ComponentImageCount("alpha", "1.0.0"); got != 0 {
		t.Fatalf("ComponentImageCount(alpha) after rejected restore = %d, want 0", got)
	}
}

func TestConcurrentAttachDistinctImages(t *testing.T) {
	l := impl.NewImageSBOMAttachLedger(sbomAttachTestConfig())
	const workerCount = 8
	for i := 0; i < workerCount; i++ {
		mustRegisterImage(t, l, fmt.Sprintf("image-concurrent-%02d", i), fmt.Sprintf("registry/app-%02d", i), fmt.Sprintf("sha256:%02d", i))
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	failures := make(chan error, workerCount)
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			record, err := l.AttachSBOM(fmt.Sprintf("image-concurrent-%02d", index), []impl.ComponentSpec{{
				Name:    fmt.Sprintf("component-%02d", index),
				Version: "1.0.0",
				License: "MIT",
			}})
			if err != nil {
				failures <- fmt.Errorf("AttachSBOM(%d): %w", index, err)
				return
			}
			if record.State != impl.ImageAttached || record.ComponentCount != 1 {
				failures <- fmt.Errorf("attached image %d = %+v", index, record)
				return
			}
			if record.Revision < 9 || record.Revision > 16 {
				failures <- fmt.Errorf("attach revision %d = %d, want between 9 and 16", index, record.Revision)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent attach: %v", err)
	}
	if got := l.ImageCount(); got != workerCount {
		t.Fatalf("ImageCount = %d, want %d", got, workerCount)
	}
	if got := l.ComponentsOfImage("image-concurrent-00"); len(got) != 1 || got[0].Name != "component-00" {
		t.Fatalf("ComponentsOfImage = %+v, want component-00", got)
	}
	if got := l.ComponentLinkCount(); got != workerCount {
		t.Fatalf("ComponentLinkCount = %d, want %d", got, workerCount)
	}
	if got := l.UniqueComponentCount(); got != workerCount {
		t.Fatalf("UniqueComponentCount = %d, want %d", got, workerCount)
	}
	for i := 0; i < workerCount; i++ {
		image, ok := l.Image(fmt.Sprintf("image-concurrent-%02d", i))
		if !ok || image.State != impl.ImageAttached || image.ComponentCount != 1 {
			t.Fatalf("image %d = %+v/%v, want an attached image", i, image, ok)
		}
		if got := l.ComponentImageCount(fmt.Sprintf("component-%02d", i), "1.0.0"); got != 1 {
			t.Fatalf("component %d image count = %d, want 1", i, got)
		}
	}
	stats := l.Stats()
	if stats.Attached != workerCount || stats.AttachedImages != workerCount || stats.PendingImages != 0 || stats.Images != workerCount {
		t.Fatalf("stats = %+v, want %d attached images", stats, workerCount)
	}
	if stats.Components != workerCount || stats.ComponentLinks != workerCount || stats.Revision != 16 {
		t.Fatalf("stats = %+v, want revision 16 and %d components", stats, workerCount)
	}
}
