package task

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
)

// Errors reported while validating a prefix pool, admitting an IA_PD lease
// request, moving a lease between links, admitting relay agent metadata and
// restoring a snapshot.
var (
	ErrBadConfig         = errors.New("dhcpv6 pd lease gate: invalid configuration")
	ErrBadPool           = errors.New("dhcpv6 pd lease gate: invalid prefix pool")
	ErrBadDUID           = errors.New("dhcpv6 pd lease gate: invalid duid")
	ErrBadLink           = errors.New("dhcpv6 pd lease gate: invalid link identifier")
	ErrBadLifetime       = errors.New("dhcpv6 pd lease gate: invalid lease lifetime")
	ErrBadClock          = errors.New("dhcpv6 pd lease gate: clock moved backwards")
	ErrClientBusy        = errors.New("dhcpv6 pd lease gate: client already holds a lease")
	ErrLeaseNotFound     = errors.New("dhcpv6 pd lease gate: lease not found")
	ErrLeaseMismatch     = errors.New("dhcpv6 pd lease gate: lease identity mismatch")
	ErrLinkMismatch      = errors.New("dhcpv6 pd lease gate: lease is bound to another link")
	ErrHintOutOfRange    = errors.New("dhcpv6 pd lease gate: prefix hint outside the delegated pool")
	ErrHintInUse         = errors.New("dhcpv6 pd lease gate: prefix hint already leased")
	ErrPrefixQuarantined = errors.New("dhcpv6 pd lease gate: prefix is quarantined after a conflict")
	ErrPoolExhausted     = errors.New("dhcpv6 pd lease gate: no free delegated prefix")
	ErrRebindRequired    = errors.New("dhcpv6 pd lease gate: renew window closed, rebind required")
	ErrRebindTooEarly    = errors.New("dhcpv6 pd lease gate: rebind window has not opened")
	ErrLeaseExpired      = errors.New("dhcpv6 pd lease gate: lease already expired")
	ErrBadSnapshot       = errors.New("dhcpv6 pd lease gate: snapshot rejected")
	ErrSnapshotVersion   = errors.New("dhcpv6 pd lease gate: unsupported snapshot version")
	ErrPrefixNotInPool   = errors.New("dhcpv6 pd lease gate: prefix is outside the configured pool")
	ErrPrefixLimit       = errors.New("dhcpv6 pd lease gate: delegated prefix limit reached")
	ErrRelayRequired     = errors.New("dhcpv6 pd lease gate: relay agent information required")
	ErrBadRelay          = errors.New("dhcpv6 pd lease gate: invalid relay agent information")
	ErrRelayMismatch     = errors.New("dhcpv6 pd lease gate: relay link does not match the client link")
	ErrRelayReplay       = errors.New("dhcpv6 pd lease gate: relay envelope replayed")
	ErrBadBlockSize      = errors.New("dhcpv6 pd lease gate: invalid prefix block size")
	ErrBlockUnavailable  = errors.New("dhcpv6 pd lease gate: no contiguous free prefix block")
)

// MaxDelegatedPrefixes is the hard upper bound on the number of prefixes a
// gate may delegate, independent of how large the configured aggregate is.
const MaxDelegatedPrefixes = 4096

// MaxRelayLinks is the largest number of trusted relay link identifiers a
// gate configuration may carry.
const MaxRelayLinks = 64

// MaxRelayHops is the largest relay hop count accepted in relay metadata.
const MaxRelayHops = 8

// MaxLeaseBlockSize is the largest contiguous child-prefix run a single
// lease may request. Block sizes must be powers of two.
const MaxLeaseBlockSize = 256

// SnapshotVersion is the only snapshot encoding version accepted by a gate.
const SnapshotVersion = 1

// MaxDUIDAddressLen is the largest link-layer or UUID payload a DUID may carry.
const MaxDUIDAddressLen = 16

// DUIDType is the DHCPv6 client identifier variant.
type DUIDType uint16

const (
	DUIDTypeLLT  DUIDType = 1
	DUIDTypeEN   DUIDType = 2
	DUIDTypeLL   DUIDType = 3
	DUIDTypeUUID DUIDType = 4
)

