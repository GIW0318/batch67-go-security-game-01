package task

import (
	"errors"
	"sort"
	"sync"
	"time"
)

// Errors reported while validating id maps, mounting, checking permissions and
// restoring snapshots.
var (
	ErrInvalidIDMap       = errors.New("invalid id map")
	ErrIDMapOverlap       = errors.New("id map ranges overlap")
	ErrIDMapOverflow      = errors.New("id map range overflows uint32")
	ErrIDUnmapped         = errors.New("id is not mapped")
	ErrInvalidMount       = errors.New("invalid mount request")
	ErrMountExists        = errors.New("mount target already exists")
	ErrMountNotFound      = errors.New("mount not found")
	ErrMountTableFull     = errors.New("mount table limit exceeded")
	ErrGateClosed         = errors.New("gate is closed")
	ErrNotOwner           = errors.New("caller is not the mount owner")
	ErrInvalidPropagation = errors.New("invalid propagation transition")
	ErrPropagationPeer    = errors.New("invalid propagation peer")
	ErrBadSnapshot        = errors.New("malformed mount snapshot")
)

// Default bounds applied by a gate when a configuration leaves them at zero.
const (
	DefaultMaxMounts      = 256
	DefaultMaxIDMapRanges = 8

	defaultLatencyWindow = 4096
	maxUint32            = uint64(^uint32(0))
)

// IDMapRange maps one contiguous container identifier interval onto one
// contiguous host identifier interval.
type IDMapRange struct {
	ContainerID uint32
	HostID      uint32
	Length      uint32
}

// IDMap is an ordered set of disjoint identifier ranges.
type IDMap struct {
	Ranges []IDMapRange
}

// PropagationMode is the mount propagation mode of one mount.
type PropagationMode uint8

const (
	// PropagationPrivate keeps mount and unmount events local to the mount.
	PropagationPrivate PropagationMode = iota
	// PropagationShared shares mount and unmount events with a peer group.
	PropagationShared
	// PropagationSlave receives events from a shared peer without echoing back.
	PropagationSlave
	// PropagationUnbindable prevents the mount from being bind mounted.
	PropagationUnbindable
)

// MountID identifies one mount in the gate's mount table.
type MountID uint64

// MountOp is one operation checked against a mount's ownership and flags.
type MountOp uint8

const (
	// OpRead reads file contents.
	OpRead MountOp = iota + 1
	// OpWrite modifies file contents.
	OpWrite
	// OpExecute executes a file or traverses a directory.
	OpExecute
	// OpAppend appends to a file.
	OpAppend
	// OpTruncate truncates a file.
	OpTruncate
	// OpChmod changes mode bits.
	OpChmod
	// OpChown changes ownership.
	OpChown
	// OpUnlink removes a directory entry.
	OpUnlink
	// OpRename renames a directory entry.
	OpRename
)

// MountConfig describes one idmapped mount request. OwnerUID and OwnerGID are
// expressed in the container namespace and are translated through the maps.
type MountConfig struct {
	Source      string
	Target      string
	Mode        uint32
	OwnerUID    uint32
	OwnerGID    uint32
	UIDMap      IDMap
	GIDMap      IDMap
	Propagation PropagationMode
}

// MountInfo is a read-only view of one mounted entry.
type MountInfo struct {
	ID           MountID
	Source       string
	Target       string
	Mode         uint32
	OwnerUID     uint32
	OwnerGID     uint32
	HostOwnerUID uint32
	HostOwnerGID uint32
	UIDMap       IDMap
	GIDMap       IDMap
	Propagation  PropagationMode
	Peer         MountID
	Immutable    bool
	AppendOnly   bool
	Generation   uint64
}

// PermissionRequest asks whether a caller in the container namespace may carry
// out one operation on a mount.
type PermissionRequest struct {
	Mount MountID
	UID   uint32
	GID   uint32
	Op    MountOp
}

