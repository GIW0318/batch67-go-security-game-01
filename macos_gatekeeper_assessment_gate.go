package task

import (
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	randv2 "math/rand/v2"
	"strings"
	"sync"
)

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
	Artifacts          int
	Assessments        int
	Allowed            int
	Denied             int
	Releases           int
	Expired            int
	RevokedHits        int
	CacheHits          int
	BudgetRejections   int
	DigestComputations int
}

type assessmentCacheKey struct {
	Digest       string
	SignID       string
	TicketID     string
	TicketDigest string
	TicketExpiry int64
	DownloadedAt int64
}

type releaseRecord struct {
	Token  string
	Path   string
	Spec   ArtifactSpec
	Issued int64
	Used   bool
}

type releaseFingerprint struct {
	Path  string
	Spec  ArtifactSpec
	InUse bool
}

// MacosGatekeeperAssessmentGate owns quarantine attributes, assessment
// records and one shot user releases.
type MacosGatekeeperAssessmentGate struct {
	cfg AssessmentConfig
	mu  sync.Mutex

	artifacts   map[string]ArtifactSpec
	quarantine  map[string]QuarantineAttr
	assessments map[string]AssessmentDecision
	attempts    map[string]int
	cache       map[assessmentCacheKey]AssessmentDecision
	releases    map[string]releaseRecord
	used        map[string]releaseFingerprint
	pending     map[string][]string
	denialToken map[assessmentCacheKey]string
	revoked     map[string]struct{}
	launch      map[string]string
	tokenRNG    *randv2.ChaCha8
	tokenSeq    uint64
	stats       AssessmentStats
}

// NewMacosGatekeeperAssessmentGate builds an empty gate with the given
// bounds.
func NewMacosGatekeeperAssessmentGate(cfg AssessmentConfig) *MacosGatekeeperAssessmentGate {
	g := &MacosGatekeeperAssessmentGate{cfg: cfg}
	g.ensureStateLocked()
	return g
}

func preallocSize(maxArtifacts int) int {
	if maxArtifacts <= 0 {
		return 0
	}
	if maxArtifacts > 4096 {
		return 4096
	}
	return maxArtifacts
}

func (g *MacosGatekeeperAssessmentGate) ensureStateLocked() {
	if g.tokenRNG != nil && g.artifacts != nil {
		return
	}
	size := preallocSize(g.cfg.MaxArtifacts)
	if g.artifacts == nil {
		g.artifacts = make(map[string]ArtifactSpec, size)
	}
	if g.quarantine == nil {
		g.quarantine = make(map[string]QuarantineAttr, size)
	}
	if g.assessments == nil {
		g.assessments = make(map[string]AssessmentDecision, size)
	}
	if g.attempts == nil {
		g.attempts = make(map[string]int, size)
	}
	if g.cache == nil {
		g.cache = make(map[assessmentCacheKey]AssessmentDecision, size)
	}
	if g.releases == nil {
		g.releases = make(map[string]releaseRecord)
	}
	if g.used == nil {
		g.used = make(map[string]releaseFingerprint)
	}
	if g.pending == nil {
		g.pending = make(map[string][]string)
	}
	if g.denialToken == nil {
		g.denialToken = make(map[assessmentCacheKey]string, size)
	}
	if g.revoked == nil {
		g.revoked = make(map[string]struct{})
	}
	if g.launch == nil {
		g.launch = make(map[string]string, size)
	}
	if g.tokenRNG == nil {
		var seed [32]byte
		if _, err := cryptorand.Read(seed[:]); err != nil {
			seed = sha256.Sum256([]byte(fmt.Sprintf("gatekeeper-seed-%d", g.cfg.MaxArtifacts)))
		}
		g.tokenRNG = randv2.NewChaCha8(seed)
	}
}

// Config returns the bounds the gate was built with.
func (g *MacosGatekeeperAssessmentGate) Config() AssessmentConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureStateLocked()
	return g.cfg
}

