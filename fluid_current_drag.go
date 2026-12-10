package task

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"sync"
)

// Errors reported by the water current field.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrCurrentExists   = errors.New("current cell already registered")
	ErrCurrentMissing  = errors.New("current cell not registered")
	ErrCellLimit       = errors.New("current cell budget reached")
	ErrGateExists      = errors.New("gate already registered")
	ErrGateMissing     = errors.New("gate not registered")
	ErrGateState       = errors.New("gate is already in that state")
	ErrGateLimit       = errors.New("gate budget reached")
	ErrEntityExists    = errors.New("entity already registered")
	ErrEntityMissing   = errors.New("entity not registered")
	ErrEntityLimit     = errors.New("entity capacity reached")
	ErrCellDry         = errors.New("cell carries no current")
	ErrCellMismatch    = errors.New("entity does not stand on that cell")
	ErrFieldStale      = errors.New("sample predates the current field generation")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Flow directions understood by the field.
const (
	FlowEast  = "east"
	FlowWest  = "west"
	FlowNorth = "north"
	FlowSouth = "south"
	FlowStill = "still"
)

// FluidConfig bounds one water current field.
type FluidConfig struct {
	MaxCells      int // current cells the field may hold
	MaxGates      int // gates the field may hold
	MaxEntities   int // entities the field may track
	RebuildBudget int // cells one bounded rebuild pass may re-derive
}

// CurrentSpec registers one current cell.
type CurrentSpec struct {
	ID       string
	Dir      string
	Velocity float64
	GateID   string
}

// FlowCell is the visible state of one current cell.
type FlowCell struct {
	ID       string
	Dir      string
	GateID   string
	Velocity float64
	Dry      bool
	Epoch    uint64
}

// GateView is the visible state of one gate.
type GateView struct {
	ID    string
	Open  bool
	Cells int
	Epoch uint64
}

// EntityView is the visible state of one drifting entity.
type EntityView struct {
	ID       string
	CellID   string
	X        float64
	Y        float64
	Sampled  uint64
	Revision uint64
}

// CurrentSample is the flow one entity reads at one cell.
type CurrentSample struct {
	EntityID   string
	CellID     string
	Dir        string
	Velocity   float64
	DX         float64
	DY         float64
	Dry        bool
	Generation uint64
	Revision   uint64
}

// DragReport is the outcome of one drag step.
type DragReport struct {
	EntityID   string
	CellID     string
	FromX      float64
	FromY      float64
	ToX        float64
	ToY        float64
	DX         float64
	DY         float64
	Generation uint64
	Revision   uint64
}

// FieldReport is the outcome of one bounded rebuild pass.
type FieldReport struct {
	Cells      int
	Flowing    int
	Dry        int
	Gates      int
	Rebuilt    int
	BudgetLeft int
	Generation uint64
	Revision   uint64
}

// FluidStats counts the activity of one field.
type FluidStats struct {
	Cells      int
	Flowing    int
	Dry        int
	Gates      int
	OpenGates  int
	Entities   int
	Samples    int64
	Steps      int64
	Rebuilds   int64
	Rejected   int64
	Distance   float64
	Generation uint64
	Revision   uint64
}

type fluidCell struct {
	id       string
	dir      string
	velocity float64
	gateID   string
	epoch    uint64
}

type fluidGate struct {
	id    string
	open  bool
	epoch uint64
	cells []string
}

type fluidEntity struct {
	view      EntityView
	sample    CurrentSample
	hasSample bool
}

const snapshotFormat = "gsb-batch67-go-game-fluid-current-drag"
const snapshotVersion = 1

type snapshotData struct {
	Format        string           `json:"format"`
	Version       int              `json:"version"`
	Config        FluidConfig      `json:"config"`
	Generation    uint64           `json:"generation"`
	Revision      uint64           `json:"revision"`
	RebuildCursor int              `json:"rebuild_cursor"`
	Stats         FluidStats       `json:"stats"`
	Gates         []snapshotGate   `json:"gates"`
	Cells         []snapshotCell   `json:"cells"`
	Entities      []snapshotEntity `json:"entities"`
}

