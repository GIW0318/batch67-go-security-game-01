package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while validating requests, enforcing the profile limits and
// moving the gate state through snapshots.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrFutureRequest  = errors.New("request timestamp is in the future")
	ErrStaleRequest   = errors.New("request timestamp is outside the window")
	ErrInvalidConfig  = errors.New("invalid gate configuration")
	ErrSourceNotFound = errors.New("profile not found")
	ErrBadSnapshot    = errors.New("malformed gate snapshot")
)

// GateConfig carries the rolling window, the three abuse thresholds, the
// per-profile budgets and the reauthentication validity.
type GateConfig struct {
	WindowSeconds       int64
	TargetBaseline      int
	WeakRatioLimit      float64
	WeakEnctypes        []string
	HighValueServices   []string
	MaxEntriesPerSource int
	MaxTargetsPerSource int
	MaxDecisions        int
	DecayPercent        int
	ReauthSeconds       int64
}

// SpnRequest is one service ticket request observed at the gate.
type SpnRequest struct {
	Principal  string
	Service    string
	Enctype    string
	SourceHost string
	At         int64
	Failed     bool
}

// SpnVerdict is the gate decision returned for a single request.
type SpnVerdict struct {
	Allowed        bool
	Enforced       bool
	RequiresReauth bool
	Stage          string
	Reason         string
}

// SpnProfile is the abuse profile of one source and principal pair.
type SpnProfile struct {
	Source       string
	Principal    string
	WindowStart  int64
	WindowEnd    int64
	Targets      []string
	TargetCount  int
	Entries      int
	WeakCount    int
	WeakRatio    float64
	Failures     int
	HighValueHit bool
	Stage        string
	Enforced     bool
	Decisions    int
	ReauthUntil  int64
}

// SpnGateStats reports the accumulated counters of the gate.
type SpnGateStats struct {
	Profiles   int
	Entries    int
	Decisions  int
	Rejected   int
	Evicted    int
	Deduped    int
	WeakDenied int
}

// KerberosSpnRequestGate owns the rolling profiles keyed by source and
// principal together with the reauthentication deadlines.
type KerberosSpnRequestGate struct {
	cfg GateConfig
	mu  sync.Mutex
	now int64
}

// NewKerberosSpnRequestGate builds an empty gate with the given limits.
func NewKerberosSpnRequestGate(cfg GateConfig) *KerberosSpnRequestGate {
	return &KerberosSpnRequestGate{cfg: cfg}
}

// Config returns the limits the gate was built with.
func (g *KerberosSpnRequestGate) Config() GateConfig {
	return g.cfg
}

// SetNow moves the logical clock used to roll the window.
func (g *KerberosSpnRequestGate) SetNow(now int64) {
	g.now = now
}

// Now returns the logical clock of the gate.
func (g *KerberosSpnRequestGate) Now() int64 {
	return 0
}

// Observe records one request and returns the verdict for it.
func (g *KerberosSpnRequestGate) Observe(req SpnRequest) (SpnVerdict, error) {
	return SpnVerdict{}, errNotImplemented
}

// Profile returns the profile of one source and principal pair.
func (g *KerberosSpnRequestGate) Profile(source, principal string) (SpnProfile, bool) {
	return SpnProfile{}, false
}

// Profiles returns all profiles ordered by source and principal.
func (g *KerberosSpnRequestGate) Profiles() []SpnProfile {
	return nil
}

// CompleteReauth records a successful reauthentication valid until the given
// logical time.
func (g *KerberosSpnRequestGate) CompleteReauth(source, principal string, at int64) error {
	return errNotImplemented
}

// ReauthUntil returns the reauthentication deadline of a profile.
func (g *KerberosSpnRequestGate) ReauthUntil(source, principal string) (int64, bool) {
	return 0, false
}

// Forget removes one profile and its decision history.
func (g *KerberosSpnRequestGate) Forget(source, principal string) error {
	return errNotImplemented
}

// Stats reports the accumulated counters.
func (g *KerberosSpnRequestGate) Stats() SpnGateStats {
	return SpnGateStats{}
}

// Snapshot exports every profile and the logical clock.
func (g *KerberosSpnRequestGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state from a snapshot.
func (g *KerberosSpnRequestGate) Restore(data []byte) error {
	return errNotImplemented
}
