package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the security association domain.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrSALimit         = errors.New("security association capacity reached")
	ErrSAExists        = errors.New("security association already exists")
	ErrSAUnknown       = errors.New("security association is not known")
	ErrSARetired       = errors.New("security association has been retired")
	ErrSALifetime      = errors.New("security association lifetime exhausted")
	ErrEpochMismatch   = errors.New("epoch does not match the association")
	ErrReplay          = errors.New("sequence was already accepted")
	ErrSeqOutOfWindow  = errors.New("sequence is outside the receive window")
	ErrPolicyMismatch  = errors.New("policy does not match the association")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Association states kept by the domain.
const (
	SAStateLive    = "live"
	SAStateRetired = "retired"
)

// Verdict reasons reported for one inbound packet.
const (
	PacketAccepted = "accepted"
	PacketReplay   = "replay"
	PacketOutside  = "outside-window"
	PacketRetired  = "retired-sa"
	PacketEpoch    = "epoch-mismatch"
	PacketPolicy   = "policy-mismatch"
	PacketLifetime = "lifetime-exhausted"
)

// IPsecConfig bounds one domain. MaxSAs is how many associations it holds,
// WindowSize how many sequence values the receive window covers and
// LifetimeRounds how many accepted packets one association serves before it
// must be swept.
type IPsecConfig struct {
	MaxSAs         int
	WindowSize     int
	LifetimeRounds int
}

// SecurityPolicy is one selector binding held for an association.
type SecurityPolicy struct {
	SPI      string
	Selector string
	Action   string
}

// SecurityAssociation is the visible state of one association.
type SecurityAssociation struct {
	SPI      string
	Proto    string
	Epoch    uint64
	SeqBase  uint64
	State    string
	Lifetime int
}

// PacketQuery is one inbound packet to judge.
type PacketQuery struct {
	SPI   string
	Seq   uint64
	Epoch uint64
}

// PacketVerdict is the outcome of one inbound packet.
type PacketVerdict struct {
	SPI      string
	Seq      uint64
	Epoch    uint64
	Accepted bool
	Reason   string
}

// RekeyReport is the outcome of one rekey.
type RekeyReport struct {
	PreviousSPI   string
	CurrentSPI    string
	PreviousEpoch uint64
	CurrentEpoch  uint64
	SeqBase       uint64
	Retired       bool
	Generation    uint64
}

// ReplayWindow is the visible state of one receive window.
type ReplayWindow struct {
	SPI     string
	Epoch   uint64
	Base    uint64
	Highest uint64
	Seen    int
}

// SweepReport is the outcome of one bounded lifetime sweep.
type SweepReport struct {
	Examined   int
	Retired    int
	BudgetLeft int
	Generation uint64
}

// SADomainStats counts the activity of one domain.
type SADomainStats struct {
	SAs         int
	Live        int
	Retired     int
	Accepted    int64
	Replay      int64
	Stale       int64
	RetiredDrop int64
	PolicyDrop  int64
	Unknown     int64
	Rejected    int64
	Rekeys      int64
	Sweeps      int64
	Generation  uint64
}

// SADomainAudit is a consistency read of the domain.
type SADomainAudit struct {
	SAs          int
	Policies     int
	Inconsistent int
	Dirty        bool
	Generation   uint64
}

// IPsecDomain arbitrates associations, policies and receive windows that
// accept, rekey and sweep share.
type IPsecDomain struct {
	cfg IPsecConfig

	mu         sync.Mutex
	generation uint64
	stats      SADomainStats
}

// NewIPsecDomain builds an empty domain at generation 1.
func NewIPsecDomain(cfg IPsecConfig) *IPsecDomain {
	return &IPsecDomain{
		cfg:        cfg,
		generation: 1,
		stats:      SADomainStats{Generation: 1},
	}
}

// Config returns the bounds the domain was built with.
func (d *IPsecDomain) Config() IPsecConfig {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg
}

// Generation reports the current index generation.
func (d *IPsecDomain) Generation() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.generation
}

// Stats returns the counters of the domain.
func (d *IPsecDomain) Stats() SADomainStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stats
}

// SACount reports how many associations, live or retired, the domain holds.
func (d *IPsecDomain) SACount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return 0
}

