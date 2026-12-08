package task

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"math"
	"sort"
	"strings"
	"sync"
)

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

type generationState struct {
	id              int
	devNonce        uint32
	joinNonce       uint32
	netID           string
	key             string
	acceptMIC       string
	pending         bool
	active          bool
	retired         bool
	counters        FrameCounters
	pendingDownlink int
}

type deviceState struct {
	devEUI           string
	rootKey          string
	nonceSet         bool
	nonceAnchor      uint32
	nonceMax         uint32
	lastJoinNonce    uint32
	lastGeneration   int
	activeGeneration int
	generations      map[int]*generationState
}

// LorawanJoinNonce owns device nonce high water marks, join accepts and frame
// counters per generation.
type LorawanJoinNonce struct {
	cfg JoinConfig
	mu  sync.Mutex

	devices map[string]*deviceState
	now     int64

	rateSet         bool
	rateWindowStart int64
	rateCount       int

	joinsAccepted int
	joinsRejected int
	rejoins       int
	pending       int
	generations   int
}

// NewLorawanJoinNonce builds an empty join service with the given limits.
func NewLorawanJoinNonce(cfg JoinConfig) *LorawanJoinNonce {
	return &LorawanJoinNonce{
		cfg:     cfg,
		devices: make(map[string]*deviceState),
	}
}

// Config returns the limits the service was built with.
func (l *LorawanJoinNonce) Config() JoinConfig {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cfg
}

// SetNow moves the logical clock used for the join rate window.
func (l *LorawanJoinNonce) SetNow(now int64) {
	l.mu.Lock()
	l.now = now
	l.mu.Unlock()
}

// RegisterDevice registers one device identity and its root key.
func (l *LorawanJoinNonce) RegisterDevice(devEUI, rootKey string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !validJoinConfig(l.cfg) {
		return ErrInvalidConfig
	}
	if strings.TrimSpace(devEUI) == "" || strings.TrimSpace(rootKey) == "" {
		return ErrInvalidDevice
	}
	if _, ok := l.devices[devEUI]; ok {
		return ErrDeviceExists
	}
	if len(l.devices) >= l.cfg.MaxDevices {
		return ErrOverBudget
	}

	l.devices[devEUI] = &deviceState{
		devEUI:      devEUI,
		rootKey:     rootKey,
		generations: make(map[int]*generationState),
	}
	return nil
}

// DeviceMIC computes the integrity code a registered device puts into its join
// request.
func (l *LorawanJoinNonce) DeviceMIC(devEUI string, devNonce uint32) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if !validJoinConfig(l.cfg) {
		return "", ErrInvalidConfig
	}
	dev, ok := l.devices[devEUI]
	if !ok {
		return "", ErrDeviceUnknown
	}
	return requestMIC(dev.rootKey, dev.devEUI, devNonce, l.cfg.NetID), nil
}

// HandleJoin verifies a join request and returns a join accept.
func (l *LorawanJoinNonce) HandleJoin(req JoinRequest) (JoinAccept, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	reject := func(err error) (JoinAccept, error) {
		l.joinsRejected++
		return JoinAccept{}, err
	}

	if !validJoinConfig(l.cfg) {
		return reject(ErrInvalidConfig)
	}

	// This is the only device-table lookup on the join path. No range over
	// devices is used, so a join does not acquire an O(number-of-devices) cost.
	dev, ok := l.devices[req.DevEUI]
	if !ok {
		return reject(ErrDeviceUnknown)
	}
	if req.NetID != l.cfg.NetID {
		return reject(ErrNetworkMismatch)
	}

	wantMIC := requestMIC(dev.rootKey, dev.devEUI, req.DevNonce, l.cfg.NetID)
	if !hmac.Equal([]byte(wantMIC), []byte(req.MIC)) {
		return reject(ErrMICMismatch)
	}

	if err := l.checkNonce(dev, req.DevNonce); err != nil {
		return reject(err)
	}
	if err := l.reserveRateSlot(); err != nil {
		return reject(err)
	}
	if len(dev.generations) >= l.cfg.MaxGenerations {
		return reject(ErrOverBudget)
	}
	if l.pending >= l.cfg.MaxPendingJoins {
		return reject(ErrOverBudget)
	}
	if dev.lastGeneration == math.MaxInt || dev.lastJoinNonce == math.MaxUint32 {
		return reject(ErrOverBudget)
	}

	generationID := dev.lastGeneration + 1
	joinNonce := dev.lastJoinNonce + 1
	key := sessionKey(dev.rootKey, dev.devEUI, l.cfg.NetID, req.DevNonce, joinNonce, generationID)
	accept := JoinAccept{
		NetID:      l.cfg.NetID,
		DevNonce:   req.DevNonce,
		JoinNonce:  joinNonce,
		MIC:        acceptMIC(dev.rootKey, dev.devEUI, l.cfg.NetID, req.DevNonce, joinNonce, generationID),
		Generation: generationID,
	}

	dev.generations[generationID] = &generationState{
		id:        generationID,
		devNonce:  req.DevNonce,
		joinNonce: joinNonce,
		netID:     l.cfg.NetID,
		key:       key,
		acceptMIC: accept.MIC,
		pending:   true,
	}
	dev.lastGeneration = generationID
	dev.lastJoinNonce = joinNonce
	advanceAcceptedNonce(dev, req.DevNonce)
	if dev.lastGeneration > 1 {
		l.rejoins++
	}
	l.pending++
	l.generations++
	l.joinsAccepted++
	return accept, nil
}

