package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrUserExists      = errors.New("user already registered")
	ErrUserMissing     = errors.New("user not found")
	ErrUserLimit       = errors.New("user limit reached")
	ErrCodeFormat      = errors.New("code has the wrong format")
	ErrCodeReused      = errors.New("code has already been accepted")
	ErrCodeLimit       = errors.New("code budget exhausted for this user")
	ErrWindowOutside   = errors.New("step is outside the acceptance window")
	ErrStepBackward    = errors.New("step does not move forward")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

const totpSnapshotVersion = 1

type TOTPLedgerConfig struct {
	MaxUsers        int
	MaxCodesPerUser int
	WindowSkew      uint64
	ReuseRetention  uint64
	CodeDigits      int
	SweepBudget     int
}

type VerifyRequest struct {
	UserID string
	Code   string
	Step   uint64
}

type Verification struct {
	VerificationID string
	UserID         string
	Code           string
	Step           uint64
	Sequence       uint64
	Generation     uint64
}

type UserState struct {
	UserID       string
	Used         int
	RegisteredAt uint64
	Generation   uint64
}

type UsedCode struct {
	UserID         string
	Code           string
	Step           uint64
	VerificationID string
	Generation     uint64
	ExpiresAt      uint64
}

type SweepReport struct {
	Examined   int
	Reclaimed  int
	Remaining  int
	BudgetLeft int
	Generation uint64
}

type TOTPLedgerStats struct {
	Users         int
	UsedCodes     int
	Verifications int
	Registered    int64
	Accepted      int64
	Rejected      int64
	Retired       int64
	Swept         int64
	Reclaimed     int64
	Generation    uint64
}

type usedKey struct {
	userID string
	code   string
}

type ledgerEntry struct {
	used     UsedCode
	prev     *ledgerEntry
	next     *ledgerEntry
	userPrev *ledgerEntry
	userNext *ledgerEntry
}

type userRecord struct {
	state    UserState
	limit    int
	codeHead *ledgerEntry
	codeTail *ledgerEntry
}

type TOTPWindowLedger struct {
	cfg               TOTPLedgerConfig
	mu                sync.Mutex
	generation        uint64
	currentStep       uint64
	verificationSeq   uint64
	sweepCursor       *ledgerEntry
	lastSweep         SweepReport
	users             map[string]*userRecord
	userOrder         []string
	retiredUsers      map[string]struct{}
	used              map[usedKey]*ledgerEntry
	usedHead          *ledgerEntry
	usedTail          *ledgerEntry
	verifications     map[string]*Verification
	verificationOrder []*Verification
	userVerifications map[string][]string
	stats             TOTPLedgerStats
}

func NewTOTPWindowLedger(cfg TOTPLedgerConfig) *TOTPWindowLedger {
	return &TOTPWindowLedger{
		cfg:               cfg,
		generation:        1,
		users:             make(map[string]*userRecord),
		retiredUsers:      make(map[string]struct{}),
		used:              make(map[usedKey]*ledgerEntry),
		verifications:     make(map[string]*Verification),
		userVerifications: make(map[string][]string),
		stats:             TOTPLedgerStats{Generation: 1},
	}
}

func validTOTPConfig(cfg TOTPLedgerConfig) bool {
	return cfg.MaxUsers > 0 &&
		cfg.MaxCodesPerUser > 0 &&
		cfg.ReuseRetention > 0 &&
		cfg.CodeDigits > 0 &&
		cfg.SweepBudget > 0
}

