package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while validating packets, matching replies and moving flow
// records through snapshots.
var (
	ErrInvalidPacket = errors.New("invalid icmp packet")
	ErrFuturePacket  = errors.New("packet timestamp is in the future")
	ErrDuplicatePair = errors.New("reply already paired")
	ErrFlowNotFound  = errors.New("flow not found")
	ErrInvalidConfig = errors.New("invalid gate configuration")
	ErrBadSnapshot   = errors.New("malformed gate snapshot")
)

// TunnelConfig carries the window, the entropy and pairing thresholds, the
// standard probe shape and the flow and sample budgets.
type TunnelConfig struct {
	WindowSeconds       int64
	EntropyLimit        float64
	PairRatioLimit      float64
	LengthSpreadLimit   int
	MinSamples          int
	StandardProbeMaxLen int
	RateLimitPerWindow  int
	RateLimitSeconds    int64
	MaxFlows            int
	MaxSamplesPerFlow   int
}

// IcmpPacket is one observed echo request or echo reply.
type IcmpPacket struct {
	Src        string
	Dst        string
	Identifier uint16
	Sequence   uint16
	Reply      bool
	PayloadLen int
	Entropy    float64
	At         int64
}

// FlowVerdict is the gate decision returned for a single packet.
type FlowVerdict struct {
	Allowed bool
	Limited bool
	Sampled bool
	Stage   string
	Reason  string
}

// FlowState is the aggregate state of one ordered address pair.
type FlowState struct {
	Src           string
	Dst           string
	Requests      int
	Replies       int
	Paired        int
	Unpaired      int
	PairRatio     float64
	Entropy       float64
	MinPayload    int
	MaxPayload    int
	Samples       int
	Stage         string
	LimitedUntil  int64
	Rejected      int
	AwaitingFresh bool
}

// IcmpSample is one retained payload sample used for retrospective analysis.
type IcmpSample struct {
	Src        string
	Dst        string
	Identifier uint16
	Sequence   uint16
	Reply      bool
	PayloadLen int
	Entropy    float64
	At         int64
}

// TunnelStats reports the accumulated counters of the gate.
type TunnelStats struct {
	Flows          int
	Packets        int
	Paired         int
	DuplicatePairs int
	Evicted        int
	SamplesDropped int
	Limited        int
	Rejected       int
}

// Memory and cost ceilings. Configuration values above these ceilings are
// clamped; they are acceptance constraints, not hints.
const (
	hardMaxSamplesPerFlow   = 128
	hardMaxRatePerWindow    = 500
	hardMaxFlows            = 4096
	maxPairKeysPerFlow      = 1 << 18
	maxTotalPairKeys        = 1 << 18
	defaultLogicalClockBase = int64(-1 << 62)
)

const (
	stageObserve = "observe"
	stageTrusted = "trusted"
	stageTunnel  = "tunnel"
)

type flowKey struct {
	src string
	dst string
}

type pairKey struct {
	identifier uint16
	sequence   uint16
}

type pairEntry struct {
	at     int64
	paired bool
}

// sampleRec deliberately excludes the addresses: they belong to the owning
// flow and are expanded by Samples. This keeps the 128-sample budget compact.
type sampleRec struct {
	identifier uint16
	sequence   uint16
	reply      bool
	payloadLen int
	entropy    float64
	at         int64
}

type flowRecord struct {
	src string
	dst string

	requests int
	replies  int
	paired   int
	unpaired int
	rejected int

	samples []sampleRec
	pairs   map[pairKey]pairEntry

	stage         string
	limitedUntil  int64
	limitStart    int64
	awaitingFresh bool
	freshSince    int64
	epochSince    int64

	// winRequests/winPaired are the counters for the current observation
	// epoch. They are reset when a limit is lifted or expires, so a fresh
	// re-evaluation cannot inherit the biased history that caused the limit.
	winRequests int
	winPaired   int

	quotaWindowStart int64
	quotaUsed        int

	lastActive int64
	touch      uint64
	seq        uint64
}