// Confirm verifies a join accept on the device side and activates its
// generation.
func (l *LorawanJoinNonce) Confirm(devEUI string, accept JoinAccept) (Session, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	dev, ok := l.devices[devEUI]
	if !ok {
		return Session{}, ErrDeviceUnknown
	}
	gen, ok := dev.generations[accept.Generation]
	if !ok || !gen.pending {
		return Session{}, ErrAcceptUnknown
	}
	if accept.NetID != gen.netID || accept.DevNonce != gen.devNonce || accept.JoinNonce != gen.joinNonce {
		return Session{}, ErrBindMismatch
	}
	wantMIC := acceptMIC(dev.rootKey, dev.devEUI, gen.netID, gen.devNonce, gen.joinNonce, gen.id)
	if !hmac.Equal([]byte(wantMIC), []byte(accept.MIC)) || !hmac.Equal([]byte(wantMIC), []byte(gen.acceptMIC)) {
		return Session{}, ErrMICMismatch
	}
	if gen.id < dev.activeGeneration {
		return Session{}, ErrGenerationRetired
	}

	// A newer confirmation invalidates older, never-confirmed accepts. They
	// cannot be committed after the active generation has moved past them.
	for id, old := range dev.generations {
		if id < gen.id && old.pending {
			delete(dev.generations, id)
			l.pending--
			l.generations--
		}
	}

	if previousID := dev.activeGeneration; previousID != 0 && previousID != gen.id {
		if previous, ok := dev.generations[previousID]; ok {
			previous.active = false
			previous.retired = true
		}
	}

	gen.pending = false
	gen.active = true
	gen.retired = false
	gen.pendingDownlink = 1
	dev.activeGeneration = gen.id
	dev.nonceAnchor = maxUint32(dev.nonceAnchor, dev.nonceMax)
	l.pending--

	return Session{
		DevEUI:     dev.devEUI,
		NetID:      gen.netID,
		Generation: gen.id,
		Active:     true,
		Key:        gen.key,
	}, nil
}

// Session returns the currently active session of a device.
func (l *LorawanJoinNonce) Session(devEUI string) (Session, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	dev, ok := l.devices[devEUI]
	if !ok {
		return Session{}, ErrDeviceUnknown
	}
	if dev.activeGeneration == 0 {
		return Session{}, ErrNoSession
	}
	gen, ok := dev.generations[dev.activeGeneration]
	if !ok || !gen.active || gen.retired {
		return Session{}, ErrNoSession
	}
	return Session{
		DevEUI:     dev.devEUI,
		NetID:      gen.netID,
		Generation: gen.id,
		Active:     true,
		Key:        gen.key,
	}, nil
}

// SessionKey returns the derived session key of one generation.
func (l *LorawanJoinNonce) SessionKey(devEUI string, generation int) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	dev, ok := l.devices[devEUI]
	if !ok {
		return "", ErrDeviceUnknown
	}
	gen, ok := dev.generations[generation]
	if !ok {
		return "", ErrGenerationUnknown
	}
	return gen.key, nil
}

