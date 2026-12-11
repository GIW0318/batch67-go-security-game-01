package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the expedition dispatcher.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrTeamExists      = errors.New("team already exists")
	ErrTeamNotFound    = errors.New("team not found")
	ErrTeamCap         = errors.New("team capacity exhausted")
	ErrTeamBusy        = errors.New("team is already on an expedition")
	ErrMissionExists   = errors.New("mission already exists")
	ErrMissionNotFound = errors.New("mission not found")
	ErrMissionCap      = errors.New("mission capacity exhausted")
	ErrMissionBusy     = errors.New("mission is already being run")
	ErrPartyTooSmall   = errors.New("party does not meet the mission minimum")
	ErrTicketExists    = errors.New("dispatch ticket already exists")
	ErrTicketNotFound  = errors.New("dispatch ticket not found")
	ErrNotReady        = errors.New("expedition has not finished yet")
	ErrDispatchClosed  = errors.New("dispatch is already closed")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Mission and dispatch states kept by the dispatcher.
const (
	MissionAvailable  = "available"
	MissionDispatched = "dispatched"

	DispatchRunning   = "running"
	DispatchCompleted = "completed"
	DispatchRecalled  = "recalled"
)

// ExpeditionConfig bounds one dispatcher.
type ExpeditionConfig struct {
	MaxTeams      int
	MaxMissions   int
	MaxParty      int
	RewardPerHour int64
}

// Team is one registered adventuring party.
type Team struct {
	ID        string
	Members   []string
	Busy      bool
	MissionID string
}

// Mission is one repeatable expedition.
type Mission struct {
	ID       string
	Name     string
	Hours    int64
	MinParty int
	State    string
	TeamID   string
}

// Dispatch is one team assigned to one mission.
type Dispatch struct {
	ID        string
	TeamID    string
	MissionID string
	StartedAt int64
	EndsAt    int64
	State     string
}

// Reward is one completed expedition payout.
type Reward struct {
	TeamID    string
	MissionID string
	Amount    int64
}

// ExpeditionStats counts the activity of one dispatcher.
type ExpeditionStats struct {
	Teams      int
	Missions   int
	Dispatched int
	Completed  int
	Recalled   int
	Rewards    int64
	Rejections int
	Generation uint64
}

// ExpeditionDispatch tracks teams, missions, the dispatch ledger and the
// reward ledger, all sharing one occupancy index.
type ExpeditionDispatch struct {
	cfg      ExpeditionConfig
	mu       sync.Mutex
	now      int64
	gen      uint64
	teams    map[string]*Team
	missions map[string]*Mission
	dispatch map[string]*Dispatch
	rewards  []Reward
	stats    ExpeditionStats
}

// NewExpeditionDispatch builds an empty dispatcher with the given bounds.
func NewExpeditionDispatch(cfg ExpeditionConfig) *ExpeditionDispatch {
	return &ExpeditionDispatch{
		cfg:      cfg,
		teams:    make(map[string]*Team),
		missions: make(map[string]*Mission),
		dispatch: make(map[string]*Dispatch),
	}
}

// Configure replaces the bounds of the dispatcher.
func (e *ExpeditionDispatch) Configure(cfg ExpeditionConfig) error {
	return errNotImplemented
}

// Config returns the bounds the dispatcher was built with.
func (e *ExpeditionDispatch) Config() ExpeditionConfig {
	return e.cfg
}

// SetClock advances the logical clock of the dispatcher.
func (e *ExpeditionDispatch) SetClock(now int64) error {
	return errNotImplemented
}

// RegisterTeam records one party and its members.
func (e *ExpeditionDispatch) RegisterTeam(id string, members []string) (Team, error) {
	return Team{}, errNotImplemented
}

// Team returns one registered party.
func (e *ExpeditionDispatch) Team(id string) (Team, bool) {
	return Team{}, false
}

// Teams lists every registered party.
func (e *ExpeditionDispatch) Teams() []Team {
	return nil
}

// AddMission records one repeatable expedition definition.
func (e *ExpeditionDispatch) AddMission(id, name string, hours int64, minParty int) (Mission, error) {
	return Mission{}, errNotImplemented
}

// Mission returns one expedition definition.
func (e *ExpeditionDispatch) Mission(id string) (Mission, bool) {
	return Mission{}, false
}

// Missions lists every expedition definition.
func (e *ExpeditionDispatch) Missions() []Mission {
	return nil
}

// Dispatch sends one team on one mission and occupies both.
func (e *ExpeditionDispatch) Dispatch(teamID, missionID, ticket string, at int64) (Dispatch, error) {
	return Dispatch{}, errNotImplemented
}

// DispatchView returns one dispatch by ticket.
func (e *ExpeditionDispatch) DispatchView(ticket string) (Dispatch, bool) {
	return Dispatch{}, false
}

// Dispatches lists every dispatch in start order.
func (e *ExpeditionDispatch) Dispatches() []Dispatch {
	return nil
}

// Ready reports whether one running expedition has reached its end time.
func (e *ExpeditionDispatch) Ready(ticket string) bool {
	return false
}

// Complete closes one finished expedition and credits its reward.
func (e *ExpeditionDispatch) Complete(ticket string, at int64) (Reward, error) {
	return Reward{}, errNotImplemented
}

// Recall cancels one running expedition without a reward.
func (e *ExpeditionDispatch) Recall(ticket string) (Dispatch, error) {
	return Dispatch{}, errNotImplemented
}

// RewardOf reports how much one team has earned.
func (e *ExpeditionDispatch) RewardOf(teamID string) int64 {
	return 0
}

// Rewards lists every completed payout.
func (e *ExpeditionDispatch) Rewards() []Reward {
	return nil
}

// Busy reports whether one team is on an expedition.
func (e *ExpeditionDispatch) Busy(teamID string) bool {
	return false
}

// ActiveDispatches lists the tickets of running expeditions.
func (e *ExpeditionDispatch) ActiveDispatches() []string {
	return nil
}

// Stats reports the counters of the dispatcher.
func (e *ExpeditionDispatch) Stats() ExpeditionStats {
	return ExpeditionStats{}
}

// Generation reports the generation of the dispatcher.
func (e *ExpeditionDispatch) Generation() uint64 {
	return e.gen
}

// Snapshot exports the teams, missions, dispatches, rewards and counters.
func (e *ExpeditionDispatch) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole dispatcher state with a snapshot.
func (e *ExpeditionDispatch) Restore(data []byte) error {
	return errNotImplemented
}

// expeditionSnapshot is the serialized form written by Snapshot.
type expeditionSnapshot struct {
	Version  int
	Config   ExpeditionConfig
	Now      int64
	Gen      uint64
	Teams    []Team
	Missions []Mission
	Dispatch []Dispatch
	Rewards  []Reward
	Stats    ExpeditionStats
}

// marshalExpeditionSnapshot encodes a snapshot.
func marshalExpeditionSnapshot(snap expeditionSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validExpeditionConfig reports whether the bounds are usable.
func validExpeditionConfig(cfg ExpeditionConfig) bool {
	return cfg.MaxTeams > 0 && cfg.MaxMissions > 0 && cfg.MaxParty > 0 && cfg.RewardPerHour > 0
}
