package task

import (
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
)

var animPlanSequence atomic.Uint64

// Errors reported by the animation state machine.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrStateUnknown      = errors.New("state is not defined")
	ErrStateExists       = errors.New("state is already defined")
	ErrStateLimit        = errors.New("state capacity reached")
	ErrTransitionUnknown = errors.New("transition is not defined")
	ErrTransitionExists  = errors.New("transition is already defined")
	ErrTransitionLimit   = errors.New("transition capacity reached")
	ErrParamLimit        = errors.New("parameter capacity reached")
	ErrNoCurrentState    = errors.New("no animation state is current")
	ErrNoTransition      = errors.New("no transition is available")
	ErrStaleGeneration   = errors.New("graph generation is out of date")
	ErrPlanUnknown       = errors.New("step plan is not known")
	ErrPlanStale         = errors.New("step plan no longer matches the machine")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// AnimConfig bounds one animation state machine. MaxStates,
// MaxTransitions and MaxParams may become smaller than the current machine
// after a configuration change; existing records are never dropped by a
// configuration or by a restore.
type AnimConfig struct {
	MaxStates      int // states the machine admits when adding new ones
	MaxTransitions int // transitions the machine admits when adding new ones
	MaxParams      int // parameters the machine may hold
	CompactBudget  int // cached candidate lists one compaction pass may inspect
}

// AnimStateView reports the visible state of one animation state.
type AnimStateView struct {
	StateID     string
	Transitions int // transitions leaving the state
	Current     bool
	Revision    uint64
}

// AnimTransition is one registered transition. The condition is met when the
// parameter exists and its value lies between MinValue and MaxValue inclusive.
// A larger priority is preferred when several transitions are available; ties
// are broken by ascending transition identifier. Generation is the graph
// generation the transition was defined in.
type AnimTransition struct {
	TransitionID string
	From         string
	To           string
	Param        string
	MinValue     int
	MaxValue     int
	Priority     int
	Enabled      bool
	Generation   uint64
}

// ParamView reports one animation parameter.
type ParamView struct {
	Name     string
	Value    int
	Revision uint64
}

// StepPlan identifies one prepared transition. It is an opaque handle: the
// transition it selects is only visible after it is committed.
type StepPlan struct {
	PlanID       string
	From         string
	To           string
	TransitionID string
	Param        string
	Value        int
	Priority     int
	Generation   uint64
	Revision     uint64
}

// StepReport is the outcome of one accepted step.
type StepReport struct {
	PlanID       string
	TransitionID string
	From         string
	To           string
	Priority     int
	Generation   uint64
	Revision     uint64
}

// CompactReport is the outcome of one bounded cache compaction pass.
type CompactReport struct {
	Examined   int // cached candidate lists inspected in this pass
	Dropped    int // stale candidate lists removed
	Remaining  int // stale candidate lists the pass did not reach
	BudgetLeft int // entries the pass was allowed to inspect but did not
	Generation uint64
}

// AnimStats counts the activity of one animation state machine.
type AnimStats struct {
	States      int
	Transitions int
	Params      int
	Enabled     int
	Steps       int64
	ParamSets   int64
	Removals    int64
	Compactions int64
	Rejected    int64
	Generation  uint64
	Revision    uint64
}

// animState is one stored state.
type animState struct {
	view AnimStateView
}

// animTransition is the stored form of one transition. The indexes let graph
// removals update the per-state adjacency lists in constant time.
type animTransition struct {
	view     AnimTransition
	outIndex int
	inIndex  int
}

// animPlan is one prepared step.
type animPlan struct {
	view      StepPlan
	closed    bool
	committed bool
}

// animCacheEntry is one cached candidate list. An entry is stale when the
// generation it was built at is older than the current graph generation.
type animCacheEntry struct {
	key        string
	state      string
	generation uint64
	paramEpoch uint64
	order      []string
	checksum   uint64
	prev       *animCacheEntry
	next       *animCacheEntry
}

