package task

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
)

// Errors reported while registering keys, starting ranging sessions and
// moving the gate state through snapshots.
var (
	ErrInvalidRequest    = errors.New("invalid ranging request")
	ErrKeyExists         = errors.New("key already registered")
	ErrKeyNotFound       = errors.New("key not registered")
	ErrChallengeNotFound = errors.New("challenge not found")
	ErrChallengeUsed     = errors.New("challenge already used")
	ErrChallengeBudget   = errors.New("challenge budget exhausted")
	ErrDoorBusy          = errors.New("door unlock lease is active")
	ErrInvalidConfig     = errors.New("invalid gate configuration")
	ErrBadSnapshot       = errors.New("malformed gate snapshot")
)

const (
	gateSnapshotVersion          = 1
	maxClaimedProcessingNS int64 = 300000
)

// DistanceConfig carries the timing limits, the calibration budget, the
// failure threshold and the door lease.
type DistanceConfig struct {
	SpeedOfLightMperNS float64
	MaxDistanceM       float64
	MinFlightNS        int64
	DriftBudgetNS      float64
	MaxFailures        int
	CooldownSeconds    int64
	CooldownAttempts   int
	UnlockHoldSeconds  int64
	MaxChallenges      int
	MaxOffsetNS        float64
}

// KeyCalibration is the calibration and failure state of one key.
type KeyCalibration struct {
	KeyID         string
	OffsetNS      float64
	DriftNS       float64
	DriftBudgetNS float64
	Failures      int
	CooldownUntil int64
	CooldownUsed  int
	Ranges        int
	Unlocks       int
}

// RangeChallenge is one one-time challenge issued to a key for a door.
type RangeChallenge struct {
	ID     string
	Door   string
	KeyID  string
	SentNS int64
	Used   bool
}

// RangeResponse is the key reply to a challenge.
type RangeResponse struct {
	ChallengeID         string
	KeyID               string
	Door                string
	ReplyNS             int64
	ClaimedProcessingNS int64
	SignatureOK         bool
}

// RangeResult is the distance bounding verdict of one response.
type RangeResult struct {
	Allowed             bool
	Door                string
	DistanceM           float64
	FlightNS            int64
	Reason              string
	CalibrationRequired bool
	Cooldown            bool
}

// UnlockRecord pairs an unlock decision with the measured distance.
type UnlockRecord struct {
	Door      string
	KeyID     string
	AtNS      int64
	DistanceM float64
}

// DistanceStats reports the accumulated counters of the gate.
type DistanceStats struct {
	Keys         int
	Challenges   int
	Ranges       int
	Unlocked     int
	Denied       int
	Replays      int
	CooldownHits int
	Calibrations int
}

// UwbDistanceBoundingGate owns the key calibrations, the pending challenges
// and the door unlock leases.
type UwbDistanceBoundingGate struct {
	cfg   DistanceConfig
	cfgOK bool

	mu                sync.Mutex
	now               int64
	keys              map[string]*KeyCalibration
	challenges        map[string]RangeChallenge
	usedChallenges    map[challengeDigest]struct{}
	pendingChallenges int
	doorLeases        map[string]int64
	unlocks           []UnlockRecord
	lastUnlock        map[string]UnlockRecord
	stats             DistanceStats
	nextChallengeID   uint64
}

type gateSnapshot struct {
	Version         int                       `json:"version"`
	Now             int64                     `json:"now"`
	NextChallengeID uint64                    `json:"next_challenge_id"`
	Keys            map[string]KeyCalibration `json:"keys"`
	Challenges      map[string]RangeChallenge `json:"challenges"`
	UsedChallenges  [][]byte                  `json:"used_challenges"`
	DoorLeases      map[string]int64          `json:"door_leases"`
	Unlocks         []UnlockRecord            `json:"unlocks"`
	Stats           DistanceStats             `json:"stats"`
}

type challengeDigest [sha256.Size]byte

