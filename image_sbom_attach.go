package task

import (
	"encoding/json"
	"errors"
	"sort"
	"sync"
)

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

const sbomSnapshotFormat = "gsb-batch67-image-sbom-attach/v1"
const sbomSnapshotVersion = 1

// Config bounds one SBOM attach ledger.
type Config struct {
	MaxImages             int
	MaxComponentsPerImage int
	MaxComponentLinks     int
	MaxUniqueComponents   int
	RetentionGenerations  uint64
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

// ImageRecord is the externally visible state of one image.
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

// ImageSBOMAttachLedger keeps the image table, per-image component lists and
// component/repository indexes coupled through one revision and generation.
type ImageSBOMAttachLedger struct {
	cfg             Config
	mu              sync.Mutex
	generation      uint64
	revision        uint64
	images          map[string]*imageEntry
	componentIndex  map[string]*componentIndexEntry
	repositoryIndex map[string][]string
	stats           Stats
	lastCompaction  CompactReport
}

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

type componentIndexEntry struct {
	Name     string
	Version  string
	License  string
	ImageIDs []string
}

type sbomAttachSnapshot struct {
	Format         string
	Version        int
	Config         Config
	Generation     uint64
	Revision       uint64
	Images         []imageEntry
	Components     []componentIndexEntry
	Stats          Stats
	LastCompaction CompactReport
}

type preparedComponent struct {
	Key     string
	Name    string
	Version string
	License string
}

func NewImageSBOMAttachLedger(cfg Config) *ImageSBOMAttachLedger {
	return &ImageSBOMAttachLedger{
		cfg:             cfg,
		generation:      1,
		images:          make(map[string]*imageEntry),
		componentIndex:  make(map[string]*componentIndexEntry),
		repositoryIndex: make(map[string][]string),
		stats:           Stats{Generation: 1},
	}
}

func (l *ImageSBOMAttachLedger) Config() Config {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

func (l *ImageSBOMAttachLedger) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = cfg
	return nil
}

func (l *ImageSBOMAttachLedger) RegisterImage(spec ImageSpec) (ImageRecord, error) {
	if spec.ImageID == "" || spec.Repository == "" || spec.Digest == "" {
		return ImageRecord{}, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if _, exists := l.images[spec.ImageID]; exists {
		return ImageRecord{}, ErrImageExists
	}
	if l.stats.Images >= l.cfg.MaxImages {
		return ImageRecord{}, ErrImageCapacity
	}

	l.revision++
	entry := &imageEntry{
		ImageID:    spec.ImageID,
		Repository: spec.Repository,
		Digest:     spec.Digest,
		State:      ImagePending,
		Revision:   l.revision,
		Generation: l.generation,
	}
	l.images[entry.ImageID] = entry

	repositoryImages := l.repositoryIndex[entry.Repository]
	if len(repositoryImages) == 0 {
		l.stats.Repositories++
	}
	l.repositoryIndex[entry.Repository] = insertSortedString(repositoryImages, entry.ImageID)

	l.stats.Images++
	l.stats.PendingImages++
	l.stats.RegisteredImages++
	l.stats.Generation = l.generation
	l.stats.Revision = l.revision
	return imageRecord(entry), nil
}

func (l *ImageSBOMAttachLedger) AttachSBOM(imageID string, components []ComponentSpec) (ImageRecord, error) {
	if imageID == "" || len(components) == 0 {
		return ImageRecord{}, ErrInvalidArgument
	}

	prepared := make([]preparedComponent, 0, len(components))
	seenKeys := make(map[string]struct{}, len(components))
	for _, component := range components {
		if component.Name == "" || component.Version == "" || component.License == "" {
			return ImageRecord{}, ErrInvalidArgument
		}
		key := componentKey(component.Name, component.Version)
		if _, duplicate := seenKeys[key]; duplicate {
			return ImageRecord{}, ErrComponentDuplicate
		}
		seenKeys[key] = struct{}{}
		prepared = append(prepared, preparedComponent{
			Key: key, Name: component.Name, Version: component.Version, License: component.License,
		})
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	entry := l.images[imageID]
	if entry == nil || entry.Removed {
		return ImageRecord{}, ErrImageNotFound
	}
	if entry.State == ImageAttached || len(entry.ComponentKeys) > 0 {
		return ImageRecord{}, ErrSBOMAttached
	}
	if len(prepared) > l.cfg.MaxComponentsPerImage {
		return ImageRecord{}, ErrComponentCapacity
	}

	newUniqueComponents := 0
	for _, component := range prepared {
		indexEntry := l.componentIndex[component.Key]
		if indexEntry == nil {
			newUniqueComponents++
			continue
		}
		if indexEntry.License != component.License {
			return ImageRecord{}, ErrComponentConflict
		}
	}
	if l.stats.ComponentLinks+len(prepared) > l.cfg.MaxComponentLinks {
		return ImageRecord{}, ErrComponentLinkCapacity
	}
	if l.stats.Components+newUniqueComponents > l.cfg.MaxUniqueComponents {
		return ImageRecord{}, ErrComponentCapacity
	}

	keys := make([]string, len(prepared))
	for index, component := range prepared {
		keys[index] = component.Key
	}
	entry.ComponentKeys = keys
	entry.State = ImageAttached

	for _, component := range prepared {
		indexEntry := l.componentIndex[component.Key]
		if indexEntry == nil {
			indexEntry = &componentIndexEntry{
				Name: component.Name, Version: component.Version, License: component.License,
				ImageIDs: []string{entry.ImageID},
			}
			l.componentIndex[component.Key] = indexEntry
			l.stats.Components++
		} else {
			indexEntry.ImageIDs = insertSortedString(indexEntry.ImageIDs, entry.ImageID)
		}
		l.stats.ComponentLinks++
	}

	l.stats.PendingImages--
	l.stats.AttachedImages++
	l.stats.Attached++
	l.revision++
	entry.Revision = l.revision
	entry.Generation = l.generation
	l.stats.Generation = l.generation
	l.stats.Revision = l.revision
	return imageRecord(entry), nil
}

func (l *ImageSBOMAttachLedger) DetachSBOM(imageID string) (ImageRecord, error) {
	if imageID == "" {
		return ImageRecord{}, ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	entry := l.images[imageID]
	if entry == nil || entry.Removed {
		return ImageRecord{}, ErrImageNotFound
	}
	if entry.State != ImageAttached || len(entry.ComponentKeys) == 0 {
		return ImageRecord{}, ErrSBOMNotAttached
	}

	l.releaseImageLinksLocked(entry)
	entry.ComponentKeys = nil
	entry.State = ImagePending

	l.stats.AttachedImages--
	l.stats.PendingImages++
	l.stats.Detached++
	l.revision++
	entry.Revision = l.revision
	entry.Generation = l.generation
	l.stats.Generation = l.generation
	l.stats.Revision = l.revision
	return imageRecord(entry), nil
}

func (l *ImageSBOMAttachLedger) RemoveImage(imageID string) error {
	if imageID == "" {
		return ErrInvalidArgument
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	entry := l.images[imageID]
	if entry == nil || entry.Removed {
		return ErrImageNotFound
	}

	wasAttached := entry.State == ImageAttached
	if len(entry.ComponentKeys) > 0 {
		l.releaseImageLinksLocked(entry)
	}

	repositoryImages, exists := l.repositoryIndex[entry.Repository]
	if exists {
		repositoryImages = removeSortedString(repositoryImages, entry.ImageID)
		if len(repositoryImages) == 0 {
			delete(l.repositoryIndex, entry.Repository)
			l.stats.Repositories--
		} else {
			l.repositoryIndex[entry.Repository] = repositoryImages
		}
	}

	entry.ComponentKeys = nil
	entry.State = ImagePending
	entry.Removed = true
	entry.RemovedAt = l.generation

	l.stats.Images--
	if wasAttached {
		l.stats.AttachedImages--
	} else {
		l.stats.PendingImages--
	}
	l.stats.RemovedImages++
	l.revision++
	entry.Revision = l.revision
	entry.Generation = l.generation
	l.stats.Generation = l.generation
	l.stats.Revision = l.revision
	return nil
}

func (l *ImageSBOMAttachLedger) Image(imageID string) (ImageRecord, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	entry := l.images[imageID]
	if entry == nil || entry.Removed {
		return ImageRecord{}, false
	}
	return imageRecord(entry), true
}

func (l *ImageSBOMAttachLedger) Images() []ImageRecord {
	l.mu.Lock()
	defer l.mu.Unlock()

	records := make([]ImageRecord, 0, len(l.images))
	for _, entry := range l.images {
		if !entry.Removed {
			records = append(records, imageRecord(entry))
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].ImageID < records[j].ImageID })
	return records
}

func (l *ImageSBOMAttachLedger) ImageCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats.Images
}

func (l *ImageSBOMAttachLedger) ImagesByRepository(repository string) []ImageRecord {
	l.mu.Lock()
	defer l.mu.Unlock()

	imageIDs := l.repositoryIndex[repository]
	records := make([]ImageRecord, 0, len(imageIDs))
	for _, imageID := range imageIDs {
		entry := l.images[imageID]
		if entry != nil && !entry.Removed {
			records = append(records, imageRecord(entry))
		}
	}
	return records
}

func (l *ImageSBOMAttachLedger) ImageCountByRepository(repository string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.repositoryIndex[repository])
}

func (l *ImageSBOMAttachLedger) RepositoryCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.repositoryIndex)
}

