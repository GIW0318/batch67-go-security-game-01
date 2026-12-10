package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"unsafe"
)

var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrNSLimit         = errors.New("namespace capacity reached")
	ErrNSExists        = errors.New("namespace already exists")
	ErrNSUnknown       = errors.New("namespace is not known")
	ErrNSSealed        = errors.New("namespace mapping is sealed")
	ErrRangeLimit      = errors.New("range capacity reached")
	ErrRangeOverlap    = errors.New("range overlaps an existing mapping")
	ErrOutsideReuse    = errors.New("outside range is claimed by another namespace")
	ErrEmptyNamespace  = errors.New("namespace has no mapping to seal")
	ErrStaleEpoch      = errors.New("namespace epoch is stale")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

const (
	uidIdentifierSpaceSize uint64 = 1 << 32
	insideBucketShift             = uint32(3)
	insideBucketWidth             = uint32(1) << insideBucketShift
	snapshotFormat                = "gsb-batch67-go-security-uid-map-seal-gate"
	snapshotVersion               = 1
)

type UIDMapConfig struct {
	MaxRanges    int
	NamespaceCap int
}

type MapNamespace struct {
	NSID       string
	Ranges     int
	Sealed     bool
	Epoch      uint64
	Generation uint64
}

type MapInput struct {
	Inside  uint32
	Outside uint32
	Count   uint32
}

type NamespaceRange struct {
	NSID    string
	Inside  uint32
	Outside uint32
	Count   uint32
}

type MapReceipt struct {
	NSID    string
	Inside  uint32
	Outside uint32
	Count   uint32
	Ranges  int
	Sealed  bool
	Epoch   uint64
}

type MapVerdict struct {
	NSID    string
	Inside  uint32
	Outside uint32
	Mapped  bool
	Epoch   uint64
}

type SealReport struct {
	NSID       string
	Ranges     int
	Sealed     bool
	Epoch      uint64
	Generation uint64
}

type MapStats struct {
	Namespaces     int
	Sealed         int
	Ranges         int
	Writes         int64
	Seals          int64
	Translations   int64
	Hits           int64
	Misses         int64
	SealedRejects  int64
	OverlapRejects int64
	Unknown        int64
	Rejected       int64
	Generation     uint64
}

type MapAudit struct {
	Namespaces   int
	Sealed       int
	Ranges       int
	Inconsistent int
	Generation   uint64
}

type mappingInterval struct {
	Inside  uint32
	Outside uint32
	Count   uint32
}

type mappingBucket struct {
	key    uint32
	ranges []mappingInterval
}

type mappingIndex struct {
	buckets map[uint32]*mappingBucket
	keys    []uint32
}

type namespaceState struct {
	id         string
	epoch      uint64
	generation uint64
	sealed     bool
	rangeCount int
	inside     mappingIndex
}

type outsideSegment struct {
	start uint64
	end   uint64
	owner string
}

type outsideTable struct {
	segments []outsideSegment
}

type UIDMapGate struct {
	cfg                  UIDMapConfig
	mu                   sync.Mutex
	generation           uint64
	stats                MapStats
	namespaces           map[string]*namespaceState
	outside              outsideTable
	candidateComparisons int64
	sealChecks           int64
}

func NewUIDMapGate(cfg UIDMapConfig) *UIDMapGate {
	return &UIDMapGate{
		cfg:        cfg,
		generation: 1,
		stats:      MapStats{Generation: 1},
		namespaces: make(map[string]*namespaceState),
		outside:    outsideTable{segments: make([]outsideSegment, 0)},
	}
}

func validConfig(cfg UIDMapConfig) bool {
	return cfg.MaxRanges > 0 && cfg.NamespaceCap > 0
}

func validInterval(start, count uint32) bool {
	return count != 0 && uint64(start)+uint64(count) <= uidIdentifierSpaceSize
}

func intervalsOverlap(firstStart, firstCount, secondStart, secondCount uint32) bool {
	firstEnd := uint64(firstStart) + uint64(firstCount)
	secondEnd := uint64(secondStart) + uint64(secondCount)
	return uint64(firstStart) < secondEnd && uint64(secondStart) < firstEnd
}

func intervalContains(interval mappingInterval, identifier uint32) bool {
	end := uint64(interval.Inside) + uint64(interval.Count)
	return uint64(interval.Inside) <= uint64(identifier) && uint64(identifier) < end
}

