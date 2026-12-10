package task

import (
	"encoding/json"
	"errors"
	"hash/crc32"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Errors reported by the honeypot session ledger.
var (
	ErrInvalidInput      = errors.New("invalid input")
	ErrSessionQuota      = errors.New("session quota exhausted")
	ErrSessionMissing    = errors.New("session not tracked")
	ErrSessionSealed     = errors.New("session already sealed")
	ErrSessionTerminated = errors.New("session already terminated")
	ErrTokenQuota        = errors.New("token quota exhausted")
	ErrTokenLimit        = errors.New("per-session token limit reached")
	ErrTokenExists       = errors.New("token already issued")
	ErrTokenMissing      = errors.New("token not indexed")
	ErrTokenRevoked      = errors.New("token already revoked")
	ErrBudget            = errors.New("capture byte budget exhausted")
	ErrCorruptSnapshot   = errors.New("malformed snapshot")
)

// Lifecycle states of one honeypot session.
const (
	StatusOpen       = "open"
	StatusSealed     = "sealed"
	StatusTerminated = "terminated"
)

const (
	snapshotMagic   = "gsb/batch67-go-security-honeypot-session-ledger/snapshot/v1"
	snapshotVersion = 1
)

// Config bounds one honeypot session ledger instance.
type Config struct {
	MaxSessions         int
	MaxTokens           int
	MaxTokensPerSession int
	MaxCaptureBytes     int
	ByteBudget          int
	BatchLimit          int
}

// Stats counts the activity of one honeypot session ledger instance.
type Stats struct {
	Sessions      int
	Active        int
	Sealed        int
	Terminated    int
	TokensIssued  int
	TokensRevoked int
	Captures      int
	Rejected      int
	Batches       int
	Bytes         int
	Generation    uint64
}

// SessionInput describes one attacker session opened by a sensor.
type SessionInput struct {
	Sensor  string
	Service string
	Peer    string
	Label   string
}

// OpenReceipt is the disposition of one session opening.
type OpenReceipt struct {
	SessionID string
	Status    string
	Active    int
	Sessions  int
}

// Session is the externally visible shape of one tracked session.
type Session struct {
	ID       string
	Sensor   string
	Service  string
	Peer     string
	Label    string
	Status   string
	Captures int
	Bytes    int
	Tokens   int
}

// CaptureReceipt is the disposition of one capture append.
type CaptureReceipt struct {
	SessionID string
	Captures  int
	Bytes     int
	Budget    int
}

// SealResult is the disposition of one seal or terminate request.
type SealResult struct {
	SessionID string
	Status    string
	Sealed    bool
	Captures  int
	Bytes     int
}

// Token is the externally visible shape of one issued token.
type Token struct {
	Value     string
	SessionID string
	Active    bool
}

// TokenReceipt is the disposition of one token operation.
type TokenReceipt struct {
	Value         string
	SessionID     string
	Active        bool
	Tokens        int
	SessionTokens int
}

// Watermark is the visible marker of one checkpoint.
type Watermark struct {
	Generation uint64
	Sessions   int
	Tokens     int
	Active     int
	Bytes      int
}

// sessionRecord is the private state of one tracked session. tokenValues is the
// reverse index from the session to every globally indexed token value, and
// deliberately retains revoked tokens as well.
type sessionRecord struct {
	id          string
	sensor      string
	service     string
	peer        string
	label       string
	status      string
	captures    int
	bytes       int
	tokens      int
	tokenValues []string
	seq         uint64
}

// tokenRecord is the private state of one issued token.
type tokenRecord struct {
	value     string
	sessionID string
	active    bool
	seq       uint64
}

// HoneypotSessionLedger couples the session table with the token index and one
// shared capture byte budget.
type HoneypotSessionLedger struct {
	mu         sync.Mutex
	cfg        Config
	generation uint64
	seq        uint64
	sessions   map[string]*sessionRecord
	tokens     map[string]*tokenRecord
	stats      Stats
	mark       Watermark
	marked     bool
}

// NewHoneypotSessionLedger builds an empty ledger with the given bounds.
func NewHoneypotSessionLedger(cfg Config) *HoneypotSessionLedger {
	return &HoneypotSessionLedger{
		cfg:        cfg,
		generation: 1,
		sessions:   make(map[string]*sessionRecord),
		tokens:     make(map[string]*tokenRecord),
		stats:      Stats{Generation: 1},
	}
}

// Config returns the bounds the instance was built with.
func (l *HoneypotSessionLedger) Config() Config {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// Configure replaces the bounds after validating them.
func (l *HoneypotSessionLedger) Configure(cfg Config) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !validConfig(cfg) {
		return l.rejectLocked(ErrInvalidInput)
	}
	l.cfg = cfg
	return nil
}

// OpenSession starts tracking one attacker session.
func (l *HoneypotSessionLedger) OpenSession(input SessionInput) (OpenReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if blank(input.Sensor) || blank(input.Service) || blank(input.Peer) {
		return OpenReceipt{}, l.rejectLocked(ErrInvalidInput)
	}
	if len(l.sessions) >= l.cfg.MaxSessions {
		return OpenReceipt{}, l.rejectLocked(ErrSessionQuota)
	}

	l.seq++
	id := "sess-" + strconv.FormatUint(l.seq, 10)
	record := &sessionRecord{
		id:      id,
		sensor:  input.Sensor,
		service: input.Service,
		peer:    input.Peer,
		label:   input.Label,
		status:  StatusOpen,
		seq:     l.seq,
	}
	l.sessions[id] = record
	l.stats.Sessions++
	l.stats.Active++
	return OpenReceipt{
		SessionID: id,
		Status:    StatusOpen,
		Active:    l.stats.Active,
		Sessions:  l.stats.Sessions,
	}, nil
}

// SealSession records the capture of one active session in the ledger.
func (l *HoneypotSessionLedger) SealSession(sessionID string) (SealResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if blank(sessionID) {
		return SealResult{}, l.rejectLocked(ErrInvalidInput)
	}
	record, ok := l.sessions[sessionID]
	if !ok {
		return SealResult{}, l.rejectLocked(ErrSessionMissing)
	}
	switch record.status {
	case StatusOpen:
		record.status = StatusSealed
		l.stats.Active--
		l.stats.Sealed++
		return SealResult{
			SessionID: record.id,
			Status:    StatusSealed,
			Sealed:    true,
			Captures:  record.captures,
			Bytes:     record.bytes,
		}, nil
	case StatusSealed:
		return SealResult{}, l.rejectLocked(ErrSessionSealed)
	default:
		return SealResult{}, l.rejectLocked(ErrSessionTerminated)
	}
}

// TerminateSession closes one active session without sealing it.
func (l *HoneypotSessionLedger) TerminateSession(sessionID string) (SealResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if blank(sessionID) {
		return SealResult{}, l.rejectLocked(ErrInvalidInput)
	}
	record, ok := l.sessions[sessionID]
	if !ok {
		return SealResult{}, l.rejectLocked(ErrSessionMissing)
	}
	switch record.status {
	case StatusOpen:
		record.status = StatusTerminated
		l.stats.Active--
		l.stats.Terminated++
		return SealResult{
			SessionID: record.id,
			Status:    StatusTerminated,
			Sealed:    false,
			Captures:  record.captures,
			Bytes:     record.bytes,
		}, nil
	case StatusSealed:
		return SealResult{}, l.rejectLocked(ErrSessionSealed)
	default:
		return SealResult{}, l.rejectLocked(ErrSessionTerminated)
	}
}

// Session reports one tracked session by identifier.
func (l *HoneypotSessionLedger) Session(sessionID string) (Session, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	record, ok := l.sessions[sessionID]
	if !ok {
		return Session{}, false
	}
	return sessionView(record), true
}

// SessionIDs reports the tracked session identifiers in lexical order.
func (l *HoneypotSessionLedger) SessionIDs() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	ids := make([]string, 0, len(l.sessions))
	for _, record := range l.sessions {
		ids = append(ids, record.id)
	}
	sort.Strings(ids)
	return ids
}

