package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the watermark aggregator.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrLateEvent        = errors.New("event is older than the allowed lateness")
	ErrWatermarkRegress = errors.New("watermark must not move backwards")
	ErrWindowCap        = errors.New("open window capacity exhausted")
	ErrKeyCap           = errors.New("key capacity exhausted")
	ErrWindowNotFound   = errors.New("window not found")
	ErrSealed           = errors.New("aggregator is sealed")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Window states kept by the aggregator.
const (
	WindowOpen  = "open"
	WindowFired = "fired"
)

// WatermarkConfig bounds one aggregator.
type WatermarkConfig struct {
	MaxWindows  int
	MaxKeys     int
	WindowSpan  int
	MaxLateness int
}

// Event is one accepted event-time record.
type Event struct {
	Key   string
	Time  int
	Value string
}

// Window is one event-time window.
type Window struct {
	ID    string
	Start int
	End   int
	Count int
	State string
}

// WatermarkStats counts the activity of one aggregator.
type WatermarkStats struct {
	Events     int
	Windows    int
	Fired      int
	Late       int
	Keys       int
	Values     int
	Rejections int
}

// WatermarkAggregator buffers events into event-time windows and fires a
// window only after the watermark passes its end plus the allowed lateness.
type WatermarkAggregator struct {
	cfg     WatermarkConfig
	mu      sync.Mutex
	seq     uint64
	gen     uint64
	water   int
	windows map[string]*windowEntry
	fired   []Window
	keys    map[string]int
	stats   WatermarkStats
	sealed  bool
}

// windowEntry is one window and the state that is not part of its public view.
type windowEntry struct {
	window Window
	values []string
	keys   map[string]int
}

// NewWatermarkAggregator builds an empty aggregator with the given bounds.
func NewWatermarkAggregator(cfg WatermarkConfig) *WatermarkAggregator {
	return &WatermarkAggregator{
		cfg:     cfg,
		windows: make(map[string]*windowEntry),
		keys:    make(map[string]int),
	}
}

// Configure replaces the bounds of the aggregator.
func (a *WatermarkAggregator) Configure(cfg WatermarkConfig) error {
	return errNotImplemented
}

// Config returns the bounds the aggregator was built with.
func (a *WatermarkAggregator) Config() WatermarkConfig {
	return a.cfg
}

// AddEvent buffers one event into its event-time window.
func (a *WatermarkAggregator) AddEvent(key string, eventTime int, value string) (Event, error) {
	return Event{}, errNotImplemented
}

// AdvanceWatermark moves the watermark forward and returns the windows that
// became fireable.
func (a *WatermarkAggregator) AdvanceWatermark(t int) ([]Window, error) {
	return nil, errNotImplemented
}

// Watermark reports the current event-time watermark.
func (a *WatermarkAggregator) Watermark() int {
	return 0
}

// Window returns one open window.
func (a *WatermarkAggregator) Window(id string) (Window, bool) {
	return Window{}, false
}

// Windows returns every open window ordered by start time.
func (a *WatermarkAggregator) Windows() []Window {
	return nil
}

// Fired returns every fired window in fire order.
func (a *WatermarkAggregator) Fired() []Window {
	return nil
}

// KeyCount reports how many buffered values one key has.
func (a *WatermarkAggregator) KeyCount(key string) int {
	return 0
}

// Values returns the buffered values of one key in arrival order.
func (a *WatermarkAggregator) Values(key string) []string {
	return nil
}

// Flush fires every open window.
func (a *WatermarkAggregator) Flush() ([]Window, error) {
	return nil, errNotImplemented
}

// Stats reports the counters of the aggregator.
func (a *WatermarkAggregator) Stats() WatermarkStats {
	return WatermarkStats{}
}

// Snapshot exports the watermark, open windows and counters.
func (a *WatermarkAggregator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole aggregator state with a snapshot.
func (a *WatermarkAggregator) Restore(data []byte) error {
	return errNotImplemented
}

// SetWindowSpan replaces the event-time window span.
func (a *WatermarkAggregator) SetWindowSpan(n int) error {
	return errNotImplemented
}

// SetMaxLateness replaces the allowed lateness behind the watermark.
func (a *WatermarkAggregator) SetMaxLateness(n int) error {
	return errNotImplemented
}

// SetMaxWindows replaces the open window capacity.
func (a *WatermarkAggregator) SetMaxWindows(n int) error {
	return errNotImplemented
}

// SetMaxKeys replaces the key capacity.
func (a *WatermarkAggregator) SetMaxKeys(n int) error {
	return errNotImplemented
}

// Seal stops the aggregator from accepting new events.
func (a *WatermarkAggregator) Seal() error {
	return errNotImplemented
}

// Sealed reports whether the aggregator has been sealed.
func (a *WatermarkAggregator) Sealed() bool {
	return false
}

// Generation reports the snapshot generation.
func (a *WatermarkAggregator) Generation() uint64 {
	return 0
}

// Audit returns a stable copy of every open window.
func (a *WatermarkAggregator) Audit() []Window {
	return nil
}

// watermarkSnapshot is the serialized form written by Snapshot.
type watermarkSnapshot struct {
	Config  WatermarkConfig
	Seq     uint64
	Gen     uint64
	Water   int
	Windows []Window
	Values  map[string][]string
	Fired   []Window
	Keys    map[string]int
	Stats   WatermarkStats
	Sealed  bool
}

// marshalWatermarkSnapshot encodes a snapshot.
func marshalWatermarkSnapshot(snap watermarkSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validWatermarkConfig reports whether the bounds are usable.
func validWatermarkConfig(cfg WatermarkConfig) bool {
	return cfg.MaxWindows > 0 && cfg.MaxKeys > 0 && cfg.WindowSpan > 0 && cfg.MaxLateness >= 0
}
