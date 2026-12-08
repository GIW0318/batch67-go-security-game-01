package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"hash/fnv"
	"math"
	"sort"
	"sync"
)

// Errors reported while registering codes, verifying scans and moving the
// sharded records through snapshots.
var (
	ErrInvalidRequest     = errors.New("invalid scan request")
	ErrInvalidCode        = errors.New("invalid code segment or signature")
	ErrCodeExists         = errors.New("code already registered")
	ErrCodeUnknown        = errors.New("code not registered")
	ErrChannelRateLimited = errors.New("channel rate limit exceeded")
	ErrAlertBudget        = errors.New("clone alert budget exhausted")
	ErrInvalidConfig      = errors.New("invalid gate configuration")
	ErrBadSnapshot        = errors.New("malformed gate snapshot")
)

const (
	maxRecordsHardLimit    = 64
	maxChannelRateLimit    = 200
	maxAlertMemory         = 32 << 20
	snapshotMagic          = "anti-counterfeit-first-scan-gate/v1\n"
	estimatedAlertOverhead = 96
	estimatedSiteOverhead  = 24
)

// SiteLocation is the map position of a verification site.
type SiteLocation struct {
	XKM float64
	YKM float64
}

// CounterfeitConfig carries the shard layout, the clone aggregation window
// and the per-code and per-channel budgets.
type CounterfeitConfig struct {
	ShardCount           int
	CloneWindowSeconds   int64
	CloneDistanceKM      float64
	MaxRecordsPerCode    int
	ChannelRateLimit     int
	ChannelWindowSeconds int64
	MaxAlerts            int
	AlertLevelFarKM      float64
	Sites                map[string]SiteLocation
}

// CodeRecord is the registration and first scan state of one code.
type CodeRecord struct {
	Code         string
	CheckSegment string
	Signature    string
	FirstSite    string
	FirstAt      int64
	Scans        int
	Shard        int
}

// ScanRequest is one verification attempt at a site and channel.
type ScanRequest struct {
	Code         string
	CheckSegment string
	Signature    string
	Site         string
	Channel      string
	At           int64
}

// ScanResult is the verdict of one verification attempt.
type ScanResult struct {
	Genuine bool
	First   bool
	Alert   string
	Level   int
	Reason  string
	Scans   int
}

// CloneAlert is the aggregated clone alert of one code.
type CloneAlert struct {
	Code        string
	Sites       []string
	SpanSeconds int64
	Level       int
	DistanceKM  float64
}

// ShardState reports the occupancy of one shard.
type ShardState struct {
	Index  int
	Codes  int
	Scans  int
	Alerts int
}

// CounterfeitStats reports the accumulated counters of the gate.
type CounterfeitStats struct {
	Codes          int
	Scans          int
	FirstScans     int
	Repeats        int
	Alerts         int
	Rejected       int
	Invalid        int
	RateLimited    int
	RecordsDropped int
	AlertsCapped   int
}

type scanEvent struct {
	Site string `json:"site"`
	At   int64  `json:"at"`
}

type codeState struct {
	Code         string
	CheckSegment string
	Signature    string
	FirstSite    string
	FirstAt      int64
	HasFirst     bool
	Scans        int
	Shard        int
	Events       []scanEvent
}

type alertState struct {
	Code        string
	Sites       []string
	SpanSeconds int64
	Level       int
	DistanceKM  float64
}

type channelState struct {
	Bucket int64 `json:"bucket"`
	Count  int   `json:"count"`
}

type snapshotRecord struct {
	Code         string      `json:"code"`
	CheckSegment string      `json:"check_segment"`
	Signature    string      `json:"signature"`
	FirstSite    string      `json:"first_site"`
	FirstAt      int64       `json:"first_at"`
	HasFirst     bool        `json:"has_first"`
	Scans        int         `json:"scans"`
	Shard        int         `json:"shard"`
	Events       []scanEvent `json:"events"`
}

type snapshotAlert struct {
	Code        string   `json:"code"`
	Sites       []string `json:"sites"`
	SpanSeconds int64    `json:"span_seconds"`
	Level       int      `json:"level"`
	DistanceKM  float64  `json:"distance_km"`
}

type snapshotChannel struct {
	Channel string       `json:"channel"`
	State   channelState `json:"state"`
}

