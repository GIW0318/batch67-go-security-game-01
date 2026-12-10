package task

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Errors reported by the cookie gate.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrClientLimit      = errors.New("client capacity reached")
	ErrClientUnknown    = errors.New("client is not tracked")
	ErrCookieUnknown    = errors.New("cookie is not recognised")
	ErrCookieSuperseded = errors.New("cookie has been superseded")
	ErrSourceMismatch   = errors.New("cookie does not belong to the source")
	ErrEpochMismatch    = errors.New("epoch does not match the cookie")
	ErrStaleEpoch       = errors.New("cookie epoch is outside the overlap window")
	ErrEpochOrder       = errors.New("epoch must move forward")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Verdict reasons reported for one validation attempt.
const (
	CookieAccepted   = "accepted"
	CookieUnknown    = "unknown"
	CookieSuperseded = "superseded"
	CookieMismatch   = "source-mismatch"
	CookieStale      = "stale-epoch"
)

// CookieConfig bounds one gate. KeyEpochs is how many key epochs the gate
// retains, ClientCap how many distinct sources it tracks at once and
// OverlapRounds how many retired epochs a previously issued cookie may still
// be validated in.
type CookieConfig struct {
	KeyEpochs     int
	ClientCap     int
	OverlapRounds int
}

// CookieQuery is one validation request.
type CookieQuery struct {
	Source string
	Cookie string
	Epoch  uint64
}

// CookieReceipt is one issued client cookie.
type CookieReceipt struct {
	Source string
	Cookie string
	Epoch  uint64
	Serial uint64
}

// CookieVerdict is the outcome of one validation attempt.
type CookieVerdict struct {
	Source   string
	Epoch    uint64
	Current  uint64
	Accepted bool
	Reason   string
}

// CookieClient is the visible state of one tracked source.
type CookieClient struct {
	Source   string
	Epoch    uint64
	Serial   uint64
	Issued   int64
	Accepted int64
	Present  bool
}

// CookieRotation is the outcome of one key rotation or retention pass.
type CookieRotation struct {
	Previous   uint64
	Current    uint64
	Retained   int
	Purged     int
	Generation uint64
}

// CookieEviction is the outcome of one bounded eviction pass.
type CookieEviction struct {
	Examined   int
	Evicted    int
	BudgetLeft int
	Generation uint64
}

// CookieAudit is a consistency read of the gate.
type CookieAudit struct {
	Clients    int
	Retained   int
	Orphans    int
	Dirty      bool
	Generation uint64
	Epoch      uint64
}

// CookieStats counts the activity of one gate.
type CookieStats struct {
	Clients    int
	Mints      int64
	Accepted   int64
	Stale      int64
	Superseded int64
	Mismatch   int64
	Unknown    int64
	Rejected   int64
	Rotations  int64
	Evictions  int64
	Generation uint64
	Epoch      uint64
}

const (
	cookieTokenVersion     = byte(1)
	cookieKeySize          = 32
	cookieSourceHashSize   = 16
	cookieMACSize          = 16
	cookieTokenPrefixSize  = 1 + 8 + 8 + 8 + cookieSourceHashSize
	cookieTokenSize        = cookieTokenPrefixSize + cookieMACSize
	cookieSnapshotMagic    = "CGR1"
	cookieSnapshotVersion  = 1
	cookieDefaultKeyEpochs = 1
)

// cookieClientState is the single source of truth for a tracked source. The
// serials map keeps one serial per retained key epoch; validation only needs
// the serial for the epoch carried by the cookie.
type cookieClientState struct {
	source   string
	id       uint64
	epoch    uint64
	serial   uint64
	issued   int64
	accepted int64
	serials  map[uint64]uint64
	prev     *cookieClientState
	next     *cookieClientState
}

// CookieGate arbitrates key epochs, client cookies and the client table that
// validation, rotation and eviction share.
type CookieGate struct {
	cfg CookieConfig

	mu           sync.Mutex
	generation   uint64
	epoch        uint64
	nextClientID uint64
	keys         map[uint64][]byte
	clients      map[string]*cookieClientState
	head         *cookieClientState
	tail         *cookieClientState
	evictCursor  *cookieClientState
	stats        CookieStats
}

