package task

import (
	"encoding/binary"
	"hash/crc32"
	"sort"
)

const snapshotMagic = "GSB-WAF-BOT-SCORE-LEDGER-V1"

const maxSnapshotInt = int(^uint(0) >> 1)

type snapshotWriter struct {
	data []byte
}

func (w *snapshotWriter) raw(value []byte) {
	w.data = append(w.data, value...)
}

func (w *snapshotWriter) uvarint(value uint64) {
	w.data = binary.AppendUvarint(w.data, value)
}

func (w *snapshotWriter) uint32(value uint32) {
	var buffer [4]byte
	binary.LittleEndian.PutUint32(buffer[:], value)
	w.data = append(w.data, buffer[:]...)
}

func (w *snapshotWriter) intValue(value int) {
	w.uvarint(uint64(value))
}

func (w *snapshotWriter) boolean(value bool) {
	if value {
		w.data = append(w.data, 1)
	} else {
		w.data = append(w.data, 0)
	}
}

func (w *snapshotWriter) text(value string) {
	w.uvarint(uint64(len(value)))
	w.data = append(w.data, value...)
}

type snapshotReader struct {
	data   []byte
	offset int
}

func (r *snapshotReader) uvarint() (uint64, error) {
	value, size := binary.Uvarint(r.data[r.offset:])
	if size <= 0 {
		return 0, ErrCorruptSnapshot
	}
	r.offset += size
	return value, nil
}

func (r *snapshotReader) intValue() (int, error) {
	value, err := r.uvarint()
	if err != nil {
		return 0, err
	}
	if value > uint64(maxSnapshotInt) {
		return 0, ErrCorruptSnapshot
	}
	return int(value), nil
}

func (r *snapshotReader) uint32Value() (uint32, error) {
	if r.offset+4 > len(r.data) {
		return 0, ErrCorruptSnapshot
	}
	value := binary.LittleEndian.Uint32(r.data[r.offset:])
	r.offset += 4
	return value, nil
}

func (r *snapshotReader) booleanValue() (bool, error) {
	if r.offset >= len(r.data) {
		return false, ErrCorruptSnapshot
	}
	value := r.data[r.offset]
	r.offset++
	if value > 1 {
		return false, ErrCorruptSnapshot
	}
	return value == 1, nil
}

func (r *snapshotReader) textValue() (string, error) {
	length, err := r.intValue()
	if err != nil {
		return "", err
	}
	if length < 0 || r.offset+length > len(r.data) {
		return "", ErrCorruptSnapshot
	}
	value := string(r.data[r.offset : r.offset+length])
	r.offset += length
	return value, nil
}

type snapshotData struct {
	cfg          Config
	generation   uint64
	seq          uint64
	blockSeq     uint64
	blocked      int
	stats        Stats
	marked       bool
	mark         Watermark
	records      []*scoreRecord
	clients      []*clientState
	blockedOrder []string
}

type clientReconcile struct {
	scores   int
	bytes    int
	maxScore int
	newest   *scoreRecord
}

