package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Errors reported while registering moves, settling hits and restoring state.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrMoveExists     = errors.New("move already registered")
	ErrMoveUnknown    = errors.New("move unknown")
	ErrHitOrder       = errors.New("hit sequence out of order")
	ErrBadSnapshot    = errors.New("malformed style snapshot")
)

// StyleConfig carries the per-frame decay, the gain limits, the repeating
// move penalty and the rating thresholds of one style meter.
type StyleConfig struct {
	DecayPerFrame   int
	MaxScore        int
	GainCap         int
	RepeatStep      int
	RepeatFloor     int
	DiversityBonus  int
	DiversityWindow int
	FallLine        int
	FallFrames      int
	Thresholds      []int
}

// StyleResult is the outcome of one score change or frame advance.
type StyleResult struct {
	Score          int
	Rating         int
	Gain           int
	RepeatPenalty  int
	DiversityBonus int
	Promoted       bool
	Demoted        bool
	FallCounter    int
}

// StyleStats reports accepted and rejected actions of one meter.
type StyleStats struct {
	Hits         int
	Rejected     int
	Promotions   int
	Demotions    int
	DamageEvents int
	Frames       int
	Moves        int
}

// StyleRuntimeMetrics is the runtime instrumentation behind the Goal-1
// write-budget acceptance. The counters count committed persistence writes
// and constant settlement steps performed by the real meter.
type StyleRuntimeMetrics struct {
	ScoreWrites  uint64
	HitSettles   uint64
	FrameSettles uint64
}

const (
	comboSnapshotMarker  = "gsb-batch67-combo-style-meter"
	comboSnapshotVersion = 1
	comboMaxInt          = int(^uint(0) >> 1)
	comboCompactHead     = 64
)

// ComboStyleMeter owns the style score, the rating thresholds and the recent
// category order of one fighter. All state transitions are guarded by a single
// mutex so score changes and rating decisions commit atomically.
type ComboStyleMeter struct {
	mu sync.Mutex

	cfg StyleConfig

	// moves binds trimmed move names to their trimmed style category.
	moves map[string]string

	score  int
	rating int

	// frameSequence is the highest accepted hit sequence inside the current
	// frame. It resets whenever a frame advance closes the frame.
	frameSequence int

	lastMove    string
	hasLastMove bool

	// runCategory/runLength describe the current consecutive same-category run
	// used by the repeating-move diminishing rule.
	runCategory string
	runLength   int

	// recentQueue/recentHead/recentCount implement the bounded sliding window
	// of the last DiversityWindow hit categories in amortized constant time.
	recentQueue []string
	recentHead  int
	recentCount map[string]int

	fallCounter int

	stats StyleStats

	// Runtime instrumentation (Goal 1 evidence).
	scoreWrites  uint64
	hitSettles   uint64
	frameSettles uint64
}

// NewComboStyleMeter builds an empty meter with the given configuration.
func NewComboStyleMeter(cfg StyleConfig) *ComboStyleMeter {
	cfg.Thresholds = append([]int(nil), cfg.Thresholds...)
	return &ComboStyleMeter{
		cfg:         cfg,
		moves:       make(map[string]string),
		recentCount: make(map[string]int),
	}
}

// Config returns a defensive copy of the limits the meter was built with.
func (m *ComboStyleMeter) Config() StyleConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg := m.cfg
	cfg.Thresholds = append([]int(nil), m.cfg.Thresholds...)
	return cfg
}

// RegisterMove binds one move name to a style category.
func (m *ComboStyleMeter) RegisterMove(move, category string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	name := strings.TrimSpace(move)
	category = strings.TrimSpace(category)
	if name == "" || category == "" {
		return ErrInvalidRequest
	}
	if _, exists := m.moves[name]; exists {
		return ErrMoveExists
	}
	m.moves[name] = category
	m.stats.Moves++
	return nil
}

// LookupMove returns the category registered for one move.
func (m *ComboStyleMeter) LookupMove(move string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	category, ok := m.moves[strings.TrimSpace(move)]
	return category, ok
}