func newMappingIndex() *mappingIndex {
	return &mappingIndex{buckets: make(map[uint32]*mappingBucket)}
}

func (index *mappingIndex) insert(interval mappingInterval) {
	key := interval.Inside >> insideBucketShift
	bucket := index.buckets[key]
	if bucket == nil {
		bucket = &mappingBucket{key: key}
		index.buckets[key] = bucket
		keyPosition := sort.Search(len(index.keys), func(i int) bool {
			return index.keys[i] >= key
		})
		index.keys = append(index.keys, 0)
		copy(index.keys[keyPosition+1:], index.keys[keyPosition:])
		index.keys[keyPosition] = key
	}
	position := sort.Search(len(bucket.ranges), func(i int) bool {
		return bucket.ranges[i].Inside >= interval.Inside
	})
	bucket.ranges = append(bucket.ranges, mappingInterval{})
	copy(bucket.ranges[position+1:], bucket.ranges[position:])
	bucket.ranges[position] = interval
}

func (index *mappingIndex) around(start uint32) (previous, next mappingInterval, hasPrevious, hasNext bool) {
	key := start >> insideBucketShift
	keyPosition := sort.Search(len(index.keys), func(i int) bool {
		return index.keys[i] >= key
	})
	if keyPosition < len(index.keys) {
		bucket := index.buckets[index.keys[keyPosition]]
		position := sort.Search(len(bucket.ranges), func(i int) bool {
			return bucket.ranges[i].Inside >= start
		})
		if position < len(bucket.ranges) {
			next = bucket.ranges[position]
			hasNext = true
		}
		if position > 0 {
			previous = bucket.ranges[position-1]
			hasPrevious = true
		} else if keyPosition > 0 {
			previousBucket := index.buckets[index.keys[keyPosition-1]]
			previous = previousBucket.ranges[len(previousBucket.ranges)-1]
			hasPrevious = true
		}
		return previous, next, hasPrevious, hasNext
	}
	if len(index.keys) > 0 {
		previousBucket := index.buckets[index.keys[len(index.keys)-1]]
		previous = previousBucket.ranges[len(previousBucket.ranges)-1]
		hasPrevious = true
	}
	return previous, next, hasPrevious, hasNext
}

func (index *mappingIndex) hasConflict(interval mappingInterval) bool {
	previous, next, hasPrevious, hasNext := index.around(interval.Inside)
	if hasPrevious && intervalsOverlap(previous.Inside, previous.Count, interval.Inside, interval.Count) {
		return true
	}
	return hasNext && intervalsOverlap(next.Inside, next.Count, interval.Inside, interval.Count)
}

func (index *mappingIndex) cover(identifier uint32) (mappingInterval, bool, int) {
	targetKey := identifier >> insideBucketShift
	firstGreater := sort.Search(len(index.keys), func(i int) bool {
		return index.keys[i] > targetKey
	})
	if firstGreater == 0 {
		return mappingInterval{}, false, 0
	}
	selectedPosition := firstGreater - 1
	bucket := index.buckets[index.keys[selectedPosition]]
	checks := 0
	var candidate mappingInterval
	found := false
	for _, candidateRange := range bucket.ranges {
		checks++
		if candidateRange.Inside <= identifier {
			candidate = candidateRange
			found = true
		} else {
			break
		}
	}
	if !found && selectedPosition > 0 {
		previousBucket := index.buckets[index.keys[selectedPosition-1]]
		candidate = previousBucket.ranges[len(previousBucket.ranges)-1]
		found = true
		checks++
	}
	if !found {
		return mappingInterval{}, false, checks
	}
	if intervalContains(candidate, identifier) {
		return candidate, true, checks
	}
	return mappingInterval{}, false, checks
}

func newNamespaceState(id string, generation uint64) *namespaceState {
	return &namespaceState{
		id:         id,
		epoch:      1,
		generation: generation,
		inside:     *newMappingIndex(),
	}
}

func (namespace *namespaceState) intervals() []mappingInterval {
	result := make([]mappingInterval, 0, namespace.rangeCount)
	for _, key := range namespace.inside.keys {
		result = append(result, namespace.inside.buckets[key].ranges...)
	}
	return result
}