func isDecimalCode(code string) bool {
	if code == "" {
		return false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

func validTOTPCode(code string, digits int) bool {
	return digits > 0 && len(code) == digits && isDecimalCode(code)
}

func retentionExpiresAt(step, retention uint64) uint64 {
	if retention > ^uint64(0)-step {
		return ^uint64(0)
	}
	return step + retention
}

func (l *TOTPWindowLedger) Config() TOTPLedgerConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

func (l *TOTPWindowLedger) Configure(cfg TOTPLedgerConfig) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validTOTPConfig(cfg) {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	l.cfg = cfg
	l.generation++
	l.stats.Generation = l.generation
	return nil
}

func (l *TOTPWindowLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

func (l *TOTPWindowLedger) CurrentStep() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.currentStep
}

func (l *TOTPWindowLedger) AdvanceTo(step uint64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if step < l.currentStep {
		l.stats.Rejected++
		return ErrStepBackward
	}
	l.currentStep = step
	l.generation++
	l.stats.Generation = l.generation
	return nil
}

func (l *TOTPWindowLedger) RegisterUser(userID string) (UserState, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if userID == "" {
		l.stats.Rejected++
		return UserState{}, ErrInvalidArgument
	}
	if _, exists := l.users[userID]; exists {
		l.stats.Rejected++
		return UserState{}, ErrUserExists
	}
	if len(l.users) >= l.cfg.MaxUsers {
		l.stats.Rejected++
		return UserState{}, ErrUserLimit
	}

	user := &userRecord{
		state: UserState{
			UserID:       userID,
			Used:         0,
			RegisteredAt: l.currentStep,
			Generation:   l.generation,
		},
		limit: l.cfg.MaxCodesPerUser,
	}
	l.users[userID] = user
	l.userOrder = append(l.userOrder, userID)
	delete(l.retiredUsers, userID)
	l.stats.Users = len(l.users)
	l.stats.Registered++
	return user.state, nil
}

func (l *TOTPWindowLedger) User(userID string) (UserState, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	user, ok := l.users[userID]
	if !ok {
		return UserState{}, false
	}
	return user.state, true
}

func (l *TOTPWindowLedger) Users() []UserState {
	l.mu.Lock()
	defer l.mu.Unlock()
	users := make([]UserState, 0, len(l.userOrder))
	for _, userID := range l.userOrder {
		users = append(users, l.users[userID].state)
	}
	return users
}

func (l *TOTPWindowLedger) UserCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.users)
}

func (l *TOTPWindowLedger) Verify(req VerifyRequest) (Verification, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if req.UserID == "" {
		l.stats.Rejected++
		return Verification{}, ErrInvalidArgument
	}
	user, exists := l.users[req.UserID]
	if !exists {
		l.stats.Rejected++
		return Verification{}, ErrUserMissing
	}
	if !validTOTPCode(req.Code, l.cfg.CodeDigits) {
		l.stats.Rejected++
		return Verification{}, ErrCodeFormat
	}
	if req.Step > l.currentStep {
		l.stats.Rejected++
		return Verification{}, ErrWindowOutside
	}
	windowStart := uint64(0)
	if l.cfg.WindowSkew < l.currentStep {
		windowStart = l.currentStep - l.cfg.WindowSkew
	}
	if req.Step < windowStart {
		l.stats.Rejected++
		return Verification{}, ErrWindowOutside
	}

	key := usedKey{userID: req.UserID, code: req.Code}
	if _, reused := l.used[key]; reused {
		l.stats.Rejected++
		return Verification{}, ErrCodeReused
	}
	if user.state.Used >= user.limit {
		l.stats.Rejected++
		return Verification{}, ErrCodeLimit
	}

	l.verificationSeq++
	verificationID := fmt.Sprintf("verification-%d", l.verificationSeq)
	verification := &Verification{
		VerificationID: verificationID,
		UserID:         req.UserID,
		Code:           req.Code,
		Step:           req.Step,
		Sequence:       l.verificationSeq,
		Generation:     l.generation,
	}
	entry := &ledgerEntry{
		used: UsedCode{
			UserID:         req.UserID,
			Code:           req.Code,
			Step:           req.Step,
			VerificationID: verificationID,
			Generation:     l.generation,
			ExpiresAt:      retentionExpiresAt(req.Step, l.cfg.ReuseRetention),
		},
	}

	l.used[key] = entry
	l.appendGlobalLocked(entry)
	appendUserCode(user, entry)
	l.verifications[verificationID] = verification
	l.verificationOrder = append(l.verificationOrder, verification)
	l.userVerifications[req.UserID] = append(l.userVerifications[req.UserID], verificationID)
	user.state.Used++

	l.stats.Accepted++
	l.stats.Verifications++
	l.stats.UsedCodes++
	return *verification, nil
}

