package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while observing connections and restoring profiles.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrSrcUnknown      = errors.New("source not observed")
	ErrIsolationBudget = errors.New("isolation duration budget exceeded")
	ErrBadSnapshot     = errors.New("malformed scan profile snapshot")
)

// Source states kept by the diversity gate.
const (
	StateObserving  = "observing"
	StateSuspicious = "suspicious"
	StateScanning   = "scanning"
	StateIsolated   = "isolated"
)

// ScanConfig bounds the sampling window, thresholds, isolation span and
// destination set.
type ScanConfig struct {
	WindowBuckets    int
	BucketSpan       int64
	HalfLife         int64
	PortThreshold    int
	FailureThreshold float64
	DestThreshold    int
	QuarantineSpan   int64
	MaxQuarantine    int64
	MaxDestinations  int
	RelaxFactor      float64
}

// ConnEvent is one connection attempt observed at a logical tick.
type ConnEvent struct {
	Src     string
	Dst     string
	DstPort int
	Success bool
	At      int64
}

// SourceProfile is the current scan picture of one source address.
type SourceProfile struct {
	Src            string
	State          string
	DistinctPorts  float64
	FailureRatio   float64
	DistinctDests  int
	Observations   int
	IsolationUntil int64
}

// ScanStats reports profile and isolation counters.
type ScanStats struct {
	Sources          int
	Observing        int
	Suspicious       int
	Isolated         int
	Events           int
	AllowedSources   int
	Isolations       int
	MinimalResponses int
	Evictions        int
	DestDrops        int
	BudgetRejections int
}

// PortScanDiversityGate owns per source scan profiles and their isolation
// state.
type PortScanDiversityGate struct {
	cfg ScanConfig
	mu  sync.Mutex
}

// NewPortScanDiversityGate builds an empty gate with the given bounds.
func NewPortScanDiversityGate(cfg ScanConfig) *PortScanDiversityGate {
	return &PortScanDiversityGate{cfg: cfg}
}

// Config returns the bounds the gate was built with.
func (g *PortScanDiversityGate) Config() ScanConfig {
	return g.cfg
}

// AllowSource adds a source to the allow set, which only relaxes thresholds.
func (g *PortScanDiversityGate) AllowSource(src string) error {
	return errNotImplemented
}

// RevokeAllowed removes a source from the allow set.
func (g *PortScanDiversityGate) RevokeAllowed(src string) error {
	return errNotImplemented
}

// Observe records one connection attempt and recomputes the source verdict.
func (g *PortScanDiversityGate) Observe(ev ConnEvent) (SourceProfile, error) {
	return SourceProfile{}, errNotImplemented
}

// Profile returns the current picture of one source address.
func (g *PortScanDiversityGate) Profile(src string) (SourceProfile, bool) {
	return SourceProfile{}, false
}

// Advance expires isolations at the given logical tick and returns how many
// sources were released.
func (g *PortScanDiversityGate) Advance(now int64) int {
	return 0
}

// Isolate moves one known source into isolation for the configured span.
func (g *PortScanDiversityGate) Isolate(src string, now int64) error {
	return errNotImplemented
}

// Release clears isolation of one source.
func (g *PortScanDiversityGate) Release(src string) error {
	return errNotImplemented
}

// Alerts returns the sources currently judged or isolated, sorted by address.
func (g *PortScanDiversityGate) Alerts() []string {
	return nil
}

// Stats reports profile and isolation counters.
func (g *PortScanDiversityGate) Stats() ScanStats {
	return ScanStats{}
}

// Snapshot exports profiles, allow set and counters at the current logical
// tick.
func (g *PortScanDiversityGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state from a snapshot.
func (g *PortScanDiversityGate) Restore(data []byte) error {
	return errNotImplemented
}
