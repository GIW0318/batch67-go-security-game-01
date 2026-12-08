package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while parsing and verifying signed mail.
var (
	ErrInvalidRequest              = errors.New("invalid request")
	ErrCertificateExists           = errors.New("certificate already registered")
	ErrCertificateUnknown          = errors.New("signer certificate unknown")
	ErrMessageExists               = errors.New("message already registered")
	ErrMessageNotFound             = errors.New("message not found")
	ErrUnsupportedEnvelope         = errors.New("unsupported envelope")
	ErrUnsupportedCanonicalization = errors.New("unsupported canonicalization")
	ErrEnvelopeMismatch            = errors.New("envelope declaration mismatch")
	ErrUncoveredAttachment         = errors.New("attachment outside the signature scope")
	ErrSignatureMismatch           = errors.New("signature digest mismatch")
	ErrCertificateInvalid          = errors.New("certificate not valid at signing time")
	ErrCertificateRevoked          = errors.New("certificate revoked before signing")
	ErrPurposeMismatch             = errors.New("certificate purpose mismatch")
	ErrChainIncomplete             = errors.New("signer certificate chain incomplete")
	ErrSignerMismatch              = errors.New("signer certificate subject mismatch")
	ErrTimestampRequired           = errors.New("signature timestamp required")
	ErrStatusStale                 = errors.New("certificate status snapshot stale")
	ErrStatusOrder                 = errors.New("certificate status generation order violated")
	ErrBudgetExceeded              = errors.New("budget exceeded")
	ErrBadSnapshot                 = errors.New("malformed snapshot")
)

const (
	StatusVerified     = "verified"
	StatusUnverifiable = "unverifiable"
)

const (
	EnvelopeMultipartSigned        = "multipart/signed"
	EnvelopePkcs7Mime              = "application/pkcs7-mime"
	CanonicalizationCRLF           = "crlf"
	CertificateValidAtSigning      = "validAtSigning"
	CertificateRevokedAfterSigning = "revokedAfterSigning"
	snapshotVersion                = 1
)

// VerifyConfig bounds the MIME depth, part count, part size and chain length.
type VerifyConfig struct {
	MaxDepth         int
	MaxParts         int
	MaxPartBytes     int
	MaxChainLength   int
	RequireTimestamp bool
}

// MailPart is one MIME part of a signed message.
type MailPart struct {
	PartID           string
	ContentType      string
	TransferEncoding string
	Body             []byte
}

// OpaquePart is the encapsulated content of an application/pkcs7-mime message.
type OpaquePart struct {
	InnerContentType string
	InnerEncoding    string
	EnclosedBody     []byte
}

// SignatureInfo describes the signature carried by a message.
type SignatureInfo struct {
	DeclaredBoundary    string
	DeclaredContentType string
	DeclaredEncoding    string
	Canonicalization    string
	SignedDigest        string
	SignerCertificate   string
	SignedAt            int64
	TimestampPresent    bool
	CoveredParts        []string
}

// SignedMessage is one received signed mail.
type SignedMessage struct {
	MessageID   string
	From        string
	Envelope    string
	Boundary    string
	Depth       int
	SignedPart  MailPart
	Attachments []MailPart
	Opaque      *OpaquePart
	Signature   SignatureInfo
}

// Certificate is one signer certificate known to the verifier.
type Certificate struct {
	Digest        string
	Subject       string
	Issuer        string
	Purpose       string
	NotBefore     int64
	NotAfter      int64
	ChainComplete bool
	ChainLength   int
}

// CertificateStatus is the revocation state of one certificate.
type CertificateStatus struct {
	Digest    string
	RevokedAt int64
	Known     bool
}

// StatusSnapshot is one dated snapshot of certificate statuses.
type StatusSnapshot struct {
	Generation uint64
	ExpiresAt  int64
	Entries    []CertificateStatus
}

// VerifyResult is the outcome of one successful verification.
type VerifyResult struct {
	MessageID         string
	Status            string
	Signer            string
	SignedAt          int64
	CertificateStatus string
	Depth             int
	Cached            bool
	EvaluatedAt       int64
	StatusGeneration  uint64
}

// VerifyStats reports message, certificate and verification counters.
type VerifyStats struct {
	Messages     int
	Certificates int
	Verified     int
	Rejected     int
	Cached       int
	Generation   uint64
}

