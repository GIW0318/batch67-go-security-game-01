package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the build cache.
var (
	ErrInvalidArgument      = errors.New("invalid argument")
	ErrInvalidConfig        = errors.New("invalid config")
	ErrBadSnapshot          = errors.New("malformed snapshot")
	ErrNotFound             = errors.New("blob not found")
	ErrArtifactSizeConflict = errors.New("digest stored with a different size")
	ErrCacheByteCeiling     = errors.New("byte budget exceeded")
	ErrBudgetUnderUsed      = errors.New("budget below used bytes")
	ErrArtifactSlotsFull    = errors.New("blob table limit reached")
	ErrHolderAlreadyPinned  = errors.New("holder already pins blob")
	ErrHolderNotPinned      = errors.New("holder does not pin blob")
)

// CacheConfig bounds one cache.
type CacheConfig struct {
	MaxBytes int64
	MaxBlobs int
}

// Blob describes one content addressed build artifact.
type Blob struct {
	Digest    string
	MediaType string
	Size      int64
	Refs      int
	Pinned    bool
}

// CacheStats counts the activity of one cache.
type CacheStats struct {
	Puts      int   `json:"puts"`
	Gets      int   `json:"gets"`
	Hits      int   `json:"hits"`
	Misses    int   `json:"misses"`
	Pins      int   `json:"pins"`
	Unpins    int   `json:"unpins"`
	GCs       int   `json:"gcs"`
	Evicted   int   `json:"evicted"`
	Rejected  int   `json:"rejected"`
	Blobs     int   `json:"blobs"`
	Pinned    int   `json:"pinned"`
	BytesUsed int64 `json:"bytes_used"`
	Budget    int64 `json:"budget"`
}

// GCResult reports one mark-and-sweep pass.
type GCResult struct {
	Evicted    []string
	FreedBytes int64
	Generation uint64
	Remaining  int
}

// VerifyReport reports the recomputed accounting of the cache.
type VerifyReport struct {
	Blobs      int
	Pinned     int
	Refs       int
	BytesUsed  int64
	Budget     int64
	Generation uint64
	Consistent bool
}

// BlobSnapshotEntry is the serialized form of one blob.
type BlobSnapshotEntry struct {
	Digest    string `json:"digest"`
	MediaType string `json:"media_type"`
	Size      int64  `json:"size"`
	Refs      int    `json:"refs"`
	Pinned    bool   `json:"pinned"`
}

// PinSnapshotEntry is the serialized form of one holder lease.
type PinSnapshotEntry struct {
	Digest string `json:"digest"`
	Holder string `json:"holder"`
}

// CacheSnapshot is the serialized form written by Snapshot and accepted by
// Restore.
type CacheSnapshot struct {
	Version    int                 `json:"version"`
	Generation uint64              `json:"generation"`
	Budget     int64               `json:"budget"`
	ByteUsed   int64               `json:"byte_used"`
	Blobs      []BlobSnapshotEntry `json:"blobs"`
	Pins       []PinSnapshotEntry  `json:"pins"`
	Stats      CacheStats          `json:"stats"`
}

// CASBuildCache stores build artifacts by digest with byte and pin accounting.
type CASBuildCache struct {
	cfg        CacheConfig
	mu         sync.Mutex
	generation uint64
	blobs      map[string]*blobRecord
	pins       map[string]map[string]bool
	stats      CacheStats
}

// blobRecord is the immutable part of one cached artifact.
type blobRecord struct {
	digest    string
	mediaType string
	size      int64
}

// NewCASBuildCache builds a usable, empty cache with the given bounds.
func NewCASBuildCache(cfg CacheConfig) *CASBuildCache {
	return &CASBuildCache{
		cfg:   cfg,
		blobs: make(map[string]*blobRecord),
		pins:  make(map[string]map[string]bool),
	}
}

// Config returns the bounds the cache was built with.
func (c *CASBuildCache) Config() CacheConfig {
	return c.cfg
}

// Configure replaces the bounds without dropping stored blobs.
func (c *CASBuildCache) Configure(cfg CacheConfig) error {
	return errNotImplemented
}

// SetBudget replaces the byte budget.
func (c *CASBuildCache) SetBudget(bytes int64) error {
	return errNotImplemented
}

// Put stores one artifact and returns its accounting view.
func (c *CASBuildCache) Put(blob Blob) (Blob, error) {
	return Blob{}, errNotImplemented
}

// Get returns one stored artifact.
func (c *CASBuildCache) Get(digest string) (Blob, error) {
	return Blob{}, errNotImplemented
}

// Pin registers one holder lease on a stored artifact.
func (c *CASBuildCache) Pin(digest, holder string) (Blob, error) {
	return Blob{}, errNotImplemented
}

// Unpin removes one holder lease from a stored artifact.
func (c *CASBuildCache) Unpin(digest, holder string) (Blob, error) {
	return Blob{}, errNotImplemented
}

// GC sweeps every artifact that has no holder lease.
func (c *CASBuildCache) GC() (GCResult, error) {
	return GCResult{}, errNotImplemented
}

// Verify recomputes the accounting from stored blobs and holder leases.
func (c *CASBuildCache) Verify() (VerifyReport, error) {
	return VerifyReport{}, errNotImplemented
}

// Lookup returns one stored artifact without touching counters.
func (c *CASBuildCache) Lookup(digest string) (Blob, bool) {
	return Blob{}, false
}

// Stats reports the counters of the cache.
func (c *CASBuildCache) Stats() CacheStats {
	return CacheStats{}
}

// Generation reports the current sweep generation.
func (c *CASBuildCache) Generation() uint64 {
	return 0
}

// Snapshot serializes budget, usage, blobs, holder leases and counters.
func (c *CASBuildCache) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole cache state with one snapshot atomically.
func (c *CASBuildCache) Restore(data []byte) error {
	return errNotImplemented
}
