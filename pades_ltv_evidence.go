package task

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while registering signed documents, appending incremental
// updates and binding long-term validation evidence.
var (
	ErrInvalidDocument    = errors.New("invalid signed document")
	ErrDocumentExists     = errors.New("signed document already registered")
	ErrUnknownDocument    = errors.New("signed document not registered")
	ErrSignatureInvalid   = errors.New("document signature does not verify")
	ErrChainTooLong       = errors.New("certificate chain exceeds the length budget")
	ErrCertificateInvalid = errors.New("certificate does not cover the signing time")
	ErrSignedRangeOverlap = errors.New("incremental update touches signed bytes")
	ErrIncrementalLimit   = errors.New("incremental update budget exhausted")
	ErrEvidenceMismatch   = errors.New("evidence is not indexed by certificate digest")
	ErrEvidenceTooLarge   = errors.New("evidence payload exceeds the size budget")
	ErrEvidenceBudget     = errors.New("evidence entry budget exhausted")
	ErrEvidenceStale      = errors.New("evidence was not produced around the signing time")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Document permission markers restricting later incremental changes.
const (
	PermissionNone     = "none"
	PermissionFill     = "fill"
	PermissionAnnotate = "annotate"
)

// Incremental update kinds classified against the permission marker.
const (
	ChangeFill     = "fill"
	ChangeAnnotate = "annotate"
	ChangeReplace  = "replace"
)

// Evidence status values accepted by long-term validation.
const (
	EvidenceGood    = "good"
	EvidenceRevoked = "revoked"
	EvidenceUnknown = "unknown"
)

// LtvConfig carries the incremental update, evidence, chain and payload bounds.
type LtvConfig struct {
	MaxIncrementalUpdates int
	MaxEvidenceEntries    int
	MaxChainLength        int
	MaxEvidenceBytes      int
}

// CertRef is one certificate reference in the signer chain.
type CertRef struct {
	CertID    string
	Issuer    string
	NotBefore time.Time
	NotAfter  time.Time
}

// Evidence is one revocation record bound to a certificate digest.
type Evidence struct {
	CertID     string
	Status     string
	ProducedAt time.Time
	Digest     string
	Payload    []byte
}

// DocumentInput is what the signer hands back for registration.
type DocumentInput struct {
	DocumentID     string
	Prefix         []byte
	Suffix         []byte
	SignatureValue []byte
	SigningKey     []byte
	SigningTime    time.Time
	SignerCertID   string
	CertChain      []CertRef
	Permissions    string
	SecurityStore  map[string]string
}

// DocState is the externally visible byte range and update state.
type DocState struct {
	DocumentID      string
	ByteRange       [4]int
	SignedLength    int
	SignatureDigest string
	SigningTime     time.Time
	Permissions     string
	Updates         int
	Updated         bool
	Restricted      bool
}

// Verification is the signature and long-term validation outcome.
type Verification struct {
	DocumentID     string
	SignatureValid bool
	LongTermValid  bool
	Updated        bool
	Restricted     bool
	Reason         string
	SigningTime    time.Time
	DocumentDigest string
}

// LtvStats reports the counters kept by the evidence store.
type LtvStats struct {
	Documents       int
	SignaturesValid int
	LongTermValid   int
	Restricted      int
	EvidenceEntries int
	Updates         int
	Rejected        int
}

type documentState struct {
	input         DocumentInput
	state         DocState
	updates       []incrementalUpdate
	evidence      map[string]Evidence
	signature     bool
	signerCertID  string
	originalCert  string
	documentBytes int
	version       uint64
	cached        *Verification
	cachedVersion uint64
	cachedClock   uint64
}

type incrementalUpdate struct {
	offset     int
	data       []byte
	changeType string
}

const (
	snapshotVersion       = 1
	evidenceSigningWindow = 24 * time.Hour
)

type snapshotData struct {
	Version   int                `json:"version"`
	Stats     LtvStats           `json:"stats"`
	Documents []snapshotDocument `json:"documents"`
	Evidence  []Evidence         `json:"evidence"`
}

type snapshotDocument struct {
	Input        DocumentInput    `json:"input"`
	State        DocState         `json:"state"`
	Updates      []snapshotUpdate `json:"updates"`
	Evidence     []Evidence       `json:"evidence"`
	SignerCertID string           `json:"signer_cert_id"`
}

type snapshotUpdate struct {
	Offset     int    `json:"offset"`
	Data       []byte `json:"data"`
	ChangeType string `json:"change_type"`
}

// PadesLtvEvidence verifies byte ranges, incremental update boundaries and the
// signing-time revocation evidence of signed documents.
type PadesLtvEvidence struct {
	cfg          LtvConfig
	mu           sync.Mutex
	now          time.Time
	clockVersion uint64
	docs         map[string]*documentState
	evidence     map[string]Evidence
	stats        LtvStats
}

// NewPadesLtvEvidence builds an empty evidence store.
func NewPadesLtvEvidence(cfg LtvConfig) *PadesLtvEvidence {
	return &PadesLtvEvidence{
		cfg:      cfg,
		docs:     map[string]*documentState{},
		evidence: map[string]Evidence{},
	}
}

// Config returns the limits the store was built with.
func (c *PadesLtvEvidence) Config() LtvConfig {
	return c.cfg
}

// SetNow moves the module clock used for evidence freshness and verification.
func (c *PadesLtvEvidence) SetNow(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
	c.clockVersion++
}

// RegisterDocument verifies the byte range signature and records the document
// with its certificate chain and permission marker.
func (c *PadesLtvEvidence) RegisterDocument(doc DocumentInput) (DocState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	doc = cloneDocumentInput(doc)
	if _, ok := c.docs[doc.DocumentID]; ok {
		c.reject()
		return DocState{}, ErrDocumentExists
	}
	if !c.now.IsZero() && doc.SigningTime.After(c.now) {
		c.reject()
		return DocState{}, ErrInvalidDocument
	}

	record, err := buildDocument(doc, c.cfg, nil, nil, doc.SignerCertID)
	if err != nil {
		c.reject()
		return DocState{}, err
	}
	c.docs[doc.DocumentID] = record
	c.stats.Documents++
	return record.state, nil
}

// AppendUpdate appends one incremental update after the signed range and
// classifies it against the document permission marker.
func (c *PadesLtvEvidence) AppendUpdate(documentID string, offset int, data []byte, changeType string) (DocState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	doc, ok := c.docs[documentID]
	if !ok {
		c.reject()
		return DocState{}, ErrUnknownDocument
	}
	if len(data) == 0 || !validChangeType(changeType) {
		c.reject()
		return DocState{}, ErrInvalidDocument
	}
	if offset < 0 || offset > doc.documentBytes {
		c.reject()
		return DocState{}, ErrInvalidDocument
	}
	if offset < doc.state.SignedLength {
		c.reject()
		return DocState{}, ErrSignedRangeOverlap
	}
	if offset != doc.documentBytes {
		c.reject()
		return DocState{}, ErrInvalidDocument
	}
	if len(doc.updates) >= c.cfg.MaxIncrementalUpdates {
		c.reject()
		return DocState{}, ErrIncrementalLimit
	}

	update := incrementalUpdate{
		offset:     offset,
		data:       append([]byte(nil), data...),
		changeType: changeType,
	}
	doc.updates = append(doc.updates, update)
	doc.documentBytes += len(update.data)
	doc.state.Updates = len(doc.updates)
	doc.state.Updated = true
	if !changeAllowed(doc.state.Permissions, changeType) {
		doc.state.Restricted = true
	}
	doc.version++
	doc.cached = nil
	c.stats.Updates++
	return doc.state, nil
}

// AddEvidence binds one revocation record to a certificate digest carried in
// the document security store.
func (c *PadesLtvEvidence) AddEvidence(documentID string, evidence Evidence) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	doc, ok := c.docs[documentID]
	if !ok {
		c.reject()
		return ErrUnknownDocument
	}
	evidence = cloneEvidence(evidence)
	if err := c.validateEvidence(doc, evidence, true); err != nil {
		c.reject()
		return err
	}

	_, replacing := doc.evidence[evidence.CertID]
	if !replacing && len(doc.evidence) >= c.cfg.MaxEvidenceEntries {
		c.reject()
		return ErrEvidenceBudget
	}

	before := len(c.evidence)
	doc.evidence[evidence.CertID] = evidence
	c.evidence[evidence.CertID] = cloneEvidence(evidence)
	doc.version++
	doc.cached = nil
	if len(c.evidence) != before {
		c.stats.EvidenceEntries = len(c.evidence)
	}
	return nil
}

