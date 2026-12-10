package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// Errors reported by the image signature cache.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrImageConflict     = errors.New("image reference conflicts with the digest")
	ErrImageNotFound     = errors.New("image not found")
	ErrImageCapacity     = errors.New("image capacity reached")
	ErrSignatureExists   = errors.New("signature already recorded")
	ErrSignatureNotFound = errors.New("signature not found")
	ErrSignatureCapacity = errors.New("signature capacity reached")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// Config bounds one signature cache.
type Config struct {
	// MaxImages caps the number of images that are not yet reclaimed.
	MaxImages int
	// MaxSignaturesPerImage caps how many live signatures one digest may
	// carry.
	MaxSignaturesPerImage int
	// MaxSignerBytes caps the length of one signer identifier.
	MaxSignerBytes int
	// ImageRetention is how many generations a revoked signature or an
	// empty image stays authoritative before it may be reclaimed.
	ImageRetention uint64
}

// SignatureSpec is the caller supplied definition of one image signature.
type SignatureSpec struct {
	Digest    string
	ImageRef  string
	Signer    string
	Signature string
}

// SignatureRecord is the externally visible state of one signature.
type SignatureRecord struct {
	Digest     string
	ImageRef   string
	Signer     string
	Active     bool
	Revision   uint64
	Generation uint64
}

// VerificationRecord is the externally visible outcome of one digest
// verification.
type VerificationRecord struct {
	Digest      string
	ImageRef    string
	Trusted     bool
	Reason      string
	SignerCount int
	Revision    uint64
	Generation  uint64
}

// ImageRecord is the externally visible state of one image digest.
type ImageRecord struct {
	Digest         string
	ImageRef       string
	SignatureCount int
	Verified       bool
	Cached         bool
	Revision       uint64
	Generation     uint64
}

// CompactReport reports the outcome of one compaction pass.
type CompactReport struct {
	ReclaimedSignatures int
	ReclaimedImages     int
	RemainingImages     int
	Generation          uint64
}

// Stats counts the activity of one signature cache.
type Stats struct {
	Images              int
	Signatures          int
	VerifiedImages      int
	CachedDigests       int
	Added               uint64
	Revoked             uint64
	Verifications       uint64
	Computations        uint64
	CacheHits           uint64
	Invalidations       uint64
	Compactions         uint64
	ReclaimedSignatures uint64
	ReclaimedImages     uint64
	Generation          uint64
	Revision            uint64
}

// ImageSignatureCache keeps the image digest table, the signature table and
// the verification cache coupled through one revision and one generation; a
// digest lookup and a cached verification resolve through the digest index
// instead of walking every image.
type ImageSignatureCache struct {
	cfg            Config
	mu             sync.Mutex
	generation     uint64
	revision       uint64
	images         map[string]*imageEntry
	signatures     map[string]map[string]*signatureEntry
	cache          map[string]*verificationEntry
	stats          Stats
	lastCompaction CompactReport
}

// imageEntry is the private record of one image digest. An image that lost
// every signature stays until its retention window is exhausted.
type imageEntry struct {
	Digest     string `json:"digest"`
	ImageRef   string `json:"image_ref"`
	Revision   uint64 `json:"revision"`
	Generation uint64 `json:"generation"`
	EmptyAt    uint64 `json:"empty_at,omitempty"`
	// Active is maintained incrementally so verification never has to walk
	// the signature bucket. It is rebuilt from the signatures on restore.
	Active int `json:"-"`
}

// signatureEntry is the private record of one signature. Revoked signatures
// stay as tombstones until the retention window is exhausted.
type signatureEntry struct {
	Digest     string `json:"digest"`
	ImageRef   string `json:"image_ref"`
	Signer     string `json:"signer"`
	Signature  string `json:"signature"`
	Active     bool   `json:"active"`
	Revision   uint64 `json:"revision"`
	Generation uint64 `json:"generation"`
	RevokedAt  uint64 `json:"revoked_at,omitempty"`
}

// verificationEntry is the private cached outcome of one digest verification.
type verificationEntry struct {
	Digest      string `json:"digest"`
	ImageRef    string `json:"image_ref"`
	Trusted     bool   `json:"trusted"`
	Reason      string `json:"reason,omitempty"`
	SignerCount int    `json:"signer_count"`
	Revision    uint64 `json:"revision"`
	Generation  uint64 `json:"generation"`
}

