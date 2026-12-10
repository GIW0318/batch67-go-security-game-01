package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

// Errors reported by the behavior blackboard.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrAgentUnknown    = errors.New("agent is not live")
	ErrAgentExists     = errors.New("agent is already live")
	ErrAgentLimit      = errors.New("agent capacity reached")
	ErrStaleAgent      = errors.New("agent generation is no longer current")
	ErrScopeUnknown    = errors.New("scope is not known")
	ErrScopeExists     = errors.New("scope already exists")
	ErrScopeLimit      = errors.New("scope capacity reached")
	ErrRootExists      = errors.New("agent already has a root scope")
	ErrKeyConflict     = errors.New("key is already visible through a parent scope")
	ErrKeyMissing      = errors.New("key is not stored in the scope")
	ErrKeyLimit        = errors.New("key capacity reached")
	ErrBadSnapshot     = errors.New("malformed snapshot")
	ErrInvariant       = errors.New("blackboard invariant violated")
)

// BlackboardConfig bounds one blackboard board.
type BlackboardConfig struct {
	MaxAgents   int // agents the board may hold at once
	MaxScopes   int // scopes one agent may hold at once
	MaxKeys     int // keys one agent may hold across its scopes
	SweepBudget int // scopes one sweep pass may inspect
}

// AgentHandle identifies one live agent generation. Every operation that
// touches an agent carries a handle so that a handle obtained before the agent
// was destroyed cannot be used against a later incarnation of the same
// identifier.
type AgentHandle struct {
	AgentID    string
	Generation uint64
}

// AgentView reports the visible state of one live agent.
type AgentView struct {
	AgentID    string
	Generation uint64
	Scopes     int
	Keys       int
	Revision   uint64
}

// ScopeView reports one blackboard scope.
type ScopeView struct {
	AgentID  string
	NodeID   string
	Parent   string
	Depth    int
	Keys     int
	Revision uint64
}

// EntryView reports one blackboard entry as it is visible from one scope.
type EntryView struct {
	AgentID  string
	NodeID   string
	Key      string
	Value    string
	Depth    int
	Revision uint64
}

// SweepReport is the outcome of one bounded orphan sweep.
type SweepReport struct {
	Examined   int // scopes inspected in this pass
	Repaired   int // scopes dropped because their agent or parent chain was gone
	Remaining  int // scopes the pass did not reach before the cursor wrapped
	BudgetLeft int // scopes the pass was allowed to inspect but did not
	Generation uint64
}

// ReconcileReport is the outcome of one full table reconciliation.
type ReconcileReport struct {
	Agents     int
	Scopes     int
	Keys       int
	Orphans    int
	Consistent bool
	Generation uint64
}

// BlackboardStats counts the activity of one blackboard board.
type BlackboardStats struct {
	Agents     int
	Scopes     int
	Keys       int
	Spawns     int64
	Destroys   int64
	Enters     int64
	Exits      int64
	Writes     int64
	Rollbacks  int64
	Sweeps     int64
	Rejected   int64
	Generation uint64
	Revision   uint64
}

const (
	snapshotMagic   = "gsb-behavior-blackboard-scope"
	snapshotVersion = 1
	sweepKeySep     = "\x00"
)

// snapshotEnvelope is the opaque on-disk/on-wire archive of one board. It
// carries the board generation and every live agent incarnation together with
// its scope parent chain and key values.
type snapshotEnvelope struct {
	Magic    string          `json:"magic"`
	Version  int             `json:"version"`
	BoardGen uint64          `json:"board_generation"`
	Revision uint64          `json:"revision"`
	Agents   []snapshotAgent `json:"agents"`
}

type snapshotAgent struct {
	AgentID    string          `json:"agent_id"`
	Generation uint64          `json:"generation"`
	Root       string          `json:"root"`
	Scopes     []snapshotScope `json:"scopes"`
}

type snapshotScope struct {
	NodeID string            `json:"node_id"`
	Parent string            `json:"parent"`
	Depth  int               `json:"depth"`
	Keys   map[string]string `json:"keys"`
}

// blackboardScope is one stored scope plus its keys and child scopes.
type blackboardScope struct {
	view     ScopeView
	parent   string
	children map[string]struct{}
	keys     map[string]string
	revision uint64
}

// blackboardAgent is one live agent plus its scope tree.
type blackboardAgent struct {
	view       AgentView
	generation uint64
	root       string
	scopes     map[string]*blackboardScope
	order      []string
	revision   uint64
	keyCount   int
}

// BehaviorScopeBoard arbitrates the live agent table, the per agent scope
// trees, the key-value entries and the sweep cursor shared by the write, read,
// exit, destroy and restore paths.
type BehaviorScopeBoard struct {
	cfg BlackboardConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	agents     map[string]*blackboardAgent
	sweepAt    int
	sweepOrder []string
	stats      BlackboardStats
}

