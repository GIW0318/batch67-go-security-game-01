package task

import (
	"encoding/json"
	"errors"
	"sort"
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

// Stage names of the monotonic profile ladder. A profile only advances
// observe -> suspicious -> trusted -> abuse inside one window episode; window
// decay recomputes the stage from the requests still retained.
const (
	StageObserve    = "observe"
	StageSuspicious = "suspicious"
	StageTrusted    = "trusted"
	StageAbuse      = "abuse"
)

// Verdict reasons returned on denied requests.
const (
	ReasonWeakEnctype    = "weak-enctype"
	ReasonTargetBudget   = "target-budget"
	ReasonReauthRequired = "reauth-required"
)

const (
	snapshotMagic   = "gsb-batch67-kerberos-spn-gate"
	snapshotVersion = 1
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

type profileKey struct {
	source    string
	principal string
}

// windowEntry is one retained request inside a rolling window. Every observed
// request that passes validation and admission is stored; budgets only evict
// the oldest entries or reject brand-new targets.
type windowEntry struct {
	Seq     int64  `json:"seq"`
	At      int64  `json:"at"`
	Service string `json:"service"`
	Weak    bool   `json:"weak"`
	Failed  bool   `json:"failed"`
}

type profileState struct {
	Source      string        `json:"source"`
	Principal   string        `json:"principal"`
	Stage       string        `json:"stage"`
	Enforced    bool          `json:"enforced"`
	Decisions   int           `json:"decisions"`
	ReauthUntil int64         `json:"reauthUntil"`
	HasReauth   bool          `json:"hasReauth"`
	Entries     []windowEntry `json:"entries"`
}

type snapshotState struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	Now      int64           `json:"now"`
	NextSeq  int64           `json:"nextSeq"`
	Stats    SpnGateStats    `json:"stats"`
	Profiles []*profileState `json:"profiles"`
}

type windowSummary struct {
	targetCount int
	weakCount   int
	failures    int
	weakRatio   float64
	highValue   bool
}

// KerberosSpnRequestGate owns the rolling profiles keyed by source and
// principal together with the reauthentication deadlines. All state is guarded
// by a single mutex so concurrent observations are atomic.
type KerberosSpnRequestGate struct {
	cfg      GateConfig
	mu       sync.Mutex
	now      int64
	nextSeq  int64
	profiles map[profileKey]*profileState
	stats    SpnGateStats
}

// NewKerberosSpnRequestGate builds an empty gate with the given limits.
func NewKerberosSpnRequestGate(cfg GateConfig) *KerberosSpnRequestGate {
	return &KerberosSpnRequestGate{
		cfg:      cfg,
		profiles: make(map[profileKey]*profileState),
	}
}

// Config returns the limits the gate was built with.
func (g *KerberosSpnRequestGate) Config() GateConfig {
	return g.cfg
}

// SetNow moves the logical clock used to roll the window.
func (g *KerberosSpnRequestGate) SetNow(now int64) {
	g.mu.Lock()
	g.now = now
	g.mu.Unlock()
}

// Now returns the logical clock of the gate.
func (g *KerberosSpnRequestGate) Now() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now
}

func effectiveWindowSeconds(cfg GateConfig) int64 {
	if cfg.WindowSeconds > 0 {
		return cfg.WindowSeconds
	}
	return 0
}

func isWeakEnctype(enctype string, weakList []string) bool {
	for _, candidate := range weakList {
		if candidate == enctype {
			return true
		}
	}
	return false
}

func isHighValueService(service string, services []string) bool {
	for _, candidate := range services {
		if candidate == service {
			return true
		}
	}
	return false
}

func entryHasService(entries []windowEntry, service string) bool {
	for i := range entries {
		if entries[i].Service == service {
			return true
		}
	}
	return false
}

func sortedUniqueTargets(entries []windowEntry) []string {
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		seen[entry.Service] = struct{}{}
	}
	targets := make([]string, 0, len(seen))
	for service := range seen {
		targets = append(targets, service)
	}
	sort.Strings(targets)
	return targets
}

