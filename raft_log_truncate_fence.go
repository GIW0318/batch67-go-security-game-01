package task

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"strconv"
	"sync"
)

// ErrNotImplemented marks every operation whose behaviour still has to be
// supplied by the implementation.
var ErrNotImplemented = errors.New("not implemented")

// Errors reported by the fenced replication log.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrStaleTerm       = errors.New("message belongs to an older term")
	ErrTermRegression  = errors.New("term must move forward")
	ErrVoteReplayed    = errors.New("vote for this term was already cast")
	ErrLogFull         = errors.New("log capacity reached")
	ErrLogBytes        = errors.New("log byte budget reached")
	ErrBatchTooLarge   = errors.New("append batch exceeds the batch limit")
	ErrEntryTooLarge   = errors.New("entry exceeds the entry limit")
	ErrIndexOutOfRange = errors.New("log index is outside the range")
	ErrTruncatePending = errors.New("a truncation is already pending")
	ErrNoTruncate      = errors.New("no truncation is pending")
	ErrTermChanged     = errors.New("term changed after the truncation began")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// FenceConfig bounds one fenced replication log.
type FenceConfig struct {
	MaxEntries    int   // entries the log may hold
	MaxBatch      int   // entries one append may carry
	SnapshotChunk int   // entries one snapshot install pass may trim
	MaxEntryLen   int   // bytes one entry payload may carry
	MaxLogBytes   int64 // bytes the whole log may carry
}

// LogEntry is one entry of the replication log.
type LogEntry struct {
	Index   uint64
	Term    uint64
	Payload string
}

// AppendReport is the outcome of one accepted append.
type AppendReport struct {
	Term       uint64
	From       uint64
	To         uint64
	Entries    int
	LastIndex  uint64
	Generation uint64
}

// VoteReport is the outcome of one accepted vote.
type VoteReport struct {
	Term      uint64
	Candidate string
	Granted   bool
	VotedFor  string
}

// LeaderReport is the outcome of one accepted leadership change.
type LeaderReport struct {
	Term       uint64
	Previous   uint64
	LastIndex  uint64
	Generation uint64
}

// CommitReport is the outcome of one accepted commit progress.
type CommitReport struct {
	Index      uint64
	Previous   uint64
	Term       uint64
	Generation uint64
}

// TruncateTicket is one prepared two-phase truncation.
type TruncateTicket struct {
	ID        string
	From      uint64
	Term      uint64
	LastIndex uint64
}

// TruncateReport is the outcome of one accepted truncation.
type TruncateReport struct {
	From       uint64
	Removed    int
	Term       uint64
	LastIndex  uint64
	Generation uint64
}

// InstallReport is the outcome of one bounded snapshot install pass.
type InstallReport struct {
	SnapshotIndex uint64
	SnapshotTerm  uint64
	Trimmed       int
	Remaining     int
	BudgetLeft    int
	Generation    uint64
}

// RaftStats counts the activity of one fenced log.
type RaftStats struct {
	Entries    int
	Term       uint64
	Commit     uint64
	Snapshot   uint64
	Appends    int64
	Votes      int64
	Truncates  int64
	Rejected   int64
	Generation uint64
}

// EntryParity reconciles the log entries with the snapshot point and the
// commit index.
type EntryParity struct {
	Entries    int
	Snapshot   uint64
	Last       uint64
	Commit     uint64
	Contiguous bool
	Consistent bool
	Generation uint64
}

// FencedRaftLog arbitrates the term fence, the vote, the log entries, the
// snapshot point and every truncation that shares one log.
type FencedRaftLog struct {
	cfg FenceConfig

	mu          sync.Mutex
	generation  uint64
	term        uint64
	votedFor    string
	leader      bool
	entries     []LogEntry
	entryCum    []int64
	cumBase     int64
	bytes       int64
	commitIndex uint64
	snapIndex   uint64
	snapTerm    uint64
	nextTicket  uint64
	ticket      *TruncateTicket
	stats       RaftStats
}

