package task

import (
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"slices"
)

const (
	snapshotVersion    uint16 = 1
	snapshotHeaderSize        = 10
)

var snapshotMagic = [4]byte{'L', 'W', 'B', '1'}

type snapshotRecordData struct {
	PlayerID string `json:"player_id"`
	Score    int64  `json:"score"`
	Season   uint64 `json:"season"`
	Sequence uint64 `json:"sequence"`
}

type snapshotData struct {
	Config          LeaderboardConfig             `json:"config"`
	Season          uint64                        `json:"season"`
	Sequence        uint64                        `json:"sequence"`
	WindowRefreshed bool                          `json:"window_refreshed"`
	WindowFresh     bool                          `json:"window_fresh"`
	Window          []WindowEntry                 `json:"window"`
	LastCompaction  CompactionStatus              `json:"last_compaction"`
	Stats           LeaderboardStats              `json:"stats"`
	Records         map[string]snapshotRecordData `json:"records"`
}

// Snapshot exports the whole leaderboard, including the materialised window,
// as opaque bytes.
func (l *LeaderboardWindow) Snapshot() ([]byte, error) {
	l.mu.Lock()
	dto := l.snapshotDataLocked()
	l.mu.Unlock()

	payload, err := json.Marshal(dto)
	if err != nil {
		return nil, err
	}

	data := make([]byte, snapshotHeaderSize+len(payload))
	copy(data[:4], snapshotMagic[:])
	binary.LittleEndian.PutUint16(data[4:6], snapshotVersion)
	binary.LittleEndian.PutUint32(data[6:10], crc32.ChecksumIEEE(payload))
	copy(data[snapshotHeaderSize:], payload)
	return data, nil
}

func (l *LeaderboardWindow) snapshotDataLocked() snapshotData {
	records := make(map[string]snapshotRecordData, len(l.scores))
	for playerID, record := range l.scores {
		records[playerID] = snapshotRecordData{
			PlayerID: record.playerID,
			Score:    record.score,
			Season:   record.season,
			Sequence: record.sequence,
		}
	}

	return snapshotData{
		Config:          l.cfg,
		Season:          l.season,
		Sequence:        l.seq,
		WindowRefreshed: l.windowRefreshed,
		WindowFresh:     l.windowFresh,
		Window:          cloneWindowEntries(l.window),
		LastCompaction:  l.lastCompaction,
		Stats:           l.stats,
		Records:         records,
	}
}

// Restore replaces the whole leaderboard with an opaque snapshot. A malformed
// snapshot is rejected without changing the current leaderboard.
func (l *LeaderboardWindow) Restore(data []byte) error {
	dto, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	records := make(map[string]*scoreState, len(dto.Records))
	for playerID, record := range dto.Records {
		records[playerID] = &scoreState{
			playerID:     playerID,
			score:        record.Score,
			season:       record.Season,
			sequence:     record.Sequence,
			rankPosition: -1,
		}
	}
	window := cloneWindowEntries(dto.Window)

	l.mu.Lock()
	defer l.mu.Unlock()

	l.cfg = dto.Config
	l.season = dto.Season
	l.seq = dto.Sequence
	l.scores = records
	l.activeOrder = nil
	l.orderDirty = true
	l.window = window
	l.windowRefreshed = dto.WindowRefreshed
	l.windowFresh = dto.WindowFresh
	l.lastCompaction = dto.LastCompaction
	l.stats = dto.Stats
	return nil
}

func decodeSnapshot(data []byte) (*snapshotData, error) {
	if len(data) < snapshotHeaderSize || string(data[:4]) != string(snapshotMagic[:]) {
		return nil, ErrBadSnapshot
	}
	if binary.LittleEndian.Uint16(data[4:6]) != snapshotVersion {
		return nil, ErrBadSnapshot
	}

	payload := data[snapshotHeaderSize:]
	expectedChecksum := binary.LittleEndian.Uint32(data[6:10])
	if crc32.ChecksumIEEE(payload) != expectedChecksum {
		return nil, ErrBadSnapshot
	}

	var dto snapshotData
	if err := json.Unmarshal(payload, &dto); err != nil {
		return nil, ErrBadSnapshot
	}
	if err := validateSnapshot(&dto); err != nil {
		return nil, err
	}
	return &dto, nil
}

