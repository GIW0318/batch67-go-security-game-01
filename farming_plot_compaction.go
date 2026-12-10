package task

import (
	"errors"
	"sort"
	"sync"
)

// errNotImplemented is retained from the original skeleton.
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
	PlotEmpty   = "empty"
	PlotGrowing = "growing"
	PlotMature  = "mature"
)

// Harvest states kept by the farm.
const (
	HarvestActive   = "active"
	HarvestArchived = "archived"
)

// FarmConfig bounds one farm, its growth index and its harvest ledger.
type FarmConfig struct {
	MaxPlots         int
	MaxHarvests      int
	MaxBatch         int
	GrowSteps        int
	MaxYield         int64
	MaxTop           int
	HarvestRetention uint64
	PlotRetention    uint64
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
	cfg          FarmConfig
	mu           sync.Mutex
	cycle        uint64
	seq          uint64
	sowSeq       uint64
	plots        map[string]*plotState
	harvests     map[uint64]*harvestState
	crops        map[string]*cropState
	farmers      map[string]*farmerState
	farmerPlots  map[farmerPlotKey]struct{}
	growth       map[string]*growthState
	growthOrder  []string
	plotHarvests map[string][]uint64
	fresh        bool
	stale        bool
	stats        FarmStats
	last         CompactionStatus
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

// farmerPlotKey identifies one distinct farmer-plot pair with a compact
// struct key; the string headers share the retained harvest strings.
type farmerPlotKey struct {
	farmerID string
	plotID   string
}

// farmerState is the private aggregate of one farmer's harvests.
type farmerState struct {
	farmerID   string
	harvests   int
	totalYield int64
	plots      int
}

// growthState is the private population of one crop in the growth index.
type growthState struct {
	crop    string
	growing int
	mature  int
}

// NewFarm builds an empty farm in cycle one.
func NewFarm(cfg FarmConfig) *Farm {
	return &Farm{
		cfg:          cfg,
		cycle:        1,
		plots:        make(map[string]*plotState),
		harvests:     make(map[uint64]*harvestState),
		crops:        make(map[string]*cropState),
		farmers:      make(map[string]*farmerState),
		farmerPlots:  make(map[farmerPlotKey]struct{}),
		growth:       make(map[string]*growthState),
		growthOrder:  make([]string, 0),
		plotHarvests: make(map[string][]uint64),
		stale:        true,
		stats:        FarmStats{Cycle: 1},
	}
}

// Config returns the bounds the farm was built with.
func (f *Farm) Config() FarmConfig {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cfg
}

// Configure replaces the bounds of the farm.
func (f *Farm) Configure(cfg FarmConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !validFarmConfig(cfg) {
		return ErrInvalidArgument
	}
	if cfg.MaxPlots < len(f.plots) || cfg.MaxHarvests < len(f.harvests) {
		return ErrInvalidArgument
	}
	f.cfg = cfg
	f.rebuildGrowthLocked()
	f.fresh = false
	f.stale = true
	return nil
}

// AddPlot starts tracking one plot.
func (f *Farm) AddPlot(plotID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if plotID == "" {
		return ErrInvalidArgument
	}
	if _, exists := f.plots[plotID]; exists {
		return ErrPlotExists
	}
	if len(f.plots) >= f.cfg.MaxPlots {
		return ErrPlotCapacity
	}
	f.plots[plotID] = &plotState{plotID: plotID, cycle: f.cycle, idleSince: f.cycle}
	f.stats.Plots = len(f.plots)
	f.stats.Empty++
	f.markGrowthStaleLocked()
	return nil
}

// AddPlots starts tracking several plots as one atomic batch.
func (f *Farm) AddPlots(plotIDs []string) (BatchResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(plotIDs) == 0 {
		return BatchResult{}, ErrInvalidArgument
	}
	if len(plotIDs) > f.cfg.MaxBatch {
		return BatchResult{}, ErrBatchBudget
	}
	seen := make(map[string]struct{}, len(plotIDs))
	for _, plotID := range plotIDs {
		if plotID == "" {
			return BatchResult{}, ErrInvalidArgument
		}
		if _, duplicate := seen[plotID]; duplicate {
			return BatchResult{}, ErrInvalidArgument
		}
		seen[plotID] = struct{}{}
		if _, exists := f.plots[plotID]; exists {
			return BatchResult{}, ErrInvalidArgument
		}
	}
	if len(f.plots)+len(plotIDs) > f.cfg.MaxPlots {
		return BatchResult{}, ErrPlotCapacity
	}
	for _, plotID := range plotIDs {
		f.plots[plotID] = &plotState{plotID: plotID, cycle: f.cycle, idleSince: f.cycle}
	}
	f.stats.Plots = len(f.plots)
	f.stats.Empty += len(plotIDs)
	f.markGrowthStaleLocked()
	return BatchResult{Accepted: len(plotIDs), Rejected: 0}, nil
}

// Sow places one crop on an empty plot.
func (f *Farm) Sow(seed Seed) (PlotReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if seed.PlotID == "" || seed.Crop == "" || seed.Yield <= 0 || seed.Yield > f.cfg.MaxYield {
		f.stats.Rejections++
		return PlotReport{}, ErrInvalidArgument
	}
	plot, ok := f.plots[seed.PlotID]
	if !ok {
		f.stats.Rejections++
		return PlotReport{}, ErrPlotNotFound
	}
	if plot.crop != "" {
		return PlotReport{}, ErrPlotBusy
	}

	f.sowSeq++
	plot.crop = seed.Crop
	plot.stage = 1
	plot.yield = seed.Yield
	plot.cycle = f.cycle
	plot.sequence = f.sowSeq

	if f.cfg.GrowSteps <= 1 {
		f.applyGrowthDeltaLocked(seed.Crop, 0, 1)
		f.stats.Mature++
	} else {
		f.applyGrowthDeltaLocked(seed.Crop, 1, 0)
		f.stats.Growing++
	}
	f.stats.Empty--
	f.stats.Sowns++
	f.markGrowthStaleLocked()
	return f.plotReportLocked(plot), nil
}

// Grow advances the crop of one plot by one growth stage.
func (f *Farm) Grow(plotID string) (PlotReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	plot, ok := f.plots[plotID]
	if !ok {
		f.stats.Rejections++
		return PlotReport{}, ErrPlotNotFound
	}
	if plot.crop == "" {
		f.stats.Rejections++
		return PlotReport{}, ErrPlotNotSown
	}
	if plot.stage >= f.cfg.GrowSteps {
		f.stats.Rejections++
		return PlotReport{}, ErrAlreadyMature
	}

	plot.stage++
	plot.cycle = f.cycle
	if plot.stage >= f.cfg.GrowSteps {
		f.applyGrowthDeltaLocked(plot.crop, -1, 1)
		f.stats.Growing--
		f.stats.Mature++
	}
	f.stats.Growths++
	f.markGrowthStaleLocked()
	return f.plotReportLocked(plot), nil
}

// Harvest collects the mature crop of one plot for one farmer. The claim,
// ledger insertion and projection updates happen under one lock, so concurrent
// callers can never collect the same crop twice.
func (f *Farm) Harvest(plotID, farmerID string) (HarvestRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if plotID == "" || farmerID == "" {
		f.stats.Rejections++
		return HarvestRecord{}, ErrInvalidArgument
	}
	plot, ok := f.plots[plotID]
	if !ok {
		f.stats.Rejections++
		return HarvestRecord{}, ErrPlotNotFound
	}
	if plot.crop == "" {
		f.stats.Rejections++
		return HarvestRecord{}, ErrPlotNotSown
	}
	if plot.stage < f.cfg.GrowSteps {
		f.stats.Rejections++
		return HarvestRecord{}, ErrNotMature
	}
	if len(f.harvests) >= f.cfg.MaxHarvests {
		f.stats.Rejections++
		return HarvestRecord{}, ErrHarvestCapacity
	}

	crop := plot.crop
	yieldValue := plot.yield
	canonicalPlotID := plot.plotID

	f.seq++
	record := &harvestState{
		harvestID: f.seq,
		plotID:    canonicalPlotID,
		farmerID:  farmerID,
		crop:      crop,
		yield:     yieldValue,
		cycle:     f.cycle,
	}
	f.harvests[record.harvestID] = record
	f.plotHarvests[canonicalPlotID] = append(f.plotHarvests[canonicalPlotID], record.harvestID)

	f.applyGrowthDeltaLocked(crop, 0, -1)
	f.stats.Mature--
	f.stats.Empty++

	plot.crop = ""
	plot.stage = 0
	plot.yield = 0
	plot.cycle = f.cycle
	plot.sequence = 0
	plot.idleSince = f.cycle

	cropTotal := f.crops[crop]
	if cropTotal == nil {
		cropTotal = &cropState{crop: crop}
		f.crops[crop] = cropTotal
	}
	cropTotal.harvests++
	cropTotal.yield += yieldValue

	farmer := f.farmers[farmerID]
	if farmer == nil {
		farmer = &farmerState{farmerID: farmerID}
		f.farmers[farmerID] = farmer
	}
	farmer.harvests++
	farmer.totalYield += yieldValue
	farmerPlot := farmerPlotKey{farmerID: farmerID, plotID: canonicalPlotID}
	if _, exists := f.farmerPlots[farmerPlot]; !exists {
		f.farmerPlots[farmerPlot] = struct{}{}
		farmer.plots++
	}

	f.stats.Harvests++
	f.stats.HarvestRecords = len(f.harvests)
	if yieldValue > f.stats.TopYield {
		f.stats.TopYield = yieldValue
	}
	f.markGrowthStaleLocked()
	return harvestRecordLocked(record, f.cycle), nil
}

// PlotState reports one plot without exposing the private state behind it.
func (f *Farm) PlotState(plotID string) (PlotReport, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	plot, ok := f.plots[plotID]
	if !ok {
		return PlotReport{}, false
	}
	return f.plotReportLocked(plot), true
}

// PlotCount reports how many plots the farm tracks, idle plots included.
func (f *Farm) PlotCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.plots)
}

