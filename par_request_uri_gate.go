package task

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"
)

var (
	ErrInvalidConfig     = errors.New("invalid pushed authorization request configuration")
	ErrInvalidRequest    = errors.New("invalid pushed authorization request")
	ErrObjectTooLarge    = errors.New("request object exceeds the configured byte limit")
	ErrTooManyScopes     = errors.New("request object carries too many scopes")
	ErrClaimMismatch     = errors.New("request object claims do not match the pushed envelope")
	ErrAudienceMismatch  = errors.New("audience does not match the pushed request")
	ErrResourceMismatch  = errors.New("resource does not match the pushed request")
	ErrClientMismatch    = errors.New("request URI is bound to another client")
	ErrDigestMismatch    = errors.New("request object digest does not match")
	ErrUnknownRequestURI = errors.New("request URI is unknown or already purged")
	ErrExpired           = errors.New("request URI expired")
	ErrAlreadyConsumed   = errors.New("request URI already consumed")
	ErrTableFull         = errors.New("request URI table is full")
	ErrClockRollback     = errors.New("clock moved backwards")
	ErrBadSnapshot       = errors.New("malformed request URI snapshot")
)

const (
	ParRequestURILifetime    = 60 * time.Second
	ParMaxEntries            = 4096
	ParMaxRequestObjectBytes = 64 * 1024
	ParMaxScopes             = 32

	parSnapshotVersion  = 1
	parLatencyWindow    = 4096
	parRequestURIPrefix = "par-"
)

type ParConfig struct {
	Audience              string
	MaxEntries            int
	MaxRequestObjectBytes int
	MaxScopes             int
}

type ParRequestObject struct {
	ClientID    string   `json:"client_id"`
	Audience    string   `json:"audience"`
	Resource    string   `json:"resource"`
	RedirectURI string   `json:"redirect_uri"`
	Scopes      []string `json:"scopes"`
	State       string   `json:"state"`
}

type ParPushRequest struct {
	ClientID      string
	Audience      string
	Resource      string
	RequestObject []byte
}

type ParPushed struct {
	RequestURI   string
	ExpiresIn    int
	ExpiresAt    time.Time
	Audience     string
	Resource     string
	ObjectDigest string
	Created      bool
}

type ParEntry struct {
	RequestURI   string
	ClientID     string
	ObjectDigest string
	Audience     string
	Resource     string
	RedirectURI  string
	Scopes       []string
	IssuedAt     time.Time
	ExpiresAt    time.Time
	Consumed     bool
	ConsumedAt   time.Time
}

type ParConsumeRequest struct {
	ClientID     string
	RequestURI   string
	ObjectDigest string
	Audience     string
	Resource     string
}

type ParConsumeResult struct {
	Entry     ParEntry
	Remaining time.Duration
}

type ParStats struct {
	Pushes            int
	PushRejected      int
	IdempotentHits    int
	EntriesCreated    int
	Consumes          int
	Consumed          int
	ConsumeRejected   int
	ReplayRejected    int
	Expired           int
	ClientMismatch    int
	DigestMismatch    int
	AudienceMismatch  int
	ResourceMismatch  int
	UnknownRequestURI int
	TableFull         int
	ClockRollback     int
	Purged            int
	SnapshotRestored  int
}

type ParLatency struct {
	Samples int
	P50     time.Duration
	P95     time.Duration
	P99     time.Duration
	Max     time.Duration
}

type ParRequestURIGate struct {
	cfg           ParConfig
	mu            sync.Mutex
	now           time.Time
	generation    uint64
	entries       map[string]*ParEntry
	idempotent    map[string]string
	stats         ParStats
	latencies     []time.Duration
	latencyHead   int
	latencyFilled int
}

type parSnapshotDocument struct {
	Version    int                `json:"version"`
	Checksum   string             `json:"checksum"`
	Audience   string             `json:"audience"`
	MaxEntries int                `json:"max_entries"`
	Clock      time.Time          `json:"clock"`
	Generation uint64             `json:"generation"`
	Stats      ParStats           `json:"stats"`
	Entries    []parSnapshotEntry `json:"entries"`
	Idempotent map[string]string  `json:"idempotent"`
}