// NewUwbDistanceBoundingGate builds an empty gate with the given limits.
func NewUwbDistanceBoundingGate(cfg DistanceConfig) *UwbDistanceBoundingGate {
	return &UwbDistanceBoundingGate{
		cfg:            cfg,
		cfgOK:          validDistanceConfig(cfg),
		keys:           make(map[string]*KeyCalibration),
		challenges:     make(map[string]RangeChallenge),
		usedChallenges: make(map[challengeDigest]struct{}),
		doorLeases:     make(map[string]int64),
		lastUnlock:     make(map[string]UnlockRecord),
	}
}

// Config returns the limits the gate was built with.
func (g *UwbDistanceBoundingGate) Config() DistanceConfig {
	return g.cfg
}

// SetNow moves the logical clock measured in nanoseconds.
func (g *UwbDistanceBoundingGate) SetNow(nowNS int64) {
	g.mu.Lock()
	g.now = nowNS
	g.mu.Unlock()
}

// Now returns the logical clock of the gate.
func (g *UwbDistanceBoundingGate) Now() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now
}

// RegisterKey adds one key with its calibration offset and observed drift.
func (g *UwbDistanceBoundingGate) RegisterKey(keyID string, offsetNS, driftNS float64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !g.cfgOK {
		return ErrInvalidConfig
	}
	if strings.TrimSpace(keyID) == "" || !validOffset(offsetNS, g.cfg.MaxOffsetNS) || !finite(driftNS) {
		return ErrInvalidRequest
	}
	g.ensureMaps()
	if _, ok := g.keys[keyID]; ok {
		return ErrKeyExists
	}
	g.keys[keyID] = &KeyCalibration{
		KeyID:         keyID,
		OffsetNS:      offsetNS,
		DriftNS:       driftNS,
		DriftBudgetNS: g.cfg.DriftBudgetNS,
	}
	return nil
}

// CalibrateKey replaces the calibration offset of a registered key.
func (g *UwbDistanceBoundingGate) CalibrateKey(keyID string, offsetNS float64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !g.cfgOK {
		return ErrInvalidConfig
	}
	if strings.TrimSpace(keyID) == "" || !validOffset(offsetNS, g.cfg.MaxOffsetNS) {
		return ErrInvalidRequest
	}
	state, ok := g.keys[keyID]
	if !ok {
		return ErrKeyNotFound
	}
	state.OffsetNS = offsetNS
	state.DriftNS = 0
	state.DriftBudgetNS = g.cfg.DriftBudgetNS
	state.Failures = 0
	state.CooldownUntil = 0
	state.CooldownUsed = 0
	g.stats.Calibrations++
	return nil
}

// BeginChallenge issues a one-time challenge for a door and key.
func (g *UwbDistanceBoundingGate) BeginChallenge(door, keyID string) (RangeChallenge, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !g.cfgOK {
		return RangeChallenge{}, ErrInvalidConfig
	}
	if strings.TrimSpace(door) == "" || strings.TrimSpace(keyID) == "" {
		return RangeChallenge{}, ErrInvalidRequest
	}
	if _, ok := g.keys[keyID]; !ok {
		return RangeChallenge{}, ErrKeyNotFound
	}
	if g.pendingChallenges >= g.cfg.MaxChallenges {
		return RangeChallenge{}, ErrChallengeBudget
	}
	g.ensureMaps()

	challenge := RangeChallenge{
		Door:   door,
		KeyID:  keyID,
		SentNS: g.now,
		Used:   false,
	}
	for {
		g.nextChallengeID++
		challenge.ID = "challenge-" + strconv.FormatUint(g.nextChallengeID, 10)
		_, pending := g.challenges[challenge.ID]
		_, used := g.usedChallenges[digestChallenge(challenge.ID)]
		if !pending && !used {
			break
		}
	}
	g.challenges[challenge.ID] = challenge
	g.pendingChallenges++
	g.stats.Challenges++
	return challenge, nil
}