// IcmpTunnelPairingGate owns the pairing tables, the flow records and the
// retained payload samples.
type IcmpTunnelPairingGate struct {
	cfg    TunnelConfig
	cfgErr error

	mu    sync.Mutex
	now   int64
	flows map[flowKey]*flowRecord
	stats TunnelStats

	nextSeq     uint64
	nextTouch   uint64
	pairEntries int
}

// NewIcmpTunnelPairingGate builds an empty gate with the given limits.
func NewIcmpTunnelPairingGate(cfg TunnelConfig) *IcmpTunnelPairingGate {
	g := &IcmpTunnelPairingGate{
		cfg:   cfg,
		now:   0,
		flows: make(map[flowKey]*flowRecord),
	}
	g.cfgErr = validateTunnelConfig(cfg)
	return g
}

func validateTunnelConfig(cfg TunnelConfig) error {
	if cfg.WindowSeconds <= 0 || cfg.StandardProbeMaxLen <= 0 ||
		cfg.RateLimitPerWindow <= 0 || cfg.RateLimitSeconds <= 0 ||
		cfg.MaxFlows <= 0 || cfg.MaxSamplesPerFlow <= 0 ||
		cfg.LengthSpreadLimit < 0 || cfg.MinSamples < 0 {
		return ErrInvalidConfig
	}
	if math.IsNaN(cfg.EntropyLimit) || math.IsInf(cfg.EntropyLimit, 0) ||
		cfg.EntropyLimit < 0 || cfg.EntropyLimit > 8 {
		return ErrInvalidConfig
	}
	if math.IsNaN(cfg.PairRatioLimit) || math.IsInf(cfg.PairRatioLimit, 0) ||
		cfg.PairRatioLimit < 0 || cfg.PairRatioLimit > 1 {
		return ErrInvalidConfig
	}
	return nil
}

func (g *IcmpTunnelPairingGate) sampleLimit() int {
	n := g.cfg.MaxSamplesPerFlow
	if n > hardMaxSamplesPerFlow {
		n = hardMaxSamplesPerFlow
	}
	if n < 0 {
		n = 0
	}
	return n
}

func (g *IcmpTunnelPairingGate) rateQuota() int {
	n := g.cfg.RateLimitPerWindow
	if n > hardMaxRatePerWindow {
		n = hardMaxRatePerWindow
	}
	if n < 0 {
		n = 0
	}
	return n
}

func (g *IcmpTunnelPairingGate) maxFlows() int {
	n := g.cfg.MaxFlows
	if n > hardMaxFlows {
		n = hardMaxFlows
	}
	if n < 0 {
		n = 0
	}
	return n
}

// Config returns the limits the gate was built with.
func (g *IcmpTunnelPairingGate) Config() TunnelConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// SetNow moves the logical clock used for pairing expiry and rate limiting.
func (g *IcmpTunnelPairingGate) SetNow(now int64) {
	g.mu.Lock()
	g.now = now
	g.mu.Unlock()
}

// Now returns the logical clock of the gate.
func (g *IcmpTunnelPairingGate) Now() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now
}

func validPacket(pkt IcmpPacket) error {
	if pkt.Src == "" || pkt.Dst == "" || pkt.PayloadLen <= 0 {
		return ErrInvalidPacket
	}
	if math.IsNaN(pkt.Entropy) || math.IsInf(pkt.Entropy, 0) ||
		pkt.Entropy < 0 || pkt.Entropy > 8 {
		return ErrInvalidPacket
	}
	return nil
}

