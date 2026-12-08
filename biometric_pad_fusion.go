package task

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while running a presentation attack detection session.
var (
	ErrInvalidRequest      = errors.New("invalid request")
	ErrDeviceFrozen        = errors.New("device frozen for this authentication path")
	ErrSessionNotFound     = errors.New("session not found")
	ErrSessionExpired      = errors.New("session lifetime exhausted")
	ErrSessionClosed       = errors.New("session already retired")
	ErrFrameOrder          = errors.New("frame does not match the challenge sequence")
	ErrFrameBudget         = errors.New("frame budget exhausted")
	ErrFrameTiming         = errors.New("frame timing outside the allowed gap")
	ErrFramesIncomplete    = errors.New("challenge frames are not complete")
	ErrAlreadyEvaluated    = errors.New("session conclusion already committed")
	ErrQualityInsufficient = errors.New("capture quality below the floor")
	ErrLivenessRejected    = errors.New("presentation attack score below the threshold")
	ErrLivenessRequired    = errors.New("liveness conclusion missing for this session")
	ErrMatchRejected       = errors.New("template comparison below the threshold")
	ErrFusionBudget        = errors.New("fusion score budget exhausted")
	ErrStateViolation      = errors.New("session state does not allow this operation")
	ErrBadSnapshot         = errors.New("malformed session snapshot")
)

const (
	challengeStepCount = 3
	hardMaxFrames      = 32
	snapshotVersion    = 1

	defaultLivenessThreshold = 60
	defaultMatchThreshold    = 60
	defaultMinQuality        = 50
	defaultMaxFrames         = 8
	defaultMaxFrameGap       = time.Second
	defaultSessionTTL        = 2 * time.Minute
	defaultMaxDeviceAttempts = 2
	defaultMaxFusionRuns     = 100
	defaultCalibration       = "default"
)

// PadConfig carries the thresholds and hard limits of the detection module.
type PadConfig struct {
	LivenessThreshold int
	MatchThreshold    int
	MinQuality        int
	MaxFrames         int
	MaxFrameGap       time.Duration
	SessionTTL        time.Duration
	MaxDeviceAttempts int
	MaxFusionRuns     int
}

// PadState describes how far one authentication session has progressed.
type PadState int

const (
	// PadChallengeIssued means the challenge was sent and frames may arrive.
	PadChallengeIssued PadState = iota + 1
	// PadFramesCollected means every challenge step has one frame.
	PadFramesCollected
	// PadLivenessPassed means the presentation attack check passed.
	PadLivenessPassed
	// PadLivenessFailed means the presentation attack check failed.
	PadLivenessFailed
	// PadMatched means a passing session also cleared the template comparison.
	PadMatched
	// PadRejected means the session ended without authentication.
	PadRejected
	// PadClosed means the session was retired and its conclusion is void.
	PadClosed
)

// PadChallenge is the random challenge sequence handed to the capture device.
type PadChallenge struct {
	SessionID string
	Nonce     string
	Steps     []string
	IssuedAt  time.Time
	ExpiresAt time.Time
}

// PadFrame is one captured frame with its challenge step and sensor clues.
type PadFrame struct {
	Step       string
	CapturedAt time.Time
	Texture    int
	Depth      int
	Motion     int
	Quality    int
}

// PadSession is the public record of one detection session.
type PadSession struct {
	SessionID          string
	UserID             string
	DeviceID           string
	State              PadState
	Quality            int
	LivenessScore      int
	MatchScore         int
	Verdict            string
	CalibrationVersion string
	ExpiresAt          time.Time
}

// PadStats reports session, verdict and freeze counters.
type PadStats struct {
	Sessions int
	Passed   int
	Rejected int
	Matched  int
	Frozen   int
}

type padFrameKey struct {
	Step       string
	CapturedAt time.Time
	Texture    int
	Depth      int
	Motion     int
	Quality    int
}

type padSessionRecord struct {
	session        PadSession
	challenge      PadChallenge
	frames         []PadFrame
	nextStep       int
	lastCapturedAt time.Time
	seenFrames     map[padFrameKey]struct{}
	expired        bool
	failureCharged bool
}