func (namespace *namespaceState) ranges() []NamespaceRange {
	result := make([]NamespaceRange, 0, namespace.rangeCount)
	for _, key := range namespace.inside.keys {
		for _, interval := range namespace.inside.buckets[key].ranges {
			result = append(result, NamespaceRange{
				NSID:    namespace.id,
				Inside:  interval.Inside,
				Outside: interval.Outside,
				Count:   interval.Count,
			})
		}
	}
	return result
}

func outsideBounds(interval mappingInterval) (uint64, uint64) {
	start := uint64(interval.Outside)
	return start, start + uint64(interval.Count)
}

func (table *outsideTable) hasOtherOwnerConflict(interval mappingInterval, owner string) bool {
	start, end := outsideBounds(interval)
	position := sort.Search(len(table.segments), func(i int) bool {
		return table.segments[i].start >= start
	})
	if position > 0 {
		previous := table.segments[position-1]
		if previous.end > start && previous.owner != owner {
			return true
		}
	}
	for i := position; i < len(table.segments); i++ {
		segment := table.segments[i]
		if segment.start >= end {
			break
		}
		if segment.owner != owner {
			return true
		}
	}
	return false
}

func (table *outsideTable) add(interval mappingInterval, owner string) {
	start, end := outsideBounds(interval)
	position := sort.Search(len(table.segments), func(i int) bool {
		return table.segments[i].start >= start
	})
	replaceStart := position
	if replaceStart > 0 && table.segments[replaceStart-1].end > start {
		replaceStart--
	}
	replaceEnd := replaceStart
	for replaceEnd < len(table.segments) && table.segments[replaceEnd].start < end {
		replaceEnd++
	}
	mergedStart := start
	mergedEnd := end
	for i := replaceStart; i < replaceEnd; i++ {
		if table.segments[i].start < mergedStart {
			mergedStart = table.segments[i].start
		}
		if table.segments[i].end > mergedEnd {
			mergedEnd = table.segments[i].end
		}
	}
	oldLength := len(table.segments)
	removed := replaceEnd - replaceStart
	table.segments = append(table.segments, outsideSegment{})
	copy(table.segments[replaceStart+1:], table.segments[replaceEnd:oldLength])
	table.segments = table.segments[:oldLength+1-removed]
	table.segments[replaceStart] = outsideSegment{start: mergedStart, end: mergedEnd, owner: owner}
}

func buildOutsideTable(namespaces map[string]*namespaceState) outsideTable {
	table := outsideTable{segments: make([]outsideSegment, 0)}
	for _, namespace := range namespaces {
		for _, interval := range namespace.intervals() {
			table.add(interval, namespace.id)
		}
	}
	return table
}

func sortedNamespaceIDs(namespaces map[string]*namespaceState) []string {
	ids := make([]string, 0, len(namespaces))
	for id := range namespaces {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func namespaceView(namespace *namespaceState) MapNamespace {
	return MapNamespace{
		NSID:       namespace.id,
		Ranges:     namespace.rangeCount,
		Sealed:     namespace.sealed,
		Epoch:      namespace.epoch,
		Generation: namespace.generation,
	}
}

func (g *UIDMapGate) Config() UIDMapConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

func (g *UIDMapGate) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

func (g *UIDMapGate) Stats() MapStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

func (g *UIDMapGate) CandidateComparisons() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.candidateComparisons
}

func (g *UIDMapGate) SealChecks() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.sealChecks
}

func (g *UIDMapGate) NamespaceCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.namespaces)
}

func (g *UIDMapGate) SealedCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	count := 0
	for _, namespace := range g.namespaces {
		if namespace.sealed {
			count++
		}
	}
	return count
}

func (g *UIDMapGate) TotalRanges() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	total := 0
	for _, namespace := range g.namespaces {
		total += namespace.rangeCount
	}
	return total
}

func (g *UIDMapGate) Namespace(nsid string) (MapNamespace, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	namespace, ok := g.namespaces[nsid]
	if !ok {
		return MapNamespace{}, false
	}
	return namespaceView(namespace), true
}

func (g *UIDMapGate) Namespaces() []MapNamespace {
	g.mu.Lock()
	defer g.mu.Unlock()
	ids := sortedNamespaceIDs(g.namespaces)
	result := make([]MapNamespace, 0, len(ids))
	for _, id := range ids {
		result = append(result, namespaceView(g.namespaces[id]))
	}
	return result
}