// EmptyCount reports how many tracked plots hold no crop.
func (f *Farm) EmptyCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stats.Empty
}

// GrowingCount reports how many tracked plots hold an immature crop.
func (f *Farm) GrowingCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stats.Growing
}

// MatureCount reports how many tracked plots hold a mature crop.
func (f *Farm) MatureCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stats.Mature
}

// GrowthIndex reports the population of every crop currently planted, ordered
// by crop identity.
func (f *Farm) GrowthIndex() []GrowthEntry {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.growthEntriesLocked()
}

// RefreshGrowthIndex rebuilds the growth index from the plot ledger and
// reports the resulting population. It never changes a plot.
func (f *Farm) RefreshGrowthIndex() (GrowthReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	growing, mature, empty := f.rebuildGrowthLocked()
	f.stats.Refreshes++
	f.fresh = true
	f.stale = false
	return GrowthReport{
		Cycle:     f.cycle,
		Crops:     len(f.growthOrder),
		Growing:   growing,
		Mature:    mature,
		Empty:     empty,
		Refreshed: true,
		Stale:     false,
	}, nil
}

// GrowthIndexStatus reports the current cycle and the growth index population
// together with its freshness.
func (f *Farm) GrowthIndexStatus() GrowthReport {
	f.mu.Lock()
	defer f.mu.Unlock()
	growing, mature := growthTotalsLocked(f.growth)
	return GrowthReport{
		Cycle:     f.cycle,
		Crops:     len(f.growthOrder),
		Growing:   growing,
		Mature:    mature,
		Empty:     len(f.plots) - growing - mature,
		Refreshed: f.fresh,
		Stale:     f.stale,
	}
}