type snapshotGate struct {
	ID    string `json:"id"`
	Open  bool   `json:"open"`
	Epoch uint64 `json:"epoch"`
}

type snapshotCell struct {
	ID       string  `json:"id"`
	Dir      string  `json:"dir"`
	Velocity float64 `json:"velocity"`
	GateID   string  `json:"gate_id"`
	Epoch    uint64  `json:"epoch"`
}

type snapshotEntity struct {
	View   EntityView     `json:"view"`
	Sample *CurrentSample `json:"sample,omitempty"`
}

// FluidCurrentField tracks registered current cells, gates, drifting entities
// and the derived field index they share.
type FluidCurrentField struct {
	cfg FluidConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	stats      FluidStats

	cells       map[string]*fluidCell
	cellOrder   []string
	gates       map[string]*fluidGate
	gateOrder   []string
	entities    map[string]*fluidEntity
	entityOrder []string

	rebuildCursor int
}

// NewFluidCurrentField builds an empty field with the given bounds.
func NewFluidCurrentField(cfg FluidConfig) *FluidCurrentField {
	return &FluidCurrentField{
		cfg:        cfg,
		generation: 1,
		stats:      FluidStats{Generation: 1},
		cells:      make(map[string]*fluidCell),
		gates:      make(map[string]*fluidGate),
		entities:   make(map[string]*fluidEntity),
	}
}

func validFluidConfig(cfg FluidConfig) bool {
	return cfg.MaxCells > 0 && cfg.MaxGates > 0 && cfg.MaxEntities > 0 && cfg.RebuildBudget > 0
}

func validIdentifier(id string) bool {
	return id != ""
}

func validVelocity(velocity float64) bool {
	return !math.IsNaN(velocity) && !math.IsInf(velocity, 0) && velocity > 0
}

func validDirection(dir string) bool {
	switch dir {
	case FlowEast, FlowWest, FlowNorth, FlowSouth, FlowStill:
		return true
	default:
		return false
	}
}

func directionVector(dir string) (float64, float64) {
	switch dir {
	case FlowEast:
		return 1, 0
	case FlowWest:
		return -1, 0
	case FlowNorth:
		return 0, 1
	case FlowSouth:
		return 0, -1
	default:
		return 0, 0
	}
}

func insertSorted(ordered []string, value string) []string {
	position := sort.SearchStrings(ordered, value)
	ordered = append(ordered, "")
	copy(ordered[position+1:], ordered[position:])
	ordered[position] = value
	return ordered
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func cloneStringList(values []string) []string {
	result := make([]string, len(values))
	copy(result, values)
	return result
}

func (f *FluidCurrentField) rejectLocked(err error) error {
	f.stats.Rejected++
	return err
}

func (f *FluidCurrentField) advanceGenerationLocked() {
	f.generation++
	f.revision++
	f.stats.Generation = f.generation
	f.stats.Revision = f.revision
}

func (f *FluidCurrentField) advanceRevisionLocked() {
	f.revision++
	f.stats.Revision = f.revision
}

func (f *FluidCurrentField) cellIsDryLocked(cell *fluidCell) bool {
	if cell.gateID == "" {
		return false
	}
	gate := f.gates[cell.gateID]
	return gate == nil || !gate.open
}

func (f *FluidCurrentField) cellViewLocked(cell *fluidCell) FlowCell {
	return FlowCell{
		ID:       cell.id,
		Dir:      cell.dir,
		GateID:   cell.gateID,
		Velocity: cell.velocity,
		Dry:      f.cellIsDryLocked(cell),
		Epoch:    cell.epoch,
	}
}

func (f *FluidCurrentField) gateViewLocked(gate *fluidGate) GateView {
	return GateView{
		ID:    gate.id,
		Open:  gate.open,
		Cells: len(gate.cells),
		Epoch: gate.epoch,
	}
}

// Config returns the bounds the field was built with.
func (f *FluidCurrentField) Config() FluidConfig {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg
}

// Configure replaces the bounds without touching registered cells, gates or
// entities. Every bound must be positive. A successful configuration advances
// the generation.
func (f *FluidCurrentField) Configure(cfg FluidConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if !validFluidConfig(cfg) {
		return f.rejectLocked(ErrInvalidArgument)
	}

	f.cfg = cfg
	f.advanceGenerationLocked()
	f.rebuildCursor = 0
	return nil
}

// Generation reports the current field generation.
func (f *FluidCurrentField) Generation() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.generation
}

