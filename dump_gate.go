package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the dump gate.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrProcLimit       = errors.New("process capacity reached")
	ErrProcExists      = errors.New("process is already registered")
	ErrProcUnknown     = errors.New("process is not registered")
	ErrProcGone        = errors.New("process has exited")
	ErrDumpDenied      = errors.New("dump is not permitted")
	ErrStaleEpoch      = errors.New("credential epoch is stale")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Dump tiers reported by the gate.
const (
	DumpTierOpen       = "open"
	DumpTierRestricted = "restricted"
	DumpTierRootOnly   = "root-only"
	DumpTierDenied     = "denied"
)

// Sources that produced the current tier.
const (
	DumpSourceRegistered = "registered"
	DumpSourceFlag       = "flag"
	DumpSourceSuid       = "suid-rule"
)

// Verdict reasons reported for one dump decision.
const (
	DumpAllowed  = "allowed"
	DumpDenied   = "denied"
	DumpGone     = "process-gone"
	DumpRootOnly = "root-only"
)

// DumpConfig bounds one gate. MaxProcs is how many live processes it tracks
// and SuidDumpable the tier applied after a credential change: 0 denies
// dumps, 1 restricts them to the owner and 2 allows them only to root.
type DumpConfig struct {
	MaxProcs     int
	SuidDumpable int
}

// DumpVerdict is the outcome of one dump decision.
type DumpVerdict struct {
	PID     string
	Tier    string
	Source  string
	Epoch   uint64
	Allowed bool
	Reason  string
}

// ProcRecord is the visible state of one registered process.
type ProcRecord struct {
	PID      string
	UID      string
	Tier     string
	Source   string
	Epoch    uint64
	Exited   bool
	Checks   int64
	Requests int64
}

// CredChange is the outcome of one credential change.
type CredChange struct {
	PID      string
	OldUID   string
	NewUID   string
	OldEpoch uint64
	NewEpoch uint64
	Tier     string
	Source   string
}

// ReapReport is the outcome of one bounded reclamation pass.
type ReapReport struct {
	Examined   int
	Reclaimed  int
	BudgetLeft int
	Generation uint64
}

// DumpAudit is a consistency read of the gate.
type DumpAudit struct {
	Procs        int
	Exited       int
	Open         int
	Restricted   int
	Denied       int
	Inconsistent int
	Generation   uint64
}

// DumpStats counts the activity of one gate.
type DumpStats struct {
	Procs       int
	Exited      int
	Open        int
	Restricted  int
	Denied      int
	Registered  int64
	Execs       int64
	Checks      int64
	Requests    int64
	DeniedTotal int64
	Rejected    int64
	Reaps       int64
	Generation  uint64
}

// DumpGate arbitrates registered processes, credential epochs and dump
// decisions that registration, credential changes and reclamation share.
type DumpGate struct {
	cfg DumpConfig

	mu         sync.Mutex
	generation uint64
	stats      DumpStats
	procs      map[string]*gateProcess
	head       *gateProcess
	tail       *gateProcess
	reapCursor *gateProcess
	liveCount  int
}

// NewDumpGate builds an empty gate at generation 1.
func NewDumpGate(cfg DumpConfig) *DumpGate {
	return &DumpGate{
		cfg:        cfg,
		generation: 1,
		stats:      DumpStats{Generation: 1},
	}
}

// Config returns the bounds the gate was built with.
func (g *DumpGate) Config() DumpConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// Generation reports the current index generation.
func (g *DumpGate) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// Stats returns the counters of the gate.
func (g *DumpGate) Stats() DumpStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.statsLocked()
}
