package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the photo album.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrSceneExists     = errors.New("scene already exists")
	ErrSceneNotFound   = errors.New("scene not found")
	ErrSceneUnloaded   = errors.New("scene is unloaded")
	ErrPhotoExists     = errors.New("photo already exists")
	ErrPhotoNotFound   = errors.New("photo not found")
	ErrPhotoCap        = errors.New("photo capacity exhausted")
	ErrSceneCap        = errors.New("scene capacity exhausted")
	ErrScenePhotoCap   = errors.New("scene photo capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Scene states kept by the album.
const (
	SceneLoaded   = "loaded"
	SceneUnloaded = "unloaded"
)

// PhotoConfig bounds one photo album.
type PhotoConfig struct {
	MaxScenes         int
	MaxPhotos         int
	MaxPhotosPerScene int
	MaxWidth          int
	MaxHeight         int
}

// Scene is one photo scene and its capture counter.
type Scene struct {
	ID         string
	Location   string
	Captures   int
	Generation uint64
	State      string
}

// Photo is one captured photo and its metadata.
type Photo struct {
	ID         string
	Scene      string
	Width      int
	Height     int
	Filter     string
	Generation uint64
}

// PhotoStats counts the activity of one album.
type PhotoStats struct {
	Scenes   int
	Loaded   int
	Unloaded int
	Photos   int
	Filters  int
	Captures int
	Deletes  int
	Refused  int
}

// PhotoAlbum tracks loaded scenes, captured photos and filter use.
type PhotoAlbum struct {
	cfg     PhotoConfig
	mu      sync.Mutex
	seq     uint64
	scenes  map[string]*sceneEntry
	photos  map[string]*photoEntry
	order   []string
	filters map[string]int
	stats   PhotoStats
}

// sceneEntry is one scene and its photo index.
type sceneEntry struct {
	scene  Scene
	photos []string
}

// photoEntry is one photo and its filter metadata.
type photoEntry struct {
	photo Photo
}

// NewPhotoAlbum builds an empty album with the given bounds.
func NewPhotoAlbum(cfg PhotoConfig) *PhotoAlbum {
	return &PhotoAlbum{
		cfg:     cfg,
		scenes:  make(map[string]*sceneEntry),
		photos:  make(map[string]*photoEntry),
		filters: make(map[string]int),
	}
}

// Configure replaces the bounds of the album.
func (a *PhotoAlbum) Configure(cfg PhotoConfig) error {
	return errNotImplemented
}

// Config returns the bounds the album was built with.
func (a *PhotoAlbum) Config() PhotoConfig {
	return a.cfg
}

// LoadScene loads one scene for captures.
func (a *PhotoAlbum) LoadScene(sceneID, location string) (Scene, error) {
	return Scene{}, errNotImplemented
}

// UnloadScene unloads one scene and advances its generation.
func (a *PhotoAlbum) UnloadScene(sceneID string) (Scene, error) {
	return Scene{}, errNotImplemented
}

// Scene returns the public view of one scene.
func (a *PhotoAlbum) Scene(sceneID string) (Scene, bool) {
	return Scene{}, false
}

// Scenes lists scene identifiers in insertion order.
func (a *PhotoAlbum) Scenes() []string {
	return nil
}

// Capture stores one photo taken in a loaded scene.
func (a *PhotoAlbum) Capture(photoID, sceneID string, width, height int, filter string) (Photo, error) {
	return Photo{}, errNotImplemented
}

// DeletePhoto removes one photo and frees its capacity.
func (a *PhotoAlbum) DeletePhoto(photoID string) error {
	return errNotImplemented
}

// Photo returns the public view of one photo.
func (a *PhotoAlbum) Photo(photoID string) (Photo, bool) {
	return Photo{}, false
}

// Photos lists photo identifiers in insertion order.
func (a *PhotoAlbum) Photos() []string {
	return nil
}

// PhotosIn lists the photos captured in one scene.
func (a *PhotoAlbum) PhotosIn(sceneID string) []string {
	return nil
}

// SetFilter changes the filter of one photo and advances its generation.
func (a *PhotoAlbum) SetFilter(photoID, filter string) (Photo, error) {
	return Photo{}, errNotImplemented
}

// PhotoCount reports the photos captured in one scene.
func (a *PhotoAlbum) PhotoCount(sceneID string) int {
	return 0
}

// TotalPhotos reports the photos in the album.
func (a *PhotoAlbum) TotalPhotos() int {
	return 0
}

// SceneGeneration reports the current generation of one scene.
func (a *PhotoAlbum) SceneGeneration(sceneID string) uint64 {
	return 0
}

// PhotoGeneration reports the current generation of one photo.
func (a *PhotoAlbum) PhotoGeneration(photoID string) uint64 {
	return 0
}

// State reports the load state of one scene.
func (a *PhotoAlbum) State(sceneID string) string {
	return ""
}

// FilterCount reports how many photos use one filter.
func (a *PhotoAlbum) FilterCount(filter string) int {
	return 0
}

// LoadedCount reports the loaded scenes.
func (a *PhotoAlbum) LoadedCount() int {
	return 0
}

// Stats reports the counters of the album.
func (a *PhotoAlbum) Stats() PhotoStats {
	return PhotoStats{}
}

// Snapshot exports the scenes, photos, filters and counters.
func (a *PhotoAlbum) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole album state with a snapshot.
func (a *PhotoAlbum) Restore(data []byte) error {
	return errNotImplemented
}

// Reset clears the album and its counters.
func (a *PhotoAlbum) Reset() error {
	return errNotImplemented
}

// Usage reports the number of photos.
func (a *PhotoAlbum) Usage() int {
	return 0
}

// Order lists photo identifiers in insertion order.
func (a *PhotoAlbum) Order() []string {
	return nil
}

// photoSnapshot is the serialized form written by Snapshot.
type photoSnapshot struct {
	Config  PhotoConfig
	Seq     uint64
	Scenes  []Scene
	Photos  []Photo
	Filters map[string]int
	Stats   PhotoStats
}

// marshalPhotoSnapshot encodes a snapshot.
func marshalPhotoSnapshot(snap photoSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validPhotoConfig reports whether the bounds are usable.
func validPhotoConfig(cfg PhotoConfig) bool {
	return cfg.MaxScenes > 0 && cfg.MaxPhotos > 0 && cfg.MaxPhotosPerScene > 0 && cfg.MaxWidth > 0 && cfg.MaxHeight > 0
}