type gateSnapshot struct {
	Format   string            `json:"format"`
	Config   CounterfeitConfig `json:"config"`
	Now      int64             `json:"now"`
	Records  []snapshotRecord  `json:"records"`
	Alerts   []snapshotAlert   `json:"alerts"`
	Channels []snapshotChannel `json:"channels"`
	Stats    CounterfeitStats  `json:"stats"`
}

// AntiCounterfeitFirstScanGate owns the sharded code records, the first scan
// markers and the aggregated clone alerts.
type AntiCounterfeitFirstScanGate struct {
	cfg CounterfeitConfig
	mu  sync.Mutex
	now int64

	records    map[string]*codeState
	alerts     map[string]*alertState
	channels   map[string]channelState
	stats      CounterfeitStats
	alertBytes int
}

// NewAntiCounterfeitFirstScanGate builds an empty gate with the given limits.
func NewAntiCounterfeitFirstScanGate(cfg CounterfeitConfig) *AntiCounterfeitFirstScanGate {
	return &AntiCounterfeitFirstScanGate{
		cfg:      cloneConfig(cfg),
		records:  make(map[string]*codeState),
		alerts:   make(map[string]*alertState),
		channels: make(map[string]channelState),
	}
}

// Config returns the limits the gate was built with.
func (g *AntiCounterfeitFirstScanGate) Config() CounterfeitConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return cloneConfig(g.cfg)
}

// SetNow moves the logical clock used for the rate and aggregation windows.
func (g *AntiCounterfeitFirstScanGate) SetNow(now int64) {
	g.mu.Lock()
	g.now = now
	if now >= 0 && g.cfg.ChannelWindowSeconds > 0 {
		currentBucket := now / g.cfg.ChannelWindowSeconds
		for channel, state := range g.channels {
			if state.Bucket < currentBucket {
				delete(g.channels, channel)
			}
		}
	}
	g.mu.Unlock()
}

// RegisterCode adds one code with its check segment and signature.
func (g *AntiCounterfeitFirstScanGate) RegisterCode(code, checkSegment, signature string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.validateConfigLocked(); err != nil {
		return err
	}
	if code == "" || checkSegment == "" || signature == "" {
		return ErrInvalidRequest
	}
	if _, ok := g.records[code]; ok {
		return ErrCodeExists
	}
	g.records[code] = &codeState{
		Code:         code,
		CheckSegment: checkSegment,
		Signature:    signature,
		Shard:        shardFor(code, g.cfg.ShardCount),
	}
	g.stats.Codes++
	return nil
}

