package task

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
)

const (
	cmpSnapshotMagic   = "gsb-batch67-go-safety-auth-09-cmp-enrollment"
	cmpSnapshotVersion = 1

	cmpReasonExpired         = "expired"
	cmpReasonNonceReuse      = "sender_nonce_reused"
	cmpReasonHeaderFailed    = "protected_header_failed"
	cmpReasonConfirmMismatch = "certificate_confirmation_mismatch"
	cmpHeaderDomain          = "gsb/batch67-go-safety-auth-09/cmp-protected-header/v1"
	cmpHeaderPrefix          = "cmp-hmac-sha256-v1:"
	cmpCertificateDomain     = "gsb/batch67-go-safety-auth-09/cmp-certificate-digest/v1"
	cmpDefaultNonceWindow    = 4096
	cmpDefaultOpenLimit      = 4096
	cmpDefaultPollBudget     = 64
	cmpDefaultTransactionTTL = 1000
)

// Errors reported while running certificate enrollment transactions.
var (
	ErrInvalidRequest        = errorsNew("invalid request")
	ErrProtectionFailed      = errorsNew("protected header check failed")
	ErrNonceReuse            = errorsNew("sender nonce reused")
	ErrTransactionConflict   = errorsNew("transaction identifier conflict")
	ErrTransactionUnknown    = errorsNew("transaction unknown")
	ErrTransactionTerminated = errorsNew("transaction terminated")
	ErrTransactionExpired    = errorsNew("transaction expired")
	ErrConfirmationMismatch  = errorsNew("certificate confirmation mismatch")
	ErrInvalidState          = errorsNew("transaction state does not allow this operation")
	ErrPollBudgetExceeded    = errorsNew("poll budget exceeded")
	ErrBudgetExceeded        = errorsNew("budget exceeded")
	ErrBadSnapshot           = errorsNew("malformed snapshot")
)

func errorsNew(message string) error { return fmt.Errorf("%s", message) }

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

type cmpNonceRecord struct {
	Value         string `json:"value"`
	TransactionID string `json:"transaction_id"`
	Sequence      uint64 `json:"sequence"`
	SeenAt        int64  `json:"seen_at"`
}

type cmpTombstoneQueueEntry struct {
	TransactionID string `json:"transaction_id"`
	ExpiresAt     int64  `json:"expires_at"`
}

type cmpSnapshotData struct {
	Magic            string                   `json:"magic"`
	Version          int                      `json:"version"`
	Clock            int64                    `json:"clock"`
	Transactions     []EnrollmentTransaction  `json:"transactions"`
	Tombstones       []EnrollmentTransaction  `json:"tombstones"`
	Certificates     []IssuedCertificate      `json:"certificates"`
	Nonces           []cmpNonceRecord         `json:"nonces"`
	TombstoneQueue   []cmpTombstoneQueueEntry `json:"tombstone_queue"`
	NonceSequence    uint64                   `json:"nonce_sequence"`
	CompletedCount   int                      `json:"completed_count"`
	TerminatedCount  int                      `json:"terminated_count"`
	CertificateCount int                      `json:"certificate_count"`
	PollCount        int                      `json:"poll_count"`
}

// CmpEnrollmentTransaction owns enrollment transactions, the nonce replay
// window, issued certificates and terminated identifiers.
//
// Every public operation takes the same mutex and performs validation,
// expiry, replay-window and state transitions as one linearizable critical
// section. There are no background goroutines, so shutdown cannot leave
// worker state or locks behind.
type CmpEnrollmentTransaction struct {
	cfg CmpConfig

	mu sync.Mutex

	clock int64

	transactions   map[string]EnrollmentTransaction
	tombstones     map[string]EnrollmentTransaction
	certificates   map[string]IssuedCertificate
	openIDs        map[string]struct{}
	nonces         map[string]cmpNonceRecord
	nonceOrder     []string
	nonceSeq       uint64
	tombstoneQueue []cmpTombstoneQueueEntry

	completedCount   int
	terminatedCount  int
	certificateCount int
	pollCount        int
}

