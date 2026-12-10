package task

import "encoding/binary"

const snapshotMagic = "GSBDG"

const snapshotVersion uint16 = 2

const (
	tierCodeOpen       byte = 1
	tierCodeRestricted byte = 2
	tierCodeRootOnly   byte = 3
	tierCodeDenied     byte = 4
)

const (
	sourceCodeRegistered byte = 1
	sourceCodeFlag       byte = 2
	sourceCodeSuid       byte = 3
)

type snapshotData struct {
	cfg        DumpConfig
	generation uint64
	stats      DumpStats
	cursorPID  string
	procs      []*gateProcess
}

type snapshotWriter struct {
	buf []byte
	pos int
}

func (w *snapshotWriter) u8(value uint8) {
	w.buf[w.pos] = value
	w.pos++
}

func (w *snapshotWriter) u16(value uint16) {
	binary.LittleEndian.PutUint16(w.buf[w.pos:], value)
	w.pos += 2
}

func (w *snapshotWriter) u32(value uint32) {
	binary.LittleEndian.PutUint32(w.buf[w.pos:], value)
	w.pos += 4
}

func (w *snapshotWriter) u64(value uint64) {
	binary.LittleEndian.PutUint64(w.buf[w.pos:], value)
	w.pos += 8
}

func (w *snapshotWriter) i64(value int64) {
	w.u64(uint64(value))
}

func (w *snapshotWriter) text(value string) {
	w.u32(uint32(len(value)))
	copy(w.buf[w.pos:], value)
	w.pos += len(value)
}

type snapshotReader struct {
	data []byte
	pos  int
}

func (r *snapshotReader) take(count int) ([]byte, bool) {
	if count < 0 || r.pos+count > len(r.data) {
		return nil, false
	}
	value := r.data[r.pos : r.pos+count]
	r.pos += count
	return value, true
}

func (r *snapshotReader) u8() (uint8, bool) {
	value, ok := r.take(1)
	if !ok {
		return 0, false
	}
	return value[0], true
}

func (r *snapshotReader) u16() (uint16, bool) {
	value, ok := r.take(2)
	if !ok {
		return 0, false
	}
	return binary.LittleEndian.Uint16(value), true
}

func (r *snapshotReader) u32() (uint32, bool) {
	value, ok := r.take(4)
	if !ok {
		return 0, false
	}
	return binary.LittleEndian.Uint32(value), true
}

func (r *snapshotReader) u64() (uint64, bool) {
	value, ok := r.take(8)
	if !ok {
		return 0, false
	}
	return binary.LittleEndian.Uint64(value), true
}

func (r *snapshotReader) i64() (int64, bool) {
	value, ok := r.u64()
	return int64(value), ok
}

func (r *snapshotReader) text() (string, bool) {
	length, ok := r.u32()
	if !ok || uint64(length) > uint64(len(r.data)-r.pos) {
		return "", false
	}
	value, ok := r.take(int(length))
	if !ok {
		return "", false
	}
	return string(value), true
}

func tierCode(tier string) byte {
	switch tier {
	case DumpTierOpen:
		return tierCodeOpen
	case DumpTierRestricted:
		return tierCodeRestricted
	case DumpTierRootOnly:
		return tierCodeRootOnly
	case DumpTierDenied:
		return tierCodeDenied
	default:
		return 0
	}
}

func tierFromCode(code byte) (string, bool) {
	switch code {
	case tierCodeOpen:
		return DumpTierOpen, true
	case tierCodeRestricted:
		return DumpTierRestricted, true
	case tierCodeRootOnly:
		return DumpTierRootOnly, true
	case tierCodeDenied:
		return DumpTierDenied, true
	default:
		return "", false
	}
}

func sourceCode(source string) byte {
	switch source {
	case DumpSourceRegistered:
		return sourceCodeRegistered
	case DumpSourceFlag:
		return sourceCodeFlag
	case DumpSourceSuid:
		return sourceCodeSuid
	default:
		return 0
	}
}

func sourceFromCode(code byte) (string, bool) {
	switch code {
	case sourceCodeRegistered:
		return DumpSourceRegistered, true
	case sourceCodeFlag:
		return DumpSourceFlag, true
	case sourceCodeSuid:
		return DumpSourceSuid, true
	default:
		return "", false
	}
}

func snapshotLayoutLocked(g *DumpGate) (DumpStats, int, string) {
	stats := g.stats
	stats.Generation = g.generation
	stats.Procs = g.liveCount
	stats.Exited = 0
	stats.Open = 0
	stats.Restricted = 0
	stats.Denied = 0

	cursorPID := ""
	if g.reapCursor != nil {
		cursorPID = g.reapCursor.record.PID
	}

	size := len(snapshotMagic) + 2 + 8 + 16
	size += 13 * 8
	size += 4 + len(cursorPID)
	size += 4

	for node := g.head; node != nil; node = node.next {
		record := node.record
		if record.Exited {
			stats.Exited++
		} else {
			switch record.Tier {
			case DumpTierOpen:
				stats.Open++
			case DumpTierRestricted, DumpTierRootOnly:
				stats.Restricted++
			case DumpTierDenied:
				stats.Denied++
			}
		}

		size += 39 + len(record.PID) + len(record.UID)
		for _, change := range node.trace {
			size += 26 + len(change.OldUID) + len(change.NewUID)
		}
	}
	return stats, size, cursorPID
}

