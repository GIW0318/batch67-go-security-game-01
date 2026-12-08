package task

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxStatusBitLimit = 4096
	maxSnapshotSize   = 64 << 20
	snapshotMagic     = "APA1"
	statusWordBits    = 64
	pruneIntervalCap  = 30 * time.Second
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while issuing and verifying age predicate credentials.
var (
	ErrInvalidRequest       = errors.New("invalid request")
	ErrIssuerExists         = errors.New("issuer already registered")
	ErrIssuerNotFound       = errors.New("issuer not registered")
	ErrTrustChainStale      = errors.New("issuer generation did not advance")
	ErrVerificationBudget   = errors.New("daily verification budget exhausted")
	ErrPurposeBudget        = errors.New("purpose budget exhausted")
	ErrPurposeMismatch      = errors.New("credential purpose does not match the request")
	ErrThresholdUnsatisfied = errors.New("credential threshold below the required threshold")
	ErrCredentialExpired    = errors.New("credential validity window ended")
	ErrCredentialNotValid   = errors.New("credential validity window has not started")
	ErrSignatureInvalid     = errors.New("issuer signature invalid")
	ErrHolderProofInvalid   = errors.New("holder challenge proof invalid")
	ErrChallengeReused      = errors.New("challenge already consumed")
	ErrChallengeExpired     = errors.New("challenge lifetime exhausted")
	ErrStatusRevoked        = errors.New("credential status revoked")
	ErrStatusIndex          = errors.New("status index outside the revocation bit string")
	ErrSessionNotFound      = errors.New("verification session not found")
	ErrBadSnapshot          = errors.New("malformed attestation snapshot")
)

// AgeConfig carries the purpose, revocation and verification budgets.
type AgeConfig struct {
	MaxPurposes           int
	MaxStatusBits         int
	ChallengeTTL          time.Duration
	MaxDailyVerifications int
}

// CredentialRequest describes one age predicate credential to issue. It never
// carries a birth date.
type CredentialRequest struct {
	Issuer      string
	Threshold   int
	Purpose     string
	NotBefore   time.Time
	NotAfter    time.Time
	HolderKey   []byte
	StatusIndex int
}

// AgeCredential is one issued predicate credential.
type AgeCredential struct {
	CredentialID string
	Issuer       string
	Threshold    int
	Purpose      string
	NotBefore    time.Time
	NotAfter     time.Time
	HolderKey    []byte
	StatusIndex  int
	Signature    []byte
}

// VerifySession is one verifier challenge.
type VerifySession struct {
	SessionID         string
	VerifierID        string
	RequiredThreshold int
	RequiredPurpose   string
	Challenge         []byte
	ExpiresAt         time.Time
	Consumed          bool
}

// VerifyResult is the conclusion recorded for one presentation.
type VerifyResult struct {
	Passed    bool
	Threshold int
	Issuer    string
	Pseudonym string
	Reason    string
}

// AgeStats reports credential and verification counters.
type AgeStats struct {
	Credentials   int
	Verifications int
	Passed        int
	Rejected      int
	Replays       int
}

// PresentationCosts reports the work performed by presentations since the
// registry was created. It is intended for runtime acceptance sampling.
type PresentationCosts struct {
	Presentations          uint64
	SignatureVerifications uint64
	ChallengeConsumptions  uint64
	StatusWordsQueried     uint64
	StatusBitsQueried      uint64
}

type issuerRecord struct {
	publicKey  []byte
	generation uint64
}

type challengeRecord struct {
	verifierID        string
	requiredThreshold int
	requiredPurpose   string
	challenge         []byte
	expiresAt         time.Time
	consumed          bool
}

type dailyKey struct {
	verifierID string
	day        string
}

// AgePredicateAttestation owns issuer trust chains, issued credentials,
// revocation status bits, consumed challenges and verification counters.
type AgePredicateAttestation struct {
	cfg AgeConfig
	now time.Time
	mu  sync.Mutex

	issuers          map[string]issuerRecord
	purposes         map[string]struct{}
	statuses         []uint64
	daily            map[dailyKey]int
	budgetDay        string
	sessions         map[string]*challengeRecord
	nextSessionPrune time.Time
	stats            AgeStats
	pseudonymSecret  []byte
	costs            PresentationCosts
	randomByte       func([]byte) (int, error)
}

