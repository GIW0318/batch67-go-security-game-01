package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidConfig    = errors.New("invalid burst gate config")
	ErrInvalidEvent     = errors.New("invalid write event")
	ErrUnknownProcess   = errors.New("unknown process profile")
	ErrProcessPaused    = errors.New("process writes are paused")
	ErrNotPaused        = errors.New("process is not paused")
	ErrNoBackups        = errors.New("no original copies for process")
	ErrBackupIncomplete = errors.New("original copies are incomplete")
	ErrDecoyBudget      = errors.New("decoy budget exceeded")
	ErrDuplicateDecoy   = errors.New("duplicate decoy path")
	ErrBadSnapshot      = errors.New("bad snapshot payload")
)

const (
	DecisionNone           = "none"
	DecisionSuspicious     = "suspicious"
	DecisionHighConfidence = "high_confidence"
	DecisionRansomware     = "ransomware"
	SignalDecoyPriority    = "decoy_priority"
)

const snapshotVersion = 1

const (
	operationWrite      = "write"
	operationRename     = "rename"
	operationDelete     = "delete"
	operationRead       = "read"
	operationDecoyRead  = "decoy_read"
	operationDecoyWrite = "decoy_write"
	operationCreate     = "create"
	operationRecreate   = "recreate"
	operationRewrite    = "rewrite"
	operationRemove     = "remove"
	operationUnlink     = "unlink"
	operationStat       = "stat"
)

var knownOperations = map[string]struct{}{
	operationWrite:      {},
	operationRename:     {},
	operationDelete:     {},
	operationRead:       {},
	operationDecoyRead:  {},
	operationDecoyWrite: {},
	operationCreate:     {},
	operationRecreate:   {},
	operationRewrite:    {},
	operationRemove:     {},
	operationUnlink:     {},
	operationStat:       {},
}

// BurstConfig pins the profile window and the three ransomware conditions.
type BurstConfig struct {
	WindowMs              int64
	EntropyDeltaThreshold int
	RenameRateThreshold   int
	MaxCopyBytes          int
	MaxDecoys             int
	MaxWindowsPerProcess  int
}

// WriteEvent is one file operation measured at a logical tick.
type WriteEvent struct {
	ProcessID     string
	Path          string
	TickMs        int64
	Operation     string
	EntropyBefore int
	EntropyAfter  int
	NewPath       string
	Content       []byte
}

// WriteVerdict is a detached profile view and the latest judgement.
type WriteVerdict struct {
	ProcessID        string
	WindowStart      int64
	Writes           int
	EntropyDelta     int
	RenameCount      int
	ExtensionChanges int
	DeletesRecreated int
	DecoyTouched     bool
	Decision         string
	Paused           bool
	EgressFrozen     bool
	Signal           string
	Reason           string
}

// PauseState reports whether writes and egress are both frozen.
type PauseState struct {
	ProcessID    string
	Paused       bool
	EgressFrozen bool
	TickMs       int64
	Ransomware   bool
}

// BackupRef describes one retained original copy.
type BackupRef struct {
	ProcessID string
	Path      string
	SizeBytes int
	TickMs    int64
	Sequence  int
}

// RestoredFile is one original copy returned by a batch restore.
type RestoredFile struct {
	Path    string
	Content []byte
}

// RestoreResult is the atomic batch rollback result.
type RestoreResult struct {
	ProcessID  string
	Files      []RestoredFile
	TotalBytes int
}

// DecoyRef is a detached view of one decoy file.
type DecoyRef struct {
	Path      string
	Digest    string
	ReadHits  int
	WriteHits int
}

// BurstStats is a cumulative counter view plus live gauges.
type BurstStats struct {
	Events          int
	Writes          int
	Renames         int
	DecoyHits       int
	Ransomware      int
	Pauses          int
	Released        int
	Expired         int
	BackupBytes     int
	BackupEvictions int
	BackupSkipped   int
	Restores        int
	Decoys          int
	WindowsDropped  int
}

type gateDecoy struct {
	Path      string `json:"path"`
	Key       string `json:"key"`
	Digest    string `json:"digest"`
	ReadHits  int    `json:"read_hits"`
	WriteHits int    `json:"write_hits"`
}

