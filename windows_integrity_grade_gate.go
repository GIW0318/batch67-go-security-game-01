package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported while judging access and handling elevation requests.
var (
	ErrInvalidArgument   = errors.New("invalid argument")
	ErrInvalidLevel      = errors.New("invalid integrity level")
	ErrTokenNotFound     = errors.New("token not found")
	ErrTokenBudget       = errors.New("token budget exhausted")
	ErrObjectExists      = errors.New("object already labeled")
	ErrObjectBudget      = errors.New("object budget exhausted")
	ErrObjectNotFound    = errors.New("object not found")
	ErrRequestNotFound   = errors.New("elevation request not found")
	ErrRequestNotPending = errors.New("elevation request is not pending")
	ErrPendingBudget     = errors.New("pending request budget exhausted")
	ErrElevationBudget   = errors.New("elevation request budget exhausted")
	ErrElevationCooldown = errors.New("elevation cooling down")
	ErrConsentConsumed   = errors.New("consent already consumed")
	ErrAlreadyElevated   = errors.New("token already elevated")
	ErrSessionMismatch   = errors.New("token belongs to another session")
	ErrBadSnapshot       = errors.New("malformed snapshot")
)

// IntegrityLevel is the mandatory integrity grade of a token or an object.
type IntegrityLevel int

// Integrity levels ordered from low to system.
const (
	LevelLow    IntegrityLevel = 1
	LevelMedium IntegrityLevel = 2
	LevelHigh   IntegrityLevel = 3
	LevelSystem IntegrityLevel = 4
)

// AccessKind is the requested kind of access.
type AccessKind string

// Access kinds judged by the gate.
const (
	AccessRead    AccessKind = "read"
	AccessWrite   AccessKind = "write"
	AccessCreate  AccessKind = "create"
	AccessDelete  AccessKind = "delete"
	AccessExecute AccessKind = "execute"
)

// Reasons recorded on access verdicts.
const (
	AccessReasonAllowed      = "allowed"
	AccessReasonNormalDenied = "normal-permission-denied"
	AccessReasonWriteUp      = "mandatory-write-up"
	AccessReasonReadUp       = "mandatory-read-up"
)

// Elevation request states.
const (
	RequestPending  = "pending"
	RequestApproved = "approved"
	RequestDenied   = "denied"
)

// GradeConfig bounds one gate.
type GradeConfig struct {
	MaxPendingRequests   int
	MaxRequestsPerUser   int
	MaxRequestsPerBinary int
	CooldownEpochs       int
	ElevatedLevel        IntegrityLevel
	MaxTokens            int
	MaxObjects           int
}

// Token is one subject token. Elevation never mutates a token, it issues a
// linked high-level token.
type Token struct {
	ID            string
	User          string
	Level         IntegrityLevel
	LinkedToken   string
	ElevationFrom string
	Session       string
}

// ObjectLabel is the mandatory label of one object.
type ObjectLabel struct {
	ID          string
	Level       IntegrityLevel
	AllowReadUp bool
}

// AccessVerdict is the disposition of one access check.
type AccessVerdict struct {
	Allowed bool
	Reason  string
	Level   IntegrityLevel
}

// ElevationRequest is one pending elevation request.
type ElevationRequest struct {
	ID       string
	TokenID  string
	User     string
	Binary   string
	Reason   string
	State    string
	Epoch    uint64
	Consumed bool
}

// Process is one process launched from a token.
type Process struct {
	ID      string
	TokenID string
	User    string
	Image   string
	Level   IntegrityLevel
	Session string
}

// GradeStats counts the activity of one gate.
type GradeStats struct {
	Epoch           uint64
	Tokens          int
	Objects         int
	Pending         int
	Approved        int
	Denied          int
	ElevationTokens int
	Processes       int
	BudgetRejects   int
	CooldownRejects int
}

// WindowsIntegrityGradeGate judges access by mandatory integrity level and
// issues linked elevated tokens.
type WindowsIntegrityGradeGate struct {
	cfg           GradeConfig
	mu            sync.Mutex
	epoch         uint64
	cooldownUntil uint64
	tokens        map[string]Token
	objects       map[string]ObjectLabel
	requests      map[string]*elevationInternal
	processes     map[string]Process
	seq           int
	userCounts    map[string]int
	binaryCounts  map[string]int
	stats         GradeStats
}