func (g *UIDMapGate) CreateNS(nsid string) (MapNamespace, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if nsid == "" {
		g.stats.Rejected++
		return MapNamespace{}, ErrInvalidArgument
	}
	if _, exists := g.namespaces[nsid]; exists {
		g.stats.Rejected++
		return MapNamespace{}, ErrNSExists
	}
	if len(g.namespaces) >= g.cfg.NamespaceCap {
		g.stats.Rejected++
		return MapNamespace{}, ErrNSLimit
	}
	namespace := newNamespaceState(nsid, g.generation)
	g.namespaces[nsid] = namespace
	g.stats.Namespaces = len(g.namespaces)
	return namespaceView(namespace), nil
}

func (g *UIDMapGate) DestroyNS(nsid string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if nsid == "" {
		g.stats.Rejected++
		return false, ErrInvalidArgument
	}
	namespace, exists := g.namespaces[nsid]
	if !exists {
		return false, nil
	}
	delete(g.namespaces, nsid)
	g.stats.Namespaces = len(g.namespaces)
	g.stats.Ranges -= namespace.rangeCount
	if namespace.sealed {
		g.stats.Sealed--
	}
	g.outside = buildOutsideTable(g.namespaces)
	return true, nil
}

func (g *UIDMapGate) commitIntervalLocked(namespace *namespaceState, interval mappingInterval) {
	namespace.inside.insert(interval)
	g.outside.add(interval, namespace.id)
	namespace.rangeCount++
	g.generation++
	g.stats.Generation = g.generation
	namespace.epoch++
	namespace.generation = g.generation
	g.stats.Writes++
	g.stats.Ranges++
}

func (g *UIDMapGate) WriteMap(nsid string, inside, outside, count uint32, epoch uint64) (MapReceipt, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if nsid == "" {
		g.stats.Rejected++
		return MapReceipt{}, ErrInvalidArgument
	}
	namespace := g.namespaces[nsid]
	if namespace == nil {
		g.stats.Unknown++
		g.stats.Rejected++
		return MapReceipt{}, ErrNSUnknown
	}
	interval := mappingInterval{Inside: inside, Outside: outside, Count: count}
	if !validInterval(inside, count) || !validInterval(outside, count) {
		g.stats.Rejected++
		return MapReceipt{}, ErrInvalidArgument
	}
	if namespace.sealed {
		g.stats.SealedRejects++
		g.stats.Rejected++
		return MapReceipt{}, ErrNSSealed
	}
	if epoch != namespace.epoch {
		g.stats.Rejected++
		return MapReceipt{}, ErrStaleEpoch
	}
	if namespace.rangeCount >= g.cfg.MaxRanges {
		g.stats.Rejected++
		return MapReceipt{}, ErrRangeLimit
	}
	if namespace.inside.hasConflict(interval) {
		g.stats.OverlapRejects++
		g.stats.Rejected++
		return MapReceipt{}, ErrRangeOverlap
	}
	if g.outside.hasOtherOwnerConflict(interval, nsid) {
		g.stats.OverlapRejects++
		g.stats.Rejected++
		return MapReceipt{}, ErrOutsideReuse
	}
	g.commitIntervalLocked(namespace, interval)
	return MapReceipt{
		NSID:    nsid,
		Inside:  inside,
		Outside: outside,
		Count:   count,
		Ranges:  namespace.rangeCount,
		Sealed:  namespace.sealed,
		Epoch:   namespace.epoch,
	}, nil
}