// Hit settles one successful hit at the given sequence number inside the
// current frame. Sequences within a frame must be strictly increasing; the
// settlement order therefore always matches the hit sequence order.
func (m *ComboStyleMeter) Hit(move string, base, sequence int) (StyleResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	name := strings.TrimSpace(move)
	if name == "" {
		m.stats.Rejected++
		return StyleResult{}, ErrInvalidRequest
	}
	category, registered := m.moves[name]
	if !registered {
		m.stats.Rejected++
		return StyleResult{}, ErrMoveUnknown
	}
	if base <= 0 || sequence <= 0 {
		m.stats.Rejected++
		return StyleResult{}, ErrInvalidRequest
	}
	if sequence <= m.frameSequence {
		m.stats.Rejected++
		return StyleResult{}, ErrHitOrder
	}

	firstEver := m.stats.Hits == 0
	m.stats.Hits++
	m.hitSettles++
	m.frameSequence = sequence

	// Rule 3: each extra consecutive hit of the same category costs one more
	// RepeatStep, and the post-deduction base gain never falls below the floor.
	if m.runCategory == category {
		m.runLength++
	} else {
		m.runCategory = category
		m.runLength = 1
	}
	repeatPenalty := saturatingMul(nonNegative(m.cfg.RepeatStep), m.runLength-1)
	baseGain := base - repeatPenalty
	if floor := nonNegative(m.cfg.RepeatFloor); baseGain < floor {
		baseGain = floor
	}
	if baseGain < 0 {
		baseGain = 0
	}

	// Rule 4: a category absent from the last DiversityWindow hits earns the
	// diversity bonus. The very first hit of a fresh meter never does.
	diversityBonus := 0
	window := m.cfg.DiversityWindow
	if window > 0 && m.cfg.DiversityBonus > 0 && !firstEver && m.recentCount[category] == 0 {
		diversityBonus = nonNegative(m.cfg.DiversityBonus)
	}

	// The cap applies to the repeat-adjusted base plus the diversity bonus.
	gain := saturatingAdd(baseGain, diversityBonus)
	if gain > m.cfg.GainCap {
		gain = m.cfg.GainCap
	}
	if gain < 0 {
		gain = 0
	}

	// Rule 5: one committed score write, clamped to the configured maximum.
	m.commitScoreLocked(saturatingAdd(m.score, gain))

	// Promotion is decided in the same atomic step as the score write. A hit
	// may jump several threshold indices at once.
	promoted := false
	targetRating := ratingForScore(m.cfg.Thresholds, m.score)
	if targetRating > m.rating {
		m.rating = targetRating
		promoted = true
		m.stats.Promotions++
	}

	m.pushRecentLocked(category, window)
	m.lastMove = name
	m.hasLastMove = true

	return StyleResult{
		Score:          m.score,
		Rating:         m.rating,
		Gain:           gain,
		RepeatPenalty:  repeatPenalty,
		DiversityBonus: diversityBonus,
		Promoted:       promoted,
		Demoted:        false,
		FallCounter:    m.fallCounter,
	}, nil
}

// TakeDamage deducts score after an incoming hit and keeps the rating.
func (m *ComboStyleMeter) TakeDamage(amount int) (StyleResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if amount < 0 {
		return StyleResult{}, ErrInvalidRequest
	}
	m.stats.DamageEvents++
	if amount > 0 {
		m.commitScoreLocked(m.score - amount)
	}
	return m.currentResultLocked(false), nil
}

// AdvanceFrame applies decay for the given number of frames and evaluates the
// rating fall line once per frame. Every frame is processed individually so
// decay timing and the fall counter stay aligned even when a large batch of
// frames is advanced in one call (low frame-rate cadence).
func (m *ComboStyleMeter) AdvanceFrame(frames int) (StyleResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if frames < 0 {
		return StyleResult{}, ErrInvalidRequest
	}

	lastDemoted := false
	decay := nonNegative(m.cfg.DecayPerFrame)
	for i := 0; i < frames; i++ {
		m.stats.Frames++
		m.frameSettles++

		m.commitScoreLocked(m.score - decay)

		demoted := false
		if m.score < m.cfg.FallLine {
			m.fallCounter++
			required := m.cfg.FallFrames
			if required <= 0 || m.fallCounter >= required {
				demoted = m.resolveFallLocked()
				m.fallCounter = 0
			}
		} else {
			m.fallCounter = 0
		}
		lastDemoted = demoted

		// The frame boundary opens a new intra-frame sequence space.
		m.frameSequence = 0
	}

	return m.currentResultLocked(lastDemoted), nil
}

