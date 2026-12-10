package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
)

// Errors reported by the achievement index.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrAchievementExists  = errors.New("achievement already defined")
	ErrAchievementMissing = errors.New("achievement not found")
	ErrAchievementState   = errors.New("achievement is not in a usable state")
	ErrAchievementLimit   = errors.New("achievement definition budget reached")
	ErrConditionLimit     = errors.New("condition count exceeds the configured limit")
	ErrProgressLimit      = errors.New("progress record budget reached")
	ErrPlayerLimit        = errors.New("player budget reached")
	ErrUnlockIncomplete   = errors.New("achievement conditions are not complete")
	ErrAlreadyUnlocked    = errors.New("achievement is already unlocked")
	ErrBatchBudget        = errors.New("event batch exceeds the configured limit")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Progress states kept by the index.
const (
	ProgressActive   = "active"
	ProgressComplete = "complete"
	ProgressUnlocked = "unlocked"
)

// AchievementConfig bounds one achievement index.
type AchievementConfig struct {
	MaxAchievements int
	MaxPlayers      int
	MaxProgress     int
	MaxConditions   int
	MaxEventBatch   int
	ProbeBudget     int
	ReclaimBudget   int
}

// ConditionSpec is one condition of an achievement definition.
type ConditionSpec struct {
	Key    string
	Target int64
}

// AchievementSpec asks to define one achievement.
type AchievementSpec struct {
	AchievementID string
	Name          string
	Conditions    []ConditionSpec
}

// Achievement is the externally visible summary of one definition.
type Achievement struct {
	AchievementID string
	Name          string
	Conditions    int
	Unlocked      int
	Retired       bool
	Generation    uint64
}

// ProgressEvent asks to advance one condition key for one player.
type ProgressEvent struct {
	PlayerID string
	Key      string
	Amount   int64
}

// Progress is the externally visible state of one player's progress in one
// achievement. Per condition counters stay inside the index.
type Progress struct {
	PlayerID      string
	AchievementID string
	State         string
	Met           int
	Conditions    int
	Version       uint64
	Sequence      uint64
	UnlockOrder   uint64
}

// ConditionStatus reports one condition of one player and achievement.
type ConditionStatus struct {
	AchievementID string
	Key           string
	Current       int64
	Target        int64
	Met           bool
}

// ApplyReport counts what one event did.
type ApplyReport struct {
	PlayerID  string
	Key       string
	Updated   int
	Completed int
	Sequence  uint64
}

// BatchApplyReport counts what one event batch did.
type BatchApplyReport struct {
	Applied   int
	Updated   int
	Completed int
}

// UnlockReport is the outcome of one unlock attempt.
type UnlockReport struct {
	PlayerID      string
	AchievementID string
	Unlocked      bool
	Met           int
	Conditions    int
	Comparisons   int
}

// CompactReport is the outcome of one compaction pass.
type CompactReport struct {
	Removed    int
	Remaining  int
	Generation uint64
}

// AchievementStats counts the activity of one achievement index.
type AchievementStats struct {
	Achievements    int
	Players         int
	ProgressRecords int
	Unlocked        int
	Retired         int
	EventsTotal     int64
	UpdatesTotal    int64
	UnlocksTotal    int64
	RejectedTotal   int64
	ReclaimedTotal  int64
	Generation      uint64
	Sequence        uint64
}

type achievementRecord struct {
	spec          AchievementSpec
	retired       bool
	unlocked      int
	order         uint64
	retireOrder   uint64
	progressCount int
}

type progressState struct {
	playerID      string
	achievementID string
	counters      []int64
	metCount      int
	unlocked      bool
	version       uint64
	sequence      uint64
	unlockOrder   uint64
}

type conditionRef struct {
	achievementID string
	index         int
}

type progressKey struct {
	playerID      string
	achievementID string
}

type compactTarget struct {
	playerID      string
	achievementID string
	retireOrder   uint64
}

// AchievementProgressIndex couples the progress ledger with the condition
// index over one shared sequence, player and record budgets and generation.
type AchievementProgressIndex struct {
	cfg                AchievementConfig
	mu                 sync.Mutex
	generation         uint64
	sequence           uint64
	unlockSequence     uint64
	definitionSequence uint64
	retirementSequence uint64
	achievements       map[string]*achievementRecord
	order              []string
	retiredOrder       []string
	conditionIndex     map[string][]conditionRef
	progress           map[string]map[string]*progressState
	playerOrder        map[string][]string
	playerIDs          []string
	unlockedOrder      map[string][]string
	lastCompact        CompactReport
	stats              AchievementStats
}

// NewAchievementProgressIndex builds an empty index with the given bounds.
func NewAchievementProgressIndex(cfg AchievementConfig) *AchievementProgressIndex {
	return &AchievementProgressIndex{
		cfg:            cfg,
		generation:     1,
		achievements:   make(map[string]*achievementRecord),
		conditionIndex: make(map[string][]conditionRef),
		progress:       make(map[string]map[string]*progressState),
		playerOrder:    make(map[string][]string),
		unlockedOrder:  make(map[string][]string),
		stats:          AchievementStats{Generation: 1},
	}
}