// AppendCapture adds captured bytes to one active session.
func (l *HoneypotSessionLedger) AppendCapture(sessionID string, data []byte) (CaptureReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if blank(sessionID) || len(data) == 0 || len(data) > l.cfg.MaxCaptureBytes {
		return CaptureReceipt{}, l.rejectLocked(ErrInvalidInput)
	}
	record, ok := l.sessions[sessionID]
	if !ok {
		return CaptureReceipt{}, l.rejectLocked(ErrSessionMissing)
	}
	switch record.status {
	case StatusOpen:
	case StatusSealed:
		return CaptureReceipt{}, l.rejectLocked(ErrSessionSealed)
	default:
		return CaptureReceipt{}, l.rejectLocked(ErrSessionTerminated)
	}
	if l.stats.Bytes >= l.cfg.ByteBudget || len(data) > l.cfg.ByteBudget-l.stats.Bytes {
		return CaptureReceipt{}, l.rejectLocked(ErrBudget)
	}

	record.captures++
	record.bytes += len(data)
	l.stats.Captures++
	l.stats.Bytes += len(data)
	return CaptureReceipt{
		SessionID: record.id,
		Captures:  record.captures,
		Bytes:     record.bytes,
		Budget:    l.cfg.ByteBudget - record.bytes,
	}, nil
}

