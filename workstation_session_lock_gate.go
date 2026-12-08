package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
	"sync"
)

// Errors reported while managing workstation session locks.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrSessionExists   = errors.New("session already exists")
	ErrSessionNotFound = errors.New("session not found")
	ErrSessionBudget   = errors.New("session budget exhausted")
	ErrWrongState      = errors.New("session state does not allow the request")
	ErrUnlockFailed    = errors.New("unlock credential rejected")
	ErrUnlockWait      = errors.New("unlock wait not elapsed")
	ErrBadSnapshot     = errors.New("malformed session snapshot")
)

// LockReason records why a session entered the locked state.
type LockReason string

// Lock reasons.
const (
	ReasonIdle        LockReason = "idle"
	ReasonScreensaver LockReason = "screensaver"
	ReasonLid         LockReason = "lid"
	ReasonRemote      LockReason = "remote"
)

// ResumeSource records which recovery event touched a session.
type ResumeSource string

// Recovery sources.
const (
	ResumeNone      ResumeSource = ""
	ResumeSleep     ResumeSource = "sleep"
	ResumeDisplay   ResumeSource = "display"
	ResumeMigration ResumeSource = "migration"
)

// Session states.
const (
	SessionActive = "active"
	SessionLocked = "locked"
)

const snapshotVersion = 1

// SessionLockConfig carries the fixed idle threshold and unlock limits.
type SessionLockConfig struct {
	IdleThresholdTicks uint64
	MaxFailures        int
	BaseWaitTicks      uint64
	MaxWaitTicks       uint64
	MaxSessions        int
}

// SessionRecord is the observable state of one workstation session.
type SessionRecord struct {
	ID                   string
	State                string
	Reason               LockReason
	LockedAt             uint64
	LastInputTick        uint64
	Failures             int
	WaitUntil            uint64
	ResumeSource         ResumeSource
	ResumeEvents         int
	Elevation            bool
	PendingNotifications int
	DeliveredInputs      int
	UnlockChannelInputs  int
}

// InputResult reports where one input event was routed.
type InputResult struct {
	Session       string
	Delivered     bool
	UnlockChannel bool
}

// NotificationResult reports whether a notification reached the session.
type NotificationResult struct {
	Session   string
	Delivered bool
	Held      int
}

// SessionLockStats aggregates session states and gate counters.
type SessionLockStats struct {
	Sessions          int
	Locked            int
	Created           int
	LockEvents        int
	UnlockSuccess     int
	UnlockFailures    int
	InputsDelivered   int
	InputsHeld        int
	NotificationsHeld int
	ResumeEvents      int
}

// WorkstationSessionLockGate owns the per session lock records.
type WorkstationSessionLockGate struct {
	cfg      SessionLockConfig
	mu       sync.Mutex
	sessions map[string]*SessionRecord
	order    []string
	stats    SessionLockStats
}

// NewWorkstationSessionLockGate builds an empty gate with fixed limits.
func NewWorkstationSessionLockGate(cfg SessionLockConfig) *WorkstationSessionLockGate {
	return &WorkstationSessionLockGate{
		cfg:      cfg,
		sessions: make(map[string]*SessionRecord),
		order:    make([]string, 0),
	}
}

