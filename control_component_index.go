package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"sync"
)

const (
	controlSnapshotMagic   = "gsb/batch67-go-game-control-component-index/snapshot"
	controlSnapshotVersion = 1
)

// Errors reported by the control component index.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrNodeUnknown      = errors.New("node is not known")
	ErrNodeExists       = errors.New("node already exists")
	ErrNodeLimit        = errors.New("node capacity reached")
	ErrNodeControlled   = errors.New("node is already controlled")
	ErrNodeLost         = errors.New("node is not controlled")
	ErrNodePresent      = errors.New("node is still controlled")
	ErrEdgeUnknown      = errors.New("edge is not known")
	ErrEdgeExists       = errors.New("edge already exists")
	ErrEdgeLimit        = errors.New("edge capacity reached")
	ErrEdgeSelf         = errors.New("edge would connect a node to itself")
	ErrComponentUnknown = errors.New("component is not known")
	ErrBadSnapshot      = errors.New("malformed snapshot")
	ErrInvariant        = errors.New("component index invariant violated")
)

// ControlConfig bounds one control component index.
type ControlConfig struct {
	MaxNodes     int // nodes the index may hold at once
	MaxEdges     int // edges the index may hold at once
	ExpireBudget int // nodes one expire pass may inspect
}

// ControlNodeView reports the visible state of one control node.
type ControlNodeView struct {
	NodeID     string
	Controlled bool
	Edges      int
	Revision   uint64
}

// ControlEdgeView reports one control edge. The endpoints are reported in
// ascending identifier order.
type ControlEdgeView struct {
	From string
	To   string
}

// ControlComponentView reports the component one controlled node belongs to.
type ControlComponentView struct {
	NodeID     string
	Component  uint64
	Size       int
	Controlled int
	Generation uint64
}

// ControlComponentSummary reports one component of the controlled subgraph.
type ControlComponentSummary struct {
	Component  uint64
	Size       int
	Controlled int
	Generation uint64
}

// ExpireReport is the outcome of one bounded index expire pass.
type ExpireReport struct {
	Examined   int // nodes inspected in this pass
	Rebuilt    int // nodes whose cached component entry had to be rewritten
	Components int
	Remaining  int // nodes the pass did not reach before the cursor wrapped
	BudgetLeft int // nodes the pass was allowed to inspect but did not
	Generation uint64
}

// ReconcileReport is the outcome of one full index reconciliation.
type ReconcileReport struct {
	Nodes      int
	Controlled int
	Edges      int
	Components int
	Rewritten  int
	Consistent bool
	Generation uint64
}

// ControlStats counts the activity of one control component index.
type ControlStats struct {
	Nodes       int
	Controlled  int
	Lost        int
	Edges       int
	Components  int
	Captures    int64
	Losses      int64
	Cuts        int64
	Expirations int64
	Rejected    int64
	Revision    uint64
	Generation  uint64
}

type controlNode struct {
	view       ControlNodeView
	controlled bool
	neighbors  map[string]struct{}
}

type controlEdge struct {
	view ControlEdgeView
	key  string
}

type controlComponent struct {
	id      uint64
	members map[string]struct{}
}

type snapshotFile struct {
	Magic         string              `json:"magic"`
	Version       int                 `json:"version"`
	Config        ControlConfig       `json:"config"`
	Generation    uint64              `json:"generation"`
	Revision      uint64              `json:"revision"`
	NextComponent uint64              `json:"nextComponent"`
	ExpireAt      int                 `json:"expireAt"`
	Stats         ControlStats        `json:"stats"`
	ExpireOrder   []string            `json:"expireOrder"`
	Nodes         []snapshotNode      `json:"nodes"`
	Edges         []snapshotEdge      `json:"edges"`
	Components    []snapshotComponent `json:"components"`
}

type snapshotNode struct {
	ID         string `json:"id"`
	Controlled bool   `json:"controlled"`
	Revision   uint64 `json:"revision"`
}

type snapshotEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type snapshotComponent struct {
	ID      uint64   `json:"id"`
	Members []string `json:"members"`
}

// ControlComponentIndex arbitrates control nodes, edges, control marks,
// controlled-subgraph components and the bounded expire cursor. Every mutation
// updates the graph and its component index before the public call returns.
type ControlComponentIndex struct {
	cfg ControlConfig

	mu              sync.Mutex
	generation      uint64
	revision        uint64
	nextComponent   uint64
	nodes           map[string]*controlNode
	edges           map[string]*controlEdge
	components      map[uint64]*controlComponent
	componentOf     map[string]uint64
	expireOrder     []string
	expireAt        int
	controlledCount int
	stats           ControlStats
}