// elevationInternal is the internal state of one elevation request.
type elevationInternal struct {
	id       string
	tokenID  string
	user     string
	binary   string
	reason   string
	state    string
	epoch    uint64
	consumed bool
}

// NewWindowsIntegrityGradeGate builds an empty gate with the given bounds.
func NewWindowsIntegrityGradeGate(cfg GradeConfig) *WindowsIntegrityGradeGate {
	if cfg.ElevatedLevel < LevelHigh {
		cfg.ElevatedLevel = LevelHigh
	}
	if cfg.ElevatedLevel > LevelSystem {
		cfg.ElevatedLevel = LevelSystem
	}
	return &WindowsIntegrityGradeGate{
		cfg:          cfg,
		tokens:       make(map[string]Token),
		objects:      make(map[string]ObjectLabel),
		requests:     make(map[string]*elevationInternal),
		processes:    make(map[string]Process),
		userCounts:   make(map[string]int),
		binaryCounts: make(map[string]int),
	}
}

// Config returns the bounds the gate was built with.
func (g *WindowsIntegrityGradeGate) Config() GradeConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// isBlank reports whether s is empty or only whitespace.
func isBlank(s string) bool {
	return strings.TrimSpace(s) == ""
}

// CreateToken issues one standard-level token bound to a user and session.
func (g *WindowsIntegrityGradeGate) CreateToken(user, session string) (Token, error) {
	if isBlank(user) || isBlank(session) {
		return Token{}, ErrInvalidArgument
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cfg.MaxTokens > 0 && len(g.tokens) >= g.cfg.MaxTokens {
		g.stats.BudgetRejects++
		return Token{}, ErrTokenBudget
	}
	g.seq++
	token := Token{
		ID:      fmt.Sprintf("tok-%d", g.seq),
		User:    user,
		Level:   LevelMedium,
		Session: session,
	}
	g.tokens[token.ID] = token
	return token, nil
}

// RegisterObject labels one object with an integrity level and read-up
// policy.
func (g *WindowsIntegrityGradeGate) RegisterObject(objectID string, level IntegrityLevel, allowReadUp bool) error {
	if isBlank(objectID) {
		return ErrInvalidArgument
	}
	if !validLevel(level) {
		return ErrInvalidLevel
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, exists := g.objects[objectID]; exists {
		return ErrObjectExists
	}
	if g.cfg.MaxObjects > 0 && len(g.objects) >= g.cfg.MaxObjects {
		g.stats.BudgetRejects++
		return ErrObjectBudget
	}
	g.objects[objectID] = ObjectLabel{
		ID:          objectID,
		Level:       level,
		AllowReadUp: allowReadUp,
	}
	return nil
}

// CheckAccess judges one access request combining the normal permission
// result with the mandatory policy.
//
// The decision hot path is exactly two policy steps: the caller-supplied
// normal permission result (the regular permission query) followed by the
// cached integrity-grade comparison between the token record and the object
// label. It never mutates token or object state.
func (g *WindowsIntegrityGradeGate) CheckAccess(tokenID, objectID string, access AccessKind, granted bool) (AccessVerdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	token, ok := g.tokens[tokenID]
	if !ok {
		return AccessVerdict{}, ErrTokenNotFound
	}
	object, ok := g.objects[objectID]
	if !ok {
		return AccessVerdict{}, ErrObjectNotFound
	}
	return judgeAccess(token, object, access, granted), nil
}

// judgeAccess applies the two-step decision without locking or allocation.
// The token Level is the integrity grade cached on the token record; elevation
// mints a fresh token record instead of rewriting this one.
func judgeAccess(token Token, object ObjectLabel, access AccessKind, granted bool) AccessVerdict {
	if !granted {
		return AccessVerdict{Allowed: false, Reason: AccessReasonNormalDenied, Level: token.Level}
	}
	if needsWriteUp(access) && token.Level < object.Level {
		return AccessVerdict{Allowed: false, Reason: AccessReasonWriteUp, Level: token.Level}
	}
	if access == AccessRead && token.Level < object.Level && !object.AllowReadUp {
		return AccessVerdict{Allowed: false, Reason: AccessReasonReadUp, Level: token.Level}
	}
	return AccessVerdict{Allowed: true, Reason: AccessReasonAllowed, Level: token.Level}
}

// RequestElevation records one pending elevation request.
func (g *WindowsIntegrityGradeGate) RequestElevation(tokenID, binary, reason string) (ElevationRequest, error) {
	if isBlank(tokenID) || isBlank(binary) || isBlank(reason) {
		return ElevationRequest{}, ErrInvalidArgument
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.epoch < g.cooldownUntil {
		g.stats.CooldownRejects++
		return ElevationRequest{}, ErrElevationCooldown
	}

	token, ok := g.tokens[tokenID]
	if !ok {
		return ElevationRequest{}, ErrTokenNotFound
	}
	if token.ElevationFrom != "" {
		return ElevationRequest{}, ErrAlreadyElevated
	}

	pending := 0
	for _, req := range g.requests {
		if req.state == RequestPending {
			pending++
		}
	}
	if g.cfg.MaxPendingRequests > 0 && pending >= g.cfg.MaxPendingRequests {
		g.stats.BudgetRejects++
		return ElevationRequest{}, ErrPendingBudget
	}
	if g.cfg.MaxRequestsPerUser > 0 && g.userCounts[token.User] >= g.cfg.MaxRequestsPerUser {
		g.stats.BudgetRejects++
		g.cooldownUntil = g.epoch + uint64(g.cfg.CooldownEpochs)
		return ElevationRequest{}, ErrElevationBudget
	}
	if g.cfg.MaxRequestsPerBinary > 0 && g.binaryCounts[binary] >= g.cfg.MaxRequestsPerBinary {
		g.stats.BudgetRejects++
		g.cooldownUntil = g.epoch + uint64(g.cfg.CooldownEpochs)
		return ElevationRequest{}, ErrElevationBudget
	}

	g.seq++
	req := &elevationInternal{
		id:       requestIdentifier(g.seq),
		tokenID:  token.ID,
		user:     token.User,
		binary:   binary,
		reason:   reason,
		state:    RequestPending,
		epoch:    g.epoch,
		consumed: false,
	}
	g.requests[req.id] = req
	g.userCounts[token.User]++
	g.binaryCounts[binary]++
	return toElevationRequest(req), nil
}

// ApproveElevation consumes one consent ticket and issues a linked high-level
// token. The request is transitioned to approved atomically with the ticket
// redemption, so a resubmitted ticket or a concurrent duplicate approval can
// never issue a second token and the request leaves the pending list.
func (g *WindowsIntegrityGradeGate) ApproveElevation(requestID, consent string) (Token, error) {
	if isBlank(requestID) || isBlank(consent) {
		return Token{}, ErrInvalidArgument
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	req, ok := g.requests[requestID]
	if !ok {
		return Token{}, ErrRequestNotFound
	}
	if req.state == RequestDenied {
		return Token{}, ErrRequestNotPending
	}
	if req.state == RequestApproved || req.consumed {
		return Token{}, ErrConsentConsumed
	}

	base, ok := g.tokens[req.tokenID]
	if !ok {
		return Token{}, ErrTokenNotFound
	}
	if g.cfg.MaxTokens > 0 && len(g.tokens) >= g.cfg.MaxTokens {
		g.stats.BudgetRejects++
		return Token{}, ErrTokenBudget
	}

	// Redeem the ticket first and move the request out of the pending set;
	// the remaining issuance cannot fail after the budget check above.
	req.state = RequestApproved
	req.consumed = true
	g.stats.Approved++

	g.seq++
	elevated := Token{
		ID:            fmt.Sprintf("tok-%d", g.seq),
		User:          base.User,
		Level:         g.cfg.ElevatedLevel,
		LinkedToken:   base.ID,
		ElevationFrom: req.id,
		Session:       base.Session,
	}
	g.tokens[elevated.ID] = elevated
	g.stats.ElevationTokens++
	return elevated, nil
}

// DenyElevation rejects one pending elevation request.
func (g *WindowsIntegrityGradeGate) DenyElevation(requestID string) error {
	if isBlank(requestID) {
		return ErrInvalidArgument
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	req, ok := g.requests[requestID]
	if !ok {
		return ErrRequestNotFound
	}
	if req.state != RequestPending {
		return ErrRequestNotPending
	}
	req.state = RequestDenied
	g.stats.Denied++
	return nil
}

// LaunchProcess starts one process from a token inside its session.
func (g *WindowsIntegrityGradeGate) LaunchProcess(tokenID, image, session string) (Process, error) {
	if isBlank(tokenID) || isBlank(image) || isBlank(session) {
		return Process{}, ErrInvalidArgument
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	token, ok := g.tokens[tokenID]
	if !ok {
		return Process{}, ErrTokenNotFound
	}
	if session != token.Session {
		return Process{}, ErrSessionMismatch
	}
	g.seq++
	process := Process{
		ID:      fmt.Sprintf("proc-%d", g.seq),
		TokenID: token.ID,
		User:    token.User,
		Image:   image,
		Level:   token.Level,
		Session: session,
	}
	g.processes[process.ID] = process
	return process, nil
}

// Token returns one token by identifier.
func (g *WindowsIntegrityGradeGate) Token(tokenID string) (Token, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	token, ok := g.tokens[tokenID]
	return token, ok
}

// Object returns one object label by identifier.
func (g *WindowsIntegrityGradeGate) Object(objectID string) (ObjectLabel, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	object, ok := g.objects[objectID]
	return object, ok
}

// PendingElevations returns the pending requests in a deterministic order.
func (g *WindowsIntegrityGradeGate) PendingElevations() []ElevationRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	items := make([]ElevationRequest, 0, len(g.requests))
	for _, req := range g.requests {
		if req.state == RequestPending {
			items = append(items, toElevationRequest(req))
		}
	}
	return sortedElevationItems(items)
}

// AdvanceEpoch moves the logical epoch forward and resets per-epoch request
// counters. The cooldown deadline is epoch-based and is not cleared here.
func (g *WindowsIntegrityGradeGate) AdvanceEpoch() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.epoch++
	g.userCounts = make(map[string]int)
	g.binaryCounts = make(map[string]int)
	g.stats.Epoch = g.epoch
	return g.epoch
}

// Stats reports the counters of the gate. Gauge fields are derived from the
// live maps so they never drift from the stored state.
func (g *WindowsIntegrityGradeGate) Stats() GradeStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.statsLocked()
}

// statsLocked computes the current counters; the caller must hold g.mu.
func (g *WindowsIntegrityGradeGate) statsLocked() GradeStats {
	stats := g.stats
	stats.Epoch = g.epoch
	stats.Tokens = len(g.tokens)
	stats.Objects = len(g.objects)
	stats.Processes = len(g.processes)
	stats.Pending = 0
	for _, req := range g.requests {
		if req.state == RequestPending {
			stats.Pending++
		}
	}
	return stats
}

// Snapshot exports tokens, labels, requests, processes and counters.
func (g *WindowsIntegrityGradeGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	snap := gradeSnapshot{
		Config:        g.cfg,
		Epoch:         g.epoch,
		CooldownUntil: g.cooldownUntil,
		Tokens:        make([]Token, 0, len(g.tokens)),
		Objects:       make([]ObjectLabel, 0, len(g.objects)),
		Requests:      make([]ElevationRequest, 0, len(g.requests)),
		Processes:     make([]Process, 0, len(g.processes)),
		Seq:           g.seq,
		UserCounts:    make(map[string]int, len(g.userCounts)),
		BinaryCounts:  make(map[string]int, len(g.binaryCounts)),
		Stats:         g.statsLocked(),
	}
	for _, token := range g.tokens {
		snap.Tokens = append(snap.Tokens, token)
	}
	for _, object := range g.objects {
		snap.Objects = append(snap.Objects, object)
	}
	for _, req := range g.requests {
		snap.Requests = append(snap.Requests, toElevationRequest(req))
	}
	for _, process := range g.processes {
		snap.Processes = append(snap.Processes, process)
	}
	for user, count := range g.userCounts {
		snap.UserCounts[user] = count
	}
	for binary, count := range g.binaryCounts {
		snap.BinaryCounts[binary] = count
	}
	sort.Slice(snap.Tokens, func(i, j int) bool { return snap.Tokens[i].ID < snap.Tokens[j].ID })
	sort.Slice(snap.Objects, func(i, j int) bool { return snap.Objects[i].ID < snap.Objects[j].ID })
	sort.Slice(snap.Requests, func(i, j int) bool { return snap.Requests[i].ID < snap.Requests[j].ID })
	sort.Slice(snap.Processes, func(i, j int) bool { return snap.Processes[i].ID < snap.Processes[j].ID })
	g.mu.Unlock()
	return marshalGradeSnapshot(snap)
}

// Restore replaces the whole gate state with a snapshot. The snapshot is fully
// decoded and validated before any live state is touched, so a malformed
// snapshot leaves the gate unchanged.
func (g *WindowsIntegrityGradeGate) Restore(data []byte) error {
	var snap gradeSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	if !validGradeConfig(snap.Config) {
		return ErrBadSnapshot
	}
	for _, token := range snap.Tokens {
		if !validLevel(token.Level) || token.ID == "" {
			return ErrBadSnapshot
		}
	}
	for _, object := range snap.Objects {
		if !validLevel(object.Level) || object.ID == "" {
			return ErrBadSnapshot
		}
	}
	for _, req := range snap.Requests {
		if req.ID == "" || req.TokenID == "" ||
			(req.State != RequestPending && req.State != RequestApproved && req.State != RequestDenied) {
			return ErrBadSnapshot
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg = snap.Config
	g.epoch = snap.Epoch
	g.cooldownUntil = snap.CooldownUntil
	g.seq = snap.Seq
	g.tokens = make(map[string]Token, len(snap.Tokens))
	for _, token := range snap.Tokens {
		g.tokens[token.ID] = token
	}
	g.objects = make(map[string]ObjectLabel, len(snap.Objects))
	for _, object := range snap.Objects {
		g.objects[object.ID] = object
	}
	g.requests = make(map[string]*elevationInternal, len(snap.Requests))
	for _, req := range snap.Requests {
		internal := &elevationInternal{
			id:       req.ID,
			tokenID:  req.TokenID,
			user:     req.User,
			binary:   req.Binary,
			reason:   req.Reason,
			state:    req.State,
			epoch:    req.Epoch,
			consumed: req.Consumed,
		}
		g.requests[internal.id] = internal
	}
	g.processes = make(map[string]Process, len(snap.Processes))
	for _, process := range snap.Processes {
		g.processes[process.ID] = process
	}
	g.userCounts = snap.UserCounts
	if g.userCounts == nil {
		g.userCounts = make(map[string]int)
	}
	g.binaryCounts = snap.BinaryCounts
	if g.binaryCounts == nil {
		g.binaryCounts = make(map[string]int)
	}
	g.stats = snap.Stats
	return nil
}

// toElevationRequest copies internal request state into the exported DTO.
func toElevationRequest(req *elevationInternal) ElevationRequest {
	return ElevationRequest{
		ID:       req.id,
		TokenID:  req.tokenID,
		User:     req.user,
		Binary:   req.binary,
		Reason:   req.reason,
		State:    req.state,
		Epoch:    req.epoch,
		Consumed: req.consumed,
	}
}

// gradeSnapshot is the serialized form written by Snapshot.
type gradeSnapshot struct {
	Config        GradeConfig
	Epoch         uint64
	CooldownUntil uint64
	Tokens        []Token
	Objects       []ObjectLabel
	Requests      []ElevationRequest
	Processes     []Process
	Seq           int
	UserCounts    map[string]int
	BinaryCounts  map[string]int
	Stats         GradeStats
}

// validGradeConfig reports whether the bounds are usable.
func validGradeConfig(cfg GradeConfig) bool {
	return cfg.MaxPendingRequests > 0 &&
		cfg.MaxRequestsPerUser > 0 &&
		cfg.MaxRequestsPerBinary > 0 &&
		cfg.CooldownEpochs > 0 &&
		cfg.ElevatedLevel >= LevelHigh &&
		cfg.ElevatedLevel <= LevelSystem &&
		cfg.MaxTokens > 0 &&
		cfg.MaxObjects > 0
}

// validLevel reports whether a level is in the defined range.
func validLevel(level IntegrityLevel) bool {
	return level >= LevelLow && level <= LevelSystem
}

// needsWriteUp reports whether an access kind belongs to the write family.
func needsWriteUp(access AccessKind) bool {
	return access == AccessWrite || access == AccessCreate || access == AccessDelete
}

// marshalGradeSnapshot encodes a snapshot.
func marshalGradeSnapshot(snap gradeSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// sortedElevationItems renders pending requests in identifier order.
func sortedElevationItems(items []ElevationRequest) []ElevationRequest {
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	return items
}

// requestIdentifier renders an elevation request identifier.
func requestIdentifier(seq int) string {
	return fmt.Sprintf("req-%d", seq)
}
