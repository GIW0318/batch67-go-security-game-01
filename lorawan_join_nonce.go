package task

import (
	"errors"
	"sync"
)

var errNotImplemented = errors.New("not implemented")

// Errors reported while admitting join requests and managing generations.
var (
	ErrInvalidConfig     = errors.New("invalid join config")
	ErrInvalidDevice     = errors.New("invalid device registration")
	ErrDeviceExists      = errors.New("device already registered")
	ErrDeviceUnknown     = errors.New("device not registered")
	ErrNetworkMismatch   = errors.New("network identifier mismatch")
	ErrMICMismatch       = errors.New("message integrity code mismatch")
	ErrNonceReplay       = errors.New("device nonce did not advance its high water mark")
	ErrNonceWindow       = errors.New("device nonce jumped beyond its window")
	ErrRateLimited       = errors.New("join request rate exceeded")
	ErrOverBudget        = errors.New("join or generation budget exceeded")
	ErrAcceptUnknown     = errors.New("join accept is unknown")
	ErrBindMismatch      = errors.New("join accept field mismatch")
	ErrNoSession         = errors.New("device has no confirmed session")
	ErrGenerationUnknown = errors.New("session generation is unknown")
	ErrGenerationActive  = errors.New("active generation cannot be retired")
	ErrGenerationRetired = errors.New("session generation is retired")
	ErrPendingFrames     = errors.New("generation still has pending downlink frames")
	ErrFrameExhausted    = errors.New("frame counter exhausted")
	ErrBadSnapshot       = errors.New("malformed join snapshot")
)

// JoinRequest is one device join attempt.
type JoinRequest struct {
	DevEUI   string
	DevNonce uint32
	NetID    string
	MIC      string
}

// JoinAccept is the network answer to an admitted join request.
type JoinAccept struct {
	NetID      string
	DevNonce   uint32
	JoinNonce  uint32
	MIC        string
	Generation int
}

// FrameCounters are the independent uplink and downlink counters of one
// generation.
type FrameCounters struct {
	Uplink   uint32
	Downlink uint32
}

// Session is the device-visible state of one generation.
type Session struct {
	DevEUI     string
	NetID      string
	Generation int
	Active     bool
	Key        string
}

// JoinConfig carries the network identifier and every hard limit.
type JoinConfig struct {
	NetID             string
	MaxDevices        int
	NonceWindow       uint32
	MaxPendingJoins   int
	MaxGenerations    int
	MaxFrameCount     uint32
	JoinWindow        int64
	MaxJoinsPerWindow int
}

// JoinStats reports device, join and generation totals.
type JoinStats struct {
	Devices       int
	JoinsAccepted int
	JoinsRejected int
	Rejoins       int
	Pending       int
	Generations   int
}

// LorawanJoinNonce owns device nonce high water marks, join accepts and frame
// counters per generation.
type LorawanJoinNonce struct {
	cfg JoinConfig
	mu  sync.Mutex
}

// NewLorawanJoinNonce builds an empty join service with the given limits.
func NewLorawanJoinNonce(cfg JoinConfig) *LorawanJoinNonce {
	return &LorawanJoinNonce{cfg: cfg}
}

// Config returns the limits the service was built with.
func (l *LorawanJoinNonce) Config() JoinConfig {
	return l.cfg
}

// SetNow moves the logical clock used for the join rate window.
func (l *LorawanJoinNonce) SetNow(now int64) {
}

// RegisterDevice registers one device identity and its root key.
func (l *LorawanJoinNonce) RegisterDevice(devEUI, rootKey string) error {
	return errNotImplemented
}

// DeviceMIC computes the integrity code a registered device puts into its join
// request.
func (l *LorawanJoinNonce) DeviceMIC(devEUI string, devNonce uint32) (string, error) {
	return "", errNotImplemented
}

// HandleJoin verifies a join request and returns a join accept.
func (l *LorawanJoinNonce) HandleJoin(req JoinRequest) (JoinAccept, error) {
	return JoinAccept{}, errNotImplemented
}

// Confirm verifies a join accept on the device side and activates its
// generation.
func (l *LorawanJoinNonce) Confirm(devEUI string, accept JoinAccept) (Session, error) {
	return Session{}, errNotImplemented
}

// Session returns the currently active session of a device.
func (l *LorawanJoinNonce) Session(devEUI string) (Session, error) {
	return Session{}, errNotImplemented
}

// SessionKey returns the derived session key of one generation.
func (l *LorawanJoinNonce) SessionKey(devEUI string, generation int) (string, error) {
	return "", errNotImplemented
}

// FrameCounter returns the counters of one generation.
func (l *LorawanJoinNonce) FrameCounter(devEUI string, generation int) (FrameCounters, error) {
	return FrameCounters{}, errNotImplemented
}

// AdvanceUplink increments the uplink counter of the active generation.
func (l *LorawanJoinNonce) AdvanceUplink(devEUI string, generation int) (uint32, error) {
	return 0, errNotImplemented
}

// AdvanceDownlink increments the downlink counter of a live generation.
func (l *LorawanJoinNonce) AdvanceDownlink(devEUI string, generation int) (uint32, error) {
	return 0, errNotImplemented
}

// PendingDownlink reports the outstanding downlink frames of a generation.
func (l *LorawanJoinNonce) PendingDownlink(devEUI string, generation int) int {
	return 0
}

// RetireGeneration retires a drained generation.
func (l *LorawanJoinNonce) RetireGeneration(devEUI string, generation int) error {
	return errNotImplemented
}

// Stats reports device, join and generation totals.
func (l *LorawanJoinNonce) Stats() JoinStats {
	return JoinStats{}
}

// Snapshot exports nonce high water marks, generations, keys, counters and
// counters.
func (l *LorawanJoinNonce) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore merges a snapshot into the current join state.
func (l *LorawanJoinNonce) Restore(data []byte) error {
	return errNotImplemented
}