func encodeSnapshotLocked(g *DumpGate) []byte {
	stats, size, cursorPID := snapshotLayoutLocked(g)
	writer := snapshotWriter{buf: make([]byte, size)}

	copy(writer.buf, snapshotMagic)
	writer.pos = len(snapshotMagic)
	writer.u16(snapshotVersion)
	writer.u64(g.generation)
	writer.i64(int64(g.cfg.MaxProcs))
	writer.i64(int64(g.cfg.SuidDumpable))

	writer.u64(stats.Generation)
	writer.i64(int64(stats.Procs))
	writer.i64(int64(stats.Exited))
	writer.i64(int64(stats.Open))
	writer.i64(int64(stats.Restricted))
	writer.i64(int64(stats.Denied))
	writer.i64(stats.Registered)
	writer.i64(stats.Execs)
	writer.i64(stats.Checks)
	writer.i64(stats.Requests)
	writer.i64(stats.DeniedTotal)
	writer.i64(stats.Rejected)
	writer.i64(stats.Reaps)

	writer.text(cursorPID)
	writer.u32(uint32(len(g.procs)))

	for node := g.head; node != nil; node = node.next {
		record := node.record
		writer.text(record.PID)
		writer.text(record.UID)
		writer.u8(tierCode(record.Tier))
		writer.u8(sourceCode(record.Source))
		writer.u64(record.Epoch)
		if record.Exited {
			writer.u8(1)
		} else {
			writer.u8(0)
		}
		writer.i64(record.Checks)
		writer.i64(record.Requests)

		writer.u32(uint32(len(node.trace)))
		for _, change := range node.trace {
			writer.text(change.OldUID)
			writer.text(change.NewUID)
			writer.u64(change.OldEpoch)
			writer.u64(change.NewEpoch)
			writer.u8(tierCode(change.Tier))
			writer.u8(sourceCode(change.Source))
		}
	}
	return writer.buf[:writer.pos]
}

