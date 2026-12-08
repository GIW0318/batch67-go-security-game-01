package task

import "errors"

var errNotImplemented = errors.New("not implemented")

// Errors reported while building and validating proxy certificate chains.
var (
	ErrInvalidRequest           = errors.New("invalid request")
	ErrCertificateExists        = errors.New("certificate already registered")
	ErrCertificateUnknown       = errors.New("certificate unknown")
	ErrBadCertificate           = errors.New("malformed certificate")
	ErrTrustAnchorInvalid       = errors.New("trust anchor is not a plain certificate")
	ErrEndEntityInvalid         = errors.New("end entity certificate is a proxy")
	ErrNotProxyCertificate      = errors.New("intermediary certificate lacks a proxy extension")
	ErrSubjectBinding           = errors.New("subject is not bound to the issuer")
	ErrPathLengthExceeded       = errors.New("proxy path length exhausted")
	ErrDepthExceeded            = errors.New("proxy chain depth exceeded")
	ErrPolicyExpansion          = errors.New("policy language expanded")
	ErrUnknownCriticalExtension = errors.New("unknown critical extension")
	ErrBudgetExceeded           = errors.New("budget exceeded")
	ErrBadSnapshot              = errors.New("malformed snapshot")
)

// ProxySubjectSuffix is appended to the issuer subject for an implicitly
// authorized proxy subject.
const ProxySubjectSuffix = "/proxy"

// ChainConfig bounds the proxy depth, the policy set size and the number of
// registered certificates.
type ChainConfig struct {
	MaxDepth           int
	MaxPoliciesPerCert int
	MaxCertificates    int
	CacheGeneration    uint64
}

// ProxyCert is one certificate participating in a delegation chain.
type ProxyCert struct {
	Digest            string
	Subject           string
	Issuer            string
	IsProxy           bool
	PathLength        int
	Policies          []string
	DelegationTargets []string
	CriticalUnknown   []string
}

// ChainResult is the outcome of one successful chain validation.
type ChainResult struct {
	Anchor    string
	EndEntity string
	Depth     int
	Policies  []string
	CacheKey  string
}

// ChainStats reports certificate and cache counters.
type ChainStats struct {
	Certificates int
	Cached       int
	Validations  int
	Rejections   int
	Generation   uint64
}

// ProxyCertDelegation owns registered certificates and the immutable result
// cache of validated delegation chains.
type ProxyCertDelegation struct {
	cfg ChainConfig
}

// NewProxyCertDelegation builds an empty delegation registry.
func NewProxyCertDelegation(cfg ChainConfig) *ProxyCertDelegation {
	return &ProxyCertDelegation{cfg: cfg}
}

// Config returns the chain configuration.
func (d *ProxyCertDelegation) Config() ChainConfig {
	return d.cfg
}

// AddCertificate registers one certificate.
func (d *ProxyCertDelegation) AddCertificate(cert ProxyCert) error {
	return errNotImplemented
}

// RemoveCertificate drops one certificate from the registry.
func (d *ProxyCertDelegation) RemoveCertificate(digest string) error {
	return errNotImplemented
}

// Certificate returns one registered certificate.
func (d *ProxyCertDelegation) Certificate(digest string) (ProxyCert, error) {
	return ProxyCert{}, errNotImplemented
}

// Certificates lists every registered certificate.
func (d *ProxyCertDelegation) Certificates() []ProxyCert {
	return nil
}

// ValidateChain validates a trust anchor, an end entity certificate and the
// ordered proxy certificates in between.
func (d *ProxyCertDelegation) ValidateChain(anchorDigest, eeDigest string, proxyDigests []string) (ChainResult, error) {
	return ChainResult{}, errNotImplemented
}

// CachedResult looks up a previously validated chain by its cache key parts.
func (d *ProxyCertDelegation) CachedResult(anchorDigest, eeDigest string, depth int, policies []string) (ChainResult, bool) {
	return ChainResult{}, false
}

// CachedCount returns the number of cached chain results.
func (d *ProxyCertDelegation) CachedCount() int {
	return 0
}

// InvalidateCache drops every cached chain result and returns how many were
// dropped.
func (d *ProxyCertDelegation) InvalidateCache() int {
	return 0
}

// AdvanceCacheGeneration moves the cache to a new generation and drops every
// entry of the previous one.
func (d *ProxyCertDelegation) AdvanceCacheGeneration() uint64 {
	return 0
}

// Stats reports certificate and cache counters.
func (d *ProxyCertDelegation) Stats() ChainStats {
	return ChainStats{}
}

// Snapshot exports certificates, cache entries, counters and generation.
func (d *ProxyCertDelegation) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces certificates and cache entries from a snapshot.
func (d *ProxyCertDelegation) Restore(data []byte) error {
	return errNotImplemented
}