// Snapshot exports an opaque copy of the whole instance.
func (l *BotScoreLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.stats.Generation = l.generation
	writer := &snapshotWriter{}
	writer.raw([]byte(snapshotMagic))
	writer.uvarint(1)

	writer.intValue(l.cfg.MaxClients)
	writer.intValue(l.cfg.MaxSignals)
	writer.intValue(l.cfg.MaxNoteBytes)
	writer.intValue(l.cfg.BatchLimit)
	writer.intValue(l.cfg.RetainBlocked)
	writer.intValue(l.cfg.ByteBudget)

	writer.uvarint(l.generation)
	writer.uvarint(l.seq)
	writer.uvarint(l.blockSeq)
	writer.intValue(l.blocked)

	writeStats(writer, l.stats)

	writer.boolean(l.marked)
	if l.marked {
		writer.uvarint(l.mark.Generation)
		writer.intValue(l.mark.Clients)
		writer.intValue(l.mark.Scores)
		writer.intValue(l.mark.Bytes)
	}

	records := make([]*scoreRecord, 0, len(l.scores))
	for _, record := range l.scores {
		records = append(records, record)
	}
	sortRecordsBySeq(records)
	writer.intValue(len(records))
	for _, record := range records {
		writer.text(record.id)
		writer.text(record.client)
		writer.text(record.signal)
		writer.text(record.verdict)
		writer.intValue(record.score)
		writer.intValue(record.hits)
		writer.intValue(record.bytes)
		writer.uvarint(record.seq)
	}

	clients := make([]*clientState, 0, len(l.clients))
	for _, client := range l.clients {
		clients = append(clients, client)
	}
	sortClientsByName(clients)
	writer.intValue(len(clients))
	for _, client := range clients {
		writer.text(client.client)
		writer.text(client.status)
		writer.text(client.reason)
		writer.intValue(client.scores)
		writer.intValue(client.events)
		writer.intValue(client.maxScore)
		writer.text(client.lastVerdict)
		writer.intValue(client.bytes)
		writer.uvarint(client.blockSeq)
	}

	blockedOrder := make([]string, 0, l.blocked)
	for current := l.blockHead; current != nil; current = current.blockNext {
		blockedOrder = append(blockedOrder, current.client)
	}
	writer.intValue(len(blockedOrder))
	for _, clientName := range blockedOrder {
		writer.text(clientName)
	}

	checksum := crc32.ChecksumIEEE(writer.data)
	writer.uint32(checksum)
	return writer.data, nil
}

// Restore replaces the instance state with a snapshot.
func (l *BotScoreLedger) Restore(data []byte) error {
	snapshot, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	sortRecordsBySeq(snapshot.records)

	scores := make(map[scoreKey]*scoreRecord, len(snapshot.records))
	groups := make(map[string]*signalGroup, len(snapshot.records))
	verdicts := make(map[string]int)

	clients := make(map[string]*clientState, len(snapshot.clients))
	for _, current := range snapshot.clients {
		if _, exists := clients[current.client]; exists {
			return ErrCorruptSnapshot
		}
		clients[current.client] = current
	}

	reconciled := make(map[string]*clientReconcile, len(clients))
	totalBytes := 0
	var maxRecordSeq uint64
	for _, record := range snapshot.records {
		current, exists := clients[record.client]
		if !exists {
			return ErrCorruptSnapshot
		}
		key := scoreKey{client: record.client, signal: record.signal}
		if _, exists := scores[key]; exists {
			return ErrCorruptSnapshot
		}
		scores[key] = record
		verdicts[record.verdict]++
		appendClientScoreTailLocked(current, record)

		group := groups[record.signal]
		if group == nil {
			group = &signalGroup{signal: record.signal}
			groups[record.signal] = group
		}
		appendSignalScoreTailLocked(group, record)

		totalBytes += record.bytes
		if record.seq > maxRecordSeq {
			maxRecordSeq = record.seq
		}
		summary := reconciled[record.client]
		if summary == nil {
			summary = &clientReconcile{maxScore: -1}
			reconciled[record.client] = summary
		}
		summary.scores++
		summary.bytes += record.bytes
		if record.score > summary.maxScore {
			summary.maxScore = record.score
		}
		if summary.newest == nil || record.seq > summary.newest.seq {
			summary.newest = record
		}
	}

	for clientName, current := range clients {
		summary := reconciled[clientName]
		if summary == nil || summary.newest == nil {
			return ErrCorruptSnapshot
		}
		if summary.scores != current.scores ||
			summary.bytes != current.bytes ||
			summary.maxScore != current.maxScore ||
			summary.newest.verdict != current.lastVerdict {
			return ErrCorruptSnapshot
		}
	}
	if len(reconciled) != len(clients) {
		return ErrCorruptSnapshot
	}
	if snapshot.seq < maxRecordSeq {
		return ErrCorruptSnapshot
	}

	var blockHead *clientState
	var blockTail *clientState
	var previousBlockSeq uint64
	for _, clientName := range snapshot.blockedOrder {
		current := clients[clientName]
		if current == nil || current.status != StatusBlocked {
			return ErrCorruptSnapshot
		}
		if current.blockSeq <= previousBlockSeq {
			return ErrCorruptSnapshot
		}
		previousBlockSeq = current.blockSeq
		current.blockPrev = blockTail
		current.blockNext = nil
		if blockTail != nil {
			blockTail.blockNext = current
		} else {
			blockHead = current
		}
		blockTail = current
	}

	blockedCount := 0
	for _, current := range clients {
		if current.status == StatusBlocked {
			blockedCount++
		}
	}
	if blockedCount != len(snapshot.blockedOrder) || snapshot.blocked != blockedCount {
		return ErrCorruptSnapshot
	}
	if blockedCount > 0 && blockTail.blockSeq > snapshot.blockSeq {
		return ErrCorruptSnapshot
	}

	stats := snapshot.stats
	if stats.Clients != len(clients) ||
		stats.Scores != len(scores) ||
		stats.Bytes != totalBytes ||
		stats.Generation != snapshot.generation {
		return ErrCorruptSnapshot
	}
	if snapshot.marked && snapshot.mark.Generation != snapshot.generation {
		return ErrCorruptSnapshot
	}

	l.cfg = snapshot.cfg
	l.generation = snapshot.generation
	l.seq = snapshot.seq
	l.blockSeq = snapshot.blockSeq
	l.blocked = blockedCount
	l.scores = scores
	l.clients = clients
	l.signals = groups
	l.verdicts = verdicts
	l.blockHead = blockHead
	l.blockTail = blockTail
	l.mark = snapshot.mark
	l.marked = snapshot.marked
	l.stats = stats
	l.stats.Generation = snapshot.generation
	l.stats.Restored++
	return nil
}