// PermissionDecision is the final answer for one permission request.
type PermissionDecision struct {
	Allowed   bool
	Class     string
	Reason    string
	MappedUID uint32
	MappedGID uint32
}

// GateConfig bounds the mount table, id map size and latency sample window.
type GateConfig struct {
	MaxMounts      int
	MaxIDMapRanges int
	LatencyWindow  int
}

// GateStats reports mount, decision and latency counters.
type GateStats struct {
	Mounts          int
	Mounted         uint64
	Unmounted       uint64
	Checks          uint64
	Allowed         uint64
	Denied          uint64
	MappingRejected uint64
	Restores        uint64
	P99Micros       int64
	MaxMicros       int64
}

// GateSnapshot is a complete, deep-copied mount table image.
type GateSnapshot struct {
	Generation uint64
	NextID     MountID
	Mounts     []MountInfo
}

type idInterval struct {
	start uint32
	end   uint32
}

// IdmappedMountGate owns the mount table, id maps, propagation peers and
// permission decisions for idmapped mounts.
type IdmappedMountGate struct {
	cfg            GateConfig
	mu             sync.Mutex
	closed         bool
	generation     uint64
	nextID         MountID
	mounts         map[MountID]*MountInfo
	targets        map[string]MountID
	stats          GateStats
	latencySamples []int64
	latencyHead    int
	latencyCount   int
}

// NewIdmappedMountGate builds an empty gate.
func NewIdmappedMountGate(cfg GateConfig) *IdmappedMountGate {
	cfg = normalizeGateConfig(cfg)
	return &IdmappedMountGate{
		cfg:            cfg,
		mounts:         make(map[MountID]*MountInfo),
		targets:        make(map[string]MountID),
		latencySamples: make([]int64, cfg.LatencyWindow),
	}
}

func normalizeGateConfig(cfg GateConfig) GateConfig {
	if cfg.MaxMounts <= 0 {
		cfg.MaxMounts = DefaultMaxMounts
	}
	// The product invariant is a hard 256-entry ledger. Explicit larger
	// configuration values cannot weaken that safety ceiling.
	if cfg.MaxMounts > DefaultMaxMounts {
		cfg.MaxMounts = DefaultMaxMounts
	}
	if cfg.MaxIDMapRanges <= 0 {
		cfg.MaxIDMapRanges = DefaultMaxIDMapRanges
	}
	if cfg.LatencyWindow <= 0 {
		cfg.LatencyWindow = defaultLatencyWindow
	}
	if cfg.LatencyWindow > 1<<20 {
		cfg.LatencyWindow = 1 << 20
	}
	return cfg
}

// Config returns the effective gate bounds.
func (g *IdmappedMountGate) Config() GateConfig {
	return g.cfg
}

func cloneIDMap(in IDMap) IDMap {
	if in.Ranges == nil {
		return IDMap{Ranges: make([]IDMapRange, 0)}
	}
	return IDMap{Ranges: append(make([]IDMapRange, 0, len(in.Ranges)), in.Ranges...)}
}

func cloneMountInfo(in *MountInfo) MountInfo {
	out := *in
	out.UIDMap = cloneIDMap(in.UIDMap)
	out.GIDMap = cloneIDMap(in.GIDMap)
	return out
}

func intervalsOverlap(a, b idInterval) bool {
	return a.start < b.end && b.start < a.end
}

func rangeIntervals(r IDMapRange) (container idInterval, host idInterval, err error) {
	containerEnd64 := uint64(r.ContainerID) + uint64(r.Length)
	hostEnd64 := uint64(r.HostID) + uint64(r.Length)
	if containerEnd64 > maxUint32 || hostEnd64 > maxUint32 {
		return idInterval{}, idInterval{}, ErrIDMapOverflow
	}
	return idInterval{start: r.ContainerID, end: uint32(containerEnd64)},
		idInterval{start: r.HostID, end: uint32(hostEnd64)},
		nil
}

