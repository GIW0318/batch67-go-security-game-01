package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while selecting the document application, running PACE and
// exchanging protected messages.
var (
	ErrInvalidRequest     = errors.New("invalid request")
	ErrStateViolation     = errors.New("session state does not allow this operation")
	ErrUnsupportedMapping = errors.New("unsupported mapping algorithm")
	ErrPasswordMismatch   = errors.New("password does not match")
	ErrDocumentBlocked    = errors.New("document is blocked")
	ErrSessionNotFound    = errors.New("session not found")
	ErrSessionTerminated  = errors.New("session already terminated")
	ErrTokenMismatch      = errors.New("authentication token mismatch")
	ErrCounterMismatch    = errors.New("send sequence counter mismatch")
	ErrIntegrity          = errors.New("secure messaging integrity check failed")
	ErrAPDUBudget         = errors.New("message budget exhausted")
	ErrChainTooLong       = errors.New("chained data exceeds the limit")
	ErrSessionExpired     = errors.New("session lifetime expired")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// PaceConfig carries the supported mapping algorithms and the hard limits of
// one read session.
type PaceConfig struct {
	MappingAlgorithms []string
	MaxAttempts       int
	MaxAPDUs          int
	MaxChainBytes     int
	SessionLifetime   int64
}

// PacePassword is the password reference and value derived from the MRZ or the
// CAN of one document.
type PacePassword struct {
	Reference string
	Value     string
}

// PaceState describes how far one PACE session has progressed.
type PaceState int

const (
	// PaceIdle means no application was selected.
	PaceIdle PaceState = iota
	// PaceAppSelected means the application is selected and PACE may start.
	PaceAppSelected
	// PaceStarted means the document chose a mapping and an ephemeral key.
	PaceStarted
	// PaceMapped means both ephemeral public values and the shared secret are
	// bound to the session.
	PaceMapped
	// PaceSecureMessaging means both tokens matched and messages may flow.
	PaceSecureMessaging
	// PaceTerminated means the session is terminal.
	PaceTerminated
)

// PaceSession is the document visible state of one PACE session.
type PaceSession struct {
	ID                string
	State             PaceState
	Mapping           string
	PasswordReference string
	DocumentPublic    string
	ReaderPublic      string
	SendCounter       int
	KeyGeneration     int
	CreatedAt         int64
}

// PaceStats reports attempt, session and message counters.
type PaceStats struct {
	Attempts   int
	Failures   int
	Sessions   int
	Terminated int
	APDUs      int
}

// PaceDocumentChannel owns the document password, the attempt counter and the
// PACE sessions of one document.
type PaceDocumentChannel struct {
	cfg      PaceConfig
	password PacePassword
	now      int64
	mu       sync.Mutex
}

// NewPaceDocumentChannel builds a document channel bound to one password.
func NewPaceDocumentChannel(cfg PaceConfig, password PacePassword) *PaceDocumentChannel {
	return &PaceDocumentChannel{cfg: cfg, password: password}
}

// Config returns the mapping algorithms and hard limits.
func (d *PaceDocumentChannel) Config() PaceConfig {
	return d.cfg
}

// PasswordReference returns the reference of the bound password.
func (d *PaceDocumentChannel) PasswordReference() string {
	return d.password.Reference
}

// SetNow moves the logical clock used for session lifetime checks.
func (d *PaceDocumentChannel) SetNow(now int64) {
	d.now = now
}

// SelectApplication selects the travel document application. PACE cannot start
// before a non-empty application is selected.
func (d *PaceDocumentChannel) SelectApplication(appID string) error {
	return errNotImplemented
}

// StartPace negotiates the mapping algorithm and consumes one password attempt
// when the presented password does not match.
func (d *PaceDocumentChannel) StartPace(mapping string, presentedPassword string) (PaceSession, error) {
	return PaceSession{}, errNotImplemented
}

// MapKeys binds the reader ephemeral public value to the session transcript.
func (d *PaceDocumentChannel) MapKeys(sessionID string, readerPublic string) (PaceSession, error) {
	return PaceSession{}, errNotImplemented
}

// DocumentToken builds the document authentication token over the transcript.
func (d *PaceDocumentChannel) DocumentToken(sessionID string) ([]byte, error) {
	return nil, errNotImplemented
}

// ReaderToken builds the reader authentication token over the transcript.
func (d *PaceDocumentChannel) ReaderToken(sessionID string) ([]byte, error) {
	return nil, errNotImplemented
}

// VerifyTokens checks both tokens in constant time and opens secure messaging.
func (d *PaceDocumentChannel) VerifyTokens(sessionID string, documentToken, readerToken []byte) (PaceSession, error) {
	return PaceSession{}, errNotImplemented
}

// SealMessage protects one payload with the next send sequence counter.
func (d *PaceDocumentChannel) SealMessage(sessionID string, payload []byte) ([]byte, error) {
	return nil, errNotImplemented
}

// OpenMessage verifies and unwraps one protected payload.
func (d *PaceDocumentChannel) OpenMessage(sessionID string, sealed []byte) ([]byte, error) {
	return nil, errNotImplemented
}

// Session returns a copy of one session record.
func (d *PaceDocumentChannel) Session(sessionID string) (PaceSession, bool) {
	return PaceSession{}, false
}

// Attempts reports the remaining password attempts of the document.
func (d *PaceDocumentChannel) Attempts() int {
	return 0
}

// Blocked reports whether the document is blocked after exhausted attempts.
func (d *PaceDocumentChannel) Blocked() bool {
	return false
}

// Terminate closes one session and removes its keys. Repeated terminates are
// accepted.
func (d *PaceDocumentChannel) Terminate(sessionID string) error {
	return errNotImplemented
}

// Stats reports attempt, session and message counters.
func (d *PaceDocumentChannel) Stats() PaceStats {
	return PaceStats{}
}

// Snapshot exports the attempt counter, blocking state and live sessions.
func (d *PaceDocumentChannel) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the document state from a snapshot.
func (d *PaceDocumentChannel) Restore(data []byte) error {
	return errNotImplemented
}