// ReplaceSigner swaps the signing certificate of the signature dictionary and
// reports the resulting verification state.
func (c *PadesLtvEvidence) ReplaceSigner(documentID, certID string) (Verification, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	doc, ok := c.docs[documentID]
	if !ok {
		c.reject()
		return Verification{}, ErrUnknownDocument
	}
	if certID == "" {
		c.reject()
		return Verification{}, ErrCertificateInvalid
	}
	doc.signerCertID = certID
	doc.version++
	doc.cached = nil
	return c.verificationLocked(doc), nil
}

// Verify recomputes the byte range, update chain, permissions and signing-time
// evidence for one document.
func (c *PadesLtvEvidence) Verify(documentID string) (Verification, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	doc, ok := c.docs[documentID]
	if !ok {
		c.reject()
		return Verification{}, ErrUnknownDocument
	}
	verification := c.verificationLocked(doc)
	c.recordVerification(verification)
	return verification, nil
}

// Document returns a copy of the tracked document state.
func (c *PadesLtvEvidence) Document(documentID string) (DocState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	doc, ok := c.docs[documentID]
	if !ok {
		return DocState{}, false
	}
	return doc.state, true
}

// EvidenceOf returns the evidence bound to one certificate identifier.
func (c *PadesLtvEvidence) EvidenceOf(certID string) (Evidence, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	evidence, ok := c.evidence[certID]
	if !ok {
		return Evidence{}, false
	}
	return cloneEvidence(evidence), true
}

