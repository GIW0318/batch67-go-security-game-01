package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Errors reported while issuing and verifying fast open cookies.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrIssueBudget     = errors.New("cookie issue budget exhausted")
	ErrAddressRevoked  = errors.New("address is revoked")
	ErrConnExists      = errors.New("connection already exists")
	ErrConnNotFound    = errors.New("connection not found")
	ErrConnBudget      = errors.New("connection budget exhausted")
	ErrConnClosed      = errors.New("connection already finished")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Reasons recorded on accept and delivery verdicts.
const (
	ReasonAccepted          = "accepted"
	ReasonCookieMismatch    = "cookie-mismatch"
	ReasonAddressMismatch   = "address-mismatch"
	ReasonRevoked           = "revoked"
	ReasonGenerationExpired = "generation-expired"
	ReasonEarlyDataBudget   = "early-data-budget"
	ReasonUnackedBudget     = "unacked-budget"
	ReasonDelivered         = "delivered"
	ReasonNotDelivered      = "not-delivered"
)

// Connection states kept by the gate.
const (
	ConnBuffered  = "buffered"
	ConnFallback  = "fallback"
	ConnDelivered = "delivered"
	ConnFailed    = "failed"
)

// FastopenConfig bounds one gate.
type FastopenConfig struct {
	MaxIssuesPerAddress int
	MaxEarlyDataBytes   int
	MaxUnackedBytes     int
	OverlapGenerations  int
	MaxConnections      int
}

// Cookie is one fast open credential bound to an address and key generation.
type Cookie struct {
	Address    string
	Generation uint64
	Value      string
	Revoked    bool
}

// FastopenRequest is one connection attempt carrying a cookie and early data.
type FastopenRequest struct {
	ConnID    string
	Address   string
	Cookie    Cookie
	EarlyData []byte
}

// AcceptVerdict is the disposition of one fast open attempt.
type AcceptVerdict struct {
	EarlyDataAccepted bool
	Fallback          bool
	Reason            string
	BufferedBytes     int
	Generation        uint64
}

// DeliveryResult is the disposition of a finished handshake.
type DeliveryResult struct {
	ConnID    string
	Data      []byte
	Delivered bool
	Reason    string
}

// ConnSnapshot is the externally visible state of one fast open connection.
type ConnSnapshot struct {
	ConnID        string
	Address       string
	State         string
	BufferedBytes int
	Fallback      bool
	Reason        string
}

// FastopenStats counts the activity of one gate.
type FastopenStats struct {
	Generation        uint64
	Connections       int
	CookiesIssued     int
	IssuesRejected    int
	Accepts           int
	EarlyAccepted     int
	Fallbacks         int
	EarlyDelivered    int
	EarlyDiscarded    int
	HandshakeFailures int
	UnackedBytes      int
}

// TcpFastopenCookieGate issues fast open cookies and gates early data.
type TcpFastopenCookieGate struct {
	cfg         FastopenConfig
	mu          sync.Mutex
	generation  uint64
	seq         uint64
	byAddress   map[string]Cookie
	byValue     map[string]Cookie
	issueCount  map[string]int
	revoked     map[string]bool
	cookieOrder []Cookie
	conns       map[string]*fastopenConn
	stats       FastopenStats
}

// fastopenConn is one connection attempt and its early data cache.
type fastopenConn struct {
	ConnID   string `json:"conn_id"`
	Address  string `json:"address"`
	State    string `json:"state"`
	Data     []byte `json:"data,omitempty"`
	Reason   string `json:"reason"`
	Fallback bool   `json:"fallback"`
}

// NewTcpFastopenCookieGate builds an empty gate with the given bounds.
func NewTcpFastopenCookieGate(cfg FastopenConfig) *TcpFastopenCookieGate {
	cfg = normalizeFastopenConfig(cfg)
	return &TcpFastopenCookieGate{
		cfg:        cfg,
		generation: 1,
		byAddress:  make(map[string]Cookie),
		byValue:    make(map[string]Cookie),
		issueCount: make(map[string]int),
		revoked:    make(map[string]bool),
		conns:      make(map[string]*fastopenConn),
		stats: FastopenStats{
			Generation: 1,
		},
	}
}

