package task

import (
	"encoding/binary"
	"hash/crc32"
	"sort"
)

const (
	farmSnapshotMagic   = "FARMCOMP1"
	farmSnapshotVersion = uint16(1)
	snapFlagFresh       = uint8(1 << 0)
	snapFlagStale       = uint8(1 << 1)
)

// Snapshot exports the whole farm as versioned, checksummed opaque bytes.
func (f *Farm) Snapshot() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	writer := &farmSnapshotWriter{}
	writer.bytes([]byte(farmSnapshotMagic))
	writer.u16(farmSnapshotVersion)

	writer.i64(int64(f.cfg.MaxPlots))
	writer.i64(int64(f.cfg.MaxHarvests))
	writer.i64(int64(f.cfg.MaxBatch))
	writer.i64(int64(f.cfg.GrowSteps))
	writer.i64(f.cfg.MaxYield)
	writer.i64(int64(f.cfg.MaxTop))
	writer.u64(f.cfg.HarvestRetention)
	writer.u64(f.cfg.PlotRetention)

	writer.u64(f.cycle)
	writer.u64(f.seq)
	writer.u64(f.sowSeq)
	var flags uint8
	if f.fresh {
		flags |= snapFlagFresh
	}
	if f.stale {
		flags |= snapFlagStale
	}
	writer.u8(flags)

	writer.i64(int64(f.stats.Plots))
	writer.i64(int64(f.stats.Empty))
	writer.i64(int64(f.stats.Growing))
	writer.i64(int64(f.stats.Mature))
	writer.i64(int64(f.stats.HarvestRecords))
	writer.i64(int64(f.stats.Sowns))
	writer.i64(int64(f.stats.Growths))
	writer.i64(int64(f.stats.Harvests))
	writer.i64(int64(f.stats.Rejections))
	writer.i64(int64(f.stats.Removals))
	writer.u64(f.stats.Cycles)
	writer.i64(int64(f.stats.Refreshes))
	writer.i64(int64(f.stats.Compactions))
	writer.i64(int64(f.stats.ReclaimedPlots))
	writer.i64(int64(f.stats.ReclaimedHarvests))
	writer.u64(f.stats.Cycle)
	writer.i64(f.stats.TopYield)

	writer.i64(int64(f.last.Plots))
	writer.i64(int64(f.last.Harvests))
	writer.i64(int64(f.last.PendingPlots))
	writer.i64(int64(f.last.PendingHarvests))
	writer.u64(f.last.Cycle)

	plotIDs := make([]string, 0, len(f.plots))
	for plotID := range f.plots {
		plotIDs = append(plotIDs, plotID)
	}
	sort.Strings(plotIDs)
	writer.u32(uint32(len(plotIDs)))
	for _, plotID := range plotIDs {
		plot := f.plots[plotID]
		writer.stringValue(plot.plotID)
		writer.stringValue(plot.crop)
		writer.i64(int64(plot.stage))
		writer.i64(plot.yield)
		writer.u64(plot.cycle)
		writer.u64(plot.sequence)
		writer.u64(plot.idleSince)
	}

	harvestIDs := make([]uint64, 0, len(f.harvests))
	for harvestID := range f.harvests {
		harvestIDs = append(harvestIDs, harvestID)
	}
	sort.Slice(harvestIDs, func(i, j int) bool { return harvestIDs[i] < harvestIDs[j] })
	writer.u32(uint32(len(harvestIDs)))
	for _, harvestID := range harvestIDs {
		record := f.harvests[harvestID]
		writer.u64(record.harvestID)
		writer.stringValue(record.plotID)
		writer.stringValue(record.farmerID)
		writer.stringValue(record.crop)
		writer.i64(record.yield)
		writer.u64(record.cycle)
	}

	writer.u32(uint32(len(f.growthOrder)))
	for _, crop := range f.growthOrder {
		state := f.growth[crop]
		writer.stringValue(crop)
		writer.i64(int64(state.growing))
		writer.i64(int64(state.mature))
	}

	checksum := crc32.ChecksumIEEE(writer.buf)
	writer.u32(checksum)
	return writer.buf, nil
}

