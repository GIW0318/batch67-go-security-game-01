package task

import (
	"container/list"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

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

	snapshotMagic   = "mac-learning-flood-gate:snapshot"
	snapshotVersion = 1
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

type portRuntime struct {
	port           int
	state          string
	penalties      int
	learnedWindow  int
	frozenUntil    int64
	observingUntil int64
	permanent      bool
	alert          bool
}

type snapshotPayload struct {
	Magic   string       `json:"magic"`
	Version int          `json:"version"`
	Config  FloodConfig  `json:"config"`
	Entries []TableEntry `json:"entries"`
	LRU     []string     `json:"lru"`
	Ports   []PortStatus `json:"ports"`
	Stats   FloodStats   `json:"stats"`
}

// MacLearningFloodGate learns source addresses per port, freezes ports that
// exceed their learning quota and restricts unknown-destination flooding.
type MacLearningFloodGate struct {
	mu        sync.Mutex
	cfg       FloodConfig
	authPorts map[int]bool
	entries   map[string]*TableEntry
	lru       *list.List
	lruElem   map[string]*list.Element
	ports     map[int]*portRuntime
	stats     FloodStats
}

// NewMacLearningFloodGate validates the configuration and builds the gate.
func NewMacLearningFloodGate(cfg FloodConfig) (*MacLearningFloodGate, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	gate := &MacLearningFloodGate{
		cfg:       cfg,
		authPorts: make(map[int]bool, len(cfg.AuthenticatedPorts)),
		entries:   make(map[string]*TableEntry),
		lru:       list.New(),
		lruElem:   make(map[string]*list.Element),
		ports:     make(map[int]*portRuntime, cfg.PortCount),
	}
	for _, port := range cfg.AuthenticatedPorts {
		gate.authPorts[port] = true
	}
	for port := 1; port <= cfg.PortCount; port++ {
		gate.ports[port] = &portRuntime{port: port, state: PortNormal}
	}
	return gate, nil
}

func validateConfig(cfg FloodConfig) error {
	if cfg.PortCount <= 0 {
		return fmt.Errorf("%w: PortCount must be positive, got %d", ErrInvalidConfig, cfg.PortCount)
	}
	if cfg.UplinkPort < 1 || cfg.UplinkPort > cfg.PortCount {
		return fmt.Errorf("%w: UplinkPort %d outside valid range 1..%d", ErrInvalidConfig, cfg.UplinkPort, cfg.PortCount)
	}
	if cfg.MaxEntries <= 0 {
		return fmt.Errorf("%w: MaxEntries must be positive, got %d", ErrInvalidConfig, cfg.MaxEntries)
	}
	if cfg.MaxLearnPerPort <= 0 {
		return fmt.Errorf("%w: MaxLearnPerPort must be positive, got %d", ErrInvalidConfig, cfg.MaxLearnPerPort)
	}
	if cfg.TableHighWaterPermille < 0 || cfg.TableHighWaterPermille > 1000 {
		return fmt.Errorf("%w: TableHighWaterPermille must be in 0..1000, got %d", ErrInvalidConfig, cfg.TableHighWaterPermille)
	}
	if cfg.FreezeBaseMs <= 0 {
		return fmt.Errorf("%w: FreezeBaseMs must be positive, got %d", ErrInvalidConfig, cfg.FreezeBaseMs)
	}
	if cfg.FreezeMaxMs < cfg.FreezeBaseMs {
		return fmt.Errorf("%w: FreezeMaxMs %d must be >= FreezeBaseMs %d", ErrInvalidConfig, cfg.FreezeMaxMs, cfg.FreezeBaseMs)
	}
	if cfg.ObservingMs < 0 {
		return fmt.Errorf("%w: ObservingMs must be non-negative, got %d", ErrInvalidConfig, cfg.ObservingMs)
	}
	if cfg.MaxPenalties <= 0 {
		return fmt.Errorf("%w: MaxPenalties must be positive, got %d", ErrInvalidConfig, cfg.MaxPenalties)
	}
	for _, port := range cfg.AuthenticatedPorts {
		if port < 1 || port > cfg.PortCount {
			return fmt.Errorf("%w: AuthenticatedPort %d outside valid range 1..%d", ErrInvalidConfig, port, cfg.PortCount)
		}
	}
	return nil
}

func canonicalMAC(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", fmt.Errorf("%w: empty mac address", ErrInvalidMAC)
	}

	var groups []string
	switch {
	case strings.ContainsAny(value, ":-"):
		groups = strings.FieldsFunc(value, func(r rune) bool { return r == ':' || r == '-' })
	case strings.Contains(value, "."):
		parts := strings.Split(value, ".")
		if len(parts) != 3 {
			return "", fmt.Errorf("%w: %q", ErrInvalidMAC, raw)
		}
		for _, part := range parts {
			if len(part) != 4 {
				return "", fmt.Errorf("%w: %q", ErrInvalidMAC, raw)
			}
			group, err := strconv.ParseUint(part, 16, 16)
			if err != nil {
				return "", fmt.Errorf("%w: %q", ErrInvalidMAC, raw)
			}
			groups = append(groups, fmt.Sprintf("%02x", byte(group>>8)), fmt.Sprintf("%02x", byte(group)))
		}
	default:
		if len(value) != 12 {
			return "", fmt.Errorf("%w: %q", ErrInvalidMAC, raw)
		}
		if _, err := strconv.ParseUint(value, 16, 48); err != nil {
			return "", fmt.Errorf("%w: %q", ErrInvalidMAC, raw)
		}
		for i := 0; i < 12; i += 2 {
			groups = append(groups, value[i:i+2])
		}
	}

	if len(groups) != 6 {
		return "", fmt.Errorf("%w: %q", ErrInvalidMAC, raw)
	}
	macBytes := make([]byte, 6)
	for index, group := range groups {
		if len(group) == 0 || len(group) > 2 {
			return "", fmt.Errorf("%w: %q", ErrInvalidMAC, raw)
		}
		parsed, err := strconv.ParseUint(group, 16, 8)
		if err != nil {
			return "", fmt.Errorf("%w: %q", ErrInvalidMAC, raw)
		}
		macBytes[index] = byte(parsed)
	}
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x",
		macBytes[0], macBytes[1], macBytes[2], macBytes[3], macBytes[4], macBytes[5]), nil
}