func (l *ImageSBOMAttachLedger) ComponentsOfImage(imageID string) []ComponentRecord {
	l.mu.Lock()
	defer l.mu.Unlock()

	entry := l.images[imageID]
	if entry == nil || entry.Removed {
		return []ComponentRecord{}
	}

	records := make([]ComponentRecord, 0, len(entry.ComponentKeys))
	for _, key := range entry.ComponentKeys {
		component := l.componentIndex[key]
		if component == nil {
			continue
		}
		records = append(records, ComponentRecord{
			Name: component.Name, Version: component.Version, License: component.License,
			ImageCount: len(component.ImageIDs),
		})
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].Name != records[j].Name {
			return records[i].Name < records[j].Name
		}
		return records[i].Version < records[j].Version
	})
	return records
}

func (l *ImageSBOMAttachLedger) ImagesWithComponent(name, version string) []ImageRecord {
	l.mu.Lock()
	defer l.mu.Unlock()

	component := l.componentIndex[componentKey(name, version)]
	if component == nil {
		return []ImageRecord{}
	}

	records := make([]ImageRecord, 0, len(component.ImageIDs))
	for _, imageID := range component.ImageIDs {
		entry := l.images[imageID]
		if entry != nil && !entry.Removed {
			records = append(records, imageRecord(entry))
		}
	}
	return records
}