// Scan verifies one code and applies the first scan and clone rules.
func (g *AntiCounterfeitFirstScanGate) Scan(req ScanRequest) (ScanResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.validateConfigLocked(); err != nil {
		return ScanResult{}, err
	}
	if req.Code == "" || req.CheckSegment == "" || req.Signature == "" ||
		req.Site == "" || req.Channel == "" || req.At < 0 || req.At > g.now {
		return ScanResult{}, ErrInvalidRequest
	}
	if _, ok := g.cfg.Sites[req.Site]; !ok {
		return ScanResult{}, ErrInvalidRequest
	}

	rec, ok := g.records[req.Code]
	if !ok {
		return ScanResult{}, ErrCodeUnknown
	}
	if rec.CheckSegment != req.CheckSegment || rec.Signature != req.Signature {
		g.stats.Invalid++
		return ScanResult{}, ErrInvalidCode
	}
	if !g.takeChannelTokenLocked(req.Channel, req.At) {
		g.stats.RateLimited++
		return ScanResult{}, ErrChannelRateLimited
	}

	if !rec.HasFirst {
		rec.HasFirst = true
		rec.FirstSite = req.Site
		rec.FirstAt = req.At
		rec.Scans++
		g.stats.Scans++
		g.stats.FirstScans++
		g.appendEventLocked(rec, req.Site, req.At)
		return ScanResult{
			Genuine: true,
			First:   true,
			Reason:  "first-scan",
			Scans:   rec.Scans,
		}, nil
	}

	level, distance, qualifies := g.cloneLevelLocked(rec, req.Site, req.At)
	var alert *alertState
	if qualifies {
		alert = g.alerts[req.Code]
		if alert == nil {
			if len(g.alerts) >= effectiveMaxAlerts(g.cfg) {
				g.stats.Rejected++
				g.stats.AlertsCapped++
				return ScanResult{}, ErrAlertBudget
			}
			cost := estimateAlertBytes(req.Code, rec.FirstSite, req.Site)
			if g.alertBytes+cost > maxAlertMemory {
				g.stats.Rejected++
				g.stats.AlertsCapped++
				return ScanResult{}, ErrAlertBudget
			}
			alert = &alertState{
				Code:        req.Code,
				Sites:       []string{rec.FirstSite},
				SpanSeconds: req.At - rec.FirstAt,
				Level:       level,
				DistanceKM:  distance,
			}
			g.alerts[req.Code] = alert
			g.stats.Alerts++
			g.alertBytes += cost
		}
	} else {
		alert = g.alerts[req.Code]
	}

	if qualifies && alert != nil {
		if !containsString(alert.Sites, req.Site) {
			newCost := estimatedSiteBytes(req.Site)
			if g.alertBytes+newCost > maxAlertMemory {
				g.stats.Rejected++
				g.stats.AlertsCapped++
				return ScanResult{}, ErrAlertBudget
			}
			alert.Sites = append(alert.Sites, req.Site)
			g.alertBytes += newCost
		}
		span := req.At - rec.FirstAt
		if span > alert.SpanSeconds {
			alert.SpanSeconds = span
		}
		if level > alert.Level {
			alert.Level = level
		}
		if distance > alert.DistanceKM {
			alert.DistanceKM = distance
		}
	}

	rec.Scans++
	g.stats.Scans++
	g.stats.Repeats++
	g.appendEventLocked(rec, req.Site, req.At)

	result := ScanResult{
		Alert:  "already-verified",
		Reason: "repeat-scan",
		Scans:  rec.Scans,
	}
	if alert != nil {
		result.Alert = "clone-alert"
		result.Level = alert.Level
		result.Reason = "clone-duplicate"
	}
	return result, nil
}

// CodeState returns the record of one code.
func (g *AntiCounterfeitFirstScanGate) CodeState(code string) (CodeRecord, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	rec, ok := g.records[code]
	if !ok {
		return CodeRecord{}, false
	}
	return CodeRecord{
		Code:         rec.Code,
		CheckSegment: rec.CheckSegment,
		Signature:    rec.Signature,
		FirstSite:    rec.FirstSite,
		FirstAt:      rec.FirstAt,
		Scans:        rec.Scans,
		Shard:        rec.Shard,
	}, true
}

// Alerts returns the aggregated clone alerts ordered by code.
func (g *AntiCounterfeitFirstScanGate) Alerts() []CloneAlert {
	g.mu.Lock()
	defer g.mu.Unlock()

	alerts := make([]CloneAlert, 0, len(g.alerts))
	for _, alert := range g.alerts {
		alerts = append(alerts, cloneAlert(alert))
	}
	sort.Slice(alerts, func(i, j int) bool {
		return alerts[i].Code < alerts[j].Code
	})
	return alerts
}

// AlertFor returns the aggregated alert of one code.
func (g *AntiCounterfeitFirstScanGate) AlertFor(code string) (CloneAlert, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	alert, ok := g.alerts[code]
	if !ok {
		return CloneAlert{}, false
	}
	return cloneAlert(alert), true
}

// Shards returns the occupancy of every shard ordered by index.
func (g *AntiCounterfeitFirstScanGate) Shards() []ShardState {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.cfg.ShardCount <= 0 {
		return nil
	}
	shards := make([]ShardState, g.cfg.ShardCount)
	for i := range shards {
		shards[i].Index = i
	}
	for _, rec := range g.records {
		if rec.Shard < 0 || rec.Shard >= len(shards) {
			continue
		}
		shards[rec.Shard].Codes++
		shards[rec.Shard].Scans += rec.Scans
	}
	for code := range g.alerts {
		rec, ok := g.records[code]
		if !ok || rec.Shard < 0 || rec.Shard >= len(shards) {
			continue
		}
		shards[rec.Shard].Alerts++
	}
	return shards
}