// Config returns the bounds the gate was built with.
func (g *TcpFastopenCookieGate) Config() FastopenConfig {
	return g.cfg
}

// IssueCookie signs a new cookie for one address in the current generation.
func (g *TcpFastopenCookieGate) IssueCookie(address string) (Cookie, error) {
	if address == "" {
		return Cookie{}, fmt.Errorf("%w: address is empty", ErrInvalidArgument)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if g.revoked[address] {
		g.stats.IssuesRejected++
		return Cookie{}, fmt.Errorf("%w: %s", ErrAddressRevoked, address)
	}
	if g.issueCount[address] >= g.cfg.MaxIssuesPerAddress {
		g.stats.IssuesRejected++
		return Cookie{}, fmt.Errorf("%w: address=%s limit=%d", ErrIssueBudget, address, g.cfg.MaxIssuesPerAddress)
	}

	g.seq++
	cookie := Cookie{
		Address:    address,
		Generation: g.generation,
		Value:      cookieValue(address, g.generation, g.seq),
	}
	g.byAddress[address] = cookie
	g.byValue[cookie.Value] = cookie
	g.cookieOrder = append(g.cookieOrder, cookie)
	g.issueCount[address]++
	g.stats.CookiesIssued++
	return cookie, nil
}

// Cookie returns the latest cookie issued for one address.
func (g *TcpFastopenCookieGate) Cookie(address string) (Cookie, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	cookie, ok := g.byAddress[address]
	return cookie, ok
}

// Revoke marks every cookie of one address as revoked.
func (g *TcpFastopenCookieGate) Revoke(address string) error {
	if address == "" {
		return fmt.Errorf("%w: address is empty", ErrInvalidArgument)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.revoked[address] = true
	if cookie, ok := g.byAddress[address]; ok {
		cookie.Revoked = true
		g.byAddress[address] = cookie
		if stored, ok := g.byValue[cookie.Value]; ok {
			stored.Revoked = true
			g.byValue[cookie.Value] = stored
		}
	}
	return nil
}

// RotateKey advances the key generation and returns it.
func (g *TcpFastopenCookieGate) RotateKey() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.generation++
	g.issueCount = make(map[string]int)
	g.stats.Generation = g.generation
	return g.generation
}

// Generation returns the current key generation.
func (g *TcpFastopenCookieGate) Generation() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.generation
}