func (g *UIDMapGate) WriteBatch(nsid string, inputs []MapInput, epoch uint64) ([]MapReceipt, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if nsid == "" {
		g.stats.Rejected++
		return nil, ErrInvalidArgument
	}
	namespace := g.namespaces[nsid]
	if namespace == nil {
		g.stats.Unknown++
		g.stats.Rejected++
		return nil, ErrNSUnknown
	}
	if namespace.sealed {
		g.stats.SealedRejects++
		g.stats.Rejected++
		return nil, ErrNSSealed
	}
	if epoch != namespace.epoch {
		g.stats.Rejected++
		return nil, ErrStaleEpoch
	}
	if len(inputs) == 0 {
		return []MapReceipt{}, nil
	}
	if namespace.rangeCount+len(inputs) > g.cfg.MaxRanges {
		g.stats.Rejected++
		return nil, ErrRangeLimit
	}
	intervals := make([]mappingInterval, len(inputs))
	for i, input := range inputs {
		interval := mappingInterval{Inside: input.Inside, Outside: input.Outside, Count: input.Count}
		intervals[i] = interval
		if !validInterval(input.Inside, input.Count) || !validInterval(input.Outside, input.Count) {
			g.stats.Rejected++
			return nil, ErrInvalidArgument
		}
	}
	overlayInside := newMappingIndex()
	overlayOutside := outsideTable{segments: make([]outsideSegment, 0)}
	for _, interval := range intervals {
		if namespace.inside.hasConflict(interval) || overlayInside.hasConflict(interval) {
			g.stats.OverlapRejects++
			g.stats.Rejected++
			return nil, ErrRangeOverlap
		}
		if g.outside.hasOtherOwnerConflict(interval, nsid) || overlayOutside.hasOtherOwnerConflict(interval, nsid) {
			g.stats.OverlapRejects++
			g.stats.Rejected++
			return nil, ErrOutsideReuse
		}
		overlayInside.insert(interval)
		overlayOutside.add(interval, nsid)
	}
	receipts := make([]MapReceipt, 0, len(intervals))
	for _, interval := range intervals {
		g.commitIntervalLocked(namespace, interval)
		receipts = append(receipts, MapReceipt{
			NSID:    nsid,
			Inside:  interval.Inside,
			Outside: interval.Outside,
			Count:   interval.Count,
			Ranges:  namespace.rangeCount,
			Sealed:  namespace.sealed,
			Epoch:   namespace.epoch,
		})
	}
	return receipts, nil
}

func (g *UIDMapGate) validateSealBudgetLocked(namespace *namespaceState) error {
	checked := 0
	var previous mappingInterval
	hasPrevious := false
	for _, key := range namespace.inside.keys {
		for _, interval := range namespace.inside.buckets[key].ranges {
			checked++
			if checked > g.cfg.MaxRanges {
				return fmt.Errorf("%w: seal check exceeded %d ranges", ErrRangeLimit, g.cfg.MaxRanges)
			}
			if !validInterval(interval.Inside, interval.Count) || !validInterval(interval.Outside, interval.Count) {
				return fmt.Errorf("%w: invalid interval in namespace %q", ErrBadSnapshot, namespace.id)
			}
			if hasPrevious && intervalsOverlap(previous.Inside, previous.Count, interval.Inside, interval.Count) {
				return fmt.Errorf("%w: overlapping intervals in namespace %q", ErrRangeOverlap, namespace.id)
			}
			previous = interval
			hasPrevious = true
		}
	}
	g.sealChecks += int64(checked)
	return nil
}

func (g *UIDMapGate) Seal(nsid string, epoch uint64) (SealReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if nsid == "" {
		g.stats.Rejected++
		return SealReport{}, ErrInvalidArgument
	}
	namespace := g.namespaces[nsid]
	if namespace == nil {
		g.stats.Unknown++
		g.stats.Rejected++
		return SealReport{}, ErrNSUnknown
	}
	if namespace.sealed {
		g.stats.SealedRejects++
		g.stats.Rejected++
		return SealReport{}, ErrNSSealed
	}
	if namespace.rangeCount == 0 {
		g.stats.Rejected++
		return SealReport{}, ErrEmptyNamespace
	}
	if epoch != namespace.epoch {
		g.stats.Rejected++
		return SealReport{}, ErrStaleEpoch
	}
	if err := g.validateSealBudgetLocked(namespace); err != nil {
		g.stats.Rejected++
		return SealReport{}, err
	}
	namespace.sealed = true
	g.generation++
	g.stats.Generation = g.generation
	namespace.epoch++
	namespace.generation = g.generation
	g.stats.Seals++
	g.stats.Sealed++
	return SealReport{
		NSID:       nsid,
		Ranges:     namespace.rangeCount,
		Sealed:     true,
		Epoch:      namespace.epoch,
		Generation: g.generation,
	}, nil
}

