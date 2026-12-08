package task

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"sync"
)

// Errors reported while issuing cookies and admitting early data.
var (
	ErrInvalidConfig       = errors.New("invalid cookie gate config")
	ErrInvalidTuple        = errors.New("invalid connection tuple")
	ErrCookieMalformed     = errors.New("malformed fast open cookie")
	ErrCookieGeneration    = errors.New("cookie generation is stale")
	ErrCookieExpired       = errors.New("fast open cookie expired")
	ErrCookieTupleMismatch = errors.New("cookie was issued for another tuple")
	ErrCookieReplay        = errors.New("fast open cookie already used in the replay window")
	ErrEarlyDataTooLarge   = errors.New("early data exceeds the per-connection limit")
	ErrPrefixBudget        = errors.New("source prefix unverified byte budget exceeded")
	ErrOverBudget          = errors.New("replay table is full")
	ErrBadSnapshot         = errors.New("malformed cookie gate snapshot")
)

const (
	cookieDomain    = "tfo-cookie-v1\x00"
	snapshotDomain  = "tfo-snapshot-v1\x00"
	snapshotVersion = 1
)

// Tuple identifies one transport connection attempt.
type Tuple struct {
	SrcAddr string
	DstAddr string
	SrcPort int
	DstPort int
}

// Cookie is the admission token returned for a first bare SYN and presented
// with later early data.
type Cookie struct {
	Value      string
	Generation int
	ExpiresAt  int64
	Tuple      Tuple
}

// Admission is the outcome of one early data attempt.
type Admission struct {
	Accepted       bool
	EarlyDataBytes int
	Fallback       bool
	Generation     int
	Reason         string
}

// TfoConfig carries the derivation secret and every hard limit.
type TfoConfig struct {
	Secret            string
	CookieLifetime    int64
	ReplayWindow      int64
	MaxEarlyData      int
	MaxBytesPerPrefix int
	MaxReplayEntries  int
}

// TfoStats reports issuance, admission and replay totals.
type TfoStats struct {
	Issued        int
	Accepted      int
	Dropped       int
	Fallbacks     int
	ReplayEntries int
	BytesAccepted int
}

// TfoCookieGate owns cookie derivation, replay tracking and early data
// admission.
type TfoCookieGate struct {
	cfg TfoConfig

	mu          sync.Mutex
	now         int64
	generation  int
	replay      map[string]int64
	replayMin   int64
	prefixBytes map[string]int
	stats       TfoStats
}

type snapshotEnvelope struct {
	Payload json.RawMessage `json:"payload"`
	MAC     string          `json:"mac"`
}

type snapshotPayload struct {
	Version     int              `json:"version"`
	Config      TfoConfig        `json:"config"`
	Now         int64            `json:"now"`
	Generation  int              `json:"generation"`
	Replay      map[string]int64 `json:"replay"`
	PrefixBytes map[string]int   `json:"prefix_bytes"`
	Stats       TfoStats         `json:"stats"`
}

// NewTfoCookieGate builds an empty gate with the given limits.
func NewTfoCookieGate(cfg TfoConfig) *TfoCookieGate {
	return &TfoCookieGate{
		cfg:         cfg,
		generation:  1,
		replay:      make(map[string]int64),
		replayMin:   math.MaxInt64,
		prefixBytes: make(map[string]int),
	}
}

// Config returns the limits the gate was built with.
func (g *TfoCookieGate) Config() TfoConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// SetNow moves the logical clock.
func (g *TfoCookieGate) SetNow(now int64) {
	g.mu.Lock()
	g.now = now
	g.mu.Unlock()
}

// Now returns the logical clock.
func (g *TfoCookieGate) Now() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now
}

// Generation returns the current cookie derivation generation.
func (g *TfoCookieGate) Generation() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// Issue derives a cookie for a first bare SYN without early data.
func (g *TfoCookieGate) Issue(t Tuple) (Cookie, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !validConfig(g.cfg) {
		return Cookie{}, ErrInvalidConfig
	}
	if !validTuple(t) {
		return Cookie{}, ErrInvalidTuple
	}

	g.stats.Issued++
	return Cookie{
		Value:      deriveCookie(g.cfg.Secret, g.generation, t),
		Generation: g.generation,
		ExpiresAt:  addSaturated(g.now, g.cfg.CookieLifetime),
		Tuple:      t,
	}, nil
}

// Validate checks cookie shape, generation and expiry without a connection
// tuple.
func (g *TfoCookieGate) Validate(c Cookie) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !validConfig(g.cfg) {
		return ErrInvalidConfig
	}
	return g.validateLocked(c)
}