// LiveCount reports how many live associations the domain holds.
func (d *IPsecDomain) LiveCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return 0
}

// SA reports one association, including retired ones that were not purged yet.
func (d *IPsecDomain) SA(spi string) (SecurityAssociation, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return SecurityAssociation{}, false
}

// SAs reports every association in ascending SPI order.
func (d *IPsecDomain) SAs() []SecurityAssociation {
	d.mu.Lock()
	defer d.mu.Unlock()
	return nil
}

// Window reports the receive window of one association.
func (d *IPsecDomain) Window(spi string) (ReplayWindow, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return ReplayWindow{}, false
}

// AddSA installs one live association at epoch 1, starting its sequence space
// at the given base. The base must be positive, the identifier must not be
// empty, the protocol must be esp or ah and the capacity must not be exceeded.
func (d *IPsecDomain) AddSA(spi, proto string, seqBase uint64) (SecurityAssociation, error) {
	return SecurityAssociation{}, errNotImplemented
}

// Rekey replaces one live association with a fresh one under a new SPI. The
// caller supplies the epoch it observed; a mismatch is rejected. The old SPI is
// retired and must no longer accept packets. Rekeying advances the generation.
func (d *IPsecDomain) Rekey(oldSPI, newSPI string, epoch, seqBase uint64) (RekeyReport, error) {
	return RekeyReport{}, errNotImplemented
}

// Retire moves one live association to the retired state. The caller supplies
// the epoch it observed.
func (d *IPsecDomain) Retire(spi string, epoch uint64) error {
	return errNotImplemented
}

// Accept judges one inbound packet. The association must be live, the epoch
// must match it, the sequence must start at the association base, lie inside
// the receive window and not have been seen before.
func (d *IPsecDomain) Accept(spi string, seq, epoch uint64) (PacketVerdict, error) {
	return PacketVerdict{}, errNotImplemented
}

// AcceptBatch judges every packet in order and stops at the first rejected
// packet.
func (d *IPsecDomain) AcceptBatch(queries []PacketQuery) ([]PacketVerdict, error) {
	return nil, errNotImplemented
}

// BindPolicy binds one selector to one live association. The selector must not
// be empty, the action must be allow or deny and the association must not
// already carry a different selector.
func (d *IPsecDomain) BindPolicy(spi, selector, action string) error {
	return errNotImplemented
}

// Policy reports the selector binding of one association.
func (d *IPsecDomain) Policy(spi string) (SecurityPolicy, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return SecurityPolicy{}, false
}

// Policies reports every selector binding in ascending association order.
func (d *IPsecDomain) Policies() []SecurityPolicy {
	d.mu.Lock()
	defer d.mu.Unlock()
	return nil
}

// CheckPolicy reports whether one selector is the binding of one association.
// A selector that differs from the binding is rejected.
func (d *IPsecDomain) CheckPolicy(spi, selector string) (bool, error) {
	return false, errNotImplemented
}

// Sweep retires at most MaxSAs associations whose lifetime is exhausted and
// reports how many were examined and how much of the budget was left.
func (d *IPsecDomain) Sweep() (SweepReport, error) {
	return SweepReport{}, errNotImplemented
}

// Purge removes one retired association, its window and its policy binding. A
// live association cannot be purged.
func (d *IPsecDomain) Purge(spi string) (bool, error) {
	return false, errNotImplemented
}

// MissingPolicies reports how many live associations carry no policy binding.
func (d *IPsecDomain) MissingPolicies() int {
	return 0
}

// Configure replaces the bounds. Every bound must be positive and the
// configuration must be able to hold the associations already present. A
// successful configuration advances the generation.
func (d *IPsecDomain) Configure(cfg IPsecConfig) error {
	return errNotImplemented
}

// Snapshot exports the domain as opaque bytes.
func (d *IPsecDomain) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole domain state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (d *IPsecDomain) Restore(data []byte) error {
	return errNotImplemented
}

// ResidentBytes reports the resident size of the association table.
func (d *IPsecDomain) ResidentBytes() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return 0
}

// Audit reports whether the association table, the policy bindings and the
// receive windows agree.
func (d *IPsecDomain) Audit() (SADomainAudit, error) {
	return SADomainAudit{}, errNotImplemented
}