type gateWindow struct {
	Start            int64           `json:"start"`
	Writes           int             `json:"writes"`
	EntropyDelta     int             `json:"entropy_delta"`
	RenameCount      int             `json:"rename_count"`
	ExtensionChanges map[string]bool `json:"extension_changes,omitempty"`
	DeletedPaths     map[string]bool `json:"deleted_paths,omitempty"`
	DeletesRecreated int             `json:"deletes_recreated"`
}

type gateBackup struct {
	ProcessID string `json:"process_id"`
	Path      string `json:"path"`
	SizeBytes int    `json:"size_bytes"`
	TickMs    int64  `json:"tick_ms"`
	Sequence  int    `json:"sequence"`
	Digest    string `json:"digest"`
	Content   []byte `json:"content"`
}

type processProfile struct {
	ID                string        `json:"id"`
	EpochStart        int64         `json:"epoch_start"`
	CurrentStart      int64         `json:"current_start"`
	LastTick          int64         `json:"last_tick"`
	DecoyTouched      bool          `json:"decoy_touched"`
	Signal            string        `json:"signal"`
	Decision          string        `json:"decision"`
	Reason            string        `json:"reason"`
	Paused            bool          `json:"paused"`
	EgressFrozen      bool          `json:"egress_frozen"`
	Ransomware        bool          `json:"ransomware"`
	BackupBytes       int           `json:"backup_bytes"`
	BackupSequence    int           `json:"backup_sequence"`
	BackupCompromised bool          `json:"backup_compromised"`
	Windows           []*gateWindow `json:"windows"`
	Backups           []*gateBackup `json:"backups"`
}

type snapshotPayload struct {
	Version  int               `json:"version"`
	Profiles []*processProfile `json:"profiles"`
	Decoys   []*gateDecoy      `json:"decoys"`
	Stats    BurstStats        `json:"stats"`
}

// RansomwareWriteBurstGate scores write bursts per process and only pauses a
// process when entropy, rename rate and decoy contact all fire together.
type RansomwareWriteBurstGate struct {
	mu       sync.RWMutex
	cfg      BurstConfig
	decoys   map[string]*gateDecoy
	profiles map[string]*processProfile
	stats    BurstStats
}

// NewRansomwareWriteBurstGate validates the configuration.
func NewRansomwareWriteBurstGate(cfg BurstConfig) (*RansomwareWriteBurstGate, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	return &RansomwareWriteBurstGate{
		cfg:      cfg,
		decoys:   make(map[string]*gateDecoy),
		profiles: make(map[string]*processProfile),
	}, nil
}

func validateConfig(cfg BurstConfig) error {
	if cfg.WindowMs <= 0 || cfg.EntropyDeltaThreshold <= 0 || cfg.RenameRateThreshold <= 0 ||
		cfg.MaxCopyBytes <= 0 || cfg.MaxDecoys <= 0 || cfg.MaxWindowsPerProcess <= 0 {
		return fmt.Errorf("%w: all window, threshold, budget and capacity limits must be positive", ErrInvalidConfig)
	}
	return nil
}

func validateEvent(event WriteEvent) error {
	if strings.TrimSpace(event.ProcessID) == "" {
		return fmt.Errorf("%w: process id is empty", ErrInvalidEvent)
	}
	if strings.TrimSpace(event.Path) == "" {
		return fmt.Errorf("%w: path is empty", ErrInvalidEvent)
	}
	if event.TickMs < 0 {
		return fmt.Errorf("%w: tick must not be negative", ErrInvalidEvent)
	}
	if _, ok := knownOperations[event.Operation]; !ok {
		return fmt.Errorf("%w: unknown operation %q", ErrInvalidEvent, event.Operation)
	}
	if event.Operation == operationRename && strings.TrimSpace(event.NewPath) == "" {
		return fmt.Errorf("%w: rename requires NewPath", ErrInvalidEvent)
	}
	return nil
}

func normalizePath(value string) string {
	return path.Clean(value)
}

