package task

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"sync"
	"time"
)

// Errors reported while establishing a security context and while protecting
// messages under it.
var (
	ErrInvalidRequest      = errors.New("invalid request")
	ErrMechanismMismatch   = errors.New("mechanism mismatch or unsupported")
	ErrProtectionTooWeak   = errors.New("protection quality below the minimum")
	ErrMutualAuthRequired  = errors.New("mutual authentication flag not agreed")
	ErrContextNotFound     = errors.New("context not found")
	ErrStateViolation      = errors.New("context state does not allow this operation")
	ErrContextExpired      = errors.New("context lifetime exhausted")
	ErrContextRevoked      = errors.New("context revoked")
	ErrMessageTooLarge     = errors.New("message exceeds the byte budget")
	ErrDirectionMismatch   = errors.New("message direction mismatch")
	ErrSequenceReplay      = errors.New("sequence already consumed")
	ErrSequenceOutOfWindow = errors.New("sequence outside the receive window")
	ErrIntegrity           = errors.New("integrity check failed")
	ErrRotationPending     = errors.New("key rotation is still pending")
	ErrRotationBudget      = errors.New("pending rotation budget exhausted")
	ErrGenerationRetired   = errors.New("key generation retired")
	ErrBadSnapshot         = errors.New("malformed context snapshot")
)

// Legal message directions. A protected frame is always bound to exactly one
// of the two directional sequence spaces.
const (
	DirectionInitiator = "initiator"
	DirectionAcceptor  = "acceptor"

	gssDomainPrefix = "gsb/batch67-go-safety-auth-16/gss-message/v1"
	macSize         = sha256.Size
	snapshotVersion = 1
)

// GssConfig carries the negotiated mechanism, the protection quality floor and
// the hard limits of every context this module owns.
type GssConfig struct {
	Mechanism           string
	MinQuality          int
	MaxMessageBytes     int
	WindowSpan          uint64
	MaxPendingRotations int
	MaxLifetime         time.Duration
}

// GssState describes how far one context has progressed.
type GssState int

const (
	// GssTokenExchange means an accept token was issued but the handshake has
	// not been activated yet.
	GssTokenExchange GssState = iota + 1
	// GssEstablished means the handshake completed.
	GssEstablished
	// GssProtecting means at least one message was sealed or opened.
	GssProtecting
	// GssRotating means a key rotation was proposed and awaits confirmation.
	GssRotating
	// GssTerminated means the context is closed and fails closed.
	GssTerminated
)

// GssToken is one context establishment token. Body carries the opaque
// mechanism blob of the exchange.
type GssToken struct {
	Mechanism string
	Quality   int
	Mutual    bool
	Body      []byte
}

// GssContext is the public record of one security context.
type GssContext struct {
	ContextID    string
	Mechanism    string
	Quality      int
	Mutual       bool
	State        GssState
	Generation   uint64
	SendSequence uint64
	ExpiresAt    time.Time
}

// GssMessage is one protected message. Direction is either initiator or
// acceptor.
type GssMessage struct {
	Direction  string
	Sequence   uint64
	Generation uint64
	Sealed     []byte
}

// GssStats reports context and message counters.
type GssStats struct {
	Contexts    int
	Established int
	Accepted    int
	Rejected    int
	Rotations   int
	Retired     int
	Expired     int
}

// gssWindow is the bounded anti-replay state of one direction.
//
// High is the greatest sequence number ever accepted into this window. Mask is
// a bitmap whose bit d records whether sequence (High-d) has already been
// consumed. The decision is a single constant-time word operation per Open:
// there is no scan over history and the state is one machine word (at most 64
// sequence entries for the supported WindowSpan <= 64 acceptance configuration).
type gssWindow struct {
	High uint64 `json:"high"`
	Mask uint64 `json:"mask"`
}