// Stats reports the accumulated counters.
func (g *AntiCounterfeitFirstScanGate) Stats() CounterfeitStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// Snapshot exports the sharded records, first scan markers and alerts.
func (g *AntiCounterfeitFirstScanGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if err := g.validateConfigLocked(); err != nil {
		return nil, err
	}
	doc := gateSnapshot{
		Format: snapshotMagic,
		Config: cloneConfig(g.cfg),
		Now:    g.now,
		Stats:  g.stats,
	}
	doc.Records = make([]snapshotRecord, 0, len(g.records))
	for _, rec := range g.records {
		events := make([]scanEvent, len(rec.Events))
		copy(events, rec.Events)
		doc.Records = append(doc.Records, snapshotRecord{
			Code:         rec.Code,
			CheckSegment: rec.CheckSegment,
			Signature:    rec.Signature,
			FirstSite:    rec.FirstSite,
			FirstAt:      rec.FirstAt,
			HasFirst:     rec.HasFirst,
			Scans:        rec.Scans,
			Shard:        rec.Shard,
			Events:       events,
		})
	}
	sort.Slice(doc.Records, func(i, j int) bool {
		return doc.Records[i].Code < doc.Records[j].Code
	})
	doc.Alerts = make([]snapshotAlert, 0, len(g.alerts))
	for _, alert := range g.alerts {
		sites := make([]string, len(alert.Sites))
		copy(sites, alert.Sites)
		doc.Alerts = append(doc.Alerts, snapshotAlert{
			Code:        alert.Code,
			Sites:       sites,
			SpanSeconds: alert.SpanSeconds,
			Level:       alert.Level,
			DistanceKM:  alert.DistanceKM,
		})
	}
	sort.Slice(doc.Alerts, func(i, j int) bool {
		return doc.Alerts[i].Code < doc.Alerts[j].Code
	})
	doc.Channels = make([]snapshotChannel, 0, len(g.channels))
	for channel, state := range g.channels {
		doc.Channels = append(doc.Channels, snapshotChannel{
			Channel: channel,
			State:   state,
		})
	}
	sort.Slice(doc.Channels, func(i, j int) bool {
		return doc.Channels[i].Channel < doc.Channels[j].Channel
	})

	payload, err := json.Marshal(doc)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	out := make([]byte, 0, len(snapshotMagic)+len(payload))
	out = append(out, snapshotMagic...)
	out = append(out, payload...)
	return out, nil
}