// SubmitResponse evaluates the key reply and decides whether the door unlocks.
func (g *UwbDistanceBoundingGate) SubmitResponse(resp RangeResponse) (RangeResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !g.cfgOK {
		return RangeResult{}, ErrInvalidConfig
	}
	if strings.TrimSpace(resp.ChallengeID) == "" || strings.TrimSpace(resp.KeyID) == "" || strings.TrimSpace(resp.Door) == "" {
		return RangeResult{}, ErrInvalidRequest
	}
	if len(resp.ChallengeID) > 256 {
		return RangeResult{}, ErrInvalidRequest
	}
	challenge, ok := g.challenges[resp.ChallengeID]
	if !ok {
		if _, used := g.usedChallenges[digestChallenge(resp.ChallengeID)]; used {
			g.stats.Replays++
			g.stats.Denied++
			return RangeResult{Reason: "replay"}, ErrChallengeUsed
		}
		return RangeResult{}, ErrChallengeNotFound
	}
	if challenge.Used {
		g.stats.Replays++
		g.stats.Denied++
		return RangeResult{Door: challenge.Door, Reason: "replay"}, ErrChallengeUsed
	}
	if resp.KeyID != challenge.KeyID || resp.Door != challenge.Door {
		return RangeResult{}, ErrInvalidRequest
	}
	key, ok := g.keys[challenge.KeyID]
	if !ok {
		return RangeResult{}, ErrKeyNotFound
	}

	delete(g.challenges, challenge.ID)
	g.usedChallenges[digestChallenge(challenge.ID)] = struct{}{}
	if g.pendingChallenges > 0 {
		g.pendingChallenges--
	}

	inCooldownGrace := false
	if key.CooldownUntil != 0 && g.now < key.CooldownUntil {
		if key.Failures >= g.cfg.MaxFailures && key.CooldownUsed >= g.cfg.CooldownAttempts {
			g.stats.CooldownHits++
			g.stats.Denied++
			return RangeResult{Door: challenge.Door, Reason: "cooldown", Cooldown: true}, nil
		}
		inCooldownGrace = true
		if key.Failures >= g.cfg.MaxFailures {
			key.CooldownUsed++
		}
	} else if key.CooldownUntil != 0 {
		key.Failures = 0
		key.CooldownUntil = 0
		key.CooldownUsed = 0
	}

	if !resp.SignatureOK {
		return g.deny(challenge.Door, key, "signature", 0, 0, false, inCooldownGrace), nil
	}
	if math.Abs(key.DriftNS) > g.cfg.DriftBudgetNS {
		return g.deny(challenge.Door, key, "calibration-drift", 0, 0, true, inCooldownGrace), nil
	}

	flightNS, distanceM, reason := g.measure(challenge.SentNS, resp.ReplyNS, resp.ClaimedProcessingNS, key.OffsetNS)
	if reason != "" {
		farAway := reason == "too-far"
		if farAway || distanceM > 0 {
			return g.deny(challenge.Door, key, reason, distanceM, flightNS, false, inCooldownGrace), nil
		}
		return g.deny(challenge.Door, key, reason, 0, flightNS, false, inCooldownGrace), nil
	}

	if until, leased := g.doorLeases[challenge.Door]; leased && g.now < until {
		return RangeResult{
			Door:      challenge.Door,
			DistanceM: distanceM,
			FlightNS:  flightNS,
			Reason:    "door-busy",
			Cooldown:  inCooldownGrace,
		}, ErrDoorBusy
	}
	if until, leased := g.doorLeases[challenge.Door]; leased && g.now >= until {
		delete(g.doorLeases, challenge.Door)
	}

	key.Ranges++
	key.Unlocks++
	key.Failures = 0
	key.CooldownUntil = 0
	key.CooldownUsed = 0
	g.stats.Ranges++
	g.stats.Unlocked++
	g.doorLeases[challenge.Door] = saturatingAdd(g.now, g.cfg.UnlockHoldSeconds)
	record := UnlockRecord{
		Door:      challenge.Door,
		KeyID:     challenge.KeyID,
		AtNS:      g.now,
		DistanceM: distanceM,
	}
	g.unlocks = append(g.unlocks, record)
	g.lastUnlock[challenge.Door] = record
	return RangeResult{
		Allowed:   true,
		Door:      challenge.Door,
		DistanceM: distanceM,
		FlightNS:  flightNS,
		Reason:    "allowed",
		Cooldown:  inCooldownGrace,
	}, nil
}

