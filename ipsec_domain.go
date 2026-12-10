package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"sort"
	"sync"
)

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
	PacketAccepted  = "accepted"
	PacketReplay    = "replay"
	PacketOutside   = "outside-window"
	PacketRetired   = "retired-sa"
	PacketEpoch     = "epoch-mismatch"
	PacketPolicy    = "policy-mismatch"
	PacketLifetime  = "lifetime-exhausted"
	PacketUnknownSA = "unknown-sa"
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

// replayState is the anti-replay window of one association generation.
//
// Bit position p represents the sequence (highest - p). The bitmap always
// covers the most recent width sequence values: when the high-water mark
// advances by jump the bitset is shifted toward higher positions and bits
// leaving the window are discarded. All operations are O(ceil(width/64)) at
// most and the hot path with the default width is a single word.
type replayState struct {
	base    uint64
	highest uint64
	width   int
	words   []uint64
	seen    int
}

func newReplayState(base uint64, width int) *replayState {
	if width <= 0 {
		width = 1
	}
	return &replayState{
		base:    base,
		highest: base,
		width:   width,
		words:   make([]uint64, (width+63)/64),
	}
}

func (w *replayState) bitAt(pos int) bool {
	return w.words[pos>>6]&(uint64(1)<<uint(pos&63)) != 0
}

func (w *replayState) setBit(pos int) {
	w.words[pos>>6] |= uint64(1) << uint(pos&63)
}

func (w *replayState) recount() {
	seen := 0
	for _, word := range w.words {
		seen += bits.OnesCount64(word)
	}
	w.seen = seen
}

// shiftLeft moves every tracked bit up by shift positions (toward the new
// high-water mark) and truncates the bitmap to width bits.
func (w *replayState) shiftLeft(shift uint64) {
	if shift == 0 {
		return
	}
	if shift >= uint64(w.width) {
		for i := range w.words {
			w.words[i] = 0
		}
		return
	}
	wordShift := int(shift >> 6)
	bitShift := int(shift & 63)
	wordCount := len(w.words)
	if bitShift == 0 {
		for i := wordCount - 1; i >= 0; i-- {
			src := i - wordShift
			if src >= 0 {
				w.words[i] = w.words[src]
			} else {
				w.words[i] = 0
			}
		}
	} else {
		// Descending destinations keep every source word unmodified until it
		// is consumed. The overflow of a left word shift is discarded by the
		// uint64 representation, exactly as a shift past the word boundary.
		for i := wordCount - 1; i >= 0; i-- {
			var moved uint64
			if src := i - wordShift; src >= 0 {
				moved |= w.words[src] << uint(bitShift)
			}
			if src := i - wordShift - 1; src >= 0 {
				moved |= w.words[src] >> uint(64-bitShift)
			}
			w.words[i] = moved
		}
	}
	if remainder := w.width & 63; remainder != 0 {
		w.words[wordCount-1] &^= uint64(^uint64(0)) << uint(remainder)
	}
}

// judge applies the replay rules. On acceptance it marks the sequence and
// returns nil; on rejection it returns the sentinel error without mutating
// the window.
func (w *replayState) judge(seq uint64) error {
	if seq < w.base {
		return ErrSeqOutOfWindow
	}
	if seq > w.highest {
		w.shiftLeft(seq - w.highest)
		w.highest = seq
		w.setBit(0)
		w.recount()
		return nil
	}
	distance := w.highest - seq
	if distance >= uint64(w.width) {
		return ErrSeqOutOfWindow
	}
	pos := int(distance)
	if w.bitAt(pos) {
		return ErrReplay
	}
	w.setBit(pos)
	w.recount()
	return nil
}

// saEntry bundles the visible association with its window and optional policy
// binding so every lookup is a single map hit.
type saEntry struct {
	view   SecurityAssociation
	window *replayState
	policy *SecurityPolicy
	index  int
}

// IPsecDomain arbitrates associations, policies and receive windows that
// accept, rekey and sweep share.
type IPsecDomain struct {
	cfg         IPsecConfig
	mu          sync.Mutex
	generation  uint64
	stats       SADomainStats
	sas         map[string]*saEntry
	list        []*saEntry
	sweepCursor int
}