// TraceStep is one ordered observation from a real verification run.
type TraceStep struct {
	Step       string `json:"step"`
	Detail     string `json:"detail,omitempty"`
	At         int64  `json:"at,omitempty"`
	Generation uint64 `json:"generation,omitempty"`
	CacheHit   bool   `json:"cacheHit,omitempty"`
	Parts      int    `json:"parts,omitempty"`
	Bytes      int    `json:"bytes,omitempty"`
}

// VerificationTrace records scan, declaration, coverage, digest and policy order.
type VerificationTrace struct {
	CacheHit     bool        `json:"cacheHit"`
	PartsScanned int         `json:"partsScanned"`
	MaxPartBytes int         `json:"maxPartBytes"`
	HashedBytes  int         `json:"hashedBytes"`
	Steps        []TraceStep `json:"steps"`
}

type persistedSnapshot struct {
	Version      int                      `json:"version"`
	Config       VerifyConfig             `json:"config"`
	Tick         int64                    `json:"tick"`
	Certificates map[string]Certificate   `json:"certificates"`
	Messages     map[string]SignedMessage `json:"messages"`
	Status       StatusSnapshot           `json:"status"`
	Cache        map[string]VerifyResult  `json:"cache"`
	Verified     int                      `json:"verified"`
	Rejected     int                      `json:"rejected"`
}

// SmimeSignatureVerify owns signed messages, signer certificates and the
// certificate status snapshot used to judge signatures.
type SmimeSignatureVerify struct {
	cfg          VerifyConfig
	mu           sync.Mutex
	tick         int64
	certificates map[string]Certificate
	messages     map[string]SignedMessage
	status       StatusSnapshot
	cache        map[string]VerifyResult
	verified     int
	rejected     int
}

// NewSmimeSignatureVerify builds an empty verifier.
func NewSmimeSignatureVerify(cfg VerifyConfig) *SmimeSignatureVerify {
	return &SmimeSignatureVerify{
		cfg:          cfg,
		certificates: make(map[string]Certificate),
		messages:     make(map[string]SignedMessage),
		cache:        make(map[string]VerifyResult),
	}
}

// Config returns the verification configuration.
func (v *SmimeSignatureVerify) Config() VerifyConfig {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.cfg
}

// Canonicalize converts a MIME body to the declared canonical form.
func Canonicalize(algorithm string, body []byte) ([]byte, error) {
	if algorithm != CanonicalizationCRLF {
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedCanonicalization, algorithm)
	}

	canonical := make([]byte, 0, len(body)+16)
	for index := 0; index < len(body); index++ {
		switch body[index] {
		case '\r':
			canonical = append(canonical, '\r', '\n')
			if index+1 < len(body) && body[index+1] == '\n' {
				index++
			}
		case '\n':
			canonical = append(canonical, '\r', '\n')
		default:
			canonical = append(canonical, body[index])
		}
	}
	return canonical, nil
}

// SignatureDigest computes the digest over the signed body and the covered
// bodies, separated by a zero byte.
func SignatureDigest(signed []byte, covered ...[]byte) string {
	hash := sha256.New()
	_, _ = hash.Write(signed)
	for _, part := range covered {
		_, _ = hash.Write([]byte{0})
		_, _ = hash.Write(part)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// SetTick moves the logical clock forward. Moving it backwards is rejected.
func (v *SmimeSignatureVerify) SetTick(tick int64) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if tick < v.tick {
		return fmt.Errorf("%w: tick %d is before current tick %d", ErrInvalidRequest, tick, v.tick)
	}
	v.tick = tick
	return nil
}

// Tick returns the current logical clock.
func (v *SmimeSignatureVerify) Tick() int64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.tick
}

// AddCertificate registers one signer certificate.
func (v *SmimeSignatureVerify) AddCertificate(cert Certificate) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if cert.Digest == "" {
		return fmt.Errorf("%w: certificate digest is empty", ErrInvalidRequest)
	}
	if _, exists := v.certificates[cert.Digest]; exists {
		return fmt.Errorf("%w: %q", ErrCertificateExists, cert.Digest)
	}
	v.certificates[cert.Digest] = cert
	return nil
}