type parSnapshotEntry struct {
	RequestURI   string    `json:"request_uri"`
	ClientID     string    `json:"client_id"`
	ObjectDigest string    `json:"object_digest"`
	Audience     string    `json:"audience"`
	Resource     string    `json:"resource"`
	RedirectURI  string    `json:"redirect_uri"`
	Scopes       []string  `json:"scopes"`
	IssuedAt     time.Time `json:"issued_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	Consumed     bool      `json:"consumed"`
	ConsumedAt   time.Time `json:"consumed_at"`
}

func NewParRequestURIGate(cfg ParConfig, now time.Time) *ParRequestURIGate {
	return &ParRequestURIGate{
		cfg:        cfg,
		now:        now,
		entries:    make(map[string]*ParEntry),
		idempotent: make(map[string]string),
		latencies:  make([]time.Duration, parLatencyWindow),
	}
}

func ValidateConfig(cfg ParConfig) error {
	if cfg.Audience == "" {
		return ErrInvalidConfig
	}
	if cfg.MaxEntries <= 0 || cfg.MaxEntries > ParMaxEntries {
		return ErrInvalidConfig
	}
	if cfg.MaxRequestObjectBytes <= 0 || cfg.MaxRequestObjectBytes > ParMaxRequestObjectBytes {
		return ErrInvalidConfig
	}
	if cfg.MaxScopes <= 0 || cfg.MaxScopes > ParMaxScopes {
		return ErrInvalidConfig
	}
	return nil
}

func (g *ParRequestURIGate) Config() ParConfig { return g.cfg }

func (g *ParRequestURIGate) Clock() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now
}

func (g *ParRequestURIGate) SetClock(now time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now.Before(g.now) {
		g.stats.ClockRollback++
		g.generation++
		return ErrClockRollback
	}
	if now.Equal(g.now) {
		return nil
	}
	g.now = now
	g.generation++
	return nil
}

func (g *ParRequestURIGate) AdvanceClock(delta time.Duration) error {
	if delta < 0 {
		g.mu.Lock()
		g.stats.ClockRollback++
		g.generation++
		g.mu.Unlock()
		return ErrClockRollback
	}
	if delta == 0 {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.now = g.now.Add(delta)
	g.generation++
	return nil
}

func parIdempotencyKey(clientID, digest string) string {
	return clientID + "\x00" + digest
}

func validateParPush(cfg ParConfig, req ParPushRequest) (ParRequestObject, string, error) {
	if err := ValidateConfig(cfg); err != nil {
		return ParRequestObject{}, "", err
	}
	if req.ClientID == "" || len(req.RequestObject) == 0 {
		return ParRequestObject{}, "", ErrInvalidRequest
	}
	if len(req.RequestObject) > cfg.MaxRequestObjectBytes {
		return ParRequestObject{}, "", ErrObjectTooLarge
	}

	var object ParRequestObject
	if err := json.Unmarshal(req.RequestObject, &object); err != nil {
		return ParRequestObject{}, "", ErrInvalidRequest
	}
	if object.RedirectURI == "" || len(object.Scopes) == 0 {
		return ParRequestObject{}, "", ErrInvalidRequest
	}

	seenScopes := make(map[string]struct{}, len(object.Scopes))
	for _, scope := range object.Scopes {
		if scope == "" {
			return ParRequestObject{}, "", ErrInvalidRequest
		}
		if _, duplicate := seenScopes[scope]; duplicate {
			return ParRequestObject{}, "", ErrInvalidRequest
		}
		seenScopes[scope] = struct{}{}
	}
	if len(object.Scopes) > cfg.MaxScopes {
		return ParRequestObject{}, "", ErrTooManyScopes
	}
	if req.Resource == "" || object.Resource == "" {
		return ParRequestObject{}, "", ErrInvalidRequest
	}
	if req.ClientID != object.ClientID || req.Audience != object.Audience || req.Resource != object.Resource {
		return ParRequestObject{}, "", ErrClaimMismatch
	}
	if req.Audience != cfg.Audience {
		return ParRequestObject{}, "", ErrAudienceMismatch
	}

	sum := sha256.Sum256(req.RequestObject)
	return object, hex.EncodeToString(sum[:]), nil
}

func parPushedFromEntry(entry *ParEntry, created bool) ParPushed {
	return ParPushed{
		RequestURI:   entry.RequestURI,
		ExpiresIn:    int(ParRequestURILifetime / time.Second),
		ExpiresAt:    entry.ExpiresAt,
		Audience:     entry.Audience,
		Resource:     entry.Resource,
		ObjectDigest: entry.ObjectDigest,
		Created:      created,
	}
}

func cloneParEntry(entry *ParEntry) ParEntry {
	copied := *entry
	copied.Scopes = append([]string(nil), entry.Scopes...)
	return copied
}

func (g *ParRequestURIGate) newRequestURILocked() (string, error) {
	var random [16]byte
	for attempt := 0; attempt < 3; attempt++ {
		if _, err := rand.Read(random[:]); err != nil {
			return "", err
		}
		uri := parRequestURIPrefix + hex.EncodeToString(random[:])
		if _, exists := g.entries[uri]; !exists {
			return uri, nil
		}
	}
	return "", errors.New("request URI collision")
}

func (g *ParRequestURIGate) Push(req ParPushRequest) (ParPushed, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	object, digest, err := validateParPush(g.cfg, req)
	if err != nil {
		g.stats.PushRejected++
		g.generation++
		return ParPushed{}, err
	}

	key := parIdempotencyKey(req.ClientID, digest)
	if uri, exists := g.idempotent[key]; exists {
		entry := g.entries[uri]
		if entry != nil && g.now.Before(entry.ExpiresAt) {
			g.stats.Pushes++
			g.stats.IdempotentHits++
			g.generation++
			return parPushedFromEntry(entry, false), nil
		}
		delete(g.idempotent, key)
	}

	if len(g.entries) >= g.cfg.MaxEntries {
		g.stats.PushRejected++
		g.stats.TableFull++
		g.generation++
		return ParPushed{}, ErrTableFull
	}

	uri, err := g.newRequestURILocked()
	if err != nil {
		g.stats.PushRejected++
		g.generation++
		return ParPushed{}, err
	}

	entry := &ParEntry{
		RequestURI:   uri,
		ClientID:     req.ClientID,
		ObjectDigest: digest,
		Audience:     req.Audience,
		Resource:     req.Resource,
		RedirectURI:  object.RedirectURI,
		Scopes:       append([]string(nil), object.Scopes...),
		IssuedAt:     g.now,
		ExpiresAt:    g.now.Add(ParRequestURILifetime),
	}
	g.entries[uri] = entry
	g.idempotent[key] = uri
	g.stats.Pushes++
	g.stats.EntriesCreated++
	g.generation++
	return parPushedFromEntry(entry, true), nil
}

func (g *ParRequestURIGate) Entry(requestURI string) (ParEntry, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	entry, ok := g.entries[requestURI]
	if !ok {
		return ParEntry{}, false
	}
	return cloneParEntry(entry), true
}

func (g *ParRequestURIGate) observeLatencyLocked(duration time.Duration) {
	if duration < 0 {
		duration = 0
	}
	g.latencies[g.latencyHead] = duration
	g.latencyHead = (g.latencyHead + 1) % parLatencyWindow
	if g.latencyFilled < parLatencyWindow {
		g.latencyFilled++
	}
}

func percentileDuration(samples []time.Duration, percent int) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	index := (len(samples)*percent+99)/100 - 1
	if index < 0 {
		index = 0
	}
	if index >= len(samples) {
		index = len(samples) - 1
	}
	return samples[index]
}

func (g *ParRequestURIGate) Consume(req ParConsumeRequest) (ParConsumeResult, error) {
	started := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	defer func() { g.observeLatencyLocked(time.Since(started)) }()

	g.stats.Consumes++
	g.generation++

	if req.RequestURI == "" {
		g.stats.ConsumeRejected++
		return ParConsumeResult{}, ErrInvalidRequest
	}

	entry, ok := g.entries[req.RequestURI]
	if !ok {
		g.stats.ConsumeRejected++
		g.stats.UnknownRequestURI++
		return ParConsumeResult{}, ErrUnknownRequestURI
	}
	if req.ClientID != entry.ClientID {
		g.stats.ConsumeRejected++
		g.stats.ClientMismatch++
		return ParConsumeResult{}, ErrClientMismatch
	}
	if req.ObjectDigest != entry.ObjectDigest {
		g.stats.ConsumeRejected++
		g.stats.DigestMismatch++
		return ParConsumeResult{}, ErrDigestMismatch
	}
	if req.Audience != entry.Audience {
		g.stats.ConsumeRejected++
		g.stats.AudienceMismatch++
		return ParConsumeResult{}, ErrAudienceMismatch
	}
	if req.Resource != entry.Resource {
		g.stats.ConsumeRejected++
		g.stats.ResourceMismatch++
		return ParConsumeResult{}, ErrResourceMismatch
	}
	if entry.Consumed {
		g.stats.ConsumeRejected++
		g.stats.ReplayRejected++
		return ParConsumeResult{}, ErrAlreadyConsumed
	}
	if !g.now.Before(entry.ExpiresAt) {
		g.stats.ConsumeRejected++
		g.stats.Expired++
		return ParConsumeResult{}, ErrExpired
	}

	entry.Consumed = true
	entry.ConsumedAt = g.now
	g.stats.Consumed++
	return ParConsumeResult{
		Entry:     cloneParEntry(entry),
		Remaining: entry.ExpiresAt.Sub(g.now),
	}, nil
}

func (g *ParRequestURIGate) PurgeExpired() (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	removed := 0
	for uri, entry := range g.entries {
		if g.now.Before(entry.ExpiresAt) {
			continue
		}
		delete(g.entries, uri)
		key := parIdempotencyKey(entry.ClientID, entry.ObjectDigest)
		if indexedURI, indexed := g.idempotent[key]; indexed && indexedURI == uri {
			delete(g.idempotent, key)
		}
		removed++
	}
	if removed > 0 {
		g.stats.Purged += removed
		g.generation++
	}
	return removed, nil
}

func (g *ParRequestURIGate) Stats() ParStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

func (g *ParRequestURIGate) Latency() ParLatency {
	g.mu.Lock()
	defer g.mu.Unlock()

	count := g.latencyFilled
	if count == 0 {
		return ParLatency{}
	}
	samples := make([]time.Duration, count)
	start := g.latencyHead - count
	if start < 0 {
		start += parLatencyWindow
	}
	for index := 0; index < count; index++ {
		samples[index] = g.latencies[(start+index)%parLatencyWindow]
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	return ParLatency{
		Samples: count,
		P50:     percentileDuration(samples, 50),
		P95:     percentileDuration(samples, 95),
		P99:     percentileDuration(samples, 99),
		Max:     samples[count-1],
	}
}

func (g *ParRequestURIGate) Len() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.entries)
}

func (g *ParRequestURIGate) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

func parSnapshotChecksum(document parSnapshotDocument) (string, error) {
	document.Checksum = ""
	raw, err := json.Marshal(document)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func snapshotEntryFromPar(entry *ParEntry) parSnapshotEntry {
	return parSnapshotEntry{
		RequestURI:   entry.RequestURI,
		ClientID:     entry.ClientID,
		ObjectDigest: entry.ObjectDigest,
		Audience:     entry.Audience,
		Resource:     entry.Resource,
		RedirectURI:  entry.RedirectURI,
		Scopes:       append([]string(nil), entry.Scopes...),
		IssuedAt:     entry.IssuedAt,
		ExpiresAt:    entry.ExpiresAt,
		Consumed:     entry.Consumed,
		ConsumedAt:   entry.ConsumedAt,
	}
}

func (g *ParRequestURIGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	document := parSnapshotDocument{
		Version:    parSnapshotVersion,
		Audience:   g.cfg.Audience,
		MaxEntries: g.cfg.MaxEntries,
		Clock:      g.now,
		Generation: g.generation,
		Stats:      g.stats,
		Entries:    make([]parSnapshotEntry, 0, len(g.entries)),
		Idempotent: make(map[string]string, len(g.idempotent)),
	}
	for key, uri := range g.idempotent {
		document.Idempotent[key] = uri
	}
	for _, entry := range g.entries {
		document.Entries = append(document.Entries, snapshotEntryFromPar(entry))
	}
	sort.Slice(document.Entries, func(i, j int) bool {
		return document.Entries[i].RequestURI < document.Entries[j].RequestURI
	})

	checksum, err := parSnapshotChecksum(document)
	if err != nil {
		return nil, err
	}
	document.Checksum = checksum
	return json.Marshal(document)
}

func validateSnapshotEntry(item parSnapshotEntry, clock time.Time) error {
	if item.RequestURI == "" || item.ClientID == "" || item.ObjectDigest == "" ||
		item.Audience == "" || item.Resource == "" || item.RedirectURI == "" {
		return ErrBadSnapshot
	}
	decodedDigest, err := hex.DecodeString(item.ObjectDigest)
	if err != nil || len(decodedDigest) != sha256.Size {
		return ErrBadSnapshot
	}
	if item.IssuedAt.IsZero() || item.ExpiresAt.IsZero() ||
		!item.ExpiresAt.Equal(item.IssuedAt.Add(ParRequestURILifetime)) ||
		item.IssuedAt.After(clock) {
		return ErrBadSnapshot
	}
	if len(item.Scopes) == 0 || len(item.Scopes) > ParMaxScopes {
		return ErrBadSnapshot
	}
	seenScopes := make(map[string]struct{}, len(item.Scopes))
	for _, scope := range item.Scopes {
		if scope == "" {
			return ErrBadSnapshot
		}
		if _, duplicate := seenScopes[scope]; duplicate {
			return ErrBadSnapshot
		}
		seenScopes[scope] = struct{}{}
	}
	if item.Consumed {
		if item.ConsumedAt.IsZero() || item.ConsumedAt.Before(item.IssuedAt) ||
			!item.ConsumedAt.Before(item.ExpiresAt) {
			return ErrBadSnapshot
		}
	} else if !item.ConsumedAt.IsZero() {
		return ErrBadSnapshot
	}
	return nil
}

func (g *ParRequestURIGate) Restore(data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if len(data) == 0 {
		return ErrBadSnapshot
	}
	var document parSnapshotDocument
	if err := json.Unmarshal(data, &document); err != nil {
		return ErrBadSnapshot
	}
	if document.Version != parSnapshotVersion || document.Checksum == "" {
		return ErrBadSnapshot
	}
	expectedChecksum, err := parSnapshotChecksum(document)
	if err != nil || subtle.ConstantTimeCompare([]byte(expectedChecksum), []byte(document.Checksum)) != 1 {
		return ErrBadSnapshot
	}
	if document.Audience != g.cfg.Audience ||
		document.MaxEntries <= 0 || document.MaxEntries > ParMaxEntries ||
		len(document.Entries) > document.MaxEntries ||
		len(document.Entries) > g.cfg.MaxEntries ||
		len(document.Entries) > ParMaxEntries ||
		document.Clock.IsZero() || ValidateConfig(g.cfg) != nil {
		return ErrBadSnapshot
	}

	candidateEntries := make(map[string]*ParEntry, len(document.Entries))
	for _, item := range document.Entries {
		if err := validateSnapshotEntry(item, document.Clock); err != nil {
			return ErrBadSnapshot
		}
		if item.Audience != g.cfg.Audience {
			return ErrBadSnapshot
		}
		if _, exists := candidateEntries[item.RequestURI]; exists {
			return ErrBadSnapshot
		}

		entry := &ParEntry{
			RequestURI:   item.RequestURI,
			ClientID:     item.ClientID,
			ObjectDigest: item.ObjectDigest,
			Audience:     item.Audience,
			Resource:     item.Resource,
			RedirectURI:  item.RedirectURI,
			Scopes:       append([]string(nil), item.Scopes...),
			IssuedAt:     item.IssuedAt,
			ExpiresAt:    item.ExpiresAt,
			Consumed:     item.Consumed,
			ConsumedAt:   item.ConsumedAt,
		}
		candidateEntries[item.RequestURI] = entry
	}
	if document.Idempotent == nil {
		return ErrBadSnapshot
	}
	candidateIdempotent := make(map[string]string, len(document.Idempotent))
	for key, uri := range document.Idempotent {
		entry, exists := candidateEntries[uri]
		if !exists || key != parIdempotencyKey(entry.ClientID, entry.ObjectDigest) {
			return ErrBadSnapshot
		}
		candidateIdempotent[key] = uri
	}

	g.entries = candidateEntries
	g.idempotent = candidateIdempotent
	g.now = document.Clock
	g.generation = document.Generation + 1
	g.stats = document.Stats
	g.stats.SnapshotRestored++
	g.latencies = make([]time.Duration, parLatencyWindow)
	g.latencyHead = 0
	g.latencyFilled = 0
	return nil
}