// Open admits or drops early data for a cookie-bearing SYN.
func (g *TfoCookieGate) Open(t Tuple, cookie Cookie, earlyData []byte) (Admission, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !validConfig(g.cfg) {
		return Admission{
			Fallback:   true,
			Generation: g.generation,
			Reason:     ErrInvalidConfig.Error(),
		}, ErrInvalidConfig
	}

	if !validTuple(t) {
		return g.dropLocked(ErrInvalidTuple)
	}
	if err := g.validateLocked(cookie); err != nil {
		return g.dropLocked(err)
	}
	if cookie.Tuple != t {
		return g.dropLocked(ErrCookieTupleMismatch)
	}

	dataBytes := len(earlyData)
	if dataBytes > g.cfg.MaxEarlyData {
		return g.dropLocked(ErrEarlyDataTooLarge)
	}
	if expiresAt, exists := g.replay[cookie.Value]; exists {
		if g.now < expiresAt {
			return g.dropLocked(ErrCookieReplay)
		}
		g.deleteReplayLocked(cookie.Value, expiresAt)
	}
	if len(g.replay) >= g.cfg.MaxReplayEntries {
		g.purgeReplayLocked(g.now)
	}
	if len(g.replay) >= g.cfg.MaxReplayEntries {
		return g.dropLocked(ErrOverBudget)
	}

	used := g.prefixBytes[t.SrcAddr]
	if used < 0 || used > g.cfg.MaxBytesPerPrefix ||
		dataBytes > g.cfg.MaxBytesPerPrefix-used {
		return g.dropLocked(ErrPrefixBudget)
	}

	expiresAt := addSaturated(g.now, g.cfg.ReplayWindow)
	g.replay[cookie.Value] = expiresAt
	if expiresAt < g.replayMin {
		g.replayMin = expiresAt
	}
	if dataBytes > 0 {
		g.prefixBytes[t.SrcAddr] = used + dataBytes
	}
	g.stats.Accepted++
	g.stats.BytesAccepted += dataBytes

	return Admission{
		Accepted:       true,
		EarlyDataBytes: dataBytes,
		Generation:     g.generation,
	}, nil
}

// Rotate starts a new derivation generation and clears the replay table.
func (g *TfoCookieGate) Rotate() (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !validConfig(g.cfg) {
		return 0, ErrInvalidConfig
	}
	if g.generation == math.MaxInt {
		return 0, ErrInvalidConfig
	}

	g.generation++
	g.replay = make(map[string]int64)
	g.replayMin = math.MaxInt64
	return g.generation, nil
}

// PrefixBytes reports the accepted early data bytes recorded for a source
// prefix.
func (g *TfoCookieGate) PrefixBytes(prefix string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.prefixBytes[prefix]
}

// ReplayEntries reports the number of live replay table entries.
func (g *TfoCookieGate) ReplayEntries() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.purgeReplayLocked(g.now)
	return len(g.replay)
}

// Stats reports issuance, admission and replay totals.
func (g *TfoCookieGate) Stats() TfoStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.purgeReplayLocked(g.now)
	stats := g.stats
	stats.ReplayEntries = len(g.replay)
	return stats
}

// Snapshot exports the generation, replay table, counters and logical clock.
func (g *TfoCookieGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !validConfig(g.cfg) {
		return nil, ErrInvalidConfig
	}
	g.purgeReplayLocked(g.now)

	replay := make(map[string]int64, len(g.replay))
	for value, expiresAt := range g.replay {
		replay[value] = expiresAt
	}
	prefixes := make(map[string]int, len(g.prefixBytes))
	for prefix, n := range g.prefixBytes {
		prefixes[prefix] = n
	}
	stats := g.stats
	stats.ReplayEntries = len(replay)

	payload, err := json.Marshal(snapshotPayload{
		Version:     snapshotVersion,
		Config:      g.cfg,
		Now:         g.now,
		Generation:  g.generation,
		Replay:      replay,
		PrefixBytes: prefixes,
		Stats:       stats,
	})
	if err != nil {
		return nil, ErrBadSnapshot
	}

	envelope, err := json.Marshal(snapshotEnvelope{
		Payload: payload,
		MAC:     hex.EncodeToString(snapshotMAC(g.cfg.Secret, payload)),
	})
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return envelope, nil
}

// Restore replaces the whole gate state from a snapshot.
func (g *TfoCookieGate) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := decodeStrictJSON(data, &envelope); err != nil ||
		len(envelope.Payload) == 0 || envelope.MAC == "" {
		return ErrBadSnapshot
	}

	payloadMAC, err := hex.DecodeString(envelope.MAC)
	if err != nil {
		return ErrBadSnapshot
	}

	var payload snapshotPayload
	if err := decodeStrictJSON(envelope.Payload, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || !validConfig(payload.Config) ||
		payload.Generation < 1 || payload.Generation == math.MaxInt ||
		!validSnapshotState(payload) {
		return ErrBadSnapshot
	}
	if !hmac.Equal(payloadMAC, snapshotMAC(payload.Config.Secret, envelope.Payload)) {
		return ErrBadSnapshot
	}

	stats := payload.Stats
	stats.ReplayEntries = 0
	prefixes := make(map[string]int, len(payload.PrefixBytes))
	for prefix, n := range payload.PrefixBytes {
		prefixes[prefix] = n
	}

	g.mu.Lock()
	g.cfg = payload.Config
	g.now = payload.Now
	g.generation = payload.Generation + 1
	g.replay = make(map[string]int64)
	g.replayMin = math.MaxInt64
	g.prefixBytes = prefixes
	g.stats = stats
	g.mu.Unlock()
	return nil
}

