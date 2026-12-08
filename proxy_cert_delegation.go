package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"
)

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
	cfg         ChainConfig
	mu          sync.Mutex
	certs       map[string]ProxyCert
	order       []string
	cache       map[string]ChainResult
	validations int
	rejections  int
	generation  uint64
}

// NewProxyCertDelegation builds an empty delegation registry.
func NewProxyCertDelegation(cfg ChainConfig) *ProxyCertDelegation {
	return &ProxyCertDelegation{
		cfg:        cfg,
		certs:      make(map[string]ProxyCert),
		cache:      make(map[string]ChainResult),
		generation: cfg.CacheGeneration,
	}
}

// Config returns the chain configuration.
func (d *ProxyCertDelegation) Config() ChainConfig {
	return d.cfg
}

// AddCertificate registers one certificate.
func (d *ProxyCertDelegation) AddCertificate(cert ProxyCert) error {
	if cert.Digest == "" || cert.Subject == "" {
		return ErrBadCertificate
	}
	if cert.PathLength < 0 {
		return ErrBadCertificate
	}
	if len(cert.Policies) > d.cfg.MaxPoliciesPerCert {
		return ErrBudgetExceeded
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.certs[cert.Digest]; ok {
		return ErrCertificateExists
	}
	if len(d.certs) >= d.cfg.MaxCertificates {
		return ErrBudgetExceeded
	}
	d.certs[cert.Digest] = cloneCert(cert)
	d.order = append(d.order, cert.Digest)
	return nil
}

// RemoveCertificate drops one certificate from the registry.
func (d *ProxyCertDelegation) RemoveCertificate(digest string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.certs[digest]; !ok {
		return ErrCertificateUnknown
	}
	delete(d.certs, digest)
	for i, dg := range d.order {
		if dg == digest {
			d.order = append(d.order[:i], d.order[i+1:]...)
			break
		}
	}
	return nil
}

// Certificate returns one registered certificate.
func (d *ProxyCertDelegation) Certificate(digest string) (ProxyCert, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	cert, ok := d.certs[digest]
	if !ok {
		return ProxyCert{}, ErrCertificateUnknown
	}
	return cloneCert(cert), nil
}

// Certificates lists every registered certificate.
func (d *ProxyCertDelegation) Certificates() []ProxyCert {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]ProxyCert, 0, len(d.order))
	for _, dg := range d.order {
		out = append(out, cloneCert(d.certs[dg]))
	}
	return out
}

// ValidateChain validates a trust anchor, an end entity certificate and the
// ordered proxy certificates in between.
func (d *ProxyCertDelegation) ValidateChain(anchorDigest, eeDigest string, proxyDigests []string) (ChainResult, error) {
	if anchorDigest == "" || eeDigest == "" {
		return ChainResult{}, ErrInvalidRequest
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	anchor, ok := d.certs[anchorDigest]
	if !ok {
		d.rejections++
		return ChainResult{}, ErrCertificateUnknown
	}
	if anchor.IsProxy {
		d.rejections++
		return ChainResult{}, ErrTrustAnchorInvalid
	}
	if len(anchor.CriticalUnknown) > 0 {
		d.rejections++
		return ChainResult{}, ErrUnknownCriticalExtension
	}
	ee, ok := d.certs[eeDigest]
	if !ok {
		d.rejections++
		return ChainResult{}, ErrCertificateUnknown
	}
	if ee.IsProxy {
		d.rejections++
		return ChainResult{}, ErrEndEntityInvalid
	}
	if len(ee.CriticalUnknown) > 0 {
		d.rejections++
		return ChainResult{}, ErrUnknownCriticalExtension
	}
	if len(proxyDigests) > d.cfg.MaxDepth {
		d.rejections++
		return ChainResult{}, ErrDepthExceeded
	}
	if ee.Issuer != anchor.Subject {
		d.rejections++
		return ChainResult{}, ErrSubjectBinding
	}

	effective := append([]string(nil), anchor.Policies...)
	remaining := 0
	prev := ee
	for i, dg := range proxyDigests {
		cert, ok := d.certs[dg]
		if !ok {
			d.rejections++
			return ChainResult{}, ErrCertificateUnknown
		}
		if !cert.IsProxy {
			d.rejections++
			return ChainResult{}, ErrNotProxyCertificate
		}
		if len(cert.CriticalUnknown) > 0 {
			d.rejections++
			return ChainResult{}, ErrUnknownCriticalExtension
		}
		if cert.Issuer != prev.Subject {
			d.rejections++
			return ChainResult{}, ErrSubjectBinding
		}
		if cert.Subject != cert.Issuer+ProxySubjectSuffix && !contains(prev.DelegationTargets, cert.Subject) {
			d.rejections++
			return ChainResult{}, ErrSubjectBinding
		}
		if i == 0 {
			remaining = cert.PathLength
		} else {
			if remaining <= 0 {
				d.rejections++
				return ChainResult{}, ErrPathLengthExceeded
			}
			remaining--
			if cert.PathLength < remaining {
				remaining = cert.PathLength
			}
		}
		for _, p := range cert.Policies {
			if !contains(effective, p) {
				d.rejections++
				return ChainResult{}, ErrPolicyExpansion
			}
		}
		effective = append([]string(nil), cert.Policies...)
		prev = cert
	}

	key := cacheKey(anchorDigest, eeDigest, len(proxyDigests), effective)
	if cached, ok := d.cache[key]; ok {
		return cached, nil
	}
	d.validations++
	result := ChainResult{
		Anchor:    anchorDigest,
		EndEntity: eeDigest,
		Depth:     len(proxyDigests),
		Policies:  append([]string(nil), effective...),
		CacheKey:  key,
	}
	if len(d.cache) < 2*len(d.certs) {
		d.cache[key] = result
	}
	return result, nil
}

// CachedResult looks up a previously validated chain by its cache key parts.
func (d *ProxyCertDelegation) CachedResult(anchorDigest, eeDigest string, depth int, policies []string) (ChainResult, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	result, ok := d.cache[cacheKey(anchorDigest, eeDigest, depth, policies)]
	return result, ok
}

// CachedCount returns the number of cached chain results.
func (d *ProxyCertDelegation) CachedCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.cache)
}