// FrameCounter returns the counters of one generation.
func (l *LorawanJoinNonce) FrameCounter(devEUI string, generation int) (FrameCounters, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	dev, ok := l.devices[devEUI]
	if !ok {
		return FrameCounters{}, ErrDeviceUnknown
	}
	gen, ok := dev.generations[generation]
	if !ok {
		return FrameCounters{}, ErrGenerationUnknown
	}
	return gen.counters, nil
}

// AdvanceUplink increments the uplink counter of the active generation.
func (l *LorawanJoinNonce) AdvanceUplink(devEUI string, generation int) (uint32, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	dev, ok := l.devices[devEUI]
	if !ok {
		return 0, ErrDeviceUnknown
	}
	gen, ok := dev.generations[generation]
	if !ok {
		return 0, ErrGenerationUnknown
	}
	if !gen.active || gen.retired || gen.pending || generation != dev.activeGeneration {
		return 0, ErrGenerationRetired
	}
	if gen.counters.Uplink >= l.cfg.MaxFrameCount {
		return 0, ErrFrameExhausted
	}
	gen.counters.Uplink++
	return gen.counters.Uplink, nil
}

// AdvanceDownlink increments the downlink counter of a live generation.
func (l *LorawanJoinNonce) AdvanceDownlink(devEUI string, generation int) (uint32, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	dev, ok := l.devices[devEUI]
	if !ok {
		return 0, ErrDeviceUnknown
	}
	gen, ok := dev.generations[generation]
	if !ok {
		return 0, ErrGenerationUnknown
	}
	if gen.pending {
		return 0, ErrGenerationRetired
	}
	if gen.retired {
		if gen.pendingDownlink == 0 {
			return 0, ErrGenerationRetired
		}
	} else if !gen.active || generation != dev.activeGeneration {
		return 0, ErrGenerationRetired
	}
	if gen.counters.Downlink >= l.cfg.MaxFrameCount {
		return 0, ErrFrameExhausted
	}

	gen.counters.Downlink++
	if gen.pendingDownlink > 0 {
		gen.pendingDownlink--
	}
	return gen.counters.Downlink, nil
}

// PendingDownlink reports the outstanding downlink frames of a generation.
func (l *LorawanJoinNonce) PendingDownlink(devEUI string, generation int) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	dev, ok := l.devices[devEUI]
	if !ok {
		return 0
	}
	gen, ok := dev.generations[generation]
	if !ok {
		return 0
	}
	return gen.pendingDownlink
}

// RetireGeneration retires a drained generation.
func (l *LorawanJoinNonce) RetireGeneration(devEUI string, generation int) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	dev, ok := l.devices[devEUI]
	if !ok {
		return ErrDeviceUnknown
	}
	gen, ok := dev.generations[generation]
	if !ok {
		return ErrGenerationUnknown
	}
	if gen.active || generation == dev.activeGeneration {
		return ErrGenerationActive
	}
	if gen.pending || gen.pendingDownlink > 0 {
		return ErrPendingFrames
	}

	delete(dev.generations, generation)
	l.generations--
	return nil
}

// Stats reports device, join and generation totals.
func (l *LorawanJoinNonce) Stats() JoinStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return JoinStats{
		Devices:       len(l.devices),
		JoinsAccepted: l.joinsAccepted,
		JoinsRejected: l.joinsRejected,
		Rejoins:       l.rejoins,
		Pending:       l.pending,
		Generations:   l.generations,
	}
}

type joinSnapshot struct {
	Version         int              `json:"version"`
	Config          JoinConfig       `json:"config"`
	Now             int64            `json:"now"`
	RateSet         bool             `json:"rate_set"`
	RateWindowStart int64            `json:"rate_window_start"`
	RateCount       int              `json:"rate_count"`
	JoinsAccepted   int              `json:"joins_accepted"`
	JoinsRejected   int              `json:"joins_rejected"`
	Rejoins         int              `json:"rejoins"`
	Devices         []deviceSnapshot `json:"devices"`
}