// NewFencedRaftLog builds an empty, usable log with the given bounds. The log
// starts at term 1, generation 1, with no snapshot point, no committed entry
// and an empty log.
func NewFencedRaftLog(cfg FenceConfig) *FencedRaftLog {
	return &FencedRaftLog{
		cfg:        cfg,
		generation: 1,
		term:       1,
		nextTicket: 1,
		stats:      RaftStats{Term: 1, Generation: 1},
	}
}

// Config returns the bounds the log was built with.
func (l *FencedRaftLog) Config() FenceConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Generation reports the state generation of the log.
func (l *FencedRaftLog) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Term reports the current term fence.
func (l *FencedRaftLog) Term() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.term
}

// LastIndex reports the index of the newest log entry, or the snapshot point
// when the log holds no entry after it.
func (l *FencedRaftLog) LastIndex() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastIndexLocked()
}

// SnapshotIndex reports the index of the newest installed snapshot point.
func (l *FencedRaftLog) SnapshotIndex() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.snapIndex
}

// SnapshotTerm reports the term of the newest installed snapshot point.
func (l *FencedRaftLog) SnapshotTerm() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.snapTerm
}

// CommitIndex reports the newest committed index.
func (l *FencedRaftLog) CommitIndex() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.commitIndex
}

// Leader reports whether the node believes it is the leader.
func (l *FencedRaftLog) Leader() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.leader
}

// VotedFor reports the candidate the node voted for in the current term.
func (l *FencedRaftLog) VotedFor() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.votedFor
}

// Stats returns the counters of the log.
func (l *FencedRaftLog) Stats() RaftStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	stats := l.stats
	stats.Entries = l.logicalEntriesLocked()
	stats.Term = l.term
	stats.Commit = l.commitIndex
	stats.Snapshot = l.snapIndex
	stats.Generation = l.generation
	return stats
}

// Entry reports one entry of the log. An index at or below the snapshot point
// is not held by the log.
func (l *FencedRaftLog) Entry(index uint64) (LogEntry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if index <= l.snapIndex || len(l.entries) == 0 {
		return LogEntry{}, false
	}
	first := l.entries[0].Index
	last := l.entries[len(l.entries)-1].Index
	if index < first || index > last {
		return LogEntry{}, false
	}
	entry := l.entries[index-first]
	if entry.Index != index {
		return LogEntry{}, false
	}
	return entry, true
}

// Entries reports at most limit entries starting at from, in ascending index
// order. The slice belongs to the caller.
func (l *FencedRaftLog) Entries(from uint64, limit int) []LogEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	if limit <= 0 || len(l.entries) == 0 {
		return nil
	}
	if from <= l.snapIndex {
		from = l.snapIndex + 1
	}
	last := l.lastIndexLocked()
	if from > last {
		return nil
	}
	first := l.entries[0].Index
	if from < first {
		from = first
	}
	start := int(from - first)
	if start >= len(l.entries) {
		return nil
	}
	end := start + limit
	if end > len(l.entries) {
		end = len(l.entries)
	}
	out := make([]LogEntry, end-start)
	copy(out, l.entries[start:end])
	return out
}

// EntryView reports every entry the log holds, in ascending index order. The
// slice belongs to the caller and never aliases the log.
func (l *FencedRaftLog) EntryView() []LogEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	start := l.logicalStartLocked()
	if start >= len(l.entries) {
		return nil
	}
	out := make([]LogEntry, len(l.entries)-start)
	copy(out, l.entries[start:])
	return out
}