// Restore replaces the whole farm with an opaque snapshot. A malformed or
// internally inconsistent snapshot is rejected before current state changes.
func (f *Farm) Restore(data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(data) < len(farmSnapshotMagic)+2+4 || string(data[:len(farmSnapshotMagic)]) != farmSnapshotMagic {
		return ErrBadSnapshot
	}
	payloadEnd := len(data) - 4
	storedChecksum := binary.BigEndian.Uint32(data[payloadEnd:])
	if crc32.ChecksumIEEE(data[:payloadEnd]) != storedChecksum {
		return ErrBadSnapshot
	}

	reader := &farmSnapshotReader{data: data[:payloadEnd], pos: len(farmSnapshotMagic)}
	version := reader.u16()
	if reader.bad || version != farmSnapshotVersion {
		return ErrBadSnapshot
	}

	cfg := FarmConfig{
		MaxPlots:         int(reader.i64()),
		MaxHarvests:      int(reader.i64()),
		MaxBatch:         int(reader.i64()),
		GrowSteps:        int(reader.i64()),
		MaxYield:         reader.i64(),
		MaxTop:           int(reader.i64()),
		HarvestRetention: reader.u64(),
		PlotRetention:    reader.u64(),
	}
	cycle := reader.u64()
	harvestSeq := reader.u64()
	sowSeq := reader.u64()
	flags := reader.u8()
	stats := FarmStats{
		Plots:             int(reader.i64()),
		Empty:             int(reader.i64()),
		Growing:           int(reader.i64()),
		Mature:            int(reader.i64()),
		HarvestRecords:    int(reader.i64()),
		Sowns:             int(reader.i64()),
		Growths:           int(reader.i64()),
		Harvests:          int(reader.i64()),
		Rejections:        int(reader.i64()),
		Removals:          int(reader.i64()),
		Cycles:            reader.u64(),
		Refreshes:         int(reader.i64()),
		Compactions:       int(reader.i64()),
		ReclaimedPlots:    int(reader.i64()),
		ReclaimedHarvests: int(reader.i64()),
		Cycle:             reader.u64(),
		TopYield:          reader.i64(),
	}
	last := CompactionStatus{
		Plots:           int(reader.i64()),
		Harvests:        int(reader.i64()),
		PendingPlots:    int(reader.i64()),
		PendingHarvests: int(reader.i64()),
		Cycle:           reader.u64(),
	}

	plotCount := int(reader.u32())
	if reader.bad || plotCount < 0 {
		return ErrBadSnapshot
	}
	plots := make(map[string]*plotState, plotCount)
	for i := 0; i < plotCount; i++ {
		plotID := reader.stringValue()
		plot := &plotState{
			plotID:    plotID,
			crop:      reader.stringValue(),
			stage:     int(reader.i64()),
			yield:     reader.i64(),
			cycle:     reader.u64(),
			sequence:  reader.u64(),
			idleSince: reader.u64(),
		}
		if plotID == "" || plot.cycle == 0 || plot.idleSince == 0 || plot.stage < 0 || plot.yield < 0 {
			reader.bad = true
		}
		if plot.crop == "" {
			if plot.stage != 0 || plot.yield != 0 {
				reader.bad = true
			}
		} else if plot.stage < 1 || plot.yield <= 0 || plot.sequence > sowSeq {
			reader.bad = true
		}
		if _, duplicate := plots[plotID]; duplicate {
			reader.bad = true
		}
		plots[plotID] = plot
	}

	harvestCount := int(reader.u32())
	if reader.bad || harvestCount < 0 {
		return ErrBadSnapshot
	}
	harvests := make(map[uint64]*harvestState, harvestCount)
	var maxHarvestID uint64
	for i := 0; i < harvestCount; i++ {
		harvestID := reader.u64()
		record := &harvestState{
			harvestID: harvestID,
			plotID:    reader.stringValue(),
			farmerID:  reader.stringValue(),
			crop:      reader.stringValue(),
			yield:     reader.i64(),
			cycle:     reader.u64(),
		}
		if harvestID == 0 || record.plotID == "" || record.farmerID == "" || record.crop == "" ||
			record.yield <= 0 || record.cycle == 0 || record.cycle > cycle {
			reader.bad = true
		}
		if harvestID > maxHarvestID {
			maxHarvestID = harvestID
		}
		if _, duplicate := harvests[harvestID]; duplicate {
			reader.bad = true
		}
		harvests[harvestID] = record
	}

	growthCount := int(reader.u32())
	if reader.bad || growthCount < 0 {
		return ErrBadSnapshot
	}
	encodedGrowth := make([]GrowthEntry, 0, growthCount)
	for i := 0; i < growthCount; i++ {
		entry := GrowthEntry{
			Crop:    reader.stringValue(),
			Growing: int(reader.i64()),
			Mature:  int(reader.i64()),
		}
		if entry.Crop == "" || entry.Growing < 0 || entry.Mature < 0 {
			reader.bad = true
		}
		encodedGrowth = append(encodedGrowth, entry)
	}

	if reader.bad || reader.pos != len(reader.data) {
		return ErrBadSnapshot
	}
	if !validFarmConfig(cfg) || cycle == 0 || harvestSeq < maxHarvestID || stats.Cycles != cycle-1 ||
		flags&^uint8(snapFlagFresh|snapFlagStale) != 0 {
		return ErrBadSnapshot
	}

	crops, farmers, plotHarvests, farmerPlots := rebuildHarvestProjectionsFromRecordsLocked(harvests)
	growth, growthOrder := rebuildGrowthFromPlotsLocked(plots, cfg.GrowSteps)
	growing, mature := growthTotalsLocked(growth)

	if len(encodedGrowth) != len(growthOrder) {
		return ErrBadSnapshot
	}
	for i, crop := range growthOrder {
		state := growth[crop]
		if encodedGrowth[i].Crop != crop || encodedGrowth[i].Growing != state.growing || encodedGrowth[i].Mature != state.mature {
			return ErrBadSnapshot
		}
	}

	stats.Plots = len(plots)
	stats.Empty = len(plots) - growing - mature
	stats.Growing = growing
	stats.Mature = mature
	stats.HarvestRecords = len(harvests)
	stats.Cycle = cycle

	f.cfg = cfg
	f.cycle = cycle
	f.seq = harvestSeq
	f.sowSeq = sowSeq
	f.plots = plots
	f.harvests = harvests
	f.crops = crops
	f.farmers = farmers
	f.growth = growth
	f.growthOrder = growthOrder
	f.plotHarvests = plotHarvests
	f.farmerPlots = farmerPlots
	f.fresh = flags&snapFlagFresh != 0
	f.stale = flags&snapFlagStale != 0
	f.stats = stats
	f.last = last
	return nil
}

