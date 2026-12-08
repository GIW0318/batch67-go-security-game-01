package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while running certificate enrollment transactions.
var (
	ErrInvalidRequest        = errors.New("invalid request")
	ErrProtectionFailed      = errors.New("protected header check failed")
	ErrNonceReuse            = errors.New("sender nonce reused")
	ErrTransactionConflict   = errors.New("transaction identifier conflict")
	ErrTransactionUnknown    = errors.New("transaction unknown")
	ErrTransactionTerminated = errors.New("transaction terminated")
	ErrTransactionExpired    = errors.New("transaction expired")
	ErrConfirmationMismatch  = errors.New("certificate confirmation mismatch")
	ErrInvalidState          = errors.New("transaction state does not allow this operation")
	ErrPollBudgetExceeded    = errors.New("poll budget exceeded")
	ErrBudgetExceeded        = errors.New("budget exceeded")
	ErrBadSnapshot           = errors.New("malformed snapshot")
)

// TransactionState is the externally visible state of one enrollment
// transaction.
type TransactionState string

const (
	// TransactionAwaitingConfirmation marks a transaction whose certificate
	// was issued but not yet confirmed.
	TransactionAwaitingConfirmation TransactionState = "awaitingConfirmation"
	// TransactionCompleted marks a transaction whose certificate was
	// confirmed.
	TransactionCompleted TransactionState = "completed"
	// TransactionTerminated marks a transaction that can never complete.
	TransactionTerminated TransactionState = "terminated"
)

// CmpConfig bounds transaction lifetime, nonce window and open transactions.
type CmpConfig struct {
	TransactionTTL      int64
	NonceWindow         int
	MaxOpenTransactions int
	TombstoneRetention  int64
	MaxPolls            int
}

// EnrollmentRequest is one registration request submitted by a terminal.
type EnrollmentRequest struct {
	TransactionID   string
	SenderNonce     string
	ProtectedHeader string
	RequestDigest   string
	Subject         string
}

// PollRequest is one status query submitted by a terminal.
type PollRequest struct {
	TransactionID   string
	SenderNonce     string
	ProtectedHeader string
}

// ConfirmRequest is one certificate confirmation submitted by a terminal.
type ConfirmRequest struct {
	TransactionID     string
	SenderNonce       string
	ProtectedHeader   string
	CertificateDigest string
}

// EnrollmentTransaction is the stored state of one enrollment transaction.
type EnrollmentTransaction struct {
	TransactionID     string
	State             TransactionState
	RequestDigest     string
	Subject           string
	IssuedCertificate string
	IssuedAt          int64
	ExpiresAt         int64
	Polls             int
	TerminatedAt      int64
	Reason            string
}

// IssuedCertificate is the certificate produced by one transaction.
type IssuedCertificate struct {
	Digest        string
	Subject       string
	TransactionID string
	Usable        bool
}

// SubmitOutcome reports whether the submission created the transaction or
// merely returned an existing one.
type SubmitOutcome struct {
	Transaction EnrollmentTransaction
	Created     bool
}

// CmpStats reports transaction, tombstone and certificate counters.
type CmpStats struct {
	Open         int
	Completed    int
	Terminated   int
	Tombstones   int
	Certificates int
	Polls        int
}

// CmpEnrollmentTransaction owns enrollment transactions, the nonce replay
// window, issued certificates and terminated identifiers.
type CmpEnrollmentTransaction struct {
	cfg CmpConfig
}

// NewCmpEnrollmentTransaction builds an empty enrollment service.
func NewCmpEnrollmentTransaction(cfg CmpConfig) *CmpEnrollmentTransaction {
	return &CmpEnrollmentTransaction{cfg: cfg}
}

// Config returns the enrollment configuration.
func (s *CmpEnrollmentTransaction) Config() CmpConfig {
	return s.cfg
}

// SetTick moves the logical clock forward. Moving it backwards is rejected.
func (s *CmpEnrollmentTransaction) SetTick(tick int64) error {
	return errNotImplemented
}

// Tick returns the current logical clock.
func (s *CmpEnrollmentTransaction) Tick() int64 {
	return 0
}

// ProtectedHeader derives the protected header expected for one transaction
// identifier and sender nonce.
func (s *CmpEnrollmentTransaction) ProtectedHeader(transactionID, nonce string) string {
	return ""
}

// Submit accepts one enrollment request and issues at most one certificate.
func (s *CmpEnrollmentTransaction) Submit(req EnrollmentRequest) (SubmitOutcome, error) {
	return SubmitOutcome{}, errNotImplemented
}

// Poll returns the current state of one transaction after checking the poll
// request.
func (s *CmpEnrollmentTransaction) Poll(req PollRequest) (EnrollmentTransaction, error) {
	return EnrollmentTransaction{}, errNotImplemented
}

// Confirm confirms the certificate issued by one transaction.
func (s *CmpEnrollmentTransaction) Confirm(req ConfirmRequest) (EnrollmentTransaction, error) {
	return EnrollmentTransaction{}, errNotImplemented
}

// Transaction returns one stored transaction.
func (s *CmpEnrollmentTransaction) Transaction(transactionID string) (EnrollmentTransaction, error) {
	return EnrollmentTransaction{}, errNotImplemented
}

// Certificate returns the certificate issued by one transaction.
func (s *CmpEnrollmentTransaction) Certificate(transactionID string) (IssuedCertificate, bool) {
	return IssuedCertificate{}, false
}

// Tombstone returns the terminated state of one transaction identifier.
func (s *CmpEnrollmentTransaction) Tombstone(transactionID string) (EnrollmentTransaction, bool) {
	return EnrollmentTransaction{}, false
}

// Stats reports transaction, tombstone and certificate counters.
func (s *CmpEnrollmentTransaction) Stats() CmpStats {
	return CmpStats{}
}

// Snapshot exports transactions, nonce window, tombstones and certificates.
func (s *CmpEnrollmentTransaction) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole enrollment state from a snapshot.
func (s *CmpEnrollmentTransaction) Restore(data []byte) error {
	return errNotImplemented
}