// Observe records one packet, matches replies against pending requests and
// returns the verdict for the packet.
func (g *IcmpTunnelPairingGate) Observe(pkt IcmpPacket) (FlowVerdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.cfgErr != nil {
		return FlowVerdict{}, g.cfgErr
	}
	if err := validPacket(pkt); err != nil {
		return FlowVerdict{}, err
	}
	if pkt.At > g.now {
		return FlowVerdict{}, ErrFuturePacket
	}

	key := flowKey{src: pkt.Src, dst: pkt.Dst}
	f, ok := g.flows[key]
	if !ok {
		limit := g.maxFlows()
		if limit <= 0 {
			return FlowVerdict{}, ErrInvalidConfig
		}
		if len(g.flows) >= limit {
			g.evictOneLocked()
		}
		f = &flowRecord{
			src:        pkt.Src,
			dst:        pkt.Dst,
			stage:      stageObserve,
			epochSince: defaultLogicalClockBase,
			freshSince: defaultLogicalClockBase,
			seq:        g.nextSeq,
		}
		g.nextSeq++
		g.flows[key] = f
	}
	if pkt.At > f.lastActive {
		f.lastActive = pkt.At
	} else if f.lastActive == 0 && pkt.At < 0 {
		f.lastActive = pkt.At
	}
	f.touch = g.nextTouch
	g.nextTouch++

	g.refreshFlowLocked(f, g.now)

	if !pkt.Reply {
		f.requests++
		if pkt.At >= f.epochSince {
			f.winRequests++
		}
	} else {
		f.replies++
	}
	g.stats.Packets++

	verdict := FlowVerdict{Allowed: true, Stage: f.stage}
	limited := f.stage == stageTunnel && f.limitedUntil > pkt.At && pkt.At > f.limitStart
	verdict.Limited = limited

	if !pkt.Reply && limited {
		if pkt.PayloadLen > g.cfg.StandardProbeMaxLen {
			verdict.Allowed = false
			verdict.Reason = "limit-payload"
			f.rejected++
			g.stats.Rejected++
		} else {
			windowStart := int64(0)
			if g.cfg.RateLimitSeconds > 0 {
				windowStart = (pkt.At / g.cfg.RateLimitSeconds) * g.cfg.RateLimitSeconds
			}
			if windowStart != f.quotaWindowStart {
				f.quotaWindowStart = windowStart
				f.quotaUsed = 0
			}
			if f.quotaUsed >= g.rateQuota() {
				verdict.Allowed = false
				verdict.Reason = "limit-quota"
				f.rejected++
				g.stats.Rejected++
			} else {
				f.quotaUsed++
			}
		}
	}

	rec := sampleRec{
		identifier: pkt.Identifier,
		sequence:   pkt.Sequence,
		reply:      pkt.Reply,
		payloadLen: pkt.PayloadLen,
		entropy:    pkt.Entropy,
		at:         pkt.At,
	}
	if g.appendSampleLocked(f, rec) {
		verdict.Sampled = g.sampleLimit() > 0
	}

	pairIdent := pairKey{identifier: pkt.Identifier, sequence: pkt.Sequence}
	var pairErr error
	if !pkt.Reply {
		g.recordRequestLocked(f, pairIdent, pkt.At, g.now)
	} else {
		pairErr = g.recordReplyLocked(f, pairIdent, pkt.At, g.now)
		if pairErr != nil {
			verdict.Allowed = false
			verdict.Reason = "duplicate-pair"
		}
	}

	if f.stage != stageTunnel {
		if g.classifyLocked(f, pkt.At) {
			g.stats.Limited++
			verdict.Limited = true
		}
	}
	verdict.Stage = f.stage
	if f.stage == stageTunnel {
		verdict.Limited = true
	}
	return verdict, pairErr
}

func (g *IcmpTunnelPairingGate) appendSampleLocked(f *flowRecord, rec sampleRec) bool {
	limit := g.sampleLimit()
	if limit <= 0 {
		g.stats.SamplesDropped++
		return false
	}
	if len(f.samples) >= limit {
		copy(f.samples, f.samples[1:limit])
		f.samples[limit-1] = rec
		g.stats.SamplesDropped++
		return true
	}
	f.samples = append(f.samples, rec)
	return true
}