// NewAgePredicateAttestation builds an empty attestation registry.
func NewAgePredicateAttestation(cfg AgeConfig) *AgePredicateAttestation {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		sum := sha256.Sum256([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
		copy(secret, sum[:])
	}
	now := time.Now()
	return &AgePredicateAttestation{
		cfg:              cfg,
		now:              now,
		issuers:          make(map[string]issuerRecord),
		purposes:         make(map[string]struct{}),
		daily:            make(map[dailyKey]int),
		budgetDay:        dayKey(now),
		sessions:         make(map[string]*challengeRecord),
		nextSessionPrune: now.Add(sessionPruneInterval(cfg)),
		pseudonymSecret:  secret,
		randomByte:       rand.Read,
	}
}

// Config returns the limits the registry was built with.
func (a *AgePredicateAttestation) Config() AgeConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg
}

// SetNow moves the module clock used for validity windows and challenges.
func (a *AgePredicateAttestation) SetNow(now time.Time) {
	a.mu.Lock()
	a.now = now
	a.mu.Unlock()
}

func blank(s string) bool {
	return strings.TrimSpace(s) == ""
}

func validCredentialFields(req CredentialRequest) bool {
	if blank(req.Issuer) || req.Threshold <= 0 || blank(req.Purpose) || len(req.HolderKey) == 0 {
		return false
	}
	if req.NotBefore.IsZero() || req.NotAfter.IsZero() || !req.NotBefore.Before(req.NotAfter) {
		return false
	}
	return true
}

func (a *AgePredicateAttestation) effectiveStatusBits() int {
	bits := a.cfg.MaxStatusBits
	if bits <= 0 {
		return 0
	}
	if bits > maxStatusBitLimit {
		return maxStatusBitLimit
	}
	return bits
}

func statusWordCount(bits int) int {
	if bits <= 0 {
		return 0
	}
	return (bits + statusWordBits - 1) / statusWordBits
}

func validStatusIndex(index, bits int) bool {
	return index >= 0 && index < bits
}

func (a *AgePredicateAttestation) statusIsRevoked(index int) bool {
	bits := a.effectiveStatusBits()
	if !validStatusIndex(index, bits) {
		return false
	}
	a.costs.StatusWordsQueried++
	a.costs.StatusBitsQueried += statusWordBits
	word := index / statusWordBits
	bit := uint(index % statusWordBits)
	if word >= len(a.statuses) {
		return false
	}
	return a.statuses[word]&(uint64(1)<<bit) != 0
}

func (a *AgePredicateAttestation) ensureStatusStorage() {
	needed := statusWordCount(a.effectiveStatusBits())
	if len(a.statuses) >= needed {
		return
	}
	next := make([]uint64, needed)
	copy(next, a.statuses)
	a.statuses = next
}

// RegisterIssuer binds one issuer identifier to a key and advances its trust
// chain generation.
func (a *AgePredicateAttestation) RegisterIssuer(issuerID string, publicKey []byte, generation uint64) error {
	if blank(issuerID) || len(publicKey) == 0 || generation == 0 {
		return ErrInvalidRequest
	}
	keyCopy := append([]byte(nil), publicKey...)

	a.mu.Lock()
	defer a.mu.Unlock()
	if current, ok := a.issuers[issuerID]; ok {
		if generation <= current.generation {
			return ErrTrustChainStale
		}
	}
	a.issuers[issuerID] = issuerRecord{publicKey: keyCopy, generation: generation}
	return nil
}