// Config returns the limits fixed at construction.
func (g *WorkstationSessionLockGate) Config() SessionLockConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// CreateSession registers one active session at the given tick.
func (g *WorkstationSessionLockGate) CreateSession(id string, now uint64) error {
	if invalidID(id) {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if _, ok := g.sessions[id]; ok {
		return ErrSessionExists
	}
	if len(g.sessions) >= g.cfg.MaxSessions {
		return ErrSessionBudget
	}

	g.sessions[id] = &SessionRecord{
		ID:            id,
		State:         SessionActive,
		LastInputTick: now,
	}
	g.order = append(g.order, id)
	g.stats.Created++
	return nil
}

// EndSession removes a session record.
func (g *WorkstationSessionLockGate) EndSession(id string) error {
	if invalidID(id) {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if _, ok := g.sessions[id]; !ok {
		return ErrSessionNotFound
	}
	delete(g.sessions, id)
	for i, existing := range g.order {
		if existing == id {
			copy(g.order[i:], g.order[i+1:])
			g.order = g.order[:len(g.order)-1]
			break
		}
	}
	return nil
}

// Input routes one input event to the session or to the unlock channel.
func (g *WorkstationSessionLockGate) Input(id string, now uint64) (InputResult, error) {
	if invalidID(id) {
		return InputResult{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	rec, ok := g.sessions[id]
	if !ok {
		return InputResult{}, ErrSessionNotFound
	}

	result := InputResult{Session: id}
	if rec.State == SessionLocked {
		result.UnlockChannel = true
		rec.UnlockChannelInputs++
		g.stats.InputsHeld++
		return result, nil
	}

	result.Delivered = true
	if now > rec.LastInputTick {
		rec.LastInputTick = now
	}
	rec.DeliveredInputs++
	g.stats.InputsDelivered++
	return result, nil
}

// EvaluateIdle locks an active session once its idle threshold is reached.
func (g *WorkstationSessionLockGate) EvaluateIdle(id string, now uint64) (SessionRecord, error) {
	if invalidID(id) {
		return SessionRecord{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	rec, ok := g.sessions[id]
	if !ok {
		return SessionRecord{}, ErrSessionNotFound
	}
	if rec.State == SessionLocked {
		return *rec, nil
	}

	if now >= rec.LastInputTick && now-rec.LastInputTick >= g.cfg.IdleThresholdTicks {
		rec.State = SessionLocked
		rec.Reason = ReasonIdle
		rec.LockedAt = now
		rec.Elevation = false
		g.stats.LockEvents++
	}
	return *rec, nil
}

// Lock moves a session into the locked state for the given reason.
func (g *WorkstationSessionLockGate) Lock(id string, reason LockReason, now uint64) error {
	if invalidID(id) || !validLockReason(reason) {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	rec, ok := g.sessions[id]
	if !ok {
		return ErrSessionNotFound
	}
	if rec.State == SessionLocked {
		return nil
	}

	rec.State = SessionLocked
	rec.Reason = reason
	rec.LockedAt = now
	rec.Elevation = false
	g.stats.LockEvents++
	return nil
}

// Unlock evaluates one unlock credential attempt.
func (g *WorkstationSessionLockGate) Unlock(id string, credentialOK bool, now uint64) error {
	if invalidID(id) {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	rec, ok := g.sessions[id]
	if !ok {
		return ErrSessionNotFound
	}
	if rec.State != SessionLocked {
		return ErrWrongState
	}
	if now < rec.WaitUntil {
		return ErrUnlockWait
	}

	if !credentialOK {
		rec.Failures++
		g.stats.UnlockFailures++
		rec.WaitUntil = nextWaitUntil(g.cfg, rec.Failures, now)
		return ErrUnlockFailed
	}

	rec.State = SessionActive
	rec.Reason = ""
	rec.LockedAt = 0
	if now > rec.LastInputTick {
		rec.LastInputTick = now
	}
	rec.Failures = 0
	rec.WaitUntil = 0
	rec.Elevation = false
	g.stats.UnlockSuccess++
	return nil
}

// Resume records a recovery event without changing the lock state.
func (g *WorkstationSessionLockGate) Resume(id string, source ResumeSource, now uint64) error {
	if invalidID(id) || !validResumeSource(source) {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	rec, ok := g.sessions[id]
	if !ok {
		return ErrSessionNotFound
	}
	rec.ResumeSource = source
	rec.ResumeEvents++
	g.stats.ResumeEvents++
	return nil
}

// RaiseElevation grants an elevated ticket to an active session.
func (g *WorkstationSessionLockGate) RaiseElevation(id string) error {
	if invalidID(id) {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	rec, ok := g.sessions[id]
	if !ok {
		return ErrSessionNotFound
	}
	if rec.State != SessionActive {
		return ErrWrongState
	}
	rec.Elevation = true
	return nil
}

// PostNotification delivers or holds one notification.
func (g *WorkstationSessionLockGate) PostNotification(id, text string) (NotificationResult, error) {
	if invalidID(id) || strings.TrimSpace(text) == "" {
		return NotificationResult{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	rec, ok := g.sessions[id]
	if !ok {
		return NotificationResult{}, ErrSessionNotFound
	}
	if rec.State == SessionLocked {
		rec.PendingNotifications++
		g.stats.NotificationsHeld++
		return NotificationResult{Session: id, Held: rec.PendingNotifications}, nil
	}
	return NotificationResult{Session: id, Delivered: true}, nil
}

// Session returns one session record.
func (g *WorkstationSessionLockGate) Session(id string) (SessionRecord, bool) {
	if invalidID(id) {
		return SessionRecord{}, false
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	rec, ok := g.sessions[id]
	if !ok {
		return SessionRecord{}, false
	}
	return *rec, true
}

// Sessions returns every session record in creation order.
func (g *WorkstationSessionLockGate) Sessions() []SessionRecord {
	g.mu.Lock()
	defer g.mu.Unlock()

	records := make([]SessionRecord, 0, len(g.order))
	for _, id := range g.order {
		if rec, ok := g.sessions[id]; ok {
			records = append(records, *rec)
		}
	}
	return records
}

// Stats reports session states and accumulated counters.
func (g *WorkstationSessionLockGate) Stats() SessionLockStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.statsLocked()
}

func (g *WorkstationSessionLockGate) statsLocked() SessionLockStats {
	stats := g.stats
	stats.Sessions = len(g.sessions)
	stats.Locked = 0
	for _, rec := range g.sessions {
		if rec.State == SessionLocked {
			stats.Locked++
		}
	}
	return stats
}

type snapshotDocument struct {
	Version  int               `json:"version"`
	Config   SessionLockConfig `json:"config"`
	Sessions []SessionRecord   `json:"sessions"`
	Stats    SessionLockStats  `json:"stats"`
}

// Snapshot exports the config, session records and counters.
func (g *WorkstationSessionLockGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	records := make([]SessionRecord, 0, len(g.order))
	for _, id := range g.order {
		if rec, ok := g.sessions[id]; ok {
			records = append(records, *rec)
		}
	}
	doc := snapshotDocument{
		Version:  snapshotVersion,
		Config:   g.cfg,
		Sessions: records,
		Stats:    g.statsLocked(),
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Restore replaces the gate state from a snapshot.
func (g *WorkstationSessionLockGate) Restore(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return ErrBadSnapshot
	}

	var doc snapshotDocument
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return ErrBadSnapshot
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(doc); err != nil {
		return ErrBadSnapshot
	}

	sessions := make(map[string]*SessionRecord, len(doc.Sessions))
	order := make([]string, 0, len(doc.Sessions))
	for i := range doc.Sessions {
		rec := doc.Sessions[i]
		sessions[rec.ID] = &rec
		order = append(order, rec.ID)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.sessions = sessions
	g.order = order
	g.stats = doc.Stats
	return nil
}

func validateSnapshot(doc snapshotDocument) error {
	if doc.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if doc.Config.MaxFailures < 0 || doc.Config.MaxSessions < 0 {
		return ErrBadSnapshot
	}
	if doc.Stats.Sessions != len(doc.Sessions) || doc.Stats.Locked < 0 ||
		doc.Stats.Created < 0 || doc.Stats.Created < len(doc.Sessions) ||
		doc.Stats.LockEvents < 0 || doc.Stats.UnlockSuccess < 0 ||
		doc.Stats.UnlockFailures < 0 || doc.Stats.InputsDelivered < 0 ||
		doc.Stats.InputsHeld < 0 || doc.Stats.NotificationsHeld < 0 ||
		doc.Stats.ResumeEvents < 0 {
		return ErrBadSnapshot
	}

	lockedCount := 0
	seen := make(map[string]struct{}, len(doc.Sessions))
	for _, rec := range doc.Sessions {
		if invalidID(rec.ID) {
			return ErrBadSnapshot
		}
		if _, ok := seen[rec.ID]; ok {
			return ErrBadSnapshot
		}
		seen[rec.ID] = struct{}{}
		if rec.Failures < 0 || rec.ResumeEvents < 0 ||
			rec.PendingNotifications < 0 || rec.DeliveredInputs < 0 ||
			rec.UnlockChannelInputs < 0 {
			return ErrBadSnapshot
		}
		if rec.ResumeSource != ResumeNone && !validResumeSource(rec.ResumeSource) {
			return ErrBadSnapshot
		}

		switch rec.State {
		case SessionActive:
			if rec.Reason != "" || rec.LockedAt != 0 || rec.Failures != 0 ||
				rec.WaitUntil != 0 {
				return ErrBadSnapshot
			}
		case SessionLocked:
			lockedCount++
			if !validLockReason(rec.Reason) || rec.Elevation {
				return ErrBadSnapshot
			}
			if rec.Failures == 0 && rec.WaitUntil != 0 {
				return ErrBadSnapshot
			}
		default:
			return ErrBadSnapshot
		}
	}
	if doc.Stats.Locked != lockedCount {
		return ErrBadSnapshot
	}
	if doc.Stats.LockEvents < lockedCount {
		return ErrBadSnapshot
	}
	return nil
}

func nextWaitUntil(cfg SessionLockConfig, failures int, now uint64) uint64 {
	threshold := cfg.MaxFailures
	if threshold <= 0 {
		threshold = 1
	}
	if failures < threshold {
		return 0
	}
	wait := cappedWait(cfg.BaseWaitTicks, cfg.MaxWaitTicks, failures-threshold)
	if wait > math.MaxUint64-now {
		return math.MaxUint64
	}
	return now + wait
}

func cappedWait(base, maximum uint64, exponent int) uint64 {
	if base == 0 || maximum == 0 {
		return 0
	}
	if base >= maximum {
		return maximum
	}
	wait := base
	for i := 0; i < exponent && i < 64; i++ {
		if wait > maximum/2 {
			return maximum
		}
		wait *= 2
	}
	if wait > maximum || exponent >= 64 {
		return maximum
	}
	return wait
}

func invalidID(id string) bool {
	return strings.TrimSpace(id) == ""
}

func validLockReason(reason LockReason) bool {
	switch reason {
	case ReasonIdle, ReasonScreensaver, ReasonLid, ReasonRemote:
		return true
	default:
		return false
	}
}

func validResumeSource(source ResumeSource) bool {
	switch source {
	case ResumeSleep, ResumeDisplay, ResumeMigration:
		return true
	default:
		return false
	}
}