// Prefix is a canonical IPv6 prefix. Bits beyond Bits must be zero for a
// prefix supplied to ParsePrefix or Config. Runtime segment coordinates use
// the stable low-word offset shared by the test and allocation indexes.
type Prefix struct {
	Addr [16]byte
	Bits uint8
}

func canonicalPrefix(p Prefix) bool {
	bits := int(p.Bits)
	if bits <= 0 || bits > 128 {
		return false
	}
	for i, b := range p.Addr {
		networkBits := i * 8
		switch {
		case bits >= networkBits+8:
			continue
		case bits <= networkBits:
			if b != 0 {
				return false
			}
		default:
			used := bits - networkBits
			hostMask := byte(0xff << (8 - used))
			if b&^hostMask != 0 {
				return false
			}
		}
	}
	return true
}

// Valid reports whether the prefix length and canonical address shape are
// usable as a configuration or parsed prefix.
func (p Prefix) Valid() bool {
	return canonicalPrefix(p)
}

// String renders the prefix in canonical CIDR notation.
func (p Prefix) String() string {
	if p.Bits > 128 {
		return ""
	}
	addr := netip.AddrFrom16(p.Addr)
	prefix := netip.PrefixFrom(addr, int(p.Bits)).Masked()
	return prefix.String()
}

// ParsePrefix parses an IPv6 prefix in CIDR notation.
func ParsePrefix(s string) (Prefix, error) {
	parsed, err := netip.ParsePrefix(s)
	if err != nil {
		return Prefix{}, err
	}
	return Prefix{Addr: parsed.Addr().As16(), Bits: uint8(parsed.Bits())}, nil
}

// DUID is a DHCPv6 client identifier with a fixed-size address payload.
type DUID struct {
	Type         DUIDType
	HardwareType uint16
	Time         uint32
	Address      [MaxDUIDAddressLen]byte
	AddressLen   uint8
}

func validateDUID(d DUID) error {
	if d.AddressLen == 0 || int(d.AddressLen) > MaxDUIDAddressLen {
		return ErrBadDUID
	}
	switch d.Type {
	case DUIDTypeLLT, DUIDTypeLL:
		if d.HardwareType == 0 {
			return ErrBadDUID
		}
	case DUIDTypeEN:
		// Enterprise identifiers carry their enterprise number in Address;
		// the fixed payload length and trailing-zero check still apply.
	case DUIDTypeUUID:
		if d.AddressLen != MaxDUIDAddressLen {
			return ErrBadDUID
		}
	default:
		return ErrBadDUID
	}
	for i := int(d.AddressLen); i < MaxDUIDAddressLen; i++ {
		if d.Address[i] != 0 {
			return ErrBadDUID
		}
	}
	return nil
}

// Valid reports whether the identifier has a supported shape.
func (d DUID) Valid() bool {
	return validateDUID(d) == nil
}

// String renders the identifier in a stable diagnostic form.
func (d DUID) String() string {
	return fmt.Sprintf("DUID(type=%d hardware=%d len=%d address=%x)", d.Type, d.HardwareType, d.AddressLen, d.Address[:d.AddressLen])
}

// RelayAgent is the DHCPv6 relay chain metadata attached to an IA_PD message.
type RelayAgent struct {
	LinkID     string
	AgentID    string
	CircuitID  string
	EnvelopeID string
	HopCount   uint8
}

// ClientBinding ties one IA_PD lease to a DUID, an IAID and a link.
type ClientBinding struct {
	DUID DUID
	IAID uint32
	Link string
}

// LeaseState is the lifecycle position of one delegated-prefix lease.
type LeaseState uint8

const (
	LeaseUnknown LeaseState = iota
	LeaseBound
	LeaseRenewing
	LeaseRebinding
	LeaseReleased
	LeaseDeclined
	LeaseExpired
)

// Lease is one active IA_PD delegation.
type Lease struct {
	Binding    ClientBinding
	Prefix     Prefix
	Size       int
	Preferred  int64
	Valid      int64
	T1         int64
	T2         int64
	BoundAt    int64
	ExpiresAt  int64
	State      LeaseState
	Generation uint64
}