func (l *TOTPWindowLedger) Verification(verificationID string) (Verification, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	verification, ok := l.verifications[verificationID]
	if !ok {
		return Verification{}, false
	}
	return *verification, true
}

func (l *TOTPWindowLedger) Verifications(userID string) []Verification {
	l.mu.Lock()
	defer l.mu.Unlock()
	ids := l.userVerifications[userID]
	result := make([]Verification, 0, len(ids))
	for _, verificationID := range ids {
		if verification, ok := l.verifications[verificationID]; ok {
			result = append(result, *verification)
		}
	}
	return result
}

func (l *TOTPWindowLedger) UsedCode(userID, code string) (UsedCode, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.used[usedKey{userID: userID, code: code}]
	if !ok {
		return UsedCode{}, false
	}
	return entry.used, true
}

func (l *TOTPWindowLedger) UsedCodes(userID string) []UsedCode {
	l.mu.Lock()
	defer l.mu.Unlock()
	user, ok := l.users[userID]
	if !ok {
		return []UsedCode{}
	}
	result := make([]UsedCode, 0, user.state.Used)
	for entry := user.codeHead; entry != nil; entry = entry.userNext {
		result = append(result, entry.used)
	}
	return result
}

func (l *TOTPWindowLedger) UsedCount(userID string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	user, ok := l.users[userID]
	if !ok {
		return 0
	}
	return user.state.Used
}

func (l *TOTPWindowLedger) SetCodeLimit(userID string, limit int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	user, ok := l.users[userID]
	if !ok {
		return ErrUserMissing
	}
	if limit <= 0 {
		l.stats.Rejected++
		return ErrInvalidArgument
	}
	user.limit = limit
	return nil
}

func appendUserCode(user *userRecord, entry *ledgerEntry) {
	entry.userPrev = user.codeTail
	entry.userNext = nil
	if user.codeTail != nil {
		user.codeTail.userNext = entry
	} else {
		user.codeHead = entry
	}
	user.codeTail = entry
}

func removeUserCode(user *userRecord, entry *ledgerEntry) {
	if entry.userPrev != nil {
		entry.userPrev.userNext = entry.userNext
	} else {
		user.codeHead = entry.userNext
	}
	if entry.userNext != nil {
		entry.userNext.userPrev = entry.userPrev
	} else {
		user.codeTail = entry.userPrev
	}
	entry.userPrev = nil
	entry.userNext = nil
}

func (l *TOTPWindowLedger) appendGlobalLocked(entry *ledgerEntry) {
	entry.prev = l.usedTail
	entry.next = nil
	if l.usedTail != nil {
		l.usedTail.next = entry
	} else {
		l.usedHead = entry
	}
	l.usedTail = entry
}

func (l *TOTPWindowLedger) removeUsedEntryLocked(entry *ledgerEntry) {
	key := usedKey{userID: entry.used.UserID, code: entry.used.Code}
	delete(l.used, key)

	if user := l.users[entry.used.UserID]; user != nil {
		removeUserCode(user, entry)
		if user.state.Used > 0 {
			user.state.Used--
		}
	}

	next := entry.next
	if entry.prev != nil {
		entry.prev.next = entry.next
	} else {
		l.usedHead = entry.next
	}
	if entry.next != nil {
		entry.next.prev = entry.prev
	} else {
		l.usedTail = entry.prev
	}
	entry.prev = nil
	entry.next = nil

	if l.sweepCursor == entry {
		l.sweepCursor = next
	}
	l.stats.UsedCodes--
}

