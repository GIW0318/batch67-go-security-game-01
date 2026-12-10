package task

import (
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Errors reported by the vehicle suspension ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrVehicleUnknown  = errors.New("vehicle is not registered")
	ErrVehicleExists   = errors.New("vehicle is already registered")
	ErrVehicleLoaded   = errors.New("vehicle still carries cargo")
	ErrVehicleLimit    = errors.New("vehicle capacity reached")
	ErrAxleUnknown     = errors.New("axle index is unknown")
	ErrAxleLimit       = errors.New("axle capacity reached")
	ErrAxleLoaded      = errors.New("axle still carries a share of the load")
	ErrSpringMissing   = errors.New("axle has no spring")
	ErrCargoUnknown    = errors.New("cargo is not loaded")
	ErrCargoExists     = errors.New("cargo is already loaded")
	ErrCargoLimit      = errors.New("cargo capacity reached")
	ErrLoadLimit       = errors.New("total load ceiling reached")
	ErrOffset          = errors.New("load offset is outside the axle span")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// SuspensionConfig bounds one vehicle suspension ledger.
type SuspensionConfig struct {
	MaxVehicles  int // vehicles the ledger may hold
	MaxAxles     int // axles one vehicle may have
	MaxCargo     int // cargo entries one vehicle may carry
	MaxLoad      int // total load ceiling a later load must respect
	RecalcBudget int // vehicles one recalculation pass may inspect
}

// AxleSpec is one axle as registered with a vehicle.
type AxleSpec struct {
	Offset     int // position along the chassis, strictly increasing
	SpringRate int // load per unit compression
}

// VehicleSpec is one vehicle as registered.
type VehicleSpec struct {
	ID    string
	Axles []AxleSpec
}

// VehicleRecord is the visible state of one vehicle.
type VehicleRecord struct {
	ID         string
	Axles      int
	Cargo      int
	TotalLoad  int
	Generation uint64 // suspension generation, pushed up by every load or spring change
	Revision   uint64
}

// SuspensionAxle is one axle with its spring and its current share of the load.
type SuspensionAxle struct {
	VehicleID   string
	Index       int
	Offset      int
	SpringRate  int
	Attached    bool
	Load        int
	Compression int
}

// CargoRecord is one cargo entry loaded on one vehicle.
type CargoRecord struct {
	CargoID   string
	VehicleID string
	Mass      int
	Offset    int
	Loaded    bool
	Revision  uint64
}

// AxleLoadState is the axle share and spring compression of one axle.
type AxleLoadState struct {
	VehicleID   string
	Index       int
	Load        int
	Compression int
	Generation  uint64
}

// WheelState is the wheel contact state of one axle.
type WheelState struct {
	VehicleID   string
	Index       int
	Contact     bool
	Compression int
	Generation  uint64
}

// LoadReceipt is the outcome of one accepted load.
type LoadReceipt struct {
	VehicleID string
	CargoID   string
	Mass      int
	TotalLoad int
	Cargo     int
	Revision  uint64
}

// RecalcReport is the outcome of one bounded recalculation pass.
type RecalcReport struct {
	Examined     int // vehicles inspected in this pass
	Recalculated int // vehicles whose axle table was recomputed
	Remaining    int // vehicles still waiting after the pass
	BudgetLeft   int // vehicles the pass was allowed to inspect but did not
	Generation   uint64
}

// SuspensionStats counts the activity of one suspension ledger.
type SuspensionStats struct {
	Vehicles   int
	Axles      int
	Cargo      int   // loaded cargo entries
	TotalLoad  int   // sum of the loaded masses
	Loads      int64 // accepted loads
	Unloads    int64 // accepted unloads
	Recalcs    int64 // vehicles recomputed
	Rejected   int64
	Revision   uint64
	Generation uint64
}

// suspensionAxle is one stored axle.
type suspensionAxle struct {
	spec        AxleSpec
	attached    bool
	load        int
	compression int
}

// suspensionCargo is one stored cargo entry plus the sequence that keeps the
// load order deterministic.
type suspensionCargo struct {
	cargo CargoRecord
	seq   uint64
}

// suspensionVehicle is one stored vehicle.
type suspensionVehicle struct {
	record       VehicleRecord
	axles        []suspensionAxle
	cargo        map[string]*suspensionCargo
	order        []string
	version      uint64 // suspension generation, mirrors record.Generation
	pendingAxles map[int]struct{}
}

// VehicleSuspensionLedger arbitrates vehicles, their axles and springs, the
// cargo ledger, the per axle load table and the recalculation queue shared by
// the load and maintenance paths.
type VehicleSuspensionLedger struct {
	cfg SuspensionConfig

	mu         sync.Mutex
	generation uint64
	revision   uint64
	sequence   uint64
	vehicles   map[string]*suspensionVehicle
	dirty      []string
	dirtySet   map[string]struct{}
	stats      SuspensionStats
}

type cargoAllocation struct {
	indices [2]int
	shares  [2]int
	count   int
}

// NewVehicleSuspensionLedger builds a usable, empty ledger with the given
// bounds. The ledger starts at generation 1 and revision 0.
func NewVehicleSuspensionLedger(cfg SuspensionConfig) *VehicleSuspensionLedger {
	return &VehicleSuspensionLedger{
		cfg:        cfg,
		generation: 1,
		vehicles:   make(map[string]*suspensionVehicle),
		dirtySet:   make(map[string]struct{}),
		stats:      SuspensionStats{Generation: 1},
	}
}

func validConfig(cfg SuspensionConfig) bool {
	return cfg.MaxVehicles > 0 &&
		cfg.MaxAxles > 0 &&
		cfg.MaxCargo > 0 &&
		cfg.MaxLoad > 0 &&
		cfg.RecalcBudget > 0
}

func axleCompression(axle *suspensionAxle) int {
	if !axle.attached || axle.spec.SpringRate <= 0 {
		return 0
	}
	return axle.load / axle.spec.SpringRate
}

func axleView(vehicleID string, index int, axle *suspensionAxle) SuspensionAxle {
	return SuspensionAxle{
		VehicleID:   vehicleID,
		Index:       index,
		Offset:      axle.spec.Offset,
		SpringRate:  axle.spec.SpringRate,
		Attached:    axle.attached,
		Load:        axle.load,
		Compression: axleCompression(axle),
	}
}

// allocateCargo applies the documented lever rule to the adjacent bracketing
// axles. Cargo exactly on an axle is assigned to that axle alone.
func allocateCargo(axles []suspensionAxle, mass, offset int) cargoAllocation {
	right := sort.Search(len(axles), func(index int) bool {
		return axles[index].spec.Offset > offset
	})
	left := right - 1
	if axles[left].spec.Offset == offset {
		return cargoAllocation{
			indices: [2]int{left, left},
			shares:  [2]int{mass, 0},
			count:   1,
		}
	}
	lowerOffset := axles[left].spec.Offset
	upperOffset := axles[right].spec.Offset
	span := upperOffset - lowerOffset
	lowerShare := int(int64(mass) * int64(upperOffset-offset) / int64(span))
	return cargoAllocation{
		indices: [2]int{left, right},
		shares:  [2]int{lowerShare, mass - lowerShare},
		count:   2,
	}
}

func offsetInsideSpan(axles []suspensionAxle, offset int) bool {
	return offset >= axles[0].spec.Offset && offset <= axles[len(axles)-1].spec.Offset
}

func (v *VehicleSuspensionLedger) rejectLocked(err error) error {
	v.stats.Rejected++
	return err
}

func (v *VehicleSuspensionLedger) queueDirtyLocked(vehicleID string, axleIndex int) {
	if _, exists := v.dirtySet[vehicleID]; !exists {
		v.dirtySet[vehicleID] = struct{}{}
		v.dirty = append(v.dirty, vehicleID)
	}
	vehicle := v.vehicles[vehicleID]
	if vehicle.pendingAxles == nil {
		vehicle.pendingAxles = make(map[int]struct{})
	}
	vehicle.pendingAxles[axleIndex] = struct{}{}
}

func (v *VehicleSuspensionLedger) removeDirtyLocked(vehicleID string) {
	if _, exists := v.dirtySet[vehicleID]; !exists {
		return
	}
	delete(v.dirtySet, vehicleID)
	kept := make([]string, 0, len(v.dirty))
	for _, id := range v.dirty {
		if id != vehicleID {
			kept = append(kept, id)
		}
	}
	v.dirty = kept
}

// Config returns the bounds the ledger was built with.
func (v *VehicleSuspensionLedger) Config() SuspensionConfig {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.cfg
}

// Configure replaces the bounds without touching vehicles, springs or cargo.
// Every bound must be positive. A successful configuration advances the
// generation and leaves the revision unchanged; existing cargo is preserved
// even when the new total load ceiling is below the current total load, and
// the new ceiling governs later loads only.
func (v *VehicleSuspensionLedger) Configure(cfg SuspensionConfig) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !validConfig(cfg) {
		return v.rejectLocked(ErrInvalidArgument)
	}
	v.cfg = cfg
	v.generation++
	v.stats.Generation = v.generation
	return nil
}