// Accept verifies a cookie and buffers early data when the cookie is valid.
func (g *TcpFastopenCookieGate) Accept(req FastopenRequest) (AcceptVerdict, error) {
	if req.ConnID == "" || req.Address == "" {
		return AcceptVerdict{}, fmt.Errorf("%w: conn id and address are required", ErrInvalidArgument)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if _, exists := g.conns[req.ConnID]; exists {
		return AcceptVerdict{}, fmt.Errorf("%w: conn_id=%s", ErrConnExists, req.ConnID)
	}
	if len(g.conns) >= g.cfg.MaxConnections {
		return AcceptVerdict{}, fmt.Errorf("%w: limit=%d", ErrConnBudget, g.cfg.MaxConnections)
	}

	g.stats.Accepts++
	verdict := AcceptVerdict{Generation: g.generation}

	reason, valid := g.verifyCookieLocked(req.Address, req.Cookie)
	if !valid {
		g.recordFallbackLocked(req, reason)
		verdict.Fallback = true
		verdict.Reason = reason
		return verdict, nil
	}

	payloadSize := len(req.EarlyData)
	if payloadSize > g.cfg.MaxEarlyDataBytes {
		g.recordFallbackLocked(req, ReasonEarlyDataBudget)
		verdict.Fallback = true
		verdict.Reason = ReasonEarlyDataBudget
		return verdict, nil
	}
	if g.stats.UnackedBytes > g.cfg.MaxUnackedBytes || payloadSize > g.cfg.MaxUnackedBytes-g.stats.UnackedBytes {
		g.recordFallbackLocked(req, ReasonUnackedBudget)
		verdict.Fallback = true
		verdict.Reason = ReasonUnackedBudget
		return verdict, nil
	}

	payload := make([]byte, payloadSize)
	copy(payload, req.EarlyData)

	conn := &fastopenConn{
		ConnID:  req.ConnID,
		Address: req.Address,
		State:   ConnBuffered,
		Data:    payload,
		Reason:  ReasonAccepted,
	}
	g.conns[req.ConnID] = conn
	g.stats.EarlyAccepted++
	g.stats.UnackedBytes += payloadSize

	verdict.EarlyDataAccepted = true
	verdict.Reason = ReasonAccepted
	verdict.BufferedBytes = payloadSize
	return verdict, nil
}

// HandshakeComplete delivers buffered early data once at handshake completion.
func (g *TcpFastopenCookieGate) HandshakeComplete(connID string) (DeliveryResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	conn, ok := g.conns[connID]
	if !ok {
		return DeliveryResult{}, fmt.Errorf("%w: conn_id=%s", ErrConnNotFound, connID)
	}

	switch conn.State {
	case ConnBuffered:
		data := conn.Data
		g.stats.UnackedBytes -= len(data)
		conn.Data = nil
		conn.State = ConnDelivered
		conn.Reason = ReasonDelivered
		g.stats.EarlyDelivered++
		return DeliveryResult{
			ConnID:    connID,
			Data:      data,
			Delivered: true,
			Reason:    ReasonDelivered,
		}, nil
	case ConnFallback:
		conn.State = ConnDelivered
		conn.Reason = ReasonNotDelivered
		return DeliveryResult{
			ConnID:    connID,
			Delivered: false,
			Reason:    ReasonNotDelivered,
		}, nil
	case ConnDelivered, ConnFailed:
		return DeliveryResult{}, fmt.Errorf("%w: conn_id=%s state=%s", ErrConnClosed, connID, conn.State)
	default:
		return DeliveryResult{}, fmt.Errorf("%w: conn_id=%s state=%s", ErrConnClosed, connID, conn.State)
	}
}

// HandshakeFailed discards the early data cache of one connection.
func (g *TcpFastopenCookieGate) HandshakeFailed(connID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	conn, ok := g.conns[connID]
	if !ok {
		return fmt.Errorf("%w: conn_id=%s", ErrConnNotFound, connID)
	}
	if conn.State == ConnDelivered || conn.State == ConnFailed {
		return fmt.Errorf("%w: conn_id=%s state=%s", ErrConnClosed, connID, conn.State)
	}

	if conn.State == ConnBuffered {
		g.stats.UnackedBytes -= len(conn.Data)
		clear(conn.Data)
		conn.Data = nil
		g.stats.EarlyDiscarded++
	}

	conn.State = ConnFailed
	conn.Reason = ReasonNotDelivered
	g.stats.HandshakeFailures++
	return nil
}

// PendingEarlyData reports how many early data bytes are cached for one
// connection without exposing them.
func (g *TcpFastopenCookieGate) PendingEarlyData(connID string) int {
	g.mu.Lock()
	defer g.mu.Unlock()

	conn, ok := g.conns[connID]
	if !ok || conn.State != ConnBuffered {
		return 0
	}
	return len(conn.Data)
}

// ConnState reports the state of one fast open connection.
func (g *TcpFastopenCookieGate) ConnState(connID string) (ConnSnapshot, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	conn, ok := g.conns[connID]
	if !ok {
		return ConnSnapshot{}, false
	}

	bufferedBytes := 0
	if conn.State == ConnBuffered {
		bufferedBytes = len(conn.Data)
	}
	return ConnSnapshot{
		ConnID:        conn.ConnID,
		Address:       conn.Address,
		State:         conn.State,
		BufferedBytes: bufferedBytes,
		Fallback:      conn.Fallback,
		Reason:        conn.Reason,
	}, true
}

// Stats reports the counters of the gate.
func (g *TcpFastopenCookieGate) Stats() FastopenStats {
	g.mu.Lock()
	defer g.mu.Unlock()

	stats := g.stats
	stats.Generation = g.generation
	stats.Connections = len(g.conns)
	return stats
}

// Snapshot exports generations, cookies, revocations, connections and
// counters.
func (g *TcpFastopenCookieGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	cookies := append([]Cookie(nil), g.cookieOrder...)
	connections := make([]fastopenConn, 0, len(g.conns))
	for _, conn := range g.conns {
		connections = append(connections, *conn)
	}

	issueCount := make(map[string]int, len(g.issueCount))
	for address, count := range g.issueCount {
		issueCount[address] = count
	}

	revoked := make([]string, 0, len(g.revoked))
	for address := range g.revoked {
		revoked = append(revoked, address)
	}
	sort.Strings(revoked)

	snapshot := fastopenSnapshot{
		Config:     g.cfg,
		Generation: g.generation,
		Seq:        g.seq,
		Cookies:    cookies,
		IssueCount: issueCount,
		Revoked:    revoked,
		Conns:      connections,
		Stats:      g.stats,
	}
	snapshot.Stats.Generation = g.generation
	snapshot.Stats.Connections = len(g.conns)
	return marshalFastopenSnapshot(snapshot)
}

// Restore replaces the whole gate state with a snapshot.
func (g *TcpFastopenCookieGate) Restore(data []byte) error {
	var snapshot fastopenSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}
	if err := validateFastopenSnapshot(snapshot); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.cfg = normalizeFastopenConfig(snapshot.Config)
	g.generation = snapshot.Generation
	g.seq = snapshot.Seq
	g.byAddress = make(map[string]Cookie)
	g.byValue = make(map[string]Cookie)
	g.issueCount = make(map[string]int, len(snapshot.IssueCount))
	g.revoked = make(map[string]bool, len(snapshot.Revoked))
	g.cookieOrder = append([]Cookie(nil), snapshot.Cookies...)
	g.conns = make(map[string]*fastopenConn, len(snapshot.Conns))

	for _, cookie := range snapshot.Cookies {
		g.byValue[cookie.Value] = cookie
		g.byAddress[cookie.Address] = cookie
	}
	for address, count := range snapshot.IssueCount {
		g.issueCount[address] = count
	}
	for _, address := range snapshot.Revoked {
		g.revoked[address] = true
	}

	unackedBytes := 0
	for index := range snapshot.Conns {
		conn := snapshot.Conns[index]
		if conn.State != ConnBuffered {
			clear(conn.Data)
			conn.Data = nil
		}
		g.conns[conn.ConnID] = &conn
		if conn.State == ConnBuffered {
			unackedBytes += len(conn.Data)
		}
	}

	g.stats = snapshot.Stats
	g.stats.Generation = g.generation
	g.stats.UnackedBytes = unackedBytes
	g.stats.Connections = len(g.conns)
	return nil
}