// AddMessage registers one received message after immutable budget and identity checks.
func (v *SmimeSignatureVerify) AddMessage(msg SignedMessage) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	if msg.MessageID == "" {
		return fmt.Errorf("%w: message id is empty", ErrInvalidRequest)
	}
	if _, exists := v.messages[msg.MessageID]; exists {
		return fmt.Errorf("%w: %q", ErrMessageExists, msg.MessageID)
	}
	if msg.Envelope != EnvelopeMultipartSigned && msg.Envelope != EnvelopePkcs7Mime {
		return fmt.Errorf("%w: %q", ErrUnsupportedEnvelope, msg.Envelope)
	}
	if msg.Depth > v.cfg.MaxDepth {
		return fmt.Errorf("%w: depth %d exceeds max depth %d", ErrBudgetExceeded, msg.Depth, v.cfg.MaxDepth)
	}

	seenPartIDs := make(map[string]struct{})
	checkPart := func(part MailPart) error {
		if len(part.Body) > v.cfg.MaxPartBytes {
			return fmt.Errorf("%w: part %q has %d bytes, limit is %d", ErrBudgetExceeded, part.PartID, len(part.Body), v.cfg.MaxPartBytes)
		}
		if part.PartID != "" {
			if _, duplicate := seenPartIDs[part.PartID]; duplicate {
				return fmt.Errorf("%w: duplicate part id %q", ErrInvalidRequest, part.PartID)
			}
			seenPartIDs[part.PartID] = struct{}{}
		}
		return nil
	}

	if msg.Envelope == EnvelopeMultipartSigned {
		if 1+len(msg.Attachments) > v.cfg.MaxParts {
			return fmt.Errorf("%w: message %q has %d parts, limit is %d", ErrBudgetExceeded, msg.MessageID, 1+len(msg.Attachments), v.cfg.MaxParts)
		}
		if err := checkPart(msg.SignedPart); err != nil {
			return err
		}
		for index := range msg.Attachments {
			if err := checkPart(msg.Attachments[index]); err != nil {
				return err
			}
		}
	} else {
		if msg.Opaque == nil {
			return fmt.Errorf("%w: opaque message %q has no encapsulated part", ErrInvalidRequest, msg.MessageID)
		}
		if 1 > v.cfg.MaxParts {
			return fmt.Errorf("%w: opaque message %q exceeds part limit %d", ErrBudgetExceeded, msg.MessageID, v.cfg.MaxParts)
		}
		if len(msg.Opaque.EnclosedBody) > v.cfg.MaxPartBytes {
			return fmt.Errorf("%w: opaque part has %d bytes, limit is %d", ErrBudgetExceeded, len(msg.Opaque.EnclosedBody), v.cfg.MaxPartBytes)
		}
	}

	v.messages[msg.MessageID] = cloneMessage(msg)
	return nil
}

// Message returns a defensive copy of one registered message.
func (v *SmimeSignatureVerify) Message(messageID string) (SignedMessage, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	msg, exists := v.messages[messageID]
	if !exists {
		return SignedMessage{}, fmt.Errorf("%w: %q", ErrMessageNotFound, messageID)
	}
	return cloneMessage(msg), nil
}

// RefreshStatus installs a new certificate status snapshot and invalidates the cache.
func (v *SmimeSignatureVerify) RefreshStatus(snapshot StatusSnapshot) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if snapshot.Generation <= v.status.Generation {
		return fmt.Errorf("%w: generation %d must be greater than %d", ErrStatusOrder, snapshot.Generation, v.status.Generation)
	}
	v.status = cloneStatusSnapshot(snapshot)
	v.cache = make(map[string]VerifyResult)
	return nil
}

// StatusGeneration returns the generation of the installed status snapshot.
func (v *SmimeSignatureVerify) StatusGeneration() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.status.Generation
}

// Verify verifies one registered message end to end.
func (v *SmimeSignatureVerify) Verify(messageID string) (VerifyResult, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.verifyLocked(messageID, nil)
}

// VerifyWithTrace verifies one message and returns the ordered verification trace.
func (v *SmimeSignatureVerify) VerifyWithTrace(messageID string) (VerifyResult, VerificationTrace, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	trace := VerificationTrace{Steps: make([]TraceStep, 0, 12)}
	result, err := v.verifyLocked(messageID, &trace)
	return result, trace, err
}

