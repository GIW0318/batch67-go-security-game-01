package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strings"
	"sync"
)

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

const (
	snapshotMagic      = "port-scan-diversity-gate/v1"
	dropMarkerLimit    = 256
	maxDestinationPort = 65535
	minDestinationPort = 1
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

type scanBucket struct {
	ports        map[int]struct{}
	destinations map[string]struct{}
	failures     int
	observations int
}

type sourceState struct {
	state          string
	isolationUntil int64
	observations   int
	buckets        map[int64]*scanBucket
	droppedDest    map[string]struct{}
}

type counters struct {
	events           int
	isolations       int
	minimalResponses int
	evictions        int
	destDrops        int
	budgetRejections int
}

// PortScanDiversityGate owns per source scan profiles and their isolation
// state.
type PortScanDiversityGate struct {
	cfg       ScanConfig
	bounds    ScanConfig
	mu        sync.Mutex
	currentAt int64
	sources   map[string]*sourceState
	allowed   map[string]struct{}
	counts    counters
}

// NewPortScanDiversityGate builds an empty gate with the given bounds.
func NewPortScanDiversityGate(cfg ScanConfig) *PortScanDiversityGate {
	return &PortScanDiversityGate{
		cfg:     cfg,
		bounds:  normalizeConfig(cfg),
		sources: make(map[string]*sourceState),
		allowed: make(map[string]struct{}),
	}
}

func normalizeConfig(cfg ScanConfig) ScanConfig {
	if cfg.WindowBuckets < 1 {
		cfg.WindowBuckets = 1
	}
	if cfg.BucketSpan < 1 {
		cfg.BucketSpan = 1
	}
	if cfg.HalfLife < 0 {
		cfg.HalfLife = 0
	}
	if cfg.PortThreshold < 0 {
		cfg.PortThreshold = 0
	}
	if cfg.DestThreshold < 0 {
		cfg.DestThreshold = 0
	}
	if cfg.FailureThreshold < 0 {
		cfg.FailureThreshold = 0
	}
	if cfg.FailureThreshold > 1 {
		cfg.FailureThreshold = 1
	}
	if cfg.QuarantineSpan < 0 {
		cfg.QuarantineSpan = 0
	}
	if cfg.MaxQuarantine < 0 {
		cfg.MaxQuarantine = 0
	}
	if cfg.MaxDestinations < 1 {
		cfg.MaxDestinations = 1
	}
	if cfg.RelaxFactor < 1 {
		cfg.RelaxFactor = 1
	}
	return cfg
}

// Config returns the bounds the gate was built with.
func (g *PortScanDiversityGate) Config() ScanConfig {
	return g.cfg
}

// AllowSource adds a source to the allow set, which only relaxes thresholds.
func (g *PortScanDiversityGate) AllowSource(src string) error {
	if strings.TrimSpace(src) == "" {
		return ErrInvalidRequest
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.allowed[src] = struct{}{}
	return nil
}

// RevokeAllowed removes a source from the allow set.
func (g *PortScanDiversityGate) RevokeAllowed(src string) error {
	if strings.TrimSpace(src) == "" {
		return ErrInvalidRequest
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.allowed[src]; !ok {
		return ErrSrcUnknown
	}
	delete(g.allowed, src)
	return nil
}

// Observe records one connection attempt and recomputes the source verdict.
func (g *PortScanDiversityGate) Observe(ev ConnEvent) (SourceProfile, error) {
	if strings.TrimSpace(ev.Src) == "" || strings.TrimSpace(ev.Dst) == "" ||
		ev.DstPort < minDestinationPort || ev.DstPort > maxDestinationPort || ev.At < 0 {
		return SourceProfile{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.counts.events++
	if ev.At > g.currentAt {
		g.currentAt = ev.At
	}
	refIndex := g.currentBucketIndex()

	src := g.sources[ev.Src]
	if src == nil {
		src = &sourceState{
			state:       StateObserving,
			buckets:     make(map[int64]*scanBucket),
			droppedDest: make(map[string]struct{}),
		}
		g.sources[ev.Src] = src
	}

	if src.state == StateIsolated {
		if src.isolationUntil > g.currentAt {
			g.counts.minimalResponses++
			return g.profileFor(ev.Src, src), nil
		}
		g.resetReleasedProfile(src)
	}

	minIndex := g.minWindowIndex(refIndex)
	g.pruneBuckets(src, minIndex)

	bucketIndex := g.bucketIndex(ev.At)
	src.observations++
	if bucketIndex >= minIndex {
		g.addEventToBucket(src, ev, bucketIndex)
	}

	g.evaluate(ev.Src, src)
	return g.profileFor(ev.Src, src), nil
}

// Profile returns the current picture of one source address.
func (g *PortScanDiversityGate) Profile(src string) (SourceProfile, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	state := g.sources[src]
	if state == nil {
		return SourceProfile{}, false
	}
	return g.profileFor(src, state), true
}

// Advance expires isolations at the given logical tick and returns how many
// sources were released.
func (g *PortScanDiversityGate) Advance(now int64) int {
	if now < 0 {
		return 0
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if now > g.currentAt {
		g.currentAt = now
	}
	refIndex := g.currentBucketIndex()
	minIndex := g.minWindowIndex(refIndex)
	released := 0
	for source, src := range g.sources {
		if src.state == StateIsolated {
			if src.isolationUntil <= g.currentAt {
				g.resetReleasedProfile(src)
				released++
			}
			continue
		}
		g.pruneBuckets(src, minIndex)
		g.classify(source, src)
	}
	return released
}

// Isolate moves one known source into isolation for the configured span.
func (g *PortScanDiversityGate) Isolate(src string, now int64) error {
	if strings.TrimSpace(src) == "" || now < 0 {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	state := g.sources[src]
	if state == nil {
		return ErrSrcUnknown
	}
	if g.bounds.QuarantineSpan > g.bounds.MaxQuarantine {
		g.counts.budgetRejections++
		return ErrIsolationBudget
	}
	if state.state == StateIsolated {
		return nil
	}

	state.state = StateIsolated
	state.isolationUntil = addSaturated(now, g.bounds.QuarantineSpan)
	g.counts.isolations++
	return nil
}

// Release clears isolation of one source.
func (g *PortScanDiversityGate) Release(src string) error {
	if strings.TrimSpace(src) == "" {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	state := g.sources[src]
	if state == nil {
		return ErrSrcUnknown
	}
	if state.state != StateIsolated {
		return ErrInvalidRequest
	}
	g.resetReleasedProfile(state)
	return nil
}

// Alerts returns the sources currently judged or isolated, sorted by address.
func (g *PortScanDiversityGate) Alerts() []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	alerts := make([]string, 0)
	for src, state := range g.sources {
		if state.state != StateObserving {
			alerts = append(alerts, src)
		}
	}
	sort.Strings(alerts)
	return alerts
}

// Stats reports profile and isolation counters.
func (g *PortScanDiversityGate) Stats() ScanStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	stats := ScanStats{
		Sources:          len(g.sources),
		Events:           g.counts.events,
		AllowedSources:   len(g.allowed),
		Isolations:       g.counts.isolations,
		MinimalResponses: g.counts.minimalResponses,
		Evictions:        g.counts.evictions,
		DestDrops:        g.counts.destDrops,
		BudgetRejections: g.counts.budgetRejections,
	}
	for _, src := range g.sources {
		switch src.state {
		case StateObserving:
			stats.Observing++
		case StateSuspicious, StateScanning:
			stats.Suspicious++
		case StateIsolated:
			stats.Isolated++
		}
	}
	return stats
}

func (g *PortScanDiversityGate) bucketIndex(at int64) int64 {
	return at / g.bounds.BucketSpan
}

func (g *PortScanDiversityGate) currentBucketIndex() int64 {
	return g.bucketIndex(g.currentAt)
}

func (g *PortScanDiversityGate) minWindowIndex(refIndex int64) int64 {
	w := int64(g.bounds.WindowBuckets)
	if w <= 1 || refIndex < w-1 {
		return 0
	}
	return refIndex - w + 1
}

func addSaturated(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func (g *PortScanDiversityGate) pruneBuckets(src *sourceState, minIndex int64) {
	for index := range src.buckets {
		if index < minIndex {
			delete(src.buckets, index)
			g.counts.evictions++
		}
	}
}

func (g *PortScanDiversityGate) addEventToBucket(src *sourceState, ev ConnEvent, index int64) {
	bucket := src.buckets[index]
	if bucket == nil {
		bucket = &scanBucket{
			ports:        make(map[int]struct{}),
			destinations: make(map[string]struct{}),
		}
		src.buckets[index] = bucket
	}
	bucket.observations++
	if !ev.Success {
		bucket.failures++
	}
	bucket.ports[ev.DstPort] = struct{}{}

	if g.hasDestination(src, ev.Dst) {
		bucket.destinations[ev.Dst] = struct{}{}
		return
	}
	if g.distinctDestinations(src) < g.bounds.MaxDestinations {
		bucket.destinations[ev.Dst] = struct{}{}
		return
	}

	if len(src.droppedDest) < dropMarkerLimit {
		if _, seen := src.droppedDest[ev.Dst]; !seen {
			src.droppedDest[ev.Dst] = struct{}{}
			g.counts.destDrops++
		}
		return
	}
	g.counts.destDrops++
}

func (g *PortScanDiversityGate) activeDestinationSet(src *sourceState) map[string]struct{} {
	minIndex := g.minWindowIndex(g.currentBucketIndex())
	result := make(map[string]struct{}, g.bounds.MaxDestinations)
	for index, bucket := range src.buckets {
		if index < minIndex {
			continue
		}
		for dst := range bucket.destinations {
			result[dst] = struct{}{}
		}
	}
	return result
}

func (g *PortScanDiversityGate) hasDestination(src *sourceState, dst string) bool {
	minIndex := g.minWindowIndex(g.currentBucketIndex())
	for index, bucket := range src.buckets {
		if index < minIndex {
			continue
		}
		if _, ok := bucket.destinations[dst]; ok {
			return true
		}
	}
	return false
}

func (g *PortScanDiversityGate) distinctDestinations(src *sourceState) int {
	set := g.activeDestinationSet(src)
	if len(set) > g.bounds.MaxDestinations {
		return g.bounds.MaxDestinations
	}
	return len(set)
}

func (g *PortScanDiversityGate) bucketWeight(index int64) float64 {
	if g.bounds.HalfLife <= 0 {
		return 1
	}
	currentStart := g.currentBucketIndex() * g.bounds.BucketSpan
	bucketStart := index * g.bounds.BucketSpan
	if bucketStart >= currentStart {
		return 1
	}
	age := float64(currentStart - bucketStart)
	return math.Exp2(-age / float64(g.bounds.HalfLife))
}

func (g *PortScanDiversityGate) metrics(src *sourceState) (float64, float64, int) {
	minIndex := g.minWindowIndex(g.currentBucketIndex())
	portWeights := make(map[int]float64)
	var failures, observations float64
	for index, bucket := range src.buckets {
		if index < minIndex {
			continue
		}
		weight := g.bucketWeight(index)
		for port := range bucket.ports {
			if weight > portWeights[port] {
				portWeights[port] = weight
			}
		}
		failures += float64(bucket.failures) * weight
		observations += float64(bucket.observations) * weight
	}
	ports := 0.0
	for _, weight := range portWeights {
		ports += weight
	}
	ratio := 0.0
	if observations > 0 {
		ratio = failures / observations
	}
	return ports, ratio, g.distinctDestinations(src)
}

func (g *PortScanDiversityGate) limits(src string) (float64, float64, float64) {
	portLimit := float64(g.bounds.PortThreshold)
	destLimit := float64(g.bounds.DestThreshold)
	failureLimit := g.bounds.FailureThreshold
	if _, allowed := g.allowed[src]; allowed {
		portLimit *= g.bounds.RelaxFactor
		destLimit *= g.bounds.RelaxFactor
		failureLimit *= g.bounds.RelaxFactor
		if failureLimit >= 1 {
			failureLimit = math.Nextafter(1, 0)
		}
	}
	return portLimit, destLimit, failureLimit
}

func (g *PortScanDiversityGate) crossedMetrics(name string, src *sourceState) int {
	ports, ratio, dests := g.metrics(src)
	portLimit, destLimit, failureLimit := g.limits(name)
	crossed := 0
	if ports > portLimit {
		crossed++
	}
	if float64(dests) > destLimit {
		crossed++
	}
	if ratio > failureLimit {
		crossed++
	}
	return crossed
}

func stateForCrossed(crossed int) string {
	switch crossed {
	case 0:
		return StateObserving
	case 1:
		return StateSuspicious
	default:
		return StateScanning
	}
}

func (g *PortScanDiversityGate) classify(source string, src *sourceState) {
	if src.state == StateIsolated {
		return
	}
	src.state = stateForCrossed(g.crossedMetrics(source, src))
}

func (g *PortScanDiversityGate) evaluate(source string, src *sourceState) {
	if src.state == StateIsolated {
		return
	}
	crossed := g.crossedMetrics(source, src)
	if crossed >= 3 {
		g.enterIsolation(src)
		return
	}
	src.state = stateForCrossed(crossed)
}

func (g *PortScanDiversityGate) enterIsolation(src *sourceState) {
	span := g.bounds.QuarantineSpan
	if span > g.bounds.MaxQuarantine {
		span = g.bounds.MaxQuarantine
	}
	src.state = StateIsolated
	src.isolationUntil = addSaturated(g.currentAt, span)
	g.counts.isolations++
}

func (g *PortScanDiversityGate) resetReleasedProfile(src *sourceState) {
	src.state = StateObserving
	src.isolationUntil = 0
	src.observations = 0
	src.buckets = make(map[int64]*scanBucket)
	src.droppedDest = make(map[string]struct{})
}

func (g *PortScanDiversityGate) profileFor(src string, state *sourceState) SourceProfile {
	ports, ratio, dests := g.metrics(state)
	return SourceProfile{
		Src:            src,
		State:          state.state,
		DistinctPorts:  ports,
		FailureRatio:   ratio,
		DistinctDests:  dests,
		Observations:   state.observations,
		IsolationUntil: state.isolationUntil,
	}
}

type snapshotBucket struct {
	Index        int64    `json:"index"`
	Ports        []int    `json:"ports,omitempty"`
	Destinations []string `json:"destinations,omitempty"`
	Failures     int      `json:"failures"`
	Observations int      `json:"observations"`
}

type snapshotSource struct {
	Src            string           `json:"src"`
	State          string           `json:"state"`
	Observations   int              `json:"observations"`
	IsolationUntil int64            `json:"isolation_until,omitempty"`
	Buckets        []snapshotBucket `json:"buckets,omitempty"`
	DroppedDest    []string         `json:"dropped_destinations,omitempty"`
}

type snapshotCounters struct {
	Events           int `json:"events"`
	Isolations       int `json:"isolations"`
	MinimalResponses int `json:"minimal_responses"`
	Evictions        int `json:"evictions"`
	DestDrops        int `json:"dest_drops"`
	BudgetRejections int `json:"budget_rejections"`
}

type scanSnapshot struct {
	Magic     string           `json:"magic"`
	Version   int              `json:"version"`
	CurrentAt int64            `json:"current_at"`
	Allowed   []string         `json:"allowed,omitempty"`
	Sources   []snapshotSource `json:"sources,omitempty"`
	Counters  snapshotCounters `json:"counters"`
}

// Snapshot exports profiles, allow set and counters at the current logical
// tick.
func (g *PortScanDiversityGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	payload := scanSnapshot{
		Magic:     snapshotMagic,
		Version:   1,
		CurrentAt: g.currentAt,
		Counters: snapshotCounters{
			Events:           g.counts.events,
			Isolations:       g.counts.isolations,
			MinimalResponses: g.counts.minimalResponses,
			Evictions:        g.counts.evictions,
			DestDrops:        g.counts.destDrops,
			BudgetRejections: g.counts.budgetRejections,
		},
	}

	for src := range g.allowed {
		payload.Allowed = append(payload.Allowed, src)
	}
	sort.Strings(payload.Allowed)

	names := make([]string, 0, len(g.sources))
	for src := range g.sources {
		names = append(names, src)
	}
	sort.Strings(names)
	for _, name := range names {
		state := g.sources[name]
		ss := snapshotSource{
			Src:            name,
			State:          state.state,
			Observations:   state.observations,
			IsolationUntil: state.isolationUntil,
		}
		for dst := range state.droppedDest {
			ss.DroppedDest = append(ss.DroppedDest, dst)
		}
		sort.Strings(ss.DroppedDest)

		indexes := make([]int64, 0, len(state.buckets))
		for index := range state.buckets {
			indexes = append(indexes, index)
		}
		sort.Slice(indexes, func(i, j int) bool { return indexes[i] < indexes[j] })
		for _, index := range indexes {
			bucket := state.buckets[index]
			sb := snapshotBucket{
				Index:        index,
				Failures:     bucket.failures,
				Observations: bucket.observations,
			}
			for port := range bucket.ports {
				sb.Ports = append(sb.Ports, port)
			}
			sort.Ints(sb.Ports)
			for dst := range bucket.destinations {
				sb.Destinations = append(sb.Destinations, dst)
			}
			sort.Strings(sb.Destinations)
			ss.Buckets = append(ss.Buckets, sb)
		}
		payload.Sources = append(payload.Sources, ss)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the whole gate state from a snapshot.
func (g *PortScanDiversityGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var payload scanSnapshot
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Magic != snapshotMagic || payload.Version != 1 || payload.CurrentAt < 0 {
		return ErrBadSnapshot
	}
	if payload.Counters.Events < 0 || payload.Counters.Isolations < 0 ||
		payload.Counters.MinimalResponses < 0 || payload.Counters.Evictions < 0 ||
		payload.Counters.DestDrops < 0 || payload.Counters.BudgetRejections < 0 {
		return ErrBadSnapshot
	}

	allowed := make(map[string]struct{}, len(payload.Allowed))
	for _, src := range payload.Allowed {
		if strings.TrimSpace(src) == "" {
			return ErrBadSnapshot
		}
		if _, exists := allowed[src]; exists {
			return ErrBadSnapshot
		}
		allowed[src] = struct{}{}
	}

	sources := make(map[string]*sourceState, len(payload.Sources))
	for _, snap := range payload.Sources {
		if strings.TrimSpace(snap.Src) == "" || snap.Observations < 0 || snap.IsolationUntil < 0 {
			return ErrBadSnapshot
		}
		if _, exists := sources[snap.Src]; exists {
			return ErrBadSnapshot
		}
		switch snap.State {
		case StateObserving, StateSuspicious, StateScanning, StateIsolated:
		default:
			return ErrBadSnapshot
		}

		state := &sourceState{
			state:          snap.State,
			isolationUntil: snap.IsolationUntil,
			observations:   snap.Observations,
			buckets:        make(map[int64]*scanBucket, len(snap.Buckets)),
			droppedDest:    make(map[string]struct{}, len(snap.DroppedDest)),
		}
		for _, dst := range snap.DroppedDest {
			if strings.TrimSpace(dst) == "" {
				return ErrBadSnapshot
			}
			if _, exists := state.droppedDest[dst]; exists {
				return ErrBadSnapshot
			}
			state.droppedDest[dst] = struct{}{}
		}
		for _, stored := range snap.Buckets {
			if stored.Index < 0 || stored.Failures < 0 || stored.Observations < 0 ||
				stored.Failures > stored.Observations || len(stored.Ports) > maxDestinationPort {
				return ErrBadSnapshot
			}
			if _, exists := state.buckets[stored.Index]; exists {
				return ErrBadSnapshot
			}
			bucket := &scanBucket{
				ports:        make(map[int]struct{}, len(stored.Ports)),
				destinations: make(map[string]struct{}, len(stored.Destinations)),
				failures:     stored.Failures,
				observations: stored.Observations,
			}
			for _, port := range stored.Ports {
				if port < minDestinationPort || port > maxDestinationPort {
					return ErrBadSnapshot
				}
				if _, exists := bucket.ports[port]; exists {
					return ErrBadSnapshot
				}
				bucket.ports[port] = struct{}{}
			}
			for _, dst := range stored.Destinations {
				if strings.TrimSpace(dst) == "" {
					return ErrBadSnapshot
				}
				if _, exists := bucket.destinations[dst]; exists {
					return ErrBadSnapshot
				}
				bucket.destinations[dst] = struct{}{}
			}
			state.buckets[stored.Index] = bucket
		}
		sources[snap.Src] = state
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.currentAt = payload.CurrentAt
	g.allowed = allowed
	g.sources = sources
	g.counts = counters{
		events:           payload.Counters.Events,
		isolations:       payload.Counters.Isolations,
		minimalResponses: payload.Counters.MinimalResponses,
		evictions:        payload.Counters.Evictions,
		destDrops:        payload.Counters.DestDrops,
		budgetRejections: payload.Counters.BudgetRejections,
	}
	return nil
}