// Config returns the bounds the index was built with.
func (a *AchievementProgressIndex) Config() AchievementConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// Configure replaces the bounds, advances the generation and keeps every
// definition and progress record. Invalid bounds are rejected unchanged.
func (a *AchievementProgressIndex) Configure(cfg AchievementConfig) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !validAchievementConfig(cfg) {
		a.stats.RejectedTotal++
		return ErrInvalidArgument
	}

	a.cfg = cfg
	a.generation++
	a.stats.Generation = a.generation
	return nil
}

// Generation reports the current configuration generation.
func (a *AchievementProgressIndex) Generation() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.generation
}

// Sequence reports the latest accepted event sequence.
func (a *AchievementProgressIndex) Sequence() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sequence
}

// Define registers one achievement definition and adds each condition to the
// event key index. The identifier must be new, the name must be set, the
// definition must carry one through MaxConditions conditions, every key must
// be set, every target must be positive and a definition may not repeat a key.
func (a *AchievementProgressIndex) Define(spec AchievementSpec) (Achievement, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if err := validateAchievementSpec(spec, a.cfg.MaxConditions); err != nil {
		a.stats.RejectedTotal++
		return Achievement{}, err
	}

	achievementID := spec.AchievementID
	if _, exists := a.achievements[achievementID]; exists {
		a.stats.RejectedTotal++
		return Achievement{}, ErrAchievementExists
	}
	if a.cfg.MaxAchievements <= 0 || len(a.achievements) >= a.cfg.MaxAchievements {
		a.stats.RejectedTotal++
		return Achievement{}, ErrAchievementLimit
	}

	a.definitionSequence++
	record := &achievementRecord{
		spec:  cloneAchievementSpec(spec),
		order: a.definitionSequence,
	}
	a.achievements[achievementID] = record
	a.order = append(a.order, achievementID)

	for conditionIndex, condition := range record.spec.Conditions {
		ref := conditionRef{achievementID: achievementID, index: conditionIndex}
		a.conditionIndex[condition.Key] = append(a.conditionIndex[condition.Key], ref)
	}

	return a.achievementSummaryLocked(record), nil
}

// Achievement reports one definition, retired definitions included.
func (a *AchievementProgressIndex) Achievement(achievementID string) (Achievement, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	record, ok := a.achievements[achievementID]
	if !ok {
		return Achievement{}, false
	}
	return a.achievementSummaryLocked(record), true
}

// Achievements reports every definition in registration order.
func (a *AchievementProgressIndex) Achievements() []Achievement {
	a.mu.Lock()
	defer a.mu.Unlock()

	achievements := make([]Achievement, 0, len(a.order))
	for _, achievementID := range a.order {
		if record, ok := a.achievements[achievementID]; ok {
			achievements = append(achievements, a.achievementSummaryLocked(record))
		}
	}
	return achievements
}

// Retire marks one achievement as retired. Retired definitions keep their
// progress queryable, stop receiving event updates and reject further unlocks.
func (a *AchievementProgressIndex) Retire(achievementID string) (Achievement, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if achievementID == "" {
		a.stats.RejectedTotal++
		return Achievement{}, ErrInvalidArgument
	}
	record, ok := a.achievements[achievementID]
	if !ok {
		a.stats.RejectedTotal++
		return Achievement{}, ErrAchievementMissing
	}

	if !record.retired {
		record.retired = true
		a.retirementSequence++
		record.retireOrder = a.retirementSequence
		a.retiredOrder = append(a.retiredOrder, achievementID)
		a.stats.Retired++
	}
	return a.achievementSummaryLocked(record), nil
}

// Apply advances every condition indexed under one event key for one player.
// The player, key and a positive amount are required; the player and progress
// record budgets must have room for any newly created records. Conditions of
// retired definitions are skipped, and a key without indexed conditions is
// accepted while updating nothing.
func (a *AchievementProgressIndex) Apply(event ProgressEvent) (ApplyReport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if err := validateProgressEvent(event); err != nil {
		a.stats.RejectedTotal++
		return ApplyReport{}, err
	}
	if err := a.checkBatchCapacityLocked([]ProgressEvent{event}); err != nil {
		a.stats.RejectedTotal++
		return ApplyReport{}, err
	}

	batchReport := a.commitEventsLocked([]ProgressEvent{event})
	return ApplyReport{
		PlayerID:  event.PlayerID,
		Key:       event.Key,
		Updated:   batchReport.Updated,
		Completed: batchReport.Completed,
		Sequence:  a.sequence,
	}, nil
}

// ApplyBatch validates and applies one batch atomically. An empty batch, more
// events than the batch limit, or any invalid event rejects the whole batch
// with the matching error and changes nothing.
func (a *AchievementProgressIndex) ApplyBatch(events []ProgressEvent) (BatchApplyReport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if len(events) == 0 {
		a.stats.RejectedTotal++
		return BatchApplyReport{}, ErrInvalidArgument
	}
	if a.cfg.MaxEventBatch <= 0 || len(events) > a.cfg.MaxEventBatch {
		a.stats.RejectedTotal++
		return BatchApplyReport{}, ErrBatchBudget
	}
	for _, event := range events {
		if err := validateProgressEvent(event); err != nil {
			a.stats.RejectedTotal++
			return BatchApplyReport{}, err
		}
	}
	if err := a.checkBatchCapacityLocked(events); err != nil {
		a.stats.RejectedTotal++
		return BatchApplyReport{}, err
	}

	return a.commitEventsLocked(events), nil
}