// Config bounds and shapes a prefix-delegation lease gate.
type Config struct {
	Pool             Prefix
	DelegatedBits    int
	MaxPrefixes      int
	Quarantine       int64
	DefaultPreferred int64
	DefaultValid     int64
	RelayLinks       []string
	RequireRelay     bool
}

// Stats is a point-in-time counter view of the gate.
type Stats struct {
	Active    int
	Allocated uint64
	Renewed   uint64
	Rebound   uint64
	Released  uint64
	Expired   uint64
	Declined  uint64
	Rejected  uint64
	Conflicts int
	Sequence  uint64
}

// LeaseOwner is the identity currently holding a prefix.
type LeaseOwner struct {
	Binding    ClientBinding
	Generation uint64
}

// ConflictRecord records one declined prefix range and its quarantine window.
type ConflictRecord struct {
	Prefix          Prefix
	Size            int
	Binding         ClientBinding
	Reason          string
	DeclinedAt      int64
	QuarantineUntil int64
}

// GateSnapshot is a validated, self-contained copy of the gate state.
type GateSnapshot struct {
	Version       int
	Pool          Prefix
	DelegatedBits int
	Leases        []Lease
	Conflicts     []ConflictRecord
	Stats         Stats
	Sequence      uint64
}

// LeaseRequest asks for one delegated prefix block.
type LeaseRequest struct {
	Binding   ClientBinding
	Hint      Prefix
	HasHint   bool
	Size      int
	Relay     RelayAgent
	HasRelay  bool
	Preferred int64
	Valid     int64
	Now       int64
}

// RenewRequest extends an existing lease on its current link.
type RenewRequest struct {
	Binding   ClientBinding
	Prefix    Prefix
	Relay     RelayAgent
	HasRelay  bool
	Preferred int64
	Valid     int64
	Now       int64
}

// RebindRequest keeps the same prefix but is allowed to move the lease to a
// different link at or after T2.
type RebindRequest struct {
	Binding   ClientBinding
	Prefix    Prefix
	Relay     RelayAgent
	HasRelay  bool
	Preferred int64
	Valid     int64
	Now       int64
}

// ReleaseRequest returns an active lease voluntarily.
type ReleaseRequest struct {
	Binding  ClientBinding
	Prefix   Prefix
	Relay    RelayAgent
	HasRelay bool
	Now      int64
}

// DeclineRequest reports a prefix conflict and starts a quarantine window.
type DeclineRequest struct {
	Binding  ClientBinding
	Prefix   Prefix
	Relay    RelayAgent
	HasRelay bool
	Now      int64
	Reason   string
}

type segmentKind uint8

const (
	segmentFree segmentKind = iota
	segmentLeased
	segmentQuarantined
)

// Dhcpv6PdLeaseGate owns the pool bitmap, global prefix indexes, link-bound
// leases, relay policy and quarantine set. All public operations serialize
// on mu so concurrent callers observe one linearized admission decision.
type Dhcpv6PdLeaseGate struct {
	mu              sync.Mutex
	cfg             Config
	total           int
	segments        []segmentKind
	owners          map[int]LeaseOwner
	leases          map[ClientBinding]Lease
	quarantines     map[int]ConflictRecord
	quarantineIndex map[int]int
	lastClient      map[ClientBinding]Lease
	lastPrefix      map[int]Lease
	rebindAfter     map[ClientBinding]int64
	envelopes       map[string]struct{}
	stats           Stats
	sequence        uint64
}

func validLink(link string) bool {
	return strings.TrimSpace(link) != ""
}

func isPowerOfTwo(value int) bool {
	return value > 0 && value&(value-1) == 0
}

func segmentIndex(p Prefix) int {
	return int(binary.BigEndian.Uint64(p.Addr[8:]))
}

func prefixInsidePool(p Prefix, pool Prefix) bool {
	addr := netip.AddrFrom16(p.Addr)
	poolAddr := netip.AddrFrom16(pool.Addr)
	poolPrefix := netip.PrefixFrom(poolAddr, int(pool.Bits)).Masked()
	return poolPrefix.Contains(addr)
}

