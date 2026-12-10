package task

import (
	"container/heap"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the assertion exchange gate.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrClientLimit      = errors.New("client capacity reached")
	ErrClientUnknown    = errors.New("client is not known")
	ErrKeyLimit         = errors.New("key capacity reached")
	ErrKeyExists        = errors.New("key is already registered")
	ErrKeyUnknown       = errors.New("key is not registered")
	ErrKeyRetired       = errors.New("key has been retired")
	ErrEpochMismatch    = errors.New("epoch does not match the key generation")
	ErrAudienceMismatch = errors.New("token audience does not match")
	ErrAssertionReplay  = errors.New("assertion has already been exchanged")
	ErrTokenUnknown     = errors.New("token is not known")
	ErrTokenRevoked     = errors.New("token has been revoked")
	ErrTokenExpired     = errors.New("token has expired")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Key states kept by the gate.
const (
	KeyActive  = "active"
	KeyRetired = "retired"
)

// Verdict reasons reported for one token check.
const (
	ReasonValid    = "valid"
	ReasonRevoked  = "revoked"
	ReasonExpired  = "expired"
	ReasonAudience = "audience-mismatch"
)

// ExchangeConfig bounds one gate. KeysPerClient is how many key identifiers one
// client holds, MaxClients how many clients the gate holds and TokenTTL how many
// rounds a granted token stays valid.
type ExchangeConfig struct {
	KeysPerClient int
	MaxClients    int
	TokenTTL      int
}

// ClientKey is the visible state of one registered key identifier.
type ClientKey struct {
	ClientID  string
	KID       string
	Public    string
	Epoch     uint64
	State     string
	Exchanges int64
}

// ClientAssertion is one exchange request.
type ClientAssertion struct {
	ClientID string
	KID      string
	Audience string
	JTI      string
	Epoch    uint64
}

// TokenGrant is one issued access token.
type TokenGrant struct {
	ClientID  string
	KID       string
	Audience  string
	Token     string
	Epoch     uint64
	ExpiresIn int
	Serial    uint64
}

// TokenVerdict is the outcome of one token check.
type TokenVerdict struct {
	Token    string
	ClientID string
	KID      string
	Audience string
	Epoch    uint64
	Valid    bool
	Reason   string
}

// RetireReport is the outcome of one key or client retirement.
type RetireReport struct {
	ClientID   string
	KID        string
	Epoch      uint64
	Tokens     int
	Keys       int
	Generation uint64
}

// CompactReport is the outcome of one bounded compaction pass.
type CompactReport struct {
	Examined      int
	KeysDropped   int
	TokensDropped int
	Generation    uint64
}

// ExchangeAudit is a consistency read of the gate.
type ExchangeAudit struct {
	Clients      int
	Keys         int
	Active       int
	Retired      int
	Tokens       int
	Inconsistent int
	Generation   uint64
}

// ExchangeStats counts the activity of one gate.
type ExchangeStats struct {
	Clients       int
	Keys          int
	Active        int
	Retired       int
	Tokens        int
	Exchanges     int64
	Checks        int64
	Valid         int64
	RetiredDrops  int64
	EpochDrops    int64
	AudienceDrops int64
	ReplayDrops   int64
	Unknown       int64
	Rejected      int64
	Generation    uint64
}

const (
	snapshotMagic    = "gsb/batch67-go-security-client-assertion-kid/snapshot/v1"
	compactKeyItem   = uint8(1)
	compactTokenItem = uint8(2)

	tokenStateLive    = "live"
	tokenStateRevoked = ReasonRevoked
	tokenStateExpired = ReasonExpired
)

type keyRecord struct {
	ClientID      string   `json:"client_id"`
	KID           string   `json:"kid"`
	Public        string   `json:"public"`
	Epoch         uint64   `json:"epoch"`
	State         string   `json:"state"`
	Exchanges     int64    `json:"exchanges"`
	RetiredTokens []string `json:"retired_tokens,omitempty"`
}

func (k *keyRecord) view() ClientKey {
	return ClientKey{
		ClientID:  k.ClientID,
		KID:       k.KID,
		Public:    k.Public,
		Epoch:     k.Epoch,
		State:     k.State,
		Exchanges: k.Exchanges,
	}
}

type clientState struct {
	ID         string
	Epoch      uint64
	NextSerial uint64
	keys       map[string]*keyRecord
	assertions map[string]struct{}
	liveTokens map[string]*tokenRecord
}

type tokenRecord struct {
	Grant     TokenGrant `json:"grant"`
	State     string     `json:"state"`
	ExpiresAt uint64     `json:"expires_at"`
}

type tokenTombstone struct {
	Token    string `json:"token"`
	ClientID string `json:"client_id"`
	KID      string `json:"kid"`
	Audience string `json:"audience"`
	Epoch    uint64 `json:"epoch"`
	Reason   string `json:"reason"`
}

type roundHeap []uint64

func (h roundHeap) Len() int           { return len(h) }
func (h roundHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h roundHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }

func (h *roundHeap) Push(value any) {
	*h = append(*h, value.(uint64))
}

func (h *roundHeap) Pop() any {
	old := *h
	n := len(old)
	value := old[n-1]
	*h = old[:n-1]
	return value
}

type compactItem struct {
	kind  uint8
	key   *keyRecord
	token *tokenRecord
}

type snapshotClient struct {
	ID         string       `json:"id"`
	Epoch      uint64       `json:"epoch"`
	NextSerial uint64       `json:"next_serial"`
	Keys       []*keyRecord `json:"keys"`
	Assertions []string     `json:"assertions"`
}

type snapshotQueueItem struct {
	Kind     string `json:"kind"`
	ClientID string `json:"client_id,omitempty"`
	KID      string `json:"kid,omitempty"`
	Token    string `json:"token,omitempty"`
}

type snapshotData struct {
	Magic         string              `json:"magic"`
	Version       int                 `json:"version"`
	Config        ExchangeConfig      `json:"config"`
	Generation    uint64              `json:"generation"`
	Stats         ExchangeStats       `json:"stats"`
	Round         uint64              `json:"round"`
	Clients       []snapshotClient    `json:"clients"`
	Tokens        []*tokenRecord      `json:"tokens"`
	Tombstones    []tokenTombstone    `json:"tombstones"`
	ExpiryBuckets map[uint64][]string `json:"expiry_buckets"`
	CompactQueue  []snapshotQueueItem `json:"compact_queue"`
}

// AssertionExchangeGate arbitrates clients, key generations and the token ledger
// that exchange, check, retirement and compaction share.
type AssertionExchangeGate struct {
	cfg        ExchangeConfig
	mu         sync.Mutex
	generation uint64
	stats      ExchangeStats

	round         uint64
	clients       map[string]*clientState
	tokens        map[string]*tokenRecord
	tombstones    map[string]tokenTombstone
	expiryBuckets map[uint64]map[string]struct{}
	expiryHeap    roundHeap
	compactQueue  []compactItem
	compactHead   int
}

// NewAssertionExchangeGate builds an empty gate at generation 1.
func NewAssertionExchangeGate(cfg ExchangeConfig) *AssertionExchangeGate {
	return &AssertionExchangeGate{
		cfg:           cfg,
		generation:    1,
		stats:         ExchangeStats{Generation: 1},
		clients:       make(map[string]*clientState),
		tokens:        make(map[string]*tokenRecord),
		tombstones:    make(map[string]tokenTombstone),
		expiryBuckets: make(map[uint64]map[string]struct{}),
	}
}

func validExchangeConfig(cfg ExchangeConfig) bool {
	return cfg.KeysPerClient > 0 && cfg.MaxClients > 0 && cfg.TokenTTL > 0
}

func (g *AssertionExchangeGate) syncGaugesLocked() {
	keys := 0
	active := 0
	retired := 0
	tokens := 0
	for _, client := range g.clients {
		tokens += len(client.liveTokens)
		for _, key := range client.keys {
			keys++
			switch key.State {
			case KeyActive:
				active++
			case KeyRetired:
				retired++
			}
		}
	}
	g.stats.Clients = len(g.clients)
	g.stats.Keys = keys
	g.stats.Active = active
	g.stats.Retired = retired
	g.stats.Tokens = tokens
	g.stats.Generation = g.generation
}

// Config returns the bounds the gate was built with.
func (g *AssertionExchangeGate) Config() ExchangeConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// Generation reports the current index generation.
func (g *AssertionExchangeGate) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// Stats returns the counters of the gate.
func (g *AssertionExchangeGate) Stats() ExchangeStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.syncGaugesLocked()
	return g.stats
}

