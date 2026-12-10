package task

import (
	"encoding/binary"
	"hash/crc32"
)

const compactSnapshotVersion = uint16(4)

type compactWriter struct {
	buf []byte
	pos int
}

func newCompactWriter(size int) *compactWriter {
	return &compactWriter{buf: make([]byte, size)}
}

func (w *compactWriter) byte(value byte) {
	w.buf[w.pos] = value
	w.pos++
}

func (w *compactWriter) u16(value uint16) {
	binary.BigEndian.PutUint16(w.buf[w.pos:], value)
	w.pos += 2
}

func (w *compactWriter) u32(value uint32) {
	binary.BigEndian.PutUint32(w.buf[w.pos:], value)
	w.pos += 4
}

func (w *compactWriter) u64(value uint64) {
	binary.BigEndian.PutUint64(w.buf[w.pos:], value)
	w.pos += 8
}

func (w *compactWriter) i64(value int64) {
	w.u64(uint64(value))
}

func (w *compactWriter) uvarint(value uint64) {
	for value >= 0x80 {
		w.buf[w.pos] = byte(value) | 0x80
		w.pos++
		value >>= 7
	}
	w.buf[w.pos] = byte(value)
	w.pos++
}

func (w *compactWriter) string(value string) {
	w.u32(uint32(len(value)))
	copy(w.buf[w.pos:], value)
	w.pos += len(value)
}

func (w *compactWriter) checksumAndBytes() []byte {
	checksum := crc32.ChecksumIEEE(w.buf[:w.pos])
	w.u32(checksum)
	return w.buf[:w.pos]
}

type compactReader struct {
	data []byte
	pos  int
}

func (r *compactReader) read(count int) ([]byte, error) {
	if count < 0 || r.pos+count > len(r.data) {
		return nil, ErrBadSnapshot
	}
	value := r.data[r.pos : r.pos+count]
	r.pos += count
	return value, nil
}

func (r *compactReader) byteValue() (byte, error) {
	value, err := r.read(1)
	if err != nil {
		return 0, err
	}
	return value[0], nil
}

func (r *compactReader) u16Value() (uint16, error) {
	value, err := r.read(2)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(value), nil
}

func (r *compactReader) u32Value() (uint32, error) {
	value, err := r.read(4)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(value), nil
}

func (r *compactReader) u64Value() (uint64, error) {
	value, err := r.read(8)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(value), nil
}

func (r *compactReader) i64Value() (int64, error) {
	value, err := r.u64Value()
	return int64(value), err
}

func (r *compactReader) uvarintValue() (uint64, error) {
	value, n := binary.Uvarint(r.data[r.pos:])
	if n <= 0 {
		return 0, ErrBadSnapshot
	}
	r.pos += n
	return value, nil
}

func compactUvarintSize(value uint64) int {
	size := 1
	for value >= 0x80 {
		value >>= 7
		size++
	}
	return size
}

func (r *compactReader) stringValue() (string, error) {
	length, err := r.u32Value()
	if err != nil {
		return "", err
	}
	value, err := r.read(int(length))
	if err != nil {
		return "", err
	}
	return string(value), nil
}

func compactStateCode(state string) (byte, bool) {
	switch state {
	case BadgeOutside:
		return 0, true
	case BadgeInside:
		return 1, true
	case BadgeRevokedState:
		return 2, true
	default:
		return 0, false
	}
}

func compactStateFromCode(code byte) (string, bool) {
	switch code {
	case 0:
		return BadgeOutside, true
	case 1:
		return BadgeInside, true
	case 2:
		return BadgeRevokedState, true
	default:
		return "", false
	}
}

func compactSnapshotSize(t *Turnstile, zoneOrder []string) int {
	size := 6 + 4*8 + 8 + 12*8 + 3*4 + snapshotCRCLen
	for _, zoneID := range zoneOrder {
		zone := t.zones[zoneID]
		size += 4 + len(zone.id) + 2*8
	}
	for _, badge := range t.badges {
		size += 4 + len(badge.id)
		size += 4 + len(badge.holder)
		size += 1
		size += compactUvarintSize(badge.generation)
		if badge.state == BadgeInside && badge.zone != "" {
			size += compactUvarintSize(uint64(badge.zoneIndex))
		}
		size += compactUvarintSize(uint64(badge.entries))
		size += compactUvarintSize(uint64(badge.exits))
		size += compactUvarintSize(uint64(badge.visitCount))
		ringSize := len(badge.visitZoneIndexes)
		if badge.visitCount > 0 && ringSize > 0 {
			start := (badge.visitNext - badge.visitCount + ringSize) % ringSize
			for offset := 0; offset < badge.visitCount; offset++ {
				zoneIndex := badge.visitZoneIndexes[(start+offset)%ringSize]
				size += compactUvarintSize(uint64(zoneIndex))
			}
		}
	}
	for currentID := t.revokedHead; currentID != ""; {
		size += 4 + len(currentID)
		currentID = t.badges[currentID].revokedNext
	}
	return size
}

