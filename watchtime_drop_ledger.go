package task

import (
	"errors"
	"sync"
)

// errNotImplemented is reported by every entry point whose heartbeat ledger,
// watch-minute accumulation or reward claim is still missing.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the watch-time drop ledger.
var (
	ErrInvalidConfig     = errors.New("invalid drop config")
	ErrInvalidActivity   = errors.New("empty activity id")
	ErrInvalidHeartbeat  = errors.New("invalid heartbeat")
	ErrSessionMismatch   = errors.New("session does not match the account")
	ErrActivityEnded     = errors.New("activity already ended")
	ErrBadActivityEnd    = errors.New("activity end precedes a heartbeat")
	ErrNotEligible       = errors.New("account is not eligible")
	ErrClaimWindowClosed = errors.New("claim window closed")
	ErrBadTier           = errors.New("reward tier out of range")
	ErrBadSnapshot       = errors.New("malformed drop snapshot")
)

// DropConfig bounds one activity ledger. MaxIntervalMinutes caps the credit of
// a single heartbeat gap, ThresholdMinutes is the watch goal, ClaimWindowMinutes
// is the window that opens after the activity ends, RewardTiers is the number of
// claimable tiers and RewardPool the total number of unlockable rewards.
type DropConfig struct {
	MaxIntervalMinutes int
	ThresholdMinutes   int
	ClaimWindowMinutes int
	RewardTiers        int
	RewardPool         int
}

// Heartbeat is one viewer report. Seq must increase for the session and Minute
// is a logical timeline position, never a wall clock.
type Heartbeat struct {
	Account string
	Session string
	Seq     int
	Minute  int
}

// WatchState is the accumulated state of one account.
type WatchState struct {
	Account      string
	Session      string
	Watermark    int
	Minutes      int
	Unlocked     bool
	UnlockedAt   int
	Expired      bool
	ClaimedTiers []int
}

// ClaimResult reports one claim. A repeated claim returns the first result with
// AlreadyClaimed set.
type ClaimResult struct {
	Account        string
	Tier           int
	Granted        bool
	AlreadyClaimed bool
	RewardID       string
}

// DropStats reports ledger counters.
type DropStats struct {
	Heartbeats int
	Accepted   int
	Ignored    int
	Unlocks    int
	Claims     int
	Expired    int
}

// WatchtimeDropLedger owns the heartbeat watermarks, accumulated minutes and
// reward claims of one activity.
type WatchtimeDropLedger struct {
	activity string
	cfg      DropConfig
	mu       sync.Mutex
}

// NewWatchtimeDropLedger builds a ledger for the given activity and limits.
func NewWatchtimeDropLedger(activity string, cfg DropConfig) *WatchtimeDropLedger {
	return &WatchtimeDropLedger{activity: activity, cfg: cfg}
}

// Config returns the limits the ledger was built with.
func (l *WatchtimeDropLedger) Config() DropConfig {
	return l.cfg
}

// Activity returns the activity identifier of the ledger.
func (l *WatchtimeDropLedger) Activity() string {
	return l.activity
}

// Heartbeat records one viewer heartbeat. Duplicate and out-of-order reports are
// ignored without changing the accumulated minutes.
func (l *WatchtimeDropLedger) Heartbeat(hb Heartbeat) (WatchState, error) {
	return WatchState{}, errNotImplemented
}

// State returns the current state of one account.
func (l *WatchtimeDropLedger) State(account string) WatchState {
	return WatchState{}
}

// Minutes returns the accumulated watch minutes of one account.
func (l *WatchtimeDropLedger) Minutes(account string) int {
	return 0
}

// Eligible reports whether the account may claim at the given logical minute.
func (l *WatchtimeDropLedger) Eligible(account string, minute int) bool {
	return false
}

// Claim grants one reward tier once. Repeating the same claim returns the first
// result instead of granting twice.
func (l *WatchtimeDropLedger) Claim(account string, tier, minute int) (ClaimResult, error) {
	return ClaimResult{}, errNotImplemented
}

// ClaimedTiers returns the tiers already claimed by the account, ascending.
func (l *WatchtimeDropLedger) ClaimedTiers(account string) []int {
	return nil
}

// PoolLeft returns how many rewards the activity may still unlock.
func (l *WatchtimeDropLedger) PoolLeft() int {
	return 0
}

// EndActivity closes the activity at the given logical minute and opens the
// claim window.
func (l *WatchtimeDropLedger) EndActivity(endMinute int) error {
	return errNotImplemented
}

// Stats returns heartbeat, unlock and claim counters.
func (l *WatchtimeDropLedger) Stats() DropStats {
	return DropStats{}
}

// Snapshot exports watermarks, minutes, eligibility, claims, the pool and the
// claim window.
func (l *WatchtimeDropLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state from a snapshot.
func (l *WatchtimeDropLedger) Restore(data []byte) error {
	return errNotImplemented
}