// NewBehaviorScopeBoard builds a usable, empty board with the given bounds. The
// board starts at generation 1 and revision 0.
func NewBehaviorScopeBoard(cfg BlackboardConfig) *BehaviorScopeBoard {
	return &BehaviorScopeBoard{
		cfg:        cfg,
		generation: 1,
		agents:     make(map[string]*blackboardAgent),
		stats:      BlackboardStats{Generation: 1},
	}
}

func sweepCursorKey(agentID, nodeID string) string {
	return agentID + sweepKeySep + nodeID
}

func parseSweepCursorKey(key string) (agentID, nodeID string, ok bool) {
	index := strings.IndexByte(key, 0)
	if index < 0 {
		return "", "", false
	}
	return key[:index], key[index+len(sweepKeySep):], true
}

// Config returns the bounds the board was built with.
func (b *BehaviorScopeBoard) Config() (BlackboardConfig, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg, nil
}

// Configure replaces the bounds without touching agents, scopes or keys. Every
// bound must be positive. Existing records are preserved even when a new bound
// is smaller than the current population. A successful configuration advances
// the generation.
func (b *BehaviorScopeBoard) Configure(cfg BlackboardConfig) (err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	if cfg.MaxAgents <= 0 || cfg.MaxScopes <= 0 || cfg.MaxKeys <= 0 || cfg.SweepBudget <= 0 {
		return ErrInvalidArgument
	}
	b.cfg = cfg
	b.advanceGenerationLocked()
	b.bumpRevisionLocked()
	return nil
}

// Generation reports the current board generation. It advances on every
// accepted configuration and every accepted destruction; spawning, entering,
// exiting, writing and deleting leave it unchanged.
func (b *BehaviorScopeBoard) Generation() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.generation, nil
}

// Revision reports the current revision of the board.
func (b *BehaviorScopeBoard) Revision() (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision, nil
}

// Stats returns the counters of the board.
func (b *BehaviorScopeBoard) Stats() (BlackboardStats, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stats, nil
}

// countRejection records one call that returned a non-nil error. It is meant
// to run as a deferred call after the mutex unlock defer is registered, so the
// counter is updated while the lock is still held.
func (b *BehaviorScopeBoard) countRejection(err *error) {
	if err != nil && *err != nil {
		b.stats.Rejected++
	}
}

func (b *BehaviorScopeBoard) advanceGenerationLocked() {
	b.generation++
	b.stats.Generation = b.generation
}

func (b *BehaviorScopeBoard) bumpRevisionLocked() {
	b.revision++
	b.stats.Revision = b.revision
}

// resolveHandleLocked checks that the handle names a live agent incarnation.
// The caller must hold b.mu.
func (b *BehaviorScopeBoard) resolveHandleLocked(handle AgentHandle) (*blackboardAgent, error) {
	agent, ok := b.agents[handle.AgentID]
	if !ok {
		return nil, ErrAgentUnknown
	}
	if agent.generation != handle.Generation {
		return nil, ErrStaleAgent
	}
	return agent, nil
}

func (b *BehaviorScopeBoard) agentViewLocked(agent *blackboardAgent) AgentView {
	return AgentView{
		AgentID:    agent.view.AgentID,
		Generation: agent.generation,
		Scopes:     len(agent.scopes),
		Keys:       agent.keyCount,
		Revision:   b.revision,
	}
}

func (b *BehaviorScopeBoard) scopeViewLocked(agent *blackboardAgent, scope *blackboardScope) ScopeView {
	return ScopeView{
		AgentID:  agent.view.AgentID,
		NodeID:   scope.view.NodeID,
		Parent:   scope.parent,
		Depth:    scope.view.Depth,
		Keys:     len(scope.keys),
		Revision: b.revision,
	}
}

// chainReachesRootLocked reports whether every parent link of nodeID resolves
// inside the agent and terminates at a scope with an empty parent.
func (b *BehaviorScopeBoard) chainReachesRootLocked(agent *blackboardAgent, nodeID string) bool {
	seen := make(map[string]struct{})
	current := nodeID
	for {
		scope, ok := agent.scopes[current]
		if !ok {
			return false
		}
		if _, duplicated := seen[current]; duplicated {
			return false
		}
		seen[current] = struct{}{}
		if scope.parent == "" {
			return true
		}
		current = scope.parent
	}
}

// rebuildSweepOrderLocked rebuilds the deterministic board-wide cursor order
// as composite agent/node keys sorted by agent and node identifier.
func (b *BehaviorScopeBoard) rebuildSweepOrderLocked() {
	agentIDs := make([]string, 0, len(b.agents))
	for agentID := range b.agents {
		agentIDs = append(agentIDs, agentID)
	}
	sort.Strings(agentIDs)

	order := make([]string, 0, len(b.sweepOrder))
	for _, agentID := range agentIDs {
		agent := b.agents[agentID]
		nodeIDs := make([]string, 0, len(agent.scopes))
		for nodeID := range agent.scopes {
			nodeIDs = append(nodeIDs, nodeID)
		}
		sort.Strings(nodeIDs)
		for _, nodeID := range nodeIDs {
			order = append(order, sweepCursorKey(agentID, nodeID))
		}
	}
	b.sweepOrder = order
}

