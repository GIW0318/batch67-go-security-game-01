package task

import (
	"errors"
	"time"
)

// errNotImplemented is the single failure returned by every exported method
// that still needs its behavior implemented. A stub gate must fail closed and
// must never authorize an exchange by accident.
var errNotImplemented = errors.New("not implemented")

// Rejection classes reported by the token exchange gate. The implementation
// must return these sentinels so callers can distinguish a policy rejection
// from a malformed request or an unknown token.
var (
	ErrInvalidConfig         = errors.New("invalid gate configuration")
	ErrInvalidRequest        = errors.New("invalid token exchange request")
	ErrInvalidToken          = errors.New("malformed token")
	ErrTokenTypeUnsupported  = errors.New("unsupported token type")
	ErrTokenTypeMismatch     = errors.New("token type does not match the presented token")
	ErrTokenExpired          = errors.New("token expired")
	ErrTokenNotYetValid      = errors.New("token not yet valid")
	ErrTokenLifetime         = errors.New("token lifetime is outside the permitted window")
	ErrIssuerMismatch        = errors.New("token issuer mismatch")
	ErrTenantMismatch        = errors.New("token tenant mismatch")
	ErrSignatureInvalid      = errors.New("token signature invalid")
	ErrKeyUnknown            = errors.New("signing key unknown")
	ErrKeyGeneration         = errors.New("signing key generation mismatch")
	ErrKeyGenerationRollback = errors.New("signing key generation rollback")
	ErrKeyRetired            = errors.New("signing key retired")
	ErrKeyInUse              = errors.New("signing key still protects unexpired tokens")
	ErrAudienceMismatch      = errors.New("audience is not permitted by the subject token")
	ErrResourceMismatch      = errors.New("resource is not permitted by the subject token")
	ErrScopeEscalation       = errors.New("requested scope exceeds the granted scope")
	ErrScopeInvalid          = errors.New("scope list is malformed")
	ErrActorChainTooDeep     = errors.New("actor chain exceeds six hops")
	ErrActorChainMismatch    = errors.New("actor token chain does not match the subject token chain")
	ErrActorChainCycle       = errors.New("actor chain contains a repeated actor")
	ErrActorTokenInvalid     = errors.New("actor token cannot act for the subject")
	ErrReplay                = errors.New("subject token jti already exchanged")
	ErrReplayTableFull       = errors.New("replay ledger is full")
	ErrClientBudgetExceeded  = errors.New("per-client exchange budget exhausted")
	ErrTokenRevoked          = errors.New("issued token revoked")
	ErrTokenUnknown          = errors.New("issued token unknown")
	ErrSnapshotMalformed     = errors.New("snapshot payload is malformed")
	ErrSnapshotChecksum      = errors.New("snapshot checksum mismatch")
	ErrSnapshotStale         = errors.New("snapshot generation is stale")
	ErrDuplicateJTI          = errors.New("jti already issued")
	ErrLimitExceeded         = errors.New("hard limit exceeded")
)

const (
	// ActorChainMaxHops is the hard ceiling for the delegation chain carried
	// by one exchanged token, including the hop appended for the actor.
	ActorChainMaxHops = 6
	// ReplayLedgerMaxEntries is the hard ceiling for consumed subject-token
	// jti records retained by one gate.
	ReplayLedgerMaxEntries = 16384
	// ClientExchangeBudgetCeiling is the hard ceiling for the number of
	// successful exchanges one client may perform against one gate.
	ClientExchangeBudgetCeiling = 65536
	// DefaultClientExchangeBudget is applied when the configuration leaves the
	// per-client budget at zero.
	DefaultClientExchangeBudget = 1024
	// ExchangeP99Budget is the per-exchange latency budget used by the
	// concurrency and sustained-load acceptance checks.
	ExchangeP99Budget time.Duration = 5 * time.Millisecond
)

// TokenType is the RFC 8693 token type identifier.
type TokenType string

const (
	TokenTypeAccessToken  TokenType = "urn:ietf:params:oauth:token-type:access_token"
	TokenTypeJWT          TokenType = "urn:ietf:params:oauth:token-type:jwt"
	TokenTypeIDToken      TokenType = "urn:ietf:params:oauth:token-type:id_token"
	TokenTypeRefreshToken TokenType = "urn:ietf:params:oauth:token-type:refresh_token"
)

// ActorRef is one hop of the actor chain. Actors are ordered from the first
// delegate to the most recent actor. Every hop carries its own tenant,
// audience and scope grant plus the signature the gate computed over those
// fields, so a chain can be compared hop by hop and cannot be spliced from
// hops signed for a different key generation, tenant or scope set.
type ActorRef struct {
	Subject       string
	Issuer        string
	Tenant        string
	JTI           string
	KeyID         string
	KeyGeneration uint64
	Audience      []string
	Scopes        []string
	ExpiresAt     time.Time
	Signature     string
}

// ResourcePolicy binds one resource indicator to the audiences and scopes an
// access token may carry when it names that resource. A request that names
// several resources must satisfy the intersection of their policies.
type ResourcePolicy struct {
	Resource  string
	Audiences []string
	Scopes    []string
}

