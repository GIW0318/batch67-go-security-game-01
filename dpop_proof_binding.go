package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the proof binding gate.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrKeyExists       = errors.New("client key already exists")
	ErrKeyNotFound     = errors.New("client key not found")
	ErrKeyRevoked      = errors.New("client key revoked")
	ErrKeyCap          = errors.New("client key capacity exhausted")
	ErrKeyMismatch     = errors.New("proof key or generation mismatch")
	ErrTokenExists     = errors.New("bound token already exists")
	ErrTokenNotFound   = errors.New("bound token not found")
	ErrTokenRevoked    = errors.New("bound token revoked")
	ErrNonceNotFound   = errors.New("proof nonce not found")
	ErrNonceConsumed   = errors.New("proof nonce already consumed")
	ErrNonceExpired    = errors.New("proof nonce outside the proof window")
	ErrNonceCap        = errors.New("proof nonce capacity exhausted")
	ErrMethodMismatch  = errors.New("proof method does not match the token")
	ErrURIMismatch     = errors.New("proof uri does not match the token")
	ErrClientSuspended = errors.New("client suspended")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Key, token, nonce and client states kept by the gate.
const (
	DPoPKeyActive       = "active"
	DPoPKeyRevoked      = "revoked"
	BoundTokenActive    = "active"
	BoundTokenRevoked   = "revoked"
	ProofNoncePending   = "pending"
	ProofNonceConsumed  = "consumed"
	ProofNonceCancelled = "cancelled"
	ProofNonceExpired   = "expired"
	DPoPClientActive    = "active"
	DPoPClientSuspended = "suspended"
)

// DPoPConfig bounds one proof binding gate.
type DPoPConfig struct {
	MaxKeysPerClient int
	MaxNonces        int
	ProofRounds      uint64
	MaxComparisons   int
}

// ClientKey is one proof-of-possession key registered for a client.
type ClientKey struct {
	ID         string
	Client     string
	Generation uint64
	State      string
}

// BoundToken is one access token bound to a client key.
type BoundToken struct {
	ID         string
	Client     string
	Key        string
	Generation uint64
	Method     string
	URI        string
	State      string
}

// ProofNonce is one outstanding proof nonce.
type ProofNonce struct {
	ID     string
	Client string
	Round  uint64
	State  string
}

// ProofClaim is the outcome of one accepted proof.
type ProofClaim struct {
	TokenID string
	Client  string
	Key     string
	Method  string
	URI     string
}

// DPoPStats counts the activity of one gate.
type DPoPStats struct {
	Keys          int
	ActiveKeys    int
	Tokens        int
	ActiveTokens  int
	Nonces        int
	Accepted      int
	Rejected      int
	Replays       int
	KeyMismatches int
	Expired       int
	Comparisons   int
}

// DPoPGate tracks client keys, sender-constrained tokens and the one-shot
// nonces used to verify proofs.
type DPoPGate struct {
	cfg     DPoPConfig
	mu      sync.Mutex
	gen     uint64
	keys    map[string]*ClientKey
	tokens  map[string]*BoundToken
	nonces  map[string]*ProofNonce
	clients map[string]string
	stats   DPoPStats
}

// NewDPoPGate builds an empty gate with the given bounds.
func NewDPoPGate(cfg DPoPConfig) *DPoPGate {
	return &DPoPGate{
		cfg:     cfg,
		keys:    make(map[string]*ClientKey),
		tokens:  make(map[string]*BoundToken),
		nonces:  make(map[string]*ProofNonce),
		clients: make(map[string]string),
	}
}

// Configure replaces the bounds of the gate.
func (g *DPoPGate) Configure(cfg DPoPConfig) error {
	return errNotImplemented
}

// Config returns the bounds the gate was built with.
func (g *DPoPGate) Config() DPoPConfig {
	return g.cfg
}

// RegisterKey records one proof key for a client.
func (g *DPoPGate) RegisterKey(client, keyID string, generation uint64) (ClientKey, error) {
	return ClientKey{}, errNotImplemented
}