// ProgressOf reports one player's progress in one achievement.
func (a *AchievementProgressIndex) ProgressOf(playerID, achievementID string) (Progress, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()

	progress := a.progress[playerID][achievementID]
	if progress == nil {
		return Progress{}, false
	}
	return a.progressProjectionLocked(progress), true
}

// PlayerProgress reports every progress record of one player in definition
// registration order.
func (a *AchievementProgressIndex) PlayerProgress(playerID string) []Progress {
	a.mu.Lock()
	defer a.mu.Unlock()

	achievementIDs := a.playerOrder[playerID]
	result := make([]Progress, 0, len(achievementIDs))
	for _, achievementID := range achievementIDs {
		progress := a.progress[playerID][achievementID]
		if progress != nil {
			result = append(result, a.progressProjectionLocked(progress))
		}
	}
	return result
}

// Conditions reports the per condition status of one player and achievement.
// An unknown achievement is rejected with ErrAchievementMissing; a player
// without progress reports zero current values.
func (a *AchievementProgressIndex) Conditions(playerID, achievementID string) ([]ConditionStatus, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	record, ok := a.achievements[achievementID]
	if !ok {
		a.stats.RejectedTotal++
		return nil, ErrAchievementMissing
	}

	progress := a.progress[playerID][achievementID]
	result := make([]ConditionStatus, 0, len(record.spec.Conditions))
	for index, condition := range record.spec.Conditions {
		current := int64(0)
		if progress != nil && index < len(progress.counters) {
			current = progress.counters[index]
		}
		result = append(result, ConditionStatus{
			AchievementID: achievementID,
			Key:           condition.Key,
			Current:       current,
			Target:        condition.Target,
			Met:           current >= condition.Target,
		})
	}
	return result, nil
}

// ConditionHits reports the condition status of every achievement indexed under
// one event key for one player, in definition registration order.
func (a *AchievementProgressIndex) ConditionHits(playerID, key string) ([]ConditionStatus, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if playerID == "" || key == "" {
		a.stats.RejectedTotal++
		return nil, ErrInvalidArgument
	}

	refs := a.conditionIndex[key]
	result := make([]ConditionStatus, 0, len(refs))
	for _, ref := range refs {
		record, ok := a.achievements[ref.achievementID]
		if !ok || ref.index >= len(record.spec.Conditions) {
			continue
		}
		condition := record.spec.Conditions[ref.index]
		current := int64(0)
		if progress := a.progress[playerID][ref.achievementID]; progress != nil && ref.index < len(progress.counters) {
			current = progress.counters[ref.index]
		}
		result = append(result, ConditionStatus{
			AchievementID: ref.achievementID,
			Key:           condition.Key,
			Current:       current,
			Target:        condition.Target,
			Met:           current >= condition.Target,
		})
	}
	return result, nil
}

// Unlock marks one complete achievement as unlocked. The achievement must not
// be retired, the progress must exist and every condition must be met; a
// repeated unlock is rejected with ErrAlreadyUnlocked.
func (a *AchievementProgressIndex) Unlock(playerID, achievementID string) (UnlockReport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	report := UnlockReport{PlayerID: playerID, AchievementID: achievementID}
	if playerID == "" || achievementID == "" {
		a.stats.RejectedTotal++
		return report, ErrInvalidArgument
	}

	record, ok := a.achievements[achievementID]
	if !ok {
		a.stats.RejectedTotal++
		return report, ErrAchievementMissing
	}
	report.Conditions = len(record.spec.Conditions)

	if record.retired {
		a.stats.RejectedTotal++
		return report, ErrAchievementState
	}

	progress := a.progress[playerID][achievementID]
	if progress == nil {
		a.stats.RejectedTotal++
		return report, ErrUnlockIncomplete
	}
	if progress.unlocked {
		a.stats.RejectedTotal++
		return report, ErrAlreadyUnlocked
	}

	met := 0
	comparisons := 0
	allMet := true
	for index, condition := range record.spec.Conditions {
		comparisons++
		if comparisons > a.cfg.ProbeBudget {
			a.stats.RejectedTotal++
			report.Met = met
			report.Comparisons = comparisons
			return report, ErrConditionLimit
		}

		current := progress.counters[index]
		if current >= condition.Target {
			met++
		} else {
			allMet = false
			break
		}
	}

	report.Met = met
	report.Comparisons = comparisons
	if !allMet {
		a.stats.RejectedTotal++
		return report, ErrUnlockIncomplete
	}

	a.unlockSequence++
	progress.unlocked = true
	progress.unlockOrder = a.unlockSequence
	progress.metCount = len(record.spec.Conditions)
	record.unlocked++
	a.stats.Unlocked++
	a.stats.UnlocksTotal++
	a.unlockedOrder[playerID] = append(a.unlockedOrder[playerID], achievementID)

	report.Unlocked = true
	report.Met = report.Conditions
	return report, nil
}

