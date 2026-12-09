package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

// Errors reported while recording and evaluating address reputation.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrCapacity        = errors.New("address capacity exhausted")
	ErrNotFound        = errors.New("window not found")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Accepted observation weights.
const (
	MinWeight = 1
	MaxWeight = 3
)

// Config bounds one reputation window set.
type Config struct {
	WindowSlots    int
	MaxAddresses   int
	BlockThreshold int
}

// Observation is one weighted event attributed to an address.
type Observation struct {
	Address string
	Weight  int
}

// Verdict is the decision produced by recording one observation.
type Verdict struct {
	Address     string
	Score       int
	SampleCount int
	Evicted     int
	Allowed     bool
}

// WindowState is the externally visible state of one address window.
type WindowState struct {
	Address     string
	SampleCount int
	Score       int
	Allowed     bool
}

// Stats counts the activity of one window set.
type Stats struct {
	Observations int
	Rejected     int
	Evictions    int
	Resets       int
	Restores     int
	Addresses    int
}

// ReputationWindow keeps a bounded sliding window of weighted observations per
// address and turns the accumulated score into an allow or deny verdict.
type ReputationWindow struct {
	mu      sync.Mutex
	cfg     Config
	windows map[string]*addressWindow
	stats   Stats
}

// addressWindow is one address history and its ring cursor.
type addressWindow struct {
	weights []int
	head    int
	count   int
	score   int
}

// NewReputationWindow builds an empty window set with the given bounds.
func NewReputationWindow(cfg Config) *ReputationWindow {
	initialCapacity := cfg.MaxAddresses
	if initialCapacity < 0 {
		initialCapacity = 0
	}
	if initialCapacity > 8192 {
		initialCapacity = 8192
	}
	return &ReputationWindow{
		cfg:     cfg,
		windows: make(map[string]*addressWindow, initialCapacity),
	}
}

// Config returns the bounds the window set was built with.
func (w *ReputationWindow) Config() Config {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// Configure replaces the bounds used for subsequent observations.
func (w *ReputationWindow) Configure(cfg Config) error {
	if !validConfig(cfg) {
		return ErrInvalidArgument
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if cfg.MaxAddresses < len(w.windows) {
		return ErrInvalidArgument
	}

	if cfg.WindowSlots != w.cfg.WindowSlots {
		next := make(map[string]*addressWindow, len(w.windows))
		for address, old := range w.windows {
			updated, dropped := resizeAddressWindow(old, cfg.WindowSlots)
			next[address] = updated
			w.stats.Evictions += dropped
		}
		w.windows = next
	}
	w.cfg = cfg
	return nil
}

// Observe records one weighted event and returns the resulting verdict.
func (w *ReputationWindow) Observe(obs Observation) (Verdict, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !validConfig(w.cfg) || strings.TrimSpace(obs.Address) == "" || obs.Weight < MinWeight || obs.Weight > MaxWeight {
		w.stats.Rejected++
		return Verdict{}, ErrInvalidArgument
	}

	window, ok := w.windows[obs.Address]
	if !ok {
		if len(w.windows) >= w.cfg.MaxAddresses {
			w.stats.Rejected++
			return Verdict{}, ErrCapacity
		}
		window = &addressWindow{weights: make([]int, w.cfg.WindowSlots)}
		w.windows[obs.Address] = window
	}

	evicted := window.push(obs.Weight)
	w.stats.Observations++
	if evicted != 0 {
		w.stats.Evictions++
	}

	return Verdict{
		Address:     obs.Address,
		Score:       window.score,
		SampleCount: window.count,
		Evicted:     evicted,
		Allowed:     window.score < w.cfg.BlockThreshold,
	}, nil
}

// Score returns the accumulated score of one address.
func (w *ReputationWindow) Score(address string) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if window, ok := w.windows[address]; ok {
		return window.score, nil
	}
	return 0, nil
}

// Allow reports whether one address is currently below the blocking
// threshold.
func (w *ReputationWindow) Allow(address string) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if !validConfig(w.cfg) {
		return false, ErrInvalidArgument
	}
	if window, ok := w.windows[address]; ok {
		return window.score < w.cfg.BlockThreshold, nil
	}
	return true, nil
}

// Window reports the visible state of one address window.
func (w *ReputationWindow) Window(address string) (WindowState, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()

	window, ok := w.windows[address]
	if !ok {
		return WindowState{}, false
	}
	return WindowState{
		Address:     address,
		SampleCount: window.count,
		Score:       window.score,
		Allowed:     window.score < w.cfg.BlockThreshold,
	}, true
}

// Slide removes the oldest sample of one address window and returns the score
// left behind.
func (w *ReputationWindow) Slide(address string) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	window, ok := w.windows[address]
	if !ok {
		return 0, ErrNotFound
	}
	if _, evicted := window.pop(); evicted {
		w.stats.Evictions++
	}
	return window.score, nil
}

// Reset forgets one address history.
func (w *ReputationWindow) Reset(address string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if _, ok := w.windows[address]; !ok {
		return nil
	}
	delete(w.windows, address)
	w.stats.Resets++
	return nil
}

// Sweep drops address windows that no longer hold any sample.
func (w *ReputationWindow) Sweep() (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	removed := 0
	for address, window := range w.windows {
		if window.count == 0 {
			delete(w.windows, address)
			removed++
		}
	}
	return removed, nil
}