// Restore replaces the whole gate state from a snapshot.
func (g *AntiCounterfeitFirstScanGate) Restore(data []byte) error {
	if len(data) == 0 || !bytes.HasPrefix(data, []byte(snapshotMagic)) {
		return ErrBadSnapshot
	}
	payload := data[len(snapshotMagic):]
	var doc gateSnapshot
	if err := json.Unmarshal(payload, &doc); err != nil {
		return ErrBadSnapshot
	}
	if doc.Format != snapshotMagic {
		return ErrBadSnapshot
	}
	if err := validateConfig(doc.Config); err != nil {
		return ErrBadSnapshot
	}
	cfg := cloneConfig(doc.Config)

	records := make(map[string]*codeState, len(doc.Records))
	for _, sr := range doc.Records {
		if sr.Code == "" || sr.CheckSegment == "" || sr.Signature == "" ||
			sr.Scans < 0 || sr.Shard < 0 || sr.Shard >= cfg.ShardCount {
			return ErrBadSnapshot
		}
		if _, ok := records[sr.Code]; ok {
			return ErrBadSnapshot
		}
		if sr.HasFirst {
			if sr.FirstSite == "" || sr.FirstAt < 0 {
				return ErrBadSnapshot
			}
			if _, ok := cfg.Sites[sr.FirstSite]; !ok {
				return ErrBadSnapshot
			}
		} else if sr.FirstSite != "" || sr.FirstAt != 0 {
			return ErrBadSnapshot
		}
		events := make([]scanEvent, len(sr.Events))
		for i, event := range sr.Events {
			if event.Site == "" || event.At < 0 {
				return ErrBadSnapshot
			}
			if _, ok := cfg.Sites[event.Site]; !ok {
				return ErrBadSnapshot
			}
			events[i] = event
		}
		if len(events) > effectiveMaxRecords(cfg) {
			return ErrBadSnapshot
		}
		records[sr.Code] = &codeState{
			Code:         sr.Code,
			CheckSegment: sr.CheckSegment,
			Signature:    sr.Signature,
			FirstSite:    sr.FirstSite,
			FirstAt:      sr.FirstAt,
			HasFirst:     sr.HasFirst,
			Scans:        sr.Scans,
			Shard:        sr.Shard,
			Events:       events,
		}
	}

	alerts := make(map[string]*alertState, len(doc.Alerts))
	alertBytes := 0
	for _, sa := range doc.Alerts {
		if sa.Code == "" || len(sa.Sites) == 0 || sa.SpanSeconds < 0 ||
			sa.Level < 0 || sa.Level > 3 || sa.DistanceKM < 0 ||
			math.IsNaN(sa.DistanceKM) || math.IsInf(sa.DistanceKM, 0) {
			return ErrBadSnapshot
		}
		rec, ok := records[sa.Code]
		if !ok || !rec.HasFirst {
			return ErrBadSnapshot
		}
		if _, ok := alerts[sa.Code]; ok {
			return ErrBadSnapshot
		}
		if !containsString(sa.Sites, rec.FirstSite) {
			return ErrBadSnapshot
		}
		sites := make([]string, len(sa.Sites))
		alertBytes += estimatedAlertOverhead + len(sa.Code)
		for i, site := range sa.Sites {
			if site == "" {
				return ErrBadSnapshot
			}
			if _, ok := cfg.Sites[site]; !ok {
				return ErrBadSnapshot
			}
			if i > 0 && containsString(sa.Sites[:i], site) {
				return ErrBadSnapshot
			}
			sites[i] = site
			alertBytes += estimatedSiteOverhead + len(site)
		}
		if alertBytes > maxAlertMemory {
			return ErrBadSnapshot
		}
		alerts[sa.Code] = &alertState{
			Code:        sa.Code,
			Sites:       sites,
			SpanSeconds: sa.SpanSeconds,
			Level:       sa.Level,
			DistanceKM:  sa.DistanceKM,
		}
	}

	channels := make(map[string]channelState, len(doc.Channels))
	for _, sc := range doc.Channels {
		if sc.Channel == "" || sc.State.Count < 0 ||
			sc.State.Count > effectiveChannelRate(cfg) || sc.State.Bucket < 0 {
			return ErrBadSnapshot
		}
		if _, ok := channels[sc.Channel]; ok {
			return ErrBadSnapshot
		}
		channels[sc.Channel] = sc.State
	}

	if err := validateStats(doc.Stats, records, alerts); err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	g.cfg = cfg
	g.now = doc.Now
	g.records = records
	g.alerts = alerts
	g.channels = channels
	g.stats = doc.Stats
	g.alertBytes = alertBytes
	g.mu.Unlock()
	return nil
}

func (g *AntiCounterfeitFirstScanGate) validateConfigLocked() error {
	return validateConfig(g.cfg)
}

func validateConfig(cfg CounterfeitConfig) error {
	if cfg.ShardCount <= 0 ||
		cfg.CloneWindowSeconds <= 0 ||
		cfg.MaxRecordsPerCode <= 0 ||
		cfg.ChannelRateLimit <= 0 ||
		cfg.ChannelWindowSeconds <= 0 ||
		cfg.MaxAlerts < 0 ||
		cfg.Sites == nil ||
		math.IsNaN(cfg.CloneDistanceKM) ||
		math.IsInf(cfg.CloneDistanceKM, 0) ||
		cfg.CloneDistanceKM < 0 ||
		math.IsNaN(cfg.AlertLevelFarKM) ||
		math.IsInf(cfg.AlertLevelFarKM, 0) ||
		cfg.AlertLevelFarKM < 0 {
		return ErrInvalidConfig
	}
	for site, loc := range cfg.Sites {
		if site == "" ||
			math.IsNaN(loc.XKM) || math.IsInf(loc.XKM, 0) ||
			math.IsNaN(loc.YKM) || math.IsInf(loc.YKM, 0) {
			return ErrInvalidConfig
		}
	}
	return nil
}

