package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// Errors reported while registering locks, starting sessions and advancing
// tumblers.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrLockExists     = errors.New("lock already registered")
	ErrLockUnknown    = errors.New("lock unknown")
	ErrToolExists     = errors.New("tool already registered")
	ErrToolUnknown    = errors.New("tool unknown")
	ErrSessionActive  = errors.New("lock session already active")
	ErrNoSession      = errors.New("lock session is not active")
	ErrAlreadyOpen    = errors.New("lock already opened")
	ErrToolBroken     = errors.New("tool is broken")
	ErrAttemptOrder   = errors.New("attempt sequence out of order")
	ErrBadSnapshot    = errors.New("malformed lockpick snapshot")
)

// Attempt kinds produced by the deterministic tumbler schedule.
const (
	kindAdvance = "advance"
	kindStuck   = "stuck"
	kindRebound = "rebound"
)

// attemptCycle is the deterministic verdict stream for pick attempts. It is
// a pure function of the attempt sequence, so one adjudication is a single
// table lookup and never walks tumblers or rebuilds history.
var attemptCycle = [8]string{
	kindAdvance, // seq % 8 == 0
	kindAdvance, // 1
	kindStuck,   // 2
	kindAdvance, // 3
	kindRebound, // 4
	kindAdvance, // 5
	kindStuck,   // 6
	kindAdvance, // 7
}

// attemptKind resolves the kind of one attempt in constant time.
func attemptKind(attemptSeq int) string {
	return attemptCycle[((attemptSeq%8)+8)%8]
}

// judgeStepsPerPick is the constant judgment cost of one accepted pick:
// one step to adjudicate the attempt kind and one step to settle it.
const judgeStepsPerPick = 2

// LockpickConfig carries the tool attempt limit and the alert threshold.
type LockpickConfig struct {
	ToolAttemptLimit int
	AlertThreshold   int
}

// PickOutcome is the deterministic result an attempt would have without
// changing any state.
type PickOutcome struct {
	Tumbler    int
	Kind       string
	NextOffset int
	WouldLock  bool
}

// PickResult is the outcome of one applied pick attempt.
type PickResult struct {
	Tumbler  int
	Kind     string
	Offset   int
	Locked   bool
	Unlocked bool
	Wear     int
	Alert    int
	Forced   bool
	Broken   bool
}

// LockpickStats reports accepted and rejected pick actions.
type LockpickStats struct {
	Locks       int
	Tools       int
	Attempts    int
	Advances    int
	Stucks      int
	Rebounds    int
	LocksOpened int
	Breaks      int
	Forced      int
	Rejected    int
}

// lockState tracks one lock. Only the count of locked tumblers and the
// offset of the lowest unlocked tumbler are stored, so settling one pick
// is constant work and locked tumblers are never re-entered into the
// computation.
type lockState struct {
	tumblerCount   int
	requiredOffset int
	locked         int
	offset         int
	alert          int
	opened         bool
	sessionActive  bool
	toolID         string
	lastSeq        int
}

// toolState tracks the accumulated wear of one lockpick tool.
type toolState struct {
	wear   int
	broken bool
}

// LockpickTumblerWarden owns the tumbler order, the tool wear and the alert
// counter of one lockpicking setup.
type LockpickTumblerWarden struct {
	mu         sync.Mutex
	cfg        LockpickConfig
	locks      map[string]*lockState
	tools      map[string]*toolState
	stats      LockpickStats
	judgeSteps int64
}

// NewLockpickTumblerWarden builds an empty warden with the given limits.
func NewLockpickTumblerWarden(cfg LockpickConfig) *LockpickTumblerWarden {
	return &LockpickTumblerWarden{
		cfg:   cfg,
		locks: make(map[string]*lockState),
		tools: make(map[string]*toolState),
	}
}

