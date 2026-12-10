package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the SBOM attach ledger.
var (
	ErrInvalidArgument       = errors.New("invalid argument")
	ErrImageExists           = errors.New("image already registered")
	ErrImageNotFound         = errors.New("image not found")
	ErrImageCapacity         = errors.New("image capacity reached")
	ErrSBOMAttached          = errors.New("sbom already attached")
	ErrSBOMNotAttached       = errors.New("sbom not attached")
	ErrComponentConflict     = errors.New("component licence conflict")
	ErrComponentDuplicate    = errors.New("component duplicate in sbom")
	ErrComponentCapacity     = errors.New("component capacity reached")
	ErrComponentLinkCapacity = errors.New("component link capacity reached")
	ErrBadSnapshot           = errors.New("malformed snapshot")
)

// Image states kept by the ledger.
const (
	ImagePending  = "pending"
	ImageAttached = "attached"
)

// Config bounds one SBOM attach ledger.
type Config struct {
	// MaxImages caps the number of live images. A removed image releases its
	// slot immediately while its tombstone stays on the books.
	MaxImages int
	// MaxComponentsPerImage caps how many components one attached SBOM may
	// carry.
	MaxComponentsPerImage int
	// MaxComponentLinks caps the total number of live image to component
	// links.
	MaxComponentLinks int
	// MaxUniqueComponents caps the number of distinct component identities
	// the index may hold.
	MaxUniqueComponents int
	// RetentionGenerations is how many generations a removed image stays
	// authoritative before it may be reclaimed.
	RetentionGenerations uint64
}

// ImageSpec is the caller supplied definition of one image.
type ImageSpec struct {
	ImageID    string
	Repository string
	Digest     string
}

// ComponentSpec is one component carried by an SBOM.
type ComponentSpec struct {
	Name    string
	Version string
	License string
}

// ImageRecord is the externally visible state of one image. It carries the
// identifiers, the lifecycle state and the component count only.
type ImageRecord struct {
	ImageID        string
	Repository     string
	Digest         string
	State          string
	ComponentCount int
	Revision       uint64
	Generation     uint64
}

// ComponentRecord is the externally visible state of one component identity.
// It carries the component fields and how many live images include it; the
// image identifiers stay in the implementation.
type ComponentRecord struct {
	Name       string
	Version    string
	License    string
	ImageCount int
}

// CompactReport reports the outcome of one compaction pass.
type CompactReport struct {
	ReclaimedImages       int
	RemainingImages       int
	RemainingRepositories int
	RemainingComponents   int
	Generation            uint64
}

// Stats counts the activity of one SBOM attach ledger.
type Stats struct {
	Images           int
	PendingImages    int
	AttachedImages   int
	Repositories     int
	Components       int
	ComponentLinks   int
	RegisteredImages uint64
	Attached         uint64
	Detached         uint64
	RemovedImages    uint64
	Compactions      uint64
	ReclaimedImages  uint64
	Generation       uint64
	Revision         uint64
}

// ImageSBOMAttachLedger keeps the image table, the per-image component lists,
// the component index and the repository index coupled through one revision,
// one generation and one set of capacity budgets. A component lookup resolves
// through the component index instead of walking every image.
type ImageSBOMAttachLedger struct {
	cfg             Config
	mu              sync.Mutex
	generation      uint64
	revision        uint64
	images          map[string]*imageEntry
	componentIndex  map[string]*componentIndexEntry
	imageComponents map[string][]string
	repositoryIndex map[string][]string
	stats           Stats
	lastCompaction  CompactReport
}

// imageEntry is the private record of one image. Removed images stay as
// tombstones until the retention window is exhausted.
type imageEntry struct {
	ImageID       string
	Repository    string
	Digest        string
	State         string
	Revision      uint64
	Generation    uint64
	ComponentKeys []string
	Removed       bool
	RemovedAt     uint64
}

// componentIndexEntry is the private record of one component identity and the
// image identifiers that include it.
type componentIndexEntry struct {
	Name     string
	Version  string
	License  string
	ImageIDs map[string]bool
}

// sbomAttachSnapshot is the serialized form written by Snapshot.
type sbomAttachSnapshot struct {
	Config         Config
	Generation     uint64
	Revision       uint64
	Images         []imageEntry
	Components     []componentIndexEntry
	Stats          Stats
	LastCompaction CompactReport
}

