package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

// errNotImplemented is retained for source compatibility with the starter.
var errNotImplemented = errors.New("not implemented")

// Errors reported while registering clients, introspecting tokens, revoking
// tokens and sweeping the cache.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrClientExists    = errors.New("client already registered")
	ErrClientMissing   = errors.New("client not found")
	ErrClientLimit     = errors.New("client limit reached")
	ErrClientQuota     = errors.New("client token quota exhausted")
	ErrClientMismatch  = errors.New("token belongs to another client")
	ErrTokenMissing    = errors.New("token not found")
	ErrTokenLimit      = errors.New("token cache is full")
	ErrTokenState      = errors.New("token is not active")
	ErrClockBack       = errors.New("clock does not move forward")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Token states kept by the cache.
const (
	TokenActive  = "active"
	TokenRevoked = "revoked"
	TokenExpired = "expired"
)

// IntrospectionConfig bounds one token introspection cache.
type IntrospectionConfig struct {
	MaxTokens   int    // cached token records
	MaxClients  int    // registered clients
	MaxScopes   int    // scopes one token may carry
	TokenTTL    uint64 // ticks a cached introspection stays fresh
	SweepBudget int    // token records inspected by one sweep pass
}

// IntrospectRequest asks to introspect one token for one client.
type IntrospectRequest struct {
	Token    string
	ClientID string
	Scopes   int
}

// Client is the visible record of one registered client. Limit is the token
// quota of the client, Tokens counts its cached records and Active counts the
// records that are still fresh.
type Client struct {
	ClientID   string
	Limit      int
	Tokens     int
	Active     int
	Sequence   uint64
	Generation uint64
}

// TokenRecord is the visible record of one cached token introspection. The
// hit counter and the cache timestamps stay visible; any internal queue
// position stays inside the cache.
type TokenRecord struct {
	Token      string
	ClientID   string
	Scopes     int
	State      string
	Hits       int
	CachedAt   uint64
	Expires    uint64
	Sequence   uint64
	Generation uint64
}

// Introspection is the outcome of one introspection call.
type Introspection struct {
	Token      string
	ClientID   string
	Active     bool
	Scopes     int
	Hits       int
	CacheHit   bool
	Generation uint64
}

// RevokeReport is the outcome of revoking every active token of one client.
type RevokeReport struct {
	ClientID   string
	Revoked    int
	Generation uint64
}

// SweepReport is the outcome of one bounded cache sweep.
type SweepReport struct {
	Examined   int // token records inspected in this pass
	Evicted    int // token records removed from the cache
	Expired    int // records that expired during this pass
	Retained   int // inspected records that stayed cached
	BudgetLeft int // records the pass was allowed to inspect but did not
	Generation uint64
}

// IntrospectionStats counts the activity of one introspection cache.
type IntrospectionStats struct {
	Clients        int
	Tokens         int // cached token records
	Active         int // active and fresh token records
	Introspections int64
	CacheHits      int64
	Fills          int64
	Revoked        int64
	Expired        int64
	Evicted        int64
	Rejected       int64
	Generation     uint64
}

// clientRecord is one client plus its doubly linked token index. Registering
// and reading clients is O(1), while ClientTokens walks only this client's
// records in cache order.
type clientRecord struct {
	client Client

	prev *clientRecord
	next *clientRecord

	tokenHead *tokenRecord
	tokenTail *tokenRecord
}

// tokenRecord is linked into both the global cache order and its owner's
// client index. Deletion therefore never shifts or rescans another client's
// records. fresh is false once the clock has passed Expires, even while the
// visible state is still active awaiting the bounded sweeper.
type tokenRecord struct {
	record TokenRecord

	prev *tokenRecord
	next *tokenRecord

	clientPrev *tokenRecord
	clientNext *tokenRecord

	fresh     bool
	heapIndex int
}