func (g *IcmpTunnelPairingGate) recordRequestLocked(f *flowRecord, key pairKey, at int64, now int64) {
	if f.pairs == nil {
		f.pairs = make(map[pairKey]pairEntry)
	}
	if entry, ok := f.pairs[key]; ok {
		entry.at = at
		entry.paired = false
		f.pairs[key] = entry
		return
	}
	if len(f.pairs) >= maxPairKeysPerFlow {
		g.prunePairsLocked(f, now)
	}
	if len(f.pairs) >= maxPairKeysPerFlow || g.pairEntries >= maxTotalPairKeys {
		return
	}
	f.pairs[key] = pairEntry{at: at}
	g.pairEntries++
}

// recordReplyLocked pairs a reply with its still-pending request. A key is
// consumed exactly once under the gate mutex; repeated captures of the same
// key therefore produce ErrDuplicatePair rather than a second pairing.
func (g *IcmpTunnelPairingGate) recordReplyLocked(f *flowRecord, key pairKey, at int64, now int64) error {
	entry, ok := f.pairs[key]
	if !ok {
		f.unpaired++
		return nil
	}
	window := g.cfg.WindowSeconds

	if entry.paired {
		age := at - entry.at
		if age > window || age < 0 {
			if age > window {
				delete(f.pairs, key)
				if g.pairEntries > 0 {
					g.pairEntries--
				}
				f.unpaired++
				return nil
			}
		}
		g.stats.DuplicatePairs++
		return ErrDuplicatePair
	}

	if at < entry.at || at-entry.at > window {
		if at >= entry.at && at-entry.at > window {
			delete(f.pairs, key)
			if g.pairEntries > 0 {
				g.pairEntries--
			}
		}
		f.unpaired++
		return nil
	}

	delete(f.pairs, key)
	if g.pairEntries > 0 {
		g.pairEntries--
	}
	f.paired++
	g.stats.Paired++
	if entry.at >= f.epochSince && at >= f.epochSince {
		f.winPaired++
	}
	// Retain a short-lived marker so a duplicate capture of the same reply is
	// rejected instead of being counted as an unrelated unpaired reply.
	if len(f.pairs) >= maxPairKeysPerFlow {
		g.prunePairsLocked(f, now)
	}
	if len(f.pairs) < maxPairKeysPerFlow && g.pairEntries < maxTotalPairKeys {
		f.pairs[key] = pairEntry{at: at, paired: true}
		g.pairEntries++
	}
	return nil
}

func (g *IcmpTunnelPairingGate) prunePairsLocked(f *flowRecord, now int64) {
	window := g.cfg.WindowSeconds
	if window <= 0 {
		return
	}
	for key, entry := range f.pairs {
		age := now - entry.at
		if age > window || age < 0 {
			if age > window {
				delete(f.pairs, key)
				if g.pairEntries > 0 {
					g.pairEntries--
				}
			}
		}
	}
}