// IssueCredential issues one age predicate credential through a registered
// issuer.
func (a *AgePredicateAttestation) IssueCredential(req CredentialRequest) (AgeCredential, error) {
	if !validCredentialFields(req) {
		return AgeCredential{}, ErrInvalidRequest
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	issuer, ok := a.issuers[req.Issuer]
	if !ok {
		return AgeCredential{}, ErrIssuerNotFound
	}
	if !validStatusIndex(req.StatusIndex, a.effectiveStatusBits()) {
		return AgeCredential{}, ErrStatusIndex
	}
	if _, seen := a.purposes[req.Purpose]; !seen {
		if a.cfg.MaxPurposes <= 0 || len(a.purposes) >= a.cfg.MaxPurposes {
			return AgeCredential{}, ErrPurposeBudget
		}
	}

	idBytes := make([]byte, 16)
	if _, err := a.randomByte(idBytes); err != nil {
		return AgeCredential{}, ErrInvalidRequest
	}
	cred := AgeCredential{
		CredentialID: hex.EncodeToString(idBytes),
		Issuer:       req.Issuer,
		Threshold:    req.Threshold,
		Purpose:      req.Purpose,
		NotBefore:    req.NotBefore,
		NotAfter:     req.NotAfter,
		HolderKey:    append([]byte(nil), req.HolderKey...),
		StatusIndex:  req.StatusIndex,
	}
	cred.Signature = signCredential(issuer.publicKey, cred)
	a.purposes[req.Purpose] = struct{}{}
	a.stats.Credentials++
	return cred, nil
}

func writeBytes(w io.Writer, b []byte) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(b)))
	_, _ = w.Write(size[:])
	_, _ = w.Write(b)
}

func writeString(w io.Writer, s string) {
	writeBytes(w, []byte(s))
}

func writeInt(w io.Writer, v int) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(int64(v)))
	_, _ = w.Write(buf[:])
}

func writeTime(w io.Writer, t time.Time) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(t.UTC().UnixNano()))
	_, _ = w.Write(buf[:])
}

func credentialBytes(cred AgeCredential) []byte {
	var buf bytes.Buffer
	_, _ = buf.WriteString("age-credential/v1\x00")
	writeString(&buf, cred.CredentialID)
	writeString(&buf, cred.Issuer)
	writeInt(&buf, cred.Threshold)
	writeString(&buf, cred.Purpose)
	writeTime(&buf, cred.NotBefore)
	writeTime(&buf, cred.NotAfter)
	writeBytes(&buf, cred.HolderKey)
	writeInt(&buf, cred.StatusIndex)
	return buf.Bytes()
}

func signCredential(publicKey []byte, cred AgeCredential) []byte {
	mac := hmac.New(sha256.New, publicKey)
	_, _ = mac.Write(credentialBytes(cred))
	return mac.Sum(nil)
}

func (a *AgePredicateAttestation) signatureValid(publicKey []byte, cred AgeCredential) bool {
	a.costs.SignatureVerifications++
	expected := signCredential(publicKey, cred)
	return hmac.Equal(expected, cred.Signature)
}

func (a *AgePredicateAttestation) newRandomValue(size int) ([]byte, error) {
	buf := make([]byte, size)
	if _, err := a.randomByte(buf); err != nil {
		return nil, ErrInvalidRequest
	}
	return buf, nil
}

func dayKey(now time.Time) string {
	return now.UTC().Format("2006-01-02")
}

func sessionPruneInterval(cfg AgeConfig) time.Duration {
	interval := cfg.ChallengeTTL
	if interval <= 0 || interval > pruneIntervalCap {
		interval = pruneIntervalCap
	}
	return interval
}

// maybePruneSessionsLocked keeps challenge cleanup amortized. A full map scan
// on every BeginVerification is quadratic under the 100k-presentation load.
func (a *AgePredicateAttestation) maybePruneSessionsLocked() {
	if !a.nextSessionPrune.IsZero() && a.now.Before(a.nextSessionPrune) {
		return
	}
	ttl := a.cfg.ChallengeTTL
	cutoff := a.now.Add(-ttl)
	for id, session := range a.sessions {
		if !session.expiresAt.After(cutoff) {
			delete(a.sessions, id)
		}
	}
	a.nextSessionPrune = a.now.Add(sessionPruneInterval(a.cfg))
}