// IssueToken indexes one token for an active session.
func (l *HoneypotSessionLedger) IssueToken(sessionID, value string) (TokenReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if blank(sessionID) || blank(value) {
		return TokenReceipt{}, l.rejectLocked(ErrInvalidInput)
	}
	record, ok := l.sessions[sessionID]
	if !ok {
		return TokenReceipt{}, l.rejectLocked(ErrSessionMissing)
	}
	switch record.status {
	case StatusOpen:
	case StatusSealed:
		return TokenReceipt{}, l.rejectLocked(ErrSessionSealed)
	default:
		return TokenReceipt{}, l.rejectLocked(ErrSessionTerminated)
	}
	if _, exists := l.tokens[value]; exists {
		return TokenReceipt{}, l.rejectLocked(ErrTokenExists)
	}
	if record.tokens >= l.cfg.MaxTokensPerSession {
		return TokenReceipt{}, l.rejectLocked(ErrTokenLimit)
	}
	if len(l.tokens) >= l.cfg.MaxTokens {
		return TokenReceipt{}, l.rejectLocked(ErrTokenQuota)
	}

	l.seq++
	token := &tokenRecord{
		value:     value,
		sessionID: record.id,
		active:    true,
		seq:       l.seq,
	}
	l.tokens[value] = token
	record.tokens++
	record.tokenValues = append(record.tokenValues, value)
	l.stats.TokensIssued++
	return TokenReceipt{
		Value:         value,
		SessionID:     record.id,
		Active:        true,
		Tokens:        len(l.tokens),
		SessionTokens: record.tokens,
	}, nil
}

// RevokeToken retires one active token.
func (l *HoneypotSessionLedger) RevokeToken(value string) (TokenReceipt, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if blank(value) {
		return TokenReceipt{}, l.rejectLocked(ErrInvalidInput)
	}
	token, ok := l.tokens[value]
	if !ok {
		return TokenReceipt{}, l.rejectLocked(ErrTokenMissing)
	}
	if !token.active {
		return TokenReceipt{}, l.rejectLocked(ErrTokenRevoked)
	}
	token.active = false
	l.stats.TokensRevoked++
	record := l.sessions[token.sessionID]
	return TokenReceipt{
		Value:         token.value,
		SessionID:     token.sessionID,
		Active:        false,
		Tokens:        len(l.tokens),
		SessionTokens: record.tokens,
	}, nil
}

// Token reports one indexed token by value.
func (l *HoneypotSessionLedger) Token(value string) (Token, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	token, ok := l.tokens[value]
	if !ok {
		return Token{}, false
	}
	return Token{Value: token.value, SessionID: token.sessionID, Active: token.active}, true
}

// Tokens reports every indexed token value in lexical order.
func (l *HoneypotSessionLedger) Tokens() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	values := make([]string, 0, len(l.tokens))
	for value := range l.tokens {
		values = append(values, value)
	}
	sort.Strings(values)
	return values
}