// NewIPsecDomain builds an empty domain at generation 1.
func NewIPsecDomain(cfg IPsecConfig) *IPsecDomain {
	return &IPsecDomain{
		cfg:        cfg,
		generation: 1,
		stats:      SADomainStats{Generation: 1},
		sas:        make(map[string]*saEntry),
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

func (d *IPsecDomain) bumpGenerationLocked() {
	d.generation++
	d.stats.Generation = d.generation
}

// SACount reports how many associations, live or retired, the domain holds.
func (d *IPsecDomain) SACount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.list)
}

// LiveCount reports how many live associations the domain holds.
func (d *IPsecDomain) LiveCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stats.Live
}

// SA reports one association, including retired ones that were not purged yet.
func (d *IPsecDomain) SA(spi string) (SecurityAssociation, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.sas[spi]
	if !ok {
		return SecurityAssociation{}, false
	}
	return entry.view, true
}

// SAs reports every association in ascending SPI order.
func (d *IPsecDomain) SAs() []SecurityAssociation {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]SecurityAssociation, 0, len(d.list))
	for _, entry := range d.list {
		out = append(out, entry.view)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SPI < out[j].SPI })
	return out
}

// Window reports the receive window of one association.
func (d *IPsecDomain) Window(spi string) (ReplayWindow, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.sas[spi]
	if !ok || entry.window == nil {
		return ReplayWindow{}, false
	}
	return ReplayWindow{
		SPI:     spi,
		Epoch:   entry.view.Epoch,
		Base:    entry.window.base,
		Highest: entry.window.highest,
		Seen:    entry.window.seen,
	}, true
}

// AddSA installs one live association at epoch 1, starting its sequence space
// at the given base. The base must be positive, the identifier must not be
// empty, the protocol must be esp or ah and the capacity must not be exceeded.
func (d *IPsecDomain) AddSA(spi, proto string, seqBase uint64) (SecurityAssociation, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if spi == "" || proto == "" || (proto != "esp" && proto != "ah") || seqBase == 0 {
		return SecurityAssociation{}, ErrInvalidArgument
	}
	if _, exists := d.sas[spi]; exists {
		return SecurityAssociation{}, ErrSAExists
	}
	if len(d.list) >= d.cfg.MaxSAs {
		return SecurityAssociation{}, ErrSALimit
	}
	entry := &saEntry{
		view: SecurityAssociation{
			SPI:      spi,
			Proto:    proto,
			Epoch:    1,
			SeqBase:  seqBase,
			State:    SAStateLive,
			Lifetime: 0,
		},
		window: newReplayState(seqBase, d.cfg.WindowSize),
		index:  len(d.list),
	}
	d.sas[spi] = entry
	d.list = append(d.list, entry)
	d.stats.SAs++
	d.stats.Live++
	return entry.view, nil
}

// Rekey replaces one live association with a fresh one under a new SPI. The
// caller supplies the epoch it observed; a mismatch is rejected. The old SPI
// is retired and must no longer accept packets. Rekeying advances the
// generation and gives the new association an independent sequence window
// anchored at seqBase.
func (d *IPsecDomain) Rekey(oldSPI, newSPI string, epoch, seqBase uint64) (RekeyReport, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if oldSPI == "" || newSPI == "" || seqBase == 0 {
		return RekeyReport{}, ErrInvalidArgument
	}
	old, ok := d.sas[oldSPI]
	if !ok {
		return RekeyReport{}, ErrSAUnknown
	}
	if old.view.State == SAStateRetired {
		return RekeyReport{}, ErrSARetired
	}
	if epoch != old.view.Epoch {
		return RekeyReport{}, ErrEpochMismatch
	}
	if _, exists := d.sas[newSPI]; exists {
		return RekeyReport{}, ErrSAExists
	}
	if len(d.list) >= d.cfg.MaxSAs {
		return RekeyReport{}, ErrSALimit
	}

	previousEpoch := old.view.Epoch
	old.view.State = SAStateRetired
	d.stats.Live--
	d.stats.Retired++

	currentEpoch := previousEpoch + 1
	fresh := &saEntry{
		view: SecurityAssociation{
			SPI:      newSPI,
			Proto:    old.view.Proto,
			Epoch:    currentEpoch,
			SeqBase:  seqBase,
			State:    SAStateLive,
			Lifetime: 0,
		},
		window: newReplayState(seqBase, d.cfg.WindowSize),
		index:  len(d.list),
	}
	d.sas[newSPI] = fresh
	d.list = append(d.list, fresh)
	d.stats.SAs++
	d.stats.Live++

	d.stats.Rekeys++
	d.bumpGenerationLocked()

	return RekeyReport{
		PreviousSPI:   oldSPI,
		CurrentSPI:    newSPI,
		PreviousEpoch: previousEpoch,
		CurrentEpoch:  currentEpoch,
		SeqBase:       seqBase,
		Retired:       true,
		Generation:    d.generation,
	}, nil
}