// Stats reports the counters of the window set.
func (w *ReputationWindow) Stats() Stats {
	w.mu.Lock()
	defer w.mu.Unlock()
	stats := w.stats
	stats.Addresses = len(w.windows)
	return stats
}

// Snapshot exports the whole window set, including ring order and counters.
func (w *ReputationWindow) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	addresses := make([]string, 0, len(w.windows))
	for address := range w.windows {
		addresses = append(addresses, address)
	}
	sort.Strings(addresses)

	snapshot := windowSnapshot{
		Config:  w.cfg,
		Windows: make([]addressWindowSnapshot, 0, len(addresses)),
		Stats:   w.stats,
	}
	snapshot.Stats.Addresses = len(w.windows)
	for _, address := range addresses {
		window := w.windows[address]
		snapshot.Windows = append(snapshot.Windows, addressWindowSnapshot{
			Address: address,
			Weights: append([]int(nil), window.weights...),
			Head:    window.head,
			Count:   window.count,
			Score:   window.score,
		})
	}
	return marshalWindowSnapshot(snapshot)
}

// Restore replaces the whole window set with a snapshot.
func (w *ReputationWindow) Restore(data []byte) error {
	var snapshot windowSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if !validConfig(snapshot.Config) || snapshot.Stats.Observations < 0 ||
		snapshot.Stats.Rejected < 0 || snapshot.Stats.Evictions < 0 ||
		snapshot.Stats.Resets < 0 || snapshot.Stats.Restores < 0 ||
		snapshot.Stats.Addresses != len(snapshot.Windows) ||
		len(snapshot.Windows) > snapshot.Config.MaxAddresses {
		return ErrBadSnapshot
	}

	windows := make(map[string]*addressWindow, len(snapshot.Windows))
	for _, item := range snapshot.Windows {
		window, ok := restoreAddressWindow(item, snapshot.Config.WindowSlots)
		if !ok || strings.TrimSpace(item.Address) == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := windows[item.Address]; duplicate {
			return ErrBadSnapshot
		}
		windows[item.Address] = window
	}

	stats := snapshot.Stats
	stats.Addresses = len(windows)
	stats.Restores++

	w.mu.Lock()
	defer w.mu.Unlock()
	w.cfg = snapshot.Config
	w.windows = windows
	w.stats = stats
	return nil
}

// windowSnapshot is the serialized form written by Snapshot.
type windowSnapshot struct {
	Config  Config
	Windows []addressWindowSnapshot
	Stats   Stats
}

// addressWindowSnapshot is the serialized form of one address window.
type addressWindowSnapshot struct {
	Address string
	Weights []int
	Head    int
	Count   int
	Score   int
}

// marshalWindowSnapshot encodes a window snapshot.
func marshalWindowSnapshot(snap windowSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

func validConfig(cfg Config) bool {
	return cfg.WindowSlots > 0 && cfg.MaxAddresses > 0 && cfg.BlockThreshold > 0
}

func (window *addressWindow) push(weight int) int {
	slots := len(window.weights)
	if window.count == slots {
		oldest := window.weights[window.head]
		window.score += weight - oldest
		window.weights[window.head] = weight
		window.head = (window.head + 1) % slots
		return oldest
	}

	window.weights[window.head] = weight
	window.head = (window.head + 1) % slots
	window.count++
	window.score += weight
	return 0
}

func (window *addressWindow) pop() (int, bool) {
	if window.count == 0 {
		return 0, false
	}
	slots := len(window.weights)
	oldest := (window.head - window.count + slots) % slots
	weight := window.weights[oldest]
	window.weights[oldest] = 0
	window.count--
	window.score -= weight
	return weight, true
}

func resizeAddressWindow(window *addressWindow, slots int) (*addressWindow, int) {
	if len(window.weights) == slots {
		return window, 0
	}

	start := 0
	dropped := 0
	if window.count > slots {
		start = window.count - slots
		dropped = start
	}
	kept := window.count - start
	resized := &addressWindow{weights: make([]int, slots), count: kept}
	oldSlots := len(window.weights)
	for i := 0; i < kept; i++ {
		oldest := (window.head - window.count + oldSlots) % oldSlots
		weight := window.weights[(oldest+start+i)%oldSlots]
		resized.weights[i] = weight
		resized.score += weight
	}
	resized.head = kept % slots
	return resized, dropped
}

func restoreAddressWindow(snapshot addressWindowSnapshot, slots int) (*addressWindow, bool) {
	if len(snapshot.Weights) != slots || snapshot.Head < 0 || snapshot.Head >= slots ||
		snapshot.Count < 0 || snapshot.Count > slots {
		return nil, false
	}

	window := &addressWindow{
		weights: append([]int(nil), snapshot.Weights...),
		head:    snapshot.Head,
		count:   snapshot.Count,
		score:   0,
	}
	oldest := (snapshot.Head - snapshot.Count + slots) % slots
	for i := 0; i < slots; i++ {
		weight := snapshot.Weights[i]
		if weight < 0 || weight > MaxWeight {
			return nil, false
		}
		live := snapshot.Count > 0 && (i-oldest+slots)%slots < snapshot.Count
		if live {
			if weight < MinWeight {
				return nil, false
			}
			window.score += weight
		} else if weight != 0 {
			return nil, false
		}
	}
	if window.score != snapshot.Score {
		return nil, false
	}
	return window, true
}