// NewControlComponentIndex builds a usable, empty index with the given bounds.
// The index starts at generation 1 and revision 0.
func NewControlComponentIndex(cfg ControlConfig) *ControlComponentIndex {
	return &ControlComponentIndex{
		cfg:         cfg,
		generation:  1,
		nodes:       make(map[string]*controlNode),
		edges:       make(map[string]*controlEdge),
		components:  make(map[uint64]*controlComponent),
		componentOf: make(map[string]uint64),
		stats:       ControlStats{Generation: 1},
	}
}

func validConfig(cfg ControlConfig) bool {
	return cfg.MaxNodes > 0 && cfg.MaxEdges > 0 && cfg.ExpireBudget > 0
}

func canonicalPair(from, to string) (string, string) {
	if from > to {
		return to, from
	}
	return from, to
}

func edgeKey(from, to string) string {
	a, b := canonicalPair(from, to)
	return strconv.Itoa(len(a)) + ":" + a + ":" + strconv.Itoa(len(b)) + ":" + b
}

func sortedMemberIDs(members map[string]struct{}) []string {
	result := make([]string, 0, len(members))
	for memberID := range members {
		result = append(result, memberID)
	}
	sort.Strings(result)
	return result
}

func sortStringPartitions(partitions [][]string) {
	sort.Slice(partitions, func(i, j int) bool {
		left, right := partitions[i], partitions[j]
		limit := len(left)
		if len(right) < limit {
			limit = len(right)
		}
		for index := 0; index < limit; index++ {
			if left[index] != right[index] {
				return left[index] < right[index]
			}
		}
		return len(left) < len(right)
	})
}

func sameStringPartitions(left, right [][]string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if len(left[index]) != len(right[index]) {
			return false
		}
		for member := range left[index] {
			if left[index][member] != right[index][member] {
				return false
			}
		}
	}
	return true
}

func (c *ControlComponentIndex) nodeViewLocked(node *controlNode) ControlNodeView {
	view := node.view
	view.Controlled = node.controlled
	view.Edges = len(node.neighbors)
	return view
}

func (c *ControlComponentIndex) allocateComponentIDLocked() uint64 {
	c.nextComponent++
	return c.nextComponent
}

func (c *ControlComponentIndex) installComponentLocked(members []string) *controlComponent {
	componentID := c.allocateComponentIDLocked()
	component := &controlComponent{
		id:      componentID,
		members: make(map[string]struct{}, len(members)),
	}
	for _, memberID := range members {
		component.members[memberID] = struct{}{}
		c.componentOf[memberID] = componentID
	}
	c.components[componentID] = component
	return component
}

func (c *ControlComponentIndex) mergeComponentsLocked(firstID, secondID uint64) uint64 {
	if firstID == secondID {
		return firstID
	}
	first := c.components[firstID]
	second := c.components[secondID]
	if first == nil || second == nil {
		return firstID
	}

	keepID, dropID := firstID, secondID
	if len(first.members) < len(second.members) ||
		(len(first.members) == len(second.members) && firstID > secondID) {
		keepID, dropID = secondID, firstID
	}
	keep := c.components[keepID]
	drop := c.components[dropID]
	for memberID := range drop.members {
		keep.members[memberID] = struct{}{}
		c.componentOf[memberID] = keepID
	}
	delete(c.components, dropID)
	return keepID
}

// collectPartitionsLocked returns the connected pieces induced by allowed.
// The caller supplies the current component's members, so a split only walks
// the component affected by a loss or cut rather than the whole node table.
func (c *ControlComponentIndex) collectPartitionsLocked(allowed map[string]struct{}) [][]string {
	seeds := make([]string, 0, len(allowed))
	for nodeID := range allowed {
		seeds = append(seeds, nodeID)
	}
	sort.Strings(seeds)

	visited := make(map[string]struct{}, len(allowed))
	partitions := make([][]string, 0)
	for _, seed := range seeds {
		if _, seen := visited[seed]; seen {
			continue
		}
		seedNode := c.nodes[seed]
		if seedNode == nil || !seedNode.controlled {
			continue
		}

		queue := []string{seed}
		visited[seed] = struct{}{}
		part := make([]string, 0)
		for len(queue) > 0 {
			nodeID := queue[0]
			queue = queue[1:]
			part = append(part, nodeID)

			current := c.nodes[nodeID]
			if current == nil {
				continue
			}
			for neighborID := range current.neighbors {
				if _, inAllowed := allowed[neighborID]; !inAllowed {
					continue
				}
				if _, seen := visited[neighborID]; seen {
					continue
				}
				neighbor := c.nodes[neighborID]
				if neighbor == nil || !neighbor.controlled {
					continue
				}
				visited[neighborID] = struct{}{}
				queue = append(queue, neighborID)
			}
		}
		sort.Strings(part)
		partitions = append(partitions, part)
	}
	return partitions
}