func (l *TOTPWindowLedger) Sweep() (SweepReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	budget := l.cfg.SweepBudget
	if budget < 0 {
		budget = 0
	}
	report := SweepReport{Generation: l.generation}
	cursor := l.sweepCursor
	if cursor == nil {
		cursor = l.usedHead
	}

	for examined := 0; examined < budget && cursor != nil; examined++ {
		entry := cursor
		next := entry.next
		report.Examined++
		if entry.used.ExpiresAt <= l.currentStep {
			l.removeUsedEntryLocked(entry)
			report.Reclaimed++
			l.stats.Reclaimed++
		}
		cursor = next
	}

	l.sweepCursor = cursor
	report.BudgetLeft = budget - report.Examined
	report.Remaining = len(l.used)
	report.Generation = l.generation
	l.stats.Swept++
	l.lastSweep = report
	return report, nil
}

func (l *TOTPWindowLedger) LastSweep() SweepReport {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastSweep
}

func (l *TOTPWindowLedger) RetireUser(userID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	user, ok := l.users[userID]
	if !ok {
		l.stats.Rejected++
		return ErrUserMissing
	}

	for entry := user.codeHead; entry != nil; {
		nextUserEntry := entry.userNext
		l.removeUsedEntryLocked(entry)
		entry = nextUserEntry
	}

	delete(l.users, userID)
	for index, existingID := range l.userOrder {
		if existingID == userID {
			l.userOrder = append(l.userOrder[:index], l.userOrder[index+1:]...)
			break
		}
	}
	l.retiredUsers[userID] = struct{}{}
	l.stats.Users = len(l.users)
	l.stats.Retired++
	return nil
}

func (l *TOTPWindowLedger) Stats() TOTPLedgerStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

type totpSnapshot struct {
	Version         int
	Config          TOTPLedgerConfig
	Generation      uint64
	CurrentStep     uint64
	VerificationSeq uint64
	Cursor          int
	Users           []UserState
	Limits          map[string]int
	RetiredUsers    []string
	Used            []UsedCode
	Verifications   []Verification
	Stats           TOTPLedgerStats
	LastSweep       SweepReport
}