func (l *ImageSBOMAttachLedger) ComponentImageCount(name, version string) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	component := l.componentIndex[componentKey(name, version)]
	if component == nil {
		return 0
	}
	return len(component.ImageIDs)
}

func (l *ImageSBOMAttachLedger) UniqueComponentCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.componentIndex)
}

func (l *ImageSBOMAttachLedger) ComponentLinkCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats.ComponentLinks
}

func (l *ImageSBOMAttachLedger) RotateGeneration() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.generation++
	l.stats.Generation = l.generation
	return l.generation
}

func (l *ImageSBOMAttachLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

func (l *ImageSBOMAttachLedger) Revision() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.revision
}

func (l *ImageSBOMAttachLedger) Compact() (CompactReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	reclaimedImages := 0
	for imageID, entry := range l.images {
		if entry.Removed && l.generation-entry.RemovedAt > l.cfg.RetentionGenerations {
			delete(l.images, imageID)
			reclaimedImages++
		}
	}

	l.stats.Compactions++
	l.stats.ReclaimedImages += uint64(reclaimedImages)
	report := CompactReport{
		ReclaimedImages:       reclaimedImages,
		RemainingImages:       l.stats.Images,
		RemainingRepositories: l.stats.Repositories,
		RemainingComponents:   l.stats.Components,
		Generation:            l.generation,
	}
	l.lastCompaction = report
	return report, nil
}

func (l *ImageSBOMAttachLedger) LastCompaction() CompactReport {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastCompaction
}

func (l *ImageSBOMAttachLedger) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

