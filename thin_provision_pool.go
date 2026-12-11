package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the thin pool.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrDuplicateVolume = errors.New("volume already exists")
	ErrVolumeNotFound  = errors.New("volume not found")
	ErrVolumeCap       = errors.New("volume capacity exhausted")
	ErrPoolExhausted   = errors.New("physical pool exhausted")
	ErrOvercommit      = errors.New("overcommit limit exceeded")
	ErrVolumeClosed    = errors.New("volume is not active")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Volume states kept by the pool.
const (
	VolumeActive  = "active"
	VolumeFrozen  = "frozen"
	VolumeDeleted = "deleted"
)

// PoolConfig bounds one thin pool.
type PoolConfig struct {
	MaxVolumes    int
	PhysicalBytes int64
	MaxOvercommit int
	BlockBytes    int64
}

// Volume is the externally visible state of one logical volume.
type Volume struct {
	ID           string
	VirtualBytes int64
	MappedBytes  int64
	State        string
}

// PoolStats counts the activity of one pool.
type PoolStats struct {
	Volumes      int
	Active       int
	MappedBytes  int64
	VirtualBytes int64
	Allocations  int
	Rejections   int
}

// ThinPool maps logical volume writes onto a bounded physical pool.
type ThinPool struct {
	cfg       PoolConfig
	mu        sync.Mutex
	seq       uint64
	vols      map[string]*volumeEntry
	stats     PoolStats
	highWater int
}

// volumeEntry is one volume and the state that is not part of its public view.
type volumeEntry struct {
	vol    Volume
	blocks int64
}

// NewThinPool builds an empty pool with the given bounds.
func NewThinPool(cfg PoolConfig) *ThinPool {
	return &ThinPool{
		cfg:  cfg,
		vols: make(map[string]*volumeEntry),
	}
}

// Configure replaces the bounds of the pool.
func (p *ThinPool) Configure(cfg PoolConfig) error {
	return errNotImplemented
}

// Config returns the bounds the pool was built with.
func (p *ThinPool) Config() PoolConfig {
	return p.cfg
}

// CreateVolume registers a logical volume with a virtual size.
func (p *ThinPool) CreateVolume(id string, virtualBytes int64) (Volume, error) {
	return Volume{}, errNotImplemented
}

// DeleteVolume removes a volume and releases its mapped blocks.
func (p *ThinPool) DeleteVolume(id string) error {
	return errNotImplemented
}

// MapBlocks charges blocks from the physical pool to a volume.
func (p *ThinPool) MapBlocks(id string, blocks int64) (Volume, error) {
	return Volume{}, errNotImplemented
}

// UnmapBlocks returns blocks from a volume to the physical pool.
func (p *ThinPool) UnmapBlocks(id string, blocks int64) (Volume, error) {
	return Volume{}, errNotImplemented
}

// ResizeVolume changes the virtual size of a volume.
func (p *ThinPool) ResizeVolume(id string, virtualBytes int64) (Volume, error) {
	return Volume{}, errNotImplemented
}

// FreezeVolume stops new mappings on a volume.
func (p *ThinPool) FreezeVolume(id string) (Volume, error) {
	return Volume{}, errNotImplemented
}

// ThawVolume resumes a frozen volume.
func (p *ThinPool) ThawVolume(id string) (Volume, error) {
	return Volume{}, errNotImplemented
}

// Volume returns the public view of one volume.
func (p *ThinPool) Volume(id string) (Volume, bool) {
	return Volume{}, false
}

// Volumes returns every registered volume.
func (p *ThinPool) Volumes() []Volume {
	return nil
}

// MappedBytes reports the physical bytes charged to one volume.
func (p *ThinPool) MappedBytes(id string) int64 {
	return 0
}

// PoolMappedBytes reports the physical bytes charged to all volumes.
func (p *ThinPool) PoolMappedBytes() int64 {
	return 0
}

// PoolVirtualBytes reports the sum of the virtual sizes.
func (p *ThinPool) PoolVirtualBytes() int64 {
	return 0
}

// OvercommitPercent reports the current overcommit percentage.
func (p *ThinPool) OvercommitPercent() int {
	return 0
}

// HighWater returns the configured high water mark.
func (p *ThinPool) HighWater() int {
	return 0
}

// SetHighWater replaces the high water mark.
func (p *ThinPool) SetHighWater(pct int) error {
	return errNotImplemented
}

// Stats reports the counters of the pool.
func (p *ThinPool) Stats() PoolStats {
	return PoolStats{}
}

// Snapshot exports the volumes and counters.
func (p *ThinPool) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole pool state with a snapshot.
func (p *ThinPool) Restore(data []byte) error {
	return errNotImplemented
}

// Audit returns a stable copy of every volume.
func (p *ThinPool) Audit() []Volume {
	return nil
}

// Generation reports the mapping generation of the pool.
func (p *ThinPool) Generation() uint64 {
	return 0
}

// Seal freezes the pool against new volumes.
func (p *ThinPool) Seal() error {
	return errNotImplemented
}

// poolSnapshot is the serialized form written by Snapshot.
type poolSnapshot struct {
	Config    PoolConfig
	Seq       uint64
	Volumes   []Volume
	Blocks    map[string]int64
	Stats     PoolStats
	HighWater int
}

// marshalPoolSnapshot encodes a snapshot.
func marshalPoolSnapshot(snap poolSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validPoolConfig reports whether the bounds are usable.
func validPoolConfig(cfg PoolConfig) bool {
	return cfg.MaxVolumes > 0 && cfg.PhysicalBytes > 0 && cfg.MaxOvercommit > 0 && cfg.BlockBytes > 0
}