func (g *MacLearningFloodGate) watermarkLocked() int {
	return g.cfg.MaxEntries * g.cfg.TableHighWaterPermille / 1000
}

func (g *MacLearningFloodGate) freezeDuration(penalties int) int64 {
	duration := g.cfg.FreezeBaseMs
	for step := 1; step < penalties; step++ {
		if duration >= g.cfg.FreezeMaxMs/2+1 {
			return g.cfg.FreezeMaxMs
		}
		duration *= 2
		if duration >= g.cfg.FreezeMaxMs {
			return g.cfg.FreezeMaxMs
		}
	}
	return duration
}

// AddStaticEntry binds a source address permanently to a port.
func (g *MacLearningFloodGate) AddStaticEntry(mac string, port int) error {
	return g.addProtectedEntry(mac, port, KindStatic)
}

// AddAuthenticatedEntry binds an authenticated source address to a port.
func (g *MacLearningFloodGate) AddAuthenticatedEntry(mac string, port int) error {
	return g.addProtectedEntry(mac, port, KindAuthenticated)
}

func (g *MacLearningFloodGate) addProtectedEntry(rawMAC string, port int, kind string) error {
	mac, err := canonicalMAC(rawMAC)
	if err != nil {
		return err
	}
	if port < 1 || port > g.cfg.PortCount {
		return fmt.Errorf("%w: port %d", ErrInvalidPort, port)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if existing, ok := g.entries[mac]; ok {
		if existing.Kind == kind && existing.Port == port {
			return nil
		}
		return fmt.Errorf("%w: mac %s already bound to port %d with kind %s", ErrMacConflict, mac, existing.Port, existing.Kind)
	}

	for len(g.entries) >= g.cfg.MaxEntries {
		if !g.evictOldestDynamicLocked() {
			break
		}
	}

	g.entries[mac] = &TableEntry{MAC: mac, Port: port, Kind: kind}
	return nil
}

func (g *MacLearningFloodGate) evictOldestDynamicLocked() bool {
	element := g.lru.Back()
	if element == nil {
		return false
	}
	mac := element.Value.(string)
	g.lru.Remove(element)
	delete(g.lruElem, mac)
	delete(g.entries, mac)
	g.stats.Evictions++
	return true
}

func (g *MacLearningFloodGate) applyPenaltyLocked(port *portRuntime, tickMs int64) {
	g.stats.Penalties++
	port.penalties++
	if port.penalties >= g.cfg.MaxPenalties && !port.permanent {
		port.permanent = true
		port.alert = true
		g.stats.PermanentFreezes++
	}
	port.state = PortFrozen
	port.observingUntil = 0
	port.frozenUntil = tickMs + g.freezeDuration(port.penalties)
}

func (g *MacLearningFloodGate) evaluatePortLocked(port *portRuntime, tickMs int64) {
	if port.permanent {
		port.state = PortFrozen
		return
	}
	switch port.state {
	case PortFrozen:
		if tickMs >= port.frozenUntil {
			port.state = PortObserving
			port.observingUntil = tickMs + g.cfg.ObservingMs
			port.learnedWindow = 0
		}
	case PortObserving:
		if tickMs >= port.observingUntil {
			port.state = PortNormal
			port.observingUntil = 0
			port.learnedWindow = 0
		}
	}
}

// ProcessFrame records learning for a frame and returns its forwarding plan.
func (g *MacLearningFloodGate) ProcessFrame(frame Frame) (FrameResult, error) {
	sourceMAC, err := canonicalMAC(frame.SourceMAC)
	if err != nil {
		return FrameResult{}, fmt.Errorf("%w: invalid source mac: %w", ErrInvalidFrame, err)
	}
	destMAC, err := canonicalMAC(frame.DestMAC)
	if err != nil {
		return FrameResult{}, fmt.Errorf("%w: invalid destination mac: %w", ErrInvalidFrame, err)
	}
	if frame.IngressPort < 1 || frame.IngressPort > g.cfg.PortCount {
		return FrameResult{}, fmt.Errorf("%w: ingress port %d: %w", ErrInvalidFrame, frame.IngressPort, ErrInvalidPort)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.stats.Frames++
	ingress := g.ports[frame.IngressPort]
	g.evaluatePortLocked(ingress, frame.TickMs)

	result := FrameResult{
		SourceMAC:   sourceMAC,
		DestMAC:     destMAC,
		IngressPort: frame.IngressPort,
		State:       ingress.state,
		TableSize:   len(g.entries),
	}

	action, reason := g.learnSourceLocked(sourceMAC, frame, ingress)
	result.Action = action
	result.Reason = reason
	result.State = ingress.state
	result.TableSize = len(g.entries)

	outputs, protected, unknownDest := g.forwardLocked(destMAC, frame.IngressPort, ingress)
	result.OutputPorts = outputs
	result.Protected = protected
	if unknownDest {
		g.stats.Flooded++
	}
	result.TableSize = len(g.entries)
	return result, nil
}

func (g *MacLearningFloodGate) learnSourceLocked(mac string, frame Frame, ingress *portRuntime) (string, string) {
	if entry, ok := g.entries[mac]; ok {
		if entry.Kind == KindDynamic {
			if entry.Port != frame.IngressPort {
				entry.Port = frame.IngressPort
			}
			if element, exists := g.lruElem[mac]; exists {
				g.lru.MoveToFront(element)
			}
		}
		entry.LastSeenTick = frame.TickMs
		g.stats.Refreshed++
		return "refreshed", ""
	}

	switch ingress.state {
	case PortFrozen:
		g.stats.Blocked++
		return "blocked", "port_frozen"
	case PortObserving:
		g.stats.Blocked++
		return "blocked", "port_observing"
	}

	if ingress.learnedWindow >= g.cfg.MaxLearnPerPort {
		g.stats.Blocked++
		g.applyPenaltyLocked(ingress, frame.TickMs)
		return "blocked", "port_limit"
	}

	watermark := g.watermarkLocked()
	if len(g.entries) >= g.cfg.MaxEntries {
		if !g.evictOldestDynamicLocked() {
			g.stats.Blocked++
			g.stats.TableFull++
			return "blocked", "table_full"
		}
	} else if len(g.entries) >= watermark {
		g.stats.Blocked++
		g.applyPenaltyLocked(ingress, frame.TickMs)
		return "blocked", "table_watermark"
	}

	entry := &TableEntry{
		MAC:          mac,
		Port:         frame.IngressPort,
		Kind:         KindDynamic,
		LastSeenTick: frame.TickMs,
	}
	g.entries[mac] = entry
	element := g.lru.PushFront(mac)
	g.lruElem[mac] = element
	ingress.learnedWindow++
	g.stats.Learned++
	return "learned", ""
}

func (g *MacLearningFloodGate) forwardLocked(destMAC string, ingressPort int, ingress *portRuntime) ([]int, bool, bool) {
	if entry, ok := g.entries[destMAC]; ok {
		if entry.Port == ingressPort {
			return []int{}, false, false
		}
		return []int{entry.Port}, false, false
	}

	restricted := ingress.state != PortNormal || len(g.entries) >= g.watermarkLocked()
	allowed := make(map[int]struct{}, g.cfg.PortCount)
	if restricted {
		for port := range g.authPorts {
			allowed[port] = struct{}{}
		}
		allowed[g.cfg.UplinkPort] = struct{}{}
	} else {
		for port := 1; port <= g.cfg.PortCount; port++ {
			allowed[port] = struct{}{}
		}
	}
	delete(allowed, ingressPort)

	ports := make([]int, 0, len(allowed))
	for port := range allowed {
		ports = append(ports, port)
	}
	sort.Ints(ports)
	return ports, restricted, true
}

func (g *MacLearningFloodGate) statusLocked(port *portRuntime) PortStatus {
	return PortStatus{
		Port:           port.port,
		State:          port.state,
		LearnedCount:   port.learnedWindow,
		Penalties:      port.penalties,
		FrozenUntil:    port.frozenUntil,
		ObservingUntil: port.observingUntil,
		Authenticated:  g.authPorts[port.port],
		Permanent:      port.permanent,
		Alert:          port.alert,
	}
}

// PortState returns a detached status for one port.
func (g *MacLearningFloodGate) PortState(port int) (PortStatus, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	runtime, ok := g.ports[port]
	if !ok {
		return PortStatus{}, false
	}
	return g.statusLocked(runtime), true
}

// Lookup returns one table entry by canonical mac address.
func (g *MacLearningFloodGate) Lookup(mac string) (TableEntry, bool) {
	key, err := canonicalMAC(mac)
	if err != nil {
		return TableEntry{}, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	entry, ok := g.entries[key]
	if !ok {
		return TableEntry{}, false
	}
	return *entry, true
}

// TableSize returns the current number of forwarding entries.
func (g *MacLearningFloodGate) TableSize() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.entries)
}

// EvaluatePorts advances frozen and observing ports for the given tick.
func (g *MacLearningFloodGate) EvaluatePorts(tickMs int64) []PortStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	statuses := make([]PortStatus, 0, g.cfg.PortCount)
	for port := 1; port <= g.cfg.PortCount; port++ {
		runtime := g.ports[port]
		g.evaluatePortLocked(runtime, tickMs)
		statuses = append(statuses, g.statusLocked(runtime))
	}
	return statuses
}