// imageCacheSnapshot is the serialized form written by Snapshot.
type imageCacheSnapshot struct {
	Config         Config              `json:"config"`
	Generation     uint64              `json:"generation"`
	Revision       uint64              `json:"revision"`
	Images         []imageEntry        `json:"images"`
	Signatures     []signatureEntry    `json:"signatures"`
	Cache          []verificationEntry `json:"cache"`
	Stats          Stats               `json:"stats"`
	LastCompaction CompactReport       `json:"last_compaction"`
}

const snapshotFormat = "gsb.image-signature-cache.v1"

type snapshotEnvelope struct {
	Format   string          `json:"format"`
	Payload  json.RawMessage `json:"payload"`
	Checksum string          `json:"checksum"`
}

// NewImageSignatureCache builds an empty cache with the given bounds.
func NewImageSignatureCache(cfg Config) *ImageSignatureCache {
	return &ImageSignatureCache{
		cfg:        cfg,
		generation: 1,
		images:     make(map[string]*imageEntry),
		signatures: make(map[string]map[string]*signatureEntry),
		cache:      make(map[string]*verificationEntry),
		stats:      Stats{Generation: 1},
	}
}

// Config returns the bounds the cache was built with.
func (c *ImageSignatureCache) Config() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds of the cache. A degenerate configuration is
// rejected without changing the cache or its existing records. A new bound
// below the current usage never evicts a record.
func (c *ImageSignatureCache) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	return nil
}

// AddSignature records one live signature for a digest at the current
// generation. Empty fields, an oversized signer, a conflicting image
// reference, a duplicate signer for the digest, a full signature bucket and a
// full image table are rejected; a rejected signature changes nothing.
func (c *ImageSignatureCache) AddSignature(spec SignatureSpec) (SignatureRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if spec.Digest == "" || spec.ImageRef == "" || spec.Signer == "" || spec.Signature == "" ||
		len(spec.Signer) > c.cfg.MaxSignerBytes {
		return SignatureRecord{}, ErrInvalidArgument
	}

	img := c.images[spec.Digest]
	if img != nil {
		if img.ImageRef != spec.ImageRef {
			return SignatureRecord{}, ErrImageConflict
		}
	} else if len(c.images) >= c.cfg.MaxImages {
		return SignatureRecord{}, ErrImageCapacity
	}

	bucket := c.signatures[spec.Digest]
	if bucket != nil {
		if _, exists := bucket[spec.Signer]; exists {
			return SignatureRecord{}, ErrSignatureExists
		}
	}
	if img != nil && img.Active >= c.cfg.MaxSignaturesPerImage {
		return SignatureRecord{}, ErrSignatureCapacity
	}

	c.revision++
	c.stats.Revision = c.revision

	if img == nil {
		img = &imageEntry{
			Digest:     spec.Digest,
			ImageRef:   spec.ImageRef,
			Revision:   c.revision,
			Generation: c.generation,
		}
		c.images[spec.Digest] = img
		c.stats.Images = len(c.images)
	} else {
		img.Revision = c.revision
		img.EmptyAt = 0
	}
	img.Active++

	if bucket == nil {
		bucket = make(map[string]*signatureEntry)
		c.signatures[spec.Digest] = bucket
	}
	entry := &signatureEntry{
		Digest:     spec.Digest,
		ImageRef:   spec.ImageRef,
		Signer:     spec.Signer,
		Signature:  spec.Signature,
		Active:     true,
		Revision:   c.revision,
		Generation: c.generation,
	}
	bucket[spec.Signer] = entry

	c.stats.Signatures++
	c.stats.Added++
	c.dropCachedLocked(spec.Digest, true)

	return signatureRecord(entry), nil
}