// Stats reports document, signature, evidence and update counters.
func (c *PadesLtvEvidence) Stats() LtvStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// Snapshot exports documents, byte ranges, updates, evidence and counters.
func (c *PadesLtvEvidence) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	ids := make([]string, 0, len(c.docs))
	for id := range c.docs {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	snapshot := snapshotData{
		Version:   snapshotVersion,
		Stats:     c.stats,
		Documents: make([]snapshotDocument, 0, len(ids)),
		Evidence:  make([]Evidence, 0, len(c.evidence)),
	}
	for _, id := range ids {
		doc := c.docs[id]
		evidenceIDs := make([]string, 0, len(doc.evidence))
		for certID := range doc.evidence {
			evidenceIDs = append(evidenceIDs, certID)
		}
		sort.Strings(evidenceIDs)
		docEvidence := make([]Evidence, 0, len(evidenceIDs))
		for _, certID := range evidenceIDs {
			docEvidence = append(docEvidence, cloneEvidence(doc.evidence[certID]))
		}

		updates := make([]snapshotUpdate, 0, len(doc.updates))
		for _, update := range doc.updates {
			updates = append(updates, snapshotUpdate{
				Offset:     update.offset,
				Data:       append([]byte(nil), update.data...),
				ChangeType: update.changeType,
			})
		}
		snapshot.Documents = append(snapshot.Documents, snapshotDocument{
			Input:        cloneDocumentInput(doc.input),
			State:        doc.state,
			Updates:      updates,
			Evidence:     docEvidence,
			SignerCertID: doc.signerCertID,
		})
	}

	evidenceIDs := make([]string, 0, len(c.evidence))
	for certID := range c.evidence {
		evidenceIDs = append(evidenceIDs, certID)
	}
	sort.Strings(evidenceIDs)
	for _, certID := range evidenceIDs {
		snapshot.Evidence = append(snapshot.Evidence, cloneEvidence(c.evidence[certID]))
	}

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, fmt.Errorf("marshal snapshot: %w", err)
	}
	return data, nil
}

