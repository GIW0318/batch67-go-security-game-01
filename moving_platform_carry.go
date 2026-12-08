package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"sync"
)

// Errors reported while moving platforms, carrying riders and transferring
// snapshots between worlds.
var (
	ErrInvalidRequest    = errors.New("invalid carry request")
	ErrFrameRegression   = errors.New("frame regression")
	ErrPlatformExists    = errors.New("platform already registered")
	ErrPlatformNotFound  = errors.New("platform not found")
	ErrPassengerExists   = errors.New("passenger already registered")
	ErrPassengerNotFound = errors.New("passenger not found")
	ErrPassengerLimit    = errors.New("platform passenger limit reached")
	ErrCarriedElsewhere  = errors.New("passenger already carried by another platform")
	ErrShiftTooLarge     = errors.New("single frame shift exceeds limit")
	ErrBatchAborted      = errors.New("carry batch aborted")
	ErrDuplicateShift    = errors.New("platform already shifted this frame")
	ErrBadSnapshot       = errors.New("bad carry snapshot")
)

// CarryConfig carries the passenger, shift and ejection bounds of one world.
type CarryConfig struct {
	MaxPassengersPerPlatform int
	MaxFrameShift            int
	EjectFallSpeed           int
}

// PlatformState is one registered platform as seen by callers.
type PlatformState struct {
	ID         string
	Priority   int
	X          int
	Y          int
	Width      int
	Height     int
	LastDX     int
	LastDY     int
	Passengers int
}

// PassengerState is one registered passenger as seen by callers.
type PassengerState struct {
	ID         string
	WorldX     int
	WorldY     int
	LocalX     int
	LocalY     int
	PlatformID string
	Carried    bool
	VX         int
	VY         int
	Pinned     bool
	EnterSeq   int
}

// CarryStats reports cumulative counters.
type CarryStats struct {
	Boards         int
	Disembarks     int
	Migrations     int
	Ejected        int
	AbortedBatches int
	FrameShifts    int
}

type platformRecord struct {
	id       string
	priority int
	x        int
	y        int
	width    int
	height   int
	lastDX   int
	lastDY   int
	shifted  int // frame of the last accepted shift, or -1 when never shifted
}

type passengerRecord struct {
	id       string
	worldX   int
	worldY   int
	localX   int
	localY   int
	platform string
	carried  bool
	vx       int
	vy       int
	pinned   bool
	enterSeq int
}

// MovingPlatformCarry owns the platform displacement table, the passenger
// carry table and the enter sequence used to arbitrate overlapping platforms.
type MovingPlatformCarry struct {
	mu         sync.RWMutex
	cfg        CarryConfig
	frame      int
	platforms  map[string]*platformRecord
	passengers map[string]*passengerRecord
	seq        int
	stats      CarryStats
}

// NewMovingPlatformCarry builds an empty world at frame zero.
func NewMovingPlatformCarry(cfg CarryConfig) *MovingPlatformCarry {
	return &MovingPlatformCarry{
		cfg:        cfg,
		platforms:  make(map[string]*platformRecord),
		passengers: make(map[string]*passengerRecord),
	}
}

// Config returns the bounds the world was built with.
func (c *MovingPlatformCarry) Config() CarryConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.cfg
}

// Frame returns the current logical frame.
func (c *MovingPlatformCarry) Frame() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.frame
}

// AdvanceTo moves the logical frame forward.
func (c *MovingPlatformCarry) AdvanceTo(frame int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if frame < c.frame {
		return ErrFrameRegression
	}
	if frame > c.frame {
		c.frame = frame
	}
	return nil
}

