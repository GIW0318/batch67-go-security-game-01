package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the zoned writer.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrZoneNotFound    = errors.New("zone not found")
	ErrZoneExists      = errors.New("zone already exists")
	ErrZoneFull        = errors.New("zone is full")
	ErrZoneNotFull     = errors.New("zone is not full")
	ErrRandomWrite     = errors.New("write offset is not the zone write pointer")
	ErrAppendTooLarge  = errors.New("append exceeds the per-write block limit")
	ErrZoneCap         = errors.New("zone capacity exhausted")
	ErrSealed          = errors.New("writer is sealed")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Zone states kept by the writer.
const (
	ZoneEmpty = "empty"
	ZoneOpen  = "open"
	ZoneFull  = "full"
)

// ZoneConfig bounds one zoned writer.
type ZoneConfig struct {
	MaxZones       int
	ZoneBlocks     int
	MaxAppendBlock int
}

// Zone is the externally visible state of one append-only zone.
type Zone struct {
	ID           int
	State        string
	WritePointer int
	Capacity     int
	Generation   uint64
}

// AppendResult describes one accepted sequential write.
type AppendResult struct {
	ZoneID     int
	Start      int
	Blocks     int
	Generation uint64
}

// ZoneStats counts the activity of one zoned writer.
type ZoneStats struct {
	Zones      int
	Open       int
	Full       int
	Appended   int
	Blocks     int
	Resets     int
	Rejections int
}

// ZonedWriter appends records to zone write pointers and rejects random
// writes.
type ZonedWriter struct {
	cfg    ZoneConfig
	mu     sync.Mutex
	seq    uint64
	zones  map[int]*zoneEntry
	stats  ZoneStats
	sealed bool
}

// zoneEntry is one zone and the state that is not part of its public view.
type zoneEntry struct {
	zone   Zone
	blocks []string
}

// NewZoneWriter builds an empty writer with the given bounds.
func NewZoneWriter(cfg ZoneConfig) *ZonedWriter {
	return &ZonedWriter{
		cfg:   cfg,
		zones: make(map[int]*zoneEntry),
	}
}

// Configure replaces the bounds of the writer.
func (w *ZonedWriter) Configure(cfg ZoneConfig) error {
	return errNotImplemented
}

// Config returns the bounds the writer was built with.
func (w *ZonedWriter) Config() ZoneConfig {
	return w.cfg
}

// OpenZone opens a new empty zone.
func (w *ZonedWriter) OpenZone(id int) (Zone, error) {
	return Zone{}, errNotImplemented
}

// Append writes records at the zone write pointer.
func (w *ZonedWriter) Append(zoneID int, payloads []string) (AppendResult, error) {
	return AppendResult{}, errNotImplemented
}

// WriteAt writes records at an explicit offset and only accepts the current
// write pointer.
func (w *ZonedWriter) WriteAt(zoneID int, offset int, payloads []string) (AppendResult, error) {
	return AppendResult{}, errNotImplemented
}

// Reset empties a full zone and advances its generation.
func (w *ZonedWriter) Reset(zoneID int) (Zone, error) {
	return Zone{}, errNotImplemented
}

// Zone returns the public view of one zone.
func (w *ZonedWriter) Zone(id int) (Zone, bool) {
	return Zone{}, false
}

// Zones returns every zone ordered by identifier.
func (w *ZonedWriter) Zones() []Zone {
	return nil
}

// WritePointer reports the next writable block of one zone.
func (w *ZonedWriter) WritePointer(zoneID int) int {
	return 0
}

// ZoneGeneration reports the reset generation of one zone.
func (w *ZonedWriter) ZoneGeneration(zoneID int) uint64 {
	return 0
}

// BlockAt returns the stored record at one block index.
func (w *ZonedWriter) BlockAt(zoneID int, index int) (string, bool) {
	return "", false
}

// OpenZones reports how many zones accept appends.
func (w *ZonedWriter) OpenZones() int {
	return 0
}

// Stats reports the counters of the writer.
func (w *ZonedWriter) Stats() ZoneStats {
	return ZoneStats{}
}

// Snapshot exports the zones, block contents and counters.
func (w *ZonedWriter) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole writer state with a snapshot.
func (w *ZonedWriter) Restore(data []byte) error {
	return errNotImplemented
}

// SetZoneBlocks replaces the capacity of newly opened zones.
func (w *ZonedWriter) SetZoneBlocks(n int) error {
	return errNotImplemented
}

// SetMaxAppendBlocks replaces the per-append block limit.
func (w *ZonedWriter) SetMaxAppendBlocks(n int) error {
	return errNotImplemented
}

// Seal stops the writer from accepting appends and new zones.
func (w *ZonedWriter) Seal() error {
	return errNotImplemented
}

// Sealed reports whether the writer has been sealed.
func (w *ZonedWriter) Sealed() bool {
	return false
}

// Generation reports the snapshot generation.
func (w *ZonedWriter) Generation() uint64 {
	return 0
}

// Audit returns a stable copy of every zone.
func (w *ZonedWriter) Audit() []Zone {
	return nil
}

// zoneSnapshot is the serialized form written by Snapshot.
type zoneSnapshot struct {
	Config ZoneConfig
	Seq    uint64
	Zones  []Zone
	Blocks map[int][]string
	Stats  ZoneStats
	Sealed bool
	Gen    uint64
}

// marshalZoneSnapshot encodes a snapshot.
func marshalZoneSnapshot(snap zoneSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validZoneConfig reports whether the bounds are usable.
func validZoneConfig(cfg ZoneConfig) bool {
	return cfg.MaxZones > 0 && cfg.ZoneBlocks > 0 && cfg.MaxAppendBlock > 0
}