func (l *ImageSBOMAttachLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	snapshot := sbomAttachSnapshot{
		Format: sbomSnapshotFormat, Version: sbomSnapshotVersion, Config: l.cfg,
		Generation: l.generation, Revision: l.revision, Stats: l.stats, LastCompaction: l.lastCompaction,
		Images:     make([]imageEntry, 0, len(l.images)),
		Components: make([]componentIndexEntry, 0, len(l.componentIndex)),
	}
	for _, entry := range l.images {
		snapshot.Images = append(snapshot.Images, *entry)
	}
	sort.Slice(snapshot.Images, func(i, j int) bool {
		return snapshot.Images[i].ImageID < snapshot.Images[j].ImageID
	})
	for _, component := range l.componentIndex {
		snapshot.Components = append(snapshot.Components, *component)
	}
	sort.Slice(snapshot.Components, func(i, j int) bool {
		if snapshot.Components[i].Name != snapshot.Components[j].Name {
			return snapshot.Components[i].Name < snapshot.Components[j].Name
		}
		return snapshot.Components[i].Version < snapshot.Components[j].Version
	})

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

func (l *ImageSBOMAttachLedger) Restore(data []byte) error {
	next, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = next.cfg
	l.generation = next.generation
	l.revision = next.revision
	l.images = next.images
	l.componentIndex = next.componentIndex
	l.repositoryIndex = next.repositoryIndex
	l.stats = next.stats
	l.lastCompaction = next.lastCompaction
	return nil
}

func (l *ImageSBOMAttachLedger) releaseImageLinksLocked(entry *imageEntry) {
	for _, key := range entry.ComponentKeys {
		component := l.componentIndex[key]
		if component != nil {
			component.ImageIDs = removeSortedString(component.ImageIDs, entry.ImageID)
			if len(component.ImageIDs) == 0 {
				delete(l.componentIndex, key)
				l.stats.Components--
			}
		}
		l.stats.ComponentLinks--
	}
}

func decodeSnapshot(data []byte) (*ImageSBOMAttachLedger, error) {
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}

	var snapshot sbomAttachSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, ErrBadSnapshot
	}
	if snapshot.Format != sbomSnapshotFormat || snapshot.Version != sbomSnapshotVersion {
		return nil, ErrBadSnapshot
	}
	if !validConfig(snapshot.Config) || snapshot.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	if snapshot.Stats.Generation != snapshot.Generation || snapshot.Stats.Revision != snapshot.Revision {
		return nil, ErrBadSnapshot
	}
	if snapshot.Stats.Images < 0 || snapshot.Stats.PendingImages < 0 ||
		snapshot.Stats.AttachedImages < 0 || snapshot.Stats.Repositories < 0 ||
		snapshot.Stats.Components < 0 || snapshot.Stats.ComponentLinks < 0 {
		return nil, ErrBadSnapshot
	}

	images := make(map[string]*imageEntry, len(snapshot.Images))
	liveImageIDs := make([]string, 0, len(snapshot.Images))
	pendingImages := 0
	attachedImages := 0
	tombstones := 0

	for index := range snapshot.Images {
		entry := snapshot.Images[index]
		if entry.ImageID == "" || entry.Repository == "" || entry.Digest == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := images[entry.ImageID]; exists {
			return nil, ErrBadSnapshot
		}
		if entry.Generation == 0 || entry.Generation > snapshot.Generation || entry.Revision > snapshot.Revision {
			return nil, ErrBadSnapshot
		}

		keys := make(map[string]struct{}, len(entry.ComponentKeys))
		for _, key := range entry.ComponentKeys {
			if key == "" {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := keys[key]; duplicate {
				return nil, ErrBadSnapshot
			}
			keys[key] = struct{}{}
		}

		if entry.Removed {
			tombstones++
			if len(entry.ComponentKeys) != 0 || entry.RemovedAt == 0 || entry.RemovedAt > snapshot.Generation {
				return nil, ErrBadSnapshot
			}
			if entry.State != ImagePending && entry.State != ImageAttached {
				return nil, ErrBadSnapshot
			}
		} else {
			if entry.RemovedAt != 0 {
				return nil, ErrBadSnapshot
			}
			switch entry.State {
			case ImagePending:
				if len(entry.ComponentKeys) != 0 {
					return nil, ErrBadSnapshot
				}
				pendingImages++
			case ImageAttached:
				if len(entry.ComponentKeys) == 0 || len(entry.ComponentKeys) > snapshot.Config.MaxComponentsPerImage {
					return nil, ErrBadSnapshot
				}
				attachedImages++
			default:
				return nil, ErrBadSnapshot
			}
			liveImageIDs = append(liveImageIDs, entry.ImageID)
		}

		copiedEntry := entry
		images[entry.ImageID] = &copiedEntry
	}

	if len(liveImageIDs) > snapshot.Config.MaxImages {
		return nil, ErrBadSnapshot
	}

	sort.Strings(liveImageIDs)
	repositories := make(map[string][]string)
	for _, imageID := range liveImageIDs {
		entry := images[imageID]
		repositories[entry.Repository] = append(repositories[entry.Repository], entry.ImageID)
	}

	components := make(map[string]*componentIndexEntry, len(snapshot.Components))
	componentLinks := 0
	for index := range snapshot.Components {
		component := snapshot.Components[index]
		if component.Name == "" || component.Version == "" || component.License == "" {
			return nil, ErrBadSnapshot
		}
		key := componentKey(component.Name, component.Version)
		if _, exists := components[key]; exists {
			return nil, ErrBadSnapshot
		}

		imageIDs := append([]string(nil), component.ImageIDs...)
		sort.Strings(imageIDs)
		if len(imageIDs) == 0 {
			return nil, ErrBadSnapshot
		}
		for imageIndex, imageID := range imageIDs {
			if imageID == "" || (imageIndex > 0 && imageIDs[imageIndex-1] == imageID) {
				return nil, ErrBadSnapshot
			}
			image := images[imageID]
			if image == nil || image.Removed || !containsString(image.ComponentKeys, key) {
				return nil, ErrBadSnapshot
			}
		}

		component.ImageIDs = imageIDs
		copiedComponent := component
		components[key] = &copiedComponent
		componentLinks += len(imageIDs)
	}

	imageLinks := 0
	for _, imageID := range liveImageIDs {
		entry := images[imageID]
		if entry.State != ImageAttached {
			continue
		}
		imageLinks += len(entry.ComponentKeys)
		for _, key := range entry.ComponentKeys {
			component := components[key]
			if component == nil || !containsSortedString(component.ImageIDs, entry.ImageID) {
				return nil, ErrBadSnapshot
			}
		}
	}
	if imageLinks != componentLinks || len(components) > snapshot.Config.MaxUniqueComponents || componentLinks > snapshot.Config.MaxComponentLinks {
		return nil, ErrBadSnapshot
	}

	if snapshot.Stats.Images != len(liveImageIDs) ||
		snapshot.Stats.PendingImages != pendingImages ||
		snapshot.Stats.AttachedImages != attachedImages ||
		snapshot.Stats.Repositories != len(repositories) ||
		snapshot.Stats.Components != len(components) ||
		snapshot.Stats.ComponentLinks != componentLinks {
		return nil, ErrBadSnapshot
	}
	if snapshot.Stats.RegisteredImages < uint64(len(images)) ||
		snapshot.Stats.RemovedImages < uint64(tombstones) ||
		snapshot.Stats.Attached < uint64(attachedImages) {
		return nil, ErrBadSnapshot
	}

	stats := snapshot.Stats
	stats.Generation = snapshot.Generation
	stats.Revision = snapshot.Revision
	return &ImageSBOMAttachLedger{
		cfg: snapshot.Config, generation: snapshot.Generation, revision: snapshot.Revision,
		images: images, componentIndex: components, repositoryIndex: repositories,
		stats: stats, lastCompaction: snapshot.LastCompaction,
	}, nil
}