func writeStats(writer *snapshotWriter, stats Stats) {
	writer.intValue(stats.Clients)
	writer.intValue(stats.Scores)
	writer.intValue(stats.Events)
	writer.intValue(stats.Created)
	writer.intValue(stats.Duplicates)
	writer.intValue(stats.Blocked)
	writer.intValue(stats.Unblocked)
	writer.intValue(stats.Purged)
	writer.intValue(stats.Dropped)
	writer.intValue(stats.Restored)
	writer.intValue(stats.Batches)
	writer.intValue(stats.Bytes)
	writer.uvarint(stats.Generation)
}

func readStats(reader *snapshotReader) (Stats, error) {
	var stats Stats
	var err error
	if stats.Clients, err = reader.intValue(); err != nil {
		return Stats{}, err
	}
	if stats.Scores, err = reader.intValue(); err != nil {
		return Stats{}, err
	}
	if stats.Events, err = reader.intValue(); err != nil {
		return Stats{}, err
	}
	if stats.Created, err = reader.intValue(); err != nil {
		return Stats{}, err
	}
	if stats.Duplicates, err = reader.intValue(); err != nil {
		return Stats{}, err
	}
	if stats.Blocked, err = reader.intValue(); err != nil {
		return Stats{}, err
	}
	if stats.Unblocked, err = reader.intValue(); err != nil {
		return Stats{}, err
	}
	if stats.Purged, err = reader.intValue(); err != nil {
		return Stats{}, err
	}
	if stats.Dropped, err = reader.intValue(); err != nil {
		return Stats{}, err
	}
	if stats.Restored, err = reader.intValue(); err != nil {
		return Stats{}, err
	}
	if stats.Batches, err = reader.intValue(); err != nil {
		return Stats{}, err
	}
	if stats.Bytes, err = reader.intValue(); err != nil {
		return Stats{}, err
	}
	if stats.Generation, err = reader.uvarint(); err != nil {
		return Stats{}, err
	}
	return stats, nil
}