// Revision reports the current global revision.
func (f *FluidCurrentField) Revision() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.revision
}

// Stats returns the counters of the field.
func (f *FluidCurrentField) Stats() FluidStats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stats
}

// AddGate registers one gate in the given state. The identifier must not be
// empty, must not already be registered and the gate budget must not be
// reached. A successful registration advances the generation and revision.
func (f *FluidCurrentField) AddGate(gateID string, open bool) (GateView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if !validIdentifier(gateID) {
		return GateView{}, f.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := f.gates[gateID]; exists {
		return GateView{}, f.rejectLocked(ErrGateExists)
	}
	if len(f.gates) >= f.cfg.MaxGates {
		return GateView{}, f.rejectLocked(ErrGateLimit)
	}

	f.advanceGenerationLocked()
	gate := &fluidGate{
		id:    gateID,
		open:  open,
		epoch: f.generation,
		cells: make([]string, 0),
	}
	f.gates[gateID] = gate
	f.gateOrder = insertSorted(f.gateOrder, gateID)
	f.stats.Gates++
	if open {
		f.stats.OpenGates++
	}
	return f.gateViewLocked(gate), nil
}

// OpenGate opens one registered gate. Opening a gate that is already open is
// rejected. A successful change advances the generation.
func (f *FluidCurrentField) OpenGate(gateID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if !validIdentifier(gateID) {
		return f.rejectLocked(ErrInvalidArgument)
	}
	gate, exists := f.gates[gateID]
	if !exists {
		return f.rejectLocked(ErrGateMissing)
	}
	if gate.open {
		return f.rejectLocked(ErrGateState)
	}

	gate.open = true
	f.advanceGenerationLocked()
	gate.epoch = f.generation
	f.stats.OpenGates++
	f.stats.Flowing += len(gate.cells)
	f.stats.Dry -= len(gate.cells)
	for _, cellID := range gate.cells {
		if cell := f.cells[cellID]; cell != nil {
			cell.epoch = f.generation
		}
	}
	return nil
}

// CloseGate closes one registered gate. Closing a gate that is already closed
// is rejected. A successful change advances the generation.
func (f *FluidCurrentField) CloseGate(gateID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if !validIdentifier(gateID) {
		return f.rejectLocked(ErrInvalidArgument)
	}
	gate, exists := f.gates[gateID]
	if !exists {
		return f.rejectLocked(ErrGateMissing)
	}
	if !gate.open {
		return f.rejectLocked(ErrGateState)
	}

	gate.open = false
	f.advanceGenerationLocked()
	gate.epoch = f.generation
	f.stats.OpenGates--
	f.stats.Dry += len(gate.cells)
	f.stats.Flowing -= len(gate.cells)
	for _, cellID := range gate.cells {
		if cell := f.cells[cellID]; cell != nil {
			cell.epoch = f.generation
		}
	}
	return nil
}

// Gate reports one registered gate and the number of cells bound to it.
func (f *FluidCurrentField) Gate(gateID string) (GateView, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	gate, exists := f.gates[gateID]
	if !exists {
		return GateView{}, false
	}
	return f.gateViewLocked(gate), true
}

// Gates reports every registered gate in ascending identifier order.
func (f *FluidCurrentField) Gates() []GateView {
	f.mu.Lock()
	defer f.mu.Unlock()

	result := make([]GateView, 0, len(f.gateOrder))
	for _, gateID := range f.gateOrder {
		result = append(result, f.gateViewLocked(f.gates[gateID]))
	}
	return result
}

// AddCurrent registers one current cell. The identifier must not be empty, the
// velocity must be positive, the direction must be known, an optional gate must
// be registered, the identifier must not already be registered and the cell
// budget must not be reached. A successful registration advances the
// generation and revision.
func (f *FluidCurrentField) AddCurrent(spec CurrentSpec) (FlowCell, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if !validIdentifier(spec.ID) {
		return FlowCell{}, f.rejectLocked(ErrInvalidArgument)
	}
	if !validVelocity(spec.Velocity) {
		return FlowCell{}, f.rejectLocked(ErrInvalidArgument)
	}
	if !validDirection(spec.Dir) {
		return FlowCell{}, f.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := f.cells[spec.ID]; exists {
		return FlowCell{}, f.rejectLocked(ErrCurrentExists)
	}

	var gate *fluidGate
	if spec.GateID != "" {
		var exists bool
		gate, exists = f.gates[spec.GateID]
		if !exists {
			return FlowCell{}, f.rejectLocked(ErrGateMissing)
		}
	}
	if len(f.cells) >= f.cfg.MaxCells {
		return FlowCell{}, f.rejectLocked(ErrCellLimit)
	}

	f.advanceGenerationLocked()
	cell := &fluidCell{
		id:       spec.ID,
		dir:      spec.Dir,
		velocity: spec.Velocity,
		gateID:   spec.GateID,
		epoch:    f.generation,
	}
	f.cells[spec.ID] = cell
	f.cellOrder = insertSorted(f.cellOrder, spec.ID)
	if gate != nil {
		gate.cells = insertSorted(gate.cells, spec.ID)
	}

	f.stats.Cells++
	if f.cellIsDryLocked(cell) {
		f.stats.Dry++
	} else {
		f.stats.Flowing++
	}
	f.rebuildCursor = 0
	return f.cellViewLocked(cell), nil
}

// Current reports one registered current cell.
func (f *FluidCurrentField) Current(cellID string) (FlowCell, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	cell, exists := f.cells[cellID]
	if !exists {
		return FlowCell{}, false
	}
	return f.cellViewLocked(cell), true
}

// Currents reports every registered current cell in ascending identifier order.
func (f *FluidCurrentField) Currents() []FlowCell {
	f.mu.Lock()
	defer f.mu.Unlock()

	result := make([]FlowCell, 0, len(f.cellOrder))
	for _, cellID := range f.cellOrder {
		result = append(result, f.cellViewLocked(f.cells[cellID]))
	}
	return result
}

// CellsOfGate reports the ascending cell identifiers bound to one gate.
func (f *FluidCurrentField) CellsOfGate(gateID string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	gate, exists := f.gates[gateID]
	if !exists {
		return []string{}
	}
	return cloneStringList(gate.cells)
}

// Field reports the ascending identifiers of every cell that carries current.
func (f *FluidCurrentField) Field() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	result := make([]string, 0, len(f.cellOrder))
	for _, cellID := range f.cellOrder {
		if !f.cellIsDryLocked(f.cells[cellID]) {
			result = append(result, cellID)
		}
	}
	return result
}

// DryCells reports the ascending identifiers of every cell without current.
func (f *FluidCurrentField) DryCells() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	result := make([]string, 0, len(f.cellOrder))
	for _, cellID := range f.cellOrder {
		if f.cellIsDryLocked(f.cells[cellID]) {
			result = append(result, cellID)
		}
	}
	return result
}