func (w *compactWriter) writeVisitWindow(badge *badgeState) {
	visitCount := badge.visitCount
	w.uvarint(uint64(visitCount))
	if visitCount == 0 || len(badge.visitZoneIndexes) == 0 {
		return
	}

	ringSize := len(badge.visitZoneIndexes)
	start := (badge.visitNext - visitCount + ringSize) % ringSize
	for offset := 0; offset < visitCount; offset++ {
		w.uvarint(uint64(badge.visitZoneIndexes[(start+offset)%ringSize]))
	}
}

func encodeCompactSnapshot(t *Turnstile) []byte {
	zoneOrder := t.zoneOrder
	writer := newCompactWriter(compactSnapshotSize(t, zoneOrder))
	writer.byte(snapshotMagic0)
	writer.byte(snapshotMagic1)
	writer.byte(snapshotMagic2)
	writer.byte(snapshotMagic3)
	writer.u16(compactSnapshotVersion)

	writer.i64(int64(t.cfg.MaxZones))
	writer.i64(int64(t.cfg.BadgeCap))
	writer.i64(int64(t.cfg.PassbackWindow))
	writer.i64(int64(t.cfg.EvictBudget))
	writer.u64(t.generation)

	writer.i64(int64(t.stats.Badges))
	writer.i64(int64(t.stats.Zones))
	writer.i64(int64(t.stats.Inside))
	writer.i64(int64(t.stats.Revoked))
	writer.i64(t.stats.Enrollments)
	writer.i64(t.stats.Entries)
	writer.i64(t.stats.Exits)
	writer.i64(t.stats.Denials)
	writer.i64(t.stats.Reissues)
	writer.i64(t.stats.Revocations)
	writer.i64(t.stats.Evictions)
	writer.u64(t.stats.Generation)

	writer.u32(uint32(len(zoneOrder)))
	for _, zoneID := range zoneOrder {
		zone := t.zones[zoneID]
		writer.string(zone.id)
		writer.i64(zone.entries)
		writer.i64(zone.exits)
	}

	writer.u32(uint32(len(t.badges)))
	for _, badge := range t.badges {
		writer.string(badge.id)
		writer.string(badge.holder)
		stateCode, _ := compactStateCode(badge.state)
		writer.byte(stateCode)
		writer.uvarint(badge.generation)
		if badge.state == BadgeInside && badge.zone != "" {
			writer.uvarint(uint64(badge.zoneIndex))
		}
		writer.uvarint(uint64(badge.entries))
		writer.uvarint(uint64(badge.exits))

		writer.writeVisitWindow(badge)
	}

	writer.u32(uint32(t.stats.Revoked))
	for currentID := t.revokedHead; currentID != ""; {
		badge := t.badges[currentID]
		writer.string(currentID)
		currentID = badge.revokedNext
	}

	return writer.checksumAndBytes()
}