// CropTotal reports the stored harvest aggregate of one crop.
func (f *Farm) CropTotal(crop string) (CropTotal, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	total, ok := f.crops[crop]
	if !ok {
		return CropTotal{}, false
	}
	return CropTotal{Crop: total.crop, Harvests: total.harvests, Yield: total.yield}, true
}

// CropTotals reports every crop with stored harvests, ordered by yield from
// high to low and then by crop identity.
func (f *Farm) CropTotals() []CropTotal {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cropTotalsLocked()
}

// FarmerYield aggregates the stored harvests of one farmer. Archived harvests
// still count until reclaimed.
func (f *Farm) FarmerYield(farmerID string) (FarmerSummary, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	farmer, ok := f.farmers[farmerID]
	if !ok {
		return FarmerSummary{}, false
	}
	return FarmerSummary{
		FarmerID:   farmer.farmerID,
		Harvests:   farmer.harvests,
		TotalYield: farmer.totalYield,
		Plots:      farmer.plots,
	}, true
}

// Harvests returns the stored harvests of one plot in harvest order.
func (f *Farm) Harvests(plotID string) []HarvestRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := f.plotHarvests[plotID]
	if len(ids) == 0 {
		return nil
	}
	records := make([]HarvestRecord, 0, len(ids))
	for _, harvestID := range ids {
		record, ok := f.harvests[harvestID]
		if !ok {
			continue
		}
		records = append(records, harvestRecordLocked(record, f.cycle))
	}
	return records
}

// RemovePlot stops tracking one plot and frees its slot immediately. A crop
// still on the plot is discarded. Harvest facts remain in the ledger until
// their own retention boundary.
func (f *Farm) RemovePlot(plotID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if plotID == "" {
		return ErrInvalidArgument
	}
	plot, ok := f.plots[plotID]
	if !ok {
		return ErrPlotNotFound
	}
	if plot.crop != "" {
		if plot.stage >= f.cfg.GrowSteps {
			f.applyGrowthDeltaLocked(plot.crop, 0, -1)
			f.stats.Mature--
		} else {
			f.applyGrowthDeltaLocked(plot.crop, -1, 0)
			f.stats.Growing--
		}
	} else {
		f.stats.Empty--
	}
	delete(f.plots, plotID)
	f.stats.Plots = len(f.plots)
	f.stats.Removals++
	f.markGrowthStaleLocked()
	return nil
}