func (c *ControlComponentIndex) repartitionComponentLocked(componentID uint64) {
	old := c.components[componentID]
	if old == nil {
		return
	}
	partitions := c.collectPartitionsLocked(old.members)
	delete(c.components, componentID)
	for _, members := range partitions {
		c.installComponentLocked(members)
	}
}

func (c *ControlComponentIndex) expectedPartitionsLocked() [][]string {
	allowed := make(map[string]struct{}, c.controlledCount)
	for nodeID, node := range c.nodes {
		if node.controlled {
			allowed[nodeID] = struct{}{}
		}
	}
	return c.collectPartitionsLocked(allowed)
}

func (c *ControlComponentIndex) currentPartitionSlicesLocked() [][]string {
	partitions := make([][]string, 0, len(c.components))
	for _, component := range c.components {
		partitions = append(partitions, sortedMemberIDs(component.members))
	}
	sortStringPartitions(partitions)
	return partitions
}

func (c *ControlComponentIndex) partitionsMatchLocked(expected [][]string) bool {
	sortStringPartitions(expected)
	current := c.currentPartitionSlicesLocked()
	return sameStringPartitions(expected, current)
}

func (c *ControlComponentIndex) rebuildAllComponentsLocked() int {
	expected := c.expectedPartitionsLocked()
	rewritten := c.controlledCount
	c.components = make(map[uint64]*controlComponent)
	c.componentOf = make(map[string]uint64)
	for _, members := range expected {
		c.installComponentLocked(members)
	}
	return rewritten
}

// Config returns the bounds the index was built with.
func (c *ControlComponentIndex) Config() (ControlConfig, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg, nil
}

// Configure replaces the bounds without touching graph state. Every bound must
// be positive. A successful configuration advances the generation.
func (c *ControlComponentIndex) Configure(cfg ControlConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !validConfig(cfg) {
		c.stats.Rejected++
		return ErrInvalidArgument
	}
	c.cfg = cfg
	c.generation++
	return nil
}

// Generation reports the current index generation.
func (c *ControlComponentIndex) Generation() (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation, nil
}

// Revision reports the current revision of the graph.
func (c *ControlComponentIndex) Revision() (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revision, nil
}

// Stats returns the counters and current gauges of the index.
func (c *ControlComponentIndex) Stats() (ControlStats, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Nodes = len(c.nodes)
	stats.Controlled = c.controlledCount
	stats.Edges = len(c.edges)
	stats.Components = len(c.components)
	stats.Revision = c.revision
	stats.Generation = c.generation
	return stats, nil
}

func (c *ControlComponentIndex) insertExpireOrderLocked(nodeID string) {
	position := sort.SearchStrings(c.expireOrder, nodeID)
	previousLength := len(c.expireOrder)
	c.expireOrder = append(c.expireOrder, "")
	copy(c.expireOrder[position+1:], c.expireOrder[position:])
	c.expireOrder[position] = nodeID
	if previousLength > 0 && position <= c.expireAt {
		c.expireAt++
	}
}

func (c *ControlComponentIndex) removeExpireOrderLocked(nodeID string) {
	position := sort.SearchStrings(c.expireOrder, nodeID)
	if position >= len(c.expireOrder) || c.expireOrder[position] != nodeID {
		return
	}
	previousLength := len(c.expireOrder)
	c.expireOrder = append(c.expireOrder[:position], c.expireOrder[position+1:]...)
	if previousLength == 1 {
		c.expireAt = 0
		return
	}
	if position < c.expireAt {
		c.expireAt--
	}
	if c.expireAt >= len(c.expireOrder) {
		c.expireAt = 0
	}
}

// AddNode registers one uncontrolled node.
func (c *ControlComponentIndex) AddNode(nodeID string) (ControlNodeView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	view, err := c.addNodeLocked(nodeID)
	if err != nil {
		c.stats.Rejected++
		return ControlNodeView{}, err
	}
	return view, nil
}

func (c *ControlComponentIndex) addNodeLocked(nodeID string) (ControlNodeView, error) {
	if nodeID == "" {
		return ControlNodeView{}, ErrInvalidArgument
	}
	if _, exists := c.nodes[nodeID]; exists {
		return ControlNodeView{}, ErrNodeExists
	}
	if c.cfg.MaxNodes <= 0 || len(c.nodes) >= c.cfg.MaxNodes {
		return ControlNodeView{}, ErrNodeLimit
	}

	c.revision++
	node := &controlNode{
		view: ControlNodeView{
			NodeID:   nodeID,
			Revision: c.revision,
		},
		neighbors: make(map[string]struct{}),
	}
	c.nodes[nodeID] = node
	c.insertExpireOrderLocked(nodeID)
	return c.nodeViewLocked(node), nil
}