// fastopenSnapshot is the serialized form written by Snapshot.
type fastopenSnapshot struct {
	Config     FastopenConfig
	Generation uint64
	Seq        uint64
	Cookies    []Cookie
	IssueCount map[string]int
	Revoked    []string
	Conns      []fastopenConn
	Stats      FastopenStats
}

// validFastopenConfig reports whether the bounds are usable.
func validFastopenConfig(cfg FastopenConfig) bool {
	return cfg.MaxIssuesPerAddress > 0 &&
		cfg.MaxEarlyDataBytes > 0 &&
		cfg.MaxUnackedBytes > 0 &&
		cfg.OverlapGenerations >= 0 &&
		cfg.MaxConnections > 0
}

func normalizeFastopenConfig(cfg FastopenConfig) FastopenConfig {
	if cfg.MaxIssuesPerAddress <= 0 {
		cfg.MaxIssuesPerAddress = 4
	}
	if cfg.MaxEarlyDataBytes <= 0 {
		cfg.MaxEarlyDataBytes = 64
	}
	if cfg.MaxUnackedBytes <= 0 {
		cfg.MaxUnackedBytes = 1024
	}
	if cfg.OverlapGenerations < 0 {
		cfg.OverlapGenerations = 1
	}
	if cfg.MaxConnections <= 0 {
		cfg.MaxConnections = 1024
	}
	return cfg
}