// Retire moves one live association to the retired state. The caller supplies
// the epoch it observed.
func (d *IPsecDomain) Retire(spi string, epoch uint64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if spi == "" {
		return ErrInvalidArgument
	}
	entry, ok := d.sas[spi]
	if !ok {
		return ErrSAUnknown
	}
	if entry.view.State == SAStateRetired {
		return ErrSARetired
	}
	if epoch != entry.view.Epoch {
		return ErrEpochMismatch
	}
	entry.view.State = SAStateRetired
	d.stats.Live--
	d.stats.Retired++
	d.bumpGenerationLocked()
	return nil
}

// acceptLocked adjudicates one packet. The caller holds d.mu. Every rejection
// increments the matching accounting counters but never mutates the table or
// the replay window.
func (d *IPsecDomain) acceptLocked(spi string, seq, epoch uint64) (PacketVerdict, error) {
	verdict := PacketVerdict{SPI: spi, Seq: seq, Epoch: epoch}

	entry, ok := d.sas[spi]
	if !ok {
		d.stats.Unknown++
		d.stats.Rejected++
		verdict.Reason = PacketUnknownSA
		return verdict, ErrSAUnknown
	}

	// A retired association drops every packet regardless of the carried
	// epoch: the old generation is closed and all of its traffic is accounted
	// as a retirement discard.
	if entry.view.State == SAStateRetired {
		d.stats.RetiredDrop++
		d.stats.Rejected++
		verdict.Reason = PacketRetired
		return verdict, ErrSARetired
	}

	if epoch != entry.view.Epoch {
		d.stats.Stale++
		d.stats.Rejected++
		verdict.Reason = PacketEpoch
		return verdict, ErrEpochMismatch
	}

	if entry.view.Lifetime >= d.cfg.LifetimeRounds {
		d.stats.Rejected++
		verdict.Reason = PacketLifetime
		return verdict, ErrSALifetime
	}

	if err := entry.window.judge(seq); err != nil {
		d.stats.Rejected++
		switch {
		case errors.Is(err, ErrReplay):
			d.stats.Replay++
			verdict.Reason = PacketReplay
		case errors.Is(err, ErrSeqOutOfWindow):
			verdict.Reason = PacketOutside
		}
		return verdict, err
	}

	entry.view.Lifetime++
	d.stats.Accepted++
	verdict.Accepted = true
	verdict.Reason = PacketAccepted
	return verdict, nil
}

// Accept judges one inbound packet. The association must be live, the epoch
// must match it, the sequence must start at the association base, lie inside
// the receive window and not have been seen before.
func (d *IPsecDomain) Accept(spi string, seq, epoch uint64) (PacketVerdict, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.acceptLocked(spi, seq, epoch)
}

// AcceptBatch judges every packet in order and stops at the first rejected
// packet, returning the verdicts of the accepted prefix.
func (d *IPsecDomain) AcceptBatch(queries []PacketQuery) ([]PacketVerdict, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	verdicts := make([]PacketVerdict, 0, len(queries))
	for _, query := range queries {
		verdict, err := d.acceptLocked(query.SPI, query.Seq, query.Epoch)
		if err != nil {
			return verdicts, err
		}
		verdicts = append(verdicts, verdict)
	}
	return verdicts, nil
}

// BindPolicy binds one selector to one live association. The selector must not
// be empty, the action must be allow or deny and the association must not
// already carry a different selector.
func (d *IPsecDomain) BindPolicy(spi, selector, action string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if selector == "" || (action != "allow" && action != "deny") {
		return ErrInvalidArgument
	}
	entry, ok := d.sas[spi]
	if !ok {
		return ErrSAUnknown
	}
	if entry.view.State == SAStateRetired {
		return ErrSARetired
	}
	if entry.policy != nil {
		if entry.policy.Selector != selector {
			return ErrPolicyMismatch
		}
		entry.policy.Action = action
		return nil
	}
	entry.policy = &SecurityPolicy{SPI: spi, Selector: selector, Action: action}
	return nil
}

// Policy reports the selector binding of one association.
func (d *IPsecDomain) Policy(spi string) (SecurityPolicy, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.sas[spi]
	if !ok || entry.policy == nil {
		return SecurityPolicy{}, false
	}
	return *entry.policy, true
}

