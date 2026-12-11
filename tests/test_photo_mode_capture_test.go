package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-photo-mode-capture"
)

func testPhotoConfig() impl.PhotoConfig {
	return impl.PhotoConfig{
		MaxScenes:         6,
		MaxPhotos:         10,
		MaxPhotosPerScene: 3,
		MaxWidth:          4096,
		MaxHeight:         2160,
	}
}

func newTestAlbum(t *testing.T, cfg impl.PhotoConfig) *impl.PhotoAlbum {
	t.Helper()
	return impl.NewPhotoAlbum(cfg)
}

func loadScene(t *testing.T, a *impl.PhotoAlbum, id, location string) impl.Scene {
	t.Helper()
	scene, err := a.LoadScene(id, location)
	if err != nil {
		t.Fatalf("LoadScene(%q) failed: %v", id, err)
	}
	return scene
}

func capturePhoto(t *testing.T, a *impl.PhotoAlbum, id, scene string, width, height int, filter string) impl.Photo {
	t.Helper()
	photo, err := a.Capture(id, scene, width, height, filter)
	if err != nil {
		t.Fatalf("Capture(%q) failed: %v", id, err)
	}
	return photo
}

func TestNewPhotoAlbumStartsEmpty(t *testing.T) {
	a := newTestAlbum(t, testPhotoConfig())
	if got := a.Usage(); got != 0 {
		t.Fatalf("Usage() = %d, want 0", got)
	}
	if got := len(a.Scenes()); got != 0 {
		t.Fatalf("len(Scenes()) = %d, want 0", got)
	}
	scene := loadScene(t, a, "scene-1", "harbor")
	if scene.ID != "scene-1" || scene.Location != "harbor" || scene.Captures != 0 || scene.State != impl.SceneLoaded || scene.Generation == 0 {
		t.Fatalf("scene = %+v, want a loaded harbor scene", scene)
	}
	if got := a.LoadedCount(); got != 1 {
		t.Fatalf("LoadedCount() = %d, want 1", got)
	}
	if stats := a.Stats(); stats.Scenes != 1 || stats.Loaded != 1 || stats.Photos != 0 {
		t.Fatalf("stats = %+v, want one loaded scene", stats)
	}
}

func TestConfigureReplacesPhotoLimits(t *testing.T) {
	a := newTestAlbum(t, testPhotoConfig())
	cfg := impl.PhotoConfig{MaxScenes: 10, MaxPhotos: 20, MaxPhotosPerScene: 6, MaxWidth: 8192, MaxHeight: 4320}
	if err := a.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := a.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 4; i++ {
		loadScene(t, a, fmt.Sprintf("scene-cfg-%d", i), "harbor")
	}
	if got := a.LoadedCount(); got != 4 {
		t.Fatalf("LoadedCount() = %d, want 4", got)
	}
}

func TestConfigureRejectsInvalidBounds(t *testing.T) {
	a := newTestAlbum(t, testPhotoConfig())
	cases := []impl.PhotoConfig{
		{MaxScenes: 0, MaxPhotos: 10, MaxPhotosPerScene: 3, MaxWidth: 4096, MaxHeight: 2160},
		{MaxScenes: 6, MaxPhotos: 0, MaxPhotosPerScene: 3, MaxWidth: 4096, MaxHeight: 2160},
		{MaxScenes: 6, MaxPhotos: 10, MaxPhotosPerScene: 0, MaxWidth: 4096, MaxHeight: 2160},
		{MaxScenes: 6, MaxPhotos: 10, MaxPhotosPerScene: 3, MaxWidth: 0, MaxHeight: 2160},
		{MaxScenes: 6, MaxPhotos: 10, MaxPhotosPerScene: 3, MaxWidth: 4096, MaxHeight: 0},
	}
	for i, cfg := range cases {
		if err := a.Configure(cfg); !errors.Is(err, impl.ErrInvalidArgument) {
			t.Fatalf("case %d: Configure error = %v, want ErrInvalidArgument", i, err)
		}
	}
	if got := a.Config(); got != testPhotoConfig() {
		t.Fatalf("Config() = %+v, want the original bounds", got)
	}
}