// CachedResult returns the cached verification result of one message.
func (v *SmimeSignatureVerify) CachedResult(messageID string) (VerifyResult, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	result, exists := v.cache[messageID]
	if !exists {
		return VerifyResult{}, false
	}
	result.Cached = true
	return result, true
}

// InvalidateCache drops every cached verification result.
func (v *SmimeSignatureVerify) InvalidateCache() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	dropped := len(v.cache)
	v.cache = make(map[string]VerifyResult)
	return dropped
}

// Stats reports message, certificate and verification counters.
func (v *SmimeSignatureVerify) Stats() VerifyStats {
	v.mu.Lock()
	defer v.mu.Unlock()
	return VerifyStats{
		Messages:     len(v.messages),
		Certificates: len(v.certificates),
		Verified:     v.verified,
		Rejected:     v.rejected,
		Cached:       len(v.cache),
		Generation:   v.status.Generation,
	}
}

// Snapshot exports messages, certificates, status snapshot and counters.
func (v *SmimeSignatureVerify) Snapshot() ([]byte, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	snapshot := persistedSnapshot{
		Version:      snapshotVersion,
		Config:       v.cfg,
		Tick:         v.tick,
		Certificates: v.certificates,
		Messages:     v.messages,
		Status:       v.status,
		Cache:        v.cache,
		Verified:     v.verified,
		Rejected:     v.rejected,
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore replaces the whole verifier state from a snapshot. A bad snapshot leaves current state untouched.
func (v *SmimeSignatureVerify) Restore(data []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	var snapshot persistedSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if snapshot.Version != snapshotVersion ||
		snapshot.Certificates == nil || snapshot.Messages == nil || snapshot.Cache == nil {
		return fmt.Errorf("%w: unsupported or incomplete snapshot", ErrBadSnapshot)
	}

	certificates := make(map[string]Certificate, len(snapshot.Certificates))
	for digest, cert := range snapshot.Certificates {
		certificates[digest] = cert
	}
	messages := make(map[string]SignedMessage, len(snapshot.Messages))
	for messageID, message := range snapshot.Messages {
		messages[messageID] = cloneMessage(message)
	}
	cache := make(map[string]VerifyResult, len(snapshot.Cache))
	for messageID, result := range snapshot.Cache {
		result.Cached = false
		cache[messageID] = result
	}

	v.cfg = snapshot.Config
	v.tick = snapshot.Tick
	v.certificates = certificates
	v.messages = messages
	v.status = cloneStatusSnapshot(snapshot.Status)
	v.cache = cache
	v.verified = snapshot.Verified
	v.rejected = snapshot.Rejected
	return nil
}

func (v *SmimeSignatureVerify) freshStatusLocked() bool {
	return v.status.Generation != 0 && v.tick <= v.status.ExpiresAt
}

func (v *SmimeSignatureVerify) statusEntry(digest string) (CertificateStatus, bool) {
	for _, entry := range v.status.Entries {
		if entry.Digest == digest {
			return entry, true
		}
	}
	return CertificateStatus{}, false
}

func (v *SmimeSignatureVerify) verifyLocked(messageID string, trace *VerificationTrace) (result VerifyResult, err error) {
	defer func() {
		if err != nil {
			v.rejected++
		}
	}()

	addTraceStep(trace, TraceStep{Step: "lookup_message", Detail: messageID, At: v.tick})
	message, exists := v.messages[messageID]
	if !exists {
		return VerifyResult{}, fmt.Errorf("%w: %q", ErrMessageNotFound, messageID)
	}

	if cached, ok := v.cache[messageID]; ok &&
		cached.StatusGeneration == v.status.Generation && v.freshStatusLocked() {
		if trace != nil {
			trace.CacheHit = true
			addTraceStep(trace, TraceStep{
				Step:       "cache_hit",
				At:         v.tick,
				Generation: v.status.Generation,
				CacheHit:   true,
			})
		}
		cached.Cached = true
		v.verified++
		return cached, nil
	}
	addTraceStep(trace, TraceStep{Step: "cache_miss"})

	partCount, maxPartBytes := scanMessageInventory(message)
	if trace != nil {
		trace.PartsScanned = partCount
		trace.MaxPartBytes = maxPartBytes
	}
	addTraceStep(trace, TraceStep{Step: "scan_parts", Parts: partCount, Bytes: maxPartBytes})
	addTraceStep(trace, TraceStep{
		Step:       "check_status_snapshot",
		Detail:     fmt.Sprintf("expires_at=%d", v.status.ExpiresAt),
		At:         v.tick,
		Generation: v.status.Generation,
	})
	if !v.freshStatusLocked() {
		return VerifyResult{}, fmt.Errorf("%w: generation=%d expires_at=%d current_tick=%d", ErrStatusStale, v.status.Generation, v.status.ExpiresAt, v.tick)
	}

	if err := checkEnvelopeDeclarations(message); err != nil {
		addTraceStep(trace, TraceStep{Step: "envelope_mismatch", Detail: err.Error()})
		return VerifyResult{}, err
	}
	addTraceStep(trace, TraceStep{Step: "envelope_declarations_match"})

	if message.Envelope == EnvelopeMultipartSigned {
		uncoveredCount, coverageErr := ensureFullCoverage(message)
		if coverageErr != nil {
			addTraceStep(trace, TraceStep{Step: "coverage_failed", Detail: coverageErr.Error(), Parts: uncoveredCount})
			return VerifyResult{}, coverageErr
		}
		addTraceStep(trace, TraceStep{
			Step:   "coverage_complete",
			Detail: fmt.Sprintf("attachments=%d", len(message.Attachments)),
			Parts:  len(message.Signature.CoveredParts),
		})
	} else {
		addTraceStep(trace, TraceStep{Step: "coverage_complete", Detail: "attachments=0"})
	}

	digest, hashedBytes, err := computeMessageDigest(message)
	if err != nil {
		return VerifyResult{}, err
	}
	if trace != nil {
		trace.HashedBytes = hashedBytes
	}
	addTraceStep(trace, TraceStep{Step: "digest_computed", Bytes: hashedBytes})
	if digest != message.Signature.SignedDigest {
		addTraceStep(trace, TraceStep{
			Step:   "digest_failed",
			Detail: fmt.Sprintf("expected %s, computed %s", message.Signature.SignedDigest, digest),
		})
		return VerifyResult{}, fmt.Errorf("%w: expected %s, computed %s", ErrSignatureMismatch, message.Signature.SignedDigest, digest)
	}
	addTraceStep(trace, TraceStep{Step: "digest_verified"})

	if v.cfg.RequireTimestamp && !message.Signature.TimestampPresent {
		err := fmt.Errorf("%w: message %q has no signature timestamp", ErrTimestampRequired, messageID)
		addTraceStep(trace, TraceStep{Step: "timestamp_policy_failed", Detail: err.Error(), At: message.Signature.SignedAt})
		return VerifyResult{}, err
	}

	cert, exists := v.certificates[message.Signature.SignerCertificate]
	if !exists {
		err := fmt.Errorf("%w: %q", ErrCertificateUnknown, message.Signature.SignerCertificate)
		addTraceStep(trace, TraceStep{Step: "certificate_policy_failed", Detail: err.Error(), At: message.Signature.SignedAt})
		return VerifyResult{}, err
	}
	if err := checkCertificatePolicy(message, cert, v.cfg, v.tick); err != nil {
		addTraceStep(trace, TraceStep{Step: "certificate_policy_failed", Detail: err.Error(), At: message.Signature.SignedAt})
		return VerifyResult{}, err
	}
	addTraceStep(trace, TraceStep{Step: "certificate_policy_ok", Detail: cert.Subject})

	status, statusKnown := v.statusEntry(cert.Digest)
	if !statusKnown || !status.Known {
		err := fmt.Errorf("%w: certificate status for %q is unavailable", ErrStatusStale, cert.Digest)
		addTraceStep(trace, TraceStep{Step: "certificate_status_unavailable", Detail: err.Error(), At: message.Signature.SignedAt})
		return VerifyResult{}, err
	}

	certificateStatus := CertificateValidAtSigning
	if status.RevokedAt != 0 {
		if status.RevokedAt <= message.Signature.SignedAt {
			detail := fmt.Sprintf("certificate %s was revoked at %d before signing at %d", cert.Digest, status.RevokedAt, message.Signature.SignedAt)
			err := fmt.Errorf("%w: %s", ErrCertificateRevoked, detail)
			addTraceStep(trace, TraceStep{Step: "certificate_status_rejected", Detail: err.Error(), At: message.Signature.SignedAt})
			return VerifyResult{}, err
		}
		certificateStatus = CertificateRevokedAfterSigning
	}
	addTraceStep(trace, TraceStep{Step: "certificate_time_status", Detail: certificateStatus, At: message.Signature.SignedAt})

	result = VerifyResult{
		MessageID:         message.MessageID,
		Status:            StatusVerified,
		Signer:            cert.Subject,
		SignedAt:          message.Signature.SignedAt,
		CertificateStatus: certificateStatus,
		Depth:             message.Depth,
		Cached:            false,
		EvaluatedAt:       v.tick,
		StatusGeneration:  v.status.Generation,
	}
	v.cache[messageID] = result
	v.verified++
	return result, nil
}

func addTraceStep(trace *VerificationTrace, step TraceStep) {
	if trace != nil {
		trace.Steps = append(trace.Steps, step)
	}
}

func scanMessageInventory(message SignedMessage) (int, int) {
	partCount := 0
	maxPartBytes := 0
	inspect := func(body []byte) {
		partCount++
		if len(body) > maxPartBytes {
			maxPartBytes = len(body)
		}
	}

	switch message.Envelope {
	case EnvelopeMultipartSigned:
		inspect(message.SignedPart.Body)
		for index := range message.Attachments {
			inspect(message.Attachments[index].Body)
		}
	case EnvelopePkcs7Mime:
		if message.Opaque != nil {
			inspect(message.Opaque.EnclosedBody)
		}
	}
	return partCount, maxPartBytes
}

func checkEnvelopeDeclarations(message SignedMessage) error {
	signature := message.Signature
	switch message.Envelope {
	case EnvelopeMultipartSigned:
		if signature.DeclaredBoundary != message.Boundary {
			return fmt.Errorf("%w: boundary declaration %q does not match message boundary %q", ErrEnvelopeMismatch, signature.DeclaredBoundary, message.Boundary)
		}
		if signature.DeclaredContentType != message.SignedPart.ContentType {
			return fmt.Errorf("%w: content type declaration %q does not match signed part content type %q", ErrEnvelopeMismatch, signature.DeclaredContentType, message.SignedPart.ContentType)
		}
		if signature.DeclaredEncoding != message.SignedPart.TransferEncoding {
			return fmt.Errorf("%w: encoding declaration %q does not match %q", ErrEnvelopeMismatch, signature.DeclaredEncoding, message.SignedPart.TransferEncoding)
		}
		return nil
	case EnvelopePkcs7Mime:
		if message.Opaque == nil {
			return fmt.Errorf("%w: opaque encapsulated part is missing", ErrEnvelopeMismatch)
		}
		if signature.DeclaredBoundary != message.Boundary {
			return fmt.Errorf("%w: boundary declaration %q does not match message boundary %q", ErrEnvelopeMismatch, signature.DeclaredBoundary, message.Boundary)
		}
		if signature.DeclaredContentType != message.Opaque.InnerContentType {
			return fmt.Errorf("%w: content type declaration %q does not match inner content type %q", ErrEnvelopeMismatch, signature.DeclaredContentType, message.Opaque.InnerContentType)
		}
		if signature.DeclaredEncoding != message.Opaque.InnerEncoding {
			return fmt.Errorf("%w: encoding declaration %q does not match %q", ErrEnvelopeMismatch, signature.DeclaredEncoding, message.Opaque.InnerEncoding)
		}
		return nil
	default:
		return fmt.Errorf("%w: %q", ErrUnsupportedEnvelope, message.Envelope)
	}
}

func ensureFullCoverage(message SignedMessage) (int, error) {
	covered := make(map[string]struct{}, len(message.Signature.CoveredParts))
	for _, partID := range message.Signature.CoveredParts {
		covered[partID] = struct{}{}
	}

	var uncovered []string
	for _, attachment := range message.Attachments {
		if _, ok := covered[attachment.PartID]; !ok {
			uncovered = append(uncovered, attachment.PartID)
		}
	}
	if len(uncovered) > 0 {
		return len(uncovered), fmt.Errorf("%w: attachment %q is not listed in CoveredParts", ErrUncoveredAttachment, uncovered[0])
	}
	return 0, nil
}

func computeMessageDigest(message SignedMessage) (string, int, error) {
	signature := message.Signature
	if message.Envelope == EnvelopePkcs7Mime {
		if message.Opaque == nil {
			return "", 0, fmt.Errorf("%w: opaque encapsulated part is missing", ErrEnvelopeMismatch)
		}
		canonical, err := Canonicalize(signature.Canonicalization, message.Opaque.EnclosedBody)
		if err != nil {
			return "", 0, err
		}
		return SignatureDigest(canonical), len(canonical), nil
	}

	signedCanonical, err := Canonicalize(signature.Canonicalization, message.SignedPart.Body)
	if err != nil {
		return "", 0, err
	}
	coveredCanonical := make([][]byte, 0, len(signature.CoveredParts))
	hashedBytes := len(signedCanonical)
	for _, partID := range signature.CoveredParts {
		attachment, found := findAttachment(message.Attachments, partID)
		if !found {
			return "", 0, fmt.Errorf("%w: covered part %q is not registered", ErrInvalidRequest, partID)
		}
		canonical, err := Canonicalize(signature.Canonicalization, attachment.Body)
		if err != nil {
			return "", 0, err
		}
		coveredCanonical = append(coveredCanonical, canonical)
		hashedBytes += 1 + len(canonical)
	}
	return SignatureDigest(signedCanonical, coveredCanonical...), hashedBytes, nil
}

func findAttachment(attachments []MailPart, partID string) (MailPart, bool) {
	for _, attachment := range attachments {
		if attachment.PartID == partID {
			return attachment, true
		}
	}
	return MailPart{}, false
}

func checkCertificatePolicy(message SignedMessage, cert Certificate, cfg VerifyConfig, currentTick int64) error {
	signedAt := message.Signature.SignedAt
	if cert.Purpose != "emailProtection" {
		return fmt.Errorf("%w: certificate %q purpose is %q", ErrPurposeMismatch, cert.Digest, cert.Purpose)
	}
	if !cert.ChainComplete {
		return fmt.Errorf("%w: certificate %q chain is incomplete", ErrChainIncomplete, cert.Digest)
	}
	if cert.ChainLength > cfg.MaxChainLength {
		return fmt.Errorf("%w: chain length %d exceeds max %d", ErrBudgetExceeded, cert.ChainLength, cfg.MaxChainLength)
	}
	if cert.Subject != message.From {
		return fmt.Errorf("%w: certificate subject %q does not match sender %q", ErrSignerMismatch, cert.Subject, message.From)
	}
	if signedAt < cert.NotBefore || signedAt > cert.NotAfter {
		return fmt.Errorf("%w: signed at %d outside [%d,%d]", ErrCertificateInvalid, signedAt, cert.NotBefore, cert.NotAfter)
	}
	if signedAt > currentTick {
		return fmt.Errorf("%w: signature time %d is after current tick %d", ErrInvalidRequest, signedAt, currentTick)
	}
	return nil
}

func cloneBytes(body []byte) []byte {
	if body == nil {
		return nil
	}
	cloned := make([]byte, len(body))
	copy(cloned, body)
	return cloned
}

func cloneMailPart(part MailPart) MailPart {
	part.Body = cloneBytes(part.Body)
	return part
}

func cloneOpaquePart(part *OpaquePart) *OpaquePart {
	if part == nil {
		return nil
	}
	cloned := *part
	cloned.EnclosedBody = cloneBytes(part.EnclosedBody)
	return &cloned
}

func cloneStatusSnapshot(snapshot StatusSnapshot) StatusSnapshot {
	cloned := snapshot
	cloned.Entries = append([]CertificateStatus(nil), snapshot.Entries...)
	return cloned
}

func cloneMessage(message SignedMessage) SignedMessage {
	cloned := message
	cloned.SignedPart = cloneMailPart(message.SignedPart)
	if message.Attachments != nil {
		cloned.Attachments = make([]MailPart, len(message.Attachments))
		for index := range message.Attachments {
			cloned.Attachments[index] = cloneMailPart(message.Attachments[index])
		}
	}
	cloned.Opaque = cloneOpaquePart(message.Opaque)
	if message.Signature.CoveredParts != nil {
		cloned.Signature.CoveredParts = append([]string(nil), message.Signature.CoveredParts...)
	}
	return cloned
}
