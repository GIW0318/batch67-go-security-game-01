package task

import "errors"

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

// Verification status values carried by VerifyResult.
const (
	StatusVerified     = "verified"
	StatusUnverifiable = "unverifiable"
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

// SmimeSignatureVerify owns signed messages, signer certificates and the
// certificate status snapshot used to judge signatures.
type SmimeSignatureVerify struct {
	cfg VerifyConfig
}

// NewSmimeSignatureVerify builds an empty verifier.
func NewSmimeSignatureVerify(cfg VerifyConfig) *SmimeSignatureVerify {
	return &SmimeSignatureVerify{cfg: cfg}
}

// Config returns the verification configuration.
func (v *SmimeSignatureVerify) Config() VerifyConfig {
	return v.cfg
}

// Canonicalize converts a MIME body to the declared canonical form.
func Canonicalize(algorithm string, body []byte) ([]byte, error) {
	return nil, errNotImplemented
}

// SignatureDigest computes the digest over the signed body and the covered
// bodies, separated by a zero byte.
func SignatureDigest(signed []byte, covered ...[]byte) string {
	return ""
}

// SetTick moves the logical clock forward. Moving it backwards is rejected.
func (v *SmimeSignatureVerify) SetTick(tick int64) error {
	return errNotImplemented
}

// Tick returns the current logical clock.
func (v *SmimeSignatureVerify) Tick() int64 {
	return 0
}

// AddCertificate registers one signer certificate.
func (v *SmimeSignatureVerify) AddCertificate(cert Certificate) error {
	return errNotImplemented
}

// AddMessage registers one received message.
func (v *SmimeSignatureVerify) AddMessage(msg SignedMessage) error {
	return errNotImplemented
}

// Message returns one registered message.
func (v *SmimeSignatureVerify) Message(messageID string) (SignedMessage, error) {
	return SignedMessage{}, errNotImplemented
}

// RefreshStatus installs a new certificate status snapshot.
func (v *SmimeSignatureVerify) RefreshStatus(snapshot StatusSnapshot) error {
	return errNotImplemented
}

// StatusGeneration returns the generation of the installed status snapshot.
func (v *SmimeSignatureVerify) StatusGeneration() uint64 {
	return 0
}

// Verify verifies one registered message end to end.
func (v *SmimeSignatureVerify) Verify(messageID string) (VerifyResult, error) {
	return VerifyResult{}, errNotImplemented
}

// CachedResult returns the cached verification result of one message.
func (v *SmimeSignatureVerify) CachedResult(messageID string) (VerifyResult, bool) {
	return VerifyResult{}, false
}

// InvalidateCache drops every cached verification result.
func (v *SmimeSignatureVerify) InvalidateCache() int {
	return 0
}

// Stats reports message, certificate and verification counters.
func (v *SmimeSignatureVerify) Stats() VerifyStats {
	return VerifyStats{}
}

// Snapshot exports messages, certificates, status snapshot and counters.
func (v *SmimeSignatureVerify) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole verifier state from a snapshot.
func (v *SmimeSignatureVerify) Restore(data []byte) error {
	return errNotImplemented
}