// summarize recomputes every window-derived counter from the retained entries.
// The weak ratio is weak requests over all retained requests, which keeps the
// share statistic stable under duplicate targets.
func summarize(entries []windowEntry, cfg GateConfig) windowSummary {
	seenTargets := make(map[string]struct{}, len(entries))
	summary := windowSummary{}
	for _, entry := range entries {
		seenTargets[entry.Service] = struct{}{}
		if entry.Weak {
			summary.weakCount++
		}
		if entry.Failed {
			summary.failures++
		}
		if isHighValueService(entry.Service, cfg.HighValueServices) {
			summary.highValue = true
		}
	}
	summary.targetCount = len(seenTargets)
	if len(entries) > 0 {
		summary.weakRatio = float64(summary.weakCount) / float64(len(entries))
	}
	return summary
}

// stageFor evaluates the three conjunctive abuse conditions. All three must
// hold; strict inequalities match "超过基线/阈值".
func stageFor(summary windowSummary, cfg GateConfig) string {
	broad := summary.targetCount > cfg.TargetBaseline
	weakOverLimit := summary.weakRatio > cfg.WeakRatioLimit
	if broad && weakOverLimit && summary.highValue {
		return StageAbuse
	}
	if broad && weakOverLimit {
		return StageTrusted
	}
	if broad {
		return StageSuspicious
	}
	return StageObserve
}

func stageRank(stage string) int {
	switch stage {
	case StageAbuse:
		return 3
	case StageTrusted:
		return 2
	case StageSuspicious:
		return 1
	default:
		return 0
	}
}

// rollWindowLocked removes requests outside the rolling window. Expiry is the
// only event that lets a latched stage fall back: after removal the stage and
// enforcement flag are recomputed from the surviving evidence, while the
// cumulative decision audit count is preserved.
func (g *KerberosSpnRequestGate) rollWindowLocked(profile *profileState, now int64) {
	window := effectiveWindowSeconds(g.cfg)
	kept := profile.Entries[:0]
	expired := false
	for _, entry := range profile.Entries {
		if now-entry.At > window {
			expired = true
			continue
		}
		kept = append(kept, entry)
	}
	profile.Entries = kept
	if expired {
		summary := summarize(profile.Entries, g.cfg)
		profile.Stage = stageFor(summary, g.cfg)
		profile.Enforced = profile.Stage == StageAbuse
	}
}

// evictOldestLocked removes the entry with the earliest timestamp (insertion
// sequence breaks ties for same-timestamp interleaving).
func (g *KerberosSpnRequestGate) evictOldestLocked(profile *profileState) {
	oldest := 0
	for i := 1; i < len(profile.Entries); i++ {
		current := profile.Entries[i]
		best := profile.Entries[oldest]
		if current.At < best.At || (current.At == best.At && current.Seq < best.Seq) {
			oldest = i
		}
	}
	profile.Entries = append(profile.Entries[:oldest], profile.Entries[oldest+1:]...)
}

// advanceStageLocked moves the profile ladder forward from the freshly
// summarized window. Within one episode the latched stage never drops because
// of new traffic diluting the ratio; only window decay resets it. The edge
// into abuse is counted exactly once per episode.
//
// It returns triggered=true for the request that completes the abuse
// conditions and decisionBlocked=true when the configured decision budget is
// already exhausted.
func (g *KerberosSpnRequestGate) advanceStageLocked(profile *profileState, summary windowSummary) (triggered bool, decisionBlocked bool) {
	candidate := stageFor(summary, g.cfg)
	if stageRank(candidate) <= stageRank(profile.Stage) {
		return false, false
	}
	if candidate == StageAbuse && profile.Stage != StageAbuse {
		if g.cfg.MaxDecisions > 0 && profile.Decisions >= g.cfg.MaxDecisions {
			return false, true
		}
		profile.Decisions++
		g.stats.Decisions++
		triggered = true
	}
	profile.Stage = candidate
	profile.Enforced = candidate == StageAbuse
	return triggered, false
}

// adjudicateLocked builds the verdict for the request just recorded. The abuse
// transition request keeps its original conclusion; enforcement applies to
// later requests only.
func (g *KerberosSpnRequestGate) adjudicateLocked(profile *profileState, req SpnRequest, weak, highValue, triggered bool) SpnVerdict {
	verdict := SpnVerdict{Stage: profile.Stage, Enforced: profile.Enforced}

	// Weak encryption tickets are never issued at any stage; the request is
	// still retained so the weak share stays measurable.
	if weak {
		g.stats.WeakDenied++
		verdict.Allowed = false
		verdict.Reason = ReasonWeakEnctype
		return verdict
	}

	// After an abuse decision, high-value services need a valid reauth even
	// when the ticket itself uses strong encryption.
	if profile.Enforced && !triggered && highValue {
		verdict.RequiresReauth = true
		if profile.HasReauth && g.now <= profile.ReauthUntil {
			verdict.Allowed = true
			verdict.Enforced = true
			return verdict
		}
		g.stats.Rejected++
		verdict.Allowed = false
		verdict.Enforced = true
		verdict.Reason = ReasonReauthRequired
		return verdict
	}

	verdict.Allowed = true
	return verdict
}