// validateIDMap checks range length, uint32 overflow and disjointness in both
// the container and host identifier spaces. Intervals are half-open, so two
// ranges may be adjacent without overlapping.
func validateIDMap(m IDMap, maxRanges int) error {
	if len(m.Ranges) == 0 || len(m.Ranges) > maxRanges {
		return ErrInvalidIDMap
	}

	intervals := make([]struct {
		container idInterval
		host      idInterval
	}, 0, len(m.Ranges))
	for _, r := range m.Ranges {
		if r.Length == 0 {
			return ErrInvalidIDMap
		}
		container, host, err := rangeIntervals(r)
		if err != nil {
			return err
		}
		intervals = append(intervals, struct {
			container idInterval
			host      idInterval
		}{container: container, host: host})
	}

	for i := 0; i < len(intervals); i++ {
		for j := i + 1; j < len(intervals); j++ {
			if intervalsOverlap(intervals[i].container, intervals[j].container) ||
				intervalsOverlap(intervals[i].host, intervals[j].host) {
				return ErrIDMapOverlap
			}
		}
	}
	return nil
}

// ValidateIDMap checks range length, uint32 overflow and disjointness in both
// the container and host identifier spaces.
func (g *IdmappedMountGate) ValidateIDMap(m IDMap) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := validateIDMap(m, g.cfg.MaxIDMapRanges); err != nil {
		g.stats.MappingRejected++
		return err
	}
	return nil
}

func translateID(m IDMap, id uint32, containerToHost bool) (uint32, error) {
	id64 := uint64(id)
	for _, r := range m.Ranges {
		if r.Length == 0 {
			continue
		}
		var fromStart, toStart uint64
		if containerToHost {
			fromStart = uint64(r.ContainerID)
			toStart = uint64(r.HostID)
		} else {
			fromStart = uint64(r.HostID)
			toStart = uint64(r.ContainerID)
		}
		length := uint64(r.Length)
		if id64 >= fromStart && id64 < fromStart+length {
			translated := toStart + (id64 - fromStart)
			if translated > maxUint32 {
				return 0, ErrIDMapOverflow
			}
			return uint32(translated), nil
		}
	}
	return 0, ErrIDUnmapped
}

// TranslateToHost maps one container identifier to the host namespace.
func (g *IdmappedMountGate) TranslateToHost(m IDMap, containerID uint32) (uint32, error) {
	return translateID(m, containerID, true)
}

// TranslateToContainer maps one host identifier back to the container
// namespace.
func (g *IdmappedMountGate) TranslateToContainer(m IDMap, hostID uint32) (uint32, error) {
	return translateID(m, hostID, false)
}

func validateMountConfig(cfg MountConfig, maxRanges int) error {
	if cfg.Source == "" || cfg.Target == "" {
		return ErrInvalidMount
	}
	if cfg.Propagation > PropagationUnbindable {
		return ErrInvalidPropagation
	}
	if err := validateIDMap(cfg.UIDMap, maxRanges); err != nil {
		return err
	}
	if err := validateIDMap(cfg.GIDMap, maxRanges); err != nil {
		return err
	}
	return nil
}

func mappingError(err error) bool {
	return errors.Is(err, ErrInvalidIDMap) ||
		errors.Is(err, ErrIDMapOverlap) ||
		errors.Is(err, ErrIDMapOverflow) ||
		errors.Is(err, ErrIDUnmapped)
}

