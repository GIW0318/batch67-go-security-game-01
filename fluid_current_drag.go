package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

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

// FluidCurrentField tracks registered current cells, gates, drifting entities
// and the derived field index they share.
type FluidCurrentField struct {
	cfg FluidConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	stats      FluidStats
}

// NewFluidCurrentField builds an empty field with the given bounds.
func NewFluidCurrentField(cfg FluidConfig) *FluidCurrentField {
	return &FluidCurrentField{
		cfg:        cfg,
		generation: 1,
		stats:      FluidStats{Generation: 1},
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
	return errNotImplemented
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
	return GateView{}, errNotImplemented
}

// OpenGate opens one registered gate. Opening a gate that is already open is
// rejected. A successful change advances the generation.
func (f *FluidCurrentField) OpenGate(gateID string) error {
	return errNotImplemented
}

// CloseGate closes one registered gate. Closing a gate that is already closed
// is rejected. A successful change advances the generation.
func (f *FluidCurrentField) CloseGate(gateID string) error {
	return errNotImplemented
}

// Gate reports one registered gate and the number of cells bound to it.
func (f *FluidCurrentField) Gate(gateID string) (GateView, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return GateView{}, false
}

// Gates reports every registered gate in ascending identifier order.
func (f *FluidCurrentField) Gates() []GateView {
	f.mu.Lock()
	defer f.mu.Unlock()
	return nil
}

// AddCurrent registers one current cell. The identifier must not be empty, the
// velocity must be positive, the direction must be known, an optional gate must
// be registered, the identifier must not already be registered and the cell
// budget must not be reached. A successful registration advances the
// generation and revision.
func (f *FluidCurrentField) AddCurrent(spec CurrentSpec) (FlowCell, error) {
	return FlowCell{}, errNotImplemented
}

// Current reports one registered current cell.
func (f *FluidCurrentField) Current(cellID string) (FlowCell, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return FlowCell{}, false
}

// Currents reports every registered current cell in ascending identifier order.
func (f *FluidCurrentField) Currents() []FlowCell {
	f.mu.Lock()
	defer f.mu.Unlock()
	return nil
}

// CellsOfGate reports the ascending cell identifiers bound to one gate.
func (f *FluidCurrentField) CellsOfGate(gateID string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return nil
}

// Field reports the ascending identifiers of every cell that carries current.
func (f *FluidCurrentField) Field() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return nil
}

// DryCells reports the ascending identifiers of every cell without current.
func (f *FluidCurrentField) DryCells() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return nil
}

// Rebuild re-derives at most RebuildBudget cells of the field index and
// reports how many cells it re-derived and how much of the budget was left. A
// pass that re-derives at least one cell advances the generation.
func (f *FluidCurrentField) Rebuild() (FieldReport, error) {
	return FieldReport{}, errNotImplemented
}

// AddEntity registers one drifting entity standing on a registered cell.
func (f *FluidCurrentField) AddEntity(entityID, cellID string) (EntityView, error) {
	return EntityView{}, errNotImplemented
}

// MoveEntity moves one entity to another registered cell and clears its last
// sample. Moving to the current cell is rejected.
func (f *FluidCurrentField) MoveEntity(entityID, cellID string) (EntityView, error) {
	return EntityView{}, errNotImplemented
}

// Sample reads the current one entity sees at one cell. A cell behind a closed
// gate reports no flow and no displacement. Sampling at a cell the entity does
// not stand on is rejected.
func (f *FluidCurrentField) Sample(entityID, cellID string) (CurrentSample, error) {
	return CurrentSample{}, errNotImplemented
}

// Step advances one entity by the current it last sampled. The sample must
// belong to the current field generation and the cell must carry current.
func (f *FluidCurrentField) Step(entityID string) (DragReport, error) {
	return DragReport{}, errNotImplemented
}

// Entity reports one registered entity.
func (f *FluidCurrentField) Entity(entityID string) (EntityView, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return EntityView{}, false
}

// Entities reports every registered entity in ascending identifier order.
func (f *FluidCurrentField) Entities() []EntityView {
	f.mu.Lock()
	defer f.mu.Unlock()
	return nil
}

// Validate reports whether the derived field index agrees with the cell and
// gate tables.
func (f *FluidCurrentField) Validate() error {
	return errNotImplemented
}

// Snapshot exports the field as opaque bytes.
func (f *FluidCurrentField) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole field state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (f *FluidCurrentField) Restore(data []byte) error {
	return errNotImplemented
}