// Rebuild re-derives at most RebuildBudget cells of the field index and
// reports how many cells it re-derived and how much of the budget was left. A
// pass that re-derives at least one cell advances the generation.
func (f *FluidCurrentField) Rebuild() (FieldReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.cfg.RebuildBudget <= 0 {
		return FieldReport{}, f.rejectLocked(ErrInvalidArgument)
	}

	total := len(f.cellOrder)
	if f.rebuildCursor >= total {
		return FieldReport{
			Cells:      total,
			Flowing:    f.stats.Flowing,
			Dry:        f.stats.Dry,
			Gates:      len(f.gateOrder),
			Rebuilt:    0,
			BudgetLeft: f.cfg.RebuildBudget,
			Generation: f.generation,
			Revision:   f.revision,
		}, nil
	}

	end := f.rebuildCursor + f.cfg.RebuildBudget
	if end > total {
		end = total
	}
	rebuilt := end - f.rebuildCursor

	f.advanceGenerationLocked()
	for index := f.rebuildCursor; index < end; index++ {
		cell := f.cells[f.cellOrder[index]]
		cell.epoch = f.generation
	}
	f.rebuildCursor = end
	f.stats.Rebuilds++

	return FieldReport{
		Cells:      total,
		Flowing:    f.stats.Flowing,
		Dry:        f.stats.Dry,
		Gates:      len(f.gateOrder),
		Rebuilt:    rebuilt,
		BudgetLeft: f.cfg.RebuildBudget - rebuilt,
		Generation: f.generation,
		Revision:   f.revision,
	}, nil
}