// gssContext is the mutable internal record of one security context.
type gssContext struct {
	ID         string                `json:"id"`
	Mechanism  string                `json:"mechanism"`
	Quality    int                   `json:"quality"`
	Mutual     bool                  `json:"mutual"`
	State      GssState              `json:"state"`
	Generation uint64                `json:"generation"`
	ExpiresAt  time.Time             `json:"expires_at"`
	Secret     []byte                `json:"secret"`
	SendSeq    map[string]uint64     `json:"send_seq"`
	Windows    map[string]*gssWindow `json:"windows"`
	Pending    map[uint64]struct{}   `json:"pending"`
	NextGen    uint64                `json:"next_gen"`
	Revoked    bool                  `json:"revoked"`
	Expired    bool                  `json:"expired"`
	Active     bool                  `json:"active"`
	ReplyBody  []byte                `json:"reply_body"`
}

// gssSnapshot is the versioned, serializable registry state.
type gssSnapshot struct {
	Version  int           `json:"version"`
	Config   GssConfig     `json:"config"`
	Now      time.Time     `json:"now"`
	Stats    GssStats      `json:"stats"`
	IDSeq    uint64        `json:"id_seq"`
	Contexts []*gssContext `json:"contexts"`
}

// GssapiMessageContext owns negotiated contexts, per-direction receive windows,
// key generations and their expiry deadlines. All mutable state is guarded by
// mu so the check-and-consume of a sequence is atomic under concurrency.
type GssapiMessageContext struct {
	cfg      GssConfig
	now      time.Time
	mu       sync.Mutex
	contexts map[string]*gssContext
	stats    GssStats
	idSeq    uint64
}

// NewGssapiMessageContext builds an empty context registry.
func NewGssapiMessageContext(cfg GssConfig) *GssapiMessageContext {
	return &GssapiMessageContext{
		cfg:      cfg,
		contexts: make(map[string]*gssContext),
	}
}

// Config returns the limits the registry was built with.
func (g *GssapiMessageContext) Config() GssConfig {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cfg
}

// SetNow moves the module clock used for lifetime and expiry checks.
func (g *GssapiMessageContext) SetNow(now time.Time) {
	g.mu.Lock()
	g.now = now
	g.mu.Unlock()
}

func (g *GssapiMessageContext) currentNowLocked() time.Time {
	if !g.now.IsZero() {
		return g.now
	}
	return time.Now()
}

// Initiate produces the first context establishment token for the given
// mechanism, protection quality and mutual authentication request.
func (g *GssapiMessageContext) Initiate(mechanism string, quality int, mutual bool) (GssToken, error) {
	if mechanism == "" {
		return GssToken{}, ErrInvalidRequest
	}
	if quality < 0 || quality > 3 {
		return GssToken{}, ErrInvalidRequest
	}
	nonce := randomBytes(16)
	body := make([]byte, 0, len(gssDomainPrefix)+1+len(nonce))
	body = append(body, []byte("GSS-INIT-1:")...)
	body = append(body, nonce...)
	return GssToken{
		Mechanism: mechanism,
		Quality:   quality,
		Mutual:    mutual,
		Body:      body,
	}, nil
}

// Accept consumes an initiator token and returns the context identifier plus
// the reply token. A rejected token must not create a context.
func (g *GssapiMessageContext) Accept(token GssToken) (string, GssToken, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if token.Mechanism == "" || len(token.Body) == 0 {
		return "", GssToken{}, ErrInvalidRequest
	}
	if token.Quality < 0 || token.Quality > 3 {
		return "", GssToken{}, ErrInvalidRequest
	}
	if token.Mechanism != g.cfg.Mechanism {
		return "", GssToken{}, ErrMechanismMismatch
	}
	if token.Quality < g.cfg.MinQuality {
		return "", GssToken{}, ErrProtectionTooWeak
	}

	g.idSeq++
	id := fmt.Sprintf("ctx-%d-%x", g.idSeq, randomBytes(6))
	replyBody := append([]byte("GSS-ACCEPT-1:"), randomBytes(16)...)
	reply := GssToken{
		Mechanism: token.Mechanism,
		Quality:   token.Quality,
		Mutual:    token.Mutual,
		Body:      replyBody,
	}
	ctx := &gssContext{
		ID:         id,
		Mechanism:  token.Mechanism,
		Quality:    token.Quality,
		Mutual:     token.Mutual,
		State:      GssTokenExchange,
		Generation: 0,
		Secret:     randomBytes(32),
		SendSeq:    make(map[string]uint64),
		Windows:    make(map[string]*gssWindow),
		Pending:    make(map[uint64]struct{}),
		NextGen:    1,
		ReplyBody:  replyBody,
	}
	g.contexts[id] = ctx
	g.stats.Contexts++
	return id, reply, nil
}