// Restore replaces the whole evidence store from a snapshot.
func (c *PadesLtvEvidence) Restore(data []byte) error {
	if len(data) == 0 {
		c.restoreFailed()
		return ErrBadSnapshot
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var snapshot snapshotData
	if err := decoder.Decode(&snapshot); err != nil {
		c.restoreFailed()
		return ErrBadSnapshot
	}
	if err := ensureJSONEOF(decoder); err != nil {
		c.restoreFailed()
		return ErrBadSnapshot
	}
	if snapshot.Version != snapshotVersion {
		c.restoreFailed()
		return ErrBadSnapshot
	}

	docs, err := c.restoreDocuments(snapshot.Documents)
	if err != nil {
		c.restoreFailed()
		return ErrBadSnapshot
	}
	global, err := c.restoreEvidence(snapshot.Evidence, docs)
	if err != nil {
		c.restoreFailed()
		return ErrBadSnapshot
	}
	if snapshot.Stats.Documents < 0 || snapshot.Stats.SignaturesValid < 0 ||
		snapshot.Stats.LongTermValid < 0 || snapshot.Stats.Restricted < 0 ||
		snapshot.Stats.EvidenceEntries < 0 || snapshot.Stats.Updates < 0 ||
		snapshot.Stats.Rejected < 0 {
		c.restoreFailed()
		return ErrBadSnapshot
	}

	stats := snapshot.Stats
	stats.Documents = len(docs)
	stats.EvidenceEntries = len(global)
	stats.Updates = 0
	for _, doc := range docs {
		stats.Updates += len(doc.updates)
	}

	c.mu.Lock()
	c.docs = docs
	c.evidence = global
	c.stats = stats
	c.clockVersion++
	c.mu.Unlock()
	return nil
}

// SignContent signs the covered prefix and suffix with one signing key.
func SignContent(key []byte, prefix, suffix []byte) []byte {
	if len(key) == 0 {
		return nil
	}
	message := hmac.New(sha256.New, key)
	message.Write([]byte("pades-ltv-signing-v1"))
	writeFramed(message, prefix)
	writeFramed(message, suffix)
	return message.Sum(nil)
}

func (c *PadesLtvEvidence) reject() {
	c.stats.Rejected++
}

func (c *PadesLtvEvidence) restoreFailed() {
	c.mu.Lock()
	c.stats.Rejected++
	c.mu.Unlock()
}

func cloneDocumentInput(input DocumentInput) DocumentInput {
	input.Prefix = append([]byte(nil), input.Prefix...)
	input.Suffix = append([]byte(nil), input.Suffix...)
	input.SignatureValue = append([]byte(nil), input.SignatureValue...)
	input.SigningKey = append([]byte(nil), input.SigningKey...)
	if input.CertChain != nil {
		chain := make([]CertRef, len(input.CertChain))
		copy(chain, input.CertChain)
		input.CertChain = chain
	}
	if input.SecurityStore != nil {
		store := make(map[string]string, len(input.SecurityStore))
		for certID, digest := range input.SecurityStore {
			store[certID] = digest
		}
		input.SecurityStore = store
	}
	return input
}

func cloneEvidence(evidence Evidence) Evidence {
	evidence.Payload = append([]byte(nil), evidence.Payload...)
	return evidence
}

func validPermission(permission string) bool {
	switch permission {
	case PermissionNone, PermissionFill, PermissionAnnotate:
		return true
	default:
		return false
	}
}

func validChangeType(changeType string) bool {
	switch changeType {
	case ChangeFill, ChangeAnnotate, ChangeReplace:
		return true
	default:
		return false
	}
}

func changeAllowed(permission, changeType string) bool {
	switch permission {
	case PermissionAnnotate:
		return changeType == ChangeFill || changeType == ChangeAnnotate
	case PermissionFill:
		return changeType == ChangeFill
	default:
		return false
	}
}

func buildDocument(input DocumentInput, cfg LtvConfig, updates []incrementalUpdate, evidence map[string]Evidence, signerCertID string) (*documentState, error) {
	input = cloneDocumentInput(input)
	if err := validateDocumentInput(input, cfg); err != nil {
		return nil, err
	}
	if signerCertID == "" {
		return nil, ErrInvalidDocument
	}

	wantSignature := SignContent(input.SigningKey, input.Prefix, input.Suffix)
	if len(wantSignature) == 0 || subtle.ConstantTimeCompare(wantSignature, input.SignatureValue) != 1 {
		return nil, ErrSignatureInvalid
	}

	signedLength := len(input.Prefix) + len(input.SignatureValue) + len(input.Suffix)
	record := &documentState{
		input: input,
		state: DocState{
			DocumentID:      input.DocumentID,
			ByteRange:       [4]int{0, len(input.Prefix), len(input.Prefix) + len(input.SignatureValue), len(input.Suffix)},
			SignedLength:    signedLength,
			SignatureDigest: digestHex(input.SignatureValue),
			SigningTime:     input.SigningTime,
			Permissions:     input.Permissions,
		},
		evidence:      make(map[string]Evidence, len(evidence)),
		signature:     true,
		signerCertID:  signerCertID,
		originalCert:  input.SignerCertID,
		documentBytes: signedLength,
	}

	if len(updates) > cfg.MaxIncrementalUpdates {
		return nil, ErrIncrementalLimit
	}
	nextOffset := record.state.SignedLength
	for _, update := range updates {
		if len(update.data) == 0 || !validChangeType(update.changeType) || update.offset != nextOffset {
			return nil, ErrInvalidDocument
		}
		copied := incrementalUpdate{
			offset:     update.offset,
			data:       append([]byte(nil), update.data...),
			changeType: update.changeType,
		}
		record.updates = append(record.updates, copied)
		record.documentBytes += len(copied.data)
		nextOffset += len(copied.data)
		record.state.Updates = len(record.updates)
		record.state.Updated = true
		if !changeAllowed(record.state.Permissions, copied.changeType) {
			record.state.Restricted = true
		}
	}

	if len(evidence) > cfg.MaxEvidenceEntries {
		return nil, ErrEvidenceBudget
	}
	for certID, item := range evidence {
		item = cloneEvidence(item)
		if item.CertID != certID {
			return nil, ErrEvidenceMismatch
		}
		if err := (&PadesLtvEvidence{cfg: cfg}).validateEvidence(record, item, false); err != nil {
			return nil, err
		}
		record.evidence[certID] = item
	}
	return record, nil
}

func validateDocumentInput(input DocumentInput, cfg LtvConfig) error {
	if input.DocumentID == "" || !validPermission(input.Permissions) ||
		len(input.Prefix) == 0 || len(input.SignatureValue) == 0 ||
		len(input.SigningKey) == 0 || input.SigningTime.IsZero() ||
		input.SignerCertID == "" || len(input.CertChain) == 0 {
		return ErrInvalidDocument
	}
	if len(input.CertChain) > cfg.MaxChainLength {
		return ErrChainTooLong
	}

	seen := make(map[string]struct{}, len(input.CertChain))
	hasSigner := false
	for _, cert := range input.CertChain {
		if cert.CertID == "" {
			return ErrInvalidDocument
		}
		if _, ok := seen[cert.CertID]; ok {
			return ErrInvalidDocument
		}
		seen[cert.CertID] = struct{}{}
		if cert.CertID == input.SignerCertID {
			hasSigner = true
		}
		if cert.NotBefore.IsZero() || cert.NotAfter.IsZero() ||
			cert.NotAfter.Before(cert.NotBefore) ||
			input.SigningTime.Before(cert.NotBefore) || input.SigningTime.After(cert.NotAfter) {
			return ErrCertificateInvalid
		}
	}
	if !hasSigner {
		return ErrCertificateInvalid
	}
	return nil
}

func (c *PadesLtvEvidence) validateEvidence(doc *documentState, evidence Evidence, checkNow bool) error {
	cert, ok := certificateByID(doc.input.CertChain, evidence.CertID)
	if !ok || evidence.CertID == "" {
		return ErrEvidenceMismatch
	}
	switch evidence.Status {
	case EvidenceGood, EvidenceRevoked, EvidenceUnknown:
	default:
		return ErrEvidenceMismatch
	}
	if len(evidence.Payload) == 0 || len(evidence.Payload) > c.cfg.MaxEvidenceBytes {
		if len(evidence.Payload) > c.cfg.MaxEvidenceBytes {
			return ErrEvidenceTooLarge
		}
		return ErrEvidenceMismatch
	}

	wantDigest := digestHex(evidence.Payload)
	if !strings.EqualFold(evidence.Digest, wantDigest) {
		return ErrEvidenceMismatch
	}
	storedDigest, ok := doc.input.SecurityStore[evidence.CertID]
	if !ok || storedDigest == "" || !strings.EqualFold(storedDigest, wantDigest) {
		return ErrEvidenceMismatch
	}
	if evidence.ProducedAt.IsZero() ||
		evidence.ProducedAt.Before(doc.state.SigningTime.Add(-evidenceSigningWindow)) ||
		evidence.ProducedAt.After(doc.state.SigningTime.Add(evidenceSigningWindow)) {
		return ErrEvidenceStale
	}
	if checkNow {
		now := c.now
		if now.IsZero() {
			now = time.Now()
		}
		if evidence.ProducedAt.After(now) {
			return ErrEvidenceStale
		}
	}
	if doc.state.SigningTime.Before(cert.NotBefore) || doc.state.SigningTime.After(cert.NotAfter) {
		return ErrCertificateInvalid
	}
	return nil
}

func certificateByID(chain []CertRef, certID string) (CertRef, bool) {
	for _, cert := range chain {
		if cert.CertID == certID {
			return cert, true
		}
	}
	return CertRef{}, false
}

func (c *PadesLtvEvidence) verificationLocked(doc *documentState) Verification {
	if !c.now.IsZero() && doc.cached != nil &&
		doc.cachedVersion == doc.version && doc.cachedClock == c.clockVersion {
		return *doc.cached
	}
	verification := c.verifyDocument(doc)
	if !c.now.IsZero() {
		cached := verification
		doc.cached = &cached
		doc.cachedVersion = doc.version
		doc.cachedClock = c.clockVersion
	}
	return verification
}

func (c *PadesLtvEvidence) verifyDocument(doc *documentState) Verification {
	verification := Verification{
		DocumentID:     doc.state.DocumentID,
		Updated:        len(doc.updates) > 0,
		Restricted:     doc.state.Restricted,
		SigningTime:    doc.state.SigningTime,
		DocumentDigest: documentDigest(doc),
	}

	wantSignature := SignContent(doc.input.SigningKey, doc.input.Prefix, doc.input.Suffix)
	verification.SignatureValid = doc.signature && len(wantSignature) > 0 &&
		subtle.ConstantTimeCompare(wantSignature, doc.input.SignatureValue) == 1 &&
		doc.signerCertID == doc.originalCert

	if !verification.SignatureValid {
		if doc.signerCertID != doc.originalCert {
			verification.Reason = "signing certificate was replaced after signing"
		} else {
			verification.Reason = "document signature does not verify"
		}
	} else if !verification.Restricted {
		if reason := c.longTermReason(doc); reason == "" {
			verification.LongTermValid = true
		} else {
			verification.Reason = reason
		}
	} else {
		verification.Reason = "incremental update exceeds document permissions"
	}
	return verification
}

func (c *PadesLtvEvidence) recordVerification(verification Verification) {
	if verification.SignatureValid {
		c.stats.SignaturesValid++
	} else {
		c.stats.Rejected++
	}
	if verification.LongTermValid {
		c.stats.LongTermValid++
	}
	if verification.Restricted {
		c.stats.Restricted++
	}
}

func (c *PadesLtvEvidence) longTermReason(doc *documentState) string {
	for _, cert := range doc.input.CertChain {
		evidence, ok := doc.evidence[cert.CertID]
		if !ok {
			return "signing-time revocation evidence is missing"
		}
		if err := c.validateEvidence(doc, evidence, true); err != nil {
			switch {
			case errors.Is(err, ErrEvidenceStale):
				return "revocation evidence was not produced around the signing time"
			case errors.Is(err, ErrEvidenceTooLarge):
				return "revocation evidence payload exceeds the size budget"
			case errors.Is(err, ErrCertificateInvalid):
				return "certificate does not cover the signing time"
			default:
				return "revocation evidence does not match the certificate digest"
			}
		}
		switch evidence.Status {
		case EvidenceGood:
			continue
		case EvidenceRevoked:
			return "certificate was revoked at the signing time"
		default:
			return "certificate revocation status is unknown"
		}
	}
	return ""
}

func documentDigest(doc *documentState) string {
	digest := sha256.New()
	digest.Write(doc.input.Prefix)
	digest.Write(doc.input.SignatureValue)
	digest.Write(doc.input.Suffix)
	for _, update := range doc.updates {
		digest.Write(update.data)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func digestHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeFramed(writer io.Writer, data []byte) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(data)))
	writer.Write(size[:])
	writer.Write(data)
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return err
	}
	return nil
}