// AddEntity registers one drifting entity standing on a registered cell.
func (f *FluidCurrentField) AddEntity(entityID, cellID string) (EntityView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if !validIdentifier(entityID) || !validIdentifier(cellID) {
		return EntityView{}, f.rejectLocked(ErrInvalidArgument)
	}
	if _, exists := f.entities[entityID]; exists {
		return EntityView{}, f.rejectLocked(ErrEntityExists)
	}
	if _, exists := f.cells[cellID]; !exists {
		return EntityView{}, f.rejectLocked(ErrCurrentMissing)
	}
	if len(f.entities) >= f.cfg.MaxEntities {
		return EntityView{}, f.rejectLocked(ErrEntityLimit)
	}

	entity := &fluidEntity{
		view: EntityView{
			ID:     entityID,
			CellID: cellID,
		},
	}
	f.entities[entityID] = entity
	f.entityOrder = insertSorted(f.entityOrder, entityID)
	f.stats.Entities++
	f.advanceRevisionLocked()
	entity.view.Revision = f.revision
	return entity.view, nil
}

// MoveEntity moves one entity to another registered cell and clears its last
// sample. Moving to the current cell is rejected.
func (f *FluidCurrentField) MoveEntity(entityID, cellID string) (EntityView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if !validIdentifier(entityID) || !validIdentifier(cellID) {
		return EntityView{}, f.rejectLocked(ErrInvalidArgument)
	}
	entity, exists := f.entities[entityID]
	if !exists {
		return EntityView{}, f.rejectLocked(ErrEntityMissing)
	}
	if _, exists := f.cells[cellID]; !exists {
		return EntityView{}, f.rejectLocked(ErrCurrentMissing)
	}
	if cellID == entity.view.CellID {
		return EntityView{}, f.rejectLocked(ErrInvalidArgument)
	}

	entity.view.CellID = cellID
	entity.view.Sampled = 0
	entity.hasSample = false
	entity.sample = CurrentSample{}
	f.advanceRevisionLocked()
	entity.view.Revision = f.revision
	return entity.view, nil
}

// Sample reads the current one entity sees at one cell. A cell behind a closed
// gate reports no flow and no displacement. Sampling at a cell the entity does
// not stand on is rejected.
func (f *FluidCurrentField) Sample(entityID, cellID string) (CurrentSample, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if !validIdentifier(entityID) || !validIdentifier(cellID) {
		return CurrentSample{}, f.rejectLocked(ErrInvalidArgument)
	}
	entity, exists := f.entities[entityID]
	if !exists {
		return CurrentSample{}, f.rejectLocked(ErrEntityMissing)
	}
	cell, exists := f.cells[cellID]
	if !exists {
		return CurrentSample{}, f.rejectLocked(ErrCurrentMissing)
	}
	if entity.view.CellID != cellID {
		return CurrentSample{}, f.rejectLocked(ErrCellMismatch)
	}

	f.advanceRevisionLocked()
	sample := CurrentSample{
		EntityID:   entityID,
		CellID:     cellID,
		Generation: f.generation,
		Revision:   f.revision,
	}
	if f.cellIsDryLocked(cell) {
		sample.Dir = FlowStill
		sample.Velocity = 0
		sample.DX = 0
		sample.DY = 0
		sample.Dry = true
	} else {
		dx, dy := directionVector(cell.dir)
		sample.Dir = cell.dir
		sample.Velocity = cell.velocity
		sample.DX = dx * cell.velocity
		sample.DY = dy * cell.velocity
		sample.Dry = false
	}

	entity.sample = sample
	entity.hasSample = true
	entity.view.Sampled = sample.Generation
	entity.view.Revision = sample.Revision
	f.stats.Samples++
	return sample, nil
}