func contentDigest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func bucketStart(epochStart, windowMs, tickMs int64) int64 {
	if tickMs >= epochStart {
		return epochStart + ((tickMs-epochStart)/windowMs)*windowMs
	}
	difference := tickMs - epochStart
	steps := difference / windowMs
	if difference%windowMs != 0 {
		steps--
	}
	return epochStart + steps*windowMs
}

func newWindow(start int64) *gateWindow {
	return &gateWindow{
		Start:            start,
		ExtensionChanges: make(map[string]bool),
		DeletedPaths:     make(map[string]bool),
	}
}

func (profile *processProfile) currentWindow() *gateWindow {
	for _, window := range profile.Windows {
		if window.Start == profile.CurrentStart {
			return window
		}
	}
	if len(profile.Windows) > 0 {
		return profile.Windows[len(profile.Windows)-1]
	}
	return nil
}

func (g *RansomwareWriteBurstGate) windowForLocked(profile *processProfile, tickMs int64) *gateWindow {
	if len(profile.Windows) == 0 {
		window := newWindow(tickMs)
		profile.EpochStart = tickMs
		profile.CurrentStart = tickMs
		profile.Windows = append(profile.Windows, window)
		return window
	}

	start := bucketStart(profile.EpochStart, g.cfg.WindowMs, tickMs)
	for _, window := range profile.Windows {
		if window.Start == start {
			profile.CurrentStart = start
			return window
		}
	}

	window := newWindow(start)
	profile.Windows = append(profile.Windows, window)
	sort.Slice(profile.Windows, func(i, j int) bool {
		return profile.Windows[i].Start < profile.Windows[j].Start
	})
	profile.CurrentStart = start

	for len(profile.Windows) > g.cfg.MaxWindowsPerProcess {
		removedIndex := -1
		for index, candidate := range profile.Windows {
			if candidate.Start == start {
				continue
			}
			if removedIndex == -1 || candidate.Start < profile.Windows[removedIndex].Start {
				removedIndex = index
			}
		}
		if removedIndex == -1 {
			removedIndex = len(profile.Windows) - 1
		}
		removed := profile.Windows[removedIndex]
		profile.Windows = append(profile.Windows[:removedIndex], profile.Windows[removedIndex+1:]...)
		g.stats.WindowsDropped++
		if profile.CurrentStart == removed.Start && len(profile.Windows) > 0 {
			profile.CurrentStart = profile.Windows[len(profile.Windows)-1].Start
		}
	}
	return window
}

// RegisterDecoy registers a decoy file; reading or writing it raises a signal.
func (g *RansomwareWriteBurstGate) RegisterDecoy(filePath string, content []byte) error {
	if strings.TrimSpace(filePath) == "" {
		return fmt.Errorf("%w: decoy path is empty", ErrInvalidEvent)
	}
	key := normalizePath(filePath)
	g.mu.Lock()
	defer g.mu.Unlock()

	if _, exists := g.decoys[key]; exists {
		return fmt.Errorf("%w: %s", ErrDuplicateDecoy, filePath)
	}
	if len(g.decoys) >= g.cfg.MaxDecoys {
		return fmt.Errorf("%w: limit %d", ErrDecoyBudget, g.cfg.MaxDecoys)
	}
	g.decoys[key] = &gateDecoy{
		Path:   filePath,
		Key:    key,
		Digest: contentDigest(content),
	}
	return nil
}

func (g *RansomwareWriteBurstGate) matchDecoysLocked(event WriteEvent) []*gateDecoy {
	candidates := []string{normalizePath(event.Path)}
	if event.Operation == operationRename && event.NewPath != "" {
		candidates = append(candidates, normalizePath(event.NewPath))
	}
	seen := make(map[string]struct{})
	matches := make([]*gateDecoy, 0, 2)
	for _, candidate := range candidates {
		decoy := g.decoys[candidate]
		if decoy == nil {
			continue
		}
		if _, duplicated := seen[decoy.Key]; duplicated {
			continue
		}
		seen[decoy.Key] = struct{}{}
		matches = append(matches, decoy)
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].Path < matches[j].Path })
	return matches
}

func decoyContactIsRead(operation string) bool {
	return operation == operationRead || operation == operationDecoyRead || operation == operationStat
}