func TestLoadSceneRecordsLocation(t *testing.T) {
	a := newTestAlbum(t, testPhotoConfig())
	loadScene(t, a, "scene-a", "harbor")
	scene, ok := a.Scene("scene-a")
	if !ok || scene.Location != "harbor" || scene.State != impl.SceneLoaded {
		t.Fatalf("scene = %+v/%v, want the loaded harbor scene", scene, ok)
	}
	if scenes := a.Scenes(); len(scenes) != 1 || scenes[0] != "scene-a" {
		t.Fatalf("Scenes() = %v, want [scene-a]", scenes)
	}
	if got := a.SceneGeneration("scene-a"); got == 0 {
		t.Fatalf("SceneGeneration() = 0, want a generation")
	}
	if got := a.State("scene-a"); got != impl.SceneLoaded {
		t.Fatalf("State() = %q, want loaded", got)
	}
}

func TestCaptureRecordsPhotoMetadata(t *testing.T) {
	a := newTestAlbum(t, testPhotoConfig())
	loadScene(t, a, "scene-a", "harbor")
	photo := capturePhoto(t, a, "photo-a", "scene-a", 1920, 1080, "warm")
	if photo.ID != "photo-a" || photo.Scene != "scene-a" || photo.Width != 1920 || photo.Height != 1080 || photo.Filter != "warm" || photo.Generation == 0 {
		t.Fatalf("photo = %+v, want a 1920x1080 warm photo", photo)
	}
	scene, ok := a.Scene("scene-a")
	if !ok || scene.Captures != 1 {
		t.Fatalf("scene = %+v/%v, want one capture", scene, ok)
	}
	if photos := a.PhotosIn("scene-a"); len(photos) != 1 || photos[0] != "photo-a" {
		t.Fatalf("PhotosIn() = %v, want [photo-a]", photos)
	}
	if got := a.FilterCount("warm"); got != 1 {
		t.Fatalf("FilterCount(warm) = %d, want 1", got)
	}
	if stats := a.Stats(); stats.Photos != 1 || stats.Captures != 1 || stats.Filters != 1 {
		t.Fatalf("stats = %+v, want one photo and one filter", stats)
	}
}

func TestSetFilterAndDeletePhoto(t *testing.T) {
	a := newTestAlbum(t, testPhotoConfig())
	loadScene(t, a, "scene-a", "harbor")
	capturePhoto(t, a, "photo-a", "scene-a", 1280, 720, "warm")
	updated, err := a.SetFilter("photo-a", "cool")
	if err != nil {
		t.Fatalf("SetFilter failed: %v", err)
	}
	if updated.Filter != "cool" {
		t.Fatalf("photo = %+v, want the cool filter", updated)
	}
	if got := a.FilterCount("warm"); got != 0 {
		t.Fatalf("FilterCount(warm) = %d, want 0", got)
	}
	if got := a.FilterCount("cool"); got != 1 {
		t.Fatalf("FilterCount(cool) = %d, want 1", got)
	}
	if err := a.DeletePhoto("photo-a"); err != nil {
		t.Fatalf("DeletePhoto failed: %v", err)
	}
	if _, ok := a.Photo("photo-a"); ok {
		t.Fatalf("photo still visible after deletion")
	}
	if got := a.TotalPhotos(); got != 0 {
		t.Fatalf("TotalPhotos() = %d, want 0", got)
	}
	if got := a.Stats().Deletes; got != 1 {
		t.Fatalf("Stats().Deletes = %d, want 1", got)
	}
}

