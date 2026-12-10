package task

import (
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the farm.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrPlotExists      = errors.New("farm plot already exists")
	ErrPlotNotFound    = errors.New("farm plot not found")
	ErrPlotBusy        = errors.New("farm plot already holds a crop")
	ErrPlotNotSown     = errors.New("farm plot holds no crop")
	ErrAlreadyMature   = errors.New("crop is already mature")
	ErrNotMature       = errors.New("crop is not mature yet")
	ErrPlotCapacity    = errors.New("farm plot capacity reached")
	ErrHarvestCapacity = errors.New("harvest record capacity reached")
	ErrBatchBudget     = errors.New("plot batch exceeds the configured limit")
	ErrTopBudget       = errors.New("crop request exceeds the configured ceiling")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Plot states kept by the farm.
const (
	// PlotEmpty marks a plot without a crop.
	PlotEmpty = "empty"
	// PlotGrowing marks a plot whose crop has not reached maturity.
	PlotGrowing = "growing"
	// PlotMature marks a plot whose crop may be harvested.
	PlotMature = "mature"
)

// Harvest states kept by the farm.
const (
	// HarvestActive marks a harvest recorded in the current cycle.
	HarvestActive = "active"
	// HarvestArchived marks a harvest from an earlier cycle.
	HarvestArchived = "archived"
)

// FarmConfig bounds one farm, its growth index and its harvest ledger.
type FarmConfig struct {
	// MaxPlots caps the number of plot records the farm holds, idle plots
	// included.
	MaxPlots int
	// MaxHarvests caps how many harvest records the ledger retains,
	// archived records included.
	MaxHarvests int
	// MaxBatch caps the entries accepted by one plot batch.
	MaxBatch int
	// GrowSteps is how many growth steps a crop needs to become mature.
	GrowSteps int
	// MaxYield caps the yield one sowing may promise.
	MaxYield int64
	// MaxTop caps one crop request.
	MaxTop int
	// HarvestRetention is how many cycles an archived harvest stays on the
	// books before it may be reclaimed.
	HarvestRetention uint64
	// PlotRetention is how many cycles an idle plot stays on the books
	// before it may be reclaimed.
	PlotRetention uint64
}

// Seed is one caller supplied sowing request.
type Seed struct {
	PlotID string
	Crop   string
	Yield  int64
}

// PlotReport is the externally visible state of one plot.
type PlotReport struct {
	PlotID   string
	Crop     string
	State    string
	Stage    int
	Mature   bool
	Yield    int64
	Cycle    uint64
	Sequence uint64
}

// HarvestRecord is the externally visible state of one harvest.
type HarvestRecord struct {
	HarvestID uint64
	PlotID    string
	FarmerID  string
	Crop      string
	Yield     int64
	Cycle     uint64
	State     string
}

// CropTotal aggregates the stored harvests of one crop.
type CropTotal struct {
	Crop     string
	Harvests int
	Yield    int64
}

// GrowthEntry is the population of one crop in the growth index.
type GrowthEntry struct {
	Crop    string
	Growing int
	Mature  int
}

// GrowthReport reports the state of the materialised growth index.
type GrowthReport struct {
	Cycle     uint64
	Crops     int
	Growing   int
	Mature    int
	Empty     int
	Refreshed bool
	Stale     bool
}

// FarmerSummary aggregates the stored harvests of one farmer.
type FarmerSummary struct {
	FarmerID   string
	Harvests   int
	TotalYield int64
	Plots      int
}

// BatchResult counts what one plot batch did.
type BatchResult struct {
	Accepted int
	Rejected int
}

// CompactionStatus reports the outcome of one compaction pass.
type CompactionStatus struct {
	Plots           int
	Harvests        int
	PendingPlots    int
	PendingHarvests int
	Cycle           uint64
}

// FarmStats counts the activity of one farm.
type FarmStats struct {
	Plots             int
	Empty             int
	Growing           int
	Mature            int
	HarvestRecords    int
	Sowns             int
	Growths           int
	Harvests          int
	Rejections        int
	Removals          int
	Cycles            uint64
	Refreshes         int
	Compactions       int
	ReclaimedPlots    int
	ReclaimedHarvests int
	Cycle             uint64
	TopYield          int64
}

// Farm keeps the plot ledger, the growth index and the harvest ledger on one
// shared cycle and budget.
type Farm struct {
	cfg      FarmConfig
	mu       sync.Mutex
	cycle    uint64
	seq      uint64
	plots    map[string]*plotState
	harvests map[uint64]*harvestState
	crops    map[string]*cropState
	farmers  map[string]*farmerState
	growth   map[string]*growthState
	fresh    bool
	stale    bool
	stats    FarmStats
	last     CompactionStatus
}

// plotState is the private state of one farm plot.
type plotState struct {
	plotID    string
	crop      string
	stage     int
	yield     int64
	cycle     uint64
	sequence  uint64
	idleSince uint64
}

// harvestState is the private record of one harvest.
type harvestState struct {
	harvestID uint64
	plotID    string
	farmerID  string
	crop      string
	yield     int64
	cycle     uint64
}

// cropState is the private aggregate of one crop.
type cropState struct {
	crop     string
	harvests int
	yield    int64
}

// farmerState is the private aggregate of one farmer's harvests.
type farmerState struct {
	farmerID   string
	harvests   int
	totalYield int64
	plots      map[string]struct{}
}

// growthState is the private population of one crop in the growth index.
type growthState struct {
	crop    string
	growing int
	mature  int
}

// NewFarm builds an empty farm in cycle one. No plot is tracked, no harvest
// has been recorded and the growth index has never been refreshed.
func NewFarm(cfg FarmConfig) *Farm {
	return &Farm{
		cfg:      cfg,
		cycle:    1,
		plots:    make(map[string]*plotState),
		harvests: make(map[uint64]*harvestState),
		crops:    make(map[string]*cropState),
		farmers:  make(map[string]*farmerState),
		growth:   make(map[string]*growthState),
		stale:    true,
	}
}

// Config returns the bounds the farm was built with.
func (f *Farm) Config() FarmConfig {
	return f.cfg
}

// Configure replaces the bounds of the farm. Invalid bounds and bounds that
// would shrink the plot ledger or the harvest ledger below their current
// population are rejected without changing anything. A successful configure
// keeps every plot, harvest and crop total untouched but invalidates the
// growth index.
func (f *Farm) Configure(cfg FarmConfig) error {
	return errNotImplemented
}

// AddPlot starts tracking one plot. An empty identity or an existing plot is
// rejected with ErrInvalidArgument or ErrPlotExists, and a full plot ledger
// with ErrPlotCapacity. A successful addition starts the plot empty in the
// current cycle.
func (f *Farm) AddPlot(plotID string) error {
	return errNotImplemented
}

// AddPlots starts tracking several plots. An empty batch, more entries than
// the configured batch limit, a duplicated or empty identity, or a plot that
// already exists rejects the whole batch with ErrInvalidArgument or
// ErrPlotExists and changes nothing. A batch that needs more free plots than
// the ledger has left is rejected with ErrPlotCapacity as a whole.
func (f *Farm) AddPlots(plotIDs []string) (BatchResult, error) {
	return BatchResult{}, errNotImplemented
}

// Sow places one crop on an empty plot. An empty plot or crop identity, and a
// non-positive or over the configured maximum yield are rejected with
// ErrInvalidArgument, an unknown plot with ErrPlotNotFound, and a plot that
// already holds a crop with ErrPlotBusy. A successful sowing starts the crop
// at the first growth stage, consumes the next sequence number and updates the
// growth index.
func (f *Farm) Sow(seed Seed) (PlotReport, error) {
	return PlotReport{}, errNotImplemented
}

// Grow advances the crop of one plot by one growth stage. An unknown plot is
// rejected with ErrPlotNotFound, a plot without a crop with ErrPlotNotSown,
// and a mature crop with ErrAlreadyMature. A successful growth updates the
// growth index.
func (f *Farm) Grow(plotID string) (PlotReport, error) {
	return PlotReport{}, errNotImplemented
}

// Harvest collects the mature crop of one plot for one farmer. An empty plot
// or farmer identity is rejected with ErrInvalidArgument, an unknown plot with
// ErrPlotNotFound, a plot without a crop with ErrPlotNotSown, an immature crop
// with ErrNotMature, and a full harvest ledger with ErrHarvestCapacity while
// the crop stays in place. A successful harvest records the yield, clears the
// plot, updates the crop totals and the farmer summary, and invalidates the
// growth index.
func (f *Farm) Harvest(plotID, farmerID string) (HarvestRecord, error) {
	return HarvestRecord{}, errNotImplemented
}

// PlotState reports one plot without exposing the private state behind it.
func (f *Farm) PlotState(plotID string) (PlotReport, bool) {
	return PlotReport{}, false
}

// PlotCount reports how many plots the farm tracks, idle plots included.
func (f *Farm) PlotCount() int {
	return 0
}

// EmptyCount reports how many tracked plots hold no crop.
func (f *Farm) EmptyCount() int {
	return 0
}

// GrowingCount reports how many tracked plots hold an immature crop.
func (f *Farm) GrowingCount() int {
	return 0
}

// MatureCount reports how many tracked plots hold a mature crop.
func (f *Farm) MatureCount() int {
	return 0
}

// GrowthIndex reports the population of every crop currently planted, ordered
// by crop identity.
func (f *Farm) GrowthIndex() []GrowthEntry {
	return nil
}

// RefreshGrowthIndex rebuilds the growth index from the plot ledger and reports
// the resulting population. It never changes a plot.
func (f *Farm) RefreshGrowthIndex() (GrowthReport, error) {
	return GrowthReport{}, errNotImplemented
}

// GrowthIndexStatus reports the current cycle and the growth index population
// together with its freshness.
func (f *Farm) GrowthIndexStatus() GrowthReport {
	return GrowthReport{}
}

// CropTotal reports the stored harvest aggregate of one crop.
func (f *Farm) CropTotal(crop string) (CropTotal, bool) {
	return CropTotal{}, false
}

// CropTotals reports every crop with stored harvests, ordered by yield from
// high to low and then by crop identity.
func (f *Farm) CropTotals() []CropTotal {
	return nil
}

// FarmerYield aggregates the stored harvests of one farmer. Archived harvests
// still count until reclaimed.
func (f *Farm) FarmerYield(farmerID string) (FarmerSummary, bool) {
	return FarmerSummary{}, false
}

// Harvests returns the stored harvests of one plot in harvest order.
func (f *Farm) Harvests(plotID string) []HarvestRecord {
	return nil
}

// RemovePlot stops tracking one plot and frees its slot immediately. An
// unknown plot is rejected and a crop still on the plot is discarded.
func (f *Farm) RemovePlot(plotID string) error {
	return errNotImplemented
}

// AdvanceCycle advances the cycle and returns the new value. Harvests of
// earlier cycles become archived so they leave the current cycle but stay on
// the books until reclaimed, and idle plots keep waiting for their retention
// boundary. Growing and mature crops are unaffected.
func (f *Farm) AdvanceCycle() uint64 {
	return 0
}

// Cycle returns the current cycle.
func (f *Farm) Cycle() uint64 {
	return f.cycle
}

// Compact reclaims idle plots and archived harvests that lie more than their
// configured retentions behind the current cycle. It reports how many plots
// and harvests were reclaimed together with how many idle plots and archived
// harvests are still retained, and never changes a plot that holds a crop.
func (f *Farm) Compact() (CompactionStatus, error) {
	return CompactionStatus{}, errNotImplemented
}

// Compaction reports the outcome of the latest compaction pass.
func (f *Farm) Compaction() CompactionStatus {
	return f.last
}

// TopCrops reports the leading crops by stored yield. A limit below one is
// rejected with ErrInvalidArgument and a limit above the configured ceiling
// with ErrTopBudget.
func (f *Farm) TopCrops(limit int) ([]CropTotal, error) {
	return nil, errNotImplemented
}

// Stats reports the counters of the farm.
func (f *Farm) Stats() FarmStats {
	return f.stats
}

// Snapshot exports the whole farm, including plots, harvests, the growth index
// and the stats, as opaque bytes.
func (f *Farm) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole farm with an opaque snapshot. A malformed
// snapshot is rejected without changing the current farm.
func (f *Farm) Restore(data []byte) error {
	return errNotImplemented
}

// validFarmConfig reports whether the bounds are usable.
func validFarmConfig(cfg FarmConfig) bool {
	return cfg.MaxPlots > 0 &&
		cfg.MaxHarvests > 0 &&
		cfg.MaxBatch > 0 &&
		cfg.MaxBatch <= cfg.MaxPlots &&
		cfg.GrowSteps > 0 &&
		cfg.MaxYield > 0 &&
		cfg.MaxTop > 0 &&
		cfg.MaxTop <= cfg.MaxPlots
}