func childPrefixFromPool(pool Prefix, childBits int, index int) Prefix {
	addr := pool.Addr
	value := binary.BigEndian.Uint64(addr[8:])
	binary.BigEndian.PutUint64(addr[8:], value+uint64(index))
	return Prefix{Addr: addr, Bits: uint8(childBits)}
}

func timerSet(boundAt, valid int64) (t1, t2, expires int64) {
	return boundAt + valid/2, boundAt + (valid*4)/5, boundAt + valid
}

func normalizeLifetimes(preferred, valid int64, cfg Config) (int64, int64, error) {
	if preferred == 0 && valid == 0 {
		return cfg.DefaultPreferred, cfg.DefaultValid, nil
	}
	if preferred < 0 || valid < 0 || preferred == 0 || valid == 0 || preferred > valid {
		return 0, 0, ErrBadLifetime
	}
	return preferred, valid, nil
}

func validateConfig(cfg *Config) error {
	if !cfg.Pool.Valid() {
		return ErrBadConfig
	}
	if cfg.DelegatedBits <= int(cfg.Pool.Bits) || cfg.DelegatedBits > 128 {
		return ErrBadConfig
	}
	capacity := 1 << (cfg.DelegatedBits - int(cfg.Pool.Bits))
	if cfg.MaxPrefixes < 0 || cfg.MaxPrefixes > MaxDelegatedPrefixes {
		return ErrBadConfig
	}
	effective := cfg.MaxPrefixes
	if effective == 0 {
		effective = capacity
	}
	if effective > MaxDelegatedPrefixes || effective > capacity {
		return ErrBadConfig
	}
	if cfg.Quarantine < 0 {
		return ErrBadConfig
	}
	if cfg.DefaultPreferred <= 0 || cfg.DefaultValid <= 0 || cfg.DefaultPreferred > cfg.DefaultValid {
		return ErrBadConfig
	}
	if len(cfg.RelayLinks) > MaxRelayLinks {
		return ErrBadConfig
	}
	seenLinks := make(map[string]struct{}, len(cfg.RelayLinks))
	for _, link := range cfg.RelayLinks {
		if !validLink(link) {
			return ErrBadConfig
		}
		if _, duplicate := seenLinks[link]; duplicate {
			return ErrBadConfig
		}
		seenLinks[link] = struct{}{}
	}
	if cfg.RequireRelay && len(cfg.RelayLinks) == 0 {
		return ErrBadConfig
	}
	cfg.RelayLinks = append([]string(nil), cfg.RelayLinks...)
	return nil
}

// NewDhcpv6PdLeaseGate validates cfg and returns a ready gate.
func NewDhcpv6PdLeaseGate(cfg Config) (*Dhcpv6PdLeaseGate, error) {
	if err := validateConfig(&cfg); err != nil {
		return nil, err
	}
	total := cfg.MaxPrefixes
	if total == 0 {
		total = 1 << (cfg.DelegatedBits - int(cfg.Pool.Bits))
	}
	return &Dhcpv6PdLeaseGate{
		cfg:             cfg,
		total:           total,
		segments:        make([]segmentKind, total),
		owners:          make(map[int]LeaseOwner),
		leases:          make(map[ClientBinding]Lease),
		quarantines:     make(map[int]ConflictRecord),
		quarantineIndex: make(map[int]int),
		lastClient:      make(map[ClientBinding]Lease),
		lastPrefix:      make(map[int]Lease),
		rebindAfter:     make(map[ClientBinding]int64),
		envelopes:       make(map[string]struct{}),
	}, nil
}

// Config returns an immutable copy of the configuration.
func (g *Dhcpv6PdLeaseGate) Config() Config {
	g.mu.Lock()
	defer g.mu.Unlock()
	cfg := g.cfg
	cfg.RelayLinks = append([]string(nil), g.cfg.RelayLinks...)
	return cfg
}