func (c *PadesLtvEvidence) restoreDocuments(items []snapshotDocument) (map[string]*documentState, error) {
	docs := make(map[string]*documentState, len(items))
	for _, item := range items {
		if item.Input.DocumentID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := docs[item.Input.DocumentID]; exists {
			return nil, ErrBadSnapshot
		}

		updates := make([]incrementalUpdate, 0, len(item.Updates))
		for _, update := range item.Updates {
			updates = append(updates, incrementalUpdate{
				offset:     update.Offset,
				data:       append([]byte(nil), update.Data...),
				changeType: update.ChangeType,
			})
		}
		evidence := make(map[string]Evidence, len(item.Evidence))
		for _, record := range item.Evidence {
			if record.CertID == "" {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := evidence[record.CertID]; duplicate {
				return nil, ErrBadSnapshot
			}
			evidence[record.CertID] = cloneEvidence(record)
		}

		doc, err := buildDocument(item.Input, c.cfg, updates, evidence, item.SignerCertID)
		if err != nil {
			return nil, err
		}
		if !snapshotStateMatches(item.State, doc.state) {
			return nil, ErrBadSnapshot
		}
		docs[doc.state.DocumentID] = doc
	}
	return docs, nil
}

func snapshotStateMatches(want, got DocState) bool {
	return want.DocumentID == got.DocumentID &&
		want.ByteRange == got.ByteRange &&
		want.SignedLength == got.SignedLength &&
		want.SignatureDigest == got.SignatureDigest &&
		want.SigningTime.Equal(got.SigningTime) &&
		want.Permissions == got.Permissions &&
		want.Updates == got.Updates &&
		want.Updated == got.Updated &&
		want.Restricted == got.Restricted
}

func (c *PadesLtvEvidence) restoreEvidence(items []Evidence, docs map[string]*documentState) (map[string]Evidence, error) {
	expected := make(map[string]struct{})
	for _, doc := range docs {
		for certID := range doc.evidence {
			expected[certID] = struct{}{}
		}
	}

	global := make(map[string]Evidence, len(items))
	for _, record := range items {
		if record.CertID == "" {
			return nil, ErrBadSnapshot
		}
		if _, duplicate := global[record.CertID]; duplicate {
			return nil, ErrBadSnapshot
		}

		matched := false
		for _, doc := range docs {
			local, ok := doc.evidence[record.CertID]
			if !ok || !evidenceEqual(local, record) {
				continue
			}
			if err := c.validateEvidence(doc, record, false); err != nil {
				return nil, err
			}
			matched = true
			break
		}
		if !matched {
			return nil, ErrBadSnapshot
		}
		global[record.CertID] = cloneEvidence(record)
	}
	if len(global) != len(expected) {
		return nil, ErrBadSnapshot
	}
	for certID := range expected {
		if _, ok := global[certID]; !ok {
			return nil, ErrBadSnapshot
		}
	}
	return global, nil
}

func evidenceEqual(left, right Evidence) bool {
	return left.CertID == right.CertID &&
		left.Status == right.Status &&
		left.ProducedAt.Equal(right.ProducedAt) &&
		strings.EqualFold(left.Digest, right.Digest) &&
		bytes.Equal(left.Payload, right.Payload)
}