// Mount validates and inserts one idmapped mount into the mount table.
func (g *IdmappedMountGate) Mount(cfg MountConfig) (MountID, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		return 0, ErrGateClosed
	}
	if err := validateMountConfig(cfg, g.cfg.MaxIDMapRanges); err != nil {
		if mappingError(err) {
			g.stats.MappingRejected++
		}
		return 0, err
	}

	hostOwnerUID, err := translateID(cfg.UIDMap, cfg.OwnerUID, true)
	if err != nil {
		g.stats.MappingRejected++
		return 0, err
	}
	hostOwnerGID, err := translateID(cfg.GIDMap, cfg.OwnerGID, true)
	if err != nil {
		g.stats.MappingRejected++
		return 0, err
	}

	if _, exists := g.targets[cfg.Target]; exists {
		return 0, ErrMountExists
	}
	if len(g.mounts) >= g.cfg.MaxMounts {
		return 0, ErrMountTableFull
	}

	g.nextID++
	id := g.nextID
	record := &MountInfo{
		ID:           id,
		Source:       cfg.Source,
		Target:       cfg.Target,
		Mode:         cfg.Mode,
		OwnerUID:     cfg.OwnerUID,
		OwnerGID:     cfg.OwnerGID,
		HostOwnerUID: hostOwnerUID,
		HostOwnerGID: hostOwnerGID,
		UIDMap:       cloneIDMap(cfg.UIDMap),
		GIDMap:       cloneIDMap(cfg.GIDMap),
		Propagation:  cfg.Propagation,
		Generation:   1,
	}
	g.mounts[id] = record
	g.targets[cfg.Target] = id
	g.generation++
	g.stats.Mounted++
	g.stats.Mounts = len(g.mounts)
	return id, nil
}

// Unmount removes one mount and propagates shared unmount events to peers.
func (g *IdmappedMountGate) Unmount(id MountID) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		return ErrGateClosed
	}
	if _, ok := g.mounts[id]; !ok {
		return ErrMountNotFound
	}

	removed := make(map[MountID]struct{})
	queue := []MountID{id}
	for len(queue) > 0 {
		currentID := queue[0]
		queue = queue[1:]

		record, ok := g.mounts[currentID]
		if !ok {
			continue
		}
		if _, alreadyRemoved := removed[currentID]; alreadyRemoved {
			continue
		}
		removed[currentID] = struct{}{}

		delete(g.mounts, currentID)
		delete(g.targets, record.Target)
		g.stats.Unmounted++

		if record.Peer != 0 {
			if _, peerExists := g.mounts[record.Peer]; peerExists {
				queue = append(queue, record.Peer)
			}
		}
	}

	g.generation++
	g.stats.Mounts = len(g.mounts)
	return nil
}

// MountInfo returns one mount by identifier.
func (g *IdmappedMountGate) MountInfo(id MountID) (MountInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	record, ok := g.mounts[id]
	if !ok {
		return MountInfo{}, ErrMountNotFound
	}
	return cloneMountInfo(record), nil
}

// ListMounts returns all mounts in identifier order.
func (g *IdmappedMountGate) ListMounts() []MountInfo {
	g.mu.Lock()
	defer g.mu.Unlock()

	ids := make([]MountID, 0, len(g.mounts))
	for id := range g.mounts {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	result := make([]MountInfo, 0, len(ids))
	for _, id := range ids {
		result = append(result, cloneMountInfo(g.mounts[id]))
	}
	return result
}

func (g *IdmappedMountGate) requireOwnerLocked(record *MountInfo, callerUID uint32) error {
	if callerUID != record.OwnerUID {
		return ErrNotOwner
	}
	return nil
}

// Chown converts container ownership to host ownership and atomically updates
// the mount's owner.
func (g *IdmappedMountGate) Chown(id MountID, callerUID, uid, gid uint32) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		return ErrGateClosed
	}
	record, ok := g.mounts[id]
	if !ok {
		return ErrMountNotFound
	}
	if err := g.requireOwnerLocked(record, callerUID); err != nil {
		return err
	}

	hostUID, err := translateID(record.UIDMap, uid, true)
	if err != nil {
		return err
	}
	hostGID, err := translateID(record.GIDMap, gid, true)
	if err != nil {
		return err
	}

	record.OwnerUID = uid
	record.OwnerGID = gid
	record.HostOwnerUID = hostUID
	record.HostOwnerGID = hostGID
	record.Generation++
	g.generation++
	return nil
}