// RemoveNode removes an uncontrolled node and all incident edges.
func (c *ControlComponentIndex) RemoveNode(nodeID string) (ControlNodeView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	view, err := c.removeNodeLocked(nodeID)
	if err != nil {
		c.stats.Rejected++
		return ControlNodeView{}, err
	}
	return view, nil
}

func (c *ControlComponentIndex) removeNodeLocked(nodeID string) (ControlNodeView, error) {
	node, exists := c.nodes[nodeID]
	if !exists {
		return ControlNodeView{}, ErrNodeUnknown
	}
	if node.controlled {
		return ControlNodeView{}, ErrNodePresent
	}

	c.revision++
	for neighborID := range node.neighbors {
		key := edgeKey(nodeID, neighborID)
		delete(c.edges, key)
		if neighbor := c.nodes[neighborID]; neighbor != nil {
			delete(neighbor.neighbors, node.view.NodeID)
			neighbor.view.Revision = c.revision
		}
	}
	delete(c.nodes, nodeID)
	c.removeExpireOrderLocked(nodeID)
	return ControlNodeView{
		NodeID:     nodeID,
		Controlled: false,
		Edges:      0,
		Revision:   c.revision,
	}, nil
}

// Node reports one registered control node. Unknown nodes are reported as
// false with a nil error.
func (c *ControlComponentIndex) Node(nodeID string) (ControlNodeView, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	node, exists := c.nodes[nodeID]
	if !exists {
		return ControlNodeView{}, false, nil
	}
	return c.nodeViewLocked(node), true, nil
}

// Nodes reports every registered node in ascending identifier order.
func (c *ControlComponentIndex) Nodes() ([]ControlNodeView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make([]ControlNodeView, 0, len(c.expireOrder))
	for _, nodeID := range c.expireOrder {
		node := c.nodes[nodeID]
		if node == nil {
			continue
		}
		result = append(result, c.nodeViewLocked(node))
	}
	return result, nil
}

// AddEdge registers one undirected edge between two existing distinct nodes.
func (c *ControlComponentIndex) AddEdge(from, to string) (ControlEdgeView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	view, err := c.addEdgeLocked(from, to)
	if err != nil {
		c.stats.Rejected++
		return ControlEdgeView{}, err
	}
	return view, nil
}

func (c *ControlComponentIndex) addEdgeLocked(from, to string) (ControlEdgeView, error) {
	if from == "" || to == "" {
		return ControlEdgeView{}, ErrInvalidArgument
	}
	firstID, secondID := canonicalPair(from, to)
	if firstID == secondID {
		return ControlEdgeView{}, ErrEdgeSelf
	}
	first := c.nodes[firstID]
	second := c.nodes[secondID]
	if first == nil {
		return ControlEdgeView{}, ErrNodeUnknown
	}
	if second == nil {
		return ControlEdgeView{}, ErrNodeUnknown
	}

	key := edgeKey(firstID, secondID)
	if _, exists := c.edges[key]; exists {
		return ControlEdgeView{}, ErrEdgeExists
	}
	if c.cfg.MaxEdges <= 0 || len(c.edges) >= c.cfg.MaxEdges {
		return ControlEdgeView{}, ErrEdgeLimit
	}

	c.revision++
	edge := &controlEdge{
		key: key,
		view: ControlEdgeView{
			From: first.view.NodeID,
			To:   second.view.NodeID,
		},
	}
	c.edges[key] = edge
	first.neighbors[second.view.NodeID] = struct{}{}
	second.neighbors[first.view.NodeID] = struct{}{}
	first.view.Revision = c.revision
	second.view.Revision = c.revision

	if first.controlled && second.controlled {
		firstComponent := c.componentOf[first.view.NodeID]
		secondComponent := c.componentOf[second.view.NodeID]
		if firstComponent != secondComponent {
			c.mergeComponentsLocked(firstComponent, secondComponent)
		}
	}
	return edge.view, nil
}

// CutEdge removes one registered edge and immediately repairs the controlled
// component partition if the edge belonged to the controlled subgraph.
func (c *ControlComponentIndex) CutEdge(from, to string) (ControlEdgeView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	view, err := c.cutEdgeLocked(from, to)
	if err != nil {
		c.stats.Rejected++
		return ControlEdgeView{}, err
	}
	return view, nil
}