// BeginVerification opens a fresh verifier challenge for one threshold and
// purpose.
func (a *AgePredicateAttestation) BeginVerification(verifierID string, requiredThreshold int, requiredPurpose string) (VerifySession, error) {
	if blank(verifierID) || requiredThreshold <= 0 || blank(requiredPurpose) {
		return VerifySession{}, ErrInvalidRequest
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	a.maybePruneSessionsLocked()
	day := dayKey(a.now)
	if a.budgetDay != day {
		a.daily = make(map[dailyKey]int)
		a.budgetDay = day
	}
	key := dailyKey{verifierID: verifierID, day: day}
	if a.cfg.MaxDailyVerifications <= 0 || a.daily[key] >= a.cfg.MaxDailyVerifications {
		return VerifySession{}, ErrVerificationBudget
	}

	var session VerifySession
	for {
		idBytes, err := a.newRandomValue(16)
		if err != nil {
			return VerifySession{}, err
		}
		challenge, err := a.newRandomValue(32)
		if err != nil {
			return VerifySession{}, err
		}
		sessionID := hex.EncodeToString(idBytes)
		if _, exists := a.sessions[sessionID]; exists {
			continue
		}
		expiresAt := a.now.Add(a.cfg.ChallengeTTL)
		session = VerifySession{
			SessionID:         sessionID,
			VerifierID:        verifierID,
			RequiredThreshold: requiredThreshold,
			RequiredPurpose:   requiredPurpose,
			Challenge:         append([]byte(nil), challenge...),
			ExpiresAt:         expiresAt,
		}
		a.sessions[sessionID] = &challengeRecord{
			verifierID:        verifierID,
			requiredThreshold: requiredThreshold,
			requiredPurpose:   requiredPurpose,
			challenge:         challenge,
			expiresAt:         expiresAt,
		}
		break
	}
	a.daily[key]++
	return session, nil
}

// ProveHolder produces the holder proof over one challenge with the holder key
// of a credential.
func (a *AgePredicateAttestation) ProveHolder(cred AgeCredential, challenge []byte) ([]byte, error) {
	if len(cred.HolderKey) == 0 || len(challenge) == 0 || blank(cred.CredentialID) || blank(cred.Issuer) {
		return nil, ErrInvalidRequest
	}
	mac := hmac.New(sha256.New, cred.HolderKey)
	_, _ = mac.Write([]byte("age-holder-proof/v1\x00"))
	_, _ = mac.Write(credentialBytes(cred))
	writeBytes(mac, challenge)
	return mac.Sum(nil), nil
}

func (a *AgePredicateAttestation) holderProofValid(cred AgeCredential, challenge, proof []byte) bool {
	expected, err := a.ProveHolder(cred, challenge)
	if err != nil {
		return false
	}
	return hmac.Equal(expected, proof)
}

func rejected(result VerifyResult, err error) VerifyResult {
	result.Passed = false
	result.Reason = err.Error()
	return result
}

func (a *AgePredicateAttestation) pseudonymFor(cred AgeCredential, verifierID string) (string, error) {
	if len(cred.HolderKey) == 0 || blank(verifierID) {
		return "", ErrInvalidRequest
	}
	mac := hmac.New(sha256.New, a.pseudonymSecret)
	_, _ = mac.Write([]byte("age-pseudonym/v2\x00"))
	writeString(mac, verifierID)
	writeBytes(mac, cred.HolderKey)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// Present verifies a credential and holder proof against one session and
// consumes the challenge.
func (a *AgePredicateAttestation) Present(sessionID string, cred AgeCredential, holderProof []byte) (VerifyResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.costs.Presentations++
	a.stats.Verifications++
	if blank(sessionID) {
		a.stats.Rejected++
		return rejected(VerifyResult{}, ErrSessionNotFound), ErrSessionNotFound
	}
	session, ok := a.sessions[sessionID]
	if !ok {
		a.stats.Rejected++
		return rejected(VerifyResult{}, ErrSessionNotFound), ErrSessionNotFound
	}
	result := VerifyResult{Threshold: session.requiredThreshold}
	if session.consumed {
		a.stats.Rejected++
		a.stats.Replays++
		return rejected(result, ErrChallengeReused), ErrChallengeReused
	}
	if !a.now.Before(session.expiresAt) {
		a.stats.Rejected++
		return rejected(result, ErrChallengeExpired), ErrChallengeExpired
	}

	issuer, ok := a.issuers[cred.Issuer]
	if !ok {
		a.stats.Rejected++
		return rejected(result, ErrIssuerNotFound), ErrIssuerNotFound
	}
	if !a.signatureValid(issuer.publicKey, cred) {
		a.stats.Rejected++
		return rejected(result, ErrSignatureInvalid), ErrSignatureInvalid
	}
	if !a.holderProofValid(cred, session.challenge, holderProof) {
		a.stats.Rejected++
		return rejected(result, ErrHolderProofInvalid), ErrHolderProofInvalid
	}
	if cred.Threshold < session.requiredThreshold {
		a.stats.Rejected++
		return rejected(result, ErrThresholdUnsatisfied), ErrThresholdUnsatisfied
	}
	if cred.Purpose != session.requiredPurpose {
		a.stats.Rejected++
		return rejected(result, ErrPurposeMismatch), ErrPurposeMismatch
	}
	if !a.now.Before(cred.NotAfter) {
		a.stats.Rejected++
		return rejected(result, ErrCredentialExpired), ErrCredentialExpired
	}
	if a.now.Before(cred.NotBefore) {
		a.stats.Rejected++
		return rejected(result, ErrCredentialNotValid), ErrCredentialNotValid
	}
	if a.statusIsRevoked(cred.StatusIndex) {
		a.stats.Rejected++
		return rejected(result, ErrStatusRevoked), ErrStatusRevoked
	}

	pseudonym, err := a.pseudonymFor(cred, session.verifierID)
	if err != nil {
		a.stats.Rejected++
		return rejected(result, err), err
	}

	// This transition is in the same critical section as every predicate above.
	// Exactly one concurrent presentation can consume the challenge.
	session.consumed = true
	a.costs.ChallengeConsumptions++
	a.stats.Passed++
	return VerifyResult{
		Passed:    true,
		Threshold: cred.Threshold,
		Issuer:    cred.Issuer,
		Pseudonym: pseudonym,
	}, nil
}

// RevokeStatus marks one status index as revoked.
func (a *AgePredicateAttestation) RevokeStatus(statusIndex int) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !validStatusIndex(statusIndex, a.effectiveStatusBits()) {
		return ErrStatusIndex
	}
	a.ensureStatusStorage()
	a.statuses[statusIndex/statusWordBits] |= uint64(1) << uint(statusIndex%statusWordBits)
	return nil
}

// IsRevoked reports whether one status index is revoked.
func (a *AgePredicateAttestation) IsRevoked(statusIndex int) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.statusIsRevoked(statusIndex)
}

