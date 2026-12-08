package task

import (
	"errors"
)

var errNotImplemented = errors.New("not implemented")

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

// RansomwareWriteBurstGate scores write bursts per process and only pauses a
// process when entropy, rename rate and decoy contact all fire together.
type RansomwareWriteBurstGate struct{}

// NewRansomwareWriteBurstGate validates the configuration.
func NewRansomwareWriteBurstGate(cfg BurstConfig) (*RansomwareWriteBurstGate, error) {
	return nil, errNotImplemented
}

// RegisterDecoy registers a decoy file; reading or writing it raises a signal.
func (g *RansomwareWriteBurstGate) RegisterDecoy(path string, content []byte) error {
	return errNotImplemented
}

// RecordWrite updates one process profile and returns the current judgement.
func (g *RansomwareWriteBurstGate) RecordWrite(event WriteEvent) (WriteVerdict, error) {
	return WriteVerdict{}, errNotImplemented
}

// ProcessVerdict returns the current detached profile view.
func (g *RansomwareWriteBurstGate) ProcessVerdict(processID string) (WriteVerdict, bool) {
	return WriteVerdict{}, false
}

// PauseState returns whether writes and egress are both frozen.
func (g *RansomwareWriteBurstGate) PauseState(processID string) (PauseState, bool) {
	return PauseState{}, false
}

// Backups returns the retained original copies of one process by sequence.
func (g *RansomwareWriteBurstGate) Backups(processID string) []BackupRef {
	return nil
}

// RestoreBatch rolls the retained originals back in sequence order.
func (g *RansomwareWriteBurstGate) RestoreBatch(processID string) (RestoreResult, error) {
	return RestoreResult{}, errNotImplemented
}

// ConfirmFalsePositive releases a pause only when every original copy is intact.
func (g *RansomwareWriteBurstGate) ConfirmFalsePositive(processID string) error {
	return errNotImplemented
}

// ExpireProfiles drops idle profiles that are not paused.
func (g *RansomwareWriteBurstGate) ExpireProfiles(tickMs int64) []string {
	return nil
}

// Decoys returns registered decoy files ordered by path.
func (g *RansomwareWriteBurstGate) Decoys() []DecoyRef {
	return nil
}

// Stats returns cumulative counters plus live gauges.
func (g *RansomwareWriteBurstGate) Stats() BurstStats {
	return BurstStats{}
}

// Snapshot serializes profiles, originals, decoys and counters.
func (g *RansomwareWriteBurstGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore reloads profiles, originals and decoys from a snapshot.
func (g *RansomwareWriteBurstGate) Restore(data []byte) error {
	return errNotImplemented
}