// KeyState returns the calibration and failure state of one key.
func (g *UwbDistanceBoundingGate) KeyState(keyID string) (KeyCalibration, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	state, ok := g.keys[keyID]
	if !ok {
		return KeyCalibration{}, false
	}
	return *state, true
}

// UnlockRecordFor returns the last unlock record of one door.
func (g *UwbDistanceBoundingGate) UnlockRecordFor(door string) (UnlockRecord, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	record, ok := g.lastUnlock[door]
	return record, ok
}

// Unlocks returns every unlock record in decision order.
func (g *UwbDistanceBoundingGate) Unlocks() []UnlockRecord {
	g.mu.Lock()
	defer g.mu.Unlock()
	records := make([]UnlockRecord, len(g.unlocks))
	copy(records, g.unlocks)
	return records
}

// Stats reports the accumulated counters.
func (g *UwbDistanceBoundingGate) Stats() DistanceStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	stats := g.stats
	stats.Keys = len(g.keys)
	return stats
}

// Snapshot exports the key states, pending challenges and door leases.
func (g *UwbDistanceBoundingGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !g.cfgOK {
		return nil, ErrInvalidConfig
	}
	snapshot := gateSnapshot{
		Version:         gateSnapshotVersion,
		Now:             g.now,
		NextChallengeID: g.nextChallengeID,
		Keys:            make(map[string]KeyCalibration, len(g.keys)),
		Challenges:      make(map[string]RangeChallenge, len(g.challenges)),
		UsedChallenges:  make([][]byte, 0, len(g.usedChallenges)),
		DoorLeases:      make(map[string]int64, len(g.doorLeases)),
		Unlocks:         make([]UnlockRecord, len(g.unlocks)),
		Stats:           g.stats,
	}
	for id, state := range g.keys {
		snapshot.Keys[id] = *state
	}
	for id, challenge := range g.challenges {
		snapshot.Challenges[id] = challenge
	}
	for digest := range g.usedChallenges {
		value := make([]byte, sha256.Size)
		copy(value, digest[:])
		snapshot.UsedChallenges = append(snapshot.UsedChallenges, value)
	}
	for door, until := range g.doorLeases {
		snapshot.DoorLeases[door] = until
	}
	copy(snapshot.Unlocks, g.unlocks)
	snapshot.Stats.Keys = len(g.keys)
	return json.Marshal(snapshot)
}

// Restore replaces the whole gate state from a snapshot.
func (g *UwbDistanceBoundingGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var snapshot gateSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return ErrBadSnapshot
	}
	if snapshot.Version != gateSnapshotVersion {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.cfgOK {
		return ErrInvalidConfig
	}
	if err := validateSnapshotState(&snapshot, g.cfg); err != nil {
		return ErrBadSnapshot
	}

	keys := make(map[string]*KeyCalibration, len(snapshot.Keys))
	for id, state := range snapshot.Keys {
		copyState := state
		copyState.KeyID = id
		copyState.DriftBudgetNS = g.cfg.DriftBudgetNS
		keys[id] = &copyState
	}
	challenges := make(map[string]RangeChallenge, len(snapshot.Challenges))
	pending := 0
	for id, challenge := range snapshot.Challenges {
		copyChallenge := challenge
		copyChallenge.ID = id
		challenges[id] = copyChallenge
		if !copyChallenge.Used {
			pending++
		}
	}
	usedChallenges := make(map[challengeDigest]struct{}, len(snapshot.UsedChallenges))
	for _, value := range snapshot.UsedChallenges {
		var digest challengeDigest
		copy(digest[:], value)
		usedChallenges[digest] = struct{}{}
	}
	doorLeases := make(map[string]int64, len(snapshot.DoorLeases))
	for door, until := range snapshot.DoorLeases {
		doorLeases[door] = until
	}
	unlocks := make([]UnlockRecord, len(snapshot.Unlocks))
	lastUnlock := make(map[string]UnlockRecord, len(snapshot.Unlocks))
	for i, record := range snapshot.Unlocks {
		unlocks[i] = record
		lastUnlock[record.Door] = record
	}
	stats := snapshot.Stats
	stats.Keys = len(keys)

	g.now = snapshot.Now
	g.nextChallengeID = snapshot.NextChallengeID
	g.keys = keys
	g.challenges = challenges
	g.usedChallenges = usedChallenges
	g.pendingChallenges = pending
	g.doorLeases = doorLeases
	g.unlocks = unlocks
	g.lastUnlock = lastUnlock
	g.stats = stats
	return nil
}