type deviceSnapshot struct {
	DevEUI           string               `json:"dev_eui"`
	RootKey          string               `json:"root_key"`
	NonceSet         bool                 `json:"nonce_set"`
	NonceAnchor      uint32               `json:"nonce_anchor"`
	NonceMax         uint32               `json:"nonce_max"`
	LastJoinNonce    uint32               `json:"last_join_nonce"`
	LastGeneration   int                  `json:"last_generation"`
	ActiveGeneration int                  `json:"active_generation"`
	Generations      []generationSnapshot `json:"generations"`
}

type generationSnapshot struct {
	ID              int           `json:"id"`
	DevNonce        uint32        `json:"dev_nonce"`
	JoinNonce       uint32        `json:"join_nonce"`
	NetID           string        `json:"net_id"`
	Key             string        `json:"key"`
	AcceptMIC       string        `json:"accept_mic"`
	Pending         bool          `json:"pending"`
	Active          bool          `json:"active"`
	Retired         bool          `json:"retired"`
	Counters        FrameCounters `json:"counters"`
	PendingDownlink int           `json:"pending_downlink"`
}

// Snapshot exports nonce high water marks, generations, keys, counters and
// remaining admission state.
func (l *LorawanJoinNonce) Snapshot() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	snap := joinSnapshot{
		Version:         1,
		Config:          l.cfg,
		Now:             l.now,
		RateSet:         l.rateSet,
		RateWindowStart: l.rateWindowStart,
		RateCount:       l.rateCount,
		JoinsAccepted:   l.joinsAccepted,
		JoinsRejected:   l.joinsRejected,
		Rejoins:         l.rejoins,
		Devices:         make([]deviceSnapshot, 0, len(l.devices)),
	}

	names := make([]string, 0, len(l.devices))
	for name := range l.devices {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		dev := l.devices[name]
		ds := deviceSnapshot{
			DevEUI:           dev.devEUI,
			RootKey:          dev.rootKey,
			NonceSet:         dev.nonceSet,
			NonceAnchor:      dev.nonceAnchor,
			NonceMax:         dev.nonceMax,
			LastJoinNonce:    dev.lastJoinNonce,
			LastGeneration:   dev.lastGeneration,
			ActiveGeneration: dev.activeGeneration,
			Generations:      make([]generationSnapshot, 0, len(dev.generations)),
		}
		ids := make([]int, 0, len(dev.generations))
		for id := range dev.generations {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		for _, id := range ids {
			gen := dev.generations[id]
			ds.Generations = append(ds.Generations, generationSnapshot{
				ID:              gen.id,
				DevNonce:        gen.devNonce,
				JoinNonce:       gen.joinNonce,
				NetID:           gen.netID,
				Key:             gen.key,
				AcceptMIC:       gen.acceptMIC,
				Pending:         gen.pending,
				Active:          gen.active,
				Retired:         gen.retired,
				Counters:        gen.counters,
				PendingDownlink: gen.pendingDownlink,
			})
		}
		snap.Devices = append(snap.Devices, ds)
	}

	data, err := json.Marshal(snap)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	return data, nil
}

// Restore merges a snapshot into the current join state. Existing newer state
// is never rolled back: nonce marks, active generations, counters and retired
// flags only move forward.
func (l *LorawanJoinNonce) Restore(data []byte) error {
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var snap joinSnapshot
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&snap); err != nil {
		return ErrBadSnapshot
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	if err := validateSnapshot(&snap); err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	candidate := l.cloneLocked()
	if !validJoinConfig(candidate.cfg) {
		candidate.cfg = snap.Config
	}
	if err := candidate.mergeSnapshot(&snap); err != nil {
		return err
	}
	candidate.recountLocked()
	if err := candidate.validateStateLocked(); err != nil {
		return err
	}

	l.cfg = candidate.cfg
	l.devices = candidate.devices
	l.now = candidate.now
	l.rateSet = candidate.rateSet
	l.rateWindowStart = candidate.rateWindowStart
	l.rateCount = candidate.rateCount
	l.joinsAccepted = candidate.joinsAccepted
	l.joinsRejected = candidate.joinsRejected
	l.rejoins = candidate.rejoins
	l.pending = candidate.pending
	l.generations = candidate.generations
	return nil
}