// RevokeKey revokes one proof key.
func (g *DPoPGate) RevokeKey(keyID string) error {
	return errNotImplemented
}

// ActivateKey brings one revoked proof key back into service.
func (g *DPoPGate) ActivateKey(keyID string) error {
	return errNotImplemented
}

// KeyView returns the public view of one proof key.
func (g *DPoPGate) KeyView(keyID string) (ClientKey, bool) {
	return ClientKey{}, false
}

// ClientKeys lists the proof keys registered for a client.
func (g *DPoPGate) ClientKeys(client string) ([]ClientKey, error) {
	return nil, errNotImplemented
}

// IssueToken issues one token bound to a client key and request method/uri.
func (g *DPoPGate) IssueToken(tokenID, client, keyID, method, uri string) (BoundToken, error) {
	return BoundToken{}, errNotImplemented
}

// RevokeToken revokes one bound token.
func (g *DPoPGate) RevokeToken(tokenID string) error {
	return errNotImplemented
}

// TokenView returns the public view of one bound token.
func (g *DPoPGate) TokenView(tokenID string) (BoundToken, bool) {
	return BoundToken{}, false
}

// BeginNonce issues one outstanding proof nonce for a client.
func (g *DPoPGate) BeginNonce(client string, round uint64) (ProofNonce, error) {
	return ProofNonce{}, errNotImplemented
}

// CancelNonce cancels one pending proof nonce.
func (g *DPoPGate) CancelNonce(nonceID string) error {
	return errNotImplemented
}

// VerifyProof consumes one nonce and checks the proof against the bound token.
func (g *DPoPGate) VerifyProof(tokenID, keyID, nonceID, method, uri string, generation, round uint64) (ProofClaim, error) {
	return ProofClaim{}, errNotImplemented
}

// NonceView returns the public view of one proof nonce.
func (g *DPoPGate) NonceView(nonceID string) (ProofNonce, bool) {
	return ProofNonce{}, false
}

// ClientTokens lists the bound tokens of a client.
func (g *DPoPGate) ClientTokens(client string) ([]BoundToken, error) {
	return nil, errNotImplemented
}

// ActiveTokenCount reports how many active tokens a client has.
func (g *DPoPGate) ActiveTokenCount(client string) (int, error) {
	return 0, errNotImplemented
}

// SuspendClient stops a suspended client from issuing tokens or nonces.
func (g *DPoPGate) SuspendClient(client string) error {
	return errNotImplemented
}

// ResumeClient brings a suspended client back into service.
func (g *DPoPGate) ResumeClient(client string) error {
	return errNotImplemented
}

// PurgeClient removes every key, token and nonce of a client.
func (g *DPoPGate) PurgeClient(client string) (int, error) {
	return 0, errNotImplemented
}

// Generation reports how many key generations the gate has accepted.
func (g *DPoPGate) Generation() uint64 {
	return 0
}

// Stats reports the counters of the gate.
func (g *DPoPGate) Stats() DPoPStats {
	return DPoPStats{}
}

// Snapshot exports the keys, tokens, nonces, client states and counters.
func (g *DPoPGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state with a snapshot.
func (g *DPoPGate) Restore(data []byte) error {
	return errNotImplemented
}

// IsPending reports whether one proof nonce is still pending.
func (g *DPoPGate) IsPending(nonceID string) bool {
	return false
}

// dpopSnapshot is the serialized form written by Snapshot.
type dpopSnapshot struct {
	Config     DPoPConfig
	Generation uint64
	Keys       []ClientKey
	Tokens     []BoundToken
	Nonces     []ProofNonce
	Clients    map[string]string
	Stats      DPoPStats
}

// marshalDPoPSnapshot encodes a snapshot.
func marshalDPoPSnapshot(snap dpopSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validDPoPConfig reports whether the bounds are usable.
func validDPoPConfig(cfg DPoPConfig) bool {
	return cfg.MaxKeysPerClient > 0 && cfg.MaxNonces > 0 && cfg.ProofRounds > 0 && cfg.MaxComparisons > 0
}