// AdvanceCycle advances the cycle and returns the new value. Harvests of
// earlier cycles become archived by their cycle watermark, idle plots keep
// their last-activity boundary, and planted crops remain on their plots.
func (f *Farm) AdvanceCycle() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cycle++
	for _, plot := range f.plots {
		plot.cycle = f.cycle
	}
	f.stats.Cycles++
	f.stats.Cycle = f.cycle
	f.markGrowthStaleLocked()
	return f.cycle
}

// Cycle returns the current cycle.
func (f *Farm) Cycle() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cycle
}

// Compact reclaims idle plots and archived harvests that lie more than their
// configured retentions behind the current cycle.
func (f *Farm) Compact() (CompactionStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reclaimedPlots := 0
	pendingPlots := 0
	for plotID, plot := range f.plots {
		if plot.crop == "" && plot.idleSince <= f.cycle && f.cycle-plot.idleSince > f.cfg.PlotRetention {
			delete(f.plots, plotID)
			reclaimedPlots++
			f.stats.Empty--
			continue
		}
		if plot.crop == "" {
			pendingPlots++
		}
	}

	reclaimedHarvests := 0
	pendingHarvests := 0
	for harvestID, record := range f.harvests {
		if record.cycle < f.cycle && f.cycle-record.cycle > f.cfg.HarvestRetention {
			delete(f.harvests, harvestID)
			reclaimedHarvests++
			continue
		}
		if record.cycle < f.cycle {
			pendingHarvests++
		}
	}

	if reclaimedHarvests > 0 {
		f.rebuildHarvestProjectionsLocked()
	}

	f.stats.Plots = len(f.plots)
	f.stats.HarvestRecords = len(f.harvests)
	f.stats.Compactions++
	f.stats.ReclaimedPlots += reclaimedPlots
	f.stats.ReclaimedHarvests += reclaimedHarvests
	if reclaimedPlots > 0 {
		f.markGrowthStaleLocked()
	}

	f.last = CompactionStatus{
		Plots:           reclaimedPlots,
		Harvests:        reclaimedHarvests,
		PendingPlots:    pendingPlots,
		PendingHarvests: pendingHarvests,
		Cycle:           f.cycle,
	}
	return f.last, nil
}

// Compaction reports the outcome of the latest compaction pass.
func (f *Farm) Compaction() CompactionStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

// TopCrops reports the leading crops by stored yield.
func (f *Farm) TopCrops(limit int) ([]CropTotal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if limit < 1 {
		return nil, ErrInvalidArgument
	}
	if limit > f.cfg.MaxTop {
		return nil, ErrTopBudget
	}
	entries := f.cropTotalsLocked()
	if len(entries) > limit {
		entries = entries[:limit]
	}
	return entries, nil
}

// Stats reports the counters of the farm.
func (f *Farm) Stats() FarmStats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stats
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

func (f *Farm) markGrowthStaleLocked() {
	f.fresh = false
	f.stale = true
}

func (f *Farm) plotReportLocked(plot *plotState) PlotReport {
	report := PlotReport{
		PlotID:   plot.plotID,
		Crop:     plot.crop,
		Stage:    plot.stage,
		Yield:    plot.yield,
		Cycle:    plot.cycle,
		Sequence: plot.sequence,
	}
	if plot.crop != "" {
		if plot.stage >= f.cfg.GrowSteps {
			report.State = PlotMature
			report.Mature = true
		} else {
			report.State = PlotGrowing
		}
	} else {
		report.State = PlotEmpty
	}
	return report
}

func harvestRecordLocked(record *harvestState, currentCycle uint64) HarvestRecord {
	state := HarvestActive
	if record.cycle != currentCycle {
		state = HarvestArchived
	}
	return HarvestRecord{
		HarvestID: record.harvestID,
		PlotID:    record.plotID,
		FarmerID:  record.farmerID,
		Crop:      record.crop,
		Yield:     record.yield,
		Cycle:     record.cycle,
		State:     state,
	}
}

