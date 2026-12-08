package task

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Errors reported while issuing, redeeming and revoking credentials of the
// central authentication service credential chain.
var (
	ErrInvalidRequest     = errors.New("invalid credential request")
	ErrCredentialUnknown  = errors.New("credential not issued")
	ErrCredentialExpired  = errors.New("credential or an ancestor has expired")
	ErrCredentialRedeemed = errors.New("credential already redeemed")
	ErrCredentialRevoked  = errors.New("credential has been revoked")
	ErrServiceMismatch    = errors.New("credential is bound to another service")
	ErrProxyDepthExceeded = errors.New("proxy chain depth exceeds the limit")
	ErrCredentialBudget   = errors.New("unredeemed credential budget exhausted")
	ErrBadSnapshot        = errors.New("malformed snapshot")
)

// Credential kind values carried by Credential.
const (
	KindTGT           = "tgt"
	KindService       = "service"
	KindProxyGranting = "proxy-granting"
	KindProxy         = "proxy"

	snapshotVersion = 1
)

// CasConfig carries the credential lifetimes, proxy depth and per-user
// unredeemed credential bound.
type CasConfig struct {
	TGTLifetime          time.Duration
	ServiceLifetime      time.Duration
	ProxyLifetime        time.Duration
	MaxProxyDepth        int
	MaxUnredeemedPerUser int
}

// Credential is one link of the credential chain.
type Credential struct {
	ID        string
	Kind      string
	Subject   string
	Service   string
	Issuer    string
	Parent    string
	Depth     int
	IssuedAt  time.Time
	ExpiresAt time.Time
	Redeemed  bool
	Revoked   bool
}

// Redemption is the receipt returned by one successful redemption.
type Redemption struct {
	CredentialID string
	Subject      string
	Service      string
	RedeemedAt   time.Time
	Depth        int
}

// CasStats reports the counters kept by the credential chain.
type CasStats struct {
	Subjects    int
	Credentials int
	Issued      int
	Redeemed    int
	Revoked     int
	Rejected    int
}

type snapshotEnvelope struct {
	Version     int          `json:"version"`
	Sequence    int          `json:"sequence"`
	Stats       CasStats     `json:"stats"`
	Credentials []Credential `json:"credentials"`
}

// CasProxyGrant tracks credential granting credentials, service credentials
// and proxy credentials together with their redemption and revocation marks.
type CasProxyGrant struct {
	cfg         CasConfig
	mu          sync.Mutex
	now         time.Time
	credentials map[string]*Credential
	children    map[string]map[string]struct{}
	subjects    map[string]struct{}
	openTickets map[string]int
	sequence    int
	stats       CasStats
}

// NewCasProxyGrant builds an empty credential chain.
func NewCasProxyGrant(cfg CasConfig) *CasProxyGrant {
	return &CasProxyGrant{
		cfg:         cfg,
		credentials: make(map[string]*Credential),
		children:    make(map[string]map[string]struct{}),
		subjects:    make(map[string]struct{}),
		openTickets: make(map[string]int),
	}
}

// Config returns the limits the chain was built with.
func (c *CasProxyGrant) Config() CasConfig {
	return c.cfg
}

// SetNow moves the module clock used for issuance, expiry and redemption.
func (c *CasProxyGrant) SetNow(now time.Time) {
	c.mu.Lock()
	c.now = now
	c.mu.Unlock()
}

func (c *CasProxyGrant) currentTimeLocked() time.Time {
	if c.now.IsZero() {
		return time.Now()
	}
	return c.now
}

func isBlank(value string) bool {
	return strings.TrimSpace(value) == ""
}

func (c *CasProxyGrant) newIDLocked(prefix string) string {
	c.sequence++
	random := make([]byte, 12)
	if _, err := rand.Read(random); err != nil {
		return fmt.Sprintf("%s-%d-%d", prefix, c.sequence, time.Now().UnixNano())
	}
	return fmt.Sprintf("%s-%d-%s", prefix, c.sequence, hex.EncodeToString(random))
}