func (l *LorawanJoinNonce) checkNonce(dev *deviceState, nonce uint32) error {
	if !dev.nonceSet {
		return nil
	}
	if nonce <= dev.nonceMax {
		return ErrNonceReplay
	}
	limit := uint64(dev.nonceAnchor) + uint64(l.cfg.NonceWindow)
	if uint64(nonce) > limit {
		return ErrNonceWindow
	}
	return nil
}

func advanceAcceptedNonce(dev *deviceState, nonce uint32) {
	if !dev.nonceSet {
		dev.nonceSet = true
		dev.nonceAnchor = nonce
		dev.nonceMax = nonce
		return
	}
	if nonce > dev.nonceMax {
		dev.nonceMax = nonce
	}
}

func (l *LorawanJoinNonce) reserveRateSlot() error {
	if !l.rateSet {
		l.rateSet = true
		l.rateWindowStart = l.now
		l.rateCount = 0
	} else if l.now >= l.rateWindowStart && uint64(l.now)-uint64(l.rateWindowStart) >= uint64(l.cfg.JoinWindow) {
		l.rateWindowStart = l.now
		l.rateCount = 0
	}
	if l.rateCount >= l.cfg.MaxJoinsPerWindow {
		return ErrRateLimited
	}
	l.rateCount++
	return nil
}

func validJoinConfig(cfg JoinConfig) bool {
	return strings.TrimSpace(cfg.NetID) != "" &&
		cfg.MaxDevices > 0 &&
		cfg.NonceWindow > 0 &&
		cfg.MaxPendingJoins > 0 &&
		cfg.MaxGenerations > 0 &&
		cfg.MaxFrameCount > 0 &&
		cfg.JoinWindow > 0 &&
		cfg.MaxJoinsPerWindow > 0
}

func requestMIC(rootKey, devEUI string, devNonce uint32, netID string) string {
	mac := hmac.New(sha256.New, []byte(rootKey))
	writeTag(mac, "lorawan-join-request")
	writeString(mac, devEUI)
	writeUint32(mac, devNonce)
	writeString(mac, netID)
	return hex.EncodeToString(mac.Sum(nil))
}

func acceptMIC(rootKey, devEUI, netID string, devNonce, joinNonce uint32, generation int) string {
	mac := hmac.New(sha256.New, []byte(rootKey))
	writeTag(mac, "lorawan-join-accept")
	writeString(mac, devEUI)
	writeString(mac, netID)
	writeUint32(mac, devNonce)
	writeUint32(mac, joinNonce)
	writeUint64(mac, uint64(generation))
	return hex.EncodeToString(mac.Sum(nil))
}

func sessionKey(rootKey, devEUI, netID string, devNonce, joinNonce uint32, generation int) string {
	mac := hmac.New(sha256.New, []byte(rootKey))
	writeTag(mac, "lorawan-session-key")
	writeString(mac, devEUI)
	writeString(mac, netID)
	writeUint32(mac, devNonce)
	writeUint32(mac, joinNonce)
	writeUint64(mac, uint64(generation))
	return hex.EncodeToString(mac.Sum(nil))
}

func writeTag(h hash.Hash, tag string) {
	writeString(h, tag)
}

func writeString(h hash.Hash, value string) {
	writeUint64(h, uint64(len(value)))
	_, _ = io.WriteString(h, value)
}

func writeUint32(h hash.Hash, value uint32) {
	var buf [4]byte
	binary.BigEndian.PutUint32(buf[:], value)
	_, _ = h.Write(buf[:])
}

func writeUint64(h hash.Hash, value uint64) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], value)
	_, _ = h.Write(buf[:])
}

func maxUint32(a, b uint32) uint32 {
	if a > b {
		return a
	}
	return b
}

