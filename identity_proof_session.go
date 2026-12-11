package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the proof gate.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrSessionExists   = errors.New("proof session already exists")
	ErrSessionNotFound = errors.New("proof session not found")
	ErrSessionClosed   = errors.New("proof session already closed")
	ErrEvidenceExists  = errors.New("evidence already submitted")
	ErrEvidenceCap     = errors.New("evidence capacity exhausted")
	ErrEvidenceInvalid = errors.New("evidence kinds insufficient")
	ErrScoreTooLow     = errors.New("proof score below threshold")
	ErrSessionCap      = errors.New("proof session capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Proof session and evidence states kept by the gate.
const (
	SessionOpen       = "open"
	SessionVerified   = "verified"
	SessionRejected   = "rejected"
	SessionExpired    = "expired"
	EvidenceSubmitted = "submitted"
)

// ProofConfig bounds one proof gate.
type ProofConfig struct {
	MaxSessions           int
	MaxEvidencePerSession int
	MinScore              int
	MaxComparisons        int
}

// ProofSession is the externally visible state of one proof session.
type ProofSession struct {
	ID        string
	Principal string
	State     string
	Attempts  int
}

// ProofEvidence is one piece of evidence submitted to a session.
type ProofEvidence struct {
	ID        string
	SessionID string
	Kind      string
	Score     int
}

// ProofVerdict is the outcome of one evaluated proof session.
type ProofVerdict struct {
	SessionID string
	Principal string
	State     string
	Score     int
}

// ProofStats counts the activity of one gate.
type ProofStats struct {
	Sessions    int
	Active      int
	Evidence    int
	Verified    int
	Rejected    int
	Expired     int
	Comparisons int
}

// IdentityProofGate tracks proof sessions, their evidence and the resulting
// verification verdict.
type IdentityProofGate struct {
	cfg      ProofConfig
	mu       sync.Mutex
	seq      uint64
	sessions map[string]*sessionEntry
	evidence map[string]*ProofEvidence
	stats    ProofStats
}

// sessionEntry is one proof session and the state that is not part of its
// public view.
type sessionEntry struct {
	session     ProofSession
	evidenceIDs []string
	verdict     ProofVerdict
}

// NewIdentityProofGate builds an empty gate with the given bounds.
func NewIdentityProofGate(cfg ProofConfig) *IdentityProofGate {
	return &IdentityProofGate{
		cfg:      cfg,
		sessions: make(map[string]*sessionEntry),
		evidence: make(map[string]*ProofEvidence),
	}
}

// Configure replaces the bounds of the gate.
func (g *IdentityProofGate) Configure(cfg ProofConfig) error {
	return errNotImplemented
}

// Config returns the bounds the gate was built with.
func (g *IdentityProofGate) Config() ProofConfig {
	return g.cfg
}

// OpenSession starts one proof session for a principal.
func (g *IdentityProofGate) OpenSession(id, principal string) (ProofSession, error) {
	return ProofSession{}, errNotImplemented
}

// SubmitEvidence adds one piece of evidence to an open session.
func (g *IdentityProofGate) SubmitEvidence(sessionID, evidenceID, kind string, score int) (ProofEvidence, error) {
	return ProofEvidence{}, errNotImplemented
}

// Evaluate computes the verdict of one open session.
func (g *IdentityProofGate) Evaluate(sessionID string) (ProofVerdict, error) {
	return ProofVerdict{}, errNotImplemented
}

// RejectSession closes one open session as rejected.
func (g *IdentityProofGate) RejectSession(sessionID string) (ProofSession, error) {
	return ProofSession{}, errNotImplemented
}

// ExpireSession closes one open session as expired.
func (g *IdentityProofGate) ExpireSession(sessionID string) (ProofSession, error) {
	return ProofSession{}, errNotImplemented
}

// SessionView returns the public view of one proof session.
func (g *IdentityProofGate) SessionView(id string) (ProofSession, bool) {
	return ProofSession{}, false
}

// HasSession reports whether one proof session is known.
func (g *IdentityProofGate) HasSession(id string) bool {
	return false
}

// EvidenceView returns the public view of one piece of evidence.
func (g *IdentityProofGate) EvidenceView(id string) (ProofEvidence, bool) {
	return ProofEvidence{}, false
}

// SessionEvidence lists the evidence submitted to one session.
func (g *IdentityProofGate) SessionEvidence(sessionID string) ([]ProofEvidence, error) {
	return nil, errNotImplemented
}

// EvidenceCount reports how many evidence items one session has.
func (g *IdentityProofGate) EvidenceCount(sessionID string) (int, error) {
	return 0, errNotImplemented
}

// SessionCount reports how many open sessions a principal has.
func (g *IdentityProofGate) SessionCount(principal string) (int, error) {
	return 0, errNotImplemented
}

// HasVerifiedProof reports whether a principal has a verified session.
func (g *IdentityProofGate) HasVerifiedProof(principal string) bool {
	return false
}

// VerdictScore reports the score of one verified session.
func (g *IdentityProofGate) VerdictScore(sessionID string) (int, bool) {
	return 0, false
}

// PurgePrincipal removes every session and evidence item of a principal.
func (g *IdentityProofGate) PurgePrincipal(principal string) (int, error) {
	return 0, errNotImplemented
}

// ActiveSessionCount reports how many sessions are open.
func (g *IdentityProofGate) ActiveSessionCount() int {
	return 0
}

// Generation reports how many sessions the gate has opened.
func (g *IdentityProofGate) Generation() uint64 {
	return 0
}

// Stats reports the counters of the gate.
func (g *IdentityProofGate) Stats() ProofStats {
	return ProofStats{}
}

// Snapshot exports the sessions, evidence, verdicts and counters.
func (g *IdentityProofGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state with a snapshot.
func (g *IdentityProofGate) Restore(data []byte) error {
	return errNotImplemented
}

// proofSnapshot is the serialized form written by Snapshot.
type proofSnapshot struct {
	Config   ProofConfig
	Seq      uint64
	Sessions []ProofSession
	Evidence []ProofEvidence
	Verdicts map[string]ProofVerdict
	Stats    ProofStats
}

// marshalProofSnapshot encodes a snapshot.
func marshalProofSnapshot(snap proofSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validProofConfig reports whether the bounds are usable.
func validProofConfig(cfg ProofConfig) bool {
	return cfg.MaxSessions > 0 && cfg.MaxEvidencePerSession > 0 && cfg.MinScore > 0 && cfg.MaxComparisons > 0
}