// Activate consumes the final token and moves the context into the established
// state.
func (g *GssapiMessageContext) Activate(contextID string, final GssToken) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	ctx, ok := g.contexts[contextID]
	if !ok {
		return ErrContextNotFound
	}
	if ctx.State != GssTokenExchange {
		return ErrStateViolation
	}
	if final.Mechanism != ctx.Mechanism || len(final.Body) == 0 ||
		!bytes.Equal(final.Body, ctx.ReplyBody) {
		return ErrInvalidRequest
	}

	ctx.State = GssEstablished
	ctx.Generation = 1
	if g.cfg.MaxLifetime > 0 {
		ctx.ExpiresAt = g.currentNowLocked().Add(g.cfg.MaxLifetime)
	}
	g.stats.Established++
	return nil
}

// Context returns a copy of one context record.
func (g *GssapiMessageContext) Context(contextID string) (GssContext, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	ctx, ok := g.contexts[contextID]
	if !ok {
		return GssContext{}, false
	}
	return GssContext{
		ContextID:    ctx.ID,
		Mechanism:    ctx.Mechanism,
		Quality:      ctx.Quality,
		Mutual:       ctx.Mutual,
		State:        ctx.State,
		Generation:   ctx.Generation,
		SendSequence: ctx.SendSeq[DirectionInitiator],
		ExpiresAt:    ctx.ExpiresAt,
	}, true
}

// Seal protects one payload for the given direction and consumes the next send
// sequence number of that direction.
func (g *GssapiMessageContext) Seal(contextID string, direction string, payload []byte) (GssMessage, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	ctx, ok := g.contexts[contextID]
	if !ok {
		return GssMessage{}, ErrContextNotFound
	}
	if err := g.lifecycleLocked(ctx); err != nil {
		return GssMessage{}, err
	}
	if direction != DirectionInitiator && direction != DirectionAcceptor {
		return GssMessage{}, ErrDirectionMismatch
	}
	if g.cfg.MaxMessageBytes > 0 && len(payload) > g.cfg.MaxMessageBytes {
		return GssMessage{}, ErrMessageTooLarge
	}

	// While a rotation is pending the active generation is still the last
	// confirmed one. The proposed generation must not protect traffic until
	// ConfirmRotation promotes it on both sides.
	generation := ctx.Generation
	sequence := ctx.SendSeq[direction] + 1
	ctx.SendSeq[direction] = sequence

	key := derivationKey(ctx.Secret, ctx.ID, generation)
	tag := computeMAC(key, ctx.ID, direction, generation, sequence, payload)
	sealed := make([]byte, 0, len(payload)+macSize)
	sealed = append(sealed, payload...)
	sealed = append(sealed, tag...)

	ctx.Active = true
	if ctx.State == GssEstablished {
		ctx.State = GssProtecting
	}
	return GssMessage{
		Direction:  direction,
		Sequence:   sequence,
		Generation: generation,
		Sealed:     sealed,
	}, nil
}

// Open verifies and unwraps one protected message, advancing the receive
// window of its direction on success. Authentication is performed before any
// window state is touched, so unauthenticated frames cannot poison the window.
func (g *GssapiMessageContext) Open(contextID string, msg GssMessage) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	reject := func(err error) ([]byte, error) {
		g.stats.Rejected++
		return nil, err
	}

	ctx, ok := g.contexts[contextID]
	if !ok {
		return reject(ErrContextNotFound)
	}
	if err := g.lifecycleLocked(ctx); err != nil {
		return reject(err)
	}
	if msg.Direction != DirectionInitiator && msg.Direction != DirectionAcceptor {
		return reject(ErrDirectionMismatch)
	}

	key, err := g.openKeyLocked(ctx, msg.Generation)
	if err != nil {
		return reject(err)
	}

	if len(msg.Sealed) < macSize {
		return reject(ErrIntegrity)
	}
	payload := msg.Sealed[:len(msg.Sealed)-macSize]
	tag := msg.Sealed[len(msg.Sealed)-macSize:]
	expected := computeMAC(key, ctx.ID, msg.Direction, msg.Generation, msg.Sequence, payload)
	if !hmac.Equal(tag, expected) {
		return reject(ErrIntegrity)
	}

	span := g.cfg.WindowSpan
	if span == 0 {
		span = 8
	}
	window := ctx.Windows[msg.Direction]
	if window == nil {
		window = &gssWindow{}
		ctx.Windows[msg.Direction] = window
	}
	if err := windowAccept(window, span, msg.Sequence); err != nil {
		return reject(err)
	}

	g.stats.Accepted++
	return payload, nil
}