// Configure replaces the bounds without touching the term, the vote, the log
// entries or the snapshot point. Every bound must be positive. A successful
// configuration advances the generation.
func (l *FencedRaftLog) Configure(cfg FenceConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validFenceConfig(cfg) {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	l.cfg = cfg
	l.generation++
	return nil
}

// Append appends entries under one term. The payload list must not be empty,
// must not exceed the batch limit, every payload must stay within the entry
// limit and the log must have room for every entry. A term older than the
// current one is rejected without touching the log or the vote; a newer term
// first moves the fence and clears the vote. An accepted append advances the
// generation.
func (l *FencedRaftLog) Append(term uint64, payloads []string) (AppendReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if term == 0 {
		l.stats.Rejected++
		return AppendReport{}, ErrInvalidArgument
	}
	if term < l.term {
		l.stats.Rejected++
		return AppendReport{}, ErrStaleTerm
	}
	if len(payloads) == 0 {
		l.stats.Rejected++
		return AppendReport{}, ErrInvalidArgument
	}
	if len(payloads) > l.cfg.MaxBatch {
		l.stats.Rejected++
		return AppendReport{}, ErrBatchTooLarge
	}
	var payloadBytes int64
	for _, payload := range payloads {
		if len(payload) > l.cfg.MaxEntryLen {
			l.stats.Rejected++
			return AppendReport{}, ErrEntryTooLarge
		}
		payloadBytes += int64(len(payload))
	}
	if l.logicalEntriesLocked()+len(payloads) > l.cfg.MaxEntries {
		l.stats.Rejected++
		return AppendReport{}, ErrLogFull
	}
	if l.bytes > l.cfg.MaxLogBytes || payloadBytes > l.cfg.MaxLogBytes-l.bytes {
		l.stats.Rejected++
		return AppendReport{}, ErrLogBytes
	}

	if term > l.term {
		l.advanceTermLocked(term)
	}
	from := l.lastIndexLocked() + 1
	to := from + uint64(len(payloads)) - 1
	for i, payload := range payloads {
		entry := LogEntry{Index: from + uint64(i), Term: term, Payload: payload}
		l.entries = append(l.entries, entry)
		cum := l.cumBase + int64(len(payload))
		if len(l.entryCum) > 0 {
			cum = l.entryCum[len(l.entryCum)-1] + int64(len(payload))
		}
		l.entryCum = append(l.entryCum, cum)
	}
	l.bytes += payloadBytes
	l.stats.Appends += int64(len(payloads))
	l.generation++

	return AppendReport{
		Term:       term,
		From:       from,
		To:         to,
		Entries:    len(payloads),
		LastIndex:  to,
		Generation: l.generation,
	}, nil
}

// Vote answers one candidate for one term. The candidate must not be empty and
// the term must not be older than the current one. A vote that was already cast
// for another candidate in the same term, or a repeated vote for the same
// candidate, is rejected. An accepted vote advances the generation.
func (l *FencedRaftLog) Vote(term uint64, candidate string) (VoteReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if term == 0 || candidate == "" {
		l.stats.Rejected++
		return VoteReport{}, ErrInvalidArgument
	}
	if term < l.term {
		l.stats.Rejected++
		return VoteReport{}, ErrStaleTerm
	}
	if term == l.term && l.votedFor != "" {
		l.stats.Rejected++
		return VoteReport{}, ErrVoteReplayed
	}
	if term > l.term {
		l.advanceTermLocked(term)
	}
	l.votedFor = candidate
	l.stats.Votes++
	l.generation++

	return VoteReport{
		Term:      term,
		Candidate: candidate,
		Granted:   true,
		VotedFor:  candidate,
	}, nil
}

// BecomeLeader moves the node to a strictly newer term and clears the vote. A
// term that does not move forward is rejected.
func (l *FencedRaftLog) BecomeLeader(term uint64) (LeaderReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if term == 0 {
		l.stats.Rejected++
		return LeaderReport{}, ErrInvalidArgument
	}
	if term <= l.term {
		l.stats.Rejected++
		return LeaderReport{}, ErrTermRegression
	}
	previous := l.term
	l.advanceTermLocked(term)
	l.leader = true
	l.generation++

	return LeaderReport{
		Term:       term,
		Previous:   previous,
		LastIndex:  l.lastIndexLocked(),
		Generation: l.generation,
	}, nil
}

// Commit moves the commit index forward under the current term. The index must
// lie above the committed index and at or below the last index, and the term
// must equal the current term. An accepted commit advances the generation.
func (l *FencedRaftLog) Commit(index, term uint64) (CommitReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if term == 0 {
		l.stats.Rejected++
		return CommitReport{}, ErrInvalidArgument
	}
	if term < l.term {
		l.stats.Rejected++
		return CommitReport{}, ErrStaleTerm
	}
	if term > l.term {
		l.stats.Rejected++
		return CommitReport{}, ErrTermRegression
	}
	if index <= l.commitIndex || index > l.lastIndexLocked() {
		l.stats.Rejected++
		return CommitReport{}, ErrIndexOutOfRange
	}
	previous := l.commitIndex
	l.commitIndex = index
	l.generation++

	return CommitReport{
		Index:      index,
		Previous:   previous,
		Term:       term,
		Generation: l.generation,
	}, nil
}

// BeginTruncate prepares a two-phase truncation that removes every entry from
// from onwards. The index must lie above the committed index and at or below
// the last index. Only one truncation may be pending, and beginning one does
// not change the log.
func (l *FencedRaftLog) BeginTruncate(from uint64) (TruncateTicket, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.ticket != nil {
		l.stats.Rejected++
		return TruncateTicket{}, ErrTruncatePending
	}
	if from == 0 || from <= l.commitIndex || from > l.lastIndexLocked() {
		l.stats.Rejected++
		return TruncateTicket{}, ErrIndexOutOfRange
	}
	ticket := TruncateTicket{
		ID:        "truncate-" + strconv.FormatUint(l.nextTicket, 10),
		From:      from,
		Term:      l.term,
		LastIndex: l.lastIndexLocked(),
	}
	l.nextTicket++
	l.ticket = &ticket
	return ticket, nil
}

// CommitTruncate applies the pending truncation. The term recorded at begin
// time is compared with the current term again: a term that moved after the
// truncation began rejects the whole commit, clears the ticket and leaves the
// log untouched. An accepted commit drops the entries, advances the generation
// and consumes the ticket.
func (l *FencedRaftLog) CommitTruncate() (TruncateReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.ticket == nil {
		l.stats.Rejected++
		return TruncateReport{}, ErrNoTruncate
	}
	ticket := *l.ticket
	l.ticket = nil
	if ticket.Term != l.term {
		l.stats.Rejected++
		return TruncateReport{}, ErrTermChanged
	}
	if ticket.From <= l.snapIndex || len(l.entries) == 0 || ticket.From > l.lastIndexLocked() {
		l.stats.Rejected++
		return TruncateReport{}, ErrIndexOutOfRange
	}

	first := l.entries[0].Index
	if ticket.From < first {
		l.stats.Rejected++
		return TruncateReport{}, ErrIndexOutOfRange
	}
	offset := int(ticket.From - first)
	if offset >= len(l.entries) {
		l.stats.Rejected++
		return TruncateReport{}, ErrIndexOutOfRange
	}
	removed := len(l.entries) - offset
	var removedBytes int64
	if offset == 0 {
		removedBytes = l.physicalBytesLocked()
	} else {
		removedBytes = l.entryCum[len(l.entryCum)-1] - l.entryCum[offset-1]
	}
	clear(l.entries[offset:])
	clear(l.entryCum[offset:])
	if offset == 0 {
		l.entries = nil
		l.entryCum = nil
	} else {
		l.entries = l.entries[:offset]
		l.entryCum = l.entryCum[:offset]
	}
	l.bytes -= removedBytes
	l.stats.Truncates++
	l.generation++

	return TruncateReport{
		From:       ticket.From,
		Removed:    removed,
		Term:       l.term,
		LastIndex:  l.lastIndexLocked(),
		Generation: l.generation,
	}, nil
}

// AbortTruncate drops the pending truncation without changing the log.
func (l *FencedRaftLog) AbortTruncate() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.ticket == nil {
		l.stats.Rejected++
		return ErrNoTruncate
	}
	l.ticket = nil
	return nil
}