func (g *AntiCounterfeitFirstScanGate) takeChannelTokenLocked(channel string, at int64) bool {
	window := g.cfg.ChannelWindowSeconds
	bucket := at / window
	state, ok := g.channels[channel]
	if !ok || state.Bucket != bucket {
		state = channelState{Bucket: bucket}
	}
	if state.Count >= effectiveChannelRate(g.cfg) {
		g.channels[channel] = state
		return false
	}
	state.Count++
	g.channels[channel] = state
	return true
}

func (g *AntiCounterfeitFirstScanGate) appendEventLocked(rec *codeState, site string, at int64) {
	rec.Events = append(rec.Events, scanEvent{Site: site, At: at})
	limit := effectiveMaxRecords(g.cfg)
	for len(rec.Events) > limit {
		rec.Events = rec.Events[1:]
		g.stats.RecordsDropped++
	}
}

func (g *AntiCounterfeitFirstScanGate) cloneLevelLocked(rec *codeState, site string, at int64) (int, float64, bool) {
	if site == rec.FirstSite || at < rec.FirstAt || at-rec.FirstAt > g.cfg.CloneWindowSeconds {
		return 0, 0, false
	}
	first := g.cfg.Sites[rec.FirstSite]
	current := g.cfg.Sites[site]
	distance := math.Hypot(current.XKM-first.XKM, current.YKM-first.YKM)
	if math.IsInf(distance, 0) {
		distance = math.MaxFloat64
	}
	if distance <= g.cfg.CloneDistanceKM {
		return 0, distance, false
	}
	level := 2
	if distance >= g.cfg.AlertLevelFarKM {
		level = 3
	}
	return level, distance, true
}

func cloneConfig(cfg CounterfeitConfig) CounterfeitConfig {
	out := cfg
	if cfg.Sites == nil {
		return out
	}
	out.Sites = make(map[string]SiteLocation, len(cfg.Sites))
	for site, loc := range cfg.Sites {
		out.Sites[site] = loc
	}
	return out
}

func cloneAlert(alert *alertState) CloneAlert {
	sites := make([]string, len(alert.Sites))
	copy(sites, alert.Sites)
	return CloneAlert{
		Code:        alert.Code,
		Sites:       sites,
		SpanSeconds: alert.SpanSeconds,
		Level:       alert.Level,
		DistanceKM:  alert.DistanceKM,
	}
}

func shardFor(code string, shardCount int) int {
	if shardCount <= 1 {
		return 0
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(code))
	return int(uint64(h.Sum32()) % uint64(shardCount))
}

func effectiveMaxRecords(cfg CounterfeitConfig) int {
	if cfg.MaxRecordsPerCode < maxRecordsHardLimit {
		return cfg.MaxRecordsPerCode
	}
	return maxRecordsHardLimit
}

func effectiveChannelRate(cfg CounterfeitConfig) int {
	if cfg.ChannelRateLimit < maxChannelRateLimit {
		return cfg.ChannelRateLimit
	}
	return maxChannelRateLimit
}

func effectiveMaxAlerts(cfg CounterfeitConfig) int {
	if cfg.MaxAlerts < 0 {
		return 0
	}
	return cfg.MaxAlerts
}

func estimateAlertBytes(code string, firstSite string, site string) int {
	return estimatedAlertOverhead + len(code) +
		estimatedSiteOverhead + len(firstSite) +
		estimatedSiteOverhead + len(site)
}

func estimatedSiteBytes(site string) int {
	return estimatedSiteOverhead + len(site)
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func validateStats(stats CounterfeitStats, records map[string]*codeState, alerts map[string]*alertState) error {
	if stats.Codes < 0 || stats.Scans < 0 || stats.FirstScans < 0 || stats.Repeats < 0 ||
		stats.Alerts < 0 || stats.Rejected < 0 || stats.Invalid < 0 ||
		stats.RateLimited < 0 || stats.RecordsDropped < 0 || stats.AlertsCapped < 0 {
		return ErrBadSnapshot
	}
	if stats.Codes != len(records) || stats.Alerts != len(alerts) {
		return ErrBadSnapshot
	}
	scans, firstScans := 0, 0
	for _, rec := range records {
		scans += rec.Scans
		if rec.HasFirst {
			firstScans++
		}
	}
	if stats.Scans != scans || stats.FirstScans != firstScans ||
		stats.Repeats != stats.Scans-stats.FirstScans {
		return ErrBadSnapshot
	}
	return nil
}