func (profile *processProfile) verdictLocked() WriteVerdict {
	window := profile.currentWindow()
	verdict := WriteVerdict{
		ProcessID:    profile.ID,
		WindowStart:  profile.CurrentStart,
		DecoyTouched: profile.DecoyTouched,
		Decision:     profile.Decision,
		Paused:       profile.Paused,
		EgressFrozen: profile.EgressFrozen,
		Signal:       profile.Signal,
		Reason:       profile.Reason,
	}
	if window != nil {
		verdict.Writes = window.Writes
		verdict.EntropyDelta = window.EntropyDelta
		verdict.RenameCount = window.RenameCount
		verdict.ExtensionChanges = len(window.ExtensionChanges)
		verdict.DeletesRecreated = window.DeletesRecreated
	}
	return verdict
}

func (g *RansomwareWriteBurstGate) evaluateLocked(profile *processProfile) {
	window := profile.currentWindow()
	entropyOK := window != nil && window.EntropyDelta >= g.cfg.EntropyDeltaThreshold
	renameOK := window != nil && window.RenameCount >= g.cfg.RenameRateThreshold
	decoyOK := profile.DecoyTouched

	switch {
	case entropyOK && renameOK && decoyOK:
		if !profile.Paused {
			profile.Paused = true
			profile.EgressFrozen = true
			profile.Ransomware = true
			g.stats.Ransomware++
			g.stats.Pauses++
		}
		profile.Decision = DecisionRansomware
		profile.Signal = SignalDecoyPriority
		profile.Reason = fmt.Sprintf(
			"triple conditions matched: entropy_delta=%d>=%d, rename_count=%d>=%d, decoy_touched=true",
			window.EntropyDelta, g.cfg.EntropyDeltaThreshold,
			window.RenameCount, g.cfg.RenameRateThreshold,
		)
	case entropyOK && renameOK:
		profile.Decision = DecisionHighConfidence
		profile.Reason = fmt.Sprintf(
			"entropy and rename conditions matched: entropy_delta=%d>=%d, rename_count=%d>=%d",
			window.EntropyDelta, g.cfg.EntropyDeltaThreshold,
			window.RenameCount, g.cfg.RenameRateThreshold,
		)
	case entropyOK:
		profile.Decision = DecisionSuspicious
		profile.Reason = fmt.Sprintf("entropy condition matched: entropy_delta=%d>=%d", window.EntropyDelta, g.cfg.EntropyDeltaThreshold)
	default:
		profile.Decision = DecisionNone
		profile.Reason = "no burst condition reached"
	}
}

func (g *RansomwareWriteBurstGate) addBackupLocked(profile *processProfile, event WriteEvent) {
	size := len(event.Content)
	if size > g.cfg.MaxCopyBytes {
		g.stats.BackupSkipped++
		profile.BackupCompromised = true
		return
	}

	profile.BackupSequence++
	backup := &gateBackup{
		ProcessID: profile.ID,
		Path:      normalizePath(event.Path),
		SizeBytes: size,
		TickMs:    event.TickMs,
		Sequence:  profile.BackupSequence,
		Digest:    contentDigest(event.Content),
		Content:   append([]byte(nil), event.Content...),
	}
	profile.Backups = append(profile.Backups, backup)
	profile.BackupBytes += size

	for profile.BackupBytes > g.cfg.MaxCopyBytes && len(profile.Backups) > 0 {
		oldest := profile.Backups[0]
		profile.Backups = profile.Backups[1:]
		profile.BackupBytes -= oldest.SizeBytes
		g.stats.BackupEvictions++
		profile.BackupCompromised = true
	}
}