// Pseudonym derives the verifier-specific pseudonym of one credential.
func (a *AgePredicateAttestation) Pseudonym(cred AgeCredential, verifierID string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pseudonymFor(cred, verifierID)
}

// Stats reports credential and verification counters.
func (a *AgePredicateAttestation) Stats() AgeStats {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stats
}

// PresentationCosts reports cumulative verification work sampled by the caller.
func (a *AgePredicateAttestation) PresentationCosts() PresentationCosts {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.costs
}

type snapshotIssuer struct {
	PublicKey  []byte `json:"public_key"`
	Generation uint64 `json:"generation"`
}

type snapshotSession struct {
	SessionID         string    `json:"session_id"`
	VerifierID        string    `json:"verifier_id"`
	RequiredThreshold int       `json:"required_threshold"`
	RequiredPurpose   string    `json:"required_purpose"`
	Challenge         []byte    `json:"challenge"`
	ExpiresAt         time.Time `json:"expires_at"`
	Consumed          bool      `json:"consumed"`
}

type snapshotDaily struct {
	VerifierID string `json:"verifier_id"`
	Day        string `json:"day"`
	Count      int    `json:"count"`
}

type snapshotData struct {
	Config          AgeConfig                 `json:"config"`
	Issuers         map[string]snapshotIssuer `json:"issuers"`
	Purposes        []string                  `json:"purposes"`
	StatusWords     []uint64                  `json:"status_words"`
	Daily           []snapshotDaily           `json:"daily"`
	BudgetDay       string                    `json:"budget_day"`
	Sessions        []snapshotSession         `json:"sessions"`
	Stats           AgeStats                  `json:"stats"`
	PseudonymSecret []byte                    `json:"pseudonym_secret"`
}