func (f *Farm) applyGrowthDeltaLocked(crop string, growingDelta, matureDelta int) {
	state := f.growth[crop]
	if state == nil {
		if growingDelta <= 0 && matureDelta <= 0 {
			return
		}
		state = &growthState{crop: crop}
		f.growth[crop] = state
		f.growthOrder = insertSortedString(f.growthOrder, crop)
	}
	state.growing += growingDelta
	state.mature += matureDelta
	if state.growing == 0 && state.mature == 0 {
		delete(f.growth, crop)
		index := sort.SearchStrings(f.growthOrder, crop)
		if index < len(f.growthOrder) && f.growthOrder[index] == crop {
			f.growthOrder = append(f.growthOrder[:index], f.growthOrder[index+1:]...)
		}
	}
}

func insertSortedString(order []string, value string) []string {
	index := sort.SearchStrings(order, value)
	order = append(order, "")
	copy(order[index+1:], order[index:])
	order[index] = value
	return order
}

func growthTotalsLocked(growth map[string]*growthState) (int, int) {
	growing, mature := 0, 0
	for _, state := range growth {
		growing += state.growing
		mature += state.mature
	}
	return growing, mature
}

func (f *Farm) growthEntriesLocked() []GrowthEntry {
	entries := make([]GrowthEntry, 0, len(f.growthOrder))
	for _, crop := range f.growthOrder {
		state := f.growth[crop]
		if state == nil {
			continue
		}
		entries = append(entries, GrowthEntry{Crop: crop, Growing: state.growing, Mature: state.mature})
	}
	return entries
}

func (f *Farm) cropTotalsLocked() []CropTotal {
	entries := make([]CropTotal, 0, len(f.crops))
	for _, total := range f.crops {
		entries = append(entries, CropTotal{Crop: total.crop, Harvests: total.harvests, Yield: total.yield})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Yield != entries[j].Yield {
			return entries[i].Yield > entries[j].Yield
		}
		return entries[i].Crop < entries[j].Crop
	})
	return entries
}

func (f *Farm) rebuildGrowthLocked() (int, int, int) {
	growth, order := rebuildGrowthFromPlotsLocked(f.plots, f.cfg.GrowSteps)
	f.growth = growth
	f.growthOrder = order
	growing, mature := growthTotalsLocked(growth)
	empty := len(f.plots) - growing - mature
	f.stats.Growing = growing
	f.stats.Mature = mature
	f.stats.Empty = empty
	return growing, mature, empty
}

func rebuildGrowthFromPlotsLocked(plots map[string]*plotState, growSteps int) (map[string]*growthState, []string) {
	growth := make(map[string]*growthState)
	for _, plot := range plots {
		if plot.crop == "" {
			continue
		}
		state := growth[plot.crop]
		if state == nil {
			state = &growthState{crop: plot.crop}
			growth[plot.crop] = state
		}
		if plot.stage >= growSteps {
			state.mature++
		} else {
			state.growing++
		}
	}
	order := make([]string, 0, len(growth))
	for crop := range growth {
		order = append(order, crop)
	}
	sort.Strings(order)
	return growth, order
}

func (f *Farm) rebuildHarvestProjectionsLocked() {
	crops, farmers, plotHarvests, farmerPlots := rebuildHarvestProjectionsFromRecordsLocked(f.harvests)
	f.crops = crops
	f.farmers = farmers
	f.plotHarvests = plotHarvests
	f.farmerPlots = farmerPlots
}

func rebuildHarvestProjectionsFromRecordsLocked(harvests map[uint64]*harvestState) (map[string]*cropState, map[string]*farmerState, map[string][]uint64, map[farmerPlotKey]struct{}) {
	crops := make(map[string]*cropState)
	farmers := make(map[string]*farmerState)
	plotHarvests := make(map[string][]uint64)
	farmerPlots := make(map[farmerPlotKey]struct{})
	ids := make([]uint64, 0, len(harvests))
	for harvestID := range harvests {
		ids = append(ids, harvestID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, harvestID := range ids {
		record := harvests[harvestID]
		crop := crops[record.crop]
		if crop == nil {
			crop = &cropState{crop: record.crop}
			crops[record.crop] = crop
		}
		crop.harvests++
		crop.yield += record.yield

		farmer := farmers[record.farmerID]
		if farmer == nil {
			farmer = &farmerState{farmerID: record.farmerID}
			farmers[record.farmerID] = farmer
		}
		farmer.harvests++
		farmer.totalYield += record.yield
		farmerPlot := farmerPlotKey{farmerID: record.farmerID, plotID: record.plotID}
		if _, exists := farmerPlots[farmerPlot]; !exists {
			farmerPlots[farmerPlot] = struct{}{}
			farmer.plots++
		}

		plotHarvests[record.plotID] = append(plotHarvests[record.plotID], record.harvestID)
	}
	return crops, farmers, plotHarvests, farmerPlots
}