// GateConfig bounds one token exchange gate. Optional zero values are
// replaced with the documented defaults during construction; values above
// the hard ceilings are rejected instead of clamped.
type GateConfig struct {
	Tenant                  string
	Issuer                  string
	TokenEndpointAudience   string
	AllowedAudiences        []string
	AllowedResources        []string
	ResourcePolicies        []ResourcePolicy
	AllowedSubjectTypes     []TokenType
	MaxActorDepth           int
	MaxReplayEntries        int
	PerClientExchangeBudget int
	MaxClockSkew            time.Duration
	MaxTokenLifetime        time.Duration
	MinTokenLifetime        time.Duration
	MaxScopes               int
	MaxScopeBytes           int
	MaxAudienceCount        int
	MaxResourceCount        int
	MaxSubjectTokenBytes    int
	MaxActorTokenBytes      int
	MaxIssuedTokens         int
}

// TokenClaims is the verified content of a subject, actor or issued token.
type TokenClaims struct {
	Issuer        string
	Subject       string
	Tenant        string
	Audience      []string
	Resource      []string
	Scopes        []string
	JTI           string
	TokenType     TokenType
	KeyID         string
	KeyGeneration uint64
	IssuedAt      time.Time
	NotBefore     time.Time
	ExpiresAt     time.Time
	ActorChain    []ActorRef
}

// SigningKey is one generation of the gate signing key. New keys are
// installed with a strictly incremented generation and overlap the previous
// generation for verification until the old generation is retired.
type SigningKey struct {
	KeyID      string
	Generation uint64
	Secret     []byte
	NotBefore  time.Time
	NotAfter   time.Time
}

// KeyInfo is the public, secret-free view of one installed signing key.
type KeyInfo struct {
	KeyID      string
	Generation uint64
	NotBefore  time.Time
	NotAfter   time.Time
	Active     bool
}

// SubjectTokenSpec describes a subject token minted by the gate for tests and
// for upstream authorization services. The gate binds and signs the supplied
// actor chain as-is; delegation policy is enforced when the token is
// exchanged.
type SubjectTokenSpec struct {
	Subject    string
	Tenant     string
	Audience   []string
	Resource   []string
	Scopes     []string
	JTI        string
	TTL        time.Duration
	NotBefore  time.Time
	ActorChain []ActorRef
}

// ActorTokenSpec describes an actor token minted by the gate. The actor token
// carries the chain the actor already represents, which the exchange must
// compare hop by hop with the subject token chain.
type ActorTokenSpec struct {
	Subject    string
	Issuer     string
	Tenant     string
	Audience   []string
	Scopes     []string
	JTI        string
	TTL        time.Duration
	NotBefore  time.Time
	ActorChain []ActorRef
}

// MintedToken is the raw token and its verified claims.
type MintedToken struct {
	Raw    string
	Claims TokenClaims
}

// ExchangeRequest is one RFC 8693 token exchange request.
type ExchangeRequest struct {
	SubjectToken       string
	SubjectTokenType   TokenType
	ActorToken         string
	ActorTokenType     TokenType
	RequestedTokenType TokenType
	Audience           []string
	Resource           []string
	Scopes             []string
	ClientID           string
}

// IssuedToken is the result of a successful token exchange.
type IssuedToken struct {
	AccessToken     string
	TokenType       TokenType
	IssuedTokenType TokenType
	ExpiresIn       int64
	Scope           string
	Audience        []string
	Resource        []string
	JTI             string
	Subject         string
	Tenant          string
	ActorChain      []ActorRef
	KeyID           string
	KeyGeneration   uint64
	IssuedAt        time.Time
	ExpiresAt       time.Time
}

// TokenRecord is the gate-side record of one issued access token.
type TokenRecord struct {
	JTI              string
	Subject          string
	Tenant           string
	Audience         []string
	Resource         []string
	Scopes           []string
	ActorChain       []ActorRef
	KeyID            string
	KeyGeneration    uint64
	IssuedAt         time.Time
	ExpiresAt        time.Time
	Revoked          bool
	RevokedAt        time.Time
	RevocationReason string
}

// ReplayRecord is one consumed subject-token jti.
type ReplayRecord struct {
	JTI        string
	Subject    string
	ClientID   string
	ConsumedAt time.Time
	ExpiresAt  time.Time
	IssuedJTI  string
}

// GateStats reports exchange, rejection, budget, key and snapshot counters.
type GateStats struct {
	Exchanges          int
	Accepted           int
	Rejected           int
	ExpiredRejected    int
	AudienceRejected   int
	ResourceRejected   int
	ScopeRejected      int
	ChainRejected      int
	TenantRejected     int
	TokenTypeRejected  int
	ReplayRejected     int
	BudgetRejected     int
	KeyRejected        int
	RevokedRejected    int
	IssuedTokens       int
	ReplayEntries      int
	ClientsTracked     int
	SnapshotSaves      int
	SnapshotRestores   int
	SnapshotFailures   int
	SnapshotGeneration uint64
}

// AccessCheck is the resource-side verification request for an issued access
// token.
type AccessCheck struct {
	Audience       string
	Resource       string
	RequiredScopes []string
}