// AnimStateMachine arbitrates the state graph, the parameter table, the
// per-parameter-set candidate cache, the prepared steps and the current state
// shared by the edit, selection and restore paths.
type AnimStateMachine struct {
	cfg AnimConfig

	mu          sync.Mutex
	generation  uint64
	revision    uint64
	states      map[string]*animState
	transitions map[string]*animTransition
	outgoing    map[string][]*animTransition
	incoming    map[string][]*animTransition
	sortedOut   map[string]bool
	params      map[string]ParamView
	current     string
	cache       map[string]*animCacheEntry
	cacheHead   *animCacheEntry
	cacheCursor *animCacheEntry
	cacheStale  int
	paramEpoch  uint64
	plans       map[string]*animPlan
	stats       AnimStats
}

// NewAnimStateMachine builds a usable, empty machine with the given bounds.
// The machine starts at generation 1, revision 0 and no current state.
func NewAnimStateMachine(cfg AnimConfig) *AnimStateMachine {
	return &AnimStateMachine{
		cfg:         cfg,
		generation:  1,
		states:      make(map[string]*animState),
		transitions: make(map[string]*animTransition),
		outgoing:    make(map[string][]*animTransition),
		incoming:    make(map[string][]*animTransition),
		sortedOut:   make(map[string]bool),
		params:      make(map[string]ParamView),
		cache:       make(map[string]*animCacheEntry),
		plans:       make(map[string]*animPlan),
		stats:       AnimStats{Generation: 1},
	}
}

// Config returns the bounds the machine was built with.
func (m *AnimStateMachine) Config() AnimConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// Generation reports the current graph generation. It advances on every
// accepted configuration, state change, transition change and enable change.
// Parameter changes and steps leave it unchanged.
func (m *AnimStateMachine) Generation() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.generation
}

// Revision reports the current revision of the machine. It advances on every
// accepted graph change, parameter change and step.
func (m *AnimStateMachine) Revision() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.revision
}

// Stats returns the counters of the machine.
func (m *AnimStateMachine) Stats() AnimStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stats
}

// State reports one defined state.
func (m *AnimStateMachine) State(stateID string) (AnimStateView, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, ok := m.states[stateID]
	if !ok {
		return AnimStateView{}, false
	}
	view := state.view
	view.Transitions = len(m.outgoing[stateID])
	view.Current = m.current == stateID
	return view, true
}

// States reports every defined state in ascending identifier order.
func (m *AnimStateMachine) States() []AnimStateView {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.states))
	for stateID := range m.states {
		ids = append(ids, stateID)
	}
	sort.Strings(ids)
	views := make([]AnimStateView, 0, len(ids))
	for _, stateID := range ids {
		state := m.states[stateID]
		view := state.view
		view.Transitions = len(m.outgoing[stateID])
		view.Current = m.current == stateID
		views = append(views, view)
	}
	return views
}

// Transition reports one defined transition.
func (m *AnimStateMachine) Transition(transitionID string) (AnimTransition, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	transition, ok := m.transitions[transitionID]
	if !ok {
		return AnimTransition{}, false
	}
	return transition.view, true
}

// Transitions reports every defined transition in ascending identifier order.
func (m *AnimStateMachine) Transitions() []AnimTransition {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.transitions))
	for transitionID := range m.transitions {
		ids = append(ids, transitionID)
	}
	sort.Strings(ids)
	views := make([]AnimTransition, 0, len(ids))
	for _, transitionID := range ids {
		views = append(views, m.transitions[transitionID].view)
	}
	return views
}

// Param reports one animation parameter.
func (m *AnimStateMachine) Param(name string) (ParamView, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	param, ok := m.params[name]
	return param, ok
}

// Params reports every animation parameter in ascending name order.
func (m *AnimStateMachine) Params() []ParamView {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := make([]string, 0, len(m.params))
	for name := range m.params {
		names = append(names, name)
	}
	sort.Strings(names)
	views := make([]ParamView, 0, len(names))
	for _, name := range names {
		views = append(views, m.params[name])
	}
	return views
}

// Current reports the state the machine currently stands in, or an empty
// identifier when no state is current.
func (m *AnimStateMachine) Current() (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current == "" {
		return "", false
	}
	return m.current, true
}

// Candidates reports the transition identifiers available from the current
// state under the current parameter values, ordered by descending priority with
// ties broken by ascending identifier. The answer is served from the candidate
// cache, which must never return a transition that the state graph no longer
// holds, that is disabled, or whose condition no longer holds. The returned
// slice is a read-only view owned by the cache.
func (m *AnimStateMachine) Candidates() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	order := m.candidatesLocked(m.current)
	if len(order) == 0 {
		return nil
	}
	return order
}