func validateFastopenSnapshot(snapshot fastopenSnapshot) error {
	if snapshot.Generation == 0 {
		return errors.New("generation must be positive")
	}
	if !validFastopenConfig(snapshot.Config) {
		return errors.New("config bounds are invalid")
	}

	cookieValues := make(map[string]struct{}, len(snapshot.Cookies))
	for index, cookie := range snapshot.Cookies {
		if cookie.Address == "" {
			return fmt.Errorf("cookie %d has an empty address", index)
		}
		if cookie.Value == "" {
			return fmt.Errorf("cookie %d has an empty value", index)
		}
		if cookie.Generation == 0 || cookie.Generation > snapshot.Generation {
			return fmt.Errorf("cookie %d has an invalid generation", index)
		}
		if _, exists := cookieValues[cookie.Value]; exists {
			return fmt.Errorf("duplicate cookie value %q", cookie.Value)
		}
		cookieValues[cookie.Value] = struct{}{}
	}

	connectionIDs := make(map[string]struct{}, len(snapshot.Conns))
	for index, conn := range snapshot.Conns {
		if conn.ConnID == "" {
			return fmt.Errorf("connection %d has an empty id", index)
		}
		if conn.Address == "" {
			return fmt.Errorf("connection %q has an empty address", conn.ConnID)
		}
		if _, exists := connectionIDs[conn.ConnID]; exists {
			return fmt.Errorf("duplicate connection id %q", conn.ConnID)
		}
		connectionIDs[conn.ConnID] = struct{}{}

		switch conn.State {
		case ConnBuffered, ConnFallback, ConnDelivered, ConnFailed:
		default:
			return fmt.Errorf("connection %q has unknown state %q", conn.ConnID, conn.State)
		}
		if conn.State != ConnBuffered && len(conn.Data) != 0 {
			return fmt.Errorf("finished connection %q retains early data", conn.ConnID)
		}
	}

	for address, count := range snapshot.IssueCount {
		if address == "" {
			return errors.New("issue count has an empty address")
		}
		if count < 0 {
			return fmt.Errorf("issue count for %q is negative", address)
		}
	}
	for _, address := range snapshot.Revoked {
		if address == "" {
			return errors.New("revocation list contains an empty address")
		}
	}
	return nil
}

// marshalFastopenSnapshot encodes a snapshot.
func marshalFastopenSnapshot(snap fastopenSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// cookieValue renders the cookie value of one address and generation.
func cookieValue(address string, generation uint64, seq uint64) string {
	return fmt.Sprintf("%s#%d#%d", address, generation, seq)
}

func (g *TcpFastopenCookieGate) verifyCookieLocked(address string, cookie Cookie) (string, bool) {
	if cookie.Address == "" || cookie.Value == "" {
		return ReasonCookieMismatch, false
	}
	if cookie.Address != address {
		return ReasonAddressMismatch, false
	}
	if g.revoked[address] || cookie.Revoked {
		return ReasonRevoked, false
	}
	if cookie.Generation == 0 || cookie.Generation > g.generation {
		return ReasonCookieMismatch, false
	}

	age := g.generation - cookie.Generation
	if age > uint64(g.cfg.OverlapGenerations) {
		return ReasonGenerationExpired, false
	}

	stored, ok := g.byValue[cookie.Value]
	if !ok || stored.Address != cookie.Address || stored.Generation != cookie.Generation {
		return ReasonCookieMismatch, false
	}
	return "", true
}

func (g *TcpFastopenCookieGate) recordFallbackLocked(req FastopenRequest, reason string) {
	g.conns[req.ConnID] = &fastopenConn{
		ConnID:   req.ConnID,
		Address:  req.Address,
		State:    ConnFallback,
		Reason:   reason,
		Fallback: true,
	}
	g.stats.Fallbacks++
}