// Unlocked reports the unlocked progress of one player in unlock order.
func (a *AchievementProgressIndex) Unlocked(playerID string) []Progress {
	a.mu.Lock()
	defer a.mu.Unlock()

	achievementIDs := a.unlockedOrder[playerID]
	result := make([]Progress, 0, len(achievementIDs))
	for _, achievementID := range achievementIDs {
		progress := a.progress[playerID][achievementID]
		if progress != nil && progress.unlocked {
			result = append(result, a.progressProjectionLocked(progress))
		}
	}
	return result
}

// UnlockedCount reports how many achievements one player unlocked.
func (a *AchievementProgressIndex) UnlockedCount(playerID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.unlockedOrder[playerID])
}

// IsUnlocked reports whether one player unlocked one achievement.
func (a *AchievementProgressIndex) IsUnlocked(playerID, achievementID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	progress := a.progress[playerID][achievementID]
	return progress != nil && progress.unlocked
}

// TotalProgress reports how many progress records the index holds.
func (a *AchievementProgressIndex) TotalProgress() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stats.ProgressRecords
}

// PlayerCount reports how many players hold at least one progress record.
func (a *AchievementProgressIndex) PlayerCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.progress)
}

// Compact removes progress records of retired achievements, up to
// ReclaimBudget per pass. A retired definition is removed together with its
// condition index entries once its last progress record is gone.
func (a *AchievementProgressIndex) Compact() (CompactReport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.cfg.ReclaimBudget <= 0 {
		a.stats.RejectedTotal++
		return CompactReport{}, ErrInvalidArgument
	}

	candidates := make([]compactTarget, 0)
	for playerID, playerProgress := range a.progress {
		for achievementID, progress := range playerProgress {
			record := a.achievements[achievementID]
			if record == nil || !record.retired || progress == nil {
				continue
			}
			candidates = append(candidates, compactTarget{
				playerID:      playerID,
				achievementID: achievementID,
				retireOrder:   record.retireOrder,
			})
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].retireOrder != candidates[j].retireOrder {
			return candidates[i].retireOrder < candidates[j].retireOrder
		}
		if candidates[i].achievementID != candidates[j].achievementID {
			return candidates[i].achievementID < candidates[j].achievementID
		}
		return candidates[i].playerID < candidates[j].playerID
	})

	limit := a.cfg.ReclaimBudget
	if limit > len(candidates) {
		limit = len(candidates)
	}

	removed := 0
	for index := 0; index < limit; index++ {
		target := candidates[index]
		a.deleteProgressLocked(target.playerID, target.achievementID)
		removed++

		record := a.achievements[target.achievementID]
		if record != nil && record.progressCount == 0 {
			a.removeAchievementDefinitionLocked(target.achievementID)
		}
	}

	for _, achievementID := range append([]string(nil), a.retiredOrder...) {
		record := a.achievements[achievementID]
		if record != nil && record.retired && record.progressCount == 0 {
			a.removeAchievementDefinitionLocked(achievementID)
		}
	}

	remainingRetired := make([]string, 0, len(a.retiredOrder))
	for _, achievementID := range a.retiredOrder {
		record, ok := a.achievements[achievementID]
		if ok && record.retired {
			remainingRetired = append(remainingRetired, achievementID)
		}
	}
	a.retiredOrder = remainingRetired

	report := CompactReport{
		Removed:    removed,
		Remaining:  a.stats.ProgressRecords,
		Generation: a.generation,
	}
	a.lastCompact = report
	a.stats.ReclaimedTotal += int64(removed)
	return report, nil
}

// LastCompact reports the outcome of the latest compaction pass.
func (a *AchievementProgressIndex) LastCompact() CompactReport {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastCompact
}

// Stats reports the counters of the progress ledger and condition index.
func (a *AchievementProgressIndex) Stats() AchievementStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.currentStatsLocked()
}