// Config returns the limits the warden was built with.
func (w *LockpickTumblerWarden) Config() LockpickConfig {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

// JudgeSteps reports the total number of judgment steps spent settling
// accepted pick attempts. Each accepted pick costs a constant number of
// steps, independent of the tumbler count or the picking progress.
func (w *LockpickTumblerWarden) JudgeSteps() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.judgeSteps
}

// validID reports whether the id contains at least one non-blank rune.
func validID(id string) bool {
	for _, r := range id {
		if r != ' ' && r != '\t' && r != '\n' && r != '\r' {
			return true
		}
	}
	return false
}

// RegisterLock adds one lock with its tumbler count and required offset.
func (w *LockpickTumblerWarden) RegisterLock(lockID string, tumblerCount, requiredOffset int) error {
	if !validID(lockID) || tumblerCount <= 0 || requiredOffset <= 0 {
		return ErrInvalidRequest
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.locks[lockID]; ok {
		return ErrLockExists
	}
	w.locks[lockID] = &lockState{tumblerCount: tumblerCount, requiredOffset: requiredOffset}
	w.stats.Locks++
	return nil
}

// RegisterTool adds one lockpick tool with zero wear.
func (w *LockpickTumblerWarden) RegisterTool(toolID string) error {
	if !validID(toolID) {
		return ErrInvalidRequest
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.tools[toolID]; ok {
		return ErrToolExists
	}
	w.tools[toolID] = &toolState{}
	w.stats.Tools++
	return nil
}

// Begin starts one picking session for the given lock and tool. Locked
// tumblers and the current tumbler offset carry over from earlier sessions.
func (w *LockpickTumblerWarden) Begin(lockID, toolID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	lk, ok := w.locks[lockID]
	if !ok {
		return ErrLockUnknown
	}
	tool, ok := w.tools[toolID]
	if !ok {
		return ErrToolUnknown
	}
	if lk.opened {
		return ErrAlreadyOpen
	}
	if lk.sessionActive {
		return ErrSessionActive
	}
	if tool.broken {
		return ErrToolBroken
	}
	lk.sessionActive = true
	lk.toolID = toolID
	lk.lastSeq = 0
	return nil
}

// Pick applies one attempt in the given order to the lowest unlocked tumbler.
func (w *LockpickTumblerWarden) Pick(lockID string, attemptSeq int) (PickResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	lk, ok := w.locks[lockID]
	if !ok {
		w.stats.Rejected++
		return PickResult{}, ErrLockUnknown
	}
	if !lk.sessionActive {
		w.stats.Rejected++
		return PickResult{}, ErrNoSession
	}
	if attemptSeq <= lk.lastSeq {
		w.stats.Rejected++
		return PickResult{}, ErrAttemptOrder
	}
	tool, ok := w.tools[lk.toolID]
	if !ok {
		w.stats.Rejected++
		lk.sessionActive = false
		return PickResult{}, ErrToolUnknown
	}
	if tool.broken {
		w.stats.Rejected++
		lk.sessionActive = false
		return PickResult{}, ErrToolBroken
	}
	lk.lastSeq = attemptSeq
	w.stats.Attempts++
	w.judgeSteps += judgeStepsPerPick
	result := PickResult{Tumbler: lk.locked, Kind: attemptKind(attemptSeq)}
	switch result.Kind {
	case kindAdvance:
		w.stats.Advances++
		next := lk.offset + 1
		if next >= lk.requiredOffset {
			lk.offset = 0
			lk.locked++
			result.Locked = true
			if lk.locked >= lk.tumblerCount {
				lk.opened = true
				result.Unlocked = true
				w.stats.LocksOpened++
				lk.sessionActive = false
			}
		} else {
			lk.offset = next
		}
	case kindStuck:
		// A stuck tumbler keeps its offset; locked tumblers stay untouched.
		w.stats.Stucks++
		lk.alert++
	case kindRebound:
		// A rebound resets only the current tumbler offset, never the
		// tumblers that are already locked.
		w.stats.Rebounds++
		lk.offset = 0
		lk.alert++
	}
	result.Offset = lk.offset
	result.Alert = lk.alert
	if !lk.opened && lk.alert >= w.cfg.AlertThreshold {
		// The guard search forces an exit: the session ends and the alert
		// resets, but the tumbler progress (locked count and the current
		// offset) is retained.
		result.Forced = true
		w.stats.Forced++
		lk.alert = 0
		lk.sessionActive = false
	}
	tool.wear++
	result.Wear = tool.wear
	if !tool.broken && tool.wear >= w.cfg.ToolAttemptLimit {
		// A broken tool undoes the whole lock and ends the session, so the
		// same lock cannot be picked further with it.
		tool.broken = true
		result.Broken = true
		w.stats.Breaks++
		lk.locked = 0
		lk.offset = 0
		lk.alert = 0
		lk.sessionActive = false
	}
	return result, nil
}

// PreviewAttempt returns the deterministic outcome of one attempt without
// consuming tool wear or advancing the sequence.
func (w *LockpickTumblerWarden) PreviewAttempt(lockID string, attemptSeq int) (PickOutcome, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	lk, ok := w.locks[lockID]
	if !ok {
		return PickOutcome{}, ErrLockUnknown
	}
	outcome := PickOutcome{Tumbler: lk.locked, Kind: attemptKind(attemptSeq)}
	switch outcome.Kind {
	case kindAdvance:
		if lk.offset+1 >= lk.requiredOffset {
			outcome.NextOffset = 0
			outcome.WouldLock = true
		} else {
			outcome.NextOffset = lk.offset + 1
		}
	case kindStuck:
		outcome.NextOffset = lk.offset
	case kindRebound:
		outcome.NextOffset = 0
	}
	return outcome, nil
}

// Leave ends the active session, keeps locked tumblers and resets the alert.
// The current tumbler offset is retained so re-entering resumes the same
// progress.
func (w *LockpickTumblerWarden) Leave(lockID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	lk, ok := w.locks[lockID]
	if !ok {
		return ErrLockUnknown
	}
	if !lk.sessionActive {
		return ErrNoSession
	}
	lk.sessionActive = false
	lk.alert = 0
	return nil
}

// LockedTumblers returns the number of tumblers already locked in one lock.
func (w *LockpickTumblerWarden) LockedTumblers(lockID string) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	lk, ok := w.locks[lockID]
	if !ok {
		return 0, ErrLockUnknown
	}
	return lk.locked, nil
}

// ToolWear returns the accumulated wear of one tool.
func (w *LockpickTumblerWarden) ToolWear(toolID string) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	tool, ok := w.tools[toolID]
	if !ok {
		return 0, ErrToolUnknown
	}
	return tool.wear, nil
}

