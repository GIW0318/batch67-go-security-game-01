package task

import (
	"errors"
)

var errNotImplemented = errors.New("not implemented")

var (
	ErrInvalidConfig = errors.New("invalid flood gate config")
	ErrInvalidFrame  = errors.New("invalid frame")
	ErrInvalidMAC    = errors.New("invalid mac address")
	ErrInvalidPort   = errors.New("invalid port number")
	ErrMacConflict   = errors.New("mac address conflict")
	ErrBadSnapshot   = errors.New("bad snapshot payload")
)

const (
	KindDynamic       = "dynamic"
	KindStatic        = "static"
	KindAuthenticated = "authenticated"

	PortNormal    = "normal"
	PortFrozen    = "frozen"
	PortObserving = "observing"
)

// FloodConfig controls table capacity and per-port learning penalties.
type FloodConfig struct {
	PortCount              int
	UplinkPort             int
	MaxEntries             int
	MaxLearnPerPort        int
	TableHighWaterPermille int
	FreezeBaseMs           int64
	FreezeMaxMs            int64
	ObservingMs            int64
	MaxPenalties           int
	AuthenticatedPorts     []int
}

// TableEntry is one learned or bound forwarding entry.
type TableEntry struct {
	MAC          string
	Port         int
	Kind         string
	LastSeenTick int64
}

// PortStatus is a detached view of one port.
type PortStatus struct {
	Port           int
	State          string
	LearnedCount   int
	Penalties      int
	FrozenUntil    int64
	ObservingUntil int64
	Authenticated  bool
	Permanent      bool
	Alert          bool
}

// Frame is one ingress frame measured at a logical tick.
type Frame struct {
	SourceMAC   string
	DestMAC     string
	IngressPort int
	TickMs      int64
}

// FrameResult reports the learning action and forwarding decision.
type FrameResult struct {
	SourceMAC   string
	DestMAC     string
	IngressPort int
	Action      string
	OutputPorts []int
	State       string
	Protected   bool
	Reason      string
	TableSize   int
}

// FloodStats is a cumulative counter view plus live gauges.
type FloodStats struct {
	Frames           int
	Learned          int
	Refreshed        int
	Blocked          int
	Flooded          int
	Penalties        int
	PermanentFreezes int
	Evictions        int
	TableFull        int
	TableSize        int
	FrozenPorts      int
}

// MacLearningFloodGate learns source addresses per port, freezes ports that
// exceed their learning quota and restricts unknown-destination flooding.
type MacLearningFloodGate struct{}

// NewMacLearningFloodGate validates the configuration and builds the gate.
func NewMacLearningFloodGate(cfg FloodConfig) (*MacLearningFloodGate, error) {
	return nil, errNotImplemented
}

// AddStaticEntry binds a source address permanently to a port.
func (g *MacLearningFloodGate) AddStaticEntry(mac string, port int) error {
	return errNotImplemented
}

// AddAuthenticatedEntry binds an authenticated source address to a port.
func (g *MacLearningFloodGate) AddAuthenticatedEntry(mac string, port int) error {
	return errNotImplemented
}

// ProcessFrame records learning for a frame and returns its forwarding plan.
func (g *MacLearningFloodGate) ProcessFrame(frame Frame) (FrameResult, error) {
	return FrameResult{}, errNotImplemented
}

// PortState returns a detached status for one port.
func (g *MacLearningFloodGate) PortState(port int) (PortStatus, bool) {
	return PortStatus{}, false
}

// Lookup returns one table entry by canonical mac address.
func (g *MacLearningFloodGate) Lookup(mac string) (TableEntry, bool) {
	return TableEntry{}, false
}

// TableSize returns the current number of forwarding entries.
func (g *MacLearningFloodGate) TableSize() int {
	return 0
}

// EvaluatePorts advances frozen and observing ports for the given tick.
func (g *MacLearningFloodGate) EvaluatePorts(tickMs int64) []PortStatus {
	return nil
}

// Stats returns cumulative counters plus live table and port gauges.
func (g *MacLearningFloodGate) Stats() FloodStats {
	return FloodStats{}
}

// Snapshot serializes the table, port penalties and counters.
func (g *MacLearningFloodGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore reloads the table, penalties and counters from a snapshot.
func (g *MacLearningFloodGate) Restore(data []byte) error {
	return errNotImplemented
}