// SetImmutable switches the immutable flag after verifying ownership.
func (g *IdmappedMountGate) SetImmutable(id MountID, callerUID uint32, immutable bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		return ErrGateClosed
	}
	record, ok := g.mounts[id]
	if !ok {
		return ErrMountNotFound
	}
	if err := g.requireOwnerLocked(record, callerUID); err != nil {
		return err
	}
	record.Immutable = immutable
	record.Generation++
	g.generation++
	return nil
}

// SetAppendOnly switches the append-only flag after verifying ownership.
func (g *IdmappedMountGate) SetAppendOnly(id MountID, callerUID uint32, appendOnly bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		return ErrGateClosed
	}
	record, ok := g.mounts[id]
	if !ok {
		return ErrMountNotFound
	}
	if err := g.requireOwnerLocked(record, callerUID); err != nil {
		return err
	}
	record.AppendOnly = appendOnly
	record.Generation++
	g.generation++
	return nil
}

// detachPeerLocked removes the reciprocal link from a record and its old
// peer. The caller has already validated the requested transition.
func (g *IdmappedMountGate) detachPeerLocked(record *MountInfo) {
	oldPeerID := record.Peer
	record.Peer = 0
	if oldPeerID == 0 {
		return
	}
	oldPeer, ok := g.mounts[oldPeerID]
	if ok && oldPeer.Peer == record.ID {
		oldPeer.Peer = 0
		oldPeer.Propagation = PropagationPrivate
		oldPeer.Generation++
	}
}

// SetPropagation applies a propagation mode and links shared or slave peers.
func (g *IdmappedMountGate) SetPropagation(id MountID, mode PropagationMode, peer MountID) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		return ErrGateClosed
	}
	record, ok := g.mounts[id]
	if !ok {
		return ErrMountNotFound
	}
	if mode > PropagationUnbindable {
		return ErrInvalidPropagation
	}

	if mode == PropagationPrivate || mode == PropagationUnbindable {
		if peer != 0 {
			return ErrPropagationPeer
		}
		g.detachPeerLocked(record)
		record.Propagation = mode
		record.Generation++
		g.generation++
		return nil
	}

	if peer == 0 || peer == id {
		return ErrPropagationPeer
	}
	peerRecord, ok := g.mounts[peer]
	if !ok {
		return ErrMountNotFound
	}

	if peerRecord.Peer != id {
		g.detachPeerLocked(peerRecord)
	}
	g.detachPeerLocked(record)
	record.Peer = peer
	record.Propagation = mode
	record.Generation++

	// The API establishes a reciprocal propagation association. A slave
	// endpoint is attached to a shared master; a shared endpoint has a shared
	// counterpart.
	peerRecord.Peer = id
	peerRecord.Propagation = PropagationShared
	peerRecord.Generation++
	g.generation++
	return nil
}

func permissionClass(mount *MountInfo, mappedUID, mappedGID uint32) string {
	if mappedUID == mount.HostOwnerUID {
		return "owner"
	}
	if mappedGID == mount.HostOwnerGID {
		return "group"
	}
	return "other"
}

func classBit(mode uint32, class string, ownerBit, groupBit, otherBit uint32) uint32 {
	switch class {
	case "owner":
		return mode & ownerBit
	case "group":
		return mode & groupBit
	default:
		return mode & otherBit
	}
}

func flagDecision(op MountOp, immutable, appendOnly bool) (bool, string) {
	switch op {
	case OpRead, OpExecute:
		return false, ""
	case OpAppend:
		if immutable {
			return true, "immutable mount"
		}
		return false, ""
	case OpWrite, OpTruncate, OpChmod, OpChown, OpUnlink, OpRename:
		if immutable {
			return true, "immutable mount"
		}
		if appendOnly {
			return true, "append-only mount"
		}
		return false, ""
	default:
		return true, "unsupported operation"
	}
}

