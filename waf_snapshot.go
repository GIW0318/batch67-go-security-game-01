package task

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
)

const (
	snapshotMagic   = "WAFRC001"
	snapshotVersion = uint32(1)
)

type snapshotState struct {
	cfg            CacheConfig
	generation     uint64
	ruleRevision   uint64
	stats          RuleCacheStats
	rules          map[string]*ruleEntry
	requests       map[string]*requestEntry
	lastCompaction CompactReport
}

type snapshotEncoder struct {
	data []byte
}

func (encoder *snapshotEncoder) appendRaw(value []byte) {
	encoder.data = append(encoder.data, value...)
}

func (encoder *snapshotEncoder) appendUint32(value uint32) {
	var buffer [4]byte
	binary.LittleEndian.PutUint32(buffer[:], value)
	encoder.data = append(encoder.data, buffer[:]...)
}

func (encoder *snapshotEncoder) appendUint64(value uint64) {
	var buffer [8]byte
	binary.LittleEndian.PutUint64(buffer[:], value)
	encoder.data = append(encoder.data, buffer[:]...)
}

func (encoder *snapshotEncoder) appendInt64(value int64) {
	encoder.appendUint64(uint64(value))
}

func (encoder *snapshotEncoder) appendBool(value bool) {
	if value {
		encoder.data = append(encoder.data, 1)
	} else {
		encoder.data = append(encoder.data, 0)
	}
}

func (encoder *snapshotEncoder) appendText(value string) {
	encoder.appendUint32(uint32(len(value)))
	encoder.data = append(encoder.data, value...)
}

type snapshotDecoder struct {
	data   []byte
	offset int
}

func (decoder *snapshotDecoder) readBytes(length int) ([]byte, error) {
	if length < 0 || decoder.offset+length > len(decoder.data) {
		return nil, ErrBadSnapshot
	}
	value := decoder.data[decoder.offset : decoder.offset+length]
	decoder.offset += length
	return value, nil
}

