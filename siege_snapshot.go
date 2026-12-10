package task

import (
	"bytes"
	"container/heap"
	"encoding/binary"
	"hash/crc32"
	"sort"
)

const (
	snapshotMagic   = "SGSIEGE1"
	snapshotVersion = uint16(1)
	snapshotHeader  = 14
)

type snapshotEncoder struct {
	buf bytes.Buffer
	err error
}

func (e *snapshotEncoder) putUint64(value uint64) {
	var encoded [8]byte
	binary.LittleEndian.PutUint64(encoded[:], value)
	_, _ = e.buf.Write(encoded[:])
}

func (e *snapshotEncoder) putInt(value int) {
	e.putUint64(uint64(int64(value)))
}

func (e *snapshotEncoder) putString(value string) {
	if uint64(len(value)) > uint64(^uint32(0)) {
		e.err = ErrBadSnapshot
		return
	}
	var length [4]byte
	binary.LittleEndian.PutUint32(length[:], uint32(len(value)))
	_, _ = e.buf.Write(length[:])
	_, _ = e.buf.WriteString(value)
}

type snapshotReader struct {
	data []byte
	pos  int
}

func (r *snapshotReader) read(count int) ([]byte, bool) {
	if count < 0 || r.pos > len(r.data) || count > len(r.data)-r.pos {
		return nil, false
	}
	value := r.data[r.pos : r.pos+count]
	r.pos += count
	return value, true
}

func (r *snapshotReader) uint64Value() (uint64, bool) {
	raw, ok := r.read(8)
	if !ok {
		return 0, false
	}
	return binary.LittleEndian.Uint64(raw), true
}

func (r *snapshotReader) intValue() (int, bool) {
	value, ok := r.uint64Value()
	if !ok {
		return 0, false
	}
	return int(int64(value)), true
}

func (r *snapshotReader) stringValue() (string, bool) {
	lengthRaw, ok := r.read(4)
	if !ok {
		return "", false
	}
	length := int(binary.LittleEndian.Uint32(lengthRaw))
	if length < 0 || length > len(r.data)-r.pos {
		return "", false
	}
	value := string(r.data[r.pos : r.pos+length])
	r.pos += length
	return value, true
}

// Snapshot exports the workshop as opaque, checksummed bytes.
func (w *SiegeWorkshop) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	encoded := snapshotEncoder{}
	encoded.putInt(w.cfg.MaxEngines)
	encoded.putInt(w.cfg.MaxCrew)
	encoded.putInt(w.cfg.EvictBudget)
	encoded.putUint64(w.generation)
	encoded.putUint64(w.revision)
	encoded.putUint64(w.sequence)

	stats := w.stats
	encoded.putInt(stats.Engines)
	encoded.putInt(stats.Crew)
	encoded.putInt(stats.Destroyed)
	encoded.putUint64(uint64(stats.Assigned))
	encoded.putUint64(uint64(stats.Released))
	encoded.putUint64(uint64(stats.Loads))
	encoded.putUint64(uint64(stats.Unloads))
	encoded.putUint64(uint64(stats.Shots))
	encoded.putUint64(uint64(stats.LoadConsumed))
	encoded.putUint64(uint64(stats.Damaged))
	encoded.putUint64(uint64(stats.Repaired))
	encoded.putUint64(uint64(stats.Removed))
	encoded.putUint64(uint64(stats.Evicted))
	encoded.putUint64(uint64(stats.Evicts))
	encoded.putUint64(uint64(stats.Rejected))
	encoded.putUint64(stats.Generation)
	encoded.putUint64(stats.Revision)

	engineIDs := make([]string, 0, len(w.engines))
	for engineID := range w.engines {
		engineIDs = append(engineIDs, engineID)
	}
	sort.Slice(engineIDs, func(i, j int) bool {
		return w.engines[engineIDs[i]].sequence < w.engines[engineIDs[j]].sequence
	})
	encoded.putUint64(uint64(len(engineIDs)))

	for _, engineID := range engineIDs {
		record := w.engines[engineID]
		engine := record.engine
		encoded.putString(engine.EngineID)
		encoded.putInt(engine.CrewRequired)
		encoded.putInt(engine.LoadCapacity)
		encoded.putInt(engine.Load)
		encoded.putInt(engine.Integrity)
		encoded.putInt(engine.CrewCount)
		encoded.putString(engine.State)
		encoded.putUint64(engine.Generation)
		encoded.putUint64(engine.Revision)
		encoded.putUint64(record.sequence)
		encoded.putInt(record.slotHighWater)
		encoded.putUint64(uint64(len(record.crew)))
		for _, member := range record.crew {
			encoded.putString(member.EngineID)
			encoded.putString(member.PlayerID)
			encoded.putInt(member.Slot)
		}
	}
	if encoded.err != nil {
		return nil, encoded.err
	}

	body := encoded.buf.Bytes()
	checksum := crc32.ChecksumIEEE(body)
	payload := make([]byte, 0, snapshotHeader+len(body))
	payload = append(payload, []byte(snapshotMagic)...)
	var prefix [6]byte
	binary.LittleEndian.PutUint16(prefix[0:2], snapshotVersion)
	binary.LittleEndian.PutUint32(prefix[2:6], checksum)
	payload = append(payload, prefix[:]...)
	payload = append(payload, body...)
	return payload, nil
}