func (l *LorawanJoinNonce) cloneLocked() *LorawanJoinNonce {
	clone := &LorawanJoinNonce{
		cfg:             l.cfg,
		now:             l.now,
		rateSet:         l.rateSet,
		rateWindowStart: l.rateWindowStart,
		rateCount:       l.rateCount,
		joinsAccepted:   l.joinsAccepted,
		joinsRejected:   l.joinsRejected,
		rejoins:         l.rejoins,
		pending:         l.pending,
		generations:     l.generations,
		devices:         make(map[string]*deviceState, len(l.devices)),
	}
	for name, dev := range l.devices {
		copied := &deviceState{
			devEUI:           dev.devEUI,
			rootKey:          dev.rootKey,
			nonceSet:         dev.nonceSet,
			nonceAnchor:      dev.nonceAnchor,
			nonceMax:         dev.nonceMax,
			lastJoinNonce:    dev.lastJoinNonce,
			lastGeneration:   dev.lastGeneration,
			activeGeneration: dev.activeGeneration,
			generations:      make(map[int]*generationState, len(dev.generations)),
		}
		for id, gen := range dev.generations {
			genCopy := *gen
			copied.generations[id] = &genCopy
		}
		clone.devices[name] = copied
	}
	return clone
}

func (l *LorawanJoinNonce) mergeSnapshot(snap *joinSnapshot) error {
	if snap.Now > l.now {
		l.now = snap.Now
	}
	if !l.rateSet {
		l.rateSet = snap.RateSet
		l.rateWindowStart = snap.RateWindowStart
		l.rateCount = snap.RateCount
	} else if snap.RateSet {
		if snap.RateWindowStart > l.rateWindowStart {
			l.rateWindowStart = snap.RateWindowStart
			l.rateCount = snap.RateCount
		} else if snap.RateWindowStart == l.rateWindowStart && snap.RateCount > l.rateCount {
			l.rateCount = snap.RateCount
		}
	}
	l.joinsAccepted = maxInt(l.joinsAccepted, snap.JoinsAccepted)
	l.joinsRejected = maxInt(l.joinsRejected, snap.JoinsRejected)
	l.rejoins = maxInt(l.rejoins, snap.Rejoins)

	for _, sd := range snap.Devices {
		dev, exists := l.devices[sd.DevEUI]
		if !exists {
			if len(l.devices) >= l.cfg.MaxDevices {
				return ErrOverBudget
			}
			dev = &deviceState{
				devEUI:         sd.DevEUI,
				rootKey:        sd.RootKey,
				nonceSet:       sd.NonceSet,
				nonceAnchor:    sd.NonceAnchor,
				nonceMax:       sd.NonceMax,
				lastJoinNonce:  sd.LastJoinNonce,
				lastGeneration: sd.LastGeneration,
				generations:    make(map[int]*generationState, len(sd.Generations)),
			}
			for _, sg := range sd.Generations {
				gen := generationFromSnapshot(sg)
				if gen.active {
					gen.active = false
					gen.retired = true
				}
				dev.generations[gen.id] = gen
			}
			l.devices[sd.DevEUI] = dev
			continue
		}
		if dev.rootKey != sd.RootKey {
			return ErrBadSnapshot
		}

		if !dev.nonceSet && sd.NonceSet {
			dev.nonceSet = true
			dev.nonceAnchor = sd.NonceAnchor
			dev.nonceMax = sd.NonceMax
		} else if sd.NonceSet {
			dev.nonceAnchor = maxUint32(dev.nonceAnchor, sd.NonceAnchor)
			dev.nonceMax = maxUint32(dev.nonceMax, sd.NonceMax)
		}
		dev.lastJoinNonce = maxUint32(dev.lastJoinNonce, sd.LastJoinNonce)
		if sd.LastGeneration > dev.lastGeneration {
			dev.lastGeneration = sd.LastGeneration
		}

		for _, sg := range sd.Generations {
			gen, current := dev.generations[sg.ID]
			if !current {
				if sg.Pending && dev.activeGeneration >= sg.ID {
					// The accept belongs to an already superseded generation;
					// restoring it would resurrect an unusable pending join.
					continue
				}
				copied := *generationFromSnapshot(sg)
				if copied.active {
					copied.active = false
					copied.retired = true
				}
				dev.generations[copied.id] = &copied
				continue
			}
			// Existing state is authoritative. A snapshot may only fill
			// forward-moving values; it must not revive or un-retire anything.
			if gen.key == "" {
				gen.key = sg.Key
			} else if sg.Key != "" && gen.key != sg.Key {
				// The key is derived deterministically from immutable fields.
				return ErrBadSnapshot
			}
			if gen.joinNonce < sg.JoinNonce {
				gen.joinNonce = sg.JoinNonce
			}
			if gen.devNonce < sg.DevNonce {
				gen.devNonce = sg.DevNonce
			}
			if sg.Counters.Uplink > gen.counters.Uplink {
				gen.counters.Uplink = sg.Counters.Uplink
			}
			advancedDownlinks := uint32(0)
			if sg.Counters.Downlink > gen.counters.Downlink {
				gen.counters.Downlink = sg.Counters.Downlink
			} else {
				advancedDownlinks = gen.counters.Downlink - sg.Counters.Downlink
			}
			snapshotPending := sg.PendingDownlink
			if advancedDownlinks >= uint32(snapshotPending) {
				snapshotPending = 0
			} else {
				snapshotPending -= int(advancedDownlinks)
			}
			if snapshotPending > gen.pendingDownlink {
				gen.pendingDownlink = snapshotPending
			}
		}
	}
	return nil
}

