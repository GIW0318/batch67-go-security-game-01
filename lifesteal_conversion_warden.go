package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering actors, settling damage and restoring
// conversion state.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrActorExists    = errors.New("actor already registered")
	ErrActorUnknown   = errors.New("actor unknown")
	ErrSourceExists   = errors.New("source already registered")
	ErrSourceUnknown  = errors.New("source unknown")
	ErrEventOrder     = errors.New("damage event sequence out of order")
	ErrBadSnapshot    = errors.New("malformed lifesteal snapshot")
)

// LifestealConfig carries the healing caps and the per-second window of one
// conversion rule.
type LifestealConfig struct {
	PerHitCap           int
	PerSecondCap        int
	WindowFrames        int
	MaxReductionPercent int
}

// DamageEvent is one settled damage instance that asks for lifesteal.
type DamageEvent struct {
	EventID    string
	AttackerID string
	SourceID   string
	TargetID   string
	Amount     int
	Shielded   int
	LifeBefore int
	Sequence   int
}

// LifestealResult is the conversion outcome of one damage event.
type LifestealResult struct {
	EventID   string
	Base      int
	Converted int
	Reduced   int
	Applied   int
	Dropped   int
	Healing   int
	Immune    bool
}

// LifestealStats reports accepted and rejected damage events.
type LifestealStats struct {
	Events        int
	Applied       int
	Dropped       int
	TotalHealing  int
	Duplicates    int
	Immune        int
	Rejected      int
	Frames        int
	WindowApplied int
}

// actorRecord is the mutable health pool of one lifesteal beneficiary.
type actorRecord struct {
	MaxHealth int
	Health    int
	Reduction int
}

// sourceRecord carries the lifesteal coefficient of one damage source.
type sourceRecord struct {
	RatePercent int
}

// snapshotVersion gates the JSON snapshot format.
const snapshotVersion = 1

// snapshotData is the serializable whole-state envelope.
type snapshotData struct {
	Version      int                        `json:"version"`
	Config       LifestealConfig            `json:"config"`
	LastSequence int                        `json:"last_sequence"`
	Actors       map[string]actorSnapshot   `json:"actors"`
	Sources      map[string]sourceSnapshot  `json:"sources"`
	Immune       map[string]bool            `json:"immune"`
	Results      map[string]LifestealResult `json:"results"`
	Stats        LifestealStats             `json:"stats"`
}

type actorSnapshot struct {
	MaxHealth int `json:"max_health"`
	Health    int `json:"health"`
	Reduction int `json:"reduction"`
}

type sourceSnapshot struct {
	RatePercent int `json:"rate_percent"`
}

// LifestealConversionWarden owns actor health, source coefficients and the
// per-second healing budget. All exported methods are safe for concurrent
// use; every state transition is a single constant-time critical section.
type LifestealConversionWarden struct {
	mu sync.Mutex

	cfg LifestealConfig

	actors  map[string]*actorRecord
	sources map[string]*sourceRecord
	immune  map[string]bool
	results map[string]LifestealResult

	lastSequence int

	// settleSteps is a runtime phase counter used by the step-budget
	// verification: each distinct settled event contributes exactly two
	// constant steps (conversion planning + write commit). It is only read
	// by the white-box trace test.
	settleSteps uint64

	stats LifestealStats
}

// NewLifestealConversionWarden builds an empty warden with the given limits.
func NewLifestealConversionWarden(cfg LifestealConfig) *LifestealConversionWarden {
	return &LifestealConversionWarden{
		cfg:     cfg,
		actors:  make(map[string]*actorRecord),
		sources: make(map[string]*sourceRecord),
		immune:  make(map[string]bool),
		results: make(map[string]LifestealResult),
	}
}