// InstallSnapshot installs a snapshot point at one index and trims the log
// prefix up to that index in chunks of at most SnapshotChunk entries per pass.
// The term must not be older than the current one, the index must lie above the
// installed snapshot point and at or below the last index. Entries whose index
// is at or below the snapshot point are no longer held by the log; a pass that
// cannot trim every prefix entry reports the rest as remaining. An accepted
// pass advances the generation.
func (l *FencedRaftLog) InstallSnapshot(index, term uint64) (InstallReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if term == 0 {
		l.stats.Rejected++
		return InstallReport{}, ErrInvalidArgument
	}
	if term < l.term {
		l.stats.Rejected++
		return InstallReport{}, ErrStaleTerm
	}
	if index == 0 || index <= l.snapIndex || index > l.lastIndexLocked() {
		l.stats.Rejected++
		return InstallReport{}, ErrIndexOutOfRange
	}
	if term > l.term {
		l.advanceTermLocked(term)
	}
	l.snapIndex = index
	l.snapTerm = term
	if l.commitIndex < index {
		l.commitIndex = index
	}

	prefix := 0
	if len(l.entries) > 0 {
		first := l.entries[0].Index
		if index >= first {
			prefix = int(index-first) + 1
			if prefix > len(l.entries) {
				prefix = len(l.entries)
			}
		}
	}
	trimmed := prefix
	if trimmed > l.cfg.SnapshotChunk {
		trimmed = l.cfg.SnapshotChunk
	}
	l.trimPrefixLocked(trimmed)
	l.bytes = l.logicalBytesLocked()
	l.generation++

	remaining := prefix - trimmed
	budgetLeft := l.cfg.SnapshotChunk - trimmed
	return InstallReport{
		SnapshotIndex: l.snapIndex,
		SnapshotTerm:  l.snapTerm,
		Trimmed:       trimmed,
		Remaining:     remaining,
		BudgetLeft:    budgetLeft,
		Generation:    l.generation,
	}, nil
}