// pruneSweepOrderLocked drops cursor entries whose agent or scope no longer
// exists and restarts the cursor at the beginning of the surviving order.
func (b *BehaviorScopeBoard) pruneSweepOrderLocked() {
	kept := b.sweepOrder[:0]
	for _, key := range b.sweepOrder {
		agentID, nodeID, ok := parseSweepCursorKey(key)
		if !ok {
			continue
		}
		agent, agentAlive := b.agents[agentID]
		if !agentAlive {
			continue
		}
		if _, scopeAlive := agent.scopes[nodeID]; !scopeAlive {
			continue
		}
		kept = append(kept, key)
	}
	b.sweepOrder = kept
	b.sweepAt = 0
}

// removeSubtreeLocked deletes nodeID together with every descendant scope and
// every key stored in the subtree. It returns the number of removed scopes and
// the number of rolled-back keys. The caller must hold b.mu.
func (b *BehaviorScopeBoard) removeSubtreeLocked(agent *blackboardAgent, nodeID string) (removedScopes int, rolledKeys int) {
	root := agent.scopes[nodeID]
	if root == nil {
		return 0, 0
	}

	ids := make([]string, 0, 1)
	stack := []string{nodeID}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		scope := agent.scopes[current]
		if scope == nil {
			continue
		}
		ids = append(ids, current)
		for child := range scope.children {
			stack = append(stack, child)
		}
	}

	for _, id := range ids {
		scope := agent.scopes[id]
		keyCount := len(scope.keys)
		rolledKeys += keyCount
		agent.keyCount -= keyCount
		b.stats.Keys -= keyCount
		delete(agent.scopes, id)
		b.stats.Scopes--
	}

	if root.parent != "" {
		if parent := agent.scopes[root.parent]; parent != nil {
			delete(parent.children, nodeID)
		}
	}
	if nodeID == agent.root {
		agent.root = ""
	}
	return len(ids), rolledKeys
}

// SpawnAgent brings one agent to life and returns the handle of that
// incarnation. The identifier must not be empty, must not already be live and
// the board must stay within MaxAgents. Spawning an identifier again after the
// previous incarnation was destroyed is allowed and produces a higher
// generation.
func (b *BehaviorScopeBoard) SpawnAgent(agentID string) (handle AgentHandle, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	if agentID == "" {
		return AgentHandle{}, ErrInvalidArgument
	}
	if _, exists := b.agents[agentID]; exists {
		return AgentHandle{}, ErrAgentExists
	}
	if len(b.agents) >= b.cfg.MaxAgents {
		return AgentHandle{}, ErrAgentLimit
	}

	b.sequence++
	generation := b.sequence
	agent := &blackboardAgent{
		view:       AgentView{AgentID: agentID, Generation: generation},
		generation: generation,
		root:       "",
		scopes:     make(map[string]*blackboardScope),
	}
	b.agents[agentID] = agent
	b.stats.Spawns++
	b.stats.Agents = len(b.agents)
	b.bumpRevisionLocked()
	return AgentHandle{AgentID: agentID, Generation: generation}, nil
}

// DestroyAgent destroys one live agent together with every scope and key it
// holds. The handle must belong to the live incarnation; a handle from an
// earlier incarnation is rejected. The returned view reports the scopes and
// keys the agent held when it was destroyed. An accepted destruction advances
// the generation.
func (b *BehaviorScopeBoard) DestroyAgent(handle AgentHandle) (view AgentView, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	agent, resolveErr := b.resolveHandleLocked(handle)
	if resolveErr != nil {
		return AgentView{}, resolveErr
	}

	scopeCount := len(agent.scopes)
	keyCount := agent.keyCount
	view = AgentView{
		AgentID:    handle.AgentID,
		Generation: agent.generation,
		Scopes:     scopeCount,
		Keys:       keyCount,
	}

	delete(b.agents, handle.AgentID)
	b.stats.Destroys++
	b.stats.Agents = len(b.agents)
	b.stats.Scopes -= scopeCount
	b.stats.Keys -= keyCount
	b.pruneSweepOrderLocked()
	b.advanceGenerationLocked()
	b.bumpRevisionLocked()
	view.Revision = b.revision
	return view, nil
}

// Agent reports one live agent.
func (b *BehaviorScopeBoard) Agent(agentID string) (AgentView, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	agent, ok := b.agents[agentID]
	if !ok {
		return AgentView{}, false, nil
	}
	return b.agentViewLocked(agent), true, nil
}