func (c *ControlComponentIndex) cutEdgeLocked(from, to string) (ControlEdgeView, error) {
	if from == "" || to == "" {
		return ControlEdgeView{}, ErrInvalidArgument
	}
	firstID, secondID := canonicalPair(from, to)
	first := c.nodes[firstID]
	second := c.nodes[secondID]
	if first == nil {
		return ControlEdgeView{}, ErrNodeUnknown
	}
	if second == nil {
		return ControlEdgeView{}, ErrNodeUnknown
	}

	key := edgeKey(firstID, secondID)
	edge, exists := c.edges[key]
	if !exists {
		return ControlEdgeView{}, ErrEdgeUnknown
	}

	c.revision++
	delete(c.edges, key)
	delete(first.neighbors, second.view.NodeID)
	delete(second.neighbors, first.view.NodeID)
	c.stats.Cuts++
	first.view.Revision = c.revision
	second.view.Revision = c.revision

	if first.controlled && second.controlled {
		c.repartitionComponentLocked(c.componentOf[first.view.NodeID])
	}
	return edge.view, nil
}

// Edge reports one edge. Unknown edges are reported as false with nil error.
func (c *ControlComponentIndex) Edge(from, to string) (ControlEdgeView, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := edgeKey(from, to)
	edge, exists := c.edges[key]
	if !exists {
		return ControlEdgeView{}, false, nil
	}
	return edge.view, true, nil
}

// Edges reports every edge in ascending endpoint order.
func (c *ControlComponentIndex) Edges() ([]ControlEdgeView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make([]ControlEdgeView, 0, len(c.edges))
	for _, edge := range c.edges {
		result = append(result, edge.view)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].From != result[j].From {
			return result[i].From < result[j].From
		}
		return result[i].To < result[j].To
	})
	return result, nil
}

// Capture marks an existing uncontrolled node as controlled and joins it to
// the current controlled components of its neighbors.
func (c *ControlComponentIndex) Capture(nodeID string) (ControlNodeView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	view, err := c.captureLocked(nodeID)
	if err != nil {
		c.stats.Rejected++
		return ControlNodeView{}, err
	}
	return view, nil
}

func (c *ControlComponentIndex) captureLocked(nodeID string) (ControlNodeView, error) {
	node, exists := c.nodes[nodeID]
	if !exists {
		return ControlNodeView{}, ErrNodeUnknown
	}
	if node.controlled {
		return ControlNodeView{}, ErrNodeControlled
	}

	c.revision++
	node.controlled = true
	c.controlledCount++
	c.stats.Captures++
	node.view.Revision = c.revision

	currentComponent := c.allocateComponentIDLocked()
	component := &controlComponent{
		id:      currentComponent,
		members: map[string]struct{}{node.view.NodeID: {}},
	}
	c.components[currentComponent] = component
	c.componentOf[node.view.NodeID] = currentComponent

	for neighborID := range node.neighbors {
		neighbor := c.nodes[neighborID]
		if neighbor == nil || !neighbor.controlled {
			continue
		}
		neighborComponent := c.componentOf[neighborID]
		if neighborComponent == 0 || neighborComponent == currentComponent {
			continue
		}
		currentComponent = c.mergeComponentsLocked(currentComponent, neighborComponent)
	}
	return c.nodeViewLocked(node), nil
}

// LoseNode marks one controlled node as lost and splits its old component into
// the connected pieces of the remaining controlled induced subgraph.
func (c *ControlComponentIndex) LoseNode(nodeID string) (ControlNodeView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	view, err := c.loseNodeLocked(nodeID)
	if err != nil {
		c.stats.Rejected++
		return ControlNodeView{}, err
	}
	return view, nil
}

func (c *ControlComponentIndex) loseNodeLocked(nodeID string) (ControlNodeView, error) {
	node, exists := c.nodes[nodeID]
	if !exists {
		return ControlNodeView{}, ErrNodeUnknown
	}
	if !node.controlled {
		return ControlNodeView{}, ErrNodeLost
	}

	c.revision++
	node.controlled = false
	c.controlledCount--
	c.stats.Lost++
	c.stats.Losses++
	node.view.Revision = c.revision

	memberID := node.view.NodeID
	oldComponentID := c.componentOf[memberID]
	oldComponent := c.components[oldComponentID]
	delete(c.componentOf, memberID)
	if oldComponent != nil {
		delete(oldComponent.members, memberID)
		c.repartitionComponentLocked(oldComponentID)
	}
	return c.nodeViewLocked(node), nil
}

// Controlled reports whether one registered node is controlled.
func (c *ControlComponentIndex) Controlled(nodeID string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	node, exists := c.nodes[nodeID]
	if !exists {
		c.stats.Rejected++
		return false, ErrNodeUnknown
	}
	return node.controlled, nil
}

// ControlledCount reports the current number of controlled nodes.
func (c *ControlComponentIndex) ControlledCount() (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.controlledCount, nil
}