// Step advances one entity by the current it last sampled. The sample must
// belong to the current field generation and the cell must carry current.
func (f *FluidCurrentField) Step(entityID string) (DragReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if !validIdentifier(entityID) {
		return DragReport{}, f.rejectLocked(ErrInvalidArgument)
	}
	entity, exists := f.entities[entityID]
	if !exists {
		return DragReport{}, f.rejectLocked(ErrEntityMissing)
	}
	if !entity.hasSample {
		return DragReport{}, f.rejectLocked(ErrFieldStale)
	}
	sample := entity.sample
	if sample.Generation != f.generation {
		return DragReport{}, f.rejectLocked(ErrFieldStale)
	}
	cell, exists := f.cells[entity.view.CellID]
	if !exists {
		return DragReport{}, f.rejectLocked(ErrCurrentMissing)
	}
	if sample.Dry || f.cellIsDryLocked(cell) {
		return DragReport{}, f.rejectLocked(ErrCellDry)
	}

	fromX := entity.view.X
	fromY := entity.view.Y
	toX := fromX + sample.DX
	toY := fromY + sample.DY
	entity.view.X = toX
	entity.view.Y = toY

	f.stats.Steps++
	f.stats.Distance += math.Hypot(sample.DX, sample.DY)
	f.advanceRevisionLocked()
	entity.view.Revision = f.revision

	return DragReport{
		EntityID:   entityID,
		CellID:     entity.view.CellID,
		FromX:      fromX,
		FromY:      fromY,
		ToX:        toX,
		ToY:        toY,
		DX:         sample.DX,
		DY:         sample.DY,
		Generation: f.generation,
		Revision:   f.revision,
	}, nil
}

// Entity reports one registered entity.
func (f *FluidCurrentField) Entity(entityID string) (EntityView, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	entity, exists := f.entities[entityID]
	if !exists {
		return EntityView{}, false
	}
	return entity.view, true
}

// Entities reports every registered entity in ascending identifier order.
func (f *FluidCurrentField) Entities() []EntityView {
	f.mu.Lock()
	defer f.mu.Unlock()

	result := make([]EntityView, 0, len(f.entityOrder))
	for _, entityID := range f.entityOrder {
		result = append(result, f.entities[entityID].view)
	}
	return result
}

// Validate reports whether the derived field index agrees with the cell and
// gate tables.
func (f *FluidCurrentField) Validate() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.validateLocked()
}