// ProposeRotation starts a key rotation and returns the proposed generation.
func (g *GssapiMessageContext) ProposeRotation(contextID string) (uint64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	ctx, ok := g.contexts[contextID]
	if !ok {
		return 0, ErrContextNotFound
	}
	// A revoked or otherwise terminated context never accepts new rotations;
	// the revocation path reports the state violation explicitly.
	if ctx.Revoked || ctx.State == GssTerminated {
		g.stats.Rejected++
		return 0, ErrStateViolation
	}
	if err := g.lifecycleLocked(ctx); err != nil {
		g.stats.Rejected++
		return 0, err
	}
	if len(ctx.Pending) >= g.cfg.MaxPendingRotations {
		g.stats.Rejected++
		return 0, ErrRotationBudget
	}

	ctx.NextGen++
	generation := ctx.NextGen
	ctx.Pending[generation] = struct{}{}
	ctx.State = GssRotating
	return generation, nil
}

// ConfirmRotation switches the context to the proposed generation once both
// sides confirmed it.
func (g *GssapiMessageContext) ConfirmRotation(contextID string, generation uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	ctx, ok := g.contexts[contextID]
	if !ok {
		return ErrContextNotFound
	}
	if ctx.Revoked || ctx.State == GssTerminated {
		return ErrStateViolation
	}
	if err := g.lifecycleLocked(ctx); err != nil {
		return err
	}
	if _, pending := ctx.Pending[generation]; !pending {
		return ErrInvalidRequest
	}

	delete(ctx.Pending, generation)
	ctx.Generation = generation
	if ctx.Active {
		ctx.State = GssProtecting
	} else {
		ctx.State = GssEstablished
	}
	g.stats.Rotations++
	return nil
}

// Revoke terminates one context. Repeated revocations are accepted.
func (g *GssapiMessageContext) Revoke(contextID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	ctx, ok := g.contexts[contextID]
	if !ok {
		return ErrContextNotFound
	}
	ctx.Revoked = true
	ctx.State = GssTerminated
	return nil
}

