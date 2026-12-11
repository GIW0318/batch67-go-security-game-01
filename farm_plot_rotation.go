package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the farm ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrPlotExists      = errors.New("plot already exists")
	ErrPlotNotFound    = errors.New("plot not found")
	ErrPlotOccupied    = errors.New("plot is already planted")
	ErrPlotEmpty       = errors.New("plot is empty")
	ErrCropExists      = errors.New("crop already registered")
	ErrCropNotFound    = errors.New("crop not found")
	ErrWaterCap        = errors.New("water exceeds plot capacity")
	ErrCropNotRipe     = errors.New("crop is not ripe")
	ErrPlotCap         = errors.New("plot capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Crop stages kept by the farm ledger.
const (
	StageEmpty    = "empty"
	StageGrowing  = "growing"
	StageRipe     = "ripe"
	StageWithered = "withered"
)

// FarmConfig bounds one farm ledger.
type FarmConfig struct {
	MaxPlots    int
	MaxCrops    int
	GrowthTicks int64
	MaxWater    int
}

// CropSpec describes one crop variety.
type CropSpec struct {
	ID           string
	Output       string
	GrowTicks    int64
	Yield        int64
	WaterPerTick int
}

// Plot is the externally visible state of one farm plot.
type Plot struct {
	ID         string
	Crop       string
	Stage      string
	Growth     int64
	Water      int
	Rotation   int
	Generation uint64
}

// Harvest is one completed harvest.
type Harvest struct {
	PlotID   string
	Crop     string
	Yield    int64
	Rotation int
	At       int64
}

// FarmStats counts the activity of one farm ledger.
type FarmStats struct {
	Plots      int
	Growing    int
	Ripe       int
	Withered   int
	Harvested  int
	Rejections int
	TotalYield int64
	Generation uint64
}

// FarmPlotCycle tracks farm plots, crop varieties, growth progress and the
// rotation history that survives harvests.
type FarmPlotCycle struct {
	cfg      FarmConfig
	mu       sync.Mutex
	now      int64
	gen      uint64
	plots    map[string]*plotEntry
	crops    map[string]*cropEntry
	harvests map[string][]Harvest
	stats    FarmStats
}

// plotEntry keeps the private material of one plot.
type plotEntry struct {
	view     Plot
	rotation int
	water    int
}

// cropEntry keeps the private material of one crop.
type cropEntry struct {
	view      CropSpec
	harvested int64
}

// NewFarmPlotCycle builds an empty farm with the given bounds.
func NewFarmPlotCycle(cfg FarmConfig) *FarmPlotCycle {
	return &FarmPlotCycle{
		cfg:      cfg,
		plots:    make(map[string]*plotEntry),
		crops:    make(map[string]*cropEntry),
		harvests: make(map[string][]Harvest),
	}
}

// Configure replaces the bounds of the farm.
func (f *FarmPlotCycle) Configure(cfg FarmConfig) error {
	return errNotImplemented
}

// Config returns the bounds the farm was built with.
func (f *FarmPlotCycle) Config() FarmConfig {
	return f.cfg
}

// SetClock advances the logical clock of the farm.
func (f *FarmPlotCycle) SetClock(now int64) error {
	return errNotImplemented
}

// AddPlot records one empty farm plot.
func (f *FarmPlotCycle) AddPlot(id string) (Plot, error) {
	return Plot{}, errNotImplemented
}

// RemovePlot drops one empty or withered plot.
func (f *FarmPlotCycle) RemovePlot(id string) (Plot, error) {
	return Plot{}, errNotImplemented
}

// RegisterCrop records one crop variety.
func (f *FarmPlotCycle) RegisterCrop(id, output string, growTicks, yield int64, waterPerTick int) (CropSpec, error) {
	return CropSpec{}, errNotImplemented
}

// RemoveCrop drops one crop variety.
func (f *FarmPlotCycle) RemoveCrop(id string) (CropSpec, error) {
	return CropSpec{}, errNotImplemented
}

// Crop returns the public view of one crop variety.
func (f *FarmPlotCycle) Crop(id string) (CropSpec, bool) {
	return CropSpec{}, false
}

// Crops lists the registered crop identifiers.
func (f *FarmPlotCycle) Crops() []string {
	return nil
}

// Plant starts one crop on an empty plot.
func (f *FarmPlotCycle) Plant(plotID, cropID string) (Plot, error) {
	return Plot{}, errNotImplemented
}

// Water adds water to one growing plot.
func (f *FarmPlotCycle) Water(plotID string, amount int) (Plot, error) {
	return Plot{}, errNotImplemented
}

// Advance moves the clock forward and grows every watered plot.
func (f *FarmPlotCycle) Advance(ticks int64) ([]Plot, error) {
	return nil, errNotImplemented
}

// Harvest collects one ripe crop and advances the plot rotation.
func (f *FarmPlotCycle) Harvest(plotID string) (Harvest, error) {
	return Harvest{}, errNotImplemented
}

// Clear resets one withered or empty plot for replanting.
func (f *FarmPlotCycle) Clear(plotID string) (Plot, error) {
	return Plot{}, errNotImplemented
}

// Plot returns the public view of one farm plot.
func (f *FarmPlotCycle) Plot(id string) (Plot, bool) {
	return Plot{}, false
}

// Plots lists the identifiers of all farm plots.
func (f *FarmPlotCycle) Plots() []string {
	return nil
}

// Stage reports the current stage of one plot.
func (f *FarmPlotCycle) Stage(plotID string) string {
	return ""
}

// WaterLevel reports the stored water of one plot.
func (f *FarmPlotCycle) WaterLevel(plotID string) int {
	return 0
}

// Rotation reports how many harvests one plot has completed.
func (f *FarmPlotCycle) Rotation(plotID string) int {
	return 0
}

// HarvestLog lists the harvests of one crop in completion order.
func (f *FarmPlotCycle) HarvestLog(cropID string) []Harvest {
	return nil
}

// TotalYield reports how many output units one crop has produced.
func (f *FarmPlotCycle) TotalYield(cropID string) int64 {
	return 0
}

// Stats reports the counters of the farm.
func (f *FarmPlotCycle) Stats() FarmStats {
	return FarmStats{}
}

// Generation reports the generation of the farm.
func (f *FarmPlotCycle) Generation() uint64 {
	return f.gen
}

// Snapshot exports the plots, crops, rotation history and counters.
func (f *FarmPlotCycle) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole farm state with a snapshot.
func (f *FarmPlotCycle) Restore(data []byte) error {
	return errNotImplemented
}

// farmSnapshot is the serialized form written by Snapshot.
type farmSnapshot struct {
	Version  int
	Config   FarmConfig
	Now      int64
	Gen      uint64
	Plots    []Plot
	Crops    []CropSpec
	Harvests []Harvest
	Stats    FarmStats
}

// marshalFarmSnapshot encodes a snapshot.
func marshalFarmSnapshot(snap farmSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validFarmConfig reports whether the bounds are usable.
func validFarmConfig(cfg FarmConfig) bool {
	return cfg.MaxPlots > 0 && cfg.MaxCrops > 0 && cfg.GrowthTicks > 0 && cfg.MaxWater > 0
}