// AlertOf returns the current alert value of one lock.
func (w *LockpickTumblerWarden) AlertOf(lockID string) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	lk, ok := w.locks[lockID]
	if !ok {
		return 0, ErrLockUnknown
	}
	return lk.alert, nil
}

// Stats reports the lockpicking counters of the warden.
func (w *LockpickTumblerWarden) Stats() LockpickStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stats
}

// snapshotVersion is the only snapshot layout Restore accepts.
const snapshotVersion = 1

type snapshotSession struct {
	ToolID  string `json:"toolID"`
	LastSeq int    `json:"lastSeq"`
}

type snapshotLock struct {
	ID       string           `json:"id"`
	Count    int              `json:"count"`
	Required int              `json:"required"`
	Locked   int              `json:"locked"`
	Offset   int              `json:"offset"`
	Alert    int              `json:"alert"`
	Opened   bool             `json:"opened"`
	Session  *snapshotSession `json:"session,omitempty"`
}

type snapshotTool struct {
	ID     string `json:"id"`
	Wear   int    `json:"wear"`
	Broken bool   `json:"broken"`
}

type snapshot struct {
	Version    int            `json:"version"`
	Config     LockpickConfig `json:"config"`
	JudgeSteps int64          `json:"judgeSteps"`
	Locks      []snapshotLock `json:"locks"`
	Tools      []snapshotTool `json:"tools"`
	Stats      LockpickStats  `json:"stats"`
}