// Policies reports every selector binding in ascending association order.
func (d *IPsecDomain) Policies() []SecurityPolicy {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]SecurityPolicy, 0, len(d.list))
	for _, entry := range d.list {
		if entry.policy != nil {
			out = append(out, *entry.policy)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SPI < out[j].SPI })
	return out
}

// CheckPolicy reports whether one selector is the binding of one association.
// A selector that differs from the binding is rejected and counted as a
// policy drop.
func (d *IPsecDomain) CheckPolicy(spi, selector string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.sas[spi]
	if !ok {
		d.stats.Unknown++
		d.stats.Rejected++
		return false, ErrSAUnknown
	}
	if entry.view.State == SAStateRetired {
		d.stats.RetiredDrop++
		d.stats.Rejected++
		return false, ErrSARetired
	}
	if entry.policy == nil || entry.policy.Selector != selector {
		d.stats.PolicyDrop++
		d.stats.Rejected++
		return false, ErrPolicyMismatch
	}
	return true, nil
}

// Sweep retires at most MaxSAs associations whose lifetime is exhausted and
// reports how many were examined and how much of the budget was left. A
// rotating cursor makes every bounded pass cover a fresh slice of the table;
// the cost of one pass is bounded by the configured budget, never by the
// total number of associations beyond that budget.
func (d *IPsecDomain) Sweep() (SweepReport, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	budget := d.cfg.MaxSAs
	if budget <= 0 {
		return SweepReport{}, ErrInvalidArgument
	}
	total := len(d.list)
	examined := 0
	retired := 0

	examine := func(entry *saEntry) {
		examined++
		if entry.view.State == SAStateLive && entry.view.Lifetime >= d.cfg.LifetimeRounds {
			entry.view.State = SAStateRetired
			d.stats.Live--
			d.stats.Retired++
			retired++
		}
	}

	if total > 0 {
		start := d.sweepCursor % total
		limit := budget
		if limit > total {
			limit = total
		}
		if start == 0 && limit == total {
			// Fast path: one contiguous pass over the whole table. The loop
			// body is O(1) per association with no map lookup.
			for _, entry := range d.list {
				examine(entry)
			}
			d.sweepCursor = 0
		} else {
			for offset := 0; offset < limit; offset++ {
				index := (start + offset) % total
				examine(d.list[index])
			}
			d.sweepCursor = (start + limit) % total
		}
	}

	d.stats.Sweeps++
	if retired > 0 {
		d.bumpGenerationLocked()
	}
	return SweepReport{
		Examined:   examined,
		Retired:    retired,
		BudgetLeft: budget - examined,
		Generation: d.generation,
	}, nil
}

// Purge removes one retired association, its window and its policy binding.
// A live association cannot be purged.
func (d *IPsecDomain) Purge(spi string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if spi == "" {
		return false, ErrInvalidArgument
	}
	entry, ok := d.sas[spi]
	if !ok {
		return false, ErrSAUnknown
	}
	if entry.view.State != SAStateRetired {
		return false, ErrInvalidArgument
	}
	delete(d.sas, spi)
	index := entry.index
	if index < 0 || index >= len(d.list) || d.list[index] != entry {
		// Defensive fallback for any index drift.
		for fallback, candidate := range d.list {
			if candidate == entry {
				index = fallback
				break
			}
		}
	}
	last := len(d.list) - 1
	if index != last {
		moved := d.list[last]
		d.list[index] = moved
		moved.index = index
	}
	d.list[last] = nil
	d.list = d.list[:last]
	d.stats.SAs--
	d.stats.Retired--
	return true, nil
}

// MissingPolicies reports how many policy bindings are dangling (their
// association is absent). Bindings are optional, so a live association
// without a selector is not a missing binding.
func (d *IPsecDomain) MissingPolicies() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	missing := 0
	for _, entry := range d.list {
		if entry.policy != nil {
			if entry.policy.SPI != entry.view.SPI {
				missing++
			}
		}
	}
	return missing
}

// Configure replaces the bounds. Every bound must be positive and the
// configuration must be able to hold the associations already present. A
// successful configuration advances the generation.
func (d *IPsecDomain) Configure(cfg IPsecConfig) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if cfg.MaxSAs <= 0 || cfg.WindowSize <= 0 || cfg.LifetimeRounds <= 0 {
		return ErrInvalidArgument
	}
	if len(d.list) > cfg.MaxSAs {
		return ErrInvalidArgument
	}
	d.cfg = cfg
	d.bumpGenerationLocked()
	return nil
}