// Score returns the current style score.
func (m *ComboStyleMeter) Score() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.score
}

// Rating returns the current rating index.
func (m *ComboStyleMeter) Rating() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rating
}

// RecentMove returns the last move that was settled successfully.
func (m *ComboStyleMeter) RecentMove() (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastMove, m.hasLastMove
}

// Stats reports the accepted and rejected counters of the meter.
func (m *ComboStyleMeter) Stats() StyleStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stats
}

// RuntimeMetrics returns the live write/step counters used by the Goal-1
// runtime acceptance.
func (m *ComboStyleMeter) RuntimeMetrics() StyleRuntimeMetrics {
	m.mu.Lock()
	defer m.mu.Unlock()
	return StyleRuntimeMetrics{
		ScoreWrites:  m.scoreWrites,
		HitSettles:   m.hitSettles,
		FrameSettles: m.frameSettles,
	}
}

// Snapshot exports score, rating, recent category order and fall counters.
func (m *ComboStyleMeter) Snapshot() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	dto := styleSnapshot{
		Marker:        comboSnapshotMarker,
		Version:       comboSnapshotVersion,
		Config:        m.cfg,
		Moves:         cloneStringMap(m.moves),
		Score:         m.score,
		Rating:        m.rating,
		FrameSequence: m.frameSequence,
		LastMove:      m.lastMove,
		HasLastMove:   m.hasLastMove,
		RunCategory:   m.runCategory,
		RunLength:     m.runLength,
		RecentCats:    m.activeRecentLocked(),
		FallCounter:   m.fallCounter,
		Stats:         m.stats,
	}
	data, err := json.MarshalIndent(dto, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode combo style snapshot: %w", err)
	}
	return data, nil
}