func validConfig(cfg Config) bool {
	return cfg.MaxImages > 0 &&
		cfg.MaxComponentsPerImage > 0 &&
		cfg.MaxComponentLinks > 0 &&
		cfg.MaxUniqueComponents > 0 &&
		cfg.RetentionGenerations > 0
}

func imageRecord(entry *imageEntry) ImageRecord {
	return ImageRecord{
		ImageID: entry.ImageID, Repository: entry.Repository, Digest: entry.Digest,
		State: entry.State, ComponentCount: len(entry.ComponentKeys),
		Revision: entry.Revision, Generation: entry.Generation,
	}
}

func componentKey(name, version string) string {
	return name + "\x00" + version
}

func insertSortedString(values []string, value string) []string {
	index := sort.SearchStrings(values, value)
	if index < len(values) && values[index] == value {
		return values
	}
	values = append(values, "")
	copy(values[index+1:], values[index:])
	values[index] = value
	return values
}

func removeSortedString(values []string, value string) []string {
	index := sort.SearchStrings(values, value)
	if index >= len(values) || values[index] != value {
		return values
	}
	copy(values[index:], values[index+1:])
	last := len(values) - 1
	values[last] = ""
	return values[:last]
}

func containsSortedString(values []string, target string) bool {
	index := sort.SearchStrings(values, target)
	return index < len(values) && values[index] == target
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