type farmSnapshotWriter struct {
	buf []byte
}

func (w *farmSnapshotWriter) bytes(value []byte) {
	w.buf = append(w.buf, value...)
}

func (w *farmSnapshotWriter) u8(value uint8) {
	w.buf = append(w.buf, value)
}

func (w *farmSnapshotWriter) u16(value uint16) {
	var encoded [2]byte
	binary.BigEndian.PutUint16(encoded[:], value)
	w.bytes(encoded[:])
}

func (w *farmSnapshotWriter) u32(value uint32) {
	var encoded [4]byte
	binary.BigEndian.PutUint32(encoded[:], value)
	w.bytes(encoded[:])
}

func (w *farmSnapshotWriter) u64(value uint64) {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], value)
	w.bytes(encoded[:])
}

func (w *farmSnapshotWriter) i64(value int64) {
	w.u64(uint64(value))
}

func (w *farmSnapshotWriter) stringValue(value string) {
	w.u32(uint32(len(value)))
	w.buf = append(w.buf, value...)
}

type farmSnapshotReader struct {
	data []byte
	pos  int
	bad  bool
}

func (r *farmSnapshotReader) u8() uint8 {
	if r.bad || r.pos+1 > len(r.data) {
		r.bad = true
		return 0
	}
	value := r.data[r.pos]
	r.pos++
	return value
}

func (r *farmSnapshotReader) u16() uint16 {
	if r.bad || r.pos+2 > len(r.data) {
		r.bad = true
		return 0
	}
	value := binary.BigEndian.Uint16(r.data[r.pos:])
	r.pos += 2
	return value
}

func (r *farmSnapshotReader) u32() uint32 {
	if r.bad || r.pos+4 > len(r.data) {
		r.bad = true
		return 0
	}
	value := binary.BigEndian.Uint32(r.data[r.pos:])
	r.pos += 4
	return value
}

func (r *farmSnapshotReader) u64() uint64 {
	if r.bad || r.pos+8 > len(r.data) {
		r.bad = true
		return 0
	}
	value := binary.BigEndian.Uint64(r.data[r.pos:])
	r.pos += 8
	return value
}

func (r *farmSnapshotReader) i64() int64 {
	return int64(r.u64())
}

func (r *farmSnapshotReader) stringValue() string {
	length := r.u32()
	if r.bad || uint64(r.pos)+uint64(length) > uint64(len(r.data)) {
		r.bad = true
		return ""
	}
	value := string(r.data[r.pos : r.pos+int(length)])
	r.pos += int(length)
	return value
}