// Snapshot exports issuers, revocations, consumed challenges and counters.
// It deliberately stores no raw holder records or birth-date-equivalent fields.
func (a *AgePredicateAttestation) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	data := snapshotData{
		Config:          a.cfg,
		Issuers:         make(map[string]snapshotIssuer, len(a.issuers)),
		Purposes:        make([]string, 0, len(a.purposes)),
		StatusWords:     append([]uint64(nil), a.statuses...),
		Daily:           make([]snapshotDaily, 0, len(a.daily)),
		BudgetDay:       a.budgetDay,
		Sessions:        make([]snapshotSession, 0, len(a.sessions)),
		Stats:           a.stats,
		PseudonymSecret: append([]byte(nil), a.pseudonymSecret...),
	}
	for id, issuer := range a.issuers {
		data.Issuers[id] = snapshotIssuer{
			PublicKey:  append([]byte(nil), issuer.publicKey...),
			Generation: issuer.generation,
		}
	}
	for purpose := range a.purposes {
		data.Purposes = append(data.Purposes, purpose)
	}
	sort.Strings(data.Purposes)
	for key, count := range a.daily {
		data.Daily = append(data.Daily, snapshotDaily{VerifierID: key.verifierID, Day: key.day, Count: count})
	}
	sort.Slice(data.Daily, func(i, j int) bool {
		if data.Daily[i].VerifierID != data.Daily[j].VerifierID {
			return data.Daily[i].VerifierID < data.Daily[j].VerifierID
		}
		return data.Daily[i].Day < data.Daily[j].Day
	})
	for id, session := range a.sessions {
		data.Sessions = append(data.Sessions, snapshotSession{
			SessionID:         id,
			VerifierID:        session.verifierID,
			RequiredThreshold: session.requiredThreshold,
			RequiredPurpose:   session.requiredPurpose,
			Challenge:         append([]byte(nil), session.challenge...),
			ExpiresAt:         session.expiresAt,
			Consumed:          session.consumed,
		})
	}
	sort.Slice(data.Sessions, func(i, j int) bool {
		return data.Sessions[i].SessionID < data.Sessions[j].SessionID
	})

	payload, err := json.Marshal(data)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	sum := sha256.Sum256(payload)
	out := make([]byte, 0, len(snapshotMagic)+len(sum)+len(payload))
	out = append(out, []byte(snapshotMagic)...)
	out = append(out, sum[:]...)
	out = append(out, payload...)
	return out, nil
}

func restoreValid(data snapshotData) bool {
	if data.Config.MaxPurposes < 0 || data.Config.MaxStatusBits < 0 ||
		data.Config.ChallengeTTL < 0 || data.Config.MaxDailyVerifications < 0 {
		return false
	}
	if data.Stats.Credentials < 0 || data.Stats.Verifications < 0 ||
		data.Stats.Passed < 0 || data.Stats.Rejected < 0 || data.Stats.Replays < 0 {
		return false
	}
	if data.Stats.Verifications != data.Stats.Passed+data.Stats.Rejected || data.Stats.Replays > data.Stats.Rejected {
		return false
	}
	if len(data.PseudonymSecret) < 16 {
		return false
	}
	if len(data.Issuers) > 0 {
		for id, issuer := range data.Issuers {
			if blank(id) || len(issuer.PublicKey) == 0 || issuer.Generation == 0 {
				return false
			}
		}
	}
	if data.Config.MaxPurposes == 0 && len(data.Purposes) != 0 {
		return false
	}
	if data.Config.MaxPurposes > 0 && len(data.Purposes) > data.Config.MaxPurposes {
		return false
	}
	seenPurpose := make(map[string]struct{}, len(data.Purposes))
	for _, purpose := range data.Purposes {
		if blank(purpose) {
			return false
		}
		if _, exists := seenPurpose[purpose]; exists {
			return false
		}
		seenPurpose[purpose] = struct{}{}
	}

	effectiveBits := 0
	if data.Config.MaxStatusBits > 0 {
		effectiveBits = data.Config.MaxStatusBits
		if effectiveBits > maxStatusBitLimit {
			effectiveBits = maxStatusBitLimit
		}
	}
	if len(data.StatusWords) > statusWordCount(effectiveBits) {
		return false
	}
	if effectiveBits == 0 && len(data.StatusWords) != 0 {
		return false
	}
	if len(data.StatusWords) > 0 {
		usedBits := (len(data.StatusWords)-1)*statusWordBits + 1
		if usedBits > effectiveBits {
			return false
		}
	}

	if len(data.Daily) > 0 && blank(data.BudgetDay) {
		return false
	}
	seenDaily := make(map[dailyKey]struct{}, len(data.Daily))
	for _, daily := range data.Daily {
		if blank(daily.VerifierID) || blank(daily.Day) || daily.Count < 0 {
			return false
		}
		if daily.Day != data.BudgetDay {
			return false
		}
		if data.Config.MaxDailyVerifications == 0 || daily.Count > data.Config.MaxDailyVerifications {
			return false
		}
		key := dailyKey{verifierID: daily.VerifierID, day: daily.Day}
		if _, exists := seenDaily[key]; exists {
			return false
		}
		seenDaily[key] = struct{}{}
	}

	seenSession := make(map[string]struct{}, len(data.Sessions))
	for _, session := range data.Sessions {
		if blank(session.SessionID) || blank(session.VerifierID) || session.RequiredThreshold <= 0 ||
			blank(session.RequiredPurpose) || len(session.Challenge) == 0 || session.ExpiresAt.IsZero() {
			return false
		}
		if _, exists := seenSession[session.SessionID]; exists {
			return false
		}
		seenSession[session.SessionID] = struct{}{}
	}
	return true
}