// RevokeSignature marks one live signature as revoked, drops the cached
// verification of its digest and advances the revision. Unknown signatures
// and already revoked signatures are rejected.
func (c *ImageSignatureCache) RevokeSignature(digest, signer string) (SignatureRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if digest == "" || signer == "" {
		return SignatureRecord{}, ErrInvalidArgument
	}
	img, ok := c.images[digest]
	if !ok {
		return SignatureRecord{}, ErrImageNotFound
	}
	bucket := c.signatures[digest]
	entry, ok := bucket[signer]
	if !ok || !entry.Active {
		return SignatureRecord{}, ErrSignatureNotFound
	}

	c.revision++
	c.stats.Revision = c.revision

	entry.Active = false
	entry.Revision = c.revision
	entry.RevokedAt = c.generation
	img.Revision = c.revision
	img.Active--
	if img.Active == 0 {
		img.EmptyAt = c.generation
	}

	c.stats.Signatures--
	c.stats.Revoked++
	c.dropCachedLocked(digest, true)

	return signatureRecord(entry), nil
}

// HasSignature reports whether one live signature exists for a digest.
func (c *ImageSignatureCache) HasSignature(digest, signer string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if digest == "" || signer == "" {
		return false
	}
	entry := c.signatures[digest][signer]
	return entry != nil && entry.Active
}

// Signature reports one stored signature, active or revoked, without
// exposing the private record.
func (c *ImageSignatureCache) Signature(digest, signer string) (SignatureRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if digest == "" || signer == "" {
		return SignatureRecord{}, false
	}
	entry := c.signatures[digest][signer]
	if entry == nil {
		return SignatureRecord{}, false
	}
	return signatureRecord(entry), true
}

// Signatures reports the live signatures of one digest ordered by signer.
func (c *ImageSignatureCache) Signatures(digest string) []SignatureRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	bucket := c.signatures[digest]
	records := make([]SignatureRecord, 0, len(bucket))
	for _, entry := range bucket {
		if entry.Active {
			records = append(records, signatureRecord(entry))
		}
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].Signer < records[j].Signer
	})
	return records
}

// Verify resolves one digest through the signature index and caches the
// outcome. An empty digest and an unknown image are rejected. A cached
// outcome is returned without recomputing; only the first concurrent
// verification of one digest may compute and cache the outcome.
func (c *ImageSignatureCache) Verify(digest string) (VerificationRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if digest == "" {
		return VerificationRecord{}, ErrInvalidArgument
	}
	img, ok := c.images[digest]
	if !ok {
		return VerificationRecord{}, ErrImageNotFound
	}

	if cached := c.cache[digest]; cached != nil {
		c.stats.Verifications++
		c.stats.CacheHits++
		return verificationRecord(cached), nil
	}

	trusted := img.Active > 0
	reason := ""
	if !trusted {
		reason = "no active signatures"
	}
	entry := &verificationEntry{
		Digest:      digest,
		ImageRef:    img.ImageRef,
		Trusted:     trusted,
		Reason:      reason,
		SignerCount: img.Active,
		Revision:    c.revision,
		Generation:  c.generation,
	}
	c.cache[digest] = entry
	c.stats.CachedDigests++
	if trusted {
		c.stats.VerifiedImages++
	}
	c.stats.Verifications++
	c.stats.Computations++

	return verificationRecord(entry), nil
}

// Verification reports the cached outcome of one digest verification.
func (c *ImageSignatureCache) Verification(digest string) (VerificationRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if digest == "" {
		return VerificationRecord{}, false
	}
	entry := c.cache[digest]
	if entry == nil {
		return VerificationRecord{}, false
	}
	return verificationRecord(entry), true
}

// InvalidateVerification drops the cached outcome of one digest and advances
// no revision. An unknown image is rejected; a digest without a cached
// outcome is a no-op.
func (c *ImageSignatureCache) InvalidateVerification(digest string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if digest == "" {
		return ErrInvalidArgument
	}
	if _, ok := c.images[digest]; !ok {
		return ErrImageNotFound
	}
	c.dropCachedLocked(digest, true)
	return nil
}

// Image reports one image digest without exposing the private record.
func (c *ImageSignatureCache) Image(digest string) (ImageRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	img := c.images[digest]
	if img == nil {
		return ImageRecord{}, false
	}
	return c.imageRecordLocked(img), true
}