func (g *UwbDistanceBoundingGate) measure(sentNS, replyNS, claimedNS int64, offsetNS float64) (int64, float64, string) {
	if claimedNS < 0 || claimedNS > maxClaimedProcessingNS || replyNS < sentNS {
		return 0, 0, "invalid-timing"
	}
	roundTrip := uint64(replyNS) - uint64(sentNS)
	if roundTrip > math.MaxInt64 {
		return 0, 0, "invalid-timing"
	}
	if claimedNS > int64(roundTrip) {
		return 0, 0, "invalid-timing"
	}
	flightNSFloat := float64(int64(roundTrip)-claimedNS) - offsetNS
	if !finite(flightNSFloat) || flightNSFloat < math.MinInt64 || flightNSFloat > math.MaxInt64 {
		return 0, 0, "invalid-timing"
	}
	flightNS := int64(math.Round(flightNSFloat))
	if flightNSFloat < 0 {
		return flightNS, flightNSFloat * g.cfg.SpeedOfLightMperNS, "invalid-timing"
	}
	if flightNSFloat < float64(g.cfg.MinFlightNS) {
		return flightNS, flightNSFloat * g.cfg.SpeedOfLightMperNS, "too-close"
	}
	distanceM := flightNSFloat * g.cfg.SpeedOfLightMperNS
	if !finite(distanceM) {
		return flightNS, 0, "invalid-timing"
	}
	if distanceM > g.cfg.MaxDistanceM {
		return flightNS, distanceM, "too-far"
	}
	return flightNS, distanceM, ""
}

func (g *UwbDistanceBoundingGate) deny(door string, key *KeyCalibration, reason string, distanceM float64, flightNS int64, calibrationRequired, inCooldownGrace bool) RangeResult {
	key.Ranges++
	g.stats.Ranges++
	g.stats.Denied++

	cooldown := inCooldownGrace
	if key.Failures < g.cfg.MaxFailures {
		key.Failures++
		if key.Failures >= g.cfg.MaxFailures {
			key.CooldownUntil = saturatingAdd(g.now, g.cfg.CooldownSeconds)
			key.CooldownUsed = 0
			cooldown = true
		}
	} else if key.CooldownUntil != 0 && g.now < key.CooldownUntil {
		cooldown = true
	}

	return RangeResult{
		Allowed:             false,
		Door:                door,
		DistanceM:           distanceM,
		FlightNS:            flightNS,
		Reason:              reason,
		CalibrationRequired: calibrationRequired,
		Cooldown:            cooldown,
	}
}

func (g *UwbDistanceBoundingGate) ensureMaps() {
	if g.keys == nil {
		g.keys = make(map[string]*KeyCalibration)
	}
	if g.challenges == nil {
		g.challenges = make(map[string]RangeChallenge)
	}
	if g.usedChallenges == nil {
		g.usedChallenges = make(map[challengeDigest]struct{})
	}
	if g.doorLeases == nil {
		g.doorLeases = make(map[string]int64)
	}
	if g.lastUnlock == nil {
		g.lastUnlock = make(map[string]UnlockRecord)
	}
}