// Config returns the limits the warden was built with.
func (w *LifestealConversionWarden) Config() LifestealConfig {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// RegisterActor adds one health pool that can receive lifesteal healing. The
// pool starts at full health.
func (w *LifestealConversionWarden) RegisterActor(actorID string, maxHealth int) error {
	if actorID == "" || maxHealth <= 0 {
		return ErrInvalidRequest
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, exists := w.actors[actorID]; exists {
		return ErrActorExists
	}
	w.actors[actorID] = &actorRecord{MaxHealth: maxHealth, Health: maxHealth}
	return nil
}

// SetHealth sets the current health of one actor.
func (w *LifestealConversionWarden) SetHealth(actorID string, current int) error {
	if current < 0 {
		return ErrInvalidRequest
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	actor, ok := w.actors[actorID]
	if !ok {
		return ErrActorUnknown
	}
	if current > actor.MaxHealth {
		return ErrInvalidRequest
	}
	actor.Health = current
	return nil
}

// Health returns the current health of one actor.
func (w *LifestealConversionWarden) Health(actorID string) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	actor, ok := w.actors[actorID]
	if !ok {
		return 0, ErrActorUnknown
	}
	return actor.Health, nil
}

// RegisterSource adds one damage source with its lifesteal percentage.
func (w *LifestealConversionWarden) RegisterSource(sourceID string, ratePercent int) error {
	if sourceID == "" || ratePercent < 0 || ratePercent > 100 {
		return ErrInvalidRequest
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, exists := w.sources[sourceID]; exists {
		return ErrSourceExists
	}
	w.sources[sourceID] = &sourceRecord{RatePercent: ratePercent}
	return nil
}

// SetHealReduction sets the healing reduction percentage of one actor. The
// effective reduction is later clamped to the configured coefficient floor
// (MaxReductionPercent).
func (w *LifestealConversionWarden) SetHealReduction(actorID string, percent int) error {
	if percent < 0 || percent > 100 {
		return ErrInvalidRequest
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	actor, ok := w.actors[actorID]
	if !ok {
		return ErrActorUnknown
	}
	actor.Reduction = percent
	return nil
}

// SetTargetImmune marks one target as immune to lifesteal healing. Targets do
// not need a registered health pool.
func (w *LifestealConversionWarden) SetTargetImmune(targetID string, immune bool) error {
	if targetID == "" {
		return ErrInvalidRequest
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.immune[targetID] = immune
	return nil
}

// AdvanceFrame advances the conversion clock by frames and rolls every window
// boundary crossed. It returns the number of windows rolled. The used quota of
// a rolled window is discarded (never carried into the next window).
func (w *LifestealConversionWarden) AdvanceFrame(frames int) (int, error) {
	if frames < 0 {
		return 0, ErrInvalidRequest
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	framesPerWindow := w.cfg.WindowFrames
	if framesPerWindow <= 0 {
		framesPerWindow = 1
	}

	oldFrame := w.stats.Frames
	newFrame := oldFrame + frames
	w.stats.Frames = newFrame

	oldWindow := oldFrame / framesPerWindow
	newWindow := newFrame / framesPerWindow
	rolled := newWindow - oldWindow
	if rolled > 0 {
		w.stats.WindowApplied = 0
	}
	return rolled, nil
}

// Stats reports the conversion counters of the warden.
func (w *LifestealConversionWarden) Stats() LifestealStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stats
}

// StepTraceCount reports the runtime phase-step counter used by the
// constant-step budget verification: each distinct settled event contributes
// exactly two constant phases (conversion planning and write commit).
func (w *LifestealConversionWarden) StepTraceCount() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.settleSteps
}

// SettleDamage converts one damage event into healing and writes it to the
// attacker health pool in the same critical section. Every accepted event is
// settled in constant time using incremental window quota; event history is
// never rescanned.
func (w *LifestealConversionWarden) SettleDamage(ev DamageEvent) (LifestealResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.settleLocked(ev)
}

func (w *LifestealConversionWarden) settleLocked(ev DamageEvent) (LifestealResult, error) {
	// Duplicate replays are idempotent: return the exact first outcome and
	// never reconvert, rewrite health or consume quota again.
	if first, ok := w.results[ev.EventID]; ok {
		w.stats.Duplicates++
		return first, nil
	}

	if ev.EventID == "" || ev.Amount <= 0 {
		w.stats.Rejected++
		return LifestealResult{}, ErrInvalidRequest
	}
	source, ok := w.sources[ev.SourceID]
	if !ok {
		w.stats.Rejected++
		return LifestealResult{}, ErrSourceUnknown
	}
	attacker, ok := w.actors[ev.AttackerID]
	if !ok {
		w.stats.Rejected++
		return LifestealResult{}, ErrActorUnknown
	}
	if ev.Sequence <= w.lastSequence {
		w.stats.Rejected++
		return LifestealResult{}, ErrEventOrder
	}

	w.lastSequence = ev.Sequence
	w.stats.Events++

	// Immune targets never receive lifesteal: record the outcome and advance
	// the stream cursor, but touch neither quota nor health.
	if w.immune[ev.TargetID] {
		result := LifestealResult{EventID: ev.EventID, Immune: true}
		w.results[ev.EventID] = result
		w.stats.Immune++
		return result, nil
	}

	// Step 1 (conversion): fixed-length pipeline. The base excludes shield
	// absorption and overkill/overflow so only damage that actually reaches
	// the target health pool is converted.
	w.settleSteps++
	base := eligibleBase(ev)
	converted := percentOf(base, source.RatePercent)

	effectiveReduction := attacker.Reduction
	if effectiveReduction > w.cfg.MaxReductionPercent {
		effectiveReduction = w.cfg.MaxReductionPercent
	}
	if effectiveReduction < 0 {
		effectiveReduction = 0
	}
	if effectiveReduction > 100 {
		effectiveReduction = 100
	}
	reduced := percentOf(converted, 100-effectiveReduction)

	hitCap := w.cfg.PerHitCap
	if hitCap < 0 {
		hitCap = 0
	}
	secondCap := w.cfg.PerSecondCap
	if secondCap < 0 {
		secondCap = 0
	}

	afterHit := minInt(reduced, hitCap)
	windowRemaining := secondCap - w.stats.WindowApplied
	if windowRemaining < 0 {
		windowRemaining = 0
	}
	applied := minInt(afterHit, windowRemaining)
	dropped := reduced - applied

	result := LifestealResult{
		EventID:   ev.EventID,
		Base:      base,
		Converted: converted,
		Reduced:   reduced,
		Applied:   applied,
		Dropped:   dropped,
		Healing:   applied,
		Immune:    false,
	}
	w.results[ev.EventID] = result

	// Step 2 (write): commit the incremental window quota and counters, then
	// write the attacker pool clamped to its maximum. Excess over the window
	// quota was already discarded above and is never deferred to a later
	// window.
	w.settleSteps++
	w.stats.WindowApplied += applied
	w.stats.Applied += applied
	w.stats.TotalHealing += applied
	w.stats.Dropped += dropped

	room := attacker.MaxHealth - attacker.Health
	if room < 0 {
		room = 0
	}
	written := applied
	if written > room {
		written = room
	}
	attacker.Health += written

	return result, nil
}

// Snapshot exports health pools, coefficients, event results and the
// per-second window as a JSON envelope.
func (w *LifestealConversionWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	snap := snapshotData{
		Version:      snapshotVersion,
		Config:       w.cfg,
		LastSequence: w.lastSequence,
		Actors:       make(map[string]actorSnapshot, len(w.actors)),
		Sources:      make(map[string]sourceSnapshot, len(w.sources)),
		Immune:       make(map[string]bool, len(w.immune)),
		Results:      make(map[string]LifestealResult, len(w.results)),
		Stats:        w.stats,
	}
	for id, actor := range w.actors {
		snap.Actors[id] = actorSnapshot{
			MaxHealth: actor.MaxHealth,
			Health:    actor.Health,
			Reduction: actor.Reduction,
		}
	}
	for id, source := range w.sources {
		snap.Sources[id] = sourceSnapshot{RatePercent: source.RatePercent}
	}
	for id, immune := range w.immune {
		snap.Immune[id] = immune
	}
	for id, result := range w.results {
		snap.Results[id] = result
	}

	data, err := json.Marshal(snap)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore replaces the whole warden state from a snapshot. A malformed or
// inconsistent snapshot is rejected with ErrBadSnapshot and leaves the
// current state untouched.
func (w *LifestealConversionWarden) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snap snapshotData
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshot(&snap); err != nil {
		return err
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	w.cfg = snap.Config
	w.lastSequence = snap.LastSequence
	w.stats = snap.Stats
	w.actors = make(map[string]*actorRecord, len(snap.Actors))
	w.sources = make(map[string]*sourceRecord, len(snap.Sources))
	w.immune = make(map[string]bool, len(snap.Immune))
	w.results = make(map[string]LifestealResult, len(snap.Results))

	for id, actor := range snap.Actors {
		w.actors[id] = &actorRecord{
			MaxHealth: actor.MaxHealth,
			Health:    actor.Health,
			Reduction: actor.Reduction,
		}
	}
	for id, source := range snap.Sources {
		w.sources[id] = &sourceRecord{RatePercent: source.RatePercent}
	}
	for id, immune := range snap.Immune {
		w.immune[id] = immune
	}
	for id, result := range snap.Results {
		w.results[id] = result
	}
	return nil
}

func validateSnapshot(snap *snapshotData) error {
	bad := func(reason string) error {
		return fmt.Errorf("%w: %s", ErrBadSnapshot, reason)
	}
	if snap.Version != snapshotVersion {
		return bad("unsupported snapshot version")
	}
	if snap.LastSequence < 0 {
		return bad("negative sequence cursor")
	}
	s := snap.Stats
	if s.Events < 0 || s.Applied < 0 || s.Dropped < 0 || s.TotalHealing < 0 ||
		s.Duplicates < 0 || s.Immune < 0 || s.Rejected < 0 || s.Frames < 0 ||
		s.WindowApplied < 0 {
		return bad("negative stat counter")
	}
	capSeconds := snap.Config.PerSecondCap
	if capSeconds < 0 {
		capSeconds = 0
	}
	if s.WindowApplied > capSeconds {
		return bad("window usage exceeds per-second cap")
	}
	if len(snap.Results) != s.Events {
		return bad("event result count does not match accepted events")
	}
	for id, actor := range snap.Actors {
		if id == "" || actor.MaxHealth <= 0 || actor.Health < 0 ||
			actor.Health > actor.MaxHealth || actor.Reduction < 0 || actor.Reduction > 100 {
			return bad("invalid actor record")
		}
	}
	for id, source := range snap.Sources {
		if id == "" || source.RatePercent < 0 || source.RatePercent > 100 {
			return bad("invalid source record")
		}
	}
	for id := range snap.Immune {
		if id == "" {
			return bad("empty immune target")
		}
	}
	for id, result := range snap.Results {
		if id == "" || result.EventID != id {
			return bad("result key mismatch")
		}
		if result.Base < 0 || result.Converted < 0 || result.Reduced < 0 ||
			result.Applied < 0 || result.Dropped < 0 || result.Healing < 0 {
			return bad("negative result value")
		}
		if result.Reduced != result.Applied+result.Dropped {
			return bad("dropped accounting does not reconcile")
		}
		if result.Converted < result.Reduced || result.Base < result.Converted {
			return bad("conversion stage ordering inconsistent")
		}
	}
	return nil
}

// eligibleBase returns the damage that actually reaches the target health
// pool: incoming damage minus shield absorption, capped by the target's
// remaining life so overkill/overflow is excluded from the lifesteal base.
func eligibleBase(ev DamageEvent) int {
	shielded := ev.Shielded
	if shielded < 0 {
		shielded = 0
	}
	healthDamage := ev.Amount - shielded
	if healthDamage < 0 {
		healthDamage = 0
	}
	lifeBefore := ev.LifeBefore
	if lifeBefore < 0 {
		lifeBefore = 0
	}
	if healthDamage > lifeBefore {
		healthDamage = lifeBefore
	}
	return healthDamage
}

// percentOf returns floor(value*percent/100) without intermediate overflow for
// non-negative values and percent in [0,100].
func percentOf(value, percent int) int {
	if percent <= 0 || value <= 0 {
		return 0
	}
	if percent >= 100 {
		return value
	}
	return (value/100)*percent + ((value%100)*percent)/100
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