func marshalTOTPSnapshot(snap totpSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

func (l *TOTPWindowLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	snap := totpSnapshot{
		Version:         totpSnapshotVersion,
		Config:          l.cfg,
		Generation:      l.generation,
		CurrentStep:     l.currentStep,
		VerificationSeq: l.verificationSeq,
		Users:           make([]UserState, 0, len(l.userOrder)),
		Limits:          make(map[string]int, len(l.users)),
		RetiredUsers:    make([]string, 0, len(l.retiredUsers)),
		Used:            make([]UsedCode, 0, len(l.used)),
		Verifications:   make([]Verification, 0, len(l.verificationOrder)),
		Stats:           l.stats,
		LastSweep:       l.lastSweep,
	}
	for _, userID := range l.userOrder {
		snap.Users = append(snap.Users, l.users[userID].state)
	}
	for userID, user := range l.users {
		snap.Limits[userID] = user.limit
	}
	for userID := range l.retiredUsers {
		snap.RetiredUsers = append(snap.RetiredUsers, userID)
	}
	sort.Strings(snap.RetiredUsers)

	cursorIndex := len(l.used)
	index := 0
	for entry := l.usedHead; entry != nil; entry = entry.next {
		if entry == l.sweepCursor {
			cursorIndex = index
		}
		snap.Used = append(snap.Used, entry.used)
		index++
	}
	snap.Cursor = cursorIndex

	for _, verification := range l.verificationOrder {
		snap.Verifications = append(snap.Verifications, *verification)
	}

	return marshalTOTPSnapshot(snap)
}

func parseTOTPSnapshot(data []byte) (*totpSnapshot, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty snapshot", ErrBadSnapshot)
	}
	var snap totpSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateTOTPSnapshot(&snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

func validateTOTPSnapshot(snap *totpSnapshot) error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrBadSnapshot, fmt.Sprintf(format, args...))
	}
	if snap.Version != totpSnapshotVersion {
		return bad("unsupported version %d", snap.Version)
	}
	if !validTOTPConfig(snap.Config) {
		return bad("invalid configuration")
	}
	if snap.Generation == 0 || snap.Stats.Generation != snap.Generation {
		return bad("generation mismatch")
	}
	if len(snap.Users) != snap.Stats.Users {
		return bad("user count mismatch")
	}
	if len(snap.Used) != snap.Stats.UsedCodes {
		return bad("used code count mismatch")
	}
	if len(snap.Verifications) != snap.Stats.Verifications {
		return bad("verification count mismatch")
	}
	if snap.VerificationSeq != uint64(len(snap.Verifications)) ||
		snap.Stats.Accepted != int64(snap.VerificationSeq) {
		return bad("verification sequence mismatch")
	}
	if snap.Cursor < 0 || snap.Cursor > len(snap.Used) {
		return bad("sweep cursor out of range")
	}

	users := make(map[string]UserState, len(snap.Users))
	userUsed := make(map[string]int, len(snap.Users))
	for _, user := range snap.Users {
		if user.UserID == "" {
			return bad("empty user identifier")
		}
		if _, exists := users[user.UserID]; exists {
			return bad("duplicate user %q", user.UserID)
		}
		if user.Generation == 0 || user.Generation > snap.Generation {
			return bad("user generation out of range")
		}
		if user.RegisteredAt > snap.CurrentStep {
			return bad("user registered after current step")
		}
		users[user.UserID] = user
	}
	for userID, limit := range snap.Limits {
		user, ok := users[userID]
		if !ok || user.UserID != userID || limit <= 0 {
			return bad("invalid per-user limit for %q", userID)
		}
	}
	retiredUsers := make(map[string]struct{}, len(snap.RetiredUsers))
	for _, userID := range snap.RetiredUsers {
		if userID == "" {
			return bad("empty retired user identifier")
		}
		if _, exists := retiredUsers[userID]; exists {
			return bad("duplicate retired user %q", userID)
		}
		if _, exists := users[userID]; exists {
			return bad("retired user %q is still live", userID)
		}
		retiredUsers[userID] = struct{}{}
	}

	verifications := make(map[string]Verification, len(snap.Verifications))
	for index, verification := range snap.Verifications {
		expectedSequence := uint64(index + 1)
		if verification.VerificationID == "" ||
			verification.Sequence != expectedSequence ||
			verification.VerificationID != fmt.Sprintf("verification-%d", expectedSequence) {
			return bad("invalid verification sequence at %d", index)
		}
		if _, exists := verifications[verification.VerificationID]; exists {
			return bad("duplicate verification %q", verification.VerificationID)
		}
		_, liveUser := users[verification.UserID]
		_, retiredUser := retiredUsers[verification.UserID]
		if !liveUser && !retiredUser {
			return bad("verification points to unknown user %q", verification.UserID)
		}
		if verification.Step > snap.CurrentStep {
			return bad("verification step is after current step")
		}
		if verification.Generation == 0 || verification.Generation > snap.Generation {
			return bad("verification generation out of range")
		}
		if !isDecimalCode(verification.Code) {
			return bad("verification code is not decimal")
		}
		verifications[verification.VerificationID] = verification
	}

	usedKeys := make(map[usedKey]struct{}, len(snap.Used))
	for _, used := range snap.Used {
		key := usedKey{userID: used.UserID, code: used.Code}
		if _, exists := usedKeys[key]; exists {
			return bad("duplicate used code %q/%q", used.UserID, used.Code)
		}
		usedKeys[key] = struct{}{}

		_, ok := users[used.UserID]
		if !ok {
			return bad("used code points to unknown user %q", used.UserID)
		}
		verification, ok := verifications[used.VerificationID]
		if !ok {
			return bad("used code points to unknown verification %q", used.VerificationID)
		}
		if verification.UserID != used.UserID ||
			verification.Code != used.Code ||
			verification.Step != used.Step ||
			verification.Generation != used.Generation {
			return bad("used code and verification do not match")
		}
		if used.Step > snap.CurrentStep {
			return bad("used code received after current step")
		}
		if used.ExpiresAt <= used.Step {
			return bad("used code expires before or at its receive step")
		}
		if used.Generation == 0 || used.Generation > snap.Generation {
			return bad("used code generation out of range")
		}
		if !isDecimalCode(used.Code) {
			return bad("used code is not decimal")
		}
		userUsed[used.UserID]++
	}

	for userID, user := range users {
		if user.Used != userUsed[userID] {
			return bad("user %q retained count does not match used codes", userID)
		}
	}
	return nil
}