// Images reports every stored image ordered by digest.
func (c *ImageSignatureCache) Images() []ImageRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	records := make([]ImageRecord, 0, len(c.images))
	for _, img := range c.images {
		records = append(records, c.imageRecordLocked(img))
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].Digest < records[j].Digest
	})
	return records
}

// ImageCount reports how many image digests the cache holds.
func (c *ImageSignatureCache) ImageCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.images)
}

// SignatureCount reports how many live signatures the cache holds.
func (c *ImageSignatureCache) SignatureCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.Signatures
}

// VerifiedImageCount reports how many images carry a trusted cached outcome.
func (c *ImageSignatureCache) VerifiedImageCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats.VerifiedImages
}

// CachedDigestCount reports how many digests carry a cached verification.
func (c *ImageSignatureCache) CachedDigestCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.cache)
}

// RotateGeneration advances the cache generation and returns the new value.
func (c *ImageSignatureCache) RotateGeneration() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	c.stats.Generation = c.generation
	return c.generation
}

// Generation returns the current cache generation.
func (c *ImageSignatureCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Revision returns the cache wide revision that records are stamped with.
func (c *ImageSignatureCache) Revision() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revision
}

// Compact reclaims revoked signatures and empty images whose retention
// window is exhausted. Live signatures and images that still carry one are
// never reclaimed.
func (c *ImageSignatureCache) Compact() (CompactReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	reclaimedSignatures := 0
	reclaimedImages := 0
	for digest, img := range c.images {
		bucket := c.signatures[digest]
		for signer, entry := range bucket {
			if !entry.Active && c.expiredLocked(entry.RevokedAt) {
				delete(bucket, signer)
				reclaimedSignatures++
			}
		}

		if img.Active == 0 && c.expiredLocked(img.EmptyAt) {
			for signer := range bucket {
				delete(bucket, signer)
				reclaimedSignatures++
			}
			delete(c.signatures, digest)
			c.dropCachedLocked(digest, true)
			delete(c.images, digest)
			reclaimedImages++
			continue
		}
		if len(bucket) == 0 {
			delete(c.signatures, digest)
		}
	}

	c.stats.Compactions++
	c.stats.ReclaimedSignatures += uint64(reclaimedSignatures)
	c.stats.ReclaimedImages += uint64(reclaimedImages)
	c.stats.Images = len(c.images)

	// Dropping every bucket still keeps the old map's bucket array alive in
	// Go. Replacing the maps once they are empty lets the large backing
	// storage be collected after a full reclamation.
	if len(c.images) == 0 {
		c.images = make(map[string]*imageEntry)
	}
	if len(c.signatures) == 0 {
		c.signatures = make(map[string]map[string]*signatureEntry)
	}
	if len(c.cache) == 0 {
		c.cache = make(map[string]*verificationEntry)
	}

	report := CompactReport{
		ReclaimedSignatures: reclaimedSignatures,
		ReclaimedImages:     reclaimedImages,
		RemainingImages:     len(c.images),
		Generation:          c.generation,
	}
	c.lastCompaction = report
	return report, nil
}

// LastCompaction reports the outcome of the latest compaction pass.
func (c *ImageSignatureCache) LastCompaction() CompactReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastCompaction
}

// Stats reports the counters of the cache.
func (c *ImageSignatureCache) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Images = len(c.images)
	stats.CachedDigests = len(c.cache)
	stats.Generation = c.generation
	stats.Revision = c.revision
	return stats
}