// BiometricPadFusion owns challenge sequences, frame buffers, fused scores,
// device failure counters and calibration versions.
type BiometricPadFusion struct {
	cfg PadConfig
	now time.Time
	mu  sync.Mutex

	sessions    map[string]*padSessionRecord
	failures    map[string]int
	frozen      map[string]bool
	fusionRuns  int
	stats       PadStats
	calVersion  string
	textureW    int
	depthW      int
	motionW     int
	fallbackSeq uint64
}

// NewBiometricPadFusion builds an empty detection module.
func NewBiometricPadFusion(cfg PadConfig) *BiometricPadFusion {
	return &BiometricPadFusion{
		cfg:        cfg,
		now:        time.Now(),
		sessions:   make(map[string]*padSessionRecord),
		failures:   make(map[string]int),
		frozen:     make(map[string]bool),
		calVersion: defaultCalibration,
		textureW:   1,
		depthW:     1,
		motionW:    1,
	}
}

// Config returns the limits the module was built with.
func (b *BiometricPadFusion) Config() PadConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// SetNow moves the module clock used for challenge and session deadlines.
func (b *BiometricPadFusion) SetNow(now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.now = now
}

// SetCalibration binds a calibration version and the fusion weights used for
// new conclusions.
func (b *BiometricPadFusion) SetCalibration(version string, textureWeight int, depthWeight int, motionWeight int) error {
	if strings.TrimSpace(version) == "" || textureWeight < 0 || depthWeight < 0 || motionWeight < 0 {
		return ErrInvalidRequest
	}
	if textureWeight == 0 && depthWeight == 0 && motionWeight == 0 {
		return ErrInvalidRequest
	}
	// Keep weighted sums comfortably inside int64 for a hard-capped frame set.
	const maxSafeWeightSum = int64(1<<62) / int64(100*hardMaxFrames*4)
	sum := int64(textureWeight) + int64(depthWeight) + int64(motionWeight)
	if sum > maxSafeWeightSum {
		return ErrInvalidRequest
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.calVersion = version
	b.textureW = textureWeight
	b.depthW = depthWeight
	b.motionW = motionWeight
	return nil
}

// OpenSession issues a fresh challenge sequence for one user and device.
func (b *BiometricPadFusion) OpenSession(userID string, deviceID string) (PadChallenge, error) {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(deviceID) == "" {
		return PadChallenge{}, ErrInvalidRequest
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if b.isFrozenLocked(deviceID) {
		return PadChallenge{}, ErrDeviceFrozen
	}

	issuedAt := b.clockLocked()
	sessionID := b.freshTokenLocked("sid_")
	nonce := b.freshTokenLocked("nonce_")
	steps := b.freshStepsLocked()

	challenge := PadChallenge{
		SessionID: sessionID,
		Nonce:     nonce,
		Steps:     steps,
		IssuedAt:  issuedAt,
		ExpiresAt: issuedAt.Add(b.sessionTTLLocked()),
	}
	record := &padSessionRecord{
		session: PadSession{
			SessionID:          sessionID,
			UserID:             userID,
			DeviceID:           deviceID,
			State:              PadChallengeIssued,
			ExpiresAt:          challenge.ExpiresAt,
			CalibrationVersion: b.calVersion,
		},
		challenge:  challenge,
		frames:     make([]PadFrame, 0, len(steps)),
		seenFrames: make(map[padFrameKey]struct{}),
	}
	b.sessions[sessionID] = record
	b.stats.Sessions++
	return copyChallenge(challenge), nil
}

// SubmitFrame appends one captured frame after checking it against the
// challenge sequence and the timing budget.
func (b *BiometricPadFusion) SubmitFrame(sessionID string, frame PadFrame) error {
	if strings.TrimSpace(sessionID) == "" {
		return ErrInvalidRequest
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	record, ok := b.sessions[sessionID]
	if !ok {
		return ErrSessionNotFound
	}
	if record.session.State == PadClosed {
		return ErrSessionClosed
	}
	if record.expired || !b.clockLocked().Before(record.challenge.ExpiresAt) {
		record.expired = true
		return ErrSessionExpired
	}
	if b.captureWindowClosedLocked(record) {
		record.expired = true
		return ErrSessionExpired
	}
	if b.isFrozenLocked(record.session.DeviceID) {
		return ErrDeviceFrozen
	}
	if record.session.State != PadChallengeIssued && record.session.State != PadFramesCollected {
		return ErrAlreadyEvaluated
	}
	if len(record.frames) >= b.frameLimitLocked() {
		return ErrFrameBudget
	}
	if record.nextStep >= len(record.challenge.Steps) {
		record.session.State = PadFramesCollected
		return ErrFrameBudget
	}
	if frame.Step != record.challenge.Steps[record.nextStep] {
		return ErrFrameOrder
	}
	if !validFrameScores(frame) {
		return ErrInvalidRequest
	}

	key := padFrameKey{
		Step:       frame.Step,
		CapturedAt: frame.CapturedAt,
		Texture:    frame.Texture,
		Depth:      frame.Depth,
		Motion:     frame.Motion,
		Quality:    frame.Quality,
	}
	if _, duplicate := record.seenFrames[key]; duplicate {
		return ErrFrameOrder
	}
	if !b.frameTimingLocked(record, frame.CapturedAt) {
		return ErrFrameTiming
	}

	record.frames = append(record.frames, frame)
	record.seenFrames[key] = struct{}{}
	record.lastCapturedAt = frame.CapturedAt
	record.nextStep++
	if record.nextStep == len(record.challenge.Steps) {
		record.session.State = PadFramesCollected
	}
	return nil
}

// Evaluate fuses the collected frames into a quality and presentation attack
// score and commits the session conclusion.
func (b *BiometricPadFusion) Evaluate(sessionID string) (PadSession, error) {
	if strings.TrimSpace(sessionID) == "" {
		return PadSession{}, ErrInvalidRequest
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	record, ok := b.sessions[sessionID]
	if !ok {
		return PadSession{}, ErrSessionNotFound
	}
	if record.session.State == PadClosed {
		return copySession(record.session), ErrSessionClosed
	}
	switch record.session.State {
	case PadLivenessPassed, PadLivenessFailed, PadMatched, PadRejected:
		return copySession(record.session), ErrAlreadyEvaluated
	}
	if record.expired || !b.clockLocked().Before(record.challenge.ExpiresAt) {
		b.expireLocked(record)
		return copySession(record.session), ErrSessionExpired
	}
	if b.isFrozenLocked(record.session.DeviceID) {
		return copySession(record.session), ErrDeviceFrozen
	}
	if record.session.State != PadFramesCollected || len(record.frames) != len(record.challenge.Steps) {
		record.session.State = PadChallengeIssued
		return copySession(record.session), ErrFramesIncomplete
	}
	if b.fusionRuns >= b.fusionLimitLocked() {
		return copySession(record.session), ErrFusionBudget
	}

	// One bounded pass computes both quality and the presentation score.
	b.fusionRuns++
	quality, liveness := b.fuseFramesLocked(record.frames)
	record.session.Quality = quality
	record.session.LivenessScore = liveness
	record.session.CalibrationVersion = b.calVersion

	if quality < b.minQualityLocked() {
		record.session.State = PadRejected
		record.session.Verdict = "quality"
		b.rejectLocked(record)
		return copySession(record.session), ErrQualityInsufficient
	}
	if liveness < b.livenessThresholdLocked() {
		record.session.State = PadLivenessFailed
		record.session.Verdict = "liveness"
		b.rejectLocked(record)
		return copySession(record.session), ErrLivenessRejected
	}

	record.session.State = PadLivenessPassed
	record.session.Verdict = "liveness"
	b.stats.Passed++
	return copySession(record.session), nil
}

// Match compares the template against a liveness-passed session and records the
// comparison score separately from the liveness score.
func (b *BiometricPadFusion) Match(sessionID string, templateScore int) (PadSession, error) {
	if strings.TrimSpace(sessionID) == "" {
		return PadSession{}, ErrInvalidRequest
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	record, ok := b.sessions[sessionID]
	if !ok {
		return PadSession{}, ErrSessionNotFound
	}
	if record.session.State == PadClosed {
		return copySession(record.session), ErrSessionClosed
	}
	if record.expired || !b.clockLocked().Before(record.challenge.ExpiresAt) {
		b.expireLocked(record)
		return copySession(record.session), ErrSessionExpired
	}
	if b.isFrozenLocked(record.session.DeviceID) {
		return copySession(record.session), ErrDeviceFrozen
	}
	if templateScore < 0 || templateScore > 100 {
		return copySession(record.session), ErrInvalidRequest
	}
	switch record.session.State {
	case PadMatched:
		return copySession(record.session), ErrAlreadyEvaluated
	case PadLivenessPassed:
		// Continue below.
	default:
		return copySession(record.session), ErrLivenessRequired
	}

	record.session.MatchScore = templateScore
	if templateScore < b.matchThresholdLocked() {
		record.session.State = PadRejected
		record.session.Verdict = "match"
		b.rejectLocked(record)
		return copySession(record.session), ErrMatchRejected
	}

	record.session.State = PadMatched
	record.session.Verdict = "matched"
	b.stats.Matched++
	b.resetFailuresLocked(record.session.DeviceID)
	return copySession(record.session), nil
}

// Session returns a copy of one session record.
func (b *BiometricPadFusion) Session(sessionID string) (PadSession, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.sessions[sessionID]
	if !ok {
		return PadSession{}, false
	}
	return copySession(record.session), true
}

// Frozen reports whether one device is frozen.
func (b *BiometricPadFusion) Frozen(deviceID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.isFrozenLocked(deviceID)
}

// RetireSession closes one session and voids its conclusion.
func (b *BiometricPadFusion) RetireSession(sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return ErrInvalidRequest
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	record, ok := b.sessions[sessionID]
	if !ok {
		return ErrSessionNotFound
	}
	if record.session.State == PadClosed {
		return ErrSessionClosed
	}
	record.session.State = PadClosed
	record.session.Verdict = "retired"
	return nil
}

// Stats reports session and verdict counters.
func (b *BiometricPadFusion) Stats() PadStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	stats := b.stats
	stats.Frozen = 0
	for _, frozen := range b.frozen {
		if frozen {
			stats.Frozen++
		}
	}
	return stats
}

type padSnapshot struct {
	Version            int                           `json:"version"`
	Config             PadConfig                     `json:"config"`
	Now                time.Time                     `json:"now"`
	CalibrationVersion string                        `json:"calibration_version"`
	TextureWeight      int                           `json:"texture_weight"`
	DepthWeight        int                           `json:"depth_weight"`
	MotionWeight       int                           `json:"motion_weight"`
	FusionRuns         int                           `json:"fusion_runs"`
	Stats              PadStats                      `json:"stats"`
	DeviceFailures     map[string]int                `json:"device_failures"`
	FrozenDevices      map[string]bool               `json:"frozen_devices"`
	Sessions           map[string]padSnapshotSession `json:"sessions"`
	FallbackSeq        uint64                        `json:"fallback_seq"`
}

type padSnapshotSession struct {
	Session        PadSession   `json:"session"`
	Challenge      PadChallenge `json:"challenge"`
	Frames         []PadFrame   `json:"frames"`
	NextStep       int          `json:"next_step"`
	LastCapturedAt time.Time    `json:"last_captured_at"`
	Expired        bool         `json:"expired"`
	FailureCharged bool         `json:"failure_charged"`
}

// Snapshot exports sessions, frozen devices, failure counters and calibration.
func (b *BiometricPadFusion) Snapshot() ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	snapshot := padSnapshot{
		Version:            snapshotVersion,
		Config:             b.cfg,
		Now:                b.now,
		CalibrationVersion: b.calVersion,
		TextureWeight:      b.textureW,
		DepthWeight:        b.depthW,
		MotionWeight:       b.motionW,
		FusionRuns:         b.fusionRuns,
		DeviceFailures:     make(map[string]int, len(b.failures)),
		FrozenDevices:      make(map[string]bool, len(b.frozen)),
		Sessions:           make(map[string]padSnapshotSession, len(b.sessions)),
		FallbackSeq:        b.fallbackSeq,
	}
	snapshot.Stats = b.stats
	snapshot.Stats.Frozen = 0
	for _, frozen := range b.frozen {
		if frozen {
			snapshot.Stats.Frozen++
		}
	}
	for device, count := range b.failures {
		snapshot.DeviceFailures[device] = count
	}
	for device, frozen := range b.frozen {
		snapshot.FrozenDevices[device] = frozen
	}
	for sessionID, record := range b.sessions {
		frames := append([]PadFrame(nil), record.frames...)
		snapshot.Sessions[sessionID] = padSnapshotSession{
			Session:        copySession(record.session),
			Challenge:      copyChallenge(record.challenge),
			Frames:         frames,
			NextStep:       record.nextStep,
			LastCapturedAt: record.lastCapturedAt,
			Expired:        record.expired,
			FailureCharged: record.failureCharged,
		}
	}
	return json.Marshal(snapshot)
}

// Restore replaces the whole module state from a snapshot.
func (b *BiometricPadFusion) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snapshot padSnapshot
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(&snapshot); err != nil {
		return ErrBadSnapshot
	}

	records := make(map[string]*padSessionRecord, len(snapshot.Sessions))
	for sessionID, saved := range snapshot.Sessions {
		record := &padSessionRecord{
			session:        copySession(saved.Session),
			challenge:      copyChallenge(saved.Challenge),
			frames:         append([]PadFrame(nil), saved.Frames...),
			nextStep:       saved.NextStep,
			lastCapturedAt: saved.LastCapturedAt,
			seenFrames:     make(map[padFrameKey]struct{}, len(saved.Frames)),
			expired:        saved.Expired,
			failureCharged: saved.FailureCharged,
		}
		for _, frame := range record.frames {
			record.seenFrames[padFrameKey{
				Step:       frame.Step,
				CapturedAt: frame.CapturedAt,
				Texture:    frame.Texture,
				Depth:      frame.Depth,
				Motion:     frame.Motion,
				Quality:    frame.Quality,
			}] = struct{}{}
		}
		records[sessionID] = record
	}
	failures := make(map[string]int, len(snapshot.DeviceFailures))
	for device, count := range snapshot.DeviceFailures {
		failures[device] = count
	}
	frozen := make(map[string]bool, len(snapshot.FrozenDevices))
	for device, isFrozen := range snapshot.FrozenDevices {
		frozen[device] = isFrozen
	}
	stats := snapshot.Stats
	stats.Frozen = 0
	for _, isFrozen := range frozen {
		if isFrozen {
			stats.Frozen++
		}
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg = snapshot.Config
	b.now = snapshot.Now
	b.sessions = records
	b.failures = failures
	b.frozen = frozen
	b.fusionRuns = snapshot.FusionRuns
	b.stats = stats
	b.calVersion = snapshot.CalibrationVersion
	b.textureW = snapshot.TextureWeight
	b.depthW = snapshot.DepthWeight
	b.motionW = snapshot.MotionWeight
	b.fallbackSeq = snapshot.FallbackSeq
	return nil
}

func (b *BiometricPadFusion) clockLocked() time.Time {
	if b.now.IsZero() {
		return time.Now()
	}
	return b.now
}

func (b *BiometricPadFusion) freshTokenLocked(prefix string) string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return prefix + hex.EncodeToString(raw[:])
	}
	b.fallbackSeq++
	return fmt.Sprintf("%s%d-%d", prefix, b.clockLocked().UnixNano(), b.fallbackSeq)
}

func (b *BiometricPadFusion) freshStepsLocked() []string {
	steps := []string{"turn-left", "turn-right", "look-up", "look-down", "move-closer"}
	order := make([]int, len(steps))
	for i := range order {
		order[i] = i
	}

	entropy := make([]byte, len(order))
	if _, err := rand.Read(entropy[:]); err == nil {
		for i := len(order) - 1; i > 0; i-- {
			j := int(entropy[i]) % (i + 1)
			order[i], order[j] = order[j], order[i]
		}
	} else {
		// A deterministic fallback still yields a fresh per-session sequence.
		offset := int(b.fallbackSeq % uint64(len(steps)))
		for i := range order {
			order[i] = (i + offset) % len(steps)
		}
	}

	result := make([]string, 0, challengeStepCount)
	for _, index := range order[:challengeStepCount] {
		result = append(result, steps[index])
	}
	return result
}

func (b *BiometricPadFusion) frameLimitLocked() int {
	limit := b.cfg.MaxFrames
	if limit <= 0 {
		limit = defaultMaxFrames
	}
	if limit > hardMaxFrames {
		limit = hardMaxFrames
	}
	return limit
}

func (b *BiometricPadFusion) frameTimingLocked(record *padSessionRecord, capturedAt time.Time) bool {
	if capturedAt.IsZero() || capturedAt.Before(record.challenge.IssuedAt) || capturedAt.After(record.challenge.ExpiresAt) {
		return false
	}
	gap := b.cfg.MaxFrameGap
	if gap <= 0 {
		gap = defaultMaxFrameGap
	}
	if record.lastCapturedAt.IsZero() {
		return !capturedAt.After(record.challenge.IssuedAt.Add(gap))
	}
	delta := capturedAt.Sub(record.lastCapturedAt)
	return delta > 0 && delta <= gap
}

func (b *BiometricPadFusion) captureWindowClosedLocked(record *padSessionRecord) bool {
	gap := b.cfg.MaxFrameGap
	if gap <= 0 {
		gap = defaultMaxFrameGap
	}
	window := gap * time.Duration(len(record.challenge.Steps))
	return b.clockLocked().After(record.challenge.IssuedAt.Add(window))
}

func (b *BiometricPadFusion) fuseFramesLocked(frames []PadFrame) (int, int) {
	if len(frames) == 0 {
		return 0, 0
	}
	quality := 100
	for _, frame := range frames {
		if frame.Quality < quality {
			quality = frame.Quality
		}
	}

	weightSum := int64(b.textureW) + int64(b.depthW) + int64(b.motionW)
	if weightSum <= 0 {
		return quality, 0
	}
	numerator := int64(0)
	for _, frame := range frames {
		numerator += int64(frame.Texture)*int64(b.textureW) +
			int64(frame.Depth)*int64(b.depthW) +
			int64(frame.Motion)*int64(b.motionW)
	}
	denominator := int64(len(frames)) * weightSum
	score := int(numerator / denominator)
	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	return quality, score
}

func (b *BiometricPadFusion) expireLocked(record *padSessionRecord) {
	if record.expired {
		return
	}
	record.expired = true
	if record.session.State != PadClosed && record.session.State != PadRejected &&
		record.session.State != PadLivenessFailed && record.session.State != PadMatched {
		record.session.State = PadRejected
		record.session.Verdict = "expired"
		b.stats.Rejected++
	}
}

func (b *BiometricPadFusion) rejectLocked(record *padSessionRecord) {
	b.stats.Rejected++
	if record.failureCharged {
		return
	}
	record.failureCharged = true
	deviceID := record.session.DeviceID
	b.failures[deviceID]++
	if b.failures[deviceID] >= b.maxDeviceAttemptsLocked() {
		b.frozen[deviceID] = true
	}
}

func (b *BiometricPadFusion) resetFailuresLocked(deviceID string) {
	delete(b.failures, deviceID)
	delete(b.frozen, deviceID)
}

func (b *BiometricPadFusion) isFrozenLocked(deviceID string) bool {
	if b.frozen[deviceID] {
		return true
	}
	attempts := b.maxDeviceAttemptsLocked()
	return attempts > 0 && b.failures[deviceID] >= attempts
}

func (b *BiometricPadFusion) livenessThresholdLocked() int {
	if b.cfg.LivenessThreshold <= 0 {
		return defaultLivenessThreshold
	}
	return b.cfg.LivenessThreshold
}

func (b *BiometricPadFusion) matchThresholdLocked() int {
	if b.cfg.MatchThreshold <= 0 {
		return defaultMatchThreshold
	}
	return b.cfg.MatchThreshold
}

func (b *BiometricPadFusion) minQualityLocked() int {
	if b.cfg.MinQuality <= 0 {
		return defaultMinQuality
	}
	return b.cfg.MinQuality
}

func (b *BiometricPadFusion) sessionTTLLocked() time.Duration {
	if b.cfg.SessionTTL <= 0 {
		return defaultSessionTTL
	}
	return b.cfg.SessionTTL
}

func (b *BiometricPadFusion) maxDeviceAttemptsLocked() int {
	if b.cfg.MaxDeviceAttempts <= 0 {
		return defaultMaxDeviceAttempts
	}
	return b.cfg.MaxDeviceAttempts
}

func (b *BiometricPadFusion) fusionLimitLocked() int {
	if b.cfg.MaxFusionRuns <= 0 {
		return defaultMaxFusionRuns
	}
	return b.cfg.MaxFusionRuns
}

func validFrameScores(frame PadFrame) bool {
	return frame.Texture >= 0 && frame.Texture <= 100 &&
		frame.Depth >= 0 && frame.Depth <= 100 &&
		frame.Motion >= 0 && frame.Motion <= 100 &&
		frame.Quality >= 0 && frame.Quality <= 100
}

func copySession(session PadSession) PadSession {
	return session
}

func copyChallenge(challenge PadChallenge) PadChallenge {
	challenge.Steps = append([]string(nil), challenge.Steps...)
	return challenge
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	err := decoder.Decode(&extra)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err == nil {
		return ErrBadSnapshot
	}
	return err
}

func validateSnapshot(snapshot *padSnapshot) error {
	if snapshot.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if snapshot.FusionRuns < 0 || snapshot.TextureWeight < 0 || snapshot.DepthWeight < 0 || snapshot.MotionWeight < 0 {
		return ErrBadSnapshot
	}
	if snapshot.TextureWeight == 0 && snapshot.DepthWeight == 0 && snapshot.MotionWeight == 0 {
		return ErrBadSnapshot
	}
	for device, count := range snapshot.DeviceFailures {
		if strings.TrimSpace(device) == "" || count < 0 {
			return ErrBadSnapshot
		}
	}
	for device := range snapshot.FrozenDevices {
		if strings.TrimSpace(device) == "" {
			return ErrBadSnapshot
		}
	}
	for sessionID, saved := range snapshot.Sessions {
		if strings.TrimSpace(sessionID) == "" || saved.Session.SessionID != sessionID ||
			saved.Challenge.SessionID != sessionID {
			return ErrBadSnapshot
		}
		if saved.Session.State < PadChallengeIssued || saved.Session.State > PadClosed {
			return ErrBadSnapshot
		}
		if len(saved.Challenge.Steps) == 0 || len(saved.Challenge.Steps) > hardMaxFrames {
			return ErrBadSnapshot
		}
		if saved.NextStep != len(saved.Frames) || len(saved.Frames) > len(saved.Challenge.Steps) {
			return ErrBadSnapshot
		}
		if saved.Session.State >= PadFramesCollected && saved.Session.State != PadRejected &&
			saved.Session.State != PadClosed && len(saved.Frames) != len(saved.Challenge.Steps) {
			return ErrBadSnapshot
		}
		if saved.Expired && saved.Session.State != PadClosed && saved.Session.State != PadRejected &&
			saved.Session.State != PadLivenessFailed && saved.Session.State != PadMatched {
			return ErrBadSnapshot
		}
		for index, frame := range saved.Frames {
			if !validFrameScores(frame) || frame.Step != saved.Challenge.Steps[index] {
				return ErrBadSnapshot
			}
		}
	}
	return nil
}