func validateSnapshot(dto *snapshotData) error {
	if !validLeaderboardConfig(dto.Config) || dto.Season == 0 || dto.Records == nil {
		return ErrBadSnapshot
	}

	seenSequences := make(map[uint64]struct{}, len(dto.Records))
	activeCount := 0
	expiredCount := 0
	topScore := int64(0)

	for playerID, record := range dto.Records {
		if playerID == "" || record.PlayerID != playerID ||
			record.Score <= 0 || record.Season == 0 ||
			record.Season > dto.Season || record.Sequence == 0 ||
			record.Sequence > dto.Sequence {
			return ErrBadSnapshot
		}
		if _, duplicated := seenSequences[record.Sequence]; duplicated {
			return ErrBadSnapshot
		}
		seenSequences[record.Sequence] = struct{}{}

		if record.Season == dto.Season {
			activeCount++
			if record.Score > topScore {
				topScore = record.Score
			}
		} else {
			expiredCount++
		}
	}

	stats := dto.Stats
	if stats.Players != len(dto.Records) ||
		stats.Active != activeCount ||
		stats.Expired != expiredCount ||
		stats.Season != dto.Season ||
		stats.TopScore != topScore ||
		stats.Submissions < stats.Accepted ||
		stats.Rejected != stats.Submissions-stats.Accepted ||
		stats.Removals < 0 || stats.Refreshes < 0 ||
		stats.Compactions < 0 || stats.Reclaimed < 0 ||
		uint64(stats.Accepted) != dto.Sequence {
		return ErrBadSnapshot
	}

	if dto.LastCompaction.Applied < 0 || dto.LastCompaction.Pending < 0 ||
		dto.LastCompaction.Season > dto.Season {
		return ErrBadSnapshot
	}

	if dto.WindowRefreshed {
		if dto.WindowFresh && len(dto.Window) > dto.Config.WindowSize {
			return ErrBadSnapshot
		}
		seenPlayers := make(map[string]struct{}, len(dto.Window))
		for position, entry := range dto.Window {
			if entry.PlayerID == "" || entry.Rank != position+1 || entry.Score <= 0 {
				return ErrBadSnapshot
			}
			if _, duplicated := seenPlayers[entry.PlayerID]; duplicated {
				return ErrBadSnapshot
			}
			seenPlayers[entry.PlayerID] = struct{}{}
		}

		if dto.WindowFresh && !sameWindowEntries(dto.Window, expectedSnapshotWindow(dto)) {
			return ErrBadSnapshot
		}
	} else if len(dto.Window) != 0 || dto.WindowFresh {
		return ErrBadSnapshot
	}

	return nil
}

func expectedSnapshotWindow(dto *snapshotData) []WindowEntry {
	active := make([]snapshotRecordData, 0)
	for _, record := range dto.Records {
		if record.Season == dto.Season {
			active = append(active, record)
		}
	}
	slices.SortFunc(active, compareSnapshotRecordRank)

	limit := dto.Config.WindowSize
	if limit > len(active) {
		limit = len(active)
	}
	entries := make([]WindowEntry, limit)
	for position := 0; position < limit; position++ {
		record := active[position]
		entries[position] = WindowEntry{
			PlayerID: record.PlayerID,
			Rank:     position + 1,
			Score:    record.Score,
		}
	}
	return entries
}

func compareSnapshotRecordRank(left snapshotRecordData, right snapshotRecordData) int {
	if left.Score != right.Score {
		if left.Score > right.Score {
			return -1
		}
		return 1
	}
	if left.Sequence < right.Sequence {
		return -1
	}
	if left.Sequence > right.Sequence {
		return 1
	}
	return 0
}

func sameWindowEntries(left []WindowEntry, right []WindowEntry) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