// RecordWrite updates one process profile and returns the current judgement.
func (g *RansomwareWriteBurstGate) RecordWrite(event WriteEvent) (WriteVerdict, error) {
	if err := validateEvent(event); err != nil {
		return WriteVerdict{}, err
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.stats.Events++
	profile := g.profiles[event.ProcessID]
	if profile == nil {
		profile = &processProfile{
			ID:           event.ProcessID,
			EpochStart:   event.TickMs,
			CurrentStart: event.TickMs,
			LastTick:     event.TickMs,
			Decision:     DecisionNone,
		}
		profile.Windows = []*gateWindow{newWindow(event.TickMs)}
		g.profiles[event.ProcessID] = profile
	}
	if event.TickMs > profile.LastTick {
		profile.LastTick = event.TickMs
	}

	if profile.Paused {
		return profile.verdictLocked(), fmt.Errorf("%w: process %s", ErrProcessPaused, event.ProcessID)
	}

	window := g.windowForLocked(profile, event.TickMs)
	if matches := g.matchDecoysLocked(event); len(matches) > 0 {
		profile.DecoyTouched = true
		profile.Signal = SignalDecoyPriority
		for _, decoy := range matches {
			g.stats.DecoyHits++
			if decoyContactIsRead(event.Operation) {
				decoy.ReadHits++
			} else {
				decoy.WriteHits++
			}
		}
		g.evaluateLocked(profile)
		return profile.verdictLocked(), nil
	}

	pathKey := normalizePath(event.Path)
	switch event.Operation {
	case operationRename:
		window.RenameCount++
		g.stats.Renames++
		if path.Ext(event.Path) != path.Ext(event.NewPath) {
			window.ExtensionChanges[pathKey] = true
		}
	case operationDelete, operationRemove, operationUnlink:
		window.DeletedPaths[pathKey] = true
	case operationRead, operationStat:
		// Ordinary reads do not contribute to write-burst counters.
	default:
		window.Writes++
		g.stats.Writes++
		if delta := event.EntropyAfter - event.EntropyBefore; delta > 0 {
			window.EntropyDelta += delta
		}
		if window.DeletedPaths[pathKey] {
			window.DeletesRecreated++
			delete(window.DeletedPaths, pathKey)
		}
		if event.Content != nil {
			g.addBackupLocked(profile, event)
		}
	}

	g.evaluateLocked(profile)
	return profile.verdictLocked(), nil
}

// ProcessVerdict returns the current detached profile view.
func (g *RansomwareWriteBurstGate) ProcessVerdict(processID string) (WriteVerdict, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	profile, ok := g.profiles[processID]
	if !ok {
		return WriteVerdict{}, false
	}
	return profile.verdictLocked(), true
}

// PauseState returns whether writes and egress are both frozen.
func (g *RansomwareWriteBurstGate) PauseState(processID string) (PauseState, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	profile, ok := g.profiles[processID]
	if !ok {
		return PauseState{}, false
	}
	return PauseState{
		ProcessID:    profile.ID,
		Paused:       profile.Paused,
		EgressFrozen: profile.EgressFrozen,
		TickMs:       profile.LastTick,
		Ransomware:   profile.Ransomware,
	}, true
}

// Backups returns the retained original copies of one process by sequence.
func (g *RansomwareWriteBurstGate) Backups(processID string) []BackupRef {
	g.mu.RLock()
	defer g.mu.RUnlock()
	profile, ok := g.profiles[processID]
	if !ok {
		return []BackupRef{}
	}
	backups := append([]*gateBackup(nil), profile.Backups...)
	sort.SliceStable(backups, func(i, j int) bool { return backups[i].Sequence < backups[j].Sequence })
	refs := make([]BackupRef, 0, len(backups))
	for _, backup := range backups {
		refs = append(refs, BackupRef{
			ProcessID: backup.ProcessID,
			Path:      backup.Path,
			SizeBytes: backup.SizeBytes,
			TickMs:    backup.TickMs,
			Sequence:  backup.Sequence,
		})
	}
	return refs
}

// RestoreBatch rolls the retained originals back in sequence order.
func (g *RansomwareWriteBurstGate) RestoreBatch(processID string) (RestoreResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	profile, ok := g.profiles[processID]
	if !ok {
		return RestoreResult{}, fmt.Errorf("%w: %s", ErrUnknownProcess, processID)
	}
	if !profile.Paused {
		return RestoreResult{}, fmt.Errorf("%w: %s", ErrNotPaused, processID)
	}
	if len(profile.Backups) == 0 {
		return RestoreResult{}, fmt.Errorf("%w: %s", ErrNoBackups, processID)
	}

	backups := append([]*gateBackup(nil), profile.Backups...)
	sort.SliceStable(backups, func(i, j int) bool { return backups[i].Sequence < backups[j].Sequence })
	files := make([]RestoredFile, 0, len(backups))
	totalBytes := 0
	for _, backup := range backups {
		files = append(files, RestoredFile{
			Path:    backup.Path,
			Content: append([]byte(nil), backup.Content...),
		})
		totalBytes += len(backup.Content)
	}
	g.stats.Restores++
	return RestoreResult{ProcessID: processID, Files: files, TotalBytes: totalBytes}, nil
}

func backupCompleteLocked(profile *processProfile) bool {
	if len(profile.Backups) == 0 || profile.BackupCompromised {
		return false
	}
	for _, backup := range profile.Backups {
		if backup.SizeBytes != len(backup.Content) || contentDigest(backup.Content) != backup.Digest {
			return false
		}
	}
	return true
}

// ConfirmFalsePositive releases a pause only when every original copy is intact.
func (g *RansomwareWriteBurstGate) ConfirmFalsePositive(processID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	profile, ok := g.profiles[processID]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownProcess, processID)
	}
	if !profile.Paused {
		return fmt.Errorf("%w: %s", ErrNotPaused, processID)
	}
	if !backupCompleteLocked(profile) {
		return fmt.Errorf("%w: %s", ErrBackupIncomplete, processID)
	}

	profile.Paused = false
	profile.EgressFrozen = false
	profile.Ransomware = false
	profile.Decision = DecisionNone
	profile.Reason = "false positive confirmed; observation window reset"
	profile.Windows = nil
	profile.CurrentStart = 0
	profile.EpochStart = 0
	g.stats.Released++
	return nil
}