// ValidateDUID checks a client identifier independently of any lease request.
func (g *Dhcpv6PdLeaseGate) ValidateDUID(d DUID) error {
	return validateDUID(d)
}

func (g *Dhcpv6PdLeaseGate) bumpSequenceLocked() {
	g.sequence++
	g.stats.Sequence = g.sequence
}

func (g *Dhcpv6PdLeaseGate) refreshActiveLocked() {
	g.stats.Active = len(g.leases)
}

func (g *Dhcpv6PdLeaseGate) validateRelayLocked(hasRelay bool, relay RelayAgent, binding ClientBinding) error {
	if len(g.cfg.RelayLinks) == 0 {
		if hasRelay {
			return ErrBadRelay
		}
		return nil
	}
	if !hasRelay {
		if g.cfg.RequireRelay {
			return ErrRelayRequired
		}
		return nil
	}
	if strings.TrimSpace(relay.LinkID) == "" ||
		strings.TrimSpace(relay.AgentID) == "" ||
		strings.TrimSpace(relay.CircuitID) == "" ||
		strings.TrimSpace(relay.EnvelopeID) == "" ||
		relay.HopCount == 0 || relay.HopCount > MaxRelayHops {
		return ErrBadRelay
	}
	trusted := false
	for _, link := range g.cfg.RelayLinks {
		if link == relay.LinkID {
			trusted = true
			break
		}
	}
	if !trusted {
		return ErrBadRelay
	}
	if relay.LinkID != binding.Link {
		return ErrRelayMismatch
	}
	if _, replayed := g.envelopes[relay.EnvelopeID]; replayed {
		return ErrRelayReplay
	}
	return nil
}

func (g *Dhcpv6PdLeaseGate) consumeEnvelopeLocked(hasRelay bool, relay RelayAgent) {
	if hasRelay && relay.EnvelopeID != "" {
		g.envelopes[relay.EnvelopeID] = struct{}{}
	}
}

func (g *Dhcpv6PdLeaseGate) leaseAtPrefixLocked(p Prefix) (Lease, bool) {
	index := segmentIndex(p)
	owner, ok := g.owners[index]
	if !ok {
		return Lease{}, false
	}
	lease, ok := g.leases[owner.Binding]
	return lease, ok
}

func (g *Dhcpv6PdLeaseGate) clearRangeLocked(start, size int) {
	for i := 0; i < size; i++ {
		index := start + i
		g.segments[index] = segmentFree
		delete(g.owners, index)
	}
}

func (g *Dhcpv6PdLeaseGate) findFreeBlockLocked(size int) (int, bool) {
	for start := 0; start+size <= g.total; start++ {
		if size > 1 && start%size != 0 {
			continue
		}
		free := true
		for i := 0; i < size; i++ {
			if g.segments[start+i] != segmentFree {
				free = false
				break
			}
		}
		if free {
			return start, true
		}
	}
	return 0, false
}

func (g *Dhcpv6PdLeaseGate) admitHintLocked(req LeaseRequest, size int) (int, error) {
	hint := req.Hint
	if hint.Bits != uint8(g.cfg.DelegatedBits) {
		return 0, ErrHintOutOfRange
	}
	if !prefixInsidePool(hint, g.cfg.Pool) {
		return 0, ErrHintOutOfRange
	}
	start := segmentIndex(hint)
	if start < 0 || start+size > g.total {
		return 0, ErrHintOutOfRange
	}

	aligned := size == 1 || start%size == 0
	if !aligned && g.segments[start] == segmentLeased {
		// A malformed block hint pointing into an existing aligned lease is
		// an admission-shape error before occupancy classification.
		return 0, ErrHintOutOfRange
	}
	for i := 0; i < size; i++ {
		if g.segments[start+i] == segmentQuarantined {
			return 0, ErrPrefixQuarantined
		}
	}
	for i := 0; i < size; i++ {
		if g.segments[start+i] == segmentLeased {
			if i == 0 {
				return 0, ErrHintInUse
			}
			return 0, ErrBlockUnavailable
		}
	}
	if !aligned {
		return 0, ErrHintOutOfRange
	}
	return start, nil
}