// SessionTokens reports the token values of one session in lexical order.
func (l *HoneypotSessionLedger) SessionTokens(sessionID string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	record, ok := l.sessions[sessionID]
	if !ok {
		return nil
	}
	values := append([]string(nil), record.tokenValues...)
	sort.Strings(values)
	return values
}

// ActiveCount reports how many sessions are active.
func (l *HoneypotSessionLedger) ActiveCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats.Active
}

// SealedCount reports how many sessions are sealed.
func (l *HoneypotSessionLedger) SealedCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats.Sealed
}

// TerminatedCount reports how many sessions are terminated.
func (l *HoneypotSessionLedger) TerminatedCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats.Terminated
}

// Bytes reports the capture bytes retained by the instance.
func (l *HoneypotSessionLedger) Bytes() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats.Bytes
}

// Budget reports the current capture byte budget.
func (l *HoneypotSessionLedger) Budget() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg.ByteBudget
}

// SetBudget replaces the capture byte budget after validating it.
func (l *HoneypotSessionLedger) SetBudget(bytes int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if bytes <= 0 {
		return l.rejectLocked(ErrInvalidInput)
	}
	l.cfg.ByteBudget = bytes
	return nil
}

// TokenLimit reports the current total token limit.
func (l *HoneypotSessionLedger) TokenLimit() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg.MaxTokens
}

// SetTokenLimit replaces the total token limit after validating it.
func (l *HoneypotSessionLedger) SetTokenLimit(limit int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if limit <= 0 {
		return l.rejectLocked(ErrInvalidInput)
	}
	l.cfg.MaxTokens = limit
	return nil
}

// TokenCount reports how many tokens have been issued.
func (l *HoneypotSessionLedger) TokenCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.tokens)
}

// Generation reports the current checkpoint generation.
func (l *HoneypotSessionLedger) Generation() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.generation
}

// Checkpoint advances the instance generation and returns the new marker.
func (l *HoneypotSessionLedger) Checkpoint() (Watermark, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.generation++
	l.stats.Generation = l.generation
	l.mark = Watermark{
		Generation: l.generation,
		Sessions:   len(l.sessions),
		Tokens:     len(l.tokens),
		Active:     l.stats.Active,
		Bytes:      l.stats.Bytes,
	}
	l.marked = true
	return l.mark, nil
}

// Watermark reports the current checkpoint marker.
func (l *HoneypotSessionLedger) Watermark() (Watermark, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mark, l.marked
}

// Stats reports the counters of the instance.
func (l *HoneypotSessionLedger) Stats() Stats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stats
}

type snapshotEnvelope struct {
	Magic   string          `json:"magic"`
	Version int             `json:"version"`
	CRC32   uint32          `json:"crc32"`
	Payload json.RawMessage `json:"payload"`
}

type snapshotData struct {
	Config     Config            `json:"config"`
	Generation uint64            `json:"generation"`
	Sequence   uint64            `json:"sequence"`
	Sessions   []snapshotSession `json:"sessions"`
	Tokens     []snapshotToken   `json:"tokens"`
	Stats      Stats             `json:"stats"`
	Mark       Watermark         `json:"mark"`
	Marked     bool              `json:"marked"`
}

type snapshotSession struct {
	ID       string `json:"id"`
	Sensor   string `json:"sensor"`
	Service  string `json:"service"`
	Peer     string `json:"peer"`
	Label    string `json:"label"`
	Status   string `json:"status"`
	Captures int    `json:"captures"`
	Bytes    int    `json:"bytes"`
	Tokens   int    `json:"tokens"`
	Seq      uint64 `json:"seq"`
}

type snapshotToken struct {
	Value     string `json:"value"`
	SessionID string `json:"session_id"`
	Active    bool   `json:"active"`
	Seq       uint64 `json:"seq"`
}

