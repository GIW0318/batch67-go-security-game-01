package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering artifacts, assessing launches and
// restoring assessment state.
var (
	ErrInvalidRequest  = errors.New("invalid request")
	ErrArtifactUnknown = errors.New("artifact not registered")
	ErrPathConflict    = errors.New("path already registered with another digest")
	ErrArtifactBudget  = errors.New("artifact budget exceeded")
	ErrAttemptBudget   = errors.New("assessment attempt budget exhausted")
	ErrReleaseBudget   = errors.New("user release budget exhausted")
	ErrBadReleaseToken = errors.New("release confirmation does not match the artifact")
	ErrReleaseUsed     = errors.New("release confirmation already consumed")
	ErrBadSnapshot     = errors.New("malformed assessment snapshot")
)

// Assessment reasons reported in a decision.
const (
	ReasonAllowed          = "allowed"
	ReasonNoQuarantine     = "no_quarantine"
	ReasonSignatureMissing = "signature_missing"
	ReasonTicketMissing    = "notarization_missing"
	ReasonTicketMismatch   = "ticket_digest_mismatch"
	ReasonTicketExpired    = "ticket_expired"
	ReasonRevoked          = "signature_revoked"
	ReasonUserReleased     = "released_by_user"
)

// Ticket states reported by TicketStatus.
const (
	TicketValid    = "valid"
	TicketExpired  = "expired"
	TicketMissing  = "missing"
	TicketMismatch = "mismatch"
)

// QuarantineAttr is the quarantine attribute carried by a downloaded
// artifact.
type QuarantineAttr struct {
	SourceApp    string
	DownloadedAt int64
	Propagated   bool
}

// ArtifactSpec is one registered artifact together with its signing and
// notarization material.
type ArtifactSpec struct {
	Digest       string
	SignID       string
	TicketID     string
	TicketDigest string
	TicketExpiry int64
	SourceApp    string
	DownloadedAt int64
}

// AssessmentConfig bounds attempts, releases, ticket lifetime and artifact
// count.
type AssessmentConfig struct {
	MaxAttempts  int
	MaxReleases  int
	TicketTTL    int64
	MaxArtifacts int
}

// AssessmentDecision is the outcome of one first launch assessment.
type AssessmentDecision struct {
	Path         string
	Digest       string
	SignID       string
	TicketID     string
	Allowed      bool
	Reason       string
	ReleaseToken string
	Cached       bool
}

// AssessmentStats reports assessment and release counters.
type AssessmentStats struct {
	Artifacts        int
	Assessments      int
	Allowed          int
	Denied           int
	Releases         int
	Expired          int
	RevokedHits      int
	CacheHits        int
	BudgetRejections int
}

// MacosGatekeeperAssessmentGate owns quarantine attributes, assessment
// records and one shot user releases.
type MacosGatekeeperAssessmentGate struct {
	cfg AssessmentConfig
	mu  sync.Mutex
}

// NewMacosGatekeeperAssessmentGate builds an empty gate with the given
// bounds.
func NewMacosGatekeeperAssessmentGate(cfg AssessmentConfig) *MacosGatekeeperAssessmentGate {
	return &MacosGatekeeperAssessmentGate{cfg: cfg}
}

// Config returns the bounds the gate was built with.
func (g *MacosGatekeeperAssessmentGate) Config() AssessmentConfig {
	return g.cfg
}

// RegisterArtifact stores one artifact under its path and stamps it with a
// quarantine attribute when a source application is supplied.
func (g *MacosGatekeeperAssessmentGate) RegisterArtifact(path string, spec ArtifactSpec) error {
	return errNotImplemented
}

// RemoveArtifact drops one registered artifact and its assessment record.
func (g *MacosGatekeeperAssessmentGate) RemoveArtifact(path string) error {
	return errNotImplemented
}

// QuarantineOf returns the quarantine attribute stored for a path.
func (g *MacosGatekeeperAssessmentGate) QuarantineOf(path string) (QuarantineAttr, bool) {
	return QuarantineAttr{}, false
}

// Propagate copies the quarantine attribute from one artifact to another.
func (g *MacosGatekeeperAssessmentGate) Propagate(srcPath, dstPath string) error {
	return errNotImplemented
}

// Assess evaluates one first launch against quarantine, signature,
// notarization ticket and revocation state.
func (g *MacosGatekeeperAssessmentGate) Assess(path string, now int64) (AssessmentDecision, error) {
	return AssessmentDecision{}, errNotImplemented
}

// Release records a one shot user confirmation bound to the assessed digest.
func (g *MacosGatekeeperAssessmentGate) Release(path, token string, now int64) error {
	return errNotImplemented
}

// Revoke marks a signing identity as revoked.
func (g *MacosGatekeeperAssessmentGate) Revoke(signID string) error {
	return errNotImplemented
}

// AssessmentOf returns the stored assessment record of one path.
func (g *MacosGatekeeperAssessmentGate) AssessmentOf(path string) (AssessmentDecision, bool) {
	return AssessmentDecision{}, false
}

// TicketStatus reports the notarization ticket state of one path.
func (g *MacosGatekeeperAssessmentGate) TicketStatus(path string, now int64) (string, error) {
	return "", errNotImplemented
}

// LaunchPath returns the randomized read only path an isolated artifact is
// launched from.
func (g *MacosGatekeeperAssessmentGate) LaunchPath(path string) (string, error) {
	return "", errNotImplemented
}

// Stats reports assessment and release counters.
func (g *MacosGatekeeperAssessmentGate) Stats() AssessmentStats {
	return AssessmentStats{}
}

// Snapshot exports artifacts, quarantine attributes, releases and counters.
func (g *MacosGatekeeperAssessmentGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state from a snapshot.
func (g *MacosGatekeeperAssessmentGate) Restore(data []byte) error {
	return errNotImplemented
}