// Component reports the current component of a controlled node using an O(1)
// index lookup; it never enumerates the component's members.
func (c *ControlComponentIndex) Component(nodeID string) (ControlComponentView, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	node, exists := c.nodes[nodeID]
	if !exists {
		c.stats.Rejected++
		return ControlComponentView{}, ErrNodeUnknown
	}
	if !node.controlled {
		c.stats.Rejected++
		return ControlComponentView{}, ErrNodeLost
	}
	componentID := c.componentOf[node.view.NodeID]
	component := c.components[componentID]
	if component == nil {
		c.stats.Rejected++
		return ControlComponentView{}, ErrInvariant
	}
	return ControlComponentView{
		NodeID:     node.view.NodeID,
		Component:  componentID,
		Size:       len(component.members),
		Controlled: len(component.members),
		Generation: c.generation,
	}, nil
}

// Components reports all current controlled components in ascending ID order.
func (c *ControlComponentIndex) Components() ([]ControlComponentSummary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	componentIDs := make([]uint64, 0, len(c.components))
	for componentID := range c.components {
		componentIDs = append(componentIDs, componentID)
	}
	sort.Slice(componentIDs, func(i, j int) bool {
		return componentIDs[i] < componentIDs[j]
	})
	result := make([]ControlComponentSummary, 0, len(componentIDs))
	for _, componentID := range componentIDs {
		component := c.components[componentID]
		result = append(result, ControlComponentSummary{
			Component:  componentID,
			Size:       len(component.members),
			Controlled: len(component.members),
			Generation: c.generation,
		})
	}
	return result, nil
}

// NodesInComponent returns the deterministic ascending member list.
func (c *ControlComponentIndex) NodesInComponent(componentID uint64) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	component, exists := c.components[componentID]
	if !exists {
		c.stats.Rejected++
		return nil, ErrComponentUnknown
	}
	return sortedMemberIDs(component.members), nil
}

// ComponentSize reports the number of controlled nodes in one component.
func (c *ControlComponentIndex) ComponentSize(componentID uint64) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	component, exists := c.components[componentID]
	if !exists {
		c.stats.Rejected++
		return 0, ErrComponentUnknown
	}
	return len(component.members), nil
}

// Articulation reports whether removing the queried controlled node would
// disconnect its current controlled induced component. A deletion reachability
// check is equivalent to the articulation-point definition for this one node.
func (c *ControlComponentIndex) Articulation(nodeID string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	node, exists := c.nodes[nodeID]
	if !exists {
		c.stats.Rejected++
		return false, ErrNodeUnknown
	}
	if !node.controlled {
		c.stats.Rejected++
		return false, ErrNodeLost
	}
	componentID := c.componentOf[node.view.NodeID]
	component := c.components[componentID]
	if component == nil {
		c.stats.Rejected++
		return false, ErrInvariant
	}
	if len(component.members) <= 1 {
		return false, nil
	}

	startID := ""
	for neighborID := range node.neighbors {
		neighbor := c.nodes[neighborID]
		if neighbor != nil && neighbor.controlled {
			startID = neighborID
			break
		}
	}
	if startID == "" {
		return false, nil
	}

	visited := map[string]struct{}{node.view.NodeID: {}}
	queue := []string{startID}
	visited[startID] = struct{}{}
	reached := 0
	for len(queue) > 0 {
		currentID := queue[0]
		queue = queue[1:]
		reached++
		current := c.nodes[currentID]
		if current == nil {
			continue
		}
		for neighborID := range current.neighbors {
			if _, inComponent := component.members[neighborID]; !inComponent {
				continue
			}
			if _, seen := visited[neighborID]; seen {
				continue
			}
			neighbor := c.nodes[neighborID]
			if neighbor == nil || !neighbor.controlled {
				continue
			}
			visited[neighborID] = struct{}{}
			queue = append(queue, neighborID)
		}
	}
	return reached != len(component.members)-1, nil
}

func (c *ControlComponentIndex) expireEntryConsistentLocked(nodeID string) bool {
	node := c.nodes[nodeID]
	if node == nil {
		return false
	}
	componentID, indexed := c.componentOf[nodeID]
	if !node.controlled {
		return !indexed
	}
	if !indexed {
		return false
	}
	component := c.components[componentID]
	if component == nil {
		return false
	}
	_, member := component.members[nodeID]
	return member
}