func (g *UIDMapGate) Sealed(nsid string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if nsid == "" {
		g.stats.Rejected++
		return false, ErrInvalidArgument
	}
	namespace := g.namespaces[nsid]
	if namespace == nil {
		g.stats.Unknown++
		g.stats.Rejected++
		return false, ErrNSUnknown
	}
	return namespace.sealed, nil
}

func (g *UIDMapGate) translateOneLocked(namespace *namespaceState, inside uint32) MapVerdict {
	interval, mapped, checks := namespace.inside.cover(inside)
	g.candidateComparisons += int64(checks)
	verdict := MapVerdict{NSID: namespace.id, Inside: inside, Epoch: namespace.epoch}
	g.stats.Translations++
	if !mapped {
		g.stats.Misses++
		return verdict
	}
	g.stats.Hits++
	offset := inside - interval.Inside
	verdict.Mapped = true
	verdict.Outside = interval.Outside + offset
	return verdict
}

func (g *UIDMapGate) Translate(nsid string, inside uint32) (MapVerdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if nsid == "" {
		g.stats.Rejected++
		return MapVerdict{}, ErrInvalidArgument
	}
	namespace := g.namespaces[nsid]
	if namespace == nil {
		g.stats.Unknown++
		g.stats.Rejected++
		return MapVerdict{}, ErrNSUnknown
	}
	return g.translateOneLocked(namespace, inside), nil
}

func (g *UIDMapGate) TranslateBatch(nsid string, inside []uint32) ([]MapVerdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if nsid == "" {
		g.stats.Rejected++
		return nil, ErrInvalidArgument
	}
	namespace := g.namespaces[nsid]
	if namespace == nil {
		g.stats.Unknown++
		g.stats.Rejected++
		return nil, ErrNSUnknown
	}
	verdicts := make([]MapVerdict, len(inside))
	for i, identifier := range inside {
		verdicts[i] = g.translateOneLocked(namespace, identifier)
	}
	return verdicts, nil
}

func (g *UIDMapGate) RangeCount(nsid string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	namespace := g.namespaces[nsid]
	if namespace == nil {
		return 0
	}
	return namespace.rangeCount
}

func (g *UIDMapGate) Ranges(nsid string) []NamespaceRange {
	g.mu.Lock()
	defer g.mu.Unlock()
	namespace := g.namespaces[nsid]
	if namespace == nil {
		return nil
	}
	return namespace.ranges()
}

func (g *UIDMapGate) LookupRange(nsid string, inside uint32) (NamespaceRange, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	namespace := g.namespaces[nsid]
	if namespace == nil {
		return NamespaceRange{}, false
	}
	interval, mapped, _ := namespace.inside.cover(inside)
	if !mapped {
		return NamespaceRange{}, false
	}
	offset := inside - interval.Inside
	return NamespaceRange{
		NSID:    nsid,
		Inside:  interval.Inside,
		Outside: interval.Outside + offset,
		Count:   interval.Count,
	}, true
}

func (g *UIDMapGate) Configure(cfg UIDMapConfig) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !validConfig(cfg) {
		g.stats.Rejected++
		return ErrInvalidArgument
	}
	if len(g.namespaces) > cfg.NamespaceCap {
		g.stats.Rejected++
		return fmt.Errorf("%w: namespace count %d exceeds cap %d", ErrInvalidArgument, len(g.namespaces), cfg.NamespaceCap)
	}
	for _, namespace := range g.namespaces {
		if namespace.rangeCount > cfg.MaxRanges {
			g.stats.Rejected++
			return fmt.Errorf("%w: namespace %q has %d ranges and cap is %d", ErrInvalidArgument, namespace.id, namespace.rangeCount, cfg.MaxRanges)
		}
	}
	g.cfg = cfg
	g.generation++
	g.stats.Generation = g.generation
	return nil
}

type snapshotNamespace struct {
	ID         string           `json:"id"`
	Epoch      uint64           `json:"epoch"`
	Generation uint64           `json:"generation"`
	Sealed     bool             `json:"sealed"`
	Ranges     []NamespaceRange `json:"ranges"`
}

type snapshotPayload struct {
	Format               string              `json:"format"`
	Version              int                 `json:"version"`
	Config               UIDMapConfig        `json:"config"`
	Generation           uint64              `json:"generation"`
	Stats                MapStats            `json:"stats"`
	CandidateComparisons int64               `json:"candidateComparisons"`
	SealChecks           int64               `json:"sealChecks"`
	Namespaces           []snapshotNamespace `json:"namespaces"`
}

