package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the ALPN negotiator.
var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrProtocolNotFound = errors.New("protocol not found")
	ErrProtocolExists   = errors.New("protocol already registered")
	ErrProtocolCap      = errors.New("protocol capacity exhausted")
	ErrBackendNotFound  = errors.New("backend not found")
	ErrBackendExists    = errors.New("backend already registered")
	ErrBackendCap       = errors.New("backend capacity exhausted")
	ErrBackendDisabled  = errors.New("backend is disabled")
	ErrNoCommonProtocol = errors.New("no protocol common to client and backend")
	ErrSealed           = errors.New("negotiator is sealed")
	ErrBadSnapshot      = errors.New("malformed snapshot")
)

// Protocol and backend states.
const (
	ProtocolActive   = "active"
	ProtocolDisabled = "disabled"

	BackendActive   = "active"
	BackendDisabled = "disabled"
)

// ALPNConfig bounds one negotiator.
type ALPNConfig struct {
	MaxBackends  int
	MaxProtocols int
}

// Protocol is one registered application protocol.
type Protocol struct {
	Name     string
	State    string
	Selected int
}

// Backend is one TLS backend and its server-preference protocol list.
type Backend struct {
	ID           string
	Protocols    []string
	State        string
	Negotiations int
}

// Result is the outcome of one ALPN negotiation.
type Result struct {
	Backend    string
	Protocol   string
	Offered    int
	Generation uint64
}

// ALPNStats counts the activity of one negotiator.
type ALPNStats struct {
	Protocols  int
	Backends   int
	Active     int
	Selected   int
	Rejections int
}

// ALPNNegotiator picks the first server-preferred protocol that the client
// also offered.
type ALPNNegotiator struct {
	cfg       ALPNConfig
	mu        sync.Mutex
	seq       uint64
	gen       uint64
	protocols map[string]*Protocol
	backends  map[string]*Backend
	stats     ALPNStats
	sealed    bool
}

// NewALPNNegotiator builds an empty negotiator with the given bounds.
func NewALPNNegotiator(cfg ALPNConfig) *ALPNNegotiator {
	return &ALPNNegotiator{
		cfg:       cfg,
		protocols: make(map[string]*Protocol),
		backends:  make(map[string]*Backend),
	}
}

// Configure replaces the bounds of the negotiator.
func (n *ALPNNegotiator) Configure(cfg ALPNConfig) error {
	return errNotImplemented
}

// Config returns the bounds the negotiator was built with.
func (n *ALPNNegotiator) Config() ALPNConfig {
	return n.cfg
}

// RegisterProtocol adds one active protocol.
func (n *ALPNNegotiator) RegisterProtocol(name string) (Protocol, error) {
	return Protocol{}, errNotImplemented
}

// DisableProtocol removes one protocol from negotiation.
func (n *ALPNNegotiator) DisableProtocol(name string) (Protocol, error) {
	return Protocol{}, errNotImplemented
}

// EnableProtocol returns one protocol to negotiation.
func (n *ALPNNegotiator) EnableProtocol(name string) (Protocol, error) {
	return Protocol{}, errNotImplemented
}

// RegisterBackend adds one active backend with its preference order.
func (n *ALPNNegotiator) RegisterBackend(id string, protocols []string) (Backend, error) {
	return Backend{}, errNotImplemented
}

// SetBackendProtocols replaces the preference order of one backend.
func (n *ALPNNegotiator) SetBackendProtocols(id string, protocols []string) (Backend, error) {
	return Backend{}, errNotImplemented
}

// DisableBackend removes one backend from negotiation.
func (n *ALPNNegotiator) DisableBackend(id string) (Backend, error) {
	return Backend{}, errNotImplemented
}

// EnableBackend returns one backend to negotiation.
func (n *ALPNNegotiator) EnableBackend(id string) (Backend, error) {
	return Backend{}, errNotImplemented
}

// Negotiate selects one protocol for a backend and a client offer.
func (n *ALPNNegotiator) Negotiate(backendID string, offered []string) (Result, error) {
	return Result{}, errNotImplemented
}

// Protocol returns one protocol.
func (n *ALPNNegotiator) Protocol(name string) (Protocol, bool) {
	return Protocol{}, false
}

// Protocols returns every protocol ordered by name.
func (n *ALPNNegotiator) Protocols() []Protocol {
	return nil
}

// Backend returns one backend.
func (n *ALPNNegotiator) Backend(id string) (Backend, bool) {
	return Backend{}, false
}

// Backends returns every backend ordered by identifier.
func (n *ALPNNegotiator) Backends() []Backend {
	return nil
}

// SelectCount reports how many times one protocol has been selected.
func (n *ALPNNegotiator) SelectCount(protocol string) int {
	return 0
}

// Stats reports the counters of the negotiator.
func (n *ALPNNegotiator) Stats() ALPNStats {
	return ALPNStats{}
}

// Snapshot exports the protocols, backends and counters.
func (n *ALPNNegotiator) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole negotiator state with a snapshot.
func (n *ALPNNegotiator) Restore(data []byte) error {
	return errNotImplemented
}

// Seal stops the negotiator from accepting new registrations.
func (n *ALPNNegotiator) Seal() error {
	return errNotImplemented
}

// Sealed reports whether the negotiator has been sealed.
func (n *ALPNNegotiator) Sealed() bool {
	return false
}

// Generation reports the snapshot generation.
func (n *ALPNNegotiator) Generation() uint64 {
	return 0
}

// Audit returns a stable copy of every backend.
func (n *ALPNNegotiator) Audit() []Backend {
	return nil
}

// alpnSnapshot is the serialized form written by Snapshot.
type alpnSnapshot struct {
	Config    ALPNConfig
	Seq       uint64
	Gen       uint64
	Protocols []Protocol
	Backends  []Backend
	Stats     ALPNStats
	Sealed    bool
}

// marshalALPNSnapshot encodes a snapshot.
func marshalALPNSnapshot(snap alpnSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validALPNConfig reports whether the bounds are usable.
func validALPNConfig(cfg ALPNConfig) bool {
	return cfg.MaxBackends > 0 && cfg.MaxProtocols > 0
}
