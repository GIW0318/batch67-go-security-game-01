package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering neighbors and adjudicating routes.
var (
	ErrInvalidNeighbor    = errors.New("invalid neighbor registration")
	ErrNeighborExists     = errors.New("neighbor already registered")
	ErrNeighborNotFound   = errors.New("neighbor not registered")
	ErrInvalidRoute       = errors.New("invalid route")
	ErrStaleGeneration    = errors.New("route generation is not current")
	ErrGenerationConflict = errors.New("prefix already published in this generation")
	ErrLeakBlocked        = errors.New("leak-marked route must not reach peer or upstream")
	ErrLeakDowngrade      = errors.New("leak source is not a local upstream")
	ErrOverBudget         = errors.New("registry or evaluation budget exceeded")
	ErrBadSnapshot        = errors.New("malformed route snapshot")
)

// Role is the registered relationship of a neighbor.
type Role int

// Neighbor roles understood by the leak adjudicator.
const (
	RoleUnknown Role = iota
	RoleUpstream
	RolePeer
	RoleDownstream
)

// Neighbor is one registry entry: address, autonomous system, role and the
// policy version the role was registered with.
type Neighbor struct {
	Addr          string
	ASN           uint32
	Role          Role
	PolicyVersion int
}

// Route is one prefix announcement together with its origin path and the
// leak marker state.
type Route struct {
	Prefix     string
	ASPath     []uint32
	LeakMarked bool
	LeakSource uint32
	Generation int
}

// Verdict is the outcome of one inbound or outbound adjudication.
type Verdict struct {
	Prefix     string
	Accept     bool
	MarkLeak   bool
	Downgrade  bool
	Generation int
	Reason     string
}

// RouteLeakConfig carries the local autonomous system and every hard limit.
type RouteLeakConfig struct {
	LocalAS        uint32
	MaxNeighbors   int
	MaxRoutes      int
	MaxMarkings    int
	MaxEvaluations int
	MaxGenerations int
}

// RouteLeakStats reports registry size and adjudication counters.
type RouteLeakStats struct {
	Neighbors   int
	Routes      int
	Markings    int
	Evaluations int
	Accepted    int
	Rejected    int
	Generation  int
}

// RouteLeakOtc owns the neighbor registry and adjudicates leak-marked routes.
type RouteLeakOtc struct {
	cfg RouteLeakConfig
	mu  sync.Mutex
}

// NewRouteLeakOtc builds an empty adjudicator with the given limits.
func NewRouteLeakOtc(cfg RouteLeakConfig) *RouteLeakOtc {
	return &RouteLeakOtc{cfg: cfg}
}

// Config returns the limits the adjudicator was built with.
func (r *RouteLeakOtc) Config() RouteLeakConfig {
	return r.cfg
}

// RegisterNeighbor inserts one neighbor and advances the snapshot generation.
func (r *RouteLeakOtc) RegisterNeighbor(n Neighbor) error {
	return errNotImplemented
}

// RemoveNeighbor drops one neighbor and advances the snapshot generation.
func (r *RouteLeakOtc) RemoveNeighbor(addr string) error {
	return errNotImplemented
}

// Neighbor returns one registry entry.
func (r *RouteLeakOtc) Neighbor(addr string) (Neighbor, error) {
	return Neighbor{}, errNotImplemented
}

// Generation returns the current neighbor snapshot generation.
func (r *RouteLeakOtc) Generation() int {
	return 0
}

// Receive adjudicates a route learned from the given neighbor.
func (r *RouteLeakOtc) Receive(addr string, route Route) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

// Propagate adjudicates whether a route may be sent from one neighbor to
// another and whether a leak marker must be appended.
func (r *RouteLeakOtc) Propagate(fromAddr, toAddr string, route Route) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

// Commit adjudicates an inbound route and publishes it for its prefix; a
// prefix admits one published version per generation.
func (r *RouteLeakOtc) Commit(addr string, route Route) (Verdict, error) {
	return Verdict{}, errNotImplemented
}

// Lookup returns the published route for a prefix.
func (r *RouteLeakOtc) Lookup(prefix string) (Route, bool) {
	return Route{}, false
}

// Routes returns the published routes ordered by prefix.
func (r *RouteLeakOtc) Routes() []Route {
	return nil
}

// Reload re-evaluates every published route against the current registry and
// withdraws routes whose trust no longer holds.
func (r *RouteLeakOtc) Reload() (int, error) {
	return 0, errNotImplemented
}

// Stats reports registry size and adjudication counters.
func (r *RouteLeakOtc) Stats() RouteLeakStats {
	return RouteLeakStats{}
}

// Snapshot exports the registry, published routes and counters.
func (r *RouteLeakOtc) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole adjudicator state from a snapshot.
func (r *RouteLeakOtc) Restore(data []byte) error {
	return errNotImplemented
}