func buildRestoredTOTPLedger(snap *totpSnapshot) *TOTPWindowLedger {
	restored := NewTOTPWindowLedger(snap.Config)
	restored.generation = snap.Generation
	restored.currentStep = snap.CurrentStep
	restored.verificationSeq = snap.VerificationSeq
	restored.stats = snap.Stats
	restored.stats.Generation = snap.Generation
	restored.lastSweep = snap.LastSweep

	restored.users = make(map[string]*userRecord, len(snap.Users))
	restored.userOrder = make([]string, 0, len(snap.Users))
	restored.retiredUsers = make(map[string]struct{}, len(snap.RetiredUsers))
	for _, userID := range snap.RetiredUsers {
		restored.retiredUsers[userID] = struct{}{}
	}
	for _, userState := range snap.Users {
		limit := snap.Config.MaxCodesPerUser
		if override, ok := snap.Limits[userState.UserID]; ok {
			limit = override
		}
		restored.users[userState.UserID] = &userRecord{state: userState, limit: limit}
		restored.userOrder = append(restored.userOrder, userState.UserID)
	}

	restored.verifications = make(map[string]*Verification, len(snap.Verifications))
	restored.verificationOrder = make([]*Verification, 0, len(snap.Verifications))
	for index := range snap.Verifications {
		verification := snap.Verifications[index]
		pointer := &verification
		restored.verifications[verification.VerificationID] = pointer
		restored.verificationOrder = append(restored.verificationOrder, pointer)
		restored.userVerifications[verification.UserID] = append(
			restored.userVerifications[verification.UserID],
			verification.VerificationID,
		)
	}

	entries := make([]*ledgerEntry, len(snap.Used))
	for index, usedCode := range snap.Used {
		entry := &ledgerEntry{used: usedCode}
		restored.used[usedKey{userID: usedCode.UserID, code: usedCode.Code}] = entry
		restored.appendGlobalLocked(entry)
		if user := restored.users[usedCode.UserID]; user != nil {
			appendUserCode(user, entry)
		}
		entries[index] = entry
	}
	if snap.Cursor < len(entries) {
		restored.sweepCursor = entries[snap.Cursor]
	}
	return restored
}

func (l *TOTPWindowLedger) Restore(data []byte) error {
	snap, err := parseTOTPSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}
	restored := buildRestoredTOTPLedger(snap)

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = restored.cfg
	l.generation = restored.generation
	l.currentStep = restored.currentStep
	l.verificationSeq = restored.verificationSeq
	l.sweepCursor = restored.sweepCursor
	l.lastSweep = restored.lastSweep
	l.users = restored.users
	l.userOrder = restored.userOrder
	l.retiredUsers = restored.retiredUsers
	l.used = restored.used
	l.usedHead = restored.usedHead
	l.usedTail = restored.usedTail
	l.verifications = restored.verifications
	l.verificationOrder = restored.verificationOrder
	l.userVerifications = restored.userVerifications
	l.stats = restored.stats
	return nil
}