// Snapshot exports an opaque copy of the whole instance.
func (l *HoneypotSessionLedger) Snapshot() ([]byte, error) {
	l.mu.Lock()
	snapshot := snapshotData{
		Config:     l.cfg,
		Generation: l.generation,
		Sequence:   l.seq,
		Stats:      l.stats,
		Mark:       l.mark,
		Marked:     l.marked,
		Sessions:   make([]snapshotSession, 0, len(l.sessions)),
		Tokens:     make([]snapshotToken, 0, len(l.tokens)),
	}
	for _, record := range l.sessions {
		snapshot.Sessions = append(snapshot.Sessions, snapshotSession{
			ID:       record.id,
			Sensor:   record.sensor,
			Service:  record.service,
			Peer:     record.peer,
			Label:    record.label,
			Status:   record.status,
			Captures: record.captures,
			Bytes:    record.bytes,
			Tokens:   record.tokens,
			Seq:      record.seq,
		})
	}
	for _, token := range l.tokens {
		snapshot.Tokens = append(snapshot.Tokens, snapshotToken{
			Value:     token.value,
			SessionID: token.sessionID,
			Active:    token.active,
			Seq:       token.seq,
		})
	}
	l.mu.Unlock()

	sort.Slice(snapshot.Sessions, func(i, j int) bool {
		return snapshot.Sessions[i].Seq < snapshot.Sessions[j].Seq
	})
	sort.Slice(snapshot.Tokens, func(i, j int) bool {
		return snapshot.Tokens[i].Seq < snapshot.Tokens[j].Seq
	})

	payload, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	envelope := snapshotEnvelope{
		Magic:   snapshotMagic,
		Version: snapshotVersion,
		CRC32:   crc32.ChecksumIEEE(payload),
		Payload: payload,
	}
	return json.Marshal(envelope)
}

// Restore replaces the instance state with a snapshot.
func (l *HoneypotSessionLedger) Restore(data []byte) error {
	next, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cfg = next.cfg
	l.generation = next.generation
	l.seq = next.seq
	l.sessions = next.sessions
	l.tokens = next.tokens
	l.stats = next.stats
	l.mark = next.mark
	l.marked = next.marked
	return nil
}

func decodeSnapshot(data []byte) (*HoneypotSessionLedger, error) {
	if len(data) == 0 {
		return nil, ErrCorruptSnapshot
	}
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, ErrCorruptSnapshot
	}
	if envelope.Magic != snapshotMagic || envelope.Version != snapshotVersion || len(envelope.Payload) == 0 {
		return nil, ErrCorruptSnapshot
	}
	if crc32.ChecksumIEEE(envelope.Payload) != envelope.CRC32 {
		return nil, ErrCorruptSnapshot
	}

	var snapshot snapshotData
	if err := json.Unmarshal(envelope.Payload, &snapshot); err != nil {
		return nil, ErrCorruptSnapshot
	}
	return buildSnapshotState(snapshot)
}