func (g *UIDMapGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	payload := snapshotPayload{
		Format:               snapshotFormat,
		Version:              snapshotVersion,
		Config:               g.cfg,
		Generation:           g.generation,
		Stats:                g.stats,
		CandidateComparisons: g.candidateComparisons,
		SealChecks:           g.sealChecks,
		Namespaces:           make([]snapshotNamespace, 0, len(g.namespaces)),
	}
	for _, id := range sortedNamespaceIDs(g.namespaces) {
		namespace := g.namespaces[id]
		payload.Namespaces = append(payload.Namespaces, snapshotNamespace{
			ID:         namespace.id,
			Epoch:      namespace.epoch,
			Generation: namespace.generation,
			Sealed:     namespace.sealed,
			Ranges:     namespace.ranges(),
		})
	}
	data, err := json.Marshal(&payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

func (g *UIDMapGate) Restore(data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(data) == 0 {
		return fmt.Errorf("%w: empty snapshot", ErrBadSnapshot)
	}
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: invalid JSON: %v", ErrBadSnapshot, err)
	}
	if payload.Format != snapshotFormat || payload.Version != snapshotVersion {
		return fmt.Errorf("%w: unsupported snapshot format", ErrBadSnapshot)
	}
	if !validConfig(payload.Config) || payload.Generation == 0 {
		return fmt.Errorf("%w: invalid snapshot configuration", ErrBadSnapshot)
	}
	if payload.Stats.Writes < 0 || payload.Stats.Seals < 0 || payload.Stats.Translations < 0 ||
		payload.Stats.Hits < 0 || payload.Stats.Misses < 0 || payload.Stats.Rejected < 0 ||
		payload.Stats.SealedRejects < 0 || payload.Stats.OverlapRejects < 0 || payload.Stats.Unknown < 0 {
		return fmt.Errorf("%w: negative snapshot counters", ErrBadSnapshot)
	}
	if len(payload.Namespaces) > payload.Config.NamespaceCap {
		return fmt.Errorf("%w: namespace count exceeds snapshot capacity", ErrBadSnapshot)
	}
	namespaces := make(map[string]*namespaceState, len(payload.Namespaces))
	totalRanges := 0
	sealedCount := 0
	for _, dto := range payload.Namespaces {
		if dto.ID == "" {
			return fmt.Errorf("%w: empty namespace identifier", ErrBadSnapshot)
		}
		if _, exists := namespaces[dto.ID]; exists {
			return fmt.Errorf("%w: duplicate namespace %q", ErrBadSnapshot, dto.ID)
		}
		if len(dto.Ranges) > payload.Config.MaxRanges {
			return fmt.Errorf("%w: namespace %q exceeds range capacity", ErrBadSnapshot, dto.ID)
		}
		namespace := newNamespaceState(dto.ID, dto.Generation)
		namespace.epoch = dto.Epoch
		namespace.sealed = dto.Sealed
		for _, stored := range dto.Ranges {
			if stored.NSID != "" && stored.NSID != dto.ID {
				return fmt.Errorf("%w: range namespace mismatch", ErrBadSnapshot)
			}
			interval := mappingInterval{Inside: stored.Inside, Outside: stored.Outside, Count: stored.Count}
			if !validInterval(interval.Inside, interval.Count) || !validInterval(interval.Outside, interval.Count) {
				return fmt.Errorf("%w: invalid interval in namespace %q", ErrBadSnapshot, dto.ID)
			}
			if namespace.inside.hasConflict(interval) {
				return fmt.Errorf("%w: overlapping inside interval in namespace %q", ErrBadSnapshot, dto.ID)
			}
			namespace.inside.insert(interval)
			namespace.rangeCount++
		}
		if namespace.rangeCount == 0 && namespace.sealed {
			return fmt.Errorf("%w: sealed namespace %q has no ranges", ErrBadSnapshot, dto.ID)
		}
		expectedEpoch := uint64(1 + namespace.rangeCount)
		if namespace.sealed {
			expectedEpoch++
		}
		if namespace.epoch != expectedEpoch {
			return fmt.Errorf("%w: epoch mismatch for namespace %q", ErrBadSnapshot, dto.ID)
		}
		if namespace.generation == 0 || namespace.generation > payload.Generation {
			return fmt.Errorf("%w: generation mismatch for namespace %q", ErrBadSnapshot, dto.ID)
		}
		namespaces[dto.ID] = namespace
		totalRanges += namespace.rangeCount
		if namespace.sealed {
			sealedCount++
		}
	}
	outside := outsideTable{segments: make([]outsideSegment, 0)}
	for _, id := range sortedNamespaceIDs(namespaces) {
		for _, interval := range namespaces[id].intervals() {
			if outside.hasOtherOwnerConflict(interval, id) {
				return fmt.Errorf("%w: outside range claimed by multiple namespaces", ErrBadSnapshot)
			}
			outside.add(interval, id)
		}
	}
	g.cfg = payload.Config
	g.generation = payload.Generation
	g.stats = payload.Stats
	g.stats.Generation = payload.Generation
	g.stats.Namespaces = len(namespaces)
	g.stats.Sealed = sealedCount
	g.stats.Ranges = totalRanges
	g.namespaces = namespaces
	g.outside = outside
	g.candidateComparisons = payload.CandidateComparisons
	g.sealChecks = payload.SealChecks
	return nil
}

func (g *UIDMapGate) ResidentBytes() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	total := 0
	for _, namespace := range g.namespaces {
		total += int(unsafe.Sizeof(namespaceState{}))
		total += len(namespace.id)
		total += cap(namespace.inside.keys) * int(unsafe.Sizeof(uint32(0)))
		total += len(namespace.inside.buckets) * int(unsafe.Sizeof(mappingBucket{}))
		total += len(namespace.inside.buckets) * 64
		for _, bucket := range namespace.inside.buckets {
			total += cap(bucket.ranges) * int(unsafe.Sizeof(mappingInterval{}))
		}
	}
	total += cap(g.outside.segments) * int(unsafe.Sizeof(outsideSegment{}))
	total += len(g.namespaces) * 64
	return total
}