// Generation reports the current ledger generation.
func (v *VehicleSuspensionLedger) Generation() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.generation
}

// Revision reports the current revision of the ledger.
func (v *VehicleSuspensionLedger) Revision() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.revision
}

// Stats returns the counters of the ledger.
func (v *VehicleSuspensionLedger) Stats() SuspensionStats {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.stats
}

// Vehicle reports one registered vehicle.
func (v *VehicleSuspensionLedger) Vehicle(vehicleID string) (VehicleRecord, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	vehicle, ok := v.vehicles[vehicleID]
	if !ok {
		return VehicleRecord{}, false
	}
	return vehicle.record, true
}

// Vehicles reports every registered vehicle in ascending identifier order.
func (v *VehicleSuspensionLedger) Vehicles() []VehicleRecord {
	v.mu.Lock()
	defer v.mu.Unlock()
	ids := make([]string, 0, len(v.vehicles))
	for id := range v.vehicles {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	records := make([]VehicleRecord, 0, len(ids))
	for _, id := range ids {
		records = append(records, v.vehicles[id].record)
	}
	return records
}

// Axles reports every axle of one vehicle in ascending index order, including
// axles whose spring was removed.
func (v *VehicleSuspensionLedger) Axles(vehicleID string) []SuspensionAxle {
	v.mu.Lock()
	defer v.mu.Unlock()
	vehicle, ok := v.vehicles[vehicleID]
	if !ok {
		return nil
	}
	axles := make([]SuspensionAxle, len(vehicle.axles))
	for index := range vehicle.axles {
		axles[index] = axleView(vehicleID, index, &vehicle.axles[index])
	}
	return axles
}

// Cargo reports one cargo entry, including entries that were unloaded.
func (v *VehicleSuspensionLedger) Cargo(vehicleID, cargoID string) (CargoRecord, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	vehicle, ok := v.vehicles[vehicleID]
	if !ok {
		return CargoRecord{}, false
	}
	cargo, ok := vehicle.cargo[cargoID]
	if !ok {
		return CargoRecord{}, false
	}
	return cargo.cargo, true
}

// CargoList reports every loaded cargo entry of one vehicle in ascending
// cargo identifier order.
func (v *VehicleSuspensionLedger) CargoList(vehicleID string) []CargoRecord {
	v.mu.Lock()
	defer v.mu.Unlock()
	vehicle, ok := v.vehicles[vehicleID]
	if !ok {
		return nil
	}
	ids := make([]string, 0, len(vehicle.order))
	for id, cargo := range vehicle.cargo {
		if cargo.cargo.Loaded {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	records := make([]CargoRecord, 0, len(ids))
	for _, id := range ids {
		records = append(records, vehicle.cargo[id].cargo)
	}
	return records
}

// AxleLoad reports the axle share and spring compression of every axle of one
// vehicle in ascending index order. The shares sum to the total load of the
// vehicle. A compression is the axle share divided by the spring rate,
// truncated toward zero; a detached spring reports no share and no
// compression.
func (v *VehicleSuspensionLedger) AxleLoad(vehicleID string) []AxleLoadState {
	v.mu.Lock()
	defer v.mu.Unlock()
	vehicle, ok := v.vehicles[vehicleID]
	if !ok {
		return nil
	}
	states := make([]AxleLoadState, len(vehicle.axles))
	for index := range vehicle.axles {
		axle := &vehicle.axles[index]
		load := axle.load
		compression := axleCompression(axle)
		if !axle.attached {
			load = 0
			compression = 0
		}
		states[index] = AxleLoadState{
			VehicleID:   vehicleID,
			Index:       index,
			Load:        load,
			Compression: compression,
			Generation:  vehicle.version,
		}
	}
	return states
}

// Wheels reports the contact state and compression of every axle of one
// vehicle in ascending index order. A load or spring change is reflected by
// the next report because reports are derived from the current axle table.
func (v *VehicleSuspensionLedger) Wheels(vehicleID string) []WheelState {
	v.mu.Lock()
	defer v.mu.Unlock()
	vehicle, ok := v.vehicles[vehicleID]
	if !ok {
		return nil
	}
	states := make([]WheelState, len(vehicle.axles))
	for index := range vehicle.axles {
		axle := &vehicle.axles[index]
		compression := 0
		if axle.attached {
			compression = axleCompression(axle)
		}
		states[index] = WheelState{
			VehicleID:   vehicleID,
			Index:       index,
			Contact:     axle.attached,
			Compression: compression,
			Generation:  vehicle.version,
		}
	}
	return states
}

// LoadOrder reports the identifiers of the loaded cargo entries in the order
// they were loaded.
func (v *VehicleSuspensionLedger) LoadOrder(vehicleID string) []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	vehicle, ok := v.vehicles[vehicleID]
	if !ok {
		return nil
	}
	return append([]string(nil), vehicle.order...)
}

// TotalLoad reports the sum of the loaded cargo masses of one vehicle.
func (v *VehicleSuspensionLedger) TotalLoad(vehicleID string) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	vehicle, ok := v.vehicles[vehicleID]
	if !ok {
		return 0
	}
	return vehicle.record.TotalLoad
}

// AddVehicle registers one vehicle with two or more axles.
func (v *VehicleSuspensionLedger) AddVehicle(spec VehicleSpec) (VehicleRecord, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if spec.ID == "" {
		return VehicleRecord{}, v.rejectLocked(ErrInvalidArgument)
	}
	if len(spec.Axles) < 2 {
		return VehicleRecord{}, v.rejectLocked(ErrInvalidArgument)
	}
	if len(spec.Axles) > v.cfg.MaxAxles {
		return VehicleRecord{}, v.rejectLocked(ErrAxleLimit)
	}
	for index, axle := range spec.Axles {
		if axle.SpringRate <= 0 {
			return VehicleRecord{}, v.rejectLocked(ErrInvalidArgument)
		}
		if index > 0 && axle.Offset <= spec.Axles[index-1].Offset {
			return VehicleRecord{}, v.rejectLocked(ErrInvalidArgument)
		}
	}
	if _, exists := v.vehicles[spec.ID]; exists {
		return VehicleRecord{}, v.rejectLocked(ErrVehicleExists)
	}
	if len(v.vehicles) >= v.cfg.MaxVehicles {
		return VehicleRecord{}, v.rejectLocked(ErrVehicleLimit)
	}

	axles := make([]suspensionAxle, len(spec.Axles))
	for index, axleSpec := range spec.Axles {
		axles[index] = suspensionAxle{spec: axleSpec, attached: true}
	}
	record := VehicleRecord{
		ID:         spec.ID,
		Axles:      len(axles),
		Generation: 1,
	}
	vehicle := &suspensionVehicle{
		record:  record,
		axles:   axles,
		cargo:   make(map[string]*suspensionCargo),
		order:   make([]string, 0),
		version: 1,
	}
	v.vehicles[spec.ID] = vehicle

	v.revision++
	v.generation++
	v.stats.Vehicles = len(v.vehicles)
	v.stats.Axles += len(axles)
	v.stats.Revision = v.revision
	v.stats.Generation = v.generation
	return vehicle.record, nil
}

// RemoveVehicle removes one vehicle that carries no cargo.
func (v *VehicleSuspensionLedger) RemoveVehicle(vehicleID string) (VehicleRecord, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	vehicle, ok := v.vehicles[vehicleID]
	if !ok {
		return VehicleRecord{}, v.rejectLocked(ErrVehicleUnknown)
	}
	if len(vehicle.order) != 0 {
		return VehicleRecord{}, v.rejectLocked(ErrVehicleLoaded)
	}

	v.removeDirtyLocked(vehicleID)
	removed := vehicle.record
	delete(v.vehicles, vehicleID)
	v.revision++
	v.generation++
	v.stats.Vehicles = len(v.vehicles)
	v.stats.Axles -= len(vehicle.axles)
	v.stats.Revision = v.revision
	v.stats.Generation = v.generation
	return removed, nil
}

// SetSpring sets the spring rate of one axle and attaches the spring.
func (v *VehicleSuspensionLedger) SetSpring(vehicleID string, axleIndex int, rate int) (SuspensionAxle, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	vehicle, ok := v.vehicles[vehicleID]
	if !ok {
		return SuspensionAxle{}, v.rejectLocked(ErrVehicleUnknown)
	}
	if axleIndex < 0 || axleIndex >= len(vehicle.axles) {
		return SuspensionAxle{}, v.rejectLocked(ErrAxleUnknown)
	}
	if rate <= 0 {
		return SuspensionAxle{}, v.rejectLocked(ErrInvalidArgument)
	}

	axle := &vehicle.axles[axleIndex]
	axle.spec.SpringRate = rate
	axle.attached = true
	axle.compression = axleCompression(axle)

	vehicle.record.Generation++
	vehicle.version = vehicle.record.Generation
	v.revision++
	v.generation++
	v.queueDirtyLocked(vehicleID, axleIndex)
	v.stats.Revision = v.revision
	v.stats.Generation = v.generation
	return axleView(vehicleID, axleIndex, axle), nil
}

// RemoveSpring detaches the spring of one axle. An axle carrying a nonzero
// integer share is protected.
func (v *VehicleSuspensionLedger) RemoveSpring(vehicleID string, axleIndex int) (SuspensionAxle, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	vehicle, ok := v.vehicles[vehicleID]
	if !ok {
		return SuspensionAxle{}, v.rejectLocked(ErrVehicleUnknown)
	}
	if axleIndex < 0 || axleIndex >= len(vehicle.axles) {
		return SuspensionAxle{}, v.rejectLocked(ErrAxleUnknown)
	}
	axle := &vehicle.axles[axleIndex]
	if !axle.attached {
		return SuspensionAxle{}, v.rejectLocked(ErrSpringMissing)
	}
	if axle.load != 0 {
		return SuspensionAxle{}, v.rejectLocked(ErrAxleLoaded)
	}

	axle.attached = false
	axle.compression = 0

	vehicle.record.Generation++
	vehicle.version = vehicle.record.Generation
	v.revision++
	v.generation++
	v.queueDirtyLocked(vehicleID, axleIndex)
	v.stats.Revision = v.revision
	v.stats.Generation = v.generation
	return axleView(vehicleID, axleIndex, axle), nil
}

// Load loads one cargo entry and applies its exact adjacent-axle shares.
func (v *VehicleSuspensionLedger) Load(vehicleID, cargoID string, mass, offset int) (LoadReceipt, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if vehicleID == "" || cargoID == "" || mass <= 0 {
		return LoadReceipt{}, v.rejectLocked(ErrInvalidArgument)
	}
	vehicle, ok := v.vehicles[vehicleID]
	if !ok {
		return LoadReceipt{}, v.rejectLocked(ErrVehicleUnknown)
	}
	if existing, exists := vehicle.cargo[cargoID]; exists && existing.cargo.Loaded {
		return LoadReceipt{}, v.rejectLocked(ErrCargoExists)
	}
	if len(vehicle.order) >= v.cfg.MaxCargo {
		return LoadReceipt{}, v.rejectLocked(ErrCargoLimit)
	}
	if !offsetInsideSpan(vehicle.axles, offset) {
		return LoadReceipt{}, v.rejectLocked(ErrOffset)
	}
	if vehicle.record.TotalLoad+mass > v.cfg.MaxLoad {
		return LoadReceipt{}, v.rejectLocked(ErrLoadLimit)
	}

	allocation := allocateCargo(vehicle.axles, mass, offset)
	for index := 0; index < allocation.count; index++ {
		axleIndex := allocation.indices[index]
		share := allocation.shares[index]
		if share > 0 && !vehicle.axles[axleIndex].attached {
			return LoadReceipt{}, v.rejectLocked(ErrSpringMissing)
		}
	}

	v.revision++
	v.sequence++
	for index := 0; index < allocation.count; index++ {
		axleIndex := allocation.indices[index]
		share := allocation.shares[index]
		axle := &vehicle.axles[axleIndex]
		axle.load += share
		axle.compression = axleCompression(axle)
	}

	record := CargoRecord{
		CargoID:   cargoID,
		VehicleID: vehicleID,
		Mass:      mass,
		Offset:    offset,
		Loaded:    true,
		Revision:  v.revision,
	}
	if existing, exists := vehicle.cargo[cargoID]; exists {
		existing.cargo = record
		existing.seq = v.sequence
	} else {
		vehicle.cargo[cargoID] = &suspensionCargo{cargo: record, seq: v.sequence}
	}
	vehicle.order = append(vehicle.order, cargoID)
	vehicle.record.Cargo = len(vehicle.order)
	vehicle.record.TotalLoad += mass
	vehicle.record.Generation++
	vehicle.version = vehicle.record.Generation

	v.stats.Loads++
	v.stats.Cargo++
	v.stats.TotalLoad += mass
	v.stats.Revision = v.revision
	v.stats.Generation = v.generation

	return LoadReceipt{
		VehicleID: vehicleID,
		CargoID:   cargoID,
		Mass:      mass,
		TotalLoad: vehicle.record.TotalLoad,
		Cargo:     vehicle.record.Cargo,
		Revision:  v.revision,
	}, nil
}

// Unload removes one loaded cargo entry and subtracts its exact shares.
func (v *VehicleSuspensionLedger) Unload(vehicleID, cargoID string) (CargoRecord, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	vehicle, ok := v.vehicles[vehicleID]
	if !ok {
		return CargoRecord{}, v.rejectLocked(ErrVehicleUnknown)
	}
	cargo, exists := vehicle.cargo[cargoID]
	if !exists || !cargo.cargo.Loaded {
		return CargoRecord{}, v.rejectLocked(ErrCargoUnknown)
	}

	allocation := allocateCargo(vehicle.axles, cargo.cargo.Mass, cargo.cargo.Offset)
	v.revision++
	for index := 0; index < allocation.count; index++ {
		axleIndex := allocation.indices[index]
		axle := &vehicle.axles[axleIndex]
		axle.load -= allocation.shares[index]
		axle.compression = axleCompression(axle)
	}

	for index, id := range vehicle.order {
		if id == cargoID {
			copy(vehicle.order[index:], vehicle.order[index+1:])
			vehicle.order[len(vehicle.order)-1] = ""
			vehicle.order = vehicle.order[:len(vehicle.order)-1]
			break
		}
	}

	cargo.cargo.Loaded = false
	cargo.cargo.Revision = v.revision
	vehicle.record.Cargo = len(vehicle.order)
	vehicle.record.TotalLoad -= cargo.cargo.Mass
	vehicle.record.Generation++
	vehicle.version = vehicle.record.Generation

	v.stats.Unloads++
	v.stats.Cargo--
	v.stats.TotalLoad -= cargo.cargo.Mass
	v.stats.Revision = v.revision
	v.stats.Generation = v.generation

	return cargo.cargo, nil
}

// Recalculate processes at most RecalcBudget queued vehicles, oldest first.
func (v *VehicleSuspensionLedger) Recalculate() (RecalcReport, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	budget := v.cfg.RecalcBudget
	if len(v.dirty) == 0 || budget <= 0 {
		return RecalcReport{
			Remaining:  len(v.dirty),
			BudgetLeft: budget,
			Generation: v.generation,
		}, nil
	}

	examined := budget
	if examined > len(v.dirty) {
		examined = len(v.dirty)
	}
	processedIDs := append([]string(nil), v.dirty[:examined]...)
	v.dirty = v.dirty[examined:]

	recalculated := 0
	for _, vehicleID := range processedIDs {
		delete(v.dirtySet, vehicleID)
		vehicle := v.vehicles[vehicleID]
		if vehicle == nil {
			continue
		}
		for axleIndex := range vehicle.pendingAxles {
			if axleIndex >= 0 && axleIndex < len(vehicle.axles) {
				axle := &vehicle.axles[axleIndex]
				axle.compression = axleCompression(axle)
			}
		}
		vehicle.pendingAxles = nil
		recalculated++
		v.stats.Recalcs++
	}

	v.generation++
	v.stats.Generation = v.generation
	return RecalcReport{
		Examined:     examined,
		Recalculated: recalculated,
		Remaining:    len(v.dirty),
		BudgetLeft:   budget - examined,
		Generation:   v.generation,
	}, nil
}

// Validate checks the shared cargo, allocation, axle and counter facts.
func (v *VehicleSuspensionLedger) Validate() error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if v.stats.Vehicles != len(v.vehicles) {
		return fmt.Errorf("%w: vehicle count %d != %d", ErrBadSnapshot, v.stats.Vehicles, len(v.vehicles))
	}
	if v.stats.Revision != v.revision || v.stats.Generation != v.generation {
		return fmt.Errorf("%w: counter generations are inconsistent", ErrBadSnapshot)
	}

	expectedAxles := 0
	expectedCargo := 0
	expectedTotalLoad := 0
	dirtySeen := make(map[string]struct{}, len(v.dirty))
	for _, id := range v.dirty {
		if _, duplicate := dirtySeen[id]; duplicate {
			return fmt.Errorf("%w: duplicate dirty vehicle %q", ErrBadSnapshot, id)
		}
		dirtySeen[id] = struct{}{}
		if _, exists := v.dirtySet[id]; !exists {
			return fmt.Errorf("%w: dirty set missing %q", ErrBadSnapshot, id)
		}
		if _, exists := v.vehicles[id]; !exists {
			return fmt.Errorf("%w: dirty vehicle %q is unknown", ErrBadSnapshot, id)
		}
	}
	if len(dirtySeen) != len(v.dirtySet) {
		return fmt.Errorf("%w: dirty queue and set disagree", ErrBadSnapshot)
	}

	for vehicleID, vehicle := range v.vehicles {
		if vehicle.record.ID != vehicleID {
			return fmt.Errorf("%w: vehicle record id mismatch", ErrBadSnapshot)
		}
		if vehicle.record.Axles != len(vehicle.axles) || vehicle.record.Generation != vehicle.version {
			return fmt.Errorf("%w: vehicle %q record mismatch", ErrBadSnapshot, vehicleID)
		}
		if len(vehicle.axles) < 2 {
			return fmt.Errorf("%w: vehicle %q has fewer than two axles", ErrBadSnapshot, vehicleID)
		}
		for index, axle := range vehicle.axles {
			if axle.spec.SpringRate <= 0 {
				return fmt.Errorf("%w: vehicle %q axle %d has bad rate", ErrBadSnapshot, vehicleID, index)
			}
			if index > 0 && axle.spec.Offset <= vehicle.axles[index-1].spec.Offset {
				return fmt.Errorf("%w: vehicle %q offsets are not increasing", ErrBadSnapshot, vehicleID)
			}
			if axle.load < 0 || axle.compression < 0 {
				return fmt.Errorf("%w: vehicle %q axle %d has negative state", ErrBadSnapshot, vehicleID, index)
			}
			if !axle.attached && axle.load != 0 {
				return fmt.Errorf("%w: vehicle %q detached axle %d still carries load", ErrBadSnapshot, vehicleID, index)
			}
			if axle.compression != axleCompression(&axle) {
				return fmt.Errorf("%w: vehicle %q axle %d compression is stale", ErrBadSnapshot, vehicleID, index)
			}
		}

		orderSeen := make(map[string]struct{}, len(vehicle.order))
		for _, cargoID := range vehicle.order {
			if _, duplicate := orderSeen[cargoID]; duplicate {
				return fmt.Errorf("%w: vehicle %q has duplicate order cargo %q", ErrBadSnapshot, vehicleID, cargoID)
			}
			orderSeen[cargoID] = struct{}{}
			cargo, exists := vehicle.cargo[cargoID]
			if !exists || !cargo.cargo.Loaded || cargo.cargo.CargoID != cargoID || cargo.cargo.VehicleID != vehicleID {
				return fmt.Errorf("%w: vehicle %q order cargo %q is invalid", ErrBadSnapshot, vehicleID, cargoID)
			}
		}
		if len(vehicle.order) != vehicle.record.Cargo {
			return fmt.Errorf("%w: vehicle %q cargo count mismatch", ErrBadSnapshot, vehicleID)
		}

		expectedLoads := make([]int, len(vehicle.axles))
		vehicleTotal := 0
		for cargoID, cargo := range vehicle.cargo {
			record := cargo.cargo
			if record.CargoID != cargoID || record.VehicleID != vehicleID {
				return fmt.Errorf("%w: cargo %q identity mismatch", ErrBadSnapshot, cargoID)
			}
			if record.Mass <= 0 || !offsetInsideSpan(vehicle.axles, record.Offset) {
				return fmt.Errorf("%w: cargo %q has invalid facts", ErrBadSnapshot, cargoID)
			}
			if record.Loaded {
				if _, inOrder := orderSeen[cargoID]; !inOrder {
					return fmt.Errorf("%w: loaded cargo %q is absent from order", ErrBadSnapshot, cargoID)
				}
				vehicleTotal += record.Mass
				allocation := allocateCargo(vehicle.axles, record.Mass, record.Offset)
				for index := 0; index < allocation.count; index++ {
					expectedLoads[allocation.indices[index]] += allocation.shares[index]
				}
				expectedCargo++
				expectedTotalLoad += record.Mass
			}
		}
		if vehicleTotal != vehicle.record.TotalLoad {
			return fmt.Errorf("%w: vehicle %q total load %d != cargo %d", ErrBadSnapshot, vehicleID, vehicle.record.TotalLoad, vehicleTotal)
		}

		axleSum := 0
		for index, axle := range vehicle.axles {
			axleSum += axle.load
			if axle.load != expectedLoads[index] {
				return fmt.Errorf("%w: vehicle %q axle %d load %d != ledger allocation %d", ErrBadSnapshot, vehicleID, index, axle.load, expectedLoads[index])
			}
		}
		if axleSum != vehicle.record.TotalLoad {
			return fmt.Errorf("%w: vehicle %q axle sum %d != total %d", ErrBadSnapshot, vehicleID, axleSum, vehicle.record.TotalLoad)
		}
		expectedAxles += len(vehicle.axles)
	}

	if v.stats.Axles != expectedAxles || v.stats.Cargo != expectedCargo || v.stats.TotalLoad != expectedTotalLoad {
		return fmt.Errorf("%w: global stats disagree with ledger", ErrBadSnapshot)
	}
	return nil
}
