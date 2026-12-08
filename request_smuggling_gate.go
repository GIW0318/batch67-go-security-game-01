package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while inspecting request framing.
var (
	ErrInvalidRequest          = errors.New("invalid request")
	ErrAmbiguousFraming        = errors.New("content-length and transfer-encoding are both present")
	ErrContentLengthConflict   = errors.New("content-length headers disagree")
	ErrInvalidContentLength    = errors.New("invalid content-length")
	ErrInvalidTransferEncoding = errors.New("invalid transfer-encoding")
	ErrChunkExtension          = errors.New("chunk extension is not allowed")
	ErrHeaderControl           = errors.New("header contains a control character")
	ErrHeaderTooLarge          = errors.New("header section is too large")
	ErrTooManyHeaders          = errors.New("too many headers")
	ErrBodyTooLarge            = errors.New("request body is too large")
	ErrInvalidMethod           = errors.New("invalid method token")
	ErrInvalidTarget           = errors.New("invalid request target")
	ErrBadSnapshot             = errors.New("malformed snapshot")
)

// SmugglingConfig carries the framing limits applied before a request reaches
// the backend.
type SmugglingConfig struct {
	MaxHeaderBytes       int
	MaxHeaders           int
	MaxBodyBytes         int64
	AllowChunkExtensions bool
}

// SmugglingRequest is one request as seen by the front proxy.
type SmugglingRequest struct {
	Method  string
	Target  string
	Version string
	Headers [][2]string
	Body    []byte
}

// SmugglingAction is the normalized inspection outcome.
type SmugglingAction string

const (
	SmugglingAccept SmugglingAction = "accept"
	SmugglingReject SmugglingAction = "reject"
)

// SmugglingDecision reports the outcome and the normalized framing.
type SmugglingDecision struct {
	Action        SmugglingAction
	Reason        string
	ContentLength int64
	Chunked       bool
}

// SmugglingStats reports inspection counters.
type SmugglingStats struct {
	Inspected int
	Accepted  int
	Rejected  int
	Resets    int
}

// RequestSmugglingGate inspects request boundaries before forwarding.
type RequestSmugglingGate struct {
	cfg   SmugglingConfig
	stats SmugglingStats
	mu    sync.Mutex
}

// NewRequestSmugglingGate builds an empty gate with the supplied limits.
func NewRequestSmugglingGate(cfg SmugglingConfig) *RequestSmugglingGate {
	return &RequestSmugglingGate{cfg: cfg}
}

// Config returns the configured framing limits.
func (g *RequestSmugglingGate) Config() SmugglingConfig {
	return g.cfg
}

// Inspect validates one request and returns the normalized framing or a
// rejection reason. Accepted requests may be forwarded; rejected requests must
// close the connection.
func (g *RequestSmugglingGate) Inspect(req SmugglingRequest) (SmugglingDecision, error) {
	return SmugglingDecision{}, errNotImplemented
}

// ValidateHeaders checks header count, total size and control characters.
func (g *RequestSmugglingGate) ValidateHeaders(headers [][2]string) error {
	return errNotImplemented
}

// ParseContentLength parses all content-length values and requires them to
// agree on one non-negative integer.
func (g *RequestSmugglingGate) ParseContentLength(values []string) (int64, error) {
	return 0, errNotImplemented
}

// ParseTransferEncoding requires transfer-encoding to be exactly one chunked
// coding.
func (g *RequestSmugglingGate) ParseTransferEncoding(values []string) (bool, error) {
	return false, errNotImplemented
}

// NormalizeTarget checks the request target and returns its normalized form.
func (g *RequestSmugglingGate) NormalizeTarget(target string) (string, error) {
	return "", errNotImplemented
}

// Stats reports inspection counters.
func (g *RequestSmugglingGate) Stats() SmugglingStats {
	return SmugglingStats{}
}

// Reset clears the inspection counters.
func (g *RequestSmugglingGate) Reset() {
}

// Snapshot exports the inspection counters.
func (g *RequestSmugglingGate) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the inspection counters from a snapshot.
func (g *RequestSmugglingGate) Restore(data []byte) error {
	return errNotImplemented
}