func namespaceConsistentLocked(namespace *namespaceState) bool {
	actualCount := 0
	var previous mappingInterval
	hasPrevious := false
	for _, key := range namespace.inside.keys {
		bucket := namespace.inside.buckets[key]
		if bucket == nil || bucket.key != key {
			return false
		}
		for _, interval := range bucket.ranges {
			actualCount++
			if !validInterval(interval.Inside, interval.Count) || !validInterval(interval.Outside, interval.Count) {
				return false
			}
			if hasPrevious {
				if previous.Inside > interval.Inside || intervalsOverlap(previous.Inside, previous.Count, interval.Inside, interval.Count) {
					return false
				}
			}
			previous = interval
			hasPrevious = true
		}
	}
	if actualCount != namespace.rangeCount || namespace.epoch == 0 {
		return false
	}
	if namespace.sealed && actualCount == 0 {
		return false
	}
	expectedEpoch := uint64(1 + actualCount)
	if namespace.sealed {
		expectedEpoch++
	}
	return namespace.epoch == expectedEpoch
}

func outsideTableConsistent(table outsideTable, namespaces map[string]*namespaceState) bool {
	for i, segment := range table.segments {
		if segment.end <= segment.start || namespaces[segment.owner] == nil {
			return false
		}
		if i > 0 && table.segments[i-1].end > segment.start {
			return false
		}
	}
	return true
}

func (g *UIDMapGate) Audit() (MapAudit, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	audit := MapAudit{
		Namespaces: len(g.namespaces),
		Generation: g.generation,
	}
	for _, id := range sortedNamespaceIDs(g.namespaces) {
		namespace := g.namespaces[id]
		audit.Ranges += namespace.rangeCount
		if namespace.sealed {
			audit.Sealed++
		}
		if !namespaceConsistentLocked(namespace) {
			audit.Inconsistent++
		}
	}
	if g.stats.Namespaces != audit.Namespaces ||
		g.stats.Sealed != audit.Sealed ||
		g.stats.Ranges != audit.Ranges ||
		g.stats.Generation != g.generation ||
		!outsideTableConsistent(g.outside, g.namespaces) {
		audit.Inconsistent++
	}
	return audit, nil
}