// Snapshot exports definitions, conditions, progress counters and counters as
// opaque bytes.
func (a *AchievementProgressIndex) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	payload := achievementSnapshotPayload{
		Version:            snapshotVersion,
		Config:             a.cfg,
		Generation:         a.generation,
		Sequence:           a.sequence,
		UnlockSequence:     a.unlockSequence,
		DefinitionSequence: a.definitionSequence,
		RetirementSequence: a.retirementSequence,
		RetiredOrder:       append([]string(nil), a.retiredOrder...),
		LastCompact:        a.lastCompact,
		Stats:              a.currentStatsLocked(),
	}

	for _, achievementID := range a.order {
		record := a.achievements[achievementID]
		if record == nil {
			continue
		}
		payload.Achievements = append(payload.Achievements, achievementSnapshot{
			Spec:        cloneAchievementSpec(record.spec),
			Retired:     record.retired,
			Unlocked:    record.unlocked,
			Order:       record.order,
			RetireOrder: record.retireOrder,
		})
	}

	for _, playerID := range a.playerIDs {
		for _, achievementID := range a.playerOrder[playerID] {
			progress := a.progress[playerID][achievementID]
			if progress == nil {
				continue
			}
			payload.Progress = append(payload.Progress, progressSnapshot{
				PlayerID:      progress.playerID,
				AchievementID: progress.achievementID,
				Counters:      cloneInt64Slice(progress.counters),
				Unlocked:      progress.unlocked,
				Version:       progress.version,
				Sequence:      progress.sequence,
				UnlockOrder:   progress.unlockOrder,
			})
		}
	}

	data, err := marshalAchievementSnapshot(payload)
	if err != nil {
		a.stats.RejectedTotal++
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore replaces the whole index with an opaque snapshot atomically. A
// malformed snapshot is rejected without changing the current index.
func (a *AchievementProgressIndex) Restore(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	payload, err := decodeSnapshotPayload(data)
	if err != nil {
		return err
	}
	restored, err := buildSnapshotIndex(payload)
	if err != nil {
		return err
	}

	a.cfg = restored.cfg
	a.generation = restored.generation
	a.sequence = restored.sequence
	a.unlockSequence = restored.unlockSequence
	a.definitionSequence = restored.definitionSequence
	a.retirementSequence = restored.retirementSequence
	a.achievements = restored.achievements
	a.order = restored.order
	a.retiredOrder = restored.retiredOrder
	a.conditionIndex = restored.conditionIndex
	a.progress = restored.progress
	a.playerOrder = restored.playerOrder
	a.playerIDs = restored.playerIDs
	a.unlockedOrder = restored.unlockedOrder
	a.lastCompact = restored.lastCompact
	a.stats = restored.stats
	return nil
}

const snapshotVersion = 1

type achievementSnapshot struct {
	Spec        AchievementSpec
	Retired     bool
	Unlocked    int
	Order       uint64
	RetireOrder uint64
}

type progressSnapshot struct {
	PlayerID      string
	AchievementID string
	Counters      []int64
	Unlocked      bool
	Version       uint64
	Sequence      uint64
	UnlockOrder   uint64
}

type achievementSnapshotPayload struct {
	Version            int
	Config             AchievementConfig
	Generation         uint64
	Sequence           uint64
	UnlockSequence     uint64
	DefinitionSequence uint64
	RetirementSequence uint64
	Achievements       []achievementSnapshot
	Progress           []progressSnapshot
	RetiredOrder       []string
	LastCompact        CompactReport
	Stats              AchievementStats
}

func validAchievementConfig(cfg AchievementConfig) bool {
	return cfg.MaxAchievements > 0 &&
		cfg.MaxPlayers > 0 &&
		cfg.MaxProgress > 0 &&
		cfg.MaxConditions > 0 &&
		cfg.MaxEventBatch > 0 &&
		cfg.ProbeBudget >= cfg.MaxConditions &&
		cfg.ReclaimBudget > 0
}

func validateAchievementSpec(spec AchievementSpec, maxConditions int) error {
	if spec.AchievementID == "" || spec.Name == "" {
		return ErrInvalidArgument
	}
	if len(spec.Conditions) == 0 || maxConditions <= 0 || len(spec.Conditions) > maxConditions {
		return errors.Join(ErrInvalidArgument, ErrConditionLimit)
	}

	seenKeys := make(map[string]struct{}, len(spec.Conditions))
	for _, condition := range spec.Conditions {
		if condition.Key == "" || condition.Target <= 0 {
			return ErrInvalidArgument
		}
		if _, repeated := seenKeys[condition.Key]; repeated {
			return ErrInvalidArgument
		}
		seenKeys[condition.Key] = struct{}{}
	}
	return nil
}

func validateProgressEvent(event ProgressEvent) error {
	if event.PlayerID == "" || event.Key == "" || event.Amount <= 0 {
		return ErrInvalidArgument
	}
	return nil
}

func cloneAchievementSpec(spec AchievementSpec) AchievementSpec {
	cloned := spec
	cloned.Conditions = cloneConditionSpecSlice(spec.Conditions)
	return cloned
}

func cloneConditionSpecSlice(conditions []ConditionSpec) []ConditionSpec {
	if conditions == nil {
		return nil
	}
	return append(make([]ConditionSpec, 0, len(conditions)), conditions...)
}

func cloneInt64Slice(values []int64) []int64 {
	if values == nil {
		return nil
	}
	return append(make([]int64, 0, len(values)), values...)
}

func addSaturating(current, amount int64) int64 {
	if current > math.MaxInt64-amount {
		return math.MaxInt64
	}
	return current + amount
}

func removeStringSlice(values []string, target string) []string {
	for index, value := range values {
		if value == target {
			return append(values[:index], values[index+1:]...)
		}
	}
	return values
}

func (a *AchievementProgressIndex) achievementSummaryLocked(record *achievementRecord) Achievement {
	return Achievement{
		AchievementID: record.spec.AchievementID,
		Name:          record.spec.Name,
		Conditions:    len(record.spec.Conditions),
		Unlocked:      record.unlocked,
		Retired:       record.retired,
		Generation:    a.generation,
	}
}

func (a *AchievementProgressIndex) progressProjectionLocked(progress *progressState) Progress {
	state := ProgressActive
	conditions := len(progress.counters)
	if progress.unlocked {
		state = ProgressUnlocked
	} else if progress.metCount == conditions {
		state = ProgressComplete
	}
	return Progress{
		PlayerID:      progress.playerID,
		AchievementID: progress.achievementID,
		State:         state,
		Met:           progress.metCount,
		Conditions:    conditions,
		Version:       progress.version,
		Sequence:      progress.sequence,
		UnlockOrder:   progress.unlockOrder,
	}
}

func (a *AchievementProgressIndex) currentStatsLocked() AchievementStats {
	stats := a.stats
	stats.Achievements = len(a.achievements)
	stats.Players = len(a.progress)
	stats.ProgressRecords = a.stats.ProgressRecords
	stats.Unlocked = a.stats.Unlocked
	stats.Retired = a.stats.Retired
	stats.Generation = a.generation
	stats.Sequence = a.sequence
	return stats
}

func (a *AchievementProgressIndex) checkBatchCapacityLocked(events []ProgressEvent) error {
	newPlayers := make(map[string]struct{})
	newRecords := make(map[progressKey]struct{})

	for _, event := range events {
		for _, ref := range a.conditionIndex[event.Key] {
			record := a.achievements[ref.achievementID]
			if record == nil || record.retired {
				continue
			}
			if a.progress[event.PlayerID] != nil && a.progress[event.PlayerID][ref.achievementID] != nil {
				continue
			}
			newRecords[progressKey{playerID: event.PlayerID, achievementID: ref.achievementID}] = struct{}{}
			if _, exists := a.progress[event.PlayerID]; !exists {
				newPlayers[event.PlayerID] = struct{}{}
			}
		}
	}

	if a.cfg.MaxPlayers > 0 && len(a.progress)+len(newPlayers) > a.cfg.MaxPlayers {
		return ErrPlayerLimit
	}
	if a.cfg.MaxProgress > 0 && a.stats.ProgressRecords+len(newRecords) > a.cfg.MaxProgress {
		return ErrProgressLimit
	}
	return nil
}

func (a *AchievementProgressIndex) addPlayerProgressOrderLocked(playerID, achievementID string, order uint64) {
	achievementIDs := a.playerOrder[playerID]
	insertAt := sort.Search(len(achievementIDs), func(index int) bool {
		record := a.achievements[achievementIDs[index]]
		return record == nil || record.order >= order
	})
	achievementIDs = append(achievementIDs, "")
	copy(achievementIDs[insertAt+1:], achievementIDs[insertAt:])
	achievementIDs[insertAt] = achievementID
	a.playerOrder[playerID] = achievementIDs
}

func (a *AchievementProgressIndex) commitEventsLocked(events []ProgressEvent) BatchApplyReport {
	var report BatchApplyReport

	for _, event := range events {
		a.sequence++
		eventSequence := a.sequence
		a.stats.EventsTotal++
		report.Applied++

		for _, ref := range a.conditionIndex[event.Key] {
			record := a.achievements[ref.achievementID]
			if record == nil || record.retired {
				continue
			}

			playerProgress := a.progress[event.PlayerID]
			if playerProgress == nil {
				playerProgress = make(map[string]*progressState)
				a.progress[event.PlayerID] = playerProgress
				a.playerIDs = append(a.playerIDs, event.PlayerID)
			}

			progress := playerProgress[ref.achievementID]
			if progress == nil {
				progress = &progressState{
					playerID:      event.PlayerID,
					achievementID: ref.achievementID,
					counters:      make([]int64, len(record.spec.Conditions)),
				}
				playerProgress[ref.achievementID] = progress
				a.stats.ProgressRecords++
				record.progressCount++
				a.addPlayerProgressOrderLocked(event.PlayerID, ref.achievementID, record.order)
			}

			condition := record.spec.Conditions[ref.index]
			previous := progress.counters[ref.index]
			wasComplete := progress.metCount == len(progress.counters)
			wasMet := previous >= condition.Target
			next := addSaturating(previous, event.Amount)
			progress.counters[ref.index] = next
			if !wasMet && next >= condition.Target {
				progress.metCount++
			}
			if next != previous {
				progress.version++
			}
			progress.sequence = eventSequence

			report.Updated++
			a.stats.UpdatesTotal++
			if !wasComplete && progress.metCount == len(progress.counters) {
				report.Completed++
			}
		}
	}

	return report
}

func (a *AchievementProgressIndex) deleteProgressLocked(playerID, achievementID string) {
	playerProgress := a.progress[playerID]
	progress := playerProgress[achievementID]
	if progress == nil {
		return
	}

	delete(playerProgress, achievementID)
	a.stats.ProgressRecords--

	record := a.achievements[achievementID]
	if record != nil {
		record.progressCount--
		if progress.unlocked && record.unlocked > 0 {
			record.unlocked--
		}
	}

	if progress.unlocked {
		a.stats.Unlocked--
		a.unlockedOrder[playerID] = removeStringSlice(a.unlockedOrder[playerID], achievementID)
		if len(a.unlockedOrder[playerID]) == 0 {
			delete(a.unlockedOrder, playerID)
		}
	}

	a.playerOrder[playerID] = removeStringSlice(a.playerOrder[playerID], achievementID)
	if len(a.playerOrder[playerID]) == 0 {
		delete(a.playerOrder, playerID)
	}

	if len(playerProgress) == 0 {
		delete(a.progress, playerID)
		a.playerIDs = removeStringSlice(a.playerIDs, playerID)
	}
}

func (a *AchievementProgressIndex) removeAchievementDefinitionLocked(achievementID string) {
	record := a.achievements[achievementID]
	if record == nil {
		return
	}

	for index, condition := range record.spec.Conditions {
		refs := a.conditionIndex[condition.Key]
		remainingRefs := make([]conditionRef, 0, len(refs))
		for _, ref := range refs {
			if ref.achievementID == achievementID && ref.index == index {
				continue
			}
			remainingRefs = append(remainingRefs, ref)
		}
		if len(remainingRefs) == 0 {
			delete(a.conditionIndex, condition.Key)
		} else {
			a.conditionIndex[condition.Key] = remainingRefs
		}
	}

	delete(a.achievements, achievementID)
	a.order = removeStringSlice(a.order, achievementID)
	if record.retired {
		a.stats.Retired--
	}
}

func decodeSnapshotPayload(data []byte) (*achievementSnapshotPayload, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty snapshot", ErrBadSnapshot)
	}

	var payload achievementSnapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return &payload, nil
}