func TestUnloadSceneBlocksCapture(t *testing.T) {
	a := newTestAlbum(t, testPhotoConfig())
	loadScene(t, a, "scene-a", "harbor")
	capturePhoto(t, a, "photo-a", "scene-a", 1280, 720, "warm")
	before := a.SceneGeneration("scene-a")
	unloaded, err := a.UnloadScene("scene-a")
	if err != nil {
		t.Fatalf("UnloadScene failed: %v", err)
	}
	if unloaded.State != impl.SceneUnloaded || unloaded.Generation <= before {
		t.Fatalf("scene = %+v, want the unloaded state with a newer generation", unloaded)
	}
	if _, err := a.Capture("photo-b", "scene-a", 1280, 720, "warm"); !errors.Is(err, impl.ErrSceneUnloaded) {
		t.Fatalf("capture on unloaded scene error = %v, want ErrSceneUnloaded", err)
	}
	if _, ok := a.Photo("photo-a"); !ok {
		t.Fatalf("existing photo disappeared after unloading its scene")
	}
	reloaded, err := a.LoadScene("scene-a", "harbor")
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if reloaded.State != impl.SceneLoaded {
		t.Fatalf("scene = %+v, want the loaded state again", reloaded)
	}
}

func TestLoadAndCaptureRejectDuplicateIdentity(t *testing.T) {
	a := newTestAlbum(t, testPhotoConfig())
	loadScene(t, a, "scene-a", "harbor")
	if _, err := a.LoadScene("scene-a", "harbor"); !errors.Is(err, impl.ErrSceneExists) {
		t.Fatalf("duplicate scene error = %v, want ErrSceneExists", err)
	}
	capturePhoto(t, a, "photo-a", "scene-a", 1280, 720, "warm")
	if _, err := a.Capture("photo-a", "scene-a", 800, 600, "cool"); !errors.Is(err, impl.ErrPhotoExists) {
		t.Fatalf("duplicate photo error = %v, want ErrPhotoExists", err)
	}
	if got := a.PhotoCount("scene-a"); got != 1 {
		t.Fatalf("PhotoCount() = %d, want 1", got)
	}
}

func TestCaptureRejectsInvalidMetadata(t *testing.T) {
	a := newTestAlbum(t, testPhotoConfig())
	loadScene(t, a, "scene-a", "harbor")
	if _, err := a.Capture("photo-a", "scene-a", 0, 720, "warm"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero width error = %v, want ErrInvalidArgument", err)
	}
	if _, err := a.Capture("photo-a", "scene-a", 4097, 720, "warm"); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("oversized width error = %v, want ErrInvalidArgument", err)
	}
	if _, err := a.Capture("photo-a", "scene-a", 1280, 720, ""); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("empty filter error = %v, want ErrInvalidArgument", err)
	}
	if got := a.TotalPhotos(); got != 0 {
		t.Fatalf("TotalPhotos() = %d, want 0", got)
	}
}

func TestCaptureRejectsUnknownOrUnloadedScene(t *testing.T) {
	a := newTestAlbum(t, testPhotoConfig())
	if _, err := a.Capture("photo-a", "scene-missing", 1280, 720, "warm"); !errors.Is(err, impl.ErrSceneNotFound) {
		t.Fatalf("unknown scene error = %v, want ErrSceneNotFound", err)
	}
	loadScene(t, a, "scene-a", "harbor")
	if _, err := a.UnloadScene("scene-a"); err != nil {
		t.Fatalf("UnloadScene failed: %v", err)
	}
	if _, err := a.Capture("photo-a", "scene-a", 1280, 720, "warm"); !errors.Is(err, impl.ErrSceneUnloaded) {
		t.Fatalf("unloaded scene error = %v, want ErrSceneUnloaded", err)
	}
}

func TestPhotoCapacityEnforcedAndReleased(t *testing.T) {
	cfg := testPhotoConfig()
	cfg.MaxPhotos = 2
	a := newTestAlbum(t, cfg)
	loadScene(t, a, "scene-a", "harbor")
	loadScene(t, a, "scene-b", "forest")
	capturePhoto(t, a, "photo-a", "scene-a", 1280, 720, "warm")
	capturePhoto(t, a, "photo-b", "scene-b", 1280, 720, "warm")
	if _, err := a.Capture("photo-c", "scene-b", 1280, 720, "warm"); !errors.Is(err, impl.ErrPhotoCap) {
		t.Fatalf("photo over capacity error = %v, want ErrPhotoCap", err)
	}
	if err := a.DeletePhoto("photo-a"); err != nil {
		t.Fatalf("DeletePhoto failed: %v", err)
	}
	capturePhoto(t, a, "photo-c", "scene-b", 1280, 720, "warm")
	if got := a.TotalPhotos(); got != 2 {
		t.Fatalf("TotalPhotos() = %d, want 2", got)
	}
}