// Agents reports every live agent in ascending identifier order.
func (b *BehaviorScopeBoard) Agents() ([]AgentView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	agentIDs := make([]string, 0, len(b.agents))
	for agentID := range b.agents {
		agentIDs = append(agentIDs, agentID)
	}
	sort.Strings(agentIDs)
	views := make([]AgentView, 0, len(agentIDs))
	for _, agentID := range agentIDs {
		views = append(views, b.agentViewLocked(b.agents[agentID]))
	}
	return views, nil
}

// AgentGeneration reports the generation of one live agent.
func (b *BehaviorScopeBoard) AgentGeneration(agentID string) (generation uint64, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)
	agent, ok := b.agents[agentID]
	if !ok {
		return 0, ErrAgentUnknown
	}
	return agent.generation, nil
}

// EnterNode creates one scope under the given parent scope. The handle must
// belong to the live incarnation, the node identifier must not be empty and
// must be unused inside the agent, an empty parent creates the single root
// scope and a non-empty parent must already exist in the same agent. The board
// must stay within MaxScopes for the agent.
func (b *BehaviorScopeBoard) EnterNode(handle AgentHandle, nodeID, parentNodeID string) (view ScopeView, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	agent, resolveErr := b.resolveHandleLocked(handle)
	if resolveErr != nil {
		return ScopeView{}, resolveErr
	}
	if nodeID == "" {
		return ScopeView{}, ErrInvalidArgument
	}
	if _, exists := agent.scopes[nodeID]; exists {
		return ScopeView{}, ErrScopeExists
	}
	depth := 0
	if parentNodeID == "" {
		if agent.root != "" {
			return ScopeView{}, ErrRootExists
		}
	} else {
		parent, ok := agent.scopes[parentNodeID]
		if !ok {
			return ScopeView{}, ErrScopeUnknown
		}
		depth = parent.view.Depth + 1
	}
	if len(agent.scopes) >= b.cfg.MaxScopes {
		return ScopeView{}, ErrScopeLimit
	}

	scope := &blackboardScope{
		view: ScopeView{
			AgentID: handle.AgentID,
			NodeID:  nodeID,
			Parent:  parentNodeID,
			Depth:   depth,
		},
		parent: parentNodeID,
	}
	agent.scopes[nodeID] = scope
	if parentNodeID != "" {
		parent := agent.scopes[parentNodeID]
		if parent.children == nil {
			parent.children = make(map[string]struct{})
		}
		parent.children[nodeID] = struct{}{}
	} else {
		agent.root = nodeID
	}

	b.sweepOrder = append(b.sweepOrder, sweepCursorKey(handle.AgentID, nodeID))
	b.stats.Enters++
	b.stats.Scopes++
	b.bumpRevisionLocked()
	return b.scopeViewLocked(agent, scope), nil
}

// ExitNode removes one scope, every scope below it and every key stored in
// them, rolling the local writes back. The handle must belong to the live
// incarnation and the node must exist. The removed scope is reported with the
// number of keys that were rolled back.
func (b *BehaviorScopeBoard) ExitNode(handle AgentHandle, nodeID string) (view ScopeView, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	agent, resolveErr := b.resolveHandleLocked(handle)
	if resolveErr != nil {
		return ScopeView{}, resolveErr
	}
	scope, ok := agent.scopes[nodeID]
	if !ok {
		return ScopeView{}, ErrScopeUnknown
	}

	report := ScopeView{
		AgentID: handle.AgentID,
		NodeID:  nodeID,
		Parent:  scope.parent,
		Depth:   scope.view.Depth,
	}
	_, rolledKeys := b.removeSubtreeLocked(agent, nodeID)

	b.stats.Exits++
	b.stats.Rollbacks += int64(rolledKeys)
	b.pruneSweepOrderLocked()
	b.bumpRevisionLocked()

	report.Keys = rolledKeys
	report.Revision = b.revision
	return report, nil
}

// Scope reports one scope of one live agent.
func (b *BehaviorScopeBoard) Scope(handle AgentHandle, nodeID string) (view ScopeView, ok bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)
	agent, resolveErr := b.resolveHandleLocked(handle)
	if resolveErr != nil {
		return ScopeView{}, false, resolveErr
	}
	scope, ok := agent.scopes[nodeID]
	if !ok {
		return ScopeView{}, false, nil
	}
	return b.scopeViewLocked(agent, scope), true, nil
}

// Scopes reports every scope of one live agent in ascending identifier order.
func (b *BehaviorScopeBoard) Scopes(handle AgentHandle) (views []ScopeView, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	agent, resolveErr := b.resolveHandleLocked(handle)
	if resolveErr != nil {
		return nil, resolveErr
	}
	nodeIDs := make([]string, 0, len(agent.scopes))
	for nodeID := range agent.scopes {
		nodeIDs = append(nodeIDs, nodeID)
	}
	sort.Strings(nodeIDs)
	views = make([]ScopeView, 0, len(nodeIDs))
	for _, nodeID := range nodeIDs {
		views = append(views, b.scopeViewLocked(agent, agent.scopes[nodeID]))
	}
	return views, nil
}