// RegisterArtifact stores one artifact under its path and stamps it with a
// quarantine attribute when a source application is supplied.
func (g *MacosGatekeeperAssessmentGate) RegisterArtifact(path string, spec ArtifactSpec) error {
	if isBlank(path) || isBlank(spec.Digest) {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureStateLocked()

	old, exists := g.artifacts[path]
	if exists && old == spec {
		return nil
	}
	if exists && old.Digest != spec.Digest {
		// A path may only be replaced after the old artifact has gone through a
		// first launch. This keeps duplicate registrations fail closed while
		// allowing the real replacement scenario.
		if _, assessed := g.assessments[path]; !assessed {
			return ErrPathConflict
		}
	}
	if !exists && (g.cfg.MaxArtifacts <= 0 || len(g.artifacts) >= g.cfg.MaxArtifacts) {
		g.stats.BudgetRejections++
		return ErrArtifactBudget
	}

	g.artifacts[path] = spec
	if isBlank(spec.SourceApp) {
		delete(g.quarantine, path)
	} else {
		g.quarantine[path] = QuarantineAttr{
			SourceApp:    spec.SourceApp,
			DownloadedAt: spec.DownloadedAt,
		}
	}

	// Path-specific state must never survive a replacement. Content-addressed
	// cache entries for an identical artifact remain valid and are intentionally
	// retained.
	delete(g.assessments, path)
	delete(g.attempts, path)
	delete(g.launch, path)
	g.dropPendingForPathLocked(path)
	return nil
}

// RemoveArtifact drops one registered artifact and its assessment record.
func (g *MacosGatekeeperAssessmentGate) RemoveArtifact(path string) error {
	if isBlank(path) {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureStateLocked()

	if _, ok := g.artifacts[path]; !ok {
		return ErrArtifactUnknown
	}
	delete(g.artifacts, path)
	delete(g.quarantine, path)
	delete(g.assessments, path)
	delete(g.attempts, path)
	delete(g.launch, path)
	g.dropPendingForPathLocked(path)
	return nil
}

// QuarantineOf returns the quarantine attribute stored for a path.
func (g *MacosGatekeeperAssessmentGate) QuarantineOf(path string) (QuarantineAttr, bool) {
	if isBlank(path) {
		return QuarantineAttr{}, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureStateLocked()
	if _, ok := g.artifacts[path]; !ok {
		return QuarantineAttr{}, false
	}
	attr, ok := g.quarantine[path]
	return attr, ok
}

// Propagate copies the quarantine attribute from one artifact to another.
func (g *MacosGatekeeperAssessmentGate) Propagate(srcPath, dstPath string) error {
	if isBlank(srcPath) || isBlank(dstPath) {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureStateLocked()

	if _, ok := g.artifacts[srcPath]; !ok {
		return ErrArtifactUnknown
	}
	if _, ok := g.artifacts[dstPath]; !ok {
		return ErrArtifactUnknown
	}
	src, ok := g.quarantine[srcPath]
	if !ok {
		return ErrInvalidRequest
	}
	attr := src
	attr.Propagated = true
	g.quarantine[dstPath] = attr
	// The destination has a new pre-assessment state. Its contents still key a
	// content-addressed cache, which is exactly what makes a migrated copy hit
	// the source's already verified decision.
	delete(g.assessments, dstPath)
	return nil
}

// Assess evaluates one first launch against quarantine, signature,
// notarization ticket and revocation state.
func (g *MacosGatekeeperAssessmentGate) Assess(path string, now int64) (AssessmentDecision, error) {
	if isBlank(path) {
		return AssessmentDecision{}, ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureStateLocked()

	spec, ok := g.artifacts[path]
	if !ok {
		return AssessmentDecision{}, ErrArtifactUnknown
	}
	if g.cfg.MaxAttempts <= 0 || g.attempts[path] >= g.cfg.MaxAttempts {
		g.stats.BudgetRejections++
		return AssessmentDecision{}, ErrAttemptBudget
	}
	g.attempts[path]++
	g.stats.Assessments++

	// Revocation is a live, global fact. It is checked on every launch,
	// including would-be cache hits, and can never be masked by an old allow.
	if _, revoked := g.revoked[spec.SignID]; revoked {
		g.stats.RevokedHits++
		return g.recordDecisionLocked(path, g.deniedLocked(path, spec, ReasonRevoked)), nil
	}

	if token, ok := g.nextPendingReleaseLocked(path, spec); ok {
		record := g.releases[token]
		record.Used = true
		g.releases[token] = record
		g.used[token] = releaseFingerprint{Path: path, Spec: spec, InUse: true}
		decision := AssessmentDecision{
			Path:     path,
			Digest:   spec.Digest,
			SignID:   spec.SignID,
			TicketID: spec.TicketID,
			Allowed:  true,
			Reason:   ReasonUserReleased,
		}
		return g.recordDecisionLocked(path, decision), nil
	}

	if _, ok := g.quarantine[path]; !ok {
		return g.recordDecisionLocked(path, g.deniedLocked(path, spec, ReasonNoQuarantine)), nil
	}

	key := cacheKeyFor(spec)
	status, _ := g.ticketStatusLocked(spec, now)
	if status == TicketExpired {
		g.stats.Expired++
		return g.recordDecisionLocked(path, g.deniedLocked(path, spec, ReasonTicketExpired)), nil
	}
	if cached, ok := g.cache[key]; ok {
		cached.Path = path
		cached.Cached = true
		if !cached.Allowed {
			cached.ReleaseToken = g.releaseTokenForLocked(path, spec)
		}
		g.stats.CacheHits++
		return g.recordDecisionLocked(path, cached), nil
	}

	// A miss does the content-key digest work once. Denials that do not depend
	// on the clock are cached too, so repeated sampling of the same first launch
	// performs zero additional digest calculations.
	g.stats.DigestComputations++
	g.digestSummaryLocked(spec)

	decision := AssessmentDecision{
		Path:     path,
		Digest:   spec.Digest,
		SignID:   spec.SignID,
		TicketID: spec.TicketID,
	}
	switch {
	case isBlank(spec.SignID):
		decision.Reason = ReasonSignatureMissing
	case status == TicketMissing:
		decision.Reason = ReasonTicketMissing
	case status == TicketMismatch:
		decision.Reason = ReasonTicketMismatch
	default:
		decision.Allowed = true
		decision.Reason = ReasonAllowed
	}
	if !decision.Allowed {
		decision.ReleaseToken = g.newReleaseTokenLocked()
		g.releases[decision.ReleaseToken] = releaseRecord{
			Token: decision.ReleaseToken,
			Path:  path,
			Spec:  spec,
		}
	}

	g.cache[key] = decision
	return g.recordDecisionLocked(path, decision), nil
}

// Release records a one shot user confirmation bound to the assessed digest.
func (g *MacosGatekeeperAssessmentGate) Release(path, token string, now int64) error {
	if isBlank(path) || isBlank(token) {
		return ErrInvalidRequest
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureStateLocked()

	spec, ok := g.artifacts[path]
	if !ok {
		return ErrArtifactUnknown
	}
	record, ok := g.releases[token]
	if !ok {
		if fingerprint, used := g.used[token]; used && sameReleaseIdentity(fingerprint.Spec, spec) {
			return ErrReleaseUsed
		}
		return ErrBadReleaseToken
	}
	if !sameReleaseIdentity(record.Spec, spec) {
		return ErrBadReleaseToken
	}
	if record.Used {
		return ErrReleaseUsed
	}
	if g.cfg.MaxReleases <= 0 || g.stats.Releases >= g.cfg.MaxReleases {
		g.stats.BudgetRejections++
		return ErrReleaseBudget
	}

	record.Used = true
	record.Issued = now
	g.releases[token] = record
	g.used[token] = releaseFingerprint{Path: path, Spec: spec, InUse: true}
	g.pending[path] = append(g.pending[path], token)
	g.stats.Releases++
	return nil
}

// Revoke marks a signing identity as revoked.
func (g *MacosGatekeeperAssessmentGate) Revoke(signID string) error {
	if isBlank(signID) {
		return ErrInvalidRequest
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureStateLocked()
	g.revoked[signID] = struct{}{}
	return nil
}

// AssessmentOf returns the stored assessment record of one path.
func (g *MacosGatekeeperAssessmentGate) AssessmentOf(path string) (AssessmentDecision, bool) {
	if isBlank(path) {
		return AssessmentDecision{}, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	decision, ok := g.assessments[path]
	return decision, ok
}

// TicketStatus reports the notarization ticket state of one path.
func (g *MacosGatekeeperAssessmentGate) TicketStatus(path string, now int64) (string, error) {
	if isBlank(path) {
		return "", ErrInvalidRequest
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	spec, ok := g.artifacts[path]
	if !ok {
		return "", ErrArtifactUnknown
	}
	status, _ := g.ticketStatusLocked(spec, now)
	return status, nil
}

// LaunchPath returns the randomized read only path an isolated artifact is
// launched from.
func (g *MacosGatekeeperAssessmentGate) LaunchPath(path string) (string, error) {
	if isBlank(path) {
		return "", ErrInvalidRequest
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ensureStateLocked()
	_, ok := g.artifacts[path]
	if !ok {
		return "", ErrArtifactUnknown
	}
	if launch, ok := g.launch[path]; ok && launch != "" {
		return launch, nil
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%s:%s",
		g.tokenRNG.Uint64(), g.tokenRNG.Uint64(), path, g.artifacts[path].Digest)))
	launch := "/private/var/folders/gatekeeper/" + hex.EncodeToString(sum[:16]) + ".app"
	g.launch[path] = launch
	return launch, nil
}

// Stats reports assessment and release counters.
func (g *MacosGatekeeperAssessmentGate) Stats() AssessmentStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	stats := g.stats
	stats.Artifacts = len(g.artifacts)
	return stats
}

type snapshotCacheEntry struct {
	Key      assessmentCacheKey
	Decision AssessmentDecision
}

type snapshotTokenEntry struct {
	Key   assessmentCacheKey
	Token string
}

type assessmentSnapshot struct {
	Version     int                           `json:"version"`
	Config      AssessmentConfig              `json:"config"`
	Artifacts   map[string]ArtifactSpec       `json:"artifacts"`
	Quarantine  map[string]QuarantineAttr     `json:"quarantine"`
	Assessments map[string]AssessmentDecision `json:"assessments"`
	Attempts    map[string]int                `json:"attempts"`
	Cache       []snapshotCacheEntry          `json:"cache"`
	Releases    map[string]releaseRecord      `json:"releases"`
	Used        map[string]releaseFingerprint `json:"used"`
	Pending     map[string][]string           `json:"pending"`
	DenialToken []snapshotTokenEntry          `json:"denial_token"`
	Revoked     []string                      `json:"revoked"`
	Launch      map[string]string             `json:"launch"`
	TokenSeq    uint64                        `json:"token_seq"`
	Stats       AssessmentStats               `json:"stats"`
}

const snapshotVersion = 1

// Snapshot exports artifacts, quarantine attributes, releases and counters.
func (g *MacosGatekeeperAssessmentGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	state := assessmentSnapshot{
		Version:     snapshotVersion,
		Config:      g.cfg,
		Artifacts:   cloneArtifacts(g.artifacts),
		Quarantine:  cloneQuarantine(g.quarantine),
		Assessments: cloneAssessments(g.assessments),
		Attempts:    cloneInts(g.attempts),
		Cache:       make([]snapshotCacheEntry, 0, len(g.cache)),
		Releases:    cloneReleases(g.releases),
		Used:        cloneUsed(g.used),
		Pending:     clonePending(g.pending),
		DenialToken: make([]snapshotTokenEntry, 0, len(g.denialToken)),
		Revoked:     make([]string, 0, len(g.revoked)),
		Launch:      cloneStrings(g.launch),
		TokenSeq:    g.tokenSeq,
		Stats:       g.stats,
	}
	for key, decision := range g.cache {
		state.Cache = append(state.Cache, snapshotCacheEntry{Key: key, Decision: decision})
	}
	for key, token := range g.denialToken {
		state.DenialToken = append(state.DenialToken, snapshotTokenEntry{Key: key, Token: token})
	}
	for signID := range g.revoked {
		state.Revoked = append(state.Revoked, signID)
	}
	state.Stats.Artifacts = len(g.artifacts)
	return json.Marshal(state)
}

// Restore replaces the whole gate state from a snapshot.
func (g *MacosGatekeeperAssessmentGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var state assessmentSnapshot
	if err := json.Unmarshal(data, &state); err != nil || state.Version != snapshotVersion {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(state); err != nil {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg = state.Config
	g.artifacts = cloneArtifacts(state.Artifacts)
	g.quarantine = cloneQuarantine(state.Quarantine)
	g.assessments = cloneAssessments(state.Assessments)
	g.attempts = cloneInts(state.Attempts)
	g.cache = make(map[assessmentCacheKey]AssessmentDecision, len(state.Cache))
	for _, entry := range state.Cache {
		g.cache[entry.Key] = entry.Decision
	}
	g.releases = cloneReleases(state.Releases)
	g.used = cloneUsed(state.Used)
	g.pending = clonePending(state.Pending)
	g.denialToken = make(map[assessmentCacheKey]string, len(state.DenialToken))
	for _, entry := range state.DenialToken {
		g.denialToken[entry.Key] = entry.Token
	}
	g.revoked = make(map[string]struct{}, len(state.Revoked))
	for _, signID := range state.Revoked {
		g.revoked[signID] = struct{}{}
	}
	g.launch = cloneStrings(state.Launch)
	g.tokenSeq = state.TokenSeq
	g.stats = state.Stats
	g.ensureStateLocked()
	return nil
}

func validateSnapshot(state assessmentSnapshot) error {
	if state.Artifacts == nil || state.Quarantine == nil || state.Assessments == nil ||
		state.Attempts == nil || state.Cache == nil || state.Releases == nil ||
		state.Used == nil || state.Pending == nil || state.DenialToken == nil ||
		state.Revoked == nil || state.Launch == nil {
		return ErrBadSnapshot
	}
	counters := []int{
		state.Stats.Artifacts, state.Stats.Assessments, state.Stats.Allowed,
		state.Stats.Denied, state.Stats.Releases, state.Stats.Expired,
		state.Stats.RevokedHits, state.Stats.CacheHits, state.Stats.BudgetRejections,
		state.Stats.DigestComputations,
	}
	for _, counter := range counters {
		if counter < 0 {
			return ErrBadSnapshot
		}
	}
	if state.Stats.Allowed+state.Stats.Denied != state.Stats.Assessments ||
		state.Stats.CacheHits > state.Stats.Assessments ||
		state.Stats.Expired > state.Stats.Assessments ||
		state.Stats.RevokedHits > state.Stats.Assessments ||
		state.Stats.Releases > state.Stats.Assessments ||
		state.Stats.DigestComputations > state.Stats.Assessments {
		return ErrBadSnapshot
	}
	if len(state.Artifacts) > 0 && state.Config.MaxArtifacts <= 0 {
		return ErrBadSnapshot
	}
	if state.Config.MaxArtifacts > 0 && len(state.Artifacts) > state.Config.MaxArtifacts {
		return ErrBadSnapshot
	}
	if state.Stats.Artifacts != 0 && state.Stats.Artifacts != len(state.Artifacts) {
		return ErrBadSnapshot
	}
	if state.Config.MaxReleases > 0 && state.Stats.Releases > state.Config.MaxReleases {
		return ErrBadSnapshot
	}
	for path, spec := range state.Artifacts {
		if isBlank(path) || isBlank(spec.Digest) {
			return ErrBadSnapshot
		}
		if attr, ok := state.Quarantine[path]; ok {
			if isBlank(spec.SourceApp) || isBlank(attr.SourceApp) {
				return ErrBadSnapshot
			}
		}
		if decision, ok := state.Assessments[path]; ok {
			if decision.Path != path || decision.Digest != spec.Digest || !validReason(decision.Reason) {
				return ErrBadSnapshot
			}
		}
	}
	for path := range state.Quarantine {
		if _, ok := state.Artifacts[path]; !ok {
			return ErrBadSnapshot
		}
	}
	for path, decision := range state.Assessments {
		spec, ok := state.Artifacts[path]
		if !ok || decision.Digest != spec.Digest || !validReason(decision.Reason) {
			return ErrBadSnapshot
		}
	}
	for path, count := range state.Attempts {
		if _, ok := state.Artifacts[path]; !ok || count < 0 {
			return ErrBadSnapshot
		}
	}
	for token, record := range state.Releases {
		if isBlank(token) || record.Token != token || isBlank(record.Path) {
			return ErrBadSnapshot
		}
		spec, ok := state.Artifacts[record.Path]
		if !ok || !sameArtifactIdentity(record.Spec, spec) {
			return ErrBadSnapshot
		}
	}
	for token, fingerprint := range state.Used {
		if isBlank(token) || isBlank(fingerprint.Path) {
			return ErrBadSnapshot
		}
	}
	for path, tokens := range state.Pending {
		spec, ok := state.Artifacts[path]
		if !ok {
			return ErrBadSnapshot
		}
		for _, token := range tokens {
			record, ok := state.Releases[token]
			if !ok || !sameReleaseIdentity(record.Spec, spec) {
				return ErrBadSnapshot
			}
		}
	}
	for _, entry := range state.DenialToken {
		record, ok := state.Releases[entry.Token]
		if entry.Key.Digest == "" || !ok || !specMatchesCacheKey(record.Spec, entry.Key) {
			return ErrBadSnapshot
		}
	}
	for _, signID := range state.Revoked {
		if isBlank(signID) {
			return ErrBadSnapshot
		}
	}
	for path, launch := range state.Launch {
		if isBlank(launch) {
			return ErrBadSnapshot
		}
		if _, ok := state.Artifacts[path]; !ok {
			return ErrBadSnapshot
		}
	}
	for _, entry := range state.Cache {
		if isBlank(entry.Key.Digest) || entry.Decision.Digest != entry.Key.Digest ||
			entry.Decision.SignID != entry.Key.SignID || entry.Decision.TicketID != entry.Key.TicketID {
			return ErrBadSnapshot
		}
		if !validReason(entry.Decision.Reason) {
			return ErrBadSnapshot
		}
	}
	return nil
}

func (g *MacosGatekeeperAssessmentGate) recordDecisionLocked(path string, decision AssessmentDecision) AssessmentDecision {
	g.assessments[path] = decision
	if decision.Allowed {
		g.stats.Allowed++
	} else {
		g.stats.Denied++
	}
	return decision
}

func deniedDecision(path string, spec ArtifactSpec, reason, token string) AssessmentDecision {
	return AssessmentDecision{
		Path:         path,
		Digest:       spec.Digest,
		SignID:       spec.SignID,
		TicketID:     spec.TicketID,
		Reason:       reason,
		ReleaseToken: token,
	}
}

func (g *MacosGatekeeperAssessmentGate) deniedLocked(path string, spec ArtifactSpec, reason string) AssessmentDecision {
	return deniedDecision(path, spec, reason, g.releaseTokenForLocked(path, spec))
}

func (g *MacosGatekeeperAssessmentGate) releaseTokenForLocked(path string, spec ArtifactSpec) string {
	key := cacheKeyFor(spec)
	if token, ok := g.denialToken[key]; ok {
		record, exists := g.releases[token]
		if exists && !record.Used {
			return token
		}
		delete(g.denialToken, key)
	}
	token := g.newReleaseTokenLocked()
	g.releases[token] = releaseRecord{Token: token, Path: path, Spec: spec}
	g.denialToken[key] = token
	return token
}

func cacheKeyFor(spec ArtifactSpec) assessmentCacheKey {
	return assessmentCacheKey{
		Digest:       spec.Digest,
		SignID:       spec.SignID,
		TicketID:     spec.TicketID,
		TicketDigest: spec.TicketDigest,
		TicketExpiry: spec.TicketExpiry,
		DownloadedAt: spec.DownloadedAt,
	}
}

func (g *MacosGatekeeperAssessmentGate) digestSummaryLocked(spec ArtifactSpec) [32]byte {
	// Artifact contents are represented by their digest in this model. The
	// summary still binds the digest to all notarization material so a changed
	// ticket cannot alias an old decision.
	return sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d\x00%d",
		spec.Digest, spec.SignID, spec.TicketID, spec.TicketDigest,
		spec.TicketExpiry, spec.DownloadedAt)))
}

func (g *MacosGatekeeperAssessmentGate) ticketStatusLocked(spec ArtifactSpec, now int64) (string, int64) {
	if isBlank(spec.TicketID) {
		return TicketMissing, 0
	}
	if isBlank(spec.TicketDigest) || spec.TicketDigest != spec.Digest {
		return TicketMismatch, 0
	}

	expiry := effectiveTicketExpiry(spec, g.cfg.TicketTTL)
	if now > expiry {
		return TicketExpired, expiry
	}
	return TicketValid, expiry
}

func effectiveTicketExpiry(spec ArtifactSpec, ttl int64) int64 {
	limit := saturatingAdd(spec.DownloadedAt, ttl)
	if spec.TicketExpiry > limit {
		return limit
	}
	return spec.TicketExpiry
}

func saturatingAdd(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	if b < 0 && a < math.MinInt64-b {
		return math.MinInt64
	}
	return a + b
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func validReason(reason string) bool {
	switch reason {
	case ReasonAllowed, ReasonNoQuarantine, ReasonSignatureMissing, ReasonTicketMissing,
		ReasonTicketMismatch, ReasonTicketExpired, ReasonRevoked, ReasonUserReleased:
		return true
	default:
		return false
	}
}

func sameArtifactIdentity(a, b ArtifactSpec) bool {
	return a == b
}

func sameReleaseIdentity(a, b ArtifactSpec) bool {
	return a.Digest == b.Digest &&
		a.SignID == b.SignID &&
		a.TicketID == b.TicketID &&
		a.TicketDigest == b.TicketDigest &&
		a.TicketExpiry == b.TicketExpiry &&
		a.DownloadedAt == b.DownloadedAt
}

func (g *MacosGatekeeperAssessmentGate) nextPendingReleaseLocked(path string, spec ArtifactSpec) (string, bool) {
	tokens := g.pending[path]
	for len(tokens) > 0 {
		token := tokens[0]
		tokens = tokens[1:]
		record, ok := g.releases[token]
		if !ok || !sameReleaseIdentity(record.Spec, spec) {
			continue
		}
		if len(tokens) == 0 {
			delete(g.pending, path)
		} else {
			g.pending[path] = tokens
		}
		return token, true
	}
	delete(g.pending, path)
	return "", false
}

func (g *MacosGatekeeperAssessmentGate) newReleaseTokenLocked() string {
	var raw [16]byte
	for {
		g.tokenSeq++
		binary.LittleEndian.PutUint64(raw[0:8], g.tokenRNG.Uint64())
		binary.LittleEndian.PutUint64(raw[8:16], g.tokenRNG.Uint64())
		token := "release-" + hex.EncodeToString(raw[:])
		if _, exists := g.releases[token]; exists {
			continue
		}
		if _, exists := g.used[token]; exists {
			continue
		}
		return token
	}
}

func (g *MacosGatekeeperAssessmentGate) dropPendingForPathLocked(path string) {
	removed := make(map[string]struct{})
	for _, token := range g.pending[path] {
		removed[token] = struct{}{}
		delete(g.releases, token)
	}
	for key, token := range g.denialToken {
		if record, ok := g.releases[token]; ok && record.Path == path {
			delete(g.denialToken, key)
		}
	}
	for token, record := range g.releases {
		if record.Path == path {
			removed[token] = struct{}{}
			delete(g.releases, token)
		}
	}
	delete(g.pending, path)
	for pendingPath, tokens := range g.pending {
		kept := tokens[:0]
		for _, token := range tokens {
			if _, gone := removed[token]; !gone {
				kept = append(kept, token)
			}
		}
		if len(kept) == 0 {
			delete(g.pending, pendingPath)
		} else {
			g.pending[pendingPath] = kept
		}
	}
}

func cloneArtifacts(in map[string]ArtifactSpec) map[string]ArtifactSpec {
	out := make(map[string]ArtifactSpec, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func cloneQuarantine(in map[string]QuarantineAttr) map[string]QuarantineAttr {
	out := make(map[string]QuarantineAttr, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func cloneAssessments(in map[string]AssessmentDecision) map[string]AssessmentDecision {
	out := make(map[string]AssessmentDecision, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func cloneInts(in map[string]int) map[string]int {
	out := make(map[string]int, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func cloneReleases(in map[string]releaseRecord) map[string]releaseRecord {
	out := make(map[string]releaseRecord, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func cloneUsed(in map[string]releaseFingerprint) map[string]releaseFingerprint {
	out := make(map[string]releaseFingerprint, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func clonePending(in map[string][]string) map[string][]string {
	out := make(map[string][]string, len(in))
	for key, value := range in {
		out[key] = append([]string(nil), value...)
	}
	return out
}

func artifactSpecForCacheKey(key assessmentCacheKey) ArtifactSpec {
	return ArtifactSpec{
		Digest:       key.Digest,
		SignID:       key.SignID,
		TicketID:     key.TicketID,
		TicketDigest: key.TicketDigest,
		TicketExpiry: key.TicketExpiry,
		DownloadedAt: key.DownloadedAt,
	}
}

func specMatchesCacheKey(spec ArtifactSpec, key assessmentCacheKey) bool {
	return spec.Digest == key.Digest &&
		spec.SignID == key.SignID &&
		spec.TicketID == key.TicketID &&
		spec.TicketDigest == key.TicketDigest &&
		spec.TicketExpiry == key.TicketExpiry &&
		spec.DownloadedAt == key.DownloadedAt
}

func cloneStrings(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}