func (f *FluidCurrentField) validateLocked() error {
	if !validFluidConfig(f.cfg) {
		return errors.New("fluid field configuration is invalid")
	}
	if len(f.cells) != len(f.cellOrder) || len(f.gates) != len(f.gateOrder) || len(f.entities) != len(f.entityOrder) {
		return errors.New("fluid field table and order lengths disagree")
	}
	if !sort.StringsAreSorted(f.cellOrder) || !sort.StringsAreSorted(f.gateOrder) || !sort.StringsAreSorted(f.entityOrder) {
		return errors.New("fluid field identifier order is not sorted")
	}
	for _, id := range f.cellOrder {
		if f.cells[id] == nil {
			return errors.New("fluid cell order contains an unknown cell")
		}
	}
	for _, id := range f.gateOrder {
		gate := f.gates[id]
		if gate == nil || gate.id != id || !sort.StringsAreSorted(gate.cells) {
			return errors.New("fluid gate index is invalid")
		}
		for _, cellID := range gate.cells {
			cell := f.cells[cellID]
			if cell == nil || cell.gateID != id {
				return errors.New("fluid gate cell membership disagrees")
			}
		}
	}
	for _, id := range f.entityOrder {
		entity := f.entities[id]
		if entity == nil || entity.view.ID != id || f.cells[entity.view.CellID] == nil {
			return errors.New("fluid entity index is invalid")
		}
	}

	cellsFlowing := 0
	cellsDry := 0
	openGates := 0
	for _, cell := range f.cells {
		if f.cellIsDryLocked(cell) {
			cellsDry++
		} else {
			cellsFlowing++
		}
		if cell.gateID != "" {
			gate := f.gates[cell.gateID]
			if gate == nil || !containsString(gate.cells, cell.id) {
				return errors.New("fluid cell is missing from its gate index")
			}
		}
	}
	for _, gate := range f.gates {
		if gate.open {
			openGates++
		}
	}
	if f.stats.Cells != len(f.cells) || f.stats.Flowing != cellsFlowing || f.stats.Dry != cellsDry ||
		f.stats.Gates != len(f.gates) || f.stats.OpenGates != openGates || f.stats.Entities != len(f.entities) ||
		f.stats.Generation != f.generation || f.stats.Revision != f.revision {
		return errors.New("fluid field statistics disagree with the tables")
	}
	return nil
}

// Snapshot exports the field as opaque bytes.
func (f *FluidCurrentField) Snapshot() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	payload := snapshotData{
		Format:        snapshotFormat,
		Version:       snapshotVersion,
		Config:        f.cfg,
		Generation:    f.generation,
		Revision:      f.revision,
		RebuildCursor: f.rebuildCursor,
		Stats:         f.stats,
		Gates:         make([]snapshotGate, 0, len(f.gateOrder)),
		Cells:         make([]snapshotCell, 0, len(f.cellOrder)),
		Entities:      make([]snapshotEntity, 0, len(f.entityOrder)),
	}
	for _, gateID := range f.gateOrder {
		gate := f.gates[gateID]
		payload.Gates = append(payload.Gates, snapshotGate{ID: gate.id, Open: gate.open, Epoch: gate.epoch})
	}
	for _, cellID := range f.cellOrder {
		cell := f.cells[cellID]
		payload.Cells = append(payload.Cells, snapshotCell{
			ID:       cell.id,
			Dir:      cell.dir,
			Velocity: cell.velocity,
			GateID:   cell.gateID,
			Epoch:    cell.epoch,
		})
	}
	for _, entityID := range f.entityOrder {
		entity := f.entities[entityID]
		item := snapshotEntity{View: entity.view}
		if entity.hasSample {
			sample := entity.sample
			item.Sample = &sample
		}
		payload.Entities = append(payload.Entities, item)
	}

	return json.Marshal(payload)
}

