package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while authorizing card transactions.
var (
	ErrInvalidRequest       = errors.New("invalid request")
	ErrCardExists           = errors.New("card already registered")
	ErrCardNotFound         = errors.New("card not found")
	ErrKeyGenerationUnknown = errors.New("key generation unknown")
	ErrKeyGenerationRetired = errors.New("key generation retired")
	ErrKeyGenerationExpired = errors.New("key generation expired")
	ErrKeyGenerationOrder   = errors.New("key generation order violated")
	ErrCurrencyMismatch     = errors.New("currency mismatch")
	ErrAtcReplay            = errors.New("application transaction counter did not advance")
	ErrAtcJump              = errors.New("application transaction counter jumped beyond the window")
	ErrCryptogramMismatch   = errors.New("transaction cryptogram mismatch")
	ErrOnlineBudgetExceeded = errors.New("daily online budget exceeded")
	ErrOfflineLimitExceeded = errors.New("offline spend limit exceeded")
	ErrResponseMismatch     = errors.New("response cryptogram mismatch")
	ErrBadSnapshot          = errors.New("malformed snapshot")
)

// EmvConfig bounds the ATC window, daily online attempts and key lifetime.
type EmvConfig struct {
	MaxAtcWindow     int64
	MaxDailyOnline   int
	KeyGenerationTTL int64
}

// CardProfile is the registration form of one payment card.
type CardProfile struct {
	CardID        string
	MasterKey     string
	KeyGeneration string
	Currency      string
	OfflineLimit  int64
}

// CardAuthRecord is the issuer side state of one card.
type CardAuthRecord struct {
	CardID         string
	KeyGeneration  string
	AtcHighWater   int64
	Currency       string
	DailyOnline    int
	OfflineSpent   int64
	CloneSuspected bool
}

// CryptogramRequest is one transaction submitted by an acquirer terminal.
type CryptogramRequest struct {
	CardID               string
	KeyGeneration        string
	ATC                  int64
	UnpredictableNumber  string
	Amount               int64
	Currency             string
	TerminalCapabilities string
	TerminalData         string
	Cryptogram           string
}

// IssuerResponse is the issuer decision for one transaction.
type IssuerResponse struct {
	CardID             string
	Approved           bool
	OnlineRequired     bool
	ATC                int64
	ResponseCryptogram string
}

// EmvStats reports card, approval and rotation counters.
type EmvStats struct {
	Cards          int
	Approved       int
	Declined       int
	CloneSuspected int
	Rotations      int
}

// EmvCryptogramIssuer owns card key generations, ATC high watermarks and
// offline risk counters.
type EmvCryptogramIssuer struct {
	cfg EmvConfig
}

// NewEmvCryptogramIssuer builds an empty issuer.
func NewEmvCryptogramIssuer(cfg EmvConfig) *EmvCryptogramIssuer {
	return &EmvCryptogramIssuer{cfg: cfg}
}

// Config returns the issuer configuration.
func (i *EmvCryptogramIssuer) Config() EmvConfig {
	return i.cfg
}

// SetTick moves the logical clock forward. Moving it backwards is rejected.
func (i *EmvCryptogramIssuer) SetTick(tick int64) error {
	return errNotImplemented
}

// Tick returns the current logical clock.
func (i *EmvCryptogramIssuer) Tick() int64 {
	return 0
}

// RegisterCard registers one card together with its first key generation.
func (i *EmvCryptogramIssuer) RegisterCard(profile CardProfile) error {
	return errNotImplemented
}

// RotateKey adds a new key generation and retires the current one.
func (i *EmvCryptogramIssuer) RotateKey(cardID, generation, masterKey string) error {
	return errNotImplemented
}

// DeriveApplicationKey derives the application cryptogram key for one card
// and key generation.
func (i *EmvCryptogramIssuer) DeriveApplicationKey(masterKey, cardID, generation string) string {
	return ""
}

// CryptogramDigest computes the transaction cryptogram over the transaction
// fields.
func (i *EmvCryptogramIssuer) CryptogramDigest(key string, atc int64, unpredictableNumber string, amount int64, currency, terminalCapabilities, terminalData string) string {
	return ""
}

// Authorize verifies one transaction cryptogram and advances the ATC high
// watermark.
func (i *EmvCryptogramIssuer) Authorize(req CryptogramRequest) (IssuerResponse, error) {
	return IssuerResponse{}, errNotImplemented
}

// VerifyResponse checks that a response cryptogram was produced for the same
// card, key generation and ATC as the request.
func (i *EmvCryptogramIssuer) VerifyResponse(req CryptogramRequest, resp IssuerResponse) error {
	return errNotImplemented
}

// OfflineVerdict reports whether the remaining offline budget covers the
// amount.
func (i *EmvCryptogramIssuer) OfflineVerdict(cardID string, amount int64) (bool, error) {
	return false, errNotImplemented
}

// RecordOffline adds one completed offline transaction to the card.
func (i *EmvCryptogramIssuer) RecordOffline(cardID string, amount int64) error {
	return errNotImplemented
}

// Card returns the issuer side state of one card.
func (i *EmvCryptogramIssuer) Card(cardID string) (CardAuthRecord, error) {
	return CardAuthRecord{}, errNotImplemented
}

// ResetDaily clears the daily online counter of one card.
func (i *EmvCryptogramIssuer) ResetDaily(cardID string) error {
	return errNotImplemented
}

// Stats reports card, approval and rotation counters.
func (i *EmvCryptogramIssuer) Stats() EmvStats {
	return EmvStats{}
}

// Snapshot exports cards, key generations, watermarks and counters.
func (i *EmvCryptogramIssuer) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole issuer state from a snapshot.
func (i *EmvCryptogramIssuer) Restore(data []byte) error {
	return errNotImplemented
}
