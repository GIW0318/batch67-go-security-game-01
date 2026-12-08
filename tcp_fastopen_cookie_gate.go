package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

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
	cfg        FastopenConfig
	mu         sync.Mutex
	generation uint64
	seq        uint64
	byAddress  map[string]Cookie
	byValue    map[string]Cookie
	issueCount map[string]int
	revoked    map[string]bool
	conns      map[string]*fastopenConn
	stats      FastopenStats
}

// fastopenConn is one connection attempt and its early data cache.
type fastopenConn struct {
	connID  string
	address string
	state   string
	data    []byte
	reason  string
}

// NewTcpFastopenCookieGate builds an empty gate with the given bounds.
func NewTcpFastopenCookieGate(cfg FastopenConfig) *TcpFastopenCookieGate {
	generation := uint64(1)
	return &TcpFastopenCookieGate{
		cfg:        cfg,
		generation: generation,
		byAddress:  make(map[string]Cookie),
		byValue:    make(map[string]Cookie),
		issueCount: make(map[string]int),
		revoked:    make(map[string]bool),
		conns:      make(map[string]*fastopenConn),
	}
}

// Config returns the bounds the gate was built with.
func (g *TcpFastopenCookieGate) Config() FastopenConfig {
	return g.cfg
}

// IssueCookie signs a new cookie for one address in the current generation.
func (g *TcpFastopenCookieGate) IssueCookie(address string) (Cookie, error) {
	return Cookie{}, errNotImplemented
}

// Cookie returns the latest cookie issued for one address.
func (g *TcpFastopenCookieGate) Cookie(address string) (Cookie, bool) {
	return Cookie{}, false
}

// Revoke marks every cookie of one address as revoked.
func (g *TcpFastopenCookieGate) Revoke(address string) error {
	return errNotImplemented
}

// RotateKey advances the key generation and returns it.
func (g *TcpFastopenCookieGate) RotateKey() uint64 {
	return 0
}

// Generation returns the current key generation.
func (g *TcpFastopenCookieGate) Generation() uint64 {
	return 0
}

// Accept verifies a cookie and buffers early data when the cookie is valid.
func (g *TcpFastopenCookieGate) Accept(req FastopenRequest) (AcceptVerdict, error) {
	return AcceptVerdict{}, errNotImplemented
}

// HandshakeComplete delivers buffered early data once at handshake completion.
func (g *TcpFastopenCookieGate) HandshakeComplete(connID string) (DeliveryResult, error) {
	return DeliveryResult{}, errNotImplemented
}

// HandshakeFailed discards the early data cache of one connection.
func (g *TcpFastopenCookieGate) HandshakeFailed(connID string) error {
	return errNotImplemented
}

// PendingEarlyData reports how many early data bytes are cached for one
// connection without exposing them.
func (g *TcpFastopenCookieGate) PendingEarlyData(connID string) int {
	return 0
}

// ConnState reports the state of one fast open connection.
func (g *TcpFastopenCookieGate) ConnState(connID string) (ConnSnapshot, bool) {
	return ConnSnapshot{}, false
}

// Stats reports the counters of the gate.
func (g *TcpFastopenCookieGate) Stats() FastopenStats {
	return FastopenStats{}
}

// Snapshot exports generations, cookies, revocations, connections and
// counters.
func (g *TcpFastopenCookieGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state with a snapshot.
func (g *TcpFastopenCookieGate) Restore(data []byte) error {
	return errNotImplemented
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

// marshalFastopenSnapshot encodes a snapshot.
func marshalFastopenSnapshot(snap fastopenSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// cookieValue renders the cookie value of one address and generation.
func cookieValue(address string, generation uint64, seq uint64) string {
	return fmt.Sprintf("%s#%d#%d", address, generation, seq)
}