func TestScenePhotoCapEnforced(t *testing.T) {
	cfg := testPhotoConfig()
	cfg.MaxPhotosPerScene = 1
	a := newTestAlbum(t, cfg)
	loadScene(t, a, "scene-a", "harbor")
	loadScene(t, a, "scene-b", "forest")
	capturePhoto(t, a, "photo-a", "scene-a", 1280, 720, "warm")
	if _, err := a.Capture("photo-b", "scene-a", 1280, 720, "warm"); !errors.Is(err, impl.ErrScenePhotoCap) {
		t.Fatalf("scene photo cap error = %v, want ErrScenePhotoCap", err)
	}
	capturePhoto(t, a, "photo-b", "scene-b", 1280, 720, "warm")
	if got := a.PhotoCount("scene-a"); got != 1 {
		t.Fatalf("PhotoCount(scene-a) = %d, want 1", got)
	}
}

func TestSnapshotRestoresScenesAndPhotos(t *testing.T) {
	a := newTestAlbum(t, testPhotoConfig())
	loadScene(t, a, "scene-a", "harbor")
	loadScene(t, a, "scene-b", "forest")
	capturePhoto(t, a, "photo-a", "scene-a", 1920, 1080, "warm")
	capturePhoto(t, a, "photo-b", "scene-b", 1280, 720, "cool")
	if _, err := a.SetFilter("photo-b", "mono"); err != nil {
		t.Fatalf("SetFilter failed: %v", err)
	}
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewPhotoAlbum(testPhotoConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if scene, ok := restored.Scene("scene-a"); !ok || scene.Captures != 1 || scene.State != impl.SceneLoaded {
		t.Fatalf("restored scene = %+v/%v, want one capture", scene, ok)
	}
	if photo, ok := restored.Photo("photo-a"); !ok || photo.Width != 1920 || photo.Filter != "warm" {
		t.Fatalf("restored photo = %+v/%v, want the warm 1920 photo", photo, ok)
	}
	if got := restored.FilterCount("mono"); got != 1 {
		t.Fatalf("restored filter count = %d, want 1", got)
	}
	if photo, ok := restored.Photo("photo-b"); !ok || photo.Generation == 0 {
		t.Fatalf("restored photo-b = %+v/%v, want its generation", photo, ok)
	}
	if _, err := restored.Capture("photo-c", "scene-a", 800, 600, "cool"); err != nil {
		t.Fatalf("Capture after restore failed: %v", err)
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	a := newTestAlbum(t, testPhotoConfig())
	loadScene(t, a, "scene-a", "harbor")
	capturePhoto(t, a, "photo-a", "scene-a", 1280, 720, "warm")
	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := a.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := a.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := a.Restore([]byte("{not-photo")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("bad snapshot error = %v, want ErrBadSnapshot", err)
	}
	if _, ok := a.Photo("photo-a"); !ok {
		t.Fatalf("photo lost after rejected restore")
	}
	if got := a.PhotoCount("scene-a"); got != 1 {
		t.Fatalf("PhotoCount() = %d, want 1", got)
	}
}

func TestConcurrentCaptureDifferentScenes(t *testing.T) {
	cfg := testPhotoConfig()
	cfg.MaxScenes = 16
	cfg.MaxPhotos = 16
	cfg.MaxPhotosPerScene = 2
	a := newTestAlbum(t, cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		loadScene(t, a, fmt.Sprintf("scene-c%02d", i), "harbor")
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = a.Capture(fmt.Sprintf("photo-c%02d", i), fmt.Sprintf("scene-c%02d", i), 1280, 720, "warm")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("capture %d failed: %v", i, err)
		}
	}
	if got := a.Stats().Photos; got != workers {
		t.Fatalf("Stats().Photos = %d, want %d", got, workers)
	}
	for i := 0; i < workers; i++ {
		if got := a.PhotoCount(fmt.Sprintf("scene-c%02d", i)); got != 1 {
			t.Fatalf("scene %d photos = %d, want 1", i, got)
		}
	}
}