// InvalidateCache drops every cached chain result and returns how many were
// dropped.
func (d *ProxyCertDelegation) InvalidateCache() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	dropped := len(d.cache)
	d.cache = make(map[string]ChainResult)
	return dropped
}

// AdvanceCacheGeneration moves the cache to a new generation and drops every
// entry of the previous one.
func (d *ProxyCertDelegation) AdvanceCacheGeneration() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.generation++
	d.cache = make(map[string]ChainResult)
	return d.generation
}

// Stats reports certificate and cache counters.
func (d *ProxyCertDelegation) Stats() ChainStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	return ChainStats{
		Certificates: len(d.certs),
		Cached:       len(d.cache),
		Validations:  d.validations,
		Rejections:   d.rejections,
		Generation:   d.generation,
	}
}

type delegationSnapshot struct {
	Certificates []ProxyCert            `json:"certificates"`
	Cache        map[string]ChainResult `json:"cache"`
	Validations  int                    `json:"validations"`
	Rejections   int                    `json:"rejections"`
	Generation   uint64                 `json:"generation"`
}

// Snapshot exports certificates, cache entries, counters and generation.
func (d *ProxyCertDelegation) Snapshot() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	snap := delegationSnapshot{
		Certificates: make([]ProxyCert, 0, len(d.order)),
		Cache:        make(map[string]ChainResult, len(d.cache)),
		Validations:  d.validations,
		Rejections:   d.rejections,
		Generation:   d.generation,
	}
	for _, dg := range d.order {
		snap.Certificates = append(snap.Certificates, cloneCert(d.certs[dg]))
	}
	for key, result := range d.cache {
		result.Policies = append([]string(nil), result.Policies...)
		snap.Cache[key] = result
	}
	return json.Marshal(snap)
}

// Restore replaces certificates and cache entries from a snapshot.
func (d *ProxyCertDelegation) Restore(data []byte) error {
	var snap delegationSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return ErrBadSnapshot
	}
	certs := make(map[string]ProxyCert, len(snap.Certificates))
	order := make([]string, 0, len(snap.Certificates))
	for _, cert := range snap.Certificates {
		if cert.Digest == "" {
			return ErrBadSnapshot
		}
		if _, ok := certs[cert.Digest]; ok {
			return ErrBadSnapshot
		}
		certs[cert.Digest] = cloneCert(cert)
		order = append(order, cert.Digest)
	}
	cache := make(map[string]ChainResult, len(snap.Cache))
	for key, result := range snap.Cache {
		result.Policies = append([]string(nil), result.Policies...)
		cache[key] = result
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.certs = certs
	d.order = order
	d.cache = cache
	d.validations = snap.Validations
	d.rejections = snap.Rejections
	d.generation = snap.Generation
	return nil
}

func cacheKey(anchorDigest, eeDigest string, depth int, policies []string) string {
	sorted := append([]string(nil), policies...)
	sort.Strings(sorted)
	return strconv.Quote(anchorDigest) + "|" + strconv.Quote(eeDigest) + "|" +
		strconv.Itoa(depth) + "|" + fmt.Sprintf("%q", sorted)
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func cloneCert(cert ProxyCert) ProxyCert {
	cert.Policies = append([]string(nil), cert.Policies...)
	cert.DelegationTargets = append([]string(nil), cert.DelegationTargets...)
	cert.CriticalUnknown = append([]string(nil), cert.CriticalUnknown...)
	return cert
}
