package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering codes, verifying scans and moving the
// sharded records through snapshots.
var (
	ErrInvalidRequest     = errors.New("invalid scan request")
	ErrInvalidCode        = errors.New("invalid code segment or signature")
	ErrCodeExists         = errors.New("code already registered")
	ErrCodeUnknown        = errors.New("code not registered")
	ErrChannelRateLimited = errors.New("channel rate limit exceeded")
	ErrAlertBudget        = errors.New("clone alert budget exhausted")
	ErrInvalidConfig      = errors.New("invalid gate configuration")
	ErrBadSnapshot        = errors.New("malformed gate snapshot")
)

// SiteLocation is the map position of a verification site.
type SiteLocation struct {
	XKM float64
	YKM float64
}

// CounterfeitConfig carries the shard layout, the clone aggregation window
// and the per-code and per-channel budgets.
type CounterfeitConfig struct {
	ShardCount           int
	CloneWindowSeconds   int64
	CloneDistanceKM      float64
	MaxRecordsPerCode    int
	ChannelRateLimit     int
	ChannelWindowSeconds int64
	MaxAlerts            int
	AlertLevelFarKM      float64
	Sites                map[string]SiteLocation
}

// CodeRecord is the registration and first scan state of one code.
type CodeRecord struct {
	Code         string
	CheckSegment string
	Signature    string
	FirstSite    string
	FirstAt      int64
	Scans        int
	Shard        int
}

// ScanRequest is one verification attempt at a site and channel.
type ScanRequest struct {
	Code         string
	CheckSegment string
	Signature    string
	Site         string
	Channel      string
	At           int64
}

// ScanResult is the verdict of one verification attempt.
type ScanResult struct {
	Genuine bool
	First   bool
	Alert   string
	Level   int
	Reason  string
	Scans   int
}

// CloneAlert is the aggregated clone alert of one code.
type CloneAlert struct {
	Code        string
	Sites       []string
	SpanSeconds int64
	Level       int
	DistanceKM  float64
}

// ShardState reports the occupancy of one shard.
type ShardState struct {
	Index  int
	Codes  int
	Scans  int
	Alerts int
}

// CounterfeitStats reports the accumulated counters of the gate.
type CounterfeitStats struct {
	Codes          int
	Scans          int
	FirstScans     int
	Repeats        int
	Alerts         int
	Rejected       int
	Invalid        int
	RateLimited    int
	RecordsDropped int
	AlertsCapped   int
}

// AntiCounterfeitFirstScanGate owns the sharded code records, the first scan
// markers and the aggregated clone alerts.
type AntiCounterfeitFirstScanGate struct {
	cfg CounterfeitConfig
	mu  sync.Mutex
	now int64
}

// NewAntiCounterfeitFirstScanGate builds an empty gate with the given limits.
func NewAntiCounterfeitFirstScanGate(cfg CounterfeitConfig) *AntiCounterfeitFirstScanGate {
	return &AntiCounterfeitFirstScanGate{cfg: cfg}
}

// Config returns the limits the gate was built with.
func (g *AntiCounterfeitFirstScanGate) Config() CounterfeitConfig {
	return g.cfg
}

// SetNow moves the logical clock used for the rate and aggregation windows.
func (g *AntiCounterfeitFirstScanGate) SetNow(now int64) {
	g.now = now
}

// RegisterCode adds one code with its check segment and signature.
func (g *AntiCounterfeitFirstScanGate) RegisterCode(code, checkSegment, signature string) error {
	return errNotImplemented
}

// Scan verifies one code and applies the first scan and clone rules.
func (g *AntiCounterfeitFirstScanGate) Scan(req ScanRequest) (ScanResult, error) {
	return ScanResult{}, errNotImplemented
}

// CodeState returns the record of one code.
func (g *AntiCounterfeitFirstScanGate) CodeState(code string) (CodeRecord, bool) {
	return CodeRecord{}, false
}

// Alerts returns the aggregated clone alerts ordered by code.
func (g *AntiCounterfeitFirstScanGate) Alerts() []CloneAlert {
	return nil
}

// AlertFor returns the aggregated alert of one code.
func (g *AntiCounterfeitFirstScanGate) AlertFor(code string) (CloneAlert, bool) {
	return CloneAlert{}, false
}

// Shards returns the occupancy of every shard ordered by index.
func (g *AntiCounterfeitFirstScanGate) Shards() []ShardState {
	return nil
}

// Stats reports the accumulated counters.
func (g *AntiCounterfeitFirstScanGate) Stats() CounterfeitStats {
	return CounterfeitStats{}
}

// Snapshot exports the sharded records, first scan markers and alerts.
func (g *AntiCounterfeitFirstScanGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state from a snapshot.
func (g *AntiCounterfeitFirstScanGate) Restore(data []byte) error {
	return errNotImplemented
}