// classifyLocked evaluates only the current observation epoch. Samples from
// before a lifted/expired limit remain available to Samples, but are deliberately
// excluded here so stale evidence cannot cause an immediate re-limit.
func (g *IcmpTunnelPairingGate) classifyLocked(f *flowRecord, at int64) bool {
	fresh := make([]sampleRec, 0, len(f.samples))
	for _, rec := range f.samples {
		if rec.at >= f.epochSince {
			fresh = append(fresh, rec)
		}
	}
	if len(fresh) < g.cfg.MinSamples {
		if f.stage != stageTunnel {
			f.stage = stageObserve
		}
		return false
	}

	var sum float64
	minLen, maxLen := fresh[0].payloadLen, fresh[0].payloadLen
	for _, rec := range fresh {
		sum += rec.entropy
		if rec.payloadLen < minLen {
			minLen = rec.payloadLen
		}
		if rec.payloadLen > maxLen {
			maxLen = rec.payloadLen
		}
	}
	avgEntropy := sum / float64(len(fresh))
	spread := maxLen - minLen
	ratio := float64(0)
	if f.winRequests > 0 {
		ratio = float64(f.winPaired) / float64(f.winRequests)
	}

	if avgEntropy > g.cfg.EntropyLimit &&
		spread <= g.cfg.LengthSpreadLimit &&
		ratio < g.cfg.PairRatioLimit {
		f.stage = stageTunnel
		f.limitedUntil = at + g.cfg.RateLimitSeconds
		f.limitStart = at
		f.awaitingFresh = false
		if g.cfg.RateLimitSeconds > 0 {
			f.quotaWindowStart = (at / g.cfg.RateLimitSeconds) * g.cfg.RateLimitSeconds
		} else {
			f.quotaWindowStart = at
		}
		f.quotaUsed = 0
		return true
	}

	f.stage = stageTrusted
	f.awaitingFresh = false
	return false
}

func (g *IcmpTunnelPairingGate) refreshFlowLocked(f *flowRecord, now int64) {
	if f.stage != stageTunnel || f.limitedUntil <= 0 || now < f.limitedUntil {
		return
	}
	// A limit expiry never discards samples or pairing state. It starts a fresh
	// observation epoch so the retained evidence can still be inspected.
	f.stage = stageObserve
	f.awaitingFresh = true
	f.freshSince = f.limitedUntil
	f.epochSince = f.limitedUntil
	f.winRequests = 0
	f.winPaired = 0
}

func (g *IcmpTunnelPairingGate) evictOneLocked() {
	var victimKey flowKey
	var victim *flowRecord
	for key, f := range g.flows {
		if victim == nil || f.touch < victim.touch ||
			(f.touch == victim.touch && f.seq < victim.seq) {
			victimKey = key
			victim = f
		}
	}
	if victim == nil {
		return
	}
	g.pairEntries -= len(victim.pairs)
	if g.pairEntries < 0 {
		g.pairEntries = 0
	}
	delete(g.flows, victimKey)
	g.stats.Evicted++
}

func (g *IcmpTunnelPairingGate) flowStateLocked(f *flowRecord) FlowState {
	var sum float64
	var minLen, maxLen int
	for i, rec := range f.samples {
		sum += rec.entropy
		if i == 0 || rec.payloadLen < minLen {
			minLen = rec.payloadLen
		}
		if i == 0 || rec.payloadLen > maxLen {
			maxLen = rec.payloadLen
		}
	}
	entropy := float64(0)
	if len(f.samples) > 0 {
		entropy = sum / float64(len(f.samples))
	}
	ratio := float64(0)
	if f.requests > 0 {
		ratio = float64(f.paired) / float64(f.requests)
		if ratio > 1 {
			ratio = 1
		}
	}
	return FlowState{
		Src:           f.src,
		Dst:           f.dst,
		Requests:      f.requests,
		Replies:       f.replies,
		Paired:        f.paired,
		Unpaired:      f.unpaired,
		PairRatio:     ratio,
		Entropy:       entropy,
		MinPayload:    minLen,
		MaxPayload:    maxLen,
		Samples:       len(f.samples),
		Stage:         f.stage,
		LimitedUntil:  f.limitedUntil,
		Rejected:      f.rejected,
		AwaitingFresh: f.awaitingFresh,
	}
}

// Flow returns the record of one ordered address pair.
func (g *IcmpTunnelPairingGate) Flow(src, dst string) (FlowState, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	f, ok := g.flows[flowKey{src: src, dst: dst}]
	if !ok {
		return FlowState{}, false
	}
	g.refreshFlowLocked(f, g.now)
	return g.flowStateLocked(f), true
}