func validDistanceConfig(cfg DistanceConfig) bool {
	return finite(cfg.SpeedOfLightMperNS) && cfg.SpeedOfLightMperNS > 0 &&
		finite(cfg.MaxDistanceM) && cfg.MaxDistanceM > 0 &&
		cfg.MinFlightNS >= 0 &&
		finite(cfg.DriftBudgetNS) && cfg.DriftBudgetNS >= 0 &&
		cfg.MaxFailures > 0 &&
		cfg.CooldownSeconds >= 0 &&
		cfg.CooldownAttempts >= 0 &&
		cfg.UnlockHoldSeconds > 0 &&
		cfg.MaxChallenges > 0 &&
		finite(cfg.MaxOffsetNS) && cfg.MaxOffsetNS >= 0
}

func validOffset(offsetNS, maxOffsetNS float64) bool {
	return finite(offsetNS) && math.Abs(offsetNS) <= maxOffsetNS
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func saturatingAdd(base, delta int64) int64 {
	if delta > 0 && base > math.MaxInt64-delta {
		return math.MaxInt64
	}
	if delta < 0 && base < math.MinInt64-delta {
		return math.MinInt64
	}
	return base + delta
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err == io.EOF {
		return nil
	} else if err != nil {
		return err
	}
	return errors.New("trailing snapshot data")
}

func digestChallenge(id string) challengeDigest {
	return challengeDigest(sha256.Sum256([]byte(id)))
}

func validateSnapshotState(snapshot *gateSnapshot, cfg DistanceConfig) error {
	if snapshot.Stats.Keys < 0 || snapshot.Stats.Challenges < 0 || snapshot.Stats.Ranges < 0 || snapshot.Stats.Unlocked < 0 ||
		snapshot.Stats.Denied < 0 || snapshot.Stats.Replays < 0 || snapshot.Stats.CooldownHits < 0 ||
		snapshot.Stats.Calibrations < 0 {
		return ErrBadSnapshot
	}
	for id, state := range snapshot.Keys {
		if strings.TrimSpace(id) == "" || state.KeyID != id || !finite(state.OffsetNS) || !validOffset(state.OffsetNS, cfg.MaxOffsetNS) ||
			!finite(state.DriftNS) || !finite(state.DriftBudgetNS) || state.DriftBudgetNS < 0 ||
			state.Failures < 0 || state.CooldownUsed < 0 || state.Ranges < 0 || state.Unlocks < 0 {
			return ErrBadSnapshot
		}
	}
	pending := 0
	for id, challenge := range snapshot.Challenges {
		if strings.TrimSpace(id) == "" || challenge.ID != id || strings.TrimSpace(challenge.Door) == "" || strings.TrimSpace(challenge.KeyID) == "" {
			return ErrBadSnapshot
		}
		if _, ok := snapshot.Keys[challenge.KeyID]; !ok {
			return ErrBadSnapshot
		}
		if challenge.Used {
			return ErrBadSnapshot
		}
		if !challenge.Used {
			pending++
		}
	}
	if pending > cfg.MaxChallenges {
		return ErrBadSnapshot
	}
	seenUsed := make(map[challengeDigest]struct{}, len(snapshot.UsedChallenges))
	for _, value := range snapshot.UsedChallenges {
		if len(value) != sha256.Size {
			return ErrBadSnapshot
		}
		var digest challengeDigest
		copy(digest[:], value)
		if _, duplicate := seenUsed[digest]; duplicate {
			return ErrBadSnapshot
		}
		seenUsed[digest] = struct{}{}
	}
	for door, until := range snapshot.DoorLeases {
		if strings.TrimSpace(door) == "" {
			return ErrBadSnapshot
		}
		_ = until
	}
	for _, record := range snapshot.Unlocks {
		if strings.TrimSpace(record.Door) == "" || strings.TrimSpace(record.KeyID) == "" ||
			!finite(record.DistanceM) || record.DistanceM < 0 {
			return ErrBadSnapshot
		}
		if _, ok := snapshot.Keys[record.KeyID]; !ok {
			return ErrBadSnapshot
		}
	}
	return nil
}