// TokenIntrospectionCache arbitrates client quotas, cached introspection
// results, token states and the sweep cursor over one shared generation and
// insertion sequence.
type TokenIntrospectionCache struct {
	cfg IntrospectionConfig

	mu         sync.Mutex
	generation uint64
	sequence   uint64
	now        uint64

	clientHead *clientRecord
	clientTail *clientRecord
	clients    map[string]*clientRecord

	tokenHead *tokenRecord
	tokenTail *tokenRecord
	tokens    map[string]*tokenRecord

	// sweepCursor is the next global record to inspect. The sweep wraps to
	// tokenHead after reaching the tail, so retained records cannot starve
	// records at the front forever.
	sweepCursor *tokenRecord

	// expiryHeap contains all fresh active records, ordered by Expires. It
	// keeps AdvanceTo and ActiveCount proportional to the records that
	// actually expire instead of the whole cache.
	expiryHeap []*tokenRecord

	lastSweep SweepReport
	stats     IntrospectionStats
}

// NewTokenIntrospectionCache builds a usable, empty cache with the given
// bounds. The cache starts at generation 1 and clock 0.
func NewTokenIntrospectionCache(cfg IntrospectionConfig) *TokenIntrospectionCache {
	return &TokenIntrospectionCache{
		cfg:        cfg,
		generation: 1,
		clients:    make(map[string]*clientRecord),
		tokens:     make(map[string]*tokenRecord),
		stats:      IntrospectionStats{Generation: 1},
	}
}

// Config returns the bounds the cache was built with.
func (c *TokenIntrospectionCache) Config() IntrospectionConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

// Configure replaces the bounds, advances the generation and leaves every
// client and cached token in place. Invalid bounds are rejected unchanged.
func (c *TokenIntrospectionCache) Configure(cfg IntrospectionConfig) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !validIntrospectionConfig(cfg) {
		c.stats.Rejected++
		return ErrInvalidArgument
	}
	c.cfg = cfg
	c.generation++
	c.stats.Generation = c.generation
	return nil
}

// Generation reports the current cache generation. Configure and AdvanceTo
// advance it.
func (c *TokenIntrospectionCache) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// Now reports the current clock.
func (c *TokenIntrospectionCache) Now() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// AdvanceTo moves the clock to a tick that is not earlier than the current
// one and advances the generation. A smaller tick is rejected unchanged.
func (c *TokenIntrospectionCache) AdvanceTo(now uint64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now < c.now {
		c.stats.Rejected++
		return ErrClockBack
	}
	c.now = now
	c.generation++
	c.stats.Generation = c.generation
	c.expireFreshDueLocked()
	return nil
}

// RegisterClient registers one client with its token quota. The identifier
// must be new and the client table must have room.
func (c *TokenIntrospectionCache) RegisterClient(clientID string, limit int) (Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if clientID == "" || limit <= 0 {
		c.stats.Rejected++
		return Client{}, ErrInvalidArgument
	}
	if _, ok := c.clients[clientID]; ok {
		c.stats.Rejected++
		return Client{}, ErrClientExists
	}
	if len(c.clients) >= c.cfg.MaxClients {
		c.stats.Rejected++
		return Client{}, ErrClientLimit
	}

	c.sequence++
	client := Client{
		ClientID:   clientID,
		Limit:      limit,
		Sequence:   c.sequence,
		Generation: c.generation,
	}
	record := &clientRecord{client: client}
	if c.clientTail == nil {
		c.clientHead = record
	} else {
		c.clientTail.next = record
		record.prev = c.clientTail
	}
	c.clientTail = record
	c.clients[clientID] = record
	c.stats.Clients = len(c.clients)
	return client, nil
}

// Client reports one registered client.
func (c *TokenIntrospectionCache) Client(clientID string) (Client, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, ok := c.clients[clientID]
	if !ok {
		return Client{}, false
	}
	return record.client, true
}

// Clients reports registered clients in registration order, at most limit of
// them. A non-positive limit reports no client.
func (c *TokenIntrospectionCache) Clients(limit int) []Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	if limit <= 0 || c.clientHead == nil {
		return nil
	}
	capacity := limit
	if capacity > len(c.clients) {
		capacity = len(c.clients)
	}
	out := make([]Client, 0, capacity)
	for record := c.clientHead; record != nil && len(out) < limit; record = record.next {
		out = append(out, record.client)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ClientCount reports how many clients are registered.
func (c *TokenIntrospectionCache) ClientCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.clients)
}