// Expire inspects one contiguous cursor segment of at most ExpireBudget
// nodes. The cursor advances to the segment end and wraps on the next pass
// after reaching the table end. Its work is proportional only to the budget.
func (c *ControlComponentIndex) Expire() (ExpireReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.stats.Expirations++
	budget := c.cfg.ExpireBudget
	if budget < 0 {
		budget = 0
	}
	report := ExpireReport{
		Components: len(c.components),
		BudgetLeft: budget,
		Generation: c.generation,
	}

	total := len(c.expireOrder)
	if total == 0 || budget == 0 {
		report.Remaining = total
		return report, nil
	}
	if c.expireAt < 0 || c.expireAt >= total {
		c.expireAt = 0
	}

	start := c.expireAt
	end := start + budget
	if end > total {
		end = total
	}

	rebuilt := 0
	repairScheduled := false
	for index := start; index < end; index++ {
		nodeID := c.expireOrder[index]
		report.Examined++
		if c.expireEntryConsistentLocked(nodeID) {
			continue
		}
		if !repairScheduled {
			rebuilt += c.rebuildAllComponentsLocked()
			repairScheduled = true
			c.generation++
		}
	}

	c.expireAt = end
	report.Remaining = total - end
	report.BudgetLeft = budget - report.Examined
	report.Components = len(c.components)
	report.Rebuilt = rebuilt
	report.Generation = c.generation
	if c.expireAt >= total {
		c.expireAt = 0
	}
	return report, nil
}

// Reconcile rebuilds the controlled component partition from the graph and
// reports whether the cached partition already matched. A mismatch replaces the
// index and advances the generation.
func (c *ControlComponentIndex) Reconcile() (ReconcileReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	expected := c.expectedPartitionsLocked()
	report := ReconcileReport{
		Nodes:      len(c.nodes),
		Controlled: c.controlledCount,
		Edges:      len(c.edges),
		Components: len(expected),
		Generation: c.generation,
	}
	if c.partitionsMatchLocked(expected) {
		report.Consistent = true
		return report, nil
	}

	report.Rewritten = c.rebuildAllComponentsLocked()
	c.generation++
	report.Consistent = false
	report.Components = len(c.components)
	report.Generation = c.generation
	return report, nil
}

func (c *ControlComponentIndex) snapshotDTOLocked() snapshotFile {
	stats := c.stats
	stats.Nodes = len(c.nodes)
	stats.Controlled = c.controlledCount
	stats.Edges = len(c.edges)
	stats.Components = len(c.components)
	stats.Revision = c.revision
	stats.Generation = c.generation

	nodes := make([]snapshotNode, 0, len(c.expireOrder))
	for _, nodeID := range c.expireOrder {
		node := c.nodes[nodeID]
		if node == nil {
			continue
		}
		nodes = append(nodes, snapshotNode{
			ID:         node.view.NodeID,
			Controlled: node.controlled,
			Revision:   node.view.Revision,
		})
	}

	edges := make([]snapshotEdge, 0, len(c.edges))
	for _, edge := range c.edges {
		edges = append(edges, snapshotEdge{From: edge.view.From, To: edge.view.To})
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})

	componentIDs := make([]uint64, 0, len(c.components))
	for componentID := range c.components {
		componentIDs = append(componentIDs, componentID)
	}
	sort.Slice(componentIDs, func(i, j int) bool {
		return componentIDs[i] < componentIDs[j]
	})
	components := make([]snapshotComponent, 0, len(componentIDs))
	for _, componentID := range componentIDs {
		component := c.components[componentID]
		components = append(components, snapshotComponent{
			ID:      componentID,
			Members: sortedMemberIDs(component.members),
		})
	}

	return snapshotFile{
		Magic:         controlSnapshotMagic,
		Version:       controlSnapshotVersion,
		Config:        c.cfg,
		Generation:    c.generation,
		Revision:      c.revision,
		NextComponent: c.nextComponent,
		ExpireAt:      c.expireAt,
		Stats:         stats,
		ExpireOrder:   append([]string(nil), c.expireOrder...),
		Nodes:         nodes,
		Edges:         edges,
		Components:    components,
	}
}

// Snapshot exports a complete, deterministic and opaque JSON payload.
func (c *ControlComponentIndex) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return json.Marshal(c.snapshotDTOLocked())
}