// NewCmpEnrollmentTransaction builds an empty enrollment service.
func NewCmpEnrollmentTransaction(cfg CmpConfig) *CmpEnrollmentTransaction {
	return &CmpEnrollmentTransaction{
		cfg:            normalizeCmpConfig(cfg),
		transactions:   make(map[string]EnrollmentTransaction),
		tombstones:     make(map[string]EnrollmentTransaction),
		certificates:   make(map[string]IssuedCertificate),
		openIDs:        make(map[string]struct{}),
		nonces:         make(map[string]cmpNonceRecord),
		nonceOrder:     make([]string, 0),
		tombstoneQueue: make([]cmpTombstoneQueueEntry, 0),
	}
}

func normalizeCmpConfig(cfg CmpConfig) CmpConfig {
	if cfg.TransactionTTL <= 0 {
		cfg.TransactionTTL = cmpDefaultTransactionTTL
	}
	if cfg.NonceWindow <= 0 {
		cfg.NonceWindow = cmpDefaultNonceWindow
	}
	if cfg.MaxOpenTransactions <= 0 {
		cfg.MaxOpenTransactions = cmpDefaultOpenLimit
	}
	if cfg.TombstoneRetention < 0 {
		cfg.TombstoneRetention = 0
	}
	if cfg.MaxPolls <= 0 {
		cfg.MaxPolls = cmpDefaultPollBudget
	}
	return cfg
}

// Config returns the enrollment configuration.
func (s *CmpEnrollmentTransaction) Config() CmpConfig {
	return s.cfg
}

// SetTick moves the logical clock forward. Moving it backwards is rejected.
func (s *CmpEnrollmentTransaction) SetTick(tick int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if tick < s.clock {
		return ErrInvalidRequest
	}
	s.clock = tick
	s.sweepLocked(tick)
	return nil
}

// Tick returns the current logical clock.
func (s *CmpEnrollmentTransaction) Tick() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clock
}

// ProtectedHeader derives the protected header expected for one transaction
// identifier and sender nonce. The value is deterministic so snapshots and
// restarted services validate the same client request.
func (s *CmpEnrollmentTransaction) ProtectedHeader(transactionID, nonce string) string {
	mac := hmac.New(sha256.New, []byte(cmpHeaderDomain))
	writeDomainField(mac, transactionID)
	writeDomainField(mac, nonce)
	return cmpHeaderPrefix + hex.EncodeToString(mac.Sum(nil))
}

func writeDomainField(w interface{ Write([]byte) (int, error) }, value string) {
	_, _ = w.Write([]byte(value))
	_, _ = w.Write([]byte{0})
}

func headerMatches(expected, actual string) bool {
	return hmac.Equal([]byte(expected), []byte(actual))
}

func validRequestValue(value string) bool {
	return strings.TrimSpace(value) != ""
}

func validateSubmitRequest(req EnrollmentRequest) error {
	if !validRequestValue(req.TransactionID) ||
		!validRequestValue(req.SenderNonce) ||
		!validRequestValue(req.RequestDigest) ||
		!validRequestValue(req.Subject) {
		return ErrInvalidRequest
	}
	return nil
}

func validatePollRequest(req PollRequest) error {
	if !validRequestValue(req.TransactionID) || !validRequestValue(req.SenderNonce) {
		return ErrInvalidRequest
	}
	return nil
}

func validateConfirmRequest(req ConfirmRequest) error {
	if !validRequestValue(req.TransactionID) ||
		!validRequestValue(req.SenderNonce) ||
		!validRequestValue(req.CertificateDigest) {
		return ErrInvalidRequest
	}
	return nil
}

func addSaturatingInt64(left, right int64) int64 {
	if right > 0 && left > math.MaxInt64-right {
		return math.MaxInt64
	}
	if right < 0 && left < math.MinInt64-right {
		return math.MinInt64
	}
	return left + right
}