// NewCookieGate builds an empty gate at epoch 1 and generation 1.
func NewCookieGate(cfg CookieConfig) *CookieGate {
	return &CookieGate{
		cfg:          cfg,
		generation:   1,
		epoch:        1,
		nextClientID: 1,
		keys:         map[uint64][]byte{1: newCookieSecret()},
		clients:      make(map[string]*cookieClientState),
		stats:        CookieStats{Generation: 1, Epoch: 1},
	}
}

// Config returns the bounds the gate was built with.
func (g *CookieGate) Config() CookieConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// Epoch reports the current key epoch.
func (g *CookieGate) Epoch() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.epoch
}

// Generation reports the current index generation.
func (g *CookieGate) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// Stats returns the counters of the gate.
func (g *CookieGate) Stats() CookieStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// ClientCount reports how many distinct sources the gate tracks.
func (g *CookieGate) ClientCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.clients)
}

// ResidentBytes reports the resident size of the client table.
func (g *CookieGate) ResidentBytes() int {
	g.mu.Lock()
	defer g.mu.Unlock()

	// This is an accounting estimate for the client table, not process RSS.
	bytes := 0
	for _, client := range g.clients {
		bytes += 128 + len(client.source)
		bytes += len(client.serials) * 24
	}
	return bytes
}

// Client reports one tracked source.
func (g *CookieGate) Client(source string) (CookieClient, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	client, ok := g.clients[source]
	if !ok {
		return CookieClient{}, false
	}
	return clientRecord(client), true
}

