package task

import (
	"errors"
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
	return l.snapIndex + uint64(len(l.entries))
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
	return l.stats
}

// Entry reports one entry of the log. An index at or below the snapshot point
// is not held by the log.
func (l *FencedRaftLog) Entry(index uint64) (LogEntry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return LogEntry{}, false
}

// Entries reports at most limit entries starting at from, in ascending index
// order. The slice belongs to the caller.
func (l *FencedRaftLog) Entries(from uint64, limit int) []LogEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return nil
}

// EntryView reports every entry the log holds, in ascending index order. The
// slice belongs to the caller and never aliases the log.
func (l *FencedRaftLog) EntryView() []LogEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return nil
}

// Configure replaces the bounds without touching the term, the vote, the log
// entries or the snapshot point. Every bound must be positive. A successful
// configuration advances the generation.
func (l *FencedRaftLog) Configure(cfg FenceConfig) error {
	return ErrNotImplemented
}

// Append appends entries under one term. The payload list must not be empty,
// must not exceed the batch limit, every payload must stay within the entry
// limit and the log must have room for every entry. A term older than the
// current one is rejected without touching the log or the vote; a newer term
// first moves the fence and clears the vote. An accepted append advances the
// generation.
func (l *FencedRaftLog) Append(term uint64, payloads []string) (AppendReport, error) {
	return AppendReport{}, ErrNotImplemented
}

// Vote answers one candidate for one term. The candidate must not be empty and
// the term must not be older than the current one. A vote that was already cast
// for another candidate in the same term, or a repeated vote for the same
// candidate, is rejected. An accepted vote advances the generation.
func (l *FencedRaftLog) Vote(term uint64, candidate string) (VoteReport, error) {
	return VoteReport{}, ErrNotImplemented
}

// BecomeLeader moves the node to a strictly newer term and clears the vote. A
// term that does not move forward is rejected.
func (l *FencedRaftLog) BecomeLeader(term uint64) (LeaderReport, error) {
	return LeaderReport{}, ErrNotImplemented
}

// Commit moves the commit index forward under the current term. The index must
// lie above the committed index and at or below the last index, and the term
// must equal the current term. An accepted commit advances the generation.
func (l *FencedRaftLog) Commit(index, term uint64) (CommitReport, error) {
	return CommitReport{}, ErrNotImplemented
}

// BeginTruncate prepares a two-phase truncation that removes every entry from
// from onwards. The index must lie above the committed index and at or below
// the last index. Only one truncation may be pending, and beginning one does
// not change the log.
func (l *FencedRaftLog) BeginTruncate(from uint64) (TruncateTicket, error) {
	return TruncateTicket{}, ErrNotImplemented
}

// CommitTruncate applies the pending truncation. The term recorded at begin
// time is compared with the current term again: a term that moved after the
// truncation began rejects the whole commit, clears the ticket and leaves the
// log untouched. An accepted commit drops the entries, advances the generation
// and consumes the ticket.
func (l *FencedRaftLog) CommitTruncate() (TruncateReport, error) {
	return TruncateReport{}, ErrNotImplemented
}

// AbortTruncate drops the pending truncation without changing the log.
func (l *FencedRaftLog) AbortTruncate() error {
	return ErrNotImplemented
}

// InstallSnapshot installs a snapshot point at one index and trims the log
// prefix up to that index in chunks of at most SnapshotChunk entries per pass.
// The term must not be older than the current one, the index must lie above the
// installed snapshot point and at or below the last index. Entries whose index
// is at or below the snapshot point are no longer held by the log; a pass that
// cannot trim every prefix entry reports the rest as remaining. An accepted
// pass advances the generation.
func (l *FencedRaftLog) InstallSnapshot(index, term uint64) (InstallReport, error) {
	return InstallReport{}, ErrNotImplemented
}

// Verify reconciles the entries with the snapshot point and the commit index.
func (l *FencedRaftLog) Verify() (EntryParity, error) {
	return EntryParity{}, ErrNotImplemented
}

// Snapshot exports the whole log as opaque bytes.
func (l *FencedRaftLog) Snapshot() ([]byte, error) {
	return nil, ErrNotImplemented
}

// Restore replaces the whole log state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched. The
// restored term and snapshot point never move backwards.
func (l *FencedRaftLog) Restore(data []byte) error {
	return ErrNotImplemented
}