// Snapshot exports locks, tool wear and alert counters.
func (w *LockpickTumblerWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	snap := snapshot{
		Version:    snapshotVersion,
		Config:     w.cfg,
		JudgeSteps: w.judgeSteps,
		Locks:      make([]snapshotLock, 0, len(w.locks)),
		Tools:      make([]snapshotTool, 0, len(w.tools)),
		Stats:      w.stats,
	}
	for id, lk := range w.locks {
		sl := snapshotLock{
			ID:       id,
			Count:    lk.tumblerCount,
			Required: lk.requiredOffset,
			Locked:   lk.locked,
			Offset:   lk.offset,
			Alert:    lk.alert,
			Opened:   lk.opened,
		}
		if lk.sessionActive {
			sl.Session = &snapshotSession{ToolID: lk.toolID, LastSeq: lk.lastSeq}
		}
		snap.Locks = append(snap.Locks, sl)
	}
	for id, tool := range w.tools {
		snap.Tools = append(snap.Tools, snapshotTool{ID: id, Wear: tool.wear, Broken: tool.broken})
	}
	return json.Marshal(&snap)
}

// Restore replaces the whole warden state from a snapshot. The snapshot is
// validated fully before any state is touched, so a malformed snapshot
// leaves the warden unchanged.
func (w *LockpickTumblerWarden) Restore(data []byte) error {
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if snap.Version != snapshotVersion || snap.JudgeSteps < 0 || snap.Stats.Locks < 0 ||
		snap.Stats.Tools < 0 || snap.Stats.Attempts < 0 || snap.Stats.Advances < 0 ||
		snap.Stats.Stucks < 0 || snap.Stats.Rebounds < 0 || snap.Stats.LocksOpened < 0 ||
		snap.Stats.Breaks < 0 || snap.Stats.Forced < 0 || snap.Stats.Rejected < 0 {
		return ErrBadSnapshot
	}
	tools := make(map[string]*toolState, len(snap.Tools))
	for _, st := range snap.Tools {
		if !validID(st.ID) || st.Wear < 0 {
			return ErrBadSnapshot
		}
		if _, ok := tools[st.ID]; ok {
			return ErrBadSnapshot
		}
		tools[st.ID] = &toolState{wear: st.Wear, broken: st.Broken}
	}
	locks := make(map[string]*lockState, len(snap.Locks))
	for _, sl := range snap.Locks {
		if !validID(sl.ID) || sl.Count <= 0 || sl.Required <= 0 ||
			sl.Locked < 0 || sl.Locked > sl.Count ||
			sl.Offset < 0 || sl.Offset >= sl.Required || sl.Alert < 0 {
			return ErrBadSnapshot
		}
		if _, ok := locks[sl.ID]; ok {
			return ErrBadSnapshot
		}
		lk := &lockState{
			tumblerCount:   sl.Count,
			requiredOffset: sl.Required,
			locked:         sl.Locked,
			offset:         sl.Offset,
			alert:          sl.Alert,
			opened:         sl.Opened,
		}
		if sl.Session != nil {
			if _, ok := tools[sl.Session.ToolID]; !ok || sl.Session.LastSeq < 0 {
				return ErrBadSnapshot
			}
			lk.sessionActive = true
			lk.toolID = sl.Session.ToolID
			lk.lastSeq = sl.Session.LastSeq
		}
		locks[sl.ID] = lk
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cfg = snap.Config
	w.locks = locks
	w.tools = tools
	w.stats = snap.Stats
	w.judgeSteps = snap.JudgeSteps
	return nil
}