func decodeSnapshot(body []byte) (*SiegeWorkshop, error) {
	reader := snapshotReader{data: body}

	maxEngines, ok := reader.intValue()
	if !ok {
		return nil, ErrBadSnapshot
	}
	maxCrew, ok := reader.intValue()
	if !ok {
		return nil, ErrBadSnapshot
	}
	evictBudget, ok := reader.intValue()
	if !ok {
		return nil, ErrBadSnapshot
	}
	cfg := SiegeConfig{MaxEngines: maxEngines, MaxCrew: maxCrew, EvictBudget: evictBudget}
	if !validConfig(cfg) {
		return nil, ErrBadSnapshot
	}

	generation, ok := reader.uint64Value()
	if !ok {
		return nil, ErrBadSnapshot
	}
	revision, ok := reader.uint64Value()
	if !ok {
		return nil, ErrBadSnapshot
	}
	sequence, ok := reader.uint64Value()
	if !ok {
		return nil, ErrBadSnapshot
	}

	stats := SiegeStats{Generation: generation, Revision: revision}
	stats.Engines, ok = reader.intValue()
	if !ok {
		return nil, ErrBadSnapshot
	}
	stats.Crew, ok = reader.intValue()
	if !ok {
		return nil, ErrBadSnapshot
	}
	stats.Destroyed, ok = reader.intValue()
	if !ok {
		return nil, ErrBadSnapshot
	}
	counters := []*int64{
		&stats.Assigned, &stats.Released, &stats.Loads, &stats.Unloads,
		&stats.Shots, &stats.LoadConsumed, &stats.Damaged, &stats.Repaired,
		&stats.Removed, &stats.Evicted, &stats.Evicts, &stats.Rejected,
	}
	for _, counter := range counters {
		value, ok := reader.uint64Value()
		if !ok {
			return nil, ErrBadSnapshot
		}
		*counter = int64(value)
	}
	stats.Generation, ok = reader.uint64Value()
	if !ok {
		return nil, ErrBadSnapshot
	}
	stats.Revision, ok = reader.uint64Value()
	if !ok {
		return nil, ErrBadSnapshot
	}

	engineCountValue, ok := reader.uint64Value()
	if !ok || engineCountValue > uint64(len(body)) {
		return nil, ErrBadSnapshot
	}
	engineCount := int(engineCountValue)

	restored := &SiegeWorkshop{
		cfg:        cfg,
		generation: generation,
		revision:   revision,
		sequence:   sequence,
		engines:    make(map[string]*engineRecord, engineCount),
		players:    make(map[string]crewLocation),
		eviction:   make(evictionHeap, 0),
		stats:      stats,
	}
	sequences := make(map[uint64]struct{}, engineCount)
	totalCrew := 0
	destroyedCount := 0

	for engineIndex := 0; engineIndex < engineCount; engineIndex++ {
		engineID, ok := reader.stringValue()
		if !ok || engineID == "" {
			return nil, ErrBadSnapshot
		}
		required, ok := reader.intValue()
		if !ok {
			return nil, ErrBadSnapshot
		}
		capacity, ok := reader.intValue()
		if !ok {
			return nil, ErrBadSnapshot
		}
		load, ok := reader.intValue()
		if !ok {
			return nil, ErrBadSnapshot
		}
		integrity, ok := reader.intValue()
		if !ok {
			return nil, ErrBadSnapshot
		}
		crewCount, ok := reader.intValue()
		if !ok {
			return nil, ErrBadSnapshot
		}
		state, ok := reader.stringValue()
		if !ok || (state != EngineIdle && state != EngineDestroyed) {
			return nil, ErrBadSnapshot
		}
		engineGeneration, ok := reader.uint64Value()
		if !ok {
			return nil, ErrBadSnapshot
		}
		engineRevision, ok := reader.uint64Value()
		if !ok {
			return nil, ErrBadSnapshot
		}
		engineSequence, ok := reader.uint64Value()
		if !ok {
			return nil, ErrBadSnapshot
		}
		slotHighWater, ok := reader.intValue()
		if !ok || slotHighWater < 0 {
			return nil, ErrBadSnapshot
		}
		memberCountValue, ok := reader.uint64Value()
		if !ok || memberCountValue > uint64(len(body)) {
			return nil, ErrBadSnapshot
		}
		memberCount := int(memberCountValue)

		if required <= 0 || capacity <= 0 || load < 0 || load > capacity ||
			integrity < 0 || integrity > EngineMaxIntegrity || crewCount < 0 ||
			memberCount < 0 || memberCount != crewCount || engineSequence == 0 {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := restored.engines[engineID]; duplicate {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := sequences[engineSequence]; duplicate {
			return nil, ErrBadSnapshot
		}
		sequences[engineSequence] = struct{}{}
		if engineSequence > sequence {
			return nil, ErrBadSnapshot
		}

		record := &engineRecord{
			engine: Engine{
				EngineID:     engineID,
				CrewRequired: required,
				LoadCapacity: capacity,
				Load:         load,
				Integrity:    integrity,
				CrewCount:    crewCount,
				State:        state,
				Generation:   engineGeneration,
				Revision:     engineRevision,
			},
			sequence:      engineSequence,
			slotHighWater: slotHighWater,
			heapIndex:     -1,
		}
		restored.engines[engineID] = record

		previousSlot := 0
		for memberIndex := 0; memberIndex < memberCount; memberIndex++ {
			memberEngineID, ok := reader.stringValue()
			if !ok || memberEngineID != engineID {
				return nil, ErrBadSnapshot
			}
			playerID, ok := reader.stringValue()
			if !ok || playerID == "" {
				return nil, ErrBadSnapshot
			}
			slot, ok := reader.intValue()
			if !ok || slot <= previousSlot {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := restored.players[playerID]; duplicate {
				return nil, ErrBadSnapshot
			}
			member := CrewMember{EngineID: engineID, PlayerID: playerID, Slot: slot}
			record.crew = append(record.crew, member)
			restored.players[playerID] = crewLocation{engineID: engineID, slot: slot}
			previousSlot = slot
			totalCrew++
		}

		if state == EngineDestroyed {
			destroyedCount++
			if integrity != 0 || load != 0 || len(record.crew) != 0 {
				return nil, ErrBadSnapshot
			}
		} else if integrity == 0 {
			return nil, ErrBadSnapshot
		}
		if slotHighWater < previousSlot {
			return nil, ErrBadSnapshot
		}
	}

	if reader.pos != len(body) {
		return nil, ErrBadSnapshot
	}
	if stats.Engines != len(restored.engines) || stats.Crew != totalCrew || stats.Destroyed != destroyedCount {
		return nil, ErrBadSnapshot
	}
	if stats.Generation != generation || stats.Revision != revision {
		return nil, ErrBadSnapshot
	}

	for _, record := range restored.engines {
		if record.engine.State == EngineDestroyed {
			restored.eviction = append(restored.eviction, record)
		}
	}
	sort.Slice(restored.eviction, func(i, j int) bool {
		return restored.eviction[i].sequence < restored.eviction[j].sequence
	})
	heap.Init(&restored.eviction)
	for index, record := range restored.eviction {
		record.heapIndex = index
	}
	return restored, nil
}

// Restore replaces the whole workshop state with one snapshot atomically.
func (w *SiegeWorkshop) Restore(data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if len(data) < snapshotHeader || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return ErrBadSnapshot
	}
	if binary.LittleEndian.Uint16(data[8:10]) != snapshotVersion {
		return ErrBadSnapshot
	}
	expectedChecksum := binary.LittleEndian.Uint32(data[10:14])
	body := data[snapshotHeader:]
	if crc32.ChecksumIEEE(body) != expectedChecksum {
		return ErrBadSnapshot
	}

	restored, err := decodeSnapshot(body)
	if err != nil {
		return err
	}

	w.cfg = restored.cfg
	w.generation = restored.generation
	w.revision = restored.revision
	w.sequence = restored.sequence
	w.engines = restored.engines
	w.players = restored.players
	w.eviction = restored.eviction
	w.stats = restored.stats
	return nil
}