// SetClientLimit replaces the token quota of one client. Existing cached
// records are never evicted; the new limit applies to later introspections.
func (c *TokenIntrospectionCache) SetClientLimit(clientID string, limit int) (Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if clientID == "" || limit <= 0 {
		c.stats.Rejected++
		return Client{}, ErrInvalidArgument
	}
	record, ok := c.clients[clientID]
	if !ok {
		c.stats.Rejected++
		return Client{}, ErrClientMissing
	}
	record.client.Limit = limit
	return record.client, nil
}

// Introspect returns the cached introspection of one token for one client,
// filling the cache on the first call. The cache lookup, the quota check, the
// record write and the client index update are one atomic step: when several
// callers race with the same token exactly one may fill the cache and the
// others observe a cache hit.
func (c *TokenIntrospectionCache) Introspect(req IntrospectRequest) (Introspection, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if req.Token == "" || req.ClientID == "" || req.Scopes < 0 || req.Scopes > c.cfg.MaxScopes {
		c.stats.Rejected++
		return Introspection{}, ErrInvalidArgument
	}
	client, ok := c.clients[req.ClientID]
	if !ok {
		c.stats.Rejected++
		return Introspection{}, ErrClientMissing
	}

	if record, ok := c.tokens[req.Token]; ok {
		if record.record.ClientID != req.ClientID {
			c.stats.Rejected++
			return Introspection{}, ErrClientMismatch
		}
		if record.record.State != TokenActive {
			c.stats.Rejected++
			return Introspection{}, ErrTokenState
		}
		if !record.fresh || c.now >= record.record.Expires {
			c.markExpiredLocked(record)
			c.stats.Rejected++
			return Introspection{}, ErrTokenState
		}

		record.record.Hits++
		c.stats.Introspections++
		c.stats.CacheHits++
		return Introspection{
			Token:      record.record.Token,
			ClientID:   record.record.ClientID,
			Active:     true,
			Scopes:     record.record.Scopes,
			Hits:       record.record.Hits,
			CacheHit:   true,
			Generation: c.generation,
		}, nil
	}

	if len(c.tokens) >= c.cfg.MaxTokens {
		c.stats.Rejected++
		return Introspection{}, ErrTokenLimit
	}
	if client.client.Tokens >= client.client.Limit {
		c.stats.Rejected++
		return Introspection{}, ErrClientQuota
	}

	c.sequence++
	expires := c.now + c.cfg.TokenTTL
	if expires < c.now {
		expires = ^uint64(0)
	}
	record := &tokenRecord{
		record: TokenRecord{
			Token:      req.Token,
			ClientID:   req.ClientID,
			Scopes:     req.Scopes,
			State:      TokenActive,
			CachedAt:   c.now,
			Expires:    expires,
			Sequence:   c.sequence,
			Generation: c.generation,
		},
		fresh:     true,
		heapIndex: -1,
	}
	c.tokens[req.Token] = record
	c.linkGlobalTokenLocked(record)
	c.linkClientTokenLocked(client, record)
	c.heapAddLocked(record)

	client.client.Tokens++
	client.client.Active++
	c.stats.Active++
	c.stats.Tokens = len(c.tokens)
	c.stats.Fills++
	c.stats.Introspections++

	return Introspection{
		Token:      req.Token,
		ClientID:   req.ClientID,
		Active:     true,
		Scopes:     req.Scopes,
		Hits:       0,
		CacheHit:   false,
		Generation: c.generation,
	}, nil
}

// Token reports one cached token record, including revoked and expired
// records that have not been swept yet.
func (c *TokenIntrospectionCache) Token(token string) (TokenRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, ok := c.tokens[token]
	if !ok {
		return TokenRecord{}, false
	}
	return c.visibleRecordLocked(record), true
}