// Restore replaces the whole meter state from a snapshot. Any malformed or
// unrecognised payload returns ErrBadSnapshot without touching live state.
func (m *ComboStyleMeter) Restore(data []byte) error {
	if len(strings.TrimSpace(string(data))) == 0 {
		return ErrBadSnapshot
	}
	var dto styleSnapshot
	if err := json.Unmarshal(data, &dto); err != nil {
		return ErrBadSnapshot
	}
	if dto.Marker != comboSnapshotMarker || dto.Version != comboSnapshotVersion || dto.Moves == nil {
		return ErrBadSnapshot
	}
	if dto.Score < 0 || dto.Rating < 0 || dto.FallCounter < 0 || dto.RunLength < 0 ||
		dto.FrameSequence < 0 ||
		dto.Stats.Hits < 0 || dto.Stats.Rejected < 0 || dto.Stats.Promotions < 0 ||
		dto.Stats.Demotions < 0 || dto.Stats.DamageEvents < 0 || dto.Stats.Frames < 0 ||
		dto.Stats.Moves < 0 || dto.Stats.Moves != len(dto.Moves) {
		return ErrBadSnapshot
	}
	if len(m.cfg.Thresholds) == 0 {
		if dto.Rating != 0 {
			return ErrBadSnapshot
		}
	} else if dto.Rating >= len(m.cfg.Thresholds) {
		return ErrBadSnapshot
	}

	recent := append([]string(nil), dto.RecentCats...)
	counts := make(map[string]int, len(recent))
	for _, category := range recent {
		counts[category]++
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	m.moves = cloneStringMap(dto.Moves)
	m.score = dto.Score
	m.rating = dto.Rating
	m.frameSequence = dto.FrameSequence
	m.lastMove = dto.LastMove
	m.hasLastMove = dto.HasLastMove
	m.runCategory = dto.RunCategory
	m.runLength = dto.RunLength
	m.recentQueue = recent
	m.recentHead = 0
	m.recentCount = counts
	m.fallCounter = dto.FallCounter
	m.stats = dto.Stats
	return nil
}

// commitScoreLocked is the single persistence point for the score. Every
// settlement path writes the score exactly once through this helper.
func (m *ComboStyleMeter) commitScoreLocked(candidate int) {
	if candidate < 0 {
		candidate = 0
	}
	if m.cfg.MaxScore > 0 && candidate > m.cfg.MaxScore {
		candidate = m.cfg.MaxScore
	}
	if m.cfg.MaxScore <= 0 {
		candidate = 0
	}
	m.score = candidate
	m.scoreWrites++
}

// resolveFallLocked applies the sustained-fall resolution: the rating drops to
// the highest tier whose threshold the current score still reaches. Score is
// never cleared and the recent category order is untouched.
func (m *ComboStyleMeter) resolveFallLocked() bool {
	target := ratingForScore(m.cfg.Thresholds, m.score)
	if target < m.rating {
		m.rating = target
		m.stats.Demotions++
		return true
	}
	return false
}

func (m *ComboStyleMeter) currentResultLocked(demoted bool) StyleResult {
	return StyleResult{
		Score:       m.score,
		Rating:      m.rating,
		Promoted:    false,
		Demoted:     demoted,
		FallCounter: m.fallCounter,
	}
}

// pushRecentLocked appends one settled category to the bounded diversity
// window and evicts the oldest entry when the window is full.
func (m *ComboStyleMeter) pushRecentLocked(category string, window int) {
	if window <= 0 {
		return
	}
	m.recentQueue = append(m.recentQueue, category)
	m.recentCount[category]++

	if len(m.recentQueue)-m.recentHead > window {
		oldest := m.recentQueue[m.recentHead]
		m.recentHead++
		m.recentCount[oldest]--
		if m.recentCount[oldest] <= 0 {
			delete(m.recentCount, oldest)
		}
	}

	if m.recentHead >= comboCompactHead {
		m.recentQueue = append([]string(nil), m.recentQueue[m.recentHead:]...)
		m.recentHead = 0
	}
}

func (m *ComboStyleMeter) activeRecentLocked() []string {
	if m.recentHead == 0 {
		return append([]string(nil), m.recentQueue...)
	}
	return append([]string(nil), m.recentQueue[m.recentHead:]...)
}

// ratingForScore returns the index of the highest threshold not above score.
func ratingForScore(thresholds []int, score int) int {
	rating := 0
	for index, threshold := range thresholds {
		if threshold <= score && index > rating {
			rating = index
		}
	}
	return rating
}

func nonNegative(value int) int {
	if value < 0 {
		return 0
	}
	return value
}

func saturatingAdd(left, right int) int {
	if right > comboMaxInt-left {
		return comboMaxInt
	}
	return left + right
}

func saturatingMul(left, right int) int {
	if left <= 0 || right <= 0 {
		return 0
	}
	if left > comboMaxInt/right {
		return comboMaxInt
	}
	return left * right
}

func cloneStringMap(source map[string]string) map[string]string {
	cloned := make(map[string]string, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}

// styleSnapshot is the versioned on-disk/bytes representation of a meter.
type styleSnapshot struct {
	Marker        string            `json:"marker"`
	Version       int               `json:"version"`
	Config        StyleConfig       `json:"config"`
	Moves         map[string]string `json:"moves"`
	Score         int               `json:"score"`
	Rating        int               `json:"rating"`
	FrameSequence int               `json:"frameSequence"`
	LastMove      string            `json:"lastMove"`
	HasLastMove   bool              `json:"hasLastMove"`
	RunCategory   string            `json:"runCategory"`
	RunLength     int               `json:"runLength"`
	RecentCats    []string          `json:"recentCats"`
	FallCounter   int               `json:"fallCounter"`
	Stats         StyleStats        `json:"stats"`
}