func (g *TfoCookieGate) validateLocked(c Cookie) error {
	if c.Value == "" || !validTuple(c.Tuple) {
		return ErrCookieMalformed
	}
	if c.Generation != g.generation {
		return ErrCookieGeneration
	}
	if c.ExpiresAt <= g.now ||
		c.ExpiresAt > addSaturated(g.now, g.cfg.CookieLifetime) {
		return ErrCookieExpired
	}

	expected := deriveCookie(g.cfg.Secret, c.Generation, c.Tuple)
	if !hmac.Equal([]byte(c.Value), []byte(expected)) {
		return ErrCookieMalformed
	}
	return nil
}

func (g *TfoCookieGate) dropLocked(err error) (Admission, error) {
	g.stats.Dropped++
	g.stats.Fallbacks++
	return Admission{
		Fallback:   true,
		Generation: g.generation,
		Reason:     err.Error(),
	}, err
}

func (g *TfoCookieGate) purgeReplayLocked(now int64) {
	if len(g.replay) == 0 {
		g.replayMin = math.MaxInt64
		return
	}
	if now < g.replayMin {
		return
	}
	for value, expiresAt := range g.replay {
		if now >= expiresAt {
			delete(g.replay, value)
		}
	}
	g.recomputeReplayMinLocked()
}

func (g *TfoCookieGate) deleteReplayLocked(value string, expiresAt int64) {
	delete(g.replay, value)
	if expiresAt == g.replayMin {
		g.recomputeReplayMinLocked()
	}
}

func (g *TfoCookieGate) recomputeReplayMinLocked() {
	g.replayMin = math.MaxInt64
	for _, expiresAt := range g.replay {
		if expiresAt < g.replayMin {
			g.replayMin = expiresAt
		}
	}
}

func validConfig(cfg TfoConfig) bool {
	return cfg.Secret != "" &&
		cfg.CookieLifetime > 0 &&
		cfg.ReplayWindow > 0 &&
		cfg.MaxEarlyData >= 0 &&
		cfg.MaxBytesPerPrefix > 0 &&
		cfg.MaxReplayEntries > 0
}

func validTuple(t Tuple) bool {
	return t.SrcAddr != "" && t.DstAddr != "" &&
		t.SrcPort > 0 && t.SrcPort <= 65535 &&
		t.DstPort > 0 && t.DstPort <= 65535
}

func validSnapshotState(payload snapshotPayload) bool {
	if payload.Stats.Issued < 0 || payload.Stats.Accepted < 0 ||
		payload.Stats.Dropped < 0 || payload.Stats.Fallbacks < 0 ||
		payload.Stats.BytesAccepted < 0 ||
		len(payload.Replay) > payload.Config.MaxReplayEntries {
		return false
	}
	for value := range payload.Replay {
		if value == "" {
			return false
		}
	}
	for prefix, n := range payload.PrefixBytes {
		if prefix == "" || n < 0 || n > payload.Config.MaxBytesPerPrefix {
			return false
		}
	}
	return true
}

func deriveCookie(secret string, generation int, t Tuple) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(cookieDomain))
	writeInt64(mac, int64(generation))
	writeString(mac, t.SrcAddr)
	writeString(mac, t.DstAddr)
	writeInt64(mac, int64(t.SrcPort))
	writeInt64(mac, int64(t.DstPort))
	return hex.EncodeToString(mac.Sum(nil))
}

func snapshotMAC(secret string, payload []byte) []byte {
	key := sha256.Sum256([]byte(snapshotDomain + secret))
	mac := hmac.New(sha256.New, key[:])
	mac.Write(payload)
	return mac.Sum(nil)
}

func writeString(w io.Writer, value string) {
	writeInt64(w, int64(len(value)))
	_, _ = io.WriteString(w, value)
}

func writeInt64(w io.Writer, value int64) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(value))
	_, _ = w.Write(buf[:])
}

func addSaturated(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	if b < 0 && a < math.MinInt64-b {
		return math.MinInt64
	}
	return a + b
}

func decodeStrictJSON(data []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return ErrBadSnapshot
		}
		return err
	}
	return nil
}