// Verify reconciles the entries with the snapshot point and the commit index.
func (l *FencedRaftLog) Verify() (EntryParity, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	start := l.logicalStartLocked()
	count := len(l.entries) - start
	contiguous := true
	for i := 0; i < count; i++ {
		entry := l.entries[start+i]
		if entry.Index != l.snapIndex+uint64(i)+1 {
			contiguous = false
			break
		}
	}
	last := l.lastIndexLocked()
	consistent := contiguous && l.commitIndex >= l.snapIndex && l.commitIndex <= last
	return EntryParity{
		Entries:    count,
		Snapshot:   l.snapIndex,
		Last:       last,
		Commit:     l.commitIndex,
		Contiguous: contiguous,
		Consistent: consistent,
		Generation: l.generation,
	}, nil
}

// Snapshot exports the whole log as opaque bytes.
func (l *FencedRaftLog) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	var buf bytes.Buffer
	buf.WriteString(snapshotMagic)
	writeUint(&buf, uint64(l.cfg.MaxEntries))
	writeUint(&buf, uint64(l.cfg.MaxBatch))
	writeUint(&buf, uint64(l.cfg.SnapshotChunk))
	writeUint(&buf, uint64(l.cfg.MaxEntryLen))
	writeUint(&buf, uint64(l.cfg.MaxLogBytes))
	writeUint(&buf, l.generation)
	writeUint(&buf, l.term)
	writeString(&buf, l.votedFor)
	writeBool(&buf, l.leader)
	writeUint(&buf, l.commitIndex)
	writeUint(&buf, l.snapIndex)
	writeUint(&buf, l.snapTerm)
	writeUint(&buf, l.nextTicket)
	writeBool(&buf, l.ticket != nil)
	if l.ticket != nil {
		writeString(&buf, l.ticket.ID)
		writeUint(&buf, l.ticket.From)
		writeUint(&buf, l.ticket.Term)
		writeUint(&buf, l.ticket.LastIndex)
	}
	writeUint(&buf, uint64(l.stats.Entries))
	writeUint(&buf, uint64(l.stats.Term))
	writeUint(&buf, uint64(l.stats.Commit))
	writeUint(&buf, uint64(l.stats.Snapshot))
	writeUint(&buf, uint64(l.stats.Appends))
	writeUint(&buf, uint64(l.stats.Votes))
	writeUint(&buf, uint64(l.stats.Truncates))
	writeUint(&buf, uint64(l.stats.Rejected))
	writeUint(&buf, uint64(l.stats.Generation))

	start := l.logicalStartLocked()
	writeUint(&buf, uint64(len(l.entries)-start))
	for _, entry := range l.entries[start:] {
		writeUint(&buf, entry.Index)
		writeUint(&buf, entry.Term)
		writeString(&buf, entry.Payload)
	}

	body := buf.Bytes()[len(snapshotMagic):]
	checksum := crc32.ChecksumIEEE(body)
	var word [4]byte
	binary.BigEndian.PutUint32(word[:], checksum)
	buf.Write(word[:])
	return buf.Bytes(), nil
}