// CacheSize reports how many candidate lists are currently cached.
func (m *AnimStateMachine) CacheSize() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.cache)
}

// CompactPending reports how many cached candidate lists are stale.
func (m *AnimStateMachine) CompactPending() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cacheStale
}

// Configure replaces the bounds without touching states, transitions,
// parameters, the current state or the candidate cache. Every bound must be
// positive; an invalid bound is rejected with ErrInvalidArgument. Existing
// records are preserved even when a new bound is smaller than the current
// machine. A successful configuration advances the generation and marks every
// cached candidate list stale.
func (m *AnimStateMachine) Configure(cfg AnimConfig) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cfg.MaxStates <= 0 || cfg.MaxTransitions <= 0 || cfg.MaxParams <= 0 || cfg.CompactBudget <= 0 {
		return m.rejectLocked(ErrInvalidArgument)
	}
	m.cfg = cfg
	m.advanceGraphLocked()
	return nil
}

// AddState defines one animation state. The identifier must not be empty and
// must be unused and the machine must stay within MaxStates. The first state
// defined becomes the current state. An accepted definition advances the
// generation and the revision.
func (m *AnimStateMachine) AddState(stateID string) (AnimStateView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if stateID == "" {
		return AnimStateView{}, m.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := m.states[stateID]; exists {
		return AnimStateView{}, m.rejectLocked(ErrStateExists)
	}
	if len(m.states) >= m.cfg.MaxStates {
		return AnimStateView{}, m.rejectLocked(ErrStateLimit)
	}
	m.revision++
	m.states[stateID] = &animState{view: AnimStateView{StateID: stateID, Revision: m.revision}}
	if m.current == "" {
		m.current = stateID
	}
	m.advanceGraphLocked()
	m.stats.States = len(m.states)
	view := m.states[stateID].view
	view.Transitions = len(m.outgoing[stateID])
	view.Current = m.current == stateID
	return view, nil
}

// RemoveState removes one state together with every transition that leaves or
// enters it. The state must exist and the caller must present the current
// generation. Removing the current state leaves the machine without a current
// state. An accepted removal advances the generation and the revision.
func (m *AnimStateMachine) RemoveState(stateID string, generation uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if generation != m.generation {
		return m.rejectLocked(ErrStaleGeneration)
	}
	if _, exists := m.states[stateID]; !exists {
		return m.rejectLocked(ErrStateUnknown)
	}
	affected := make(map[string]struct{})
	victims := make([]*animTransition, 0, len(m.outgoing[stateID])+len(m.incoming[stateID]))
	victims = append(victims, m.outgoing[stateID]...)
	victims = append(victims, m.incoming[stateID]...)
	for _, transition := range victims {
		affected[transition.view.From] = struct{}{}
		m.removeTransitionRecordLocked(transition)
	}
	delete(m.states, stateID)
	delete(m.outgoing, stateID)
	delete(m.incoming, stateID)
	delete(m.sortedOut, stateID)
	if m.current == stateID {
		m.current = ""
	}
	m.revision++
	for from := range affected {
		if state, ok := m.states[from]; ok {
			state.view.Revision = m.revision
		}
	}
	m.advanceGraphLocked()
	m.stats.States = len(m.states)
	m.stats.Transitions = len(m.transitions)
	m.stats.Removals++
	return nil
}

// AddTransition defines one transition. The identifiers must not be empty, the
// transition identifier must be unused, both states must exist and differ, the
// parameter name must not be empty, the lower bound must not exceed the upper
// bound, the priority must not be negative and the machine must stay within
// MaxTransitions. The parameter itself may be declared later; until it exists
// the condition is not met. An accepted definition advances the generation and
// the revision.
func (m *AnimStateMachine) AddTransition(def AnimTransition, generation uint64) (AnimTransition, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if generation != m.generation {
		return AnimTransition{}, m.rejectLocked(ErrStaleGeneration)
	}
	if def.TransitionID == "" || def.From == "" || def.To == "" || def.Param == "" {
		return AnimTransition{}, m.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := m.transitions[def.TransitionID]; exists {
		return AnimTransition{}, m.rejectLocked(ErrTransitionExists)
	}
	if len(m.transitions) >= m.cfg.MaxTransitions {
		return AnimTransition{}, m.rejectLocked(ErrTransitionLimit)
	}
	if _, exists := m.states[def.From]; !exists {
		return AnimTransition{}, m.rejectLocked(ErrStateUnknown)
	}
	if _, exists := m.states[def.To]; !exists {
		return AnimTransition{}, m.rejectLocked(ErrStateUnknown)
	}
	if def.From == def.To || def.MinValue > def.MaxValue || def.Priority < 0 {
		return AnimTransition{}, m.rejectLocked(ErrInvalidArgument)
	}
	def.Generation = m.generation
	transition := &animTransition{view: def}
	transition.outIndex = len(m.outgoing[def.From])
	transition.inIndex = len(m.incoming[def.To])
	m.transitions[def.TransitionID] = transition
	m.outgoing[def.From] = append(m.outgoing[def.From], transition)
	m.incoming[def.To] = append(m.incoming[def.To], transition)
	m.sortedOut[def.From] = false
	m.revision++
	m.states[def.From].view.Revision = m.revision
	m.advanceGraphLocked()
	m.stats.Transitions = len(m.transitions)
	if def.Enabled {
		m.stats.Enabled++
	}
	return def, nil
}

// RemoveTransition removes one transition. The transition must exist and the
// caller must present the current generation. An accepted removal advances the
// generation and the revision and makes every cached candidate list built from
// the old graph stale.
func (m *AnimStateMachine) RemoveTransition(transitionID string, generation uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if generation != m.generation {
		return m.rejectLocked(ErrStaleGeneration)
	}
	transition, exists := m.transitions[transitionID]
	if !exists {
		return m.rejectLocked(ErrTransitionUnknown)
	}
	from := transition.view.From
	m.removeTransitionRecordLocked(transition)
	m.revision++
	if state, ok := m.states[from]; ok {
		state.view.Revision = m.revision
	}
	m.advanceGraphLocked()
	m.stats.Transitions = len(m.transitions)
	m.stats.Removals++
	return nil
}

// SetEnabled enables or disables one transition. The transition must exist and
// the caller must present the current generation. An accepted change advances
// the generation and the revision and makes every cached candidate list built
// from the old graph stale.
func (m *AnimStateMachine) SetEnabled(transitionID string, enabled bool, generation uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if generation != m.generation {
		return m.rejectLocked(ErrStaleGeneration)
	}
	transition, exists := m.transitions[transitionID]
	if !exists {
		return m.rejectLocked(ErrTransitionUnknown)
	}
	if transition.view.Enabled != enabled {
		if enabled {
			m.stats.Enabled++
		} else {
			m.stats.Enabled--
		}
		transition.view.Enabled = enabled
	}
	m.revision++
	m.advanceGraphLocked()
	return nil
}

// SetParam creates or replaces one animation parameter. The name must not be
// empty and a new name must stay within MaxParams. Any value is accepted. An
// accepted change advances the revision, leaves the generation unchanged and
// makes every cached candidate list depending on the parameter set stale.
func (m *AnimStateMachine) SetParam(name string, value int) (ParamView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name == "" {
		return ParamView{}, m.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := m.params[name]; !exists && len(m.params) >= m.cfg.MaxParams {
		return ParamView{}, m.rejectLocked(ErrParamLimit)
	}
	m.revision++
	m.paramEpoch++
	m.cacheStale = len(m.cache)
	view := ParamView{Name: name, Value: value, Revision: m.revision}
	if _, exists := m.params[name]; !exists {
		m.stats.Params++
	}
	m.params[name] = view
	m.stats.ParamSets++
	m.syncStatsLocked()
	return view, nil
}

// BeginStep prepares the transition the machine would take right now. The
// caller must present the current generation, a current state must exist and
// at least one candidate must be available; the errors are ErrStaleGeneration,
// ErrNoCurrentState and ErrNoTransition. The plan records the graph generation,
// the revision and the selected transition; it changes neither the current
// state nor the revision.
func (m *AnimStateMachine) BeginStep(generation uint64) (StepPlan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if generation != m.generation {
		return StepPlan{}, m.rejectLocked(ErrStaleGeneration)
	}
	if m.current == "" {
		return StepPlan{}, m.rejectLocked(ErrNoCurrentState)
	}
	order := m.candidatesLocked(m.current)
	if len(order) == 0 {
		return StepPlan{}, m.rejectLocked(ErrNoTransition)
	}
	transition, exists := m.transitions[order[0]]
	if !exists || !transition.view.Enabled {
		return StepPlan{}, m.rejectLocked(ErrNoTransition)
	}
	param, exists := m.params[transition.view.Param]
	if !exists || param.Value < transition.view.MinValue || param.Value > transition.view.MaxValue {
		return StepPlan{}, m.rejectLocked(ErrNoTransition)
	}
	plan := StepPlan{
		PlanID:       "plan-" + strconv.FormatUint(animPlanSequence.Add(1), 10),
		From:         transition.view.From,
		To:           transition.view.To,
		TransitionID: transition.view.TransitionID,
		Param:        transition.view.Param,
		Value:        param.Value,
		Priority:     transition.view.Priority,
		Generation:   m.generation,
		Revision:     m.revision,
	}
	m.plans[plan.PlanID] = &animPlan{view: plan}
	return plan, nil
}

// CommitStep applies one prepared step atomically. The plan must be known, must
// not have been closed, its generation must still be current and the machine
// must still stand in the state and at the revision the plan was prepared from;
// the transition must still exist, be enabled and its condition must still
// hold. A stale plan is rejected with ErrPlanStale and changes nothing. An
// accepted commit moves the current state, advances the revision and consumes
// the plan.
func (m *AnimStateMachine) CommitStep(plan StepPlan) (StepReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, exists := m.plans[plan.PlanID]
	if !exists || stored.closed {
		return StepReport{}, m.rejectLocked(ErrPlanUnknown)
	}
	prepared := stored.view
	rejectStale := func() (StepReport, error) {
		return StepReport{}, m.rejectLocked(ErrPlanStale)
	}
	if prepared.Generation != m.generation ||
		prepared.Revision != m.revision ||
		m.current != prepared.From {
		return rejectStale()
	}
	transition, exists := m.transitions[prepared.TransitionID]
	if !exists || !transition.view.Enabled ||
		transition.view.From != prepared.From || transition.view.To != prepared.To {
		return rejectStale()
	}
	param, exists := m.params[transition.view.Param]
	if !exists || param.Value < transition.view.MinValue || param.Value > transition.view.MaxValue ||
		param.Value != prepared.Value {
		return rejectStale()
	}
	if _, exists := m.states[prepared.To]; !exists {
		return rejectStale()
	}
	stored.committed = true
	stored.closed = true
	delete(m.plans, prepared.PlanID)
	m.current = prepared.To
	m.revision++
	m.stats.Steps++
	m.syncStatsLocked()
	return StepReport{
		PlanID:       prepared.PlanID,
		TransitionID: prepared.TransitionID,
		From:         prepared.From,
		To:           prepared.To,
		Priority:     prepared.Priority,
		Generation:   m.generation,
		Revision:     m.revision,
	}, nil
}

// AbortStep drops one prepared step without touching the current state. An
// unknown or already closed plan is rejected with ErrPlanUnknown.
func (m *AnimStateMachine) AbortStep(plan StepPlan) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, exists := m.plans[plan.PlanID]
	if !exists || stored.closed {
		return m.rejectLocked(ErrPlanUnknown)
	}
	stored.closed = true
	delete(m.plans, plan.PlanID)
	return nil
}

// Compact inspects at most 32 cached candidate lists and never more than
// CompactBudget, continuing
// where the previous pass stopped and wrapping at the end, and drops the ones
// built against an older graph generation or an older parameter set. It
// reports how many lists it examined, how many it dropped, how many stale
// lists remain and how much of the budget was left. Compaction changes neither
// the generation nor the revision.
func (m *AnimStateMachine) Compact() (CompactReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cfg.CompactBudget <= 0 {
		return CompactReport{Generation: m.generation}, m.rejectLocked(ErrInvalidArgument)
	}
	m.stats.Compactions++
	report := CompactReport{Generation: m.generation}
	limit := m.cfg.CompactBudget
	if limit > 32 {
		limit = 32
	}
	if len(m.cache) < limit {
		limit = len(m.cache)
	}
	for i := 0; i < limit && m.cacheHead != nil; i++ {
		current := m.cacheCursor
		if current == nil {
			current = m.cacheHead
		}
		next := current.next
		report.Examined++
		if m.cacheEntryStaleLocked(current) {
			m.removeCacheEntryLocked(current)
			report.Dropped++
		}
		if m.cacheHead == nil {
			m.cacheCursor = nil
			break
		}
		m.cacheCursor = next
	}
	report.Remaining = m.cacheStale
	report.BudgetLeft = m.cfg.CompactBudget - report.Examined
	return report, nil
}

// Snapshot exports the machine as opaque bytes. The payload carries the bounds,
// the generation, the revision, every state, every transition, every parameter,
// the current state and the counters. Prepared steps and cached candidate lists
// are not part of the payload.
func (m *AnimStateMachine) Snapshot() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	snapshot := animSnapshot{
		Format:     animSnapshotFormat,
		Version:    animSnapshotVersion,
		Config:     m.cfg,
		Generation: m.generation,
		Revision:   m.revision,
		ParamEpoch: m.paramEpoch,
		Current:    m.current,
		Stats:      m.stats,
	}
	stateIDs := make([]string, 0, len(m.states))
	for stateID := range m.states {
		stateIDs = append(stateIDs, stateID)
	}
	sort.Strings(stateIDs)
	snapshot.States = make([]animStateRecord, 0, len(stateIDs))
	for _, stateID := range stateIDs {
		snapshot.States = append(snapshot.States, animStateRecord{
			StateID:  stateID,
			Revision: m.states[stateID].view.Revision,
		})
	}
	transitionIDs := make([]string, 0, len(m.transitions))
	for transitionID := range m.transitions {
		transitionIDs = append(transitionIDs, transitionID)
	}
	sort.Strings(transitionIDs)
	snapshot.Transitions = make([]AnimTransition, 0, len(transitionIDs))
	for _, transitionID := range transitionIDs {
		snapshot.Transitions = append(snapshot.Transitions, m.transitions[transitionID].view)
	}
	paramNames := make([]string, 0, len(m.params))
	for name := range m.params {
		paramNames = append(paramNames, name)
	}
	sort.Strings(paramNames)
	snapshot.Params = make([]ParamView, 0, len(paramNames))
	for _, name := range paramNames {
		snapshot.Params = append(snapshot.Params, m.params[name])
	}
	return json.Marshal(snapshot)
}

// Restore replaces the bounds, state graph, transitions, parameters, current
// state, generation, revision and counters with one snapshot atomically,
// rebuilding the candidate cache from the restored graph. A malformed payload
// is rejected with ErrBadSnapshot and leaves the current machine untouched.
func (m *AnimStateMachine) Restore(data []byte) error {
	var snapshot animSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Format != animSnapshotFormat || snapshot.Version != animSnapshotVersion || snapshot.Generation == 0 {
		return ErrBadSnapshot
	}
	if snapshot.Config.MaxStates <= 0 || snapshot.Config.MaxTransitions <= 0 ||
		snapshot.Config.MaxParams <= 0 || snapshot.Config.CompactBudget <= 0 {
		return ErrBadSnapshot
	}
	states := make(map[string]*animState, len(snapshot.States))
	for _, record := range snapshot.States {
		if record.StateID == "" {
			return ErrBadSnapshot
		}
		if _, exists := states[record.StateID]; exists {
			return ErrBadSnapshot
		}
		states[record.StateID] = &animState{view: AnimStateView{
			StateID:  record.StateID,
			Revision: record.Revision,
		}}
	}
	if snapshot.Current != "" {
		if _, exists := states[snapshot.Current]; !exists {
			return ErrBadSnapshot
		}
	}
	transitions := make(map[string]*animTransition, len(snapshot.Transitions))
	outgoing := make(map[string][]*animTransition)
	incoming := make(map[string][]*animTransition)
	enabled := 0
	for _, definition := range snapshot.Transitions {
		if definition.TransitionID == "" || definition.From == "" || definition.To == "" || definition.Param == "" ||
			definition.From == definition.To || definition.MinValue > definition.MaxValue || definition.Priority < 0 {
			return ErrBadSnapshot
		}
		if _, exists := transitions[definition.TransitionID]; exists {
			return ErrBadSnapshot
		}
		if _, exists := states[definition.From]; !exists {
			return ErrBadSnapshot
		}
		if _, exists := states[definition.To]; !exists {
			return ErrBadSnapshot
		}
		transition := &animTransition{view: definition}
		transition.outIndex = len(outgoing[definition.From])
		transition.inIndex = len(incoming[definition.To])
		transitions[definition.TransitionID] = transition
		outgoing[definition.From] = append(outgoing[definition.From], transition)
		incoming[definition.To] = append(incoming[definition.To], transition)
		if definition.Enabled {
			enabled++
		}
	}
	params := make(map[string]ParamView, len(snapshot.Params))
	for _, param := range snapshot.Params {
		if param.Name == "" {
			return ErrBadSnapshot
		}
		if _, exists := params[param.Name]; exists {
			return ErrBadSnapshot
		}
		params[param.Name] = param
	}
	if snapshot.Stats.States != len(states) || snapshot.Stats.Transitions != len(transitions) ||
		snapshot.Stats.Enabled != enabled || snapshot.Stats.Params != len(params) ||
		snapshot.Stats.Generation != snapshot.Generation || snapshot.Stats.Revision != snapshot.Revision {
		return ErrBadSnapshot
	}
	restored := &AnimStateMachine{
		cfg:         snapshot.Config,
		generation:  snapshot.Generation,
		revision:    snapshot.Revision,
		states:      states,
		transitions: transitions,
		outgoing:    outgoing,
		incoming:    incoming,
		sortedOut:   make(map[string]bool),
		params:      params,
		current:     snapshot.Current,
		cache:       make(map[string]*animCacheEntry),
		plans:       make(map[string]*animPlan),
		paramEpoch:  snapshot.ParamEpoch,
		stats:       snapshot.Stats,
	}
	if restored.current != "" {
		order := restored.buildCandidateOrderLocked(restored.current)
		restored.installCacheEntryLocked(restored.current, order)
	}
	m.cfg = restored.cfg
	m.generation = restored.generation
	m.revision = restored.revision
	m.states = restored.states
	m.transitions = restored.transitions
	m.outgoing = restored.outgoing
	m.incoming = restored.incoming
	m.sortedOut = restored.sortedOut
	m.params = restored.params
	m.current = restored.current
	m.cache = restored.cache
	m.cacheHead = restored.cacheHead
	m.cacheCursor = restored.cacheCursor
	m.cacheStale = restored.cacheStale
	m.paramEpoch = restored.paramEpoch
	m.plans = restored.plans
	m.stats = restored.stats
	return nil
}

const (
	animSnapshotFormat  = "animation-state-machine"
	animSnapshotVersion = 1
)

type animStateRecord struct {
	StateID  string
	Revision uint64
}

type animSnapshot struct {
	Format      string
	Version     int
	Config      AnimConfig
	Generation  uint64
	Revision    uint64
	ParamEpoch  uint64
	States      []animStateRecord
	Transitions []AnimTransition
	Params      []ParamView
	Current     string
	Stats       AnimStats
}

func (m *AnimStateMachine) rejectLocked(err error) error {
	m.stats.Rejected++
	return err
}

func (m *AnimStateMachine) syncStatsLocked() {
	m.stats.Generation = m.generation
	m.stats.Revision = m.revision
}

func (m *AnimStateMachine) advanceGraphLocked() {
	m.generation++
	m.cacheStale = len(m.cache)
	m.syncStatsLocked()
}

func (m *AnimStateMachine) removeTransitionRecordLocked(transition *animTransition) {
	outgoing := m.outgoing[transition.view.From]
	last := len(outgoing) - 1
	if transition.outIndex != last {
		outgoing[transition.outIndex] = outgoing[last]
		outgoing[transition.outIndex].outIndex = transition.outIndex
	}
	outgoing = outgoing[:last]
	m.outgoing[transition.view.From] = outgoing

	incoming := m.incoming[transition.view.To]
	last = len(incoming) - 1
	if transition.inIndex != last {
		incoming[transition.inIndex] = incoming[last]
		incoming[transition.inIndex].inIndex = transition.inIndex
	}
	incoming = incoming[:last]
	m.incoming[transition.view.To] = incoming

	delete(m.transitions, transition.view.TransitionID)
	m.sortedOut[transition.view.From] = false
	m.stats.Transitions--
	if transition.view.Enabled {
		m.stats.Enabled--
	}
}

func (m *AnimStateMachine) cacheEntryStaleLocked(entry *animCacheEntry) bool {
	return entry.generation != m.generation || entry.paramEpoch != m.paramEpoch
}

func (m *AnimStateMachine) candidatesLocked(stateID string) []string {
	if stateID == "" {
		return nil
	}
	if _, exists := m.states[stateID]; !exists {
		return nil
	}
	if entry, exists := m.cache[stateID]; exists && !m.cacheEntryStaleLocked(entry) {
		if entry.checksum == candidateChecksum(entry.order) {
			return entry.order
		}
		m.removeCacheEntryLocked(entry)
	}
	order := m.buildCandidateOrderLocked(stateID)
	if entry, exists := m.cache[stateID]; exists {
		m.removeCacheEntryLocked(entry)
	}
	m.installCacheEntryLocked(stateID, order)
	return order
}

func (m *AnimStateMachine) buildCandidateOrderLocked(stateID string) []string {
	transitions := m.outgoing[stateID]
	if !m.sortedOut[stateID] {
		slices.SortFunc(transitions, func(left, right *animTransition) int {
			if left.view.Priority != right.view.Priority {
				if left.view.Priority > right.view.Priority {
					return -1
				}
				return 1
			}
			if left.view.TransitionID < right.view.TransitionID {
				return -1
			}
			if left.view.TransitionID > right.view.TransitionID {
				return 1
			}
			return 0
		})
		for i, transition := range transitions {
			transition.outIndex = i
		}
		m.sortedOut[stateID] = true
	}
	order := make([]string, 0, len(transitions))
	for _, transition := range transitions {
		if !transition.view.Enabled {
			continue
		}
		param, exists := m.params[transition.view.Param]
		if !exists || param.Value < transition.view.MinValue || param.Value > transition.view.MaxValue {
			continue
		}
		order = append(order, transition.view.TransitionID)
	}
	if len(order) == 0 {
		return nil
	}
	return order
}

func (m *AnimStateMachine) installCacheEntryLocked(stateID string, order []string) {
	if entry, exists := m.cache[stateID]; exists {
		m.removeCacheEntryLocked(entry)
	}
	entry := &animCacheEntry{
		key:        stateID,
		state:      stateID,
		generation: m.generation,
		paramEpoch: m.paramEpoch,
		order:      order,
		checksum:   candidateChecksum(order),
	}
	if m.cacheHead == nil {
		entry.prev = entry
		entry.next = entry
		m.cacheHead = entry
		m.cacheCursor = entry
	} else {
		tail := m.cacheHead.prev
		entry.prev = tail
		entry.next = m.cacheHead
		tail.next = entry
		m.cacheHead.prev = entry
	}
	m.cache[stateID] = entry
}

func (m *AnimStateMachine) removeCacheEntryLocked(entry *animCacheEntry) {
	if entry == nil {
		return
	}
	if entry.next == entry {
		m.cacheHead = nil
		m.cacheCursor = nil
	} else {
		entry.prev.next = entry.next
		entry.next.prev = entry.prev
		if m.cacheHead == entry {
			m.cacheHead = entry.next
		}
		if m.cacheCursor == entry {
			m.cacheCursor = entry.next
		}
	}
	if cached, exists := m.cache[entry.key]; exists && cached == entry {
		delete(m.cache, entry.key)
	}
	if m.cacheEntryStaleLocked(entry) && m.cacheStale > 0 {
		m.cacheStale--
	}
	entry.prev = nil
	entry.next = nil
}

func candidateChecksum(order []string) uint64 {
	const (
		offset = 14695981039346656037
		prime  = 1099511628211
	)
	hash := uint64(offset)
	for _, transitionID := range order {
		for i := 0; i < len(transitionID); i++ {
			hash ^= uint64(transitionID[i])
			hash *= prime
		}
		hash ^= 0xff
		hash *= prime
	}
	return hash
}