// ClientTokens reports the cached tokens of one client in cache order, at
// most limit of them. A non-positive limit reports no token.
func (c *TokenIntrospectionCache) ClientTokens(clientID string, limit int) []TokenRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	if limit <= 0 {
		return nil
	}
	client, ok := c.clients[clientID]
	if !ok {
		return nil
	}
	capacity := limit
	if capacity > client.client.Tokens {
		capacity = client.client.Tokens
	}
	out := make([]TokenRecord, 0, capacity)
	for record := client.tokenHead; record != nil && len(out) < limit; record = record.clientNext {
		out = append(out, c.visibleRecordLocked(record))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// TokenCount reports how many token records one client has in the cache.
func (c *TokenIntrospectionCache) TokenCount(clientID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	client, ok := c.clients[clientID]
	if !ok {
		return 0
	}
	return client.client.Tokens
}

// ActiveCount reports how many fresh token records one client has in the
// cache.
func (c *TokenIntrospectionCache) ActiveCount(clientID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	client, ok := c.clients[clientID]
	if !ok {
		return 0
	}
	return client.client.Active
}

// Revoke moves one active token to the revoked state. A revoked or expired
// token cannot be revoked again.
func (c *TokenIntrospectionCache) Revoke(token string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if token == "" {
		c.stats.Rejected++
		return ErrInvalidArgument
	}
	record, ok := c.tokens[token]
	if !ok {
		c.stats.Rejected++
		return ErrTokenMissing
	}
	if record.record.State != TokenActive {
		c.stats.Rejected++
		return ErrTokenState
	}
	if !record.fresh || c.now >= record.record.Expires {
		c.markExpiredLocked(record)
		c.stats.Rejected++
		return ErrTokenState
	}
	c.revokeRecordLocked(record)
	return nil
}

// RevokeClient moves every active token of one client to the revoked state.
func (c *TokenIntrospectionCache) RevokeClient(clientID string) (RevokeReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if clientID == "" {
		c.stats.Rejected++
		return RevokeReport{}, ErrInvalidArgument
	}
	client, ok := c.clients[clientID]
	if !ok {
		c.stats.Rejected++
		return RevokeReport{}, ErrClientMissing
	}

	revoked := 0
	for record := client.tokenHead; record != nil; record = record.clientNext {
		if record.record.State != TokenActive {
			continue
		}
		if !record.fresh || c.now >= record.record.Expires {
			c.markExpiredLocked(record)
			continue
		}
		c.revokeRecordLocked(record)
		revoked++
	}
	return RevokeReport{ClientID: clientID, Revoked: revoked, Generation: c.generation}, nil
}

// Sweep removes revoked records and records whose freshness ran out at the
// current clock. One pass inspects at most SweepBudget token records and
// resumes from the previous position.
func (c *TokenIntrospectionCache) Sweep() (SweepReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	report := SweepReport{Generation: c.generation}
	if c.tokenHead == nil {
		report.BudgetLeft = c.cfg.SweepBudget
		c.lastSweep = report
		return report, nil
	}

	current := c.sweepCursor
	if current == nil {
		current = c.tokenHead
	}
	next := current
	for report.Examined < c.cfg.SweepBudget && current != nil {
		next = current.next
		report.Examined++

		evict := false
		expired := false
		switch current.record.State {
		case TokenActive:
			if !current.fresh || c.now >= current.record.Expires {
				c.markExpiredLocked(current)
				expired = true
				evict = true
			}
		case TokenExpired:
			expired = true
			evict = true
		case TokenRevoked:
			evict = true
		}

		if evict {
			report.Evicted++
			if expired {
				report.Expired++
			}
			c.removeTokenLocked(current)
		}
		current = next
	}

	report.Retained = report.Examined - report.Evicted
	report.BudgetLeft = c.cfg.SweepBudget - report.Examined
	if c.tokenHead == nil {
		c.sweepCursor = nil
	} else if next != nil {
		c.sweepCursor = next
	} else {
		c.sweepCursor = c.tokenHead
	}
	c.lastSweep = report
	c.stats.Evicted += int64(report.Evicted)
	return report, nil
}

// LastSweep reports the outcome of the latest sweep.
func (c *TokenIntrospectionCache) LastSweep() SweepReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastSweep
}

// Stats reports the counters of the cache.
func (c *TokenIntrospectionCache) Stats() IntrospectionStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	stats := c.stats
	stats.Clients = len(c.clients)
	stats.Tokens = len(c.tokens)
	stats.Generation = c.generation
	return stats
}