// Restore replaces the whole log state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. The
// restored term and snapshot point never move backwards.
func (l *FencedRaftLog) Restore(data []byte) error {
	image, err := decodeSnapshot(data)
	if err != nil {
		l.mu.Lock()
		l.stats.Rejected++
		l.mu.Unlock()
		return ErrBadSnapshot
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if image.term < l.term || image.snapIndex < l.snapIndex {
		l.stats.Rejected++
		return ErrTermRegression
	}

	entries := make([]LogEntry, len(image.entries))
	copy(entries, image.entries)
	cumulative := make([]int64, len(entries))
	var total int64
	for i, entry := range entries {
		total += int64(len(entry.Payload))
		cumulative[i] = total
	}
	ticket := image.ticket

	l.cfg = image.cfg
	l.generation = image.generation
	l.term = image.term
	l.votedFor = image.votedFor
	l.leader = image.leader
	l.entries = entries
	l.entryCum = cumulative
	l.cumBase = 0
	l.bytes = total
	l.commitIndex = image.commitIndex
	l.snapIndex = image.snapIndex
	l.snapTerm = image.snapTerm
	l.nextTicket = image.nextTicket
	l.ticket = ticket
	l.stats = image.stats
	return nil
}

const snapshotMagic = "FRLOG001"

func validFenceConfig(cfg FenceConfig) bool {
	return cfg.MaxEntries > 0 &&
		cfg.MaxBatch > 0 &&
		cfg.SnapshotChunk > 0 &&
		cfg.MaxEntryLen > 0 &&
		cfg.MaxLogBytes > 0
}

func (l *FencedRaftLog) advanceTermLocked(term uint64) {
	l.term = term
	l.votedFor = ""
	l.leader = false
}

func (l *FencedRaftLog) lastIndexLocked() uint64 {
	if len(l.entries) == 0 {
		return l.snapIndex
	}
	last := l.entries[len(l.entries)-1].Index
	if last < l.snapIndex {
		return l.snapIndex
	}
	return last
}

func (l *FencedRaftLog) logicalStartLocked() int {
	if len(l.entries) == 0 || l.snapIndex < l.entries[0].Index {
		return 0
	}
	start := l.snapIndex - l.entries[0].Index + 1
	if start > uint64(len(l.entries)) {
		return len(l.entries)
	}
	return int(start)
}

func (l *FencedRaftLog) logicalEntriesLocked() int {
	return len(l.entries) - l.logicalStartLocked()
}

func (l *FencedRaftLog) physicalBytesLocked() int64 {
	if len(l.entryCum) == 0 {
		return 0
	}
	return l.entryCum[len(l.entryCum)-1] - l.cumBase
}

func (l *FencedRaftLog) logicalBytesLocked() int64 {
	if len(l.entries) == 0 {
		return 0
	}
	physical := l.physicalBytesLocked()
	first := l.entries[0].Index
	if l.snapIndex < first {
		return physical
	}
	offset := l.snapIndex - first
	if offset >= uint64(len(l.entryCum)) {
		return 0
	}
	hidden := l.entryCum[offset] - l.cumBase
	return physical - hidden
}

func (l *FencedRaftLog) trimPrefixLocked(count int) {
	if count <= 0 {
		return
	}
	if count > len(l.entries) {
		count = len(l.entries)
	}
	base := l.entryCum[count-1]
	for i := 0; i < count; i++ {
		l.entries[i] = LogEntry{}
		l.entryCum[i] = 0
	}
	l.cumBase = base
	if count == len(l.entries) {
		l.entries = nil
		l.entryCum = nil
		return
	}
	l.entries = l.entries[count:]
	l.entryCum = l.entryCum[count:]
}

type snapshotImage struct {
	cfg         FenceConfig
	generation  uint64
	term        uint64
	votedFor    string
	leader      bool
	commitIndex uint64
	snapIndex   uint64
	snapTerm    uint64
	nextTicket  uint64
	ticket      *TruncateTicket
	stats       RaftStats
	entries     []LogEntry
}

func writeUint(buf *bytes.Buffer, value uint64) {
	var encoded [binary.MaxVarintLen64]byte
	count := binary.PutUvarint(encoded[:], value)
	buf.Write(encoded[:count])
}

func writeString(buf *bytes.Buffer, value string) {
	writeUint(buf, uint64(len(value)))
	buf.WriteString(value)
}

func writeBool(buf *bytes.Buffer, value bool) {
	if value {
		buf.WriteByte(1)
		return
	}
	buf.WriteByte(0)
}

func decodeSnapshot(data []byte) (snapshotImage, error) {
	var image snapshotImage
	if len(data) < len(snapshotMagic)+4 || string(data[:len(snapshotMagic)]) != snapshotMagic {
		return image, ErrBadSnapshot
	}
	body := data[len(snapshotMagic) : len(data)-4]
	if crc32.ChecksumIEEE(body) != binary.BigEndian.Uint32(data[len(data)-4:]) {
		return image, ErrBadSnapshot
	}

	offset := 0
	maxInt := uint64(^uint(0) >> 1)
	readConfigInt := func() (int, error) {
		value, err := readUint(body, &offset)
		if err != nil || value == 0 || value > maxInt {
			return 0, ErrBadSnapshot
		}
		return int(value), nil
	}
	maxEntries, err := readConfigInt()
	if err != nil {
		return image, err
	}
	maxBatch, err := readConfigInt()
	if err != nil {
		return image, err
	}
	snapshotChunk, err := readConfigInt()
	if err != nil {
		return image, err
	}
	maxEntryLen, err := readConfigInt()
	if err != nil {
		return image, err
	}
	maxLogBytes, err := readUint(body, &offset)
	if err != nil || maxLogBytes == 0 || maxLogBytes > uint64(^uint64(0)>>1) {
		return image, ErrBadSnapshot
	}
	image.cfg = FenceConfig{
		MaxEntries:    maxEntries,
		MaxBatch:      maxBatch,
		SnapshotChunk: snapshotChunk,
		MaxEntryLen:   maxEntryLen,
		MaxLogBytes:   int64(maxLogBytes),
	}

	if image.generation, err = readUint(body, &offset); err != nil || image.generation == 0 {
		return image, ErrBadSnapshot
	}
	if image.term, err = readUint(body, &offset); err != nil || image.term == 0 {
		return image, ErrBadSnapshot
	}
	if image.votedFor, err = readString(body, &offset); err != nil {
		return image, err
	}
	if image.leader, err = readBool(body, &offset); err != nil {
		return image, err
	}
	if image.commitIndex, err = readUint(body, &offset); err != nil {
		return image, ErrBadSnapshot
	}
	if image.snapIndex, err = readUint(body, &offset); err != nil {
		return image, ErrBadSnapshot
	}
	if image.snapTerm, err = readUint(body, &offset); err != nil {
		return image, ErrBadSnapshot
	}
	if image.nextTicket, err = readUint(body, &offset); err != nil || image.nextTicket == 0 {
		return image, ErrBadSnapshot
	}
	hasTicket, err := readBool(body, &offset)
	if err != nil {
		return image, err
	}
	if hasTicket {
		ticket := &TruncateTicket{}
		if ticket.ID, err = readString(body, &offset); err != nil || ticket.ID == "" {
			return image, ErrBadSnapshot
		}
		if ticket.From, err = readUint(body, &offset); err != nil {
			return image, ErrBadSnapshot
		}
		if ticket.Term, err = readUint(body, &offset); err != nil || ticket.Term == 0 {
			return image, ErrBadSnapshot
		}
		if ticket.LastIndex, err = readUint(body, &offset); err != nil {
			return image, ErrBadSnapshot
		}
		image.ticket = ticket
	}

	var statsEntries uint64
	if statsEntries, err = readUint(body, &offset); err != nil {
		return image, ErrBadSnapshot
	}
	_ = statsEntries
	if image.stats.Term, err = readUint(body, &offset); err != nil {
		return image, ErrBadSnapshot
	}
	if image.stats.Commit, err = readUint(body, &offset); err != nil {
		return image, ErrBadSnapshot
	}
	if image.stats.Snapshot, err = readUint(body, &offset); err != nil {
		return image, ErrBadSnapshot
	}
	var counter uint64
	if counter, err = readUint(body, &offset); err != nil || counter > uint64(^uint64(0)>>1) {
		return image, ErrBadSnapshot
	}
	image.stats.Appends = int64(counter)
	if counter, err = readUint(body, &offset); err != nil || counter > uint64(^uint64(0)>>1) {
		return image, ErrBadSnapshot
	}
	image.stats.Votes = int64(counter)
	if counter, err = readUint(body, &offset); err != nil || counter > uint64(^uint64(0)>>1) {
		return image, ErrBadSnapshot
	}
	image.stats.Truncates = int64(counter)
	if counter, err = readUint(body, &offset); err != nil || counter > uint64(^uint64(0)>>1) {
		return image, ErrBadSnapshot
	}
	image.stats.Rejected = int64(counter)
	if image.stats.Generation, err = readUint(body, &offset); err != nil {
		return image, ErrBadSnapshot
	}

	entryCount, err := readUint(body, &offset)
	if err != nil {
		return image, ErrBadSnapshot
	}
	if remaining := len(body) - offset; entryCount > uint64(remaining/3) {
		return image, ErrBadSnapshot
	}
	entries := make([]LogEntry, 0, int(entryCount))
	nextIndex := image.snapIndex + 1
	for i := uint64(0); i < entryCount; i++ {
		var entry LogEntry
		if entry.Index, err = readUint(body, &offset); err != nil {
			return image, ErrBadSnapshot
		}
		if entry.Term, err = readUint(body, &offset); err != nil {
			return image, ErrBadSnapshot
		}
		if entry.Payload, err = readString(body, &offset); err != nil {
			return image, ErrBadSnapshot
		}
		if entry.Index != nextIndex || entry.Term == 0 || entry.Term > image.term {
			return image, ErrBadSnapshot
		}
		nextIndex++
		entries = append(entries, entry)
	}
	if offset != len(body) {
		return image, ErrBadSnapshot
	}
	lastIndex := image.snapIndex + uint64(len(entries))
	if image.commitIndex < image.snapIndex || image.commitIndex > lastIndex {
		return image, ErrBadSnapshot
	}
	if image.snapIndex > 0 && (image.snapTerm == 0 || image.snapTerm > image.term) {
		return image, ErrBadSnapshot
	}
	if image.ticket != nil && image.ticket.Term > image.term {
		return image, ErrBadSnapshot
	}
	image.entries = entries
	image.stats.Entries = len(entries)
	return image, nil
}

func readUint(data []byte, offset *int) (uint64, error) {
	if *offset >= len(data) {
		return 0, ErrBadSnapshot
	}
	value, length := binary.Uvarint(data[*offset:])
	if length <= 0 {
		return 0, ErrBadSnapshot
	}
	*offset += length
	return value, nil
}

func readString(data []byte, offset *int) (string, error) {
	length, err := readUint(data, offset)
	if err != nil {
		return "", err
	}
	if length > uint64(len(data)-*offset) {
		return "", ErrBadSnapshot
	}
	start := *offset
	*offset += int(length)
	return string(data[start:*offset]), nil
}

func readBool(data []byte, offset *int) (bool, error) {
	if *offset >= len(data) {
		return false, ErrBadSnapshot
	}
	value := data[*offset]
	*offset++
	if value > 1 {
		return false, ErrBadSnapshot
	}
	return value == 1, nil
}