// ClientCount reports how many clients the gate holds.
func (g *AssertionExchangeGate) ClientCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.clients)
}

// KeyCount reports how many key identifiers one client holds, retired ones
// included.
func (g *AssertionExchangeGate) KeyCount(clientID string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	client := g.clients[clientID]
	if client == nil {
		return 0
	}
	return len(client.keys)
}

// TokenCount reports how many live tokens one client holds.
func (g *AssertionExchangeGate) TokenCount(clientID string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	client := g.clients[clientID]
	if client == nil {
		return 0
	}
	return len(client.liveTokens)
}

// Key reports one registered key identifier.
func (g *AssertionExchangeGate) Key(clientID, kid string) (ClientKey, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	client := g.clients[clientID]
	if client == nil {
		return ClientKey{}, false
	}
	key := client.keys[kid]
	if key == nil {
		return ClientKey{}, false
	}
	return key.view(), true
}

// Keys reports every key identifier of one client in ascending order, retired
// ones included until compaction.
func (g *AssertionExchangeGate) Keys(clientID string) []ClientKey {
	g.mu.Lock()
	defer g.mu.Unlock()
	client := g.clients[clientID]
	if client == nil {
		return nil
	}
	keys := make([]ClientKey, 0, len(client.keys))
	for _, key := range client.keys {
		keys = append(keys, key.view())
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].KID < keys[j].KID })
	return keys
}