// ExpireProfiles drops idle profiles that are not paused.
func (g *RansomwareWriteBurstGate) ExpireProfiles(tickMs int64) []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	expired := make([]string, 0)
	for processID, profile := range g.profiles {
		if profile.Paused {
			continue
		}
		inactive := tickMs - profile.LastTick
		if inactive < 0 {
			continue
		}
		if inactive > g.cfg.WindowMs && inactive-g.cfg.WindowMs > g.cfg.WindowMs {
			expired = append(expired, processID)
			delete(g.profiles, processID)
			g.stats.Expired++
		}
	}
	sort.Strings(expired)
	return expired
}

// Decoys returns registered decoy files ordered by path.
func (g *RansomwareWriteBurstGate) Decoys() []DecoyRef {
	g.mu.RLock()
	defer g.mu.RUnlock()
	decoys := make([]*gateDecoy, 0, len(g.decoys))
	for _, decoy := range g.decoys {
		decoys = append(decoys, decoy)
	}
	sort.Slice(decoys, func(i, j int) bool { return decoys[i].Path < decoys[j].Path })
	refs := make([]DecoyRef, 0, len(decoys))
	for _, decoy := range decoys {
		refs = append(refs, DecoyRef{
			Path:      decoy.Path,
			Digest:    decoy.Digest,
			ReadHits:  decoy.ReadHits,
			WriteHits: decoy.WriteHits,
		})
	}
	return refs
}

// Stats returns cumulative counters plus live gauges.
func (g *RansomwareWriteBurstGate) Stats() BurstStats {
	g.mu.RLock()
	defer g.mu.RUnlock()
	stats := g.stats
	stats.Decoys = len(g.decoys)
	stats.BackupBytes = 0
	for _, profile := range g.profiles {
		stats.BackupBytes += profile.BackupBytes
	}
	return stats
}

// Snapshot serializes profiles, originals, decoys and counters.
func (g *RansomwareWriteBurstGate) Snapshot() ([]byte, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	payload := snapshotPayload{Version: snapshotVersion, Stats: g.stats}
	for _, decoy := range g.decoys {
		payload.Decoys = append(payload.Decoys, decoy)
	}
	sort.Slice(payload.Decoys, func(i, j int) bool { return payload.Decoys[i].Path < payload.Decoys[j].Path })
	for _, profile := range g.profiles {
		payload.Profiles = append(payload.Profiles, profile)
	}
	sort.Slice(payload.Profiles, func(i, j int) bool { return payload.Profiles[i].ID < payload.Profiles[j].ID })

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode gate snapshot: %w", err)
	}
	return data, nil
}