func generationFromSnapshot(sg generationSnapshot) *generationState {
	return &generationState{
		id:              sg.ID,
		devNonce:        sg.DevNonce,
		joinNonce:       sg.JoinNonce,
		netID:           sg.NetID,
		key:             sg.Key,
		acceptMIC:       sg.AcceptMIC,
		pending:         sg.Pending,
		active:          sg.Active,
		retired:         sg.Retired,
		counters:        sg.Counters,
		pendingDownlink: sg.PendingDownlink,
	}
}

func (l *LorawanJoinNonce) recountLocked() {
	l.pending = 0
	l.generations = 0
	for _, dev := range l.devices {
		for _, gen := range dev.generations {
			l.generations++
			if gen.pending {
				l.pending++
			}
		}
	}
}

func validateSnapshot(snap *joinSnapshot) error {
	if snap.Version != 1 || !validJoinConfig(snap.Config) {
		return ErrBadSnapshot
	}
	if snap.RateCount < 0 || (snap.RateSet && snap.RateCount > snap.Config.MaxJoinsPerWindow) {
		return ErrBadSnapshot
	}
	if snap.JoinsAccepted < 0 || snap.JoinsRejected < 0 || snap.Rejoins < 0 {
		return ErrBadSnapshot
	}
	if len(snap.Devices) > snap.Config.MaxDevices {
		return ErrBadSnapshot
	}

	seenDevices := make(map[string]struct{}, len(snap.Devices))
	for _, sd := range snap.Devices {
		if strings.TrimSpace(sd.DevEUI) == "" || strings.TrimSpace(sd.RootKey) == "" {
			return ErrBadSnapshot
		}
		if _, exists := seenDevices[sd.DevEUI]; exists {
			return ErrBadSnapshot
		}
		seenDevices[sd.DevEUI] = struct{}{}
		if sd.NonceSet && sd.NonceMax < sd.NonceAnchor {
			return ErrBadSnapshot
		}
		if len(sd.Generations) > 0 && !sd.NonceSet {
			return ErrBadSnapshot
		}
		if sd.LastGeneration < 0 || sd.ActiveGeneration < 0 {
			return ErrBadSnapshot
		}
		if len(sd.Generations) > snap.Config.MaxGenerations {
			return ErrBadSnapshot
		}

		seenIDs := make(map[int]struct{}, len(sd.Generations))
		seenJoinNonces := make(map[uint32]struct{}, len(sd.Generations))
		activeCount := 0
		pendingCount := 0
		for _, sg := range sd.Generations {
			if sg.ID <= 0 || sg.ID > sd.LastGeneration || sg.JoinNonce == 0 || sg.JoinNonce > sd.LastJoinNonce {
				return ErrBadSnapshot
			}
			if _, exists := seenIDs[sg.ID]; exists {
				return ErrBadSnapshot
			}
			seenIDs[sg.ID] = struct{}{}
			if _, exists := seenJoinNonces[sg.JoinNonce]; exists {
				return ErrBadSnapshot
			}
			seenJoinNonces[sg.JoinNonce] = struct{}{}
			if sg.NetID != snap.Config.NetID || sg.Key == "" || sg.AcceptMIC == "" {
				return ErrBadSnapshot
			}
			if sg.Pending && (sg.Active || sg.Retired) {
				return ErrBadSnapshot
			}
			if !sg.Pending && !sg.Active && !sg.Retired {
				return ErrBadSnapshot
			}
			if sg.Active && sg.Retired {
				return ErrBadSnapshot
			}
			if sg.Counters.Uplink > snap.Config.MaxFrameCount || sg.Counters.Downlink > snap.Config.MaxFrameCount {
				return ErrBadSnapshot
			}
			if sg.PendingDownlink < 0 {
				return ErrBadSnapshot
			}
			if sg.Active {
				activeCount++
			}
			if sg.Pending {
				pendingCount++
			}
			if sd.NonceSet && sg.DevNonce > sd.NonceMax {
				return ErrBadSnapshot
			}
		}
		if pendingCount > snap.Config.MaxPendingJoins {
			return ErrBadSnapshot
		}
		if activeCount > 1 {
			return ErrBadSnapshot
		}
		if sd.ActiveGeneration != 0 {
			found := false
			for _, sg := range sd.Generations {
				if sg.ID == sd.ActiveGeneration && sg.Active && !sg.Pending && !sg.Retired {
					found = true
					break
				}
			}
			if !found {
				return ErrBadSnapshot
			}
		} else if activeCount != 0 {
			return ErrBadSnapshot
		}
	}
	return nil
}