func decodeCompactSnapshot(data []byte) (*Turnstile, error) {
	if len(data) < 6+snapshotCRCLen {
		return nil, ErrBadSnapshot
	}
	if data[0] != snapshotMagic0 || data[1] != snapshotMagic1 || data[2] != snapshotMagic2 || data[3] != snapshotMagic3 {
		return nil, ErrBadSnapshot
	}
	if binary.BigEndian.Uint16(data[4:6]) != compactSnapshotVersion {
		return nil, ErrBadSnapshot
	}

	checksumOffset := len(data) - snapshotCRCLen
	expectedChecksum := binary.BigEndian.Uint32(data[checksumOffset:])
	if crc32.ChecksumIEEE(data[:checksumOffset]) != expectedChecksum {
		return nil, ErrBadSnapshot
	}

	reader := compactReader{data: data[6:checksumOffset]}
	cfg := BadgeConfig{}
	var value int64
	var err error
	if value, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	cfg.MaxZones = int(value)
	if value, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	cfg.BadgeCap = int(value)
	if value, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	cfg.PassbackWindow = int(value)
	if value, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	cfg.EvictBudget = int(value)
	if cfg.MaxZones <= 0 || cfg.BadgeCap <= 0 || cfg.PassbackWindow <= 0 || cfg.EvictBudget <= 0 {
		return nil, ErrBadSnapshot
	}

	generation, err := reader.u64Value()
	if err != nil || generation == 0 {
		return nil, ErrBadSnapshot
	}

	stats := BadgeStats{}
	if value, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	stats.Badges = int(value)
	if value, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	stats.Zones = int(value)
	if value, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	stats.Inside = int(value)
	if value, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	stats.Revoked = int(value)
	if stats.Enrollments, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	if stats.Entries, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	if stats.Exits, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	if stats.Denials, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	if stats.Reissues, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	if stats.Revocations, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	if stats.Evictions, err = reader.i64Value(); err != nil {
		return nil, ErrBadSnapshot
	}
	statsGeneration, err := reader.u64Value()
	if err != nil || statsGeneration != generation {
		return nil, ErrBadSnapshot
	}
	if stats.Badges < 0 || stats.Zones < 0 || stats.Inside < 0 || stats.Revoked < 0 ||
		stats.Enrollments < 0 || stats.Entries < 0 || stats.Exits < 0 || stats.Denials < 0 ||
		stats.Reissues < 0 || stats.Revocations < 0 || stats.Evictions < 0 {
		return nil, ErrBadSnapshot
	}

	zoneCountValue, err := reader.u32Value()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	zoneCount := int(zoneCountValue)
	if zoneCount > cfg.MaxZones {
		return nil, ErrBadSnapshot
	}
	zoneOrder := make([]string, 0, zoneCount)
	zones := make(map[string]*zoneState, zoneCount)
	zoneIndexByID := make(map[string]int, zoneCount)
	for index := 0; index < zoneCount; index++ {
		zoneID, err := reader.stringValue()
		if err != nil || zoneID == "" {
			return nil, ErrBadSnapshot
		}
		entries, err := reader.i64Value()
		if err != nil || entries < 0 {
			return nil, ErrBadSnapshot
		}
		exits, err := reader.i64Value()
		if err != nil || exits < 0 {
			return nil, ErrBadSnapshot
		}
		if _, exists := zones[zoneID]; exists {
			return nil, ErrBadSnapshot
		}
		zones[zoneID] = &zoneState{
			id:      zoneID,
			entries: entries,
			exits:   exits,
			members: make(map[string]struct{}),
		}
		zoneOrder = append(zoneOrder, zoneID)
		zoneIndexByID[zoneID] = index
	}

	badgeCountValue, err := reader.u32Value()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	badgeCount := int(badgeCountValue)
	badges := make(map[string]*badgeState, badgeCount)
	for index := 0; index < badgeCount; index++ {
		badgeID, err := reader.stringValue()
		if err != nil || badgeID == "" {
			return nil, ErrBadSnapshot
		}
		holderID, err := reader.stringValue()
		if err != nil || holderID == "" {
			return nil, ErrBadSnapshot
		}
		stateCode, err := reader.byteValue()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		state, validState := compactStateFromCode(stateCode)
		if !validState {
			return nil, ErrBadSnapshot
		}
		badgeGeneration, err := reader.uvarintValue()
		if err != nil || badgeGeneration == 0 {
			return nil, ErrBadSnapshot
		}
		var currentZoneIndex uint64
		if state == BadgeInside {
			currentZoneIndex, err = reader.uvarintValue()
			if err != nil || currentZoneIndex >= uint64(len(zoneOrder)) {
				return nil, ErrBadSnapshot
			}
		}
		entriesValue, err := reader.uvarintValue()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		entries := int64(entriesValue)
		if entries < 0 {
			return nil, ErrBadSnapshot
		}
		exitsValue, err := reader.uvarintValue()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		exits := int64(exitsValue)
		if exits < 0 {
			return nil, ErrBadSnapshot
		}
		visitCountValue, err := reader.uvarintValue()
		if err != nil {
			return nil, ErrBadSnapshot
		}
		visitCount := int(visitCountValue)
		if visitCount < 0 || visitCount > len(reader.data)-reader.pos {
			return nil, ErrBadSnapshot
		}
		visitZoneIndexes := make([]int, 0, visitCount)
		for visitIndex := 0; visitIndex < visitCount; visitIndex++ {
			visitZoneIndex, err := reader.uvarintValue()
			if err != nil || visitZoneIndex >= uint64(len(zoneOrder)) {
				return nil, ErrBadSnapshot
			}
			visitZoneIndexes = append(visitZoneIndexes, int(visitZoneIndex))
		}

		badge := &badgeState{
			id:               badgeID,
			holder:           holderID,
			state:            state,
			generation:       badgeGeneration,
			entries:          entries,
			exits:            exits,
			visitZoneIndexes: visitZoneIndexes,
			visitCount:       visitCount,
		}
		if visitCount > 0 {
			badge.visitNext = 0
		}
		if state == BadgeInside {
			badge.zoneIndex = int(currentZoneIndex)
			badge.zone = zoneOrder[currentZoneIndex]
			zones[badge.zone].members[badgeID] = struct{}{}
		}
		if _, exists := badges[badgeID]; exists {
			return nil, ErrBadSnapshot
		}
		badges[badgeID] = badge
	}

	queueCountValue, err := reader.u32Value()
	if err != nil {
		return nil, ErrBadSnapshot
	}
	queueIDs := make([]string, 0, int(queueCountValue))
	for index := 0; index < int(queueCountValue); index++ {
		badgeID, err := reader.stringValue()
		if err != nil || badgeID == "" {
			return nil, ErrBadSnapshot
		}
		queueIDs = append(queueIDs, badgeID)
	}
	if reader.pos != len(reader.data) {
		return nil, ErrBadSnapshot
	}

	restored := &Turnstile{
		cfg:          cfg,
		generation:   generation,
		stats:        stats,
		zones:        zones,
		zoneOrder:    zoneOrder,
		zoneIndex:    zoneIndexByID,
		badges:       badges,
		holderBadges: make(map[string][]string),
	}
	for _, zone := range zones {
		zone.occupants = len(zone.members)
	}
	if err := validateCompactRestoredSnapshot(restored, queueIDs); err != nil {
		return nil, err
	}
	return restored, nil
}