// Snapshot exports the domain as opaque bytes.
func (d *IPsecDomain) Snapshot() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	payload := snapPayload{
		Magic:      snapshotMagic,
		Version:    snapshotVersion,
		Config:     d.cfg,
		Generation: d.generation,
		Cursor:     d.sweepCursor,
		Counters: snapCounters{
			Accepted:    d.stats.Accepted,
			Replay:      d.stats.Replay,
			Stale:       d.stats.Stale,
			RetiredDrop: d.stats.RetiredDrop,
			PolicyDrop:  d.stats.PolicyDrop,
			Unknown:     d.stats.Unknown,
			Rejected:    d.stats.Rejected,
			Rekeys:      d.stats.Rekeys,
			Sweeps:      d.stats.Sweeps,
		},
		Entries: make([]snapEntry, 0, len(d.list)),
	}
	for _, entry := range d.list {
		record := snapEntry{
			SPI:      entry.view.SPI,
			Proto:    entry.view.Proto,
			Epoch:    entry.view.Epoch,
			SeqBase:  entry.view.SeqBase,
			State:    entry.view.State,
			Lifetime: entry.view.Lifetime,
			WinBase:  entry.window.base,
			Highest:  entry.window.highest,
			Width:    entry.window.width,
			Bits:     append([]uint64(nil), entry.window.words...),
		}
		if entry.policy != nil {
			record.Policy = &snapPolicy{
				SPI:      entry.policy.SPI,
				Selector: entry.policy.Selector,
				Action:   entry.policy.Action,
			}
		}
		payload.Entries = append(payload.Entries, record)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore replaces the whole domain state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (d *IPsecDomain) Restore(data []byte) error {
	var payload snapPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshot(&payload); err != nil {
		return err
	}

	sas := make(map[string]*saEntry, len(payload.Entries))
	list := make([]*saEntry, 0, len(payload.Entries))
	for index := range payload.Entries {
		record := &payload.Entries[index]
		window := &replayState{
			base:    record.WinBase,
			highest: record.Highest,
			width:   record.Width,
			words:   append([]uint64(nil), record.Bits...),
		}
		window.recount()
		entry := &saEntry{
			view: SecurityAssociation{
				SPI:      record.SPI,
				Proto:    record.Proto,
				Epoch:    record.Epoch,
				SeqBase:  record.SeqBase,
				State:    record.State,
				Lifetime: record.Lifetime,
			},
			window: window,
		}
		if record.Policy != nil {
			entry.policy = &SecurityPolicy{
				SPI:      record.Policy.SPI,
				Selector: record.Policy.Selector,
				Action:   record.Policy.Action,
			}
		}
		entry.index = len(list)
		sas[record.SPI] = entry
		list = append(list, entry)
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.cfg = payload.Config
	d.generation = payload.Generation
	d.sweepCursor = payload.Cursor
	d.sas = sas
	d.list = list
	d.stats = SADomainStats{
		Generation:  payload.Generation,
		Accepted:    payload.Counters.Accepted,
		Replay:      payload.Counters.Replay,
		Stale:       payload.Counters.Stale,
		RetiredDrop: payload.Counters.RetiredDrop,
		PolicyDrop:  payload.Counters.PolicyDrop,
		Unknown:     payload.Counters.Unknown,
		Rejected:    payload.Counters.Rejected,
		Rekeys:      payload.Counters.Rekeys,
		Sweeps:      payload.Counters.Sweeps,
		SAs:         len(list),
	}
	for _, entry := range list {
		if entry.view.State == SAStateLive {
			d.stats.Live++
		} else {
			d.stats.Retired++
		}
	}
	return nil
}

// ResidentBytes reports a conservative resident footprint of the association
// table, including windows and policy bindings. It is an upper-bound style
// accounting used by scale acceptance.
func (d *IPsecDomain) ResidentBytes() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	total := 0
	for _, entry := range d.list {
		// Fixed per-association cost: the entry/view/window/policy structs,
		// the map bucket amortization and the ordered-list slot.
		total += 256
		total += len(entry.view.SPI) + len(entry.view.Proto) + len(entry.view.State)
		total += len(entry.window.words) * 8
		if entry.policy != nil {
			total += 64 + len(entry.policy.SPI) + len(entry.policy.Selector) + len(entry.policy.Action)
		}
	}
	return total
}

// Audit reports whether the association table, the policy bindings and the
// receive windows agree.
func (d *IPsecDomain) Audit() (SADomainAudit, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	inconsistent := 0
	policyCount := 0
	for _, entry := range d.list {
		if entry == nil || entry.window == nil {
			inconsistent++
			continue
		}
		if entry.view.SPI == "" || entry.window.base != entry.view.SeqBase {
			inconsistent++
		}
		if _, known := d.sas[entry.view.SPI]; !known {
			inconsistent++
		}
		if entry.policy != nil {
			policyCount++
			policy := entry.policy
			if policy.SPI != entry.view.SPI || policy.Selector == "" ||
				(policy.Action != "allow" && policy.Action != "deny") {
				inconsistent++
			}
		}
	}
	if len(d.sas) != len(d.list) {
		inconsistent++
	}
	return SADomainAudit{
		SAs:          len(d.sas),
		Policies:     policyCount,
		Inconsistent: inconsistent,
		Dirty:        inconsistent != 0,
		Generation:   d.generation,
	}, nil
}

const snapshotMagic = "gsb-batch67-ipsec-sa-rekey"
const snapshotVersion = 1

type snapCounters struct {
	Accepted    int64 `json:"accepted"`
	Replay      int64 `json:"replay"`
	Stale       int64 `json:"stale"`
	RetiredDrop int64 `json:"retired_drop"`
	PolicyDrop  int64 `json:"policy_drop"`
	Unknown     int64 `json:"unknown"`
	Rejected    int64 `json:"rejected"`
	Rekeys      int64 `json:"rekeys"`
	Sweeps      int64 `json:"sweeps"`
}

type snapPolicy struct {
	SPI      string `json:"spi"`
	Selector string `json:"selector"`
	Action   string `json:"action"`
}

type snapEntry struct {
	SPI      string      `json:"spi"`
	Proto    string      `json:"proto"`
	Epoch    uint64      `json:"epoch"`
	SeqBase  uint64      `json:"seq_base"`
	State    string      `json:"state"`
	Lifetime int         `json:"lifetime"`
	WinBase  uint64      `json:"win_base"`
	Highest  uint64      `json:"highest"`
	Width    int         `json:"width"`
	Bits     []uint64    `json:"bits"`
	Policy   *snapPolicy `json:"policy,omitempty"`
}

type snapPayload struct {
	Magic      string       `json:"magic"`
	Version    int          `json:"version"`
	Config     IPsecConfig  `json:"config"`
	Generation uint64       `json:"generation"`
	Cursor     int          `json:"cursor"`
	Counters   snapCounters `json:"counters"`
	Entries    []snapEntry  `json:"entries"`
}

func validateSnapshot(payload *snapPayload) error {
	bad := func() error { return fmt.Errorf("%w: invalid snapshot payload", ErrBadSnapshot) }
	if payload.Magic != snapshotMagic || payload.Version != snapshotVersion {
		return bad()
	}
	cfg := payload.Config
	if cfg.MaxSAs <= 0 || cfg.WindowSize <= 0 || cfg.LifetimeRounds <= 0 {
		return bad()
	}
	counters := payload.Counters
	if counters.Accepted < 0 || counters.Replay < 0 || counters.Stale < 0 ||
		counters.RetiredDrop < 0 || counters.PolicyDrop < 0 || counters.Unknown < 0 ||
		counters.Rejected < 0 || counters.Rekeys < 0 || counters.Sweeps < 0 {
		return bad()
	}
	seenSPI := make(map[string]struct{}, len(payload.Entries))
	for _, record := range payload.Entries {
		if record.SPI == "" {
			return bad()
		}
		if _, duplicate := seenSPI[record.SPI]; duplicate {
			return bad()
		}
		seenSPI[record.SPI] = struct{}{}
		if record.Proto != "esp" && record.Proto != "ah" {
			return bad()
		}
		if record.State != SAStateLive && record.State != SAStateRetired {
			return bad()
		}
		if record.Epoch == 0 || record.SeqBase == 0 || record.Lifetime < 0 {
			return bad()
		}
		if record.Width <= 0 || len(record.Bits) != (record.Width+63)/64 {
			return bad()
		}
		if record.WinBase != record.SeqBase || record.Highest < record.WinBase {
			return bad()
		}
		if record.Policy != nil {
			policy := record.Policy
			if policy.SPI != record.SPI || policy.Selector == "" ||
				(policy.Action != "allow" && policy.Action != "deny") {
				return bad()
			}
		}
	}
	return nil
}