func decodeSnapshot(data []byte) (*snapshotData, error) {
	reader := snapshotReader{data: data}
	magic, ok := reader.take(len(snapshotMagic))
	if !ok || string(magic) != snapshotMagic {
		return nil, ErrBadSnapshot
	}
	version, ok := reader.u16()
	if !ok || version != snapshotVersion {
		return nil, ErrBadSnapshot
	}

	generation, ok := reader.u64()
	if !ok || generation == 0 {
		return nil, ErrBadSnapshot
	}
	maxProcs, ok := reader.i64()
	if !ok || maxProcs <= 0 || maxProcs > int64(^uint(0)>>1) {
		return nil, ErrBadSnapshot
	}
	suidDumpable, ok := reader.i64()
	if !ok || suidDumpable < 0 || suidDumpable > 2 {
		return nil, ErrBadSnapshot
	}
	cfg := DumpConfig{MaxProcs: int(maxProcs), SuidDumpable: int(suidDumpable)}

	stats := DumpStats{Generation: generation}
	readInt := func(target *int) bool {
		value, ok := reader.i64()
		if !ok || value < 0 || value > int64(^uint(0)>>1) {
			return false
		}
		*target = int(value)
		return true
	}
	readInt64 := func(target *int64) bool {
		value, ok := reader.i64()
		if !ok || value < 0 {
			return false
		}
		*target = value
		return true
	}

	statsGeneration, ok := reader.u64()
	if !ok || statsGeneration != generation {
		return nil, ErrBadSnapshot
	}
	if !readInt(&stats.Procs) || !readInt(&stats.Exited) || !readInt(&stats.Open) ||
		!readInt(&stats.Restricted) || !readInt(&stats.Denied) ||
		!readInt64(&stats.Registered) || !readInt64(&stats.Execs) ||
		!readInt64(&stats.Checks) || !readInt64(&stats.Requests) ||
		!readInt64(&stats.DeniedTotal) || !readInt64(&stats.Rejected) ||
		!readInt64(&stats.Reaps) {
		return nil, ErrBadSnapshot
	}

	cursorPID, ok := reader.text()
	if !ok {
		return nil, ErrBadSnapshot
	}
	processCount32, ok := reader.u32()
	if !ok || processCount32 > uint32(len(data)) {
		return nil, ErrBadSnapshot
	}
	processCount := int(processCount32)
	processes := make([]*gateProcess, 0, processCount)
	seen := make(map[string]struct{}, processCount)

	for index := 0; index < processCount; index++ {
		pid, ok := reader.text()
		if !ok || pid == "" {
			return nil, ErrBadSnapshot
		}
		uid, ok := reader.text()
		if !ok || uid == "" {
			return nil, ErrBadSnapshot
		}
		tierCodeValue, ok := reader.u8()
		if !ok {
			return nil, ErrBadSnapshot
		}
		tier, ok := tierFromCode(tierCodeValue)
		if !ok {
			return nil, ErrBadSnapshot
		}
		sourceCodeValue, ok := reader.u8()
		if !ok {
			return nil, ErrBadSnapshot
		}
		source, ok := sourceFromCode(sourceCodeValue)
		if !ok {
			return nil, ErrBadSnapshot
		}
		epoch, ok := reader.u64()
		if !ok || epoch == 0 {
			return nil, ErrBadSnapshot
		}
		exitedFlag, ok := reader.u8()
		if !ok || exitedFlag > 1 {
			return nil, ErrBadSnapshot
		}
		checks, ok := reader.i64()
		if !ok || checks < 0 {
			return nil, ErrBadSnapshot
		}
		requests, ok := reader.i64()
		if !ok || requests < 0 {
			return nil, ErrBadSnapshot
		}

		traceCount32, ok := reader.u32()
		if !ok || uint64(traceCount32) > uint64(len(data)-reader.pos) {
			return nil, ErrBadSnapshot
		}
		traceCount := int(traceCount32)
		trace := make([]CredChange, 0, traceCount)
		for traceIndex := 0; traceIndex < traceCount; traceIndex++ {
			oldUID, ok := reader.text()
			if !ok || oldUID == "" {
				return nil, ErrBadSnapshot
			}
			newUID, ok := reader.text()
			if !ok || newUID == "" {
				return nil, ErrBadSnapshot
			}
			oldEpoch, ok := reader.u64()
			if !ok || oldEpoch == 0 {
				return nil, ErrBadSnapshot
			}
			newEpoch, ok := reader.u64()
			if !ok || newEpoch <= oldEpoch {
				return nil, ErrBadSnapshot
			}
			changeTierCode, ok := reader.u8()
			if !ok {
				return nil, ErrBadSnapshot
			}
			changeTier, ok := tierFromCode(changeTierCode)
			if !ok {
				return nil, ErrBadSnapshot
			}
			changeSourceCode, ok := reader.u8()
			if !ok || changeSourceCode != sourceCodeSuid {
				return nil, ErrBadSnapshot
			}
			trace = append(trace, CredChange{
				PID:      pid,
				OldUID:   oldUID,
				NewUID:   newUID,
				OldEpoch: oldEpoch,
				NewEpoch: newEpoch,
				Tier:     changeTier,
				Source:   DumpSourceSuid,
			})
		}

		if _, duplicate := seen[pid]; duplicate {
			return nil, ErrBadSnapshot
		}
		seen[pid] = struct{}{}
		processes = append(processes, &gateProcess{
			record: ProcRecord{
				PID:      pid,
				UID:      uid,
				Tier:     tier,
				Source:   source,
				Epoch:    epoch,
				Exited:   exitedFlag == 1,
				Checks:   checks,
				Requests: requests,
			},
			trace: trace,
		})
	}

	if reader.pos != len(data) {
		return nil, ErrBadSnapshot
	}

	var decodedLive, decodedExited, decodedOpen, decodedRestricted, decodedDenied int
	for _, node := range processes {
		if node.record.Requests > node.record.Checks {
			return nil, ErrBadSnapshot
		}
		if node.record.Exited {
			decodedExited++
			continue
		}
		decodedLive++
		switch node.record.Tier {
		case DumpTierOpen:
			decodedOpen++
		case DumpTierRestricted, DumpTierRootOnly:
			decodedRestricted++
		case DumpTierDenied:
			decodedDenied++
		}
	}
	if stats.Procs != decodedLive || stats.Exited != decodedExited ||
		stats.Open != decodedOpen || stats.Restricted != decodedRestricted ||
		stats.Denied != decodedDenied {
		return nil, ErrBadSnapshot
	}
	if stats.Procs > cfg.MaxProcs {
		return nil, ErrBadSnapshot
	}
	if cursorPID != "" {
		if _, ok := seen[cursorPID]; !ok {
			return nil, ErrBadSnapshot
		}
	}
	return &snapshotData{
		cfg:        cfg,
		generation: generation,
		stats:      stats,
		cursorPID:  cursorPID,
		procs:      processes,
	}, nil
}

func (g *DumpGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return encodeSnapshotLocked(g), nil
}

func (g *DumpGate) Restore(data []byte) error {
	snapshot, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg = snapshot.cfg
	g.generation = snapshot.generation
	g.stats = snapshot.stats
	g.stats.Generation = g.generation
	g.procs = make(map[string]*gateProcess, len(snapshot.procs))
	g.head = nil
	g.tail = nil
	g.reapCursor = nil
	g.liveCount = 0

	for _, node := range snapshot.procs {
		node.prev = nil
		node.next = nil
		if !node.record.Exited {
			g.liveCount++
		}
		appendLinkedLocked(g, node)
		g.procs[node.record.PID] = node
	}
	if snapshot.cursorPID != "" {
		g.reapCursor = g.procs[snapshot.cursorPID]
	}
	if g.reapCursor == nil {
		g.reapCursor = g.head
	}
	return nil
}