func validateCompactRestoredSnapshot(t *Turnstile, queueIDs []string) error {
	activeBadges := 0
	revokedBadges := 0
	insideBadges := 0
	for badgeID, badge := range t.badges {
		if badge.id != badgeID {
			return ErrBadSnapshot
		}
		switch badge.state {
		case BadgeOutside:
			if badge.zone != "" {
				return ErrBadSnapshot
			}
			activeBadges++
		case BadgeInside:
			zone := t.zones[badge.zone]
			if zone == nil {
				return ErrBadSnapshot
			}
			if badge.zoneIndex != t.zoneIndex[badge.zone] {
				return ErrBadSnapshot
			}
			if _, present := zone.members[badgeID]; !present {
				return ErrBadSnapshot
			}
			activeBadges++
			insideBadges++
		case BadgeRevokedState:
			if badge.zone != "" {
				return ErrBadSnapshot
			}
			revokedBadges++
		default:
			return ErrBadSnapshot
		}
		if badge.visitCount != len(badge.visitZoneIndexes) {
			return ErrBadSnapshot
		}
		for _, visitZoneIndex := range badge.visitZoneIndexes {
			if visitZoneIndex < 0 || visitZoneIndex >= len(t.zoneOrder) {
				return ErrBadSnapshot
			}
		}
	}
	if activeBadges > t.cfg.BadgeCap || len(t.zones) > t.cfg.MaxZones {
		return ErrBadSnapshot
	}
	occupancy := 0
	for zoneID, zone := range t.zones {
		if zone.id != zoneID || zone.occupants != len(zone.members) {
			return ErrBadSnapshot
		}
		occupancy += zone.occupants
		for memberID := range zone.members {
			badge := t.badges[memberID]
			if badge == nil || badge.state != BadgeInside || badge.zone != zoneID {
				return ErrBadSnapshot
			}
		}
	}
	if occupancy != insideBadges {
		return ErrBadSnapshot
	}
	if len(queueIDs) != revokedBadges {
		return ErrBadSnapshot
	}
	queued := make(map[string]struct{}, len(queueIDs))
	var queueTail string
	for index, badgeID := range queueIDs {
		badge, exists := t.badges[badgeID]
		if !exists || badge.state != BadgeRevokedState {
			return ErrBadSnapshot
		}
		if _, duplicate := queued[badgeID]; duplicate {
			return ErrBadSnapshot
		}
		queued[badgeID] = struct{}{}
		if index == 0 {
			t.revokedHead = badgeID
		} else {
			t.badges[queueTail].revokedNext = badgeID
		}
		badge.revokedNext = ""
		queueTail = badgeID
	}
	t.revokedTail = queueTail
	for badgeID, badge := range t.badges {
		if badge.state == BadgeRevokedState {
			if _, exists := queued[badgeID]; !exists {
				return ErrBadSnapshot
			}
		} else {
			t.holderBadges[badge.holder] = append(t.holderBadges[badge.holder], badgeID)
		}
	}
	t.stats.Badges = activeBadges
	t.stats.Zones = len(t.zones)
	t.stats.Inside = insideBadges
	t.stats.Revoked = revokedBadges
	t.stats.Generation = t.generation
	return nil
}

func cloneCompactSnapshotBytes(data []byte) []byte {
	return append([]byte(nil), data...)
}