// Restore replaces the whole registry state from a snapshot.
func (a *AgePredicateAttestation) Restore(data []byte) error {
	if len(data) < len(snapshotMagic)+sha256.Size || len(data) > maxSnapshotSize {
		return ErrBadSnapshot
	}
	if string(data[:len(snapshotMagic)]) != snapshotMagic {
		return ErrBadSnapshot
	}
	sumStart := len(snapshotMagic)
	payload := data[sumStart+sha256.Size:]
	expected := data[sumStart : sumStart+sha256.Size]
	actual := sha256.Sum256(payload)
	if !hmac.Equal(expected, actual[:]) {
		return ErrBadSnapshot
	}

	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	var snapshot snapshotData
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrBadSnapshot
	}
	if !restoreValid(snapshot) {
		return ErrBadSnapshot
	}

	issuers := make(map[string]issuerRecord, len(snapshot.Issuers))
	for id, issuer := range snapshot.Issuers {
		issuers[id] = issuerRecord{
			publicKey:  append([]byte(nil), issuer.PublicKey...),
			generation: issuer.Generation,
		}
	}
	purposes := make(map[string]struct{}, len(snapshot.Purposes))
	for _, purpose := range snapshot.Purposes {
		purposes[purpose] = struct{}{}
	}
	statuses := append([]uint64(nil), snapshot.StatusWords...)
	daily := make(map[dailyKey]int, len(snapshot.Daily))
	for _, record := range snapshot.Daily {
		daily[dailyKey{verifierID: record.VerifierID, day: record.Day}] = record.Count
	}
	sessions := make(map[string]*challengeRecord, len(snapshot.Sessions))
	for _, session := range snapshot.Sessions {
		sessions[session.SessionID] = &challengeRecord{
			verifierID:        session.VerifierID,
			requiredThreshold: session.RequiredThreshold,
			requiredPurpose:   session.RequiredPurpose,
			challenge:         append([]byte(nil), session.Challenge...),
			expiresAt:         session.ExpiresAt,
			consumed:          session.Consumed,
		}
	}

	a.mu.Lock()
	a.cfg = snapshot.Config
	a.issuers = issuers
	a.purposes = purposes
	a.statuses = statuses
	a.daily = daily
	a.budgetDay = snapshot.BudgetDay
	if a.budgetDay == "" {
		a.budgetDay = dayKey(a.now)
	}
	a.sessions = sessions
	a.nextSessionPrune = a.now.Add(sessionPruneInterval(a.cfg))
	a.stats = snapshot.Stats
	a.pseudonymSecret = append([]byte(nil), snapshot.PseudonymSecret...)
	a.mu.Unlock()
	return nil
}
