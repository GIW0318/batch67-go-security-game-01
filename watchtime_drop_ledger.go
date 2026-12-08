package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"sort"
	"strconv"
	"sync"
)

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
	activity  string
	cfg       DropConfig
	mu        sync.Mutex
	accounts  map[string]*accountRecord
	poolLeft  int
	ended     bool
	endMinute int
	stats     DropStats
}

type accountRecord struct {
	account    string
	session    string
	watermark  int
	lastMinute int
	minutes    int
	unlocked   bool
	unlockedAt int
	expired    bool
	claims     map[int]string
}

// NewWatchtimeDropLedger builds a ledger for the given activity and limits.
func NewWatchtimeDropLedger(activity string, cfg DropConfig) *WatchtimeDropLedger {
	return &WatchtimeDropLedger{
		activity: activity,
		cfg:      cfg,
		accounts: make(map[string]*accountRecord),
		poolLeft: cfg.RewardPool,
	}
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
	if err := l.validate(); err != nil {
		return WatchState{}, err
	}
	if hb.Account == "" || hb.Session == "" || hb.Seq <= 0 || hb.Minute < 0 {
		return WatchState{}, ErrInvalidHeartbeat
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.ended {
		return l.stateLocked(hb.Account), ErrActivityEnded
	}

	rec := l.accounts[hb.Account]
	if rec == nil {
		rec = &accountRecord{
			account:    hb.Account,
			session:    hb.Session,
			watermark:  hb.Seq,
			lastMinute: hb.Minute,
			claims:     make(map[int]string),
		}
		l.accounts[hb.Account] = rec
		l.stats.Heartbeats++
		l.stats.Accepted++
		return l.stateLocked(hb.Account), nil
	}
	if rec.session != hb.Session {
		return l.stateLocked(hb.Account), ErrSessionMismatch
	}
	if hb.Seq <= rec.watermark || hb.Minute < rec.lastMinute {
		l.stats.Heartbeats++
		l.stats.Ignored++
		return l.stateLocked(hb.Account), nil
	}

	elapsed := hb.Minute - rec.lastMinute
	if elapsed > l.cfg.MaxIntervalMinutes {
		elapsed = l.cfg.MaxIntervalMinutes
	}
	rec.minutes = saturatingAdd(rec.minutes, elapsed)
	rec.watermark = hb.Seq
	rec.lastMinute = hb.Minute
	l.stats.Heartbeats++
	l.stats.Accepted++

	if !rec.unlocked && rec.minutes >= l.cfg.ThresholdMinutes && l.poolLeft > 0 {
		rec.unlocked = true
		rec.unlockedAt = hb.Minute
		l.poolLeft--
		l.stats.Unlocks++
	}
	return l.stateLocked(hb.Account), nil
}

// State returns the current state of one account.
func (l *WatchtimeDropLedger) State(account string) WatchState {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stateLocked(account)
}

// Minutes returns the accumulated watch minutes of one account.
func (l *WatchtimeDropLedger) Minutes(account string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	if rec := l.accounts[account]; rec != nil {
		return rec.minutes
	}
	return 0
}

// Eligible reports whether the account may claim at the given logical minute.
func (l *WatchtimeDropLedger) Eligible(account string, minute int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	rec := l.accounts[account]
	if rec == nil {
		return false
	}
	return l.eligibleLocked(rec, minute)
}

// Claim grants one reward tier once. Repeating the same claim returns the first
// result instead of granting twice.
func (l *WatchtimeDropLedger) Claim(account string, tier, minute int) (ClaimResult, error) {
	if err := l.validate(); err != nil {
		return ClaimResult{}, err
	}
	if tier <= 0 || tier > l.cfg.RewardTiers {
		return ClaimResult{Account: account, Tier: tier}, ErrBadTier
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	rec := l.accounts[account]
	if rec == nil || !rec.unlocked {
		return ClaimResult{Account: account, Tier: tier}, ErrNotEligible
	}
	if rewardID, ok := rec.claims[tier]; ok {
		return ClaimResult{
			Account:        account,
			Tier:           tier,
			Granted:        true,
			AlreadyClaimed: true,
			RewardID:       rewardID,
		}, nil
	}
	if minute < 0 {
		return ClaimResult{Account: account, Tier: tier}, ErrNotEligible
	}
	if l.ended && minute > l.claimDeadlineLocked() {
		l.expireLocked(rec)
		return ClaimResult{Account: account, Tier: tier}, ErrClaimWindowClosed
	}

	rewardID := makeRewardID(l.activity, account, tier)
	rec.claims[tier] = rewardID
	l.stats.Claims++
	return ClaimResult{
		Account:  account,
		Tier:     tier,
		Granted:  true,
		RewardID: rewardID,
	}, nil
}

// ClaimedTiers returns the tiers already claimed by the account, ascending.
func (l *WatchtimeDropLedger) ClaimedTiers(account string) []int {
	l.mu.Lock()
	defer l.mu.Unlock()
	rec := l.accounts[account]
	if rec == nil || len(rec.claims) == 0 {
		return nil
	}
	tiers := make([]int, 0, len(rec.claims))
	for tier := range rec.claims {
		tiers = append(tiers, tier)
	}
	sort.Ints(tiers)
	return tiers
}

// PoolLeft returns how many rewards the activity may still unlock.
func (l *WatchtimeDropLedger) PoolLeft() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.poolLeft
}

// EndActivity closes the activity at the given logical minute and opens the
// claim window.
func (l *WatchtimeDropLedger) EndActivity(endMinute int) error {
	if err := l.validate(); err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.ended {
		return ErrActivityEnded
	}
	if endMinute < 0 {
		return ErrBadActivityEnd
	}
	for _, rec := range l.accounts {
		if rec.lastMinute > endMinute {
			return ErrBadActivityEnd
		}
	}
	l.ended = true
	l.endMinute = endMinute
	return nil
}

// Stats returns heartbeat, unlock and claim counters.
func (l *WatchtimeDropLedger) Stats() DropStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

// Snapshot exports watermarks, minutes, eligibility, claims, the pool and the
// claim window.
func (l *WatchtimeDropLedger) Snapshot() ([]byte, error) {
	if err := l.validate(); err != nil {
		return nil, err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	accounts := make([]snapshotAccount, 0, len(l.accounts))
	for _, rec := range l.accounts {
		claims := make([]snapshotClaim, 0, len(rec.claims))
		for tier, rewardID := range rec.claims {
			claims = append(claims, snapshotClaim{Tier: tier, RewardID: rewardID})
		}
		sort.Slice(claims, func(i, j int) bool { return claims[i].Tier < claims[j].Tier })
		accounts = append(accounts, snapshotAccount{
			Account:    rec.account,
			Session:    rec.session,
			Watermark:  rec.watermark,
			LastMinute: rec.lastMinute,
			Minutes:    rec.minutes,
			Unlocked:   rec.unlocked,
			UnlockedAt: rec.unlockedAt,
			Expired:    rec.expired,
			Claims:     claims,
		})
	}
	sort.Slice(accounts, func(i, j int) bool { return accounts[i].Account < accounts[j].Account })

	snap := snapshot{
		Version:   1,
		Activity:  l.activity,
		Config:    l.cfg,
		Accounts:  accounts,
		PoolLeft:  l.poolLeft,
		Ended:     l.ended,
		EndMinute: l.endMinute,
		Stats:     l.stats,
	}
	return json.Marshal(snap)
}

// Restore replaces the whole ledger state from a snapshot.
func (l *WatchtimeDropLedger) Restore(data []byte) error {
	if err := validateJSONStructure(data); err != nil {
		return ErrBadSnapshot
	}
	var snap snapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snap); err != nil {
		return ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(&snap, l.activity, l.cfg); err != nil {
		return ErrBadSnapshot
	}

	accounts := make(map[string]*accountRecord, len(snap.Accounts))
	for _, account := range snap.Accounts {
		rec := &accountRecord{
			account:    account.Account,
			session:    account.Session,
			watermark:  account.Watermark,
			lastMinute: account.LastMinute,
			minutes:    account.Minutes,
			unlocked:   account.Unlocked,
			unlockedAt: account.UnlockedAt,
			expired:    account.Expired,
			claims:     make(map[int]string, len(account.Claims)),
		}
		for _, claim := range account.Claims {
			rec.claims[claim.Tier] = claim.RewardID
		}
		accounts[account.Account] = rec
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.accounts = accounts
	l.poolLeft = snap.PoolLeft
	l.ended = snap.Ended
	l.endMinute = snap.EndMinute
	l.stats = snap.Stats
	return nil
}

type snapshot struct {
	Version   int               `json:"version"`
	Activity  string            `json:"activity"`
	Config    DropConfig        `json:"config"`
	Accounts  []snapshotAccount `json:"accounts"`
	PoolLeft  int               `json:"pool_left"`
	Ended     bool              `json:"ended"`
	EndMinute int               `json:"end_minute"`
	Stats     DropStats         `json:"stats"`
}

type snapshotAccount struct {
	Account    string          `json:"account"`
	Session    string          `json:"session"`
	Watermark  int             `json:"watermark"`
	LastMinute int             `json:"last_minute"`
	Minutes    int             `json:"minutes"`
	Unlocked   bool            `json:"unlocked"`
	UnlockedAt int             `json:"unlocked_at"`
	Expired    bool            `json:"expired"`
	Claims     []snapshotClaim `json:"claims"`
}

type snapshotClaim struct {
	Tier     int    `json:"tier"`
	RewardID string `json:"reward_id"`
}

func (l *WatchtimeDropLedger) validate() error {
	if l.activity == "" {
		return ErrInvalidActivity
	}
	if l.cfg.MaxIntervalMinutes <= 0 ||
		l.cfg.ThresholdMinutes <= 0 ||
		l.cfg.ClaimWindowMinutes <= 0 ||
		l.cfg.RewardTiers <= 0 ||
		l.cfg.RewardTiers > 8 ||
		l.cfg.RewardPool <= 0 {
		return ErrInvalidConfig
	}
	return nil
}

func (l *WatchtimeDropLedger) stateLocked(account string) WatchState {
	rec := l.accounts[account]
	if rec == nil {
		return WatchState{}
	}
	state := WatchState{
		Account:    rec.account,
		Session:    rec.session,
		Watermark:  rec.watermark,
		Minutes:    rec.minutes,
		Unlocked:   rec.unlocked,
		UnlockedAt: rec.unlockedAt,
		Expired:    rec.expired,
	}
	if len(rec.claims) != 0 {
		state.ClaimedTiers = make([]int, 0, len(rec.claims))
		for tier := range rec.claims {
			state.ClaimedTiers = append(state.ClaimedTiers, tier)
		}
		sort.Ints(state.ClaimedTiers)
	}
	return state
}

func (l *WatchtimeDropLedger) eligibleLocked(rec *accountRecord, minute int) bool {
	if !rec.unlocked || minute < 0 {
		return false
	}
	if l.ended && minute > l.claimDeadlineLocked() {
		l.expireLocked(rec)
		return false
	}
	return true
}

func (l *WatchtimeDropLedger) expireLocked(rec *accountRecord) {
	if rec.unlocked && !rec.expired {
		rec.expired = true
		l.stats.Expired++
	}
}

func (l *WatchtimeDropLedger) claimDeadlineLocked() int {
	if l.endMinute > math.MaxInt-l.cfg.ClaimWindowMinutes {
		return math.MaxInt
	}
	return l.endMinute + l.cfg.ClaimWindowMinutes
}

func saturatingAdd(a, b int) int {
	if b > 0 && a > math.MaxInt-b {
		return math.MaxInt
	}
	return a + b
}

func makeRewardID(activity, account string, tier int) string {
	sum := sha256.Sum256([]byte(activity + "\x00" + account + "\x00" + strconv.Itoa(tier)))
	return hex.EncodeToString(sum[:])
}

func validateSnapshot(snap *snapshot, activity string, cfg DropConfig) error {
	if snap.Version != 1 || snap.Activity != activity || snap.Config != cfg {
		return ErrBadSnapshot
	}
	if snap.PoolLeft < 0 || snap.PoolLeft > cfg.RewardPool {
		return ErrBadSnapshot
	}
	if snap.Ended {
		if snap.EndMinute < 0 {
			return ErrBadSnapshot
		}
	} else if snap.EndMinute != 0 {
		return ErrBadSnapshot
	}
	if snap.Stats.Heartbeats < 0 || snap.Stats.Accepted < 0 || snap.Stats.Ignored < 0 ||
		snap.Stats.Unlocks < 0 || snap.Stats.Claims < 0 || snap.Stats.Expired < 0 {
		return ErrBadSnapshot
	}
	if snap.Stats.Heartbeats != snap.Stats.Accepted+snap.Stats.Ignored {
		return ErrBadSnapshot
	}
	if snap.Stats.Accepted < len(snap.Accounts) {
		return ErrBadSnapshot
	}

	seenAccounts := make(map[string]struct{}, len(snap.Accounts))
	seenRewardIDs := make(map[string]struct{})
	unlockedCount := 0
	claimCount := 0
	expiredCount := 0
	for _, account := range snap.Accounts {
		if account.Account == "" || account.Session == "" || account.Watermark <= 0 ||
			account.LastMinute < 0 || account.Minutes < 0 || account.Minutes > account.LastMinute {
			return ErrBadSnapshot
		}
		if _, exists := seenAccounts[account.Account]; exists {
			return ErrBadSnapshot
		}
		seenAccounts[account.Account] = struct{}{}
		if snap.Ended && account.LastMinute > snap.EndMinute {
			return ErrBadSnapshot
		}
		if account.Unlocked {
			unlockedCount++
			if account.UnlockedAt < 0 || account.UnlockedAt > account.LastMinute {
				return ErrBadSnapshot
			}
		} else if account.UnlockedAt != 0 || len(account.Claims) != 0 {
			return ErrBadSnapshot
		}
		if account.Expired {
			if !account.Unlocked || !snap.Ended {
				return ErrBadSnapshot
			}
			expiredCount++
		}
		seenTiers := make(map[int]struct{}, len(account.Claims))
		for _, claim := range account.Claims {
			if claim.Tier <= 0 || claim.Tier > cfg.RewardTiers || claim.RewardID == "" {
				return ErrBadSnapshot
			}
			if claim.RewardID != makeRewardID(snap.Activity, account.Account, claim.Tier) {
				return ErrBadSnapshot
			}
			if _, exists := seenTiers[claim.Tier]; exists {
				return ErrBadSnapshot
			}
			if _, exists := seenRewardIDs[claim.RewardID]; exists {
				return ErrBadSnapshot
			}
			seenTiers[claim.Tier] = struct{}{}
			seenRewardIDs[claim.RewardID] = struct{}{}
			claimCount++
		}
	}
	if cfg.RewardPool-unlockedCount != snap.PoolLeft ||
		snap.Stats.Unlocks != unlockedCount ||
		snap.Stats.Claims != claimCount ||
		snap.Stats.Expired != expiredCount {
		return ErrBadSnapshot
	}
	return nil
}

func validateJSONStructure(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := scanJSONValue(decoder); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return ErrBadSnapshot
	}
	return nil
}

func scanJSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}

	switch delim {
	case '{':
		keys := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return ErrBadSnapshot
			}
			if _, exists := keys[key]; exists {
				return ErrBadSnapshot
			}
			keys[key] = struct{}{}
			if err := scanJSONValue(decoder); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim('}') {
			return ErrBadSnapshot
		}
	case '[':
		for decoder.More() {
			if err := scanJSONValue(decoder); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim(']') {
			return ErrBadSnapshot
		}
	default:
		return ErrBadSnapshot
	}
	return nil
}