// Snapshot exports the whole cache as opaque bytes.
func (c *ImageSignatureCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	snapshot := imageCacheSnapshot{
		Config:         c.cfg,
		Generation:     c.generation,
		Revision:       c.revision,
		Images:         make([]imageEntry, 0, len(c.images)),
		Signatures:     make([]signatureEntry, 0),
		Cache:          make([]verificationEntry, 0, len(c.cache)),
		Stats:          c.stats,
		LastCompaction: c.lastCompaction,
	}
	for _, img := range c.images {
		snapshot.Images = append(snapshot.Images, *img)
	}
	for _, bucket := range c.signatures {
		for _, entry := range bucket {
			snapshot.Signatures = append(snapshot.Signatures, *entry)
		}
	}
	for _, entry := range c.cache {
		snapshot.Cache = append(snapshot.Cache, *entry)
	}
	sort.Slice(snapshot.Images, func(i, j int) bool {
		return snapshot.Images[i].Digest < snapshot.Images[j].Digest
	})
	sort.Slice(snapshot.Signatures, func(i, j int) bool {
		if snapshot.Signatures[i].Digest != snapshot.Signatures[j].Digest {
			return snapshot.Signatures[i].Digest < snapshot.Signatures[j].Digest
		}
		return snapshot.Signatures[i].Signer < snapshot.Signatures[j].Signer
	})
	sort.Slice(snapshot.Cache, func(i, j int) bool {
		return snapshot.Cache[i].Digest < snapshot.Cache[j].Digest
	})

	snapshot.Stats.Images = len(snapshot.Images)
	snapshot.Stats.Signatures = 0
	for i := range snapshot.Signatures {
		if snapshot.Signatures[i].Active {
			snapshot.Stats.Signatures++
		}
	}
	snapshot.Stats.CachedDigests = len(snapshot.Cache)
	snapshot.Stats.VerifiedImages = 0
	for i := range snapshot.Cache {
		if snapshot.Cache[i].Trusted {
			snapshot.Stats.VerifiedImages++
		}
	}
	snapshot.Stats.Generation = c.generation
	snapshot.Stats.Revision = c.revision

	payload, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	envelope := snapshotEnvelope{
		Format:   snapshotFormat,
		Payload:  payload,
		Checksum: hex.EncodeToString(sum[:]),
	}
	return json.Marshal(envelope)
}

// Restore replaces the whole cache with an opaque snapshot. A malformed,
// truncated or empty snapshot is rejected as a whole; the current images,
// signatures, cached outcomes, revision, generation and counters stay
// untouched.
func (c *ImageSignatureCache) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return ErrBadSnapshot
	}
	if envelope.Format != snapshotFormat || len(envelope.Payload) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.Payload)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}
	var snapshot imageCacheSnapshot
	if err := json.Unmarshal(envelope.Payload, &snapshot); err != nil {
		return ErrBadSnapshot
	}

	restored, err := decodeSnapshot(snapshot)
	if err != nil {
		return ErrBadSnapshot
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = restored.cfg
	c.generation = restored.generation
	c.revision = restored.revision
	c.images = restored.images
	c.signatures = restored.signatures
	c.cache = restored.cache
	c.stats = restored.stats
	c.lastCompaction = restored.lastCompaction
	return nil
}

// validConfig reports whether the bounds are usable.
func validConfig(cfg Config) bool {
	return cfg.MaxImages > 0 &&
		cfg.MaxSignaturesPerImage > 0 &&
		cfg.MaxSignerBytes > 0 &&
		cfg.ImageRetention > 0
}

func signatureRecord(entry *signatureEntry) SignatureRecord {
	return SignatureRecord{
		Digest:     entry.Digest,
		ImageRef:   entry.ImageRef,
		Signer:     entry.Signer,
		Active:     entry.Active,
		Revision:   entry.Revision,
		Generation: entry.Generation,
	}
}

func verificationRecord(entry *verificationEntry) VerificationRecord {
	return VerificationRecord{
		Digest:      entry.Digest,
		ImageRef:    entry.ImageRef,
		Trusted:     entry.Trusted,
		Reason:      entry.Reason,
		SignerCount: entry.SignerCount,
		Revision:    entry.Revision,
		Generation:  entry.Generation,
	}
}

func (c *ImageSignatureCache) imageRecordLocked(img *imageEntry) ImageRecord {
	cached := c.cache[img.Digest]
	return ImageRecord{
		Digest:         img.Digest,
		ImageRef:       img.ImageRef,
		SignatureCount: img.Active,
		Verified:       cached != nil && cached.Trusted,
		Cached:         cached != nil,
		Revision:       img.Revision,
		Generation:     img.Generation,
	}
}

// dropCachedLocked removes one cached outcome. When invalidated is true the
// removal is also counted as an explicit invalidation.
func (c *ImageSignatureCache) dropCachedLocked(digest string, invalidated bool) bool {
	entry := c.cache[digest]
	if entry == nil {
		return false
	}
	delete(c.cache, digest)
	c.stats.CachedDigests--
	if entry.Trusted {
		c.stats.VerifiedImages--
	}
	if invalidated {
		c.stats.Invalidations++
	}
	return true
}