func (c *CasProxyGrant) indexCredentialLocked(credential *Credential) {
	c.credentials[credential.ID] = credential
	if credential.Parent == "" {
		return
	}
	children, ok := c.children[credential.Parent]
	if !ok {
		children = make(map[string]struct{})
		c.children[credential.Parent] = children
	}
	children[credential.ID] = struct{}{}
}

func (c *CasProxyGrant) checkBudgetLocked(subject string) error {
	limit := c.cfg.MaxUnredeemedPerUser
	if limit <= 0 || c.openTickets[subject] >= limit {
		return ErrCredentialBudget
	}
	return nil
}

func credentialAvailabilityError(credential *Credential, now time.Time) error {
	switch {
	case credential.Revoked:
		return ErrCredentialRevoked
	case now.After(credential.ExpiresAt):
		return ErrCredentialExpired
	default:
		return nil
	}
}

func validateParentEdge(cfg CasConfig, parent, child *Credential) error {
	if parent == nil || child == nil {
		return ErrCredentialUnknown
	}
	if parent.Subject != child.Subject {
		return ErrInvalidRequest
	}

	switch child.Kind {
	case KindService:
		if parent.Kind != KindTGT || child.Depth != 0 {
			return ErrInvalidRequest
		}
	case KindProxyGranting:
		switch parent.Kind {
		case KindTGT:
			if child.Depth != 0 {
				return ErrInvalidRequest
			}
		case KindProxy:
			if child.Depth != parent.Depth {
				return ErrInvalidRequest
			}
		default:
			return ErrInvalidRequest
		}
	case KindProxy:
		if parent.Kind != KindProxyGranting || child.Depth != parent.Depth+1 {
			return ErrInvalidRequest
		}
		if isBlank(child.Service) || child.Issuer != parent.Service {
			return ErrInvalidRequest
		}
		if child.Depth > cfg.MaxProxyDepth {
			return ErrProxyDepthExceeded
		}
	default:
		return ErrInvalidRequest
	}
	return nil
}

func (c *CasProxyGrant) validateChainLocked(start *Credential, now time.Time) error {
	child := start
	seen := make(map[string]struct{})

	for child != nil {
		if _, cyclic := seen[child.ID]; cyclic {
			return ErrBadSnapshot
		}
		seen[child.ID] = struct{}{}

		if err := credentialAvailabilityError(child, now); err != nil {
			return err
		}

		if child.Parent == "" {
			if child.Kind != KindTGT {
				return ErrInvalidRequest
			}
			return nil
		}

		parent := c.credentials[child.Parent]
		if parent == nil {
			return ErrCredentialUnknown
		}
		if err := validateParentEdge(c.cfg, parent, child); err != nil {
			return err
		}
		child = parent
	}
	return ErrCredentialUnknown
}