// Observe records one request and returns the verdict for it.
func (g *KerberosSpnRequestGate) Observe(req SpnRequest) (SpnVerdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if req.Principal == "" || req.Service == "" || req.Enctype == "" || req.SourceHost == "" {
		return SpnVerdict{}, ErrInvalidRequest
	}

	now := g.now
	if req.At > now {
		return SpnVerdict{}, ErrFutureRequest
	}
	window := effectiveWindowSeconds(g.cfg)
	if now-req.At > window {
		return SpnVerdict{}, ErrStaleRequest
	}

	key := profileKey{source: req.SourceHost, principal: req.Principal}
	profile, exists := g.profiles[key]
	if !exists {
		profile = &profileState{
			Source:    req.SourceHost,
			Principal: req.Principal,
			Stage:     StageObserve,
		}
		g.profiles[key] = profile
	}

	g.rollWindowLocked(profile, now)

	weak := isWeakEnctype(req.Enctype, g.cfg.WeakEnctypes)
	highValue := isHighValueService(req.Service, g.cfg.HighValueServices)

	before := summarize(profile.Entries, g.cfg)
	duplicateTarget := entryHasService(profile.Entries, req.Service)

	// A brand-new distinct target beyond the target budget is refused before
	// the request enters the window and is counted as a rejection.
	if g.cfg.MaxTargetsPerSource > 0 && !duplicateTarget && before.targetCount >= g.cfg.MaxTargetsPerSource {
		g.stats.Rejected++
		return SpnVerdict{
			Allowed:  false,
			Enforced: profile.Enforced,
			Stage:    profile.Stage,
			Reason:   ReasonTargetBudget,
		}, nil
	}

	// Entry budget is a sliding cap: overflow evicts the oldest retained
	// entry and the eviction is audited.
	if g.cfg.MaxEntriesPerSource > 0 {
		for len(profile.Entries) >= g.cfg.MaxEntriesPerSource {
			g.evictOldestLocked(profile)
			g.stats.Evicted++
		}
	}

	if duplicateTarget {
		g.stats.Deduped++
	}

	profile.Entries = append(profile.Entries, windowEntry{
		Seq:     g.nextSeq,
		At:      req.At,
		Service: req.Service,
		Weak:    weak,
		Failed:  req.Failed,
	})
	g.nextSeq++
	g.stats.Entries++

	after := summarize(profile.Entries, g.cfg)
	triggered, decisionBlocked := g.advanceStageLocked(profile, after)
	if decisionBlocked {
		g.stats.Rejected++
		return SpnVerdict{
			Allowed:  false,
			Enforced: profile.Enforced,
			Stage:    profile.Stage,
			Reason:   ReasonTargetBudget,
		}, nil
	}

	return g.adjudicateLocked(profile, req, weak, highValue, triggered), nil
}

func (g *KerberosSpnRequestGate) toProfileDTO(profile *profileState) SpnProfile {
	summary := summarize(profile.Entries, g.cfg)
	window := effectiveWindowSeconds(g.cfg)
	return SpnProfile{
		Source:       profile.Source,
		Principal:    profile.Principal,
		WindowStart:  g.now - window,
		WindowEnd:    g.now,
		Targets:      sortedUniqueTargets(profile.Entries),
		TargetCount:  summary.targetCount,
		Entries:      len(profile.Entries),
		WeakCount:    summary.weakCount,
		WeakRatio:    summary.weakRatio,
		Failures:     summary.failures,
		HighValueHit: summary.highValue,
		Stage:        profile.Stage,
		Enforced:     profile.Enforced,
		Decisions:    profile.Decisions,
		ReauthUntil:  profile.ReauthUntil,
	}
}