// Parent reports the parent of one scope, or an empty string for the root.
func (b *BehaviorScopeBoard) Parent(handle AgentHandle, nodeID string) (parent string, ok bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	agent, resolveErr := b.resolveHandleLocked(handle)
	if resolveErr != nil {
		return "", false, resolveErr
	}
	scope, scopeOK := agent.scopes[nodeID]
	if !scopeOK {
		return "", false, ErrScopeUnknown
	}
	return scope.parent, true, nil
}

// Depth reports how many parent links separate one scope from the root.
func (b *BehaviorScopeBoard) Depth(handle AgentHandle, nodeID string) (depth int, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	agent, resolveErr := b.resolveHandleLocked(handle)
	if resolveErr != nil {
		return 0, resolveErr
	}
	scope, ok := agent.scopes[nodeID]
	if !ok {
		return 0, ErrScopeUnknown
	}
	return scope.view.Depth, nil
}

// Root reports the root scope of one live agent.
func (b *BehaviorScopeBoard) Root(handle AgentHandle) (root string, ok bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	agent, resolveErr := b.resolveHandleLocked(handle)
	if resolveErr != nil {
		return "", false, resolveErr
	}
	if agent.root == "" {
		return "", false, nil
	}
	return agent.root, true, nil
}

// SetLocal stores one key in one scope. The handle must belong to the live
// incarnation, the scope must exist and the key must not be empty. A key that is
// already visible through an ancestor scope is rejected so that a local write
// never silently shadows a parent entry. Replacing the value of a key already
// stored in the same scope is allowed. The agent must stay within MaxKeys.
func (b *BehaviorScopeBoard) SetLocal(handle AgentHandle, nodeID, key, value string) (entry EntryView, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	agent, resolveErr := b.resolveHandleLocked(handle)
	if resolveErr != nil {
		return EntryView{}, resolveErr
	}
	if key == "" {
		return EntryView{}, ErrInvalidArgument
	}
	scope, ok := agent.scopes[nodeID]
	if !ok {
		return EntryView{}, ErrScopeUnknown
	}

	for parentID := scope.parent; parentID != ""; {
		parent := agent.scopes[parentID]
		if parent == nil {
			return EntryView{}, ErrScopeUnknown
		}
		if _, shadowed := parent.keys[key]; shadowed {
			return EntryView{}, ErrKeyConflict
		}
		parentID = parent.parent
	}

	if _, exists := scope.keys[key]; !exists {
		if agent.keyCount >= b.cfg.MaxKeys {
			return EntryView{}, ErrKeyLimit
		}
		if scope.keys == nil {
			scope.keys = make(map[string]string)
		}
		scope.keys[key] = value
		agent.keyCount++
		b.stats.Keys++
	} else {
		scope.keys[key] = value
	}

	b.stats.Writes++
	b.bumpRevisionLocked()
	return EntryView{
		AgentID:  handle.AgentID,
		NodeID:   nodeID,
		Key:      key,
		Value:    value,
		Depth:    scope.view.Depth,
		Revision: b.revision,
	}, nil
}

// SetNearest stores one key in the nearest scope, starting at the given scope
// and walking towards the root, that already holds the key. When no scope on
// the chain holds the key the entry is stored in the given scope. The handle
// must belong to the live incarnation and the scope must exist.
func (b *BehaviorScopeBoard) SetNearest(handle AgentHandle, nodeID, key, value string) (entry EntryView, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	agent, resolveErr := b.resolveHandleLocked(handle)
	if resolveErr != nil {
		return EntryView{}, resolveErr
	}
	if key == "" {
		return EntryView{}, ErrInvalidArgument
	}
	start, ok := agent.scopes[nodeID]
	if !ok {
		return EntryView{}, ErrScopeUnknown
	}

	current := start
	for current != nil {
		if _, exists := current.keys[key]; exists {
			current.keys[key] = value
			b.stats.Writes++
			b.bumpRevisionLocked()
			return EntryView{
				AgentID:  handle.AgentID,
				NodeID:   current.view.NodeID,
				Key:      key,
				Value:    value,
				Depth:    current.view.Depth,
				Revision: b.revision,
			}, nil
		}
		if current.parent == "" {
			break
		}
		current = agent.scopes[current.parent]
	}

	if _, exists := start.keys[key]; !exists {
		if agent.keyCount >= b.cfg.MaxKeys {
			return EntryView{}, ErrKeyLimit
		}
		if start.keys == nil {
			start.keys = make(map[string]string)
		}
		start.keys[key] = value
		agent.keyCount++
		b.stats.Keys++
	} else {
		start.keys[key] = value
	}

	b.stats.Writes++
	b.bumpRevisionLocked()
	return EntryView{
		AgentID:  handle.AgentID,
		NodeID:   start.view.NodeID,
		Key:      key,
		Value:    value,
		Depth:    start.view.Depth,
		Revision: b.revision,
	}, nil
}