// Clients reports every tracked source in ascending order.
func (g *CookieGate) Clients() []string {
	g.mu.Lock()
	defer g.mu.Unlock()

	sources := make([]string, 0, len(g.clients))
	for source := range g.clients {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	return sources
}

// Mint issues a cookie for one source at the current epoch. An empty source is
// rejected. The number of distinct sources must not exceed ClientCap.
func (g *CookieGate) Mint(source string) (CookieReceipt, error) {
	if source == "" {
		g.mu.Lock()
		g.stats.Rejected++
		g.mu.Unlock()
		return CookieReceipt{}, ErrInvalidArgument
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	client, ok := g.clients[source]
	if !ok {
		if len(g.clients) >= g.cfg.ClientCap {
			g.stats.Rejected++
			return CookieReceipt{}, ErrClientLimit
		}
		client = g.registerClientLocked(source)
	}

	receipt := g.issueCookieLocked(client, g.epoch)
	g.stats.Mints++
	return receipt, nil
}

// MintBatch issues one cookie per source in order. The whole batch is rejected
// if any element is invalid or the capacity would be exceeded.
func (g *CookieGate) MintBatch(sources []string) ([]CookieReceipt, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if len(sources) == 0 {
		return []CookieReceipt{}, nil
	}
	for _, source := range sources {
		if source == "" {
			g.stats.Rejected++
			return nil, ErrInvalidArgument
		}
	}

	distinct := make(map[string]struct{}, len(sources))
	for _, source := range sources {
		if _, ok := g.clients[source]; !ok {
			distinct[source] = struct{}{}
		}
	}
	if len(g.clients)+len(distinct) > g.cfg.ClientCap {
		g.stats.Rejected++
		return nil, ErrClientLimit
	}

	receipts := make([]CookieReceipt, 0, len(sources))
	for _, source := range sources {
		client, ok := g.clients[source]
		if !ok {
			client = g.registerClientLocked(source)
		}
		receipts = append(receipts, g.issueCookieLocked(client, g.epoch))
	}
	g.stats.Mints += int64(len(receipts))
	return receipts, nil
}

// Validate checks one cookie for one source at the epoch the caller observed.
// The epoch must match the cookie, the cookie must still be the current one for
// the source and the epoch must lie inside the retained overlap window.
func (g *CookieGate) Validate(source, cookie string, epoch uint64) (CookieVerdict, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.validateLocked(source, cookie, epoch)
}

// ValidateBatch validates every query in order and stops at the first rejected
// query.
func (g *CookieGate) ValidateBatch(queries []CookieQuery) ([]CookieVerdict, error) {
	if len(queries) == 0 {
		return []CookieVerdict{}, nil
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	verdicts := make([]CookieVerdict, 0, len(queries))
	for _, query := range queries {
		verdict, err := g.validateLocked(query.Source, query.Cookie, query.Epoch)
		verdicts = append(verdicts, verdict)
		if err != nil {
			return verdicts, err
		}
	}
	return verdicts, nil
}

// Refresh issues a fresh cookie for an already tracked source at the given
// epoch and supersedes the previously issued one. The source must be tracked
// and the epoch must equal the current epoch.
func (g *CookieGate) Refresh(source string, epoch uint64) (CookieReceipt, error) {
	if source == "" {
		g.mu.Lock()
		g.stats.Rejected++
		g.mu.Unlock()
		return CookieReceipt{}, ErrInvalidArgument
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	client, ok := g.clients[source]
	if !ok {
		g.stats.Rejected++
		return CookieReceipt{}, ErrClientUnknown
	}
	if epoch != g.epoch {
		g.stats.Rejected++
		return CookieReceipt{}, ErrEpochMismatch
	}
	return g.issueCookieLocked(client, g.epoch), nil
}

// Forget drops one source and everything issued for it. It reports whether the
// source was tracked.
func (g *CookieGate) Forget(source string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if source == "" {
		return false, nil
	}
	client, ok := g.clients[source]
	if !ok {
		return false, nil
	}
	g.removeClientLocked(client)
	return true, nil
}

// ForgetBatch drops every listed source and reports how many were tracked.
func (g *CookieGate) ForgetBatch(sources []string) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	dropped := 0
	for _, source := range sources {
		if source == "" {
			continue
		}
		client, ok := g.clients[source]
		if !ok {
			continue
		}
		g.removeClientLocked(client)
		dropped++
	}
	return dropped, nil
}

// RotateSecret retires the current key epoch, installs the next one and
// advances the generation. Retained epochs beyond KeyEpochs are purged.
func (g *CookieGate) RotateSecret() (CookieRotation, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.advanceEpochLocked(1)
}

// AdvanceEpoch retires the given number of key epochs in one step. The number
// must be positive.
func (g *CookieGate) AdvanceEpoch(rounds int) (CookieRotation, error) {
	if rounds <= 0 {
		g.mu.Lock()
		g.stats.Rejected++
		g.mu.Unlock()
		return CookieRotation{}, ErrInvalidArgument
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	return g.advanceEpochLocked(uint64(rounds))
}

// Evict removes at most ClientCap stale sources in one bounded pass, oldest
// first, and reports the budget left. A source is stale once its recorded epoch
// has left the overlap window.
func (g *CookieGate) Evict() (CookieEviction, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	budget := g.cfg.ClientCap
	if budget < 0 {
		budget = 0
	}
	report := CookieEviction{BudgetLeft: budget, Generation: g.generation}
	if budget == 0 || g.head == nil {
		return report, nil
	}

	cursor := g.evictCursor
	if cursor == nil {
		cursor = g.head
	}
	cutoff := g.evictionCutoffLocked()

	remaining := budget
	for remaining > 0 && cursor != nil {
		next := cursor.next
		report.Examined++
		remaining--

		if cursor.epoch > g.epoch || cursor.epoch < cutoff {
			g.removeClientLocked(cursor)
			report.Evicted++
		}

		if next == nil {
			cursor = g.head
			break
		}
		cursor = next
	}

	g.evictCursor = cursor
	report.BudgetLeft = remaining
	if report.Evicted > 0 {
		g.generation++
		g.stats.Generation = g.generation
		g.stats.Evictions += int64(report.Evicted)
	}
	report.Generation = g.generation
	return report, nil
}

// Configure replaces the bounds. KeyEpochs and ClientCap must be positive,
// OverlapRounds must be non-negative and smaller than KeyEpochs, and the
// configuration must be able to hold the sources already tracked. A successful
// configuration advances the generation.
func (g *CookieGate) Configure(cfg CookieConfig) error {
	if !validCookieConfig(cfg) {
		return ErrInvalidArgument
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.clients) > cfg.ClientCap {
		return ErrInvalidArgument
	}

	g.cfg = cfg
	floor := g.retainedFloorLocked()
	for epoch := range g.keys {
		if epoch < floor {
			delete(g.keys, epoch)
		}
	}
	for _, client := range g.clients {
		for epoch := range client.serials {
			if epoch < floor {
				delete(client.serials, epoch)
			}
		}
	}
	g.generation++
	g.stats.Generation = g.generation
	return nil
}

// Purge discards retained key material older than the given epoch. The epoch
// must not move backwards.
func (g *CookieGate) Purge(epoch uint64) (CookieRotation, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if epoch < g.epoch {
		return CookieRotation{}, ErrEpochOrder
	}
	previous := g.epoch
	cutoff := epoch
	if cutoff > g.epoch {
		cutoff = g.epoch
	}
	purged := 0
	for retained := range g.keys {
		if retained != g.epoch && retained < cutoff {
			delete(g.keys, retained)
			purged++
		}
	}
	if purged > 0 {
		g.generation++
		g.stats.Generation = g.generation
	}
	return CookieRotation{
		Previous:   previous,
		Current:    g.epoch,
		Retained:   len(g.keys),
		Purged:     purged,
		Generation: g.generation,
	}, nil
}

type cookieSnapshot struct {
	Version      int                    `json:"version"`
	Config       CookieConfig           `json:"config"`
	Generation   uint64                 `json:"generation"`
	Epoch        uint64                 `json:"epoch"`
	NextClientID uint64                 `json:"next_client_id"`
	Keys         []cookieSnapshotKey    `json:"keys"`
	Clients      []cookieSnapshotClient `json:"clients"`
	Stats        CookieStats            `json:"stats"`
}

type cookieSnapshotKey struct {
	Epoch  uint64 `json:"epoch"`
	Secret []byte `json:"secret"`
}

type cookieSnapshotClient struct {
	ID       uint64              `json:"id"`
	Source   string              `json:"source"`
	Epoch    uint64              `json:"epoch"`
	Serial   uint64              `json:"serial"`
	Issued   int64               `json:"issued"`
	Accepted int64               `json:"accepted"`
	Serials  []cookieSnapshotSer `json:"serials"`
}

type cookieSnapshotSer struct {
	Epoch  uint64 `json:"epoch"`
	Serial uint64 `json:"serial"`
}

// Snapshot exports the gate as opaque bytes.
func (g *CookieGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	epochs := make([]uint64, 0, len(g.keys))
	for epoch := range g.keys {
		epochs = append(epochs, epoch)
	}
	sort.Slice(epochs, func(i, j int) bool { return epochs[i] < epochs[j] })

	data := cookieSnapshot{
		Version:      cookieSnapshotVersion,
		Config:       g.cfg,
		Generation:   g.generation,
		Epoch:        g.epoch,
		NextClientID: g.nextClientID,
		Keys:         make([]cookieSnapshotKey, 0, len(epochs)),
		Clients:      make([]cookieSnapshotClient, 0, len(g.clients)),
		Stats:        g.stats,
	}
	for _, epoch := range epochs {
		copied := append([]byte(nil), g.keys[epoch]...)
		data.Keys = append(data.Keys, cookieSnapshotKey{Epoch: epoch, Secret: copied})
	}
	for client := g.head; client != nil; client = client.next {
		serials := make([]cookieSnapshotSer, 0, len(client.serials))
		for epoch, serial := range client.serials {
			serials = append(serials, cookieSnapshotSer{Epoch: epoch, Serial: serial})
		}
		sort.Slice(serials, func(i, j int) bool { return serials[i].Epoch < serials[j].Epoch })
		data.Clients = append(data.Clients, cookieSnapshotClient{
			ID:       client.id,
			Source:   client.source,
			Epoch:    client.epoch,
			Serial:   client.serial,
			Issued:   client.issued,
			Accepted: client.accepted,
			Serials:  serials,
		})
	}

	payload, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(payload)
	out := make([]byte, len(cookieSnapshotMagic)+len(digest)+len(payload))
	copy(out, cookieSnapshotMagic)
	copy(out[len(cookieSnapshotMagic):], digest[:])
	copy(out[len(cookieSnapshotMagic)+len(digest):], payload)
	return out, nil
}

// Restore replaces the whole gate state with one snapshot atomically. A
// malformed payload is rejected and leaves the current state untouched.
func (g *CookieGate) Restore(data []byte) error {
	parsed, err := parseCookieSnapshot(data)
	if err != nil {
		return err
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.cfg = parsed.cfg
	g.generation = parsed.generation
	g.epoch = parsed.epoch
	g.nextClientID = parsed.nextClientID
	g.keys = parsed.keys
	g.clients = parsed.clients
	g.head = parsed.head
	g.tail = parsed.tail
	g.evictCursor = parsed.head
	g.stats = parsed.stats
	return nil
}

// Audit reports whether the client table, the retained epochs and the counters
// agree.
func (g *CookieGate) Audit() (CookieAudit, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	dirty := false
	if g.stats.Clients != len(g.clients) ||
		g.stats.Epoch != g.epoch ||
		g.stats.Generation != g.generation {
		dirty = true
	}
	if _, ok := g.keys[g.epoch]; !ok {
		dirty = true
	}
	ordered := 0
	seen := make(map[*cookieClientState]struct{}, len(g.clients))
	for client := g.head; client != nil; client = client.next {
		if _, ok := seen[client]; ok {
			dirty = true
			break
		}
		seen[client] = struct{}{}
		ordered++
		if client.source == "" || client.id == 0 || client.serial == 0 ||
			g.clients[client.source] != client {
			dirty = true
		}
		if serial, ok := client.serials[client.epoch]; !ok || serial != client.serial {
			dirty = true
		}
	}
	if ordered != len(g.clients) {
		dirty = true
	}

	return CookieAudit{
		Clients:    len(g.clients),
		Retained:   len(g.keys),
		Orphans:    0,
		Dirty:      dirty,
		Generation: g.generation,
		Epoch:      g.epoch,
	}, nil
}

func validCookieConfig(cfg CookieConfig) bool {
	return cfg.KeyEpochs > 0 &&
		cfg.ClientCap > 0 &&
		cfg.OverlapRounds >= 0 &&
		cfg.OverlapRounds < cfg.KeyEpochs
}

func clientRecord(client *cookieClientState) CookieClient {
	return CookieClient{
		Source:   client.source,
		Epoch:    client.epoch,
		Serial:   client.serial,
		Issued:   client.issued,
		Accepted: client.accepted,
		Present:  true,
	}
}

func (g *CookieGate) registerClientLocked(source string) *cookieClientState {
	client := &cookieClientState{
		source:  source,
		id:      g.nextClientID,
		serials: make(map[uint64]uint64),
	}
	g.nextClientID++
	g.clients[source] = client
	if g.tail == nil {
		g.head = client
	} else {
		g.tail.next = client
		client.prev = g.tail
	}
	g.tail = client
	g.stats.Clients = len(g.clients)
	return client
}

func (g *CookieGate) removeClientLocked(client *cookieClientState) {
	if client.prev != nil {
		client.prev.next = client.next
	} else if g.head == client {
		g.head = client.next
	}
	if client.next != nil {
		client.next.prev = client.prev
	} else if g.tail == client {
		g.tail = client.prev
	}
	if g.evictCursor == client {
		g.evictCursor = client.next
	}
	delete(g.clients, client.source)
	client.prev = nil
	client.next = nil
	g.stats.Clients = len(g.clients)
}

func (g *CookieGate) issueCookieLocked(client *cookieClientState, epoch uint64) CookieReceipt {
	client.serial++
	client.epoch = epoch
	client.issued++
	client.serials[epoch] = client.serial

	floor := g.retainedFloorLocked()
	for oldEpoch := range client.serials {
		if oldEpoch < floor {
			delete(client.serials, oldEpoch)
		}
	}

	return CookieReceipt{
		Source: client.source,
		Cookie: g.sealCookieLocked(client, epoch, client.serial),
		Epoch:  epoch,
		Serial: client.serial,
	}
}

func (g *CookieGate) retainedFloorLocked() uint64 {
	if g.cfg.KeyEpochs <= 0 {
		return g.epoch
	}
	keyEpochs := uint64(g.cfg.KeyEpochs)
	if keyEpochs >= g.epoch {
		return 1
	}
	return g.epoch - keyEpochs + 1
}

func (g *CookieGate) evictionCutoffLocked() uint64 {
	cutoff := uint64(0)
	if g.cfg.OverlapRounds >= 0 && uint64(g.cfg.OverlapRounds) < g.epoch {
		cutoff = g.epoch - uint64(g.cfg.OverlapRounds)
	}
	oldestKey := g.epoch
	for epoch := range g.keys {
		if epoch < oldestKey {
			oldestKey = epoch
		}
	}
	if oldestKey > cutoff {
		cutoff = oldestKey
	}
	return cutoff
}

func (g *CookieGate) advanceEpochLocked(rounds uint64) (CookieRotation, error) {
	if rounds == 0 {
		return CookieRotation{}, ErrInvalidArgument
	}
	if ^uint64(0)-g.epoch < rounds {
		return CookieRotation{}, ErrEpochOrder
	}

	previous := g.epoch
	current := previous + rounds
	keyEpochs := g.cfg.KeyEpochs
	if keyEpochs <= 0 {
		keyEpochs = cookieDefaultKeyEpochs
	}

	oldRetained := uint64(len(g.keys))
	capacity := uint64(keyEpochs)
	purged := uint64(0)
	if oldRetained+rounds > capacity {
		purged = oldRetained + rounds - capacity
	}

	floor := uint64(1)
	if uint64(keyEpochs) < current {
		floor = current - uint64(keyEpochs) + 1
	}
	retained := make(map[uint64][]byte, keyEpochs)
	for epoch := floor; epoch <= current; epoch++ {
		if secret, ok := g.keys[epoch]; ok {
			retained[epoch] = secret
			continue
		}
		retained[epoch] = newCookieSecret()
	}

	g.epoch = current
	g.keys = retained
	g.generation++
	g.stats.Epoch = g.epoch
	g.stats.Generation = g.generation
	g.stats.Rotations++

	return CookieRotation{
		Previous:   previous,
		Current:    current,
		Retained:   len(retained),
		Purged:     int(purged),
		Generation: g.generation,
	}, nil
}

func (g *CookieGate) validateLocked(source, cookie string, epoch uint64) (CookieVerdict, error) {
	verdict := CookieVerdict{Source: source, Epoch: epoch, Current: g.epoch}

	if source == "" || cookie == "" {
		g.stats.Rejected++
		return verdict, ErrInvalidArgument
	}

	client, ok := g.clients[source]
	if !ok {
		g.stats.Rejected++
		g.stats.Unknown++
		verdict.Reason = CookieUnknown
		return verdict, ErrCookieUnknown
	}

	token, ok := parseCookieToken(cookie)
	if !ok {
		g.stats.Rejected++
		g.stats.Unknown++
		verdict.Reason = CookieUnknown
		return verdict, ErrCookieUnknown
	}

	secret, hasKey := g.keys[token.epoch]
	if hasKey && !token.validMAC(secret) {
		g.stats.Rejected++
		g.stats.Unknown++
		verdict.Reason = CookieUnknown
		return verdict, ErrCookieUnknown
	}

	if token.sourceHash != cookieSourceDigest(source) {
		g.stats.Rejected++
		g.stats.Mismatch++
		verdict.Reason = CookieMismatch
		return verdict, ErrSourceMismatch
	}
	if token.clientID != client.id {
		g.stats.Rejected++
		g.stats.Superseded++
		verdict.Reason = CookieSuperseded
		return verdict, ErrCookieSuperseded
	}
	if epoch != token.epoch {
		g.stats.Rejected++
		verdict.Reason = CookieUnknown
		return verdict, ErrEpochMismatch
	}
	if token.epoch > g.epoch ||
		g.epoch-token.epoch > uint64(g.cfg.OverlapRounds) ||
		token.epoch < g.retainedFloorLocked() ||
		!hasKey {
		g.stats.Rejected++
		g.stats.Stale++
		verdict.Reason = CookieStale
		return verdict, ErrStaleEpoch
	}

	serial, ok := client.serials[token.epoch]
	if !ok || token.serial > serial {
		g.stats.Rejected++
		g.stats.Unknown++
		verdict.Reason = CookieUnknown
		return verdict, ErrCookieUnknown
	}
	if token.serial < serial {
		g.stats.Rejected++
		g.stats.Superseded++
		verdict.Reason = CookieSuperseded
		return verdict, ErrCookieSuperseded
	}

	client.accepted++
	g.stats.Accepted++
	verdict.Accepted = true
	verdict.Reason = CookieAccepted
	return verdict, nil
}

type parsedCookieToken struct {
	epoch      uint64
	clientID   uint64
	serial     uint64
	sourceHash [cookieSourceHashSize]byte
	payload    []byte
	mac        []byte
}

func parseCookieToken(value string) (parsedCookieToken, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(raw) != cookieTokenSize || raw[0] != cookieTokenVersion {
		return parsedCookieToken{}, false
	}

	offset := 1
	token := parsedCookieToken{
		epoch:    binary.BigEndian.Uint64(raw[offset : offset+8]),
		clientID: binary.BigEndian.Uint64(raw[offset+8 : offset+16]),
		serial:   binary.BigEndian.Uint64(raw[offset+16 : offset+24]),
	}
	offset += 24
	copy(token.sourceHash[:], raw[offset:offset+cookieSourceHashSize])
	offset += cookieSourceHashSize
	token.payload = raw[:offset]
	token.mac = raw[offset : offset+cookieMACSize]
	return token, true
}

func (token parsedCookieToken) validMAC(secret []byte) bool {
	if len(secret) == 0 {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(token.payload)
	expected := mac.Sum(nil)
	return hmac.Equal(token.mac, expected[:cookieMACSize])
}

func (g *CookieGate) sealCookieLocked(client *cookieClientState, epoch, serial uint64) string {
	payload := make([]byte, cookieTokenPrefixSize)
	payload[0] = cookieTokenVersion
	binary.BigEndian.PutUint64(payload[1:9], epoch)
	binary.BigEndian.PutUint64(payload[9:17], client.id)
	binary.BigEndian.PutUint64(payload[17:25], serial)
	digest := cookieSourceDigest(client.source)
	copy(payload[25:25+cookieSourceHashSize], digest[:])

	secret := g.keys[epoch]
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	raw := make([]byte, cookieTokenSize)
	copy(raw, payload)
	copy(raw[cookieTokenPrefixSize:], mac.Sum(nil)[:cookieMACSize])
	return base64.RawURLEncoding.EncodeToString(raw)
}

func cookieSourceDigest(source string) [cookieSourceHashSize]byte {
	sum := sha256.Sum256([]byte(source))
	var digest [cookieSourceHashSize]byte
	copy(digest[:], sum[:cookieSourceHashSize])
	return digest
}

var cookieSecretFallback uint64

func newCookieSecret() []byte {
	secret := make([]byte, cookieKeySize)
	if _, err := rand.Read(secret); err == nil {
		return secret
	}
	count := atomic.AddUint64(&cookieSecretFallback, 1)
	sum := sha256.Sum256([]byte(strconv.FormatInt(time.Now().UnixNano(), 10) + ":" + strconv.FormatUint(count, 10)))
	copy(secret, sum[:])
	return secret
}

type parsedCookieSnapshot struct {
	cfg          CookieConfig
	generation   uint64
	epoch        uint64
	nextClientID uint64
	keys         map[uint64][]byte
	clients      map[string]*cookieClientState
	head         *cookieClientState
	tail         *cookieClientState
	stats        CookieStats
}

func parseCookieSnapshot(data []byte) (parsedCookieSnapshot, error) {
	headerSize := len(cookieSnapshotMagic) + sha256.Size
	if len(data) <= headerSize || string(data[:len(cookieSnapshotMagic)]) != cookieSnapshotMagic {
		return parsedCookieSnapshot{}, ErrBadSnapshot
	}
	digest := sha256.Sum256(data[headerSize:])
	if !hmac.Equal(data[len(cookieSnapshotMagic):headerSize], digest[:]) {
		return parsedCookieSnapshot{}, ErrBadSnapshot
	}

	var snapshot cookieSnapshot
	if err := json.Unmarshal(data[headerSize:], &snapshot); err != nil {
		return parsedCookieSnapshot{}, ErrBadSnapshot
	}
	if snapshot.Version != cookieSnapshotVersion || !validCookieConfig(snapshot.Config) ||
		snapshot.Generation == 0 || snapshot.Epoch == 0 || snapshot.NextClientID == 0 {
		return parsedCookieSnapshot{}, ErrBadSnapshot
	}
	if len(snapshot.Clients) > snapshot.Config.ClientCap || snapshot.Stats.Clients != len(snapshot.Clients) ||
		snapshot.Stats.Generation != snapshot.Generation || snapshot.Stats.Epoch != snapshot.Epoch {
		return parsedCookieSnapshot{}, ErrBadSnapshot
	}

	keys := make(map[uint64][]byte, len(snapshot.Keys))
	for _, key := range snapshot.Keys {
		if key.Epoch == 0 || key.Epoch > snapshot.Epoch || len(key.Secret) == 0 {
			return parsedCookieSnapshot{}, ErrBadSnapshot
		}
		if _, ok := keys[key.Epoch]; ok {
			return parsedCookieSnapshot{}, ErrBadSnapshot
		}
		keys[key.Epoch] = append([]byte(nil), key.Secret...)
	}
	if _, ok := keys[snapshot.Epoch]; !ok {
		return parsedCookieSnapshot{}, ErrBadSnapshot
	}

	clients := make(map[string]*cookieClientState, len(snapshot.Clients))
	var head, tail *cookieClientState
	maxClientID := uint64(0)
	for _, saved := range snapshot.Clients {
		if saved.Source == "" || saved.ID == 0 || saved.Epoch == 0 || saved.Epoch > snapshot.Epoch ||
			saved.Serial == 0 || saved.Issued < 0 || saved.Accepted < 0 || len(saved.Serials) == 0 {
			return parsedCookieSnapshot{}, ErrBadSnapshot
		}
		if _, ok := clients[saved.Source]; ok {
			return parsedCookieSnapshot{}, ErrBadSnapshot
		}
		client := &cookieClientState{
			source:   saved.Source,
			id:       saved.ID,
			epoch:    saved.Epoch,
			serial:   saved.Serial,
			issued:   saved.Issued,
			accepted: saved.Accepted,
			serials:  make(map[uint64]uint64, len(saved.Serials)),
		}
		latestSerial := uint64(0)
		for _, serial := range saved.Serials {
			if serial.Epoch == 0 || serial.Epoch > snapshot.Epoch || serial.Serial == 0 || serial.Serial > saved.Serial {
				return parsedCookieSnapshot{}, ErrBadSnapshot
			}
			if _, ok := client.serials[serial.Epoch]; ok {
				return parsedCookieSnapshot{}, ErrBadSnapshot
			}
			client.serials[serial.Epoch] = serial.Serial
			if serial.Epoch == saved.Epoch {
				latestSerial = serial.Serial
			}
		}
		if latestSerial != saved.Serial {
			return parsedCookieSnapshot{}, ErrBadSnapshot
		}
		if saved.Issued > 0 && int64(len(saved.Serials)) > saved.Issued {
			return parsedCookieSnapshot{}, ErrBadSnapshot
		}
		if saved.ID > maxClientID {
			maxClientID = saved.ID
		}
		if tail == nil {
			head = client
		} else {
			tail.next = client
			client.prev = tail
		}
		tail = client
		clients[saved.Source] = client
	}
	if snapshot.NextClientID <= maxClientID {
		return parsedCookieSnapshot{}, ErrBadSnapshot
	}

	return parsedCookieSnapshot{
		cfg:          snapshot.Config,
		generation:   snapshot.Generation,
		epoch:        snapshot.Epoch,
		nextClientID: snapshot.NextClientID,
		keys:         keys,
		clients:      clients,
		head:         head,
		tail:         tail,
		stats:        snapshot.Stats,
	}, nil
}