// NewImageSBOMAttachLedger builds an empty attach ledger with the given
// bounds.
func NewImageSBOMAttachLedger(cfg Config) *ImageSBOMAttachLedger {
	return &ImageSBOMAttachLedger{
		cfg:             cfg,
		generation:      1,
		images:          make(map[string]*imageEntry),
		componentIndex:  make(map[string]*componentIndexEntry),
		imageComponents: make(map[string][]string),
		repositoryIndex: make(map[string][]string),
	}
}

// Config returns the bounds the ledger was built with.
func (l *ImageSBOMAttachLedger) Config() Config {
	return l.cfg
}

// Configure replaces the bounds of the ledger. A degenerate configuration is
// rejected without changing the ledger or its existing records. A new bound
// below the current usage never evicts a record.
func (l *ImageSBOMAttachLedger) Configure(cfg Config) error {
	return errNotImplemented
}

// RegisterImage installs one pending image at the current generation and
// inserts it into the repository index. Empty identifiers, a duplicate image
// identifier and a full image table are rejected; a rejected image changes
// nothing.
func (l *ImageSBOMAttachLedger) RegisterImage(spec ImageSpec) (ImageRecord, error) {
	return ImageRecord{}, errNotImplemented
}

// AttachSBOM attaches one SBOM to one pending image, inserts every component
// into the component index and the per-image list and advances the revision in
// the same critical section. Attaching to the same image concurrently must
// produce exactly one success; later arrivals return ErrSBOMAttached without
// changing counters. Empty identifiers, empty or duplicate components, a
// licence conflict, an unknown or attached image, an exhausted per-image
// component budget, a full link budget and a full unique component budget are
// rejected.
func (l *ImageSBOMAttachLedger) AttachSBOM(imageID string, components []ComponentSpec) (ImageRecord, error) {
	return ImageRecord{}, errNotImplemented
}

// DetachSBOM removes the SBOM of one attached image, drops its links from the
// component index and advances the revision. Images without an SBOM are
// rejected.
func (l *ImageSBOMAttachLedger) DetachSBOM(imageID string) (ImageRecord, error) {
	return ImageRecord{}, errNotImplemented
}

// RemoveImage marks one live image as removed, drops its SBOM and links,
// releases the component and image slots and leaves a tombstone until the
// retention window is exhausted. Unknown and already removed images are
// rejected.
func (l *ImageSBOMAttachLedger) RemoveImage(imageID string) error {
	return errNotImplemented
}

// Image reports one live image without exposing the private record.
func (l *ImageSBOMAttachLedger) Image(imageID string) (ImageRecord, bool) {
	return ImageRecord{}, false
}

// Images reports every live image ordered by identifier.
func (l *ImageSBOMAttachLedger) Images() []ImageRecord {
	return nil
}

// ImageCount reports how many live images the ledger holds.
func (l *ImageSBOMAttachLedger) ImageCount() int {
	return 0
}

// ImagesByRepository reports every live image of one repository ordered by
// identifier through the repository index.
func (l *ImageSBOMAttachLedger) ImagesByRepository(repository string) []ImageRecord {
	return nil
}

// ImageCountByRepository reports how many live images one repository carries.
func (l *ImageSBOMAttachLedger) ImageCountByRepository(repository string) int {
	return 0
}

// RepositoryCount reports how many repositories have at least one live image.
func (l *ImageSBOMAttachLedger) RepositoryCount() int {
	return 0
}

// ComponentsOfImage reports every component of one live attached image ordered
// by name and version.
func (l *ImageSBOMAttachLedger) ComponentsOfImage(imageID string) []ComponentRecord {
	return nil
}

// ImagesWithComponent reports every live image that includes one component
// identity ordered by identifier through the component index.
func (l *ImageSBOMAttachLedger) ImagesWithComponent(name, version string) []ImageRecord {
	return nil
}

// ComponentImageCount reports how many live images include one component
// identity.
func (l *ImageSBOMAttachLedger) ComponentImageCount(name, version string) int {
	return 0
}