// introspectionSnapshot is the serialized form written by Snapshot. It stays
// unexported so callers cannot address the internal token order or the sweep
// cursor directly.
type introspectionSnapshot struct {
	Version    int
	Config     IntrospectionConfig
	Generation uint64
	Sequence   uint64
	Now        uint64
	Cursor     int
	Clients    []Client
	Tokens     []TokenRecord
	LastSweep  SweepReport
	Stats      IntrospectionStats
}

// Snapshot exports the cache as opaque bytes.
func (c *TokenIntrospectionCache) Snapshot() ([]byte, error) {
	c.mu.Lock()
	snap := introspectionSnapshot{
		Version:    1,
		Config:     c.cfg,
		Generation: c.generation,
		Sequence:   c.sequence,
		Now:        c.now,
		LastSweep:  c.lastSweep,
		Stats:      c.stats,
	}
	snap.Stats.Clients = len(c.clients)
	snap.Stats.Tokens = len(c.tokens)
	snap.Stats.Active = c.stats.Active
	snap.Stats.Generation = c.generation

	if c.clientHead != nil {
		snap.Clients = make([]Client, 0, len(c.clients))
		for record := c.clientHead; record != nil; record = record.next {
			snap.Clients = append(snap.Clients, record.client)
		}
	}
	if c.tokenHead != nil {
		snap.Tokens = make([]TokenRecord, 0, len(c.tokens))
		index := 0
		cursor := 0
		for record := c.tokenHead; record != nil; record = record.next {
			snap.Tokens = append(snap.Tokens, record.record)
			if record == c.sweepCursor {
				cursor = index
			}
			index++
		}
		snap.Cursor = cursor
	}
	c.mu.Unlock()
	return marshalIntrospectionSnapshot(snap)
}

// Restore replaces the whole cache state with one snapshot atomically. The
// snapshot carries its own bounds.
func (c *TokenIntrospectionCache) Restore(data []byte) error {
	snap, err := decodeIntrospectionSnapshot(data)
	if err != nil {
		c.mu.Lock()
		c.stats.Rejected++
		c.mu.Unlock()
		return ErrBadSnapshot
	}

	rebuilt, err := rebuildIntrospectionCache(snap)
	if err != nil {
		c.mu.Lock()
		c.stats.Rejected++
		c.mu.Unlock()
		return ErrBadSnapshot
	}

	c.mu.Lock()
	c.cfg = rebuilt.cfg
	c.generation = rebuilt.generation
	c.sequence = rebuilt.sequence
	c.now = rebuilt.now
	c.clientHead = rebuilt.clientHead
	c.clientTail = rebuilt.clientTail
	c.clients = rebuilt.clients
	c.tokenHead = rebuilt.tokenHead
	c.tokenTail = rebuilt.tokenTail
	c.tokens = rebuilt.tokens
	c.sweepCursor = rebuilt.sweepCursor
	c.expiryHeap = rebuilt.expiryHeap
	c.lastSweep = rebuilt.lastSweep
	c.stats = rebuilt.stats
	c.mu.Unlock()
	return nil
}

// validIntrospectionConfig reports whether the bounds are usable.
func validIntrospectionConfig(cfg IntrospectionConfig) bool {
	return cfg.MaxTokens > 0 &&
		cfg.MaxClients > 0 &&
		cfg.MaxScopes > 0 &&
		cfg.TokenTTL > 0 &&
		cfg.SweepBudget > 0
}