// Tokens reports every live token of one client in ascending serial order.
func (g *AssertionExchangeGate) Tokens(clientID string) []TokenGrant {
	g.mu.Lock()
	defer g.mu.Unlock()
	client := g.clients[clientID]
	if client == nil {
		return nil
	}
	grants := make([]TokenGrant, 0, len(client.liveTokens))
	for _, record := range client.liveTokens {
		grants = append(grants, record.Grant)
	}
	sort.Slice(grants, func(i, j int) bool {
		if grants[i].Serial != grants[j].Serial {
			return grants[i].Serial < grants[j].Serial
		}
		return grants[i].Token < grants[j].Token
	})
	return grants
}

// RegisterKey registers one key identifier for a client.
func (g *AssertionExchangeGate) RegisterKey(clientID, kid, public string) (ClientKey, error) {
	if clientID == "" || kid == "" || public == "" {
		return ClientKey{}, ErrInvalidArgument
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	client := g.clients[clientID]
	if client == nil {
		if len(g.clients) >= g.cfg.MaxClients {
			return ClientKey{}, ErrClientLimit
		}
		client = &clientState{
			ID:         clientID,
			Epoch:      1,
			NextSerial: 1,
			keys:       make(map[string]*keyRecord),
			assertions: make(map[string]struct{}),
			liveTokens: make(map[string]*tokenRecord),
		}
		g.clients[clientID] = client
	}

	if _, exists := client.keys[kid]; exists {
		return ClientKey{}, ErrKeyExists
	}
	if len(client.keys) >= g.cfg.KeysPerClient {
		return ClientKey{}, ErrKeyLimit
	}

	key := &keyRecord{
		ClientID: clientID,
		KID:      kid,
		Public:   public,
		Epoch:    client.Epoch,
		State:    KeyActive,
	}
	client.keys[kid] = key
	return key.view(), nil
}

func (g *AssertionExchangeGate) removeExpiryLocked(record *tokenRecord) {
	bucket := g.expiryBuckets[record.ExpiresAt]
	if bucket == nil {
		return
	}
	delete(bucket, record.Grant.Token)
	if len(bucket) == 0 {
		delete(g.expiryBuckets, record.ExpiresAt)
	}
}

func (g *AssertionExchangeGate) addExpiryLocked(record *tokenRecord) {
	expiresAt := record.ExpiresAt
	bucket := g.expiryBuckets[expiresAt]
	if bucket == nil {
		bucket = make(map[string]struct{})
		g.expiryBuckets[expiresAt] = bucket
		heap.Push(&g.expiryHeap, expiresAt)
	}
	bucket[record.Grant.Token] = struct{}{}
}

func (g *AssertionExchangeGate) revokeRecordLocked(record *tokenRecord) {
	record.State = tokenStateRevoked
	g.removeExpiryLocked(record)
	if client := g.clients[record.Grant.ClientID]; client != nil {
		delete(client.liveTokens, record.Grant.Token)
	}
}

func (g *AssertionExchangeGate) invalidateKeyTokensLocked(client *clientState, key *keyRecord) int {
	invalidated := 0
	for tokenID, record := range client.liveTokens {
		if record.State != tokenStateLive || record.Grant.KID != key.KID {
			continue
		}
		g.revokeRecordLocked(record)
		key.RetiredTokens = append(key.RetiredTokens, tokenID)
		invalidated++
	}
	return invalidated
}

// RetireKey retires one active key identifier at the epoch the caller observed
// and advances the client key generation. Tokens issued under the retired
// identifier are invalidated.
func (g *AssertionExchangeGate) RetireKey(clientID, kid string, epoch uint64) (RetireReport, error) {
	if clientID == "" || kid == "" {
		return RetireReport{}, ErrInvalidArgument
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	client := g.clients[clientID]
	if client == nil {
		return RetireReport{}, ErrClientUnknown
	}
	key := client.keys[kid]
	if key == nil {
		return RetireReport{}, ErrKeyUnknown
	}
	if key.State == KeyRetired {
		return RetireReport{}, ErrKeyRetired
	}
	if epoch != client.Epoch {
		return RetireReport{}, ErrEpochMismatch
	}

	key.State = KeyRetired
	client.Epoch++
	tokensInvalidated := g.invalidateKeyTokensLocked(client, key)
	g.compactQueue = append(g.compactQueue, compactItem{kind: compactKeyItem, key: key})
	g.generation += 2
	g.stats.Generation = g.generation

	return RetireReport{
		ClientID:   clientID,
		KID:        kid,
		Epoch:      client.Epoch,
		Tokens:     tokensInvalidated,
		Keys:       1,
		Generation: g.generation,
	}, nil
}

// RetireClient retires every active key identifier of one client, advances the
// client key generation and invalidates every token of the client.
func (g *AssertionExchangeGate) RetireClient(clientID string) (RetireReport, error) {
	if clientID == "" {
		return RetireReport{}, ErrInvalidArgument
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	client := g.clients[clientID]
	if client == nil {
		return RetireReport{}, ErrClientUnknown
	}

	retiredKeys := 0
	tokensInvalidated := 0
	for _, key := range client.keys {
		if key.State != KeyActive {
			continue
		}
		key.State = KeyRetired
		tokensInvalidated += g.invalidateKeyTokensLocked(client, key)
		g.compactQueue = append(g.compactQueue, compactItem{kind: compactKeyItem, key: key})
		retiredKeys++
	}

	if retiredKeys > 0 {
		client.Epoch++
		g.generation += 2
		g.stats.Generation = g.generation
	}

	return RetireReport{
		ClientID:   clientID,
		KID:        "",
		Epoch:      client.Epoch,
		Tokens:     tokensInvalidated,
		Keys:       retiredKeys,
		Generation: g.generation,
	}, nil
}

func (g *AssertionExchangeGate) exchangeLocked(clientID, kid, audience, jti string, epoch uint64) (TokenGrant, error) {
	if clientID == "" || kid == "" || audience == "" || jti == "" {
		g.stats.Rejected++
		return TokenGrant{}, ErrInvalidArgument
	}

	client := g.clients[clientID]
	if client == nil {
		g.stats.Rejected++
		g.stats.Unknown++
		return TokenGrant{}, ErrClientUnknown
	}
	key := client.keys[kid]
	if key == nil {
		g.stats.Rejected++
		g.stats.Unknown++
		return TokenGrant{}, ErrKeyUnknown
	}
	if key.State == KeyRetired {
		g.stats.Rejected++
		g.stats.RetiredDrops++
		return TokenGrant{}, ErrKeyRetired
	}
	if epoch != client.Epoch {
		g.stats.Rejected++
		g.stats.EpochDrops++
		return TokenGrant{}, ErrEpochMismatch
	}
	if _, seen := client.assertions[jti]; seen {
		g.stats.Rejected++
		g.stats.ReplayDrops++
		return TokenGrant{}, ErrAssertionReplay
	}

	serial := client.NextSerial
	client.NextSerial++
	token := fmt.Sprintf("tok:%s:%s:%d", client.ID, key.KID, serial)
	grant := TokenGrant{
		ClientID:  client.ID,
		KID:       key.KID,
		Audience:  audience,
		Token:     token,
		Epoch:     client.Epoch,
		ExpiresIn: g.cfg.TokenTTL,
		Serial:    serial,
	}
	record := &tokenRecord{
		Grant:     grant,
		State:     tokenStateLive,
		ExpiresAt: g.round + uint64(g.cfg.TokenTTL),
	}

	g.tokens[token] = record
	client.liveTokens[token] = record
	client.assertions[jti] = struct{}{}
	key.Exchanges++
	g.addExpiryLocked(record)
	g.stats.Exchanges++
	return grant, nil
}

// Exchange turns one client assertion into one audience-bound access token.
func (g *AssertionExchangeGate) Exchange(clientID, kid, audience, jti string, epoch uint64) (TokenGrant, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.exchangeLocked(clientID, kid, audience, jti, epoch)
}

// ExchangeBatch exchanges every assertion in order and stops at the first
// rejected assertion.
func (g *AssertionExchangeGate) ExchangeBatch(assertions []ClientAssertion) ([]TokenGrant, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	grants := make([]TokenGrant, 0, len(assertions))
	for _, assertion := range assertions {
		grant, err := g.exchangeLocked(
			assertion.ClientID,
			assertion.KID,
			assertion.Audience,
			assertion.JTI,
			assertion.Epoch,
		)
		if err != nil {
			return grants, err
		}
		grants = append(grants, grant)
	}
	return grants, nil
}

// CheckToken validates one token for one audience.
func (g *AssertionExchangeGate) CheckToken(token, audience string) (TokenVerdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if token == "" {
		g.stats.Rejected++
		return TokenVerdict{}, ErrInvalidArgument
	}

	record, known := g.tokens[token]
	if !known {
		tombstone, archived := g.tombstones[token]
		if !archived {
			g.stats.Unknown++
			return TokenVerdict{}, ErrTokenUnknown
		}
		g.stats.Checks++
		g.stats.Rejected++
		verdict := TokenVerdict{
			Token:    token,
			ClientID: tombstone.ClientID,
			KID:      tombstone.KID,
			Audience: tombstone.Audience,
			Epoch:    tombstone.Epoch,
			Valid:    false,
			Reason:   tombstone.Reason,
		}
		if tombstone.Reason == ReasonExpired {
			return verdict, ErrTokenExpired
		}
		return verdict, ErrTokenRevoked
	}

	g.stats.Checks++
	verdict := TokenVerdict{
		Token:    token,
		ClientID: record.Grant.ClientID,
		KID:      record.Grant.KID,
		Audience: record.Grant.Audience,
		Epoch:    record.Grant.Epoch,
		Valid:    false,
	}

	if record.State == tokenStateRevoked {
		g.stats.Rejected++
		verdict.Reason = ReasonRevoked
		return verdict, ErrTokenRevoked
	}
	if record.State == tokenStateExpired || g.round >= record.ExpiresAt {
		g.stats.Rejected++
		verdict.Reason = ReasonExpired
		return verdict, ErrTokenExpired
	}
	if audience != record.Grant.Audience {
		g.stats.AudienceDrops++
		g.stats.Rejected++
		verdict.Reason = ReasonAudience
		return verdict, ErrAudienceMismatch
	}

	g.stats.Valid++
	verdict.Valid = true
	verdict.Reason = ReasonValid
	return verdict, nil
}

// RevokeToken revokes one token. It reports whether the token was live.
func (g *AssertionExchangeGate) RevokeToken(token string) (bool, error) {
	if token == "" {
		return false, ErrInvalidArgument
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	record, exists := g.tokens[token]
	if !exists {
		if _, archived := g.tombstones[token]; archived {
			return false, nil
		}
		return false, ErrTokenUnknown
	}
	if record.State != tokenStateLive {
		return false, nil
	}

	g.revokeRecordLocked(record)
	return true, nil
}

// RevokeClient revokes every live token of one client and reports how many were
// revoked.
func (g *AssertionExchangeGate) RevokeClient(clientID string) (int, error) {
	if clientID == "" {
		return 0, ErrInvalidArgument
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	client := g.clients[clientID]
	if client == nil {
		return 0, ErrClientUnknown
	}

	revoked := 0
	for tokenID, record := range client.liveTokens {
		if record.State != tokenStateLive {
			delete(client.liveTokens, tokenID)
			continue
		}
		g.revokeRecordLocked(record)
		revoked++
	}
	return revoked, nil
}

// AdvanceRound ages every live token by the given number of rounds.
func (g *AssertionExchangeGate) AdvanceRound(rounds int) (int, error) {
	if rounds <= 0 {
		return 0, ErrInvalidArgument
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	targetRound := g.round + uint64(rounds)
	g.round = targetRound
	expired := 0

	for g.expiryHeap.Len() > 0 && g.expiryHeap[0] <= targetRound {
		expiresAt := heap.Pop(&g.expiryHeap).(uint64)
		bucket := g.expiryBuckets[expiresAt]
		if len(bucket) == 0 {
			continue
		}
		delete(g.expiryBuckets, expiresAt)
		for tokenID := range bucket {
			record := g.tokens[tokenID]
			if record == nil || record.State != tokenStateLive {
				continue
			}
			record.State = tokenStateExpired
			if client := g.clients[record.Grant.ClientID]; client != nil {
				delete(client.liveTokens, tokenID)
			}
			g.compactQueue = append(g.compactQueue, compactItem{kind: compactTokenItem, token: record})
			expired++
		}
	}
	return expired, nil
}

func (g *AssertionExchangeGate) moveTombstoneLocked(record *tokenRecord) {
	reason := ReasonRevoked
	if record.State == tokenStateExpired {
		reason = ReasonExpired
	}
	g.tombstones[record.Grant.Token] = tokenTombstone{
		Token:    record.Grant.Token,
		ClientID: record.Grant.ClientID,
		KID:      record.Grant.KID,
		Audience: record.Grant.Audience,
		Epoch:    record.Grant.Epoch,
		Reason:   reason,
	}
}

// Compact removes at most KeysPerClient retired key identifiers and the
// tokens they invalidated, together with expired token records in the bounded
// work queue.
func (g *AssertionExchangeGate) Compact() (CompactReport, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	budget := g.cfg.KeysPerClient
	if budget <= 0 {
		return CompactReport{Generation: g.generation}, ErrInvalidArgument
	}

	report := CompactReport{Generation: g.generation}
	for report.Examined < budget && g.compactHead < len(g.compactQueue) {
		item := g.compactQueue[g.compactHead]
		g.compactQueue[g.compactHead] = compactItem{}
		g.compactHead++
		report.Examined++

		switch item.kind {
		case compactKeyItem:
			key := item.key
			client := g.clients[key.ClientID]
			if client == nil || client.keys[key.KID] != key || key.State != KeyRetired {
				continue
			}
			delete(client.keys, key.KID)
			report.KeysDropped++
			for _, tokenID := range key.RetiredTokens {
				if record := g.tokens[tokenID]; record != nil {
					g.moveTombstoneLocked(record)
					delete(g.tokens, tokenID)
					report.TokensDropped++
				} else if _, archived := g.tombstones[tokenID]; archived {
					report.TokensDropped++
				}
			}
			key.RetiredTokens = nil

		case compactTokenItem:
			record := item.token
			if record == nil || record.State != tokenStateExpired {
				continue
			}
			g.moveTombstoneLocked(record)
			delete(g.tokens, record.Grant.Token)
			report.TokensDropped++
		}
	}

	if g.compactHead == len(g.compactQueue) {
		g.compactQueue = g.compactQueue[:0]
		g.compactHead = 0
	}

	if report.KeysDropped > 0 || report.TokensDropped > 0 {
		g.generation++
		g.stats.Generation = g.generation
		report.Generation = g.generation
	}
	return report, nil
}

// Configure replaces the bounds.
func (g *AssertionExchangeGate) Configure(cfg ExchangeConfig) error {
	if !validExchangeConfig(cfg) {
		return ErrInvalidArgument
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if cfg.MaxClients < len(g.clients) {
		return ErrInvalidArgument
	}
	for _, client := range g.clients {
		if cfg.KeysPerClient < len(client.keys) {
			return ErrInvalidArgument
		}
	}

	g.cfg = cfg
	g.generation++
	g.stats.Generation = g.generation
	return nil
}

// AssertionSeen reports whether one assertion identifier was already exchanged
// by one client.
func (g *AssertionExchangeGate) AssertionSeen(clientID, jti string) (bool, error) {
	if clientID == "" || jti == "" {
		return false, ErrInvalidArgument
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	client := g.clients[clientID]
	if client == nil {
		return false, ErrClientUnknown
	}
	_, seen := client.assertions[jti]
	return seen, nil
}

func (g *AssertionExchangeGate) buildSnapshotLocked() snapshotData {
	g.syncGaugesLocked()

	snapshot := snapshotData{
		Magic:         snapshotMagic,
		Version:       1,
		Config:        g.cfg,
		Generation:    g.generation,
		Stats:         g.stats,
		Round:         g.round,
		ExpiryBuckets: make(map[uint64][]string, len(g.expiryBuckets)),
	}

	for _, client := range g.clients {
		clientSnapshot := snapshotClient{
			ID:         client.ID,
			Epoch:      client.Epoch,
			NextSerial: client.NextSerial,
			Keys:       make([]*keyRecord, 0, len(client.keys)),
			Assertions: make([]string, 0, len(client.assertions)),
		}
		for _, key := range client.keys {
			clientSnapshot.Keys = append(clientSnapshot.Keys, key)
		}
		sort.Slice(clientSnapshot.Keys, func(i, j int) bool {
			return clientSnapshot.Keys[i].KID < clientSnapshot.Keys[j].KID
		})
		for jti := range client.assertions {
			clientSnapshot.Assertions = append(clientSnapshot.Assertions, jti)
		}
		sort.Strings(clientSnapshot.Assertions)
		snapshot.Clients = append(snapshot.Clients, clientSnapshot)
	}

	for _, record := range g.tokens {
		snapshot.Tokens = append(snapshot.Tokens, record)
	}
	sort.Slice(snapshot.Tokens, func(i, j int) bool {
		return snapshot.Tokens[i].Grant.Token < snapshot.Tokens[j].Grant.Token
	})

	for _, tombstone := range g.tombstones {
		snapshot.Tombstones = append(snapshot.Tombstones, tombstone)
	}
	sort.Slice(snapshot.Tombstones, func(i, j int) bool {
		return snapshot.Tombstones[i].Token < snapshot.Tombstones[j].Token
	})

	for expiresAt, ids := range g.expiryBuckets {
		values := make([]string, 0, len(ids))
		for tokenID := range ids {
			values = append(values, tokenID)
		}
		sort.Strings(values)
		snapshot.ExpiryBuckets[expiresAt] = values
	}

	for _, item := range g.compactQueue[g.compactHead:] {
		queueItem := snapshotQueueItem{}
		switch item.kind {
		case compactKeyItem:
			queueItem.Kind = "key"
			queueItem.ClientID = item.key.ClientID
			queueItem.KID = item.key.KID
		case compactTokenItem:
			queueItem.Kind = "token"
			queueItem.Token = item.token.Grant.Token
		}
		snapshot.CompactQueue = append(snapshot.CompactQueue, queueItem)
	}

	return snapshot
}

// Snapshot exports the gate as opaque bytes.
func (g *AssertionExchangeGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	data, err := json.Marshal(g.buildSnapshotLocked())
	if err != nil {
		return nil, err
	}
	return data, nil
}

func decodeSnapshot(data []byte) (*AssertionExchangeGate, error) {
	var snapshot snapshotData
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if snapshot.Magic != snapshotMagic || snapshot.Version != 1 || !validExchangeConfig(snapshot.Config) {
		return nil, ErrBadSnapshot
	}
	if snapshot.Generation == 0 {
		snapshot.Generation = 1
	}

	restored := NewAssertionExchangeGate(snapshot.Config)
	restored.generation = snapshot.Generation
	restored.stats = snapshot.Stats
	restored.stats.Generation = restored.generation
	restored.round = snapshot.Round

	for _, clientSnapshot := range snapshot.Clients {
		if clientSnapshot.ID == "" {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.clients[clientSnapshot.ID]; exists {
			return nil, ErrBadSnapshot
		}
		client := &clientState{
			ID:         clientSnapshot.ID,
			Epoch:      clientSnapshot.Epoch,
			NextSerial: clientSnapshot.NextSerial,
			keys:       make(map[string]*keyRecord, len(clientSnapshot.Keys)),
			assertions: make(map[string]struct{}, len(clientSnapshot.Assertions)),
			liveTokens: make(map[string]*tokenRecord),
		}
		if client.Epoch == 0 {
			client.Epoch = 1
		}
		if client.NextSerial == 0 {
			client.NextSerial = 1
		}

		for _, key := range clientSnapshot.Keys {
			if key == nil || key.KID == "" || key.Public == "" {
				return nil, ErrBadSnapshot
			}
			if key.ClientID == "" {
				key.ClientID = clientSnapshot.ID
			}
			if key.ClientID != clientSnapshot.ID || (key.State != KeyActive && key.State != KeyRetired) {
				return nil, ErrBadSnapshot
			}
			if key.Epoch == 0 {
				key.Epoch = client.Epoch
			}
			if _, exists := client.keys[key.KID]; exists {
				return nil, ErrBadSnapshot
			}
			client.keys[key.KID] = key
		}
		for _, jti := range clientSnapshot.Assertions {
			if jti != "" {
				client.assertions[jti] = struct{}{}
			}
		}
		restored.clients[clientSnapshot.ID] = client
	}

	for _, record := range snapshot.Tokens {
		if record == nil || record.Grant.Token == "" {
			return nil, ErrBadSnapshot
		}
		if record.State != tokenStateLive && record.State != tokenStateRevoked && record.State != tokenStateExpired {
			return nil, ErrBadSnapshot
		}
		if _, exists := restored.tokens[record.Grant.Token]; exists {
			return nil, ErrBadSnapshot
		}
		restored.tokens[record.Grant.Token] = record
	}

	for _, tombstone := range snapshot.Tombstones {
		if tombstone.Token == "" || (tombstone.Reason != ReasonRevoked && tombstone.Reason != ReasonExpired) {
			return nil, ErrBadSnapshot
		}
		restored.tombstones[tombstone.Token] = tombstone
	}

	for tokenID, record := range restored.tokens {
		if record.State != tokenStateLive {
			continue
		}
		client := restored.clients[record.Grant.ClientID]
		if client == nil {
			return nil, ErrBadSnapshot
		}
		if _, ok := client.keys[record.Grant.KID]; !ok {
			return nil, ErrBadSnapshot
		}
		client.liveTokens[tokenID] = record
		if record.Grant.Serial >= client.NextSerial {
			client.NextSerial = record.Grant.Serial + 1
		}
	}

	for expiresAt, tokenIDs := range snapshot.ExpiryBuckets {
		if expiresAt == 0 {
			return nil, ErrBadSnapshot
		}
		bucket := make(map[string]struct{}, len(tokenIDs))
		for _, tokenID := range tokenIDs {
			if tokenID == "" {
				return nil, ErrBadSnapshot
			}
			bucket[tokenID] = struct{}{}
			restored.expiryHeap = append(restored.expiryHeap, expiresAt)
		}
		restored.expiryBuckets[expiresAt] = bucket
	}
	heap.Init(&restored.expiryHeap)

	for _, queueItem := range snapshot.CompactQueue {
		switch queueItem.Kind {
		case "key":
			client := restored.clients[queueItem.ClientID]
			if client == nil {
				return nil, ErrBadSnapshot
			}
			key := client.keys[queueItem.KID]
			if key == nil {
				return nil, ErrBadSnapshot
			}
			restored.compactQueue = append(restored.compactQueue, compactItem{kind: compactKeyItem, key: key})
		case "token":
			record := restored.tokens[queueItem.Token]
			if record == nil {
				return nil, ErrBadSnapshot
			}
			restored.compactQueue = append(restored.compactQueue, compactItem{kind: compactTokenItem, token: record})
		default:
			return nil, ErrBadSnapshot
		}
	}

	restored.syncGaugesLocked()
	return restored, nil
}

// Restore replaces the whole gate state with one snapshot atomically.
func (g *AssertionExchangeGate) Restore(data []byte) error {
	restored, err := decodeSnapshot(data)
	if err != nil {
		return err
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.cfg = restored.cfg
	g.generation = restored.generation
	g.stats = restored.stats
	g.round = restored.round
	g.clients = restored.clients
	g.tokens = restored.tokens
	g.tombstones = restored.tombstones
	g.expiryBuckets = restored.expiryBuckets
	g.expiryHeap = restored.expiryHeap
	g.compactQueue = restored.compactQueue
	g.compactHead = 0
	return nil
}

// ResidentBytes reports the resident size of the token ledger and its indexes.
func (g *AssertionExchangeGate) ResidentBytes() int {
	g.mu.Lock()
	defer g.mu.Unlock()

	size := 0
	for tokenID, record := range g.tokens {
		size += len(tokenID) + len(record.Grant.Token) + len(record.Grant.ClientID)
		size += len(record.Grant.KID) + len(record.Grant.Audience)
		size += 192
	}
	for tokenID, tombstone := range g.tombstones {
		size += len(tokenID) + len(tombstone.ClientID) + len(tombstone.KID)
		size += len(tombstone.Audience) + len(tombstone.Reason) + 96
	}
	for _, client := range g.clients {
		size += len(client.ID) + 128*len(client.keys)
		for kid, key := range client.keys {
			size += len(kid) + len(key.Public) + len(key.ClientID)
		}
		for jti := range client.assertions {
			size += len(jti) + 32
		}
		size += 64 * len(client.liveTokens)
	}
	for _, bucket := range g.expiryBuckets {
		size += 64 * len(bucket)
	}
	size += 64 * len(g.compactQueue)
	return size
}

// Audit reports whether the client table, the key ring and the token ledger
// agree.
func (g *AssertionExchangeGate) Audit() (ExchangeAudit, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.syncGaugesLocked()

	audit := ExchangeAudit{Generation: g.generation}
	inconsistent := 0
	liveTokens := 0

	for clientID, client := range g.clients {
		audit.Clients++
		if client.ID != clientID || client.Epoch == 0 {
			inconsistent++
		}
		for kid, key := range client.keys {
			audit.Keys++
			if key.ClientID != clientID || key.KID != kid || key.Epoch == 0 || key.Epoch > client.Epoch {
				inconsistent++
			}
			switch key.State {
			case KeyActive:
				audit.Active++
			case KeyRetired:
				audit.Retired++
			default:
				inconsistent++
			}
		}
		for tokenID, record := range client.liveTokens {
			liveTokens++
			if record.Grant.Token != tokenID || record.State != tokenStateLive || record.Grant.ClientID != clientID {
				inconsistent++
			}
		}
	}

	for tokenID, record := range g.tokens {
		if record.Grant.Token != tokenID {
			inconsistent++
		}
		if record.State != tokenStateLive {
			continue
		}
		client := g.clients[record.Grant.ClientID]
		if client == nil {
			inconsistent++
			continue
		}
		if client.liveTokens[tokenID] != record {
			inconsistent++
		}
		if _, ok := client.keys[record.Grant.KID]; !ok {
			inconsistent++
		}
	}
	if liveTokens != g.stats.Tokens {
		inconsistent++
	}
	if audit.Clients != g.stats.Clients || audit.Keys != g.stats.Keys || audit.Active != g.stats.Active || audit.Retired != g.stats.Retired {
		inconsistent++
	}

	audit.Tokens = liveTokens
	audit.Inconsistent = inconsistent
	return audit, nil
}