func decodeControlSnapshot(data []byte) (*ControlComponentIndex, error) {
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}
	var raw snapshotFile
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, ErrBadSnapshot
	}
	if raw.Magic != controlSnapshotMagic || raw.Version != controlSnapshotVersion {
		return nil, ErrBadSnapshot
	}
	if !validConfig(raw.Config) || raw.Generation == 0 {
		return nil, ErrBadSnapshot
	}

	nodeCount := len(raw.Nodes)
	nodes := make(map[string]*controlNode, nodeCount)
	for _, item := range raw.Nodes {
		if item.ID == "" {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := nodes[item.ID]; duplicate {
			return nil, ErrBadSnapshot
		}
		nodes[item.ID] = &controlNode{
			view: ControlNodeView{
				NodeID:     item.ID,
				Controlled: item.Controlled,
				Revision:   item.Revision,
			},
			controlled: item.Controlled,
			neighbors:  make(map[string]struct{}),
		}
	}

	if len(raw.ExpireOrder) != nodeCount || !sort.StringsAreSorted(raw.ExpireOrder) {
		return nil, ErrBadSnapshot
	}
	orderSeen := make(map[string]struct{}, nodeCount)
	for _, nodeID := range raw.ExpireOrder {
		if nodeID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := nodes[nodeID]; !exists {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := orderSeen[nodeID]; duplicate {
			return nil, ErrBadSnapshot
		}
		orderSeen[nodeID] = struct{}{}
	}

	edges := make(map[string]*controlEdge, len(raw.Edges))
	edgeKeys := make(map[string]struct{}, len(raw.Edges))
	for _, item := range raw.Edges {
		if item.From == "" || item.To == "" {
			return nil, ErrBadSnapshot
		}
		fromID, toID := canonicalPair(item.From, item.To)
		if fromID == toID {
			return nil, ErrBadSnapshot
		}
		from := nodes[fromID]
		to := nodes[toID]
		if from == nil || to == nil {
			return nil, ErrBadSnapshot
		}
		key := edgeKey(fromID, toID)
		if _, duplicate := edgeKeys[key]; duplicate {
			return nil, ErrBadSnapshot
		}
		edgeKeys[key] = struct{}{}
		edges[key] = &controlEdge{
			key: key,
			view: ControlEdgeView{
				From: from.view.NodeID,
				To:   to.view.NodeID,
			},
		}
		from.neighbors[to.view.NodeID] = struct{}{}
		to.neighbors[from.view.NodeID] = struct{}{}
	}

	components := make(map[uint64]*controlComponent, len(raw.Components))
	componentOf := make(map[string]uint64, nodeCount)
	controlledCount := 0
	for _, item := range raw.Components {
		if item.ID == 0 {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := components[item.ID]; duplicate {
			return nil, ErrBadSnapshot
		}
		if len(item.Members) == 0 {
			return nil, ErrBadSnapshot
		}
		members := make(map[string]struct{}, len(item.Members))
		for _, memberID := range item.Members {
			if memberID == "" {
				return nil, ErrBadSnapshot
			}
			node := nodes[memberID]
			if node == nil || !node.controlled {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := members[memberID]; duplicate {
				return nil, ErrBadSnapshot
			}
			if existing, assigned := componentOf[memberID]; assigned && existing != item.ID {
				return nil, ErrBadSnapshot
			}
			members[memberID] = struct{}{}
			componentOf[memberID] = item.ID
		}
		components[item.ID] = &controlComponent{id: item.ID, members: members}
	}

	for nodeID, node := range nodes {
		_, assigned := componentOf[nodeID]
		if node.controlled {
			controlledCount++
			if !assigned {
				return nil, ErrBadSnapshot
			}
		} else if assigned {
			return nil, ErrBadSnapshot
		}
	}

	if raw.ExpireAt < 0 || (nodeCount > 0 && raw.ExpireAt >= nodeCount) {
		return nil, ErrBadSnapshot
	}

	candidate := &ControlComponentIndex{
		cfg:             raw.Config,
		generation:      raw.Generation,
		revision:        raw.Revision,
		nodes:           nodes,
		edges:           edges,
		components:      components,
		componentOf:     componentOf,
		expireOrder:     append([]string(nil), raw.ExpireOrder...),
		expireAt:        raw.ExpireAt,
		controlledCount: controlledCount,
		stats:           raw.Stats,
	}
	expected := candidate.expectedPartitionsLocked()
	if !candidate.partitionsMatchLocked(expected) {
		return nil, ErrBadSnapshot
	}

	maxComponentID := uint64(0)
	for componentID := range components {
		if componentID > maxComponentID {
			maxComponentID = componentID
		}
	}
	if raw.NextComponent > maxComponentID {
		candidate.nextComponent = raw.NextComponent
	} else {
		candidate.nextComponent = maxComponentID + 1
	}
	candidate.stats.Generation = raw.Generation
	candidate.stats.Revision = raw.Revision
	return candidate, nil
}

// Restore atomically replaces all state with a validated snapshot. Any invalid
// payload returns ErrBadSnapshot and leaves the live index unchanged.
func (c *ControlComponentIndex) Restore(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	candidate, err := decodeControlSnapshot(data)
	if err != nil {
		c.stats.Rejected++
		return ErrBadSnapshot
	}

	c.cfg = candidate.cfg
	c.generation = candidate.generation
	c.revision = candidate.revision
	c.nextComponent = candidate.nextComponent
	c.nodes = candidate.nodes
	c.edges = candidate.edges
	c.components = candidate.components
	c.componentOf = candidate.componentOf
	c.expireOrder = candidate.expireOrder
	c.expireAt = candidate.expireAt
	c.controlledCount = candidate.controlledCount
	c.stats = candidate.stats
	return nil
}