// Stats returns cumulative counters plus live table and port gauges.
func (g *MacLearningFloodGate) Stats() FloodStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	stats := g.stats
	stats.TableSize = len(g.entries)
	frozenPorts := 0
	for _, runtime := range g.ports {
		if runtime.state == PortFrozen {
			frozenPorts++
		}
	}
	stats.FrozenPorts = frozenPorts
	return stats
}

// Snapshot serializes the table, port penalties and counters.
func (g *MacLearningFloodGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	payload := snapshotPayload{
		Magic:   snapshotMagic,
		Version: snapshotVersion,
		Config:  g.cfg,
		Stats:   g.stats,
	}
	payload.Entries = make([]TableEntry, 0, len(g.entries))
	for _, entry := range g.entries {
		payload.Entries = append(payload.Entries, *entry)
	}
	payload.LRU = make([]string, 0, g.lru.Len())
	for element := g.lru.Front(); element != nil; element = element.Next() {
		payload.LRU = append(payload.LRU, element.Value.(string))
	}
	payload.Ports = make([]PortStatus, 0, g.cfg.PortCount)
	for port := 1; port <= g.cfg.PortCount; port++ {
		payload.Ports = append(payload.Ports, g.statusLocked(g.ports[port]))
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	g.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("encode snapshot: %w", err)
	}
	return data, nil
}