func dacDecision(mount *MountInfo, op MountOp, class string) (bool, string) {
	mode := mount.Mode & 0o777
	switch op {
	case OpRead:
		if classBit(mode, class, 0o400, 0o040, 0o004) != 0 {
			return true, "read mode bit allowed"
		}
	case OpWrite, OpAppend, OpTruncate:
		if classBit(mode, class, 0o200, 0o020, 0o002) != 0 {
			return true, "write mode bit allowed"
		}
	case OpExecute:
		if classBit(mode, class, 0o100, 0o010, 0o001) != 0 {
			return true, "execute mode bit allowed"
		}
	case OpChmod, OpChown:
		if class == "owner" {
			return true, "owner identity allowed"
		}
	case OpUnlink, OpRename:
		if classBit(mode, class, 0o200, 0o020, 0o002) != 0 {
			return true, "directory write mode bit allowed"
		}
	default:
		return false, "unsupported operation"
	}
	return false, "mode bits deny operation"
}

func (g *IdmappedMountGate) evaluatePermissionLocked(mount *MountInfo, req PermissionRequest) (PermissionDecision, error) {
	mappedUID, err := translateID(mount.UIDMap, req.UID, true)
	if err != nil {
		return PermissionDecision{}, err
	}
	mappedGID, err := translateID(mount.GIDMap, req.GID, true)
	if err != nil {
		return PermissionDecision{}, err
	}

	class := permissionClass(mount, mappedUID, mappedGID)
	decision := PermissionDecision{
		Class:     class,
		MappedUID: mappedUID,
		MappedGID: mappedGID,
	}

	if blocked, reason := flagDecision(req.Op, mount.Immutable, mount.AppendOnly); blocked {
		decision.Allowed = false
		decision.Reason = reason
		return decision, nil
	}

	allowed, reason := dacDecision(mount, req.Op, class)
	decision.Allowed = allowed
	decision.Reason = reason
	return decision, nil
}

// CheckPermission translates the caller's identifiers and adjudicates one
// operation against ownership, mode bits, immutable and append-only flags.
func (g *IdmappedMountGate) CheckPermission(req PermissionRequest) (PermissionDecision, error) {
	started := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	defer func() {
		g.recordLatencyLocked(time.Since(started))
	}()

	if g.closed {
		return PermissionDecision{}, ErrGateClosed
	}
	mount, ok := g.mounts[req.Mount]
	if !ok {
		return PermissionDecision{}, ErrMountNotFound
	}

	decision, err := g.evaluatePermissionLocked(mount, req)
	g.stats.Checks++
	if err == nil {
		if decision.Allowed {
			g.stats.Allowed++
		} else {
			g.stats.Denied++
		}
	}
	return decision, err
}

func (g *IdmappedMountGate) recordLatencyLocked(elapsed time.Duration) {
	if len(g.latencySamples) == 0 {
		return
	}
	g.latencySamples[g.latencyHead] = elapsed.Nanoseconds()
	g.latencyHead = (g.latencyHead + 1) % len(g.latencySamples)
	if g.latencyCount < len(g.latencySamples) {
		g.latencyCount++
	}
}

func latencyPercentileMicros(samples []int64, count int) (p99 int64, maximum int64) {
	if count == 0 {
		return 0, 0
	}
	values := append(make([]int64, 0, count), samples[:count]...)
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	maxNanos := values[count-1]
	index := (99*count - 1) / 100
	p99Nanos := values[index]
	return (p99Nanos + 999) / 1000, (maxNanos + 999) / 1000
}

// MountCount returns the current number of mounts.
func (g *IdmappedMountGate) MountCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.mounts)
}

// Stats reports mount, decision and latency counters.
func (g *IdmappedMountGate) Stats() GateStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	result := g.stats
	result.Mounts = len(g.mounts)
	result.P99Micros, result.MaxMicros = latencyPercentileMicros(g.latencySamples, g.latencyCount)
	return result
}

// Snapshot deep-copies the whole mount table.
func (g *IdmappedMountGate) Snapshot() (GateSnapshot, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		return GateSnapshot{}, ErrGateClosed
	}

	ids := make([]MountID, 0, len(g.mounts))
	for id := range g.mounts {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	mounts := make([]MountInfo, 0, len(ids))
	for _, id := range ids {
		mounts = append(mounts, cloneMountInfo(g.mounts[id]))
	}
	return GateSnapshot{
		Generation: g.generation,
		NextID:     g.nextID,
		Mounts:     mounts,
	}, nil
}