func decodeSnapshot(data []byte) (*snapshotData, error) {
	if len(data) < len(snapshotMagic)+4 {
		return nil, ErrCorruptSnapshot
	}
	if string(data[:len(snapshotMagic)]) != snapshotMagic {
		return nil, ErrCorruptSnapshot
	}

	payloadEnd := len(data) - 4
	expectedChecksum := binary.LittleEndian.Uint32(data[payloadEnd:])
	if crc32.ChecksumIEEE(data[:payloadEnd]) != expectedChecksum {
		return nil, ErrCorruptSnapshot
	}

	reader := &snapshotReader{data: data, offset: len(snapshotMagic)}
	version, err := reader.uvarint()
	if err != nil || version != 1 {
		return nil, ErrCorruptSnapshot
	}

	snapshot := &snapshotData{}
	if snapshot.cfg.MaxClients, err = reader.intValue(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if snapshot.cfg.MaxSignals, err = reader.intValue(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if snapshot.cfg.MaxNoteBytes, err = reader.intValue(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if snapshot.cfg.BatchLimit, err = reader.intValue(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if snapshot.cfg.RetainBlocked, err = reader.intValue(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if snapshot.cfg.ByteBudget, err = reader.intValue(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if !validConfig(snapshot.cfg) {
		return nil, ErrCorruptSnapshot
	}

	if snapshot.generation, err = reader.uvarint(); err != nil || snapshot.generation == 0 {
		return nil, ErrCorruptSnapshot
	}
	if snapshot.seq, err = reader.uvarint(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if snapshot.blockSeq, err = reader.uvarint(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if snapshot.blocked, err = reader.intValue(); err != nil || snapshot.blocked < 0 {
		return nil, ErrCorruptSnapshot
	}

	snapshot.stats, err = readStats(reader)
	if err != nil {
		return nil, ErrCorruptSnapshot
	}

	if snapshot.marked, err = reader.booleanValue(); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if snapshot.marked {
		if snapshot.mark.Generation, err = reader.uvarint(); err != nil {
			return nil, ErrCorruptSnapshot
		}
		if snapshot.mark.Clients, err = reader.intValue(); err != nil {
			return nil, ErrCorruptSnapshot
		}
		if snapshot.mark.Scores, err = reader.intValue(); err != nil {
			return nil, ErrCorruptSnapshot
		}
		if snapshot.mark.Bytes, err = reader.intValue(); err != nil {
			return nil, ErrCorruptSnapshot
		}
	}

	recordCount, err := reader.intValue()
	if err != nil || recordCount < 0 {
		return nil, ErrCorruptSnapshot
	}
	snapshot.records = make([]*scoreRecord, recordCount)
	recordKeys := make(map[scoreKey]struct{}, recordCount)
	recordIDs := make(map[string]struct{}, recordCount)
	for index := 0; index < recordCount; index++ {
		record := &scoreRecord{}
		if record.id, err = reader.textValue(); err != nil || record.id == "" {
			return nil, ErrCorruptSnapshot
		}
		if record.client, err = reader.textValue(); err != nil || record.client == "" {
			return nil, ErrCorruptSnapshot
		}
		if record.signal, err = reader.textValue(); err != nil || record.signal == "" {
			return nil, ErrCorruptSnapshot
		}
		if record.verdict, err = reader.textValue(); err != nil || record.verdict == "" {
			return nil, ErrCorruptSnapshot
		}
		if record.score, err = reader.intValue(); err != nil || record.score < 0 || record.score > 100 {
			return nil, ErrCorruptSnapshot
		}
		if record.hits, err = reader.intValue(); err != nil || record.hits < 1 {
			return nil, ErrCorruptSnapshot
		}
		if record.bytes, err = reader.intValue(); err != nil || record.bytes < 0 {
			return nil, ErrCorruptSnapshot
		}
		if record.seq, err = reader.uvarint(); err != nil || record.seq == 0 {
			return nil, ErrCorruptSnapshot
		}

		key := scoreKey{client: record.client, signal: record.signal}
		if _, exists := recordKeys[key]; exists {
			return nil, ErrCorruptSnapshot
		}
		recordKeys[key] = struct{}{}
		if _, exists := recordIDs[record.id]; exists {
			return nil, ErrCorruptSnapshot
		}
		recordIDs[record.id] = struct{}{}
		snapshot.records[index] = record
	}

	clientCount, err := reader.intValue()
	if err != nil || clientCount < 0 {
		return nil, ErrCorruptSnapshot
	}
	snapshot.clients = make([]*clientState, clientCount)
	clientByName := make(map[string]*clientState, clientCount)
	for index := 0; index < clientCount; index++ {
		current := &clientState{}
		if current.client, err = reader.textValue(); err != nil || current.client == "" {
			return nil, ErrCorruptSnapshot
		}
		if _, exists := clientByName[current.client]; exists {
			return nil, ErrCorruptSnapshot
		}
		if current.status, err = reader.textValue(); err != nil {
			return nil, ErrCorruptSnapshot
		}
		if current.status != StatusActive && current.status != StatusBlocked {
			return nil, ErrCorruptSnapshot
		}
		if current.reason, err = reader.textValue(); err != nil {
			return nil, ErrCorruptSnapshot
		}
		if current.scores, err = reader.intValue(); err != nil || current.scores <= 0 {
			return nil, ErrCorruptSnapshot
		}
		if current.events, err = reader.intValue(); err != nil || current.events < current.scores {
			return nil, ErrCorruptSnapshot
		}
		if current.maxScore, err = reader.intValue(); err != nil || current.maxScore < 0 || current.maxScore > 100 {
			return nil, ErrCorruptSnapshot
		}
		if current.lastVerdict, err = reader.textValue(); err != nil || current.lastVerdict == "" {
			return nil, ErrCorruptSnapshot
		}
		if current.bytes, err = reader.intValue(); err != nil || current.bytes < 0 {
			return nil, ErrCorruptSnapshot
		}
		if current.blockSeq, err = reader.uvarint(); err != nil {
			return nil, ErrCorruptSnapshot
		}
		if current.status == StatusBlocked {
			if current.reason == "" || current.blockSeq == 0 {
				return nil, ErrCorruptSnapshot
			}
		} else if current.reason != "" || current.blockSeq != 0 {
			return nil, ErrCorruptSnapshot
		}

		clientByName[current.client] = current
		snapshot.clients[index] = current
	}

	orderCount, err := reader.intValue()
	if err != nil || orderCount < 0 {
		return nil, ErrCorruptSnapshot
	}
	snapshot.blockedOrder = make([]string, 0, orderCount)
	orderSeen := make(map[string]struct{}, orderCount)
	for index := 0; index < orderCount; index++ {
		clientName, err := reader.textValue()
		if err != nil || clientName == "" {
			return nil, ErrCorruptSnapshot
		}
		if _, exists := orderSeen[clientName]; exists {
			return nil, ErrCorruptSnapshot
		}
		orderSeen[clientName] = struct{}{}
		current := clientByName[clientName]
		if current == nil || current.status != StatusBlocked {
			return nil, ErrCorruptSnapshot
		}
		snapshot.blockedOrder = append(snapshot.blockedOrder, clientName)
	}

	if reader.offset != payloadEnd {
		return nil, ErrCorruptSnapshot
	}
	return snapshot, nil
}

func sortRecordsBySeq(records []*scoreRecord) {
	sort.Slice(records, func(i, j int) bool { return records[i].seq < records[j].seq })
}

func sortClientsByName(clients []*clientState) {
	sort.Slice(clients, func(i, j int) bool { return clients[i].client < clients[j].client })
}