func certificateDigest(transactionID, nonce, requestDigest, subject string, issuedAt, expiresAt int64) string {
	hash := sha256.New()
	writeDomainField(hash, cmpCertificateDomain)
	writeDomainField(hash, transactionID)
	writeDomainField(hash, nonce)
	writeDomainField(hash, requestDigest)
	writeDomainField(hash, subject)
	fmt.Fprintf(hash, "%d\x00%d", issuedAt, expiresAt)
	return hex.EncodeToString(hash.Sum(nil))
}

func validTransactionState(state TransactionState) bool {
	switch state {
	case TransactionAwaitingConfirmation, TransactionCompleted, TransactionTerminated:
		return true
	default:
		return false
	}
}

// Submit accepts one enrollment request and issues at most one certificate.
func (s *CmpEnrollmentTransaction) Submit(req EnrollmentRequest) (SubmitOutcome, error) {
	if err := validateSubmitRequest(req); err != nil {
		return SubmitOutcome{}, err
	}

	expectedHeader := s.ProtectedHeader(req.TransactionID, req.SenderNonce)
	if !headerMatches(expectedHeader, req.ProtectedHeader) {
		s.mu.Lock()
		s.sweepLocked(s.clock)
		s.protectionFailureLocked(req.TransactionID)
		s.mu.Unlock()
		return SubmitOutcome{}, ErrProtectionFailed
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.clock
	s.sweepLocked(now)

	if existing, ok := s.transactions[req.TransactionID]; ok {
		return s.replaySubmitLocked(existing, req)
	}

	if s.nonceSeenLocked(req.SenderNonce) {
		return SubmitOutcome{}, ErrNonceReuse
	}

	if s.cfg.MaxOpenTransactions > 0 && len(s.openIDs) >= s.cfg.MaxOpenTransactions {
		return SubmitOutcome{}, ErrBudgetExceeded
	}

	issuedAt := now
	expiresAt := addSaturatingInt64(issuedAt, s.cfg.TransactionTTL)
	digest := certificateDigest(
		req.TransactionID, req.SenderNonce, req.RequestDigest, req.Subject, issuedAt, expiresAt,
	)
	transaction := EnrollmentTransaction{
		TransactionID:     req.TransactionID,
		State:             TransactionAwaitingConfirmation,
		RequestDigest:     req.RequestDigest,
		Subject:           req.Subject,
		IssuedCertificate: digest,
		IssuedAt:          issuedAt,
		ExpiresAt:         expiresAt,
	}

	s.transactions[req.TransactionID] = transaction
	s.openIDs[req.TransactionID] = struct{}{}
	s.certificates[req.TransactionID] = IssuedCertificate{
		Digest:        digest,
		Subject:       req.Subject,
		TransactionID: req.TransactionID,
		Usable:        false,
	}
	s.certificateCount++
	s.rememberNonceLocked(req.SenderNonce, req.TransactionID)

	return SubmitOutcome{Transaction: cloneTransaction(transaction), Created: true}, nil
}

func (s *CmpEnrollmentTransaction) replaySubmitLocked(tx EnrollmentTransaction, req EnrollmentRequest) (SubmitOutcome, error) {
	if tx.RequestDigest != req.RequestDigest || tx.Subject != req.Subject {
		return SubmitOutcome{}, ErrTransactionConflict
	}
	if tx.State == TransactionTerminated &&
		s.cfg.TombstoneRetention > 0 &&
		s.clock-tx.TerminatedAt > s.cfg.TombstoneRetention {
		return SubmitOutcome{}, ErrTransactionTerminated
	}
	return SubmitOutcome{Transaction: cloneTransaction(tx), Created: false}, nil
}

// Poll returns the current state of one transaction after checking the poll
// request.
func (s *CmpEnrollmentTransaction) Poll(req PollRequest) (EnrollmentTransaction, error) {
	if err := validatePollRequest(req); err != nil {
		return EnrollmentTransaction{}, err
	}

	expectedHeader := s.ProtectedHeader(req.TransactionID, req.SenderNonce)
	if !headerMatches(expectedHeader, req.ProtectedHeader) {
		s.mu.Lock()
		s.sweepLocked(s.clock)
		s.protectionFailureLocked(req.TransactionID)
		s.mu.Unlock()
		return EnrollmentTransaction{}, ErrProtectionFailed
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.clock
	s.sweepLocked(now)

	transaction, ok := s.transactions[req.TransactionID]
	if !ok {
		return EnrollmentTransaction{}, ErrTransactionUnknown
	}

	if transaction.State == TransactionTerminated {
		if transaction.Reason == cmpReasonExpired {
			return cloneTransaction(transaction), ErrTransactionExpired
		}
		return cloneTransaction(transaction), ErrTransactionTerminated
	}
	if transaction.State != TransactionAwaitingConfirmation && transaction.State != TransactionCompleted {
		return cloneTransaction(transaction), ErrInvalidState
	}

	if s.nonceSeenLocked(req.SenderNonce) {
		terminated := s.markTerminatedLocked(req.TransactionID, cmpReasonNonceReuse, now)
		return cloneTransaction(terminated), ErrNonceReuse
	}

	if s.cfg.MaxPolls > 0 && transaction.Polls >= s.cfg.MaxPolls {
		return cloneTransaction(transaction), ErrPollBudgetExceeded
	}

	transaction.Polls++
	s.transactions[req.TransactionID] = transaction
	s.pollCount++
	s.rememberNonceLocked(req.SenderNonce, req.TransactionID)

	return cloneTransaction(transaction), nil
}

// Confirm confirms the certificate issued by one transaction.
func (s *CmpEnrollmentTransaction) Confirm(req ConfirmRequest) (EnrollmentTransaction, error) {
	if err := validateConfirmRequest(req); err != nil {
		return EnrollmentTransaction{}, err
	}

	expectedHeader := s.ProtectedHeader(req.TransactionID, req.SenderNonce)
	if !headerMatches(expectedHeader, req.ProtectedHeader) {
		s.mu.Lock()
		s.sweepLocked(s.clock)
		s.protectionFailureLocked(req.TransactionID)
		s.mu.Unlock()
		return EnrollmentTransaction{}, ErrProtectionFailed
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.clock
	s.sweepLocked(now)

	transaction, ok := s.transactions[req.TransactionID]
	if !ok {
		return EnrollmentTransaction{}, ErrTransactionUnknown
	}
	if transaction.State == TransactionCompleted {
		return cloneTransaction(transaction), ErrInvalidState
	}
	if transaction.State == TransactionTerminated {
		return cloneTransaction(transaction), ErrTransactionTerminated
	}

	if s.nonceSeenLocked(req.SenderNonce) {
		terminated := s.markTerminatedLocked(req.TransactionID, cmpReasonNonceReuse, now)
		return cloneTransaction(terminated), ErrNonceReuse
	}

	if req.CertificateDigest != transaction.IssuedCertificate {
		s.rememberNonceLocked(req.SenderNonce, req.TransactionID)
		terminated := s.markTerminatedLocked(req.TransactionID, cmpReasonConfirmMismatch, now)
		return cloneTransaction(terminated), ErrConfirmationMismatch
	}

	transaction.State = TransactionCompleted
	transaction.Reason = ""
	s.transactions[req.TransactionID] = transaction
	delete(s.openIDs, req.TransactionID)

	if certificate, ok := s.certificates[req.TransactionID]; ok {
		certificate.Usable = true
		s.certificates[req.TransactionID] = certificate
	}
	s.completedCount++
	s.rememberNonceLocked(req.SenderNonce, req.TransactionID)

	return cloneTransaction(transaction), nil
}

// Transaction returns one stored transaction.
func (s *CmpEnrollmentTransaction) Transaction(transactionID string) (EnrollmentTransaction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.sweepLocked(s.clock)
	transaction, ok := s.transactions[transactionID]
	if !ok {
		return EnrollmentTransaction{}, ErrTransactionUnknown
	}
	return cloneTransaction(transaction), nil
}

// Certificate returns the certificate issued by one transaction.
func (s *CmpEnrollmentTransaction) Certificate(transactionID string) (IssuedCertificate, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	certificate, ok := s.certificates[transactionID]
	return certificate, ok
}

// Tombstone returns the terminated state of one transaction identifier.
func (s *CmpEnrollmentTransaction) Tombstone(transactionID string) (EnrollmentTransaction, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.sweepLocked(s.clock)
	tombstone, ok := s.tombstones[transactionID]
	return cloneTransaction(tombstone), ok
}

// Stats reports transaction, tombstone and certificate counters.
func (s *CmpEnrollmentTransaction) Stats() CmpStats {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.sweepLocked(s.clock)
	return CmpStats{
		Open:         len(s.openIDs),
		Completed:    s.completedCount,
		Terminated:   s.terminatedCount,
		Tombstones:   len(s.tombstones),
		Certificates: s.certificateCount,
		Polls:        s.pollCount,
	}
}

func cloneTransaction(tx EnrollmentTransaction) EnrollmentTransaction {
	return tx
}

func (s *CmpEnrollmentTransaction) protectionFailureLocked(transactionID string) {
	s.markTerminatedLocked(transactionID, cmpReasonHeaderFailed, s.clock)
}

// sweepLocked expires unfinished transactions and removes tombstones whose
// retention interval has ended. The caller must hold s.mu.
func (s *CmpEnrollmentTransaction) sweepLocked(now int64) {
	expiredIDs := make([]string, 0)
	for transactionID := range s.openIDs {
		transaction := s.transactions[transactionID]
		if now >= transaction.ExpiresAt {
			expiredIDs = append(expiredIDs, transactionID)
		}
	}
	for _, transactionID := range expiredIDs {
		s.markTerminatedLocked(transactionID, cmpReasonExpired, now)
	}

	if s.cfg.TombstoneRetention > 0 {
		for len(s.tombstoneQueue) > 0 && now > s.tombstoneQueue[0].ExpiresAt {
			entry := s.tombstoneQueue[0]
			s.tombstoneQueue = s.tombstoneQueue[1:]
			delete(s.tombstones, entry.TransactionID)
		}
	}
}

func (s *CmpEnrollmentTransaction) markTerminatedLocked(transactionID, reason string, now int64) EnrollmentTransaction {
	transaction, ok := s.transactions[transactionID]
	if !ok {
		return EnrollmentTransaction{}
	}
	if transaction.State != TransactionAwaitingConfirmation {
		return transaction
	}

	transaction.State = TransactionTerminated
	transaction.TerminatedAt = now
	transaction.Reason = reason
	s.transactions[transactionID] = transaction
	delete(s.openIDs, transactionID)
	s.terminatedCount++

	if certificate, ok := s.certificates[transactionID]; ok {
		certificate.Usable = false
		s.certificates[transactionID] = certificate
	}
	s.tombstones[transactionID] = transaction

	if s.cfg.TombstoneRetention > 0 {
		s.tombstoneQueue = append(s.tombstoneQueue, cmpTombstoneQueueEntry{
			TransactionID: transactionID,
			ExpiresAt:     addSaturatingInt64(now, s.cfg.TombstoneRetention),
		})
	}
	return transaction
}

func (s *CmpEnrollmentTransaction) nonceSeenLocked(nonce string) bool {
	_, ok := s.nonces[nonce]
	return ok
}

// rememberNonceLocked maintains a deterministic FIFO replay window. The
// configured window is a count of retained sender nonces; the oldest entry is
// evicted first once the capacity is exceeded.
func (s *CmpEnrollmentTransaction) rememberNonceLocked(nonce, transactionID string) {
	if nonce == "" {
		return
	}
	if _, exists := s.nonces[nonce]; exists {
		return
	}

	s.nonceSeq++
	record := cmpNonceRecord{
		Value:         nonce,
		TransactionID: transactionID,
		Sequence:      s.nonceSeq,
		SeenAt:        s.clock,
	}
	s.nonces[nonce] = record
	s.nonceOrder = append(s.nonceOrder, nonce)

	limit := s.cfg.NonceWindow
	if limit <= 0 {
		limit = cmpDefaultNonceWindow
	}
	for len(s.nonceOrder) > limit {
		oldest := s.nonceOrder[0]
		s.nonceOrder = s.nonceOrder[1:]
		delete(s.nonces, oldest)
	}
}

// Snapshot exports transactions, nonce window, tombstones and certificates.
func (s *CmpEnrollmentTransaction) Snapshot() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.sweepLocked(s.clock)

	snapshot := cmpSnapshotData{
		Magic:            cmpSnapshotMagic,
		Version:          cmpSnapshotVersion,
		Clock:            s.clock,
		Transactions:     make([]EnrollmentTransaction, 0, len(s.transactions)),
		Tombstones:       make([]EnrollmentTransaction, 0, len(s.tombstones)),
		Certificates:     make([]IssuedCertificate, 0, len(s.certificates)),
		Nonces:           make([]cmpNonceRecord, 0, len(s.nonces)),
		TombstoneQueue:   append([]cmpTombstoneQueueEntry(nil), s.tombstoneQueue...),
		NonceSequence:    s.nonceSeq,
		CompletedCount:   s.completedCount,
		TerminatedCount:  s.terminatedCount,
		CertificateCount: s.certificateCount,
		PollCount:        s.pollCount,
	}

	for _, transaction := range s.transactions {
		snapshot.Transactions = append(snapshot.Transactions, transaction)
	}
	sort.Slice(snapshot.Transactions, func(i, j int) bool {
		return snapshot.Transactions[i].TransactionID < snapshot.Transactions[j].TransactionID
	})

	for _, tombstone := range s.tombstones {
		snapshot.Tombstones = append(snapshot.Tombstones, tombstone)
	}
	sort.Slice(snapshot.Tombstones, func(i, j int) bool {
		return snapshot.Tombstones[i].TransactionID < snapshot.Tombstones[j].TransactionID
	})

	for _, certificate := range s.certificates {
		snapshot.Certificates = append(snapshot.Certificates, certificate)
	}
	sort.Slice(snapshot.Certificates, func(i, j int) bool {
		return snapshot.Certificates[i].TransactionID < snapshot.Certificates[j].TransactionID
	})

	for _, record := range s.nonces {
		snapshot.Nonces = append(snapshot.Nonces, record)
	}
	sort.Slice(snapshot.Nonces, func(i, j int) bool {
		return snapshot.Nonces[i].Sequence < snapshot.Nonces[j].Sequence
	})

	data, err := json.Marshal(snapshot)
	if err != nil {
		return nil, fmt.Errorf("encode enrollment snapshot: %w", err)
	}
	return data, nil
}

// Restore replaces the whole enrollment state from a snapshot. The complete
// payload is decoded and validated before live state is touched, so a bad
// snapshot leaves the current service unchanged.
func (s *CmpEnrollmentTransaction) Restore(data []byte) error {
	var snapshot cmpSnapshotData
	if len(data) == 0 {
		return ErrBadSnapshot
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if snapshot.Magic != cmpSnapshotMagic || snapshot.Version != cmpSnapshotVersion || snapshot.Clock < 0 {
		return ErrBadSnapshot
	}

	transactions := make(map[string]EnrollmentTransaction, len(snapshot.Transactions))
	for _, transaction := range snapshot.Transactions {
		if !validRequestValue(transaction.TransactionID) || !validTransactionState(transaction.State) {
			return ErrBadSnapshot
		}
		if _, exists := transactions[transaction.TransactionID]; exists {
			return ErrBadSnapshot
		}
		transactions[transaction.TransactionID] = transaction
	}

	certificates := make(map[string]IssuedCertificate, len(snapshot.Certificates))
	for _, certificate := range snapshot.Certificates {
		if !validRequestValue(certificate.TransactionID) || !validRequestValue(certificate.Digest) {
			return ErrBadSnapshot
		}
		if _, exists := certificates[certificate.TransactionID]; exists {
			return ErrBadSnapshot
		}
		certificates[certificate.TransactionID] = certificate
	}

	nonces := make(map[string]cmpNonceRecord, len(snapshot.Nonces))
	var maxSequence uint64
	for _, record := range snapshot.Nonces {
		if !validRequestValue(record.Value) || !validRequestValue(record.TransactionID) || record.Sequence == 0 {
			return ErrBadSnapshot
		}
		if _, exists := nonces[record.Value]; exists {
			return ErrBadSnapshot
		}
		nonces[record.Value] = record
		if record.Sequence > maxSequence {
			maxSequence = record.Sequence
		}
	}

	openIDs := make(map[string]struct{})
	for id, transaction := range transactions {
		switch transaction.State {
		case TransactionAwaitingConfirmation:
			openIDs[id] = struct{}{}
		}
	}

	tombstones := make(map[string]EnrollmentTransaction, len(snapshot.Tombstones))
	for _, tombstone := range snapshot.Tombstones {
		if !validRequestValue(tombstone.TransactionID) || tombstone.State != TransactionTerminated {
			return ErrBadSnapshot
		}
		if _, exists := tombstones[tombstone.TransactionID]; exists {
			return ErrBadSnapshot
		}
		transaction, exists := transactions[tombstone.TransactionID]
		if !exists || transaction != tombstone {
			return ErrBadSnapshot
		}
		tombstones[tombstone.TransactionID] = tombstone
	}

	queue := make([]cmpTombstoneQueueEntry, 0, len(snapshot.TombstoneQueue))
	queued := make(map[string]struct{}, len(snapshot.TombstoneQueue))
	for _, entry := range snapshot.TombstoneQueue {
		if !validRequestValue(entry.TransactionID) {
			return ErrBadSnapshot
		}
		tombstone, ok := tombstones[entry.TransactionID]
		if !ok || entry.ExpiresAt < tombstone.TerminatedAt {
			return ErrBadSnapshot
		}
		if _, exists := queued[entry.TransactionID]; exists {
			return ErrBadSnapshot
		}
		queued[entry.TransactionID] = struct{}{}
		queue = append(queue, entry)
	}
	sort.Slice(queue, func(i, j int) bool { return queue[i].ExpiresAt < queue[j].ExpiresAt })

	if snapshot.CompletedCount < 0 || snapshot.TerminatedCount < 0 ||
		snapshot.CertificateCount < 0 || snapshot.PollCount < 0 {
		return ErrBadSnapshot
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.clock = snapshot.Clock
	s.transactions = transactions
	s.tombstones = tombstones
	s.certificates = certificates
	s.openIDs = openIDs
	s.nonces = nonces
	s.nonceSeq = maxSequence
	s.nonceOrder = make([]string, 0, len(snapshot.Nonces))
	for _, record := range snapshot.Nonces {
		s.nonceOrder = append(s.nonceOrder, record.Value)
	}
	sort.Slice(s.nonceOrder, func(i, j int) bool {
		return nonces[s.nonceOrder[i]].Sequence < nonces[s.nonceOrder[j]].Sequence
	})
	if limit := s.cfg.NonceWindow; limit > 0 && len(s.nonceOrder) > limit {
		evicted := s.nonceOrder[:len(s.nonceOrder)-limit]
		s.nonceOrder = s.nonceOrder[len(s.nonceOrder)-limit:]
		for _, value := range evicted {
			delete(s.nonces, value)
		}
	}
	s.tombstoneQueue = queue
	s.completedCount = snapshot.CompletedCount
	s.terminatedCount = snapshot.TerminatedCount
	s.certificateCount = snapshot.CertificateCount
	s.pollCount = snapshot.PollCount
	return nil
}