func validateSnapshot(payload *snapshotPayload) error {
	if payload.Version != snapshotVersion {
		return fmt.Errorf("%w: unsupported version %d", ErrBadSnapshot, payload.Version)
	}

	decoyKeys := make(map[string]struct{}, len(payload.Decoys))
	for _, decoy := range payload.Decoys {
		if decoy == nil || decoy.Path == "" {
			return fmt.Errorf("%w: decoy entry is missing path", ErrBadSnapshot)
		}
		if decoy.Key == "" {
			decoy.Key = normalizePath(decoy.Path)
		}
		if decoy.Digest == "" {
			return fmt.Errorf("%w: decoy %s is missing digest", ErrBadSnapshot, decoy.Path)
		}
		if _, exists := decoyKeys[decoy.Key]; exists {
			return fmt.Errorf("%w: duplicate decoy %s", ErrBadSnapshot, decoy.Path)
		}
		decoyKeys[decoy.Key] = struct{}{}
	}

	profileIDs := make(map[string]struct{}, len(payload.Profiles))
	for _, profile := range payload.Profiles {
		if profile == nil || profile.ID == "" {
			return fmt.Errorf("%w: profile entry is missing id", ErrBadSnapshot)
		}
		if _, exists := profileIDs[profile.ID]; exists {
			return fmt.Errorf("%w: duplicate profile %s", ErrBadSnapshot, profile.ID)
		}
		profileIDs[profile.ID] = struct{}{}
		if profile.Paused != profile.EgressFrozen || profile.Paused != profile.Ransomware {
			return fmt.Errorf("%w: pause and egress state is inconsistent for %s", ErrBadSnapshot, profile.ID)
		}

		windowStarts := make(map[int64]struct{}, len(profile.Windows))
		for _, window := range profile.Windows {
			if window == nil {
				return fmt.Errorf("%w: nil window for %s", ErrBadSnapshot, profile.ID)
			}
			windowStarts[window.Start] = struct{}{}
		}
		if profile.CurrentStart != 0 {
			if _, exists := windowStarts[profile.CurrentStart]; !exists {
				return fmt.Errorf("%w: current window missing for %s", ErrBadSnapshot, profile.ID)
			}
		}

		sequences := make(map[int]struct{}, len(profile.Backups))
		for _, backup := range profile.Backups {
			if backup == nil || backup.Path == "" || backup.Sequence <= 0 || backup.SizeBytes < 0 {
				return fmt.Errorf("%w: invalid backup entry for %s", ErrBadSnapshot, profile.ID)
			}
			if backup.ProcessID != profile.ID {
				return fmt.Errorf("%w: backup owner mismatch for %s", ErrBadSnapshot, profile.ID)
			}
			if _, exists := sequences[backup.Sequence]; exists {
				return fmt.Errorf("%w: duplicate backup sequence for %s", ErrBadSnapshot, profile.ID)
			}
			sequences[backup.Sequence] = struct{}{}
			if backup.SizeBytes != len(backup.Content) || contentDigest(backup.Content) != backup.Digest {
				return fmt.Errorf("%w: backup content is damaged for %s/%s", ErrBadSnapshot, profile.ID, backup.Path)
			}
		}
	}
	return nil
}

// Restore reloads profiles, originals and decoys from a snapshot.
func (g *RansomwareWriteBurstGate) Restore(data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("%w: empty payload", ErrBadSnapshot)
	}
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshot(&payload); err != nil {
		return err
	}

	profiles := make(map[string]*processProfile, len(payload.Profiles))
	for _, profile := range payload.Profiles {
		profiles[profile.ID] = profile
	}
	decoys := make(map[string]*gateDecoy, len(payload.Decoys))
	for _, decoy := range payload.Decoys {
		decoys[decoy.Key] = decoy
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.profiles = profiles
	g.decoys = decoys
	g.stats = payload.Stats
	return nil
}