// marshalIntrospectionSnapshot encodes a snapshot.
func marshalIntrospectionSnapshot(snap introspectionSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

func decodeIntrospectionSnapshot(data []byte) (introspectionSnapshot, error) {
	var snap introspectionSnapshot
	if len(data) == 0 {
		return snap, ErrBadSnapshot
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snap); err != nil {
		return introspectionSnapshot{}, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return introspectionSnapshot{}, ErrBadSnapshot
	}
	return snap, nil
}

// rebuildIntrospectionCache validates all cross-record invariants before the
// caller installs the result. The receiver's old state is never touched until
// a complete replacement has been built.
func rebuildIntrospectionCache(snap introspectionSnapshot) (*TokenIntrospectionCache, error) {
	if snap.Version != 1 || !validIntrospectionConfig(snap.Config) || snap.Generation == 0 {
		return nil, ErrBadSnapshot
	}

	rebuilt := &TokenIntrospectionCache{
		cfg:        snap.Config,
		generation: snap.Generation,
		sequence:   snap.Sequence,
		now:        snap.Now,
		clients:    make(map[string]*clientRecord, len(snap.Clients)),
		tokens:     make(map[string]*tokenRecord, len(snap.Tokens)),
		lastSweep:  snap.LastSweep,
		stats:      snap.Stats,
	}

	seenSequences := make(map[uint64]bool, len(snap.Clients)+len(snap.Tokens))
	maxSequence := uint64(0)
	var previousClientSequence uint64
	for _, client := range snap.Clients {
		if client.ClientID == "" || client.Limit <= 0 || client.Sequence == 0 ||
			client.Generation == 0 || client.Generation > snap.Generation ||
			client.Tokens < 0 || client.Active < 0 || client.Active > client.Tokens ||
			(previousClientSequence != 0 && client.Sequence <= previousClientSequence) {
			return nil, ErrBadSnapshot
		}
		if seenSequences[client.Sequence] {
			return nil, ErrBadSnapshot
		}
		seenSequences[client.Sequence] = true
		if client.Sequence > maxSequence {
			maxSequence = client.Sequence
		}
		previousClientSequence = client.Sequence

		record := &clientRecord{client: client}
		if rebuilt.clientTail == nil {
			rebuilt.clientHead = record
		} else {
			rebuilt.clientTail.next = record
			record.prev = rebuilt.clientTail
		}
		rebuilt.clientTail = record
		rebuilt.clients[client.ClientID] = record
	}

	tokenCounts := make(map[string]int, len(snap.Clients))
	activeCounts := make(map[string]int, len(snap.Clients))
	var previousTokenSequence uint64
	expiredRecords := 0
	revokedRecords := 0
	for _, token := range snap.Tokens {
		if token.Token == "" || token.ClientID == "" || token.Sequence == 0 ||
			token.Generation == 0 || token.Generation > snap.Generation ||
			token.Scopes < 0 || token.Hits < 0 ||
			token.CachedAt > snap.Now || token.Expires <= token.CachedAt ||
			(previousTokenSequence != 0 && token.Sequence <= previousTokenSequence) {
			return nil, ErrBadSnapshot
		}
		switch token.State {
		case TokenActive, TokenRevoked, TokenExpired:
		default:
			return nil, ErrBadSnapshot
		}
		if token.State == TokenExpired && token.Expires > snap.Now {
			return nil, ErrBadSnapshot
		}
		client, ok := rebuilt.clients[token.ClientID]
		if !ok || seenSequences[token.Sequence] {
			return nil, ErrBadSnapshot
		}
		seenSequences[token.Sequence] = true
		if token.Sequence > maxSequence {
			maxSequence = token.Sequence
		}
		previousTokenSequence = token.Sequence

		fresh := token.State == TokenActive && token.Expires > snap.Now
		record := &tokenRecord{record: token, fresh: fresh, heapIndex: -1}
		rebuilt.tokens[token.Token] = record
		rebuilt.linkGlobalToken(record)
		rebuilt.linkClientToken(client, record)
		if fresh {
			rebuilt.heapAdd(record)
		}
		tokenCounts[token.ClientID]++
		if fresh {
			activeCounts[token.ClientID]++
		}
		switch token.State {
		case TokenExpired:
			expiredRecords++
		case TokenRevoked:
			revokedRecords++
		}
	}

	for clientID, client := range rebuilt.clients {
		if client.client.Tokens != tokenCounts[clientID] || client.client.Active != activeCounts[clientID] {
			return nil, ErrBadSnapshot
		}
	}
	if snap.Sequence != maxSequence || snap.Stats.Generation != snap.Generation ||
		snap.Stats.Clients != len(snap.Clients) || snap.Stats.Tokens != len(snap.Tokens) ||
		snap.Stats.Active != totalActiveCount(activeCounts) ||
		snap.Stats.Introspections < 0 || snap.Stats.CacheHits < 0 || snap.Stats.Fills < 0 ||
		snap.Stats.Revoked < 0 || snap.Stats.Expired < 0 || snap.Stats.Evicted < 0 || snap.Stats.Rejected < 0 ||
		snap.Stats.Introspections != snap.Stats.CacheHits+snap.Stats.Fills ||
		snap.Stats.Fills < int64(len(snap.Tokens)) ||
		snap.Stats.Expired < int64(expiredRecords) || snap.Stats.Revoked < int64(revokedRecords) ||
		!validSweepReport(snap.LastSweep, snap.Generation) {
		return nil, ErrBadSnapshot
	}

	if len(snap.Tokens) == 0 {
		if snap.Cursor != 0 || rebuilt.tokenHead != nil {
			return nil, ErrBadSnapshot
		}
	} else {
		if snap.Cursor < 0 || snap.Cursor >= len(snap.Tokens) {
			return nil, ErrBadSnapshot
		}
		cursor := rebuilt.tokenHead
		for i := 0; i < snap.Cursor && cursor != nil; i++ {
			cursor = cursor.next
		}
		if cursor == nil {
			return nil, ErrBadSnapshot
		}
		rebuilt.sweepCursor = cursor
	}

	return rebuilt, nil
}

func validSweepReport(report SweepReport, generation uint64) bool {
	if report.Examined < 0 || report.Evicted < 0 || report.Expired < 0 ||
		report.Retained < 0 || report.BudgetLeft < 0 ||
		report.Generation > generation ||
		report.Evicted > report.Examined || report.Expired > report.Evicted ||
		report.Retained != report.Examined-report.Evicted {
		return false
	}
	return true
}

func totalActiveCount(counts map[string]int) int {
	total := 0
	for _, count := range counts {
		total += count
	}
	return total
}

func (c *TokenIntrospectionCache) visibleRecordLocked(record *tokenRecord) TokenRecord {
	view := record.record
	if view.State == TokenActive && !record.fresh {
		view.State = TokenExpired
	}
	return view
}

func (c *TokenIntrospectionCache) linkGlobalTokenLocked(record *tokenRecord) {
	c.linkGlobalToken(record)
}

func (c *TokenIntrospectionCache) linkGlobalToken(record *tokenRecord) {
	if c.tokenTail == nil {
		c.tokenHead = record
	} else {
		c.tokenTail.next = record
		record.prev = c.tokenTail
	}
	c.tokenTail = record
	if c.sweepCursor == nil {
		c.sweepCursor = c.tokenHead
	}
}

func (c *TokenIntrospectionCache) linkClientTokenLocked(client *clientRecord, record *tokenRecord) {
	c.linkClientToken(client, record)
}

func (c *TokenIntrospectionCache) linkClientToken(client *clientRecord, record *tokenRecord) {
	if client.tokenTail == nil {
		client.tokenHead = record
	} else {
		client.tokenTail.clientNext = record
		record.clientPrev = client.tokenTail
	}
	client.tokenTail = record
}

func (c *TokenIntrospectionCache) removeTokenLocked(record *tokenRecord) {
	if record.fresh {
		c.heapRemoveLocked(record)
		record.fresh = false
		c.changeActiveLocked(record, -1)
	}

	if record.prev == nil {
		c.tokenHead = record.next
	} else {
		record.prev.next = record.next
	}
	if record.next == nil {
		c.tokenTail = record.prev
	} else {
		record.next.prev = record.prev
	}

	client := c.clients[record.record.ClientID]
	if client != nil {
		if record.clientPrev == nil {
			client.tokenHead = record.clientNext
		} else {
			record.clientPrev.clientNext = record.clientNext
		}
		if record.clientNext == nil {
			client.tokenTail = record.clientPrev
		} else {
			record.clientNext.clientPrev = record.clientPrev
		}
		client.client.Tokens--
	}

	delete(c.tokens, record.record.Token)
	c.stats.Tokens = len(c.tokens)
	record.prev = nil
	record.next = nil
	record.clientPrev = nil
	record.clientNext = nil
	record.heapIndex = -1
}

func (c *TokenIntrospectionCache) revokeRecordLocked(record *tokenRecord) {
	if record.fresh {
		c.heapRemoveLocked(record)
		record.fresh = false
		c.changeActiveLocked(record, -1)
	}
	record.record.State = TokenRevoked
	c.stats.Revoked++
}

// markExpiredLocked transitions the visible state to expired. Freshness was
// already counted at AdvanceTo when present; the fallback covers defensive
// calls after a restored or externally inconsistent clock.
func (c *TokenIntrospectionCache) markExpiredLocked(record *tokenRecord) {
	if record.record.State != TokenActive {
		return
	}
	if record.fresh {
		c.heapRemoveLocked(record)
		record.fresh = false
		c.changeActiveLocked(record, -1)
		c.stats.Expired++
	}
	record.record.State = TokenExpired
}

func (c *TokenIntrospectionCache) changeActiveLocked(record *tokenRecord, delta int) {
	if delta == 0 {
		return
	}
	client := c.clients[record.record.ClientID]
	if client != nil {
		client.client.Active += delta
	}
	c.stats.Active += delta
}

func (c *TokenIntrospectionCache) expireFreshDueLocked() {
	for len(c.expiryHeap) > 0 && c.expiryHeap[0].record.Expires <= c.now {
		record := c.heapRemoveRootLocked()
		if !record.fresh || record.record.State != TokenActive {
			record.fresh = false
			continue
		}
		record.fresh = false
		c.changeActiveLocked(record, -1)
		c.stats.Expired++
	}
}

func (c *TokenIntrospectionCache) heapLessLocked(left, right *tokenRecord) bool {
	if left.record.Expires != right.record.Expires {
		return left.record.Expires < right.record.Expires
	}
	return left.record.Sequence < right.record.Sequence
}

func (c *TokenIntrospectionCache) heapSwapLocked(i, j int) {
	c.expiryHeap[i], c.expiryHeap[j] = c.expiryHeap[j], c.expiryHeap[i]
	c.expiryHeap[i].heapIndex = i
	c.expiryHeap[j].heapIndex = j
}

func (c *TokenIntrospectionCache) heapAddLocked(record *tokenRecord) {
	c.heapAdd(record)
}

func (c *TokenIntrospectionCache) heapAdd(record *tokenRecord) {
	record.heapIndex = len(c.expiryHeap)
	c.expiryHeap = append(c.expiryHeap, record)
	c.heapUpLocked(record.heapIndex)
}

func (c *TokenIntrospectionCache) heapUpLocked(index int) {
	for index > 0 {
		parent := (index - 1) / 2
		if !c.heapLessLocked(c.expiryHeap[index], c.expiryHeap[parent]) {
			break
		}
		c.heapSwapLocked(index, parent)
		index = parent
	}
}

func (c *TokenIntrospectionCache) heapDownLocked(index int) {
	size := len(c.expiryHeap)
	for {
		left := index*2 + 1
		if left >= size {
			return
		}
		smallest := left
		right := left + 1
		if right < size && c.heapLessLocked(c.expiryHeap[right], c.expiryHeap[left]) {
			smallest = right
		}
		if !c.heapLessLocked(c.expiryHeap[smallest], c.expiryHeap[index]) {
			return
		}
		c.heapSwapLocked(index, smallest)
		index = smallest
	}
}

func (c *TokenIntrospectionCache) heapRemoveLocked(record *tokenRecord) {
	index := record.heapIndex
	if index < 0 || index >= len(c.expiryHeap) || c.expiryHeap[index] != record {
		record.heapIndex = -1
		return
	}
	last := len(c.expiryHeap) - 1
	replacement := c.expiryHeap[last]
	c.expiryHeap[last] = nil
	c.expiryHeap = c.expiryHeap[:last]
	record.heapIndex = -1
	if index == last {
		return
	}
	c.expiryHeap[index] = replacement
	replacement.heapIndex = index
	if index > 0 && c.heapLessLocked(replacement, c.expiryHeap[(index-1)/2]) {
		c.heapUpLocked(index)
	} else {
		c.heapDownLocked(index)
	}
}

func (c *TokenIntrospectionCache) heapRemoveRootLocked() *tokenRecord {
	record := c.expiryHeap[0]
	c.heapRemoveLocked(record)
	return record
}