// Profile returns the profile of one source and principal pair. Reading a
// profile applies window decay so the returned counters match the clock.
func (g *KerberosSpnRequestGate) Profile(source, principal string) (SpnProfile, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	profile, ok := g.profiles[profileKey{source: source, principal: principal}]
	if !ok {
		return SpnProfile{}, false
	}
	g.rollWindowLocked(profile, g.now)
	return g.toProfileDTO(profile), true
}

// Profiles returns all profiles ordered by source and principal, with targets
// sorted lexicographically.
func (g *KerberosSpnRequestGate) Profiles() []SpnProfile {
	g.mu.Lock()
	defer g.mu.Unlock()
	keys := make([]profileKey, 0, len(g.profiles))
	for key := range g.profiles {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].source != keys[j].source {
			return keys[i].source < keys[j].source
		}
		return keys[i].principal < keys[j].principal
	})
	profiles := make([]SpnProfile, 0, len(keys))
	for _, key := range keys {
		profile := g.profiles[key]
		g.rollWindowLocked(profile, g.now)
		profiles = append(profiles, g.toProfileDTO(profile))
	}
	return profiles
}

// CompleteReauth records a successful reauthentication valid until the given
// logical time plus the configured validity window. It only lifts the
// high-value restriction; the stage and decision audit are untouched.
func (g *KerberosSpnRequestGate) CompleteReauth(source, principal string, at int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	profile, ok := g.profiles[profileKey{source: source, principal: principal}]
	if !ok {
		return ErrSourceNotFound
	}
	validity := g.cfg.ReauthSeconds
	if validity < 0 {
		validity = 0
	}
	profile.ReauthUntil = at + validity
	profile.HasReauth = true
	return nil
}

// ReauthUntil returns the reauthentication deadline of a profile.
func (g *KerberosSpnRequestGate) ReauthUntil(source, principal string) (int64, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	profile, ok := g.profiles[profileKey{source: source, principal: principal}]
	if !ok {
		return 0, false
	}
	return profile.ReauthUntil, true
}

// Forget removes one profile and its decision history.
func (g *KerberosSpnRequestGate) Forget(source, principal string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := profileKey{source: source, principal: principal}
	if _, ok := g.profiles[key]; !ok {
		return ErrSourceNotFound
	}
	delete(g.profiles, key)
	return nil
}

// Stats reports the accumulated counters together with the live profile count.
func (g *KerberosSpnRequestGate) Stats() SpnGateStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	stats := g.stats
	stats.Profiles = len(g.profiles)
	return stats
}

// Snapshot exports every profile, the logical clock, the sequence cursor and
// the accumulated counters as one versioned JSON blob.
func (g *KerberosSpnRequestGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	keys := make([]profileKey, 0, len(g.profiles))
	for key := range g.profiles {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].source != keys[j].source {
			return keys[i].source < keys[j].source
		}
		return keys[i].principal < keys[j].principal
	})
	snapshot := snapshotState{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		Now:      g.now,
		NextSeq:  g.nextSeq,
		Stats:    g.stats,
		Profiles: make([]*profileState, 0, len(keys)),
	}
	for _, key := range keys {
		snapshot.Profiles = append(snapshot.Profiles, g.profiles[key])
	}
	return json.Marshal(snapshot)
}

// Restore replaces the whole gate state from a snapshot. Any malformed or
// unrecognized payload returns ErrBadSnapshot and leaves the current state
// untouched.
func (g *KerberosSpnRequestGate) Restore(data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot snapshotState
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Magic != snapshotMagic || snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	restored := make(map[profileKey]*profileState, len(snapshot.Profiles))
	for _, profile := range snapshot.Profiles {
		if profile == nil || profile.Source == "" || profile.Principal == "" {
			return ErrBadSnapshot
		}
		switch profile.Stage {
		case StageObserve, StageSuspicious, StageTrusted, StageAbuse:
		default:
			return ErrBadSnapshot
		}
		for _, entry := range profile.Entries {
			if entry.Service == "" {
				return ErrBadSnapshot
			}
		}
		if profile.Entries == nil {
			profile.Entries = []windowEntry{}
		}
		key := profileKey{source: profile.Source, principal: profile.Principal}
		if _, duplicate := restored[key]; duplicate {
			return ErrBadSnapshot
		}
		restored[key] = profile
	}

	g.profiles = restored
	g.now = snapshot.Now
	g.nextSeq = snapshot.NextSeq
	g.stats = snapshot.Stats
	return nil
}