func buildSnapshotIndex(payload *achievementSnapshotPayload) (*AchievementProgressIndex, error) {
	if payload == nil || payload.Version != snapshotVersion {
		return nil, fmt.Errorf("%w: unsupported snapshot version", ErrBadSnapshot)
	}
	if !validAchievementConfig(payload.Config) {
		return nil, fmt.Errorf("%w: invalid configuration", ErrBadSnapshot)
	}
	if payload.Generation == 0 || payload.Stats.Generation != payload.Generation || payload.Stats.Sequence != payload.Sequence {
		return nil, fmt.Errorf("%w: generation or sequence mismatch", ErrBadSnapshot)
	}

	restored := NewAchievementProgressIndex(payload.Config)
	restored.generation = payload.Generation
	restored.sequence = payload.Sequence
	restored.unlockSequence = payload.UnlockSequence
	restored.definitionSequence = payload.DefinitionSequence
	restored.retirementSequence = payload.RetirementSequence
	restored.lastCompact = payload.LastCompact
	restored.stats = payload.Stats

	seenAchievements := make(map[string]struct{}, len(payload.Achievements))
	seenRetireOrders := make(map[uint64]struct{})
	var maximumDefinitionOrder uint64
	var maximumRetireOrder uint64

	for index := range payload.Achievements {
		snapshotAchievement := payload.Achievements[index]
		spec := snapshotAchievement.Spec
		if err := validateAchievementSpec(spec, payload.Config.MaxConditions); err != nil {
			return nil, fmt.Errorf("%w: invalid definition: %v", ErrBadSnapshot, err)
		}
		achievementID := spec.AchievementID
		if _, exists := seenAchievements[achievementID]; exists {
			return nil, fmt.Errorf("%w: duplicate definition %q", ErrBadSnapshot, achievementID)
		}
		seenAchievements[achievementID] = struct{}{}

		if snapshotAchievement.Order == 0 || snapshotAchievement.Unlocked < 0 {
			return nil, fmt.Errorf("%w: invalid definition bookkeeping", ErrBadSnapshot)
		}
		if snapshotAchievement.Retired {
			if snapshotAchievement.RetireOrder == 0 {
				return nil, fmt.Errorf("%w: retired definition has no retirement order", ErrBadSnapshot)
			}
			if _, duplicate := seenRetireOrders[snapshotAchievement.RetireOrder]; duplicate {
				return nil, fmt.Errorf("%w: duplicate retirement order", ErrBadSnapshot)
			}
			seenRetireOrders[snapshotAchievement.RetireOrder] = struct{}{}
			if snapshotAchievement.RetireOrder > maximumRetireOrder {
				maximumRetireOrder = snapshotAchievement.RetireOrder
			}
		} else if snapshotAchievement.RetireOrder != 0 {
			return nil, fmt.Errorf("%w: non-retired definition has retirement order", ErrBadSnapshot)
		}
		if snapshotAchievement.Order > maximumDefinitionOrder {
			maximumDefinitionOrder = snapshotAchievement.Order
		}

		record := &achievementRecord{
			spec:        cloneAchievementSpec(spec),
			retired:     snapshotAchievement.Retired,
			unlocked:    snapshotAchievement.Unlocked,
			order:       snapshotAchievement.Order,
			retireOrder: snapshotAchievement.RetireOrder,
		}
		restored.achievements[achievementID] = record
		restored.order = append(restored.order, achievementID)
		if record.retired {
			restored.retiredOrder = append(restored.retiredOrder, achievementID)
		}
	}

	if restored.definitionSequence < maximumDefinitionOrder {
		restored.definitionSequence = maximumDefinitionOrder
	}
	if restored.retirementSequence < maximumRetireOrder {
		restored.retirementSequence = maximumRetireOrder
	}
	sort.SliceStable(restored.retiredOrder, func(i, j int) bool {
		left := restored.achievements[restored.retiredOrder[i]]
		right := restored.achievements[restored.retiredOrder[j]]
		return left.retireOrder < right.retireOrder
	})

	seenProgress := make(map[progressKey]struct{}, len(payload.Progress))
	seenUnlockOrders := make(map[uint64]struct{})
	unlockedByAchievement := make(map[string]int)
	unlockedTotal := 0

	for index := range payload.Progress {
		snapshotProgress := payload.Progress[index]
		if snapshotProgress.PlayerID == "" || snapshotProgress.AchievementID == "" {
			return nil, fmt.Errorf("%w: progress has an empty identifier", ErrBadSnapshot)
		}
		record, ok := restored.achievements[snapshotProgress.AchievementID]
		if !ok {
			return nil, fmt.Errorf("%w: progress references unknown achievement", ErrBadSnapshot)
		}
		key := progressKey{playerID: snapshotProgress.PlayerID, achievementID: snapshotProgress.AchievementID}
		if _, exists := seenProgress[key]; exists {
			return nil, fmt.Errorf("%w: duplicate progress record", ErrBadSnapshot)
		}
		seenProgress[key] = struct{}{}

		if len(snapshotProgress.Counters) != len(record.spec.Conditions) {
			return nil, fmt.Errorf("%w: condition counter length mismatch", ErrBadSnapshot)
		}
		for _, current := range snapshotProgress.Counters {
			if current < 0 {
				return nil, fmt.Errorf("%w: negative condition counter", ErrBadSnapshot)
			}
		}
		if snapshotProgress.Version == 0 || snapshotProgress.Sequence == 0 || snapshotProgress.Sequence > payload.Sequence {
			return nil, fmt.Errorf("%w: invalid progress sequence", ErrBadSnapshot)
		}

		progress := &progressState{
			playerID:      snapshotProgress.PlayerID,
			achievementID: snapshotProgress.AchievementID,
			counters:      cloneInt64Slice(snapshotProgress.Counters),
			version:       snapshotProgress.Version,
			sequence:      snapshotProgress.Sequence,
			unlocked:      snapshotProgress.Unlocked,
			unlockOrder:   snapshotProgress.UnlockOrder,
		}
		for conditionIndex, current := range progress.counters {
			if current >= record.spec.Conditions[conditionIndex].Target {
				progress.metCount++
			}
		}

		if progress.unlocked {
			if progress.metCount != len(progress.counters) {
				return nil, fmt.Errorf("%w: unlocked progress is incomplete", ErrBadSnapshot)
			}
			if progress.unlockOrder == 0 || progress.unlockOrder > payload.UnlockSequence {
				return nil, fmt.Errorf("%w: invalid unlock order", ErrBadSnapshot)
			}
			if _, duplicate := seenUnlockOrders[progress.unlockOrder]; duplicate {
				return nil, fmt.Errorf("%w: duplicate unlock order", ErrBadSnapshot)
			}
			seenUnlockOrders[progress.unlockOrder] = struct{}{}
			unlockedByAchievement[progress.achievementID]++
			unlockedTotal++
		} else if progress.unlockOrder != 0 {
			return nil, fmt.Errorf("%w: locked progress has an unlock order", ErrBadSnapshot)
		}

		playerProgress := restored.progress[progress.playerID]
		if playerProgress == nil {
			playerProgress = make(map[string]*progressState)
			restored.progress[progress.playerID] = playerProgress
			restored.playerIDs = append(restored.playerIDs, progress.playerID)
		}
		playerProgress[progress.achievementID] = progress
		restored.playerOrder[progress.playerID] = append(restored.playerOrder[progress.playerID], progress.achievementID)
		if progress.unlocked {
			restored.unlockedOrder[progress.playerID] = append(restored.unlockedOrder[progress.playerID], progress.achievementID)
		}
		record.progressCount++
	}

	for achievementID, record := range restored.achievements {
		if record.unlocked != unlockedByAchievement[achievementID] {
			return nil, fmt.Errorf("%w: achievement unlock count mismatch", ErrBadSnapshot)
		}
	}
	if payload.Stats.Achievements != len(restored.achievements) ||
		payload.Stats.Players != len(restored.progress) ||
		payload.Stats.ProgressRecords != len(payload.Progress) ||
		payload.Stats.Unlocked != unlockedTotal ||
		payload.Stats.Retired != len(restored.retiredOrder) {
		return nil, fmt.Errorf("%w: aggregate counters mismatch", ErrBadSnapshot)
	}

	for _, achievementID := range restored.order {
		record := restored.achievements[achievementID]
		for conditionIndex, condition := range record.spec.Conditions {
			ref := conditionRef{achievementID: achievementID, index: conditionIndex}
			restored.conditionIndex[condition.Key] = append(restored.conditionIndex[condition.Key], ref)
		}
	}

	for playerID, achievementIDs := range restored.playerOrder {
		sort.SliceStable(achievementIDs, func(i, j int) bool {
			return restored.achievements[achievementIDs[i]].order < restored.achievements[achievementIDs[j]].order
		})
		restored.playerOrder[playerID] = achievementIDs
	}
	for playerID, achievementIDs := range restored.unlockedOrder {
		sort.SliceStable(achievementIDs, func(i, j int) bool {
			left := restored.progress[playerID][achievementIDs[i]]
			right := restored.progress[playerID][achievementIDs[j]]
			return left.unlockOrder < right.unlockOrder
		})
		restored.unlockedOrder[playerID] = achievementIDs
	}

	restored.stats = restored.currentStatsLocked()
	return restored, nil
}

func marshalAchievementSnapshot(payload achievementSnapshotPayload) ([]byte, error) {
	return json.Marshal(payload)
}