// Restore reloads the table, penalties and counters from a snapshot.
func (g *MacLearningFloodGate) Restore(data []byte) error {
	if len(strings.TrimSpace(string(data))) == 0 {
		return fmt.Errorf("%w: empty snapshot payload", ErrBadSnapshot)
	}
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: invalid json payload: %v", ErrBadSnapshot, err)
	}
	if payload.Magic != snapshotMagic || payload.Version != snapshotVersion {
		return fmt.Errorf("%w: unrecognized snapshot magic or version", ErrBadSnapshot)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	newEntries := make(map[string]*TableEntry, len(payload.Entries))
	for index := range payload.Entries {
		entry := payload.Entries[index]
		key, err := canonicalMAC(entry.MAC)
		if err != nil {
			return fmt.Errorf("%w: entry mac %q: %v", ErrBadSnapshot, entry.MAC, err)
		}
		if entry.Port < 1 || entry.Port > g.cfg.PortCount {
			return fmt.Errorf("%w: entry mac %s has invalid port %d", ErrBadSnapshot, key, entry.Port)
		}
		if entry.Kind != KindDynamic && entry.Kind != KindStatic && entry.Kind != KindAuthenticated {
			return fmt.Errorf("%w: entry mac %s has unknown kind %q", ErrBadSnapshot, key, entry.Kind)
		}
		if _, duplicated := newEntries[key]; duplicated {
			return fmt.Errorf("%w: duplicate entry mac %s", ErrBadSnapshot, key)
		}
		entry.MAC = key
		stored := entry
		newEntries[key] = &stored
	}

	newPorts := make(map[int]*portRuntime, g.cfg.PortCount)
	seenPorts := make(map[int]bool, g.cfg.PortCount)
	for _, status := range payload.Ports {
		if status.Port < 1 || status.Port > g.cfg.PortCount {
			return fmt.Errorf("%w: persisted port %d out of range", ErrBadSnapshot, status.Port)
		}
		if seenPorts[status.Port] {
			return fmt.Errorf("%w: duplicate persisted port %d", ErrBadSnapshot, status.Port)
		}
		seenPorts[status.Port] = true
		switch status.State {
		case PortNormal, PortFrozen, PortObserving:
		default:
			return fmt.Errorf("%w: port %d has invalid state %q", ErrBadSnapshot, status.Port, status.State)
		}
		if status.Penalties < 0 || status.LearnedCount < 0 {
			return fmt.Errorf("%w: port %d has negative counters", ErrBadSnapshot, status.Port)
		}
		newPorts[status.Port] = &portRuntime{
			port:           status.Port,
			state:          status.State,
			penalties:      status.Penalties,
			learnedWindow:  status.LearnedCount,
			frozenUntil:    status.FrozenUntil,
			observingUntil: status.ObservingUntil,
			permanent:      status.Permanent,
			alert:          status.Alert,
		}
	}
	for port := 1; port <= g.cfg.PortCount; port++ {
		if _, ok := newPorts[port]; !ok {
			newPorts[port] = &portRuntime{port: port, state: PortNormal}
		}
	}

	newLRU := list.New()
	newLRUElements := make(map[string]*list.Element)
	for _, mac := range payload.LRU {
		entry, ok := newEntries[mac]
		if !ok || entry.Kind != KindDynamic {
			continue
		}
		if _, exists := newLRUElements[mac]; exists {
			continue
		}
		newLRUElements[mac] = newLRU.PushBack(mac)
	}
	for mac, entry := range newEntries {
		if entry.Kind == KindDynamic {
			if _, exists := newLRUElements[mac]; !exists {
				newLRUElements[mac] = newLRU.PushFront(mac)
			}
		}
	}

	restoredStats := payload.Stats
	restoredStats.TableSize = len(newEntries)
	frozenPorts := 0
	for _, runtime := range newPorts {
		if runtime.state == PortFrozen {
			frozenPorts++
		}
	}
	restoredStats.FrozenPorts = frozenPorts

	g.entries = newEntries
	g.lru = newLRU
	g.lruElem = newLRUElements
	g.ports = newPorts
	g.stats = restoredStats
	return nil
}
