package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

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
	mu  sync.Mutex
}

// NewTfoCookieGate builds an empty gate with the given limits.
func NewTfoCookieGate(cfg TfoConfig) *TfoCookieGate {
	return &TfoCookieGate{cfg: cfg}
}

// Config returns the limits the gate was built with.
func (g *TfoCookieGate) Config() TfoConfig {
	return g.cfg
}

// SetNow moves the logical clock.
func (g *TfoCookieGate) SetNow(now int64) {
}

// Now returns the logical clock.
func (g *TfoCookieGate) Now() int64 {
	return 0
}

// Generation returns the current cookie derivation generation.
func (g *TfoCookieGate) Generation() int {
	return 0
}

// Issue derives a cookie for a first bare SYN without early data.
func (g *TfoCookieGate) Issue(t Tuple) (Cookie, error) {
	return Cookie{}, errNotImplemented
}

// Validate checks cookie shape, generation and expiry without a connection
// tuple.
func (g *TfoCookieGate) Validate(c Cookie) error {
	return errNotImplemented
}

// Open admits or drops early data for a cookie-bearing SYN.
func (g *TfoCookieGate) Open(t Tuple, cookie Cookie, earlyData []byte) (Admission, error) {
	return Admission{}, errNotImplemented
}

// Rotate starts a new derivation generation and clears the replay table.
func (g *TfoCookieGate) Rotate() (int, error) {
	return 0, errNotImplemented
}

// PrefixBytes reports the accepted early data bytes recorded for a source
// prefix.
func (g *TfoCookieGate) PrefixBytes(prefix string) int {
	return 0
}

// ReplayEntries reports the number of live replay table entries.
func (g *TfoCookieGate) ReplayEntries() int {
	return 0
}

// Stats reports issuance, admission and replay totals.
func (g *TfoCookieGate) Stats() TfoStats {
	return TfoStats{}
}

// Snapshot exports the generation, replay table, counters and logical clock.
func (g *TfoCookieGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole gate state from a snapshot.
func (g *TfoCookieGate) Restore(data []byte) error {
	return errNotImplemented
}