// UniqueComponentCount reports how many distinct component identities the
// index holds.
func (l *ImageSBOMAttachLedger) UniqueComponentCount() int {
	return 0
}

// ComponentLinkCount reports how many live image to component links the ledger
// holds.
func (l *ImageSBOMAttachLedger) ComponentLinkCount() int {
	return 0
}

// RotateGeneration advances the ledger generation and returns the new value.
func (l *ImageSBOMAttachLedger) RotateGeneration() uint64 {
	return 0
}

// Generation returns the current ledger generation.
func (l *ImageSBOMAttachLedger) Generation() uint64 {
	return 0
}

// Revision returns the ledger wide revision that records are stamped with.
func (l *ImageSBOMAttachLedger) Revision() uint64 {
	return 0
}

// Compact reclaims image tombstones whose retention window is exhausted and
// rebuilds the repository and component indexes from the live records. Records
// inside their window must not be touched.
func (l *ImageSBOMAttachLedger) Compact() (CompactReport, error) {
	return CompactReport{}, errNotImplemented
}

// LastCompaction reports the outcome of the latest compaction pass.
func (l *ImageSBOMAttachLedger) LastCompaction() CompactReport {
	return CompactReport{}
}

// Stats reports the counters of the ledger.
func (l *ImageSBOMAttachLedger) Stats() Stats {
	return l.stats
}

// Snapshot exports the whole ledger as opaque bytes.
func (l *ImageSBOMAttachLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger with an opaque snapshot. A malformed,
// truncated or empty snapshot is rejected as a whole; the current images,
// component index, repository index, revision, generation and counters stay
// untouched.
func (l *ImageSBOMAttachLedger) Restore(data []byte) error {
	return errNotImplemented
}

// validConfig reports whether the bounds are usable.
func validConfig(cfg Config) bool {
	return cfg.MaxImages > 0 &&
		cfg.MaxComponentsPerImage > 0 &&
		cfg.MaxComponentLinks > 0 &&
		cfg.MaxUniqueComponents > 0 &&
		cfg.RetentionGenerations > 0
}

// imageRecord renders the externally visible view of one image.
func imageRecord(entry *imageEntry) ImageRecord {
	return ImageRecord{
		ImageID:        entry.ImageID,
		Repository:     entry.Repository,
		Digest:         entry.Digest,
		State:          entry.State,
		ComponentCount: len(entry.ComponentKeys),
		Revision:       entry.Revision,
		Generation:     entry.Generation,
	}
}

// componentKey renders the internal identity of one component.
func componentKey(name, version string) string {
	return name + "\x00" + version
}

// splitComponentKey reverses componentKey.
func splitComponentKey(key string) (string, string) {
	for index := 0; index < len(key); index++ {
		if key[index] == '\x00' {
			return key[:index], key[index+1:]
		}
	}
	return key, ""
}

// insertSortedComponentKey inserts one component key into a sorted slice.
func insertSortedComponentKey(keys []string, target string) []string {
	position := sort.SearchStrings(keys, target)
	if position < len(keys) && keys[position] == target {
		return keys
	}
	keys = append(keys, "")
	copy(keys[position+1:], keys[position:])
	keys[position] = target
	return keys
}

// removeSortedComponentKey removes one component key from a sorted slice.
func removeSortedComponentKey(keys []string, target string) []string {
	position := sort.SearchStrings(keys, target)
	if position >= len(keys) || keys[position] != target {
		return keys
	}
	return append(keys[:position], keys[position+1:]...)
}

// insertSortedID inserts one identifier into a sorted identifier slice.
func insertSortedID(ids []string, target string) []string {
	position := sort.SearchStrings(ids, target)
	if position < len(ids) && ids[position] == target {
		return ids
	}
	ids = append(ids, "")
	copy(ids[position+1:], ids[position:])
	ids[position] = target
	return ids
}

// removeSortedID removes one identifier from a sorted identifier slice.
func removeSortedID(ids []string, target string) []string {
	position := sort.SearchStrings(ids, target)
	if position >= len(ids) || ids[position] != target {
		return ids
	}
	return append(ids[:position], ids[position+1:]...)
}

// marshalSBOMAttachSnapshot encodes a snapshot.
func marshalSBOMAttachSnapshot(snap sbomAttachSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}