// GetBB reads one key starting at the given scope and walking towards the root.
// The handle must belong to the live incarnation and the scope must exist. A
// key that is not visible reports a miss.
func (b *BehaviorScopeBoard) GetBB(handle AgentHandle, nodeID, key string) (entry EntryView, ok bool, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	agent, resolveErr := b.resolveHandleLocked(handle)
	if resolveErr != nil {
		return EntryView{}, false, resolveErr
	}
	start, exists := agent.scopes[nodeID]
	if !exists {
		return EntryView{}, false, ErrScopeUnknown
	}

	current := start
	for current != nil {
		if value, found := current.keys[key]; found {
			return EntryView{
				AgentID:  handle.AgentID,
				NodeID:   current.view.NodeID,
				Key:      key,
				Value:    value,
				Depth:    current.view.Depth,
				Revision: b.revision,
			}, true, nil
		}
		if current.parent == "" {
			break
		}
		current = agent.scopes[current.parent]
	}
	return EntryView{}, false, nil
}

// DeleteBB removes one key stored directly in one scope. The handle must belong
// to the live incarnation, the scope must exist and the key must be stored
// there.
func (b *BehaviorScopeBoard) DeleteBB(handle AgentHandle, nodeID, key string) (err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	agent, resolveErr := b.resolveHandleLocked(handle)
	if resolveErr != nil {
		return resolveErr
	}
	if key == "" {
		return ErrInvalidArgument
	}
	scope, ok := agent.scopes[nodeID]
	if !ok {
		return ErrScopeUnknown
	}
	if _, exists := scope.keys[key]; !exists {
		return ErrKeyMissing
	}
	delete(scope.keys, key)
	agent.keyCount--
	b.stats.Keys--
	b.bumpRevisionLocked()
	return nil
}