// Flows returns every flow record ordered by source and destination address.
func (g *IcmpTunnelPairingGate) Flows() []FlowState {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []FlowState
	for _, f := range g.flows {
		g.refreshFlowLocked(f, g.now)
		out = append(out, g.flowStateLocked(f))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Src != out[j].Src {
			return out[i].Src < out[j].Src
		}
		return out[i].Dst < out[j].Dst
	})
	return out
}

// Samples returns the retained payload samples of one flow in arrival order.
func (g *IcmpTunnelPairingGate) Samples(src, dst string) []IcmpSample {
	g.mu.Lock()
	defer g.mu.Unlock()
	f, ok := g.flows[flowKey{src: src, dst: dst}]
	if !ok || len(f.samples) == 0 {
		return nil
	}
	out := make([]IcmpSample, len(f.samples))
	for i, rec := range f.samples {
		out[i] = IcmpSample{
			Src:        f.src,
			Dst:        f.dst,
			Identifier: rec.identifier,
			Sequence:   rec.sequence,
			Reply:      rec.reply,
			PayloadLen: rec.payloadLen,
			Entropy:    rec.entropy,
			At:         rec.at,
		}
	}
	return out
}

// LiftLimit clears an active rate limit while keeping the retained samples.
func (g *IcmpTunnelPairingGate) LiftLimit(src, dst string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	f, ok := g.flows[flowKey{src: src, dst: dst}]
	if !ok {
		return ErrFlowNotFound
	}
	g.refreshFlowLocked(f, g.now)
	wasLimited := f.stage == stageTunnel
	f.limitedUntil = 0
	f.limitStart = 0
	f.quotaWindowStart = 0
	f.quotaUsed = 0
	if wasLimited {
		f.stage = stageObserve
		f.awaitingFresh = true
		f.freshSince = g.now
		f.epochSince = g.now
		f.winRequests = 0
		f.winPaired = 0
	}
	return nil
}

// Stats reports the accumulated counters.
func (g *IcmpTunnelPairingGate) Stats() TunnelStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := g.stats
	s.Flows = len(g.flows)
	return s
}

type snapshotSample struct {
	Identifier uint16  `json:"identifier"`
	Sequence   uint16  `json:"sequence"`
	Reply      bool    `json:"reply"`
	PayloadLen int     `json:"payload_len"`
	Entropy    float64 `json:"entropy"`
	At         int64   `json:"at"`
}

type snapshotPair struct {
	Identifier uint16 `json:"identifier"`
	Sequence   uint16 `json:"sequence"`
	At         int64  `json:"at"`
	Paired     bool   `json:"paired"`
}

type snapshotFlow struct {
	Src           string           `json:"src"`
	Dst           string           `json:"dst"`
	Requests      int              `json:"requests"`
	Replies       int              `json:"replies"`
	Paired        int              `json:"paired"`
	Unpaired      int              `json:"unpaired"`
	Rejected      int              `json:"rejected"`
	Samples       []snapshotSample `json:"samples,omitempty"`
	Pairs         []snapshotPair   `json:"pairs,omitempty"`
	Stage         string           `json:"stage"`
	LimitedUntil  int64            `json:"limited_until"`
	LimitStart    int64            `json:"limit_start"`
	AwaitingFresh bool             `json:"awaiting_fresh"`
	FreshSince    int64            `json:"fresh_since"`
	EpochSince    int64            `json:"epoch_since"`
	WinRequests   int              `json:"win_requests"`
	WinPaired     int              `json:"win_paired"`
	QuotaWindow   int64            `json:"quota_window_start"`
	QuotaUsed     int              `json:"quota_used"`
	LastActive    int64            `json:"last_active"`
	Touch         uint64           `json:"touch"`
}

type snapshotData struct {
	Version int            `json:"version"`
	Config  TunnelConfig   `json:"config"`
	Now     int64          `json:"now"`
	Stats   TunnelStats    `json:"stats"`
	Flows   []snapshotFlow `json:"flows"`
}