func validateSnapshot(snapshot GateSnapshot, maxMounts, maxRanges int) (map[MountID]*MountInfo, map[string]MountID, MountID, error) {
	if len(snapshot.Mounts) > maxMounts {
		return nil, nil, 0, ErrBadSnapshot
	}

	mounts := make(map[MountID]*MountInfo, len(snapshot.Mounts))
	targets := make(map[string]MountID, len(snapshot.Mounts))
	var maxID MountID

	for index := range snapshot.Mounts {
		entry := snapshot.Mounts[index]
		if entry.ID == 0 || entry.Source == "" || entry.Target == "" {
			return nil, nil, 0, ErrBadSnapshot
		}
		if _, duplicateID := mounts[entry.ID]; duplicateID {
			return nil, nil, 0, ErrBadSnapshot
		}
		if _, duplicateTarget := targets[entry.Target]; duplicateTarget {
			return nil, nil, 0, ErrBadSnapshot
		}
		if entry.Propagation > PropagationUnbindable {
			return nil, nil, 0, ErrBadSnapshot
		}
		if err := validateIDMap(entry.UIDMap, maxRanges); err != nil {
			return nil, nil, 0, ErrBadSnapshot
		}
		if err := validateIDMap(entry.GIDMap, maxRanges); err != nil {
			return nil, nil, 0, ErrBadSnapshot
		}

		hostUID, err := translateID(entry.UIDMap, entry.OwnerUID, true)
		if err != nil || entry.HostOwnerUID != hostUID {
			return nil, nil, 0, ErrBadSnapshot
		}
		hostGID, err := translateID(entry.GIDMap, entry.OwnerGID, true)
		if err != nil || entry.HostOwnerGID != hostGID {
			return nil, nil, 0, ErrBadSnapshot
		}

		record := cloneMountInfo(&entry)
		clonedRecord := record
		mounts[entry.ID] = &clonedRecord
		targets[entry.Target] = entry.ID
		if entry.ID > maxID {
			maxID = entry.ID
		}
	}

	for _, entry := range mounts {
		if entry.Peer == 0 {
			if entry.Propagation == PropagationShared || entry.Propagation == PropagationSlave {
				return nil, nil, 0, ErrBadSnapshot
			}
			continue
		}

		peer, ok := mounts[entry.Peer]
		if !ok || entry.Peer == entry.ID || peer.Peer != entry.ID {
			return nil, nil, 0, ErrBadSnapshot
		}
		switch entry.Propagation {
		case PropagationShared:
			if peer.Propagation != PropagationShared {
				return nil, nil, 0, ErrBadSnapshot
			}
		case PropagationSlave:
			if peer.Propagation != PropagationShared {
				return nil, nil, 0, ErrBadSnapshot
			}
		default:
			return nil, nil, 0, ErrBadSnapshot
		}
	}

	nextID := snapshot.NextID
	if nextID <= maxID {
		nextID = maxID + 1
	}
	return mounts, targets, nextID, nil
}

// Restore atomically replaces the mount table after validating the whole
// snapshot. No live record is modified while validation is in progress.
func (g *IdmappedMountGate) Restore(snapshot GateSnapshot) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.closed {
		return ErrGateClosed
	}

	candidateMounts, candidateTargets, nextID, err := validateSnapshot(
		snapshot, g.cfg.MaxMounts, g.cfg.MaxIDMapRanges,
	)
	if err != nil {
		return err
	}

	g.mounts = candidateMounts
	g.targets = candidateTargets
	g.nextID = nextID
	g.generation = snapshot.Generation
	g.stats.Mounts = len(g.mounts)
	g.stats.Restores++
	return nil
}

// Close closes the gate and rejects further mutations and permission checks.
func (g *IdmappedMountGate) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
	return nil
}