// IssueTGT issues a credential granting credential for one subject.
func (c *CasProxyGrant) IssueTGT(subject string) (Credential, error) {
	if isBlank(subject) {
		return Credential{}, ErrInvalidRequest
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.currentTimeLocked()
	credential := &Credential{
		ID:        c.newIDLocked(KindTGT),
		Kind:      KindTGT,
		Subject:   subject,
		Depth:     0,
		IssuedAt:  now,
		ExpiresAt: now.Add(c.cfg.TGTLifetime),
	}
	c.indexCredentialLocked(credential)
	c.subjects[subject] = struct{}{}
	c.stats.Subjects = len(c.subjects)
	c.stats.Credentials = len(c.credentials)
	c.stats.Issued++
	return *credential, nil
}

// IssueServiceCredential issues a service credential bound to one exact
// service address under a valid credential granting credential.
func (c *CasProxyGrant) IssueServiceCredential(tgt, service string) (Credential, error) {
	if isBlank(tgt) || isBlank(service) {
		return Credential{}, ErrInvalidRequest
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.currentTimeLocked()
	parent := c.credentials[tgt]
	if parent == nil || parent.Kind != KindTGT {
		c.stats.Rejected++
		return Credential{}, ErrCredentialUnknown
	}
	if err := c.validateChainLocked(parent, now); err != nil {
		c.stats.Rejected++
		return Credential{}, err
	}
	if err := c.checkBudgetLocked(parent.Subject); err != nil {
		c.stats.Rejected++
		return Credential{}, err
	}

	credential := &Credential{
		ID:        c.newIDLocked(KindService),
		Kind:      KindService,
		Subject:   parent.Subject,
		Service:   service,
		Parent:    parent.ID,
		Depth:     0,
		IssuedAt:  now,
		ExpiresAt: now.Add(c.cfg.ServiceLifetime),
	}
	c.indexCredentialLocked(credential)
	c.openTickets[parent.Subject]++
	c.stats.Credentials = len(c.credentials)
	c.stats.Issued++
	return *credential, nil
}

// RedeemServiceCredential redeems a service credential at its exact service
// address exactly once.
func (c *CasProxyGrant) RedeemServiceCredential(credentialID, service string) (Redemption, error) {
	if isBlank(credentialID) || isBlank(service) {
		return Redemption{}, ErrInvalidRequest
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.currentTimeLocked()
	credential := c.credentials[credentialID]
	if credential == nil || credential.Kind != KindService {
		c.stats.Rejected++
		return Redemption{}, ErrCredentialUnknown
	}
	if credential.Service != service {
		c.stats.Rejected++
		return Redemption{}, ErrServiceMismatch
	}
	if err := c.validateChainLocked(credential, now); err != nil {
		c.stats.Rejected++
		return Redemption{}, err
	}
	if credential.Redeemed {
		c.stats.Rejected++
		return Redemption{}, ErrCredentialRedeemed
	}

	credential.Redeemed = true
	c.openTickets[credential.Subject]--
	c.stats.Redeemed++
	return Redemption{
		CredentialID: credential.ID,
		Subject:      credential.Subject,
		Service:      credential.Service,
		RedeemedAt:   now,
		Depth:        credential.Depth,
	}, nil
}

// IssueProxyGrantingCredential issues a proxy granting credential under a
// credential granting credential or an existing proxy credential.
func (c *CasProxyGrant) IssueProxyGrantingCredential(parentID, service string) (Credential, error) {
	if isBlank(parentID) || isBlank(service) {
		return Credential{}, ErrInvalidRequest
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.currentTimeLocked()
	parent := c.credentials[parentID]
	if parent == nil || (parent.Kind != KindTGT && parent.Kind != KindProxy) {
		c.stats.Rejected++
		return Credential{}, ErrCredentialUnknown
	}
	if err := c.validateChainLocked(parent, now); err != nil {
		c.stats.Rejected++
		return Credential{}, err
	}

	depth := 0
	issuer := ""
	if parent.Kind == KindProxy {
		depth = parent.Depth
		issuer = parent.Service
	}

	credential := &Credential{
		ID:        c.newIDLocked(KindProxyGranting),
		Kind:      KindProxyGranting,
		Subject:   parent.Subject,
		Service:   service,
		Issuer:    issuer,
		Parent:    parent.ID,
		Depth:     depth,
		IssuedAt:  now,
		ExpiresAt: now.Add(c.cfg.ProxyLifetime),
	}
	c.indexCredentialLocked(credential)
	c.openTickets[parent.Subject]++
	c.stats.Credentials = len(c.credentials)
	c.stats.Issued++
	return *credential, nil
}

// IssueProxyCredential issues a proxy credential for one target service and
// records its issuer, parent and depth.
func (c *CasProxyGrant) IssueProxyCredential(pgcID, targetService string) (Credential, error) {
	if isBlank(pgcID) || isBlank(targetService) {
		return Credential{}, ErrInvalidRequest
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.currentTimeLocked()
	parent := c.credentials[pgcID]
	if parent == nil || parent.Kind != KindProxyGranting {
		c.stats.Rejected++
		return Credential{}, ErrCredentialUnknown
	}
	if err := c.validateChainLocked(parent, now); err != nil {
		c.stats.Rejected++
		return Credential{}, err
	}

	depth := parent.Depth + 1
	if depth > c.cfg.MaxProxyDepth {
		c.stats.Rejected++
		return Credential{}, ErrProxyDepthExceeded
	}
	if err := c.checkBudgetLocked(parent.Subject); err != nil {
		c.stats.Rejected++
		return Credential{}, err
	}

	credential := &Credential{
		ID:        c.newIDLocked(KindProxy),
		Kind:      KindProxy,
		Subject:   parent.Subject,
		Service:   targetService,
		Issuer:    parent.Service,
		Parent:    parent.ID,
		Depth:     depth,
		IssuedAt:  now,
		ExpiresAt: now.Add(c.cfg.ProxyLifetime),
	}
	c.indexCredentialLocked(credential)
	c.stats.Credentials = len(c.credentials)
	c.stats.Issued++
	return *credential, nil
}

// RedeemProxyCredential redeems a proxy credential at its exact target service
// after checking every hop of the proxy chain.
func (c *CasProxyGrant) RedeemProxyCredential(credentialID, service string) (Redemption, error) {
	if isBlank(credentialID) || isBlank(service) {
		return Redemption{}, ErrInvalidRequest
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.currentTimeLocked()
	credential := c.credentials[credentialID]
	if credential == nil || credential.Kind != KindProxy {
		c.stats.Rejected++
		return Redemption{}, ErrCredentialUnknown
	}
	if credential.Service != service {
		c.stats.Rejected++
		return Redemption{}, ErrServiceMismatch
	}
	if err := c.validateChainLocked(credential, now); err != nil {
		c.stats.Rejected++
		return Redemption{}, err
	}
	if credential.Redeemed {
		c.stats.Rejected++
		return Redemption{}, ErrCredentialRedeemed
	}

	credential.Redeemed = true
	c.openTickets[credential.Subject]--
	c.stats.Redeemed++
	return Redemption{
		CredentialID: credential.ID,
		Subject:      credential.Subject,
		Service:      credential.Service,
		RedeemedAt:   now,
		Depth:        credential.Depth,
	}, nil
}

// Logout revokes a credential granting credential and every credential derived
// from it, returning the number of newly revoked credentials.
func (c *CasProxyGrant) Logout(tgt string) (int, error) {
	if isBlank(tgt) {
		return 0, ErrInvalidRequest
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	root := c.credentials[tgt]
	if root == nil {
		c.stats.Rejected++
		return 0, ErrCredentialUnknown
	}
	if root.Revoked {
		return 0, nil
	}

	revoked := 0
	stack := []string{root.ID}
	for len(stack) > 0 {
		currentID := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		current := c.credentials[currentID]
		if current == nil {
			continue
		}
		if !current.Revoked {
			current.Revoked = true
			revoked++
			c.stats.Revoked++
		}
		for childID := range c.children[currentID] {
			stack = append(stack, childID)
		}
	}
	return revoked, nil
}

// Credential returns a copy of one tracked credential.
func (c *CasProxyGrant) Credential(id string) (Credential, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	credential, ok := c.credentials[id]
	if !ok {
		return Credential{}, false
	}
	return *credential, true
}

// Stats reports subject, credential, issuance, redemption and revocation
// counters.
func (c *CasProxyGrant) Stats() CasStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// Snapshot exports the credential chain, redemption marks, revocation index
// and counters as one batch.
func (c *CasProxyGrant) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	envelope := snapshotEnvelope{
		Version:     snapshotVersion,
		Sequence:    c.sequence,
		Stats:       c.stats,
		Credentials: make([]Credential, 0, len(c.credentials)),
	}
	for _, credential := range c.credentials {
		envelope.Credentials = append(envelope.Credentials, *credential)
	}

	data, err := json.MarshalIndent(envelope, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("snapshot credential chain: %w", err)
	}
	return data, nil
}

func validateSnapshotCredential(credential *Credential) error {
	if credential.ID == "" || isBlank(credential.ID) {
		return errors.New("credential id is empty")
	}
	if isBlank(credential.Subject) {
		return errors.New("credential subject is empty")
	}
	if credential.IssuedAt.IsZero() || credential.ExpiresAt.IsZero() || credential.ExpiresAt.Before(credential.IssuedAt) {
		return errors.New("credential time range is invalid")
	}
	if credential.Depth < 0 {
		return errors.New("credential depth is negative")
	}

	switch credential.Kind {
	case KindTGT:
		if credential.Service != "" || credential.Parent != "" || credential.Depth != 0 {
			return errors.New("tgt fields are invalid")
		}
	case KindService:
		if isBlank(credential.Service) || credential.Parent == "" || credential.Depth != 0 {
			return errors.New("service credential fields are invalid")
		}
	case KindProxyGranting:
		if isBlank(credential.Service) || credential.Parent == "" {
			return errors.New("proxy granting credential fields are invalid")
		}
	case KindProxy:
		if isBlank(credential.Service) || credential.Parent == "" || credential.Depth < 1 {
			return errors.New("proxy credential fields are invalid")
		}
	default:
		return errors.New("unknown credential kind")
	}
	return nil
}

// Restore replaces the whole credential chain from a snapshot.
func (c *CasProxyGrant) Restore(data []byte) error {
	if isBlank(string(data)) {
		return fmt.Errorf("%w: empty snapshot", ErrBadSnapshot)
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if envelope.Version != snapshotVersion || envelope.Credentials == nil {
		return fmt.Errorf("%w: unsupported snapshot version", ErrBadSnapshot)
	}

	incoming := make(map[string]*Credential, len(envelope.Credentials))
	subjects := make(map[string]struct{})
	openTickets := make(map[string]int)
	for index := range envelope.Credentials {
		credential := envelope.Credentials[index]
		if err := validateSnapshotCredential(&credential); err != nil {
			return fmt.Errorf("%w: credential %d: %v", ErrBadSnapshot, index, err)
		}
		if _, exists := incoming[credential.ID]; exists {
			return fmt.Errorf("%w: duplicate credential id %q", ErrBadSnapshot, credential.ID)
		}
		incoming[credential.ID] = &credential
		subjects[credential.Subject] = struct{}{}
		if (credential.Kind == KindService || credential.Kind == KindProxy) && !credential.Redeemed {
			openTickets[credential.Subject]++
		}
	}

	children := make(map[string]map[string]struct{})
	roots := make([]string, 0)
	for id, credential := range incoming {
		if credential.Parent == "" {
			roots = append(roots, id)
			if credential.Kind != KindTGT {
				return fmt.Errorf("%w: root %q is not a tgt", ErrBadSnapshot, id)
			}
			continue
		}

		parent := incoming[credential.Parent]
		if parent == nil {
			return fmt.Errorf("%w: credential %q references missing parent %q", ErrBadSnapshot, id, credential.Parent)
		}
		if err := validateParentEdge(c.cfg, parent, credential); err != nil {
			return fmt.Errorf("%w: credential %q chain: %v", ErrBadSnapshot, id, err)
		}

		parentChildren, ok := children[credential.Parent]
		if !ok {
			parentChildren = make(map[string]struct{})
			children[credential.Parent] = parentChildren
		}
		parentChildren[id] = struct{}{}
	}

	reachable := make(map[string]struct{}, len(incoming))
	queue := roots
	for len(queue) > 0 {
		currentID := queue[0]
		queue = queue[1:]
		if _, visited := reachable[currentID]; visited {
			continue
		}
		reachable[currentID] = struct{}{}
		for childID := range children[currentID] {
			queue = append(queue, childID)
		}
	}
	if len(reachable) != len(incoming) {
		return fmt.Errorf("%w: credential chain contains a cycle or orphan", ErrBadSnapshot)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.credentials = incoming
	c.children = children
	c.subjects = subjects
	c.openTickets = openTickets
	c.sequence = envelope.Sequence
	c.stats = envelope.Stats
	c.stats.Subjects = len(c.subjects)
	c.stats.Credentials = len(c.credentials)
	return nil
}