const snapshotVersion = 1

// Snapshot exports the pairing tables, flow records, samples and limits.
func (g *IcmpTunnelPairingGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, f := range g.flows {
		g.refreshFlowLocked(f, g.now)
	}
	stats := g.stats
	stats.Flows = len(g.flows)
	data := snapshotData{
		Version: snapshotVersion,
		Config:  g.cfg,
		Now:     g.now,
		Stats:   stats,
	}
	keys := make([]flowKey, 0, len(g.flows))
	for key := range g.flows {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].src != keys[j].src {
			return keys[i].src < keys[j].src
		}
		return keys[i].dst < keys[j].dst
	})
	for _, key := range keys {
		f := g.flows[key]
		sf := snapshotFlow{
			Src:           f.src,
			Dst:           f.dst,
			Requests:      f.requests,
			Replies:       f.replies,
			Paired:        f.paired,
			Unpaired:      f.unpaired,
			Rejected:      f.rejected,
			Stage:         f.stage,
			LimitedUntil:  f.limitedUntil,
			LimitStart:    f.limitStart,
			AwaitingFresh: f.awaitingFresh,
			FreshSince:    f.freshSince,
			EpochSince:    f.epochSince,
			WinRequests:   f.winRequests,
			WinPaired:     f.winPaired,
			QuotaWindow:   f.quotaWindowStart,
			QuotaUsed:     f.quotaUsed,
			LastActive:    f.lastActive,
			Touch:         f.touch,
		}
		for _, rec := range f.samples {
			sf.Samples = append(sf.Samples, snapshotSample{
				Identifier: rec.identifier,
				Sequence:   rec.sequence,
				Reply:      rec.reply,
				PayloadLen: rec.payloadLen,
				Entropy:    rec.entropy,
				At:         rec.at,
			})
		}
		pairKeys := make([]pairKey, 0, len(f.pairs))
		for pairKey := range f.pairs {
			pairKeys = append(pairKeys, pairKey)
		}
		sort.Slice(pairKeys, func(i, j int) bool {
			if pairKeys[i].identifier != pairKeys[j].identifier {
				return pairKeys[i].identifier < pairKeys[j].identifier
			}
			return pairKeys[i].sequence < pairKeys[j].sequence
		})
		for _, pairKey := range pairKeys {
			entry := f.pairs[pairKey]
			sf.Pairs = append(sf.Pairs, snapshotPair{
				Identifier: pairKey.identifier,
				Sequence:   pairKey.sequence,
				At:         entry.at,
				Paired:     entry.paired,
			})
		}
		data.Flows = append(data.Flows, sf)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// Restore replaces the whole gate state from a snapshot.
func (g *IcmpTunnelPairingGate) Restore(data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snap snapshotData
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if err := validateTunnelConfig(snap.Config); err != nil {
		return errors.Join(ErrBadSnapshot, err)
	}

	newCfg := snap.Config
	sampleLimit := newCfg.MaxSamplesPerFlow
	if sampleLimit > hardMaxSamplesPerFlow {
		sampleLimit = hardMaxSamplesPerFlow
	}
	quotaLimit := newCfg.RateLimitPerWindow
	if quotaLimit > hardMaxRatePerWindow {
		quotaLimit = hardMaxRatePerWindow
	}
	flowLimit := newCfg.MaxFlows
	if flowLimit > hardMaxFlows {
		flowLimit = hardMaxFlows
	}
	if sampleLimit <= 0 || quotaLimit <= 0 || flowLimit <= 0 {
		return ErrBadSnapshot
	}
	if snap.Stats.Packets < 0 || snap.Stats.Paired < 0 ||
		snap.Stats.DuplicatePairs < 0 || snap.Stats.Evicted < 0 ||
		snap.Stats.SamplesDropped < 0 || snap.Stats.Limited < 0 ||
		snap.Stats.Rejected < 0 {
		return ErrBadSnapshot
	}
	if len(snap.Flows) > flowLimit {
		return ErrBadSnapshot
	}

	newFlows := make(map[flowKey]*flowRecord, len(snap.Flows))
	pairEntries := 0
	maxTouch := uint64(0)
	for i, sf := range snap.Flows {
		if sf.Src == "" || sf.Dst == "" {
			return ErrBadSnapshot
		}
		key := flowKey{src: sf.Src, dst: sf.Dst}
		if _, exists := newFlows[key]; exists {
			return ErrBadSnapshot
		}
		if sf.Requests < 0 || sf.Replies < 0 || sf.Paired < 0 ||
			sf.Unpaired < 0 || sf.Rejected < 0 ||
			sf.WinRequests < 0 || sf.WinPaired < 0 || sf.QuotaUsed < 0 {
			return ErrBadSnapshot
		}
		if sf.Stage != stageObserve && sf.Stage != stageTrusted && sf.Stage != stageTunnel {
			return ErrBadSnapshot
		}
		if len(sf.Samples) > sampleLimit || len(sf.Samples) > sf.Requests+sf.Replies {
			return ErrBadSnapshot
		}
		if sf.QuotaUsed > quotaLimit {
			return ErrBadSnapshot
		}
		if sf.Touch > maxTouch {
			maxTouch = sf.Touch
		}
		f := &flowRecord{
			src:              sf.Src,
			dst:              sf.Dst,
			requests:         sf.Requests,
			replies:          sf.Replies,
			paired:           sf.Paired,
			unpaired:         sf.Unpaired,
			rejected:         sf.Rejected,
			stage:            sf.Stage,
			limitedUntil:     sf.LimitedUntil,
			limitStart:       sf.LimitStart,
			awaitingFresh:    sf.AwaitingFresh,
			freshSince:       sf.FreshSince,
			epochSince:       sf.EpochSince,
			winRequests:      sf.WinRequests,
			winPaired:        sf.WinPaired,
			quotaWindowStart: sf.QuotaWindow,
			quotaUsed:        sf.QuotaUsed,
			lastActive:       sf.LastActive,
			touch:            sf.Touch,
			seq:              uint64(i),
		}
		for _, ss := range sf.Samples {
			if ss.PayloadLen <= 0 || math.IsNaN(ss.Entropy) ||
				math.IsInf(ss.Entropy, 0) || ss.Entropy < 0 || ss.Entropy > 8 {
				return ErrBadSnapshot
			}
			f.samples = append(f.samples, sampleRec{
				identifier: ss.Identifier,
				sequence:   ss.Sequence,
				reply:      ss.Reply,
				payloadLen: ss.PayloadLen,
				entropy:    ss.Entropy,
				at:         ss.At,
			})
		}
		if len(sf.Pairs) > maxPairKeysPerFlow {
			return ErrBadSnapshot
		}
		if len(sf.Pairs) > 0 {
			f.pairs = make(map[pairKey]pairEntry, len(sf.Pairs))
		}
		for _, sp := range sf.Pairs {
			key := pairKey{identifier: sp.Identifier, sequence: sp.Sequence}
			if _, exists := f.pairs[key]; exists {
				return ErrBadSnapshot
			}
			f.pairs[key] = pairEntry{at: sp.At, paired: sp.Paired}
			pairEntries++
			if pairEntries > maxTotalPairKeys {
				return ErrBadSnapshot
			}
		}
		newFlows[key] = f
	}

	stats := snap.Stats
	stats.Flows = 0

	g.cfg = newCfg
	g.cfgErr = nil
	g.now = snap.Now
	g.flows = newFlows
	g.stats = stats
	g.pairEntries = pairEntries
	g.nextSeq = uint64(len(newFlows)) + 1
	g.nextTouch = maxTouch + 1
	return nil
}