func (c *ImageSignatureCache) expiredLocked(at uint64) bool {
	if at == 0 || at > c.generation {
		return false
	}
	return c.generation-at > c.cfg.ImageRetention
}

func decodeSnapshot(snapshot imageCacheSnapshot) (*ImageSignatureCache, error) {
	if !validConfig(snapshot.Config) || snapshot.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	c := &ImageSignatureCache{
		cfg:        snapshot.Config,
		generation: snapshot.Generation,
		revision:   snapshot.Revision,
		images:     make(map[string]*imageEntry, len(snapshot.Images)),
		signatures: make(map[string]map[string]*signatureEntry),
		cache:      make(map[string]*verificationEntry, len(snapshot.Cache)),
		stats:      snapshot.Stats,
	}

	for _, item := range snapshot.Images {
		if item.Digest == "" || item.ImageRef == "" ||
			item.Generation == 0 || item.Generation > snapshot.Generation ||
			item.Revision > snapshot.Revision ||
			item.EmptyAt > snapshot.Generation {
			return nil, ErrBadSnapshot
		}
		if _, exists := c.images[item.Digest]; exists {
			return nil, ErrBadSnapshot
		}
		copy := item
		copy.Active = 0
		c.images[item.Digest] = &copy
	}

	activeSignatures := 0
	for _, item := range snapshot.Signatures {
		if item.Digest == "" || item.ImageRef == "" || item.Signer == "" || item.Signature == "" ||
			item.Generation == 0 || item.Generation > snapshot.Generation ||
			item.Revision > snapshot.Revision {
			return nil, ErrBadSnapshot
		}
		img := c.images[item.Digest]
		if img == nil || img.ImageRef != item.ImageRef {
			return nil, ErrBadSnapshot
		}
		bucket := c.signatures[item.Digest]
		if bucket == nil {
			bucket = make(map[string]*signatureEntry)
			c.signatures[item.Digest] = bucket
		}
		if _, exists := bucket[item.Signer]; exists {
			return nil, ErrBadSnapshot
		}
		if item.Active {
			if item.RevokedAt != 0 {
				return nil, ErrBadSnapshot
			}
			img.Active++
			activeSignatures++
		} else if item.RevokedAt == 0 || item.RevokedAt > snapshot.Generation || item.RevokedAt < item.Generation {
			return nil, ErrBadSnapshot
		}
		copy := item
		bucket[item.Signer] = &copy
	}

	for _, img := range c.images {
		if img.Active > 0 {
			img.EmptyAt = 0
		} else if img.EmptyAt == 0 {
			return nil, ErrBadSnapshot
		}
	}

	trustedCache := 0
	for _, item := range snapshot.Cache {
		if item.Digest == "" || item.Revision > snapshot.Revision ||
			item.Generation == 0 || item.Generation > snapshot.Generation {
			return nil, ErrBadSnapshot
		}
		img := c.images[item.Digest]
		if img == nil || img.ImageRef != item.ImageRef {
			return nil, ErrBadSnapshot
		}
		if _, exists := c.cache[item.Digest]; exists {
			return nil, ErrBadSnapshot
		}
		if item.SignerCount != img.Active || item.Trusted != (img.Active > 0) {
			return nil, ErrBadSnapshot
		}
		if !item.Trusted && item.Reason == "" {
			return nil, ErrBadSnapshot
		}
		copy := item
		c.cache[item.Digest] = &copy
		if item.Trusted {
			trustedCache++
		}
	}

	if snapshot.Stats.Images != len(c.images) ||
		snapshot.Stats.Signatures != activeSignatures ||
		snapshot.Stats.CachedDigests != len(c.cache) ||
		snapshot.Stats.VerifiedImages != trustedCache ||
		snapshot.Stats.Generation != snapshot.Generation ||
		snapshot.Stats.Revision != snapshot.Revision ||
		snapshot.LastCompaction.Generation > snapshot.Generation {
		return nil, ErrBadSnapshot
	}

	c.stats = snapshot.Stats
	c.lastCompaction = snapshot.LastCompaction
	return c, nil
}