func (decoder *snapshotDecoder) readUint32() (uint32, error) {
	value, err := decoder.readBytes(4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(value), nil
}

func (decoder *snapshotDecoder) readUint64() (uint64, error) {
	value, err := decoder.readBytes(8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(value), nil
}

func (decoder *snapshotDecoder) readInt64() (int64, error) {
	value, err := decoder.readUint64()
	return int64(value), err
}

func (decoder *snapshotDecoder) readBool() (bool, error) {
	value, err := decoder.readBytes(1)
	if err != nil {
		return false, err
	}
	return value[0] == 1, nil
}

func (decoder *snapshotDecoder) readText() (string, error) {
	length, err := decoder.readUint32()
	if err != nil {
		return "", err
	}
	value, err := decoder.readBytes(int(length))
	if err != nil {
		return "", err
	}
	return string(value), nil
}

func snapshotCount(value uint64) (int, error) {
	if value > uint64(^uint(0)>>1) {
		return 0, ErrBadSnapshot
	}
	return int(value), nil
}

func encodeSnapshot(cache *WAFRuleCache) ([]byte, error) {
	encoder := &snapshotEncoder{}
	encoder.appendRaw([]byte(snapshotMagic))
	encoder.appendUint32(snapshotVersion)

	encoder.appendInt64(int64(cache.cfg.MaxRules))
	encoder.appendInt64(int64(cache.cfg.MaxRequests))
	encoder.appendUint64(cache.cfg.RuleRetention)
	encoder.appendUint64(cache.cfg.EntryRetention)

	encoder.appendUint64(cache.generation)
	encoder.appendUint64(cache.ruleRevision)

	stats := cache.stats
	encoder.appendUint64(uint64(stats.Rules))
	encoder.appendUint64(uint64(stats.Enabled))
	encoder.appendUint64(uint64(stats.Disabled))
	encoder.appendUint64(uint64(stats.Installs))
	encoder.appendUint64(uint64(stats.Updates))
	encoder.appendUint64(uint64(stats.Removals))
	encoder.appendUint64(uint64(stats.Requests))
	encoder.appendUint64(uint64(stats.Recomputes))
	encoder.appendUint64(uint64(stats.Invalidations))
	encoder.appendUint64(uint64(stats.Compactions))
	encoder.appendUint64(uint64(stats.ReclaimedRules))
	encoder.appendUint64(uint64(stats.ReclaimedEntries))
	encoder.appendUint64(stats.Generation)
	encoder.appendUint64(stats.RuleRevision)

	encoder.appendUint64(uint64(len(cache.rules)))
	for _, entry := range cache.rules {
		encoder.appendText(entry.spec.RuleID)
		encoder.appendText(entry.spec.Pattern)
		encoder.appendText(entry.spec.Action)
		encoder.appendInt64(int64(entry.spec.Priority))
		encoder.appendBool(entry.enabled)
		encoder.appendUint64(entry.revision)
		encoder.appendUint64(entry.generation)
		encoder.appendBool(entry.removed)
		encoder.appendUint64(entry.removedAt)
	}

	encoder.appendUint64(uint64(len(cache.requests)))
	for _, entry := range cache.requests {
		encoder.appendText(entry.requestID)
		encoder.appendText(entry.sample)
		encoder.appendText(entry.action)
		encoder.appendText(entry.matched)
		encoder.appendInt64(int64(entry.priority))
		encoder.appendUint64(entry.revision)
		encoder.appendUint64(entry.ruleRevision)
		encoder.appendUint64(entry.generation)
	}

	last := cache.lastCompaction
	encoder.appendUint64(uint64(last.ReclaimedRules))
	encoder.appendUint64(uint64(last.ReclaimedEntries))
	encoder.appendUint64(uint64(last.RemainingRules))
	encoder.appendUint64(uint64(last.RemainingEntries))
	encoder.appendUint64(last.Generation)

	checksum := crc32.ChecksumIEEE(encoder.data)
	var checksumBytes [4]byte
	binary.LittleEndian.PutUint32(checksumBytes[:], checksum)
	return append(encoder.data, checksumBytes[:]...), nil
}

func decodeSnapshot(data []byte) (*snapshotState, error) {
	minimumLength := len(snapshotMagic) + 4 + 4
	if len(data) < minimumLength {
		return nil, fmt.Errorf("%w: snapshot is too short", ErrBadSnapshot)
	}

	storedChecksum := binary.LittleEndian.Uint32(data[len(data)-4:])
	body := data[:len(data)-4]
	if crc32.ChecksumIEEE(body) != storedChecksum {
		return nil, fmt.Errorf("%w: checksum mismatch", ErrBadSnapshot)
	}

	decoder := &snapshotDecoder{data: body}
	magic, err := decoder.readBytes(len(snapshotMagic))
	if err != nil || !bytes.Equal(magic, []byte(snapshotMagic)) {
		return nil, fmt.Errorf("%w: invalid magic", ErrBadSnapshot)
	}
	version, err := decoder.readUint32()
	if err != nil || version != snapshotVersion {
		return nil, fmt.Errorf("%w: unsupported version", ErrBadSnapshot)
	}

	cfg := CacheConfig{}
	maxRules, err := decoder.readInt64()
	if err != nil {
		return nil, err
	}
	cfg.MaxRules = int(maxRules)
	maxRequests, err := decoder.readInt64()
	if err != nil {
		return nil, err
	}
	cfg.MaxRequests = int(maxRequests)
	ruleRetention, err := decoder.readUint64()
	if err != nil {
		return nil, err
	}
	cfg.RuleRetention = ruleRetention
	entryRetention, err := decoder.readUint64()
	if err != nil {
		return nil, err
	}
	cfg.EntryRetention = entryRetention
	if !validCacheConfig(cfg) {
		return nil, fmt.Errorf("%w: invalid configuration", ErrBadSnapshot)
	}

	generation, err := decoder.readUint64()
	if err != nil {
		return nil, err
	}
	if generation == 0 {
		return nil, fmt.Errorf("%w: invalid generation", ErrBadSnapshot)
	}
	ruleRevision, err := decoder.readUint64()
	if err != nil {
		return nil, err
	}

	stats := RuleCacheStats{}
	stats.Rules, err = readSnapshotInt(decoder)
	if err != nil {
		return nil, err
	}
	stats.Enabled, err = readSnapshotInt(decoder)
	if err != nil {
		return nil, err
	}
	stats.Disabled, err = readSnapshotInt(decoder)
	if err != nil {
		return nil, err
	}
	stats.Installs, err = readSnapshotInt(decoder)
	if err != nil {
		return nil, err
	}
	stats.Updates, err = readSnapshotInt(decoder)
	if err != nil {
		return nil, err
	}
	stats.Removals, err = readSnapshotInt(decoder)
	if err != nil {
		return nil, err
	}
	stats.Requests, err = readSnapshotInt(decoder)
	if err != nil {
		return nil, err
	}
	stats.Recomputes, err = readSnapshotInt(decoder)
	if err != nil {
		return nil, err
	}
	stats.Invalidations, err = readSnapshotInt(decoder)
	if err != nil {
		return nil, err
	}
	stats.Compactions, err = readSnapshotInt(decoder)
	if err != nil {
		return nil, err
	}
	stats.ReclaimedRules, err = readSnapshotInt(decoder)
	if err != nil {
		return nil, err
	}
	stats.ReclaimedEntries, err = readSnapshotInt(decoder)
	if err != nil {
		return nil, err
	}
	stats.Generation, err = readSnapshotUint64(decoder)
	if err != nil {
		return nil, err
	}
	stats.RuleRevision, err = readSnapshotUint64(decoder)
	if err != nil {
		return nil, err
	}

	ruleCountValue, err := decoder.readUint64()
	if err != nil {
		return nil, err
	}
	ruleCount, err := snapshotCount(ruleCountValue)
	if err != nil {
		return nil, err
	}
	rules := make(map[string]*ruleEntry, ruleCount)
	for range ruleCount {
		ruleID, err := decoder.readText()
		if err != nil {
			return nil, err
		}
		pattern, err := decoder.readText()
		if err != nil {
			return nil, err
		}
		action, err := decoder.readText()
		if err != nil {
			return nil, err
		}
		priority, err := decoder.readInt64()
		if err != nil {
			return nil, err
		}
		enabled, err := decoder.readBool()
		if err != nil {
			return nil, err
		}
		revision, err := decoder.readUint64()
		if err != nil {
			return nil, err
		}
		recordGeneration, err := decoder.readUint64()
		if err != nil {
			return nil, err
		}
		removed, err := decoder.readBool()
		if err != nil {
			return nil, err
		}
		removedAt, err := decoder.readUint64()
		if err != nil {
			return nil, err
		}

		if ruleID == "" || pattern == "" || priority < 0 ||
			(action != ActionAllow && action != ActionBlock) {
			return nil, fmt.Errorf("%w: invalid rule record", ErrBadSnapshot)
		}
		if recordGeneration > generation ||
			(removed && (removedAt == 0 || removedAt > generation)) ||
			(!removed && removedAt != 0) {
			return nil, fmt.Errorf("%w: invalid rule lifecycle stamp", ErrBadSnapshot)
		}
		if _, exists := rules[ruleID]; exists {
			return nil, fmt.Errorf("%w: duplicate rule record", ErrBadSnapshot)
		}
		rules[ruleID] = &ruleEntry{
			spec: RuleSpec{
				RuleID:   ruleID,
				Pattern:  pattern,
				Action:   action,
				Priority: int(priority),
			},
			enabled:    enabled,
			revision:   revision,
			generation: recordGeneration,
			removed:    removed,
			removedAt:  removedAt,
		}
	}

	requestCountValue, err := decoder.readUint64()
	if err != nil {
		return nil, err
	}
	requestCount, err := snapshotCount(requestCountValue)
	if err != nil {
		return nil, err
	}
	requests := make(map[string]*requestEntry, requestCount)
	for range requestCount {
		requestID, err := decoder.readText()
		if err != nil {
			return nil, err
		}
		sample, err := decoder.readText()
		if err != nil {
			return nil, err
		}
		action, err := decoder.readText()
		if err != nil {
			return nil, err
		}
		matched, err := decoder.readText()
		if err != nil {
			return nil, err
		}
		priority, err := decoder.readInt64()
		if err != nil {
			return nil, err
		}
		revision, err := decoder.readUint64()
		if err != nil {
			return nil, err
		}
		entryRuleRevision, err := decoder.readUint64()
		if err != nil {
			return nil, err
		}
		entryGeneration, err := decoder.readUint64()
		if err != nil {
			return nil, err
		}

		if requestID == "" || sample == "" || priority < 0 ||
			revision == 0 || entryGeneration > generation {
			return nil, fmt.Errorf("%w: invalid request record", ErrBadSnapshot)
		}
		if _, exists := requests[requestID]; exists {
			return nil, fmt.Errorf("%w: duplicate request record", ErrBadSnapshot)
		}
		requests[requestID] = &requestEntry{
			requestID:    requestID,
			sample:       sample,
			action:       action,
			matched:      matched,
			priority:     int(priority),
			revision:     revision,
			ruleRevision: entryRuleRevision,
			generation:   entryGeneration,
		}
	}

	last := CompactReport{}
	lastReclaimedRules, err := decoder.readUint64()
	if err != nil {
		return nil, err
	}
	last.ReclaimedRules = int(lastReclaimedRules)
	lastReclaimedEntries, err := decoder.readUint64()
	if err != nil {
		return nil, err
	}
	last.ReclaimedEntries = int(lastReclaimedEntries)
	lastRemainingRules, err := decoder.readUint64()
	if err != nil {
		return nil, err
	}
	last.RemainingRules = int(lastRemainingRules)
	lastRemainingEntries, err := decoder.readUint64()
	if err != nil {
		return nil, err
	}
	last.RemainingEntries = int(lastRemainingEntries)
	last.Generation, err = decoder.readUint64()
	if err != nil {
		return nil, err
	}
	if last.Generation > generation {
		return nil, fmt.Errorf("%w: invalid compaction generation", ErrBadSnapshot)
	}

	if decoder.offset != len(decoder.data) {
		return nil, fmt.Errorf("%w: trailing snapshot bytes", ErrBadSnapshot)
	}

	return &snapshotState{
		cfg:            cfg,
		generation:     generation,
		ruleRevision:   ruleRevision,
		stats:          stats,
		rules:          rules,
		requests:       requests,
		lastCompaction: last,
	}, nil
}

func readSnapshotInt(decoder *snapshotDecoder) (int, error) {
	value, err := decoder.readUint64()
	if err != nil {
		return 0, err
	}
	return snapshotCount(value)
}

func readSnapshotUint64(decoder *snapshotDecoder) (uint64, error) {
	return decoder.readUint64()
}

func (cache *WAFRuleCache) Snapshot() ([]byte, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.stats.Generation = cache.generation
	cache.stats.RuleRevision = cache.ruleRevision
	return encodeSnapshot(cache)
}

func (cache *WAFRuleCache) Restore(data []byte) error {
	state, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	index := newPrefixIndexCapacity(len(state.rules))
	index.rebuild(state.rules)

	cache.mu.Lock()
	defer cache.mu.Unlock()

	liveRules := 0
	enabledRules := 0
	disabledRules := 0
	for _, entry := range state.rules {
		if entry.removed {
			continue
		}
		liveRules++
		if entry.enabled {
			enabledRules++
		} else {
			disabledRules++
		}
	}

	cache.cfg = state.cfg
	cache.generation = state.generation
	cache.ruleRevision = state.ruleRevision
	cache.rules = state.rules
	cache.requests = state.requests
	cache.index = index
	cache.lastCompaction = state.lastCompaction

	state.stats.Rules = liveRules
	state.stats.Enabled = enabledRules
	state.stats.Disabled = disabledRules
	state.stats.Generation = state.generation
	state.stats.RuleRevision = state.ruleRevision
	cache.stats = state.stats
	return nil
}