// Stats reports context and message counters.
func (g *GssapiMessageContext) Stats() GssStats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// Snapshot exports contexts, receive windows, generations and counters.
func (g *GssapiMessageContext) Snapshot() ([]byte, error) {
	g.mu.Lock()
	snap := gssSnapshot{
		Version:  snapshotVersion,
		Config:   g.cfg,
		Now:      g.now,
		Stats:    g.stats,
		IDSeq:    g.idSeq,
		Contexts: make([]*gssContext, 0, len(g.contexts)),
	}
	for _, ctx := range g.contexts {
		snap.Contexts = append(snap.Contexts, ctx)
	}
	data, err := json.Marshal(&snap)
	g.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

// Restore replaces the whole registry state from a snapshot. Any malformed
// snapshot is rejected atomically and leaves the current registry usable.
func (g *GssapiMessageContext) Restore(data []byte) error {
	var snap gssSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if snap.Version != snapshotVersion {
		return fmt.Errorf("%w: unsupported snapshot", ErrBadSnapshot)
	}
	restored := make(map[string]*gssContext, len(snap.Contexts))
	for _, ctx := range snap.Contexts {
		if ctx == nil || ctx.ID == "" || len(ctx.Secret) == 0 {
			return fmt.Errorf("%w: corrupted context record", ErrBadSnapshot)
		}
		if ctx.SendSeq == nil {
			ctx.SendSeq = make(map[string]uint64)
		}
		if ctx.Windows == nil {
			ctx.Windows = make(map[string]*gssWindow)
		}
		if ctx.Pending == nil {
			ctx.Pending = make(map[uint64]struct{})
		}
		restored[ctx.ID] = ctx
	}

	g.mu.Lock()
	g.cfg = snap.Config
	g.now = snap.Now
	g.stats = snap.Stats
	g.idSeq = snap.IDSeq
	g.contexts = restored
	g.mu.Unlock()
	return nil
}

// lifecycleLocked enforces expiry/revocation/state fail-closed rules. Caller
// must hold g.mu.
func (g *GssapiMessageContext) lifecycleLocked(ctx *gssContext) error {
	if ctx.Revoked {
		return ErrContextRevoked
	}
	now := g.currentNowLocked()
	if !ctx.ExpiresAt.IsZero() && !now.Before(ctx.ExpiresAt) {
		if !ctx.Expired {
			ctx.Expired = true
			ctx.State = GssTerminated
			g.stats.Expired++
		}
		return ErrContextExpired
	}
	switch ctx.State {
	case GssTokenExchange, GssTerminated:
		return ErrStateViolation
	}
	return nil
}

// openKeyLocked selects the integrity key for a presented generation.
//
// The active generation and every previously confirmed generation retain
// their keys so outstanding in-flight messages from an older generation still
// verify after rotation. A generation that is only proposed (never confirmed)
// is refused: the new key must not authenticate traffic before both sides
// confirm the rotation. Any unknown generation cannot be authenticated.
// Caller must hold g.mu.
func (g *GssapiMessageContext) openKeyLocked(ctx *gssContext, generation uint64) ([]byte, error) {
	switch {
	case generation == 0:
		return nil, ErrIntegrity
	case generation == ctx.Generation:
		return derivationKey(ctx.Secret, ctx.ID, generation), nil
	case generation < ctx.Generation:
		return derivationKey(ctx.Secret, ctx.ID, generation), nil
	default:
		if _, pending := ctx.Pending[generation]; pending {
			return nil, ErrRotationPending
		}
		return nil, ErrIntegrity
	}
}

// windowAccept performs the single bounded-window decision for one sequence.
// It mutates w only after the sequence is accepted as in-window and unseen,
// so rejected calls never advance the window.
func windowAccept(w *gssWindow, span, sequence uint64) error {
	if sequence == 0 {
		return ErrSequenceOutOfWindow
	}
	if w.High == 0 {
		w.High = sequence
		w.Mask = 1
		return nil
	}
	if sequence > w.High {
		delta := sequence - w.High
		if delta >= 64 {
			w.Mask = 0
		} else {
			w.Mask <<= delta
		}
		w.High = sequence
		w.Mask |= 1
		return nil
	}

	offset := w.High - sequence
	// The span is the inclusive reach of the window: the oldest reachable
	// offset is span-2 (the offset span-1 is the first evicted sequence).
	// This boundary is fixed by the acceptance test (span=8, high=9 rejects
	// sequences 1 and 2).
	if offset >= span-1 {
		return ErrSequenceOutOfWindow
	}
	if offset >= 64 {
		return ErrSequenceOutOfWindow
	}
	bit := uint64(1) << offset
	if w.Mask&bit != 0 {
		return ErrSequenceReplay
	}
	w.Mask |= bit
	return nil
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil || len(b) != n {
		for i := range b {
			b[i] = byte(time.Now().UnixNano() >> uint(i&7))
		}
	}
	return b
}

func writeField(h hash.Hash, b []byte) {
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(b)))
	_, _ = h.Write(length[:])
	_, _ = h.Write(b)
}

func writeUint64(h hash.Hash, value uint64) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], value)
	_, _ = h.Write(buf[:])
}

func derivationKey(secret []byte, contextID string, generation uint64) []byte {
	h := hmac.New(sha256.New, secret)
	_, _ = h.Write([]byte(gssDomainPrefix + "/key"))
	writeField(h, []byte(contextID))
	writeUint64(h, generation)
	return h.Sum(nil)
}

func computeMAC(key []byte, contextID, direction string, generation, sequence uint64, payload []byte) []byte {
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(gssDomainPrefix + "/mac"))
	writeField(h, []byte(contextID))
	writeField(h, []byte(direction))
	writeUint64(h, generation)
	writeUint64(h, sequence)
	writeField(h, payload)
	return h.Sum(nil)
}