// Keys reports every key stored directly in one scope in ascending order.
func (b *BehaviorScopeBoard) Keys(handle AgentHandle, nodeID string) (keys []string, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	agent, resolveErr := b.resolveHandleLocked(handle)
	if resolveErr != nil {
		return nil, resolveErr
	}
	scope, ok := agent.scopes[nodeID]
	if !ok {
		return nil, ErrScopeUnknown
	}
	keys = make([]string, 0, len(scope.keys))
	for key := range scope.keys {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys, nil
}

// Sweep inspects at most SweepBudget scopes, continuing where the previous pass
// stopped and wrapping at the end, and drops scopes whose agent is gone or
// whose parent chain no longer reaches a root. It reports how many scopes it
// examined, how many it dropped, how many it did not reach and how much of the
// budget was left. A pass that drops a scope advances the generation.
func (b *BehaviorScopeBoard) Sweep() (report SweepReport, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	b.stats.Sweeps++
	budget := b.cfg.SweepBudget
	if budget < 0 {
		budget = 0
	}
	report.Generation = b.generation

	total := len(b.sweepOrder)
	if total == 0 || budget == 0 {
		report.Examined = 0
		report.Repaired = 0
		report.Remaining = total
		report.BudgetLeft = budget
		return report, nil
	}
	if b.sweepAt < 0 || b.sweepAt > total {
		b.sweepAt = 0
	}

	start := b.sweepAt
	end := start + budget
	if end > total {
		end = total
	}
	segment := b.sweepOrder[start:end]
	examined := len(segment)
	repaired := 0
	hasDeadCursor := false

	for _, cursorKey := range segment {
		agentID, nodeID, parsed := parseSweepCursorKey(cursorKey)
		if !parsed {
			hasDeadCursor = true
			continue
		}
		agent, agentAlive := b.agents[agentID]
		if !agentAlive {
			hasDeadCursor = true
			continue
		}
		scope, scopeAlive := agent.scopes[nodeID]
		if !scopeAlive {
			hasDeadCursor = true
			continue
		}
		if !b.chainReachesRootLocked(agent, nodeID) {
			hasDeadCursor = true
			removedScopes, _ := b.removeSubtreeLocked(agent, nodeID)
			repaired += removedScopes
			continue
		}
		_ = scope
	}

	b.sweepAt = end
	if b.sweepAt >= total {
		b.sweepAt = 0
	}
	if hasDeadCursor {
		b.pruneSweepOrderLocked()
		b.advanceGenerationLocked()
		b.bumpRevisionLocked()
		report.Generation = b.generation
	}

	report.Examined = examined
	report.Repaired = repaired
	report.Remaining = total - end
	report.BudgetLeft = budget - examined
	return report, nil
}

// Reconcile walks the agent table and the scope table and reports whether every
// scope belongs to a live agent, every parent link reaches a root and every key
// is stored in a scope that is reachable from its agent.
func (b *BehaviorScopeBoard) Reconcile() (ReconcileReport, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	report := ReconcileReport{
		Agents:     len(b.agents),
		Generation: b.generation,
		Consistent: true,
	}
	for _, agent := range b.agents {
		report.Scopes += len(agent.scopes)
		report.Keys += agent.keyCount
		orphans, healthy := reconcileAgentLocked(agent)
		report.Orphans += orphans
		if !healthy {
			report.Consistent = false
		}
	}
	return report, nil
}

// reconcileAgentLocked validates every parent chain of one agent in linear
// time by memoizing the verdict of each node. It returns the number of scopes
// whose chain is broken and whether the whole tree satisfies the single-root
// invariant. The caller must hold b.mu.
func reconcileAgentLocked(agent *blackboardAgent) (orphans int, consistent bool) {
	const (
		stateUnseen   = 0
		stateVisiting = 1
		stateOK       = 2
		stateBroken   = 3
	)
	state := make(map[string]uint8, len(agent.scopes))

	for start := range agent.scopes {
		if state[start] != stateUnseen {
			continue
		}
		path := make([]string, 0, 8)
		current := start
		broken := false
		for {
			scope, exists := agent.scopes[current]
			if !exists {
				broken = true
				break
			}
			switch state[current] {
			case stateOK:
				for _, nodeID := range path {
					state[nodeID] = stateOK
				}
				goto nextStart
			case stateBroken:
				broken = true
				for _, nodeID := range path {
					state[nodeID] = stateBroken
				}
				goto nextStart
			case stateVisiting:
				broken = true
				for _, nodeID := range path {
					state[nodeID] = stateBroken
				}
				state[current] = stateBroken
				orphans++
				goto nextStart
			}
			state[current] = stateVisiting
			path = append(path, current)
			if scope.parent == "" {
				for _, nodeID := range path {
					state[nodeID] = stateOK
				}
				goto nextStart
			}
			current = scope.parent
		}
		if broken {
			for _, nodeID := range path {
				state[nodeID] = stateBroken
			}
			orphans += len(path)
		}
	nextStart:
	}

	rootScopes := 0
	for nodeID, scope := range agent.scopes {
		if scope.parent == "" {
			rootScopes++
			if nodeID != agent.root {
				orphans++
			}
		}
	}
	if rootScopes > 1 || (rootScopes == 0 && agent.root != "") || agent.root != "" {
		if _, rootExists := agent.scopes[agent.root]; !rootExists && agent.root != "" {
			orphans++
		}
	}
	consistent = orphans == 0
	return orphans, consistent
}

// Snapshot exports the live agents, their generations, the scope trees with
// parent links and every key-value pair as opaque bytes.
func (b *BehaviorScopeBoard) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	envelope := snapshotEnvelope{
		Magic:    snapshotMagic,
		Version:  snapshotVersion,
		BoardGen: b.generation,
		Revision: b.revision,
		Agents:   make([]snapshotAgent, 0, len(b.agents)),
	}
	agentIDs := make([]string, 0, len(b.agents))
	for agentID := range b.agents {
		agentIDs = append(agentIDs, agentID)
	}
	sort.Strings(agentIDs)

	for _, agentID := range agentIDs {
		agent := b.agents[agentID]
		payloadAgent := snapshotAgent{
			AgentID:    agentID,
			Generation: agent.generation,
			Root:       agent.root,
			Scopes:     make([]snapshotScope, 0, len(agent.scopes)),
		}
		nodeIDs := make([]string, 0, len(agent.scopes))
		for nodeID := range agent.scopes {
			nodeIDs = append(nodeIDs, nodeID)
		}
		sort.Strings(nodeIDs)
		for _, nodeID := range nodeIDs {
			scope := agent.scopes[nodeID]
			payloadAgent.Scopes = append(payloadAgent.Scopes, snapshotScope{
				NodeID: scope.view.NodeID,
				Parent: scope.parent,
				Depth:  scope.view.Depth,
				Keys:   scope.keys,
			})
		}
		envelope.Agents = append(envelope.Agents, payloadAgent)
	}

	data, err := json.Marshal(&envelope)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// decodeSnapshot parses and performs the format-level checks of one archive.
func decodeSnapshot(data []byte) (*snapshotEnvelope, error) {
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}
	envelope := new(snapshotEnvelope)
	if err := json.Unmarshal(data, envelope); err != nil {
		return nil, ErrBadSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion {
		return nil, ErrBadSnapshot
	}
	return envelope, nil
}

// buildRestoredAgent validates one payload agent tree on its own and builds the
// live scope tree that would replace it. It never touches the board.
func buildRestoredAgent(payload snapshotAgent) (*blackboardAgent, error) {
	if payload.AgentID == "" || payload.Generation == 0 {
		return nil, ErrBadSnapshot
	}
	agent := &blackboardAgent{
		view:       AgentView{AgentID: payload.AgentID, Generation: payload.Generation},
		generation: payload.Generation,
		root:       "",
		scopes:     make(map[string]*blackboardScope, len(payload.Scopes)),
	}
	if len(payload.Scopes) == 0 {
		if payload.Root != "" {
			return nil, ErrBadSnapshot
		}
		return agent, nil
	}

	for _, payloadScope := range payload.Scopes {
		if payloadScope.NodeID == "" {
			return nil, ErrBadSnapshot
		}
		if _, duplicated := agent.scopes[payloadScope.NodeID]; duplicated {
			return nil, ErrBadSnapshot
		}
		for key := range payloadScope.Keys {
			if key == "" {
				return nil, ErrBadSnapshot
			}
		}
		agent.scopes[payloadScope.NodeID] = &blackboardScope{
			view: ScopeView{
				AgentID: payload.AgentID,
				NodeID:  payloadScope.NodeID,
				Parent:  payloadScope.Parent,
				Depth:   payloadScope.Depth,
			},
			parent: payloadScope.Parent,
			keys:   payloadScope.Keys,
		}
		agent.keyCount += len(payloadScope.Keys)
	}

	rootID := ""
	for _, payloadScope := range payload.Scopes {
		current := payloadScope.NodeID
		seen := make(map[string]struct{})
		chainLength := 0
		for {
			scope := agent.scopes[current]
			if scope == nil {
				return nil, ErrBadSnapshot
			}
			if _, cycle := seen[current]; cycle {
				return nil, ErrBadSnapshot
			}
			seen[current] = struct{}{}
			chainLength++
			if scope.parent == "" {
				if rootID == "" {
					rootID = current
				} else if rootID != current {
					return nil, ErrBadSnapshot
				}
				break
			}
			current = scope.parent
			if chainLength > len(payload.Scopes)+1 {
				return nil, ErrBadSnapshot
			}
		}
		if chainLength-1 != payloadScope.Depth {
			return nil, ErrBadSnapshot
		}
	}
	if rootID == "" {
		return nil, ErrBadSnapshot
	}
	if payload.Root != "" && payload.Root != rootID {
		return nil, ErrBadSnapshot
	}
	agent.root = rootID

	for nodeID, scope := range agent.scopes {
		if scope.parent == "" {
			continue
		}
		parent := agent.scopes[scope.parent]
		if parent == nil {
			return nil, ErrBadSnapshot
		}
		if parent.children == nil {
			parent.children = make(map[string]struct{})
		}
		parent.children[nodeID] = struct{}{}
	}
	return agent, nil
}

// Restore replaces the state of every agent named by one snapshot atomically
// while keeping live agents that are absent from the payload. Every agent in the
// payload must still be live with the same generation, and every scope in the
// payload must have a parent that is either present in the payload or still
// live. A payload that names a destroyed agent, loses a parent link or is
// otherwise malformed is rejected with ErrBadSnapshot and leaves the live board
// untouched.
func (b *BehaviorScopeBoard) Restore(data []byte) (err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	defer b.countRejection(&err)

	envelope, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	type replacement struct {
		agentID string
		agent   *blackboardAgent
	}
	replacements := make([]replacement, 0, len(envelope.Agents))
	payloadAgents := make(map[string]struct{}, len(envelope.Agents))

	// Validate the whole payload against current facts before mutating anything.
	for _, payloadAgent := range envelope.Agents {
		if _, duplicated := payloadAgents[payloadAgent.AgentID]; duplicated {
			return ErrBadSnapshot
		}
		payloadAgents[payloadAgent.AgentID] = struct{}{}

		liveAgent, live := b.agents[payloadAgent.AgentID]
		if !live || liveAgent.generation != payloadAgent.Generation {
			return ErrBadSnapshot
		}
		rebuilt, buildErr := buildRestoredAgent(payloadAgent)
		if buildErr != nil {
			return buildErr
		}
		replacements = append(replacements, replacement{agentID: payloadAgent.AgentID, agent: rebuilt})
	}

	// Commit the validated replacement set atomically.
	for _, replacement := range replacements {
		b.agents[replacement.agentID] = replacement.agent
	}
	b.rebuildSweepOrderLocked()
	b.sweepAt = 0

	b.stats.Agents = len(b.agents)
	scopeTotal := 0
	keyTotal := 0
	for _, agent := range b.agents {
		scopeTotal += len(agent.scopes)
		keyTotal += agent.keyCount
	}
	b.stats.Scopes = scopeTotal
	b.stats.Keys = keyTotal
	b.bumpRevisionLocked()
	return nil
}