// AddPlatform registers one platform with its rectangle and priority.
func (c *MovingPlatformCarry) AddPlatform(id string, priority, x, y, width, height int) error {
	if id == "" || width <= 0 || height <= 0 {
		return ErrInvalidRequest
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.platforms[id]; ok {
		return ErrPlatformExists
	}
	c.platforms[id] = &platformRecord{
		id:       id,
		priority: priority,
		x:        x,
		y:        y,
		width:    width,
		height:   height,
		shifted:  -1,
	}
	return nil
}

// RemovePlatform destroys a platform and ejects every rider once.
func (c *MovingPlatformCarry) RemovePlatform(id string) ([]PassengerState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	platform, ok := c.platforms[id]
	if !ok {
		return nil, ErrPlatformNotFound
	}
	riders := c.carriedStates(id)
	vx, _ := c.platformVelocity(platform)
	for _, passenger := range riders {
		record := c.passengers[passenger.ID]
		record.platform = ""
		record.carried = false
		record.localX = 0
		record.localY = 0
		record.vx = vx
		record.vy = c.cfg.EjectFallSpeed
	}
	delete(c.platforms, id)
	c.stats.Ejected += len(riders)
	return c.currentPassengerStates(riders), nil
}

// MovePlatform applies one frame shift to the platform and all riders as a
// single committed batch.
func (c *MovingPlatformCarry) MovePlatform(id string, dx, dy int) ([]PassengerState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	platform, ok := c.platforms[id]
	if !ok {
		return nil, ErrPlatformNotFound
	}
	if platform.shifted == c.frame {
		return nil, ErrDuplicateShift
	}
	if shiftExceeds(dx, c.cfg.MaxFrameShift) || shiftExceeds(dy, c.cfg.MaxFrameShift) {
		c.stats.AbortedBatches++
		return nil, ErrShiftTooLarge
	}

	newX, ok := addInt(platform.x, dx)
	if !ok {
		c.stats.AbortedBatches++
		return nil, ErrBatchAborted
	}
	newY, ok := addInt(platform.y, dy)
	if !ok {
		c.stats.AbortedBatches++
		return nil, ErrBatchAborted
	}

	riders := c.carriedStates(id)
	for _, passenger := range riders {
		if passenger.Pinned {
			c.stats.AbortedBatches++
			return nil, ErrBatchAborted
		}
		if _, ok := addInt(passenger.WorldX, dx); !ok {
			c.stats.AbortedBatches++
			return nil, ErrBatchAborted
		}
		if _, ok := addInt(passenger.WorldY, dy); !ok {
			c.stats.AbortedBatches++
			return nil, ErrBatchAborted
		}
	}

	platform.x = newX
	platform.y = newY
	platform.lastDX = dx
	platform.lastDY = dy
	platform.shifted = c.frame
	for _, passenger := range riders {
		record := c.passengers[passenger.ID]
		record.worldX += dx
		record.worldY += dy
	}
	c.stats.FrameShifts++
	return c.currentPassengerStates(riders), nil
}

// AddPassenger registers one passenger at a world position.
func (c *MovingPlatformCarry) AddPassenger(id string, x, y int) error {
	if id == "" {
		return ErrInvalidRequest
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.passengers[id]; ok {
		return ErrPassengerExists
	}
	c.passengers[id] = &passengerRecord{id: id, worldX: x, worldY: y}
	return nil
}

// Board puts a passenger on a platform at a local offset.
func (c *MovingPlatformCarry) Board(platformID, passengerID string, localX, localY int) (PassengerState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	platform, ok := c.platforms[platformID]
	if !ok {
		return PassengerState{}, ErrPlatformNotFound
	}
	passenger, ok := c.passengers[passengerID]
	if !ok {
		return PassengerState{}, ErrPassengerNotFound
	}
	if !insidePlatform(platform, localX, localY) {
		return PassengerState{}, ErrInvalidRequest
	}
	worldX, ok := addInt(platform.x, localX)
	if !ok {
		return PassengerState{}, ErrInvalidRequest
	}
	worldY, ok := addInt(platform.y, localY)
	if !ok {
		return PassengerState{}, ErrInvalidRequest
	}

	if passenger.carried && passenger.platform != "" && passenger.platform != platformID {
		old, ok := c.platforms[passenger.platform]
		if ok && platform.priority <= old.priority {
			return PassengerState{}, ErrCarriedElsewhere
		}
	}

	if !(passenger.carried && passenger.platform == platformID) && c.atCapacity(platformID) {
		return PassengerState{}, ErrPassengerLimit
	}

	wasCarried := passenger.carried
	migrated := wasCarried && passenger.platform != platformID
	passenger.localX = localX
	passenger.localY = localY
	passenger.worldX = worldX
	passenger.worldY = worldY
	passenger.platform = platformID
	passenger.carried = true
	passenger.vx = 0
	passenger.vy = 0
	if !wasCarried || migrated {
		passenger.enterSeq = c.nextSeq()
	}

	if migrated {
		c.stats.Migrations++
	} else if !wasCarried {
		c.stats.Boards++
	}
	return passengerState(passenger), nil
}

// Leave removes a passenger from its platform and keeps the platform frame
// velocity as the initial velocity.
func (c *MovingPlatformCarry) Leave(passengerID string) (PassengerState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	passenger, platform, err := c.carriedPassenger(passengerID)
	if err != nil {
		return PassengerState{}, err
	}
	vx, vy := c.platformVelocity(platform)
	passenger.platform = ""
	passenger.carried = false
	passenger.localX = 0
	passenger.localY = 0
	passenger.vx = vx
	passenger.vy = vy
	c.stats.Disembarks++
	return passengerState(passenger), nil
}

// JumpOff removes a passenger from its platform with an upward jump velocity
// on top of the inherited frame velocity.
func (c *MovingPlatformCarry) JumpOff(passengerID string, upVelocity int) (PassengerState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	passenger, platform, err := c.carriedPassenger(passengerID)
	if err != nil {
		return PassengerState{}, err
	}
	vx, vy := c.platformVelocity(platform)
	jumpY, ok := addInt(vy, upVelocity)
	if !ok {
		return PassengerState{}, ErrInvalidRequest
	}
	passenger.platform = ""
	passenger.carried = false
	passenger.localX = 0
	passenger.localY = 0
	passenger.vx = vx
	passenger.vy = jumpY
	c.stats.Disembarks++
	return passengerState(passenger), nil
}

// Walk moves a passenger by a local offset and dismounts it when the offset
// leaves the platform rectangle.
func (c *MovingPlatformCarry) Walk(passengerID string, dLocalX, dLocalY int) (PassengerState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	passenger, platform, err := c.carriedPassenger(passengerID)
	if err != nil {
		return PassengerState{}, err
	}
	localX, ok := addInt(passenger.localX, dLocalX)
	if !ok {
		return PassengerState{}, ErrInvalidRequest
	}
	localY, ok := addInt(passenger.localY, dLocalY)
	if !ok {
		return PassengerState{}, ErrInvalidRequest
	}
	worldX, ok := addInt(platform.x, localX)
	if !ok {
		return PassengerState{}, ErrInvalidRequest
	}
	worldY, ok := addInt(platform.y, localY)
	if !ok {
		return PassengerState{}, ErrInvalidRequest
	}

	passenger.worldX = worldX
	passenger.worldY = worldY
	if insidePlatform(platform, localX, localY) {
		passenger.localX = localX
		passenger.localY = localY
		return passengerState(passenger), nil
	}

	vx, vy := c.platformVelocity(platform)
	passenger.platform = ""
	passenger.carried = false
	passenger.localX = 0
	passenger.localY = 0
	passenger.vx = vx
	passenger.vy = vy
	c.stats.Disembarks++
	return passengerState(passenger), nil
}

// PinPassenger marks a passenger as unable to move, which aborts whole carry
// batches.
func (c *MovingPlatformCarry) PinPassenger(passengerID string, pinned bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	passenger, ok := c.passengers[passengerID]
	if !ok {
		return ErrPassengerNotFound
	}
	passenger.pinned = pinned
	return nil
}

// Passenger returns one passenger record.
func (c *MovingPlatformCarry) Passenger(id string) (PassengerState, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	passenger, ok := c.passengers[id]
	if !ok {
		return PassengerState{}, ErrPassengerNotFound
	}
	return passengerState(passenger), nil
}

// Carrier returns the platform currently carrying the passenger.
func (c *MovingPlatformCarry) Carrier(passengerID string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	passenger, ok := c.passengers[passengerID]
	if !ok || !passenger.carried || passenger.platform == "" {
		return "", false
	}
	if _, ok := c.platforms[passenger.platform]; !ok {
		return "", false
	}
	return passenger.platform, true
}

// Platform returns one platform record.
func (c *MovingPlatformCarry) Platform(id string) (PlatformState, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	platform, ok := c.platforms[id]
	if !ok {
		return PlatformState{}, ErrPlatformNotFound
	}
	return c.platformState(platform), nil
}

// Passengers lists the passengers currently carried by a platform.
func (c *MovingPlatformCarry) Passengers(platformID string) ([]PassengerState, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if _, ok := c.platforms[platformID]; !ok {
		return nil, ErrPlatformNotFound
	}
	return c.carriedStates(platformID), nil
}

// Stats reports cumulative counters.
func (c *MovingPlatformCarry) Stats() CarryStats {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.stats
}

// Snapshot exports the full world state.
func (c *MovingPlatformCarry) Snapshot() ([]byte, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	snapshot := carrySnapshot{
		Version:    snapshotVersion,
		Config:     c.cfg,
		Frame:      c.frame,
		Seq:        c.seq,
		Stats:      c.stats,
		Platforms:  make([]platformSnapshot, 0, len(c.platforms)),
		Passengers: make([]passengerSnapshot, 0, len(c.passengers)),
	}
	for _, platform := range c.platforms {
		snapshot.Platforms = append(snapshot.Platforms, platformSnapshot{
			ID:       platform.id,
			Priority: platform.priority,
			X:        platform.x,
			Y:        platform.y,
			Width:    platform.width,
			Height:   platform.height,
			LastDX:   platform.lastDX,
			LastDY:   platform.lastDY,
			Shifted:  platform.shifted,
		})
	}
	for _, passenger := range c.passengers {
		snapshot.Passengers = append(snapshot.Passengers, passengerSnapshot{
			ID:         passenger.id,
			WorldX:     passenger.worldX,
			WorldY:     passenger.worldY,
			LocalX:     passenger.localX,
			LocalY:     passenger.localY,
			PlatformID: passenger.platform,
			Carried:    passenger.carried,
			VX:         passenger.vx,
			VY:         passenger.vy,
			Pinned:     passenger.pinned,
			EnterSeq:   passenger.enterSeq,
		})
	}
	sort.Slice(snapshot.Platforms, func(i, j int) bool {
		return snapshot.Platforms[i].ID < snapshot.Platforms[j].ID
	})
	sort.Slice(snapshot.Passengers, func(i, j int) bool {
		return snapshot.Passengers[i].ID < snapshot.Passengers[j].ID
	})
	return json.Marshal(snapshot)
}

// Restore replaces the full world state from a snapshot.
func (c *MovingPlatformCarry) Restore(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return ErrBadSnapshot
	}
	var snapshot carrySnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return ErrBadSnapshot
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ErrBadSnapshot
	}
	if snapshot.Version != snapshotVersion || snapshot.Frame < 0 || snapshot.Seq < 0 ||
		snapshot.Stats.Boards < 0 || snapshot.Stats.Disembarks < 0 ||
		snapshot.Stats.Migrations < 0 || snapshot.Stats.Ejected < 0 ||
		snapshot.Stats.AbortedBatches < 0 || snapshot.Stats.FrameShifts < 0 {
		return ErrBadSnapshot
	}

	platforms := make(map[string]*platformRecord, len(snapshot.Platforms))
	for _, item := range snapshot.Platforms {
		if item.ID == "" || item.Width <= 0 || item.Height <= 0 {
			return ErrBadSnapshot
		}
		if item.Shifted < -1 || item.Shifted > snapshot.Frame {
			return ErrBadSnapshot
		}
		if _, ok := platforms[item.ID]; ok {
			return ErrBadSnapshot
		}
		platforms[item.ID] = &platformRecord{
			id:       item.ID,
			priority: item.Priority,
			x:        item.X,
			y:        item.Y,
			width:    item.Width,
			height:   item.Height,
			lastDX:   item.LastDX,
			lastDY:   item.LastDY,
			shifted:  item.Shifted,
		}
	}

	passengers := make(map[string]*passengerRecord, len(snapshot.Passengers))
	carriedByPlatform := make(map[string]int, len(platforms))
	maxEnterSeq := 0
	for _, item := range snapshot.Passengers {
		if item.ID == "" || item.EnterSeq < 0 {
			return ErrBadSnapshot
		}
		if _, ok := passengers[item.ID]; ok {
			return ErrBadSnapshot
		}
		if item.Carried {
			if item.EnterSeq <= 0 {
				return ErrBadSnapshot
			}
			platform, ok := platforms[item.PlatformID]
			if !ok || !insidePlatform(platform, item.LocalX, item.LocalY) {
				return ErrBadSnapshot
			}
			worldX, okX := addInt(platform.x, item.LocalX)
			worldY, okY := addInt(platform.y, item.LocalY)
			if !okX || !okY || worldX != item.WorldX || worldY != item.WorldY {
				return ErrBadSnapshot
			}
			carriedByPlatform[item.PlatformID]++
		} else if item.PlatformID != "" {
			return ErrBadSnapshot
		}
		if item.EnterSeq > maxEnterSeq {
			maxEnterSeq = item.EnterSeq
		}
		passengers[item.ID] = &passengerRecord{
			id:       item.ID,
			worldX:   item.WorldX,
			worldY:   item.WorldY,
			localX:   item.LocalX,
			localY:   item.LocalY,
			platform: item.PlatformID,
			carried:  item.Carried,
			vx:       item.VX,
			vy:       item.VY,
			pinned:   item.Pinned,
			enterSeq: item.EnterSeq,
		}
	}
	if snapshot.Seq < maxEnterSeq {
		return ErrBadSnapshot
	}
	if snapshot.Config.MaxPassengersPerPlatform >= 0 {
		for _, count := range carriedByPlatform {
			if count > snapshot.Config.MaxPassengersPerPlatform {
				return ErrBadSnapshot
			}
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = snapshot.Config
	c.frame = snapshot.Frame
	c.seq = snapshot.Seq
	c.stats = snapshot.Stats
	c.platforms = platforms
	c.passengers = passengers
	return nil
}

const (
	snapshotVersion = 1
	maxInt          = int(^uint(0) >> 1)
	minInt          = -maxInt - 1
)

type carrySnapshot struct {
	Version    int                 `json:"version"`
	Config     CarryConfig         `json:"config"`
	Frame      int                 `json:"frame"`
	Seq        int                 `json:"seq"`
	Stats      CarryStats          `json:"stats"`
	Platforms  []platformSnapshot  `json:"platforms"`
	Passengers []passengerSnapshot `json:"passengers"`
}

type platformSnapshot struct {
	ID       string `json:"id"`
	Priority int    `json:"priority"`
	X        int    `json:"x"`
	Y        int    `json:"y"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	LastDX   int    `json:"last_dx"`
	LastDY   int    `json:"last_dy"`
	Shifted  int    `json:"shifted"`
}

type passengerSnapshot struct {
	ID         string `json:"id"`
	WorldX     int    `json:"world_x"`
	WorldY     int    `json:"world_y"`
	LocalX     int    `json:"local_x"`
	LocalY     int    `json:"local_y"`
	PlatformID string `json:"platform_id"`
	Carried    bool   `json:"carried"`
	VX         int    `json:"vx"`
	VY         int    `json:"vy"`
	Pinned     bool   `json:"pinned"`
	EnterSeq   int    `json:"enter_seq"`
}

func (c *MovingPlatformCarry) nextSeq() int {
	c.seq++
	return c.seq
}

func (c *MovingPlatformCarry) atCapacity(platformID string) bool {
	count := 0
	for _, passenger := range c.passengers {
		if passenger.carried && passenger.platform == platformID {
			count++
		}
	}
	return count >= c.cfg.MaxPassengersPerPlatform
}

func (c *MovingPlatformCarry) carriedPassenger(passengerID string) (*passengerRecord, *platformRecord, error) {
	passenger, ok := c.passengers[passengerID]
	if !ok {
		return nil, nil, ErrPassengerNotFound
	}
	if !passenger.carried || passenger.platform == "" {
		return nil, nil, ErrInvalidRequest
	}
	platform, ok := c.platforms[passenger.platform]
	if !ok {
		return nil, nil, ErrInvalidRequest
	}
	return passenger, platform, nil
}

func (c *MovingPlatformCarry) carriedStates(platformID string) []PassengerState {
	states := make([]PassengerState, 0)
	for _, passenger := range c.passengers {
		if passenger.carried && passenger.platform == platformID {
			states = append(states, passengerState(passenger))
		}
	}
	sortPassengerStates(states)
	return states
}

func (c *MovingPlatformCarry) currentPassengerStates(states []PassengerState) []PassengerState {
	if len(states) == 0 {
		return nil
	}
	result := make([]PassengerState, 0, len(states))
	for _, state := range states {
		if passenger, ok := c.passengers[state.ID]; ok {
			result = append(result, passengerState(passenger))
		}
	}
	sortPassengerStates(result)
	return result
}

func (c *MovingPlatformCarry) platformVelocity(platform *platformRecord) (int, int) {
	if platform.shifted != c.frame {
		return 0, 0
	}
	return platform.lastDX, platform.lastDY
}

func (c *MovingPlatformCarry) platformState(platform *platformRecord) PlatformState {
	count := 0
	for _, passenger := range c.passengers {
		if passenger.carried && passenger.platform == platform.id {
			count++
		}
	}
	return PlatformState{
		ID:         platform.id,
		Priority:   platform.priority,
		X:          platform.x,
		Y:          platform.y,
		Width:      platform.width,
		Height:     platform.height,
		LastDX:     platform.lastDX,
		LastDY:     platform.lastDY,
		Passengers: count,
	}
}

func passengerState(passenger *passengerRecord) PassengerState {
	return PassengerState{
		ID:         passenger.id,
		WorldX:     passenger.worldX,
		WorldY:     passenger.worldY,
		LocalX:     passenger.localX,
		LocalY:     passenger.localY,
		PlatformID: passenger.platform,
		Carried:    passenger.carried,
		VX:         passenger.vx,
		VY:         passenger.vy,
		Pinned:     passenger.pinned,
		EnterSeq:   passenger.enterSeq,
	}
}

func sortPassengerStates(states []PassengerState) {
	sort.Slice(states, func(i, j int) bool {
		if states[i].EnterSeq != states[j].EnterSeq {
			return states[i].EnterSeq < states[j].EnterSeq
		}
		return states[i].ID < states[j].ID
	})
}

func insidePlatform(platform *platformRecord, localX, localY int) bool {
	return localX >= 0 && localX < platform.width && localY >= 0 && localY < platform.height
}

func shiftExceeds(value, limit int) bool {
	if value == 0 {
		return false
	}
	if value < 0 {
		if value == minInt {
			return true
		}
		value = -value
	}
	return value > limit
}

func addInt(a, b int) (int, bool) {
	if b > 0 && a > maxInt-b {
		return 0, false
	}
	if b < 0 && a < minInt-b {
		return 0, false
	}
	return a + b, true
}