func buildSnapshotState(snapshot snapshotData) (*HoneypotSessionLedger, error) {
	if !validConfig(snapshot.Config) || snapshot.Generation == 0 {
		return nil, ErrCorruptSnapshot
	}
	if !validStats(snapshot.Stats) || snapshot.Stats.Generation != snapshot.Generation {
		return nil, ErrCorruptSnapshot
	}

	next := &HoneypotSessionLedger{
		cfg:        snapshot.Config,
		generation: snapshot.Generation,
		seq:        snapshot.Sequence,
		sessions:   make(map[string]*sessionRecord, len(snapshot.Sessions)),
		tokens:     make(map[string]*tokenRecord, len(snapshot.Tokens)),
		stats:      snapshot.Stats,
		mark:       snapshot.Mark,
		marked:     snapshot.Marked,
	}

	maxSequence := uint64(0)
	totalCaptures := 0
	totalBytes := 0
	for _, item := range snapshot.Sessions {
		if blank(item.ID) || blank(item.Sensor) || blank(item.Service) || blank(item.Peer) ||
			!validStatus(item.Status) || item.Captures < 0 || item.Bytes < 0 || item.Tokens < 0 || item.Seq == 0 {
			return nil, ErrCorruptSnapshot
		}
		if _, exists := next.sessions[item.ID]; exists {
			return nil, ErrCorruptSnapshot
		}
		record := &sessionRecord{
			id:       item.ID,
			sensor:   item.Sensor,
			service:  item.Service,
			peer:     item.Peer,
			label:    item.Label,
			status:   item.Status,
			captures: item.Captures,
			bytes:    item.Bytes,
			tokens:   item.Tokens,
			seq:      item.Seq,
		}
		next.sessions[item.ID] = record
		if item.Seq > maxSequence {
			maxSequence = item.Seq
		}
		totalCaptures += item.Captures
		totalBytes += item.Bytes
	}

	active := 0
	sealed := 0
	terminated := 0
	for _, record := range next.sessions {
		switch record.status {
		case StatusOpen:
			active++
		case StatusSealed:
			sealed++
		case StatusTerminated:
			terminated++
		}
	}

	revoked := 0
	for _, item := range snapshot.Tokens {
		if blank(item.Value) || blank(item.SessionID) || item.Seq == 0 {
			return nil, ErrCorruptSnapshot
		}
		record, ok := next.sessions[item.SessionID]
		if !ok {
			return nil, ErrCorruptSnapshot
		}
		if _, exists := next.tokens[item.Value]; exists {
			return nil, ErrCorruptSnapshot
		}
		token := &tokenRecord{
			value:     item.Value,
			sessionID: item.SessionID,
			active:    item.Active,
			seq:       item.Seq,
		}
		next.tokens[item.Value] = token
		record.tokenValues = append(record.tokenValues, item.Value)
		if item.Seq > maxSequence {
			maxSequence = item.Seq
		}
		if !item.Active {
			revoked++
		}
	}

	for _, record := range next.sessions {
		if record.tokens != len(record.tokenValues) {
			return nil, ErrCorruptSnapshot
		}
	}
	if snapshot.Sequence < maxSequence {
		return nil, ErrCorruptSnapshot
	}
	if snapshot.Stats.Sessions != len(next.sessions) ||
		snapshot.Stats.Active != active ||
		snapshot.Stats.Sealed != sealed ||
		snapshot.Stats.Terminated != terminated ||
		snapshot.Stats.TokensIssued != len(next.tokens) ||
		snapshot.Stats.TokensRevoked != revoked ||
		snapshot.Stats.Captures != totalCaptures ||
		snapshot.Stats.Bytes != totalBytes {
		return nil, ErrCorruptSnapshot
	}
	if snapshot.Marked {
		if snapshot.Mark.Generation == 0 || snapshot.Mark.Generation > snapshot.Generation ||
			snapshot.Mark.Sessions < 0 || snapshot.Mark.Tokens < 0 ||
			snapshot.Mark.Active < 0 || snapshot.Mark.Bytes < 0 {
			return nil, ErrCorruptSnapshot
		}
	}
	return next, nil
}

func validConfig(cfg Config) bool {
	return cfg.MaxSessions > 0 &&
		cfg.MaxTokens > 0 &&
		cfg.MaxTokensPerSession > 0 &&
		cfg.MaxCaptureBytes > 0 &&
		cfg.ByteBudget > 0 &&
		cfg.BatchLimit > 0
}

func validStats(stats Stats) bool {
	return stats.Sessions >= 0 &&
		stats.Active >= 0 &&
		stats.Sealed >= 0 &&
		stats.Terminated >= 0 &&
		stats.TokensIssued >= 0 &&
		stats.TokensRevoked >= 0 &&
		stats.Captures >= 0 &&
		stats.Rejected >= 0 &&
		stats.Batches >= 0 &&
		stats.Bytes >= 0 &&
		stats.Generation > 0
}

func validStatus(status string) bool {
	return status == StatusOpen || status == StatusSealed || status == StatusTerminated
}

func sessionView(record *sessionRecord) Session {
	return Session{
		ID:       record.id,
		Sensor:   record.sensor,
		Service:  record.service,
		Peer:     record.peer,
		Label:    record.label,
		Status:   record.status,
		Captures: record.captures,
		Bytes:    record.bytes,
		Tokens:   record.tokens,
	}
}

func blank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func (l *HoneypotSessionLedger) rejectLocked(err error) error {
	l.stats.Rejected++
	return err
}