// Restore replaces the whole field state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (f *FluidCurrentField) Restore(data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	var payload snapshotData
	if len(data) == 0 {
		return f.rejectLocked(ErrBadSnapshot)
	}
	if err := json.Unmarshal(data, &payload); err != nil || payload.Format != snapshotFormat || payload.Version != snapshotVersion {
		return f.rejectLocked(ErrBadSnapshot)
	}
	if err := validateSnapshotPayload(&payload); err != nil {
		return f.rejectLocked(ErrBadSnapshot)
	}

	gates := make(map[string]*fluidGate, len(payload.Gates))
	gateOrder := make([]string, 0, len(payload.Gates))
	for _, item := range payload.Gates {
		gates[item.ID] = &fluidGate{
			id:    item.ID,
			open:  item.Open,
			epoch: item.Epoch,
			cells: make([]string, 0),
		}
		gateOrder = append(gateOrder, item.ID)
	}

	cells := make(map[string]*fluidCell, len(payload.Cells))
	cellOrder := make([]string, 0, len(payload.Cells))
	for _, item := range payload.Cells {
		cells[item.ID] = &fluidCell{
			id:       item.ID,
			dir:      item.Dir,
			velocity: item.Velocity,
			gateID:   item.GateID,
			epoch:    item.Epoch,
		}
		cellOrder = append(cellOrder, item.ID)
	}
	sort.Strings(cellOrder)
	for _, cellID := range cellOrder {
		cell := cells[cellID]
		if cell.gateID != "" {
			gates[cell.gateID].cells = append(gates[cell.gateID].cells, cellID)
		}
	}
	sort.Strings(gateOrder)

	entities := make(map[string]*fluidEntity, len(payload.Entities))
	entityOrder := make([]string, 0, len(payload.Entities))
	for _, item := range payload.Entities {
		entity := &fluidEntity{view: item.View}
		if item.Sample != nil {
			entity.sample = *item.Sample
			entity.hasSample = true
		}
		entities[item.View.ID] = entity
		entityOrder = append(entityOrder, item.View.ID)
	}
	sort.Strings(entityOrder)

	stats := payload.Stats
	stats.Generation = payload.Generation
	stats.Revision = payload.Revision
	stats.Cells = len(cells)
	stats.Gates = len(gates)
	stats.Entities = len(entities)
	stats.Flowing = 0
	stats.Dry = 0
	stats.OpenGates = 0
	for _, cell := range cells {
		if cell.gateID == "" || gates[cell.gateID].open {
			stats.Flowing++
		} else {
			stats.Dry++
		}
	}
	for _, gate := range gates {
		if gate.open {
			stats.OpenGates++
		}
	}

	f.cfg = payload.Config
	f.generation = payload.Generation
	f.revision = payload.Revision
	f.stats = stats
	f.cells = cells
	f.cellOrder = cellOrder
	f.gates = gates
	f.gateOrder = gateOrder
	f.entities = entities
	f.entityOrder = entityOrder
	f.rebuildCursor = payload.RebuildCursor
	return nil
}

func validateSnapshotPayload(payload *snapshotData) error {
	if !validFluidConfig(payload.Config) || payload.Generation == 0 {
		return errors.New("invalid snapshot bounds or generation")
	}
	if payload.RebuildCursor < 0 || payload.RebuildCursor > len(payload.Cells) {
		return errors.New("invalid snapshot rebuild cursor")
	}

	gateIDs := make(map[string]struct{}, len(payload.Gates))
	for _, gate := range payload.Gates {
		if !validIdentifier(gate.ID) {
			return errors.New("empty snapshot gate id")
		}
		if _, exists := gateIDs[gate.ID]; exists {
			return errors.New("duplicate snapshot gate")
		}
		gateIDs[gate.ID] = struct{}{}
	}

	cellIDs := make(map[string]struct{}, len(payload.Cells))
	for _, cell := range payload.Cells {
		if !validIdentifier(cell.ID) {
			return errors.New("empty snapshot cell id")
		}
		if _, exists := cellIDs[cell.ID]; exists {
			return errors.New("duplicate snapshot cell")
		}
		if !validVelocity(cell.Velocity) || !validDirection(cell.Dir) {
			return errors.New("invalid snapshot cell flow")
		}
		if cell.GateID != "" {
			if _, exists := gateIDs[cell.GateID]; !exists {
				return errors.New("snapshot cell references an unknown gate")
			}
		}
		cellIDs[cell.ID] = struct{}{}
	}

	entityIDs := make(map[string]struct{}, len(payload.Entities))
	for _, entity := range payload.Entities {
		if !validIdentifier(entity.View.ID) {
			return errors.New("empty snapshot entity id")
		}
		if _, exists := entityIDs[entity.View.ID]; exists {
			return errors.New("duplicate snapshot entity")
		}
		if _, exists := cellIDs[entity.View.CellID]; !exists {
			return errors.New("snapshot entity references an unknown cell")
		}
		if entity.Sample != nil {
			sample := entity.Sample
			if sample.EntityID != entity.View.ID || sample.CellID != entity.View.CellID {
				return errors.New("snapshot sample does not match its entity")
			}
			if sample.Generation > payload.Generation {
				return errors.New("snapshot sample predates an impossible generation")
			}
		}
		entityIDs[entity.View.ID] = struct{}{}
	}
	return nil
}