func (l *LorawanJoinNonce) validateStateLocked() error {
	if !validJoinConfig(l.cfg) || len(l.devices) > l.cfg.MaxDevices {
		return ErrBadSnapshot
	}
	if l.pending > l.cfg.MaxPendingJoins {
		return ErrOverBudget
	}
	for name, dev := range l.devices {
		if name != dev.devEUI || strings.TrimSpace(dev.rootKey) == "" || len(dev.generations) > l.cfg.MaxGenerations {
			return ErrBadSnapshot
		}
		if dev.nonceSet && dev.nonceMax < dev.nonceAnchor {
			return ErrBadSnapshot
		}
		if len(dev.generations) > 0 && !dev.nonceSet {
			return ErrBadSnapshot
		}
		activeCount := 0
		seenJoinNonces := make(map[uint32]struct{}, len(dev.generations))
		for id, gen := range dev.generations {
			if id != gen.id || gen.id <= 0 || gen.id > dev.lastGeneration || gen.joinNonce == 0 || gen.joinNonce > dev.lastJoinNonce {
				return ErrBadSnapshot
			}
			if _, exists := seenJoinNonces[gen.joinNonce]; exists {
				return ErrBadSnapshot
			}
			seenJoinNonces[gen.joinNonce] = struct{}{}
			if gen.netID != l.cfg.NetID || gen.key == "" || gen.acceptMIC == "" {
				return ErrBadSnapshot
			}
			if gen.counters.Uplink > l.cfg.MaxFrameCount || gen.counters.Downlink > l.cfg.MaxFrameCount {
				return ErrBadSnapshot
			}
			if gen.pending && (gen.active || gen.retired) {
				return ErrBadSnapshot
			}
			if !gen.pending && !gen.active && !gen.retired {
				return ErrBadSnapshot
			}
			if gen.active && gen.retired {
				return ErrBadSnapshot
			}
			if gen.pendingDownlink < 0 {
				return ErrBadSnapshot
			}
			if gen.active {
				activeCount++
			}
			wantKey := sessionKey(dev.rootKey, dev.devEUI, gen.netID, gen.devNonce, gen.joinNonce, gen.id)
			wantMIC := acceptMIC(dev.rootKey, dev.devEUI, gen.netID, gen.devNonce, gen.joinNonce, gen.id)
			if gen.key != wantKey || gen.acceptMIC != wantMIC {
				return ErrBadSnapshot
			}
		}
		if activeCount > 1 {
			return ErrBadSnapshot
		}
		if dev.activeGeneration != 0 {
			gen, ok := dev.generations[dev.activeGeneration]
			if !ok || !gen.active || gen.pending || gen.retired {
				return ErrBadSnapshot
			}
		} else if activeCount != 0 {
			return ErrBadSnapshot
		}
	}
	return nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
